//go:build !linux

package runtime

import (
	"errors"
	"os"

	"golang.org/x/term"
)

var errPTYIndisponivel = errors.New("pty real indisponível neste sistema")

type estadoTTY = term.State

func abrirPTY() (*os.File, *os.File, error) { return nil, nil, errPTYIndisponivel }

func desativarEcoPTY(*os.File) error { return errPTYIndisponivel }

func modoCanonicoPTY(*os.File) (bool, error) { return true, errPTYIndisponivel }

func bytesNaoLidosFD(uintptr) (int, error) { return 0, errPTYIndisponivel }

func ehTTY(*os.File) bool { return false }

func copiarTamanhoPTY(_, _ *os.File) error { return errPTYIndisponivel }

func ativarRawTTY(*os.File) (*estadoTTY, error) { return nil, errPTYIndisponivel }

func restaurarTTY(*os.File, *estadoTTY) error { return nil }

func aguardarLeituraOuCancelar(_, _ int) (bool, bool, error) { return false, true, errPTYIndisponivel }
