package central

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// numFuturo é o número da migration que o orq "do futuro" tem a mais.
func numFuturo() int { return Schema() + 1 }

// expandir troca {U} pelo número da última migration real, {F} pelo da futura e {M} pelo seguinte.
func expandir(s string) string {
	return strings.NewReplacer("{U}", fmt.Sprint(Schema()), "{F}", fmt.Sprint(numFuturo()), "{M}", fmt.Sprint(numFuturo()+1)).Replace(s)
}

// migrationsMais devolve as migrations embutidas com mais uma, a "futura", o orq "do futuro".
func migrationsMais(t *testing.T, extra string) fs.FS {
	t.Helper()
	m := fstest.MapFS{}
	es, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		b, err := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		m["migrations/"+e.Name()] = &fstest.MapFile{Data: b}
	}
	m[fmt.Sprintf("migrations/%04d_futura.sql", numFuturo())] = &fstest.MapFile{Data: []byte(expandir(extra) + "\nCREATE TABLE futura (id INTEGER PRIMARY KEY);\n")}
	return m
}

// novoDoFuturo migra um banco novo com a futura e devolve a URL.
func novoDoFuturo(t *testing.T, diretivas string) string {
	t.Helper()
	url := pgteste.Novo(t)
	s, err := OpenCom(context.Background(), url, Opcoes{Migracoes: migrationsMais(t, diretivas)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return url
}

// sql roda um comando por fora da Store.
func cru(t *testing.T, s *Store, q string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), q); err != nil {
		t.Fatal(q, err)
	}
}

func TestMigrationsEmbutidasDeclaramValoresValidos(t *testing.T) {
	ms, err := listarMigrations(migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	// A 0014 é o esquema inicial do Postgres: continua a numeração do SQLite, que parou na 13.
	if len(ms) == 0 || ms[0].versao != 14 || ms[0].leitor != 14 || ms[0].escritor != 14 {
		t.Fatalf("primeira migration = %+v", ms)
	}
	if ms[len(ms)-1].versao != Schema() {
		t.Fatalf("Schema() = %d", Schema())
	}
}

func TestMigrationGravaOMinimo(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	if _, existe, err := LerEstado(ctx, url); err != nil || existe {
		t.Fatalf("esquema vazio: existe = %v, %v", existe, err)
	}
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e, err := s.Versoes(ctx)
	if err != nil || e.Banco != Schema() || e.LeitorMinimo != 17 || e.EscritorMinimo != 36 || e.Binario != Schema() {
		t.Fatalf("estado = %+v, %v", e, err)
	}
	// Sem a diretiva, a migration vale o próprio número: só abre quem a tem.
	d := novoDoFuturo(t, "-- sem diretiva")
	got, existe, err := LerEstado(ctx, d)
	if err != nil || !existe || got.Banco != numFuturo() || got.LeitorMinimo != numFuturo() || got.EscritorMinimo != numFuturo() {
		t.Fatalf("estado da futura sem diretiva = %+v, %v, %v", got, existe, err)
	}
}

// O binário com Schema maior ou igual ao leitor mínimo abre o banco mais novo, sem migrar.
func TestAbreBancoMaisNovoQuandoOLeitorMinimoPermite(t *testing.T) {
	ctx := context.Background()
	url := novoDoFuturo(t, "-- orq:leitor-minimo {U}\n-- orq:escritor-minimo {U}")
	chamou := false
	s, err := OpenCom(ctx, url, Opcoes{AntesDeMigrar: func(Migracao) { chamou = true }})
	if err != nil {
		t.Fatalf("abrir: %v", err)
	}
	defer s.Close()
	if chamou {
		t.Fatal("abrir um banco mais novo não migra nem avisa")
	}
	if _, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "wA:p1"}); err != nil {
		t.Fatalf("escrever: %v", err)
	}
	if v, err := s.Versoes(ctx); err != nil || v.Banco != numFuturo() {
		t.Fatalf("versões = %+v, %v", v, err)
	}
}

// Declarar só o leitor mínimo deixa o binário anterior ler, mas não escrever.
func TestBancoMaisNovoSomenteLeitura(t *testing.T) {
	ctx := context.Background()
	url := novoDoFuturo(t, "-- orq:leitor-minimo {U}")
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("abrir: %v", err)
	}
	defer s.Close()
	if _, err := s.ListarCoords(ctx); err != nil {
		t.Fatalf("ler: %v", err)
	}
	_, err = s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "wA:p1"})
	if codigo(err) != "banco_somente_leitura" {
		t.Fatalf("escrever = %v", err)
	}
	if !strings.Contains(recoveryDe(err), "orq upgrade") {
		t.Fatalf("recovery não aponta orq upgrade: %v", err)
	}
	e, err := s.Versoes(ctx)
	if err != nil || e.EscritorMinimo != numFuturo() || e.LeitorMinimo != Schema() || e.Binario != Schema() {
		t.Fatalf("versoes = %+v, %v", e, err)
	}
}

// Migration que exige a própria versão (ou mais) para ler recusa o binário anterior.
func TestBancoMaisNovoRecusadoAbaixoDoLeitorMinimo(t *testing.T) {
	url := novoDoFuturo(t, "-- orq:leitor-minimo {F}")
	_, err := Open(context.Background(), url)
	if codigo(err) != "versao_do_banco" {
		t.Fatalf("abrir = %v", err)
	}
	if !strings.Contains(recoveryDe(err), "orq upgrade") {
		t.Fatalf("recovery = %q", recoveryDe(err))
	}
}

// Banco mais novo sem o mínimo gravado só abre em quem tem a mesma versão.
func TestBancoSemOMinimoGravado(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	cru(t, s, "DELETE FROM banco_meta WHERE chave <> 'versao'")
	cru(t, s, "UPDATE banco_meta SET valor = '99' WHERE chave = 'versao'")
	_ = s.Close()
	if _, err := Open(ctx, url); codigo(err) != "versao_do_banco" {
		t.Fatalf("v99 sem mínimo: %v", err)
	}
}

// O aviso antes de migrar traz o que o banco passa a exigir, somando as migrations pendentes.
func TestAntesDeMigrarInformaOExigido(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	var m Migracao
	s, err = OpenCom(ctx, url, Opcoes{Migracoes: migrationsMais(t, "-- orq:leitor-minimo {U}\n-- orq:escritor-minimo {F}"), AntesDeMigrar: func(x Migracao) { m = x }})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if (m != Migracao{De: Schema(), Para: numFuturo(), LeitorMinimo: Schema(), EscritorMinimo: numFuturo()}) {
		t.Fatalf("migração = %+v", m)
	}
}

func TestDiretivaInvalida(t *testing.T) {
	url := pgteste.Novo(t)
	for _, d := range []string{"-- orq:leitor-minimo {M}", "-- orq:leitor-minimo x", "-- orq:leitor-minimo {F}\n-- orq:escritor-minimo {U}"} {
		_, err := OpenCom(context.Background(), url, Opcoes{Migracoes: migrationsMais(t, d)})
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%04d_futura.sql", numFuturo())) {
			t.Errorf("%q: err = %v", d, err)
		}
	}
}

// Migration que falha não deixa metade aplicada: o esquema segue sem o orq e migra depois.
func TestMigrationQueFalhaNaoDeixaMetade(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	m := migrationsMais(t, "").(fstest.MapFS)
	m[fmt.Sprintf("migrations/%04d_futura.sql", numFuturo())] = &fstest.MapFile{Data: []byte("CREATE TABLE futura (id INTEGER); SELECT nao_existe;")}
	if _, err := OpenCom(ctx, url, Opcoes{Migracoes: m}); err == nil {
		t.Fatal("a migration quebrada abriu")
	}
	if _, existe, err := LerEstado(ctx, url); err != nil || existe {
		t.Fatalf("ficou metade: existe = %v, %v", existe, err)
	}
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

// Várias aberturas de um banco vazio migram uma vez só, sob a trava de escrita.
func TestMigracaoConcorrenteRespeitaATrava(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	var mu sync.Mutex
	migracoes := 0
	var wg sync.WaitGroup
	erros := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := OpenCom(ctx, url, Opcoes{AntesDeMigrar: func(Migracao) { mu.Lock(); migracoes++; mu.Unlock() }})
			if err != nil {
				erros <- err
				return
			}
			_ = st.Close()
		}()
	}
	wg.Wait()
	close(erros)
	for err := range erros {
		t.Errorf("abrir: %v", err)
	}
	if migracoes != 1 {
		t.Fatalf("%d aberturas migraram, queria 1", migracoes)
	}
}

func recoveryDe(err error) string { return output.AsError(err).Recovery }

// Um Store aberto antes de outro processo migrar o banco (o daemon fica aberto o tempo todo)
// confere o mínimo gravado a cada transação, não só ao abrir.
func TestConexaoAbertaAntesDaMigrationRespeitaOEscritorMinimo(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	antigo, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer antigo.Close()
	if _, err := antigo.RegistrarCoord(ctx, Registro{Nome: "antes"}); err != nil {
		t.Fatalf("antes da migration: %v", err)
	}
	novo, err := OpenCom(ctx, url, Opcoes{Migracoes: migrationsMais(t, "-- orq:leitor-minimo {U}\n-- orq:escritor-minimo {F}")})
	if err != nil {
		t.Fatal(err)
	}
	defer novo.Close()

	if _, err := antigo.RegistrarCoord(ctx, Registro{Nome: "depois"}); codigo(err) != "banco_somente_leitura" {
		t.Fatalf("RegistrarCoord pela conexão antiga = %v, quero banco_somente_leitura", err)
	}
	if err := antigo.GravarCache(ctx, FonteHerdr, "", map[string]string{"k": "v"}, nil); codigo(err) != "banco_somente_leitura" {
		t.Fatalf("GravarCache pela conexão antiga = %v, quero banco_somente_leitura", err)
	}
	if err := antigo.ConferirEscrita(ctx); codigo(err) != "banco_somente_leitura" {
		t.Fatalf("ConferirEscrita = %v", err)
	}
	// A leitura continua: o leitor mínimo é a versão dele.
	if _, err := antigo.Snapshot(ctx, false); err != nil {
		t.Fatalf("leitura pela conexão antiga: %v", err)
	}
	if e := output.AsError(antigo.GravarCache(ctx, FonteHerdr, "", nil, nil)); !strings.Contains(e.Recovery, "orq upgrade") {
		t.Fatalf("recovery = %q", e.Recovery)
	}
	if _, err := novo.RegistrarCoord(ctx, Registro{Nome: "novo"}); err != nil {
		t.Fatalf("o orq novo escreve: %v", err)
	}
}

// Quando a migration sobe o leitor mínimo, a conexão que perdeu a leitura falha com o erro
// tipado em vez de ler tabelas de um esquema que não conhece.
func TestConexaoAbertaAntesDaMigrationRespeitaOLeitorMinimo(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	antigo, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer antigo.Close()
	novo, err := OpenCom(ctx, url, Opcoes{Migracoes: migrationsMais(t, "-- orq:leitor-minimo {F}\n-- orq:escritor-minimo {F}")})
	if err != nil {
		t.Fatal(err)
	}
	defer novo.Close()

	if _, err := antigo.Snapshot(ctx, false); codigo(err) != "versao_do_banco" {
		t.Fatalf("leitura pela conexão antiga = %v, quero versao_do_banco", err)
	}
	if _, err := antigo.RegistrarCoord(ctx, Registro{Nome: "x"}); codigo(err) != "versao_do_banco" {
		t.Fatalf("escrita pela conexão antiga = %v, quero versao_do_banco", err)
	}
	if e := output.AsError(antigo.GravarCache(ctx, FonteHerdr, "", nil, nil)); !strings.Contains(e.Recovery, "orq upgrade") {
		t.Fatalf("recovery = %q", e.Recovery)
	}
}

func TestClassificacaoRollbackSchema34(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	anterior := migracoesAte(t, 34)
	abrir := func(opts Opcoes) *Store {
		s, err := OpenCom(ctx, url, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	antigo := abrir(Opcoes{Migracoes: anterior})
	co := coord(t, antigo, "a", "w1:p1", "orq")
	u := us(t, "orq/170")
	o := onda(t, antigo, co, NovaOnda{Titulo: "antes", US: []refs.US{u}})
	if c, err := antigo.ConsultarContexto(ctx, nil, FiltroContexto{US: &u}); err != nil || len(c.US) != 1 || c.US[0].Classificacao.Presente {
		t.Fatalf("contexto schema 34: %+v %v", c.US, err)
	}
	if m, err := antigo.ConsultarMetricas(ctx, nil, FiltroMetricas{US: &u}); err != nil || m.Classificacoes != nil {
		t.Fatalf("métricas schema 34: %+v %v", m.Classificacoes, err)
	}
	// Preserva o cenário histórico 34 → 35, antes do piso de escrita da 0036.
	atual := abrir(Opcoes{Migracoes: migracoesAte(t, 35)})
	if v, err := atual.Versoes(ctx); err != nil || v.Banco != 35 || v.EscritorMinimo != 34 || v.LeitorMinimo != 17 {
		t.Fatal(v, err)
	}
	for _, schema := range []int{32, 33} {
		legado := abrir(Opcoes{Migracoes: migracoesAte(t, schema)})
		if _, err := legado.VerOnda(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		if err := legado.ConferirEscrita(ctx); codigo(err) != "banco_somente_leitura" {
			t.Fatalf("schema %d: %v", schema, err)
		}
	}
	if _, err := atual.RegistrarClassificacao(ctx, nil, u, pedidoClasse(o.ID)); err != nil {
		t.Fatal(err)
	}
	volta := abrir(Opcoes{Migracoes: anterior})
	for _, st := range []string{"done", "wait"} {
		if _, _, err := volta.AtualizarStatus(ctx, nil, u, MudancaStatus{Status: st, Forcar: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := volta.EncerrarOnda(ctx, "", o.ID); err != nil {
		t.Fatal(err)
	}
	onda(t, volta, co, NovaOnda{Titulo: "depois", US: []refs.US{u}})
	m, err := abrir(Opcoes{}).ConsultarMetricas(ctx, nil, FiltroMetricas{US: &u})
	if err != nil || len(m.Classificacoes) != 2 || m.Classificacoes[0].Classificacao.OndaID != o.ID || m.Classificacoes[1].Classificacao != nil {
		t.Fatalf("%+v %v", m, err)
	}
}
