package despacho_test

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestVariantesEntregaReenvio(t *testing.T) {
	ctx, st, c, u, _, h, ad, o := prepararEntrega(t, 4)
	for i, v := range []string{"A", "B", "A"} {
		modelo := []string{"gpt-6.3-astra", "gemini-4-neon-medium", "gpt-6.3-astra"}[i]
		_, e := st.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{PRURL: "http://github.com:80/BasisTI/orq/pull/88?alias=1", Rodada: i + 1, ClasseCausa: "cache", Variante: v, Severidade: []string{"menor", "serio", "bloqueante"}[i], Modelo: &modelo, Natureza: "tecnica"})
		if e != nil {
			t.Fatal(e)
		}
	}
	tr, e := despacho.ExecutarTransicao(ctx, st, &c, ad, o)
	if e == nil || output.AsError(e).Code != central.CodigoVariantes || tr.EstadoFinal != central.TransicaoAguardandoSucessor || !tr.ReservaLiberada || h.prompts.Load() != 1 {
		t.Fatalf("esperava entrega sem prompt: %+v %v", tr, e)
	}
	p := central.AlvoVariantes{Ciclo: 1, Rodada: 4, PRURL: o.PRURL, SHA: o.SHA, VersaoEntrega: 1}
	m, e := st.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || m.TransicaoID == 0 || len(m.Variantes) != 2 || len(m.Variantes[0].Achados) != 2 || len(m.Rodadas["cache"]) != 3 {
		t.Fatalf("matriz %+v %v", m, e)
	}
	lote := central.LoteVariantes{AlvoVariantes: p, Produtor: m.Produtor}
	gravar := func(k string, i int, r string, ids []int64) (central.MatrizVariantes, error) {
		lote.Chave = k
		lote.Itens = []central.ProvaVariante{{Classe: "cache", Variante: m.Variantes[i].Variante, Achados: ids, Caso: "teste " + m.Variantes[i].Variante, Resultado: r, Evidencia: "artefato " + m.Variantes[i].Variante}}
		return st.RegistrarValidacaoVariantes(ctx, &c, u, lote)
	}
	a, b := m.Variantes[0].Achados, m.Variantes[1].Achados
	if _, e = gravar("1", 0, "aprovado", a[:1]); e == nil {
		t.Fatal("subconjunto aceito")
	}
	for _, tc := range []struct {
		k        string
		i        int
		r        string
		ids      []int64
		completa bool
	}{
		{"1", 0, "aprovado", a, false}, {"2", 1, "aprovado", b, true}, {"3", 1, "falhou", b, false}, {"2", 1, "aprovado", b, false}, {"4", 1, "aprovado", b, true},
	} {
		atual, e := gravar(tc.k, tc.i, tc.r, tc.ids)
		if e != nil || atual.Completa != tc.completa {
			t.Fatalf("%s: %+v %v", tc.k, atual, e)
		}
	}
	outro := p
	outro.SHA = strings.Repeat("b", 40)
	if x, e := st.ConsultarValidacaoVariantes(ctx, &c, u, outro); e != nil || x.Completa || x.Variantes[0].Estado != "obsoleta" {
		t.Fatalf("outro SHA %+v %v", x, e)
	}
	if _, e = st.RegistrarRedesenhoTecnico(ctx, &c, u, central.RedesenhoTecnico{
		Rodada: 3, PRURL: o.PRURL, Classes: []string{"cache"}, LoteID: "cache-r3", Causa: "cache", RegraComportamento: "invalidar", MudancaProposta: "reler", Evidencias: "teste", ControlesValidos: "hit", ControlesInvalidos: "miss", Regressoes: "A/B/A", ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini", RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); e != nil {
		t.Fatal(e)
	}
	// Falha injetada entre diagnóstico e registro, depois entre preparo e envio.
	for _, ponto := range []string{"reserva", "envio"} {
		corrida := &intercalarProva{Central: st, ponto: ponto, falhar: func() {
			if _, e := gravar("falhou-"+ponto, 1, "falhou", b); e != nil {
				t.Fatal(e)
			}
		}}
		tr, e = despacho.ExecutarTransicao(ctx, corrida, &c, ad, o)
		if e == nil || output.AsError(e).Code != central.CodigoVariantes || h.prompts.Load() != 1 || tr.EstadoFinal != central.TransicaoAguardandoSucessor {
			t.Fatalf("corrida %s: %+v %v", ponto, tr, e)
		}
		if ponto == "reserva" {
			t.Logf("recusa: %v", e)
			ativas, e := st.ListarReservas(ctx, central.FiltroReservas{US: &u, ApenasAtivas: true})
			if e != nil || len(ativas) > 0 {
				t.Fatalf("reserva órfã %+v %v", ativas, e)
			}
		}
		if _, e = gravar("corrigido-"+ponto, 1, "aprovado", b); e != nil {
			t.Fatal(e)
		}
	}
	for range 2 {
		tr, e = despacho.ExecutarTransicao(ctx, st, &c, ad, o)
		if e != nil || tr.EstadoFinal != central.TransicaoConcluida || h.prompts.Load() != 2 {
			t.Fatalf("reenvio: %+v %v", tr, e)
		}
	}
}

type intercalarProva struct {
	api.Central
	ponto  string
	falhar func()
}

func (i *intercalarProva) RegistrarDespacho(ctx context.Context, c *central.Coordenador, id int64, d central.ContratoDespacho, a central.AlvoDespacho) (central.ControleDespacho, error) {
	if i.ponto == "reserva" {
		i.falhar()
	}
	return i.Central.RegistrarDespacho(ctx, c, id, d, a)
}
func (i *intercalarProva) ReivindicarEnvioDespacho(ctx context.Context, c *central.Coordenador, u refs.US, p central.PedidoEnvioDespacho) (central.ResultadoEnvioDespacho, error) {
	if i.ponto == "envio" {
		i.falhar()
	}
	return i.Central.ReivindicarEnvioDespacho(ctx, c, u, p)
}
