package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
)

// ambienteSemLogin é o ambiente de uma máquina que ainda não entrou.
func ambienteSemLogin(t *testing.T) (map[string]string, *oidcfalso.Provedor, *central.Store) {
	t.Helper()
	banco := pgteste.Novo(t)
	url, p := apiteste.Autenticado(t, banco)
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return map[string]string{"ORQ_SERVIDOR_URL": url, "ORQ_STATE_DIR": t.TempDir(), "ORQ_TRABALHO_DIR": t.TempDir(), "HERDR_PANE_ID": "wB:p1"}, p, st
}

var linhaCodigo = regexp.MustCompile(`código:?\s+([A-Z0-9-]{4,})`)

// loginDecidindo roda o orq login e, na primeira espera, a pessoa decide no provedor.
func loginDecidindo(t *testing.T, env map[string]string, p *oidcfalso.Provedor, decisao string) resultado {
	t.Helper()
	var out, errOut bytes.Buffer
	esperas := 0
	anterior := esperarLogin
	t.Cleanup(func() { esperarLogin = anterior })
	esperarLogin = func(ctx context.Context, d time.Duration) error {
		esperas++
		if esperas > 10 {
			t.Fatalf("o login não terminou:\n%s", errOut.String())
		}
		if esperas == 2 {
			m := linhaCodigo.FindStringSubmatch(errOut.String())
			if m == nil || !strings.Contains(errOut.String(), p.Emissor()) {
				t.Fatalf("sem link e código antes da aprovação:\n%s", errOut.String())
			}
			if err := p.Decidir(m[1], decisao); err != nil {
				t.Fatal(err)
			}
		}
		return ctx.Err()
	}
	code := Main([]string{"login"}, nil, &out, &errOut, func(k string) string { return env[k] }, false)
	return resultado{code, out.String(), errOut.String()}
}

func semSegredos(t *testing.T, p *oidcfalso.Provedor, textos ...string) {
	t.Helper()
	for _, s := range p.Segredos() {
		for _, x := range textos {
			if s != "" && strings.Contains(x, s) {
				t.Fatalf("segredo %.12s… em: %.400s", s, x)
			}
		}
	}
}

func TestLoginPeloDeviceFlowERenovacaoSozinha(t *testing.T) {
	env, p, st := ambienteSemLogin(t)
	r := rodar(t, env, "coord", "registrar", "a", "--modelo", "gemini-4-neon-medium")
	if r.code != 4 || !strings.Contains(r.err, "nao_autenticado") || !strings.Contains(r.err, "orq login") {
		t.Fatalf("antes do login: %d %s", r.code, r.err)
	}
	// Tokens de acesso curtos: toda chamada cai na margem e renova sozinha.
	p.Validade(20 * time.Second)
	l := loginDecidindo(t, env, p, "aprovado")
	if l.code != 0 || !strings.Contains(l.out, "sub-ana") || !strings.Contains(l.out, "Ana Souza") {
		t.Fatalf("login: %d %s %s", l.code, l.out, l.err)
	}
	arquivo := filepath.Join(env["ORQ_STATE_DIR"], credencial.Arquivo)
	antes, err := os.ReadFile(arquivo)
	if err != nil {
		t.Fatal(err)
	}
	ok(t, env, "coord", "registrar", "a", "--modelo", "gemini-4-neon-medium")
	depois, err := os.ReadFile(arquivo)
	if err != nil || bytes.Equal(antes, depois) {
		t.Fatalf("o token não foi renovado: %v", err)
	}
	saida := ok(t, env, "snapshot")
	es, err := st.Diario(context.Background(), nil, central.FiltroDiario{})
	if err != nil {
		t.Fatal(err)
	}
	diario, _ := json.Marshal(es)
	semSegredos(t, p, l.out, l.err, saida, string(diario))

	// Sair apaga o login desta máquina.
	ok(t, env, "logout")
	if _, err := os.Stat(arquivo); !os.IsNotExist(err) {
		t.Fatalf("o arquivo ficou: %v", err)
	}
	if r := rodar(t, env, "snapshot"); r.code != 4 || !strings.Contains(r.err, "nao_autenticado") {
		t.Fatalf("depois do logout: %d %s", r.code, r.err)
	}
	ok(t, env, "logout") // sem login não é erro
}

func TestLoginRevogadoOrientaEntrarDeNovo(t *testing.T) {
	env, p, _ := ambienteSemLogin(t)
	p.Validade(20 * time.Second)
	if l := loginDecidindo(t, env, p, "aprovado"); l.code != 0 {
		t.Fatalf("login: %s", l.err)
	}
	p.RevogarRefresh()
	p.Validade(time.Nanosecond)
	ok(t, env, "snapshot") // o token de acesso guardado ainda vale
	// Vencido o token de acesso, não há como renovar.
	b, err := os.ReadFile(filepath.Join(env["ORQ_STATE_DIR"], credencial.Arquivo))
	if err != nil {
		t.Fatal(err)
	}
	var guardado credencial.Login
	if err := json.Unmarshal(b, &guardado); err != nil {
		t.Fatal(err)
	}
	guardado.Vence = time.Now().Add(-time.Minute)
	b, _ = json.Marshal(guardado)
	escrever(t, filepath.Join(env["ORQ_STATE_DIR"], credencial.Arquivo), string(b))
	r := rodar(t, env, "snapshot")
	if r.code != 4 || !strings.Contains(r.err, "nao_autenticado") || !strings.Contains(r.err, "orq login") {
		t.Fatalf("revogado: %d %s", r.code, r.err)
	}
	semSegredos(t, p, r.out, r.err)
}

func TestLoginNegadoOuVencido(t *testing.T) {
	for decisao, code := range map[string]string{"negado": "login_negado", "expirado": "login_expirado"} {
		env, p, _ := ambienteSemLogin(t)
		l := loginDecidindo(t, env, p, decisao)
		if l.code == 0 || !strings.Contains(l.err, code) {
			t.Errorf("%s: %d %s", decisao, l.code, l.err)
		}
		if _, err := os.Stat(filepath.Join(env["ORQ_STATE_DIR"], credencial.Arquivo)); !os.IsNotExist(err) {
			t.Errorf("%s: gravou login", decisao)
		}
		semSegredos(t, p, l.out, l.err)
	}
}

func TestTokenDeMaquinaNaCLI(t *testing.T) {
	env, p, st := ambienteSemLogin(t)
	ctx := context.Background()
	if _, err := st.EntrarUsuario(ctx, "sub-ana", "Ana Souza"); err != nil {
		t.Fatal(err)
	}
	g, err := st.GerarTokenMaquina(ctx, "sub-ana", "cedagente")
	if err != nil {
		t.Fatal(err)
	}
	env[credencial.VarTokenMaquina] = g.Token
	ok(t, env, "coord", "registrar", "a", "--modelo", "gemini-4-neon-medium")
	l := loginDecidindo(t, env, p, "aprovado")
	if l.code != 0 || !strings.Contains(l.err, credencial.VarTokenMaquina) {
		t.Fatalf("login com token de máquina no ambiente avisa: %d %s", l.code, l.err)
	}
	if err := st.RevogarTokenMaquina(ctx, "sub-ana", g.ID); err != nil {
		t.Fatal(err)
	}
	r := rodar(t, env, "snapshot")
	if r.code != 4 || !strings.Contains(r.err, "nao_autenticado") || strings.Contains(r.err+r.out, g.Token) {
		t.Fatalf("revogado: %d %s", r.code, r.err)
	}
}
