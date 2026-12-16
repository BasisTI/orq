package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func TestR9ContratoO1O2O7O10ES9(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-145", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-outro", Pane: "wA:p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{
		Nome:   "r9-contrato",
		Titulo: "Contrato R9",
		US:     []refs.US{u145},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	resv := prepararDespachoVivo(t, st, &c1, o.ID, u145, "w1:p31", 1)
	pr1 := "https://github.com/BasisTI/orq/pull/78"
	sha1 := "1111111111111111111111111111111111111111"

	// 1. O1: outro coordenador NÃO pode encerrar tentativa autorizada de coord-145 via --relatorio-valido!
	rAut, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-aut", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 3,
	})
	if err != nil || !rAut.Autorizada {
		t.Fatalf("esperava autorizada, err=%v res=%+v", err, rAut)
	}
	if _, err := st.SolicitarRetomada(ctx, &c2, u145, PedidoRetomada{
		Chave: "r9-rel-outro", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(3), RelatorioValido: true,
	}); err == nil {
		t.Fatalf("O1 R9: outro coordenador não deveria encerrar autorizada alheia por entrega")
	}

	// Confirma pré-envio -> em_envio -> incerta (pelo titular).
	rPre, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-aut", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("sess-A"), ConfirmarPreEnvio: true,
	})
	if err != nil || !rPre.Autorizada {
		t.Fatalf("pre falhou: err=%v res=%+v", err, rPre)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave: "r9-aut", Status: StatusRetomadaIncerta, TokenEnvio: rPre.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. O7: pergunta de sentido inverso ("Manter bloqueado o reenvio da tentativa r9-aut?") com "Sim" é recusada!
	pInv, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Manter bloqueado o reenvio da tentativa r9-aut?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pInvRef, _ := refs.ParsePend(pInv.Chave)
	_, _ = st.ResponderPendencia(ctx, &c1, pInvRef, Resposta{Texto: "Sim", Por: "chat"})
	_, _ = st.ResolverPendencia(ctx, &c1, pInvRef, "")
	if _, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-inv", Rodada: 1, Modo: ModoRetomadaManual,
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pInv.Chave),
	}); err == nil {
		t.Fatalf("O7 R9: pergunta de sentido inverso respondida com 'Sim' não deveria autorizar reenvio")
	}

	// 3. O7: resposta condicional ("Autorizo somente se a diretoria aprovar") é recusada!
	pCond, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Reenviar a tentativa r9-aut?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pCondRef, _ := refs.ParsePend(pCond.Chave)
	_, _ = st.ResponderPendencia(ctx, &c1, pCondRef, Resposta{Texto: "Autorizo somente se a diretoria aprovar", Por: "chat"})
	_, _ = st.ResolverPendencia(ctx, &c1, pCondRef, "")
	if _, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-cond", Rodada: 1, Modo: ModoRetomadaManual,
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pCond.Chave),
	}); err == nil {
		t.Fatalf("O7 R9: resposta condicional não deveria autorizar reenvio")
	}

	// 4. O1 + S9: resposta afirmativa válida -> outro coordenador NÃO pode consumir nem reconciliar!
	// Titular reconcilia com SomenteReconciliar=true sem abrir nova tentativa!
	pSim, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Reenviar a tentativa r9-aut?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pSimRef, _ := refs.ParsePend(pSim.Chave)
	_ = responderOpcaoCatalogo(st, &c1, pSimRef, AcaoAutorizarReenvio, "Autorizar novo envio")
	_, _ = st.ResolverPendencia(ctx, &c1, pSimRef, "")
	if _, err := st.SolicitarRetomada(ctx, &c2, u145, PedidoRetomada{
		Chave: "r9-outro-dec", Rodada: 1, Modo: ModoRetomadaManual,
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pSim.Chave),
	}); err == nil {
		t.Fatalf("O1 R9: outro coordenador não deveria reconciliar incerta alheia por decisão")
	}
	rSomRec, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-somente-rec", Rodada: 1, Modo: ModoRetomadaManual,
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, SomenteReconciliar: true, DecisaoHumana: ponteiro(pSim.Chave),
	})
	if err != nil || rSomRec.Autorizada || rSomRec.Acao != "reconciliada_sem_novo_envio" {
		t.Fatalf("S9 R9: esperava reconciliada_sem_novo_envio, err=%v res=%+v", err, rSomRec)
	}

	// 5. O10: grava v3 em entrega_rodada; nova tentativa em_envio sem mínimo explícito
	// NÃO pode aceitar v1 via AtualizarRetomada --entrega-antes-envio!
	if _, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-v3", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(3), RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	rNova, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-t2", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 3,
	})
	if err != nil || !rNova.Autorizada {
		t.Fatalf("esperava r9-t2 autorizada, err=%v res=%+v", err, rNova)
	}
	rPre2, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r9-t2", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("sess-A"), ConfirmarPreEnvio: true,
	})
	if err != nil || !rPre2.Autorizada {
		t.Fatalf("pre2 falhou: err=%v res=%+v", err, rPre2)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave: "r9-t2", Status: StatusRetomadaEvitadaRelatorio, TokenEnvio: rPre2.Retomada.TokenEnvio,
		EntregaAntesEnvio: true, VersaoEntrega: ponteiro(1),
	}); err == nil {
		t.Fatalf("O10 R9: AtualizarRetomada --entrega-antes-envio v1 após v3 persistida deveria falhar")
	}

	// 6. O2: "Decido adiar a decisão" e "Confirmo somente o recebimento" com código exato NÃO resolvem E1!
	var escCod string
	for r := 1; r <= 3; r++ {
		resA, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
			Rodada: r, PRURL: pr1, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resA.Avaliacao.DecisaoUnica != nil {
			escCod = resA.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	for _, respRuim := range []string{"Decido adiar a decisão", "Confirmo somente o recebimento"} {
		pRuim, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão "+escCod+" alfa "+pr1, "w1:p31")
		if err != nil {
			t.Fatal(err)
		}
		pRef, _ := refs.ParsePend(pRuim.Chave)
		_, _ = st.ResponderPendencia(ctx, &c1, pRef, Resposta{Texto: respRuim, Por: "chat"})
		if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
			PRURL: pr1, ClasseCausa: "alfa", PendenciaChave: ponteiro(pRuim.Chave), Resolver: true,
		}); err == nil {
			t.Fatalf("O2 R9: resposta %q não deveria resolver escalada %s", respRuim, escCod)
		}
	}
}
