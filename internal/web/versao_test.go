package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/BasisTI/orq/internal/api"
)

func TestVersaoServidorFormatacao(t *testing.T) {
	vAPI := fmt.Sprintf("API v%d", api.Versao)
	casos := []struct {
		nome string
		info *InfoAPI
		quer string
	}{
		{"sem InfoAPI", nil, vAPI},
		{"versao vazia", &InfoAPI{}, vAPI},
		{"versao sem commit", &InfoAPI{Versao: "2026.12.10"}, "orq 2026.12.10 · " + vAPI},
		{"versao com commit longo", &InfoAPI{Versao: "2026.12.10", Commit: "96c94bf1234567890"}, "orq 2026.12.10 (96c94bf) · " + vAPI},
		{"versao ja eh o commit", &InfoAPI{Versao: "96c94bf", Commit: "96c94bf1234567890"}, "orq 96c94bf · " + vAPI},
		{"versao dirty igual ao commit", &InfoAPI{Versao: "96c94bf-dirty", Commit: "96c94bf1234567890"}, "orq 96c94bf-dirty · " + vAPI},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			s := &Servidor{API: tc.info}
			if got := s.versaoServidor(); got != tc.quer {
				t.Errorf("versaoServidor() = %q, queria %q", got, tc.quer)
			}
		})
	}
}

func TestVersaoAPINoRodapeDaCentral(t *testing.T) {
	vAPI := fmt.Sprintf("API v%d", api.Versao)

	c := vazia(t, false)
	for _, rota := range []string{"/", "/maquinas", "/pendencias"} {
		code, html := c.get(rota)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", rota, code)
		}
		contem(t, html, `<span class="rodape-versao">`+vAPI+`</span>`)
	}

	c.f.srv.API = &InfoAPI{Versao: "2026.12.10", Commit: "abcdef123456"}
	esperado := "orq 2026.12.10 (abcdef1) · " + vAPI
	for _, rota := range []string{"/", "/maquinas"} {
		code, html := c.get(rota)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", rota, code)
		}
		contem(t, html, `<span class="rodape-versao">`+esperado+`</span>`)
	}

	// Página sem autenticação (/auth/saiu) não expõe versão do servidor nem da API.
	r := httptest.NewRequest("GET", "/auth/saiu", nil)
	r.Host = "pend.exemplo"
	w := httptest.NewRecorder()
	c.f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /auth/saiu = %d", w.Code)
	}
	naoContem(t, w.Body.String(), "rodape-versao", vAPI, "2026.12.10")
}

func TestVersaoAPINaoApareceNaPaginaPublica(t *testing.T) {
	p := publica(t)
	u := &Unificado{
		Central: &Servidor{St: p.st, API: &InfoAPI{Versao: "2026.12.10", Commit: "abcdef123456"}},
		Publico: &Publico{Fonte: p.st},
	}
	r := httptest.NewRequest("GET", "/s/"+p.codigo, nil)
	r.Host = "pend.exemplo"
	w := httptest.NewRecorder()
	u.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /s/%s = %d", p.codigo, w.Code)
	}
	vAPI := fmt.Sprintf("API v%d", api.Versao)
	naoContem(t, w.Body.String(), "rodape-versao", vAPI, "2026.12.10")
}
