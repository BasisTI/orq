package consumo_test

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// R3 — B3: Resultado final sem saída completado depois por "Olá" no mesmo arquivo,
// rejeição de finais divergentes ("Olá" vs "diferente") e replay idêntico.
func TestRegressaoR3B3ResultadoFinalMesclagemEConflito(t *testing.T) {
	call := `{"evento":"tool_call","sessao_id":"s3","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	resSem := `{"evento":"tool_result","sessao_id":"s3","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0}` + "\n"
	resOla := `{"evento":"tool_result","sessao_id":"s3","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	resDif := `{"evento":"tool_result","sessao_id":"s3","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"diferente"}` + "\n"

	// 1. Sem saída -> completado com "Olá" no mesmo arquivo -> 3 chars.
	l1, err := consumo.ExtrairDeReader(strings.NewReader(call+resSem+resOla), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("B3 completar no mesmo arquivo: %v", err)
	}
	if l1.Eventos[0].CharsResposta == nil || *l1.Eventos[0].CharsResposta != 3 {
		t.Fatalf("B3 esperava 3 chars após completar resultado sem saída, veio %v", l1.Eventos[0].CharsResposta)
	}

	// 2. Ordem inversa ("Olá" -> sem saída) preserva 3 chars.
	l2, err := consumo.ExtrairDeReader(strings.NewReader(call+resOla+resSem), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("B3 inverso: %v", err)
	}
	if l2.Eventos[0].CharsResposta == nil || *l2.Eventos[0].CharsResposta != 3 {
		t.Fatalf("B3 inverso deveria preservar 3 chars, veio %v", l2.Eventos[0].CharsResposta)
	}

	// 3. Finais divergentes ("Olá" vs "diferente") -> erro conflito_consumo!
	_, err = consumo.ExtrairDeReader(strings.NewReader(call+resOla+resDif), consumo.OpcoesExtracao{Harness: "canonico"})
	if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("B3 finais divergentes deveriam retornar conflito_consumo, veio %v", err)
	}
}

// R3 — B8: Chamada duplicada pelo mesmo call_id antes de turn_usage NÃO transforma turno unico em compartilhado.
func TestRegressaoR3B8ChamadaDuplicadaMantemUnico(t *testing.T) {
	c1 := `{"evento":"tool_call","sessao_id":"s8","call_id":"1","turn_id":"t1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	u1 := `{"evento":"turn_usage","sessao_id":"s8","turn_id":"t1","timestamp":"2026-12-18T14:00:01Z","tokens_entrada":25}` + "\n"

	lote, err := consumo.ExtrairDeReader(strings.NewReader(c1+c1+u1), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("B8 duplicada: %v", err)
	}
	if len(lote.Eventos) != 1 || len(lote.Turnos) != 1 {
		t.Fatalf("B8 esperava 1 evento e 1 turno, veio ev=%d tr=%d", len(lote.Eventos), len(lote.Turnos))
	}
	if lote.Turnos[0].EscopoTurno != "unico" || lote.Turnos[0].Ferramenta == nil || *lote.Turnos[0].Ferramenta != "shell" {
		t.Fatalf("B8 chamada duplicada não deveria tornar turno compartilhado: %+v", lote.Turnos[0])
	}
}

// R3 — S3: Opções reais de ajuda em rg/grep contam; padrões após -- ou -e e echo --help não contam.
func TestRegressaoR3S3AjudaRgGrepVsPadroes(t *testing.T) {
	casos := []struct {
		cmd  string
		quer bool
	}{
		{"rg --help", true},
		{"rg -h", true},
		{"grep --help", true},
		{"grep -h padrao a.go b.go", false},
		{"grep -h", false},
		{"grep -e --help arquivo.go", false},
		{"grep -- --help arquivo.go", false},
		{"rg -- \"--help\" arquivo.go", false},
		{"rg -e -h arquivo.go", false},
		{"echo --help", false},
		{"git status # ler && help", false},
	}
	for _, tc := range casos {
		if got := consumo.AnalisarComandoShell(tc.cmd).ConsultaAjuda; got != tc.quer {
			t.Errorf("S3 AnalisarComandoShell(%q).ConsultaAjuda = %v, queria %v", tc.cmd, got, tc.quer)
		}
	}
}

// R3 — S4: Claude com mensagem vazia ou apenas system deve ser recusado; system seguido de evento válido aceito.
func TestRegressaoR3S4ClaudeEstruturaMinima(t *testing.T) {
	invalidos := []string{
		`{"type":"assistant","message":{}}`,
		`{"type":"system"}`,
		`{"qualquer":true}`,
	}
	for _, in := range invalidos {
		_, err := consumo.ExtrairDeReader(strings.NewReader(in), consumo.OpcoesExtracao{Harness: "claude"})
		if err == nil || output.AsError(err).Code != "formato_desconhecido" {
			t.Errorf("S4 entrada %s deveria falhar com formato_desconhecido, veio %v", in, err)
		}
	}

	// Evento system opcional seguido de evento assistant válido continua suportado.
	valido := strings.Join([]string{
		`{"type":"system","sessionId":"s-val"}`,
		`{"type":"assistant","sessionId":"s-val","timestamp":"2026-12-18T13:00:00Z","message":{"id":"m1","role":"assistant","model":"claude-fable-5-2","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"orq snapshot"}}]}}`,
	}, "\n")
	lote, err := consumo.ExtrairDeReader(strings.NewReader(valido), consumo.OpcoesExtracao{Harness: "claude"})
	if err != nil {
		t.Fatalf("S4 system + assistant válido deveria ser aceito: %v", err)
	}
	if len(lote.Eventos) != 1 || len(lote.Turnos) != 1 {
		t.Fatalf("S4 esperava 1 evento e 1 turno, veio ev=%d tr=%d", len(lote.Eventos), len(lote.Turnos))
	}
}

// R3 — B4: tool_result isolado sem papel marca PapelImplicito=true e detecta erro de uso estruturado orq.
func TestRegressaoR3B4ResultadoIsoladoPapelEErroUso(t *testing.T) {
	resOrq := `{"evento":"tool_result","sessao_id":"s4","call_id":"c1","fim_em":"2026-12-18T14:00:01Z","exit_code":2,"is_error":true,"saida":"{\"error\":{\"code\":\"uso\",\"cause\":\"unknown flag\"}}"}`
	lote, err := consumo.ExtrairDeReader(strings.NewReader(resOrq), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("B4 extrair resultado isolado: %v", err)
	}
	ev := lote.Eventos[0]
	if !ev.ResultadoIsolado || !ev.PapelImplicito {
		t.Fatalf("B4 esperava ResultadoIsolado=true e PapelImplicito=true: %+v", ev)
	}
	if !ev.ErroUso || ev.Resultado != "erro_uso" {
		t.Fatalf("B4 resultado isolado com envelope orq uso deveria marcar ErroUso=true: %+v", ev)
	}
}
