package cli

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/semdaemon"
)

func listarMaquinas(t *testing.T, env map[string]string) []central.Maquina {
	t.Helper()
	var ms []central.Maquina
	if err := json.Unmarshal([]byte(ok(t, env, "maquina", "listar")), &ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestMaquinaPelaCLI(t *testing.T) {
	env := ambiente(t)
	if ms := listarMaquinas(t, env); len(ms) != 0 {
		t.Fatalf("ler não registra máquina: %+v", ms)
	}
	if r := rodar(t, env, "maquina", "renomear", "x"); r.code != 5 {
		t.Fatalf("renomear antes de registrar: exit %d %s", r.code, r.err)
	}
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "4")
	host, _ := os.Hostname()
	ms := listarMaquinas(t, env)
	if len(ms) != 1 || ms[0].Hostname == "" || !strings.HasPrefix(host, ms[0].Nome) || !ms[0].Esta || ms[0].Online {
		t.Fatalf("máquinas = %+v (host %s)", ms, host)
	}
	ok(t, env, "maquina", "renomear", "bancada")
	texto := ok(t, env, "--output", "text", "maquina", "listar")
	for _, quer := range []string{"bancada", "offline", "esta máquina"} {
		if !strings.Contains(texto, quer) {
			t.Errorf("listar em texto sem %q: %q", quer, texto)
		}
	}
	if v := ok(t, env, "--output", "text", "onda", "ver", "1"); !strings.Contains(v, "máquina bancada (offline)") {
		t.Errorf("onda ver sem a máquina: %q", v)
	}
	// A segunda máquina da mesma pessoa não toma o nome da primeira.
	outra := map[string]string{}
	for k, v := range env {
		outra[k] = v
	}
	outra["ORQ_STATE_DIR"] = t.TempDir()
	ok(t, outra, "coord", "registrar", "b")
	r := rodar(t, outra, "maquina", "renomear", "bancada")
	if r.code != 4 || !strings.Contains(r.err, "maquina_nome_em_uso") {
		t.Fatalf("nome repetido: exit %d %s", r.code, r.err)
	}
	ok(t, outra, "maquina", "renomear", "velha", "--id", strconv.FormatInt(ms[0].ID, 10))
	if ms := listarMaquinas(t, env); len(ms) != 2 || ms[1].Nome != "velha" {
		t.Fatalf("renomear por id = %+v", ms)
	}
}

// O daemon registra a máquina e a deixa online logo na partida.
func TestDaemonDeixaAMaquinaOnline(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	t.Setenv("ORQ_TEST_MAIN", "1")
	env := ambiente(t)
	for _, v := range enriquecer.VariavelBin {
		env[v] = "/nao/existe/bin"
	}
	sockFalso := env["ORQ_STATE_DIR"] + "/sem.sock"
	env["HERDR_SOCKET_PATH"] = sockFalso
	t.Setenv("HERDR_SOCKET_PATH", sockFalso)
	var r ResultadoDetach
	if err := json.Unmarshal([]byte(ok(t, env, "daemon", "--detach", "--tick", "1h")), &r); err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(r.PID)
	if err != nil {
		t.Fatalf("r = %+v", r)
	}
	t.Cleanup(func() {
		defer semdaemon.Parar(env["ORQ_STATE_DIR"])
		_ = syscall.Kill(pid, syscall.SIGTERM)
		for i := 0; i < 100; i++ {
			if ativo, _, _ := enriquecer.DaemonAtivo(env["ORQ_STATE_DIR"]); !ativo {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Errorf("daemon %d não saiu com SIGTERM", pid)
	})
	ms := listarMaquinas(t, env)
	if len(ms) != 1 || !ms[0].Online {
		t.Fatalf("máquinas = %+v", ms)
	}
}

func TestServidorRecusaTempoInvalido(t *testing.T) {
	r := rodar(t, map[string]string{"ORQ_HEARTBEAT": "2m"}, "servidor")
	if r.code != 2 || !strings.Contains(r.err, "ORQ_OFFLINE_APOS") {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
}
