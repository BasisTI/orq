package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/oidcfalso"
)

// navegador é um orq servidor com TLS na frente de um provedor falso, e um cliente com cookies,
// como o navegador da pessoa.
type navegador struct {
	t   *testing.T
	f   *fixture
	kc  *oidcfalso.Provedor
	srv *httptest.Server
	c   *http.Client
	log *strings.Builder
}

func abrirNavegador(t *testing.T) *navegador {
	t.Helper()
	f := nova(t, true)
	kc := oidcfalso.Novo(t)
	// As ondas da fixture são da "ana" local; quem entra pelo provedor as vê como Gerente.
	kc.Gerente("sub-ana", true)
	n := &navegador{t: t, f: f, kc: kc, log: &strings.Builder{}}
	srv := httptest.NewUnstartedServer(nil)
	endereco := "https://" + srv.Listener.Addr().String()
	auth, err := NovaAutenticacao(oidc.Config{Emissor: kc.Emissor(), ClientID: oidcfalso.ClientID, Segredo: oidcfalso.Segredo}, endereco)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.Auth = auth
	f.srv.API = &InfoAPI{Versao: "teste"}
	f.srv.Log = func(format string, args ...any) { n.log.WriteString(sprintf(format, args...) + "\n") }
	srv.Config.Handler = f.srv.Handler()
	srv.StartTLS()
	t.Cleanup(srv.Close)
	n.srv = srv
	n.c = srv.Client()
	n.c.Jar, _ = cookiejar.New(nil)
	return n
}

// semSeguir faz um pedido sem seguir redirecionamento.
func (n *navegador) semSeguir(metodo, alvo string, corpo url.Values, cab map[string]string) (*http.Response, string) {
	n.t.Helper()
	if !strings.Contains(alvo, "://") {
		alvo = n.srv.URL + alvo
	}
	var body io.Reader
	if corpo != nil {
		body = strings.NewReader(corpo.Encode())
	}
	r, err := http.NewRequest(metodo, alvo, body)
	if err != nil {
		n.t.Fatal(err)
	}
	if corpo != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range cab {
		r.Header.Set(k, v)
	}
	c := *n.c
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// seguir é a navegação comum, com os redirecionamentos.
func (n *navegador) seguir(caminho string) (*http.Response, string) {
	n.t.Helper()
	res, err := n.c.Get(n.srv.URL + caminho)
	if err != nil {
		n.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// ateOCallback começa o login e para antes de entregar o código ao orq.
func (n *navegador) ateOCallback() string {
	n.t.Helper()
	res, _ := n.semSeguir("GET", "/auth/entrar?voltar=/pendencias", nil, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), n.kc.Emissor()+"/authorize?") {
		n.t.Fatalf("entrar = %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res2, _ := n.semSeguir("GET", res.Header.Get("Location"), nil, nil)
	return res2.Header.Get("Location")
}

func TestWebSemSessaoVaiAoKeycloakEVoltaLogada(t *testing.T) {
	n := abrirNavegador(t)
	res, _ := n.semSeguir("GET", "/p/orq/15/1?x=1", nil, nil)
	quer := n.srv.URL + "/auth/entrar?voltar=" + url.QueryEscape("/p/orq/15/1?x=1")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != quer {
		t.Fatalf("sem sessão = %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, html := n.seguir("/p/orq/15/1")
	if res.StatusCode != 200 || res.Request.URL.Path != "/p/orq/15/1" || !strings.Contains(html, "Ana Souza") || !strings.Contains(html, `action="/auth/sair"`) || !strings.Contains(html, `href="/tokens"`) {
		t.Fatalf("depois do login = %d %s\n%s", res.StatusCode, res.Request.URL, html)
	}
	var sessao *http.Cookie
	u, _ := url.Parse(n.srv.URL)
	for _, c := range n.c.Jar.Cookies(u) {
		if c.Name == "__Host-orq_sessao" {
			sessao = c
		}
	}
	if sessao == nil {
		t.Fatalf("sem o cookie de sessão: %v", n.c.Jar.Cookies(u))
	}
	// A resposta é do usuário do token, e o X-Orq-User não vale nada.
	res, _ = n.semSeguir("POST", "/p/orq/15/1/responder", url.Values{"opcao": {"1"}}, map[string]string{"X-Orq-User": "mallory"})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("responder = %d", res.StatusCode)
	}
	p := n.f.pend()
	if *p.RespondidaPor != "sub-ana" || *p.RespondidaPorNome != "Ana Souza" {
		t.Fatalf("respondida_por = %q", *p.RespondidaPor)
	}
	if _, html := n.seguir("/p/orq/15/1"); !strings.Contains(html, "Ana Souza") || strings.Contains(doMain(html), "sub-ana") {
		t.Errorf("a página mostra o identificador em vez do nome:\n%s", html)
	}

	// Sair encerra no orq e manda ao Keycloak, que volta para a página de saída.
	res, _ = n.semSeguir("POST", "/auth/sair", url.Values{}, nil)
	loc := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, n.kc.Emissor()+"/logout?") || !strings.Contains(loc, "id_token_hint=") || !strings.Contains(loc, url.QueryEscape(n.srv.URL+"/auth/saiu")) {
		t.Fatalf("sair = %d %s", res.StatusCode, loc)
	}
	if res, _ := n.semSeguir("GET", "/", nil, map[string]string{"Cookie": sessao.Name + "=" + sessao.Value}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("o cookie antigo ainda vale: %d", res.StatusCode)
	}
	if res, html := n.seguir("/auth/saiu"); res.StatusCode != 200 || !strings.Contains(html, "Você saiu") {
		t.Fatalf("saiu = %d %s", res.StatusCode, html)
	}
	n.semVazar()
}

// semVazar confere que o diário e o log não têm segredo do provedor.
func (n *navegador) semVazar(extras ...string) {
	n.t.Helper()
	ev, err := n.f.st.Diario(context.Background(), nil, central.FiltroDiario{Limite: 1000})
	if err != nil {
		n.t.Fatal(err)
	}
	b, _ := json.Marshal(ev)
	for _, s := range append(n.kc.Segredos(), extras...) {
		if s == "" {
			continue
		}
		if strings.Contains(string(b), s) {
			n.t.Errorf("segredo no diário: %.12s…", s)
		}
		if strings.Contains(n.log.String(), s) {
			n.t.Errorf("segredo no log: %.12s…", s)
		}
	}
}

func TestCallbackRecusado(t *testing.T) {
	casos := map[string]struct {
		preparar func(*navegador)
		mudar    func(url.Values)
		semCook  bool
		status   int
	}{
		"state errado":        {mudar: func(q url.Values) { q.Set("state", "outro") }, status: 401},
		"sem o cookie":        {semCook: true, status: 401},
		"erro do provedor":    {mudar: func(q url.Values) { q.Del("code"); q.Set("error", "access_denied") }, status: 401},
		"código inventado":    {mudar: func(q url.Values) { q.Set("code", "x") }, status: 401},
		"nonce errado":        {preparar: func(n *navegador) { n.kc.Adulterar(func(_ string, c map[string]any) { c["nonce"] = "outro" }) }, status: 401},
		"token vencido":       {preparar: func(n *navegador) { n.kc.Validade(-time.Hour) }, status: 401},
		"assinatura inválida": {preparar: func(n *navegador) { n.kc.AssinarErrado(true) }, status: 401},
		"provedor fora do ar": {preparar: func(n *navegador) { n.kc.ForaDoAr(true) }, status: 503},
	}
	for nome, c := range casos {
		t.Run(nome, func(t *testing.T) {
			n := abrirNavegador(t)
			volta := n.ateOCallback()
			if c.preparar != nil {
				c.preparar(n)
			}
			u, err := url.Parse(volta)
			if err != nil {
				t.Fatal(err)
			}
			if c.mudar != nil {
				q := u.Query()
				c.mudar(q)
				u.RawQuery = q.Encode()
			}
			if c.semCook {
				n.c.Jar, _ = cookiejar.New(nil)
			}
			res, html := n.semSeguir("GET", u.String(), nil, nil)
			if res.StatusCode != c.status {
				t.Fatalf("callback = %d\n%s", res.StatusCode, html)
			}
			for _, ck := range res.Cookies() {
				if ck.Name == "__Host-orq_sessao" && ck.Value != "" {
					t.Fatal("abriu sessão")
				}
			}
			if res, _ := n.semSeguir("GET", "/", nil, nil); res.StatusCode != http.StatusSeeOther {
				t.Fatalf("ficou logado: %d", res.StatusCode)
			}
			n.semVazar()
		})
	}
}

func TestCookieDeLoginAdulteradoNaoValeEVoltarNaoSaiDoSite(t *testing.T) {
	n := abrirNavegador(t)
	volta := n.ateOCallback()
	u, _ := url.Parse(n.srv.URL)
	var login string
	for _, c := range n.c.Jar.Cookies(u) {
		if c.Name == "__Host-orq_login" {
			login = c.Value
		}
	}
	n.c.Jar, _ = cookiejar.New(nil)
	res, _ := n.semSeguir("GET", volta, nil, map[string]string{"Cookie": "__Host-orq_login=x" + login})
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cookie adulterado = %d", res.StatusCode)
	}
	for _, alvo := range []string{"https://evil.example/", "//evil.example", "/\\evil.example", "evil", "/auth/sair"} {
		res, _ := n.semSeguir("GET", "/auth/entrar?voltar="+url.QueryEscape(alvo), nil, nil)
		res, _ = n.semSeguir("GET", res.Header.Get("Location"), nil, nil)
		res, _ = n.semSeguir("GET", res.Header.Get("Location"), nil, nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
			t.Errorf("voltar=%q → %d %q", alvo, res.StatusCode, res.Header.Get("Location"))
		}
	}
}

func TestSemSessaoNosFragmentosENoPost(t *testing.T) {
	f := nova(t, true)
	pagina := f.faz(req{metodo: "GET", caminho: "/", cab: map[string]string{"Cookie": "", "X-Orq-Pagina": "1"}})
	if pagina.Code != http.StatusUnauthorized || pagina.Header().Get("Location") != "" || !strings.Contains(corpo(pagina), "sessão acabou") {
		t.Errorf("consulta sem sessão = %d", pagina.Code)
	}
	for _, p := range []string{"/vivo", "/pendencias", "/p/orq/15/1/corpo"} {
		w := f.faz(req{metodo: "GET", caminho: p, cab: map[string]string{"Cookie": "", "HX-Request": "true"}})
		if w.Code != http.StatusUnauthorized || w.Header().Get("Location") != "" || !strings.Contains(corpo(w), "sessão acabou") {
			t.Errorf("%s = %d %v", p, w.Code, w.Header())
		}
	}
	w := f.faz(req{metodo: "POST", caminho: "/p/orq/15/1/responder", corpo: form(url.Values{"opcao": {"1"}}), cab: map[string]string{"Cookie": "", "HX-Request": "true"}})
	if w.Code != http.StatusUnauthorized || w.Header().Get("HX-Retarget") != "find .erro" {
		t.Errorf("POST de fragmento = %d %v", w.Code, w.Header())
	}
	for _, c := range []req{{metodo: "GET", caminho: "/"}, {metodo: "GET", caminho: "/historico"}, {metodo: "GET", caminho: "/tokens"}, {metodo: "GET", caminho: "/nao-existe"},
		{metodo: "POST", caminho: "/p/orq/15/1/responder", corpo: form(url.Values{"opcao": {"1"}})}, {metodo: "POST", caminho: "/tokens", corpo: "nome=x"}} {
		c.cab = map[string]string{"Cookie": "", "X-Orq-User": "mallory"}
		w := f.faz(c)
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), urlPublicaTeste+"/auth/entrar?voltar=") {
			t.Errorf("%s %s = %d %v", c.metodo, c.caminho, w.Code, w.Header())
		}
	}
	if w := f.faz(req{metodo: "GET", caminho: "/avisos", cab: semSessao}); w.Code != http.StatusUnauthorized {
		t.Errorf("/avisos = %d", w.Code)
	}
	if f.pend().Estado != central.EstadoAberta {
		t.Fatal("gravou sem sessão")
	}
	if w := f.faz(req{metodo: "GET", caminho: "/saude", cab: semSessao}); w.Code != 200 {
		t.Errorf("/saude = %d", w.Code)
	}
	// Sem a autenticação configurada, nada além da saúde responde.
	f.srv.Auth = nil
	if w := f.faz(req{metodo: "GET", caminho: "/"}); w.Code == 200 {
		t.Error("sem autenticação a Central respondeu")
	}
}

var reToken = regexp.MustCompile(`orqm_[A-Za-z0-9_-]{43}`)

func TestTokenDeMaquinaNaWeb(t *testing.T) {
	n := abrirNavegador(t)
	if res, html := n.seguir("/tokens"); res.StatusCode != 200 || !strings.Contains(html, "Gerar token") {
		t.Fatalf("/tokens = %d %s", res.StatusCode, html)
	}
	res, html := n.semSeguir("POST", "/tokens", url.Values{"nome": {"cedagente"}}, nil)
	token := reToken.FindString(html)
	if res.StatusCode != 200 || token == "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("gerar = %d\n%s", res.StatusCode, html)
	}
	// O botão de copiar (US #138) aponta para o valor e vem escondido: sem script inline, o app.js o mostra.
	if !strings.Contains(html, `<code id="token-novo-valor">ORQ_TOKEN_MAQUINA=`+token+`</code>`) ||
		!strings.Contains(html, `<button type="button" class="btn btn-sm" data-copiar="token-novo-valor" hidden>Copiar</button><span class="copiar-estado" role="status"></span>`) ||
		strings.Count(html, token) != 1 {
		t.Fatalf("token sem botão de copiar, ou repetido na página:\n%s", html)
	}
	_, html = n.seguir("/tokens")
	if reToken.MatchString(html) || !strings.Contains(html, "cedagente") || !strings.Contains(html, "ativo") {
		t.Fatalf("o token aparece de novo ou a lista sumiu:\n%s", html)
	}
	snapshot := func() int {
		res, _ := n.semSeguir("GET", "/api/v1/snapshot", nil, map[string]string{"Authorization": "Bearer " + token, "Cookie": "x=y"})
		return res.StatusCode
	}
	if s := snapshot(); s != 200 {
		t.Fatalf("API com o token = %d", s)
	}
	if _, html := n.seguir("/tokens"); strings.Contains(html, "nunca usado") {
		t.Errorf("sem o último uso:\n%s", html)
	}
	ts, err := n.f.st.ListarTokensMaquina(context.Background(), "sub-ana")
	if err != nil || len(ts) != 1 {
		t.Fatal(ts, err)
	}
	res, _ = n.semSeguir("POST", "/tokens/"+strconv.FormatInt(ts[0].ID, 10)+"/revogar", url.Values{}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/tokens" {
		t.Fatalf("revogar = %d", res.StatusCode)
	}
	if s := snapshot(); s != 401 {
		t.Fatalf("API com o token revogado = %d", s)
	}
	if _, html := n.seguir("/tokens"); !strings.Contains(html, "revogado") {
		t.Errorf("sem o estado revogado:\n%s", html)
	}
	for _, c := range []struct {
		caminho string
		corpo   url.Values
		status  int
	}{{"/tokens", url.Values{"nome": {""}}, 400}, {"/tokens/999/revogar", url.Values{}, 404}, {"/tokens/x/revogar", url.Values{}, 404}} {
		if res, _ := n.semSeguir("POST", c.caminho, c.corpo, nil); res.StatusCode != c.status {
			t.Errorf("POST %s = %d, queria %d", c.caminho, res.StatusCode, c.status)
		}
	}
	if res, _ := n.semSeguir("POST", "/tokens", url.Values{"nome": {"x"}}, map[string]string{"Origin": "https://evil.example"}); res.StatusCode != 403 {
		t.Errorf("gerar de outra origem = %d", res.StatusCode)
	}
	n.semVazar(token, strings.TrimPrefix(token, central.PrefixoTokenMaquina))
}

func TestAPIExigeCredencial(t *testing.T) {
	n := abrirNavegador(t)
	n.seguir("/") // há uma sessão no navegador: ela não vale na API
	u := oidcfalso.Usuario{ID: "sub-bia", Nome: "Bia"}
	n.kc.Gerente(u.ID, true)
	erro := func(cab map[string]string) (int, string, string) {
		res, corpo := n.semSeguir("GET", "/api/v1/snapshot", nil, cab)
		var e struct {
			Error struct{ Code, Cause, Recovery string }
		}
		if res.StatusCode != 200 {
			if err := json.Unmarshal([]byte(corpo), &e); err != nil || e.Error.Cause == "" {
				t.Errorf("sem envelope: %q", corpo)
			}
		}
		return res.StatusCode, e.Error.Code, e.Error.Recovery
	}
	bearer := func(s string) map[string]string { return map[string]string{"Authorization": "Bearer " + s} }
	nega := func(nome string, cab map[string]string) {
		t.Helper()
		s, code, rec := erro(cab)
		if s != 401 || code != "nao_autenticado" || !strings.Contains(rec, "orq login") {
			t.Errorf("%s = %d %q %q", nome, s, code, rec)
		}
	}
	nega("sem credencial (com cookie de sessão)", nil)
	nega("X-Orq-User", map[string]string{"X-Orq-User": "ana"})
	nega("basic", map[string]string{"Authorization": "Basic YTpi"})
	nega("lixo", bearer("lixo"))
	nega("token de máquina inventado", bearer(central.PrefixoTokenMaquina+"x"))
	n.kc.Validade(-time.Minute)
	nega("token vencido", bearer(n.kc.Acesso(u)))
	n.kc.Validade(time.Minute)
	token := n.kc.Acesso(u)
	if s, _, _ := erro(bearer(token)); s != 200 {
		t.Errorf("token bom = %d", s)
	}
	// A RPC também, e o usuário do token é quem responde.
	c, err := api.Novo(n.srv.URL, api.Opcoes{Credencial: api.CredencialFixa(token), Transporte: n.srv.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	p := n.f.pend()
	r, err := c.ResponderPendencia(context.Background(), nil, refPend1(), central.Resposta{Opcao: opcao(1), Por: "forjado"})
	if err != nil || *r.RespondidaPor != "sub-bia" || *r.RespondidaPorNome != "Bia" {
		t.Fatalf("RPC = %v (antes %s)", err, p.Estado)
	}
	n.semVazar(token)
}
