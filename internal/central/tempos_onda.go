package central

import (
	"cmp"
	"slices"
	"time"
)

type MedidaUS struct {
	Duracao        *time.Duration
	Pares, Lacunas int
}

type TemposUS struct {
	Decorrido, Espera, Execucao, Planejamento, Revisao MedidaUS
	Situacao                                           string
}

type marcoUS struct {
	EventoTelemetria
	t time.Time
}

type acumuladorUS struct {
	intervalos []intervalo
	lacunas    int
}

func (a *acumuladorUS) medida() MedidaUS {
	m := MedidaUS{Pares: len(a.intervalos), Lacunas: a.lacunas}
	if m.Pares > 0 {
		var d time.Duration
		for _, iv := range fundirIntervalos(a.intervalos) {
			d += iv.fim.Sub(iv.inicio)
		}
		m.Duracao = &d
	}
	return m
}

func papelMarco(m marcoUS) string {
	if m.Papel != nil {
		return *m.Papel
	}
	return ""
}

// Com rodada ou papel omitido, só uma abertura compatível permite medir.
// Um despacho encerra a fila e pode abrir trabalho, em categorias distintas.
func parearMarcos(ms []marcoUS, inicio, fim string, registrar func(marcoUS, *intervalo)) {
	var abertos []marcoUS
	porPR := map[int64]bool{}
	for _, m := range ms {
		if m.Tipo != inicio && m.Tipo != fim {
			continue
		}
		if inicio == "despacho" && papelMarco(m) == "revisao" {
			continue
		}
		if m.t.IsZero() {
			registrar(m, nil)
			continue
		}
		if m.Tipo == inicio {
			abertos = append(abertos, m)
			continue
		}
		melhor, pontos, empate := -1, -1, false
		for i, a := range abertos {
			if a.Ciclo != m.Ciclo || !compativelMarco(a.EventoTelemetria, m.EventoTelemetria) {
				continue
			}
			n := 0
			if a.Rodada != nil && m.Rodada != nil {
				n++
			}
			if a.Papel != nil && m.Papel != nil {
				n++
			}
			// O início da própria PR precede o genérico da reserva.
			if strVal(a.Referencia) == strVal(m.Referencia) {
				n += 3
			}
			if n > pontos {
				melhor, pontos, empate = i, n, false
			} else if n == pontos {
				empate = true
			}
		}
		if melhor < 0 || empate {
			registrar(m, nil)
			continue
		}
		a := abertos[melhor]
		// A #171 pode ligar várias entregas à reserva anterior à criação
		// das PRs. A união dos intervalos conta o trecho comum uma vez.
		if (fim == "relatorio_disponivel" || fim == "revisao_fim") && strVal(a.Referencia) != strVal(m.Referencia) {
			porPR[a.ID] = true
		} else {
			abertos = slices.Delete(abertos, melhor, melhor+1)
		}
		if a.Papel == nil {
			a.Papel = m.Papel
		}
		registrar(a, &intervalo{inicio: a.t, fim: m.t})
	}
	for _, a := range abertos {
		if !porPR[a.ID] {
			registrar(a, nil)
		}
	}
}

func (a *acumuladorUS) registrar(_ marcoUS, iv *intervalo) {
	if iv == nil {
		a.lacunas++
	} else {
		a.intervalos = append(a.intervalos, *iv)
	}
}

func temposDaPassagem(p *passagem, limite time.Time, encerrada bool, evs []EventoTelemetria) TemposUS {
	var r TemposUS
	fim := limite
	switch p.Status {
	case "done":
		fim = p.conclusao
	case "":
		fim = time.Time{}
	default:
		if encerrada {
			r.Situacao = "interrompida"
		} else {
			r.Situacao = "em andamento"
		}
	}
	if !p.entrada.IsZero() && !fim.Before(p.entrada) && (limite.IsZero() || !fim.After(limite)) {
		d := fim.Sub(p.entrada)
		r.Decorrido = MedidaUS{Duracao: &d, Pares: 1}
	} else {
		r.Decorrido.Lacunas++
	}
	var ms []marcoUS
	vistos := map[int64]bool{}
	for _, e := range esperasSemDuplicatas(evs) {
		if e.OndaID != p.OndaID || e.Projeto != p.Projeto || e.Ref != p.Ref || vistos[e.ID] {
			continue
		}
		vistos[e.ID] = true
		// instanteEvento rejeita entregas automáticas sem origem.
		// O mtime estimado não participa da medida exibida.
		t, ok := instanteEvento(e)
		if e.OrigemEm != nil {
			obs, err := time.Parse(time.RFC3339, e.ObservadoEm)
			ok = ok && *e.OrigemEm != "" && err == nil && !t.After(obs)
		}
		if !ok || p.entrada.IsZero() || t.Before(p.entrada) || (!limite.IsZero() && t.After(limite)) {
			t = time.Time{}
		}
		ms = append(ms, marcoUS{e, t})
	}
	slices.SortFunc(ms, func(a, b marcoUS) int {
		if d := a.t.Compare(b.t); d != 0 {
			return d
		}
		if d := cmp.Compare(ordemMarco(a.Tipo), ordemMarco(b.Tipo)); d != 0 {
			return d
		}
		return cmp.Compare(a.ID, b.ID)
	})
	var espera, exec, plan, rev acumuladorUS
	// A fila é opcional. O despacho também abre trabalho e só é
	// evidência de espera quando fecha um elegível compatível.
	parearMarcos(ms, "elegivel", "despacho", func(m marcoUS, iv *intervalo) {
		if m.Tipo == "elegivel" {
			espera.registrar(m, iv)
		}
	})
	parearMarcos(ms, "bloqueio", "retomada", espera.registrar)
	parearMarcos(ms, "revisao_inicio", "revisao_fim", rev.registrar)
	parearMarcos(ms, "despacho", "relatorio_disponivel", func(m marcoUS, iv *intervalo) {
		switch papelMarco(m) {
		case "planejamento":
			plan.registrar(m, iv)
		case "implementacao":
			exec.registrar(m, iv)
		default:
			exec.lacunas++
			plan.lacunas++
		}
	})
	r.Espera = espera.medida()
	r.Execucao = exec.medida()
	r.Planejamento = plan.medida()
	r.Revisao = rev.medida()
	return r
}
