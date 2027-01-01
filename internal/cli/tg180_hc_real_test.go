package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

type fakeGitTG180 struct {
	headSHA string
	branch  string
}

func (f *fakeGitTG180) HeadAtual(_ context.Context, _ string) (string, string, error) {
	return f.headSHA, f.branch, nil
}
func (f *fakeGitTG180) PrepararWorktree(_ context.Context, repo, worktree, branch, _ string) (despacho.WorktreeInfo, error) {
	return despacho.WorktreeInfo{Repo: repo, Worktree: worktree, Branch: branch, HeadSHA: f.headSHA}, nil
}
func (f *fakeGitTG180) ConfiarHooksCodex(_ context.Context, _ string) error { return nil }

type fakeValidadorTG180 struct {
	sha string
}

func (f fakeValidadorTG180) Validar(_ context.Context, arquivo, _, prURL, sha string, rodada int, _ int64) (despacho.RelatorioValidado, error) {
	b, err := os.ReadFile(arquivo)
	if err != nil {
		return despacho.RelatorioValidado{}, fmt.Errorf("relatório ausente: %w", err)
	}
	if sha == "" {
		sha = f.sha
	}
	if !strings.Contains(string(b), sha) {
		return despacho.RelatorioValidado{Valido: false, Motivo: "SHA ausente no relatório"}, nil
	}
	return despacho.RelatorioValidado{
		Valido:        true,
		Arquivo:       arquivo,
		HashSHA256:    strings.Repeat("1", 64),
		Rodada:        rodada,
		PRURL:         prURL,
		SHA:           sha,
		VersaoEntrega: 1,
		Veredito:      "entregue",
		Motivo:        "ok",
		ObservadoEm:   time.Now().UTC().Format(time.RFC3339),
	}, nil
}

type fakeForjaTG180 struct {
	sha string
}

func (f fakeForjaTG180) ConsultarPR(_ context.Context, prURL string) (despacho.EstadoPRForja, error) {
	return despacho.EstadoPRForja{
		PRURL:       prURL,
		HeadSHA:     f.sha,
		BaseBranch:  "TG-159",
		Draft:       true,
		Estado:      "open",
		CIVerde:     true,
		CISHA:       f.sha,
		ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}
func (f fakeForjaTG180) TirarDraft(_ context.Context, _, _ string) error { return nil }

func localizarHCTG180(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("hc"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	cand := filepath.Join(home, ".local", "bin", "hc")
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	t.Skip("hc não encontrado no ambiente; ensaio isolado com hc real não atingido")
	return ""
}

func compilarOrqRealTG180(t *testing.T, destDir string) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go não encontrado para compilar binário real do orq: %v", err)
	}
	bin := filepath.Join(destDir, "orq")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, goBin, "build", "-o", bin, "../../cmd/orq")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build binário real orq: %v (%s)", err, string(out))
	}
	return bin
}

func aplicarEnvTG180(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, sub := overrides[k]; sub {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if k == "HC_SOCKET" && v == "" {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

// Ensaio de integração isolado com binários reais de `orq` e `hc 0.1.23`, Central descartável
// (`apiteste.ServidorUnix`, API 20, schema 33, Postgres descartável), sessão `hc` e XDG
// exclusivos. Cobre despacho headless, idempotência, relatório/transição para revisão,
// aviso pela Central web com receptor real e reinício do daemon com worker ativo (US #180).
func TestTG180_IntegracaoHCReal_DespachoAvisoERetomada(t *testing.T) {
	hcBin := localizarHCTG180(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Diretório curto sob /tmp apenas para runtime/socket do hc (limite de 108 bytes de sun_path).
	hcSockRoot, err := os.MkdirTemp("/tmp", "h180-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(hcSockRoot) })

	// Demais diretórios (incluindo XDG_CONFIG_HOME) sob t.TempDir() para atender à guarda de isolamento do pacote cli.
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("MkdirAll bin: %v", err)
	}
	orqReal := compilarOrqRealTG180(t, binDir)
	tmpLimpeza := filepath.Join(root, "tmp")

	cfgDir := filepath.Join(root, "cfg")
	hcStateDir := filepath.Join(hcSockRoot, "s")
	runDir := filepath.Join(hcSockRoot, "r")
	orqStateDir := filepath.Join(hcSockRoot, "o")
	trabDir := filepath.Join(root, "trab")
	wtDir := filepath.Join(root, "wt")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, wtDir, tmpLimpeza} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	sessao := fmt.Sprintf("t180-%d", time.Now().UnixNano()%1_000_000_000)
	hcEnvMap := map[string]string{
		"HC_SESSION":      sessao,
		"HC_SOCKET":       "",
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	var hcEnvExtra []string
	for k, v := range hcEnvMap {
		hcEnvExtra = append(hcEnvExtra, k+"="+v)
	}

	// Encerra exclusivamente os terminais criados pelo teste e o core isolado (hc server stop sem --session),
	// validando propriedade, código de saída e encerramento do PID (US #180 R2 / limpeza_testes).
	isolamentoConfirmado := false
	var corePID int64
	var terminaisCriados []string
	t.Cleanup(func() {
		if !isolamentoConfirmado || corePID <= 0 {
			return
		}
		ctxStop, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelStop()
		for _, addr := range terminaisCriados {
			if strings.TrimSpace(addr) == "" {
				continue
			}
			cmdKill := exec.CommandContext(ctxStop, hcBin, "kill", addr)
			cmdKill.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
			_ = cmdKill.Run()
		}
		cmd := exec.CommandContext(ctxStop, hcBin, "server", "stop")
		cmd.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("hc server stop isolado falhou: %v (%s)", err, strings.TrimSpace(string(out)))
			return
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(int(corePID), 0); err != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Errorf("core isolado (pid=%d) ainda vivo após hc server stop", corePID)
	})

	// 1. Conecta ao hc 0.1.23 real via código do produto (AbrirConexaoHC, sem Conectar injetado).
	hcReal := &runtime.HerdrCore{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HC_BIN" {
					return hcBin
				}
				if v, ok := hcEnvMap[k]; ok {
					return v
				}
				return os.Getenv(k)
			},
			Timeout: 10 * time.Second,
		},
		Sessao:    sessao,
		DirEstado: orqStateDir,
		EnvExtra:  hcEnvExtra,
	}
	infoCore, err := hcReal.CoreInfo(ctx)
	if err != nil {
		t.Fatalf("CoreInfo no hc 0.1.23 real: %v", err)
	}
	if strings.TrimSpace(infoCore.CoreID) == "" || infoCore.PID <= 0 {
		t.Fatalf("CoreInfo inválido: %+v", infoCore)
	}
	// Confirma isolamento físico antes de habilitar o server stop do Cleanup.
	entState, _ := os.ReadDir(hcStateDir)
	entRun, _ := os.ReadDir(runDir)
	if len(entState) == 0 && len(entRun) == 0 {
		t.Fatal("isolamento do hc não confirmado nos diretórios XDG exclusivos")
	}
	isolamentoConfirmado = true
	corePID = infoCore.PID
	t.Logf("hc real isolado: version=%s core_id=%s pid=%d", infoCore.Version, infoCore.CoreID, infoCore.PID)

	// 2. Sobe Central descartável (apiteste.ServidorUnix, API 20, schema 33, Postgres descartável).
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

	// 3. Prepara o receptor dedicado do coordenador DENTRO de um terminal real do hc 0.1.23,
	// usando o binário REAL `orq runtime receptor`, obtendo pane real do coordenador (US #180 R2).
	instCoord := runtime.GerarInstanciaID()
	coordLog := filepath.Join(root, "coord-recebidos.log")
	coordScript := filepath.Join(root, "coord-filho.sh")
	scriptCoordBody := fmt.Sprintf(`#!/bin/sh
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> %q
  printf 'RECEBIDO_COORD\n'
  sleep 0.15
  printf '\033]7501;state=idle\007'
done
`, coordLog)
	if err := os.WriteFile(coordScript, []byte(scriptCoordBody), 0o755); err != nil {
		t.Fatal(err)
	}
	termCoord, err := hcReal.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv: []string{
			orqReal, "runtime", "receptor",
			"--instancia", instCoord,
			"--dir-estado", orqStateDir,
			"--", coordScript,
		},
		Cwd: wtDir,
		Env: map[string]string{
			"ORQ_STATE_DIR": orqStateDir,
			"ORQ_HC_BIN":    hcBin,
			"HC_SESSION":    sessao,
		},
		Labels: map[string]string{
			"orq.coordenador": "coord-180",
			"orq.receptor_id": instCoord,
			"orq.core_id":     infoCore.CoreID,
		},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil || !strings.HasPrefix(termCoord.Address, "t") {
		t.Fatalf("lançar receptor real do coordenador dentro do hc 0.1.23: term=%+v err=%v", termCoord, err)
	}
	terminaisCriados = append(terminaisCriados, termCoord.Address)
	paneCoordReal := termCoord.Address

	deadlineCoord := time.Now().Add(5 * time.Second)
	for {
		if err := runtime.SondarReceptor(ctx, orqStateDir, instCoord); err == nil {
			break
		}
		if time.Now().After(deadlineCoord) {
			t.Fatal("receptor real do coordenador dentro do hc não respondeu à sonda viva")
		}
		time.Sleep(30 * time.Millisecond)
	}

	// 4. Registra coordenador com pane REAL do hc e receptor dedicado, e cria onda/US via CLI real.
	ok(t, envCLI, "coord", "registrar", "coord-180",
		"--modelo", "claude-opus-4-6",
		"--runtime", central.RuntimeHerdrCore,
		"--canal", sessao,
		"--pane", paneCoordReal,
		"--core-id", infoCore.CoreID,
		"--receptor", instCoord,
	)
	ok(t, envCLI, "onda", "criar", "Onda TG-180", "--nome", "onda-tg180", "--us", "orq/180", "--coord", "coord-180")

	// Abre cliente API para inspecionar e conduzir despacho/pendências na mesma Central.
	app := &App{Env: func(k string) string { return envCLI[k] }}
	st, err := app.store(ctx)
	if err != nil {
		t.Fatalf("abrir store cliente: %v", err)
	}
	defer st.Close()
	coords, err := st.ListarCoords(ctx)
	if err != nil || len(coords) != 1 {
		t.Fatalf("ListarCoords inesperado: %+v err=%v", coords, err)
	}
	coord := coords[0]
	snapIni, err := st.SnapshotProprio(ctx, false)
	if err != nil || len(snapIni.Coordenadores) != 1 || len(snapIni.Coordenadores[0].Ondas) != 1 {
		t.Fatalf("snapshot inicial inesperado: %+v err=%v", snapIni, err)
	}
	onda := snapIni.Coordenadores[0].Ondas[0]
	usRef := refs.US{Projeto: "orq", Ref: 180}

	// 5. Etapa A: Despacho headless real no hc 0.1.23 com binário real `orq runtime receptor`.
	// O worker atrasa o OSC 7501 idle em 400ms para exercitar a recuperação parcial em novo
	// processo: o 1o despacho inicia o worker e recusa com agente_ocupado (sem enviar prompt);
	// o 2o despacho (novo ExecHerdrCore, sem tentativa pré-carregada) retoma o mesmo worker e entrega 1 vez.
	workerLog := filepath.Join(root, "worker-recebidos.log")
	workerScript := filepath.Join(binDir, "agy")
	scriptWorkerBody := fmt.Sprintf(`#!/bin/sh
printf 'model: gemini-4-neon-medium\n'
sleep 0.5
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> %q
  printf 'CONSUMIDO_WORKER\n'
  sleep 0.1
  printf '\033]7501;state=idle\007'
done
`, workerLog)
	if err := os.WriteFile(workerScript, []byte(scriptWorkerBody), 0o755); err != nil {
		t.Fatal(err)
	}

	sha := strings.Repeat("a", 40)
	contrato := central.ContratoDespacho{
		VersaoContrato:    "1.0",
		Politica:          "separacao-familias-v1",
		HashPolitica:      "sha256:tg180",
		Status:            "selecionado",
		Onda:              fmt.Sprintf("%d", onda.ID),
		Projeto:           "orq",
		US:                "TG-180",
		Papel:             "implementacao",
		Rodada:            1,
		SHA:               sha,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido: &central.ModeloContrato{
			Alias:   "implementacao-padrao",
			Harness: "agy",
			Modelo:  "gemini-4-neon-medium",
			Esforco: "medium",
			Familia: "gemini",
		},
	}
	optsDesp := despacho.OpcoesExecutar{
		US:               usRef,
		OndaID:           onda.ID,
		OndaNome:         onda.Nome,
		Rodada:           1,
		Papel:            "implementacao",
		Tentativa:        1,
		VersaoEntrega:    1,
		SHA:              sha,
		Contrato:         contrato,
		TitularExecucao:  "titular-tg180-1",
		TTLReserva:       5 * time.Minute,
		RepoDir:          wtDir,
		WorktreeDir:      wtDir,
		Branch:           "TG-180",
		WorkspaceID:      infoCore.CoreID,
		AgenteNome:       "tg-180_executor",
		PromptTexto:      "Executar US orq/180 no hc real",
		ModeloObservado:  "gemini-4-neon-medium",
		EsforcoObservado: "medium",
		FamiliaObservada: "gemini",
		RaizesLimpeza:    limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	}

	// Reprodução exata da R3 (historico.go): cria terminal histórico /bin/true (finished, rm=false)
	// com mesmo orq.agente e tentativa anterior (desp-99-r1-t1) ANTES do despacho; não pode
	// impedir lançamento nem retomada do único worker vivo da tentativa atual!
	termHist, err := hcReal.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{"/bin/true"},
		Cwd:           wtDir,
		Labels:        map[string]string{"orq.agente": optsDesp.AgenteNome, "orq.tentativa_id": "desp-99-r1-t1"},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("criar terminal histórico finished: %v", err)
	}
	terminaisCriados = append(terminaisCriados, termHist.Address)
	deadlineHist := time.Now().Add(5 * time.Second)
	for {
		cur, gerr := hcReal.ObterTerminal(ctx, termHist.Address)
		if gerr == nil && cur.State == "finished" {
			break
		}
		if time.Now().After(deadlineHist) {
			t.Fatalf("terminal histórico %s não finalizou em 5s", termHist.Address)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Monta ExecHerdrCore como na CLI (com Parent real do coordenador, SEM pré-carregar orq.tentativa_id).
	adHerdr1 := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       paneCoordReal,
		Cwd:          wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	_, errParcial := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adHerdr1,
		Git:   &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsDesp)
	if errParcial == nil || !strings.Contains(errParcial.Error(), "agente_ocupado") {
		t.Fatalf("esperado agente_ocupado antes do OSC 7501 idle no 1o despacho, veio: %v", errParcial)
	}
	// Registra o terminal do worker criado para o cleanup isolado.
	workerPaneReal := ""
	workerReceptorOriginal := ""
	if tsPos1, lerr := hcReal.ListarTerminais(ctx, false); lerr == nil {
		for _, tm := range tsPos1 {
			if tm.Address != paneCoordReal {
				terminaisCriados = append(terminaisCriados, tm.Address)
				workerPaneReal = tm.Address
				workerReceptorOriginal = tm.Labels["orq.receptor_id"]
			}
		}
	}
	if workerPaneReal == "" || workerReceptorOriginal == "" {
		t.Fatalf("worker não localizado no hc real após 1o despacho (pane=%q receptor=%q)", workerPaneReal, workerReceptorOriginal)
	}
	// Aguarda o worker reportar OSC 7501 idle no hc 0.1.23 real.
	deadlineIdle := time.Now().Add(5 * time.Second)
	for {
		ts, _ := hcReal.ListarTerminais(ctx, false)
		pronto := false
		for _, tm := range ts {
			if tm.Address == workerPaneReal && tm.OciosoComprovado() {
				pronto = true
				break
			}
		}
		if pronto {
			break
		}
		if time.Now().After(deadlineIdle) {
			t.Fatal("worker no hc real não reportou OSC 7501 idle em 5s")
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Controle negativo R4 (reprodução exata da R3 — receptor.go) no hc 0.1.23 real:
	// altera SOMENTE orq.receptor_id do worker para o receptor vivo do COORDENADOR (instCoord);
	// retomada DEVE recusar com 0 consumos no coordenador, 0 no worker e 0 novos terminais!
	cmdMutRcp := exec.CommandContext(ctx, hcBin, "label", workerPaneReal, "orq.receptor_id="+instCoord)
	cmdMutRcp.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
	if outMut, errMut := cmdMutRcp.CombinedOutput(); errMut != nil {
		t.Fatalf("hc label troca receptor para coordenador: %v (%s)", errMut, string(outMut))
	}
	adTrocaRcp := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       paneCoordReal,
		Cwd:          wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if resX, errTroca := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adTrocaRcp,
		Git:   &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsDesp); errTroca == nil {
		bCoord, _ := os.ReadFile(coordLog)
		bWork, _ := os.ReadFile(workerLog)
		t.Fatalf("troca de receptor para coordenador deveria ter sido recusada: envio=%v pane=%s coordRecebeu=%v bytesWorker=%d",
			resX.PromptEnviado, resX.PaneID, strings.Contains(string(bCoord), optsDesp.PromptTexto), len(bWork))
	}
	if bCoord, errC := os.ReadFile(coordLog); errC == nil && strings.Contains(string(bCoord), optsDesp.PromptTexto) {
		t.Fatal("coordenador recebeu prompt do executor após troca de orq.receptor_id")
	}
	if _, statErr := os.Stat(workerLog); statErr == nil {
		if n := len(lerLinhasNaoVaziasTG180(t, workerLog)); n != 0 {
			t.Fatalf("worker não podia consumir prompt após troca de receptor: n=%d", n)
		}
	}
	// Restaura orq.receptor_id original do worker.
	cmdRestRcp := exec.CommandContext(ctx, hcBin, "label", workerPaneReal, "orq.receptor_id="+workerReceptorOriginal)
	cmdRestRcp.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
	if outRest, errRest := cmdRestRcp.CombinedOutput(); errRest != nil {
		t.Fatalf("hc label restauração receptor: %v (%s)", errRest, string(outRest))
	}

	// Controle negativo R3 no hc 0.1.23 real: altera labels de US, onda e papel via `hc label`
	// mantendo processo/tentativa/agente/core/receptor; retomada DEVE recusar com 0 consumos e 0 novos terminais!
	cmdMut := exec.CommandContext(ctx, hcBin, "label", workerPaneReal, "orq.us=orq/999", "orq.onda=77", "orq.papel=revisao")
	cmdMut.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
	if outMut, errMut := cmdMut.CombinedOutput(); errMut != nil {
		t.Fatalf("hc label contraditórias: %v (%s)", errMut, string(outMut))
	}
	adContrad := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       paneCoordReal,
		Cwd:          wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, errContrad := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adContrad,
		Git:   &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsDesp); errContrad == nil {
		t.Fatal("retomada no hc 0.1.23 real com labels contraditórias (orq/999, onda 77, revisao) deveria ter sido recusada")
	}
	if _, statErr := os.Stat(workerLog); statErr == nil {
		if n := len(lerLinhasNaoVaziasTG180(t, workerLog)); n != 0 {
			t.Fatalf("retomada com labels contraditórias no hc real não podia consumir prompt: n=%d", n)
		}
	}
	if tsContrad, _ := hcReal.ListarTerminais(ctx, false); len(tsContrad) != 2 {
		t.Fatalf("retomada com labels contraditórias não podia relançar terminal: len=%d", len(tsContrad))
	}
	// Restaura labels corretas da missão via `hc label` e retoma com sucesso (1 consumo).
	cmdRest := exec.CommandContext(ctx, hcBin, "label", workerPaneReal,
		"orq.us=orq/180", fmt.Sprintf("orq.onda=%d", onda.ID), "orq.papel=implementacao")
	cmdRest.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
	if outRest, errRest := cmdRest.CombinedOutput(); errRest != nil {
		t.Fatalf("hc label restauração: %v (%s)", errRest, string(outRest))
	}

	adHerdrRetomada := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       paneCoordReal,
		Cwd:          wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	res1, err := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adHerdrRetomada,
		Git:   &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsDesp)
	if err != nil {
		if ts, lerr := hcReal.ListarTerminais(ctx, true); lerr == nil {
			for _, tm := range ts {
				saida, _ := hcReal.LerSaida(ctx, tm.Address, 50)
				t.Logf("terminal %s state=%s reason=%s labels=%v saida=%q", tm.Address, tm.State, tm.Reason, tm.Labels, saida)
			}
		}
		t.Fatalf("ExecutarDespacho retomada (hc 0.1.23 real): %v", err)
	}
	if !res1.PromptEnviado || res1.EstadoFinal != central.DespachoEnviado || !strings.HasPrefix(res1.PaneID, "t") || res1.PaneID == paneCoordReal {
		t.Fatalf("resultado inesperado do despacho real: %+v", res1)
	}

	// Confirma 2 terminais no hc real (coordenador + exatamente 1 worker) e 1 consumo no filho.
	terms1, err := hcReal.ListarTerminais(ctx, false)
	if err != nil || len(terms1) != 2 {
		t.Fatalf("esperados 2 terminais vivos no hc real (coord + 1 worker), veio len=%d err=%v", len(terms1), err)
	}
	linhasWorker1 := lerLinhasNaoVaziasTG180(t, workerLog)
	if len(linhasWorker1) != 1 {
		t.Fatalf("esperado exatamente 1 consumo no worker real, houve %d: %q", len(linhasWorker1), linhasWorker1)
	}
	resv1, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID})
	if err != nil || len(resv1) != 1 || resv1[0].PaneID == nil || *resv1[0].PaneID != res1.PaneID {
		t.Fatalf("esperada exatamente 1 reserva vinculada ao pane do worker: %+v err=%v", resv1, err)
	}

	// 6. Repetição idempotente do pedido em NOVA instância de ExecHerdrCore (novo processo).
	adHerdr2 := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       paneCoordReal,
		Cwd:          wtDir,
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	res2, err := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adHerdr2,
		Git:   &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsDesp)
	if err != nil {
		t.Fatalf("repetição idempotente de ExecutarDespacho falhou: %v", err)
	}
	if !res2.Reaproveitada || res2.EstadoFinal != central.DespachoEnviado {
		t.Fatalf("repetição idempotente deveria reaproveitar o despacho enviado: %+v", res2)
	}
	terms2, _ := hcReal.ListarTerminais(ctx, false)
	if len(terms2) != 2 {
		t.Fatalf("repetição idempotente não pode duplicar worker no hc real: len=%d", len(terms2))
	}
	if n := len(lerLinhasNaoVaziasTG180(t, workerLog)); n != 1 {
		t.Fatalf("repetição idempotente não pode duplicar consumo no worker: n=%d", n)
	}

	// 7. Etapa B: Pendência respondida pela Central web (HTTP POST /p/orq/180/1/responder, 303)
	// chega 1 única vez ao coordenador via receptor real (sem TUI nem sidebar).
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "decisao", "Escolher opção da R1", "Escolher opção da R1")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}
	sockCentral := strings.TrimPrefix(strings.TrimPrefix(srvURL, "unix://"), "unix:")
	cliWeb := &http.Client{
		Transport: &http.Transport{
			DialContext: func(cctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(cctx, "unix", sockCentral)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	code, _, _ := reqWeb(t, cliWeb, http.MethodPost, fmt.Sprintf("/p/orq/180/%d/responder", p1.Numero), url.Values{"texto": {"Opcao 1 aprovada pela web"}})
	if code != http.StatusSeeOther {
		t.Fatalf("esperado HTTP 303 ao responder pendência pela web, veio %d", code)
	}

	svcDaemon1 := &pendencias.Servico{
		St:        st,
		Av:        pendencias.Roteado{DirEstado: orqStateDir, Desktop: hcReal},
		DirEstado: orqStateDir,
		Emissor:   "daemon-tg180-1",
	}
	if err := svcDaemon1.Avisar(ctx); err != nil {
		t.Fatalf("daemon 1 Avisar: %v", err)
	}
	if n := len(lerLinhasNaoVaziasTG180(t, coordLog)); n != 1 {
		t.Fatalf("esperada exatamente 1 entrega de aviso ao receptor real do coordenador, houve %d", n)
	}
	// Segundo ciclo não duplica.
	if err := svcDaemon1.Avisar(ctx); err != nil {
		t.Fatalf("daemon 1 Avisar (2o ciclo): %v", err)
	}
	if n := len(lerLinhasNaoVaziasTG180(t, coordLog)); n != 1 {
		t.Fatalf("2o ciclo não pode duplicar aviso ao coordenador: houve %d", n)
	}

	// 8. Etapa C: Reinício do daemon com worker ativo no hc 0.1.23 real e recibo gravado antes
	// da confirmação na Central (aviso em 'incerta'): nova instância do daemon reconcilia sem
	// duplicar processo, reserva, despacho, prompt ou aviso.
	p2, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "Confirmar retomada?", "Confirmar retomada?")
	if err != nil {
		t.Fatalf("AbrirPendencia P2: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p2.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatalf("ResponderPendencia P2: %v", err)
	}
	avisosP2, err := st.AvisosPendentes(ctx)
	if err != nil || len(avisosP2) != 1 {
		t.Fatalf("AvisosPendentes P2: len=%d err=%v", len(avisosP2), err)
	}
	chaveP2 := central.ChaveDuravelAviso(avisosP2[0])
	sockCoord := runtime.CaminhoSocketReceptor(orqStateDir, instCoord)
	respRec, err := runtime.EnviarParaReceptor(ctx, sockCoord, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instCoord,
		ChaveOperacao:       chaveP2,
		ChavesItens:         []string{chaveP2},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "aviso P2 antes da queda do daemon",
	})
	if err != nil || respRec.Estado != runtime.EntregaEntregue || respRec.ReciboID == "" {
		t.Fatalf("EnviarParaReceptor P2: resp=%+v err=%v", respRec, err)
	}
	chP2 := central.ChaveAvisoEntrega{
		Chave: chaveP2, OndaID: onda.ID, Projeto: "orq", Ref: 180,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: avisosP2[0].Pendencia.Chave,
		Versao: avisosP2[0].Pendencia.RespostaVersao, TipoAviso: avisosP2[0].Tipo, PendNumero: p2.Numero,
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-tg180-1", []central.ChaveAvisoEntrega{chP2}); err != nil {
		t.Fatalf("ReservarAvisos P2: %v", err)
	}
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-tg180-1", []central.ChaveAvisoEntrega{chP2}, central.StatusAvisoIncerta, "queda_simulada_daemon"); err != nil {
		t.Fatalf("ConfirmarEntregaAvisos incerta: %v", err)
	}

	// Novo avisador simulando queda (NÃO prova restart físico do processo orq daemon):
	// reconcilia snapshot real do hc 0.1.23 (coord + 1 worker) e promove P2 sem reenviar.
	snapHC, err := hcReal.Snapshot(ctx)
	if err != nil || len(snapHC.Panes) != 2 {
		t.Fatalf("Snapshot real do hc pós-queda simulada (coord + 1 worker): len=%d err=%v", len(snapHC.Panes), err)
	}
	svcDaemon2 := &pendencias.Servico{
		St:        st,
		Av:        pendencias.Roteado{DirEstado: orqStateDir, Desktop: hcReal},
		DirEstado: orqStateDir,
		Emissor:   "daemon-tg180-2",
	}
	enviosAntesReinicio := len(lerLinhasNaoVaziasTG180(t, coordLog))
	if err := svcDaemon2.Avisar(ctx); err != nil {
		t.Fatalf("daemon 2 Avisar pós-reinício: %v", err)
	}
	if n := len(lerLinhasNaoVaziasTG180(t, coordLog)); n != enviosAntesReinicio {
		t.Fatalf("reinício do daemon não pode reenviar aviso já com recibo: antes=%d depois=%d", enviosAntesReinicio, n)
	}
	entregues, err := st.ListarAvisosEntrega(ctx, &usRef, central.StatusAvisoEntregue)
	if err != nil || len(entregues) != 2 {
		t.Fatalf("esperados 2 avisos entregues após reconciliação pós-reinício, veio len=%d err=%v", len(entregues), err)
	}

	// 9. Relatório válido e transição para revisão independente (encerrando o ciclo completo).
	relPath := filepath.Join(trabDir, "orq", "TG-180", "implementacao", "r1", "relatorio.md")
	if err := os.MkdirAll(filepath.Dir(relPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(relPath, []byte("# Relatório R1\n- Resultado: entregue\n- SHA: "+sha+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resTrans, err := despacho.ExecutarTransicao(ctx, st, &coord, despacho.Adaptadores{
		Herdr:     adHerdr2,
		Git:       &fakeGitTG180{headSHA: sha, branch: "TG-180"},
		Validador: fakeValidadorTG180{sha: sha},
		Forja:     fakeForjaTG180{sha: sha},
	}, despacho.OpcoesTransicao{
		US:                 usRef,
		OndaID:             onda.ID,
		OndaNome:           onda.Nome,
		Rodada:             1,
		OrigemEtapa:        "implementacao",
		RelatorioArquivo:   relPath,
		PRURL:              "https://github.com/BasisTI/orq/pull/999",
		SHA:                sha,
		VersaoEntrega:      1,
		ReservaProdutoraID: &res1.ReservaID,
		TitularExecucao:    "titular-tg180-trans",
		RepoDir:            wtDir,
	})
	if err != nil {
		t.Fatalf("ExecutarTransicao para revisão independente: %v", err)
	}
	if resTrans.EstadoFinal != central.TransicaoAguardandoSucessor {
		t.Fatalf("esperado EstadoFinal=%q após transição, veio %+v", central.TransicaoAguardandoSucessor, resTrans)
	}

	// Confirma contagens finais sem duplicação (coord + 1 worker, 1 despacho, 1 reserva).
	termsFim, _ := hcReal.ListarTerminais(ctx, false)
	if len(termsFim) != 2 {
		t.Fatalf("esperados 2 terminais vivos no hc real ao fim (coord + 1 worker), veio %d", len(termsFim))
	}
	despFim, _ := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &usRef})
	if len(despFim) != 1 {
		t.Fatalf("esperado exatamente 1 despacho registrado, veio %d", len(despFim))
	}
	resvFim, _ := st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID})
	if len(resvFim) != 1 {
		t.Fatalf("esperada exatamente 1 reserva no ciclo, veio %d", len(resvFim))
	}
	rawSnap, _ := json.Marshal(snapHC)
	t.Logf("ensaio isolado hc 0.1.23 real concluído: terminais=2(coord+1worker) reservas=1 despachos=1 avisos_entregues=2 transicao=%s snap_bytes=%d", resTrans.EstadoFinal, len(rawSnap))

	// 10. Controle invertido R4 (lib) na mesma Central real: tentar Liberar identidade_hc ou
	// lancamento_hc concluídos DEVE ser recusado com efeito_imutavel, preservando os valores!
	for _, suf := range []string{"identidade_hc", "lancamento_hc"} {
		chave := fmt.Sprintf("despacho:%d:%s", despFim[0].ID, suf)
		if _, errLib := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: optsDesp.TitularExecucao, DespachoID: &despFim[0].ID, Liberar: true,
		}); errLib == nil || !strings.Contains(errLib.Error(), "efeito_imutavel") {
			t.Fatalf("Liberar=true em %s deveria falhar com efeito_imutavel, veio: %v", chave, errLib)
		}
	}
}

// Controles invertidos da R4 no hc 0.1.23 real isolado (fis + perda):
//   - fis: observador HC do worker forçado a falhar (ORQ_HC_BIN=/bin/false no worker, hc real no lançador) ->
//     recusa sem prova física completa, 0 consumos no worker;
//   - perda: após início parcial, encerra worker e remove diretório local de tentativas ->
//     retomada recusa sem relançar novo terminal (0 novos terminais no hc 0.1.23 real, 0 consumos).
func TestTG180_R5_ControlesInvertidosFisEPerdaHCReal(t *testing.T) {
	hcBin := localizarHCTG180(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	hcSockRoot, err := os.MkdirTemp("/tmp", "h180r5-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(hcSockRoot) })

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orqReal := compilarOrqRealTG180(t, binDir)
	cfgDir := filepath.Join(root, "cfg")
	hcStateDir := filepath.Join(hcSockRoot, "s")
	runDir := filepath.Join(hcSockRoot, "r")
	orqStateDir := filepath.Join(hcSockRoot, "o")
	trabDir := filepath.Join(root, "trab")
	wtDir := filepath.Join(root, "wt")
	tmpLimp := filepath.Join(root, "tmp")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, wtDir, tmpLimp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	sessao := fmt.Sprintf("r5-%d", time.Now().UnixNano()%1_000_000_000)
	hcEnvMap := map[string]string{
		"HC_SESSION": sessao, "HC_SOCKET": "",
		"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
	}
	var hcEnvExtra []string
	for k, v := range hcEnvMap {
		hcEnvExtra = append(hcEnvExtra, k+"="+v)
	}
	var corePID int64
	var termos []string
	t.Cleanup(func() {
		if corePID <= 0 {
			return
		}
		ctxS, cS := context.WithTimeout(context.Background(), 5*time.Second)
		defer cS()
		for _, a := range termos {
			k := exec.CommandContext(ctxS, hcBin, "kill", a)
			k.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
			_ = k.Run()
		}
		stop := exec.CommandContext(ctxS, hcBin, "server", "stop")
		stop.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
		if out, serr := stop.CombinedOutput(); serr != nil {
			t.Errorf("hc server stop (r5): %v (%s)", serr, string(out))
			return
		}
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			if syscall.Kill(int(corePID), 0) != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Errorf("core isolado r5 (pid=%d) ainda vivo após stop", corePID)
	})

	hcReal := &runtime.HerdrCore{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HC_BIN" {
					return hcBin
				}
				if v, ok := hcEnvMap[k]; ok {
					return v
				}
				return os.Getenv(k)
			},
			Timeout: 10 * time.Second,
		},
		Sessao: sessao, DirEstado: orqStateDir, EnvExtra: hcEnvExtra,
	}
	infoCore, err := hcReal.CoreInfo(ctx)
	if err != nil || infoCore.PID <= 0 {
		t.Fatalf("CoreInfo r5: %+v err=%v", infoCore, err)
	}
	corePID = infoCore.PID

	dbURL := pgteste.Novo(t)
	srvURL := apiteste.ServidorUnix(t, dbURL)
	envCLI := map[string]string{
		"ORQ_SERVIDOR_URL": srvURL, "ORQ_STATE_DIR": orqStateDir, "ORQ_TRABALHO_DIR": trabDir,
		"ORQ_RUNTIME": central.RuntimeHerdrCore, "ORQ_HC_BIN": hcBin,
		"HC_SESSION": sessao, "HC_SOCKET": "",
		"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
		"ORQ_LIMPEZA_AUTOMATICA": "0",
	}
	ok(t, envCLI, "coord", "registrar", "coord-r5", "--modelo", "claude-opus-4-6", "--runtime", central.RuntimeHerdrCore, "--canal", sessao, "--pane", "t0", "--core-id", infoCore.CoreID)
	ok(t, envCLI, "onda", "criar", "Onda R5", "--nome", "onda-r5", "--us", "orq/181,orq/182", "--coord", "coord-r5")

	app := &App{Env: func(k string) string { return envCLI[k] }}
	st, err := app.store(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coords, _ := st.ListarCoords(ctx)
	coord := coords[0]
	snap, _ := st.SnapshotProprio(ctx, false)
	onda := snap.Coordenadores[0].Ondas[0]

	workerLog := filepath.Join(root, "worker-r5.log")
	workerScript := filepath.Join(binDir, "agy")
	if err := os.WriteFile(workerScript, []byte(fmt.Sprintf(`#!/bin/sh
printf 'model: gemini-4-neon-medium\n'
sleep 0.6
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> %q
  printf 'CONSUMIDO\n'
  sleep 0.1
  printf '\033]7501;state=idle\007'
done
`, workerLog)), 0o755); err != nil {
		t.Fatal(err)
	}

	sha := strings.Repeat("c", 40)
	// Subcaso 1 (fis invertido): ORQ_HC_BIN=/bin/false no worker -> sem prova física completa -> recusa e 0 consumos!
	usFis := refs.US{Projeto: "orq", Ref: 181}
	optsFis := despacho.OpcoesExecutar{
		US: usFis, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao",
		Tentativa: 1, VersaoEntrega: 1, SHA: sha,
		Contrato: central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r5",
			Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-181",
			Papel: "implementacao", Rodada: 1, SHA: sha,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
		},
		TitularExecucao: "tit-r5-fis", TTLReserva: 5 * time.Minute,
		RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-180",
		WorkspaceID: infoCore.CoreID, AgenteNome: "tg-181_executor", PromptTexto: "prompt-fis",
		ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
		RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimp},
	}
	adFis := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH"), "ORQ_HC_BIN": "/bin/false"},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, errFis := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adFis, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsFis); errFis == nil {
		t.Fatal("fis invertido: despacho sem prova física completa do receptor deveria falhar")
	}
	if ts, _ := hcReal.ListarTerminais(ctx, false); len(ts) > 0 {
		for _, tm := range ts {
			termos = append(termos, tm.Address)
		}
	}
	if b, berr := os.ReadFile(workerLog); berr == nil && len(b) > 0 {
		t.Fatalf("fis invertido: worker sem prova física não podia consumir prompt: %q", string(b))
	}

	// Subcaso 2 (perda invertido): inicia worker real (para em agente_ocupado), mata o worker,
	// apaga o diretório local de tentativas, e retoma -> DEVE recusar sem relançar novo terminal!
	wtDirPerda := filepath.Join(root, "wt-perda")
	if err := os.MkdirAll(wtDirPerda, 0o700); err != nil {
		t.Fatal(err)
	}
	usPerda := refs.US{Projeto: "orq", Ref: 182}
	optsPerda := optsFis
	optsPerda.US = usPerda
	optsPerda.Contrato.US = "TG-182"
	optsPerda.TitularExecucao = "tit-r5-perda"
	optsPerda.AgenteNome = "tg-182_executor"
	optsPerda.PromptTexto = "prompt-perda"
	optsPerda.RepoDir = wtDirPerda
	optsPerda.WorktreeDir = wtDirPerda

	adPerda1 := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDirPerda,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, errP1 := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adPerda1, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsPerda); errP1 == nil || !strings.Contains(errP1.Error(), "agente_ocupado") {
		t.Fatalf("perda invertido: 1o despacho deveria parar em agente_ocupado antes do OSC, veio: %v", errP1)
	}
	// Encerra o worker criado para tg-182_executor e remove o diretório local de tentativas!
	vivosAntes, _ := hcReal.ListarTerminais(ctx, false)
	panePerda := ""
	for _, tm := range vivosAntes {
		if tm.Labels["orq.agente"] == "tg-182_executor" {
			panePerda = tm.Address
			termos = append(termos, tm.Address)
			k := exec.CommandContext(ctx, hcBin, "kill", tm.Address)
			k.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
			_ = k.Run()
		}
	}
	if panePerda == "" {
		t.Fatal("perda invertido: worker tg-182_executor não localizado após 1o despacho")
	}
	dlKill := time.Now().Add(5 * time.Second)
	for time.Now().Before(dlKill) {
		if cur, gerr := hcReal.ObterTerminal(ctx, panePerda); gerr == nil && cur.State == "finished" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	_ = os.RemoveAll(filepath.Join(orqStateDir, "receptores", "tentativas"))

	vivosPreRetomada, _ := hcReal.ListarTerminais(ctx, false)
	adPerda2 := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDirPerda,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, errP2 := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adPerda2, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, optsPerda); errP2 == nil {
		t.Fatal("perda invertido: retomada após perda de registro local e encerramento do worker deveria recusar")
	}
	vivosPosRetomada, _ := hcReal.ListarTerminais(ctx, false)
	if len(vivosPosRetomada) != len(vivosPreRetomada) {
		t.Fatalf("perda invertido: NÃO podia relançar novo terminal (antes=%d depois=%d)", len(vivosPreRetomada), len(vivosPosRetomada))
	}
	if b, berr := os.ReadFile(workerLog); berr == nil && len(b) > 0 {
		t.Fatalf("perda invertido: 0 consumos esperados: %q", string(b))
	}
}

type storeQuedaConfirmarR6 struct {
	api.Central
	ultimoResultado string
}

func (s *storeQuedaConfirmarR6) ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error) {
	s.ultimoResultado = p.Resultado
	return central.DespachoExecucao{}, errors.New("queda_injetada_r6_confirmar_envio")
}

// Controles invertidos das reproduções R5 (`inicio.json` e `recibo.json`) contra `hc 0.1.23` real
// em sessão descartável isolada (US #180 R6):
//   - inicio: HerdrCore.Entregar com 4 campos físicos válidos + IdInicializacao divergente e depois
//     ausente -> ambos recusados com EntregaFalhaPre e 0 consumos no worker real;
//   - recibo: queda em ConfirmarEnvioDespacho após entrega real -> retomada reconcilia por recibo,
//     preserva 1 consumo e finaliza US (status=exec, pane, papel, rodada, telemetria=1) e snapshot.
func contarDespachoCLITG180(evts []central.EventoTelemetria) int {
	n := 0
	for _, ev := range evts {
		if ev.Tipo == "despacho" {
			n++
		}
	}
	return n
}

func TestTG180_R6_ControlesInvertidosInicioEReciboHCReal(t *testing.T) {
	hcBin := localizarHCTG180(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	hcSockRoot, err := os.MkdirTemp("/tmp", "h180r6-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(hcSockRoot) })

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orqReal := compilarOrqRealTG180(t, binDir)
	cfgDir := filepath.Join(root, "cfg")
	hcStateDir := filepath.Join(hcSockRoot, "s")
	runDir := filepath.Join(hcSockRoot, "r")
	orqStateDir := filepath.Join(hcSockRoot, "o")
	trabDir := filepath.Join(root, "trab")
	wtDir := filepath.Join(root, "wt")
	tmpLimp := filepath.Join(root, "tmp")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, wtDir, tmpLimp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	sessao := fmt.Sprintf("r6-%d", time.Now().UnixNano()%1_000_000_000)
	hcEnvMap := map[string]string{
		"HC_SESSION": sessao, "HC_SOCKET": "",
		"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
	}
	var hcEnvExtra []string
	for k, v := range hcEnvMap {
		hcEnvExtra = append(hcEnvExtra, k+"="+v)
	}
	var corePID int64
	var termos []string
	t.Cleanup(func() {
		if corePID <= 0 {
			return
		}
		ctxS, cS := context.WithTimeout(context.Background(), 5*time.Second)
		defer cS()
		for _, a := range termos {
			k := exec.CommandContext(ctxS, hcBin, "kill", a)
			k.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
			_ = k.Run()
		}
		stop := exec.CommandContext(ctxS, hcBin, "server", "stop")
		stop.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
		if out, serr := stop.CombinedOutput(); serr != nil {
			t.Errorf("hc server stop (r6): %v (%s)", serr, string(out))
			return
		}
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			if syscall.Kill(int(corePID), 0) != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Errorf("core isolado r6 (pid=%d) ainda vivo após stop", corePID)
	})

	hcReal := &runtime.HerdrCore{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HC_BIN" {
					return hcBin
				}
				if v, ok := hcEnvMap[k]; ok {
					return v
				}
				return os.Getenv(k)
			},
			Timeout: 10 * time.Second,
		},
		Sessao: sessao, DirEstado: orqStateDir, EnvExtra: hcEnvExtra,
	}
	infoCore, err := hcReal.CoreInfo(ctx)
	if err != nil || infoCore.PID <= 0 {
		t.Fatalf("CoreInfo r6: %+v err=%v", infoCore, err)
	}
	corePID = infoCore.PID

	dbURL := pgteste.Novo(t)
	srvURL := apiteste.ServidorUnix(t, dbURL)
	envCLI := map[string]string{
		"ORQ_SERVIDOR_URL": srvURL, "ORQ_STATE_DIR": orqStateDir, "ORQ_TRABALHO_DIR": trabDir,
		"ORQ_RUNTIME": central.RuntimeHerdrCore, "ORQ_HC_BIN": hcBin,
		"HC_SESSION": sessao, "HC_SOCKET": "",
		"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
		"ORQ_LIMPEZA_AUTOMATICA": "0",
	}
	ok(t, envCLI, "coord", "registrar", "coord-r6", "--modelo", "claude-opus-4-6", "--runtime", central.RuntimeHerdrCore, "--canal", sessao, "--pane", "t0", "--core-id", infoCore.CoreID)
	ok(t, envCLI, "onda", "criar", "Onda R6", "--nome", "onda-r6", "--us", "orq/183", "--coord", "coord-r6")

	app := &App{Env: func(k string) string { return envCLI[k] }}
	st, err := app.store(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coords, _ := st.ListarCoords(ctx)
	coord := coords[0]
	snapIni, _ := st.SnapshotProprio(ctx, false)
	onda := snapIni.Coordenadores[0].Ondas[0]

	workerLog := filepath.Join(root, "worker-r6.log")
	workerScript := filepath.Join(binDir, "agy")
	if err := os.WriteFile(workerScript, []byte(fmt.Sprintf(`#!/bin/sh
printf 'model: gemini-4-neon-medium\n'
sleep 0.5
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> %q
  printf 'CONSUMIDO_R6\n'
  sleep 0.1
  printf '\033]7501;state=idle\007'
done
`, workerLog)), 0o755); err != nil {
		t.Fatal(err)
	}

	sha := strings.Repeat("d", 40)
	usRef := refs.US{Projeto: "orq", Ref: 183}
	opts := despacho.OpcoesExecutar{
		US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao",
		Tentativa: 1, VersaoEntrega: 1, SHA: sha,
		Contrato: central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r6",
			Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-183",
			Papel: "implementacao", Rodada: 1, SHA: sha,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
		},
		TitularExecucao: "tit-r6-1", TTLReserva: 5 * time.Minute,
		RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-180",
		WorkspaceID: infoCore.CoreID, AgenteNome: "tg-183_executor", PromptTexto: "prompt-r6",
		ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
		RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimp},
	}

	// 1o despacho inicia o worker real e para em agente_ocupado antes do OSC 7501 idle.
	ad1 := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, err1 := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: ad1, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, opts); err1 == nil || !strings.Contains(err1.Error(), "agente_ocupado") {
		t.Fatalf("1o despacho r6 deveria parar em agente_ocupado, veio: %v", err1)
	}

	// Aguarda worker real ficar idle e coleta identidade física real do hc 0.1.23.
	var tmWorker runtime.TerminalInfo
	dlIdle := time.Now().Add(5 * time.Second)
	for time.Now().Before(dlIdle) {
		ts, _ := hcReal.ListarTerminais(ctx, false)
		for _, tm := range ts {
			if tm.Labels["orq.agente"] == "tg-183_executor" {
				tmWorker = tm
				break
			}
		}
		if tmWorker.Address != "" && tmWorker.Reported && tmWorker.Status == "idle" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if tmWorker.Address == "" || tmWorker.Status != "idle" {
		t.Fatalf("worker real não atingiu idle: %+v", tmWorker)
	}
	termos = append(termos, tmWorker.Address)

	// Subcaso 1 (inicio invertido): HerdrCore.Entregar com 4 campos físicos válidos,
	// primeiro com IdInicializacao divergente e depois ausente -> ambos falha_pre_envio e 0 consumos!
	pedBase := runtime.PedidoEntrega{
		Vinculo: &central.VinculoInstancia{
			Runtime:             central.RuntimeHerdrCore,
			CanalRuntime:        sessao,
			CoreID:              infoCore.CoreID,
			PaneID:              tmWorker.Address,
			InstanciaReceptorID: tmWorker.Labels["orq.receptor_id"],
		},
		TentativaID:       tmWorker.Labels["orq.tentativa_id"],
		CoreID:            infoCore.CoreID,
		PaneID:            tmWorker.Address,
		TerminalPID:       tmWorker.PID,
		TerminalCreatedMs: tmWorker.CreatedMs,
		ChaveOperacao:     "op-inicio-r6",
		TipoOperacao:      "despacho",
		Texto:             "nao-deve-consumir",
	}
	pedDiv := pedBase
	pedDiv.IdInicializacao = "init-divergente-r6"
	if resDiv, _ := hcReal.Entregar(ctx, pedDiv); resDiv.Estado != runtime.EntregaFalhaPre {
		t.Fatalf("inicio invertido (divergente): esperado falha_pre_envio, veio %+v", resDiv)
	}
	pedAus := pedBase
	pedAus.IdInicializacao = ""
	if resAus, _ := hcReal.Entregar(ctx, pedAus); resAus.Estado != runtime.EntregaFalhaPre {
		t.Fatalf("inicio invertido (ausente): esperado falha_pre_envio, veio %+v", resAus)
	}
	if b, berr := os.ReadFile(workerLog); berr == nil && len(b) > 0 {
		t.Fatalf("inicio invertido: 0 consumos esperados, veio %q", string(b))
	}

	// Subcaso 2 (recibo invertido): intercepta ConfirmarEnvioDespacho após entrega real no hc 0.1.23,
	// retoma em novo ExecHerdrCore e comprova reconciliação + finalização de US, evento e snapshot!
	stQueda := &storeQuedaConfirmarR6{Central: st}
	adQueda := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	if _, errQ := despacho.ExecutarDespacho(ctx, stQueda, &coord, despacho.Adaptadores{
		Herdr: adQueda, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, opts); errQ == nil || stQueda.ultimoResultado != "entregue" {
		t.Fatalf("recibo invertido: esperada queda pós-entregue, err=%v resultado=%q", errQ, stQueda.ultimoResultado)
	}

	adRec := &despacho.ExecHerdrCore{
		Core: hcReal, Cwd: wtDir,
		EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
		OrqBin:       orqReal,
		UsarReceptor: true,
	}
	resRec, errRec := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: adRec, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
	}, opts)
	if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado || !resRec.PromptEnviado {
		t.Fatalf("recibo invertido: retomada deveria reconciliar e finalizar: res=%+v err=%v", resRec, errRec)
	}
	linhas := lerLinhasNaoVaziasTG180(t, workerLog)
	if len(linhas) != 1 {
		t.Fatalf("recibo invertido: esperado exatamente 1 consumo no worker real, houve %d", len(linhas))
	}
	_, usPos, errUS := st.LocalizarUS(ctx, &coord, usRef)
	if errUS != nil {
		t.Fatal(errUS)
	}
	if usPos.Status != "exec" || usPos.PaneID == nil || *usPos.PaneID != tmWorker.Address ||
		usPos.Papel == nil || *usPos.Papel != "implementacao" || usPos.Rodada == nil || *usPos.Rodada != 1 ||
		contarDespachoCLITG180(usPos.Telemetria) != 1 {
		t.Fatalf("recibo invertido: US não finalizada corretamente: status=%s pane=%v papel=%v rodada=%v eventos=%d",
			usPos.Status, usPos.PaneID, usPos.Papel, usPos.Rodada, contarDespachoCLITG180(usPos.Telemetria))
	}
	// Confere também o snapshot da Central após queda e repetição.
	snapPos, errSnap := st.SnapshotProprio(ctx, false)
	if errSnap != nil || len(snapPos.Coordenadores) != 1 || len(snapPos.Coordenadores[0].Ondas) != 1 || len(snapPos.Coordenadores[0].Ondas[0].US) != 1 {
		t.Fatalf("recibo invertido: snapshot inesperado: err=%v", errSnap)
	}
	usSnap := snapPos.Coordenadores[0].Ondas[0].US[0]
	if usSnap.Status != "exec" || usSnap.PaneID == nil || *usSnap.PaneID != tmWorker.Address || usSnap.Papel == nil || *usSnap.Papel != "implementacao" {
		t.Fatalf("recibo invertido: snapshot da US divergente: status=%s pane=%v papel=%v", usSnap.Status, usSnap.PaneID, usSnap.Papel)
	}
}

// Exercita os dois cenários da revisão R10 (`lock.json` e `liberar.json` — US #180 #510)
// de ponta a ponta via servidor HTTP/Unix real (`apiteste.ServidorUnix`) e `hc 0.1.23` real isolado:
//   - lock: sem pedir wait, ReivindicarEfeitoDespacho na chave interna é recusado via RPC
//     (`efeito_reservado_interno`) e a reconciliação por recibo termina em exec com pane e papel;
//   - liberar: após 2x wait direto, ReivindicarEfeitoDespacho e ConcluirEfeitoDespacho(Liberar=true)
//     são recusados via RPC e a reconciliação mantém wait; ambos com 1 despacho, 1 reserva, 1 evento e 1 consumo.
func TestTG180_R11_EsperaInternaViaAPIServidorEHcReal(t *testing.T) {
	hcBin := localizarHCTG180(t)

	for _, modo := range []string{"lock", "liberar"} {
		t.Run(modo, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			hcSockRoot, err := os.MkdirTemp("/tmp", "h180r11-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(hcSockRoot) })

			root := t.TempDir()
			binDir := filepath.Join(root, "bin")
			if err := os.MkdirAll(binDir, 0o700); err != nil {
				t.Fatal(err)
			}
			orqReal := compilarOrqRealTG180(t, binDir)
			cfgDir := filepath.Join(root, "cfg")
			hcStateDir := filepath.Join(hcSockRoot, "s")
			runDir := filepath.Join(hcSockRoot, "r")
			orqStateDir := filepath.Join(hcSockRoot, "o")
			trabDir := filepath.Join(root, "trab")
			wtDir := filepath.Join(root, "wt")
			tmpLimp := filepath.Join(root, "tmp")
			for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, wtDir, tmpLimp} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			sessao := fmt.Sprintf("r11-%s-%d", modo, time.Now().UnixNano()%1_000_000_000)
			hcEnvMap := map[string]string{
				"HC_SESSION": sessao, "HC_SOCKET": "",
				"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
			}
			var hcEnvExtra []string
			for k, v := range hcEnvMap {
				hcEnvExtra = append(hcEnvExtra, k+"="+v)
			}
			var corePID int64
			var termos []string
			t.Cleanup(func() {
				if corePID <= 0 {
					return
				}
				ctxS, cS := context.WithTimeout(context.Background(), 5*time.Second)
				defer cS()
				for _, a := range termos {
					k := exec.CommandContext(ctxS, hcBin, "kill", a)
					k.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
					_ = k.Run()
				}
				stop := exec.CommandContext(ctxS, hcBin, "server", "stop")
				stop.Env = aplicarEnvTG180(os.Environ(), hcEnvMap)
				_ = stop.Run()
				dl := time.Now().Add(3 * time.Second)
				for time.Now().Before(dl) {
					if syscall.Kill(int(corePID), 0) != nil {
						return
					}
					time.Sleep(30 * time.Millisecond)
				}
				t.Errorf("core isolado r11/%s (pid=%d) ainda vivo após stop", modo, corePID)
			})

			hcReal := &runtime.HerdrCore{
				Ferramentas: enriquecer.Ferramentas{
					Env: func(k string) string {
						if k == "ORQ_HC_BIN" {
							return hcBin
						}
						if v, ok := hcEnvMap[k]; ok {
							return v
						}
						return os.Getenv(k)
					},
					Timeout: 10 * time.Second,
				},
				Sessao: sessao, DirEstado: orqStateDir, EnvExtra: hcEnvExtra,
			}
			infoCore, err := hcReal.CoreInfo(ctx)
			if err != nil || infoCore.PID <= 0 {
				t.Fatalf("CoreInfo r11/%s: %+v err=%v", modo, infoCore, err)
			}
			corePID = infoCore.PID

			dbURL := pgteste.Novo(t)
			srvURL := apiteste.ServidorUnix(t, dbURL)
			envCLI := map[string]string{
				"ORQ_SERVIDOR_URL": srvURL, "ORQ_STATE_DIR": orqStateDir, "ORQ_TRABALHO_DIR": trabDir,
				"ORQ_RUNTIME": central.RuntimeHerdrCore, "ORQ_HC_BIN": hcBin,
				"HC_SESSION": sessao, "HC_SOCKET": "",
				"XDG_CONFIG_HOME": cfgDir, "XDG_STATE_HOME": hcStateDir, "XDG_RUNTIME_DIR": runDir,
				"ORQ_LIMPEZA_AUTOMATICA": "0",
			}
			ok(t, envCLI, "coord", "registrar", "coord-r11", "--modelo", "claude-opus-4-6", "--runtime", central.RuntimeHerdrCore, "--canal", sessao, "--pane", "t0", "--core-id", infoCore.CoreID)
			ok(t, envCLI, "onda", "criar", "Onda R11", "--nome", "onda-r11", "--us", "orq/184", "--coord", "coord-r11")

			app := &App{Env: func(k string) string { return envCLI[k] }}
			st, err := app.store(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			coords, _ := st.ListarCoords(ctx)
			coord := coords[0]
			snapIni, _ := st.SnapshotProprio(ctx, false)
			onda := snapIni.Coordenadores[0].Ondas[0]

			workerLog := filepath.Join(root, "worker-r11.log")
			workerScript := filepath.Join(binDir, "agy")
			if err := os.WriteFile(workerScript, []byte(fmt.Sprintf(`#!/bin/sh
printf 'model: gemini-4-neon-medium\n'
sleep 0.5
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> %q
  printf 'CONSUMIDO_R11\n'
  sleep 0.1
  printf '\033]7501;state=idle\007'
done
`, workerLog)), 0o755); err != nil {
				t.Fatal(err)
			}

			usRef := refs.US{Projeto: "orq", Ref: 184}
			sha := strings.Repeat("e", 40)
			opts := despacho.OpcoesExecutar{
				US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao",
				Tentativa: 1, VersaoEntrega: 1, SHA: sha,
				Contrato: central.ContratoDespacho{
					VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r11",
					Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-184",
					Papel: "implementacao", Rodada: 1, SHA: sha,
					EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
					Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
				},
				TitularExecucao: "tit-r11-" + modo, TTLReserva: 5 * time.Minute,
				RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-180",
				WorkspaceID: infoCore.CoreID, AgenteNome: "tg-184_executor", PromptTexto: "prompt-r11-" + modo,
				ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
				RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimp},
			}

			// 0. Inicia worker real e aguarda OSC 7501 idle.
			adIni := &despacho.ExecHerdrCore{
				Core: hcReal, Cwd: wtDir,
				EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
				OrqBin:       orqReal,
				UsarReceptor: true,
			}
			if _, err0 := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
				Herdr: adIni, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
			}, opts); err0 == nil || !strings.Contains(err0.Error(), "agente_ocupado") {
				t.Fatalf("r11/%s 1o despacho deveria parar em agente_ocupado, veio: %v", modo, err0)
			}
			var tmWorker runtime.TerminalInfo
			dlIdle := time.Now().Add(5 * time.Second)
			for time.Now().Before(dlIdle) {
				ts, _ := hcReal.ListarTerminais(ctx, false)
				for _, tm := range ts {
					if tm.Labels["orq.agente"] == "tg-184_executor" {
						tmWorker = tm
						break
					}
				}
				if tmWorker.Address != "" && tmWorker.Reported && tmWorker.Status == "idle" {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
			if tmWorker.Address == "" || tmWorker.Status != "idle" {
				t.Fatalf("r11/%s worker real não atingiu idle: %+v", modo, tmWorker)
			}
			termos = append(termos, tmWorker.Address)

			// 1. Intercepta ConfirmarEnvioDespacho após entrega real ao worker via hc 0.1.23.
			stQueda := &storeQuedaConfirmarR6{Central: st}
			ad1 := &despacho.ExecHerdrCore{
				Core: hcReal, Cwd: wtDir,
				EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
				OrqBin:       orqReal,
				UsarReceptor: true,
			}
			if _, errQ := despacho.ExecutarDespacho(ctx, stQueda, &coord, despacho.Adaptadores{
				Herdr: ad1, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
			}, opts); errQ == nil || stQueda.ultimoResultado != "entregue" {
				t.Fatalf("r11/%s: esperada queda pós-entregue, err=%v resultado=%q", modo, errQ, stQueda.ultimoResultado)
			}

			ds, err := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &usRef})
			if err != nil || len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
				t.Fatalf("r11/%s: despacho deveria estar em_envio: %+v err=%v", modo, ds, err)
			}
			d := ds[0]
			chaveEsp := fmt.Sprintf("despacho:%d:espera_explicita", d.ID)

			// 2. Executa ataque pelo RPC real da API.
			if modo == "lock" {
				if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
					Chave: chaveEsp, Titular: d.TitularExecucao, DespachoID: &d.ID,
				}); output.AsError(err).Code != "efeito_reservado_interno" {
					t.Fatalf("r11/lock: RPC deveria recusar com efeito_reservado_interno, veio: %v", err)
				}
			} else {
				for range 2 {
					if _, alt, err := st.AtualizarStatus(ctx, &coord, usRef, central.MudancaStatus{
						Status: "wait", ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
					}); err != nil || alt {
						t.Fatalf("r11/liberar: wait direto: alt=%t err=%v", alt, err)
					}
				}
				if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
					Chave: chaveEsp, Titular: d.TitularExecucao, DespachoID: &d.ID,
				}); output.AsError(err).Code != "efeito_reservado_interno" {
					t.Fatalf("r11/liberar: Reivindicar via RPC deveria falhar com efeito_reservado_interno, veio: %v", err)
				}
				if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
					Chave: chaveEsp, Titular: d.TitularExecucao, DespachoID: &d.ID, Liberar: true,
				}); output.AsError(err).Code != "efeito_reservado_interno" {
					t.Fatalf("r11/liberar: Liberar via RPC deveria falhar com efeito_reservado_interno, veio: %v", err)
				}
			}

			// 3. Retoma por recibo em novo ExecHerdrCore e valida estado final.
			ad2 := &despacho.ExecHerdrCore{
				Core: hcReal, Cwd: wtDir,
				EnvWorker:    map[string]string{"PATH": binDir + ":" + os.Getenv("PATH")},
				OrqBin:       orqReal,
				UsarReceptor: true,
			}
			resRec, errRec := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
				Herdr: ad2, Git: &fakeGitTG180{headSHA: sha, branch: "TG-180"},
			}, opts)
			if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado {
				t.Fatalf("r11/%s: reconciliação falhou: res=%+v err=%v", modo, resRec, errRec)
			}
			linhas := lerLinhasNaoVaziasTG180(t, workerLog)
			if len(linhas) != 1 {
				t.Fatalf("r11/%s: esperado 1 consumo no worker real, houve %d", modo, len(linhas))
			}
			_, usPos, err := st.LocalizarUS(ctx, &coord, usRef)
			if err != nil {
				t.Fatal(err)
			}
			resvs, _ := st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID})
			dsFim, _ := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &usRef})
			if len(resvs) != 1 || len(dsFim) != 1 || contarDespachoCLITG180(usPos.Telemetria) != 1 {
				t.Fatalf("r11/%s: esperado 1 reserva, 1 despacho, 1 evento: res=%d desp=%d ev=%d",
					modo, len(resvs), len(dsFim), contarDespachoCLITG180(usPos.Telemetria))
			}
			if modo == "lock" {
				if usPos.Status != "exec" || usPos.PaneID == nil || *usPos.PaneID == "" || usPos.Papel == nil || *usPos.Papel != "implementacao" {
					t.Fatalf("r11/lock: esperado exec com pane e papel: status=%s pane=%v papel=%v", usPos.Status, usPos.PaneID, usPos.Papel)
				}
			} else {
				if usPos.Status != "wait" {
					t.Fatalf("r11/liberar: esperado wait preservado, veio %s", usPos.Status)
				}
			}
		})
	}
}

func lerLinhasNaoVaziasTG180(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ler %s: %v", path, err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}
