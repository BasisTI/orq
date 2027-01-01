package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// TestR2_B7_CentralWebRenderizaSessaoDesktopAutenticada comprova B7 ponta a ponta via HTTP/HTML
// na Central web autenticada: onda herdr-core com cache em sessao:herdr-core:qa:core-A exibe
// o estado real working e não "herdr sem dado", "pane indisponível" nem "sem resposta".
func TestR2_B7_CentralWebRenderizaSessaoDesktopAutenticada(t *testing.T) {
	c := vazia(t, false)
	ctxAna := central.ComVersaoAPI(
		central.ComMaquina(daAna(t, c.ctx, c.st), central.MaquinaLocal{Chave: "maq-web-b7", Hostname: "hweb"}),
		central.VersaoAPIDesktop,
	)
	_, err := c.st.PulsarMaquina(ctxAna)
	c.ok(err)

	co, err := c.st.RegistrarCoord(ctxAna, central.Registro{
		Nome: "coord-web", Pane: "t7", Projeto: "orq", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-A",
	})
	c.ok(err)
	onda, err := c.st.CriarOnda(ctxAna, co, central.NovaOnda{
		Titulo: "Onda Web Desktop", Nome: "onda-web-desk", US: []refs.US{{Projeto: "orq", Ref: 159}},
	})
	c.ok(err)
	t8 := "t8"
	_, _, err = c.st.AtualizarStatus(ctxAna, &co, refs.US{Projeto: "orq", Ref: 159}, central.MudancaStatus{Status: "exec", Pane: &t8})
	c.ok(err)
	c.ok(c.st.GravarCache(ctxAna, central.FonteHerdr, "sessao:herdr-core:qa:core-A", central.SessaoHerdr{
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-A",
		Panes: map[string]central.PaneHerdr{
			"t7": {Status: "working", Rotulo: "coord-web"},
			"t8": {Status: "working", Nome: "tg-159_exec"},
		},
	}, nil))

	for _, rota := range []string{"/", fmt.Sprintf("/onda/%d", onda.ID)} {
		code, html := c.get(rota)
		if code != 200 {
			t.Fatalf("GET %s = %d", rota, code)
		}
		if strings.Contains(html, "herdr sem dado") {
			t.Fatalf("B7 falhou em %s: HTML ainda mostra 'herdr sem dado'", rota)
		}
		if strings.Contains(html, "pane indisponível") {
			t.Fatalf("B7 falhou em %s: HTML ainda mostra 'pane indisponível'", rota)
		}
		if strings.Contains(html, "sem resposta") {
			t.Fatalf("B7 falhou em %s: HTML ainda mostra 'sem resposta' para agente working", rota)
		}
		if !strings.Contains(html, "coord-web") {
			t.Fatalf("B7 falhou em %s: rótulo do coordenador Desktop ausente", rota)
		}
	}
}
