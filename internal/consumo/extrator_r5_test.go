package consumo_test

import (
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// R5 — P8/S3: diff -h, cat -h e git commit -m --help não são consulta de ajuda;
// opções legítimas e padrões continuam classificados corretamente.
func TestRegressaoR5P8DiffHeGitCommitMensagem(t *testing.T) {
	casos := []struct {
		cmd  string
		quer bool
	}{
		{"diff -h /dev/null /dev/null", false},
		{"diff -h", false},
		{"cat -h", false},
		{"git commit -m --help", false},
		{"git commit --message --help", false},
		{"git commit --help", true},
		{"diff --help", true},
		{"rg -h", true},
		{"rg --help", true},
		{"grep --help", true},
		{"grep -h padrao a.go b.go", false},
		{"echo --help", false},
		{"git status # --help", false},
	}
	for _, tc := range casos {
		if got := consumo.AnalisarComandoShell(tc.cmd).ConsultaAjuda; got != tc.quer {
			t.Errorf("R5 P8 AnalisarComandoShell(%q).ConsultaAjuda = %v, queria %v", tc.cmd, got, tc.quer)
		}
	}
}

// R5 — P9/S4: blocos malformados (tool_use sem id/nome, text numérico 42) recusados em auto e claude.
func TestRegressaoR5P9BlocosMalformadosRecusados(t *testing.T) {
	malformados := []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":42}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
	}
	for _, harness := range []string{"auto", "claude"} {
		for _, raw := range malformados {
			lote, err := consumo.ExtrairDeReader(strings.NewReader(raw), consumo.OpcoesExtracao{Harness: harness})
			if err == nil || output.AsError(err).Code != "formato_desconhecido" {
				t.Errorf("R5 P9 harness=%s raw=%s: queria formato_desconhecido, veio err=%v ev=%d tr=%d",
					harness, raw, err, len(lote.Eventos), len(lote.Turnos))
			}
			if len(lote.Eventos) != 0 || len(lote.Turnos) != 0 {
				t.Errorf("R5 P9 harness=%s raw=%s: não deveria criar fatos/turnos", harness, raw)
			}
		}
	}

	// Controle positivo: fixture sanitizada válida continua funcionando em auto e claude.
	cl, err := os.ReadFile("testdata/claude_sanitizado.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, harness := range []string{"auto", "claude"} {
		lote, err := consumo.ExtrairDeReader(strings.NewReader(string(cl)), consumo.OpcoesExtracao{Harness: harness})
		if err != nil || len(lote.Eventos) != 3 || len(lote.Turnos) != 2 {
			t.Fatalf("R5 P9 controle positivo harness=%s falhou: err=%v ev=%d tr=%d", harness, err, len(lote.Eventos), len(lote.Turnos))
		}
	}
}

// R5 — P1/P2/P3 (extrator): unificação das regras de conciliação no arquivo único.
func TestRegressaoR5ConciliacaoNoArquivoUnico(t *testing.T) {
	// P1: dois vínculos explícitos incompatíveis (t1 vs t2) da mesma chamada conflitam.
	c1 := `{"evento":"tool_call","sessao_id":"s-r5","call_id":"1","turn_id":"t1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	c2 := `{"evento":"tool_call","sessao_id":"s-r5","call_id":"1","turn_id":"t2","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	if _, err := consumo.ExtrairDeReader(strings.NewReader(c1+c2), consumo.OpcoesExtracao{}); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Errorf("R5 P1 vínculos t1 vs t2 na mesma chamada deveriam conflitar, veio %v", err)
	}

	// P2 pair 3: modo omitido 100 + acumulado 100 no mesmo arquivo promove para acumulado sem erro.
	tOmit := `{"evento":"turn_usage","sessao_id":"s-r5","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","tokens_entrada":100}` + "\n"
	tAcum := `{"evento":"turn_usage","sessao_id":"s-r5","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}` + "\n"
	lP3, err := consumo.ExtrairDeReader(strings.NewReader(tOmit+tAcum), consumo.OpcoesExtracao{})
	if err != nil {
		t.Fatalf("R5 P2 pair 3 omitido+acumulado deveria ser aceito: %v", err)
	}
	if len(lP3.Turnos) != 1 || lP3.Turnos[0].ModoTokens != "acumulado" || lP3.Turnos[0].ModoImplicito {
		t.Fatalf("R5 P2 pair 3 turno esperado acumulado explícito, veio %+v", lP3.Turnos)
	}

	// P2 pair 4: mesmo turno acumulado 100 e 130 no mesmo arquivo conflita.
	tAcum130 := `{"evento":"turn_usage","sessao_id":"s-r5","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":130}` + "\n"
	if _, err := consumo.ExtrairDeReader(strings.NewReader(tAcum+tAcum130), consumo.OpcoesExtracao{}); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Errorf("R5 P2 pair 4 acumulado 100 vs 130 no mesmo arquivo deveria conflitar, veio %v", err)
	}

	// P3 pair 1: chamada revisao + resultado coordenador explícito no mesmo arquivo conflita.
	callRev := `{"evento":"tool_call","sessao_id":"s-r5","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","papel":"revisao","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	resCoord := `{"evento":"tool_result","sessao_id":"s-r5","call_id":"1","fim_em":"2026-12-18T14:00:01Z","papel":"coordenador","exit_code":0,"saida":"ok"}` + "\n"
	if _, err := consumo.ExtrairDeReader(strings.NewReader(callRev+resCoord), consumo.OpcoesExtracao{}); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Errorf("R5 P3 pair 1 revisao vs coordenador explícito no mesmo arquivo deveria conflitar, veio %v", err)
	}

	// P3 pair 5: chamada sem papel + resultado revisao explícito no mesmo arquivo promove para revisao.
	callSemPapel := `{"evento":"tool_call","sessao_id":"s-r5","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	resRev := `{"evento":"tool_result","sessao_id":"s-r5","call_id":"1","fim_em":"2026-12-18T14:00:01Z","papel":"revisao","exit_code":0,"saida":"ok"}` + "\n"
	lP5, err := consumo.ExtrairDeReader(strings.NewReader(callSemPapel+resRev), consumo.OpcoesExtracao{})
	if err != nil {
		t.Fatalf("R5 P3 pair 5 sem papel + revisao falhou: %v", err)
	}
	if len(lP5.Eventos) != 1 || lP5.Eventos[0].Papel != "revisao" || lP5.Eventos[0].PapelImplicito {
		t.Fatalf("R5 P3 pair 5 esperava papel revisao explícito, veio %+v", lP5.Eventos)
	}
}
