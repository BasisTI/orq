package central

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/refs"
)

type FiltroHistorico struct {
	Projeto, Inicio, Fim string
	Pagina               int
}

type ResumoOnda struct {
	ID                 int64
	Titulo, Criada     string
	Encerrada, Parcial bool
	Projetos           []string
	instante           time.Time
}

type HistoricoOndas struct {
	Ondas           []ResumoOnda
	Projetos        []string
	Pagina, Paginas int
	DatasInvalidas  bool
}

type HistoricoUS struct {
	US                    []US
	Tempos                map[string]TemposUS
	OrdemIncerta, Parcial bool
}

type passagem struct {
	US
	entrada, conclusao time.Time
}

type composicao struct {
	ordem            []string
	itens            map[string]*passagem
	incerta, parcial bool
}

func (c *composicao) incluir(u refs.US) *passagem {
	if c.itens == nil {
		c.itens = map[string]*passagem{}
	}
	k := u.Chave()
	if c.itens[k] == nil {
		c.itens[k] = &passagem{US: US{Chave: k, ID: refs.Exibir(u.Ref), Projeto: u.Projeto, Ref: u.Ref}}
		c.ordem = append(c.ordem, k)
	}
	return c.itens[k]
}

// O Diário é a única fonte que conserva a posição anterior à mudança de onda.
func (c *composicao) lote(ts, detalhe string) {
	var d struct {
		US, Movidas  []string
		Apos         string
		Dependencias map[string][]string `json:"depende_de"`
	}
	if json.Unmarshal([]byte(detalhe), &d) != nil {
		c.incerta = true
		return
	}
	pos := len(c.ordem)
	if d.Apos != "" {
		if i := slices.Index(c.ordem, d.Apos); i >= 0 {
			pos = i + 1
		} else {
			c.incerta = true
		}
	}
	n := len(c.ordem)
	for _, k := range d.US {
		u, err := refs.ParseUS(k)
		if err != nil || u.Projeto == "" || c.itens[u.Chave()] != nil {
			c.incerta = true
			continue
		}
		p := c.incluir(u)
		p.entrada, _ = time.Parse(time.RFC3339, ts)
		p.DependeDe = d.Dependencias[k]
		if !slices.ContainsFunc(d.Movidas, func(m string) bool { return strings.HasPrefix(m, k+" ") || m == k }) {
			p.Status = "wait"
		}
	}
	if pos < n {
		lote := slices.Clone(c.ordem[n:])
		c.ordem = slices.Insert(c.ordem[:n], pos, lote...)
	}
}

// Uma consulta para os lotes, outra para vínculos de contingência. Nunca
// consultar a US pela chave sem onda_id, mesmo quando o ciclo é conhecido.
func composicoes(ctx context.Context, q querier, id int64) (map[int64]*composicao, error) {
	filtro, args := condicaoDono(ctx, "o.dono_id")
	if id != 0 {
		filtro += " AND o.id = ?"
		args = append(args, id)
	}
	resultado := map[int64]*composicao{}
	obter := func(id int64) *composicao {
		if resultado[id] == nil {
			resultado[id] = &composicao{}
		}
		return resultado[id]
	}
	rows, err := q.QueryContext(ctx, `SELECT o.id,e.ts,e.detalhe FROM onda o JOIN evento e ON e.onda_id=o.id
 WHERE e.tipo IN ('onda.criar','onda.adicionar')`+filtro+` ORDER BY e.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var oid int64
		var ts, d string
		if err := rows.Scan(&oid, &ts, &d); err != nil {
			return nil, err
		}
		obter(oid).lote(ts, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = q.QueryContext(ctx, `WITH vis AS (SELECT o.id FROM onda o WHERE TRUE`+filtro+`)
 SELECT onda_id,projeto,ref FROM us JOIN vis ON vis.id=onda_id
 UNION SELECT onda_id,projeto,ref FROM evento e JOIN vis ON vis.id=e.onda_id WHERE projeto IS NOT NULL AND ref IS NOT NULL
 UNION SELECT onda_id,projeto,ref FROM telemetria_evento t JOIN vis ON vis.id=t.onda_id
 ORDER BY 1,2,3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var oid int64
		var u refs.US
		if err := rows.Scan(&oid, &u.Projeto, &u.Ref); err != nil {
			return nil, err
		}
		c := obter(oid)
		if c.itens[u.Chave()] == nil {
			c.incerta = true
			c.incluir(u)
		}
	}
	return resultado, rows.Err()
}

func (s *Store) ListarHistoricoOndas(ctx context.Context, f FiltroHistorico) (HistoricoOndas, error) {
	var h HistoricoOndas
	err := s.ler(ctx, func(tx *tx) error {
		cs, err := composicoes(ctx, tx, 0)
		if err != nil {
			return err
		}
		filtro, args := condicaoDono(ctx, "dono_id")
		rows, err := tx.QueryContext(ctx, `SELECT id,titulo,criada_em,encerrada_em IS NOT NULL FROM onda WHERE TRUE`+filtro, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		projetos := map[string]bool{}
		for rows.Next() {
			var o ResumoOnda
			var criada string
			if err := rows.Scan(&o.ID, &o.Titulo, &criada, &o.Encerrada); err != nil {
				return err
			}
			if c := cs[o.ID]; c != nil {
				o.Parcial = c.incerta
				for _, k := range c.ordem {
					p := c.itens[k].Projeto
					projetos[p] = true
					if !slices.Contains(o.Projetos, p) {
						o.Projetos = append(o.Projetos, p)
					}
				}
			} else {
				o.Parcial = true
			}
			if f.Projeto != "" && !slices.Contains(o.Projetos, f.Projeto) {
				continue
			}
			// Comparar a data civil local também cobre o dia sem meia-noite,
			// offsets importados e frações no último segundo.
			t, err := time.Parse(time.RFC3339, criada)
			if err != nil {
				h.DatasInvalidas = true
				if f.Inicio != "" || f.Fim != "" {
					continue
				}
				o.Criada = "data indisponível"
			} else {
				dia := t.In(hora.Fuso).Format(time.DateOnly)
				if dia < f.Inicio || f.Fim != "" && dia > f.Fim {
					continue
				}
				o.instante = t
				o.Criada = hora.DataHora(t)
			}
			h.Ondas = append(h.Ondas, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for p := range projetos {
			h.Projetos = append(h.Projetos, p)
		}
		slices.Sort(h.Projetos)
		slices.SortFunc(h.Ondas, func(a, b ResumoOnda) int {
			if d := b.instante.Compare(a.instante); d != 0 {
				return d
			}
			return cmp.Compare(b.ID, a.ID)
		})
		const tamanho = 25
		h.Paginas = max(1, (len(h.Ondas)+tamanho-1)/tamanho)
		h.Pagina = min(max(f.Pagina, 1), h.Paginas)
		h.Ondas = h.Ondas[(h.Pagina-1)*tamanho : min(h.Pagina*tamanho, len(h.Ondas))]
		return nil
	})
	return h, err
}

func (c *composicao) aplicar(p *passagem, ts, tipo, raw string) {
	var d struct {
		Status, Para, URL        string
		ID, Tipo, Texto, Caminho string
		MRURL                    string `json:"mr_url"`
		IaC                      bool
		Motivo                   *string
	}
	if json.Unmarshal([]byte(raw), &d) != nil {
		if tipo == "us.status" {
			p.Status = ""
			p.conclusao = time.Time{}
		}
		c.parcial = true
		return
	}
	switch tipo {
	case "us.status":
		if d.Status == "" {
			d.Status = d.Para
		}
		if !slices.Contains(Status, d.Status) {
			c.parcial = true
			p.Status = ""
			return
		}
		if d.Status != "done" {
			p.conclusao = time.Time{}
		} else if d.Para == "done" {
			p.conclusao, _ = time.Parse(time.RFC3339, ts)
		}
		// Aceitar só campos de acompanhamento, incluindo limpezas explícitas.
		var delta map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &delta); err != nil {
			c.parcial = true
			return
		}
		campos := map[string]any{
			"papel": &p.Papel, "rodada": &p.Rodada, "modelo": &p.Modelo, "esforco": &p.Esforco,
			"modelo_executor": &p.ModeloExecutor, "esforco_executor": &p.EsforcoExecutor,
			"modelo_revisor": &p.ModeloRevisor, "esforco_revisor": &p.EsforcoRevisor,
		}
		for k, campo := range campos {
			if v, ok := delta[k]; ok && json.Unmarshal(v, campo) != nil {
				c.parcial = true
			}
		}
		p.Status = d.Status
	case "us.espera":
		p.EsperaMotivo = d.Motivo
	case "spec.registrar":
		p.Spec = &SpecUS{Caminho: d.Caminho, Estado: "registrada", RegistradaEm: ts}
		if m, err := refs.ParseMR(d.MRURL); err == nil {
			p.Spec.MRURL = m.URL
		}
	case "pend.add", "pend.responder", "pend.resolver":
		ref, err := refs.ParsePend(d.ID)
		if err != nil || ref.US.Ref != p.Ref {
			c.parcial = true
			return
		}
		i := slices.IndexFunc(p.Pendencias, func(a Pendencia) bool { return a.ID == d.ID })
		if tipo == "pend.resolver" {
			if i >= 0 {
				p.Pendencias = slices.Delete(p.Pendencias, i, i+1)
			}
		} else if tipo == "pend.add" {
			p.Pendencias = append(p.Pendencias, Pendencia{ID: d.ID, US: p.Chave, Numero: ref.Numero, Tipo: d.Tipo, Texto: d.Texto, AbertaEm: ts, Estado: EstadoAberta})
		} else if i >= 0 {
			p.Pendencias[i].Estado = EstadoRespondida
		} else {
			c.parcial = true
		}
	case "mr.add", "mr.rm", "mr.estado", "mr.precondicao":
		i := slices.IndexFunc(p.MRs, func(m MR) bool { return m.URL == d.URL })
		if tipo == "mr.rm" {
			if i >= 0 {
				p.MRs = slices.Delete(p.MRs, i, i+1)
			}
			return
		}
		if i < 0 {
			m, err := refs.ParseMR(d.URL)
			if err != nil {
				c.parcial = true
				return
			}
			p.MRs = append(p.MRs, MR{URL: m.URL, ProjetoPath: m.ProjetoPath, IID: m.IID, IaC: d.IaC})
			i = len(p.MRs) - 1
		}
		if tipo == "mr.estado" {
			p.MRs[i].Estado = &d.Para
		}
		if tipo == "mr.precondicao" {
			p.MRs[i].Precondicao = &d.Para
		}
	}
}

func (s *Store) HistoricoDaOnda(ctx context.Context, id int64) (HistoricoUS, error) {
	h := HistoricoUS{Tempos: map[string]TemposUS{}}
	err := s.ler(ctx, func(tx *tx) error {
		if _, err := verOndaID(ctx, tx, id); err != nil {
			return err
		}
		var encerrada *string
		if err := tx.QueryRowContext(ctx, "SELECT encerrada_em FROM onda WHERE id=?", id).Scan(&encerrada); err != nil {
			return err
		}
		limite := s.Now()
		if encerrada != nil {
			var err error
			limite, err = time.Parse(time.RFC3339, *encerrada)
			if err != nil {
				// Sem nenhum teto comprovado, preservar os pares da própria
				// onda, sem estimar o término pelo relógio da consulta.
				h.Parcial = true
				var marco string
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT ts FROM evento WHERE onda_id=? AND tipo='onda.encerrar' ORDER BY id LIMIT 1),'')`, id).Scan(&marco); err != nil {
					return err
				}
				limite, _ = time.Parse(time.RFC3339, marco)
			}
		}
		cs, err := composicoes(ctx, tx, id)
		if err != nil {
			return err
		}
		c := cs[id]
		if c == nil {
			h.Parcial = true
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT ts,projeto,ref,tipo,detalhe FROM evento WHERE onda_id=? AND projeto IS NOT NULL AND ref IS NOT NULL AND
 tipo IN ('us.status','us.espera','spec.registrar','pend.add','pend.responder','pend.resolver','mr.add','mr.rm','mr.estado','mr.precondicao')
 AND id < COALESCE((SELECT min(id) FROM evento WHERE onda_id=? AND tipo='onda.encerrar'),9223372036854775807)
 ORDER BY id`, id, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ts, tipo, d string
			var u refs.US
			if err := rows.Scan(&ts, &u.Projeto, &u.Ref, &tipo, &d); err != nil {
				return err
			}
			if p := c.itens[u.Chave()]; p != nil {
				t, err := time.Parse(time.RFC3339, ts)
				if err != nil || t.Before(p.entrada) || (!limite.IsZero() && t.After(limite)) {
					c.parcial = true
					continue
				}
				c.aplicar(p, ts, tipo, d)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		evs := map[string][]EventoTelemetria{}
		rows, err = tx.QueryContext(ctx, "SELECT "+colsTelemetria+" FROM telemetria_evento WHERE onda_id=?", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanTelemetria(rows.Scan)
			if err != nil {
				return err
			}
			k := e.US
			evs[k] = append(evs[k], e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		h.OrdemIncerta = c.incerta
		h.Parcial = h.Parcial || c.parcial || c.incerta
		// Uma US movida sem troca de limite pode não ter us.status.
		// Consultar o estado vigente em lote só na onda ainda aberta.
		if encerrada == nil && slices.ContainsFunc(c.ordem, func(k string) bool { return c.itens[k].Status == "" }) {
			rows, err := tx.QueryContext(ctx, "SELECT projeto,ref,status FROM us WHERE onda_id=?", id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var u refs.US
				var status string
				if err := rows.Scan(&u.Projeto, &u.Ref, &status); err != nil {
					return err
				}
				if p := c.itens[u.Chave()]; p != nil && p.Status == "" && status != "done" {
					p.Status = status
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		for _, k := range c.ordem {
			p := c.itens[k]
			p.OndaID = id
			h.Tempos[k] = temposDaPassagem(p, limite, encerrada != nil, evs[k])
			if p.Status == "" {
				p.Status = "sem registro"
				h.Parcial = true
			}
			h.US = append(h.US, p.US)
		}
		return nil
	})
	return h, err
}
