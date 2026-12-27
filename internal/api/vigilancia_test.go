package api_test

import (
	"testing"

	"github.com/BasisTI/orq/internal/api"
)

func TestVigilanciaVersoes(t *testing.T) {
	for _, m := range []string{"AvaliarVigilancia", "ConsultarVigilancia", "RegistrarEntregaVencida"} {
		for _, v := range []int{18, 19} {
			if err := api.ConferirMetodoNaVersao(v, m); err == nil || err.Code != "operacao_incompativel_versao" {
				t.Fatal(m, v, err)
			}
		}
		if err := api.ConferirMetodoNaVersao(20, m); err != nil {
			t.Fatal(err)
		}
	}
}
