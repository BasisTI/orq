package web

import (
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestOndaVistaHelpersDaBarra(t *testing.T) {
	if got := (OndaVista{Esperam: 1, falhando: 1, prontas: 1, Concluida: true}).AtencaoCls(); got != "aviso" {
		t.Errorf("AtencaoCls com pendência = %q, quer aviso", got)
	}
	if got := (OndaVista{falhando: 1, prontas: 1}).AtencaoCls(); got != "erro" {
		t.Errorf("AtencaoCls com falha = %q, quer erro", got)
	}
	if got := (OndaVista{prontas: 1}).AtencaoCls(); got != "info" {
		t.Errorf("AtencaoCls com MR pronta = %q, quer info", got)
	}
	if got := (OndaVista{Concluida: true}).AtencaoCls(); got != "ok" {
		t.Errorf("AtencaoCls concluída = %q, quer ok", got)
	}
	if got := (OndaVista{}).AtencaoCls(); got != "none" {
		t.Errorf("AtencaoCls normal = %q, quer none", got)
	}

	if got := (OndaVista{Limite: "até merge · livre"}).LimiteCls(); got != "merge" {
		t.Errorf("LimiteCls merge = %q, quer merge", got)
	}
	if got := (OndaVista{Limite: "até mr-pronta · estrita"}).LimiteCls(); got != "mr" {
		t.Errorf("LimiteCls mr-pronta = %q, quer mr", got)
	}

	if got := (OndaVista{Feitas: 0, Total: 0}).ProgPct(); got != 0 {
		t.Errorf("ProgPct 0/0 = %d, quer 0", got)
	}
	if got := (OndaVista{Feitas: 2, Total: 4}).ProgPct(); got != 50 {
		t.Errorf("ProgPct 2/4 = %d, quer 50", got)
	}
	if got := (OndaVista{Feitas: 3, Total: 3}).ProgCls(); got != "prog-ok" {
		t.Errorf("ProgCls 3/3 = %q, quer prog-ok", got)
	}
	if got := (OndaVista{Feitas: 0, Total: 4}).ProgCls(); got != "prog-zero" {
		t.Errorf("ProgCls 0/4 = %q, quer prog-zero", got)
	}
	if got := (OndaVista{Feitas: 1, Total: 4}).ProgCls(); got != "" {
		t.Errorf("ProgCls 1/4 = %q, quer vazio", got)
	}
}

// A barra da onda (US #126) separa faixa superior de contexto (.onda-topo) e corpo principal
// (.onda-principal), aplica o filete lateral de atenção (.onda-att-*) no <summary> e atualiza
// essa classe pelo /vivo OOB quando surge uma pendência.
func TestCentralBarraArranjoCComFileteOOB(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
	_, pagina := c.get("/")
	contem(t, pagina,
		`class="onda-sum onda-att-none"`,
		`class="onda-topo"`,
		`class="onda-principal"`,
		`class="proj-chip proj-chip-0"`,
		`class="onda-lim onda-lim-mr"`,
		`0/1 US`,
		`0%`,
	)

	q := queryDaPagina(t, c, "/")
	_, err := c.st.AbrirPendencia(c.ctx, &co, refs.US{Projeto: "proj", Ref: 7}, "duvida", "Dúvida nova", "w")
	c.ok(err)
	_, vivo, _ := c.vivo(q, "/")
	contem(t, vivo, `class="onda-sum onda-att-aviso"`, `hx-swap-oob="true"`)
}
