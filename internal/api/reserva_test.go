package api_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Concorrência real pela API HTTP: duas ou mais requisições simultâneas disputando uma única vaga
// na máquina resultam em exatamente uma reserva confirmada.
func TestReservaConcorrentePelaAPI(t *testing.T) {
	ctx := context.Background()
	_, c, _ := novo(t)

	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "api-conc",
		Nome:   "api-conc",
		Ordem:  "livre",
		US:     []refs.US{{Ref: 1}, {Ref: 2}, {Ref: 3}, {Ref: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DefinirCapacidadeMaquina(ctx, 0, central.LimitesCapacidade{Executor: 1, Revisor: 4, BuildPesado: 3}); err != nil {
		t.Fatal(err)
	}

	const N = 4
	largada := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var ganhas []central.Reserva
	var erros []string
	for i := 1; i <= N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-largada
			u := refs.US{Projeto: "orq", Ref: idx}
			r, err := c.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID:           o.ID,
				US:               &u,
				Classe:           central.ClasseExecutor,
				Dono:             fmt.Sprintf("coord-%d", idx),
				ChaveIdempotente: fmt.Sprintf("api-1vaga-%d", idx),
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ganhas = append(ganhas, r)
			} else {
				erros = append(erros, codigo(err))
			}
		}(i)
	}
	close(largada)
	wg.Wait()

	if len(ganhas) != 1 {
		t.Fatalf("ganhas pela API = %d (%+v), queria 1", len(ganhas), ganhas)
	}
	for _, cod := range erros {
		if cod != central.CodigoCapacidadeEsgotada {
			t.Errorf("erro inesperado pela API: %q", cod)
		}
	}

	// Ciclo completo pela API: conferir, renovar (vincular pane), recusar liberação com pane ativo, liberar ocioso.
	r := ganhas[0]
	if _, err := c.ConferirReserva(ctx, r.ID, r.Dono, r.Geracao); err != nil {
		t.Fatalf("ConferirReserva pela API: %v", err)
	}
	pane := "w1:p7"
	r, err = c.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: r.ID, Dono: r.Dono, Geracao: r.Geracao, PaneID: &pane})
	if err != nil || r.PaneID == nil || *r.PaneID != pane {
		t.Fatalf("RenovarReserva pela API = %+v, %v", r, err)
	}
	time.Sleep(5 * time.Millisecond)
	verWorking := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := c.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: r.ID, Dono: r.Dono, Geracao: r.Geracao,
		PaneVerificado: &central.PaneVerificado{PaneID: pane, Status: "working", VerificadoEm: verWorking, Geracao: r.Geracao},
	}); codigo(err) != central.CodigoPaneAtivo {
		t.Fatalf("LiberarReserva pane working = %v, queria %s", err, central.CodigoPaneAtivo)
	}
	time.Sleep(5 * time.Millisecond)
	verDone := time.Now().UTC().Format(time.RFC3339Nano)
	lib, err := c.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: r.ID, Dono: r.Dono, Geracao: r.Geracao, Motivo: "concluido",
		PaneVerificado: &central.PaneVerificado{PaneID: pane, Status: "done", VerificadoEm: verDone, Geracao: r.Geracao},
	})
	if err != nil || lib.Estado != central.ReservaLiberada {
		t.Fatalf("LiberarReserva pane done = %+v, %v", lib, err)
	}
	cap, err := c.CapacidadeMaquina(ctx, 0)
	if err != nil || cap.EmUso.Executor != 0 || cap.Livres.Executor != 1 {
		t.Fatalf("CapacidadeMaquina após liberar = %+v, %v", cap, err)
	}
}

func TestRenovarReservaComModeloEEsforcoPelaAPI(t *testing.T) {
	ctx := context.Background()
	_, c, _ := novo(t)

	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "api-modelo",
		Nome:   "api-modelo",
		US:     []refs.US{{Ref: 160}},
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 160}
	r, err := c.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseExecutor,
		ChaveIdempotente: "api-tg160",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	pane, st, pap, rod := "w7:pTB", "exec", "implementacao", 1
	mod, esf := "gemini-4-neon-medium", "medium"
	if _, err := c.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       r.ID,
		Dono:     r.Dono,
		Geracao:  r.Geracao,
		PaneID:   &pane,
		StatusUS: &st,
		Papel:    &pap,
		Rodada:   &rod,
		Modelo:   &mod,
		Esforco:  &esf,
	}); err != nil {
		t.Fatalf("RenovarReserva com modelo/esforco pela API: %v", err)
	}
	_, usAtual, err := c.LocalizarUS(ctx, &coord, u)
	if err != nil {
		t.Fatalf("LocalizarUS: %v", err)
	}
	if usAtual.Status != "exec" || usAtual.Modelo == nil || *usAtual.Modelo != mod || usAtual.Esforco == nil || *usAtual.Esforco != esf {
		t.Fatalf("US após RenovarReserva pela API = %+v", usAtual)
	}
	if usAtual.ModeloExecutor == nil || *usAtual.ModeloExecutor != mod || usAtual.EsforcoExecutor == nil || *usAtual.EsforcoExecutor != esf {
		t.Fatalf("US executor após RenovarReserva pela API = %+v", usAtual)
	}
}
