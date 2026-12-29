package pendencias_test

import (
	"context"
	"os"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

type sinkReciboR3 struct{ chamadas int }

func (s *sinkReciboR3) EntregarAoAgente(_ context.Context, chave, inst, _ string) (string, error) {
	s.chamadas++
	return "ev:" + inst + ":" + chave, nil
}

func TestR3_S12_PendenciasRecuperaReciboSemReenviar(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-s12", Hostname: "m-pend-s12"}),
		central.VersaoAPIDesktop,
	)

	dir, err := os.MkdirTemp("/tmp", "rcp-pend-s12-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	instID := runtime.GerarInstanciaID()
	sink := &sinkReciboR3{}
	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-p", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-p",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":9}`,
	})
	if err != nil || c.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	rcp := &runtime.Receptor{InstanciaID: instID, VinculoInstanciaID: *c.VinculoInstanciaID, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()

	onda, err := st.CriarOnda(ctx, c, central.NovaOnda{Nome: "onda-p", Titulo: "Onda P", US: []refs.US{{Projeto: "orq", Ref: 159}}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.AbrirPendencia(ctx, &c, refs.US{Projeto: "orq", Ref: 159}, "duvida", "Confirmar?", "Confirmar?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &c, refs.Pend{US: refs.US{Projeto: "orq", Ref: 159}, Numero: p.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}

	avisos, err := st.AvisosPendentes(ctx)
	if err != nil || len(avisos) != 1 {
		t.Fatalf("AvisosPendentes: len=%d err=%v", len(avisos), err)
	}
	chaveDuravel := central.ChaveDuravelAviso(avisos[0])

	resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID,
		VinculoInstanciaID:  *c.VinculoInstanciaID,
		ChaveOperacao:       chaveDuravel,
		ChavesItens:         []string{chaveDuravel},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "aviso-1",
	})
	if err != nil || resp.Estado != runtime.EntregaEntregue {
		t.Fatalf("EnviarParaReceptor: resp=%+v err=%v", resp, err)
	}
	if sink.chamadas != 1 {
		t.Fatalf("esperado 1 chamada no sink, houve %d", sink.chamadas)
	}

	ch := central.ChaveAvisoEntrega{
		Chave:              chaveDuravel,
		OndaID:             onda.ID,
		Projeto:            "orq",
		Ref:                159,
		Coordenador:        "coord-p",
		VinculoInstanciaID: c.VinculoInstanciaID,
		TipoEfeito:         central.TipoEfeitoRespostaPendencia,
		Referencia:         avisos[0].Pendencia.Chave,
		Versao:             avisos[0].Pendencia.RespostaVersao,
		TipoAviso:          avisos[0].Tipo,
		PendNumero:         avisos[0].Pendencia.Numero,
	}
	if _, err := st.ReservarAvisos(ctx, "emissor-antigo", []central.ChaveAvisoEntrega{ch}); err != nil {
		t.Fatalf("ReservarAvisos: %v", err)
	}
	if err := st.ConfirmarEntregaAvisos(ctx, "emissor-antigo", []central.ChaveAvisoEntrega{ch}, central.StatusAvisoIncerta, "queda"); err != nil {
		t.Fatalf("ConfirmarEntregaAvisos incerta: %v", err)
	}

	svc := &pendencias.Servico{
		St:        st,
		Av:        pendencias.Roteado{DirEstado: dir},
		DirEstado: dir,
	}
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar: %v", err)
	}
	if sink.chamadas != 1 {
		t.Fatalf("S12 falhou: sink foi chamado novamente (%d) em vez de recuperar recibo!", sink.chamadas)
	}
	restantes, err := st.AvisosPendentes(ctx)
	if err != nil || len(restantes) != 0 {
		t.Fatalf("esperado 0 avisos pendentes após recuperação por recibo, veio %d err=%v", len(restantes), err)
	}
}
