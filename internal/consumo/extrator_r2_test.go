package consumo_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// B2: Catálogo fechado de modelos e scripts no extrator (zero basenames ou sufixos livres).
func TestRegressaoR2B2CatalogoFechadoExtrator(t *testing.T) {
	if got := consumo.AnalisarComandoShell("./marcador-sintetico.sh").Subferramenta; got != "script" {
		t.Fatalf("B2: ./marcador-sintetico.sh deve mapear para \"script\", veio %q", got)
	}
	sessao := `{"evento":"tool_call","sessao_id":"s","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"./marcador-sintetico.sh","modelo":"gpt-marcador-sintetico"}`
	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	ev := lote.Eventos[0]
	if ev.Modelo == nil || *ev.Modelo != "outro" {
		t.Fatalf("B2: modelo livre deve mapear para \"outro\", veio %v", ev.Modelo)
	}
	if ev.Subferramenta == nil || *ev.Subferramenta != "script" {
		t.Fatalf("B2: script livre deve mapear para \"script\", veio %v", ev.Subferramenta)
	}
}

// B3: Replay do mesmo tool_result final sem fragmento_id não duplica chars; ausência de saida é nil (não 0).
func TestRegressaoR2B3EntregaRespostaIdempotenteEAusencia(t *testing.T) {
	call := `{"evento":"tool_call","sessao_id":"s","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	res := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	lote, err := consumo.ExtrairDeReader(strings.NewReader(call+res+res), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader replay: %v", err)
	}
	if lote.Eventos[0].CharsResposta == nil || *lote.Eventos[0].CharsResposta != 3 {
		t.Fatalf("B3: replay do tool_result final deveria manter 3 chars (não 6), veio %v", lote.Eventos[0].CharsResposta)
	}

	resSemSaida := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0}` + "\n"
	loteAus, err := consumo.ExtrairDeReader(strings.NewReader(call+resSemSaida), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader sem saida: %v", err)
	}
	if loteAus.Eventos[0].CharsResposta != nil {
		t.Fatalf("B3: ausência de saida deve ser nil (não 0), veio %d", *loteAus.Eventos[0].CharsResposta)
	}

	resVazia := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":""}` + "\n"
	loteVaz, err := consumo.ExtrairDeReader(strings.NewReader(call+resVazia), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader saida vazia: %v", err)
	}
	if loteVaz.Eventos[0].CharsResposta == nil || *loteVaz.Eventos[0].CharsResposta != 0 {
		t.Fatalf("B3: saida vazia explícita deve ser 0, veio %v", loteVaz.Eventos[0].CharsResposta)
	}
}

// B8: Turno com turn_usage antes de duas chamadas vira compartilhado; chamada com turn_id sem turn_usage gera turno sem usage.
func TestRegressaoR2B8TurnosSemUsageEOrdemInvertida(t *testing.T) {
	usage := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t1","tokens_entrada":25}` + "\n"
	c1 := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	c2 := `{"evento":"tool_call","sessao_id":"s","call_id":"2","turn_id":"t1","inicio_em":"2026-12-18T14:00:01Z","ferramenta":"read","alvo":"a.md"}` + "\n"
	cSemUsage := `{"evento":"tool_call","sessao_id":"s","call_id":"3","turn_id":"t2","inicio_em":"2026-12-18T14:00:02Z","ferramenta":"shell","comando":"orq metricas"}` + "\n"

	lote, err := consumo.ExtrairDeReader(strings.NewReader(usage+c1+c2+cSemUsage), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	if len(lote.Turnos) != 2 {
		t.Fatalf("B8: esperava 2 turnos (t1 com usage + t2 sem usage sintetizado), veio %d", len(lote.Turnos))
	}
	if lote.Turnos[0].EscopoTurno != "compartilhado" || lote.Turnos[0].Ferramenta != nil {
		t.Fatalf("B8: t1 deveria ser compartilhado sem ferramenta única: %+v", lote.Turnos[0])
	}
	if lote.Turnos[1].TemUsage || lote.Turnos[1].EscopoTurno != "unico" || lote.Turnos[1].Ferramenta == nil || *lote.Turnos[1].Ferramenta != "shell" {
		t.Fatalf("B8: t2 deveria ser sintetizado sem usage com ferramenta=shell: %+v", lote.Turnos[1])
	}
}

// S2, S3 e S4 no extrator: filho antes do pai, comentários, echo --help, citação [Output truncated, sleep misto e formato forçado inválido.
func TestRegressaoR2S2S3S4Extrator(t *testing.T) {
	// S2: script_call antes de tool_call no mesmo lote -> FilhoOrfao=false.
	kid := `{"evento":"script_call","sessao_id":"s","call_id":"child","pai_call_id":"1","ferramenta":"shell"}` + "\n"
	pai := `{"evento":"tool_call","sessao_id":"s","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"./run.sh"}` + "\n"
	loteS2, err := consumo.ExtrairDeReader(strings.NewReader(kid+pai), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("S2 ExtrairDeReader: %v", err)
	}
	if loteS2.Eventos[0].FilhoOrfao {
		t.Fatalf("S2: filho antes do pai no mesmo lote não deveria ser órfão: %+v", loteS2.Eventos[0])
	}

	// S3: comentário com #, echo --help, sleep misto e citação [Output truncated na fixture Claude.
	if an := consumo.AnalisarComandoShell("orq snapshot # exemplo && git status"); an.ComandosEscritos != 1 || an.Agrupada {
		t.Fatalf("S3: comentário # não deveria contar como comando extra: %+v", an)
	}
	if an := consumo.AnalisarComandoShell("echo --help"); an.ConsultaAjuda {
		t.Fatalf("S3: echo --help não deveria marcar ConsultaAjuda: %+v", an)
	}
	if an := consumo.AnalisarComandoShell("sleep 2 && orq snapshot"); an.EsperaExplicita {
		t.Fatalf("S3: grupo misto sleep 2 && orq snapshot não deveria ser EsperaExplicita: %+v", an)
	}
	clBytes, err := os.ReadFile(filepath.Join("testdata", "claude_sanitizado.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	clCit := strings.Replace(string(clBytes), "ok snapshot", "exemplo [Output truncated no manual", 1)
	loteCl, err := consumo.ExtrairDeReader(strings.NewReader(clCit), consumo.OpcoesExtracao{Harness: "claude"})
	if err != nil {
		t.Fatalf("S3 claude citação: %v", err)
	}
	if loteCl.Eventos[0].Truncamento {
		t.Fatalf("S3: texto citando [Output truncated não deveria marcar Truncamento=true")
	}

	// S4: formato claude forçado sem linhas válidas deve retornar formato_desconhecido.
	_, err = consumo.ExtrairDeReader(strings.NewReader(`{"qualquer":true}`), consumo.OpcoesExtracao{Harness: "claude"})
	if err == nil || output.AsError(err).Code != "formato_desconhecido" {
		t.Fatalf("S4: formato claude forçado inválido deveria retornar formato_desconhecido, veio %v", err)
	}
}
