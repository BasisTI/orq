package central

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// OndaPendencia é a projeção leve de uma onda para a aba Pendências da web: traz apenas os
// metadados necessários para abas, cascata de filtros e contexto dos itens, sem carregar US
// completas, MRs, specs, Taiga, revisões, telemetria, mensagens nem Herdr.
type OndaPendencia struct {
	ID          int64
	Coordenador string
	Titulo      string
	Encerrada   bool
	Dono        *Usuario
	Maquina     *Maquina
	// Projetos são os slugs distintos das US desta onda (preenchido nas ondas abertas).
	Projetos []string
}

// PendenciasWeb é a leitura consolidada exclusiva da aba Pendências no servidor web, executada
// em uma única transação REPEATABLE READ com número constante de consultas SQL. Não cruza a API
// nem altera o contrato JSON do Snapshot.
type PendenciasWeb struct {
	Ondas             []OndaPendencia
	Projetos          []ProjetoTom
	PendenciasAbertas []Pendencia
	Fontes            map[string]Fonte
	Maquinas          []Maquina
}

// PendenciasWeb lê os dados necessários para a aba Pendências (lista, filtros em cascata, abas,
// contexto de ondas abertas e encerradas referenciadas, máquinas e idade das fontes) numa única
// transação de leitura, sem consultas por US, por onda encerrada ou por lote.
func (s *Store) PendenciasWeb(ctx context.Context) (PendenciasWeb, error) {
	pw := PendenciasWeb{
		Ondas:             []OndaPendencia{},
		Projetos:          []ProjetoTom{},
		PendenciasAbertas: []Pendencia{},
		Fontes:            map[string]Fonte{},
		Maquinas:          []Maquina{},
	}
	err := s.ler(ctx, func(tx *tx) error {
		// 1. Pendências abertas visíveis (1 consulta + no máximo 1 consulta em lote para itens).
		filtroDonoPend, argsPend := condicaoDono(ctx, "onda.dono_id")
		filtroMaqPend, argsMaqPend, err := condicaoMaquina(ctx, tx, "onda.maquina_id")
		if err != nil {
			return err
		}
		ps, err := carregarPendenciasEmLote(ctx, tx, `WHERE p.aberta`+filtroDonoPend+filtroMaqPend+` ORDER BY p.aberta_em, p.id`, append(argsPend, argsMaqPend...)...)
		if err != nil {
			return err
		}
		pw.PendenciasAbertas = ps

		// 2. Máquinas visíveis (reaproveitadas no topo, nas ondas e no resumo de fontes).
		ms, err := s.maquinasVisiveis(ctx, tx)
		if err != nil {
			return err
		}
		pw.Maquinas = ms
		maqPorID := make(map[int64]Maquina, len(ms))
		for _, m := range ms {
			maqPorID[m.ID] = m
		}

		// 3. Cabeçalho das ondas abertas visíveis + ondas encerradas referenciadas pelas pendências abertas.
		filtroDonoOnda, argsOnda := condicaoDono(ctx, "o.dono_id")
		filtroMaqOnda, argsMaqOnda, err := condicaoMaquina(ctx, tx, "o.maquina_id")
		if err != nil {
			return err
		}
		ondaIDsPend := idsUnicosOndasPend(ps)
		condOnda := "o.encerrada_em IS NULL"
		argsQ := make([]any, 0, len(ondaIDsPend)+len(argsOnda)+len(argsMaqOnda))
		if len(ondaIDsPend) > 0 {
			condOnda = "(o.encerrada_em IS NULL OR o.id IN (" + placeholders(len(ondaIDsPend)) + "))"
			for _, id := range ondaIDsPend {
				argsQ = append(argsQ, id)
			}
		}
		argsQ = append(argsQ, argsOnda...)
		argsQ = append(argsQ, argsMaqOnda...)

		rows, err := tx.QueryContext(ctx, `SELECT o.id, o.coordenador, o.titulo, o.encerrada_em IS NOT NULL, u.id, u.nome, o.maquina_id
			FROM onda o
			LEFT JOIN usuario u ON u.id = o.dono_id
			WHERE `+condOnda+filtroDonoOnda+filtroMaqOnda+`
			ORDER BY o.id`, argsQ...)
		if err != nil {
			return err
		}
		ondas := []OndaPendencia{}
		var faltantesIdx []int
		var faltantesMaqID []int64
		faltanteVisto := map[int64]bool{}
		var maqIDsFaltantes []int64
		temAberta := false
		for rows.Next() {
			var o OndaPendencia
			var donoID, donoNome *string
			var maqID *int64
			if err := rows.Scan(&o.ID, &o.Coordenador, &o.Titulo, &o.Encerrada, &donoID, &donoNome, &maqID); err != nil {
				rows.Close()
				return err
			}
			if donoID != nil {
				o.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
			}
			if maqID != nil {
				if m, ok := maqPorID[*maqID]; ok {
					mc := m
					o.Maquina = &mc
				} else {
					faltantesIdx = append(faltantesIdx, len(ondas))
					faltantesMaqID = append(faltantesMaqID, *maqID)
					if !faltanteVisto[*maqID] {
						faltanteVisto[*maqID] = true
						maqIDsFaltantes = append(maqIDsFaltantes, *maqID)
					}
				}
			}
			if !o.Encerrada {
				temAberta = true
			}
			ondas = append(ondas, o)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// Caso raro/legado: onda visível cuja máquina não veio em maquinasVisiveis.
		if len(maqIDsFaltantes) > 0 {
			argsM := make([]any, len(maqIDsFaltantes))
			for i, id := range maqIDsFaltantes {
				argsM[i] = id
			}
			extras, err := s.carregarMaquinas(ctx, tx, `WHERE m.id IN (`+placeholders(len(maqIDsFaltantes))+`)`, argsM...)
			if err != nil {
				return err
			}
			for _, m := range extras {
				maqPorID[m.ID] = m
			}
			for i, idx := range faltantesIdx {
				if m, ok := maqPorID[faltantesMaqID[i]]; ok {
					mc := m
					ondas[idx].Maquina = &mc
				}
			}
		}

		// 4. Projetos distintos por onda aberta (usados nas abas e na cascata de filtros).
		if temAberta {
			pRows, err := tx.QueryContext(ctx, `SELECT DISTINCT us.onda_id, us.projeto
				FROM us
				JOIN onda o ON o.id = us.onda_id
				WHERE o.encerrada_em IS NULL`+filtroDonoOnda+filtroMaqOnda+`
				ORDER BY us.onda_id, us.projeto`, append(argsOnda, argsMaqOnda...)...)
			if err != nil {
				return err
			}
			projsPorOnda := map[int64][]string{}
			for pRows.Next() {
				var ondaID int64
				var proj string
				if err := pRows.Scan(&ondaID, &proj); err != nil {
					pRows.Close()
					return err
				}
				projsPorOnda[ondaID] = append(projsPorOnda[ondaID], proj)
			}
			if err := pRows.Close(); err != nil {
				return err
			}
			if err := pRows.Err(); err != nil {
				return err
			}
			for i := range ondas {
				if !ondas[i].Encerrada {
					ondas[i].Projetos = projsPorOnda[ondas[i].ID]
				}
			}
		}
		pw.Ondas = ondas

		// 5. Tons de projeto.
		if pw.Projetos, err = carregarTons(ctx, tx); err != nil {
			return err
		}

		// 6. Resumo das fontes reaproveitando ms e sem transferir o blob JSON do Herdr.
		pw.Fontes, err = s.carregarFontesResumo(ctx, tx, ms)
		return err
	})
	return pw, err
}

func idsUnicosOndasPend(ps []Pendencia) []int64 {
	if len(ps) == 0 {
		return nil
	}
	visto := make(map[int64]bool, len(ps))
	var ids []int64
	for _, p := range ps {
		if p.OndaID > 0 && !visto[p.OndaID] {
			visto[p.OndaID] = true
			ids = append(ids, p.OndaID)
		}
	}
	return ids
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	if n == 1 {
		return "?"
	}
	return strings.Repeat("?, ", n-1) + "?"
}

// carregarPendenciasEmLote lê pendências sem detalhe e, quando houver pendências de lote,
// carrega todos os itens em uma única consulta batch (sem N+1 por lote).
func carregarPendenciasEmLote(ctx context.Context, q querier, clause string, args ...any) ([]Pendencia, error) {
	colsLote := "FALSE, NULL, NULL, NULL, NULL"
	comLote := temColunaPendLote(ctx, q)
	if comLote {
		colsLote = "p.eh_lote, p.lote_pr_url, p.lote_ciclo, p.lote_rodada, p.encerramento_admin_motivo"
	}
	rows, err := q.QueryContext(ctx, `SELECT p.projeto, p.ref, p.numero, p.tipo, p.texto, p.pane_origem, p.aberta, p.resposta, p.aberta_em, p.resolvida_em, us.onda_id, onda.coordenador,
		p.detalhe IS NOT NULL, NULL, p.opcoes, p.slug, p.arquivo, p.autor, p.resposta_opcao, p.respondida_em, p.respondida_por, p.avisada_em, p.resposta_versao, p.arquivo_alterado IS NOT NULL, p.aviso_falhou_em IS NOT NULL, p.sha_validacao, usuario.nome,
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
		if err := carregarItensPendenciasBatch(ctx, q, ps); err != nil {
			return nil, err
		}
	}
	return ps, nil
}

type chavePendLote struct {
	projeto string
	ref     int
	numero  int
}

func carregarItensPendenciasBatch(ctx context.Context, q querier, ps []Pendencia) error {
	indices := map[chavePendLote]int{}
	var tuplas []string
	var args []any
	for i := range ps {
		if !ps[i].EhLote {
			continue
		}
		us := ps[i].RefUS()
		k := chavePendLote{projeto: us.Projeto, ref: us.Ref, numero: ps[i].Numero}
		indices[k] = i
		ps[i].Itens = []ItemPendencia{}
		tuplas = append(tuplas, "(?, ?, ?)")
		args = append(args, us.Projeto, us.Ref, ps[i].Numero)
	}
	if len(indices) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT projeto, ref, pendencia_numero, item_codigo, ordem, titulo, classe_causa, escalada_codigo, efeito, recomendacao, opcoes,
		resposta_opcao, resposta_texto, respondida_em, respondida_por, resposta_versao, avisada_versao, consumida_em, consumida_versao, divergencia_pos_consumo
		FROM pendencia_item
		WHERE (projeto, ref, pendencia_numero) IN (`+strings.Join(tuplas, ", ")+`)
		ORDER BY projeto, ref, pendencia_numero, ordem, id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k chavePendLote
		var it ItemPendencia
		var opJSON string
		if err := rows.Scan(&k.projeto, &k.ref, &k.numero, &it.Codigo, &it.Ordem, &it.Titulo, &it.ClasseCausa, &it.EscaladaCodigo, &it.Efeito, &it.Recomendacao, &opJSON,
			&it.RespostaOpcao, &it.RespostaTexto, &it.RespondidaEm, &it.RespondidaPor, &it.RespostaVersao, &it.AvisadaVersao, &it.ConsumidaEm, &it.ConsumidaVersao, &it.DivergenciaPosConsumo); err != nil {
			return err
		}
		it.Opcoes = decodificarOpcoes(&opJSON)
		if idx, ok := indices[k]; ok {
			ps[idx].Itens = append(ps[idx].Itens, it)
		}
	}
	return rows.Err()
}

// carregarFontesResumo equivale a carregarFontes, reaproveitando as máquinas visíveis já lidas e
// omitindo a coluna valor (blob JSON) do cache do Herdr.
func (s *Store) carregarFontesResumo(ctx context.Context, q querier, ms []Maquina) (map[string]Fonte, error) {
	out := map[string]Fonte{
		FonteMR:    {},
		FonteTaiga: {},
	}
	rows, err := q.QueryContext(ctx, `SELECT fonte, max(consultado_em), max(valor_em) FROM cache WHERE fonte IN (?, ?) GROUP BY fonte`, FonteMR, FonteTaiga)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var fonte string
		var consultado, atualizado *string
		if err := rows.Scan(&fonte, &consultado, &atualizado); err != nil {
			rows.Close()
			return nil, err
		}
		out[fonte] = Fonte{ConsultadoEm: consultado, AtualizadoEm: atualizado}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	idades, erros, err := maquinasDoResumoComLista(ctx, q, ms)
	if err != nil {
		return nil, err
	}
	cs, err := lerCacheMeta(ctx, q, FonteHerdr)
	if err != nil {
		return nil, err
	}
	var herdr Fonte
	maisNovo := func(a, b *string) *string {
		if a == nil || b != nil && *b > *a {
			return b
		}
		return a
	}
	for _, m := range idades {
		if c, ok := cs[chaveHerdr(m)]; ok {
			herdr.ConsultadoEm, herdr.AtualizadoEm = maisNovo(herdr.ConsultadoEm, &c.ConsultadoEm), maisNovo(herdr.AtualizadoEm, c.ValorEm)
		}
	}
	for _, m := range erros {
		if c, ok := cs[chaveHerdr(m)]; ok && herdr.Erro == nil {
			herdr.Erro = c.Erro
		}
	}
	out[FonteHerdr] = herdr

	sus, err := suspensoes(ctx, q, erros)
	if err != nil {
		return nil, err
	}
	nomes := make([]string, 0, len(sus))
	for n := range sus {
		nomes = append(nomes, n)
	}
	sort.Strings(nomes)
	for _, ferramenta := range nomes {
		e := sus[ferramenta]
		fonte := FonteDaFerramenta(ferramenta)
		if f := out[fonte]; f.Erro == nil {
			e.Mensagem = ferramenta + " suspenso: " + e.Mensagem
			f.Erro = &e
			out[fonte] = f
		}
	}
	return out, nil
}

func maquinasDoResumoComLista(ctx context.Context, q querier, ms []Maquina) (idades, erros []int64, err error) {
	m, err := maquinaLida(ctx, q)
	if err != nil || m != 0 {
		return []int64{m}, []int64{m}, err
	}
	todas, online := []int64{0}, []int64{0}
	for _, x := range ms {
		todas = append(todas, x.ID)
		if x.Online {
			online = append(online, x.ID)
		}
	}
	if len(online) == 1 {
		return todas, online, nil
	}
	return online, online, nil
}

func lerCacheMeta(ctx context.Context, q querier, fonte string) (map[string]Cache, error) {
	rows, err := q.QueryContext(ctx, `SELECT chave, valor_em, consultado_em, erro_codigo, erro_mensagem, erro_em FROM cache WHERE fonte = ?`, fonte)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Cache{}
	for rows.Next() {
		var c Cache
		var codigo, mensagem, em *string
		if err := rows.Scan(&c.Chave, &c.ValorEm, &c.ConsultadoEm, &codigo, &mensagem, &em); err != nil {
			return nil, err
		}
		c.Erro = erroDe(codigo, mensagem, em)
		out[c.Chave] = c
	}
	return out, rows.Err()
}
