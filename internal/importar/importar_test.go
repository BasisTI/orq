package importar_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/importar"
	"github.com/BasisTI/orq/internal/importar/importarteste"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestMain(m *testing.M) { os.Exit(pgteste.Main(m.Run)) }

const (
	codigoAtivo    = importarteste.CodigoAtivo
	codigoRevogado = importarteste.CodigoRevogado
	chaveMaquina   = "000102030405060708090a0b0c0d0e0f"
)

// abrirSQLite é o central.db de teste, com a conexão que o escreve ainda aberta (em WAL).
func abrirSQLite(t *testing.T) (string, *sql.DB) { t.Helper(); return importarteste.Criar(t) }

func exec(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.Exec(q); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

func destino() central.DestinoImportacao {
	return central.DestinoImportacao{Sub: "sub-cedric", Nome: "Cédric", Maquina: "cedagente", Chave: chaveMaquina, Hostname: "cedagente"}
}

func abrirPostgres(t *testing.T) (*central.Store, string) {
	t.Helper()
	url := pgteste.Novo(t)
	st, err := central.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, url
}

func importarDe(t *testing.T, st *central.Store, caminho string, d central.DestinoImportacao) central.RelatorioImportacao {
	t.Helper()
	r, err := tentar(st, caminho, d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func tentar(st *central.Store, caminho string, d central.DestinoImportacao) (central.RelatorioImportacao, error) {
	ctx := context.Background()
	dados, err := importar.Ler(ctx, caminho)
	if err != nil {
		return central.RelatorioImportacao{}, err
	}
	return st.Importar(ctx, dados, d)
}

// retrato é o conteúdo de todas as tabelas, para provar que rodar de novo não muda nada.
func retrato(t *testing.T, url string) map[string]string {
	t.Helper()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out := map[string]string{}
	for _, tabela := range []string{"usuario", "maquina", "coordenador", "coordenador_maquina", "onda", "us", "dependencia", "mr", "pendencia", "evento", "mensagem",
		"projeto_tom", "spec", "spec_versao", "spec_arquivo", "spec_leitura", "spec_conferencia", "spec_link", "cache", "token_publicado", "suspensao", "importacao"} {
		var s sql.NullString
		if err := db.QueryRow("SELECT string_agg(t::text, E'\\n' ORDER BY t::text) FROM " + tabela + " t").Scan(&s); err != nil {
			t.Fatalf("%s: %v", tabela, err)
		}
		out[tabela] = s.String
	}
	return out
}

func iguais(t *testing.T, antes, depois map[string]string) {
	t.Helper()
	for tabela, v := range antes {
		if depois[tabela] != v {
			t.Errorf("%s mudou:\nantes:\n%s\ndepois:\n%s", tabela, v, depois[tabela])
		}
	}
}

func contar(t *testing.T, url, consulta string) int {
	t.Helper()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(consulta).Scan(&n); err != nil {
		t.Fatalf("%s: %v", consulta, err)
	}
	return n
}

func como(sub string) context.Context {
	return central.ComUsuario(context.Background(), central.Usuario{ID: sub, Nome: "Cédric"})
}

func TestImportaTudoAoDonoEAMaquina(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	st, url := abrirPostgres(t)
	r := importarDe(t, st, caminho, destino())
	for tabela, n := range map[string]int{"coordenador": 2, "onda": 2, "us": 4, "dependencia": 1, "mr": 2, "pendencia": 3, "evento": 5, "mensagem": 1,
		"spec": 1, "spec_arquivo": 2, "spec_link": 2, "token_publicado": 1} {
		if got := r.Tabelas[tabela].Importadas; got != n {
			t.Errorf("%s: importadas %d, queria %d", tabela, got, n)
		}
	}
	if r.Maquina.Nome != "cedagente" || r.Usuario.ID != "sub-cedric" {
		t.Errorf("destino = %+v %+v", r.Usuario, r.Maquina)
	}
	for consulta, n := range map[string]int{
		"SELECT COUNT(*) FROM onda WHERE dono_id = 'sub-cedric' AND maquina_id IS NOT NULL":        2,
		"SELECT COUNT(*) FROM coordenador WHERE registrado_por = 'sub-cedric'":                     2,
		"SELECT COUNT(*) FROM coordenador_maquina WHERE pane_id = 'wA:p1'":                         1,
		"SELECT COUNT(*) FROM cache WHERE fonte = 'herdr'":                                         0,
		"SELECT COUNT(*) FROM suspensao":                                                           0,
		"SELECT COUNT(*) FROM token_publicado t JOIN maquina m ON m.id = t.maquina_id":             1,
		"SELECT COUNT(*) FROM evento WHERE tipo = 'central.importar'":                              1,
		"SELECT COUNT(*) FROM maquina WHERE chave = '" + chaveMaquina + "' AND nome = 'cedagente'": 1,
	} {
		if got := contar(t, url, consulta); got != n {
			t.Errorf("%s = %d, queria %d", consulta, got, n)
		}
	}

	ctx := como("sub-cedric")
	snap, err := st.Snapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Coordenadores) != 2 || len(snap.PendenciasAbertas) != 1 {
		t.Fatalf("snapshot: %d coordenadores, %d pendências abertas", len(snap.Coordenadores), len(snap.PendenciasAbertas))
	}
	p := snap.PendenciasAbertas[0]
	if p.ID != "TG-2#P1" || len(p.Opcoes) != 2 || !p.Opcoes[0].Recomendada {
		t.Errorf("pendência aberta = %+v", p)
	}
	ver, err := st.VerPendencia(ctx, nil, refs.Pend{US: refs.US{Projeto: "orq", Ref: 2}, Numero: 2})
	if err != nil {
		t.Fatal(err)
	}
	hist, err := st.HistoricoRespostas(ctx, refs.Pend{US: refs.US{Projeto: "orq", Ref: 2}, Numero: 2})
	if err != nil || ver.Resposta == nil || *ver.Resposta != "pode" || len(hist) != 2 {
		t.Errorf("respostas = %+v %+v %v", ver, hist, err)
	}
	diario, err := st.Diario(ctx, nil, central.FiltroDiario{OndaID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(diario) != 4 || diario[0].Tipo != "onda.criar" || diario[3].Tipo != "spec.registrar" {
		t.Errorf("diário da onda 7 = %+v", diario)
	}
	msgs, err := st.ListarMensagens(ctx, central.FiltroMensagens{OndaID: 7})
	if err != nil || len(msgs) != 1 {
		t.Errorf("mensagens = %+v %v", msgs, err)
	}
	publica, err := st.SpecPorHash(context.Background(), central.HashCodigoLink(codigoAtivo))
	if err != nil {
		t.Fatal(err)
	}
	if publica.Titulo != "Importar o central.db" || len(publica.Arquivos) != 2 || !strings.Contains(publica.Arquivos[0].Conteudo, "Spec importada") {
		t.Errorf("spec pública = %+v", publica)
	}
	if _, err := st.SpecPorHash(context.Background(), central.HashCodigoLink(codigoRevogado)); output.AsError(err).Code != "nao_encontrado" {
		t.Errorf("link revogado = %v", err)
	}
	links, err := st.ListarLinks(ctx, nil, refs.US{Projeto: "orq", Ref: 2})
	if err != nil || len(links) != 2 || links[0].ID != 3 || links[0].Acessos != 4 {
		t.Errorf("links = %+v %v", links, err)
	}
	// Outra pessoa não vê nada do que foi importado.
	outro, err := st.Snapshot(central.ComUsuario(context.Background(), central.Usuario{ID: "sub-outra"}), true)
	if err != nil || len(outro.Coordenadores) != 0 {
		t.Errorf("snapshot de outra pessoa = %+v %v", outro.Coordenadores, err)
	}
	// As identidades seguem de onde a origem parou: o que nasce depois não colide.
	coord, err := st.ResolverCoord(ctx, central.Resolucao{Flag: "assistente"})
	if err != nil {
		t.Fatal(err)
	}
	nova, err := st.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "Depois", Nome: "depois", Ate: "plano", Ordem: "livre", US: []refs.US{{Projeto: "orq", Ref: 50}}})
	if err != nil {
		t.Fatal(err)
	}
	if nova.ID <= 7 {
		t.Errorf("onda nova com id %d", nova.ID)
	}
}

func TestRodarDeNovoNaoDuplicaNemDesfaz(t *testing.T) {
	caminho, origem := abrirSQLite(t)
	st, url := abrirPostgres(t)
	importarDe(t, st, caminho, destino())
	antes := retrato(t, url)
	r := importarDe(t, st, caminho, destino())
	iguais(t, antes, retrato(t, url))
	if r.Total() != 0 || r.Tabelas["evento"].JaImportadas != 5 {
		t.Errorf("segunda rodada = %+v", r.Tabelas)
	}

	// Depois da virada, o servidor muda e remove coisas; rodar de novo não desfaz nem ressuscita.
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec(t, db, "UPDATE us SET status = 'rev' WHERE projeto = 'orq' AND ref = 2")
	exec(t, db, "DELETE FROM mr WHERE id = 9")
	exec(t, db, "DELETE FROM token_publicado")
	antes = retrato(t, url)
	importarDe(t, st, caminho, destino())
	iguais(t, antes, retrato(t, url))

	// O que a origem ganhou desde então entra, uma vez só.
	exec(t, origem, `INSERT INTO evento (id, ts, coordenador, onda_id, projeto, ref, tipo, detalhe) VALUES (6, '2026-11-04T10:00:00Z', 'assistente', 7, 'orq', 3, 'us.status', '{}')`)
	if r := importarDe(t, st, caminho, destino()); r.Tabelas["evento"].Importadas != 1 || r.Total() != 1 {
		t.Errorf("depois do evento novo = %+v", r.Tabelas)
	}
	if r := importarDe(t, st, caminho, destino()); r.Total() != 0 {
		t.Errorf("repetição = %+v", r.Tabelas)
	}
}

// A US já importada não é regravada, mas o contador de pendências dela acompanha o da origem: sem
// isso, a pendência que entra na repetição deixa o número dela livre aos olhos do servidor.
func TestPendenciaNovaNaRepeticaoAvancaOContadorDaUS(t *testing.T) {
	caminho, origem := abrirSQLite(t)
	st, url := abrirPostgres(t)
	importarDe(t, st, caminho, destino())
	exec(t, origem, `INSERT INTO pendencia (id, projeto, ref, numero, tipo, texto, aberta, aberta_em, resposta_versao) VALUES (20, 'orq', 2, 4, 'duvida', 'nova na origem', 1, '2026-11-05T10:00:00Z', 0)`)
	exec(t, origem, `UPDATE us SET proxima_pendencia = 5 WHERE projeto = 'orq' AND ref = 2`)
	if r := importarDe(t, st, caminho, destino()); r.Tabelas["pendencia"].Importadas != 1 {
		t.Fatalf("repetição = %+v", r.Tabelas)
	}
	p, err := st.AbrirPendencia(como("sub-cedric"), nil, refs.US{Projeto: "orq", Ref: 2}, "duvida", "aberta no servidor", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Numero != 5 {
		t.Errorf("número = %d, quero 5", p.Numero)
	}
	// O contador do servidor, agora à frente, não volta atrás.
	antes := retrato(t, url)
	importarDe(t, st, caminho, destino())
	iguais(t, antes, retrato(t, url))
}

// O SQLite reusa o id da última MR removida: na repetição, a URL nova chega com o id que o destino
// já deu à antiga. Ela entra com outro id; as demais mantêm o da origem.
func TestMRComIdReusadoNaOrigemEntraComOutroId(t *testing.T) {
	caminho, origem := abrirSQLite(t)
	st, url := abrirPostgres(t)
	const base = "https://github.com/BasisTI/orq/pull/"
	adicionar := func(n string) {
		t.Helper()
		exec(t, origem, `INSERT INTO mr (projeto, ref, url, projeto_path, iid, iac, adicionada_em) VALUES ('orq', 2, '`+base+n+`', 'BasisTI/orq', `+n+`, 0, '2026-11-05T10:00:00Z')`)
	}
	id := func(q *sql.DB, n string) (v int64) {
		t.Helper()
		if err := q.QueryRow("SELECT id FROM mr WHERE url = '" + base + n + "'").Scan(&v); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		return v
	}
	adicionar("80")
	importarDe(t, st, caminho, destino())
	// orq mr rm da MR de maior id e orq mr add de outras duas, como no orq antigo: a primeira reusa o 10.
	exec(t, origem, `DELETE FROM mr WHERE url = '`+base+`80'`)
	adicionar("90")
	adicionar("91")
	if a, b := id(origem, "90"), id(origem, "91"); a != 10 || b != 11 {
		t.Fatalf("a origem deu os ids %d e %d, quero 10 e 11", a, b)
	}
	if r := importarDe(t, st, caminho, destino()); r.Tabelas["mr"].Importadas != 2 {
		t.Fatalf("repetição = %+v", r.Tabelas["mr"])
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	antiga, reusada, seguinte := id(db, "80"), id(db, "90"), id(db, "91")
	if antiga != 10 || seguinte != 11 || reusada <= 11 {
		t.Errorf("ids no destino: antiga %d, reusada %d, seguinte %d", antiga, reusada, seguinte)
	}
	antes := retrato(t, url)
	if r := importarDe(t, st, caminho, destino()); r.Total() != 0 {
		t.Errorf("terceira rodada = %+v", r.Tabelas)
	}
	iguais(t, antes, retrato(t, url))
	// A sequência ficou à frente: o servidor liga outra MR sem bater.
	if _, _, err := st.AdicionarMR(como("sub-cedric"), nil, refs.US{Projeto: "orq", Ref: 2}, base+"92"); err != nil {
		t.Fatal(err)
	}
}

func TestDadoDoServidorNoCaminhoDesfazAImportacaoInteira(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	st, url := abrirPostgres(t)
	ctx := como("sub-cedric")
	if _, err := st.EntrarUsuario(ctx, "sub-cedric", "Cédric"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec(t, db, `INSERT INTO coordenador (nome, registrado_em, registrado_por) VALUES ('novo', '2026-12-01T00:00:00Z', 'sub-cedric');
		INSERT INTO onda (id, coordenador, titulo, autorizacao_ate, ordem, criada_em, dono_id) VALUES (7, 'novo', 'x', 'plano', 'livre', '2026-12-01T00:00:00Z', 'sub-cedric')`)
	antes := retrato(t, url)
	_, err = tentar(st, caminho, destino())
	if e := output.AsError(err); err == nil || e.Code != "importar_conflito" || !strings.Contains(e.Cause, "onda") {
		t.Fatalf("erro = %v", err)
	}
	iguais(t, antes, retrato(t, url))
}

func TestCoordenadorDeOutraPessoaRecusa(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	st, url := abrirPostgres(t)
	ctx := central.ComUsuario(context.Background(), central.Usuario{ID: "sub-outra"})
	if _, err := st.EntrarUsuario(ctx, "sub-outra", "Outra"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarCoord(ctx, central.Registro{Nome: "assistente"}); err != nil {
		t.Fatal(err)
	}
	antes := retrato(t, url)
	if _, err := tentar(st, caminho, destino()); output.AsError(err).Code != "importar_conflito" {
		t.Fatalf("erro = %v", err)
	}
	iguais(t, antes, retrato(t, url))
}

func TestUsuarioEMaquinaDeDestino(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	codigo := func(err error) string {
		if err == nil {
			return ""
		}
		return output.AsError(err).Code
	}
	for _, c := range []struct {
		nome    string
		preparo func(*central.Store)
		destino func(*central.DestinoImportacao)
		codigo  string
		confere func(*testing.T, central.RelatorioImportacao)
	}{
		{nome: "sem usuário", destino: func(d *central.DestinoImportacao) { d.Sub = "" }, codigo: "uso"},
		{nome: "sem máquina", destino: func(d *central.DestinoImportacao) { d.Maquina = "" }, codigo: "uso"},
		{nome: "--usuario desconhecido", destino: func(d *central.DestinoImportacao) { d.Sub, d.Usuario = "", "ninguém" }, codigo: "nao_encontrado"},
		{nome: "--usuario pelo nome de quem já entrou",
			preparo: func(st *central.Store) { _, _ = st.EntrarUsuario(context.Background(), "sub-1", "Cédric") },
			destino: func(d *central.DestinoImportacao) { d.Sub, d.Usuario, d.Nome = "", "Cédric", "" },
			confere: func(t *testing.T, r central.RelatorioImportacao) {
				if r.Usuario.ID != "sub-1" {
					t.Errorf("usuário = %+v", r.Usuario)
				}
			}},
		{nome: "máquina já registrada pelo daemon",
			preparo: func(st *central.Store) { registrarMaquina(t, st, "sub-cedric", chaveMaquina, "cedagente") },
			confere: func(t *testing.T, r central.RelatorioImportacao) {
				if r.Aviso != "" {
					t.Errorf("aviso = %q", r.Aviso)
				}
			}},
		{nome: "máquina com o mesmo nome e outra chave, chave declarada",
			preparo: func(st *central.Store) { registrarMaquina(t, st, "sub-cedric", strings.Repeat("f", 32), "cedagente") },
			destino: func(d *central.DestinoImportacao) { d.ChaveDeclarada = true }, codigo: "importar_maquina"},
		{nome: "máquina com o mesmo nome e outra chave, chave local",
			preparo: func(st *central.Store) { registrarMaquina(t, st, "sub-cedric", strings.Repeat("f", 32), "cedagente") },
			confere: func(t *testing.T, r central.RelatorioImportacao) {
				if r.Aviso == "" {
					t.Error("sem aviso")
				}
			}},
		{nome: "a chave já é de uma máquina com outro nome",
			preparo: func(st *central.Store) { registrarMaquina(t, st, "sub-cedric", chaveMaquina, "outra") }, codigo: "importar_maquina"},
	} {
		t.Run(c.nome, func(t *testing.T) {
			st, _ := abrirPostgres(t)
			if c.preparo != nil {
				c.preparo(st)
			}
			d := destino()
			if c.destino != nil {
				c.destino(&d)
			}
			r, err := tentar(st, caminho, d)
			if codigo(err) != c.codigo {
				t.Fatalf("erro = %v, queria %q", err, c.codigo)
			}
			if c.confere != nil {
				c.confere(t, r)
			}
		})
	}
}

func registrarMaquina(t *testing.T, st *central.Store, sub, chave, host string) {
	t.Helper()
	if _, err := st.EntrarUsuario(context.Background(), sub, "Cédric"); err != nil {
		t.Fatal(err)
	}
	ctx := central.ComMaquina(como(sub), central.MaquinaLocal{Chave: chave, Hostname: host})
	if _, err := st.PulsarMaquina(ctx); err != nil {
		t.Fatal(err)
	}
}

// O que ainda está só no WAL (o daemon antigo morto sem checkpoint) vai junto, e o arquivo de
// origem não é alterado.
func TestLeOWALSemAlterarAOrigem(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	antes, err := os.ReadFile(caminho)
	if err != nil {
		t.Fatal(err)
	}
	if wal, err := os.Stat(caminho + "-wal"); err != nil || wal.Size() == 0 {
		t.Fatalf("o teste precisa de dados no WAL: %v", err)
	}
	st, _ := abrirPostgres(t)
	if r := importarDe(t, st, caminho, destino()); r.Tabelas["onda"].Importadas != 2 {
		t.Errorf("ondas = %+v", r.Tabelas["onda"])
	}
	depois, err := os.ReadFile(caminho)
	if err != nil {
		t.Fatal(err)
	}
	if string(antes) != string(depois) {
		t.Error("o central.db mudou")
	}
}

func TestArquivoQueNaoEhCentralDaVersao13(t *testing.T) {
	dir := t.TempDir()
	velho := filepath.Join(dir, "velho.db")
	db, err := sql.Open("sqlite", velho)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, db, "CREATE TABLE x (y); PRAGMA user_version = 12")
	_ = db.Close()
	texto := filepath.Join(dir, "texto.db")
	if err := os.WriteFile(texto, []byte(strings.Repeat("não é um banco ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	for caminho, codigo := range map[string]string{
		velho:                      "central_db_versao",
		texto:                      "central_db_invalido",
		filepath.Join(dir, "nada"): "nao_encontrado",
		dir:                        "central_db_invalido",
	} {
		_, err := importar.Ler(context.Background(), caminho)
		var e *output.Error
		if !errors.As(err, &e) || e.Code != codigo {
			t.Errorf("%s: %v, queria %s", filepath.Base(caminho), err, codigo)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "nada")); err == nil {
		t.Error("o arquivo ausente foi criado")
	}
}

func TestImportarPreservaExecutorNaPrimeiraRevisao(t *testing.T) {
	caminho, _ := abrirSQLite(t)
	st, _ := abrirPostgres(t)
	importarDe(t, st, caminho, destino())

	ctx := como("sub-cedric")
	// Na fixture SQLite 13, orq/2 está em exec (papel implementacao) com claude-sonnet-5-5 medium.
	snap, err := st.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var u2 *central.US
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			for i := range o.US {
				if o.US[i].Projeto == "orq" && o.US[i].Ref == 2 {
					u2 = &o.US[i]
				}
			}
		}
	}
	if u2 == nil {
		t.Fatal("orq/2 não encontrada no snapshot após importação")
	}
	if u2.ModeloExecutor == nil || *u2.ModeloExecutor != "claude-sonnet-5-5" || u2.EsforcoExecutor == nil || *u2.EsforcoExecutor != "medium" {
		t.Fatalf("após importação, executor = %v / %v", u2.ModeloExecutor, u2.EsforcoExecutor)
	}

	mRev := "gpt-5.5"
	atualizada, alterada, err := st.AtualizarStatus(ctx, nil, refs.US{Projeto: "orq", Ref: 2}, central.MudancaStatus{Status: "rev", Modelo: &mRev})
	if err != nil || !alterada {
		t.Fatalf("rev após importação = %v, %v", alterada, err)
	}
	if atualizada.ModeloExecutor == nil || *atualizada.ModeloExecutor != "claude-sonnet-5-5" || atualizada.EsforcoExecutor == nil || *atualizada.EsforcoExecutor != "medium" {
		t.Fatalf("executor perdido na primeira revisão: %+v", atualizada)
	}
	if atualizada.ModeloRevisor == nil || *atualizada.ModeloRevisor != mRev || atualizada.EsforcoRevisor != nil {
		t.Fatalf("revisor incorreto: %+v", atualizada)
	}
}
