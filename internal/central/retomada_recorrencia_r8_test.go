package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func TestR8ContratoComumO1O2O3O7O10(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 2, 0, 0, 0, time.UTC)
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
		Nome:   "r8-contrato",
		Titulo: "Contrato comum R8",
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
	sha2 := "2222222222222222222222222222222222222222"

	// 1. O1 + O7: autorizada NÃO pode saltar para enviada diretamente, e outro coordenador NÃO pode
	// reconciliar tentativa autorizada de coord-145!
	rAut, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "r8-envio1",
		Rodada:        1,
		PRURL:         ponteiro(pr1),
		SHA:           ponteiro(sha1),
		VersaoEntrega: ponteiro(3),
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		SessaoID:      ponteiro("sess-A"),
		StatusPane:    "done",
		MaxTentativas: 2,
	})
	if err != nil || !rAut.Autorizada {
		t.Fatalf("esperava autorizada, err=%v res=%+v", err, rAut)
	}
	// O7: salto direto autorizada -> enviada deve falhar com transicao_invalida!
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave:  "r8-envio1",
		Status: StatusRetomadaEnviada,
	}); err == nil {
		t.Fatalf("O7 R8: autorizada -> enviada sem ConfirmarPreEnvio deveria ser recusada")
	}
	// O1: outro coordenador tentando --reconciliar-anterior sobre autorizada de coord-145 é recusado!
	rOutro, err := st.SolicitarRetomada(ctx, &c2, u145, PedidoRetomada{
		Chave:               "r8-envio2-outro",
		Rodada:              1,
		PRURL:               ponteiro(pr1),
		SHA:                 ponteiro(sha1),
		ReservaID:           ponteiro(resv.ID),
		Geracao:             ponteiro(resv.Geracao),
		PaneID:              ponteiro("w1:p31"),
		SessaoID:            ponteiro("sess-A"),
		StatusPane:          "done",
		MaxTentativas:       2,
		ReconciliarAnterior: true,
	})
	// R12: a recusa por titularidade agora é única (erro coordenador_divergente, sem gravar nada).
	if rOutro.Autorizada || (codigoErro(err) != "coordenador_divergente" && rOutro.Impedimento != "coordenador_divergente") {
		t.Fatalf("O1 R8: outro coordenador não deveria reconciliar autorizada alheia, err=%v res=%+v", err, rOutro)
	}

	// Confirma pré-envio -> em_envio -> incerta (pelo titular).
	rPre, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:             "r8-envio1",
		Rodada:            1,
		PRURL:             ponteiro(pr1),
		SHA:               ponteiro(sha1),
		ReservaID:         ponteiro(resv.ID),
		Geracao:           ponteiro(resv.Geracao),
		PaneID:            ponteiro("w1:p31"),
		SessaoID:          ponteiro("sess-A"),
		ConfirmarPreEnvio: true,
	})
	if err != nil || !rPre.Autorizada || rPre.Retomada.TokenEnvio == nil {
		t.Fatalf("esperava em_envio com token, err=%v res=%+v", err, rPre)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave:      "r8-envio1",
		Status:     StatusRetomadaIncerta,
		TokenEnvio: rPre.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. O7: "Rejeito o reenvio" e "Posso confirmar amanhã?" NÃO autorizam reenvio!
	for i, textoResp := range []string{"Rejeito o reenvio", "Posso confirmar amanhã?"} {
		pNeg, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Reenviar tentativa r8-envio1?", "w1:p31")
		if err != nil {
			t.Fatal(err)
		}
		pRef, _ := refs.ParsePend(pNeg.Chave)
		if _, err := st.ResponderPendencia(ctx, &c1, pRef, Resposta{Texto: textoResp, Por: "chat"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResolverPendencia(ctx, &c1, pRef, ""); err != nil {
			t.Fatal(err)
		}
		_, errRec := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
			Chave:               "r8-rejeit-" + string(rune('a'+i)),
			Rodada:              1,
			Modo:                ModoRetomadaManual,
			ReservaID:           ponteiro(resv.ID),
			Geracao:             ponteiro(resv.Geracao),
			PaneID:              ponteiro("w1:p31"),
			StatusPane:          "done",
			MaxTentativas:       2,
			ReconciliarAnterior: true,
			DecisaoHumana:       ponteiro(pNeg.Chave),
		})
		if errRec == nil {
			t.Fatalf("O7 R8: resposta %q não deveria autorizar reenvio", textoResp)
		}
	}

	// 3. O10: v1, v1, v3, v1 -> só v3 é aceita e gravada; v1 após v3 (com tentativa encerrada) continua bloqueada!
	for i := 0; i < 2; i++ {
		rV1, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
			Chave: "r8-rel-v1-" + string(rune('a'+i)), Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
			VersaoEntrega: ponteiro(1), RelatorioValido: true,
		})
		if err != nil || rV1.Acao != "entrega_incompativel" {
			t.Fatalf("O10 R8: v1 antes de v3 deveria retornar entrega_incompativel, err=%v res=%+v", err, rV1)
		}
	}
	rV3, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r8-rel-v3", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(3), RelatorioValido: true,
	})
	if err != nil || rV3.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("O10 R8: v3 deveria ser aceita, err=%v res=%+v", err, rV3)
	}
	// Agora tentativa está encerrada; v1 posterior DEVE continuar entrega_incompativel!
	rV1Pos, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r8-rel-v1-pos", Rodada: 1, PRURL: ponteiro(pr1), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true,
	})
	if err != nil || rV1Pos.Acao != "entrega_incompativel" {
		t.Fatalf("O10 R8: v1 após v3 encerrada deveria retornar entrega_incompativel, err=%v res=%+v", err, rV1Pos)
	}

	// 4. O2: episódio 1 exige código exato da escalada e decisão afirmativa conclusiva!
	var escCodigo string
	for r := 1; r <= 3; r++ {
		resAch, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
			Rodada: r, PRURL: pr1, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resAch.Avaliacao.DecisaoUnica != nil {
			escCodigo = resAch.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	if escCodigo == "" {
		t.Fatalf("esperava escalada_codigo na 3ª ocorrência")
	}
	// Sem código da escalada no episódio 1 -> recusado!
	pSemCod, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Arquivar relatório alfa em "+pr1, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pSemRef, _ := refs.ParsePend(pSemCod.Chave)
	_, _ = st.ResponderPendencia(ctx, &c1, pSemRef, Resposta{Texto: "Sim", Por: "chat"})
	if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: pr1, ClasseCausa: "alfa", PendenciaChave: ponteiro(pSemCod.Chave), Resolver: true,
	}); err == nil {
		t.Fatalf("O2 R8: episódio 1 sem escalada_codigo deveria ser recusado")
	}
	// Com código exato, mas resposta negativa ou inconclusiva -> recusado!
	for _, respRuim := range []string{"Não autorizo prosseguir", "Ainda vou decidir"} {
		pRuim, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão "+escCodigo+" alfa "+pr1, "w1:p31")
		if err != nil {
			t.Fatal(err)
		}
		pRuimRef, _ := refs.ParsePend(pRuim.Chave)
		_, _ = st.ResponderPendencia(ctx, &c1, pRuimRef, Resposta{Texto: respRuim, Por: "chat"})
		if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
			PRURL: pr1, ClasseCausa: "alfa", PendenciaChave: ponteiro(pRuim.Chave), Resolver: true,
		}); err == nil {
			t.Fatalf("O2 R8: resposta %q não deveria resolver escalada %s", respRuim, escCodigo)
		}
	}
	// Com código exato e resposta afirmativa -> resolve!
	pBoa, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão "+escCodigo+" alfa "+pr1, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pBoaRef, _ := refs.ParsePend(pBoa.Chave)
	_ = responderOpcaoCatalogo(st, &c1, pBoaRef, AcaoResolverEpisodio, "Redesenhar agora")
	if decOk, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: pr1, ClasseCausa: "alfa", PendenciaChave: ponteiro(pBoa.Chave), Resolver: true,
	}); err != nil || decOk.Status != StatusDecisaoClasseResolvida {
		t.Fatalf("O2 R8: resposta afirmativa com código exato deveria resolver, err=%v dec=%+v", err, decOk)
	}

	// 5. O3: primeira aprovação atrasada (SEM histórico prévio) após achado posterior é ignorada!
	pr2 := "https://github.com/BasisTI/skills/pull/101"
	if _, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
		Rodada: 3, PRURL: pr2, SHA: ponteiro(sha2), ClasseCausa: "beta", Severidade: "bloqueante", Variante: "achado r3",
	}); err != nil {
		t.Fatal(err)
	}
	apAtrasada, err := st.AprovarPR(ctx, &c1, u145, AprovacaoPR{Rodada: 2, PRURL: pr2, SHA: sha1})
	if err != nil {
		t.Fatal(err)
	}
	if apAtrasada.Vigente || !apAtrasada.ReplayIgnorado {
		t.Fatalf("O3 R8: 1ª aprovação atrasada R2 após achado R3 deveria retornar vigente=false replay_ignorado=true, veio %+v", apAtrasada)
	}
	// Achado R4 no mesmo SHA sha1 NÃO pode ser bloqueado por R2 atrasada!
	if _, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
		Rodada: 4, PRURL: pr2, SHA: ponteiro(sha1), ClasseCausa: "beta", Severidade: "serio", Variante: "r4 livre",
	}); err != nil {
		t.Fatalf("O3 R8: R4 no SHA %s não deveria ter sido bloqueado por R2 atrasada: %v", sha1, err)
	}
}
