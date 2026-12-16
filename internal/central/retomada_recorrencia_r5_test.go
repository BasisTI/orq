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

func TestRegressaoR5_O7ProvaInsuficienteCancelamentoEDecisaoNegativa(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r5-o7", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r5-o7", Titulo: "Regressão R5 O7",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)

	// 1. Autoriza e transita para em_envio.
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-envio1", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 1,
	}); err != nil {
		t.Fatal(err)
	}
	pre, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-envio1", Rodada: 1, ConfirmarPreEnvio: true,
	})
	if err != nil || !pre.Autorizada || pre.Retomada.Status != StatusRetomadaEmEnvio {
		t.Fatalf("esperava em_envio, err=%v res=%+v", err, pre)
	}

	// O7 R5 (corridaprova): texto livre --prova-nao-envio "done" NÃO libera em_envio!
	rProvaEmEnvio, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-envio2", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 1,
		ReconciliarAnterior: true, ProvaNaoEnvio: ponteiro("done"),
	})
	if err != nil || rProvaEmEnvio.Autorizada || rProvaEmEnvio.Acao != "reconciliacao_pendente" {
		t.Fatalf("O7 R5 (corridaprova): texto livre em --prova-nao-envio não pode liberar em_envio, err=%v res=%+v", err, rProvaEmEnvio)
	}

	// O7 R5 (cancela em em_envio): AtualizarRetomada(cancelada) é recusado mesmo com token do titular!
	var oe *output.Error
	_, errCancEm := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "o7-envio1", Status: StatusRetomadaCancelada, TokenEnvio: pre.Retomada.TokenEnvio,
	})
	if !errors.As(errCancEm, &oe) || oe.Code != "transicao_invalida" {
		t.Fatalf("O7 R5: em_envio -> cancelada deveria falhar com transicao_invalida, veio %v", errCancEm)
	}

	// Marca como incerta (timeout) usando token do titular.
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "o7-envio1", Status: StatusRetomadaIncerta, Impedimento: ponteiro("envio_incerto:timeout"), TokenEnvio: pre.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatal(err)
	}

	// O7 R5 (prova em incerta): --prova-nao-envio "agente done" NÃO libera incerta!
	rProvaInc, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-envio2b", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2,
		ReconciliarAnterior: true, ProvaNaoEnvio: ponteiro("agente done"),
	})
	if err != nil || rProvaInc.Autorizada || rProvaInc.Acao != "reconciliacao_pendente" {
		t.Fatalf("O7 R5 (prova): texto livre não pode liberar incerta, err=%v res=%+v", err, rProvaInc)
	}

	// O7 R5 (cancela em incerta): AtualizarRetomada(cancelada) é recusado!
	_, errCancInc := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: "o7-envio1", Status: StatusRetomadaCancelada})
	if !errors.As(errCancInc, &oe) || oe.Code != "transicao_invalida" {
		t.Fatalf("O7 R5 (cancela): incerta -> cancelada deveria falhar com transicao_invalida, veio %v", errCancInc)
	}

	// O7 R5 (negada): resposta humana "Não reenviar" NUNCA autoriza!
	pNeg, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Reenviar o7-envio1?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pNegRef, _ := refs.ParsePend(pNeg.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pNegRef, Resposta{Texto: "Não reenviar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	_, errNeg := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-negada", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2,
		ReconciliarAnterior: true, DecisaoHumana: ponteiro(pNeg.Chave),
	})
	if !errors.As(errNeg, &oe) || oe.Code != "decisao_humana_negativa" {
		t.Fatalf("O7 R5 (negada): esperava decisao_humana_negativa para 'Não reenviar', veio %v", errNeg)
	}

	// Controle positivo: resposta humana afirmativa ("Sim, autorizado reenviar") libera com limite 2.
	pSim, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Reenviar o7-envio1?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pSimRef, _ := refs.ParsePend(pSim.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pSimRef, Resposta{Texto: "Sim, autorizado reenviar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	rSim, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-sim", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2,
		ReconciliarAnterior: true, DecisaoHumana: ponteiro(pSim.Chave),
	})
	if err != nil || !rSim.Autorizada {
		t.Fatalf("O7 R5: resposta afirmativa deveria autorizar, err=%v res=%+v", err, rSim)
	}
}

func TestRegressaoR5_O1RodadaTrocadaESemSHANoPreEnvio(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 23, 10, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r5-o1", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r5-o1", Titulo: "Regressão R5 O1",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)

	// 1. Caso rodada: autorizar chave 'a' na R1 com SHA aaaaaaa; confirmar com --rodada 2 -> RECUSA!
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-rod", Rodada: 1, SHA: ponteiro("aaaaaaa"), ReservaID: ponteiro(resv.ID),
		Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	preRod, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-rod", Rodada: 2, SHA: ponteiro("aaaaaaa"), ConfirmarPreEnvio: true,
	})
	if err != nil || preRod.Autorizada || !strings.HasPrefix(preRod.Impedimento, "rodada_mudou_no_envio") {
		t.Fatalf("O1 R5 (rodada): esperava rodada_mudou_no_envio, err=%v res=%+v", err, preRod)
	}

	// 2. Caso semsha: autorizar sem SHA e confirmar com --sha bbbbbbb -> RECUSA!
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: "o1-rod", Status: StatusRetomadaCancelada}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-semsha", Rodada: 1, ReservaID: ponteiro(resv.ID),
		Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	preSHA, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-semsha", Rodada: 1, SHA: ponteiro("bbbbbbb"), ConfirmarPreEnvio: true,
	})
	if err != nil || preSHA.Autorizada || preSHA.Impedimento != "sha_mudou_no_envio" {
		t.Fatalf("O1 R5 (semsha): esperava sha_mudou_no_envio, err=%v res=%+v", err, preSHA)
	}
}

func TestRegressaoR5_O10EntregaVinculadaPorPRNaoLiberaOutraPR(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 23, 20, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r5-o10", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r5-o10", Titulo: "Regressão R5 O10",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/76"

	// 1. Timeout em orq#76 f85b180.
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o10-orq", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	preO10, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o10-orq", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !preO10.Autorizada {
		t.Fatalf("preO10 falhou: err=%v res=%+v", err, preO10)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "o10-orq", Status: StatusRetomadaIncerta, TokenEnvio: preO10.Retomada.TokenEnvio, Impedimento: ponteiro("envio_incerto:timeout"),
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Valida entrega legítima de skills#76 bbbbbbb na mesma US/R1 -> NÃO pode encerrar tentativa incerta de orq#76!
	for _, ch := range []string{"o10-sk-1", "o10-sk-2"} {
		resRel, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
			Chave: ch, Rodada: 1, PRURL: ponteiro(prSkills), SHA: ponteiro("bbbbbbb"), RelatorioValido: true,
		})
		if err != nil || resRel.Acao != "relatorio_ja_disponivel" {
			t.Fatalf("esperava relatorio_ja_disponivel para skills#76, err=%v res=%+v", err, resRel)
		}
	}

	// 3. Tentar retomar orq#76 com limite 2 sem prova ou decisão -> DEVE continuar bloqueado (trava incerta intacta)!
	resTerceiro, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o10-orq-terceiro", Rodada: 1, PRURL: ponteiro(prOrq), SHA: ponteiro("f85b180"),
		ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"),
		StatusPane: "done", MaxTentativas: 2,
	})
	if err != nil || resTerceiro.Autorizada || resTerceiro.Acao != "reconciliacao_pendente" {
		t.Fatalf("O10 R5: entrega de skills#76 não pode liberar tentativa incerta de orq#76, err=%v res=%+v", err, resTerceiro)
	}
}

func TestRegressaoR5_O2ClasseAlheiaEO3VersoesMonotonicasEPosInvalidacao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r5-o23", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r5-o23", Titulo: "Regressão R5 O2 e O3",
		US: []refs.US{{Projeto: "orq", Ref: 143}}, Ate: "mr-pronta", Ordem: "livre",
	}); err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	pr := "https://github.com/BasisTI/orq/pull/76"

	// 1. O2 R5 (classe): escalar alfa em pr; criar pendência sobre beta com mesma URL; tentar resolver alfa -> RECUSA!
	for r := 1; r <= 3; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "alfa", Severidade: "serio", Variante: "v" + string(rune('0'+r)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	pBeta, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Redesenhar beta em "+pr, "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pBetaRef, _ := refs.ParsePend(pBeta.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pBetaRef, Resposta{Texto: "Alterar beta", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	var oe *output.Error
	_, errClasse := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "alfa", PendenciaChave: ponteiro(pBeta.Chave), Resolver: true,
	})
	if !errors.As(errClasse, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O2 R5 (classe): pendência de beta não pode resolver escalada de alfa só pela URL, veio %v", errClasse)
	}

	// 2. O3 R5 (versao): R1 v1 aaaaaaa -> v3 aaaaaaa -> v2 bbbbbbb atrasada -> mantém v3 aaaaaaa!
	prV := "https://github.com/BasisTI/orq/pull/78"
	ap1, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, Versao: ponteiro(1), PRURL: prV, SHA: "aaaaaaa"})
	if err != nil || ap1.Versao != 1 {
		t.Fatalf("esperava v1, err=%v ap=%+v", err, ap1)
	}
	ap3, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, Versao: ponteiro(3), PRURL: prV, SHA: "aaaaaaa"})
	if err != nil || ap3.Versao != 3 || ap3.SHA != "aaaaaaa" {
		t.Fatalf("O3 R5 (versao): avanço v1->v3 no mesmo SHA deve atualizar para v3, err=%v ap=%+v", err, ap3)
	}
	ap2, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, Versao: ponteiro(2), PRURL: prV, SHA: "bbbbbbb"})
	if err != nil || ap2.Versao != 3 || ap2.SHA != "aaaaaaa" {
		t.Fatalf("O3 R5 (versao): v2 bbbbbbb atrasada não pode sobrescrever v3 aaaaaaa, err=%v ap=%+v", err, ap2)
	}
	_, errAchA := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 2, PRURL: prV, ClasseCausa: "alfa", Severidade: "serio", Variante: "pos-v3", SHA: ponteiro("aaaaaaa"),
	})
	if !errors.As(errAchA, &oe) || oe.Code != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("O3 R5 (versao): achado em aaaaaaa deveria ser recusado pela v3 vigente, veio %v", errAchA)
	}

	// 3. O3 R5 (replay após invalidação): R1 aprova A -> R2 achado B invalida -> replay R1 aprova A NÃO restaura trava -> R3 achado A aceito!
	prR := "https://github.com/BasisTI/skills/pull/101"
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, PRURL: prR, SHA: "aaaaaaa"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 2, PRURL: prR, ClasseCausa: "alfa", Severidade: "serio", Variante: "invalida-r1", SHA: ponteiro("bbbbbbb"),
	}); err != nil {
		t.Fatal(err)
	}
	// Replay de aprovação antiga R1 A (já invalidada por R2 B):
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 1, PRURL: prR, SHA: "aaaaaaa"}); err != nil {
		t.Fatal(err)
	}
	// Achado R3 em A DEVE ser aceito (aprovação R1 não foi restaurada)!
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 3, PRURL: prR, ClasseCausa: "alfa", Severidade: "serio", Variante: "r3-apos-invalidacao", SHA: ponteiro("aaaaaaa"),
	}); err != nil {
		t.Fatalf("O3 R5 (replay): replay de aprovação R1 já invalidada não pode barrar achado R3, veio %v", err)
	}
}
