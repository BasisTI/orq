package central

import (
	"context"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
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

	// Regressão Classe 3A (borda final truncada): filtrar US 101 até 10:01:01Z (logo após despacho)
	// NÃO pode marcar CicloCompleto=true nem jogar fila (60s) no P50/P90 de ciclo!
	relTruncFim, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{
		OndaID: oBase.ID,
		US:     &u101,
		Ate:    "2026-12-01T10:01:01Z",
	})
	if err != nil {
		t.Fatalf("ConsultarMetricas truncado fim: %v", err)
	}
	if len(relTruncFim.Ciclos) != 1 || relTruncFim.Ciclos[0].CicloCompleto || relTruncFim.Ciclos[0].CicloTotalS != nil {
		t.Fatalf("ciclo truncado na borda final não pode ser completo: %+v", relTruncFim.Ciclos)
	}
	if relTruncFim.Resumo.Ciclo.Amostras != 0 || relTruncFim.Resumo.Ciclo.P50S != nil || relTruncFim.Resumo.Lacunas.CiclosIncompletos != 1 {
		t.Fatalf("ciclo truncado na borda final entrou no P50/P90: %+v", relTruncFim.Resumo)
	}

	// Regressão Classe 3B (borda inicial truncada): filtrar US 101 a partir de 10:02:00Z (após elegivel/despacho)
	// também NÃO pode marcar CicloCompleto=true nem entrar no P50/P90 de ciclo!
	relTruncIni, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{
		OndaID: oBase.ID,
		US:     &u101,
		De:     "2026-12-01T10:02:00Z",
	})
	if err != nil {
		t.Fatalf("ConsultarMetricas truncado inicio: %v", err)
	}
	if len(relTruncIni.Ciclos) != 1 || relTruncIni.Ciclos[0].CicloCompleto || relTruncIni.Ciclos[0].CicloTotalS != nil {
		t.Fatalf("ciclo truncado na borda inicial não pode ser completo: %+v", relTruncIni.Ciclos)
	}
	if relTruncIni.Resumo.Ciclo.Amostras != 0 || relTruncIni.Resumo.Ciclo.P50S != nil || relTruncIni.Resumo.Lacunas.CiclosIncompletos != 1 {
		t.Fatalf("ciclo truncado na borda inicial entrou no P50/P90: %+v", relTruncIni.Resumo)
	}
}

func migrationsAteVersao(t *testing.T, maxVersao int) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("ReadDir migrationsFS: %v", err)
	}
	for _, e := range entries {
		n, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			t.Fatalf("nome migration %s: %v", e.Name(), err)
		}
		if n > maxVersao {
			continue
		}
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		out["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}

// Regressão Classe 2 (R2): CI gravada na schema 23 antes da migration 0024 preserva ciclo 1 após
// migração + rollback + reabertura; CI gravada após rollback pela schema 23 tem ciclo congelado pela
// trigger; CI legada cuja US já estava em ciclo 2+ antes da 0024 vira lacuna (origem incerta).
func TestMetricas2E_CILegadaMigracaoRollbackEOrigemIncerta(t *testing.T) {
	url := pgteste.Novo(t)
	ctx := context.Background()

	// Fase 1: banco em schema 23 (pré-0024).
	st23, err := OpenCom(ctx, url, Opcoes{Migracoes: migrationsAteVersao(t, 23)})
	if err != nil {
		t.Fatalf("OpenCom schema 23: %v", err)
	}
	c := coord(t, st23, "coord-leg", "w1:p1", "orq")
	o := onda(t, st23, c, NovaOnda{
		Titulo: "onda-legada",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 144}, {Projeto: "orq", Ref: 145}},
	})
	u144 := refs.US{Projeto: "orq", Ref: 144}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	mr144 := "https://github.com/BasisTI/orq/pull/144"
	mr145 := "https://github.com/BasisTI/orq/pull/145"
	if _, _, err := st23.AdicionarMR(ctx, &c, u144, mr144); err != nil {
		t.Fatalf("AdicionarMR 144: %v", err)
	}
	if _, _, err := st23.AdicionarMR(ctx, &c, u145, mr145); err != nil {
		t.Fatalf("AdicionarMR 145: %v", err)
	}
	// US 145 já avança para ciclo 2 ANTES da migration 0024 (tornando a origem da CI legada incerta).
	if _, _, err := st23.AtualizarStatus(ctx, &c, u145, MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("145 done: %v", err)
	}
	if _, _, err := st23.AtualizarStatus(ctx, &c, u145, MudancaStatus{Status: "exec", Forcar: true}); err != nil {
		t.Fatalf("145 reabrir: %v", err)
	}
	// Insere observações legadas diretamente no schema 23 (sem colunas us_ciclo).
	if _, err := st23.db.ExecContext(ctx, `
		INSERT INTO ci_observacao (dono_id, maquina_id, forja, instancia, projeto, mr_iid, mr_url, sha, pipeline_id, pipeline_status, estado_aceite, pipeline_criada_em, pipeline_finalizada_em, primeira_observacao_em, atualizada_em)
		VALUES ('', 0, 'github', 'github.com', 'BasisTI/orq', 144, $1, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 1, 'success', 'aceita', '2026-12-13T10:00:00Z', '2026-12-13T10:02:30Z', '2026-12-13T10:00:00Z', '2026-12-13T10:02:30Z')`,
		mr144); err != nil {
		t.Fatalf("insert ci_observacao legada 144: %v", err)
	}
	if _, err := st23.db.ExecContext(ctx, `
		INSERT INTO ci_observacao (dono_id, maquina_id, forja, instancia, projeto, mr_iid, mr_url, sha, pipeline_id, pipeline_status, estado_aceite, pipeline_criada_em, pipeline_finalizada_em, primeira_observacao_em, atualizada_em)
		VALUES ('', 0, 'github', 'github.com', 'BasisTI/orq', 145, $1, 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 2, 'success', 'aceita', '2026-12-13T11:00:00Z', '2026-12-13T11:01:40Z', '2026-12-13T11:00:00Z', '2026-12-13T11:01:40Z')`,
		mr145); err != nil {
		t.Fatalf("insert ci_observacao legada 145: %v", err)
	}
	_ = st23.Close()

	// Fase 2: migrar para schema 24 (backfill determinístico congela u144 c1 e mantém u145 incerta).
	st24, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("Open schema 24: %v", err)
	}
	rel2, err := st24.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas fase 2: %v", err)
	}
	if rel2.Resumo.Lacunas.ObservacoesCISemCicloOrigem != 1 {
		t.Fatalf("esperava 1 observação CI com ciclo de origem incerto (u145), veio %+v", rel2.Resumo.Lacunas)
	}
	if len(rel2.Ciclos) != 2 || rel2.Ciclos[1].US != "orq/145" || rel2.Ciclos[1].EsperaCIS != nil || rel2.Ciclos[0].US != "orq/144" || rel2.Ciclos[0].Ciclo != 1 || *rel2.Ciclos[0].EsperaCIS != 150 {
		t.Fatalf("esperava fila de 145 sem CI e orq/144 c1 com 150s, veio %+v", rel2.Ciclos)
	}
	if _, _, err := st24.AtualizarStatus(ctx, &c, u144, MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("144 done: %v", err)
	}
	_ = st24.Close()

	// Fase 3: rollback para schema 23 -> leitura funciona (leitor-minimo 17), mas escrita de binário antigo é
	// recusada com banco_somente_leitura (escritor-minimo 30, US #158), preservando o ciclo 1 intacto.
	stRoll, err := OpenCom(ctx, url, Opcoes{Migracoes: migrationsAteVersao(t, 23)})
	if err != nil {
		t.Fatalf("OpenCom rollback schema 23: %v", err)
	}
	if _, _, err := stRoll.AtualizarStatus(ctx, &c, u144, MudancaStatus{Status: "exec", Forcar: true}); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
		t.Fatalf("escrita no rollback schema 23 deveria falhar com banco_somente_leitura, veio %v", err)
	}
	_ = stRoll.Close()

	// Fase 4: reabrir na versão atual (schema 30), reabrir US 144 (ciclo 2) e gravar nova CI -> ciclo 1 mantém 150s e ciclo 2 tem 60s!
	stFinal, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("Open final: %v", err)
	}
	t.Cleanup(func() { _ = stFinal.Close() })
	if _, _, err := stFinal.AtualizarStatus(ctx, &c, u144, MudancaStatus{Status: "exec", Forcar: true}); err != nil {
		t.Fatalf("144 reabrir ciclo 2: %v", err)
	}
	if _, err := stFinal.db.ExecContext(ctx, `
		INSERT INTO ci_observacao (dono_id, maquina_id, forja, instancia, projeto, mr_iid, mr_url, sha, pipeline_id, pipeline_status, estado_aceite, pipeline_criada_em, pipeline_finalizada_em, primeira_observacao_em, atualizada_em)
		VALUES ('', 0, 'github', 'github.com', 'BasisTI/orq', 144, $1, 'cccccccccccccccccccccccccccccccccccccccc', 3, 'success', 'aceita', '2026-12-13T12:00:00Z', '2026-12-13T12:01:00Z', '2026-12-13T12:00:00Z', '2026-12-13T12:01:00Z')`,
		mr144); err != nil {
		t.Fatalf("insert ci_observacao ciclo 2: %v", err)
	}
	relFinal, err := stFinal.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas final: %v", err)
	}
	if len(relFinal.Ciclos) != 3 || relFinal.Ciclos[2].EsperaCIS != nil {
		t.Fatalf("esperava fila de 145 e 2 ciclos (144 c1=150s e 144 c2=60s), veio %+v", relFinal.Ciclos)
	}
	if relFinal.Ciclos[0].Ciclo != 1 || *relFinal.Ciclos[0].EsperaCIS != 150 {
		t.Fatalf("ciclo 1 perdeu CI legada: %+v", relFinal.Ciclos[0])
	}
	if relFinal.Ciclos[1].Ciclo != 2 || *relFinal.Ciclos[1].EsperaCIS != 60 {
		t.Fatalf("ciclo 2 não congelou CI pós-rollback via trigger: %+v", relFinal.Ciclos[1])
	}
	if relFinal.Resumo.Lacunas.ObservacoesCISemCicloOrigem != 1 {
		t.Fatalf("esperava lacuna de origem incerta preservada (1), veio %+v", relFinal.Resumo.Lacunas)
	}

	// Regressão R3-5 (Desenho A — CI): reobservar EXATAMENTE a mesma pipeline legada da US 145
	// (us_ciclo IS NULL) no ciclo atual JAMAIS converte origem desconhecida em ciclo atual!
	if _, err := stFinal.RegistrarObservacaoCI(ctx, ObservacaoCI{
		Forja:                "github",
		Instancia:            "github.com",
		Projeto:              "BasisTI/orq",
		MRIID:                145,
		MRURL:                mr145,
		SHA:                  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		PipelineID:           2,
		PipelineStatus:       "success",
		EstadoAceite:         EstadoAceiteAceita,
		PipelineCriadaEm:     ponteiro("2026-12-13T11:00:00Z"),
		PipelineFinalizadaEm: ponteiro("2026-12-13T11:01:40Z"),
	}); err != nil {
		t.Fatalf("reobservar CI legada 145: %v", err)
	}
	relPosReobs, err := stFinal.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas pós-reobservação: %v", err)
	}
	if relPosReobs.Resumo.Lacunas.ObservacoesCISemCicloOrigem != 1 {
		t.Fatalf("reobservação converteu origem desconhecida em ciclo atual: lacunas=%+v ciclos=%+v", relPosReobs.Resumo.Lacunas, relPosReobs.Ciclos)
	}
	for _, mc := range relPosReobs.Ciclos {
		if mc.US == "orq/145" && mc.EsperaCIS != nil {
			t.Fatalf("orq/145 com origem incerta não deveria ganhar CI após reobservação: %+v", mc)
		}
	}
}

// Regressões R3-6 e R3-7 (Desenho A — Métricas):
//   - Filtro por --modelo seleciona os ciclos onde o modelo atuou e mede TODOS os marcos desses ciclos
//     (execução Gemini 60s + revisão GPT 180s = 240s, nunca 60s isolado).
//   - Intervalo aberto (despacho sem relatorio_disponivel) impede CicloCompleto e exclui dos percentis.
func TestMetricas2E_FiltroModeloMedeCicloInteiroEParesAbertosExcluidos(t *testing.T) {
	st := novoStore(t)
	ctx := context.Background()

	c := coord(t, st, "coord-fa", "w1:p1", "orq")
	o := onda(t, st, c, NovaOnda{
		Titulo: "onda-desenho-a",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 301}, {Projeto: "orq", Ref: 302}},
	})

	// US 301: execução Gemini 10:00->10:01 (60s), revisão GPT 10:02->10:05 (180s), aprovada por GPT,
	// US AINDA EM `rev` (janela após aprovação e ANTES de done — Regressão R4-4)!
	u301 := refs.US{Projeto: "orq", Ref: 301}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "despacho", Chave: "301-d", Rodada: ponteiro(1), Papel: ponteiro("implementacao"), Modelo: ponteiro("gemini-4-neon-medium"), OrigemEm: ponteiro("2026-12-14T10:00:00Z")},
		{Tipo: "relatorio_disponivel", Chave: "301-r", Rodada: ponteiro(1), Papel: ponteiro("implementacao"), Modelo: ponteiro("gemini-4-neon-medium"), OrigemEm: ponteiro("2026-12-14T10:01:00Z")},
		{Tipo: "revisao_inicio", Chave: "301-ri", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra-medium"), OrigemEm: ponteiro("2026-12-14T10:02:00Z")},
		{Tipo: "revisao_fim", Chave: "301-rf", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra-medium"), OrigemEm: ponteiro("2026-12-14T10:05:00Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u301, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 301 %s: %v", ev.Chave, err)
		}
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u301, NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
		Achados:   &AchadosRevisao{},
	}); err != nil {
		t.Fatalf("RegistrarRevisao 301: %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &c, u301, MudancaStatus{Status: "rev"}); err != nil {
		t.Fatalf("301 rev: %v", err)
	}

	// Regressão R4-4: NA JANELA APÓS APROVAÇÃO E ANTES DE DONE (US em rev):
	// sem filtro, Gemini (executor) e GPT (revisor) devem TODOS retornar completo=true, n=1, P50=240s,
	// mantendo out.Revisoes filtrada por modelo (0 revisões para Gemini, 1 para GPT)!
	for _, tc := range []struct {
		nome     string
		modelo   string
		querRevs int
	}{
		{"sem_filtro", "", 1},
		{"gemini_executor", "gemini-4-neon-medium", 0},
		{"gpt_revisor", "gpt-6.3-astra-medium", 1},
	} {
		relJanela, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID, US: &u301, Modelo: tc.modelo})
		if err != nil {
			t.Fatalf("janela pré-done (%s): %v", tc.nome, err)
		}
		if len(relJanela.Revisoes) != tc.querRevs {
			t.Fatalf("janela pré-done (%s): revisoes exibidas=%d, esperava %d", tc.nome, len(relJanela.Revisoes), tc.querRevs)
		}
		if len(relJanela.Ciclos) != 1 || !relJanela.Ciclos[0].CicloCompleto || relJanela.Ciclos[0].CicloTotalS == nil || *relJanela.Ciclos[0].CicloTotalS != 240 {
			t.Fatalf("janela pré-done (%s): esperava ciclo completo 240s, veio %+v", tc.nome, relJanela.Ciclos)
		}
		if relJanela.Resumo.Ciclo.Amostras != 1 || *relJanela.Resumo.Ciclo.P50S != 240 {
			t.Fatalf("janela pré-done (%s): percentis inesperados: %+v", tc.nome, relJanela.Resumo.Ciclo)
		}
	}

	if _, _, err := st.AtualizarStatus(ctx, &c, u301, MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("301 done: %v", err)
	}

	// US 302: despacho SEM relatorio_disponivel (par aberto!) + revisão fechada + done -> NÃO pode ser CicloCompleto!
	u302 := refs.US{Projeto: "orq", Ref: 302}
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "302-e", OrigemEm: ponteiro("2026-12-14T11:00:00Z")},
		{Tipo: "despacho", Chave: "302-d", Rodada: ponteiro(1), Papel: ponteiro("implementacao"), Modelo: ponteiro("claude-sonnet-4"), OrigemEm: ponteiro("2026-12-14T11:00:30Z")},
		{Tipo: "revisao_inicio", Chave: "302-ri", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra-medium"), OrigemEm: ponteiro("2026-12-14T11:02:00Z")},
		{Tipo: "revisao_fim", Chave: "302-rf", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra-medium"), OrigemEm: ponteiro("2026-12-14T11:03:00Z")},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u302, ev); err != nil {
			t.Fatalf("RegistrarTelemetria 302 %s: %v", ev.Chave, err)
		}
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u302, NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.3-astra-medium"),
		Achados:   &AchadosRevisao{},
	}); err != nil {
		t.Fatalf("RegistrarRevisao 302: %v", err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &c, u302, MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("302 done: %v", err)
	}

	// Sem filtro: apenas US 301 (pares fechados -> 240s) entra em Resumo.Ciclo; US 302 tem DespachosEmAberto=1 e fica fora!
	relTodos, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricas todos: %v", err)
	}
	if relTodos.Resumo.Ciclo.Amostras != 1 || *relTodos.Resumo.Ciclo.P50S != 240 {
		t.Fatalf("apenas US 301 com pares fechados deveria entrar no ciclo (240s), veio %+v", relTodos.Resumo.Ciclo)
	}
	if relTodos.Resumo.Lacunas.CiclosIncompletos != 1 {
		t.Fatalf("US 302 com despacho aberto deveria constar em CiclosIncompletos=1, veio %+v", relTodos.Resumo.Lacunas)
	}
	if relTodos.Ciclos[1].US != "orq/302" || relTodos.Ciclos[1].DespachosEmAberto != 1 || relTodos.Ciclos[1].CicloCompleto {
		t.Fatalf("US 302 deveria ter DespachosEmAberto=1 e CicloCompleto=false: %+v", relTodos.Ciclos[1])
	}

	// Com filtro --modelo gemini-4-neon-medium: seleciona o ciclo da US 301 e mede TODOS os marcos (240s, NÃO 60s)!
	relGemini, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID, Modelo: "gemini-4-neon-medium"})
	if err != nil {
		t.Fatalf("ConsultarMetricas modelo gemini: %v", err)
	}
	if len(relGemini.Ciclos) != 1 || relGemini.Ciclos[0].US != "orq/301" {
		t.Fatalf("filtro por gemini deveria selecionar apenas ciclo da US 301, veio %+v", relGemini.Ciclos)
	}
	if !relGemini.Ciclos[0].CicloCompleto || relGemini.Ciclos[0].CicloTotalS == nil || *relGemini.Ciclos[0].CicloTotalS != 240 {
		t.Fatalf("filtro por modelo deveria medir ciclo inteiro (240s), não fase isolada (60s): %+v", relGemini.Ciclos[0])
	}
	if relGemini.Resumo.Ciclo.Amostras != 1 || *relGemini.Resumo.Ciclo.P50S != 240 {
		t.Fatalf("percentis filtrados por modelo inesperados: %+v", relGemini.Resumo.Ciclo)
	}
}
