package alias

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func testdataPath(t *testing.T, nome string) string {
	t.Helper()
	return filepath.Join("testdata", nome)
}

func escreverArquivo(t *testing.T, dir, nome, conteudo string) string {
	t.Helper()
	p := filepath.Join(dir, nome)
	if err := os.WriteFile(p, []byte(conteudo), 0o644); err != nil {
		t.Fatalf("escrever %s: %v", p, err)
	}
	return p
}

func temDescarte(resp map[string]any, aliasNome, motivo string) bool {
	descartes, _ := resp["descartes"].([]map[string]any)
	for _, d := range descartes {
		a, _ := d["alias"].(string)
		m, _ := d["motivo"].(string)
		if (aliasNome == "" || a == aliasNome) && (motivo == "" || m == motivo) {
			return true
		}
	}
	return false
}

func TestIntegridadeFixtures(t *testing.T) {
	for _, tc := range []struct {
		arquivo     string
		esperadoMin int
		exato       int
	}{
		{"orquestrador.example.toml", 1, 0},
		{"orquestrador-14-aliases.toml", 14, 14},
	} {
		cfg, err := CarregarConfig(testdataPath(t, tc.arquivo), "")
		if err != nil {
			t.Fatalf("carregar %s: %v", tc.arquivo, err)
		}
		aliases, ok := cfg["aliases"].(map[string]any)
		if !ok || len(aliases) < tc.esperadoMin {
			t.Fatalf("%s sem aliases suficientes: %d", tc.arquivo, len(aliases))
		}
		if tc.exato > 0 && len(aliases) != tc.exato {
			t.Fatalf("%s esperado %d aliases, veio %d", tc.arquivo, tc.exato, len(aliases))
		}
		for nome, raw := range aliases {
			info, erro := ValidarAlias(nome, raw)
			if erro != "" || info == nil {
				t.Fatalf("alias inválido em %s: %s -> %s", tc.arquivo, nome, erro)
			}
		}
	}
}

func TestSelecaoCadeiaCotasEFamilias(t *testing.T) {
	exemplo := testdataPath(t, "orquestrador.example.toml")
	tmp := t.TempDir()

	// 1. Neon + Astra disponível -> Astra Medium
	resp, rc := Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
	})
	if rc != ExitOK {
		t.Fatalf("caso 1 rc=%d resp=%v", rc, resp)
	}
	esc := resp["escolhido"].(map[string]any)
	if esc["alias"] != "revisao-padrao" || esc["modelo"] != "gpt-6.3-astra" || esc["familia"] != "gpt" {
		t.Fatalf("caso 1 escolhido inesperado: %v", esc)
	}

	// 2. Neon + Astra esgotado + Sol disponível -> mantém Sol Medium
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
		Indisponiveis:   []string{"revisao-padrao=cota_esgotada@2026-12-13T21:00:00Z"},
	})
	if rc != ExitOK {
		t.Fatalf("caso 2 rc=%d resp=%v", rc, resp)
	}
	esc = resp["escolhido"].(map[string]any)
	if esc["alias"] != "revisao-sol" || esc["modelo"] != "gpt-6-sol" || resp["proximo_reavaliar_em"] != "2026-12-13T21:00:00Z" {
		t.Fatalf("caso 2 inesperado: %v", resp)
	}
	if !temDescarte(resp, "revisao-padrao", "cota_esgotada") {
		t.Fatalf("caso 2 descarte ausente: %v", resp["descartes"])
	}

	// 3. Ordem antiga do TOML (Sol primeiro)
	ordemAntiga := escreverArquivo(t, tmp, "ordem-antiga.toml", `
[aliases.implementacao-agy]
harness = "agy"
modelo = "gemini-4-neon-medium"
familia = "gemini"
esforco = ""

[aliases.revisao-padrao]
harness = "codex"
modelo = "gpt-6-sol"
familia = "gpt"
esforco = "medium"

[aliases.revisao-agy]
harness = "agy"
modelo = "gemini-4-neon-high"
familia = "gemini"
esforco = ""

[aliases.revisao-fallback]
harness = "claude-code"
modelo = "claude-opus-5-5"
familia = "claude"
esforco = "medium"

[aliases.revisao-reserva]
harness = "claude-code"
modelo = "claude-fable-5-2"
familia = "claude"
esforco = "medium"

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "revisao-padrao"
fallback = ["revisao-agy", "revisao-fallback", "revisao-reserva"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      ordemAntiga,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["modelo"] != "gpt-6-sol" {
		t.Fatalf("caso 3 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 4. Astra e Sol esgotados + executor Neon -> pula Neon High e usa Opus
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
		Indisponiveis: []string{
			"revisao-padrao=cota_esgotada@2026-12-13T21:00:00Z",
			"revisao-sol=cota_esgotada@2026-12-13T20:30:00Z",
		},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-fallback" || !temDescarte(resp, "revisao-agy", "mesma_familia_executor") {
		t.Fatalf("caso 4 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 5. Sem Opus -> tenta Fable
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
		Indisponiveis: []string{
			"revisao-padrao=cota_esgotada@2026-12-13T21:00:00Z",
			"revisao-sol=cota_esgotada@2026-12-13T20:30:00Z",
			"revisao-fallback=cota_esgotada@2026-12-13T22:00:00Z",
		},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-reserva" || resp["proximo_reavaliar_em"] != "2026-12-13T20:30:00Z" {
		t.Fatalf("caso 5 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 6. Cota compartilhada esgotada -> revisao_pendente (rc 3)
	cotaComp := escreverArquivo(t, tmp, "cota-compartilhada.toml", `
[aliases.implementacao-agy]
harness = "agy"
modelo = "gemini-4-neon-medium"
familia = "gemini"
esforco = ""

[aliases.revisao-padrao]
harness = "codex"
modelo = "gpt-6.3-astra"
familia = "gpt"
esforco = "medium"

[aliases.revisao-agy]
harness = "agy"
modelo = "gemini-4-neon-high"
familia = "gemini"
esforco = ""

[aliases.revisao-fallback]
harness = "claude-code"
modelo = "claude-opus-5-5"
familia = "claude"
esforco = "medium"
cota_grupo = "claude-conta-a"

[aliases.revisao-reserva]
harness = "claude-code"
modelo = "claude-fable-5-2"
familia = "claude"
esforco = "medium"
cota_grupo = "claude-conta-a"

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "revisao-padrao"
fallback = ["revisao-agy", "revisao-fallback", "revisao-reserva"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      cotaComp,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
		Indisponiveis:   []string{"revisao-padrao=cota_esgotada@2026-12-13T21:00:00Z"},
		CotasEsgotadas:  []string{"claude-conta-a=2026-12-13T22:00:00Z"},
	})
	if rc != ExitIndisponivel || resp["status"] != "revisao_pendente" || resp["liberar_capacidade"] != true ||
		resp["avancar_us_independentes"] != true || resp["exige_decisao_explicita_para_excecao"] != true ||
		!temDescarte(resp, "revisao-reserva", "cota_compartilhada_esgotada") {
		t.Fatalf("caso 6 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 7. Executor Claude e Astra/Sol esgotados -> Neon High elegível
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-padrao"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
		Indisponiveis: []string{
			"revisao-padrao=cota_esgotada@2026-12-13T21:00:00Z",
			"revisao-sol=cota_esgotada@2026-12-13T21:00:00Z",
		},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-agy" {
		t.Fatalf("caso 7 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 8. Sol e Astra não formam par
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorModelos: []string{"gpt-6-sol"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-agy" ||
		!temDescarte(resp, "revisao-padrao", "mesma_familia_executor") ||
		!temDescarte(resp, "revisao-sol", "mesma_familia_executor") {
		t.Fatalf("caso 8a inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorModelos: []string{"gpt-6.3-astra"},
		EscolhaAvulsa:   strPtr("revisao-sol"),
	})
	if rc != ExitParInvalido || resp["status"] != "conflito_escolha_avulsa" || resp["exige_decisao_explicita"] != true {
		t.Fatalf("caso 8b inesperado: rc=%d resp=%v", rc, resp)
	}

	// 9. Clientes diferentes com mesma família; DeepSeek e GLM sob mesmo cliente
	clientesFam := escreverArquivo(t, tmp, "clientes-familias.toml", `
[aliases.exec-claude]
harness = "claude-code"
modelo = "claude-opus-5-5"
familia = "claude"
esforco = "medium"

[aliases.rev-claude-outro-cliente]
harness = "opencode"
modelo = "claude-fable-5-2"
familia = "claude"
esforco = "medium"

[aliases.exec-deepseek]
harness = "opencode"
modelo = "deepseek-r1"
familia = "deepseek"
esforco = "medium"

[aliases.rev-deepseek]
harness = "opencode"
modelo = "deepseek-v3"
familia = "deepseek"
esforco = "medium"

[aliases.rev-glm]
harness = "opencode"
modelo = "glm-4.5"
familia = "glm"
esforco = "medium"

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "rev-claude-outro-cliente"
fallback = ["rev-deepseek", "rev-glm"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      clientesFam,
		Papel:           "revisao",
		ExecutorAliases: []string{"exec-claude"},
		EscolhaAvulsa:   strPtr("rev-claude-outro-cliente"),
	})
	if rc != ExitParInvalido || resp["status"] != "conflito_escolha_avulsa" || !temDescarte(resp, "rev-claude-outro-cliente", "mesma_familia_executor") {
		t.Fatalf("caso 9a inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      clientesFam,
		Papel:           "revisao",
		ExecutorAliases: []string{"exec-deepseek"},
		Indisponiveis:   []string{"rev-claude-outro-cliente"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "rev-glm" || !temDescarte(resp, "rev-deepseek", "mesma_familia_executor") {
		t.Fatalf("caso 9b inesperado: rc=%d resp=%v", rc, resp)
	}

	// 10. Escolha avulsa conflitante com --excecao-autorizada
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:        exemplo,
		Papel:             "revisao",
		ExecutorModelos:   []string{"gpt-6.3-astra"},
		EscolhaAvulsa:     strPtr("revisao-sol"),
		ExcecaoAutorizada: true,
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-sol" || resp["excecao_familia"] != true || resp["propagar_para_outras_us"] != false {
		t.Fatalf("caso 10 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 11. Mudança de executor invalida revisor ativo
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		RevisorAtivo:    strPtr("revisao-agy"),
	})
	if rc != ExitOK || resp["acao"] != "trocar" || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" {
		t.Fatalf("caso 11 inesperado: rc=%d resp=%v", rc, resp)
	}
	descartes := resp["descartes"].([]map[string]any)
	if descartes[0]["revisor_ativo"] != true || descartes[0]["motivo"] != "mesma_familia_executor" {
		t.Fatalf("caso 11 descarte revisor_ativo inesperado: %v", descartes[0])
	}

	// 12. Não reiniciar revisor ativo elegível apenas porque a cota do padrão voltou
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		RevisorAtivo:    strPtr("revisao-fallback"),
		Indisponiveis:   []string{"revisao-padrao=cota_esgotada@2026-12-13T18:00:00Z"},
		Agora:           strPtr("2026-12-13T19:00:00Z"),
	})
	if rc != ExitOK || resp["acao"] != "manter_ativo" || resp["escolhido"].(map[string]any)["alias"] != "revisao-fallback" {
		t.Fatalf("caso 12 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 13. Nova US reavalia cadeia quando cota já renovou
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Indisponiveis:   []string{"revisao-padrao=cota_esgotada@2026-12-13T18:00:00Z"},
		Agora:           strPtr("2026-12-13T19:00:00Z"),
	})
	if rc != ExitOK || resp["acao"] != "selecionar" || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" {
		t.Fatalf("caso 13 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 19. Relógio UTC padrão sem --agora
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Indisponiveis:   []string{"revisao-padrao@2020-01-01T00:00:00Z"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" || len(resp["descartes"].([]map[string]any)) != 0 {
		t.Fatalf("caso 19a inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      cotaComp,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Indisponiveis:   []string{"revisao-padrao@2099-01-01T00:00:00Z"},
		CotasEsgotadas:  []string{"claude-conta-a=2020-01-01T00:00:00Z"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-fallback" || temDescarte(resp, "", "cota_compartilhada_esgotada") {
		t.Fatalf("caso 19b inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Indisponiveis:   []string{"revisao-padrao@2099-01-01T00:00:00Z"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-sol" || resp["proximo_reavaliar_em"] != "2099-01-01T00:00:00Z" {
		t.Fatalf("caso 19c inesperado: rc=%d resp=%v", rc, resp)
	}
}

func TestConferenciaPaneEValidacoesAdversas(t *testing.T) {
	exemplo := testdataPath(t, "orquestrador.example.toml")
	tmp := t.TempDir()

	// 14. Conferência do modelo efetivo do pane
	resp, rc := Selecionar(OpcoesSelecionar{
		ConfigPath:        exemplo,
		Papel:             "revisao",
		ExecutorAliases:   []string{"implementacao-agy"},
		ModeloEfetivoPane: strPtr("gpt-6.3-astra"),
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["modelo"] != "gpt-6.3-astra" {
		t.Fatalf("caso 14a inesperado: rc=%d resp=%v", rc, resp)
	}

	for _, tc := range []struct {
		nome   string
		pane   string
		motivo string
	}{
		{"desconhecido", "gpt-6-luna", "modelo_pane_desconhecido"},
		{"mesma_familia", "gemini-4-neon-high", "modelo_pane_mesma_familia_executor"},
		{"divergente", "gpt-6-sol", "modelo_pane_divergente"},
		{"vazio_explicito", "", "modelo_pane_desconhecido"},
	} {
		resp, rc = Selecionar(OpcoesSelecionar{
			ConfigPath:        exemplo,
			Papel:             "revisao",
			ExecutorAliases:   []string{"implementacao-agy"},
			ModeloEfetivoPane: strPtr(tc.pane),
		})
		if rc != ExitPaneDivergente || resp["status"] != "pane_divergente" || resp["acao"] != "barrar_envio" {
			t.Fatalf("pane %s: rc=%d resp=%v", tc.nome, rc, resp)
		}
		conf := resp["conferencia_pane"].(map[string]any)
		if conf["motivo"] != tc.motivo {
			t.Fatalf("pane %s: motivo=%v esperado %s", tc.nome, conf["motivo"], tc.motivo)
		}
	}

	// 15. Rejeição de inválidos no TOML
	invalidos := escreverArquivo(t, tmp, "invalidos.toml", `
[aliases.sem-familia]
harness = "codex"
modelo = "gpt-6.3-astra"
esforco = "medium"

[aliases.modelo-desconhecido]
harness = "codex"
modelo = "mystery-99"
familia = "gpt"
esforco = "medium"

[aliases.familia-inconsistente]
harness = "codex"
modelo = "gpt-6.3-astra"
familia = "claude"
esforco = "medium"

[aliases.agy-com-esforco]
harness = "agy"
modelo = "gemini-4-neon-high"
familia = "gemini"
esforco = "high"

[aliases.valido]
harness = "claude-code"
modelo = "claude-opus-5-5"
familia = "claude"
esforco = "medium"

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "sem-familia"
fallback = ["modelo-desconhecido", "familia-inconsistente", "agy-com-esforco", "valido"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      invalidos,
		Papel:           "revisao",
		ExecutorModelos: []string{"gemini-4-neon-medium"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "valido" {
		t.Fatalf("caso 15a inesperado: rc=%d resp=%v", rc, resp)
	}
	descartes := resp["descartes"].([]map[string]any)
	esperados := []string{"familia_ausente", "modelo_desconhecido", "familia_inconsistente", "esforco_invalido_agy"}
	if len(descartes) != len(esperados) {
		t.Fatalf("caso 15a descartes=%v", descartes)
	}
	for i, esp := range esperados {
		if descartes[i]["motivo"] != esp {
			t.Fatalf("caso 15a descarte[%d]=%v esperado %s", i, descartes[i]["motivo"], esp)
		}
	}

	// 15b/20/21. Executores desconhecidos, vazios e prefixos de provedor
	for _, tc := range []struct {
		nome   string
		opts   OpcoesSelecionar
		rc     int
		status string
		prefix string
	}{
		{"exec_desconhecido", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorModelos: []string{"mystery-99"}}, ExitParInvalido, "par_invalido", "executor_modelo_desconhecido"},
		{"revisao_sem_exec", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao"}, ExitParInvalido, "par_invalido", "executor_nao_informado"},
		{"modelo_ambiguo", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorModelos: []string{"claude-opus-neon"}}, ExitParInvalido, "par_invalido", "executor_modelo_desconhecido"},
		{"agora_vazio", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorAliases: []string{"implementacao-agy"}, Agora: strPtr("")}, ExitUsoOuConfig, "erro_uso", ""},
		{"revisor_ativo_vazio", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorAliases: []string{"implementacao-agy"}, RevisorAtivo: strPtr("")}, ExitUsoOuConfig, "erro_uso", ""},
		{"escolha_avulsa_vazia", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorAliases: []string{"implementacao-agy"}, EscolhaAvulsa: strPtr("")}, ExitParInvalido, "par_invalido", ""},
		{"exec_modelo_vazio", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorModelos: []string{""}}, ExitParInvalido, "par_invalido", "executor_modelo_desconhecido:"},
		{"exec_alias_vazio", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorAliases: []string{""}}, ExitParInvalido, "par_invalido", "executor_alias_inexistente:"},
		{"exec_familia_vazia", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorFamilias: []string{""}}, ExitParInvalido, "par_invalido", "executor_familia_desconhecida:"},
		{"mystery_neon", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorModelos: []string{"mystery-neon-999"}}, ExitParInvalido, "par_invalido", "executor_modelo_desconhecido:mystery-neon-999"},
		{"fake_astra", OpcoesSelecionar{ConfigPath: exemplo, Papel: "revisao", ExecutorModelos: []string{"fake-astra-1"}}, ExitParInvalido, "par_invalido", "executor_modelo_desconhecido:fake-astra-1"},
	} {
		resp, rc = Selecionar(tc.opts)
		if rc != tc.rc || resp["status"] != tc.status {
			t.Fatalf("%s: rc=%d resp=%v", tc.nome, rc, resp)
		}
		if tc.prefix != "" {
			motivo, _ := resp["motivo"].(string)
			if !strings.HasPrefix(motivo, tc.prefix) {
				t.Fatalf("%s: motivo=%q esperado prefixo %q", tc.nome, motivo, tc.prefix)
			}
		}
	}

	// Prefixos de provedor
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorModelos: []string{"google/gemini-4-neon-medium"},
	})
	if rc != ExitOK || resp["executor_familia"] != "gemini" || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" {
		t.Fatalf("prefixo google/ inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorModelos: []string{"openai/gpt-6.3-astra"},
	})
	if rc != ExitOK || resp["executor_familia"] != "gpt" || resp["escolhido"].(map[string]any)["alias"] != "revisao-agy" {
		t.Fatalf("prefixo openai/ inesperado: rc=%d resp=%v", rc, resp)
	}

	// 16/22/23. Autorizados e conflito de escolha avulsa preservando descartes e reavaliar_em
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		Autorizados:     strPtr("revisao-sol,revisao-fallback"),
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-sol" || !temDescarte(resp, "revisao-padrao", "nao_autorizado_onda") {
		t.Fatalf("caso 16 inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		EscolhaAvulsa:   strPtr("revisao-agy"),
		Indisponiveis:   []string{"revisao-padrao@2026-12-13T21:00:00Z"},
		Agora:           strPtr("2026-12-13T20:00:00Z"),
	})
	if rc != ExitParInvalido || resp["status"] != "conflito_escolha_avulsa" || resp["proximo_reavaliar_em"] != "2026-12-13T21:00:00Z" ||
		!temDescarte(resp, "revisao-agy", "mesma_familia_executor") || !temDescarte(resp, "revisao-padrao", "cota_esgotada") {
		t.Fatalf("caso 22 inesperado: rc=%d resp=%v", rc, resp)
	}

	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		EscolhaAvulsa:   strPtr("revisao-sol"),
		Autorizados:     strPtr("revisao-padrao"),
	})
	if rc != ExitParInvalido || resp["status"] != "conflito_escolha_avulsa" || resp["exige_decisao_explicita"] != true {
		t.Fatalf("caso 23 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 17. Planejamento complexo
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: exemplo, Papel: "planejamento", Complexidade: "alta"})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "planejamento-complexo" {
		t.Fatalf("caso 17a inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: exemplo, Papel: "planejamento", Complexidade: "alta", Indisponiveis: []string{"planejamento-complexo=indisponivel"}})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "planejamento-astra" {
		t.Fatalf("caso 17b inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:    exemplo,
		Papel:         "planejamento",
		Complexidade:  "alta",
		Indisponiveis: []string{"planejamento-complexo=indisponivel", "planejamento-astra=cota_esgotada"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "planejamento-agy" || resp["escolhido"].(map[string]any)["esforco"] != "" {
		t.Fatalf("caso 17c inesperado: rc=%d resp=%v", rc, resp)
	}

	// 18/24. Mescla com local.toml e disponivel = false
	localToml := escreverArquivo(t, tmp, "local.toml", `
[aliases.revisao-local]
harness = "codex"
modelo = "gpt-6-sol"
familia = "gpt"
esforco = "high"

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "revisao-local"
fallback = ["revisao-fallback"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		LocalConfigPath: localToml,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-local" || resp["escolhido"].(map[string]any)["esforco"] != "high" {
		t.Fatalf("caso 18 inesperado: rc=%d resp=%v", rc, resp)
	}

	dispFalse := escreverArquivo(t, tmp, "disp-false.toml", `
[aliases.revisao-padrao]
disponivel = false
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      exemplo,
		LocalConfigPath: dispFalse,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-sol" || !temDescarte(resp, "revisao-padrao", "indisponivel_config") {
		t.Fatalf("caso 24 inesperado: rc=%d resp=%v", rc, resp)
	}
}

func TestOpencodeGoRecorrenciaEKimi(t *testing.T) {
	tmp := t.TempDir()

	// 25. opencode-go/ DeepSeek e GLM
	opencodeToml := escreverArquivo(t, tmp, "opencode-go.toml", `
[aliases.implementacao-padrao]
harness = "agy"
modelo = "gemini-4-neon-medium"
familia = "gemini"
esforco = ""

[aliases.implementacao-fallback]
harness = "opencode"
modelo = "opencode-go/deepseek-v4.1-flash"
familia = "deepseek"
esforco = "medium"

[aliases.implementacao-reserva]
harness = "opencode"
modelo = "opencode-go/glm-5.3-flash"
familia = "glm"
esforco = "medium"

[aliases.revisao-padrao]
harness = "codex"
modelo = "gpt-6.3-astra"
familia = "gpt"
esforco = "medium"

[[selecao]]
papel = "implementacao"
complexidade = "*"
risco = "*"
alias = "implementacao-padrao"
fallback = ["implementacao-fallback", "implementacao-reserva"]

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "revisao-padrao"
fallback = []
`)
	resp, rc := Selecionar(OpcoesSelecionar{ConfigPath: opencodeToml, Papel: "implementacao", Indisponiveis: []string{"implementacao-padrao"}})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "implementacao-fallback" || resp["escolhido"].(map[string]any)["familia"] != "deepseek" {
		t.Fatalf("caso 25a inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: opencodeToml, Papel: "implementacao", Indisponiveis: []string{"implementacao-padrao", "implementacao-fallback"}})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "implementacao-reserva" || resp["escolhido"].(map[string]any)["familia"] != "glm" {
		t.Fatalf("caso 25b inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: opencodeToml, Papel: "revisao", ExecutorAliases: []string{"implementacao-fallback"}})
	if rc != ExitOK || resp["executor_familia"] != "deepseek" {
		t.Fatalf("caso 25c inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: opencodeToml, Papel: "revisao", ExecutorModelos: []string{"opencode-go/mystery-deepseek-99"}})
	if rc != ExitParInvalido || resp["motivo"] != "executor_modelo_desconhecido:opencode-go/mystery-deepseek-99" {
		t.Fatalf("caso 25d inesperado: rc=%d resp=%v", rc, resp)
	}

	// Recorrência técnica + Claude no agy com sufixo de esforço
	agyClaude := escreverArquivo(t, tmp, "agy-claude-esforco.toml", `
[aliases.implementacao-agy-opus]
harness = "agy"
modelo = "claude-opus-5-5-medium"
esforco = ""
familia = "claude"
cota_grupo = "agy-claude-gpt"

[aliases.implementacao-agy-sonnet]
harness = "agy"
modelo = "claude-sonnet-5-5-high"
esforco = ""
familia = "claude"

[aliases.implementacao-agy-opus-invalido]
harness = "agy"
modelo = "claude-opus-5-5-ultra"
esforco = ""
familia = "claude"

[aliases.implementacao-agy-opus-com-esforco]
harness = "agy"
modelo = "claude-opus-5-5-medium"
esforco = "medium"
familia = "claude"

[aliases.implementacao-fallback]
harness = "open-code"
modelo = "opencode-go/deepseek-v4.1-flash"
esforco = "high"
familia = "deepseek"

[aliases.revisao-claude-opus]
harness = "claude-code"
modelo = "claude-opus-5-5"
esforco = "medium"
familia = "claude"

[aliases.revisao-padrao]
harness = "codex"
modelo = "gpt-6.3-astra"
esforco = "medium"
familia = "gpt"

[[selecao]]
papel = "implementacao"
complexidade = "*"
risco = "recorrencia-tecnica"
alias = "implementacao-agy-opus"
fallback = ["implementacao-fallback"]

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "revisao-claude-opus"
fallback = ["revisao-padrao"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: agyClaude, Papel: "implementacao", Risco: "recorrencia-tecnica"})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "implementacao-agy-opus" || resp["escolhido"].(map[string]any)["familia"] != "claude" {
		t.Fatalf("recorrencia-tecnica a: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:     agyClaude,
		Papel:          "implementacao",
		Risco:          "recorrencia-tecnica",
		Agora:          strPtr("2026-12-25T18:00:00Z"),
		CotasEsgotadas: []string{"agy-claude-gpt=2026-12-29T17:05:00-03:00"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "implementacao-fallback" || !temDescarte(resp, "implementacao-agy-opus", "cota_compartilhada_esgotada") {
		t.Fatalf("recorrencia-tecnica b: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: agyClaude, Papel: "revisao", ExecutorAliases: []string{"implementacao-agy-opus"}})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" || !temDescarte(resp, "revisao-claude-opus", "mesma_familia_executor") {
		t.Fatalf("recorrencia-tecnica c: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: agyClaude, Papel: "revisao", ExecutorAliases: []string{"implementacao-agy-sonnet"}})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" {
		t.Fatalf("recorrencia-tecnica d: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: agyClaude, Papel: "implementacao", EscolhaAvulsa: strPtr("implementacao-agy-opus-invalido")})
	if rc != ExitParInvalido || !temDescarte(resp, "implementacao-agy-opus-invalido", "modelo_desconhecido") {
		t.Fatalf("recorrencia-tecnica e: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: agyClaude, Papel: "implementacao", EscolhaAvulsa: strPtr("implementacao-agy-opus-com-esforco")})
	if rc != ExitParInvalido || !temDescarte(resp, "implementacao-agy-opus-com-esforco", "esforco_invalido_agy") {
		t.Fatalf("recorrencia-tecnica f: rc=%d resp=%v", rc, resp)
	}

	// Família kimi (canônica e retrocompatibilidade com kimi-k3 legado no TOML)
	kimiToml := escreverArquivo(t, tmp, "kimi.toml", `
[aliases.exec-deepseek]
harness = "open-code"
modelo = "opencode-go/deepseek-v4.1-flash"
esforco = "high"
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

[[selecao]]
papel = "implementacao"
complexidade = "*"
risco = "*"
alias = "exec-deepseek"
fallback = []

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "rev-kimi"
fallback = ["rev-kimi-legado"]
`)
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:       kimiToml,
		Papel:            "revisao",
		EscolhaAvulsa:    strPtr("rev-kimi"),
		ExecutorAliases:  []string{"exec-deepseek"},
		ExecutorFamilias: []string{"deepseek"},
		ExecutorModelos:  []string{"opencode-go/deepseek-v4.1-flash"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["familia"] != "kimi" {
		t.Fatalf("kimi ok: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:       kimiToml,
		Papel:            "revisao",
		EscolhaAvulsa:    strPtr("rev-kimi-legado"),
		ExecutorFamilias: []string{"deepseek"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["familia"] != "kimi" {
		t.Fatalf("kimi legado normalizado para kimi: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      kimiToml,
		Papel:           "revisao",
		EscolhaAvulsa:   strPtr("rev-kimi"),
		ExecutorModelos: []string{"opencode-go/kimi-k3.2-flash"},
	})
	if rc != ExitParInvalido || resp["status"] != "conflito_escolha_avulsa" || !temDescarte(resp, "rev-kimi", "mesma_familia_executor") {
		t.Fatalf("kimi conflito: rc=%d resp=%v", rc, resp)
	}
}

func TestContratoVersionadoHashMultiplosExecutoresEValidacao(t *testing.T) {
	fix14 := testdataPath(t, "orquestrador-14-aliases.toml")
	fixLocal := testdataPath(t, "orquestrador-local-sintetico.toml")
	fixPolDesc := testdataPath(t, "politica-desconhecida.toml")
	tmp := t.TempDir()

	// 26. Emissão atômica com --saida e sem vazamento de dados sensíveis
	contratoOK := filepath.Join(tmp, "contrato-r1.json")
	resp, rc := Selecionar(OpcoesSelecionar{
		ConfigPath:        fix14,
		Papel:             "revisao",
		Onda:              strPtr("434"),
		Projeto:           strPtr("exemplo"),
		US:                strPtr("TG-141"),
		Rodada:            intPtr(1),
		SHA:               strPtr("a1b2c3d"),
		EscopoAutorizacao: strPtr("revisao_somente_leitura"),
		ExecutorAliases:   []string{"implementacao-agy"},
		ModeloEfetivoPane: strPtr("gpt-6.3-astra"),
		SaidaPath:         contratoOK,
	})
	if rc != ExitOK || resp["versao_contrato"] != "1.0" || resp["politica"] != "separacao-familias-v1" || resp["base"] != "main" {
		t.Fatalf("caso 26 inesperado: rc=%d resp=%v", rc, resp)
	}
	hashPol, _ := resp["hash_politica"].(string)
	const hashEsperadoFix14 = "sha256:3b829a569fddff2f77c76feeffb46880b865b92c84a30980ace2922a59fcb971"
	if hashPol != hashEsperadoFix14 {
		t.Fatalf("hash_politica divergiu da referência Python: veio %q, esperado %q", hashPol, hashEsperadoFix14)
	}
	bruto, err := os.ReadFile(contratoOK)
	if err != nil {
		t.Fatalf("ler contrato gravado: %v", err)
	}
	textoContrato := string(bruto)
	for _, proibido := range []string{"glab_config_dir", "/tmp/sintetico/glab", "/tmp/sintetico/repos", ".ai-memory.toml", "exemplo.usuario", "settings.json"} {
		if strings.Contains(textoContrato, proibido) {
			t.Fatalf("dado sensível vazou no contrato: %s", proibido)
		}
	}

	// 27. Hash insensível a caminhos pessoais e sensível ao local-config
	cfgFix14, err := CarregarConfig(fix14, "")
	if err != nil {
		t.Fatalf("carregar fix14: %v", err)
	}
	cfgAlt, err := CarregarConfig(fix14, "")
	if err != nil {
		t.Fatalf("carregar fix14 alt: %v", err)
	}
	cfgAlt["coordenador"].(map[string]any)["artefatos"] = "/outro/caminho/pessoal"
	cfgAlt["identidades"] = map[string]any{"revisao": map[string]any{"glab_config_dir": "/caminho/privado"}}
	h1, _ := CalcularHashPolitica(cfgFix14, PoliticaPadrao, "exemplo")
	h2, _ := CalcularHashPolitica(cfgAlt, PoliticaPadrao, "exemplo")
	if h1 != h2 {
		t.Fatalf("hash mudou ao alterar apenas dados pessoais: %s != %s", h1, h2)
	}

	respLocal, rc := Selecionar(OpcoesSelecionar{
		ConfigPath:      fix14,
		LocalConfigPath: fixLocal,
		Papel:           "revisao",
		Projeto:         strPtr("exemplo"),
		ExecutorAliases: []string{"implementacao-agy"},
	})
	if rc != ExitOK || respLocal["hash_politica"] == h1 || respLocal["escolhido"].(map[string]any)["alias"] != "revisao-opencode-deepseek" {
		t.Fatalf("caso 27 local inesperado: rc=%d resp=%v", rc, respLocal)
	}

	// 28. Múltiplos executores no delta
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      fix14,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-padrao", "implementacao-agy"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["familia"] != "gpt" || resp["executor_familia"] != nil {
		t.Fatalf("caso 28a inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      fix14,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-codex", "implementacao-agy"},
		ExecutorModelos: []string{"claude-opus-5-5"},
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["alias"] != "implementacao-deepseek" {
		t.Fatalf("caso 28b inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      fix14,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-codex", "implementacao-agy", "implementacao-padrao"},
		RevisorAtivo:    strPtr("revisao-fallback"),
	})
	if rc != ExitOK || resp["acao"] != "trocar" || resp["escolhido"].(map[string]any)["alias"] != "implementacao-deepseek" {
		t.Fatalf("caso 28c inesperado: rc=%d resp=%v", rc, resp)
	}

	// 29. Pane divergente com --saida
	contratoDiv := filepath.Join(tmp, "contrato-div.json")
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:        fix14,
		Papel:             "revisao",
		ExecutorAliases:   []string{"implementacao-agy"},
		ModeloEfetivoPane: strPtr("gpt-6-sol"),
		SaidaPath:         contratoDiv,
	})
	if rc != ExitPaneDivergente || resp["bloqueia_apenas_despacho_afetado"] != true {
		t.Fatalf("caso 29 inesperado: rc=%d resp=%v", rc, resp)
	}

	// 31. Política desconhecida (TOML e CLI)
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: fixPolDesc, Papel: "implementacao"})
	if rc != ExitUsoOuConfig || resp["motivo"] != "politica_desconhecida" {
		t.Fatalf("caso 31a inesperado: rc=%d resp=%v", rc, resp)
	}
	resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: fix14, Politica: strPtr("outra-politica"), Papel: "implementacao"})
	if rc != ExitUsoOuConfig || resp["motivo"] != "politica_desconhecida" {
		t.Fatalf("caso 31b inesperado: rc=%d resp=%v", rc, resp)
	}

	// 32. Validação de contrato existente
	resp, rc = ValidarContrato(OpcoesValidar{
		ContratoPath:      contratoOK,
		SHA:               strPtr("a1b2c3d"),
		ConfigPath:        fix14,
		ModeloEfetivoPane: strPtr("gpt-6.3-astra"),
	})
	if rc != ExitOK || resp["status"] != "contrato_valido" || resp["sha"] != "a1b2c3d" {
		t.Fatalf("validar OK inesperado: rc=%d resp=%v", rc, resp)
	}

	// Campo ausente
	mapaAus := map[string]any{}
	_ = json.Unmarshal(bruto, &mapaAus)
	delete(mapaAus, "hash_politica")
	bAusente, _ := json.Marshal(mapaAus)
	pAusente := escreverArquivo(t, tmp, "ausente.json", string(bAusente))
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: pAusente})
	if rc != ExitUsoOuConfig || resp["motivo"] != "campo_ausente" {
		t.Fatalf("validar campo ausente: rc=%d resp=%v", rc, resp)
	}

	// Campo proibido
	mapaProib := map[string]any{}
	_ = json.Unmarshal(bruto, &mapaProib)
	mapaProib["prompt"] = "texto proibido"
	bProib, _ := json.Marshal(mapaProib)
	pProib := escreverArquivo(t, tmp, "proibido.json", string(bProib))
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: pProib})
	if rc != ExitUsoOuConfig || resp["motivo"] != "campo_proibido_no_contrato" {
		t.Fatalf("validar campo proibido: rc=%d resp=%v", rc, resp)
	}

	// Contrato gravado com pane_divergente
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: contratoDiv})
	if rc != ExitPaneDivergente || resp["status"] != "pane_divergente" {
		t.Fatalf("validar pane_divergente: rc=%d resp=%v", rc, resp)
	}

	// 33. Alteração de SHA e política
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:      fix14,
		Papel:           "revisao",
		ExecutorAliases: []string{"implementacao-agy"},
		SHA:             strPtr("deadbee"),
		SHAEsperado:     strPtr("a1b2c3d"),
	})
	if rc != ExitDespachoStale || resp["status"] != "sha_alterado" {
		t.Fatalf("sha_alterado emissao: rc=%d resp=%v", rc, resp)
	}
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: contratoOK, SHA: strPtr("deadbee")})
	if rc != ExitDespachoStale || resp["status"] != "sha_alterado" {
		t.Fatalf("sha_alterado validacao: rc=%d resp=%v", rc, resp)
	}
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: contratoOK, ConfigPath: fix14, LocalConfigPath: fixLocal})
	if rc != ExitDespachoStale || resp["status"] != "politica_alterada" {
		t.Fatalf("politica_alterada: rc=%d resp=%v", rc, resp)
	}

	// 34. Famílias cruzadas
	for _, mod := range []string{"opencode-go/deepseek-v3-neon", "opencode-go/glm-5-astra"} {
		resp, rc = Selecionar(OpcoesSelecionar{ConfigPath: fix14, Papel: "revisao", ExecutorModelos: []string{mod}})
		if rc != ExitParInvalido || resp["motivo"] != "executor_modelo_desconhecido:"+mod {
			t.Fatalf("familia cruzada %s: rc=%d resp=%v", mod, rc, resp)
		}
	}

	// 35. Ida e volta em duas etapas, identificação, base alterada, escopo incoerente
	duasEtapas := filepath.Join(tmp, "duas-etapas.json")
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:       fix14,
		Papel:            "revisao",
		ExecutorFamilias: []string{"gemini"},
		Onda:             strPtr("434"),
		Projeto:          strPtr("exemplo"),
		US:               strPtr("141"),
		Rodada:           intPtr(1),
		SHA:              strPtr("eeeae0ce2d259406ca6ce3d8b59ddf4c42ebe6bc"),
		SaidaPath:        duasEtapas,
	})
	if rc != ExitOK || resp["observado"].(map[string]any)["conferido"] != false {
		t.Fatalf("duas etapas 1: rc=%d resp=%v", rc, resp)
	}
	resp, rc = ValidarContrato(OpcoesValidar{
		ContratoPath:      duasEtapas,
		ConfigPath:        fix14,
		SHA:               strPtr("eeeae0ce2d259406ca6ce3d8b59ddf4c42ebe6bc"),
		ModeloEfetivoPane: strPtr("gpt-6.3-astra"),
	})
	if rc != ExitOK || resp["observado"].(map[string]any)["conferido"] != true || resp["observado"].(map[string]any)["modelo"] != "gpt-6.3-astra" {
		t.Fatalf("duas etapas 2 ok: rc=%d resp=%v", rc, resp)
	}
	resp, rc = ValidarContrato(OpcoesValidar{
		ContratoPath:      duasEtapas,
		ConfigPath:        fix14,
		SHA:               strPtr("eeeae0ce2d259406ca6ce3d8b59ddf4c42ebe6bc"),
		ModeloEfetivoPane: strPtr(""),
	})
	if rc != ExitPaneDivergente || resp["observado"].(map[string]any)["motivo"] != "modelo_pane_desconhecido" {
		t.Fatalf("duas etapas 2 pane vazio: rc=%d resp=%v", rc, resp)
	}

	// Sem identificação -> permitido na emissão, recusado na validação
	semID := filepath.Join(tmp, "sem-id.json")
	resp, rc = Selecionar(OpcoesSelecionar{
		ConfigPath:       fix14,
		Papel:            "revisao",
		ExecutorFamilias: []string{"gemini"},
		SaidaPath:        semID,
	})
	if rc != ExitOK {
		t.Fatalf("sem-id emissao: rc=%d resp=%v", rc, resp)
	}
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: semID})
	if rc != ExitUsoOuConfig || resp["motivo"] != "identificacao_despacho_invalida" {
		t.Fatalf("sem-id validacao: rc=%d resp=%v", rc, resp)
	}

	// Base alterada via local-config
	localBase := escreverArquivo(t, tmp, "local-base.toml", "[projetos.exemplo]\nbranch_base = \"develop\"\n")
	resp, rc = ValidarContrato(OpcoesValidar{
		ContratoPath:    duasEtapas,
		ConfigPath:      fix14,
		LocalConfigPath: localBase,
		SHA:             strPtr("eeeae0ce2d259406ca6ce3d8b59ddf4c42ebe6bc"),
	})
	if rc != ExitDespachoStale || resp["status"] != "base_alterada" || resp["base_atual"] != "develop" {
		t.Fatalf("base alterada local: rc=%d resp=%v", rc, resp)
	}

	// Escopo incoerente (merge_automatico adulterado)
	bDuas, _ := os.ReadFile(duasEtapas)
	mapaAdul := map[string]any{}
	_ = json.Unmarshal(bDuas, &mapaAdul)
	mapaAdul["escopo_autorizacao"].(map[string]any)["merge_automatico"] = []string{"main"}
	bAdul, _ := json.Marshal(mapaAdul)
	pAdul := escreverArquivo(t, tmp, "adulterado.json", string(bAdul))
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: pAdul, ConfigPath: fix14})
	if rc != ExitUsoOuConfig || resp["motivo"] != "escopo_autorizacao_incompativel" {
		t.Fatalf("escopo adulterado: rc=%d resp=%v", rc, resp)
	}
}

func TestInferirFamiliaKimi(t *testing.T) {
	validos := []string{
		"kimi-k2",
		"kimi-k2.5",
		"kimi-k2-thinking",
		"kimi-k3",
		"kimi-k3.2-flash",
		"kimi-k3.2-flash-low",
		"kimi-k3.2-flash-xhigh",
		"opencode/kimi-k3",
		"opencode-go/kimi-k3.2-flash",
		"moonshotai/kimi-k2",
		"openrouter/moonshotai/kimi-k2.5",
		"KIMI-K3.2-FLASH",
	}
	for _, mod := range validos {
		if got := InferirFamiliaDoModelo(mod); got != "kimi" {
			t.Errorf("InferirFamiliaDoModelo(%q) = %q, esperado \"kimi\"", mod, got)
		}
	}

	invalidos := []string{
		"kimi",
		"kimi-",
		"desconhecido/kimi-k3",
		"kimi-k3-neon",
		"kimi-k2-gpt",
		"kimi-k3-claude",
		"opencode-go/kimi-k2-deepseek",
		"moonshotai/kimi-k3-glm",
		"kimi-k3-astra",
	}
	for _, mod := range invalidos {
		if got := InferirFamiliaDoModelo(mod); got != "" {
			t.Errorf("InferirFamiliaDoModelo(%q) = %q, esperado \"\"", mod, got)
		}
	}
}

func TestValidarContratoKimiSeparacaoERetrocompatibilidade(t *testing.T) {
	tmp := t.TempDir()
	kimiToml := escreverArquivo(t, tmp, "kimi-validar.toml", `
[aliases.exec-deepseek]
harness = "open-code"
modelo = "opencode-go/deepseek-v4.1-flash"
esforco = "high"
familia = "deepseek"

[aliases.rev-kimi]
harness = "open-code"
modelo = "opencode-go/kimi-k3.2-flash"
esforco = "low"
familia = "kimi"

[[selecao]]
papel = "implementacao"
complexidade = "*"
risco = "*"
alias = "exec-deepseek"
fallback = []

[[selecao]]
papel = "revisao"
complexidade = "*"
risco = "*"
alias = "rev-kimi"
fallback = []
`)

	contratoPath := filepath.Join(tmp, "contrato-kimi.json")
	resp, rc := Selecionar(OpcoesSelecionar{
		ConfigPath:       kimiToml,
		Papel:            "revisao",
		Onda:             strPtr("542"),
		Projeto:          strPtr("orq"),
		US:               strPtr("TG-200"),
		Rodada:           intPtr(1),
		Base:             strPtr("main"),
		SHA:              strPtr("98db4159c6f1455b616f03356c214ec558d482a8"),
		ExecutorFamilias: []string{"deepseek"},
		SaidaPath:        contratoPath,
	})
	if rc != ExitOK || resp["escolhido"].(map[string]any)["familia"] != "kimi" {
		t.Fatalf("emissao contrato kimi: rc=%d resp=%v", rc, resp)
	}

	brutoBase, err := os.ReadFile(contratoPath)
	if err != nil {
		t.Fatalf("ler contrato base: %v", err)
	}

	clonarEGravar := func(nome string, mut func(m map[string]any)) string {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(brutoBase, &m); err != nil {
			t.Fatalf("unmarshal base: %v", err)
		}
		mut(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal %s: %v", nome, err)
		}
		return escreverArquivo(t, tmp, nome, string(b))
	}

	// Retrocompatibilidade: contrato legado com escolhido.familia="kimi-k3" e observado.familia="kimi" é aceito.
	legadoPath := clonarEGravar("contrato-legado.json", func(m map[string]any) {
		m["escolhido"].(map[string]any)["familia"] = "kimi-k3"
		m["observado"] = map[string]any{
			"conferido":   true,
			"modelo":      "opencode-go/kimi-k3.2-flash",
			"familia":     "kimi",
			"divergencia": false,
			"motivo":      nil,
		}
	})
	resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: legadoPath})
	if rc != ExitOK || resp["status"] != "contrato_valido" {
		t.Fatalf("contrato legado kimi-k3 deveria ser aceito: rc=%d resp=%v", rc, resp)
	}

	// Separação de famílias: qualquer combinação kimi / kimi-k3 em executor_familias ou executor_familia deve bloquear.
	casosConflito := []struct {
		nome     string
		revFam   string
		execFam  any
		execFams []string
	}{
		{"lista_kimi_vs_kimi", "kimi", "kimi", []string{"kimi"}},
		{"lista_kimi_k3_vs_kimi", "kimi", "kimi-k3", []string{"kimi-k3"}},
		{"lista_kimi_vs_kimi_k3", "kimi-k3", "kimi", []string{"kimi"}},
		{"lista_kimi_k3_vs_kimi_k3", "kimi-k3", "kimi-k3", []string{"kimi-k3"}},
		{"lista_mista_kimi_k3", "kimi", nil, []string{"deepseek", "kimi-k3"}},
		{"singular_kimi_k3_lista_deepseek", "kimi", "kimi-k3", []string{"deepseek"}},
		{"singular_kimi_lista_vazia", "kimi-k3", "kimi", []string{}},
	}
	for _, tc := range casosConflito {
		p := clonarEGravar("conflito-"+tc.nome+".json", func(m map[string]any) {
			m["escolhido"].(map[string]any)["familia"] = tc.revFam
			m["executor_familia"] = tc.execFam
			m["executor_familias"] = tc.execFams
		})
		resp, rc = ValidarContrato(OpcoesValidar{ContratoPath: p})
		if rc != ExitParInvalido || resp["motivo"] != "mesma_familia_executor" {
			t.Errorf("%s: esperava ExitParInvalido/mesma_familia_executor, veio rc=%d resp=%v", tc.nome, rc, resp)
		}
	}
}
