package web

import (
	"context"
	"errors"
	stdhtml "html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Testes da story 3 (#24): a aba Pendências, o corpo da pendência, o POST por htmx, os erros
// dentro do formulário, a cascata, a troca de rotas e a exceção do histórico.

const hxAtual = "http://127.0.0.1:8080"

// hx faz uma requisição com HX-Request e o HX-Current-URL da aba em que a pessoa está.
func (f *fixture) hx(metodo, caminho, atual, corpoForm string, extra ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	cab := map[string]string{"HX-Request": "true"}
	if atual != "" {
		cab["HX-Current-URL"] = hxAtual + atual
	}
	for i := 0; i+1 < len(extra); i += 2 {
		cab[extra[i]] = extra[i+1]
	}
	return f.faz(req{metodo: metodo, caminho: caminho, corpo: corpoForm, cab: cab})
}

var detailsAbertoRe = regexp.MustCompile(`<details[^>]*\sopen[\s>=]`)

func semDetailsAberto(t *testing.T, nome, html string) {
	t.Helper()
	if detailsAbertoRe.MatchString(html) {
		t.Errorf("%s serve <details open> (o corpo da pendência nunca carregaria, spec §2.3 M6)", nome)
	}
}

func TestTrocaDeRotas(t *testing.T) {
	c := semeada(t)
	// / é a Central, aba Todos.
	code, html := c.get("/")
	if code != 200 {
		t.Fatalf("GET / = %d", code)
	}
	contem(t, html, `<h1 class="t-pagina">Ondas abertas</h1>`, `<a href="/" aria-current="page">Todos`, `<a href="/pendencias">Pendências`)
	naoContem(t, html, `id="pend-conteudo"`)
	// /central é 308 para /, com a query.
	for de, para := range map[string]string{"/central": "/", "/central?x=1": "/?x=1"} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d %q, quer 308 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}
	// Os filtros da página antiga passam para /pendencias com a mesma query.
	for de, para := range map[string]string{
		"/?coord=aurora":                    "/pendencias?coord=aurora",
		"/?projeto=nuvem&coord=cais&onda=5": "/pendencias?projeto=nuvem&coord=cais&onda=5",
		"/?onda=abc":                        "/pendencias?onda=abc",
		"/?coord=":                          "/pendencias?coord=",
	} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d %q, quer 308 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}
	// A aba Pendências aponta para /pendencias e está ativa lá.
	_, html = c.get("/pendencias")
	contem(t, html, `<a href="/pendencias" aria-current="page">Pendências`, `<a href="/">Todos`)
	// A situação da Central leva para /pendencias.
	_, html = c.get("/")
	contem(t, html, `<a href="/pendencias"><svg class="ic" aria-hidden="true"><use href="#i-user"/></svg>`)
	// Só GET: POST em / e em /pendencias é 405, /estilo.css não existe.
	for _, p := range []string{"/", "/pendencias", "/central"} {
		if w := c.f.faz(req{metodo: "POST", caminho: p, corpo: "x=1"}); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, quer 405", p, w.Code)
		}
	}
	if w := c.f.faz(req{metodo: "GET", caminho: "/estilo.css"}); w.Code != 404 {
		t.Errorf("/estilo.css = %d", w.Code)
	}
}

func TestPendenciasPaginaEFragmento(t *testing.T) {
	c := semeada(t)
	w := c.f.faz(req{metodo: "GET", caminho: "/pendencias"})
	html := corpo(w)
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	contem(t, html, "<!doctype html>", `id="pend-conteudo"`, `id="lista-esp"`, `id="vazio-esp"`, `id="grupo-n-esp">5<`,
		`class="pend-abas"`, `href="/pendencias" aria-current="page">Atuais</a>`, `href="/pendencias?aba=historico">Histórico</a>`,
		`id="vivo"`, `id="aviso-lista"`, `id="pend-aviso"`, `id="aviso"`, `hx-trigger="toggle once"`, `hx-get="/p/catalogo/405/1/corpo"`, "Idade dos dados")
	naoContem(t, html, `id="lista-resp"`, `id="vazio-resp"`, `id="grupo-n-resp"`, "http-equiv", "<textarea", `name="texto"`, "<blockquote") // o corpo não vai na página: só o espaço do carregamento
	semDetailsAberto(t, "/pendencias", html)
	if temInline(html) {
		t.Error("/pendencias tem script ou estilo inline")
	}

	// Com HX-Request, só o fragmento (sem a barra superior nav.abas).
	w = c.f.hx("GET", "/pendencias?projeto=catalogo", "/pendencias", "")
	frag := corpo(w)
	if w.Code != 200 || !strings.HasPrefix(frag, `<section id="pend-conteudo"`) || strings.Contains(frag, "<html") || strings.Contains(frag, "<body") || strings.Contains(frag, `class="abas"`) {
		t.Fatalf("fragmento: %d\n%s", w.Code, frag[:min(len(frag), 300)])
	}
	if got := w.Header().Get("HX-Push-Url"); got != "/pendencias?projeto=catalogo" {
		t.Errorf("HX-Push-Url = %q", got)
	}
	if w.Header().Get("HX-Replace-Url") != "" {
		t.Errorf("HX-Replace-Url sem normalização: %q", w.Header().Get("HX-Replace-Url"))
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") != cspEsperada {
		t.Errorf("cabeçalhos do fragmento: %v", w.Header())
	}
	semDetailsAberto(t, "fragmento", frag)

	// B3: a restauração do histórico devolve a página inteira, com ou sem HX-Request.
	for nome, cab := range map[string][]string{
		"HX-Request e HX-History-Restore-Request": {"HX-History-Restore-Request", "true"},
		"só HX-History-Restore-Request":           {"HX-History-Restore-Request", "true", "HX-Request", ""},
	} {
		w := c.f.hx("GET", "/pendencias?projeto=catalogo", "/pendencias", "", cab...)
		h := corpo(w)
		if w.Code != 200 || !strings.Contains(h, "<!doctype html>") || !strings.Contains(h, "<nav") || w.Header().Get("HX-Push-Url") != "" {
			t.Errorf("%s: %d, devolveu o fragmento (spec §2.2, B3)", nome, w.Code)
		}
	}
	if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "HX-Request") {
		t.Errorf("Vary = %v", w.Header().Values("Vary"))
	}
}

func TestPendenciasFiltroNormalizaCombinacaoImpossivel(t *testing.T) {
	c := semeada(t)
	// Página inteira: 303 para a URL corrigida (o link velho abre a lista sem o filtro).
	for de, para := range map[string]string{
		"/pendencias?projeto=zeta":                    "/pendencias",
		"/pendencias?projeto=catalogo&coord=bussola":  "/pendencias?projeto=catalogo",
		"/pendencias?coord=aurora&onda=3":             "/pendencias?coord=aurora",
		"/pendencias?onda=abc":                        "/pendencias",
		"/pendencias?onda=99999999999999999999":       "/pendencias",
		"/pendencias?onda=05":                         "/pendencias",
		"/pendencias?projeto=nuvem&coord=cais&onda=1": "/pendencias?coord=cais&projeto=nuvem",
		"/pendencias?projeto=agenda&coord=aurora":     "/pendencias?projeto=agenda",
	} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d %q, quer 303 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}
	// Fragmento: já normalizado, com HX-Replace-Url (sem push).
	w := c.f.hx("GET", "/pendencias?projeto=catalogo&coord=bussola&onda=3", "/pendencias", "")
	if w.Code != 200 || w.Header().Get("HX-Replace-Url") != "/pendencias?projeto=catalogo" || w.Header().Get("HX-Push-Url") != "" {
		t.Errorf("fragmento normalizado: %d %v", w.Code, w.Header())
	}
	if h := corpo(w); strings.Contains(h, `<option value="bussola" selected`) || strings.Contains(h, `<option value="3"`) {
		t.Errorf("o fragmento ainda traz a combinação impossível:\n%s", h)
	}
	// Combinação válida: as opções e os selecionados certos, só as pendências do filtro.
	w = c.f.faz(req{metodo: "GET", caminho: "/pendencias?projeto=nuvem&coord=cais&onda=5"})
	h := corpo(w)
	if w.Code != 200 {
		t.Fatalf("combinação válida = %d", w.Code)
	}
	contem(t, h, `<option value="nuvem" selected>`, `<option value="cais" selected>`, `<option value="5" selected>`, `id="grupo-n-esp">2<`, "pend-nuvem-78-1", "pend-nuvem-78-2")
	naoContem(t, h, `id="grupo-n-resp"`, "pend-catalogo-405-1", "pend-faturamento-513-1")
	// A onda sem pendência continua escolhível e dá a lista vazia com a frase.
	_, h = c.get("/pendencias?projeto=agenda&coord=bussola&onda=4")
	contem(t, h, `<option value="4" selected>`, `id="grupo-n-esp">0<`, `<p id="vazio-esp" class="vazio-linha vazio-caixa">Nenhuma pendência esperando para este filtro.</p>`)
}

func TestCascataOpcoesDoSnapshot(t *testing.T) {
	// O coordenador lista só quem tem onda com US do projeto; a onda, só as desse coordenador com US
	// desse projeto; sem projeto, todos. As opções saem do snapshot, não das pendências.
	snap := snapV(nil,
		ondaV(1, "a", "merge", usV("p", 1, "exec", nil)),
		ondaV(2, "a", "merge", usV("p", 2, "exec", nil), usV("q", 3, "exec", nil)),
		ondaV(3, "b", "merge", usV("q", 4, "exec", nil)),
	)
	snap.Coordenadores = append(snap.Coordenadores, central.CoordSnapshot{Coordenador: central.Coordenador{Nome: "b"}, Ondas: []central.Onda{snap.Coordenadores[0].Ondas[2]}})
	snap.Coordenadores[0].Ondas = snap.Coordenadores[0].Ondas[:2]
	snap.Coordenadores[0].Nome = "a"
	valores := func(os []OpcaoFiltro) string {
		var v []string
		for _, o := range os {
			v = append(v, o.Valor)
		}
		return strings.Join(v, ",")
	}
	casos := []struct {
		f                       FiltroPend
		projetos, coords, ondas string
		norm                    bool
	}{
		{FiltroPend{}, "p,q", "a,b", "1,2,3", false},
		{FiltroPend{Projeto: "p"}, "p,q", "a", "1,2", false},
		{FiltroPend{Projeto: "q"}, "p,q", "a,b", "2,3", false},
		{FiltroPend{Projeto: "q", Coord: "b"}, "p,q", "a,b", "3", false},
		{FiltroPend{Projeto: "p", Coord: "b"}, "p,q", "a", "1,2", true},
		{FiltroPend{Coord: "b"}, "p,q", "a,b", "3", false},
		{FiltroPend{Projeto: "p", Coord: "a", Onda: "3"}, "p,q", "a", "1,2", true},
		{FiltroPend{Projeto: "zeta", Coord: "a", Onda: "1"}, "p,q", "a,b", "1,2,3", true},
		{FiltroPend{Onda: "x"}, "p,q", "a,b", "1,2,3", true},
	}
	for _, k := range casos {
		c := opcoesCascata(snap, k.f, false)
		if valores(c.Projetos) != k.projetos || valores(c.Coords) != k.coords || valores(c.Ondas) != k.ondas || c.Normalizado != k.norm {
			t.Errorf("%+v: projetos %s coords %s ondas %s norm %v; quer %s / %s / %s / %v", k.f, valores(c.Projetos), valores(c.Coords), valores(c.Ondas), c.Normalizado, k.projetos, k.coords, k.ondas, k.norm)
		}
	}
	// Nenhuma combinação impossível: para toda mistura de valores (válidos e lixo), o resultado é
	// uma combinação que existe, e normalizar de novo não muda nada.
	brutos := []string{"", "p", "q", "zeta", "a", "b", "1", "2", "3", "9", "x", "01"}
	for _, p := range brutos {
		for _, co := range brutos {
			for _, o := range brutos {
				r := opcoesCascata(snap, FiltroPend{Projeto: p, Coord: co, Onda: o}, false)
				f := r.Filtro
				if f.Onda != "" && !contemOpcao(r.Ondas, f.Onda) || f.Coord != "" && !contemOpcao(r.Coords, f.Coord) || f.Projeto != "" && !contemOpcao(r.Projetos, f.Projeto) {
					t.Fatalf("%q/%q/%q → %+v não está nas próprias opções", p, co, o, f)
				}
				if f.Onda != "" {
					ok := false
					for _, co2 := range snap.Coordenadores {
						for _, on := range co2.Ondas {
							temP := f.Projeto == ""
							for _, u := range on.US {
								if u.Projeto == f.Projeto {
									temP = true
								}
							}
							if strconvID(on.ID) == f.Onda && (f.Coord == "" || co2.Nome == f.Coord) && temP {
								ok = true
							}
						}
					}
					if !ok {
						t.Fatalf("%q/%q/%q → %+v é uma combinação impossível", p, co, o, f)
					}
				}
				if again := opcoesCascata(snap, f, false); again.Normalizado || again.Filtro != f {
					t.Fatalf("%+v não é ponto fixo: %+v", f, again)
				}
			}
		}
	}
}

func strconvID(id int64) string { return strconv.FormatInt(id, 10) }

func refsPend(projeto string, ref, n int) refs.Pend {
	return refs.Pend{US: refs.US{Projeto: projeto, Ref: ref}, Numero: n}
}

func contemOpcao(os []OpcaoFiltro, v string) bool {
	for _, o := range os {
		if o.Valor == v {
			return true
		}
	}
	return false
}

func TestCorpoDaPendencia(t *testing.T) {
	f := nova(t, true)
	w := f.hx("GET", "/p/orq/15/1/corpo", "/", "")
	html := corpo(w)
	if w.Code != 200 {
		t.Fatalf("status %d\n%s", w.Code, html)
	}
	contem(t, html, `<form class="resposta" method="post" action="/p/orq/15/1/responder" hx-post="/p/orq/15/1/responder" hx-sync="closest #principal:queue all" hx-request='{"timeout":20000}' hx-target="closest .pend" hx-swap="outerHTML">`,
		`<div class="erro" role="alert"></div>`, `name="texto"`, `name="opcao" value="1"`, `name="opcao" value="2"`, "recomendada", "Enviar resposta", `href="/p/orq/15/1"`)
	// O markdown do agente nunca vira HTML: o <script> e o <img onerror> saem escapados.
	naoContem(t, html, "<script", "<img", "javascript:", "<details", "hx-include")
	contem(t, html, "&lt;script&gt;")
	// Na aba Pendências o formulário inclui o #comp (na Central o campo não existe e o htmx reclamaria).
	if h := corpo(f.hx("GET", "/p/orq/15/1/corpo", "/pendencias", "")); !strings.Contains(h, `hx-include="#comp"`) {
		t.Errorf("o formulário da aba Pendências não inclui o #comp:\n%s", h)
	}
	if w.Header().Get("HX-Retarget") != "" || w.Header().Get("HX-Reswap") != "" {
		t.Errorf("o /corpo não pode mandar HX-Retarget nem HX-Reswap: %v", w.Header())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") != cspEsperada {
		t.Errorf("cabeçalhos: %v", w.Header())
	}
	// Sem HX-Request, vai para a página da pendência.
	if w := f.faz(req{metodo: "GET", caminho: "/p/orq/15/1/corpo"}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/p/orq/15/1" {
		t.Errorf("sem HX-Request: %d %q", w.Code, w.Header().Get("Location"))
	}
	// Respondida: mostra a resposta e o botão de trocar; ?trocar=1 devolve o formulário com a atual.
	f.faz(req{metodo: "POST", caminho: "/p/orq/15/1/responder", corpo: form(url.Values{"opcao": {"2"}, "texto": {"porque sim"}})})
	html = corpo(f.hx("GET", "/p/orq/15/1/corpo", "/", ""))
	contem(t, html, "Opção 2", "<b>B</b>", "respondida por ana", "porque sim", `hx-get="/p/orq/15/1/corpo?trocar=1"`, `hx-target="closest .pend-corpo"`, `hx-swap="innerHTML"`, "Trocar a resposta")
	naoContem(t, html, "<form")
	html = corpo(f.hx("GET", "/p/orq/15/1/corpo?trocar=1", "/", ""))
	contem(t, html, "<form", `value="2" checked`, ">porque sim</textarea>", "Sua nova escolha", "Trocando a resposta de ana")
	// Cancelar (US #138) devolve o corpo da resposta sem recarregar: busca o /corpo, sem parâmetros do formulário.
	contem(t, html, `<button type="submit" class="btn btn-primary">Enviar resposta</button><button type="button" class="btn" hx-get="/p/orq/15/1/corpo" hx-params="none" hx-target="closest .pend-corpo" hx-swap="innerHTML">Cancelar</button>`)
	// E o que ele busca é a resposta anterior, sem formulário.
	html = corpo(f.hx("GET", "/p/orq/15/1/corpo", "/", ""))
	contem(t, html, "Opção 2", "porque sim", "Trocar a resposta")
	naoContem(t, html, "<form", "Cancelar")
	// Inexistente: erro no corpo, sem retarget (o <summary> fica).
	for _, p := range []string{"/p/orq/15/9/corpo", "/p/orq/99/1/corpo", "/p/orq/x/1/corpo"} {
		w := f.hx("GET", p, "/", "")
		if w.Code != 404 || w.Header().Get("HX-Retarget") != "" || w.Header().Get("HX-Reswap") != "" || !strings.Contains(corpo(w), `role="alert"`) {
			t.Errorf("GET %s = %d %v", p, w.Code, w.Header())
		}
	}
	// Resolvida: sem formulário.
	if _, err := f.st.ResolverPendencia(t.Context(), &f.co, refsPend("orq", 15, 1), "feito"); err != nil {
		t.Fatal(err)
	}
	html = corpo(f.hx("GET", "/p/orq/15/1/corpo", "/", ""))
	naoContem(t, html, "<form")
	contem(t, html, "Resolvida")
}

func TestPostComHXRequestNaUS(t *testing.T) {
	c := semeada(t)
	_, antes := c.get("/")
	n0 := strings.Count(antes, `id="aba-n-pendencias"`)
	if n0 != 1 {
		t.Fatalf("aba Pendências: %d", n0)
	}
	w := c.f.hx("POST", "/p/catalogo/405/1/responder", "/", form(url.Values{"opcao": {"1"}, "texto": {"autorizado"}}))
	html := corpo(w)
	if w.Code != 200 {
		t.Fatalf("status %d\n%s", w.Code, html)
	}
	// O item respondido e fechado é a resposta principal.
	contem(t, html, `<details class="pend pend-ok pend-nova" id="pend-catalogo-405-1"`, "respondida", `hx-get="/p/catalogo/405/1/corpo"`)
	semDetailsAberto(t, "resposta", html)
	// As contagens vão por oob com id estável: a aba, a linha de situação, a barra da onda e a da US.
	contem(t, html, `id="aba-n-pendencias"`, `id="situacao"`, `id="onda-1-barra"`, `id="us-catalogo-405-barra"`, `id="aviso"`, "Resposta enviada: TG-405#P1. O coordenador é avisado.")
	if strings.Count(html, `hx-swap-oob="true"`) != 5 {
		t.Errorf("oob true = %d, quer 5 (aba, situação, onda, US, aviso)", strings.Count(html, `hx-swap-oob="true"`))
	}
	naoContem(t, html, "afterbegin", `id="lista-resp"`, `id="vivo"`)
	// A contagem da aba desceu de 5 para 4.
	if m := regexp.MustCompile(`id="aba-n-pendencias"[^>]*>(\d+)<`).FindStringSubmatch(html); m == nil || m[1] != "4" {
		t.Errorf("contagem da aba = %v, quer 3", m)
	}
	// A resposta foi gravada pelo mesmo contrato: texto, autor local (TCP) e o evento.
	p, err := c.st.VerPendencia(c.ctx, nil, refsPend("catalogo", 405, 1))
	if err != nil || p.Estado != central.EstadoRespondida || derefStr(p.Resposta) != "autorizado" || derefStr(p.RespondidaPor) != "ana" {
		t.Fatalf("pendência = %+v %v", p, err)
	}
	// Trocar a resposta: o item no lugar; as contagens são as do servidor e não mudam.
	w = c.f.hx("POST", "/p/catalogo/405/1/responder", "/", form(url.Values{"opcao": {"1"}, "texto": {"autorizado de novo"}}))
	html = corpo(w)
	contem(t, html, `id="pend-catalogo-405-1"`, "Resposta trocada: TG-405#P1")
	if m := regexp.MustCompile(`id="aba-n-pendencias"[^>]*>(\d+)<`).FindStringSubmatch(html); m == nil || m[1] != "4" {
		t.Errorf("a troca mudou a contagem da aba: %v", m)
	}
}

func TestPostComHXRequestNaAbaPendencias(t *testing.T) {
	c := semeada(t)
	// Filtro numa onda com uma só pendência esperando: depois da resposta o grupo fica vazio.
	atual := "/pendencias?onda=3"
	w := c.f.hx("POST", "/p/faturamento/513/1/responder", atual, form(url.Values{"texto": {"sim"}}))
	html := corpo(w)
	if w.Code != 200 {
		t.Fatalf("status %d\n%s", w.Code, html)
	}
	// A resposta principal é vazia (o outerHTML remove o item de cima): tudo é oob.
	principal := html
	for _, re := range []string{
		`<span [^>]*hx-swap-oob="true">[^<]*</span>`,
		`<p id="vazio-[a-z]+"[^>]*hx-swap-oob="true">[^<]*</p>`,
		`<div id="[a-z]+"[^>]*hx-swap-oob="true"[^>]*>[^<]*</div>`,
		`<input type="hidden" id="comp"[^>]*>`,
	} {
		principal = regexp.MustCompile(re).ReplaceAllString(principal, "")
	}
	if strings.TrimSpace(principal) != "" {
		t.Errorf("a resposta principal não é vazia:\n%s", principal)
	}
	// Na aba Atuais, o item sai da lista (principal vazia) e não há #lista-resp.
	naoContem(t, html, `afterbegin:#lista-resp`, `id="grupo-n-resp"`)
	contem(t, html, `id="grupo-n-esp" hx-swap-oob="true">0<`, `id="aba-n-pendencias"`)
	if m := regexp.MustCompile(`<p id="vazio-esp"[^>]*>`).FindString(html); m == "" || strings.Contains(m, "hidden") {
		t.Errorf("o grupo esperando ficou vazio e a frase não aparece: %q", m)
	}
	// A página passa a ter a composição dela sem o item respondido (#comp, oob), e o ciclo seguinte
	// não avisa lista mudada.
	novo := queryDaPagina(t, c, "/pendencias?onda=3")
	m := compRe.FindStringSubmatch(html)
	if m == nil || html2(novo.Get("comp")) != m[1] {
		t.Errorf("o #comp da resposta (%v) não é a composição de agora (%s)", m, novo.Get("comp"))
	}
	naoContem(t, html, `id="vivo"`)
	if _, h, _ := c.vivo(novo, atual); strings.Contains(h, "A lista mudou") {
		t.Errorf("o ciclo seguinte à resposta avisa lista mudada:\n%s", h)
	}
	// Na aba Histórico, trocar a resposta fica no lugar (Principal: true) com estado respondida.
	atualHist := "/pendencias?aba=historico&onda=3"
	qHist := queryDaPagina(t, c, atualHist)
	w = c.f.hx("POST", "/p/faturamento/513/1/responder", atualHist, form(url.Values{"texto": {"sim, de novo"}, "comp": {qHist.Get("comp")}}))
	html = corpo(w)
	contem(t, html, `id="pend-faturamento-513-1"`, `data-estado="respondida"`, "Resposta trocada")
	naoContem(t, html, "afterbegin", "grupo-n-")
	// /vivo na aba Histórico após o POST mantém Igual (sem aviso falso).
	mHist := compRe.FindStringSubmatch(html)
	if mHist == nil {
		t.Fatalf("POST no Histórico sem #comp: %s", html)
	}
	qHist.Set("comp", stdhtml.UnescapeString(mHist[1]))
	if _, h, _ := c.vivo(qHist, atualHist); strings.Contains(h, "A lista mudou") {
		t.Errorf("o ciclo seguinte no Histórico avisa lista mudada:\n%s", h)
	}
}

// S1: o POST aplica só a mudança dele à composição que a página mandou; pendência que chegou depois
// da carga continua diferente e o /vivo avisa.
func TestPostPublicaSoAComposicaoDaPagina(t *testing.T) {
	c := semeada(t)
	atual := "/pendencias?projeto=nuvem"
	pagina := queryDaPagina(t, c, atual) // a página de antes de a P3 chegar
	_, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{US: refsUS("nuvem", 78), Tipo: "duvida", Titulo: "chegou depois", Autor: "w", Detalhe: "d", Slug: "p3", Hash: "p3"})
	c.ok(err)
	w := c.f.hx("POST", "/p/nuvem/78/1/responder", atual, form(url.Values{"opcao": {"1"}, "comp": {pagina.Get("comp")}}))
	html := corpo(w)
	m := compRe.FindStringSubmatch(html)
	if w.Code != 200 || m == nil {
		t.Fatalf("POST = %d\n%s", w.Code, html)
	}
	if strings.Contains(m[1], "pend-nuvem-78-3") {
		t.Fatalf("o #comp publicou a pendência que a página nunca recebeu: %s", m[1])
	}
	contem(t, html, `id="grupo-n-esp" hx-swap-oob="true">1<`)
	naoContem(t, html, `afterbegin:#lista-resp`, `grupo-n-resp`)
	// O ciclo seguinte, com a composição que o POST deixou, avisa.
	q := pagina
	q.Set("comp", stdhtml.UnescapeString(m[1]))
	_, h, _ := c.vivo(q, atual)
	contem(t, h, "A lista mudou")
	naoContem(t, h, "grupo-n-")
	// Na aba Histórico, responder um item atualiza o estado no lugar e na composição.
	atualHist := "/pendencias?aba=historico&onda=3"
	oldHist := queryDaPagina(t, c, atualHist)
	w = c.f.hx("POST", "/p/faturamento/513/1/responder", atualHist, form(url.Values{"texto": {"via historico"}, "comp": {oldHist.Get("comp")}}))
	h = corpo(w)
	contem(t, h, `id="pend-faturamento-513-1"`, `data-estado="respondida"`, `pend-faturamento-513-1:respondida`)
	naoContem(t, h, "afterbegin", "grupo-n-")
	// Composição inválida é ignorada, sem erro.
	w = c.f.hx("POST", "/p/faturamento/513/1/responder", "/pendencias?onda=3", form(url.Values{"texto": {"x"}, "comp": {"<script>"}}))
	if w.Code != 200 {
		t.Errorf("comp inválida: %d", w.Code)
	}
}

// html2 escapa um trecho como o html/template o escreve num atributo.
func html2(s string) string { return strings.ReplaceAll(s, `"`, "&#34;") }

func TestErrosDeFragmentoVaoParaODentroDoFormulario(t *testing.T) {
	f := nova(t, true)
	casos := map[string]struct {
		corpo, ct string
		quer      int
	}{
		"413 corpo":  {form(url.Values{"opcao": {"1"}, "texto": {strings.Repeat("a", 17<<10)}}), "", http.StatusRequestEntityTooLarge},
		"413 texto":  {form(url.Values{"opcao": {"1"}, "texto": {strings.Repeat("a", 8<<10+1)}}), "", http.StatusRequestEntityTooLarge},
		"415":        {`{"opcao":1}`, "application/json", http.StatusUnsupportedMediaType},
		"400 opção":  {form(url.Values{"opcao": {"9"}}), "", http.StatusBadRequest},
		"400 vazio":  {"", "", http.StatusBadRequest},
		"400 número": {form(url.Values{"opcao": {"x"}}), "", http.StatusBadRequest},
	}
	for nome, k := range casos {
		cab := []string{}
		if k.ct != "" {
			cab = append(cab, "Content-Type", k.ct)
		}
		w := f.hx("POST", "/p/orq/15/1/responder", "/", k.corpo, cab...)
		html := corpo(w)
		if w.Code != k.quer {
			t.Errorf("%s: status %d, quer %d", nome, w.Code, k.quer)
		}
		// Os dois cabeçalhos juntos: só o retarget faria o outerHTML apagar o espaço reservado.
		if w.Header().Get("HX-Retarget") != "find .erro" || w.Header().Get("HX-Reswap") != "innerHTML" {
			t.Errorf("%s: HX-Retarget %q HX-Reswap %q", nome, w.Header().Get("HX-Retarget"), w.Header().Get("HX-Reswap"))
		}
		if !strings.HasPrefix(html, "<p>") || strings.Contains(html, "<html") {
			t.Errorf("%s: o corpo do erro não é só o <p>: %s", nome, html)
		}
	}
	// 409: já resolvida.
	if _, err := f.st.ResolverPendencia(t.Context(), &f.co, refsPend("orq", 15, 1), "feito"); err != nil {
		t.Fatal(err)
	}
	w := f.hx("POST", "/p/orq/15/1/responder", "/", form(url.Values{"opcao": {"1"}}))
	if w.Code != http.StatusConflict || w.Header().Get("HX-Retarget") != "find .erro" || w.Header().Get("HX-Reswap") != "innerHTML" {
		t.Errorf("409: %d %v", w.Code, w.Header())
	}
	// 404 de pendência que não existe: também dentro do formulário.
	w = f.hx("POST", "/p/orq/15/9/responder", "/", form(url.Values{"opcao": {"1"}}))
	if w.Code != http.StatusNotFound || w.Header().Get("HX-Retarget") != "find .erro" {
		t.Errorf("404: %d %v", w.Code, w.Header())
	}
	// Sem HX-Request o erro continua sendo a página de erro (sem os cabeçalhos).
	w = f.faz(req{metodo: "POST", caminho: "/p/orq/15/1/responder", corpo: form(url.Values{"opcao": {"1"}})})
	if w.Code != http.StatusConflict || w.Header().Get("HX-Retarget") != "" || !strings.Contains(corpo(w), "<!doctype html>") {
		t.Errorf("409 sem HX: %d %v", w.Code, w.Header())
	}
}

func TestSemSessaoNaoLeNemGravaPendencia(t *testing.T) {
	f := nova(t, true)
	sem := "Cookie"
	for _, c := range []struct{ m, p, corpo string }{
		{"POST", "/p/orq/15/1/responder", form(url.Values{"opcao": {"1"}})},
		{"GET", "/p/orq/15/1/corpo", ""},
		{"GET", "/pendencias", ""},
		{"GET", "/vivo", ""},
	} {
		for _, hx := range []bool{false, true} {
			cab := map[string]string{sem: ""}
			if hx {
				cab["HX-Request"] = "true"
			}
			w := f.faz(req{metodo: c.m, caminho: c.p, corpo: c.corpo, cab: cab})
			quer := http.StatusSeeOther
			if hx {
				quer = http.StatusUnauthorized
			}
			if w.Code != quer {
				t.Errorf("%s %s (hx=%v) sem sessão = %d, quer %d", c.m, c.p, hx, w.Code, quer)
			}
		}
	}
	if f.pend().Estado != central.EstadoAberta {
		t.Fatal("gravou sem usuário")
	}
	// Com HX-Request, o 401 do POST também vai para dentro do formulário.
	w := f.faz(req{metodo: "POST", caminho: "/p/orq/15/1/responder", corpo: "x=1", cab: map[string]string{sem: "", "HX-Request": "true"}})
	if w.Header().Get("HX-Retarget") != "find .erro" {
		t.Errorf("401 do POST por htmx: %v", w.Header())
	}
}

func TestVivoDaAbaPendencias(t *testing.T) {
	c := semeada(t)
	q := queryDaPagina(t, c, "/pendencias")
	if q.Get("g") == "" || q.Get("v") == "" || q.Get("a") == "" {
		t.Fatalf("hx-vals da aba Pendências: %v", q)
	}
	code, html, h := c.vivo(q, "/pendencias")
	if code != 200 || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("vivo = %d %v", code, h)
	}
	contem(t, html, `id="fontes"`, `id="aba-n-pendencias"`, `id="grupo-n-esp"`)
	naoContem(t, html, `id="grupo-n-resp"`, `id="aba-n-ondas"`)
	// Nunca toca o corpo aberto nem o texto digitado, nem a lista.
	naoContem(t, html, "<form", "<textarea", "<input", "<select", "pend-corpo", "<details", "<body", "<main", `id="vivo"`, `id="situacao"`, `id="lista-`, "A lista mudou")
	// Lista igual: limpa o aviso que um ciclo anterior deixou (M1, story 28).
	contem(t, html, `<div id="aviso-lista" class="aviso-lista" role="status" hx-swap-oob="true"></div>`)
	// Lista diferente da da página: não mexe nos grupos e avisa.
	q.Set("v", "0000")
	_, html, _ = c.vivo(q, "/pendencias")
	contem(t, html, `id="aviso-lista"`, "A lista mudou", `id="fontes"`, `id="aba-n-pendencias"`)
	naoContem(t, html, "grupo-n-")
	// Pendência nova muda o hash.
	antes := queryDaPagina(t, c, "/pendencias").Get("comp")
	_, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{US: refsUS("agenda", 221), Tipo: "duvida", Titulo: "nova", Autor: "w", Detalhe: "d", Slug: "n", Hash: "n"})
	c.ok(err)
	if depois := queryDaPagina(t, c, "/pendencias").Get("comp"); depois == antes {
		t.Error("pendência nova não muda a composição da aba Pendências")
	}
	// O filtro entra no hash: a mesma lista, filtrada, tem outro hash; e o /vivo lê o filtro do HX-Current-URL.
	filtrado := queryDaPagina(t, c, "/pendencias?projeto=nuvem")
	_, html, _ = c.vivo(filtrado, "/pendencias?projeto=nuvem")
	naoContem(t, html, "A lista mudou")
	_, html, _ = c.vivo(filtrado, "/pendencias")
	contem(t, html, "A lista mudou")
}

func TestPendenciaNoLugarEscapaHTMLHostil(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
	_ = co
	payload := `<img src=x onerror=alert(1)>"'&`
	_, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{US: refsUS("proj", 7), Tipo: "duvida", Titulo: payload, Autor: "w", Detalhe: payload, Slug: "s", Hash: "h"})
	c.ok(err)
	for _, p := range []string{"/", "/pendencias", "/projeto/proj"} {
		_, h := c.get(p)
		if strings.Contains(h, "<img src=x") || !strings.Contains(h, "&lt;img src=x") {
			t.Errorf("%s: título hostil sem escape", p)
		}
		semDetailsAberto(t, p, h)
	}
	h := corpo(c.f.hx("GET", "/p/proj/7/1/corpo", "/", ""))
	if strings.Contains(h, "<img src=x") {
		t.Errorf("corpo: detalhe hostil sem escape:\n%s", h)
	}
}

func TestLogDasRotasNovas(t *testing.T) {
	f := nova(t, true)
	f.hx("GET", "/p/orq/15/1/corpo", "/", "")
	f.hx("GET", "/pendencias?projeto=segredo", "/", "")
	f.hx("GET", "/vivo?v=1", "/", "")
	f.hx("POST", "/p/orq/15/1/responder", "/", form(url.Values{"opcao": {"1"}, "texto": {"MINHA-SENHA"}}))
	f.faz(req{metodo: "GET", caminho: "/central"})
	want := []string{
		"web /p/{projeto}/{ref}/{n}/corpo 200",
		"web /pendencias 200",
		"web /vivo 200",
		"web /p/{projeto}/{ref}/{n}/responder 200",
		"web /central 308",
	}
	if len(f.log) != len(want) {
		t.Fatalf("log = %v", f.log)
	}
	for i, l := range f.log {
		if l != want[i] {
			t.Errorf("log[%d] = %q, quer %q", i, l, want[i])
		}
	}
}

func TestPendenciasContextoListaDetalhesEOOB(t *testing.T) {
	c := vazia(t, false)
	// Duas máquinas para o usuário logado (ana): uma online e outra offline.
	on := naMaquina(c, "ana", "desk-ana", "catalogo", 410, true)
	off := naMaquina(c, "ana", "note-ana", "nuvem", 82, false)
	_, err := c.st.RegistrarPendencia(on.ctx, central.NovaPendencia{
		US: on.u, Tipo: "duvida", Titulo: "Qual estratégia de cache?", Autor: "worker", Detalhe: "## Contexto\nDetalhe.", Slug: "cache", Hash: "h1",
	})
	c.ok(err)
	_, err = c.st.RegistrarPendencia(off.ctx, central.NovaPendencia{
		US: off.u, Tipo: "autorizacao", Titulo: "Subir migração?", Autor: "worker", Detalhe: "## Contexto\nDetalhe.", Slug: "mig", Hash: "h2",
	})
	c.ok(err)

	idOn := strconv.FormatInt(on.onda.ID, 10)
	idOff := strconv.FormatInt(off.onda.ID, 10)

	// 1. Lista /pendencias exibe projeto, #ID da onda (linkável) e máquina (marcador compacto). O dono
	// não aparece: todas as pendências são de quem está logado (US #137).
	code, html := c.get("/pendencias")
	if code != 200 {
		t.Fatalf("GET /pendencias = %d", code)
	}
	contem(t, html,
		`class="pend-sum pend-sum-ctx"`,
		`class="pend-ctx"`,
		`<span class="proj"><i class="tom tom-`, `catalogo</span>`,
		`<a class="pend-onda" href="/onda/`+idOn+`" title="Onda em desk-ana">#`+idOn+`</a>`,
		`<span class="maq-marca" title="máquina onde a onda executa: online">`, `desk-ana</span>`,
		`nuvem</span>`,
		`<a class="pend-onda" href="/onda/`+idOff+`" title="Onda em note-ana">#`+idOff+`</a>`,
		`note-ana · offline</span>`,
	)
	naoContem(t, html, "selo-dono", "selo-maquina")

	// 2. Card expandido (/p/<proj>/<ref>/<n>/corpo) exibe projeto, US (TG-<ref>), #ID + título da onda, dono e máquina.
	w := c.f.hx("GET", "/p/catalogo/410/1/corpo", "/pendencias", "")
	if w.Code != 200 {
		t.Fatalf("GET corpo = %d", w.Code)
	}
	contem(t, corpo(w),
		`class="pend-corpo-meta"`,
		`catalogo</span>`,
		`<span class="pend-meta-us">TG-410</span>`,
		`<a class="pend-onda" href="/onda/`+idOn+`">#`+idOn+` · Onda em desk-ana</a>`,
		`desk-ana · online`,
	)
	naoContem(t, corpo(w), "selo-dono")

	// 3. Página de detalhes (/p/<proj>/<ref>/<n>) exibe projeto, US (TG-<ref>), #ID + título da onda, dono e máquina.
	code, det := c.get("/p/nuvem/82/1")
	if code != 200 {
		t.Fatalf("GET detalhe = %d", code)
	}
	contem(t, det,
		`class="p-meta p-meta-dl"`,
		`<dt>Projeto</dt><dd><span class="proj">`, `nuvem</span>`,
		`<dt>US</dt><dd>`, `TG-82`,
		`<dt>Onda</dt><dd><a class="pend-onda" href="/onda/`+idOff+`">#`+idOff+` · Onda em note-ana</a></dd>`,
		`<dt>Máquina</dt><dd>`, `note-ana · offline`,
	)
	naoContem(t, det, "<dt>Usuário</dt>", "selo-dono")

	// 4. Resposta via POST com HX-Request em /pendencias (Atuais) remove o item da lista e atualiza contador/comp.
	q := queryDaPagina(t, c, "/pendencias")
	w = c.f.hx("POST", "/p/catalogo/410/1/responder", "/pendencias", form(url.Values{"texto": {"ok"}, "comp": {q.Get("comp")}}))
	if w.Code != 200 {
		t.Fatalf("POST responder = %d", w.Code)
	}
	contem(t, corpo(w),
		`id="grupo-n-esp" hx-swap-oob="true">1<`,
		`id="aba-n-pendencias"`,
	)
	naoContem(t, corpo(w), `afterbegin:#lista-resp`, `id="grupo-n-resp"`, "selo-dono")

	// 5. /vivo na aba /pendencias mantém a lista sem aviso quando composição bate.
	q2 := queryDaPagina(t, c, "/pendencias")
	code, vivoHTML, _ := c.vivo(q2, "/pendencias")
	if code != 200 {
		t.Fatalf("GET /vivo = %d", code)
	}
	naoContem(t, vivoHTML, "A lista mudou", `id="grupo-n-resp"`)
	contem(t, vivoHTML, `id="grupo-n-esp" hx-swap-oob="true">1<`)
}

type fonteEspia struct {
	Fonte
	t                   *testing.T
	snapAbertas         int
	snapWebAbertas      int
	paginaPendChamadas  int
	detalhePendChamadas int
	verOndaChamadas     int
	falharSnapshot      bool
	falharPendenciasWeb bool
}

func (f *fonteEspia) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	if incluirEncerradas {
		f.t.Errorf("Snapshot(ctx, true) não deve ser chamado nas rotas de pendências")
	}
	f.snapAbertas++
	if f.falharSnapshot {
		return central.Snapshot{}, errors.New("falha simulada no snapshot")
	}
	return f.Fonte.Snapshot(ctx, incluirEncerradas)
}

func (f *fonteEspia) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error) {
	if incluirEncerradas {
		f.t.Errorf("SnapshotWeb(ctx, true) não deve ser chamado nas rotas de pendências")
	}
	f.snapWebAbertas++
	if f.falharSnapshot {
		return central.SnapshotWeb{}, errors.New("falha simulada no snapshot web")
	}
	return f.Fonte.SnapshotWeb(ctx, incluirEncerradas)
}

func (f *fonteEspia) PaginaPendenciasWeb(ctx context.Context, fl central.FiltroPendenciasWeb) (central.PaginaPendenciasWeb, error) {
	f.paginaPendChamadas++
	if f.falharPendenciasWeb {
		return central.PaginaPendenciasWeb{}, errors.New("falha simulada em PaginaPendenciasWeb")
	}
	return f.Fonte.PaginaPendenciasWeb(ctx, fl)
}

func (f *fonteEspia) DetalhePendenciaWeb(ctx context.Context, p refs.Pend) (central.DetalhePendenciaWeb, error) {
	f.detalhePendChamadas++
	return f.Fonte.DetalhePendenciaWeb(ctx, p)
}

func (f *fonteEspia) VerOnda(ctx context.Context, id int64) (central.Onda, error) {
	f.verOndaChamadas++
	return f.Fonte.VerOnda(ctx, id)
}

func TestPendenciaEmOndaEncerradaSemSnapshotCompleto(t *testing.T) {
	c := vazia(t, false)
	enc := naMaquina(c, "ana", "desk-enc", "faturamento", 99, true)
	_, err := c.st.RegistrarPendencia(enc.ctx, central.NovaPendencia{
		US: enc.u, Tipo: "duvida", Titulo: "Primeira pergunta", Autor: "worker", Detalhe: "## Contexto\nDetalhe 1.", Slug: "p1", Hash: "h1",
	})
	c.ok(err)
	_, err = c.st.RegistrarPendencia(enc.ctx, central.NovaPendencia{
		US: enc.u, Tipo: "autorizacao", Titulo: "Segunda pergunta", Autor: "worker", Detalhe: "## Contexto\nDetalhe 2.", Slug: "p2", Hash: "h2",
	})
	c.ok(err)
	_, err = c.st.EncerrarOnda(enc.ctx, "", enc.onda.ID)
	c.ok(err)

	espia := &fonteEspia{Fonte: c.st, t: t}
	c.f.srv.Leitura = espia
	idEnc := strconv.FormatInt(enc.onda.ID, 10)

	// 1. /pendencias usa PaginaPendenciasWeb (sem Snapshot nem VerOnda por onda encerrada).
	code, html := c.get("/pendencias")
	if code != 200 {
		t.Fatalf("GET /pendencias = %d", code)
	}
	contem(t, html,
		`faturamento</span>`,
		`<a class="pend-onda" href="/onda/`+idEnc+`" title="Onda em desk-enc">#`+idEnc+`</a>`,
		`desk-enc</span>`,
	)
	naoContem(t, html, "selo-dono")
	if espia.paginaPendChamadas != 1 || espia.snapAbertas != 0 || espia.snapWebAbertas != 0 || espia.verOndaChamadas != 0 {
		t.Errorf("GET /pendencias: paginaPend=%d snap=%d snapWeb=%d verOnda=%d, quer 1/0/0/0",
			espia.paginaPendChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.verOndaChamadas)
	}

	// 2. /p/<proj>/<ref>/<n>/corpo usa DetalhePendenciaWeb sem Snapshot nem VerOnda.
	espia.verOndaChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.paginaPendChamadas, espia.detalhePendChamadas = 0, 0, 0, 0, 0
	w := c.f.hx("GET", "/p/faturamento/99/1/corpo", "/pendencias", "")
	if w.Code != 200 {
		t.Fatalf("GET corpo = %d", w.Code)
	}
	contem(t, corpo(w),
		`faturamento</span>`,
		`<span class="pend-meta-us">TG-99</span>`,
		`<a class="pend-onda" href="/onda/`+idEnc+`">#`+idEnc+` · Onda em desk-enc</a>`,
		`desk-enc · online`,
	)
	naoContem(t, corpo(w), "selo-dono")
	if espia.detalhePendChamadas != 1 || espia.snapAbertas != 0 || espia.verOndaChamadas != 0 {
		t.Errorf("GET corpo: detalhePend=%d snap=%d verOnda=%d, quer 1/0/0",
			espia.detalhePendChamadas, espia.snapAbertas, espia.verOndaChamadas)
	}

	// 3. /p/<proj>/<ref>/<n> usa DetalhePendenciaWeb + ResumoCabecalhoWeb (sem Snapshot(false) nem VerOnda).
	espia.verOndaChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.paginaPendChamadas, espia.detalhePendChamadas = 0, 0, 0, 0, 0
	code, det := c.get("/p/faturamento/99/1")
	if code != 200 {
		t.Fatalf("GET detalhe = %d", code)
	}
	contem(t, det,
		`faturamento</span>`,
		`TG-99`,
		`<dt>Onda</dt><dd><a class="pend-onda" href="/onda/`+idEnc+`">#`+idEnc+` · Onda em desk-enc</a></dd>`,
		`<dt>Máquina</dt><dd>`, `desk-enc · online`,
	)
	naoContem(t, det, "<dt>Usuário</dt>", "selo-dono")
	if espia.snapAbertas != 0 {
		t.Errorf("GET detalhe chamou Snapshot(false) %d vezes, quer 0", espia.snapAbertas)
	}
	if espia.verOndaChamadas != 0 {
		t.Errorf("GET detalhe chamou VerOnda %d vezes, quer 0", espia.verOndaChamadas)
	}

	// 4. POST /p/.../responder com HX-Request em /pendencias usa PaginaPendenciasWeb sem SnapshotWeb nem VerOnda.
	q := queryDaPagina(t, c, "/pendencias")
	espia.verOndaChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.paginaPendChamadas = 0, 0, 0, 0
	w = c.f.hx("POST", "/p/faturamento/99/1/responder", "/pendencias", form(url.Values{"texto": {"ok"}, "comp": {q.Get("comp")}}))
	if w.Code != 200 {
		t.Fatalf("POST responder = %d", w.Code)
	}
	contem(t, corpo(w),
		`id="grupo-n-esp" hx-swap-oob="true">1<`,
		`id="aba-n-pendencias"`,
	)
	naoContem(t, corpo(w), `afterbegin:#lista-resp`, "selo-dono")
	if espia.paginaPendChamadas != 1 || espia.snapWebAbertas != 0 || espia.verOndaChamadas != 0 {
		t.Errorf("POST responder: paginaPend=%d snapWeb=%d verOnda=%d, quer 1/0/0",
			espia.paginaPendChamadas, espia.snapWebAbertas, espia.verOndaChamadas)
	}

	// 5. /vivo em /pendencias usa PaginaPendenciasWeb sem SnapshotWeb nem VerOnda.
	q = queryDaPagina(t, c, "/pendencias")
	espia.verOndaChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.paginaPendChamadas = 0, 0, 0, 0
	code, vivoHTML, _ := c.vivo(q, "/pendencias")
	if code != 200 {
		t.Fatalf("GET /vivo = %d", code)
	}
	naoContem(t, vivoHTML, "A lista mudou")
	if espia.paginaPendChamadas != 1 || espia.snapAbertas != 0 || espia.snapWebAbertas != 0 || espia.verOndaChamadas != 0 {
		t.Errorf("GET /vivo em /pendencias: paginaPend=%d snap=%d snapWeb=%d verOnda=%d, quer 1/0/0/0",
			espia.paginaPendChamadas, espia.snapAbertas, espia.snapWebAbertas, espia.verOndaChamadas)
	}

	// 6. Falha em PaginaPendenciasWeb pós-POST em /pendencias?aba=historico ainda degrada preservando projeto e #ID.
	espia.falharPendenciasWeb = true
	w = c.f.hx("POST", "/p/faturamento/99/2/responder", "/pendencias?aba=historico", form(url.Values{"opcao": {"1"}, "texto": {"ok 2"}}))
	if w.Code != 200 {
		t.Fatalf("POST responder com falha de PaginaPendenciasWeb = %d: %s", w.Code, corpo(w))
	}
	contem(t, corpo(w),
		`class="pend-sum pend-sum-ctx"`,
		`faturamento</span>`,
		`<a class="pend-onda" href="/onda/`+idEnc+`" title="Onda em desk-enc">#`+idEnc+`</a>`,
		`desk-enc</span>`,
	)
	naoContem(t, corpo(w), "selo-dono")
}

// TestPendenciasAbasAtuaisHistoricoFiltrosEPaginacao cobre R1–R9 da US #182 no handler HTTP.
func TestPendenciasAbasAtuaisHistoricoFiltrosEPaginacao(t *testing.T) {
	c := semeada(t)

	// R1/R2: aba=atuais e pagina=1 normalizam para URL canônica sem esses parâmetros.
	for de, para := range map[string]string{
		"/pendencias?aba=atuais":                  "/pendencias",
		"/pendencias?aba=invalida":                "/pendencias",
		"/pendencias?pagina=1":                    "/pendencias",
		"/pendencias?pagina=0":                    "/pendencias",
		"/pendencias?aba=historico&usuario=ana":   "/pendencias?aba=historico",
		"/pendencias?aba=historico&coord=aurora":  "/pendencias?aba=historico",
		"/pendencias?aba=historico&onda=abc":      "/pendencias?aba=historico",
		"/pendencias?aba=historico&onda=1e3":      "/pendencias?aba=historico",
		"/pendencias?aba=historico&onda=-5":       "/pendencias?aba=historico",
		"/pendencias?aba=historico&onda=12.5":     "/pendencias?aba=historico",
		"/pendencias?aba=historico&onda=0":        "/pendencias?aba=historico",
		"/pendencias?aba=historico&projeto=inval": "/pendencias?aba=historico",
	} {
		w := c.f.faz(req{metodo: "GET", caminho: de})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != para {
			t.Errorf("GET %s = %d loc=%q, quer 303 %q", de, w.Code, w.Header().Get("Location"), para)
		}
	}

	// R3/R5: Aba Histórico exibe filtros exclusivos Projeto + Onda (sem step, com botão Filtrar), sem Coordenador nem Usuário.
	code, hist := c.get("/pendencias?aba=historico")
	if code != 200 {
		t.Fatalf("GET /pendencias?aba=historico = %d", code)
	}
	contem(t, hist,
		`href="/pendencias?aba=historico" aria-current="page">Histórico</a>`,
		`<input type="hidden" name="aba" value="historico">`,
		`id="f-projeto"`,
		`id="f-onda" name="onda" type="number" inputmode="numeric" min="1"`,
		`<button type="submit" class="btn">Filtrar</button>`,
		`id="lista-hist"`,
	)
	naoContem(t, hist, `id="f-coord"`, `id="f-usuario"`, `step="`)

	// R5: HTMX com onda inválida normaliza via HX-Replace-Url mantendo aba=historico.
	w := c.f.hx("GET", "/pendencias?aba=historico&onda=1e3", "/pendencias?aba=historico", "")
	if w.Code != 200 || w.Header().Get("HX-Replace-Url") != "/pendencias?aba=historico" {
		t.Errorf("HTMX onda inválida = %d replace=%q", w.Code, w.Header().Get("HX-Replace-Url"))
	}
	// R5: filtro por onda numérica válida + projeto combina e preserva aba=historico.
	w = c.f.hx("GET", "/pendencias?aba=historico&projeto=nuvem&onda=5", "/pendencias?aba=historico", "")
	if w.Code != 200 || w.Header().Get("HX-Push-Url") != "/pendencias?aba=historico&onda=5&projeto=nuvem" {
		t.Errorf("HTMX onda válida = %d push=%q", w.Code, w.Header().Get("HX-Push-Url"))
	}
	contem(t, corpo(w), "pend-nuvem-78-1", "pend-nuvem-78-2")
	naoContem(t, corpo(w), "pend-catalogo-405-1")

	// R8: /onda/1?origem=ondas marca Ondas como aria-current="page" na barra superior.
	code, ondaHTML := c.get("/onda/1?origem=ondas")
	if code != 200 {
		t.Fatalf("GET /onda/1?origem=ondas = %d", code)
	}
	navAbas, _, _ := strings.Cut(ondaHTML, `</nav>`)
	contem(t, navAbas, `<a href="/ondas" aria-current="page">Ondas</a>`)
	if n := strings.Count(navAbas, `aria-current="page"`); n != 1 {
		t.Errorf("nav.abas em /onda/1?origem=ondas: aria-current ×%d, quer 1", n)
	}
}
