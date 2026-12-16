package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func TestR7RegressoesO1O2O3O7O10ES2(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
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
		Nome:   "r7-regressoes",
		Titulo: "Regressões R7",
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
	sha3 := "3333333333333333333333333333333333333333"

	// 1. O1: outro coordenador NÃO pode cancelar tentativa autorizada de coord-145.
	rAut, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "r7-o1-titular",
		Rodada:        1,
		PRURL:         ponteiro(pr1),
		SHA:           ponteiro(sha1),
		VersaoEntrega: ponteiro(3),
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		SessaoID:      ponteiro("sess-A"),
		StatusPane:    "done",
		MaxTentativas: 1,
	})
	if err != nil || !rAut.Autorizada {
		t.Fatalf("esperava retomada autorizada, err=%v res=%+v", err, rAut)
	}
	if _, err := st.AtualizarRetomada(ctx, &c2, u145, AtualizacaoRetomada{
		Chave:  "r7-o1-titular",
		Status: StatusRetomadaCancelada,
	}); err == nil {
		t.Fatalf("O1: outro coordenador não deveria cancelar tentativa autorizada de coord-145")
	}

	// 2. S2: ConfirmarPreEnvio recusa troca de sessão (sess-A -> sess-B) no mesmo pane.
	rSess, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:             "r7-o1-titular",
		Rodada:            1,
		PRURL:             ponteiro(pr1),
		SHA:               ponteiro(sha1),
		ReservaID:         ponteiro(resv.ID),
		Geracao:           ponteiro(resv.Geracao),
		PaneID:            ponteiro("w1:p31"),
		SessaoID:          ponteiro("sess-B"),
		ConfirmarPreEnvio: true,
	})
	if err != nil || rSess.Autorizada || rSess.Impedimento != "sessao_mudou_no_envio" {
		t.Fatalf("S2: esperava sessao_mudou_no_envio, err=%v res=%+v", err, rSess)
	}

	// 3. O10: RelatorioValido com mesma PR e versão inferior (v1 < v3) devolve entrega_incompativel.
	rRelVelha, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:           "r7-o1-rel-v1",
		Rodada:          1,
		PRURL:           ponteiro(pr1),
		SHA:             ponteiro(sha1),
		VersaoEntrega:   ponteiro(1),
		RelatorioValido: true,
	})
	if err != nil || rRelVelha.Acao != "entrega_incompativel" {
		t.Fatalf("O10: esperava acao=entrega_incompativel para v1 < v3, err=%v res=%+v", err, rRelVelha)
	}

	// Confirma pré-envio com a sessão correta (sess-A) -> em_envio com TokenEnvio.
	rPre, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:             "r7-o1-titular",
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
		t.Fatalf("esperava confirmado_pre_envio com token, err=%v res=%+v", err, rPre)
	}
	tok := *rPre.Retomada.TokenEnvio

	// 4. O10: AtualizarRetomada --entrega-antes-envio com versão 1 < 3 é recusado!
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave:             "r7-o1-titular",
		Status:            StatusRetomadaEvitadaRelatorio,
		TokenEnvio:        ponteiro(tok),
		EntregaAntesEnvio: true,
		VersaoEntrega:     ponteiro(1),
	}); err == nil {
		t.Fatalf("O10: --entrega-antes-envio com versao 1 < 3 deveria ser recusado")
	}

	// 5. O7: marca enviada e comprova que enviada -> cancelada é recusada (nunca devolve orçamento).
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave:      "r7-o1-titular",
		Status:     StatusRetomadaEnviada,
		TokenEnvio: ponteiro(tok),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{
		Chave:  "r7-o1-titular",
		Status: StatusRetomadaCancelada,
	}); err == nil {
		t.Fatalf("O7: transição enviada -> cancelada deveria ser recusada")
	}

	// 6. O7: "Reenvio vedado" e "Publicar primeiro o manual de documentação?" não autorizam reenvio!
	pVedado, err := st.AbrirPendencia(ctx, &c1, u145, "duvida", "Reenvio da tentativa r7-o1-titular?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pVedRef, err := refs.ParsePend(pVedado.Chave)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &c1, pVedRef, Resposta{Texto: "Reenvio vedado", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pVedRef, ""); err != nil {
		t.Fatal(err)
	}
	rVed, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "r7-o7-vedado",
		Rodada:        1,
		Modo:          ModoRetomadaManual,
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		StatusPane:    "done",
		MaxTentativas: 1,
		DecisaoHumana: ponteiro(pVedado.Chave),
	})
	if err != nil || rVed.Autorizada {
		t.Fatalf("O7: 'Reenvio vedado' não deveria autorizar reenvio, err=%v res=%+v", err, rVed)
	}

	pOutroTema, err := st.AbrirPendencia(ctx, &c1, u145, "duvida", "Publicar primeiro o manual de documentação?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pTemaRef, err := refs.ParsePend(pOutroTema.Chave)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &c1, pTemaRef, Resposta{Texto: "sim, publicar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pTemaRef, ""); err != nil {
		t.Fatal(err)
	}
	rTema, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "r7-o7-tema",
		Rodada:        1,
		Modo:          ModoRetomadaManual,
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		StatusPane:    "done",
		MaxTentativas: 1,
		DecisaoHumana: ponteiro(pOutroTema.Chave),
	})
	if err != nil || rTema.Autorizada {
		t.Fatalf("O7: pendência de outro tema não deveria autorizar reenvio, err=%v res=%+v", err, rTema)
	}

	// 7. O2: pendência aberta e respondida ANTES da escalada (mesmo no mesmo segundo!) é recusada!
	pAntes, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão classe alfa em "+pr1, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pAntesRef, err := refs.ParsePend(pAntes.Chave)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &c1, pAntesRef, Resposta{Texto: "Sim, autorizo redesenhar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pAntesRef, ""); err != nil {
		t.Fatal(err)
	}
	for r := 1; r <= 3; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
			Rodada: r, PRURL: pr1, ClasseCausa: "alfa", Severidade: "serio", Variante: "v",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: pr1, ClasseCausa: "alfa", PendenciaChave: ponteiro(pAntes.Chave), Resolver: true,
	}); err == nil {
		t.Fatalf("O2: pendência aberta/respondida antes da escalada não deveria resolver a decisão")
	}

	// 8. O3: aprovação atrasada de rodada intermediária R2 após R1 aprovada + R3 achado invalidou
	// NÃO pode restaurar R2 como vigente!
	pr2 := "https://github.com/BasisTI/skills/pull/101"
	ap1, err := st.AprovarPR(ctx, &c1, u145, AprovacaoPR{Rodada: 1, PRURL: pr2, SHA: sha1})
	if err != nil || !ap1.Vigente {
		t.Fatalf("esperava R1 aprovada vigente, err=%v ap=%+v", err, ap1)
	}
	if _, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
		Rodada: 3, PRURL: pr2, SHA: ponteiro(sha3), ClasseCausa: "beta", Severidade: "bloqueante", Variante: "achado r3",
	}); err != nil {
		t.Fatal(err)
	}
	ap2Atrasada, err := st.AprovarPR(ctx, &c1, u145, AprovacaoPR{Rodada: 2, PRURL: pr2, SHA: sha2})
	if err != nil {
		t.Fatal(err)
	}
	if ap2Atrasada.Vigente || !ap2Atrasada.ReplayIgnorado {
		t.Fatalf("O3: aprovação atrasada R2 após achado R3 deveria ser ignorada (vigente=false, replay_ignorado=true), veio %+v", ap2Atrasada)
	}
	rec, err := st.ConsultarRecorrencia(ctx, &c1, FiltroRecorrencia{US: &u145, PRURL: pr2})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.PRsAprovadas) != 0 {
		t.Fatalf("O3: tabela de aprovações vigentes deveria permanecer vazia após R2 atrasada, veio %+v", rec.PRsAprovadas)
	}
}
