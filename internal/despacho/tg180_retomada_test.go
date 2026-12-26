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
			"orq.onda":         "1",
			"orq.us":           "orq/148",
			"orq.papel":        "implementacao",
			"orq.rodada":       "1",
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

func labelsMissaoValidasR3(instID string) map[string]string {
	return map[string]string{
		"orq.agente":       "tg-148_executor",
		"orq.harness":      "codex",
		"orq.tentativa_id": "desp-1-r1-t1",
		"orq.onda":         "1",
		"orq.us":           "orq/148",
		"orq.papel":        "implementacao",
		"orq.rodada":       "1",
		"orq.receptor_id":  instID,
		"orq.core_id":      "core-r4",
	}
}

// Matriz completa de regressões da classe identidade_destino (R1 + R2 + R3):
// cobre candidatos únicos válidos (sem e com vínculo prévio), ausentes, incompletos,
// duplicados (8/8), nomes divergentes e alias de exibição, missões conflitantes (sem e com
// vínculo prévio), alteração entre snapshot e envio, resposta perdida com candidato contraditório
// e regressões R1 (homônimo anterior, harness ausente/divergente, keep=true).
func TestTG180_R3_MatrizIdentidadeDestino(t *testing.T) {
	// 1. Candidato único válido SEM vínculo prévio -> envio real (1 consumo).
	t.Run("candidato_unico_valido_sem_vinculo", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(c.instID),
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if err != nil || !res.PromptEnviado || res.PaneID != "t1" || c.sink.total() != 1 {
			t.Fatalf("candidato único válido falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
	})

	// 2. Candidato único válido COM vínculo prévio (1o despacho para em agente_ocupado, 2o retoma com pane vinculado).
	t.Run("candidato_unico_valido_com_vinculo_previo", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "working",
			Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(c.instID),
		})
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad1), c.opts); output.AsError(err).Code != "agente_ocupado" {
			t.Fatalf("1o despacho deveria falhar com agente_ocupado, veio: %v", err)
		}
		// Fica idle e retoma em novo adaptador.
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(c.instID),
		})
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.PromptEnviado || res.PaneID != "t1" || c.sink.total() != 1 {
			t.Fatalf("retomada com vínculo prévio falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
	})

	// 3. Duplicados (2 terminais/receptores vivos t1 e t2): 8/8 repetições retêm sem escolher nem persistir.
	t.Run("duplicados_8_repeticoes", func(t *testing.T) {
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
				Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(c.instID),
			})
			c.srv.AdicionarTerminal(hcfalso.Terminal{
				Address: "t2", State: "live", Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
				Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(inst2),
			})
			ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
			if output.AsError(err).Code != "candidatos_multiplos" {
				t.Fatalf("rep %d: esperado candidatos_multiplos, veio: %v", i, err)
			}
			if c.sink.total() != 0 || sink2.total() != 0 {
				t.Fatalf("rep %d: 0 consumos esperados, houve s1=%d s2=%d", i, c.sink.total(), sink2.total())
			}
			ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if len(ds) == 1 && (ds[0].PaneID != nil || ds[0].SessaoID != nil) {
				t.Fatalf("rep %d: pane/sessão não podem ser persistidos em ambiguidade", i)
			}
		}
	})

	// 4. Variantes adversas sem vínculo prévio (nomes divergentes, alias de exibição, labels
	// incompletas, missões conflitantes, homônimo anterior, harness ausente/divergente, keep=true).
	type casoAdverso struct {
		nome    string
		codEsp  string
		display string
		keep    bool
		mutar   func(lbl map[string]string)
	}
	casos := []casoAdverso{
		{
			nome: "outro_nome_sem_alias", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { lbl["orq.agente"] = "tg-999_executor" },
		},
		{
			nome: "outro_nome_com_alias_exibicao", codEsp: "destino_invalido", display: "tg-148_executor",
			mutar: func(lbl map[string]string) { lbl["orq.agente"] = "tg-999_executor" },
		},
		{
			nome: "alias_exibicao_sem_tentativa_igual", codEsp: "destino_invalido", display: "tg-148_executor",
			mutar: func(lbl map[string]string) {
				lbl["orq.agente"] = "tg-999_executor"
				lbl["orq.tentativa_id"] = "desp-88-r1-t1"
			},
		},
		{
			nome: "missao_us_conflitante", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { lbl["orq.us"] = "orq/999" },
		},
		{
			nome: "missao_onda_conflitante", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { lbl["orq.onda"] = "77" },
		},
		{
			nome: "missao_papel_conflitante", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { lbl["orq.papel"] = "revisao" },
		},
		{
			nome: "missao_rodada_conflitante", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { lbl["orq.rodada"] = "9" },
		},
		{
			nome: "label_incompleta_sem_us", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { delete(lbl, "orq.us") },
		},
		{
			nome: "label_incompleta_sem_core_id", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { delete(lbl, "orq.core_id") },
		},
		{
			nome: "label_incompleta_sem_receptor", codEsp: "destino_invalido",
			mutar: func(lbl map[string]string) { delete(lbl, "orq.receptor_id") },
		},
		{
			nome: "homonimo_tentativa_anterior", codEsp: "sessao_alterada",
			mutar: func(lbl map[string]string) { lbl["orq.tentativa_id"] = "desp-99-r1-t1" },
		},
		{
			nome: "harness_ausente", codEsp: "harness_divergente",
			mutar: func(lbl map[string]string) { delete(lbl, "orq.harness") },
		},
		{
			nome: "keep_true", codEsp: "destino_invalido", keep: true,
			mutar: func(lbl map[string]string) {},
		},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			c := novoCenarioR4Desktop(t, "tg-148_executor")
			lbl := labelsMissaoValidasR3(c.instID)
			tc.mutar(lbl)
			c.srv.AdicionarTerminal(hcfalso.Terminal{
				Address: "t1", Name: tc.display, State: "live", Keep: tc.keep,
				Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
				Tela: "model: gpt-6.3-astra", Labels: lbl,
			})
			ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
			if output.AsError(err).Code != tc.codEsp {
				t.Fatalf("%s: esperado %q, veio: %v", tc.nome, tc.codEsp, err)
			}
			if c.sink.total() != 0 {
				t.Fatalf("%s: esperado 0 consumos, houve %d", tc.nome, c.sink.total())
			}
			ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if len(ds) == 1 && (ds[0].PaneID != nil || ds[0].SessaoID != nil) {
				t.Fatalf("%s: não pode persistir pane/sessão em divergência: pane=%v sessao=%v", tc.nome, ds[0].PaneID, ds[0].SessaoID)
			}
			// Não pode ter lançado um segundo terminal.
			if terms, _ := c.hc.ListarTerminais(c.ctx, false); len(terms) != 1 {
				t.Fatalf("%s: não pode relançar terminal em divergência: len=%d", tc.nome, len(terms))
			}
		})
	}

	// 5. Missão contraditória COM vínculo prévio (alteração de labels após 1o despacho parar em agente_ocupado).
	t.Run("missao_contraditoria_com_vinculo_previo", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.RunStatus = "working"
		c.srv.RunReported = true
		ad1 := c.adapterComReceptor()
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad1), c.opts); output.AsError(err).Code != "agente_ocupado" {
			t.Fatalf("1o despacho deveria parar em agente_ocupado, veio: %v", err)
		}
		// Altera labels de US/onda/papel no terminal t1 vinculado e muda para idle.
		lblContrad := labelsMissaoValidasR3(c.instID)
		lblContrad["orq.us"] = "orq/999"
		lblContrad["orq.onda"] = "77"
		lblContrad["orq.papel"] = "revisao"
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra", Labels: lblContrad,
		})
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err2 := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if output.AsError(err2).Code != "destino_invalido" {
			t.Fatalf("retomada com labels contraditórias deveria falhar com destino_invalido, veio: %v", err2)
		}
		if c.sink.total() != 0 {
			t.Fatalf("retomada com labels contraditórias não pode consumir prompt: %d", c.sink.total())
		}
		if terms, _ := c.hc.ListarTerminais(c.ctx, false); len(terms) != 1 {
			t.Fatalf("retomada com labels contraditórias não pode relançar terminal: len=%d", len(terms))
		}
	})

	// 6. Alteração entre Snapshot/Validação e EnviarPrompt -> revalidação ao vivo bloqueia envio.
	t.Run("alteracao_entre_snapshot_e_envio", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra", Labels: labelsMissaoValidasR3(c.instID),
		})
		ad := &despacho.ExecHerdrCore{
			Core: c.hc, Cwd: c.opts.WorktreeDir,
			Missao: &despacho.IdentidadeMissaoHC{
				TentativaID: "desp-1-r1-t1", CoreID: "core-r4", OndaID: "1",
				US: "orq/148", Papel: "implementacao", Rodada: "1",
				Agente: "tg-148_executor", Harness: "codex", WorktreeDir: c.opts.WorktreeDir,
			},
		}
		if _, err := ad.AvaliarRetomadaMissao(c.ctx); err != nil {
			t.Fatalf("AvaliarRetomadaMissao inicial: %v", err)
		}
		// Altera orq.us no core DEPOIS da avaliação e ANTES de EnviarPrompt.
		lblMut := labelsMissaoValidasR3(c.instID)
		lblMut["orq.us"] = "orq/999"
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", State: "live", Keep: false, Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Labels: lblMut,
		})
		pr, err := ad.EnviarPrompt(c.ctx, "tg-148_executor", "nao-enviar", "desp-1-r1-t1", 5000)
		if err == nil || pr.Sinal != "recusado_sessao_divergente" || c.sink.total() != 0 {
			t.Fatalf("EnviarPrompt deveria bloquear alteração pós-snapshot: pr=%+v err=%v consumos=%d", pr, err, c.sink.total())
		}
	})

	// 7. Resposta perdida em StartAgente com candidato contraditório -> retém sem adotar.
	t.Run("start_resposta_perdida_candidato_contraditorio", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.ErroAntesDeCriarRun = true
		lblContrad := labelsMissaoValidasR3(c.instID)
		lblContrad["orq.us"] = "orq/999"
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t5", State: "live", Keep: false, Labels: lblContrad,
		})
		ad := &despacho.ExecHerdrCore{
			Core:       c.hc,
			LabelsBase: map[string]string{"orq.tentativa_id": "desp-1-r1-t1"},
			Missao: &despacho.IdentidadeMissaoHC{
				TentativaID: "desp-1-r1-t1", CoreID: "core-r4", OndaID: "1",
				US: "orq/148", Papel: "implementacao", Rodada: "1",
				Agente: "tg-148_executor", Harness: "codex",
			},
		}
		if _, err := ad.StartAgente(c.ctx, "codex", "tg-148_executor", "", nil); err == nil || !strings.Contains(err.Error(), "diverge da missão") {
			t.Fatalf("StartAgente deveria recusar candidato contraditório após resposta perdida, veio: %v", err)
		}
	})
}
