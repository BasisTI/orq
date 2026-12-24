package central

import (
	"regexp"
	"strconv"
	"strings"
)

// ParecerRevisao é o parecer extraído de um relatório de revisão na forma que a transição
// da #148 aplica (S2 R5). O mesmo extrator é usado pelo adaptador passivo da #149, pela
// Store do acompanhamento e pelo validador de relatório da #148, para que veredito e
// contagens que chegam ao coordenador sejam exatamente os que a transição aplica.
type ParecerRevisao struct {
	// Veredito na forma aceita pela transição: aprovada, devolvida, bloqueada ou falhou.
	Veredito string `json:"veredito,omitempty"`
	// Declarados guarda os valores normalizados de cada linha "Veredito:"/"Resultado:" válida.
	Declarados []string `json:"declarados,omitempty"`
	// Achados são as contagens explícitas por severidade (todas as ocorrências precisam concordar).
	Achados *AchadosRevisao `json:"achados,omitempty"`
	// MenorInformado indica se a contagem de menores veio explícita.
	MenorInformado bool `json:"menor_informado,omitempty"`
	// Causa é a causa de retorno declarada, quando pertence ao conjunto controlado.
	Causa string `json:"causa,omitempty"`
	// Erro descreve por que o parecer não pode ser aplicado. Vazio quando aplicável.
	// Valores: veredito_ausente, veredito_invalido, veredito_ambiguo, achados_ausentes,
	// achados_ambiguos, aprovacao_com_achados_impeditivos.
	Erro string `json:"erro,omitempty"`
}

var (
	// Linhas "Veredito:" e "Resultado:" em texto simples e Markdown (`**Veredito:**`, `- **Resultado**: x`).
	reLinhaVereditoParecer = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:(?:\*\*|__|\*)?\s*(veredito|resultado)\s*(?:\*\*|__|\*)?\s*[:—-]|(?:\*\*|__|\*)\s*(veredito|resultado)\s*[:—-]\s*(?:\*\*|__|\*))\s*(.+?)\s*$`)
	// Contagens "bloqueante=N, serio=N, menor=N" em qualquer posição do texto.
	reContagemParecer = regexp.MustCompile(`(?i)bloqueante\s*=\s*(\d+)\s*[,; ]+\s*s[eé]rio\s*=\s*(\d+)(?:\s*[,; ]+\s*menor\s*=\s*(\d+))?`)
	// Linha "Achados: 0" / "Achados: nenhum" (zero explícito sem severidades).
	reAchadosZeroParecer = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:\*\*|__)?achados(?:\*\*|__)?\s*[:=—-]\s*(?:\*\*|__)?\s*(0|zero|nenhum)\s*(?:\*\*|__)?\s*\.?\s*$`)
	// Linha "Causa: codigo" / "Causa de retorno: ci".
	reCausaParecer = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:\*\*|__)?causa(?:\s+de\s+retorno)?(?:\*\*|__)?\s*[:=—-]\s*(?:\*\*|__)?\s*([a-zA-Z_]+)`)
)

// VereditoTransicaoRevisao converte o veredito declarado num relatório de revisão para a forma
// que a transição da #148 aplica. "com achados" e "reprovada" são devoluções; valores truncados
// (ex.: "com") ou livres são recusados.
func VereditoTransicaoRevisao(bruto string) (string, bool) {
	if v, ok := vereditoTransicaoExato(bruto); ok {
		return v, true
	}
	// Aceita complemento explicativo depois do valor ("devolvida (causa codigo)", "com achados — 3 bloqueantes").
	s := strings.TrimSpace(bruto)
	for _, sep := range []string{"(", ";", ",", " — ", " – ", " - ", ":"} {
		if i := strings.Index(s, sep); i > 0 {
			if v, ok := vereditoTransicaoExato(s[:i]); ok {
				return v, true
			}
		}
	}
	return "", false
}

func vereditoTransicaoExato(bruto string) (string, bool) {
	s := strings.TrimSpace(bruto)
	s = strings.Trim(s, "*_`\"' ")
	s = strings.TrimRight(s, ".;,")
	s = strings.Trim(s, "*_`\"' ")
	s = strings.ToLower(strings.Join(strings.Fields(s), " "))
	switch s {
	case "aprovada", "aprovado":
		return "aprovada", true
	case "com achados", "com_achados", "com-achados", "devolvida", "devolvido", "reprovada", "reprovado":
		return "devolvida", true
	case "bloqueada", "bloqueado":
		return "bloqueada", true
	case "falhou", "falha":
		return "falhou", true
	default:
		return "", false
	}
}

// ExtrairParecerRevisao extrai veredito, contagens e causa de um relatório de revisão.
// Qualquer linha "Veredito:" inválida, vereditos válidos incompatíveis entre si, contagens
// divergentes ou aprovação com bloqueante/sério tornam o parecer inaplicável (Erro preenchido).
func ExtrairParecerRevisao(texto string) ParecerRevisao {
	var p ParecerRevisao
	vistos := map[string]bool{}
	for _, m := range reLinhaVereditoParecer.FindAllStringSubmatch(texto, -1) {
		if len(m) < 4 {
			continue
		}
		chave := strings.ToLower(strings.TrimSpace(m[1]))
		if chave == "" {
			chave = strings.ToLower(strings.TrimSpace(m[2]))
		}
		v, ok := VereditoTransicaoRevisao(m[3])
		if !ok {
			if chave == "veredito" && p.Erro == "" {
				p.Erro = "veredito_invalido"
			}
			continue
		}
		p.Declarados = append(p.Declarados, v)
		vistos[v] = true
	}
	if p.Erro == "" {
		switch {
		case len(vistos) == 0:
			p.Erro = "veredito_ausente"
		case len(vistos) > 1:
			p.Erro = "veredito_ambiguo"
		default:
			for v := range vistos {
				p.Veredito = v
			}
		}
	}

	type contagem struct{ b, s, m int }
	var achados []contagem
	for _, m := range reContagemParecer.FindAllStringSubmatch(texto, -1) {
		b, errB := strconv.Atoi(m[1])
		s, errS := strconv.Atoi(m[2])
		if errB != nil || errS != nil {
			continue
		}
		mn := -1
		if len(m) >= 4 && m[3] != "" {
			if v, err := strconv.Atoi(m[3]); err == nil {
				mn = v
			}
		}
		achados = append(achados, contagem{b, s, mn})
	}
	if len(achados) == 0 && reAchadosZeroParecer.MatchString(texto) {
		achados = append(achados, contagem{0, 0, 0})
	}
	if len(achados) > 0 {
		ref := achados[0]
		ambiguo := false
		for _, c := range achados[1:] {
			if c.b != ref.b || c.s != ref.s {
				ambiguo = true
				break
			}
			if c.m >= 0 && ref.m >= 0 && c.m != ref.m {
				ambiguo = true
				break
			}
			if ref.m < 0 && c.m >= 0 {
				ref.m = c.m
			}
		}
		if ambiguo {
			if p.Erro == "" {
				p.Erro = "achados_ambiguos"
			}
		} else {
			a := AchadosRevisao{Bloqueante: ref.b, Serio: ref.s}
			if ref.m >= 0 {
				a.Menor = ref.m
				p.MenorInformado = true
			}
			p.Achados = &a
		}
	}
	if p.Erro == "" && p.Achados == nil {
		p.Erro = "achados_ausentes"
	}
	if p.Erro == "" && p.Veredito == "aprovada" && (p.Achados.Bloqueante > 0 || p.Achados.Serio > 0) {
		p.Erro = "aprovacao_com_achados_impeditivos"
	}
	if m := reCausaParecer.FindStringSubmatch(texto); len(m) == 2 {
		c := strings.ToLower(strings.TrimSpace(m[1]))
		for _, ok := range CausasRetorno {
			if c == ok {
				p.Causa = c
				break
			}
		}
	}
	if p.Erro != "" {
		p.Veredito = ""
	}
	return p
}
