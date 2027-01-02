package enriquecer

import (
	"context"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Pulso é o heartbeat da máquina (o *api.Cliente).
type Pulso interface {
	PulsarMaquina(ctx context.Context) (central.Pulso, error)
}

// pulsar manda um heartbeat e devolve quando mandar o próximo: o intervalo que o servidor pede ou,
// se falhou, o anterior.
func (d *Daemon) pulsar(ctx context.Context, anterior time.Duration) (time.Duration, error) {
	p, err := d.Pulso.PulsarMaquina(ctx)
	if err != nil {
		return anterior, err
	}
	return valorDur(time.Duration(p.IntervaloMS)*time.Millisecond, anterior), nil
}

// heartbeat mantém a máquina online até ctx acabar, a partir de espera (zero pulsa já). A falha
// passageira é tentada de novo mais cedo; só volta com erro quando o servidor não se resolve
// sozinho. Fica fora do laço do Herdr: um herdr lento não deixa a máquina offline.
func (d *Daemon) heartbeat(ctx context.Context, espera time.Duration) error {
	intervalo := valorDur(espera, central.HeartbeatPadrao)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(espera):
		}
		if d.suspenso() {
			espera = min(intervalo, valorDur(d.Reconexao, 5*time.Second))
			continue
		}
		proximo, err := d.pulsar(ctx, intervalo)
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			intervalo, espera = proximo, proximo
			d.logf("heartbeat", "")
		case !Passageiro(err):
			return err
		default:
			d.Telemetria.RegistrarErro("heartbeat")
			espera = min(intervalo, valorDur(d.Reconexao, 5*time.Second))
			if !d.suspender(err) {
				d.logf("heartbeat", "heartbeat: %s", output.AsError(err).Code)
			}
		}
	}
}
