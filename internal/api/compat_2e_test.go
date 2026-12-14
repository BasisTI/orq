package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestCompatibilidadeRPCBloqueiaSemApagarEventos(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	c, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-compat", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	o, err := st.CriarOnda(ctx, c, central.NovaOnda{
		Titulo: "onda-compat",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 144}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 144}
	t0 := "2026-12-14T08:00:00Z"
	if _, err := st.RegistrarTelemetria(ctx, &c, u, central.NovoEventoTelemetria{
		Tipo:     "elegivel",
		Chave:    "compat-e1",
		OrigemEm: &t0,
	}); err != nil {
		t.Fatalf("RegistrarTelemetria: %v", err)
	}
	diarioAntes, err := st.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario antes: %v", err)
	}
	if len(diarioAntes) == 0 {
		t.Fatalf("esperava eventos no diário antes do teste de incompatibilidade")
	}

	mux := http.NewServeMux()
	srv := &api.Servidor{St: st}
	srv.Rotas(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	casos := []struct {
		versao     int
		metodo     string
		codigoQuer string
	}{
		{api.Versao - 2, "ReservarCapacidade", "cliente_desatualizado"},
		{api.Versao - 1, "RegistrarTelemetria", "cliente_desatualizado"},
		{api.Versao - 1, "ConsultarMetricas", "cliente_desatualizado"},
		{api.Versao + 1, "AtualizarStatus", "servidor_desatualizado"},
	}

	for _, tc := range casos {
		req, err := http.NewRequest(http.MethodPost, ts.URL+api.RotaRPC+tc.metodo, bytes.NewBufferString(`{"args":[]}`))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.CabecalhoVersao, strconv.Itoa(tc.versao))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s v%d): %v", tc.metodo, tc.versao, err)
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&env)
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict || env.Error.Code != tc.codigoQuer {
			t.Fatalf("%s com API v%d: status=%d code=%q, esperava 409 %q", tc.metodo, tc.versao, resp.StatusCode, env.Error.Code, tc.codigoQuer)
		}
	}

	// Conferir que nenhum evento anterior foi apagado ou alterado.
	diarioDepois, err := st.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario depois: %v", err)
	}
	if len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("diário mudou após operações bloqueadas por versão: antes=%d depois=%d", len(diarioAntes), len(diarioDepois))
	}
	ondaDepois, err := st.VerOnda(ctx, o.ID)
	if err != nil {
		t.Fatalf("VerOnda: %v", err)
	}
	if len(ondaDepois.US) != 1 || len(ondaDepois.US[0].Telemetria) != 1 {
		t.Fatalf("estado da US alterado após bloqueios por incompatibilidade: %+v", ondaDepois.US)
	}
}

func filtrarMigrationsAte(t *testing.T, maxVersao int) fs.FS {
	t.Helper()
	// Lê as migrations reais do diretório ../central/migrations.
	orig := fstest.MapFS{}
	baseFS := os.DirFS("../central")
	entries, err := fs.ReadDir(baseFS, "migrations")
	if err != nil {
		t.Fatalf("ReadDir migrations: %v", err)
	}
	for _, e := range entries {
		partes := strings.SplitN(e.Name(), "_", 2)
		n, err := strconv.Atoi(partes[0])
		if err != nil {
			t.Fatalf("nome migration %s: %v", e.Name(), err)
		}
		if n > maxVersao {
			continue
		}
		b, err := fs.ReadFile(baseFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		orig["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}
	return orig
}

func TestAtualizacaoCoordenadaERollbackBancoAditivo(t *testing.T) {
	url := pgteste.Novo(t)
	ctx := context.Background()

	// Fase 1: servidor anterior (schema 22 / equivalente à 2C API 8) abre o banco e grava dados.
	stAntigo, err := central.OpenCom(ctx, url, central.Opcoes{Migracoes: filtrarMigrationsAte(t, 22)})
	if err != nil {
		t.Fatalf("OpenCom schema 22: %v", err)
	}
	c, err := stAntigo.RegistrarCoord(ctx, central.Registro{Nome: "coord-roll", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord schema 22: %v", err)
	}
	o, err := stAntigo.CriarOnda(ctx, c, central.NovaOnda{
		Titulo: "onda-rollback",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 300}},
	})
	if err != nil {
		t.Fatalf("CriarOnda schema 22: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 300}
	if _, _, err := stAntigo.AdicionarMR(ctx, &c, u, "https://github.com/BasisTI/orq/pull/300"); err != nil {
		t.Fatalf("AdicionarMR schema 22: %v", err)
	}
	diarioFase1, err := stAntigo.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario fase 1: %v", err)
	}
	_ = stAntigo.Close()

	// Fase 2: atualização coordenada — servidor novo (schema 23 / API 10) migra o banco e grava CI.
	stNovo, err := central.Open(ctx, url)
	if err != nil {
		t.Fatalf("Open schema 23: %v", err)
	}
	vNovo, err := stNovo.Versoes(ctx)
	if err != nil {
		t.Fatalf("Versoes fase 2: %v", err)
	}
	if vNovo.Banco != central.Schema() || !vNovo.PodeLer(22) || !vNovo.PodeEscrever(22) {
		t.Fatalf("esperava banco compatível com rollback para schema 22: %+v", vNovo)
	}
	iniCI := "2026-12-14T09:00:00Z"
	fimCI := "2026-12-14T09:02:00Z"
	if _, err := stNovo.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja:                "github",
		Instancia:            "github.com",
		Projeto:              "BasisTI/orq",
		MRIID:                300,
		MRURL:                "https://github.com/BasisTI/orq/pull/300",
		SHA:                  "1111111111111111111111111111111111111111",
		PipelineID:           10,
		PipelineStatus:       "success",
		EstadoAceite:         central.EstadoAceiteAceita,
		PipelineCriadaEm:     &iniCI,
		PipelineFinalizadaEm: &fimCI,
	}); err != nil {
		t.Fatalf("RegistrarObservacaoCI fase 2: %v", err)
	}
	relFase2, err := stNovo.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas fase 2: %v", err)
	}
	if relFase2.Resumo.EsperaCI.Amostras != 1 || *relFase2.Resumo.EsperaCI.P50S != 120 {
		t.Fatalf("esperava espera_ci=120s na fase 2, veio %+v", relFase2.Resumo.EsperaCI)
	}
	_ = stNovo.Close()

	// Fase 3: rollback — servidor schema 22 reabre o mesmo banco já em schema 23, lê tudo e escreve!
	stRollback, err := central.OpenCom(ctx, url, central.Opcoes{Migracoes: filtrarMigrationsAte(t, 22)})
	if err != nil {
		t.Fatalf("OpenCom rollback schema 22: %v", err)
	}
	diarioRollback, err := stRollback.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario rollback: %v", err)
	}
	if len(diarioRollback) < len(diarioFase1) {
		t.Fatalf("eventos perdidos após rollback: fase1=%d rollback=%d", len(diarioFase1), len(diarioRollback))
	}
	if _, alterada, err := stRollback.AtualizarStatus(ctx, &c, u, central.MudancaStatus{Status: "exec"}); err != nil || !alterada {
		t.Fatalf("escrita no rollback schema 22 falhou: alterada=%v err=%v", alterada, err)
	}
	_ = stRollback.Close()

	// Fase 4: nova virada para schema 23 comprova que todos os eventos (pré-virada, CI e rollback) estão íntegros.
	stFinal, err := central.Open(ctx, url)
	if err != nil {
		t.Fatalf("Open final: %v", err)
	}
	t.Cleanup(func() { _ = stFinal.Close() })
	relFinal, err := stFinal.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas final: %v", err)
	}
	if relFinal.Resumo.EsperaCI.Amostras != 1 || *relFinal.Resumo.EsperaCI.P50S != 120 {
		t.Fatalf("dados de CI foram perdidos após rollback: %+v", relFinal.Resumo.EsperaCI)
	}
	diarioFinal, err := stFinal.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario final: %v", err)
	}
	if len(diarioFinal) <= len(diarioFase1) {
		t.Fatalf("esperava eventos do rollback preservados: fase1=%d final=%d", len(diarioFase1), len(diarioFinal))
	}
}
