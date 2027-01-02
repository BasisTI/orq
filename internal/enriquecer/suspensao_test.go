package enriquecer

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type logSeguro struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSeguro) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logSeguro) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type storeCorridaSuspensao struct {
	*central.Store
	aoConferir func(chamada int) error
	chamadas   atomic.Int32
}

func (s *storeCorridaSuspensao) ConferirEscrita(ctx context.Context) error {
	n := int(s.chamadas.Add(1))
	if s.aoConferir != nil {
		return s.aoConferir(n)
	}
	return s.Store.ConferirEscrita(ctx)
}

func TestCicloEmVooNaoRetomaSuspensaoConcorrente(t *testing.T) {
	c := novoCenario(t)
	c.responder("herdr", "sem herdr", true, "api", "snapshot")

	var log logSeguro
	var d *Daemon
	rejeitar := atomic.Bool{}
	retomado := make(chan struct{}, 1)
	suspensoVisto := make(chan struct{}, 1)
	erroAuth := &output.Error{Code: "nao_autenticado", Cause: "login revogado", Recovery: "rode orq login"}

	st := &storeCorridaSuspensao{
		Store: c.st,
		aoConferir: func(n int) error {
			switch {
			case n == 1:
				// Simula outra goroutine (ex.: CI/heartbeat) recebendo nao_autenticado enquanto
				// este ciclo já passou por ConferirEscrita com o token anterior.
				rejeitar.Store(true)
				d.suspender(erroAuth)
				return nil
			case rejeitar.Load():
				select {
				case suspensoVisto <- struct{}{}:
				default:
				}
				return erroAuth
			default:
				select {
				case retomado <- struct{}{}:
				default:
				}
				return nil
			}
		},
	}
	c.e.St = st
	d = &Daemon{
		E:               c.e,
		Tick:            10 * time.Millisecond,
		IntervaloRemoto: time.Hour,
		DirEstado:       t.TempDir(),
		Log:             &log,
	}

	ctx, cancelar := context.WithCancel(context.Background())
	fim := make(chan error, 1)
	go func() { fim <- d.Rodar(ctx) }()

	// Aguarda pelo menos um ciclo iniciado já suspenso falhar em ConferirEscrita.
	select {
	case <-suspensoVisto:
	case <-time.After(5 * time.Second):
		cancelar()
		t.Fatalf("tempo esgotado esperando ciclo em estado suspenso; log:\n%s", log.String())
	}

	if !d.suspenso() {
		cancelar()
		t.Fatalf("daemon saiu da suspensão indevidamente; log:\n%s", log.String())
	}
	if n := strings.Count(log.String(), "envios ao orq servidor retomados"); n != 0 {
		cancelar()
		t.Fatalf("ciclo em voo retomou suspensão concorrente (%d retomadas); log:\n%s", n, log.String())
	}
	if n := strings.Count(log.String(), "envios ao orq servidor suspensos"); n != 1 {
		cancelar()
		t.Fatalf("esperava 1 suspensão sem oscilação, obtive %d; log:\n%s", n, log.String())
	}

	// Quando a credencial volta a valer, o próximo ciclo iniciado suspenso retoma normalmente.
	rejeitar.Store(false)
	select {
	case <-retomado:
	case <-time.After(5 * time.Second):
		cancelar()
		t.Fatalf("tempo esgotado esperando ciclo após credencial válida; log:\n%s", log.String())
	}

	prazo := time.Now().Add(5 * time.Second)
	for time.Now().Before(prazo) {
		if !d.suspenso() && strings.Count(log.String(), "envios ao orq servidor retomados") == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelar()
	if err := <-fim; err != nil {
		t.Fatalf("Rodar retornou erro: %v", err)
	}
	if n := strings.Count(log.String(), "envios ao orq servidor suspensos"); n != 1 {
		t.Fatalf("esperava 1 suspensão no total, obtive %d; log:\n%s", n, log.String())
	}
	if n := strings.Count(log.String(), "envios ao orq servidor retomados"); n != 1 {
		t.Fatalf("esperava 1 retomada no total, obtive %d; log:\n%s", n, log.String())
	}
}

type pulsoContado struct {
	n atomic.Int32
}

func (p *pulsoContado) PulsarMaquina(context.Context) (central.Pulso, error) {
	p.n.Add(1)
	return central.Pulso{IntervaloMS: 10}, nil
}

func TestHeartbeatNaoPulsaEnquantoSuspenso(t *testing.T) {
	p := &pulsoContado{}
	d := &Daemon{Pulso: p, Reconexao: 5 * time.Millisecond}
	d.semEnvios.Store(true)

	ctx, cancelar := context.WithCancel(context.Background())
	fim := make(chan error, 1)
	go func() { fim <- d.heartbeat(ctx, time.Millisecond) }()

	time.Sleep(40 * time.Millisecond)
	if got := p.n.Load(); got != 0 {
		cancelar()
		<-fim
		t.Fatalf("heartbeat pulsou %d vez(es) enquanto daemon estava suspenso", got)
	}

	d.retomar()
	prazo := time.Now().Add(2 * time.Second)
	for time.Now().Before(prazo) && p.n.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancelar()
	if err := <-fim; err != nil {
		t.Fatalf("heartbeat retornou erro: %v", err)
	}
	if p.n.Load() == 0 {
		t.Fatal("heartbeat não retomou após d.retomar()")
	}
}
