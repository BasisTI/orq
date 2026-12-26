package despacho_test

import (
	"context"
	"encoding/json"
	"fmt"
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

	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t1", State: "live", Identity: "ghostty",
		Foreground: "codex", ForegroundObj: true,
		ForegroundArgv: []string{"codex", "--secret=SEGREDO_180"}, ForegroundCwd: "/priv/fg",
		Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
		Tela: "model: gpt-6.3-astra",
		Labels: map[string]string{
			"orq.agente":       "tg-148_executor",
			"orq.harness":      "codex",
			"orq.tentativa_id": "desp-1-r1-t1",
			"orq.receptor_id":  c.instID,
			"orq.core_id":      "core-r4",
		},
	})
	ad := &despacho.ExecHerdrCore{
		Core: c.hc,
		LabelsBase: map[string]string{
			"orq.tentativa_id": "desp-1-r1-t1",
		},
	}
	snap, err := ad.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot com foreground objeto e TERM_PROGRAM: %v", err)
	}
	if len(snap.Agents) != 1 || snap.Agents[0].Kind != "codex" {
		t.Fatalf("Kind deveria vir de orq.harness ('codex'), nunca de TERM_PROGRAM ('ghostty'): %+v", snap.Agents)
	}

	// Homônimo de OUTRA tentativa com receptor vivo próprio NÃO pode ser adotado pela tentativa esperada.
	instOutro := runtime.GerarInstanciaID()
	rcpOutro := &runtime.Receptor{
		InstanciaID: instOutro, Papel: runtime.PapelReceptorWorker, TentativaID: "tent-outra-999", DirEstado: c.dirEstado, Sink: &sinkR4B3{},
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

	// Sem OSC 7501 reportado (Reported=false), terminal vivo continua inconclusivo (working).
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

// Testa resposta perdida de terminal.run para 0, 1 (spawn_pending) e múltiplos candidatos,
// retendo em caso incerto sem relançar (US #180).
func TestTG180_RespostaPerdidaRunCandidatosERetomadaNovoProcesso(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "rcp-tg180-cand-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	srv0 := hcfalso.Novo("core-cand-0")
	srv0.ErroAntesDeCriarRun = true
	ad0 := &despacho.ExecHerdrCore{
		Core:       srv0.Adaptador("qa", dir),
		LabelsBase: map[string]string{"orq.tentativa_id": "tent-cand-0"},
	}
	if _, err := ad0.StartAgente(ctx, "codex", "tg-180_executor", "", nil); err == nil || !strings.Contains(err.Error(), "lista vazia") {
		t.Fatalf("esperado erro de lista vazia (reserva retida), veio: %v", err)
	}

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
}

// prepararLancamentoParcialP2 executa o 1o despacho em modo working (para antes do envio),
// fixando de forma real a identidade imutável na Central e a âncora durável em disco (Opção A).
func prepararLancamentoParcialP2(t *testing.T, c *cenarioR4Desktop) (tentID, paneID string, term hcfalso.Terminal) {
	t.Helper()
	c.srv.RunStatus = "working"
	c.srv.RunReported = true
	ad1 := c.adapterComReceptor()
	_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad1), c.opts)
	if output.AsError(err).Code != "agente_ocupado" {
		t.Fatalf("1o despacho deveria parar em agente_ocupado, veio: %v", err)
	}
	tm, ok := c.srv.TerminalSnapshot("t1")
	if !ok {
		t.Fatal("terminal t1 não criado no 1o despacho")
	}
	return tm.Labels["orq.tentativa_id"], tm.Address, tm
}

func definirEstadoTerminalFalso(c *cenarioR4Desktop, tm hcfalso.Terminal) {
	c.srv.AdicionarTerminal(tm)
}

// Matriz completa de regressões R1–R4 / Redesenho P2 (Opção A estrita):
// cobre âncora durável obrigatória, troca para receptor do coordenador ou outro worker,
// divergência física com labels idênticas, duas Centrais com IDs iguais, queda antes de
// completar registro, reconciliação de entrega_incerta via recibo sem reenvio, histórico
// finished de outra tentativa e toda a matriz R1–R3 (duplicados 8/8, nomes/alias, labels
// contraditórias, keep=true, harness ausente/divergente, mutação pós-snapshot).
func TestTG180_R4_MatrizCompletaP2IdentidadeEHistorico(t *testing.T) {
	// 1. Retomada válida com âncora durável (após 1o despacho parar em agente_ocupado) -> 1 consumo.
	t.Run("retomada_valida_com_ancora_duravel", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		tm.StatusState = "idle"
		definirEstadoTerminalFalso(c, tm)

		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.PromptEnviado || res.PaneID != "t1" || c.sink.total() != 1 {
			t.Fatalf("retomada válida falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
	})

	// 2. Opção A estrita (contrato P2): terminal vivo com labels perfeitas mas SEM registro durável
	// em disco -> recusado sem exceção (0 consumos, sem persistir pane/sessão).
	t.Run("sem_registro_duravel_recusado_opcao_a", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.receptor.ConfigurarIdentidadeTeste("desp-sem-ancora", "core-r4", "t1", 10001, 1700000)
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t1", PID: 10001, CreatedMs: 1700000, State: "live", Keep: false,
			Cwd: c.opts.WorktreeDir, Reported: true, StatusState: "idle",
			Tela: "model: gpt-6.3-astra",
			Labels: map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": "desp-sem-ancora", "orq.onda": "1",
				"orq.us": "orq/148", "orq.papel": "implementacao", "orq.rodada": "1",
				"orq.receptor_id": c.instID, "orq.core_id": "core-r4",
			},
		})
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if err == nil || c.sink.total() != 0 {
			t.Fatalf("sem registro durável deveria recusar com 0 consumos: err=%v consumos=%d", err, c.sink.total())
		}
		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) == 1 && (ds[0].PaneID != nil || ds[0].SessaoID != nil) {
			t.Fatalf("sem registro durável não pode persistir pane/sessão: pane=%v sessao=%v", ds[0].PaneID, ds[0].SessaoID)
		}
	})

	// 3. Reprodução R3 (bloqueante): trocar orq.receptor_id de t1 para o receptor vivo do COORDENADOR ->
	// recusado antes do envio, 0 consumos no coordenador e 0 no worker!
	t.Run("troca_receptor_para_coordenador_recusada", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		sinkCoord := &sinkR4B3{}
		instCoord := runtime.GerarInstanciaID()
		rcpCoord := &runtime.Receptor{
			InstanciaID: instCoord, Papel: runtime.PapelReceptorCoordenador, DirEstado: c.dirEstado, Sink: sinkCoord,
		}
		if err := rcpCoord.Iniciar(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rcpCoord.Fechar() })

		tm.StatusState = "idle"
		tm.Labels["orq.receptor_id"] = instCoord
		definirEstadoTerminalFalso(c, tm)

		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if output.AsError(err).Code != "destino_invalido" {
			t.Fatalf("esperado destino_invalido na troca para receptor do coordenador, veio: %v", err)
		}
		if sinkCoord.total() != 0 || c.sink.total() != 0 {
			t.Fatalf("0 consumos esperados em ambos: coord=%d worker=%d", sinkCoord.total(), c.sink.total())
		}
	})

	// 4. Troca de orq.receptor_id para receptor vivo de OUTRO worker -> recusado, 0 consumos em ambos.
	t.Run("troca_receptor_para_outro_worker_recusada", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		sinkW2 := &sinkR4B3{}
		instW2 := runtime.GerarInstanciaID()
		rcpW2 := &runtime.Receptor{
			InstanciaID: instW2, Papel: runtime.PapelReceptorWorker, TentativaID: "desp-outro-worker",
			DirEstado: c.dirEstado, Sink: sinkW2,
		}
		if err := rcpW2.Iniciar(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rcpW2.Fechar() })

		tm.StatusState = "idle"
		tm.Labels["orq.receptor_id"] = instW2
		definirEstadoTerminalFalso(c, tm)

		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if output.AsError(err).Code != "destino_invalido" || sinkW2.total() != 0 || c.sink.total() != 0 {
			t.Fatalf("troca para outro worker deveria falhar com 0 consumos: err=%v w2=%d w1=%d", err, sinkW2.total(), c.sink.total())
		}
	})

	// 5. Divergência física (PID/created_ms alterados) com labels idênticas -> recusado com 0 consumos.
	t.Run("divergencia_fisica_pid_com_labels_identicas", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		tm.StatusState = "idle"
		tm.PID = tm.PID + 777
		definirEstadoTerminalFalso(c, tm)

		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if output.AsError(err).Code != "destino_invalido" || c.sink.total() != 0 {
			t.Fatalf("divergência física de PID deveria falhar com 0 consumos: err=%v consumos=%d", err, c.sink.total())
		}
	})

	// 6. Duplicados (2 terminais vivos t1 e t2): 8/8 repetições retêm com candidatos_multiplos e 0 consumos.
	t.Run("duplicados_8_repeticoes", func(t *testing.T) {
		for i := 0; i < 8; i++ {
			c := novoCenarioR4Desktop(t, "tg-148_executor")
			tentID, _, tm := prepararLancamentoParcialP2(t, c)
			tm.StatusState = "idle"
			definirEstadoTerminalFalso(c, tm)

			inst2 := runtime.GerarInstanciaID()
			sink2 := &sinkR4B3{}
			rcp2 := &runtime.Receptor{
				InstanciaID: inst2, Papel: runtime.PapelReceptorWorker, TentativaID: tentID,
				DirEstado: c.dirEstado, Sink: sink2,
			}
			if err := rcp2.Iniciar(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = rcp2.Fechar() })

			tm2 := tm
			tm2.Address = "t2"
			tm2.PID = tm.PID + 50
			tm2.Labels = map[string]string{
				"orq.agente": "tg-148_executor", "orq.harness": "codex",
				"orq.tentativa_id": tentID, "orq.onda": "1", "orq.us": "orq/148",
				"orq.papel": "implementacao", "orq.rodada": "1",
				"orq.receptor_id": inst2, "orq.core_id": "core-r4",
			}
			definirEstadoTerminalFalso(c, tm2)

			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
			if output.AsError(err).Code != "candidatos_multiplos" || c.sink.total() != 0 || sink2.total() != 0 {
				t.Fatalf("rep %d: esperado candidatos_multiplos com 0 consumos, veio err=%v s1=%d s2=%d", i, err, c.sink.total(), sink2.total())
			}
		}
	})

	// 7. Variantes adversas sobre terminal existente (nomes/alias divergentes, labels contraditórias,
	// labels incompletas, homônimo anterior, harness ausente/divergente, keep=true).
	type casoAdverso struct {
		nome    string
		codEsp  string
		display string
		keep    bool
		mutar   func(lbl map[string]string)
	}
	casos := []casoAdverso{
		{"outro_nome_sem_alias", "destino_invalido", "", false, func(l map[string]string) { l["orq.agente"] = "tg-999_executor" }},
		{"outro_nome_com_alias_exibicao", "destino_invalido", "tg-148_executor", false, func(l map[string]string) { l["orq.agente"] = "tg-999_executor" }},
		{"missao_us_conflitante", "destino_invalido", "", false, func(l map[string]string) { l["orq.us"] = "orq/999" }},
		{"missao_onda_conflitante", "destino_invalido", "", false, func(l map[string]string) { l["orq.onda"] = "77" }},
		{"missao_papel_conflitante", "destino_invalido", "", false, func(l map[string]string) { l["orq.papel"] = "revisao" }},
		{"missao_rodada_conflitante", "destino_invalido", "", false, func(l map[string]string) { l["orq.rodada"] = "9" }},
		{"label_incompleta_sem_us", "destino_invalido", "", false, func(l map[string]string) { delete(l, "orq.us") }},
		{"label_incompleta_sem_core_id", "destino_invalido", "", false, func(l map[string]string) { delete(l, "orq.core_id") }},
		{"homonimo_tentativa_anterior", "sessao_alterada", "", false, func(l map[string]string) { l["orq.tentativa_id"] = "desp-99-r1-t1" }},
		{"harness_ausente", "harness_divergente", "", false, func(l map[string]string) { delete(l, "orq.harness") }},
		{"harness_divergente", "harness_divergente", "", false, func(l map[string]string) { l["orq.harness"] = "claude" }},
		{"keep_true", "destino_invalido", "", true, func(l map[string]string) {}},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			c := novoCenarioR4Desktop(t, "tg-148_executor")
			_, _, tm := prepararLancamentoParcialP2(t, c)
			tm.StatusState = "idle"
			tm.Name = tc.display
			tm.Keep = tc.keep
			tc.mutar(tm.Labels)
			definirEstadoTerminalFalso(c, tm)

			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
			if output.AsError(err).Code != tc.codEsp || c.sink.total() != 0 {
				t.Fatalf("%s: esperado %q com 0 consumos, veio err=%v consumos=%d", tc.nome, tc.codEsp, err, c.sink.total())
			}
			if terms, _ := c.hc.ListarTerminais(c.ctx, false); len(terms) != 1 {
				t.Fatalf("%s: não pode relançar terminal: len=%d", tc.nome, len(terms))
			}
		})
	}

	// 8. Histórico finished de outra tentativa (achado sério R3) NÃO impede o worker vivo da tentativa atual!
	t.Run("historico_finished_outra_tentativa_ignorado", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		c.srv.AdicionarTerminal(hcfalso.Terminal{
			Address: "t9", State: "finished", Reason: "exited", Cwd: c.opts.WorktreeDir,
			Labels: map[string]string{"orq.agente": "tg-148_executor", "orq.tentativa_id": "desp-99-r1-t1"},
		})
		c.srv.RunStatus = "idle"
		c.srv.RunReported = true
		ad := c.adapterComReceptor()
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
		if err != nil || !res.PromptEnviado || res.PaneID != "t1" || c.sink.total() != 1 {
			t.Fatalf("histórico finished de outra tentativa não podia bloquear despacho: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
	})

	// 9. Duas Centrais descartáveis com mesmos IDs numéricos no mesmo diretório de estado geram
	// tentativas aleatórias distintas e nunca colidem.
	t.Run("duas_centrais_ids_iguais_tentativas_distintas", func(t *testing.T) {
		c1 := novoCenarioR4Desktop(t, "tg-148_executor")
		c2 := novoCenarioR4Desktop(t, "tg-148_executor")
		tent1, _, _ := prepararLancamentoParcialP2(t, c1)
		tent2, _, _ := prepararLancamentoParcialP2(t, c2)
		if tent1 == "" || tent2 == "" || tent1 == tent2 {
			t.Fatalf("duas Centrais com IDs iguais devem gerar tentativa_id aleatórios distintos: t1=%q t2=%q", tent1, tent2)
		}
	})

	// 10. Queda após entrega gravar recibo no receptor (despacho em entrega_incerta na Central):
	// retomada consulta recibo da mesma operação/instância e promove para enviado com 0 reenvios!
	t.Run("reconciliacao_entrega_incerta_via_recibo_sem_reenvio", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		tentID, _, tm := prepararLancamentoParcialP2(t, c)
		tm.StatusState = "idle"
		definirEstadoTerminalFalso(c, tm)

		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) != 1 || ds[0].ReservaID == nil || ds[0].ReservaGeracao == nil {
			t.Fatalf("despacho inicial inesperado: %+v", ds)
		}
		// Confere modelo e coloca o despacho em entrega_incerta pelo fluxo real da Central.
		if _, err := c.st.RegistrarConferenciaDespacho(c.ctx, &c.coord, *ds[0].ReservaID, c.opts.Contrato, central.IdentidadeObservada{
			PaneID: "t1", Harness: c.opts.Contrato.Escolhido.Harness,
			Modelo: c.opts.ModeloObservado, Esforco: c.opts.EsforcoObservado, Familia: c.opts.FamiliaObservada,
		}); err != nil {
			t.Fatalf("RegistrarConferenciaDespacho: %v", err)
		}
		if _, err := c.st.AtualizarDespachoExecucao(c.ctx, &c.coord, c.us, central.AtualizacaoDespachoExecucao{
			ID: ds[0].ID, TitularExecucao: c.opts.TitularExecucao, ReservaGeracao: *ds[0].ReservaGeracao,
			EtapaAtual: "pronto_para_envio", Estado: central.DespachoProntoParaEnvio,
		}); err != nil {
			t.Fatalf("marcar pronto_para_envio: %v", err)
		}
		reiv, err := c.st.ReivindicarEnvioDespacho(c.ctx, &c.coord, c.us, central.PedidoEnvioDespacho{
			ID: ds[0].ID, TitularExecucao: c.opts.TitularExecucao, ReservaGeracao: *ds[0].ReservaGeracao,
			PaneID: "t1", AgenteNome: c.opts.AgenteNome, SessaoID: tentID,
		})
		if err != nil {
			t.Fatalf("ReivindicarEnvioDespacho: %v", err)
		}
		// Receptor grava recibo real (1 consumo), mas processo "cai" deixando entrega_incerta na Central.
		chaveEnv := fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", ds[0].ID, ds[0].US, ds[0].Papel, ds[0].Rodada, ds[0].Tentativa)
		respRec, err := runtime.EnviarParaReceptor(c.ctx, c.receptor.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: c.instID, TentativaID: tentID,
			CoreID: "core-r4", PaneID: tm.Address, TerminalPID: tm.PID, TerminalCreatedMs: tm.CreatedMs,
			ChaveOperacao: chaveEnv, TipoOperacao: "despacho", Texto: c.opts.PromptTexto,
		})
		if err != nil || respRec.Estado != runtime.EntregaEntregue || respRec.ReciboID == "" {
			t.Fatalf("gravar recibo no receptor: resp=%+v err=%v", respRec, err)
		}
		if _, err := c.st.ConfirmarEnvioDespacho(c.ctx, &c.coord, c.us, central.PedidoConfirmacaoEnvioDespacho{
			ID: ds[0].ID, TitularExecucao: c.opts.TitularExecucao, TokenEnvio: reiv.TokenEnvio,
			Resultado: "nao_confirmado", Motivo: "queda_simulada_pos_recibo",
		}); err != nil {
			t.Fatalf("ConfirmarEnvioDespacho nao_confirmado: %v", err)
		}

		// Retomada em novo ExecHerdrCore consulta recibo e promove para enviado SEM reenviar (consumos continua == 1)!
		adRec := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		resRec, errRec := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRec), c.opts)
		if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("reconciliação de entrega_incerta falhou: res=%+v err=%v consumos=%d", resRec, errRec, c.sink.total())
		}
		_ = json.Valid([]byte("{}"))
	})

	// 11. Controle invertido R4 (perda): após 1o despacho iniciar, encerra worker e remove registro local
	// de tentativas; retomada DEVE reter sem relançar (permissão de lançamento já consumida na Central!).
	t.Run("perda_registro_local_apos_inicio_nao_relanca", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		// Encerra o worker e apaga todo o diretório local de tentativas.
		tm.State = "finished"
		tm.Reason = "killed"
		definirEstadoTerminalFalso(c, tm)
		_ = os.RemoveAll(c.dirEstado + "/receptores/tentativas")

		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if output.AsError(err).Code != "destino_invalido" {
			t.Fatalf("perda de registro local após início deveria recusar com destino_invalido, veio: %v", err)
		}
		if c.sink.total() != 0 {
			t.Fatalf("esperado 0 consumos após perda: %d", c.sink.total())
		}
		// Nenhum segundo terminal vivo pode ter sido criado!
		if vivos, _ := c.hc.ListarTerminais(c.ctx, false); len(vivos) != 0 {
			t.Fatalf("não pode relançar terminal após início consumido na Central: vivos=%+v", vivos)
		}
	})
}
