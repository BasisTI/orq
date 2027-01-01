//go:build linux

package runtime

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/term"
)

const (
	// ioctls do pseudo-terminal Linux (valores de asm-generic/amd64/arm64).
	ioctlTIOCSPTLCK = 0x40045431
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCGWINSZ = 0x5413
	ioctlTIOCSWINSZ = 0x5414
)

type winsizePTY struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

type pollFD struct {
	Fd      int32
	Events  int16
	Revents int16
}

const (
	pollIN   = 0x0001
	pollERR  = 0x0008
	pollHUP  = 0x0010
	pollNVAL = 0x0020
)

// abrirPTY abre um par mestre/escravo de pseudo-terminal real via /dev/ptmx, sem
// dependências externas (B4).
func abrirPTY() (*os.File, *os.File, error) {
	mestre, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, mestre.Fd(), ioctlTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = mestre.Close()
		return nil, nil, errno
	}
	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, mestre.Fd(), ioctlTIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		_ = mestre.Close()
		return nil, nil, errno
	}
	escravo, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = mestre.Close()
		return nil, nil, err
	}
	return mestre, escravo, nil
}

// desativarEcoPTY desliga ECHO no escravo para que o texto enviado nunca seja
// confundido com saída efetiva do processo filho (B4).
func desativarEcoPTY(escravo *os.File) error {
	var t syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, escravo.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return errno
	}
	t.Lflag &^= syscall.ECHO
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, escravo.Fd(), syscall.TCSETS, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return errno
	}
	return nil
}

// modoCanonicoPTY informa se o escravo do PTY está atualmente com ICANON ligado.
func modoCanonicoPTY(escravo *os.File) (bool, error) {
	if escravo == nil {
		return true, errPTYIndisponivel
	}
	var t syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, escravo.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return true, errno
	}
	return (t.Lflag & syscall.ICANON) != 0, nil
}

// bytesNaoLidosFD consulta FIONREAD/TIOCINQ: no slave do PTY e no pipe Linux devolve
// exatamente os bytes escritos que o filho ainda não leu no descritor de entrada (9 -> 0).
func bytesNaoLidosFD(fd uintptr) (int, error) {
	const ioctlFIONREAD = 0x541b // TIOCINQ/FIONREAD no Linux
	var n int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlFIONREAD, uintptr(unsafe.Pointer(&n))); errno != 0 {
		return 0, errno
	}
	if n < 0 {
		return 0, fmt.Errorf("FIONREAD retornou valor negativo (%d)", n)
	}
	return int(n), nil
}

func ehTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// copiarTamanhoPTY copia TIOCGWINSZ de origem para TIOCSWINSZ em destino.
func copiarTamanhoPTY(origem, destino *os.File) error {
	if origem == nil || destino == nil {
		return errPTYIndisponivel
	}
	var ws winsizePTY
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, origem.Fd(), ioctlTIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return errno
	}
	if ws.Row == 0 && ws.Col == 0 {
		return nil
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, destino.Fd(), ioctlTIOCSWINSZ, uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return errno
	}
	return nil
}

type estadoTTY = term.State

func ativarRawTTY(f *os.File) (*estadoTTY, error) {
	if f == nil {
		return nil, errPTYIndisponivel
	}
	return term.MakeRaw(int(f.Fd()))
}

func restaurarTTY(f *os.File, st *estadoTTY) error {
	if f == nil || st == nil {
		return nil
	}
	return term.Restore(int(f.Fd()), st)
}

// aguardarLeituraOuCancelar bloqueia via ppoll em stdinFD e wakeFD simultaneamente,
// retornando (pronto=true) quando stdinFD tem dados/EOF ou (pronto=false) quando wakeFD acorda.
func aguardarLeituraOuCancelar(stdinFD, wakeFD int) (pronto bool, encerrado bool, err error) {
	fds := [2]pollFD{
		{Fd: int32(stdinFD), Events: pollIN},
		{Fd: int32(wakeFD), Events: pollIN},
	}
	for {
		_, _, errno := syscall.Syscall6(
			syscall.SYS_PPOLL,
			uintptr(unsafe.Pointer(&fds[0])),
			uintptr(len(fds)),
			0, // sem timeout: acorda por dados em stdinFD ou fechamento de wakeFD
			0,
			0,
			0,
		)
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 {
			return false, true, errno
		}
		if fds[1].Revents != 0 {
			return false, true, nil
		}
		if fds[0].Revents&(pollERR|pollNVAL) != 0 {
			return false, true, nil
		}
		if fds[0].Revents&(pollIN|pollHUP) != 0 {
			return true, false, nil
		}
	}
}

var errPTYIndisponivel = fmt.Errorf("pty real indisponível")
