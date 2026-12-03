package cli

import (
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/semdaemon"
)

// repassarDepois escuta em endereco só depois de atraso e repassa as conexões ao Postgres: é o
// container que ainda está subindo quando o plugin sobe o daemon.
func repassarDepois(t *testing.T, endereco, destino string, atraso time.Duration) {
	t.Helper()
	fim := make(chan struct{})
	var l net.Listener
	pronto := make(chan struct{})
	go func() {
		defer close(pronto)
		select {
		case <-time.After(atraso):
		case <-fim:
			return
		}
		var err error
		if l, err = net.Listen("tcp", endereco); err != nil {
			t.Errorf("repasse: %v", err)
			return
		}
		go func(l net.Listener) {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					d, err := net.Dial("tcp", destino)
					if err != nil {
						_ = c.Close()
						return
					}
					go func() { _, _ = io.Copy(d, c); _ = d.Close() }()
					_, _ = io.Copy(c, d)
					_ = c.Close()
				}()
			}
		}(l)
	}()
	t.Cleanup(func() {
		close(fim)
		<-pronto
		if l != nil {
			_ = l.Close()
		}
	})
}

func portaLivre(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// Com --espera-banco, o daemon que sobe antes do Postgres espera por ele em vez de morrer.
func TestDaemonEsperaOBancoNaPartida(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	t.Setenv("ORQ_TEST_MAIN", "1")
	env := ambiente(t)
	for _, v := range enriquecer.VariavelBin {
		env[v] = "/nao/existe/bin"
	}
	env["HERDR_SOCKET_PATH"] = filepath.Join(t.TempDir(), "sem.sock")
	u, err := url.Parse(env[central.VarBanco])
	if err != nil {
		t.Fatal(err)
	}
	destino := u.Host
	u.Host = portaLivre(t)
	env[central.VarBanco] = u.String()

	// Sem a flag, o banco fora do ar é falha de partida, como antes.
	if r := rodar(t, env, "daemon", "--detach", "--tick", "1h"); r.code != 4 || !strings.Contains(r.err, "daemon_nao_subiu") || !strings.Contains(r.err, "banco_indisponivel") {
		t.Fatalf("sem espera: %d %s", r.code, r.err)
	}

	repassarDepois(t, u.Host, destino, 1500*time.Millisecond)
	t.Cleanup(func() { semdaemon.Parar(env["ORQ_STATE_DIR"]) })
	var r ResultadoDetach
	if err := json.Unmarshal([]byte(ok(t, env, "daemon", "--detach", "--tick", "1h", "--espera-banco", "1m")), &r); err != nil || r.Estado != "iniciado" {
		t.Fatalf("com espera: %+v, %v", r, err)
	}
	log, _ := os.ReadFile(r.Log)
	if !strings.Contains(string(log), "esperando o banco") {
		t.Errorf("o log não diz que esperou:\n%s", log)
	}
	pid, err := strconv.Atoi(r.PID)
	if err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

// Quem vem do SQLite não pode achar que perdeu os dados: o erro de banco não configurado diz que o
// central.db segue lá e como voltar.
func TestSemURLAvisaDoCentralDBAntigo(t *testing.T) {
	env := ambiente(t)
	delete(env, central.VarBanco)
	if r := rodar(t, env, "snapshot"); strings.Contains(r.err, "central.db") {
		t.Fatalf("falou do central.db sem ele existir: %s", r.err)
	}
	antigo := filepath.Join(env["ORQ_STATE_DIR"], "central.db")
	escrever(t, antigo, "sqlite")
	r := rodar(t, env, "snapshot")
	var e struct {
		Error struct{ Code, Cause, Recovery string }
	}
	if err := json.Unmarshal([]byte(r.err), &e); err != nil || e.Error.Code != "banco_nao_configurado" {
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
