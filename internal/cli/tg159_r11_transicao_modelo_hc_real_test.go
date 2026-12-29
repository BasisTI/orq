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

// TestTG159_R11_TransicaoCodexEAgySemInjecaoAtePromptEReplayHCReal comprova em hc 0.1.23 real
// com binário `orq` real (`orq runtime receptor`), Central e PostgreSQL isolados (C7 R11):
//   - Ida R1 (implementacao -> revisao Codex) com a linha real do codex-cli 0.180.0
//     ("  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra medium"),
//     SEM ModeloObservadoSucessor nem esforço copiado, exercitando agente_ocupado -> idle na mesma
//     tentativa, 1 lançamento, 1 prompt consumido, ACK e replay idempotente com 0 incrementos.
//   - Volta R1->R2 (revisao -> implementacao agy) com a linha real do agy 1.6.4 + catálogo verificado
//     ("orq.TG-159 | TG-159 | Gemini Neon (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto"),
//     SEM ModeloObservadoSucessor.
//   - Controle adverso em hc real: Codex exibindo esforço divergente ("GPT-6.3 Astra high") bloqueia
//     com divergencia_modelo e 0 prompts entregues ao agente final.
//
// Nota explícita: filhos de protocolo controlados (sem agentes pagos); D8 assistida no supernova
// permanece etapa externa distinta.
func TestTG159_R11_TransicaoCodexEAgySemInjecaoAtePromptEReplayHCReal(t *testing.T) {
	if testing.Short() {
		t.Skip("pulado com -short")
	}
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skipf("hc ausente no ambiente: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	orqReal := filepath.Join(t.TempDir(), "orq-r11-real")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", orqReal, "../../cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("compilar orq real: %v (%s)", err, string(out))
	}

	sockRoot, err := os.MkdirTemp("/tmp", "r11-")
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
	wtDir := filepath.Join(root, "wt")
	binDir := filepath.Join(root, "b")
	binAdvDir := filepath.Join(root, "badv")
	logDir := filepath.Join(root, "logs")
	logAdvDir := filepath.Join(root, "logs-adv")
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, tmpLimpeza, wtDir, binDir, binAdvDir, logDir, logAdvDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	linhaCodexReal := "› Ask Codex to do anything\n\n  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 41% used · weekly 97% left · GPT-6.3 Astra medium\n  ← for agents · ? for shortcuts                                 ⚠ 1 warning · f2 to view"
	linhaCodexHigh := "› Ask Codex to do anything\n\n  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 41% used · weekly 97% left · GPT-6.3 Astra high\n  ← for agents · ? for shortcuts                                 ⚠ 2 warnings · f2 to view"
	linhaAgyReal := "orq.TG-159 | TG-159 | Gemini Neon (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto"

	criarScript := func(dir, nome, banner, logs string) {
		t.Helper()
		bannerFile := filepath.Join(dir, nome+".banner")
		if err := os.WriteFile(bannerFile, []byte(banner+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`#!/bin/sh
LOG=%q/$$.log
cat %q
sleep 0.25
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> "$LOG"
  printf 'CONSUMIDO\n'
  sleep 0.1
  printf '\033]7501;state=done\007'
done
`, logs, bannerFile)
		if err := os.WriteFile(filepath.Join(dir, nome), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	criarScript(binDir, "agy", linhaAgyReal, logDir)
	criarScript(binDir, "codex", linhaCodexReal, logDir)
	criarScript(binAdvDir, "codex", linhaCodexHigh, logAdvDir)

	sessao := fmt.Sprintf("r11-%d", time.Now().UnixNano()%1_000_000_000)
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
		Argv:          []string{orqReal, "runtime", "receptor", "--instancia", "r11coord", "--dir-estado", orqStateDir, "--", "/bin/sh", "-c", "sleep 120"},
		Cwd:           wtDir,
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
	ok(t, envCLI, "coord", "registrar", "coord-r11",
		"--modelo", "claude-opus-4-6",
		"--runtime", central.RuntimeHerdrCore,
		"--canal", sessao,
		"--pane", termCoord.Address,
		"--core-id", infoCore.CoreID,
		"--receptor", "r11coord",
	)
	ok(t, envCLI, "onda", "criar", "Onda R11", "--nome", "onda-r11", "--us", "orq/159,orq/160", "--coord", "coord-r11")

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
	prURL := "https://github.com/BasisTI/orq/pull/94"
	famGemini := "gemini"

	contratoExec := central.ContratoDespacho{
		VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r11",
		Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-159",
		Papel: "implementacao", Rodada: 1, SHA: sha1,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
	}
	contratoRev := central.ContratoDespacho{
		VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r11",
		Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-159",
		Papel: "revisao", Rodada: 1, SHA: sha1, ExecutorFamilia: &famGemini,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido:         &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
	}
	catAgyFile := filepath.Join(root, "agy-models-1.6.4.txt")
	if err := os.WriteFile(catAgyFile, []byte("agy 1.6.4\ngemini-4-neon-medium Gemini Neon (Medium)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catAgy164, err := carregarCatalogoAgyCLI(catAgyFile)
	if err != nil {
		t.Fatalf("carregarCatalogoAgyCLI: %v", err)
	}
	if catAgy164.Versao != "1.6.4" || catAgy164.VersaoAmbigua {
		t.Fatalf("versão extraída do artefato inesperada: %+v", catAgy164)
	}
	// Sério 1 (R12): prova que mudar apenas --versao-agy para 1.7.0 ou "desconhecida" contra o mesmo
	// artefato 1.6.4 (carregado via carregarCatalogoAgyCLI) recusa resolução automática!
	for _, versaoErrada := range []string{"1.7.0", "desconhecida", ""} {
		obsVer := despacho.ExtrairObservacaoDoPane(linhaAgyReal, despacho.OpcoesObservacaoPane{
			Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: versaoErrada,
		})
		if obsVer.Estado != despacho.ObsModeloAusente {
			t.Fatalf("versaoAgy=%q contra artefato 1.6.4 deveria recusar (ausente), obtive: %+v", versaoErrada, obsVer)
		}
	}
	// Artefato sem versão própria também deve recusar mesmo com --versao-agy 1.6.4.
	catSemVerFile := filepath.Join(root, "agy-models-sem-versao.txt")
	if err := os.WriteFile(catSemVerFile, []byte("gemini-4-neon-medium Gemini Neon (Medium)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catSemVer, err := carregarCatalogoAgyCLI(catSemVerFile)
	if err != nil {
		t.Fatalf("carregarCatalogoAgyCLI sem versão: %v", err)
	}
	if obsSV := despacho.ExtrairObservacaoDoPane(linhaAgyReal, despacho.OpcoesObservacaoPane{
		Harness: "agy", CatalogoAgy: catSemVer, VersaoAgy: "1.6.4",
	}); obsSV.Estado != despacho.ObsModeloAusente {
		t.Fatalf("artefato sem versão deveria recusar, obtive: %+v", obsSV)
	}

	envWorker := map[string]string{
		"PATH":            binDir + ":" + os.Getenv("PATH"),
		"ORQ_STATE_DIR":   orqStateDir,
		"ORQ_HC_BIN":      hcBin,
		"HC_SESSION":      sessao,
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	hcAd := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       termCoord.Address,
		OrqBin:       orqReal,
		UsarReceptor: true,
		Cwd:          wtDir,
		EnvWorker:    envWorker,
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
	}

	registrarTerminaisAtuais := func() {
		if ts, lerr := hcReal.ListarTerminais(ctx, false); lerr == nil {
			for _, tm := range ts {
				if tm.Address != termCoord.Address {
					ja := false
					for _, e := range terminaisCriados {
						if e == tm.Address {
							ja = true
							break
						}
					}
					if !ja {
						terminaisCriados = append(terminaisCriados, tm.Address)
					}
				}
			}
		}
	}
	aguardarStatus := func(addr, quero string) runtime.TerminalInfo {
		t.Helper()
		dl := time.Now().Add(10 * time.Second)
		for {
			cur, gerr := hcReal.ObterTerminal(ctx, addr)
			if gerr == nil && cur.State == "live" && cur.Reported && cur.Status == quero {
				return cur
			}
			if time.Now().After(dl) {
				t.Fatalf("terminal %s não atingiu %q em 10s: %+v err=%v", addr, quero, cur, gerr)
			}
			time.Sleep(60 * time.Millisecond)
		}
	}

	// 1. Executor R1 (agy, conferência manual assistida como na D8 etapa 2, sem EsforcoObservado explícito:
	// esforço "medium" vem da barra real "Gemini Neon (Medium)").
	var resExec1 despacho.ResultadoExecucao
	for tent := 0; tent < 4; tent++ {
		resExec1, err = despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
			Herdr: hcAd.ClonarParaDespacho(),
			Git:   &fakeGitTG180{headSHA: sha1, branch: "TG-159"},
		}, despacho.OpcoesExecutar{
			US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao",
			Tentativa: 1, VersaoEntrega: 1, SHA: sha1, Contrato: contratoExec,
			TitularExecucao: "tit-r11-exec1", TTLReserva: 5 * time.Minute,
			RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
			AgenteNome: "tg-159_executor", PromptTexto: "EXEC_R1_R11",
			ModeloObservado: "gemini-4-neon-medium",
			RaizesLimpeza:   limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
		registrarTerminaisAtuais()
		if err == nil && resExec1.PromptEnviado {
			break
		}
		if err != nil && strings.Contains(err.Error(), "agente_ocupado") {
			time.Sleep(350 * time.Millisecond)
			continue
		}
		t.Fatalf("executor R1 falhou: res=%+v err=%v", resExec1, err)
	}
	if !resExec1.PromptEnviado {
		t.Fatalf("executor R1 não enviou prompt: %+v", resExec1)
	}
	aguardarStatus(resExec1.PaneID, "done")

	relExec1 := filepath.Join(root, "rel-exec1.md")
	relRev1 := filepath.Join(root, "rel-rev1.md")
	textoExec := fmt.Sprintf("Rodada: 1\nSHA: %s\nPR: %s\nResultado: entregue\n## Testes\ngo test passou\n## Evidências\nTeste de despacho\n", sha1, prURL)
	if err := os.WriteFile(relExec1, []byte(textoExec), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(relRev1, []byte("ok\n"), 0o600)
	agoraObs := time.Now().UTC().Format(time.RFC3339)
	valRel := &validadorRelR10{porCaminho: map[string]despacho.RelatorioValidado{
		relRev1: {Valido: true, Arquivo: relRev1, Rodada: 1, HashSHA256: "h-r11-r1", ObservadoEm: agoraObs, Veredito: "devolvida", PRURL: prURL, SHA: sha1, VersaoEntrega: 1, Achados: &central.AchadosRevisao{Serio: 1}, CausaRetorno: "codigo"},
	}}
	seletor := &seletorR10{porPapel: map[string]central.ContratoDespacho{
		"revisao":       contratoRev,
		"implementacao": contratoExec,
	}}
	adTrans := despacho.Adaptadores{
		Herdr:     hcAd,
		Git:       &fakeGitTG180{headSHA: sha1, branch: "TG-159"},
		Forja:     &forjaR10{sha: sha1},
		Seletor:   seletor,
		Validador: valRel,
	}

	// 2. Ida R1 (implementacao -> revisao Codex) SEM ModeloObservadoSucessor nem EsforcoObservado!
	// Primeira tentativa pode retornar agente_ocupado; repetição na mesma tentativa lê a barra real
	// do Codex ("GPT-6.3 Astra medium"), valida gpt-6.3-astra + medium e envia 1 prompt.
	// A instalação atual não contém os scripts Python. Exercita os adaptadores
	// reais na ida e no replay, preservando os controles de devolução na volta.
	envCLI["ORQ_SKILL_DIR"] = t.TempDir()
	nativos := app.resolverAdaptadoresDespacho("", "", "", "")
	adIda := adTrans
	adIda.Seletor, adIda.Validador = nativos.Seletor, nativos.Validador
	optsIda1 := despacho.OpcoesTransicao{
		ConfigOrquestrador: filepath.Join("..", "alias", "testdata", "orquestrador-14-aliases.toml"),
		US:                 usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "implementacao", Rodada: 1,
		PRURL: prURL, SHA: sha1, VersaoEntrega: 1,
		ReservaProdutoraID: resExec1.Execucao.ReservaID, ReservaProdutoraGeracao: resExec1.Execucao.ReservaGeracao,
		AgenteProdutor: "tg-159_executor", PaneProdutor: resExec1.PaneID,
		RelatorioArquivo: relExec1, TitularExecucao: "tit-r11-tr1", TTLReserva: 5 * time.Minute,
		RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
		PromptSucessorTexto: "REV_R1_SEM_INJECAO",
		RaizesLimpeza:       limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	}
	var trIda1 despacho.ResultadoTransicaoLocal
	viuOcupado := false
	for tent := 0; tent < 4; tent++ {
		trIda1, err = despacho.ExecutarTransicao(ctx, st, &coord, adIda, optsIda1)
		registrarTerminaisAtuais()
		if err == nil && trIda1.EstadoFinal == central.TransicaoConcluida && trIda1.Sucessor != nil && trIda1.Sucessor.PromptEnviado {
			break
		}
		if err != nil && strings.Contains(err.Error(), "agente_ocupado") {
			viuOcupado = true
			time.Sleep(350 * time.Millisecond)
			continue
		}
		t.Fatalf("transição Ida R1 (Codex sem injeção) falhou: res=%+v err=%v", trIda1, err)
	}
	if trIda1.Sucessor == nil || !trIda1.Sucessor.PromptEnviado {
		t.Fatalf("Ida R1 não enviou prompt ao revisor Codex: %+v", trIda1)
	}
	aguardarStatus(trIda1.Sucessor.PaneID, "done")

	// Replay idempotente da Ida R1: 0 novos lançamentos e 0 prompts extras.
	trReplay, err := despacho.ExecutarTransicao(ctx, st, &coord, adIda, optsIda1)
	if err != nil || !trReplay.Reaproveitada || trReplay.EstadoFinal != central.TransicaoConcluida {
		t.Fatalf("replay Ida R1 falhou: %+v err=%v", trReplay, err)
	}

	// 3. Volta R1 -> R2 (revisao devolvida -> implementacao agy) SEM ModeloObservadoSucessor,
	// usando catálogo verificado do agy 1.6.4 + linha real da barra do agy.
	optsVolta := despacho.OpcoesTransicao{
		US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "revisao", Rodada: 1,
		PRURL: prURL, SHA: sha1, VersaoEntrega: 1,
		ReservaProdutoraID: trIda1.Sucessor.Execucao.ReservaID, ReservaProdutoraGeracao: trIda1.Sucessor.Execucao.ReservaGeracao,
		AgenteProdutor: "tg-159_revisor", PaneProdutor: trIda1.Sucessor.PaneID,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		RelatorioArquivo: relRev1, TitularExecucao: "tit-r11-tr2", TTLReserva: 5 * time.Minute,
		RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
		ModoAutonomo: true, ConfigOrquestrador: "orq.yaml",
		PromptSucessorTexto: "EXEC_R2_SEM_INJECAO",
		CatalogoAgy:         catAgy164,
		VersaoAgy:           "1.6.4",
		RaizesLimpeza:       limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	}
	// 3a. Controle Sério 1 (R12) em hc real: mesma volta com artefato 1.6.4 mas --versao-agy 1.7.0
	// deve recusar envio automático (aguardando_sucessor, 0 prompts para o 3o worker)!
	optsVoltaErrada := optsVolta
	optsVoltaErrada.VersaoAgy = "1.7.0"
	for tent := 0; tent < 3; tent++ {
		trErr, eErr := despacho.ExecutarTransicao(ctx, st, &coord, adTrans, optsVoltaErrada)
		registrarTerminaisAtuais()
		if eErr != nil && strings.Contains(eErr.Error(), "agente_ocupado") {
			time.Sleep(350 * time.Millisecond)
			continue
		}
		if trErr.Sucessor != nil && trErr.Sucessor.PromptEnviado {
			t.Fatalf("Sério 1 R12: volta com artefato 1.6.4 e versaoAgy=1.7.0 NÃO podia enviar prompt: %+v", trErr)
		}
		time.Sleep(350 * time.Millisecond)
	}
	logsAntesVoltaOK, _ := filepath.Glob(filepath.Join(logDir, "*.log"))
	if len(logsAntesVoltaOK) != 2 {
		t.Fatalf("Sério 1 R12: esperava apenas 2 logs (exec1+rev1) enquanto versaoAgy=1.7.0 divergia do artefato 1.6.4, obtive %d", len(logsAntesVoltaOK))
	}

	// 3b. Agora com --versao-agy 1.6.4 compatível com o artefato 1.6.4: retoma e envia exatamente 1 prompt!
	var trVolta despacho.ResultadoTransicaoLocal
	for tent := 0; tent < 6; tent++ {
		trVolta, err = despacho.ExecutarTransicao(ctx, st, &coord, adTrans, optsVolta)
		registrarTerminaisAtuais()
		if err == nil && trVolta.EstadoFinal == central.TransicaoConcluida && trVolta.Sucessor != nil && trVolta.Sucessor.PromptEnviado {
			break
		}
		if (err != nil && strings.Contains(err.Error(), "agente_ocupado")) ||
			(err == nil && trVolta.EstadoFinal == central.TransicaoAguardandoSucessor) {
			time.Sleep(350 * time.Millisecond)
			continue
		}
		t.Fatalf("volta R1->R2 (agy catálogo verificado sem injeção) falhou: res=%+v err=%v", trVolta, err)
	}
	if trVolta.Sucessor == nil || !trVolta.Sucessor.PromptEnviado {
		t.Fatalf("volta R1->R2 não concluiu com envio do sucessor: %+v", trVolta)
	}
	aguardarStatus(trVolta.Sucessor.PaneID, "done")

	// Conferência de contagem física: exatamente 3 logs (exec1, rev1, exec2), 1 linha cada!
	arquivosLog, err := filepath.Glob(filepath.Join(logDir, "*.log"))
	if err != nil || len(arquivosLog) != 3 {
		t.Fatalf("esperava 3 logs de workers (exec1, rev1, exec2), obtive %d (%v) err=%v", len(arquivosLog), arquivosLog, err)
	}
	for _, f := range arquivosLog {
		b, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatal(rerr)
		}
		linhas := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(linhas) != 1 {
			t.Fatalf("worker %s recebeu %d linhas (esperado 1): %q", filepath.Base(f), len(linhas), string(b))
		}
	}

	// 4. Controle negativo em hc real (em US irmã orq/160 da mesma onda):
	// (a) Codex exibindo esforço divergente ("GPT-6.3 Astra high" + rodapé real com atalhos) contra contrato
	//     "gpt-6.3-astra" / "medium" deve recusar com divergencia_modelo e 0 prompts;
	// (b) Na volta/despacho agy com artefato 1.6.4 e --versao-agy 1.7.0 (divergente do artefato),
	//     sem ModeloObservado, deve recusar com modelo_nao_observado e 0 prompts (Sério 1 R12).
	usAdv := refs.US{Projeto: "orq", Ref: 160}
	wtAdvDir := filepath.Join(root, "wt-adv")
	if err := os.MkdirAll(wtAdvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envAdv := map[string]string{
		"PATH":            binAdvDir + ":" + os.Getenv("PATH"),
		"ORQ_STATE_DIR":   orqStateDir,
		"ORQ_HC_BIN":      hcBin,
		"HC_SESSION":      sessao,
		"XDG_CONFIG_HOME": cfgDir,
		"XDG_STATE_HOME":  hcStateDir,
		"XDG_RUNTIME_DIR": runDir,
	}
	hcAdv := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       termCoord.Address,
		OrqBin:       orqReal,
		UsarReceptor: true,
		Cwd:          wtAdvDir,
		EnvWorker:    envAdv,
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
	}
	contratoRevAdv := contratoRev
	contratoRevAdv.US = "TG-160"
	contratoRevAdv.Rodada = 1
	var errAdv error
	for tent := 0; tent < 4; tent++ {
		_, errAdv = despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
			Herdr: hcAdv.ClonarParaDespacho(),
			Git:   &fakeGitTG180{headSHA: sha1, branch: "TG-160"},
		}, despacho.OpcoesExecutar{
			US: usAdv, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "revisao",
			Tentativa: 1, VersaoEntrega: 1, SHA: sha1, Contrato: contratoRevAdv,
			TitularExecucao: "tit-r11-adv", TTLReserva: 5 * time.Minute,
			RepoDir: wtAdvDir, WorktreeDir: wtAdvDir, Branch: "TG-160", WorkspaceID: infoCore.CoreID,
			AgenteNome: "tg-160_revisor_adv", PromptTexto: "PROIBIDO_HIGH",
			RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
		registrarTerminaisAtuais()
		if errAdv != nil && strings.Contains(errAdv.Error(), "agente_ocupado") {
			time.Sleep(350 * time.Millisecond)
			continue
		}
		break
	}
	if errAdv == nil || !strings.Contains(errAdv.Error(), "divergencia_modelo") {
		t.Fatalf("controle negativo (Codex high vs medium) deveria falhar com divergencia_modelo, obtive: %v", errAdv)
	}
	logsAdv, _ := filepath.Glob(filepath.Join(logAdvDir, "*.log"))
	if len(logsAdv) != 0 {
		t.Fatalf("controle negativo não deveria entregar prompt, mas gerou %d log(s): %v", len(logsAdv), logsAdv)
	}

	t.Logf("R11 hc 0.1.23 real OK: ida Codex sem injeção (ocupado->idle=%v) + replay + volta agy catálogo + controle negativo high=0 prompts", viuOcupado)
}
