package web

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// US #135: os refinos de segurança, acessibilidade e navegação da Central.

func TestRevogarTokenPedeConfirmacaoSemScript(t *testing.T) {
	n := abrirNavegador(t)
	n.seguir("/tokens") // entra pelo Keycloak falso
	if res, _ := n.semSeguir("POST", "/tokens", map[string][]string{"nome": {"cedagente"}}, nil); res.StatusCode != 200 {
		t.Fatalf("gerar = %d", res.StatusCode)
	}
	_, html := n.seguir("/tokens")
	// O POST só existe dentro do <details> fechado: o primeiro clique abre a confirmação.
	re := regexp.MustCompile(`(?s)<details class="revogar"><summary class="btn btn-sm">Revogar</summary>\s*<form class="revogar-conf" method="post" action="/tokens/\d+/revogar">.*?Confirmar revogação definitiva do token de <strong>cedagente</strong>\?.*?<button type="submit" class="btn btn-sm btn-error">Revogar definitivamente</button><a class="btn btn-sm" href="/tokens">Cancelar</a>.*?</form></details>`)
	if !re.MatchString(html) {
		t.Fatalf("sem a confirmação em dois passos:\n%s", html)
	}
	if strings.Count(html, "/revogar\"") != 1 || strings.Contains(html, "<details class=\"revogar\" open") {
		t.Errorf("o formulário de revogar aparece fora da confirmação ou já aberto:\n%s", html)
	}
}

func TestTelasInternasMarcamOndeSeEsta(t *testing.T) {
	c := vazia(t, false)
	m := naMaquina(c, "ana", "laptop", "proja", 1, true)
	const voltar = `<p class="voltar"><a href="/"><svg class="ic" aria-hidden="true"><use href="#i-voltar"/></svg>Central</a></p>`
	const abaTodosAtiva = `<a href="/" aria-current="page">`

	_, html := c.get("/tokens")
	contem(t, html, voltar, `href="/tokens" aria-current="page">Tokens de máquina`)
	naoContem(t, html, abaTodosAtiva, "cab-link-atual")

	_, html = c.get("/maquinas")
	contem(t, html, voltar, `cab-link cab-link-atual"`, `<a href="/maquinas" aria-current="page">Ver e renomear`)
	naoContem(t, html, abaTodosAtiva, `href="/tokens" aria-current`)

	// O diário da onda e a spec não são a aba Todos.
	_, html = c.get("/onda/" + strconv.FormatInt(m.onda.ID, 10))
	contem(t, html, voltar)
	naoContem(t, html, abaTodosAtiva, `href="/tokens" aria-current`, "cab-link-atual")

	// Na Central, nenhuma das duas telas do cabeçalho está marcada.
	_, html = c.get("/")
	contem(t, html, abaTodosAtiva)
	naoContem(t, html, `href="/tokens" aria-current`, "cab-link-atual", `href="/maquinas" aria-current`)
}

func TestPaginaDaSpecNaoMarcaAAbaTodos(t *testing.T) {
	c, _, u := comSpecLida(t)
	c.ok(c.st.GravarVersaoSpec(c.ctx, u, pastaDaSpec, mrDaSpec, shaCab, true, arqsDaSpec("# Spec")))
	_, html := c.get("/p/proj/7/spec")
	contem(t, html, `<span class="apagado">(atual)</span>`)
	naoContem(t, html, `<a href="/" aria-current="page">`)
	// Só a aba do arquivo aberto leva aria-current.
	if n := strings.Count(html, `aria-current="page"`); n != 1 {
		t.Errorf("aria-current ×%d", n)
	}
}

func TestSpecComLeituraFalhaNaoDizAtual(t *testing.T) {
	c, _, u := comSpecLida(t)
	c.ok(c.st.GravarVersaoSpec(c.ctx, u, pastaDaSpec, mrDaSpec, shaCab, true, arqsDaSpec("# Spec")))
	c.ok(c.st.GravarErroLeituraSpec(c.ctx, u, central.Erro{Codigo: "falha_comando", Mensagem: "HTTP 500"}))
	_, html := c.get("/p/proj/7/spec")
	contem(t, html, `<span class="apagado">(última lida)</span>`)
	naoContem(t, html, "(atual)")
}

func TestSpecComMaquinaOfflineNaoDizAtual(t *testing.T) {
	for _, online := range []bool{true, false} {
		c := vazia(t, false)
		m := naMaquina(c, "ana", "laptop", "proja", 1, online)
		u := refs.US{Projeto: "proja", Ref: 1}
		_, err := c.st.RegistrarSpec(m.ctx, nil, u, pastaDaSpec, mrDaSpec, false)
		c.ok(err)
		c.ok(c.st.GravarVersaoSpec(m.ctx, u, pastaDaSpec, mrDaSpec, shaCab, true, arqsDaSpec("# Spec")))
		code, html := c.get("/p/proja/1/spec")
		if code != 200 {
			t.Fatalf("online=%v: status %d\n%s", online, code, html)
		}
		if online {
			contem(t, html, "(atual)")
			naoContem(t, html, "vencido", "(cache")
			continue
		}
		contem(t, html, "laptop · offline", "vencido", `<span class="apagado">(cache — máquina offline)</span>`)
		naoContem(t, html, "(atual)")
	}
}

func TestPendenciaNaUSUsaOSeloForteESecoesSaoH2(t *testing.T) {
	c := semeada(t)
	_, html := c.get("/")
	contem(t, html,
		`<span class="selo selo-aviso-forte" title="pendências esperando você">`,
		`<h2 class="sec">Merge requests</h2>`, `<h2 class="sec">Pendências</h2>`)
	naoContem(t, html, `<span class="selo selo-aviso" title="pendências esperando você">`, "<h3")
}

// O CSS embutido leva as regras de contraste do .input e o recuo das âncoras sob a faixa sticky.
func TestCSSTemContrasteDoInputERecuoDasAncoras(t *testing.T) {
	b, err := os.ReadFile("estatico/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, quer := range []string{
		`.textarea::placeholder,.select::placeholder,.input::placeholder{color:#5b6b7a;opacity:1}`,
		`.radio,.select,.textarea,.input{--input-color:#66768a}`,
		`.select,.input{background-color:#fff;min-height:2.75rem}`,
		`.onda,.us,.pend{scroll-margin-top:4rem}`,
		`.btn-error`,
	} {
		if !strings.Contains(css, quer) {
			t.Errorf("app.css sem %q", quer)
		}
	}
}
