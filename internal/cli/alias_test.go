package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/alias"
)

func rodarAliasCLI(t *testing.T, outTTY bool, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		In:     strings.NewReader(""),
		Out:    &out,
		Err:    &errOut,
		Env:    func(string) string { return "" },
		OutTTY: outTTY,
	}
	rc := app.Run(args)
	return rc, out.String(), errOut.String()
}

func TestCLIAliasSelecionarEValidar(t *testing.T) {
	fix14 := filepath.Join("..", "alias", "testdata", "orquestrador-14-aliases.toml")
	fixLocal := filepath.Join("..", "alias", "testdata", "orquestrador-local-sintetico.toml")
	tmp := t.TempDir()
	contratoPath := filepath.Join(tmp, "contrato.json")

	// 1. Selecionar com emissão atômica e conferência de pane (JSON fora de TTY)
	rc, out, errOut := rodarAliasCLI(t, false,
		"alias", "selecionar",
		"--config", fix14,
		"--papel", "revisao",
		"--onda", "500",
		"--projeto", "exemplo",
		"--us", "TG-185",
		"--rodada", "1",
		"--sha", "a1b2c3d",
		"--executor-alias", "implementacao-agy",
		"--modelo-efetivo-pane", "gpt-6.3-astra",
		"--saida", contratoPath,
	)
	if rc != alias.ExitOK || errOut != "" {
		t.Fatalf("selecionar falhou: rc=%d err=%q out=%q", rc, errOut, out)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("stdout não é JSON válido: %v (%s)", err, out)
	}
	if resp["status"] != "selecionado" || resp["escolhido"].(map[string]any)["alias"] != "revisao-padrao" {
		t.Fatalf("resposta inesperada: %v", resp)
	}

	// 2. Validar por argumento posicional
	rc, out, errOut = rodarAliasCLI(t, false,
		"alias", "validar", contratoPath,
		"--config", fix14,
		"--sha", "a1b2c3d",
		"--modelo-efetivo-pane", "gpt-6.3-astra",
	)
	if rc != alias.ExitOK || errOut != "" {
		t.Fatalf("validar posicional falhou: rc=%d err=%q out=%q", rc, errOut, out)
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp["status"] != "contrato_valido" {
		t.Fatalf("validar posicional resposta=%q err=%v", out, err)
	}

	// 3. Validar por --contrato com política alterada (rc 6, stderr vazio)
	rc, out, errOut = rodarAliasCLI(t, false,
		"alias", "validar",
		"--contrato", contratoPath,
		"--config", fix14,
		"--local-config", fixLocal,
	)
	if rc != alias.ExitDespachoStale || errOut != "" {
		t.Fatalf("validar politica alterada: rc=%d err=%q out=%q", rc, errOut, out)
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp["status"] != "politica_alterada" {
		t.Fatalf("politica_alterada resposta=%q err=%v", out, err)
	}

	// 4. Pane divergente via CLI retorna rc 5 sem poluir stderr
	rc, out, errOut = rodarAliasCLI(t, false,
		"alias", "selecionar",
		"--config", fix14,
		"--papel", "revisao",
		"--executor-alias", "implementacao-agy",
		"--modelo-efetivo-pane", "",
	)
	if rc != alias.ExitPaneDivergente || errOut != "" {
		t.Fatalf("pane vazio: rc=%d err=%q out=%q", rc, errOut, out)
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp["status"] != "pane_divergente" {
		t.Fatalf("pane_divergente resposta=%q err=%v", out, err)
	}

	// 5. Executor vazio explícito via StringArrayVar retorna rc 4
	rc, out, errOut = rodarAliasCLI(t, false,
		"alias", "selecionar",
		"--config", fix14,
		"--papel", "revisao",
		"--executor-modelo", "",
	)
	if rc != alias.ExitParInvalido || errOut != "" {
		t.Fatalf("executor-modelo vazio: rc=%d err=%q out=%q", rc, errOut, out)
	}

	// 6. Modo texto em TTY
	rc, out, errOut = rodarAliasCLI(t, true,
		"alias", "selecionar",
		"--config", fix14,
		"--papel", "implementacao",
	)
	if rc != alias.ExitOK || errOut != "" || !strings.Contains(out, "status: selecionado") || !strings.Contains(out, "escolhido: implementacao-agy") {
		t.Fatalf("modo texto inesperado: rc=%d err=%q out=%q", rc, errOut, out)
	}

	// 7. Validar sem caminho retorna rc 2
	rc, out, errOut = rodarAliasCLI(t, false, "alias", "validar")
	if rc != alias.ExitUsoOuConfig || errOut != "" {
		t.Fatalf("validar sem caminho: rc=%d err=%q out=%q", rc, errOut, out)
	}
}
