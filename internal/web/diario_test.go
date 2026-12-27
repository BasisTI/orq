package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Todo tipo com lista de campos tem título em português: sem ele o diário mostraria o tipo técnico.
func TestTodoTipoDoDiarioTemTitulo(t *testing.T) {
	for tipo := range camposDoDiario {
		if titulosDoDiario[tipo] == "" {
			t.Errorf("tipo %s sem título em titulosDoDiario", tipo)
		}
	}
	for tipo := range titulosDoDiario {
		if _, ok := camposDoDiario[tipo]; !ok {
			t.Errorf("título de %s sem lista de campos", tipo)
		}
	}
}

func partesDe(ev eventoVista) string {
	var b strings.Builder
	for _, p := range ev.Partes {
		fmt.Fprintf(&b, "[%s|%s]", p.Rotulo, p.Texto)
	}
	return b.String()
}

func TestEventosComunsEmPortugues(t *testing.T) {
	mr := "https://gitlab.exemplo.com/grupo/sub/argocd-apps/-/merge_requests/32"
	for _, c := range []struct {
		tipo, raw                      string
		titulo, frase, partes, citacao string
		link                           string
	}{
		{tipo: "revisao.variantes_validadas", raw: `{"lote_id":8,"quantidade":2,"caso":"omitido","evidencia":"omitida"}`, titulo: "Validação de variantes registrada", frase: "Lote 8 · 2 variantes"},
		{tipo: "us.status", raw: `{"de":"exec","para":"rev","status":"rev","papel":"revisao","rodada":2,"modelo":"claude-fable-5-2","esforco":"high","modelo_antes":"gpt-5","pane_id":"wA:p1"}`,
			titulo: "Status da US", frase: "De execução para revisão", partes: "[papel|revisão][rodada|2][modelo|claude-fable-5-2 · high][modelo anterior|gpt-5]"},
		{tipo: "us.status", raw: `{"status":"exec","modelo_executor":"claude-fable-5-2","forcado":true,"motivo":"voltou da revisão"}`,
			titulo: "Status da US", frase: "Continua em execução", partes: "[executor|claude-fable-5-2][|reaberta depois de pronta]", citacao: "voltou da revisão"},
		{tipo: "us.espera", raw: `{"motivo":"Espera a carga corrigida"}`, titulo: "Motivo da espera", frase: "Motivo registrado", citacao: "Espera a carga corrigida"},
		{tipo: "us.espera", raw: `{"limpou":true,"motivo_antes":"Espera a carga","motivo_da_limpeza":"a US saiu de wait (exec)"}`,
			titulo: "Motivo da espera", frase: "Motivo removido", partes: "[era|Espera a carga][porque|a US saiu de wait (exec)]"},
		{tipo: "us.revisao", raw: `{"ciclo":1,"rodada":2,"sha":"abcdef123456","resultado":"devolvida","modelo":"gpt-6.3-astra","esforco":"medium","familia":"gpt","achados":{"bloqueante":1,"serio":2,"menor":0},"causa_retorno":"codigo","observacao":"ajustar validação"}`,
			titulo: "Rodada de revisão", frase: "devolvida", partes: "[ciclo|1][rodada|2][revisor|gpt-6.3-astra · medium][família|gpt][commit|abcdef12][achados|B:1 S:2 M:0][causa|codigo]", citacao: "ajustar validação"},
		{tipo: "us.telemetria", raw: `{"ciclo":1,"rodada":1,"tipo":"bloqueio","chave":"bloq-p1","referencia":"TG-87#P1","causa":"pendencia","observacao":"aguarda decisão"}`,
			titulo: "Marco de telemetria", frase: "bloqueio", partes: "[ciclo|1][rodada|1][ref|TG-87#P1][causa|pendencia]", citacao: "aguarda decisão"},
		{tipo: "mr.estado", raw: `{"url":"` + mr + `","de":"draft","para":"aberta"}`, titulo: "Estado da MR", frase: "De draft para aberta", link: "argocd-apps!32"},
		{tipo: "mr.estado", raw: `{"url":"https://github.com/BasisTI/orq/pull/70","de":null,"para":"mesclada"}`, titulo: "Estado da MR", frase: "Agora mesclada", link: "orq#70"},
		{tipo: "mr.add", raw: `{"url":"` + mr + `","projeto_path":"grupo/sub/argocd-apps","iid":32,"iac":true}`, titulo: "MR adicionada", partes: "[|IaC]", link: "argocd-apps!32"},
		{tipo: "mr.precondicao", raw: `{"url":"` + mr + `","de":null,"para":"espera o deploy"}`, titulo: "Pré-condição da MR", frase: "Fica em Draft de propósito", citacao: "espera o deploy", link: "argocd-apps!32"},
		{tipo: "pend.add", raw: `{"id":"TG-7#P1","tipo":"duvida","texto":"Qual banco?","autor":"worker","opcoes":2,"pane_origem":"wA:p9"}`,
			titulo: "Pendência aberta", partes: "[|TG-7#P1][tipo|" + rotuloTipo("duvida") + "][autor|worker][opções|2]", citacao: "Qual banco?"},
		{tipo: "pend.responder", raw: `{"id":"TG-7#P1","por":"web","por_nome":"Ana Souza","opcao":2,"titulo_opcao":"Postgres","texto":"porque sim","anterior":{"opcao":1}}`,
			titulo: "Pendência respondida", partes: "[|TG-7#P1][por|Ana Souza][opção|2 · Postgres][|trocou a resposta anterior]", citacao: "porque sim"},
		{tipo: "pend.resolver", raw: `{"id":"TG-7#P1","resposta":"feito"}`, titulo: "Pendência resolvida", partes: "[|TG-7#P1]", citacao: "feito"},
		{tipo: "msg.enviar", raw: `{"id":3,"por":"ana","por_nome":"Ana Souza","texto":"pode seguir"}`, titulo: "Mensagem enviada", partes: "[por|Ana Souza]", citacao: "pode seguir"},
		{tipo: "onda.criar", raw: `{"titulo":"Melhorias","nome":"melhorias","autorizacao_ate":"merge","ordem":"livre","us":["orq/1","orq/2"],"depende_de":{}}`,
			titulo: "Onda criada", frase: "Melhorias", partes: "[até|merge][ordem|livre][US|orq/1, orq/2]"},
		{tipo: "onda.adicionar", raw: `{"us":["a/1","a/2","a/3","a/4","a/5","a/6","a/7","a/8"],"apos":"a/0"}`,
			titulo: "US adicionadas à onda", partes: "[US|a/1, a/2, a/3, a/4, a/5, a/6 e mais 2][depois de|a/0]"},
		{tipo: "onda.encerrar", raw: `{}`, titulo: "Onda encerrada"},
		{tipo: "limpar.preservado", raw: `{"tipo":"branch_remota","alvo":"TG-1","motivo":"pane wA:p9 (worker) ainda aberto"}`,
			titulo: "Limpeza: recurso preservado", partes: "[|branch remota][|TG-1]", citacao: "pane [pane] ainda aberto"},
	} {
		ev := vistaEvento(c.tipo, json.RawMessage(c.raw))
		link := ""
		if ev.Link != nil {
			link = ev.Link.Rotulo
			if u, err := url.Parse(ev.Link.URL); err != nil || u.Scheme != "https" {
				t.Errorf("%s: link %q", c.tipo, ev.Link.URL)
			}
		}
		if ev.Titulo != c.titulo || ev.Frase != c.frase || partesDe(ev) != c.partes || ev.Citacao != c.citacao || link != c.link || ev.Omitido {
			t.Errorf("%s %s\n veio: titulo=%q frase=%q partes=%q citacao=%q link=%q\n quer: titulo=%q frase=%q partes=%q citacao=%q link=%q",
				c.tipo, c.raw, ev.Titulo, ev.Frase, partesDe(ev), ev.Citacao, link, c.titulo, c.frase, c.partes, c.citacao, c.link)
		}
		// Nem o resumo nem o bruto levam pane ou workspace.
		tudo := ev.Frase + partesDe(ev) + ev.Citacao + ev.Bruto
		for _, nao := range []string{"wA:p", "pane_id", "pane_origem", "workspace"} {
			if strings.Contains(tudo, nao) {
				t.Errorf("%s: %q aparece em %s", c.tipo, nao, tudo)
			}
		}
	}
}

// URL que não é http(s) não vira link (fica só no bruto), e a citação longa é cortada.
func TestEventoSemLinkInseguroECitacaoCortada(t *testing.T) {
	ev := vistaEvento("mr.rm", json.RawMessage(`{"url":"javascript:alert(1)"}`))
	if ev.Link != nil {
		t.Errorf("link inseguro: %+v", ev.Link)
	}
	longo := strings.Repeat("ç", detalheMaximo)
	b, _ := json.Marshal(map[string]any{"id": 1, "por": "ana", "texto": longo})
	ev = vistaEvento("msg.enviar", b)
	if !ev.CitacaoCortada || len(ev.Citacao) > detalheMaximo || !strings.HasPrefix(longo, ev.Citacao) || !ev.Cortado {
		t.Errorf("citação: cortada=%v len=%d bruto cortado=%v", ev.CitacaoCortada, len(ev.Citacao), ev.Cortado)
	}
	// Tipo desconhecido: o título é o tipo e nada do detalhe sai.
	ev = vistaEvento("limpar.novo", json.RawMessage(`{"alvo":"wA:p9"}`))
	if !ev.Omitido || ev.Titulo != "limpar.novo" || ev.Bruto != "" || ev.Frase != "" || len(ev.Partes) != 0 {
		t.Errorf("desconhecido = %+v", ev)
	}
}

func TestRefCurtaDaURL(t *testing.T) {
	for in, quer := range map[string]string{
		"https://gitlab.exemplo.com/grupo/sub/argocd-apps/-/merge_requests/32": "argocd-apps!32",
		"https://github.com/BasisTI/orq/pull/70":                               "orq#70",
		"https://exemplo.com/outra/coisa?x=1":                                  "exemplo.com/outra/coisa",
		"sem-esquema":                                                          "sem-esquema",
	} {
		if got := refCurtaDaURL(in); got != quer {
			t.Errorf("refCurtaDaURL(%q) = %q, quer %q", in, got, quer)
		}
	}
}

// A página da onda: o evento em português, a MR como link de referência curta, o JSON só dentro
// do <details> "Ver dados brutos" (servido fechado) e nada de pane ou workspace.
func TestDiarioLegivelNaPaginaDaOnda(t *testing.T) {
	c := vazia(t, false)
	co, o := c.coord("alfa", "wSEGREDO:p1", "proj", 7, "")
	us := refs.US{Projeto: "proj", Ref: 7}
	pane := "wSEGREDO:p7"
	modelo := "claude-fable-5-2"
	_, _, err := c.st.AtualizarStatus(c.ctx, &co, us, central.MudancaStatus{Status: "exec", Pane: &pane, Modelo: &modelo})
	c.ok(err)
	mr := "https://github.com/Exemplo/repo/pull/20"
	_, _, err = c.st.AdicionarMR(c.ctx, &co, us, mr)
	c.ok(err)
	c.ok(c.st.GravarMR(c.ctx, mr, central.ValorMR{Estado: "aberta"}, nil))
	p, err := c.st.AbrirPendencia(c.ctx, &co, us, "duvida", "Qual <b>banco</b>?", pane)
	c.ok(err)

	code, html := c.get(fmt.Sprintf("/onda/%d?aba=diario", o.ID))
	if code != 200 {
		t.Fatal(code)
	}
	contem(t, html,
		`<span class="d-tipo">Status da US <span class="selo selo-tipo">proj/7</span></span>`,
		`<span class="d-frase">De espera para execução</span>`,
		`<span class="d-parte"><span class="d-rot">modelo</span> claude-fable-5-2</span>`,
		`<span class="d-tipo">Estado da MR`, `<span class="d-frase">Agora aberta</span>`,
		`<a class="d-link" href="`+mr+`" target="_blank" rel="noopener noreferrer">repo#20<svg`,
		`<span class="d-tipo">Pendência aberta`, `<blockquote class="d-cit">Qual &lt;b&gt;banco&lt;/b&gt;?</blockquote>`, p.ID,
		`<span class="d-tipo">Onda criada</span>`,
		`<details class="d-bruto"><summary>Ver dados brutos</summary><p class="d-tec">Tipo do evento: <code>us.status</code></p><pre class="d-json"><code>{`,
		"sem pane nem workspace do Herdr")
	naoContem(t, html, "SEGREDO", "pane_id", "pane_origem", "<details open", `<details class="d-bruto" open`)
	// O JSON aparece só dentro de um <pre class="d-json">: fora dele, nenhuma chave crua.
	fora := html
	for {
		antes, resto, ok := strings.Cut(fora, `<pre class="d-json">`)
		if !ok {
			break
		}
		_, depois, _ := strings.Cut(resto, `</pre>`)
		fora = antes + depois
	}
	naoContem(t, fora, `{&#34;`, `&#34;url&#34;`, `"url":`)
}
