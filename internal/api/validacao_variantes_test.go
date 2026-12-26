package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestVariantesRPC(t *testing.T) {
	ctx := context.Background()
	_, cli, _ := novo(t)
	c, e := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-172", Pane: "w1:p1", Projeto: "orq"})
	if e != nil {
		t.Fatal(e)
	}
	u := refs.US{Projeto: "orq", Ref: 172}
	_, e = cli.CriarOnda(ctx, c, central.NovaOnda{Nome: "rpc-172", Titulo: "Teste RPC 172", US: []refs.US{u}, Ate: "mr-pronta"})
	if e != nil {
		t.Fatal(e)
	}
	p := central.AlvoVariantes{Ciclo: 1, Rodada: 3, PRURL: "https://github.com/BasisTI/orq/pull/88", SHA: strings.Repeat("a", 40), VersaoEntrega: 1}
	for i, v := range []string{"A", "B"} {
		if _, e = cli.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{Rodada: i + 1, ClasseCausa: "cache", Variante: v, Severidade: "menor", PRURL: p.PRURL}); e != nil {
			t.Fatal(e)
		}
	}
	m, e := cli.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || m.Completa || len(m.Variantes) != 2 {
		t.Fatalf("matriz %+v %v", m, e)
	}
	_, e = cli.RegistrarValidacaoVariantes(ctx, &c, u, central.LoteVariantes{AlvoVariantes: p, Chave: "legado", Itens: []central.ProvaVariante{{Classe: "cache", Variante: "A", Caso: "teste", Resultado: "aprovado", Evidencia: "log", Achados: m.Variantes[0].Achados}}})
	if e == nil || output.AsError(e).Code != central.CodigoVariantes {
		t.Fatalf("legado sem produtor: %v", e)
	}
}
