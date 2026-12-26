package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/runtime"
)

// ambienteHCIsolado cria sessão e diretórios XDG descartáveis para exercitar o binário `hc`
// real sem tocar no core, socket ou estado do usuário (US #180).
func ambienteHCIsolado(t *testing.T) (hcBin, sessao string, envExtra []string, envMap map[string]string) {
	t.Helper()
	var err error
	hcBin, err = exec.LookPath("hc")
	if err != nil {
		// Tenta ~/.local/bin/hc antes de pular.
		home, _ := os.UserHomeDir()
		cand := filepath.Join(home, ".local", "bin", "hc")
		if _, stErr := os.Stat(cand); stErr == nil {
			hcBin = cand
		} else {
			t.Skipf("hc não disponível no ambiente de teste: %v", err)
		}
	}
	// Diretório curto sob /tmp para respeitar o limite de comprimento de Unix sockets.
	base, err := os.MkdirTemp("", "hc180-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	cfgDir := filepath.Join(base, "cfg")
	stateDir := filepath.Join(base, "st")
	runDir := filepath.Join(base, "run")
	for _, d := range []string{cfgDir, stateDir, runDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	sessao = fmt.Sprintf("orq-t180-%d", time.Now().UnixNano())
	envMap = map[string]string{
		"HC_SESSION":      sessao,
		"HC_SOCKET":       "",
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  stateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	for k, v := range envMap {
		envExtra = append(envExtra, k+"="+v)
	}

	// Confirma que a sessão isolada usa diretórios temporários exclusivos antes de qualquer server stop.
	baseTmp := filepath.Dir(envMap["XDG_STATE_HOME"])
	t.Cleanup(func() {
		if !strings.HasPrefix(envMap["XDG_STATE_HOME"], baseTmp) || envMap["HC_SESSION"] == "" {
			return
		}
		ctxStop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctxStop, hcBin, "server", "stop", "--session", sessao)
		cmd.Env = aplicarEnv(os.Environ(), envMap)
		_ = cmd.Run()
	})
	return hcBin, sessao, envExtra, envMap
}

func aplicarEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, sub := overrides[k]; sub {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if v == "" && k == "HC_SOCKET" {
			// Remove HC_SOCKET herdado para nunca falar com o socket real do usuário.
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

func TestTG180_HCReal_ListGetRunSnapshotERemocaoIsolados(t *testing.T) {
	hcBin, sessao, envExtra, envMap := ambienteHCIsolado(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Confirma versão do hc real (0.1.23+).
	verOut, err := exec.CommandContext(ctx, hcBin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("hc --version: %v (%s)", err, string(verOut))
	}
	t.Logf("hc real testado: %s", strings.TrimSpace(string(verOut)))

	// Exercita a conexão real do produto (AbrirConexaoHC via HerdrCore.abrir, sem injetar Conectar).
	hc := &runtime.HerdrCore{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HC_BIN" {
					return hcBin
				}
				if v, ok := envMap[k]; ok {
					return v
				}
				return os.Getenv(k)
			},
			Timeout: 10 * time.Second,
		},
		Sessao:    sessao,
		DirEstado: t.TempDir(),
		EnvExtra:  envExtra,
	}

	// 1. CoreInfo (hello + server.status) no hc real isolado.
	info, err := hc.CoreInfo(ctx)
	if err != nil {
		t.Fatalf("CoreInfo no hc real: %v", err)
	}
	if strings.TrimSpace(info.CoreID) == "" || info.PID <= 0 {
		t.Fatalf("CoreInfo incompleto: %+v", info)
	}
	// Confirma isolamento real: o estado/socket do core isolado foi criado dentro do XDG temporário.
	entradasState, err := os.ReadDir(envMap["XDG_STATE_HOME"])
	entradasRun, errRun := os.ReadDir(envMap["XDG_RUNTIME_DIR"])
	if (err != nil || len(entradasState) == 0) && (errRun != nil || len(entradasRun) == 0) {
		t.Fatalf("isolamento não comprovado: nenhum arquivo criado nos diretórios XDG isolados (state=%v, run=%v)", err, errRun)
	}

	// 2. terminal.run headless no hc real com argumento marcador para testar ausência de vazamento.
	workDir := t.TempDir()
	tentID := "tent-hc-real-180"
	ran, err := hc.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv: []string{"sh", "-c", "sleep 0.2; echo SEGREDO_ARGV_REAL_180 >/dev/null"},
		Cwd:  workDir,
		Env: map[string]string{
			"AI_MEMORY_SESSION_ORIGIN": "automation",
			"AI_MEMORY_AUTO_HANDOFF":   "off",
		},
		Labels: map[string]string{
			"orq.tentativa_id": tentID,
			"orq.us":           "orq/180",
			"orq.onda":         "477",
		},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("ExecutarHeadless no hc real: %v", err)
	}
	if ran.Address == "" {
		t.Fatalf("ExecutarHeadless não devolveu address: %+v", ran)
	}

	// 3. terminal.list (all=true) e terminal.get reais no hc 0.1.23 (foreground objeto real).
	lista, err := hc.ListarTerminais(ctx, true)
	if err != nil {
		t.Fatalf("ListarTerminais no hc real falhou: %v", err)
	}
	achou := false
	for _, tm := range lista {
		if tm.Address == ran.Address {
			achou = true
			break
		}
	}
	if !achou {
		t.Fatalf("terminal %s não encontrado em ListarTerminais: %+v", ran.Address, lista)
	}

	obtido, err := hc.ObterTerminal(ctx, ran.Address)
	if err != nil {
		t.Fatalf("ObterTerminal(%s) no hc real falhou: %v", ran.Address, err)
	}
	if obtido.Labels["orq.tentativa_id"] != tentID {
		t.Fatalf("label orq.tentativa_id divergente: %+v", obtido.Labels)
	}

	// 4. Snapshot real: sem argv nem cwd vazando no JSON.
	snap, err := hc.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot no hc real falhou: %v", err)
	}
	snapBytes, _ := json.Marshal(snap)
	if strings.Contains(string(snapBytes), "SEGREDO_ARGV_REAL_180") || strings.Contains(string(snapBytes), workDir) {
		t.Fatalf("Snapshot JSON vazou argv ou cwd: %s", string(snapBytes))
	}

	// 5. Aguarda término (state == finished) e testa preservação em PID divergente + remoção segura real.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := hc.ObterTerminal(ctx, ran.Address)
		if err == nil && cur.State == "finished" {
			obtido = cur
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if obtido.State != "finished" {
		t.Fatalf("terminal %s não finalizou no tempo esperado: state=%s", ran.Address, obtido.State)
	}

	errDiv := hc.RemoverTerminalSeguro(ctx, runtime.TerminalInfo{
		Address: ran.Address, PID: obtido.PID + 1, CreatedMs: obtido.CreatedMs, Labels: obtido.Labels,
	}, info.CoreID)
	if !errors.Is(errDiv, runtime.ErrInstanciaDiverge) {
		t.Fatalf("esperado ErrInstanciaDiverge com PID divergente no hc real, veio %v", errDiv)
	}

	if err := hc.RemoverTerminalSeguro(ctx, obtido, info.CoreID); err != nil {
		t.Fatalf("RemoverTerminalSeguro no hc real falhou: %v", err)
	}
}
