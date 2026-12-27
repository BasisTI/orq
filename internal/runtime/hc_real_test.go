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
	"syscall"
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

	return hcBin, sessao, envExtra, envMap
}

// registrarCleanupHCIsolado garante o encerramento comprovado do core isolado (sem --session,
// usando HC_SESSION e XDG exclusivos) e limita a remoção aos terminais criados pelo teste (US #180 R2).
func registrarCleanupHCIsolado(t *testing.T, hcBin string, envMap map[string]string, corePID *int64, terminaisCriados *[]string) {
	t.Helper()
	baseTmp := filepath.Dir(envMap["XDG_STATE_HOME"])
	t.Cleanup(func() {
		if *corePID <= 0 {
			return
		}
		if !strings.HasPrefix(envMap["XDG_STATE_HOME"], baseTmp) || envMap["HC_SESSION"] == "" {
			t.Errorf("cleanup recusado: ambiente XDG/HC_SESSION fora do diretório isolado")
			return
		}
		ctxStop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, addr := range *terminaisCriados {
			if strings.TrimSpace(addr) == "" {
				continue
			}
			cmdKill := exec.CommandContext(ctxStop, hcBin, "kill", addr)
			cmdKill.Env = aplicarEnv(os.Environ(), envMap)
			_ = cmdKill.Run()
		}
		// hc 0.1.23 usa HC_SESSION do ambiente; `server stop` não aceita --session.
		cmd := exec.CommandContext(ctxStop, hcBin, "server", "stop")
		cmd.Env = aplicarEnv(os.Environ(), envMap)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("hc server stop isolado falhou: %v (%s)", err, strings.TrimSpace(string(out)))
			return
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(int(*corePID), 0); err != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Errorf("core isolado (pid=%d) ainda vivo após hc server stop", *corePID)
	})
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
	var corePID int64
	var terminaisCriados []string
	registrarCleanupHCIsolado(t, hcBin, envMap, &corePID, &terminaisCriados)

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
	corePID = info.PID

	// 1b. Assina events.subscribe no hc 0.1.23 real e comprova entrega de notificação real (terminal string).
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	evCh, err := hc.AssinarEventos(subCtx)
	if err != nil {
		t.Fatalf("AssinarEventos no hc real: %v", err)
	}
	select {
	case snapEv := <-evCh:
		if snapEv.Kind != "snapshot" {
			t.Fatalf("primeiro evento deveria ser snapshot, veio %+v", snapEv)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando snapshot inicial de events.subscribe no hc real")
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
	terminaisCriados = append(terminaisCriados, ran.Address)

	// Confirma recebimento de evento real no canal AssinarEventos para o terminal criado.
	evRecebido := false
	deadlineEv := time.After(3 * time.Second)
	for !evRecebido {
		select {
		case ev, ok := <-evCh:
			if !ok {
				t.Fatal("canal de eventos fechou antes de receber notificação do terminal")
			}
			if ev.Kind == "terminal" && ev.Terminal != nil && ev.Terminal.Address == ran.Address {
				evRecebido = true
			}
		case <-deadlineEv:
			t.Fatalf("terminal %s sem evento real recebido em events.subscribe dentro de 3s", ran.Address)
		}
	}
	subCancel()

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
