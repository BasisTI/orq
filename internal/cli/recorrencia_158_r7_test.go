package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// TestCLIR7P8TrocaDivergenteERecuperacao exercita pela fronteira real da CLI (e servidor HTTP
// autenticado) os cenários TestQADivergente e TestQAEsperadoBloqueado antes e depois da
// reconciliação positiva do despacho, confirmando preservação do estado/contagem e zero
// pendências humanas criadas pela recorrência técnica.
func TestCLIR7P8TrocaDivergenteERecuperacao(t *testing.T) {
	env := ambiente(t)
	dir := t.TempDir()
	const pr = "https://github.com/BasisTI/orq/pull/607"

	ok(t, env, "coord", "registrar", "qa", "--projeto", "orq", "--pane", "w1:p0")
	var o central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "onda", "criar", "r7", "--nome", "r7", "--ate", "mr-pronta", "--us", "175")), &o); err != nil {
		t.Fatalf("onda: %v", err)
	}
	onda := fmt.Sprint(o.ID)

	contrato := func(rodada int, alias, harness, modelo, familia string) central.ContratoDespacho {
		return central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc123",
			Status: "selecionado", Acao: "selecionar", Onda: onda, Projeto: "orq", US: "orq/175",
			Papel: "implementacao", Rodada: rodada,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: alias, Harness: harness, Modelo: modelo, Familia: familia},
		}
	}

	cR3 := escreverContratoTemp(t, dir, "r3.json", contrato(3, "claude-impl", "claude", "claude-sonnet-4", "claude"))
	cR4 := escreverContratoTemp(t, dir, "r4.json", contrato(4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini"))

	// R3: reserva + despacho Claude + 3 achados + redesenho técnico.
	ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r7-c1")
	ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR3, "--reserva", "1")
	for r := 1; r <= 3; r++ {
		ok(t, env, "--coord", "qa", "us", "achado", "175", "--rodada", fmt.Sprint(r), "--pr", pr,
			"--classe", "cls_cli", "--severidade", "bloqueante", "--variante", fmt.Sprintf("v%d", r), "--natureza", "tecnica")
	}
	ok(t, env, "--coord", "qa", "us", "classe-redesenho", "175", "--rodada", "3", "--pr", pr,
		"--classe", "cls_cli", "--causa", "c", "--regra", "r", "--mudanca", "m", "--evidencias", "e",
		"--controles-validos", "v", "--controles-invalidos", "i", "--regressoes", "reg",
		"--executor-modelo", "claude-sonnet-4", "--executor-familia", "claude",
		"--revisor-modelo", "gpt-6.3-astra", "--revisor-familia", "gpt")

	// R4: recorrência persiste, libera R3, cria reserva R4 Gemini e registra conferência DIVERGENTE.
	ok(t, env, "--coord", "qa", "us", "achado", "175", "--rodada", "4", "--pr", pr,
		"--classe", "cls_cli", "--severidade", "bloqueante", "--variante", "v4", "--natureza", "tecnica")
	ok(t, env, "--coord", "qa", "reserva", "liberar", "1", "--geracao", "1", "--motivo", "troca", "--pane", "w1:p9", "--pane-status", "done")
	ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r7-c2")
	ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR4, "--reserva", "2")

	// Conferência divergente (gemini-3-pro) devolve saída 4 (divergencia_modelo).
	rDiv := rodar(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR4, "--reserva", "2",
		"--pane", "w1:p10", "--harness", "agy", "--modelo", "gemini-3-pro", "--familia", "gemini")
	if rDiv.code != output.ExitConflict || !strings.Contains(rDiv.out+rDiv.err, "divergencia_modelo") {
		t.Fatalf("esperava saída 4 divergencia_modelo na conferência, veio code=%d out=%s err=%s", rDiv.code, rDiv.out, rDiv.err)
	}

	// TestQADivergente via CLI: observado gemini-3-pro recusado com saída 4 divergencia_modelo.
	rObs := rodar(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
		"--classe", "cls_cli", "--modo", "troca_executor",
		"--novo-executor-modelo", "gemini-3-pro", "--novo-executor-familia", "gemini",
		"--revisor-familia", "gpt", "--familia-delta", "claude",
		"--responsavel", "qa", "--proxima-acao", "trocar")
	if rObs.code != output.ExitConflict || !strings.Contains(rObs.out+rObs.err, "divergencia_modelo") {
		t.Fatalf("TestQADivergente CLI: esperava saída 4 divergencia_modelo, veio code=%d out=%s err=%s", rObs.code, rObs.out, rObs.err)
	}

	// TestQAEsperadoBloqueado via CLI: esperado gemini-4-neon-medium também recusado com saída 4 divergencia_modelo.
	rEsp := rodar(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
		"--classe", "cls_cli", "--modo", "troca_executor",
		"--novo-executor-modelo", "gemini-4-neon-medium", "--novo-executor-familia", "gemini",
		"--revisor-familia", "gpt", "--familia-delta", "claude",
		"--responsavel", "qa", "--proxima-acao", "trocar")
	if rEsp.code != output.ExitConflict || !strings.Contains(rEsp.out+rEsp.err, "divergencia_modelo") {
		t.Fatalf("TestQAEsperadoBloqueado CLI: esperava saída 4 divergencia_modelo, veio code=%d out=%s err=%s", rEsp.code, rEsp.out, rEsp.err)
	}

	// Consulta persistida via CLI confirma estagio=analise_pendente e tentativas_pos_redesenho=0.
	var relAntes central.RelatorioRecorrencia
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "us", "recorrencia", "175", "--pr", pr)), &relAntes); err != nil {
		t.Fatalf("recorrencia antes: %v", err)
	}
	if len(relAntes.Decisoes) != 1 || relAntes.Decisoes[0].Estagio != central.EstagioAnalisePendente || relAntes.Decisoes[0].TentativasPosRedesenho != 0 {
		t.Fatalf("CLI antes da reconciliação deveria preservar analise_pendente/0: %+v", relAntes.Decisoes)
	}

	// Reconciliação positiva via CLI -> troca_executor legítima passa uma vez!
	ok(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR4, "--reserva", "2",
		"--pane", "w1:p10", "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--familia", "gemini")
	ok(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
		"--classe", "cls_cli", "--modo", "troca_executor",
		"--novo-executor-modelo", "gemini-4-neon-medium", "--novo-executor-familia", "gemini",
		"--revisor-familia", "gpt", "--familia-delta", "claude",
		"--responsavel", "qa", "--proxima-acao", "trocar")

	var relDepois central.RelatorioRecorrencia
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "us", "recorrencia", "175", "--pr", pr)), &relDepois); err != nil {
		t.Fatalf("recorrencia depois: %v", err)
	}
	if len(relDepois.Decisoes) != 1 || relDepois.Decisoes[0].Estagio != central.EstagioTrocaExecutor || relDepois.Decisoes[0].TentativasPosRedesenho != 1 {
		t.Fatalf("CLI depois da reconciliação deveria gravar troca_executor/1: %+v", relDepois.Decisoes)
	}
}
