package central

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LimiteModelo é o tamanho máximo, em runas, do id do modelo e do esforço.
const LimiteModelo = 80

// validarModelo recusa modelo ou esforço vazio, com espaço, com caractere de controle ou acima de LimiteModelo.
func validarModelo(nome string, v *string) error {
	if v == nil {
		return nil
	}
	if strings.TrimSpace(*v) == "" || temControle(*v) || strings.ContainsFunc(*v, unicode.IsSpace) || utf8.RuneCountInString(*v) > LimiteModelo {
		return uso(fmt.Sprintf("%s inválido", nome), fmt.Sprintf("use uma palavra sem espaço nem caractere de controle, de até %d caracteres", LimiteModelo))
	}
	return nil
}

// FamiliaModelo é a marca de um modelo, derivada do prefixo do id (US #81).
type FamiliaModelo struct {
	Chave string // "claude", "gpt"…; vazia quando o prefixo é desconhecido
	Nome  string // "Claude", "GPT"…
	Letra string // letra do selo no terminal e na web sem ícone
}

// nomeBaseModelo remove espaços e prefixos de provedor separados por '/'
// (ex.: "opencode-go/deepseek-v4.1-flash" -> "deepseek-v4.1-flash",
// "openrouter/z-ai/glm-5" -> "glm-5").
func nomeBaseModelo(id string) string {
	s := strings.TrimSpace(id)
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// familias na ordem em que o nome-base é testado.
var familias = []struct {
	prefixos []string
	exatos   []string
	FamiliaModelo
}{
	{[]string{"claude-"}, nil, FamiliaModelo{"claude", "Claude", "C"}},
	{[]string{"gpt-"}, nil, FamiliaModelo{"gpt", "GPT", "O"}}, // O de OpenAI: o G ficaria ambíguo com GLM e Gemini
	{[]string{"deepseek-"}, []string{"deepseek"}, FamiliaModelo{"deepseek", "DeepSeek", "D"}},
	{[]string{"glm-", "chatglm-"}, []string{"glm", "chatglm"}, FamiliaModelo{"glm", "GLM", "Z"}}, // Z de Z.ai
	{[]string{"kimi-"}, []string{"kimi"}, FamiliaModelo{"kimi", "Kimi", "K"}},
	{[]string{"gemini-"}, nil, FamiliaModelo{"gemini", "Gemini", "G"}},
}

// FamiliaDe devolve a família do id do modelo, sem diferenciar maiúsculas e ignorando prefixos
// de provedor separados por '/'. ok é falso para prefixo desconhecido: a tela mostra só o texto,
// sem selo nem ícone.
func FamiliaDe(id string) (f FamiliaModelo, ok bool) {
	l := strings.ToLower(nomeBaseModelo(id))
	if l == "" {
		return FamiliaModelo{}, false
	}
	for _, c := range familias {
		for _, p := range c.prefixos {
			if strings.HasPrefix(l, p) {
				return c.FamiliaModelo, true
			}
		}
		for _, e := range c.exatos {
			if l == e {
				return c.FamiliaModelo, true
			}
		}
	}
	return FamiliaModelo{}, false
}

// ModeloCurto remove o prefixo de provedor (`opencode-go/deepseek-v4.1-flash` vira
// `deepseek-v4.1-flash`) e o prefixo `claude-` (`claude-fable-5-2` vira `fable-5-2`): o nome da
// marca já está no selo. Os outros ids ficam com o nome-base inteiro (`gpt-5.5`, `glm-5`), onde
// o prefixo é parte do nome que a pessoa conhece.
func ModeloCurto(id string) string {
	base := nomeBaseModelo(id)
	if base == "" {
		return id
	}
	if len(base) > len("claude-") && strings.EqualFold(base[:len("claude-")], "claude-") {
		return base[len("claude-"):]
	}
	return base
}

// RotuloModelo é o texto `fable-5-2 medium` (modelo curto e esforço, se houver), sem selo.
func RotuloModelo(modelo string, esforco *string) string {
	s := ModeloCurto(modelo)
	if esforco != nil && *esforco != "" {
		s += " " + *esforco
	}
	return s
}

// NormalizarFamilia reduz aliases/variantes contratuais de família para a chave canônica
// usada pela Central e pela apresentação (ex.: "kimi-k3" -> "kimi", "chatglm" -> "glm").
func NormalizarFamilia(familia string) string {
	f := strings.ToLower(strings.TrimSpace(familia))
	switch f {
	case "kimi-k3":
		return "kimi"
	case "chatglm":
		return "glm"
	default:
		return f
	}
}

// FamiliasEquivalentes informa se dois identificadores de família representam a mesma marca
// (ex.: "kimi" e "kimi-k3", "glm" e "chatglm").
func FamiliasEquivalentes(a, b string) bool {
	na, nb := NormalizarFamilia(a), NormalizarFamilia(b)
	return na != "" && na == nb
}
