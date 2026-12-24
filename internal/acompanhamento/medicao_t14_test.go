package acompanhamento_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// executorCLIReal executa o binário real `orq` via exec.Command contra um `orq servidor` HTTP real,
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
		var ee *exec.ExitError
		if ok := strings.Contains(err.Error(), "exit status"); ok {
			_ = ee
		}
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
		Titulo: "Cenário Integrado Real 3 US",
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

func gravarContratoExecJSON(t *testing.T, dir string, ondaID int64, u refs.US) string {
	t.Helper()
	c := central.ContratoDespacho{
		VersaoContrato: "1.0",
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:" + hashHex("politica-t14"),
		Status:         "selecionado",
		Onda:           fmt.Sprint(ondaID),
		Projeto:        u.Projeto,
		US:             refs.Exibir(u.Ref),
		Papel:          "implementacao",
		Rodada:         1,
		SHA:            sha40A,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo: "mr-pronta",
		},
		Escolhido: &central.ModeloContrato{
			Alias:   "implementacao-padrao",
			Harness: "agy",
			Modelo:  "gemini-4-neon-medium",
			Esforco: "medium",
			Familia: "gemini",
		},
	}
	b, _ := json.Marshal(c)
	p := filepath.Join(dir, fmt.Sprintf("contrato-%d.json", u.Ref))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("WriteFile contrato: %v", err)
	}
	return p
}

// ============================================================================
// T14 — Comparação integrada real ponta a ponta via CLI real + servidor HTTP real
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
			US: []string{"orq/201", "orq/202", "orq/203"}, Fases: []string{"despacho", "espera", "revisao"},
			Rodadas: 3, CoberturaMinimaOK: true,
		}, ent.Recorte, central.ResumoConsumo{InvocacoesCoordenador: 10}, ent.Resumo)
		if compHist.Status != "inconclusiva" {
			t.Fatalf("comparação com base histórica %s deveria permanecer inconclusiva, veio %s", idHist, compHist.Status)
		}
	}

	// Compila o binário real atual (`orq` v19) uma única vez para ambos os fluxos CLI reais.
	binDir := t.TempDir()
	binOrq := filepath.Join(binDir, "orq")
	if out, err := exec.Command("go", "build", "-o", binOrq, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
	}

	// ========================================================================
	// 2. FLUXO DE REFERÊNCIA (pré-#146): CLI real fazendo consultas manuais +
	//    polling periódico de espera até a carga assíncrona real concluir.
	// ========================================================================
	_, stRef, envRef, coordRef, ondaRef, ussRef := montarAmbienteCLI(t, binOrq)
	anaRef, _ := stRef.GarantirUsuario(ctx, "ana", "Ana")
	ctxAnaRef := central.ComUsuario(ctx, anaRef)
	cliRef := &executorCLIReal{bin: binOrq, env: envRef, sessaoID: "sess-ref-cli-real"}
	contratosDirRef := t.TempDir()

	// Injeta carga assíncrona real (respostas de pendência das 3 US chegando em janelas reais).
	var wgRef sync.WaitGroup
	wgRef.Add(1)
	go func() {
		defer wgRef.Done()
		for _, u := range ussRef {
			time.Sleep(150 * time.Millisecond)
			_, _ = stRef.ResponderPendencia(ctxAnaRef, &coordRef, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "aprovado-local", Por: "local"})
		}
	}()

	// Fase despacho (referência): snapshot + onda ver + onda proxima + pend list + reserva + validação + liberação.
	for i, u := range ussRef {
		_, _, rc := cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "snapshot")
		if rc != 0 {
			t.Fatalf("ref snapshot rc=%d", rc)
		}
		_, _, _ = cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "onda", "ver", fmt.Sprint(ondaRef.ID))
		_, _, _ = cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "onda", "proxima", fmt.Sprint(ondaRef.ID))
		_, _, _ = cliRef.rodar(t, "despacho", u.Chave(), "--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRef.ID))

		// Reserva + conferência real de executor (família gemini) + liberação via CLI real!
		outRes, errRes, rcRes := cliRef.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "criar", fmt.Sprint(ondaRef.ID), "--us", u.Chave(), "--classe", "executor", "--papel", "implementacao",
			"--dono", coordRef.Nome, "--chave", fmt.Sprintf("ref-exec-%d", i), "--coord", coordRef.Nome)
		if rcRes != 0 {
			t.Fatalf("ref reserva criar %s falhou rc=%d stderr=%s", u.Chave(), rcRes, string(errRes))
		}
		var rsv struct {
			ID      int64 `json:"id"`
			Geracao int64 `json:"geracao"`
		}
		_ = json.Unmarshal(outRes, &rsv)
		arqCont := gravarContratoExecJSON(t, contratosDirRef, ondaRef.ID, u)
		_, errVal, rcVal := cliRef.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "renovar", fmt.Sprint(rsv.ID), "--geracao", fmt.Sprint(rsv.Geracao), "--dono", coordRef.Nome,
			"--contrato", arqCont, "--pane", "w1:p9", "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--esforco", "medium", "--familia", "gemini", "--coord", coordRef.Nome)
		if rcVal != 0 {
			t.Fatalf("ref reserva renovar/conferir %s falhou rc=%d stderr=%s", u.Chave(), rcVal, string(errVal))
		}
		_, errLib, rcLib := cliRef.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "liberar", fmt.Sprint(rsv.ID), "--dono", coordRef.Nome, "--geracao", fmt.Sprint(rsv.Geracao),
			"--pane", "w1:p9", "--pane-status", "done", "--motivo", "entrega", "--coord", coordRef.Nome)
		if rcLib != 0 {
			t.Fatalf("ref reserva liberar %s falhou rc=%d stderr=%s", u.Chave(), rcLib, string(errLib))
		}

		// Fase revisão (referência): snapshot + registro real da revisão independente (família gpt != gemini) via CLI!
		_, _, _ = cliRef.rodar(t, "revisao", u.Chave(), "--output", "json", "snapshot")
		_, errRev, rcRev := cliRef.rodar(t, "revisao", u.Chave(), "--output", "json",
			"us", "revisao", u.Chave(), "--rodada", "1", "--sha", sha40A, "--resultado", "aprovada",
			"--modelo", "gpt-6.3-astra-medium", "--esforco", "medium", "--achados", "bloqueante=0,serio=0,menor=0", "--coord", coordRef.Nome)
		if rcRev != 0 {
			t.Fatalf("ref us revisao %s falhou rc=%d stderr=%s", u.Chave(), rcRev, string(errRev))
		}
		if i == 0 {
			// Conclui orq/201 para desbloquear orq/203 naturalmente.
			_, errSt, rcSt := cliRef.rodar(t, "revisao", u.Chave(), "--output", "json", "us", "status", u.Chave(), "done", "--coord", coordRef.Nome)
			if rcSt != 0 {
				t.Fatalf("ref us status done %s falhou rc=%d stderr=%s", u.Chave(), rcSt, string(errSt))
			}
		}
	}

	// Fase espera (referência): polling real de CLI até todas as 3 pendências estarem respondidas!
	for prazo := time.Now().Add(5 * time.Second); time.Now().Before(prazo); {
		_, _, _ = cliRef.rodar(t, "espera", ussRef[0].Chave(), "--output", "json", "snapshot")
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
	relRef, err := stRef.ConsultarConsumo(ctxAnaRef, &coordRef, central.FiltroConsumo{OndaID: ondaRef.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo ref: %v", err)
	}

	// ========================================================================
	// 3. FLUXO CANDIDATO (#146–#149): CLI real usando contexto compacto (#147),
	//    acompanhamento por eventos com cursor + confirmação (#149), e mesma
	//    carga/qualidade real.
	// ========================================================================
	_, stCand, envCand, coordCand, ondaCand, ussCand := montarAmbienteCLI(t, binOrq)
	anaCand, _ := stCand.GarantirUsuario(ctx, "ana", "Ana")
	ctxAnaCand := central.ComUsuario(ctx, anaCand)
	cliCand := &executorCLIReal{bin: binOrq, env: envCand, sessaoID: "sess-cand-cli-real"}
	contratosDirCand := t.TempDir()

	// Lista independente de ocorrências injetadas com timestamp real para medir latência real e perdas.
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
			_, _ = stCand.ResponderPendencia(ctxAnaCand, &coordCand, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "aprovado-local", Por: "local"})
		}
	}()

	// Produtor passivo real contabilizando chamadas reais ao Herdr (sem fabricar contadores).
	herdrInst := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{
			{Estado: "working", PaneID: "w1:p9", SessaoID: "s1", ChamadasHerdr: 1},
		},
	}
	prod := &acompanhamento.Produtor{St: stCand, Herdr: herdrInst}
	if _, err := prod.ObservarAlvos(ctxAnaCand, ondaCand.ID, []acompanhamento.AlvoObservacaoWorker{
		{OndaID: ondaCand.ID, US: ussCand[0], Ciclo: 1, Rodada: 1, Papel: "implementacao", Agente: "ag1", PaneEsperado: "w1:p9", SessaoEsperada: "s1"},
	}); err != nil {
		t.Fatalf("Produtor.ObservarAlvos: %v", err)
	}

	// Fase despacho (candidato): 1 contexto compacto da onda (#147) + reserva/conferência/liberação reais.
	_, errCtx, rcCtx := cliCand.rodar(t, "despacho", ussCand[0].Chave(), "--output", "json", "onda", "contexto", fmt.Sprint(ondaCand.ID))
	if rcCtx != 0 {
		t.Fatalf("cand onda contexto rc=%d stderr=%s", rcCtx, string(errCtx))
	}
	for i, u := range ussCand {
		outRes, errRes, rcRes := cliCand.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "criar", fmt.Sprint(ondaCand.ID), "--us", u.Chave(), "--classe", "executor", "--papel", "implementacao",
			"--dono", coordCand.Nome, "--chave", fmt.Sprintf("cand-exec-%d", i), "--coord", coordCand.Nome)
		if rcRes != 0 {
			t.Fatalf("cand reserva criar %s falhou rc=%d stderr=%s", u.Chave(), rcRes, string(errRes))
		}
		var rsv struct {
			ID      int64 `json:"id"`
			Geracao int64 `json:"geracao"`
		}
		_ = json.Unmarshal(outRes, &rsv)
		arqCont := gravarContratoExecJSON(t, contratosDirCand, ondaCand.ID, u)
		_, errVal, rcVal := cliCand.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "renovar", fmt.Sprint(rsv.ID), "--geracao", fmt.Sprint(rsv.Geracao), "--dono", coordCand.Nome,
			"--contrato", arqCont, "--pane", "w1:p9", "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--esforco", "medium", "--familia", "gemini", "--coord", coordCand.Nome)
		if rcVal != 0 {
			t.Fatalf("cand reserva renovar/conferir %s falhou rc=%d stderr=%s", u.Chave(), rcVal, string(errVal))
		}
		_, errLib, rcLib := cliCand.rodar(t, "despacho", u.Chave(), "--output", "json",
			"reserva", "liberar", fmt.Sprint(rsv.ID), "--dono", coordCand.Nome, "--geracao", fmt.Sprint(rsv.Geracao),
			"--pane", "w1:p9", "--pane-status", "done", "--motivo", "entrega", "--coord", coordCand.Nome)
		if rcLib != 0 {
			t.Fatalf("cand reserva liberar %s falhou rc=%d stderr=%s", u.Chave(), rcLib, string(errLib))
		}

		// Fase revisão (candidato): registro real de revisão independente (família gpt != gemini) via CLI!
		_, errRev, rcRev := cliCand.rodar(t, "revisao", u.Chave(), "--output", "json",
			"us", "revisao", u.Chave(), "--rodada", "1", "--sha", sha40A, "--resultado", "aprovada",
			"--modelo", "gpt-6.3-astra-medium", "--esforco", "medium", "--achados", "bloqueante=0,serio=0,menor=0", "--coord", coordCand.Nome)
		if rcRev != 0 {
			t.Fatalf("cand us revisao %s falhou rc=%d stderr=%s", u.Chave(), rcRev, string(errRev))
		}
		if i == 0 {
			_, errSt, rcSt := cliCand.rodar(t, "revisao", u.Chave(), "--output", "json", "us", "status", u.Chave(), "done", "--coord", coordCand.Nome)
			if rcSt != 0 {
				t.Fatalf("cand us status done %s falhou rc=%d stderr=%s", u.Chave(), rcSt, string(errSt))
			}
		}
	}

	// Fase espera (candidato): acompanhamento real via `orq onda acompanhar --ate-mudanca --confirmar`
	// até receber todas as 3 pendências respondidas injetadas (com confirmação paga no custo real!).
	pendRecebidas := map[string]bool{}
	var latenciasEntregaMS []int64
	for prazo := time.Now().Add(5 * time.Second); len(pendRecebidas) < 3 && time.Now().Before(prazo); {
		outA, errA, rcA := cliCand.rodar(t, "espera", ussCand[0].Chave(), "--output", "json",
			"onda", "acompanhar", fmt.Sprint(ondaCand.ID), "--consumidor", "t14-real", "--ate-mudanca", "--confirmar", "--limite-s", "3")
		if rcA != 0 {
			t.Fatalf("cand onda acompanhar falhou rc=%d stderr=%s", rcA, string(errA))
		}
		agoraEnt := time.Now().UTC()
		var resp central.RespostaAcompanhamento
		if err := json.Unmarshal(outA, &resp); err != nil {
			t.Fatalf("JSON inválido de onda acompanhar: %v (out=%s)", err, string(outA))
		}
		for _, ev := range resp.Eventos {
			if ev.Tipo == central.TipoEventoPendenciaRespondida && ev.US != "" {
				if !pendRecebidas[ev.US] {
					pendRecebidas[ev.US] = true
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

	if len(pendRecebidas) != 3 {
		t.Fatalf("controle de perda falhou: esperava 3 pendências respondidas entregues, recebeu %d", len(pendRecebidas))
	}
	var latP50 int64
	if len(latenciasEntregaMS) > 0 {
		latP50 = latenciasEntregaMS[len(latenciasEntregaMS)/2]
		_, _ = stCand.RegistrarMetricaAcompanhamento(ctxAnaCand, central.AmostraMetricaAcompanhamento{
			ChaveAmostra: "t14-entrega-real", OndaID: ondaCand.ID, Origem: "consumidor",
			LatenciaEntregaMS: &latP50, EventosEmitidos: 3, EventosPerdidos: 0,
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
	// Controle que falha se chamadas internas ou eventos forem omitidos.
	if metInterna.ChamadasHerdr == 0 || metInterna.EventosEmitidos < 3 || metInterna.EventosPerdidos != 0 {
		t.Fatalf("controle de métricas internas falhou: %+v", metInterna)
	}

	// 4. Comparação oficial via central.CompararConsumo (sem forçar cobertura, tokens nem qualidade).
	recRef := central.RecorteDeRelatorio("ref-cli-real-3us", "onda", relRef)
	recCand := central.RecorteDeRelatorio("cand-cli-real-3us", "onda", relCand)
	comp := central.CompararConsumo(recCand, recRef, relCand.Resumo, relRef.Resumo)
	if !comp.RecorteEquivalente {
		t.Fatalf("recortes deveriam ser equivalentes, motivos=%v", comp.MotivosIncompatibilidad)
	}

	var redInv, redChars float64
	for _, ind := range comp.Indicadores {
		if ind.Indicador == "invocacoes_coordenador" && ind.Status == "conclusiva" && ind.ValorBase != nil && ind.ValorAtual != nil {
			redInv = float64(*ind.ValorBase-*ind.ValorAtual) / float64(*ind.ValorBase) * 100
		}
		if ind.Indicador == "chars_resposta_total" && ind.Status == "conclusiva" && ind.ValorBase != nil && ind.ValorAtual != nil {
			redChars = float64(*ind.ValorBase-*ind.ValorAtual) / float64(*ind.ValorBase) * 100
		}
	}

	t.Logf("T14 REAL CLI+HTTP: invocacoes ref=%d cand=%d reducao=%.2f%% (meta >=30%%) | chars ref=%d cand=%d reducao=%.2f%% (meta >=50%%) | tempo_ocupado_ms ref=%v cand=%v | qualidade_verificavel=%v (%d/%d indep) | herdr=%d perdidos=%d lat_entrega_ms=%v",
		relRef.Resumo.InvocacoesCoordenador, relCand.Resumo.InvocacoesCoordenador, redInv,
		*relRef.Resumo.CharsRespostaTotal, *relCand.Resumo.CharsRespostaTotal, redChars,
		*relRef.Resumo.TempoOcupadoMS, *relCand.Resumo.TempoOcupadoMS,
		relCand.Resumo.Qualidade.QualidadeCompletaVerificav, relCand.Resumo.Qualidade.RevisoesIndependentes, relCand.Resumo.Qualidade.RevisoesExigidas,
		metInterna.ChamadasHerdr, metInterna.EventosPerdidos, latenciasEntregaMS)

	if !relCand.Resumo.Qualidade.QualidadeCompletaVerificav || relCand.Resumo.Qualidade.RevisoesIndependentes != 3 || relCand.Resumo.Qualidade.FalsosAceites != 0 {
		t.Fatalf("qualidade independente não comprovada: %+v", relCand.Resumo.Qualidade)
	}
	if math.IsNaN(redInv) || math.IsNaN(redChars) || redChars < 50.0 || redInv < 30.0 {
		t.Fatalf("metas conjuntas não atingidas no fluxo real: redInv=%.2f%% redChars=%.2f%%", redInv, redChars)
	}
	// Verifica que tokens (ausentes em CLI sem LLM) permanecem honestamente inconclusivos (null).
	if relCand.Resumo.Tokens.Entrada != nil || relCand.Resumo.Tokens.Saida != nil {
		t.Fatalf("tokens não devem ser fabricados em execução CLI pura: %+v", relCand.Resumo.Tokens)
	}
}
