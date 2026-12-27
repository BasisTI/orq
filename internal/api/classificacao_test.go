package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestClassificacaoContrato(t *testing.T) {
	st, c, url := novo(t)
	ctx := context.Background()
	co, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w1:p1"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 170}
	o, err := c.CriarOnda(ctx, co, central.NovaOnda{Titulo: "classificação", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	f := central.FiltroContexto{US: &u}
	st.PoliticaAPI = api.PoliticaPadrao()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	quem := central.ComUsuario(ctx, ana)
	tok, err := st.GerarTokenMaquina(quem, ana.ID, "preflight")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(central.ComMaquina(quem, central.MaquinaLocal{Chave: "maq-classe", Hostname: "teste"})); err != nil {
		t.Fatal(err)
	}
	antes, err := st.ContarDiario(quem, nil, central.FiltroDiario{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ver := range api.VersoesSuportadas() {
		for _, rota := range []string{api.RotaRPC, api.RotaPreflightRPC} {
			token, chave := "", ""
			if rota == api.RotaPreflightRPC {
				token, chave = tok.Token, "maq-classe"
			}
			resp, b := chamarComCabecalhos(t, url, rota+"ConsultarContexto", ver, token, chave, "", map[string]any{"args": []any{nil, f}})
			if resp.StatusCode != 200 || strings.Contains(string(b), `"classificacao":null`) != (ver >= central.APIClassificacao) {
				t.Fatalf("v%d: %s", ver, b)
			}
		}
		resp, b := chamarComCabecalhos(t, url, api.RotaRPC+"ConsultarMetricas", ver, "", "", "", map[string]any{"args": []any{nil, central.FiltroMetricas{US: &u}}})
		if resp.StatusCode != 200 || strings.Contains(string(b), `"classificacoes"`) != (ver >= central.APIClassificacao) {
			t.Fatalf("v%d: %s", ver, b)
		}
	}
	resp, b := chamarComCabecalhos(t, url, api.RotaPreflightRPC+"RegistrarClassificacao", api.Versao, tok.Token, "maq-classe", "", map[string]any{})
	if resp.StatusCode != 403 || !strings.Contains(string(b), "operacao_nao_permitida_em_leitura") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	depois, err := st.ContarDiario(quem, nil, central.FiltroDiario{})
	if err != nil || antes != depois {
		t.Fatalf("diário %d -> %d: %v", antes, depois, err)
	}
	tokens, err := st.ListarTokensMaquina(quem, ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tokens {
		if tk.ID == tok.ID && tk.UltimoUso != nil {
			t.Fatal("pré-voo marcou uso")
		}
	}
	maquinas, err := st.ListarMaquinas(quem)
	if err != nil {
		t.Fatal(err)
	}
	for _, maq := range maquinas {
		if maq.Compatibilidade != nil && maq.Compatibilidade.CLI != nil {
			t.Fatal("pré-voo gravou diagnóstico")
		}
	}
	for i := 0; i < 2; i++ {
		x, err := st.ConsultarContexto(ctx, nil, f)
		if err != nil {
			t.Fatal(err)
		}
		y, err := c.ConsultarContexto(ctx, nil, f)
		if err != nil {
			t.Fatal(err)
		}
		igualJSON(t, "classificação", x.US[0].Classificacao, y.US[0].Classificacao)
		raw, _ := json.Marshal(y)
		if !strings.Contains(string(raw), `"classificacao":`) || (y.US[0].Classificacao.Valor == nil) != (i == 0) {
			t.Fatal(string(raw))
		}
		if i == 1 {
			resp, b := chamarComCabecalhos(t, url, api.RotaRPC+"ConsultarContexto", api.Versao, "", "", "", map[string]any{"args": []any{nil, f}})
			if resp.StatusCode != 200 || !strings.Contains(string(b), "media->alta & <risco>") {
				t.Fatal("justificativa escapada na resposta HTTP")
			}
		}
		if i == 0 {
			_, err = c.RegistrarClassificacao(ctx, nil, u, central.PedidoClassificacao{OndaID: o.ID, Ciclo: 1, DadosClassificacao: central.DadosClassificacao{Complexidade: "simples", Fluxo: "direto", Origem: "manual", Justificativa: "media->alta & <risco>"}})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	// A v22 mantém as esperas da #169. A classificação preenchida só
	// atravessa o protocolo a partir da v23, inclusive na rota de pré-voo.
	p := central.PedidoEspera{OndaID: o.ID, Ciclo: 1, Chave: "r3", ConducaoTecnica: central.ConducaoTecnica{Motivo: "CI", Responsavel: "Ana", ProximaAcao: "testar", Condicao: "ambiente online"}}
	if _, err := c.RegistrarEsperaTecnica(ctx, &co, u, p); err != nil {
		t.Fatal(err)
	}
	for _, v := range api.VersoesSuportadas() {
		for _, rota := range []string{api.RotaRPC, api.RotaPreflightRPC} {
			resp, b := chamarComCabecalhos(t, url, rota+"ConsultarContexto", v, "", "", "", map[string]any{"args": []any{nil, f}})
			if resp.StatusCode != 200 || strings.Contains(string(b), `"classificacao":`) != (v >= 23) || (v >= 22 && !strings.Contains(string(b), `"esperas_tecnicas":[{`)) {
				t.Errorf("contexto incompatível com v%d em %s (HTTP %d)", v, rota, resp.StatusCode)
			}
		}
		resp, b := chamarComCabecalhos(t, url, api.RotaRPC+"ConsultarMetricas", v, "", "", "", map[string]any{"args": []any{nil, central.FiltroMetricas{US: &u}}})
		if resp.StatusCode != 200 || strings.Contains(string(b), `"classificacoes":`) != (v >= 23) ||
			strings.Contains(string(b), `"tempos_por_onda":`) != (v >= 24) {
			t.Errorf("métricas incompatíveis com v%d", v)
		}
	}
}
