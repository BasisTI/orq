//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package credencial

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// travar segura a renovação entre processos; o kernel solta a trava de quem morre.
func travar(ctx context.Context, caminho string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(caminho), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(caminho, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
