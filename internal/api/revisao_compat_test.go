package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRevisaoTelemetriaMetricasIdaEVoltaECompatibilidadeAPI(t *testing.T) {
	ctx := context.Background()
	st, c, baseURL := novo(t)
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t", Nome: "onda-87", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Ref: 87}}}); err != nil {
		t.Fatal(err)
	}
	mod, esf := "gpt-6.3-astra", "medium"
	rev, err := c.RegistrarRevisao(ctx, &coord, refs.US{Ref: 87}, central.NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Modelo:    &mod,
		Esforco:   &esf,
		Achados:   &central.AchadosRevisao{},
	})
	if err != nil || !rev.Criada || rev.Revisao.Achados == nil || rev.Revisao.Achados.Total() != 0 {
		t.Fatalf("RegistrarRevisao = %+v, %v", rev, err)
	}
	// Verifica que os campos de identidade da tentativa produtora (reserva_id, geracao, pane)
	// atravessam o RPC JSON sem perda silenciosa e são conferidos na Store.
	var resInex int64 = 99999
	var genInex int64 = 7
	paneInex := "w1:p99"
	if _, err := c.RegistrarRevisao(ctx, &coord, refs.US{Ref: 87}, central.NovaRevisao{
		Rodada:    2,
		ReservaID: &resInex,
		Geracao:   &genInex,
		Pane:      &paneInex,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{},
	}); err == nil {
		t.Fatalf("esperava rejeição RPC para tentativa produtora encerrada/inexistente")
	}
	orig := "2026-12-13T10:00:00Z"
	tel, err := c.RegistrarTelemetria(ctx, &coord, refs.US{Ref: 87}, central.NovoEventoTelemetria{
		Tipo:     "elegivel",
		Chave:    "c1-eleg",
		OrigemEm: &orig,
	})
	if err != nil || !tel.Criado {
		t.Fatalf("RegistrarTelemetria = %+v, %v", tel, err)
	}
	eu := central.ComUsuario(ctx, central.Usuario{ID: "ana", Nome: "Ana"})
	md, err := st.ConsultarMetricas(eu, nil, central.FiltroMetricas{Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	mr, err := c.ConsultarMetricas(ctx, nil, central.FiltroMetricas{Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	igualJSON(t, "metricas", md, mr)

	// Compatibilidade cliente/servidor tratada separadamente do banco:
	// cliente API 6 em servidor API 7 -> cliente_desatualizado (409);
	// cliente API 8 em servidor API 7 -> servidor_desatualizado (409).
	for ver, querCodigo := range map[int]string{
		api.Versao - 1: "cliente_desatualizado",
		api.Versao + 1: "servidor_desatualizado",
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+api.RotaRPC+"ListarCoords", bytes.NewReader([]byte(`{"args":[]}`)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.CabecalhoVersao, strconv.Itoa(ver))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&env)
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict || env.Error.Code != querCodigo {
			t.Errorf("API %d -> status=%d code=%q, queria 409 %q", ver, resp.StatusCode, env.Error.Code, querCodigo)
		}
	}
}
