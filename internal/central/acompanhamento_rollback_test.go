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
// escritor-minimo 32) impede que um processo schema anterior (inclusive já aberto antes da migração)
// escreva no banco migrado (banco_somente_leitura), mantendo leituras compatíveis e retomada
// com reconciliação no binário schema atual.
func TestRollbackSchema31SobreBanco32(t *testing.T) { testarRollbackAcompanhamento(t, "0032_") }
func TestRollbackSchema32SobreBanco33(t *testing.T) {
	testarRollbackAcompanhamento(t, "0033_")
}
func TestRollbackVariantesSchema35SobreBanco36(t *testing.T) {
	testarRollbackAcompanhamento(t, "0036_")
}
func testarRollbackAcompanhamento(t *testing.T, limite string) {
	ctx := context.Background()
	banco := pgteste.Novo(t)

	// Monta fs de migrations anteriores ao limite.
	anteriores := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("ReadDir migrations: %v", err)
	}
	for _, e := range entries {
		if e.Name() >= limite {
			continue
		}
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		anteriores["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}

	// 1. Processo antigo (schema anterior) abre o banco e cria onda.
	antigo, err := OpenCom(ctx, banco, Opcoes{Migracoes: anteriores})
	if err != nil {
		t.Fatalf("OpenCom schema anterior: %v", err)
	}
	defer antigo.Close()

	coord, err := antigo.RegistrarCoord(ctx, Registro{Nome: "coord-rb", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord schema anterior: %v", err)
	}
	onda, err := antigo.CriarOnda(ctx, coord, NovaOnda{
		Nome: "rb31", Titulo: "Rollback 31->32", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "orq", Ref: 149}},
	})
	if err != nil {
		t.Fatalf("CriarOnda schema anterior: %v", err)
	}

	// 2. Processo novo (schema atual) migra o banco com antigo AINDA ABERTO.
	atual, err := Open(ctx, banco)
	if err != nil {
		t.Fatalf("Open schema atual: %v", err)
	}
	defer atual.Close()

	// 3. Processo antigo já aberto (antigo) ainda lê normalmente, mas escrita é negada com banco_somente_leitura.
	if _, err := antigo.VerOnda(ctx, onda.ID); err != nil {
		t.Fatalf("leitura em schema anterior sobre banco atual deveria funcionar: %v", err)
	}
	if _, err := antigo.AbrirPendencia(ctx, &coord, refs.US{Projeto: "orq", Ref: 149}, "duvida", "bloqueada", "w1:p2"); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
		t.Fatalf("escrita em schema anterior já aberto sobre banco atual deveria retornar banco_somente_leitura, veio: %v", err)
	}

	// 4. Novo processo schema anterior (rollback após migração) também abre somente leitura.
	antigoNovo, err := OpenCom(ctx, banco, Opcoes{Migracoes: anteriores})
	if err != nil {
		t.Fatalf("OpenCom rollback schema anterior: %v", err)
	}
	defer antigoNovo.Close()
	if _, err := antigoNovo.VerOnda(ctx, onda.ID); err != nil {
		t.Fatalf("leitura após rollback schema anterior falhou: %v", err)
	}
	if _, err := antigoNovo.AbrirPendencia(ctx, &coord, refs.US{Projeto: "orq", Ref: 149}, "duvida", "bloqueada2", "w1:p2"); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
		t.Fatalf("escrita após rollback schema anterior deveria retornar banco_somente_leitura, veio: %v", err)
	}

	// 5. Retorno ao schema atual reconcilia acompanhamento normalmente.
	r, err := atual.ConsultarAcompanhamento(ctx, &coord, PedidoConsultaAcompanhamento{
		Consumidor: "rb-coord", OndaID: onda.ID, OferecerLote: true,
	})
	if err != nil || !r.ReconciliacaoNecessaria || r.ResumoReconciliado == nil {
		t.Fatalf("reconciliação no retorno ao schema atual falhou: %+v err=%v", r, err)
	}
}
