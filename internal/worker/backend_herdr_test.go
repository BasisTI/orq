package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
)

func criarFakeHerdrScript(t *testing.T, corpo string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "herdr.log")
	binPath := filepath.Join(dir, "herdr")
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> \"" + logPath + "\"\n" +
		corpo + "\n"
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binPath, logPath
}

func lerLinhasLog(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ler log %s: %v", path, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func TestExtrairPaneIDHerdr(t *testing.T) {
	casos := []struct {
		nome string
		in   string
		quer string
	}{
		{"pane_split_v095", `{"result":{"pane":{"pane_id":"wA:p6"}}}`, "wA:p6"},
		{"tab_create_v095", `{"result":{"tab":{"tab_id":"wA:t2"},"root_pane":{"pane_id":"wA:p2"}}}`, "wA:p2"},
		{"result_pane_id", `{"result":{"pane_id":"wA:p3"}}`, "wA:p3"},
		{"result_pane_id_legado", `{"result":{"pane":{"id":"wA:p4"}}}`, "wA:p4"},
		{"top_level_pane_id", `{"pane_id":"wA:p5"}`, "wA:p5"},
		{"texto_puro", "wA:p8\n", "wA:p8"},
		{"vazio_json", `{"result":{}}`, ""},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			if got := extrairPaneIDHerdr([]byte(c.in)); got != c.quer {
				t.Fatalf("extrairPaneIDHerdr(%s) = %q, quer %q", c.in, got, c.quer)
			}
		})
	}
}

func TestBackendHerdrAbrir_CriarAbaNovaEReutilizarExistente(t *testing.T) {
	const corpoFake = `
cmd="$1 $2"
case "$cmd" in
  "api snapshot")
    cat "$SNAPSHOT_FILE"
    exit 0
    ;;
  "tab create")
    echo '{"result":{"tab":{"tab_id":"wA:t2","label":"workers"},"root_pane":{"pane_id":"wA:p2"}}}'
    exit 0
    ;;
  "pane split")
    dir_val=""
    prev=""
    for arg in "$@"; do
      if [ "$prev" = "--direction" ]; then
        dir_val="$arg"
      fi
      prev="$arg"
    done
    if [ "$dir_val" != "right" ] && [ "$dir_val" != "down" ]; then
      echo "error: --direction right|down is required" >&2
      exit 2
    fi
    echo '{"result":{"pane":{"pane_id":"wA:p6"}}}'
    exit 0
    ;;
  "pane rename")
    echo '{"result":{"ok":true}}'
    exit 0
    ;;
  "agent start")
    echo '{"result":{"ok":true}}'
    exit 0
    ;;
esac
echo "comando inesperado: $*" >&2
exit 1
`

	t.Run("criar_aba_nova_com_workspace_env_e_env_ordenado", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		snap := `{"result":{"snapshot":{"workspaces":[{"workspace_id":"wA"}],"tabs":[{"tab_id":"wA:t1","workspace_id":"wA","label":"coord"}],"panes":[{"pane_id":"wA:p1","workspace_id":"wA","tab_id":"wA:t1"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{
					"ORQ_HERDR_BIN":      bin,
					"HERDR_WORKSPACE_ID": "wA",
				}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome:    "tg-201_exec",
			Harness: "agy",
			Cwd:     "/tmp/work",
			Tab:     "workers",
			Rotulo:  "TG-201_Exec",
			Env: map[string]string{
				"Z_VAR": "3",
				"A_VAR": "1",
				"M_VAR": "2",
			},
			Timeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Abrir falhou: %v", err)
		}
		if res.Worker.ID != "wA:p2" || res.Tab != "workers" {
			t.Fatalf("resultado inesperado: %+v", res)
		}
		linhas := lerLinhasLog(t, logPath)
		if len(linhas) != 4 {
			t.Fatalf("esperava 4 chamadas (snapshot, tab create, pane rename, agent start), veio %d:\n%s", len(linhas), strings.Join(linhas, "\n"))
		}
		if linhas[0] != "api snapshot" {
			t.Fatalf("chamada 0 inesperada: %q", linhas[0])
		}
		esperadoCreate := "tab create --workspace wA --label workers --no-focus --cwd /tmp/work --env A_VAR=1 --env M_VAR=2 --env Z_VAR=3"
		if linhas[1] != esperadoCreate {
			t.Fatalf("tab create inesperado:\n  got:  %q\n  want: %q", linhas[1], esperadoCreate)
		}
		if linhas[2] != "pane rename wA:p2 TG-201_Exec" {
			t.Fatalf("pane rename inesperado: %q", linhas[2])
		}
		if !strings.HasPrefix(linhas[3], "agent start tg-201_exec --kind agy --pane wA:p2") {
			t.Fatalf("agent start inesperado: %q", linhas[3])
		}
	})

	t.Run("criar_aba_nova_derivando_workspace_por_HERDR_PANE_ID", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		snap := `{"result":{"snapshot":{"workspaces":[{"workspace_id":"wA"},{"workspace_id":"wB"}],"tabs":[{"tab_id":"wB:t2","workspace_id":"wB","label":"workers"}],"panes":[{"pane_id":"wA:p1","workspace_id":"wA","tab_id":"wA:t1"},{"pane_id":"wB:p9","workspace_id":"wB","tab_id":"wB:t2"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{
					"ORQ_HERDR_BIN": bin,
					"HERDR_PANE_ID": "wA:p1",
				}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "tg-201_exec",
			Tab:  "workers",
		})
		if err != nil {
			t.Fatalf("Abrir falhou: %v", err)
		}
		if res.Worker.ID != "wA:p2" {
			t.Fatalf("esperava pane wA:p2 de tab create, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		if len(linhas) != 2 || linhas[1] != "tab create --workspace wA --label workers --no-focus" {
			t.Fatalf("esperava tab create no workspace wA, veio: %+v", linhas)
		}
	})

	t.Run("reutilizar_aba_existente_com_pane_split_direction_right", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		// Existe aba "workers" em wB (wB:p9) e em wA (wA:p5); deve escolher wA:p5.
		snap := `{"result":{"snapshot":{"workspaces":[{"workspace_id":"wA"},{"workspace_id":"wB"}],"tabs":[{"tab_id":"wB:t2","workspace_id":"wB","label":"workers"},{"tab_id":"wA:t2","label":"workers"}],"panes":[{"pane_id":"wB:p9","workspace_id":"wB","tab_id":"wB:t2"},{"pane_id":"wA:p5","workspace_id":"wA","tab_id":"wA:t2"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{
					"ORQ_HERDR_BIN":      bin,
					"HERDR_WORKSPACE_ID": "wA",
				}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "tg-201_rev",
			Cwd:  "/tmp/repo",
			Tab:  "workers",
			Env:  map[string]string{"B": "2", "A": "1"},
		})
		if err != nil {
			t.Fatalf("Abrir reutilizando aba falhou: %v", err)
		}
		if res.Worker.ID != "wA:p6" {
			t.Fatalf("esperava pane wA:p6, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperadoSplit := "pane split wA:p5 --direction right --no-focus --cwd /tmp/repo --env A=1 --env B=2"
		if len(linhas) != 2 || linhas[1] != esperadoSplit {
			t.Fatalf("pane split inesperado:\n  got:  %+v\n  want: %q", linhas, esperadoSplit)
		}
	})

	t.Run("sem_tab_usa_pane_split_direction_right", func(t *testing.T) {
		bin, logPath := criarFakeHerdrScript(t, corpoFake)
		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "tg-201_sem_tab",
			Cwd:  "/tmp/repo",
			Env:  map[string]string{"K2": "v2", "K1": "v1"},
		})
		if err != nil {
			t.Fatalf("Abrir sem tab falhou: %v", err)
		}
		if res.Worker.ID != "wA:p6" {
			t.Fatalf("esperava wA:p6, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperado := "pane split --direction right --no-focus --cwd /tmp/repo --env K1=v1 --env K2=v2"
		if len(linhas) != 1 || linhas[0] != esperado {
			t.Fatalf("chamada sem tab inesperada:\n  got:  %+v\n  want: %q", linhas, esperado)
		}
	})

	t.Run("sem_env_usa_focused_workspace_id_e_ignora_aba_homonima_anterior", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		// w1 aparece antes de w27 com aba homônima "workers"; foco está em w27.
		snap := `{"result":{"snapshot":{"focused_workspace_id":"w27","workspaces":[{"workspace_id":"w1"},{"workspace_id":"w27"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"workers"},{"tab_id":"w27:t1","workspace_id":"w27","label":"workers"}],"panes":[{"pane_id":"w1:p33","workspace_id":"w1","tab_id":"w1:t1"},{"pane_id":"w27:p35","workspace_id":"w27","tab_id":"w27:t1"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "w1",
			Tab:  "workers",
		})
		if err != nil {
			t.Fatalf("Abrir sem env com focused_workspace_id falhou: %v", err)
		}
		if res.Worker.ID != "wA:p6" {
			t.Fatalf("esperava wA:p6, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperadoSplit := "pane split w27:p35 --direction right --no-focus"
		if len(linhas) != 2 || linhas[1] != esperadoSplit {
			t.Fatalf("esperava split no workspace focado w27 (w27:p35), veio:\n  got:  %+v\n  want: %q", linhas, esperadoSplit)
		}
	})

	t.Run("sem_env_focused_workspace_id_cria_aba_quando_homonima_so_em_outro_workspace", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		// Aba "workers" existe somente em w1; foco está em w27 -> deve criar aba em w27.
		snap := `{"result":{"snapshot":{"focused_workspace_id":"w27","workspaces":[{"workspace_id":"w1"},{"workspace_id":"w27"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"workers"},{"tab_id":"w27:t1","workspace_id":"w27","label":"coord"}],"panes":[{"pane_id":"w1:p33","workspace_id":"w1","tab_id":"w1:t1"},{"pane_id":"w27:p35","workspace_id":"w27","tab_id":"w27:t1"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "w1",
			Tab:  "workers",
			Cwd:  "/tmp/repo",
		})
		if err != nil {
			t.Fatalf("Abrir criando aba no workspace focado falhou: %v", err)
		}
		if res.Worker.ID != "wA:p2" {
			t.Fatalf("esperava wA:p2 de tab create, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperadoCreate := "tab create --workspace w27 --label workers --no-focus --cwd /tmp/repo"
		if len(linhas) != 2 || linhas[1] != esperadoCreate {
			t.Fatalf("esperava tab create em w27, veio:\n  got:  %+v\n  want: %q", linhas, esperadoCreate)
		}
	})

	t.Run("sem_env_e_sem_focused_workspace_id_multi_workspace_nao_desvia_para_homonima", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		// Múltiplos workspaces sem focused_workspace_id nem env vars -> nunca divide w1:p33.
		snap := `{"result":{"snapshot":{"workspaces":[{"workspace_id":"w1"},{"workspace_id":"w27"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"workers"},{"tab_id":"w27:t1","workspace_id":"w27","label":"coord"}],"panes":[{"pane_id":"w1:p33","workspace_id":"w1","tab_id":"w1:t1"},{"pane_id":"w27:p35","workspace_id":"w27","tab_id":"w27:t1"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "w1",
			Tab:  "workers",
		})
		if err != nil {
			t.Fatalf("Abrir multi-workspace sem foco falhou: %v", err)
		}
		if res.Worker.ID != "wA:p2" {
			t.Fatalf("esperava wA:p2 de tab create, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperadoCreate := "tab create --label workers --no-focus"
		if len(linhas) != 2 || linhas[1] != esperadoCreate {
			t.Fatalf("não deveria desviar para pane split de w1; esperava tab create sem --workspace:\n  got:  %+v\n  want: %q", linhas, esperadoCreate)
		}
	})

	t.Run("sem_env_e_sem_focused_workspace_id_workspace_unico_reutiliza_aba", func(t *testing.T) {
		snapFile := filepath.Join(t.TempDir(), "snap.json")
		snap := `{"result":{"snapshot":{"workspaces":[{"workspace_id":"w27"}],"tabs":[{"tab_id":"w27:t1","workspace_id":"w27","label":"workers"}],"panes":[{"pane_id":"w27:p35","workspace_id":"w27","tab_id":"w27:t1"}]}}}`
		if err := os.WriteFile(snapFile, []byte(snap), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAPSHOT_FILE", snapFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)

		ad := &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}
		res, err := ad.Abrir(context.Background(), OpcoesAbrir{
			Nome: "w1",
			Tab:  "workers",
		})
		if err != nil {
			t.Fatalf("Abrir em workspace único sem foco falhou: %v", err)
		}
		if res.Worker.ID != "wA:p6" {
			t.Fatalf("esperava wA:p6, veio %q", res.Worker.ID)
		}
		linhas := lerLinhasLog(t, logPath)
		esperadoSplit := "pane split w27:p35 --direction right --no-focus"
		if len(linhas) != 2 || linhas[1] != esperadoSplit {
			t.Fatalf("esperava reutilização da aba do único workspace:\n  got:  %+v\n  want: %q", linhas, esperadoSplit)
		}
	})
}

func TestBackendHerdrEnviar_FlagsWaitTimeoutEErros(t *testing.T) {
	// Fake estrito do herdr v0.9.5: rejeita --timeout sem --wait com exit 2.
	const corpoFake = `
cmd="$1 $2"
case "$cmd" in
  "agent get")
    st="$(cat "$AGENT_STATUS_FILE")"
    echo '{"result":{"agent":{"pane_id":"wA:p9","name":"w1","agent":"agy","agent_status":"'"$st"'"}}}'
    exit 0
    ;;
  "agent prompt")
    tem_wait=0
    tem_timeout=0
    for arg in "$@"; do
      if [ "$arg" = "--wait" ]; then tem_wait=1; fi
      if [ "$arg" = "--timeout" ]; then tem_timeout=1; fi
    done
    if [ "$tem_timeout" -eq 1 ] && [ "$tem_wait" -eq 0 ]; then
      echo "error: --timeout requires --wait" >&2
      exit 2
    fi
    mode="$(cat "$PROMPT_MODE_FILE")"
    case "$mode" in
      ok)
        echo '{"result":{"ok":true,"status":"working"}}'
        exit 0
        ;;
      ok_done)
        echo "done" > "$AGENT_STATUS_FILE"
        echo '{"result":{"ok":true,"status":"done"}}'
        exit 0
        ;;
      timeout_working)
        echo "working" > "$AGENT_STATUS_FILE"
        echo '{"error":{"code":"timeout","message":"timed out waiting for state"}}' >&2
        exit 1
        ;;
      stalled_idle)
        echo '{"error":{"code":"agent_prompt_stalled","message":"agent did not start working"}}' >&2
        exit 1
        ;;
      usage_exit2)
        echo "error: --timeout requires --wait" >&2
        exit 2
        ;;
      generic_timeout_text)
        echo "invalid flag --timeout value" >&2
        exit 1
        ;;
      blocked)
        echo '{"error":{"code":"agent_blocked","message":"agent is blocked"}}' >&2
        exit 1
        ;;
    esac
    ;;
esac
echo "comando inesperado: $*" >&2
exit 1
`

	preparar := func(t *testing.T, statusInicial, promptMode string) (*BackendHerdrAdapter, string) {
		t.Helper()
		dir := t.TempDir()
		statusFile := filepath.Join(dir, "status")
		modeFile := filepath.Join(dir, "mode")
		if err := os.WriteFile(statusFile, []byte(statusInicial), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modeFile, []byte(promptMode), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_STATUS_FILE", statusFile)
		t.Setenv("PROMPT_MODE_FILE", modeFile)
		bin, logPath := criarFakeHerdrScript(t, corpoFake)
		return &BackendHerdrAdapter{
			Ferramentas: enriquecer.Ferramentas{
				Env: envMap(map[string]string{"ORQ_HERDR_BIN": bin}),
			},
		}, logPath
	}

	t.Run("padrao_sem_esperar_turno_usa_wait_until_working_blocked_e_timeout", func(t *testing.T) {
		ad, logPath := preparar(t, "idle", "ok")
		res, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "executa",
			Timeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Enviar padrão falhou: %v", err)
		}
		if res.Sinal != "entregue" || !res.ConfirmadoWorking || res.Worker.Estado != EstadoWorking {
			t.Fatalf("resultado inesperado: %+v", res)
		}
		linhas := lerLinhasLog(t, logPath)
		esperado := "agent prompt wA:p9 executa --wait --until working --until blocked --timeout 5000"
		if len(linhas) != 2 || linhas[1] != esperado {
			t.Fatalf("chamada agent prompt inesperada:\n  got:  %+v\n  want: %q", linhas, esperado)
		}
	})

	t.Run("padrao_sem_timeout_usa_wait_until_working_blocked", func(t *testing.T) {
		ad, logPath := preparar(t, "idle", "ok")
		res, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:  "w1",
			Texto: "executa",
		})
		if err != nil {
			t.Fatalf("Enviar sem timeout falhou: %v", err)
		}
		if res.Sinal != "entregue" || !res.ConfirmadoWorking {
			t.Fatalf("resultado inesperado: %+v", res)
		}
		linhas := lerLinhasLog(t, logPath)
		esperado := "agent prompt wA:p9 executa --wait --until working --until blocked"
		if len(linhas) != 2 || linhas[1] != esperado {
			t.Fatalf("chamada agent prompt inesperada:\n  got:  %+v\n  want: %q", linhas, esperado)
		}
	})

	t.Run("com_esperar_turno_usa_wait_e_timeout", func(t *testing.T) {
		ad, logPath := preparar(t, "idle", "ok_done")
		res, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:         "w1",
			Texto:        "conclui",
			Timeout:      12 * time.Second,
			EsperarTurno: true,
		})
		if err != nil {
			t.Fatalf("Enviar com --esperar-turno falhou: %v", err)
		}
		if res.Sinal != "entregue" || res.Worker.Estado != EstadoDone {
			t.Fatalf("resultado inesperado: %+v", res)
		}
		linhas := lerLinhasLog(t, logPath)
		esperado := "agent prompt wA:p9 conclui --wait --timeout 12000"
		if len(linhas) != 3 || linhas[1] != esperado {
			t.Fatalf("chamada agent prompt inesperada:\n  got:  %+v\n  want: %q", linhas, esperado)
		}
	})

	t.Run("timeout_com_worker_working_retorna_entregue_timeout_sem_reenviar", func(t *testing.T) {
		ad, logPath := preparar(t, "idle", "timeout_working")
		res, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "lento",
			Timeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("esperava entregue_timeout sem erro, veio: %v", err)
		}
		if res.Sinal != "entregue_timeout" || !res.ConfirmadoWorking || res.Worker.Estado != EstadoWorking {
			t.Fatalf("resultado inesperado: %+v", res)
		}
		linhas := lerLinhasLog(t, logPath)
		prompts := 0
		for _, l := range linhas {
			if strings.HasPrefix(l, "agent prompt ") {
				prompts++
			}
		}
		if prompts != 1 {
			t.Fatalf("nunca deveria reenviar em timeout; prompts=%d (%+v)", prompts, linhas)
		}
	})

	t.Run("stalled_sem_working_retorna_nao_confirmado", func(t *testing.T) {
		ad, _ := preparar(t, "idle", "stalled_idle")
		_, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "travou",
			Timeout: 3 * time.Second,
		})
		var eb *ErroBackend
		if !errors.As(err, &eb) || !errors.Is(err, ErrNaoConfirmado) || eb.Codigo != "nao_confirmado" || eb.ExitCode != ExitNaoConfirmado {
			t.Fatalf("esperava nao_confirmado (exit 5), veio: %+v", err)
		}
	})

	t.Run("erro_de_uso_exit_2_retorna_erro_backend_nunca_nao_confirmado", func(t *testing.T) {
		ad, _ := preparar(t, "idle", "usage_exit2")
		_, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "teste",
			Timeout: 3 * time.Second,
		})
		var eb *ErroBackend
		if !errors.As(err, &eb) || eb.Codigo != "erro_backend" || eb.ExitCode != ExitErroBackend {
			t.Fatalf("erro de uso exit 2 deveria retornar erro_backend (exit 1), veio: %+v", err)
		}
		if errors.Is(err, ErrNaoConfirmado) {
			t.Fatalf("erro de uso exit 2 não pode ser mascarado como ErrNaoConfirmado")
		}
	})

	t.Run("erro_generico_com_palavra_timeout_no_stderr_retorna_erro_backend", func(t *testing.T) {
		ad, _ := preparar(t, "idle", "generic_timeout_text")
		_, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "teste",
			Timeout: 3 * time.Second,
		})
		var eb *ErroBackend
		if !errors.As(err, &eb) || eb.Codigo != "erro_backend" || eb.ExitCode != ExitErroBackend {
			t.Fatalf("erro genérico com substring timeout deveria retornar erro_backend (exit 1), veio: %+v", err)
		}
	})

	t.Run("agent_blocked_retorna_recusado_bloqueado", func(t *testing.T) {
		ad, _ := preparar(t, "idle", "blocked")
		_, err := ad.Enviar(context.Background(), OpcoesEnviar{
			Alvo:    "w1",
			Texto:   "bloqueado",
			Timeout: 3 * time.Second,
		})
		var eb *ErroBackend
		if !errors.As(err, &eb) || !errors.Is(err, ErrRecusadoBloqueado) || eb.ExitCode != ExitRecusado {
			t.Fatalf("esperava recusado_bloqueado (exit 4), veio: %+v", err)
		}
	})
}
