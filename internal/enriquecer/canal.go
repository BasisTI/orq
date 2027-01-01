package enriquecer

import (
	"context"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Canal é a espera longa pelas ações desta máquina (o *api.Cliente).
type Canal interface {
	EsperarAcoes(ctx context.Context, desde int64, espera time.Duration) (central.Acoes, error)
}

// chamados são os pedidos de ciclo que o canal entrega; cada um guarda no máximo um.
type chamados struct{ avisos, nomes, limpeza chan struct{} }

func chamar(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// esperaDoCanal é quanto cada pedido fica aberto no servidor sem novidade.
const esperaDoCanal = 20 * time.Second

// canal mantém aberta a conexão de saída com o servidor e chama o ciclo de cada ação entregue. A
// queda não perde ação: o cursor fica, e a volta entrega o que apareceu no intervalo. Só volta com
// erro quando o servidor não se resolve sozinho.
func (d *Daemon) canal(ctx context.Context, c chamados, sinalizar func()) error {
	var cursor int64
	pausa := valorDur(d.Reconexao, 5*time.Second)
	for ctx.Err() == nil {
		if d.suspenso() {
			select {
			case <-ctx.Done():
			case <-time.After(pausa):
			}
			continue
		}
		inicio := time.Now()
		a, err := d.Canal.EsperarAcoes(ctx, cursor, esperaDoCanal)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			d.Telemetria.RegistrarErro("canal")
			if !Passageiro(err) {
				return err
			}
			if !d.suspender(err) {
				d.logf("canal", "canal com o servidor: %s", output.AsError(err).Code)
			}
		} else {
			d.logf("canal", "")
			cursor = a.Cursor
			if a.Avisos {
				chamar(c.avisos)
			}
			if a.Nomes {
				chamar(c.nomes)
				// Onda criada, ampliada ou encerrada muda também o pane a assinar e os tokens.
				sinalizar()
			}
			if a.Limpeza {
				chamar(c.limpeza)
			}
			// Com ações em sequência, ou um servidor que não segura o pedido, não gira em falso.
			if sobra := time.Second - time.Since(inicio); sobra > 0 {
				select {
				case <-ctx.Done():
				case <-time.After(sobra):
				}
			}
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(pausa):
		}
	}
	return nil
}
