package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func TestR10ContratoO2O7O10O11(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-145", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	u146 := refs.US{Projeto: "orq", Ref: 146}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{
		Nome:   "r10-contrato",
		Titulo: "Contrato R10",
		US:     []refs.US{u145, u146},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	resv145 := prepararDespachoVivo(t, st, &c1, o.ID, u145, "w1:p31", 1)
	resv146 := prepararDespachoVivo(t, st, &c1, o.ID, u146, "w1:p32", 1)
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/76"
	sha1 := "f85b180111111111111111111111111111111111"

	// 1. O11: combinação --somente-reconciliar + --confirmar-pre-envio deve ser recusada ANTES de qualquer efeito!
	rAut, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r10-o11", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv145.ID), Geracao: ponteiro(resv145.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("A"), StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || !rAut.Autorizada {
		t.Fatalf("esperava autorizada, err=%v res=%+v", err, rAut)
	}
	if _, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r10-o11", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv145.ID), Geracao: ponteiro(resv145.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("A"), SomenteReconciliar: true, ConfirmarPreEnvio: true,
	}); err == nil {
		t.Fatalf("O11: combinação SomenteReconciliar+ConfirmarPreEnvio deveria ser recusada")
	}
	// Confirma que r10-o11 permaneceu em 'autorizada' (não transitou para em_envio!)
	listaO11, _ := st.ListarRetomadas(ctx, &c1, FiltroRetomadas{US: &u145, Rodada: 1})
	if len(listaO11) != 1 || listaO11[0].Status != StatusRetomadaAutorizada {
		t.Fatalf("O11: r10-o11 deveria permanecer autorizada, veio %+v", listaO11)
	}
	// Cancela r10-o11 para limpar antes dos próximos testes.
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{Chave: "r10-o11", Status: StatusRetomadaCancelada}); err != nil {
		t.Fatal(err)
	}

	// O11: SomenteReconciliar com reserva inexistente NÃO grava tentativa impedida!
	rInex, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r10-o11-inex", Rodada: 1, ReservaID: ponteiro(int64(999999)), Geracao: ponteiro(int64(1)),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", SomenteReconciliar: true,
	})
	if err != nil || rInex.Autorizada {
		t.Fatalf("O11: reserva inexistente deveria retornar impedimento, err=%v res=%+v", err, rInex)
	}
	listaO11Pos, _ := st.ListarRetomadas(ctx, &c1, FiltroRetomadas{US: &u145, Rodada: 1})
	for _, it := range listaO11Pos {
		if it.Chave == "r10-o11-inex" {
			t.Fatalf("O11: SomenteReconciliar com reserva inexistente não deveria gravar linha em retomada_tentativa")
		}
	}

	// 2. O10: mesma chave fixa-rel com v3 -> depois v1 DEVE retornar entrega_incompativel (nunca ja_registrada)!
	rV3, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "fixa-rel", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(3), RelatorioValido: true,
	})
	if err != nil || rV3.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("esperava relatorio_ja_disponivel para v3, err=%v res=%+v", err, rV3)
	}
	rV1MesmaChave, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "fixa-rel", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true,
	})
	if err != nil || rV1MesmaChave.Acao != "entrega_incompativel" {
		t.Fatalf("O10: v1 com mesma chave fixa-rel após v3 deveria retornar entrega_incompativel, veio err=%v res=%+v", err, rV1MesmaChave)
	}
	// Mesma chave fixa-rel para outra PR (skills#76) grava entrega de skills#76 sem ser mascarada!
	rSkillsMesmaChave, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "fixa-rel", Rodada: 1, PRURL: ponteiro(prSkills), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true,
	})
	if err != nil || rSkillsMesmaChave.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("O10: skills#76 com mesma chave deveria registrar entrega, veio err=%v res=%+v", err, rSkillsMesmaChave)
	}

	// 3. O2: opção neutra ("Deixar em aberto") e "Opção 99" sem catálogo NÃO resolvem E1!
	var escCod string
	for r := 1; r <= 3; r++ {
		resA, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
			Rodada: r, PRURL: prOrq, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resA.Avaliacao.DecisaoUnica != nil {
			escCod = resA.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	// "Opção 99" sem catálogo
	p99, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão "+escCod+" alfa "+prOrq, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	p99Ref, _ := refs.ParsePend(p99.Chave)
	_, _ = st.ResponderPendencia(ctx, &c1, p99Ref, Resposta{Texto: "Opção 99", Por: "chat"})
	if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "alfa", PendenciaChave: ponteiro(p99.Chave), Resolver: true,
	}); err == nil {
		t.Fatalf("O2: 'Opção 99' sem catálogo não deveria resolver E1")
	}
	// Opção neutra "Deixar em aberto"
	resNeu, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US: u145, Tipo: "decisao", Titulo: "Decisão " + escCod + " alfa " + prOrq,
		Detalhe: "Código: " + escCod,
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Deixar em aberto", Descricao: "Reservar a decisão para outra reunião"},
			{ID: 2, Titulo: "Redesenhar a invariante", Descricao: "Corrigir antes de nova rodada", Acao: "resolver_episodio"},
		},
		Slug: "o2-neutra", Arquivo: "orq/TG-145/pendencias/o2-neutra.md", Autor: "coord-145", Hash: "h1",
	})
	if err != nil {
		t.Fatal(err)
	}
	pNeu := resNeu.Pendencia
	pNeuRef, _ := refs.ParsePend(pNeu.Chave)
	op1 := 1
	_, _ = st.ResponderPendencia(ctx, &c1, pNeuRef, Resposta{Opcao: &op1, Por: "chat"})
	if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "alfa", PendenciaChave: ponteiro(pNeu.Chave), Resolver: true,
	}); err == nil {
		t.Fatalf("O2: opção neutra 'Deixar em aberto' não deveria resolver E1")
	}
	// Resolve E1 legitimamente para liberar u145 nos testes de O7
	pOkE1, _ := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Decisão "+escCod+" alfa "+prOrq, "w1:p31")
	pOkE1Ref, _ := refs.ParsePend(pOkE1.Chave)
	_, _ = st.ResponderPendencia(ctx, &c1, pOkE1Ref, Resposta{Texto: "Sim, autorizo redesenhar", Por: "chat"})
	if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "alfa", PendenciaChave: ponteiro(pOkE1.Chave), Resolver: true,
	}); err != nil {
		t.Fatalf("O2 controle positivo falhou: %v", err)
	}
	_, _ = st.ResolverPendencia(ctx, &c1, p99Ref, "")
	_, _ = st.ResolverPendencia(ctx, &c1, pNeuRef, "")
	_, _ = st.ResolverPendencia(ctx, &c1, pOkE1Ref, "")

	// 4. O7: veto P2 ("Não retomar e encerrar a rodada") impede autorização futura (mesma ou nova chave, decisão omitida)
	// mas NÃO bloqueia outro despacho independente (u146)!
	resVeto, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US: u145, Tipo: "decisao", Titulo: "Intervenção humana para retomada de orq/145 (R1, chave fixa)",
		Detalhe: "despacho_intervencao: orq/145:r1:w1:p31\n## Contexto\nRodada R1 pane w1:p31",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Confirmar sessão e retomar manualmente", Descricao: "Validar sessão e acionar manualmente"},
			{ID: 2, Titulo: "Não retomar e encerrar a rodada", Descricao: "Manter a retomada suspensa sem enviar novo prompt"},
		},
		Slug: "intervencao-orq-145-r1-w1-p31", Arquivo: "orq/TG-145/pendencias/intervencao-orq-145-r1-w1-p31.md", Autor: "coordenador", Hash: "h2",
	})
	if err != nil {
		t.Fatal(err)
	}
	pVeto := resVeto.Pendencia
	pVetoRef, _ := refs.ParsePend(pVeto.Chave)
	op2 := 2
	_, _ = st.ResponderPendencia(ctx, &c1, pVetoRef, Resposta{Opcao: &op2, Por: "chat"})
	_, _ = st.ResolverPendencia(ctx, &c1, pVetoRef, "")

	// Mesmo sem --decisao-humana e com nova chave, u145 R1 w1:p31 DEVE ser barrada por veto!
	rPosVeto, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "r10-pos-veto-nova", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv145.ID), Geracao: ponteiro(resv145.Geracao), PaneID: ponteiro("w1:p31"),
		SessaoID: ponteiro("A"), StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || rPosVeto.Autorizada || rPosVeto.Impedimento != "retomada_vetada_por_decisao_humana" {
		t.Fatalf("O7: veto P2 deveria barrar nova autorização em u145 R1, veio err=%v res=%+v", err, rPosVeto)
	}
	// Outro despacho independente (u146) continua autorizado normalmente!
	r146, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave: "r10-u146-indep", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro(sha1),
		ReservaID: ponteiro(resv146.ID), Geracao: ponteiro(resv146.Geracao), PaneID: ponteiro("w1:p32"),
		SessaoID: ponteiro("B"), StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || !r146.Autorizada {
		t.Fatalf("O7: outro despacho independente u146 deveria seguir autorizado, err=%v res=%+v", err, r146)
	}
}
