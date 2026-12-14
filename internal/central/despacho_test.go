package central_test

import (
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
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
	if !res.Valido || res.Modelo != "gemini-4-neon-medium" || res.Familia != "gemini" {
		t.Fatalf("resultado inesperado: %+v", res)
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
		Familia: "gpt",
	}
	if _, err := central.ValidarContratoDespacho(cIndep, central.AlvoDespacho{Papel: "revisao"}); err != nil {
		t.Fatalf("revisor independente deveria ser aceito: %v", err)
	}

	// Exceção humana explícita -> permite mesma família.
	cExcecao := c
	cExcecao.EscopoAutorizacao = &central.EscopoAutorizacao{Escopo: "mr-pronta", ExcecaoFamilia: true}
	if _, err := central.ValidarContratoDespacho(cExcecao, central.AlvoDespacho{}); err != nil {
		t.Fatalf("exceção humana explícita deveria permitir revisão: %v", err)
	}
}

func TestConferirModeloObservado(t *testing.T) {
	c := contratoImplementacaoValido()

	// Modelo e harness corretos.
	res, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "pane-1",
		Harness: "agy",
		Modelo:  "gemini-4-neon-medium",
	})
	if err != nil {
		t.Fatalf("conferência válida falhou: %v", err)
	}
	if !res.Conferido || res.Divergencia || res.ObservadoFamilia != "gemini" {
		t.Fatalf("resultado inesperado: %+v", res)
	}

	// Modelo real diferente (ex.: fallback silencioso).
	resDiv, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		PaneID:  "pane-1",
		Harness: "agy",
		Modelo:  "claude-sonnet-4",
	})
	if output.AsError(err).Code != "divergencia_modelo" || !resDiv.Divergencia {
		t.Fatalf("esperava divergencia_modelo, veio res=%+v err=%v", resDiv, err)
	}

	// Harness diferente.
	if _, err := central.ConferirModeloObservado(c, central.IdentidadeObservada{
		Harness: "codex",
		Modelo:  "gemini-4-neon-medium",
	}); output.AsError(err).Code != "divergencia_modelo" {
		t.Fatalf("esperava divergencia_modelo para harness distinto, veio %v", err)
	}
}
