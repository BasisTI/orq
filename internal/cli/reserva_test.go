package cli

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestCLIReservaCicloECapacidade(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "t", "--nome", "onda-res", "--us", "1,2")

	// Capacidade padrão: 4, 4, 3.
	var cap central.Capacidade
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "capacidade")), &cap); err != nil {
		t.Fatal(err)
	}
	if cap.Limites.Executor != 4 || cap.Limites.Revisor != 4 || cap.Limites.BuildPesado != 3 {
		t.Fatalf("capacidade padrão = %+v", cap)
	}

	// Ajusta limite para 1 executor.
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "capacidade", "--executor", "1")), &cap); err != nil {
		t.Fatal(err)
	}
	if cap.Limites.Executor != 1 {
		t.Fatalf("capacidade ajustada = %+v", cap)
	}

	// Cria reserva para US 1.
	var r central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "criar", "--us", "1", "--classe", "executor", "--chave", "cli-k1", "--worktree", "/wt/1")), &r); err != nil {
		t.Fatal(err)
	}
	if r.ID == 0 || r.Geracao != 1 || r.ChaveUS != "orq/1" {
		t.Fatalf("reserva criada = %+v", r)
	}

	// Segunda reserva estoura capacidade.
	res := rodar(t, env, "reserva", "criar", "--us", "2", "--classe", "executor", "--chave", "cli-k2")
	var envErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if res.code == 0 || json.Unmarshal([]byte(res.err), &envErr) != nil || envErr.Error.Code != central.CodigoCapacidadeEsgotada {
		t.Fatalf("segunda reserva = exit %d stderr %q, queria %s", res.code, res.err, central.CodigoCapacidadeEsgotada)
	}

	// Renova vinculando pane e lista.
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "renovar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w1:p5")), &r); err != nil {
		t.Fatal(err)
	}
	if r.PaneID == nil || *r.PaneID != "w1:p5" {
		t.Fatalf("reserva renovada = %+v", r)
	}
	var lista []central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "listar")), &lista); err != nil || len(lista) != 1 {
		t.Fatalf("listar = %+v, %v", lista, err)
	}

	// Libera com pane comprovadamente ocioso (done).
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "liberar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w1:p5", "--pane-status", "done")), &r); err != nil {
		t.Fatal(err)
	}
	if r.Estado != central.ReservaLiberada {
		t.Fatalf("reserva liberada = %+v", r)
	}
}
