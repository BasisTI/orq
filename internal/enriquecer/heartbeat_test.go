package enriquecer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type pulsos struct {
	mu    sync.Mutex
	n     int
	falha error
}

func (p *pulsos) PulsarMaquina(context.Context) (central.Pulso, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	// O primeiro depois da partida falha: o daemon segue tentando.
	if p.n == 2 {
		return central.Pulso{}, &output.Error{Code: "servidor_indisponivel"}
	}
	if p.n > 4 {
		return central.Pulso{}, p.falha
	}
	return central.Pulso{IntervaloMS: 5}, nil
}

func TestHeartbeatNoIntervaloDoServidor(t *testing.T) {
	// Sai sozinho só com o erro que não passa.
	p := &pulsos{falha: &output.Error{Code: "cliente_desatualizado"}}
	d := &Daemon{Pulso: p, Reconexao: time.Millisecond}
	ctx, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelar()
	espera, err := d.pulsar(ctx, time.Hour)
	if err != nil || espera != 5*time.Millisecond {
		t.Fatalf("primeiro pulso = %s, %v", espera, err)
	}
	err = d.heartbeat(ctx, espera)
	if err == nil || output.AsError(err).Code != "cliente_desatualizado" || p.n != 5 {
		t.Fatalf("heartbeat = %v depois de %d pulsos", err, p.n)
	}
}
