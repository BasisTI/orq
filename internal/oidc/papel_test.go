package oidc_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/oidcfalso"
)

func TestPapelDeGerenteNosTokens(t *testing.T) {
	ctx := context.Background()
	f, p := novo(t)
	bia := oidcfalso.Usuario{ID: "sub-bia", Nome: "Bia"}

	id, err := p.ValidarAcesso(ctx, f.Acesso(bia))
	if err != nil || id.Gerente || p.GerenteNoIDToken(f.Identidade(bia)) {
		t.Fatalf("sem o client role: %+v, %v", id, err)
	}
	f.Gerente(bia.ID, true)
	id, err = p.ValidarAcesso(ctx, f.Acesso(bia))
	if err != nil || !id.Gerente || !p.GerenteNoIDToken(f.Identidade(bia)) {
		t.Fatalf("com o client role: %+v, %v", id, err)
	}
	// A troca no provedor vale na renovação seguinte.
	tk, err := p.Renovar(ctx, f.Refresh(bia))
	if err != nil || !tk.Identidade.Gerente {
		t.Fatalf("renovação: %+v, %v", tk.Identidade, err)
	}
	f.Gerente(bia.ID, false)
	tk, err = p.Renovar(ctx, tk.Refresh)
	if err != nil || tk.Identidade.Gerente {
		t.Fatalf("renovação sem o papel: %+v, %v", tk.Identidade, err)
	}

	// Só o client role do client do orq conta: nem o papel de realm nem o de outro client.
	f.Adulterar(func(_ string, c map[string]any) {
		c["realm_access"] = map[string]any{"roles": []string{"orq-gerente"}}
		c["resource_access"] = map[string]any{"outro": map[string]any{"roles": []string{"orq-gerente"}}}
	})
	if id, err = p.ValidarAcesso(ctx, f.Acesso(bia)); err != nil || id.Gerente {
		t.Fatalf("papel de outro lugar: %+v, %v", id, err)
	}
	// Formato estranho não derruba o login: só não é Gerente.
	f.Adulterar(func(_ string, c map[string]any) { c["resource_access"] = "nada" })
	if id, err = p.ValidarAcesso(ctx, f.Acesso(bia)); err != nil || id.Gerente {
		t.Fatalf("resource_access estranho: %+v, %v", id, err)
	}
	for _, lixo := range []string{"", "abc", "a.b.c", "a." + "!!" + ".c"} {
		if p.GerenteNoIDToken(lixo) {
			t.Fatalf("%q não é um token", lixo)
		}
	}
}
