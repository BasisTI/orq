package central

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

type consultasHistorico struct {
	querier
	n int
}

func (q *consultasHistorico) QueryContext(ctx context.Context, sqlTexto string, args ...any) (*sql.Rows, error) {
	q.n++
	return q.querier.QueryContext(ctx, sqlTexto, args...)
}

func TestHistoricoVisibilidadeOrdemECusto(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	u := us(t, "alfa/1")
	outras := []refs.US{us(t, "outro/4"), us(t, "outro/5")}
	if _, err := s.AdicionarUS(e.ana, &e.coAna, e.oAna.ID, NovaAdicao{US: outras}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdicionarUS(e.ana, &e.coAna, e.oAna.ID, NovaAdicao{US: []refs.US{us(t, "alfa/6"), us(t, "alfa/7")}, Apos: &u}); err != nil {
		t.Fatal(err)
	}
	motivo := "histórico"
	if _, _, err := s.DefinirEspera(e.ana, &e.coAna, u, &motivo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(e.ana, e.coAna.Nome, e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdicionarUS(e.bia, &e.coBia, e.oBia.ID, NovaAdicao{US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	outro := "privado"
	if _, _, err := s.DefinirEspera(e.bia, &e.coBia, u, &outro); err != nil {
		t.Fatal(err)
	}
	h, err := s.HistoricoDaOnda(e.ana, e.oAna.ID)
	if err != nil {
		t.Fatal(err)
	}
	var chaves []string
	for _, u := range h.US {
		chaves = append(chaves, u.Chave)
	}
	if !slices.Equal(chaves, []string{"alfa/1", "alfa/6", "alfa/7", "outro/4", "outro/5"}) || h.OrdemIncerta || h.US[0].EsperaMotivo == nil || *h.US[0].EsperaMotivo != motivo {
		t.Fatalf("%+v", h)
	}
	if _, err := s.HistoricoDaOnda(e.bia, e.oAna.ID); err == nil {
		t.Fatal("Bia viu a onda de Ana")
	}
	if _, err := s.HistoricoDaOnda(e.gil, e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	lista, err := s.ListarHistoricoOndas(e.ana, FiltroHistorico{Projeto: "alfa"})
	if err != nil || len(lista.Ondas) != 1 || !lista.Ondas[0].Encerrada || !slices.Equal(lista.Projetos, []string{"alfa", "outro"}) {
		t.Fatalf("%+v %v", lista, err)
	}
	for _, ctx := range []context.Context{e.ana, e.gil} {
		err = s.ler(ctx, func(tx *tx) error {
			q := &consultasHistorico{querier: tx}
			cs, err := composicoes(ctx, q, 0)
			if q.n != 2 || len(cs[e.oAna.ID].ordem) != 5 {
				t.Fatalf("%d consultas, %+v", q.n, cs)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoricoDiasInclusivosEPaginas(t *testing.T) {
	e := montarElenco(t)
	for i, d := range []string{"2026-12-25T02:59:59Z", "2026-12-25T03:00:00Z", "2026-12-26T02:59:59.999Z", "2026-12-26T03:00:00Z", "2018-11-04T03:00:00Z", "2024-02-29T23:00:00-03:00"} {
		instante, err := time.Parse(time.RFC3339, d)
		if err != nil {
			t.Fatal(err)
		}
		e.s.Now = func() time.Time { return instante }
		o, err := e.s.CriarOnda(e.ana, e.coAna, NovaOnda{Titulo: fmt.Sprintf("dia%d", i), US: []refs.US{{Projeto: "datas", Ref: i + 1}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.s.db.Exec("UPDATE onda SET criada_em=$1 WHERE id=$2", d, o.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		a, b string
		n    int
	}{
		{"", "", 6}, {"2026-12-25", "", 3}, {"", "2026-12-25", 5}, {"2026-12-25", "2026-12-25", 2}, {"2018-11-04", "2018-11-04", 1}, {"2024-02-29", "2024-02-29", 1}, {"2030-01-01", "", 0},
	} {
		h, err := e.s.ListarHistoricoOndas(e.ana, FiltroHistorico{Projeto: "datas", Inicio: tc.a, Fim: tc.b})
		if err != nil || len(h.Ondas) != tc.n {
			t.Fatalf("%+v %+v %v", tc, h, err)
		}
	}
	for i := range 20 {
		if _, err := e.s.CriarOnda(e.ana, e.coAna, NovaOnda{Titulo: fmt.Sprintf("extra%d", i), US: []refs.US{{Projeto: "datas", Ref: i + 10}}}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := e.s.ListarHistoricoOndas(e.ana, FiltroHistorico{Projeto: "datas", Pagina: 2})
	if err != nil || h.Paginas != 2 || len(h.Ondas) != 1 || h.Ondas[0].Titulo != "dia4" {
		t.Fatalf("%+v %v", h, err)
	}
}

func TestHistoricoMarcos(t *testing.T) {
	inicio := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	p := &passagem{US: US{OndaID: 3, Projeto: "a", Ref: 7, Status: "done"}, entrada: inicio, conclusao: inicio.Add(24 * time.Minute)}
	var es []EventoTelemetria
	add := func(minuto, rodada int, tipo, papel string) {
		e := EventoTelemetria{OndaID: 3, Projeto: "a", Ref: 7, ID: int64(len(es) + 1), Ciclo: 1, Rodada: &rodada, Tipo: tipo, ObservadoEm: inicio.Add(time.Duration(minuto) * time.Minute).Format(time.RFC3339)}
		if papel != "" {
			e.Papel = &papel
		}
		es = append(es, e)
	}
	add(0, 1, "despacho", "implementacao")
	add(10, 1, "relatorio_disponivel", "implementacao")
	add(5, 2, "despacho", "implementacao")
	add(15, 2, "relatorio_disponivel", "implementacao")
	add(2, 1, "despacho", "planejamento")
	add(6, 1, "relatorio_disponivel", "planejamento")
	add(15, 1, "revisao_inicio", "revisao")
	add(18, 1, "revisao_fim", "revisao")
	add(20, 2, "revisao_inicio", "revisao")
	add(24, 2, "revisao_fim", "revisao")
	add(0, 4, "elegivel", "revisao")
	add(3, 4, "despacho", "revisao")
	add(2, 1, "bloqueio", "")
	add(4, 1, "resposta", "")
	add(5, 1, "retomada", "")
	es = append(es, es[1])
	slices.Reverse(es)
	medir := func() TemposUS { return temposDaPassagem(p, inicio.Add(time.Hour), true, es) }
	r := medir()
	for i, m := range []MedidaUS{r.Decorrido, r.Execucao, r.Planejamento, r.Revisao, r.Espera} {
		if m.Lacunas != 0 || m.Duracao == nil || *m.Duracao != time.Duration([]int{24, 15, 4, 7, 5}[i])*time.Minute {
			t.Fatalf("medida %d: %+v", i, m)
		}
	}
	// Uma abertura de fila órfã torna o subtotal parcial. Despachos
	// sem elegível não alteram os dois pares medidos.
	add(16, 9, "elegivel", "implementacao")
	if m := medir().Espera; m.Pares != 2 || m.Lacunas != 1 || m.Duracao == nil || *m.Duracao != 5*time.Minute {
		t.Errorf("lacuna real: %+v", m)
	}
	es = nil
	add(1, 1, "elegivel", "planejamento")
	if m := medir().Espera; m.Lacunas != 1 || m.Duracao != nil {
		t.Errorf("fila aberta: %+v", m)
	}
	es = nil
	add(2, 1, "despacho", "implementacao")
	add(2, 1, "relatorio_disponivel", "implementacao")
	add(4, 2, "despacho", "implementacao")
	add(6, 2, "relatorio_disponivel", "implementacao")
	es[3].Ciclo = 2
	add(8, 3, "despacho", "planejamento")
	add(9, 3, "relatorio_disponivel", "planejamento")
	es[5].OndaID = 4
	r = medir()
	if r.Execucao.Duracao == nil || *r.Execucao.Duracao != 0 || r.Execucao.Lacunas != 2 || r.Planejamento.Duracao != nil || r.Planejamento.Lacunas != 1 || r.Revisao.Lacunas != 0 {
		t.Fatalf("%+v", r)
	}
	es = nil
	add(0, 1, "despacho", "implementacao")
	add(1, 2, "despacho", "implementacao")
	add(3, 1, "relatorio_disponivel", "")
	es[2].Rodada = nil
	add(4, 1, "revisao_inicio", "revisao")
	add(5, 1, "revisao_fim", "revisao")
	es[4].OrigemEm = new("inválido")
	r = medir()
	if r.Execucao.Duracao != nil || r.Revisao.Duracao != nil || r.Revisao.Lacunas == 0 {
		t.Fatal(r)
	}
}

func TestHistoricoReaberturaELacunas(t *testing.T) {
	var c composicao
	c.lote("2026-12-25T12:00:00Z", `{"us":["a/1"],"apos":"a/2","movidas":["a/1 (da onda 1)"]}`)
	p := c.itens["a/1"]
	if !c.incerta || p.Status != "" {
		t.Fatal(p)
	}
	c.aplicar(p, "2026-12-25T12:03:00Z", "us.status", `{"para":"done"}`)
	c.aplicar(p, "2026-12-25T12:04:00Z", "us.status", `{"para":"exec"}`)
	if !p.conclusao.IsZero() {
		t.Fatal("conclusão anterior")
	}
	c.aplicar(p, "2026-12-25T12:08:00Z", "us.status", `{"para":"done"}`)
	r := temposDaPassagem(p, p.entrada.Add(time.Hour), true, nil)
	if r.Decorrido.Duracao == nil || *r.Decorrido.Duracao != 8*time.Minute {
		t.Fatal(r)
	}
}

func TestHistoricoTelemetriaPersistida(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	inicio := e.s.Now().Add(time.Minute).Truncate(time.Second)
	registrar := func(ctx context.Context, co Coordenador, tipo string, i int) {
		e.s.Now = func() time.Time { return inicio.Add(time.Duration(i) * time.Minute) }
		_, err := e.s.RegistrarTelemetria(ctx, &co, u, NovoEventoTelemetria{Tipo: tipo, Chave: fmt.Sprintf("r%d", i), Rodada: new(1), Papel: new("implementacao")})
		if err != nil {
			t.Fatal(err)
		}
	}
	registrar(e.ana, e.coAna, "despacho", 0)
	registrar(e.ana, e.coAna, "relatorio_disponivel", 3)
	if _, err := e.s.EncerrarOnda(e.ana, e.coAna.Nome, e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.AdicionarUS(e.bia, &e.coBia, e.oBia.ID, NovaAdicao{US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	registrar(e.bia, e.coBia, "despacho", 5)
	registrar(e.bia, e.coBia, "relatorio_disponivel", 10)
	for id, minutos := range map[int64]int{e.oAna.ID: 3, e.oBia.ID: 5} {
		h, err := e.s.HistoricoDaOnda(e.gil, id)
		if err != nil {
			t.Fatal(err)
		}
		// RegistrarTelemetria não consome a fila automática. A abertura
		// fila:<onda> permanece sem despacho com a mesma referência.
		if m := h.Tempos[u.Chave()].Espera; m != (MedidaUS{Lacunas: 1}) {
			t.Errorf("fila automática indevidamente pareada na onda %d: %+v", id, m)
		}
		if id == e.oBia.ID {
			d := h.Tempos[u.Chave()]
			if h.Parcial || d.Situacao != "em andamento" || d.Decorrido.Duracao == nil || *d.Decorrido.Duracao != 7*time.Minute {
				t.Errorf("US movida na onda ativa: %+v parcial=%t", d, h.Parcial)
			}
		}
		m := h.Tempos[u.Chave()].Execucao
		if m.Duracao == nil || *m.Duracao != time.Duration(minutos)*time.Minute || m.Lacunas != 0 {
			t.Fatalf("onda %d: %+v", id, m)
		}
	}
}

func TestHistoricoLegadoIncompleto(t *testing.T) {
	e := montarElenco(t)
	id := e.oAna.ID
	u := us(t, "alfa/1")
	motivo := "espera comprovada"
	if _, _, err := e.s.DefinirEspera(e.ana, &e.coAna, u, &motivo); err != nil {
		t.Fatal(err)
	}
	for _, tipo := range []string{"bloqueio", "retomada"} {
		if _, err := e.s.RegistrarTelemetria(e.ana, &e.coAna, u, NovoEventoTelemetria{Tipo: tipo, Chave: tipo}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.s.db.Exec(`INSERT INTO evento(onda_id,ts,tipo,detalhe) VALUES ($1,$2,'us.status','{}')`, id, e.s.agora()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.EncerrarOnda(e.ana, e.coAna.Nome, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.db.Exec("UPDATE onda SET encerrada_em='invalida' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	for _, comMarco := range []bool{true, false} {
		if !comMarco {
			if _, err := e.s.db.Exec("DELETE FROM evento WHERE onda_id=$1 AND tipo='onda.encerrar'", id); err != nil {
				t.Fatal(err)
			}
		}
		h, err := e.s.HistoricoDaOnda(e.ana, id)
		if err != nil {
			t.Fatal(err)
		}
		d := h.Tempos[u.Chave()]
		if !h.Parcial || len(h.US) != 1 || h.US[0].EsperaMotivo == nil || *h.US[0].EsperaMotivo != motivo || d.Espera.Pares != 1 || (d.Decorrido.Duracao != nil) != comMarco {
			t.Fatalf("marco=%t, histórico=%+v", comMarco, h)
		}
	}
}

func TestHistoricoDoneHerdado(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	if _, _, err := e.s.AtualizarStatus(e.ana, &e.coAna, u, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.EncerrarOnda(e.ana, e.coAna.Nome, e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.AdicionarUS(e.bia, &e.coBia, e.oBia.ID, NovaAdicao{US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	h, err := e.s.HistoricoDaOnda(e.bia, e.oBia.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := h.Tempos[u.Chave()].Decorrido
	if m.Duracao != nil || m.Lacunas != 1 {
		t.Fatalf("done herdado não é término: %+v", m)
	}
}

func TestHistoricoReservas171(t *testing.T) {
	inicio := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	p := &passagem{US: US{Projeto: "a", Ref: 7, OndaID: 3, Status: "exec"}, entrada: inicio}
	fim := inicio.Add(time.Minute)
	ev := func(id int64, tipo, ref string, seg int) EventoTelemetria {
		ts := inicio.Add(time.Duration(seg) * time.Second).Format(time.RFC3339)
		return EventoTelemetria{ID: id, Projeto: "a", Ref: 7, OndaID: 3, Ciclo: 1, Rodada: new(1), Papel: new("implementacao"), Tipo: tipo, Chave: fmt.Sprintf("auto:%d", id), Referencia: &ref, OrigemEm: &ts, ObservadoEm: fim.Format(time.RFC3339)}
	}
	medir := func(es ...EventoTelemetria) TemposUS { return temposDaPassagem(p, fim, false, es) }
	a, b := referenciaReserva(1, "https://github.com/BasisTI/orq/pull/1"), referenciaReserva(1, "https://github.com/BasisTI/orq/pull/2")
	d := ev(3, "despacho", "res:1", 0)
	x, y := ev(1, "relatorio_disponivel", a, 0), ev(2, "relatorio_disponivel", b, 12)
	m := medir(x, y, d, y)
	if m.Espera != (MedidaUS{}) || m.Execucao.Pares != 2 || m.Execucao.Lacunas != 0 || m.Execucao.Duracao == nil || *m.Execucao.Duracao != 12*time.Second {
		t.Fatalf("despacho sem fila e duas PRs: %+v", m)
	}
	if z := medir(x, d).Execucao; z.Duracao == nil || *z.Duracao != 0 || z.Lacunas != 0 {
		t.Fatalf("zero fora de ordem: %+v", z)
	}
	if z := medir(ev(4, "despacho", a, 0), y).Execucao; z.Duracao != nil || z.Lacunas == 0 {
		t.Fatalf("misturou PRs: %+v", z)
	}
	if z := medir(d, ev(5, "relatorio_disponivel", "res:2", 12)).Execucao; z.Duracao != nil || z.Lacunas == 0 {
		t.Fatalf("misturou reservas: %+v", z)
	}
	y.ObservadoEm = inicio.Format(time.RFC3339)
	if z := medir(d, y).Execucao; z.Duracao != nil || z.Lacunas == 0 {
		t.Fatalf("origem futura: %+v", z)
	}
	y.OrigemEm = nil
	y.ObservadoEm = fim.Format(time.RFC3339)
	if z := medir(d, y).Execucao; z.Duracao != nil || z.Lacunas == 0 {
		t.Fatalf("observação sem origem: %+v", z)
	}
	bloq, ret := ev(6, "bloqueio", "p", 1), ev(7, "retomada", "p", 4)
	bloq.Chave, ret.Chave = "legado1", "legado2"
	w := medir(bloq, ret, ev(8, "bloqueio", "pend:3:p", 0), ev(9, "retomada", "pend:3:p", 8)).Espera
	if w.Pares != 1 || w.Duracao == nil || *w.Duracao != 3*time.Second || w.Lacunas != 0 {
		t.Fatalf("pendência duplicada: %+v", w)
	}
}
