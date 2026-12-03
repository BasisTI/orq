package central

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// A versão de um binário do orq, para decidir se ele lê o banco, é a última migration que ele
// embute (Schema). Cada migration declara, nos comentários do próprio arquivo, a menor versão
// dessas que ainda usa o banco migrado por ela:
//
//	-- orq:leitor-minimo N    abre o banco e lê (padrão: o número da própria migration)
//	-- orq:escritor-minimo N  também escreve (padrão: o número da própria migration)
//
// O banco guarda a própria versão e o maior valor de cada mínimo entre as migrations aplicadas,
// na tabela banco_meta (criada pela 0014, a primeira do Postgres). Um orq cuja última migration é
// menor que o escritor mínimo, mas não menor que o leitor mínimo, abre o banco só para leitura;
// menor que o leitor mínimo, recusa (versao_do_banco). Sem declaração, vale o número da própria
// migration: só abre quem a tem.
const (
	diretivaLeitor   = "-- orq:leitor-minimo "
	diretivaEscritor = "-- orq:escritor-minimo "
	chaveVersao      = "versao"
	chaveLeitor      = "leitor_minimo"
	chaveEscritor    = "escritor_minimo"
)

// Opcoes ajusta a abertura do banco.
type Opcoes struct {
	// Migracoes substitui as migrations embutidas (o diretório "migrations" dentro do fs); os
	// testes usam para simular um orq mais novo ou mais velho.
	Migracoes fs.FS
	// AntesDeMigrar roda, sob a trava de escrita e antes de a primeira migration pendente ser
	// aplicada, com o que o banco passará a exigir. Não roda com o banco em dia.
	AntesDeMigrar func(Migracao)
}

func (o Opcoes) fonte() fs.FS {
	if o.Migracoes != nil {
		return o.Migracoes
	}
	return migrationsFS
}

// Migracao descreve a migração que está para acontecer.
type Migracao struct {
	De, Para       int // versão atual do banco e o que ela passa a ser
	LeitorMinimo   int // menor Schema que ainda abre o banco depois da migração
	EscritorMinimo int // menor Schema que ainda escreve nele
}

// EstadoVersao é a versão do banco e o que ele exige de quem o abre.
type EstadoVersao struct {
	Banco          int `json:"banco"`
	LeitorMinimo   int `json:"leitor_minimo"`
	EscritorMinimo int `json:"escritor_minimo"`
	// Binario é o Schema do orq que leu; zero quando o estado vem só do arquivo.
	Binario int `json:"binario,omitempty"`
}

// PodeLer diz se um orq com esse Schema abre o banco.
func (e EstadoVersao) PodeLer(schema int) bool { return schema >= e.LeitorMinimo }

// PodeEscrever diz se um orq com esse Schema escreve no banco.
func (e EstadoVersao) PodeEscrever(schema int) bool { return schema >= e.EscritorMinimo }

// Schema é a última migration embutida neste binário: a versão dele, para o leitor mínimo.
func Schema() int {
	ms, err := listarMigrations(migrationsFS)
	if err != nil || len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].versao
}

type migracao struct {
	versao           int
	nome, sql        string
	leitor, escritor int
}

func listarMigrations(fsys fs.FS) ([]migracao, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, err
	}
	var ms []migracao
	for _, e := range entries {
		n, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return nil, fmt.Errorf("migration %s sem número", e.Name())
		}
		b, err := fs.ReadFile(fsys, "migrations/"+e.Name())
		if err != nil {
			return nil, err
		}
		m := migracao{versao: n, nome: e.Name(), sql: string(b), leitor: n, escritor: n}
		for _, l := range strings.Split(m.sql, "\n") {
			l = strings.TrimSpace(l)
			for _, d := range []struct {
				prefixo string
				dest    *int
			}{{diretivaLeitor, &m.leitor}, {diretivaEscritor, &m.escritor}} {
				if v, ok := strings.CutPrefix(l, d.prefixo); ok {
					x, err := strconv.Atoi(strings.TrimSpace(v))
					if err != nil || x < 1 || x > n {
						return nil, fmt.Errorf("migration %s: %q deve ser um número de 1 a %d", e.Name(), strings.TrimSpace(l), n)
					}
					*d.dest = x
				}
			}
		}
		if m.escritor < m.leitor {
			return nil, fmt.Errorf("migration %s: escritor-minimo (%d) menor que leitor-minimo (%d)", e.Name(), m.escritor, m.leitor)
		}
		ms = append(ms, m)
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].versao < ms[j].versao })
	return ms, nil
}

// temMeta diz se o esquema corrente já tem o banco do orq. Consulta o catálogo em vez de usar
// to_regclass, que responde pelo cache do backend: depois de esperar a trava de escrita, ele
// ainda diria que a tabela criada por quem a segurava não existe.
func temMeta(ctx context.Context, q querier) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = 'banco_meta' AND n.nspname = current_schema())`).Scan(&ok)
	return ok, err
}

// lerMeta devolve o que o banco_meta guarda, que precisa existir.
func lerMeta(ctx context.Context, q querier) (EstadoVersao, error) {
	var e EstadoVersao
	rows, err := q.QueryContext(ctx, "SELECT chave, valor FROM banco_meta")
	if err != nil {
		return e, err
	}
	defer rows.Close()
	for rows.Next() {
		var chave, v string
		if err := rows.Scan(&chave, &v); err != nil {
			return e, err
		}
		x, err := strconv.Atoi(v)
		if err != nil {
			return e, fmt.Errorf("banco_meta: %s = %q não é um número", chave, v)
		}
		switch chave {
		case chaveVersao:
			e.Banco = x
		case chaveLeitor:
			e.LeitorMinimo = x
		case chaveEscritor:
			e.EscritorMinimo = x
		}
	}
	if err := rows.Err(); err != nil {
		return e, err
	}
	// Mínimo ausente: só abre quem tem a mesma versão.
	if e.LeitorMinimo == 0 {
		e.LeitorMinimo = e.Banco
	}
	if e.EscritorMinimo == 0 {
		e.EscritorMinimo = e.Banco
	}
	return e, nil
}

// lerVersao é a versão do banco; zero num esquema ainda sem o orq.
func lerVersao(ctx context.Context, q querier) (int, error) {
	ok, err := temMeta(ctx, q)
	if err != nil || !ok {
		return 0, err
	}
	e, err := lerMeta(ctx, q)
	return e.Banco, err
}

// declarado junta o mínimo gravado no banco com o das migrations que vão ser aplicadas.
func declarado(ctx context.Context, q querier, ms []migracao, atual int) (leitor, escritor int, err error) {
	if atual > 0 {
		e, err := lerMeta(ctx, q)
		if err != nil {
			return 0, 0, err
		}
		leitor, escritor = e.LeitorMinimo, e.EscritorMinimo
	}
	for _, m := range ms {
		if m.versao > atual {
			leitor, escritor = max(leitor, m.leitor), max(escritor, m.escritor)
		}
	}
	return leitor, escritor, nil
}

// gravarVersoes grava em banco_meta a versão e o mínimo exigido depois de aplicar as migrations
// acima de de.
func gravarVersoes(ctx context.Context, q querier, ms []migracao, de int) error {
	leitor, escritor, err := declarado(ctx, q, ms, de)
	if err != nil {
		return err
	}
	for _, v := range []struct {
		chave string
		valor int
	}{{chaveVersao, ms[len(ms)-1].versao}, {chaveLeitor, leitor}, {chaveEscritor, escritor}} {
		if _, err := q.ExecContext(ctx, `INSERT INTO banco_meta (chave, valor) VALUES (?, ?)
			ON CONFLICT (chave) DO UPDATE SET valor = excluded.valor`, v.chave, strconv.Itoa(v.valor)); err != nil {
			return err
		}
	}
	return nil
}

// compativel confere, na transação q, o banco contra o Schema deste Store (ultima). Banco até a
// ultima migration é compatível. Um mais novo só abre se ultima >= leitor mínimo gravado nele
// (versao_do_banco) e só aceita escrita se ultima >= escritor mínimo (banco_somente_leitura).
// Roda em toda transação, e não só na abertura: o orq servidor fica aberto enquanto outro
// processo migra o banco.
func (s *Store) compativel(ctx context.Context, q querier, escrita bool) error {
	e, err := lerMeta(ctx, q)
	if err != nil {
		return err
	}
	if e.Banco <= s.ultima {
		return nil
	}
	if s.ultima < e.LeitorMinimo {
		return erroVersaoDoBanco(e.Banco, s.ultima, e.LeitorMinimo)
	}
	if escrita && s.ultima < e.EscritorMinimo {
		e.Binario = s.ultima
		return erroSomenteLeitura(e)
	}
	return nil
}

// ConferirEscrita falha com banco_somente_leitura ou versao_do_banco se o banco já não aceita
// escrita deste orq. O daemon a chama pela API a cada ciclo: ele pode ficar muito tempo sem
// escrever (o cache só grava o que mudou) e, sem a conferência, não diria que o servidor parou de
// aceitar escrita.
func (s *Store) ConferirEscrita(ctx context.Context) error {
	return s.lendo(ctx, func(t *tx) error { return s.compativel(ctx, t, true) })
}

const recoveryUpgrade = "rode `orq upgrade`: ele atualiza o orq do go install e o do plugin do Herdr, reinicia o daemon e confere que todos ficaram na mesma versão"

func erroVersaoDoBanco(atual, ultima, leitor int) error {
	cause := fmt.Sprintf("o banco está na versão %d, mais nova que este orq (%d)", atual, ultima)
	if leitor > 0 {
		cause = fmt.Sprintf("o banco está na versão %d e só abre em orq que tenha a migration %d ou mais nova; este chega à %d", atual, leitor, ultima)
	}
	return &output.Error{Code: "versao_do_banco", Cause: cause, Recovery: recoveryUpgrade, Exit: output.ExitConflict}
}

func erroSomenteLeitura(e EstadoVersao) error {
	return &output.Error{Code: "banco_somente_leitura", Cause: fmt.Sprintf("o banco está na versão %d e só aceita escrita de orq que tenha a migration %d ou mais nova; este chega à %d e só lê", e.Banco, e.EscritorMinimo, e.Binario), Recovery: recoveryUpgrade, Exit: output.ExitConflict}
}

// Versoes devolve a versão do banco aberto e o que ele exige.
func (s *Store) Versoes(ctx context.Context) (EstadoVersao, error) {
	var e EstadoVersao
	err := s.lendo(ctx, func(t *tx) error {
		var err error
		e, err = lerMeta(ctx, t)
		return err
	})
	e.Binario = s.ultima
	return e, err
}

// LerEstado lê a versão do banco da URL sem migrar nem tomar a trava de escrita; existe é falso
// quando ainda não há banco. O orq upgrade usa para dizer quem não abre o banco.
func LerEstado(ctx context.Context, url string) (e EstadoVersao, existe bool, err error) {
	cfg, err := configurar(url)
	if err != nil {
		return e, false, err
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	inicio := time.Now()
	s := &Store{db: db}
	err = s.lendo(ctx, func(t *tx) error {
		var err error
		if existe, err = temMeta(ctx, t); err != nil || !existe {
			return err
		}
		e, err = lerMeta(ctx, t)
		return err
	})
	return e, existe, traduzir(err, inicio)
}
