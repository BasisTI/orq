package central

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func contratoTesteR11(ondaID int64, u refs.US, rodada int, sha string) ContratoDespacho {
	return ContratoDespacho{
		VersaoContrato: VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:r11contrato0000000000000000000000000000000000000000000000000000",
		Status:         "selecionado",
		Onda:           strconv.FormatInt(ondaID, 10),
		Projeto:        u.Projeto,
		US:             u.Chave(),
		Papel:          "implementacao",
		Rodada:         rodada,
		SHA:            sha,
		EscopoAutorizacao: &EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"claude-impl"},
			ModoAutonomo:       true,
		},
		Escolhido: &ModeloContrato{
			Alias:   "claude-impl",
			Harness: "claude",
			Modelo:  "claude-sonnet-4",
			Esforco: "medium",
			Familia: "claude",
		},
	}
}

func TestR11ContratoP3O2O7O10(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)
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
	u146 := refs.US{Projeto: "orq", Ref: 146}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{
		Nome:   "r11-contrato",
		Titulo: "Contrato R11 P3 1A",
		US:     []refs.US{u145, u146},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Prepara reservas e despachos reais em despacho_controle (para não confundir reserva_id com despacho_id!)
	resv145 := prepararDespachoVivo(t, st, &c1, o.ID, u145, "w1:p31", 1)
	resv146 := prepararDespachoVivo(t, st, &c1, o.ID, u146, "w1:p32", 1)
	sha1 := "f85b180111111111111111111111111111111111"

	desp145, err := st.RegistrarDespacho(ctx, &c1, resv145.ID, contratoTesteR11(o.ID, u145, 1, sha1), AlvoDespacho{})
	if err != nil {
		t.Fatalf("RegistrarDespacho u145: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &c1, resv145.ID, contratoTesteR11(o.ID, u145, 1, sha1), IdentidadeObservada{
		PaneID: "w1:p31", Harness: "claude", Modelo: "claude-sonnet-4", Esforco: "medium",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho u145: %v", err)
	}
	desp146, err := st.RegistrarDespacho(ctx, &c1, resv146.ID, contratoTesteR11(o.ID, u146, 1, sha1), AlvoDespacho{})
	if err != nil {
		t.Fatalf("RegistrarDespacho u146: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &c1, resv146.ID, contratoTesteR11(o.ID, u146, 1, sha1), IdentidadeObservada{
		PaneID: "w1:p32", Harness: "claude", Modelo: "claude-sonnet-4", Esforco: "medium",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho u146: %v", err)
	}

	// 1. P3 Opção 1A: não confunde reserva_id inexistente com despacho_id, valida titular e divergência de US/rodada.
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: 99999}); output.AsError(err).Code != "despacho_nao_encontrado" {
		t.Fatalf("esperava despacho_nao_encontrado, veio %v", err)
	}
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c2, NovaIntervencaoDespacho{DespachoID: desp145.ID}); output.AsError(err).Code != "coordenador_divergente" {
		t.Fatalf("outro coordenador deveria falhar com coordenador_divergente, veio %v", err)
	}
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{
		DespachoID: desp145.ID, USEsperada: ponteiro("orq/146"),
	}); output.AsError(err).Code != "despacho_us_divergente" {
		t.Fatalf("US divergente deveria falhar, veio %v", err)
	}

	// 2. P3 Opção 1A concorrência + idempotência: 4 goroutines pedem intervenção no mesmo despacho -> 1 única pendência!
	const N = 4
	results := make([]ResultadoIntervencaoDespacho, N)
	errs := make([]error, N)
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{
				DespachoID:      desp145.ID,
				PaneObservado:   ponteiro("w1:p31"),
				SessaoObservada: ponteiro("sess-A"),
				Motivo:          "transporte_sem_garantia_sessao",
			})
		}(i)
	}
	wg.Wait()
	var chaveUnica string
	for i := 0; i < N; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d falhou: %v", i, errs[i])
		}
		if results[i].US != "orq/145" || results[i].Rodada != 1 || results[i].DespachoID != desp145.ID {
			t.Fatalf("destino derivado incorreto: %+v", results[i])
		}
		if chaveUnica == "" {
			chaveUnica = results[i].PendenciaChave
		} else if results[i].PendenciaChave != chaveUnica {
			t.Fatalf("concorrência gerou pendências distintas: %s vs %s", chaveUnica, results[i].PendenciaChave)
		}
	}
	// Atualiza sessão observada enquanto aberta (B no lugar de A) preservando mesma pendência
	repB, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{
		DespachoID:    desp145.ID,
		PaneObservado: ponteiro("w1:p31"), SessaoObservada: ponteiro("sess-B"),
	})
	if err != nil || !repB.JaExiste || repB.PendenciaChave != chaveUnica || repB.SessaoObservada != "sess-B" {
		t.Fatalf("esperava ja_existe=true, mesma chave e sessao=sess-B, veio %+v err=%v", repB, err)
	}

	// 3. O7 P3 Veto: responder opção 2 (encerrar_rodada) e resolver -> veta orq/145 R1 mesmo com chave contendo w1:p99,
	// SEM vetar orq/146 (outra US) nem outra rodada!
	pRef145, err := refs.ParsePend(chaveUnica)
	if err != nil {
		t.Fatal(err)
	}
	op2 := 2
	if _, err := st.ResponderPendencia(ctx, &c1, pRef145, Resposta{Opcao: &op2, Por: "humano"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pRef145, ""); err != nil {
		t.Fatal(err)
	}
	// Repetir RegistrarIntervencaoDespacho preserva resposta e reporta vetada=true!
	repVeto, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp145.ID})
	if err != nil || !repVeto.JaExiste || !repVeto.Vetada || repVeto.Estado != "resolvida" || repVeto.AcaoEscolhida != "encerrar_rodada" {
		t.Fatalf("esperava intervenção vetada preservada, veio %+v err=%v", repVeto, err)
	}
	// SolicitarRetomada em orq/145 R1 com chave contendo 'w1:p99' e transporte atômico restaurado -> BLOQUEADO!
	resVet, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "origem-w1:p99", Rodada: 1, DespachoID: ponteiro(desp145.ID),
		ReservaID: ponteiro(resv145.ID), Geracao: ponteiro(resv145.Geracao),
		PaneID: ponteiro("w1:p31"), SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || resVet.Autorizada || resVet.Impedimento != "retomada_vetada_por_decisao_humana" {
		t.Fatalf("O7 P3: esperava retomada_vetada_por_decisao_humana, veio %+v err=%v", resVet, err)
	}
	// Outra US (orq/146) NÃO herda o veto de orq/145!
	res146, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave: "u146-ok", Rodada: 1, DespachoID: ponteiro(desp146.ID),
		ReservaID: ponteiro(resv146.ID), Geracao: ponteiro(resv146.Geracao),
		PaneID: ponteiro("w1:p32"), SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || !res146.Autorizada {
		t.Fatalf("outra US não deveria herdar veto, veio %+v err=%v", res146, err)
	}

	// 4. O7 Legado R10 vs R1: veto legado na rodada R10 NÃO bloqueia R1 na mesma US!
	if _, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US: u146, Slug: "intervencao-orq-146-r10-w1-p32", Tipo: "decisao", Autor: "coordenador",
		Titulo:  "Intervenção humana para retomada de orq/146 (R10, chave k-r10)",
		Detalhe: "Despacho: orq/146:r10:w1:p32\nRodada: R10",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Confirmar sessão e retomar manualmente", Acao: "retomar_manual"},
			{ID: 2, Titulo: "Não retomar e encerrar a rodada", Acao: "encerrar_rodada"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	pLeg10 := refs.Pend{US: u146, Numero: 1}
	if _, err := st.ResponderPendencia(ctx, &c1, pLeg10, Resposta{Opcao: &op2, Por: "humano"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pLeg10, ""); err != nil {
		t.Fatal(err)
	}
	// ConfirmarPreEnvio em u146 R1 continua autorizado (veto legado de R10 não colide com R1!)
	pre146, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave: "u146-ok", Rodada: 1, ReservaID: ponteiro(resv146.ID), Geracao: ponteiro(resv146.Geracao),
		PaneID: ponteiro("w1:p32"), SessaoID: ponteiro("sess-A"), ConfirmarPreEnvio: true,
	})
	if err != nil || !pre146.Autorizada || pre146.Acao != "confirmado_pre_envio" {
		t.Fatalf("O7 legado R10 não deveria bloquear R1, veio %+v err=%v", pre146, err)
	}

	// 5. O7 #3: perguntas neutras/descarte + opção inconsistente ("Decidir na próxima semana" com acao=autorizar_reenvio) NÃO autorizam!
	if _, err := st.AtualizarRetomada(ctx, &c1, u146, AtualizacaoRetomada{
		Chave: "u146-ok", Status: StatusRetomadaIncerta, TokenEnvio: pre146.Retomada.TokenEnvio,
		Impedimento: ponteiro("envio_incerto:timeout"),
	}); err != nil {
		t.Fatal(err)
	}
	for _, perg := range []string{
		"Descartar o reenvio da tentativa u146-ok?",
		"Registrar no diário a tentativa u146-ok?",
	} {
		pN, err := st.AbrirPendencia(ctx, &c1, u146, "decisao", perg, "wA:p1")
		if err != nil {
			t.Fatal(err)
		}
		pNRef := refs.Pend{US: u146, Numero: pN.Numero}
		if _, err := st.ResponderPendencia(ctx, &c1, pNRef, Resposta{Texto: "Sim", Por: "humano"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResolverPendencia(ctx, &c1, pNRef, ""); err != nil {
			t.Fatal(err)
		}
		decKey := u146.Chave() + "#P" + strings.TrimPrefix(pN.ID, "TG-146#P")
		if resN, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
			Chave: "u146-seg", Rodada: 1, ReservaID: ponteiro(resv146.ID), Geracao: ponteiro(resv146.Geracao),
			PaneID: ponteiro("w1:p32"), SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 2,
			ReconciliarAnterior: true, DecisaoHumana: ponteiro(decKey),
		}); err == nil || resN.Autorizada {
			t.Fatalf("O7 #3: pergunta %q respondida com Sim não deveria autorizar reenvio (res=%+v err=%v)", perg, resN, err)
		}
	}
	// Opção "Decidir na próxima semana" mesmo com acao="autorizar_reenvio" -> RECUSADA!
	pIncons, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US: u146, Slug: "reconciliar-inconsistente", Tipo: "decisao", Autor: "coordenador",
		Titulo: "Reenviar a tentativa u146-ok?",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Decidir na próxima semana", Acao: "autorizar_reenvio"},
			{ID: 2, Titulo: "Cancelar", Acao: "encerrar_rodada"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	op1 := 1
	pIncRef := refs.Pend{US: u146, Numero: pIncons.Pendencia.Numero}
	if _, err := st.ResponderPendencia(ctx, &c1, pIncRef, Resposta{Opcao: &op1, Por: "humano"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pIncRef, ""); err != nil {
		t.Fatal(err)
	}
	pIncChave := u146.Chave() + "#P" + strings.TrimPrefix(pIncons.Pendencia.ID, "TG-146#P")
	if resI, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave: "u146-seg2", Rodada: 1, ReservaID: ponteiro(resv146.ID), Geracao: ponteiro(resv146.Geracao),
		PaneID: ponteiro("w1:p32"), SessaoID: ponteiro("sess-A"), StatusPane: "done", MaxTentativas: 2,
		ReconciliarAnterior: true, DecisaoHumana: ponteiro(pIncChave),
	}); err == nil || resI.Autorizada {
		t.Fatalf("O7 #3: 'Decidir na próxima semana' com acao=autorizar_reenvio deveria ser recusada (res=%+v err=%v)", resI, err)
	}

	// 6. O2 R11: opções inconclusivas com acao=resolver_episodio são RECUSADAS; "Redesenhar agora" RESOLVE!
	prUpper := "https://github.com/BasisTI/orq/pull/76"
	prLower := "https://github.com/basisti/orq/pull/76"
	var escCod string
	for rod := 1; rod <= 3; rod++ {
		resAch, err := st.RegistrarAchadoRevisao(ctx, &c1, u145, NovoAchadoRevisao{
			Rodada: rod, PRURL: prUpper, ClasseCausa: "alfa", Severidade: "bloqueante",
			Variante: "v" + string(rune('0'+rod)), SHA: ponteiro(sha1),
		})
		if err != nil {
			t.Fatal(err)
		}
		if resAch.Avaliacao.DecisaoUnica != nil {
			escCod = resAch.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	for idx, tituloRuim := range []string{
		"Analisar alternativas",
		"Decidir na próxima semana",
		"Deliberar no próximo encontro",
		"Discordo de prosseguir",
	} {
		pBad, err := st.RegistrarPendencia(ctx, NovaPendencia{
			US: u145, Slug: "o2-bad-" + string(rune('a'+idx)), Tipo: "decisao", Autor: "coordenador",
			Titulo: "Escalada " + escCod,
			Opcoes: []Opcao{
				{ID: 1, Titulo: tituloRuim, Acao: "resolver_episodio"},
				{ID: 2, Titulo: "Cancelar", Acao: "encerrar_rodada"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		pBadRef := refs.Pend{US: u145, Numero: pBad.Pendencia.Numero}
		if _, err := st.ResponderPendencia(ctx, &c1, pBadRef, Resposta{Opcao: &op1, Por: "humano"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResolverPendencia(ctx, &c1, pBadRef, ""); err != nil {
			t.Fatal(err)
		}
		pBadChave := u145.Chave() + "#P" + strings.TrimPrefix(pBad.Pendencia.ID, "TG-145#P")
		if _, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
			PRURL: prUpper, ClasseCausa: "alfa", PendenciaChave: ponteiro(pBadChave), Resolver: true,
		}); err == nil {
			t.Fatalf("O2 R11: %q com acao=resolver_episodio deveria ser recusada", tituloRuim)
		}
	}
	// Controle positivo O2: "Redesenhar agora" resolve!
	pGood, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US: u145, Slug: "o2-good", Tipo: "decisao", Autor: "coordenador",
		Titulo: "Escalada " + escCod,
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Redesenhar agora", Acao: "resolver_episodio"},
			{ID: 2, Titulo: "Aceitar limite documentado", Acao: "resolver_episodio"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pGoodRef := refs.Pend{US: u145, Numero: pGood.Pendencia.Numero}
	if _, err := st.ResponderPendencia(ctx, &c1, pGoodRef, Resposta{Opcao: &op1, Por: "humano"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pGoodRef, ""); err != nil {
		t.Fatal(err)
	}
	pGoodChave := u145.Chave() + "#P" + strings.TrimPrefix(pGood.Pendencia.ID, "TG-145#P")
	decRes, err := st.RegistrarDecisaoClasse(ctx, &c1, u145, DecisaoClasse{
		PRURL: prLower, ClasseCausa: "alfa", PendenciaChave: ponteiro(pGoodChave), Resolver: true,
	})
	if err != nil || decRes.Status != StatusDecisaoClasseResolvida {
		t.Fatalf("O2/O10 controle positivo falhou: %+v err=%v", decRes, err)
	}

	// 7. O10 R11: caixa da URL da PR (BasisTI vs basisti) compartilha mesma identidade — v1 após v3 é RECUSADA!
	if _, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "o10-v3", Rodada: 2, PRURL: ponteiro(prUpper), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(3), RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Mesma chave com caixa diferente (basisti) e v1 -> entrega_incompativel!
	resO10Mesma, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "o10-v3", Rodada: 2, PRURL: ponteiro(prLower), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true,
	})
	if err != nil || resO10Mesma.Acao != "entrega_incompativel" || resO10Mesma.Impedimento != "versao_entrega_inferior_a_vigente" {
		t.Fatalf("O10 mesma chave caixa diferente esperava entrega_incompativel, veio %+v err=%v", resO10Mesma, err)
	}
	// Nova chave com caixa diferente (basisti) e v1 -> entrega_incompativel!
	resO10Nova, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "o10-v1-nova", Rodada: 2, PRURL: ponteiro(prLower), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true,
	})
	if err != nil || resO10Nova.Acao != "entrega_incompativel" || resO10Nova.Impedimento != "versao_entrega_inferior_a_vigente" {
		t.Fatalf("O10 nova chave caixa diferente esperava entrega_incompativel, veio %+v err=%v", resO10Nova, err)
	}
	// Dry-run com caixa diferente e v1 -> entrega_incompativel!
	resO10Dry, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave: "o10-v1-dry", Rodada: 2, PRURL: ponteiro(prLower), SHA: ponteiro(sha1),
		VersaoEntrega: ponteiro(1), RelatorioValido: true, DryRun: true,
	})
	if err != nil || resO10Dry.Acao != "entrega_incompativel" {
		t.Fatalf("O10 dry-run caixa diferente esperava entrega_incompativel, veio %+v err=%v", resO10Dry, err)
	}
}
