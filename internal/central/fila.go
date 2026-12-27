package central

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// A onda e a US vêm de usAlvo, o ciclo, papel e rodada vêm do marco.
// Uma evidência ausente não autoriza escolher entre duas oportunidades.
type identidadeFila struct {
	transicao int64
	pr, sha   string
}

func identidadeDespacho(d *DespachoExecucao) identidadeFila {
	if d == nil {
		return identidadeFila{}
	}
	pr, _ := canonicalizarURLPR(d.PRURL)
	i := identidadeFila{pr: pr, sha: strings.ToLower(d.SHA)}
	if d.TransicaoOrigemID != nil {
		i.transicao = *d.TransicaoOrigemID
	}
	return i
}

func (i identidadeFila) corresponde(t identidadeFila) bool {
	return (i.transicao == 0 || i.transicao == t.transicao) && (i.pr == "" || i.pr == t.pr) && (i.sha == "" || i.sha == t.sha)
}

func (s *Store) liberarRevisaoCITx(ctx context.Context, tx *tx, a usAlvo, ciclo int, pr, sha string, tr int64) error {
	if s.ultima < 32 {
		return nil
	}
	pr, _ = canonicalizarURLPR(pr)
	return s.filaTx(ctx, tx, a, marco{ciclo: ciclo, papel: "revisao"}, "", identidadeFila{tr, pr, sha}, true)
}

type oportunidadeRevisao struct {
	identidadeFila
	rodada int
	em     string
}

type resultadoCIFila struct {
	em, aceite, sha string
}

// A CI conserva a grafia da forja. Use o último evento de cada PR canônica,
// inclusive quando a grafia mudou entre eventos ou antes da migração.
func resultadosCIFilaTx(ctx context.Context, tx *tx, a usAlvo, ciclo int) (map[string]resultadoCIFila, error) {
	rows, err := tx.QueryContext(ctx, `SELECT url,registrado_em,aceite,sha FROM (
 SELECT DISTINCT ON (e.evidencia_json::jsonb->>'mr_url') e.seq,e.registrado_em,
 e.evidencia_json::jsonb->>'mr_url' AS url,
 coalesce(e.evidencia_json::jsonb->>'estado_aceite','') AS aceite,
 coalesce(e.evidencia_json::jsonb->>'sha','') AS sha
 FROM acompanhamento_evento e
 WHERE e.onda_id=? AND e.projeto=? AND e.ref=? AND e.ciclo=? AND e.tipo=?
 AND e.evidencia_json::jsonb->>'mr_url' IS NOT NULL
 ORDER BY e.evidencia_json::jsonb->>'mr_url',e.seq DESC
 ) ultimos ORDER BY seq DESC`, a.ondaID, a.Projeto, a.Ref, ciclo, TipoEventoCIResultado)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	porPR := map[string]resultadoCIFila{}
	for rows.Next() {
		var url string
		var r resultadoCIFila
		if err := rows.Scan(&url, &r.em, &r.aceite, &r.sha); err != nil {
			return nil, err
		}
		pr, err := canonicalizarURLPR(url)
		if _, ok := porPR[pr]; err == nil && !ok {
			porPR[pr] = r
		}
	}
	return porPR, rows.Err()
}

// O segundo fato entre entrega e aceite libera a fila. Para consumir,
// só concorrem aberturas ainda livres. Nunca desempatar por ordem de chegada.
func oportunidadeTx(ctx context.Context, tx *tx, a usAlvo, m marco, i identidadeFila, abrir bool) (*oportunidadeRevisao, error) {
	ci, err := resultadosCIFilaTx(ctx, tx, a, m.ciclo)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.rodada,t.pr_url,t.sha,t.criado_em
 FROM transicao_execucao t
 WHERE t.onda_id=? AND t.projeto=? AND t.ref=? AND t.ciclo=?
 AND t.origem_etapa='implementacao' AND t.estado NOT IN ('superada','concluida')
 AND (?=0 OR t.rodada=?)
 AND (? OR EXISTS(SELECT 1 FROM telemetria_evento f WHERE f.onda_id=t.onda_id AND f.projeto=t.projeto
 AND f.ref=t.ref AND f.ciclo=t.ciclo AND f.rodada=t.rodada AND f.papel='revisao' AND f.tipo='elegivel'
 AND f.referencia='fila-tr:'||t.id AND f.chave LIKE 'auto:%'))`,
		a.ondaID, a.Projeto, a.Ref, m.ciclo, m.rodada, m.rodada, abrir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var unica *oportunidadeRevisao
	for rows.Next() {
		var t oportunidadeRevisao
		if err := rows.Scan(&t.transicao, &t.rodada, &t.pr, &t.sha, &t.em); err != nil {
			return nil, err
		}
		t.pr, err = canonicalizarURLPR(t.pr)
		r, ok := ci[t.pr]
		if err != nil || !ok || r.aceite != EstadoAceiteAceita || r.sha != t.sha {
			continue
		}
		t.em = max(t.em, r.em)
		if !i.corresponde(t.identidadeFila) {
			continue
		}
		if unica != nil {
			return nil, nil
		}
		unica = &t
	}
	return unica, rows.Err()
}

// Ao receber CI ou entrega tardia, considerar também os envios manuais
// sem transição e os inícios por status ainda sem fila atribuída.
func revisaoIniciadaTx(ctx context.Context, tx *tx, a usAlvo, m marco, t identidadeFila) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT transicao_origem_id,pr_url,sha FROM despacho_execucao
 WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND rodada=? AND papel='revisao' AND enviado_em IS NOT NULL`, a.ondaID, a.Projeto, a.Ref, m.ciclo, m.rodada)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var d DespachoExecucao
		if err := rows.Scan(&d.TransicaoOrigemID, &d.PRURL, &d.SHA); err != nil {
			return false, err
		}
		if identidadeDespacho(&d).corresponde(t) {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	var iniciou bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telemetria_evento d
 WHERE d.onda_id=? AND d.projeto=? AND d.ref=? AND d.ciclo=? AND d.rodada=? AND d.papel='revisao'
 AND (d.sha IS NULL OR d.sha=?) AND d.tipo='despacho' AND d.chave LIKE 'auto:despacho:%'
 AND NOT EXISTS(SELECT 1 FROM telemetria_evento f WHERE f.onda_id=d.onda_id AND f.projeto=d.projeto
 AND f.ref=d.ref AND f.ciclo=d.ciclo AND f.rodada=d.rodada AND f.papel=d.papel AND f.tipo='elegivel' AND f.referencia=d.referencia))`,
		a.ondaID, a.Projeto, a.Ref, m.ciclo, m.rodada, t.sha).Scan(&iniciou)
	return iniciou, err
}

// filaTx é chamada sob a trava de escrita. A chave da abertura permanece
// imutável quando a referência passa a apontar para a tentativa consumidora.
func (s *Store) filaTx(ctx context.Context, tx *tx, a usAlvo, m marco, em string, i identidadeFila, abrir bool) error {
	ref := fmt.Sprintf("fila:%d", a.ondaID)
	if m.papel == "revisao" {
		t, err := oportunidadeTx(ctx, tx, a, m, i, abrir)
		if err != nil || t == nil {
			return err
		}
		ref = fmt.Sprintf("fila-tr:%d", t.transicao)
		if abrir {
			m.rodada = t.rodada
			m.ref = ref
			if iniciou, err := revisaoIniciadaTx(ctx, tx, a, m, t.identidadeFila); err != nil || iniciou {
				return err
			}
			return s.marcoTx(ctx, tx, a, m, "elegivel", t.em, &t.sha)
		}
	} else if abrir {
		var iniciou bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telemetria_evento WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND tipo='despacho'
 AND ((?=0 AND papel IN ('implementacao','planejamento')) OR (rodada=? AND papel=?)))`, a.ondaID, a.Projeto, a.Ref, m.ciclo, m.rodada, m.rodada, m.papel).Scan(&iniciou)
		if err != nil || iniciou {
			return err
		}
		return s.marcoTx(ctx, tx, a, m, "elegivel", em, nil)
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM telemetria_evento WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND tipo='elegivel'
 AND chave LIKE 'auto:%' AND referencia=? AND (papel IS NULL OR (papel=? AND rodada=?)) AND origem_em<=?
 ORDER BY papel IS NULL,id DESC LIMIT 1`, a.ondaID, a.Projeto, a.Ref, m.ciclo, ref, m.papel, m.rodada, em).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE telemetria_evento SET papel=?,rodada=?,referencia=? WHERE id=?", m.papel, m.rodada, m.ref, id)
	return err
}
