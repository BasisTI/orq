package central

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// VersaoSnapshot é a versão do esquema de orq snapshot (docs/snapshot.md). Mudança que remove
// ou muda o sentido de um campo sobe a versão; campo novo não sobe.
const VersaoSnapshot = 1

// Snapshot é o estado consolidado que o TUI e o daemon consomem.
type Snapshot struct {
	Versao            int              `json:"versao"`
	GeradoEm          string           `json:"gerado_em"`
	Coordenadores     []CoordSnapshot  `json:"coordenadores"`
	Projetos          []ProjetoTom     `json:"projetos"`
	PendenciasAbertas []Pendencia      `json:"pendencias_abertas"`
	Fontes            map[string]Fonte `json:"fontes"`
	// Maquinas são as que quem pede vê, com online ou offline.
	Maquinas []Maquina `json:"maquinas"`
}

// CoordSnapshot é um coordenador com o estado vivo do pane dele e as ondas.
type CoordSnapshot struct {
	Coordenador
	Herdr *Herdr `json:"herdr"`
	Ondas []Onda `json:"ondas"`
}

// SnapshotWeb é a leitura consolidada exclusiva do servidor web, na mesma transação do Snapshot:
// devolve o Snapshot público intacto junto com a projeção local de apresentação dos panes dos
// coordenadores por onda (indexada por onda.ID). Não cruza a API nem altera o JSON.
type SnapshotWeb struct {
	Snapshot
	PanesCoord map[int64]PaneCoordApresentacao
}

// SnapshotProprio é o Snapshot só das ondas de quem pede, mesmo sendo Gerente: é o do daemon e
// de tudo que age na máquina.
func (s *Store) SnapshotProprio(ctx context.Context, incluirEncerradas bool) (Snapshot, error) {
	return s.Snapshot(soProprias(ctx), incluirEncerradas)
}

// Snapshot lê o que quem pede vê, numa transação só. Por padrão traz só as ondas abertas.
func (s *Store) Snapshot(ctx context.Context, incluirEncerradas bool) (Snapshot, error) {
	sw, err := s.snapshot(ctx, incluirEncerradas, false)
	return sw.Snapshot, err
}

// SnapshotWeb lê o Snapshot e a projeção local de rótulos dos panes dos coordenadores na mesma
// transação de leitura, sem consultas por cartão e sem alterar o contrato JSON do Snapshot.
func (s *Store) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (SnapshotWeb, error) {
	return s.snapshot(ctx, incluirEncerradas, true)
}

// OndaWeb lê somente a onda visível pedida, mesmo encerrada, e a apresentação
// do pane na máquina da onda. Ausente e fora do recorte retornam nil.
func (s *Store) OndaWeb(ctx context.Context, id int64) (*Onda, *PaneCoordApresentacao, error) {
	var alvo *Onda
	var pane *PaneCoordApresentacao
	err := s.ler(ctx, func(tx *tx) error {
		ondas, panes, err := s.carregarOndasComPanesCoord(ctx, tx, `WHERE id = ?`, id)
		if err != nil || len(ondas) == 0 {
			return err
		}
		alvo = &ondas[0]
		pane, err = novoHerdrPorMaquina(tx).paneDaOnda(ctx, *alvo, panes[id])
		return err
	})
	return alvo, pane, err
}

func (h *herdrPorMaquina) paneDaOnda(ctx context.Context, o Onda, id *string) (*PaneCoordApresentacao, error) {
	var maquina int64
	if o.Maquina != nil {
		maquina = o.Maquina.ID
	}
	cache, err := h.deSessao(ctx, maquina, o.Runtime, o.CanalRuntime, o.CoreID)
	if err != nil {
		return nil, err
	}
	paneAlvo := id
	if o.Runtime == RuntimeHerdrCore && o.VinculoInstancia != nil && o.VinculoInstancia.PaneID != "" {
		p := o.VinculoInstancia.PaneID
		paneAlvo = &p
	}
	return cache.paneCoordApresentacao(paneAlvo, o.Maquina != nil && !o.Maquina.Online), nil
}

func (s *Store) snapshot(ctx context.Context, incluirEncerradas, comPanesCoord bool) (SnapshotWeb, error) {
	sw := SnapshotWeb{
		Snapshot: Snapshot{Versao: VersaoSnapshot, GeradoEm: s.agora(), Coordenadores: []CoordSnapshot{}, Projetos: []ProjetoTom{}, Maquinas: []Maquina{}},
	}
	if comPanesCoord {
		sw.PanesCoord = map[int64]PaneCoordApresentacao{}
	}
	err := s.ler(ctx, func(tx *tx) error {
		cs, err := s.listarCoords(ctx, tx)
		if err != nil {
			return err
		}
		herdr := novoHerdrPorMaquina(tx)
		daqui, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range cs {
			clause := `WHERE coordenador = ?`
			if !incluirEncerradas {
				clause += ` AND encerrada_em IS NULL`
			}
			os, panesOnda, err := s.carregarOndasComPanesCoord(ctx, tx, clause, c.Nome)
			if err != nil {
				return err
			}
			// Quem age numa máquina não recebe o coordenador que não está nela.
			if agindo(ctx) && daqui != 0 && c.PaneID == nil && len(os) == 0 {
				continue
			}
			maquina := daqui
			if maquina == 0 {
				if maquina, err = maquinaDoCoord(ctx, tx, c.Nome); err != nil {
					return err
				}
			}
			h, err := herdr.deSessao(ctx, maquina, c.Runtime, c.CanalRuntime, c.CoreID)
			if err != nil {
				return err
			}
			if comPanesCoord {
				for i := range os {
					p, err := herdr.paneDaOnda(ctx, os[i], panesOnda[os[i].ID])
					if err != nil {
						return err
					}
					if p != nil {
						sw.PanesCoord[os[i].ID] = *p
					}
				}
			}
			sw.Coordenadores = append(sw.Coordenadores, CoordSnapshot{Coordenador: c, Herdr: h.pane(c.PaneID), Ondas: os})
		}
		if sw.Projetos, err = carregarTons(ctx, tx); err != nil {
			return err
		}
		filtro, args := condicaoDono(ctx, "onda.dono_id")
		f, a, err := condicaoMaquina(ctx, tx, "onda.maquina_id")
		if err != nil {
			return err
		}
		if sw.PendenciasAbertas, err = carregarPendencias(ctx, tx, `WHERE p.aberta`+filtro+f, append(args, a...)...); err != nil {
			return err
		}
		if sw.Maquinas, err = s.maquinasVisiveis(ctx, tx); err != nil {
			return err
		}
		sw.Fontes, err = s.carregarFontes(ctx, tx)
		return err
	})
	return sw, err
}

// Evento é uma linha do diário.
type Evento struct {
	ID          int64           `json:"id"`
	TS          string          `json:"ts"`
	Coordenador *string         `json:"coordenador"`
	OndaID      *int64          `json:"onda_id"`
	US          *string         `json:"us"`
	Tipo        string          `json:"tipo"`
	Detalhe     json.RawMessage `json:"detalhe"`
}

// FiltroDiario restringe orq diario; Limite 0 traz tudo. Deslocamento pula os eventos mais
// recentes (a página da web); o resultado continua em ordem cronológica.
type FiltroDiario struct {
	US           *refs.US
	OndaID       int64
	Coord        string
	Limite       int
	Deslocamento int
}

// condicoes monta o WHERE do diário.
func (f FiltroDiario) condicoes(ctx context.Context, tx *tx, coord *Coordenador) (string, []any, error) {
	var where []string
	var args []any
	if f.US != nil {
		alvo, err := resolverUS(ctx, tx, *f.US, coord)
		if err != nil {
			return "", nil, err
		}
		where, args = append(where, "projeto = ? AND ref = ?"), append(args, alvo.Projeto, alvo.Ref)
	}
	if f.OndaID != 0 {
		where, args = append(where, "onda_id = ?"), append(args, f.OndaID)
	}
	if f.Coord != "" {
		where, args = append(where, "coordenador = ?"), append(args, f.Coord)
	}
	// No recorte, o diário é o das ondas visíveis e o dos coordenadores que quem pede registrou,
	// fora de onda. Login, usuários e o resto sem onda não aparecem.
	if dono, restrito := recorte(ctx); restrito {
		where = append(where, `(onda_id IN (SELECT id FROM onda WHERE dono_id = ?) OR (onda_id IS NULL AND coordenador IN (SELECT nome FROM coordenador WHERE registrado_por = ?)))`)
		args = append(args, dono, dono)
	}
	if len(where) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(where, " AND "), args, nil
}

// ContarDiario conta os eventos que o filtro pega, sem Limite nem Deslocamento.
func (s *Store) ContarDiario(ctx context.Context, coord *Coordenador, f FiltroDiario) (int, error) {
	var n int
	err := s.ler(ctx, func(tx *tx) error {
		w, args, err := f.condicoes(ctx, tx, coord)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM evento`+w, args...).Scan(&n)
	})
	return n, err
}

// Diario devolve os eventos mais recentes, em ordem cronológica.
func (s *Store) Diario(ctx context.Context, coord *Coordenador, f FiltroDiario) ([]Evento, error) {
	es := []Evento{}
	err := s.ler(ctx, func(tx *tx) error {
		w, args, err := f.condicoes(ctx, tx, coord)
		if err != nil {
			return err
		}
		q := `SELECT id, ts, coordenador, onda_id, projeto, ref, tipo, detalhe FROM evento` + w + " ORDER BY id DESC"
		if f.Limite > 0 {
			q, args = q+" LIMIT ? OFFSET ?", append(args, f.Limite, f.Deslocamento)
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Evento
			var projeto *string
			var ref *int
			var detalhe string
			if err := rows.Scan(&e.ID, &e.TS, &e.Coordenador, &e.OndaID, &projeto, &ref, &e.Tipo, &detalhe); err != nil {
				return err
			}
			if projeto != nil && ref != nil {
				k := refs.US{Projeto: *projeto, Ref: *ref}.Chave()
				e.US = &k
			}
			e.Detalhe = json.RawMessage(detalhe)
			es = append(es, e)
		}
		return rows.Err()
	})
	for i, j := 0, len(es)-1; i < j; i, j = i+1, j-1 {
		es[i], es[j] = es[j], es[i]
	}
	return es, err
}
