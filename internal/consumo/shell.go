package consumo

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/central"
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

// AnalisarComandoShell faz análise léxica leve de comandos shell (sem executar nem usar eval),
// respeitando aspas simples, aspas duplas, escapes, comentários (#) e heredocs.
func AnalisarComandoShell(cmd string) AnaliseShell {
	res := AnaliseShell{Subferramenta: "outro"}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return res
	}

	type cmdSimples struct {
		tokens []string
	}
	var comandos []cmdSimples
	var atual []string
	var tok strings.Builder
	var emSimples, emDuplas, escape bool
	var heredocDelim string
	var aguardandoHeredoc bool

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
			// S3: fora de aspas, '#' no início de um token (início da linha ou após espaço/separador)
			// inicia um comentário até o fim da linha.
			if ch == '#' && tok.Len() == 0 {
				break
			}
			if ch == '\\' {
				escape = true
				continue
			}
			if ch == '\'' {
				emSimples = true
				continue
			}
			if ch == '"' {
				emDuplas = true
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
		}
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

	todosSomenteLeitura := true
	todosSleep := true
	for idx, c := range comandos {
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
		if detectarAjudaTokens(toks) {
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

// normalizarBinario mapeia o executável estritamente para o catálogo fechado SubferramentasConsumoPermitidas (B2).
// Nenhum basename de script local (ex.: ./marcador-sintetico.sh) é preservado.
func normalizarBinario(raw string) string {
	base := filepath.Base(raw)
	low := strings.ToLower(base)
	if central.SubferramentasConsumoPermitidas[low] {
		return low
	}
	if strings.HasPrefix(low, "python3") {
		return "python"
	}
	if strings.HasSuffix(low, ".sh") || strings.HasSuffix(low, ".py") || strings.HasPrefix(raw, "./") || strings.Contains(raw, "/scripts/") {
		return "script"
	}
	return "outro"
}

// binariosShortHAjuda é o catálogo fechado de binários em que a opção curta -h significa ajuda (P8/S3).
// Semântica suportada: convenção POSIX/GNU coreutils (onde --help é ajuda universal; grep -h = --no-filename,
// diff -h = no-op histórico, ls/df/du -h = --human-readable, ssh/psql/mysql -h = host, e GNU cat não aceita -h).
// Nota: ambientes com uutils coreutils (ex.: Ubuntu 25.x /usr/bin/cat 0.10.0) aceitam cat -h como ajuda,
// mas a classificação sintética portátil mantém apenas --help para cat.
var binariosShortHAjuda = map[string]bool{
	"orq": true, "herdr": true, "taiga": true, "gh": true, "glab": true,
	"git": true, "go": true, "rg": true, "docker": true, "kubectl": true,
	"jq": true, "python": true, "python3": true, "node": true, "npm": true,
	"sed": true, "awk": true, "mkdir": true, "find": true,
}

// binariosSubcomandoHelp lista binários que aceitam o subcomando posicional "help" em posição 1.
var binariosSubcomandoHelp = map[string]bool{
	"orq": true, "herdr": true, "taiga": true, "gh": true, "glab": true,
	"git": true, "go": true, "docker": true, "kubectl": true, "npm": true,
}

// binariosSemAjuda lista utilitários cujos argumentos são literais ou sem semântica de consulta de ajuda.
var binariosSemAjuda = map[string]bool{
	"echo": true, "printf": true, "true": true, "false": true, "sleep": true, "test": true, "[": true,
}

// flagsComValorPorBinario lista opções globais por binário que consomem o token seguinte como valor (P8/S3).
var flagsComValorPorBinario = map[string]map[string]bool{
	"grep":    {"-e": true, "-f": true, "--regexp": true, "--file": true, "-m": true, "-A": true, "-B": true, "-C": true},
	"rg":      {"-e": true, "-f": true, "--regexp": true, "--file": true, "-m": true, "-A": true, "-B": true, "-C": true, "-g": true, "--glob": true, "-t": true, "--type": true, "-T": true, "--type-not": true},
	"sed":     {"-e": true, "-f": true, "--expression": true, "--file": true},
	"awk":     {"-f": true, "-F": true, "-v": true},
	"git":     {"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true},
	"orq":     {"-m": true, "--message": true, "--titulo": true, "--nome": true, "-f": true, "--file": true, "-o": true, "--output": true},
	"herdr":   {"-m": true, "--message": true, "--title": true, "-o": true, "--output": true},
	"taiga":   {"-m": true, "--message": true, "--title": true, "--body": true, "-f": true, "--file": true},
	"gh":      {"-m": true, "--message": true, "-t": true, "--title": true, "-b": true, "--body": true, "-F": true, "--body-file": true},
	"glab":    {"-m": true, "--message": true, "-t": true, "--title": true, "-d": true, "--description": true},
	"docker":  {"-f": true, "--file": true, "-e": true, "--env": true, "-v": true, "--volume": true, "-p": true, "--publish": true, "--name": true, "-l": true, "--label": true},
	"kubectl": {"-f": true, "--filename": true, "-n": true, "--namespace": true, "-l": true, "--selector": true, "-o": true, "--output": true},
}

// flagsComValorPorSubcomando lista opções que consomem valor apenas em subcomandos específicos (P8/S3).
// Ex.: em "git commit -m --help", -m consome a mensagem; em "git log -m -h", -m é booleano (diff-merges) e -h pede ajuda.
var flagsComValorPorSubcomando = map[string]map[string]map[string]bool{
	"git": {
		"commit":   {"-m": true, "--message": true, "-F": true, "--file": true, "--author": true, "--date": true, "-c": true, "-C": true},
		"tag":      {"-m": true, "--message": true, "-F": true, "--file": true},
		"merge":    {"-m": true, "--message": true, "-F": true, "--file": true},
		"notes":    {"-m": true, "--message": true, "-F": true, "--file": true},
		"stash":    {"-m": true, "--message": true},
		"checkout": {"-b": true, "-B": true},
		"switch":   {"-c": true, "-C": true},
		"log":      {"-n": true, "--max-count": true, "--author": true, "--grep": true, "-S": true, "-G": true, "-L": true, "--format": true, "--pretty": true},
	},
}

func detectarAjudaTokens(toks []string) bool {
	if len(toks) < 2 {
		return false
	}
	base := strings.ToLower(filepath.Base(toks[0]))
	if strings.HasPrefix(base, "python3") {
		base = "python3"
	}
	if binariosSemAjuda[base] {
		return false
	}
	aceitaShortH := binariosShortHAjuda[base]
	aceitaSubHelp := binariosSubcomandoHelp[base]
	flagsValorGlob := flagsComValorPorBinario[base]
	subMap := flagsComValorPorSubcomando[base]
	var subcmd string
	var flagsValorSub map[string]bool
	pularProximo := false
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		if pularProximo {
			pularProximo = false
			continue
		}
		if t == "--" {
			break
		}
		if flagsValorGlob != nil && flagsValorGlob[t] {
			pularProximo = true
			continue
		}
		if flagsValorSub != nil && flagsValorSub[t] {
			pularProximo = true
			continue
		}
		if t == "--help" {
			return true
		}
		if t == "-h" && aceitaShortH {
			return true
		}
		if aceitaSubHelp && i == 1 && t == "help" {
			return true
		}
		if subcmd == "" && subMap != nil && !strings.HasPrefix(t, "-") {
			subcmd = strings.ToLower(t)
			flagsValorSub = subMap[subcmd]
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

// ExtrairSinalErroUso extrai apenas um sinal estruturado fechado a partir da saída da resposta
// (nunca persiste texto bruto). Usado na reconciliação entre chamada e resposta (P3/B4).
func ExtrairSinalErroUso(saida string) string {
	if pareceSaidaDeTeste(saida) {
		return "saida_teste"
	}
	if envelopeOrqUso(saida) {
		return "envelope_uso"
	}
	linhas := strings.Split(strings.TrimSpace(saida), "\n")
	limite := min(len(linhas), 8)
	for i := 0; i < limite; i++ {
		l := strings.TrimSpace(linhas[i])
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-") || strings.HasPrefix(l, ">") {
			continue
		}
		low := strings.ToLower(l)
		if temPadraoUsoAtribuivel(low) {
			return "texto_uso"
		}
	}
	return "nenhum"
}

// ClassificarErroUso distingue erros reais de uso/sintaxe atribuíveis ao comando executado
// de mensagens citadas em saídas bem-sucedidas, leituras de arquivo ou testes falhos.
func ClassificarErroUso(ferramenta, subferramenta string, ehExecucaoTeste bool, exitCode *int, isError bool, saida string) bool {
	falhou := isError || (exitCode != nil && *exitCode != 0)
	if !falhou {
		return false
	}
	sinal := ExtrairSinalErroUso(saida)
	return central.ClassificarErroUsoEstruturado(ferramenta, subferramenta, ehExecucaoTeste, exitCode, sinal)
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
