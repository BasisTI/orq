//go:build linux

package runtime

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	// ioctls do pseudo-terminal Linux (valores de asm-generic/amd64/arm64).
	ioctlTIOCSPTLCK = 0x40045431
	ioctlTIOCGPTN   = 0x80045430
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
