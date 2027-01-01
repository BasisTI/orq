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

func TestRegressaoB1CicloAbertoNaoEntraEmHistogramaOuPercentil(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	t0 := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	agora := t0
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c-b1", Pane: "%1", Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, central.NovaOnda{
		Titulo: "Onda B1",
		Ate:    "merge",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "beta", Ref: 10}},
	}); err != nil {
		t.Fatal(err)
	}
	usRef := refs.US{Projeto: "beta", Ref: 10}
	rod1 := 1
	papelImpl := "implementacao"
	papelRev := "revisao"

	// 1. Despacho em T0 + relatorio_disponivel em T0+45s (ciclo ainda aberto)
	t0s := t0.Format(time.RFC3339)
	t45s := t0.Add(45 * time.Second).Format(time.RFC3339)
	if _, err := st.RegistrarTelemetria(ctx, &c, usRef, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "d1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: &t0s,
	}); err != nil {
		t.Fatal(err)
	}
	agora = t0.Add(45 * time.Second)
	if _, err := st.RegistrarTelemetria(ctx, &c, usRef, central.NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "r1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: &t45s,
	}); err != nil {
		t.Fatal(err)
	}

	snap1, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rel1, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap1.USCicloDuracao) != 0 || rel1.Tempos.USCicloDuracao.Amostras != 0 {
		t.Fatalf("ciclo aberto após relatorio_disponivel não pode entrar: hist=%+v amostras=%d", snap1.USCicloDuracao, rel1.Tempos.USCicloDuracao.Amostras)
	}

	// 2. Revisão devolvida em T0+135s (ainda sem aprovação/conclusão)
	t90s := t0.Add(90 * time.Second).Format(time.RFC3339)
	t135s := t0.Add(135 * time.Second).Format(time.RFC3339)
	agora = t0.Add(90 * time.Second)
	if _, err := st.RegistrarTelemetria(ctx, &c, usRef, central.NovoEventoTelemetria{
		Tipo: "revisao_inicio", Chave: "ri1", Rodada: &rod1, Papel: &papelRev, OrigemEm: &t90s,
	}); err != nil {
		t.Fatal(err)
	}
	agora = t0.Add(135 * time.Second)
	if _, err := st.RegistrarTelemetria(ctx, &c, usRef, central.NovoEventoTelemetria{
		Tipo: "revisao_fim", Chave: "rf1", Rodada: &rod1, Papel: &papelRev, OrigemEm: &t135s,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarRevisao(ctx, &c, usRef, central.NovaRevisao{Rodada: 1, Resultado: "devolvida"}); err != nil {
		t.Fatal(err)
	}

	snap2, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rel2, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap2.USCicloDuracao) != 0 || rel2.Tempos.USCicloDuracao.Amostras != 0 {
		t.Fatalf("ciclo aberto após revisão devolvida não pode entrar: hist=%+v amostras=%d", snap2.USCicloDuracao, rel2.Tempos.USCicloDuracao.Amostras)
	}

	// 3. Aprovação real -> agora sim entra uma amostra estável (135s)
	if _, err := st.RegistrarRevisao(ctx, &c, usRef, central.NovaRevisao{Rodada: 2, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	snap3, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rel3, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap3.USCicloDuracao) != 1 || snap3.USCicloDuracao[0].Valor != 135 || rel3.Tempos.USCicloDuracao.Amostras != 1 {
		t.Fatalf("após aprovação esperava 1 amostra de 135s: hist=%+v rel=%+v", snap3.USCicloDuracao, rel3.Tempos.USCicloDuracao)
	}
}

func TestRegressaoB2RecorteProjetoEOndaConsistente(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	c1, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "%1", Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	oAlpha, err := st.CriarOnda(ctx, c1, central.NovaOnda{
		Titulo: "Onda Alpha", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "alpha", Ref: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c2", Pane: "%2", Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	oBeta, err := st.CriarOnda(ctx, c2, central.NovaOnda{
		Titulo: "Onda Beta", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "beta", Ref: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Onda mista contendo US de alpha e beta
	c3, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c3", Pane: "%3", Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	oMista, err := st.CriarOnda(ctx, c3, central.NovaOnda{
		Titulo: "Onda Mista", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "alpha", Ref: 3}, {Projeto: "beta", Ref: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Envios: 2 em oAlpha, 1 em oBeta, 1 sem vínculo (OndaID=0)
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oAlpha.ID, Backend: "herdr", Sinal: "entregue", OK: true})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oAlpha.ID, Backend: "herdr", Sinal: "nao_confirmado", OK: false})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oBeta.ID, Backend: "hc", Sinal: "sumiu", OK: false})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: 0, Backend: "herdr", Sinal: "erro_backend", OK: false})

	// Workers na onda mista: um de alpha/3 e outro de beta/4
	if _, err := st.RegistrarWorker(ctx, central.WorkerRegistro{OndaID: oMista.ID, Nome: "w-alpha", Backend: "herdr", IDNativo: "%11", US: "alpha/3", Estado: "working"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarWorker(ctx, central.WorkerRegistro{OndaID: oMista.ID, Nome: "w-beta", Backend: "herdr", IDNativo: "%12", US: "beta/4", Estado: "working"}); err != nil {
		t.Fatal(err)
	}

	// MRs e CI em ondas distintas para validar filtro de onda em CI
	mrAlpha := "https://github.com/BasisTI/alpha/pull/10"
	mrBeta := "https://github.com/BasisTI/beta/pull/20"
	if _, _, err := st.AdicionarMR(ctx, &c1, refs.US{Projeto: "alpha", Ref: 1}, mrAlpha); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AdicionarMR(ctx, &c2, refs.US{Projeto: "beta", Ref: 2}, mrBeta); err != nil {
		t.Fatal(err)
	}
	durA := int64(100)
	durB := int64(300)
	if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: "github", Projeto: "alpha", MRIID: 10, MRURL: mrAlpha, SHA: "aaa", PipelineID: 1,
		PipelineStatus: "success", EstadoAceite: "aceita", DuracaoTotalS: &durA,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: "github", Projeto: "beta", MRIID: 20, MRURL: mrBeta, SHA: "bbb", PipelineID: 2,
		PipelineStatus: "success", EstadoAceite: "aceita", DuracaoTotalS: &durB,
	}); err != nil {
		t.Fatal(err)
	}

	// Filtro Projeto="alpha": 2 envios (1 falha, sem sumiu nem erro_backend), 1 worker ativo (w-alpha, não w-beta)
	relAlpha, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if relAlpha.Saude.WorkerEnviosTotal != 2 || relAlpha.Saude.WorkerEnviosFalha != 1 || relAlpha.Saude.WorkerEnviosPorSinal["sumiu"] != 0 {
		t.Fatalf("filtro projeto=alpha misturou envios: %+v", relAlpha.Saude)
	}
	if relAlpha.Saude.WorkersAtivos != 1 {
		t.Fatalf("filtro projeto=alpha misturou workers da onda mista: ativos=%d, queria 1", relAlpha.Saude.WorkersAtivos)
	}

	// Filtro OndaID=oAlpha.ID: apenas 1 observação de CI (100s), nunca a de oBeta (300s)
	relOndaA, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{OndaID: oAlpha.ID})
	if err != nil {
		t.Fatal(err)
	}
	if relOndaA.Tempos.CIDuracao.Amostras != 1 || relOndaA.Tempos.CIDuracao.P50S == nil || *relOndaA.Tempos.CIDuracao.P50S != 100 {
		t.Fatalf("filtro onda=oAlpha misturou CI de outra onda: %+v", relOndaA.Tempos.CIDuracao)
	}
}
