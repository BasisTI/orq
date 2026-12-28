package pendencias

import (
	"sync"
	"time"
)

// BackoffDestino controla retry com backoff exponencial por destinatário (coordenador)
// para evitar tempestades de chamadas ao Herdr em corrida `working` ou falhas transitórias,
// sem perder eventos nem duplicar entregas.
type BackoffDestino struct {
	Base time.Duration
	Max  time.Duration
	Now  func() time.Time

	mu     sync.Mutex
	estado map[string]estadoBackoff
}

type estadoBackoff struct {
	tentativas int
	ate        time.Time
}

func (b *BackoffDestino) agora() time.Time {
	if b != nil && b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Ativo informa se o backoff foi configurado (Base > 0).
func (b *BackoffDestino) Ativo() bool {
	return b != nil && b.Base > 0
}

// PodeTentar retorna true quando o destino não está em janela de espera.
func (b *BackoffDestino) PodeTentar(destino string) bool {
	if !b.Ativo() {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	est, ok := b.estado[destino]
	if !ok {
		return true
	}
	return !b.agora().Before(est.ate)
}

// RegistrarFalha agenda a próxima tentativa com backoff exponencial limitado a Max.
func (b *BackoffDestino) RegistrarFalha(destino string) time.Duration {
	if !b.Ativo() {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.estado == nil {
		b.estado = map[string]estadoBackoff{}
	}
	est := b.estado[destino]
	est.tentativas++
	espera := b.Base
	for i := 1; i < est.tentativas; i++ {
		if b.Max > 0 && espera >= b.Max {
			espera = b.Max
			break
		}
		espera *= 2
	}
	if b.Max > 0 && espera > b.Max {
		espera = b.Max
	}
	est.ate = b.agora().Add(espera)
	b.estado[destino] = est
	return espera
}

// Limpar zera o backoff do destino após entrega bem-sucedida.
func (b *BackoffDestino) Limpar(destino string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.estado, destino)
}

// Tentativas retorna o número atual de falhas consecutivas registradas para o destino.
func (b *BackoffDestino) Tentativas(destino string) int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.estado[destino].tentativas
}
