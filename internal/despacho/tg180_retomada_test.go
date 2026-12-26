package despacho_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/runtime"
)

// Valida que Snapshot não infere harness por TERM_PROGRAM (Identity), usa orq.harness,
// não confunde homônimo de outra tentativa na sonda do receptor e não relaxa OciosoComprovado
// quando OSC 7501 não foi reportado (US #180 / contrato item 4).
func TestTG180_RetomadaHarnessTermProgramHomonimoEOciosidade(t *testing.T) {
	ctx := context.Background()
	c := novoCenarioR4Desktop(t, "tg-148_executor")

	// 1. Terminal vivo com Identity="ghostty" (TERM_PROGRAM real), Foreground objeto e orq.harness="codex".
	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t1", State: "live", Identity: "ghostty",
		Foreground: "codex", ForegroundObj: true,
		ForegroundArgv: []string{"codex", "--secret=SEGREDO_180"}, ForegroundCwd: "/priv/fg",
		Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
		Tela: "model: gpt-6.3-astra",
		Labels: map[string]string{
			"orq.agente":       "tg-148_executor",
			"orq.harness":      "codex",
			"orq.tentativa_id": "desp:orq/148:implementacao:r1:t1",
			"orq.receptor_id":  c.instID,
			"orq.core_id":      "core-r4",
		},
	})
	ad := &despacho.ExecHerdrCore{
		Core: c.hc,
		LabelsBase: map[string]string{
			"orq.tentativa_id": "desp:orq/148:implementacao:r1:t1",
		},
	}
	snap, err := ad.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot com foreground objeto e TERM_PROGRAM: %v", err)
	}
	if len(snap.Agents) != 1 || snap.Agents[0].Kind != "codex" {
		t.Fatalf("Kind deveria vir de orq.harness ('codex'), nunca de TERM_PROGRAM ('ghostty'): %+v", snap.Agents)
	}

	// 2. Homônimo de OUTRA tentativa com receptor vivo próprio NÃO pode ser adotado pela tentativa esperada!
	instOutro := runtime.GerarInstanciaID()
	rcpOutro := &runtime.Receptor{
		InstanciaID: instOutro, TentativaID: "tent-outra-999", DirEstado: c.dirEstado, Sink: &sinkR4B3{},
	}
	if err := rcpOutro.Iniciar(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rcpOutro.Fechar() })

	srvHom := hcfalso.Novo("core-hom-180")
	srvHom.AdicionarTerminal(hcfalso.Terminal{
		Address: "t9", State: "live", Identity: "ghostty", Reported: true, StatusState: "idle",
		Labels: map[string]string{
			"orq.agente":       "tg-148_executor",
			"orq.harness":      "codex",
			"orq.tentativa_id": "tent-outra-999",
			"orq.receptor_id":  instOutro,
			"orq.core_id":      "core-hom-180",
		},
	})
	adHom := &despacho.ExecHerdrCore{
		Core: srvHom.Adaptador("qa", c.dirEstado),
		LabelsBase: map[string]string{
			"orq.tentativa_id": "tent-esperada-180",
		},
	}
	if _, err := adHom.EstadoAgente(ctx, "tg-148_executor"); err == nil {
		t.Fatal("EstadoAgente NÃO pode adotar terminal homônimo de outra tentativa")
	}
	if ok, _ := adHom.SuportaSessao(ctx); ok {
		t.Fatal("SuportaSessao NÃO pode adotar receptor de terminal homônimo de outra tentativa")
	}

	// 3. Sem OSC 7501 reportado (Reported=false), terminal vivo continua inconclusivo (working) mesmo com socket vivo!
	srvInconc := hcfalso.Novo("core-inc-180")
	srvInconc.AdicionarTerminal(hcfalso.Terminal{
		Address: "t2", State: "live", Reported: false, StatusState: "idle",
		Labels: map[string]string{
			"orq.agente":       "tg-148_executor",
			"orq.harness":      "codex",
			"orq.tentativa_id": "tent-inc-180",
			"orq.receptor_id":  c.instID,
			"orq.core_id":      "core-inc-180",
		},
	})
	adInc := &despacho.ExecHerdrCore{Core: srvInconc.Adaptador("qa", c.dirEstado)}
	estInc, err := adInc.EstadoAgente(ctx, "tg-148_executor")
	if err != nil {
		t.Fatalf("EstadoAgente inconclusivo: %v", err)
	}
	if estInc.Estado != "working" {
		t.Fatalf("sem OSC 7501 reportado, estado deve permanecer inconclusivo ('working'), veio %q", estInc.Estado)
	}
}

// Testa resposta perdida de terminal.run para 0, 1 (vivo ou spawn_pending) e múltiplos candidatos,
// retendo em caso incerto sem relançar, e reconciliando 1 candidato válido em novo processo (US #180).
func TestTG180_RespostaPerdidaRunCandidatosERetomadaNovoProcesso(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "rcp-tg180-cand-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	// Caso A: 0 candidatos após perda de resposta -> erro retendo reserva, sem novo lançamento.
	srv0 := hcfalso.Novo("core-cand-0")
	srv0.ErroAntesDeCriarRun = true
	ad0 := &despacho.ExecHerdrCore{
		Core:       srv0.Adaptador("qa", dir),
		LabelsBase: map[string]string{"orq.tentativa_id": "tent-cand-0"},
	}
	if _, err := ad0.StartAgente(ctx, "codex", "tg-180_executor", "", nil); err == nil || !strings.Contains(err.Error(), "lista vazia") {
		t.Fatalf("esperado erro de lista vazia (reserva retida), veio: %v", err)
	}

	// Caso B: 1 candidato em spawn_pending após perda de resposta -> retém sem concluir.
	srvSP := hcfalso.Novo("core-cand-sp")
	srvSP.PerderRespostaRun = true
	srvSP.SpawnPendingNoRun = true
	adSP := &despacho.ExecHerdrCore{
		Core:       srvSP.Adaptador("qa", dir),
		LabelsBase: map[string]string{"orq.tentativa_id": "tent-cand-sp"},
	}
	if _, err := adSP.StartAgente(ctx, "codex", "tg-180_executor", "", nil); err == nil || !strings.Contains(err.Error(), "spawn_pending") {
		t.Fatalf("esperado erro de spawn_pending (reserva retida), veio: %v", err)
	}

	// Caso C: múltiplos candidatos após perda de resposta -> retém sem escolher.
	srvM := hcfalso.Novo("core-cand-m")
	srvM.PerderRespostaRun = true
	srvM.AdicionarTerminal(hcfalso.Terminal{
		Address: "t99", State: "live", Labels: map[string]string{"orq.tentativa_id": "tent-cand-m"},
	})
	adM := &despacho.ExecHerdrCore{
		Core:       srvM.Adaptador("qa", dir),
		LabelsBase: map[string]string{"orq.tentativa_id": "tent-cand-m"},
	}
	if _, err := adM.StartAgente(ctx, "codex", "tg-180_executor", "", nil); err == nil || !strings.Contains(err.Error(), "múltiplos candidatos") {
		t.Fatalf("esperado erro de múltiplos candidatos (reserva retida), veio: %v", err)
	}

	// Caso D: harness divergente na retomada em novo processo bloqueia sem enviar.
	c := novoCenarioR4Desktop(t, "tg-148_executor")
	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t1", State: "live", Identity: "ghostty", Cwd: c.opts.WorktreeDir,
		Reported: true, StatusState: "idle", Tela: "model: claude-opus-4-6",
		Labels: map[string]string{
			"orq.agente":       "tg-148_executor",
			"orq.harness":      "claude", // diverge do contrato "codex"
			"orq.tentativa_id": "desp-1-r1-t1",
			"orq.receptor_id":  c.instID,
			"orq.core_id":      "core-r4",
		},
	})
	// Adaptador inicializado como na CLI: SEM pré-carregar orq.tentativa_id no teste.
	adNovo := &despacho.ExecHerdrCore{
		Core: c.hc, Cwd: c.opts.WorktreeDir,
	}
	_, errExec := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adNovo), c.opts)
	if output.AsError(errExec).Code != "harness_divergente" {
		t.Fatalf("esperado harness_divergente na retomada, veio: %v", errExec)
	}
	if c.sink.total() != 0 {
		t.Fatalf("não deveria ter enviado prompt com harness divergente: total=%d", c.sink.total())
	}
}

// Regressão direta do Achado Bloqueante R1 (identidade_destino):
// - 2 terminais/receptores vivos (t1 e t2) com mesma tentativa -> retém em 8/8 repetições (0 consumos, sem gravar pane/sessão);
// - 1 homônimo de tentativa anterior (desp-99-r1-t1) -> recusa ANTES de gravar sessão/pane na Central;
// - 1 candidato sem orq.harness (Kind vazio) -> recusa (0 consumos);
// - 1 candidato com keep=true -> recusa (0 consumos);
// - 1 candidato único válido (antes de persistir pane) em novo processo -> reconcilia e consome 1 vez.
func TestTG180_R2_IdentidadeDestinoRetomadaBloqueante(t *testing.T) {
	// 1. Dois candidatos vivos (t1 e t2) com dois receptores distintos: 8/8 repetições devem reter sem escolher.
	for i := 0; i < 8; i++ {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		inst2 := runtime.GerarInstanciaID()
		sink2 := &sinkR4B3{}
		rcp2 := &runtime.Receptor{InstanciaID: inst2, DirEstado: c.dirEstado, Sink: sink2}
		if err := rcp2.Iniciar(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rcp2.Fechar() })

		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-1-r1-t1", "orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t2", State: "live", Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-1-r1-t1", "orq.receptor_id": inst2, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if output.AsError(err).Code != "candidatos_multiplos" {
			t.Fatalf("rep %d: esperado candidatos_multiplos, veio: %v", i, err)
		}
		if c.sink.total() != 0 || sink2.total() != 0 {
			t.Fatalf("rep %d: nenhum receptor deveria receber prompt: s1=%d s2=%d", i, c.sink.total(), sink2.total())
		}
		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) == 1 && (ds[0].PaneID != nil || ds[0].SessaoID != nil) {
			t.Fatalf("rep %d: pane/sessão não podem ser persistidos em ambiguidade: pane=%v sessao=%v", i, ds[0].PaneID, ds[0].SessaoID)
		}
	}

	// 2. Homônimo único de tentativa anterior (desp-99-r1-t1) -> recusa ANTES de persistir sessão alheia.
	{
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-99-r1-t1", "orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if output.AsError(err).Code != "sessao_alterada" {
			t.Fatalf("esperado sessao_alterada para homônimo de outra tentativa, veio: %v", err)
		}
		if c.sink.total() != 0 {
			t.Fatalf("homônimo de outra tentativa não pode consumir prompt: %d", c.sink.total())
		}
		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) == 1 && (ds[0].PaneID != nil || ds[0].SessaoID != nil) {
			t.Fatalf("sessão/pane alheios não podem ficar gravados na Central: pane=%v sessao=%v", ds[0].PaneID, ds[0].SessaoID)
		}
	}

	// 3. Candidato sem orq.harness (Kind vazio) -> recusa sem consumir.
	{
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.tentativa_id": "desp-1-r1-t1",
				"orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if output.AsError(err).Code != "harness_divergente" || c.sink.total() != 0 {
			t.Fatalf("candidato sem orq.harness deveria falhar com harness_divergente e 0 consumos: err=%v consumos=%d", err, c.sink.total())
		}
	}

	// 4. Candidato com keep=true -> recusa sem consumir.
	{
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: true, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-1-r1-t1", "orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if output.AsError(err).Code != "destino_invalido" || c.sink.total() != 0 {
			t.Fatalf("candidato com keep=true deveria falhar com destino_invalido e 0 consumos: err=%v consumos=%d", err, c.sink.total())
		}
	}

	// 5. Retomada de 1 candidato único válido antes de persistir pane em novo processo (como na CLI):
	// reconcilia, grava pane/sessão e consome exatamente 1 vez.
	{
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-1-r1-t1", "orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if err != nil || !res.PromptEnviado || res.PaneID != "t1" || c.sink.total() != 1 {
			t.Fatalf("retomada de candidato único válido falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
	}
}
