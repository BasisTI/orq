package web

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// sessaoGerente é uma sessão cujo ID token traz o client role. O servidor já validou o token no
// login, então aqui basta o corpo.
func sessaoGerente(c *cena, id string) string {
	c.t.Helper()
	_, err := c.st.EntrarUsuario(c.ctx, id, id)
	c.ok(err)
	idToken := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"resource_access":{"orq":{"roles":["orq-gerente"]}}}`)) + ".y"
	seg, err := c.st.CriarSessao(c.ctx, id, idToken, 240*time.Hour)
	c.ok(err)
	return "__Host-orq_sessao=" + seg
}

// duasPessoas monta uma onda da ana e uma da bia, cada uma com uma pendência.
func duasPessoas(t *testing.T) (c *cena, daAnaID, daBiaID string) {
	t.Helper()
	c = vazia(t, false)
	monta := func(id, nome, coord, projeto string, ref int) string {
		u, err := c.st.GarantirUsuario(c.ctx, id, nome)
		c.ok(err)
		ctx := central.ComUsuario(c.ctx, u)
		co, err := c.st.RegistrarCoord(ctx, central.Registro{Nome: coord, Pane: "wA:" + coord, Projeto: projeto})
		c.ok(err)
		o, err := c.st.CriarOnda(ctx, co, central.NovaOnda{Titulo: "Onda de " + nome, US: []refs.US{{Projeto: projeto, Ref: ref}}})
		c.ok(err)
		_, err = c.st.AbrirPendencia(ctx, nil, refs.US{Projeto: projeto, Ref: ref}, "duvida", "pergunta de "+nome, "")
		c.ok(err)
		return strconv.FormatInt(o.ID, 10)
	}
	return c, monta("ana", "ana", "ca", "proja", 1), monta("bia", "Bia Lima", "cb", "projb", 2)
}

func TestDesenvolvedorNaWebSoVeAsProprias(t *testing.T) {
	c, minha, alheia := duasPessoas(t)
	code, html := c.get("/")
	if code != 200 {
		t.Fatalf("GET / = %d", code)
	}
	contem(t, html, "Onda de ana")
	// Só há ondas dela à vista: o selo de dono não se repete em cada linha (US #137).
	naoContem(t, html, "Onda de Bia Lima", "filtro-dono", "projb", "selo-dono")
	_, html = c.get("/pendencias")
	contem(t, html, "pergunta de ana")
	naoContem(t, html, "pergunta de Bia Lima", `name="usuario"`, "selo-dono")
	for de, para := range map[string]string{"/?usuario=bia": "/", "/?usuario=ana": "/", "/pendencias?usuario=bia&projeto=proja": "/pendencias?projeto=proja"} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d %q, quer 303 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}
	if code, _ := c.get("/onda/" + minha); code != 200 {
		t.Errorf("própria = %d", code)
	}
	if w := c.f.hx("GET", "/p/projb/2/1/corpo", "/pendencias", ""); w.Code != 404 {
		t.Errorf("corpo alheio = %d, quer 404", w.Code)
	}
	for _, p := range []string{"/onda/" + alheia, "/projeto/projb", "/p/projb/2/1"} {
		if code, _ := c.get(p); code != 404 {
			t.Errorf("GET %s = %d, quer 404", p, code)
		}
	}
	for _, p := range []string{"/p/projb/2/1/responder", "/onda/" + alheia + "/mensagens"} {
		if w := c.f.faz(req{metodo: "POST", caminho: p, corpo: "texto=oi"}); w.Code != 404 {
			t.Errorf("POST %s = %d, quer 404", p, w.Code)
		}
	}
}

func TestGerenteFiltraPorUsuario(t *testing.T) {
	c, daAnaID, daBiaID := duasPessoas(t)
	c.f.cookie = sessaoGerente(c, "gil")
	_, html := c.get("/")
	contem(t, html, "Onda de ana", "Onda de Bia Lima", `class="filtro-dono"`, `href="/?usuario=bia"`, `href="/" aria-current="true">todos`)
	// Na visão de mais de uma pessoa, toda onda e toda pendência dizem de quem são.
	contem(t, html, `title="dono da onda">ana</span>`, `title="dono da onda">Bia Lima</span>`)
	_, pends := c.get("/pendencias")
	contem(t, pends, `title="dono da onda">ana</span>`, `title="dono da onda">Bia Lima</span>`)
	_, html = c.get("/?usuario=bia")
	contem(t, html, "Onda de Bia Lima", `href="/?usuario=bia" aria-current="true">Bia Lima`, "<b>1</b> onda aberta")
	naoContem(t, html, "Onda de ana")

	// O /vivo da aba filtrada não toca na onda de fora do filtro, e o hash é o da página.
	m := valsRe.FindStringSubmatch(html)
	if m == nil {
		t.Fatal("sem o #vivo")
	}
	w := c.f.hx("GET", "/vivo?"+valsParaQuery(m[1]), "/?usuario=bia", "")
	vivo := corpo(w)
	naoContem(t, vivo, "A lista mudou", `id="onda-`+daAnaID+`-barra"`)
	contem(t, vivo, `id="onda-`+daBiaID+`-barra"`)

	_, html = c.get("/pendencias?usuario=bia")
	contem(t, html, "pergunta de Bia Lima", `name="usuario"`, `<option value="bia" selected>Bia Lima</option>`)
	naoContem(t, html, "pergunta de ana", `value="proja"`)
	w = c.f.hx("GET", "/pendencias?usuario=bia", "/pendencias", "")
	if w.Header().Get("HX-Push-Url") != "/pendencias?usuario=bia" {
		t.Errorf("push = %q", w.Header().Get("HX-Push-Url"))
	}
	for de, para := range map[string]string{
		"/?usuario=ninguem":                         "/",
		"/pendencias?usuario=ninguem&projeto=proja": "/pendencias",
		"/pendencias?usuario=bia&projeto=proja":     "/pendencias?usuario=bia",
	} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d %q, quer 303 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}

	// A página da onda alheia abre, com o dono; a resposta e a mensagem mostram quem foi.
	code, html := c.get("/onda/" + daBiaID)
	if code != 200 {
		t.Fatalf("onda alheia = %d", code)
	}
	contem(t, html, "Bia Lima", "selo-dono")
	w = c.f.faz(req{metodo: "POST", caminho: "/p/projb/2/1/responder", corpo: url.Values{"texto": {"sim"}}.Encode()})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("responder = %d %s", w.Code, corpo(w))
	}
	contem(t, corpo(c.f.hx("GET", "/p/projb/2/1/corpo", "/pendencias", "")), "respondida por gil")
	if w = c.f.faz(req{metodo: "POST", caminho: "/onda/" + daBiaID + "/mensagens", corpo: "texto=oi"}); w.Code >= 400 {
		t.Fatalf("mensagem = %d %s", w.Code, corpo(w))
	}
	_, html = c.get("/?usuario=bia")
	contem(t, html, "<b>gil</b>")
}
