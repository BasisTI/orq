package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// VersaoAPIWorker é a menor versão de API que suporta o registro e consulta de workers
// gerenciados pelos subcomandos `orq worker *` (US #192).
const VersaoAPIWorker = 29

// Backends suportados pelo contrato `orq worker *`.
const (
	BackendWorkerHerdr = "herdr"
	BackendWorkerHC    = "hc"
)

// WorkerSessao representa um worker registrado na Central para fallback guiado (Opção C)
// e observabilidade do ciclo de vida (US #192).
type WorkerSessao struct {
	ID            int64  `json:"id"`
	DonoID        string `json:"dono_id,omitempty"`
	MaquinaID     int64  `json:"maquina_id,omitempty"`
	OndaID        int64  `json:"onda_id,omitempty"`
	Nome          string `json:"nome"`
	Backend       string `json:"backend"`
	IDNativo      string `json:"id_nativo"`
	CoreID        string `json:"core_id,omitempty"`
	CanalRuntime  string `json:"canal_runtime,omitempty"`
	Sessao        string `json:"sessao,omitempty"`
	Estado        string `json:"estado"`
	Ativo         bool   `json:"ativo"`
	Harness       string `json:"harness,omitempty"`
	Modelo        string `json:"modelo,omitempty"`
	Esforco       string `json:"esforco,omitempty"`
	Papel         string `json:"papel,omitempty"`
	Alias         string `json:"alias,omitempty"`
	Familia       string `json:"familia,omitempty"`
	US            string `json:"us,omitempty"`
	Rodada        int    `json:"rodada,omitempty"`
	Rotulo        string `json:"rotulo,omitempty"`
	Tab           string `json:"tab,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	IniciadoEm    string `json:"iniciado_em"`
	AtualizadoEm  string `json:"atualizado_em"`
	EncerradoEm   string `json:"encerrado_em,omitempty"`
	UltimoEnvioEm string `json:"ultimo_envio_em,omitempty"`
	OciosoDesde   string `json:"ocioso_desde,omitempty"`
	DuracaoMs     int64  `json:"duracao_ms,omitempty"`
}

// WorkerRegistro é o pedido para registrar a abertura de um worker na Central.
type WorkerRegistro struct {
	OndaID       int64  `json:"onda_id,omitempty"`
	Nome         string `json:"nome"`
	Backend      string `json:"backend"`
	IDNativo     string `json:"id_nativo"`
	CoreID       string `json:"core_id,omitempty"`
	CanalRuntime string `json:"canal_runtime,omitempty"`
	Sessao       string `json:"sessao,omitempty"`
	Estado       string `json:"estado,omitempty"`
	Harness      string `json:"harness,omitempty"`
	Modelo       string `json:"modelo,omitempty"`
	Esforco      string `json:"esforco,omitempty"`
	Papel        string `json:"papel,omitempty"`
	Alias        string `json:"alias,omitempty"`
	Familia      string `json:"familia,omitempty"`
	US           string `json:"us,omitempty"`
	Rodada       int    `json:"rodada,omitempty"`
	Rotulo       string `json:"rotulo,omitempty"`
	Tab          string `json:"tab,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	IniciadoEm   string `json:"iniciado_em,omitempty"`
}

// WorkerAtualizacao atualiza o estado, metadados ou encerramento de um worker ativo.
type WorkerAtualizacao struct {
	OndaID        int64    `json:"onda_id,omitempty"`
	Nome          string   `json:"nome"`
	Backend       string   `json:"backend,omitempty"`
	IDNativo      string   `json:"id_nativo,omitempty"`
	Sessao        string   `json:"sessao,omitempty"`
	Estado        string   `json:"estado,omitempty"`
	Rotulo        string   `json:"rotulo,omitempty"`
	Ativo         *bool    `json:"ativo,omitempty"`
	Evento        string   `json:"evento,omitempty"` // enviar | estado | renomear | fechar
	UltimoEnvioEm string   `json:"ultimo_envio_em,omitempty"`
	OciosoDesde   string   `json:"ocioso_desde,omitempty"`
	EncerradoEm   string   `json:"encerrado_em,omitempty"`
	DuracaoMs     int64    `json:"duracao_ms,omitempty"`
	AtualizadoEm  string   `json:"atualizado_em,omitempty"`
	LimparOcioso  bool     `json:"limpar_ocioso,omitempty"`
	Sinal         string   `json:"sinal,omitempty"`
	LabelChaves   []string `json:"label_chaves,omitempty"`
}

// FiltroWorkerAtivo identifica um worker ativo para consulta (fallback Opção C).
type FiltroWorkerAtivo struct {
	Nome   string `json:"nome"`
	OndaID int64  `json:"onda_id,omitempty"`
}

// FiltroWorkers filtra a listagem de workers ativos.
type FiltroWorkers struct {
	OndaID  int64  `json:"onda_id,omitempty"`
	Backend string `json:"backend,omitempty"`
}

func normalizarBackendWorker(b string) (string, error) {
	switch strings.TrimSpace(b) {
	case BackendWorkerHerdr:
		return BackendWorkerHerdr, nil
	case BackendWorkerHC, RuntimeHerdrCore:
		return BackendWorkerHC, nil
	default:
		return "", uso(fmt.Sprintf("backend de worker %q inválido", b), "use herdr ou hc")
	}
}

func donoAtual(ctx context.Context) string {
	if u, ok := UsuarioDoContexto(ctx); ok {
		return u.ID
	}
	return ""
}

// RegistrarWorker grava um novo registro ativo de worker e desativa registros ativos
// anteriores do mesmo nome na mesma máquina/dono.
func (s *Store) RegistrarWorker(ctx context.Context, r WorkerRegistro) (WorkerSessao, error) {
	nome := strings.TrimSpace(r.Nome)
	if nome == "" {
		return WorkerSessao{}, uso("nome do worker obrigatório", "")
	}
	backend, err := normalizarBackendWorker(r.Backend)
	if err != nil {
		return WorkerSessao{}, err
	}
	idNativo := strings.TrimSpace(r.IDNativo)
	if idNativo == "" {
		return WorkerSessao{}, uso("id_nativo do worker obrigatório", "")
	}
	estado := strings.TrimSpace(r.Estado)
	if estado == "" {
		estado = "idle"
	}
	agora := strings.TrimSpace(r.IniciadoEm)
	if agora == "" {
		agora = s.agora()
	}

	var out WorkerSessao
	err = s.escrever(ctx, func(tx *tx) error {
		if r.OndaID > 0 {
			if err := operarOnda(ctx, tx, r.OndaID); err != nil {
				return err
			}
		}
		dono := donoAtual(ctx)
		maqID, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}

		// Desativa registros ativos anteriores com o mesmo nome neste escopo.
		_, err = tx.ExecContext(ctx, `UPDATE worker_sessao
			SET ativo = FALSE, atualizado_em = ?, encerrado_em = CASE WHEN encerrado_em = '' THEN ? ELSE encerrado_em END
			WHERE dono_id = ? AND maquina_id = ? AND nome = ? AND ativo = TRUE`,
			agora, agora, dono, maqID, nome)
		if err != nil {
			return err
		}

		var ondaNull sql.NullInt64
		if r.OndaID > 0 {
			ondaNull = sql.NullInt64{Int64: r.OndaID, Valid: true}
		}

		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO worker_sessao (
			dono_id, maquina_id, onda_id, nome, backend, id_nativo, core_id, canal_runtime,
			sessao, estado, ativo, harness, modelo, esforco, papel, alias, familia, us_ref,
			rodada, rotulo, tab, cwd, iniciado_em, atualizado_em
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`,
			dono, maqID, ondaNull,
			textoGuardavel(nome), backend, textoGuardavel(idNativo),
			textoGuardavel(strings.TrimSpace(r.CoreID)), textoGuardavel(strings.TrimSpace(r.CanalRuntime)),
			textoGuardavel(strings.TrimSpace(r.Sessao)), textoGuardavel(estado),
			textoGuardavel(strings.TrimSpace(r.Harness)), textoGuardavel(strings.TrimSpace(r.Modelo)),
			textoGuardavel(strings.TrimSpace(r.Esforco)), textoGuardavel(strings.TrimSpace(r.Papel)),
			textoGuardavel(strings.TrimSpace(r.Alias)), textoGuardavel(strings.TrimSpace(r.Familia)),
			textoGuardavel(strings.TrimSpace(r.US)), r.Rodada,
			textoGuardavel(strings.TrimSpace(r.Rotulo)), textoGuardavel(strings.TrimSpace(r.Tab)),
			textoGuardavel(strings.TrimSpace(r.Cwd)), agora, agora,
		).Scan(&id)
		if err != nil {
			return err
		}

		out = WorkerSessao{
			ID:           id,
			DonoID:       dono,
			MaquinaID:    maqID,
			OndaID:       r.OndaID,
			Nome:         nome,
			Backend:      backend,
			IDNativo:     idNativo,
			CoreID:       strings.TrimSpace(r.CoreID),
			CanalRuntime: strings.TrimSpace(r.CanalRuntime),
			Sessao:       strings.TrimSpace(r.Sessao),
			Estado:       estado,
			Ativo:        true,
			Harness:      strings.TrimSpace(r.Harness),
			Modelo:       strings.TrimSpace(r.Modelo),
			Esforco:      strings.TrimSpace(r.Esforco),
			Papel:        strings.TrimSpace(r.Papel),
			Alias:        strings.TrimSpace(r.Alias),
			Familia:      strings.TrimSpace(r.Familia),
			US:           strings.TrimSpace(r.US),
			Rodada:       r.Rodada,
			Rotulo:       strings.TrimSpace(r.Rotulo),
			Tab:          strings.TrimSpace(r.Tab),
			Cwd:          strings.TrimSpace(r.Cwd),
			IniciadoEm:   agora,
			AtualizadoEm: agora,
		}

		return s.registrar(ctx, tx, evento{
			ondaID: out.OndaID,
			tipo:   "worker.abrir",
			detalhe: map[string]any{
				"nome":    out.Nome,
				"backend": out.Backend,
				"harness": out.Harness,
				"modelo":  out.Modelo,
				"esforco": out.Esforco,
				"papel":   out.Papel,
				"alias":   out.Alias,
				"familia": out.Familia,
				"us":      out.US,
				"rodada":  out.Rodada,
				"rotulo":  out.Rotulo,
			},
		})
	})
	return out, err
}

// AtualizarWorker atualiza o registro ativo mais recente de um worker na Central.
func (s *Store) AtualizarWorker(ctx context.Context, u WorkerAtualizacao) (WorkerSessao, error) {
	nome := strings.TrimSpace(u.Nome)
	if nome == "" {
		return WorkerSessao{}, uso("nome do worker obrigatório", "")
	}
	agora := strings.TrimSpace(u.AtualizadoEm)
	if agora == "" {
		agora = s.agora()
	}

	var out WorkerSessao
	err := s.escrever(ctx, func(tx *tx) error {
		if u.OndaID > 0 {
			if err := operarOnda(ctx, tx, u.OndaID); err != nil {
				return err
			}
		}
		dono := donoAtual(ctx)
		maqID, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}

		w, err := buscarWorkerAtivoTx(ctx, tx, dono, maqID, nome, u.OndaID)
		if err != nil {
			return err
		}
		if w == nil {
			return naoEncontrado(fmt.Sprintf("worker %q não encontrado na Central", nome), "")
		}

		if strings.TrimSpace(u.Backend) != "" {
			if nb, errB := normalizarBackendWorker(u.Backend); errB == nil {
				w.Backend = nb
			}
		}
		if strings.TrimSpace(u.IDNativo) != "" {
			w.IDNativo = strings.TrimSpace(u.IDNativo)
		}
		if strings.TrimSpace(u.Sessao) != "" {
			w.Sessao = strings.TrimSpace(u.Sessao)
		}
		if strings.TrimSpace(u.Estado) != "" {
			w.Estado = strings.TrimSpace(u.Estado)
		}
		if strings.TrimSpace(u.Rotulo) != "" {
			w.Rotulo = strings.TrimSpace(u.Rotulo)
		}
		if strings.TrimSpace(u.UltimoEnvioEm) != "" {
			w.UltimoEnvioEm = strings.TrimSpace(u.UltimoEnvioEm)
		}
		if u.LimparOcioso || (strings.TrimSpace(u.Estado) != "" && strings.TrimSpace(u.Estado) != "idle") {
			w.OciosoDesde = ""
		} else if strings.TrimSpace(u.OciosoDesde) != "" && w.OciosoDesde == "" {
			w.OciosoDesde = strings.TrimSpace(u.OciosoDesde)
		}
		if u.Ativo != nil {
			w.Ativo = *u.Ativo
		}
		if strings.TrimSpace(u.EncerradoEm) != "" {
			w.EncerradoEm = strings.TrimSpace(u.EncerradoEm)
		} else if !w.Ativo && w.EncerradoEm == "" {
			w.EncerradoEm = agora
		}
		if u.Evento == "fechar" || !w.Ativo {
			if u.DuracaoMs > 0 {
				w.DuracaoMs = u.DuracaoMs
			} else if w.IniciadoEm != "" && w.EncerradoEm != "" {
				if tIni, err1 := time.Parse(time.RFC3339, w.IniciadoEm); err1 == nil {
					if tFim, err2 := time.Parse(time.RFC3339, w.EncerradoEm); err2 == nil && !tFim.Before(tIni) {
						w.DuracaoMs = tFim.Sub(tIni).Milliseconds()
					}
				}
			}
		}
		w.AtualizadoEm = agora

		_, err = tx.ExecContext(ctx, `UPDATE worker_sessao
			SET backend = ?, id_nativo = ?, sessao = ?, estado = ?, ativo = ?, rotulo = ?,
			    atualizado_em = ?, encerrado_em = ?, ultimo_envio_em = ?, ocioso_desde = ?, duracao_ms = ?
			WHERE id = ?`,
			w.Backend, textoGuardavel(w.IDNativo), textoGuardavel(w.Sessao), textoGuardavel(w.Estado),
			w.Ativo, textoGuardavel(w.Rotulo), w.AtualizadoEm, w.EncerradoEm,
			w.UltimoEnvioEm, w.OciosoDesde, w.DuracaoMs, w.ID)
		if err != nil {
			return err
		}
		out = *w

		switch strings.TrimSpace(u.Evento) {
		case "enviar":
			return s.registrar(ctx, tx, evento{
				ondaID: w.OndaID,
				tipo:   "worker.enviar",
				detalhe: map[string]any{
					"nome":       w.Nome,
					"backend":    w.Backend,
					"sinal":      strings.TrimSpace(u.Sinal),
					"duracao_ms": u.DuracaoMs,
				},
			})
		case "fechar":
			return s.registrar(ctx, tx, evento{
				ondaID: w.OndaID,
				tipo:   "worker.fechar",
				detalhe: map[string]any{
					"nome":       w.Nome,
					"backend":    w.Backend,
					"estado":     w.Estado,
					"duracao_ms": w.DuracaoMs,
				},
			})
		case "renomear":
			return s.registrar(ctx, tx, evento{
				ondaID: w.OndaID,
				tipo:   "worker.renomear",
				detalhe: map[string]any{
					"nome":    w.Nome,
					"backend": w.Backend,
					"rotulo":  w.Rotulo,
				},
			})
		}
		return nil
	})
	return out, err
}

// ConsultarWorkerAtivo busca o registro ativo exato de um worker para resolução/fallback (Opção C),
// sempre restrito ao dono e à máquina local (máquina sem registro nunca lê workers de outra máquina).
func (s *Store) ConsultarWorkerAtivo(ctx context.Context, f FiltroWorkerAtivo) (*WorkerSessao, error) {
	nome := strings.TrimSpace(f.Nome)
	if nome == "" {
		return nil, uso("nome do worker obrigatório", "")
	}
	ctxLocal := soProprias(ctx)
	var out *WorkerSessao
	err := s.ler(ctxLocal, func(tx *tx) error {
		if f.OndaID > 0 {
			if _, err := verOndaID(ctxLocal, tx, f.OndaID); err != nil {
				return err
			}
		}
		dono, restrito := recorte(ctxLocal)
		if !restrito {
			dono = donoAtual(ctxLocal)
		}
		maqID, err := maquinaLida(ctxLocal, tx)
		if err != nil {
			return err
		}
		if maqID == semRegistro {
			return nil
		}
		w, err := buscarWorkerAtivoTx(ctxLocal, tx, dono, maqID, nome, f.OndaID)
		if err != nil {
			return err
		}
		out = w
		return nil
	})
	return out, err
}

// ListarWorkersAtivos devolve todos os workers ativos no escopo do usuário/máquina local/onda/backend.
func (s *Store) ListarWorkersAtivos(ctx context.Context, f FiltroWorkers) ([]WorkerSessao, error) {
	ctxLocal := soProprias(ctx)
	var out []WorkerSessao
	err := s.ler(ctxLocal, func(tx *tx) error {
		if f.OndaID > 0 {
			if _, err := verOndaID(ctxLocal, tx, f.OndaID); err != nil {
				return err
			}
		}
		maqID, err := maquinaLida(ctxLocal, tx)
		if err != nil {
			return err
		}
		if maqID == semRegistro {
			return nil
		}
		query := `SELECT id, dono_id, maquina_id, COALESCE(onda_id, 0), nome, backend, id_nativo,
			core_id, canal_runtime, sessao, estado, ativo, harness, modelo, esforco, papel,
			alias, familia, us_ref, rodada, rotulo, tab, cwd, iniciado_em, atualizado_em,
			encerrado_em, ultimo_envio_em, ocioso_desde, duracao_ms
			FROM worker_sessao WHERE ativo = TRUE`
		var args []any
		if cond, cargs := condicaoDono(ctxLocal, "dono_id"); cond != "" {
			query += cond
			args = append(args, cargs...)
		}
		if maqID > 0 {
			query += " AND maquina_id = ?"
			args = append(args, maqID)
		}
		if f.OndaID > 0 {
			query += " AND onda_id = ?"
			args = append(args, f.OndaID)
		}
		if b := strings.TrimSpace(f.Backend); b != "" {
			nb, errB := normalizarBackendWorker(b)
			if errB != nil {
				return errB
			}
			query += " AND backend = ?"
			args = append(args, nb)
		}
		query += " ORDER BY id DESC"

		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			w, err := scanWorkerSessao(rows)
			if err != nil {
				return err
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}

func buscarWorkerAtivoTx(ctx context.Context, q querier, dono string, maqID int64, nome string, ondaID int64) (*WorkerSessao, error) {
	query := `SELECT id, dono_id, maquina_id, COALESCE(onda_id, 0), nome, backend, id_nativo,
		core_id, canal_runtime, sessao, estado, ativo, harness, modelo, esforco, papel,
		alias, familia, us_ref, rodada, rotulo, tab, cwd, iniciado_em, atualizado_em,
		encerrado_em, ultimo_envio_em, ocioso_desde, duracao_ms
		FROM worker_sessao WHERE ativo = TRUE AND nome = ?`
	args := []any{nome}
	if dono != "" {
		query += " AND dono_id = ?"
		args = append(args, dono)
	}
	if maqID > 0 {
		query += " AND maquina_id = ?"
		args = append(args, maqID)
	}
	if ondaID > 0 {
		query += " AND onda_id = ?"
		args = append(args, ondaID)
	}
	query += " ORDER BY id DESC LIMIT 1"
	row := q.QueryRowContext(ctx, query, args...)
	w, err := scanWorkerSessaoRow(row)
	if semLinha(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func scanWorkerSessao(rows *sql.Rows) (WorkerSessao, error) {
	var w WorkerSessao
	err := rows.Scan(
		&w.ID, &w.DonoID, &w.MaquinaID, &w.OndaID, &w.Nome, &w.Backend, &w.IDNativo,
		&w.CoreID, &w.CanalRuntime, &w.Sessao, &w.Estado, &w.Ativo, &w.Harness, &w.Modelo,
		&w.Esforco, &w.Papel, &w.Alias, &w.Familia, &w.US, &w.Rodada, &w.Rotulo, &w.Tab,
		&w.Cwd, &w.IniciadoEm, &w.AtualizadoEm, &w.EncerradoEm, &w.UltimoEnvioEm,
		&w.OciosoDesde, &w.DuracaoMs,
	)
	return w, err
}

func scanWorkerSessaoRow(row *sql.Row) (WorkerSessao, error) {
	var w WorkerSessao
	err := row.Scan(
		&w.ID, &w.DonoID, &w.MaquinaID, &w.OndaID, &w.Nome, &w.Backend, &w.IDNativo,
		&w.CoreID, &w.CanalRuntime, &w.Sessao, &w.Estado, &w.Ativo, &w.Harness, &w.Modelo,
		&w.Esforco, &w.Papel, &w.Alias, &w.Familia, &w.US, &w.Rodada, &w.Rotulo, &w.Tab,
		&w.Cwd, &w.IniciadoEm, &w.AtualizadoEm, &w.EncerradoEm, &w.UltimoEnvioEm,
		&w.OciosoDesde, &w.DuracaoMs,
	)
	return w, err
}
