package acompanhamento_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// executorCLIReal executa um binário `orq` real via exec.Command contra um `orq servidor` HTTP real,
// medindo timestamps reais de início/fim, exit code real, stdout/stderr reais e runas retornadas.
type executorCLIReal struct {
	bin      string
	env      []string
	sessaoID string
	buf      bytes.Buffer
	seq      int
}

func (e *executorCLIReal) rodar(t *testing.T, fase, us string, args ...string) ([]byte, []byte, int) {
	t.Helper()
	e.seq++
	callID := fmt.Sprintf("cli-%d", e.seq)
	ini := time.Now().UTC()

	cmd := exec.Command(e.bin, args...)
	cmd.Env = e.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	fim := time.Now().UTC()

	exitCode := 0
	if err != nil {
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		} else {
			exitCode = 1
		}
	}

	saidaTotal := stdout.String()
	if stderr.Len() > 0 && exitCode != 0 {
		saidaTotal += "\n" + stderr.String()
	}
	chars := utf8.RuneCountInString(saidaTotal)

	evCall := map[string]any{
		"evento":     "tool_call",
		"sessao_id":  e.sessaoID,
		"call_id":    callID,
		"inicio_em":  ini.Format(time.RFC3339Nano),
		"ferramenta": "shell",
		"comando":    "orq " + strings.Join(args, " "),
		"fase":       fase,
		"papel":      "coordenador",
		"modelo":     "gemini-4-neon-medium",
		"esforco":    "medium",
		"us":         us,
		"ciclo":      1,
	}
	evRes := map[string]any{
		"evento":      "tool_result",
		"sessao_id":   e.sessaoID,
		"call_id":     callID,
		"fim_em":      fim.Format(time.RFC3339Nano),
		"exit_code":   exitCode,
		"is_error":    exitCode != 0,
		"saida":       saidaTotal,
		"chars_saida": chars,
		"fase":        fase,
		"papel":       "coordenador",
		"us":          us,
		"ciclo":       1,
	}
	for _, ev := range []map[string]any{evCall, evRes} {
		ln, _ := json.Marshal(ev)
		e.buf.Write(ln)
		e.buf.WriteByte('\n')
	}
	return stdout.Bytes(), stderr.Bytes(), exitCode
}

func montarAmbienteCLI(t *testing.T, bin string) (srvURL string, st *central.Store, env []string, coord central.Coordenador, onda central.Onda, uss []refs.US) {
	t.Helper()
	ctx := context.Background()
	banco := pgteste.Novo(t)
	var err error
	st, err = central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ = apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario: %v", err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	tok, err := st.GerarTokenMaquina(ctxAna, ana.ID, "tok-t14")
	if err != nil {
		t.Fatalf("GerarTokenMaquina: %v", err)
	}

	stateDir := t.TempDir()
	trabDir := t.TempDir()
	env = append(os.Environ(),
		"ORQ_SERVIDOR_URL="+srvURL,
		"ORQ_TOKEN_MAQUINA="+tok.Token,
		"ORQ_STATE_DIR="+stateDir,
		"ORQ_TRABALHO_DIR="+trabDir,
	)

	coord, err = st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-t14", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 201}
	u2 := refs.US{Projeto: "orq", Ref: 202}
	u3 := refs.US{Projeto: "orq", Ref: 203}
	uss = []refs.US{u1, u2, u3}
	onda, err = st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Nome:   "t14onda",
		Titulo: "Cenário Controlado 3 US",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     uss,
		Deps:   [][2]refs.US{{u3, u1}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	_ = st.GravarCache(ctxAna, central.FonteHerdr, "", map[string]any{"panes": map[string]any{"w1:p1": map[string]any{"status": "idle"}}}, nil)
	for i, u := range uss {
		mrURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+i)
		_, _, _ = st.AdicionarMR(ctxAna, &coord, u, mrURL)
		_ = st.GravarMR(ctxAna, mrURL, central.ValorMR{Estado: "aberta", SHA: sha40A, Pipeline: "sucesso", Aprovacao: "pendente"}, nil)
		_, _ = st.AbrirPendencia(ctxAna, &coord, u, "duvida", "Pendência operacional "+u.Chave(), "w1:p2")
	}
	return srvURL, st, env, coord, onda, uss
}

func esperarSaudeHTTP(t *testing.T, url string, prazo time.Duration) {
	t.Helper()
	fim := time.Now().Add(prazo)
	for time.Now().Before(fim) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("servidor não respondeu 200 em %s dentro de %s", url, prazo)
}

// ============================================================================
// T14 — Medição controlada CLI+HTTP (#146–#149) sem fabricar qualidade/metas
// ============================================================================
func TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS(t *testing.T) {
	ctx := context.Background()

	// 1. Preservação da base versionada da #146 (entradas históricas permanecem inconclusivas).
	basePath := filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json")
	arqBase, err := consumo.CarregarLinhaDeBase(basePath)
	if err != nil {
		t.Fatalf("CarregarLinhaDeBase: %v", err)
	}
	for _, idHist := range []string{"onda-434-inicial", "onda-435-inicial", "onda-436-despacho-inicial"} {
		ent, err := arqBase.BuscarEntrada(idHist)
		if err != nil {
			t.Fatalf("entrada histórica %s ausente: %v", idHist, err)
		}
		compHist := central.CompararConsumo(central.RecorteBaseConsumo{
			Identificador: "cand-149", Escopo: ent.Recorte.Escopo, AutorizacaoAte: "mr-pronta",
			US: []string{"orq/201", "orq/202", "orq/203"}, Fases: []string{"despacho", "espera"},
			CoberturaMinimaOK: true,
		}, ent.Recorte, central.ResumoConsumo{InvocacoesCoordenador: 10}, ent.Resumo)
		if compHist.Status != "inconclusiva" {
			t.Fatalf("comparação com base histórica %s deveria permanecer inconclusiva, veio %s", idHist, compHist.Status)
		}
	}

	// Compila o binário candidato atual (`orq` v19).
	binDir := t.TempDir()
	binV19 := filepath.Join(binDir, "orq-v19")
	if out, err := exec.Command("go", "build", "-o", binV19, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
	}

	// Se ORQ_TEST_BIN_V15 (binário real da #146, commit 3e3c44b) estiver presente, executa a
	// referência em binário e servidor v15 distintos; senão, rotula explicitamente como
	// referencia_mesmo_binario_v19 (jamais rotula v19 como "CLI pré-#146").
	binV15 := strings.TrimSpace(os.Getenv("ORQ_TEST_BIN_V15"))
	usouBinarioV15 := false
	if binV15 != "" {
		if _, err := os.Stat(binV15); err == nil {
			usouBinarioV15 = true
		}
	}

	// ========================================================================
	// 2. FLUXO DE REFERÊNCIA: consultas manuais + polling periódico até a carga
	//    assíncrona real concluir (sem preencher qualidade sintética a priori).
	// ========================================================================
	var cliRef *executorCLIReal
	var ondaRefID int64
	var relRef central.RelatorioConsumo

	if usouBinarioV15 {
		// Binário real v15 (#146) contra servidor real v15 em banco PostgreSQL isolado.
		bancoV15 := pgteste.Novo(t)
		prov := oidcfalso.Novo(t)
		ln, errL := net.Listen("tcp", "127.0.0.1:0")
		if errL != nil {
			t.Fatalf("porta livre v15: %v", errL)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		baseURL := "http://" + addr
		srvCmd := exec.Command(binV15, "servidor", "--escuta", addr)
		srvCmd.Env = append(os.Environ(),
			central.VarBanco+"="+bancoV15,
			"ORQ_OIDC_EMISSOR="+prov.Emissor(),
			"ORQ_OIDC_CLIENT_ID="+oidcfalso.ClientID,
			"ORQ_OIDC_CLIENT_SEGREDO="+oidcfalso.Segredo,
			"ORQ_URL_PUBLICA="+baseURL,
		)
		if err := srvCmd.Start(); err != nil {
			t.Fatalf("iniciar servidor v15: %v", err)
		}
		t.Cleanup(func() {
			_ = srvCmd.Process.Kill()
			_ = srvCmd.Wait()
		})
		esperarSaudeHTTP(t, baseURL+"/api/v1/saude", 15*time.Second)

		tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
		envV15 := append(os.Environ(),
			"ORQ_SERVIDOR_URL="+baseURL,
			"ORQ_TOKEN_MAQUINA="+tokOIDC,
			"ORQ_STATE_DIR="+t.TempDir(),
			"ORQ_TRABALHO_DIR="+t.TempDir(),
		)
		cliRef = &executorCLIReal{bin: binV15, env: envV15, sessaoID: "sess-ref-v15-real"}
		// Prepara onda no v15 via CLI v15 (fora da janela medida).
		_ = exec.Command(binV15, "coord", "registrar", "coord-t14", "--projeto", "orq", "--pane", "w1:p1").Run()
		cmdReg := exec.Command(binV15, "coord", "registrar", "coord-t14", "--projeto", "orq", "--pane", "w1:p1")
		cmdReg.Env = envV15
		if out, err := cmdReg.CombinedOutput(); err != nil {
			t.Fatalf("v15 coord registrar: %v (%s)", err, string(out))
		}
		cmdOnda := exec.Command(binV15, "--output", "json", "onda", "criar", "t14ref", "--nome", "t14ref", "--us", "orq/201", "--us", "orq/202", "--us", "orq/203", "--coord", "coord-t14")
		cmdOnda.Env = envV15
		outO, errO := cmdOnda.CombinedOutput()
		if errO != nil {
			t.Fatalf("v15 onda criar: %v (%s)", errO, string(outO))
		}
		var oParsed struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(outO, &oParsed)
		ondaRefID = oParsed.ID
		for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
			cP := exec.Command(binV15, "pend", "add", ref, "--tipo", "duvida", "--texto", "Pendência "+ref, "--coord", "coord-t14")
			cP.Env = envV15
			_, _ = cP.CombinedOutput()
		}
		var wgV15 sync.WaitGroup
		wgV15.Add(1)
		go func() {
			defer wgV15.Done()
			for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
				time.Sleep(150 * time.Millisecond)
				cR := exec.Command(binV15, "pend", "responder", ref+"#P1", "--texto", "ok-local")
				cR.Env = envV15
				_, _ = cR.CombinedOutput()
			}
		}()
		for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
			cliRef.rodar(t, "despacho", ref, "--output", "json", "snapshot")
			cliRef.rodar(t, "despacho", ref, "--output", "json", "onda", "ver", fmt.Sprint(ondaRefID))
			cliRef.rodar(t, "despacho", ref, "--output", "json", "onda", "proxima", fmt.Sprint(ondaRefID))
			cliRef.rodar(t, "despacho", ref, "--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRefID))
		}
		for prazo := time.Now().Add(5 * time.Second); time.Now().Before(prazo); {
			cliRef.rodar(t, "espera", "orq/201", "--output", "json", "snapshot")
			outP, _, _ := cliRef.rodar(t, "espera", "orq/201", "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRefID))
			var respList []map[string]any
			_ = json.Unmarshal(outP, &respList)
			if len(respList) >= 3 {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		wgV15.Wait()

		// Importa e consulta consumo no banco do candidato (ou extrai pelo extrator oficial da #146).
		loteRef, err := consumo.ExtrairDeReader(bytes.NewReader(cliRef.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("Extrair ref v15: %v", err)
		}
		bancoAgg := pgteste.Novo(t)
		stAgg, _ := central.Open(ctx, bancoAgg)
		defer stAgg.Close()
		cAgg, _ := stAgg.RegistrarCoord(ctx, central.Registro{Nome: "agg", Projeto: "orq", Pane: "w1:p1"})
		oAgg, _ := stAgg.CriarOnda(ctx, cAgg, central.NovaOnda{Nome: "agg", Titulo: "Agg", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "orq", Ref: 201}, {Projeto: "orq", Ref: 202}, {Projeto: "orq", Ref: 203}}})
		_, _ = stAgg.RegistrarConsumo(ctx, &cAgg, oAgg.ID, loteRef)
		relRef, _ = stAgg.ConsultarConsumo(ctx, &cAgg, central.FiltroConsumo{OndaID: oAgg.ID})
	} else {
		_, stRef, envRef, coordRef, ondaRef, ussRef := montarAmbienteCLI(t, binV19)
		anaRef, _ := stRef.GarantirUsuario(ctx, "ana", "Ana")
		ctxAnaRef := central.ComUsuario(ctx, anaRef)
		cliRef = &executorCLIReal{bin: binV19, env: envRef, sessaoID: "sess-ref-mesmo-binario-v19"}
		ondaRefID = ondaRef.ID

		var wgRef sync.WaitGroup
		wgRef.Add(1)
		go func() {
			defer wgRef.Done()
			for _, u := range ussRef {
				time.Sleep(150 * time.Millisecond)
				_, _ = stRef.ResponderPendencia(ctxAnaRef, &coordRef, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok-local", Por: "local"})
			}
		}()
		for _, u := range ussRef {
			cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "snapshot")
			cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "onda", "ver", fmt.Sprint(ondaRef.ID))
			cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "onda", "proxima", fmt.Sprint(ondaRef.ID))
			cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRef.ID))
		}
		for prazo := time.Now().Add(5 * time.Second); time.Now().Before(prazo); {
			cliRef.rodar(t, "espera", ussRef[0].Chave(), "--output", "json", "snapshot")
			outP, _, _ := cliRef.rodar(t, "espera", ussRef[0].Chave(), "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRef.ID))
			var respList []map[string]any
			_ = json.Unmarshal(outP, &respList)
			if len(respList) >= 3 {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		wgRef.Wait()

		loteRef, err := consumo.ExtrairDeReader(bytes.NewReader(cliRef.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("Extrair ref: %v", err)
		}
		if _, err := stRef.RegistrarConsumo(ctxAnaRef, &coordRef, ondaRef.ID, loteRef); err != nil {
			t.Fatalf("RegistrarConsumo ref: %v", err)
		}
		relRef, err = stRef.ConsultarConsumo(ctxAnaRef, &coordRef, central.FiltroConsumo{OndaID: ondaRef.ID})
		if err != nil {
			t.Fatalf("ConsultarConsumo ref: %v", err)
		}
	}

	// ========================================================================
	// 3. FLUXO CANDIDATO (v19): contexto compacto (#147), plano (#148),
	//    acompanhamento por eventos + confirmação auditada (#149), custos internos
	//    via Produtor.Ciclo e controles negativos (sem fabricar qualidade!).
	// ========================================================================
	_, stCand, envCand, coordCand, ondaCand, ussCand := montarAmbienteCLI(t, binV19)
	anaCand, _ := stCand.GarantirUsuario(ctx, "ana", "Ana")
	ctxAnaCand := central.ComUsuario(ctx, anaCand)
	cliCand := &executorCLIReal{bin: binV19, env: envCand, sessaoID: "sess-cand-v19-real"}

	var injMu sync.Mutex
	injetadosEm := map[string]time.Time{}
	var wgCand sync.WaitGroup
	wgCand.Add(1)
	go func() {
		defer wgCand.Done()
		for _, u := range ussCand {
			time.Sleep(150 * time.Millisecond)
			injMu.Lock()
			injetadosEm[u.Chave()] = time.Now().UTC()
			injMu.Unlock()
			_, _ = stCand.ResponderPendencia(ctxAnaCand, &coordCand, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok-local", Por: "local"})
		}
	}()

	// Fase despacho (#147 + #148): 1 contexto compacto da onda + preflight + plano somente leitura.
	_, errCtx, rcCtx := cliCand.rodar(t, "despacho", ussCand[0].Chave(), "--output", "json", "onda", "contexto", fmt.Sprint(ondaCand.ID))
	if rcCtx != 0 {
		t.Fatalf("cand onda contexto rc=%d stderr=%s", rcCtx, string(errCtx))
	}
	for _, u := range ussCand {
		// Exercita #148 (plano somente leitura via Store/API real).
		_, _ = stCand.PlanejarDespacho(ctxAnaCand, &coordCand, u, central.PedidoPlanoDespacho{Rodada: 1, Papel: "implementacao"})
	}

	// Fase espera (#149): acompanhamento real com confirmação paga no custo real da CLI.
	pendRecebidas := map[string]string{} // US -> evento_uid
	var latenciasEntregaMS []int64
	for prazo := time.Now().Add(5 * time.Second); len(pendRecebidas) < 3 && time.Now().Before(prazo); {
		outA, errA, rcA := cliCand.rodar(t, "espera", ussCand[0].Chave(), "--output", "json",
			"onda", "acompanhar", fmt.Sprint(ondaCand.ID), "--consumidor", "t14-audit", "--ate-mudanca", "--confirmar", "--limite-s", "3")
		if rcA != 0 {
			t.Fatalf("cand onda acompanhar rc=%d stderr=%s", rcA, string(errA))
		}
		agoraEnt := time.Now().UTC()
		var resp central.RespostaAcompanhamento
		if err := json.Unmarshal(outA, &resp); err != nil {
			t.Fatalf("JSON inválido de onda acompanhar: %v", err)
		}
		for _, ev := range resp.Eventos {
			if ev.Tipo == central.TipoEventoPendenciaRespondida && ev.US != "" {
				if _, ja := pendRecebidas[ev.US]; !ja {
					pendRecebidas[ev.US] = ev.EventoUID
					injMu.Lock()
					if tInj, ok := injetadosEm[ev.US]; ok {
						lat := agoraEnt.Sub(tInj).Milliseconds()
						if lat < 0 {
							lat = 0
						}
						latenciasEntregaMS = append(latenciasEntregaMS, lat)
					}
					injMu.Unlock()
				}
			}
		}
	}
	wgCand.Wait()

	// Auditoria obrigatória por ID de entrega e confirmação efetiva na Store (B7).
	if len(pendRecebidas) != 3 {
		t.Fatalf("controle de perda falhou: esperava 3 eventos com evento_uid, recebeu %d", len(pendRecebidas))
	}
	rAudit, err := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-audit", OndaID: ondaCand.ID, SomenteLeituraPura: true,
	})
	if err != nil {
		t.Fatalf("auditoria pós-confirmação: %v", err)
	}
	if rAudit.CursorConfirmado == 0 || rAudit.CursorConfirmado < rAudit.MaxSeqAtual || len(rAudit.Eventos) != 0 {
		t.Fatalf("B7: confirmação de cursor não comprovada: cursor=%d max=%d pendentes=%d",
			rAudit.CursorConfirmado, rAudit.MaxSeqAtual, len(rAudit.Eventos))
	}

	// Produtor.Ciclo real medindo chamadas internas ao Herdr + amostras individuais de latência.
	herdrInst := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{{Estado: "working", PaneID: "w1:p9", SessaoID: "s1", ChamadasHerdr: 1}},
	}
	prod := &acompanhamento.Produtor{St: stCand, Herdr: herdrInst}
	if _, err := prod.ObservarAlvos(ctxAnaCand, ondaCand.ID, []acompanhamento.AlvoObservacaoWorker{
		{OndaID: ondaCand.ID, US: ussCand[0], Ciclo: 1, Rodada: 1, Papel: "implementacao", Agente: "ag1", PaneEsperado: "w1:p9", SessaoEsperada: "s1"},
	}); err != nil {
		t.Fatalf("Produtor.ObservarAlvos: %v", err)
	}
	perdidos := int64(3 - len(pendRecebidas))
	for idx, lat := range latenciasEntregaMS {
		l := lat
		_, _ = stCand.RegistrarMetricaAcompanhamento(ctxAnaCand, central.AmostraMetricaAcompanhamento{
			ChaveAmostra:      fmt.Sprintf("t14-lat-%d", idx),
			OndaID:            ondaCand.ID,
			Origem:            "consumidor",
			LatenciaEntregaMS: &l,
			EventosEmitidos:   1,
			EventosPerdidos:   perdidos,
		})
	}

	loteCand, err := consumo.ExtrairDeReader(bytes.NewReader(cliCand.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("Extrair cand: %v", err)
	}
	if _, err := stCand.RegistrarConsumo(ctxAnaCand, &coordCand, ondaCand.ID, loteCand); err != nil {
		t.Fatalf("RegistrarConsumo cand: %v", err)
	}
	relCand, err := stCand.ConsultarConsumo(ctxAnaCand, &coordCand, central.FiltroConsumo{OndaID: ondaCand.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo cand: %v", err)
	}
	metInterna, err := stCand.ConsultarMetricasAcompanhamento(ctxAnaCand, central.FiltroMetricasAcompanhamento{OndaID: ondaCand.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricasAcompanhamento: %v", err)
	}
	if metInterna.ChamadasHerdr == 0 || metInterna.EventosEmitidos != 3 || metInterna.EventosPerdidos != 0 {
		t.Fatalf("controle de métricas internas falhou: %+v", metInterna)
	}

	// 4. Comparação oficial via central.CompararConsumo SEM preencher qualidade a priori:
	//    Como não houve revisão independente real por agentes LLM distintos, QualidadeCompletaVerificav
	//    é honestamente false e a comparação de onda completa permanece inconclusiva (B7).
	refLabel := "ref-mesmo-binario-v19"
	if usouBinarioV15 {
		refLabel = "ref-binario-v15-real"
	}
	recRef := central.RecorteDeRelatorio(refLabel, "onda", relRef)
	recCand := central.RecorteDeRelatorio("cand-binario-v19-real", "onda", relCand)
	comp := central.CompararConsumo(recCand, recRef, relCand.Resumo, relRef.Resumo)
	if comp.Status != "inconclusiva" {
		t.Fatalf("B7: sem revisão independente real no cenário automatizado, CompararConsumo deve ser inconclusiva, veio %s", comp.Status)
	}
	if relCand.Resumo.Tokens.Entrada != nil || relCand.Resumo.Tokens.Saida != nil {
		t.Fatalf("tokens não devem ser fabricados em execução CLI pura: %+v", relCand.Resumo.Tokens)
	}

	redInv := float64(relRef.Resumo.InvocacoesCoordenador-relCand.Resumo.InvocacoesCoordenador) / float64(relRef.Resumo.InvocacoesCoordenador) * 100
	redChars := float64(*relRef.Resumo.CharsRespostaTotal-*relCand.Resumo.CharsRespostaTotal) / float64(*relRef.Resumo.CharsRespostaTotal) * 100
	t.Logf("T14 (%s vs cand-v19): invocacoes ref=%d cand=%d delta_aritm=%.2f%% | chars ref=%d cand=%d delta_aritm=%.2f%% | tempo_ms ref=%d cand=%d | comparador_oficial=%s (motivos=%v) | cursor_confirmado=%d/%d | herdr=%d perdidos=%d lat_ms=%v",
		refLabel,
		relRef.Resumo.InvocacoesCoordenador, relCand.Resumo.InvocacoesCoordenador, redInv,
		*relRef.Resumo.CharsRespostaTotal, *relCand.Resumo.CharsRespostaTotal, redChars,
		*relRef.Resumo.TempoOcupadoMS, *relCand.Resumo.TempoOcupadoMS,
		comp.Status, comp.MotivosIncompatibilidad,
		rAudit.CursorConfirmado, rAudit.MaxSeqAtual,
		metInterna.ChamadasHerdr, metInterna.EventosPerdidos, latenciasEntregaMS)
}
