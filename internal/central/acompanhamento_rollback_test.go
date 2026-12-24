package central

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestRollbackSchema31SobreBanco32 comprova que a migration 0032 (leitor-minimo 17,
// escritor-minimo 32) impede que um processo schema 31 (inclusive já aberto antes da migração)
// escreva no banco migrado (banco_somente_leitura), mantendo leituras compatíveis e retomada
// com reconciliação no binário schema 32.
func TestRollbackSchema31SobreBanco32(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)

	// Monta fs de migrations até a 0031 (schema 31 = v18).
	fs31 := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("ReadDir migrations: %v", err)
	}
	for _, e := range entries {
		if e.Name() >= "0032_" {
			continue
		}
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		fs31["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}

	// 1. Processo antigo (schema 31) abre o banco e cria onda.
	st31, err := OpenCom(ctx, banco, Opcoes{Migracoes: fs31})
	if err != nil {
		t.Fatalf("OpenCom schema 31: %v", err)
	}
	defer st31.Close()

	coord, err := st31.RegistrarCoord(ctx, Registro{Nome: "coord-rb", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord schema 31: %v", err)
	}
	onda, err := st31.CriarOnda(ctx, coord, NovaOnda{
		Nome: "rb31", Titulo: "Rollback 31->32", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "orq", Ref: 149}},
	})
	if err != nil {
		t.Fatalf("CriarOnda schema 31: %v", err)
	}

	// 2. Processo novo (schema 32) migra o banco para 32 com st31 AINDA ABERTO.
	st32, err := Open(ctx, banco)
	if err != nil {
		t.Fatalf("Open schema 32: %v", err)
	}
	defer st32.Close()

	// 3. Processo antigo já aberto (st31) ainda lê normalmente, mas escrita é negada com banco_somente_leitura.
	if _, err := st31.VerOnda(ctx, onda.ID); err != nil {
		t.Fatalf("leitura em schema 31 sobre banco 32 deveria funcionar: %v", err)
	}
	if _, err := st31.AbrirPendencia(ctx, &coord, refs.US{Projeto: "orq", Ref: 149}, "duvida", "bloqueada", "w1:p2"); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
		t.Fatalf("escrita em schema 31 já aberto sobre banco 32 deveria retornar banco_somente_leitura, veio: %v", err)
	}

	// 4. Novo processo schema 31 (rollback após migração) também abre somente leitura.
	st31Novo, err := OpenCom(ctx, banco, Opcoes{Migracoes: fs31})
	if err != nil {
		t.Fatalf("OpenCom rollback schema 31: %v", err)
	}
	defer st31Novo.Close()
	if _, err := st31Novo.VerOnda(ctx, onda.ID); err != nil {
		t.Fatalf("leitura após rollback schema 31 falhou: %v", err)
	}
	if _, err := st31Novo.AbrirPendencia(ctx, &coord, refs.US{Projeto: "orq", Ref: 149}, "duvida", "bloqueada2", "w1:p2"); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
		t.Fatalf("escrita após rollback schema 31 deveria retornar banco_somente_leitura, veio: %v", err)
	}

	// 5. Retorno ao schema 32 reconcilia acompanhamento normalmente.
	r, err := st32.ConsultarAcompanhamento(ctx, &coord, PedidoConsultaAcompanhamento{
		Consumidor: "rb-coord", OndaID: onda.ID, OferecerLote: true,
	})
	if err != nil || !r.ReconciliacaoNecessaria || r.ResumoReconciliado == nil {
		t.Fatalf("reconciliação no retorno ao schema 32 falhou: %+v err=%v", r, err)
	}
}
