package cli

import (
	"encoding/json"
	"github.com/BasisTI/orq/internal/apiteste"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/semdaemon"
)

func portaLivre(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// Com --espera-servidor, o daemon que sobe antes do orq servidor espera por ele em vez de morrer.
func TestDaemonEsperaOServidorNaPartida(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	t.Setenv("ORQ_TEST_MAIN", "1")
	env := ambiente(t)
	for _, v := range enriquecer.VariavelBin {
		env[v] = "/nao/existe/bin"
	}
	sockFalso := filepath.Join(t.TempDir(), "sem.sock")
	env["HERDR_SOCKET_PATH"] = sockFalso
	t.Setenv("HERDR_SOCKET_PATH", sockFalso)
	endereco := portaLivre(t)
	env["ORQ_SERVIDOR_URL"] = "http://" + endereco

	// Sem a flag, o servidor fora do ar é falha de partida.
	if r := rodar(t, env, "daemon", "--detach", "--tick", "1h"); r.code != 4 || !strings.Contains(r.err, "daemon_nao_subiu") || !strings.Contains(r.err, "servidor_indisponivel") {
		t.Fatalf("sem espera: %d %s", r.code, r.err)
	}

	apiteste.ServidorDepois(t, env["ORQ_DATABASE_URL"], endereco, 1500*time.Millisecond)
	t.Cleanup(func() { semdaemon.Parar(env["ORQ_STATE_DIR"]) })
	var r ResultadoDetach
	if err := json.Unmarshal([]byte(ok(t, env, "daemon", "--detach", "--tick", "1h", "--espera-servidor", "1m")), &r); err != nil || r.Estado != "iniciado" {
		t.Fatalf("com espera: %+v, %v", r, err)
	}
	log, _ := os.ReadFile(r.Log)
	if !strings.Contains(string(log), "esperando o orq servidor") {
		t.Errorf("o log não diz que esperou:\n%s", log)
	}
	pid, err := strconv.Atoi(r.PID)
	if err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

// Quem vem do SQLite não pode achar que perdeu os dados: o erro de servidor não configurado diz que o
// central.db segue lá e como voltar.
func TestSemURLAvisaDoCentralDBAntigo(t *testing.T) {
	env := ambiente(t)
	delete(env, "ORQ_SERVIDOR_URL")
	if r := rodar(t, env, "snapshot"); strings.Contains(r.err, "central.db") {
		t.Fatalf("falou do central.db sem ele existir: %s", r.err)
	}
	antigo := filepath.Join(env["ORQ_STATE_DIR"], "central.db")
	escrever(t, antigo, "sqlite")
	r := rodar(t, env, "snapshot")
	var e struct {
		Error struct{ Code, Cause, Recovery string }
	}
	if err := json.Unmarshal([]byte(r.err), &e); err != nil || e.Error.Code != "servidor_nao_configurado" {
		t.Fatalf("erro = %s", r.err)
	}
	// O SHA vai inteiro: o `herdr plugin install` busca o ref com git fetch, que recusa o curto.
	voltar := "orq upgrade --ref 87ed6245d86223fc2e5b243a76fec280bd6e3e98"
	for _, quer := range []string{antigo, "intacto", "#125", voltar} {
		if !strings.Contains(e.Error.Cause, quer) {
			t.Errorf("causa sem %q: %s", quer, e.Error.Cause)
		}
	}
	// Seguir o recovery não pode levar a uma Central vazia sem aviso.
	if !strings.Contains(e.Error.Recovery, voltar) || !strings.Contains(e.Error.Recovery, "vazia") {
		t.Errorf("recovery sem a volta ao SQLite: %s", e.Error.Recovery)
	}
	if ajuda := ok(t, env, "upgrade", "--help"); !strings.Contains(ajuda, voltar) || !strings.Contains(ajuda, "SQLite") {
		t.Errorf("upgrade --help sem a pré-condição: %s", ajuda)
	}
}
