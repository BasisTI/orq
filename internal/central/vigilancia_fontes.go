package central

import (
	"context"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Todo o recorte usa a mesma transação, inclusive quando o daemon já não
// encontrou reservas. A leitura por onda evita RPC ou consulta por US.
func alvosVigilanciaSQL(schema int) string {
	// A abertura da espera justifica a pausa. Trocar o responsável ou
	// escalar o prazo não deve ocultar uma entrega posterior.
	tecnica := "''"
	if schema >= 34 {
		tecnica = `(SELECT max(et.aberta_em) FROM espera_tecnica et
 WHERE (et.onda_id,et.projeto,et.ref,et.ciclo)=(u.onda_id,u.projeto,u.ref,u.ciclo)
 AND et.encerrada_em IS NULL AND NOT et.legado)`
	}
	return `
 SELECT u.projeto,u.ref,u.ciclo,u.status,coalesce(u.rodada,0),coalesce(u.papel,''),
 coalesce(v.amostra,''),coalesce(v.valida,''),coalesce(v.desde,''),coalesce(v.historia,''),coalesce(v.progresso,''),coalesce(v.geracao,0),coalesce(a.id,0),
 coalesce((SELECT max(visto_em) FROM vigilancia_cobertura c WHERE c.onda_id=u.onda_id AND c.maquina_id=? AND c.historia=?
 AND (c.projeto='' OR (c.projeto=u.projeto AND c.ref=u.ref AND c.ciclo=u.ciclo))),''),
 coalesce((SELECT max(ts) FROM evento e WHERE e.onda_id=u.onda_id AND e.projeto=u.projeto AND e.ref=u.ref
 AND (e.tipo IN ('despacho.iniciado','despacho.enviado','despacho.etapa','despacho.envio_reivindicado',
 'transicao.iniciada','transicao.concluida','transicao.bloqueada','us.status','us.revisao','pend.resolver')
 OR (e.tipo='pend.add' AND e.detalhe::jsonb->>'origem' IS DISTINCT FROM 'arquivo'))),''),
 coalesce((SELECT max(ts) FROM evento e WHERE e.onda_id=u.onda_id AND e.projeto=u.projeto AND e.ref=u.ref
 AND e.tipo IN ('reserva.criar','reserva.renovar') AND e.detalhe::jsonb->>'id'=w.id::text
 AND e.detalhe::jsonb->>'geracao'=w.geracao::text),''),
 CASE
 WHEN EXISTS(SELECT 1 FROM pendencia p WHERE p.projeto=u.projeto AND p.ref=u.ref AND p.aberta AND (p.lote_ciclo IS NULL OR p.lote_ciclo=u.ciclo) AND
 ((NOT p.eh_lote AND p.respondida_em IS NULL) OR (p.eh_lote AND EXISTS(
 SELECT 1 FROM pendencia_item i WHERE i.projeto=p.projeto AND i.ref=p.ref AND i.pendencia_numero=p.numero AND i.respondida_em IS NULL)))) THEN 'pendencia'
 WHEN EXISTS(SELECT 1 FROM revisao_classe_decisao d WHERE d.onda_id=u.onda_id AND d.projeto=u.projeto AND d.ref=u.ref AND d.ciclo=u.ciclo
 AND d.status='aberta' AND d.estagio IN ('aguardando_decisao','impedido')
 AND (d.pendencia_numero IS NULL OR NOT EXISTS(SELECT 1 FROM pendencia p WHERE p.projeto=u.projeto AND p.ref=u.ref AND p.numero=d.pendencia_numero
 AND (NOT p.aberta OR p.respondida_em IS NOT NULL OR (p.eh_lote AND NOT EXISTS(SELECT 1 FROM pendencia_item i
 WHERE i.projeto=p.projeto AND i.ref=p.ref AND i.pendencia_numero=p.numero AND i.respondida_em IS NULL)))))) THEN 'decisao'
 WHEN EXISTS(SELECT 1 FROM dependencia d JOIN us b ON b.projeto=d.dep_projeto AND b.ref=d.dep_ref
 WHERE d.projeto=u.projeto AND d.ref=u.ref AND b.status<>'done') THEN 'dependencia'
 WHEN o.ordem='estrita' AND EXISTS(SELECT 1 FROM us b WHERE b.onda_id=u.onda_id AND b.posicao<u.posicao AND b.status<>'done') THEN 'ordem_estrita'
 ELSE '' END,
 greatest(` + tecnica + `, CASE WHEN coalesce(u.espera_motivo,'')<>'' THEN coalesce((
 SELECT CASE WHEN e.detalhe::jsonb->>'limpou'='true' THEN '' ELSE e.ts END
 FROM evento e WHERE e.onda_id=u.onda_id AND e.projeto=u.projeto AND e.ref=u.ref AND e.tipo='us.espera'
 ORDER BY e.id DESC LIMIT 1),u.atualizado_em) ELSE '' END),
 coalesce(w.estado,''),coalesce(w.em,''),coalesce(w.renovada,''),coalesce(w.vence,''),coalesce(w.criada,''),coalesce(w.papel,''),coalesce(w.rodada,0)
 FROM us u JOIN onda o ON o.id=u.onda_id
 LEFT JOIN vigilancia_estado v ON (v.onda_id,v.projeto,v.ref,v.ciclo)=(u.onda_id,u.projeto,u.ref,u.ciclo)
 LEFT JOIN vigilancia_ocorrencia a ON (a.onda_id,a.projeto,a.ref,a.ciclo)=(u.onda_id,u.projeto,u.ref,u.ciclo) AND a.resolvida_em IS NULL
 LEFT JOIN LATERAL (
 SELECT CASE WHEN d.estado IN ('em_envio','entrega_incerta') THEN 'envio_incerto'
 WHEN x.estado_observado IS NULL THEN 'sem_observacao_local'
 WHEN x.estado_observado IN ('working','background_ativo') AND
 (NOT x.vinculo_verificado OR x.falhas_estado>0 OR x.falhas_filhos>0 OR (x.estado_observado='background_ativo' AND NOT x.com_filhos)
 OR (d.id IS NOT NULL AND (d.estado<>'enviado' OR d.pane_id IS DISTINCT FROM r.pane_id OR d.rodada<>x.rodada OR d.reserva_geracao IS DISTINCT FROM r.geracao)))
 THEN 'identidade_indeterminada' ELSE x.estado_observado END estado,
 r.id,r.geracao,x.atualizado_em em, r.renovada_em renovada,r.vence_em vence,r.criada_em criada,x.papel,x.rodada
 FROM reserva r LEFT JOIN acompanhamento_observacao_estado x ON x.reserva_id=r.id AND x.reserva_geracao=r.geracao AND x.maquina_id=r.maquina_id
 AND (x.onda_id,x.projeto,x.ref,x.ciclo)=(u.onda_id,u.projeto,u.ref,u.ciclo) AND x.rodada>=coalesce(u.rodada,1) AND x.papel=coalesce(r.papel,r.papel_atual,x.papel)
 LEFT JOIN despacho_execucao d ON d.reserva_id=r.id AND d.ciclo=u.ciclo AND d.superado_por_id IS NULL
 WHERE (r.onda_id,r.projeto,r.ref)=(u.onda_id,u.projeto,u.ref) AND r.maquina_id=coalesce(o.maquina_id,0)
 AND r.estado='ativa' AND r.liberada_em IS NULL AND r.classe<>'build_pesado'
 ORDER BY x.atualizado_em DESC NULLS LAST,r.id DESC LIMIT 1
 ) w ON true
 WHERE u.onda_id=? ORDER BY u.projeto,u.ref`
}

type sinalWorker struct {
	estado, em, renovada, vence, criada, papel, progresso string
	rodada                                                int
}

func (s *Store) carregarAlvos(ctx context.Context, tx *tx, o ondaVigiada, gravar bool) ([]alvoVigiado, error) {
	entregas, err := entregasVigilancia(ctx, tx, o)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, alvosVigilanciaSQL(s.ultima), o.maquina, o.historia, o.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []alvoVigiado
	for rows.Next() {
		var a alvoVigiado
		var status, cobertura, espera, esperaEm string
		var w sinalWorker
		if err = rows.Scan(&a.us.Projeto, &a.us.Ref, &a.Ciclo, &status, &a.Rodada, &a.Papel,
			&a.Ultima, &a.valida, &a.Desde, &a.historia, &a.progresso, &a.geracao, &a.Ocorrencia,
			&cobertura, &a.avancou, &w.progresso, &espera, &esperaEm, &w.estado, &w.em, &w.renovada, &w.vence, &w.criada, &w.papel, &w.rodada); err != nil {
			return nil, err
		}
		a.Onda, a.Coordenador, a.US, a.Pane = o.id, o.coord, a.us.Chave(), o.pane
		// Uma falha silenciosa, timeout ou adaptador ausente não pode
		// reutilizar a última leitura working para cruzar o limiar.
		if gravar && w.em != "" && w.em <= a.Ultima && (w.estado == "working" || w.estado == "background_ativo") {
			w.estado = "sem_observacao_local"
		}
		a.classificar(o, entregas[a.us], w, status, cobertura, espera, esperaEm)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (a *alvoVigiado) classificar(o ondaVigiada, e resumoEntregas, w sinalWorker, status, cobertura, espera, esperaEm string) {
	a.Evidencia, a.Fato = w.estado, w.em
	a.Cobertura = cobertura
	ativo := w.estado == "working" || w.estado == "background_ativo"
	if w.papel != "" {
		a.Papel, a.Rodada = w.papel, w.rodada
	}
	if len(e.pendentes) > 0 {
		a.Entregas = e.pendentes
		a.Evidencia, a.Fato, a.Papel, a.Rodada = "relatorio_entregue", e.desde, e.papel, e.rodada
		a.avancou = max(a.avancou, e.progresso)
	}
	switch {
	case o.encerrada || status == "done":
		a.fim = true
		motivo := "us_concluida"
		if o.encerrada {
			motivo = "onda_encerrada"
		}
		a.diagnostico("encerrado", motivo, "Nenhuma")
	case o.pausada:
		a.diagnostico("espera_legitima", "onda_pausada", "Retomar a onda quando estiver pronta para seguir")
	case o.falha != "":
		a.diagnostico("indisponivel", o.falha, "Conferir máquina, suspensão e versão do daemon")
	case espera != "":
		a.diagnostico("espera_legitima", espera, "Aguardar a liberação do impedimento")
	case len(a.Entregas) > 0:
		if esperaEm > e.ultima && !ativo {
			a.diagnostico("espera_legitima", "espera_registrada", "Conferir motivo de espera")
			return
		}
		motivo := "entrega_sem_processamento"
		if e.interrompida {
			motivo = "transicao_sem_progresso"
		}
		if e.vencida {
			motivo = "entrega_reserva_vencida"
		}
		a.diagnostico("observando", motivo, "Conferir a entrega e o plano da transição sem reenviar")
	case e.duvida != "":
		a.diagnostico("indeterminado", e.duvida, "Conferir a versão do relatório e a cabeça da PR")
	case ativo && recenteVigilancia(o.agora, w.em, lacunaVigilancia):
		// Renovação é progresso apenas para a tentativa que ainda executa.
		if o.pane == "working" {
			a.avancou = max(a.avancou, w.progresso)
		}
		switch {
		case cobertura >= w.criada && recenteVigilancia(o.agora, cobertura, lacunaVigilancia):
			a.diagnostico("em_curso", "acompanhamento_ativo", "Manter acompanhamento")
		case cobertura == "" && w.renovada > w.criada && recenteVigilancia(o.agora, w.renovada, TTLPadraoReserva) && w.vence > o.agora.Format(time.RFC3339):
			a.diagnostico("em_curso", "renovacao_da_tentativa", "Manter acompanhamento")
		default:
			motivo := "worker_sem_acompanhamento"
			if cobertura == "" {
				motivo = "sem_sinal_acompanhamento_observavel"
			}
			if w.vence <= o.agora.Format(time.RFC3339) {
				motivo = "worker_ativo_reserva_vencida"
			}
			a.Fato = w.criada
			a.diagnostico("observando", motivo, "Verificar worker e retomar acompanhamento sem novo despacho")
		}
	case e.processada != "":
		a.diagnostico("processada", e.processada, "Conferir o estado da transição")
	case w.estado == "envio_incerto":
		a.diagnostico("indeterminado", w.estado, "Reconciliar a tentativa sem reenviar")
	case w.estado == "sem_observacao_local":
		a.pausa = recenteVigilancia(o.agora, w.em, lacunaVigilancia)
		a.diagnostico("indisponivel", "sem_observacao_local", "Conferir adaptadores do daemon e observação do worker")
	case w.estado != "" && (!recenteVigilancia(o.agora, w.em, lacunaVigilancia) || ativo):
		a.diagnostico("indisponivel", "observacao_ausente_ou_vencida", "Conferir adaptadores do daemon e observação do worker")
	case w.estado == "estado_desconhecido" || w.estado == "fonte_indisponivel" || w.estado == "identidade_indeterminada" || w.estado == "entrega_tardia":
		a.pausa = w.estado == "estado_desconhecido" && recenteVigilancia(o.agora, w.em, lacunaVigilancia)
		a.diagnostico("indeterminado", w.estado, "Conferir a identidade e a evidência do worker")
	case w.estado == "pane_sumido" || w.estado == "parado" || w.estado == "bloqueado":
		a.diagnostico("impedimento", w.estado, "Conferir o impedimento do worker")
	case w.estado != "":
		a.diagnostico("espera_legitima", w.estado, "Conferir estado do worker")
	case esperaEm != "":
		a.diagnostico("espera_legitima", "espera_registrada", "Aguardar a condição registrada")
	default:
		a.diagnostico("sem_alvo", "sem_worker_ou_entrega", "Nenhuma")
	}
	if a.candidato {
		switch o.pane {
		case "working":
			// Progresso recente reinicia o prazo de abertura, mas não comprova
			// processamento. A ocorrência persiste enquanto houver entrega pendente.
			if a.Ocorrencia != 0 {
				a.Motivo = "sem_evidencia_no_alvo_em_working"
			} else if a.avancou >= a.Fato && recenteVigilancia(o.agora, a.avancou, lacunaVigilancia) {
				a.Situacao, a.Motivo = "em_curso", "progresso_no_alvo"
			}
		case "blocked":
			a.diagnostico("impedimento", "coordenador_bloqueado", "Conferir bloqueio do coordenador")
		case "herdr_indisponivel", "desconhecido":
			a.pausa = true
			a.diagnostico("indeterminado", o.pane, "Conferir o Herdr e a máquina da onda")
		}
	}
}

type resumoEntregas struct {
	pendentes                                           []EntregaVigilancia
	desde, ultima, papel, duvida, processada, progresso string
	rodada                                              int
	vencida, interrompida                               bool
}

// Uma transição incompleta impede que os registros auxiliares gerados por
// IniciarTransicao sejam interpretados como uma conclusão manual.
var entregasVigilanciaSQL = `
 WITH fatos AS (
 SELECT onda_id,projeto,ref,ciclo,rodada,evidencia_json::jsonb ev,registrado_em, false vencida,tipo,seq
 FROM acompanhamento_evento WHERE onda_id=? AND geracao_historia=? AND maquina_id=? AND tipo IN ('relatorio_entregue','relatorio_invalido')
 AND (evidencia_json::jsonb->>'somente_metrica') IS DISTINCT FROM 'true'
 UNION ALL
 SELECT onda_id,projeto,ref,ciclo,rodada,evidencia_json::jsonb,registrado_em,true,'relatorio_entregue',(evidencia_json::jsonb->>'apos_seq')::bigint
 FROM vigilancia_entrega WHERE onda_id=? AND geracao_historia=? AND maquina_id=?
 ), dados AS (
 SELECT f.*,ev->>'relatorio_papel' papel,lower(ev->>'sha_alvo') sha,` + identidadePRSQL("coalesce(ev->>'pr_url','')") + ` pr,
 (ev->>'reserva_id')::bigint reserva,(ev->>'reserva_geracao')::bigint geracao,
 coalesce((ev->>'versao_entrega')::bigint,1) versao FROM fatos f
 ), validas AS (
 SELECT DISTINCT ON (d.reserva,d.geracao,d.rodada,d.ciclo,d.versao,d.pr,d.ev->>'relatorio_hash')
 d.*,(SELECT count(*) FROM mr m WHERE m.projeto=d.projeto AND m.ref=d.ref) total_pr
 FROM dados d WHERE d.tipo='relatorio_entregue'
 ORDER BY d.reserva,d.geracao,d.rodada,d.ciclo,d.versao,d.pr,d.ev->>'relatorio_hash',d.registrado_em,d.vencida
 )
 SELECT f.projeto,f.ref,f.rodada,f.papel,f.sha,f.versao,f.registrado_em,f.vencida,
 coalesce(m.url,''),lower(coalesce(c.valor::jsonb->>'sha','')),coalesce(c.valor::jsonb->>'sha_em',c.valor_em,''),c.erro_codigo IS NOT NULL,
 (f.pr<>'' OR f.total_pr>0) AND m.id IS NULL,
 EXISTS(SELECT 1 FROM dados b WHERE b.reserva=f.reserva AND b.geracao=f.geracao AND b.rodada=f.rodada AND b.ciclo=f.ciclo AND b.versao=f.versao
 AND ((b.tipo='relatorio_invalido' AND (b.pr='' OR b.pr=coalesce(nullif(f.pr,''),` + identidadePRSQL("m.url") + `))
 AND (b.seq>f.seq OR (f.seq IS NULL AND b.registrado_em>f.registrado_em))) OR
 (b.tipo='relatorio_entregue' AND b.pr=f.pr AND b.ev->>'relatorio_hash'<>f.ev->>'relatorio_hash'))),
 coalesce(t.estado,''),coalesce(t.atualizado_em,''),
 t.id IS NOT NULL AND (t.reserva_produtora_id IS DISTINCT FROM f.reserva OR t.reserva_produtora_geracao IS DISTINCT FROM f.geracao OR
 (coalesce(t.relatorio_hash,'')<>'' AND t.relatorio_hash<>f.ev->>'relatorio_hash')),
 CASE WHEN f.papel='implementacao' THEN EXISTS(SELECT 1 FROM entrega_rodada er WHERE
 (er.onda_id,er.projeto,er.ref,er.ciclo,er.rodada,er.versao,lower(er.sha),` + identidadePRSQL("er.pr_url") + `)=(f.onda_id,f.projeto,f.ref,f.ciclo,f.rodada,f.versao,f.sha,` + identidadePRSQL("coalesce(m.url,'')") + `))
 WHEN f.papel='revisao' THEN EXISTS(SELECT 1 FROM revisao_pr_aprovacao rp WHERE
 (rp.onda_id,rp.projeto,rp.ref,rp.ciclo,rp.rodada,rp.versao,lower(rp.sha),` + identidadePRSQL("rp.pr_url") + `)=(f.onda_id,f.projeto,f.ref,f.ciclo,f.rodada,f.versao,f.sha,` + identidadePRSQL("coalesce(m.url,'')") + `))
 OR (f.total_pr=1 AND EXISTS(SELECT 1 FROM revisao_rodada rr WHERE
 (rr.onda_id,rr.projeto,rr.ref,rr.ciclo,rr.rodada)=(f.onda_id,f.projeto,f.ref,f.ciclo,f.rodada) AND (lower(rr.sha)=f.sha OR (coalesce(rr.sha,'')='' AND
 (rr.reserva_id=f.reserva OR (rr.reserva_id IS NULL AND rr.atualizada_em>=f.registrado_em))))))
 ELSE false END
 FROM validas f JOIN us u ON (u.onda_id,u.projeto,u.ref,u.ciclo)=(f.onda_id,f.projeto,f.ref,f.ciclo)
 JOIN reserva r ON r.id=f.reserva AND r.geracao=f.geracao AND r.onda_id=f.onda_id AND r.projeto=f.projeto AND r.ref=f.ref AND coalesce(r.papel,f.papel)=f.papel
 LEFT JOIN despacho_execucao d ON d.id=(f.ev->>'despacho_id')::bigint
 LEFT JOIN LATERAL (
 SELECT mr.id,mr.url,count(*) OVER () candidatas FROM mr
 WHERE mr.projeto=f.projeto AND mr.ref=f.ref AND (` + identidadePRSQL("mr.url") + `=f.pr OR (f.pr='' AND f.total_pr=1))
 LIMIT 1
 ) m ON m.candidatas=1
 LEFT JOIN cache c ON c.fonte='mr' AND c.chave=m.url
 LEFT JOIN LATERAL (
 SELECT * FROM transicao_execucao t WHERE
 (t.onda_id,t.projeto,t.ref,t.ciclo,t.rodada,t.origem_etapa,t.versao_entrega,lower(t.sha),` + identidadePRSQL("t.pr_url") + `)
 =(f.onda_id,f.projeto,f.ref,f.ciclo,f.rodada,f.papel,f.versao,f.sha,` + identidadePRSQL("coalesce(m.url,'')") + `)
 ORDER BY (t.estado='superada'),t.id DESC LIMIT 1
 ) t ON true
 WHERE f.rodada>=coalesce(u.rodada,1) AND NOT EXISTS(SELECT 1 FROM revisao_rodada rr WHERE rr.projeto=f.projeto AND rr.ref=f.ref AND rr.ciclo=f.ciclo AND rr.rodada>f.rodada)
 AND (f.ev->>'despacho_id' IS NULL OR (d.ciclo=f.ciclo AND d.rodada=f.rodada AND d.reserva_id=r.id AND d.reserva_geracao=r.geracao AND d.superado_por_id IS NULL AND d.estado NOT IN ('cancelado','superado')))
 ORDER BY f.registrado_em,f.pr,f.vencida`

func entregasVigilancia(ctx context.Context, tx *tx, o ondaVigiada) (map[refs.US]resumoEntregas, error) {
	out := map[refs.US]resumoEntregas{}
	rows, err := tx.QueryContext(ctx, entregasVigilanciaSQL, o.id, o.historia, o.maquina, o.id, o.historia, o.maquina)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u refs.US
		var item EntregaVigilancia
		var rodada int
		var papel, em, sha, cache, estado, avanco string
		var falha, ambigua, conflito, divergente, manual bool
		if err = rows.Scan(&u.Projeto, &u.Ref, &rodada, &papel, &item.SHA, &item.Versao, &em, &item.Vencida, &item.PR, &sha, &cache, &falha, &ambigua, &conflito, &estado, &avanco, &divergente, &manual); err != nil {
			return nil, err
		}
		e := out[u]
		switch {
		case conflito || ambigua || divergente:
			e.duvida = "entrega_ambigua"
		case item.PR != "" && (falha || !validarHexSHA(sha, true) || !recenteVigilancia(o.agora, cache, PrazoVencido[FonteMR])):
			e.duvida = "cache_mr_indisponivel"
		case item.PR != "" && sha != item.SHA:
			e.processada = "sha_superado"
		case estado == "" && manual:
			e.processada = "registro_manual"
		case estado == "concluida" || estado == "aguardando_sucessor" || estado == "aguardando_ci" || estado == "aguardando_merge_humano" || estado == "aguardando_redesenho" || estado == "aguardando_decisao" || estado == "impedida":
			e.processada = estado
		default:
			if e.desde == "" {
				e.desde, e.papel, e.rodada = em, papel, rodada
			}
			e.ultima = max(e.ultima, em)
			e.vencida = e.vencida || item.Vencida
			if estado == "em_andamento" {
				e.interrompida = true
				e.progresso = max(e.progresso, avanco)
			}
			e.pendentes = append(e.pendentes, item)
		}
		out[u] = e
	}
	return out, rows.Err()
}
