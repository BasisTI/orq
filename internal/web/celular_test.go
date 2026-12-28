package web

import (
	"os"
	"strings"
	"testing"
)

// US #136: a experiência no celular. O teste de navegador (TestNavegadorCelular, -tags=browser) mede a
// tela; aqui ficam o HTML e as regras do CSS gerado de que ela depende, que o CI de PR confere.

func TestCSSDoCelular(t *testing.T) {
	b, err := os.ReadFile("estatico/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, quer := range []string{
		// cabeçalho em uma linha e o menu da conta, em linha a partir de 760 px
		`.cab-conta::details-content{content-visibility:visible}`,
		`@supports selector(::details-content)`,
		// bloco Ondas+Pendências indivisível no fluxo horizontal do celular (position: static) com borda esmaecida
		`.abas-fim{background:0 0;border-left:0;margin-left:auto;position:static}`,
		`.abas-in[data-dir]{-webkit-mask-image:linear-gradient(90deg,#000 calc(100% - 2.25rem),#0000);mask-image:linear-gradient(90deg,#000 calc(100% - 2.25rem),#0000)}`,
		// alvos de toque de 44 px
		`@media (max-width:759px),(pointer:coarse){.btn-sm,.input-sm,.pend-onda,.spec-abas a,.onda-abas a,.pend-abas a,.spec-mr,.voltar a,.situacao-lista a,.onda-meta a,.mr-link,.pend-id,.d-bruto>summary,.d-link{min-height:2.75rem}`,
		// abas da spec em uma linha que rola; tabela e bloco largos indicam a rolagem
		`.spec-abas ul{scrollbar-width:thin;border-bottom:1px solid var(--linha);flex-wrap:nowrap;gap:.25rem;list-style:none;display:flex;overflow-x:auto}`,
		`background-attachment:local,local,scroll,scroll`,
		// idade da pendência na primeira linha e o selo "espera você" na linha dos sinais
		`.pend-sum{flex-wrap:wrap;display:flex}`,
		`.us-sum{grid-template-areas:"chev tit tit"".selos conta"".mrs mrs"}`,
	} {
		if !strings.Contains(css, quer) {
			t.Errorf("app.css sem %q", quer)
		}
	}
	if strings.Contains(css, `.cab-in{flex-wrap:wrap`) {
		t.Error("o cabeçalho voltou a quebrar em linhas no celular")
	}
}

func TestCabecalhoTemMenuDaContaEIndicadorDeMaquinas(t *testing.T) {
	c := vazia(t, false)
	naMaquina(c, "ana", "laptop", "proja", 1, true)
	_, html := c.get("/")
	cab, _, _ := strings.Cut(html, "</header>")
	contem(t, cab,
		`<details class="cab-conta"><summary class="cab-conta-sum"`,
		`<a class="btn btn-sm cab-link cab-maq-link" href="/maquinas">Máquinas</a>`,
		`href="/tokens">Tokens de máquina</a>`, `action="/auth/sair"`,
		// todas online: o indicador compacto existe (para o /vivo) e fica escondido
		`id="maq-alerta" href="/maquinas" hidden`, `aria-label="Máquinas: 1 de 1 online"`)
	if strings.Count(cab, `id="avisos-btn"`) != 1 || strings.Count(cab, `id="maq-n"`) != 1 {
		t.Errorf("ids repetidos no cabeçalho:\n%s", cab)
	}
	if a, b := strings.Index(cab, `class="cab-conta-painel"`), strings.Index(cab, `id="avisos-btn"`); a < 0 || b < a {
		t.Error("o botão de avisos tem de ficar dentro do menu da conta")
	}

	// Com uma offline o indicador aparece, e o /vivo o atualiza.
	naMaquina(c, "ana", "servidor", "projb", 2, false)
	_, html = c.get("/maquinas")
	cab, _, _ = strings.Cut(html, "</header>")
	contem(t, cab, `id="maq-alerta" href="/maquinas" title=`, `aria-label="Máquinas: 1 de 2 online"`,
		`cab-maq-link" href="/maquinas" aria-current="page">Máquinas</a>`)
	w := c.f.faz(req{metodo: "GET", caminho: "/vivo", cab: map[string]string{"HX-Request": "true", "HX-Current-URL": "http://127.0.0.1:8080/"}})
	contem(t, corpo(w), `id="maq-alerta" href="/maquinas" hx-swap-oob="true" title=`)
}
