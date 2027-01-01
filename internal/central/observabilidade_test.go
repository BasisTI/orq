package central_test

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestObservabilidadeTelemetriaEstatisticasEPapeis(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	agora := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	bruno, err := st.GarantirUsuario(ctx, "bruno", "Bruno")
	if err != nil {
		t.Fatal(err)
	}
	gerente, err := st.GarantirUsuario(ctx, "gerente", "Gerente")
	if err != nil {
		t.Fatal(err)
	}
	gerente.Gerente = true

	ctxAna := central.ComUsuario(ctx, ana)
	ctxBruno := central.ComUsuario(ctx, bruno)
	ctxGer := central.ComUsuario(ctx, gerente)

	// Ana cria uma onda no projeto "alpha" e registra revisão + envio de worker + telemetria de daemon.
	cAna, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-ana", Pane: "%10", Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	oAna, err := st.CriarOnda(ctxAna, cAna, central.NovaOnda{
		Titulo: "Onda Ana",
		Ate:    "merge",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "alpha", Ref: 101}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarRevisao(ctxAna, &cAna, refs.US{Projeto: "alpha", Ref: 101}, central.NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Achados:   &central.AchadosRevisao{Bloqueante: 0, Serio: 1, Menor: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegistrarEnvioWorker(ctxAna, central.EnvioWorkerEvento{
		OndaID:    oAna.ID,
		Backend:   "herdr",
		Harness:   "agy",
		Sinal:     "entregue",
		OK:        true,
		DuracaoMs: 120,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegistrarEnvioWorker(ctxAna, central.EnvioWorkerEvento{
		OndaID:    oAna.ID,
		Backend:   "herdr",
		Harness:   "agy",
		Sinal:     "nao_confirmado",
		OK:        false,
		DuracaoMs: 250,
	}); err != nil {
		t.Fatal(err)
	}

	// Reporte de daemon da Ana (testa idempotência por instancia_uid + seq)
	rep := central.ReporteTelemetriaDaemon{
		InstanciaUID: "inst-ana-1",
		Seq:          1,
		Versao:       "1.0.0",
		Erros:        map[string]int64{"herdr": 2, "ci": 1},
		Integracoes: []central.DeltaIntegracaoDaemon{
			{Integracao: "herdr", Resultado: "ok", Chamadas: 5, SomaSegundos: 1.5, Buckets: []int64{1, 2, 2, 0, 0, 0, 0, 0, 0, 0, 0}},
		},
	}
	if err := st.ReportarTelemetriaDaemon(ctxAna, rep); err != nil {
		t.Fatal(err)
	}
	// Retry idêntico (mesmo instancia_uid + seq=1) não pode duplicar contagens!
	if err := st.ReportarTelemetriaDaemon(ctxAna, rep); err != nil {
		t.Fatal(err)
	}

	// Bruno cria onda no projeto "beta"
	cBruno, err := st.RegistrarCoord(ctxBruno, central.Registro{Nome: "c-bruno", Pane: "%20", Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	oBruno, err := st.CriarOnda(ctxBruno, cBruno, central.NovaOnda{
		Titulo: "Onda Bruno",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "beta", Ref: 202}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RegistrarEnvioWorker(ctxBruno, central.EnvioWorkerEvento{
		OndaID:    oBruno.ID,
		Backend:   "hc",
		Harness:   "codex",
		Sinal:     "sumiu",
		OK:        false,
		DuracaoMs: 80,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Coleta global para Prometheus
	snap, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.OndasAtivas["alpha"] != 1 || snap.OndasAtivas["beta"] != 1 {
		t.Fatalf("OndasAtivas = %+v", snap.OndasAtivas)
	}
	if snap.WorkerEnvios[central.ChaveWorkerEnvio{Backend: "herdr", Sinal: "entregue"}] != 1 ||
		snap.WorkerEnvios[central.ChaveWorkerEnvio{Backend: "herdr", Sinal: "nao_confirmado"}] != 1 ||
		snap.WorkerEnvios[central.ChaveWorkerEnvio{Backend: "hc", Sinal: "sumiu"}] != 1 {
		t.Fatalf("WorkerEnvios = %+v", snap.WorkerEnvios)
	}
	if snap.DaemonReinicios != 1 {
		t.Fatalf("DaemonReinicios = %d, queria 1", snap.DaemonReinicios)
	}
	if snap.DaemonErros["herdr"] != 2 || snap.DaemonErros["ci"] != 1 {
		t.Fatalf("DaemonErros = %+v (idempotência falhou se duplicou)", snap.DaemonErros)
	}
	if h := snap.DaemonIntegracoes[central.ChaveIntegracao{Integracao: "herdr", Resultado: "ok"}]; h == nil || h.Count != 5 {
		t.Fatalf("DaemonIntegracoes herdr/ok = %+v, queria Count=5", h)
	}

	// 2. Isolamento Desenvolvedor (Ana só vê alpha e seus 2 envios; Bruno só vê beta e seu 1 envio)
	relAna, err := st.ConsultarEstatisticasConsolidadas(ctxAna, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if relAna.Global {
		t.Fatalf("Desenvolvedor não deve ter Global=true")
	}
	if relAna.Saude.OndasAtivas != 1 || relAna.Saude.WorkerEnviosTotal != 2 || relAna.Saude.WorkerEnviosFalha != 1 {
		t.Fatalf("relAna.Saude = %+v", relAna.Saude)
	}
	if relAna.Qualidade.AprovacoesPrimeiraRodada != 1 || relAna.Qualidade.TaxaPrimeiraRodadaPct == nil || *relAna.Qualidade.TaxaPrimeiraRodadaPct != 100.0 {
		t.Fatalf("relAna.Qualidade = %+v", relAna.Qualidade)
	}

	relBruno, err := st.ConsultarEstatisticasConsolidadas(ctxBruno, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if relBruno.Saude.OndasAtivas != 1 || relBruno.Saude.WorkerEnviosTotal != 1 || relBruno.Qualidade.RodadasRevisao != 0 {
		t.Fatalf("relBruno vazou dados de outro dono: %+v", relBruno)
	}

	// 3. Visão Gerente (vê ambas as ondas e todos os 3 envios)
	relGer, err := st.ConsultarEstatisticasConsolidadas(ctxGer, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if !relGer.Global {
		t.Fatalf("Gerente deve ter Global=true")
	}
	if relGer.Saude.OndasAtivas != 2 || relGer.Saude.WorkerEnviosTotal != 3 || relGer.Saude.WorkerEnviosFalha != 2 {
		t.Fatalf("relGer.Saude = %+v", relGer.Saude)
	}
}
