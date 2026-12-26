package runtime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
)

type sinkBloqueanteR6 struct {
	iniciou chan struct{}
	liberar chan struct{}
}

func (s *sinkBloqueanteR6) EntregarAoAgente(_ context.Context, chave, inst, _ string) (string, error) {
	close(s.iniciou)
	<-s.liberar
	return "evidencia-" + inst + "-" + chave, nil
}

// Receptor.Fechar() espera a entrega em andamento gravar o recibo final e escrever a resposta
// JSON ao cliente antes de retornar e remover o socket (B4 R6).
func TestR6_B4_ReceptorFecharAguardaEntregaEmVoo(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r6-fechar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	inst := runtime.GerarInstanciaID()
	sink := &sinkBloqueanteR6{iniciou: make(chan struct{}), liberar: make(chan struct{})}
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r6", CoreID: "c-r6", EnderecoHC: "t1", TerminalPID: 61, TerminalCreatedMs: 1706, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rcp.Fechar() })

	type resCliente struct {
		resp runtime.RespostaReceptor
		err  error
	}
	cliCh := make(chan resCliente, 1)
	initID := sondarInitIDTeste(t, ctx, dir, inst, "tent-r6")
	go func() {
		resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: inst,
			IdInicializacao:     initID,
			TentativaID:         "tent-r6",
			CoreID:              "c-r6",
			PaneID:              "t1",
			TerminalPID:         61,
			TerminalCreatedMs:   1706,
			ChaveOperacao:       "op1",
			TipoOperacao:        "despacho",
			Texto:               "mensagem",
		})
		cliCh <- resCliente{resp: resp, err: err}
	}()

	select {
	case <-sink.iniciou:
	case <-time.After(3 * time.Second):
		t.Fatal("entrega não iniciou no receptor")
	}

	fecharCh := make(chan error, 1)
	go func() { fecharCh <- rcp.Fechar() }()
	select {
	case err := <-fecharCh:
		t.Fatalf("Fechar retornou antes de a entrega em voo concluir: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(sink.liberar)
	select {
	case rc := <-cliCh:
		if rc.err != nil || rc.resp.Estado != runtime.EntregaEntregue || rc.resp.ReciboID == "" {
			t.Fatalf("cliente deveria receber JSON entregue completo: resp=%+v err=%v", rc.resp, rc.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cliente não recebeu resposta do receptor")
	}
	select {
	case err := <-fecharCh:
		if err != nil {
			t.Fatalf("Fechar retornou erro: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Fechar não retornou após liberar a entrega")
	}

	logPath := filepath.Join(dir, "receptores", inst+".recibos.json")
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ler recibos.json: %v", err)
	}
	var recibos map[string]runtime.EstadoRecibo
	if err := json.Unmarshal(raw, &recibos); err != nil {
		t.Fatalf("recibos.json inválido: %v", err)
	}
	if recibos["op1"].Estado != runtime.EntregaEntregue || recibos["op1"].ReciboID == "" {
		t.Fatalf("recibo final deveria estar persistido como entregue: %+v", recibos)
	}
	if _, err := os.Stat(rcp.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("socket deveria ter sido removido somente após o dreno: %v", err)
	}
}
