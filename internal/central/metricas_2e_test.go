package central

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestMetricas2E_EsperaCISobrepostaP50P90ELacunas(t *testing.T) {
	st := novoStore(t)
	ctx := context.Background()

	c := coord(t, st, "coord-m", "w1:p1", "orq")
	oBase := onda(t, st, c, NovaOnda{
		Titulo: "base-dez",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 101}, {Projeto: "orq", Ref: 102}, {Projeto: "orq", Ref: 103}},
	})

	// US 101: fila=60s (10:00->10:01), exec=120s (10:01->10:03), CI sobreposta:
	// - telemetria bloqueio causa="ci" 10:02:00->10:04:00 (120s, sobrepõe 60s com exec!)
	// - ci_observacao 10:02:30->10:05:00 (150s, sobrepõe 90s com bloqueio CI!)
	// União de espera CI = 10:02:00->10:05:00 = 180s (NÃO 270s!).
	// Revisão = 10:05:00->10:06:00 (60s).
	// União caminho crítico = 10:00:00->10:06:00 = 360s (NÃO 60+120+180+60=420s!).
	u101 := refs.US{Projeto: "orq", Ref: 101}
	mr101 := "https://github.com/BasisTI/orq/pull/101"
	if _, _, err := st.AdicionarMR(ctx, &c, u101, mr101); err != nil {
		t.Fatalf("AdicionarMR 101: %v", err)
	}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "101-e", OrigemEm: ponteiro("2026-12-01T10:00:00Z")},
		{Tipo: "despacho", Chave: "101-d", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T10:01:00Z")},
		{Tipo: "bloqueio", Chave: "101-b", Referencia: ponteiro("ci-1"), Causa: ponteiro("ci"), OrigemEm: ponteiro("2026-12-01T10:02:00Z")},
		{Tipo: "relatorio_disponivel", Chave: "101-rel", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T10:03:00Z")},
		{Tipo: "retomada", Chave: "101-ret", Referencia: ponteiro("ci-1"), OrigemEm: ponteiro("2026-12-01T10:04:00Z")},
		{Tipo: "revisao_inicio", Chave: "101-ri", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T10:05:00Z")},
		{Tipo: "revisao_fim", Chave: "101-rf", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T10:06:00Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u101, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 101 %s: %v", ev.Chave, err)
		}
	}
	if _, err := st.AssinarCI(ctx, &c, AssinaturaCI{
		MRURL:     mr101,
		USProjeto: "orq",
		USRef:     101,
	}); err != nil {
		t.Fatalf("AssinarCI 101: %v", err)
	}
	if _, err := st.RegistrarObservacaoCI(ctx, ObservacaoCI{
		Forja:                "github",
		Instancia:            "github.com",
		Projeto:              "BasisTI/orq",
		MRIID:                101,
		MRURL:                mr101,
		SHA:                  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PipelineID:           1,
		PipelineStatus:       "success",
		EstadoAceite:         EstadoAceiteAceita,
		PipelineCriadaEm:     ponteiro("2026-12-01T10:02:30Z"),
		PipelineFinalizadaEm: ponteiro("2026-12-01T10:05:00Z"),
	}); err != nil {
		t.Fatalf("RegistrarObservacaoCI 101: %v", err)
	}

	// US 102: fila=120s, exec=180s, CI=60s (sem sobreposição), rev=120s -> crit=480s.
	u102 := refs.US{Projeto: "orq", Ref: 102}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "102-e", OrigemEm: ponteiro("2026-12-01T11:00:00Z")},
		{Tipo: "despacho", Chave: "102-d", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T11:02:00Z")},
		{Tipo: "relatorio_disponivel", Chave: "102-rel", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T11:05:00Z")},
		{Tipo: "bloqueio", Chave: "102-b", Referencia: ponteiro("ci-2"), Causa: ponteiro("ci"), OrigemEm: ponteiro("2026-12-01T11:05:00Z")},
		{Tipo: "retomada", Chave: "102-ret", Referencia: ponteiro("ci-2"), OrigemEm: ponteiro("2026-12-01T11:06:00Z")},
		{Tipo: "revisao_inicio", Chave: "102-ri", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T11:06:00Z")},
		{Tipo: "revisao_fim", Chave: "102-rf", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T11:08:00Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u102, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 102 %s: %v", ev.Chave, err)
		}
	}

	// US 103: dados incompletos (só despacho, sem elegível, sem CI, sem revisão -> gera lacunas explícitas).
	u103 := refs.US{Projeto: "orq", Ref: 103}
	if _, err := st.RegistrarTelemetria(ctx, &c, u103, NovoEventoTelemetria{
		Tipo:     "despacho",
		Chave:    "103-d",
		OrigemEm: ponteiro("2026-12-01T12:00:00Z"),
	}); err != nil {
		t.Fatalf("RegistrarTelemetria 103: %v", err)
	}

	// Revisões: uma devolvida com causa "ci" (sem achados), outra devolvida sem causa, outra aprovada com achados=0.
	if _, err := st.RegistrarRevisao(ctx, &c, u101, NovaRevisao{
		Rodada:       1,
		Resultado:    "devolvida",
		CausaRetorno: ponteiro("ci"),
		Modelo:       ponteiro("gpt-6.3-astra-medium"),
	}); err != nil {
		t.Fatalf("RegistrarRevisao 101 r1: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u101, NovaRevisao{
		Rodada:    2,
		Resultado: "aprovada",
		Achados:   &AchadosRevisao{},
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
	}); err != nil {
		t.Fatalf("RegistrarRevisao 101 r2: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u102, NovaRevisao{
		Rodada:    1,
		Resultado: "devolvida",
		Achados:   &AchadosRevisao{Bloqueante: 1},
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
	}); err != nil {
		t.Fatalf("RegistrarRevisao 102 r1: %v", err)
	}

	relBase, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oBase.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas: %v", err)
	}
	if len(relBase.Ciclos) != 3 {
		t.Fatalf("esperava 3 ciclos, veio %d", len(relBase.Ciclos))
	}

	// Conferir US 101 sem dupla contagem de sobreposição.
	c101 := relBase.Ciclos[0]
	if c101.EsperaCIS == nil || *c101.EsperaCIS != 180 {
		t.Fatalf("US 101 espera_ci_s deveria ser 180 (união), veio %v", c101.EsperaCIS)
	}
	if c101.CaminhoCriticoS == nil || *c101.CaminhoCriticoS != 360 {
		t.Fatalf("US 101 caminho_critico_s deveria ser 360 (união), veio %v", c101.CaminhoCriticoS)
	}

	// Conferir P50/P90 (nearest-rank sobre amostras [60, 120] para despacho, [60, 180] para CI, [60, 120] para revisão, [360, 480] para ciclo).
	r := relBase.Resumo
	if r.TempoAteDespacho.Amostras != 2 || *r.TempoAteDespacho.P50S != 60 || *r.TempoAteDespacho.P90S != 120 {
		t.Fatalf("percentis despacho inesperados: %+v", r.TempoAteDespacho)
	}
	if r.EsperaCI.Amostras != 2 || *r.EsperaCI.P50S != 60 || *r.EsperaCI.P90S != 180 {
		t.Fatalf("percentis espera_ci inesperados: %+v", r.EsperaCI)
	}
	if r.Revisao.Amostras != 2 || *r.Revisao.P50S != 60 || *r.Revisao.P90S != 120 {
		t.Fatalf("percentis revisao inesperados: %+v", r.Revisao)
	}
	if r.Ciclo.Amostras != 2 || *r.Ciclo.P50S != 360 || *r.Ciclo.P90S != 480 {
		t.Fatalf("percentis ciclo inesperados: %+v", r.Ciclo)
	}
	if r.CausasRetorno["ci"] != 1 {
		t.Fatalf("causas_retorno inesperado: %+v", r.CausasRetorno)
	}
	// Lacunas da US 103 e das revisões.
	if r.Lacunas.CiclosSemDespacho != 1 || r.Lacunas.CiclosSemEsperaCI != 1 || r.Lacunas.CiclosSemRevisao != 1 || r.Lacunas.CiclosSemCaminhoCritico != 1 {
		t.Fatalf("lacunas de ciclos inesperadas: %+v", r.Lacunas)
	}
	if r.Lacunas.RevisoesSemAchados != 1 || r.Lacunas.RevisoesSemCausaRetorno != 1 {
		t.Fatalf("lacunas de revisões inesperadas: %+v", r.Lacunas)
	}

	// Comparação com uma onda atual (com despacho mais rápido e sem espera CI -> delta CI deve ser nil).
	oAtual := onda(t, st, c, NovaOnda{
		Titulo: "onda-atual",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 201}},
	})
	u201 := refs.US{Projeto: "orq", Ref: 201}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "201-e", OrigemEm: ponteiro("2026-12-14T10:00:00Z")},
		{Tipo: "despacho", Chave: "201-d", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-14T10:00:20Z")},
		{Tipo: "revisao_inicio", Chave: "201-ri", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-14T10:01:00Z")},
		{Tipo: "revisao_fim", Chave: "201-rf", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-14T10:01:40Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u201, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 201: %v", err)
		}
	}
	relAtual, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oAtual.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas atual: %v", err)
	}
	comp := CompararRelatorios(oAtual.ID, oBase.ID, relAtual, relBase)
	if comp.TempoAteDespacho.DeltaP50 == nil || *comp.TempoAteDespacho.DeltaP50 != -40 {
		t.Fatalf("esperava delta P50 despacho -40s, veio %v", comp.TempoAteDespacho.DeltaP50)
	}
	if comp.EsperaCI.DeltaP50 != nil || comp.EsperaCI.DeltaP90 != nil {
		t.Fatalf("sem amostra de CI na onda atual, delta deveria ser nil, veio %+v", comp.EsperaCI)
	}
}
