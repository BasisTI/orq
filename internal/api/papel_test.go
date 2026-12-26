package api_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func comToken(t *testing.T, url, token string) *api.Cliente {
	t.Helper()
	c, err := api.Novo(url, api.Opcoes{Credencial: api.CredencialFixa(token)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// O papel vem do token de acesso a cada pedido; a onda alheia é 404 para o Desenvolvedor e 403,
// com código próprio, para o Gerente que tenta operar.
func TestPapeisPelaAPI(t *testing.T) {
	ctx := context.Background()
	url, kc := apiteste.Autenticado(t, pgteste.Novo(t))
	ana := oidcfalso.Usuario{ID: "sub-ana", Nome: "Ana"}
	bia := oidcfalso.Usuario{ID: "sub-bia", Nome: "Bia"}
	gil := oidcfalso.Usuario{ID: "sub-gil", Nome: "Gil"}
	kc.Gerente(gil.ID, true)

	cAna := comToken(t, url, kc.Acesso(ana))
	co, err := cAna.RegistrarCoord(ctx, central.Registro{Nome: "ca", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := cAna.CriarOnda(ctx, co, central.NovaOnda{Titulo: "da ana", US: []refs.US{{Ref: 1}}})
	if err != nil || o.Dono == nil || o.Dono.ID != ana.ID || o.Dono.Nome != "Ana" {
		t.Fatalf("onda = %+v, %v", o.Dono, err)
	}

	cBia := comToken(t, url, kc.Acesso(bia))
	_, err = cBia.VerOnda(ctx, o.ID)
	if codigo(err) != central.CodigoOndaNaoEncontrada || output.AsError(err).Exit != output.ExitNotFound {
		t.Fatalf("bia: %v", err)
	}
	if s, err := cBia.Snapshot(ctx, true); err != nil || len(s.Coordenadores) != 0 {
		t.Fatalf("snapshot da bia = %+v, %v", s.Coordenadores, err)
	}

	acessoGil := kc.Acesso(gil)
	cGil := comToken(t, url, acessoGil)
	if _, err := cGil.VerOnda(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := cGil.EncerrarOnda(ctx, "", o.ID); codigo(err) != central.CodigoSomenteComunicacao {
		t.Fatalf("gil encerrando: %v", err)
	}
	if err := cGil.ConferirOperacao(ctx, o.ID); codigo(err) != central.CodigoSomenteComunicacao {
		t.Fatalf("gil conferindo: %v", err)
	}
	if s, err := cGil.Snapshot(ctx, false); err != nil || len(s.Coordenadores) != 1 {
		t.Fatalf("snapshot do gil = %+v, %v", s.Coordenadores, err)
	}
	if s, err := cGil.SnapshotProprio(ctx, false); err != nil || len(s.Coordenadores) != 0 {
		t.Fatalf("snapshot próprio do gil = %+v, %v", s.Coordenadores, err)
	}
	p, err := cAna.AbrirPendencia(ctx, nil, refs.US{Projeto: "orq", Ref: 1}, "duvida", "qual?", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := cGil.ResponderPendencia(ctx, nil, refs.Pend{US: p.RefUS(), Numero: p.Numero}, central.Resposta{Texto: "essa", Por: central.PorChat})
	if err != nil || r.RespondidaPor == nil || *r.RespondidaPor != gil.ID {
		t.Fatalf("resposta = %+v, %v", r.RespondidaPor, err)
	}

	// Os status HTTP: 403 e 404.
	for token, quer := range map[string]int{acessoGil: http.StatusForbidden, kc.Acesso(bia): http.StatusNotFound} {
		r, _ := http.NewRequest("POST", url+api.RotaRPC+"EncerrarOnda", strings.NewReader(`{"args":["",1]}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set(api.CabecalhoVersao, strconv.Itoa(api.Versao))
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != quer {
			t.Errorf("status = %d, queria %d", res.StatusCode, quer)
		}
	}

	// A troca de papel no provedor vale na renovação seguinte, pelas rotas do orq login.
	anonimo := cliente(t, url)
	kc.Gerente(gil.ID, false)
	tk, err := anonimo.Renovar(ctx, kc.Refresh(gil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comToken(t, url, tk.AccessToken).VerOnda(ctx, o.ID); codigo(err) != central.CodigoOndaNaoEncontrada {
		t.Fatalf("sem o papel: %v", err)
	}
	kc.Gerente(gil.ID, true)
	tk, err = anonimo.Renovar(ctx, tk.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comToken(t, url, tk.AccessToken).VerOnda(ctx, o.ID); err != nil {
		t.Fatalf("com o papel de volta: %v", err)
	}
}

func TestEsperaTecnicaPapeis(t *testing.T) {
	ctx := context.Background()
	url, kc := apiteste.Autenticado(t, pgteste.Novo(t))
	ana := comToken(t, url, kc.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"}))
	bia := comToken(t, url, kc.Acesso(oidcfalso.Usuario{ID: "bia", Nome: "Bia"}))
	kc.Gerente("gil", true)
	gil := comToken(t, url, kc.Acesso(oidcfalso.Usuario{ID: "gil", Nome: "Gil"}))
	co, err := ana.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 169}
	o, err := ana.CriarOnda(ctx, co, central.NovaOnda{Titulo: "onda", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	p := central.PedidoEspera{OndaID: o.ID, Ciclo: 1, Chave: "abrir", ConducaoTecnica: central.ConducaoTecnica{Motivo: "CI", Responsavel: "Ana", ProximaAcao: "testar", Condicao: "ambiente online"}}
	e, err := ana.RegistrarEsperaTecnica(ctx, &co, u, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bia.ConsultarEsperasTecnicas(ctx, o.ID, nil); codigo(err) != central.CodigoOndaNaoEncontrada {
		t.Fatal(err)
	}
	if es, err := gil.ConsultarEsperasTecnicas(ctx, o.ID, nil); err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
	for _, c := range []*api.Cliente{bia, gil} {
		if _, err := c.RegistrarEsperaTecnica(ctx, &co, u, p); err == nil {
			t.Fatal("replay de outro dono")
		}
		if _, err := c.VerificarEsperasTecnicas(ctx, o.ID); err == nil {
			t.Fatal("verificação indevida")
		}
		q := p
		q.ID = e.ID
		q.Revisao = 1
		q.Chave = "troca"
		q.Responsavel = "outra"
		q.Evidencia = "teste"
		if _, err := c.AtualizarEsperaTecnica(ctx, &co, u, q); err == nil {
			t.Fatal("troca indevida")
		}
		if _, err := c.ResolverEsperaTecnica(ctx, &co, u, q); err == nil {
			t.Fatal("resolução indevida")
		}
	}
	if !api.PermitePreflight("ConsultarEsperasTecnicas") || api.PermitePreflight("VerificarEsperasTecnicas") {
		t.Fatal("pré-voo")
	}
}
