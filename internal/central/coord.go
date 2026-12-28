package central

import (
	"context"
	"strconv"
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
	Modelo        *string `json:"modelo"`
	Esforco       *string `json:"esforco"`
	RegistradoEm  string  `json:"registrado_em"`
}

// Registro são os dados de `orq coord registrar`; campo vazio mantém o valor gravado.
type Registro struct {
	Nome, Pane, Workspace, Projeto, Modelo, Esforco string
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
	if r.Modelo != "" {
		if err := validarModelo("--modelo", &r.Modelo); err != nil {
			return Coordenador{}, err
		}
	}
	if r.Esforco != "" {
		if err := validarModelo("--esforco", &r.Esforco); err != nil {
			return Coordenador{}, err
		}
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
		detalhe := map[string]any{}
		if err := s.vincularCoord(ctx, tx, nome, r, projeto, detalhe); err != nil {
			return err
		}
		var err error
		c, err = coordPorNome(ctx, tx, nome)
		if err != nil {
			return err
		}
		detalhe["pane_id"], detalhe["workspace_id"], detalhe["projeto_padrao"] = c.PaneID, c.WorkspaceID, c.ProjetoPadrao
		if c.Modelo != nil {
			detalhe["modelo"] = *c.Modelo
		}
		if c.Esforco != nil {
			detalhe["esforco"] = *c.Esforco
		}
		if err := s.registrar(ctx, tx, evento{coordenador: nome, tipo: "coord.registrar", detalhe: detalhe}); err != nil {
			return err
		}
		return s.atribuirTom(ctx, tx, projeto, nome)
	})
	return c, err
}

// vincularCoord grava o registro. O pane e o workspace são de cada máquina (coordenador_maquina);
// os de coordenador são os do registro mais recente.
func (s *Store) vincularCoord(ctx context.Context, tx *tx, nome string, r Registro, projeto string, detalhe map[string]any) error {
	m, err := s.maquinaID(ctx, tx)
	if err != nil {
		return err
	}
	quem, _ := UsuarioDoContexto(ctx)
	var anterior *string
	if err := tx.QueryRowContext(ctx, `SELECT registrado_por FROM coordenador WHERE nome = ?`, nome).Scan(&anterior); err != nil && !semLinha(err) {
		return err
	}
	trocouDePessoa := anterior != nil && quem.ID != "" && *anterior != quem.ID
	if trocouDePessoa {
		if _, err := tx.ExecContext(ctx, `DELETE FROM coordenador_maquina WHERE coordenador = ?`, nome); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL, workspace_id = NULL, maquina_id = NULL WHERE nome = ?`, nome); err != nil {
			return err
		}
	}
	if r.Pane != "" {
		var outro string
		err := tx.QueryRowContext(ctx, `SELECT nome FROM coordenador WHERE pane_id = ? AND COALESCE(maquina_id, 0) = ? AND nome <> ?
			UNION SELECT coordenador FROM coordenador_maquina WHERE pane_id = ? AND maquina_id = ? AND coordenador <> ? LIMIT 1`, r.Pane, m, nome, r.Pane, m, nome).Scan(&outro)
		switch {
		case err == nil:
			detalhe["pane_liberado_de"] = outro
			if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL WHERE pane_id = ? AND COALESCE(maquina_id, 0) = ? AND nome <> ?`, r.Pane, m, nome); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE coordenador_maquina SET pane_id = NULL WHERE pane_id = ? AND maquina_id = ? AND coordenador <> ?`, r.Pane, m, nome); err != nil {
				return err
			}
		case !semLinha(err):
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO coordenador (nome, projeto_padrao, modelo, esforco, registrado_em, registrado_por) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (nome) DO UPDATE SET registrado_por = COALESCE(excluded.registrado_por, coordenador.registrado_por),
		  projeto_padrao = COALESCE(excluded.projeto_padrao, coordenador.projeto_padrao),
		  modelo = COALESCE(excluded.modelo, coordenador.modelo),
		  esforco = CASE WHEN excluded.modelo IS NOT NULL AND excluded.modelo IS DISTINCT FROM coordenador.modelo AND excluded.esforco IS NULL THEN NULL ELSE COALESCE(excluded.esforco, coordenador.esforco) END,
		  registrado_em = excluded.registrado_em`,
		nome, nulo(projeto), nulo(r.Modelo), nulo(r.Esforco), s.agora(), nulo(quem.ID)); err != nil {
		return err
	}
	if m == 0 {
		_, err = tx.ExecContext(ctx, `UPDATE coordenador SET maquina_id = CASE WHEN CAST(? AS TEXT) IS NULL THEN maquina_id END,
			pane_id = COALESCE(?, pane_id), workspace_id = COALESCE(?, workspace_id) WHERE nome = ?`, nulo(r.Pane), nulo(r.Pane), nulo(r.Workspace), nome)
		return err
	}
	var pane, workspace *string
	if err := tx.QueryRowContext(ctx, `INSERT INTO coordenador_maquina (coordenador, maquina_id, pane_id, workspace_id) VALUES (?, ?, ?, ?)
		ON CONFLICT (coordenador, maquina_id) DO UPDATE SET pane_id = COALESCE(excluded.pane_id, coordenador_maquina.pane_id),
		  workspace_id = COALESCE(excluded.workspace_id, coordenador_maquina.workspace_id) RETURNING pane_id, workspace_id`,
		nome, m, nulo(r.Pane), nulo(r.Workspace)).Scan(&pane, &workspace); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = ?, workspace_id = ?, maquina_id = ? WHERE nome = ?`, pane, workspace, m, nome)
	return err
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
	registrar := "registre com orq coord registrar <nome> --modelo <id>"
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
	tabela, err := tabelaCoord(ctx, q)
	if err != nil {
		return nil, err
	}
	filtro, args := condicaoCoord(ctx)
	rows, err := q.QueryContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, modelo, esforco, registrado_em FROM `+tabela+` WHERE TRUE`+filtro+` ORDER BY nome`, args...)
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

// tabelaCoord é o coordenador como a máquina que fala o vê: com o pane e o workspace dela. O que
// foi registrado sem máquina vale em qualquer uma. Sem máquina no contexto, é a tabela.
func tabelaCoord(ctx context.Context, q querier) (string, error) {
	m, err := maquinaLida(ctx, q)
	if err != nil || m == 0 {
		return "coordenador", err
	}
	daqui := func(coluna string) string {
		return `CASE WHEN cm.maquina_id IS NOT NULL THEN cm.` + coluna + ` WHEN c.maquina_id IS NULL THEN c.` + coluna + ` END AS ` + coluna
	}
	return `(SELECT c.nome, ` + daqui("pane_id") + `, ` + daqui("workspace_id") + `, c.projeto_padrao, c.modelo, c.esforco, c.registrado_em, c.registrado_por
		FROM coordenador c LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = ` + strconv.FormatInt(m, 10) + `) AS coordenador`, nil
}

func coordPorNome(ctx context.Context, q querier, nome string) (Coordenador, error) {
	tabela, err := tabelaCoord(ctx, q)
	if err != nil {
		return Coordenador{}, err
	}
	return scanCoord(q.QueryRowContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, modelo, esforco, registrado_em FROM `+tabela+` WHERE nome = ?`, nome))
}

// coordVisivel é o coordenador pela coluna (nome ou pane_id), se quem pede o vê.
func coordVisivel(ctx context.Context, q querier, coluna, valor string) (Coordenador, error) {
	tabela, err := tabelaCoord(ctx, q)
	if err != nil {
		return Coordenador{}, err
	}
	filtro, extra := condicaoCoord(ctx)
	return scanCoord(q.QueryRowContext(ctx, `SELECT nome, pane_id, workspace_id, projeto_padrao, modelo, esforco, registrado_em FROM `+tabela+` WHERE `+coluna+` = ?`+filtro+` ORDER BY nome LIMIT 1`, append([]any{valor}, extra...)...))
}

type scanner interface{ Scan(...any) error }

func scanCoord(r scanner) (Coordenador, error) {
	var c Coordenador
	err := r.Scan(&c.Nome, &c.PaneID, &c.WorkspaceID, &c.ProjetoPadrao, &c.Modelo, &c.Esforco, &c.RegistradoEm)
	return c, err
}

// querier é o que a conexão e a transação do pacote têm em comum.
type querier = executor
