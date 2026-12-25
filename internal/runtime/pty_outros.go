//go:build !linux

package runtime

import (
	"errors"
	"os"
)

var errPTYIndisponivel = errors.New("pty real indisponível neste sistema")

func abrirPTY() (*os.File, *os.File, error) { return nil, nil, errPTYIndisponivel }

func desativarEcoPTY(*os.File) error { return errPTYIndisponivel }

func bytesNaoLidosFD(uintptr) (int, error) { return 0, errPTYIndisponivel }
