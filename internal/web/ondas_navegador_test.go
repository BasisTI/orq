//go:build browser

package web

import (
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestNavegadorHistorico(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	c := ondaComMarcos(t)
	base := servirNoNavegador(t, c.st, c.st.Now)
	r := rodarNode(t, []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}, "ondas.mjs", base)
	if len(r.Problemas) > 0 || len(r.Resumo) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestNavegadorHistoricoConsultas(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	c := vazia(t, false)
	co, o := c.coord("alfa", "wA:p1", "projeto", 7, "")
	var es []central.EventoExterno
	for i := range 28 {
		es = append(es, central.EventoExterno{Tipo: "limpar.removido", Detalhe: map[string]any{"n": i}})
	}
	c.ok(c.st.RegistrarExternos(c.ctx, &co, refsUS("projeto", 7), es))
	c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, o.ID))
	c.coord("beta", "wB:p1", "projeto", 7, "")
	c.coord("gama", "wC:p1", "outro", 8, "")
	base := servirNoNavegador(t, c.st, c.st.Now)
	r := rodarNode(t, []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}, "ondas_consultas.mjs", base)
	if len(r.Problemas) > 0 || len(r.Resumo) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestNavegadorHistoricoRenovacao(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	c := vazia(t, false)
	co, o := c.coord("alfa", "wA:p1", "projeto", 7, "")
	c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, o.ID))
	c.coord("beta", "wB:p1", "projeto", 7, "")
	for i := range 25 {
		extra, err := c.st.CriarOnda(daAna(t, c.ctx, c.st), co, central.NovaOnda{Titulo: "Extra", US: []refs.US{refsUS("projeto", 100+i)}})
		c.ok(err)
		c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, extra.ID))
	}
	base := servirNoNavegador(t, c.st, c.st.Now)
	r := rodarNode(t, []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}, "ondas_renovacao.mjs", base)
	if len(r.Problemas) > 0 || len(r.Resumo) != 4 {
		t.Fatalf("%+v", r)
	}
}

func TestNavegadorHistoricoMatriz(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "projeto", 7, "")
	var es []central.EventoExterno
	for i := range 28 {
		es = append(es, central.EventoExterno{Tipo: "limpar.removido", Detalhe: map[string]any{"n": i}})
	}
	c.ok(c.st.RegistrarExternos(c.ctx, &co, refsUS("projeto", 7), es))
	base := servirNoNavegador(t, c.st, c.st.Now)
	r := rodarNode(t, []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}, "ondas_matriz.mjs", base, "1")
	if len(r.Problemas) > 0 || len(r.Resumo) != 2 {
		t.Fatalf("%+v", r)
	}
}
