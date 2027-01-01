package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/worker"
)

// criarHerdrFakeWorker cria um script executável que simula o `herdr` TUI completo
// para os 9 subcomandos de `orq worker *`.
func criarHerdrFakeWorker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	estado := filepath.Join(dir, "estado")
	agentNome := filepath.Join(dir, "agent_nome")
	_ = os.WriteFile(estado, []byte("idle"), 0o644)
	_ = os.WriteFile(agentNome, []byte("tg-192_cli"), 0o644)
	bin := filepath.Join(dir, "herdr")
	script := `#!/bin/sh
ESTADO_ARQ="` + estado + `"
AGENT_NOME_ARQ="` + agentNome + `"
cmd="$1"
sub="$2"
case "$cmd" in
  --version)
    echo "herdr 0.9.5"
    exit 0
    ;;
  pane)
    case "$sub" in
      split)
        echo '{"result":{"pane_id":"wA:p9"}}'
        exit 0
        ;;
      rename|send-keys|close)
        echo '{"result":{"ok":true}}'
        exit 0
        ;;
      report-metadata)
        if [ "$3" = "--source" ] && [ "$4" = "orq" ] && [ "$5" = "--token" ] && [ -n "$6" ] && [ -n "$7" ]; then
          echo '{"result":{"ok":true}}'
          exit 0
        fi
        echo '{"error":{"code":"bad_args","message":"expected --source orq --token K=V PANE_ID"}}'
        exit 1
        ;;
      process-info)
        echo '{"result":{"pid":999999}}'
        exit 0
        ;;
    esac
    ;;
  agent)
    case "$sub" in
      start)
        echo "idle" > "$ESTADO_ARQ"
        echo "$3" > "$AGENT_NOME_ARQ"
        echo '{"result":{"ok":true}}'
        exit 0
        ;;
      get)
        alvo="$3"
        if [ "$alvo" = "nao-existe" ]; then
          echo '{"error":{"code":"agent_not_found","message":"agent not found"}}'
          exit 1
        fi
        st="$(cat "$ESTADO_ARQ")"
        nm="$(cat "$AGENT_NOME_ARQ")"
        echo '{"result":{"agent":{"pane_id":"wA:p9","name":"'"$nm"'","agent":"claude","agent_status":"'"$st"'","session_id":"sess-42"}}}'
        exit 0
        ;;
      prompt)
        echo "working" > "$ESTADO_ARQ"
        echo '{"result":{"ok":true}}'
        exit 0
        ;;
      send-keys)
        echo "idle" > "$ESTADO_ARQ"
        echo '{"result":{"ok":true}}'
        exit 0
        ;;
      read)
        echo '{"result":{"text":"saida visivel herdr"}}'
        exit 0
        ;;
      rename)
        echo "$4" > "$AGENT_NOME_ARQ"
        echo '{"result":{"ok":true}}'
        exit 0
        ;;
      list)
        st="$(cat "$ESTADO_ARQ")"
        nm="$(cat "$AGENT_NOME_ARQ")"
        echo '{"result":{"agents":[{"pane_id":"wA:p9","name":"'"$nm"'","agent":"claude","agent_status":"'"$st"'","session_id":"sess-42"}]}}'
        exit 0
        ;;
    esac
    ;;
esac
echo '{"error":{"code":"unknown","message":"comando nao suportado"}}'
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func rodarWorkerCLI(t *testing.T, env map[string]string, args ...string) (int, worker.Envelope, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		In:     strings.NewReader(""),
		Out:    &out,
		Err:    &errOut,
		Env:    func(k string) string { return env[k] },
		OutTTY: false,
	}
	code := app.Run(append([]string{"worker"}, args...))
	raw := strings.TrimSpace(out.String())
	if raw == "" {
		t.Fatalf("stdout vazio para args=%v (exit=%d stderr=%q)", args, code, errOut.String())
	}
	if strings.Contains(raw, "\n") {
		t.Fatalf("esperava saída JSON em 1 linha, obteve:\n%s", raw)
	}
	var envJSON worker.Envelope
	if err := json.Unmarshal([]byte(raw), &envJSON); err != nil {
		t.Fatalf("JSON inválido %q: %v", raw, err)
	}
	return code, envJSON, raw
}

func TestWorkerCLI9SubcomandosHerdrFake(t *testing.T) {
	herdrBin := criarHerdrFakeWorker(t)
	env := map[string]string{
		"HERDR_ENV":     "1",
		"ORQ_HERDR_BIN": herdrBin,
	}

	// 1. capacidades
	code, ev, _ := rodarWorkerCLI(t, env, "capacidades")
	if code != worker.ExitOK || !ev.OK || ev.Backend != worker.BackendHerdr || ev.BackendOrigem != worker.OrigemEnvHerdrEnv {
		t.Fatalf("capacidades falhou: code=%d ev=%+v", code, ev)
	}

	// 2. abrir (guarda agy com --settings -> exit 2)
	code, ev, _ = rodarWorkerCLI(t, env, "abrir", "tg-192_cli", "--harness", "agy", "--", "--settings", "/tmp/x")
	if code != worker.ExitUso || ev.OK || ev.Erro == nil || ev.Erro.Codigo != "uso" {
		t.Fatalf("guarda agy deveria falhar com exit 2: code=%d ev=%+v", code, ev)
	}

	// 2b. abrir (guarda codex sem --no-daemon -> exit 2)
	code, ev, _ = rodarWorkerCLI(t, env, "abrir", "tg-192_cli", "--harness", "codex", "--", "--model", "gpt-6")
	if code != worker.ExitUso || ev.OK {
		t.Fatalf("guarda codex deveria falhar com exit 2: code=%d ev=%+v", code, ev)
	}

	// 2c. abrir válido
	code, ev, _ = rodarWorkerCLI(t, env, "abrir", "tg-192_cli",
		"--harness", "claude", "--modelo", "claude-opus-5-5", "--esforco", "medium",
		"--papel", "implementacao", "--us", "TG-192", "--rodada", "1",
		"--cwd", t.TempDir(), "--env", "FOO=bar", "--rotulo", "Executor",
	)
	if code != worker.ExitOK || !ev.OK || ev.Sinal != "iniciado" || ev.Worker == nil || ev.Worker.ID != "wA:p9" {
		t.Fatalf("abrir válido falhou: code=%d ev=%+v", code, ev)
	}

	// 3. enviar com --arquivo
	arq := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(arq, []byte("Execute a tarefa"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, ev, _ = rodarWorkerCLI(t, env, "enviar", "tg-192_cli", "--arquivo", arq)
	if code != worker.ExitOK || !ev.OK || ev.Sinal != "entregue" {
		t.Fatalf("enviar --arquivo falhou: code=%d ev=%+v", code, ev)
	}

	// 3b. enviar com --sessao -> exit 6 (nao_suportado)
	code, ev, _ = rodarWorkerCLI(t, env, "enviar", "tg-192_cli", "oi", "--sessao", "sess-42")
	if code != worker.ExitNaoSuportado || ev.OK || ev.Sinal != "nao_suportado" {
		t.Fatalf("enviar --sessao deveria retornar exit 6: code=%d ev=%+v", code, ev)
	}

	// 4. estado (worker working -> exit 0 + worker.estado == working)
	code, ev, _ = rodarWorkerCLI(t, env, "estado", "tg-192_cli", "--filhos")
	if code != worker.ExitOK || !ev.OK || ev.Worker == nil || ev.Worker.Estado != worker.EstadoWorking {
		t.Fatalf("estado falhou: code=%d ev=%+v", code, ev)
	}
	if _, ok := ev.Dados["tem_filhos"]; !ok {
		t.Fatalf("esperava tem_filhos em dados: %+v", ev.Dados)
	}

	// 4b. estado sumiu -> exit 3
	code, ev, _ = rodarWorkerCLI(t, env, "estado", "nao-existe")
	if code != worker.ExitSumiu || ev.OK || ev.Sinal != "sumiu" {
		t.Fatalf("estado sumiu deveria retornar exit 3: code=%d ev=%+v", code, ev)
	}

	// 5. ler
	code, ev, _ = rodarWorkerCLI(t, env, "ler", "tg-192_cli", "--fonte", "visivel")
	if code != worker.ExitOK || !ev.OK || ev.Dados["texto"] != "saida visivel herdr" {
		t.Fatalf("ler falhou: code=%d ev=%+v", code, ev)
	}

	// 6. renomear
	code, ev, _ = rodarWorkerCLI(t, env, "renomear", "tg-192_cli", "--rotulo", "Novo Rotulo", "--label", "fase=r1")
	if code != worker.ExitOK || !ev.OK {
		t.Fatalf("renomear falhou: code=%d ev=%+v", code, ev)
	}

	// 7. fechar sem --forcar enquanto working -> exit 4
	code, ev, _ = rodarWorkerCLI(t, env, "fechar", "tg-192_cli")
	if code != worker.ExitRecusado || ev.OK || ev.Sinal != "recusado_ativo" {
		t.Fatalf("fechar sem --forcar em working deveria retornar exit 4: code=%d ev=%+v", code, ev)
	}

	// 8. tecla (no fake volta para idle)
	code, ev, _ = rodarWorkerCLI(t, env, "tecla", "tg-192_cli", "esc", "enter")
	if code != worker.ExitOK || !ev.OK {
		t.Fatalf("tecla falhou: code=%d ev=%+v", code, ev)
	}

	// 9. listar
	code, ev, _ = rodarWorkerCLI(t, env, "listar")
	if code != worker.ExitOK || !ev.OK {
		t.Fatalf("listar falhou: code=%d ev=%+v", code, ev)
	}

	// 7b. fechar agora em idle -> exit 0
	code, ev, _ = rodarWorkerCLI(t, env, "fechar", "tg-192_cli")
	if code != worker.ExitOK || !ev.OK {
		t.Fatalf("fechar em idle falhou: code=%d ev=%+v", code, ev)
	}

	// Sem backend configurado -> backend_indefinido (exit 2)
	code, ev, _ = rodarWorkerCLI(t, map[string]string{"HOME": t.TempDir()}, "capacidades")
	if code != worker.ExitUso || ev.OK || ev.Sinal != "backend_indefinido" {
		t.Fatalf("sem backend deveria retornar exit 2 backend_indefinido: code=%d ev=%+v", code, ev)
	}
}

func TestS5_ErroDeFlagSaiEmJSONNoStdoutESemStderr(t *testing.T) {
	for _, args := range [][]string{
		{"worker", "estado", "x", "--onda", "abc"},
		{"worker", "abrir", "x", "--flag-inexistente"},
	} {
		var out, errOut bytes.Buffer
		app := &App{
			In:     strings.NewReader(""),
			Out:    &out,
			Err:    &errOut,
			Env:    func(string) string { return "" },
			OutTTY: false,
		}
		code := app.Run(args)
		if code != worker.ExitUso {
			t.Fatalf("args=%v: esperava exit 2, obteve %d (stdout=%q stderr=%q)", args, code, out.String(), errOut.String())
		}
		if errOut.String() != "" {
			t.Fatalf("args=%v: stderr deveria estar vazio, veio %q", args, errOut.String())
		}
		raw := strings.TrimSpace(out.String())
		if raw == "" || strings.Contains(raw, "\n") {
			t.Fatalf("args=%v: esperava 1 linha JSON em stdout, veio %q", args, out.String())
		}
		var ev worker.Envelope
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			t.Fatalf("args=%v: stdout não é JSON válido (%v): %q", args, err, raw)
		}
		if ev.OK || ev.Sinal != "uso" || ev.Erro == nil || ev.Erro.Codigo != "uso" {
			t.Fatalf("args=%v: envelope inesperado: %+v", args, ev)
		}
	}
}
