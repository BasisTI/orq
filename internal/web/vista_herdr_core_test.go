package web

import (
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

func TestAgenteDeDiferenciaIndisponibilidadeAusenciaEVencido(t *testing.T) {
	agora := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	antigo := agora.Add(-10 * time.Minute).Format(time.RFC3339)
	ausente := "ausente"
	idle := "idle"

	// 1. Sem pane associado.
	aNil := agenteDe(nil, agora)
	if aNil.Texto != "sem agente" {
		t.Fatalf("nil = %+v", aNil)
	}

	// 2. Runtime indisponível (sem valor anterior).
	aIndisp := agenteDe(&central.Herdr{Erro: &central.Erro{Codigo: "hc_indisponivel"}}, agora)
	if aIndisp.Texto != "indisponível" || aIndisp.Cls != "erro" {
		t.Fatalf("indisponível = %+v", aIndisp)
	}

	// 3. Terminal ausente (runtime respondeu, terminal não está mais lá).
	aAus := agenteDe(&central.Herdr{Status: &ausente}, agora)
	if aAus.Texto != "pane ausente" {
		t.Fatalf("ausente = %+v", aAus)
	}

	// 4. Dado vencido (último estado conhecido antigo).
	aVenc := agenteDe(&central.Herdr{Status: &idle, AtualizadoEm: &antigo}, agora)
	if !aVenc.Vencido {
		t.Fatalf("esperava Vencido=true, veio %+v", aVenc)
	}
}
