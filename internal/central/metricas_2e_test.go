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
		US:     []refs.US{{Projeto: "orq", Ref: 101}, {Projeto: "orq", Ref: 102}, {Projeto: "orq", Ref: 103}, {Projeto: "orq", Ref: 104}},
	})

	// US 101: ciclo completo (aprovada + done), fila=60s, exec=120s, CI sobreposta:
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

	// US 102: ciclo PARCIAL em andamento (sem aprovação nem done): fila=120s, bloqueio cota=30s -> NÃO deve entrar nos percentis de ciclo!
	u102 := refs.US{Projeto: "orq", Ref: 102}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "102-e", OrigemEm: ponteiro("2026-12-01T11:00:00Z")},
		{Tipo: "despacho", Chave: "102-d", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-01T11:02:00Z")},
		{Tipo: "bloqueio", Chave: "102-b", Referencia: ponteiro("cota-2"), Causa: ponteiro("cota"), OrigemEm: ponteiro("2026-12-01T11:02:00Z")},
		{Tipo: "retomada", Chave: "102-ret", Referencia: ponteiro("cota-2"), OrigemEm: ponteiro("2026-12-01T11:02:30Z")},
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

	// US 104: revisão aprovada SEM telemetria nem CI -> deve aparecer em Ciclos e explicitar lacunas!
	u104 := refs.US{Projeto: "orq", Ref: 104}
	if _, err := st.RegistrarRevisao(ctx, &c, u104, NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Achados:   &AchadosRevisao{},
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
	}); err != nil {
		t.Fatalf("RegistrarRevisao 104: %v", err)
	}

	// Revisões de 101 e 102.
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
	if _, _, err := st.AtualizarStatus(ctx, &c, u101, MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("AtualizarStatus 101 done: %v", err)
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u102, NovaRevisao{
		Rodada:    1,
		Resultado: "devolvida",
		Achados:   &AchadosRevisao{Bloqueante: 1},
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
	}); err != nil {
		t.Fatalf("RegistrarRevisao 102 r1: %v", err)
	}

	// Regressão Achado #2: reabrir US 101 (ciclo 1 -> ciclo 2) SEM nova pipeline NÃO pode reatribuir CI do ciclo 1!
	if _, _, err := st.AtualizarStatus(ctx, &c, u101, MudancaStatus{Status: "exec", Forcar: true}); err != nil {
		t.Fatalf("reabrir US 101 para ciclo 2: %v", err)
	}

	relBase, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oBase.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas: %v", err)
	}
	// Deve haver 4 ciclos: 101 c1, 102 c1, 103 c1, 104 c1 (sem c2 fantasma com a CI do c1!).
	if len(relBase.Ciclos) != 4 {
		t.Fatalf("esperava 4 ciclos (incluindo 104 sem telemetria e sem c2 fantasma), veio %d: %+v", len(relBase.Ciclos), relBase.Ciclos)
	}

	// Conferir US 101 c1 preservada após reabertura, sem dupla contagem de sobreposição.
	c101 := relBase.Ciclos[0]
	if c101.US != "orq/101" || c101.Ciclo != 1 {
		t.Fatalf("esperava orq/101 c1, veio %s c%d", c101.US, c101.Ciclo)
	}
	if c101.EsperaCIS == nil || *c101.EsperaCIS != 180 {
		t.Fatalf("US 101 c1 espera_ci_s deveria permanecer 180 após reabertura, veio %v", c101.EsperaCIS)
	}
	if !c101.CicloCompleto || c101.CicloTotalS == nil || *c101.CicloTotalS != 360 {
		t.Fatalf("US 101 c1 deveria ser ciclo completo com 360s, veio completo=%v total=%v", c101.CicloCompleto, c101.CicloTotalS)
	}

	// Regressão Achado #3: US 102 parcial mantém CaminhoCriticoS=150s medido, mas CicloCompleto=false e CicloTotalS=nil!
	c102 := relBase.Ciclos[1]
	if c102.CicloCompleto || c102.CicloTotalS != nil {
		t.Fatalf("US 102 parcial não deveria entrar como ciclo completo: %+v", c102)
	}
	if c102.CaminhoCriticoS == nil || *c102.CaminhoCriticoS != 150 {
		t.Fatalf("US 102 deveria preservar tempo parcial medido (150s), veio %v", c102.CaminhoCriticoS)
	}

	// Percentis de Ciclo devem considerar SOMENTE ciclos completos (apenas US 101 -> n=1, P50=360, P90=360)!
	r := relBase.Resumo
	if r.Ciclo.Amostras != 1 || *r.Ciclo.P50S != 360 || *r.Ciclo.P90S != 360 {
		t.Fatalf("percentis de ciclo deveriam excluir ciclos parciais (n=1, 360s), veio %+v", r.Ciclo)
	}
	if r.TempoAteDespacho.Amostras != 2 || *r.TempoAteDespacho.P50S != 60 || *r.TempoAteDespacho.P90S != 120 {
		t.Fatalf("percentis despacho inesperados: %+v", r.TempoAteDespacho)
	}
	if r.EsperaCI.Amostras != 1 || *r.EsperaCI.P50S != 180 {
		t.Fatalf("percentis espera_ci inesperados: %+v", r.EsperaCI)
	}
	if r.CausasRetorno["ci"] != 1 {
		t.Fatalf("causas_retorno inesperado: %+v", r.CausasRetorno)
	}
	// Lacunas explícitas: 102 (parcial), 103 (só despacho), 104 (só revisão) -> 3 ciclos incompletos!
	if r.Lacunas.CiclosIncompletos != 3 || r.Lacunas.CiclosSemCaminhoCritico != 2 {
		t.Fatalf("lacunas inesperadas: %+v", r.Lacunas)
	}
	if r.Lacunas.RevisoesSemAchados != 1 || r.Lacunas.RevisoesSemCausaRetorno != 1 {
		t.Fatalf("lacunas de revisões inesperadas: %+v", r.Lacunas)
	}

	// Regressão Achado #4: comparação entre limites distintos (mr-pronta vs merge) marca incompatível e omite deltas!
	oMerge := onda(t, st, c, NovaOnda{
		Titulo: "onda-merge",
		Ate:    "merge",
		US:     []refs.US{{Projeto: "orq", Ref: 201}},
	})
	u201 := refs.US{Projeto: "orq", Ref: 201}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "201-e", OrigemEm: ponteiro("2026-12-14T10:00:00Z")},
		{Tipo: "despacho", Chave: "201-d", Rodada: ponteiro(1), OrigemEm: ponteiro("2026-12-14T10:00:20Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u201, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 201: %v", err)
		}
	}
	relMerge, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oMerge.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas merge: %v", err)
	}
	compIncomp := CompararRelatorios(oMerge.ID, oBase.ID, oMerge.AutorizacaoAte, oBase.AutorizacaoAte, relMerge, relBase)
	if compIncomp.RecorteCompativel || compIncomp.MotivoIncompatibilidade == "" {
		t.Fatalf("limites mr-pronta vs merge deveriam ser marcados incompatíveis: %+v", compIncomp)
	}
	if compIncomp.TempoAteDespacho.DeltaP50 != nil || compIncomp.Ciclo.DeltaP50 != nil {
		t.Fatalf("recorte incompatível não pode publicar deltas: %+v", compIncomp)
	}

	// Mesmo limite (mr-pronta vs mr-pronta) -> compatível e calcula delta.
	compOK := CompararRelatorios(oMerge.ID, oBase.ID, "mr-pronta", "mr-pronta", relMerge, relBase)
	if !compOK.RecorteCompativel || compOK.TempoAteDespacho.DeltaP50 == nil || *compOK.TempoAteDespacho.DeltaP50 != -40 {
		t.Fatalf("esperava comparação compatível com delta -40s, veio %+v", compOK)
	}
	if compOK.EsperaCI.DeltaP50 != nil || compOK.Ciclo.DeltaP50 != nil {
		t.Fatalf("sem amostra de CI/ciclo completo na onda atual, deltas devem ser nil: %+v", compOK)
	}
}
