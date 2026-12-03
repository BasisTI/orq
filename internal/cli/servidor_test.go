package cli

import (
	"bufio"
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
)

// orq servidor sobe a web, a página pública e a API sobre o Postgres de ORQ_DATABASE_URL, escuta
// no loopback e sai limpo com SIGTERM.
func TestServidorSobeEEncerra(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe processo")
	}
	env := ambiente(t)
	cmd := exec.Command(os.Args[0], "servidor", "--escuta", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "ORQ_TEST_MAIN=1", "ORQ_DATABASE_URL="+env["ORQ_DATABASE_URL"], "ORQ_STATE_DIR="+env["ORQ_STATE_DIR"])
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
	pede := func(caminho string) (int, string) {
		r, err := (&http.Client{Timeout: 10 * time.Second}).Get(base + caminho)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	ok(t, env, "coord", "registrar", "visto-pelo-servidor", "--projeto", "p")
	for caminho, quer := range map[string]string{"/api/v1/saude": `"ok": true`, "/api/v1/snapshot": "visto-pelo-servidor", "/": "<html", "/s/nada": "<html"} {
		status, corpo := pede(caminho)
		if (status != 200 && caminho != "/s/nada") || !strings.Contains(corpo, quer) {
			t.Errorf("%s = %d %.200q", caminho, status, corpo)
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

// Sem banco, com banco fora do alcance ou pedindo para escutar fora do loopback, o servidor não
// sobe.
func TestServidorRecusaSubir(t *testing.T) {
	env := ambiente(t)
	if r := rodar(t, env, "servidor", "--escuta", "0.0.0.0:0"); r.code != 2 || !strings.Contains(r.err, "loopback") {
		t.Errorf("fora do loopback: %d %s", r.code, r.err)
	}
	semBanco := map[string]string{"ORQ_STATE_DIR": env["ORQ_STATE_DIR"]}
	if r := rodar(t, semBanco, "servidor", "--escuta", "127.0.0.1:0"); r.code != 2 || !strings.Contains(r.err, "banco_nao_configurado") {
		t.Errorf("sem URL: %d %s", r.code, r.err)
	}
	morto := map[string]string{"ORQ_STATE_DIR": env["ORQ_STATE_DIR"], central.VarBanco: "postgres://orq:segredo@127.0.0.1:1/orq?sslmode=disable"}
	if r := rodar(t, morto, "servidor", "--escuta", "127.0.0.1:0"); r.code != 1 || !strings.Contains(r.err, "banco_indisponivel") || strings.Contains(r.err, "segredo") {
		t.Errorf("banco morto: %d %s", r.code, r.err)
	}
}

// Escuta recusada é erro de configuração: nada pode ser migrado no banco antes dela.
func TestServidorRecusaAEscutaAntesDeMigrar(t *testing.T) {
	env := ambiente(t)
	env[central.VarBanco] = pgteste.Novo(t) // um banco que ninguém abriu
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
	for _, escuta := range []string{"0.0.0.0:0", "semporta", "unix:relativo.sock"} {
		if r := rodar(t, env, "servidor", "--escuta", escuta); r.code != 2 {
			t.Fatalf("%s: %d %s", escuta, r.code, r.err)
		}
		if migrado() {
			t.Fatalf("%s: o banco foi migrado antes da recusa", escuta)
		}
	}
}
