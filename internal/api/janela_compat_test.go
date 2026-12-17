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
	if api.Versao != 14 || api.VersaoMinima != 10 {
		t.Fatalf("esperava v14 com piso v10, veio v%d (min v%d)", api.Versao, api.VersaoMinima)
	}
	if !slices.Equal(api.VersoesSuportadas(), []int{10, 11, 12, 13, 14}) {
		t.Fatalf("VersoesSuportadas = %v", api.VersoesSuportadas())
	}
	if !slices.Equal(api.VersoesPublicadas(), []int{10, 13, 14}) {
		t.Fatalf("VersoesPublicadas = %v", api.VersoesPublicadas())
	}
	// Na v14: v10/v11/v12 encerram na v15; v13 encerra na v16; v14 e limites externos retornam 0.
	casos := map[int]int{9: 0, 10: 15, 11: 15, 12: 15, 13: 16, 14: 0, 15: 0}
	for cli, quer := range casos {
		if got := api.EncerraEm(cli); got != quer {
			t.Errorf("EncerraEm(%d) = %d, queria %d", cli, got, quer)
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
	mctx := central.ComVersaoAPI(central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "chave-matriz", Hostname: "host-matriz"}), 13)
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
		{10, "SolicitarRetomada", []any{nil, usRef, central.PedidoRetomada{}}},
		{11, "RegistrarIntervencaoDespacho", []any{nil, central.NovaIntervencaoDespacho{}}},
		{12, "AbrirDecisaoReenvio", []any{nil, usRef, int64(1)}},
	}
	for _, cb := range casosBloq {
		resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+cb.metodo, cb.ver, tokAna.Token, "chave-matriz", "host-matriz", map[string]any{"args": cb.args})
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
			t.Fatalf("v%d %s esperava 409 operacao_incompativel_versao, veio %d: %s", cb.ver, cb.metodo, resp.StatusCode, string(body))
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
	// Daemon v13 pulsa na máquina "host-original".
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"PulsarMaquina", 13, tok.Token, "chave-isolada", "host-original", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pulso v13 = %d: %s", resp.StatusCode, string(body))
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

	// CLI v9 e CLI v15 com hostname diferente ("host-alterado") e tokCLI (ultimo_uso == nil) fazem consulta.
	for _, ver := range []int{api.VersaoMinima - 1, api.Versao + 1} {
		resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarCoords", ver, tokCLI.Token, "chave-isolada", "host-alterado", map[string]any{"args": []any{}})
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
	if m.Compatibilidade == nil || m.Compatibilidade.Daemon == nil || m.Compatibilidade.Daemon.Versao != 13 {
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
	// CLI v9 recebe 409 em ListarCoords.
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ListarCoords", api.VersaoMinima-1, tok.Token, "chave-s1", "host-s1", map[string]any{"args": []any{}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("CLI v9 = %d: %s", resp.StatusCode, string(body))
	}
	// Daemon executa RPCs de ciclo (sem cabeçalho X-Orq-Componente, simulando cliente legado, e também chamada ambígua).
	for _, chamada := range []struct {
		metodo string
		args   []any
	}{
		{"SnapshotProprio", []any{false}},
		{"AvisosPendentes", []any{}},
		{"ConferirEscrita", []any{}},
		{"ReferenciaPane", []any{"w1:p1"}},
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
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"ConferirEscrita", api.VersaoMinima-1, tok.Token, "chave-s1-b", "host-s1-b", map[string]any{"args": []any{}})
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
	corpo := map[string]any{"args": []any{nil, refs.US{Projeto: "orq", Ref: 151}, central.PedidoRetomada{}}}

	// 1. Sem credencial -> 401 nao_autenticado.
	resp, body := chamarComCabecalhos(t, srvURL, api.RotaRPC+"SolicitarRetomada", 10, "", "", "", corpo)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "nao_autenticado") {
		t.Fatalf("sem credencial esperava 401 nao_autenticado, veio %d: %s", resp.StatusCode, string(body))
	}

	// 2. Token de máquina novo -> 409 operacao_incompativel_versao, ultimo_uso continua nil.
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"SolicitarRetomada", 10, tokNovo.Token, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("token novo esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
	}
	tokens, err := st.ListarTokensMaquina(central.ComUsuario(ctx, ana), ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tokens {
		if tk.ID == tokNovo.ID && tk.UltimoUso != nil {
			t.Fatalf("S2: recusa de método marcou ultimo_uso do token: %v", *tk.UltimoUso)
		}
	}

	// 3. Token OIDC com nome alterado -> 409 operacao_incompativel_versao, nome do usuário inalterado.
	tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana Alterada"})
	resp, body = chamarComCabecalhos(t, srvURL, api.RotaRPC+"SolicitarRetomada", 10, tokOIDC, "chave-s2", "host-s2", corpo)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "operacao_incompativel_versao") {
		t.Fatalf("OIDC esperava 409 operacao_incompativel_versao, veio %d: %s", resp.StatusCode, string(body))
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
