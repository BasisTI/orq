// Package importar lê o central.db do orq em SQLite (schema 13), para o orq servidor importar
// gravá-lo na Central (US #125). É o único pacote que conhece SQLite: a store é só PostgreSQL, e
// quem grava o que se lê aqui é a central.
package importar

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	_ "modernc.org/sqlite" // driver em Go puro, sem cgo
)

// Schema é a versão do central.db que se importa: a última que o orq com SQLite publicou.
const Schema = 13

func invalido(cause string) error {
	return &output.Error{Code: "central_db_invalido", Cause: cause, Recovery: "aponte o central.db do diretório de estado do orq antigo (~/.local/state/orq/central.db), com o -wal ao lado se houver", Exit: output.ExitUsage}
}

// Ler lê o central.db inteiro num instante só. Abre só para leitura, sem alterar o arquivo, e
// enxerga o que ainda está no WAL.
func Ler(ctx context.Context, caminho string) (central.DadosImportacao, error) {
	abs, err := filepath.Abs(caminho)
	if err != nil {
		return nil, invalido(err.Error())
	}
	info, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &output.Error{Code: "nao_encontrado", Cause: "não há arquivo em " + abs, Recovery: "confira o caminho do central.db", Exit: output.ExitNotFound}
	}
	if err != nil {
		return nil, invalido(err.Error())
	}
	if !info.Mode().IsRegular() {
		return nil, invalido(abs + " não é um arquivo")
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: abs}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(15000)")
	if err != nil {
		return nil, invalido(err.Error())
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, invalido(err.Error())
	}
	defer func() { _ = tx.Rollback() }()
	var versao int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&versao); err != nil {
		return nil, invalido(abs + " não abre como SQLite: " + err.Error())
	}
	if versao != Schema {
		return nil, &output.Error{Code: "central_db_versao", Cause: fmt.Sprintf("%s está no schema %d; a importação lê o %d", abs, versao, Schema),
			Recovery: "um central.db mais antigo chega ao 13 ao ser aberto por qualquer escrita do último orq com SQLite (commit 87ed624)", Exit: output.ExitConflict}
	}
	dados := central.DadosImportacao{}
	for _, t := range central.TabelasImportacao() {
		linhas, err := lerTabela(ctx, tx, t)
		if err != nil {
			return nil, invalido("tabela " + t.Nome + ": " + err.Error())
		}
		dados[t.Nome] = linhas
	}
	return dados, nil
}

// lerTabela lê as linhas na ordem em que foram gravadas.
func lerTabela(ctx context.Context, tx *sql.Tx, t central.TabelaImportada) ([]central.LinhaImportada, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(t.Colunas, ", ")+" FROM "+t.Nome+" ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []central.LinhaImportada
	for rows.Next() {
		valores := make([]any, len(t.Colunas))
		ptrs := make([]any, len(valores))
		for i := range valores {
			ptrs[i] = &valores[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		l := central.LinhaImportada{}
		for i, c := range t.Colunas {
			l[c] = valores[i]
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
