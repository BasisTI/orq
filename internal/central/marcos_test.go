package central

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestMarcos171ForaDeOrdemSobreposicaoEQualidade(t *testing.T) {
	ini, meio, fim := "2026-12-25T00:00:00Z", "2026-12-25T00:00:05Z", "2026-12-25T00:00:10Z"
	p := "implementacao"
	r := 2
	ev := func(id int64, tipo, ref string, em *string) EventoTelemetria {
		return EventoTelemetria{ID: id, Tipo: tipo, Chave: "auto:teste", OndaID: 1, Ciclo: 1, Papel: &p, Rodada: &r, Referencia: &ref, OrigemEm: em, ObservadoEm: fim}
	}
	a, b := referenciaReserva(4, "pr1"), referenciaReserva(4, "pr2")
	es := []EventoTelemetria{
		ev(1, "relatorio_disponivel", a, &fim), ev(2, "despacho", b, &meio), ev(3, "despacho", a, &ini), ev(4, "relatorio_disponivel", b, &fim),
		ev(5, "despacho", "est", &ini), ev(6, "relatorio_disponivel", "est", nil),
		ev(7, "bloqueio", "p", &meio), ev(8, "retomada", "p", &meio), ev(9, "despacho", "sem", &ini),
		ev(10, "despacho", "inverso", &fim), ev(11, "relatorio_disponivel", "inverso", &ini),
	}
	m := temposMarcos(es, map[int64]complementoMarco{6: {mtime: &meio}})[0]
	if x := m.Execucao; x.Pares != 3 || x.Lacunas != 2 || x.Segundos == nil || *x.Segundos != 10 || x.EstimativaS == nil || *x.EstimativaS != 5 {
		t.Fatalf("execução %+v", x)
	}
	if m.Espera.Segundos == nil || *m.Espera.Segundos != 0 || m.Revisao.Segundos != nil {
		t.Fatalf("zero ou ausência %+v", m)
	}
	if len(chaveCurta(strings.Repeat("a", 500))) > 120 {
		t.Fatal("chave longa")
	}
}

func TestMarcos171StatusPendenciaEJanela(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	c := coord(t, s, "marcos", "w1:p1", "orq")
	u := refs.US{Projeto: "orq", Ref: 171}
	o := onda(t, s, c, NovaOnda{Titulo: "marcos", Ate: "mr-pronta", US: []refs.US{u}})
	p, r := "revisao", 2
	for range 2 {
		if _, _, err := s.AtualizarStatus(ctx, &c, u, MudancaStatus{Status: "rev", Papel: &p, Rodada: &r}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AbrirPendencia(ctx, &c, u, "decisao", "aguardar", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(ctx, &c, refs.Pend{US: u, Numero: 1}, "sim"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &c, u, NovaRevisao{Rodada: r, Resultado: "aprovada", Achados: &AchadosRevisao{}}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{18, 19, 20} {
		rel, err := s.ConsultarMetricas(ComVersaoAPI(ctx, v), nil, FiltroMetricas{OndaID: o.ID})
		if err != nil || len(rel.Ciclos) != 1 {
			t.Fatalf("v%d: %v %+v", v, err, rel)
		}
		b, _ := json.Marshal(rel)
		if strings.Contains(string(b), "tempos_por_onda") != (v == 20) {
			t.Fatalf("janela v%d", v)
		}
		if v == 20 {
			x := rel.Ciclos[0].TemposPorOnda[0]
			if x.Revisao.Pares != 1 || x.Espera.Pares != 2 || len(x.Marcos) != 7 {
				t.Fatalf("marcos %+v", x)
			}
		}
	}
}
