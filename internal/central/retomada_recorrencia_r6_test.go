package central

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRegressaoR6_O7TokenTitularidadeVetoOutraEConsumoUnico(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r6-o7", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r6-o7", Titulo: "Regressão R6 O7",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)
	pr := "https://github.com/BasisTI/orq/pull/76"

	// 1. O7 R6 (recusa): transição para em_envio gera token_envio exclusivo.
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-envio1", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3,
	}); err != nil {
		t.Fatal(err)
	}
	pre, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-envio1", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ConfirmarPreEnvio: true,
	})
	if err != nil || !pre.Autorizada || pre.Retomada == nil || pre.Retomada.TokenEnvio == nil || *pre.Retomada.TokenEnvio == "" {
		t.Fatalf("esperava token_envio em ConfirmarPreEnvio, err=%v res=%+v", err, pre)
	}
	tok := *pre.Retomada.TokenEnvio

	// Atualização direta sem token_envio (mesmo com prefixo recusa_pre_envio:done) DEVE falhar!
	var oe *output.Error
	_, errSemTok := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "r6-envio1", Status: StatusRetomadaImpedida, Impedimento: ponteiro("recusa_pre_envio:done"),
	})
	if !errors.As(errSemTok, &oe) || oe.Code != "token_envio_invalido" {
		t.Fatalf("O7 R6 (recusa): esperava token_envio_invalido sem token, veio %v", errSemTok)
	}
	// Mesmo com token válido, sem flag tipada RecusaPreEnvio DEVE falhar!
	_, errSemFlag := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "r6-envio1", Status: StatusRetomadaImpedida, Impedimento: ponteiro("recusa_pre_envio:done"), TokenEnvio: &tok,
	})
	if !errors.As(errSemFlag, &oe) || oe.Code != "transicao_invalida" {
		t.Fatalf("O7 R6 (recusa): esperava transicao_invalida sem RecusaPreEnvio tipado, veio %v", errSemFlag)
	}

	// Titular marca incerta usando o token_envio válido.
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "r6-envio1", Status: StatusRetomadaIncerta, Impedimento: ponteiro("envio_incerto:timeout"), TokenEnvio: &tok,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. O7 R6 (veto): "Proibido reenviar" DEVE ser recusado!
	pVeto, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Reenviar a tentativa r6-envio1?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pVetoRef, _ := refs.ParsePend(pVeto.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pVetoRef, Resposta{Texto: "Proibido reenviar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	_, errVeto := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-veto", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pVeto.Chave),
	})
	if !errors.As(errVeto, &oe) || oe.Code != "decisao_humana_negativa" {
		t.Fatalf("O7 R6 (veto): esperava decisao_humana_negativa para 'Proibido reenviar', veio %v", errVeto)
	}

	// 3. O7 R6 (outra): "Aprovar a documentação?" + "Sim" não menciona r6-envio1 -> RECUSA!
	pOutra, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Aprovar a documentação?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pOutraRef, _ := refs.ParsePend(pOutra.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pOutraRef, Resposta{Texto: "Sim", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	_, errOutra := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-outra", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pOutra.Chave),
	})
	if !errors.As(errOutra, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O7 R6 (outra): esperava pendencia_nao_correspondente, veio %v", errOutra)
	}

	// 4. O7 R6 (sim + consumo único): P3 específica para r6-envio1 libera r6-envio2, mas NÃO pode ser reusada para r6-envio3!
	pSim, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Reenviar a tentativa r6-envio1?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pSimRef, _ := refs.ParsePend(pSim.Chave)
	if err := responderOpcaoCatalogo(st, &c, pSimRef, AcaoAutorizarReenvio, "Autorizar novo envio"); err != nil {
		t.Fatal(err)
	}
	r2, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-envio2", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pSim.Chave),
	})
	if err != nil || !r2.Autorizada {
		t.Fatalf("esperava autorizar r6-envio2 com P3 específica, err=%v res=%+v", err, r2)
	}
	preR6, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-envio2", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !preR6.Autorizada {
		t.Fatalf("preR6 falhou: err=%v res=%+v", err, preR6)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: "r6-envio2", Status: StatusRetomadaIncerta, TokenEnvio: preR6.Retomada.TokenEnvio}); err != nil {
		t.Fatal(err)
	}
	_, errReuso := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "r6-envio3", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 3, ReconciliarAnterior: true, DecisaoHumana: ponteiro(pSim.Chave),
	})
	if !errors.As(errReuso, &oe) || oe.Code != "decisao_ja_consumida" {
		t.Fatalf("O7 R6 (consumo único): esperava decisao_ja_consumida ao reusar %s, veio %v", pSim.Chave, errReuso)
	}
}

func TestRegressaoR6_O1TitularEOmissaoEO10SemSHAEVersao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 1, 10, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r6-1", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r6-2", Pane: "w1:p8", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{
		Nome: "onda-r6-o1", Titulo: "Regressão R6 O1 e O10",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c1, o.ID, u, "w1:p31", 1)
	pr := "https://github.com/BasisTI/orq/pull/76"

	// Autoriza com c1, PR, SHA e versao_entrega=3.
	if _, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-orig", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"), VersaoEntrega: ponteiro(3),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	// O1 R6 (dono): c2 tentando confirmar chave de c1 -> RECUSA!
	preOutro, err := st.SolicitarRetomada(ctx, &c2, u, PedidoRetomada{
		Chave: "r6-orig", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"), ConfirmarPreEnvio: true,
	})
	if err != nil || preOutro.Autorizada || preOutro.Impedimento != "coordenador_divergente_no_envio" {
		t.Fatalf("O1 R6 (dono): esperava coordenador_divergente_no_envio, err=%v res=%+v", err, preOutro)
	}
	// O1 R6 (omite): omitir PR e SHA -> RECUSA!
	preOmite, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-orig", Rodada: 1, ConfirmarPreEnvio: true,
	})
	if err != nil || preOmite.Autorizada || preOmite.Impedimento != "pr_obrigatoria_no_envio" {
		t.Fatalf("O1 R6 (omite): esperava pr_obrigatoria_no_envio, err=%v res=%+v", err, preOmite)
	}
	// Confirmação válida pelo titular c1 com PR e SHA corretos -> em_envio; depois marca incerta.
	preOK, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-orig", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"), ConfirmarPreEnvio: true,
	})
	if err != nil || !preOK.Autorizada {
		t.Fatalf("esperava confirmação válida, err=%v res=%+v", err, preOK)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u, AtualizacaoRetomada{
		Chave: "r6-orig", Status: StatusRetomadaIncerta, TokenEnvio: preOK.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatal(err)
	}
	// O10 R6 (semsha e v1 < v3): entrega sem SHA ou com versao_entrega=1 NÃO encerra trava v3!
	if _, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-rel-semsha", Rodada: 1, PRURL: ponteiro(pr), RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-rel-v1", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"), VersaoEntrega: ponteiro(1), RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	rBloq, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-apos-v1", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || rBloq.Autorizada || rBloq.Acao != "reconciliacao_pendente" {
		t.Fatalf("O10 R6 (v1<v3): entrega v1 ou sem SHA não pode liberar tentativa v3, err=%v res=%+v", err, rBloq)
	}
	// Controle positivo (igual): entrega v3 com PR e SHA corretos encerra a trava!
	if _, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-rel-v3", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"), VersaoEntrega: ponteiro(3), RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	rLib, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "r6-apos-v3", Rodada: 1, PRURL: ponteiro(pr), SHA: ponteiro("aaaaaaa"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || !rLib.Autorizada {
		t.Fatalf("O10 R6 (igual v3): entrega v3 deveria encerrar trava e permitir nova tentativa, err=%v res=%+v", err, rLib)
	}
}

func TestRegressaoR6_O2AlfaAlfabetoEO3S7InvalidaVersaoMaiorEReplay(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 1, 20, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r6-o23", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r6-o23", Titulo: "Regressão R6 O2 O3 S7",
		US: []refs.US{{Projeto: "orq", Ref: 143}}, Ate: "mr-pronta", Ordem: "livre",
	}); err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	pr := "https://github.com/BasisTI/orq/pull/76"

	// 1. O2 R6: "Mudar alfabeto em $P" NÃO casa classe "alfa"!
	for r := 1; r <= 3; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "alfa", Severidade: "serio", Variante: "v" + string(rune('0'+r)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	pAlf, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Mudar alfabeto em "+pr, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pAlfRef, _ := refs.ParsePend(pAlf.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pAlfRef, Resposta{Texto: "Alterar alfabeto", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	var oe *output.Error
	_, errAlf := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "alfa", PendenciaChave: ponteiro(pAlf.Chave), Resolver: true,
	})
	if !errors.As(errAlf, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O2 R6: 'Mudar alfabeto' não pode resolver classe 'alfa', veio %v", errAlf)
	}

	// 2. O3 + S7 R6 (invalida + replay): R1 v1 A -> R2 B invalida -> R1 v2 A é replay ignorado (Vigente=false, ReplayIgnorado=true)!
	prI := "https://github.com/BasisTI/skills/pull/101"
	ap1, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, Versao: ponteiro(1), PRURL: prI, SHA: "aaaaaaa"})
	if err != nil || !ap1.Vigente || ap1.ReplayIgnorado {
		t.Fatalf("esperava R1 v1 vigente, err=%v ap=%+v", err, ap1)
	}
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 2, PRURL: prI, ClasseCausa: "alfa", Severidade: "serio", Variante: "invalida-r1", SHA: ponteiro("bbbbbbb"),
	}); err != nil {
		t.Fatal(err)
	}
	apAtrasada, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, Versao: ponteiro(2), PRURL: prI, SHA: "aaaaaaa"})
	if err != nil || apAtrasada.Vigente || !apAtrasada.ReplayIgnorado {
		t.Fatalf("O3/S7 R6: R1 v2 após invalidação R2 deve devolver Vigente=false, ReplayIgnorado=true, veio err=%v ap=%+v", err, apAtrasada)
	}
	// Achado R3 em A DEVE passar (aprovação R1 não foi restaurada)!
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 3, PRURL: prI, ClasseCausa: "alfa", Severidade: "serio", Variante: "r3-apos-v2", SHA: ponteiro("aaaaaaa"),
	}); err != nil {
		t.Fatalf("O3 R6: R1 v2 atrasada não pode barrar achado R3 em aaaaaaa, veio %v", err)
	}
}
