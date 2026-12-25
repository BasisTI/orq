package enriquecer_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func abrirStoreEnrR3(t *testing.T, chaveMaq string) (*central.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: chaveMaq, Hostname: chaveMaq}),
		central.VersaoAPIDesktop,
	)
	return st, ctx
}

func TestR3_DeltaS9_CacheCoreDivergenteGravaErroSemPoluirA(t *testing.T) {
	st, ctx := abrirStoreEnrR3(t, "m-ds9")

	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-a", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "A",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, central.NovaOnda{Nome: "onda-a", Titulo: "Onda A", US: []refs.US{{Projeto: "orq", Ref: 159}}}); err != nil {
		t.Fatal(err)
	}

	e := &enriquecer.Enriquecedor{
		St: st,
		ConsultarDesktop: func(_ context.Context, canal string) (central.SessaoHerdr, error) {
			return central.SessaoHerdr{
				Runtime:      central.RuntimeHerdrCore,
				CanalRuntime: canal,
				CoreID:       "B",
				Panes: map[string]central.PaneHerdr{
					"t7": {Agente: "claude", Status: "working"},
				},
			}, nil
		},
	}
	res, err := e.AtualizarHerdr(ctx)
	if err != nil {
		t.Fatalf("AtualizarHerdr: %v", err)
	}
	if len(res.Erros) == 0 || res.Erros[0].Erro.Codigo != "core_id_divergente" {
		t.Fatalf("esperado erro core_id_divergente, veio %+v", res.Erros)
	}

	cs, err := st.LerCache(ctx, central.FonteHerdr)
	if err != nil {
		t.Fatal(err)
	}
	achou := false
	for k, cA := range cs {
		if !strings.HasSuffix(k, ":sessao:herdr-core:qa:A") && k != "sessao:herdr-core:qa:A" {
			continue
		}
		achou = true
		if cA.Erro == nil || cA.Erro.Codigo != "core_id_divergente" {
			t.Fatalf("esperado erro core_id_divergente na chave %q, veio %+v", k, cA.Erro)
		}
		if strings.Contains(string(cA.Valor), `"core_id":"B"`) || strings.Contains(string(cA.Valor), `"working"`) {
			t.Fatalf("cache de A foi poluído com dados de B: %s", string(cA.Valor))
		}
	}
	if !achou {
		t.Fatalf("chave de A não encontrada no cache: %+v", cs)
	}
}

func TestR3_S9_DaemonAssinaEventosPorCanalDinamico(t *testing.T) {
	st, ctx := abrirStoreEnrR3(t, "m-s9")

	cQA, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-qa", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-qa",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, cQA, central.NovaOnda{Nome: "onda-qa", Titulo: "Onda QA", US: []refs.US{{Projeto: "orq", Ref: 159}}}); err != nil {
		t.Fatal(err)
	}
	cTrab, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-trab", Pane: "t2", Runtime: central.RuntimeHerdrCore, CanalRuntime: "trabalho", CoreID: "core-trab",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, cTrab, central.NovaOnda{Nome: "onda-trab", Titulo: "Onda Trab", US: []refs.US{{Projeto: "orq", Ref: 160}}}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	assinados := map[string]int{}
	reconciliacoesTrabalho := 0
	pronto := make(chan struct{})
	var once sync.Once

	e := &enriquecer.Enriquecedor{
		St: st,
		ConsultarDesktop: func(_ context.Context, canal string) (central.SessaoHerdr, error) {
			mu.Lock()
			if canal == "trabalho" {
				reconciliacoesTrabalho++
			}
			mu.Unlock()
			coreID := "core-" + canal
			return central.SessaoHerdr{Runtime: central.RuntimeHerdrCore, CanalRuntime: canal, CoreID: coreID, Panes: map[string]central.PaneHerdr{}}, nil
		},
	}

	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &enriquecer.Daemon{
		E:    e,
		Tick: 50 * time.Millisecond,
		EventosDesktopCanal: func(ectx context.Context, canal string, aoEvento func()) error {
			mu.Lock()
			assinados[canal]++
			temAmbos := assinados["qa"] > 0 && assinados["trabalho"] > 0
			mu.Unlock()
			if canal == "trabalho" {
				aoEvento()
			}
			if temAmbos {
				once.Do(func() { close(pronto) })
			}
			<-ectx.Done()
			return ectx.Err()
		},
	}
	done := make(chan error, 1)
	go func() { done <- d.Rodar(dctx) }()

	select {
	case <-pronto:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("timeout esperando assinaturas independentes para qa e trabalho: %+v", assinados)
	}
	time.Sleep(120 * time.Millisecond)
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if assinados["qa"] == 0 || assinados["trabalho"] == 0 {
		t.Fatalf("esperado assinaturas para qa e trabalho, veio %+v", assinados)
	}
	if reconciliacoesTrabalho < 2 {
		t.Fatalf("esperado reconciliação disparada no canal trabalho após missed, houve %d", reconciliacoesTrabalho)
	}
}

func TestR3_S12_ObservadorCIRecuperaReciboDeReservaExpirada(t *testing.T) {
	st, ctx := abrirStoreEnrR3(t, "m-ci-s12")

	if _, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-ci", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-ci",
		InstanciaReceptorID: "rcp-ci", InstanciaFingerprint: `{"pid":77}`,
	}); err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/app/pull/120"
	sha := "1200120012001200120012001200120012001200"
	if _, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{
		MRURL: mrURL, Assinante: "coord-ci", Coordenador: "coord-ci", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pulls/120") {
			_, _ = w.Write([]byte(`{"number":120,"html_url":"` + mrURL + `","head":{"sha":"` + sha + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"id":901,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20,"slug":"build"}}]}`))
	}))
	defer srv.Close()

	envios := 0
	obs1 := &enriquecer.ObservadorCI{
		St:     st,
		Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		Entregar: func(context.Context, central.AvisoCI) error {
			envios++
			return enriquecer.ErrCIIncerto
		},
	}
	_ = obs1.Ciclo(ctx)
	if envios != 1 {
		t.Fatalf("esperado 1 envio inicial, houve %d", envios)
	}

	sinais, err := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{MRURL: mrURL})
	if err != nil || len(sinais) == 0 {
		t.Fatalf("ListarSinaisCI: len=%d err=%v", len(sinais), err)
	}
	if err := st.ConfirmarEntregaAvisoCI(ctx, "daemon-ci-novo", central.ChaveAvisoCI{
		SinalID: sinais[0].ID, Assinante: "coord-ci",
	}, central.StatusAvisoEntregue, "recibo:rec-rcp-ci-999"); err != nil {
		t.Fatalf("promoção incerta->entregue com recibo comprovado falhou: %v", err)
	}
	pend, err := st.AvisosCIPendentes(ctx)
	if err != nil || len(pend) != 0 {
		t.Fatalf("esperado 0 pendentes após promoção por recibo, veio %d err=%v", len(pend), err)
	}
}
