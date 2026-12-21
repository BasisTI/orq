package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func compararEventosPrefixo(t *testing.T, contexto string, esperados, atuais []central.Evento) {
	t.Helper()
	if len(atuais) < len(esperados) {
		t.Fatalf("%s: eventos perdidos: esperava ao menos %d, veio %d", contexto, len(esperados), len(atuais))
	}
	for i, exp := range esperados {
		got := atuais[i]
		if !reflect.DeepEqual(got, exp) {
			t.Fatalf("%s: evento[%d] divergiu:\n  esperado: %+v detalhe=%s\n  obtido:   %+v detalhe=%s",
				contexto, i, exp, string(exp.Detalhe), got, string(got.Detalhe))
		}
	}
}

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
		{api.VersaoMinima - 2, "ReservarCapacidade", "cliente_desatualizado"},
		{api.VersaoMinima - 1, "RegistrarTelemetria", "cliente_desatualizado"},
		{api.VersaoMinima - 1, "ConsultarMetricas", "cliente_desatualizado"},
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

	// Conferir que nenhum evento anterior foi apagado ou alterado (por ID, tipo, alvo e detalhe).
	diarioDepois, err := st.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario depois: %v", err)
	}
	if len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("diário mudou após operações bloqueadas por versão: antes=%d depois=%d", len(diarioAntes), len(diarioDepois))
	}
	compararEventosPrefixo(t, "bloqueio RPC", diarioAntes, diarioDepois)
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

// subirServidorAPIAnterior simula um servidor RPC da versão anterior (versaoAntiga = api.Versao - 1):
// aceita apenas X-Orq-Api == versaoAntiga e recusa clientes mais novos com servidor_desatualizado.
func subirServidorAPIAnterior(t *testing.T, st *central.Store, versaoAntiga int) *httptest.Server {
	t.Helper()
	muxReal := http.NewServeMux()
	(&api.Servidor{St: st}).Rotas(muxReal)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get(api.CabecalhoVersao)
		v, err := strconv.Atoi(h)
		if err != nil || v > versaoAntiga {
			api.EscreverErro(w, http.StatusConflict, &output.Error{
				Code:     "servidor_desatualizado",
				Cause:    "o cliente fala uma API mais nova que este servidor anterior",
				Recovery: "atualize o servidor",
				Exit:     output.ExitConflict,
			})
			return
		}
		if v < versaoAntiga {
			api.EscreverErro(w, http.StatusConflict, &output.Error{
				Code:     "cliente_desatualizado",
				Cause:    "cliente mais velho que o servidor anterior",
				Recovery: "atualize o cliente",
				Exit:     output.ExitConflict,
			})
			return
		}
		// Reescreve o cabeçalho internamente para despachar na store local mantendo o contrato RPC da versão anterior.
		r2 := r.Clone(r.Context())
		r2.Header = r.Header.Clone()
		r2.Header.Set(api.CabecalhoVersao, strconv.Itoa(api.Versao))
		muxReal.ServeHTTP(w, r2)
	}))
}

func chamarRPCCustomVersao(t *testing.T, baseURL string, versao int, metodo string, args []any) (int, []byte) {
	t.Helper()
	corpo, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		t.Fatalf("Marshal args: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+api.RotaRPC+metodo, bytes.NewReader(corpo))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.CabecalhoVersao, strconv.Itoa(versao))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s: %v", metodo, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func TestAtualizacaoCoordenadaERollbackRPCComPreservacaoDeEventos(t *testing.T) {
	urlBanco := pgteste.Novo(t)
	ctx := context.Background()
	versaoAnterior := api.Versao - 1

	// Fase 1: servidor anterior (schema 22, API v9) + cliente v9 gravam onda, US e MR via RPC.
	stAntigo, err := central.OpenCom(ctx, urlBanco, central.Opcoes{Migracoes: filtrarMigrationsAte(t, 22)})
	if err != nil {
		t.Fatalf("OpenCom schema 22: %v", err)
	}
	srvAntigo := subirServidorAPIAnterior(t, stAntigo, versaoAnterior)

	// Cliente v10 contra servidor v9 deve falhar com servidor_desatualizado!
	cliV10ContraV9, err := api.Novo(srvAntigo.URL, api.Opcoes{})
	if err != nil {
		t.Fatalf("api.Novo v10: %v", err)
	}
	if _, err := cliV10ContraV9.ListarCoords(ctx); output.AsError(err).Code != "servidor_desatualizado" {
		t.Fatalf("cliente v10 contra servidor v9 deveria falhar com servidor_desatualizado, veio %v", err)
	}
	_ = cliV10ContraV9.Close()

	// Cliente v9 grava coordenador, onda e MR via RPC v9.
	stCode, body := chamarRPCCustomVersao(t, srvAntigo.URL, versaoAnterior, "RegistrarCoord", []any{central.Registro{Nome: "coord-roll", Pane: "w1:p1"}})
	if stCode != http.StatusOK {
		t.Fatalf("RegistrarCoord v9: status=%d body=%s", stCode, string(body))
	}
	var resCoord struct {
		Result []central.Coordenador `json:"result"`
	}
	if err := json.Unmarshal(body, &resCoord); err != nil || len(resCoord.Result) != 1 {
		t.Fatalf("decode coord v9: %v body=%s", err, string(body))
	}
	c := resCoord.Result[0]

	stCode, body = chamarRPCCustomVersao(t, srvAntigo.URL, versaoAnterior, "CriarOnda", []any{c, central.NovaOnda{
		Titulo: "onda-rollback",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 300}},
	}})
	if stCode != http.StatusOK {
		t.Fatalf("CriarOnda v9: status=%d body=%s", stCode, string(body))
	}
	var resOnda struct {
		Result []central.Onda `json:"result"`
	}
	if err := json.Unmarshal(body, &resOnda); err != nil || len(resOnda.Result) != 1 {
		t.Fatalf("decode onda v9: %v", err)
	}
	o := resOnda.Result[0]
	u := refs.US{Projeto: "orq", Ref: 300}
	if code, b := chamarRPCCustomVersao(t, srvAntigo.URL, versaoAnterior, "AdicionarMR", []any{&c, u, "https://github.com/BasisTI/orq/pull/300"}); code != http.StatusOK {
		t.Fatalf("AdicionarMR v9: status=%d body=%s", code, string(b))
	}
	diarioFase1, err := stAntigo.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario fase 1: %v", err)
	}
	srvAntigo.Close()
	_ = stAntigo.Close()

	// Fase 2: atualização coordenada — servidor v10 (schema 24) sobe no mesmo banco, migra aditivamente,
	// recusa cliente v9 e atende cliente v10 gravando CI e consultando métricas 2E.
	stNovo, err := central.Open(ctx, urlBanco)
	if err != nil {
		t.Fatalf("Open schema atual: %v", err)
	}
	vNovo, err := stNovo.Versoes(ctx)
	if err != nil {
		t.Fatalf("Versoes fase 2: %v", err)
	}
	// US #158: migration 0030 eleva escritor-minimo para 30 mantendo leitor-minimo 17:
	// schema 22 segue compatível para leitura no rollback, mas escrita de binário antigo é impedida.
	if vNovo.Banco != central.Schema() || !vNovo.PodeLer(22) || vNovo.PodeEscrever(22) {
		t.Fatalf("esperava PodeLer(22)=true e PodeEscrever(22)=false no schema %d: %+v", central.Schema(), vNovo)
	}
	muxNovo := http.NewServeMux()
	(&api.Servidor{St: stNovo}).Rotas(muxNovo)
	srvNovo := httptest.NewServer(muxNovo)

	// Cliente fora da janela (VersaoMinima - 1) contra servidor novo é recusado com
	// cliente_desatualizado sem apagar nada; já versaoAnterior (dentro da janela) é aceito.
	if code, b := chamarRPCCustomVersao(t, srvNovo.URL, api.VersaoMinima-1, "ListarCoords", []any{}); code != http.StatusConflict || !strings.Contains(string(b), "cliente_desatualizado") {
		t.Fatalf("cliente fora da janela contra servidor atual deveria receber 409 cliente_desatualizado, veio %d %s", code, string(b))
	}
	if code, b := chamarRPCCustomVersao(t, srvNovo.URL, versaoAnterior, "ListarCoords", []any{}); code != http.StatusOK {
		t.Fatalf("cliente v%d dentro da janela deveria receber 200, veio %d %s", versaoAnterior, code, string(b))
	}

	// Cliente v10 grava CI e consulta métricas via RPC v10.
	cliV10, err := api.Novo(srvNovo.URL, api.Opcoes{})
	if err != nil {
		t.Fatalf("api.Novo v10: %v", err)
	}
	iniCI := "2026-12-14T09:00:00Z"
	fimCI := "2026-12-14T09:02:00Z"
	if _, err := cliV10.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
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
		t.Fatalf("RegistrarObservacaoCI via RPC v10: %v", err)
	}
	relFase2, err := cliV10.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas via RPC v10: %v", err)
	}
	if relFase2.Resumo.EsperaCI.Amostras != 1 || *relFase2.Resumo.EsperaCI.P50S != 120 {
		t.Fatalf("esperava espera_ci=120s na fase 2, veio %+v", relFase2.Resumo.EsperaCI)
	}
	_ = cliV10.Close()
	srvNovo.Close()
	_ = stNovo.Close()

	// Fase 3: rollback real — servidor anterior (schema 22, API v9) volta a subir contra o mesmo banco (schema 24)!
	stRollback, err := central.OpenCom(ctx, urlBanco, central.Opcoes{Migracoes: filtrarMigrationsAte(t, 22)})
	if err != nil {
		t.Fatalf("OpenCom rollback schema 22: %v", err)
	}
	srvRollback := subirServidorAPIAnterior(t, stRollback, versaoAnterior)

	// Cliente v10 contra servidor revertido (v9) é bloqueado com servidor_desatualizado.
	cliV10PosRoll, err := api.Novo(srvRollback.URL, api.Opcoes{})
	if err != nil {
		t.Fatalf("api.Novo pós-rollback: %v", err)
	}
	if _, err := cliV10PosRoll.ListarCoords(ctx); output.AsError(err).Code != "servidor_desatualizado" {
		t.Fatalf("cliente v10 contra servidor revertido deveria receber servidor_desatualizado, veio %v", err)
	}
	_ = cliV10PosRoll.Close()

	// Cliente v9 lê o diário via RPC v9 e confere TODOS os eventos anteriores por ID e conteúdo!
	codeD, bodyD := chamarRPCCustomVersao(t, srvRollback.URL, versaoAnterior, "Diario", []any{&c, central.FiltroDiario{OndaID: o.ID}})
	if codeD != http.StatusOK {
		t.Fatalf("Diario no rollback v9: status=%d body=%s", codeD, string(bodyD))
	}
	var resDiarioRoll struct {
		Result [][]central.Evento `json:"result"`
	}
	if err := json.Unmarshal(bodyD, &resDiarioRoll); err != nil || len(resDiarioRoll.Result) != 1 {
		t.Fatalf("decode diario rollback: %v", err)
	}
	compararEventosPrefixo(t, "rollback v9 leitura", diarioFase1, resDiarioRoll.Result[0])

	// Cliente v9 tenta escrita (AtualizarStatus -> exec) no banco migrado após rollback:
	// com escritor-minimo 30 (US #158), a escrita de binário antigo é recusada sem corromper o diário!
	if codeSt, bodySt := chamarRPCCustomVersao(t, srvRollback.URL, versaoAnterior, "AtualizarStatus", []any{&c, u, central.MudancaStatus{Status: "exec"}}); codeSt != http.StatusServiceUnavailable || !strings.Contains(string(bodySt), "banco_somente_leitura") {
		t.Fatalf("escrita de schema 22 em banco schema %d deveria ser recusada (503 banco_somente_leitura), veio status=%d body=%s", central.Schema(), codeSt, string(bodySt))
	}
	diarioPosEscritaRoll, err := stRollback.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario pós-tentativa rollback: %v", err)
	}
	if len(diarioPosEscritaRoll) < len(diarioFase1) {
		t.Fatalf("diário encolheu após tentativa recusada no rollback")
	}
	srvRollback.Close()
	_ = stRollback.Close()

	// Fase 4: nova subida em v10 comprova preservação exata por ID e conteúdo de TODOS os eventos (pré-virada, CI e rollback).
	stFinal, err := central.Open(ctx, urlBanco)
	if err != nil {
		t.Fatalf("Open final: %v", err)
	}
	t.Cleanup(func() { _ = stFinal.Close() })
	diarioFinal, err := stFinal.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatalf("Diario final: %v", err)
	}
	compararEventosPrefixo(t, "pós-retorno v10 (vs fase1)", diarioFase1, diarioFinal)
	if !reflect.DeepEqual(diarioPosEscritaRoll, diarioFinal) {
		t.Fatalf("diário divergiu após retorno à v10: rollback=%d final=%d", len(diarioPosEscritaRoll), len(diarioFinal))
	}
	relFinal, err := stFinal.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas final: %v", err)
	}
	if relFinal.Resumo.EsperaCI.Amostras != 1 || *relFinal.Resumo.EsperaCI.P50S != 120 {
		t.Fatalf("dados de CI foram perdidos após rollback: %+v", relFinal.Resumo.EsperaCI)
	}
}
