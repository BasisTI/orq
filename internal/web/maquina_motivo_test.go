package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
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

	// Pedido autenticado com versão antiga devolve 409 cliente_desatualizado e anota o motivo na máquina.
	versaoAntiga := api.Versao - 1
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

	// Na Central (/), ambas as ondas mostram o motivo distinto no selo da máquina.
	_, html := c.get("/")
	contem(t, daOnda(t, html, ligada.onda.ID), "laptop · offline · "+motivoAPI)
	contem(t, daOnda(t, html, timeout.onda.ID), "mesa · offline · timeout")
	naoContem(t, html, "intruso", tok.Token)

	// Em /maquinas, mostra o motivo e a orientação de upgrade vs sem heartbeat.
	_, htmlMaq := c.get("/maquinas")
	contem(t, htmlMaq, "offline · "+motivoAPI, "precisa orq upgrade", "offline · timeout", "sem heartbeat")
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
	contem(t, daOnda(t, htmlDepois, ligada.onda.ID), "laptop · online")
	naoContem(t, daOnda(t, htmlDepois, ligada.onda.ID), motivoAPI)
}
