package web

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/refs"
)

// urlPublicaTeste e emissorTeste são os das fixtures que não vão ao provedor.
const (
	urlPublicaTeste = "https://pend.exemplo"
	emissorTeste    = "https://kc.exemplo/realms/teste"
)

// semSessao tira o cookie do pedido da fixture.
var semSessao = map[string]string{"Cookie": ""}

// autenticar liga a autenticação no servidor da fixture, com a pessoa "ana" já logada.
func autenticar(t testing.TB, srv *Servidor) string {
	t.Helper()
	ctx := context.Background()
	auth, err := NovaAutenticacao(oidc.Config{Emissor: emissorTeste, ClientID: "orq", Segredo: "s"}, urlPublicaTeste)
	if err != nil {
		t.Fatal(err)
	}
	srv.Auth = auth
	return sessaoDe(t, ctx, srv.St, "ana")
}

// sessaoDe devolve o cabeçalho Cookie de uma sessão nova do usuário.
func sessaoDe(t testing.TB, ctx context.Context, st *central.Store, usuario string) string {
	t.Helper()
	if _, err := st.EntrarUsuario(ctx, usuario, usuario); err != nil {
		t.Fatal(err)
	}
	seg, err := st.CriarSessao(ctx, usuario, "", 240*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return "__Host-orq_sessao=" + seg
}

func refPend1() refs.Pend { return refs.Pend{US: refs.US{Projeto: "orq", Ref: 15}, Numero: 1} }

func opcao(n int) *int { return &n }

// daAna é o contexto com que as fixtures criam ondas: a dona é a "ana", a pessoa logada.
func daAna(t testing.TB, ctx context.Context, st *central.Store) context.Context {
	t.Helper()
	u, err := st.GarantirUsuario(ctx, "ana", "ana")
	if err != nil {
		t.Fatal(err)
	}
	return central.ComUsuario(ctx, u)
}
