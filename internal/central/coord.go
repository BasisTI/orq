package central

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Coordenador é um agente que conduz ondas, registrado com o pane/terminal onde roda.
type Coordenador struct {
	Nome                 string  `json:"nome"`
	PaneID               *string `json:"pane_id"`
	WorkspaceID          *string `json:"workspace_id"`
	ProjetoPadrao        *string `json:"projeto_padrao"`
	Modelo               *string `json:"modelo"`
	Esforco              *string `json:"esforco"`
	Runtime              string  `json:"runtime,omitempty"`
	CanalRuntime         string  `json:"canal_runtime,omitempty"`
	CoreID               string  `json:"core_id,omitempty"`
	InstanciaReceptorID  string  `json:"instancia_receptor_id,omitempty"`
	InstanciaFingerprint string  `json:"instancia_fingerprint,omitempty"`
	VinculoInstanciaID   *int64  `json:"vinculo_instancia_id,omitempty"`
	RegistradoEm         string  `json:"registrado_em"`
}

// Registro são os dados de `orq coord registrar`; campo vazio mantém o valor gravado.
type Registro struct {
	Nome, Pane, Workspace, Projeto, Modelo, Esforco string
	Runtime                                         string `json:"runtime,omitempty"`
	CanalRuntime                                    string `json:"canal_runtime,omitempty"`
	CoreID                                          string `json:"core_id,omitempty"`
	InstanciaReceptorID                             string `json:"instancia_receptor_id,omitempty"`
	InstanciaFingerprint                            string `json:"instancia_fingerprint,omitempty"`
}

// RegistrarCoord cria ou atualiza um coordenador. O pane fica com um coordenador só dentro do
// mesmo domínio de sessão (maquina, runtime, canal_runtime, core_id, pane_id): quem o tinha antes
// nesse domínio perde o vínculo, e o evento conta de quem ele saiu. O que o registro não informa
// se mantém (sem fallback implícito para 'herdr' em registros herdr-core), salvo o pane e o
// workspace quando outra pessoa assume o nome: esses são da anterior.
func (s *Store) RegistrarCoord(ctx context.Context, r Registro) (Coordenador, error) {
	nome := strings.TrimSpace(r.Nome)
	if nome == "" || temControle(nome) {
		return Coordenador{}, uso("nome de coordenador vazio ou com caractere de controle", "use um nome curto, ex. assistente")
	}
	if temControle(r.Pane) || temControle(r.Workspace) || temControle(r.CoreID) || temControle(r.InstanciaReceptorID) {
		return Coordenador{}, uso("pane, workspace, core_id ou receptor com caractere de controle", "")
	}
	rtNorm, err := NormalizarRuntime(r.Runtime)
	if err != nil {
		return Coordenador{}, err
	}
	canalNorm, err := NormalizarCanalRuntime(r.CanalRuntime)
	if err != nil {
		return Coordenador{}, err
	}
	r.Runtime = rtNorm
	r.CanalRuntime = canalNorm
	r.CoreID = strings.TrimSpace(r.CoreID)
	r.InstanciaReceptorID = strings.TrimSpace(r.InstanciaReceptorID)
	r.InstanciaFingerprint = strings.TrimSpace(r.InstanciaFingerprint)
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
	err = s.escrever(ctx, func(tx *tx) error {
		if err := coordenadorLivre(ctx, tx, nome); err != nil {
			return err
		}
		detalhe := map[string]any{}
		if err := s.vincularCoord(ctx, tx, nome, r, projeto, detalhe); err != nil {
			return err
		}
		var err error
		c, err = s.coordPorNome(ctx, tx, nome)
		if err != nil {
			return err
		}
		detalhe["pane_id"], detalhe["workspace_id"], detalhe["projeto_padrao"] = c.PaneID, c.WorkspaceID, c.ProjetoPadrao
		if c.Runtime != "" {
			detalhe["runtime"] = c.Runtime
		}
		if c.CoreID != "" {
			detalhe["core_id"] = c.CoreID
		}
		if c.VinculoInstanciaID != nil {
			detalhe["vinculo_instancia_id"] = *c.VinculoInstanciaID
		}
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

// vincularCoord grava o registro. O pane, o workspace e o domínio da sessão são de cada máquina
// (coordenador_maquina); os de coordenador são os do registro mais recente. Cada atualização gera
// uma versão imutável em coordenador_vinculo_instancia preservando versões referenciadas por ondas.
func (s *Store) vincularCoord(ctx context.Context, tx *tx, nome string, r Registro, projeto string, detalhe map[string]any) error {
	if s.ultima < 37 {
		return s.vincularCoordLegado(ctx, tx, nome, r, projeto, detalhe)
	}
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

	// Lê o vínculo atual do coordenador nesta máquina (ou na tabela base se m == 0)
	// para preservar runtime/canal/core em atualizações parciais sem fallback para 'herdr' (A4).
	var rtAtual, canalAtual, coreAtual, receptorAtual, fpAtual string
	var paneAtual, wsAtual *string
	var vinculoAtual *int64
	temAnterior := false
	if !trocouDePessoa {
		if m > 0 {
			err = tx.QueryRowContext(ctx, `SELECT runtime, canal_runtime, core_id, pane_id, workspace_id, instancia_receptor_id, instancia_fingerprint, vinculo_instancia_id
				FROM coordenador_maquina WHERE coordenador = ? AND maquina_id = ?`, nome, m).
				Scan(&rtAtual, &canalAtual, &coreAtual, &paneAtual, &wsAtual, &receptorAtual, &fpAtual, &vinculoAtual)
			if err == nil {
				temAnterior = true
			} else if !semLinha(err) {
				return err
			}
		}
		if !temAnterior {
			err = tx.QueryRowContext(ctx, `SELECT runtime, canal_runtime, core_id, pane_id, workspace_id, instancia_receptor_id, instancia_fingerprint, vinculo_instancia_id
				FROM coordenador WHERE nome = ?`, nome).
				Scan(&rtAtual, &canalAtual, &coreAtual, &paneAtual, &wsAtual, &receptorAtual, &fpAtual, &vinculoAtual)
			if err == nil {
				temAnterior = true
			} else if !semLinha(err) {
				return err
			}
		}
	}

	// Resolve o runtime efetivo sem fallback implícito para 'herdr' em registros herdr-core (A4).
	rtEfetivo := r.Runtime
	if rtEfetivo == "" {
		if temAnterior && rtAtual != "" {
			rtEfetivo = rtAtual
		} else {
			rtEfetivo = RuntimeHerdr
		}
	}
	if rtEfetivo == RuntimeHerdrCore || (temAnterior && rtAtual == RuntimeHerdrCore) {
		if err := exigirAPIDesktop(ctx, "RegistrarCoord"); err != nil {
			return err
		}
	}
	// Bloqueia troca de runtime quando há onda aberta neste coordenador/máquina.
	if temAnterior && rtAtual != "" && rtEfetivo != rtAtual {
		var ondasAbertas int
		if m > 0 {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM onda WHERE coordenador = ? AND encerrada_em IS NULL AND COALESCE(maquina_id, 0) = ?`, nome, m).Scan(&ondasAbertas); err != nil {
				return err
			}
		} else {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM onda WHERE coordenador = ? AND encerrada_em IS NULL`, nome).Scan(&ondasAbertas); err != nil {
				return err
			}
		}
		if ondasAbertas > 0 {
			return conflito("runtime_travado",
				fmt.Sprintf("não é possível trocar o runtime do coordenador %s de %s para %s com %d onda(s) aberta(s)", nome, rtAtual, rtEfetivo, ondasAbertas),
				"encerre as ondas abertas deste coordenador antes de migrar o runtime")
		}
	}

	canalEfetivo := canalAtual
	if r.CanalRuntime != "" || (temAnterior && rtEfetivo != rtAtual) {
		canalEfetivo = r.CanalRuntime
	}
	coreEfetivo := coreAtual
	if r.CoreID != "" || (temAnterior && rtEfetivo != rtAtual) {
		coreEfetivo = r.CoreID
	}
	// S10: ao mudar endereço, core, canal ou runtime sem informar --receptor, NUNCA herdar
	// instancia_receptor_id nem instancia_fingerprint do vínculo anterior (preserva vínculo antigo
	// intacto para ondas abertas e cria vínculo limpo para o novo destino).
	mudouDestino := (temAnterior && rtEfetivo != rtAtual) ||
		(r.Pane != "" && (paneAtual == nil || *paneAtual != r.Pane)) ||
		(r.CoreID != "" && r.CoreID != coreAtual) ||
		(r.CanalRuntime != "" && r.CanalRuntime != canalAtual)
	receptorEfetivo := receptorAtual
	if r.InstanciaReceptorID != "" {
		receptorEfetivo = r.InstanciaReceptorID
	} else if mudouDestino {
		receptorEfetivo = ""
	}
	fpEfetivo := fpAtual
	if r.InstanciaFingerprint != "" {
		fpEfetivo = r.InstanciaFingerprint
	} else if mudouDestino {
		fpEfetivo = ""
	}
	paneEfetivo := paneAtual
	if r.Pane != "" {
		p := r.Pane
		paneEfetivo = &p
	}
	wsEfetivo := wsAtual
	if r.Workspace != "" {
		w := r.Workspace
		wsEfetivo = &w
	}

	if trocouDePessoa {
		if _, err := tx.ExecContext(ctx, `DELETE FROM coordenador_maquina WHERE coordenador = ?`, nome); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL, workspace_id = NULL, maquina_id = NULL, runtime = ?, canal_runtime = '', core_id = '', instancia_receptor_id = '', instancia_fingerprint = '', vinculo_instancia_id = NULL WHERE nome = ?`, RuntimeHerdr, nome); err != nil {
			return err
		}
		paneEfetivo = nil
		if r.Pane != "" {
			p := r.Pane
			paneEfetivo = &p
		}
		wsEfetivo = nil
		if r.Workspace != "" {
			w := r.Workspace
			wsEfetivo = &w
		}
		canalEfetivo = r.CanalRuntime
		coreEfetivo = r.CoreID
		receptorEfetivo = r.InstanciaReceptorID
		fpEfetivo = r.InstanciaFingerprint
		vinculoAtual = nil
	}

	// Desvinculação estritamente qualificada pelo domínio da sessão (A4):
	// dois cores com o mesmo endereço t7 na mesma máquina não se apagam mutuamente.
	if r.Pane != "" {
		var outro string
		err := tx.QueryRowContext(ctx, `SELECT nome FROM coordenador
				WHERE pane_id = ? AND COALESCE(maquina_id, 0) = ? AND runtime = ? AND canal_runtime = ? AND core_id = ? AND nome <> ?
			UNION SELECT coordenador FROM coordenador_maquina
				WHERE pane_id = ? AND maquina_id = ? AND runtime = ? AND canal_runtime = ? AND core_id = ? AND coordenador <> ?
			LIMIT 1`,
			r.Pane, m, rtEfetivo, canalEfetivo, coreEfetivo, nome,
			r.Pane, m, rtEfetivo, canalEfetivo, coreEfetivo, nome).Scan(&outro)
		switch {
		case err == nil:
			detalhe["pane_liberado_de"] = outro
			if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL
				WHERE pane_id = ? AND COALESCE(maquina_id, 0) = ? AND runtime = ? AND canal_runtime = ? AND core_id = ? AND nome <> ?`,
				r.Pane, m, rtEfetivo, canalEfetivo, coreEfetivo, nome); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE coordenador_maquina SET pane_id = NULL
				WHERE pane_id = ? AND maquina_id = ? AND runtime = ? AND canal_runtime = ? AND core_id = ? AND coordenador <> ?`,
				r.Pane, m, rtEfetivo, canalEfetivo, coreEfetivo, nome); err != nil {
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

	// Gera uma nova versão imutável de vínculo sempre que há alteração de identidade/domínio
	// ou primeiro registro com pane/runtime herdr-core (A1 / R2 #1).
	vinculoID := vinculoAtual
	paneStr := ""
	if paneEfetivo != nil {
		paneStr = *paneEfetivo
	}
	mudouVinculo := vinculoAtual == nil ||
		!temAnterior ||
		r.Pane != "" ||
		r.Runtime != "" ||
		r.CanalRuntime != "" ||
		r.CoreID != "" ||
		r.InstanciaReceptorID != "" ||
		r.InstanciaFingerprint != "" ||
		trocouDePessoa
	if mudouVinculo && (paneStr != "" || rtEfetivo == RuntimeHerdrCore || receptorEfetivo != "" || coreEfetivo != "") {
		novoID, err := s.criarVinculoInstancia(ctx, tx, VinculoInstancia{
			Coordenador:          nome,
			DonoID:               quem.ID,
			MaquinaID:            m,
			Runtime:              rtEfetivo,
			CanalRuntime:         canalEfetivo,
			CoreID:               coreEfetivo,
			PaneID:               paneStr,
			WorkspaceID:          wsEfetivo,
			InstanciaReceptorID:  receptorEfetivo,
			InstanciaFingerprint: fpEfetivo,
		})
		if err != nil {
			return err
		}
		vinculoID = &novoID
	}

	if m == 0 {
		_, err = tx.ExecContext(ctx, `UPDATE coordenador
			SET maquina_id = CASE WHEN CAST(? AS TEXT) IS NULL THEN maquina_id END,
			    pane_id = ?, workspace_id = ?, runtime = ?, canal_runtime = ?, core_id = ?,
			    instancia_receptor_id = ?, instancia_fingerprint = ?, vinculo_instancia_id = ?
			WHERE nome = ?`,
			nulo(r.Pane), paneEfetivo, wsEfetivo, rtEfetivo, canalEfetivo, coreEfetivo, receptorEfetivo, fpEfetivo, vinculoID, nome)
		return err
	}
	var pane, workspace *string
	if err := tx.QueryRowContext(ctx, `INSERT INTO coordenador_maquina
		(coordenador, maquina_id, pane_id, workspace_id, runtime, canal_runtime, core_id, instancia_receptor_id, instancia_fingerprint, vinculo_instancia_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (coordenador, maquina_id) DO UPDATE SET
		  pane_id = excluded.pane_id,
		  workspace_id = excluded.workspace_id,
		  runtime = excluded.runtime,
		  canal_runtime = excluded.canal_runtime,
		  core_id = excluded.core_id,
		  instancia_receptor_id = excluded.instancia_receptor_id,
		  instancia_fingerprint = excluded.instancia_fingerprint,
		  vinculo_instancia_id = excluded.vinculo_instancia_id
		RETURNING pane_id, workspace_id`,
		nome, m, paneEfetivo, wsEfetivo, rtEfetivo, canalEfetivo, coreEfetivo, receptorEfetivo, fpEfetivo, vinculoID).Scan(&pane, &workspace); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE coordenador
		SET pane_id = ?, workspace_id = ?, maquina_id = ?, runtime = ?, canal_runtime = ?, core_id = ?,
		    instancia_receptor_id = ?, instancia_fingerprint = ?, vinculo_instancia_id = ?
		WHERE nome = ?`,
		pane, workspace, m, rtEfetivo, canalEfetivo, coreEfetivo, receptorEfetivo, fpEfetivo, vinculoID, nome)
	return err
}

// vincularCoordLegado preserva compatibilidade quando OpenCom roda com migrations filtradas (< 32).
func (s *Store) vincularCoordLegado(ctx context.Context, tx *tx, nome string, r Registro, projeto string, detalhe map[string]any) error {
	m, err := s.maquinaID(ctx, tx)
	if err != nil {
		return err
	}
	quem, _ := UsuarioDoContexto(ctx)
	var anterior *string
	if err := tx.QueryRowContext(ctx, `SELECT registrado_por FROM coordenador WHERE nome = ?`, nome).Scan(&anterior); err != nil && !semLinha(err) {
		return err
	}
	if anterior != nil && quem.ID != "" && *anterior != quem.ID {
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

// Resolucao diz de onde tirar o coordenador corrente, em ordem: flag, $ORQ_COORD e o pane/terminal.
type Resolucao struct {
	Flag, EnvCoord, EnvPane string
	EnvRuntime              string `json:"env_runtime,omitempty"`
	EnvCanal                string `json:"env_canal,omitempty"`
	EnvCoreID               string `json:"env_core_id,omitempty"`
}

// ResolverCoord acha o coordenador corrente pela flag --coord, por $ORQ_COORD ou pelo
// pane/terminal registrado (qualificado por runtime/canal/core quando informado).
func (s *Store) ResolverCoord(ctx context.Context, r Resolucao) (Coordenador, error) {
	var c Coordenador
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		c, err = s.resolverCoord(ctx, tx, r)
		return err
	})
	return c, err
}

func (s *Store) resolverCoord(ctx context.Context, q querier, r Resolucao) (Coordenador, error) {
	registrar := "registre com orq coord registrar <nome> --modelo <id>"
	for _, nome := range []string{r.Flag, r.EnvCoord} {
		if nome == "" {
			continue
		}
		c, err := s.coordVisivel(ctx, q, "nome", nome)
		if semLinha(err) {
			return c, naoEncontrado("coordenador "+nome+" não registrado", registrar)
		}
		return c, err
	}
	if r.EnvPane != "" {
		c, err := s.coordVisivelPorSessao(ctx, q, r.EnvPane, r.EnvRuntime, r.EnvCanal, r.EnvCoreID)
		if semLinha(err) {
			return c, &output.Error{Code: "coord_nao_resolvido", Cause: "nenhum coordenador registrado no pane " + r.EnvPane, Recovery: registrar + " neste pane, ou passe --coord", Exit: output.ExitUsage}
		}
		return c, err
	}
	return Coordenador{}, &output.Error{Code: "coord_nao_resolvido", Cause: "coordenador não informado", Recovery: "passe --coord <nome>, defina ORQ_COORD ou rode dentro de um pane/terminal registrado", Exit: output.ExitUsage}
}

// ListarCoords devolve os coordenadores em ordem de nome.
func (s *Store) ListarCoords(ctx context.Context) ([]Coordenador, error) {
	var cs []Coordenador
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		cs, err = s.listarCoords(ctx, tx)
		return err
	})
	return cs, err
}

const colsCoord = `nome, pane_id, workspace_id, projeto_padrao, modelo, esforco, runtime, canal_runtime, core_id, instancia_receptor_id, instancia_fingerprint, vinculo_instancia_id, registrado_em`
const colsCoordLegado = `nome, pane_id, workspace_id, projeto_padrao, modelo, esforco, 'herdr', '', '', '', '', NULL::BIGINT, registrado_em`

func (s *Store) colsCoordSQL() string {
	if s.ultima < 37 {
		return colsCoordLegado
	}
	return colsCoord
}

func (s *Store) listarCoords(ctx context.Context, q querier) ([]Coordenador, error) {
	tabela, err := s.tabelaCoord(ctx, q)
	if err != nil {
		return nil, err
	}
	filtro, args := condicaoCoord(ctx)
	rows, err := q.QueryContext(ctx, `SELECT `+s.colsCoordSQL()+` FROM `+tabela+` WHERE TRUE`+filtro+` ORDER BY nome`, args...)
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

// tabelaCoord é o coordenador como a máquina que fala o vê: com o pane, workspace e domínio da
// sessão dela. O que foi registrado sem máquina vale em qualquer uma. Sem máquina no contexto, é a tabela.
func (s *Store) tabelaCoord(ctx context.Context, q querier) (string, error) {
	m, err := maquinaLida(ctx, q)
	if err != nil || m == 0 {
		return "coordenador", err
	}
	daqui := func(coluna string) string {
		return `CASE WHEN cm.maquina_id IS NOT NULL THEN cm.` + coluna + ` WHEN c.maquina_id IS NULL THEN c.` + coluna + ` END AS ` + coluna
	}
	if s.ultima < 37 {
		return `(SELECT c.nome, ` + daqui("pane_id") + `, ` + daqui("workspace_id") + `, c.projeto_padrao, c.modelo, c.esforco, c.registrado_em, c.registrado_por
			FROM coordenador c LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = ` + strconv.FormatInt(m, 10) + `) AS coordenador`, nil
	}
	daquiTexto := func(coluna, padrao string) string {
		return `CASE WHEN cm.maquina_id IS NOT NULL THEN cm.` + coluna + ` WHEN c.maquina_id IS NULL THEN c.` + coluna + ` ELSE '` + padrao + `' END AS ` + coluna
	}
	return `(SELECT c.nome, ` + daqui("pane_id") + `, ` + daqui("workspace_id") + `, c.projeto_padrao, c.modelo, c.esforco, ` +
		daquiTexto("runtime", RuntimeHerdr) + `, ` +
		daquiTexto("canal_runtime", "") + `, ` +
		daquiTexto("core_id", "") + `, ` +
		daquiTexto("instancia_receptor_id", "") + `, ` +
		daquiTexto("instancia_fingerprint", "") + `, ` +
		daqui("vinculo_instancia_id") + `, c.registrado_em, c.registrado_por
		FROM coordenador c LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = ` + strconv.FormatInt(m, 10) + `) AS coordenador`, nil
}

func (s *Store) coordPorNome(ctx context.Context, q querier, nome string) (Coordenador, error) {
	tabela, err := s.tabelaCoord(ctx, q)
	if err != nil {
		return Coordenador{}, err
	}
	return scanCoord(q.QueryRowContext(ctx, `SELECT `+s.colsCoordSQL()+` FROM `+tabela+` WHERE nome = ?`, nome))
}

// coordVisivel é o coordenador pela coluna (nome ou pane_id), se quem pede o vê.
func (s *Store) coordVisivel(ctx context.Context, q querier, coluna, valor string) (Coordenador, error) {
	tabela, err := s.tabelaCoord(ctx, q)
	if err != nil {
		return Coordenador{}, err
	}
	filtro, extra := condicaoCoord(ctx)
	return scanCoord(q.QueryRowContext(ctx, `SELECT `+s.colsCoordSQL()+` FROM `+tabela+` WHERE `+coluna+` = ?`+filtro+` ORDER BY nome LIMIT 1`, append([]any{valor}, extra...)...))
}

func (s *Store) coordVisivelPorSessao(ctx context.Context, q querier, pane, runtime, canal, coreID string) (Coordenador, error) {
	tabela, err := s.tabelaCoord(ctx, q)
	if err != nil {
		return Coordenador{}, err
	}
	filtro, extra := condicaoCoord(ctx)
	where := `pane_id = ?`
	args := []any{pane}
	if s.ultima >= 37 {
		if strings.TrimSpace(runtime) != "" {
			where += ` AND runtime = ?`
			args = append(args, strings.TrimSpace(runtime))
		}
		if strings.TrimSpace(canal) != "" {
			where += ` AND canal_runtime = ?`
			args = append(args, strings.TrimSpace(canal))
		}
		if strings.TrimSpace(coreID) != "" {
			where += ` AND core_id = ?`
			args = append(args, strings.TrimSpace(coreID))
		}
	}
	args = append(args, extra...)
	rows, err := q.QueryContext(ctx, `SELECT `+s.colsCoordSQL()+` FROM `+tabela+` WHERE `+where+filtro+` ORDER BY nome LIMIT 2`, args...)
	if err != nil {
		return Coordenador{}, err
	}
	defer rows.Close()
	var achados []Coordenador
	for rows.Next() {
		c, err := scanCoord(rows)
		if err != nil {
			return Coordenador{}, err
		}
		achados = append(achados, c)
	}
	if err := rows.Err(); err != nil {
		return Coordenador{}, err
	}
	if len(achados) == 0 {
		return Coordenador{}, sql.ErrNoRows
	}
	if len(achados) > 1 {
		return Coordenador{}, conflito("sessao_ambigua",
			fmt.Sprintf("mais de um coordenador corresponde ao terminal %q (runtime=%q, canal=%q, core_id=%q)", pane, runtime, canal, coreID),
			"passe --coord explicitamente ou resolva o core_id ativo da sessão")
	}
	return achados[0], nil
}

type scanner interface{ Scan(...any) error }

func scanCoord(r scanner) (Coordenador, error) {
	var c Coordenador
	err := r.Scan(&c.Nome, &c.PaneID, &c.WorkspaceID, &c.ProjetoPadrao, &c.Modelo, &c.Esforco,
		&c.Runtime, &c.CanalRuntime, &c.CoreID, &c.InstanciaReceptorID, &c.InstanciaFingerprint, &c.VinculoInstanciaID, &c.RegistradoEm)
	return c, err
}

// querier é o que a conexão e a transação do pacote têm em comum.
type querier = executor
