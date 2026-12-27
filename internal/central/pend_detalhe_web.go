package central

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/jackc/pgx/v5/pgconn"
)

// ContextoOndaPendWeb reúne apenas os metadados de onda exibidos na página de detalhe de uma
// pendência, sem carregar as demais US, MRs, pendências ou mensagens da onda.
type ContextoOndaPendWeb struct {
	ID      int64
	Titulo  string
	Dono    *Usuario
	Maquina *Maquina
}

// DetalhePendenciaWeb consolida, numa única transação REPEATABLE READ, todos os dados específicos
// da página GET /p/{projeto}/{ref}/{n}, preservando o recorte de visibilidade. É exclusivo do
// servidor web e não cruza a API RPC.
type DetalhePendenciaWeb struct {
	Pendencia  Pendencia
	Onda       *ContextoOndaPendWeb
	ProjetoTom int
	Taiga      Taiga
	MRs        []MR
	Historico  []RespostaRegistrada
	Spec       *SpecCache
	ErroSpec   error
}

// DetalhePendenciaWeb lê a pendência, o contexto leve da onda (aberta ou encerrada), o tom do
// projeto, os metadados da US exibidos na página (Taiga e MRs), o histórico de respostas com
// nomes resolvidos em lote e, quando aplicável, a spec da validação na mesma transação.
func (s *Store) DetalhePendenciaWeb(ctx context.Context, p refs.Pend) (DetalhePendenciaWeb, error) {
	out := DetalhePendenciaWeb{
		MRs:       []MR{},
		Historico: []RespostaRegistrada{},
	}
	err := s.ler(ctx, func(tx *tx) error {
		alvo, err := resolverUS(ctx, tx, p.US, nil)
		if err != nil {
			return err
		}
		ps, err := carregarPendenciasSQL(ctx, tx, true, `WHERE p.projeto = ? AND p.ref = ? AND p.numero = ?`, alvo.Projeto, alvo.Ref, p.Numero)
		if err != nil {
			return err
		}
		if len(ps) == 0 {
			return naoEncontrado(refs.PendID(p.US.Ref, p.Numero)+" não existe", "veja as pendências com orq pend list")
		}
		out.Pendencia = ps[0]
		if out.Historico, err = carregarHistoricoRespostasLote(ctx, tx, alvo.Projeto, alvo.Ref, p.Numero); err != nil {
			return err
		}

		// Metadados auxiliares são opcionais (como no fluxo legado com completarOndas e LerUS):
		// um savepoint único permite recuperar de erro isolado de enriquecimento sem abortar a
		// transação nem ocultar erros críticos de conexão, contexto ou autorização.
		if _, err := tx.ExecContext(ctx, `SAVEPOINT det_aux`); err != nil {
			return err
		}
		recuperarAux := func(auxErr error) error {
			if ehErroCriticoLeitura(ctx, auxErr) {
				return auxErr
			}
			if _, rbErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT det_aux`); rbErr != nil {
				return auxErr
			}
			return nil
		}

		if out.Pendencia.OndaID > 0 {
			onda, auxErr := s.carregarContextoOndaPendWeb(ctx, tx, out.Pendencia.OndaID)
			if auxErr != nil {
				if err := recuperarAux(auxErr); err != nil {
					return err
				}
			} else {
				out.Onda = onda
			}
		}

		var tom int
		if auxErr := tx.QueryRowContext(ctx, `SELECT indice FROM projeto_tom WHERE projeto = ?`, alvo.Projeto).Scan(&tom); auxErr != nil && !semLinha(auxErr) {
			if err := recuperarAux(auxErr); err != nil {
				return err
			}
		} else if auxErr == nil {
			out.ProjetoTom = tom
		}

		if taiga, auxErr := carregarTaiga(ctx, tx, alvo.Chave()); auxErr != nil {
			if err := recuperarAux(auxErr); err != nil {
				return err
			}
		} else {
			out.Taiga = taiga
		}

		if mrs, auxErr := carregarMRs(ctx, tx, alvo.Projeto, alvo.Ref); auxErr != nil {
			if err := recuperarAux(auxErr); err != nil {
				return err
			}
		} else {
			out.MRs = mrs
		}

		if out.Pendencia.Tipo == "validacao" && out.Pendencia.SHAValidacao != nil {
			sc, specErr := carregarSpecValidacaoTx(ctx, tx, alvo.US, *out.Pendencia.SHAValidacao)
			if specErr != nil {
				if ehErroCriticoLeitura(ctx, specErr) {
					return specErr
				}
				// Se o erro veio do banco (não de regra/naoEncontrado), limpa eventual estado
				// abortado na transação antes de devolver o aviso degradado no painel da spec.
				if output.AsError(specErr).Exit != output.ExitNotFound {
					if _, rbErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT det_aux`); rbErr != nil {
						return specErr
					}
				}
				out.ErroSpec = specErr
			} else {
				out.Spec = &sc
			}
		}
		return nil
	})
	return out, err
}

// ehErroCriticoLeitura identifica falhas de contexto, transporte ou indisponibilidade global do
// banco que nunca devem ser ocultadas por degradação de metadados auxiliares.
func ehErroCriticoLeitura(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var connErr *pgconn.ConnectError
	if errors.As(err, &connErr) {
		return true
	}
	switch output.AsError(err).Code {
	case "banco_indisponivel", "banco_ocupado", "versao_do_banco", "banco_somente_leitura":
		return true
	}
	return false
}

func (s *Store) carregarContextoOndaPendWeb(ctx context.Context, tx *tx, ondaID int64) (*ContextoOndaPendWeb, error) {
	filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")
	filtroMaq, argsMaq, err := condicaoMaquina(ctx, tx, "o.maquina_id")
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, 1+len(argsDono)+len(argsMaq))
	args = append(args, ondaID)
	args = append(args, argsDono...)
	args = append(args, argsMaq...)

	var co ContextoOndaPendWeb
	var donoID, donoNome *string
	var maquinaID *int64
	err = tx.QueryRowContext(ctx,
		`SELECT o.id, o.titulo, u.id, u.nome, o.maquina_id
		FROM onda o
		LEFT JOIN usuario u ON u.id = o.dono_id
		WHERE o.id = ?`+filtroDono+filtroMaq,
		args...,
	).Scan(&co.ID, &co.Titulo, &donoID, &donoNome, &maquinaID)
	if semLinha(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if donoID != nil {
		co.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
	}
	if maquinaID != nil {
		ms, err := s.carregarMaquinas(ctx, tx, `WHERE m.id = ?`, *maquinaID)
		if err != nil {
			return nil, err
		}
		if len(ms) > 0 {
			m := ms[0]
			co.Maquina = &m
		}
	}
	return &co, nil
}

func carregarHistoricoRespostasLote(ctx context.Context, q querier, projeto string, ref, numero int) ([]RespostaRegistrada, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT ts, tipo, detalhe FROM evento WHERE projeto = ? AND ref = ? AND tipo IN ('pend.responder', 'pend.itens_responder') AND detalhe::jsonb ->> 'id' = ? ORDER BY id`,
		projeto, ref, refs.PendID(ref, numero),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hist := []RespostaRegistrada{}
	for rows.Next() {
		var ts, tipoEv, d string
		if err := rows.Scan(&ts, &tipoEv, &d); err != nil {
			return nil, err
		}
		if tipoEv == "pend.itens_responder" {
			var e struct {
				Por   string `json:"por"`
				Itens []struct {
					Item        string  `json:"item"`
					Opcao       *int    `json:"opcao"`
					TituloOpcao *string `json:"titulo_opcao"`
					Texto       *string `json:"texto"`
					Versao      int     `json:"versao"`
				} `json:"itens"`
			}
			if err := json.Unmarshal([]byte(d), &e); err != nil {
				continue
			}
			for _, it := range e.Itens {
				txt := fmt.Sprintf("[%s v%d]", it.Item, it.Versao)
				if it.Texto != nil && *it.Texto != "" {
					txt += " " + *it.Texto
				}
				txtCopy := txt
				hist = append(hist, RespostaRegistrada{Em: ts, Por: e.Por, Opcao: it.Opcao, TituloOpcao: it.TituloOpcao, Texto: &txtCopy})
			}
			continue
		}
		var e struct {
			Por         string  `json:"por"`
			Opcao       *int    `json:"opcao"`
			TituloOpcao *string `json:"titulo_opcao"`
			Texto       *string `json:"texto"`
		}
		if err := json.Unmarshal([]byte(d), &e); err != nil {
			continue
		}
		hist = append(hist, RespostaRegistrada{Em: ts, Por: e.Por, Opcao: e.Opcao, TituloOpcao: e.TituloOpcao, Texto: e.Texto})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	if len(hist) == 0 {
		return hist, nil
	}

	vistos := make(map[string]struct{}, len(hist))
	args := make([]any, 0, len(hist))
	for _, h := range hist {
		if h.Por == "" {
			continue
		}
		if _, ok := vistos[h.Por]; ok {
			continue
		}
		vistos[h.Por] = struct{}{}
		args = append(args, h.Por)
	}
	if len(args) == 0 {
		return hist, nil
	}

	ph := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
	uRows, err := q.QueryContext(ctx, `SELECT id, nome FROM usuario WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer uRows.Close()
	nomes := make(map[string]string, len(args))
	for uRows.Next() {
		var id, nome string
		if err := uRows.Scan(&id, &nome); err != nil {
			return nil, err
		}
		nomes[id] = nome
	}
	if err := uRows.Err(); err != nil {
		return nil, err
	}
	for i := range hist {
		if nome, ok := nomes[hist[i].Por]; ok {
			hist[i].PorNome = nome
		}
	}
	return hist, nil
}

func carregarSpecValidacaoTx(ctx context.Context, q querier, alvo refs.US, sha string) (SpecCache, error) {
	var out SpecCache
	sp, err := carregarSpec(ctx, q, alvo.Projeto, alvo.Ref)
	if err != nil {
		return SpecCache{}, err
	}
	if sp == nil {
		return SpecCache{}, naoEncontrado(alvo.Chave()+" não tem spec registrada", "registre com orq spec registrar "+refs.Exibir(alvo.Ref)+" --caminho <pasta> --mr <url>")
	}
	out.Spec = *sp
	if out.Leitura, err = lerLeituraSpec(ctx, q, alvo.Projeto, alvo.Ref); err != nil {
		return SpecCache{}, err
	}
	if sha == "" && out.Leitura != nil && out.Leitura.SHA != nil {
		sha = *out.Leitura.SHA
	}
	if sha == "" {
		return out, nil
	}
	out.Versao, err = lerVersaoSpec(ctx, q, alvo.Projeto, alvo.Ref, sha)
	return out, err
}
