package central

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRegressaoR3_O1ReservaLiberadaBuildEPreEnvio(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	baseT := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return baseT }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r3", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "r3-o1",
		Titulo: "Regressão O1 R3",
		US:     []refs.US{{Projeto: "orq", Ref: 201}, {Projeto: "orq", Ref: 202}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 201}
	u2 := refs.US{Projeto: "orq", Ref: 202}

	// Cenário 1: reserva de agente liberada -> sem --reserva NÃO pode usar pane remanescente da US!
	resv1 := prepararDespachoVivo(t, st, &c, o.ID, u1, "w1:p31", 1)
	baseT = baseT.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &c, PedidoLiberacao{
		ID:             resv1.ID,
		Dono:           c.Nome,
		Geracao:        resv1.Geracao,
		Motivo:         "concluido",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: baseT.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	rSolta, err := st.SolicitarRetomada(ctx, &c, u1, PedidoRetomada{
		Chave:      "o1-solta",
		Rodada:     1,
		Geracao:    ponteiro(resv1.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rSolta.Autorizada || rSolta.Impedimento != "reserva_agente_inativa" {
		t.Fatalf("O1: reserva liberada sem --reserva deveria retornar reserva_agente_inativa, veio %+v", rSolta)
	}

	// Cenário 2: reserva build_pesado sem pane NÃO pode ser autorizada como reserva de agente!
	resvExec := prepararDespachoVivo(t, st, &c, o.ID, u2, "w1:p31", 1)
	resvBuild, err := st.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID:           o.ID,
		US:               &u2,
		Classe:           ClasseBuildPesado,
		Dono:             c.Nome,
		ChaveIdempotente: "resv-build-202",
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	rBuildExp, err := st.SolicitarRetomada(ctx, &c, u2, PedidoRetomada{
		Chave:      "o1-build-explicita",
		Rodada:     1,
		ReservaID:  ponteiro(resvBuild.ID),
		PaneID:     ponteiro("w1:p99"),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rBuildExp.Autorizada || !strings.HasPrefix(rBuildExp.Impedimento, "reserva_nao_e_agente") {
		t.Fatalf("O1: reserva build_pesado explícita deveria ser recusada, veio %+v", rBuildExp)
	}
	// Sem --reserva, com pane w1:p99 errado (enquanto executor está em w1:p31), deve comparar contra executor w1:p31 e recusar!
	rBuildImp, err := st.SolicitarRetomada(ctx, &c, u2, PedidoRetomada{
		Chave:      "o1-build-implicita",
		Rodada:     1,
		PaneID:     ponteiro("w1:p99"),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rBuildImp.Autorizada || rBuildImp.Impedimento != "pane_divergente_reserva" {
		t.Fatalf("O1: sem --reserva deveria validar contra executor w1:p31 e recusar w1:p99, veio %+v", rBuildImp)
	}

	// Cenário 3 (S2): ConfirmarPreEnvio detecta reserva liberada entre autorização e envio!
	rAut, err := st.SolicitarRetomada(ctx, &c, u2, PedidoRetomada{
		Chave:      "o1-pre-envio",
		Rodada:     1,
		ReservaID:  ponteiro(resvExec.ID),
		Geracao:    ponteiro(resvExec.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil || !rAut.Autorizada {
		t.Fatalf("esperava autorizar u2, err=%v res=%+v", err, rAut)
	}
	baseT = baseT.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &c, PedidoLiberacao{
		ID:             resvExec.ID,
		Dono:           c.Nome,
		Geracao:        resvExec.Geracao,
		Motivo:         "liberada_no_meio",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: baseT.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	rPre, err := st.SolicitarRetomada(ctx, &c, u2, PedidoRetomada{
		Chave:             "o1-pre-envio",
		Rodada:            1,
		ReservaID:         ponteiro(resvExec.ID),
		Geracao:           ponteiro(resvExec.Geracao),
		PaneID:            ponteiro("w1:p31"),
		ConfirmarPreEnvio: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rPre.Autorizada || rPre.Impedimento != "reserva_encerrada" {
		t.Fatalf("S2: ConfirmarPreEnvio deveria detectar reserva_encerrada, veio %+v", rPre)
	}
}

func TestRegressaoR3_O2PendenciaAlheiaEReplayResolucaoEO3ReplayAprovacao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 20, 10, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-o2", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "r3-o2",
		Titulo: "Regressão O2/O3 R3",
		US:     []refs.US{{Projeto: "orq", Ref: 203}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	}); err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 203}
	pr := "https://github.com/BasisTI/orq/pull/76"

	// R1–R3 da classe alfa -> abre decisão
	for r := 1; r <= 3; r++ {
		agora = agora.Add(time.Minute)
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v" + string(rune('0'+r)), Natureza: NaturezaRecorrenciaHumana,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// O2.1: dúvida P1 "Qual nome da pasta?" respondida "src" NÃO pode resolver decisão da classe alfa!
	pDuv, err := st.AbrirPendencia(ctx, &c, u, "duvida", "Qual nome da pasta?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pDuvRef, _ := refs.ParsePend(pDuv.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pDuvRef, Resposta{Texto: "src", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	_, errDuv := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "alfa", PendenciaChave: ponteiro(pDuv.Chave), Resolver: true,
	})
	var oe *output.Error
	if !errors.As(errDuv, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O2: dúvida alheia deveria ser recusada com %s, veio %v", CodigoPendenciaNaoCorrespondente, errDuv)
	}

	// O2.2: decisão P2 legítima sobre alfa com código da escalada -> resolve R1–R3 (rodada_decisao = 3)
	escAlfa1 := gerarCodigoEscalada(u.Projeto, u.Ref, 1, pr, "alfa", 1)
	pDec1, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Recorrência da classe alfa na PR orq#76 ("+escAlfa1+")", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pDec1Ref, _ := refs.ParsePend(pDec1.Chave)
	if err := responderOpcaoCatalogo(st, &c, pDec1Ref, AcaoResolverEpisodio, "Redesenhar agora"); err != nil {
		t.Fatal(err)
	}
	dec1, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "alfa", PendenciaChave: ponteiro(pDec1.Chave), Resolver: true,
	})
	if err != nil || dec1.RodadaDecisao == nil || *dec1.RodadaDecisao != 3 {
		t.Fatalf("O2: esperava rodada_decisao=3, err=%v dec=%+v", err, dec1)
	}

	// R4–R6 da classe alfa -> na R6 deve REABRIR decisão (status=aberta)!
	for r := 4; r <= 6; r++ {
		agora = agora.Add(time.Minute)
		res, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v" + string(rune('0'+r)), Natureza: NaturezaRecorrenciaHumana,
		})
		if err != nil {
			t.Fatal(err)
		}
		if r == 6 && (res.Avaliacao.Acao != AcaoClasseInterromperEDecidir || res.Avaliacao.DecisaoUnica == nil || res.Avaliacao.DecisaoUnica.Status != StatusDecisaoClasseAberta) {
			t.Fatalf("O2: R6 deveria reabrir decisão (status=aberta), veio %+v", res.Avaliacao)
		}
	}
	// Repetir o comando antigo de resolução com P2 (já consumida!) deve FALHAR e NÃO suprimir R6!
	_, errReuso := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "alfa", PendenciaChave: ponteiro(pDec1.Chave), Resolver: true,
	})
	if !errors.As(errReuso, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O2: reusar P2 antiga para suprimir R6 deveria falhar com %s, veio %v", CodigoPendenciaNaoCorrespondente, errReuso)
	}

	// O3: aprovar R7 aaaaaaa, aprovar R8 bbbbbbb (após achados R1-R6), repetir aprovação R7 -> R8 bbbbbbb preservada!
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 7, PRURL: pr, SHA: "aaaaaaa1111111"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 8, PRURL: pr, SHA: "bbbbbbb2222222"}); err != nil {
		t.Fatal(err)
	}
	apRep, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 7, PRURL: pr, SHA: "aaaaaaa1111111"})
	if err != nil || apRep.Rodada != 8 || apRep.SHA != "bbbbbbb2222222" {
		t.Fatalf("O3: replay de aprovação R7 não pode sobrescrever R8 bbbbbbb, veio err=%v ap=%+v", err, apRep)
	}
	_, errR9 := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 9, PRURL: pr, ClasseCausa: "beta", Severidade: "serio", Variante: "v9", SHA: ponteiro("bbbbbbb2222222"),
	})
	if !errors.As(errR9, &oe) || oe.Code != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("O3: achado R9 no mesmo SHA aprovado bbbbbbb deveria ser recusado, veio %v", errR9)
	}
}

func TestRegressaoR3_O7QuedaAutorizadaEO8ContagemSemDuplicacao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	baseT := time.Date(2026, 12, 15, 20, 30, 0, 0, time.UTC)
	st.Now = func() time.Time { return baseT }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-o78", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "r3-o78",
		Titulo: "Regressão O7/O8 R3",
		US:     []refs.US{{Projeto: "orq", Ref: 204}, {Projeto: "orq", Ref: 205}, {Projeto: "orq", Ref: 206}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u204 := refs.US{Projeto: "orq", Ref: 204}
	u205 := refs.US{Projeto: "orq", Ref: 205}
	u206 := refs.US{Projeto: "orq", Ref: 206}
	resv4 := prepararDespachoVivo(t, st, &c, o.ID, u204, "w1:p31", 1)
	resv5 := prepararDespachoVivo(t, st, &c, o.ID, u205, "w1:p32", 1)
	resv6 := prepararDespachoVivo(t, st, &c, o.ID, u206, "w1:p33", 1)

	// O7: autorizada seguida de queda antes de enviar -> --reconciliar-anterior recupera sem contar como envio!
	if r, err := st.SolicitarRetomada(ctx, &c, u204, PedidoRetomada{
		Chave: "o7-crash-1", Rodada: 1, ReservaID: ponteiro(resv4.ID), Geracao: ponteiro(resv4.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil || !r.Autorizada {
		t.Fatalf("O7 setup: err=%v r=%+v", err, r)
	}
	rRec, err := st.SolicitarRetomada(ctx, &c, u204, PedidoRetomada{
		Chave: "o7-crash-2", Rodada: 1, ReservaID: ponteiro(resv4.ID), Geracao: ponteiro(resv4.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done", ReconciliarAnterior: true,
	})
	if err != nil || !rRec.Autorizada {
		t.Fatalf("O7: --reconciliar-anterior deveria recuperar autorizada interrompida, err=%v res=%+v", err, rRec)
	}

	// O8.1: autorizada + --relatorio-valido (e consulta repetida com outra chave) = exatamente 1 evitada!
	if _, err := st.SolicitarRetomada(ctx, &c, u205, PedidoRetomada{
		Chave: "o8-aut", Rodada: 1, ReservaID: ponteiro(resv5.ID), Geracao: ponteiro(resv5.Geracao), PaneID: ponteiro("w1:p32"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u205, PedidoRetomada{Chave: "o8-rel-1", Rodada: 1, RelatorioValido: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u205, PedidoRetomada{Chave: "o8-rel-2", Rodada: 1, RelatorioValido: true}); err != nil {
		t.Fatal(err)
	}

	// O8.2: incerta + --relatorio-valido preserva incerta (Automaticas=0, Incertas=1, Evitadas=0 nesta US)!
	if _, err := st.SolicitarRetomada(ctx, &c, u206, PedidoRetomada{
		Chave: "o8-inc", Rodada: 1, ReservaID: ponteiro(resv6.ID), Geracao: ponteiro(resv6.Geracao), PaneID: ponteiro("w1:p33"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	preInc, err := st.SolicitarRetomada(ctx, &c, u206, PedidoRetomada{
		Chave: "o8-inc", Rodada: 1, ReservaID: ponteiro(resv6.ID), Geracao: ponteiro(resv6.Geracao), PaneID: ponteiro("w1:p33"), ConfirmarPreEnvio: true,
	})
	if err != nil || !preInc.Autorizada {
		t.Fatalf("preInc falhou: err=%v res=%+v", err, preInc)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u206, AtualizacaoRetomada{Chave: "o8-inc", Status: StatusRetomadaIncerta, TokenEnvio: preInc.Retomada.TokenEnvio, Impedimento: ponteiro("timeout")}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u206, PedidoRetomada{Chave: "o8-inc-rel", Rodada: 1, RelatorioValido: true}); err != nil {
		t.Fatal(err)
	}

	m205, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID, US: &u205})
	if err != nil {
		t.Fatal(err)
	}
	if m205.Resumo.Retomadas.EvitadasPorRelatorio != 1 || m205.Resumo.Retomadas.Automaticas != 0 {
		t.Fatalf("O8.1: esperava exatamente 1 evitada e 0 automáticas em u205, veio %+v", m205.Resumo.Retomadas)
	}
	m206, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID, US: &u206})
	if err != nil {
		t.Fatal(err)
	}
	if m206.Resumo.Retomadas.Incertas != 1 || m206.Resumo.Retomadas.Automaticas != 0 || m206.Resumo.Retomadas.EvitadasPorRelatorio != 0 {
		t.Fatalf("O8.2: relatório após envio incerto deve preservar incertas=1, auto=0, evitadas=0, veio %+v", m206.Resumo.Retomadas)
	}
}
