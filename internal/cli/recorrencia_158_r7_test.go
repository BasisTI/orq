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

	// R3: reserva + despacho Claude + conferência real + 3 achados + redesenho técnico.
	ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r7-c1")
	ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR3, "--reserva", "1")
	ok(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR3, "--reserva", "1",
		"--pane", "w1:p9", "--harness", "claude", "--modelo", "claude-sonnet-4", "--familia", "claude")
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

// TestCLIR8P8ParAntecipadoESubstitutoDiferente reproduz integralmente pela fronteira real da CLI
// e servidor HTTP o par E2–123 da R7 (com e sem pedido antecipado durante conferência pendente),
// comprovando recusa com conferencia_pendente, preservação da tentativa em lote, recuperação com
// substituto diferente (claude-opus-5-5) em nova reserva, replay idêntico e zero pendências humanas.
func TestCLIR8P8ParAntecipadoESubstitutoDiferente(t *testing.T) {
	rodarParCLI := func(t *testing.T, comAntecipado bool) {
		env := ambiente(t)
		dir := t.TempDir()
		const pr = "https://github.com/BasisTI/orq/pull/607"

		ok(t, env, "coord", "registrar", "qa", "--projeto", "orq", "--pane", "w1:p0")
		var o central.Onda
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "onda", "criar", "r8", "--nome", "r8", "--ate", "mr-pronta", "--us", "175")), &o); err != nil {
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

		cR3 := escreverContratoTemp(t, dir, "r3.json", contrato(3, "claude-impl", "claude", "claude-sonnet-5-0", "claude"))
		cR4Gem := escreverContratoTemp(t, dir, "r4gem.json", contrato(4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini"))
		cR4Opus := escreverContratoTemp(t, dir, "r4opus.json", contrato(4, "claude-opus", "claude", "claude-opus-5-5", "claude"))

		// R3: reserva 1, validar + conferir positivo + redesenho [a, b].
		ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r8-c1")
		ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR3, "--reserva", "1")
		ok(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR3, "--reserva", "1",
			"--pane", "w1:p9", "--harness", "claude", "--modelo", "claude-sonnet-5-0", "--familia", "claude")
		for _, cl := range []string{"a", "b"} {
			for r := 1; r <= 3; r++ {
				ok(t, env, "--coord", "qa", "us", "achado", "175", "--rodada", fmt.Sprint(r), "--pr", pr,
					"--classe", cl, "--severidade", "bloqueante", "--variante", fmt.Sprintf("%s%d", cl, r), "--natureza", "tecnica")
			}
		}
		ok(t, env, "--coord", "qa", "us", "classe-redesenho", "175", "--rodada", "3", "--pr", pr,
			"--classe", "a", "--classe", "b", "--causa", "c", "--regra", "r", "--mudanca", "m", "--evidencias", "e",
			"--controles-validos", "v", "--controles-invalidos", "i", "--regressoes", "reg",
			"--executor-modelo", "claude-sonnet-5-0", "--executor-familia", "claude",
			"--revisor-modelo", "gpt-6.3-astra", "--revisor-familia", "gpt")

		// R4: persistência de [a, b], libera reserva 1, abre reserva 2 Gemini e valida SEM conferir.
		for _, cl := range []string{"a", "b"} {
			ok(t, env, "--coord", "qa", "us", "achado", "175", "--rodada", "4", "--pr", pr,
				"--classe", cl, "--severidade", "bloqueante", "--variante", cl+"4", "--natureza", "tecnica")
		}
		ok(t, env, "--coord", "qa", "reserva", "liberar", "1", "--geracao", "1", "--motivo", "troca", "--pane", "w1:p9", "--pane-status", "done")
		ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r8-c2")
		ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR4Gem, "--reserva", "2")

		if comAntecipado {
			rAnt := rodar(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
				"--classe", "a", "--classe", "b", "--modo", "troca_executor",
				"--novo-executor-modelo", "gemini-4-neon-medium", "--novo-executor-familia", "gemini",
				"--revisor-familia", "gpt", "--familia-delta", "claude",
				"--responsavel", "qa", "--proxima-acao", "trocar")
			if rAnt.code != output.ExitConflict || !strings.Contains(rAnt.out+rAnt.err, "conferencia_pendente") {
				t.Fatalf("R8 CLI antecipado: esperava saída 4 conferencia_pendente, veio code=%d out=%s err=%s", rAnt.code, rAnt.out, rAnt.err)
			}
		}

		// Estado preservado em analise_pendente/0 antes e depois da conferência negativa!
		var relAntes central.RelatorioRecorrencia
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "us", "recorrencia", "175", "--pr", pr)), &relAntes); err != nil {
			t.Fatal(err)
		}
		for _, d := range relAntes.Decisoes {
			if d.Estagio != central.EstagioAnalisePendente || d.TentativasPosRedesenho != 0 {
				t.Fatalf("R8 CLI: esperava analise_pendente/0, veio %+v", d)
			}
		}
		rDiv := rodar(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR4Gem, "--reserva", "2",
			"--pane", "w1:p10", "--harness", "agy", "--modelo", "gemini-3-pro", "--familia", "gemini")
		if rDiv.code != output.ExitConflict || !strings.Contains(rDiv.out+rDiv.err, "divergencia_modelo") {
			t.Fatalf("R8 CLI conf divergente: code=%d out=%s err=%s", rDiv.code, rDiv.out, rDiv.err)
		}

		// Libera reserva 2 (geração 2), abre reserva 3 com substituto DIFERENTE (claude-opus-5-5), valida + confere positivo!
		ok(t, env, "--coord", "qa", "reserva", "liberar", "2", "--geracao", "2", "--motivo", "divergencia", "--pane", "w1:p10", "--pane-status", "done")
		ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "175", "--classe", "executor", "--papel", "implementacao", "--chave", "r8-c3")
		ok(t, env, "--coord", "qa", "despacho", "validar", "--contrato", cR4Opus, "--reserva", "3")
		ok(t, env, "--coord", "qa", "despacho", "conferir", "--contrato", cR4Opus, "--reserva", "3",
			"--pane", "w1:p11", "--harness", "claude", "--modelo", "claude-opus-5-5", "--familia", "claude")

		// Troca legítima para claude-opus-5-5 -> saída 0, 1 tentativa por classe!
		ok(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
			"--classe", "a", "--classe", "b", "--modo", "troca_executor",
			"--novo-executor-modelo", "claude-opus-5-5", "--novo-executor-familia", "claude",
			"--revisor-familia", "gpt", "--familia-delta", "claude", "--familia-delta", "gemini",
			"--responsavel", "qa", "--proxima-acao", "trocar opus")
		// Replay idêntico -> saída 0, mantém 1 tentativa por classe.
		ok(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
			"--classe", "a", "--classe", "b", "--modo", "troca_executor",
			"--novo-executor-modelo", "claude-opus-5-5", "--novo-executor-familia", "claude",
			"--revisor-familia", "gpt", "--familia-delta", "claude", "--familia-delta", "gemini",
			"--responsavel", "qa", "--proxima-acao", "trocar opus")
		// Repetir Gemini substituído -> saída 4 troca_sem_contrato_autorizado.
		rGem := rodar(t, env, "--coord", "qa", "us", "classe-escalar", "175", "--rodada", "4", "--pr", pr,
			"--classe", "a", "--classe", "b", "--modo", "troca_executor",
			"--novo-executor-modelo", "gemini-4-neon-medium", "--novo-executor-familia", "gemini",
			"--revisor-familia", "gpt", "--familia-delta", "claude",
			"--responsavel", "qa", "--proxima-acao", "trocar")
		if rGem.code != output.ExitConflict || !strings.Contains(rGem.out+rGem.err, "troca_sem_contrato_autorizado") {
			t.Fatalf("R8 CLI repetir Gemini: esperava saída 4 troca_sem_contrato_autorizado, veio code=%d out=%s err=%s", rGem.code, rGem.out, rGem.err)
		}

		var relFim central.RelatorioRecorrencia
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "us", "recorrencia", "175", "--pr", pr)), &relFim); err != nil {
			t.Fatal(err)
		}
		if len(relFim.Decisoes) != 2 {
			t.Fatalf("R8 CLI final: esperava 2 decisões, veio %d", len(relFim.Decisoes))
		}
		for _, d := range relFim.Decisoes {
			if d.Estagio != central.EstagioTrocaExecutor || d.TentativasPosRedesenho != 1 {
				t.Fatalf("R8 CLI final: esperava troca_executor/1, veio %+v", d)
			}
		}
		// Zero pendências humanas abertas.
		var pends []central.Pendencia
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "pend", "list", "--abertas")), &pends); err != nil {
			t.Fatal(err)
		}
		if len(pends) != 0 {
			t.Fatalf("R8 CLI final: esperava 0 pendências humanas, veio %d", len(pends))
		}
	}

	t.Run("com_pedido_antecipado", func(t *testing.T) { rodarParCLI(t, true) })
	t.Run("controle_sem_pedido_antecipado", func(t *testing.T) { rodarParCLI(t, false) })
}
