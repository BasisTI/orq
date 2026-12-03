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
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/web"
)

func montar(t testing.TB, banco string) (*web.Unificado, func()) {
	t.Helper()
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	parando := make(chan struct{})
	u := &web.Unificado{
		Central: &web.Servidor{St: st, Parando: parando, API: &web.InfoAPI{Versao: "teste"}},
		Publico: &web.Publico{Fonte: st},
	}
	return u, func() {
		close(parando)
		_ = st.Close()
	}
}

// Servidor atende o banco em 127.0.0.1 e devolve o ORQ_SERVIDOR_URL. Para no fim do teste; chame
// antes de registrar o Cleanup que para um daemon, que precisa do servidor até sair.
func Servidor(t testing.TB, banco string) string {
	t.Helper()
	u, fechar := montar(t, banco)
	ts := httptest.NewUnstartedServer(nil)
	u.Central.Porta = porta(t, ts.Listener.Addr().String())
	ts.Config.Handler = u.Handler()
	ts.Start()
	t.Cleanup(func() {
		fechar()
		ts.Close()
	})
	return ts.URL
}

// ServidorDepois escuta em endereco só depois de atraso: o servidor que ainda está subindo quando o
// plugin sobe o daemon.
func ServidorDepois(t testing.TB, banco, endereco string, atraso time.Duration) {
	t.Helper()
	u, fechar := montar(t, banco)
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
		srv.Handler = u.Handler()
		go func() { _ = srv.Serve(l) }()
	}()
	t.Cleanup(func() {
		close(fim)
		<-pronto
		fechar()
		_ = srv.Close()
	})
}

// ServidorUnix é o Servidor num socket Unix, em que o cabeçalho do usuário é exigido.
func ServidorUnix(t testing.TB, banco string) string {
	t.Helper()
	u, fechar := montar(t, banco)
	dir, err := os.MkdirTemp("", "orqs")
	if err != nil {
		t.Fatal(err)
	}
	esc, err := web.Abrir("unix:"+filepath.Join(dir, "s.sock"), os.Getenv)
	if err != nil {
		t.Fatalf("apiteste: %v", err)
	}
	u.Central.Unix = true
	srv := &http.Server{Handler: u.Handler()}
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
