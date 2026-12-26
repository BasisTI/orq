//go:build browser

package web

import "testing"

func TestNavegadorHistorico(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	c := vazia(t, false)
	co, o := c.coord("alfa", "wA:p1", "projeto", 7, "")
	c.ok2(c.st.EncerrarOnda(c.ctx, co.Nome, o.ID))
	c.coord("beta", "wB:p1", "projeto", 7, "")
	base := servirNoNavegador(t, c.st, c.st.Now)
	r := rodarNode(t, []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}, "ondas.mjs", base)
	if len(r.Problemas) > 0 || len(r.Resumo) != 2 {
		t.Fatalf("%+v", r)
	}
}
