package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

func chaveCurta(k string) string {
	if len(k) <= LimiteChaveTelemetria {
		return k
	}
	return fmt.Sprintf("auto:%x", sha256.Sum256([]byte(k)))
}

func referenciaReserva(id int64, pr string) string {
	pr, _ = canonicalizarURLPR(pr)
	r := fmt.Sprintf("res:%d", id)
	if pr != "" {
		r += fmt.Sprintf(":%x", sha256.Sum256([]byte(pr)))
	}
	return r
}
func refDesp(d DespachoExecucao) string {
	if d.ReservaID != nil {
		return referenciaReserva(*d.ReservaID, d.PRURL)
	}
	return fmt.Sprintf("desp:%d", d.ID)
}
func refTr(t TransicaoExecucao) string {
	if t.ReservaProdutoraID != nil {
		return referenciaReserva(*t.ReservaProdutoraID, t.PRURL)
	}
	return fmt.Sprintf("tr:%d", t.ID)
}

type marco struct {
	ciclo, rodada int
	papel, ref    string
}

func (m marco) chave(tipo string) string {
	return chaveCurta(fmt.Sprintf("auto:%s:c%d:r%d:%s:%s", tipo, m.ciclo, m.rodada, m.papel, m.ref))
}

// A mesma tentativa observada pelo daemon, transição e cliente antigo tem uma só chave.
func (s *Store) marcoTx(ctx context.Context, tx *tx, a usAlvo, m marco, tipo, origem string, sha *string) error {
	return s.registrarMarcoTx(ctx, tx, a, m, tipo, origem, sha, nil)
}

func (s *Store) registrarMarcoTx(ctx context.Context, tx *tx, a usAlvo, m marco, tipo, origem string, sha, causa *string) error {
	espera := tipo == "elegivel" || strings.HasPrefix(m.ref, "pend:")
	if m.ciclo < 1 || (!espera && (m.rodada < 1 || !contem(Papeis, m.papel))) {
		return nil
	}
	n := NovoEventoTelemetria{Ciclo: &m.ciclo, Rodada: &m.rodada, Papel: &m.papel, Referencia: &m.ref, Tipo: tipo, Chave: m.chave(tipo), SHA: sha}
	n.Causa = causa
	if m.rodada < 1 {
		n.Rodada = nil
	}
	if m.papel == "" {
		n.Papel = nil
	}
	if m.ref == "" {
		n.Referencia = nil
	}
	if tipo == "relatorio_disponivel" || tipo == "revisao_fim" {
		// A promoção mantém ID, chave do diário e a primeira observação.
		if err := reconciliarEntregaTx(ctx, tx, a, m, &n); err != nil {
			return err
		}
	}
	if origem != "" {
		n.OrigemEm = &origem
	}
	return s.telemetriaTx(ctx, tx, nil, a, n, &ResultadoTelemetria{})
}

func (s *Store) inicioTx(ctx context.Context, tx *tx, a usAlvo, c, r int, papel, ref, em string, d *DespachoExecucao) error {
	m := marco{c, r, papel, ref}
	if err := s.filaTx(ctx, tx, a, m, em, d); err != nil {
		return err
	}
	// Conserva a identidade pública da operação, inclusive a tentativa :tN.
	if d != nil {
		n := NovoEventoTelemetria{Tipo: "despacho", Chave: chaveOperacaoDespacho(d.ChaveIdempotente), Ciclo: &c, Rodada: &r, Papel: &papel, Referencia: &ref, OrigemEm: &em}
		if err := s.telemetriaTx(ctx, tx, nil, a, n, &ResultadoTelemetria{}); err != nil {
			return err
		}
	} else if err := s.marcoTx(ctx, tx, a, m, "despacho", em, nil); err != nil {
		return err
	}
	if err := s.retomarPendenciasTx(ctx, tx, a, c, em); err != nil {
		return err
	}
	if papel == "revisao" {
		return s.marcoTx(ctx, tx, a, m, "revisao_inicio", em, nil)
	}
	return nil
}

func tipoEntrega(papel string) string {
	if papel == "revisao" {
		return "revisao_fim"
	}
	return "relatorio_disponivel"
}

func chaveOperacaoDespacho(operacao string) string {
	return chaveCurta("despacho:" + operacao)
}

// O cliente v18/v19 publica revisao_inicio com a chave da transição antes de
// persistir despacho_sucessor_id. Nesse intervalo o vínculo é transicao_origem_id.
func equivalenteTx(ctx context.Context, tx *tx, a usAlvo, tipo, k string) (EventoTelemetria, bool, error) {
	var m marco
	var err error
	if tipo == "despacho" || tipo == "revisao_inicio" {
		where := "chave_idempotente = ?"
		if tipo == "revisao_inicio" {
			where = "transicao_origem_id IN (SELECT id FROM transicao_execucao WHERE chave_idempotente = ?) AND papel='revisao'"
		}
		var d DespachoExecucao
		d, err = lerDespachoExecucaoRow(tx.QueryRowContext(ctx, "SELECT "+colsDespachoExecucao+" FROM despacho_execucao WHERE "+where+" AND onda_id=? AND projeto=? AND ref=? AND enviado_em IS NOT NULL ORDER BY id DESC LIMIT 1", k, a.ondaID, a.Projeto, a.Ref))
		m = marco{d.Ciclo, d.Rodada, d.Papel, refDesp(d)}
	} else {
		var t TransicaoExecucao
		t, err = lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, "SELECT "+colsTransicaoExecucao+" FROM transicao_execucao WHERE chave_idempotente=? AND onda_id=? AND projeto=? AND ref=?", k, a.ondaID, a.Projeto, a.Ref))
		m = marco{t.Ciclo, t.Rodada, t.OrigemEtapa, refTr(t)}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return EventoTelemetria{}, false, nil
	}
	if err != nil {
		return EventoTelemetria{}, false, err
	}
	if tipo == "despacho" {
		// Um bloqueio posterior só impede envios novos. Preserva também o
		// fallback de bancos que gravavam a chave automática da reserva.
		ev, ok, err := lerTelemetriaPorChave(ctx, tx, a.Projeto, a.Ref, tipo, chaveOperacaoDespacho(k))
		if err != nil || ok {
			return ev, ok, err
		}
	}
	ev, ok, err := lerTelemetriaPorChave(ctx, tx, a.Projeto, a.Ref, tipo, m.chave(tipo))
	if err != nil || ok || !strings.HasPrefix(m.ref, "res:") || strings.Count(m.ref, ":") != 2 {
		return ev, ok, err
	}
	base := m
	base.ref = m.ref[:strings.LastIndexByte(m.ref, ':')]
	ev, ok, err = lerTelemetriaPorChave(ctx, tx, a.Projeto, a.Ref, tipo, base.chave(tipo))
	return ev, ok && strVal(ev.Referencia) == m.ref, err
}

// A reserva identifica a tentativa antes da criação da PR. Se já houve
// medição, vincula a primeira URL comprovada sem substituir uma PR anterior.
func reconciliarEntregaTx(ctx context.Context, tx *tx, a usAlvo, m marco, n *NovoEventoTelemetria) error {
	if !strings.HasPrefix(m.ref, "res:") {
		return nil
	}
	base := m
	if strings.Count(m.ref, ":") == 2 {
		base.ref = m.ref[:strings.LastIndexByte(m.ref, ':')]
	}
	original, existe, err := lerTelemetriaPorChave(ctx, tx, a.Projeto, a.Ref, n.Tipo, base.chave(n.Tipo))
	if err != nil {
		return err
	}
	if !existe && m.ref == base.ref {
		// Replay sem URL após a transição. Só uma entrega inequívoca pode ser reutilizada.
		var k sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT CASE WHEN count(*)=1 THEN min(chave) END FROM telemetria_evento
 WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND rodada=? AND papel=? AND tipo=?
 AND chave LIKE 'auto:%' AND referencia LIKE ? AND (sha IS NULL OR CAST(? AS text) IS NULL OR sha=?)`,
			a.ondaID, a.Projeto, a.Ref, m.ciclo, m.rodada, m.papel, n.Tipo, m.ref+":%", n.SHA, n.SHA).Scan(&k)
		if err != nil {
			return err
		}
		if k.Valid {
			n.Chave = k.String
		}
	}
	if existe && original.OndaID == a.ondaID && (original.SHA == nil || n.SHA == nil || *original.SHA == *n.SHA) && (strVal(original.Referencia) == m.ref || strVal(original.Referencia) == base.ref) {
		n.Chave = original.Chave
		if m.ref != base.ref && strVal(original.Referencia) == base.ref {
			if _, err := tx.ExecContext(ctx, "UPDATE telemetria_evento SET referencia=? WHERE id=?", m.ref, original.ID); err != nil {
				return err
			}
		}
	}
	if n.Causa == nil {
		_, err = tx.ExecContext(ctx, `UPDATE telemetria_evento SET causa=NULL WHERE onda_id=? AND projeto=? AND ref=? AND tipo=? AND chave=? AND causa IN ('entrega_historica','entrega_ausente')`, a.ondaID, a.Projeto, a.Ref, n.Tipo, n.Chave)
	}
	return err
}

func (s *Store) pendenciaMarcoTx(ctx context.Context, tx *tx, e evento, em string) error {
	if n, _ := e.detalhe["faltantes"].(int); n > 0 {
		return nil
	}
	id, _ := e.detalhe["id"].(string)
	if id == "" {
		return nil
	}
	a := usAlvo{US: refs.US{Projeto: e.projeto, Ref: e.ref}, ondaID: e.ondaID, coordenador: e.coordenador}
	m := marco{ref: chaveCurta(fmt.Sprintf("pend:%d:%s", a.ondaID, id))}
	tipo := "bloqueio"
	var err error
	if e.tipo == "pend.add" {
		err = tx.QueryRowContext(ctx, `SELECT ciclo,COALESCE(papel,''),COALESCE(rodada,0) FROM us WHERE projeto=? AND ref=? AND onda_id=?`, a.Projeto, a.Ref, a.ondaID).Scan(&m.ciclo, &m.papel, &m.rodada)
	} else {
		// Resolver sem resposta (inclusive baixa administrativa) não comprova envio.
		if e.tipo == "pend.resolver" && e.detalhe["resposta"] == nil {
			return nil
		}
		tipo = "resposta"
		err = tx.QueryRowContext(ctx, `SELECT ciclo,COALESCE(papel,''),COALESCE(rodada,0) FROM telemetria_evento WHERE projeto=? AND ref=? AND onda_id=? AND tipo='bloqueio' AND referencia=? AND chave LIKE 'auto:%' ORDER BY id DESC LIMIT 1`, a.Projeto, a.Ref, a.ondaID, m.ref).Scan(&m.ciclo, &m.papel, &m.rodada)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.marcoTx(ctx, tx, a, m, tipo, em, nil)
}

func (s *Store) retomarPendenciasTx(ctx context.Context, tx *tx, a usAlvo, ciclo int, em string) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(r.papel,''),COALESCE(r.rodada,0),r.referencia
 FROM telemetria_evento r WHERE r.onda_id=? AND r.projeto=? AND r.ref=? AND r.ciclo=? AND r.tipo='resposta'
 AND r.chave LIKE 'auto:%' AND r.referencia LIKE 'pend:%' AND r.origem_em<=?
 AND NOT EXISTS(SELECT 1 FROM telemetria_evento t WHERE t.onda_id=r.onda_id AND t.projeto=r.projeto AND t.ref=r.ref AND t.ciclo=r.ciclo AND t.tipo='retomada' AND t.referencia=r.referencia) ORDER BY r.id`, a.ondaID, a.Projeto, a.Ref, ciclo, em)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pendentes []marco
	for rows.Next() {
		m := marco{ciclo: ciclo}
		if err := rows.Scan(&m.papel, &m.rodada, &m.ref); err != nil {
			return err
		}
		pendentes = append(pendentes, m)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range pendentes {
		if err := s.marcoTx(ctx, tx, a, m, "retomada", em, nil); err != nil {
			return err
		}
	}
	return nil
}

func mesmaReservaMarco(e EventoTelemetria, id int64) bool {
	r := referenciaReserva(id, "")
	return strVal(e.Referencia) == r || strings.HasPrefix(strVal(e.Referencia), r+":")
}

// A primeira fila ainda não tem papel nem rodada. O despacho completa
// sua identidade sem deslocar o instante de liberação.
func (s *Store) elegiveisTx(ctx context.Context, tx *tx, id int64, det map[string]any) error {
	os, err := s.carregarOndas(ctx, tx, "WHERE id = ?", id)
	if err != nil || len(os) == 0 {
		return err
	}
	livres := map[string]int{}
	elegiveis := map[string]bool{}
	for _, k := range proxima(os[0]).Elegiveis {
		elegiveis[k] = true
	}
	for _, u := range os[0].US {
		if elegiveis[u.Chave] || elegiveis[u.ID] {
			livres[u.Chave] = u.Ciclo
			a := usAlvo{US: refs.US{Projeto: u.Projeto, Ref: u.Ref}, ondaID: id}
			if err := s.liberarFilaTx(ctx, tx, a, u.Ciclo, 0, "", s.agora()); err != nil {
				return err
			}
		}
	}
	det["elegiveis_ciclo"] = livres
	return nil
}

func (s *Store) liberarFilaTx(ctx context.Context, tx *tx, a usAlvo, ciclo, rodada int, papel, em string) error {
	m := marco{ciclo, rodada, papel, fmt.Sprintf("fila:%d", a.ondaID)}
	return s.marcoTx(ctx, tx, a, m, "elegivel", em, nil)
}

// A entrega e o aceite podem chegar em qualquer ordem. O último dos dois
// libera a revisão mesmo se não houver vaga. A chave inclui a transição
// para distinguir PRs da mesma rodada e continua estável após o envio.
func (s *Store) liberarRevisaoCITx(ctx context.Context, tx *tx, a usAlvo, ciclo int, pr, sha string, transicao int64) error {
	if s.ultima < 32 {
		return nil
	}
	var id int64
	var rodada int
	var em string
	err := tx.QueryRowContext(ctx, `SELECT t.id,t.rodada,GREATEST(t.criado_em,ci.registrado_em)
 FROM transicao_execucao t
 JOIN LATERAL (
 SELECT e.registrado_em,e.evidencia_json::jsonb->>'estado_aceite' AS aceite
 FROM acompanhamento_evento e
 WHERE e.onda_id=t.onda_id AND e.projeto=t.projeto AND e.ref=t.ref AND e.ciclo=t.ciclo
 AND e.tipo=? AND e.evidencia_json::jsonb->>'sha'=t.sha AND e.evidencia_json::jsonb->>'mr_url'=t.pr_url
 ORDER BY e.seq DESC LIMIT 1
 ) ci ON ci.aceite=?
 WHERE t.onda_id=? AND t.projeto=? AND t.ref=? AND t.ciclo=? AND t.pr_url=? AND t.sha=?
 AND t.origem_etapa='implementacao' AND t.estado NOT IN ('superada','concluida')
 AND (?=0 OR t.id=?)
 AND NOT EXISTS(SELECT 1 FROM despacho_execucao d WHERE d.transicao_origem_id=t.id AND d.papel='revisao' AND d.enviado_em IS NOT NULL)
 ORDER BY t.id DESC LIMIT 1`, TipoEventoCIResultado, EstadoAceiteAceita, a.ondaID, a.Projeto, a.Ref, ciclo, pr, sha, transicao, transicao).Scan(&id, &rodada, &em)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.marcoTx(ctx, tx, a, marco{ciclo, rodada, "revisao", fmt.Sprintf("fila-tr:%d", id)}, "elegivel", em, nil)
}

// Vincula somente uma fila ainda aberta, dando preferência à decisão
// específica da rodada sobre a fila inicial sem papel.
func (s *Store) filaTx(ctx context.Context, tx *tx, a usAlvo, m marco, em string, d *DespachoExecucao) error {
	ref := fmt.Sprintf("fila:%d", a.ondaID)
	if m.papel == "revisao" && d != nil && d.TransicaoOrigemID != nil {
		ref = fmt.Sprintf("fila-tr:%d", *d.TransicaoOrigemID)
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

func (s *Store) inicioStatusTx(ctx context.Context, tx *tx, a usAlvo, c, r int, papel string, id int64) error {
	if id == 0 {
		// Sem contrato de despacho, a reserva só identifica a entrada se for única.
		if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN count(*)=1 THEN min(id) ELSE 0 END FROM reserva
 WHERE onda_id=? AND projeto=? AND ref=? AND papel=? AND estado=? AND vence_em>?`, a.ondaID, a.Projeto, a.Ref, papel, ReservaAtiva, s.agora()).Scan(&id); err != nil {
			return err
		}
	}
	var existe bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM despacho_execucao WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND rodada=? AND papel=? AND (reserva_id=? OR ?=0))`, a.ondaID, a.Projeto, a.Ref, c, r, papel, id, id).Scan(&existe); err != nil || existe {
		return err
	}
	ref := fmt.Sprintf("status:%d", a.ondaID)
	if id > 0 {
		ref = referenciaReserva(id, "")
	}
	return s.inicioTx(ctx, tx, a, c, r, papel, ref, s.agora(), nil)
}

func (s *Store) fimRevisaoTx(ctx context.Context, tx *tx, a usAlvo, r RevisaoRodada) error {
	if r.Resultado == "devolvida" {
		if err := s.liberarFilaTx(ctx, tx, a, r.Ciclo, r.Rodada+1, "implementacao", r.RegistradaEm); err != nil {
			return err
		}
	}
	// Uma única abertura compatível. A falta de referência só é aceita
	// quando não há uma reserva identificada que precise ser comprovada.
	var ref string
	var qtd int
	reserva := ""
	if r.ReservaID != nil {
		reserva = referenciaReserva(*r.ReservaID, "")
	}
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(i.referencia),'') FROM telemetria_evento i
 WHERE i.onda_id=? AND i.projeto=? AND i.ref=? AND i.ciclo=? AND i.rodada=? AND i.tipo='revisao_inicio'
 AND (?='' OR i.referencia=? OR i.referencia LIKE ?)
 AND (i.papel='revisao' OR i.papel IS NULL) AND (i.sha IS NULL OR CAST(? AS text) IS NULL OR i.sha=?)
 AND NOT EXISTS (SELECT 1 FROM telemetria_evento f WHERE f.onda_id=i.onda_id AND f.projeto=i.projeto AND f.ref=i.ref AND f.ciclo=i.ciclo AND f.rodada=i.rodada AND f.tipo='revisao_fim' AND f.referencia IS NOT DISTINCT FROM i.referencia)`, a.ondaID, a.Projeto, a.Ref, r.Ciclo, r.Rodada, reserva, reserva, reserva+":%", r.SHA, r.SHA).Scan(&qtd, &ref)
	if err != nil || qtd != 1 {
		return err
	}
	if r.ReservaID != nil {
		if !mesmaReservaMarco(EventoTelemetria{Referencia: &ref}, *r.ReservaID) {
			return nil
		}
	} else if strings.HasPrefix(ref, "res:") {
		return nil
	}
	causa := "entrega_ausente"
	return s.registrarMarcoTx(ctx, tx, a, marco{r.Ciclo, r.Rodada, "revisao", ref}, "revisao_fim", r.RegistradaEm, r.SHA, &causa)
}
