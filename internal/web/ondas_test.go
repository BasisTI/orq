package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestHistoricoDaCentral(t *testing.T) {
	c := vazia(t, false)
	c.st.Now = func() time.Time { return time.Date(2026, 12, 25, 4, 0, 0, 0, time.UTC) }
	co, o := c.coord("alfa", "wA:p1", "proj", 7, "")
	u := refs.US{Projeto: "proj", Ref: 7}
	c.taiga(u, "Título ativo", "In Progress")
	var es []central.EventoExterno
	for i := range 28 {
		es = append(es, central.EventoExterno{Tipo: "limpar.removido", Detalhe: map[string]any{"n": i}})
	}
	c.ok(c.st.RegistrarExternos(c.ctx, &co, u, es))
	_, html := c.get("/")
	contem(t, html, `href="/ondas"`)
	code, html := c.get("/ondas?inicio=2026-12-25&fim=2026-12-25&projeto=proj")
	if code != 200 {
		t.Fatal(code)
	}
	contem(t, html, "Onda de alfa", "25/12/2026 01:00", "aberta", "origem=ondas", "Limpar")
	href := fmt.Sprintf("/onda/%d", o.ID)
	_, html = c.get(href + "?origem=ondas&projeto=proj&inicio=2026-12-25&pagina_lista=2")
	contem(t, html, "Título ativo", "Total decorrido", "em andamento", "/ondas?inicio=2026-12-25&amp;pagina_lista=2&amp;projeto=proj", "aba=diario&amp;inicio=2026-12-25&amp;origem=ondas&amp;pagina_lista=2&amp;projeto=proj", "US da Onda", "Diário")
	naoContem(t, html, `<ol class="diario">`, "página 1 de 2")
	_, html = c.get(href + "?origem=ondas&projeto=proj&inicio=2026-12-25&pagina_lista=2&pagina=2")
	contem(t, html, "página 2 de 2", "/ondas?inicio=2026-12-25&amp;pagina_lista=2&amp;projeto=proj", "aba=diario&amp;inicio=2026-12-25&amp;origem=ondas&amp;pagina=1&amp;pagina_lista=2&amp;projeto=proj", "Diário")
	naoContem(t, html, "Total decorrido", `<div class="us-lista">`)
	_, html = c.get("/ondas?projeto=inexistente")
	contem(t, html, "Nenhuma onda encontrada")
	for _, q := range []string{"inicio=2026-02-29", "inicio=2026-12-25&fim=2026-12-24", "fim=ontem", "projeto=%3Cscript%3E"} {
		if code, html = c.get("/ondas?" + q); code != 400 || strings.Contains(html, "<script>") {
			t.Fatalf("%s = %d", q, code)
		}
	}
	_, _, err := c.st.AdicionarMR(c.ctx, &co, u, "https://github.com/BasisTI/orq/pull/123")
	c.ok(err)
	c.ok2(c.st.AbrirPendencia(c.ctx, &co, u, "duvida", "Pergunta anterior wA:p9", ""))
	c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, o.ID))
	_, beta := c.coord("beta", "wB:p1", "proj", 7, "")
	c.taiga(u, "Não exibir", "Done")
	_, html = c.get(href)
	contem(t, html, "Histórico parcial", "TG-7", "interrompida", "orq#123", "Diário", "Pergunta anterior [pane]")
	naoContem(t, html, "Não exibir", "Título ativo", "espera você", "pendências esperando você", `http-equiv="refresh"`, `data-recarregar`)
	_, html = c.get(fmt.Sprintf("/onda/%d", beta.ID))
	contem(t, html, "em andamento", `<noscript><meta http-equiv="refresh" content="30"></noscript>`, `data-recarregar`, `id="calculo-tempos"`)
	naoContem(t, html, "Há registros incompletos")
	contem(t, html, "<dt>Espera total</dt><dd>incompleto, sem intervalo medido</dd>")
	_, html = c.get("/ondas?projeto=proj")
	contem(t, html, "Onda de alfa", "Onda de beta", "encerrada")
}

func TestMedidasDaOnda(t *testing.T) {
	for _, tc := range []struct {
		m    central.MedidaUS
		quer string
	}{
		{central.MedidaUS{}, "sem dados"},
		{central.MedidaUS{Lacunas: 1}, "incompleto"},
		{central.MedidaUS{Duracao: new(time.Duration)}, "0 s"},
		{central.MedidaUS{Duracao: new(time.Microsecond)}, "< 1 s"},
		{central.MedidaUS{Duracao: new(time.Minute), Lacunas: 1}, "parcial"},
	} {
		if !strings.Contains(medida(tc.m), tc.quer) {
			t.Fatal(tc)
		}
	}
}

func TestHistoricoPermissoes(t *testing.T) {
	c, minha, alheia := duasPessoas(t)
	_, html := c.get("/ondas")
	contem(t, html, "/onda/"+minha, "proja")
	naoContem(t, html, "/onda/"+alheia, "projb", "Bia Lima")
	_, html = c.get("/ondas?projeto=projb")
	contem(t, html, "Nenhuma onda encontrada")
	if code, _ := c.get("/onda/" + alheia + "?origem=ondas"); code != 404 {
		t.Fatal(code)
	}
	if code, _ := c.get("/onda/999999?origem=ondas"); code != 404 {
		t.Fatal(code)
	}
}

func TestHistoricoSinaisAtivos(t *testing.T) {
	us := []central.US{{Chave: "a/1", Projeto: "a", Ref: 1, Spec: &central.SpecUS{Estado: "registrada"}, Pendencias: []central.Pendencia{{Estado: central.EstadoAberta, US: "a/1", Numero: 1}}}}
	o := central.Onda{Maquina: &central.Maquina{Online: false}, US: us}
	for _, encerrada := range []bool{false, true} {
		if encerrada {
			o.EncerradaEm = new("2026-12-25T04:00:00Z")
		}
		u := acompanhamento(o, central.HistoricoUS{US: us}, nil, time.Now()).US[0]
		if !u.Spec.Tem || len(u.Pendencias) != 1 || u.Spec.Vencida == encerrada || (u.Esperam > 0) == encerrada {
			t.Fatalf("encerrada=%t vencida=%t esperam=%d", encerrada, u.Spec.Vencida, u.Esperam)
		}
	}
}

func TestHistoricoNavegacao(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 1, "")
	for i := 2; i <= 26; i++ {
		c.ok2(c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: fmt.Sprintf("Onda %d", i), US: []refs.US{{Projeto: "proj", Ref: i}}}))
	}
	_, html := c.get("/ondas?projeto=PROJ")
	contem(t, html, `class="abas"`, `href="/maquinas"`, `href="#i-voltar"`, `value="proj"`, "origem=ondas&amp;projeto=proj", "pagina_lista=2&amp;projeto=proj")
	naoContem(t, html, "PROJ", "← Central")
	_, html = c.get("/ondas?pagina_lista=2")
	contem(t, html, `href="/ondas">mais recentes`)
	naoContem(t, html, `href="/ondas?"`)
	code, html := c.get("/ondas?inicio=2026-12-25&fim=2026-12-24")
	if code != 400 {
		t.Fatal(code)
	}
	contem(t, html, `class="erro" role="alert"`, `<option value="proj">`, `class="abas"`)
}

// A fila e a pendência se sobrepõem. O despacho retoma a US e inicia
// execução sem entrega. A revisão começa e termina no mesmo segundo.
func ondaComMarcos(t *testing.T) *cena {
	t.Helper()
	c := vazia(t, false)
	agora := time.Now().UTC().Truncate(time.Second)
	c.st.Now = func() time.Time { return agora }
	co, o := c.coord("alfa", "wA:p1", "projeto", 7, "")
	u := refsUS("projeto", 7)
	agora = agora.Add(time.Second)
	c.ok2(c.st.AbrirPendencia(c.ctx, &co, u, "decisao", "aguardar", ""))
	agora = agora.Add(time.Second)
	c.ok2(c.st.ResolverPendencia(c.ctx, &co, refs.Pend{US: u, Numero: 1}, "sim"))
	agora = agora.Add(3 * time.Second)
	_, _, err := c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "exec", Papel: new("implementacao"), Rodada: new(1)})
	c.ok(err)
	agora = agora.Add(time.Second)
	_, _, err = c.st.AtualizarStatus(c.ctx, &co, u, central.MudancaStatus{Status: "rev", Papel: new("revisao"), Rodada: new(1)})
	c.ok(err)
	c.ok2(c.st.RegistrarRevisao(c.ctx, &co, u, central.NovaRevisao{Rodada: 1, Resultado: "aprovada", Achados: &central.AchadosRevisao{}}))
	c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, o.ID))
	c.coord("beta", "wB:p1", "projeto", 7, "")
	return c
}

func TestHistoricoMarcosAutomaticosNoDetalhe(t *testing.T) {
	c := ondaComMarcos(t)
	_, html := c.get("/onda/1")
	contem(t, html, "<dt>Espera total</dt><dd>5s</dd>", "<dt>Revisão</dt><dd>0 s</dd>",
		"<dt>Execução</dt><dd>incompleto, sem intervalo medido</dd>", "<dt>Planejamento</dt><dd>sem dados</dd>")
	_, html = c.get("/onda/2")
	contem(t, html, "<dt>Espera total</dt><dd>sem dados</dd>", "<dt>Revisão</dt><dd>sem dados</dd>")
}
