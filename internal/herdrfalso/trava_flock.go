//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package herdrfalso

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

const travaEntreProcessos = true

// travarEstado adquire uma trava exclusiva em .estado.lock no diretório do estado.
// O arquivo de trava nunca é renomeado nem removido, preservando o inode mesmo quando
// estado.json é substituído por os.Rename.
func travarEstado(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".estado.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, err
		}
	}
}
