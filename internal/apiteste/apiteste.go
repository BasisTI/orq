// Package apiteste sobe um orq servidor dentro do processo de teste, sobre o banco do teste. Só
// _test.go o importam.
package apiteste

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/web"
)

// URLPublica é a URL pública dos servidores de teste.
const URLPublica = "https://orq.teste"

func montar(t testing.TB, banco string) (*web.Unificado, *oidcfalso.Provedor, func()) {
	t.Helper()
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	p := oidcfalso.Novo(t)
	auth, err := web.NovaAutenticacao(oidc.Config{Emissor: p.Emissor(), ClientID: oidcfalso.ClientID, Segredo: oidcfalso.Segredo}, URLPublica)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	parando := make(chan struct{})
	u := &web.Unificado{
		Central: &web.Servidor{St: st, Auth: auth, Parando: parando, API: &web.InfoAPI{Versao: "teste"}},
		Publico: &web.Publico{Fonte: st},
	}
	return u, p, func() {
		close(parando)
		_ = st.Close()
	}
}

// logado cria a pessoa "ana", um token de máquina e uma sessão dela, e põe a credencial no pedido
// que veio sem nenhuma: o token na API, a sessão na web. Os testes que não são sobre autenticação
// falam com o servidor como se a máquina já tivesse entrado.
func logado(t testing.TB, st *central.Store, h http.Handler) http.Handler {
	t.Helper()
	ctx := context.Background()
	if _, err := st.GarantirUsuario(ctx, "ana", "Ana"); err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	g, err := st.GerarTokenMaquina(ctx, "ana", "teste")
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	sessao, err := st.CriarSessao(ctx, "ana", "", 240*time.Hour)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch c := r.URL.Path; {
		case strings.HasSuffix(c, "/saude") || strings.HasPrefix(c, "/api/v1/auth/") || strings.HasPrefix(c, "/s/"):
		case strings.HasPrefix(c, "/api/"):
			if r.Header.Get("Authorization") == "" {
				r.Header.Set("Authorization", "Bearer "+g.Token)
			}
		case r.Header.Get("Cookie") == "":
			r.Header.Set("Cookie", "__Host-orq_sessao="+sessao)
		}
		h.ServeHTTP(w, r)
	})
}

// Servidor atende o banco em 127.0.0.1 e devolve o ORQ_SERVIDOR_URL; pedido sem credencial entra
// como a pessoa "ana". Para no fim do teste; chame antes de registrar o Cleanup que para um
// daemon, que precisa do servidor até sair.
func Servidor(t testing.TB, banco string) string {
	t.Helper()
	u, _, fechar := montar(t, banco)
	ts := httptest.NewUnstartedServer(nil)
	u.Central.Porta = porta(t, ts.Listener.Addr().String())
	ts.Config.Handler = logado(t, u.Central.St, u.Handler())
	ts.Start()
	t.Cleanup(func() {
		fechar()
		ts.Close()
	})
	return ts.URL
}

// Autenticado é o Servidor sem a credencial automática, com o provedor OIDC falso dele: para os
// testes do login e da recusa.
func Autenticado(t testing.TB, banco string) (string, *oidcfalso.Provedor) {
	t.Helper()
	u, p, fechar := montar(t, banco)
	ts := httptest.NewUnstartedServer(nil)
	u.Central.Porta = porta(t, ts.Listener.Addr().String())
	ts.Config.Handler = u.Handler()
	ts.Start()
	t.Cleanup(func() {
		fechar()
		ts.Close()
	})
	return ts.URL, p
}

// ServidorDepois escuta em endereco só depois de atraso: o servidor que ainda está subindo quando o
// plugin sobe o daemon.
func ServidorDepois(t testing.TB, banco, endereco string, atraso time.Duration) {
	t.Helper()
	u, _, fechar := montar(t, banco)
	h := logado(t, u.Central.St, u.Handler())
	srv := &http.Server{}
	fim, pronto := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(pronto)
		select {
		case <-time.After(atraso):
		case <-fim:
			return
		}
		l, err := net.Listen("tcp", endereco)
		if err != nil {
			t.Errorf("apiteste: %v", err)
			return
		}
		u.Central.Porta = porta(t, endereco)
		srv.Handler = h
		go func() { _ = srv.Serve(l) }()
	}()
	t.Cleanup(func() {
		close(fim)
		<-pronto
		fechar()
		_ = srv.Close()
	})
}

// ServidorUnix é o Servidor num socket Unix.
func ServidorUnix(t testing.TB, banco string) string {
	t.Helper()
	u, _, fechar := montar(t, banco)
	dir, err := os.MkdirTemp("", "orqs")
	if err != nil {
		t.Fatal(err)
	}
	esc, err := web.Abrir("unix:"+filepath.Join(dir, "s.sock"), os.Getenv)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	srv := &http.Server{Handler: logado(t, u.Central.St, u.Handler())}
	go func() { _ = srv.Serve(esc.Listener) }()
	t.Cleanup(func() {
		fechar()
		_ = srv.Close()
		_ = os.RemoveAll(dir)
	})
	return esc.Descricao
}

func porta(t testing.TB, endereco string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(endereco)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
