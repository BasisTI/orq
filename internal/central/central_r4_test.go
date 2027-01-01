package central_test

import (
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestR4_B5_ReciboVazioRecusado(t *testing.T) {
	st, ctx := abrirStoreR3(t, "m-b5-r4")

	// --- ConfirmarEntregaAvisoCI (CI) ---
	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-b5-r4", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-b5-r4",
		InstanciaReceptorID: "rcp-b5-r4", InstanciaFingerprint: `{"pid":50}`,
	})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	mrURL := "https://github.com/BasisTI/app/pull/555"
	if _, err := st.AssinarCI(ctx, &c, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 555, MRURL: mrURL,
		Assinante: "coord-b5-r4", Coordenador: "coord-b5-r4", PaneID: "t7", JobsObrigatorios: "unit",
	}); err != nil {
		t.Fatalf("AssinarCI: %v", err)
	}
	obs, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 555, MRURL: mrURL,
		SHA: "5555555555555555555555555555555555555555", PipelineID: 1, PipelineStatus: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}
	sinal, _, err := st.RegistrarSinalCI(ctx, central.SinalCI{
		ObservacaoID: obs.ID, Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/app", MRIID: 555, MRURL: mrURL,
		PipelineID: 1, PipelineStatus: "failed", PipelineSource: "pull_request", SHA: obs.SHA,
		Job: "unit", JobID: 5501, Tentativa: 1, Status: "failed",
	})
	if err != nil {
		t.Fatalf("RegistrarSinalCI: %v", err)
	}
	chaveCI := central.ChaveAvisoCI{SinalID: sinal.ID, Assinante: "coord-b5-r4"}
	res, err := st.ReservarAvisosCI(ctx, "emissor-a", []central.ChaveAvisoCI{chaveCI})
	if err != nil || len(res) != 1 {
		t.Fatalf("ReservarAvisosCI: len=%d err=%v", len(res), err)
	}
	if err := st.ConfirmarEntregaAvisoCI(ctx, "emissor-a", chaveCI, central.StatusAvisoIncerta, "queda"); err != nil {
		t.Fatalf("ConfirmarEntregaAvisoCI incerta: %v", err)
	}
	for _, motivo := range []string{"recibo:", "recibo:   ", "recibo::"} {
		err := st.ConfirmarEntregaAvisoCI(ctx, "outro-emissor", chaveCI, central.StatusAvisoEntregue, motivo)
		if err == nil {
			t.Fatalf("ConfirmarEntregaAvisoCI com motivo %q deveria ser recusado", motivo)
		}
		if code := output.AsError(err).Code; code != "recibo_invalido" {
			t.Fatalf("ConfirmarEntregaAvisoCI motivo %q: esperado recibo_invalido, veio %q (%v)", motivo, code, err)
		}
	}
	incertosCI, err := st.AvisosCIIncertosParaReconciliar(ctx)
	if err != nil || len(incertosCI) != 1 {
		t.Fatalf("aviso de CI deve permanecer incerta após recibo vazio: len=%d err=%v", len(incertosCI), err)
	}

	// --- ConfirmarEntregaAvisos (pendências) ---
	onda, err := st.CriarOnda(ctx, c, central.NovaOnda{Nome: "onda-b5-r4", Titulo: "Onda B5 R4", US: []refs.US{{Projeto: "orq", Ref: 159}}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	p, err := st.AbrirPendencia(ctx, &c, refs.US{Projeto: "orq", Ref: 159}, "duvida", "Confirmar?", "Confirmar?")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &c, refs.Pend{US: refs.US{Projeto: "orq", Ref: 159}, Numero: p.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}
	avisos, err := st.AvisosPendentes(ctx)
	if err != nil || len(avisos) != 1 {
		t.Fatalf("AvisosPendentes: len=%d err=%v", len(avisos), err)
	}
	chaveDuravel := central.ChaveDuravelAviso(avisos[0])
	ch := central.ChaveAvisoEntrega{
		Chave:              chaveDuravel,
		OndaID:             onda.ID,
		Projeto:            "orq",
		Ref:                159,
		Coordenador:        c.Nome,
		VinculoInstanciaID: c.VinculoInstanciaID,
		TipoEfeito:         central.TipoEfeitoRespostaPendencia,
		Referencia:         avisos[0].Pendencia.Chave,
		Versao:             avisos[0].Pendencia.RespostaVersao,
		TipoAviso:          avisos[0].Tipo,
		PendNumero:         avisos[0].Pendencia.Numero,
	}
	reservadas, err := st.ReservarAvisos(ctx, "emissor-a", []central.ChaveAvisoEntrega{ch})
	if err != nil || len(reservadas) != 1 {
		t.Fatalf("ReservarAvisos: len=%d err=%v", len(reservadas), err)
	}
	if err := st.ConfirmarEntregaAvisos(ctx, "emissor-a", []central.ChaveAvisoEntrega{ch}, central.StatusAvisoIncerta, "queda"); err != nil {
		t.Fatalf("ConfirmarEntregaAvisos incerta: %v", err)
	}
	for _, motivo := range []string{"recibo:", "recibo:   ", "recibo::"} {
		err := st.ConfirmarEntregaAvisos(ctx, "outro-emissor", []central.ChaveAvisoEntrega{ch}, central.StatusAvisoEntregue, motivo)
		if err == nil {
			t.Fatalf("ConfirmarEntregaAvisos com motivo %q deveria ser recusado", motivo)
		}
		if code := output.AsError(err).Code; code != "recibo_invalido" {
			t.Fatalf("ConfirmarEntregaAvisos motivo %q: esperado recibo_invalido, veio %q (%v)", motivo, code, err)
		}
	}
	incertas, err := st.ListarAvisosEntrega(ctx, &refs.US{Projeto: "orq", Ref: 159}, central.StatusAvisoIncerta)
	if err != nil || len(incertas) != 1 || incertas[0].Chave != chaveDuravel {
		t.Fatalf("aviso de pendência deve permanecer incerta após recibo vazio: %+v err=%v", incertas, err)
	}
}
