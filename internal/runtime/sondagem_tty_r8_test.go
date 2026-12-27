//go:build linux

package runtime

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/term"
)

func TestR8_FiltroSondagemTTYFragmentadoEDescartaDigitacaoLivre(t *testing.T) {
	f := novoFiltroSondagemTTY()

	// 1. Sem sondagem pendente, qualquer entrada (inclusive reply válido) é descartada.
	if got := f.FiltrarEntradaPai([]byte("ignore \r\n\x1b]7501;?:states=idle\x07\x1b[?2027;1$y")); len(got) != 0 {
		t.Fatalf("sem sondagem pendente esperava descarte total, veio %q", got)
	}

	// 2. Filho emite sondagens fragmentadas em múltiplos chunks.
	f.ObservarSaidaFilho([]byte("boot\x1b]75"))
	f.ObservarSaidaFilho([]byte("01;?\x07\x1b[?20"))
	f.ObservarSaidaFilho([]byte("27$p\x1b]11;?\x1b"))
	f.ObservarSaidaFilho([]byte("\\\x1b[?u"))

	// 3. Pai recebe mistura de digitação livre ("ignore ", Enter) + respostas fragmentadas.
	var permitido []byte
	chunks := [][]byte{
		[]byte("ignore "),
		[]byte("\x1b]7501;?:states=idle,"),
		[]byte("working\x07"),
		[]byte("\r\n"),
		[]byte("\x1b[?2027;"),
		[]byte("1$y"),
		[]byte("texto livre"),
		[]byte("\x1b]11;rgb:2828/2c2c/3434\x1b\\"),
		[]byte("\x1b[?5u"),
		// Segunda resposta sem segunda sondagem pendente: deve ser descartada.
		[]byte("\x1b]7501;?:states=idle\x07"),
		[]byte("\r"),
	}
	for _, ch := range chunks {
		permitido = append(permitido, f.FiltrarEntradaPai(ch)...)
	}
	esperado := "\x1b]7501;?:states=idle,working\x07\x1b[?2027;1$y\x1b]11;rgb:2828/2c2c/3434\x1b\\\x1b[?5u"
	if string(permitido) != esperado {
		t.Fatalf("respostas filtradas divergentes:\n got=%q\nwant=%q", string(permitido), esperado)
	}
}

func TestR8_SinkProcessoPTYRestringeRetornoEImpedeAckIndevido(t *testing.T) {
	// Par de PTYs simulando o terminal do hc (paiMaster <-> paiSlave).
	paiMaster, paiSlave, err := abrirPTY()
	if err != nil {
		t.Fatalf("abrir PTY pai: %v", err)
	}
	defer paiMaster.Close()
	defer paiSlave.Close()

	// Define tamanho inicial no PTY pai (40x120) e captura termios original para provar restauração.
	wsInit := winsizePTY{Row: 40, Col: 120}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, paiMaster.Fd(), ioctlTIOCSWINSZ, uintptr(unsafe.Pointer(&wsInit))); errno != 0 {
		t.Fatalf("TIOCSWINSZ pai: %v", errno)
	}
	var termAntes syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, paiSlave.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&termAntes))); errno != 0 {
		t.Fatalf("TCGETS pai antes: %v", errno)
	}

	tmp := t.TempDir()
	logRecebido := filepath.Join(tmp, "recebido.log")
	logProbe := filepath.Join(tmp, "probe.log")
	script := filepath.Join(tmp, "filho.py")
	// O filho verifica winsize inicial, envia query OSC 7501, aguarda a resposta,
	// e depois lê linhas de missão gravando exatamente o que recebeu.
	codigo := fmt.Sprintf(`#!/usr/bin/env python3
import fcntl, os, select, struct, sys, termios, tty

ws = struct.unpack("HHHH", fcntl.ioctl(0, termios.TIOCGWINSZ, b"\x00"*8))
open(%q, "w").write(f"ws={ws[0]}x{ws[1]}\n")

# Emite query OSC 7501 e lê resposta em raw mode
old = termios.tcgetattr(0)
tty.setraw(0)
os.write(1, b"\x1b]7501;?\x07")
buf = b""
while b"\x07" not in buf:
    r, _, _ = select.select([0], [], [], 3.0)
    if not r:
        break
    buf += os.read(0, 256)
open(%q, "a").write(f"reply={buf!r}\n")
termios.tcsetattr(0, termios.TCSADRAIN, old)
os.write(1, b"PRONTO\n")

# Lê uma linha completa da missão (modo canônico)
line = sys.stdin.readline()
open(%q, "a").write(line)
os.write(1, b"CONSUMIDO\n")
`, logProbe, logProbe, logRecebido)
	if err := os.WriteFile(script, []byte(codigo), 0o755); err != nil {
		t.Fatal(err)
	}

	// Goroutine simulando o emulador hc lendo paiMaster e respondendo fragmentado à query OSC 7501.
	paiSai := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 4096)
		var acc []byte
		respondeu := false
		for {
			n, err := paiMaster.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				acc = append(acc, chunk...)
				paiSai <- chunk
				if !respondeu && bytes.Contains(acc, []byte("\x1b]7501;?\x07")) {
					respondeu = true
					// Envia resposta fragmentada em dois chunks + digitação livre maliciosa ao redor.
					_, _ = paiMaster.Write([]byte("ignore "))
					time.Sleep(10 * time.Millisecond)
					_, _ = paiMaster.Write([]byte("\x1b]7501;?:states=idle,"))
					time.Sleep(10 * time.Millisecond)
					_, _ = paiMaster.Write([]byte("working\x07"))
				}
			}
			if err != nil {
				return
			}
		}
	}()

	sink, err := IniciarSinkProcesso(OpcoesReceptorProcesso{
		InstanciaID: "rcp-r8-pty",
		Argv:        []string{"python3", script},
		Stdin:       paiSlave,
		Stdout:      paiSlave,
		Stderr:      paiSlave,
		TimeoutAck:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	defer sink.Fechar()

	// Aguarda filho sinalizar PRONTO (ou seja, já recebeu a resposta fragmentada da query).
	deadline := time.Now().Add(5 * time.Second)
	var visto bytes.Buffer
	for !strings.Contains(visto.String(), "PRONTO") {
		select {
		case ch := <-paiSai:
			visto.Write(ch)
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timeout aguardando PRONTO; probe=%q", lerArquivoOpt(logProbe))
		}
	}

	// Verifica winsize inicial 40x120 e resposta OSC 7501 recebida sem "ignore ".
	probeTxt := lerArquivoOpt(logProbe)
	if !strings.Contains(probeTxt, "ws=40x120") {
		t.Fatalf("winsize inicial não propagado: %q", probeTxt)
	}
	if !strings.Contains(probeTxt, "states=idle,working") || strings.Contains(probeTxt, "ignore") {
		t.Fatalf("resposta OSC 7501 inválida ou contaminada: %q", probeTxt)
	}

	// Injeta ataque do parecer prévio: prefixo manual "ignore " + Enter concorrente via paiMaster.
	_, _ = paiMaster.Write([]byte("ignore \r\n"))
	time.Sleep(40 * time.Millisecond)

	// Agora entrega a missão legítima pelo receptor; deve chegar íntegra, sem "ignore ".
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evid, err := sink.EntregarAoAgente(ctx, "op-r8-1", "rcp-r8-pty", "MISSAO_EXATA_R8")
	if err != nil {
		t.Fatalf("EntregarAoAgente: %v", err)
	}
	if !strings.Contains(evid, "prova=consumo_pos_escrita") {
		t.Fatalf("evidência inesperada: %q", evid)
	}
	_ = sink.Aguardar()

	recTxt := lerArquivoOpt(logRecebido)
	if recTxt != "MISSAO_EXATA_R8\n" {
		t.Fatalf("missão recebida adulterada (esperava exatamente MISSAO_EXATA_R8\\n): %q", recTxt)
	}

	// Fechar com paiMaster ainda aberto (stdin sem EOF) não pode bloquear e deve restaurar termios.
	inicioFechar := time.Now()
	if err := sink.Fechar(); err != nil {
		t.Fatalf("Fechar: %v", err)
	}
	if time.Since(inicioFechar) > time.Second {
		t.Fatalf("Fechar demorou demais (%v) com stdin aberto", time.Since(inicioFechar))
	}
	var termDepois syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, paiSlave.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&termDepois))); errno != 0 {
		t.Fatalf("TCGETS pai depois: %v", errno)
	}
	if termDepois.Lflag != termAntes.Lflag || termDepois.Iflag != termAntes.Iflag || termDepois.Oflag != termAntes.Oflag {
		t.Fatalf("termios do TTY pai não foi restaurado: antes=%+v depois=%+v", termAntes, termDepois)
	}
	if !term.IsTerminal(int(paiSlave.Fd())) {
		t.Fatal("paiSlave deixou de ser TTY")
	}
}

func lerArquivoOpt(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}
