package despacho_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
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
		provaRec, errS := runtime.SondarReceptorProva(c.ctx, c.dirEstado, c.instID, tentID)
		if errS != nil || provaRec.IdInicializacao == "" {
			t.Fatalf("sondar receptor para recibo: prova=%+v err=%v", provaRec, errS)
		}
		chaveEnv := fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", ds[0].ID, ds[0].US, ds[0].Papel, ds[0].Rodada, ds[0].Tentativa)
		respRec, err := runtime.EnviarParaReceptor(c.ctx, c.receptor.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: c.instID, IdInicializacao: provaRec.IdInicializacao, TentativaID: tentID,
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

		// Retomada em novo ExecHerdrCore consulta recibo, promove para enviado SEM reenviar (consumos == 1)
		// e finaliza US + telemetria de forma idempotente (US #180 R6).
		adRec := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		resRec, errRec := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRec), c.opts)
		if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("reconciliação de entrega_incerta falhou: res=%+v err=%v consumos=%d", resRec, errRec, c.sink.total())
		}
		_, uRec, errU := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if errU != nil {
			t.Fatalf("LocalizarUS pós-reconciliação: %v", errU)
		}
		if uRec.Status != "exec" || uRec.PaneID == nil || *uRec.PaneID != "t1" || uRec.Papel == nil || *uRec.Papel != "implementacao" || uRec.Rodada == nil || *uRec.Rodada != 1 || len(uRec.Telemetria) != 1 {
			t.Fatalf("US divergente após reconciliação por recibo: status=%s pane=%v papel=%v rodada=%v eventos=%d",
				uRec.Status, uRec.PaneID, uRec.Papel, uRec.Rodada, len(uRec.Telemetria))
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

// storeFalhaFinalizacaoR6 intercepta chamadas específicas na fronteira da API para exercitar
// as janelas de queda J1 (ConfirmarEnvioDespacho), J2 (AtualizarStatus), J2 pós-commit com
// resposta perdida e J3 (RegistrarTelemetria).
type storeFalhaFinalizacaoR6 struct {
	api.Central
	mu                  sync.Mutex
	falharConfirm       bool
	falharStatus        bool
	falharStatusPosComm bool
	falharTelem         bool
	ultimoConfirm       string
	chamadasStatus      int
}

func (s *storeFalhaFinalizacaoR6) ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error) {
	s.mu.Lock()
	s.ultimoConfirm = p.Resultado
	f := s.falharConfirm
	s.mu.Unlock()
	if f {
		return central.DespachoExecucao{}, errors.New("queda_simulada_j1_confirmar_envio")
	}
	return s.Central.ConfirmarEnvioDespacho(ctx, coord, ref, p)
}

func (s *storeFalhaFinalizacaoR6) AtualizarStatus(ctx context.Context, coord *central.Coordenador, ref refs.US, m central.MudancaStatus) (central.US, bool, error) {
	s.mu.Lock()
	s.chamadasStatus++
	f := s.falharStatus
	fPos := s.falharStatusPosComm
	s.mu.Unlock()
	if f {
		return central.US{}, false, errors.New("queda_simulada_j2_atualizar_status")
	}
	if fPos {
		if _, _, err := s.Central.AtualizarStatus(ctx, coord, ref, m); err != nil {
			return central.US{}, false, err
		}
		return central.US{}, false, errors.New("queda_simulada_pos_commit_resposta_perdida")
	}
	return s.Central.AtualizarStatus(ctx, coord, ref, m)
}

func (s *storeFalhaFinalizacaoR6) RegistrarTelemetria(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovoEventoTelemetria) (central.ResultadoTelemetria, error) {
	s.mu.Lock()
	f := s.falharTelem
	s.mu.Unlock()
	if f {
		return central.ResultadoTelemetria{}, errors.New("queda_simulada_j3_telemetria")
	}
	return s.Central.RegistrarTelemetria(ctx, coord, ref, n)
}

// Cobre o redesenho técnico de `retomada_historico` (US #180 R6):
// janelas J1/J2/J3, falha transitória sem marcar finalização concluída, concorrência de
// repetições e matriz completa de não-regressão quando a US já avançou ou mudou de reserva/titular.
func TestTG180_R6_FinalizacaoIdempotenteJanelasENaoRegressao(t *testing.T) {
	prepararWorkerOcioso := func(t *testing.T) *cenarioR4Desktop {
		t.Helper()
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		tm.Reported = true
		tm.StatusState = "idle"
		definirEstadoTerminalFalso(c, tm)
		return c
	}

	t.Run("J1_queda_em_confirmar_envio_reconcilia_e_finaliza", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stFalha := &storeFalhaFinalizacaoR6{Central: c.st, falharConfirm: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada J1 em ConfirmarEnvioDespacho")
		}
		if stFalha.ultimoConfirm != "entregue" || c.sink.total() != 1 {
			t.Fatalf("esperava entrega real antes da queda J1: confirm=%q consumos=%d", stFalha.ultimoConfirm, c.sink.total())
		}
		// Retomada com novo ExecHerdrCore reconcilia via recibo e finaliza US + telemetria com 0 reenvios.
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("J1 retomada falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
		_, u, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if err != nil {
			t.Fatal(err)
		}
		if u.Status != "exec" || u.PaneID == nil || *u.PaneID != "t1" || u.Papel == nil || *u.Papel != "implementacao" || u.Rodada == nil || *u.Rodada != 1 || len(u.Telemetria) != 1 {
			t.Fatalf("J1 US divergente: status=%s pane=%v papel=%v rodada=%v eventos=%d", u.Status, u.PaneID, u.Papel, u.Rodada, len(u.Telemetria))
		}
	})

	t.Run("J2_queda_em_atualizar_status_repeticao_repara_com_concorrencia", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stFalha := &storeFalhaFinalizacaoR6{Central: c.st, falharStatus: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada J2 em AtualizarStatus")
		}
		_, uPre, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPre.Status != "wait" || len(uPre.Telemetria) != 0 || c.sink.total() != 1 {
			t.Fatalf("pré-reparo J2 inesperado: status=%s eventos=%d consumos=%d", uPre.Status, len(uPre.Telemetria), c.sink.total())
		}

		// Duas repetições concorrentes sobre DespachoEnviado reparam US + telemetria sem reenvio e sem duplicidade.
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
				_, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad), c.opts)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		okCount := 0
		for e := range errs {
			if e == nil {
				okCount++
			}
		}
		if okCount == 0 {
			t.Fatal("ao menos uma repetição concorrente em J2 deveria concluir o reparo")
		}
		// Nova repetição após reparo é no-op limpo.
		ad3 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad3), c.opts); err != nil {
			t.Fatalf("repetição pós-reparo J2 falhou: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "exec" || uPos.PaneID == nil || *uPos.PaneID != "t1" || len(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-reparo J2 divergente: status=%s pane=%v eventos=%d consumos=%d", uPos.Status, uPos.PaneID, len(uPos.Telemetria), c.sink.total())
		}
	})

	t.Run("J3_queda_em_telemetria_repeticao_grava_evento_unico", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stFalha := &storeFalhaFinalizacaoR6{Central: c.st, falharTelem: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada J3 em RegistrarTelemetria")
		}
		_, uPre, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPre.Status != "exec" || len(uPre.Telemetria) != 0 || c.sink.total() != 1 {
			t.Fatalf("pré-reparo J3 inesperado: status=%s eventos=%d consumos=%d", uPre.Status, len(uPre.Telemetria), c.sink.total())
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
			t.Fatalf("reparo J3 falhou: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "exec" || len(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-reparo J3 divergente: status=%s eventos=%d consumos=%d", uPos.Status, len(uPos.Telemetria), c.sink.total())
		}
	})

	liberarResForcado := func(t *testing.T, c *cenarioR4Desktop, d central.DespachoExecucao) {
		t.Helper()
		time.Sleep(5 * time.Millisecond)
		if _, err := c.st.LiberarReserva(c.ctx, &c.coord, central.PedidoLiberacao{
			ID: *d.ReservaID, Dono: c.coord.Nome, Geracao: *d.ReservaGeracao, Motivo: "etapa_encerrada",
			PaneVerificado: &central.PaneVerificado{
				PaneID:       "t1",
				Status:       "idle",
				VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano),
				Geracao:      *d.ReservaGeracao,
			},
		}); err != nil {
			t.Fatalf("LiberarReserva no setup: %v", err)
		}
	}

	// Matriz de não-regressão: se a US já avançou ou mudou de reserva/pane/titular antes do reparo
	// de J2, a repetição NUNCA pode regredir o status nem sobrescrever outra tentativa.
	casosNaoRegredir := []struct {
		nome      string
		avancarUS func(t *testing.T, c *cenarioR4Desktop, desp central.DespachoExecucao)
		verificar func(t *testing.T, u central.US)
		outroTit  bool
	}{
		{
			nome: "status_posterior_rev_mesma_rodada",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, d central.DespachoExecucao) {
				liberarResForcado(t, c, d)
				pRev, paneRev, r1 := "revisao", "t99", 1
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "rev", Pane: &paneRev, Papel: &pRev, Rodada: &r1,
				}); err != nil {
					t.Fatal(err)
				}
			},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "rev" || u.PaneID == nil || *u.PaneID != "t99" {
					t.Fatalf("não podia regredir rev/t99: status=%s pane=%v", u.Status, u.PaneID)
				}
			},
		},
		{
			nome: "rodada_posterior_r2",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, d central.DespachoExecucao) {
				liberarResForcado(t, c, d)
				pExec, paneR2, r2 := "implementacao", "t88", 2
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "exec", Pane: &paneR2, Papel: &pExec, Rodada: &r2,
				}); err != nil {
					t.Fatal(err)
				}
			},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "exec" || u.Rodada == nil || *u.Rodada != 2 || u.PaneID == nil || *u.PaneID != "t88" {
					t.Fatalf("não podia regredir rodada 2: status=%s rodada=%v pane=%v", u.Status, u.Rodada, u.PaneID)
				}
			},
		},
		{
			nome: "us_concluida_done",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, _ central.DespachoExecucao) {
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "done"}); err != nil {
					t.Fatal(err)
				}
			},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "done" {
					t.Fatalf("não podia regredir done: status=%s", u.Status)
				}
			},
		},
		{
			nome: "ciclo_posterior",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, _ central.DespachoExecucao) {
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "done"}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "wait", Forcar: true}); err != nil {
					t.Fatal(err)
				}
			},
			verificar: func(t *testing.T, u central.US) {
				if u.Ciclo != 2 || u.Status != "wait" {
					t.Fatalf("não podia mutar US no ciclo 2: ciclo=%d status=%s", u.Ciclo, u.Status)
				}
			},
		},
		{
			nome: "outro_pane_mesma_etapa",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, d central.DespachoExecucao) {
				liberarResForcado(t, c, d)
				pExec, paneOutro, r1 := "implementacao", "t77", 1
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "exec", Pane: &paneOutro, Papel: &pExec, Rodada: &r1,
				}); err != nil {
					t.Fatal(err)
				}
			},
			verificar: func(t *testing.T, u central.US) {
				if u.PaneID == nil || *u.PaneID != "t77" {
					t.Fatalf("não podia sobrescrever outro pane t77: pane=%v", u.PaneID)
				}
			},
		},
		{
			nome: "reserva_encerrada",
			avancarUS: func(t *testing.T, c *cenarioR4Desktop, d central.DespachoExecucao) {
				liberarResForcado(t, c, d)
			},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "wait" {
					t.Fatalf("com reserva encerrada não podia alterar US wait: status=%s", u.Status)
				}
			},
		},
		{
			nome:      "outro_titular_nao_muta_us",
			outroTit:  true,
			avancarUS: func(*testing.T, *cenarioR4Desktop, central.DespachoExecucao) {},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "wait" || len(u.Telemetria) != 0 {
					t.Fatalf("outro titular em DespachoEnviado não podia mutar US: status=%s eventos=%d", u.Status, len(u.Telemetria))
				}
			},
		},
	}

	for _, caso := range casosNaoRegredir {
		t.Run("nao_regredir/"+caso.nome, func(t *testing.T) {
			c := prepararWorkerOcioso(t)
			stFalha := &storeFalhaFinalizacaoR6{Central: c.st, falharStatus: true}
			ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
				t.Fatal("esperada falha J2")
			}
			ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if len(ds) != 1 || ds[0].Estado != central.DespachoEnviado {
				t.Fatalf("esperado 1 despacho enviado: %+v", ds)
			}
			caso.avancarUS(t, c, ds[0])

			optsRep := c.opts
			if caso.outroTit {
				optsRep.TitularExecucao = "outro-titular-nao-autorizado"
			}
			if caso.nome == "ciclo_posterior" {
				c1 := 1
				optsRep.Ciclo = &c1
			}
			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, errRep := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), optsRep)
			// Quando a etapa já encerrou (reserva liberada, US done ou ciclo 2), a própria Central
			// já recusa legitimamente com reserva_encerrada/us_concluida/ciclo_divergente sem tocar na US.
			if errRep != nil {
				cod := output.AsError(errRep).Code
				if cod != central.CodigoReservaEncerrada && cod != central.CodigoUSConcluida && cod != "ciclo_divergente" {
					t.Fatalf("repetição em %s falhou inesperadamente: %v", caso.nome, errRep)
				}
			}
			_, uFinal, errU := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			if errU != nil {
				t.Fatal(errU)
			}
			caso.verificar(t, uFinal)
			if c.sink.total() != 1 {
				t.Fatalf("nenhum reenvio permitido em %s: consumos=%d", caso.nome, c.sink.total())
			}

			// Guarda transacional direta na Store (proteção contra corrida entre consulta e escrita):
			// quando a projeção do despacho (`despacho:<id>:projecao_us`) está em andamento,
			// AtualizarStatus com (ReservaID, Geracao) do despacho devolve no-op sem regredir a US!
			if !caso.outroTit && caso.nome != "us_concluida_done" && ds[0].ReservaID != nil && ds[0].ReservaGeracao != nil {
				chaveProj := fmt.Sprintf("despacho:%d:projecao_us", ds[0].ID)
				_, _ = c.st.ReivindicarEfeitoDespacho(c.ctx, &c.coord, central.PedidoEfeitoDespacho{
					Chave: chaveProj, Titular: c.opts.TitularExecucao, DespachoID: &ds[0].ID, Reconciliar: true,
				})
				pExec, pane1, r1 := "implementacao", "t1", 1
				_, alt, errDir := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "exec", Pane: &pane1, Papel: &pExec, Rodada: &r1,
					ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
				})
				if alt || (errDir != nil && output.AsError(errDir).Code != "tentativa_encerrada") {
					t.Fatalf("guarda transacional em AtualizarStatus deveria preservar US sem alterar em %s: alt=%t err=%v", caso.nome, alt, errDir)
				}
			}
		})
	}
}

// Controles invertidos da R6 (US #180 R7): separa inequivocamente projeção do despacho de
// operações explícitas do coordenador (vigente, espera, simples), registra projeção na mesma
// transação de AtualizarStatus (incluindo resposta perdida pós-commit e pedido idêntico no-op)
// e preserva espera administrativa anterior ou posterior com 1 consumo e 1 evento.
func TestTG180_R7_EsperaAdministrativaEProjecaoAtomica(t *testing.T) {
	prepararWorkerOcioso := func(t *testing.T) *cenarioR4Desktop {
		t.Helper()
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		tm.Reported = true
		tm.StatusState = "idle"
		definirEstadoTerminalFalso(c, tm)
		return c
	}

	t.Run("vigente_wait_com_reserva_ativa_e_geracao_invalida_recusada", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stJ1 := &storeFalhaFinalizacaoR6{Central: c.st, falharConfirm: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stJ1, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha J1")
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
			t.Fatalf("reconciliação J1: %v", err)
		}
		ds, err := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if err != nil || len(ds) != 1 {
			t.Fatalf("consultar despacho: len=%d err=%v", len(ds), err)
		}
		// Geração errada continua recusada (não afrouxa validação de geração).
		genErrada := *ds[0].ReservaGeracao + 99
		if _, _, errGen := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "wait", ReservaID: ds[0].ReservaID, Geracao: &genErrada,
		}); errGen == nil {
			t.Fatal("wait com geração divergente deveria ser recusado")
		}
		// Pedido explícito wait com ReservaID e Geracao vigentes DEVE atualizar para wait!
		uW, alt, errW := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "wait", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		})
		if errW != nil || !alt || uW.Status != "wait" {
			t.Fatalf("vigente: wait com reserva vigente deveria atualizar: status=%s alt=%t err=%v", uW.Status, alt, errW)
		}
		mot := "pausa operacional"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatalf("DefinirEspera após wait vigente: %v", err)
		}
		// Volta explícita legítima wait -> exec pelo coordenador com a reserva vigente DEVE funcionar
		// e limpar o motivo de espera, sem reativar a projeção inicial do despacho!
		uExec, altExec, errExec := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		})
		if errExec != nil || !altExec || uExec.Status != "exec" || uExec.EsperaMotivo != nil {
			t.Fatalf("vigente: volta explícita wait -> exec com reserva vigente deveria funcionar e limpar motivo: status=%s alt=%t motivo=%v err=%v",
				uExec.Status, altExec, uExec.EsperaMotivo, errExec)
		}
		// Confirma que projecao_us segue concluído (não reativado) e nova repetição do despacho é no-op.
		lkProj, errLk := c.st.ReivindicarEfeitoDespacho(c.ctx, &c.coord, central.PedidoEfeitoDespacho{
			Chave: fmt.Sprintf("despacho:%d:projecao_us", ds[0].ID), Titular: c.opts.TitularExecucao, DespachoID: &ds[0].ID,
		})
		if errLk != nil || !lkProj.JaConcluido {
			t.Fatalf("projecao_us deveria permanecer concluído após volta explícita: lk=%+v err=%v", lkProj, errLk)
		}
	})

	for _, comIDs := range []bool{false, true} {
		nome := "simples_j3_wait_sem_ids_preservado_na_retomada"
		if comIDs {
			nome = "espera_j3_wait_com_reserva_vigente_preservado_na_retomada"
		}
		t.Run(nome, func(t *testing.T) {
			c := prepararWorkerOcioso(t)
			stJ3 := &storeFalhaFinalizacaoR6{Central: c.st, falharTelem: true}
			ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, stJ3, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
				t.Fatal("esperada falha J3 em telemetria")
			}
			ds, err := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if err != nil || len(ds) != 1 {
				t.Fatalf("consultar despacho: %v", err)
			}
			mud := central.MudancaStatus{Status: "wait"}
			if comIDs {
				mud.ReservaID = ds[0].ReservaID
				mud.Geracao = ds[0].ReservaGeracao
			}
			uW, alt, errW := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, mud)
			if errW != nil || !alt || uW.Status != "wait" {
				t.Fatalf("%s: wait deveria atualizar: status=%s alt=%t err=%v", nome, uW.Status, alt, errW)
			}
			mot := "aguardando decisao"
			if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
				t.Fatalf("DefinirEspera: %v", err)
			}
			// Retomada completa APENAS a telemetria que faltava, preservando wait + motivo e 1 consumo!
			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
				t.Fatalf("retomada J3: %v", err)
			}
			_, uPos, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			if err != nil {
				t.Fatal(err)
			}
			if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || len(uPos.Telemetria) != 1 || c.sink.total() != 1 {
				t.Fatalf("%s: retomada perdeu espera ou divergiu: status=%s motivo=%v eventos=%d consumos=%d",
					nome, uPos.Status, uPos.EsperaMotivo, len(uPos.Telemetria), c.sink.total())
			}
		})
	}

	t.Run("pos_commit_resposta_perdida_preserva_wait_posterior", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stPos := &storeFalhaFinalizacaoR6{Central: c.st, falharStatusPosComm: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stPos, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada pós-commit com resposta perdida")
		}
		// AtualizarStatus commitou no banco (US=exec e projecao_us=concluido na mesma transação),
		// embora o cliente tenha recebido erro; coordenador coloca em wait + motivo.
		if _, alt, errW := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "wait"}); errW != nil || !alt {
			t.Fatalf("wait após commit com resposta perdida: alt=%t err=%v", alt, errW)
		}
		mot := "bloqueio apos commit"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
			t.Fatalf("retomada pós-commit: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || len(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-commit resposta perdida divergiu: status=%s motivo=%v eventos=%d consumos=%d",
				uPos.Status, uPos.EsperaMotivo, len(uPos.Telemetria), c.sink.total())
		}
	})

	t.Run("espera_administrativa_anterior_a_projecao_preservada", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stJ2 := &storeFalhaFinalizacaoR6{Central: c.st, falharStatus: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stJ2, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha J2 antes do commit")
		}
		// Coordenador registra motivo de espera explícito enquanto US ainda está em wait (antes da projeção).
		mot := "espera administrativa previa"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
			t.Fatalf("retomada J2 com espera prévia: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || len(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("espera prévia deveria ser preservada: status=%s motivo=%v eventos=%d consumos=%d",
				uPos.Status, uPos.EsperaMotivo, len(uPos.Telemetria), c.sink.total())
		}
	})
}
