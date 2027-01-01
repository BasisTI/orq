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
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/semdaemon"
)

// Captura variáveis explícitas de opt-in antes de TestMain/semdaemon.Main sanitizar o ambiente.
// O teste real com agy nunca roda por padrão em `go test ./...`: exige ORQ_TEST_AGY_TRUSTED_CWD
// explicitamente definido apontando para um diretório confiável (sem fallback nem caminhos fixos).
var (
	cwdConfiavelAgyR8 = os.Getenv("ORQ_TEST_AGY_TRUSTED_CWD")
	homeOptInAgyR8    = os.Getenv("ORQ_TEST_AGY_HOME")
)

// TestTG159_R8_DiscriminanteAgyRealEmHCIsolado executa o controle discriminante opt-in com
// hc 0.1.23 real e agy 1.6.4 real em sessão/estado exclusivos (C5 R8):
//   - Controle positivo: `orq runtime receptor` encapsulando `agy --model=gemini-4-neon-medium`
//     (sem AGY_CLI_OSC7501=on e sem script simulando OSC) reporta `reported=true` e `status=idle`
//     no `hc`, permitindo `OciosoComprovado()==true` e despacho headless real com 1 prompt inofensivo,
//     transição comprovada, recibo exato, prova v2 e retomada sem duplicação.
//   - Controle adverso: processo filho sem OSC 7501 sob o mesmo receptor permanece `reported=false`,
//     `OciosoComprovado()==false` e é recusado com `agente_ocupado` (0 prompts).
func TestTG159_R8_DiscriminanteAgyRealEmHCIsolado(t *testing.T) {
	if testing.Short() {
		t.Skip("pulado com -short")
	}
	trustedCWD := strings.TrimSpace(cwdConfiavelAgyR8)
	if trustedCWD == "" {
		t.Skip("teste opt-in com agy real: defina ORQ_TEST_AGY_TRUSTED_CWD apontando para o diretório confiável")
	}
	if st, err := os.Stat(trustedCWD); err != nil || !st.IsDir() {
		t.Fatalf("ORQ_TEST_AGY_TRUSTED_CWD inválido (%q): %v", trustedCWD, err)
	}
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skipf("hc ausente no ambiente: %v", err)
	}
	agyBin, err := exec.LookPath("agy")
	if err != nil {
		t.Skipf("agy ausente no ambiente: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Compila o binário REAL do orq do checkout atual em diretório descartável.
	orqReal := filepath.Join(t.TempDir(), "orq-r8-real")
	cmdBuild := exec.CommandContext(ctx, "go", "build", "-o", orqReal, "../../cmd/orq")
	if out, err := cmdBuild.CombinedOutput(); err != nil {
		t.Fatalf("compilar orq real: %v (%s)", err, string(out))
	}

	root, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatalf("MkdirTemp curto: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	cfgDir := filepath.Join(root, "c")
	hcStateDir := filepath.Join(root, "s")
	runDir := filepath.Join(root, "r")
	orqStateDir := filepath.Join(root, "o")
	trabDir := filepath.Join(root, "w")
	tmpLimpeza := filepath.Join(root, "t")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, tmpLimpeza} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	sessao := fmt.Sprintf("r8-%d", time.Now().UnixNano()%1_000_000_000)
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
			Timeout: 10 * time.Second,
		},
		Sessao:    sessao,
		DirEstado: orqStateDir,
		EnvExtra:  envHC,
	}

	var terminaisCriados []string
	var corePID int64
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
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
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
	t.Logf("hc isolado: version=%s core_id=%s pid=%d agy=%s", infoCore.Version, infoCore.CoreID, infoCore.PID, agyBin)

	// 1. Controle adverso: processo sem OSC 7501 sob o receptor corrigido permanece live e reported=false.
	instAdv := "r8adv"
	termAdv, err := hcReal.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv: []string{
			orqReal, "runtime", "receptor",
			"--instancia", instAdv,
			"--dir-estado", orqStateDir,
			"--", "/bin/sh", "-c", "sleep 30",
		},
		Cwd: trustedCWD,
		Env: map[string]string{
			"ORQ_STATE_DIR": orqStateDir,
			"ORQ_HC_BIN":    hcBin,
			"HC_SESSION":    sessao,
		},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("lançar controle adverso: %v", err)
	}
	terminaisCriados = append(terminaisCriados, termAdv.Address)
	time.Sleep(400 * time.Millisecond)
	obsAdv, err := hcReal.ObterTerminal(ctx, termAdv.Address)
	if err != nil {
		t.Fatalf("ObterTerminal adverso: %v", err)
	}
	if obsAdv.State != "live" {
		tela, _ := hcReal.LerSaida(ctx, termAdv.Address, 50)
		t.Fatalf("controle adverso encerrou inesperadamente: %+v\ntela:\n%s", obsAdv, tela)
	}
	if obsAdv.Reported || obsAdv.OciosoComprovado() {
		t.Fatalf("controle adverso sem OSC 7501 não podia reportar idle: %+v", obsAdv)
	}

	// 2. Controle positivo: despacho headless real da Central com `agy 1.6.4` real sob `orq runtime receptor`.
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

	ok(t, envCLI, "coord", "registrar", "coord-r8",
		"--modelo", "claude-opus-4-6",
		"--runtime", central.RuntimeHerdrCore,
		"--canal", sessao,
		"--pane", termAdv.Address,
		"--core-id", infoCore.CoreID,
		"--receptor", instAdv,
	)
	t.Cleanup(func() {
		semdaemon.Parar(orqStateDir)
	})
	ok(t, envCLI, "onda", "criar", "Onda R8 Agy Real", "--nome", "onda-r8", "--us", "orq/159", "--coord", "coord-r8")

	app := &App{Env: func(k string) string { return envCLI[k] }}
	st, err := app.store(ctx)
	if err != nil {
		t.Fatalf("abrir store cliente: %v", err)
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

	sha := strings.Repeat("c", 40)
	contrato := central.ContratoDespacho{
		VersaoContrato:    "1.0",
		Politica:          "separacao-familias-v1",
		HashPolitica:      "sha256:r8-agy-real",
		Status:            "selecionado",
		Onda:              fmt.Sprintf("%d", onda.ID),
		Projeto:           "orq",
		US:                "TG-159",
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

	envWorker := map[string]string{
		"PATH":            os.Getenv("PATH"),
		"ORQ_STATE_DIR":   orqStateDir,
		"ORQ_HC_BIN":      hcBin,
		"HC_SESSION":      sessao,
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	if homeOpt := strings.TrimSpace(homeOptInAgyR8); homeOpt != "" {
		envWorker["HOME"] = homeOpt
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
		TitularExecucao:  "titular-r8-1",
		TTLReserva:       5 * time.Minute,
		RepoDir:          trustedCWD,
		WorktreeDir:      trustedCWD,
		Branch:           "TG-159",
		WorkspaceID:      infoCore.CoreID,
		AgenteNome:       "tg-159_r8_agy",
		PromptTexto:      "Responda apenas OK e não execute nenhuma ferramenta nem edite arquivos.",
		ModeloObservado:  "gemini-4-neon-medium",
		EsforcoObservado: "medium",
		FamiliaObservada: "gemini",
		RaizesLimpeza:    limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	}

	novoAdaptadores := func() despacho.Adaptadores {
		return despacho.Adaptadores{
			Herdr: &despacho.ExecHerdrCore{
				Core:         hcReal,
				Parent:       termAdv.Address,
				OrqBin:       orqReal,
				UsarReceptor: true,
				Cwd:          trustedCWD,
				EnvWorker:    envWorker,
				LabelsBase: map[string]string{
					"orq.onda": fmt.Sprintf("%d", onda.ID),
				},
			},
			Git: &fakeGitTG180{headSHA: sha, branch: "TG-159"},
		}
	}

	// 1o despacho: lança o worker real `agy 1.6.4` sob `orq runtime receptor`.
	res1, err1 := despacho.ExecutarDespacho(ctx, st, &coord, novoAdaptadores(), optsDesp)
	paneWorker := ""
	if tsPos1, lerr := hcReal.ListarTerminais(ctx, false); lerr == nil {
		for _, tm := range tsPos1 {
			if tm.Address != termAdv.Address {
				terminaisCriados = append(terminaisCriados, tm.Address)
				paneWorker = tm.Address
			}
		}
	}
	if paneWorker == "" {
		t.Fatalf("worker agy real não localizado no hc após 1o despacho: res=%+v err=%v", res1, err1)
	}
	if err1 != nil {
		if output.AsError(err1).Code != "agente_ocupado" {
			t.Fatalf("1o despacho falhou com erro inesperado (não agente_ocupado): res=%+v err=%v", res1, err1)
		}
		// Aguarda o `agy 1.6.4` real reportar OSC 7501 `idle` genuinamente no `hc`.
		deadlineIdle := time.Now().Add(20 * time.Second)
		var termIdle runtime.TerminalInfo
		for {
			termIdle, err = hcReal.ObterTerminal(ctx, paneWorker)
			if err == nil && termIdle.Reported && termIdle.OciosoComprovado() {
				break
			}
			if time.Now().After(deadlineIdle) {
				t.Fatalf("agy real sob receptor não atingiu idle reportado em 20s: %+v err=%v", termIdle, err)
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Logf("agy real sob receptor atingiu idle comprovado: addr=%s reported=%v status=%q turn=%d pid=%d",
			termIdle.Address, termIdle.Reported, termIdle.Status, termIdle.Turn, termIdle.PID)

		// 2o despacho (novo ExecHerdrCore -> retomada do mesmo worker real) entrega 1 prompt inofensivo.
		res2, err2 := despacho.ExecutarDespacho(ctx, st, &coord, novoAdaptadores(), optsDesp)
		if err2 != nil {
			t.Fatalf("2o despacho (retomada pós-idle do agy real) falhou: res=%+v err=%v", res2, err2)
		}
		if res2.Execucao.Estado != central.DespachoEnviado {
			t.Fatalf("2o despacho não confirmou enviado: %+v", res2.Execucao)
		}
		t.Logf("2o despacho enviado ao agy real: pane=%s exec_id=%d chave=%q", paneWorker, res2.Execucao.ID, res2.Execucao.ChaveIdempotente)
	} else {
		if res1.Execucao.Estado != central.DespachoEnviado {
			t.Fatalf("1o despacho inesperado: %+v", res1.Execucao)
		}
		t.Logf("1o despacho já encontrou agy real idle e enviou: pane=%s exec_id=%d chave=%q", paneWorker, res1.Execucao.ID, res1.Execucao.ChaveIdempotente)
	}

	// Confere idempotência na retomada (3o despacho não reenvia nem cria novo worker).
	res3, err3 := despacho.ExecutarDespacho(ctx, st, &coord, novoAdaptadores(), optsDesp)
	if err3 != nil {
		t.Fatalf("3o despacho (retry idempotente) falhou: res=%+v err=%v", res3, err3)
	}
	if res3.Execucao.Estado != central.DespachoEnviado {
		t.Fatalf("3o despacho idempotente inesperado: %+v", res3.Execucao)
	}
	desps, err := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &usRef})
	if err != nil || len(desps) != 1 || desps[0].Estado != central.DespachoEnviado {
		t.Fatalf("esperava 1 despacho enviado na Central: %+v err=%v", desps, err)
	}
	termFinal, err := hcReal.ObterTerminal(ctx, paneWorker)
	if err != nil {
		t.Fatalf("ObterTerminal final: %v", err)
	}
	t.Logf("estado final agy real: addr=%s reported=%v status=%q turn=%d estado_despacho=%s",
		termFinal.Address, termFinal.Reported, termFinal.Status, termFinal.Turn, desps[0].Estado)
}
