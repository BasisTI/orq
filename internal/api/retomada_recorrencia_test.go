package api_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRPCRetomadaERecorrencia145(t *testing.T) {
	ctx := context.Background()
	_, cli, _ := novo(t)

	c, err := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-rpc", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := cli.CriarOnda(ctx, c, central.NovaOnda{
		Nome:   "rpc-145",
		Titulo: "Teste RPC 145",
		US:     []refs.US{{Projeto: "orq", Ref: 145}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}

	resRet, err := cli.SolicitarRetomada(ctx, &c, u, central.PedidoRetomada{
		Chave:      "rpc-ret-1",
		Rodada:     1,
		StatusPane: "done",
	})
	if err != nil || !resRet.Autorizada {
		t.Fatalf("SolicitarRetomada via RPC falhou: err=%v res=%+v", err, resRet)
	}
	if _, err := cli.AtualizarRetomada(ctx, &c, u, central.AtualizacaoRetomada{
		Chave:  "rpc-ret-1",
		Status: central.StatusRetomadaConcluida,
	}); err != nil {
		t.Fatalf("AtualizarRetomada via RPC falhou: %v", err)
	}
	lista, err := cli.ListarRetomadas(ctx, &c, central.FiltroRetomadas{OndaID: o.ID})
	if err != nil || len(lista) != 1 {
		t.Fatalf("ListarRetomadas via RPC: err=%v len=%d", err, len(lista))
	}

	pr := "https://github.com/BasisTI/orq/pull/99"
	for r := 1; r <= 3; r++ {
		if _, err := cli.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{
			Rodada:      r,
			PRURL:       pr,
			ClasseCausa: "classe_rpc",
			Severidade:  "bloqueante",
			Variante:    "v" + string(rune('0'+r)),
		}); err != nil {
			t.Fatalf("RegistrarAchadoRevisao r%d via RPC falhou: %v", r, err)
		}
	}
	if _, err := cli.RegistrarDecisaoClasse(ctx, &c, u, central.DecisaoClasse{
		PRURL:       pr,
		ClasseCausa: "classe_rpc",
		Resolver:    true,
	}); err != nil {
		t.Fatalf("RegistrarDecisaoClasse via RPC falhou: %v", err)
	}
	if _, err := cli.AprovarPR(ctx, &c, u, central.AprovacaoPR{
		Rodada: 4,
		PRURL:  pr,
		SHA:    "1234567abcdef",
	}); err != nil {
		t.Fatalf("AprovarPR via RPC falhou: %v", err)
	}
	rec, err := cli.ConsultarRecorrencia(ctx, &c, central.FiltroRecorrencia{OndaID: o.ID})
	if err != nil || len(rec.Achados) != 3 || len(rec.PRsAprovadas) != 1 || len(rec.Decisoes) != 1 {
		t.Fatalf("ConsultarRecorrencia via RPC inesperado: err=%v rec=%+v", err, rec)
	}
}
