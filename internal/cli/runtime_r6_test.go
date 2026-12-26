package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/semdaemon"
)

type cenarioCLIR6 struct {
	root, dirEstado, inst, sock, logPath string
	cmd                                  *exec.Cmd
	out, errOut                          bytes.Buffer
	done                                 chan struct{}
	waitErr                              error
}

func criarHCFalsoR6(t *testing.T, root string) (bin, stateDir string) {
	t.Helper()
	stateDir = filepath.Join(root, "hc-estado")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(root, "hc-falso-r6.py")
	script := `#!/usr/bin/env python3
import sys, os, json
state = os.environ.get("R6_HC_STATE", "")
mode = os.environ.get("R6_HC_MODE", "none")
cf = os.path.join(state, "count")
def ler():
    try:
        return int(open(cf).read().strip())
    except Exception:
        return 0
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        req = json.loads(line)
    except Exception:
        continue
    i = req.get("id")
    m = req.get("method")
    if m == "hello":
        res = {"core": {"id": "core-hc-r6", "name": "fake"}, "version": "0.1.23"}
    elif m == "server.status":
        res = {"core": {"id": "core-hc-r6", "name": "fake"}, "version": "0.1.23", "pid": 123, "uptime_ms": 1}
    elif m == "terminal.get":
        n = ler() + 1
        try:
            os.makedirs(state, exist_ok=True)
            open(cf, "w").write(str(n))
        except Exception:
            pass
        st = "idle"
        turn = 1
        if mode == "working" and n >= 3:
            st = "working"
        if mode == "turn" and n >= 3:
            turn = 2
        res = {"address": "t7", "pid": 123, "created_ms": 1700000, "state": "live",
               "status": {"state": st}, "reported": True, "turn": turn,
               "labels": {"orq.agente": "coord"}}
    else:
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "error": {"code": -32601, "message": "method not found"}}) + "\n")
        sys.stdout.flush()
        continue
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "result": res}) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, stateDir
}

func iniciarClienteReceptorR6(t *testing.T, hcMode, childScript string) *cenarioCLIR6 {
	t.Helper()
	// Sob a raiz privada do semdaemon (caminho curto para o socket Unix e compatível com a guarda).
	raiz := os.Getenv("ORQ_SEMDAEMON_RAIZ")
	if raiz == "" {
		raiz = t.TempDir()
	}
	root, err := os.MkdirTemp(raiz, "r6")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	dirEstado := filepath.Join(root, "e")
	if err := os.MkdirAll(dirEstado, 0o700); err != nil {
		t.Fatal(err)
	}
	inst := "r6-1"
	p := &cenarioCLIR6{
		root:      root,
		dirEstado: dirEstado,
		inst:      inst,
		sock:      runtime.CaminhoSocketReceptor(dirEstado, inst),
		logPath:   filepath.Join(dirEstado, "receptores", inst+".recibos.json"),
		done:      make(chan struct{}),
	}
	args := []string{"runtime", "receptor", "--instancia", inst, "--dir-estado", dirEstado}
	extra := map[string]string{
		"ORQ_TEST_MAIN":          "1",
		"ORQ_STATE_DIR":          dirEstado,
		"ORQ_LIMPEZA_AUTOMATICA": "0",
	}
	if hcMode != "" {
		hcBin, hcState := criarHCFalsoR6(t, root)
		args = append(args, "--hc-address", "t7")
		extra["ORQ_HC_BIN"] = hcBin
		extra["HC_SESSION"] = "qa"
		extra["R6_HC_MODE"] = hcMode
		extra["R6_HC_STATE"] = hcState
	}
	args = append(args, "--", "sh", "-c", childScript)
	p.cmd = exec.Command(os.Args[0], args...)
	p.cmd.Env = semdaemon.AmbienteIsolado(root, extra)
	p.cmd.Stdout = &p.out
	p.cmd.Stderr = &p.errOut
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("iniciar CLI runtime receptor: %v", err)
	}
	go func() {
		p.waitErr = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Kill()
			select {
			case <-p.done:
			case <-time.After(2 * time.Second):
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if err := runtime.SondarReceptor(ctx, dirEstado, inst); err == nil {
			break
		}
		select {
		case <-p.done:
			t.Fatalf("CLI encerrou antes de abrir o socket: err=%v stderr=%s", p.waitErr, p.errOut.String())
		default:
		}
		if ctx.Err() != nil {
			t.Fatalf("socket do receptor não subiu em 5s: stderr=%s", p.errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return p
}

func (p *cenarioCLIR6) enviarR6(t *testing.T) (runtime.RespostaReceptor, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Receptor iniciado sem --tentativa-id atua no papel coordenador (hc-falso-r6 declara orq.agente=coord),
	// cuja operação real de aviso em PedidoEntrega é "aviso_pendencia".
	return runtime.EnviarParaReceptor(ctx, p.sock, runtime.RequisicaoReceptor{
		InstanciaReceptorID: p.inst,
		ChaveOperacao:       "op1",
		TipoOperacao:        "aviso_pendencia",
		Texto:               "mensagem",
	})
}

func (p *cenarioCLIR6) esperarFimR6(t *testing.T, inicio time.Time, limite time.Duration) {
	t.Helper()
	select {
	case <-p.done:
		if p.waitErr != nil {
			t.Fatalf("CLI runtime receptor saiu com erro: %v (stderr=%s)", p.waitErr, p.errOut.String())
		}
		if dur := time.Since(inicio); dur >= limite {
			t.Fatalf("CLI demorou %s (esperado < %s, sem esperar timeoutAck)", dur, limite)
		}
	case <-time.After(limite):
		t.Fatalf("CLI não encerrou em %s (stderr=%s)", limite, p.errOut.String())
	}
}

func (p *cenarioCLIR6) conferirReciboR6(t *testing.T, estadoEsperado string) {
	t.Helper()
	raw, err := os.ReadFile(p.logPath)
	if err != nil {
		t.Fatalf("ler recibos.json: %v", err)
	}
	var recibos map[string]runtime.EstadoRecibo
	if err := json.Unmarshal(raw, &recibos); err != nil {
		t.Fatalf("recibos.json inválido (%s): %v", string(raw), err)
	}
	rec, ok := recibos["op1"]
	if !ok {
		t.Fatalf("recibo op1 ausente em %s: %s", p.logPath, string(raw))
	}
	if rec.Estado != estadoEsperado || rec.Estado == "pendente" {
		t.Fatalf("recibo op1 deveria estar %q (nunca pendente): %+v", estadoEsperado, rec)
	}
}

// Filho real sob PTY imprime pronto, lê a mensagem e sai sem responder: o CLI precisa detectar
// o término, persistir incerta e responder JSON completo antes de sair, rápido (B4 R6).
func TestR6_B4_CLIFilhoSaiSilenciosoDuranteEntregaPersisteIncertaERespondeJSON(t *testing.T) {
	p := iniciarClienteReceptorR6(t, "", `echo pronto; IFS= read -r l; exit 0`)
	inicio := time.Now()
	resp, err := p.enviarR6(t)
	if err != nil {
		t.Fatalf("cliente deveria receber JSON completo (nunca vazio): err=%v stderr=%s", err, p.errOut.String())
	}
	if resp.Estado != runtime.EntregaIncerta {
		t.Fatalf("filho silencioso deveria responder incerta, veio %+v", resp)
	}
	p.esperarFimR6(t, inicio, 2*time.Second)
	p.conferirReciboR6(t, runtime.EntregaIncerta)
}

// Filho real sob PTY + observador hc simulado imprime resposta e sai imediatamente: com
// transição working/turn e fila zero confirma entregue; sem transição fica incerta; nunca
// deixa o recibo em pendente (B4 R6).
func TestR6_B4_CLIFilhoRespondeESaiComObservadorHCConcluiRecibo(t *testing.T) {
	casos := []struct {
		nome   string
		mode   string
		estado string
		prova  string
	}{
		{"working", "working", runtime.EntregaEntregue, "prova=hc_working"},
		{"turn", "turn", runtime.EntregaEntregue, "prova=hc_turn"},
		{"sem_transicao", "none", runtime.EntregaIncerta, ""},
	}
	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			p := iniciarClienteReceptorR6(t, caso.mode, `IFS= read -r l; echo resposta; exit 0`)
			inicio := time.Now()
			resp, err := p.enviarR6(t)
			if err != nil {
				t.Fatalf("cliente deveria receber JSON final: err=%v stderr=%s", err, p.errOut.String())
			}
			if resp.Estado != caso.estado {
				t.Fatalf("estado divergente: esperado %q, veio %+v", caso.estado, resp)
			}
			if caso.prova != "" && !bytes.Contains([]byte(resp.Evidencia), []byte(caso.prova)) {
				t.Fatalf("evidência esperada com %q, veio %q", caso.prova, resp.Evidencia)
			}
			p.esperarFimR6(t, inicio, 2*time.Second)
			p.conferirReciboR6(t, caso.estado)
		})
	}
}

// Filho real sob PTY sem observador hc e sem --prefixo-ack lê a mensagem, imprime ok-lido e sai
// imediatamente: prova direta com fila zero confirma entregue e grava recibo final (B4 R6).
func TestR6_B4_CLIFilhoImprimeRespostaESaiSemObservadorConfirmaEntregue(t *testing.T) {
	p := iniciarClienteReceptorR6(t, "", `IFS= read -r l; echo ok-lido; exit 0`)
	inicio := time.Now()
	resp, err := p.enviarR6(t)
	if err != nil {
		t.Fatalf("cliente deveria receber JSON entregue: err=%v stderr=%s", err, p.errOut.String())
	}
	if resp.Estado != runtime.EntregaEntregue || !bytes.Contains([]byte(resp.Evidencia), []byte("prova=consumo_pos_escrita")) {
		t.Fatalf("resposta deveria ser entregue com consumo_pos_escrita: %+v", resp)
	}
	p.esperarFimR6(t, inicio, 2*time.Second)
	p.conferirReciboR6(t, runtime.EntregaEntregue)
}
