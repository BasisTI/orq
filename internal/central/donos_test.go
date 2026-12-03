package central

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// migrationsAte são as embutidas até a versão dada: o banco de um orq anterior.
func migrationsAte(t *testing.T, ate string) fs.FS {
	t.Helper()
	m := fstest.MapFS{}
	es, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Name()[:4] > ate {
			continue
		}
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		m["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}
	return m
}

func donoDaOnda(t *testing.T, s *Store, id int64) string {
	t.Helper()
	o, err := s.VerOnda(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if o.Dono == nil {
		return ""
	}
	return o.Dono.ID
}

func TestMigrationDonosDaAsOndasAoUsuarioMaisAntigo(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	velho, err := OpenCom(ctx, url, Opcoes{Migracoes: migrationsAte(t, "0015")})
	if err != nil {
		t.Fatal(err)
	}
	cru(t, velho, `INSERT INTO usuario (id, nome, criado_em) VALUES ('sub-novo', 'Novo', '2026-11-02T00:00:00Z'), ('sub-velho', 'Velho', '2026-11-01T00:00:00Z')`)
	cru(t, velho, `INSERT INTO coordenador (nome, registrado_em) VALUES ('c', '2026-11-01T00:00:00Z')`)
	cru(t, velho, `INSERT INTO onda (coordenador, titulo, autorizacao_ate, ordem, criada_em) VALUES ('c', 'o', 'mr-pronta', 'livre', '2026-11-01T00:00:00Z')`)
	_ = velho.Close()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d := donoDaOnda(t, s, 1); d != "sub-velho" {
		t.Fatalf("dono = %q", d)
	}
}

func TestPrimeiroUsuarioAdotaAsOndasSemDono(t *testing.T) {
	ctx := context.Background()
	for nome, entrar := range map[string]func(*Store, string) error{
		"login":        func(s *Store, id string) error { _, err := s.EntrarUsuario(ctx, id, id); return err },
		"visto na API": func(s *Store, id string) error { _, err := s.GarantirUsuario(ctx, id, id); return err },
	} {
		t.Run(nome, func(t *testing.T) {
			s := novoStore(t)
			co := coord(t, s, "c", "", "orq")
			o := onda(t, s, co, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1")}})
			if d := donoDaOnda(t, s, o.ID); d != "" {
				t.Fatalf("sem usuário, dono = %q", d)
			}
			if err := entrar(s, "sub-primeiro"); err != nil {
				t.Fatal(err)
			}
			if d := donoDaOnda(t, s, o.ID); d != "sub-primeiro" {
				t.Fatalf("dono = %q", d)
			}
			// Uma onda sem dono que aparecesse depois não vai a quem chega em segundo.
			o2 := onda(t, s, co, NovaOnda{Titulo: "o2", US: []refs.US{us(t, "2")}})
			if err := entrar(s, "sub-segundo"); err != nil {
				t.Fatal(err)
			}
			if d := donoDaOnda(t, s, o2.ID); d != "" {
				t.Fatalf("o segundo adotou: %q", d)
			}
		})
	}
}
