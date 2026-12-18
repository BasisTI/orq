package web

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
)

func TestCompatibilidadeMaquinaNaWebESnapshot(t *testing.T) {
	c := vazia(t, false)
	ligada := naMaquina(c, "ana", "laptop", "proja", 1, true)
	c.f.srv.API = &InfoAPI{Versao: "teste"}
	c.st.PoliticaAPI = api.PoliticaPadrao()

	u, err := c.st.GarantirUsuario(c.ctx, "ana", "ana")
	c.ok(err)
	tok, err := c.st.GerarTokenMaquina(central.ComUsuario(c.ctx, u), u.ID, "tok-web-compat")
	c.ok(err)

	minVer := api.VersaoMinima
	encerraMin := api.EncerraEm(minVer)
	// 1. Daemon no piso da janela (minVer) pulsa: máquina permanece online, campos legados api_cliente/api_servidor
	// continuam nulos no Snapshot v1, e /maquinas mostra atualização recomendada.
	w := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(minVer),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "laptop",
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pulso v%d = %d: %s", minVer, w.Code, corpo(w))
	}

	// 2. CLI atual consulta na mesma máquina: NÃO pode apagar o aviso do daemon no piso!
	wCLI := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "ListarMaquinas",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":         "Bearer " + tok.Token,
			api.CabecalhoVersao:     strconv.Itoa(api.Versao),
			api.CabecalhoComponente: central.ComponenteCLI,
			api.CabecalhoMaquina:    "chave-analaptop",
			api.CabecalhoHost:       "laptop",
		},
	})
	if wCLI.Code != http.StatusOK {
		t.Fatalf("CLI v%d = %d: %s", api.Versao, wCLI.Code, corpo(wCLI))
	}

	snap, err := c.st.Snapshot(central.ComUsuario(c.ctx, u), false)
	c.ok(err)
	if len(snap.Maquinas) != 1 {
		t.Fatalf("esperava 1 máquina, veio %d", len(snap.Maquinas))
	}
	m := snap.Maquinas[0]
	if !m.Online || m.MotivoOffline != nil || m.APICliente != nil || m.APIServidor != nil {
		t.Fatalf("Snapshot v1 violado para máquina online v%d: %+v", minVer, m)
	}
	if m.Compatibilidade == nil || m.Compatibilidade.Daemon == nil || m.Compatibilidade.Daemon.Versao != minVer || m.Compatibilidade.Daemon.EncerraEm != encerraMin {
		t.Fatalf("compatibilidade do daemon v%d inesperada: %+v", minVer, m.Compatibilidade)
	}
	if m.Compatibilidade.CLI == nil || m.Compatibilidade.CLI.Versao != api.Versao || m.Compatibilidade.CLI.Situacao != central.SituacaoAPIAtual {
		t.Fatalf("compatibilidade da CLI v%d inesperada: %+v", api.Versao, m.Compatibilidade)
	}

	// Na Central Web: cabeçalho mostra 1/1 online (sem alerta de offline), /maquinas mostra aviso de encerramento + orq upgrade.
	_, html := c.get("/maquinas")
	contem(t, html,
		fmt.Sprintf("online · API v%d", minVer),
		fmt.Sprintf("O daemon desta máquina fala a API v%d e a Central fala a v%d (aceita v%d–v%d): a API v%d encerrará o suporte à v%d.", minVer, api.Versao, api.VersaoMinima, api.Versao, encerraMin, minVer),
		`class="maq-cmd">orq upgrade</code>`,
	)
	naoContem(t, html, "offline · API")

	// 3. CLI v9 recusada na mesma máquina: máquina segue online, onda não fica offline.
	wCLI9 := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "ListarMaquinas",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(api.VersaoMinima - 1),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "outro-host-ignorado",
		},
	})
	if wCLI9.Code != http.StatusConflict {
		t.Fatalf("CLI v9 esperava 409, veio %d", wCLI9.Code)
	}
	_, htmlCentral := c.get("/")
	contem(t, daOnda(t, htmlCentral, ligada.onda.ID), `ponto-maq-on" aria-hidden="true"></i>laptop</span>`)
	naoContem(t, daOnda(t, htmlCentral, ligada.onda.ID), "offline")

	// 4. Daemon v15 (servidor antigo) contra servidor v14: orienta atualizar o orq servidor e NÃO orq upgrade!
	agora := c.st.Now()
	c.st.Now = func() time.Time { return agora.Add(5 * time.Second) }
	wSrvAntigo := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(api.Versao + 1),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "laptop",
		},
	})
	if wSrvAntigo.Code != http.StatusConflict {
		t.Fatalf("daemon v15 esperava 409, veio %d", wSrvAntigo.Code)
	}
	_, htmlSrvAntigo := c.get("/maquinas")
	contem(t, htmlSrvAntigo,
		fmt.Sprintf("offline · API v%d &gt; v%d", api.Versao+1, api.Versao),
		"atualize e reinicie o orq servidor",
	)
	naoContem(t, htmlSrvAntigo, `id="maq-up-`)
}

// TestRegressaoS4AvisoDaemonPreservadoEmTimeout comprova S4:
// máquina com último pulso v10 que entra em timeout (com ou sem CLI atual registrada) mantém o
// status offline/timeout (contagem 0/1) E preserva a visibilidade da última versão conhecida do
// daemon, a data, a faixa aceita, o encerramento na v15 e o comando orq upgrade.
func TestRegressaoS4AvisoDaemonPreservadoEmTimeout(t *testing.T) {
	c := vazia(t, false)
	_ = naMaquina(c, "ana", "laptop", "proja", 1, true)
	c.f.srv.API = &InfoAPI{Versao: "teste"}
	c.st.PoliticaAPI = api.PoliticaPadrao()

	u, err := c.st.GarantirUsuario(c.ctx, "ana", "ana")
	c.ok(err)
	tok, err := c.st.GerarTokenMaquina(central.ComUsuario(c.ctx, u), u.ID, "tok-s4")
	c.ok(err)

	minVer := api.VersaoMinima
	encerraMin := api.EncerraEm(minVer)
	// Daemon no piso da janela pulsa.
	w := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "PulsarMaquina",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":      "Bearer " + tok.Token,
			api.CabecalhoVersao:  strconv.Itoa(minVer),
			api.CabecalhoMaquina: "chave-analaptop",
			api.CabecalhoHost:    "laptop",
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pulso v%d = %d: %s", minVer, w.Code, corpo(w))
	}

	// Avança o relógio 1 hora -> máquina entra em timeout (sem CLI registrada).
	base := c.st.Now()
	c.st.Now = func() time.Time { return base.Add(time.Hour) }

	_, htmlTimeout := c.get("/maquinas")
	contem(t, htmlTimeout,
		"offline · timeout",
		"0/1",
		fmt.Sprintf("API v%d", minVer),
		"último pulso em ",
		fmt.Sprintf("aceita v%d–v%d", api.VersaoMinima, api.Versao),
		fmt.Sprintf("a API v%d encerrará o suporte à v%d", encerraMin, minVer),
		`class="maq-cmd">orq upgrade</code>`,
	)

	// Mesmo após uma CLI atual consultar na máquina em timeout, o aviso do daemon permanece.
	wCLI := c.f.faz(req{
		metodo:  http.MethodPost,
		caminho: api.RotaRPC + "ListarMaquinas",
		corpo:   `{"args":[]}`,
		cab: map[string]string{
			"Authorization":         "Bearer " + tok.Token,
			api.CabecalhoVersao:     strconv.Itoa(api.Versao),
			api.CabecalhoComponente: central.ComponenteCLI,
			api.CabecalhoMaquina:    "chave-analaptop",
			api.CabecalhoHost:       "laptop",
		},
	})
	if wCLI.Code != http.StatusOK {
		t.Fatalf("CLI v%d = %d: %s", api.Versao, wCLI.Code, corpo(wCLI))
	}
	_, htmlComCLI := c.get("/maquinas")
	contem(t, htmlComCLI,
		"offline · timeout",
		"0/1",
		fmt.Sprintf("a API v%d encerrará o suporte à v%d", encerraMin, minVer),
		`class="maq-cmd">orq upgrade</code>`,
	)
}
