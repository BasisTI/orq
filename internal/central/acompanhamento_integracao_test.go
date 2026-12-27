package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// A espera ociosa de #168 também é cobertura para #167. Só o sinal vence
// a cada 20 s. O lote, o cursor e a titularidade são independentes dele.
func TestTodasVigilanciaOfertaOciosa(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	agora := relogio(s)
	local := naMaquina(e.ana, "local", "a")
	remota := naMaquina(e.ana, "remota", "b")
	pulsar(t, s, ComVersaoAPI(local, 20))
	pulsar(t, s, ComVersaoAPI(remota, 21))
	o, err := s.CriarOnda(local, e.coAna, NovaOnda{Titulo: "acompanhada", US: []refs.US{us(t, "alfa/168")}})
	exigirV(t, err)
	consultar := func(ctx context.Context, consumidor string, pura bool) RespostaAcompanhamento {
		t.Helper()
		r, err := s.ConsultarAcompanhamento(ctx, &e.coAna, PedidoConsultaAcompanhamento{OndaID: o.ID, Consumidor: consumidor, OferecerLote: true, SomenteLeituraPura: pura})
		exigirV(t, err)
		return r
	}
	conferir := func(esperado string) {
		t.Helper()
		var visto string
		exigirV(t, s.db.QueryRow("SELECT COALESCE(max(visto_em),'') FROM vigilancia_cobertura WHERE onda_id=$1", o.ID).Scan(&visto))
		if visto != esperado {
			t.Fatalf("cobertura %q, esperava %q", visto, esperado)
		}
	}
	inicial := consultar(local, "coordenador", false)
	if !inicial.ReconciliacaoNecessaria || inicial.LoteID == "" {
		t.Fatal(inicial)
	}
	consultar(local, "outro", false)
	consultar(local, "outro", false)
	consultar(remota, "coordenador", false)
	consultar(local, "coordenador", true)
	conferir("")
	inicio := s.agora()
	for _, delta := range []time.Duration{0, 19 * time.Second, time.Second} {
		*agora = agora.Add(delta)
		r := consultar(local, "coordenador", false)
		if r.LoteID != inicial.LoteID || r.CursorConfirmado != 0 || r.OferecidoAteSeq != 0 || r.ReconciliacaoNecessaria {
			t.Fatal(r)
		}
		if delta == time.Second {
			conferir(s.agora())
		} else {
			conferir(inicio)
		}
	}
}
