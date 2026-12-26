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
	_, html = c.get(href + "?origem=ondas&projeto=proj&inicio=2026-12-25&pagina_lista=2&pagina=2")
	contem(t, html, "Título ativo", "Total decorrido", "em andamento", "página 2 de 2", "/ondas?inicio=2026-12-25&amp;pagina_lista=2&amp;projeto=proj", "origem=ondas&amp;pagina=1", "Diário")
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
	c.coord("beta", "wB:p1", "proj", 7, "")
	c.taiga(u, "Não exibir", "Done")
	_, html = c.get(href)
	contem(t, html, "Histórico parcial", "TG-7", "interrompida", "orq#123", "Diário", "Pergunta anterior [pane]")
	naoContem(t, html, "Não exibir", "Título ativo")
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
