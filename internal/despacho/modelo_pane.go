package despacho

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/central"
)

// EstadoObservacaoModelo classifica o desfecho independente da leitura de modelo/esforço no pane.
type EstadoObservacaoModelo string

const (
	ObsModeloValida   EstadoObservacaoModelo = "valida"
	ObsModeloAusente  EstadoObservacaoModelo = "ausente"
	ObsModeloInvalida EstadoObservacaoModelo = "invalida"
	ObsModeloAmbigua  EstadoObservacaoModelo = "ambigua"
)

// ObservacaoModeloPane representa a identidade de modelo e esforço extraída exclusivamente
// da região ativa do pane (nunca copiada do contrato, alias, argv ou texto de conversa).
type ObservacaoModeloPane struct {
	Estado         EstadoObservacaoModelo
	Modelo         string // ID canônico completo em minúsculas (ex.: "gpt-6.3-astra")
	Esforco        string // esforço canônico em minúsculas (ex.: "medium"), quando observado
	FamiliaParcial string // família observada na tela quando o rótulo omite versão (ex.: agy sem catálogo)
	RotuloParcial  string // rótulo completo exibido na barra do agy (ex.: "Gemini Neon (Medium)")
	Fonte          string // "rodape_codex" | "rodape_agy" | "rotulo_explicito"
	Motivo         string // diagnóstico curto quando Estado != ObsModeloValida
}

// EntradaCatalogoAgy associa um rótulo de barra do agy a um ID canônico e esforço verificados.
type EntradaCatalogoAgy struct {
	Modelo  string
	Esforco string
}

// CatalogoAgy guarda o mapeamento oficial (sem rede) de rótulos da barra do agy extraído de um
// artefato gerado por `agy --version` + `agy models`. A versão do catálogo deve constar no
// próprio artefato (independente da versão ativa observada em `--versao-agy`).
type CatalogoAgy struct {
	Versao        string
	VersaoAmbigua bool
	Entradas      map[string][]EntradaCatalogoAgy // chave: rótulo normalizado em minúsculas
}

// OpcoesObservacaoPane parametriza o parser por harness e catálogo local verificado (sem rede).
type OpcoesObservacaoPane struct {
	Harness     string
	CatalogoAgy *CatalogoAgy
	VersaoAgy   string
}

var (
	reANSIOSC      = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	reANSICSI      = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	reANSIEsc      = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	reTokenModelo  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	reIDCanonico   = regexp.MustCompile(`^[a-z][a-z0-9._-]*-[a-z0-9._-]+$`)
	reRotuloInicio = regexp.MustCompile(`(?i)^(active\s+model|modelo\s+ativo|model|modelo)\s*[:=]\s*(.+)$`)
	reEsforcoKv    = regexp.MustCompile(`(?i)^(?:effort|esforco|esforço)\s*[:=]\s*([a-z]+)$`)
	reAgyRotulo    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9 .-]*?)\s*\(([A-Za-z]+)\)$`)
	reTeleCodexSeg = regexp.MustCompile(`(?i)^(?:context\s+[0-9]+(?:\.[0-9]+)?%\s+(?:used|left)|weekly\s+[0-9]+(?:\.[0-9]+)?%\s+(?:used|left)|5h\s+[0-9]+(?:\.[0-9]+)?%\s+(?:used|left))$`)
	reTeleAgy      = regexp.MustCompile(`(?i)^ctx\s*:`)
	reChromeRodape = regexp.MustCompile(`(?i)^(?:(?:(?:←|→|↑|↓|ctrl\+[a-z]|alt\+[a-z]|shift\+[a-z]|tab|esc|enter|\?)\s+(?:for\s+(?:agents|shortcuts|commands|help)|to\s+(?:interrupt|cancel|exit|quit|edit|submit|send)|cycles?\s+\w+)|(?:⚠\s*)?[0-9]+\s+(?:warning|warnings|error|errors)(?:\s*·\s*(?:f[0-9]+|ctrl\+[a-z]|esc|\?)\s+to\s+view)?)(?:\s*[·|•]\s*|\s+)?)+$`)
	reVersaoAgyArt = regexp.MustCompile(`(?i)^(?:(?:agy(?:-cli)?|antigravity(?:\s+cli)?)\s+|(?:versao|versão|version|agy-version)\s*[:=]\s*)?v?([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z._-]+)?)(?:\s*\([^)]*\))?$`)
	reNumGeracao   = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*$`)
)

var esforcosValidosPane = map[string]bool{
	"minimal": true,
	"low":     true,
	"medium":  true,
	"high":    true,
	"xhigh":   true,
	"max":     true,
}

func limparANSIPane(s string) string {
	s = reANSIOSC.ReplaceAllString(s, "")
	s = reANSICSI.ReplaceAllString(s, "")
	s = reANSIEsc.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func normalizarEspacosPane(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func ehLinhaDecorativaPane(l string) bool {
	t := strings.TrimSpace(l)
	if t == "" {
		return true
	}
	for _, r := range t {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '─', '━', '═', '-', '_', '│', '┌', '┐', '└', '┘', '╭', '╮', '╰', '╯', '├', '┤', '┬', '┴', '┼':
			continue
		default:
			return false
		}
	}
	return true
}

func ehLinhaChromeRodapePane(l string) bool {
	t := strings.TrimSpace(l)
	if t == "" {
		return false
	}
	return reChromeRodape.MatchString(t)
}

// ParseCatalogoAgyModels constrói um CatalogoAgy offline a partir do artefato gerado por
// `agy --version` + `agy models` (sem rede e sem subprocesso). A versão do catálogo é extraída
// exclusivamente do próprio artefato: ausente -> Versao==""; múltiplas versões distintas ->
// VersaoAmbigua=true. Entradas duplicadas para o mesmo rótulo são acumuladas para detectar ambiguidade.
func ParseCatalogoAgyModels(saida string) *CatalogoAgy {
	cat := &CatalogoAgy{
		Entradas: map[string][]EntradaCatalogoAgy{},
	}
	reLinhaSeta := regexp.MustCompile(`^(.+?)\s*->\s*([a-z0-9._-]+)\s*$`)
	reLinhaColunas := regexp.MustCompile(`^([a-z][a-z0-9._-]+)\s+(.+?\([A-Za-z]+\))\s*$`)
	versoes := map[string]bool{}
	for _, raw := range strings.Split(limparANSIPane(saida), "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if mv := reVersaoAgyArt.FindStringSubmatch(l); len(mv) == 2 {
			v := strings.TrimSpace(mv[1])
			if v != "" {
				versoes[v] = true
				if cat.Versao == "" {
					cat.Versao = v
				} else if !strings.EqualFold(cat.Versao, v) {
					cat.VersaoAmbigua = true
				}
			}
			continue
		}
		var rotulo, id string
		if m := reLinhaSeta.FindStringSubmatch(l); len(m) == 3 {
			rotulo = normalizarEspacosPane(m[1])
			id = strings.ToLower(strings.TrimSpace(m[2]))
		} else if m := reLinhaColunas.FindStringSubmatch(l); len(m) == 3 {
			id = strings.ToLower(strings.TrimSpace(m[1]))
			rotulo = normalizarEspacosPane(m[2])
		} else {
			continue
		}
		ma := reAgyRotulo.FindStringSubmatch(rotulo)
		if len(ma) != 3 {
			continue
		}
		esf := strings.ToLower(strings.TrimSpace(ma[2]))
		if !esforcosValidosPane[esf] || !reIDCanonico.MatchString(id) {
			continue
		}
		chave := strings.ToLower(rotulo)
		cat.Entradas[chave] = append(cat.Entradas[chave], EntradaCatalogoAgy{Modelo: id, Esforco: esf})
	}
	if len(versoes) > 1 {
		cat.VersaoAmbigua = true
		cat.Versao = ""
	}
	return cat
}

// ValidarAssistenciaParcialAgy verifica se um modelo declarado manualmente (`--modelo-observado`
// ou `--modelo-observado-sucessor`) é consistente com a barra visível do `agy` (família, variante
// e esforço) e com a associação inversa do catálogo (quando fornecido), recusando que a declaração
// assistida encubra uma variante distinta da mesma família (ex.: "Gemini Neon Pro (Medium)" vs
// "gemini-4-neon-medium") (C7 R12).
func ValidarAssistenciaParcialAgy(obs ObservacaoModeloPane, modDecl string, cat *CatalogoAgy) (bool, string) {
	seg := strings.TrimSpace(obs.RotuloParcial)
	mod := strings.ToLower(strings.TrimSpace(modDecl))
	if seg == "" || mod == "" {
		return true, ""
	}
	// 1. Verificação inversa no catálogo: se o ID declarado já está associado no catálogo a outro(s)
	// rótulo(s) e nenhum deles coincide com a barra visível, há contradição direta.
	if cat != nil && !cat.VersaoAmbigua && len(cat.Entradas) > 0 {
		chaveObs := strings.ToLower(seg)
		encontrouOutro := ""
		coincide := false
		for rotCat, lista := range cat.Entradas {
			for _, ent := range lista {
				if strings.EqualFold(ent.Modelo, mod) {
					if rotCat == chaveObs {
						coincide = true
					} else if encontrouOutro == "" {
						encontrouOutro = rotCat
					}
				}
			}
		}
		if encontrouOutro != "" && !coincide {
			return false, fmt.Sprintf("modelo declarado %q corresponde ao rótulo %q no catálogo, contradizendo a barra visível %q", modDecl, encontrouOutro, seg)
		}
	}

	// 2. Consistência estrutural entre rótulo visível ("<Família> <Variante...> (<Esforço>)") e ID declarado.
	m := reAgyRotulo.FindStringSubmatch(seg)
	if len(m) != 3 {
		return true, ""
	}
	tokensTela := strings.Fields(strings.ToLower(normalizarEspacosPane(m[1])))
	esfTela := strings.ToLower(strings.TrimSpace(m[2]))
	if len(tokensTela) < 2 {
		return true, ""
	}
	famTela := tokensTela[0]
	varTela := tokensTela[1:]

	famDecl, okFam := central.FamiliaDe(mod)
	if !okFam || !strings.EqualFold(famDecl.Chave, famTela) {
		return false, fmt.Sprintf("modelo declarado %q contradiz a família visível na barra %q", modDecl, seg)
	}
	partesDecl := strings.Split(mod, "-")
	if len(partesDecl) < 2 {
		return false, fmt.Sprintf("modelo declarado %q não comprova variante compatível com %q", modDecl, seg)
	}
	// Remove prefixo da família, tokens numéricos de geração (ex.: "4") e esforço final (se presente).
	restoDecl := partesDecl[1:]
	esfDecl := ""
	if len(restoDecl) > 0 && esforcosValidosPane[restoDecl[len(restoDecl)-1]] {
		esfDecl = restoDecl[len(restoDecl)-1]
		restoDecl = restoDecl[:len(restoDecl)-1]
	}
	if esfDecl != "" && esfTela != "" && !strings.EqualFold(esfDecl, esfTela) {
		return false, fmt.Sprintf("modelo declarado %q (esforço %q) contradiz o esforço visível na barra %q", modDecl, esfDecl, seg)
	}
	// Expande tokens com ponto (ex.: "5.5" -> ["5", "5"]) para comparar versões explícitas da tela
	// de forma exata (ex.: "Claude Opus 5.5 (Medium)" vs "claude-opus-5-5-medium"), recusando outra versão
	// (ex.: "5.4" vs "5-5"). Só ignora dígito de geração no ID declarado (ex.: "4" em "gemini-4-neon-medium")
	// quando o rótulo da tela omite completamente a geração numérica (ex.: "Gemini Neon (Medium)").
	telaTemNumero := false
	var varTelaNorm []string
	for _, tk := range varTela {
		if reNumGeracao.MatchString(tk) {
			telaTemNumero = true
			varTelaNorm = append(varTelaNorm, strings.Split(tk, ".")...)
		} else {
			varTelaNorm = append(varTelaNorm, tk)
		}
	}
	var varDecl []string
	for _, tk := range restoDecl {
		if !telaTemNumero && reNumGeracao.MatchString(tk) {
			continue
		}
		if reNumGeracao.MatchString(tk) {
			varDecl = append(varDecl, strings.Split(tk, ".")...)
		} else {
			varDecl = append(varDecl, tk)
		}
	}
	if len(varDecl) != len(varTelaNorm) {
		return false, fmt.Sprintf("modelo declarado %q (variante %q) contradiz a variante visível na barra %q", modDecl, strings.Join(varDecl, "-"), seg)
	}
	for i := range varTelaNorm {
		if varDecl[i] != varTelaNorm[i] {
			return false, fmt.Sprintf("modelo declarado %q (variante %q) contradiz a variante visível na barra %q", modDecl, strings.Join(varDecl, "-"), seg)
		}
	}
	return true, ""
}

// ExtrairObservacaoDoPane extrai modelo e esforço ativos a partir da região mais recente do pane,
// isolando a gramática por harness, sem copiar o contrato, sem aceitar por prefixo e sem ressuscitar
// linhas antigas quando o rodapé atual estiver truncado, inválido ou ambíguo (C7 R11).
func ExtrairObservacaoDoPane(textoVisivel string, opts OpcoesObservacaoPane) ObservacaoModeloPane {
	limpo := limparANSIPane(textoVisivel)
	linhas := strings.Split(limpo, "\n")
	harness := strings.ToLower(strings.TrimSpace(opts.Harness))

	var blocoAtivo []ObservacaoModeloPane
	chromeAbaixo := 0

	for i := len(linhas) - 1; i >= 0; i-- {
		l := linhas[i]
		if ehLinhaDecorativaPane(l) {
			continue
		}
		obs, ehCandidata := classificarLinhaPane(l, harness, opts)
		if !ehCandidata {
			// Permite pular no máximo 2 linhas explícitas de chrome/atalhos da TUI abaixo
			// do rodapé (ex.: "  ← for agents · ? for shortcuts" no codex-cli 0.180.0),
			// ANTES de tentar recompor quebra de coluna no PTY.
			if len(blocoAtivo) == 0 && chromeAbaixo < 2 && ehLinhaChromeRodapePane(l) {
				chromeAbaixo++
				continue
			}
			if i > 0 {
				if obsWrap, okWrap := juntarQuebraPTY(linhas[i-1], l, harness, opts); okWrap {
					obs, ehCandidata = obsWrap, true
					i-- // consumiu a linha anterior que sofreu quebra de coluna no PTY
				}
			}
		}
		if !ehCandidata {
			// Qualquer linha de conversa ou saída comum na base interrompe imediatamente.
			break
		}
		blocoAtivo = append(blocoAtivo, obs)
	}

	if len(blocoAtivo) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloAusente,
			Motivo: "nenhum rodapé de estado ativo ou rótulo explícito de modelo encontrado no pane",
		}
	}

	// Se a linha mais recente do bloco ativo é inválida ou ambígua, recusa imediatamente sem buscar acima.
	primeiro := blocoAtivo[0]
	if primeiro.Estado == ObsModeloInvalida || primeiro.Estado == ObsModeloAmbigua {
		return primeiro
	}
	if len(blocoAtivo) == 1 {
		return primeiro
	}

	// Múltiplas linhas candidatas adjacentes na região ativa: só aceita se todas concordarem exatamente.
	for _, outro := range blocoAtivo[1:] {
		if outro.Estado == ObsModeloInvalida || outro.Estado == ObsModeloAmbigua {
			return ObservacaoModeloPane{
				Estado: ObsModeloAmbigua,
				Motivo: "múltiplas linhas de estado conflitantes ou inválidas na região ativa do pane",
			}
		}
		if outro.Estado != primeiro.Estado ||
			!strings.EqualFold(outro.Modelo, primeiro.Modelo) ||
			!strings.EqualFold(outro.Esforco, primeiro.Esforco) {
			return ObservacaoModeloPane{
				Estado: ObsModeloAmbigua,
				Motivo: fmt.Sprintf("candidatos conflitantes na região ativa do pane (%q/%q vs %q/%q)",
					primeiro.Modelo, primeiro.Esforco, outro.Modelo, outro.Esforco),
			}
		}
	}
	return primeiro
}

// juntarQuebraPTY recompõe uma única barra de estado quebrada pela largura do PTY (ex.: 80 colunas
// em `hc` headless) sem jamais unir um rodapé completo seguido de linha de conversa.
func juntarQuebraPTY(prev, cur, harness string, opts OpcoesObservacaoPane) (ObservacaoModeloPane, bool) {
	if utf8.RuneCountInString(prev) < 60 || strings.TrimSpace(cur) == "" {
		return ObservacaoModeloPane{}, false
	}
	// Quebra de rodapé Codex:
	// (a) a linha anterior contém · e não é sozinha um rodapé válido completo; OU
	// (b) quebra no meio de palavra do modelo/esforço (ex.: "... · GPT-6.3 Astra me" + "dium"),
	//     onde prev termina sem espaço, cur começa sem espaço com 1-2 tokens curtos sem pontuação
	//     de prosa, prev não tinha esforço válido e a junção completa um rodapé válido com esforço.
	if (harness == "" || harness == "codex") && strings.Contains(prev, "·") {
		prevObs, okPrev := classificarLinhaPane(prev, harness, opts)
		if !okPrev || prevObs.Estado != ObsModeloValida {
			junta := prev + cur
			if obs, ok := classificarLinhaPane(junta, harness, opts); ok {
				return obs, true
			}
		} else if prevObs.Esforco == "" && ehContinuacaoPalavraPTY(prev, cur) {
			junta := prev + cur
			if obs, ok := classificarLinhaPane(junta, harness, opts); ok && obs.Estado == ObsModeloValida && obs.Esforco != "" {
				return obs, true
			}
		}
	}
	// Quebra de rodapé agy: a linha anterior é barra agy e a continuação traz "|" ou fecha "(".
	if (harness == "" || harness == "agy") && ehLinhaRodapeAgy(prev) {
		if strings.Contains(cur, "|") || strings.Count(prev, "(") > strings.Count(prev, ")") {
			junta := prev + cur
			if obs, ok := classificarLinhaPane(junta, harness, opts); ok {
				return obs, true
			}
		}
	}
	return ObservacaoModeloPane{}, false
}

func ehContinuacaoPalavraPTY(prev, cur string) bool {
	if prev == "" || cur == "" {
		return false
	}
	ultPrev, _ := utf8.DecodeLastRuneInString(prev)
	priCur, _ := utf8.DecodeRuneInString(cur)
	if unicode.IsSpace(ultPrev) || unicode.IsSpace(priCur) {
		return false
	}
	if strings.ContainsAny(cur, ":,!?;\"'`<>[]{}()") {
		return false
	}
	tokens := strings.Fields(cur)
	if len(tokens) == 0 || len(tokens) > 2 {
		return false
	}
	for _, tk := range tokens {
		if !reTokenModelo.MatchString(tk) || utf8.RuneCountInString(tk) > 24 {
			return false
		}
	}
	return true
}

func classificarLinhaPane(linha, harness string, opts OpcoesObservacaoPane) (ObservacaoModeloPane, bool) {
	// 1. Rodapé Codex (separado por · com telemetria de contexto/quota).
	if ehLinhaRodapeCodex(linha) {
		if harness != "" && harness != "codex" {
			return ObservacaoModeloPane{}, false
		}
		return parseRodapeCodex(linha), true
	}

	// 2. Rodapé agy (separado por | com Ctx:).
	if ehLinhaRodapeAgy(linha) {
		if harness != "" && harness != "agy" {
			return ObservacaoModeloPane{}, false
		}
		return parseRodapeAgy(linha, opts), true
	}

	// 3. Rótulo explícito no início da linha (sem citação, prompt de shell ou prosa).
	if obs, ok := parseRotuloExplicitoPane(linha); ok {
		return obs, true
	}

	return ObservacaoModeloPane{}, false
}

func ehLinhaRodapeCodex(linha string) bool {
	t := strings.TrimSpace(linha)
	if t == "" || !strings.Contains(t, "·") {
		return false
	}
	// Recusa prompts de conversa, citações ou listas (ex.: "› Copie a linha: Context 4% used · GPT-6.3 Astra medium").
	pri, _ := utf8.DecodeRuneInString(t)
	switch pri {
	case '›', '>', '"', '\'', '`', '$', '#', '-', '*', '•', '│', '|':
		return false
	}
	rawPartes := strings.Split(t, "·")
	var partes []string
	for _, p := range rawPartes {
		s := strings.TrimSpace(p)
		if s != "" {
			partes = append(partes, s)
		}
	}
	if len(partes) < 3 {
		return false
	}
	for _, p := range partes {
		if reTeleCodexSeg.MatchString(p) {
			return true
		}
	}
	return false
}

func contemDigito(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}

func ehSegmentoModeloTruncadoCodex(seg string) bool {
	s := strings.TrimSpace(seg)
	if s == "" || (!strings.Contains(s, "...") && !strings.Contains(s, "…")) {
		return false
	}
	// Caminhos abreviados como "~/…" ou "…" isolado não são modelos truncados.
	if strings.ContainsAny(s, "/~:") {
		return false
	}
	low := strings.ToLower(s)
	for _, pref := range []string{"gpt-", "gpt ", "claude-", "claude ", "gemini-", "gemini ", "deepseek-", "deepseek ", "glm-", "glm ", "kimi-", "kimi "} {
		if strings.HasPrefix(low, pref) {
			return true
		}
	}
	return false
}

func ehSegmentoCandidatoModeloCodex(seg string) bool {
	s := strings.TrimSpace(seg)
	if s == "" || reTeleCodexSeg.MatchString(s) {
		return false
	}
	// Nunca confunde caminho, URL ou chave:valor com modelo.
	if strings.ContainsAny(s, "/~:") {
		return false
	}
	tokens := strings.Fields(s)
	if len(tokens) == 0 {
		return false
	}
	modTokens := tokens
	if len(tokens) >= 2 && esforcosValidosPane[strings.ToLower(tokens[len(tokens)-1])] {
		modTokens = tokens[:len(tokens)-1]
	}
	if len(modTokens) == 0 {
		return false
	}
	cand := strings.ToLower(strings.Join(modTokens, "-"))
	if !contemDigito(cand) {
		return false
	}
	_, ok := central.FamiliaDe(cand)
	return ok
}

func parseRodapeCodex(linha string) ObservacaoModeloPane {
	rawPartes := strings.Split(linha, "·")
	var partes []string
	for _, p := range rawPartes {
		t := strings.TrimSpace(p)
		if t != "" {
			partes = append(partes, t)
		}
	}
	if len(partes) < 3 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: "rodapé Codex truncado sem segmento de modelo",
		}
	}
	// Examina TODOS os segmentos (início, meio ou fim — independente do status_line do usuário),
	// recusando modelo truncado em qualquer posição e múltiplos candidatos na mesma linha (C8 R15).
	var indicesModelo []int
	for i, p := range partes {
		if ehSegmentoModeloTruncadoCodex(p) {
			return ObservacaoModeloPane{
				Estado: ObsModeloInvalida,
				Fonte:  "rodape_codex",
				Motivo: fmt.Sprintf("segmento de modelo truncado no rodapé Codex (%q)", p),
			}
		}
		if ehSegmentoCandidatoModeloCodex(p) {
			indicesModelo = append(indicesModelo, i)
		}
	}
	if len(indicesModelo) > 1 {
		return ObservacaoModeloPane{
			Estado: ObsModeloAmbigua,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("múltiplos candidatos de modelo no mesmo rodapé Codex (%d)", len(indicesModelo)),
		}
	}
	if len(indicesModelo) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("rodapé Codex sem segmento de modelo reconhecível (%q)", partes[len(partes)-1]),
		}
	}
	segModelo := partes[indicesModelo[0]]
	if strings.Contains(segModelo, "...") || strings.Contains(segModelo, "…") {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("segmento de modelo truncado no rodapé Codex (%q)", segModelo),
		}
	}
	tokens := strings.Fields(segModelo)
	if len(tokens) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: "segmento de modelo vazio no rodapé Codex",
		}
	}

	esforco := ""
	modTokens := tokens
	if len(tokens) >= 2 {
		ult := strings.ToLower(tokens[len(tokens)-1])
		if esforcosValidosPane[ult] {
			esforco = ult
			modTokens = tokens[:len(tokens)-1]
		}
	}
	if len(modTokens) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("rodapé Codex sem nome de modelo (%q)", segModelo),
		}
	}
	for _, tk := range modTokens {
		if !reTokenModelo.MatchString(tk) {
			return ObservacaoModeloPane{
				Estado: ObsModeloInvalida,
				Fonte:  "rodape_codex",
				Motivo: fmt.Sprintf("token inválido no modelo do rodapé Codex (%q)", segModelo),
			}
		}
	}
	modeloID := strings.ToLower(strings.Join(modTokens, "-"))
	if !reIDCanonico.MatchString(modeloID) {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("identificador de modelo inválido no rodapé Codex (%q)", segModelo),
		}
	}
	if _, ok := central.FamiliaDe(modeloID); !ok {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: fmt.Sprintf("família não reconhecida no rodapé Codex (%q)", modeloID),
		}
	}
	return ObservacaoModeloPane{
		Estado:  ObsModeloValida,
		Modelo:  modeloID,
		Esforco: esforco,
		Fonte:   "rodape_codex",
	}
}

func ehLinhaRodapeAgy(linha string) bool {
	if !strings.Contains(linha, "|") {
		return false
	}
	partes := strings.Split(linha, "|")
	if len(partes) < 3 {
		return false
	}
	for _, p := range partes {
		if reTeleAgy.MatchString(strings.TrimSpace(p)) {
			return true
		}
	}
	return false
}

func parseRodapeAgy(linha string, opts OpcoesObservacaoPane) ObservacaoModeloPane {
	partes := strings.Split(linha, "|")
	var candidatos []string
	for _, p := range partes {
		t := normalizarEspacosPane(p)
		if t == "" || reTeleAgy.MatchString(t) {
			continue
		}
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "gemini ") || strings.HasPrefix(low, "claude ") ||
			strings.HasPrefix(low, "gpt ") || strings.HasPrefix(low, "gpt-") ||
			strings.HasPrefix(low, "gemini-") {
			candidatos = append(candidatos, t)
		}
	}
	if len(candidatos) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_agy",
			Motivo: "barra do agy sem segmento de modelo reconhecível",
		}
	}
	if len(candidatos) > 1 {
		return ObservacaoModeloPane{
			Estado: ObsModeloAmbigua,
			Fonte:  "rodape_agy",
			Motivo: fmt.Sprintf("múltiplos segmentos de modelo na barra do agy (%v)", candidatos),
		}
	}
	seg := candidatos[0]
	if strings.Contains(seg, "...") || strings.Contains(seg, "…") {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_agy",
			Motivo: fmt.Sprintf("segmento de modelo truncado na barra do agy (%q)", seg),
		}
	}
	m := reAgyRotulo.FindStringSubmatch(seg)
	if len(m) != 3 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_agy",
			Motivo: fmt.Sprintf("formato de modelo/esforço inválido na barra do agy (%q)", seg),
		}
	}
	nome := normalizarEspacosPane(m[1])
	esf := strings.ToLower(strings.TrimSpace(m[2]))
	if !esforcosValidosPane[esf] {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_agy",
			Motivo: fmt.Sprintf("esforço desconhecido na barra do agy (%q)", m[2]),
		}
	}
	famParcial := ""
	switch strings.ToLower(strings.Fields(nome)[0]) {
	case "gemini":
		famParcial = "gemini"
	case "claude":
		famParcial = "claude"
	case "gpt":
		famParcial = "gpt"
	}

	// Sem catálogo oficial verificado para a versão efetivamente identificada do agy,
	// não infere geração ausente (preserva conferência manual assistida / recusa automática).
	versaoObs := strings.TrimSpace(opts.VersaoAgy)
	if opts.CatalogoAgy != nil && opts.CatalogoAgy.VersaoAmbigua {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAmbigua,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			RotuloParcial:  seg,
			Fonte:          "rodape_agy",
			Motivo:         "catálogo do agy contém múltiplas versões conflitantes no mesmo artefato",
		}
	}
	if opts.CatalogoAgy == nil || strings.TrimSpace(opts.CatalogoAgy.Versao) == "" || versaoObs == "" {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			RotuloParcial:  seg,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("barra do agy exibe %q sem geração explícita e sem catálogo com versão própria verificada", seg),
		}
	}
	if !strings.EqualFold(versaoObs, strings.TrimSpace(opts.CatalogoAgy.Versao)) {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			RotuloParcial:  seg,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("versão ativa do agy (%q) não corresponde à versão do artefato de catálogo (%q)", versaoObs, opts.CatalogoAgy.Versao),
		}
	}

	chave := strings.ToLower(seg)
	entradas := opts.CatalogoAgy.Entradas[chave]
	if len(entradas) == 0 {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			RotuloParcial:  seg,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("rótulo %q sem correspondência no catálogo verificado do agy %s", seg, versaoObs),
		}
	}
	if len(entradas) > 1 {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAmbigua,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			RotuloParcial:  seg,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("rótulo %q possui %d correspondências ambíguas no catálogo do agy %s", seg, len(entradas), versaoObs),
		}
	}
	ent := entradas[0]
	if ent.Esforco != "" && !strings.EqualFold(ent.Esforco, esf) {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_agy",
			Motivo: fmt.Sprintf("esforço do catálogo (%q) diverge da barra do agy (%q)", ent.Esforco, esf),
		}
	}
	return ObservacaoModeloPane{
		Estado:         ObsModeloValida,
		Modelo:         strings.ToLower(strings.TrimSpace(ent.Modelo)),
		Esforco:        esf,
		FamiliaParcial: famParcial,
		RotuloParcial:  seg,
		Fonte:          "rodape_agy",
	}
}

func parseRotuloExplicitoPane(linha string) (ObservacaoModeloPane, bool) {
	t := strings.TrimSpace(linha)
	if t == "" {
		return ObservacaoModeloPane{}, false
	}
	// Recusa rótulos citados (markdown quote, aspas, crase, prompt de shell, comentário).
	switch t[0] {
	case '>', '"', '\'', '`', '$', '#', '-', '*':
		return ObservacaoModeloPane{}, false
	}
	m := reRotuloInicio.FindStringSubmatch(t)
	if len(m) != 3 {
		return ObservacaoModeloPane{}, false
	}
	resto := strings.TrimSpace(m[2])
	if resto == "" || strings.Contains(resto, "...") || strings.Contains(resto, "…") {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rotulo_explicito",
			Motivo: fmt.Sprintf("rótulo de modelo truncado ou vazio (%q)", t),
		}, true
	}
	// Não aceita valor entre aspas ou crases (ex.: model: "gpt-6.3-astra").
	if strings.ContainsAny(resto, "\"'`") {
		return ObservacaoModeloPane{}, false
	}
	tokens := strings.Fields(resto)
	if len(tokens) == 0 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rotulo_explicito",
			Motivo: "rótulo de modelo sem valor",
		}, true
	}
	modeloID := strings.ToLower(tokens[0])
	if !reIDCanonico.MatchString(modeloID) {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rotulo_explicito",
			Motivo: fmt.Sprintf("identificador de modelo inválido em rótulo explícito (%q)", tokens[0]),
		}, true
	}
	if _, ok := central.FamiliaDe(modeloID); !ok {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rotulo_explicito",
			Motivo: fmt.Sprintf("família de modelo desconhecida em rótulo explícito (%q)", modeloID),
		}, true
	}
	esforco := ""
	switch len(tokens) {
	case 1:
		// somente modelo
	case 2:
		if km := reEsforcoKv.FindStringSubmatch(tokens[1]); len(km) == 2 && esforcosValidosPane[strings.ToLower(km[1])] {
			esforco = strings.ToLower(km[1])
		} else if esforcosValidosPane[strings.ToLower(tokens[1])] {
			esforco = strings.ToLower(tokens[1])
		} else {
			return ObservacaoModeloPane{
				Estado: ObsModeloInvalida,
				Fonte:  "rotulo_explicito",
				Motivo: fmt.Sprintf("sufixo inesperado no rótulo explícito (%q)", resto),
			}, true
		}
	case 3:
		// aceita "effort: medium" / "esforco: medium" separado por espaço após ":"
		junto := tokens[1] + tokens[2]
		if km := reEsforcoKv.FindStringSubmatch(junto); len(km) == 2 && esforcosValidosPane[strings.ToLower(km[1])] {
			esforco = strings.ToLower(km[1])
		} else {
			return ObservacaoModeloPane{
				Estado: ObsModeloInvalida,
				Fonte:  "rotulo_explicito",
				Motivo: fmt.Sprintf("tokens inesperados no rótulo explícito (%q)", resto),
			}, true
		}
	default:
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rotulo_explicito",
			Motivo: fmt.Sprintf("tokens excessivos no rótulo explícito (%q)", resto),
		}, true
	}
	return ObservacaoModeloPane{
		Estado:  ObsModeloValida,
		Modelo:  modeloID,
		Esforco: esforco,
		Fonte:   "rotulo_explicito",
	}, true
}
