package central

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/jackc/pgx/v5/pgconn"
)

// traduzir transforma as falhas do Postgres que têm tratamento em erros tipados: trava ocupada
// (banco_ocupado), banco fora do alcance (banco_indisponivel) e texto que o banco não guarda
// (uso). O resto passa como veio.
func traduzir(err error, inicio time.Time) error {
	if err == nil {
		return nil
	}
	var tipado *output.Error
	if errors.As(err, &tipado) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch {
		case pg.Code == "55P03" || pg.Code == "40001" || pg.Code == "40P01":
			return ocupado(err, time.Since(inicio))
		case pg.Code == "22021" || pg.Code == "22P05":
			return uso("texto com byte que o banco não guarda (NUL ou UTF-8 inválido)", "tire o caractere do texto")
		case strings.HasPrefix(pg.Code, "08") || strings.HasPrefix(pg.Code, "53") || strings.HasPrefix(pg.Code, "57P") || strings.HasPrefix(pg.Code, "28") || pg.Code == "3D000":
			return indisponivel(err)
		}
		return err
	}
	var conexao *pgconn.ConnectError
	var rede net.Error
	if errors.As(err, &conexao) || errors.As(err, &rede) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, io.ErrUnexpectedEOF) || pgconn.SafeToRetry(err) {
		return indisponivel(err)
	}
	return err
}

// ocupado é o banco_ocupado: outro processo segurou a trava de escrita por tempo demais, ou o
// Postgres desfez a transação por disputa.
func ocupado(err error, espera time.Duration) error {
	e := &output.Error{Code: "banco_ocupado", Cause: fmt.Sprintf("%s (depois de %d ms)", err, espera.Milliseconds()), Exit: output.ExitConflict}
	if espera >= esperaTrava-time.Second {
		e.Recovery = fmt.Sprintf("outro processo segurou o banco por mais de %d s; veja se algum orq travou e tente de novo", int(esperaTrava.Seconds()))
	} else {
		e.Recovery = "o Postgres desfez a transação por disputa; tente de novo e, se repetir, reporte o caso no BasisTI/orq com esta causa"
	}
	return e
}

// PodeEsperar diz se err é um banco_indisponivel que o tempo resolve: o Postgres ainda não
// responde ou está subindo. Credencial recusada (classe 28) e banco inexistente (3D000) não passam
// sozinhos.
func PodeEsperar(err error) bool {
	if err == nil {
		return false
	}
	e := output.AsError(err)
	return e.Code == "banco_indisponivel" && !strings.Contains(e.Cause, "SQLSTATE 28") && !strings.Contains(e.Cause, "SQLSTATE 3D000")
}

// indisponivel é o banco fora do alcance. A causa vem do pgx, que cita host, usuário e banco,
// nunca a senha.
func indisponivel(err error) error {
	return &output.Error{Code: "banco_indisponivel", Cause: err.Error(), Recovery: "confira ORQ_DATABASE_URL e se o Postgres está no ar e aceita conexões", Exit: output.ExitUnexpected}
}
