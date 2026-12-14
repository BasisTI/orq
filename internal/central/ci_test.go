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

	// Pipeline 200 termina reprovada (300s após criação); push novo (shaB) invalida avisos pendentes de shaA (S2).
	finA := "2026-12-13T18:03:00Z" // 300s após criação
	_, err = st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                mrURL,
		SHA:                  shaA,
		PipelineID:           200,
		PipelineSource:       "merge_request_event",
		PipelineStatus:       "failed",
		EstadoAceite:         central.EstadoAceiteReprovada,
		PipelineFinalizadaEm: &finA,
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI finA: %v", err)
	}
	criadaB := "2026-12-13T18:04:00Z"
	iniciadaB := "2026-12-13T18:04:15Z"   // 15s fila
	finalizadaB := "2026-12-13T18:06:00Z" // 120s total
	_, err = st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                 mrURL,
		SHA:                   shaB,
		PipelineID:            201,
		PipelineSource:        "merge_request_event",
		PipelineStatus:        "success",
		EstadoAceite:          central.EstadoAceiteAceita,
		CheckQualityStatus:    "success",
		CheckQualityEvidencia: "✅ [Quality] OK: app",
		PipelineCriadaEm:      &criadaB,
		PipelineIniciadaEm:    &iniciadaB,
		PipelineFinalizadaEm:  &finalizadaB,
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
	if met.Resumo.TotalObservacoes != 2 || met.Resumo.Aceitas != 1 || met.Resumo.Reprovadas != 1 || met.Resumo.TotalSinais != 3 {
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

// Regressão B1: isolamento entre usuários sem gerência nas leituras, escritas, entregas e métricas.
func TestCIIsolamentoUsuariosAutorizacaoB1(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctxAna := central.ComUsuario(ctx, central.Usuario{ID: "ana", Nome: "Ana"})
	ctxBia := central.ComUsuario(ctx, central.Usuario{ID: "bia", Nome: "Bia"})

	mrURL := "https://gitlab.example/basis/privado/-/merge_requests/77"
	sha := "1111222233334444555566667777888899990000"

	if _, err := st.AssinarCI(ctxAna, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "ana-coord"}); err != nil {
		t.Fatalf("Ana AssinarCI: %v", err)
	}
	motivo := "script_failure"
	sigAna, criado, err := st.RegistrarSinalCI(ctxAna, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     500,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            sha,
		Job:            "check-quality",
		JobID:          701,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	})
	if err != nil || !criado {
		t.Fatalf("Ana RegistrarSinalCI: criado=%v err=%v", criado, err)
	}

	// Bia não assinou: vê 0 assinaturas, 0 sinais e 0 observações/métricas.
	if assBia, err := st.ListarAssinaturasCI(ctxBia, central.FiltroAssinaturasCI{}); err != nil || len(assBia) != 0 {
		t.Fatalf("Bia viu assinaturas: %+v err=%v", assBia, err)
	}
	if sigsBia, err := st.ListarSinaisCI(ctxBia, central.FiltroSinaisCI{}); err != nil || len(sigsBia) != 0 {
		t.Fatalf("Bia viu sinais de Ana: %+v err=%v", sigsBia, err)
	}
	if metBia, err := st.ConsultarMetricasCI(ctxBia, central.FiltroMetricasCI{}); err != nil || len(metBia.Observacoes) != 0 {
		t.Fatalf("Bia viu observações de Ana: %+v err=%v", metBia.Observacoes, err)
	}

	// Bia tenta marcar aviso de Ana como entregue -> deve falhar e não reduzir pendentes de Ana.
	if err := st.MarcarAvisoCIEntregue(ctxBia, sigAna.ID, "ana-coord"); err == nil {
		t.Fatal("Bia não deveria conseguir marcar aviso de Ana como entregue")
	}
	if err := st.RegistrarFalhaAvisoCI(ctxBia, sigAna.ID, "ana-coord", "superado: ataque"); err == nil {
		t.Fatal("Bia não deveria conseguir cancelar/falhar aviso de Ana")
	}
	pendentesAna, err := st.AvisosCIPendentes(ctxAna)
	if err != nil || len(pendentesAna) != 1 {
		t.Fatalf("pendentes de Ana alterados por Bia: %d err=%v", len(pendentesAna), err)
	}

	// Bia tenta publicar sinal para a MR que só Ana assinou -> deve falhar sem criar pendência para Ana.
	if _, _, err := st.RegistrarSinalCI(ctxBia, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     500,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            sha,
		Job:            "job-injetado",
		JobID:          777,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	}); err == nil {
		t.Fatal("Bia não deveria conseguir registrar sinal sem assinatura própria")
	}
	pendentesAna, _ = st.AvisosCIPendentes(ctxAna)
	if len(pendentesAna) != 1 {
		t.Fatalf("Bia injetou pendência para Ana: %d", len(pendentesAna))
	}

	// Mesmo que Bia também assine a mesma MR:
	// 1) Bia não consegue forjar failed/aceita sem evidência (invariante server-side B1).
	// 2) Observações/obsolescência de Bia não alteram a observação nem os avisos pendentes de Ana (B1).
	// 3) Ambos os donos recebem seu próprio aviso para o mesmo job_id 701 (S1).
	if _, err := st.AssinarCI(ctxBia, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "bia-coord"}); err != nil {
		t.Fatalf("Bia AssinarCI: %v", err)
	}
	if _, err := st.RegistrarObservacaoCI(ctxBia, central.ObservacaoCI{
		MRURL:          mrURL,
		SHA:            sha,
		PipelineID:     500,
		PipelineSource: "merge_request_event",
		PipelineStatus: "failed",
		EstadoAceite:   central.EstadoAceiteAceita,
	}); err == nil {
		t.Fatal("servidor deveria recusar pipeline_status=failed com estado_aceite=aceita")
	}
	if _, err := st.RegistrarObservacaoCI(ctxBia, central.ObservacaoCI{
		MRURL:          mrURL,
		SHA:            "dddd0000dddd0000dddd0000dddd0000dddd0000",
		PipelineID:     501,
		PipelineSource: "merge_request_event",
		PipelineStatus: "running",
		EstadoAceite:   central.EstadoAceitePendente,
	}); err != nil {
		t.Fatalf("Bia RegistrarObservacaoCI def/501: %v", err)
	}
	// Obsolescência de Bia NÃO afetou Ana!
	pendentesAna, _ = st.AvisosCIPendentes(ctxAna)
	if len(pendentesAna) != 1 || pendentesAna[0].Sinal.SHA != sha {
		t.Fatalf("obsolescência de Bia afetou pendentes de Ana: %+v", pendentesAna)
	}
	metAna, _ := st.ConsultarMetricasCI(ctxAna, central.FiltroMetricasCI{})
	if len(metAna.Observacoes) != 1 || metAna.Observacoes[0].EstadoAceite != central.EstadoAceitePendente {
		t.Fatalf("observação de Ana foi alterada por Bia: %+v", metAna.Observacoes)
	}

	// S1: Bia registra o MESMO job_id 701 no mesmo SHA/pipeline -> Bia recebe seu próprio aviso sem interferir em Ana.
	if _, criadoBia, err := st.RegistrarSinalCI(ctxBia, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     500,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            sha,
		Job:            "check-quality",
		JobID:          701,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	}); err != nil || !criadoBia {
		t.Fatalf("S1: Bia deveria criar sinal no seu escopo: criado=%v err=%v", criadoBia, err)
	}
	pendentesBia, _ := st.AvisosCIPendentes(ctxBia)
	if len(pendentesBia) != 1 || pendentesBia[0].Assinante != "bia-coord" || pendentesBia[0].Sinal.JobID != 701 {
		t.Fatalf("S1: pendentes de Bia = %+v", pendentesBia)
	}

	// S1 (reconciliação idempotente): Ana entrega ana-coord, adiciona ana-2, re-registra job 701 -> só ana-2 fica pendente.
	if err := st.MarcarAvisoCIEntregue(ctxAna, sigAna.ID, "ana-coord"); err != nil {
		t.Fatalf("Ana MarcarAvisoCIEntregue: %v", err)
	}
	if _, err := st.AssinarCI(ctxAna, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "ana-2"}); err != nil {
		t.Fatalf("Ana AssinarCI ana-2: %v", err)
	}
	if _, criadoDup, err := st.RegistrarSinalCI(ctxAna, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     500,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            sha,
		Job:            "check-quality",
		JobID:          701,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
	}); err != nil || criadoDup {
		t.Fatalf("re-registro de 701: criado=%v err=%v", criadoDup, err)
	}
	pendentesAna, _ = st.AvisosCIPendentes(ctxAna)
	if len(pendentesAna) != 1 || pendentesAna[0].Assinante != "ana-2" {
		t.Fatalf("reconciliação deveria enfileirar apenas ana-2 (sem reemitir ana-coord): %+v", pendentesAna)
	}
}

// Regressão S4 e S5: nova tentativa sem histórico (job_id 501 -> 502) deriva tentativa=2;
// duração total só é gravada em estado terminal e recalculada com fim definitivo.
func TestCISinalSemHistoricoEDuracaoTerminalS4S5(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	mrURL := "https://github.com/BasisTI/orq/pull/99"
	sha := "aaaa1111bbbb2222cccc3333dddd4444eeee5555"
	if _, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"}); err != nil {
		t.Fatal(err)
	}
	criada := "2026-12-13T12:00:00Z"
	fimParcial := "2026-12-13T12:00:10Z"
	obsPend, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                mrURL,
		SHA:                  sha,
		PipelineID:           99,
		PipelineSource:       "pull_request",
		PipelineStatus:       "running",
		EstadoAceite:         central.EstadoAceitePendente,
		PipelineCriadaEm:     &criada,
		PipelineFinalizadaEm: &fimParcial,
	})
	if err != nil {
		t.Fatal(err)
	}
	if obsPend.DuracaoTotalS != nil {
		t.Fatalf("observação pendente não deve ter duracao_total_s: %v", *obsPend.DuracaoTotalS)
	}

	motivo := "failure"
	s1, c1, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL: mrURL, PipelineID: 99, PipelineStatus: "running", PipelineSource: "pull_request",
		SHA: sha, Job: "unit", JobID: 501, Tentativa: 1, Status: "failed", FailureReason: &motivo,
	})
	if err != nil || !c1 || s1.Tentativa != 1 {
		t.Fatalf("s1 = %+v criado=%v err=%v", s1, c1, err)
	}
	// Nova execução 502 chegando com Tentativa=1 (forja só lista tentativa atual) -> deriva tentativa=2!
	s2, c2, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL: mrURL, PipelineID: 99, PipelineStatus: "failed", PipelineSource: "pull_request",
		SHA: sha, Job: "unit", JobID: 502, Tentativa: 1, Status: "failed", FailureReason: &motivo,
	})
	if err != nil || !c2 || s2.Tentativa != 2 || s2.JobID != 502 {
		t.Fatalf("s2 = %+v criado=%v err=%v", s2, c2, err)
	}
	// Reenvio idempotente de 502 não duplica.
	s2Dup, c2Dup, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL: mrURL, PipelineID: 99, PipelineStatus: "failed", PipelineSource: "pull_request",
		SHA: sha, Job: "unit", JobID: 502, Tentativa: 1, Status: "failed", FailureReason: &motivo,
	})
	if err != nil || c2Dup || s2Dup.ID != s2.ID {
		t.Fatalf("s2Dup = %+v criado=%v err=%v", s2Dup, c2Dup, err)
	}

	// Fim definitivo aos 60s recalcula duracao_total_s = 60.
	fimDef := "2026-12-13T12:01:00Z"
	obsTerm, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:                mrURL,
		SHA:                  sha,
		PipelineID:           99,
		PipelineSource:       "pull_request",
		PipelineStatus:       "failed",
		EstadoAceite:         central.EstadoAceiteReprovada,
		PipelineFinalizadaEm: &fimDef,
	})
	if err != nil {
		t.Fatal(err)
	}
	if obsTerm.DuracaoTotalS == nil || *obsTerm.DuracaoTotalS != 60 {
		t.Fatalf("duracao_total_s = %v, quer 60", obsTerm.DuracaoTotalS)
	}
}

// Regressão S4 (R4): ausência de identificação de máquina (m == 0) não permite consumir entrega
// pertencente a uma máquina específica do mesmo usuário.
func TestCIMaquinaAusenteNaoConsomeOutraMaquinaS4(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario: %v", err)
	}
	ctxAnaSemMaq := central.ComUsuario(ctx, uAna)
	ctxAnaMaqA := central.ComMaquina(ctxAnaSemMaq, central.MaquinaLocal{Chave: "maq-a-12345678", Hostname: "A"})
	ctxAnaMaqB := central.ComMaquina(ctxAnaSemMaq, central.MaquinaLocal{Chave: "maq-b-12345678", Hostname: "B"})

	mrURL := "https://gitlab.example/basis/app/-/merge_requests/88"
	sha := "aaaa8888aaaa8888aaaa8888aaaa8888aaaa8888"

	if _, err := st.AssinarCI(ctxAnaMaqA, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "coord-a"}); err != nil {
		t.Fatalf("AssinarCI maqA: %v", err)
	}
	if _, err := st.AssinarCI(ctxAnaMaqB, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "coord-b"}); err != nil {
		t.Fatalf("AssinarCI maqB: %v", err)
	}
	motivo := "script_failure"
	sigA, criado, err := st.RegistrarSinalCI(ctxAnaMaqA, central.SinalCI{
		MRURL: mrURL, PipelineID: 880, PipelineStatus: "running", PipelineSource: "merge_request_event",
		SHA: sha, Job: "unit", JobID: 501, Tentativa: 1, Status: "failed", FailureReason: &motivo,
	})
	if err != nil || !criado {
		t.Fatalf("RegistrarSinalCI maqA: criado=%v err=%v", criado, err)
	}

	// Máquina B não pode confirmar entrega de A.
	if err := st.MarcarAvisoCIEntregue(ctxAnaMaqB, sigA.ID, "coord-a"); err == nil {
		t.Fatal("máquina B não deveria confirmar entrega da máquina A")
	}
	// Mesmo usuário SEM máquina no contexto (m == 0) também NÃO pode confirmar entrega da máquina A!
	if err := st.MarcarAvisoCIEntregue(ctxAnaSemMaq, sigA.ID, "coord-a"); err == nil {
		t.Fatal("S4: usuário sem máquina no contexto não deveria consumir entrega da máquina A")
	}
	if err := st.RegistrarFalhaAvisoCI(ctxAnaSemMaq, sigA.ID, "coord-a", "superado: indevido"); err == nil {
		t.Fatal("S4: usuário sem máquina no contexto não deveria alterar/cancelar entrega da máquina A")
	}
	pendentesA, err := st.AvisosCIPendentes(ctxAnaMaqA)
	if err != nil || len(pendentesA) != 1 {
		t.Fatalf("S4: pendentes da máquina A deveriam continuar em 1, veio %d err=%v", len(pendentesA), err)
	}
	// Somente a própria máquina A consegue confirmar.
	if err := st.MarcarAvisoCIEntregue(ctxAnaMaqA, sigA.ID, "coord-a"); err != nil {
		t.Fatalf("máquina A deveria confirmar própria entrega: %v", err)
	}
}
