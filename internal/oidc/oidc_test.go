package oidc_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/oidcfalso"
)

const retorno = "https://orq.exemplo/auth/callback"

func novo(t *testing.T) (*oidcfalso.Provedor, *oidc.Provedor) {
	t.Helper()
	f := oidcfalso.Novo(t)
	p, err := oidc.Novo(oidc.Config{Emissor: f.Emissor(), ClientID: oidcfalso.ClientID, Segredo: oidcfalso.Segredo})
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

// autorizar segue o link de login no provedor e devolve o código.
func autorizar(t *testing.T, link string) url.Values {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusFound {
		t.Fatalf("authorize: %d %v", res.StatusCode, err)
	}
	return u.Query()
}

func TestCodigoComPKCE(t *testing.T) {
	ctx := context.Background()
	_, p := novo(t)
	verificador := oidc.NovoVerificador()
	link, err := p.URLLogin(ctx, retorno, "estado", "numero", verificador)
	if err != nil {
		t.Fatal(err)
	}
	q := autorizar(t, link)
	if q.Get("state") != "estado" {
		t.Fatalf("state = %q", q.Get("state"))
	}
	l, err := p.Trocar(ctx, retorno, q.Get("code"), verificador, "numero")
	if err != nil || l.Identidade.ID != "sub-ana" || l.Identidade.Nome != "Ana Souza" || l.IDToken == "" {
		t.Fatalf("troca = %+v, %v", l.Identidade, err)
	}
}

func TestCodigoRecusado(t *testing.T) {
	ctx := context.Background()
	casos := map[string]struct {
		preparar    func(*oidcfalso.Provedor)
		nonce       string
		verificador string
	}{
		"nonce errado":        {nonce: "outro"},
		"verificador errado":  {verificador: oidc.NovoVerificador()},
		"assinatura inválida": {preparar: func(f *oidcfalso.Provedor) { f.AssinarErrado(true) }},
		"vencido":             {preparar: func(f *oidcfalso.Provedor) { f.Validade(-time.Hour) }},
		"outro emissor": {preparar: func(f *oidcfalso.Provedor) {
			f.Adulterar(func(_ string, c map[string]any) { c["iss"] = "https://outro" })
		}},
		"outra audiência": {preparar: func(f *oidcfalso.Provedor) {
			f.Adulterar(func(_ string, c map[string]any) { c["aud"] = "outro"; c["azp"] = "outro" })
		}},
	}
	for nome, c := range casos {
		t.Run(nome, func(t *testing.T) {
			f, p := novo(t)
			v := oidc.NovoVerificador()
			link, err := p.URLLogin(ctx, retorno, "e", "numero", v)
			if err != nil {
				t.Fatal(err)
			}
			code := autorizar(t, link).Get("code")
			if c.preparar != nil {
				c.preparar(f)
			}
			if c.verificador != "" {
				v = c.verificador
			}
			nonce := "numero"
			if c.nonce != "" {
				nonce = c.nonce
			}
			_, err = p.Trocar(ctx, retorno, code, v, nonce)
			if !errors.Is(err, oidc.ErrCredencial) {
				t.Fatalf("err = %v", err)
			}
			for _, s := range append(f.Segredos(), code, v) {
				if strings.Contains(err.Error(), s) {
					t.Fatalf("o erro traz um segredo: %v", err)
				}
			}
		})
	}
}

func TestValidarAcesso(t *testing.T) {
	ctx := context.Background()
	f, p := novo(t)
	u := oidcfalso.Usuario{ID: "sub-bia", Nome: "Bia"}
	id, err := p.ValidarAcesso(ctx, f.Acesso(u))
	if err != nil || id.ID != "sub-bia" || id.Nome != "Bia" {
		t.Fatalf("acesso = %+v, %v", id, err)
	}
	recusa := func(nome, token string) {
		t.Helper()
		if _, err := p.ValidarAcesso(ctx, token); !errors.Is(err, oidc.ErrCredencial) {
			t.Errorf("%s: %v", nome, err)
		}
	}
	recusa("lixo", "abc.def.ghi")
	recusa("ID token no lugar do de acesso", f.Identidade(u))
	f.Validade(-time.Minute)
	recusa("vencido", f.Acesso(u))
	f.Validade(time.Minute)
	f.AssinarErrado(true)
	recusa("assinatura", f.Acesso(u))
	f.AssinarErrado(false)
	f.Adulterar(func(_ string, c map[string]any) { c["azp"] = "outro-client" })
	recusa("de outro client", f.Acesso(u))
	f.Adulterar(func(_ string, c map[string]any) { delete(c, "sub") })
	recusa("sem sub", f.Acesso(u))
}

func TestProvedorForaDoAr(t *testing.T) {
	ctx := context.Background()
	f, p := novo(t)
	token := f.Acesso(oidcfalso.Usuario{ID: "s", Nome: "S"})
	f.ForaDoAr(true)
	if _, err := p.ValidarAcesso(ctx, token); !errors.Is(err, oidc.ErrIndisponivel) {
		t.Fatalf("descoberta fora do ar: %v", err)
	}
	if _, err := p.Renovar(ctx, "x"); !errors.Is(err, oidc.ErrIndisponivel) {
		t.Fatalf("renovar fora do ar: %v", err)
	}
	// Volta sozinho: a descoberta que falhou não fica guardada.
	f.ForaDoAr(false)
	if _, err := p.ValidarAcesso(ctx, token); err != nil {
		t.Fatal(err)
	}
}

func TestJWKSForaDoArNaoEhCredencialRuim(t *testing.T) {
	ctx := context.Background()
	f, p := novo(t)
	token := f.Acesso(oidcfalso.Usuario{ID: "s", Nome: "S"})
	// A descoberta fica em memória; as chaves ainda não foram buscadas.
	if _, err := p.URLLogin(ctx, retorno, "e", "n", oidc.NovoVerificador()); err != nil {
		t.Fatal(err)
	}
	f.ForaDoAr(true)
	if _, err := p.ValidarAcesso(ctx, token); !errors.Is(err, oidc.ErrIndisponivel) {
		t.Fatalf("JWKS fora do ar: %v", err)
	}
}

func TestDeviceFlowERenovacao(t *testing.T) {
	ctx := context.Background()
	f, p := novo(t)
	d, err := p.IniciarDispositivo(ctx)
	if err != nil || d.DeviceCode == "" || d.UserCode == "" || d.URL == "" || d.Intervalo != time.Second || d.Validade <= 0 {
		t.Fatalf("início = %+v, %v", d, err)
	}
	espera := func(estado string, quer error) {
		t.Helper()
		if err := f.Decidir(d.UserCode, estado); err != nil {
			t.Fatal(err)
		}
		if _, err := p.TokenDispositivo(ctx, d.DeviceCode); !errors.Is(err, quer) {
			t.Fatalf("%s: %v, queria %v", estado, err, quer)
		}
	}
	espera("pendente", oidc.ErrPendente)
	espera("devagar", oidc.ErrDevagar)
	espera("negado", oidc.ErrNegado)
	espera("expirado", oidc.ErrExpirado)
	if err := f.Decidir(d.UserCode, "aprovado"); err != nil {
		t.Fatal(err)
	}
	tk, err := p.TokenDispositivo(ctx, d.DeviceCode)
	if err != nil || tk.Identidade.ID != "sub-ana" || tk.Acesso == "" || tk.Refresh == "" || tk.Validade <= 0 {
		t.Fatalf("aprovado = %+v, %v", tk.Identidade, err)
	}
	novoTk, err := p.Renovar(ctx, tk.Refresh)
	if err != nil || novoTk.Acesso == tk.Acesso || novoTk.Refresh == tk.Refresh || novoTk.Identidade.ID != "sub-ana" {
		t.Fatalf("renovar: %v", err)
	}
	f.RevogarRefresh()
	_, err = p.Renovar(ctx, novoTk.Refresh)
	if !errors.Is(err, oidc.ErrCredencial) || strings.Contains(err.Error(), novoTk.Refresh) {
		t.Fatalf("refresh revogado: %v", err)
	}
}

func TestSaida(t *testing.T) {
	_, p := novo(t)
	link, err := p.URLSaida(context.Background(), "idt", "https://orq.exemplo/auth/saiu")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	q := u.Query()
	if q.Get("id_token_hint") != "idt" || q.Get("post_logout_redirect_uri") != "https://orq.exemplo/auth/saiu" || q.Get("client_id") != oidcfalso.ClientID {
		t.Fatalf("saída = %s", link)
	}
}

func TestConfig(t *testing.T) {
	for _, c := range []oidc.Config{
		{},
		{Emissor: "https://kc/realms/x", ClientID: "orq"},
		{Emissor: "http://kc.exemplo/realms/x", ClientID: "orq", Segredo: "s"},
		{Emissor: "nao-url", ClientID: "orq", Segredo: "s"},
		{Emissor: "https://u:p@kc/realms/x", ClientID: "orq", Segredo: "s"},
	} {
		if _, err := oidc.Novo(c); err == nil {
			t.Errorf("config aceita: emissor %q", c.Emissor)
		}
	}
}
