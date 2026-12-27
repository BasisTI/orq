//go:build linux

package runtime

import (
	"bytes"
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

func TestR9_FiltroSondagemRejeitaQuadrosContaminadosEParametrosDivergentes(t *testing.T) {
	f := novoFiltroSondagemTTY()

	// 1. Filho pede OSC 11 (e não OSC 10).
	f.ObservarSaidaFilho([]byte("\x1b]11;?\x07"))

	// Resposta OSC 11 contaminada com texto e CR fragmentado (caso exato da revisão R8):
	// deve ser descartada integralmente (0 bytes).
	var got []byte
	got = append(got, f.FiltrarEntradaPai([]byte("\x1b]11;rgb:0000/"))...)
	got = append(got, f.FiltrarEntradaPai([]byte("ignore \r0000/0000\x07"))...)
	if len(got) != 0 {
		t.Fatalf("quadro OSC 11 contaminado com texto/CR deveria ser descartado, passou: %q", got)
	}

	// Resposta OSC 10 (parâmetro divergente do 11 pedido) também deve ser descartada.
	if got := f.FiltrarEntradaPai([]byte("\x1b]10;rgb:0000/0000/0000\x07")); len(got) != 0 {
		t.Fatalf("OSC 10 não pedido deveria ser descartado, passou: %q", got)
	}

	// Resposta OSC 11 íntegra (mesmo fragmentada) ainda passa pois o pendente não foi consumido.
	got = append(got[:0], f.FiltrarEntradaPai([]byte("\x1b]11;rgb:2828/"))...)
	got = append(got, f.FiltrarEntradaPai([]byte("2c2c/3434\x07"))...)
	if string(got) != "\x1b]11;rgb:2828/2c2c/3434\x07" {
		t.Fatalf("OSC 11 íntegro fragmentado deveria passar, veio: %q", got)
	}

	// 2. OSC 7501 contaminado com espaço ou CR deve ser descartado; íntegro deve passar.
	f.ObservarSaidaFilho([]byte("\x1b]7501;?\x07"))
	if got := f.FiltrarEntradaPai([]byte("\x1b]7501;?:states=idle ignore\x07")); len(got) != 0 {
		t.Fatalf("OSC 7501 com espaço deveria ser descartado, passou: %q", got)
	}
	if got := f.FiltrarEntradaPai([]byte("\x1b]7501;?:states=idle\r\x07")); len(got) != 0 {
		t.Fatalf("OSC 7501 com CR deveria ser descartado, passou: %q", got)
	}
	if got := f.FiltrarEntradaPai([]byte("\x1b]7501;?:states=idle,working:kinds=permission\x07")); string(got) != "\x1b]7501;?:states=idle,working:kinds=permission\x07" {
		t.Fatalf("OSC 7501 íntegro deveria passar, veio: %q", got)
	}

	// 3. DCS XTVERSION com CR embutido deve ser descartado.
	f.ObservarSaidaFilho([]byte("\x1b[>q"))
	if got := f.FiltrarEntradaPai([]byte("\x1bP>|hc\r0.1.23\x1b\\")); len(got) != 0 {
		t.Fatalf("DCS XTVERSION com CR deveria ser descartado, passou: %q", got)
	}
	if got := f.FiltrarEntradaPai([]byte("\x1bP>|hc 0.1.23\x1b\\")); string(got) != "\x1bP>|hc 0.1.23\x1b\\" {
		t.Fatalf("DCS XTVERSION íntegro deveria passar, veio: %q", got)
	}
}

type obsHCR9 struct {
	coreID string
	term   TerminalInfo
	fn     func() TerminalInfo
}

func (o *obsHCR9) CoreInfo(context.Context) (InfoCore, error) {
	return InfoCore{CoreID: o.coreID}, nil
}

func (o *obsHCR9) ObterTerminal(context.Context, string) (TerminalInfo, error) {
	if o.fn != nil {
		return o.fn(), nil
	}
	return o.term, nil
}

func TestR9_SinkProcessoWorkerRecusaWorkingEReportedFalseNaUltimaBarreira(t *testing.T) {
	tmp, err := os.MkdirTemp("", "r9w-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	logRec := filepath.Join(tmp, "rec.log")
	baseTerm := TerminalInfo{
		Address: "t7", PID: 9001, CreatedMs: 1700000001,
		State: "live", Reported: true, Status: "idle", Turn: 0,
	}
	var estadoMu sync.Mutex
	estadoAtual := baseTerm
	setEstado := func(fn func(*TerminalInfo)) {
		estadoMu.Lock()
		fn(&estadoAtual)
		estadoMu.Unlock()
	}
	obs := &obsHCR9{
		coreID: "core-r9",
		fn: func() TerminalInfo {
			estadoMu.Lock()
			defer estadoMu.Unlock()
			return estadoAtual
		},
	}
	sink, err := IniciarSinkProcesso(OpcoesReceptorProcesso{
		InstanciaID:    "rcp-r9-worker",
		DirEstado:      tmp,
		Argv:           []string{"sh", "-c", fmt.Sprintf("while IFS= read -r l; do printf '%%s\\n' \"$l\" >> %q; printf 'OK\\n'; done", logRec)},
		TimeoutAck:     2 * time.Second,
		ObservadorHC:   obs,
		EnderecoHC:     "t7",
		ExigirOciosoHC: true,
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	defer sink.Fechar()

	rcp := &Receptor{
		InstanciaID:       "rcp-r9-worker",
		Papel:             PapelReceptorWorker,
		TentativaID:       "tent-r9",
		CoreID:            "core-r9",
		EnderecoHC:        "t7",
		TerminalPID:       baseTerm.PID,
		TerminalCreatedMs: baseTerm.CreatedMs,
		DirEstado:         tmp,
		Sink:              sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatalf("rcp.Iniciar: %v", err)
	}
	defer rcp.Fechar()

	ctx := context.Background()
	prova, err := SondarReceptorProva(ctx, tmp, "rcp-r9-worker", "tent-r9")
	if err != nil || prova.IdInicializacao == "" {
		t.Fatalf("SondarReceptorProva: %+v err=%v", prova, err)
	}

	// 1. Terminal em working: recusa pré-envio na última barreira com 0 bytes escritos.
	setEstado(func(ti *TerminalInfo) { *ti = baseTerm; ti.Status = "working" })
	respW, errW := EnviarParaReceptor(ctx, rcp.SocketPath, RequisicaoReceptor{
		Acao: "entregar", InstanciaReceptorID: "rcp-r9-worker",
		ChaveOperacao: "op-r9-working", TipoOperacao: "despacho",
		Texto: "NAO_DEVE_CHEGAR_WORKING", TentativaID: "tent-r9",
		IdInicializacao: prova.IdInicializacao,
		CoreID:          "core-r9", PaneID: "t7", TerminalPID: baseTerm.PID, TerminalCreatedMs: baseTerm.CreatedMs,
	})
	if errW != nil || respW.Estado != EntregaFalhaPre || !strings.Contains(respW.Motivo, "comprovadamente ocioso") {
		t.Fatalf("working deveria recusar com falha_pre_envio por ociosidade: resp=%+v err=%v", respW, errW)
	}

	// 2. Terminal com reported=false (inconclusivo): recusa pré-envio na última barreira com 0 bytes escritos.
	setEstado(func(ti *TerminalInfo) { *ti = baseTerm; ti.Reported = false; ti.Status = "" })
	respI, errI := EnviarParaReceptor(ctx, rcp.SocketPath, RequisicaoReceptor{
		Acao: "entregar", InstanciaReceptorID: "rcp-r9-worker",
		ChaveOperacao: "op-r9-inc", TipoOperacao: "despacho",
		Texto: "NAO_DEVE_CHEGAR_INC", TentativaID: "tent-r9",
		IdInicializacao: prova.IdInicializacao,
		CoreID:          "core-r9", PaneID: "t7", TerminalPID: baseTerm.PID, TerminalCreatedMs: baseTerm.CreatedMs,
	})
	if errI != nil || respI.Estado != EntregaFalhaPre || !strings.Contains(respI.Motivo, "comprovadamente ocioso") {
		t.Fatalf("reported=false deveria recusar com falha_pre_envio por ociosidade: resp=%+v err=%v", respI, errI)
	}
	if rec := lerArquivoOpt(logRec); rec != "" {
		t.Fatalf("esperava 0 bytes escritos após recusas working/reported=false, veio: %q", rec)
	}

	// 3. Volta a idle, entrega 1 vez com transição real para working -> entregue;
	// retry da mesma chave enquanto working devolve o recibo prévio sem reenviar!
	setEstado(func(ti *TerminalInfo) { *ti = baseTerm })
	go func() {
		time.Sleep(250 * time.Millisecond)
		setEstado(func(ti *TerminalInfo) { ti.Status = "working" })
	}()
	respOK, errOK := EnviarParaReceptor(ctx, rcp.SocketPath, RequisicaoReceptor{
		Acao: "entregar", InstanciaReceptorID: "rcp-r9-worker",
		ChaveOperacao: "op-r9-ok", TipoOperacao: "despacho",
		Texto: "MISSAO_UNICA_R9", TentativaID: "tent-r9",
		IdInicializacao: prova.IdInicializacao,
		CoreID:          "core-r9", PaneID: "t7", TerminalPID: baseTerm.PID, TerminalCreatedMs: baseTerm.CreatedMs,
	})
	if errOK != nil || respOK.Estado != EntregaEntregue || respOK.ReciboID == "" {
		t.Fatalf("entrega legítima em idle deveria confirmar: resp=%+v err=%v", respOK, errOK)
	}
	// Retry da mesma chave com terminal ainda working: preserva recibo prévio!
	respRetry, errRetry := EnviarParaReceptor(ctx, rcp.SocketPath, RequisicaoReceptor{
		Acao: "entregar", InstanciaReceptorID: "rcp-r9-worker",
		ChaveOperacao: "op-r9-ok", TipoOperacao: "despacho",
		Texto: "MISSAO_UNICA_R9", TentativaID: "tent-r9",
		IdInicializacao: prova.IdInicializacao,
		CoreID:          "core-r9", PaneID: "t7", TerminalPID: baseTerm.PID, TerminalCreatedMs: baseTerm.CreatedMs,
	})
	if errRetry != nil || respRetry.Estado != EntregaEntregue || respRetry.ReciboID != respOK.ReciboID {
		t.Fatalf("retry de recibo prévio deveria devolver mesmo recibo: resp=%+v err=%v", respRetry, errRetry)
	}
	if rec := lerArquivoOpt(logRec); rec != "MISSAO_UNICA_R9\n" {
		t.Fatalf("esperava exatamente 1 linha entregue, veio: %q", rec)
	}
}
