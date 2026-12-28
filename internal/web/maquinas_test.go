package web

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

type cenaMaquina struct {
	*cena
	ctx  context.Context
	m    central.Maquina
	onda central.Onda
	u    refs.US
}

// naMaquina monta, para a pessoa, uma máquina com uma onda de uma US num pane, com o Herdr e o
// Taiga lidos agora. Offline: o último heartbeat é de dez minutos atrás.
func naMaquina(c *cena, usuario, nome, projeto string, ref int, online bool) cenaMaquina {
	c.t.Helper()
	u, err := c.st.GarantirUsuario(c.ctx, usuario, usuario)
	c.ok(err)
	ctx := central.ComMaquina(central.ComUsuario(c.ctx, u), central.MaquinaLocal{Chave: "chave-" + usuario + nome, Hostname: nome})
	agora := c.st.Now
	if !online {
		c.st.Now = func() time.Time { return agora().Add(-10 * time.Minute) }
	}
	p, err := c.st.PulsarMaquina(ctx)
	c.st.Now = agora
	c.ok(err)
	co, err := c.st.RegistrarCoord(ctx, central.Registro{Nome: "coord-" + nome, Pane: "wSEGREDO:p1", Workspace: "wsSEGREDO", Projeto: projeto})
	c.ok(err)
	us := refs.US{Projeto: projeto, Ref: ref}
	o, err := c.st.CriarOnda(ctx, co, central.NovaOnda{Titulo: "Onda em " + nome, US: []refs.US{us}})
	c.ok(err)
	pane := "wSEGREDO:p1"
	_, _, err = c.st.AtualizarStatus(ctx, &co, us, central.MudancaStatus{Status: "exec", Pane: &pane})
	c.ok(err)
	c.ok(c.st.GravarCache(ctx, central.FonteHerdr, "", central.SessaoHerdr{
		Panes:      map[string]central.PaneHerdr{pane: {Status: "working", WorkspaceID: "wsSEGREDO", Nome: "paneSEGREDO"}},
		Workspaces: map[string]central.WorkspaceHerdr{}}, nil))
	c.taiga(us, "Título", "In progress")
	return cenaMaquina{cena: c, ctx: ctx, m: p.Maquina, onda: o, u: us}
}

// daOnda é o trecho do HTML de uma onda na Central.
func daOnda(t *testing.T, html string, id int64) string {
	t.Helper()
	_, resto, ok := strings.Cut(html, `id="onda-`+strconv.FormatInt(id, 10)+`"`)
	if !ok {
		t.Fatalf("a onda %d não está na página", id)
	}
	trecho, _, _ := strings.Cut(resto, `<details class="onda" `)
	trecho, _, _ = strings.Cut(trecho, `<aside class="rail"`)
	return trecho
}

func TestSeloDaMaquinaEVencidoSeOffline(t *testing.T) {
	c := vazia(t, false)
	ligada := naMaquina(c, "ana", "laptop", "proja", 1, true)
	desligada := naMaquina(c, "ana", "servidor", "projb", 2, false)
	code, html := c.get("/")
	if code != 200 {
		t.Fatalf("GET / = %d", code)
	}
	on, off := daOnda(t, html, ligada.onda.ID), daOnda(t, html, desligada.onda.ID)
	// Na barra da onda a máquina é um marcador compacto, sem o selo âmbar (US #137): a linha de
	// situação já destaca a que está offline.
	contem(t, on, `class="maq-marca"`, `title="máquina onde a onda executa: online"`, "laptop</span>")
	naoContem(t, on, "vencido", "selo-maquina", "offline")
	contem(t, off, `class="maq-marca maq-marca-off"`, "servidor · offline</span>", "vencido")
	naoContem(t, off, "selo-maquina")
	contem(t, html, "1 onda em máquina offline, com dados vencidos")
	// Do Herdr, só o estado: nem pane nem workspace.
	naoContem(t, html, "SEGREDO")
	// O diário da onda leva o selo e também não os mostra.
	_, diario := c.get("/onda/" + strconv.FormatInt(desligada.onda.ID, 10))
	contem(t, diario, "servidor · offline")
	naoContem(t, diario, "SEGREDO")
}

func TestListaDeMaquinasNoCabecalho(t *testing.T) {
	c := vazia(t, false)
	naMaquina(c, "ana", "laptop", "proja", 1, true)
	naMaquina(c, "ana", "servidor", "projb", 2, false)
	naMaquina(c, "bia", "mesa-da-bia", "projc", 3, true)
	for _, caminho := range []string{"/", "/pendencias", "/pendencias?aba=historico", "/tokens"} {
		_, html := c.get(caminho)
		cab, _, _ := strings.Cut(html, "</header>")
		contem(t, cab, "cab-maquinas", "1/2", "laptop", "servidor", "offline", `href="/maquinas"`)
		naoContem(t, cab, "mesa-da-bia", "maq-dono", "SEGREDO")
	}
	// O Gerente vê as de todos, agrupadas por usuário.
	c.f.cookie = sessaoGerente(c, "gil")
	_, html := c.get("/")
	cab, _, _ := strings.Cut(html, "</header>")
	contem(t, cab, "2/3", "mesa-da-bia", "maq-dono")
	if a, b := strings.Index(cab, ">ana<"), strings.Index(cab, ">bia<"); a < 0 || b < a || strings.Index(cab, "mesa-da-bia") < b {
		t.Errorf("grupos fora de ordem: %s", cab)
	}
}

func TestRenomearMaquinaPelaWeb(t *testing.T) {
	c := vazia(t, false)
	a := naMaquina(c, "ana", "laptop", "proja", 1, true)
	naMaquina(c, "ana", "servidor", "projb", 2, false)
	bia := naMaquina(c, "bia", "mesa", "projc", 3, true)
	code, html := c.get("/maquinas")
	caminho := "/maquinas/" + strconv.FormatInt(a.m.ID, 10) + "/nome"
	if code != 200 {
		t.Fatalf("GET /maquinas = %d", code)
	}
	contem(t, html, `action="`+caminho+`"`, "laptop", "servidor")
	// O renomear vem recolhido (US #138): um <details> fechado por máquina própria, com Salvar e Cancelar.
	contem(t, html, `<details class="maq-renomear"><summary class="btn btn-sm">Renomear</summary>`, `<span class="campo-rot">Novo nome de laptop</span>`,
		`<button type="submit" class="btn btn-sm btn-primary">Salvar</button><a class="btn btn-sm" href="/maquinas">Cancelar</a>`)
	naoContem(t, html, "<details open", `maq-renomear" open`)
	// Cada máquina diz as ondas abertas que executam nela, com link para o diário.
	contem(t, html, `<span class="maq-ondas-n">1 onda aberta:</span> <a class="pend-onda" href="/onda/`+strconv.FormatInt(a.onda.ID, 10)+`" title="Onda em laptop">#`+strconv.FormatInt(a.onda.ID, 10)+` · Onda em laptop</a>`)
	naoContem(t, html, "Onda em mesa", "/onda/"+strconv.FormatInt(bia.onda.ID, 10)+`"`)
	naoContem(t, html, "mesa", "SEGREDO")
	post := func(caminho, nome string) (int, string) {
		w := c.f.faz(req{metodo: "POST", caminho: caminho, corpo: form(url.Values{"nome": {nome}})})
		return w.Code, corpo(w)
	}
	if code, _ := post(caminho, "estação"); code != 303 {
		t.Fatalf("renomear = %d", code)
	}
	if code, html := post(caminho, "servidor"); code != 409 || !strings.Contains(html, "já tem uma máquina") {
		t.Fatalf("nome repetido = %d %s", code, html)
	}
	if code, _ := post("/maquinas/"+strconv.FormatInt(bia.m.ID, 10)+"/nome", "x"); code != 404 {
		t.Fatalf("máquina alheia = %d", code)
	}
	_, html = c.get("/")
	contem(t, daOnda(t, html, a.onda.ID), "estação</span>")
	// O Gerente vê a máquina alheia, sem formulário, e não a renomeia.
	c.f.cookie = sessaoGerente(c, "gil")
	_, html = c.get("/maquinas")
	contem(t, html, "mesa", "estação")
	naoContem(t, html, `action="`+caminho+`"`)
	if code, _ := post(caminho, "tomada"); code != 403 {
		t.Fatalf("Gerente renomeando = %d", code)
	}
}

// O /vivo leva o estado novo das máquinas ao cabeçalho sem trocar o <details> aberto.
func TestVivoAtualizaAsMaquinas(t *testing.T) {
	c := vazia(t, false)
	naMaquina(c, "ana", "laptop", "proja", 1, true)
	w := c.f.faz(req{metodo: "GET", caminho: "/vivo", cab: map[string]string{"HX-Request": "true", "HX-Current-URL": "http://127.0.0.1:8080/"}})
	html := corpo(w)
	contem(t, html, `id="maq-lista" hx-swap-oob="true"`, `id="maq-n" hx-swap-oob="true"`)
	naoContem(t, html, "<details class=\"cab-maquinas\"")
	w = c.f.faz(req{metodo: "GET", caminho: "/vivo", cab: map[string]string{"HX-Request": "true", "HX-Current-URL": "http://127.0.0.1:8080/pendencias"}})
	contem(t, corpo(w), `id="maq-lista" hx-swap-oob="true"`)
}

// O resumo do topo não anuncia como atual o pipeline nem a MR vencidos de uma máquina offline.
func TestSituacaoNaoContaMRDeMaquinaOffline(t *testing.T) {
	c := vazia(t, false)
	m := naMaquina(c, "ana", "servidor", "projb", 2, false)
	url := "https://github.com/Exemplo/repo/pull/9"
	_, _, err := c.st.AdicionarMR(m.ctx, nil, m.u, url)
	c.ok(err)
	agora := c.st.Now
	c.st.Now = func() time.Time { return agora().Add(-10 * time.Minute) }
	c.ok(c.st.GravarMR(c.ctx, url, central.ValorMR{Estado: "aberta", Pipeline: "falhou"}, nil))
	c.st.Now = agora
	_, html := c.get("/")
	_, resto, ok := strings.Cut(html, `id="situacao"`)
	if !ok {
		t.Fatalf("sem situação: %s", html)
	}
	situacao, _, _ := strings.Cut(resto, "</div>")
	naoContem(t, situacao, "pipeline falhou")
	contem(t, situacao, "1 onda em máquina offline")
}

// O link público serve a última versão lida; com a máquina da onda offline, marcada vencido
// (D20 do épico), sem dizer que máquina é.
func TestPaginaPublicaMarcaVencidoComAMaquinaOffline(t *testing.T) {
	p := publica(t)
	u, err := p.st.GarantirUsuario(p.ctx, "ana", "ana")
	p.ok(err)
	ctx := central.ComMaquina(central.ComUsuario(p.ctx, u), central.MaquinaLocal{Chave: "k", Hostname: "maquinaSEGREDO"})
	agora := p.st.Now
	pulsar := func(atraso time.Duration) {
		p.st.Now = func() time.Time { return agora().Add(-atraso) }
		_, err := p.st.PulsarMaquina(ctx)
		p.st.Now = agora
		p.ok(err)
	}
	pulsar(0)
	r := p.pede("GET", "/s/"+p.codigo)
	if r.code != 200 {
		t.Fatalf("GET = %d", r.code)
	}
	naoContem(t, r.corpo, "vencido")
	pulsar(10 * time.Minute)
	r = p.pede("GET", "/s/"+p.codigo)
	if r.code != 200 {
		t.Fatalf("GET = %d", r.code)
	}
	contem(t, r.corpo, ">vencido<", "spec-corpo")
	naoContem(t, r.corpo, "SEGREDO")
}

// Em /maquinas, a máquina sem onda aberta diz isso, e a onda encerrada não conta (US #138).
func TestMaquinasContamSoOndasAbertas(t *testing.T) {
	c := vazia(t, false)
	a := naMaquina(c, "ana", "laptop", "proja", 1, true)
	co, err := c.st.RegistrarCoord(a.ctx, central.Registro{Nome: "coord-laptop", Pane: "wSEGREDO:p1", Workspace: "wsSEGREDO", Projeto: "proja"})
	c.ok(err)
	segunda, err := c.st.CriarOnda(a.ctx, co, central.NovaOnda{Titulo: "Segunda", US: []refs.US{{Projeto: "proja", Ref: 2}}})
	c.ok(err)
	_, html := c.get("/maquinas")
	contem(t, html, "2 ondas abertas:", `href="/onda/`+strconv.FormatInt(segunda.ID, 10)+`" title="Segunda">`)
	naoContem(t, html, "Nenhuma onda aberta nesta máquina.", "maq-upgrade", "data-copiar")
	c.ok2(c.st.EncerrarOnda(a.ctx, co.Nome, a.onda.ID))
	c.ok2(c.st.EncerrarOnda(a.ctx, co.Nome, segunda.ID))
	_, html = c.get("/maquinas")
	contem(t, html, `<span class="apagado">Nenhuma onda aberta nesta máquina.</span>`)
	naoContem(t, html, "ondas abertas:", "onda aberta:")
}
