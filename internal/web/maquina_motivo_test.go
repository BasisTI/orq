package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestMotivoOfflineAPIDesatualizadaETimeoutNaWeb(t *testing.T) {
	c := vazia(t, false)
	ligada := naMaquina(c, "ana", "laptop", "proja", 1, true)
	timeout := naMaquina(c, "ana", "mesa", "projb", 2, false)

	// Gera um token de máquina para "ana" e envia uma chamada com API antiga (v4).
	u, err := c.st.GarantirUsuario(c.ctx, "ana", "ana")
	c.ok(err)
	tok, err := c.st.GerarTokenMaquina(central.ComUsuario(c.ctx, u), u.ID, "daemon-laptop")
	c.ok(err)

	var logs []string
	c.f.srv.API = &InfoAPI{Versao: "teste"}
	c.f.srv.Log = func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	// Pedido autenticado com versão fora da janela devolve 409 cliente_desatualizado e anota o motivo na máquina.
	versaoAntiga := api.VersaoMinima - 1
	w := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(versaoAntiga),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "laptop",
		},
	})
	if w.Code != http.StatusConflict || !strings.Contains(corpo(w), "cliente_desatualizado") {
		t.Fatalf("esperava 409 cliente_desatualizado, veio %d: %s", w.Code, corpo(w))
	}

	// Pedido SEM credencial com versão antiga ainda devolve 409 e não registra nenhuma máquina nova.
	wAnon := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			api.CabecalhoVersao:  strconv.Itoa(versaoAntiga),
			api.CabecalhoMaquina: "chave-desconhecida",
			api.CabecalhoHost:    "intruso",
		},
	})
	if wAnon.Code != http.StatusConflict || !strings.Contains(corpo(wAnon), "cliente_desatualizado") {
		t.Fatalf("anônimo esperava 409 cliente_desatualizado, veio %d: %s", wAnon.Code, corpo(wAnon))
	}

	motivoAPI := fmt.Sprintf("API v%d ≠ v%d", versaoAntiga, api.Versao)

	// Na Central (/), a barra de cada onda diz "offline" no marcador compacto e o motivo distinto no title.
	_, html := c.get("/")
	contem(t, daOnda(t, html, ligada.onda.ID), "laptop · offline</span>", "offline ("+motivoAPI+" · rode orq upgrade)")
	contem(t, daOnda(t, html, timeout.onda.ID), "mesa · offline</span>", "offline (sem heartbeat recente)")
	naoContem(t, html, "intruso", tok.Token)

	// Em /maquinas, mostra o motivo e a orientação de upgrade vs sem heartbeat.
	_, htmlMaq := c.get("/maquinas")
	contem(t, htmlMaq, "offline · "+motivoAPI, "precisa orq upgrade", "offline · timeout", "sem heartbeat")
	// A orientação acionável (US #138): o comando destacado e o botão de copiar dele, escondido até o
	// app.js confirmar a área de transferência; só na máquina com a API desatualizada.
	idCmd := "maq-up-" + strconv.FormatInt(ligada.m.ID, 10)
	contem(t, htmlMaq, `<div class="maq-upgrade">`,
		fmt.Sprintf("O orq desta máquina fala a API v%d e a Central espera a v%d", versaoAntiga, api.Versao),
		`Rode nela: <code id="`+idCmd+`" class="maq-cmd">orq upgrade</code>`,
		`<button type="button" class="btn btn-sm" data-copiar="`+idCmd+`" hidden>Copiar</button><span class="copiar-estado" role="status"></span>`)
	if n := strings.Count(htmlMaq, `class="maq-upgrade"`); n != 1 {
		t.Errorf("orientação de upgrade em %d máquinas, quer 1", n)
	}
	naoContem(t, htmlMaq, "<script>", "onclick", "maq-up-"+strconv.FormatInt(timeout.m.ID, 10))
	naoContem(t, htmlMaq, "intruso", tok.Token)

	for _, l := range logs {
		if strings.Contains(l, tok.Token) {
			t.Fatalf("token vazou no log: %s", l)
		}
	}

	// Ao enviar heartbeat válido na versão atual, o motivo some e a máquina volta a ficar online.
	wOK := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(api.Versao),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "laptop",
		},
	})
	if wOK.Code != http.StatusOK {
		t.Fatalf("heartbeat válido = %d: %s", wOK.Code, corpo(wOK))
	}
	_, htmlDepois := c.get("/")
	contem(t, daOnda(t, htmlDepois, ligada.onda.ID), `ponto-maq-on" aria-hidden="true"></i>laptop</span>`)
	naoContem(t, daOnda(t, htmlDepois, ligada.onda.ID), motivoAPI, "offline")

	// M1: versões <= 0 são recusadas com 409 sem derrubar a máquina online.
	for _, invalida := range []string{"0", "-5"} {
		wInv := c.f.faz(req{
			metodo:  http.MethodPost,
			caminho: api.RotaRPC + "PulsarMaquina",
			corpo:   `{"args":[]}`,
			cab: map[string]string{
				"Authorization":      "Bearer " + tok.Token,
				api.CabecalhoVersao:  invalida,
				api.CabecalhoMaquina: "chave-analaptop",
				api.CabecalhoHost:    "laptop",
			},
		})
		if wInv.Code != http.StatusConflict {
			t.Fatalf("versão %s esperava 409, veio %d", invalida, wInv.Code)
		}
	}
	_, htmlAposInv := c.get("/")
	contem(t, daOnda(t, htmlAposInv, ligada.onda.ID), `ponto-maq-on" aria-hidden="true"></i>laptop</span>`)

	// S4: pedido autenticado 409 com X-Orq-Maquina inédita não cria máquina fantasma.
	wInedita := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "Snapshot",
		corpo:   `{"args":[false]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(versaoAntiga),
			api.CabecalhoMaquina: "chave-fantasma",
			api.CabecalhoHost:    "fantasma",
		},
	})
	if wInedita.Code != http.StatusConflict {
		t.Fatalf("inédita esperava 409, veio %d", wInedita.Code)
	}
	_, htmlMaqFinal := c.get("/maquinas")
	naoContem(t, htmlMaqFinal, "fantasma")
}

// S2: quando o servidor mantém Taiga e MRs frescos, eles não aparecem como vencidos na US nem
// somem da situação mesmo com a máquina da onda offline; apenas o agente (Herdr) fica vencido.
func TestCentralNaoVenceMReTaigaAtualizadosPeloServidorEmMaquinaOffline(t *testing.T) {
	c := vazia(t, false)
	m := naMaquina(c, "ana", "servidor", "projb", 2, false)
	mrURL := "https://github.com/BasisTI/orq/pull/63"
	_, _, err := c.st.AdicionarMR(m.ctx, nil, m.u, mrURL)
	c.ok(err)
	// Servidor atualiza MR e Taiga agora (dentro do TTL), enquanto a máquina segue offline.
	c.ok(c.st.GravarMR(c.ctx, mrURL, central.ValorMR{Estado: "aberta", Pipeline: "falhou", Aprovacao: "pendente"}, nil))
	c.taiga(refs.US{Projeto: "projb", Ref: 2}, "US fresca", "In progress")

	// Simula que o Herdr da máquina offline parou há 10 min.
	agora := c.st.Now
	c.st.Now = func() time.Time { return agora().Add(-10 * time.Minute) }
	c.ok(c.st.GravarCache(m.ctx, central.FonteHerdr, "", central.SessaoHerdr{
		Panes:      map[string]central.PaneHerdr{"wSEGREDO:p1": {Status: "working", WorkspaceID: "wsSEGREDO"}},
		Workspaces: map[string]central.WorkspaceHerdr{},
	}, nil))
	c.st.Now = agora

	_, html := c.get("/")

	// Situação mostra o pipeline falhando (dados frescos) e avisa da máquina offline.
	_, resto, ok := strings.Cut(html, `id="situacao"`)
	if !ok {
		t.Fatalf("sem situação: %s", html)
	}
	situacao, _, _ := strings.Cut(resto, "</section>")
	contem(t, situacao, "1 pipeline falhou", "1 onda em máquina offline")

	// Na US: bloco us-taiga e linha da MR não exibem "vencido", mas a barra do agente sim.
	onda := daOnda(t, html, m.onda.ID)
	_, restoTaiga, ok := strings.Cut(onda, `id="us-projb-2-taiga"`)
	if !ok {
		t.Fatalf("sem us-taiga: %s", onda)
	}
	taigaHTML, _, _ := strings.Cut(restoTaiga, "</dd>")
	naoContem(t, taigaHTML, "vencido")

	rowMR := linhaMR(t, html)
	naoContem(t, rowMR, "vencido")
	contem(t, onda, "vencido") // o agente (Herdr) continua vencido
}
