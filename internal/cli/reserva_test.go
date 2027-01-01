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

func TestCLIReservaRenovarPersisteModeloEEsforco(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "t", "--nome", "onda-tg160", "--us", "160")

	verUS160 := func() central.US {
		t.Helper()
		var o central.Onda
		if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver")), &o); err != nil {
			t.Fatalf("onda ver: %v", err)
		}
		if len(o.US) != 1 {
			t.Fatalf("onda ver US = %+v", o.US)
		}
		return o.US[0]
	}

	var r central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "criar", "--us", "160", "--classe", "executor", "--chave", "cli-tg160-1")), &r); err != nil {
		t.Fatal(err)
	}

	// 1. Planejamento: grava modelo e esforco, sem preencher executor nem revisor.
	ok(t, env, "reserva", "renovar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w7:pTB", "--status", "plan", "--papel", "planejamento", "--rodada", "1", "--modelo", "gemini-4-neon-medium", "--esforco", "medium", "--ttl", "30m")
	u := verUS160()
	if u.Status != "plan" || u.Modelo == nil || *u.Modelo != "gemini-4-neon-medium" || u.Esforco == nil || *u.Esforco != "medium" {
		t.Fatalf("plan US = %+v", u)
	}
	if u.ModeloExecutor != nil || u.EsforcoExecutor != nil || u.ModeloRevisor != nil || u.EsforcoRevisor != nil {
		t.Fatalf("plan não devia preencher executor/revisor: %+v", u)
	}

	// 2. Implementação: grava modelo, esforco, modelo_executor e esforco_executor.
	ok(t, env, "reserva", "renovar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w7:pTB", "--status", "exec", "--papel", "implementacao", "--rodada", "1", "--modelo", "gemini-4-neon-medium", "--esforco", "high", "--ttl", "30m")
	u = verUS160()
	if u.Status != "exec" || u.Modelo == nil || *u.Modelo != "gemini-4-neon-medium" || u.Esforco == nil || *u.Esforco != "high" {
		t.Fatalf("exec US = %+v", u)
	}
	if u.ModeloExecutor == nil || *u.ModeloExecutor != "gemini-4-neon-medium" || u.EsforcoExecutor == nil || *u.EsforcoExecutor != "high" {
		t.Fatalf("exec modelo_executor/esforco_executor = %+v", u)
	}

	// 3. Sem --modelo/--esforco: preserva os valores já gravados na US.
	ok(t, env, "reserva", "renovar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w7:pTB", "--status", "exec", "--papel", "implementacao", "--rodada", "2", "--ttl", "30m")
	u = verUS160()
	if u.Modelo == nil || *u.Modelo != "gemini-4-neon-medium" || u.Esforco == nil || *u.Esforco != "high" ||
		u.ModeloExecutor == nil || *u.ModeloExecutor != "gemini-4-neon-medium" || u.EsforcoExecutor == nil || *u.EsforcoExecutor != "high" {
		t.Fatalf("renovação sem modelo/esforco sobrescreveu US = %+v", u)
	}

	// 4. Revisão: grava modelo, esforco, modelo_revisor e esforco_revisor preservando executor.
	ok(t, env, "reserva", "liberar", fmt.Sprint(r.ID), "--geracao", "1", "--pane", "w7:pTB", "--pane-status", "done")
	var rRev central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "reserva", "criar", "--us", "160", "--classe", "revisor", "--chave", "cli-tg160-rev")), &rRev); err != nil {
		t.Fatal(err)
	}
	ok(t, env, "reserva", "renovar", fmt.Sprint(rRev.ID), "--geracao", fmt.Sprint(rRev.Geracao), "--pane", "w7:pRC", "--status", "rev", "--papel", "revisao", "--rodada", "1", "--modelo", "gpt-5.5", "--esforco", "low", "--ttl", "30m")
	u = verUS160()
	if u.Status != "rev" || u.Modelo == nil || *u.Modelo != "gpt-5.5" || u.Esforco == nil || *u.Esforco != "low" {
		t.Fatalf("rev US = %+v", u)
	}
	if u.ModeloRevisor == nil || *u.ModeloRevisor != "gpt-5.5" || u.EsforcoRevisor == nil || *u.EsforcoRevisor != "low" {
		t.Fatalf("rev revisor = %+v", u)
	}
	if u.ModeloExecutor == nil || *u.ModeloExecutor != "gemini-4-neon-medium" || u.EsforcoExecutor == nil || *u.EsforcoExecutor != "high" {
		t.Fatalf("rev apagou executor = %+v", u)
	}

	// 5. Modelo inválido é recusado com exit 2 (uso).
	inv := rodar(t, env, "reserva", "renovar", fmt.Sprint(rRev.ID), "--geracao", fmt.Sprint(rRev.Geracao), "--pane", "w7:pRC", "--status", "rev", "--modelo", "com espaço")
	if inv.code != 2 {
		t.Fatalf("modelo inválido = exit %d stderr %q, queria exit 2", inv.code, inv.err)
	}
}
