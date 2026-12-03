package tui

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/charmbracelet/x/ansi"
)

// O dono só aparece na faixa da onda quando há mais de um na tela.
func TestDonoSoComMaisDeUm(t *testing.T) {
	op := Opcoes{Todos: true, Largura: 140, Agora: agora}
	s := snapshot()
	outra := s.Coordenadores[0].Ondas[0]
	outra.ID, outra.US = 2, nil
	s.Coordenadores[0].Ondas = append(s.Coordenadores[0].Ondas, outra)
	n := 0
	para := func(donos ...central.Usuario) string {
		n = 0
		for i := range s.Coordenadores {
			for j := range s.Coordenadores[i].Ondas {
				d := donos[n%len(donos)]
				s.Coordenadores[i].Ondas[j].Dono = &d
				n++
			}
		}
		return strings.Join(planas(cores.Desenhar(s, op)), "\n")
	}
	ana := central.Usuario{ID: "sub-ana", Nome: "Ana"}
	if um := para(ana); strings.Contains(um, "@Ana") {
		t.Errorf("um dono só não aparece:\n%s", um)
	}
	dois := para(ana, central.Usuario{ID: "sub-bia", Nome: "Bia\x1b[31m"})
	if n < 2 {
		t.Fatalf("o snapshot do teste tem %d onda", n)
	}
	if !strings.Contains(dois, "@Ana") || !strings.Contains(dois, "@Bia") || strings.Contains(dois, "\x1b") {
		t.Errorf("dois donos:\n%q", dois)
	}
	for _, w := range []int{50, 80} {
		for _, l := range planas(cores.Desenhar(s, Opcoes{Todos: true, Largura: w, Agora: agora})) {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("largura %d: linha de %d: %q", w, got, l)
			}
		}
	}
}
