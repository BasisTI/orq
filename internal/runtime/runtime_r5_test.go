package runtime_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/BasisTI/orq/internal/runtime"
)

type bufferSeguroR5 struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *bufferSeguroR5) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *bufferSeguroR5) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// TestHelperR5FIONREAD é o processo filho real do teste de FIONREAD: só atua quando chamado
// com ORQ_R5_HELPER_FIONREAD=1; fora disso retorna sem efeito (não é um teste TestR5_).
func TestHelperR5FIONREAD(t *testing.T) {
	if os.Getenv("ORQ_R5_HELPER_FIONREAD") != "1" {
		return
	}
	fifo := os.Getenv("ORQ_R5_FIFO")
	f, err := os.OpenFile(fifo, os.O_RDONLY, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper open fifo:", err)
		os.Exit(2)
	}
	buf := make([]byte, 16)
	_, _ = f.Read(buf)
	_ = f.Close()
	var n int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, 0, 0x541b, uintptr(unsafe.Pointer(&n))); errno != 0 {
		fmt.Fprintln(os.Stderr, "helper ioctl:", errno)
		os.Exit(3)
	}
	fmt.Printf("FIONREAD=%d\n", n)
	if marca := os.Getenv("ORQ_R5_MARKER"); marca != "" {
		_ = os.WriteFile(marca, []byte("ok"), 0o600)
	}
	time.Sleep(3 * time.Second)
	os.Exit(0)
}

func liberarFIFO(t *testing.T, fifo string) {
	t.Helper()
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Errorf("abrir FIFO para liberar: %v", err)
		return
	}
	_, _ = w.WriteString("libera\n")
	_ = w.Close()
}

// Filho real imprime "pronto" e lê apenas outro FIFO; após a escrita de "mensagem" libera
// "Carregando..." sem ler fd 0. Com 9 bytes ainda na fila de entrada, nunca pode confirmar:
// o receptor devolve incerta (B4 R5).
func TestR5_B4_RedesenhoANSISemLerPTYRetornaIncerta(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-ansi-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	fifo := criarFIFO(t, dir)
	marca := filepath.Join(dir, "pronto")
	script := "echo pronto; touch " + marca + "; IFS= read -r _ < " + fifo + "; echo Carregando...; sleep 3"

	inst := runtime.GerarInstanciaID()
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: inst,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", script},
		TimeoutAck:  900 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { encerrarSinkR4(t, sink) })
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r5", CoreID: "c-r5", EnderecoHC: "t1", TerminalPID: 51, TerminalCreatedMs: 1705, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()
	esperarArquivo(t, marca)

	go func() {
		time.Sleep(450 * time.Millisecond)
		liberarFIFO(t, fifo)
	}()
	resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: inst,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r5"),
		TentativaID:         "tent-r5",
		CoreID:              "c-r5",
		PaneID:              "t1",
		TerminalPID:         51,
		TerminalCreatedMs:   1705,
		ChaveOperacao:       "op1",
		TipoOperacao:        "despacho",
		Texto:               "mensagem",
	})
	if resp.Estado != runtime.EntregaIncerta {
		t.Fatalf("redesenho ANSI com mensagem ainda na fila do PTY deveria retornar incerta, veio %+v", resp)
	}
	if strings.Contains(resp.Evidencia, "consumo_pos_escrita") || resp.Evidencia != "" {
		t.Fatalf("não pode haver evidência de consumo com fila não lida: %q", resp.Evidencia)
	}
}

// Filho imprime FIONREAD do fd 0 (9 bytes ainda não lidos) sem ler a mensagem: a prova direta
// recusa e o receptor devolve incerta (B4 R5).
func TestR5_B4_FIONREADNaoZeroSemLerRetornaIncerta(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-fion-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	fifo := criarFIFO(t, dir)
	marca := filepath.Join(dir, "fionread-impresso")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	inst := runtime.GerarInstanciaID()
	out := &bufferSeguroR5{}
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: inst,
		DirEstado:   dir,
		Stdout:      out,
		Argv:        []string{exe, "-test.run=^TestHelperR5FIONREAD$"},
		Env:         []string{"ORQ_R5_HELPER_FIONREAD=1", "ORQ_R5_FIFO=" + fifo, "ORQ_R5_MARKER=" + marca},
		TimeoutAck:  900 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { encerrarSinkR4(t, sink) })
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r5", CoreID: "c-r5", EnderecoHC: "t1", TerminalPID: 51, TerminalCreatedMs: 1705, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()

	go func() {
		time.Sleep(450 * time.Millisecond)
		liberarFIFO(t, fifo)
	}()
	resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: inst,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r5"),
		TentativaID:         "tent-r5",
		CoreID:              "c-r5",
		PaneID:              "t1",
		TerminalPID:         51,
		TerminalCreatedMs:   1705,
		ChaveOperacao:       "op1",
		TipoOperacao:        "despacho",
		Texto:               "mensagem",
	})
	if resp.Estado != runtime.EntregaIncerta {
		t.Fatalf("FIONREAD>0 com mensagem não lida deveria retornar incerta, veio %+v", resp)
	}
	if !strings.Contains(out.String(), "FIONREAD=9") {
		t.Fatalf("filho deveria ter impresso FIONREAD=9 (9 bytes na fila), saída=%q", out.String())
	}
}

// Com observador hc ativo, saída isolada sem transição working/turn não confirma; transição
// working/turn pós-escrita confirma (B4 R5).
func TestR5_B4_ObservadorHCPriorizaTransicaoSobreStdout(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-obs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base := runtime.TerminalInfo{
		Address: "t7", PID: 778, CreatedMs: 1700000, State: "live", Status: "idle", Reported: true, Turn: 3,
	}

	t.Run("saida_isolada_sem_transicao_incerta", func(t *testing.T) {
		obs := &obsFakeR4{core: "core-hc-r5", term: base}
		inst := runtime.GerarInstanciaID()
		sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
			InstanciaID:  inst,
			DirEstado:    dir,
			Argv:         []string{"sh", "-c", "IFS= read -r l; echo progresso; sleep 3"},
			TimeoutAck:   400 * time.Millisecond,
			ObservadorHC: obs,
			EnderecoHC:   "t7",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { encerrarSinkR4(t, sink) })
		rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r5", CoreID: "c-r5", EnderecoHC: "t1", TerminalPID: 51, TerminalCreatedMs: 1705, DirEstado: dir, Sink: sink}
		if err := rcp.Iniciar(); err != nil {
			t.Fatal(err)
		}
		defer rcp.Fechar()
		resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: inst,
			IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r5"),
			TentativaID:         "tent-r5",
			CoreID:              "c-r5",
			PaneID:              "t1",
			TerminalPID:         51,
			TerminalCreatedMs:   1705,
			ChaveOperacao:       "op-hc-r5",
			TipoOperacao:        "despacho",
			Texto:               "mensagem",
		})
		if resp.Estado != runtime.EntregaIncerta {
			t.Fatalf("saída isolada sem transição hc deveria retornar incerta, veio %+v", resp)
		}
		if strings.Contains(resp.Evidencia, "consumo_pos_escrita") {
			t.Fatalf("prova direta não pode prevalecer sobre observador hc: %q", resp.Evidencia)
		}
	})

	for _, caso := range []struct {
		nome  string
		prova string
		fn    func(int, runtime.TerminalInfo) runtime.TerminalInfo
	}{
		{"working", "prova=hc_working", func(ch int, b runtime.TerminalInfo) runtime.TerminalInfo {
			if ch >= 3 {
				b.Status = "working"
				b.Reported = true
			}
			return b
		}},
		{"turn", "prova=hc_turn", func(ch int, b runtime.TerminalInfo) runtime.TerminalInfo {
			if ch >= 3 {
				b.Turn++
			}
			return b
		}},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			obs := &obsFakeR4{core: "core-hc-r5", term: base, fn: caso.fn}
			inst := runtime.GerarInstanciaID()
			sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
				InstanciaID:  inst,
				DirEstado:    dir,
				Argv:         []string{"sh", "-c", "IFS= read -r l; echo progresso; sleep 3"},
				TimeoutAck:   2 * time.Second,
				ObservadorHC: obs,
				EnderecoHC:   "t7",
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { encerrarSinkR4(t, sink) })
			rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r5", CoreID: "c-r5", EnderecoHC: "t1", TerminalPID: 51, TerminalCreatedMs: 1705, DirEstado: dir, Sink: sink}
			if err := rcp.Iniciar(); err != nil {
				t.Fatal(err)
			}
			defer rcp.Fechar()
			resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
				InstanciaReceptorID: inst,
				IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r5"),
				TentativaID:         "tent-r5",
				CoreID:              "c-r5",
				PaneID:              "t1",
				TerminalPID:         51,
				TerminalCreatedMs:   1705,
				ChaveOperacao:       "op-hc-" + caso.nome,
				TipoOperacao:        "despacho",
				Texto:               "mensagem",
			})
			if err != nil || resp.Estado != runtime.EntregaEntregue {
				t.Fatalf("transição %s no observador hc deveria entregar: resp=%+v err=%v", caso.nome, resp, err)
			}
			if !strings.Contains(resp.Evidencia, caso.prova) {
				t.Fatalf("evidência esperada com %s, veio %q", caso.prova, resp.Evidencia)
			}
		})
	}
}
