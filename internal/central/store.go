// Package central guarda o estado da Central de US num PostgreSQL: coordenadores, ondas, US, MRs,
// pendências e o diário de eventos. Vários coordenadores escrevem no mesmo banco a partir de
// processos diferentes, então toda escrita é uma transação curta que começa tomando a trava de
// escrita (um advisory lock do Postgres, uma por esquema) e espera a vez pelo lock_timeout.
package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// VarBanco é a variável de ambiente com a URL do PostgreSQL da Central.
const VarBanco = "ORQ_DATABASE_URL"

// esperaTrava é quanto uma transação espera a trava de escrita de outro processo antes de desistir.
const esperaTrava = 15 * time.Second

// ocioMaximo derruba a transação de escrita de um processo parado no meio dela (suspenso, rede
// cortada), para a trava não ficar presa. As escritas do orq são curtas.
const ocioMaximo = time.Minute

// TravaEscritaSQL toma, até o fim da transação, a trava que serializa as escritas na Central do
// esquema corrente. Serve ao próprio Store e a quem precisa escrever por fora sem atravessá-lo.
const TravaEscritaSQL = "SELECT pg_advisory_xact_lock(7303729, hashtext(current_schema()))"

// maxConexoes limita as conexões de um processo ao Postgres.
const maxConexoes = 8

// Store é o acesso ao banco da Central.
type Store struct {
	db *sql.DB
	// ultima é a última migration que este Store conhece (o Schema dele). Toda transação
	// confere o banco contra ela, porque outro processo pode migrá-lo com este aberto. Veja versao.go.
	ultima int
	// Now é o relógio; os testes o trocam.
	Now func() time.Time
	// Heartbeat é o intervalo pedido aos daemons e OfflineApos, a idade do último heartbeat a
	// partir da qual a máquina está offline; zero usa HeartbeatPadrao e OfflinePadrao.
	Heartbeat, OfflineApos time.Duration
	// InatividadePatamares e InatividadeDesligada configuram os patamares progressivos de
	// detecção de onda parada (ORQ_INATIVIDADE_PATAMARES; US #194). Zero usa PatamaresInatividadePadrao.
	InatividadePatamares []PatamarInatividade
	InatividadeDesligada bool
	// PoliticaAPI descreve a janela de versões de API atendida pelo servidor (US #151).
	// Nil desativa o enriquecimento de faixa/encerramento (ex.: testes unitários diretos da store).
	PoliticaAPI *PoliticaAPI
	// ObservadorSQL, quando definido (usado em testes e benchmarks), recebe cada consulta SQL
	// executada nas transações do Store.
	ObservadorSQL func(query string)
	// SaudeProcesso, quando definido pelo orq servidor, fornece o resumo global de saúde do
	// processo HTTP/enriquecedor para a consulta consolidada do Gerente (US #195).
	SaudeProcesso func() *SaudeServidorResumo
	acompNotif    notificadorAcompanhamento
}

// DirPadrao resolve o diretório de estado (a trava e o log do daemon): $ORQ_STATE_DIR, depois
// $XDG_STATE_HOME/orq e, por fim, ~/.local/state/orq.
func DirPadrao(env func(string) string) (string, error) {
	if d := env("ORQ_STATE_DIR"); d != "" {
		return d, nil
	}
	if x := env("XDG_STATE_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "orq"), nil
	}
	home := env("HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", &output.Error{Code: "estado_indisponivel", Cause: "sem $HOME para achar o diretório de estado", Recovery: "defina ORQ_STATE_DIR", Exit: output.ExitUnexpected}
		}
		home = h
	}
	return filepath.Join(home, ".local", "state", "orq"), nil
}

const recoveryBanco = "defina ORQ_DATABASE_URL=postgres://usuário:senha@host:5432/banco no ambiente ou no orq.env do plugin; para uso individual, suba um Postgres local (veja o README, \"Banco\")"

// URLBanco devolve a URL do Postgres da Central, ou banco_nao_configurado.
func URLBanco(env func(string) string) (string, error) {
	if u := strings.TrimSpace(env(VarBanco)); u != "" {
		return u, nil
	}
	return "", &output.Error{Code: "banco_nao_configurado", Cause: VarBanco + " não está definida", Recovery: recoveryBanco, Exit: output.ExitUsage}
}

// configurar interpreta a URL. O erro não repete a URL, que costuma levar a senha.
func configurar(url string) (*pgx.ConnConfig, error) {
	if strings.TrimSpace(url) == "" {
		return nil, &output.Error{Code: "banco_nao_configurado", Cause: VarBanco + " não está definida", Recovery: recoveryBanco, Exit: output.ExitUsage}
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, &output.Error{Code: "banco_nao_configurado", Cause: VarBanco + " não é uma URL de Postgres válida", Recovery: recoveryBanco, Exit: output.ExitUsage}
	}
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = 10 * time.Second
	}
	if cfg.RuntimeParams["application_name"] == "" {
		cfg.RuntimeParams["application_name"] = "orq"
	}
	return cfg, nil
}

// Open abre o banco da URL e aplica as migrations pendentes.
func Open(ctx context.Context, url string) (*Store, error) {
	return OpenCom(ctx, url, Opcoes{})
}

// OpenCom é Open com as opções de Opcoes.
func OpenCom(ctx context.Context, url string, o Opcoes) (*Store, error) {
	cfg, err := configurar(url)
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(maxConexoes)
	db.SetMaxIdleConns(maxConexoes / 2)
	db.SetConnMaxIdleTime(5 * time.Minute)
	s := &Store{db: db, Now: time.Now}
	inicio := time.Now()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, traduzir(err, inicio)
	}
	if err := s.migrar(ctx, o); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close fecha o banco.
func (s *Store) Close() error { return s.db.Close() }

// migrar aplica, numa transação só e sob a trava de escrita, os arquivos NNNN_*.sql com número
// acima da versão do banco. Um banco mais novo que este orq só é aberto, sem migrar, se a
// migration que o levou até lá declarou que esta versão ainda o lê (veja versao.go).
func (s *Store) migrar(ctx context.Context, o Opcoes) error {
	ms, err := listarMigrations(o.fonte())
	if err != nil {
		return err
	}
	// Banco em dia não toma a trava de escrita: a maioria das aberturas é só leitura.
	inicio := time.Now()
	atual, err := lerVersao(ctx, conexao{s.db})
	if err != nil {
		return traduzir(err, inicio)
	}
	ultima := 0
	if len(ms) > 0 {
		ultima = ms[len(ms)-1].versao
	}
	s.ultima = ultima
	if atual == ultima {
		return nil
	}
	if atual > ultima {
		return traduzir(s.compativel(ctx, conexao{s.db}, false), inicio)
	}
	return s.travado(ctx, func(t *tx) error {
		atual, err := lerVersao(ctx, t)
		if err != nil {
			return err
		}
		if atual == ultima {
			return nil // outro processo migrou enquanto este esperava a trava
		}
		if atual > ultima {
			return erroVersaoDoBanco(atual, ultima, 0)
		}
		if o.AntesDeMigrar != nil {
			leitor, escritor, err := declarado(ctx, t, ms, atual)
			if err != nil {
				return err
			}
			o.AntesDeMigrar(Migracao{De: atual, Para: ultima, LeitorMinimo: leitor, EscritorMinimo: escritor})
		}
		for _, m := range ms {
			if m.versao <= atual {
				continue
			}
			if _, err := t.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("migration %s: %w", m.nome, err)
			}
		}
		return gravarVersoes(ctx, t, ms, atual)
	})
}

// travado roda fn numa transação que já tem a trava de escrita.
func (s *Store) travado(ctx context.Context, fn func(t *tx) error) error {
	inicio := time.Now()
	// READ COMMITTED explícito: com outro padrão no servidor, o instante da transação seria
	// tirado antes da espera pela trava, e quem esperou leria o estado velho.
	st, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return traduzir(err, inicio)
	}
	defer func() { _ = st.Rollback() }()
	// Sem argumentos o pgx usa o protocolo simples, que aceita vários comandos de uma vez.
	preparo := fmt.Sprintf("SET LOCAL lock_timeout = %d; SET LOCAL idle_in_transaction_session_timeout = %d; %s",
		esperaTrava.Milliseconds(), ocioMaximo.Milliseconds(), TravaEscritaSQL)
	if _, err := st.ExecContext(ctx, preparo); err != nil {
		return traduzir(err, inicio)
	}
	t := &tx{conexao: s.novaConexao(st)}
	if err := fn(t); err != nil {
		return traduzir(err, inicio)
	}
	if err := traduzir(st.Commit(), inicio); err != nil {
		return err
	}
	if t.acordarAcomp {
		s.acompNotif.acordar()
	}
	return nil
}

// escrever roda fn numa transação de escrita, com a trava já tomada.
func (s *Store) escrever(ctx context.Context, fn func(tx *tx) error) error {
	return s.travado(ctx, func(t *tx) error {
		// Com a trava de escrita já tomada: um banco migrado por outro processo depois da abertura
		// pode ter passado a exigir mais de quem escreve.
		if err := s.compativel(ctx, t, true); err != nil {
			return err
		}
		return fn(t)
	})
}

// ler roda fn numa transação só de leitura em que todas as consultas veem o mesmo instante.
func (s *Store) ler(ctx context.Context, fn func(tx *tx) error) error {
	return s.lendo(ctx, func(t *tx) error {
		if err := s.compativel(ctx, t, false); err != nil {
			return err
		}
		return fn(t)
	})
}

func (s *Store) lendo(ctx context.Context, fn func(tx *tx) error) error {
	inicio := time.Now()
	st, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return traduzir(err, inicio)
	}
	defer func() { _ = st.Rollback() }()
	return traduzir(fn(&tx{conexao: s.novaConexao(st)}), inicio)
}

func (s *Store) agora() string { return s.Now().UTC().Format(time.RFC3339) }

// evento grava uma linha no diário, na mesma transação da escrita que ela descreve.
type evento struct {
	coordenador string
	ondaID      int64
	projeto     string
	ref         int
	tipo        string
	detalhe     map[string]any
}

func (s *Store) registrar(ctx context.Context, tx *tx, e evento) error {
	d, err := json.Marshal(e.detalhe)
	if err != nil {
		return err
	}
	em := s.agora()
	_, err = tx.ExecContext(ctx, `INSERT INTO evento (ts, coordenador, onda_id, projeto, ref, tipo, detalhe) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		em, nulo(e.coordenador), nuloInt(e.ondaID), nulo(e.projeto), nuloInt(int64(e.ref)), e.tipo, string(d))
	if err == nil {
		if err = s.registrarAtividadeOndaTx(ctx, tx, e, em); err != nil {
			return err
		}
		switch e.tipo {
		case "pend.add", "pend.responder", "pend.itens_responder", "pend.resolver":
			return s.pendenciaMarcoTx(ctx, tx, e, em)
		}
	}
	return err
}

func nulo(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nuloInt(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func naoEncontrado(cause, recovery string) error {
	return &output.Error{Code: "nao_encontrado", Cause: cause, Recovery: recovery, Exit: output.ExitNotFound}
}

func uso(cause, recovery string) error {
	return &output.Error{Code: "uso", Cause: cause, Recovery: recovery, Exit: output.ExitUsage}
}

func conflito(code, cause, recovery string) error {
	return &output.Error{Code: code, Cause: cause, Recovery: recovery, Exit: output.ExitConflict}
}

// semLinha diz se err é o sql.ErrNoRows.
func semLinha(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func temControle(s string) bool { return strings.ContainsFunc(s, output.UnsafeRune) }
