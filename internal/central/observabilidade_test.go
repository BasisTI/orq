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

func TestMatrizCiclosR3B1aEB1b(t *testing.T) {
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

	c, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c-r3", Pane: "%5", Projeto: "gamma"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, central.NovaOnda{
		Titulo: "Onda Matriz Ciclos R3",
		Ate:    "merge",
		Ordem:  "livre",
		US: []refs.US{
			{Projeto: "gamma", Ref: 1}, // B1a: fluxo nativo com despacho(revisao)
			{Projeto: "gamma", Ref: 2}, // B1b: done sem revisão aprovada -> reaberta
		},
	}); err != nil {
		t.Fatal(err)
	}

	rod1 := 1
	papelImpl := "implementacao"
	papelRev := "revisao"
	tsStr := func(d time.Duration) *string {
		s := t0.Add(d).Format(time.RFC3339)
		return &s
	}

	// --- Variante B1a: fluxo nativo completo com despacho(revisao) ---
	us1 := refs.US{Projeto: "gamma", Ref: 1}
	for _, ev := range []central.NovoEventoTelemetria{
		{Tipo: "despacho", Chave: "u1-d1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(0)},
		{Tipo: "relatorio_disponivel", Chave: "u1-r1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(45 * time.Second)},
		{Tipo: "despacho", Chave: "u1-drev1", Rodada: &rod1, Papel: &papelRev, OrigemEm: tsStr(90 * time.Second)},
		{Tipo: "revisao_inicio", Chave: "u1-ri1", Rodada: &rod1, Papel: &papelRev, OrigemEm: tsStr(90 * time.Second)},
		{Tipo: "revisao_fim", Chave: "u1-rf1", Rodada: &rod1, Papel: &papelRev, OrigemEm: tsStr(135 * time.Second)},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, us1, ev); err != nil {
			t.Fatalf("RegistrarTelemetria(%s): %v", ev.Chave, err)
		}
	}
	if _, err := st.RegistrarRevisao(ctx, &c, us1, central.NovaRevisao{Rodada: 1, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	agora = t0.Add(140 * time.Second)
	snap1, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rel1, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{Projeto: "gamma"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap1.USCicloDuracao) != 1 || snap1.USCicloDuracao[0].Valor != 135 || rel1.Tempos.USCicloDuracao.Amostras != 1 || *rel1.Tempos.USCicloDuracao.P50S != 135 {
		t.Fatalf("B1a falhou (despacho de revisão excluiu ciclo aprovado): hist=%+v rel=%+v", snap1.USCicloDuracao, rel1.Tempos.USCicloDuracao)
	}

	// --- Variante B1b: ciclo 1 concluído por done (sem revisão aprovada) e depois reaberto para ciclo 2 ---
	us2 := refs.US{Projeto: "gamma", Ref: 2}
	for _, ev := range []central.NovoEventoTelemetria{
		{Tipo: "despacho", Chave: "u2-d1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(0)},
		{Tipo: "relatorio_disponivel", Chave: "u2-r1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(45 * time.Second)},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, us2, ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.AtualizarStatus(ctx, &c, us2, central.MudancaStatus{Status: "done", Forcar: true}); err != nil {
		t.Fatal(err)
	}
	snapDone, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapDone.USCicloDuracao) != 2 {
		t.Fatalf("com us2 em done esperava 2 amostras, teve %+v", snapDone.USCicloDuracao)
	}

	// Reabre us2 em exec (--forcar -> ciclo incrementa para 2) e registra despacho aberto no ciclo 2
	if _, _, err := st.AtualizarStatus(ctx, &c, us2, central.MudancaStatus{Status: "exec", Forcar: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarTelemetria(ctx, &c, us2, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "u2-c2-d1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(200 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	agora = t0.Add(210 * time.Second)
	snapReaberta, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	relReaberta, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{Projeto: "gamma"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapReaberta.USCicloDuracao) != 2 || relReaberta.Tempos.USCicloDuracao.Amostras != 2 {
		t.Fatalf("B1b falhou (reabrir US apagou ciclo 1 ou incluiu ciclo 2 aberto): hist=%+v rel=%+v", snapReaberta.USCicloDuracao, relReaberta.Tempos.USCicloDuracao)
	}

	// Variante 4: conclui o ciclo 2 de us2 -> agora entram 3 amostras (us1 c1 + us2 c1 + us2 c2)
	if _, err := st.RegistrarTelemetria(ctx, &c, us2, central.NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "u2-c2-r1", Rodada: &rod1, Papel: &papelImpl, OrigemEm: tsStr(260 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &c, us2, central.MudancaStatus{Status: "done", Forcar: true}); err != nil {
		t.Fatal(err)
	}
	agora = t0.Add(300 * time.Second)
	snapFinal, err := st.ColetarMetricasPrometheus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapFinal.USCicloDuracao) != 3 {
		t.Fatalf("após concluir ciclo 2 esperava 3 amostras, teve %+v", snapFinal.USCicloDuracao)
	}
}

func TestMatrizRecorteEstatisticasR3(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	c1, _ := st.RegistrarCoord(ctx, central.Registro{Nome: "m-c1", Pane: "%1", Projeto: "alpha"})
	oAlpha, err := st.CriarOnda(ctx, c1, central.NovaOnda{
		Titulo: "Mono Alpha", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "alpha", Ref: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := st.RegistrarCoord(ctx, central.Registro{Nome: "m-c2", Pane: "%2", Projeto: "beta"})
	oBeta, err := st.CriarOnda(ctx, c2, central.NovaOnda{
		Titulo: "Mono Beta", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "beta", Ref: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c3, _ := st.RegistrarCoord(ctx, central.Registro{Nome: "m-c3", Pane: "%3", Projeto: "alpha"})
	oMista, err := st.CriarOnda(ctx, c3, central.NovaOnda{
		Titulo: "Onda Mista", Ate: "merge", Ordem: "livre",
		US: []refs.US{{Projeto: "alpha", Ref: 3}, {Projeto: "beta", Ref: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Envios: 1 em oAlpha, 1 em oBeta, 1 na onda mista, 1 sem vínculo (onda_id=0)
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oAlpha.ID, Backend: "herdr", Sinal: "entregue", OK: true})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oBeta.ID, Backend: "hc", Sinal: "sumiu", OK: false})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: oMista.ID, Backend: "herdr", Sinal: "entregue_timeout", OK: true})
	_ = st.RegistrarEnvioWorker(ctx, central.EnvioWorkerEvento{OndaID: 0, Backend: "herdr", Sinal: "erro_backend", OK: false})

	// Workers na onda mista: 1 com us_ref="alpha/3", 1 com us_ref="beta/4", 1 sem us_ref
	_, _ = st.RegistrarWorker(ctx, central.WorkerRegistro{OndaID: oMista.ID, Nome: "w-a", Backend: "herdr", IDNativo: "%21", US: "alpha/3", Estado: "working"})
	_, _ = st.RegistrarWorker(ctx, central.WorkerRegistro{OndaID: oMista.ID, Nome: "w-b", Backend: "herdr", IDNativo: "%22", US: "beta/4", Estado: "working"})
	_, _ = st.RegistrarWorker(ctx, central.WorkerRegistro{OndaID: oMista.ID, Nome: "w-m", Backend: "herdr", IDNativo: "%23", US: "", Estado: "working"})

	// CI: ci.projeto = "BasisTI/alpha" (caminho da forja, diferente do slug Taiga "alpha") vinculado à MR de alpha/1
	mrAlpha := "https://github.com/BasisTI/alpha/pull/10"
	if _, _, err := st.AdicionarMR(ctx, &c1, refs.US{Projeto: "alpha", Ref: 1}, mrAlpha); err != nil {
		t.Fatal(err)
	}
	durA := int64(100)
	if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: "github", Projeto: "BasisTI/alpha", MRIID: 10, MRURL: mrAlpha, SHA: "aaa", PipelineID: 1,
		PipelineStatus: "success", EstadoAceite: "aceita", DuracaoTotalS: &durA,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Sem filtro: todos os 4 envios, 3 workers, 1 CI
	rGeral, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{})
	if err != nil {
		t.Fatal(err)
	}
	if rGeral.Saude.WorkerEnviosTotal != 4 || rGeral.Saude.WorkersAtivos != 3 || rGeral.Tempos.CIDuracao.Amostras != 1 {
		t.Fatalf("sem filtro inesperado: envios=%d workers=%d ci=%d", rGeral.Saude.WorkerEnviosTotal, rGeral.Saude.WorkersAtivos, rGeral.Tempos.CIDuracao.Amostras)
	}

	// 2. Onda mista sem projeto: 1 envio (entregue_timeout), 3 workers
	rMista, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{OndaID: oMista.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rMista.Saude.WorkerEnviosTotal != 1 || rMista.Saude.WorkersAtivos != 3 {
		t.Fatalf("onda mista sem projeto inesperado: envios=%d workers=%d", rMista.Saude.WorkerEnviosTotal, rMista.Saude.WorkersAtivos)
	}

	// 3. Onda mista + projeto=alpha / projeto=beta: 0 envios (nunca duplica envio sem projeto da onda mista!), 1 worker cada
	for _, proj := range []string{"alpha", "beta"} {
		rMP, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{OndaID: oMista.ID, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if rMP.Saude.WorkerEnviosTotal != 0 || rMP.Saude.WorkersAtivos != 1 {
			t.Fatalf("onda mista + projeto=%s inesperado: envios=%d (queria 0) workers=%d (queria 1)", proj, rMP.Saude.WorkerEnviosTotal, rMP.Saude.WorkersAtivos)
		}
	}

	// 4. Só projeto=alpha: 1 envio (só da onda exclusiva oAlpha), 1 worker (w-a), 1 CI (via mr+us com BasisTI/alpha!)
	rAlpha, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if rAlpha.Saude.WorkerEnviosTotal != 1 || rAlpha.Saude.WorkersAtivos != 1 || rAlpha.Tempos.CIDuracao.Amostras != 1 {
		t.Fatalf("projeto=alpha inesperado: envios=%d workers=%d ci=%d", rAlpha.Saude.WorkerEnviosTotal, rAlpha.Saude.WorkersAtivos, rAlpha.Tempos.CIDuracao.Amostras)
	}

	// 5. Combinar onda=oAlpha + projeto=alpha: preserva CI BasisTI/alpha!
	rOndaProjAlpha, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{OndaID: oAlpha.ID, Projeto: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if rOndaProjAlpha.Tempos.CIDuracao.Amostras != 1 || rOndaProjAlpha.Saude.WorkerEnviosTotal != 1 {
		t.Fatalf("onda=oAlpha + projeto=alpha perdeu CI ou envio: ci=%d envios=%d", rOndaProjAlpha.Tempos.CIDuracao.Amostras, rOndaProjAlpha.Saude.WorkerEnviosTotal)
	}

	// 6. Só projeto=beta: 1 envio (oBeta), 1 worker (w-b), 0 CI
	rBeta, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if rBeta.Saude.WorkerEnviosTotal != 1 || rBeta.Saude.WorkersAtivos != 1 || rBeta.Tempos.CIDuracao.Amostras != 0 {
		t.Fatalf("projeto=beta inesperado: envios=%d workers=%d ci=%d", rBeta.Saude.WorkerEnviosTotal, rBeta.Saude.WorkersAtivos, rBeta.Tempos.CIDuracao.Amostras)
	}
}
