package consumo_test

import (
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// R4 — P6/B3: redutor comum de finais e fragmentos com normalização UTC, exit_code e conflitos.
func TestRegressaoR4P6RedutorFinalEFragmentos(t *testing.T) {
	call := `{"evento":"tool_call","sessao_id":"s-p6","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	resOK := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	resExit1 := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":1,"saida":"Olá"}` + "\n"
	resFusoEq := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fim_em":"2026-12-18T11:00:01-03:00","exit_code":0,"saida":"Olá"}` + "\n"

	// 1. Mesmo instante em fusos equivalentes (14:00:01Z vs 11:00:01-03:00) -> aceito como replay idêntico.
	loteEq, err := consumo.ExtrairDeReader(strings.NewReader(call+resOK+resFusoEq), consumo.OpcoesExtracao{})
	if err != nil {
		t.Fatalf("P6 fuso equivalente deveria ser aceito sem conflito: %v", err)
	}
	if len(loteEq.Eventos) != 1 || loteEq.Eventos[0].CharsResposta == nil || *loteEq.Eventos[0].CharsResposta != 3 {
		t.Fatalf("P6 fuso equivalente: queria 1 evento com 3 chars, veio %+v", loteEq.Eventos)
	}
	if loteEq.Eventos[0].Resultado != "ok" {
		t.Fatalf("P6 fuso equivalente: queria resultado ok, veio %q", loteEq.Eventos[0].Resultado)
	}

	// 2. Final com exit_code divergente (0 -> 1) -> conflito_consumo.
	_, err = consumo.ExtrairDeReader(strings.NewReader(call+resOK+resExit1), consumo.OpcoesExtracao{})
	if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("P6 exit_code 0->1 deveria falhar com conflito_consumo, veio %v", err)
	}

	// 3. Mesmo fragmento_id com 3 -> 5 caracteres ("Olá" vs "longo") -> conflito_consumo.
	frag3 := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fragmento_id":"a","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	frag5 := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fragmento_id":"a","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"longo"}` + "\n"
	_, err = consumo.ExtrairDeReader(strings.NewReader(call+frag3+frag5), consumo.OpcoesExtracao{})
	if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("P6 mesmo fragmento 3->5 chars deveria falhar com conflito_consumo, veio %v", err)
	}

	// 4. Mesmo fragmento_id idêntico (inclusive fuso equivalente) -> replay sem somar duas vezes.
	frag3Fuso := `{"evento":"tool_result","sessao_id":"s-p6","call_id":"1","fragmento_id":"a","fim_em":"2026-12-18T11:00:01-03:00","exit_code":0,"saida":"Olá"}` + "\n"
	loteFrag, err := consumo.ExtrairDeReader(strings.NewReader(call+frag3+frag3Fuso), consumo.OpcoesExtracao{})
	if err != nil {
		t.Fatalf("P6 replay de fragmento com fuso equivalente falhou: %v", err)
	}
	if loteFrag.Eventos[0].CharsResposta == nil || *loteFrag.Eventos[0].CharsResposta != 3 {
		t.Fatalf("P6 replay de fragmento deveria manter 3 chars, veio %v", loteFrag.Eventos[0].CharsResposta)
	}
}

// R4 — P8/S3: catálogo fechado por binário sem heurística universal para -h.
func TestRegressaoR4P8OpcoesPorBinarioSemHeuristicaH(t *testing.T) {
	casos := []struct {
		cmd  string
		quer bool
	}{
		{"grep -h padrao a.go b.go", false}, // -h em grep é --no-filename
		{"grep -h", false},
		{"ls -h /tmp", false}, // -h em ls é --human-readable
		{"df -h", false},      // -h em df é --human-readable
		{"du -h .", false},    // -h em du é --human-readable
		{"grep --help", true},
		{"rg --help", true},
		{"rg -h", true}, // -h em ripgrep é ajuda curta
		{"orq -h", true},
		{"orq help", true},
		{"grep -- --help a.go", false},
		{"grep -e --help a.go", false},
		{"rg -e -h a.go", false},
		{"echo --help", false},
		{"git status # ler && --help", false},
	}
	for _, tc := range casos {
		if got := consumo.AnalisarComandoShell(tc.cmd).ConsultaAjuda; got != tc.quer {
			t.Errorf("P8 AnalisarComandoShell(%q).ConsultaAjuda = %v, queria %v", tc.cmd, got, tc.quer)
		}
	}
}

// R4 — P9/S4: validação estrutural rigorosa de Claude em auto e claude, recusando content numérico 42 e mensagens sem conteúdo/usage.
func TestRegressaoR4P9ClaudeEstruturaEstrita(t *testing.T) {
	invalidos := []string{
		`{"type":"assistant","message":{"content":42}}`,
		`{"type":"assistant","message":{"role":"assistant"}}`,
		`{"type":"assistant","message":{}}`,
		`{"type":"system"}`,
		`{"qualquer":true}`,
	}
	for _, harness := range []string{"auto", "claude"} {
		for _, raw := range invalidos {
			lote, err := consumo.ExtrairDeReader(strings.NewReader(raw), consumo.OpcoesExtracao{Harness: harness})
			if err == nil || output.AsError(err).Code != "formato_desconhecido" {
				t.Errorf("P9 harness=%s raw=%s: queria formato_desconhecido, veio err=%v eventos=%d turnos=%d",
					harness, raw, err, len(lote.Eventos), len(lote.Turnos))
			}
			if len(lote.Turnos) != 0 || len(lote.Eventos) != 0 {
				t.Errorf("P9 harness=%s raw=%s: não deveria materializar turno/evento", harness, raw)
			}
		}
	}

	// Controle positivo: metadado opcional system seguido de fixture sanitizada válida continua funcionando em auto e claude.
	cl, err := os.ReadFile("testdata/claude_sanitizado.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	comSystem := `{"type":"system"}` + "\n" + string(cl)
	for _, harness := range []string{"auto", "claude"} {
		lote, err := consumo.ExtrairDeReader(strings.NewReader(comSystem), consumo.OpcoesExtracao{Harness: harness})
		if err != nil {
			t.Fatalf("P9 harness=%s system+fixture deveria passar: %v", harness, err)
		}
		if len(lote.Eventos) != 3 || len(lote.Turnos) != 2 {
			t.Fatalf("P9 harness=%s queria 3 eventos e 2 turnos, veio %d e %d", harness, len(lote.Eventos), len(lote.Turnos))
		}
	}
}

// R4 — P2/B9 (extrator): conflito de modo_tokens no mesmo turno dentro do mesmo arquivo é recusado.
func TestRegressaoR4P2ConflitoModoMesmoArquivo(t *testing.T) {
	uDelta := `{"evento":"turn_usage","sessao_id":"s-modo","turn_id":"t1","timestamp":"2026-12-18T16:00:00Z","modo_tokens":"delta","tokens_entrada":100}` + "\n"
	uAcum := `{"evento":"turn_usage","sessao_id":"s-modo","turn_id":"t1","timestamp":"2026-12-18T16:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}` + "\n"
	_, err := consumo.ExtrairDeReader(strings.NewReader(uDelta+uAcum), consumo.OpcoesExtracao{})
	if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("P2 delta 100 vs acumulado 100 no mesmo arquivo deveria falhar com conflito_consumo, veio %v", err)
	}
}
