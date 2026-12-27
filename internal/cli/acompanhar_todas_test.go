package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/acompanhamento"
)

func TestTodasCLI(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--projeto", "p")
	for _, ref := range []string{"1", "2"} {
		ok(t, env, "onda", "criar", "onda"+ref, "--nome", "teste"+ref, "--us", ref)
	}
	for _, arg := range []string{"1", "--exclusivo"} {
		if r := rodar(t, env, "onda", "acompanhar", "--todas", arg); r.code != 2 {
			t.Fatal(r)
		}
	}
	args := []string{"onda", "acompanhar", "--todas", "--limite-s", "2"}
	var r acompanhamento.ResultadoOndas
	if err := json.Unmarshal([]byte(ok(t, env, args...)), &r); err != nil || len(r.Registros) != 2 {
		t.Fatal(r, err)
	}
	if !strings.Contains(ok(t, env, "onda", "acompanhar", "1", "--somente-leitura", "--limite-s", "1"), "cursor_confirmado") {
		t.Fatal("singular")
	}
	for _, line := range strings.Split(strings.TrimSpace(ok(t, env, append(args, "--continuo", "--ate-mudanca=true", "--consumidor", "outro")...)), "\n") {
		var v acompanhamento.RegistroOnda
		if json.Unmarshal([]byte(line), &v) != nil || v.Onda.ID == 0 {
			t.Fatal(line)
		}
	}
}
