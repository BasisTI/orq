package central

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/pgteste"
)

// ate16 são as migrations de antes das máquinas.
func ate16(t *testing.T) fs.FS {
	t.Helper()
	m := fstest.MapFS{}
	es, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Name() >= "0017" {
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

// Banco 16 com onda e coordenador num pane; depois da 0017, um coordenador novo é registrado no
// mesmo pane antes do primeiro heartbeat. A adoção não pode travar a máquina, e o pane fica com o
// registro novo.
func TestAdocaoComPaneJaOcupadoPorRegistroNovo(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	velho, err := OpenCom(ctx, url, Opcoes{Migracoes: ate16(t)})
	if err != nil {
		t.Fatal(err)
	}
	const quando = "2026-12-01T10:00:00Z"
	for _, q := range []string{
		`INSERT INTO usuario (id, nome, criado_em) VALUES ('sub-ana', 'Ana', '` + quando + `')`,
		`INSERT INTO coordenador (nome, pane_id, workspace_id, projeto_padrao, registrado_em, registrado_por) VALUES ('antigo', 'wA:p1', 'wA', 'alfa', '` + quando + `', 'sub-ana')`,
		`INSERT INTO coordenador (nome, pane_id, workspace_id, projeto_padrao, registrado_em, registrado_por) VALUES ('outro', 'wA:p2', 'wA', 'alfa', '` + quando + `', 'sub-ana')`,
		`INSERT INTO onda (coordenador, titulo, nome, autorizacao_ate, ordem, criada_em, dono_id) VALUES ('antigo', 't', 'onda-antiga', 'mr-pronta', 'livre', '` + quando + `', 'sub-ana')`,
		`INSERT INTO us (projeto, ref, onda_id, posicao, status, atualizado_em) SELECT 'alfa', 1, id, 1, 'wait', '` + quando + `' FROM onda`,
	} {
		cru(t, velho, q)
	}
	if err := velho.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	relogio(s)
	a := naMaquina(pessoa(t, s, "sub-ana", "Ana", false), "k1", "laptop")
	if _, err := s.RegistrarCoord(a, Registro{Nome: "novo", Pane: "wA:p1", Projeto: "alfa"}); err != nil {
		t.Fatal(err)
	}
	p := pulsar(t, s, a)
	if !p.Maquina.Online {
		t.Fatalf("máquina = %+v", p.Maquina)
	}
	r, err := s.ResolverCoord(a, Resolucao{EnvPane: "wA:p1"})
	if err != nil || r.Nome != "novo" {
		t.Fatalf("o pane resolveu para %+v, %v", r, err)
	}
	antigo, err := s.ResolverCoord(a, Resolucao{Flag: "antigo"})
	if err != nil || antigo.PaneID != nil || antigo.WorkspaceID == nil {
		t.Fatalf("coordenador antigo = %+v, %v", antigo, err)
	}
	// O que não colide é adotado com o pane.
	outro, err := s.ResolverCoord(a, Resolucao{Flag: "outro"})
	if err != nil || outro.PaneID == nil || *outro.PaneID != "wA:p2" {
		t.Fatalf("coordenador sem colisão = %+v, %v", outro, err)
	}
	snap, err := s.SnapshotProprio(a, false)
	if err != nil {
		t.Fatal(err)
	}
	ondas := 0
	for _, c := range snap.Coordenadores {
		ondas += len(c.Ondas)
	}
	if ondas != 1 {
		t.Fatalf("a onda antiga não foi adotada: %+v", snap.Coordenadores)
	}
	pulsar(t, s, a)
}
