package consumo

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// AnaliseShell resume os metadados sintáticos seguros extraídos de um comando shell em memória.
// Nenhum texto do comando é persistido; AlvoNormalizado existe apenas para hashing em memória.
type AnaliseShell struct {
	ComandosEscritos int
	Agrupada         bool
	CurtoCircuito    bool
	Subferramenta    string
	ConsultaAjuda    bool
	EsperaExplicita  bool
	EhSomenteLeitura bool
	EhExecucaoTeste  bool
	AlvoNormalizado  string
}

var (
	subferrAllowlist = map[string]bool{
		"orq": true, "herdr": true, "taiga": true, "gh": true, "glab": true,
		"git": true, "go": true, "npm": true, "node": true, "python": true,
		"docker": true, "kubectl": true, "sleep": true, "grep": true, "rg": true,
		"find": true, "cat": true, "ls": true, "sed": true, "awk": true,
		"jq": true, "curl": true, "diff": true, "mv": true, "cp": true,
		"rm": true, "mkdir": true, "bash": true, "sh": true,
	}
	slugScriptRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
)

// AnalisarComandoShell faz análise léxica leve de comandos shell (sem executar nem usar eval),
// respeitando aspas simples, aspas duplas, escapes e heredocs.
func AnalisarComandoShell(cmd string) AnaliseShell {
	res := AnaliseShell{Subferramenta: "outro"}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return res
	}

	// Tokeniza em comandos simples separados por &&, ||, ;, | ou nova linha fora de aspas/heredoc.
	type cmdSimples struct {
		tokens []string
	}
	var comandos []cmdSimples
	var atual []string
	var tok strings.Builder
	var emSimples, emDuplas, escape bool
	var heredocDelim string
	var aguardandoHeredoc bool
	var inicioLinha = true

	fecharTok := func() {
		if tok.Len() > 0 {
			t := tok.String()
			tok.Reset()
			if aguardandoHeredoc {
				heredocDelim = strings.Trim(t, "'\"-")
				aguardandoHeredoc = false
				return
			}
			atual = append(atual, t)
		}
	}
	fecharCmd := func() {
		fecharTok()
		if len(atual) > 0 {
			comandos = append(comandos, cmdSimples{tokens: atual})
			atual = nil
		}
	}

	linhas := strings.Split(cmd, "\n")
	for li, linha := range linhas {
		if heredocDelim != "" {
			if strings.TrimSpace(linha) == heredocDelim {
				heredocDelim = ""
			}
			continue
		}
		inicioLinha = true
		for i := 0; i < len(linha); i++ {
			ch := linha[i]
			if escape {
				tok.WriteByte(ch)
				escape = false
				continue
			}
			if emSimples {
				if ch == '\'' {
					emSimples = false
				} else {
					tok.WriteByte(ch)
				}
				continue
			}
			if emDuplas {
				if ch == '\\' && i+1 < len(linha) {
					escape = true
				} else if ch == '"' {
					emDuplas = false
				} else {
					tok.WriteByte(ch)
				}
				continue
			}
			// Fora de aspas
			if ch == '#' && inicioLinha && tok.Len() == 0 && len(atual) == 0 {
				break // comentário de linha
			}
			if ch == '\\' {
				escape = true
				continue
			}
			if ch == '\'' {
				emSimples = true
				inicioLinha = false
				continue
			}
			if ch == '"' {
				emDuplas = true
				inicioLinha = false
				continue
			}
			if ch == '<' && i+1 < len(linha) && linha[i+1] == '<' {
				fecharTok()
				i++
				if i+1 < len(linha) && linha[i+1] == '-' {
					i++
				}
				aguardandoHeredoc = true
				continue
			}
			if ch == '&' && i+1 < len(linha) && linha[i+1] == '&' {
				res.CurtoCircuito = true
				fecharCmd()
				i++
				continue
			}
			if ch == '|' && i+1 < len(linha) && linha[i+1] == '|' {
				res.CurtoCircuito = true
				fecharCmd()
				i++
				continue
			}
			if ch == ';' || ch == '|' {
				fecharCmd()
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\r' {
				fecharTok()
				continue
			}
			tok.WriteByte(ch)
			inicioLinha = false
		}
		// Fim de linha fora de aspas encerra comando (se não houver continuação com \)
		if !emSimples && !emDuplas {
			if li < len(linhas)-1 && escape {
				escape = false
			} else {
				fecharCmd()
			}
		}
	}
	fecharCmd()

	if len(comandos) == 0 {
		return res
	}
	res.ComandosEscritos = len(comandos)
	res.Agrupada = len(comandos) > 1

	// Extrai binário principal, consulta de ajuda, espera explícita e natureza de leitura/teste.
	todosSomenteLeitura := true
	todosSleep := true
	for idx, c := range comandos {
		// Pula atribuições de variável no início (ex.: FOO=bar cmd)
		start := 0
		for start < len(c.tokens) && strings.Contains(c.tokens[start], "=") && !strings.HasPrefix(c.tokens[start], "-") {
			start++
		}
		if start >= len(c.tokens) {
			todosSleep = false
			continue
		}
		toks := c.tokens[start:]
		bin := normalizarBinario(toks[0])
		if idx == 0 {
			res.Subferramenta = bin
		}
		if bin != "sleep" {
			todosSleep = false
		}
		if detectarAjudaTokens(bin, toks) {
			res.ConsultaAjuda = true
		}
		if detectarExecucaoTeste(bin, toks) {
			res.EhExecucaoTeste = true
		}
		if !comandoSomenteLeitura(bin, toks) {
			todosSomenteLeitura = false
		}
	}
	res.EsperaExplicita = todosSleep
	res.EhSomenteLeitura = todosSomenteLeitura && !res.EsperaExplicita
	if res.EhSomenteLeitura && len(comandos) == 1 {
		res.AlvoNormalizado = strings.Join(comandos[0].tokens, " ")
	}
	return res
}

func normalizarBinario(raw string) string {
	base := filepath.Base(raw)
	low := strings.ToLower(base)
	if subferrAllowlist[low] {
		return low
	}
	if strings.HasPrefix(low, "python3") {
		return "python"
	}
	if strings.HasSuffix(low, ".sh") || strings.HasSuffix(low, ".py") || strings.HasPrefix(raw, "./") || strings.Contains(raw, "/scripts/") {
		slug := sanitizarSlug(strings.TrimSuffix(strings.TrimSuffix(low, ".sh"), ".py"))
		if slug != "" {
			return "script:" + slug
		}
	}
	return "outro"
}

func sanitizarSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == '.':
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.TrimLeft(b.String(), "-_")
	if slugScriptRe.MatchString(out) {
		return out
	}
	return ""
}

func detectarAjudaTokens(bin string, toks []string) bool {
	// Comandos que recebem texto/padrão livre como argumento não viram consulta de ajuda
	// por citarem "--help" (ex.: echo "--help", grep "--help" file).
	if bin == "echo" || bin == "printf" || bin == "grep" || bin == "rg" || bin == "sed" || bin == "awk" {
		return false
	}
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		if t == "--" {
			break
		}
		if t == "--help" || t == "-h" || (i == 1 && t == "help") {
			return true
		}
	}
	return false
}

func detectarExecucaoTeste(bin string, toks []string) bool {
	if len(toks) < 2 {
		return false
	}
	switch bin {
	case "go":
		return toks[1] == "test"
	case "npm":
		return toks[1] == "test" || (toks[1] == "run" && len(toks) > 2 && strings.Contains(toks[2], "test"))
	case "python":
		for _, t := range toks[1:] {
			if t == "pytest" || t == "unittest" {
				return true
			}
		}
	}
	return false
}

func comandoSomenteLeitura(bin string, toks []string) bool {
	switch bin {
	case "cat", "ls", "grep", "rg", "find", "diff":
		return true
	case "git":
		if len(toks) < 2 {
			return false
		}
		switch toks[1] {
		case "status", "log", "diff", "show", "rev-parse", "branch":
			for _, t := range toks[2:] {
				if t == "-d" || t == "-D" || t == "-m" || t == "-M" {
					return false
				}
			}
			return true
		}
	case "orq":
		if len(toks) < 2 {
			return false
		}
		switch toks[1] {
		case "snapshot", "metricas", "diario", "version":
			return true
		}
	case "herdr":
		if len(toks) >= 3 && toks[1] == "agent" && (toks[2] == "get" || toks[2] == "list") {
			return true
		}
	}
	return false
}

// ClassificarErroUso distingue erros reais de uso/sintaxe atribuíveis ao comando executado
// de mensagens citadas em saídas bem-sucedidas, leituras de arquivo ou testes falhos.
func ClassificarErroUso(ferramenta, subferramenta string, ehExecucaoTeste bool, exitCode *int, isError bool, saida string) bool {
	// Só há erro de uso real quando a invocação efetivamente falhou.
	falhou := isError || (exitCode != nil && *exitCode != 0)
	if !falhou {
		return false
	}
	// Leituras e buscas de conteúdo nunca geram erro de uso por texto citado no arquivo.
	if ferramenta == "read" || ferramenta == "grep" || ferramenta == "glob" {
		return false
	}
	// Execução de testes falhos que citam "unknown flag" ou "syntax error" não é erro de uso do coordenador.
	if ehExecucaoTeste || pareceSaidaDeTeste(saida) {
		return false
	}

	// Envelope estruturado do orq: {"error":{"code":"uso",...}}
	if subferramenta == "orq" {
		if envelopeOrqUso(saida) {
			return true
		}
		if exitCode != nil && *exitCode == 2 {
			return true
		}
	}

	// Analisa somente as primeiras linhas de diagnóstico atribuíveis ao binário/shell.
	linhas := strings.Split(strings.TrimSpace(saida), "\n")
	limite := min(len(linhas), 8)
	for i := 0; i < limite; i++ {
		l := strings.TrimSpace(linhas[i])
		if l == "" {
			continue
		}
		// Ignora linhas de diff ou citações indentadas de código/teste.
		if strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-") || strings.HasPrefix(l, ">") {
			continue
		}
		low := strings.ToLower(l)
		if temPadraoUsoAtribuivel(low) {
			return true
		}
	}
	return false
}

func envelopeOrqUso(saida string) bool {
	s := strings.TrimSpace(saida)
	if !strings.HasPrefix(s, "{") {
		return false
	}
	var env struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(s), &env); err != nil || env.Error == nil {
		return false
	}
	return env.Error.Code == "uso"
}

func pareceSaidaDeTeste(saida string) bool {
	return strings.Contains(saida, "--- FAIL:") ||
		strings.Contains(saida, "=== RUN ") ||
		strings.Contains(saida, "\nFAIL\t") ||
		strings.HasPrefix(saida, "FAIL\t")
}

func temPadraoUsoAtribuivel(low string) bool {
	padroes := []string{
		"unknown flag:",
		"unknown shorthand flag:",
		"flag provided but not defined:",
		"unrecognized arguments:",
		"invalid option --",
		"syntax error near unexpected token",
		"unexpected eof while looking for matching",
		"uso incorreto:",
		"accepts ",
	}
	for _, p := range padroes {
		if strings.Contains(low, p) {
			return true
		}
	}
	return strings.HasPrefix(low, "usage:") || strings.HasPrefix(low, "uso:")
}
