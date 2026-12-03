// Package importarteste cria um central.db de schema 13, como o orq com SQLite o deixava, para os
// testes do importador. Só _test.go o importam.
package importarteste

import (
	"database/sql"
	"embed"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	_ "modernc.org/sqlite" // o mesmo driver do importador
)

// Os códigos dos dois links públicos da TG-2: um ativo e um revogado.
const (
	CodigoAtivo    = "LINK-ATIVO-00000000000000000000000000000000"
	CodigoRevogado = "LINK-REVOG-00000000000000000000000000000000"
)

// sqlite13 são as migrations 0001 a 0013 como o orq as publicou; dados.sql, o conteúdo.
//
//go:embed sqlite13/*.sql dados.sql
var arquivos embed.FS

// Criar grava o central.db num diretório temporário e devolve o caminho e a conexão que o
// escreveu, ainda aberta: o que ela gravou está no WAL.
func Criar(t testing.TB) (string, *sql.DB) {
	t.Helper()
	caminho := filepath.Join(t.TempDir(), "central.db")
	db, err := sql.Open("sqlite", "file:"+caminho+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	nomes, err := fs.Glob(arquivos, "sqlite13/*.sql")
	if err != nil || len(nomes) != 13 {
		t.Fatalf("importarteste: migrations do SQLite: %v %v", nomes, err)
	}
	sort.Strings(nomes)
	executar := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("importarteste: %v\n%s", err, q)
		}
	}
	ler := func(nome string) string {
		b, err := arquivos.ReadFile(nome)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, n := range nomes {
		executar(ler(n))
	}
	executar("PRAGMA user_version = 13")
	executar(strings.NewReplacer("HASH_ATIVO", central.HashCodigoLink(CodigoAtivo), "HASH_REVOGADO", central.HashCodigoLink(CodigoRevogado)).Replace(ler("dados.sql")))
	return caminho, db
}
