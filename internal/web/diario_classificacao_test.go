package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClassificacaoDiario(t *testing.T) {
	ev := vistaEvento("us.classificacao", json.RawMessage(`{"ciclo":1,"complexidade":"alta","fluxo":"antecipado","origem":"manual","justificativa":"privada"}`))
	if ev.Titulo != "Classificação da US" || ev.Frase != "alta / antecipado" || !strings.Contains(partesDe(ev), "[ciclo|1]") || strings.Contains(ev.Bruto, "privada") || !strings.Contains(ev.Bruto, "manual") {
		t.Fatal(ev)
	}
}
