package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Regressão Sério R1 (compatibilidade_acao_rpc):
// Servidor v26 negocia o contrato da 3ª recorrência técnica por versão do cliente:
//   - cliente v25 recebe redesenhar_tecnico em RegistrarAchadoRevisao e ConsultarRecorrencia;
//   - cliente v26 recebe trocar_executor em RegistrarAchadoRevisao e ConsultarRecorrencia.
func TestUS186R2CompatibilidadeAcaoTerceiraOcorrenciaV25VsV26(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srvURL, _ := apiteste.Autenticado(t, banco)

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-v26")
	if err != nil {
		t.Fatal(err)
	}
	mctx := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "ch-v26", Hostname: "host-v26"})
	if _, err := st.PulsarMaquina(mctx); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(mctx, central.Registro{Nome: "coord-v26", Pane: "w1:p1", Workspace: "w1", Modelo: "gemini-4-neon-medium"})
	if err != nil {
		t.Fatal(err)
	}
	usRef := refs.US{Projeto: "orq", Ref: 186}
	if _, err := st.CriarOnda(mctx, coord, central.NovaOnda{Titulo: "Onda Compat 186", Nome: "compat-186", US: []refs.US{usRef}}); err != nil {
		t.Fatal(err)
	}
	pr := "https://github.com/BasisTI/orq/pull/186"

	chamarAchado := func(versao int, rodada int, classe string) central.ResultadoAchadoRevisao {
		t.Helper()
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"RegistrarAchadoRevisao", versao, tok.Token, "ch-v26", "host-v26", map[string]any{
			"args": []any{&coord, usRef, central.NovoAchadoRevisao{
				Rodada:      rodada,
				PRURL:       pr,
				ClasseCausa: classe,
				Severidade:  "bloqueante",
				Variante:    fmt.Sprintf("v-%s-r%d", classe, rodada),
			}},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d RegistrarAchadoRevisao r%d = %d: %s", versao, rodada, resp.StatusCode, string(body))
		}
		var env struct {
			Result []json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &env); err != nil || len(env.Result) != 1 {
			t.Fatalf("v%d unmarshal: %v %s", versao, err, string(body))
		}
		var res central.ResultadoAchadoRevisao
		if err := json.Unmarshal(env.Result[0], &res); err != nil {
			t.Fatalf("v%d unmarshal item: %v", versao, err)
		}
		return res
	}

	chamarConsulta := func(versao int) central.RelatorioRecorrencia {
		t.Helper()
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarRecorrencia", versao, tok.Token, "ch-v26", "host-v26", map[string]any{
			"args": []any{&coord, central.FiltroRecorrencia{US: &usRef, PRURL: pr}},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d ConsultarRecorrencia = %d: %s", versao, resp.StatusCode, string(body))
		}
		var env struct {
			Result []json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &env); err != nil || len(env.Result) != 1 {
			t.Fatalf("v%d unmarshal consulta: %v %s", versao, err, string(body))
		}
		var rel central.RelatorioRecorrencia
		if err := json.Unmarshal(env.Result[0], &rel); err != nil {
			t.Fatalf("v%d unmarshal rel: %v", versao, err)
		}
		return rel
	}

	// Cliente v25: 3ª recorrência técnica recebe redesenhar_tecnico (contrato v25 preservado).
	for r := 1; r <= 3; r++ {
		res := chamarAchado(25, r, "classe_v25")
		if r == 3 && res.Avaliacao.Acao != central.AcaoClasseRedesenharTecnico {
			t.Fatalf("cliente v25 esperava redesenhar_tecnico na r3, veio %q", res.Avaliacao.Acao)
		}
	}

	// Cliente v26: 3ª recorrência técnica recebe trocar_executor.
	for r := 1; r <= 3; r++ {
		res := chamarAchado(26, r, "classe_v26")
		if r == 3 && res.Avaliacao.Acao != central.AcaoClasseTrocarExecutor {
			t.Fatalf("cliente v26 esperava trocar_executor na r3, veio %q", res.Avaliacao.Acao)
		}
	}

	// ConsultarRecorrencia negocia a ação conforme a versão do cliente.
	rel25 := chamarConsulta(25)
	for _, av := range rel25.Avaliacoes {
		if av.Acao != central.AcaoClasseRedesenharTecnico {
			t.Fatalf("ConsultarRecorrencia v25 devolveu %q para %s (esperava redesenhar_tecnico)", av.Acao, av.ClasseCausa)
		}
	}
	rel26 := chamarConsulta(26)
	for _, av := range rel26.Avaliacoes {
		if av.Acao != central.AcaoClasseTrocarExecutor {
			t.Fatalf("ConsultarRecorrencia v26 devolveu %q para %s (esperava trocar_executor)", av.Acao, av.ClasseCausa)
		}
	}
}
