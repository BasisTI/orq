package web

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// US #133: a barra de abas quebra em linhas limpas no desktop (sem rolagem horizontal e sem cortar
// Pendências), mantém o indicador da aba ativa alinhado e ajusta o recuo das âncoras para múltiplas linhas.

func TestCSSAbasQuebramSemRolagemHorizontalNoDesktop(t *testing.T) {
	b, err := os.ReadFile("estatico/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, quer := range []string{
		`.abas-in{flex-wrap:wrap;align-items:stretch;column-gap:.15rem;padding:0 12px;overflow-x:visible}`,
		`.abas-in a{gap:.35rem;height:100%;min-height:2.75rem;padding:0 .65rem}`,
		`.abas-fim{margin-left:auto}`,
		`.abas-in a[aria-current=page]{color:var(--navy);box-shadow:inset 0 -3px 0 var(--laranja)}`,
		`.abas[data-linhas="2"]~main :is(.onda,.us,.pend){scroll-margin-top:7rem}`,
		`.abas[data-linhas="3"]~main :is(.onda,.us,.pend){scroll-margin-top:9.75rem}`,
		`.abas[data-linhas="4"]~main :is(.onda,.us,.pend){scroll-margin-top:12.5rem}`,
		`.abas[data-linhas="2"]~main .rail{top:7.25rem}`,
		`.abas[data-linhas="2"]~main .valid-resp{max-height:calc(100vh - 7.75rem);top:6.75rem}`,
	} {
		if !strings.Contains(css, quer) {
			t.Errorf("app.css sem %q", quer)
		}
	}
}

func TestAbasComOitoProjetosMantemPendenciasEVivoOOB(t *testing.T) {
	c := vazia(t, false)
	projetos := []string{
		"colabora-dados",
		"ecm",
		"identity-hub",
		"infra-2025",
		"liven-painel",
		"orq",
		"plataforma-iac",
		"trabalhe-conosco",
	}
	for i, p := range projetos {
		c.coord(fmt.Sprintf("coord-%d", i+1), fmt.Sprintf("wA:p%d", i+1), p, 100+i, "")
	}
	if _, err := c.st.RegistrarPendencia(c.ctx, central.NovaPendencia{
		US:      refs.US{Projeto: "trabalhe-conosco", Ref: 107},
		Tipo:    "duvida",
		Titulo:  "Confirmar comportamento das abas",
		Autor:   "worker",
		Detalhe: "Contexto da pendência.",
		Slug:    "abas",
		Hash:    "habas",
	}); err != nil {
		t.Fatal(err)
	}

	// Na Central ("/"), todas as abas e Pendências (em .abas-fim) aparecem com apenas 1 aria-current.
	code, html := c.get("/")
	if code != 200 {
		t.Fatalf("GET / = %d", code)
	}
	contem(t, html,
		`<a id="atualizar" class="btn btn-sm" href="">Atualizar página</a>`,
		`id="consulta" class="consulta"><span role="status" aria-live="polite" aria-atomic="true"></span>`,
		`<a href="/" aria-current="page">Todos<span class="abas-n" id="aba-n-todos">8</span></a>`,
		`<li class="abas-fim"><a href="/ondas">Ondas</a><a href="/pendencias">Pendências<span class="abas-n abas-n-aviso" id="aba-n-pendencias">1</span></a></li>`,
	)
	for _, p := range projetos {
		contem(t, html, fmt.Sprintf(`<a href="/projeto/%s">`, p), fmt.Sprintf(`id="aba-n-p-%s"`, p))
	}
	if n := strings.Count(html, `aria-current="page"`); n != 1 {
		t.Errorf("GET /: aria-current ×%d, quer 1", n)
	}

	// Em um projeto no fim da lista e em Pendências, a aba correspondente leva aria-current.
	code, htmlProj := c.get("/projeto/trabalhe-conosco")
	if code != 200 {
		t.Fatalf("GET /projeto/trabalhe-conosco = %d", code)
	}
	contem(t, htmlProj, `<a href="/projeto/trabalhe-conosco" aria-current="page">`)
	if n := strings.Count(htmlProj, `aria-current="page"`); n != 1 {
		t.Errorf("GET /projeto/trabalhe-conosco: aria-current ×%d, quer 1", n)
	}

	code, htmlPend := c.get("/pendencias")
	if code != 200 {
		t.Fatalf("GET /pendencias = %d", code)
	}
	contem(t, htmlPend, `<li class="abas-fim"><a href="/ondas">Ondas</a><a href="/pendencias" aria-current="page">Pendências`)
	naoContem(t, htmlPend, `class="abas-ondas"`)
	navAbas, _, _ := strings.Cut(htmlPend, `</nav>`)
	if n := strings.Count(navAbas, `aria-current="page"`); n != 1 {
		t.Errorf("GET /pendencias (nav.abas): aria-current ×%d, quer 1", n)
	}

	// Em /ondas, somente o item Ondas recebe aria-current="page" na faixa superior.
	code, htmlOndas := c.get("/ondas")
	if code != 200 {
		t.Fatalf("GET /ondas = %d", code)
	}
	contem(t, htmlOndas, `<li class="abas-fim"><a href="/ondas" aria-current="page">Ondas</a><a href="/pendencias">Pendências`)
	naoContem(t, htmlOndas, `class="abas-ondas"`)
	navOndas, _, _ := strings.Cut(htmlOndas, `</nav>`)
	if n := strings.Count(navOndas, `aria-current="page"`); n != 1 {
		t.Errorf("GET /ondas (nav.abas): aria-current ×%d, quer 1", n)
	}

	// O /vivo OOB segue atualizando as contagens de todas as 8 abas + Todos + Pendências.
	m := valsRe.FindStringSubmatch(html)
	if m == nil {
		t.Fatal("GET / sem #vivo")
	}
	w := c.f.faz(req{metodo: "GET", caminho: "/vivo?" + valsParaQuery(m[1]), cab: map[string]string{"HX-Request": "true"}})
	if w.Code != 200 {
		t.Fatalf("GET /vivo = %d", w.Code)
	}
	vivo := corpo(w)
	contem(t, vivo,
		`id="aba-n-todos" hx-swap-oob="true"`,
		`id="aba-n-pendencias" hx-swap-oob="true"`,
	)
	for _, p := range projetos {
		contem(t, vivo, fmt.Sprintf(`id="aba-n-p-%s" hx-swap-oob="true"`, p))
	}
}

type fonteFalhaCabecalho struct {
	Fonte
	falharResumo bool
	falharSnap   bool
}

func (f *fonteFalhaCabecalho) ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error) {
	if f.falharResumo {
		return central.ResumoCabecalhoWeb{}, fmt.Errorf("falha simulada no resumo")
	}
	return f.Fonte.ResumoCabecalhoWeb(ctx)
}

func (f *fonteFalhaCabecalho) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	if f.falharSnap {
		return central.Snapshot{}, fmt.Errorf("falha simulada no snapshot")
	}
	return f.Fonte.Snapshot(ctx, incluirEncerradas)
}

// R2 Menor 2: no fallback de erro de comAbasResumo e comAbasSnap, Ondas e Pendências
// permanecem agrupadas no único <li class="abas-fim">, sem badges nem classe abas-ondas.
func TestAbasFallbackMantemOndasEPendenciasEmAbasFim(t *testing.T) {
	c := semeada(t)

	// 1. Fallback de comAbasResumo (rota /p/<proj>/<ref>/<n>).
	c.f.srv.Leitura = &fonteFalhaCabecalho{Fonte: c.st, falharResumo: true}
	code, htmlDet := c.get("/p/catalogo/405/1")
	if code != 200 {
		t.Fatalf("GET /p/catalogo/405/1 com erro de resumo = %d", code)
	}
	navDet, _, _ := strings.Cut(htmlDet, `</nav>`)
	contem(t, navDet,
		`<li><a href="/">Todos</a></li>`,
		`<li class="abas-fim"><a href="/ondas">Ondas</a><a href="/pendencias" aria-current="page">Pendências</a></li>`,
	)
	naoContem(t, navDet, `class="abas-ondas"`, `class="abas-n"`)

	// 2. Fallback de comAbasSnap (rota /ondas).
	c.f.srv.Leitura = &fonteFalhaCabecalho{Fonte: c.st, falharSnap: true}
	code, htmlOndas := c.get("/ondas")
	if code != 200 {
		t.Fatalf("GET /ondas com erro de snapshot = %d", code)
	}
	navOndas, _, _ := strings.Cut(htmlOndas, `</nav>`)
	contem(t, navOndas,
		`<li><a href="/">Todos</a></li>`,
		`<li class="abas-fim"><a href="/ondas" aria-current="page">Ondas</a><a href="/pendencias">Pendências</a></li>`,
	)
	naoContem(t, navOndas, `class="abas-ondas"`, `class="abas-n"`)
}
