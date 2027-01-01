package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestJanelaMovelECalculoEncerramento(t *testing.T) {
	if api.Versao != 31 || central.APITrocarExecutor != 26 || central.APIVariantes != 25 || central.APIMarcos != 24 || central.APIClassificacao != 23 || central.VersaoAPIDesktop != 27 || central.VersaoAPIConfirmacaoAtomica != 27 || central.VersaoAPIWorker != 29 || central.VersaoAPIInatividade != 30 || central.VersaoAPIObservabilidade != 31 || api.VersaoMinima != 18 {
		t.Fatalf("esperava v31 com piso v18, veio v%d (min v%d)", api.Versao, api.VersaoMinima)
	}
	if !slices.Equal(api.VersoesSuportadas(), []int{18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}) {
		t.Fatalf("VersoesSuportadas = %v", api.VersoesSuportadas())
	}
	if !slices.Equal(api.VersoesPublicadas(), []int{18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}) {
		t.Fatalf("VersoesPublicadas = %v", api.VersoesPublicadas())
	}
	casos := map[int]int{10: 0, 11: 0, 12: 0, 13: 0, 14: 0, 15: 0, 16: 0, 17: 0, 18: 32, 19: 33, 20: 34, 21: 35, 22: 36, 23: 37, 24: 38, 25: 39, 26: 40, 27: 41, 28: 42, 29: 43, 30: 44, 31: 0, 32: 0}
	for cli, quer := range casos {
		if got := api.EncerraEm(cli); got != quer {
			t.Errorf("EncerraEm(%d) = %d, queria %d", cli, got, quer)
		}
	}
	for _, m := range []string{"PausarOnda", "RetomarOnda", "AvaliarInatividade", "AvisosInatividadePendentes", "ConfirmarAvisoInatividade", "RegistrarFalhaAvisoInatividade"} {
		if err := api.ConferirMetodoNaVersao(29, m); err == nil || err.Code != "operacao_incompativel_versao" {
			t.Errorf("cliente v29 em %s deveria falhar com operacao_incompativel_versao, got %v", m, err)
		}
		if err := api.ConferirMetodoNaVersao(30, m); err != nil {
			t.Errorf("cliente v30 em %s deveria passar, got %v", m, err)
		}
	}
	for _, m := range []string{"RegistrarEnvioWorker", "ReportarTelemetriaDaemon", "ConsultarEstatisticasConsolidadas"} {
		if err := api.ConferirMetodoNaVersao(30, m); err == nil || err.Code != "operacao_incompativel_versao" {
			t.Errorf("cliente v30 em %s deveria falhar com operacao_incompativel_versao, got %v", m, err)
		}
		if err := api.ConferirMetodoNaVersao(31, m); err != nil {
			t.Errorf("cliente v31 em %s deveria passar, got %v", m, err)
		}
	}
	// Simulação de viradas futuras: v15 (retira v10) e v16 (retira v13).
	if got := api.EncerraEmCom(15, 13, 13, []int{13, 14, 15}); got != 16 {
		t.Errorf("v15 EncerraEmCom(13) = %d, queria 16", got)
	}
	if got := api.EncerraEmCom(15, 13, 14, []int{13, 14, 15}); got != 17 {
		t.Errorf("v15 EncerraEmCom(14) = %d, queria 17", got)
	}
	if got := api.EncerraEmCom(15, 13, 10, []int{13, 14, 15}); got != 0 {
		t.Errorf("v15 EncerraEmCom(10) = %d, queria 0 (fora da janela)", got)
	}
	if got := api.EncerraEmCom(16, 14, 14, []int{14, 15, 16}); got != 17 {
		t.Errorf("v16 EncerraEmCom(14) = %d, queria 17", got)
	}
	if got := api.EncerraEmCom(16, 14, 13, []int{14, 15, 16}); got != 0 {
		t.Errorf("v16 EncerraEmCom(13) = %d, queria 0 (fora da janela)", got)
	}
}

func chamarComCabecalhos(t *testing.T, baseURL, rota string, versao int, token, maqChave, maqHost string, corpo any) (*http.Response, []byte) {
	t.Helper()
	var bodyReader *bytes.Reader
	if corpo != nil {
		b, err := json.Marshal(corpo)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	metodo := http.MethodPost
	if corpo == nil {
		metodo = http.MethodGet
	}
	req, err := http.NewRequest(metodo, baseURL+rota, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if corpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if versao > 0 {
		req.Header.Set(api.CabecalhoVersao, strconv.Itoa(versao))
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if maqChave != "" {
		req.Header.Set(api.CabecalhoMaquina, maqChave)
	}
	if maqHost != "" {
		req.Header.Set(api.CabecalhoHost, maqHost)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s v%d): %v", rota, versao, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

func TestMatrizVersoesLimitesECabecalhosAviso(t *testing.T) {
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
	tokAna, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "maq-matriz")
	if err != nil {
		t.Fatal(err)
	}
	// Registra a máquina e cria uma onda ativa para exercitar consultas, reservas, pendências e retomada.
	mctx := central.ComVersaoAPI(central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "chave-matriz", Hostname: "host-matriz"}), 14)
	if _, err := st.PulsarMaquina(mctx); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(mctx, central.Registro{Nome: "coord-matriz", Pane: "w1:p1", Workspace: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	usRef := refs.US{Projeto: "orq", Ref: 151}
	onda, err := st.CriarOnda(mctx, coord, central.NovaOnda{
		Titulo: "Onda matriz",
		Nome:   "onda-matriz",
		US:     []refs.US{usRef},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Consulta /api/v1/versao acessível sem cabeçalho e com limites externos v9 e v15.
	for _, ver := range []int{0, api.VersaoMinima - 1, api.Versao + 1} {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaVersao, ver, tokAna.Token, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /versao (X-Orq-Api=%d) = %d: %s", ver, resp.StatusCode, string(body))
		}
		var info api.InfoServidor
		if err := json.Unmarshal(body, &info); err != nil {
			t.Fatalf("unmarshal /versao: %v", err)
		}
		if info.API != api.Versao || info.APIMin != api.VersaoMinima || !slices.Equal(info.APISuportadas, api.VersoesSuportadas()) {
			t.Fatalf("/versao inesperado: %+v", info)
		}
	}

	// 2. Matriz das versões dentro da janela (v10, v11, v12, v13, v14): leitura, escrita e cabeçalhos.
	for _, ver := range api.VersoesSuportadas() {
		// Heartbeat
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{}})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d PulsarMaquina = %d: %s", ver, resp.StatusCode, string(body))
		}
		if got := resp.Header.Get(api.CabecalhoAPIServidor); got != strconv.Itoa(api.Versao) {
			t.Fatalf("v%d header servidor = %q", ver, got)
		}
		if got := resp.Header.Get(api.CabecalhoAPIMin); got != strconv.Itoa(api.VersaoMinima) {
			t.Fatalf("v%d header min = %q", ver, got)
		}
		if ver < api.Versao {
			if resp.Header.Get(api.CabecalhoAPIAviso) != api.ValorAvisoAtualizacao {
				t.Fatalf("v%d esperava aviso de atualização, headers=%v", ver, resp.Header)
			}
			if got := resp.Header.Get(api.CabecalhoAPIEncerraEm); got != strconv.Itoa(api.EncerraEm(ver)) {
				t.Fatalf("v%d encerra_em = %q, queria %d", ver, got, api.EncerraEm(ver))
			}
		} else if resp.Header.Get(api.CabecalhoAPIAviso) != "" {
			t.Fatalf("v%d não deveria emitir aviso de atualização", ver)
		}

		// Consulta de onda
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"VerOnda", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{onda.ID}})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d VerOnda = %d: %s", ver, resp.StatusCode, string(body))
		}

		// Canal de ações do daemon
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaAcoes, ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"desde": 0, "espera_ms": 50})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d /daemon/acoes = %d: %s", ver, resp.StatusCode, string(body))
		}

		// Reservas: reservar + liberar (usando dono distinto por versão)
		dono := "dono-v" + strconv.Itoa(ver)
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ReservarCapacidade", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{
			"args": []any{&coord, central.PedidoReserva{
				OndaID:           onda.ID,
				US:               &usRef,
				Classe:           central.ClasseExecutor,
				Dono:             dono,
				ChaveIdempotente: "chave-" + dono,
				TTLMS:            30_000,
			}},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d ReservarCapacidade = %d: %s", ver, resp.StatusCode, string(body))
		}
		var resEnv struct {
			Result []json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &resEnv); err != nil || len(resEnv.Result) != 1 {
			t.Fatalf("v%d unmarshal reserva: %v %s", ver, err, string(body))
		}
		var rsv central.Reserva
		if err := json.Unmarshal(resEnv.Result[0], &rsv); err != nil {
			t.Fatalf("v%d unmarshal reserva item: %v", ver, err)
		}
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"LiberarReserva", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{
			"args": []any{&coord, central.PedidoLiberacao{ID: rsv.ID, Dono: dono, Geracao: rsv.Geracao, Motivo: "fim-teste"}},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d LiberarReserva = %d: %s", ver, resp.StatusCode, string(body))
		}
	}

	// 3. Recusa explícita de método intraduzível / indisponível na versão (antes de qualquer efeito).
	diarioAntes, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil {
		t.Fatal(err)
	}
	casosBloq := []struct {
		ver    int
		metodo string
		args   []any
	}{
		{19, "ConsultarValidacaoVariantes", []any{nil, usRef, central.AlvoVariantes{}}},
		{18, "RegistrarValidacaoVariantes", []any{nil, usRef, central.LoteVariantes{}}},
		{18, "RegistrarClassificacao", []any{nil, usRef, central.PedidoClassificacao{}}},
		{19, "RegistrarClassificacao", []any{nil, usRef, central.PedidoClassificacao{}}},
		{20, "RegistrarClassificacao", []any{nil, usRef, central.PedidoClassificacao{}}},
		{21, "RegistrarClassificacao", []any{nil, usRef, central.PedidoClassificacao{}}},
		{22, "RegistrarClassificacao", []any{nil, usRef, central.PedidoClassificacao{}}},
		{19, "VerificarEsperasTecnicas", []any{onda.ID}},
		{20, "ConsultarEsperasTecnicas", []any{onda.ID, nil}},
		{21, "RegistrarEsperaTecnica", []any{nil, nil, nil}},
		{21, "VerificarEsperasTecnicas", []any{onda.ID}},
		{18, "ConsultarEsperasTecnicas", []any{onda.ID, nil}},
		{18, "AvaliarVigilancia", []any{onda.ID}},
		{19, "AvaliarVigilancia", []any{onda.ID}},
		{18, "ConsultarVigilancia", []any{onda.ID, nil}},
		{19, "ConsultarVigilancia", []any{onda.ID, nil}},
		{19, "RegistrarEntregaVencida", []any{central.ObservacaoLocalAcompanhamento{}}},
		{24, "ConsultarValidacaoVariantes", []any{nil, usRef, central.AlvoVariantes{}}},
		{24, "RegistrarValidacaoVariantes", []any{nil, usRef, central.LoteVariantes{}}},
		{18, "ConsultarAcompanhamento", []any{nil, central.PedidoConsultaAcompanhamento{OndaID: onda.ID}}},
		{18, "ConfirmarCursorAcompanhamento", []any{central.PedidoConfirmacaoCursor{OndaID: onda.ID, GeracaoHistoria: "h1"}}},
		{18, "ConsultarVinculoInstancia", []any{int64(1)}},
		{19, "ConsultarVinculoInstancia", []any{int64(1)}},
		{25, "ConsultarVinculoInstancia", []any{int64(1)}},
		{26, "ConsultarVinculoInstancia", []any{int64(1)}},
		{19, "ReservarAvisosCI", []any{"emissor-v19", []central.ChaveAvisoCI{}}},
		{25, "ReservarAvisosCI", []any{"emissor-v25", []central.ChaveAvisoCI{}}},
		{26, "ReservarAvisosCI", []any{"emissor-v26", []central.ChaveAvisoCI{}}},
		{25, "ConfirmarEntregaAvisoCI", []any{"emissor-v25", central.ChaveAvisoCI{}, "entregue", ""}},
		{26, "ConfirmarEntregaAvisoCI", []any{"emissor-v26", central.ChaveAvisoCI{}, "entregue", ""}},
		{25, "CapacidadesDespacho", []any{}},
		{26, "CapacidadesDespacho", []any{}},
		{25, "AvisosIncertosParaReconciliar", []any{}},
		{26, "AvisosIncertosParaReconciliar", []any{}},
		{25, "AvisosCIIncertosParaReconciliar", []any{}},
		{26, "AvisosCIIncertosParaReconciliar", []any{}},
	}
	for v := 18; v < 25; v++ {
		for _, alvo := range []central.AlvoDespacho{{PRURL: "https://github.com/basisti/orq/pull/106"}, {VersaoEntrega: 1}} {
			resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"RegistrarDespacho", v, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{nil, 1, central.ContratoDespacho{}, alvo}})
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
				t.Fatalf("v%d aceitou alvo da v25: %d %s", v, resp.StatusCode, body)
			}
		}
	}
	for _, cb := range casosBloq {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+cb.metodo, cb.ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": cb.args})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
			t.Fatalf("v%d %s esperava 409 operacao_incompativel_versao, veio %d: %s", cb.ver, cb.metodo, resp.StatusCode, string(body))
		}
	}
	// Rota dedicada POST /api/v1/acompanhamento/eventos também recusa v18 antes de qualquer efeito.
	for _, ver := range []int{18} {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaAcompanhamento, ver, tokAna.Token, "chave-matriz", "host-matriz", api.PedidoAcompanhamentoHTTP{
			Pedido: central.PedidoConsultaAcompanhamento{OndaID: onda.ID},
		})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
			t.Fatalf("v%d %s esperava 409 operacao_incompativel_versao, veio %d: %s", ver, api.RotaAcompanhamento, resp.StatusCode, string(body))
		}
	}
	resp19, _ := chamarComCabecalhos(t, srvURL, api.RotaAcompanhamento, 19, tokAna.Token, "", "", api.PedidoAcompanhamentoHTTP{Pedido: central.PedidoConsultaAcompanhamento{OndaID: onda.ID, SomenteLeituraPura: true}, EsperaMS: 1})
	if resp19.StatusCode != 200 {
		t.Fatal(resp19.StatusCode)
	}
	// A v20 mantém a vigilância e a v21 adiciona a descoberta e a reconciliação.
	for _, ver := range []int{20, 21, 22, 23, 24, 25, 26} {
		r, b := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarVigilancia", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{onda.ID, nil}})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("v%d ConsultarVigilancia: %d %s", ver, r.StatusCode, b)
		}
	}
	// Métodos existentes seguem aceitos em toda a janela.
	for _, ver := range []int{18, 19, 20, 21, 22, 23, 24, 25, 26} {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarMetricas", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{nil, central.FiltroMetricas{OndaID: onda.ID}}})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("v%d ConsultarMetricas deveria seguir aceito, veio %d: %s", ver, resp.StatusCode, string(body))
		}
	}
	for _, ver := range []int{10, 11, 12, 13, 14, 15, 16, 17} {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarCoords", ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{}})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "cliente_desatualizado") {
			t.Fatalf("v%d deveria ser recusada fora da janela (cliente_desatualizado), veio %d: %s", ver, resp.StatusCode, string(body))
		}
	}
	diarioDepois, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("operações bloqueadas por versão gravaram eventos no diário: antes=%d depois=%d", len(diarioAntes), len(diarioDepois))
	}

	// 4. Limites externos v9 (cliente_desatualizado) e v15 (servidor_desatualizado): recusa sem efeitos.
	for _, tc := range []struct {
		ver        int
		codigoQuer string
		recContem  string
	}{
		{api.VersaoMinima - 1, "cliente_desatualizado", "orq upgrade"},
		{api.Versao + 1, "servidor_desatualizado", "orq servidor"},
	} {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarCoords", tc.ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": []any{}})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), tc.codigoQuer) || !strings.Contains(string(body), tc.recContem) {
			t.Fatalf("v%d esperava 409 %s (%s), veio %d: %s", tc.ver, tc.codigoQuer, tc.recContem, resp.StatusCode, string(body))
		}
	}
}

// TestRecusaNaoAlteraEstadoOperacional garante o bloqueante do parecer:
// com daemon v13 online, uma CLI v9 ou v15 com token sem ultimo_uso e hostname diferente
// recebe 409 sem alterar ultimo_uso do token, cadastro de usuário, hostname, ultimo_heartbeat,
// status online da máquina, diário, reservas, pendências nem fila de ações.
func TestRecusaNaoAlteraEstadoOperacional(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	st.PoliticaAPI = api.PoliticaPadrao()
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-isolado")
	if err != nil {
		t.Fatal(err)
	}
	// Daemon no piso da janela (v15) pulsa na máquina "host-original".
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", api.VersaoMinima, tok.Token, "chave-isolada", "host-original", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pulso v%d = %d: %s", api.VersaoMinima, resp.StatusCode, string(body))
	}
	tokCLI, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-cli-novo")
	if err != nil {
		t.Fatal(err)
	}
	acoesAntes, err := st.AcoesDesde(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	diarioAntes, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil {
		t.Fatal(err)
	}
	maqsAntes, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil || len(maqsAntes) != 1 {
		t.Fatalf("ListarMaquinas antes: %+v, %v", maqsAntes, err)
	}

	// CLI v9 e CLI v15 com hostname diferente ("host-alterado") e tokCLI (ultimo_uso == nil) fazem consulta
	// em método exclusivo da CLI (ListarMaquinas).
	for _, ver := range []int{api.VersaoMinima - 1, api.Versao + 1} {
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarMaquinas", ver, tokCLI.Token, "chave-isolada", "host-alterado", map[string]any{"args": []any{}})
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("CLI v%d esperava 409, veio %d: %s", ver, resp.StatusCode, string(body))
		}
	}

	// Conferir que tokCLI continua com ultimo_uso == nil!
	tokens, err := st.ListarTokensMaquina(central.ComUsuario(ctx, ana), ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tokens {
		if tk.ID == tokCLI.ID && tk.UltimoUso != nil {
			t.Fatalf("recusa atualizou ultimo_uso do token de máquina: %v", *tk.UltimoUso)
		}
	}
	// Conferir que máquina segue online, com hostname original, api_cliente/api_servidor nulos (Snapshot v1),
	// ultimo_heartbeat inalterado, e diagnóstico isolado no componente CLI.
	maqsDepois, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil || len(maqsDepois) != 1 {
		t.Fatalf("ListarMaquinas depois: %+v, %v", maqsDepois, err)
	}
	m := maqsDepois[0]
	if !m.Online || m.MotivoOffline != nil || m.APICliente != nil || m.APIServidor != nil {
		t.Fatalf("recusa de CLI alterou estado operacional/legado da máquina: %+v", m)
	}
	if m.Hostname != "host-original" {
		t.Fatalf("recusa de CLI alterou hostname: %q", m.Hostname)
	}
	if m.UltimoHeartbeat == nil || *m.UltimoHeartbeat != *maqsAntes[0].UltimoHeartbeat {
		t.Fatalf("recusa de CLI alterou ultimo_heartbeat: antes=%v depois=%v", maqsAntes[0].UltimoHeartbeat, m.UltimoHeartbeat)
	}
	if m.Compatibilidade == nil || m.Compatibilidade.Daemon == nil || m.Compatibilidade.Daemon.Versao != api.VersaoMinima {
		t.Fatalf("versão do daemon foi apagada pela recusa da CLI: %+v", m.Compatibilidade)
	}
	if m.Compatibilidade.CLI == nil || m.Compatibilidade.CLI.Situacao != central.SituacaoAPIIncompativelServidor || m.Compatibilidade.CLI.Versao != api.Versao+1 {
		t.Fatalf("diagnóstico isolado da CLI inesperado: %+v", m.Compatibilidade.CLI)
	}
	// Conferir diário e cursor de ações inalterados.
	diarioDepois, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil || len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("diário mudou após recusa: antes=%d depois=%d err=%v", len(diarioAntes), len(diarioDepois), err)
	}
	acoesDepois, err := st.AcoesDesde(ctx, acoesAntes.Cursor)
	if err != nil || acoesDepois.Cursor != acoesAntes.Cursor || acoesDepois.Alguma() {
		t.Fatalf("fila de ações mudou após recusa: %+v, %v", acoesDepois, err)
	}
	// Conferir que o relógio usado pelo teste de integração permanece válido.
	if _, err := time.Parse(time.RFC3339, *m.UltimoHeartbeat); err != nil {
		t.Fatalf("ultimo_heartbeat inválido: %v", err)
	}
}

// TestRegressaoS1ComponentesDaemonNaoApagamCLI comprova S1:
//  1. RPCs do daemon (SnapshotProprio, AvisosPendentes, ConferirEscrita) e chamadas ambíguas
//     (ReferenciaPane) nunca apagam o diagnóstico de incompatibilidade da CLI;
//  2. Partida de daemon legado v9 (ConferirEscrita) é atribuída ao componente daemon.
func TestRegressaoS1ComponentesDaemonNaoApagamCLI(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	st.PoliticaAPI = api.PoliticaPadrao()
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-s1")
	if err != nil {
		t.Fatal(err)
	}

	// Daemon v14 pulsa.
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", api.Versao, tok.Token, "chave-s1", "host-s1", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pulso v14 = %d: %s", resp.StatusCode, string(body))
	}
	// CLI v9 recebe 409 em método exclusivo da CLI (ListarOndas).
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarOndas", api.VersaoMinima-1, tok.Token, "chave-s1", "host-s1", map[string]any{"args": []any{central.FiltroOndas{}}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("CLI v9 = %d: %s", resp.StatusCode, string(body))
	}
	// Daemon executa RPCs de ciclo (sem cabeçalho X-Orq-Componente, simulando cliente legado, incluindo
	// chamadas compartilhadas como SnapshotProprio, ConferirEscrita v10+, ListarCoords e RegistrarExternosOnda).
	for _, chamada := range []struct {
		metodo string
		args   []any
	}{
		{"SnapshotProprio", []any{false}},
		{"AvisosPendentes", []any{}},
		{"ConferirEscrita", []any{}},
		{"ListarCoords", []any{}},
	} {
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+chamada.metodo, api.Versao, tok.Token, "chave-s1", "host-s1", map[string]any{"args": chamada.args})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("daemon %s = %d: %s", chamada.metodo, resp.StatusCode, string(body))
		}
	}

	ms, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil || len(ms) != 1 {
		t.Fatalf("ListarMaquinas: %+v, %v", ms, err)
	}
	m := ms[0]
	if !m.Online {
		t.Fatalf("máquina deveria seguir online: %+v", m)
	}
	if m.Compatibilidade == nil || m.Compatibilidade.CLI == nil || m.Compatibilidade.CLI.Situacao != central.SituacaoAPIIncompativelCliente || m.Compatibilidade.CLI.Versao != api.VersaoMinima-1 {
		t.Fatalf("RPC do daemon apagou diagnóstico da CLI: %+v", m.Compatibilidade)
	}

	// Segunda máquina: partida de daemon v9 (ConferirEscrita recusada) é atribuída ao daemon, não à CLI.
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", api.Versao, tok.Token, "chave-s1-b", "host-s1-b", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pulso b = %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConferirEscrita", 9, tok.Token, "chave-s1-b", "host-s1-b", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("ConferirEscrita v9 = %d: %s", resp.StatusCode, string(body))
	}
	ms, err = st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil || len(ms) != 2 {
		t.Fatalf("ListarMaquinas b: %+v, %v", ms, err)
	}
	var mb central.Maquina
	for _, x := range ms {
		if x.Nome == "host-s1-b" {
			mb = x
		}
	}
	if mb.Compatibilidade == nil || mb.Compatibilidade.Daemon == nil || mb.Compatibilidade.Daemon.Situacao != central.SituacaoAPIIncompativelCliente {
		t.Fatalf("ConferirEscrita v9 deveria ser atribuída ao daemon: %+v", mb.Compatibilidade)
	}
	if mb.Compatibilidade.CLI != nil {
		t.Fatalf("ConferirEscrita v9 não deveria contaminar CLI: %+v", mb.Compatibilidade.CLI)
	}
}

// TestRegressaoS2RecusaMetodoSemEfeitosNaAutenticacao comprova S2:
//  1. Token de máquina recém-gerado (ultimo_uso == nil) recusado em método indisponível na v10
//     devolve 409 operacao_incompativel_versao e preserva ultimo_uso == nil;
//  2. Pedido sem credencial continua devolvendo 401 nao_autenticado;
//  3. Token OIDC válido com nome alterado devolve 409 sem atualizar o nome do usuário nem gravar evento.
func TestRegressaoS2RecusaMetodoSemEfeitosNaAutenticacao(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, prov := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana Original")
	if err != nil {
		t.Fatal(err)
	}
	tokNovo, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-s2-novo")
	if err != nil {
		t.Fatal(err)
	}
	diarioAntes, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil {
		t.Fatal(err)
	}
	// 1. Sem credencial -> 401 nao_autenticado.
	corpo := map[string]any{"args": []any{int64(1)}}
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarVinculoInstancia", api.VersaoMinima, "", "", "", corpo)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "nao_autenticado") {
		t.Fatalf("sem credencial esperava 401 nao_autenticado, veio %d: %s", resp.StatusCode, string(body))
	}

	// 2. Token de máquina novo -> 409 operacao_incompativel_versao, ultimo_uso continua nil (RPC e rota dedicada).
	for _, v := range []int{18, 19, 20} {
		for _, metodo := range []string{"ListarOndasAcompanhamento", "ReconciliarEntregasOnda"} {
			r, b := chamarComCabecalhos(t, srvURL, api.RotaRPC+metodo, v, tokNovo.Token, "", "", corpo)
			if r.StatusCode != 409 || !strings.Contains(string(b), "operacao_incompativel_versao") {
				t.Fatalf("%s v%d: %d", metodo, v, r.StatusCode)
			}
		}
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarVinculoInstancia", 25, tokNovo.Token, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("v25 ConsultarVinculoInstancia esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarAcompanhamento", api.VersaoMinima, tokNovo.Token, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("token novo esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaAcompanhamento, 18, tokNovo.Token, "chave-s2", "host-s2", api.PedidoAcompanhamentoHTTP{})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("token novo na rota dedicada v18 esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	for _, v := range []int{18, 19} {
		for _, metodo := range []string{"AvaliarVigilancia", "ConsultarVigilancia", "RegistrarEntregaVencida"} {
			resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+metodo, v, tokNovo.Token, "chave-s2", "host-s2", corpo)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
				t.Fatalf("%s v%d retornou %d", metodo, v, resp.StatusCode)
			}
		}
	}
	tokens, err := st.ListarTokensMaquina(central.ComUsuario(ctx, ana), ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tokens {
		if tk.ID == tokNovo.ID && tk.UltimoUso != nil {
			t.Fatalf("S2: recusa de método/rota marcou ultimo_uso do token: %v", *tk.UltimoUso)
		}
	}

	// 3. Token OIDC com nome alterado -> 409 operacao_incompativel_versao, nome do usuário inalterado.
	tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana Alterada"})
	for _, v := range []int{18, 19, 20} {
		for _, metodo := range []string{"ListarOndasAcompanhamento", "ReconciliarEntregasOnda"} {
			r, b := chamarComCabecalhos(t, srvURL, api.RotaRPC+metodo, v, tokOIDC, "", "", corpo)
			if r.StatusCode != 409 || !strings.Contains(string(b), "operacao_incompativel_versao") {
				t.Fatalf("%s v%d: %d", metodo, v, r.StatusCode)
			}
		}
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarVinculoInstancia", 25, tokOIDC, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("OIDC v25 ConsultarVinculoInstancia esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConsultarAcompanhamento", api.VersaoMinima, tokOIDC, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("OIDC esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaAcompanhamento, 18, tokOIDC, "chave-s2", "host-s2", api.PedidoAcompanhamentoHTTP{})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("OIDC na rota dedicada v18 esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	uDepois, existe, err := st.ConsultarUsuario(ctx, "ana")
	if err != nil || !existe || uDepois.Nome != "Ana Original" {
		t.Fatalf("S2: recusa OIDC alterou usuário no banco: %+v existe=%v err=%v", uDepois, existe, err)
	}
	diarioDepois, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil || len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("S2: recusa de método gravou evento no diário: antes=%d depois=%d err=%v", len(diarioAntes), len(diarioDepois), err)
	}
}

// TestRegressaoR3MatrizAtribuicaoComponenteECasosAeB cobre integralmente a classe atribuicao-componente
// (R3.1–R3.3):
//   - Caso A (R3.1): consulta compartilhada SnapshotProprio v9 recusada (como `orq central abrir` v9)
//     NÃO derruba a máquina com pulso v14 ativo nem altera Daemon/CLI;
//   - Caso B (R3.2): ciclo de nome do pane (RegistrarExternosOnda v10) e limpeza (ListarCoords v10)
//     NÃO apagam a incompatibilidade previamente registrada da CLI v9;
//   - Matriz R3.3: atribuição positiva estrita (compartilhados e desconhecidos retornam "" sem cabeçalho;
//     X-Orq-Componente explícito sempre prevalece; ConferirEscrita v9 -> daemon e v10+ -> "").
func TestRegressaoR3MatrizAtribuicaoComponenteECasosAeB(t *testing.T) {
	// 1. Matriz de classificação de ComponenteDaRequisicao (R3.3).
	novoReq := func(rota, versao, comp string) *http.Request {
		r, _ := http.NewRequest(http.MethodPost, "http://orq"+rota, nil)
		if versao != "" {
			r.Header.Set(api.CabecalhoVersao, versao)
		}
		if comp != "" {
			r.Header.Set(api.CabecalhoComponente, comp)
		}
		return r
	}
	// Compartilhados (incluindo PublicarTokens: LerSessaoHerdr, TokensPublicados, MarcarToken,
	// DesmarcarToken) e desconhecidos SEM X-Orq-Componente -> "" (indeterminado, sem afetar disponibilidade).
	compartilhados := []string{
		"SnapshotProprio", "RegistrarExternosOnda", "RegistrarExternos", "ListarCoords",
		"LocalizarUS", "PaneEsperadoDe", "PanesEsperados", "Snapshot",
		"GravarCache", "GravarMR", "LerCache", "Suspender", "Retomar", "Suspensoes",
		"LerSessaoHerdr", "TokensPublicados", "MarcarToken", "DesmarcarToken",
		"RegistrarPendencia", "PendenciasImportadas", "ConferirArquivoPendencia", "SpecDaUS",
		"ListarAssinaturasCI", "ListarSinaisCI", "ConferirReserva", "MetodoDesconhecidoFuturo",
	}
	for _, m := range compartilhados {
		orig := api.ClassificarOrigem(novoReq(api.RotaRPC+m, "10", ""))
		if orig.Componente != "" || orig.AfetaDisponibilidade || orig.PodeRegistrarRecusa() {
			t.Errorf("R4: método compartilhado/desconhecido %s sem cabeçalho devolveu %+v", m, orig)
		}
		// Com X-Orq-Componente explícito, o cabeçalho sempre prevalece.
		origD := api.ClassificarOrigem(novoReq(api.RotaRPC+m, "14", central.ComponenteDaemon))
		if origD.Componente != central.ComponenteDaemon || !origD.Declarada || !origD.AfetaDisponibilidade {
			t.Errorf("R4: %s com header daemon devolveu %+v", m, origD)
		}
		origC := api.ClassificarOrigem(novoReq(api.RotaRPC+m, "14", central.ComponenteCLI))
		if origC.Componente != central.ComponenteCLI || !origC.Declarada || origC.AfetaDisponibilidade {
			t.Errorf("R4: %s com header cli devolveu %+v", m, origC)
		}
	}
	// ConferirEscrita: v9 -> daemon (afeta disponibilidade); v10+ sem cabeçalho -> "".
	if orig := api.ClassificarOrigem(novoReq(api.RotaRPC+"ConferirEscrita", "9", "")); orig.Componente != central.ComponenteDaemon || !orig.AfetaDisponibilidade {
		t.Errorf("R4: ConferirEscrita v9 sem cabeçalho = %+v", orig)
	}
	if orig := api.ClassificarOrigem(novoReq(api.RotaRPC+"ConferirEscrita", "10", "")); orig.Componente != "" || orig.AfetaDisponibilidade {
		t.Errorf("R4: ConferirEscrita v10 sem cabeçalho = %+v", orig)
	}
	// Sinais inequívocos de ciclo de vida do daemon: afetam disponibilidade.
	for _, rota := range []string{api.RotaRPC + "PulsarMaquina", api.RotaAcoes} {
		orig := api.ClassificarOrigem(novoReq(rota, "10", ""))
		if orig.Componente != central.ComponenteDaemon || !orig.AfetaDisponibilidade || !orig.PodeRegistrarRecusa() {
			t.Errorf("R4: sinal de vida do daemon %s = %+v", rota, orig)
		}
	}
	// Métodos exclusivos internos do daemon: Componente=daemon, mas sem AfetaDisponibilidade.
	for _, m := range []string{"AvisosPendentes", "EncerrarOndaSePronta", "SpecsParaConferir"} {
		orig := api.ClassificarOrigem(novoReq(api.RotaRPC+m, "10", ""))
		if orig.Componente != central.ComponenteDaemon || orig.AfetaDisponibilidade || orig.PodeRegistrarRecusa() {
			t.Errorf("R4: exclusivo interno daemon %s = %+v", m, orig)
		}
	}
	for _, m := range []string{"ListarOndas", "VerOnda", "ListarMaquinas", "ReservarCapacidade", "AbrirPendencia", "SolicitarRetomada"} {
		orig := api.ClassificarOrigem(novoReq(api.RotaRPC+m, "10", ""))
		if orig.Componente != central.ComponenteCLI || orig.AfetaDisponibilidade || !orig.PodeRegistrarRecusa() {
			t.Errorf("R4: exclusivo cli %s = %+v", m, orig)
		}
	}

	// 2. Caso A (R3.1) e Caso B (R3.2) contra servidor autenticado real + Postgres descartável.
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	st.PoliticaAPI = api.PoliticaPadrao()
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-r3")
	if err != nil {
		t.Fatal(err)
	}

	// Caso A (R3.1 + R4): pulso v14 aceito + CLI v14 + SnapshotProprio/LerSessaoHerdr/TokensPublicados/MarcarToken/DesmarcarToken v9 recusados
	// -> máquina permanece online v14 e diagnósticos de daemon e CLI v14 preservados!
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", api.Versao, tok.Token, "chave-r3-a", "host-r3-a", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Caso A pulso v14 = %d: %s", resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarMaquinas", api.Versao, tok.Token, "chave-r3-a", "host-r3-a", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Caso A CLI v14 = %d: %s", resp.StatusCode, string(body))
	}
	for _, tc := range []struct {
		metodo string
		args   []any
	}{
		{"SnapshotProprio", []any{false}},
		{"LerSessaoHerdr", []any{}},
		{"TokensPublicados", []any{}},
		{"MarcarToken", []any{central.Token{}}},
		{"DesmarcarToken", []any{central.Token{}}},
	} {
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+tc.metodo, 9, tok.Token, "chave-r3-a", "host-r3-a", map[string]any{"args": tc.args})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "cliente_desatualizado") {
			t.Fatalf("Caso A/R4 %s v9 = %d: %s", tc.metodo, resp.StatusCode, string(body))
		}
	}
	msA, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil || len(msA) != 1 {
		t.Fatalf("Caso A ListarMaquinas: %+v, %v", msA, err)
	}
	if !msA[0].Online || msA[0].MotivoOffline != nil || msA[0].APICliente != nil {
		t.Fatalf("Caso A/R4: recusa em método compartilhado derrubou máquina online: %+v", msA[0])
	}
	if msA[0].Compatibilidade == nil || msA[0].Compatibilidade.Daemon == nil || msA[0].Compatibilidade.Daemon.Versao != api.Versao || msA[0].Compatibilidade.Daemon.Situacao != central.SituacaoAPIAtual {
		t.Fatalf("Caso A/R4: recusa em método compartilhado alterou diagnóstico do daemon: %+v", msA[0].Compatibilidade)
	}
	if msA[0].Compatibilidade.CLI == nil || msA[0].Compatibilidade.CLI.Versao != api.Versao || msA[0].Compatibilidade.CLI.Situacao != central.SituacaoAPIAtual {
		t.Fatalf("Caso A/R4: recusa em método compartilhado alterou diagnóstico da CLI: %+v", msA[0].Compatibilidade)
	}

	// Caso B (R3.2): onda ativa, daemon no piso da janela pulsa, CLI fora da janela recebe 409 em ListarOndas,
	// depois daemon executa RegistrarExternosOnda (ciclo de nomepane) e ListarCoords (limpeza) ->
	// diagnóstico da CLI fora da janela permanece intacto!
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", api.VersaoMinima, tok.Token, "chave-r3-b", "host-r3-b", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Caso B pulso v%d = %d: %s", api.VersaoMinima, resp.StatusCode, string(body))
	}
	mctxB := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "chave-r3-b", Hostname: "host-r3-b"})
	coordB, err := st.RegistrarCoord(mctxB, central.Registro{Nome: "coord-r3-b", Pane: "w1:p9", Workspace: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	ondaB, err := st.CriarOnda(mctxB, coordB, central.NovaOnda{
		Titulo: "Onda R3 B",
		Nome:   "onda-r3-b",
		US:     []refs.US{{Projeto: "orq", Ref: 151}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// CLI fora da janela recusada em método exclusivo de CLI.
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarOndas", api.VersaoMinima-1, tok.Token, "chave-r3-b", "host-r3-b", map[string]any{"args": []any{central.FiltroOndas{}}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("Caso B CLI v%d = %d: %s", api.VersaoMinima-1, resp.StatusCode, string(body))
	}
	// Daemon no piso executa RegistrarExternosOnda (onda.pane_nome) e ListarCoords (sem X-Orq-Componente).
	evNome := []central.EventoExterno{{Tipo: "onda.pane_nome", Detalhe: map[string]any{"coordenador": "coord-r3-b", "pane": "w1:p9", "para": "onda-r3-b"}}}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"RegistrarExternosOnda", api.VersaoMinima, tok.Token, "chave-r3-b", "host-r3-b", map[string]any{"args": []any{ondaB.ID, evNome}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Caso B RegistrarExternosOnda v%d = %d: %s", api.VersaoMinima, resp.StatusCode, string(body))
	}
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarCoords", api.VersaoMinima, tok.Token, "chave-r3-b", "host-r3-b", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Caso B ListarCoords v%d = %d: %s", api.VersaoMinima, resp.StatusCode, string(body))
	}
	msB, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil {
		t.Fatal(err)
	}
	var mb central.Maquina
	for _, x := range msB {
		if x.Nome == "host-r3-b" {
			mb = x
		}
	}
	if !mb.Online || mb.Compatibilidade == nil || mb.Compatibilidade.Daemon == nil || mb.Compatibilidade.Daemon.Versao != api.VersaoMinima {
		t.Fatalf("Caso B: estado do daemon v%d alterado: %+v", api.VersaoMinima, mb)
	}
	if mb.Compatibilidade.CLI == nil || mb.Compatibilidade.CLI.Versao != api.VersaoMinima-1 || mb.Compatibilidade.CLI.Situacao != central.SituacaoAPIIncompativelCliente {
		t.Fatalf("Caso B: ciclo de nomepane/limpeza do daemon apagou diagnóstico da CLI: %+v", mb.Compatibilidade.CLI)
	}
}

func TestJanelaMovelIntroducaoRPCsR3(t *testing.T) {
	for piso, metodos := range map[int][]string{
		19: {"ConsultarAcompanhamento", "ConfirmarCursorAcompanhamento"},
		20: {"AvaliarVigilancia", "ConsultarVigilancia", "RegistrarEntregaVencida"},
		21: {"ListarOndasAcompanhamento", "ReconciliarEntregasOnda"},
		22: {"RegistrarEsperaTecnica", "AtualizarEsperaTecnica", "ResolverEsperaTecnica", "ConsultarEsperasTecnicas", "VerificarEsperasTecnicas", "AtualizarStatusComEsperaTecnica", "RegistrarEscaladaComReavaliacao"},
		23: {"RegistrarClassificacao"},
		25: {"ConsultarValidacaoVariantes", "RegistrarValidacaoVariantes"},
	} {
		for _, metodo := range metodos {
			for v := 18; v <= 25; v++ {
				err := api.ConferirMetodoNaVersao(v, metodo)
				if v < piso && (err == nil || err.Code != "operacao_incompativel_versao") || v >= piso && err != nil {
					t.Errorf("v%d %s: %v", v, metodo, err)
				}
			}
		}
	}
}
