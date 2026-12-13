package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestCLIRevisaoEventoEMetricas(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--pane", "w1:p1", "--projeto", "orq")
	ok(t, env, "onda", "criar", "Onda 87", "--nome", "onda-87", "--us", "87", "--coord", "a")

	// Status com --achados e --causa-retorno.
	ok(t, env, "us", "status", "TG-87", "rev", "--rodada", "1", "--modelo", "gpt-6.3-astra", "--esforco", "medium", "--coord", "a")
	ok(t, env, "us", "status", "TG-87", "exec", "--rodada", "1", "--achados", "bloqueante=2,serio=1,menor=0", "--causa-retorno", "codigo", "--sha", "abcdef1", "--coord", "a")

	// Revisão aprovada com zero achados via `orq us revisao`.
	outRev := ok(t, env, "us", "revisao", "TG-87", "--rodada", "2", "--resultado", "aprovada", "--modelo", "gpt-6.1-sol", "--esforco", "medium", "--achados", "0", "--sha", "1234567", "--coord", "a")
	var resRev central.ResultadoRegistroRevisao
	if err := json.Unmarshal([]byte(outRev), &resRev); err != nil || !resRev.Criada || resRev.Revisao.Achados == nil || resRev.Revisao.Achados.Total() != 0 {
		t.Fatalf("us revisao = %s (%v)", outRev, err)
	}

	// Eventos de telemetria idempotentes via `orq us evento`.
	ok(t, env, "us", "evento", "TG-87", "elegivel", "--chave", "c1-e", "--origem", "2026-12-13T10:00:00Z", "--coord", "a")
	ok(t, env, "us", "evento", "TG-87", "despacho", "--chave", "c1-d", "--rodada", "1", "--origem", "2026-12-13T10:05:00Z", "--coord", "a")
	dup := ok(t, env, "us", "evento", "TG-87", "despacho", "--chave", "c1-d", "--rodada", "1", "--origem", "2026-12-13T10:05:00Z", "--coord", "a")
	var resTel central.ResultadoTelemetria
	if err := json.Unmarshal([]byte(dup), &resTel); err != nil || resTel.Criado {
		t.Fatalf("reenvio evento = %s (%v)", dup, err)
	}

	// Consulta de métricas em JSON e texto.
	outJSON := ok(t, env, "metricas", "--projeto", "orq", "--output", "json")
	var rel central.RelatorioMetricas
	if err := json.Unmarshal([]byte(outJSON), &rel); err != nil {
		t.Fatalf("metricas json: %v\n%s", err, outJSON)
	}
	if len(rel.Revisoes) != 2 || len(rel.Ciclos) != 1 || rel.Ciclos[0].FilaS == nil || *rel.Ciclos[0].FilaS != 300 {
		t.Fatalf("metricas = %+v", rel)
	}
	outTxt := ok(t, env, "metricas", "--projeto", "orq", "--output", "text")
	for _, quer := range []string{"Por modelo:", "gpt-6.3-astra", "gpt-6.1-sol", "aprovada em 2", "fila=300s"} {
		if !strings.Contains(outTxt, quer) {
			t.Errorf("metricas text sem %q:\n%s", quer, outTxt)
		}
	}
}
