package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// TestCentralPaneCasoReal436 cobre CA1 e CA2 com os dados reais da reprodução da onda #436:
// coordenador "roadmap-orq", onda com nome "roadmap-2e" e título "Roadmap 2E e retomada de agentes",
// pane no Herdr com rótulo "roadmap-2e".
func TestCentralPaneCasoReal436(t *testing.T) {
	c := vazia(t, false)
	co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "roadmap-orq", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	c.ok(err)
	o, err := c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{
		Titulo: "Roadmap 2E e retomada de agentes",
		Nome:   "roadmap-2e",
		US:     []refs.US{{Projeto: "orq", Ref: 150}},
	})
	c.ok(err)
	c.herdr(map[string]central.PaneHerdr{
		"wA:p1": {Status: "idle", Agente: "claude", Nome: "roadmap-2e", Rotulo: "roadmap-2e", WorkspaceID: "wA"},
	})

	// 1. Cartão na Central (/)
	code, html := c.get("/")
	if code != 200 {
		t.Fatalf("GET / = %d", code)
	}
	cartao := daOnda(t, html, o.ID)
	contem(t, cartao,
		"Roadmap 2E e retomada de agentes",
		`<use href="#i-user"/></svg>roadmap-2e</span>`,
	)
	naoContem(t, cartao,
		`<use href="#i-user"/></svg>roadmap-orq</span>`,
		"pane indisponível",
		"sem rótulo",
		"wA:p1",
		"coord-meta",
	)

	// 2. Atualização parcial (/vivo)
	q := queryDaPagina(t, c, "/")
	code, vivo, _ := c.vivo(q, "/")
	if code != 200 {
		t.Fatalf("GET /vivo = %d", code)
	}
	contem(t, vivo,
		fmt.Sprintf(`id="onda-%d-barra"`, o.ID),
		`hx-swap-oob="true"`,
		`<use href="#i-user"/></svg>roadmap-2e</span>`,
	)
	naoContem(t, vivo, `<use href="#i-user"/></svg>roadmap-orq</span>`, "wA:p1")

	// 3. Detalhe da onda (/onda/{id}): mesma identificação ao lado do ícone + chave estável separada.
	code, det := c.get(fmt.Sprintf("/onda/%d", o.ID))
	if code != 200 {
		t.Fatalf("GET /onda/%d = %d", o.ID, code)
	}
	mainDet := doMain(det)
	contem(t, mainDet,
		"Roadmap 2E e retomada de agentes",
		`<use href="#i-user"/></svg>roadmap-2e</span>`,
		`<span class="rot">coordenador</span> roadmap-orq`,
	)
	naoContem(t, mainDet,
		`<use href="#i-user"/></svg>roadmap-orq</span>`,
		"pane indisponível",
		"sem rótulo",
		"wA:p1",
	)

	// 4. Controle adverso CA2: filtros, mensagens e histórico preservam a chave estável "roadmap-orq".
	_, err = c.st.AbrirPendencia(c.ctx, &co, refs.US{Projeto: "orq", Ref: 150}, "duvida", "Pergunta 436", "wA:p2")
	c.ok(err)
	code, pendHTML := c.get("/pendencias?coord=roadmap-orq")
	if code != 200 {
		t.Fatalf("GET /pendencias?coord=roadmap-orq = %d", code)
	}
	contem(t, pendHTML, "Pergunta 436", `<option value="roadmap-orq" selected>roadmap-orq</option>`)

	w := c.f.faz(req{
		metodo:  "POST",
		caminho: fmt.Sprintf("/onda/%d/mensagens", o.ID),
		corpo:   url.Values{"texto": {"Mensagem de teste CA2"}}.Encode(),
	})
	if w.Code != 303 && w.Code != 200 {
		t.Fatalf("POST /onda/%d/mensagens = %d: %s", o.ID, w.Code, corpo(w))
	}
	evts, err := c.st.Diario(c.ctx, nil, central.FiltroDiario{Coord: "roadmap-orq", OndaID: o.ID})
	c.ok(err)
	if len(evts) == 0 {
		t.Fatalf("diário por coord=roadmap-orq veio vazio")
	}
}

// TestCentralPaneCoordenadorCompartilhadoETrocaRotulo cobre CA3:
// duas ondas do mesmo coordenador distinguem o nome próprio de cada onda do rótulo atual do pane,
// e abrir/encerrar a mais recente atualiza o rótulo no cartão, no /vivo e no detalhe.
func TestCentralPaneCoordenadorCompartilhadoETrocaRotulo(t *testing.T) {
	c := vazia(t, false)
	ana := daAna(t, c.ctx, c.st)
	co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "roadmap-orq", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	c.ok(err)
	oAlfa, err := c.st.CriarOnda(ana, co, central.NovaOnda{
		Titulo: "Onda alfa descritiva",
		Nome:   "onda-alfa",
		US:     []refs.US{{Projeto: "orq", Ref: 10}},
	})
	c.ok(err)
	oBeta, err := c.st.CriarOnda(ana, co, central.NovaOnda{
		Titulo: "Onda beta descritiva",
		Nome:   "onda-beta",
		US:     []refs.US{{Projeto: "orq", Ref: 11}},
	})
	c.ok(err)

	// Pane no Herdr está com o rótulo da onda mais recente (onda-beta).
	pEsp, err := c.st.PaneEsperadoDe(c.ctx, "roadmap-orq")
	c.ok(err)
	if pEsp == nil || pEsp.Nome != "onda-beta" {
		t.Fatalf("PaneEsperadoDe antes de encerrar = %+v, quer onda-beta", pEsp)
	}
	c.herdr(map[string]central.PaneHerdr{
		"wA:p1": {Status: "idle", Agente: "claude", Nome: "onda-beta", Rotulo: "onda-beta", WorkspaceID: "wA"},
	})

	_, html := c.get("/")
	cartaoAlfa := daOnda(t, html, oAlfa.ID)
	cartaoBeta := daOnda(t, html, oBeta.ID)
	contem(t, cartaoBeta, `<use href="#i-user"/></svg>onda-beta</span>`, "Onda beta descritiva")
	naoContem(t, cartaoBeta, `<span class="rot">onda</span> onda-beta`)
	contem(t, cartaoAlfa,
		`<use href="#i-user"/></svg>onda-beta</span>`,
		`<span class="rot">onda</span> onda-alfa`,
		"Onda alfa descritiva",
	)

	// Detalhe de onda-alfa distingue rótulo atual do pane, nome da onda e chave do coordenador.
	_, detAlfa := c.get(fmt.Sprintf("/onda/%d", oAlfa.ID))
	contem(t, doMain(detAlfa),
		`<use href="#i-user"/></svg>onda-beta</span>`,
		`<span class="rot">onda</span> onda-alfa`,
		`<span class="rot">coordenador</span> roadmap-orq`,
	)

	// Captura query do /vivo antes de encerrar onda-beta.
	q := queryDaPagina(t, c, "/")

	// Encerra a onda mais recente (onda-beta): PaneEsperadoDe volta para onda-alfa e o Herdr é atualizado.
	_, err = c.st.EncerrarOnda(ana, "roadmap-orq", oBeta.ID)
	c.ok(err)
	pEsp, err = c.st.PaneEsperadoDe(c.ctx, "roadmap-orq")
	c.ok(err)
	if pEsp == nil || pEsp.Nome != "onda-alfa" {
		t.Fatalf("PaneEsperadoDe após encerrar beta = %+v, quer onda-alfa", pEsp)
	}
	c.herdr(map[string]central.PaneHerdr{
		"wA:p1": {Status: "idle", Agente: "claude", Nome: "onda-alfa", Rotulo: "onda-alfa", WorkspaceID: "wA"},
	})

	// /vivo atualiza a barra de onda-alfa para onda-alfa (sem divergência).
	_, vivo, _ := c.vivo(q, "/")
	contem(t, vivo, fmt.Sprintf(`id="onda-%d-barra"`, oAlfa.ID), `<use href="#i-user"/></svg>onda-alfa</span>`)
	naoContem(t, vivo, `<span class="rot">onda</span> onda-alfa`)

	// Cartão e detalhe de onda-alfa agora mostram onda-alfa sem divergência.
	_, html2 := c.get("/")
	cartaoAlfa2 := daOnda(t, html2, oAlfa.ID)
	contem(t, cartaoAlfa2, `<use href="#i-user"/></svg>onda-alfa</span>`)
	naoContem(t, cartaoAlfa2, `<span class="rot">onda</span> onda-alfa`, "onda-beta")

	// Detalhe da onda encerrada (onda-beta) mostra rótulo atual do pane (onda-alfa) distinguindo onda-beta.
	_, detBetaEnc := c.get(fmt.Sprintf("/onda/%d", oBeta.ID))
	contem(t, doMain(detBetaEnc),
		`<use href="#i-user"/></svg>onda-alfa</span>`,
		`<span class="rot">onda</span> onda-beta`,
		`<span class="rot">coordenador</span> roadmap-orq`,
	)
}

// TestCentralPaneAusenciaDadosERegistroAntigo cobre CA4:
// nomes iguais, sem pane, sem sessão, pane ausente, rótulo vazio ou só espaços (nunca agente/aba),
// erro de coleta no Herdr, máquina offline e registro antigo sem nome.
func TestCentralPaneAusenciaDadosERegistroAntigo(t *testing.T) {
	t.Run("nomes iguais sem duplicacao", func(t *testing.T) {
		c := vazia(t, false)
		co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "alfa", Pane: "wA:p1", Projeto: "orq"})
		c.ok(err)
		o, err := c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Trabalho alfa", Nome: "alfa", US: []refs.US{{Projeto: "orq", Ref: 1}}})
		c.ok(err)
		c.herdr(map[string]central.PaneHerdr{"wA:p1": {Status: "idle", Rotulo: "alfa", WorkspaceID: "wA"}})

		_, html := c.get("/")
		cartao := daOnda(t, html, o.ID)
		contem(t, cartao, `<use href="#i-user"/></svg>alfa</span>`)
		naoContem(t, cartao, "pane indisponível", "sem rótulo", `<span class="rot">onda</span>`, `<span class="rot">coordenador</span>`)

		_, det := c.get(fmt.Sprintf("/onda/%d", o.ID))
		mainDet := doMain(det)
		contem(t, mainDet, `<use href="#i-user"/></svg>alfa</span>`)
		naoContem(t, mainDet, `<span class="rot">onda</span>`, `<span class="rot">coordenador</span>`, "pane indisponível")
	})

	t.Run("sem pane e sem sessao", func(t *testing.T) {
		c := vazia(t, false)
		ana := daAna(t, c.ctx, c.st)
		coSemPane, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-sp", Projeto: "orq"})
		c.ok(err)
		oSP, err := c.st.CriarOnda(ana, coSemPane, central.NovaOnda{Titulo: "Sem pane", Nome: "onda-sem-pane", US: []refs.US{{Projeto: "orq", Ref: 2}}})
		c.ok(err)

		coSemSessao, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-ss", Pane: "wA:p2", Projeto: "orq"})
		c.ok(err)
		oSS, err := c.st.CriarOnda(ana, coSemSessao, central.NovaOnda{Titulo: "Sem sessão", Nome: "onda-sem-sessao", US: []refs.US{{Projeto: "orq", Ref: 3}}})
		c.ok(err)

		_, html := c.get("/")
		contem(t, daOnda(t, html, oSP.ID), `<use href="#i-user"/></svg>onda-sem-pane</span>`, "pane indisponível")
		contem(t, daOnda(t, html, oSS.ID), `<use href="#i-user"/></svg>onda-sem-sessao</span>`, "pane indisponível")
	})

	t.Run("rotulo vazio ou espacos nunca usa agente nem aba", func(t *testing.T) {
		c := vazia(t, false)
		ana := daAna(t, c.ctx, c.st)
		co1, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-vazio", Pane: "wA:p1", Projeto: "orq"})
		c.ok(err)
		o1, err := c.st.CriarOnda(ana, co1, central.NovaOnda{Titulo: "Sem rótulo", Nome: "onda-vazia", US: []refs.US{{Projeto: "orq", Ref: 4}}})
		c.ok(err)
		co2, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-espacos", Pane: "wA:p2", Projeto: "orq"})
		c.ok(err)
		o2, err := c.st.CriarOnda(ana, co2, central.NovaOnda{Titulo: "Só espaços", Nome: "onda-espacos", US: []refs.US{{Projeto: "orq", Ref: 5}}})
		c.ok(err)
		c.ok(c.st.GravarCache(c.ctx, central.FonteHerdr, "", central.SessaoHerdr{
			Workspaces: map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}},
			Tabs:       map[string]central.TabHerdr{"wA:t1": {Rotulo: "aba-secreta"}},
			Panes: map[string]central.PaneHerdr{
				"wA:p1": {Status: "idle", Agente: "claude", Nome: "agente-secreto-1", Rotulo: "", WorkspaceID: "wA", TabID: "wA:t1"},
				"wA:p2": {Status: "idle", Agente: "claude", Nome: "agente-secreto-2", Rotulo: "   \t  ", WorkspaceID: "wA", TabID: "wA:t1"},
			},
		}, nil))

		_, html := c.get("/")
		c1 := daOnda(t, html, o1.ID)
		contem(t, c1, `<use href="#i-user"/></svg>onda-vazia</span>`, "sem rótulo")
		naoContem(t, c1, "agente-secreto-1", "aba-secreta", "Assistente")

		c2 := daOnda(t, html, o2.ID)
		contem(t, c2, `<use href="#i-user"/></svg>onda-espacos</span>`, "sem rótulo")
		naoContem(t, c2, "agente-secreto-2", "aba-secreta", "Assistente")

		_, det1 := c.get(fmt.Sprintf("/onda/%d", o1.ID))
		contem(t, doMain(det1), `<use href="#i-user"/></svg>onda-vazia</span>`, "sem rótulo", `<span class="rot">coordenador</span> coord-vazio`)
		naoContem(t, doMain(det1), "agente-secreto-1", "aba-secreta")
	})

	t.Run("erro de coleta no Herdr nao apresenta dado antigo como atual", func(t *testing.T) {
		c := vazia(t, false)
		co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-err", Pane: "wA:p1", Projeto: "orq"})
		c.ok(err)
		o, err := c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Com erro", Nome: "onda-atual", US: []refs.US{{Projeto: "orq", Ref: 6}}})
		c.ok(err)
		c.herdr(map[string]central.PaneHerdr{"wA:p1": {Status: "idle", Rotulo: "rotulo-antigo", WorkspaceID: "wA"}})
		c.ok(c.st.GravarCache(c.ctx, central.FonteHerdr, "", nil, &central.Erro{Codigo: "falha_comando", Mensagem: "socket"}))

		_, html := c.get("/")
		cartao := daOnda(t, html, o.ID)
		contem(t, cartao, `<use href="#i-user"/></svg>onda-atual</span>`, "pane indisponível")
		naoContem(t, cartao, "rotulo-antigo")
	})

	t.Run("registro antigo sem nome usa coordenador", func(t *testing.T) {
		c := vazia(t, false)
		co, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-legado", Pane: "wA:p9", Projeto: "orq"})
		c.ok(err)
		o, err := c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Onda Antiga Sem Nome", US: []refs.US{{Projeto: "orq", Ref: 7}}})
		c.ok(err)
		c.herdr(map[string]central.PaneHerdr{})

		_, html := c.get("/")
		cartao := daOnda(t, html, o.ID)
		contem(t, cartao, `<use href="#i-user"/></svg>coord-legado</span>`, "pane indisponível")

		_, det := c.get(fmt.Sprintf("/onda/%d", o.ID))
		mainDet := doMain(det)
		contem(t, mainDet, `<use href="#i-user"/></svg>coord-legado</span>`, "pane indisponível")
		naoContem(t, mainDet, `<span class="rot">coordenador</span> coord-legado`)
	})
}

// TestCentralPaneIsolamentoMaquinasEUsuarios cobre o invariante de não inferir rótulos de outra máquina
// nem de máquina offline, e de não cruzar rótulos entre usuários.
func TestCentralPaneIsolamentoMaquinasEUsuarios(t *testing.T) {
	c := vazia(t, false)
	uAna, err := c.st.GarantirUsuario(c.ctx, "ana", "Ana")
	c.ok(err)
	ctxM1 := central.ComMaquina(central.ComUsuario(c.ctx, uAna), central.MaquinaLocal{Chave: "chave-m1", Hostname: "maq-1"})
	ctxM2 := central.ComMaquina(central.ComUsuario(c.ctx, uAna), central.MaquinaLocal{Chave: "chave-m2", Hostname: "maq-2"})
	_, err = c.st.PulsarMaquina(ctxM1)
	c.ok(err)
	_, err = c.st.PulsarMaquina(ctxM2)
	c.ok(err)

	// Coordenador registrado em maq-1 com pane w1:p1 e em maq-2 sem pane.
	co1, err := c.st.RegistrarCoord(ctxM1, central.Registro{Nome: "coord-multi", Pane: "w1:p1", Projeto: "orq"})
	c.ok(err)
	o1, err := c.st.CriarOnda(ctxM1, co1, central.NovaOnda{Titulo: "Onda na M1", Nome: "onda-m1", US: []refs.US{{Projeto: "orq", Ref: 21}}})
	c.ok(err)
	c.ok(c.st.GravarCache(ctxM1, central.FonteHerdr, "", central.SessaoHerdr{
		Panes: map[string]central.PaneHerdr{"w1:p1": {Status: "idle", Rotulo: "rotulo-m1", WorkspaceID: "w1"}},
	}, nil))

	// Em maq-2, cria onda com o mesmo coordenador sem pane registrado em maq-2.
	co2, err := c.st.RegistrarCoord(ctxM2, central.Registro{Nome: "coord-multi", Projeto: "orq"})
	c.ok(err)
	o2, err := c.st.CriarOnda(ctxM2, co2, central.NovaOnda{Titulo: "Onda na M2", Nome: "onda-m2", US: []refs.US{{Projeto: "orq", Ref: 22}}})
	c.ok(err)

	_, html := c.get("/")
	contem(t, daOnda(t, html, o1.ID), `<use href="#i-user"/></svg>rotulo-m1</span>`)
	cartaoM2 := daOnda(t, html, o2.ID)
	contem(t, cartaoM2, `<use href="#i-user"/></svg>onda-m2</span>`, "pane indisponível")
	naoContem(t, cartaoM2, "rotulo-m1")

	// Máquina offline não apresenta rótulo antigo como atual.
	agora := c.st.Now
	c.st.Now = func() time.Time { return agora().Add(10 * time.Minute) }
	t.Cleanup(func() { c.st.Now = agora })
	_, htmlOff := c.get("/")
	cartaoM1Off := daOnda(t, htmlOff, o1.ID)
	contem(t, cartaoM1Off, `<use href="#i-user"/></svg>onda-m1</span>`, "pane indisponível")
	naoContem(t, cartaoM1Off, "rotulo-m1")

	// Isolamento de usuários: onda encerrada da Ana não herda rótulo do pane do Bruno que assumiu o nome do coordenador.
	c.st.Now = agora
	_, err = c.st.PulsarMaquina(ctxM1)
	c.ok(err)
	_, err = c.st.EncerrarOnda(ctxM1, "coord-multi", o1.ID)
	c.ok(err)
	_, err = c.st.EncerrarOnda(ctxM2, "coord-multi", o2.ID)
	c.ok(err)

	uBruno, err := c.st.GarantirUsuario(c.ctx, "bruno", "Bruno")
	c.ok(err)
	ctxBruno := central.ComMaquina(central.ComUsuario(c.ctx, uBruno), central.MaquinaLocal{Chave: "chave-bruno", Hostname: "maq-bruno"})
	_, err = c.st.PulsarMaquina(ctxBruno)
	c.ok(err)
	_, err = c.st.RegistrarCoord(ctxBruno, central.Registro{Nome: "coord-multi", Pane: "wB:p1", Projeto: "orq"})
	c.ok(err)
	c.ok(c.st.GravarCache(ctxBruno, central.FonteHerdr, "", central.SessaoHerdr{
		Panes: map[string]central.PaneHerdr{"wB:p1": {Status: "idle", Rotulo: "rotulo-do-bruno", WorkspaceID: "wB"}},
	}, nil))

	_, detAnaEnc := c.get(fmt.Sprintf("/onda/%d", o1.ID))
	mainDet := doMain(detAnaEnc)
	contem(t, mainDet, `<use href="#i-user"/></svg>onda-m1</span>`, "pane indisponível")
	naoContem(t, mainDet, "rotulo-do-bruno")
}

// TestCentralPaneEscapeTextoLongoEContratoJSON cobre CA5:
// texto HTML escapado, rótulo longo, concordância inicial / /vivo / detalhe e contrato JSON preservado.
func TestCentralPaneEscapeTextoLongoEContratoJSON(t *testing.T) {
	c := vazia(t, false)
	ana := daAna(t, c.ctx, c.st)
	co1, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-xss", Pane: "wA:p1", Projeto: "orq"})
	c.ok(err)
	oXSS, err := c.st.CriarOnda(ana, co1, central.NovaOnda{Titulo: "Onda XSS", Nome: "onda-xss", US: []refs.US{{Projeto: "orq", Ref: 31}}})
	c.ok(err)

	co2, err := c.st.RegistrarCoord(c.ctx, central.Registro{Nome: "coord-longo", Pane: "wA:p2", Projeto: "orq"})
	c.ok(err)
	oLongo, err := c.st.CriarOnda(ana, co2, central.NovaOnda{Titulo: "Onda Longa", Nome: "onda-longa", US: []refs.US{{Projeto: "orq", Ref: 32}}})
	c.ok(err)

	rotuloXSS := `<script>alert("xss")</script>`
	rotuloLongo := strings.Repeat("rotulo-muito-longo-", 6) + "fim"
	c.herdr(map[string]central.PaneHerdr{
		"wA:p1": {Status: "idle", Rotulo: rotuloXSS, WorkspaceID: "wA"},
		"wA:p2": {Status: "idle", Rotulo: rotuloLongo, WorkspaceID: "wA"},
	})

	_, html := c.get("/")
	cXSS := daOnda(t, html, oXSS.ID)
	contem(t, cXSS, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`)
	naoContem(t, cXSS, `<script>alert`, "wA:p1")
	contem(t, daOnda(t, html, oLongo.ID), rotuloLongo)

	q := queryDaPagina(t, c, "/")
	_, vivo, _ := c.vivo(q, "/")
	contem(t, vivo, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`, rotuloLongo)
	naoContem(t, vivo, `<script>alert`, "wA:p1", "wA:p2")

	_, detXSS := c.get(fmt.Sprintf("/onda/%d", oXSS.ID))
	contem(t, doMain(detXSS), `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`)
	naoContem(t, doMain(detXSS), `<script>alert`, "wA:p1")

	_, detLongo := c.get(fmt.Sprintf("/onda/%d", oLongo.ID))
	contem(t, doMain(detLongo), rotuloLongo, strconv.FormatInt(oLongo.ID, 10))

	// Contrato JSON do Snapshot preservado (projeção de apresentação não vaza no JSON).
	snap, err := c.st.Snapshot(c.ctx, false)
	c.ok(err)
	raw, err := json.Marshal(snap)
	c.ok(err)
	if strings.Contains(string(raw), "PaneCoordWeb") || strings.Contains(string(raw), `"rotulo"`) {
		t.Fatalf("JSON do snapshot não deve expor projeção interna nem campo rotulo: %s", string(raw))
	}
}
