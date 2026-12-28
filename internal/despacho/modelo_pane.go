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
	Fonte          string // "rodape_codex" | "rodape_agy" | "rotulo_explicito"
	Motivo         string // diagnóstico curto quando Estado != ObsModeloValida
}

// EntradaCatalogoAgy associa um rótulo de barra do agy a um ID canônico e esforço verificados.
type EntradaCatalogoAgy struct {
	Modelo  string
	Esforco string
}

// CatalogoAgy guarda o mapeamento oficial (sem rede) de rótulos da barra do agy para uma versão
// efetivamente identificada (ex.: saída de `agy models` para agy 1.6.4).
// Se mais de uma entrada corresponder ao mesmo rótulo, o parser recusa como ambíguo.
type CatalogoAgy struct {
	Versao   string
	Entradas map[string][]EntradaCatalogoAgy // chave: rótulo normalizado em minúsculas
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
	reTeleCodex    = regexp.MustCompile(`(?i)\b(?:context\s+[0-9]+(?:\.[0-9]+)?%\s+used|weekly\s+[0-9]+(?:\.[0-9]+)?%\s+left|5h\s+[0-9]+(?:\.[0-9]+)?%\s+left|[0-9]+(?:\.[0-9]+)?%\s+(?:used|left))\b`)
	reTeleAgy      = regexp.MustCompile(`(?i)^ctx\s*:`)
	reChromeRodape = regexp.MustCompile(`(?i)^(?:(?:←|→|↑|↓|ctrl\+[a-z]|alt\+[a-z]|shift\+[a-z]|tab|esc|enter|\?)\s+(?:for\s+(?:agents|shortcuts|commands|help)|to\s+(?:interrupt|cancel|exit|quit|edit|submit|send)|cycles?\s+\w+)(?:\s*[·|•]\s*)?)+$`)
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

// ParseCatalogoAgyModels constrói um CatalogoAgy offline a partir da saída textual de `agy models`
// (sem rede e sem subprocesso). Aceita linhas no formato "<id> ... <Nome> (<Esforço>)" ou
// "<Nome> (<Esforço>) -> <id>". Entradas duplicadas para o mesmo rótulo são acumuladas para que
// o parser detecte e recuse ambiguidade.
func ParseCatalogoAgyModels(versao, saida string) *CatalogoAgy {
	cat := &CatalogoAgy{
		Versao:   strings.TrimSpace(versao),
		Entradas: map[string][]EntradaCatalogoAgy{},
	}
	reLinhaSeta := regexp.MustCompile(`^(.+?)\s*->\s*([a-z0-9._-]+)\s*$`)
	reLinhaColunas := regexp.MustCompile(`^([a-z][a-z0-9._-]+)\s+(.+?\([A-Za-z]+\))\s*$`)
	for _, raw := range strings.Split(limparANSIPane(saida), "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "#") {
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
	return cat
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
	if utf8.RuneCountInString(prev) < 72 || strings.TrimSpace(cur) == "" {
		return ObservacaoModeloPane{}, false
	}
	// Quebra de rodapé Codex: a linha anterior contém · e não é sozinha um rodapé válido completo.
	if (harness == "" || harness == "codex") && strings.Contains(prev, "·") {
		if prevObs, okPrev := classificarLinhaPane(prev, harness, opts); !okPrev || prevObs.Estado != ObsModeloValida {
			junta := prev + cur
			if obs, ok := classificarLinhaPane(junta, harness, opts); ok {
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
	if !strings.Contains(linha, "·") {
		return false
	}
	partes := strings.Split(linha, "·")
	if len(partes) < 2 {
		return false
	}
	for _, p := range partes {
		if reTeleCodex.MatchString(strings.TrimSpace(p)) {
			return true
		}
	}
	return false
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
	if len(partes) < 2 {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: "rodapé Codex truncado sem segmento de modelo",
		}
	}
	segModelo := partes[len(partes)-1]
	// Se o último segmento ainda for telemetria (ex.: rodapé cortado antes do modelo), é inválido.
	if reTeleCodex.MatchString(segModelo) {
		return ObservacaoModeloPane{
			Estado: ObsModeloInvalida,
			Fonte:  "rodape_codex",
			Motivo: "rodapé Codex truncado sem segmento final de modelo",
		}
	}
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
	if opts.CatalogoAgy == nil || strings.TrimSpace(opts.CatalogoAgy.Versao) == "" || versaoObs == "" {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("barra do agy exibe %q sem geração explícita e sem catálogo verificado para a versão ativa", seg),
		}
	}
	if !strings.EqualFold(versaoObs, strings.TrimSpace(opts.CatalogoAgy.Versao)) {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("versão ativa do agy (%q) não corresponde ao catálogo verificado (%q)", versaoObs, opts.CatalogoAgy.Versao),
		}
	}

	chave := strings.ToLower(seg)
	entradas := opts.CatalogoAgy.Entradas[chave]
	if len(entradas) == 0 {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAusente,
			Esforco:        esf,
			FamiliaParcial: famParcial,
			Fonte:          "rodape_agy",
			Motivo:         fmt.Sprintf("rótulo %q sem correspondência no catálogo verificado do agy %s", seg, versaoObs),
		}
	}
	if len(entradas) > 1 {
		return ObservacaoModeloPane{
			Estado:         ObsModeloAmbigua,
			Esforco:        esf,
			FamiliaParcial: famParcial,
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
