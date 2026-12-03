package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
)

// trocavel devolve primeiro um token recusado e, depois da recusa, o bom.
type trocavel struct {
	ruim, bom string
	recusados []string
}

func (c *trocavel) Token(_ context.Context, recusado string) (string, error) {
	if recusado != "" {
		c.recusados = append(c.recusados, recusado)
	}
	if len(c.recusados) > 0 {
		return c.bom, nil
	}
	return c.ruim, nil
}

func TestClienteMandaOBearerERenovaOUmaVez(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	url, _ := apiteste.Autenticado(t, banco)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.EntrarUsuario(ctx, "sub-ana", "Ana"); err != nil {
		t.Fatal(err)
	}
	g, err := st.GerarTokenMaquina(ctx, "sub-ana", "m")
	if err != nil {
		t.Fatal(err)
	}
	com := func(c api.Credencial) *api.Cliente {
		cli, err := api.Novo(url, api.Opcoes{Credencial: c})
		if err != nil {
			t.Fatal(err)
		}
		return cli
	}
	bom := com(api.CredencialFixa(g.Token))
	if _, err := bom.RegistrarCoord(ctx, central.Registro{Nome: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bom.Info(ctx); err != nil {
		t.Fatalf("Info: %v", err)
	}
	for nome, c := range map[string]*api.Cliente{"sem credencial": cliente(t, url), "inventado": com(api.CredencialFixa("orqm_inventado"))} {
		_, err := c.RegistrarCoord(ctx, central.Registro{Nome: "b"})
		if codigo(err) != "nao_autenticado" || !strings.Contains(err.Error()+recovery(err), "orq login") {
			t.Errorf("%s: %v", nome, err)
		}
		if _, err := c.Info(ctx); codigo(err) != "nao_autenticado" {
			t.Errorf("%s: Info: %v", nome, err)
		}
	}
	tr := &trocavel{ruim: "orqm_ruim", bom: g.Token}
	if _, err := com(tr).RegistrarCoord(ctx, central.Registro{Nome: "c"}); err != nil {
		t.Fatalf("depois de renovar: %v", err)
	}
	if len(tr.recusados) != 1 || tr.recusados[0] != "orqm_ruim" {
		t.Fatalf("recusados = %v", tr.recusados)
	}
}

func recovery(err error) string { return output.AsError(err).Recovery }
