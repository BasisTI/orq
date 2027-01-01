package central

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// VersaoAPIInatividade é a menor versão de API que suporta pausa/retomada de onda e o fluxo
// de avaliação/entrega de avisos de inatividade (US #194).
const VersaoAPIInatividade = 30

const limiteMotivoPausa = 200

// PausarOnda pausa explicitamente uma onda aberta, suspendendo alertas de inatividade (#194),
// vigilância passiva (#167) e wakeup automático (#186), sem bloquear comandos operacionais.
func (s *Store) PausarOnda(ctx context.Context, coord string, id int64, motivo string) (Onda, error) {
	motivo = strings.TrimSpace(motivo)
	if motivo != "" && (temControle(motivo) || utf8.RuneCountInString(motivo) > limiteMotivoPausa) {
		return Onda{}, uso(fmt.Sprintf("--motivo inválido (sem caracteres de controle e até %d caracteres)", limiteMotivoPausa), "")
	}
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		var dono string
		var encerrada, pausada *string
		if err := tx.QueryRowContext(ctx, `SELECT coordenador, encerrada_em, pausada_em FROM onda WHERE id = ?`, id).Scan(&dono, &encerrada, &pausada); err != nil {
			return err
		}
		if encerrada != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d já foi encerrada em %s", id, *encerrada), "")
		}
		if pausada != nil {
			return conflito("onda_pausada", fmt.Sprintf("a onda %d já está pausada desde %s", id, *pausada), fmt.Sprintf("use orq onda retomar %d para retomar", id))
		}
		agora := s.agora()
		quem, temUsuario := UsuarioDoContexto(ctx)
		ator := valorOu(coord, dono)
		pausadaPor := ator
		if temUsuario && quem.ID != "" {
			pausadaPor = quem.ID
		}
		if _, err := tx.ExecContext(ctx, `UPDATE onda SET pausada_em = ?, pausa_motivo = ?, pausada_por = ? WHERE id = ?`,
			agora, nulo(motivo), nulo(pausadaPor), id); err != nil {
			return err
		}
		if err := s.resolverInatividadeAbertaTx(ctx, tx, id, ator, "onda_pausada", ""); err != nil {
			return err
		}
		detalhe := map[string]any{}
		if motivo != "" {
			detalhe["motivo"] = motivo
		}
		if temUsuario && quem.Nome != "" {
			detalhe["por"] = quem.Nome
		} else if pausadaPor != "" {
			detalhe["por"] = pausadaPor
		}
		return s.registrar(ctx, tx, evento{coordenador: ator, ondaID: id, tipo: "onda.pausar", detalhe: detalhe})
	})
	if err != nil {
		return Onda{}, err
	}
	return s.VerOnda(ctx, id)
}

// RetomarOnda retoma manualmente uma onda pausada e reinicia o relógio de inatividade.
func (s *Store) RetomarOnda(ctx context.Context, coord string, id int64) (Onda, error) {
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		var dono string
		var encerrada, pausada *string
		if err := tx.QueryRowContext(ctx, `SELECT coordenador, encerrada_em, pausada_em FROM onda WHERE id = ?`, id).Scan(&dono, &encerrada, &pausada); err != nil {
			return err
		}
		if encerrada != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d já foi encerrada em %s", id, *encerrada), "")
		}
		if pausada == nil {
			return conflito("onda_nao_pausada", fmt.Sprintf("a onda %d não está pausada", id), "")
		}
		agora := s.agora()
		quem, temUsuario := UsuarioDoContexto(ctx)
		ator := valorOu(coord, dono)
		if _, err := tx.ExecContext(ctx, `UPDATE onda SET pausada_em = NULL, pausa_motivo = NULL, pausada_por = NULL, ultima_atividade_em = ?, atividade_passiva_ate = NULL WHERE id = ?`,
			agora, id); err != nil {
			return err
		}
		detalhe := map[string]any{"automatica": false}
		if temUsuario && quem.Nome != "" {
			detalhe["por"] = quem.Nome
		} else if ator != "" {
			detalhe["por"] = ator
		}
		return s.registrar(ctx, tx, evento{coordenador: ator, ondaID: id, tipo: "onda.retomar", detalhe: detalhe})
	})
	if err != nil {
		return Onda{}, err
	}
	return s.VerOnda(ctx, id)
}

// eventoOperacionalOnda lista o conjunto fechado de tipos de evento que representam atividade
// operacional na onda: resetam o relógio de inatividade e retomam onda pausada automaticamente.
func eventoOperacionalOnda(tipo string) bool {
	switch tipo {
	case "onda.criar", "onda.adicionar", "onda.retomar",
		"us.status", "us.revisao", "us.espera", "us.espera_tecnica", "us.classificacao",
		"us.pr_aprovada", "us.achado", "us.classe_escalada", "us.classe_decisao",
		"us.classe_redesenho", "us.classe_escalada_tecnica", "us.classe_impedimento",
		"us.retomada_solicitada", "us.retomada_em_envio", "us.retomada_atualizada", "us.retomada_impedida",
		"mr.add", "mr.rm", "mr.precondicao", "spec.registrar",
		"pend.add", "pend.responder", "pend.resolver", "pend.itens_responder",
		"msg.enviar", "msg.responder",
		"despacho.iniciado", "despacho.etapa", "despacho.envio_reivindicado",
		"despacho.enviado", "despacho.reconciliado", "despacho.entrega_incerta", "despacho.falha_parcial",
		"transicao.iniciada", "transicao.concluida", "transicao.bloqueada",
		"worker.abrir", "worker.enviar", "worker.fechar":
		return true
	default:
		return false
	}
}

// eventoPassivoOnda lista os eventos passivos que resetam o relógio de inatividade sem despausar
// uma onda pausada manualmente.
func eventoPassivoOnda(tipo string) bool {
	return tipo == "mr.estado"
}

// registrarAtividadeOndaTx é chamado por Store.registrar na mesma transação do evento.
func (s *Store) registrarAtividadeOndaTx(ctx context.Context, tx *tx, e evento, em string) error {
	if s.ultima < 39 || e.ondaID == 0 {
		return nil
	}
	op := eventoOperacionalOnda(e.tipo)
	passivo := eventoPassivoOnda(e.tipo)
	if !op && !passivo {
		return nil
	}
	if e.tipo == "onda.criar" {
		_, err := tx.ExecContext(ctx, `UPDATE onda SET ultima_atividade_em = ? WHERE id = ? AND ultima_atividade_em IS NULL`, em, e.ondaID)
		return err
	}
	var dono string
	var encerrada, pausada *string
	err := tx.QueryRowContext(ctx, `SELECT coordenador, encerrada_em, pausada_em FROM onda WHERE id = ?`, e.ondaID).Scan(&dono, &encerrada, &pausada)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if encerrada != nil {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE onda SET ultima_atividade_em = ?, atividade_passiva_ate = NULL WHERE id = ?`, em, e.ondaID); err != nil {
		return err
	}
	ator := valorOu(e.coordenador, dono)
	if err := s.resolverInatividadeAbertaTx(ctx, tx, e.ondaID, ator, "atividade", e.tipo); err != nil {
		return err
	}
	if op && e.tipo != "onda.retomar" && pausada != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE onda SET pausada_em = NULL, pausa_motivo = NULL, pausada_por = NULL WHERE id = ?`, e.ondaID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: ator,
			ondaID:      e.ondaID,
			tipo:        "onda.retomar",
			detalhe:     map[string]any{"automatica": true, "gatilho": e.tipo},
		})
	}
	return nil
}

// resolverInatividadeAbertaTx encerra uma ocorrência aberta em onda_inatividade e registra
// inatividade.resolvida no diário (sem alterar ultima_atividade_em).
func (s *Store) resolverInatividadeAbertaTx(ctx context.Context, tx *tx, ondaID int64, coord, motivo, gatilho string) error {
	if s.ultima < 39 {
		return nil
	}
	var patamarIndice int
	var patamarRotulo string
	err := tx.QueryRowContext(ctx, `SELECT patamar_indice, patamar_rotulo FROM onda_inatividade WHERE onda_id = ? AND resolvida_em IS NULL`, ondaID).
		Scan(&patamarIndice, &patamarRotulo)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	agora := s.agora()
	if _, err := tx.ExecContext(ctx, `UPDATE onda_inatividade
		SET resolvida_em = ?,
			aviso_coord_estado = CASE WHEN aviso_coord_estado = 'pendente' THEN 'nao_aplicavel' ELSE aviso_coord_estado END,
			atualizada_em = ?
		WHERE onda_id = ? AND resolvida_em IS NULL`, agora, agora, ondaID); err != nil {
		return err
	}
	detalhe := map[string]any{"motivo": motivo, "patamar_indice": patamarIndice}
	if patamarRotulo != "" {
		detalhe["patamar"] = patamarRotulo
	}
	if gatilho != "" {
		detalhe["gatilho"] = gatilho
	}
	return s.registrar(ctx, tx, evento{coordenador: coord, ondaID: ondaID, tipo: "inatividade.resolvida", detalhe: detalhe})
}
