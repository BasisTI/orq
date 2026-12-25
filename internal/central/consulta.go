package central

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
)

// executor é o que *sql.DB e *sql.Tx têm em comum.
type executor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// conexao é o querier do pacote: aceita os parâmetros escritos como ?, que o Postgres quer
// numerados ($1, $2, …).
type conexao struct{ e executor }

func (c conexao) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return c.e.QueryContext(ctx, posicional(q), args...)
}

func (c conexao) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return c.e.QueryRowContext(ctx, posicional(q), args...)
}

func (c conexao) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return c.e.ExecContext(ctx, posicional(q), args...)
}

// tx é uma transação do Store.
type tx struct {
	conexao
	acordarAcomp bool
}

// posicional troca cada ? fora de literal entre aspas simples e de comentário de linha pelo
// parâmetro numerado do Postgres. Sem ?, o texto volta como veio (é o caso das migrations).
func posicional(q string) string {
	if !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	n := 0
	literal, comentario := false, false
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case comentario:
			comentario = c != '\n'
		case literal:
			literal = c != '\''
		case c == '\'':
			literal = true
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			comentario = true
		case c == '?':
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
