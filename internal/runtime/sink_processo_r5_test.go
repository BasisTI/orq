package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type obsR5Fixo struct {
	term TerminalInfo
}

func (o *obsR5Fixo) CoreInfo(context.Context) (InfoCore, error) {
	return InfoCore{CoreID: "core-delta-r5"}, nil
}

func (o *obsR5Fixo) ObterTerminal(context.Context, string) (TerminalInfo, error) {
	return o.term, nil
}

func limparSinkR5(t *testing.T, s *SinkProcesso) {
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

func esperarMarcaR5(t *testing.T, caminho string) {
	t.Helper()
	limite := time.Now().Add(5 * time.Second)
	for time.Now().Before(limite) {
		if _, err := os.Stat(caminho); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("marcador %s não apareceu", caminho)
}

// Delta B4: após o retorno de EntregarAoAgente (sucesso ou timeout), a coleta está desligada
// e outPos liberado (0 bytes), mesmo com o filho emitindo >1 MiB depois; durante coleta ativa
// outPos nunca excede maxOutPosBytes (B4 R5).
func TestR5_DeltaB4_LiberaELimitaBufferSaidaAposRecibo(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-delta-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	t.Run("libera_apos_recibo_com_mais_de_1MiB", func(t *testing.T) {
		marca := filepath.Join(dir, "emitiu-1mib")
		script := `IFS= read -r l; echo confirmado; dd if=/dev/zero bs=1024 count=1300 2>/dev/null | tr '\000' 'x'; touch ` + marca
		inst := GerarInstanciaID()
		sink, err := IniciarSinkProcesso(OpcoesReceptorProcesso{
			InstanciaID: inst,
			DirEstado:   dir,
			Argv:        []string{"sh", "-c", script},
			TimeoutAck:  5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { limparSinkR5(t, sink) })
		ev, err := sink.EntregarAoAgente(ctx, "op-delta-ok", inst, "mensagem")
		if err != nil || !strings.Contains(ev, "prova=consumo_pos_escrita") {
			t.Fatalf("entrega positiva falhou: ev=%q err=%v", ev, err)
		}
		esperarMarcaR5(t, marca)
		_ = sink.Aguardar()
		sink.outMu.Lock()
		n, coletando := len(sink.outPos), sink.coletando
		sink.outMu.Unlock()
		if n != 0 || coletando {
			t.Fatalf("após o retorno deveria ter outPos liberado e coleta desligada: len(outPos)=%d coletando=%v", n, coletando)
		}
	})

	t.Run("limita_outpos_durante_coleta_ativa", func(t *testing.T) {
		script := `IFS= read -r l; dd if=/dev/zero bs=1024 count=1300 2>/dev/null | tr '\000' 'x'; sleep 2`
		inst := GerarInstanciaID()
		obs := &obsR5Fixo{term: TerminalInfo{
			Address: "t7", PID: 321, CreatedMs: 1700000, State: "live", Status: "idle", Reported: true, Turn: 1,
		}}
		sink, err := IniciarSinkProcesso(OpcoesReceptorProcesso{
			InstanciaID:  inst,
			DirEstado:    dir,
			Argv:         []string{"sh", "-c", script},
			TimeoutAck:   700 * time.Millisecond,
			ObservadorHC: obs,
			EnderecoHC:   "t7",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { limparSinkR5(t, sink) })

		done := make(chan error, 1)
		go func() {
			_, err := sink.EntregarAoAgente(ctx, "op-delta-limite", inst, "mensagem")
			done <- err
		}()
		peak := 0
		var opErr error
		terminou := false
		limite := time.Now().Add(5 * time.Second)
		for !terminou && time.Now().Before(limite) {
			sink.outMu.Lock()
			n := len(sink.outPos)
			sink.outMu.Unlock()
			if n > peak {
				peak = n
			}
			select {
			case opErr = <-done:
				terminou = true
			default:
				time.Sleep(2 * time.Millisecond)
			}
		}
		if !terminou {
			t.Fatal("EntregarAoAgente não terminou no prazo do teste")
		}
		if !errors.Is(opErr, ErrEntregaIncerta) {
			t.Fatalf("sem transição hc deveria retornar ErrEntregaIncerta, veio %v", opErr)
		}
		if peak == 0 || peak > maxOutPosBytes {
			t.Fatalf("teto de outPos durante coleta violado: peak=%d max=%d", peak, maxOutPosBytes)
		}
		if peak != maxOutPosBytes {
			t.Fatalf("coleta deveria atingir o teto de %d bytes, atingiu %d", maxOutPosBytes, peak)
		}
		sink.outMu.Lock()
		n, coletando := len(sink.outPos), sink.coletando
		sink.outMu.Unlock()
		if n != 0 || coletando {
			t.Fatalf("após timeout deveria liberar outPos e desligar coleta: len(outPos)=%d coletando=%v", n, coletando)
		}
	})
}
