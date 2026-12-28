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

// US #137: menos ruído na fila de ondas e os tokens da tela alinhados com o DESIGN.md.

var (
	fileteRe = regexp.MustCompile(`class="onda-sum onda-tom-([0-9a-z]+)"`)
	chipRe   = regexp.MustCompile(`class="proj-chip proj-chip-([0-9])"><i class="tom tom-[0-9]" aria-hidden="true"></i><span class="proj-chip-txt">([a-z0-9-]+)</span>`)
)

// O filete lateral do cartão leva o tom do primeiro projeto da onda, o mesmo do chip; a onda de
// dois projetos fica com o do primeiro listado, e o /vivo devolve a barra com a mesma classe.
func TestFileteDaOndaSegueOTomDoPrimeiroProjeto(t *testing.T) {
	c := vazia(t, false)
	_, a := c.coord("alfa", "wA:p1", "proja", 1, "")
	_, b := c.coord("beta", "wB:p1", "projb", 2, "")
	co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "gama", Pane: "wC:p1", Projeto: "projb"})
	c.ok(err)
	dois, err := c.st.CriarOnda(daAna(c.t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Onda de dois projetos", US: []refs.US{{Projeto: "projb", Ref: 3}, {Projeto: "proja", Ref: 4}}})
	c.ok(err)

	_, html := c.get("/")
	tomDe := map[string]string{}
	confere := func(fonte string, id int64, primeiro string, chips int) {
		t.Helper()
		trecho := daOnda(t, fonte, id)
		f := fileteRe.FindStringSubmatch(trecho)
		cs := chipRe.FindAllStringSubmatch(trecho, -1)
		if f == nil || len(cs) != chips {
			t.Fatalf("onda %d: filete %v, chips %v\n%s", id, f, cs, trecho)
		}
		if cs[0][2] != primeiro || f[1] != cs[0][1] {
			t.Errorf("onda %d: filete tom-%s, primeiro chip %s tom-%s; quer o tom de %s", id, f[1], cs[0][2], cs[0][1], primeiro)
		}
		tomDe[primeiro] = f[1]
	}
	confere(html, a.ID, "proja", 1)
	confere(html, b.ID, "projb", 1)
	if tomDe["proja"] == tomDe["projb"] {
		t.Errorf("os dois projetos saíram com o mesmo tom (%s)", tomDe["proja"])
	}
	confere(html, dois.ID, "projb", 2)
	naoContem(t, html, "onda-tom-neutro", "onda-att-")

	// O /vivo troca a barra por oob e a classe do filete vai junto.
	_, vivo, _ := c.vivo(queryDaPagina(t, c, "/"), "/")
	contem(t, vivo, `class="onda-sum onda-tom-`+tomDe["projb"]+`" id="onda-`+strconv.FormatInt(dois.ID, 10)+`-barra" hx-swap-oob="true"`)
}

// O CSS do filete usa os mesmos tokens do ponto do projeto, e o DESIGN.md os declara com o mesmo valor.
func TestTonsDoFileteSaoOsDoDesign(t *testing.T) {
	css, err := os.ReadFile("frontend/input.css")
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile("../../DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		n := strconv.Itoa(i)
		m := regexp.MustCompile(`--tom-` + n + `: (#[0-9A-F]{6});`).FindSubmatch(css)
		if m == nil {
			t.Fatalf("input.css sem --tom-%s", n)
		}
		contem(t, string(design), "tom-"+n+`: "`+string(m[1])+`"`)
		contem(t, string(css),
			".tom-"+n+" { background: var(--tom-"+n+"); }",
			".onda:has(> .onda-tom-"+n+") { border-left-color: var(--tom-"+n+"); }")
	}
	// Sem literal solto: o hex de cada tom aparece uma vez só, na declaração do token.
	for _, hex := range []string{"#2B6CB0", "#B7791F", "#2F855A", "#9B2C86"} {
		if n := strings.Count(string(css), hex); n != 1 {
			t.Errorf("input.css tem %s %d vezes, quer 1 (o token)", hex, n)
		}
	}
	contem(t, string(design), "proj-chip-0:", "proj-chip-3:", "onda-lim-mr:", "onda-lim-merge:", "onda-filete-0:", "onda-filete-neutro:")
}

// A barra da US com a máquina offline tem um selo "vencido" só, mesmo com o agente e a spec velhos.
func TestUSTemUmVencidoSoNaBarra(t *testing.T) {
	if !(USVista{Agente: AgenteVista{Vencido: true}}).Vencido() || !(USVista{Spec: SpecVista{Tem: true, Vencida: true}}).Vencido() {
		t.Error("agente ou spec vencidos deveriam marcar a US")
	}
	if (USVista{Spec: SpecVista{Vencida: true}}).Vencido() || (USVista{}).Vencido() {
		t.Error("US sem dado vencido (ou sem spec) saiu vencida")
	}

	c := vazia(t, false)
	m := naMaquina(c, "ana", "servidor", "proj", 7, false)
	_, err := c.st.RegistrarSpec(m.ctx, nil, m.u, pastaDaSpec, mrDaSpec, false)
	c.ok(err)
	_, html := c.get("/")
	_, resto, ok := strings.Cut(html, `<summary class="us-sum`)
	if !ok {
		t.Fatalf("sem a barra da US:\n%s", html)
	}
	barra, _, _ := strings.Cut(resto, "</summary>")
	contem(t, barra, "trabalhando", "spec registrada")
	if n := strings.Count(barra, ">vencido</span>"); n != 1 {
		t.Errorf("a barra da US tem %d selos vencido, quer 1:\n%s", n, barra)
	}
	// O corpo da US segue dizendo qual dado é velho: o da spec continua na linha dela.
	_, spec, _ := strings.Cut(html, `-spec"><dt>Spec</dt>`)
	spec, _, _ = strings.Cut(spec, "</dd>")
	contem(t, spec, ">vencido</span>")
}

// Tipos de pendência com acento em todo lugar que a pessoa lê, e a nota sem comando de CLI.
func TestTiposDePendenciaAcentuadosESemJargao(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
	u := refs.US{Projeto: "proj", Ref: 7}
	for _, tipo := range []string{"duvida", "autorizacao", "decisao"} {
		_, err := c.st.AbrirPendencia(c.ctx, &co, u, tipo, "pergunta "+tipo, "w")
		c.ok(err)
	}
	for de, para := range map[string]string{"duvida": "dúvida", "autorizacao": "autorização", "decisao": "decisão", "validacao": "validação", "outro": "outro"} {
		if got := rotuloTipo(de); got != para {
			t.Errorf("rotuloTipo(%q) = %q, quer %q", de, got, para)
		}
	}
	_, pends := c.get("/pendencias")
	contem(t, pends, "</svg>dúvida</span>", "</svg>autorização</span>", "</svg>decisão</span>",
		"Em Atuais ficam as pendências esperando sua resposta, das mais recentes para as mais antigas.")
	naoContem(t, pends, "orq pend", "<code>", ">duvida<", ">autorizacao<", ">decisao<")
	_, todos := c.get("/")
	contem(t, todos, "</svg>dúvida</span>")
	naoContem(t, todos, ">duvida<")

	// A página da pendência: tipo acentuado, "espera você" em âmbar e links externos em outra aba.
	c.taiga(u, "Título", "In progress")
	url := "https://github.com/Exemplo/repo/pull/9"
	_, _, err := c.st.AdicionarMR(c.ctx, &co, u, url)
	c.ok(err)
	_, det := c.get("/p/proj/7/2")
	contem(t, det,
		`<span class="selo selo-tipo">autorização</span> <span class="selo selo-aviso-forte"><svg class="ic" aria-hidden="true"><use href="#i-user"/></svg>espera você</span>`,
		`<a href="https://taiga.exemplo/project/proj/us/7" target="_blank" rel="noopener noreferrer">TG-7<svg class="ic ic-p" aria-hidden="true"><use href="#i-externo"/></svg></a>`,
		`<a href="`+url+`" target="_blank" rel="noopener noreferrer">`)
	naoContem(t, det, ">autorizacao<", "selo-aberta")
	if n := strings.Count(det, `target="_blank"`); n != 2 {
		t.Errorf("links externos em outra aba ×%d, quer 2 (Taiga e MR)", n)
	}
	w := c.f.faz(req{metodo: "POST", caminho: "/p/proj/7/2/responder", corpo: "texto=sim"})
	if w.Code != 303 {
		t.Fatalf("responder = %d", w.Code)
	}
	_, det = c.get("/p/proj/7/2")
	contem(t, det, `<span class="selo selo-ok"><svg class="ic" aria-hidden="true"><use href="#i-check"/></svg>respondida</span>`)
	naoContem(t, det, "espera você")
}

// "Como ler" vem recolhida e só explica os selos da tela: nada de MR na aba Pendências.
func TestLegendaRecolhidaEContextual(t *testing.T) {
	c := vazia(t, false)
	c.coord("alfa", "wA:p1", "proj", 7, "")
	legenda := func(caminho string) string {
		t.Helper()
		_, html := c.get(caminho)
		_, resto, ok := strings.Cut(html, `<details id="legenda-como-ler" class="rail-bloco legenda-bloco">`)
		if !ok {
			t.Fatalf("%s sem a legenda recolhível (ou servida aberta):\n%s", caminho, html)
		}
		l, _, _ := strings.Cut(resto, "</details>")
		contem(t, l, `<summary class="rail-t legenda-sum">`, "<h2>Como ler</h2>", ">vencido</span>")
		return l
	}
	todos := legenda("/")
	contem(t, todos, "esperam você", "pipeline falhou", "MR espera merge", "MR pronta", "concluída", "desconhecido")
	pend := legenda("/pendencias")
	contem(t, pend, "respondida", "sem coordenador", "[sem detalhe]")
	naoContem(t, pend, "MR", "pipeline", "merge", "concluída")

	// O /vivo não toca na legenda: aberta pela pessoa, continua aberta.
	_, vivo, _ := c.vivo(queryDaPagina(t, c, "/"), "/")
	naoContem(t, vivo, "legenda", "Como ler")
}

// A onda aberta não repete o coordenador (ele já está na barra), e a contagem de máquinas do
// cabeçalho leva o sinal de alerta quando alguma está offline.
func TestPolimentosDaBarraEDoCabecalho(t *testing.T) {
	c := vazia(t, false)
	m := naMaquina(c, "ana", "laptop", "proja", 1, true)
	_, html := c.get("/")
	trecho := daOnda(t, html, m.onda.ID)
	if n := strings.Count(trecho, "coord-laptop"); n != 1 {
		t.Errorf("o coordenador aparece %d vezes na onda, quer 1 (só na barra):\n%s", n, trecho)
	}
	naoContem(t, trecho, "Coordenador <b>", "modelo-coord")
	contem(t, html, `<span class="maq-n" id="maq-n">1/1</span>`)
	naoContem(t, html, "maq-n-alerta")

	naMaquina(c, "ana", "servidor", "projb", 2, false)
	_, html = c.get("/")
	contem(t, html, `<span class="maq-n maq-n-alerta" id="maq-n"><svg class="ic" aria-hidden="true"><use href="#i-alerta"/></svg>1/2</span>`)
	_, vivo, _ := c.vivo(queryDaPagina(t, c, "/"), "/")
	contem(t, vivo, `<span class="maq-n maq-n-alerta" id="maq-n" hx-swap-oob="true"><svg class="ic" aria-hidden="true"><use href="#i-alerta"/></svg>1/2</span>`)
}

// Higiene do input.css: nenhuma regra repetida no mesmo contexto, o navy por token e o foco dos
// painéis brancos do cabeçalho em laranja-texto.
func TestInputCSSSemRegraDuplicada(t *testing.T) {
	b, err := os.ReadFile("frontend/input.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	vistas := map[string]bool{}
	var pilha []string
	for _, m := range regexp.MustCompile(`([^{};]+)\{|\}`).FindAllStringSubmatch(css, -1) {
		if m[0] == "}" {
			if len(pilha) > 0 {
				pilha = pilha[:len(pilha)-1]
			}
			continue
		}
		sel := strings.Join(strings.Fields(m[1]), " ")
		if strings.HasPrefix(sel, "@") {
			pilha = append(pilha, sel)
			continue
		}
		chave := strings.Join(pilha, " | ") + " || " + sel
		if vistas[chave] {
			t.Errorf("regra repetida no input.css: %s", chave)
		}
		vistas[chave] = true
		pilha = append(pilha, "")
	}
	if len(vistas) < 300 {
		t.Fatalf("só %d regras lidas: o teste não está vendo o arquivo todo", len(vistas))
	}
	contem(t, css, ".marca img { border-radius: .5rem; background: var(--navy); }", ".maq-painel { --cab-foco: var(--laranja-texto);")
	naoContem(t, css, "#0e2a45", "--cab-foco: #0A5E88")
	for _, sel := range []string{".nota {", ".ordem-nota {", ".rail-nota {", ".legenda dd {"} {
		_, resto, _ := strings.Cut(css, "\n"+sel)
		regra, _, _ := strings.Cut(resto, "}")
		if !strings.Contains(regra, "text-wrap: pretty") {
			t.Errorf("%s sem text-wrap: pretty", sel)
		}
	}
}
