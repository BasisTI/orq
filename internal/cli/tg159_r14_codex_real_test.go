package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

// Capturado antes de TestMain/semdaemon limpar variáveis ORQ_* do processo de teste.
var (
	cwdConfiavelCodexR14 = os.Getenv("ORQ_TEST_CODEX_TRUSTED_CWD")
	homeOptInCodexR14    = os.Getenv("ORQ_TEST_CODEX_HOME")
)

// TestTG159_R14_CodexRealEmHCIsolado é estritamente opt-in (ativado apenas quando
// ORQ_TEST_CODEX_TRUSTED_CWD aponta para um diretório confiável explícito) para evitar
// consumo de cota ou execução do Codex real em `go test` comum.
// Quando habilitado, prova pelo caminho de produção (ExecutarDespacho -> ExecHerdrCore ->
// hc 0.1.23 isolado -> `orq runtime receptor` -> SinkProcesso com bracketed paste + CR ->
// `codex` real em PTY raw) sem injetar ModeloObservado nem EsforcoObservado:
//   - detecção real do rodapé do codex-cli (GPT-6.3 Astra medium);
//   - entrega de prompt inofensivo, transição real para working/done (1 turno);
//   - exatamente 1 recibo `entregue` no receptor e replay idempotente sem duplicação.
func TestTG159_R14_CodexRealEmHCIsolado(t *testing.T) {
	trustedCwd := strings.TrimSpace(cwdConfiavelCodexR14)
	if trustedCwd == "" {
		t.Skip("teste opt-in com Codex real: defina ORQ_TEST_CODEX_TRUSTED_CWD para executar")
	}
	if testing.Short() {
		t.Skip("pulado com -short")
	}
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skipf("hc ausente: %v", err)
	}
	codexBin, err := exec.LookPath("codex")
	if err != nil {
		t.Skipf("codex ausente: %v", err)
	}
	verOut, _ := exec.Command(codexBin, "--version").CombinedOutput()
	t.Logf("codex real: %s (%s)", codexBin, strings.TrimSpace(string(verOut)))

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	orqReal := filepath.Join(t.TempDir(), "orq-r14-real")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", orqReal, "../../cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("compilar orq real: %v (%s)", err, string(out))
	}

	sockRoot, err := os.MkdirTemp("/tmp", "r14c-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockRoot) })

	root := t.TempDir()
	cfgDir := filepath.Join(root, "c")
	hcStateDir := filepath.Join(sockRoot, "s")
	runDir := filepath.Join(sockRoot, "r")
	orqStateDir := filepath.Join(sockRoot, "o")
	trabDir := filepath.Join(root, "w")
	tmpLimpeza := filepath.Join(root, "t")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, tmpLimpeza} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	sessao := fmt.Sprintf("r14c-%d", time.Now().UnixNano()%1_000_000_000)
	envMap := map[string]string{
		"HC_SESSION":      sessao,
		"HC_SOCKET":       "",
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	var envHC []string
	for k, v := range envMap {
		envHC = append(envHC, k+"="+v)
	}
	hcReal := &runtime.HerdrCore{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HC_BIN" {
					return hcBin
				}
				if v, ok := envMap[k]; ok {
					return v
				}
				return os.Getenv(k)
			},
			Timeout: 15 * time.Second,
		},
		Sessao:    sessao,
		DirEstado: orqStateDir,
		EnvExtra:  envHC,
	}

	var corePID int64
	var terminaisCriados []string
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		for _, addr := range terminaisCriados {
			cmdKill := exec.CommandContext(cctx, hcBin, "kill", addr)
			cmdKill.Env = aplicarEnvTG180(os.Environ(), envMap)
			_ = cmdKill.Run()
		}
		cmdStop := exec.CommandContext(cctx, hcBin, "server", "stop")
		cmdStop.Env = aplicarEnvTG180(os.Environ(), envMap)
		_ = cmdStop.Run()
		if corePID > 0 {
			dl := time.Now().Add(3 * time.Second)
			for time.Now().Before(dl) {
				if err := syscall.Kill(int(corePID), 0); err != nil {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
		}
	})

	infoCore, err := hcReal.CoreInfo(ctx)
	if err != nil || strings.TrimSpace(infoCore.CoreID) == "" {
		t.Fatalf("CoreInfo hc isolado: %+v err=%v", infoCore, err)
	}
	corePID = infoCore.PID

	termCoord, err := hcReal.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{orqReal, "runtime", "receptor", "--instancia", "r14coord", "--dir-estado", orqStateDir, "--", "/bin/sh", "-c", "sleep 120"},
		Cwd:           trustedCwd,
		Env:           map[string]string{"ORQ_STATE_DIR": orqStateDir, "ORQ_HC_BIN": hcBin, "HC_SESSION": sessao},
		OutliveParent: true,
		NoNotify:      true,
	})
	if err != nil {
		t.Fatalf("lançar coord: %v", err)
	}
	terminaisCriados = append(terminaisCriados, termCoord.Address)

	dbURL := pgteste.Novo(t)
	srvURL := apiteste.ServidorUnix(t, dbURL)
	envCLI := map[string]string{
		"ORQ_SERVIDOR_URL":       srvURL,
		"ORQ_STATE_DIR":          orqStateDir,
		"ORQ_TRABALHO_DIR":       trabDir,
		"ORQ_RUNTIME":            central.RuntimeHerdrCore,
		"ORQ_HC_BIN":             hcBin,
		"HC_SESSION":             sessao,
		"HC_SOCKET":              "",
		"XDG_CONFIG_HOME":        cfgDir,
		"XDG_STATE_HOME":         hcStateDir,
		"XDG_RUNTIME_DIR":        runDir,
		"ORQ_LIMPEZA_AUTOMATICA": "0",
	}
	ok(t, envCLI, "coord", "registrar", "coord-r14",
		"--modelo", "claude-opus-4-6",
		"--runtime", central.RuntimeHerdrCore,
		"--canal", sessao,
		"--pane", termCoord.Address,
		"--core-id", infoCore.CoreID,
		"--receptor", "r14coord",
	)
	ok(t, envCLI, "onda", "criar", "Onda R14", "--nome", "onda-r14", "--us", "orq/159", "--coord", "coord-r14")

	app := &App{Env: func(k string) string { return envCLI[k] }}
	st, err := app.store(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coords, err := st.ListarCoords(ctx)
	if err != nil || len(coords) != 1 {
		t.Fatalf("ListarCoords: %+v err=%v", coords, err)
	}
	coord := coords[0]
	snapIni, err := st.SnapshotProprio(ctx, false)
	if err != nil || len(snapIni.Coordenadores) != 1 || len(snapIni.Coordenadores[0].Ondas) != 1 {
		t.Fatalf("SnapshotProprio: %+v err=%v", snapIni, err)
	}
	onda := snapIni.Coordenadores[0].Ondas[0]
	usRef := refs.US{Projeto: "orq", Ref: 159}
	sha1 := strings.Repeat("1", 40)
	famGemini := "gemini"

	contratoRev := central.ContratoDespacho{
		VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r14",
		Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-159",
		Papel: "revisao", Rodada: 1, SHA: sha1, ExecutorFamilia: &famGemini,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido:         &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
	}

	envWorker := map[string]string{
		"ORQ_STATE_DIR":   orqStateDir,
		"ORQ_HC_BIN":      hcBin,
		"HC_SESSION":      sessao,
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	if h := strings.TrimSpace(homeOptInCodexR14); h != "" {
		envWorker["HOME"] = h
	}
	hcAd := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       termCoord.Address,
		OrqBin:       orqReal,
		UsarReceptor: true,
		Cwd:          trustedCwd,
		EnvWorker:    envWorker,
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
	}

	opts := despacho.OpcoesExecutar{
		US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "revisao",
		Tentativa: 1, VersaoEntrega: 1, SHA: sha1, Contrato: contratoRev,
		TitularExecucao: "tit-r14-codex", TTLReserva: 5 * time.Minute,
		RepoDir: trustedCwd, WorktreeDir: trustedCwd, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
		AgenteNome: "tg-159_revisor_r14",
		// C8 R15: força status_line por processo com model-with-reasoning PRIMEIRO e 0 out por último
		// (sem tocar configuração pessoal do usuário), provando a ordem real do supernova.
		ArgsAgente: []string{
			"-m", "gpt-6.3-astra",
			"-c", "model_reasoning_effort=\"medium\"",
			"-c", `tui.status_line=["model-with-reasoning","current-dir","git-branch","context-remaining","weekly-limit","total-input-tokens","total-output-tokens"]`,
		},
		// Prompt inofensivo, sem ferramentas nem edições; SEM ModeloObservado nem EsforcoObservado!
		PromptTexto:   "Responda apenas com o numero 4, sem rodar comandos nem editar arquivos.",
		RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	}

	var res despacho.ResultadoExecucao
	dl := time.Now().Add(45 * time.Second)
	for time.Now().Before(dl) {
		res, err = despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
			Herdr: hcAd.ClonarParaDespacho(),
			Git:   &fakeGitTG180{headSHA: sha1, branch: "TG-159"},
		}, opts)
		if ts, lerr := hcReal.ListarTerminais(ctx, false); lerr == nil {
			for _, tm := range ts {
				if tm.Address != termCoord.Address {
					terminaisCriados = append(terminaisCriados, tm.Address)
				}
			}
		}
		if err == nil && res.PromptEnviado {
			break
		}
		if err != nil && (strings.Contains(err.Error(), "agente_ocupado") || strings.Contains(err.Error(), "modelo_nao_observado")) {
			time.Sleep(1 * time.Second)
			continue
		}
		t.Fatalf("despacho Codex real falhou: res=%+v err=%v", res, err)
	}
	if err != nil || !res.PromptEnviado {
		t.Fatalf("Codex real não confirmou envio do prompt: res=%+v err=%v", res, err)
	}

	// Aguarda Codex real concluir o 1o turno (done, turn == 1).
	dlDone := time.Now().Add(45 * time.Second)
	var termFinal runtime.TerminalInfo
	for time.Now().Before(dlDone) {
		cur, gerr := hcReal.ObterTerminal(ctx, res.PaneID)
		if gerr == nil && cur.State == "live" && cur.Reported && cur.Status == "done" && cur.Turn >= 1 {
			termFinal = cur
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if termFinal.Status != "done" || termFinal.Turn != 1 {
		t.Fatalf("Codex real não concluiu exatamente 1 turno: %+v", termFinal)
	}

	// Replay idempotente: mesmo despacho, 0 novos lançamentos, turn permanece 1!
	resReplay, err := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: hcAd.ClonarParaDespacho(),
		Git:   &fakeGitTG180{headSHA: sha1, branch: "TG-159"},
	}, opts)
	if err != nil || !resReplay.Reaproveitada || resReplay.Execucao.ID != res.Execucao.ID {
		t.Fatalf("replay Codex real falhou: %+v err=%v", resReplay, err)
	}
	curPosReplay, err := hcReal.ObterTerminal(ctx, res.PaneID)
	if err != nil || curPosReplay.Turn != 1 {
		t.Fatalf("replay alterou turn do Codex real: %+v err=%v", curPosReplay, err)
	}

	// Confirma 1 recibo `entregue` no receptor real.
	instID := termFinal.Labels["orq.receptor_id"]
	tentID := termFinal.Labels["orq.tentativa_id"]
	chaveEnvio := fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", res.Execucao.ID, res.Execucao.US, res.Execucao.Papel, res.Execucao.Rodada, res.Execucao.Tentativa)
	sockPath := runtime.CaminhoSocketReceptor(orqStateDir, instID)
	recibos, err := runtime.ConsultarRecibosReceptorTentativa(ctx, sockPath, instID, 0, tentID, []string{chaveEnvio})
	if err != nil || len(recibos) != 1 {
		t.Fatalf("recibos no receptor real %s (chave=%s) inesperados: %+v err=%v", instID, chaveEnvio, recibos, err)
	}
	rec, okRec := recibos[chaveEnvio]
	if !okRec || rec.Estado != "entregue" {
		t.Fatalf("recibo %s não está entregue: %+v", chaveEnvio, rec)
	}

	t.Logf("R14 Codex real OK: pane=%s pid=%d receptor=%s turn=%d recibo=%s estado=%s evidencia=%q",
		res.PaneID, termFinal.PID, instID, termFinal.Turn, rec.ReciboID, rec.Estado, rec.Evidencia)
}
