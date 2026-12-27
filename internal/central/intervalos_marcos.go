package central

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// MedidaFase mantém a união de pares comprovados separada de estimativas.
// Zero é um par válido. Sem nenhum par o ponteiro permanece nulo.
type MedidaFase struct {
	Segundos    *int64 `json:"segundos"`
	EstimativaS *int64 `json:"estimativa_s"`
	Pares       int    `json:"pares"`
	Lacunas     int    `json:"lacunas"`
}

type TemposMarcos struct {
	OndaID              int64           `json:"onda_id"`
	Execucao            MedidaFase      `json:"execucao"`
	Planejamento        MedidaFase      `json:"planejamento"`
	Revisao             MedidaFase      `json:"revisao"`
	Espera              MedidaFase      `json:"espera"`
	EntregaAteTransicao MedidaFase      `json:"entrega_ate_transicao"`
	Marcos              []InstanteMarco `json:"marcos"`
}

type InstanteMarco struct {
	Tipo         string  `json:"tipo"`
	Causa        *string `json:"causa,omitempty"`
	Papel        string  `json:"papel"`
	Rodada       int     `json:"rodada"`
	Referencia   string  `json:"referencia"`
	OrigemEm     *string `json:"origem_em"`
	ObservadoEm  string  `json:"observado_em"`
	ModificadoEm *string `json:"mtime_estimado_em,omitempty"`
	TransicaoEm  *string `json:"transicao_em,omitempty"`
}

type complementoMarco struct{ mtime, transicao *string }

type acumuladorFase struct {
	reais, estimados []intervalo
	lacunas          int
}

func (a *acumuladorFase) medir() MedidaFase {
	return MedidaFase{uniaoIntervalos(a.reais), uniaoIntervalos(a.estimados), len(a.reais) + len(a.estimados), a.lacunas}
}

func (a *acumuladorFase) par(inicio, fim *InstanteMarco) {
	if inicio == nil || fim == nil {
		a.lacunas++
		return
	}
	estimado := false
	instante := func(m *InstanteMarco) (time.Time, bool) {
		v := m.OrigemEm
		if v == nil {
			v = m.ModificadoEm
			estimado = true
		}
		if v == nil {
			return time.Time{}, false
		}
		t, err := time.Parse(time.RFC3339, *v)
		obs, e := time.Parse(time.RFC3339, m.ObservadoEm)
		return t, err == nil && e == nil && !t.After(obs)
	}
	x, ok := instante(inicio)
	y, ok2 := instante(fim)
	if !ok || !ok2 || y.Before(x) {
		a.lacunas++
		return
	}
	iv := intervalo{x, y}
	if estimado {
		a.estimados = append(a.estimados, iv)
	} else {
		a.reais = append(a.reais, iv)
	}
}

func temposMarcos(evs []EventoTelemetria, extras map[int64]complementoMarco) []TemposMarcos {
	porOnda := map[int64][]InstanteMarco{}
	for _, e := range esperasSemDuplicatas(evs) {
		r := 0
		if e.Rodada != nil {
			r = *e.Rodada
		}
		x := extras[e.ID]
		porOnda[e.OndaID] = append(porOnda[e.OndaID], InstanteMarco{e.Tipo, e.Causa, strVal(e.Papel), r, strVal(e.Referencia), e.OrigemEm, e.ObservadoEm, x.mtime, x.transicao})
	}
	var out []TemposMarcos
	for onda, ms := range porOnda {
		type identidade struct {
			papel, ref string
			rodada     int
		}
		grupos := map[identidade]map[string][]*InstanteMarco{}
		var exec, plan, rev, espera, tr acumuladorFase
		for i := range ms {
			m := &ms[i]
			k := identidade{m.Papel, m.Referencia, m.Rodada}
			if grupos[k] == nil {
				grupos[k] = map[string][]*InstanteMarco{}
			}
			grupos[k][m.Tipo] = append(grupos[k][m.Tipo], m)
			if m.Tipo == "relatorio_disponivel" || m.Tipo == "revisao_fim" {
				if m.TransicaoEm != nil {
					tr.par(m, &InstanteMarco{OrigemEm: m.TransicaoEm, ObservadoEm: *m.TransicaoEm})
				} else if m.Papel != "planejamento" {
					tr.lacunas++
				}
			}
		}
		// Uma implementação pode ser enviada antes de haver URL de PR.
		// O mesmo início comprovado serve a cada entrega dessa reserva.
		for k, g := range grupos {
			if !strings.HasPrefix(k.ref, "res:") || strings.Count(k.ref, ":") != 2 {
				continue
			}
			base := k
			base.ref = k.ref[:strings.LastIndexByte(k.ref, ':')]
			principal := grupos[base]
			if len(g["revisao_fim"]) == 1 && len(g["revisao_inicio"]) == 0 && len(principal["revisao_inicio"]) == 1 {
				g["revisao_inicio"] = principal["revisao_inicio"]
				principal["entrega_por_pr"] = g["revisao_fim"]
			}
			if len(g["relatorio_disponivel"]) == 1 && len(g["despacho"]) == 0 && len(principal["despacho"]) == 1 {
				g["despacho"] = principal["despacho"]
				principal["entrega_por_pr"] = g["relatorio_disponivel"]
			}
		}
		for k, g := range grupos {
			par := func(a *acumuladorFase, i, f string) {
				if len(g[i])+len(g[f]) == 0 {
					return
				}
				if ((k.rodada < 1 || k.papel == "") && !(i == "bloqueio" && strings.HasPrefix(k.ref, "pend:"))) || len(g[i]) != 1 || len(g[f]) != 1 {
					a.lacunas++
					return
				}
				a.par(g[i][0], g[f][0])
			}
			par(&espera, "bloqueio", "retomada")
			if len(g["despacho"]) == 0 || g["despacho"][0].Referencia == k.ref {
				par(&espera, "elegivel", "despacho")
			}
			if len(g["entrega_por_pr"]) == 0 {
				par(&rev, "revisao_inicio", "revisao_fim")
			}
			switch k.papel {
			case "planejamento":
				par(&plan, "despacho", "relatorio_disponivel")
			case "implementacao":
				if len(g["entrega_por_pr"]) == 0 {
					par(&exec, "despacho", "relatorio_disponivel")
				}
			case "":
				if len(g["despacho"])+len(g["relatorio_disponivel"]) > 0 {
					exec.lacunas++
					plan.lacunas++
				}
			}
		}
		out = append(out, TemposMarcos{onda, exec.medir(), plan.medir(), rev.medir(), espera.medir(), tr.medir(), ms})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OndaID < out[j].OndaID })
	return out
}

func ordemMarco(tipo string) int {
	switch tipo {
	case "elegivel", "bloqueio":
		return 0
	case "despacho", "revisao_inicio", "resposta":
		return 1
	case "fim_testes":
		return 2
	}
	return 3
}

func compativelMarco(a, b EventoTelemetria) bool {
	if a.OndaID != b.OndaID || a.Papel != nil && b.Papel != nil && *a.Papel != *b.Papel || a.Rodada != nil && b.Rodada != nil && *a.Rodada != *b.Rodada {
		return false
	}
	ra, rb := strVal(a.Referencia), strVal(b.Referencia)
	if ra == rb {
		return true
	}
	// A PR pode nascer durante a execução. Uma abertura já qualificada
	// jamais é reaproveitada por outra PR da mesma reserva.
	return strings.HasPrefix(ra, "res:") && strings.Count(ra, ":") == 1 && strings.HasPrefix(rb, ra+":") && len(rb) == len(ra)+65
}

// Clientes anteriores identificam a mesma pendência pelo ID sem o prefixo
// de onda. Preserva a série explícita sem contar uma segunda espera.
func esperasSemDuplicatas(evs []EventoTelemetria) []EventoTelemetria {
	type chave struct {
		onda       int64
		projeto    string
		ref, ciclo int
		id         string
	}
	legadas := map[chave]bool{}
	for _, e := range evs {
		if e.Tipo == "bloqueio" && !strings.HasPrefix(e.Chave, "auto:") && e.Referencia != nil {
			legadas[chave{e.OndaID, e.Projeto, e.Ref, e.Ciclo, fmt.Sprintf("pend:%d:%s", e.OndaID, *e.Referencia)}] = true
		}
	}
	if len(legadas) == 0 {
		return evs
	}
	out := make([]EventoTelemetria, 0, len(evs))
	for _, e := range evs {
		if strings.HasPrefix(e.Chave, "auto:") && legadas[chave{e.OndaID, e.Projeto, e.Ref, e.Ciclo, strVal(e.Referencia)}] {
			continue
		}
		out = append(out, e)
	}
	return out
}
