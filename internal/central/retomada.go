package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

// Modos e estados válidos para retomada idempotente de sessões ociosas (US #145).
const (
	ModoRetomadaAutomatica = "automatica"
	ModoRetomadaManual     = "manual"

	StatusRetomadaAutorizada       = "autorizada"
	StatusRetomadaEnviada          = "enviada"
	StatusRetomadaIncerta          = "incerta"
	StatusRetomadaConcluida        = "concluida"
	StatusRetomadaImpedida         = "impedida"
	StatusRetomadaCancelada        = "cancelada"
	StatusRetomadaEvitadaRelatorio = "evitada_relatorio"

	MaxTentativasRetomadaPadrao = 2
	MaxTentativasRetomadaLimite = 10
)

// ModosRetomada são os modos aceitos de retomada.
var ModosRetomada = []string{ModoRetomadaAutomatica, ModoRetomadaManual}

// StatusRetomada são os estados possíveis de uma tentativa de retomada.
var StatusRetomada = []string{
	StatusRetomadaAutorizada,
	StatusRetomadaEnviada,
	StatusRetomadaIncerta,
	StatusRetomadaConcluida,
	StatusRetomadaImpedida,
	StatusRetomadaCancelada,
	StatusRetomadaEvitadaRelatorio,
}

// RetomadaTentativa registra uma solicitação ou tentativa de retomada de sessão ociosa.
type RetomadaTentativa struct {
	ID            int64   `json:"id"`
	Projeto       string  `json:"projeto"`
	Ref           int     `json:"ref"`
	US            string  `json:"us"`
	OndaID        int64   `json:"onda_id"`
	Ciclo         int     `json:"ciclo"`
	Rodada        int     `json:"rodada"`
	Tentativa     int     `json:"tentativa"`
	Chave         string  `json:"chave"`
	Modo          string  `json:"modo"`
	Motivo        string  `json:"motivo"`
	ReservaID     *int64  `json:"reserva_id,omitempty"`
	Geracao       *int64  `json:"geracao,omitempty"`
	PaneID        *string `json:"pane_id,omitempty"`
	SHA           *string `json:"sha,omitempty"`
	Coordenador   *string `json:"coordenador,omitempty"`
	MaxTentativas int     `json:"max_tentativas"`
	Status        string  `json:"status"`
	Impedimento   *string `json:"impedimento,omitempty"`
	FimTestesEm   *string `json:"fim_testes_em,omitempty"`
	CriadaEm      string  `json:"criada_em"`
	AtualizadaEm  string  `json:"atualizada_em"`
	ConcluidaEm   *string `json:"concluida_em,omitempty"`
}

// PedidoRetomada contém o contexto revalidado para solicitar uma retomada idempotente.
type PedidoRetomada struct {
	Chave               string  `json:"chave"`
	Ciclo               *int    `json:"ciclo,omitempty"`
	Rodada              int     `json:"rodada"`
	Papel               *string `json:"papel,omitempty"`
	Modo                string  `json:"modo,omitempty"`   // padrão: automatica
	Motivo              string  `json:"motivo,omitempty"` // padrão: ocioso_sem_relatorio
	ReservaID           *int64  `json:"reserva_id,omitempty"`
	Geracao             *int64  `json:"geracao,omitempty"`
	PaneID              *string `json:"pane_id,omitempty"`
	SHA                 *string `json:"sha,omitempty"`
	StatusPane          string  `json:"status_pane,omitempty"` // working, idle, done, blocked, sumiu, falhou
	BackgroundAtivo     bool    `json:"background_ativo,omitempty"`
	RelatorioValido     bool    `json:"relatorio_valido,omitempty"`
	FimTestesEm         *string `json:"fim_testes_em,omitempty"`
	MaxTentativas       int     `json:"max_tentativas,omitempty"`
	DryRun              bool    `json:"dry_run,omitempty"`
	ReconciliarAnterior bool    `json:"reconciliar_anterior,omitempty"`
}

// ResultadoRetomada informa se a retomada foi autorizada e a ação recomendada ao coordenador.
type ResultadoRetomada struct {
	Autorizada       bool               `json:"autorizada"`
	Acao             string             `json:"acao"` // retomar | dry_run | relatorio_ja_disponivel | aguardar_trabalho | aguardar_decisao | ja_registrada | ja_em_andamento | reconciliacao_pendente | impedimento
	JaExiste         bool               `json:"ja_existe"`
	Duplicada        bool               `json:"duplicada"`
	BloqueiaApenasUS bool               `json:"bloqueia_apenas_us"`
	Impedimento      string             `json:"impedimento,omitempty"`
	Retomada         *RetomadaTentativa `json:"retomada,omitempty"`
}

// AtualizacaoRetomada altera o estado de uma retomada após tentativa de envio ou conclusão.
type AtualizacaoRetomada struct {
	Chave       string  `json:"chave"`
	Status      string  `json:"status"`
	Impedimento *string `json:"impedimento,omitempty"`
}

// FiltroRetomadas restringe a listagem de retomadas.
type FiltroRetomadas struct {
	OndaID  int64    `json:"onda_id,omitempty"`
	Projeto string   `json:"projeto,omitempty"`
	US      *refs.US `json:"us,omitempty"`
	Ciclo   int      `json:"ciclo,omitempty"`
	Rodada  int      `json:"rodada,omitempty"`
}

func validarPedidoRetomada(p *PedidoRetomada) error {
	var err error
	if p.Chave, err = validarChaveTelemetria(p.Chave); err != nil {
		return err
	}
	if p.Ciclo != nil && *p.Ciclo < 1 {
		return uso("--ciclo precisa ser 1 ou mais", "")
	}
	if p.Rodada < 1 {
		return uso("--rodada precisa ser 1 ou mais", "")
	}
	if p.Papel != nil {
		pp := strings.ToLower(strings.TrimSpace(*p.Papel))
		if !contem(Papeis, pp) {
			return uso(fmt.Sprintf("--papel %q inválido", *p.Papel), "use "+strings.Join(Papeis, ", "))
		}
		p.Papel = &pp
	}
	if strings.TrimSpace(p.Modo) == "" {
		p.Modo = ModoRetomadaAutomatica
	}
	p.Modo = strings.ToLower(strings.TrimSpace(p.Modo))
	if !contem(ModosRetomada, p.Modo) {
		return uso(fmt.Sprintf("--modo %q inválido", p.Modo), "use automatica ou manual")
	}
	if strings.TrimSpace(p.Motivo) == "" {
		p.Motivo = "ocioso_sem_relatorio"
	}
	m := strings.TrimSpace(p.Motivo)
	if len(m) > 200 || temControle(m) || !utf8.ValidString(m) {
		return uso("--motivo inválido (até 200 bytes, sem caractere de controle)", "")
	}
	p.Motivo = m
	if p.ReservaID != nil && *p.ReservaID <= 0 {
		return uso("--reserva precisa ser 1 ou mais", "")
	}
	if p.Geracao != nil && *p.Geracao <= 0 {
		return uso("--geracao precisa ser 1 ou mais", "")
	}
	if p.PaneID != nil {
		pn := strings.TrimSpace(*p.PaneID)
		if pn == "" || len(pn) > 128 || temControle(pn) || !utf8.ValidString(pn) {
			return uso("--pane inválido", "")
		}
		p.PaneID = &pn
	}
	if p.SHA, err = normalizarSHAOpt(p.SHA); err != nil {
		return err
	}
	if p.FimTestesEm, err = normalizarInstanteOpt("--fim-testes", p.FimTestesEm); err != nil {
		return err
	}
	p.StatusPane = strings.ToLower(strings.TrimSpace(p.StatusPane))
	if p.MaxTentativas == 0 {
		p.MaxTentativas = MaxTentativasRetomadaPadrao
	}
	if p.MaxTentativas < 1 || p.MaxTentativas > MaxTentativasRetomadaLimite {
		return uso(fmt.Sprintf("--max-tentativas precisa estar entre 1 e %d", MaxTentativasRetomadaLimite), "")
	}
	return nil
}

func scanRetomada(scan func(dest ...any) error) (RetomadaTentativa, error) {
	var r RetomadaTentativa
	if err := scan(
		&r.ID, &r.Projeto, &r.Ref, &r.OndaID, &r.Ciclo, &r.Rodada, &r.Tentativa,
		&r.Chave, &r.Modo, &r.Motivo, &r.ReservaID, &r.Geracao, &r.PaneID, &r.SHA,
		&r.Coordenador, &r.MaxTentativas, &r.Status, &r.Impedimento, &r.FimTestesEm,
		&r.CriadaEm, &r.AtualizadaEm, &r.ConcluidaEm,
	); err != nil {
		return RetomadaTentativa{}, err
	}
	r.US = refs.US{Projeto: r.Projeto, Ref: r.Ref}.Chave()
	return r, nil
}

const colsRetomada = `id, projeto, ref, onda_id, ciclo, rodada, tentativa,
	chave, modo, motivo, reserva_id, geracao, pane_id, sha,
	coordenador, max_tentativas, status, impedimento, fim_testes_em,
	criada_em, atualizada_em, concluida_em`

func lerRetomadaPorChave(ctx context.Context, q querier, projeto string, ref int, chave string) (RetomadaTentativa, bool, error) {
	row := q.QueryRowContext(ctx, `SELECT `+colsRetomada+` FROM retomada_tentativa WHERE projeto = ? AND ref = ? AND chave = ?`, projeto, ref, chave)
	r, err := scanRetomada(row.Scan)
	if err == sql.ErrNoRows {
		return RetomadaTentativa{}, false, nil
	}
	if err != nil {
		return RetomadaTentativa{}, false, err
	}
	return r, true, nil
}

func detalheRetomada(r RetomadaTentativa) map[string]any {
	d := map[string]any{
		"ciclo":          r.Ciclo,
		"rodada":         r.Rodada,
		"tentativa":      r.Tentativa,
		"chave":          r.Chave,
		"modo":           r.Modo,
		"motivo":         r.Motivo,
		"max_tentativas": r.MaxTentativas,
		"status":         r.Status,
	}
	if r.ReservaID != nil {
		d["reserva_id"] = *r.ReservaID
	}
	if r.Geracao != nil {
		d["geracao"] = *r.Geracao
	}
	if r.SHA != nil {
		d["sha"] = *r.SHA
	}
	if r.Impedimento != nil {
		d["impedimento"] = *r.Impedimento
	}
	if r.FimTestesEm != nil {
		d["fim_testes_em"] = *r.FimTestesEm
	}
	return d
}

// SolicitarRetomada revalida atomicamente o despacho vivo (status, ciclo, rodada, papel, reserva,
// geração, pane, SHA e autorização), relatório, pendências humanas e decisões de classe abertas,
// trabalho ativo e exclusividade (contra dois coordenadores, reinício e envio incerto) antes de
// autorizar a retomada de uma sessão ociosa. Em DryRun, executa todas as validações em transação
// somente-leitura sem persistir linhas nem consumir vagas/métricas.
func (s *Store) SolicitarRetomada(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoRetomada) (ResultadoRetomada, error) {
	if err := validarPedidoRetomada(&p); err != nil {
		return ResultadoRetomada{}, err
	}
	var out ResultadoRetomada
	execFn := func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var statusUS string
		var cicloAtual int
		var paneUS, papelUS *string
		var rodadaUS *int
		if err := tx.QueryRowContext(ctx, `SELECT status, ciclo, pane_id, papel, rodada FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&statusUS, &cicloAtual, &paneUS, &papelUS, &rodadaUS); err != nil {
			return err
		}
		agora := s.agora()
		coordAutor := autor(coord, alvo)

		// Helper para gravar impedimento sem violar FK (O4) e sem travar outras US.
		// Em DryRun não persiste nada no banco (S4).
		registrarImpedimento := func(motivoImp string, resIDFK *int64) error {
			if p.DryRun {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "impedimento",
					BloqueiaApenasUS: true,
					Impedimento:      motivoImp,
				}
				return nil
			}
			tent := 1
			_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(tentativa), 0) + 1 FROM retomada_tentativa WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`,
				alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada).Scan(&tent)
			if _, err := tx.ExecContext(ctx, `INSERT INTO retomada_tentativa
				(projeto, ref, onda_id, ciclo, rodada, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sha, coordenador, max_tentativas, status, impedimento, fim_testes_em, criada_em, atualizada_em, concluida_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, tent, p.Chave, p.Modo, p.Motivo,
				resIDFK, p.Geracao, p.PaneID, p.SHA, coordAutor, p.MaxTentativas,
				StatusRetomadaImpedida, motivoImp, nil, agora, agora, agora); err != nil {
				return err
			}
			novo, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave)
			if err != nil {
				return err
			}
			if err := s.registrar(ctx, tx, evento{
				coordenador: coordAutor, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
				tipo: "us.retomada_impedida", detalhe: detalheRetomada(novo),
			}); err != nil {
				return err
			}
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "impedimento",
				BloqueiaApenasUS: true,
				Impedimento:      motivoImp,
				Retomada:         &novo,
			}
			return nil
		}

		// Idempotência pela mesma chave (ex.: reinício do mesmo coordenador com a mesma chave).
		if ex, ok, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave); err != nil {
			return err
		} else if ok {
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "ja_registrada",
				JaExiste:         true,
				BloqueiaApenasUS: true,
				Retomada:         &ex,
			}
			if ex.Impedimento != nil {
				out.Impedimento = *ex.Impedimento
			}
			return nil
		}

		// 1. Relatório válido já apareceu: não retomar; reconcilia tentativa ativa pendente (O7).
		if p.RelatorioValido {
			if !p.DryRun {
				// Encerra qualquer tentativa ativa/enviada/incerta da rodada como concluída/evitada.
				if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
					SET status = CASE WHEN status = 'autorizada' THEN 'evitada_relatorio' ELSE 'concluida' END,
					    atualizada_em = ?, concluida_em = COALESCE(concluida_em, ?)
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
					  AND status IN ('autorizada', 'enviada', 'incerta')`,
					agora, agora, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada); err != nil {
					return err
				}
				tent := 1
				_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(tentativa), 0) + 1 FROM retomada_tentativa WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`,
					alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada).Scan(&tent)
				if _, err := tx.ExecContext(ctx, `INSERT INTO retomada_tentativa
					(projeto, ref, onda_id, ciclo, rodada, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sha, coordenador, max_tentativas, status, fim_testes_em, criada_em, atualizada_em, concluida_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, tent, p.Chave, p.Modo, p.Motivo,
					p.Geracao, p.PaneID, p.SHA, coordAutor, p.MaxTentativas,
					StatusRetomadaEvitadaRelatorio, p.FimTestesEm, agora, agora, agora); err != nil {
					return err
				}
				novo, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave)
				if err != nil {
					return err
				}
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "relatorio_ja_disponivel",
					BloqueiaApenasUS: true,
					Retomada:         &novo,
				}
				return nil
			}
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "relatorio_ja_disponivel",
				BloqueiaApenasUS: true,
			}
			return nil
		}

		// 2. Trabalho ativo (working ou processo em background): acompanhar sem reenviar prompt.
		if p.StatusPane == "working" || p.BackgroundAtivo {
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "aguardar_trabalho",
				BloqueiaApenasUS: true,
			}
			return nil
		}

		// 3. Espera por decisão humana: pendência aberta sem resposta OU decisão de classe aberta (O2).
		var pendAberta int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia WHERE projeto = ? AND ref = ? AND aberta = TRUE AND respondida_em IS NULL`,
			alvo.Projeto, alvo.Ref).Scan(&pendAberta); err != nil {
			return err
		}
		if pendAberta > 0 {
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "aguardar_decisao",
				BloqueiaApenasUS: true,
				Impedimento:      "pendencia_aberta",
			}
			return nil
		}
		var decAberta int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta'`,
			alvo.Projeto, alvo.Ref, cicloAtual).Scan(&decAberta); err != nil {
			return err
		}
		if decAberta > 0 {
			out = ResultadoRetomada{
				Autorizada:       false,
				Acao:             "aguardar_decisao",
				BloqueiaApenasUS: true,
				Impedimento:      "decisao_classe_aberta",
			}
			return nil
		}

		// 4. Validação estrita do despacho vivo ANTES de gravar telemetria ou autorizar (O1, O4).
		if statusUS == "done" {
			return registrarImpedimento("us_concluida", nil)
		}
		if statusUS == "wait" {
			return registrarImpedimento("us_sem_despacho_ativo", nil)
		}
		if p.Ciclo != nil && *p.Ciclo != cicloAtual {
			return registrarImpedimento(fmt.Sprintf("ciclo_divergente:%d!=%d", *p.Ciclo, cicloAtual), nil)
		}
		if rodadaUS != nil && *rodadaUS != p.Rodada {
			return registrarImpedimento(fmt.Sprintf("rodada_divergente_despacho:%d!=%d", p.Rodada, *rodadaUS), nil)
		}
		if p.Papel != nil && papelUS != nil && *papelUS != "" && *p.Papel != *papelUS {
			return registrarImpedimento(fmt.Sprintf("papel_divergente_despacho:%s!=%s", *p.Papel, *papelUS), nil)
		}
		if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
			return registrarImpedimento("divergencia_despacho", nil)
		}

		// Revalidação de reserva (fornecida ou ativa da US) + despacho_controle (O1, O4).
		var resIDValido *int64
		var resGeracaoValida *int64
		var resPaneValido *string
		var resPapel *string
		if p.ReservaID != nil {
			var resProj, resStatus, resExpira string
			var resRef int
			var resGer int64
			var resPane, resPapelAtual sql.NullString
			errRes := tx.QueryRowContext(ctx, `SELECT projeto, ref, estado, geracao, vence_em, pane_id, COALESCE(papel_atual, papel) FROM reserva WHERE id = ?`, *p.ReservaID).
				Scan(&resProj, &resRef, &resStatus, &resGer, &resExpira, &resPane, &resPapelAtual)
			if errRes == sql.ErrNoRows {
				// O4: reserva não existe -> grava impedimento com reserva_id = NULL para não violar FK.
				return registrarImpedimento(fmt.Sprintf("reserva_nao_encontrada:%d", *p.ReservaID), nil)
			}
			if errRes != nil {
				return errRes
			}
			idCopy := *p.ReservaID
			resIDValido = &idCopy
			if resProj != alvo.Projeto || resRef != alvo.Ref {
				return registrarImpedimento("reserva_outra_us", resIDValido)
			}
			if resStatus != ReservaAtiva {
				return registrarImpedimento("reserva_encerrada", resIDValido)
			}
			if expT, errT := time.Parse(time.RFC3339, resExpira); errT == nil {
				if agoraT, errA := time.Parse(time.RFC3339, agora); errA == nil && !expT.After(agoraT) {
					return registrarImpedimento("reserva_expirada", resIDValido)
				}
			}
			if p.Geracao != nil && *p.Geracao != resGer {
				return registrarImpedimento("reserva_fencing_divergente", resIDValido)
			}
			resGeracaoValida = &resGer
			if resPane.Valid && resPane.String != "" {
				pn := resPane.String
				resPaneValido = &pn
				if p.PaneID != nil && *p.PaneID != pn {
					return registrarImpedimento("pane_divergente_reserva", resIDValido)
				}
			}
			if resPapelAtual.Valid && resPapelAtual.String != "" {
				pp := resPapelAtual.String
				resPapel = &pp
			}
		} else {
			// Tenta derivar da reserva ativa da US; se existir, exige compatibilidade completa.
			var resID, resGer int64
			var resExpira string
			var resPane, resPapelAtual sql.NullString
			errAt := tx.QueryRowContext(ctx, `SELECT id, geracao, vence_em, pane_id, COALESCE(papel_atual, papel)
				FROM reserva WHERE projeto = ? AND ref = ? AND estado = 'ativa' ORDER BY id DESC LIMIT 1`,
				alvo.Projeto, alvo.Ref).Scan(&resID, &resGer, &resExpira, &resPane, &resPapelAtual)
			if errAt == nil {
				resIDValido = &resID
				if expT, errT := time.Parse(time.RFC3339, resExpira); errT == nil {
					if agoraT, errA := time.Parse(time.RFC3339, agora); errA == nil && !expT.After(agoraT) {
						return registrarImpedimento("reserva_expirada", resIDValido)
					}
				}
				if p.Geracao != nil && *p.Geracao != resGer {
					return registrarImpedimento("reserva_fencing_divergente", resIDValido)
				}
				resGeracaoValida = &resGer
				if resPane.Valid && resPane.String != "" {
					pn := resPane.String
					resPaneValido = &pn
					if p.PaneID != nil && *p.PaneID != pn {
						return registrarImpedimento("pane_divergente_reserva", resIDValido)
					}
				}
				if resPapelAtual.Valid && resPapelAtual.String != "" {
					pp := resPapelAtual.String
					resPapel = &pp
				}
			} else if errAt != sql.ErrNoRows {
				return errAt
			} else {
				// Sem reserva ativa: exige ao menos pane ativo vinculado à US (nunca autoriza sessão órfã).
				if paneUS == nil || *paneUS == "" {
					return registrarImpedimento("sem_despacho_ativo", nil)
				}
				if p.PaneID != nil && *p.PaneID != *paneUS {
					return registrarImpedimento("pane_divergente_us", nil)
				}
				resPaneValido = paneUS
			}
		}

		if p.Papel != nil && resPapel != nil && *p.Papel != *resPapel {
			return registrarImpedimento(fmt.Sprintf("papel_divergente_reserva:%s!=%s", *p.Papel, *resPapel), resIDValido)
		}

		// Se existir despacho_controle para a reserva, valida rodada, papel, SHA e pane observado.
		if resIDValido != nil && s.ultima >= 24 {
			var dcPapel, dcSHA string
			var dcRodada int
			var dcPane sql.NullString
			errDC := tx.QueryRowContext(ctx, `SELECT papel, rodada, sha, pane_observado FROM despacho_controle WHERE reserva_id = ?`, *resIDValido).
				Scan(&dcPapel, &dcRodada, &dcSHA, &dcPane)
			if errDC == nil {
				if dcRodada != p.Rodada {
					return registrarImpedimento(fmt.Sprintf("rodada_divergente_contrato:%d!=%d", p.Rodada, dcRodada), resIDValido)
				}
				if p.Papel != nil && *p.Papel != dcPapel {
					return registrarImpedimento(fmt.Sprintf("papel_divergente_contrato:%s!=%s", *p.Papel, dcPapel), resIDValido)
				}
				if dcSHA != "" && p.SHA != nil && !shasIguais(dcSHA, *p.SHA) {
					return registrarImpedimento("sha_divergente_contrato", resIDValido)
				}
				if dcPane.Valid && dcPane.String != "" && p.PaneID != nil && *p.PaneID != dcPane.String {
					return registrarImpedimento("pane_divergente_contrato", resIDValido)
				}
			} else if errDC != sql.ErrNoRows {
				return errDC
			}
		}

		// 5. Estado inseguro do pane (sumiu, blocked, falhou).
		switch p.StatusPane {
		case "sumiu":
			return registrarImpedimento("pane_sumido", resIDValido)
		case "blocked":
			return registrarImpedimento("pane_bloqueado", resIDValido)
		case "falhou", "erro":
			return registrarImpedimento("sessao_falhou", resIDValido)
		}

		// 6. Exclusividade contra dois coordenadores, reinício e envio incerto (O7, S3).
		rowAtiva := tx.QueryRowContext(ctx, `SELECT `+colsRetomada+` FROM retomada_tentativa
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND status IN ('autorizada', 'enviada', 'incerta')
			ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada)
		if ativa, errAt := scanRetomada(rowAtiva.Scan); errAt == nil {
			if ativa.Status == StatusRetomadaIncerta {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "reconciliacao_pendente",
					Duplicada:        true,
					BloqueiaApenasUS: true,
					Impedimento:      "envio_incerto_pendente",
					Retomada:         &ativa,
				}
				return nil
			}
			// O7: reconciliação explícita de tentativa 'enviada' com evidência positiva de ociosidade.
			if ativa.Status == StatusRetomadaEnviada && p.ReconciliarAnterior && (p.StatusPane == "done" || p.StatusPane == "idle") && !p.BackgroundAtivo {
				if !p.DryRun {
					if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
						SET status = ?, atualizada_em = ?, concluida_em = ?
						WHERE id = ?`, StatusRetomadaConcluida, agora, agora, ativa.ID); err != nil {
						return err
					}
				}
			} else {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "ja_em_andamento",
					Duplicada:        true,
					BloqueiaApenasUS: true,
					Retomada:         &ativa,
				}
				return nil
			}
		} else if errAt != sql.ErrNoRows {
			return errAt
		}

		// 7. Limite configurável de tentativas efetivas na (US, ciclo, rodada).
		// Inclui 'incerta' (S3) e exclui 'evitada_relatorio'/'cancelada'.
		var usadas int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM retomada_tentativa
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
			  AND status IN ('autorizada', 'enviada', 'incerta', 'concluida')`,
			alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada).Scan(&usadas); err != nil {
			return err
		}
		if usadas >= p.MaxTentativas {
			return registrarImpedimento(fmt.Sprintf("limite_tentativas_atingido:%d/%d", usadas, p.MaxTentativas), resIDValido)
		}

		// DryRun: não persiste nada, devolve aprovação simulada (S4).
		if p.DryRun {
			out = ResultadoRetomada{
				Autorizada:       true,
				Acao:             "dry_run",
				BloqueiaApenasUS: true,
			}
			return nil
		}

		// Somente após validar o despacho vivo, grava marco fim_testes se informado (O1).
		if p.FimTestesEm != nil {
			chaveFT := fmt.Sprintf("c%d-r%d-fim-testes", cicloAtual, p.Rodada)
			if p.SHA != nil {
				chaveFT = fmt.Sprintf("c%d-r%d-%s-fim-testes", cicloAtual, p.Rodada, (*p.SHA)[:min(7, len(*p.SHA))])
			}
			var jaFT bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM telemetria_evento WHERE projeto = ? AND ref = ? AND tipo = 'fim_testes' AND chave = ?)`,
				alvo.Projeto, alvo.Ref, chaveFT).Scan(&jaFT); err != nil {
				return err
			}
			if !jaFT {
				if _, err := tx.ExecContext(ctx, `INSERT INTO telemetria_evento
					(projeto, ref, onda_id, ciclo, rodada, tipo, chave, origem_em, observado_em, sha)
					VALUES (?, ?, ?, ?, ?, 'fim_testes', ?, ?, ?, ?)`,
					alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, chaveFT, p.FimTestesEm, agora, p.SHA); err != nil {
					return err
				}
			}
		}

		// 8. Autorizar retomada.
		tent := usadas + 1
		paneFinal := p.PaneID
		if paneFinal == nil {
			paneFinal = resPaneValido
		}
		gerFinal := p.Geracao
		if gerFinal == nil {
			gerFinal = resGeracaoValida
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO retomada_tentativa
			(projeto, ref, onda_id, ciclo, rodada, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sha, coordenador, max_tentativas, status, fim_testes_em, criada_em, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, tent, p.Chave, p.Modo, p.Motivo,
			resIDValido, gerFinal, paneFinal, p.SHA, coordAutor, p.MaxTentativas,
			StatusRetomadaAutorizada, p.FimTestesEm, agora, agora); err != nil {
			return err
		}
		novo, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave)
		if err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: coordAutor, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.retomada_solicitada", detalhe: detalheRetomada(novo),
		}); err != nil {
			return err
		}
		out = ResultadoRetomada{
			Autorizada:       true,
			Acao:             "retomar",
			BloqueiaApenasUS: true,
			Retomada:         &novo,
		}
		return nil
	}

	var err error
	if p.DryRun {
		err = s.ler(ctx, execFn)
	} else {
		err = s.escrever(ctx, execFn)
	}
	return out, err
}

// AtualizarRetomada registra o desfecho de uma tentativa de retomada (enviada, incerta, concluida,
// impedida, cancelada ou evitada_relatorio).
func (s *Store) AtualizarRetomada(ctx context.Context, coord *Coordenador, ref refs.US, u AtualizacaoRetomada) (RetomadaTentativa, error) {
	var err error
	if u.Chave, err = validarChaveTelemetria(u.Chave); err != nil {
		return RetomadaTentativa{}, err
	}
	u.Status = strings.ToLower(strings.TrimSpace(u.Status))
	if !contem(StatusRetomada, u.Status) || u.Status == StatusRetomadaAutorizada {
		return RetomadaTentativa{}, uso(fmt.Sprintf("--status %q inválido", u.Status), "use enviada, incerta, concluida, impedida, cancelada ou evitada_relatorio")
	}
	if u.Impedimento, err = normalizarTextoCurto("--impedimento", u.Impedimento, 250); err != nil {
		return RetomadaTentativa{}, err
	}
	var out RetomadaTentativa
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		ex, ok, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, u.Chave)
		if err != nil {
			return err
		}
		if !ok {
			return naoEncontrado(fmt.Sprintf("retomada %q não encontrada para %s", u.Chave, alvo.Chave()), "liste com `orq us retomada listar`")
		}
		if ex.Status == u.Status && iguais(ex.Impedimento, u.Impedimento) {
			out = ex
			return nil
		}
		agora := s.agora()
		var concluidaEm any
		if u.Status == StatusRetomadaConcluida || u.Status == StatusRetomadaImpedida ||
			u.Status == StatusRetomadaCancelada || u.Status == StatusRetomadaEvitadaRelatorio {
			concluidaEm = agora
		}
		if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
			SET status = ?, impedimento = COALESCE(?, impedimento), atualizada_em = ?, concluida_em = COALESCE(?, concluida_em)
			WHERE id = ?`, u.Status, u.Impedimento, agora, concluidaEm, ex.ID); err != nil {
			return err
		}
		novo, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, u.Chave)
		if err != nil {
			return err
		}
		tipoEv := "us.retomada_atualizada"
		if u.Status == StatusRetomadaImpedida || u.Status == StatusRetomadaIncerta {
			tipoEv = "us.retomada_impedida"
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: tipoEv, detalhe: detalheRetomada(novo),
		}); err != nil {
			return err
		}
		out = novo
		return nil
	})
	return out, err
}

// ListarRetomadas lista as tentativas de retomada visíveis ao usuário atual.
func (s *Store) ListarRetomadas(ctx context.Context, coord *Coordenador, f FiltroRetomadas) ([]RetomadaTentativa, error) {
	out := []RetomadaTentativa{}
	err := s.ler(ctx, func(tx *tx) error {
		conds := []string{"1=1"}
		args := []any{}
		filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")
		if f.OndaID > 0 {
			conds = append(conds, "rt.onda_id = ?")
			args = append(args, f.OndaID)
		}
		if f.Projeto != "" {
			conds = append(conds, "rt.projeto = ?")
			args = append(args, f.Projeto)
		}
		if f.US != nil {
			alvo, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			conds = append(conds, "rt.projeto = ?", "rt.ref = ?")
			args = append(args, alvo.Projeto, alvo.Ref)
		}
		if f.Ciclo > 0 {
			conds = append(conds, "rt.ciclo = ?")
			args = append(args, f.Ciclo)
		}
		if f.Rodada > 0 {
			conds = append(conds, "rt.rodada = ?")
			args = append(args, f.Rodada)
		}
		q := `SELECT rt.id, rt.projeto, rt.ref, rt.onda_id, rt.ciclo, rt.rodada, rt.tentativa,
			rt.chave, rt.modo, rt.motivo, rt.reserva_id, rt.geracao, rt.pane_id, rt.sha,
			rt.coordenador, rt.max_tentativas, rt.status, rt.impedimento, rt.fim_testes_em,
			rt.criada_em, rt.atualizada_em, rt.concluida_em
			FROM retomada_tentativa rt
			JOIN onda o ON o.id = rt.onda_id
			WHERE 1=1` + filtroDono + ` AND ` + strings.Join(conds, " AND ") + `
			ORDER BY rt.id`
		rows, err := tx.QueryContext(ctx, q, append(append([]any{}, argsDono...), args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRetomada(rows.Scan)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
