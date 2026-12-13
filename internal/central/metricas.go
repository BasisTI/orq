package central

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// FiltroMetricas restringe ConsultarMetricas por projeto, período, modelo, família, onda ou US.
type FiltroMetricas struct {
	Projeto string   `json:"projeto,omitempty"`
	De      string   `json:"de,omitempty"`  // RFC 3339 ou YYYY-MM-DD (início inclusivo UTC)
	Ate     string   `json:"ate,omitempty"` // RFC 3339 ou YYYY-MM-DD (fim inclusivo UTC)
	Modelo  string   `json:"modelo,omitempty"`
	Familia string   `json:"familia,omitempty"`
	OndaID  int64    `json:"onda_id,omitempty"`
	US      *refs.US `json:"us,omitempty"`
}

// MetricaModelo agrega rodadas de revisão por modelo, família e esforço.
type MetricaModelo struct {
	Modelo               *string        `json:"modelo"`
	Familia              *string        `json:"familia"`
	Esforco              *string        `json:"esforco"`
	Rodadas              int            `json:"rodadas"`
	Aprovadas            int            `json:"aprovadas"`
	Devolvidas           int            `json:"devolvidas"`
	Bloqueadas           int            `json:"bloqueadas"`
	Falhas               int            `json:"falhas"`
	ComAchadosInformados int            `json:"com_achados_informados"`
	SemAchadosInformados int            `json:"sem_achados_informados"`
	AprovadasZeroAchados int            `json:"aprovadas_zero_achados"`
	Achados              AchadosRevisao `json:"achados"`
	CausasRetorno        map[string]int `json:"causas_retorno"`
}

// MetricaProjeto agrega rodadas de revisão por projeto.
type MetricaProjeto struct {
	Projeto              string         `json:"projeto"`
	USDistintas          int            `json:"us_distintas"`
	USAprovadas          int            `json:"us_aprovadas"`
	Rodadas              int            `json:"rodadas"`
	ComAchadosInformados int            `json:"com_achados_informados"`
	SemAchadosInformados int            `json:"sem_achados_informados"`
	Achados              AchadosRevisao `json:"achados"`
	CausasRetorno        map[string]int `json:"causas_retorno"`
}

// MetricaUSRodadas resume quantas rodadas uma US (por ciclo) levou até a aprovação.
type MetricaUSRodadas struct {
	US                  string         `json:"us"`
	Projeto             string         `json:"projeto"`
	Ref                 int            `json:"ref"`
	Ciclo               int            `json:"ciclo"`
	Rodadas             int            `json:"rodadas"`
	Aprovada            bool           `json:"aprovada"`
	RodadasAteAprovacao *int           `json:"rodadas_ate_aprovacao"`
	Modelos             []string       `json:"modelos"`
	CausasRetorno       map[string]int `json:"causas_retorno"`
}

// MetricaCiclo resume os tempos medidos de uma US num ciclo usando união de intervalos.
// Campos sem marcos completos ficam nulos (nunca inventados).
type MetricaCiclo struct {
	US                     string `json:"us"`
	Projeto                string `json:"projeto"`
	Ref                    int    `json:"ref"`
	Ciclo                  int    `json:"ciclo"`
	Eventos                int    `json:"eventos"`
	FilaS                  *int64 `json:"fila_s"`
	ExecucaoS              *int64 `json:"execucao_s"`
	RevisaoS               *int64 `json:"revisao_s"`
	BloqueioS              *int64 `json:"bloqueio_s"`
	RespostaS              *int64 `json:"resposta_s"`
	PosRespostaAteRetomada *int64 `json:"pos_resposta_ate_retomada_s"`
	CaminhoCriticoS        *int64 `json:"caminho_critico_s"`
	BloqueiosEmAberto      int    `json:"bloqueios_em_aberto"`
}

// RelatorioMetricas é o retorno de ConsultarMetricas.
type RelatorioMetricas struct {
	Revisoes   []RevisaoRodada    `json:"revisoes"`
	PorModelo  []MetricaModelo    `json:"por_modelo"`
	PorProjeto []MetricaProjeto   `json:"por_projeto"`
	USRodadas  []MetricaUSRodadas `json:"us_rodadas"`
	Ciclos     []MetricaCiclo     `json:"ciclos"`
}

func parseLimitePeriodo(nome, s string, fimDoDia bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		if fimDoDia {
			t = t.Add(24*time.Hour - time.Second)
		}
		return t.UTC().Format(time.RFC3339), nil
	}
	return "", uso(fmt.Sprintf("%s %q inválido", nome, s), "use YYYY-MM-DD ou RFC 3339 UTC")
}

// ConsultarMetricas agrega revisões (por modelo, projeto e US/ciclo) e tempos por ciclo com
// união de intervalos, respeitando o recorte de visibilidade de papéis (US #57).
func (s *Store) ConsultarMetricas(ctx context.Context, coord *Coordenador, f FiltroMetricas) (RelatorioMetricas, error) {
	de, err := parseLimitePeriodo("--de", f.De, false)
	if err != nil {
		return RelatorioMetricas{}, err
	}
	ate, err := parseLimitePeriodo("--ate", f.Ate, true)
	if err != nil {
		return RelatorioMetricas{}, err
	}
	out := RelatorioMetricas{
		Revisoes:   []RevisaoRodada{},
		PorModelo:  []MetricaModelo{},
		PorProjeto: []MetricaProjeto{},
		USRodadas:  []MetricaUSRodadas{},
		Ciclos:     []MetricaCiclo{},
	}
	var telEventos []EventoTelemetria
	type chaveCiclo struct {
		projeto string
		ref     int
		ciclo   int
	}
	historicoCiclo := map[chaveCiclo][]RevisaoRodada{}
	err = s.ler(ctx, func(tx *tx) error {
		var alvoUS *usAlvo
		if f.US != nil {
			a, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			alvoUS = &a
		}
		filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")

		// 1. Revisões (o recorte de dono segue a onda atual da US; r.onda_id é preservado para o filtro histórico).
		var wRev []string
		var aRev []any
		if f.Projeto != "" {
			wRev, aRev = append(wRev, "r.projeto = ?"), append(aRev, f.Projeto)
		}
		if de != "" {
			wRev, aRev = append(wRev, "r.registrada_em >= ?"), append(aRev, de)
		}
		if ate != "" {
			wRev, aRev = append(wRev, "r.registrada_em <= ?"), append(aRev, ate)
		}
		if f.Modelo != "" {
			wRev, aRev = append(wRev, "r.modelo = ?"), append(aRev, f.Modelo)
		}
		if f.Familia != "" {
			wRev, aRev = append(wRev, "r.familia = ?"), append(aRev, strings.ToLower(f.Familia))
		}
		if f.OndaID != 0 {
			wRev, aRev = append(wRev, "r.onda_id = ?"), append(aRev, f.OndaID)
		}
		if alvoUS != nil {
			wRev, aRev = append(wRev, "r.projeto = ? AND r.ref = ?"), append(aRev, alvoUS.Projeto, alvoUS.Ref)
		}
		qRev := `SELECT r.id, r.projeto, r.ref, r.onda_id, r.ciclo, r.rodada, r.sha, r.resultado, r.modelo, r.esforco, r.familia,
			r.achados_informados, r.achados_bloqueante, r.achados_serio, r.achados_menor, r.causa_retorno, r.observacao, r.registrada_em, r.atualizada_em
			FROM revisao_rodada r JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono
		argsRev := append(append([]any{}, argsDono...), aRev...)
		if len(wRev) > 0 {
			qRev += " AND " + strings.Join(wRev, " AND ")
		}
		qRev += " ORDER BY r.registrada_em, r.id"
		rows, err := tx.QueryContext(ctx, qRev, argsRev...)
		if err != nil {
			return err
		}
		for rows.Next() {
			r, err := scanRevisao(rows.Scan)
			if err != nil {
				rows.Close()
				return err
			}
			out.Revisoes = append(out.Revisoes, r)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// 1b. Histórico completo de cada (US, ciclo) retornado, para calcular rodadas_ate_aprovacao
		// sem distorção quando há filtro por modelo ou família.
		for _, r := range out.Revisoes {
			k := chaveCiclo{r.Projeto, r.Ref, r.Ciclo}
			if _, ok := historicoCiclo[k]; ok {
				continue
			}
			hrows, err := tx.QueryContext(ctx, `SELECT r.id, r.projeto, r.ref, r.onda_id, r.ciclo, r.rodada, r.sha, r.resultado, r.modelo, r.esforco, r.familia,
				r.achados_informados, r.achados_bloqueante, r.achados_serio, r.achados_menor, r.causa_retorno, r.observacao, r.registrada_em, r.atualizada_em
				FROM revisao_rodada r WHERE r.projeto = ? AND r.ref = ? AND r.ciclo = ? ORDER BY r.rodada, r.id`, k.projeto, k.ref, k.ciclo)
			if err != nil {
				return err
			}
			var lista []RevisaoRodada
			for hrows.Next() {
				hr, err := scanRevisao(hrows.Scan)
				if err != nil {
					hrows.Close()
					return err
				}
				lista = append(lista, hr)
			}
			if err := hrows.Close(); err != nil {
				return err
			}
			if err := hrows.Err(); err != nil {
				return err
			}
			historicoCiclo[k] = lista
		}

		// 2. Telemetria (o recorte de dono segue a onda atual da US; t.onda_id é preservado para o filtro histórico).
		var wTel []string
		var aTel []any
		if f.Projeto != "" {
			wTel, aTel = append(wTel, "t.projeto = ?"), append(aTel, f.Projeto)
		}
		if de != "" {
			wTel, aTel = append(wTel, "COALESCE(t.origem_em, t.observado_em) >= ?"), append(aTel, de)
		}
		if ate != "" {
			wTel, aTel = append(wTel, "COALESCE(t.origem_em, t.observado_em) <= ?"), append(aTel, ate)
		}
		if f.Modelo != "" {
			wTel, aTel = append(wTel, "t.modelo = ?"), append(aTel, f.Modelo)
		}
		if f.Familia != "" {
			wTel, aTel = append(wTel, "t.familia = ?"), append(aTel, strings.ToLower(f.Familia))
		}
		if f.OndaID != 0 {
			wTel, aTel = append(wTel, "t.onda_id = ?"), append(aTel, f.OndaID)
		}
		if alvoUS != nil {
			wTel, aTel = append(wTel, "t.projeto = ? AND t.ref = ?"), append(aTel, alvoUS.Projeto, alvoUS.Ref)
		}
		qTel := `SELECT t.id, t.projeto, t.ref, t.onda_id, t.ciclo, t.rodada, t.tipo, t.chave, t.origem_em, t.observado_em,
			t.papel, t.modelo, t.esforco, t.familia, t.sha, t.referencia, t.causa, t.observacao
			FROM telemetria_evento t JOIN us u ON u.projeto = t.projeto AND u.ref = t.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono
		argsTel := append(append([]any{}, argsDono...), aTel...)
		if len(wTel) > 0 {
			qTel += " AND " + strings.Join(wTel, " AND ")
		}
		qTel += " ORDER BY t.projeto, t.ref, t.ciclo, COALESCE(t.origem_em, t.observado_em), t.id"
		trows, err := tx.QueryContext(ctx, qTel, argsTel...)
		if err != nil {
			return err
		}
		for trows.Next() {
			e, err := scanTelemetria(trows.Scan)
			if err != nil {
				trows.Close()
				return err
			}
			telEventos = append(telEventos, e)
		}
		if err := trows.Close(); err != nil {
			return err
		}
		return trows.Err()
	})
	if err != nil {
		return RelatorioMetricas{}, err
	}

	out.PorModelo = agregarPorModelo(out.Revisoes)
	out.PorProjeto = agregarPorProjeto(out.Revisoes)
	out.USRodadas = agregarUSRodadas(out.Revisoes, func(projeto string, ref, ciclo int) []RevisaoRodada {
		return historicoCiclo[chaveCiclo{projeto, ref, ciclo}]
	})
	out.Ciclos = calcularMetricasCiclos(telEventos)
	return out, nil
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func agregarPorModelo(revs []RevisaoRodada) []MetricaModelo {
	type chave struct{ modelo, familia, esforco string }
	m := map[chave]*MetricaModelo{}
	var ordem []chave
	for _, r := range revs {
		k := chave{strVal(r.Modelo), strVal(r.Familia), strVal(r.Esforco)}
		agg, ok := m[k]
		if !ok {
			agg = &MetricaModelo{
				Modelo:        r.Modelo,
				Familia:       r.Familia,
				Esforco:       r.Esforco,
				CausasRetorno: map[string]int{},
			}
			m[k] = agg
			ordem = append(ordem, k)
		}
		agg.Rodadas++
		switch r.Resultado {
		case "aprovada":
			agg.Aprovadas++
		case "devolvida":
			agg.Devolvidas++
		case "bloqueada":
			agg.Bloqueadas++
		case "falhou":
			agg.Falhas++
		}
		if r.Achados != nil {
			agg.ComAchadosInformados++
			agg.Achados.Bloqueante += r.Achados.Bloqueante
			agg.Achados.Serio += r.Achados.Serio
			agg.Achados.Menor += r.Achados.Menor
			if r.Resultado == "aprovada" && r.Achados.Total() == 0 {
				agg.AprovadasZeroAchados++
			}
		} else {
			agg.SemAchadosInformados++
		}
		if r.CausaRetorno != nil {
			agg.CausasRetorno[*r.CausaRetorno]++
		}
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].familia != ordem[j].familia {
			return ordem[i].familia < ordem[j].familia
		}
		if ordem[i].modelo != ordem[j].modelo {
			return ordem[i].modelo < ordem[j].modelo
		}
		return ordem[i].esforco < ordem[j].esforco
	})
	out := make([]MetricaModelo, 0, len(ordem))
	for _, k := range ordem {
		out = append(out, *m[k])
	}
	return out
}

func agregarPorProjeto(revs []RevisaoRodada) []MetricaProjeto {
	m := map[string]*MetricaProjeto{}
	usPorProj := map[string]map[string]bool{}
	aprovPorProj := map[string]map[string]bool{}
	var ordem []string
	for _, r := range revs {
		agg, ok := m[r.Projeto]
		if !ok {
			agg = &MetricaProjeto{Projeto: r.Projeto, CausasRetorno: map[string]int{}}
			m[r.Projeto] = agg
			usPorProj[r.Projeto] = map[string]bool{}
			aprovPorProj[r.Projeto] = map[string]bool{}
			ordem = append(ordem, r.Projeto)
		}
		agg.Rodadas++
		usPorProj[r.Projeto][r.US] = true
		if r.Resultado == "aprovada" {
			aprovPorProj[r.Projeto][r.US] = true
		}
		if r.Achados != nil {
			agg.ComAchadosInformados++
			agg.Achados.Bloqueante += r.Achados.Bloqueante
			agg.Achados.Serio += r.Achados.Serio
			agg.Achados.Menor += r.Achados.Menor
		} else {
			agg.SemAchadosInformados++
		}
		if r.CausaRetorno != nil {
			agg.CausasRetorno[*r.CausaRetorno]++
		}
	}
	sort.Strings(ordem)
	out := make([]MetricaProjeto, 0, len(ordem))
	for _, p := range ordem {
		agg := m[p]
		agg.USDistintas = len(usPorProj[p])
		agg.USAprovadas = len(aprovPorProj[p])
		out = append(out, *agg)
	}
	return out
}

func agregarUSRodadas(revs []RevisaoRodada, completo func(projeto string, ref, ciclo int) []RevisaoRodada) []MetricaUSRodadas {
	type chave struct {
		projeto string
		ref     int
		ciclo   int
	}
	grupos := map[chave][]RevisaoRodada{}
	var ordem []chave
	for _, r := range revs {
		k := chave{r.Projeto, r.Ref, r.Ciclo}
		if _, ok := grupos[k]; !ok {
			ordem = append(ordem, k)
		}
		grupos[k] = append(grupos[k], r)
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].projeto != ordem[j].projeto {
			return ordem[i].projeto < ordem[j].projeto
		}
		if ordem[i].ref != ordem[j].ref {
			return ordem[i].ref < ordem[j].ref
		}
		return ordem[i].ciclo < ordem[j].ciclo
	})
	out := make([]MetricaUSRodadas, 0, len(ordem))
	for _, k := range ordem {
		rs := grupos[k]
		sort.Slice(rs, func(i, j int) bool { return rs[i].Rodada < rs[j].Rodada })
		m := MetricaUSRodadas{
			US:            refs.US{Projeto: k.projeto, Ref: k.ref}.Chave(),
			Projeto:       k.projeto,
			Ref:           k.ref,
			Ciclo:         k.ciclo,
			Rodadas:       len(rs),
			Modelos:       []string{},
			CausasRetorno: map[string]int{},
		}
		vistos := map[string]bool{}
		for _, r := range rs {
			if r.Modelo != nil && !vistos[*r.Modelo] {
				vistos[*r.Modelo] = true
				m.Modelos = append(m.Modelos, *r.Modelo)
			}
			if r.CausaRetorno != nil {
				m.CausasRetorno[*r.CausaRetorno]++
			}
		}
		// Aprovação e contagem de rodadas até a aprovação são calculadas sobre o histórico
		// completo do ciclo da US, para não encurtar quando há filtro por modelo ou família.
		hist := rs
		if completo != nil {
			if h := completo(k.projeto, k.ref, k.ciclo); len(h) > 0 {
				hist = append([]RevisaoRodada(nil), h...)
				sort.Slice(hist, func(i, j int) bool { return hist[i].Rodada < hist[j].Rodada })
			}
		}
		for i, r := range hist {
			if r.Resultado == "aprovada" {
				m.Aprovada = true
				n := i + 1
				m.RodadasAteAprovacao = &n
				break
			}
		}
		out = append(out, m)
	}
	return out
}

type intervalo struct {
	inicio time.Time
	fim    time.Time
}

// uniaoIntervalos calcula a duração total (em segundos) da união de intervalos fechados.
// Intervalos sobrepostos ou adjacentes são fundidos sem dupla contagem.
func uniaoIntervalos(ivs []intervalo) *int64 {
	var validos []intervalo
	for _, iv := range ivs {
		if !iv.fim.Before(iv.inicio) {
			validos = append(validos, iv)
		}
	}
	if len(validos) == 0 {
		return nil
	}
	sort.Slice(validos, func(i, j int) bool {
		if !validos[i].inicio.Equal(validos[j].inicio) {
			return validos[i].inicio.Before(validos[j].inicio)
		}
		return validos[i].fim.Before(validos[j].fim)
	})
	cur := validos[0]
	var total int64
	for _, iv := range validos[1:] {
		if !iv.inicio.After(cur.fim) {
			if iv.fim.After(cur.fim) {
				cur.fim = iv.fim
			}
			continue
		}
		total += int64(cur.fim.Sub(cur.inicio) / time.Second)
		cur = iv
	}
	total += int64(cur.fim.Sub(cur.inicio) / time.Second)
	return &total
}

func instanteEvento(e EventoTelemetria) (time.Time, bool) {
	s := e.ObservadoEm
	if e.OrigemEm != nil && *e.OrigemEm != "" {
		s = *e.OrigemEm
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func calcularMetricasCiclos(evs []EventoTelemetria) []MetricaCiclo {
	type chave struct {
		projeto string
		ref     int
		ciclo   int
	}
	grupos := map[chave][]EventoTelemetria{}
	var ordem []chave
	for _, e := range evs {
		k := chave{e.Projeto, e.Ref, e.Ciclo}
		if _, ok := grupos[k]; !ok {
			ordem = append(ordem, k)
		}
		grupos[k] = append(grupos[k], e)
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].projeto != ordem[j].projeto {
			return ordem[i].projeto < ordem[j].projeto
		}
		if ordem[i].ref != ordem[j].ref {
			return ordem[i].ref < ordem[j].ref
		}
		return ordem[i].ciclo < ordem[j].ciclo
	})
	out := make([]MetricaCiclo, 0, len(ordem))
	for _, k := range ordem {
		out = append(out, calcularMetricaUmCiclo(k.projeto, k.ref, k.ciclo, grupos[k]))
	}
	return out
}

func calcularMetricaUmCiclo(projeto string, ref, ciclo int, evs []EventoTelemetria) MetricaCiclo {
	type evTempo struct {
		e EventoTelemetria
		t time.Time
	}
	var lista []evTempo
	for _, e := range evs {
		if t, ok := instanteEvento(e); ok {
			lista = append(lista, evTempo{e: e, t: t})
		}
	}
	sort.Slice(lista, func(i, j int) bool {
		if !lista[i].t.Equal(lista[j].t) {
			return lista[i].t.Before(lista[j].t)
		}
		return lista[i].e.ID < lista[j].e.ID
	})

	mc := MetricaCiclo{
		US:      refs.US{Projeto: projeto, Ref: ref}.Chave(),
		Projeto: projeto,
		Ref:     ref,
		Ciclo:   ciclo,
		Eventos: len(evs),
	}

	var ivFila, ivExec, ivRev, ivBloq, ivResp, ivPosResp, ivCrit []intervalo

	// Fila: primeiro elegivel até o primeiro despacho posterior.
	var tElegivel *time.Time
	for _, x := range lista {
		if x.e.Tipo == "elegivel" && tElegivel == nil {
			t := x.t
			tElegivel = &t
		} else if x.e.Tipo == "despacho" && tElegivel != nil && !x.t.Before(*tElegivel) {
			iv := intervalo{inicio: *tElegivel, fim: x.t}
			ivFila = append(ivFila, iv)
			ivCrit = append(ivCrit, iv)
			tElegivel = nil
		}
	}

	// Execução: pares (despacho -> relatorio_disponivel), casando por rodada quando presente.
	type aberto struct {
		rodada int
		ref    string
		t      time.Time
		respT  *time.Time
	}
	var despachosAbertos []aberto
	var revAbertas []aberto
	var bloqAbertos []aberto

	rodadaDe := func(e EventoTelemetria) int {
		if e.Rodada != nil {
			return *e.Rodada
		}
		return 0
	}
	refDe := func(e EventoTelemetria) string {
		if e.Referencia != nil {
			return *e.Referencia
		}
		return ""
	}

	for _, x := range lista {
		switch x.e.Tipo {
		case "despacho":
			// Só abre intervalo de execução quando não é explicitamente papel de revisão.
			if x.e.Papel == nil || *x.e.Papel != "revisao" {
				despachosAbertos = append(despachosAbertos, aberto{rodada: rodadaDe(x.e), t: x.t})
			}
		case "relatorio_disponivel":
			if x.e.Papel != nil && *x.e.Papel == "revisao" {
				continue
			}
			r := rodadaDe(x.e)
			idx := -1
			for i, a := range despachosAbertos {
				if (r == 0 || a.rodada == 0 || a.rodada == r) && !x.t.Before(a.t) {
					idx = i
					break
				}
			}
			if idx >= 0 {
				iv := intervalo{inicio: despachosAbertos[idx].t, fim: x.t}
				ivExec = append(ivExec, iv)
				ivCrit = append(ivCrit, iv)
				despachosAbertos = append(despachosAbertos[:idx], despachosAbertos[idx+1:]...)
			}
		case "revisao_inicio":
			revAbertas = append(revAbertas, aberto{rodada: rodadaDe(x.e), t: x.t})
		case "revisao_fim":
			r := rodadaDe(x.e)
			idx := -1
			for i, a := range revAbertas {
				if (r == 0 || a.rodada == 0 || a.rodada == r) && !x.t.Before(a.t) {
					idx = i
					break
				}
			}
			if idx >= 0 {
				iv := intervalo{inicio: revAbertas[idx].t, fim: x.t}
				ivRev = append(ivRev, iv)
				ivCrit = append(ivCrit, iv)
				revAbertas = append(revAbertas[:idx], revAbertas[idx+1:]...)
			}
		case "bloqueio":
			bloqAbertos = append(bloqAbertos, aberto{ref: refDe(x.e), t: x.t})
		case "resposta":
			// Resposta registra o tempo até responder, mas NÃO encerra o bloqueio (retomada é separada).
			rf := refDe(x.e)
			for i := range bloqAbertos {
				a := &bloqAbertos[i]
				if a.respT != nil {
					continue
				}
				if (rf == "" && a.ref == "") || (rf != "" && a.ref == rf) {
					if !x.t.Before(a.t) {
						t := x.t
						a.respT = &t
						ivResp = append(ivResp, intervalo{inicio: a.t, fim: x.t})
						break
					}
				}
			}
		case "retomada":
			rf := refDe(x.e)
			idx := -1
			for i, a := range bloqAbertos {
				if (rf == "" && a.ref == "") || (rf != "" && a.ref == rf) {
					if !x.t.Before(a.t) {
						idx = i
						break
					}
				}
			}
			if idx >= 0 {
				a := bloqAbertos[idx]
				iv := intervalo{inicio: a.t, fim: x.t}
				ivBloq = append(ivBloq, iv)
				ivCrit = append(ivCrit, iv)
				if a.respT != nil && !x.t.Before(*a.respT) {
					ivPosResp = append(ivPosResp, intervalo{inicio: *a.respT, fim: x.t})
				}
				bloqAbertos = append(bloqAbertos[:idx], bloqAbertos[idx+1:]...)
			}
		}
	}

	mc.FilaS = uniaoIntervalos(ivFila)
	mc.ExecucaoS = uniaoIntervalos(ivExec)
	mc.RevisaoS = uniaoIntervalos(ivRev)
	mc.BloqueioS = uniaoIntervalos(ivBloq)
	mc.RespostaS = uniaoIntervalos(ivResp)
	mc.PosRespostaAteRetomada = uniaoIntervalos(ivPosResp)
	mc.CaminhoCriticoS = uniaoIntervalos(ivCrit)
	mc.BloqueiosEmAberto = len(bloqAbertos)
	return mc
}
