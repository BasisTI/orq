package central

import (
	"context"
	"strings"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Coordenador é um agente que conduz ondas, registrado com o pane do Herdr onde roda.
type Coordenador struct {
	Nome          string  `json:"nome"`
	PaneID        *string `json:"pane_id"`
	WorkspaceID   *string `json:"workspace_id"`
	ProjetoPadrao *string `json:"projeto_padrao"`
	RegistradoEm  string  `json:"registrado_em"`
}

// Registro são os dados de `orq coord registrar`; campo vazio mantém o valor gravado.
type Registro struct {
	Nome, Pane, Workspace, Projeto string
}

// RegistrarCoord cria ou atualiza um coordenador. O pane fica com um coordenador só: quem o
// tinha antes perde o vínculo, e o evento conta de quem ele saiu. O que o registro não informa se
// mantém, salvo o pane e o workspace quando outra pessoa assume o nome: esses são da anterior.
func (s *Store) RegistrarCoord(ctx context.Context, r Registro) (Coordenador, error) {
	nome := strings.TrimSpace(r.Nome)
	if nome == "" || temControle(nome) {
		return Coordenador{}, uso("nome de coordenador vazio ou com caractere de controle", "use um nome curto, ex. assistente")
	}
	if temControle(r.Pane) || temControle(r.Workspace) {
		return Coordenador{}, uso("pane ou workspace com caractere de controle", "")
	}
	projeto := ""
	if r.Projeto != "" {
		p, err := refs.ValidarProjeto(r.Projeto)
		if err != nil {
			return Coordenador{}, uso(err.Error(), "")
		}
		projeto = p
	}
	var c Coordenador
	err := s.escrever(ctx, func(tx *tx) error {
		if err := coordenadorLivre(ctx, tx, nome); err != nil {
			return err
		}
		quem, _ := UsuarioDoContexto(ctx)
		detalhe := map[string]any{}
		if r.Pane != "" {
			var outro string
			err := tx.QueryRowContext(ctx, `SELECT nome FROM coordenador WHERE pane_id = ? AND nome <> ?`, r.Pane, nome).Scan(&outro)
			if err == nil {
				if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL WHERE nome = ?`, outro); err != nil {
					return err
				}
				detalhe["pane_liberado_de"] = outro
			} else if !semLinha(err) {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO coordenador (nome, pane_id, workspace_id, projeto_padrao, registrado_em, registrado_por) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (nome) DO UPDATE SET
			  registrado_por = COALESCE(excluded.registrado_por, coordenador.registrado_por),
			  pane_id = CASE WHEN coordenador.registrado_por <> excluded.registrado_por THEN excluded.pane_id
			    ELSE COALESCE(excluded.pane_id, coordenador.pane_id) END,
			  workspace_id = CASE WHEN coordenador.registrado_por <> excluded.registrado_por THEN excluded.workspace_id
			    ELSE COALESCE(excluded.workspace_id, coordenador.workspace_id) END,
			  projeto_padrao = COALESCE(excluded.projeto_padrao, coordenador.projeto_padrao),
			  registrado_em = excluded.registrado_em`,
			nome, nulo(r.Pane), nulo(r.Workspace), nulo(projeto), s.agora(), nulo(quem.ID))
		if err != nil {
			return err
		}
		c, err = coordPorNome(ctx, tx, nome)
		if err != nil {
			return err
		}
		detalhe["pane_id"], detalhe["workspace_id"], detalhe["projeto_padrao"] = c.PaneID, c.WorkspaceID, c.ProjetoPadrao
		if err := s.registrar(ctx, tx, evento{coordenador: nome, tipo: "coord.registrar", detalhe: detalhe}); err != nil {
			return err
		}
		return s.atribuirTom(ctx, tx, projeto, nome)
	})
	return c, err
}

// Resolucao diz de onde tirar o coordenador corrente, em ordem: flag, $ORQ_COORD e o pane.
type Resolucao struct {
	Flag, EnvCoord, EnvPane string
}

// ResolverCoord acha o coordenador corrente pela flag --coord, por $ORQ_COORD ou pelo
// $HERDR_PANE_ID registrado.
func (s *Store) ResolverCoord(ctx context.Context, r Resolucao) (Coordenador, error) {
	var c Coordenador
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		c, err = resolverCoord(ctx, tx, r)
		return err
	})
	return c, err
}

func resolverCoord(ctx context.Context, q querier, r Resolucao) (Coordenador, error) {
	registrar := "registre com orq coord registrar <nome>"
	for _, nome := range []string{r.Flag, r.EnvCoord} {
		if nome == "" {
			continue
		}
		c, err := coordVisivel(ctx, q, "nome", nome)
		if semLinha(err) {
			return c, naoEncontrado("coordenador "+nome+" não registrado", registrar)
		}
		return c, err
	}
	if r.EnvPane != "" {
		c, err := coordVisivel(ctx, q, "pane_id", r.EnvPane)
		if semLinha(err) {
			return c, &output.Error{Code: "coord_nao_resolvido", Cause: "nenhum coordenador registrado no pane " + r.EnvPane, Recovery: registrar + " neste pane, ou passe --coord", Exit: output.ExitUsage}
		}
		return c, err
	}
	return Coordenador{}, &output.Error{Code: "coord_nao_resolvido", Cause: "coordenador não informado", Recovery: "passe --coord <nome>, defina ORQ_COORD ou rode dentro de um pane do Herdr registrado", Exit: output.ExitUsage}
}

// ListarCoords devolve os coordenadores em ordem de nome.
func (s *Store) ListarCoords(ctx context.Context) ([]Coordenador, error) {
	var cs []Coordenador
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		cs, err = listarCoords(ctx, tx)
		return err
	})
	return cs, err
}

func listarCoords(ctx context.Context, q querier) ([]Coordenador, error) {
	filtro, args := condicaoCoord(ctx)
	rows, err := q.QueryContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, registrado_em FROM coordenador WHERE TRUE`+filtro+` ORDER BY nome`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cs := []Coordenador{}
	for rows.Next() {
		c, err := scanCoord(rows)
		if err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

func coordPorNome(ctx context.Context, q querier, nome string) (Coordenador, error) {
	return scanCoord(q.QueryRowContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, registrado_em FROM coordenador WHERE nome = ?`, nome))
}

// coordVisivel é o coordenador pela coluna (nome ou pane_id), se quem pede o vê.
func coordVisivel(ctx context.Context, q querier, coluna, valor string) (Coordenador, error) {
	filtro, extra := condicaoCoord(ctx)
	return scanCoord(q.QueryRowContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, registrado_em FROM coordenador WHERE `+coluna+` = ?`+filtro, append([]any{valor}, extra...)...))
}

type scanner interface{ Scan(...any) error }

func scanCoord(r scanner) (Coordenador, error) {
	var c Coordenador
	err := r.Scan(&c.Nome, &c.PaneID, &c.WorkspaceID, &c.ProjetoPadrao, &c.RegistradoEm)
	return c, err
}

// querier é o que a conexão e a transação do pacote têm em comum.
type querier = executor
