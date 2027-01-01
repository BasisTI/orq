package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Prova a compatibilidade mista da confirmação atômica de despacho (US #180 R9):
//  1. Cliente v21 contra servidor TG-159 (v20): recusado em CapacidadesDespacho (servidor_desatualizado) antes de qualquer efeito.
//  2. Cliente v21 contra servidor simulando main (v25, janela 18..25, sem CapacidadesDespacho): recusado antes de qualquer efeito (sem colisão silenciosa).
//  3. Cliente anterior v20 contra servidor R9 (v21): operações da janela 18..21 seguem funcionando e ConfirmarEnvioDespacho preserva a semântica anterior (sem projetar US/telemetria no servidor).
//  4. Cliente novo v21 contra servidor R9 (v21): CapacidadesDespacho=true e ConfirmarEnvioDespacho projeta US + telemetria atomicamente.
func TestTG180_R9_CompatibilidadeMistaConfirmacaoAtomica(t *testing.T) {
	ctx := context.Background()

	// 1. Cliente v21 -> servidor TG-159 (v20): recusa servidor_desatualizado na 1a RPC (CapacidadesDespacho).
	t.Run("cliente_v21_contra_servidor_tg159_v20_recusado", func(t *testing.T) {
		srvV20 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(api.CabecalhoVersao) != "20" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"servidor_desatualizado","cause":"servidor fala v20","recovery":"atualize o servidor"}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srvV20.Close()

		cli, err := api.Novo(srvV20.URL, api.Opcoes{})
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()
		if _, err := cli.CapacidadesDespacho(ctx); err == nil || !strings.Contains(err.Error(), "servidor_desatualizado") {
			t.Fatalf("cliente v21 contra servidor v20 deveria falhar com servidor_desatualizado, veio: %v", err)
		}
	})

	// 2. Cliente v21 -> servidor simulando main (v25, janela 18..25, sem CapacidadesDespacho):
	// mesmo aceitando X-Orq-Api: 21, o método CapacidadesDespacho não existe -> recusa antes de qualquer efeito!
	t.Run("cliente_v21_contra_servidor_main_v25_sem_capacidade_recusado", func(t *testing.T) {
		srvMain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/CapacidadesDespacho") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":"metodo_desconhecido","cause":"método CapacidadesDespacho não existe na main v25","recovery":"atualize o servidor"}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srvMain.Close()

		cli, err := api.Novo(srvMain.URL, api.Opcoes{})
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()
		if _, err := cli.CapacidadesDespacho(ctx); err == nil {
			t.Fatal("cliente v21 contra servidor main v25 sem CapacidadesDespacho deveria falhar antes de qualquer efeito")
		}
	})

	// 3 e 4. Servidor R9 (v21) real com cliente v20 (semântica anterior preservada) e cliente v21 (atômico).
	dbURL := pgteste.Novo(t)
	srvURL := apiteste.Servidor(t, dbURL)

	chamarRPCVersao := func(t *testing.T, ver string, metodo string, args []any) (int, []byte) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"args": args})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srvURL+api.RotaRPC+metodo, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.CabecalhoVersao, ver)
		req.Header.Set("X-Orq-Maquina", "maq-r9-compat")
		req.Header.Set("X-Orq-Hostname", "maq-r9-compat")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	cli, err := api.Novo(srvURL, api.Opcoes{})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	capDesp, err := cli.CapacidadesDespacho(ctx)
	if err != nil || !capDesp.ConfirmacaoAtomicaUS {
		t.Fatalf("servidor R9 v21 deveria anunciar ConfirmacaoAtomicaUS=true: cap=%+v err=%v", capDesp, err)
	}
	// Cliente v20 consegue chamar operações normais da janela 18..21 (ex.: ListarCoords).
	if code, b := chamarRPCVersao(t, "20", "ListarCoords", []any{}); code != http.StatusOK {
		t.Fatalf("cliente v20 em ListarCoords deveria passar na janela 18..21: %d %s", code, string(b))
	}
	// Prepara coordenador, onda e 2 USs (uma para confirmar como cliente v20, outra como v21).
	coord, err := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-r9", Pane: "wA:p1"})
	if err != nil {
		t.Fatal(err)
	}
	u20 := refs.US{Projeto: "orq", Ref: 185}
	u21 := refs.US{Projeto: "orq", Ref: 186}
	onda, err := cli.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r9", Titulo: "Onda R9", US: []refs.US{u20, u21}})
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("e", 40)
	prepararEmEnvio := func(t *testing.T, u refs.US, pane, sess string) (central.DespachoExecucao, string) {
		t.Helper()
		resv, err := cli.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
			Dono: coord.Nome, ChaveIdempotente: "res-r9-" + u.Chave(), TTLMS: 300000,
		})
		if err != nil {
			t.Fatal(err)
		}
		contrato := central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r9",
			Status: "selecionado", Onda: "1", Projeto: "orq", US: refs.Exibir(u.Ref),
			Papel: "implementacao", Rodada: 1, SHA: sha,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
		}
		ctrl, err := cli.RegistrarDespacho(ctx, &coord, resv.ID, contrato, central.AlvoDespacho{
			Projeto: "orq", US: u.Chave(), Papel: "implementacao", Rodada: 1, SHA: sha,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cli.RegistrarConferenciaDespacho(ctx, &coord, resv.ID, contrato, central.IdentidadeObservada{
			PaneID: pane, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium",
		}); err != nil {
			t.Fatal(err)
		}
		ctrlID := ctrl.ID
		ini, err := cli.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
			Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "tit-r9",
			ReservaID: resv.ID, ReservaGeracao: resv.Geracao, DespachoControleID: &ctrlID,
			VersaoEntrega: 1, SHA: sha, PoliticaHash: contrato.HashPolitica, EscopoContrato: "mr-pronta",
			ModeloEsperado: "gpt-6.3-astra", FamiliaEsperada: "gpt",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
			ID: ini.Execucao.ID, TitularExecucao: "tit-r9", ReservaGeracao: resv.Geracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
		}); err != nil {
			t.Fatal(err)
		}
		reiv, err := cli.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
			ID: ini.Execucao.ID, TitularExecucao: "tit-r9", ReservaGeracao: resv.Geracao,
			PaneID: pane, AgenteNome: "ag-r9", SessaoID: sess, SHA: sha,
		})
		if err != nil {
			t.Fatal(err)
		}
		return reiv.Execucao, reiv.TokenEnvio
	}

	contarDespacho := func(evts []central.EventoTelemetria) int {
		n := 0
		for _, ev := range evts {
			if ev.Tipo == "despacho" {
				n++
			}
		}
		return n
	}

	// Cliente v20 -> servidor v26 (e cliente main v25 SEM ConfirmacaoAtomica):
	// ConfirmarEnvioDespacho preserva semântica anterior (NÃO projeta US nem evento de despacho no servidor;
	// marcos automáticos de fase da #171 seguem independentes).
	d20, tok20 := prepararEmEnvio(t, u20, "wA:p20", "sess-20")
	if code, b := chamarRPCVersao(t, "20", "ConfirmarEnvioDespacho", []any{
		&coord, u20, central.PedidoConfirmacaoEnvioDespacho{
			ID: d20.ID, TitularExecucao: "tit-r9", TokenEnvio: tok20,
			Resultado: "entregue", Evidencia: "entregue:working", SessaoObservada: "sess-20",
		},
	}); code != http.StatusOK {
		t.Fatalf("cliente v20 ConfirmarEnvioDespacho deveria passar preservando semântica anterior: %d %s", code, string(b))
	}
	_, us20, err := cli.LocalizarUS(ctx, &coord, u20)
	if err != nil {
		t.Fatal(err)
	}
	if us20.Status != "wait" || us20.PaneID != nil {
		t.Fatalf("cliente v20 deveria preservar semântica anterior (US=wait, pane=nil até cliente chamar AtualizarStatus): status=%s pane=%v", us20.Status, us20.PaneID)
	}

	// Cliente main v25 sem ConfirmacaoAtomica: servidor v26 preserva a semântica anterior
	// e recusa CapacidadesDespacho para v25 com operacao_incompativel_versao.
	if code, b := chamarRPCVersao(t, "25", "CapacidadesDespacho", []any{}); code != http.StatusConflict || !strings.Contains(string(b), "operacao_incompativel_versao") {
		t.Fatalf("cliente v25 CapacidadesDespacho deveria receber 409 operacao_incompativel_versao: %d %s", code, string(b))
	}
	uMain21 := refs.US{Projeto: "orq", Ref: 187}
	if _, err := cli.AdicionarUS(ctx, &coord, onda.ID, central.NovaAdicao{US: []refs.US{uMain21}}); err != nil {
		t.Fatal(err)
	}
	dM21, tokM21 := prepararEmEnvio(t, uMain21, "wA:p22", "sess-m21")
	if code, b := chamarRPCVersao(t, "25", "ConfirmarEnvioDespacho", []any{
		&coord, uMain21, central.PedidoConfirmacaoEnvioDespacho{
			ID: dM21.ID, TitularExecucao: "tit-r9", TokenEnvio: tokM21,
			Resultado: "entregue", Evidencia: "entregue:working", SessaoObservada: "sess-m21",
		},
	}); code != http.StatusOK {
		t.Fatalf("cliente main v25 sem ConfirmacaoAtomica deveria passar preservando semântica anterior: %d %s", code, string(b))
	}
	_, usM21, err := cli.LocalizarUS(ctx, &coord, uMain21)
	if err != nil {
		t.Fatal(err)
	}
	if usM21.Status != "wait" || usM21.PaneID != nil {
		t.Fatalf("cliente main v25 sem ConfirmacaoAtomica não podia acionar projeção automática: status=%s pane=%v", usM21.Status, usM21.PaneID)
	}

	// Cliente R9 v26 -> servidor R9 v26 (com ConfirmacaoAtomica: true): projeta US=exec + 1 evento despacho atomicamente!
	d21, tok21 := prepararEmEnvio(t, u21, "wA:p21", "sess-21")
	if _, err := cli.ConfirmarEnvioDespacho(ctx, &coord, u21, central.PedidoConfirmacaoEnvioDespacho{
		ID: d21.ID, TitularExecucao: "tit-r9", TokenEnvio: tok21,
		Resultado: "entregue", Evidencia: "entregue:working", SessaoObservada: "sess-21",
		ConfirmacaoAtomica: true,
	}); err != nil {
		t.Fatalf("cliente v26 ConfirmarEnvioDespacho: %v", err)
	}
	_, us21, err := cli.LocalizarUS(ctx, &coord, u21)
	if err != nil {
		t.Fatal(err)
	}
	if us21.Status != "exec" || us21.PaneID == nil || *us21.PaneID != "wA:p21" || contarDespacho(us21.Telemetria) != 1 {
		t.Fatalf("cliente v26 deveria ter projetado US=exec + 1 evento despacho atomicamente: status=%s pane=%v eventos_despacho=%d", us21.Status, us21.PaneID, contarDespacho(us21.Telemetria))
	}
}
