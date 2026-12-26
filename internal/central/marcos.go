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
	if m.ciclo < 1 || m.rodada < 1 || !contem(Papeis, m.papel) || m.ref == "" {
		return nil
	}
	n := NovoEventoTelemetria{Ciclo: &m.ciclo, Rodada: &m.rodada, Papel: &m.papel, Referencia: &m.ref, Tipo: tipo, Chave: m.chave(tipo), SHA: sha}
	if origem != "" {
		n.OrigemEm = &origem
	}
	return s.telemetriaTx(ctx, tx, nil, a, n, &ResultadoTelemetria{})
}

func (s *Store) inicioTx(ctx context.Context, tx *tx, a usAlvo, c, r int, papel, ref, em string) error {
	m := marco{c, r, papel, ref}
	if err := s.filaTx(ctx, tx, a, m); err != nil {
		return err
	}
	if err := s.marcoTx(ctx, tx, a, m, "despacho", em, nil); err != nil {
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
	return lerTelemetriaPorChave(ctx, tx, a.Projeto, a.Ref, tipo, m.chave(tipo))
}

func (s *Store) pendenciaMarcoTx(ctx context.Context, tx *tx, e evento, em string) error {
	a := usAlvo{US: refs.US{Projeto: e.projeto, Ref: e.ref}, ondaID: e.ondaID, coordenador: e.coordenador}
	if n, _ := e.detalhe["faltantes"].(int); n > 0 {
		return nil
	}
	id, _ := e.detalhe["id"].(string)
	if id == "" {
		return nil
	}
	var m marco
	var tipo string
	if e.tipo == "pend.add" {
		tipo = "bloqueio"
		var papel *string
		var rodada *int
		err := tx.QueryRowContext(ctx, "SELECT ciclo,papel,rodada FROM us WHERE projeto=? AND ref=? AND onda_id=?", a.Projeto, a.Ref, a.ondaID).Scan(&m.ciclo, &papel, &rodada)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (papel == nil || rodada == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		m.papel, m.rodada = *papel, *rodada
		m.ref = chaveCurta(fmt.Sprintf("pend:%d:%s", a.ondaID, id))
	} else {
		m.ref = chaveCurta(fmt.Sprintf("pend:%d:%s", a.ondaID, id))
		err := tx.QueryRowContext(ctx, "SELECT ciclo,papel,rodada FROM telemetria_evento WHERE projeto=? AND ref=? AND onda_id=? AND tipo='bloqueio' AND referencia=? AND chave LIKE 'auto:%' ORDER BY id DESC LIMIT 1", a.Projeto, a.Ref, a.ondaID, m.ref).Scan(&m.ciclo, &m.papel, &m.rodada)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tipo = "resposta"
		if e.tipo == "pend.resolver" {
			if v, ok := e.detalhe["resposta"].(string); ok && strings.TrimSpace(v) != "" {
				if err := s.marcoTx(ctx, tx, a, m, "resposta", em, nil); err != nil {
					return err
				}
			}
			tipo = "retomada"
		}
	}
	return s.marcoTx(ctx, tx, a, m, tipo, em, nil)
}

func mesmaReservaMarco(e EventoTelemetria, id int64) bool {
	r := referenciaReserva(id, "")
	return strVal(e.Referencia) == r || strings.HasPrefix(strVal(e.Referencia), r+":")
}

// A fila nasce antes de conhecermos o papel e a rodada. Congela o recorte
// elegível no próprio evento da onda e materializa a dupla no primeiro envio.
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
		}
	}
	det["elegiveis_ciclo"] = livres
	return nil
}

func (s *Store) filaTx(ctx context.Context, tx *tx, a usAlvo, m marco) error {
	var anterior bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM telemetria_evento WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND tipo IN ('despacho','elegivel'))", a.ondaID, a.Projeto, a.Ref, m.ciclo).Scan(&anterior); err != nil {
		return err
	}
	var em *string
	if !anterior {
		err := tx.QueryRowContext(ctx, `SELECT MIN(ts) FROM evento WHERE onda_id=? AND tipo IN ('onda.criar','onda.adicionar') AND detalhe::jsonb->'elegiveis_ciclo'->>CAST(? AS text)=CAST(? AS text)`, a.ondaID, a.Chave(), fmt.Sprint(m.ciclo)).Scan(&em)
		if err != nil {
			return err
		}
		if em == nil {
			if err := tx.QueryRowContext(ctx, `SELECT MIN(registrado_em) FROM acompanhamento_evento WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND tipo=?`, a.ondaID, a.Projeto, a.Ref, m.ciclo, TipoEventoDependenciaSatisfeita).Scan(&em); err != nil {
				return err
			}
		}
	}
	if em == nil && m.papel == "revisao" {
		// Somente aceite do CI do mesmo head e PR, posterior à entrega produtora.
		err := tx.QueryRowContext(ctx, `SELECT MIN(e.registrado_em) FROM acompanhamento_evento e
 JOIN despacho_execucao d ON d.onda_id=e.onda_id AND d.projeto=e.projeto AND d.ref=e.ref AND d.ciclo=e.ciclo
 JOIN transicao_execucao t ON t.id=d.transicao_origem_id
 WHERE e.onda_id=? AND e.projeto=? AND e.ref=? AND e.ciclo=? AND e.tipo=? AND d.rodada=? AND d.papel=? AND d.enviado_em IS NOT NULL
 AND e.evidencia_json::jsonb->>'estado_aceite'=? AND e.evidencia_json::jsonb->>'sha'=d.sha AND e.evidencia_json::jsonb->>'mr_url'=d.pr_url AND e.registrado_em BETWEEN t.criado_em AND d.enviado_em`, a.ondaID, a.Projeto, a.Ref, m.ciclo, TipoEventoCIResultado, m.rodada, m.papel, EstadoAceiteAceita).Scan(&em)
		if err != nil {
			return err
		}
	}
	if em == nil {
		return nil
	}
	return s.marcoTx(ctx, tx, a, m, "elegivel", *em, nil)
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
	return s.inicioTx(ctx, tx, a, c, r, papel, ref, s.agora())
}

func (s *Store) fimRevisaoTx(ctx context.Context, tx *tx, a usAlvo, r RevisaoRodada) error {
	var ref string
	err := tx.QueryRowContext(ctx, `SELECT referencia FROM telemetria_evento WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND rodada=? AND tipo='revisao_inicio' AND chave LIKE 'auto:%' ORDER BY id DESC LIMIT 1`, a.ondaID, a.Projeto, a.Ref, r.Ciclo, r.Rodada).Scan(&ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(ref, "res:") && (r.ReservaID == nil || !mesmaReservaMarco(EventoTelemetria{Referencia: &ref}, *r.ReservaID)) {
		return nil
	}
	return s.marcoTx(ctx, tx, a, marco{r.Ciclo, r.Rodada, "revisao", ref}, "revisao_fim", r.RegistradaEm, r.SHA)
}
