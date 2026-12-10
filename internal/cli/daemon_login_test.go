package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/semdaemon"
)

// Sem credencial que o servidor aceite o daemon fica no ar, suspende os envios com uma mensagem no
// log e no doctor, e retoma sozinho depois de um login.
func TestDaemonSuspendeSemCredencialERetoma(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	env, p, _ := ambienteSemLogin(t)
	for _, v := range []string{"ORQ_HERDR_BIN", "ORQ_GLAB_BIN", "ORQ_GH_BIN", "ORQ_TAIGA_BIN", "ORQ_GIT_BIN", "ORQ_DOCKER_BIN"} {
		env[v] = "/nao/existe/bin"
	}
	env["ORQ_LIMPEZA_AUTOMATICA"] = "0"
	t.Setenv("ORQ_TEST_MAIN", "1")
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(t.TempDir(), "sem.sock"))
	dir := env["ORQ_STATE_DIR"]

	t.Cleanup(func() { semdaemon.Parar(dir) })
	t.Cleanup(func() {
		b, _ := os.ReadFile(filepath.Join(dir, ArquivoLogDaemon))
		if t.Failed() {
			t.Log(string(b))
		}
	})
	var r ResultadoDetach
	if err := json.Unmarshal([]byte(ok(t, env, "daemon", "--detach", "--tick", "100ms", "--intervalo-remoto", "100ms")), &r); err != nil || r.Estado != "iniciado" {
		t.Fatalf("detach = %+v, %v", r, err)
	}
	lerLog := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, ArquivoLogDaemon))
		return string(b)
	}
	esperarAte(t, "suspensão", func() bool { return strings.Contains(lerLog(), "envios ao orq servidor suspensos") })
	env["ORQ_DOCTOR_GITHUB_API"] = "http://127.0.0.1:1"
	doctor := func() string {
		r := rodar(t, env, "plugin", "doctor", "--config", filepath.Join(t.TempDir(), "config.toml"))
		return r.out
	}
	if d := doctor(); !strings.Contains(d, "envios suspensos") || !strings.Contains(d, "orq login") {
		t.Errorf("doctor sem a suspensão: %s", d)
	}
	time.Sleep(600 * time.Millisecond)
	if n := strings.Count(lerLog(), "envios ao orq servidor suspensos"); n != 1 {
		t.Errorf("%d mensagens de suspensão", n)
	}
	if n := strings.Count(lerLog(), "nao_autenticado"); n > 8 {
		t.Errorf("o log repete o erro:\n%s", lerLog())
	}

	// Um login em outro terminal basta: o daemon não é reiniciado.
	ana := oidcfalso.Usuario{ID: "sub-ana", Nome: "Ana Souza"}
	tokens := api.Tokens{AccessToken: p.Acesso(ana), RefreshToken: p.Refresh(ana), ValidadeS: 300, Usuario: central.Usuario{ID: ana.ID, Nome: ana.Nome}}
	if err := credencial.Gravar(dir, env["ORQ_SERVIDOR_URL"], tokens); err != nil {
		t.Fatal(err)
	}
	esperarAte(t, "retomada", func() bool { return strings.Contains(lerLog(), "envios ao orq servidor retomados") })
	if d := doctor(); strings.Contains(d, "envios suspensos") {
		t.Errorf("doctor ainda suspenso: %s", d)
	}

	// Credencial que deixa de valer suspende de novo.
	p.RevogarRefresh()
	if err := credencial.Gravar(dir, env["ORQ_SERVIDOR_URL"], api.Tokens{AccessToken: "revogado", RefreshToken: "revogado", ValidadeS: 300}); err != nil {
		t.Fatal(err)
	}
	esperarAte(t, "segunda suspensão", func() bool { return strings.Count(lerLog(), "envios ao orq servidor suspensos") == 2 })
	if ativo := strings.Contains(lerLog(), "orq daemon sai por erro"); ativo {
		t.Fatalf("o daemon saiu:\n%s", lerLog())
	}
	semSegredos(t, p, lerLog())
	semdaemon.Parar(dir)
	if _, err := os.Stat(filepath.Join(dir, "daemon.suspenso")); !os.IsNotExist(err) {
		t.Errorf("a marca de suspensão ficou depois de o daemon sair: %v", err)
	}
}
