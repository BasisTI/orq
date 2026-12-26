package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVigilanciaDiario(t *testing.T) {
	for _, tipo := range []string{"vigilancia.alerta", "vigilancia.resolvida"} {
		ev := vistaEvento(tipo, json.RawMessage(`{"motivo":"entrega_sem_processamento","ocorrencia":4,"pane_id":"w1:p1","workspace_id":"w2","caminho":"/tmp/confidencial","token":"segredo"}`))
		if ev.Frase != "entrega_sem_processamento" || !strings.Contains(ev.Bruto, "ocorrencia") {
			t.Fatal(ev)
		}
		for _, s := range []string{"w1:p1", "w2", "/tmp", "segredo"} {
			if strings.Contains(ev.Bruto+partesDe(ev), s) {
				t.Fatal(ev)
			}
		}
	}
}
