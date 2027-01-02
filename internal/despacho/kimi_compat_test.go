package despacho

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

const tomlKimiCompat = `
[aliases.exec-deepseek]
harness = "open-code"
modelo = "opencode-go/deepseek-v4.1-flash"
esforco = "low"
familia = "deepseek"

[aliases.rev-kimi]
harness = "open-code"
modelo = "opencode-go/kimi-k3.2-flash"
esforco = "low"
familia = "kimi"

[aliases.rev-kimi-legado]
harness = "open-code"
modelo = "moonshotai/kimi-k2.5"
esforco = "low"
familia = "kimi-k3"

[matriz.implementacao.media.medio]
alias = "exec-deepseek"
fallback = ["exec-deepseek"]

[matriz.revisao.media.medio]
alias = "rev-kimi"
fallback = ["rev-kimi-legado"]
`

func TestRegressaoKimiK3SeletorECentral(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "orquestrador.toml")
	if err := os.WriteFile(cfg, []byte(tomlKimiCompat), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sha := "1e23dd94378fbf614f94fcbddf56248f537972ed"
	seletor := ExecSeletor{}

	// 1. Fluxo real: seletor escolhe rev-kimi (familia="kimi", modelo="opencode-go/kimi-k3.2-flash")
	// para revisar execução DeepSeek; a Central deve aceitar validação e conferência de observação.
	contrato, _, err := seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:        cfg,
		Papel:             "revisao",
		Complexidade:      "media",
		Risco:             "medio",
		Onda:              "539",
		Projeto:           "orq",
		US:                "orq/198",
		Base:              "main",
		Rodada:            1,
		SHA:               sha,
		EscopoAutorizacao: "mr-pronta",
		EscolhaAvulsa:     "rev-kimi",
		ExecutorFamilias:  []string{"deepseek"},
		ExecutorModelos:   []string{"opencode-go/deepseek-v4.1-flash"},
		SomenteLeitura:    true,
	})
	if err != nil {
		t.Fatalf("ExecSeletor.Selecionar (deepseek -> rev-kimi) falhou: %v", err)
	}
	if contrato.Escolhido == nil || contrato.Escolhido.Familia != "kimi" || contrato.Escolhido.Modelo != "opencode-go/kimi-k3.2-flash" {
		t.Fatalf("escolhido inesperado: %+v", contrato.Escolhido)
	}

	// 1b. Retrocompatibilidade: alias legado com familia="kimi-k3" no TOML é aceito e emitido como "kimi".
	contratoLegado, _, err := seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:        cfg,
		Papel:             "revisao",
		Complexidade:      "media",
		Risco:             "medio",
		Onda:              "539",
		Projeto:           "orq",
		US:                "orq/198",
		Base:              "main",
		Rodada:            1,
		SHA:               sha,
		EscopoAutorizacao: "mr-pronta",
		EscolhaAvulsa:     "rev-kimi-legado",
		ExecutorFamilias:  []string{"deepseek"},
		SomenteLeitura:    true,
	})
	if err != nil {
		t.Fatalf("ExecSeletor.Selecionar (deepseek -> rev-kimi-legado) falhou: %v", err)
	}
	if contratoLegado.Escolhido == nil || contratoLegado.Escolhido.Familia != "kimi" || contratoLegado.Escolhido.Modelo != "moonshotai/kimi-k2.5" {
		t.Fatalf("escolhido legado inesperado: %+v", contratoLegado.Escolhido)
	}

	val, err := central.ValidarContratoDespacho(contrato, central.AlvoDespacho{
		Onda:    "539",
		Projeto: "orq",
		US:      "orq/198",
		Papel:   "revisao",
		Rodada:  1,
		SHA:     sha,
		AteOnda: "mr-pronta",
	})
	if err != nil || !val.Valido {
		t.Fatalf("ValidarContratoDespacho deveria aceitar rev-kimi: val=%+v err=%v", val, err)
	}

	for _, famObs := range []string{"", "kimi", "kimi-k3"} {
		res, cerr := central.ConferirModeloObservado(contrato, central.IdentidadeObservada{
			PaneID:  "wA:p2",
			Harness: "open-code",
			Modelo:  "opencode-go/kimi-k3.2-flash",
			Esforco: "low",
			Familia: famObs,
		})
		if cerr != nil || res.Divergencia {
			t.Errorf("ConferirModeloObservado(famObs=%q) deveria aceitar: res=%+v err=%v", famObs, res, cerr)
		}
	}

	if _, cerr := central.ConferirModeloObservado(contrato, central.IdentidadeObservada{
		PaneID:  "wA:p2",
		Harness: "open-code",
		Modelo:  "opencode-go/kimi-k3.2-flash",
		Esforco: "low",
		Familia: "deepseek",
	}); output.AsError(cerr).Code != "divergencia_modelo" {
		t.Errorf("famObs=deepseek deveria falhar com divergencia_modelo, veio: %v", cerr)
	}

	// 2. Seletor recusa rev-kimi quando o executor é "kimi" (chave da Central/worker) ou "kimi-k3".
	for _, execFam := range []string{"kimi", "kimi-k3"} {
		_, _, serr := seletor.Selecionar(ctx, PedidoSeletor{
			ConfigPath:        cfg,
			Papel:             "revisao",
			Complexidade:      "media",
			Risco:             "medio",
			Onda:              "539",
			Projeto:           "orq",
			US:                "orq/198",
			Base:              "main",
			Rodada:            1,
			SHA:               sha,
			EscopoAutorizacao: "mr-pronta",
			EscolhaAvulsa:     "rev-kimi",
			ExecutorFamilias:  []string{execFam},
			SomenteLeitura:    true,
		})
		if serr == nil {
			t.Errorf("ExecSeletor deveria recusar rev-kimi quando executor_familia=%q", execFam)
		}
	}

	// 3. Central recusa separação de famílias entre todas as combinações de kimi / kimi-k3 sem exceção.
	for _, par := range []struct {
		execFam, revFam string
	}{
		{"kimi", "kimi-k3"},
		{"kimi-k3", "kimi"},
		{"kimi-k3", "kimi-k3"},
		{"kimi", "kimi"},
	} {
		c := contrato
		ef := par.execFam
		c.ExecutorFamilia = &ef
		c.ExecutorFamilias = []string{par.execFam}
		esc := *contrato.Escolhido
		esc.Familia = par.revFam
		c.Escolhido = &esc

		if _, verr := central.ValidarContratoDespacho(c, central.AlvoDespacho{}); output.AsError(verr).Code != "violacao_separacao_familias" {
			t.Errorf("ValidarContratoDespacho(exec=%q, rev=%q) deveria retornar violacao_separacao_familias, veio: %v", par.execFam, par.revFam, verr)
		}
	}

	// 4. Equivalência glm / chatglm na validação e separação de famílias.
	cGLM := contrato
	efDeep := "deepseek"
	cGLM.ExecutorFamilia = &efDeep
	cGLM.ExecutorFamilias = []string{"deepseek"}
	escGLM := *contrato.Escolhido
	escGLM.Modelo = "openrouter/zhipu/chatglm-4"
	escGLM.Familia = "glm"
	cGLM.Escolhido = &escGLM
	if _, verr := central.ValidarContratoDespacho(cGLM, central.AlvoDespacho{}); verr != nil {
		t.Errorf("ValidarContratoDespacho deveria aceitar chatglm-4 com familia glm: %v", verr)
	}
	efChatGLM := "chatglm"
	cGLM.ExecutorFamilia = &efChatGLM
	cGLM.ExecutorFamilias = []string{"chatglm"}
	if _, verr := central.ValidarContratoDespacho(cGLM, central.AlvoDespacho{}); output.AsError(verr).Code != "violacao_separacao_familias" {
		t.Errorf("ValidarContratoDespacho(exec=chatglm, rev=glm) deveria retornar violacao_separacao_familias, veio: %v", verr)
	}
}
