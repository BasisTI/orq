package central

import (
	"context"
	"reflect"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func tons(t *testing.T, s *Store) map[string]int {
	t.Helper()
	snap, err := s.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]int{}
	for _, p := range snap.Projetos {
		m[p.Projeto] = p.Indice
	}
	return m
}

func eventosTom(t *testing.T, s *Store) []string {
	t.Helper()
	var ps []string
	for _, e := range eventos(t, s) {
		if e.Tipo == "projeto.tom" {
			ps = append(ps, string(e.Detalhe))
		}
	}
	return ps
}

// Projeto novo recebe o próximo índice, na ordem de chegada; repetir não muda; cada atribuição
// deixa o seu evento e só ela.
func TestTomPorOrdemDeChegada(t *testing.T) {
	s := novoStore(t)
	a := coord(t, s, "a", "wA:p1", "zeta")
	if got := tons(t, s); !reflect.DeepEqual(got, map[string]int{"zeta": 0}) {
		t.Fatalf("depois do coord: %v", got)
	}
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "zeta/1"), us(t, "alfa/2"), us(t, "mid/3")}})
	coord(t, s, "a", "wA:p1", "zeta") // de novo: o mesmo índice
	coord(t, s, "b", "wB:p1", "alfa") // já existe por US: nada muda
	coord(t, s, "c", "wC:p1", "novo")
	want := map[string]int{"zeta": 0, "alfa": 1, "mid": 2, "novo": 3}
	if got := tons(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("tons = %v, queria %v", got, want)
	}
	if ev := eventosTom(t, s); len(ev) != 4 {
		t.Fatalf("eventos projeto.tom = %v", ev)
	}
	// Coordenador sem projeto não atribui nada.
	coord(t, s, "d", "wD:p1", "")
	if len(tons(t, s)) != 4 {
		t.Fatal("coordenador sem projeto atribuiu tom")
	}
}
