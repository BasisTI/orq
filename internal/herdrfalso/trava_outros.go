//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package herdrfalso

import "sync"

const travaEntreProcessos = false

var muEstado sync.Mutex

// travarEstado sem flock: serializa apenas goroutines no mesmo processo.
// Não garante exclusão mútua entre processos distintos fora de plataformas Unix.
func travarEstado(string) (func(), error) {
	muEstado.Lock()
	return muEstado.Unlock, nil
}
