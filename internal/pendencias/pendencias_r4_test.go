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

type sinkReciboR4 struct{ chamadas int }

func (s *sinkReciboR4) EntregarAoAgente(_ context.Context, chave, inst, _ string) (string, error) {
	s.chamadas++
	return "ev:" + inst + ":" + chave, nil
}

// Pendências end-to-end: aviso durável em 'incerta' + recibo válido gravado no receptor; ao
// chamar Servico.Avisar, a reconciliação somente-leitura promove para 'entregue' no banco com
// 0 novos envios (B4/S12 R4).
func TestR4_S12_PendenciasReconciliaIncertezaComReciboEm0Envios(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-s12-r4", Hostname: "m-pend-s12-r4"}),
		central.VersaoAPIDesktop,
	)

	dir, err := os.MkdirTemp("/tmp", "rcp-pend-s12-r4-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	instID := runtime.GerarInstanciaID()
	sink := &sinkReciboR4{}
	c, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-p-r4", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-p-r4",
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

	u := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, c, central.NovaOnda{Nome: "onda-p-r4", Titulo: "Onda P R4", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.AbrirPendencia(ctx, &c, u, "duvida", "Confirmar?", "Confirmar?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &c, refs.Pend{US: u, Numero: p.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}

	avisos, err := st.AvisosPendentes(ctx)
	if err != nil || len(avisos) != 1 {
		t.Fatalf("AvisosPendentes: len=%d err=%v", len(avisos), err)
	}
	chaveDuravel := central.ChaveDuravelAviso(avisos[0])
	// Recibo real gravado no receptor (entrega efetiva antes da incerteza no banco).
	resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID,
		VinculoInstanciaID:  *c.VinculoInstanciaID,
		ChaveOperacao:       chaveDuravel,
		ChavesItens:         []string{chaveDuravel},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "aviso-1",
	})
	if err != nil || resp.Estado != runtime.EntregaEntregue || resp.ReciboID == "" {
		t.Fatalf("EnviarParaReceptor: resp=%+v err=%v", resp, err)
	}
	if sink.chamadas != 1 {
		t.Fatalf("esperado 1 chamada no sink, houve %d", sink.chamadas)
	}

	ch := central.ChaveAvisoEntrega{
		Chave:              chaveDuravel,
		OndaID:             onda.ID,
		Projeto:            u.Projeto,
		Ref:                u.Ref,
		Coordenador:        c.Nome,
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
	if incertas, _ := st.AvisosIncertosParaReconciliar(ctx); len(incertas) != 1 {
		t.Fatalf("aviso deveria constar em AvisosIncertosParaReconciliar antes do ciclo, veio %d", len(incertas))
	}

	svc := &pendencias.Servico{
		St:        st,
		Av:        pendencias.Roteado{DirEstado: dir},
		DirEstado: dir,
	}
	enviosAntes := sink.chamadas
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar: %v", err)
	}
	if sink.chamadas != enviosAntes {
		t.Fatalf("reconciliação não pode reenviar texto: envios antes=%d depois=%d", enviosAntes, sink.chamadas)
	}
	entregues, err := st.ListarAvisosEntrega(ctx, &u, central.StatusAvisoEntregue)
	if err != nil || len(entregues) != 1 || entregues[0].Chave != chaveDuravel || entregues[0].Status != central.StatusAvisoEntregue {
		t.Fatalf("aviso deveria estar durável como entregue no banco: %+v err=%v", entregues, err)
	}
	if incertas, _ := st.ListarAvisosEntrega(ctx, &u, central.StatusAvisoIncerta); len(incertas) != 0 {
		t.Fatalf("não deve restar aviso incerta após reconciliação: %+v", incertas)
	}
	if restantes, _ := st.AvisosPendentes(ctx); len(restantes) != 0 {
		t.Fatalf("esperado 0 avisos pendentes, veio %d", len(restantes))
	}
}
