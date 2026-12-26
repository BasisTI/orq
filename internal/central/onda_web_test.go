package central

import (
	"context"
	"reflect"
	"testing"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Contar comandos evita depender da velocidade do banco ou do runner.
type contadorOnda struct{ n int }

func (c *contadorOnda) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n++
	return ctx
}

func (*contadorOnda) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOndaWebNaoCarregaHistorico(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	co := coord(t, s, "coord", "wA:p1", "orq")
	alvo := onda(t, s, co, NovaOnda{Titulo: "alvo", US: []refs.US{us(t, "orq/3"), us(t, "outro/1")}})
	if _, err := s.EncerrarOnda(ctx, co.Nome, alvo.ID); err != nil {
		t.Fatal(err)
	}
	cfg, err := configurar(url)
	if err != nil {
		t.Fatal(err)
	}
	contador := new(contadorOnda)
	cfg.Tracer = contador
	leitura := &Store{db: stdlib.OpenDB(*cfg), Now: s.Now, ultima: s.ultima}
	defer leitura.Close()
	// Onda sem dono, visível só para gerente.
	if o, p, err := leitura.OndaWeb(ComUsuario(ctx, Usuario{ID: "ana"}), alvo.ID); err != nil || o != nil || p != nil {
		t.Fatalf("onda sem dono exposta ou erro: %v", err)
	}
	gerente := ComUsuario(ctx, Usuario{ID: "gil", Gerente: true})
	medir := func() int {
		t.Helper()
		contador.n = 0
		o, p, err := leitura.OndaWeb(gerente, alvo.ID)
		if err != nil || o == nil {
			t.Fatalf("leitura do alvo: %v", err)
		}
		sw, err := s.SnapshotWeb(gerente, true)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(*o, sw.Coordenadores[0].Ondas[0]) {
			t.Fatal("onda diverge do snapshot completo")
		}
		esperado, ok := sw.PanesCoord[alvo.ID]
		if ok != (p != nil) || p != nil && *p != esperado {
			t.Fatal("pane diverge do snapshot completo")
		}
		return contador.n
	}
	antes := medir()
	outra := onda(t, s, co, NovaOnda{Titulo: "outra", US: []refs.US{us(t, "orq/2")}})
	if _, err := s.EncerrarOnda(ctx, co.Nome, outra.ID); err != nil {
		t.Fatal(err)
	}
	if depois := medir(); antes == 0 || depois != antes {
		t.Fatalf("comandos antes=%d depois=%d", antes, depois)
	}
}
