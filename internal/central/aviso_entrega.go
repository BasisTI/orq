package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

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

// ChaveAvisoEntrega descreve a identidade durável de um efeito a entregar/consumir.
type ChaveAvisoEntrega struct {
	Chave       string `json:"chave"`
	OndaID      int64  `json:"onda_id"`
	Projeto     string `json:"projeto"`
	Ref         int    `json:"ref"`
	Coordenador string `json:"coordenador"`
	TipoEfeito  string `json:"tipo_efeito"`
	Referencia  string `json:"referencia"`
	Versao      int    `json:"versao"`
	TipoAviso   string `json:"tipo_aviso,omitempty"` // abertura | resposta (para MarcarAvisada condicional)
	PendNumero  int    `json:"pend_numero,omitempty"`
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

// ChaveDuravelAviso constrói a chave estável por destinatário, tipo de efeito, referência e versão.
func ChaveDuravelAviso(a Aviso) string {
	efeito := TipoEfeitoPerguntaInicial
	if a.Tipo == AvisoResposta {
		if a.Pendencia.EhLote {
			efeito = TipoEfeitoRespostaItem
		} else {
			efeito = TipoEfeitoRespostaPendencia
		}
	}
	return fmt.Sprintf("aviso:%s:%s:%s:v%d", a.Coordenador, efeito, a.Pendencia.Chave, a.Pendencia.RespostaVersao)
}

// ReservarAvisos reivindica exclusivamente no Postgres um lote de avisos antes do envio ao Herdr.
// Devolve apenas as chaves efetivamente reservadas por este emissor; chaves já reservadas por
// outro emissor, entregues, incertas ou consumidas não são devolvidas.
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
			if _, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil); err != nil {
				return err
			}
			var stAtual string
			var emAtual sql.NullString
			errQ := tx.QueryRowContext(ctx, `SELECT status, emissor FROM aviso_entrega WHERE chave = ?`, it.Chave).Scan(&stAtual, &emAtual)
			switch {
			case errQ == sql.ErrNoRows:
				if _, err := tx.ExecContext(ctx, `INSERT INTO aviso_entrega
					(chave, onda_id, projeto, ref, coordenador, maquina_id, tipo_efeito, referencia, versao, status, emissor, reservada_em, atualizada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					it.Chave, it.OndaID, it.Projeto, it.Ref, it.Coordenador, maqID, it.TipoEfeito, it.Referencia, it.Versao, StatusAvisoReservada, emissor, agora, agora); err != nil {
					return err
				}
				reservadas = append(reservadas, it)
			case errQ != nil:
				return errQ
			case stAtual == StatusAvisoPendente || stAtual == StatusAvisoFalhaPreEnvio:
				if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, emissor = ?, reservada_em = ?, motivo_erro = NULL, atualizada_em = ?
					WHERE chave = ?`,
					StatusAvisoReservada, emissor, agora, agora, it.Chave); err != nil {
					return err
				}
				reservadas = append(reservadas, it)
			default:
				// Já reservada por outro emissor, entregue, incerta ou consumida: não duplica envio.
			}
		}
		return nil
	})
	return reservadas, err
}

// ConfirmarEntregaAvisos conclui uma reserva após a chamada de envio:
// - StatusAvisoEntregue: marca entregue e atualiza pendencia.avisada_em/abertura_avisada_em condicionalmente por resposta_versao.
// - StatusAvisoFalhaPreEnvio: libera a reserva para nova tentativa (erro comprovado antes do envio).
// - StatusAvisoIncerta: marca como incerta para reconciliação (sem reenvio cego nem baixa silenciosa).
func (s *Store) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []ChaveAvisoEntrega, status, motivo string) error {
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
			var entregueEm any
			if status == StatusAvisoEntregue {
				entregueEm = agora
			}
			if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
				SET status = CASE WHEN status = ? THEN status ELSE ? END,
				    entregue_em = COALESCE(?, entregue_em),
				    motivo_erro = ?,
				    atualizada_em = ?
				WHERE chave = ?`,
				StatusAvisoConsumida, status, entregueEm, nulo(motivo), agora, it.Chave); err != nil {
				return err
			}
			if status == StatusAvisoEntregue && it.PendNumero > 0 {
				var res sql.Result
				switch it.TipoAviso {
				case AvisoResposta:
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao)
				default:
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, it.PendNumero, it.Versao)
				}
				if err != nil {
					return err
				}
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
		return nil
	})
}

// ConsumirAviso marca uma chave como consumida (compartilhada entre daemon, espera, chat e coordenador)
// para evitar que outro consumidor reemita a mesma pergunta ou aviso.
func (s *Store) ConsumirAviso(ctx context.Context, it ChaveAvisoEntrega, por string) error {
	por = strings.TrimSpace(por)
	if por == "" {
		por = "coordenador"
	}
	return s.escrever(ctx, func(tx *tx) error {
		if _, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil); err != nil {
			return err
		}
		agora := s.agora()
		var maqID *int64
		if ml, _, ok := maquinaDoContexto(ctx); ok && ml.Chave != "" {
			var mid int64
			if errM := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE chave = ? LIMIT 1`, ml.Chave).Scan(&mid); errM == nil && mid > 0 {
				maqID = &mid
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO aviso_entrega
			(chave, onda_id, projeto, ref, coordenador, maquina_id, tipo_efeito, referencia, versao, status, consumida_em, consumida_por, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (chave) DO UPDATE SET
				status = ?,
				consumida_em = COALESCE(aviso_entrega.consumida_em, ?),
				consumida_por = COALESCE(aviso_entrega.consumida_por, ?),
				atualizada_em = ?`,
			it.Chave, it.OndaID, it.Projeto, it.Ref, it.Coordenador, maqID, it.TipoEfeito, it.Referencia, it.Versao, StatusAvisoConsumida, agora, por, agora,
			StatusAvisoConsumida, agora, por, agora)
		return err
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
				res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
					agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
			default:
				res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
					agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
			}
			if err != nil {
				return err
			}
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
		return nil
	})
}

// ListarAvisosEntrega devolve os registros de entrega/consumo da US (ou da onda) para auditoria e reconciliação.
func (s *Store) ListarAvisosEntrega(ctx context.Context, ref *refs.US, status string) ([]AvisoEntrega, error) {
	out := []AvisoEntrega{}
	err := s.ler(ctx, func(tx *tx) error {
		filtro, args := condicaoDono(ctx, "o.dono_id")
		where := []string{"1=1"}
		if ref != nil {
			alvo, err := resolverUS(ctx, tx, *ref, nil)
			if err != nil {
				return err
			}
			where = append(where, "a.projeto = ?", "a.ref = ?")
			args = append(args, alvo.Projeto, alvo.Ref)
		}
		if strings.TrimSpace(status) != "" {
			where = append(where, "a.status = ?")
			args = append(args, strings.TrimSpace(status))
		}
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
