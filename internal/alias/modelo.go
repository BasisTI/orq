// Package alias implementa a seleção, emissão e validação do contrato JSON de execução
// a partir de orquestrador.toml (+ orquestrador.local.toml).
package alias

import (
	"regexp"
	"strings"
)

const (
	// VersaoContrato é a versão atual do contrato JSON emitido e validado.
	VersaoContrato = "1.0"
	// PoliticaPadrao é o identificador padrão da política de seleção.
	PoliticaPadrao = "separacao-familias-v1"
)

// Códigos de saída compatíveis com selecionar-alias.py.
const (
	ExitOK             = 0
	ExitUsoOuConfig    = 2
	ExitIndisponivel   = 3
	ExitParInvalido    = 4
	ExitPaneDivergente = 5
	ExitDespachoStale  = 6
)

var (
	politicasConhecidas = map[string]bool{
		"separacao-familias-v1": true,
	}

	familiasConhecidas = map[string]bool{
		"gemini":   true,
		"gpt":      true,
		"claude":   true,
		"deepseek": true,
		"glm":      true,
		"kimi-k3":  true,
	}

	reSHA        = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	reHashPol    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	reSplitToken = regexp.MustCompile(`[-_.]`)
)

type padraoFamilia struct {
	re      *regexp.Regexp
	familia string
}

// padroesModeloFamilia mapeia identificadores completos de modelos conhecidos para sua família canônica.
var padroesModeloFamilia = []padraoFamilia{
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?google/|opencode(?:-go)?/)?gemini-[0-9]+(?:\.[0-9]+)?-neon(?:-(?:low|medium|high|xhigh))?$`),
		familia: "gemini",
	},
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?openai/|opencode(?:-go)?/)?gpt-[0-9]+(?:\.[0-9]+)?-(?:sol|astra)(?:-(?:low|medium|high|xhigh))?$`),
		familia: "gpt",
	},
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?anthropic/|opencode(?:-go)?/)?claude-(?:fable|sonnet|opus)-[0-9]+(?:[.-][0-9]+)*(?:-[0-9]{8})?(?:-(?:low|medium|high|xhigh))?$`),
		familia: "claude",
	},
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?deepseek/|opencode(?:-go)?/)?deepseek-(?:r[0-9]+|v[0-9]+(?:\.[0-9]+)?|chat|reasoner|coder)(?:-[a-z0-9.]+)*$`),
		familia: "deepseek",
	},
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?(?:zhipu|z-ai|zai)/|opencode(?:-go)?/)?glm-[0-9]+(?:\.[0-9]+)?(?:-[a-z0-9.]+)*$`),
		familia: "glm",
	},
	{
		re:      regexp.MustCompile(`(?i)^(?:(?:openrouter/)?moonshotai/|opencode(?:-go)?/)?kimi-k3\.2-flash(?:-(?:low|medium|high|xhigh))?$`),
		familia: "kimi-k3",
	},
}

// tokensFamiliaCruzada impede falsos positivos em sufixos livres (ex.: deepseek-v3-neon ou glm-5-astra).
var tokensFamiliaCruzada = map[string]map[string]bool{
	"deepseek": {"neon": true, "astra": true, "sol": true, "claude": true, "opus": true, "sonnet": true, "fable": true, "glm": true, "gemini": true, "gpt": true, "kimi": true},
	"glm":      {"neon": true, "astra": true, "sol": true, "claude": true, "opus": true, "sonnet": true, "fable": true, "deepseek": true, "gemini": true, "gpt": true, "kimi": true},
	"kimi-k3":  {"neon": true, "astra": true, "sol": true, "claude": true, "opus": true, "sonnet": true, "fable": true, "deepseek": true, "gemini": true, "gpt": true, "glm": true},
}

// InferirFamiliaDoModelo retorna a família canônica de um modelo conhecido, ou "" se desconhecido/ambíguo.
func InferirFamiliaDoModelo(modelo string) string {
	texto := strings.TrimSpace(modelo)
	if texto == "" {
		return ""
	}
	casadas := map[string]bool{}
	for _, p := range padroesModeloFamilia {
		if p.re.MatchString(texto) {
			casadas[p.familia] = true
		}
	}
	if len(casadas) != 1 {
		return ""
	}
	var familia string
	for f := range casadas {
		familia = f
	}
	if proibidos, ok := tokensFamiliaCruzada[familia]; ok {
		semPrefixo := texto
		if idx := strings.LastIndex(texto, "/"); idx >= 0 {
			semPrefixo = texto[idx+1:]
		}
		semPrefixo = strings.ToLower(semPrefixo)
		for _, tok := range reSplitToken.Split(semPrefixo, -1) {
			if proibidos[tok] {
				return ""
			}
		}
	}
	return familia
}

// normalizarFamiliaAlias traduz apelidos equivalentes vindos da Central/worker
// ("kimi" -> "kimi-k3", "chatglm" -> "glm") para o identificador usado pelo seletor.
func normalizarFamiliaAlias(s string) string {
	f := strings.ToLower(strings.TrimSpace(s))
	switch f {
	case "kimi":
		return "kimi-k3"
	case "chatglm":
		return "glm"
	default:
		return f
	}
}
