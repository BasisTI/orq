package web

import (
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestOndaVistaHelpersDaBarra(t *testing.T) {
	// O filete é do projeto, não do estado: pendência, falha e conclusão não o mudam.
	if got := (OndaVista{Esperam: 1, falhando: 1, Concluida: true, Projetos: []ProjetoTag{{Slug: "ecm", Tom: 2}, {Slug: "infra", Tom: 0}}}).FileteCls(); got != "2" {
		t.Errorf("FileteCls com dois projetos = %q, quer o tom do primeiro (2)", got)
	}
	if got := (OndaVista{Projetos: []ProjetoTag{{Slug: "infra", Tom: 0}}}).FileteCls(); got != "0" {
		t.Errorf("FileteCls do tom 0 = %q, quer 0", got)
	}
	if got := (OndaVista{Esperam: 1}).FileteCls(); got != "neutro" {
		t.Errorf("FileteCls sem projeto = %q, quer neutro", got)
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
// (.onda-principal) e põe no <summary> a classe do filete lateral (.onda-tom-*, US #137): o tom do
// primeiro projeto da onda, o mesmo do chip. O /vivo troca a barra por oob com a mesma classe, e a
// pendência nova não a muda: o estado vai nos selos de sinal.
func TestCentralBarraArranjoCComFileteOOB(t *testing.T) {
	c := vazia(t, false)
	co, _ := c.coord("alfa", "wA:p1", "proj", 7, "")
	_, pagina := c.get("/")
	contem(t, pagina,
		`class="onda-sum onda-tom-0"`,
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
	contem(t, vivo, `class="onda-sum onda-tom-0" id="onda-`, `hx-swap-oob="true"`, "1 espera você")
	naoContem(t, pagina+vivo, "onda-att-", "modelo-coord")
}
