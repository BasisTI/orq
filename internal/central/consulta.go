package central

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"
)

type chaveObsSQL struct{}

// ComObservadorSQL anota no contexto um observador chamado a cada consulta SQL executada pelo
// pacote central. Serve à medição em testes e benchmarks; sem observador no contexto não há custo.
func ComObservadorSQL(ctx context.Context, fn func(query string, duracao time.Duration)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, chaveObsSQL{}, fn)
}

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
	if fn, ok := ctx.Value(chaveObsSQL{}).(func(string, time.Duration)); ok && fn != nil {
		inicio := time.Now()
		rows, err := c.e.QueryContext(ctx, posicional(q), args...)
		fn(q, time.Since(inicio))
		return rows, err
	}
	return c.e.QueryContext(ctx, posicional(q), args...)
}

func (c conexao) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	if fn, ok := ctx.Value(chaveObsSQL{}).(func(string, time.Duration)); ok && fn != nil {
		inicio := time.Now()
		row := c.e.QueryRowContext(ctx, posicional(q), args...)
		fn(q, time.Since(inicio))
		return row
	}
	return c.e.QueryRowContext(ctx, posicional(q), args...)
}

func (c conexao) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	if fn, ok := ctx.Value(chaveObsSQL{}).(func(string, time.Duration)); ok && fn != nil {
		inicio := time.Now()
		res, err := c.e.ExecContext(ctx, posicional(q), args...)
		fn(q, time.Since(inicio))
		return res, err
	}
	return c.e.ExecContext(ctx, posicional(q), args...)
}

type executorObs struct {
	e   executor
	obs func(string)
}

func (x executorObs) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	x.obs(q)
	return x.e.QueryContext(ctx, q, args...)
}

func (x executorObs) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	x.obs(q)
	return x.e.QueryRowContext(ctx, q, args...)
}

func (x executorObs) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	x.obs(q)
	return x.e.ExecContext(ctx, q, args...)
}

func (s *Store) novaConexao(e executor) conexao {
	if s.ObservadorSQL != nil {
		return conexao{executorObs{e: e, obs: s.ObservadorSQL}}
	}
	return conexao{e}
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
