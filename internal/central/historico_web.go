package central

import (
	"context"
	"strconv"

	"github.com/BasisTI/orq/internal/refs"
)

// ProjetoAbaWeb resume um projeto com ondas abertas visíveis para montar a faixa de abas da web.
type ProjetoAbaWeb struct {
	Projeto string
	Ondas   int
	Indice  int
}

// ResumoCabecalhoWeb reúne apenas os dados necessários para o cabeçalho da web (faixa de abas e
// lista compacta de máquinas), sem carregar detalhes de ondas, US, MRs, cache ou itens de lote.
// É exclusivo do servidor web e não cruza a API RPC.
type ResumoCabecalhoWeb struct {
	TotalOndasAbertas int
	Projetos          []ProjetoAbaWeb
	PendenciasAbertas int
	Maquinas          []Maquina
}

// PaginaHistoricoWeb é o resultado consolidado de uma página do histórico de pendências resolvidas
// na web, lido numa única transação REPEATABLE READ.
type PaginaHistoricoWeb struct {
	Total   int
	Pagina  int
	Paginas int
	Itens   []Pendencia
}

// ResumoCabecalhoWeb lê os contadores das abas e as máquinas visíveis numa única transação
// REPEATABLE READ, preservando as regras de visibilidade de Snapshot(false) sem carregar detalhes
// de coordenadores, US ou pendências.
func (s *Store) ResumoCabecalhoWeb(ctx context.Context) (ResumoCabecalhoWeb, error) {
	var out ResumoCabecalhoWeb
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		out, err = lerResumoAbasWeb(ctx, tx)
		if err != nil {
			return err
		}
		out.Maquinas, err = s.maquinasVisiveis(ctx, tx)
		return err
	})
	return out, err
}

// lerResumoAbasWeb lê os contadores das abas (Todos, projetos com onda aberta visível e
// pendências abertas sem resposta) na transação corrente, sem carregar máquinas.
func lerResumoAbasWeb(ctx context.Context, tx *tx) (ResumoCabecalhoWeb, error) {
	out := ResumoCabecalhoWeb{
		Projetos: []ProjetoAbaWeb{},
		Maquinas: []Maquina{},
	}
	filtroDonoOnda, argsDonoOnda := condicaoDono(ctx, "o.dono_id")
	filtroMaqOnda, argsMaqOnda, err := condicaoMaquina(ctx, tx, "o.maquina_id")
	if err != nil {
		return out, err
	}
	argsOnda := make([]any, 0, len(argsDonoOnda)+len(argsMaqOnda))
	argsOnda = append(argsOnda, argsDonoOnda...)
	argsOnda = append(argsOnda, argsMaqOnda...)

	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM onda o WHERE o.encerrada_em IS NULL`+filtroDonoOnda+filtroMaqOnda,
		argsOnda...,
	).Scan(&out.TotalOndasAbertas); err != nil {
		return out, err
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT u.projeto, COUNT(DISTINCT o.id), COALESCE(pt.indice, 0)
		FROM onda o
		JOIN us u ON u.onda_id = o.id
		LEFT JOIN projeto_tom pt ON pt.projeto = u.projeto
		WHERE o.encerrada_em IS NULL`+filtroDonoOnda+filtroMaqOnda+`
		GROUP BY u.projeto, pt.indice
		ORDER BY u.projeto`,
		argsOnda...,
	)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var p ProjetoAbaWeb
		if err := rows.Scan(&p.Projeto, &p.Ondas, &p.Indice); err != nil {
			rows.Close()
			return out, err
		}
		out.Projetos = append(out.Projetos, p)
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	filtroDonoPend, argsDonoPend := condicaoDono(ctx, "onda.dono_id")
	filtroMaqPend, argsMaqPend, err := condicaoMaquina(ctx, tx, "onda.maquina_id")
	if err != nil {
		return out, err
	}
	argsPend := make([]any, 0, len(argsDonoPend)+len(argsMaqPend))
	argsPend = append(argsPend, argsDonoPend...)
	argsPend = append(argsPend, argsMaqPend...)

	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pendencia p
		JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
		JOIN onda ON onda.id = us.onda_id
		WHERE p.aberta AND p.respondida_em IS NULL`+filtroDonoPend+filtroMaqPend,
		argsPend...,
	).Scan(&out.PendenciasAbertas); err != nil {
		return out, err
	}

	return out, nil
}

// PaginaHistoricoWeb conta e lista uma página de pendências resolvidas visíveis na mesma transação
// REPEATABLE READ, trazendo apenas as colunas exibidas na página /historico.
func (s *Store) PaginaHistoricoWeb(ctx context.Context, pagina, limite int) (PaginaHistoricoWeb, error) {
	if pagina < 1 {
		pagina = 1
	}
	if limite < 1 {
		limite = 20
	}
	out := PaginaHistoricoWeb{
		Pagina:  1,
		Paginas: 1,
		Itens:   []Pendencia{},
	}
	err := s.ler(ctx, func(tx *tx) error {
		filtro, args := condicaoDono(ctx, "onda.dono_id")
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pendencia p
			JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
			JOIN onda ON onda.id = us.onda_id
			WHERE NOT p.aberta`+filtro,
			args...,
		).Scan(&out.Total); err != nil {
			return err
		}
		out.Paginas = max((out.Total+limite-1)/limite, 1)
		out.Pagina = min(pagina, out.Paginas)
		if out.Total == 0 {
			return nil
		}

		offset := (out.Pagina - 1) * limite
		qArgs := make([]any, 0, len(args)+2)
		qArgs = append(qArgs, args...)
		qArgs = append(qArgs, limite, offset)

		rows, err := tx.QueryContext(ctx,
			`SELECT p.projeto, p.ref, p.numero, p.tipo, p.texto, p.aberta_em, p.resolvida_em, p.detalhe IS NOT NULL
			FROM pendencia p
			JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
			JOIN onda ON onda.id = us.onda_id
			WHERE NOT p.aberta`+filtro+`
			ORDER BY p.resolvida_em DESC, p.id DESC
			LIMIT ? OFFSET ?`,
			qArgs...,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p Pendencia
			var u refs.US
			if err := rows.Scan(&u.Projeto, &u.Ref, &p.Numero, &p.Tipo, &p.Texto, &p.AbertaEm, &p.ResolvidaEm, &p.TemDetalhe); err != nil {
				return err
			}
			p.ID = refs.PendID(u.Ref, p.Numero)
			p.US = u.Chave()
			p.Chave = p.US + "#P" + strconv.Itoa(p.Numero)
			p.Estado = EstadoResolvida
			out.Itens = append(out.Itens, p)
		}
		return rows.Err()
	})
	return out, err
}
