package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
)

func encerrarSinkR4(t *testing.T, s *runtime.SinkProcesso) {
	t.Helper()
	if s == nil {
		return
	}
	if pid := s.PID(); pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = s.Fechar()
}

func criarFIFO(t *testing.T, dir string) string {
	t.Helper()
	f := filepath.Join(dir, "bloqueio.fifo")
	if err := syscall.Mkfifo(f, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	return f
}

func esperarArquivo(t *testing.T, caminho string) {
	t.Helper()
	limite := time.Now().Add(3 * time.Second)
	for time.Now().Before(limite) {
		if _, err := os.Stat(caminho); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("arquivo marcador %s não apareceu", caminho)
}

// Positivo modo padrão (sem --prefixo-ack): filho real lê do PTY/stdin e imprime saída
// efetiva após ler; confirma 'entregue' com evidência atribuível (B4 R4).
func TestR4_B4_ModoPadraoPositivoConsumoPosEscrita(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-pos-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	inst := runtime.GerarInstanciaID()
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: inst,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", "IFS= read -r l; echo recebido-mensagem"},
		TimeoutAck:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	t.Cleanup(func() { encerrarSinkR4(t, sink) })
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r4", CoreID: "c-r4", EnderecoHC: "t1", TerminalPID: 41, TerminalCreatedMs: 1704, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()

	resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: inst,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r4"),
		TentativaID:         "tent-r4",
		CoreID:              "c-r4",
		PaneID:              "t1",
		TerminalPID:         41,
		TerminalCreatedMs:   1704,
		ChaveOperacao:       "op-default",
		TipoOperacao:        "despacho",
		Texto:               "instrucao-default",
	})
	if err != nil || resp.Estado != runtime.EntregaEntregue {
		t.Fatalf("modo padrão positivo deveria entregar: resp=%+v err=%v", resp, err)
	}
	esperado := fmt.Sprintf("pid=%d:inst=%s:chave=op-default:prova=consumo_pos_escrita", sink.PID(), inst)
	if resp.Evidencia != esperado {
		t.Fatalf("evidência divergente: esperado %q, veio %q", esperado, resp.Evidencia)
	}
}

// Adverso modo padrão: filho imprime texto ANTES do pedido e bloqueia em FIFO sem ler stdin;
// a saída pré-envio drenada nunca confirma e o receptor devolve incerta (0 leituras) (B4 R4).
func TestR4_B4_ModoPadraoAdversoFIFOSemLeituraIncerta(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-fifo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	fifo := criarFIFO(t, dir)
	marca := filepath.Join(dir, "pronto")
	script := "echo saida-antes; touch " + marca + "; exec cat " + fifo

	inst := runtime.GerarInstanciaID()
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: inst,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", script},
		TimeoutAck:  400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	t.Cleanup(func() { encerrarSinkR4(t, sink) })
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r4", CoreID: "c-r4", EnderecoHC: "t1", TerminalPID: 41, TerminalCreatedMs: 1704, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()
	esperarArquivo(t, marca)

	resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: inst,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r4"),
		TentativaID:         "tent-r4",
		CoreID:              "c-r4",
		PaneID:              "t1",
		TerminalPID:         41,
		TerminalCreatedMs:   1704,
		ChaveOperacao:       "op-fifo",
		TipoOperacao:        "despacho",
		Texto:               "nao-sera-lido",
	})
	if resp.Estado != runtime.EntregaIncerta {
		t.Fatalf("filho bloqueado sem ler stdin deveria retornar incerta, veio %+v", resp)
	}
	if strings.Contains(resp.Evidencia, "consumo") {
		t.Fatalf("saída pré-envio não pode virar evidência de consumo: %q", resp.Evidencia)
	}
}

// Adverso modo protocolo: filho imprime ACK:op1 ANTES do pedido e bloqueia em FIFO; o dreno
// pré-envio descarta o ACK anterior e o receptor devolve incerta (B4 R4).
func TestR4_B4_PrefixoAckAdversoAckPreEnvioDrenado(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-ackpre-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	fifo := criarFIFO(t, dir)
	marca := filepath.Join(dir, "pronto")
	script := "printf 'ACK:op1\\n'; touch " + marca + "; exec cat " + fifo

	inst := runtime.GerarInstanciaID()
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: inst,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", script},
		PrefixoAck:  "ACK:",
		TimeoutAck:  400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	t.Cleanup(func() { encerrarSinkR4(t, sink) })
	rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r4", CoreID: "c-r4", EnderecoHC: "t1", TerminalPID: 41, TerminalCreatedMs: 1704, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()
	esperarArquivo(t, marca)

	resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: inst,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r4"),
		TentativaID:         "tent-r4",
		CoreID:              "c-r4",
		PaneID:              "t1",
		TerminalPID:         41,
		TerminalCreatedMs:   1704,
		ChaveOperacao:       "op1",
		TipoOperacao:        "despacho",
		Texto:               "instrucao",
	})
	if resp.Estado != runtime.EntregaIncerta {
		t.Fatalf("ACK emitido antes da escrita deveria ser drenado e resultar incerta, veio %+v", resp)
	}
}

// Positivo e adversos do modo protocolo --prefixo-ack: ACK exato pós-escrita confirma;
// vazio, "ok" e substring são rejeitados (B4 R4).
func TestR4_B4_PrefixoAckExatoEVariantesRejeitadas(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-ack-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	t.Run("ack_exato_entregue", func(t *testing.T) {
		inst := runtime.GerarInstanciaID()
		sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
			InstanciaID: inst,
			DirEstado:   dir,
			Argv:        []string{"sh", "-c", "IFS= read -r l; printf 'ACK:op-1\\n'"},
			PrefixoAck:  "ACK:",
			TimeoutAck:  2 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { encerrarSinkR4(t, sink) })
		rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r4", CoreID: "c-r4", EnderecoHC: "t1", TerminalPID: 41, TerminalCreatedMs: 1704, DirEstado: dir, Sink: sink}
		if err := rcp.Iniciar(); err != nil {
			t.Fatal(err)
		}
		defer rcp.Fechar()
		resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: inst,
			IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r4"),
			TentativaID:         "tent-r4",
			CoreID:              "c-r4",
			PaneID:              "t1",
			TerminalPID:         41,
			TerminalCreatedMs:   1704,
			ChaveOperacao:       "op-1",
			TipoOperacao:        "despacho",
			Texto:               "instrucao",
		})
		if err != nil || resp.Estado != runtime.EntregaEntregue {
			t.Fatalf("ACK exato pós-escrita deveria entregar: %+v err=%v", resp, err)
		}
		if !strings.Contains(resp.Evidencia, "prova=ack") {
			t.Fatalf("evidência sem prova=ack: %q", resp.Evidencia)
		}
	})

	for _, caso := range []struct {
		nome   string
		script string
	}{
		{"vazio", "IFS= read -r l; printf 'ACK:\\n'; sleep 1"},
		{"ok", "IFS= read -r l; printf 'ACK:ok\\n'; sleep 1"},
		{"substring", "IFS= read -r l; printf 'ACK:op-1-extra\\n'; sleep 1"},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			inst := runtime.GerarInstanciaID()
			sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
				InstanciaID: inst,
				DirEstado:   dir,
				Argv:        []string{"sh", "-c", caso.script},
				PrefixoAck:  "ACK:",
				TimeoutAck:  350 * time.Millisecond,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { encerrarSinkR4(t, sink) })
			rcp := &runtime.Receptor{InstanciaID: inst, TentativaID: "tent-r4", CoreID: "c-r4", EnderecoHC: "t1", TerminalPID: 41, TerminalCreatedMs: 1704, DirEstado: dir, Sink: sink}
			if err := rcp.Iniciar(); err != nil {
				t.Fatal(err)
			}
			defer rcp.Fechar()
			resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
				InstanciaReceptorID: inst,
				IdInicializacao:     sondarInitIDTeste(t, ctx, dir, inst, "tent-r4"),
				TentativaID:         "tent-r4",
				CoreID:              "c-r4",
				PaneID:              "t1",
				TerminalPID:         41,
				TerminalCreatedMs:   1704,
				ChaveOperacao:       "op-1",
				TipoOperacao:        "despacho",
				Texto:               "instrucao",
			})
			if resp.Estado != runtime.EntregaIncerta {
				t.Fatalf("ACK %s deveria ser rejeitado como incerta, veio %+v", caso.nome, resp)
			}
		})
	}
}

type obsFakeR4 struct {
	mu   sync.Mutex
	core string
	term runtime.TerminalInfo
	fn   func(chamada int, base runtime.TerminalInfo) runtime.TerminalInfo
	n    int
}

func (o *obsFakeR4) CoreInfo(context.Context) (runtime.InfoCore, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return runtime.InfoCore{CoreID: o.core}, nil
}

func (o *obsFakeR4) ObterTerminal(_ context.Context, _ string) (runtime.TerminalInfo, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.n++
	if o.fn != nil {
		return o.fn(o.n, o.term), nil
	}
	return o.term, nil
}

// Positivo e adversos do observador hc: transição working/turn pós-escrita no mesmo terminal
// confirma; troca de pid é recusada e ausência de transição expira incerta (B4 R4).
func TestR4_B4_ObservadorHCPositiveETrocaOuSemTransicao(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-hc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	base := runtime.TerminalInfo{
		Address: "t7", PID: 555, CreatedMs: 1700000, State: "live", Status: "idle", Reported: true, Turn: 5,
	}

	novoSink := func(t *testing.T, obs runtime.ObservadorHC) (string, *runtime.SinkProcesso) {
		t.Helper()
		inst := runtime.GerarInstanciaID()
		sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
			InstanciaID:  inst,
			DirEstado:    dir,
			Argv:         []string{"sh", "-c", "IFS= read -r l; sleep 5"},
			TimeoutAck:   3 * time.Second,
			ObservadorHC: obs,
			EnderecoHC:   "t7",
		})
		if err != nil {
			t.Fatalf("IniciarSinkProcesso: %v", err)
		}
		t.Cleanup(func() { encerrarSinkR4(t, sink) })
		return inst, sink
	}

	t.Run("working_pos_escrita", func(t *testing.T) {
		obs := &obsFakeR4{core: "core-hc", term: base, fn: func(ch int, b runtime.TerminalInfo) runtime.TerminalInfo {
			if ch >= 3 {
				b.Status = "working"
				b.Reported = true
			}
			return b
		}}
		inst, sink := novoSink(t, obs)
		ev, err := sink.EntregarAoAgente(ctx, "op-hc", inst, "instrucao")
		if err != nil || !strings.Contains(ev, "prova=hc_working") {
			t.Fatalf("transição working deveria confirmar hc_working: ev=%q err=%v", ev, err)
		}
	})

	t.Run("turn_pos_escrita", func(t *testing.T) {
		obs := &obsFakeR4{core: "core-hc", term: base, fn: func(ch int, b runtime.TerminalInfo) runtime.TerminalInfo {
			if ch >= 3 {
				b.Turn++
			}
			return b
		}}
		inst, sink := novoSink(t, obs)
		ev, err := sink.EntregarAoAgente(ctx, "op-turn", inst, "instrucao")
		if err != nil || !strings.Contains(ev, "prova=hc_turn") {
			t.Fatalf("incremento de turn deveria confirmar hc_turn: ev=%q err=%v", ev, err)
		}
	})

	t.Run("troca_pid_falha_pre_envio", func(t *testing.T) {
		obs := &obsFakeR4{core: "core-hc", term: base, fn: func(ch int, b runtime.TerminalInfo) runtime.TerminalInfo {
			if ch >= 2 {
				b.PID = 999
			}
			return b
		}}
		inst, sink := novoSink(t, obs)
		_, err := sink.EntregarAoAgente(ctx, "op-pid", inst, "instrucao")
		if !errors.Is(err, runtime.ErrPreEnvio) {
			t.Fatalf("troca de pid antes da escrita deveria ser ErrPreEnvio, veio %v", err)
		}
	})

	t.Run("sem_transicao_incerta", func(t *testing.T) {
		obs := &obsFakeR4{core: "core-hc", term: base}
		inst := runtime.GerarInstanciaID()
		sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
			InstanciaID:  inst,
			DirEstado:    dir,
			Argv:         []string{"sh", "-c", "IFS= read -r l; sleep 5"},
			TimeoutAck:   300 * time.Millisecond,
			ObservadorHC: obs,
			EnderecoHC:   "t7",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { encerrarSinkR4(t, sink) })
		_, err = sink.EntregarAoAgente(ctx, "op-sem", inst, "instrucao")
		if !errors.Is(err, runtime.ErrEntregaIncerta) {
			t.Fatalf("sem transição deveria expirar em ErrEntregaIncerta, veio %v", err)
		}
	})
}
