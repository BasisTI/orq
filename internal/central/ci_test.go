package central_test

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
)

func TestCIObservacaoAssinantesReconciliacaoEMetricas(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	relogio := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return relogio }

	mrURL := "https://gitlab.example/basis/app/-/merge_requests/42"
	shaA := "aaaaaaaa11111111aaaaaaaa11111111aaaaaaaa"
	shaB := "bbbbbbbb22222222bbbbbbbb22222222bbbbbbbb"

	// Dois assinantes na mesma MR compartilham o observador.
	a1, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{
		MRURL:       mrURL,
		Assinante:   "coord-a",
		Coordenador: "coord-a",
		PaneID:      "pane-1",
	})
	if err != nil {
		t.Fatalf("AssinarCI a1: %v", err)
	}
	if a1.Forja != central.ForjaGitLab || a1.Projeto != "basis/app" || a1.MRIID != 42 || !a1.Ativa {
		t.Fatalf("assinatura a1 inesperada: %+v", a1)
	}
	a2, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{
		MRURL:            mrURL,
		Assinante:        "coord-b",
		Coordenador:      "coord-b",
		PaneID:           "pane-2",
		JobsObrigatorios: "check-quality",
	})
	if err != nil {
		t.Fatalf("AssinarCI a2: %v", err)
	}
	if a2.JobsObrigatorios != "check-quality" {
		t.Fatalf("jobs_obrigatorios = %q", a2.JobsObrigatorios)
	}

	criadaEm := "2026-12-13T17:58:00Z"
	iniciadaEm := "2026-12-13T17:58:45Z" // 45s de fila
	obs, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:              mrURL,
		SHA:                shaA,
		PipelineID:         200,
		PipelineSource:     "merge_request_event",
		PipelineStatus:     "running",
		PipelineURL:        "https://gitlab.example/basis/app/-/pipelines/200",
		EstadoAceite:       central.EstadoAceitePendente,
		PipelineCriadaEm:   &criadaEm,
		PipelineIniciadaEm: &iniciadaEm,
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}
	if obs.FilaS == nil || *obs.FilaS != 45 {
		t.Fatalf("fila_s = %v, quer 45", obs.FilaS)
	}

	// Emite sinal da tentativa 1 de check-quality -> ambos assinantes recebem 1 aviso.
	relogio = time.Date(2026, 12, 13, 18, 1, 0, 0, time.UTC) // 180s após criação
	motivo := "script_failure"
	sig1, criado, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     200,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            shaA,
		Job:            "check-quality",
		JobID:          601,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
		WebURL:         "https://gitlab.example/basis/app/-/jobs/601",
	})
	if err != nil || !criado {
		t.Fatalf("RegistrarSinalCI t1: criado=%v err=%v", criado, err)
	}
	if !sig1.DiagnosticoAntecipado || sig1.Aceite {
		t.Fatalf("invariante quebrada: %+v", sig1)
	}

	// Reconciliação após reinício: registrar de novo a mesma tentativa NÃO cria duplicata.
	sig1Dup, criadoDup, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     200,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            shaA,
		Job:            "check-quality",
		JobID:          601,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	})
	if err != nil || criadoDup || sig1Dup.ID != sig1.ID {
		t.Fatalf("reconciliação falhou: criado=%v id=%d (quer %d) err=%v", criadoDup, sig1Dup.ID, sig1.ID, err)
	}

	avisos, err := st.AvisosCIPendentes(ctx)
	if err != nil {
		t.Fatalf("AvisosCIPendentes: %v", err)
	}
	if len(avisos) != 2 {
		t.Fatalf("esperado 2 avisos (coord-a e coord-b), veio %d", len(avisos))
	}
	for _, av := range avisos {
		if err := st.MarcarAvisoCIEntregue(ctx, av.Sinal.ID, av.Assinante); err != nil {
			t.Fatalf("MarcarAvisoCIEntregue: %v", err)
		}
	}
	// Após marcar entregue, não há mais pendentes.
	avisos, err = st.AvisosCIPendentes(ctx)
	if err != nil || len(avisos) != 0 {
		t.Fatalf("esperado 0 avisos pendentes após entrega, veio %d err=%v", len(avisos), err)
	}

	// Outro job ("build-extra") só casa com coord-a (coord-b filtrou check-quality).
	_, criadoBuild, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     200,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            shaA,
		Job:            "build-extra",
		JobID:          602,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	})
	if err != nil || !criadoBuild {
		t.Fatalf("RegistrarSinalCI build-extra: criado=%v err=%v", criadoBuild, err)
	}
	avisos, err = st.AvisosCIPendentes(ctx)
	if err != nil || len(avisos) != 1 || avisos[0].Assinante != "coord-a" {
		t.Fatalf("esperado 1 aviso apenas para coord-a, veio %+v err=%v", avisos, err)
	}
	_ = st.MarcarAvisoCIEntregue(ctx, avisos[0].Sinal.ID, avisos[0].Assinante)

	// Nova tentativa válida (tentativa 2) de check-quality emite novo aviso para ambos assinantes.
	sig2, criado2, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     200,
		PipelineStatus: "failed",
		PipelineSource: "merge_request_event",
		SHA:            shaA,
		Job:            "check-quality",
		JobID:          603,
		Tentativa:      2,
		Status:         "failed",
		FailureReason:  &motivo,
	})
	if err != nil || !criado2 || sig2.Tentativa != 2 {
		t.Fatalf("RegistrarSinalCI t2: criado=%v sig=%+v err=%v", criado2, sig2, err)
	}
	avisos, err = st.AvisosCIPendentes(ctx)
	if err != nil || len(avisos) != 2 {
		t.Fatalf("esperado 2 avisos na tentativa 2, veio %d err=%v", len(avisos), err)
	}

	// Push novo (shaB) torna a observação pendente de shaA obsoleta e impede entrega de avisos obsoletos.
	finA := "2026-12-13T18:03:00Z" // 300s após criação
	_, err = st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                mrURL,
		SHA:                  shaA,
		PipelineID:           200,
		PipelineSource:       "merge_request_event",
		PipelineStatus:       "failed",
		EstadoAceite:         central.EstadoAceitePendente,
		PipelineFinalizadaEm: &finA,
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI finA: %v", err)
	}
	criadaB := "2026-12-13T18:04:00Z"
	iniciadaB := "2026-12-13T18:04:15Z"   // 15s fila
	finalizadaB := "2026-12-13T18:06:00Z" // 120s total
	_, err = st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                mrURL,
		SHA:                  shaB,
		PipelineID:           201,
		PipelineSource:       "merge_request_event",
		PipelineStatus:       "success",
		EstadoAceite:         central.EstadoAceiteAceita,
		CheckQualityStatus:   "success",
		PipelineCriadaEm:     &criadaB,
		PipelineIniciadaEm:   &iniciadaB,
		PipelineFinalizadaEm: &finalizadaB,
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI shaB: %v", err)
	}
	// Os avisos pendentes de shaA (agora obsoleta) não são mais entregues.
	avisos, err = st.AvisosCIPendentes(ctx)
	if err != nil || len(avisos) != 0 {
		t.Fatalf("avisos de SHA obsoleto não deveriam ser entregues: %+v err=%v", avisos, err)
	}

	// Conferir métricas agregadas.
	met, err := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitLab, Projeto: "basis/app"})
	if err != nil {
		t.Fatalf("ConsultarMetricasCI: %v", err)
	}
	if met.Resumo.TotalObservacoes != 2 || met.Resumo.Aceitas != 1 || met.Resumo.Obsoletas != 1 || met.Resumo.TotalSinais != 3 {
		t.Fatalf("resumo inesperado: %+v", met.Resumo)
	}
	// Fila média = (45 + 15) / 2 = 30s; Fila max = 45s.
	if met.Resumo.FilaMediaS == nil || *met.Resumo.FilaMediaS != 30 || met.Resumo.FilaMaxS == nil || *met.Resumo.FilaMaxS != 45 {
		t.Fatalf("métricas de fila inesperadas: media=%v max=%v", met.Resumo.FilaMediaS, met.Resumo.FilaMaxS)
	}
	// Primeira falha obrigatória na pipeline 200: 18:01:00 - 17:58:00 = 180s.
	if met.Resumo.PrimeiraFalhaMediaS == nil || *met.Resumo.PrimeiraFalhaMediaS != 180 {
		t.Fatalf("primeira_falha_media_s = %v, quer 180", met.Resumo.PrimeiraFalhaMediaS)
	}
	// Duração total média = (300 + 120) / 2 = 210s.
	if met.Resumo.DuracaoTotalMediaS == nil || *met.Resumo.DuracaoTotalMediaS != 210 {
		t.Fatalf("duracao_total_media_s = %v, quer 210", met.Resumo.DuracaoTotalMediaS)
	}
}
