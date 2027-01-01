package despacho

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/hcfalso"
)

func TestNormalizarNomeTerminalHC(t *testing.T) {
	casos := []struct {
		in   string
		want string
	}{
		{"tg-901_executor", "tg-901_executor"},
		{"TG-901_Executor", "tg-901_executor"},
		{"  TG 159 / Revisor!  ", "tg-159-revisor"},
		{"_worker", "worker"},
		{"__tg_159", "tg_159"},
		{"___", ""},
		{"---", ""},
		{"t7", ""},
		{"T12", ""},
		{"t1b", ""},
		{"revisão", "revis-o"},
		{"", ""},
		{"nome-muito-longo-para-terminal-herdr-core-que-passa-de-32-chars", "nome-muito-longo-para-terminal-h"},
	}
	for _, tc := range casos {
		got := normalizarNomeTerminalHC(tc.in)
		if got != tc.want {
			t.Errorf("normalizarNomeTerminalHC(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if len(got) > limiteNomeTerminalHC {
			t.Errorf("normalizarNomeTerminalHC(%q) excedeu %d bytes: %d", tc.in, limiteNomeTerminalHC, len(got))
		}
		if got != "" {
			c0 := got[0]
			if !((c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
				t.Errorf("normalizarNomeTerminalHC(%q) = %q não inicia com [a-z0-9]", tc.in, got)
			}
			if ehNomePareceIDHC(got) {
				t.Errorf("normalizarNomeTerminalHC(%q) = %q parece ID de terminal hc", tc.in, got)
			}
		}
	}
}

func TestStartAgentePropagaNameEEvitaColisao(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-name-1")
	srv.RunStatus = "idle"
	srv.RunReported = true
	dir := t.TempDir()

	// Terminal finalizado com o mesmo nome NÃO deve impedir reutilizar o nome base.
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t90",
		Name:    "tg-901_executor",
		State:   "finished",
	})

	hc := srv.Adaptador("d8", dir)
	ad := &ExecHerdrCore{
		Core:       hc,
		Cwd:        dir,
		LabelsBase: map[string]string{"orq.onda": "1", "orq.us": "demo/901", "orq.papel": "implementacao", "orq.rodada": "1"},
	}

	res1, err := ad.StartAgente(ctx, "opencode", "TG-901_Executor", "headless:1", []string{"--auto"})
	if err != nil {
		t.Fatalf("StartAgente r1 falhou: %v", err)
	}
	if len(res1.Resultados) != 1 {
		t.Fatalf("StartAgente r1 sem resultado: %+v", res1)
	}
	term1, err := hc.ObterTerminal(ctx, res1.Resultados[0].Pane)
	if err != nil {
		t.Fatalf("ObterTerminal r1: %v", err)
	}
	if term1.Name != "tg-901_executor" {
		t.Fatalf("esperava name=tg-901_executor na r1, obtido %q", term1.Name)
	}

	// Rodada 2 com antecessor vivo e Missao preenchida: sufixa -r2 sem quebrar validação/resolução.
	ad2 := &ExecHerdrCore{
		Core:       hc,
		Cwd:        dir,
		LabelsBase: map[string]string{"orq.onda": "1", "orq.us": "demo/901", "orq.papel": "implementacao", "orq.rodada": "2"},
		Missao: &IdentidadeMissaoHC{
			TentativaID: "tent-r2-missao",
			CoreID:      "core-name-1",
			OndaID:      "1",
			US:          "demo/901",
			Papel:       "implementacao",
			Rodada:      "2",
			Agente:      "TG-901_Executor",
			Harness:     "opencode",
			WorktreeDir: dir,
		},
	}
	res2, err := ad2.StartAgente(ctx, "opencode", "TG-901_Executor", "headless:2", []string{"--auto"})
	if err != nil {
		t.Fatalf("StartAgente r2 falhou (colisão não tratada?): %v", err)
	}
	term2, err := hc.ObterTerminal(ctx, res2.Resultados[0].Pane)
	if err != nil {
		t.Fatalf("ObterTerminal r2: %v", err)
	}
	if term2.Name != "tg-901_executor-r2" {
		t.Fatalf("esperava name=tg-901_executor-r2 na r2, obtido %q", term2.Name)
	}
	if errVal := ad2.ValidarTerminalMissao(ctx, term2, false); errVal != nil {
		t.Fatalf("ValidarTerminalMissao recusou terminal com sufixo -r2: %v", errVal)
	}
	ad2.Missao.PaneID = term2.Address
	resolvido, errRes := ad2.resolverTerminal(ctx, term2.Address)
	if errRes != nil || resolvido.Address != term2.Address || resolvido.Name != "tg-901_executor-r2" {
		t.Fatalf("resolverTerminal após sufixo -r2: addr=%q name=%q want=%q err=%v", resolvido.Address, resolvido.Name, term2.Address, errRes)
	}

	// Colisão dupla (base + -r2 vivos): deve cair no sufixo numérico -2 dentro de 32 chars.
	ad3 := &ExecHerdrCore{
		Core:       hc,
		Cwd:        dir,
		LabelsBase: map[string]string{"orq.onda": "1", "orq.us": "demo/901", "orq.papel": "implementacao", "orq.rodada": "2"},
	}
	res3, err := ad3.StartAgente(ctx, "opencode", "TG-901_Executor", "headless:3", []string{"--auto"})
	if err != nil {
		t.Fatalf("StartAgente r2b falhou: %v", err)
	}
	term3, err := hc.ObterTerminal(ctx, res3.Resultados[0].Pane)
	if err != nil {
		t.Fatalf("ObterTerminal r2b: %v", err)
	}
	if term3.Name != "tg-901_executor-2" {
		t.Fatalf("esperava name=tg-901_executor-2 na r2b, obtido %q", term3.Name)
	}

	// Nome longo (>32 chars) com colisão deve respeitar limite de 32 bytes.
	longo := "tg-999999_executor_muito_longo_demais"
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t91",
		Name:    normalizarNomeTerminalHC(longo),
		State:   "live",
	})
	ad4 := &ExecHerdrCore{
		Core:       hc,
		Cwd:        dir,
		LabelsBase: map[string]string{"orq.onda": "1", "orq.us": "demo/999", "orq.papel": "implementacao", "orq.rodada": "3"},
	}
	res4, err := ad4.StartAgente(ctx, "opencode", longo, "headless:4", nil)
	if err != nil {
		t.Fatalf("StartAgente nome longo falhou: %v", err)
	}
	term4, err := hc.ObterTerminal(ctx, res4.Resultados[0].Pane)
	if err != nil {
		t.Fatalf("ObterTerminal nome longo: %v", err)
	}
	if len(term4.Name) == 0 || len(term4.Name) > limiteNomeTerminalHC || !strings.HasSuffix(term4.Name, "-r3") {
		t.Fatalf("esperava nome longo truncado com sufixo -r3 (<=32), obtido %q (len=%d)", term4.Name, len(term4.Name))
	}
}

func TestStartAgenteFallbackSemNameEmCorridaTOCTOUEErroListar(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-name-race")
	srv.RunStatus = "idle"
	srv.RunReported = true
	dir := t.TempDir()
	hc := srv.Adaptador("d8-race", dir)

	// 1. Corrida TOCTOU: terminal.run devolve name_taken mesmo após ListarTerminais livre.
	// StartAgente deve fazer fallback único com Name="" sem queimar a tentativa.
	srv.ForcarNameTakenUmaVez = true
	adRace := &ExecHerdrCore{
		Core:       hc,
		Cwd:        dir,
		LabelsBase: map[string]string{"orq.onda": "2", "orq.us": "demo/902", "orq.papel": "implementacao", "orq.rodada": "1"},
	}
	resRace, err := adRace.StartAgente(ctx, "opencode", "tg-902_executor", "headless:race", nil)
	if err != nil {
		t.Fatalf("StartAgente deveria fazer fallback sem name em name_taken, falhou: %v", err)
	}
	termRace, err := hc.ObterTerminal(ctx, resRace.Resultados[0].Pane)
	if err != nil {
		t.Fatalf("ObterTerminal race: %v", err)
	}
	if termRace.Name != "" {
		t.Fatalf("esperava Name vazio após fallback de name_taken, obtido %q", termRace.Name)
	}

	// 2. Erro transitório em ListarTerminais: resolverNomeTerminalHC deve omitir Name ("").
	srv.ErroListarTerminais = true
	if got := resolverNomeTerminalHC(ctx, hc, "tg-903_executor", "1"); got != "" {
		t.Fatalf("com erro em ListarTerminais esperava name vazio, obtido %q", got)
	}
	srv.ErroListarTerminais = false
}
