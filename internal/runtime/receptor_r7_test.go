package runtime_test

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
)

type sinkNaoChamadoR7 struct{}

func (sinkNaoChamadoR7) EntregarAoAgente(context.Context, string, string, string) (string, error) {
	return "nao-deveria-entregar", nil
}

func esperarListenerFechadoR7(t *testing.T, sock string, fecharCh <-chan error, inicio time.Time) {
	t.Helper()
	for {
		select {
		case err := <-fecharCh:
			t.Fatalf("Fechar retornou antes do esperado (err=%v)", err)
		default:
		}
		if _, err := os.Lstat(sock); err != nil {
			t.Fatalf("socket %s sumiu durante o dreno: %v", sock, err)
		}
		c, err := net.DialTimeout("unix", sock, 30*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		if time.Since(inicio) > 3*time.Second {
			t.Fatalf("listener de %s não fechou durante Fechar", sock)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Durante o dreno de Fechar o socket permanece no disco, um segundo receptor do mesmo ID é
// recusado pela posse exclusiva sem apagar o socket, e ao final o socket é removido e um novo
// receptor sobe recuperando o recibo persistido; se o caminho for substituído por outro inode,
// o receptor antigo não o remove (B4 R7).
func TestR7_SocketPreservadoDuranteDrenoEImpedeSobreposicao(t *testing.T) {
	t.Run("dreno_posse_exclusiva_e_retomada", func(t *testing.T) {
		ctx := context.Background()
		dir, err := os.MkdirTemp("/tmp", "rcp-r7-qa-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		inst := "qa-r7"
		sink := &sinkBloqueanteR6{iniciou: make(chan struct{}), liberar: make(chan struct{})}
		rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r7", CoreID: "core-r7", EnderecoHC: "t1", TerminalPID: 101, TerminalCreatedMs: 1700001, DirEstado: dir, Sink: sink}
		if err := rcp.Iniciar(); err != nil {
			t.Fatalf("Iniciar: %v", err)
		}
		t.Cleanup(func() { _ = rcp.Fechar() })
		sock := rcp.SocketPath
		infoInicial, err := os.Lstat(sock)
		if err != nil {
			t.Fatal(err)
		}

		type resCliente struct {
			resp runtime.RespostaReceptor
			err  error
		}
		cliCh := make(chan resCliente, 1)
		initID1 := sondarInitIDTeste(t, ctx, dir, inst, "tent-r7")
		go func() {
			resp, err := runtime.EnviarParaReceptor(ctx, sock, runtime.RequisicaoReceptor{
				InstanciaReceptorID: inst,
				IdInicializacao:     initID1,
				TentativaID:         "tent-r7",
				CoreID:              "core-r7",
				PaneID:              "t1",
				TerminalPID:         101,
				TerminalCreatedMs:   1700001,
				ChaveOperacao:       "op1",
				TipoOperacao:        "despacho",
				Texto:               "mensagem",
			})
			cliCh <- resCliente{resp, err}
		}()
		select {
		case <-sink.iniciou:
		case <-time.After(3 * time.Second):
			t.Fatal("entrega não iniciou")
		}

		fecharCh := make(chan error, 1)
		go func() { fecharCh <- rcp.Fechar() }()
		esperarListenerFechadoR7(t, sock, fecharCh, time.Now())

		infoDreno, err := os.Lstat(sock)
		if err != nil || !os.SameFile(infoInicial, infoDreno) {
			t.Fatalf("socket deveria permanecer no disco com o mesmo inode durante o dreno: err=%v", err)
		}
		sucessor := &runtime.Receptor{InstanciaID: inst, DirEstado: dir, Sink: &sinkBloqueanteR6{iniciou: make(chan struct{}), liberar: make(chan struct{})}}
		if err := sucessor.Iniciar(); err == nil {
			_ = sucessor.Fechar()
			t.Fatal("segundo receptor com o mesmo InstanciaID deveria ser recusado durante o dreno")
		} else if !strings.Contains(err.Error(), "receptor já ativo") {
			t.Fatalf("erro de posse exclusiva inesperado: %v", err)
		}
		if _, err := os.Lstat(sock); err != nil {
			t.Fatalf("tentativa do sucessor não pode apagar o socket do receptor em dreno: %v", err)
		}

		close(sink.liberar)
		select {
		case rc := <-cliCh:
			if rc.err != nil || rc.resp.Estado != runtime.EntregaEntregue || rc.resp.ReciboID == "" {
				t.Fatalf("cliente deveria receber JSON entregue completo: resp=%+v err=%v", rc.resp, rc.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cliente não recebeu resposta")
		}
		select {
		case err := <-fecharCh:
			if err != nil {
				t.Fatalf("Fechar retornou erro: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Fechar não retornou")
		}
		if _, err := os.Lstat(sock); !os.IsNotExist(err) {
			t.Fatalf("socket deveria ser removido após o dreno: err=%v", err)
		}

		novo := &runtime.Receptor{InstanciaID: inst, DirEstado: dir, Sink: &sinkBloqueanteR6{iniciou: make(chan struct{}), liberar: make(chan struct{})}}
		if err := novo.Iniciar(); err != nil {
			t.Fatalf("novo receptor deveria subir após Fechar: %v", err)
		}
		defer func() { _ = novo.Fechar() }()
		recibos, err := runtime.ConsultarRecibosReceptor(ctx, novo.SocketPath, inst, 0, []string{"op1"})
		if err != nil {
			t.Fatalf("consultar recibos no novo receptor: %v", err)
		}
		if rec := recibos["op1"]; rec.Estado != runtime.EntregaEntregue || rec.ReciboID == "" {
			t.Fatalf("novo receptor deveria recuperar o recibo persistido: %+v", recibos)
		}
	})

	t.Run("samefile_nao_remove_inode_diferente", func(t *testing.T) {
		ctx := context.Background()
		dir, err := os.MkdirTemp("/tmp", "rcp-r7-qb-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		inst := "qb-r7"
		sink := &sinkBloqueanteR6{iniciou: make(chan struct{}), liberar: make(chan struct{})}
		rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r7", CoreID: "core-r7", EnderecoHC: "t1", TerminalPID: 101, TerminalCreatedMs: 1700001, DirEstado: dir, Sink: sink}
		if err := rcp.Iniciar(); err != nil {
			t.Fatalf("Iniciar: %v", err)
		}
		t.Cleanup(func() { _ = rcp.Fechar() })
		sock := rcp.SocketPath
		cliCh := make(chan error, 1)
		initID2 := sondarInitIDTeste(t, ctx, dir, inst, "tent-r7")
		go func() {
			_, err := runtime.EnviarParaReceptor(ctx, sock, runtime.RequisicaoReceptor{
				InstanciaReceptorID: inst,
				IdInicializacao:     initID2,
				TentativaID:         "tent-r7",
				CoreID:              "core-r7",
				PaneID:              "t1",
				TerminalPID:         101,
				TerminalCreatedMs:   1700001,
				ChaveOperacao:       "op1",
				TipoOperacao:        "despacho",
				Texto:               "mensagem",
			})
			cliCh <- err
		}()
		select {
		case <-sink.iniciou:
		case <-time.After(3 * time.Second):
			t.Fatal("entrega não iniciou")
		}
		fecharCh := make(chan error, 1)
		go func() { fecharCh <- rcp.Fechar() }()
		esperarListenerFechadoR7(t, sock, fecharCh, time.Now())

		// Substitui externamente o caminho por outro inode (arquivo do "sucessor").
		if err := os.Remove(sock); err != nil {
			t.Fatalf("remover socket para substituição externa: %v", err)
		}
		if err := os.WriteFile(sock, []byte("sucessor"), 0o600); err != nil {
			t.Fatal(err)
		}
		close(sink.liberar)
		select {
		case <-cliCh:
		case <-time.After(3 * time.Second):
			t.Fatal("cliente não terminou")
		}
		select {
		case <-fecharCh:
		case <-time.After(3 * time.Second):
			t.Fatal("Fechar não retornou")
		}
		conteudo, err := os.ReadFile(sock)
		if err != nil || string(conteudo) != "sucessor" {
			t.Fatalf("receptor antigo não pode remover arquivo de inode diferente: err=%v conteúdo=%q", err, string(conteudo))
		}
	})
}

// Conexão aceita que nunca envia pedido não pode fazer Fechar esperar o deadline de 30 s (B4 R7).
func TestR7_FecharComConexaoOciosaSemPedidoRetornaRapido(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rcp-r7-ociosa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rcp := &runtime.Receptor{InstanciaID: "ociosa-r7", DirEstado: dir, Sink: sinkNaoChamadoR7{}}
	if err := rcp.Iniciar(); err != nil {
		t.Fatalf("Iniciar: %v", err)
	}
	t.Cleanup(func() { _ = rcp.Fechar() })
	conn, err := net.Dial("unix", rcp.SocketPath)
	if err != nil {
		t.Fatalf("conectar cliente ocioso: %v", err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	inicio := time.Now()
	fecharCh := make(chan error, 1)
	go func() { fecharCh <- rcp.Fechar() }()
	select {
	case err := <-fecharCh:
		if err != nil {
			t.Fatalf("Fechar retornou erro: %v", err)
		}
		if dur := time.Since(inicio); dur >= 500*time.Millisecond {
			t.Fatalf("Fechar com conexão ociosa demorou %s (esperado <500ms)", dur)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Fechar ficou bloqueado aguardando conexão ociosa sem pedido")
	}
}
