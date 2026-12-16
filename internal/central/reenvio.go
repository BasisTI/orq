package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/BasisTI/orq/internal/refs"
)

// AbrirDecisaoReenvio vincula a escolha à transmissão incerta antes de exibi-la.
// A chave livre nunca participa da identificação nem da geração da pergunta.
func (s *Store) AbrirDecisaoReenvio(ctx context.Context, coord *Coordenador, ref refs.US, id int64) (Pendencia, error) {
	if id <= 0 {
		return Pendencia{}, uso("informe --tentativa-id positivo", "consulte orq us retomada listar")
	}
	var alvo usAlvo
	var numero int
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		alvo, err = operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var dono string
		var rodada, ciclo int
		err = tx.QueryRowContext(ctx, `SELECT t.coordenador, t.rodada, t.ciclo FROM retomada_tentativa t
            JOIN us u ON u.projeto=t.projeto AND u.ref=t.ref AND u.ciclo=t.ciclo
            WHERE t.id=? AND t.projeto=? AND t.ref=? AND t.onda_id=? AND t.concluida_em IS NULL
              AND t.status IN ('incerta','em_envio') AND t.coordenador IS NOT NULL
              AND (u.rodada IS NULL OR u.rodada=t.rodada)`, id, alvo.Projeto, alvo.Ref, alvo.ondaID).Scan(&dono, &rodada, &ciclo)
		if semLinha(err) {
			return conflito("tentativa_nao_vigente", "tentativa ausente ou sem envio incerto nesta US", "confira o ID e a rodada")
		}
		if err != nil {
			return err
		}
		if dono == "" || dono != autor(coord, alvo) {
			return conflito("coordenador_divergente", "apenas o titular pode pedir reenvio", "confira o coordenador da tentativa")
		}

		// Uma decisão adiada pode ser reapresentada após o encerramento.
		// Autorização e veto persistem, inclusive após perda da resposta da API.
		var aberta bool
		var resp, ops sql.NullString
		var opcao sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT numero,aberta,resposta,resposta_opcao,opcoes FROM pendencia
            WHERE projeto=? AND ref=? AND tentativa_reenvio_id=? ORDER BY numero DESC LIMIT 1`, alvo.Projeto, alvo.Ref, id).Scan(&numero, &aberta, &resp, &opcao, &ops)
		if err == nil {
			_, acao := efeitoVetoDaEscolha(resp, opcao, ops)
			if aberta || acao != AcaoAdiar {
				return nil
			}
		} else if !semLinha(err) {
			return err
		}
		titulo := fmt.Sprintf("Reenviar a tentativa %d de %s (ciclo %d, R%d)?", id, alvo.Chave(), ciclo, rodada)
		detalhe := fmt.Sprintf("A entrega da tentativa %d é incerta. Um novo envio pode duplicar o trabalho. A autorização vale somente para esta tentativa e respeita o limite da rodada.", id)
		opcoes, err := json.Marshal(opcoesReenvio())
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE us SET proxima_pendencia = proxima_pendencia + 1 WHERE projeto = ? AND ref = ? RETURNING proxima_pendencia - 1`, alvo.Projeto, alvo.Ref).Scan(&numero); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pendencia (projeto,ref,numero,tipo,texto,detalhe,opcoes,tentativa_reenvio_id,aberta,aberta_em)
            VALUES (?,?,?,'decisao',?,?,?,?,TRUE,?)`, alvo.Projeto, alvo.Ref, numero, titulo, detalhe, string(opcoes), id, s.agora()); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{coordenador: dono, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.add", detalhe: map[string]any{"tipo": "decisao", "texto": titulo, "id": refs.PendID(alvo.Ref, numero), "tentativa_id": id}})
	})
	if err != nil {
		return Pendencia{}, err
	}
	return s.verPendencia(ctx, alvo.US, numero)
}
