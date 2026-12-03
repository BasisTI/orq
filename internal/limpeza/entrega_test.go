package limpeza

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// falhas do transporte no registro dos eventos.
const (
	semFalha      = iota
	caiAntes      // a conexão cai antes de o pedido chegar à store
	perdeResposta // a store grava e a resposta se perde
)

type transporte struct {
	mu   sync.Mutex
	modo int
}

func (tr *transporte) usar(modo int) { tr.mu.Lock(); tr.modo = modo; tr.mu.Unlock() }

// pelaAPI põe o Limpador para falar com um orq servidor de verdade, por HTTP, através de um
// repasse que falha nos RPCs RegistrarExternos e RegistrarExternosOnda conforme o modo.
func (c *cen) pelaAPI() *transporte {
	c.t.Helper()
	destino, err := url.Parse(apiteste.Servidor(c.t, c.banco))
	if err != nil {
		c.t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(destino)
	diretor := proxy.Director
	proxy.Director = func(r *http.Request) {
		diretor(r)
		r.Host = destino.Host
		r.Header["X-Forwarded-For"] = nil
	}
	tr := &transporte{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tr.mu.Lock()
		modo := tr.modo
		tr.mu.Unlock()
		if strings.Contains(r.URL.Path, "RegistrarExternos") {
			switch modo {
			case caiAntes:
				panic(http.ErrAbortHandler)
			case perdeResposta:
				proxy.ServeHTTP(httptest.NewRecorder(), r)
				panic(http.ErrAbortHandler)
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	c.t.Cleanup(ts.Close)
	cli, err := api.Novo(ts.URL, api.Opcoes{})
	if err != nil {
		c.t.Fatal(err)
	}
	c.l.St = cli
	return tr
}

// registros conta os eventos de limpeza do diário por "tipo|tipo do item|alvo".
func (c *cen) registros() map[string]int {
	c.t.Helper()
	es, err := c.st.Diario(context.Background(), nil, central.FiltroDiario{OndaID: c.ondaID})
	if err != nil {
		c.t.Fatal(err)
	}
	n := map[string]int{}
	for _, e := range es {
		if strings.HasPrefix(e.Tipo, "limpar.") {
			n[fmt.Sprintf("%s %s", e.Tipo, string(e.Detalhe))]++
		}
	}
	return n
}

func contarRegistros(n map[string]int, tipo, trecho string) (total int) {
	for k, v := range n {
		if strings.HasPrefix(k, tipo+" ") && strings.Contains(k, trecho) {
			total += v
		}
	}
	return total
}

// A API cai no registro das remoções da US, depois de o worktree e a pasta de trabalho (com o
// recursos.json) terem sumido: um daemon que volta depois, sem memória, entrega os eventos, um por
// remoção, tanto se o servidor não gravou quanto se gravou e a resposta se perdeu.
func TestRemocoesDaUSChegamAoDiarioDepoisDaQuedaDaAPI(t *testing.T) {
	for nome, modo := range map[string]int{"cai antes de gravar": caiAntes, "grava e perde a resposta": perdeResposta} {
		t.Run(nome, func(t *testing.T) {
			c := novo(t)
			c.mergeNaMain(false, false)
			c.dockerUS()
			c.mesclarNoBanco()
			tr := c.pelaAPI()
			tr.usar(modo)
			if err := (&Auto{L: c.l}).Ciclo(context.Background()); err == nil {
				t.Fatal("a falha do registro tem de voltar ao daemon")
			}
			if existe(c.wt) || existe(c.trabalho()) {
				t.Fatal("o cenário pede worktree e pasta de trabalho já removidos")
			}
			// Com a falha persistindo, nada se perde nem se duplica.
			if err := (&Auto{L: c.l}).Ciclo(context.Background()); err == nil {
				t.Fatal("com o registro ainda falhando, o ciclo tem de dizer")
			}
			tr.usar(semFalha)
			c.docker("orq.us", "orq/13", "", "", "", "")
			for range 3 {
				if err := (&Auto{L: c.l}).Ciclo(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if restos, _ := filepath.Glob(filepath.Join(c.l.dirEventos(), "*")); len(restos) != 0 {
				t.Errorf("lotes confirmados ficaram: %q", restos)
			}
			n := c.registros()
			for _, tipo := range []string{`"tipo":"worktree"`, `"tipo":"branch_local"`, `"tipo":"branch_remota"`, `"tipo":"pasta_tmp"`, `"tipo":"pasta_trabalho"`, `"tipo":"pane"`, `"tipo":"docker_volume"`} {
				if got := contarRegistros(n, "limpar.removido", tipo); got != 1 {
					t.Errorf("limpar.removido com %s = %d, queria 1\n%v", tipo, got, n)
				}
			}
			if o, err := c.st.VerOnda(context.Background(), c.ondaID); err != nil || o.EncerradaEm == nil {
				t.Errorf("a onda não encerrou depois da volta: %+v, %v", o, err)
			}
		})
	}
}

// O mesmo vale para o Docker da onda e para o registro do encerramento dela.
func TestRemocoesDaOndaChegamAoDiarioDepoisDaQuedaDaAPI(t *testing.T) {
	for nome, modo := range map[string]int{"cai antes de gravar": caiAntes, "grava e perde a resposta": perdeResposta} {
		t.Run(nome, func(t *testing.T) {
			c := novo(t)
			c.mergeNaMain(false, false)
			c.mesclarNoBanco()
			// A US é limpa e registrada com a API no ar; a falha começa no Docker da onda.
			c.docker("orq.onda", fmt.Sprint(c.ondaID), "", "", "onda-volume", "")
			tr := c.pelaAPI()
			c.l.antesDoItem = func(i *Item) {
				if i.Tipo == "docker_volume" {
					tr.usar(modo)
				}
			}
			if err := (&Auto{L: c.l}).Ciclo(context.Background()); err == nil {
				t.Fatal("a falha do registro tem de voltar ao daemon")
			}
			c.l.antesDoItem = nil
			c.docker("orq.onda", fmt.Sprint(c.ondaID), "", "", "", "")
			tr.usar(semFalha)
			for range 3 {
				if err := (&Auto{L: c.l}).Ciclo(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			n := c.registros()
			if got := contarRegistros(n, "limpar.removido", `"alvo":"onda-volume"`); got != 1 {
				t.Errorf("remoção do volume da onda = %d, queria 1\n%v", got, n)
			}
			if got := contarRegistros(n, "limpar.onda", "encerrada pelo daemon"); got != 1 {
				t.Errorf("limpar.onda = %d, queria 1\n%v", got, n)
			}
		})
	}
}

// A queda só no registro do encerramento (a onda já fechada) não perde o limpar.onda.
func TestRegistroDoEncerramentoDaOndaSobreviveAQueda(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.mesclarNoBanco()
	tr := c.pelaAPI()
	a := &Auto{L: c.l, antesDeEncerrar: func() { tr.usar(caiAntes) }}
	if err := a.Ciclo(context.Background()); err == nil {
		t.Fatal("a falha do registro tem de voltar ao daemon")
	}
	tr.usar(semFalha)
	if err := (&Auto{L: c.l}).Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := contarRegistros(c.registros(), "limpar.onda", "encerrada pelo daemon"); got != 1 {
		t.Errorf("limpar.onda = %d, queria 1\n%v", got, c.registros())
	}
}

// Sem onde guardar os eventos, a limpeza não remove nada.
func TestLimpezaNaoRemoveSemOndeGuardarOsEventos(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.mesclarNoBanco()
	escrever(t, c.l.dirEventos(), "um arquivo no lugar da pasta")
	_, err := c.l.Limpar(context.Background(), &c.coord, c.u, Opcoes{})
	if err == nil || output.AsError(err).Code != "eventos_sem_destino" || !existe(c.wt) || !existe(c.trabalho()) {
		t.Fatalf("erro = %v; worktree %v", err, existe(c.wt))
	}
}

// Um lote que o servidor recusa de vez é posto de lado e não segura os outros; o entregue some.
func TestLoteRecusadoNaoSeguraOsOutros(t *testing.T) {
	c := novo(t)
	fantasma := refs.US{Projeto: "orq", Ref: 999}
	for i, u := range []refs.US{fantasma, c.u} {
		b := lote{US: &u, Eventos: []central.EventoExterno{{Tipo: "limpar.removido", Detalhe: map[string]any{"alvo": "x"}, Lote: fmt.Sprintf("ab%d", i)}}}
		if err := guardarLote(filepath.Join(c.l.dirEventos(), fmt.Sprintf("%d.json", i)), b); err != nil {
			t.Fatal(err)
		}
	}
	avisos, err := c.l.Entregar(context.Background())
	if err != nil || len(avisos) != 1 || !strings.Contains(avisos[0], "recusou") {
		t.Fatalf("avisos %q, %v", avisos, err)
	}
	restos, _ := filepath.Glob(filepath.Join(c.l.dirEventos(), "*"))
	if len(restos) != 1 || !strings.HasSuffix(restos[0], "0.json.recusado") {
		t.Fatalf("restos = %q", restos)
	}
	if got := contarRegistros(c.registros(), "limpar.removido", `"alvo":"x"`); got != 1 {
		t.Fatalf("o lote bom = %d", got)
	}
}
