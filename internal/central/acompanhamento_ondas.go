package central

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Marco nulo distingue a entrada do coordenador de uma espera iniciada sem ondas.
type DescobertaOndas struct {
	Consumidor  string  `json:"consumidor,omitempty"`
	Coordenador string  `json:"coordenador"`
	Marco       *int64  `json:"marco,omitempty"`
	Conhecidas  []int64 `json:"conhecidas,omitempty"`
}
type OndaAcompanhada struct {
	ID             int64          `json:"id"`
	MaquinaID      int64          `json:"maquina_id"`
	PodeOperar     bool           `json:"pode_operar"`
	AutorizacaoAte string         `json:"autorizacao_ate"`
	Encerrada      bool           `json:"encerrada"`
	Ciclos         map[string]int `json:"ciclos"`
}
type ConjuntoOndas struct {
	Marco    int64             `json:"marco"`
	Historia string            `json:"geracao_historia"`
	Ondas    []OndaAcompanhada `json:"ondas"`
}

// A CLI observa todas as máquinas. IDs conhecidos ausentes perderam visibilidade.
func (s *Store) ListarOndasAcompanhamento(ctx context.Context, p DescobertaOndas) (ConjuntoOndas, error) {
	var out ConjuntoOndas
	if strings.TrimSpace(p.Coordenador) == "" {
		return out, usoAcomp("coordenador obrigatório")
	}
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		out.Historia, err = obterHistoriaLeituraTx(ctx, tx)
		if err != nil {
			return err
		}
		cond, args := condicaoDono(ctx, "o.dono_id")
		filtro := " FROM onda o WHERE o.coordenador=?" + cond
		args = append([]any{p.Coordenador}, args...)
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(o.id),0)"+filtro, args...).Scan(&out.Marco); err != nil {
			return err
		}
		marco := out.Marco
		if p.Marco != nil {
			marco = *p.Marco
		}
		// Na retomada, concluir também um dreno interrompido entre lotes.
		extra := ""
		if p.Marco == nil && p.Consumidor != "" {
			extra = ` OR EXISTS (SELECT 1 FROM acompanhamento_cursor c
 WHERE c.onda_id=o.id AND c.consumidor=? AND c.usuario_id=? AND c.escopo_tipo='onda'
 AND c.maquina_id=0 AND EXISTS (SELECT 1 FROM acompanhamento_evento e WHERE e.onda_id=o.id AND e.seq>c.ultimo_seq))`
		}
		ids, _ := json.Marshal(append([]int64{}, p.Conhecidas...))
		args = append(args, marco, string(ids))
		if extra != "" {
			args = append(args, p.Consumidor, usuarioChaveCursor(ctx))
		}
		rows, err := tx.QueryContext(ctx, `SELECT o.id,COALESCE(o.maquina_id,0),COALESCE(o.dono_id,''),o.autorizacao_ate,o.encerrada_em IS NOT NULL,
 COALESCE((SELECT json_object_agg(u.projeto||'/'||u.ref,u.ciclo) FROM us u WHERE u.onda_id=o.id),'{}')`+filtro+
			` AND (o.encerrada_em IS NULL OR o.id>? OR o.id IN (SELECT value::bigint FROM json_array_elements_text(?::json))`+extra+`) ORDER BY o.id`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o OndaAcompanhada
			var dono string
			var ciclos []byte
			if err := rows.Scan(&o.ID, &o.MaquinaID, &dono, &o.AutorizacaoAte, &o.Encerrada, &ciclos); err != nil {
				return err
			}
			o.PodeOperar = ehDono(ctx, dono)
			if err := json.Unmarshal(ciclos, &o.Ciclos); err != nil {
				return err
			}
			out.Ondas = append(out.Ondas, o)
		}
		return rows.Err()
	})
	return out, err
}

type PedidoEntregas struct {
	Coordenador string `json:"coordenador"`
	OndaID      int64  `json:"onda_id"`
	Historia    string `json:"geracao_historia"`
	Desde       int64  `json:"desde"`
	Marco       int64  `json:"marco"`
	Limite      int    `json:"limite"`
}
type EntregaOnda struct {
	Seq             int64  `json:"seq,omitempty"`
	UID             string `json:"evento_uid,omitempty"`
	US              string `json:"us"`
	Ciclo           int    `json:"ciclo"`
	Rodada          int    `json:"rodada"`
	Papel           string `json:"papel"`
	Situacao        string `json:"situacao"`
	DespachoID      int64  `json:"despacho_id,omitempty"`
	RetomadaID      int64  `json:"retomada_id,omitempty"`
	EstadoEnvio     string `json:"estado_envio,omitempty"`
	TransicaoID     int64  `json:"transicao_id,omitempty"`
	TransicaoEstado string `json:"transicao_estado,omitempty"`
	Sucessor        int64  `json:"despacho_sucessor_id,omitempty"`
}
type QuadroEntregas struct {
	Historia string                            `json:"geracao_historia"`
	Marco    int64                             `json:"marco_superior_seq"`
	Resumo   *ResumoReconciliadoAcompanhamento `json:"resumo,omitempty"`
	Entregas []EntregaOnda                     `json:"entregas"`
	Proxima  int64                             `json:"proxima,omitempty"`
}

// Cada página valida novamente a visibilidade e o coordenador no mesmo snapshot.
func (s *Store) ReconciliarEntregasOnda(ctx context.Context, p PedidoEntregas) (QuadroEntregas, error) {
	var q QuadroEntregas
	if strings.TrimSpace(p.Coordenador) == "" || p.OndaID <= 0 || p.Desde < 0 || p.Desde > p.Marco {
		return q, usoAcomp("coordenador, onda ou paginação inválida")
	}
	if p.Limite <= 0 || p.Limite > 200 {
		p.Limite = 200
	}
	err := s.ler(ctx, func(tx *tx) error {
		if _, err := verOndaID(ctx, tx, p.OndaID); err != nil {
			return err
		}
		var coord string
		if err := tx.QueryRowContext(ctx, "SELECT coordenador FROM onda WHERE id=?", p.OndaID).Scan(&coord); err != nil {
			return err
		}
		if coord != p.Coordenador {
			return ondaNaoEncontrada(p.OndaID)
		}
		var err error
		q.Historia, err = obterHistoriaLeituraTx(ctx, tx)
		if err != nil {
			return err
		}
		if p.Desde > 0 && q.Historia != p.Historia {
			return conflito("historia_alterada", "história mudou durante a paginação", "reinicie a leitura")
		}
		q.Marco = p.Marco
		if p.Desde == 0 {
			if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM acompanhamento_evento WHERE onda_id=?", p.OndaID).Scan(&q.Marco); err != nil {
				return err
			}
			r, err := s.resumoReconciliadoTx(ctx, tx, p.OndaID, q.Marco)
			if err != nil {
				return err
			}
			q.Resumo = &r
			if err := q.envios(ctx, tx, p.OndaID); err != nil {
				return err
			}
		}
		return q.relatorios(ctx, tx, p)
	})
	return q, err
}

// Só projetar identificadores e estados. Tentativas ambíguas podem não ter evento algum.
func (q *QuadroEntregas) envios(ctx context.Context, tx *tx, id int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.projeto,a.ref,a.ciclo,a.rodada,a.papel,a.despacho,a.retomada,a.estado,u.ciclo FROM (
 SELECT projeto,ref,ciclo,rodada,papel,id despacho,0 retomada,estado FROM despacho_execucao d
 WHERE d.onda_id=? AND d.estado IN ('em_envio','entrega_incerta','enviado')
 AND NOT EXISTS (
   SELECT 1 FROM acompanhamento_evento e
   WHERE e.onda_id=d.onda_id AND e.projeto=d.projeto AND e.ref=d.ref
   AND e.ciclo=d.ciclo AND e.rodada=d.rodada AND e.tipo='relatorio_entregue'
   AND (e.evidencia_json::jsonb->>'somente_metrica') IS DISTINCT FROM 'true'
   AND e.evidencia_json::jsonb->>'despacho_id'=d.id::text
   AND e.evidencia_json::jsonb->>'relatorio_papel'=d.papel
 )
 UNION ALL SELECT projeto,ref,ciclo,rodada,COALESCE(papel,''),0,id,status FROM retomada_tentativa WHERE onda_id=? AND status IN ('autorizada','em_envio','enviada','incerta')
 ) a JOIN us u USING(projeto,ref) WHERE u.onda_id=? ORDER BY 1,2,3,4,6,7`, id, id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e EntregaOnda
		var projeto string
		var ref, ciclo int
		if err := rows.Scan(&projeto, &ref, &e.Ciclo, &e.Rodada, &e.Papel, &e.DespachoID, &e.RetomadaID, &e.EstadoEnvio, &ciclo); err != nil {
			return err
		}
		e.US = fmt.Sprintf("%s/%d", projeto, ref)
		switch e.EstadoEnvio {
		case "em_envio", "entrega_incerta", "incerta":
			e.Situacao = "incerta_conferencia"
		default:
			e.Situacao = "em_andamento"
		}
		if ciclo != e.Ciclo {
			e.Situacao = "obsoleta"
		}
		q.Entregas = append(q.Entregas, e)
	}
	return rows.Err()
}

// Limitar antes dos joins. Uma transição de outro SHA, reserva ou versão
// nunca serve como prova de que o relatório da tentativa foi tratado.
// A geração observada pode ter avançado entre despacho e entrega. A
// implementação pode produzir a primeira PR, mas o vínculo deve ser único.
func (q *QuadroEntregas) relatorios(ctx context.Context, tx *tx, p PedidoEntregas) error {
	rows, err := tx.QueryContext(ctx, `WITH eventos AS (
 SELECT seq,evento_uid,onda_id,projeto,ref,ciclo,rodada,tipo,evidencia_json::jsonb ev
 FROM acompanhamento_evento WHERE onda_id=? AND seq>? AND seq<=? AND tipo IN ('relatorio_entregue','relatorio_invalido')
 AND (evidencia_json::jsonb->>'somente_metrica') IS DISTINCT FROM 'true'
 ORDER BY seq LIMIT ?)
 SELECT e.seq,e.evento_uid,e.projeto||'/'||e.ref,e.ciclo,e.rodada,COALESCE(ev->>'relatorio_papel',''),
 COALESCE(d.id,0),COALESCE(t.id,0),COALESCE(t.estado,''),COALESCE(t.despacho_sucessor_id,0),
 CASE WHEN u.ciclo IS DISTINCT FROM e.ciclo OR EXISTS(SELECT 1 FROM revisao_rodada rr WHERE rr.projeto=e.projeto AND rr.ref=e.ref AND rr.ciclo=e.ciclo AND rr.rodada>e.rodada)
 OR d.estado IN ('superado','cancelado') OR t.estado='superada' THEN 'obsoleta'
 WHEN e.tipo='relatorio_invalido' OR d.estado IN ('em_envio','entrega_incerta') OR (ev->>'despacho_id' IS NOT NULL AND d.id IS NULL) THEN 'incerta_conferencia'
 WHEN t.estado='concluida' THEN 'ja_tratada'
 WHEN t.id IS NOT NULL THEN 'transicao_em_andamento'
 WHEN ev->>'relatorio_papel'='revisao' AND lower(r.sha)=lower(ev->>'sha_alvo') THEN 'ja_tratada'
 WHEN ev->>'relatorio_papel'='planejamento' AND `+identidadePRSQL("sp.mr_url")+`=`+identidadePRSQL("ev->>'pr_url'")+` AND
 (u.status IN ('exec','rev','done') OR EXISTS(SELECT 1 FROM pendencia pe WHERE pe.projeto=e.projeto AND pe.ref=e.ref AND pe.tipo='validacao' AND pe.resolvida_em IS NULL)) THEN 'ja_tratada'
 WHEN r.id IS NOT NULL OR EXISTS(SELECT 1 FROM transicao_execucao x WHERE x.onda_id=e.onda_id AND x.projeto=e.projeto AND x.ref=e.ref AND x.ciclo=e.ciclo AND x.rodada=e.rodada AND x.origem_etapa=ev->>'relatorio_papel') THEN 'incerta_conferencia'
 ELSE 'pendente_avaliacao' END
 FROM eventos e LEFT JOIN us u USING(onda_id,projeto,ref)
 LEFT JOIN despacho_execucao d ON d.id::text=ev->>'despacho_id' AND d.onda_id=e.onda_id AND d.projeto=e.projeto AND d.ref=e.ref AND d.ciclo=e.ciclo AND d.rodada=e.rodada AND d.papel=ev->>'relatorio_papel'
 AND d.versao_entrega::text=ev->>'versao_entrega' AND d.reserva_id::text IS NOT DISTINCT FROM (ev->>'reserva_id') AND (d.reserva_geracao::text IS NOT DISTINCT FROM (ev->>'reserva_geracao')
      OR (d.reserva_id IS NOT NULL AND jsonb_typeof(ev->'reserva_geracao')='number'
          AND ev->'reserva_geracao'>to_jsonb(d.reserva_geracao)
          AND EXISTS (SELECT 1 FROM reserva res WHERE res.id=d.reserva_id
                      AND ev->'reserva_geracao'<=to_jsonb(res.geracao))))
 AND (d.sha='' OR lower(d.sha)=lower(ev->>'sha_alvo')) AND (d.pr_url='' OR `+identidadePRSQL("d.pr_url")+`=`+identidadePRSQL("ev->>'pr_url'")+`)
 LEFT JOIN LATERAL (SELECT x.id,x.estado,x.despacho_sucessor_id,count(*) OVER () candidatos FROM transicao_execucao x WHERE x.onda_id=e.onda_id AND x.projeto=e.projeto AND x.ref=e.ref AND x.ciclo=e.ciclo AND x.rodada=e.rodada AND x.origem_etapa=ev->>'relatorio_papel'
 AND (`+identidadePRSQL("x.pr_url")+`=`+identidadePRSQL("ev->>'pr_url'")+`
      OR (x.origem_etapa='implementacao' AND COALESCE(ev->>'pr_url','')=''))
 AND lower(x.sha)=lower(ev->>'sha_alvo') AND x.versao_entrega::text=ev->>'versao_entrega' AND x.relatorio_hash=ev->>'relatorio_hash'
 AND x.reserva_produtora_id::text IS NOT DISTINCT FROM (ev->>'reserva_id') AND x.reserva_produtora_geracao::text IS NOT DISTINCT FROM (ev->>'reserva_geracao')
 LIMIT 1) t ON t.candidatos=1
 LEFT JOIN revisao_rodada r ON r.onda_id=e.onda_id AND r.projeto=e.projeto AND r.ref=e.ref AND r.ciclo=e.ciclo AND r.rodada=e.rodada
 LEFT JOIN spec sp ON sp.projeto=e.projeto AND sp.ref=e.ref ORDER BY e.seq`, p.OndaID, p.Desde, q.Marco, p.Limite+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	for n := 0; rows.Next(); n++ {
		if n == p.Limite {
			q.Proxima = q.Entregas[len(q.Entregas)-1].Seq
			break
		}
		var e EntregaOnda
		if err := rows.Scan(&e.Seq, &e.UID, &e.US, &e.Ciclo, &e.Rodada, &e.Papel, &e.DespachoID, &e.TransicaoID, &e.TransicaoEstado, &e.Sucessor, &e.Situacao); err != nil {
			return err
		}
		q.Entregas = append(q.Entregas, e)
	}
	return rows.Err()
}
