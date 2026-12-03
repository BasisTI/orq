package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// O servidor central é um só endereço: a Central (com usuário), a página pública da spec (sem) e a
// API.
func TestUnificadoServeCentralPublicoEAPI(t *testing.T) {
	p := publica(t)
	var log []string
	u := &Unificado{
		Central: &Servidor{St: p.st, API: &InfoAPI{Versao: "1.2.3", Commit: "abc"}},
		Publico: &Publico{Fonte: p.st, Log: func(f string, a ...any) { log = append(log, sprintf(f, a...)) }},
	}
	cookie := autenticar(t, u.Central)
	maquina, err := p.st.GerarTokenMaquina(p.ctx, "ana", "m")
	if err != nil {
		t.Fatal(err)
	}
	h := u.Handler()
	pede := func(metodo, caminho, usuario string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(metodo, caminho, nil)
		r.Host = "pend.exemplo"
		if usuario != "" {
			r.Header.Set("Cookie", cookie)
			r.Header.Set("Authorization", "Bearer "+maquina.Token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		metodo, caminho, usuario string
		status                   int
	}{
		{"GET", "/s/" + p.codigo, "", 200},
		{"GET", "/s/inexistente", "", 404},
		{"GET", "/s/" + p.codigo + "/mais", "", 404},
		{"GET", "/estatico/app.css", "", 200},
		{"GET", "/estatico/htmx.min.js", "", 200},
		{"GET", "/estatico/htmx.min.js", "ana", 200},
		{"GET", "/", "", 303},
		{"GET", "/", "ana", 200},
		{"GET", "/saude", "", 200},
		{"GET", "/api/v1/saude", "", 200},
		{"GET", "/api/v1/versao", "", 401},
		{"GET", "/api/v1/snapshot", "", 401},
		{"GET", "/api/v1/versao", "ana", 200},
		{"GET", "/api/v1/snapshot", "ana", 200},
		{"GET", "/api/v1/nada", "ana", 404},
		{"POST", "/api/v1/snapshot", "ana", 405},
	} {
		if w := pede(c.metodo, c.caminho, c.usuario); w.Code != c.status {
			t.Errorf("%s %s (%q) = %d, queria %d: %.200s", c.metodo, c.caminho, c.usuario, w.Code, c.status, w.Body.String())
		}
	}
	if w := pede("GET", "/s/"+p.codigo, ""); w.Header().Get("X-Robots-Tag") != "noindex" {
		t.Errorf("a página pública saiu sem os cabeçalhos dela: %v", w.Header())
	}
	if strings.Contains(strings.Join(log, "\n"), p.codigo) {
		t.Error("o código foi para o log")
	}

	var v struct {
		Versao, Commit string
		Schema         int
		Banco          central.EstadoVersao
	}
	if err := json.Unmarshal(pede("GET", "/api/v1/versao", "ana").Body.Bytes(), &v); err != nil || v.Versao != "1.2.3" || v.Commit != "abc" || v.Schema != central.Schema() || v.Banco.Banco != central.Schema() {
		t.Errorf("versao = %+v, %v", v, err)
	}
	var s struct {
		Versao        int
		Coordenadores []struct{ Nome string }
	}
	w := pede("GET", "/api/v1/snapshot", "ana")
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || s.Versao == 0 || len(s.Coordenadores) == 0 || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("snapshot = %+v, %v, %v", s, err, w.Header())
	}
	var e struct{ Error struct{ Code string } }
	if err := json.Unmarshal(pede("GET", "/api/v1/snapshot", "").Body.Bytes(), &e); err != nil || e.Error.Code != "nao_autenticado" {
		t.Errorf("401 da API = %+v, %v", e, err)
	}
}

// Em loopback a API confere o Host como a Central, e a web do daemon não ganha a API.
func TestAPIConfereOHostEFicaForaDaWebDoDaemon(t *testing.T) {
	p := publica(t)
	u := &Unificado{Central: &Servidor{St: p.st, Porta: 8080, API: &InfoAPI{}}, Publico: &Publico{Fonte: p.st}}
	autenticar(t, u.Central)
	maquina, err := p.st.GerarTokenMaquina(p.ctx, "ana", "m")
	if err != nil {
		t.Fatal(err)
	}
	for host, status := range map[string]int{"127.0.0.1:8080": 200, "atacante.exemplo:8080": http.StatusMisdirectedRequest} {
		r := httptest.NewRequest("GET", "/api/v1/snapshot", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+maquina.Token)
		w := httptest.NewRecorder()
		u.Handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Errorf("Host %s = %d, queria %d", host, w.Code, status)
		}
	}
	r := httptest.NewRequest("GET", "/api/v1/snapshot", nil)
	r.Host = "127.0.0.1:8080"
	w := httptest.NewRecorder()
	daemon := &Servidor{St: p.st, Porta: 8080}
	r.Header.Set("Cookie", autenticar(t, daemon))
	daemon.Handler().ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("a web do daemon respondeu a API: %d", w.Code)
	}
}
