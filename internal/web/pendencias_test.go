package web

import (
	"context"
	"errors"
	"fmt"
	stdhtml "html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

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
	// Na aba Atuais (redesenho A1), a resposta principal é vazia e o servidor devolve a seção única
	// #pend-atuais-sec por OOB outerHTML (contagem, lista, estado vazio e paginador) mais #comp, #aba-n-pendencias e #aviso.
	if !strings.HasPrefix(strings.TrimSpace(html), `<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`) {
		t.Errorf("resposta em Atuais não começa pela seção OOB #pend-atuais-sec:\n%s", html)
	}
	naoContem(t, html, `afterbegin:#lista-resp`, `id="grupo-n-resp"`, `<details class="pend`)
	contem(t, html, `id="grupo-n-esp">0<`, `id="aba-n-pendencias"`)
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

// R3: o POST em Atuais reconcilia a página contra o estado atual do servidor (inserindo chegadas
// recentes na posição exata, mantendo os itens sobreviventes intactos e atualizando #comp/#grupo-n-esp).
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
	// A seção #pend-atuais-sec OOB traz 78-3 antes de 78-2, total 2 e #comp com versão.
	contem(t, html,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="pend-nuvem-78-3"`,
		`id="pend-nuvem-78-2"`,
		`id="grupo-n-esp">2<`,
	)
	if strings.Index(html, `id="pend-nuvem-78-3"`) >= strings.Index(html, `id="pend-nuvem-78-2"`) {
		t.Errorf("78-3 (mais recente) não aparece antes de 78-2 na seção OOB")
	}
	if !strings.Contains(m[1], "pend-nuvem-78-3:aberta:0") {
		t.Fatalf("o #comp não incluiu a pendência reconciliada com versão: %s", m[1])
	}
	naoContem(t, html, `afterbegin:#lista-resp`, `grupo-n-resp`, `id="pend-nuvem-78-1"`)
	// O ciclo seguinte, com a composição reconciliada pelo POST, fica Igual (sem aviso espúrio).
	q := pagina
	q.Set("comp", stdhtml.UnescapeString(m[1]))
	_, h, _ := c.vivo(q, atual)
	naoContem(t, h, "A lista mudou")
	// Na aba Histórico, responder um item atualiza o estado e versão no lugar e na composição.
	atualHist := "/pendencias?aba=historico&onda=3"
	oldHist := queryDaPagina(t, c, atualHist)
	w = c.f.hx("POST", "/p/faturamento/513/1/responder", atualHist, form(url.Values{"texto": {"via historico"}, "comp": {oldHist.Get("comp")}}))
	h = corpo(w)
	contem(t, h, `id="pend-faturamento-513-1"`, `data-estado="respondida"`, `pend-faturamento-513-1:respondida:1`)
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
	// 409 com X-Orq-Fila-Atuais: 1 (emissor estável da fila R5): preserva status 409 e corpo <p>,
	// sem HX-Retarget nem HX-Reswap (para o cliente exibir no .erro ou em #pend-aviso).
	w = f.hx("POST", "/p/orq/15/1/responder", "/pendencias", form(url.Values{"opcao": {"1"}}), "X-Orq-Fila-Atuais", "1")
	if w.Code != http.StatusConflict || w.Header().Get("HX-Retarget") != "" || w.Header().Get("HX-Reswap") != "" || !strings.HasPrefix(corpo(w), "<p>") {
		t.Errorf("409 fila atuais: %d %v %q", w.Code, w.Header(), corpo(w))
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
		`id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML"`,
		`id="grupo-n-esp">1<`,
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
		`id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML"`,
		`id="grupo-n-esp">1<`,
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

// TestR2LoteParcialECompletoEmAtuais cobre Sério 1 da R2: resposta parcial de lote mantém o item
// aberto em Atuais (Principal: true, #comp coerente, /vivo sem aviso falso); resposta completa
// remove o item de Atuais.
func TestR2LoteParcialECompletoEmAtuais(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "orq", 15, "")
	us := refs.US{Projeto: "orq", Ref: 15}
	_, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{
		US: us, Tipo: "duvida", Titulo: "Avulsa P1", Autor: "worker", Detalhe: "det", Slug: "avulsa-1", Hash: "h1",
	})
	c.ok(err)
	regLote, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Lote 3 itens", Autor: "coordenador", Detalhe: "det lote", Slug: "lote-3",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 3},
		Itens: []central.NovoItemPendencia{
			{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
			{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
			{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
		},
	})
	c.ok(err)
	_ = co
	rota := refs.RotaPendencia(us.Projeto, us.Ref, regLote.Pendencia.Numero)

	qAntes := queryDaPagina(t, c, "/pendencias")
	// 1. POST parcial (2 de 3 itens) via HTMX na aba Atuais: item NÃO pode sumir.
	wParcial := c.f.hx("POST", rota+"/responder", "/pendencias", form(url.Values{
		"lote":          {"1"},
		"item_escopo_a": {"1"},
		"ver_escopo_a":  {"0"},
		"item_risco_b":  {"2"},
		"ver_risco_b":   {"0"},
		"ver_negocio_c": {"0"},
		"comp":          {qAntes.Get("comp")},
	}))
	if wParcial.Code != http.StatusOK {
		t.Fatalf("POST lote parcial = %d: %s", wParcial.Code, corpo(wParcial))
	}
	htmlParcial := corpo(wParcial)
	contem(t, htmlParcial,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="pend-orq-15-2"`,
		`data-estado="aberta"`,
		`data-versao="1"`,
		`Resposta parcial enviada`,
		`id="grupo-n-esp">2<`,
		`id="aba-n-pendencias" hx-swap-oob="true">2<`,
	)
	mComp := compRe.FindStringSubmatch(htmlParcial)
	if mComp == nil || !strings.Contains(mComp[1], "pend-orq-15-2:aberta:1") {
		t.Fatalf("lote parcial removeu item ou versão do #comp: %v", mComp)
	}
	// /vivo imediatamente seguinte não pode acusar divergência falsa.
	qVivo := qAntes
	qVivo.Set("comp", stdhtml.UnescapeString(mComp[1]))
	_, vivoHTML, _ := c.vivo(qVivo, "/pendencias")
	naoContem(t, vivoHTML, "A lista mudou")

	// 2. POST completando o 3º item via HTMX na aba Atuais: agora sim o lote sai de Atuais.
	wComp := c.f.hx("POST", rota+"/responder", "/pendencias", form(url.Values{
		"lote":           {"1"},
		"item_negocio_c": {"1"},
		"ver_negocio_c":  {"0"},
		"comp":           {stdhtml.UnescapeString(mComp[1])},
	}))
	if wComp.Code != http.StatusOK {
		t.Fatalf("POST lote completo = %d: %s", wComp.Code, corpo(wComp))
	}
	htmlComp := corpo(wComp)
	contem(t, htmlComp,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">1<`,
		`id="aba-n-pendencias" hx-swap-oob="true">1<`,
	)
	naoContem(t, htmlComp, `id="pend-orq-15-2"`)
	mComp2 := compRe.FindStringSubmatch(htmlComp)
	if mComp2 == nil || strings.Contains(mComp2[1], "pend-orq-15-2") {
		t.Fatalf("lote completo ainda consta em #comp: %v", mComp2)
	}
	qVivo.Set("comp", stdhtml.UnescapeString(mComp2[1]))
	_, vivoHTML2, _ := c.vivo(qVivo, "/pendencias")
	naoContem(t, vivoHTML2, "A lista mudou")
}

// TestR2Paginacao21Para20AposResposta cobre Sério 2 da R2: (a) 21->20 na pág. 1 atualiza total
// para 20, paginador para 1 de 1, insere o 20º item e mantém /vivo coerente; (b) 21->20 na pág. 2
// devolve HX-Retarget:#pend-conteudo + HX-Replace-Url para pág. 1 com os 20 itens; (c) 1->0 exibe
// total 0 e mensagem de vazio.
func TestR2Paginacao21Para20AposResposta(t *testing.T) {
	c := vazia(t, false)
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	c.st.Now = func() time.Time { return baseT }

	// Projeto "vinte": 21 abertas (para testar página 1 -> 20).
	c.coord("c1", "wA:p1", "vinte", 10, "")
	for i := 1; i <= 21; i++ {
		c.st.Now = func() time.Time { return baseT.Add(time.Duration(i) * time.Second) }
		_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "vinte", Ref: 10}, "duvida", fmt.Sprintf("vinte-%02d", i), "")
		c.ok(err)
	}
	// Projeto "vinte2": 21 abertas (para testar página 2 -> 20).
	c.coord("c2", "wA:p2", "vinte2", 20, "")
	for i := 1; i <= 21; i++ {
		c.st.Now = func() time.Time { return baseT.Add(time.Duration(100+i) * time.Second) }
		_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "vinte2", Ref: 20}, "duvida", fmt.Sprintf("vinte2-%02d", i), "")
		c.ok(err)
	}
	// Projeto "unico": 1 aberta (para testar 1 -> 0).
	c.coord("c3", "wA:p3", "unico", 30, "")
	c.st.Now = func() time.Time { return baseT.Add(200 * time.Second) }
	_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "unico", Ref: 30}, "duvida", "unica-01", "")
	c.ok(err)

	// (a) 21 itens, página 1 -> responde item #21 (o mais recente na pág. 1):
	// total passa para 20, paginador vira "página 1 de 1" sem "mais antigas", item #1 sobe via beforeend, /vivo Igual.
	urlP1 := "/pendencias?projeto=vinte"
	qP1 := queryDaPagina(t, c, urlP1)
	w1 := c.f.hx("POST", "/p/vinte/10/21/responder", urlP1, form(url.Values{"texto": {"ok"}, "comp": {qP1.Get("comp")}}))
	if w1.Code != http.StatusOK {
		t.Fatalf("POST 21->20 p1 = %d", w1.Code)
	}
	h1 := corpo(w1)
	contem(t, h1,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">20<`,
		`id="pend-pager"`,
		`página 1 de 1`,
		`id="pend-vinte-10-1"`,
	)
	naoContem(t, h1, `mais antigas`, `id="pend-vinte-10-21"`)
	m1 := compRe.FindStringSubmatch(h1)
	if m1 == nil {
		t.Fatalf("POST p1 sem #comp")
	}
	qP1.Set("comp", stdhtml.UnescapeString(m1[1]))
	_, v1, _ := c.vivo(qP1, urlP1)
	naoContem(t, v1, "A lista mudou")

	// (b) 21 itens, página 2 -> responde o único item (#1) da página 2:
	// sem HX-Retarget:#pend-conteudo; usa HX-Replace-Url: /pendencias?projeto=vinte2 + #pend-atuais-sec OOB + #vivo OOB.
	urlP2 := "/pendencias?pagina=2&projeto=vinte2"
	qP2 := queryDaPagina(t, c, urlP2)
	w2 := c.f.hx("POST", "/p/vinte2/20/1/responder", urlP2, form(url.Values{"texto": {"ok p2"}, "comp": {qP2.Get("comp")}}))
	if w2.Code != http.StatusOK {
		t.Fatalf("POST 21->20 p2 = %d", w2.Code)
	}
	if w2.Header().Get("HX-Retarget") != "" || w2.Header().Get("HX-Replace-Url") != "/pendencias?projeto=vinte2" {
		t.Fatalf("POST p2 cabeçalhos inesperados: retarget=%q replace=%q", w2.Header().Get("HX-Retarget"), w2.Header().Get("HX-Replace-Url"))
	}
	h2 := corpo(w2)
	contem(t, h2,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">20<`,
		`página 1 de 1`,
		`<p id="vazio-esp" class="vazio-linha vazio-caixa" hidden>`,
		`<div id="vivo" hx-get="/vivo"`,
		`hx-swap="none" hx-swap-oob="true" hidden></div>`,
	)
	if got := strings.Count(h2, `class="pend"`); got != 20 {
		t.Errorf("POST p2 retornou %d itens, quer 20", got)
	}
	m2 := compRe.FindStringSubmatch(h2)
	if m2 == nil {
		t.Fatalf("POST p2 sem #comp")
	}
	// /vivo na nova URL (/pendencias?projeto=vinte2) com #vivo/#comp retornados fica Igual.
	qNova := queryDaPagina(t, c, "/pendencias?projeto=vinte2")
	qNova.Set("comp", stdhtml.UnescapeString(m2[1]))
	_, v2, _ := c.vivo(qNova, "/pendencias?projeto=vinte2")
	naoContem(t, v2, "A lista mudou")

	// (c) 1 único item -> responde -> total 0, mensagem de vazio visível, página 1 de 1, /vivo Igual.
	urlU := "/pendencias?projeto=unico"
	qU := queryDaPagina(t, c, urlU)
	w3 := c.f.hx("POST", "/p/unico/30/1/responder", urlU, form(url.Values{"texto": {"ok unico"}, "comp": {qU.Get("comp")}}))
	if w3.Code != http.StatusOK {
		t.Fatalf("POST 1->0 = %d", w3.Code)
	}
	h3 := corpo(w3)
	contem(t, h3,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">0<`,
		`<p id="vazio-esp" class="vazio-linha vazio-caixa">Nenhuma pendência esperando para este filtro.</p>`,
		`página 1 de 1`,
	)
	m3 := compRe.FindStringSubmatch(h3)
	if m3 == nil {
		t.Fatalf("POST 1->0 sem #comp")
	}
	qU.Set("comp", stdhtml.UnescapeString(m3[1]))
	_, v3, _ := c.vivo(qU, urlU)
	naoContem(t, v3, "A lista mudou")
}

// TestR3MatrizVariantesV3V5V6 cobre no handler HTTP as variantes concorrentes V3, V5 e V6 da matriz R3.
func TestR3MatrizVariantesV3V5V6(t *testing.T) {
	c := vazia(t, false)
	baseT := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	c.st.Now = func() time.Time { return baseT }

	// V3: 20 itens na pág. 1; outra sessão responde #20; sessão atual responde #19 -> total 18,
	// #20 removido por hx-swap-oob="delete", /vivo Igual.
	c.coord("cv3", "wA:p1", "v3", 10, "")
	for i := 1; i <= 20; i++ {
		c.st.Now = func() time.Time { return baseT.Add(time.Duration(i) * time.Second) }
		_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "v3", Ref: 10}, "duvida", fmt.Sprintf("v3-%02d", i), "")
		c.ok(err)
	}
	urlV3 := "/pendencias?projeto=v3"
	qV3 := queryDaPagina(t, c, urlV3)
	_, err := c.st.ResponderPendencia(c.ctx, nil, refsPend("v3", 10, 20), central.Resposta{Texto: "outra", Por: "outra"})
	c.ok(err)
	wV3 := c.f.hx("POST", "/p/v3/10/19/responder", urlV3, form(url.Values{"texto": {"eu"}, "comp": {qV3.Get("comp")}}))
	if wV3.Code != http.StatusOK {
		t.Fatalf("V3 POST = %d", wV3.Code)
	}
	hV3 := corpo(wV3)
	contem(t, hV3,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">18<`,
	)
	naoContem(t, hV3, `id="pend-v3-10-20"`, `id="pend-v3-10-19"`)
	if got := strings.Count(hV3, `class="pend"`); got != 18 {
		t.Errorf("V3 retornou %d itens, quer 18", got)
	}
	mV3 := compRe.FindStringSubmatch(hV3)
	if mV3 == nil {
		t.Fatalf("V3 sem #comp")
	}
	qV3.Set("comp", stdhtml.UnescapeString(mV3[1]))
	_, vv3, _ := c.vivo(qV3, urlV3)
	naoContem(t, vv3, "A lista mudou")

	// V5: 20 itens na pág. 1; chega #21 (mais recente); usuário responde #1 (mais antigo) ->
	// #pend-atuais-sec OOB traz #21 antes de #20, sem #1, total 20, /vivo Igual.
	c.coord("cv5", "wA:p2", "v5", 20, "")
	for i := 1; i <= 20; i++ {
		c.st.Now = func() time.Time { return baseT.Add(time.Duration(100+i) * time.Second) }
		_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "v5", Ref: 20}, "duvida", fmt.Sprintf("v5-%02d", i), "")
		c.ok(err)
	}
	urlV5 := "/pendencias?projeto=v5"
	qV5 := queryDaPagina(t, c, urlV5)
	c.st.Now = func() time.Time { return baseT.Add(150 * time.Second) }
	_, err = c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "v5", Ref: 20}, "duvida", "v5-21-nova", "")
	c.ok(err)
	wV5 := c.f.hx("POST", "/p/v5/20/1/responder", urlV5, form(url.Values{"texto": {"ok v5"}, "comp": {qV5.Get("comp")}}))
	if wV5.Code != http.StatusOK {
		t.Fatalf("V5 POST = %d", wV5.Code)
	}
	hV5 := corpo(wV5)
	contem(t, hV5,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="pend-v5-20-21"`,
		`id="pend-v5-20-20"`,
		`id="grupo-n-esp">20<`,
	)
	naoContem(t, hV5, `id="pend-v5-20-1"`)
	if strings.Index(hV5, `id="pend-v5-20-21"`) >= strings.Index(hV5, `id="pend-v5-20-20"`) {
		t.Errorf("V5: #21 não aparece antes de #20")
	}
	mV5 := compRe.FindStringSubmatch(hV5)
	if mV5 == nil {
		t.Fatalf("V5 sem #comp")
	}
	qV5.Set("comp", stdhtml.UnescapeString(mV5[1]))
	_, vv5, _ := c.vivo(qV5, urlV5)
	naoContem(t, vv5, "A lista mudou")

	// V6: 22 itens (pág. 2 tem #2 e #1); outra sessão responde #10; usuário responde #1 ->
	// sem HX-Retarget, HX-Replace-Url para pág. 1, #pend-atuais-sec OOB com 20 itens (#22..#2 exceto #10),
	// total 20, #vivo OOB, /vivo Igual.
	c.coord("cv6", "wA:p3", "v6", 30, "")
	for i := 1; i <= 22; i++ {
		c.st.Now = func() time.Time { return baseT.Add(time.Duration(200+i) * time.Second) }
		_, err := c.st.AbrirPendencia(c.ctx, nil, refs.US{Projeto: "v6", Ref: 30}, "duvida", fmt.Sprintf("v6-%02d", i), "")
		c.ok(err)
	}
	urlV6 := "/pendencias?pagina=2&projeto=v6"
	qV6 := queryDaPagina(t, c, urlV6)
	_, err = c.st.ResponderPendencia(c.ctx, nil, refsPend("v6", 30, 10), central.Resposta{Texto: "outra", Por: "outra"})
	c.ok(err)
	wV6 := c.f.hx("POST", "/p/v6/30/1/responder", urlV6, form(url.Values{"texto": {"ok v6"}, "comp": {qV6.Get("comp")}}))
	if wV6.Code != http.StatusOK {
		t.Fatalf("V6 POST = %d", wV6.Code)
	}
	if wV6.Header().Get("HX-Retarget") != "" || wV6.Header().Get("HX-Replace-Url") != "/pendencias?projeto=v6" {
		t.Fatalf("V6 cabeçalhos: retarget=%q replace=%q", wV6.Header().Get("HX-Retarget"), wV6.Header().Get("HX-Replace-Url"))
	}
	hV6 := corpo(wV6)
	contem(t, hV6,
		`<div id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML">`,
		`id="grupo-n-esp">20<`,
		`<div id="vivo" hx-get="/vivo"`,
		`hx-swap="none" hx-swap-oob="true" hidden></div>`,
		`id="pend-v6-30-2"`,
	)
	naoContem(t, hV6, `id="pend-v6-30-10"`, `id="pend-v6-30-1"`)
	if got := strings.Count(hV6, `class="pend"`); got != 20 {
		t.Errorf("V6 retornou %d itens, quer 20", got)
	}
	mV6 := compRe.FindStringSubmatch(hV6)
	if mV6 == nil {
		t.Fatalf("V6 sem #comp")
	}
	qV6Nova := queryDaPagina(t, c, "/pendencias?projeto=v6")
	qV6Nova.Set("comp", stdhtml.UnescapeString(mV6[1]))
	_, vv6, _ := c.vivo(qV6Nova, "/pendencias?projeto=v6")
	naoContem(t, vv6, "A lista mudou")
}
