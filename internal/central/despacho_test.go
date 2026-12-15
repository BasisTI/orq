package central_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func contratoImplementacaoValido() central.ContratoDespacho {
	return central.ContratoDespacho{
		VersaoContrato: "1.0",
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:cc9cdd4806486dbe2d47e3d77409f1f00de755d18aec3d4ca7d5c4fda622b1fb",
		Status:         "selecionado",
		Acao:           "selecionar",
		Onda:           "436",
		Projeto:        "orq",
		US:             "TG-144",
		Papel:          "implementacao",
		Rodada:         1,
		Base:           "main",
		SHA:            "afd775c7bb87f2b369dfe1b94b13a3a1a3b91b49",
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:       "mr-pronta",
			ModoAutonomo: true,
		},
		Escolhido: &central.ModeloContrato{
			Alias:   "implementacao-padrao",
			Harness: "agy",
			Modelo:  "gemini-4-neon-medium",
			Esforco: "medium",
			Familia: "gemini",
		},
	}
}

func TestValidarContratoDespacho(t *testing.T) {
	c := contratoImplementacaoValido()
	res, err := central.ValidarContratoDespacho(c, central.AlvoDespacho{
		Onda:    "436",
		Projeto: "orq",
		US:      "orq/144",
		Papel:   "implementacao",
		Rodada:  1,
		SHA:     "afd775c7bb87f2b369dfe1b94b13a3a1a3b91b49",
		AteOnda: "mr-pronta",
	})
	if err != nil {
		t.Fatalf("contrato válido falhou: %v", err)
	}
	if !res.Valido || res.Modelo != "gemini-4-neon-medium" || res.Familia != "gemini" || res.Esforco != "medium" {
		t.Fatalf("resultado inesperado: %+v", res)
	}

	// Contrato sem onda quando --onda foi solicitado -> rejeita.
	cSemOnda := contratoImplementacaoValido()
	cSemOnda.Onda = ""
	if _, err := central.ValidarContratoDespacho(cSemOnda, central.AlvoDespacho{Onda: "436"}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("esperava contrato_divergente para contrato sem onda, veio %v", err)
	}

	// Contrato sem SHA quando --sha foi solicitado -> rejeita.
	cSemSHA := contratoImplementacaoValido()
	cSemSHA.SHA = ""
	if _, err := central.ValidarContratoDespacho(cSemSHA, central.AlvoDespacho{SHA: "afd775c7bb87f2b369dfe1b94b13a3a1a3b91b49"}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("esperava contrato_divergente para contrato sem SHA, veio %v", err)
	}

	// Versão de contrato incompatível.
	cVersao := contratoImplementacaoValido()
	cVersao.VersaoContrato = "2.0"
	if _, err := central.ValidarContratoDespacho(cVersao, central.AlvoDespacho{}); output.AsError(err).Code != "contrato_incompativel" {
		t.Fatalf("esperava contrato_incompativel, veio %v", err)
	}

	// Status bloqueado.
	cBloq := contratoImplementacaoValido()
	cBloq.Status = "bloqueado"
	if _, err := central.ValidarContratoDespacho(cBloq, central.AlvoDespacho{}); output.AsError(err).Code != "contrato_nao_selecionado" {
		t.Fatalf("esperava contrato_nao_selecionado, veio %v", err)
	}

	// Escopo insuficiente para implementação.
	cPlano := contratoImplementacaoValido()
	cPlano.EscopoAutorizacao.Escopo = "plano"
	if _, err := central.ValidarContratoDespacho(cPlano, central.AlvoDespacho{}); output.AsError(err).Code != "autorizacao_insuficiente" {
		t.Fatalf("esperava autorizacao_insuficiente, veio %v", err)
	}

	// Escopo do contrato excede --ate da onda.
	cMerge := contratoImplementacaoValido()
	cMerge.EscopoAutorizacao.Escopo = "merge"
	if _, err := central.ValidarContratoDespacho(cMerge, central.AlvoDespacho{AteOnda: "mr-pronta"}); output.AsError(err).Code != "autorizacao_insuficiente" {
		t.Fatalf("esperava autorizacao_insuficiente quando contrato excede onda, veio %v", err)
	}

	// Divergência de alvo (SHA diferente).
	if _, err := central.ValidarContratoDespacho(c, central.AlvoDespacho{SHA: "0000000"}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("esperava contrato_divergente para SHA distinto, veio %v", err)
	}
}

func TestValidarContratoRevisaoIndependente(t *testing.T) {
	famExec := "gemini"
	c := contratoImplementacaoValido()
	c.Papel = "revisao"
	c.ExecutorFamilia = &famExec
	c.ExecutorFamilias = []string{"gemini"}

	// Mesma família do executor -> bloqueia.
	if _, err := central.ValidarContratoDespacho(c, central.AlvoDespacho{}); output.AsError(err).Code != "violacao_separacao_familias" {
		t.Fatalf("esperava violacao_separacao_familias, veio %v", err)
	}

	// Sem família do executor informada -> bloqueia.
	cSemExec := c
	cSemExec.ExecutorFamilia = nil
	cSemExec.ExecutorFamilias = nil
	if _, err := central.ValidarContratoDespacho(cSemExec, central.AlvoDespacho{}); output.AsError(err).Code != "violacao_separacao_familias" {
		t.Fatalf("esperava violacao_separacao_familias sem executor, veio %v", err)
	}

	// Família distinta -> aprova.
	cIndep := c
	cIndep.Escolhido = &central.ModeloContrato{
		Alias:   "revisor-padrao",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
		Familia: "gpt",
	}
	if _, err := central.ValidarContratoDespacho(cIndep, central.AlvoDespacho{Papel: "revisao", SHA: c.SHA}); err != nil {
		t.Fatalf("revisor independente deveria ser aceito: %v", err)
	}

	// Variante R3-3: contrato de revisão SEM SHA é recusado mesmo sem --sha no alvo!
	cRevSemSHA := cIndep
	cRevSemSHA.SHA = ""
	if _, err := central.ValidarContratoDespacho(cRevSemSHA, central.AlvoDespacho{}); output.AsError(err).Code != "contrato_invalido" {
		t.Fatalf("contrato de revisão sem SHA deveria falhar com contrato_invalido, veio %v", err)
	}

	// Exceção humana explícita -> permite mesma família.
	cExcecao := c
	cExcecao.EscopoAutorizacao = &central.EscopoAutorizacao{Escopo: "mr-pronta", ExcecaoFamilia: true}
	if _, err := central.ValidarContratoDespacho(cExcecao, central.AlvoDespacho{}); err != nil {
		t.Fatalf("exceção humana explícita deveria permitir revisão: %v", err)
	}
}

func TestConferirModeloObservadoEsforcoEEvidencia(t *testing.T) {
	c := contratoImplementacaoValido()

	// Sem pane nem harness -> identidade_sem_evidencia.
	resSemEv, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		Modelo:  "gemini-4-neon-medium",
		Esforco: "medium",
	})
	if output.AsError(err).Code != "identidade_sem_evidencia" || resSemEv.Conferido {
		t.Fatalf("esperava identidade_sem_evidencia, veio res=%+v err=%v", resSemEv, err)
	}

	// Esforço divergente (low vs medium) -> divergencia_modelo.
	resEsf, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "w1:p1",
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
		Esforco: "low",
	})
	if output.AsError(err).Code != "divergencia_modelo" || !resEsf.Divergencia {
		t.Fatalf("esperava divergencia_modelo para esforço divergente, veio res=%+v err=%v", resEsf, err)
	}

	// Esforço ausente quando contrato exige medium -> divergencia_modelo.
	if _, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "w1:p1",
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("esperava divergencia_modelo para esforço ausente, veio %v", err)
	}

	// Modelo, esforço e harness corretos.
	res, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "pane-1",
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
		Esforco: "medium",
	})
	if err != nil {
		t.Fatalf("conferência válida falhou: %v", err)
	}
	if !res.Conferido || res.Divergencia || res.ObservadoFamilia != "gemini" || res.ObservadoEsforco != "medium" {
		t.Fatalf("resultado inesperado: %+v", res)
	}

	// Modelo real diferente (ex.: fallback silencioso).
	resDiv, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "pane-1",
		Harness: "agy",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
	})
	if output.AsError(err).Code != "divergencia_modelo" || !resDiv.Divergencia {
		t.Fatalf("esperava divergencia_modelo, veio res=%+v err=%v", resDiv, err)
	}
}

func TestBloqueioRealAposDivergenciaNaCentral(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-b", Pane: "w1:pb", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "onda-bloq",
		Nome:   "onda-bloq",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 144}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 144}
	resv, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseExecutor,
		Papel:            "implementacao",
		ChaveIdempotente: "bloq-k1",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}

	c := contratoImplementacaoValido()
	c.Onda = "1"
	if _, err := st.RegistrarDespacho(ctx, &coord, resv.ID, c, central.AlvoDespacho{}); err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}

	// Sem conferência ainda: renovar com status exec, done e aprovação bloqueiam com conferencia_pendente.
	pane := "w1:p10"
	statusExec := "exec"
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resv.ID,
		Geracao:  resv.Geracao,
		PaneID:   &pane,
		StatusUS: &statusExec,
	}); output.AsError(err).Code != "conferencia_pendente" {
		t.Fatalf("esperava conferencia_pendente antes de conferir, veio %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "conferencia_pendente" {
		t.Fatalf("AtualizarStatus(done) sem conferência deveria falhar com conferencia_pendente, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "conferencia_pendente" {
		t.Fatalf("RegistrarRevisao(aprovada) sem conferência deveria falhar com conferencia_pendente, veio %v", err)
	}

	// Variante 1B: tentar vincular OUTRO contrato (Claude) na mesma reserva já vinculada a Gemini falha!
	cClaude := c
	cClaude.Escolhido = &central.ModeloContrato{
		Alias:   "implementacao-fallback",
		Harness: "claude",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
		Familia: "claude",
	}
	if _, err := st.RegistrarDespacho(ctx, &coord, resv.ID, cClaude, central.AlvoDespacho{}); output.AsError(err).Code != "contrato_ja_vinculado" {
		t.Fatalf("trocar contrato na mesma reserva deveria falhar com contrato_ja_vinculado, veio %v", err)
	}
	// Tentar conferir passando o contrato trocado (Claude) contra a reserva de Gemini também falha!
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, cClaude, central.IdentidadeObservada{
		PaneID:  pane,
		Harness: "claude",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
	}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("conferência com contrato trocado deveria falhar com contrato_divergente, veio %v", err)
	}

	// Registrar conferência DIVERGENTE (claude-sonnet-4 em vez de gemini-4-neon-medium).
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, c, central.IdentidadeObservada{
		PaneID:  pane,
		Harness: "agy",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("esperava divergencia_modelo, veio %v", err)
	}

	// Variante 1A (Regressão R2): repetir RegistrarDespacho (revalidar) JAMAIS limpa a divergência!
	ctrlReval, err := st.RegistrarDespacho(ctx, &coord, resv.ID, c, central.AlvoDespacho{})
	if err != nil {
		t.Fatalf("revalidar mesmo contrato deveria ser idempotente, veio %v", err)
	}
	if !ctrlReval.Divergencia || !ctrlReval.Conferido {
		t.Fatalf("revalidar apagou divergência: %+v", ctrlReval)
	}

	// Após divergência (mesmo após retry de validação): TODAS as transições de avanço continuam bloqueadas!
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resv.ID,
		Geracao:  resv.Geracao,
		PaneID:   &pane,
		StatusUS: &statusExec,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("RenovarReserva deveria bloquear após divergência, veio %v", err)
	}
	if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
		Tipo:  "despacho",
		Chave: "bloq-d1",
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("RegistrarTelemetria(despacho) deveria bloquear após divergência, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("RegistrarRevisao(aprovada) deveria bloquear após divergência, veio %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("AtualizarStatus(done) deveria bloquear após divergência, veio %v", err)
	}

	// Reconciliação: conferência positiva do contrato persistido destrava as transições!
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, c, central.IdentidadeObservada{
		PaneID:  pane,
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("conferência positiva deveria destravar: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resv.ID,
		Geracao:  resv.Geracao,
		PaneID:   &pane,
		StatusUS: &statusExec,
	}); err != nil {
		t.Fatalf("RenovarReserva após reconciliação falhou: %v", err)
	}

	// Variante 1C / R3-2: após vincular pane w1:p10 na reserva, conferir outro pane (w1:p99)
	// falha com divergencia_modelo E PERSISTE a divergência invalidando a confirmação anterior!
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, c, central.IdentidadeObservada{
		PaneID:  "w1:p99",
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
		Esforco: "medium",
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("pane diferente do vinculado na reserva deveria falhar com divergencia_modelo, veio %v", err)
	}
	// Após divergência de pane, done e aprovação DEVEM ficar bloqueados até reconferir positivamente!
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("AtualizarStatus(done) após divergência de pane deveria bloquear com divergencia_modelo, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("RegistrarRevisao(aprovada) após divergência de pane deveria bloquear com divergencia_modelo, veio %v", err)
	}
	// Reconferir positivamente no pane correto (w1:p10) destrava novamente.
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, c, central.IdentidadeObservada{
		PaneID:  pane,
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("reconferência positiva no pane correto falhou: %v", err)
	}

	// Variante 1D / R3-1 e R3-4: transição de revisor com pane diferente do conferido invalida confirmação;
	// e conferência + transição na mesma transação (RenovarReserva com Contrato+Observado) funciona atomicamente!
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resv.ID,
		Geracao: resv.Geracao,
		Motivo:  "pronta_revisao",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       pane,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resv.Geracao,
		},
	}); err != nil {
		t.Fatalf("LiberarReserva executor: %v", err)
	}
	resRev, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "bloq-rev2",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade revisor: %v", err)
	}
	famExec := "gemini"
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	cRev := c
	cRev.Papel = "revisao"
	cRev.Rodada = 2
	cRev.SHA = sha2
	cRev.ExecutorFamilia = &famExec
	cRev.Escolhido = &central.ModeloContrato{
		Alias:   "revisor-padrao",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
		Familia: "gpt",
	}
	if _, err := st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{}); err != nil {
		t.Fatalf("RegistrarDespacho rev2: %v", err)
	}
	// Variante R3-1: confere w1:p30 mas tenta renovar/transitar para w1:p31 -> bloqueia e PERSISTE divergência!
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{
		PaneID:  "w1:p30",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho p30: %v", err)
	}
	paneP31 := "w1:p31"
	statusRev := "rev"
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resRev.ID,
		Geracao:  resRev.Geracao,
		PaneID:   &paneP31,
		StatusUS: &statusRev,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("renovar para pane p31 tendo conferido p30 deveria falhar com divergencia_modelo, veio %v", err)
	}
	// A divergência de pane foi persistida -> tentar aprovar agora deve falhar com divergencia_modelo!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("aprovação após divergência de pane na renovação deveria falhar com divergencia_modelo, veio %v", err)
	}
	// Variante R3-4: libera reserva divergente e cria nova reserva de revisão, conferindo e transitando
	// NA MESMA TRANSAÇÃO via RenovarReserva(Contrato + Observado)!
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resRev.ID,
		Geracao: resRev.Geracao,
		Motivo:  "pane_divergente",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       pane,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resRev.Geracao,
		},
	}); err != nil {
		t.Fatalf("LiberarReserva rev divergente: %v", err)
	}
	resRev2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "bloq-rev2-ok",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade revisor 2: %v", err)
	}
	papelRev := "revisao"
	rodada2 := 2
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resRev2.ID,
		Geracao:  resRev2.Geracao,
		PaneID:   &paneP31,
		StatusUS: &statusRev,
		Papel:    &papelRev,
		Rodada:   &rodada2,
		Contrato: &cRev,
		Observado: &central.IdentidadeObservada{
			PaneID:  paneP31,
			Harness: "codex",
			Modelo:  "gpt-6.3-astra-medium",
			Esforco: "medium",
		},
	}); err != nil {
		t.Fatalf("RenovarReserva atômica (conferir + transitar) falhou: %v", err)
	}
	// Regressão R6-1 (negativa): --corrigir-historico NÃO pode criar aprovação em rodada ativa sem registro!
	modGemR6 := "gemini-4-neon-medium"
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:            2,
		SHA:               &sha1,
		Modelo:            &modGemR6,
		Resultado:         "aprovada",
		Achados:           &central.AchadosRevisao{},
		CorrigirHistorico: true,
	}); output.AsError(err).Code != "uso" {
		t.Fatalf("--corrigir-historico em rodada ativa sem registro deveria falhar com uso, veio %v", err)
	}
	// Regressão R6-2 (negativa): aprovação sob controle 2E sem identificar reserva/geração falha com tentativa_obrigatoria!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "tentativa_obrigatoria" {
		t.Fatalf("aprovação 2E sem reserva/geração deveria falhar com tentativa_obrigatoria, veio %v", err)
	}
	// Regressão R6-4 (negativa): esforço divergente (low) com modelo herdado (nil) na aprovação falha com divergencia_modelo!
	esfLow := "low"
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		ReservaID: &resRev2.ID,
		Geracao:   &resRev2.Geracao,
		Pane:      &paneP31,
		SHA:       &sha2,
		Esforco:   &esfLow,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("aprovação com modelo herdado e esforço low deveria falhar com divergencia_modelo, veio %v", err)
	}
	// Aprovar R2 com sha1 (SHA errado) deve falhar!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		ReservaID: &resRev2.ID,
		Geracao:   &resRev2.Geracao,
		Pane:      &paneP31,
		SHA:       &sha1,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("aprovação R2 no sha1 com contrato sha2 deveria falhar com contrato_divergente, veio %v", err)
	}
	// Aprovar R3 (rodada sem contrato conferido) deve falhar!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    3,
		ReservaID: &resRev2.ID,
		Geracao:   &resRev2.Geracao,
		Pane:      &paneP31,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("aprovação R3 divergente da rodada vigente R2 deveria falhar com tentativa_encerrada, veio %v", err)
	}
	// Aprovar R2 no sha2 com reserva, geração e pane corretos (modelo e esforço herdados) deve passar!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		ReservaID: &resRev2.ID,
		Geracao:   &resRev2.Geracao,
		Pane:      &paneP31,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); err != nil {
		t.Fatalf("aprovação R2 no sha2 deveria passar: %v", err)
	}
	// Regressão R6-1 (negativa): --corrigir-historico em rodada R2 que ainda está ativa falha com tentativa_ativa!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:            2,
		SHA:               &sha1,
		Resultado:         "devolvida",
		Achados:           &central.AchadosRevisao{Menor: 1},
		CorrigirHistorico: true,
	}); output.AsError(err).Code != "tentativa_ativa" {
		t.Fatalf("--corrigir-historico em rodada ainda ativa deveria falhar com tentativa_ativa, veio %v", err)
	}

	// Regressão R6-4 (negativa): us status rev omitindo modelo e passando esforço low bloqueia com divergencia_modelo!
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
		Status:  "rev",
		Esforco: &esfLow,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("us status rev com modelo herdado e esforço low deveria bloquear com divergencia_modelo, veio %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("done após divergência de esforço em us status deveria bloquear, veio %v", err)
	}
	// Reconferência positiva destrava novamente.
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev2.ID, cRev, central.IdentidadeObservada{
		PaneID:  paneP31,
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("reconferência positiva após esforço low falhou: %v", err)
	}

	// Regressão R6-2 (negativa): done com papel implementacao ou rodada 1 divergentes da revisão R2 conferida falha!
	papelExec := "implementacao"
	rodada1 := 1
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
		Status: "done",
		Papel:  &papelExec,
		Rodada: &rodada1,
	}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("done com papel implementacao e rodada 1 (revisão R2 conferida) deveria falhar com contrato_divergente, veio %v", err)
	}

	// Regressão R4-1: us status tentando trocar pane/modelo para família do executor durante reserva
	// conferida de revisão bloqueia com divergencia_modelo e invalida confirmação!
	paneP30 := "w1:p30"
	modGem := "gemini-4-neon-medium"
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
		Status: "rev",
		Pane:   &paneP30,
		Papel:  &papelRev,
		Modelo: &modGem,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("us status com pane/modelo divergente deveria bloquear com divergencia_modelo, veio %v", err)
	}
	// Após invalidação por us status, done bloqueia!
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("done após invalidação por us status deveria bloquear com divergencia_modelo, veio %v", err)
	}
	// Reconferência positiva destrava novamente.
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev2.ID, cRev, central.IdentidadeObservada{
		PaneID:  paneP31,
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("reconferência positiva rev2 falhou: %v", err)
	}

	// Regressão R4-2: em reserva ainda sem pane_id vinculado, conferir para w1:p31 e depois
	// chamar RenovarReserva SEM StatusUS com pane divergente (w1:p30) bloqueia e persiste divergência!
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resRev2.ID,
		Geracao: resRev2.Geracao,
		Motivo:  "troca_para_r4_2",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       paneP31,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resRev2.Geracao,
		},
	}); err != nil {
		t.Fatalf("liberar resRev2 para R4-2: %v", err)
	}
	resRev3, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "chave-bloqueio-rev-3",
	})
	if err != nil {
		t.Fatalf("criar reserva rev3: %v", err)
	}
	cRev3 := cRev
	cRev3.Rodada = 3
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev3.ID, cRev3, central.IdentidadeObservada{
		PaneID:  paneP31,
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("conferência positiva rev3 falhou: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:      resRev3.ID,
		Geracao: resRev3.Geracao,
		PaneID:  &paneP30,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("RenovarReserva sem StatusUS para pane divergente deveria bloquear com divergencia_modelo, veio %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("done após divergência em renovar sem StatusUS deveria bloquear, veio %v", err)
	}
	// Reconferir positivamente em w1:p31 e vincular w1:p31 destrava; depois tentar trocar pane já vinculado preserva reserva_fencing.
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev3.ID, cRev3, central.IdentidadeObservada{
		PaneID:  paneP31,
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
	}); err != nil {
		t.Fatalf("reconferência positiva rev3 falhou: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:      resRev3.ID,
		Geracao: resRev3.Geracao,
		PaneID:  &paneP31,
	}); err != nil {
		t.Fatalf("renovar rev3 no pane conferido w1:p31 falhou: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:      resRev3.ID,
		Geracao: resRev3.Geracao,
		PaneID:  &paneP30,
	}); output.AsError(err).Code != central.CodigoReservaFencing {
		t.Fatalf("tentar trocar pane já vinculado deveria preservar reserva_fencing, veio %v", err)
	}

	// Regressão R7: tentar registrar R1 devolvida sem identificação falha com tentativa_obrigatoria,
	// e com a reserva da R2 ativa falha com tentativa_encerrada!
	causaCI := "ci"
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:       1,
		SHA:          &sha1,
		Resultado:    "devolvida",
		CausaRetorno: &causaCI,
		Achados:      &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_obrigatoria" {
		t.Fatalf("registrar R1 devolvida sem identificação sob controle 2E deveria falhar com tentativa_obrigatoria, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:       1,
		ReservaID:    &resRev3.ID,
		Geracao:      &resRev3.Geracao,
		SHA:          &sha1,
		Resultado:    "devolvida",
		CausaRetorno: &causaCI,
		Achados:      &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("registrar R1 devolvida enquanto R2 está ativa deveria falhar com tentativa_encerrada, veio %v", err)
	}
}

func TestVinculoTentativaRevisaoGeracoesLiberacaoEConcorrencia(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r6", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 146}
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome:   "onda-r6",
		Titulo: "Vínculo de tentativa R6",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}

	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	papelRev := "revisao"
	statusRev := "rev"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"

	// 1. R1 ativa: registra devolvida com causa=ci e 1 bloqueante; repetição integral é idempotente.
	resR1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "r6-rev-1",
	})
	if err != nil {
		t.Fatalf("reservar R1: %v", err)
	}
	famExec := "gemini"
	cR1 := contratoImplementacaoValido()
	cR1.Onda = fmt.Sprint(o.ID)
	cR1.US = "orq/146"
	cR1.Papel = "revisao"
	cR1.Rodada = 1
	cR1.SHA = sha1
	cR1.ExecutorFamilia = &famExec
	cR1.Escolhido = &central.ModeloContrato{
		Alias:   "revisor-padrao",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
		Familia: "gpt",
	}
	rod1 := 1
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resR1.ID,
		Geracao:  resR1.Geracao,
		PaneID:   &paneP31,
		StatusUS: &statusRev,
		Papel:    &papelRev,
		Rodada:   &rod1,
		Contrato: &cR1,
		Observado: &central.IdentidadeObservada{
			PaneID:  paneP31,
			Harness: "codex",
			Modelo:  "gpt-6.3-astra-medium",
			Esforco: "medium",
		},
	}); err != nil {
		t.Fatalf("renovar atômica R1: %v", err)
	}
	causaCI := "ci"
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:       1,
		ReservaID:    &resR1.ID,
		Geracao:      &resR1.Geracao,
		Pane:         &paneP31,
		SHA:          &sha1,
		Resultado:    "devolvida",
		CausaRetorno: &causaCI,
		Achados:      &central.AchadosRevisao{Bloqueante: 1},
	}); err != nil {
		t.Fatalf("registrar R1 devolvida: %v", err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resR1.ID,
		Geracao: resR1.Geracao,
		Motivo:  "devolvida_r1",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       paneP31,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resR1.Geracao,
		},
	}); err != nil {
		t.Fatalf("liberar R1: %v", err)
	}

	// 2. Regressão R6-3: repetição integral de R1 encerrada é idempotente; manter "devolvida"
	// alterando achados/causa ou SHA sem --corrigir-historico falha com tentativa_encerrada!
	if rep, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:       1,
		SHA:          &sha1,
		Resultado:    "devolvida",
		CausaRetorno: &causaCI,
		Achados:      &central.AchadosRevisao{Bloqueante: 1},
	}); err != nil || rep.Criada || rep.Atualizada {
		t.Fatalf("repetição integral da R1 encerrada deveria ser idempotente, veio %+v err=%v", rep, err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    1,
		SHA:       &sha1,
		Resultado: "devolvida",
		Achados:   &central.AchadosRevisao{Menor: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("alterar achados e omitir causa mantendo devolvida na R1 encerrada deveria falhar com tentativa_encerrada, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:       1,
		SHA:          &sha2,
		Resultado:    "devolvida",
		CausaRetorno: &causaCI,
		Achados:      &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("alterar SHA mantendo devolvida na R1 encerrada deveria falhar com tentativa_encerrada, veio %v", err)
	}
	// Com --corrigir-historico explícito na R1 encerrada, a correção é permitida.
	if corr, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:            1,
		SHA:               &sha1,
		Resultado:         "devolvida",
		CausaRetorno:      &causaCI,
		Achados:           &central.AchadosRevisao{Bloqueante: 1, Menor: 1},
		CorrigirHistorico: true,
	}); err != nil || !corr.Atualizada {
		t.Fatalf("correção histórica explícita na R1 encerrada deveria ser permitida: %+v err=%v", corr, err)
	}

	// 3. Regressão R6-2 (após liberação sem resultado): cria R2 gen 2, confere e libera ANTES do primeiro resultado.
	resR2GenA, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "r6-rev-2a",
	})
	if err != nil {
		t.Fatalf("reservar R2 gen A: %v", err)
	}
	cR2 := cR1
	cR2.Rodada = 2
	cR2.SHA = sha2
	rod2 := 2
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resR2GenA.ID,
		Geracao:  resR2GenA.Geracao,
		PaneID:   &paneP31,
		StatusUS: &statusRev,
		Papel:    &papelRev,
		Rodada:   &rod2,
		Contrato: &cR2,
		Observado: &central.IdentidadeObservada{
			PaneID:  paneP31,
			Harness: "codex",
			Modelo:  "gpt-6.3-astra-medium",
			Esforco: "medium",
		},
	}); err != nil {
		t.Fatalf("renovar atômica R2 gen A: %v", err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resR2GenA.ID,
		Geracao: resR2GenA.Geracao,
		Motivo:  "liberada_sem_resultado",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       paneP31,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resR2GenA.Geracao,
		},
	}); err != nil {
		t.Fatalf("liberar R2 gen A sem resultado: %v", err)
	}
	// Primeira aprovação após liberação sem resultado DEVE ser recusada (com ou sem reserva/geração)!
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("primeira aprovação após liberação sem resultado (sem id) deveria falhar com tentativa_encerrada, veio %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
		Rodada:    2,
		ReservaID: &resR2GenA.ID,
		Geracao:   &resR2GenA.Geracao,
		Pane:      &paneP31,
		SHA:       &sha2,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("primeira aprovação após liberação sem resultado (com id antigo) deveria falhar com tentativa_encerrada, veio %v", err)
	}

	// 4. Regressão R6-2 (troca de geração na mesma rodada e SHA + concorrência):
	// Substitui gen A (p31) por gen B (p32) na mesma R2 e sha2; envia entrega da gen A e gen B em paralelo!
	resR2GenB, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		ChaveIdempotente: "r6-rev-2b",
	})
	if err != nil {
		t.Fatalf("reservar R2 gen B: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       resR2GenB.ID,
		Geracao:  resR2GenB.Geracao,
		PaneID:   &paneP32,
		StatusUS: &statusRev,
		Papel:    &papelRev,
		Rodada:   &rod2,
		Contrato: &cR2,
		Observado: &central.IdentidadeObservada{
			PaneID:  paneP32,
			Harness: "codex",
			Modelo:  "gpt-6.3-astra-medium",
			Esforco: "medium",
		},
	}); err != nil {
		t.Fatalf("renovar atômica R2 gen B: %v", err)
	}

	var errAntiga, errVigente error
	var resVigente central.ResultadoRegistroRevisao
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errAntiga = st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
			Rodada:    2,
			ReservaID: &resR2GenA.ID,
			Geracao:   &resR2GenA.Geracao,
			Pane:      &paneP31,
			SHA:       &sha2,
			Resultado: "aprovada",
			Achados:   &central.AchadosRevisao{},
		})
	}()
	go func() {
		defer wg.Done()
		resVigente, errVigente = st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
			Rodada:    2,
			ReservaID: &resR2GenB.ID,
			Geracao:   &resR2GenB.Geracao,
			Pane:      &paneP32,
			SHA:       &sha2,
			Resultado: "aprovada",
			Achados:   &central.AchadosRevisao{},
		})
	}()
	wg.Wait()
	if output.AsError(errAntiga).Code != "tentativa_encerrada" {
		t.Fatalf("entrega concorrente da geração antiga na mesma R2/sha2 deveria falhar com tentativa_encerrada, veio %v", errAntiga)
	}
	if errVigente != nil || !resVigente.Criada {
		t.Fatalf("entrega concorrente da geração vigente deveria criar R2 aprovada, veio %+v err=%v", resVigente, errVigente)
	}

	// 5. Após liberar gen B, done com papel implementacao e rodada 1 ainda falha com contrato_divergente;
	// done herdando papel revisao e rodada 2 passa!
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID:      resR2GenB.ID,
		Geracao: resR2GenB.Geracao,
		Motivo:  "aprovada_r2_gen_b",
		PaneVerificado: &central.PaneVerificado{
			PaneID:       paneP32,
			Status:       "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      resR2GenB.Geracao,
		},
	}); err != nil {
		t.Fatalf("liberar R2 gen B: %v", err)
	}
	papelExec := "implementacao"
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
		Status: "done",
		Papel:  &papelExec,
		Rodada: &rod1,
	}); output.AsError(err).Code != "contrato_divergente" {
		t.Fatalf("done após liberação com papel implementacao e rodada 1 deveria falhar com contrato_divergente, veio %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("done herdando papel revisao e rodada 2 deveria passar: %v", err)
	}
}

func TestVinculoTentativaR7DuasOrdensHistoricoEChamadaCombinada(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r7", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	uA := refs.US{Projeto: "orq", Ref: 151} // Ordem A: devolvida sem id primeiro -> aprovada gen 4 depois
	uB := refs.US{Projeto: "orq", Ref: 152} // Ordem B: aprovada gen 4 primeiro -> devolvida sem id depois + histórico identificado
	uC := refs.US{Projeto: "orq", Ref: 153} // Gen 4 atualiza própria R2 após gen 3 liberada + chamada combinada done
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome:   "onda-r7",
		Titulo: "Vínculo R7 duas ordens",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{uA, uB, uC},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}

	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"

	prepararGen3LiberadaEGen4Ativa := func(u refs.US, prefixo string) (central.Reserva, central.Reserva) {
		t.Helper()
		cR2 := contratoImplementacaoValido()
		cR2.Onda = fmt.Sprint(o.ID)
		cR2.US = u.Chave()
		cR2.Papel = "revisao"
		cR2.Rodada = 2
		cR2.SHA = sha2
		cR2.ExecutorFamilia = &famExec
		cR2.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
		}
		res3, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: prefixo + "-g3",
		})
		if err != nil {
			t.Fatalf("reservar gen3 %s: %v", prefixo, err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res3.ID, Geracao: res3.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &cR2, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar gen3 %s: %v", prefixo, err)
		}
		agora = agora.Add(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res3.ID, Geracao: res3.Geracao, Motivo: "liberada_sem_resultado",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: res3.Geracao},
		}); err != nil {
			t.Fatalf("liberar gen3 %s: %v", prefixo, err)
		}
		res4, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: prefixo + "-g4",
		})
		if err != nil {
			t.Fatalf("reservar gen4 %s: %v", prefixo, err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res4.ID, Geracao: res4.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &cR2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar gen4 %s: %v", prefixo, err)
		}
		return res3, res4
	}

	// Ordem A: devolvida/bloqueada/falhou SEM identificação chegam ANTES da aprovação vigente gen 4.
	// Todas devem falhar com tentativa_obrigatoria, e a aprovação gen 4 em seguida DEVE passar!
	resA3, resA4 := prepararGen3LiberadaEGen4Ativa(uA, "ua")
	for _, r := range []string{"devolvida", "bloqueada", "falhou"} {
		if _, err := st.RegistrarRevisao(ctx, &coord, uA, central.NovaRevisao{
			Rodada: 2, SHA: &sha2, Resultado: r, CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
		}); output.AsError(err).Code != "tentativa_obrigatoria" {
			t.Fatalf("Ordem A: %s sem identificação deveria falhar com tentativa_obrigatoria, veio %v", r, err)
		}
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, uA, central.NovaRevisao{
		Rodada: 2, ReservaID: &resA3.ID, Geracao: &resA3.Geracao, Pane: &paneP31,
		SHA: &sha2, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("Ordem A: devolvida identificada da gen3 deveria falhar com tentativa_encerrada, veio %v", err)
	}
	apA, err := st.RegistrarRevisao(ctx, &coord, uA, central.NovaRevisao{
		Rodada: 2, ReservaID: &resA4.ID, Geracao: &resA4.Geracao, Pane: &paneP32,
		SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
	})
	if err != nil || !apA.Criada {
		t.Fatalf("Ordem A: aprovação vigente gen4 deveria passar com criada=true, veio %+v err=%v", apA, err)
	}
	repA, err := st.RegistrarRevisao(ctx, &coord, uA, central.NovaRevisao{
		Rodada: 2, ReservaID: &resA4.ID, Geracao: &resA4.Geracao, Pane: &paneP32,
		SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
	})
	if err != nil || repA.Criada || repA.Atualizada {
		t.Fatalf("Ordem A: repetição da aprovação gen4 deveria ser idempotente, veio %+v err=%v", repA, err)
	}

	// Ordem B: R1 gravada e encerrada -> gen4 aprova R2 primeiro -> devolvida sem identificação falha;
	// repetição histórica identificada da R1 (com resB1) é idempotente; alteração tardia da R1 falha!
	cB1 := contratoImplementacaoValido()
	cB1.Onda = fmt.Sprint(o.ID)
	cB1.US = uB.Chave()
	cB1.Papel = "revisao"
	cB1.Rodada = 1
	cB1.SHA = sha1
	cB1.ExecutorFamilia = &famExec
	cB1.Escolhido = &central.ModeloContrato{
		Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
	}
	resB1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: o.ID, US: &uB, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "ub-r1",
	})
	if err != nil {
		t.Fatalf("reservar uB R1: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: resB1.ID, Geracao: resB1.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
		Contrato: &cB1, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
	}); err != nil {
		t.Fatalf("renovar uB R1: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, uB, central.NovaRevisao{
		Rodada: 1, ReservaID: &resB1.ID, Geracao: &resB1.Geracao, Pane: &paneP31,
		SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); err != nil {
		t.Fatalf("registrar uB R1: %v", err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: resB1.ID, Geracao: resB1.Geracao, Motivo: "devolvida_r1",
		PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: resB1.Geracao},
	}); err != nil {
		t.Fatalf("liberar uB R1: %v", err)
	}
	_, resB4 := prepararGen3LiberadaEGen4Ativa(uB, "ub")
	if apB, err := st.RegistrarRevisao(ctx, &coord, uB, central.NovaRevisao{
		Rodada: 2, ReservaID: &resB4.ID, Geracao: &resB4.Geracao, Pane: &paneP32,
		SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
	}); err != nil || !apB.Criada {
		t.Fatalf("Ordem B: aprovação gen4 deveria passar, veio %+v err=%v", apB, err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, uB, central.NovaRevisao{
		Rodada: 2, SHA: &sha2, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_obrigatoria" {
		t.Fatalf("Ordem B: devolvida sem identificação após aprovação gen4 deveria falhar com tentativa_obrigatoria, veio %v", err)
	}
	// Menor 1: repetição histórica integral identificada de R1 após R2 ativa é idempotente; alteração falha!
	if repB1, err := st.RegistrarRevisao(ctx, &coord, uB, central.NovaRevisao{
		Rodada: 1, ReservaID: &resB1.ID, Geracao: &resB1.Geracao, Pane: &paneP31,
		SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); err != nil || repB1.Criada || repB1.Atualizada {
		t.Fatalf("repetição histórica integral identificada da R1 deveria ser idempotente, veio %+v err=%v", repB1, err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, uB, central.NovaRevisao{
		Rodada: 1, ReservaID: &resB1.ID, Geracao: &resB1.Geracao, Pane: &paneP31,
		SHA: &sha1, Resultado: "devolvida", Achados: &central.AchadosRevisao{Menor: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("alteração tardia da R1 identificada deveria falhar com tentativa_encerrada, veio %v", err)
	}

	// Cenário C: gen4 atualiza sua PRÓPRIA R2 ativa após gen3 ter sido liberada (encerramento pelo
	// vínculo do registro!), e chamada combinada `AtualizarStatus(done)` funciona com ReservaID/Geracao!
	_, resC4 := prepararGen3LiberadaEGen4Ativa(uC, "uc")
	if _, err := st.RegistrarRevisao(ctx, &coord, uC, central.NovaRevisao{
		Rodada: 2, ReservaID: &resC4.ID, Geracao: &resC4.Geracao, Pane: &paneP32,
		SHA: &sha2, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Menor: 1},
	}); err != nil {
		t.Fatalf("gen4 registrar devolvida inicial na R2: %v", err)
	}
	// Chamada combinada sem ReservaID/Geracao -> tentativa_obrigatoria; com ReservaID/Geracao -> sucesso!
	if _, _, err := st.AtualizarStatus(ctx, &coord, uC, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
	}); output.AsError(err).Code != "tentativa_obrigatoria" {
		t.Fatalf("chamada combinada done sem reserva/geração deveria falhar com tentativa_obrigatoria, veio %v", err)
	}
	usDone, alt, err := st.AtualizarStatus(ctx, &coord, uC, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &resC4.ID, Geracao: &resC4.Geracao,
	})
	if err != nil || !alt || usDone.Status != "done" {
		t.Fatalf("chamada combinada done com reserva/geração vigentes (atualizando própria R2 após gen3 liberada) deveria passar: us=%+v alt=%v err=%v", usDone, alt, err)
	}
}

func TestIsolamentoTentativaR8CombinadoHistoricoLegadoELeitura(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r8", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 161} // Ordem 1: antiga 5/3 p31 -> vigente 6/4 p32
	u2 := refs.US{Projeto: "orq", Ref: 162} // Ordem 2: vigente 6/4 p32 -> antiga 5/3 p31 -> repetição 6/4 p32
	u3 := refs.US{Projeto: "orq", Ref: 163} // Concorrência 5/3 + 6/4 + histórico R1 + pane diferente + correção histórica
	u4 := refs.US{Projeto: "orq", Ref: 164} // Divergência real da própria tentativa vigente + falhou exige nova rodada
	u5 := refs.US{Projeto: "orq", Ref: 165} // Legado sem controle 2E: done com --pane funciona
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "onda-r8", Titulo: "Isolamento R8", Ate: "mr-pronta", Ordem: "livre",
		US: []refs.US{u1, u2, u3, u4, u5},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}

	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP30 := "w1:p30"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	paneP99 := "w1:p99"
	rod1 := 1
	rod2 := 2
	rod3 := 3
	causaCI := "ci"

	novoContratoRev := func(u refs.US, rod int, sha string) central.ContratoDespacho {
		c := contratoImplementacaoValido()
		c.Onda = fmt.Sprint(o.ID)
		c.US = u.Chave()
		c.Papel = "revisao"
		c.Rodada = rod
		c.SHA = sha
		c.ExecutorFamilia = &famExec
		c.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
		}
		return c
	}
	prepararAntigaEVigente := func(u refs.US, pref string) (central.Reserva, central.Reserva) {
		t.Helper()
		c2 := novoContratoRev(u, 2, sha2)
		ant, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: pref + "-ant",
		})
		if err != nil {
			t.Fatalf("reservar ant %s: %v", pref, err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: ant.ID, Geracao: ant.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar ant %s: %v", pref, err)
		}
		agora = agora.Add(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: ant.ID, Geracao: ant.Geracao, Motivo: "sem_resultado",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: ant.Geracao},
		}); err != nil {
			t.Fatalf("liberar ant %s: %v", pref, err)
		}
		vig, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: pref + "-vig",
		})
		if err != nil {
			t.Fatalf("reservar vig %s: %v", pref, err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: vig.ID, Geracao: vig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar vig %s: %v", pref, err)
		}
		return ant, vig
	}

	// 1. Ordem 1: entrega combinada obsoleta (antiga com paneP31) ANTES da vigente (paneP32)
	// retorna tentativa_encerrada SEM invalidar a vigente; vigente conclui e leituras US vs Métricas batem!
	ant1, vig1 := prepararAntigaEVigente(u1, "u1")
	if _, _, err := st.AtualizarStatus(ctx, &coord, u1, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &ant1.ID, Geracao: &ant1.Geracao, Pane: &paneP31,
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("Ordem 1: done obsoleto com pane antigo deveria falhar com tentativa_encerrada, veio %v", err)
	}
	us1Done, alt1, err := st.AtualizarStatus(ctx, &coord, u1, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &vig1.ID, Geracao: &vig1.Geracao, Pane: &paneP32,
	})
	if err != nil || !alt1 || us1Done.Status != "done" {
		t.Fatalf("Ordem 1: done vigente após rejeição da antiga deveria passar: us=%+v alt=%v err=%v", us1Done, alt1, err)
	}
	// Menor 3: leitura coerente de reserva_id/geracao entre US.Revisoes e ConsultarMetricas!
	if len(us1Done.Revisoes) != 1 || us1Done.Revisoes[0].ReservaID == nil || *us1Done.Revisoes[0].ReservaID != vig1.ID ||
		us1Done.Revisoes[0].Geracao == nil || *us1Done.Revisoes[0].Geracao != vig1.Geracao {
		t.Fatalf("Menor 3: US.Revisoes deveria trazer reserva=%d geracao=%d, veio %+v", vig1.ID, vig1.Geracao, us1Done.Revisoes)
	}
	met1, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u1})
	if err != nil || len(met1.Revisoes) != 1 || met1.Revisoes[0].ReservaID == nil || *met1.Revisoes[0].ReservaID != vig1.ID ||
		met1.Revisoes[0].Geracao == nil || *met1.Revisoes[0].Geracao != vig1.Geracao {
		t.Fatalf("Menor 3: ConsultarMetricas deveria coincidir com US.Revisoes (%d/%d), veio %+v err=%v", vig1.ID, vig1.Geracao, met1.Revisoes, err)
	}

	// 2. Ordem 2: vigente conclui primeiro -> obsoleta com paneP31 falha com tentativa_encerrada ->
	// repetição vigente retorna alterada=false sem divergência!
	ant2, vig2 := prepararAntigaEVigente(u2, "u2")
	if _, alt, err := st.AtualizarStatus(ctx, &coord, u2, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &vig2.ID, Geracao: &vig2.Geracao, Pane: &paneP32,
	}); err != nil || !alt {
		t.Fatalf("Ordem 2: done vigente falhou: alt=%v err=%v", alt, err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, u2, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &ant2.ID, Geracao: &ant2.Geracao, Pane: &paneP31,
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("Ordem 2: done obsoleto após done vigente deveria falhar com tentativa_encerrada, veio %v", err)
	}
	if _, alt, err := st.AtualizarStatus(ctx, &coord, u2, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &vig2.ID, Geracao: &vig2.Geracao, Pane: &paneP32,
	}); err != nil || alt {
		t.Fatalf("Ordem 2: repetição vigente deveria retornar alterada=false sem erro, veio alt=%v err=%v", alt, err)
	}

	// 3. Concorrência 5/3 + 6/4 + repetição histórica R1 + limite pane diferente + Menor 1 (correção histórica preserva produtor)!
	c3R1 := novoContratoRev(u3, 1, sha1)
	res3R1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: o.ID, US: &u3, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "u3-r1",
	})
	if err != nil {
		t.Fatalf("reservar u3 R1: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: res3R1.ID, Geracao: res3R1.Geracao, PaneID: &paneP30, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
		Contrato: &c3R1, Observado: &central.IdentidadeObservada{PaneID: paneP30, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
	}); err != nil {
		t.Fatalf("renovar u3 R1: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u3, central.NovaRevisao{
		Rodada: 1, ReservaID: &res3R1.ID, Geracao: &res3R1.Geracao, Pane: &paneP30,
		SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); err != nil {
		t.Fatalf("registrar u3 R1: %v", err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: res3R1.ID, Geracao: res3R1.Geracao, Motivo: "devolvida_r1",
		PaneVerificado: &central.PaneVerificado{PaneID: paneP30, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: res3R1.Geracao},
	}); err != nil {
		t.Fatalf("liberar u3 R1: %v", err)
	}
	ant3, vig3 := prepararAntigaEVigente(u3, "u3")

	var errAnt3, errVig3, errHist3 error
	var altVig3 bool
	var repHist3 central.ResultadoRegistroRevisao
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		_, _, errAnt3 = st.AtualizarStatus(ctx, &coord, u3, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &ant3.ID, Geracao: &ant3.Geracao, Pane: &paneP31,
		})
	}()
	go func() {
		defer wg.Done()
		_, altVig3, errVig3 = st.AtualizarStatus(ctx, &coord, u3, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &vig3.ID, Geracao: &vig3.Geracao, Pane: &paneP32,
		})
	}()
	go func() {
		defer wg.Done()
		repHist3, errHist3 = st.RegistrarRevisao(ctx, &coord, u3, central.NovaRevisao{
			Rodada: 1, ReservaID: &res3R1.ID, Geracao: &res3R1.Geracao, Pane: &paneP30,
			SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
		})
	}()
	wg.Wait()
	if output.AsError(errAnt3).Code != "tentativa_encerrada" {
		t.Fatalf("Concorrência: antiga deveria falhar com tentativa_encerrada, veio %v", errAnt3)
	}
	if errVig3 != nil || !altVig3 {
		t.Fatalf("Concorrência: vigente deveria concluir com alterada=true, veio alt=%v err=%v", altVig3, errVig3)
	}
	if errHist3 != nil || repHist3.Criada || repHist3.Atualizada {
		t.Fatalf("Concorrência: repetição histórica R1 deveria ser idempotente, veio %+v err=%v", repHist3, errHist3)
	}
	// Repetição histórica R1 com pane DIFERENTE (w1:p99) NÃO é aceita como idempotente!
	if _, err := st.RegistrarRevisao(ctx, &coord, u3, central.NovaRevisao{
		Rodada: 1, ReservaID: &res3R1.ID, Geracao: &res3R1.Geracao, Pane: &paneP99,
		SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
	}); output.AsError(err).Code != "tentativa_encerrada" {
		t.Fatalf("repetição histórica R1 com pane diferente deveria falhar com tentativa_encerrada, veio %v", err)
	}
	// Menor 1: correção histórica de R1 tentando trocar produtor para vig3 é RECUSADA; sem trocar produtor preserva res3R1!
	if _, err := st.RegistrarRevisao(ctx, &coord, u3, central.NovaRevisao{
		Rodada: 1, ReservaID: &vig3.ID, Geracao: &vig3.Geracao,
		SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Menor: 1},
		CorrigirHistorico: true,
	}); output.AsError(err).Code != "uso" {
		t.Fatalf("Menor 1: --corrigir-historico trocando produtor de R1 por R2 deveria falhar com uso, veio %v", err)
	}
	corr3, err := st.RegistrarRevisao(ctx, &coord, u3, central.NovaRevisao{
		Rodada: 1, SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Menor: 1},
		CorrigirHistorico: true,
	})
	if err != nil || !corr3.Atualizada || corr3.Revisao.ReservaID == nil || *corr3.Revisao.ReservaID != res3R1.ID ||
		corr3.Revisao.Geracao == nil || *corr3.Revisao.Geracao != res3R1.Geracao {
		t.Fatalf("Menor 1: correção histórica deveria preservar produtor original (%d/%d), veio %+v err=%v", res3R1.ID, res3R1.Geracao, corr3, err)
	}

	// 4. Divergência real da PRÓPRIA tentativa vigente continua sendo persistida; e após `falhou`
	// em R2, abrir nova tentativa na mesma R2 é antecipadamente bloqueado com rodada_ja_decidida!
	_, vig4 := prepararAntigaEVigente(u4, "u4")
	if _, _, err := st.AtualizarStatus(ctx, &coord, u4, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &vig4.ID, Geracao: &vig4.Geracao, Pane: &paneP99,
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("divergência real da própria tentativa vigente deveria falhar com divergencia_modelo, veio %v", err)
	}
	// Reconferir positivamente, registrar falhou e liberar -> nova reserva na mesma R2 falha no despacho com rodada_ja_decidida!
	c4R2 := novoContratoRev(u4, 2, sha2)
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, vig4.ID, c4R2, central.IdentidadeObservada{
		PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium",
	}); err != nil {
		t.Fatalf("reconferir vig4: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &coord, u4, central.NovaRevisao{
		Rodada: 2, ReservaID: &vig4.ID, Geracao: &vig4.Geracao, Pane: &paneP32,
		SHA: &sha2, Resultado: "falhou",
	}); err != nil {
		t.Fatalf("registrar falhou na R2: %v", err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: vig4.ID, Geracao: vig4.Geracao, Motivo: "falhou_r2",
		PaneVerificado: &central.PaneVerificado{PaneID: paneP32, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: vig4.Geracao},
	}); err != nil {
		t.Fatalf("liberar vig4 após falhou: %v", err)
	}
	res4Sub, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: o.ID, US: &u4, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "u4-sub",
	})
	if err != nil {
		t.Fatalf("reservar substituta u4: %v", err)
	}
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: res4Sub.ID, Geracao: res4Sub.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
		Contrato: &c4R2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
	}); output.AsError(err).Code != "rodada_ja_decidida" {
		t.Fatalf("despachar substituta na mesma R2 após falhou deveria falhar com rodada_ja_decidida, veio %v", err)
	}
	// Abrir R3 passa!
	c4R3 := novoContratoRev(u4, 3, sha2)
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: res4Sub.ID, Geracao: res4Sub.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod3,
		Contrato: &c4R3, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
	}); err != nil {
		t.Fatalf("despachar substituta na nova rodada R3 após falhou deveria passar: %v", err)
	}

	// 5. Menor 2: compatibilidade de `done` legado com `--pane` sem controle 2E nem reserva!
	if _, _, err := st.AtualizarStatus(ctx, &coord, u5, central.MudancaStatus{
		Status: "rev", Pane: &paneP31, Papel: &papelRev, Rodada: &rod1,
	}); err != nil {
		t.Fatalf("legado rev com pane: %v", err)
	}
	if u5Done, alt, err := st.AtualizarStatus(ctx, &coord, u5, central.MudancaStatus{
		Status: "done", Pane: &paneP31, Rodada: &rod1, SHA: &sha1, Achados: &central.AchadosRevisao{},
	}); err != nil || !alt || u5Done.Status != "done" {
		t.Fatalf("Menor 2: done legado com --pane sem controle 2E deveria passar, veio us=%+v alt=%v err=%v", u5Done, alt, err)
	}
}

// TestMatrizIsolamentoR9Alternativa1 transforma a matriz completa do parecer R8 em asserções
// transacionais da Store, comparando estado integral (US, reserva, controle, revisão e diário)
// antes e depois de cada recusa, em três ordens (A: antes, B: depois, C: corrida concorrente com
// repetição histórica R1) e preservando o controle positivo da própria tentativa vigente.
func TestMatrizIsolamentoR9Alternativa1(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP30 := "w1:p30"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	esfLow := "low"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"

	type estadoIntegral struct {
		US       string
		Reserva  string
		Controle string
		Revisoes string
		Diario   string
	}

	capturarEstado := func(t *testing.T, st *central.Store, db *sql.DB, coord central.Coordenador, oID int64, u refs.US) estadoIntegral {
		t.Helper()
		o, err := st.VerOnda(ctx, oID)
		if err != nil {
			t.Fatalf("VerOnda: %v", err)
		}
		var usJSON string
		for _, x := range o.US {
			if x.Projeto == u.Projeto && x.Ref == u.Ref {
				b, _ := json.Marshal(x)
				usJSON = string(b)
			}
		}
		resList, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: oID})
		if err != nil {
			t.Fatalf("ListarReservas: %v", err)
		}
		bRes, _ := json.Marshal(resList)
		rows, err := db.QueryContext(ctx, `SELECT reserva_id, geracao, conferido, divergencia, COALESCE(motivo,''), COALESCE(resolvido_em,''), COALESCE(pane_observado,''), atualizado_em FROM despacho_controle ORDER BY id`)
		if err != nil {
			t.Fatalf("query despacho_controle: %v", err)
		}
		var controles []string
		for rows.Next() {
			var rid, gen int64
			var conf, div bool
			var mot, resv, pn, atu string
			if err := rows.Scan(&rid, &gen, &conf, &div, &mot, &resv, &pn, &atu); err != nil {
				rows.Close()
				t.Fatalf("scan despacho_controle: %v", err)
			}
			controles = append(controles, fmt.Sprintf("%d/%d:conf=%v:div=%v:mot=%s:res=%s:pn=%s:atu=%s", rid, gen, conf, div, mot, resv, pn, atu))
		}
		rows.Close()
		bDC, _ := json.Marshal(controles)
		met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u})
		if err != nil {
			t.Fatalf("ConsultarMetricas: %v", err)
		}
		bRev, _ := json.Marshal(met.Revisoes)
		evs, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: oID})
		if err != nil {
			t.Fatalf("Diario: %v", err)
		}
		bEv, _ := json.Marshal(evs)
		return estadoIntegral{
			US:       usJSON,
			Reserva:  string(bRes),
			Controle: string(bDC),
			Revisoes: string(bRev),
			Diario:   string(bEv),
		}
	}

	type cenarioR9 struct {
		st      *central.Store
		db      *sql.DB
		coord   central.Coordenador
		ondaID  int64
		u       refs.US
		resR1   central.Reserva
		resAnt  central.Reserva
		resVig  central.Reserva
		cR2     central.ContratoDespacho
		avancar func(time.Duration)
	}

	novoCenario := func(t *testing.T) cenarioR9 {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r9", Pane: "w1:p1", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r9", Titulo: "Matriz R9", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		novoC := func(rod int, sha string) central.ContratoDespacho {
			c := contratoImplementacaoValido()
			c.Onda = fmt.Sprint(o.ID)
			c.US = u.Chave()
			c.Papel = "revisao"
			c.Rodada = rod
			c.SHA = sha
			c.ExecutorFamilia = &famExec
			c.Escolhido = &central.ModeloContrato{
				Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
			}
			return c
		}
		// R1 gravada e liberada.
		c1 := novoC(1, sha1)
		resR1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r9-r1",
		})
		if err != nil {
			t.Fatalf("reservar R1: %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: resR1.ID, Geracao: resR1.Geracao, PaneID: &paneP30, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: paneP30, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar R1: %v", err)
		}
		if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
			Rodada: 1, ReservaID: &resR1.ID, Geracao: &resR1.Geracao, Pane: &paneP30,
			SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
		}); err != nil {
			t.Fatalf("registrar R1: %v", err)
		}
		agora = agora.Add(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: resR1.ID, Geracao: resR1.Geracao, Motivo: "devolvida_r1",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP30, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: resR1.Geracao},
		}); err != nil {
			t.Fatalf("liberar R1: %v", err)
		}
		// R2 antiga (equivalente a 5/3 p31) liberada sem resultado.
		c2 := novoC(2, sha2)
		resAnt, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r9-ant",
		})
		if err != nil {
			t.Fatalf("reservar ant: %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: resAnt.ID, Geracao: resAnt.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar ant: %v", err)
		}
		agora = agora.Add(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: resAnt.ID, Geracao: resAnt.Geracao, Motivo: "sem_resultado",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: agora.Format(time.RFC3339Nano), Geracao: resAnt.Geracao},
		}); err != nil {
			t.Fatalf("liberar ant: %v", err)
		}
		// R2 vigente (equivalente a 6/4 p32) ativa e conferida.
		resVig, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r9-vig",
		})
		if err != nil {
			t.Fatalf("reservar vig: %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: resVig.ID, Geracao: resVig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar vig: %v", err)
		}
		return cenarioR9{
			st: st, db: db, coord: coord, ondaID: o.ID, u: u,
			resR1: resR1, resAnt: resAnt, resVig: resVig, cR2: c2,
			avancar: func(d time.Duration) { agora = agora.Add(d) },
		}
	}

	// Referência: execução isolada da vigente (done 6/4 p32) para comparar com a corrida C.
	refCen := novoCenario(t)
	if _, alt, err := refCen.st.AtualizarStatus(ctx, &refCen.coord, refCen.u, central.MudancaStatus{
		Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
		ReservaID: &refCen.resVig.ID, Geracao: &refCen.resVig.Geracao, Pane: &paneP32,
	}); err != nil || !alt {
		t.Fatalf("referência vigente isolada falhou: alt=%v err=%v", alt, err)
	}
	estadoRefIsolado := capturarEstado(t, refCen.st, refCen.db, refCen.coord, refCen.ondaID, refCen.u)

	type casoRejeicao struct {
		nome    string
		montar  func(c cenarioR9) central.MudancaStatus
		codigoA string
		codigoB string
	}
	casos := []casoRejeicao{
		{
			nome: "full_antiga_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &c.resAnt.ID, Geracao: &c.resAnt.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
		{
			nome: "r5_so_reserva_antiga_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &c.resAnt.ID, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
		{
			nome: "g3_so_geracao_antiga_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					Geracao: &c.resAnt.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
		{
			nome: "mix_6_3_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &c.resVig.ID, Geracao: &c.resAnt.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
		{
			nome: "mix2_5_4_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &c.resAnt.ID, Geracao: &c.resVig.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
		{
			nome: "p_apenas_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					Pane: &paneP31,
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "r6_so_reserva_vigente_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &c.resVig.ID, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "g4_so_geracao_vigente_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					Geracao: &c.resVig.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "low_sem_ids_esforco_low",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					Esforco: &esfLow,
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "sin_sem_ids_nem_pane",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "exec_combinado_so_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "exec", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{Bloqueante: 1},
					CausaRetorno: &causaCI, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_obrigatoria", codigoB: "tentativa_obrigatoria",
		},
		{
			nome: "wait_antiga_5_3_p31",
			montar: func(c cenarioR9) central.MudancaStatus {
				return central.MudancaStatus{
					Status: "wait", ReservaID: &c.resAnt.ID, Geracao: &c.resAnt.Geracao, Pane: &paneP31,
				}
			},
			codigoA: "tentativa_encerrada", codigoB: "tentativa_encerrada",
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			// Ordem A: entrada em teste ANTES da vigente (com comparação integral antes/depois + pane herdado na vigente!).
			cA := novoCenario(t)
			antesA := capturarEstado(t, cA.st, cA.db, cA.coord, cA.ondaID, cA.u)
			if _, _, err := cA.st.AtualizarStatus(ctx, &cA.coord, cA.u, tc.montar(cA)); output.AsError(err).Code != tc.codigoA {
				t.Fatalf("Ordem A (%s): esperava %q, veio %v", tc.nome, tc.codigoA, err)
			}
			depoisA := capturarEstado(t, cA.st, cA.db, cA.coord, cA.ondaID, cA.u)
			if antesA != depoisA {
				t.Fatalf("Ordem A (%s): recusa alterou estado persistido!\nantes=%+v\ndepois=%+v", tc.nome, antesA, depoisA)
			}
			// Vigente (omitindo --pane para testar herança limpa!) deve concluir com sucesso!
			if _, alt, err := cA.st.AtualizarStatus(ctx, &cA.coord, cA.u, central.MudancaStatus{
				Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
				ReservaID: &cA.resVig.ID, Geracao: &cA.resVig.Geracao,
			}); err != nil || !alt {
				t.Fatalf("Ordem A (%s): vigente após recusa (com pane herdado) falhou: alt=%v err=%v", tc.nome, alt, err)
			}
			// Repetição da vigente sem alteração.
			if _, alt, err := cA.st.AtualizarStatus(ctx, &cA.coord, cA.u, central.MudancaStatus{
				Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
				ReservaID: &cA.resVig.ID, Geracao: &cA.resVig.Geracao, Pane: &paneP32,
			}); err != nil || alt {
				t.Fatalf("Ordem A (%s): repetição vigente deveria ser alterada=false, veio alt=%v err=%v", tc.nome, alt, err)
			}

			// Ordem B: vigente primeiro -> entrada em teste depois -> comparação integral -> repetição vigente!
			cB := novoCenario(t)
			if _, alt, err := cB.st.AtualizarStatus(ctx, &cB.coord, cB.u, central.MudancaStatus{
				Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
				ReservaID: &cB.resVig.ID, Geracao: &cB.resVig.Geracao, Pane: &paneP32,
			}); err != nil || !alt {
				t.Fatalf("Ordem B (%s): vigente falhou: alt=%v err=%v", tc.nome, alt, err)
			}
			antesB := capturarEstado(t, cB.st, cB.db, cB.coord, cB.ondaID, cB.u)
			if _, _, err := cB.st.AtualizarStatus(ctx, &cB.coord, cB.u, tc.montar(cB)); output.AsError(err).Code != tc.codigoB {
				t.Fatalf("Ordem B (%s): esperava %q, veio %v", tc.nome, tc.codigoB, err)
			}
			depoisB := capturarEstado(t, cB.st, cB.db, cB.coord, cB.ondaID, cB.u)
			if antesB != depoisB {
				t.Fatalf("Ordem B (%s): recusa alterou estado persistido!\nantes=%+v\ndepois=%+v", tc.nome, antesB, depoisB)
			}
			if _, alt, err := cB.st.AtualizarStatus(ctx, &cB.coord, cB.u, central.MudancaStatus{
				Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
				ReservaID: &cB.resVig.ID, Geracao: &cB.resVig.Geracao, Pane: &paneP32,
			}); err != nil || alt {
				t.Fatalf("Ordem B (%s): repetição vigente após recusa falhou: alt=%v err=%v", tc.nome, alt, err)
			}

			// Ordem C: corrida concorrente (entrada em teste + vigente + repetição histórica R1) ->
			// estado final deve coincidir integralmente com a execução isolada da vigente!
			cC := novoCenario(t)
			var errTeste, errVig, errHist error
			var altVig bool
			var repHist central.ResultadoRegistroRevisao
			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				_, _, errTeste = cC.st.AtualizarStatus(ctx, &cC.coord, cC.u, tc.montar(cC))
			}()
			go func() {
				defer wg.Done()
				_, altVig, errVig = cC.st.AtualizarStatus(ctx, &cC.coord, cC.u, central.MudancaStatus{
					Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
					ReservaID: &cC.resVig.ID, Geracao: &cC.resVig.Geracao, Pane: &paneP32,
				})
			}()
			go func() {
				defer wg.Done()
				repHist, errHist = cC.st.RegistrarRevisao(ctx, &cC.coord, cC.u, central.NovaRevisao{
					Rodada: 1, ReservaID: &cC.resR1.ID, Geracao: &cC.resR1.Geracao, Pane: &paneP30,
					SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
				})
			}()
			wg.Wait()
			if output.AsError(errTeste).Code != tc.codigoA {
				t.Fatalf("Ordem C (%s): entrada em teste deveria falhar com %q, veio %v", tc.nome, tc.codigoA, errTeste)
			}
			if errVig != nil || !altVig {
				t.Fatalf("Ordem C (%s): vigente deveria concluir com alterada=true, veio alt=%v err=%v", tc.nome, altVig, errVig)
			}
			if errHist != nil || repHist.Criada || repHist.Atualizada {
				t.Fatalf("Ordem C (%s): repetição histórica R1 deveria ser idempotente, veio %+v err=%v", tc.nome, repHist, errHist)
			}
			estadoFinalC := capturarEstado(t, cC.st, cC.db, cC.coord, cC.ondaID, cC.u)
			if estadoFinalC != estadoRefIsolado {
				t.Fatalf("Ordem C (%s): estado final difere da execução isolada da vigente!\nfinal=%+v\nref=%+v", tc.nome, estadoFinalC, estadoRefIsolado)
			}
		})
	}

	// Controle positivo: 6/4 com pane incompatível (p31) DEVE persistir divergência e bloquear até reconferência!
	t.Run("real_controle_positivo_6_4_p31", func(t *testing.T) {
		c := novoCenario(t)
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP31,
		}); output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("controle positivo 6/4 p31 deveria falhar com divergencia_modelo, veio %v", err)
		}
		var divPers bool
		if err := c.db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, c.resVig.ID).Scan(&divPers); err != nil || !divPers {
			t.Fatalf("esperava divergência persistida em despacho_controle, veio div=%v err=%v", divPers, err)
		}
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("done após divergência real deveria permanecer bloqueado, veio %v", err)
		}
		if _, err := c.st.RegistrarConferenciaDespacho(ctx, &c.coord, c.resVig.ID, c.cR2, central.IdentidadeObservada{
			PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium",
		}); err != nil {
			t.Fatalf("reconferência positiva falhou: %v", err)
		}
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err != nil || !alt {
			t.Fatalf("done após reconferência positiva deveria passar, veio alt=%v err=%v", alt, err)
		}
	})

	// Recuperação administrativa explícita (`wait` SEM reserva/geração) continua funcionando;
	// repetição do done combinado identificado após liberação da reserva é idempotente sem alterar nada!
	t.Run("wait_administrativo_e_repeticao_done_pos_liberacao", func(t *testing.T) {
		c := novoCenario(t)
		if uW, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{Status: "wait"}); err != nil || !alt || uW.Status != "wait" {
			t.Fatalf("wait administrativo explícito sem IDs deveria funcionar, veio us=%+v alt=%v err=%v", uW, alt, err)
		}
		// Novo cenário para testar repetição do done combinado após liberar a reserva vigente.
		c2 := novoCenario(t)
		if _, alt, err := c2.st.AtualizarStatus(ctx, &c2.coord, c2.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c2.resVig.ID, Geracao: &c2.resVig.Geracao, Pane: &paneP32,
		}); err != nil || !alt {
			t.Fatalf("done vigente falhou: alt=%v err=%v", alt, err)
		}
		c2.avancar(2 * time.Second)
		if _, err := c2.st.LiberarReserva(ctx, &c2.coord, central.PedidoLiberacao{
			ID: c2.resVig.ID, Geracao: c2.resVig.Geracao, Motivo: "concluida",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP32, Status: "done", VerificadoEm: c2.st.Now().Format(time.RFC3339Nano), Geracao: c2.resVig.Geracao},
		}); err != nil {
			t.Fatalf("liberar vigente: %v", err)
		}
		antes := capturarEstado(t, c2.st, c2.db, c2.coord, c2.ondaID, c2.u)
		if _, alt, err := c2.st.AtualizarStatus(ctx, &c2.coord, c2.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c2.resVig.ID, Geracao: &c2.resVig.Geracao, Pane: &paneP32,
		}); err != nil || alt {
			t.Fatalf("repetição idempotente do done combinado após liberação deveria retornar alterada=false sem erro, veio alt=%v err=%v", alt, err)
		}
		depois := capturarEstado(t, c2.st, c2.db, c2.coord, c2.ondaID, c2.u)
		if antes != depois {
			t.Fatalf("repetição idempotente pós-liberação alterou estado!")
		}
		// Já 5/3 pós-liberação continua recusada com tentativa_encerrada sem alterar estado.
		if _, _, err := c2.st.AtualizarStatus(ctx, &c2.coord, c2.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c2.resAnt.ID, Geracao: &c2.resAnt.Geracao, Pane: &paneP31,
		}); output.AsError(err).Code != "tentativa_encerrada" {
			t.Fatalf("5/3 pós-liberação deveria falhar com tentativa_encerrada, veio %v", err)
		}
	})
}

// TestBloqueantesR10AutoridadeEscopoProvaEReversao cobre os 5 bloqueantes do parecer R9:
// (1) ciclo futuro, reabertura C2 e reserva expirada; (2) wait administrativo com identidade e
// repetição pós-liberação com campos alterados; (3) escopo contraditório sem gravar divergência e
// devolução legítima exec herdando revisor; (4) prova de execução na aprovação, alvo cruzado no
// RegistrarDespacho e renovação atômica sem evento intermediário; (5) barreira de banco contra
// escrita v9 em rodadas controladas preservando escritas legadas legítimas.
func TestBloqueantesR10AutoridadeEscopoProvaEReversao(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	papelExec := "implementacao"
	statusRev := "rev"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	modGem := "gemini-4-neon-medium"
	esfLow := "low"
	esfMed := "medium"
	rod1 := 1
	rod2 := 2
	ciclo2 := 2
	causaCI := "ci"

	type cenR10 struct {
		st      *central.Store
		db      *sql.DB
		coord   central.Coordenador
		ondaID  int64
		u       refs.US
		resVig  central.Reserva
		cR2     central.ContratoDespacho
		avancar func(time.Duration)
	}
	novo := func(t *testing.T) cenR10 {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r10", Pane: "w1:p1", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r10", Titulo: "Bloqueantes R10", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		cR2 := contratoImplementacaoValido()
		cR2.Onda = fmt.Sprint(o.ID)
		cR2.US = u.Chave()
		cR2.Papel = "revisao"
		cR2.Rodada = 2
		cR2.SHA = sha2
		cR2.ExecutorFamilia = &famExec
		cR2.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
		}
		resVig, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r10-vig",
		})
		if err != nil {
			t.Fatalf("reservar vig: %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: resVig.ID, Geracao: resVig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &cR2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium"},
		}); err != nil {
			t.Fatalf("renovar vig: %v", err)
		}
		return cenR10{
			st: st, db: db, coord: coord, ondaID: o.ID, u: u, resVig: resVig, cR2: cR2,
			avancar: func(d time.Duration) { agora = agora.Add(d) },
		}
	}

	t.Run("B1_ciclo_futuro", func(t *testing.T) {
		c := novo(t)
		_, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Ciclo: &ciclo2, Rodada: 2, SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		})
		if err == nil {
			t.Fatalf("aprovação em ciclo futuro (C2 estando em C1) deveria falhar")
		}
		var nRev int
		_ = c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_rodada WHERE projeto = 'orq' AND ref = 170`).Scan(&nRev)
		if nRev != 0 {
			t.Fatalf("ciclo futuro recusado não deveria gravar revisao_rodada, encontrou %d", nRev)
		}
	})

	t.Run("B1_reabertura_c2_sem_autoridade_de_c1", func(t *testing.T) {
		c := novo(t)
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err != nil || !alt {
			t.Fatalf("concluir C1: alt=%v err=%v", alt, err)
		}
		// Reabre para C2 via wait --forcar mantendo a reserva de C1 ainda aberta.
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{Status: "wait", Forcar: true}); err != nil || !alt {
			t.Fatalf("reabrir C2: alt=%v err=%v", alt, err)
		}
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err == nil || output.AsError(err).Code != "tentativa_encerrada" {
			t.Fatalf("reserva de C1 não pode aprovar em C2 (esperava tentativa_encerrada), veio %v", err)
		}
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil || output.AsError(err).Code != "tentativa_encerrada" {
			t.Fatalf("revisão direta com reserva de C1 em C2 deveria falhar com tentativa_encerrada, veio %v", err)
		}
	})

	t.Run("B1_reserva_expirada", func(t *testing.T) {
		c := novo(t)
		c.avancar(20 * time.Minute)
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil || output.AsError(err).Code != central.CodigoReservaExpirada {
			t.Fatalf("aprovação direta com reserva vencida deveria falhar com reserva_expirada, veio %v", err)
		}
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err == nil || output.AsError(err).Code != central.CodigoReservaExpirada {
			t.Fatalf("aprovação combinada com reserva vencida deveria falhar com reserva_expirada, veio %v", err)
		}
	})

	t.Run("B2_wait_administrativo_com_pane", func(t *testing.T) {
		c := novo(t)
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "wait", Pane: &paneP31,
		}); err == nil || output.AsError(err).Code != "uso" {
			t.Fatalf("wait administrativo com --pane sob controle 2E deveria falhar com uso, veio %v", err)
		}
		// Vigente omitindo --pane continua herdando p32 limpo e concluindo!
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao,
		}); err != nil || !alt {
			t.Fatalf("done vigente após wait administrativo recusado deveria passar, veio alt=%v err=%v", alt, err)
		}
	})

	t.Run("B2_repeticao_pos_liberacao_com_identidade_alterada", func(t *testing.T) {
		c := novo(t)
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err != nil || !alt {
			t.Fatalf("done inicial falhou: alt=%v err=%v", alt, err)
		}
		c.avancar(2 * time.Second)
		if _, err := c.st.LiberarReserva(ctx, &c.coord, central.PedidoLiberacao{
			ID: c.resVig.ID, Geracao: c.resVig.Geracao, Motivo: "fim",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP32, Status: "done", VerificadoEm: c.st.Now().Format(time.RFC3339Nano), Geracao: c.resVig.Geracao},
		}); err != nil {
			t.Fatalf("liberar: %v", err)
		}
		for nome, m := range map[string]central.MudancaStatus{
			"papel_exec": {Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{}, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Papel: &papelExec},
			"esforco":    {Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{}, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Esforco: &esfLow},
			"modelo":     {Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{}, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Modelo: &modGem},
		} {
			if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, m); err == nil || output.AsError(err).Code != "tentativa_encerrada" {
				t.Fatalf("repetição pós-liberação alterando %s deveria falhar com tentativa_encerrada, veio %v", nome, err)
			}
		}
		// Repetição exata retorna alterada=false sem escrever nada!
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err != nil || alt {
			t.Fatalf("repetição exata pós-liberação deveria retornar alterada=false, veio alt=%v err=%v", alt, err)
		}
	})

	t.Run("B3_escopo_contraditorio_sem_gravar_divergencia", func(t *testing.T) {
		for nome, m := range map[string]central.MudancaStatus{
			"sha_r1":     {Status: "done", Rodada: &rod2, SHA: &sha1, Achados: &central.AchadosRevisao{}, Pane: &paneP31},
			"papel_exec": {Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{}, Papel: &papelExec, Pane: &paneP31},
			"rodada_1":   {Status: "done", Rodada: &rod1, SHA: &sha2, Achados: &central.AchadosRevisao{}, Pane: &paneP31},
		} {
			c := novo(t)
			m.ReservaID = &c.resVig.ID
			m.Geracao = &c.resVig.Geracao
			if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, m); err == nil || output.AsError(err).Code != "contrato_divergente" {
				t.Fatalf("escopo contraditório (%s) deveria falhar com contrato_divergente sem gravar divergência, veio %v", nome, err)
			}
			var div bool
			_ = c.db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, c.resVig.ID).Scan(&div)
			if div {
				t.Fatalf("escopo contraditório (%s) NÃO deveria persistir divergencia=true no controle!", nome)
			}
		}
	})

	t.Run("B3_devolucao_legitima_exec_herda_revisor", func(t *testing.T) {
		c := novo(t)
		// Preenche modelo_executor = Gemini e modelo_revisor = GPT no banco para reproduzir o cenário real.
		if _, err := c.db.ExecContext(ctx, `UPDATE us SET modelo_executor = $1, esforco_executor = $2, modelo_revisor = $3, esforco_revisor = $4 WHERE projeto = 'orq' AND ref = 170`,
			modGem, esfMed, "gpt-6.3-astra-medium", esfMed); err != nil {
			t.Fatalf("seed modelos por papel: %v", err)
		}
		uExec, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "exec", Rodada: &rod2, SHA: &sha2, CausaRetorno: &causaCI,
			Achados:   &central.AchadosRevisao{Bloqueante: 1},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		})
		if err != nil || !alt || uExec.Status != "exec" {
			t.Fatalf("devolução legítima para exec omitindo papel/modelo deveria herdar revisor GPT e passar, veio us=%+v alt=%v err=%v", uExec, alt, err)
		}
	})

	t.Run("B4_aprovacao_sem_pane_alvo_cruzado_e_renovacao_atomica", func(t *testing.T) {
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		coord, _ := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-b4", Pane: "w1:p1", Projeto: "orq"})
		u := refs.US{Projeto: "orq", Ref: 170}
		u2 := refs.US{Projeto: "orq", Ref: 171}
		o, _ := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-b4", Titulo: "B4", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u, u2}})
		cR2 := contratoImplementacaoValido()
		cR2.Onda = fmt.Sprint(o.ID)
		cR2.US = u.Chave()
		cR2.Papel = "revisao"
		cR2.Rodada = 2
		cR2.SHA = sha2
		cR2.ExecutorFamilia = &famExec
		cR2.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium", Familia: "gpt",
		}
		res, _ := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "b4-1",
		})
		// QAcross: contrato + alvo de orq/999 na reserva de orq/170 -> contrato_divergente!
		c999 := cR2
		c999.US = "orq/999"
		if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, c999, central.AlvoDespacho{US: "orq/999"}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("QAcross: RegistrarDespacho com alvo/contrato de outra US deveria falhar com contrato_divergente, veio %v", err)
		}
		// QAnopane: conferência sem pane observado NÃO autoriza aprovação!
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, cR2, central.IdentidadeObservada{
			Harness: "codex", Modelo: "gpt-6.3-astra-medium", Esforco: "medium",
		}); err != nil {
			t.Fatalf("conferência sem pane: %v", err)
		}
		if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
			Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: &sha2,
			Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil {
			t.Fatalf("QAnopane: aprovação sem pane comprovado na reserva/conferência deveria falhar")
		}
		// QApane: renovação atômica com Observado=P31 e PaneID=P32 falha com divergencia_modelo SEM emitir us.despacho_conferido!
		res2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u2, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "b4-2",
		})
		if err != nil {
			t.Fatalf("reservar u2: %v", err)
		}
		cExec := contratoImplementacaoValido()
		cExec.Onda = fmt.Sprint(o.ID)
		cExec.US = u2.Chave()
		statusExec := "exec"
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res2.ID, Geracao: res2.Geracao, PaneID: &paneP32, StatusUS: &statusExec, Papel: &papelExec, Rodada: &rod1,
			Contrato: &cExec, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "agy", Modelo: modGem, Esforco: "medium"},
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("QApane: renovação atômica com P31 observado e P32 efetivo deveria falhar com divergencia_modelo, veio %v", err)
		}
		var nConf int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM evento WHERE tipo = 'us.despacho_conferido' AND detalhe::text LIKE '%"reserva_id":'||$1||'%'`, res2.ID).Scan(&nConf)
		if nConf != 0 {
			t.Fatalf("QApane: renovação atômica divergente NÃO deveria gravar evento intermediário us.despacho_conferido, encontrou %d", nConf)
		}
	})

	t.Run("B5_barreira_reversao_v9_em_rodada_controlada", func(t *testing.T) {
		c := novo(t)
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err != nil {
			t.Fatalf("aprovar R2 controlada: %v", err)
		}
		// Simula escritor v9 (sem set_config orq.escritor_revisao_2e) tentando sobrescrever R2 controlada!
		if _, err := c.db.ExecContext(ctx, `UPDATE revisao_rodada SET resultado = 'devolvida' WHERE projeto = 'orq' AND ref = 170 AND ciclo = 1 AND rodada = 2`); err == nil {
			t.Fatalf("B5: escritor v9 NÃO deveria conseguir sobrescrever rodada controlada (reserva_id IS NOT NULL)")
		}
		// Escrita legada legítima (INSERT e UPDATE de linha com reserva_id IS NULL) continua funcionando!
		if _, err := c.db.ExecContext(ctx, `INSERT INTO revisao_rodada (projeto, ref, onda_id, ciclo, rodada, resultado, achados_informados, registrada_em, atualizada_em) VALUES ('orq', 170, $1, 1, 9, 'devolvida', false, '2026-12-14T18:00:00Z', '2026-12-14T18:00:00Z')`, c.ondaID); err != nil {
			t.Fatalf("B5: INSERT legado v9 deveria continuar funcionando: %v", err)
		}
		if _, err := c.db.ExecContext(ctx, `UPDATE revisao_rodada SET resultado = 'aprovada' WHERE projeto = 'orq' AND ref = 170 AND ciclo = 1 AND rodada = 9`); err != nil {
			t.Fatalf("B5: UPDATE legado v9 (reserva_id IS NULL) deveria continuar funcionando: %v", err)
		}
	})
}

// TestBloqueantesR11ProvaEscopoCicloWaitEDevolucao cobre os 4 bloqueantes e 3 sérios do parecer R10:
// (1) primeira revisão com identificação explícita (parcial ou completa) exige vínculo e prova;
//
//	classe/papel da reserva validados; conferência de build paralelo não limpa divergência do revisor;
//
// (2) renovação de C1 não afeta C2; reserva vencida não vincula nem confere evidência;
// (3) wait identificado com pane/identidade é recusado sem contaminar pane conferido;
// (4) devolução exec com modelo explícito preserva modelo_executor; done sem SHA com P31 não grava
//
//	divergência; renovação com rodada contraditória não grava divergência; revisão direta devolvida
//	com SHA de R1 sob contrato R2 é recusada.
func TestBloqueantesR11ProvaEscopoCicloWaitEDevolucao(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	modGem := "gemini-4-neon-medium"
	modGPT := "gpt-6.3-astra-medium"
	esfLow := "low"
	esfMed := "medium"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"

	type cenR11 struct {
		st      *central.Store
		db      *sql.DB
		coord   central.Coordenador
		ondaID  int64
		u       refs.US
		resVig  central.Reserva
		cR2     central.ContratoDespacho
		avancar func(time.Duration)
	}
	novoBase := func(t *testing.T, conferirVig bool) cenR11 {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r11", Pane: "w1:p1", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r11", Titulo: "Bloqueantes R11", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		cR2 := contratoImplementacaoValido()
		cR2.Onda = fmt.Sprint(o.ID)
		cR2.US = u.Chave()
		cR2.Papel = "revisao"
		cR2.Rodada = 2
		cR2.SHA = sha2
		cR2.ExecutorFamilia = &famExec
		cR2.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: modGPT, Esforco: "medium", Familia: "gpt",
		}
		resVig, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r11-vig",
		})
		if err != nil {
			t.Fatalf("reservar vig: %v", err)
		}
		if conferirVig {
			if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
				ID: resVig.ID, Geracao: resVig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
				Contrato: &cR2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPT, Esforco: "medium"},
			}); err != nil {
				t.Fatalf("renovar vig: %v", err)
			}
		}
		return cenR11{
			st: st, db: db, coord: coord, ondaID: o.ID, u: u, resVig: resVig, cR2: cR2,
			avancar: func(d time.Duration) { agora = agora.Add(d) },
		}
	}

	// B1 (Item 4 do parecer R10): primeira revisão com identificação explícita (só reserva, só geração,
	// par completo direto ou done combinado) SEM contrato/conferência prévia DEVE ser recusada!
	t.Run("B1_primeira_revisao_identificada_exige_contrato_e_prova", func(t *testing.T) {
		c := novoBase(t, false)
		// Só reserva
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &c.resVig.ID, SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil || output.AsError(err).Code != "tentativa_obrigatoria" {
			t.Fatalf("só reserva sem geração deveria falhar com tentativa_obrigatoria, veio %v", err)
		}
		// Só geração
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, Geracao: &c.resVig.Geracao, SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil || output.AsError(err).Code != "tentativa_obrigatoria" {
			t.Fatalf("só geração sem reserva deveria falhar com tentativa_obrigatoria, veio %v", err)
		}
		// Par completo direto sem contrato vinculado
		if _, err := c.st.RegistrarRevisao(ctx, &c.coord, c.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("par completo direto sem contrato deveria falhar com contrato_divergente, veio %v", err)
		}
		// Done combinado com par completo sem contrato vinculado
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao,
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("done combinado com par completo sem contrato deveria falhar com contrato_divergente, veio %v", err)
		}
		// Escopo da reserva: vincular contrato de implementação em reserva de revisor falha com contrato_divergente!
		cExec := contratoImplementacaoValido()
		cExec.Onda = fmt.Sprint(c.ondaID)
		cExec.US = c.u.Chave()
		if _, err := c.st.RegistrarDespacho(ctx, &c.coord, c.resVig.ID, cExec, central.AlvoDespacho{Papel: "implementacao"}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("vincular contrato implementacao em reserva revisor deveria falhar com contrato_divergente, veio %v", err)
		}
		// Sério QAbuildconf: reserva build_pesado NÃO pode vincular contrato de revisão nem limpar divergência do revisor!
		resBuild, err := c.st.ReservarCapacidade(ctx, &c.coord, central.PedidoReserva{
			OndaID: c.ondaID, US: &c.u, Classe: central.ClasseBuildPesado, ChaveIdempotente: "r11-build",
		})
		if err != nil {
			t.Fatalf("reservar build_pesado: %v", err)
		}
		if _, err := c.st.RegistrarConferenciaDespacho(ctx, &c.coord, resBuild.ID, c.cR2, central.IdentidadeObservada{
			PaneID: paneP31, Harness: "codex", Modelo: modGPT, Esforco: "medium",
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("conferir contrato de revisão em reserva build_pesado deveria falhar com contrato_divergente, veio %v", err)
		}
	})

	// B2 (Item 1 do parecer R10): renovação de C1 NÃO pode afetar C2 após reabertura, e reserva vencida
	// NÃO pode vincular nem conferir evidência!
	t.Run("B2_renovacao_c1_nao_afeta_c2_e_reserva_vencida_sem_evidencia", func(t *testing.T) {
		c := novoBase(t, true)
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		}); err != nil || !alt {
			t.Fatalf("concluir C1: alt=%v err=%v", alt, err)
		}
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{Status: "wait", Forcar: true}); err != nil || !alt {
			t.Fatalf("reabrir C2: alt=%v err=%v", alt, err)
		}
		// Tentar renovar a reserva de C1 em C2 (com status rev e contrato original) DEVE falhar com tentativa_encerrada!
		if _, err := c.st.RenovarReserva(ctx, &c.coord, central.PedidoRenovacao{
			ID: c.resVig.ID, Geracao: c.resVig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c.cR2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPT, Esforco: "medium"},
		}); err == nil || output.AsError(err).Code != "tentativa_encerrada" {
			t.Fatalf("renovar reserva de C1 em C2 deveria falhar com tentativa_encerrada, veio %v", err)
		}
		// US deve permanecer em wait (C2 intocado).
		oVer, _ := c.st.VerOnda(ctx, c.ondaID)
		if oVer.US[0].Status != "wait" || oVer.US[0].Ciclo != 2 {
			t.Fatalf("C2 deveria permanecer em wait após renovação de C1 recusada, veio status=%q ciclo=%d", oVer.US[0].Status, oVer.US[0].Ciclo)
		}
		// Sério: reserva vencida NÃO pode vincular nem conferir evidência!
		cVenc := novoBase(t, false)
		cVenc.avancar(20 * time.Minute)
		if _, err := cVenc.st.RegistrarDespacho(ctx, &cVenc.coord, cVenc.resVig.ID, cVenc.cR2, central.AlvoDespacho{}); err == nil || output.AsError(err).Code != central.CodigoReservaExpirada {
			t.Fatalf("RegistrarDespacho em reserva vencida deveria falhar com reserva_expirada, veio %v", err)
		}
		if _, err := cVenc.st.RegistrarConferenciaDespacho(ctx, &cVenc.coord, cVenc.resVig.ID, cVenc.cR2, central.IdentidadeObservada{
			PaneID: paneP32, Harness: "codex", Modelo: modGPT, Esforco: "low",
		}); err == nil || output.AsError(err).Code != central.CodigoReservaExpirada {
			t.Fatalf("RegistrarConferenciaDespacho em reserva vencida deveria falhar com reserva_expirada, veio %v", err)
		}
	})

	// B3 (Item 2 do parecer R10): wait identificado com --pane w1:p31 é recusado sem contaminar pane conferido!
	t.Run("B3_wait_identificado_preserva_pane_conferido", func(t *testing.T) {
		c := novoBase(t, true)
		if _, _, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "wait", ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP31,
		}); err == nil || output.AsError(err).Code != "uso" {
			t.Fatalf("wait identificado com --pane divergente deveria falhar com uso, veio %v", err)
		}
		// Done vigente omitindo --pane continua herdando P32 e concluindo!
		if _, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao,
		}); err != nil || !alt {
			t.Fatalf("done vigente após wait identificado recusado deveria passar herdando P32, veio alt=%v err=%v", alt, err)
		}
	})

	// B4 (Item 3 do parecer R10): devolução exec com modelo explícito preserva modelo_executor;
	// done sem SHA com P31 não grava divergência; renovação com rodada contraditória não grava divergência;
	// revisão direta devolvida com SHA de R1 sob contrato R2 é recusada!
	t.Run("B4_devolucao_preserva_executor_e_escopo_antes_de_divergencia", func(t *testing.T) {
		c := novoBase(t, true)
		if _, err := c.db.ExecContext(ctx, `UPDATE us SET modelo_executor = $1, esforco_executor = $2, modelo_revisor = $3, esforco_revisor = $4 WHERE projeto = 'orq' AND ref = 170`,
			modGem, esfMed, modGPT, esfMed); err != nil {
			t.Fatalf("seed modelos: %v", err)
		}
		// 1. Devolução exec com modelo explícito GPT (revisor) e papel omitido NÃO pode sobrescrever modelo_executor (Gemini)!
		uExec, alt, err := c.st.AtualizarStatus(ctx, &c.coord, c.u, central.MudancaStatus{
			Status: "exec", Rodada: &rod2, SHA: &sha2, CausaRetorno: &causaCI,
			Achados: &central.AchadosRevisao{Bloqueante: 1}, Modelo: &modGPT,
			ReservaID: &c.resVig.ID, Geracao: &c.resVig.Geracao, Pane: &paneP32,
		})
		if err != nil || !alt || uExec.Status != "exec" {
			t.Fatalf("devolução exec com modelo explícito do revisor deveria passar: us=%+v alt=%v err=%v", uExec, alt, err)
		}
		if uExec.ModeloExecutor == nil || *uExec.ModeloExecutor != modGem {
			t.Fatalf("modelo_executor deveria permanecer %q após devolução, veio %v", modGem, uExec.ModeloExecutor)
		}

		// 2. nosha: done com P31 e SHA ausente falha com contrato_divergente SEM gravar divergência!
		cNoSHA := novoBase(t, true)
		if _, _, err := cNoSHA.st.AtualizarStatus(ctx, &cNoSHA.coord, cNoSHA.u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, Achados: &central.AchadosRevisao{},
			ReservaID: &cNoSHA.resVig.ID, Geracao: &cNoSHA.resVig.Geracao, Pane: &paneP31,
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("done combinado sem SHA com P31 deveria falhar com contrato_divergente, veio %v", err)
		}
		var divNoSHA bool
		_ = cNoSHA.db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, cNoSHA.resVig.ID).Scan(&divNoSHA)
		if divNoSHA {
			t.Fatalf("done combinado sem SHA NÃO deveria persistir divergencia=true!")
		}

		// 3. norod: renovação com contrato R2, rodada pedida 1 e esforço low falha com contrato_divergente SEM gravar divergência!
		cNoRod := novoBase(t, false)
		if _, err := cNoRod.st.RenovarReserva(ctx, &cNoRod.coord, central.PedidoRenovacao{
			ID: cNoRod.resVig.ID, Geracao: cNoRod.resVig.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &cNoRod.cR2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPT, Esforco: esfLow},
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("renovação com contrato R2 e rodada pedida 1 deveria falhar com contrato_divergente, veio %v", err)
		}
		var nCtrl int
		_ = cNoRod.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM despacho_controle WHERE reserva_id = $1`, cNoRod.resVig.ID).Scan(&nCtrl)
		if nCtrl != 0 {
			t.Fatalf("renovação recusada por rodada contraditória NÃO deveria gravar despacho_controle, encontrou %d", nCtrl)
		}

		// 4. directsha: revisão direta devolvida com SHA de R1 sob contrato R2 (sha2) falha com contrato_divergente!
		cDir := novoBase(t, true)
		if _, err := cDir.st.RegistrarRevisao(ctx, &cDir.coord, cDir.u, central.NovaRevisao{
			Rodada: 2, ReservaID: &cDir.resVig.ID, Geracao: &cDir.resVig.Geracao, Pane: &paneP32,
			SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("revisão direta devolvida com sha1 sob contrato R2 (sha2) deveria falhar com contrato_divergente, veio %v", err)
		}
	})
}

// TestBloqueantesR12HerancaTentativaRenovacaoEtapasELegado cobre B1, B2 e S1 do parecer R11:
//   - B1: devolução anterior (R1 medium / modelo A) NÃO contamina esforço ou modelo omitidos na
//     tentativa seguinte (R2 high / modelo B), em entrega direta e combinada (done/exec), mantendo
//     bloqueio de divergência real quando valor explícito contradiz a tentativa atual;
//   - B2: renovação em etapas (despacho conferir -> reserva renovar com rodada 1 + P31) retorna
//     contrato_divergente SEM gravar divergência, permitindo 2 P32 em seguida e mantendo divergência
//     legítima em 2 P31;
//   - S1: devolução legada sem controle 2E preserva Executor (Gemini/Claude) e autoria da revisão (GPT).
func TestBloqueantesR12HerancaTentativaRenovacaoEtapasELegado(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP1 := "w1:p1"
	paneP2 := "w1:p2"
	paneP3 := "w1:p3"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	modGem := "gemini-4-neon-medium"
	modClaude := "claude-fable-5-2"
	modGPT1 := "gpt-6.3-astra-medium"
	modGPT2 := "gpt-6.3-astra-high"
	esfMed := "medium"
	esfHigh := "high"
	esfLow := "low"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"
	causaCod := "codigo"

	novoStore := func(t *testing.T) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, func(time.Duration)) {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 19, 30, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r12", Pane: "w1:p0", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r12", Titulo: "R12", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		return st, db, coord, o.ID, u, func(d time.Duration) { agora = agora.Add(d) }
	}

	novoContratoRev := func(ondaID int64, u refs.US, rod int, sha, mod, esf string) central.ContratoDespacho {
		c := contratoImplementacaoValido()
		c.Onda = fmt.Sprint(ondaID)
		c.US = u.Chave()
		c.Papel = "revisao"
		c.Rodada = rod
		c.SHA = sha
		c.ExecutorFamilia = &famExec
		c.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: mod, Esforco: esf, Familia: "gpt",
		}
		return c
	}

	// B1: R1 devolve com (modGPT1, medium) -> R2 confere com (modGPT2 ou modGPT1, high).
	// Entregas de R2 omitindo modelo/esforço (direta, done combinado e exec combinado) DEVEM herdar da
	// tentativa atual (R2), nunca da R1! Valor explícito errado (low) continua gerando divergência real.
	prepararR1DevolvidaER2Conferida := func(t *testing.T, modR2, esfR2 string) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, central.Reserva) {
		t.Helper()
		st, db, coord, oID, u, avancar := novoStore(t)
		res1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r12-1",
		})
		if err != nil {
			t.Fatalf("reservar R1: %v", err)
		}
		c1 := novoContratoRev(oID, u, 1, sha1, modGPT1, esfMed)
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res1.ID, Geracao: res1.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: modGPT1, Esforco: esfMed},
		}); err != nil {
			t.Fatalf("renovar R1: %v", err)
		}
		if _, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Rodada: &rod1, SHA: &sha1, CausaRetorno: &causaCI,
			Modelo: &modGPT1, Esforco: &esfMed, ReservaID: &res1.ID, Geracao: &res1.Geracao,
		}); err != nil || !alt {
			t.Fatalf("devolver R1: alt=%v err=%v", alt, err)
		}
		avancar(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao},
		}); err != nil {
			t.Fatalf("liberar R1: %v", err)
		}
		res2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r12-2",
		})
		if err != nil {
			t.Fatalf("reservar R2: %v", err)
		}
		c2 := novoContratoRev(oID, u, 2, sha2, modR2, esfR2)
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res2.ID, Geracao: res2.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modR2, Esforco: esfR2},
		}); err != nil {
			t.Fatalf("renovar R2: %v", err)
		}
		return st, db, coord, oID, u, res2
	}

	t.Run("B1_duas_rodadas_troca_esforco_e_modelo", func(t *testing.T) {
		// 1. Done combinado omitindo modelo/esforço após troca de esforço (medium -> high) e de modelo (modGPT1 -> modGPT2)
		st, _, coord, _, u, res2 := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		uDone, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
		})
		if err != nil || !alt || uDone.Status != "done" {
			t.Fatalf("B1 done combinado omitindo modelo/esforço deveria herdar da tentativa R2 (%s/%s): us=%+v alt=%v err=%v", modGPT2, esfHigh, uDone, alt, err)
		}
		if len(uDone.Revisoes) != 2 || uDone.Revisoes[1].Esforco == nil || *uDone.Revisoes[1].Esforco != esfHigh ||
			uDone.Revisoes[1].Modelo == nil || *uDone.Revisoes[1].Modelo != modGPT2 {
			t.Fatalf("B1 revisão R2 deveria gravar %s/%s, veio %+v", modGPT2, esfHigh, uDone.Revisoes)
		}

		// 2. Revisão direta omitindo modelo/esforço (aprovada e devolvida) + controle positivo de divergência explícita
		stDir, _, coordDir, _, uDir, res2Dir := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		revDir, err := stDir.RegistrarRevisao(ctx, &coordDir, uDir, central.NovaRevisao{
			Rodada: 2, ReservaID: &res2Dir.ID, Geracao: &res2Dir.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
		})
		if err != nil || !revDir.Criada || revDir.Revisao.Esforco == nil || *revDir.Revisao.Esforco != esfHigh ||
			revDir.Revisao.Modelo == nil || *revDir.Revisao.Modelo != modGPT2 {
			t.Fatalf("B1 revisão direta aprovada omitindo modelo/esforço deveria gravar %s/%s, veio %+v err=%v", modGPT2, esfHigh, revDir, err)
		}
		stDirDev, _, coordDirDev, _, uDirDev, res2DirDev := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		revDirDev, err := stDirDev.RegistrarRevisao(ctx, &coordDirDev, uDirDev, central.NovaRevisao{
			Rodada: 2, ReservaID: &res2DirDev.ID, Geracao: &res2DirDev.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "devolvida", CausaRetorno: &causaCI, Achados: &central.AchadosRevisao{Bloqueante: 1},
		})
		if err != nil || !revDirDev.Criada || revDirDev.Revisao.Esforco == nil || *revDirDev.Revisao.Esforco != esfHigh ||
			revDirDev.Revisao.Modelo == nil || *revDirDev.Revisao.Modelo != modGPT2 {
			t.Fatalf("B1 revisão direta devolvida omitindo modelo/esforço deveria gravar %s/%s, veio %+v err=%v", modGPT2, esfHigh, revDirDev, err)
		}
		stDirDiv, _, coordDirDiv, _, uDirDiv, res2DirDiv := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		if _, err := stDirDiv.RegistrarRevisao(ctx, &coordDirDiv, uDirDiv, central.NovaRevisao{
			Rodada: 2, ReservaID: &res2DirDiv.ID, Geracao: &res2DirDiv.Geracao, Pane: &paneP32,
			SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{}, Modelo: &modGPT1,
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("B1 controle positivo direto: modelo explícito antigo (%s) contra R2 (%s) deveria falhar com divergencia_modelo, veio %v", modGPT1, modGPT2, err)
		}

		// 3. Exec combinado omitindo modelo/esforço + done combinado com modelo/esforço explícitos válidos
		stExec, _, coordExec, _, uExec, res2Exec := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		uEx, alt, err := stExec.AtualizarStatus(ctx, &coordExec, uExec, central.MudancaStatus{
			Status: "exec", Rodada: &rod2, SHA: &sha2, CausaRetorno: &causaCI,
			Achados:   &central.AchadosRevisao{Bloqueante: 1},
			ReservaID: &res2Exec.ID, Geracao: &res2Exec.Geracao, Pane: &paneP32,
		})
		if err != nil || !alt || uEx.Status != "exec" {
			t.Fatalf("B1 exec combinado omitindo modelo/esforço deveria herdar %s/%s da R2: us=%+v alt=%v err=%v", modGPT2, esfHigh, uEx, alt, err)
		}
		if len(uEx.Revisoes) != 2 || uEx.Revisoes[1].Esforco == nil || *uEx.Revisoes[1].Esforco != esfHigh ||
			uEx.Revisoes[1].Modelo == nil || *uEx.Revisoes[1].Modelo != modGPT2 {
			t.Fatalf("B1 exec combinado R2 deveria gravar %s/%s, veio %+v", modGPT2, esfHigh, uEx.Revisoes)
		}
		stExp, _, coordExp, _, uExp, res2Exp := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		if uOk, alt, err := stExp.AtualizarStatus(ctx, &coordExp, uExp, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			Modelo: &modGPT2, Esforco: &esfHigh, ReservaID: &res2Exp.ID, Geracao: &res2Exp.Geracao, Pane: &paneP32,
		}); err != nil || !alt || uOk.Status != "done" {
			t.Fatalf("B1 done combinado com campos explícitos corretos da R2 deveria passar: us=%+v alt=%v err=%v", uOk, alt, err)
		}

		// 4. Controle positivo: esforço explícito divergente (low) e modelo explícito divergente (R1) na R2 CONTINUAM falhando com divergencia_modelo!
		stDiv, _, coordDiv, _, uDiv, res2Div := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		if _, _, err := stDiv.AtualizarStatus(ctx, &coordDiv, uDiv, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			Esforco: &esfLow, ReservaID: &res2Div.ID, Geracao: &res2Div.Geracao, Pane: &paneP32,
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("B1 controle positivo: esforço explícito low contra R2 high deveria falhar com divergencia_modelo, veio %v", err)
		}
		stDivMod, _, coordDivMod, _, uDivMod, res2DivMod := prepararR1DevolvidaER2Conferida(t, modGPT2, esfHigh)
		if _, _, err := stDivMod.AtualizarStatus(ctx, &coordDivMod, uDivMod, central.MudancaStatus{
			Status: "done", Rodada: &rod2, SHA: &sha2, Achados: &central.AchadosRevisao{},
			Modelo: &modGPT1, ReservaID: &res2DivMod.ID, Geracao: &res2DivMod.Geracao, Pane: &paneP32,
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("B1 controle positivo: modelo explícito antigo (%s) contra R2 (%s) deveria falhar com divergencia_modelo, veio %v", modGPT1, modGPT2, err)
		}
	})

	// B2: renovação em etapas (despacho conferir -> reserva renovar com rodada 1 + P31) retorna
	// contrato_divergente SEM gravar divergência; 2 P32 passa em seguida; 2 P31 grava divergência legítima!
	t.Run("B2_renovacao_em_etapas_valida_escopo_antes_de_pane", func(t *testing.T) {
		st, db, coord, oID, u, _ := novoStore(t)
		res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r12-b2",
		})
		if err != nil {
			t.Fatalf("reservar B2: %v", err)
		}
		c2 := novoContratoRev(oID, u, 2, sha2, modGPT1, esfMed)
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, c2, central.IdentidadeObservada{
			PaneID: paneP32, Harness: "codex", Modelo: modGPT1, Esforco: esfMed,
		}); err != nil {
			t.Fatalf("conferir B2: %v", err)
		}
		// 1 P31 (com status e sem status) e papel errado + P31 -> contrato_divergente SEM gravar divergência!
		papelImpl := "implementacao"
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res.ID, Geracao: res.Geracao, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1, PaneID: &paneP31,
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("B2 (1 P31 com status) deveria falhar com contrato_divergente, veio %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res.ID, Geracao: res.Geracao, Papel: &papelRev, Rodada: &rod1, PaneID: &paneP31,
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("B2 (1 P31 sem status) deveria falhar com contrato_divergente, veio %v", err)
		}
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res.ID, Geracao: res.Geracao, Papel: &papelImpl, Rodada: &rod2, PaneID: &paneP31,
		}); err == nil || output.AsError(err).Code != "contrato_divergente" {
			t.Fatalf("B2 (papel implementacao + P31 sem status) deveria falhar com contrato_divergente, veio %v", err)
		}
		var div bool
		_ = db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, res.ID).Scan(&div)
		if div {
			t.Fatalf("B2: 1 P31 NÃO deveria persistir divergencia=true!")
		}
		// 2 P32 em seguida DEVE passar!
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res.ID, Geracao: res.Geracao, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2, PaneID: &paneP32,
		}); err != nil {
			t.Fatalf("B2 (2 P32 após 1 P31) deveria passar: %v", err)
		}
		// Controle positivo: em banco novo, 2 P31 (rodada correta, pane divergente) DEVE gravar divergência!
		st2, db2, coord2, oID2, u2, _ := novoStore(t)
		res2, _ := st2.ReservarCapacidade(ctx, &coord2, central.PedidoReserva{
			OndaID: oID2, US: &u2, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r12-b2-pos",
		})
		c2b := novoContratoRev(oID2, u2, 2, sha2, modGPT1, esfMed)
		_, _ = st2.RegistrarConferenciaDespacho(ctx, &coord2, res2.ID, c2b, central.IdentidadeObservada{
			PaneID: paneP32, Harness: "codex", Modelo: modGPT1, Esforco: esfMed,
		})
		if _, err := st2.RenovarReserva(ctx, &coord2, central.PedidoRenovacao{
			ID: res2.ID, Geracao: res2.Geracao, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2, PaneID: &paneP31,
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("B2 controle positivo (2 P31) deveria falhar com divergencia_modelo, veio %v", err)
		}
		var div2 bool
		_ = db2.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, res2.ID).Scan(&div2)
		if !div2 {
			t.Fatalf("B2 controle positivo (2 P31) deveria persistir divergencia=true!")
		}
	})

	// S1: devolução legada sem controle 2E nem reserva preserva Executor (Gemini/Claude) e autoria da revisão (GPT)!
	t.Run("S1_devolucao_legada_preserva_executor_e_autoria_revisao", func(t *testing.T) {
		st, _, coord, _, u, _ := novoStore(t)
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Pane: &paneP1, Modelo: &modGem, Esforco: &esfMed,
		}); err != nil {
			t.Fatalf("legado exec 1: %v", err)
		}
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "rev", Pane: &paneP2, Modelo: &modGPT1, Esforco: &esfMed, Rodada: &rod1,
		}); err != nil {
			t.Fatalf("legado rev 1: %v", err)
		}
		uRet, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Pane: &paneP1, Modelo: &modGem, Esforco: &esfHigh, Rodada: &rod1,
			Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: &causaCod, SHA: &sha2,
		})
		if err != nil || !alt {
			t.Fatalf("S1 devolução legada falhou: alt=%v err=%v", alt, err)
		}
		if uRet.ModeloExecutor == nil || *uRet.ModeloExecutor != modGem || uRet.EsforcoExecutor == nil || *uRet.EsforcoExecutor != esfHigh {
			t.Fatalf("S1 legado: esperava Executor=%s/%s, veio %v/%v", modGem, esfHigh, uRet.ModeloExecutor, uRet.EsforcoExecutor)
		}
		if uRet.ModeloRevisor == nil || *uRet.ModeloRevisor != modGPT1 || uRet.EsforcoRevisor == nil || *uRet.EsforcoRevisor != esfMed {
			t.Fatalf("S1 legado: esperava Revisor=%s/%s, veio %v/%v", modGPT1, esfMed, uRet.ModeloRevisor, uRet.EsforcoRevisor)
		}
		if len(uRet.Revisoes) != 1 || uRet.Revisoes[0].Modelo == nil || *uRet.Revisoes[0].Modelo != modGPT1 {
			t.Fatalf("S1 legado: esperava revisao_rodada.modelo=%s, veio %+v", modGPT1, uRet.Revisoes)
		}
		// Variante com novo executor Claude high em P3 também mantém revisão em GPT!
		uRet2, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Pane: &paneP3, Modelo: &modClaude, Esforco: &esfHigh, Rodada: &rod1,
			Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: &causaCod, SHA: &sha2,
		})
		if err != nil {
			t.Fatalf("S1 legado Claude falhou: %v", err)
		}
		if uRet2.ModeloExecutor == nil || *uRet2.ModeloExecutor != modClaude || uRet2.ModeloRevisor == nil || *uRet2.ModeloRevisor != modGPT1 ||
			uRet2.Revisoes[0].Modelo == nil || *uRet2.Revisoes[0].Modelo != modGPT1 {
			t.Fatalf("S1 legado Claude: esperava Executor=%s, Revisor=%s, revisao=%s; veio exec=%v rev=%v revs=%+v",
				modClaude, modGPT1, modGPT1, uRet2.ModeloExecutor, uRet2.ModeloRevisor, uRet2.Revisoes)
		}
	})
}

func TestAchadosR13FalhaSemConferenciaEIdentidadeRevisorNaUS(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP1 := "w1:p1"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	modGem := "gemini-4-neon-medium"
	modClaude := "claude-sonnet-5-5"
	modGPTMed := "gpt-6.3-astra-medium"
	modGPTHigh := "gpt-6.3-astra-high"
	esfMed := "medium"
	esfHigh := "high"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"
	causaCod := "codigo"

	novoStore := func(t *testing.T) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, func(time.Duration)) {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r13", Pane: "w1:p0", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r13", Titulo: "R13", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		return st, db, coord, o.ID, u, func(d time.Duration) { agora = agora.Add(d) }
	}

	novoContratoRev := func(ondaID int64, u refs.US, rod int, sha, mod, esf string) central.ContratoDespacho {
		c := contratoImplementacaoValido()
		c.Onda = fmt.Sprint(ondaID)
		c.US = u.Chave()
		c.Papel = "revisao"
		c.Rodada = rod
		c.SHA = sha
		c.ExecutorFamilia = &famExec
		c.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: mod, Esforco: esf, Familia: "gpt",
		}
		return c
	}

	t.Run("B1_modelo_previsto_vs_conferencia_positiva_falhas_e_metricas", func(t *testing.T) {
		// 1a. Conferência pendente (despacho validar sem pane nem conferência): falhou/bloqueada/devolvida
		// NÃO podem atribuir identidade prevista no contrato!
		for _, resultado := range []string{"falhou", "bloqueada", "devolvida"} {
			t.Run("pendente_"+resultado, func(t *testing.T) {
				st, db, coord, oID, u, _ := novoStore(t)
				res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
					OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-pend-" + resultado,
				})
				if err != nil {
					t.Fatalf("reservar: %v", err)
				}
				c2 := novoContratoRev(oID, u, 2, sha2, modGPTMed, esfMed)
				if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, c2, central.AlvoDespacho{
					Onda: fmt.Sprint(oID), Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 2, SHA: sha2,
				}); err != nil {
					t.Fatalf("RegistrarDespacho: %v", err)
				}
				nr := central.NovaRevisao{
					Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: &sha2, Resultado: resultado,
				}
				if resultado == "devolvida" {
					nr.CausaRetorno = &causaCod
					nr.Achados = &central.AchadosRevisao{Menor: 1}
				}
				got, err := st.RegistrarRevisao(ctx, &coord, u, nr)
				if err != nil || !got.Criada {
					t.Fatalf("RegistrarRevisao(%s): got=%+v err=%v", resultado, got, err)
				}
				if got.Revisao.Modelo != nil || got.Revisao.Esforco != nil || got.Revisao.Familia != nil {
					t.Fatalf("R13 B1 (%s pendente): esperava modelo/esforco/familia nulos, veio %v/%v/%v",
						resultado, got.Revisao.Modelo, got.Revisao.Esforco, got.Revisao.Familia)
				}
				// Diário us.revisao não deve conter modelo/esforco/familia.
				var detJSON string
				if err := db.QueryRowContext(ctx, `SELECT detalhe FROM evento WHERE tipo = 'us.revisao' ORDER BY id DESC LIMIT 1`).Scan(&detJSON); err != nil {
					t.Fatalf("ler evento us.revisao: %v", err)
				}
				if strings.Contains(detJSON, modGPTMed) {
					t.Fatalf("R13 B1 (%s pendente): diário us.revisao não deveria citar modelo previsto %s: %s", resultado, modGPTMed, detJSON)
				}
				// Métricas filtradas pelo modelo contratado devem retornar 0 revisões e 0 em PorModelo.
				met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u, Modelo: modGPTMed})
				if err != nil {
					t.Fatalf("Metricas: %v", err)
				}
				if len(met.Revisoes) != 0 || len(met.PorModelo) != 0 {
					t.Fatalf("R13 B1 (%s pendente): Metricas(--modelo %s) deveria ter 0 revisões e PorModelo vazio, veio revisoes=%d por_modelo=%+v",
						resultado, modGPTMed, len(met.Revisoes), met.PorModelo)
				}
			})
		}

		// 1b. Conferência divergente (contratado GPT high, observado GPT medium -> divergencia=true):
		// falhou omitindo identidade não pode atribuir falha ao contratado GPT high!
		t.Run("divergente_falhou", func(t *testing.T) {
			st, _, coord, oID, u, _ := novoStore(t)
			res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-div",
			})
			if err != nil {
				t.Fatalf("reservar: %v", err)
			}
			c2 := novoContratoRev(oID, u, 2, sha2, modGPTHigh, esfHigh)
			if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, c2, central.IdentidadeObservada{
				PaneID: paneP32, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed,
			}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
				t.Fatalf("conferência divergente deveria falhar com divergencia_modelo, veio %v", err)
			}
			got, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
				Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: &sha2, Resultado: "falhou",
			})
			if err != nil || !got.Criada {
				t.Fatalf("RegistrarRevisao(falhou divergente): got=%+v err=%v", got, err)
			}
			if got.Revisao.Modelo != nil || got.Revisao.Esforco != nil || got.Revisao.Familia != nil {
				t.Fatalf("R13 B1 (divergente): esperava modelo/esforco/familia nulos, veio %v/%v/%v",
					got.Revisao.Modelo, got.Revisao.Esforco, got.Revisao.Familia)
			}
			met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u, Modelo: modGPTHigh})
			if err != nil {
				t.Fatalf("Metricas: %v", err)
			}
			if len(met.Revisoes) != 0 || len(met.PorModelo) != 0 {
				t.Fatalf("R13 B1 (divergente): Metricas(--modelo %s) deveria ter 0 revisões e PorModelo vazio, veio revisoes=%d por_modelo=%+v",
					modGPTHigh, len(met.Revisoes), met.PorModelo)
			}
		})

		// 1c. Variante: conferência positiva GPT medium + devolvida direta com --modelo Claude sem esforço
		// deve ser RECUSADA (jamais misturar Claude com esforço medium do GPT)!
		t.Run("positiva_modelo_incompativel_recusado", func(t *testing.T) {
			st, _, coord, oID, u, _ := novoStore(t)
			res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-mix",
			})
			if err != nil {
				t.Fatalf("reservar: %v", err)
			}
			c2 := novoContratoRev(oID, u, 2, sha2, modGPTMed, esfMed)
			if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
				ID: res.ID, Geracao: res.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
				Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed},
			}); err != nil {
				t.Fatalf("renovar: %v", err)
			}
			if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
				Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, Pane: &paneP32, SHA: &sha2,
				Resultado: "devolvida", Modelo: &modClaude, CausaRetorno: &causaCod, Achados: &central.AchadosRevisao{Menor: 1},
			}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
				t.Fatalf("R13 B1 variante: devolvida com modelo incompatível (%s) sob conferência positiva (%s) deveria falhar com divergencia_modelo, veio %v",
					modClaude, modGPTMed, err)
			}
		})

		// 1d. Controle positivo: conferência positiva GPT high -> falhou omitindo modelo/esforço
		// resolve identidade conferida e aparece em Metricas(--modelo gpt-high)!
		t.Run("positiva_falhou_atribuida_ao_conferido", func(t *testing.T) {
			st, _, coord, oID, u, _ := novoStore(t)
			res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-pos",
			})
			if err != nil {
				t.Fatalf("reservar: %v", err)
			}
			c2 := novoContratoRev(oID, u, 2, sha2, modGPTHigh, esfHigh)
			if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
				ID: res.ID, Geracao: res.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
				Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPTHigh, Esforco: esfHigh},
			}); err != nil {
				t.Fatalf("renovar: %v", err)
			}
			got, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
				Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, Pane: &paneP32, SHA: &sha2, Resultado: "falhou",
			})
			if err != nil || !got.Criada {
				t.Fatalf("RegistrarRevisao(falhou positiva): got=%+v err=%v", got, err)
			}
			if got.Revisao.Modelo == nil || *got.Revisao.Modelo != modGPTHigh || got.Revisao.Esforco == nil || *got.Revisao.Esforco != esfHigh {
				t.Fatalf("R13 B1 positiva: esperava %s/%s, veio %v/%v", modGPTHigh, esfHigh, got.Revisao.Modelo, got.Revisao.Esforco)
			}
			met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u, Modelo: modGPTHigh})
			if err != nil {
				t.Fatalf("Metricas: %v", err)
			}
			if len(met.Revisoes) != 1 || len(met.PorModelo) != 1 || met.PorModelo[0].Falhas != 1 {
				t.Fatalf("R13 B1 positiva: Metricas(--modelo %s) esperava 1 revisão e 1 falha, veio revisoes=%d por_modelo=%+v",
					modGPTHigh, len(met.Revisoes), met.PorModelo)
			}
		})
	})

	t.Run("S1_consistencia_us_rodada_e_metricas_apos_troca_revisor", func(t *testing.T) {
		prepararR1ER2 := func(t *testing.T, modR2, esfR2 string) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, central.Reserva) {
			t.Helper()
			st, db, coord, oID, u, avancar := novoStore(t)
			// Executor inicial Gemini medium (deve ser preservado em todas as entregas de revisão!).
			if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
				Status: "exec", Pane: &paneP1, Modelo: &modGem, Esforco: &esfMed,
			}); err != nil {
				t.Fatalf("exec inicial: %v", err)
			}
			res1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-s1-r1",
			})
			if err != nil {
				t.Fatalf("reservar R1: %v", err)
			}
			c1 := novoContratoRev(oID, u, 1, sha1, modGPTMed, esfMed)
			if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
				ID: res1.ID, Geracao: res1.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
				Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed},
			}); err != nil {
				t.Fatalf("renovar R1: %v", err)
			}
			if _, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
				Status: "exec", Rodada: &rod1, SHA: &sha1, CausaRetorno: &causaCI,
				Modelo: &modGPTMed, Esforco: &esfMed, ReservaID: &res1.ID, Geracao: &res1.Geracao,
			}); err != nil || !alt {
				t.Fatalf("devolver R1: alt=%v err=%v", alt, err)
			}
			avancar(2 * time.Second)
			if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
				ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida",
				PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao},
			}); err != nil {
				t.Fatalf("liberar R1: %v", err)
			}
			res2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r13-s1-r2",
			})
			if err != nil {
				t.Fatalf("reservar R2: %v", err)
			}
			c2 := novoContratoRev(oID, u, 2, sha2, modR2, esfR2)
			if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
				ID: res2.ID, Geracao: res2.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
				Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modR2, Esforco: esfR2},
			}); err != nil {
				t.Fatalf("renovar R2: %v", err)
			}
			return st, db, coord, oID, u, res2
		}

		// Matriz das 4 combinações em done combinado (nenhum, só modelo, só esforço, ambos) + troca só de esforço.
		casos := []struct {
			nome      string
			modR2     string
			esfR2     string
			passaMod  bool
			passaEsf  bool
			statusDst string
		}{
			{"done_nenhum", modGPTHigh, esfHigh, false, false, "done"},
			{"done_so_modelo", modGPTHigh, esfHigh, true, false, "done"},
			{"done_so_esforco", modGPTHigh, esfHigh, false, true, "done"},
			{"done_ambos", modGPTHigh, esfHigh, true, true, "done"},
			{"done_troca_so_esforco", modGPTMed, esfHigh, false, false, "done"},
			{"exec_nenhum", modGPTHigh, esfHigh, false, false, "exec"},
		}
		for _, tc := range casos {
			t.Run(tc.nome, func(t *testing.T) {
				st, db, coord, _, u, res2 := prepararR1ER2(t, tc.modR2, tc.esfR2)
				mud := central.MudancaStatus{
					Status: tc.statusDst, Rodada: &rod2, SHA: &sha2,
					Achados:   &central.AchadosRevisao{},
					ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
				}
				if tc.statusDst == "exec" {
					mud.CausaRetorno = &causaCI
					mud.Achados = &central.AchadosRevisao{Bloqueante: 1}
				}
				if tc.passaMod {
					m := tc.modR2
					mud.Modelo = &m
				}
				if tc.passaEsf {
					e := tc.esfR2
					mud.Esforco = &e
				}
				uGot, alt, err := st.AtualizarStatus(ctx, &coord, u, mud)
				if err != nil || !alt || uGot.Status != tc.statusDst {
					t.Fatalf("%s: AtualizarStatus falhou: us=%+v alt=%v err=%v", tc.nome, uGot, alt, err)
				}
				if uGot.ModeloRevisor == nil || *uGot.ModeloRevisor != tc.modR2 || uGot.EsforcoRevisor == nil || *uGot.EsforcoRevisor != tc.esfR2 {
					t.Fatalf("%s: US deveria exibir revisor %s/%s, veio %v/%v", tc.nome, tc.modR2, tc.esfR2, uGot.ModeloRevisor, uGot.EsforcoRevisor)
				}
				if uGot.ModeloExecutor == nil || *uGot.ModeloExecutor != modGem || uGot.EsforcoExecutor == nil || *uGot.EsforcoExecutor != esfMed {
					t.Fatalf("%s: executor deveria permanecer %s/%s, veio %v/%v", tc.nome, modGem, esfMed, uGot.ModeloExecutor, uGot.EsforcoExecutor)
				}
				if len(uGot.Revisoes) != 2 || uGot.Revisoes[1].Modelo == nil || *uGot.Revisoes[1].Modelo != tc.modR2 ||
					uGot.Revisoes[1].Esforco == nil || *uGot.Revisoes[1].Esforco != tc.esfR2 {
					t.Fatalf("%s: rodada R2 deveria gravar %s/%s, veio %+v", tc.nome, tc.modR2, tc.esfR2, uGot.Revisoes)
				}
				// Confere projeção no Snapshot, evento us.status e consistência em Metricas.
				snap, err := st.Snapshot(ctx, false)
				if err != nil {
					t.Fatalf("%s: Snapshot: %v", tc.nome, err)
				}
				uSnap := snap.Coordenadores[0].Ondas[0].US[0]
				if uSnap.ModeloRevisor == nil || *uSnap.ModeloRevisor != tc.modR2 || uSnap.EsforcoRevisor == nil || *uSnap.EsforcoRevisor != tc.esfR2 {
					t.Fatalf("%s: Snapshot deveria exibir revisor %s/%s, veio %v/%v", tc.nome, tc.modR2, tc.esfR2, uSnap.ModeloRevisor, uSnap.EsforcoRevisor)
				}
				var detStatus string
				// Desde a R16 a renovação com pane novo já projeta o par conferido na US (e no diário);
				// o último us.status que registra o esforço do revisor tem de trazer o da R2.
				if err := db.QueryRowContext(ctx, `SELECT detalhe FROM evento WHERE tipo = 'us.status' AND jsonb_exists(detalhe::jsonb, 'esforco_revisor') ORDER BY id DESC LIMIT 1`).Scan(&detStatus); err != nil {
					t.Fatalf("%s: ler evento us.status: %v", tc.nome, err)
				}
				if !strings.Contains(detStatus, tc.esfR2) {
					t.Fatalf("%s: evento us.status deveria registrar esforço %s: %s", tc.nome, tc.esfR2, detStatus)
				}
				met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u, Modelo: tc.modR2})
				if err != nil || len(met.Revisoes) == 0 {
					t.Fatalf("%s: Metricas(--modelo %s) deveria incluir a rodada R2: len=%d err=%v", tc.nome, tc.modR2, len(met.Revisoes), err)
				}
				// Repetição integral não deve gravar novo evento.
				var evAntes, evDepois int
				_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM evento`).Scan(&evAntes)
				if _, altRep, err := st.AtualizarStatus(ctx, &coord, u, mud); err != nil || altRep {
					t.Fatalf("%s: repetição idempotente deveria ser no-op: alt=%v err=%v", tc.nome, altRep, err)
				}
				_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM evento`).Scan(&evDepois)
				if evAntes != evDepois {
					t.Fatalf("%s: repetição idempotente gravou eventos (%d -> %d)", tc.nome, evAntes, evDepois)
				}
			})
		}

		// Via direta: RegistrarRevisao aprovada na R2 omitindo campos atualiza projeção do revisor na US/Snapshot!
		t.Run("direta_aprovada_sincroniza_us", func(t *testing.T) {
			st, _, coord, _, u, res2 := prepararR1ER2(t, modGPTHigh, esfHigh)
			rev, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
				Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
				SHA: &sha2, Resultado: "aprovada", Achados: &central.AchadosRevisao{},
			})
			if err != nil || !rev.Criada {
				t.Fatalf("RegistrarRevisao direta: rev=%+v err=%v", rev, err)
			}
			snap, err := st.Snapshot(ctx, false)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			uSnap := snap.Coordenadores[0].Ondas[0].US[0]
			if uSnap.ModeloRevisor == nil || *uSnap.ModeloRevisor != modGPTHigh || uSnap.EsforcoRevisor == nil || *uSnap.EsforcoRevisor != esfHigh {
				t.Fatalf("direta_aprovada: Snapshot deveria exibir revisor %s/%s, veio %v/%v",
					modGPTHigh, esfHigh, uSnap.ModeloRevisor, uSnap.EsforcoRevisor)
			}
			if uSnap.ModeloExecutor == nil || *uSnap.ModeloExecutor != modGem {
				t.Fatalf("direta_aprovada: executor deveria permanecer %s, veio %v", modGem, uSnap.ModeloExecutor)
			}
			// Correção histórica em R1 NÃO deve sobrescrever o revisor atual (R2) da US.
			if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
				Rodada: 1, SHA: &sha1, Resultado: "devolvida", CausaRetorno: &causaCI,
				Achados: &central.AchadosRevisao{Bloqueante: 1, Menor: 1}, CorrigirHistorico: true,
			}); err != nil {
				t.Fatalf("corrigir histórico R1: %v", err)
			}
			snapPos, err := st.Snapshot(ctx, false)
			if err != nil {
				t.Fatalf("Snapshot pós-histórico: %v", err)
			}
			uPos := snapPos.Coordenadores[0].Ondas[0].US[0]
			if uPos.ModeloRevisor == nil || *uPos.ModeloRevisor != modGPTHigh || uPos.EsforcoRevisor == nil || *uPos.EsforcoRevisor != esfHigh {
				t.Fatalf("correção histórica de R1 não deveria sobrescrever revisor R2 (%s/%s), veio %v/%v",
					modGPTHigh, esfHigh, uPos.ModeloRevisor, uPos.EsforcoRevisor)
			}
		})
	})
}

func TestAchadosR14OrigemCamposEsforcoEProjecaoRevisor(t *testing.T) {
	ctx := context.Background()
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	famExec := "gemini"
	papelRev := "revisao"
	statusRev := "rev"
	paneP1 := "w1:p1"
	paneP31 := "w1:p31"
	paneP32 := "w1:p32"
	modGem := "gemini-4-neon-medium"
	modGPTMed := "gpt-6.3-astra-medium"
	modGPTHigh := "gpt-6.3-astra-high"
	esfMed := "medium"
	esfHigh := "high"
	esfLow := "low"
	rod1 := 1
	rod2 := 2
	causaCI := "ci"

	novoStore := func(t *testing.T) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, func(time.Duration)) {
		t.Helper()
		dsn := pgteste.Novo(t)
		st, err := central.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		agora := time.Date(2026, 12, 14, 20, 15, 0, 0, time.UTC)
		st.Now = func() time.Time { return agora }
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r14", Pane: "w1:p0", Projeto: "orq"})
		if err != nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		u := refs.US{Projeto: "orq", Ref: 170}
		o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
			Nome: "onda-r14", Titulo: "R14", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
		})
		if err != nil {
			t.Fatalf("CriarOnda: %v", err)
		}
		return st, db, coord, o.ID, u, func(d time.Duration) { agora = agora.Add(d) }
	}

	novoContratoRev := func(ondaID int64, u refs.US, rod int, sha, mod, esf string) central.ContratoDespacho {
		c := contratoImplementacaoValido()
		c.Onda = fmt.Sprint(ondaID)
		c.US = u.Chave()
		c.Papel = "revisao"
		c.Rodada = rod
		c.SHA = sha
		c.ExecutorFamilia = &famExec
		c.Escolhido = &central.ModeloContrato{
			Alias: "revisor-padrao", Harness: "codex", Modelo: mod, Esforco: esf, Familia: "gpt",
		}
		return c
	}

	prepararR1DevolvidaER2 := func(t *testing.T, esfContrato, esfObservado string) (*central.Store, *sql.DB, central.Coordenador, int64, refs.US, central.Reserva) {
		t.Helper()
		st, db, coord, oID, u, avancar := novoStore(t)
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Pane: &paneP1, Modelo: &modGem, Esforco: &esfMed,
		}); err != nil {
			t.Fatalf("exec inicial: %v", err)
		}
		res1, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-r1",
		})
		if err != nil {
			t.Fatalf("reservar R1: %v", err)
		}
		c1 := novoContratoRev(oID, u, 1, sha1, modGPTMed, esfMed)
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res1.ID, Geracao: res1.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed},
		}); err != nil {
			t.Fatalf("renovar R1: %v", err)
		}
		if _, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Rodada: &rod1, SHA: &sha1, CausaRetorno: &causaCI,
			Modelo: &modGPTMed, Esforco: &esfMed, ReservaID: &res1.ID, Geracao: &res1.Geracao,
		}); err != nil || !alt {
			t.Fatalf("devolver R1: alt=%v err=%v", alt, err)
		}
		avancar(2 * time.Second)
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao},
		}); err != nil {
			t.Fatalf("liberar R1: %v", err)
		}
		res2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-r2",
		})
		if err != nil {
			t.Fatalf("reservar R2: %v", err)
		}
		c2 := novoContratoRev(oID, u, 2, sha2, modGPTHigh, esfContrato)
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res2.ID, Geracao: res2.Geracao, PaneID: &paneP32, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod2,
			Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: paneP32, Harness: "codex", Modelo: modGPTHigh, Esforco: esfObservado},
		}); err != nil {
			t.Fatalf("renovar R2: %v", err)
		}
		return st, db, coord, oID, u, res2
	}

	strVal := func(p *string) string {
		if p == nil {
			return "<nil>"
		}
		return *p
	}

	t.Run("B1_matriz_esforco_contrato_observado_declarado", func(t *testing.T) {
		casos := []struct {
			nome        string
			esfContrato string
			esfObs      string
			esfDecl     *string
			direta      bool
			statusDst   string
			esfEsperado string // "" significa nil
		}{
			{"comb_done_sem_contrato_obs_high_decl_high", "", esfHigh, &esfHigh, false, "done", esfHigh},
			{"comb_done_sem_contrato_obs_high_decl_nil", "", esfHigh, nil, false, "done", esfHigh},
			{"dir_aprov_sem_contrato_obs_high_decl_nil", "", esfHigh, nil, true, "aprovada", esfHigh},
			{"comb_done_sem_contrato_obs_nil_decl_high", "", "", &esfHigh, false, "done", esfHigh},
			{"comb_done_sem_contrato_obs_nil_decl_nil", "", "", nil, false, "done", ""},
			{"comb_exec_sem_contrato_obs_high_decl_nil", "", esfHigh, nil, false, "exec", esfHigh},
			{"comb_exec_sem_contrato_obs_nil_decl_nil", "", "", nil, false, "exec", ""},
			{"dir_dev_sem_contrato_obs_nil_decl_nil", "", "", nil, true, "devolvida", ""},
		}
		for _, tc := range casos {
			t.Run(tc.nome, func(t *testing.T) {
				st, _, coord, _, u, res2 := prepararR1DevolvidaER2(t, tc.esfContrato, tc.esfObs)
				if tc.direta {
					nr := central.NovaRevisao{
						Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
						SHA: &sha2, Resultado: tc.statusDst, Esforco: tc.esfDecl, Achados: &central.AchadosRevisao{},
					}
					if tc.statusDst == "devolvida" {
						nr.CausaRetorno = &causaCI
						nr.Achados = &central.AchadosRevisao{Bloqueante: 1}
					}
					got, err := st.RegistrarRevisao(ctx, &coord, u, nr)
					if err != nil || !got.Criada {
						t.Fatalf("%s: RegistrarRevisao falhou: got=%+v err=%v", tc.nome, got, err)
					}
				} else {
					mud := central.MudancaStatus{
						Status: tc.statusDst, Rodada: &rod2, SHA: &sha2, Esforco: tc.esfDecl,
						Achados: &central.AchadosRevisao{}, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
					}
					if tc.statusDst == "exec" {
						mud.CausaRetorno = &causaCI
						mud.Achados = &central.AchadosRevisao{Bloqueante: 1}
					}
					if _, alt, err := st.AtualizarStatus(ctx, &coord, u, mud); err != nil || !alt {
						t.Fatalf("%s: AtualizarStatus falhou: alt=%v err=%v", tc.nome, alt, err)
					}
				}
				// Compara US/Snapshot, rodada R2 e PorModelo!
				snap, err := st.Snapshot(ctx, false)
				if err != nil {
					t.Fatalf("%s: Snapshot: %v", tc.nome, err)
				}
				uSnap := snap.Coordenadores[0].Ondas[0].US[0]
				if uSnap.ModeloRevisor == nil || *uSnap.ModeloRevisor != modGPTHigh {
					t.Fatalf("%s: Snapshot ModeloRevisor esperava %s, veio %s", tc.nome, modGPTHigh, strVal(uSnap.ModeloRevisor))
				}
				if tc.esfEsperado == "" {
					if uSnap.EsforcoRevisor != nil {
						t.Fatalf("%s: Snapshot EsforcoRevisor esperava <nil>, veio %s", tc.nome, strVal(uSnap.EsforcoRevisor))
					}
				} else if uSnap.EsforcoRevisor == nil || *uSnap.EsforcoRevisor != tc.esfEsperado {
					t.Fatalf("%s: Snapshot EsforcoRevisor esperava %s, veio %s", tc.nome, tc.esfEsperado, strVal(uSnap.EsforcoRevisor))
				}
				if uSnap.ModeloExecutor == nil || *uSnap.ModeloExecutor != modGem {
					t.Fatalf("%s: Executor deveria permanecer %s, veio %s", tc.nome, modGem, strVal(uSnap.ModeloExecutor))
				}
				met, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{US: &u, Modelo: modGPTHigh})
				if err != nil || len(met.Revisoes) != 1 || len(met.PorModelo) != 1 {
					t.Fatalf("%s: Metricas esperava 1 revisão e 1 PorModelo, veio rev=%d pm=%+v err=%v", tc.nome, len(met.Revisoes), met.PorModelo, err)
				}
				if tc.esfEsperado == "" {
					if met.Revisoes[0].Esforco != nil || met.PorModelo[0].Esforco != nil {
						t.Fatalf("%s: rodada/PorModelo esperava esforco <nil>, veio rev=%s pm=%s", tc.nome, strVal(met.Revisoes[0].Esforco), strVal(met.PorModelo[0].Esforco))
					}
				} else if met.Revisoes[0].Esforco == nil || *met.Revisoes[0].Esforco != tc.esfEsperado ||
					met.PorModelo[0].Esforco == nil || *met.PorModelo[0].Esforco != tc.esfEsperado {
					t.Fatalf("%s: rodada/PorModelo esperava esforco %s, veio rev=%s pm=%s", tc.nome, tc.esfEsperado, strVal(met.Revisoes[0].Esforco), strVal(met.PorModelo[0].Esforco))
				}
			})
		}

		// Divergência real contra esforço observado quando contrato omite esforço:
		t.Run("divergencia_contra_esforco_observado", func(t *testing.T) {
			st, _, coord, _, u, res2 := prepararR1DevolvidaER2(t, "", esfHigh)
			if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
				Status: "done", Rodada: &rod2, SHA: &sha2, Esforco: &esfLow,
				Achados: &central.AchadosRevisao{}, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: &paneP32,
			}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
				t.Fatalf("esforço declarado low divergente do observado high deveria falhar com divergencia_modelo, veio %v", err)
			}
		})
	})

	t.Run("S1_sem_mistura_em_falha_sem_conferencia_e_conferencia_sem_pane", func(t *testing.T) {
		// 1. Após R1 (gpt-medium/medium), R2 validada sem conferência + falhou com --modelo gpt-high (sem esforço):
		// US/Snapshot NÃO pode misturar gpt-high com medium da R1!
		st, _, coord, oID, u, avancar := novoStore(t)
		res1, _ := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-s1-r1",
		})
		c1 := novoContratoRev(oID, u, 1, sha1, modGPTMed, esfMed)
		_, _ = st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
			ID: res1.ID, Geracao: res1.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed},
		})
		_, _, _ = st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
			Status: "exec", Rodada: &rod1, SHA: &sha1, CausaRetorno: &causaCI,
			Modelo: &modGPTMed, Esforco: &esfMed, ReservaID: &res1.ID, Geracao: &res1.Geracao,
		})
		avancar(2 * time.Second)
		_, _ = st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao},
		})
		res2, _ := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: oID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-s1-r2",
		})
		c2 := novoContratoRev(oID, u, 2, sha2, modGPTHigh, esfHigh)
		if _, err := st.RegistrarDespacho(ctx, &coord, res2.ID, c2, central.AlvoDespacho{
			Onda: fmt.Sprint(oID), Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 2, SHA: sha2,
		}); err != nil {
			t.Fatalf("RegistrarDespacho R2: %v", err)
		}
		got, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{
			Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, SHA: &sha2,
			Resultado: "falhou", Modelo: &modGPTHigh,
		})
		if err != nil || !got.Criada {
			t.Fatalf("falhou sem conferência com modelo explícito: got=%+v err=%v", got, err)
		}
		snap, err := st.Snapshot(ctx, false)
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		uSnap := snap.Coordenadores[0].Ondas[0].US[0]
		if strVal(uSnap.ModeloRevisor) != modGPTHigh || uSnap.EsforcoRevisor != nil {
			t.Fatalf("S1 mistura: Snapshot esperava (%s, <nil>), veio (%s, %s)",
				modGPTHigh, strVal(uSnap.ModeloRevisor), strVal(uSnap.EsforcoRevisor))
		}

		// 2. Variante inversa: falhou sem conferência com apenas --esforco high -> Snapshot (<nil>, high), sem misturar modGPTMed!
		st2, _, coord2, oID2, u2, av2 := novoStore(t)
		res1b, _ := st2.ReservarCapacidade(ctx, &coord2, central.PedidoReserva{
			OndaID: oID2, US: &u2, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-s1b-r1",
		})
		c1b := novoContratoRev(oID2, u2, 1, sha1, modGPTMed, esfMed)
		_, _ = st2.RenovarReserva(ctx, &coord2, central.PedidoRenovacao{
			ID: res1b.ID, Geracao: res1b.Geracao, PaneID: &paneP31, StatusUS: &statusRev, Papel: &papelRev, Rodada: &rod1,
			Contrato: &c1b, Observado: &central.IdentidadeObservada{PaneID: paneP31, Harness: "codex", Modelo: modGPTMed, Esforco: esfMed},
		})
		_, _, _ = st2.AtualizarStatus(ctx, &coord2, u2, central.MudancaStatus{
			Status: "exec", Rodada: &rod1, SHA: &sha1, CausaRetorno: &causaCI,
			Modelo: &modGPTMed, Esforco: &esfMed, ReservaID: &res1b.ID, Geracao: &res1b.Geracao,
		})
		av2(2 * time.Second)
		_, _ = st2.LiberarReserva(ctx, &coord2, central.PedidoLiberacao{
			ID: res1b.ID, Geracao: res1b.Geracao, Motivo: "devolvida",
			PaneVerificado: &central.PaneVerificado{PaneID: paneP31, Status: "done", VerificadoEm: st2.Now().Format(time.RFC3339Nano), Geracao: res1b.Geracao},
		})
		res2b, _ := st2.ReservarCapacidade(ctx, &coord2, central.PedidoReserva{
			OndaID: oID2, US: &u2, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-s1b-r2",
		})
		c2b := novoContratoRev(oID2, u2, 2, sha2, modGPTHigh, esfHigh)
		_, _ = st2.RegistrarDespacho(ctx, &coord2, res2b.ID, c2b, central.AlvoDespacho{
			Onda: fmt.Sprint(oID2), Projeto: u2.Projeto, US: u2.Chave(), Papel: "revisao", Rodada: 2, SHA: sha2,
		})
		if _, err := st2.RegistrarRevisao(ctx, &coord2, u2, central.NovaRevisao{
			Rodada: 2, ReservaID: &res2b.ID, Geracao: &res2b.Geracao, SHA: &sha2,
			Resultado: "falhou", Esforco: &esfHigh,
		}); err != nil {
			t.Fatalf("falhou sem conferência só com esforço: %v", err)
		}
		snap2, _ := st2.Snapshot(ctx, false)
		uSnap2 := snap2.Coordenadores[0].Ondas[0].US[0]
		if uSnap2.ModeloRevisor != nil || strVal(uSnap2.EsforcoRevisor) != esfHigh {
			t.Fatalf("S1 variante inversa: Snapshot esperava (<nil>, %s), veio (%s, %s)",
				esfHigh, strVal(uSnap2.ModeloRevisor), strVal(uSnap2.EsforcoRevisor))
		}

		// 3. Conferência sem pane + exec combinado omitindo modelo/esforço: US NÃO projeta identidade prevista enquanto rodada fica nula!
		st3, _, coord3, oID3, u3, _ := novoStore(t)
		res3, _ := st3.ReservarCapacidade(ctx, &coord3, central.PedidoReserva{
			OndaID: oID3, US: &u3, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r14-s1c",
		})
		c3 := novoContratoRev(oID3, u3, 2, sha2, modGPTHigh, esfHigh)
		if _, err := st3.RegistrarConferenciaDespacho(ctx, &coord3, res3.ID, c3, central.IdentidadeObservada{
			Harness: "codex", Modelo: modGPTHigh, Esforco: esfHigh, // sem PaneID!
		}); err != nil {
			t.Fatalf("conferência sem pane: %v", err)
		}
		u3Got, alt3, err := st3.AtualizarStatus(ctx, &coord3, u3, central.MudancaStatus{
			Status: "exec", Rodada: &rod2, SHA: &sha2, CausaRetorno: &causaCI,
			Achados: &central.AchadosRevisao{Bloqueante: 1}, ReservaID: &res3.ID, Geracao: &res3.Geracao,
		})
		if err != nil || !alt3 {
			t.Fatalf("exec combinado sem pane: alt=%v err=%v", alt3, err)
		}
		if u3Got.ModeloRevisor != nil || u3Got.EsforcoRevisor != nil {
			t.Fatalf("S1 conferência sem pane: US não deveria projetar identidade (%s/%s) enquanto rodada está sem modelo",
				strVal(u3Got.ModeloRevisor), strVal(u3Got.EsforcoRevisor))
		}
		if len(u3Got.Revisoes) != 1 || u3Got.Revisoes[0].Modelo != nil || u3Got.Revisoes[0].Esforco != nil {
			t.Fatalf("S1 conferência sem pane: rodada deveria estar sem modelo/esforço, veio %+v", u3Got.Revisoes)
		}
	})
}
