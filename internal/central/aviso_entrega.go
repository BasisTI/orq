package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Status duráveis de entrega/consumo de um aviso (US #158 C4).
const (
	StatusAvisoPendente      = "pendente"
	StatusAvisoReservada     = "reservada"
	StatusAvisoEntregue      = "entregue"
	StatusAvisoIncerta       = "incerta"
	StatusAvisoConsumida     = "consumida"
	StatusAvisoFalhaPreEnvio = "falha_pre_envio"
)

// Tipos de efeito distintos (nunca colidem entre pergunta inicial, resposta e resumo).
const (
	TipoEfeitoPerguntaInicial   = "pergunta_inicial"
	TipoEfeitoRespostaPendencia = "resposta_pendencia"
	TipoEfeitoRespostaItem      = "resposta_item"
	TipoEfeitoResumoMudanca     = "resumo_mudanca"
)

// TTLReservaAvisoPadrao é o prazo após o qual uma reserva abandonada (queda antes do envio)
// pode ser recuperada por outro emissor (S4).
const TTLReservaAvisoPadrao = 2 * time.Minute

// ChaveAvisoEntrega descreve a identidade durável de um efeito a entregar/consumir.
type ChaveAvisoEntrega struct {
	Chave       string         `json:"chave"`
	OndaID      int64          `json:"onda_id"`
	Projeto     string         `json:"projeto"`
	Ref         int            `json:"ref"`
	Coordenador string         `json:"coordenador"`
	TipoEfeito  string         `json:"tipo_efeito"`
	Referencia  string         `json:"referencia"`
	Versao      int            `json:"versao"`
	TipoAviso   string         `json:"tipo_aviso,omitempty"` // abertura | resposta
	PendNumero  int            `json:"pend_numero,omitempty"`
	ItensVersao map[string]int `json:"itens_versao,omitempty"` // B5: item_codigo -> resposta_versao entregue
}

// AvisoEntrega é o registro persistido na tabela aviso_entrega.
type AvisoEntrega struct {
	Chave        string  `json:"chave"`
	OndaID       int64   `json:"onda_id"`
	Projeto      string  `json:"projeto"`
	Ref          int     `json:"ref"`
	Coordenador  string  `json:"coordenador"`
	MaquinaID    *int64  `json:"maquina_id,omitempty"`
	TipoEfeito   string  `json:"tipo_efeito"`
	Referencia   string  `json:"referencia"`
	Versao       int     `json:"versao"`
	Status       string  `json:"status"`
	Emissor      *string `json:"emissor,omitempty"`
	ReservadaEm  *string `json:"reservada_em,omitempty"`
	EntregueEm   *string `json:"entregue_em,omitempty"`
	ConsumidaEm  *string `json:"consumida_em,omitempty"`
	ConsumidaPor *string `json:"consumida_por,omitempty"`
	MotivoErro   *string `json:"motivo_erro,omitempty"`
	AtualizadaEm string  `json:"atualizada_em"`
}

// ChaveDuravelAviso constrói a chave estável por destinatário, tipo de efeito, referência e versão
// (incluindo versão por item em lotes — B5).
func ChaveDuravelAviso(a Aviso) string {
	efeito := TipoEfeitoPerguntaInicial
	if a.Tipo == AvisoResposta {
		if a.Pendencia.EhLote {
			efeito = TipoEfeitoRespostaItem
			var partes []string
			for _, it := range a.Pendencia.Itens {
				if it.RespostaVersao > it.AvisadaVersao {
					partes = append(partes, fmt.Sprintf("%s:v%d", it.Codigo, it.RespostaVersao))
				}
			}
			if len(partes) > 0 {
				return fmt.Sprintf("aviso:%s:%s:%s:%s", a.Coordenador, efeito, a.Pendencia.Chave, strings.Join(partes, ","))
			}
		} else {
			efeito = TipoEfeitoRespostaPendencia
		}
	}
	return fmt.Sprintf("aviso:%s:%s:%s:v%d", a.Coordenador, efeito, a.Pendencia.Chave, a.Pendencia.RespostaVersao)
}

func reservaExpirada(reservadaEm sql.NullString, agora string, ttl time.Duration) bool {
	if !reservadaEm.Valid || strings.TrimSpace(reservadaEm.String) == "" {
		return true
	}
	tRes, err1 := time.Parse(time.RFC3339, reservadaEm.String)
	tAgo, err2 := time.Parse(time.RFC3339, agora)
	if err1 != nil || err2 != nil {
		return false
	}
	return tAgo.Sub(tRes) >= ttl
}

// ReservarAvisos reivindica exclusivamente no Postgres um lote de avisos antes do envio ao Herdr.
// B2: isola estritamente por titular/US (nunca altera chave pertencente a outra US/onda).
// S4: recupera automaticamente reserva abandonada após TTLReservaAvisoPadrao.
func (s *Store) ReservarAvisos(ctx context.Context, emissor string, itens []ChaveAvisoEntrega) ([]ChaveAvisoEntrega, error) {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return nil, uso("emissor obrigatório para reservar avisos", "")
	}
	if len(itens) == 0 {
		return nil, nil
	}
	var reservadas []ChaveAvisoEntrega
	err := s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		var maqID *int64
		if ml, _, ok := maquinaDoContexto(ctx); ok && ml.Chave != "" {
			var mid int64
			if errM := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE chave = ? LIMIT 1`, ml.Chave).Scan(&mid); errM == nil && mid > 0 {
				maqID = &mid
			}
		}
		for _, it := range itens {
			alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
			if err != nil {
				return err
			}
			var stAtual, exProj string
			var exRef int
			var exOnda int64
			var emAtual, resEm sql.NullString
			errQ := tx.QueryRowContext(ctx, `SELECT status, emissor, reservada_em, projeto, ref, onda_id FROM aviso_entrega WHERE chave = ?`, it.Chave).
				Scan(&stAtual, &emAtual, &resEm, &exProj, &exRef, &exOnda)
			switch {
			case errQ == sql.ErrNoRows:
				if _, err := tx.ExecContext(ctx, `INSERT INTO aviso_entrega
					(chave, onda_id, projeto, ref, coordenador, maquina_id, tipo_efeito, referencia, versao, status, emissor, reservada_em, atualizada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					it.Chave, alvo.ondaID, alvo.Projeto, alvo.Ref, it.Coordenador, maqID, it.TipoEfeito, it.Referencia, it.Versao, StatusAvisoReservada, emissor, agora, agora); err != nil {
					return err
				}
				reservadas = append(reservadas, it)
			case errQ != nil:
				return errQ
			case exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID:
				// B2: chave pertence a outra US/titular — jamais ler ou alterar!
				return naoEncontrado("chave de aviso pertence a outro escopo", "")
			case stAtual == StatusAvisoPendente || stAtual == StatusAvisoFalhaPreEnvio:
				if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, emissor = ?, reservada_em = ?, motivo_erro = NULL, atualizada_em = ?
					WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
					StatusAvisoReservada, emissor, agora, agora, it.Chave, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
					return err
				}
				reservadas = append(reservadas, it)
			case stAtual == StatusAvisoReservada && reservaExpirada(resEm, agora, TTLReservaAvisoPadrao):
				// S4: expirar reserva NÃO comprova ausência de envio (pode ter caído entre aceite e recibo).
				// Promove para incerta em vez de reenviar automaticamente sem reconciliação!
				if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, motivo_erro = ?, atualizada_em = ?
					WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
					StatusAvisoIncerta, "reserva_expirada_sem_recibo", agora, it.Chave, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
					return err
				}
			default:
				// Já reservada ativa por outro emissor, entregue, incerta ou consumida: não duplica envio.
			}
		}
		return nil
	})
	return reservadas, err
}

// ConfirmarEntregaAvisos conclui uma reserva após a chamada de envio (exigindo mesmo escopo e emissor — B2).
func (s *Store) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []ChaveAvisoEntrega, status, motivo string) error {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return uso("emissor obrigatório para confirmar entrega de avisos", "")
	}
	if status != StatusAvisoEntregue && status != StatusAvisoFalhaPreEnvio && status != StatusAvisoIncerta {
		return uso(fmt.Sprintf("status de confirmação %q inválido", status), "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		for _, it := range itens {
			alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
			if err != nil {
				return err
			}
			// B2: verifica escopo e emissor da reserva antes de alterar (rejeita emissor divergente).
			var exProj string
			var exRef int
			var exOnda int64
			var exEmissor sql.NullString
			var exStatus string
			errQ := tx.QueryRowContext(ctx, `SELECT projeto, ref, onda_id, emissor, status FROM aviso_entrega WHERE chave = ?`, it.Chave).
				Scan(&exProj, &exRef, &exOnda, &exEmissor, &exStatus)
			if errQ == nil {
				if exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID {
					return naoEncontrado("chave de aviso pertence a outro escopo", "")
				}
				if (exStatus == StatusAvisoReservada || exStatus == StatusAvisoIncerta) && exEmissor.Valid && exEmissor.String != "" && exEmissor.String != emissor {
					return conflito("emissor_divergente", fmt.Sprintf("aviso %q reservado por %q e não por %q", it.Chave, exEmissor.String, emissor), "")
				}
			} else if errQ != sql.ErrNoRows {
				return errQ
			}
			var entregueEm any
			if status == StatusAvisoEntregue {
				entregueEm = agora
			}
			if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
				SET status = CASE WHEN status = ? THEN status ELSE ? END,
				    entregue_em = COALESCE(?, entregue_em),
				    motivo_erro = ?,
				    atualizada_em = ?
				WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
				StatusAvisoConsumida, status, entregueEm, nulo(motivo), agora, it.Chave, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
				return err
			}
			if status == StatusAvisoEntregue && it.PendNumero > 0 {
				var res sql.Result
				switch it.TipoAviso {
				case AvisoResposta:
					if len(it.ItensVersao) > 0 {
						for cod, ver := range it.ItensVersao {
							if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item SET avisada_versao = ?
								WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao = ?`,
								ver, alvo.Projeto, alvo.Ref, it.PendNumero, cod, ver); err != nil {
								return err
							}
						}
						var pendRest int
						if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
							WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
							alvo.Projeto, alvo.Ref, it.PendNumero).Scan(&pendRest); err != nil {
							return err
						}
						if pendRest == 0 {
							res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
								WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
								agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao)
						}
					} else {
						res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
							WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
							agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao)
					}
				default:
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao)
				}
				if err != nil {
					return err
				}
				if res != nil {
					if n, _ := res.RowsAffected(); n > 0 {
						if err := s.registrar(ctx, tx, evento{
							coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
							tipo:    "pend.avisada",
							detalhe: map[string]any{"id": refs.PendID(alvo.Ref, it.PendNumero), "aviso": it.TipoAviso, "coordenador": it.Coordenador},
						}); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}

// ConsumirAviso marca uma chave como consumida (compartilhada entre daemon, espera, chat e coordenador)
// e avança avisada_versao / avisada_em EXCLUSIVAMENTE até a versão efetivamente lida (B5/S4).
// B2: jamais permite consumir ou sobrescrever chave pertencente a outra US/titular!
func (s *Store) ConsumirAviso(ctx context.Context, it ChaveAvisoEntrega, por string) error {
	por = strings.TrimSpace(por)
	if por == "" {
		por = "coordenador"
	}
	return s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
		if err != nil {
			return err
		}
		agora := s.agora()
		var exProj string
		var exRef int
		var exOnda int64
		errEx := tx.QueryRowContext(ctx, `SELECT projeto, ref, onda_id FROM aviso_entrega WHERE chave = ?`, it.Chave).
			Scan(&exProj, &exRef, &exOnda)
		if errEx == nil {
			if exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID {
				return naoEncontrado("chave de aviso pertence a outro titular/escopo", "")
			}
			if _, err = tx.ExecContext(ctx, `UPDATE aviso_entrega
				SET status = ?, consumida_em = COALESCE(consumida_em, ?), consumida_por = COALESCE(consumida_por, ?), atualizada_em = ?
				WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
				StatusAvisoConsumida, agora, por, agora, it.Chave, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
				return err
			}
		} else if errEx != sql.ErrNoRows {
			return errEx
		} else {
			var maqID *int64
			if ml, _, ok := maquinaDoContexto(ctx); ok && ml.Chave != "" {
				var mid int64
				if errM := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE chave = ? LIMIT 1`, ml.Chave).Scan(&mid); errM == nil && mid > 0 {
					maqID = &mid
				}
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO aviso_entrega
				(chave, onda_id, projeto, ref, coordenador, maquina_id, tipo_efeito, referencia, versao, status, consumida_em, consumida_por, atualizada_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.Chave, alvo.ondaID, alvo.Projeto, alvo.Ref, it.Coordenador, maqID, it.TipoEfeito, it.Referencia, it.Versao, StatusAvisoConsumida, agora, por, agora); err != nil {
				return err
			}
		}

		// B5/S4: avança avisada_versao / avisada_em apenas até as versões explicitamente lidas,
		// impedindo que item já consumido reapareça agrupado com outro item (B) e mantendo visível
		// qualquer edição mais recente (ex.: A:v2 após leitura de A:v1).
		if it.PendNumero > 0 {
			switch {
			case it.TipoAviso == AvisoAbertura || it.TipoEfeito == TipoEfeitoPerguntaInicial:
				if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = COALESCE(abertura_avisada_em, ?), aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ?`,
					agora, alvo.Projeto, alvo.Ref, it.PendNumero); err != nil {
					return err
				}
			case len(it.ItensVersao) > 0:
				for cod, ver := range it.ItensVersao {
					if ver <= 0 {
						continue
					}
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item
						SET avisada_versao = GREATEST(avisada_versao, ?)
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao >= ?`,
						ver, alvo.Projeto, alvo.Ref, it.PendNumero, cod, ver); err != nil {
						return err
					}
				}
				var pendRest int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
					alvo.Projeto, alvo.Ref, it.PendNumero).Scan(&pendRest); err != nil {
					return err
				}
				if pendRest == 0 {
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = COALESCE(avisada_em, ?), aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ?`,
						agora, alvo.Projeto, alvo.Ref, it.PendNumero); err != nil {
						return err
					}
				}
			case it.TipoAviso == AvisoResposta || it.TipoEfeito == TipoEfeitoRespostaPendencia:
				if it.Versao > 0 {
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = COALESCE(avisada_em, ?), aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ?`,
						agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// MarcarAvisadas marca um lote de avisos entregues em uma única transação (compatível com resposta_versao).
func (s *Store) MarcarAvisadas(ctx context.Context, avisos []Aviso) error {
	if len(avisos) == 0 {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		for _, a := range avisos {
			alvo, err := operarUS(ctx, tx, a.Pendencia.RefUS(), nil)
			if err != nil {
				return err
			}
			var res sql.Result
			switch a.Tipo {
			case AvisoResposta:
				if a.Pendencia.EhLote {
					for _, it := range a.Pendencia.Itens {
						if it.RespostaVersao > it.AvisadaVersao {
							if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item SET avisada_versao = ?
								WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao = ?`,
								it.RespostaVersao, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, it.Codigo, it.RespostaVersao); err != nil {
								return err
							}
						}
					}
					var pendRest int
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
						alvo.Projeto, alvo.Ref, a.Pendencia.Numero).Scan(&pendRest); err != nil {
						return err
					}
					if pendRest == 0 {
						res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
							WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
							agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
					}
				} else {
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
				}
			default:
				res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
					agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
			}
			if err != nil {
				return err
			}
			if res != nil {
				if n, _ := res.RowsAffected(); n > 0 {
					if err := s.registrar(ctx, tx, evento{
						coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
						tipo:    "pend.avisada",
						detalhe: map[string]any{"id": a.Pendencia.ID, "aviso": a.Tipo, "coordenador": a.Coordenador},
					}); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// ListarAvisosEntrega devolve os registros de entrega/consumo da US (ou da onda) para auditoria e reconciliação.
// S4: ordem dos parâmetros alinhada exatamente aos placeholders do SQL.
func (s *Store) ListarAvisosEntrega(ctx context.Context, ref *refs.US, status string) ([]AvisoEntrega, error) {
	out := []AvisoEntrega{}
	err := s.ler(ctx, func(tx *tx) error {
		filtro, argsDono := condicaoDono(ctx, "o.dono_id")
		where := []string{"1=1"}
		var argsWhere []any
		if ref != nil {
			alvo, err := resolverUS(ctx, tx, *ref, nil)
			if err != nil {
				return err
			}
			where = append(where, "a.projeto = ?", "a.ref = ?")
			argsWhere = append(argsWhere, alvo.Projeto, alvo.Ref)
		}
		if strings.TrimSpace(status) != "" {
			where = append(where, "a.status = ?")
			argsWhere = append(argsWhere, strings.TrimSpace(status))
		}
		args := append(argsWhere, argsDono...)
		rows, err := tx.QueryContext(ctx, `SELECT a.chave, a.onda_id, a.projeto, a.ref, a.coordenador, a.maquina_id,
			a.tipo_efeito, a.referencia, a.versao, a.status, a.emissor, a.reservada_em, a.entregue_em,
			a.consumida_em, a.consumida_por, a.motivo_erro, a.atualizada_em
			FROM aviso_entrega a JOIN onda o ON o.id = a.onda_id
			WHERE `+strings.Join(where, " AND ")+filtro+` ORDER BY a.atualizada_em, a.chave`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it AvisoEntrega
			if err := rows.Scan(&it.Chave, &it.OndaID, &it.Projeto, &it.Ref, &it.Coordenador, &it.MaquinaID,
				&it.TipoEfeito, &it.Referencia, &it.Versao, &it.Status, &it.Emissor, &it.ReservadaEm, &it.EntregueEm,
				&it.ConsumidaEm, &it.ConsumidaPor, &it.MotivoErro, &it.AtualizadaEm); err != nil {
				return err
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}
