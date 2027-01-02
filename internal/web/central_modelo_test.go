package web

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// O modelo do pane aparece na barra e no corpo da US, com o ícone da família; família
// desconhecida só com o texto; sem modelo, nada (US #81).
func TestCentralModeloDoPane(t *testing.T) {
	casos := []struct {
		nome, modelo, esforco string
		quer, nao             []string
	}{
		{"claude", "claude-fable-5-2", "medium",
			[]string{`class="modelo modelo-claude"`, `<use href="#m-claude"/>`, "fable-5-2 medium", `title="Claude · claude-fable-5-2 · esforço medium"`, "<dt>Modelo</dt>"}, nil},
		{"claude com provedor", "anthropic/claude-opus-4-6", "high",
			[]string{`class="modelo modelo-claude"`, `<use href="#m-claude"/>`, "opus-4-6 high", `title="Claude · anthropic/claude-opus-4-6 · esforço high"`}, nil},
		{"gpt sem esforço", "gpt-5.5", "", []string{`modelo-gpt`, `<use href="#m-gpt"/>`, "gpt-5.5<", `title="GPT · gpt-5.5"`}, []string{"esforço"}},
		{"deepseek simples", "deepseek-v4-pro", "",
			[]string{`class="modelo modelo-deepseek"`, `<use href="#m-deepseek"/>`, "deepseek-v4-pro<", `title="DeepSeek · deepseek-v4-pro"`}, nil},
		{"deepseek com provedor", "opencode-go/deepseek-v4.1-flash", "medium",
			[]string{`class="modelo modelo-deepseek"`, `<use href="#m-deepseek"/>`, "deepseek-v4.1-flash medium", `title="DeepSeek · opencode-go/deepseek-v4.1-flash · esforço medium"`}, nil},
		{"kimi simples", "kimi-k3", "",
			[]string{`class="modelo modelo-kimi"`, `<use href="#m-kimi"/>`, "kimi-k3<", `title="Kimi · kimi-k3"`}, nil},
		{"kimi com provedor", "opencode-go/kimi-k3.2-flash", "high",
			[]string{`class="modelo modelo-kimi"`, `<use href="#m-kimi"/>`, "kimi-k3.2-flash high", `title="Kimi · opencode-go/kimi-k3.2-flash · esforço high"`}, nil},
		{"glm simples", "glm-5", "",
			[]string{`class="modelo modelo-glm"`, `<use href="#m-glm"/>`, "glm-5<", `title="GLM · glm-5"`}, nil},
		{"glm com provedor", "opencode-go/glm-5.3-flash", "",
			[]string{`class="modelo modelo-glm"`, `<use href="#m-glm"/>`, "glm-5.3-flash<", `title="GLM · opencode-go/glm-5.3-flash"`}, nil},
		{"glm aninhado", "openrouter/z-ai/glm-5", "",
			[]string{`class="modelo modelo-glm"`, `<use href="#m-glm"/>`, "glm-5<", `title="GLM · openrouter/z-ai/glm-5"`}, nil},
		{"chatglm com provedor", "openrouter/zhipu/chatglm-4", "",
			[]string{`class="modelo modelo-glm"`, `<use href="#m-glm"/>`, "chatglm-4<", `title="GLM · openrouter/zhipu/chatglm-4"`}, nil},
		{"desconhecido", "llama-4", "high", []string{`class="modelo"`, "llama-4 high", `title="modelo: llama-4 · esforço high"`}, []string{`<use href="#m-llama`, "modelo-llama"}},
		{"desconhecido com provedor", "openrouter/meta-llama/llama-4", "", []string{`class="modelo"`, "llama-4<", `title="modelo: openrouter/meta-llama/llama-4"`}, []string{`<use href="#m-llama`, "modelo-llama"}},
		{"sem modelo", "", "", []string{` hidden><dt>Modelo</dt>`}, []string{`class="modelo`}},
	}
	for _, k := range casos {
		c := vazia(t, false)
		co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
		pane := "wA:p2"
		m := central.MudancaStatus{Status: "exec", Pane: &pane}
		if k.modelo != "" {
			m.Modelo = &k.modelo
		}
		if k.esforco != "" {
			m.Esforco = &k.esforco
		}
		_, _, err := c.st.AtualizarStatus(c.ctx, &co, refs.US{Projeto: "proj", Ref: 7}, m)
		c.ok(err)
		_, html := c.get("/")
		contem(t, html, k.quer...)
		for _, n := range k.nao {
			if strings.Contains(html, n) {
				t.Errorf("%s: a página tem %q", k.nome, n)
			}
		}
		// A CSP não aceita style= inline: o selo usa só classe.
		for _, pedaco := range strings.Split(html, `class="modelo`)[1:] {
			if i := strings.Index(pedaco, ">"); strings.Contains(pedaco[:i], "style=") {
				t.Errorf("%s: style inline no selo: %s", k.nome, pedaco[:i])
			}
		}
	}
}

func TestSpriteTemOsIconesDasFamilias(t *testing.T) {
	c := vazia(t, false)
	_, html := c.get("/")
	for _, f := range []string{"claude", "gpt", "deepseek", "glm", "kimi", "gemini"} {
		contem(t, html, `<symbol id="m-`+f+`"`)
	}
}

// Trocar o modelo da US com a página aberta atualiza também a linha "Modelo" do corpo do
// card, e a linha nasce no lugar quando antes não havia modelo (orq #89).
func TestVivoTrocaOModeloNoCorpoDoCard(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
	u := refs.US{Projeto: "proj", Ref: 7}
	pane := "wA:p2"
	_, _, err := c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "exec", Pane: &pane})
	c.ok(err)
	_, pagina := c.get("/")
	contem(t, pagina, ` hidden><dt>Modelo</dt>`)
	q := queryDaPagina(t, c, "/")

	for _, k := range []struct {
		modelo, quer, classe, icone, title string
	}{
		{"claude-fable-5-2", "fable-5-2", "modelo-claude", `<use href="#m-claude"/>`, `title="Claude · claude-fable-5-2"`},
		{"gpt-5.5", "gpt-5.5", "modelo-gpt", `<use href="#m-gpt"/>`, `title="GPT · gpt-5.5"`},
		{"opencode-go/deepseek-v4.1-flash", "deepseek-v4.1-flash", "modelo-deepseek", `<use href="#m-deepseek"/>`, `title="DeepSeek · opencode-go/deepseek-v4.1-flash"`},
		{"opencode-go/kimi-k3.2-flash", "kimi-k3.2-flash", "modelo-kimi", `<use href="#m-kimi"/>`, `title="Kimi · opencode-go/kimi-k3.2-flash"`},
		{"opencode-go/glm-5.3-flash", "glm-5.3-flash", "modelo-glm", `<use href="#m-glm"/>`, `title="GLM · opencode-go/glm-5.3-flash"`},
	} {
		m := k.modelo
		_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "exec", Modelo: &m})
		c.ok(err)
		_, html, _ := c.vivo(q, "/")
		i := strings.Index(html, `-modelo"`)
		if i < 0 {
			t.Fatalf("%s: o /vivo não trouxe o campo Modelo do corpo:\n%s", m, html)
		}
		i = strings.LastIndex(html[:i], "<div")
		campo := html[i : i+strings.Index(html[i:], "</dd>")]
		if !strings.Contains(campo, `hx-swap-oob="true"`) || !strings.Contains(campo, k.quer) || !strings.Contains(campo, k.classe) || !strings.Contains(campo, k.icone) || !strings.Contains(campo, k.title) || strings.Contains(campo, `" hidden>`) || strings.Contains(campo, "\" hidden><dt>") {
			t.Errorf("%s: campo = %s", m, campo)
		}
	}
}

// Coordenador, executor e revisor aparecem distintamente na Central web (US #128),
// inclusive quando os modelos trazem prefixo de provedor (US #198).
func TestCentralModelosCoordenadorExecutorERevisor(t *testing.T) {
	c := vazia(t, false)
	co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "alfa", Pane: "wA:p1", Projeto: "proj", Modelo: "claude-opus-4-6", Esforco: "high"})
	c.ok(err)
	_, err = c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Onda modelos", Nome: "onda-m", US: []refs.US{{Projeto: "proj", Ref: 10}}})
	c.ok(err)

	u := refs.US{Projeto: "proj", Ref: 10}
	mExec, eExec := "gemini-4-neon-medium", "medium"
	_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "exec", Modelo: &mExec, Esforco: &eExec})
	c.ok(err)
	mRev := "gpt-5.5"
	_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "rev", Modelo: &mRev})
	c.ok(err)

	_, html := c.get("/")
	contem(t, html,
		`class="onda-modelo"`, `opus-4-6 high`,
		`class="modelo-papel"`, `<span class="rot">exec</span>`, `gemini-4-neon-medium medium`,
		`<span class="rot">rev</span>`, `gpt-5.5`,
		`<dt>Modelos</dt>`, `<span class="rot">Executor</span>`, `<span class="rot">Revisor</span>`,
	)
}

func TestCentralModelosProvedorNaOndaEUS(t *testing.T) {
	c := vazia(t, false)
	co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "alfa", Pane: "wA:p1", Projeto: "proj", Modelo: "opencode-go/kimi-k3.2-flash"})
	c.ok(err)
	_, err = c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Onda provedor", Nome: "onda-p", US: []refs.US{{Projeto: "proj", Ref: 11}}})
	c.ok(err)

	u := refs.US{Projeto: "proj", Ref: 11}
	mExec := "opencode-go/deepseek-v4.1-flash"
	_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "exec", Modelo: &mExec})
	c.ok(err)
	mRev := "openrouter/z-ai/glm-5"
	_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "rev", Modelo: &mRev})
	c.ok(err)

	_, html := c.get("/")
	contem(t, html,
		`class="onda-modelo"`, `modelo-kimi`, `<use href="#m-kimi"/>`, `kimi-k3.2-flash`, `title="Kimi · opencode-go/kimi-k3.2-flash"`,
		`modelo-deepseek`, `<use href="#m-deepseek"/>`, `deepseek-v4.1-flash`, `title="DeepSeek · opencode-go/deepseek-v4.1-flash"`,
		`modelo-glm`, `<use href="#m-glm"/>`, `glm-5`, `title="GLM · openrouter/z-ai/glm-5"`,
	)
}
