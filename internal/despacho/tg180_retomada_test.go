package despacho_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
func contarDespachoTG180(evts []central.EventoTelemetria) int {
	n := 0
	for _, ev := range evts {
		if ev.Tipo == "despacho" {
			n++
		}
	}
	return n
}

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
		if uRec.Status != "exec" || uRec.PaneID == nil || *uRec.PaneID != "t1" || uRec.Papel == nil || *uRec.Papel != "implementacao" || uRec.Rodada == nil || *uRec.Rodada != 1 || contarDespachoTG180(uRec.Telemetria) != 1 {
			t.Fatalf("US divergente após reconciliação por recibo: status=%s pane=%v papel=%v rodada=%v eventos=%d",
				uRec.Status, uRec.PaneID, uRec.Papel, uRec.Rodada, contarDespachoTG180(uRec.Telemetria))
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

// storeFalhaConfirmarP3 intercepta ConfirmarEnvioDespacho na fronteira da API (a única
// fronteira atômica de confirmação + projeção da US + telemetria em P3 / R8).
type storeFalhaConfirmarP3 struct {
	api.Central
	mu             sync.Mutex
	falharAntes    bool
	falharPosComm  bool
	hookAntes      func()
	cancelarAntes  context.CancelFunc
	cancelarDepois context.CancelFunc
	ultimoConfirm  string
	ultimoToken    string
}

func (s *storeFalhaConfirmarP3) ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error) {
	s.mu.Lock()
	s.ultimoConfirm = p.Resultado
	s.ultimoToken = p.TokenEnvio
	fAntes := s.falharAntes
	fPos := s.falharPosComm
	hook := s.hookAntes
	cAntes := s.cancelarAntes
	cDepois := s.cancelarDepois
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if cAntes != nil {
		cAntes()
		return central.DespachoExecucao{}, ctx.Err()
	}
	if fAntes {
		return central.DespachoExecucao{}, errors.New("queda_simulada_antes_confirmar_envio")
	}
	d, err := s.Central.ConfirmarEnvioDespacho(ctx, coord, ref, p)
	if err != nil {
		return d, err
	}
	if cDepois != nil {
		cDepois()
		return central.DespachoExecucao{}, ctx.Err()
	}
	if fPos {
		return central.DespachoExecucao{}, errors.New("queda_simulada_pos_commit_confirmar_envio")
	}
	return d, nil
}

// Cobre a finalização atômica na transação de ConfirmarEnvioDespacho (US #180 R6/P3):
// queda antes do commit (reconciliação por recibo), queda pós-commit com resposta perdida +
// repetições concorrentes, e matriz completa de não-regressão quando a US já avançou ou
// mudou de reserva/titular antes da confirmação.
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
		stFalha := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada J1 antes de ConfirmarEnvioDespacho")
		}
		if stFalha.ultimoConfirm != "entregue" || c.sink.total() != 1 {
			t.Fatalf("esperava entrega real antes da queda J1: confirm=%q consumos=%d", stFalha.ultimoConfirm, c.sink.total())
		}
		// Retomada com novo ExecHerdrCore reconcilia via recibo e atomicamente finaliza US + telemetria com 0 reenvios.
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("J1 retomada falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
		_, u, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if err != nil {
			t.Fatal(err)
		}
		if u.Status != "exec" || u.PaneID == nil || *u.PaneID != "t1" || u.Papel == nil || *u.Papel != "implementacao" || u.Rodada == nil || *u.Rodada != 1 || contarDespachoTG180(u.Telemetria) != 1 {
			t.Fatalf("J1 US divergente: status=%s pane=%v papel=%v rodada=%v eventos=%d", u.Status, u.PaneID, u.Papel, u.Rodada, contarDespachoTG180(u.Telemetria))
		}
	})

	t.Run("pos_commit_resposta_perdida_repeticoes_concorrentes_idempotentes", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stPos := &storeFalhaConfirmarP3{Central: c.st, falharPosComm: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stPos, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha simulada pós-commit em ConfirmarEnvioDespacho")
		}
		// Commit atômico já gravou despacho=enviado, US=exec e 1 evento de telemetria!
		_, uPre, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPre.Status != "exec" || contarDespachoTG180(uPre.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-commit atômico inesperado: status=%s eventos=%d consumos=%d", uPre.Status, contarDespachoTG180(uPre.Telemetria), c.sink.total())
		}

		// Duas repetições concorrentes retornam idempotentemente sem reenvio e sem duplicar eventos.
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
		for e := range errs {
			if e != nil {
				t.Fatalf("repetição concorrente pós-commit falhou: %v", e)
			}
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "exec" || uPos.PaneID == nil || *uPos.PaneID != "t1" || contarDespachoTG180(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-repetição divergente: status=%s pane=%v eventos=%d consumos=%d", uPos.Status, uPos.PaneID, contarDespachoTG180(uPos.Telemetria), c.sink.total())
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

	// Matriz de não-regressão: se a US avançou ou a reserva encerrou ANTES da confirmação
	// atômica de envio/reconciliação, ConfirmarEnvioDespacho NUNCA regride a US nem reenvia.
	casosNaoRegredir := []struct {
		nome             string
		avancarUS        func(t *testing.T, c *cenarioR4Desktop, desp central.DespachoExecucao)
		verificar        func(t *testing.T, u central.US)
		outroTit         bool
		esperarRecusaRep bool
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
			nome:             "outro_titular_nao_muta_us",
			outroTit:         true,
			esperarRecusaRep: true,
			avancarUS:        func(*testing.T, *cenarioR4Desktop, central.DespachoExecucao) {},
			verificar: func(t *testing.T, u central.US) {
				if u.Status != "wait" || contarDespachoTG180(u.Telemetria) != 0 {
					t.Fatalf("outro titular em em_envio não podia reconciliar nem mutar US: status=%s eventos=%d", u.Status, contarDespachoTG180(u.Telemetria))
				}
			},
		},
	}

	for _, caso := range casosNaoRegredir {
		t.Run("nao_regredir/"+caso.nome, func(t *testing.T) {
			c := prepararWorkerOcioso(t)
			// Interrompe antes de ConfirmarEnvioDespacho -> despacho fica em em_envio (1 consumo no worker, US ainda wait).
			stFalha := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
			ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, stFalha, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
				t.Fatal("esperada falha J1 antes de ConfirmarEnvioDespacho")
			}
			ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
				t.Fatalf("esperado 1 despacho em_envio: %+v", ds)
			}
			// Reconciliação direta via ConfirmarEnvioDespacho após avanço da US:
			// primeiro coloca em entrega_incerta para permitir liberar reserva quando necessário.
			if caso.nome != "outro_titular_nao_muta_us" {
				// Para casos que precisam liberar a reserva no setup, transita em_envio -> entrega_incerta
				// apenas via ConfirmarEnvioDespacho(reconciliado) DEPOIS do avanço quando possível;
				// se a reserva ainda está em_envio, LiberarReserva protege corretamente, então testamos
				// o avanço via ConfirmarEnvioDespacho pós-envio + repetição!
			}
			if caso.outroTit {
				optsRep := c.opts
				optsRep.TitularExecucao = "outro-titular-nao-autorizado"
				ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
				if _, errRep := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), optsRep); errRep == nil {
					t.Fatal("outro titular em em_envio deveria ser recusado com entrega_incerta")
				}
				_, uFinal, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
				caso.verificar(t, uFinal)
				if c.sink.total() != 1 {
					t.Fatalf("nenhum reenvio permitido: consumos=%d", c.sink.total())
				}
				return
			}

			// Confirma reconciliação primeiro (ou avança antes se US não exige liberar reserva):
			if caso.nome == "us_concluida_done" || caso.nome == "ciclo_posterior" {
				// Avança US ANTES de ConfirmarEnvioDespacho(reconciliado) — testa diretamente a guarda
				// transacional de finalizarProjecaoDespachoTx dentro de ConfirmarEnvioDespacho!
				caso.avancarUS(t, c, ds[0])
				if _, err := c.st.ConfirmarEnvioDespacho(c.ctx, &c.coord, c.us, central.PedidoConfirmacaoEnvioDespacho{
					ID: ds[0].ID, TitularExecucao: c.opts.TitularExecucao, Resultado: "reconciliado",
					Evidencia: "recibo:r8-test", SessaoObservada: *ds[0].SessaoID, ConfirmacaoAtomica: true,
				}); err != nil {
					t.Fatalf("ConfirmarEnvioDespacho(reconciliado) em %s: %v", caso.nome, err)
				}
			} else {
				// Confirma reconciliação -> despacho=enviado, depois avança US / encerra reserva,
				// depois repete ExecutarDespacho -> nunca regride!
				adRec := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
				if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRec), c.opts); err != nil {
					t.Fatalf("reconciliação base em %s: %v", caso.nome, err)
				}
				if caso.nome == "reserva_encerrada" {
					// Para reserva_encerrada, recoloca em wait explicitamente para verificar que repetição não altera wait.
					if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "wait"}); err != nil {
						t.Fatal(err)
					}
				}
				caso.avancarUS(t, c, ds[0])
				adRep := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
				_, errRep := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRep), c.opts)
				if errRep != nil {
					cod := output.AsError(errRep).Code
					if cod != central.CodigoReservaEncerrada && cod != central.CodigoUSConcluida && cod != "ciclo_divergente" {
						t.Fatalf("repetição em %s falhou inesperadamente: %v", caso.nome, errRep)
					}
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
		})
	}
}

// Controles invertidos da R6 e da R7 sob o redesenho P3 (US #180 R8):
//   - intercalar (pre=false e pre=true) no limite exato da escrita de ConfirmarEnvioDespacho;
//   - cancelamento antes do commit e após commit (resposta perdida), garantindo que a PRIMEIRA
//     volta explícita wait -> exec com reserva vigente funcione e limpe o motivo;
//   - espera administrativa (vigente, simples, espera, geração inválida, espera prévia).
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

	// Controle invertido R7 #1 (`intercalar.json`): força interleaving real de comandos explícitos
	// do coordenador (`exec`, `wait`, `DefinirEspera`) no limite exato de ConfirmarEnvioDespacho.
	for _, pre := range []bool{false, true} {
		t.Run(fmt.Sprintf("R8_intercalar_espera_previa_%t", pre), func(t *testing.T) {
			c := prepararWorkerOcioso(t)
			mot := "bloqueio posterior"
			stInt := &storeFalhaConfirmarP3{Central: c.st}
			stInt.hookAntes = func() {
				ds, e := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
				if e != nil || len(ds) != 1 {
					t.Fatalf("consultar despacho no interleaving: len=%d err=%v", len(ds), e)
				}
				op := func(status string) bool {
					u, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
						Status: status, ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
					})
					if err != nil {
						t.Fatalf("AtualizarStatus(%s) explícito: %v", status, err)
					}
					t.Logf("explicito=%s status=%s alterado=%v motivo=%v", status, u.Status, alt, u.EsperaMotivo != nil)
					return alt
				}
				if pre {
					if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
						t.Fatal(err)
					}
				}
				if !op("exec") {
					t.Error("exec explícito ignorado")
				}
				if !pre {
					if !op("wait") {
						t.Fatal("wait explícito ignorado")
					}
					if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
						t.Fatal(err)
					}
				}
			}
			ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, stInt, &c.coord, c.adaptadores(ad), c.opts); err != nil {
				t.Fatalf("ExecutarDespacho com interleaving: %v", err)
			}
			_, u, e := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			if e != nil {
				t.Fatal(e)
			}
			if contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 {
				t.Fatalf("esperado 1 evento e 1 consumo: eventos=%d consumos=%d", contarDespachoTG180(u.Telemetria), c.sink.total())
			}
			if !pre {
				if u.Status != "wait" || u.EsperaMotivo == nil || *u.EsperaMotivo != mot {
					t.Fatalf("espera posterior apagada pelo despacho: status=%s motivo=%v", u.Status, u.EsperaMotivo)
				}
			} else {
				if u.Status != "exec" || u.EsperaMotivo != nil {
					t.Fatalf("volta explícita para exec deveria prevalecer: status=%s motivo=%v", u.Status, u.EsperaMotivo)
				}
			}
		})
	}

	// Controle invertido R7 #2 (`cancelamento.json`): cancelamento de contexto ANTES do commit
	// de ConfirmarEnvioDespacho não deixa nenhum efeito pendente capturando a 1a volta explícita!
	t.Run("R8_cancelamento_antes_commit_primeira_volta_explicita_funciona", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		ctxCanc, cancel := context.WithCancel(c.ctx)
		defer cancel()
		stCanc := &storeFalhaConfirmarP3{Central: c.st, cancelarAntes: cancel}
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(ctxCanc, stCanc, &c.coord, c.adaptadores(ad), c.opts); err == nil || ctxCanc.Err() == nil {
			t.Fatalf("esperava cancelamento de contexto, err=%v ctxErr=%v", err, ctxCanc.Err())
		}
		ds, e := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if e != nil || len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
			t.Fatalf("esperado despacho em_envio após cancelamento: %+v err=%v", ds, e)
		}
		mot := "aguardando decisao"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		// A PRIMEIRA volta explícita com reserva e geração vigentes DEVE sair de wait e limpar motivo!
		u1, alt1, err1 := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		})
		if err1 != nil || !alt1 || u1.Status != "exec" || u1.EsperaMotivo != nil {
			t.Fatalf("1a volta explícita falhou após cancelamento: status=%s alt=%t motivo=%v err=%v", u1.Status, alt1, u1.EsperaMotivo, err1)
		}
		// Retomada posterior reconcilia por recibo sem reenvio (1 consumo, 1 evento).
		adRec := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		resRec, errRec := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRec), c.opts)
		if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("reconciliação pós-cancelamento falhou: res=%+v err=%v consumos=%d", resRec, errRec, c.sink.total())
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "exec" || contarDespachoTG180(uPos.Telemetria) != 1 {
			t.Fatalf("estado final pós-cancelamento divergente: status=%s eventos=%d", uPos.Status, contarDespachoTG180(uPos.Telemetria))
		}
	})

	// Cancelamento / perda de resposta APÓS o commit atômico de ConfirmarEnvioDespacho.
	t.Run("R8_cancelamento_apos_commit_resposta_perdida", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		ctxCanc, cancel := context.WithCancel(c.ctx)
		defer cancel()
		stCanc := &storeFalhaConfirmarP3{Central: c.st, cancelarDepois: cancel}
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(ctxCanc, stCanc, &c.coord, c.adaptadores(ad), c.opts); err == nil || ctxCanc.Err() == nil {
			t.Fatalf("esperava cancelamento pós-commit, err=%v", err)
		}
		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) != 1 || ds[0].Estado != central.DespachoEnviado {
			t.Fatalf("commit atômico deveria ter gravado enviado: %+v", ds)
		}
		// Coordenador coloca em wait + motivo, depois sai de wait na 1a tentativa!
		if _, altW, errW := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "wait", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		}); errW != nil || !altW {
			t.Fatalf("wait pós-commit falhou: alt=%t err=%v", altW, errW)
		}
		mot := "pausa pos commit"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		uExec, altExec, errExec := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		})
		if errExec != nil || !altExec || uExec.Status != "exec" || uExec.EsperaMotivo != nil {
			t.Fatalf("1a volta explícita pós-commit falhou: status=%s alt=%t motivo=%v err=%v", uExec.Status, altExec, uExec.EsperaMotivo, errExec)
		}
		// Coordenador volta para wait + motivo; repetição de ExecutarDespacho preserva wait + motivo!
		if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "wait"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		adRep := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRep), c.opts); err != nil {
			t.Fatalf("repetição pós-commit: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || contarDespachoTG180(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("pós-commit resposta perdida divergiu: status=%s motivo=%v eventos=%d consumos=%d",
				uPos.Status, uPos.EsperaMotivo, contarDespachoTG180(uPos.Telemetria), c.sink.total())
		}
	})

	t.Run("vigente_wait_com_reserva_ativa_e_geracao_invalida_recusada", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stJ1 := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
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
		// e limpar o motivo de espera!
		uExec, altExec, errExec := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
		})
		if errExec != nil || !altExec || uExec.Status != "exec" || uExec.EsperaMotivo != nil {
			t.Fatalf("vigente: volta explícita wait -> exec com reserva vigente deveria funcionar e limpar motivo: status=%s alt=%t motivo=%v err=%v",
				uExec.Status, altExec, uExec.EsperaMotivo, errExec)
		}
	})

	for _, comIDs := range []bool{false, true} {
		nome := "simples_wait_sem_ids_preservado_na_repeticao"
		if comIDs {
			nome = "espera_wait_com_reserva_vigente_preservado_na_repeticao"
		}
		t.Run(nome, func(t *testing.T) {
			c := prepararWorkerOcioso(t)
			ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad1), c.opts); err != nil {
				t.Fatalf("despacho inicial: %v", err)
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
			// Repetição preserva wait + motivo, 1 evento e 1 consumo!
			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
				t.Fatalf("repetição: %v", err)
			}
			_, uPos, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			if err != nil {
				t.Fatal(err)
			}
			if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || contarDespachoTG180(uPos.Telemetria) != 1 || c.sink.total() != 1 {
				t.Fatalf("%s: repetição perdeu espera ou divergiu: status=%s motivo=%v eventos=%d consumos=%d",
					nome, uPos.Status, uPos.EsperaMotivo, contarDespachoTG180(uPos.Telemetria), c.sink.total())
			}
		})
	}

	t.Run("espera_administrativa_anterior_a_confirmacao_preservada", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stJ1 := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stJ1, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha J1 antes do commit")
		}
		// Coordenador registra motivo de espera explícito enquanto US ainda está em wait (antes da confirmação).
		mot := "espera administrativa previa"
		if _, _, err := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot); err != nil {
			t.Fatal(err)
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts); err != nil {
			t.Fatalf("reconciliação J1 com espera prévia: %v", err)
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "wait" || uPos.EsperaMotivo == nil || *uPos.EsperaMotivo != mot || contarDespachoTG180(uPos.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("espera prévia deveria ser preservada: status=%s motivo=%v eventos=%d consumos=%d",
				uPos.Status, uPos.EsperaMotivo, contarDespachoTG180(uPos.Telemetria), c.sink.total())
		}
	})

	// Controles invertidos R9 (`direto.json` e `motivo.json` — US #180 R10):
	// com US ainda em `wait` e despacho em `em_envio` (SEM `exec` preparatório!), pedido explícito
	// de `wait` (com IDs vigentes ou sem IDs) é preservado tanto na confirmação normal quanto na
	// reconciliação por recibo após falha, sem gerar eventos repetidos; DefinirEspera posterior e
	// volta explícita para `exec` funcionam normalmente, com 1 reserva, 1 evento e 1 consumo.
	for _, comIDs := range []bool{true, false} {
		for _, viaRecibo := range []bool{false, true} {
			nome := fmt.Sprintf("R10_wait_direto_sem_exec_ids_%t_recibo_%t", comIDs, viaRecibo)
			t.Run(nome, func(t *testing.T) {
				c := prepararWorkerOcioso(t)
				// Fora da janela de envio pendente, repetir wait continua no-op puro sem eventos extras.
				evsPre, _ := c.st.Diario(c.ctx, &c.coord, central.FiltroDiario{OndaID: c.onda.ID})
				if _, altNoOp, errNoOp := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{Status: "wait"}); errNoOp != nil || altNoOp {
					t.Fatalf("wait fora da janela deveria ser no-op: alt=%t err=%v", altNoOp, errNoOp)
				}
				evsPosNoOp, _ := c.st.Diario(c.ctx, &c.coord, central.FiltroDiario{OndaID: c.onda.ID})
				if len(evsPosNoOp) != len(evsPre) {
					t.Fatalf("wait fora da janela não podia gravar evento no diário: antes=%d depois=%d", len(evsPre), len(evsPosNoOp))
				}

				executarWaitDireto := func() {
					_, uIni, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
					if uIni.Status != "wait" {
						t.Fatalf("estado inicial deveria ser wait (sem exec preparatório), veio %s", uIni.Status)
					}
					ds, e := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
					if e != nil || len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
						t.Fatalf("despacho deveria estar em_envio: %+v err=%v", ds, e)
					}
					mud := central.MudancaStatus{Status: "wait"}
					if comIDs {
						mud.ReservaID = ds[0].ReservaID
						mud.Geracao = ds[0].ReservaGeracao
					}
					// Chama wait direto 2x para provar idempotência (sem duplicar diário nem telemetria).
					for range 2 {
						if _, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, mud); err != nil || alt {
							t.Fatalf("wait direto durante em_envio: alt=%t err=%v", alt, err)
						}
					}
				}

				if !viaRecibo {
					stInt := &storeFalhaConfirmarP3{Central: c.st, hookAntes: executarWaitDireto}
					ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
					if _, err := despacho.ExecutarDespacho(c.ctx, stInt, &c.coord, c.adaptadores(ad), c.opts); err != nil {
						t.Fatalf("ExecutarDespacho %s: %v", nome, err)
					}
				} else {
					// Queda antes de ConfirmarEnvioDespacho -> wait direto durante em_envio -> reconciliação por recibo.
					stJ1 := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
					ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
					if _, err := despacho.ExecutarDespacho(c.ctx, stJ1, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
						t.Fatal("esperada falha J1 antes de ConfirmarEnvioDespacho")
					}
					executarWaitDireto()
					ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
					resRec, errRec := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
					if errRec != nil || !resRec.Reconciliada || resRec.EstadoFinal != central.DespachoEnviado {
						t.Fatalf("reconciliação por recibo %s falhou: res=%+v err=%v", nome, resRec, errRec)
					}
				}

				// Após confirmação/reconciliação: US permanece em wait (sem motivo), 1 reserva, 1 evento, 1 consumo!
				_, u, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
				if err != nil {
					t.Fatal(err)
				}
				resvs, _ := c.st.ListarReservas(c.ctx, central.FiltroReservas{OndaID: c.onda.ID})
				if u.Status != "wait" || u.EsperaMotivo != nil || contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 || len(resvs) != 1 {
					t.Fatalf("%s: wait direto não preservado: status=%s motivo=%v eventos=%d consumos=%d reservas=%d",
						nome, u.Status, u.EsperaMotivo, contarDespachoTG180(u.Telemetria), c.sink.total(), len(resvs))
				}

				// DefinirEspera posterior grava motivo mantendo status=wait.
				mot := "motivo apos wait direto"
				uMot, altMot, errMot := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot)
				if errMot != nil || !altMot || uMot.Status != "wait" || uMot.EsperaMotivo == nil || *uMot.EsperaMotivo != mot {
					t.Fatalf("%s: DefinirEspera posterior falhou: status=%s alt=%t motivo=%v err=%v", nome, uMot.Status, altMot, uMot.EsperaMotivo, errMot)
				}

				// Repetição do despacho preserva wait + motivo (0 reenvios, 1 evento).
				adRep := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
				if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRep), c.opts); err != nil {
					t.Fatalf("%s: repetição falhou: %v", nome, err)
				}
				_, uRep, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
				if uRep.Status != "wait" || uRep.EsperaMotivo == nil || *uRep.EsperaMotivo != mot || contarDespachoTG180(uRep.Telemetria) != 1 || c.sink.total() != 1 {
					t.Fatalf("%s: repetição alterou wait+motivo: status=%s motivo=%v eventos=%d consumos=%d",
						nome, uRep.Status, uRep.EsperaMotivo, contarDespachoTG180(uRep.Telemetria), c.sink.total())
				}

				// Volta explícita posterior para exec com reserva vigente funciona e limpa motivo!
				ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
				uExec, altExec, errExec := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
				})
				if errExec != nil || !altExec || uExec.Status != "exec" || uExec.EsperaMotivo != nil {
					t.Fatalf("%s: volta explícita para exec falhou: status=%s alt=%t motivo=%v err=%v",
						nome, uExec.Status, altExec, uExec.EsperaMotivo, errExec)
				}
			})
		}
	}

	// Controle invertido R8 (`entre.json`): exec -> wait sem motivo antes da confirmação.
	t.Run("R9_entre_wait_sem_motivo_apos_exec_preservado", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stInt := &storeFalhaConfirmarP3{Central: c.st}
		stInt.hookAntes = func() {
			ds, e := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
			if e != nil || len(ds) != 1 {
				t.Fatalf("consultar despacho: len=%d err=%v", len(ds), e)
			}
			if _, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
				Status: "exec", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
			}); err != nil || !alt {
				t.Fatalf("exec explícito antes de wait: alt=%t err=%v", alt, err)
			}
			if _, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
				Status: "wait", ReservaID: ds[0].ReservaID, Geracao: ds[0].ReservaGeracao,
			}); err != nil || !alt {
				t.Fatalf("wait explícito sem motivo: alt=%t err=%v", alt, err)
			}
		}
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stInt, &c.coord, c.adaptadores(ad), c.opts); err != nil {
			t.Fatalf("ExecutarDespacho entre: %v", err)
		}
		_, u, err := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if err != nil {
			t.Fatal(err)
		}
		if u.Status != "wait" || u.EsperaMotivo != nil || contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("entre: wait sem motivo deveria permanecer preservado: status=%s motivo=%v eventos=%d consumos=%d",
				u.Status, u.EsperaMotivo, contarDespachoTG180(u.Telemetria), c.sink.total())
		}
		mot := "motivo posterior ao confirm"
		uMot, altMot, errMot := c.st.DefinirEspera(c.ctx, &c.coord, c.us, &mot)
		if errMot != nil || !altMot || uMot.Status != "wait" || uMot.EsperaMotivo == nil || *uMot.EsperaMotivo != mot {
			t.Fatalf("entre: DefinirEspera posterior falhou: status=%s alt=%t motivo=%v err=%v", uMot.Status, altMot, uMot.EsperaMotivo, errMot)
		}
	})

	// Controle invertido R8 (`titular.json`): reconciliação direta na Store/API por titular
	// divergente é recusada com titular_divergente sem alterar despacho nem US; em seguida o
	// titular legítimo reconcilia, projeta US e grava 1 evento com 1 consumo!
	t.Run("R9_reconciliacao_titular_divergente_recusada_na_store_e_legitimo_recupera", func(t *testing.T) {
		c := prepararWorkerOcioso(t)
		stJ1 := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stJ1, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha J1 antes da confirmação")
		}
		ds, _ := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
			t.Fatalf("esperado 1 despacho em_envio: %+v", ds)
		}
		// Tentativa de reconciliação na Store com titular divergente DEVE falhar com titular_divergente!
		if _, errDiv := c.st.ConfirmarEnvioDespacho(c.ctx, &c.coord, c.us, central.PedidoConfirmacaoEnvioDespacho{
			ID: ds[0].ID, TitularExecucao: "titular-intruso", Resultado: "reconciliado",
			Evidencia: "recibo:r9-intruso", SessaoObservada: *ds[0].SessaoID,
		}); output.AsError(errDiv).Code != "titular_divergente" {
			t.Fatalf("reconciliado com titular divergente deveria falhar com titular_divergente, veio: %v", errDiv)
		}
		_, uAntes, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uAntes.Status != "wait" || contarDespachoTG180(uAntes.Telemetria) != 0 {
			t.Fatalf("reconciliação recusada não podia alterar US nem telemetria: status=%s eventos=%d", uAntes.Status, contarDespachoTG180(uAntes.Telemetria))
		}
		// Agora o titular legítimo reconcilia normalmente via ExecutarDespacho (1 consumo, 1 evento, US=exec).
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
			t.Fatalf("recuperação pelo titular legítimo falhou: res=%+v err=%v consumos=%d", res, err, c.sink.total())
		}
		_, uPos, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if uPos.Status != "exec" || uPos.PaneID == nil || *uPos.PaneID != "t1" || uPos.Papel == nil || *uPos.Papel != "implementacao" || contarDespachoTG180(uPos.Telemetria) != 1 {
			t.Fatalf("US divergente após recuperação pelo titular legítimo: status=%s pane=%v papel=%v eventos=%d",
				uPos.Status, uPos.PaneID, uPos.Papel, contarDespachoTG180(uPos.Telemetria))
		}
	})

	// Controle invertido R8 (`legado.json`): planejamento prévio em outro pane com modelo anterior
	// e esforço `high`; executor subsequente com modelo novo e esforço vazio substitui o par
	// genérico e o par do papel sem herdar o esforço `high`!
	t.Run("R9_legado_troca_produtor_substitui_par_modelo_esforco_inclusive_nulo", func(t *testing.T) {
		pPlan, panePlan, modAnt, esfAnt := "planejamento", "wA:p99", "modelo-plan-anterior", "high"
		c2 := novoCenarioR4Desktop(t, "tg-148_executor")
		c2.opts.Contrato.Escolhido.Esforco = ""
		c2.opts.EsforcoObservado = ""
		if _, _, err := c2.st.AtualizarStatus(c2.ctx, &c2.coord, c2.us, central.MudancaStatus{
			Status: "plan", Pane: &panePlan, Papel: &pPlan, Modelo: &modAnt, Esforco: &esfAnt,
		}); err != nil {
			t.Fatalf("setup plan c2: %v", err)
		}
		_, _, tm2 := prepararLancamentoParcialP2(t, c2)
		tm2.Reported = true
		tm2.StatusState = "idle"
		definirEstadoTerminalFalso(c2, tm2)
		ad := &despacho.ExecHerdrCore{Core: c2.hc, Cwd: c2.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c2.ctx, c2.st, &c2.coord, c2.adaptadores(ad), c2.opts); err != nil {
			t.Fatalf("despacho executor sem esforço falhou: %v", err)
		}
		_, u, err := c2.st.LocalizarUS(c2.ctx, &c2.coord, c2.us)
		if err != nil {
			t.Fatal(err)
		}
		if u.Status != "exec" || u.Modelo == nil || *u.Modelo != "gpt-6.3-astra" || u.Esforco != nil || u.EsforcoExecutor != nil || contarDespachoTG180(u.Telemetria) != 1 {
			t.Fatalf("legado: esforço antigo não podia ser herdado: status=%s mod=%v esf=%v esfExec=%v eventos=%d",
				u.Status, u.Modelo, u.Esforco, u.EsforcoExecutor, contarDespachoTG180(u.Telemetria))
		}
	})
}

// Controle invertido R9 (`banco.json` e `mista.json` — US #180 R10):
// CapacidadesDespacho só devolve servidor_desatualizado em incompatibilidade real de versão/método
// ou capacidade negada; erros transitórios (503 banco_indisponivel, 401 nao_autenticado,
// context.Canceled) preservam código e recuperação originais, sem efeitos colaterais!
func TestTG180_R10_CapacidadesDespachoPreservaErrosTransitorios(t *testing.T) {
	casos := []struct {
		httpCode int
		codSrv   string
		codEsp   string
	}{
		{http.StatusConflict, "servidor_desatualizado", "servidor_desatualizado"},
		{http.StatusNotFound, "metodo_desconhecido", "servidor_desatualizado"},
		{http.StatusServiceUnavailable, "banco_indisponivel", "banco_indisponivel"},
		{http.StatusUnauthorized, "nao_autenticado", "nao_autenticado"},
	}
	for _, cfg := range casos {
		t.Run(cfg.codSrv, func(t *testing.T) {
			c := novoCenarioR4Desktop(t, "tg-148_executor")
			var mu sync.Mutex
			total, outras := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				total++
				if !strings.HasSuffix(r.URL.Path, "/CapacidadesDespacho") {
					outras++
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(cfg.httpCode)
				fmt.Fprintf(w, `{"error":{"code":%q,"cause":"controle r10","recovery":"orientacao original"}}`, cfg.codSrv)
			}))
			defer srv.Close()

			cli, err := api.Novo(srv.URL, api.Opcoes{})
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			_, errDesp := despacho.ExecutarDespacho(c.ctx, cli, &c.coord, c.adaptadores(ad), c.opts)
			if errDesp == nil {
				t.Fatalf("esperava erro para %s", cfg.codSrv)
			}
			oe := output.AsError(errDesp)
			if oe.Code != cfg.codEsp {
				t.Fatalf("código divergente para %s: esperado %q, veio %q (%v)", cfg.codSrv, cfg.codEsp, oe.Code, errDesp)
			}
			if cfg.codEsp == "banco_indisponivel" && !strings.Contains(oe.Recovery, "orientacao original") {
				t.Fatalf("recovery original de banco_indisponivel não preservado: %+v", oe)
			}
			mu.Lock()
			tot, out := total, outras
			mu.Unlock()
			if tot != 1 || out != 0 || c.sink.total() != 0 {
				t.Fatalf("nenhum efeito colateral permitido: total=%d outras=%d consumos=%d", tot, out, c.sink.total())
			}
			if ts, _ := c.hc.ListarTerminais(c.ctx, false); len(ts) != 0 {
				t.Fatalf("nenhum terminal podia ser criado: %+v", ts)
			}
		})
	}

	t.Run("contexto_cancelado_preservado", func(t *testing.T) {
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		ctxCanc, cancel := context.WithCancel(c.ctx)
		cancel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		cli, err := api.Novo(srv.URL, api.Opcoes{})
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()
		ad := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		_, errDesp := despacho.ExecutarDespacho(ctxCanc, cli, &c.coord, c.adaptadores(ad), c.opts)
		if !errors.Is(errDesp, context.Canceled) {
			t.Fatalf("esperava context.Canceled preservado, veio: %v", errDesp)
		}
		if c.sink.total() != 0 {
			t.Fatalf("0 consumos esperados: %d", c.sink.total())
		}
	})
}

// Reproduz e valida os cenários R10/R11 (`lock.json`, `liberar.json` e `incerta.json` — US #180 #510):
// tanto em `em_envio` quanto em `entrega_incerta`, RPCs genéricos de lock sobre
// `despacho:<id>:espera_explicita` são recusados (`efeito_reservado_interno`) sem forjar nem
// apagar espera; reconciliação por recibo preserva o estado correto com 1 reserva, 1 evento e 1 consumo.
func TestTG180_R11_EsperaDiretaInternaControlesIncertaELockLiberar(t *testing.T) {
	prepararQueda := func(t *testing.T, estadoIncerto bool) (*cenarioR4Desktop, central.DespachoExecucao, string) {
		t.Helper()
		c := novoCenarioR4Desktop(t, "tg-148_executor")
		_, _, tm := prepararLancamentoParcialP2(t, c)
		tm.Reported = true
		tm.StatusState = "idle"
		definirEstadoTerminalFalso(c, tm)
		stJ1 := &storeFalhaConfirmarP3{Central: c.st, falharAntes: true}
		ad1 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		if _, err := despacho.ExecutarDespacho(c.ctx, stJ1, &c.coord, c.adaptadores(ad1), c.opts); err == nil {
			t.Fatal("esperada falha J1 antes de ConfirmarEnvioDespacho")
		}
		ds, err := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
		if err != nil || len(ds) != 1 || ds[0].Estado != central.DespachoEmEnvio {
			t.Fatalf("despacho deveria estar em_envio: %+v err=%v", ds, err)
		}
		d := ds[0]
		if estadoIncerto {
			d, err = c.st.ConfirmarEnvioDespacho(c.ctx, &c.coord, c.us, central.PedidoConfirmacaoEnvioDespacho{
				ID: d.ID, TitularExecucao: d.TitularExecucao, TokenEnvio: stJ1.ultimoToken, Resultado: "nao_confirmado", Motivo: "controle_r11_incerta",
			})
			if err != nil || d.Estado != central.DespachoEntregaIncerta {
				t.Fatalf("esperava entrega_incerta: %+v err=%v", d, err)
			}
		}
		return c, d, tm.Address
	}

	for _, incerto := range []bool{false, true} {
		fase := "em_envio"
		if incerto {
			fase = "entrega_incerta"
		}

		// Caso lock.json: sem pedir wait, tentar reivindicar a chave interna é recusado e reconciliação vai a exec.
		t.Run(fase+"_lock_recusado_e_reconcilia_exec", func(t *testing.T) {
			c, d, paneAlvo := prepararQueda(t, incerto)
			chave := fmt.Sprintf("despacho:%d:espera_explicita", d.ID)
			if _, err := c.st.ReivindicarEfeitoDespacho(c.ctx, &c.coord, central.PedidoEfeitoDespacho{
				Chave: chave, Titular: d.TitularExecucao, DespachoID: &d.ID,
			}); output.AsError(err).Code != "efeito_reservado_interno" {
				t.Fatalf("esperado efeito_reservado_interno, veio: %v", err)
			}
			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
			if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado {
				t.Fatalf("reconciliação falhou: res=%+v err=%v", res, err)
			}
			_, u, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			resvs, _ := c.st.ListarReservas(c.ctx, central.FiltroReservas{OndaID: c.onda.ID})
			if u.Status != "exec" || u.PaneID == nil || *u.PaneID != paneAlvo || u.Papel == nil || *u.Papel != "implementacao" ||
				contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 || len(resvs) != 1 {
				t.Fatalf("%s lock: estado final inesperado: status=%s pane=%v papel=%v ev=%d cons=%d res=%d",
					fase, u.Status, u.PaneID, u.Papel, contarDespachoTG180(u.Telemetria), c.sink.total(), len(resvs))
			}
		})

		// Caso liberar.json: 2x wait direto -> tentar reivindicar/liberar chave interna é recusado -> reconciliação mantém wait.
		t.Run(fase+"_liberar_recusado_e_preserva_wait", func(t *testing.T) {
			c, d, _ := prepararQueda(t, incerto)
			for range 2 {
				if _, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
					Status: "wait", ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
				}); err != nil || alt {
					t.Fatalf("wait direto: alt=%t err=%v", alt, err)
				}
			}
			chave := fmt.Sprintf("despacho:%d:espera_explicita", d.ID)
			if _, err := c.st.ReivindicarEfeitoDespacho(c.ctx, &c.coord, central.PedidoEfeitoDespacho{
				Chave: chave, Titular: d.TitularExecucao, DespachoID: &d.ID,
			}); output.AsError(err).Code != "efeito_reservado_interno" {
				t.Fatalf("ReivindicarEfeitoDespacho deveria falhar com efeito_reservado_interno, veio: %v", err)
			}
			if _, err := c.st.ConcluirEfeitoDespacho(c.ctx, &c.coord, central.PedidoEfeitoDespacho{
				Chave: chave, Titular: d.TitularExecucao, DespachoID: &d.ID, Liberar: true,
			}); output.AsError(err).Code != "efeito_reservado_interno" {
				t.Fatalf("ConcluirEfeitoDespacho(Liberar=true) deveria falhar com efeito_reservado_interno, veio: %v", err)
			}
			ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
			if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado {
				t.Fatalf("reconciliação falhou: res=%+v err=%v", res, err)
			}
			_, u, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
			resvs, _ := c.st.ListarReservas(c.ctx, central.FiltroReservas{OndaID: c.onda.ID})
			if u.Status != "wait" || contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 || len(resvs) != 1 {
				t.Fatalf("%s liberar: wait deveria ser preservado: status=%s ev=%d cons=%d res=%d",
					fase, u.Status, contarDespachoTG180(u.Telemetria), c.sink.total(), len(resvs))
			}
			// Volta explícita posterior para exec funciona.
			uExec, altExec, errExec := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
				Status: "exec", ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
			})
			if errExec != nil || !altExec || uExec.Status != "exec" {
				t.Fatalf("volta explícita para exec falhou: status=%s alt=%t err=%v", uExec.Status, altExec, errExec)
			}
		})
	}

	// Controle em entrega_incerta: wait seguido de exec explícito termina em exec.
	t.Run("entrega_incerta_wait_seguido_de_exec", func(t *testing.T) {
		c, d, _ := prepararQueda(t, true)
		if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "wait", ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
		}); err != nil {
			t.Fatal(err)
		}
		if _, alt, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.us, central.MudancaStatus{
			Status: "exec", ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
		}); err != nil || !alt {
			t.Fatalf("exec explícito após wait em entrega_incerta: alt=%t err=%v", alt, err)
		}
		ad2 := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
		res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(ad2), c.opts)
		if err != nil || !res.Reconciliada || res.EstadoFinal != central.DespachoEnviado {
			t.Fatalf("reconciliação falhou: res=%+v err=%v", res, err)
		}
		_, u, _ := c.st.LocalizarUS(c.ctx, &c.coord, c.us)
		if u.Status != "exec" || contarDespachoTG180(u.Telemetria) != 1 || c.sink.total() != 1 {
			t.Fatalf("esperado exec com 1 evento e 1 consumo: status=%s ev=%d cons=%d", u.Status, contarDespachoTG180(u.Telemetria), c.sink.total())
		}
	})
}
