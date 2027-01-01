package enriquecer_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
)

// CI end-to-end (2 ciclos reais): ciclo 1 sofre ErrCIIncerto (1 envio, aviso fica incerta);
// ciclo 2 o receptor responde com recibo válido e ObservadorCI promove o aviso para entregue
// com consultas >= 1, envios permanecendo 1 e 0 chamadas diretas a Store no teste (S12 R4).
func TestR4_S12_ObservadorCICiclo1IncertoCiclo2ReciboPromove(t *testing.T) {
	st, ctx := abrirStoreEnrR3(t, "m-ci-s12-r4")
	if _, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-ci-r4", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-ci-r4",
		InstanciaReceptorID: "rcp-ci-r4", InstanciaFingerprint: `{"pid":77}`,
	}); err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/app/pull/1204"
	sha := "1204120412041204120412041204120412041204"
	if _, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{
		MRURL: mrURL, Assinante: "coord-ci-r4", Coordenador: "coord-ci-r4", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pulls/1204") {
			_, _ = w.Write([]byte(`{"number":1204,"html_url":"` + mrURL + `","head":{"sha":"` + sha + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"id":904,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20,"slug":"build"}}]}`))
	}))
	defer srv.Close()

	envios, consultas := 0, 0
	reciboDisponivel := false
	obs := &enriquecer.ObservadorCI{
		St:     st,
		Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		Entregar: func(context.Context, central.AvisoCI) error {
			envios++
			return enriquecer.ErrCIIncerto
		},
		ConsultarRecibo: func(context.Context, central.AvisoCI) (string, bool, error) {
			consultas++
			if !reciboDisponivel {
				return "", false, nil
			}
			return "rec-rcp-ci-r4-1", true, nil
		},
	}

	// Ciclo 1: entrega incerta -> 1 envio, registro durável fica incerta, 0 pendentes normais.
	if err := obs.Ciclo(ctx); err == nil {
		t.Fatal("ciclo 1 deveria propagar ErrCIIncerto")
	}
	if envios != 1 {
		t.Fatalf("ciclo 1 deveria ter 1 envio, houve %d", envios)
	}
	incertas, err := st.AvisosCIIncertosParaReconciliar(ctx)
	if err != nil || len(incertas) != 1 {
		t.Fatalf("após ciclo 1 deveria haver 1 aviso CI incerta, veio len=%d err=%v", len(incertas), err)
	}
	if pend, _ := st.AvisosCIPendentes(ctx); len(pend) != 0 {
		t.Fatalf("aviso incerta não pode aparecer em AvisosCIPendentes: %d", len(pend))
	}

	// Ciclo 2: receptor responde recibo válido -> promove sem reenviar.
	reciboDisponivel = true
	if err := obs.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo 2 (reconciliação) falhou: %v", err)
	}
	if consultas < 1 {
		t.Fatalf("ciclo 2 deveria consultar recibos no receptor (consultas=%d)", consultas)
	}
	if envios != 1 {
		t.Fatalf("ciclo 2 não pode reenviar (envios=%d, esperado 1)", envios)
	}
	if restam, err := st.AvisosCIIncertosParaReconciliar(ctx); err != nil || len(restam) != 0 {
		t.Fatalf("aviso deveria ter saído de incerta após recibo válido: len=%d err=%v", len(restam), err)
	}
	if pend, _ := st.AvisosCIPendentes(ctx); len(pend) != 0 {
		t.Fatalf("nenhum aviso CI deve permanecer pendente: %d", len(pend))
	}
}
