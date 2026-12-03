package enriquecer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/BasisTI/orq/internal/output"
)

// ArquivoSuspensao marca, no diretório de estado, que o daemon está no ar mas sem credencial que o
// orq servidor aceite. O orq plugin doctor o lê. Não leva token.
const ArquivoSuspensao = "daemon.suspenso"

// Suspensao é o conteúdo da marca.
type Suspensao struct {
	Desde    string `json:"desde"`
	Causa    string `json:"causa"`
	Recovery string `json:"recovery"`
}

// LerSuspensao devolve a marca de dir, se houver.
func LerSuspensao(dir string) (Suspensao, bool) {
	var s Suspensao
	b, err := os.ReadFile(filepath.Join(dir, ArquivoSuspensao))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Suspensao{}, false
	}
	return s, true
}

// semCredencial diz se err é o servidor recusando quem fala.
func semCredencial(err error) bool {
	return err != nil && output.AsError(err).Code == "nao_autenticado"
}

func (d *Daemon) suspenso() bool { return d.semEnvios.Load() }

// suspender para os envios quando err é a recusa da credencial; só a primeira vai ao log. Quem
// retoma é o laço principal, no primeiro ciclo que o servidor aceitar.
func (d *Daemon) suspender(err error) bool {
	if !semCredencial(err) {
		return false
	}
	if d.semEnvios.CompareAndSwap(false, true) {
		e := output.AsError(err)
		d.logf("", "envios ao orq servidor suspensos (%s): %s; %s", e.Code, e.Cause, e.Recovery)
		if d.DirEstado != "" {
			b, _ := json.Marshal(Suspensao{Desde: time.Now().UTC().Format(time.RFC3339), Causa: e.Cause, Recovery: e.Recovery})
			if err := os.WriteFile(filepath.Join(d.DirEstado, ArquivoSuspensao), b, 0o600); err != nil {
				d.logf("", "não gravei a marca de suspensão: %v", err)
			}
		}
	}
	return true
}

func (d *Daemon) retomar() {
	if d.semEnvios.CompareAndSwap(true, false) {
		d.logf("", "envios ao orq servidor retomados")
		d.apagarSuspensao()
	}
}

func (d *Daemon) apagarSuspensao() {
	if d.DirEstado != "" {
		_ = os.Remove(filepath.Join(d.DirEstado, ArquivoSuspensao))
	}
}
