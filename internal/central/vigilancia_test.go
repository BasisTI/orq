package central

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func exigirV(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVigilanciaWorkerRetidoReinicio(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	s, err := Open(ctx, banco)
	exigirV(t, err)
	defer s.Close()
	agora := relogio(s)
	u := us(t, "orq/148")
	o := onda(t, s, coord(t, s, "vig", "", "orq"), NovaOnda{Titulo: "457", US: []refs.US{u}})
	_, err = s.db.Exec(`INSERT INTO reserva(onda_id,projeto,ref,classe,papel,dono,chave_idempotente,geracao,pane_id,estado,criada_em,renovada_em,vence_em)
 VALUES($1,'orq',148,'executor','implementacao','vig','r1',1,'w1:p1','ativa',$2,$2,$3)`, o.ID, s.agora(), agora.Add(TTLPadraoReserva).Format(time.RFC3339))
	exigirV(t, err)
	st := EstadoObservacaoLocal{OndaID: o.ID, Projeto: "orq", Ref: 148, Ciclo: 1, Rodada: 1, Papel: "implementacao", ReservaID: 1, ReservaGeracao: 1, EstadoObservado: "working", PaneObservado: "w1:p1"}
	for i := 0; i < 10; i++ {
		exigirV(t, s.SalvarEstadoObservacaoAcompanhamento(ctx, st))
		exigirV(t, s.AvaliarVigilancia(ctx, o.ID))
		*agora = agora.Add(time.Minute)
	}
	if n := len(eventosDoTipo(t, s, "vigilancia.alerta")); n != 0 {
		t.Fatal(n)
	}
	s2, err := Open(ctx, banco)
	exigirV(t, err)
	defer s2.Close()
	s2.Now = s.Now
	exigirV(t, s.SalvarEstadoObservacaoAcompanhamento(ctx, st))
	ch := make(chan error, 2)
	for _, store := range []*Store{s, s2} {
		go func() { ch <- store.AvaliarVigilancia(ctx, o.ID) }()
	}
	exigirV(t, <-ch)
	exigirV(t, <-ch)
	ler := func() DiagnosticoVigilancia {
		ds, err := s2.ConsultarVigilancia(ctx, o.ID, &u)
		exigirV(t, err)
		if len(ds) != 1 {
			t.Fatal(ds)
		}
		return ds[0]
	}
	d := ler()
	if d.Situacao != "alerta" || d.Motivo != "worker_ativo_reserva_vencida" || len(eventosDoTipo(t, s, "vigilancia.alerta")) != 1 {
		t.Fatalf("%+v", d)
	}
	*agora = agora.Add(91 * time.Second)
	if ler().Situacao != "nao_confirmado" {
		t.Fatal(ler())
	}
	exigirV(t, s2.AvaliarVigilancia(ctx, o.ID))
	if depois := ler(); depois.Ocorrencia != d.Ocorrencia || depois.Desde != d.Desde || depois.Duracao != 691 || depois.Situacao != "nao_confirmado" {
		t.Errorf("lacuna alterou ocorrência: %+v", depois)
	}
	*agora = agora.Add(time.Second)
	exigirV(t, s.SalvarEstadoObservacaoAcompanhamento(ctx, st))
	req := PedidoConsultaAcompanhamento{US: &u, Consumidor: "coordenador", OferecerLote: true}
	for range 2 {
		_, err = s.ConsultarAcompanhamento(ctx, nil, req)
		exigirV(t, err)
	}
	*agora = agora.Add(time.Second)
	_, err = s.ConsultarAcompanhamento(ctx, nil, req)
	exigirV(t, err)
	var visto string
	exigirV(t, s.db.QueryRow("SELECT visto_em FROM vigilancia_cobertura WHERE ciclo=1").Scan(&visto))
	if visto == s.agora() {
		t.Fatal("oferta não coalescida")
	}
	exigirV(t, s2.AvaliarVigilancia(ctx, o.ID))
	if ler().Ocorrencia != 0 || len(eventosDoTipo(t, s, "vigilancia.resolvida")) != 1 {
		t.Fatal(ler())
	}

	obs := ObservacaoLocalAcompanhamento{OndaID: o.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "implementacao", ReservaID: 1, ReservaGeracao: 1, Tipo: TipoEventoRelatorioEntregue, Evidencia: EvidenciaObservacaoLocal{RelatorioHash: strings.Repeat("a", 64), SHAAlvo: strings.Repeat("b", 40)}}
	_, _, err = s.RegistrarObservacaoAcompanhamento(ctx, obs)
	if codigo(err) != CodigoReservaNaoAtiva {
		t.Fatal(err)
	}
	for range 2 {
		exigirV(t, s.RegistrarEntregaVencida(ctx, obs))
	}
	for range 11 {
		*agora = agora.Add(time.Minute)
		_, err = s.ConsultarAcompanhamento(ctx, nil, req)
		exigirV(t, err)
		exigirV(t, s.AvaliarVigilancia(ctx, o.ID))
	}
	d = ler()
	if d.Situacao != "alerta" || len(d.Entregas) != 1 || !d.Entregas[0].Vencida || len(eventosDoTipo(t, s, "vigilancia.alerta")) != 2 {
		t.Fatal(d)
	}
	var n int
	exigirV(t, s.db.QueryRow("SELECT count(*) FROM acompanhamento_evento WHERE tipo='relatorio_entregue'").Scan(&n))
	if n != 0 {
		t.Fatal("entrega venceu e gerou transição")
	}
	_, err = s.db.Exec("UPDATE onda SET encerrada_em=$1", s.agora())
	exigirV(t, err)
	exigirV(t, s.AvaliarVigilancia(ctx, 0))
	exigirV(t, s2.AvaliarVigilancia(ctx, 0))
	if len(eventosDoTipo(t, s, "vigilancia.resolvida")) != 2 {
		t.Fatal("limpeza não idempotente")
	}
}

func TestVigilanciaPapeis(t *testing.T) {
	e := montarElenco(t)
	if codigo(e.s.AvaliarVigilancia(e.ana, 0)) != "maquina_obrigatoria" {
		t.Fatal("sem máquina")
	}
	if codigo(e.s.AvaliarVigilancia(e.gil, e.oAna.ID)) != CodigoSomenteComunicacao {
		t.Fatal("gerente")
	}
	if _, err := e.s.ConsultarVigilancia(e.bia, e.oAna.ID, nil); codigo(err) != CodigoOndaNaoEncontrada {
		t.Fatal(err)
	}
	_, err := e.s.ConsultarVigilancia(e.gil, e.oAna.ID, nil)
	exigirV(t, err)
}

func TestVigilanciaTempo(t *testing.T) {
	o := ondaVigiada{agora: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)}
	a := alvoVigiado{candidato: true}
	a.avancar(o)
	inicio := a.Desde
	if a.avancar(o) {
		t.Fatal("retry")
	}
	o.agora = o.agora.Add(time.Minute)
	a.avancar(o)
	o.agora = o.agora.Add(16 * time.Second)
	a.incerto, a.pausa = true, true
	a.avancar(o)
	o.agora = o.agora.Add(10 * time.Second)
	a.incerto = false
	a.avancar(o)
	if segundosVigilancia(o.agora, a.Desde) != 60 {
		t.Fatal(inicio, a.Desde)
	}
	o.agora = o.agora.Add(-time.Second)
	a.avancar(o)
	if a.Desde != a.Ultima {
		t.Fatal("regressão")
	}
	o.agora = o.agora.Add(91 * time.Second)
	a.avancar(o)
	if a.Desde != a.Ultima {
		t.Fatal("lacuna")
	}
}
