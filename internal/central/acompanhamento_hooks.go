package central

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// emitirPendenciaRespondidaTx emite pendencia_respondida na mesma transação da resposta,
// sem consumir aviso_entrega nem interferir na entrega exclusiva da #158.
func (s *Store) emitirPendenciaRespondidaTx(ctx context.Context, tx *tx, ondaID int64, proj string, refNum, ciclo, numero int, ehLote bool, respostaVersao int, itensVersao map[string]int, respondidaPor string) error {
	chavePend := fmt.Sprintf("%s#P%d", refs.US{Projeto: proj, Ref: refNum}.Chave(), numero)
	ev := map[string]any{
		"chave":           chavePend,
		"eh_lote":         ehLote,
		"resposta_versao": respostaVersao,
		"respondida_por":  respondidaPor,
	}
	var chaveDedup string
	if ehLote && len(itensVersao) > 0 {
		chaves := make([]string, 0, len(itensVersao))
		for k := range itensVersao {
			chaves = append(chaves, k)
		}
		sort.Strings(chaves)
		partes := make([]string, 0, len(chaves))
		for _, k := range chaves {
			partes = append(partes, fmt.Sprintf("%s:v%d", k, itensVersao[k]))
		}
		ev["itens_versao"] = itensVersao
		chaveDedup = fmt.Sprintf("central:pend_resp:%d:%s:%s", ondaID, chavePend, strings.Join(partes, ","))
	} else {
		chaveDedup = fmt.Sprintf("central:pend_resp:%d:%s:v%d", ondaID, chavePend, respostaVersao)
	}
	_, _, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
		chaveDedup:   chaveDedup,
		ondaID:       ondaID,
		projeto:      proj,
		ref:          refNum,
		ciclo:        ciclo,
		tipo:         TipoEventoPendenciaRespondida,
		origemTipo:   OrigemAcompCentral,
		evidencia:    ev,
		acaoPossivel: AcaoLerEAplicarPendencia,
	})
	return err
}

// emitirMudancaMRTx emite pr_mesclada, pr_fechada, pr_reaberta ou sha_alterado na mesma transação
// de GravarMR / ReconciliarMRsOnda. Usa contador monotônico de ocorrências no banco para distinguir
// transições repetidas (ex.: fechada -> aberta -> fechada ou SHA A -> B -> A).
func (s *Store) emitirMudancaEstadoMRTx(ctx context.Context, tx *tx, ondaID int64, proj string, refNum, ciclo int, mrURL string, de *string, para, sha string) error {
	var tipo, acao string
	switch para {
	case "mesclada":
		tipo = TipoEventoPRMesclada
		acao = AcaoPosMergeEDependentes
	case "fechada":
		tipo = TipoEventoPRFechada
		acao = AcaoAvaliarPRFechada
	case "aberta", "draft":
		if de != nil && *de == "fechada" {
			tipo = TipoEventoPRReaberta
			acao = AcaoAvaliarPRReaberta
		} else {
			return nil
		}
	default:
		return nil
	}
	var ocorr int64
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM acompanhamento_evento WHERE onda_id = ? AND projeto = ? AND ref = ? AND tipo = ?`,
		ondaID, proj, refNum, tipo).Scan(&ocorr)
	ev := map[string]any{
		"mr_url": mrURL,
		"para":   para,
	}
	if de != nil {
		ev["de"] = *de
	}
	if sha != "" {
		ev["sha"] = strings.ToLower(sha)
	}
	chave := fmt.Sprintf("central:mr:%d:%s/%d:%s:%s:n%d", ondaID, proj, refNum, mrURL, tipo, ocorr+1)
	_, _, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
		chaveDedup:   chave,
		ondaID:       ondaID,
		projeto:      proj,
		ref:          refNum,
		ciclo:        ciclo,
		tipo:         tipo,
		origemTipo:   OrigemAcompCacheMR,
		evidencia:    ev,
		acaoPossivel: acao,
	})
	return err
}

// emitirSHAAlteradoMRTx emite sha_alterado quando a cabeça observada da MR muda (inclusive em Draft
// sem pipeline ou em ciclos A -> B -> A).
func (s *Store) emitirSHAAlteradoMRTx(ctx context.Context, tx *tx, ondaID int64, proj string, refNum, ciclo int, mrURL, shaAnt, shaNovo string) error {
	shaAnt = strings.ToLower(strings.TrimSpace(shaAnt))
	shaNovo = strings.ToLower(strings.TrimSpace(shaNovo))
	if shaNovo == "" || shaAnt == "" || shaAnt == shaNovo {
		return nil
	}
	var ocorr int64
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM acompanhamento_evento WHERE onda_id = ? AND projeto = ? AND ref = ? AND tipo = ?`,
		ondaID, proj, refNum, TipoEventoSHAAlterado).Scan(&ocorr)
	chave := fmt.Sprintf("central:sha:%d:%s/%d:%s:%s->%s:n%d", ondaID, proj, refNum, mrURL, shaAnt, shaNovo, ocorr+1)
	_, _, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
		chaveDedup: chave,
		ondaID:     ondaID,
		projeto:    proj,
		ref:        refNum,
		ciclo:      ciclo,
		tipo:       TipoEventoSHAAlterado,
		origemTipo: OrigemAcompCacheMR,
		evidencia: map[string]any{
			"mr_url":           mrURL,
			"sha_anterior":     shaAnt,
			"sha_atual":        shaNovo,
			"invalida_revisao": true,
			"invalida_ci":      true,
		},
		acaoPossivel: AcaoRevalidarSHAOuRevisar,
	})
	return err
}

// emitirResultadoCITx emite ci_resultado integrado ao observador de CI (#143).
// Nunca produz aprovação automática: CI aceita sugere apenas verificar_precondicoes_com_parecer.
func (s *Store) emitirResultadoCITx(ctx context.Context, tx *tx, obs ObservacaoCI, sinalAntecipado bool) error {
	if obs.MRURL == "" || obs.SHA == "" {
		return nil
	}
	// Resolve ondas/US associadas a esta MR.
	rows, err := tx.QueryContext(ctx, `SELECT u.onda_id, u.projeto, u.ref, u.ciclo
		FROM mr m JOIN us u ON u.projeto = m.projeto AND u.ref = m.ref
		WHERE m.url = ?`, obs.MRURL)
	if err != nil {
		return err
	}
	type alvoUS struct {
		ondaID  int64
		projeto string
		ref     int
		ciclo   int
	}
	var alvos []alvoUS
	for rows.Next() {
		var a alvoUS
		if err := rows.Scan(&a.ondaID, &a.projeto, &a.ref, &a.ciclo); err != nil {
			rows.Close()
			return err
		}
		alvos = append(alvos, a)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(alvos) == 0 {
		return nil
	}

	// Só emite em estados significativos (sinal antecipado ou estado de aceite terminal/relevante).
	if !sinalAntecipado && obs.EstadoAceite == EstadoAceitePendente {
		return nil
	}
	acao := AcaoTratarFalhaCI
	if obs.EstadoAceite == EstadoAceiteAceita && !sinalAntecipado {
		acao = AcaoVerificarPrecondicoes
	}
	for _, a := range alvos {
		tag := obs.EstadoAceite
		if sinalAntecipado {
			tag = TipoSinalFalhaObrigatoria
		}
		chave := fmt.Sprintf("central:ci:%d:%s/%d:%s:%s:p%d:%s", a.ondaID, a.projeto, a.ref, obs.MRURL, strings.ToLower(obs.SHA), obs.PipelineID, tag)
		_, _, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
			chaveDedup: chave,
			ondaID:     a.ondaID,
			projeto:    a.projeto,
			ref:        a.ref,
			ciclo:      a.ciclo,
			tipo:       TipoEventoCIResultado,
			origemTipo: OrigemAcompCI,
			evidencia: map[string]any{
				"mr_url":               obs.MRURL,
				"sha":                  strings.ToLower(obs.SHA),
				"pipeline_id":          obs.PipelineID,
				"pipeline_status":      obs.PipelineStatus,
				"estado_aceite":        obs.EstadoAceite,
				"check_quality_status": obs.CheckQualityStatus,
				"sinal_antecipado":     sinalAntecipado,
			},
			acaoPossivel: acao,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// emitirDependenciasSatisfeitasTx recalcula elegibilidade pela regra oficial da Central (proxima)
// quando uma US muda de status (ex.: para done) e emite dependencia_satisfeita apenas para US
// que têm dependências declaradas e agora estão efetivamente elegíveis.
func (s *Store) emitirDependenciasSatisfeitasTx(ctx context.Context, tx *tx, ondaID int64, usConcluida refs.US) error {
	ondas, err := s.carregarOndas(ctx, tx, "WHERE id = ?", ondaID)
	if err != nil || len(ondas) == 0 {
		return err
	}
	o := ondas[0]
	prox := proxima(o)
	if len(prox.Elegiveis) == 0 {
		return nil
	}
	elegiveisSet := map[string]bool{}
	for _, e := range prox.Elegiveis {
		elegiveisSet[e] = true
	}
	for _, u := range o.US {
		if len(u.DependeDe) == 0 || (!elegiveisSet[u.ID] && !elegiveisSet[u.Chave]) {
			continue
		}
		// Confirma que a US concluída está entre as dependências (ou liberou a ordem estrita).
		var cicloUS int
		_ = tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, u.Projeto, u.Ref).Scan(&cicloUS)
		chave := fmt.Sprintf("central:dep:%d:%s/%d:c%d:por:%s", ondaID, u.Projeto, u.Ref, cicloUS, usConcluida.Chave())
		_, _, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
			chaveDedup: chave,
			ondaID:     ondaID,
			projeto:    u.Projeto,
			ref:        u.Ref,
			ciclo:      cicloUS,
			tipo:       TipoEventoDependenciaSatisfeita,
			origemTipo: OrigemAcompCentral,
			evidencia: map[string]any{
				"us_concluida": usConcluida.Chave(),
				"depende_de":   u.DependeDe,
				"ordem":        o.Ordem,
			},
			acaoPossivel: AcaoDespacharDependente,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// cicloDaUSTx lê o ciclo atual de uma US dentro da transação.
func cicloDaUSTx(ctx context.Context, tx *tx, proj string, refNum int) int {
	var c sql.NullInt64
	_ = tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, proj, refNum).Scan(&c)
	if c.Valid && c.Int64 > 0 {
		return int(c.Int64)
	}
	return 1
}
