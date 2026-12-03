package central

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

// paneDoAviso devolve o pane de destino do único aviso de pendência de quem pede.
func paneDoAviso(t *testing.T, s *Store, ctx context.Context) *string {
	t.Helper()
	av, err := s.AvisosPendentes(ctx)
	if err != nil || len(av) != 1 {
		t.Fatalf("avisos = %+v, %v", av, err)
	}
	return av[0].Pane
}

// O nome do coordenador de uma onda encerrada pode ser reutilizado por outra pessoa: o aviso da
// pendência que ficou não vai para o pane dela.
func TestAvisoNaoVaiAoCoordenadorReutilizadoPorOutro(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	a := us(t, "alfa/1")
	if _, err := s.AbrirPendencia(e.ana, nil, a, "duvida", "qual?", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(e.ana, "", e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarCoord(e.bia, Registro{Nome: "ca", Pane: "pbia"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(e.gil, nil, refs.Pend{US: a, Numero: 1}, Resposta{Texto: "sim", Por: "web"}); err != nil {
		t.Fatal(err)
	}
	if p := paneDoAviso(t, s, e.ana); p != nil {
		t.Fatalf("aviso da ana iria ao pane %q, que é da bia", *p)
	}
	// A dona registra o nome de novo, e o aviso volta a ter destino.
	if _, err := s.RegistrarCoord(e.ana, Registro{Nome: "ca", Pane: "pa2"}); err != nil {
		t.Fatal(err)
	}
	if p := paneDoAviso(t, s, e.ana); p == nil || *p != "pa2" {
		t.Fatalf("pane = %v", p)
	}
}

// A onda criada num coordenador que outra pessoa registrou também não avisa o pane dela, nem por
// pendência nem por mensagem.
func TestAvisoNaoVaiAoCoordenadorRegistradoPorOutro(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	livre, err := s.RegistrarCoord(e.ana, Registro{Nome: "livre", Pane: "pl"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(e.bia, livre, NovaOnda{Titulo: "x", US: []refs.US{us(t, "delta/1")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnviarMensagem(e.gil, o.ID, "olá", "web"); err != nil {
		t.Fatal(err)
	}
	ms, err := s.MensagensParaAvisar(e.bia)
	if err != nil || len(ms) != 1 || ms[0].Pane != nil {
		t.Fatalf("mensagens = %+v, %v", ms, err)
	}
	if _, err := s.AbrirPendencia(e.bia, nil, us(t, "delta/1"), "duvida", "qual?", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(e.gil, nil, refs.Pend{US: us(t, "delta/1"), Numero: 1}, Resposta{Texto: "sim", Por: "web"}); err != nil {
		t.Fatal(err)
	}
	if p := paneDoAviso(t, s, e.bia); p != nil {
		t.Fatalf("pane = %q, que é da ana", *p)
	}
}

// Coordenador anterior aos papéis não tem quem o registrou: segue recebendo até alguém o registrar.
func TestAvisoAoCoordenadorSemRegistranteContinua(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	antigo, err := s.RegistrarCoord(context.Background(), Registro{Nome: "antigo", Pane: "pv"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(e.bia, antigo, NovaOnda{Titulo: "x", US: []refs.US{us(t, "delta/2")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnviarMensagem(e.bia, o.ID, "olá", "web"); err != nil {
		t.Fatal(err)
	}
	ms, err := s.MensagensParaAvisar(e.bia)
	if err != nil || len(ms) != 1 || ms[0].Pane == nil || *ms[0].Pane != "pv" {
		t.Fatalf("mensagens = %+v, %v", ms, err)
	}
}
