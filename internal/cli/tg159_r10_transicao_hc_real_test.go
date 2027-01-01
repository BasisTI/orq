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

type seletorR10 struct {
	porPapel map[string]central.ContratoDespacho
}

func (s *seletorR10) Selecionar(_ context.Context, p despacho.PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	c, ok := s.porPapel[p.Papel]
	if !ok {
		return central.ContratoDespacho{}, nil, fmt.Errorf("seletor sem papel %q", p.Papel)
	}
	c.Rodada = p.Rodada
	if p.SHA != "" {
		c.SHA = p.SHA
	}
	return c, []byte(`{"status":"selecionado"}`), nil
}

type validadorRelR10 struct {
	porCaminho map[string]despacho.RelatorioValidado
}

func (v *validadorRelR10) Validar(_ context.Context, arquivo, _, _, _ string, _ int, _ int64) (despacho.RelatorioValidado, error) {
	r, ok := v.porCaminho[arquivo]
	if !ok {
		return despacho.RelatorioValidado{}, fmt.Errorf("relatório não encontrado: %s", arquivo)
	}
	return r, nil
}

type forjaR10 struct {
	sha string
}

func (f *forjaR10) ConsultarPR(_ context.Context, prURL string) (despacho.EstadoPRForja, error) {
	return despacho.EstadoPRForja{PRURL: prURL, HeadSHA: f.sha, Estado: "open", Draft: true, CIVerde: true, CISHA: f.sha, ObservadoEm: time.Now().UTC().Format(time.RFC3339)}, nil
}

func (f *forjaR10) TirarDraft(_ context.Context, _, _ string) error { return nil }

// TestTG159_R10_TransicaoIdaVoltaEReplayComAntecessoresVivosHCReal comprova em hc 0.1.23 real
// com binário `orq` real (`orq runtime receptor`), Central e PostgreSQL isolados (C6 R10):
//   - Executor R1 (tg-159_executor) -> Revisão R1 (tg-159_revisor) -> Correção R2 (tg-159_executor)
//     -> Revisão R2 (tg-159_revisor) reutilizando o MESMO *ExecHerdrCore e mantendo TODOS os
//     antecessores vivos em `done` (sem matar produtores).
//   - Cada tentativa recebe `orq.tentativa_id`, `orq.receptor_id` e âncora durável próprios e
//     distintos; 1 lançamento e 1 linha entregue no destino por tentativa; replay idempotente
//     com 0 novos lançamentos e 0 duplicações.
func TestTG159_R10_TransicaoIdaVoltaEReplayComAntecessoresVivosHCReal(t *testing.T) {
	if testing.Short() {
		t.Skip("pulado com -short")
	}
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skipf("hc ausente no ambiente: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	orqReal := filepath.Join(t.TempDir(), "orq-r10-real")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", orqReal, "../../cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("compilar orq real: %v (%s)", err, string(out))
	}

	sockRoot, err := os.MkdirTemp("/tmp", "r10-")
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
	for _, d := range []string{cfgDir, hcStateDir, runDir, orqStateDir, trabDir, tmpLimpeza, wtDir, binDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Scripts controlados de protocolo (agy e codex) emitindo OSC 7501 idle -> working -> done
	// e gravando cada prompt recebido em arquivo indexado por PID, permanecendo vivos em done.
	logDir := filepath.Join(root, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	scriptAgente := fmt.Sprintf(`#!/bin/sh
LOG=%q/$$.log
printf '\033]7501;state=idle\007'
while IFS= read -r line; do
  printf '\033]7501;state=working\007'
  printf '%%s\n' "$line" >> "$LOG"
  printf 'CONSUMIDO\n'
  sleep 0.1
  printf '\033]7501;state=done\007'
done
`, logDir)
	for _, nome := range []string{"agy", "codex"} {
		if err := os.WriteFile(filepath.Join(binDir, nome), []byte(scriptAgente), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sessao := fmt.Sprintf("r10-%d", time.Now().UnixNano()%1_000_000_000)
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

	// Coordenador real no hc
	termCoord, err := hcReal.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{orqReal, "runtime", "receptor", "--instancia", "r10coord", "--dir-estado", orqStateDir, "--", "/bin/sh", "-c", "sleep 120"},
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
	ok(t, envCLI, "coord", "registrar", "coord-r10",
		"--modelo", "claude-opus-4-6",
		"--runtime", central.RuntimeHerdrCore,
		"--canal", sessao,
		"--pane", termCoord.Address,
		"--core-id", infoCore.CoreID,
		"--receptor", "r10coord",
	)
	ok(t, envCLI, "onda", "criar", "Onda R10", "--nome", "onda-r10", "--us", "orq/159", "--coord", "coord-r10")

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
	sha2 := strings.Repeat("2", 40)
	prURL := "https://github.com/BasisTI/orq/pull/94"

	contratoExec := central.ContratoDespacho{
		VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r10",
		Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-159",
		Papel: "implementacao", Rodada: 1, SHA: sha1,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
	}
	famGemini := "gemini"
	contratoRev := central.ContratoDespacho{
		VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r10",
		Status: "selecionado", Onda: fmt.Sprintf("%d", onda.ID), Projeto: "orq", US: "TG-159",
		Papel: "revisao", Rodada: 1, SHA: sha1, ExecutorFamilia: &famGemini,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
		Escolhido:         &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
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
	// UM ÚNICO *ExecHerdrCore reutilizado em todo o ciclo (reproduzindo a D8 do supernova).
	hcAdCompartilhado := &despacho.ExecHerdrCore{
		Core:         hcReal,
		Parent:       termCoord.Address,
		OrqBin:       orqReal,
		UsarReceptor: true,
		Cwd:          wtDir,
		EnvWorker:    envWorker,
		LabelsBase:   map[string]string{"orq.onda": fmt.Sprintf("%d", onda.ID)},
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
			time.Sleep(80 * time.Millisecond)
		}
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
	executarAteEnviar := func(fn func() (despacho.ResultadoExecucao, error)) despacho.ResultadoExecucao {
		t.Helper()
		res, err := fn()
		registrarTerminaisAtuais()
		if err != nil && strings.Contains(err.Error(), "agente_ocupado") {
			// Aguarda worker recém-lançado emitir OSC 7501 idle e retoma.
			time.Sleep(350 * time.Millisecond)
			res, err = fn()
			registrarTerminaisAtuais()
		}
		if err != nil || !res.PromptEnviado {
			t.Fatalf("despacho falhou: res=%+v err=%v", res, err)
		}
		return res
	}
	transicionarAteConcluir := func(fn func() (despacho.ResultadoTransicaoLocal, error)) despacho.ResultadoTransicaoLocal {
		t.Helper()
		res, err := fn()
		registrarTerminaisAtuais()
		if err != nil && strings.Contains(err.Error(), "agente_ocupado") {
			time.Sleep(350 * time.Millisecond)
			res, err = fn()
			registrarTerminaisAtuais()
		}
		if err != nil {
			t.Fatalf("transição falhou: res=%+v err=%v", res, err)
		}
		if res.EstadoFinal != central.TransicaoConcluida || res.Sucessor == nil || !res.Sucessor.PromptEnviado {
			t.Fatalf("transição não concluiu com envio do sucessor: estado=%s motivo=%q sucessor=%+v", res.EstadoFinal, res.Motivo, res.Sucessor)
		}
		return res
	}

	// 1. Executor R1 (nome padrão tg-159_executor) -> conclui em done e PERMANECE VIVO.
	resExec1 := executarAteEnviar(func() (despacho.ResultadoExecucao, error) {
		return despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
			Herdr: hcAdCompartilhado.ClonarParaDespacho(),
			Git:   &fakeGitTG180{headSHA: sha1, branch: "TG-159"},
		}, despacho.OpcoesExecutar{
			US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao",
			Tentativa: 1, VersaoEntrega: 1, SHA: sha1, Contrato: contratoExec,
			TitularExecucao: "tit-r10-exec1", TTLReserva: 5 * time.Minute,
			RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
			AgenteNome: "tg-159_executor", PromptTexto: "EXEC_R1",
			ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
			RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
	})
	termExec1 := aguardarStatus(resExec1.PaneID, "done")

	// Prepara relatórios válidos.
	relExec1 := filepath.Join(root, "rel-exec1.md")
	relRev1 := filepath.Join(root, "rel-rev1.md")
	relExec2 := filepath.Join(root, "rel-exec2.md")
	for _, p := range []string{relExec1, relRev1, relExec2} {
		_ = os.WriteFile(p, []byte("ok\n"), 0o600)
	}
	agoraObs := time.Now().UTC().Format(time.RFC3339)
	achDev := &central.AchadosRevisao{Serio: 1}
	valRel := &validadorRelR10{porCaminho: map[string]despacho.RelatorioValidado{
		relExec1: {Valido: true, Arquivo: relExec1, Rodada: 1, HashSHA256: "h-exec1", ObservadoEm: agoraObs, Veredito: "entregue", PRURL: prURL, SHA: sha1, VersaoEntrega: 1},
		relRev1:  {Valido: true, Arquivo: relRev1, Rodada: 1, HashSHA256: "h-rev1", ObservadoEm: agoraObs, Veredito: "devolvida", PRURL: prURL, SHA: sha1, VersaoEntrega: 1, Achados: achDev, CausaRetorno: "codigo"},
		relExec2: {Valido: true, Arquivo: relExec2, Rodada: 2, HashSHA256: "h-exec2", ObservadoEm: agoraObs, Veredito: "entregue", PRURL: prURL, SHA: sha2, VersaoEntrega: 2},
	}}
	seletor := &seletorR10{porPapel: map[string]central.ContratoDespacho{
		"revisao":       contratoRev,
		"implementacao": contratoExec,
	}}
	forja := &forjaR10{sha: sha1}
	gitFake := &fakeGitTG180{headSHA: sha1, branch: "TG-159"}
	adTrans := despacho.Adaptadores{
		Herdr:     hcAdCompartilhado,
		Git:       gitFake,
		Forja:     forja,
		Seletor:   seletor,
		Validador: valRel,
	}

	// 2. Ida R1 (implementacao -> revisao) com Executor R1 VIVO em done e MESMO hcAdCompartilhado!
	trIda1 := transicionarAteConcluir(func() (despacho.ResultadoTransicaoLocal, error) {
		return despacho.ExecutarTransicao(ctx, st, &coord, adTrans, despacho.OpcoesTransicao{
			US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "implementacao", Rodada: 1,
			PRURL: prURL, SHA: sha1, VersaoEntrega: 1,
			ReservaProdutoraID: resExec1.Execucao.ReservaID, ReservaProdutoraGeracao: resExec1.Execucao.ReservaGeracao,
			AgenteProdutor: "tg-159_executor", PaneProdutor: resExec1.PaneID,
			RelatorioArquivo: relExec1, TitularExecucao: "tit-r10-tr1", TTLReserva: 5 * time.Minute,
			RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
			PromptSucessorTexto: "REV_R1", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium",
			RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
	})
	termRev1 := aguardarStatus(trIda1.Sucessor.PaneID, "done")
	if !trIda1.ReservaLiberada {
		t.Fatal("reserva produtora R1 deveria ter sido liberada")
	}

	// Replay idempotente da transição R1 -> 0 novos lançamentos, mesmo sucessor!
	trIda1Replay, err := despacho.ExecutarTransicao(ctx, st, &coord, adTrans, despacho.OpcoesTransicao{
		US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "implementacao", Rodada: 1,
		PRURL: prURL, SHA: sha1, VersaoEntrega: 1,
		ReservaProdutoraID: resExec1.Execucao.ReservaID, ReservaProdutoraGeracao: resExec1.Execucao.ReservaGeracao,
		AgenteProdutor: "tg-159_executor", PaneProdutor: resExec1.PaneID,
		RelatorioArquivo: relExec1, TitularExecucao: "tit-r10-tr1", TTLReserva: 5 * time.Minute,
		RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
		PromptSucessorTexto: "REV_R1", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium",
		RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
	})
	if err != nil || !trIda1Replay.Reaproveitada || trIda1Replay.EstadoFinal != central.TransicaoConcluida {
		t.Fatalf("replay ida R1 falhou: %+v err=%v", trIda1Replay, err)
	}

	// 3. Volta R1 -> R2 (revisao devolvida -> implementacao R2) com Executor R1 E Revisor R1 VIVOS em done!
	trVolta := transicionarAteConcluir(func() (despacho.ResultadoTransicaoLocal, error) {
		return despacho.ExecutarTransicao(ctx, st, &coord, adTrans, despacho.OpcoesTransicao{
			US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "revisao", Rodada: 1,
			PRURL: prURL, SHA: sha1, VersaoEntrega: 1,
			ReservaProdutoraID: trIda1.Sucessor.Execucao.ReservaID, ReservaProdutoraGeracao: trIda1.Sucessor.Execucao.ReservaGeracao,
			AgenteProdutor: "tg-159_revisor", PaneProdutor: trIda1.Sucessor.PaneID,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			RelatorioArquivo: relRev1, TitularExecucao: "tit-r10-tr2", TTLReserva: 5 * time.Minute,
			RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
			ModoAutonomo: true, ConfigOrquestrador: "orq.yaml",
			PromptSucessorTexto: "EXEC_R2", ModeloObservadoSucessor: "gemini-4-neon-medium", EsforcoObservadoSucessor: "medium",
			RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
	})
	termExec2 := aguardarStatus(trVolta.Sucessor.PaneID, "done")

	// 4. Ida R2 (implementacao R2 -> revisao R2) com Executor R1, Revisor R1 e Executor R2 TODOS VIVOS em done!
	forja.sha = sha2
	gitFake.headSHA = sha2
	contratoRev.SHA = sha2
	seletor.porPapel["revisao"] = contratoRev
	trIda2 := transicionarAteConcluir(func() (despacho.ResultadoTransicaoLocal, error) {
		return despacho.ExecutarTransicao(ctx, st, &coord, adTrans, despacho.OpcoesTransicao{
			US: usRef, OndaID: onda.ID, OndaNome: onda.Nome, OrigemEtapa: "implementacao", Rodada: 2,
			PRURL: prURL, SHA: sha2, VersaoEntrega: 2,
			ReservaProdutoraID: trVolta.Sucessor.Execucao.ReservaID, ReservaProdutoraGeracao: trVolta.Sucessor.Execucao.ReservaGeracao,
			AgenteProdutor: "tg-159_executor", PaneProdutor: trVolta.Sucessor.PaneID,
			RelatorioArquivo: relExec2, TitularExecucao: "tit-r10-tr3", TTLReserva: 5 * time.Minute,
			RepoDir: wtDir, WorktreeDir: wtDir, Branch: "TG-159", WorkspaceID: infoCore.CoreID,
			PromptSucessorTexto: "REV_R2", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium",
			RaizesLimpeza: limpeza.Raizes{Trabalho: trabDir, Tmp: tmpLimpeza},
		})
	})
	termRev2 := aguardarStatus(trIda2.Sucessor.PaneID, "done")

	// 5. Verificações estritas: 4 terminais vivos, 4 receptores distintos, 4 tentativas distintas, 4 logs com 1 linha cada!
	todos := []runtime.TerminalInfo{termExec1, termRev1, termExec2, termRev2}
	recsVistos := map[string]bool{}
	tentsVistas := map[string]bool{}
	panesVistos := map[string]bool{}
	for _, tm := range todos {
		cur, gerr := hcReal.ObterTerminal(ctx, tm.Address)
		if gerr != nil || cur.State != "live" || cur.Status != "done" {
			t.Fatalf("antecessor/sucessor %s não permaneceu vivo em done: %+v err=%v", tm.Address, cur, gerr)
		}
		recID := strings.TrimSpace(cur.Labels["orq.receptor_id"])
		tentID := strings.TrimSpace(cur.Labels["orq.tentativa_id"])
		if recID == "" || tentID == "" {
			t.Fatalf("terminal %s sem labels obrigatórias: %+v", cur.Address, cur.Labels)
		}
		if recsVistos[recID] {
			t.Fatalf("colisão de orq.receptor_id %q entre terminais!", recID)
		}
		if tentsVistas[tentID] {
			t.Fatalf("colisão de orq.tentativa_id %q entre terminais!", tentID)
		}
		if panesVistos[cur.Address] {
			t.Fatalf("colisão de address %q entre tentativas!", cur.Address)
		}
		recsVistos[recID] = true
		tentsVistas[tentID] = true
		panesVistos[cur.Address] = true

		reg, rerr := runtime.LerRegistroTentativa(orqStateDir, tentID)
		if rerr != nil || reg.InstanciaReceptorID != recID || reg.PaneID != cur.Address {
			t.Fatalf("âncora durável inválida para %s: reg=%+v err=%v", tentID, reg, rerr)
		}
	}

	// Confere exatamente 4 arquivos de log de destino (1 por processo) e exatamente 1 linha em cada!
	ents, err := os.ReadDir(logDir)
	if err != nil || len(ents) != 4 {
		t.Fatalf("esperava 4 arquivos de log de destino (1 por tentativa), obteve %d (err=%v)", len(ents), err)
	}
	for _, ent := range ents {
		b, err := os.ReadFile(filepath.Join(logDir, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		linhas := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(linhas) != 1 {
			t.Fatalf("destino %s recebeu %d linhas (esperava 1): %q", ent.Name(), len(linhas), string(b))
		}
	}
	t.Logf("R10 ida/volta/replay OK em hc 0.1.23 real: 4 terminais vivos em done (%s, %s, %s, %s), 4 receptores distintos, 1 prompt por destino",
		termExec1.Address, termRev1.Address, termExec2.Address, termRev2.Address)
}
