package consumo_test

import (
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// R6 — P8/S3: análise por utilitário e subcomando (git log -m -h vs git commit -m --help, diff -h, cat -h, grep/rg).
func TestRegressaoR6P8SubcomandosGitEVariantes(t *testing.T) {
	casos := []struct {
		cmd  string
		quer bool
	}{
		{"git log -m -h", true},
		{"git log --help", true},
		{"git commit -m --help", false},
		{"git commit -m -h", false},
		{"git commit --help", true},
		{"git tag -m --help v1", false},
		{"git merge -m --help main", false},
		{"diff -h /dev/null /dev/null", false},
		{"diff --help", true},
		{"cat -h", false}, // semântica POSIX/GNU portátil; ver comentário em shell.go sobre uutils cat
		{"cat --help", true},
		{"grep -h padrao a.go b.go", false},
		{"grep --help", true},
		{"rg -h", true},
		{"rg --help", true},
		{"rg -- --help a.go", false},
		{"echo --help", false},
		{"git status # -h --help", false},
	}
	for _, tc := range casos {
		if got := consumo.AnalisarComandoShell(tc.cmd).ConsultaAjuda; got != tc.quer {
			t.Errorf("R6 P8 AnalisarComandoShell(%q).ConsultaAjuda = %v, queria %v", tc.cmd, got, tc.quer)
		}
	}
}

// R6 — P9/S4: bloco text exige estritamente JSON string (recusa null, ausente, número, objeto, lista, booleano; aceita "" e string válida).
func TestRegressaoR6P9BlocoTextTiposJSON(t *testing.T) {
	invalidos := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":null}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":42}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":{}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":[]}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":true}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"},{"type":"text","text":null}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"},{"type":"tool_use"}]}}`,
	}
	for _, harness := range []string{"auto", "claude"} {
		for _, raw := range invalidos {
			lote, err := consumo.ExtrairDeReader(strings.NewReader(raw), consumo.OpcoesExtracao{Harness: harness})
			if err == nil || output.AsError(err).Code != "formato_desconhecido" {
				t.Errorf("R6 P9 harness=%s raw=%s: queria formato_desconhecido, veio err=%v ev=%d tr=%d",
					harness, raw, err, len(lote.Eventos), len(lote.Turnos))
			}
			if len(lote.Eventos) != 0 || len(lote.Turnos) != 0 {
				t.Errorf("R6 P9 harness=%s raw=%s: não deveria criar fatos ou turnos", harness, raw)
			}
		}
	}

	// Controles positivos: string vazia "" e string válida são aceitas em auto e claude.
	validos := []string{
		`{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":""}]}}`,
		`{"type":"assistant","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"ok"}]}}`,
	}
	for _, harness := range []string{"auto", "claude"} {
		for _, raw := range validos {
			lote, err := consumo.ExtrairDeReader(strings.NewReader(raw), consumo.OpcoesExtracao{Harness: harness})
			if err != nil {
				t.Errorf("R6 P9 controle positivo harness=%s raw=%s falhou: %v", harness, raw, err)
			}
			if len(lote.Turnos) != 1 {
				t.Errorf("R6 P9 controle positivo harness=%s raw=%s queria 1 turno, veio %d", harness, raw, len(lote.Turnos))
			}
		}
	}

	// Fixture sanitizada preservada.
	cl, err := os.ReadFile("testdata/claude_sanitizado.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lote, err := consumo.ExtrairDeReader(strings.NewReader(string(cl)), consumo.OpcoesExtracao{Harness: "auto"})
	if err != nil || len(lote.Eventos) != 3 || len(lote.Turnos) != 2 {
		t.Fatalf("R6 P9 fixture claude_sanitizado falhou: err=%v ev=%d tr=%d", err, len(lote.Eventos), len(lote.Turnos))
	}
}

// R6 — P6/B3 (extrator): fragmento parcial (b=3) + final (6) é aceito no arquivo isolado;
// excesso (a=3 + b=3 + final=3) é recusado.
func TestRegressaoR6P6FragmentoParcialComFinal(t *testing.T) {
	b3 := `{"evento":"tool_result","sessao_id":"s-r6","call_id":"1","fragmento_id":"b","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	final6 := `{"evento":"tool_result","sessao_id":"s-r6","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"OláOlá"}` + "\n"
	lote, err := consumo.ExtrairDeReader(strings.NewReader(b3+final6), consumo.OpcoesExtracao{})
	if err != nil {
		t.Fatalf("R6 P6 b(3)+final(6) deveria ser aceito no arquivo isolado: %v", err)
	}
	if len(lote.Eventos) != 1 || lote.Eventos[0].ResultadoFinalChars == nil || *lote.Eventos[0].ResultadoFinalChars != 6 || len(lote.Eventos[0].Fragmentos) != 1 {
		t.Fatalf("R6 P6 b(3)+final(6) estado inesperado: %+v", lote.Eventos)
	}

	a3 := `{"evento":"tool_result","sessao_id":"s-r6","call_id":"1","fragmento_id":"a","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	final3 := `{"evento":"tool_result","sessao_id":"s-r6","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	if _, err := consumo.ExtrairDeReader(strings.NewReader(a3+b3+final3), consumo.OpcoesExtracao{}); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("R6 P6 excesso a(3)+b(3) > final(3) deveria conflitar, veio %v", err)
	}
}
