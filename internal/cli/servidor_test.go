package cli

import (
	"bufio"
	"context"
	"database/sql"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/semdaemon"
)

// oidcTeste é a configuração de login de um orq servidor de teste que não chega a ir ao provedor.
var oidcTeste = map[string]string{"ORQ_OIDC_EMISSOR": "https://kc.exemplo/realms/teste", "ORQ_OIDC_CLIENT_ID": "orq",
	"ORQ_OIDC_CLIENT_SEGREDO": "segredo-do-client-7c1", "ORQ_URL_PUBLICA": "https://orq.exemplo"}

// orq servidor sobe a web, a página pública e a API sobre o Postgres de ORQ_DATABASE_URL, escuta
// no loopback e sai limpo com SIGTERM.
func TestServidorSobeEEncerra(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	env := ambiente(t)
	cmd := exec.Command(os.Args[0], "servidor", "--escuta", "127.0.0.1:0")
	extra := map[string]string{
		"ORQ_TEST_MAIN":    "1",
		"ORQ_DATABASE_URL": env["ORQ_DATABASE_URL"],
		"ORQ_STATE_DIR":    env["ORQ_STATE_DIR"],
	}
	for k, v := range oidcTeste {
		extra[k] = v
	}
	cmd.Env = semdaemon.AmbienteIsolado(t.TempDir(), extra)
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	linhas := make(chan string, 100)
	go func() {
		defer close(linhas)
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			linhas <- sc.Text()
		}
	}()
	var base, visto string
	for base == "" {
		select {
		case l, aberto := <-linhas:
			if !aberto {
				t.Fatalf("o servidor saiu antes de escutar:\n%s", visto)
			}
			visto += l + "\n"
			if _, u, ok := strings.Cut(l, "escutando em "); ok {
				base = u
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("o servidor não escutou:\n%s", visto)
		}
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("endereço = %q", base)
	}
	st, err := central.Open(context.Background(), env["ORQ_DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EntrarUsuario(context.Background(), "ana", "Ana"); err != nil {
		t.Fatal(err)
	}
	maquina, err := st.GerarTokenMaquina(context.Background(), "ana", "teste")
	if err != nil {
		t.Fatal(err)
	}
	semSeguir := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	pede := func(caminho, token string) (int, string) {
		req, err := http.NewRequest("GET", base+caminho, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		r, err := semSeguir.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, r.Header.Get("Location") + " " + string(b)
	}
	ok(t, env, "coord", "registrar", "visto-pelo-servidor", "--projeto", "p")
	for _, c := range []struct {
		caminho, token string
		status         int
		quer           string
	}{
		{"/api/v1/saude", "", 200, `"ok": true`},
		{"/api/v1/snapshot", "", 401, "nao_autenticado"},
		{"/api/v1/snapshot", maquina.Token, 200, "visto-pelo-servidor"},
		{"/", "", 303, "https://orq.exemplo/auth/entrar"},
		{"/s/nada", "", 404, "<html"},
	} {
		status, corpo := pede(c.caminho, c.token)
		if status != c.status || !strings.Contains(corpo, c.quer) {
			t.Errorf("%s = %d %.200q", c.caminho, status, corpo)
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	fim := make(chan error, 1)
	go func() {
		for range linhas {
		}
		fim <- cmd.Wait()
	}()
	select {
	case err := <-fim:
		if err != nil {
			t.Fatalf("saída = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("o servidor não saiu com SIGTERM")
	}
}

// Sem login configurado, sem banco, com banco fora do alcance ou escutando fora do loopback com
// URL pública sem TLS, o servidor não sobe.
func TestServidorRecusaSubir(t *testing.T) {
	env := ambiente(t)
	com := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range env {
			m[k] = v
		}
		for k, v := range oidcTeste {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	recusa := func(nome string, env map[string]string, exit int, quer ...string) {
		t.Helper()
		r := rodar(t, env, "servidor", "--escuta", "127.0.0.1:0")
		if r.code != exit {
			t.Errorf("%s: exit %d %s", nome, r.code, r.err)
		}
		for _, q := range quer {
			if !strings.Contains(r.err, q) {
				t.Errorf("%s: faltou %q em %s", nome, q, r.err)
			}
		}
		if strings.Contains(r.err, "segredo-do-client-7c1") || strings.Contains(r.err, "segredo@") || strings.Contains(r.err, ":segredo") {
			t.Errorf("%s: o erro repete um segredo: %s", nome, r.err)
		}
	}
	for k := range oidcTeste {
		recusa("sem "+k, com(map[string]string{k: ""}), 2, "oidc_nao_configurado", k)
	}
	recusa("emissor sem TLS", com(map[string]string{"ORQ_OIDC_EMISSOR": "http://kc.exemplo/realms/teste"}), 2, "oidc_nao_configurado")
	recusa("URL pública com caminho", com(map[string]string{"ORQ_URL_PUBLICA": "https://orq.exemplo/orq"}), 2, "oidc_nao_configurado")
	if r := rodar(t, com(map[string]string{"ORQ_URL_PUBLICA": "http://127.0.0.1:8377"}), "servidor", "--escuta", "0.0.0.0:0"); r.code != 2 || !strings.Contains(r.err, "https") {
		t.Errorf("fora do loopback sem TLS: %d %s", r.code, r.err)
	}
	if r := rodar(t, com(nil), "servidor", "--cabecalho", "X-Orq-User"); r.code != 2 {
		t.Errorf("--cabecalho: %d %s", r.code, r.err)
	}
	semBanco := com(nil)
	delete(semBanco, central.VarBanco)
	recusa("sem URL do banco", semBanco, 2, "banco_nao_configurado")
	recusa("banco morto", com(map[string]string{central.VarBanco: "postgres://orq:segredo@127.0.0.1:1/orq?sslmode=disable"}), 1, "banco_indisponivel")
}

// Escuta recusada é erro de configuração: nada pode ser migrado no banco antes dela.
func TestServidorRecusaAEscutaAntesDeMigrar(t *testing.T) {
	env := ambiente(t)
	env[central.VarBanco] = pgteste.Novo(t) // um banco que ninguém abriu
	for k, v := range oidcTeste {
		env[k] = v
	}
	db, err := sql.Open("pgx", env[central.VarBanco])
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrado := func() bool {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = current_schema()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	for _, escuta := range []string{"semporta", "unix:relativo.sock"} {
		if r := rodar(t, env, "servidor", "--escuta", escuta); r.code != 2 {
			t.Fatalf("%s: %d %s", escuta, r.code, r.err)
		}
		if migrado() {
			t.Fatalf("%s: o banco foi migrado antes da recusa", escuta)
		}
	}
}
