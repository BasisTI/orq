package enriquecer

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// recusaChave é a Central que recusa o cache de uma chave, como quando a US passou a outra pessoa
// entre o snapshot e a gravação.
type recusaChave struct {
	*central.Store
	chave, codigo string
}

func (r recusaChave) GravarCache(ctx context.Context, fonte, chave string, valor any, erro *central.Erro) error {
	if chave == r.chave {
		return &output.Error{Code: r.codigo, Cause: "recusado", Exit: output.ExitConflict}
	}
	return r.Store.GravarCache(ctx, fonte, chave, valor, erro)
}

func TestCacheRecusadoNaoInterrompeAFonte(t *testing.T) {
	for _, codigo := range []string{central.CodigoSomenteComunicacao, "nao_encontrado"} {
		c := novoCenario(t)
		c.onda(c.coord("a", "w1:p1", ""), "1", "2")
		c.e.St = recusaChave{Store: c.st, chave: "orq/1", codigo: codigo}
		r := c.atualizar(Opcoes{Fontes: []string{central.FonteTaiga}})
		cache, err := c.st.LerCache(context.Background(), central.FonteTaiga)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cache["orq/2"]; !ok {
			t.Fatalf("%s: a segunda US ficou sem consulta: %v", codigo, cache)
		}
		achou := false
		for _, e := range r.Fontes[central.FonteTaiga].Erros {
			achou = achou || e.Chave == "orq/1" && e.Erro.Codigo == codigo
		}
		if !achou {
			t.Fatalf("%s: a recusa não aparece no resultado: %+v", codigo, r.Fontes[central.FonteTaiga].Erros)
		}
	}
}
