package central

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestMarcos171ForaDeOrdemSobreposicaoEQualidade(t *testing.T) {
	ini, meio, fim := "2026-12-25T00:00:00Z", "2026-12-25T00:00:05Z", "2026-12-25T00:00:10Z"
	p := "implementacao"
	r := 2
	ev := func(id int64, tipo, ref string, em *string) EventoTelemetria {
		return EventoTelemetria{ID: id, Tipo: tipo, Chave: "auto:teste", OndaID: 1, Ciclo: 1, Papel: &p, Rodada: &r, Referencia: &ref, OrigemEm: em, ObservadoEm: fim}
	}
	a, b := referenciaReserva(4, "pr1"), referenciaReserva(4, "pr2")
	es := []EventoTelemetria{
		ev(1, "relatorio_disponivel", a, &fim), ev(2, "despacho", b, &meio), ev(3, "despacho", a, &ini), ev(4, "relatorio_disponivel", b, &fim),
		ev(5, "despacho", "est", &ini), ev(6, "relatorio_disponivel", "est", nil),
		ev(7, "bloqueio", "p", &meio), ev(8, "retomada", "p", &meio), ev(9, "despacho", "sem", &ini),
		ev(10, "despacho", "inverso", &fim), ev(11, "relatorio_disponivel", "inverso", &ini),
	}
	m := temposMarcos(es, map[int64]complementoMarco{6: {mtime: &meio}})[0]
	if x := m.Execucao; x.Pares != 3 || x.Lacunas != 2 || x.Segundos == nil || *x.Segundos != 10 || x.EstimativaS == nil || *x.EstimativaS != 5 {
		t.Fatalf("execução %+v", x)
	}
	if m.Espera.Segundos == nil || *m.Espera.Segundos != 0 || m.Revisao.Segundos != nil {
		t.Fatalf("zero ou ausência %+v", m)
	}
	if len(chaveCurta(strings.Repeat("a", 500))) > 120 {
		t.Fatal("chave longa")
	}
}

func TestMarcos171StatusPendenciaEJanela(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	c := coord(t, s, "marcos", "w1:p1", "orq")
	u := refs.US{Projeto: "orq", Ref: 171}
	o := onda(t, s, c, NovaOnda{Titulo: "marcos", Ate: "mr-pronta", US: []refs.US{u}})
	p, r := "revisao", 2
	for range 2 {
		if _, _, err := s.AtualizarStatus(ctx, &c, u, MudancaStatus{Status: "rev", Papel: &p, Rodada: &r}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AbrirPendencia(ctx, &c, u, "decisao", "aguardar", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(ctx, &c, refs.Pend{US: u, Numero: 1}, "sim"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &c, u, NovaRevisao{Rodada: r, Resultado: "aprovada", Achados: &AchadosRevisao{}}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{18, 19, 20, 21, 22, 23, 24} {
		rel, err := s.ConsultarMetricas(ComVersaoAPI(ctx, v), nil, FiltroMetricas{OndaID: o.ID})
		if err != nil || len(rel.Ciclos) != 1 {
			t.Fatalf("v%d: %v %+v", v, err, rel)
		}
		b, _ := json.Marshal(rel)
		if strings.Contains(string(b), "tempos_por_onda") != (v == 24) {
			t.Fatalf("janela v%d", v)
		}
		if v == 24 {
			x := rel.Ciclos[0].TemposPorOnda[0]
			if x.Revisao.Pares != 1 || x.Espera.Pares != 0 || x.Espera.Lacunas != 3 || x.Espera.Segundos != nil || len(x.Marcos) != 6 {
				t.Fatalf("marcos %+v", x)
			}
		}
	}
}

func TestCamposObservacao171(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	for v := 19; v <= 23; v++ {
		for _, ev := range []EvidenciaObservacaoLocal{{ModificadoEm: "2026-12-26T10:00:00Z"}, {SomenteMetrica: true}} {
			obs := ObservacaoLocalAcompanhamento{Tipo: TipoEventoRelatorioEntregue, ReservaID: 1, Ciclo: 1, Evidencia: ev}
			legado := ComVersaoAPI(ctx, v)
			if _, _, err := s.RegistrarObservacaoAcompanhamento(legado, obs); err == nil || !strings.Contains(err.Error(), "v24") {
				t.Fatalf("observação v%d: %v", v, err)
			}
			if v >= 20 {
				if err := s.RegistrarEntregaVencida(legado, obs); err == nil || !strings.Contains(err.Error(), "v24") {
					t.Fatalf("entrega vencida v%d: %v", v, err)
				}
			}
		}
	}
}

func TestR2ReferenciaEOrigem171(t *testing.T) {
	p, r := "implementacao", 1
	base, pr := referenciaReserva(9, ""), referenciaReserva(9, "https://github.com/BasisTI/orq/pull/107")
	evento := func(tipo, ref, ts string) EventoTelemetria {
		return EventoTelemetria{OndaID: 1, Projeto: "orq", Ref: 171, Ciclo: 1, Papel: &p, Rodada: &r, Tipo: tipo, Chave: "auto:" + tipo, Referencia: &ref, OrigemEm: &ts, ObservadoEm: "2026-12-26T12:00:00Z"}
	}
	ini := evento("despacho", base, "2026-12-26T10:00:00Z")
	ft := evento("fim_testes", base, "2026-12-26T10:04:00Z")
	fim := evento("relatorio_disponivel", pr, "2026-12-26T10:05:00Z")
	for _, tc := range []struct {
		nome   string
		origem *string
		ref    string
		ok     bool
	}{
		{"comprovada", fim.OrigemEm, base, true}, {"observada", nil, base, false}, {"outra_pr", fim.OrigemEm, referenciaReserva(9, "outra"), false}, {"outra_reserva", fim.OrigemEm, "res:99", false},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			a, b, c := ini, ft, fim
			a.Referencia = &tc.ref
			b.Referencia = &tc.ref
			c.OrigemEm = tc.origem
			es := []EventoTelemetria{c, b, a}
			mc := calcularMetricaUmCiclo("orq", 171, 1, es, nil, nil, nil, true)
			iv, n := parearEsperasTelemetria(es, nil, nil)
			if tc.ok {
				if !mc.CicloCompleto || mc.CicloTotalS == nil || *mc.CicloTotalS != 300 || mc.ExecucaoS == nil || *mc.ExecucaoS != 300 || mc.FimTestesAteEntregaS == nil || *mc.FimTestesAteEntregaS != 60 || mc.DespachosEmAberto != 0 || len(iv) != 1 || n != 0 {
					t.Fatalf("ciclo %+v consumo %v/%d", mc, iv, n)
				}
			} else if mc.CicloCompleto || mc.ExecucaoS != nil || mc.FimTestesAteEntregaS != nil || len(iv) > 0 || n != 1 {
				t.Fatalf("vínculo indevido %+v", mc)
			}
		})
	}
}

func TestR2Espera171(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	c := coord(t, s, "fila", "w1:p2", "orq")
	u := refs.US{Projeto: "orq", Ref: 171}
	o := onda(t, s, c, NovaOnda{Titulo: "fila", Ate: "mr-pronta", US: []refs.US{u}})
	contar := func(tipo string) int {
		t.Helper()
		o, err := s.VerOnda(ctx, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range o.US[0].Telemetria {
			if e.Tipo == tipo {
				n++
			}
		}
		return n
	}
	if contar("elegivel") != 1 {
		t.Error("sem fila inicial")
	}
	if _, err := s.AbrirPendencia(ctx, &c, u, "decisao", "aguardar", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(ctx, &c, refs.Pend{US: u, Numero: 1}, "sim"); err != nil {
		t.Fatal(err)
	}
	if contar("bloqueio") != 1 || contar("resposta") != 1 || contar("retomada") != 0 {
		t.Error("bloqueio em wait ou retomada prematura")
	}
	if _, _, err := s.AtualizarStatus(ctx, &c, u, MudancaStatus{Status: "rev", Papel: ponteiro("revisao"), Rodada: ponteiro(1)}); err != nil {
		t.Fatal(err)
	}
	if contar("retomada") != 1 {
		t.Error("retomada ausente")
	}
	if _, err := s.RegistrarRevisao(ctx, &c, u, NovaRevisao{Rodada: 1, Resultado: "devolvida", Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo")}); err != nil {
		t.Fatal(err)
	}
	if contar("elegivel") != 2 {
		t.Error("sem fila da devolução")
	}
}

func TestR2RevisaoLegada171(t *testing.T) {
	for _, qtd := range []int{1, 2} {
		s := novoStore(t)
		ctx := context.Background()
		c := coord(t, s, "legada", "w1:p2", "orq")
		u := refs.US{Projeto: "orq", Ref: 171}
		o := onda(t, s, c, NovaOnda{Titulo: "legada", Ate: "mr-pronta", US: []refs.US{u}})
		for i := range qtd {
			if _, err := s.RegistrarTelemetria(ctx, &c, u, NovoEventoTelemetria{Tipo: "revisao_inicio", Chave: []string{"antiga", "outra"}[i], Rodada: ponteiro(1), Papel: ponteiro("revisao")}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.RegistrarRevisao(ctx, &c, u, NovaRevisao{Rodada: 1, Resultado: "aprovada", Achados: &AchadosRevisao{}}); err != nil {
			t.Fatal(err)
		}
		ver, err := s.VerOnda(ctx, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		fechou := false
		for _, e := range ver.US[0].Telemetria {
			if e.Tipo == "revisao_fim" {
				fechou = true
				if strVal(e.Causa) != "entrega_ausente" {
					t.Fatalf("sem causa %+v", e)
				}
			}
		}
		if fechou != (qtd == 1) {
			t.Fatalf("aberturas %d, fechamento %v", qtd, fechou)
		}
	}
}

func TestR2Consumo171(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	c := coord(t, s, "consumo", "w1:p2", "orq")
	u := refs.US{Projeto: "orq", Ref: 171}
	o := onda(t, s, c, NovaOnda{Titulo: "consumo", Ate: "mr-pronta", US: []refs.US{u}})
	for _, e := range []NovoEventoTelemetria{
		{Tipo: "despacho", Chave: "auto:inicio", Referencia: ponteiro(referenciaReserva(12, "")), OrigemEm: ponteiro("2026-12-01T10:00:00Z")},
		{Tipo: "relatorio_disponivel", Chave: "auto:fim", Referencia: ponteiro(referenciaReserva(12, "https://github.com/BasisTI/orq/pull/107")), OrigemEm: ponteiro("2026-12-01T10:05:00Z")},
		{Tipo: "revisao_inicio", Chave: "auto:revisao", Referencia: ponteiro("res:13"), OrigemEm: ponteiro("2026-12-01T10:06:00Z")},
		{Tipo: "revisao_fim", Chave: "auto:parecer", Referencia: ponteiro("res:13"), ObservadoEm: ponteiro("2026-12-01T12:06:00Z")},
	} {
		e.Papel = ponteiro("implementacao")
		if strings.HasPrefix(e.Tipo, "revisao_") {
			e.Papel = ponteiro("revisao")
		}
		e.Rodada = ponteiro(1)
		if _, err := s.RegistrarTelemetria(ctx, &c, u, e); err != nil {
			t.Fatal(err)
		}
	}
	rel, err := s.ConsultarConsumo(ctx, &c, FiltroConsumo{OndaID: o.ID})
	if err != nil || rel.Resumo.TempoEsperaBrutoS == nil || *rel.Resumo.TempoEsperaBrutoS != 300 || rel.Resumo.Lacunas.ParesEsperaEmAberto != 1 {
		t.Fatalf("consumo %+v %v", rel.Resumo, err)
	}
}

func TestR3FilaCI171(t *testing.T) {
	for _, antes := range []bool{true, false} {
		t.Run(map[bool]string{true: "antecipado", false: "tardio"}[antes], func(t *testing.T) {
			s := novoStore(t)
			ctx := context.Background()
			c := coord(t, s, "ci", "w1:p1", "orq")
			u := us(t, "orq/171")
			o := onda(t, s, c, NovaOnda{Titulo: "fila", US: []refs.US{u}})
			pr := "https://github.com/BasisTI/orq/pull/107"
			sha := strings.Repeat("b", 40)
			if _, err := s.AssinarCI(ctx, &c, AssinaturaCI{MRURL: pr, USProjeto: u.Projeto, USRef: u.Ref}); err != nil {
				t.Fatal(err)
			}
			aceite := func(head string, id int64) {
				t.Helper()
				_, err := s.RegistrarObservacaoCI(ctx, ObservacaoCI{Forja: "github", Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 107, MRURL: pr, SHA: head, PipelineID: id, PipelineStatus: "success", EstadoAceite: EstadoAceiteAceita})
				if err != nil {
					t.Fatal(err)
				}
			}
			conferir := func(qtd int, em string) {
				t.Helper()
				ver, err := s.VerOnda(ctx, o.ID)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, e := range ver.US[0].Telemetria {
					if e.Tipo == "elegivel" && strVal(e.Papel) == "revisao" {
						n++
						if e.Rodada == nil || *e.Rodada != 1 || strVal(e.OrigemEm) != em {
							t.Fatalf("origem=%s esperada=%s", strVal(e.OrigemEm), em)
						}
					}
				}
				if n != qtd {
					t.Fatalf("filas de revisão %d, esperadas %d", n, qtd)
				}
			}
			aceite(strings.Repeat("a", 40), 1)
			if antes {
				aceite(sha, 2)
			}
			conferir(0, "")
			p := PedidoIniciarTransicao{OrigemEtapa: "implementacao", Rodada: 1, PRURL: pr, SHA: sha, TitularExecucao: "teste", RelatorioHash: "h", Veredito: "entregue"}
			tr, err := s.IniciarTransicao(ctx, &c, u, p)
			if err != nil {
				t.Fatal(err)
			}
			em := tr.Transicao.CriadoEm
			if !antes {
				conferir(0, "")
				aceite(sha, 2)
				feed, err := s.ConsultarAcompanhamento(ctx, &c, PedidoConsultaAcompanhamento{OndaID: o.ID})
				if err != nil {
					t.Fatal(err)
				}
				em = ""
				for _, ev := range feed.Eventos {
					if ev.Tipo == TipoEventoCIResultado && ev.Evidencia["sha"] == sha {
						em = ev.RegistradoEm
					}
				}
				if em == "" {
					t.Fatal("aceite ausente")
				}
			}
			conferir(1, em)
			aceite(sha, 2)
			if r, err := s.IniciarTransicao(ctx, &c, u, p); err != nil || !r.Reaproveitada {
				t.Fatalf("replay %v", err)
			}
			conferir(1, em)
		})
	}
}

func TestR3FilaDependenciaEAbortada171(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	c := coord(t, s, "dependencia", "w1:p1", "orq")
	a, b := us(t, "orq/170"), us(t, "orq/171")
	o := onda(t, s, c, NovaOnda{Titulo: "dep", US: []refs.US{a, b}, Deps: [][2]refs.US{{b, a}}})
	conferir := func(qtd int) {
		t.Helper()
		ver, err := s.VerOnda(ctx, o.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(ver.US[1].Telemetria) != qtd {
			t.Fatalf("fila dependente %+v", ver.US[1].Telemetria)
		}
	}
	conferir(0)
	if _, _, err := s.AtualizarStatus(ctx, &c, a, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	conferir(1)
	antes, err := s.Diario(ctx, &c, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Falha na última escrita da decisão, dentro do esquema isolado do teste.
	if err := s.escrever(ctx, func(tx *tx) error {
		_, err := tx.ExecContext(ctx, `ALTER TABLE telemetria_evento ADD CONSTRAINT abortar_fila_r2 CHECK (tipo <> 'elegivel' OR rodada IS DISTINCT FROM 2)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = s.IniciarTransicao(ctx, &c, b, PedidoIniciarTransicao{OrigemEtapa: "revisao", Rodada: 1, PRURL: "https://github.com/BasisTI/orq/pull/107", SHA: strings.Repeat("b", 40), TitularExecucao: "teste", Veredito: "devolvida", RelatorioHash: "h", RegistrarRevisao: &NovaRevisao{Rodada: 1, Resultado: "devolvida", Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo")}})
	if err == nil || !strings.Contains(err.Error(), "abortar_fila_r2") {
		t.Fatalf("não alcançou o aborto da fila: %v", err)
	}
	trs, err := s.ConsultarTransicaoExecucao(ctx, &c, FiltroTransicaoExecucao{US: &b})
	if err != nil || len(trs) != 0 {
		t.Fatalf("transição persistiu após aborto: %v %v", trs, err)
	}
	ver, err := s.VerOnda(ctx, o.ID)
	if err != nil || len(ver.US[1].Revisoes) != 0 {
		t.Fatalf("revisão persistiu após aborto: %v", err)
	}
	conferir(1)
	depois, err := s.Diario(ctx, &c, FiltroDiario{OndaID: o.ID})
	if err != nil || len(antes) != len(depois) {
		t.Fatal("diário sem rollback", err)
	}
}
