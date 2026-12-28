package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// Tipos de pendência.
var TiposPendencia = []string{"duvida", "autorizacao", "decisao", "validacao"}

// Pendencia é uma dúvida, autorização ou decisão que espera resposta. O número é sequencial
// por US e nunca é reaproveitado; o id exibido é TG-312#P2.
type Pendencia struct {
	ID          string  `json:"id"`
	US          string  `json:"us"` // projeto/ref
	Numero      int     `json:"numero"`
	Tipo        string  `json:"tipo"`
	Texto       string  `json:"texto"`
	PaneOrigem  *string `json:"pane_origem"`
	Aberta      bool    `json:"aberta"`
	Resposta    *string `json:"resposta"`
	AbertaEm    string  `json:"aberta_em"`
	ResolvidaEm *string `json:"resolvida_em"`
	OndaID      int64   `json:"onda_id"`
	Coordenador string  `json:"coordenador"`

	// Chave é projeto/ref#P<n>, o que orq pend ver aceita sem ambiguidade.
	Chave string `json:"chave"`
	// Estado deriva das colunas: aberta, respondida (aberta com resposta da pessoa) ou resolvida.
	Estado string `json:"estado"`
	// TemDetalhe é falso nas pendências antigas, que têm só o título.
	TemDetalhe bool `json:"tem_detalhe"`
	// Detalhe é o markdown inteiro; só orq pend ver e a página da pendência o carregam.
	Detalhe       *string `json:"detalhe,omitempty"`
	Opcoes        []Opcao `json:"opcoes"`
	Slug          *string `json:"slug"`
	Arquivo       *string `json:"arquivo"`
	Autor         *string `json:"autor"`
	RespostaOpcao *int    `json:"resposta_opcao"`
	RespondidaEm  *string `json:"respondida_em"`
	RespondidaPor *string `json:"respondida_por"`
	// RespondidaPorNome é o nome legível quando respondida_por é um usuário.
	RespondidaPorNome *string `json:"respondida_por_nome"`
	AvisadaEm         *string `json:"avisada_em"`
	// RespostaVersao sobe a cada troca de resposta; o aviso confirma a versão que entregou.
	RespostaVersao int `json:"resposta_versao"`
	// ArquivoAlterado: o arquivo mudou depois do registro; a pendência não muda com ele.
	ArquivoAlterado bool `json:"arquivo_alterado"`
	// SHAValidacao é a cabeça da MR da spec que o orq gravou ao abrir uma pendência de validação.
	SHAValidacao *string `json:"sha_validacao,omitempty"`
	// SemCoordenador: respondida e o aviso ao coordenador falhou porque ele não existe mais.
	SemCoordenador bool `json:"sem_coordenador"`
	// EhLote indica pendência consolidada com respostas por item (US #158).
	EhLote                  bool            `json:"eh_lote,omitempty"`
	Lote                    *LotePendencia  `json:"lote,omitempty"`
	Itens                   []ItemPendencia `json:"itens,omitempty"`
	EncerramentoAdminMotivo *string         `json:"encerramento_admin_motivo,omitempty"`
}

// RefUS é a US da pendência, com o projeto.
func (p Pendencia) RefUS() refs.US {
	projeto, n, _ := strings.Cut(p.US, "/")
	ref, _ := strconv.Atoi(n)
	return refs.US{Projeto: projeto, Ref: ref}
}

// Opcao é uma resposta possível de uma pendência.
type Opcao struct {
	ID          int    `json:"id"`
	Titulo      string `json:"titulo"`
	Descricao   string `json:"descricao"`
	Recomendada bool   `json:"recomendada"`
	Acao        string `json:"acao,omitempty"`
}

// Estados de uma pendência, derivados de aberta e respondida_em.
const (
	EstadoAberta     = "aberta"
	EstadoRespondida = "respondida"
	EstadoResolvida  = "resolvida"
)

// normalizarMotivoPendencia normaliza o título/motivo para deduplicar pendências abertas
// idênticas na mesma US sem diferenciar caixa ou espaços repetidos.
func normalizarMotivoPendencia(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

// codigosEscaladaDoTexto extrai os códigos únicos de escalada (em minúsculas) citados no texto.
func codigosEscaladaDoTexto(partes ...string) map[string]bool {
	out := map[string]bool{}
	for _, p := range partes {
		if p == "" {
			continue
		}
		for _, c := range reCodigoEscalada.FindAllString(strings.ToLower(p), -1) {
			out[c] = true
		}
	}
	return out
}

func mesmosCodigosEscalada(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// pendenciaAbertaIdenticaTx procura uma pendência ainda aberta e sem resposta humana na mesma US
// com o mesmo tipo e o mesmo título/motivo normalizado (para tipo validacao, exige também o mesmo
// SHA). Não deduplica pendências já respondidas nem pendências vinculadas ou referentes a
// escaladas/episódios distintos.
func pendenciaAbertaIdenticaTx(ctx context.Context, q querier, projeto string, ref int, tipo, texto, detalhe, sha string) (int, bool, error) {
	chave := normalizarMotivoPendencia(texto)
	if chave == "" {
		return 0, false, nil
	}
	escsNovo := codigosEscaladaDoTexto(texto, detalhe)
	rows, err := q.QueryContext(ctx, `SELECT p.numero, p.texto, COALESCE(p.detalhe, ''), COALESCE(p.slug, ''), COALESCE(p.sha_validacao, ''),
		EXISTS (SELECT 1 FROM revisao_classe_decisao d WHERE d.projeto = p.projeto AND d.ref = p.ref AND d.pendencia_numero = p.numero)
		FROM pendencia p
		WHERE p.projeto = ? AND p.ref = ? AND p.aberta = TRUE AND p.respondida_em IS NULL AND p.tipo = ? AND NOT p.eh_lote
		ORDER BY p.numero ASC`, projeto, ref, tipo)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var num int
		var txt, detEx, slugEx, shaEx string
		var vinculadaEscalada bool
		if err := rows.Scan(&num, &txt, &detEx, &slugEx, &shaEx, &vinculadaEscalada); err != nil {
			return 0, false, err
		}
		if normalizarMotivoPendencia(txt) != chave {
			continue
		}
		if tipo == "validacao" && shaEx != sha {
			continue
		}
		escsEx := codigosEscaladaDoTexto(txt, detEx, slugEx)
		if len(escsNovo) > 0 || len(escsEx) > 0 || vinculadaEscalada {
			if len(escsNovo) == 0 || !mesmosCodigosEscalada(escsNovo, escsEx) {
				continue
			}
		}
		return num, true, nil
	}
	return 0, false, rows.Err()
}

// AbrirPendencia grava a pendência com o próximo número da US. Se já existir uma pendência
// aberta (ainda sem resposta) idêntica para a mesma US, tipo e motivo, devolve a existente de forma idempotente.
func (s *Store) AbrirPendencia(ctx context.Context, coord *Coordenador, ref refs.US, tipo, texto, pane string) (Pendencia, error) {
	if !contem(TiposPendencia, tipo) {
		return Pendencia{}, uso(fmt.Sprintf("tipo %q inválido", tipo), "use "+strings.Join(TiposPendencia, ", "))
	}
	if tipo == "validacao" {
		return Pendencia{}, uso("a validação tem título e SHA do orq", "abra com orq pend add <ref> --tipo validacao (a CLI lê o SHA na forja)")
	}
	if strings.TrimSpace(texto) == "" {
		return Pendencia{}, uso("pendência sem texto", `passe o texto entre aspas: orq pend add TG-312 --tipo duvida "…"`)
	}
	if temControle(pane) {
		return Pendencia{}, uso("pane com caractere de controle", "")
	}
	var alvo usAlvo
	var numero int
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if alvo, err = operarUS(ctx, tx, ref, coord); err != nil {
			return err
		}
		if exNum, ok, err := pendenciaAbertaIdenticaTx(ctx, tx, alvo.Projeto, alvo.Ref, tipo, texto, "", ""); err != nil {
			return err
		} else if ok {
			numero = exNum
			return nil
		}
		if err := tx.QueryRowContext(ctx, `UPDATE us SET proxima_pendencia = proxima_pendencia + 1 WHERE projeto = ? AND ref = ? RETURNING proxima_pendencia - 1`, alvo.Projeto, alvo.Ref).Scan(&numero); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pendencia (projeto, ref, numero, tipo, texto, pane_origem, aberta, aberta_em) VALUES (?, ?, ?, ?, ?, ?, TRUE, ?)`,
			alvo.Projeto, alvo.Ref, numero, tipo, texto, nulo(pane), s.agora()); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.add",
			detalhe: map[string]any{"id": refs.PendID(alvo.Ref, numero), "tipo": tipo, "texto": texto, "pane_origem": nulo(pane)}})
	})
	if err != nil {
		return Pendencia{}, err
	}
	return s.verPendencia(ctx, alvo.US, numero)
}

// ResolverPendencia fecha a pendência. Sem resposta, vale a que a pessoa registrou (a web ou
// orq pend responder): o texto dela ou, se escolheu só uma opção, "opção N (título)".
func (s *Store) ResolverPendencia(ctx context.Context, coord *Coordenador, p refs.Pend, resposta string) (Pendencia, error) {
	var alvo usAlvo
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if alvo, err = operarUS(ctx, tx, p.US, coord); err != nil {
			return err
		}
		id := refs.PendID(alvo.Ref, p.Numero)
		var aberta, ehLote bool
		var resolvida, atual, opcoesJSON *string
		var opcao *int
		var lotePRURL sql.NullString
		var loteCiclo, loteRodada sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT aberta, eh_lote, resolvida_em, resposta, resposta_opcao, opcoes, lote_pr_url, lote_ciclo, lote_rodada FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`, alvo.Projeto, alvo.Ref, p.Numero).
			Scan(&aberta, &ehLote, &resolvida, &atual, &opcao, &opcoesJSON, &lotePRURL, &loteCiclo, &loteRodada)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("%s não existe em %s", id, alvo.Chave()), "veja as pendências com orq pend list")
		}
		if err != nil {
			return err
		}
		if !aberta {
			quando := ""
			if resolvida != nil {
				quando = " em " + *resolvida
			}
			return conflito("pendencia_resolvida", id+" já foi resolvida"+quando, "")
		}
		var baixasAdmin []evidenciaRodadaCumprida
		if ehLote {
			// B3 + TG-164: avalia todos os itens do lote antes de decidir, separando pendência,
			// veto/adiamento real, escolha inconclusiva e autorização histórica já cumprida.
			rowsIt, errIt := tx.QueryContext(ctx, `SELECT item_codigo, opcoes, resposta_opcao, resposta_texto, respondida_em, divergencia_pos_consumo
				FROM pendencia_item WHERE projeto = ? AND ref = ? AND pendencia_numero = ? ORDER BY ordem, id`,
				alvo.Projeto, alvo.Ref, p.Numero)
			if errIt != nil {
				return errIt
			}
			type itemLido struct {
				cod    string
				opJSON string
				opResp sql.NullInt64
				txt    sql.NullString
				respEm sql.NullString
				div    bool
			}
			var itens []itemLido
			for rowsIt.Next() {
				var it itemLido
				if errS := rowsIt.Scan(&it.cod, &it.opJSON, &it.opResp, &it.txt, &it.respEm, &it.div); errS != nil {
					rowsIt.Close()
					return errS
				}
				itens = append(itens, it)
			}
			rowsIt.Close()
			if errS := rowsIt.Err(); errS != nil {
				return errS
			}
			loteRod := 0
			if loteRodada.Valid {
				loteRod = int(loteRodada.Int64)
			}
			var pendentes, vetados, inconclusivos, semEvidencia int
			for _, it := range itens {
				cls, rodadaAlvo := classificarItemParaResolucao(it.cod, it.opJSON, it.opResp, it.txt, it.respEm, it.div, loteRod)
				switch cls {
				case itemResolucaoPendente:
					pendentes++
				case itemResolucaoVetadoOuAdiado:
					vetados++
				case itemResolucaoInconclusivo:
					inconclusivos++
				case itemResolucaoAutorizacaoHistorica:
					ev, okEv, errEv := s.verificarEvidenciaRodadaCumprida(ctx, tx, alvo, lotePRURL, loteCiclo, rodadaAlvo, it.respEm.String)
					if errEv != nil {
						return errEv
					}
					if !okEv {
						semEvidencia++
					} else {
						baixasAdmin = append(baixasAdmin, ev)
					}
				}
			}
			if pendentes > 0 {
				return conflito("lote_incompleto", fmt.Sprintf("%s é um lote consolidado com %d item(ns) sem resposta ou em divergência pós-consumo", id, pendentes), "responda todos os itens pendentes com orq pend responder --item antes de resolver")
			}
			if vetados > 0 {
				return conflito("lote_vetado_ou_adiado", fmt.Sprintf("%s possui %d item(ns) com veto ou adiamento e não pode ser encerrado globalmente como concluído", id, vetados), "trate ou reavalie os itens vetados/adiados antes de encerrar")
			}
			if inconclusivos > 0 {
				return conflito("lote_escolha_inconclusiva", fmt.Sprintf("%s possui %d item(ns) com escolha inconclusiva ou inconsistente e não pode ser encerrado", id, inconclusivos), "verifique as opções e respostas do lote antes de encerrar")
			}
			if semEvidencia > 0 {
				return conflito("lote_autorizacao_sem_evidencia", fmt.Sprintf("%s possui %d item(ns) com autorização histórica de rodada sem evidência completa de conclusão no contexto", id, semEvidencia), "confirme que a US está done no mesmo ciclo, com PR única vinculada, despacho de implementação, revisão concluída na rodada e aprovação vigente após a resposta")
			}
			var epAbertos int
			if errEp := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND status = 'aberta'`,
				alvo.Projeto, alvo.Ref, p.Numero).Scan(&epAbertos); errEp != nil {
				return errEp
			}
			if epAbertos > 0 {
				return conflito("episodios_lote_abertos", fmt.Sprintf("%s ainda possui %d episódio(s) de classe em aberto vinculados ao lote", id, epAbertos), "resolva cada episódio vinculado com orq us classe-decisao --item antes de encerrar o lote")
			}
		}
		if len(baixasAdmin) > 0 {
			motivoAdmin := formatarMotivoBaixaHistorica(baixasAdmin)
			// Baixa administrativa: fecha a pendência sem alterar nenhuma coluna de resposta (inclusive do pai).
			if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET aberta = FALSE, resolvida_em = ?, encerramento_admin_motivo = ? WHERE projeto = ? AND ref = ? AND numero = ?`,
				s.agora(), motivoAdmin, alvo.Projeto, alvo.Ref, p.Numero); err != nil {
				return err
			}
			return s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.resolver",
				detalhe: map[string]any{"id": id, "encerramento_admin_motivo": motivoAdmin}})
		}
		if resposta == "" {
			resposta = respostaRegistrada(atual, opcao, opcoesJSON)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET aberta = FALSE, resposta = ?, resolvida_em = ? WHERE projeto = ? AND ref = ? AND numero = ?`,
			nulo(resposta), s.agora(), alvo.Projeto, alvo.Ref, p.Numero); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.resolver",
			detalhe: map[string]any{"id": id, "resposta": nulo(resposta)}})
	})
	if err != nil {
		return Pendencia{}, err
	}
	return s.verPendencia(ctx, alvo.US, p.Numero)
}

// respostaRegistrada é o texto da resposta da pessoa, ou a opção que ela escolheu.
func respostaRegistrada(texto *string, opcao *int, opcoesJSON *string) string {
	if texto != nil && *texto != "" {
		return *texto
	}
	if opcao == nil {
		return ""
	}
	if o, ok := achar(decodificarOpcoes(opcoesJSON), *opcao); ok {
		return fmt.Sprintf("opção %d (%s)", o.ID, o.Titulo)
	}
	return fmt.Sprintf("opção %d", *opcao)
}

func achar(os []Opcao, id int) (Opcao, bool) {
	for _, o := range os {
		if o.ID == id {
			return o, true
		}
	}
	return Opcao{}, false
}

func decodificarOpcoes(j *string) []Opcao {
	os := []Opcao{}
	if j != nil && *j != "" {
		_ = json.Unmarshal([]byte(*j), &os)
	}
	return os
}

// FiltroPendencias restringe orq pend list e as páginas da web.
type FiltroPendencias struct {
	Abertas     bool // aberta = 1: inclui as respondidas, que ainda não foram resolvidas
	Respondidas bool // só as respondidas e ainda não resolvidas
	Resolvidas  bool
	Coord       string
	OndaID      int64
	Projeto     string
	// Usuario é o dono da onda (o filtro por usuário da web). Não amplia o recorte de quem pede.
	Usuario string
	// Limite e Deslocamento paginam (Limite 0 não limita); a ordem com Resolvidas é a mais
	// recente primeiro.
	Limite, Deslocamento int
}

// onde monta o WHERE do filtro, já com o recorte de quem pede.
func (f FiltroPendencias) onde(ctx context.Context) (string, []any) {
	var where []string
	var args []any
	switch {
	case f.Resolvidas:
		where = append(where, "NOT p.aberta")
	case f.Respondidas:
		where = append(where, "p.aberta AND (p.respondida_em IS NOT NULL OR (p.eh_lote AND EXISTS (SELECT 1 FROM pendencia_item i WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.respondida_em IS NOT NULL)))")
	case f.Abertas:
		where = append(where, "p.aberta")
	}
	if f.Coord != "" {
		where, args = append(where, "onda.coordenador = ?"), append(args, f.Coord)
	}
	if f.OndaID != 0 {
		where, args = append(where, "us.onda_id = ?"), append(args, f.OndaID)
	}
	if f.Projeto != "" {
		where, args = append(where, "p.projeto = ?"), append(args, f.Projeto)
	}
	if f.Usuario != "" {
		where, args = append(where, "onda.dono_id = ?"), append(args, f.Usuario)
	}
	filtro, extra := condicaoDono(ctx, "onda.dono_id")
	return "WHERE " + strings.Join(append(where, "TRUE"), " AND ") + filtro, append(args, extra...)
}

// ListarPendencias devolve as pendências por data de abertura (as resolvidas, pela resolução
// mais recente), sem o detalhe.
func (s *Store) ListarPendencias(ctx context.Context, f FiltroPendencias) ([]Pendencia, error) {
	clause, args := f.onde(ctx)
	if f.Resolvidas {
		clause += " ORDER BY p.resolvida_em DESC, p.id DESC"
	} else {
		clause += " ORDER BY p.aberta_em, p.id"
	}
	if f.Limite > 0 {
		clause += " LIMIT ? OFFSET ?"
		args = append(args, f.Limite, f.Deslocamento)
	}
	var ps []Pendencia
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		ps, err = carregarPendenciasSQL(ctx, tx, false, clause, args...)
		return err
	})
	return ps, err
}

// ContarPendencias conta as que ListarPendencias devolveria sem a paginação.
func (s *Store) ContarPendencias(ctx context.Context, f FiltroPendencias) (int, error) {
	clause, args := f.onde(ctx)
	var n int
	err := s.ler(ctx, func(tx *tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia p JOIN us ON us.projeto = p.projeto AND us.ref = p.ref JOIN onda ON onda.id = us.onda_id `+clause, args...).Scan(&n)
	})
	return n, err
}

// VerPendencia devolve a pendência com o detalhe completo; coord, se houver, desfaz a ambiguidade
// de um TG-312 sem projeto.
func (s *Store) VerPendencia(ctx context.Context, coord *Coordenador, p refs.Pend) (Pendencia, error) {
	var ps []Pendencia
	err := s.ler(ctx, func(tx *tx) error {
		alvo, err := resolverUS(ctx, tx, p.US, coord)
		if err != nil {
			return err
		}
		ps, err = carregarPendenciasSQL(ctx, tx, true, `WHERE p.projeto = ? AND p.ref = ? AND p.numero = ?`, alvo.Projeto, alvo.Ref, p.Numero)
		return err
	})
	if err != nil {
		return Pendencia{}, err
	}
	if len(ps) == 0 {
		return Pendencia{}, naoEncontrado(refs.PendID(p.US.Ref, p.Numero)+" não existe", "veja as pendências com orq pend list")
	}
	return ps[0], nil
}

func (s *Store) verPendencia(ctx context.Context, u refs.US, numero int) (Pendencia, error) {
	var ps []Pendencia
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		ps, err = carregarPendenciasSQL(ctx, tx, false, `WHERE p.projeto = ? AND p.ref = ? AND p.numero = ?`, u.Projeto, u.Ref, numero)
		return err
	})
	if err != nil {
		return Pendencia{}, err
	}
	if len(ps) == 0 {
		return Pendencia{}, naoEncontrado(refs.PendID(u.Ref, numero)+" não existe", "")
	}
	return ps[0], nil
}

func carregarPendencias(ctx context.Context, q querier, clause string, args ...any) ([]Pendencia, error) {
	return carregarPendenciasSQL(ctx, q, false, clause+" ORDER BY p.aberta_em, p.id", args...)
}

// temColunaPendLote consulta pg_catalog para manter leitura compatível com bancos em schema < 30.
func temColunaPendLote(ctx context.Context, q querier) bool {
	var existe bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_catalog.pg_attribute a
		JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relname = 'pendencia' AND a.attname = 'eh_lote' AND NOT a.attisdropped
	)`).Scan(&existe)
	return err == nil && existe
}

// carregarPendenciasSQL lê as pendências do WHERE (e do que vier depois dele) em clause. O
// detalhe, que chega a 64 KiB por pendência, só vem quando pedido.
func carregarPendenciasSQL(ctx context.Context, q querier, comDetalhe bool, clause string, args ...any) ([]Pendencia, error) {
	detalhe := "NULL"
	if comDetalhe {
		detalhe = "p.detalhe"
	}
	colsLote := "FALSE, NULL, NULL, NULL, NULL"
	comLote := temColunaPendLote(ctx, q)
	if comLote {
		colsLote = "p.eh_lote, p.lote_pr_url, p.lote_ciclo, p.lote_rodada, p.encerramento_admin_motivo"
	}
	rows, err := q.QueryContext(ctx, `SELECT p.projeto, p.ref, p.numero, p.tipo, p.texto, p.pane_origem, p.aberta, p.resposta, p.aberta_em, p.resolvida_em, us.onda_id, onda.coordenador,
		p.detalhe IS NOT NULL, `+detalhe+`, p.opcoes, p.slug, p.arquivo, p.autor, p.resposta_opcao, p.respondida_em, p.respondida_por, p.avisada_em, p.resposta_versao, p.arquivo_alterado IS NOT NULL, p.aviso_falhou_em IS NOT NULL, p.sha_validacao, usuario.nome,
		`+colsLote+`
		FROM pendencia p JOIN us ON us.projeto = p.projeto AND us.ref = p.ref JOIN onda ON onda.id = us.onda_id LEFT JOIN usuario ON usuario.id = p.respondida_por `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ps := []Pendencia{}
	for rows.Next() {
		var p Pendencia
		var u refs.US
		var opcoes *string
		var falhou bool
		var lotePR *string
		var loteCiclo, loteRodada *int
		if err := rows.Scan(&u.Projeto, &u.Ref, &p.Numero, &p.Tipo, &p.Texto, &p.PaneOrigem, &p.Aberta, &p.Resposta, &p.AbertaEm, &p.ResolvidaEm, &p.OndaID, &p.Coordenador,
			&p.TemDetalhe, &p.Detalhe, &opcoes, &p.Slug, &p.Arquivo, &p.Autor, &p.RespostaOpcao, &p.RespondidaEm, &p.RespondidaPor, &p.AvisadaEm, &p.RespostaVersao, &p.ArquivoAlterado, &falhou, &p.SHAValidacao, &p.RespondidaPorNome,
			&p.EhLote, &lotePR, &loteCiclo, &loteRodada, &p.EncerramentoAdminMotivo); err != nil {
			return nil, err
		}
		if p.EhLote && lotePR != nil && loteCiclo != nil && loteRodada != nil {
			p.Lote = &LotePendencia{PRURL: *lotePR, Ciclo: *loteCiclo, Rodada: *loteRodada}
		}
		p.ID, p.US = refs.PendID(u.Ref, p.Numero), u.Chave()
		p.Chave = p.US + "#P" + strconv.Itoa(p.Numero)
		p.Opcoes = decodificarOpcoes(opcoes)
		switch {
		case !p.Aberta:
			p.Estado = EstadoResolvida
		case p.RespondidaEm != nil:
			p.Estado = EstadoRespondida
			p.SemCoordenador = falhou && p.AvisadaEm == nil
		default:
			p.Estado = EstadoAberta
		}
		ps = append(ps, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if comLote {
		if err := carregarItensPendencias(ctx, q, ps); err != nil {
			return nil, err
		}
	}
	return ps, nil
}
