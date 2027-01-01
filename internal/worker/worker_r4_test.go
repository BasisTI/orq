package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	orqrt "github.com/BasisTI/orq/internal/runtime"
)

// varHCFalso faz o próprio binário de teste agir como `hc connect` (R4): o lançador real de
// subprocesso (orqrt.AbrirConexaoHC*) o executa via ORQ_HC_BIN, sem ConectarSessao injetado.
const (
	varHCFalso    = "ORQ_WORKER_TESTE_HC_FALSO"
	varHCFalsoLog = "ORQ_WORKER_TESTE_HC_FALSO_LOG"
)

func TestMain(m *testing.M) {
	if os.Getenv(varHCFalso) == "1" {
		os.Exit(servirHCFalsoSubprocesso(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// servirHCFalsoSubprocesso escolhe o core como o hc real: --session tem precedência,
// depois HC_SESSION, depois HC_SOCKET; sem nada é a sessão padrão (core-A). Cada sessão tem
// um terminal t1 chamado X. Registra args e ambiente efetivo no arquivo de log.
func servirHCFalsoSubprocesso(args []string) int {
	if len(args) == 0 || args[0] != "connect" {
		fmt.Fprintln(os.Stderr, "hc falso: só conhece connect")
		return 2
	}
	sessao, temFlag := "", false
	for i := 1; i < len(args); i++ {
		if args[i] == "--session" && i+1 < len(args) {
			sessao, temFlag = args[i+1], true
		}
	}
	hcSess, temHCSess := os.LookupEnv("HC_SESSION")
	hcSock, temHCSock := os.LookupEnv("HC_SOCKET")
	if !temFlag {
		switch {
		case temHCSess && hcSess != "":
			sessao = hcSess
		case temHCSock && hcSock != "":
			sessao = "socket:" + hcSock
		}
	}
	core := "core-A"
	switch sessao {
	case "":
	case "b":
		core = "core-B"
	default:
		core = "core-" + sessao
	}
	if p := os.Getenv(varHCFalsoLog); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "args=%s HC_SESSION=%s HC_SOCKET=%s core=%s\n", strings.Join(args, " "), descreverVar(hcSess, temHCSess), descreverVar(hcSock, temHCSock), core)
			_ = f.Close()
		}
	}
	srv := novoHCFake()
	srv.coreID = core
	srv.terminals["t1"] = map[string]any{
		"address": "t1", "name": "X", "state": "live", "pid": int64(4242),
		"status": map[string]any{"state": "idle"}, "reported": true,
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	out := bufio.NewWriter(os.Stdout)
	for sc.Scan() {
		var req struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		res, rpcErr := srv.handle(req.Method, req.Params)
		resp := map[string]any{"jsonrpc": "2.0", "id": *req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = res
		}
		b, _ := json.Marshal(resp)
		_, _ = out.Write(append(b, '\n'))
		_ = out.Flush()
	}
	return 0
}

func descreverVar(v string, ok bool) string {
	if !ok {
		return "<ausente>"
	}
	return "[" + v + "]"
}

// TestR4_SessaoPadraoHCNaoHerdaHCSessionDoChamador cobre o R3 Sério 1 pelo subprocesso real.
func TestR4_SessaoPadraoHCNaoHerdaHCSessionDoChamador(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		nome       string
		envProc    map[string]string // ambiente real do processo (herdado pelo filho)
		coreReg    string
		canalReg   string
		argsEsper  string
		coreEsper  string
		sessaoResl string // HC_SESSION visto pelo resolver (Servico.Env)
	}{
		{"padrao_com_HC_SESSION_b_no_chamador", map[string]string{"HC_SESSION": "b"}, "core-A", CanalPadraoHC, "args=connect ", "core=core-A", "b"},
		{"padrao_com_HC_SESSION_b_e_HC_SOCKET_no_chamador", map[string]string{"HC_SESSION": "b", "HC_SOCKET": "/tmp/orq-r4-sock-b"}, "core-A", CanalPadraoHC, "args=connect ", "core=core-A", "b"},
		{"controle_sem_HC_SESSION", nil, "core-A", CanalPadraoHC, "args=connect ", "core=core-A", ""},
		{"nomeada_b_com_HC_SESSION_a_no_chamador", map[string]string{"HC_SESSION": "a", "HC_SOCKET": "/tmp/orq-r4-sock-a"}, "core-B", "b", "args=connect --session b ", "core=core-B", "a"},
		{"nomeada_b_sem_HC_SESSION", nil, "core-B", "b", "args=connect --session b ", "core=core-B", ""},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "hc.log")
			t.Setenv(varHCFalso, "1")
			t.Setenv(varHCFalsoLog, log)
			for _, k := range []string{"HC_SESSION", "HC_SOCKET"} {
				t.Setenv(k, "")
				_ = os.Unsetenv(k)
			}
			for k, v := range c.envProc {
				t.Setenv(k, v)
			}
			st := novoStoreFake()
			_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
				OndaID: 528, Nome: "X", Backend: BackendHC, IDNativo: "t1",
				CoreID: c.coreReg, CanalRuntime: c.canalReg, US: "TG-192",
			})
			envServ := map[string]string{"ORQ_HC_BIN": exe}
			if c.sessaoResl != "" {
				envServ["HC_SESSION"] = c.sessaoResl
			}
			svc := &Servico{
				Env:   envMap(envServ),
				Store: st,
				Backends: map[string]Backend{
					BackendHC: &BackendHCAdapter{
						Core: &orqrt.HerdrCore{
							Sessao:      c.sessaoResl,
							Ferramentas: enriquecer.Ferramentas{Env: envMap(map[string]string{"ORQ_HC_BIN": exe})},
						},
						HerdrAppDisponivel: func(context.Context) bool { return false },
					},
				},
			}
			res := svc.Estado(context.Background(), "", 528, "X", false)
			if res.ExitCode != ExitOK || !res.Envelope.OK {
				bruto, _ := os.ReadFile(log)
				t.Fatalf("estado X: exit=%d env=%+v\nlog do hc falso:\n%s", res.ExitCode, res.Envelope, bruto)
			}
			bruto, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("hc falso não foi executado como subprocesso: %v", err)
			}
			linhas := strings.Split(strings.TrimSpace(string(bruto)), "\n")
			for _, l := range linhas {
				if !strings.HasPrefix(l, c.argsEsper) {
					t.Fatalf("args inesperados no hc connect: %q (esperava prefixo %q)", l, c.argsEsper)
				}
				if !strings.Contains(l, "HC_SESSION=<ausente>") || !strings.Contains(l, "HC_SOCKET=<ausente>") {
					t.Fatalf("o hc connect herdou a seleção de sessão do chamador: %q", l)
				}
				if !strings.HasSuffix(l, c.coreEsper) {
					t.Fatalf("hc connect conectou no core errado: %q (esperava %s)", l, c.coreEsper)
				}
			}
		})
	}
}

// TestR4_ListarHerdrIgualdadeEstritaDeCanal cobre o R3 Sério 2 nos dois sentidos.
func TestR4_ListarHerdrIgualdadeEstritaDeCanal(t *testing.T) {
	dir := t.TempDir()
	herdrBin := filepath.Join(dir, "herdr")
	script := `#!/bin/sh
if [ "$1" = "agent" ] && [ "$2" = "list" ]; then
  echo '{"result":{"agents":[{"pane_id":"wA:p9","name":"X","agent":"claude","agent_status":"idle"}]}}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(herdrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		nome     string
		canalReg string
		local    string // HERDR_SESSION do chamador ("" = sessão padrão)
		total    int
	}{
		{"central_vazio_local_b", "", "b", 0},
		{"central_padrao_local_b", CanalPadraoHerdr, "b", 0},
		{"central_a_local_b", "a", "b", 0},
		{"central_b_local_padrao", "b", "", 0},
		{"central_b_local_b", "b", "b", 1},
		{"central_vazio_local_padrao", "", "", 1},
		{"central_padrao_local_padrao", CanalPadraoHerdr, "", 1},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			st := novoStoreFake()
			_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
				OndaID: 528, Nome: "X", Backend: BackendHerdr, IDNativo: "wA:p9",
				CanalRuntime: c.canalReg, US: "TG-192",
			})
			env := map[string]string{"ORQ_HERDR_BIN": herdrBin}
			if c.local != "" {
				env["HERDR_SESSION"] = c.local
			}
			svc := &Servico{
				Env:   envMap(env),
				Store: st,
				Backends: map[string]Backend{
					BackendHerdr: &BackendHerdrAdapter{Ferramentas: enriquecer.Ferramentas{Env: envMap(env)}},
				},
			}
			res := svc.Listar(context.Background(), BackendHerdr, 528)
			if res.ExitCode != ExitOK || !res.Envelope.OK {
				t.Fatalf("listar falhou: %+v", res)
			}
			ws, _ := res.Envelope.Dados["workers"].([]WorkerInfo)
			if len(ws) != c.total {
				t.Fatalf("canal registrado=%q local=%q: total=%d, esperava %d (%+v)", c.canalReg, c.local, len(ws), c.total, ws)
			}
			if c.total == 1 && (ws[0].US != "TG-192" || ws[0].Onda != 528) {
				t.Fatalf("esperava metadados de TG-192/onda 528, veio %+v", ws[0])
			}
		})
	}
}

func TestR4_RegistroCompativelHerdrMatriz(t *testing.T) {
	for _, c := range []struct {
		reg, local string
		ok         bool
	}{
		{"", "b", false}, {"b", "", false}, {"a", "b", false},
		{"b", "b", true}, {"", "", true}, {CanalPadraoHerdr, "", true}, {"", CanalPadraoHerdr, true},
		{CanalPadraoHerdr, "b", false}, {" b ", "b", true},
	} {
		got := registroCompativelComSessao(BackendHerdr, "", c.local, central.WorkerSessao{CanalRuntime: c.reg})
		if got != c.ok {
			t.Errorf("reg=%q local=%q: compatível=%v, esperava %v", c.reg, c.local, got, c.ok)
		}
	}
}
