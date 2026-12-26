package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestVigilanciaCLI(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--projeto", "p")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "1,2")
	out := ok(t, env, "onda", "vigilancia", "1", "--us", "p/1")
	var ds []central.DiagnosticoVigilancia
	if err := json.Unmarshal([]byte(out), &ds); err != nil || len(ds) != 1 || ds[0].US != "p/1" || ds[0].Ocorrencia != 0 {
		t.Fatal(out, err)
	}
	if txt := ok(t, env, "onda", "vigilancia", "1", "--output", "text"); !strings.Contains(txt, "Onda #1") || !strings.Contains(txt, "p/2") {
		t.Fatal(txt)
	}
	if rodar(t, env, "onda", "vigilancia", "1", "--us", "p/3").code == 0 {
		t.Fatal("aceitou US externa")
	}
}
