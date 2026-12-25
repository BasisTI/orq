package central

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestR2_B1_BiaNaoLeVinculoHistoricoDeAna comprova B1: um segundo usuário que reutiliza o
// nome do coordenador nunca pode ler o vínculo histórico pertencente ao titular anterior.
func TestR2_B1_BiaNaoLeVinculoHistoricoDeAna(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ana, _ := s.GarantirUsuario(ctx, "ana", "Ana")
	bia, _ := s.GarantirUsuario(ctx, "bia", "Bia")
	ctxAna := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-ana", Hostname: "ha"}), VersaoAPIDesktop)
	ctxBia := ComVersaoAPI(ComMaquina(ComUsuario(ctx, bia), MaquinaLocal{Chave: "maq-bia", Hostname: "hb"}), VersaoAPIDesktop)

	cAna, err := s.RegistrarCoord(ctxAna, Registro{
		Nome: "qa", Pane: "t7", Runtime: RuntimeHerdrCore, CanalRuntime: "sa", CoreID: "core-ana", InstanciaReceptorID: "rcp-ana",
	})
	if err != nil || cAna.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord Ana: %+v err=%v", cAna, err)
	}
	// Bia reutiliza o nome "qa" (sem onda aberta de Ana).
	if _, err := s.RegistrarCoord(ctxBia, Registro{
		Nome: "qa", Pane: "t9", Runtime: RuntimeHerdrCore, CanalRuntime: "sb", CoreID: "core-bia", InstanciaReceptorID: "rcp-bia",
	}); err != nil {
		t.Fatalf("RegistrarCoord Bia: %v", err)
	}
	// Bia NÃO pode ler o vínculo histórico de Ana!
	if v, err := s.ConsultarVinculoInstancia(ctxBia, *cAna.VinculoInstanciaID); err == nil {
		t.Fatalf("B1 falhou: Bia leu vínculo histórico de Ana: %+v", v)
	}
	// Ana continua podendo ler seu próprio vínculo histórico.
	vAna, err := s.ConsultarVinculoInstancia(ctxAna, *cAna.VinculoInstanciaID)
	if err != nil || vAna == nil || vAna.InstanciaReceptorID != "rcp-ana" {
		t.Fatalf("Ana deveria ler seu próprio vínculo: %+v err=%v", vAna, err)
	}
}

// TestR2_S10_TrocaDeEnderecoNaoHerdaReceptorAntigo comprova S10: registrar o coordenador em
// novo core/endereço sem --receptor cria vínculo limpo sem herdar receptor nem fingerprint antigos.
func TestR2_S10_TrocaDeEnderecoNaoHerdaReceptorAntigo(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ana, _ := s.GarantirUsuario(ctx, "ana", "Ana")
	ctxAna := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-s10", Hostname: "h10"}), VersaoAPIDesktop)

	c1, err := s.RegistrarCoord(ctxAna, Registro{
		Nome: "qa", Pane: "t7", Runtime: RuntimeHerdrCore, CanalRuntime: "sa", CoreID: "core-A",
		InstanciaReceptorID: "rcp-A", InstanciaFingerprint: `{"pid":123}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.RegistrarCoord(ctxAna, Registro{
		Nome: "qa", Pane: "t8", Runtime: RuntimeHerdrCore, CanalRuntime: "sb", CoreID: "core-B",
	})
	if err != nil {
		t.Fatal(err)
	}
	if c2.InstanciaReceptorID != "" || c2.InstanciaFingerprint != "" {
		t.Fatalf("S10 falhou: herdou receptor/fingerprint antigos em core-B/t8: %+v", c2)
	}
	// Vínculo histórico c1 permanece intacto.
	v1, err := s.ConsultarVinculoInstancia(ctxAna, *c1.VinculoInstanciaID)
	if err != nil || v1.InstanciaReceptorID != "rcp-A" {
		t.Fatalf("vínculo histórico v1 alterado: %+v err=%v", v1, err)
	}
}

// TestR2_B5_ConfirmarEntregaAvisoCIExigeReservaAtiva comprova B5: ConfirmarEntregaAvisoCI
// recusa baixa sem reserva ativa ou com emissor divergente, preservando os avisos pendentes.
func TestR2_B5_ConfirmarEntregaAvisoCIExigeReservaAtiva(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ana, _ := s.GarantirUsuario(ctx, "ana", "Ana")
	ctxAna := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-b5", Hostname: "h5"}), VersaoAPIDesktop)

	c, err := s.RegistrarCoord(ctxAna, Registro{Nome: "coord-b5", Pane: "t7", Runtime: RuntimeHerdrCore, CoreID: "core-b5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AssinarCI(ctxAna, &c, AssinaturaCI{
		Forja: ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 94, MRURL: "https://github.com/BasisTI/orq/pull/94",
		Assinante: "coord-b5", Coordenador: "coord-b5", PaneID: "t7",
	}); err != nil {
		t.Fatal(err)
	}
	obs, err := s.RegistrarObservacaoCI(ctxAna, ObservacaoCI{
		Forja: ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 94, MRURL: "https://github.com/BasisTI/orq/pull/94",
		SHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", PipelineID: 1, PipelineStatus: "failed",
	})
	if err != nil {
		t.Fatal(err)
	}
	sig, _, err := s.RegistrarSinalCI(ctxAna, SinalCI{
		ObservacaoID: obs.ID, Forja: ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 94, MRURL: "https://github.com/BasisTI/orq/pull/94",
		PipelineID: 1, PipelineStatus: "failed", PipelineSource: "pull_request", SHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Job: "unit", JobID: 101, Tentativa: 1, Status: "failed",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Sem reserva -> DEVE falhar com sem_reserva_ativa e manter aviso pendente!
	if err := s.ConfirmarEntregaAvisoCI(ctxAna, "emissor-sem-reserva", ChaveAvisoCI{SinalID: sig.ID, Assinante: "coord-b5"}, StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "sem_reserva_ativa" {
		t.Fatalf("B5 falhou: esperava sem_reserva_ativa sem reserva, veio %v", err)
	}
	avs, err := s.AvisosCIPendentes(ctxAna)
	if err != nil || len(avs) != 1 {
		t.Fatalf("aviso deveria continuar pendente após recusa: %+v err=%v", avs, err)
	}
	// S11: AssinarCI sem --us herdou o vínculo Desktop do coordenador!
	if avs[0].Vinculo == nil || avs[0].Vinculo.Runtime != RuntimeHerdrCore {
		t.Fatalf("S11 falhou: aviso CI sem --us deveria herdar vínculo Desktop do coordenador: %+v", avs[0].Vinculo)
	}

	// Com reserva por emissor-1 -> emissor-2 é recusado; emissor-1 confirma com sucesso.
	res, err := s.ReservarAvisosCI(ctxAna, "emissor-1", []ChaveAvisoCI{{SinalID: sig.ID, Assinante: "coord-b5"}})
	if err != nil || len(res) != 1 {
		t.Fatalf("ReservarAvisosCI: %+v err=%v", res, err)
	}
	if err := s.ConfirmarEntregaAvisoCI(ctxAna, "emissor-2", ChaveAvisoCI{SinalID: sig.ID, Assinante: "coord-b5"}, StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "emissor_divergente" {
		t.Fatalf("esperava emissor_divergente para emissor-2, veio %v", err)
	}
	if err := s.ConfirmarEntregaAvisoCI(ctxAna, "emissor-1", ChaveAvisoCI{SinalID: sig.ID, Assinante: "coord-b5"}, StatusAvisoEntregue, ""); err != nil {
		t.Fatalf("confirmação válida por emissor-1 falhou: %v", err)
	}
}

// TestR2_B7_SnapshotELerCacheSessaoDesktop comprova B7: SnapshotWeb e carregarUS leem
// o cache particionado da sessão Desktop (e não a chave vazia legada), e LerCache devolve
// a linha Desktop com segredos filtrados.
func TestR2_B7_SnapshotELerCacheSessaoDesktop(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ana, _ := s.GarantirUsuario(ctx, "ana", "Ana")
	ctxAna := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-b7", Hostname: "h7"}), VersaoAPIDesktop)
	if _, err := s.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}

	c, err := s.RegistrarCoord(ctxAna, Registro{
		Nome: "coord-b7", Pane: "t7", Projeto: "orq", Runtime: RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-A",
	})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := s.CriarOnda(ctxAna, c, NovaOnda{
		Titulo: "Onda B7", Nome: "onda-b7", US: []refs.US{{Projeto: "orq", Ref: 159}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctxAna, &c, refs.US{Projeto: "orq", Ref: 159}, MudancaStatus{Status: "exec", Pane: ptr("t8")}); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(ctxAna, FonteHerdr, "sessao:herdr-core:qa:core-A", SessaoHerdr{
		Runtime: RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-A",
		Panes: map[string]PaneHerdr{
			"t7": {Status: "working", Rotulo: "coord-b7", Labels: map[string]string{"orq.onda": "1", "token_envio": "segredo"}},
			"t8": {Status: "working", Nome: "tg-159_exec"},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// LerCache devolve explicitamente a linha Desktop sem segredos.
	linhas, err := s.LerCache(ctxAna, FonteHerdr)
	if err != nil {
		t.Fatal(err)
	}
	achouDesktop := false
	for k, l := range linhas {
		if strings.Contains(k, "herdr-core:qa:core-A") {
			achouDesktop = true
			if strings.Contains(string(l.Valor), "segredo") || strings.Contains(string(l.Valor), "token_envio") {
				t.Fatalf("segredo vazou no cache Desktop: %s", string(l.Valor))
			}
		}
	}
	if !achouDesktop {
		t.Fatalf("LerCache não retornou linha Desktop: %+v", linhas)
	}

	// SnapshotWeb lê o status working de t7 e t8 na sessão Desktop e preenche Fontes[herdr].
	sw, err := s.SnapshotWeb(ctxAna, false)
	if err != nil {
		t.Fatal(err)
	}
	if sw.Fontes[FonteHerdr].AtualizadoEm == nil {
		t.Fatalf("B7 falhou: Fontes[herdr].AtualizadoEm nulo mesmo com cache Desktop preenchido")
	}
	if len(sw.Coordenadores) != 1 || sw.Coordenadores[0].Herdr == nil || sw.Coordenadores[0].Herdr.Status == nil || *sw.Coordenadores[0].Herdr.Status != "working" {
		t.Fatalf("B7 falhou no coordenador: %+v", sw.Coordenadores)
	}
	u := sw.Coordenadores[0].Ondas[0].US[0]
	if u.Herdr == nil || u.Herdr.Status == nil || *u.Herdr.Status != "working" {
		t.Fatalf("B7 falhou na US t8: %+v", u.Herdr)
	}
	if p := sw.PanesCoord[onda.ID]; p.Indisponivel || p.Rotulo != "coord-b7" {
		t.Fatalf("B7 falhou em PanesCoord: %+v", p)
	}
}
