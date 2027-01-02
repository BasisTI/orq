// Package metricas implementa o expositor OpenMetrics/Prometheus próprio do orq servidor
// (sem dependências externas), a instrumentação em processo (HTTP e enriquecedor) e o handler
// HTTP dedicado para /metrics com cache curto e coalescing (US #195).
package metricas

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	ContentTypePrometheus  = "text/plain; version=0.0.4; charset=utf-8"
	ContentTypeOpenMetrics = "application/openmetrics-text; version=1.0.0; charset=utf-8"
)

// LabelsProibidos lista as dimensões de alta cardinalidade ou sensíveis estritamente proibidas
// em /metrics (D4).
var LabelsProibidos = map[string]bool{
	"us":           true,
	"onda_id":      true,
	"pane":         true,
	"workspace":    true,
	"sessao":       true,
	"pr_url":       true,
	"usuario":      true,
	"dono_id":      true,
	"maquina":      true,
	"classe_causa": true,
}

// TipoMetrica define o tipo Prometheus/OpenMetrics de uma família.
type TipoMetrica string

const (
	TipoCounter   TipoMetrica = "counter"
	TipoGauge     TipoMetrica = "gauge"
	TipoHistogram TipoMetrica = "histogram"
)

// Label representa um par chave/valor de dimensão de uma série.
type Label struct {
	Nome  string
	Valor string
}

// Serie representa uma amostra escalar (counter ou gauge).
type Serie struct {
	Labels []Label
	Valor  float64
}

// HistogramaSerie representa uma série de histograma com buckets cumulativos.
type HistogramaSerie struct {
	Labels     []Label
	Limites    []float64
	Cumulativo []int64 // mesmo tamanho de Limites; +Inf é Count
	Count      int64
	Sum        float64
}

// Familia agrupa séries sob o mesmo nome de métrica.
type Familia struct {
	Nome        string
	Tipo        TipoMetrica
	Help        string
	Series      []Serie
	Histogramas []HistogramaSerie
}

// NegociarFormato decide entre OpenMetrics 1.0 e Prometheus 0.0.4 a partir do cabeçalho Accept,
// respeitando pesos q= (ex.: application/openmetrics-text;q=0 não seleciona OpenMetrics).
func NegociarFormato(accept string) (openMetrics bool, contentType string) {
	if strings.TrimSpace(accept) == "" {
		return false, ContentTypePrometheus
	}
	qOM := -1.0
	qProm := -1.0
	for _, parte := range strings.Split(accept, ",") {
		partes := strings.Split(parte, ";")
		media := strings.ToLower(strings.TrimSpace(partes[0]))
		if media == "" {
			continue
		}
		q := 1.0
		for _, p := range partes[1:] {
			k, v, ok := strings.Cut(p, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
				continue
			}
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				q = parsed
			}
		}
		if q < 0 {
			q = 0
		}
		switch media {
		case "application/openmetrics-text":
			if q > qOM {
				qOM = q
			}
		case "text/plain", "*/*":
			if q > qProm {
				qProm = q
			}
		}
	}
	if qOM > 0 && qOM >= qProm {
		return true, ContentTypeOpenMetrics
	}
	return false, ContentTypePrometheus
}

// Formatar serializa as famílias em formato texto Prometheus 0.0.4 ou OpenMetrics 1.0 com
// ordenação determinística e escaping estrito.
func Formatar(familias []Familia, openMetrics bool) []byte {
	fams := make([]Familia, len(familias))
	copy(fams, familias)
	sort.Slice(fams, func(i, j int) bool { return fams[i].Nome < fams[j].Nome })

	var buf bytes.Buffer
	for _, f := range fams {
		if len(f.Series) == 0 && len(f.Histogramas) == 0 {
			continue
		}
		metaNome := f.Nome
		if openMetrics && f.Tipo == TipoCounter {
			metaNome = strings.TrimSuffix(metaNome, "_total")
		}
		fmt.Fprintf(&buf, "# HELP %s %s\n", metaNome, escaparHelp(f.Help))
		fmt.Fprintf(&buf, "# TYPE %s %s\n", metaNome, string(f.Tipo))

		if f.Tipo == TipoHistogram {
			hs := make([]HistogramaSerie, len(f.Histogramas))
			copy(hs, f.Histogramas)
			sort.Slice(hs, func(i, j int) bool {
				return chaveLabels(hs[i].Labels) < chaveLabels(hs[j].Labels)
			})
			for _, h := range hs {
				lbls := ordenarLabels(h.Labels)
				for idx, lim := range h.Limites {
					var c int64
					if idx < len(h.Cumulativo) {
						c = h.Cumulativo[idx]
					}
					bLabels := append(append([]Label(nil), lbls...), Label{Nome: "le", Valor: formatarFloat(lim)})
					fmt.Fprintf(&buf, "%s_bucket%s %d\n", f.Nome, formatarLabels(bLabels), c)
				}
				infLabels := append(append([]Label(nil), lbls...), Label{Nome: "le", Valor: "+Inf"})
				fmt.Fprintf(&buf, "%s_bucket%s %d\n", f.Nome, formatarLabels(infLabels), h.Count)
				fmt.Fprintf(&buf, "%s_sum%s %s\n", f.Nome, formatarLabels(lbls), formatarFloat(h.Sum))
				fmt.Fprintf(&buf, "%s_count%s %d\n", f.Nome, formatarLabels(lbls), h.Count)
			}
			continue
		}

		ss := make([]Serie, len(f.Series))
		copy(ss, f.Series)
		sort.Slice(ss, func(i, j int) bool {
			return chaveLabels(ss[i].Labels) < chaveLabels(ss[j].Labels)
		})
		for _, s := range ss {
			lbls := ordenarLabels(s.Labels)
			fmt.Fprintf(&buf, "%s%s %s\n", f.Nome, formatarLabels(lbls), formatarFloat(s.Valor))
		}
	}
	if openMetrics {
		buf.WriteString("# EOF\n")
	}
	return buf.Bytes()
}

func ordenarLabels(in []Label) []Label {
	if len(in) == 0 {
		return nil
	}
	out := make([]Label, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool { return out[i].Nome < out[j].Nome })
	return out
}

func chaveLabels(in []Label) string {
	if len(in) == 0 {
		return ""
	}
	ord := ordenarLabels(in)
	var b strings.Builder
	for i, l := range ord {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(l.Nome)
		b.WriteByte('=')
		b.WriteString(l.Valor)
	}
	return b.String()
}

func formatarLabels(in []Label) string {
	if len(in) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, l := range in {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(l.Nome)
		b.WriteString(`="`)
		b.WriteString(escaparValorLabel(l.Valor))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func escaparValorLabel(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			// descarta CR para não quebrar linha no formato texto
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func escaparHelp(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func formatarFloat(v float64) string {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	if math.IsInf(v, -1) {
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// ConstruirHistograma converte amostras brutas em uma HistogramaSerie com buckets cumulativos.
func ConstruirHistograma(labels []Label, limites []float64, valores []float64) HistogramaSerie {
	cum := make([]int64, len(limites))
	var sum float64
	for _, v := range valores {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		sum += v
		for i, lim := range limites {
			if v <= lim {
				cum[i]++
			}
		}
	}
	return HistogramaSerie{
		Labels:     labels,
		Limites:    limites,
		Cumulativo: cum,
		Count:      int64(len(valores)),
		Sum:        sum,
	}
}
