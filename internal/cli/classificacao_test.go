package cli

import (
	"strings"
	"testing"
)

func TestClassificacaoCLI(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--pane", "w1:p1", "--projeto", "orq")
	if s := ok(t, env, "metricas", "--output", "text"); !strings.Contains(s, "sem dados") {
		t.Fatal(s)
	}
	ok(t, env, "onda", "criar", "Onda 170", "--nome", "onda-170", "--us", "170", "--coord", "a")
	if s := ok(t, env, "us", "contexto", "orq/170"); !strings.Contains(strings.ReplaceAll(s, " ", ""), `"classificacao":null`) {
		t.Fatal(s)
	}
	if s := ok(t, env, "metricas", "--output", "text"); !strings.Contains(s, "classificação ausente") || !strings.Contains(s, "lacunas=1") {
		t.Fatal(s)
	}
	if s := ok(t, env, "metricas", "--us", "orq/170", "--output", "text"); !strings.Contains(s, "classificação ausente") {
		t.Fatal(s)
	}
	args := []string{"us", "classificar", "orq/170", "--onda", "1", "--ciclo", "1", "--complexidade", "media", "--fluxo", "roteiro", "--origem", "Coord", "--justificativa"}
	if r := rodar(t, env, append(args, "\xff")...); r.code != 2 {
		t.Fatal(r)
	}
	motivo := "<>&" + strings.Repeat("ê", 1021)
	ok(t, env, append(args, motivo)...)
	if r := rodar(t, env, append(args, "outro")...); r.code != 4 {
		t.Fatal(r)
	}
	for _, a := range [][]string{{"onda", "contexto", "1"}, {"us", "contexto", "orq/170"}, {"metricas", "--onda", "1"}} {
		if raw := ok(t, env, append(a, "--output", "json")...); !strings.Contains(raw, motivo) {
			t.Errorf("escape em %v", a)
		}
		s := ok(t, env, append(a, "--output", "text")...)
		if !strings.Contains(s, motivo) || !strings.Contains(s, "media/roteiro") {
			t.Fatal(s)
		}
	}
	ok(t, env, "onda", "criar", "Outra", "--nome", "outra", "--us", "171", "--coord", "a")
	ok(t, env, "us", "evento", "orq/171", "despacho", "--chave", "sem-papel")
	r := rodar(t, env, "us", "classificar", "orq/171", "--onda", "2", "--ciclo", "1", "--complexidade", "media", "--fluxo", "roteiro", "--origem", "coord", "--justificativa", "tarde")
	if r.code != 4 || !strings.Contains(r.err, "classificacao_tardia") {
		t.Fatal(r)
	}
	if s := ok(t, env, "metricas", "--onda", "1", "--comparar-onda", "2"); !strings.Contains(s, `"comparacao"`) {
		t.Fatal(s)
	}
}
