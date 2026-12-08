package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
	"github.com/jackc/pgx/v5/pgconn"
)

// Importação do central.db (US #125). Quem lê o SQLite é o pacote importar; este arquivo é o
// único que sabe gravar na Central o que ele leu.
//
// Cada linha de estado importada fica anotada em importacao, pela máquina de destino e pela
// identidade dela na origem. Rodar de novo pula as anotadas: não duplica, não sobrescreve o que o
// servidor mudou e não traz de volta o que ele removeu. Linha ainda não anotada que bate em dado
// do servidor desfaz a importação inteira (importar_conflito).

// TabelaImportada é uma tabela do central.db e as colunas que a importação lê dela. Os nomes são
// os mesmos nas duas pontas.
type TabelaImportada struct {
	Nome    string
	Colunas []string
}

// LinhaImportada é uma linha da origem, por coluna.
type LinhaImportada map[string]any

// DadosImportacao são as linhas lidas do central.db, por tabela.
type DadosImportacao map[string][]LinhaImportada

type regraImportacao struct {
	tabela  string
	colunas string
	// booleanas são as colunas que a origem guarda como 0 ou 1.
	booleanas string
	// chave monta a identidade da linha na origem, anotada em importacao; vazia no que é cache, que
	// entra só onde falta e não é anotado.
	chave []string
	// rotulo são as colunas que nomeiam a linha num erro (nunca o hash de um link).
	rotulo []string
}

// regrasImportacao na ordem em que as chaves estrangeiras deixam gravar. Fora daqui, de
// propósito: banco_meta, a sessão do Herdr em cache e as suspensões, que o daemon refaz.
var regrasImportacao = []regraImportacao{
	{tabela: "coordenador", colunas: "nome pane_id workspace_id projeto_padrao registrado_em", chave: []string{"nome"}, rotulo: []string{"nome"}},
	{tabela: "onda", colunas: "id coordenador titulo nome autorizacao_ate ordem criada_em encerrada_em", chave: []string{"id", "criada_em"}, rotulo: []string{"id"}},
	{tabela: "us", colunas: "projeto ref onda_id posicao status pane_id papel rodada modelo esforco espera_motivo proxima_pendencia atualizado_em", chave: []string{"projeto", "ref"}, rotulo: []string{"projeto", "ref"}},
	{tabela: "dependencia", colunas: "projeto ref dep_projeto dep_ref", chave: []string{"projeto", "ref", "dep_projeto", "dep_ref"}, rotulo: []string{"projeto", "ref", "dep_projeto", "dep_ref"}},
	{tabela: "mr", colunas: "id projeto ref url projeto_path iid iac estado precondicao adicionada_em", booleanas: "iac", chave: []string{"projeto", "ref", "url"}, rotulo: []string{"id", "url"}},
	{tabela: "pendencia", colunas: "id projeto ref numero tipo texto pane_origem aberta resposta aberta_em resolvida_em detalhe opcoes slug arquivo arquivo_hash arquivo_alterado autor resposta_opcao respondida_em respondida_por avisada_em abertura_avisada_em aviso_falhou_em resposta_versao sha_validacao", booleanas: "aberta", chave: []string{"projeto", "ref", "numero"}, rotulo: []string{"projeto", "ref", "numero"}},
	// O id do evento não é preservado: o servidor já pode ter diário próprio (o login).
	{tabela: "evento", colunas: "id ts coordenador onda_id projeto ref tipo detalhe", chave: []string{"id", "ts", "tipo"}, rotulo: []string{"id"}},
	{tabela: "mensagem", colunas: "id onda_id texto enviada_por enviada_em avisada_em aviso_falhou_em resposta respondida_por respondida_em", chave: []string{"id", "enviada_em"}, rotulo: []string{"id"}},
	{tabela: "projeto_tom", colunas: "projeto indice"},
	{tabela: "spec", colunas: "projeto ref caminho mr_url registrada_em atualizada_em versao", chave: []string{"projeto", "ref"}, rotulo: []string{"projeto", "ref"}},
	{tabela: "spec_versao", colunas: "projeto ref sha lida_em caminho mr_url"},
	{tabela: "spec_arquivo", colunas: "projeto ref sha caminho papel ordem conteudo tamanho grande_demais", booleanas: "grande_demais"},
	{tabela: "spec_leitura", colunas: "projeto ref sha consultado_em erro_codigo erro_mensagem erro_em"},
	{tabela: "spec_conferencia", colunas: "projeto ref valor valor_em consultado_em erro_codigo erro_mensagem erro_em"},
	{tabela: "spec_link", colunas: "id projeto ref hash rotulo criado_em expira_em revogado_em ultimo_acesso acessos", chave: []string{"hash"}, rotulo: []string{"id"}},
	{tabela: "cache", colunas: "fonte chave valor valor_em consultado_em erro_codigo erro_mensagem erro_em"},
	// Os tokens que o orq publicou no Herdr da máquina: sem eles o daemon novo não os limparia.
	{tabela: "token_publicado", colunas: "alvo alvo_id nome valor publicado_em", chave: []string{"alvo", "alvo_id", "nome"}, rotulo: []string{"alvo", "alvo_id", "nome"}},
}

// idsPreservados são as tabelas cujo id a pessoa usa (orq onda encerrar 7, orq msg responder 2) e
// que por isso entram com o id da origem.
var idsPreservados = []string{"onda", "mr", "pendencia", "mensagem", "spec_link"}

// TabelasImportacao são as tabelas que a importação lê do central.db.
func TabelasImportacao() []TabelaImportada {
	out := make([]TabelaImportada, len(regrasImportacao))
	for i, r := range regrasImportacao {
		out[i] = TabelaImportada{Nome: r.tabela, Colunas: strings.Fields(r.colunas)}
	}
	return out
}

// DestinoImportacao diz a quem e a que máquina vai o que se importa.
type DestinoImportacao struct {
	// Sub é o identificador do usuário no Keycloak; o usuário é criado se ainda não entrou. Usuario
	// escolhe um que já entrou, pelo identificador ou pelo nome. Um dos dois.
	Sub, Usuario string
	// Nome é o nome legível do usuário que o Sub cria.
	Nome string
	// Maquina é o nome da máquina; Chave e Hostname, a identidade com que o daemon dela se
	// apresenta (o maquina.id). ChaveDeclarada: a chave veio de --maquina-id, e não do diretório
	// de estado de quem roda a importação.
	Maquina, Chave, Hostname string
	ChaveDeclarada           bool
}

// ContagemImportacao conta as linhas de uma tabela nesta rodada.
type ContagemImportacao struct {
	Importadas   int `json:"importadas"`
	JaImportadas int `json:"ja_importadas"`
}

// RelatorioImportacao é o resultado de uma rodada.
type RelatorioImportacao struct {
	Usuario Usuario                       `json:"usuario"`
	Maquina MaquinaImportacao             `json:"maquina"`
	Tabelas map[string]ContagemImportacao `json:"tabelas"`
	Aviso   string                        `json:"aviso,omitempty"`
}

// MaquinaImportacao é a máquina de destino.
type MaquinaImportacao struct {
	ID     int64  `json:"id"`
	Nome   string `json:"nome"`
	Criada bool   `json:"criada"`
}

// Total são as linhas gravadas nesta rodada.
func (r RelatorioImportacao) Total() int {
	n := 0
	for _, c := range r.Tabelas {
		n += c.Importadas
	}
	return n
}

func conflitoImportacao(cause string) error {
	return conflito("importar_conflito", cause, "importe num banco em que ninguém criou ondas, US ou coordenadores por outro caminho (o login na web e o registro da máquina não atrapalham); nada foi gravado")
}

type importador struct {
	s        *Store
	tx       *tx
	usuario  Usuario
	maquina  int64
	anotadas map[string]bool
	// specs são as US cuja spec entrou nesta rodada: o cache dela vai junto.
	specs map[string]bool
	// semID são as MRs novas cujo id da origem já é de outra no destino; entram no fim.
	semID []LinhaImportada
	rel   *RelatorioImportacao
}

// Importar grava o que foi lido de um central.db, atribuído ao usuário e à máquina do destino,
// numa transação só. Rodar de novo é inofensivo. Só o orq servidor importar a chama: não passa
// pela API.
func (s *Store) Importar(ctx context.Context, dados DadosImportacao, d DestinoImportacao) (RelatorioImportacao, error) {
	d.Sub, d.Usuario, d.Maquina = strings.TrimSpace(d.Sub), strings.TrimSpace(d.Usuario), strings.TrimSpace(d.Maquina)
	if (d.Sub == "") == (d.Usuario == "") {
		return RelatorioImportacao{}, uso("diga o dono do que se importa com --sub ou com --usuario (um dos dois)", "")
	}
	if !nomeMaquinaValido(d.Maquina) {
		return RelatorioImportacao{}, uso(fmt.Sprintf("--maquina precisa de 1 a %d bytes, numa linha só", limiteMaquina), "")
	}
	if !chaveMaquinaValida(d.Chave) {
		return RelatorioImportacao{}, uso("chave de máquina inválida", "")
	}
	var rel RelatorioImportacao
	err := s.escrever(ctx, func(tx *tx) error {
		rel = RelatorioImportacao{Tabelas: map[string]ContagemImportacao{}}
		im := &importador{s: s, tx: tx, rel: &rel, anotadas: map[string]bool{}, specs: map[string]bool{}}
		criouUsuario, err := im.donoImportacao(ctx, d)
		if err != nil {
			return err
		}
		if err := im.maquinaImportacao(ctx, d); err != nil {
			return err
		}
		if err := im.carregarAnotadas(ctx); err != nil {
			return err
		}
		for _, r := range regrasImportacao {
			c := ContagemImportacao{}
			for _, l := range dados[r.tabela] {
				nova, ja, err := im.linha(ctx, r, l)
				if err != nil {
					return err
				}
				if nova {
					c.Importadas++
				}
				if ja {
					c.JaImportadas++
				}
			}
			rel.Tabelas[r.tabela] = c
		}
		if err := im.avancarIdentidades(ctx); err != nil {
			return err
		}
		if err := im.inserirSemID(ctx); err != nil {
			return err
		}
		if rel.Total() == 0 && !rel.Maquina.Criada && !criouUsuario {
			return nil
		}
		contagem := map[string]int{}
		for t, c := range rel.Tabelas {
			if c.Importadas > 0 {
				contagem[t] = c.Importadas
			}
		}
		return s.registrar(ctx, tx, evento{tipo: "central.importar", detalhe: map[string]any{"usuario": rel.Usuario.ID, "maquina": rel.Maquina.Nome, "importadas": contagem}})
	})
	if err != nil {
		return RelatorioImportacao{}, err
	}
	return rel, nil
}

// donoImportacao acha ou cria o usuário de destino.
func (im *importador) donoImportacao(ctx context.Context, d DestinoImportacao) (bool, error) {
	if d.Usuario != "" {
		rows, err := im.tx.QueryContext(ctx, `SELECT id, nome FROM usuario WHERE id = ? OR nome = ? ORDER BY (id = ?) DESC, id`, d.Usuario, d.Usuario, d.Usuario)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		var achados []Usuario
		for rows.Next() {
			var u Usuario
			if err := rows.Scan(&u.ID, &u.Nome); err != nil {
				return false, err
			}
			achados = append(achados, u)
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
		switch {
		case len(achados) == 0:
			return false, naoEncontrado(fmt.Sprintf("nenhum usuário %q entrou nesta Central", d.Usuario), "entre uma vez pela web e repita, ou passe --sub <identificador no Keycloak> --nome <nome>")
		case len(achados) > 1 && achados[0].ID != d.Usuario:
			return false, uso(fmt.Sprintf("há mais de um usuário chamado %q", d.Usuario), "passe --sub com o identificador no Keycloak")
		}
		im.usuario, im.rel.Usuario = achados[0], achados[0]
		return false, nil
	}
	if err := idUsuarioValido(d.Sub); err != nil {
		return false, err
	}
	u := Usuario{ID: d.Sub, Nome: nomeSaneado(d.Nome, d.Sub)}
	var nome string
	err := im.tx.QueryRowContext(ctx, `SELECT nome FROM usuario WHERE id = ?`, u.ID).Scan(&nome)
	if err == nil {
		u.Nome = nome
		im.usuario, im.rel.Usuario = u, u
		return false, nil
	}
	if !semLinha(err) {
		return false, err
	}
	if _, err := im.tx.ExecContext(ctx, `INSERT INTO usuario (id, nome, criado_em) VALUES (?, ?, ?)`, u.ID, u.Nome, im.s.agora()); err != nil {
		return false, err
	}
	im.usuario, im.rel.Usuario = u, u
	return true, im.s.registrar(ctx, im.tx, evento{tipo: "usuario.registrar", detalhe: map[string]any{"usuario": u.ID, "nome": u.Nome}})
}

// maquinaImportacao acha a máquina pelo nome ou a registra com a chave do destino. A máquina
// criada aqui fica offline até o daemon dela, com a mesma chave, dar sinal.
func (im *importador) maquinaImportacao(ctx context.Context, d DestinoImportacao) error {
	recusa := func(cause, recovery string) error {
		return &output.Error{Code: "importar_maquina", Cause: cause, Recovery: recovery, Exit: output.ExitConflict}
	}
	var id int64
	var chave string
	err := im.tx.QueryRowContext(ctx, `SELECT id, chave FROM maquina WHERE usuario_id = ? AND nome = ?`, im.usuario.ID, d.Maquina).Scan(&id, &chave)
	if err == nil {
		if chave != d.Chave {
			if d.ChaveDeclarada {
				return recusa("a máquina "+d.Maquina+" já está registrada com outra chave que a de --maquina-id", "confira o maquina.id do diretório de estado dela, ou importe sem --maquina-id")
			}
			im.rel.Aviso = "a máquina " + d.Maquina + " já está registrada com outra chave que a do maquina.id deste diretório de estado: confira se o daemon dela é mesmo o daquela máquina"
		}
		im.maquina, im.rel.Maquina = id, MaquinaImportacao{ID: id, Nome: d.Maquina}
		return nil
	}
	if !semLinha(err) {
		return err
	}
	var outro string
	err = im.tx.QueryRowContext(ctx, `SELECT nome FROM maquina WHERE usuario_id = ? AND chave = ?`, im.usuario.ID, d.Chave).Scan(&outro)
	if err == nil {
		return recusa(fmt.Sprintf("esta máquina já está registrada como %q, e não %q", outro, d.Maquina), "renomeie-a com orq maquina renomear "+d.Maquina+" (nela), ou passe --maquina "+outro)
	}
	if !semLinha(err) {
		return err
	}
	if err := im.tx.QueryRowContext(ctx, `INSERT INTO maquina (usuario_id, chave, nome, hostname, criada_em) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		im.usuario.ID, d.Chave, d.Maquina, nomeDeMaquina(d.Hostname), im.s.agora()).Scan(&id); err != nil {
		return err
	}
	im.maquina, im.rel.Maquina = id, MaquinaImportacao{ID: id, Nome: d.Maquina, Criada: true}
	return im.s.registrar(ctx, im.tx, evento{tipo: "maquina.registrar", detalhe: map[string]any{"id": id, "usuario": im.usuario.ID, "maquina": d.Maquina}})
}

func (im *importador) carregarAnotadas(ctx context.Context) error {
	rows, err := im.tx.QueryContext(ctx, `SELECT tabela, chave FROM importacao WHERE maquina_id = ?`, im.maquina)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return err
		}
		im.anotadas[t+"\x00"+c] = true
	}
	return rows.Err()
}

func campos(l LinhaImportada, colunas []string) []string {
	out := make([]string, len(colunas))
	for i, c := range colunas {
		out[i] = fmt.Sprint(l[c])
	}
	return out
}

// valorImportado adapta o que o SQLite devolve ao que o Postgres aceita.
func valorImportado(r regraImportacao, coluna string, v any) any {
	if b, ok := v.([]byte); ok {
		v = string(b)
	}
	if s, ok := v.(string); ok {
		if r.tabela == "evento" && coluna == "detalhe" {
			s = semNULNoJSON(s)
		}
		return textoGuardavel(s)
	}
	if n, ok := v.(int64); ok && contem(strings.Fields(r.booleanas), coluna) {
		return n != 0
	}
	return v
}

// semNULNoJSON troca o NUL escapado nos textos do JSON, que o jsonb recusa nas consultas do
// diário.
func semNULNoJSON(s string) string {
	if !strings.Contains(s, `\u0000`) {
		return s
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	var limpar func(any) any
	limpar = func(v any) any {
		switch x := v.(type) {
		case string:
			return textoGuardavel(x)
		case []any:
			for i := range x {
				x[i] = limpar(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = limpar(x[k])
			}
		}
		return v
	}
	b, err := json.Marshal(limpar(v))
	if err != nil || !utf8.Valid(b) {
		return s
	}
	return string(b)
}

// inserir grava a linha com as colunas a mais do destino; sufixo é o ON CONFLICT, se houver.
// Devolve se gravou.
func (im *importador) inserir(ctx context.Context, r regraImportacao, l LinhaImportada, extra map[string]any, sufixo string) (bool, error) {
	var colunas []string
	var valores []any
	for _, c := range strings.Fields(r.colunas) {
		if r.tabela == "evento" && c == "id" {
			continue
		}
		v := valorImportado(r, c, l[c])
		if x, ok := extra[c]; ok {
			v = x
			delete(extra, c)
		}
		colunas, valores = append(colunas, c), append(valores, v)
	}
	resto := make([]string, 0, len(extra))
	for c := range extra {
		resto = append(resto, c)
	}
	sort.Strings(resto)
	for _, c := range resto {
		colunas, valores = append(colunas, c), append(valores, extra[c])
	}
	q := "INSERT INTO " + r.tabela + " (" + strings.Join(colunas, ", ") + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?, ", len(colunas)), ", ") + ") " + sufixo
	res, err := im.tx.ExecContext(ctx, q, valores...)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return false, conflitoImportacao("o destino já tem em " + r.tabela + " o registro " + strings.Join(campos(l, r.rotulo), " ") + ", que não veio desta importação")
		}
		return false, fmt.Errorf("importar %s %s: %w", r.tabela, strings.Join(campos(l, r.rotulo), " "), err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// linha importa uma linha: nova se gravou, ja se uma rodada anterior (ou o próprio destino, no
// coordenador) já a tinha.
func (im *importador) linha(ctx context.Context, r regraImportacao, l LinhaImportada) (nova, ja bool, err error) {
	var chave string
	if len(r.chave) > 0 {
		b, err := json.Marshal(campos(l, r.chave))
		if err != nil {
			return false, false, err
		}
		chave = string(b)
		if im.anotadas[r.tabela+"\x00"+chave] {
			if r.tabela == "us" {
				return false, true, im.avancarContador(ctx, l)
			}
			return false, true, nil
		}
	}
	us := fmt.Sprint(l["projeto"]) + "/" + fmt.Sprint(l["ref"])
	switch r.tabela {
	case "coordenador":
		if nova, err = im.coordenador(ctx, r, l); err != nil {
			return false, false, err
		}
		ja = !nova
	case "onda":
		nova, err = im.inserir(ctx, r, l, map[string]any{"dono_id": im.usuario.ID, "maquina_id": im.maquina}, "")
	case "us":
		nova, err = im.inserir(ctx, r, l, modelosPorPapelImportacao(l), "")
	case "token_publicado":
		nova, err = im.inserir(ctx, r, l, map[string]any{"maquina_id": im.maquina}, "ON CONFLICT DO NOTHING")
	case "mr":
		ocupado, err := im.idDeOutraMR(ctx, r, l)
		if err != nil {
			return false, false, err
		}
		if ocupado {
			im.semID = append(im.semID, l)
			return false, false, nil
		}
		nova, err = im.inserir(ctx, r, l, nil, "")
		if err != nil {
			return false, false, err
		}
	case "projeto_tom":
		nova, err = im.tom(ctx, l)
	case "cache":
		if l["fonte"] == FonteHerdr {
			return false, false, nil
		}
		nova, err = im.inserir(ctx, r, l, nil, "ON CONFLICT DO NOTHING")
	case "spec_versao", "spec_arquivo", "spec_leitura", "spec_conferencia":
		if !im.specs[us] {
			return false, false, nil
		}
		nova, err = im.inserir(ctx, r, l, nil, "ON CONFLICT DO NOTHING")
	default:
		nova, err = im.inserir(ctx, r, l, nil, "")
		if r.tabela == "spec" && nova {
			im.specs[us] = true
		}
	}
	if err != nil || chave == "" {
		return nova, ja, err
	}
	return nova, ja, im.anotar(ctx, r.tabela, chave)
}

func (im *importador) anotar(ctx context.Context, tabela, chave string) error {
	_, err := im.tx.ExecContext(ctx, `INSERT INTO importacao (maquina_id, tabela, chave, importada_em) VALUES (?, ?, ?, ?)`, im.maquina, tabela, chave, im.s.agora())
	return err
}

// idDeOutraMR diz se o id que a MR tem na origem já é de outra no destino. O SQLite reusa o id da
// última MR removida (orq mr rm seguido de orq mr add), e a repetição traz a URL nova com o id da
// antiga.
func (im *importador) idDeOutraMR(ctx context.Context, r regraImportacao, l LinhaImportada) (bool, error) {
	var ocupado bool
	err := im.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mr WHERE id = ? AND NOT (projeto = ? AND ref = ? AND url = ?))`,
		l["id"], valorImportado(r, "projeto", l["projeto"]), l["ref"], valorImportado(r, "url", l["url"])).Scan(&ocupado)
	return ocupado, err
}

// inserirSemID grava as MRs de id ocupado com o próximo id da sequência. Vem depois de ela passar
// à frente dos ids preservados, para não tomar o de outra MR desta rodada.
func (im *importador) inserirSemID(ctx context.Context) error {
	for _, r := range regrasImportacao {
		if r.tabela != "mr" {
			continue
		}
		semID := r
		semID.colunas = strings.TrimPrefix(r.colunas, "id ")
		for _, l := range im.semID {
			if _, err := im.inserir(ctx, semID, l, nil, ""); err != nil {
				return err
			}
			chave, err := json.Marshal(campos(l, r.chave))
			if err != nil {
				return err
			}
			if err := im.anotar(ctx, r.tabela, string(chave)); err != nil {
				return err
			}
			c := im.rel.Tabelas[r.tabela]
			c.Importadas++
			im.rel.Tabelas[r.tabela] = c
		}
	}
	return nil
}

// coordenador cria o coordenador com o pane na máquina de destino. O que a mesma pessoa já
// registrou no servidor vale mais que o antigo; o de outra pessoa é conflito.
func (im *importador) coordenador(ctx context.Context, r regraImportacao, l LinhaImportada) (bool, error) {
	nome := fmt.Sprint(valorImportado(r, "nome", l["nome"]))
	var registrante *string
	err := im.tx.QueryRowContext(ctx, `SELECT registrado_por FROM coordenador WHERE nome = ?`, nome).Scan(&registrante)
	if err != nil && !semLinha(err) {
		return false, err
	}
	existe := err == nil
	if err := coordenadorLivre(ComUsuario(ctx, im.usuario), im.tx, nome); err != nil || existe && registrante != nil && *registrante != im.usuario.ID {
		if err != nil && output.AsError(err).Code != codigoCoordenadorAlheio {
			return false, err
		}
		return false, conflitoImportacao("o coordenador " + nome + " já é de outra pessoa no destino")
	}
	if existe {
		return false, nil
	}
	pane, workspace := valorImportado(r, "pane_id", l["pane_id"]), valorImportado(r, "workspace_id", l["workspace_id"])
	if pane != nil {
		var ocupado bool
		if err := im.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM coordenador WHERE pane_id = ? AND COALESCE(maquina_id, 0) = ?)
			OR EXISTS (SELECT 1 FROM coordenador_maquina WHERE pane_id = ? AND maquina_id = ?)`, pane, im.maquina, pane, im.maquina).Scan(&ocupado); err != nil {
			return false, err
		}
		if ocupado {
			pane = nil
		}
	}
	if _, err := im.inserir(ctx, r, l, map[string]any{"pane_id": pane, "registrado_por": im.usuario.ID, "maquina_id": im.maquina}, ""); err != nil {
		return false, err
	}
	_, err = im.tx.ExecContext(ctx, `INSERT INTO coordenador_maquina (coordenador, maquina_id, pane_id, workspace_id) VALUES (?, ?, ?, ?)`, nome, im.maquina, pane, workspace)
	return true, err
}

// tom mantém o índice (a cor) do projeto, salvo se o destino já o deu a outro.
func (im *importador) tom(ctx context.Context, l LinhaImportada) (bool, error) {
	res, err := im.tx.ExecContext(ctx, `INSERT INTO projeto_tom (projeto, indice)
		SELECT ?::text, CASE WHEN EXISTS (SELECT 1 FROM projeto_tom WHERE indice = ?::bigint)
		  THEN (SELECT MAX(indice) + 1 FROM projeto_tom) ELSE ?::bigint END
		ON CONFLICT (projeto) DO NOTHING`, l["projeto"], l["indice"], l["indice"])
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// avancarContador leva à US já importada o contador de pendências da origem, quando ele está à
// frente: uma pendência que a origem ganhou entra nesta rodada com o número dela, que o servidor não
// pode dar de novo.
func (im *importador) avancarContador(ctx context.Context, l LinhaImportada) error {
	_, err := im.tx.ExecContext(ctx, `UPDATE us SET proxima_pendencia = ?::bigint WHERE projeto = ? AND ref = ? AND proxima_pendencia < ?::bigint`,
		l["proxima_pendencia"], l["projeto"], l["ref"], l["proxima_pendencia"])
	return err
}

// avancarIdentidades põe as sequências à frente dos ids importados.
func (im *importador) avancarIdentidades(ctx context.Context) error {
	for _, t := range idsPreservados {
		if im.rel.Tabelas[t].Importadas == 0 {
			continue
		}
		seq := "pg_get_serial_sequence('" + t + "', 'id')"
		if _, err := im.tx.ExecContext(ctx, "SELECT setval("+seq+", GREATEST((SELECT MAX(id) FROM "+t+"), nextval("+seq+")))"); err != nil {
			return err
		}
	}
	return nil
}

// modelosPorPapelImportacao preenche modelo_executor/esforco_executor ou
// modelo_revisor/esforco_revisor a partir do par legado (modelo, esforco) da US importada do
// SQLite, espelhando o preenchimento retroativo da migration 0019.
func modelosPorPapelImportacao(l LinhaImportada) map[string]any {
	r := regraImportacao{tabela: "us"}
	modelo := valorImportado(r, "modelo", l["modelo"])
	sModelo, ok := modelo.(string)
	if !ok || sModelo == "" {
		return nil
	}
	esforco := valorImportado(r, "esforco", l["esforco"])
	papel, _ := valorImportado(r, "papel", l["papel"]).(string)
	status, _ := valorImportado(r, "status", l["status"]).(string)
	switch {
	case papel == "revisao" || (papel == "" && status == "rev"):
		return map[string]any{"modelo_revisor": modelo, "esforco_revisor": esforco}
	case papel == "implementacao" || (papel == "" && (status == "exec" || status == "done")):
		return map[string]any{"modelo_executor": modelo, "esforco_executor": esforco}
	default:
		return nil
	}
}
