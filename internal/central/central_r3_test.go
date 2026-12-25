package central_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func abrirStoreR3(t *testing.T, chaveMaq string) (*central.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: chaveMaq, Hostname: chaveMaq}),
		central.VersaoAPIDesktop,
	)
	return st, ctx
}

func TestR3_B5_MarcarAvisoCIEntregueLegadoRecusaDesktop(t *testing.T) {
	st, ctx := abrirStoreR3(t, "m-b5")

	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-b5", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-b5",
		InstanciaReceptorID: "rcp-b5", InstanciaFingerprint: `{"pid":50}`,
	})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	mrURL := "https://github.com/BasisTI/app/pull/55"
	if _, err := st.AssinarCI(ctx, &c, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 55, MRURL: mrURL,
		Assinante: "coord-b5", Coordenador: "coord-b5", PaneID: "t7", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatalf("AssinarCI: %v", err)
	}
	obs, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 55, MRURL: mrURL,
		SHA: "5555555555555555555555555555555555555555", PipelineID: 1, PipelineStatus: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}
	sinal, _, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		ObservacaoID: obs.ID, Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 55, MRURL: mrURL,
		PipelineID: 1, PipelineStatus: "failed", PipelineSource: "pull_request", SHA: obs.SHA,
		Job: "unit", JobID: 5501, Tentativa: 1, Status: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarSinalCI: %v", err)
	}

	ctxV19 := central.ComVersaoAPI(ctx, 19)
	if err := st.MarcarAvisoCIEntregue(ctxV19, sinal.ID, "coord-b5"); err == nil {
		t.Fatal("MarcarAvisoCIEntregue deveria recusar cliente v19 em aviso herdr-core")
	}
	if err := st.MarcarAvisoCIEntregue(ctx, sinal.ID, "coord-b5"); err == nil {
		t.Fatal("MarcarAvisoCIEntregue deveria recusar baixa legada sem reserva em aviso herdr-core")
	} else if output.AsError(err).Code != "sem_reserva_ativa" {
		t.Fatalf("esperado sem_reserva_ativa, veio %q (%v)", output.AsError(err).Code, err)
	}
	pend, err := st.AvisosCIPendentes(ctx)
	if err != nil || len(pend) != 1 {
		t.Fatalf("aviso deveria continuar pendente após recusa da baixa legada: len=%d err=%v", len(pend), err)
	}
}

func TestR3_S11_ReassinaturaAtualizaVinculoNovosSinaisEPreservaHistorico(t *testing.T) {
	st, ctx := abrirStoreR3(t, "m-s11")

	c1, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-s11", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-a",
		InstanciaReceptorID: "rcp-a", InstanciaFingerprint: `{"pid":1}`,
	})
	if err != nil || c1.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord vA: %v", err)
	}
	vA := *c1.VinculoInstanciaID

	mrURL := "https://github.com/BasisTI/app/pull/111"
	if _, err := st.AssinarCI(ctx, &c1, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 111, MRURL: mrURL,
		Assinante: "coord-s11", Coordenador: "coord-s11", PaneID: "t7", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatalf("AssinarCI 1: %v", err)
	}
	obs, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 111, MRURL: mrURL,
		SHA: "1111111111111111111111111111111111111111", PipelineID: 1, PipelineStatus: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}
	s1, _, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		ObservacaoID: obs.ID, Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 111, MRURL: mrURL,
		PipelineID: 1, PipelineStatus: "failed", PipelineSource: "pull_request", SHA: obs.SHA,
		Job: "unit", JobID: 1001, Tentativa: 1, Status: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarSinalCI s1: %v", err)
	}

	c2, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-s11", Pane: "t8", Runtime: central.RuntimeHerdrCore, CanalRuntime: "novo", CoreID: "core-b",
		InstanciaReceptorID: "rcp-b", InstanciaFingerprint: `{"pid":2}`,
	})
	if err != nil || c2.VinculoInstanciaID == nil || *c2.VinculoInstanciaID == vA {
		t.Fatalf("RegistrarCoord vB: %v", err)
	}
	vB := *c2.VinculoInstanciaID

	if _, err := st.AssinarCI(ctx, &c2, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 111, MRURL: mrURL,
		Assinante: "coord-s11", Coordenador: "coord-s11", PaneID: "t8", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatalf("AssinarCI 2 (reassinatura): %v", err)
	}
	s2, _, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		ObservacaoID: obs.ID, Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 111, MRURL: mrURL,
		PipelineID: 1, PipelineStatus: "failed", PipelineSource: "pull_request", SHA: obs.SHA,
		Job: "unit", JobID: 1002, Tentativa: 2, Status: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarSinalCI s2: %v", err)
	}

	pend, err := st.AvisosCIPendentes(ctx)
	if err != nil || len(pend) != 2 {
		t.Fatalf("esperado 2 pendentes (s1 histórico + s2 novo), veio %d err=%v", len(pend), err)
	}
	porSinal := map[int64]central.AvisoCI{}
	for _, p := range pend {
		porSinal[p.Sinal.ID] = p
	}
	if porSinal[s1.ID].Vinculo == nil || porSinal[s1.ID].Vinculo.ID != vA || porSinal[s1.ID].Vinculo.PaneID != "t7" {
		t.Fatalf("s1 histórico deveria manter vA/t7, veio %+v", porSinal[s1.ID].Vinculo)
	}
	if porSinal[s2.ID].Vinculo == nil || porSinal[s2.ID].Vinculo.ID != vB || porSinal[s2.ID].Vinculo.PaneID != "t8" {
		t.Fatalf("s2 novo após reassinatura deveria ir para vB/t8, veio %+v", porSinal[s2.ID].Vinculo)
	}
	res, err := st.ReservarAvisosCI(ctx, "emissor-s11", []central.ChaveAvisoCI{
		{SinalID: s1.ID, Assinante: "coord-s11", VinculoInstanciaID: &vA},
	})
	if err != nil || len(res) != 1 {
		t.Fatalf("reserva do histórico s1 com vA deveria passar, veio len=%d err=%v", len(res), err)
	}
}

func TestR3_S15_ResolverCoordBloqueiaAmbiguidadeDoisCoresMesmoT7(t *testing.T) {
	st, ctx := abrirStoreR3(t, "m-s15")

	if _, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "alfa", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-A",
	}); err != nil {
		t.Fatalf("RegistrarCoord alfa: %v", err)
	}
	if _, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "beta", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-B",
	}); err != nil {
		t.Fatalf("RegistrarCoord beta: %v", err)
	}

	if c, err := st.ResolverCoord(ctx, central.Resolucao{
		EnvPane: "t7", EnvRuntime: central.RuntimeHerdrCore, EnvCanal: "qa",
	}); err == nil {
		t.Fatalf("esperado erro sessao_ambigua, mas resolveu silenciosamente %q (core=%s)", c.Nome, c.CoreID)
	} else if output.AsError(err).Code != "sessao_ambigua" {
		t.Fatalf("esperado sessao_ambigua, veio %q (%v)", output.AsError(err).Code, err)
	}

	c, err := st.ResolverCoord(ctx, central.Resolucao{
		EnvPane: "t7", EnvRuntime: central.RuntimeHerdrCore, EnvCanal: "qa", EnvCoreID: "core-B",
	})
	if err != nil || c.Nome != "beta" || c.CoreID != "core-B" {
		t.Fatalf("esperado beta/core-B, veio %q/%q err=%v", c.Nome, c.CoreID, err)
	}
}

func TestR3_DeltaB7_CacheLegadoComCanalSocketRetornaWorking(t *testing.T) {
	st, ctx := abrirStoreR3(t, "m-leg")
	if _, err := st.PulsarMaquina(ctx); err != nil {
		t.Fatal(err)
	}

	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-leg", Pane: "wA:p1", Runtime: central.RuntimeHerdr, CanalRuntime: "/tmp/qa.sock",
	})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	onda, err := st.CriarOnda(ctx, c, central.NovaOnda{Nome: "onda-leg", Titulo: "Onda Leg", US: []refs.US{{Projeto: "orq", Ref: 150}}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	sess := central.SessaoHerdr{
		Panes: map[string]central.PaneHerdr{
			"wA:p1": {Agente: "claude", Status: "working", Rotulo: "coord-leg"},
		},
	}
	if err := st.GravarCache(ctx, central.FonteHerdr, "", sess, nil); err != nil {
		t.Fatalf("GravarCache: %v", err)
	}

	sw, err := st.SnapshotWeb(ctx, false)
	if err != nil {
		t.Fatalf("SnapshotWeb: %v", err)
	}
	if len(sw.Coordenadores) != 1 || sw.Coordenadores[0].Herdr == nil || sw.Coordenadores[0].Herdr.Status == nil || *sw.Coordenadores[0].Herdr.Status != "working" {
		t.Fatalf("esperado status working no coordenador legado com canal /tmp/qa.sock, veio %+v", sw.Coordenadores)
	}
	if p, ok := sw.PanesCoord[onda.ID]; !ok || p.Indisponivel || p.Rotulo != "coord-leg" {
		t.Fatalf("esperado PanesCoord[%d].Rotulo=coord-leg disponível, veio ok=%v pane=%+v", onda.ID, ok, p)
	}
}
