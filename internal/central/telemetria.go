package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

// TiposTelemetria são os marcos de ciclo de vida aceitos em telemetria_evento (US #87 / 2B, US #145).
var TiposTelemetria = []string{
	"elegivel",
	"despacho",
	"fim_testes",
	"relatorio_disponivel",
	"revisao_inicio",
	"revisao_fim",
	"bloqueio",
	"resposta",
	"retomada",
}

// LimiteChaveTelemetria é o tamanho máximo da chave de idempotência de telemetria.
const LimiteChaveTelemetria = 120

// EventoTelemetria é um marco idempotente de tempo ou causa registrado para uma US.
type EventoTelemetria struct {
	ID          int64   `json:"id"`
	Projeto     string  `json:"projeto"`
	Ref         int     `json:"ref"`
	US          string  `json:"us"`
	OndaID      int64   `json:"onda_id"`
	Ciclo       int     `json:"ciclo"`
	Rodada      *int    `json:"rodada"`
	Tipo        string  `json:"tipo"`
	Chave       string  `json:"chave"`
	OrigemEm    *string `json:"origem_em"`
	ObservadoEm string  `json:"observado_em"`
	Papel       *string `json:"papel"`
	Modelo      *string `json:"modelo"`
	Esforco     *string `json:"esforco"`
	Familia     *string `json:"familia"`
	SHA         *string `json:"sha"`
	Referencia  *string `json:"referencia"`
	Causa       *string `json:"causa"`
	Observacao  *string `json:"observacao"`
}

// NovoEventoTelemetria são os dados para registrar um marco de telemetria idempotente.
type NovoEventoTelemetria struct {
	Ciclo       *int    `json:"ciclo,omitempty"`
	Rodada      *int    `json:"rodada,omitempty"`
	Tipo        string  `json:"tipo"`
	Chave       string  `json:"chave"`
	OrigemEm    *string `json:"origem_em,omitempty"`
	ObservadoEm *string `json:"observado_em,omitempty"`
	Papel       *string `json:"papel,omitempty"`
	Modelo      *string `json:"modelo,omitempty"`
	Esforco     *string `json:"esforco,omitempty"`
	Familia     *string `json:"familia,omitempty"`
	SHA         *string `json:"sha,omitempty"`
	Referencia  *string `json:"referencia,omitempty"`
	Causa       *string `json:"causa,omitempty"`
	Observacao  *string `json:"observacao,omitempty"`
}

// ResultadoTelemetria é o retorno de RegistrarTelemetria.
type ResultadoTelemetria struct {
	Evento EventoTelemetria `json:"evento"`
	Criado bool             `json:"criado"`
}

func normalizarInstanteOpt(nome string, v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*v)
	if s == "" {
		return nil, uso(nome+" vazio", "use data/hora em RFC 3339, ex. 2026-12-13T17:00:00Z")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, uso(fmt.Sprintf("%s %q inválido", nome, *v), "use data/hora em RFC 3339, ex. 2026-12-13T17:00:00Z")
	}
	u := t.UTC().Format(time.RFC3339)
	return &u, nil
}

func validarChaveTelemetria(chave string) (string, error) {
	c := strings.TrimSpace(chave)
	if c == "" || temControle(c) || strings.ContainsFunc(c, unicode.IsSpace) || utf8.RuneCountInString(c) > LimiteChaveTelemetria {
		return "", uso("--chave inválida", fmt.Sprintf("use um identificador sem espaço nem controle, de até %d caracteres", LimiteChaveTelemetria))
	}
	return c, nil
}

func validarNovoEventoTelemetria(n *NovoEventoTelemetria) error {
	if !contem(TiposTelemetria, n.Tipo) {
		return uso(fmt.Sprintf("tipo de telemetria %q inválido", n.Tipo), "use "+strings.Join(TiposTelemetria, ", "))
	}
	var err error
	if n.Chave, err = validarChaveTelemetria(n.Chave); err != nil {
		return err
	}
	if n.Ciclo != nil && *n.Ciclo < 1 {
		return uso("--ciclo precisa ser 1 ou mais", "")
	}
	if n.Rodada != nil && *n.Rodada < 1 {
		return uso("--rodada precisa ser 1 ou mais", "")
	}
	if n.OrigemEm, err = normalizarInstanteOpt("--origem", n.OrigemEm); err != nil {
		return err
	}
	if n.ObservadoEm, err = normalizarInstanteOpt("--observado", n.ObservadoEm); err != nil {
		return err
	}
	if n.Papel != nil && !contem(Papeis, *n.Papel) {
		return uso(fmt.Sprintf("papel %q inválido", *n.Papel), "use "+strings.Join(Papeis, ", "))
	}
	if err = validarModelo("--modelo", n.Modelo); err != nil {
		return err
	}
	if err = validarModelo("--esforco", n.Esforco); err != nil {
		return err
	}
	if n.Familia != nil {
		if err = validarModelo("--familia", n.Familia); err != nil {
			return err
		}
		f := strings.ToLower(*n.Familia)
		n.Familia = &f
	}
	if n.SHA, err = normalizarSHAOpt(n.SHA); err != nil {
		return err
	}
	if n.Referencia, err = normalizarTextoCurto("--referencia", n.Referencia, LimiteChaveTelemetria); err != nil {
		return err
	}
	if n.Causa, err = normalizarTextoCurto("--causa", n.Causa, LimiteChaveTelemetria); err != nil {
		return err
	}
	if n.Observacao, err = normalizarTextoCurto("--observacao", n.Observacao, LimiteObservacao); err != nil {
		return err
	}
	return nil
}

func detalheTelemetria(e EventoTelemetria) map[string]any {
	d := map[string]any{
		"ciclo":        e.Ciclo,
		"tipo":         e.Tipo,
		"chave":        e.Chave,
		"observado_em": e.ObservadoEm,
	}
	if e.Rodada != nil {
		d["rodada"] = *e.Rodada
	}
	if e.OrigemEm != nil {
		d["origem_em"] = *e.OrigemEm
	}
	if e.Papel != nil {
		d["papel"] = *e.Papel
	}
	if e.Modelo != nil {
		d["modelo"] = *e.Modelo
	}
	if e.Esforco != nil {
		d["esforco"] = *e.Esforco
	}
	if e.Familia != nil {
		d["familia"] = *e.Familia
	}
	if e.SHA != nil {
		d["sha"] = *e.SHA
	}
	if e.Referencia != nil {
		d["referencia"] = *e.Referencia
	}
	if e.Causa != nil {
		d["causa"] = *e.Causa
	}
	if e.Observacao != nil {
		d["observacao"] = *e.Observacao
	}
	return d
}

// RegistrarTelemetria grava um marco idempotente de ciclo de vida para a US.
// Reenvio com a mesma (US, tipo, chave) devolve Criado = false sem duplicar registro nem diário.
func (s *Store) RegistrarTelemetria(ctx context.Context, coord *Coordenador, ref refs.US, n NovoEventoTelemetria) (ResultadoTelemetria, error) {
	// Clientes anteriores repetem a publicação depois do commit do fato.
	legado := strings.HasPrefix(n.Chave, n.Tipo+":") && (n.Tipo == "despacho" || n.Tipo == "revisao_inicio" || n.Tipo == "revisao_fim" || n.Tipo == "relatorio_disponivel")
	original := n.Chave
	if legado {
		n.Chave = chaveCurta(n.Chave)
	}
	if err := validarNovoEventoTelemetria(&n); err != nil {
		return ResultadoTelemetria{}, err
	}
	var res ResultadoTelemetria
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if legado {
			ev, ok, err := equivalenteTx(ctx, tx, alvo, n.Tipo, strings.TrimPrefix(original, n.Tipo+":"))
			if err != nil {
				return err
			}
			if ok {
				res.Evento = ev
				return nil
			}
		}
		if n.Tipo == "despacho" {
			if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
				return err
			}
		}
		return s.telemetriaTx(ctx, tx, coord, alvo, n, &res)
	})
	return res, err
}

func (s *Store) telemetriaTx(ctx context.Context, tx *tx, coord *Coordenador, alvo usAlvo, n NovoEventoTelemetria, res *ResultadoTelemetria) error {
	existente, achou, err := lerTelemetriaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, n.Tipo, n.Chave)
	if err != nil {
		return err
	}
	if achou {
		*res = ResultadoTelemetria{Evento: existente, Criado: false}
		return nil
	}
	var ciclo int
	if n.Ciclo != nil {
		ciclo = *n.Ciclo
	} else if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto=? AND ref=? AND onda_id=?`, alvo.Projeto, alvo.Ref, alvo.ondaID).Scan(&ciclo); err != nil {
		return err
	}
	observadoEm := s.agora()
	if n.ObservadoEm != nil {
		observadoEm = *n.ObservadoEm
	}
	familia := n.Familia
	if familia == nil && n.Modelo != nil {
		if f, ok := FamiliaDe(*n.Modelo); ok {
			ch := f.Chave
			familia = &ch
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO telemetria_evento
			(projeto, ref, onda_id, ciclo, rodada, tipo, chave, origem_em, observado_em,
			 papel, modelo, esforco, familia, sha, referencia, causa, observacao)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, n.Rodada, n.Tipo, n.Chave, n.OrigemEm, observadoEm,
		n.Papel, n.Modelo, n.Esforco, familia, n.SHA, n.Referencia, n.Causa, n.Observacao); err != nil {
		return err
	}
	novo, _, err := lerTelemetriaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, n.Tipo, n.Chave)
	if err != nil {
		return err
	}
	if coord == nil && alvo.coordenador == "" {
		if err := tx.QueryRowContext(ctx, "SELECT coordenador FROM onda WHERE id=?", alvo.ondaID).Scan(&alvo.coordenador); err != nil {
			return err
		}
	}
	if err := s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.telemetria", detalhe: detalheTelemetria(novo)}); err != nil {
		return err
	}
	*res = ResultadoTelemetria{Evento: novo, Criado: true}
	return nil
}

const colsTelemetria = `id, projeto, ref, onda_id, ciclo, rodada, tipo, chave, origem_em, observado_em, papel, modelo, esforco, familia, sha, referencia, causa, observacao`

func scanTelemetria(scan func(dest ...any) error) (EventoTelemetria, error) {
	var e EventoTelemetria
	if err := scan(&e.ID, &e.Projeto, &e.Ref, &e.OndaID, &e.Ciclo, &e.Rodada, &e.Tipo, &e.Chave, &e.OrigemEm, &e.ObservadoEm, &e.Papel, &e.Modelo, &e.Esforco, &e.Familia, &e.SHA, &e.Referencia, &e.Causa, &e.Observacao); err != nil {
		return EventoTelemetria{}, err
	}
	e.US = refs.US{Projeto: e.Projeto, Ref: e.Ref}.Chave()
	return e, nil
}

func lerTelemetriaPorChave(ctx context.Context, q querier, projeto string, ref int, tipo, chave string) (EventoTelemetria, bool, error) {
	row := q.QueryRowContext(ctx, `SELECT `+colsTelemetria+` FROM telemetria_evento WHERE projeto = ? AND ref = ? AND tipo = ? AND chave = ?`, projeto, ref, tipo, chave)
	e, err := scanTelemetria(row.Scan)
	if err == sql.ErrNoRows {
		return EventoTelemetria{}, false, nil
	}
	if err != nil {
		return EventoTelemetria{}, false, err
	}
	return e, true, nil
}

func carregarTelemetriaUS(ctx context.Context, q querier, projeto string, ref int) ([]EventoTelemetria, error) {
	filtro, extra := condicaoDono(ctx, "o.dono_id")
	// Marcação automática pertence à tentativa histórica. Preserva a projeção legada da US.
	rows, err := q.QueryContext(ctx, `SELECT `+colsTelemetria+` FROM telemetria_evento WHERE projeto = ? AND ref = ?
 AND ((chave NOT LIKE 'auto:%' AND chave NOT LIKE 'despacho:despacho:%') OR EXISTS(SELECT 1 FROM onda o WHERE o.id=telemetria_evento.onda_id`+filtro+`)) ORDER BY ciclo, id`, append([]any{projeto, ref}, extra...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventoTelemetria{}
	for rows.Next() {
		e, err := scanTelemetria(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
