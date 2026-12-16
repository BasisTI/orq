package central

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Modos e estados válidos para retomada idempotente de sessões ociosas (US #145).
const (
	ModoRetomadaAutomatica = "automatica"
	ModoRetomadaManual     = "manual"

	StatusRetomadaAutorizada       = "autorizada"
	StatusRetomadaEmEnvio          = "em_envio"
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
	StatusRetomadaEmEnvio,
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
	Papel         *string `json:"papel,omitempty"`
	Tentativa     int     `json:"tentativa"`
	Chave         string  `json:"chave"`
	Modo          string  `json:"modo"`
	Motivo        string  `json:"motivo"`
	ReservaID     *int64  `json:"reserva_id,omitempty"`
	Geracao       *int64  `json:"geracao,omitempty"`
	PaneID        *string `json:"pane_id,omitempty"`
	SessaoID      *string `json:"sessao_id,omitempty"`
	PRURL         *string `json:"pr_url,omitempty"`
	SHA           *string `json:"sha,omitempty"`
	VersaoEntrega *int    `json:"versao_entrega,omitempty"`
	Coordenador   *string `json:"coordenador,omitempty"`
	TokenEnvio    *string `json:"token_envio,omitempty"`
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
	DespachoID          *int64  `json:"despacho_id,omitempty"`
	ReservaID           *int64  `json:"reserva_id,omitempty"`
	Geracao             *int64  `json:"geracao,omitempty"`
	PaneID              *string `json:"pane_id,omitempty"`
	SessaoID            *string `json:"sessao_id,omitempty"`
	PRURL               *string `json:"pr_url,omitempty"`
	SHA                 *string `json:"sha,omitempty"`
	VersaoEntrega       *int    `json:"versao_entrega,omitempty"`
	StatusPane          string  `json:"status_pane,omitempty"` // working, idle, done, blocked, sumiu, falhou
	BackgroundAtivo     bool    `json:"background_ativo,omitempty"`
	RelatorioValido     bool    `json:"relatorio_valido,omitempty"`
	FimTestesEm         *string `json:"fim_testes_em,omitempty"`
	MaxTentativas       int     `json:"max_tentativas,omitempty"`
	DryRun              bool    `json:"dry_run,omitempty"`
	SomenteReconciliar  bool    `json:"somente_reconciliar,omitempty"`
	ReconciliarAnterior bool    `json:"reconciliar_anterior,omitempty"`
	ConfirmarPreEnvio   bool    `json:"confirmar_pre_envio,omitempty"`
	ProvaNaoEnvio       *string `json:"prova_nao_envio,omitempty"`
	DecisaoHumana       *string `json:"decisao_humana,omitempty"`
}

// ResultadoRetomada informa se a retomada foi autorizada e a ação recomendada ao coordenador.
type ResultadoRetomada struct {
	Autorizada       bool               `json:"autorizada"`
	Acao             string             `json:"acao"` // retomar | dry_run | confirmado_pre_envio | relatorio_ja_disponivel | aguardar_trabalho | aguardar_decisao | ja_registrada | ja_em_andamento | reconciliacao_pendente | impedimento
	JaExiste         bool               `json:"ja_existe"`
	Duplicada        bool               `json:"duplicada"`
	BloqueiaApenasUS bool               `json:"bloqueia_apenas_us"`
	Impedimento      string             `json:"impedimento,omitempty"`
	Retomada         *RetomadaTentativa `json:"retomada,omitempty"`
}

// AtualizacaoRetomada altera o estado de uma retomada após tentativa de envio ou conclusão.
type AtualizacaoRetomada struct {
	Chave             string  `json:"chave"`
	Status            string  `json:"status"`
	Impedimento       *string `json:"impedimento,omitempty"`
	TokenEnvio        *string `json:"token_envio,omitempty"`
	RecusaPreEnvio    bool    `json:"recusa_pre_envio,omitempty"`
	EntregaAntesEnvio bool    `json:"entrega_antes_envio,omitempty"`
	VersaoEntrega     *int    `json:"versao_entrega,omitempty"`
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
	if p.SessaoID, err = normalizarTextoCurto("--sessao", p.SessaoID, 128); err != nil {
		return err
	}
	if p.PRURL != nil && strings.TrimSpace(*p.PRURL) != "" {
		prNorm, errPR := normalizarPRURL(*p.PRURL)
		if errPR != nil {
			return errPR
		}
		p.PRURL = &prNorm
	} else {
		p.PRURL = nil
	}
	if p.VersaoEntrega != nil && *p.VersaoEntrega < 1 {
		return uso("--versao-entrega precisa ser 1 ou mais", "")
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
	if p.ProvaNaoEnvio, err = normalizarTextoCurto("--prova-nao-envio", p.ProvaNaoEnvio, 200); err != nil {
		return err
	}
	if p.DecisaoHumana, err = normalizarTextoCurto("--decisao-humana", p.DecisaoHumana, 120); err != nil {
		return err
	}
	return nil
}

func scanRetomada(scan func(dest ...any) error) (RetomadaTentativa, error) {
	var r RetomadaTentativa
	if err := scan(
		&r.ID, &r.Projeto, &r.Ref, &r.OndaID, &r.Ciclo, &r.Rodada, &r.Papel, &r.Tentativa,
		&r.Chave, &r.Modo, &r.Motivo, &r.ReservaID, &r.Geracao, &r.PaneID, &r.SessaoID, &r.PRURL, &r.SHA,
		&r.VersaoEntrega, &r.Coordenador, &r.MaxTentativas, &r.Status, &r.Impedimento, &r.FimTestesEm,
		&r.CriadaEm, &r.AtualizadaEm, &r.ConcluidaEm,
	); err != nil {
		return RetomadaTentativa{}, err
	}
	r.US = refs.US{Projeto: r.Projeto, Ref: r.Ref}.Chave()
	return r, nil
}

const colsRetomada = `id, projeto, ref, onda_id, ciclo, rodada, papel, tentativa,
	chave, modo, motivo, reserva_id, geracao, pane_id, sessao_id, pr_url, sha,
	versao_entrega, coordenador, max_tentativas, status, impedimento, fim_testes_em,
	criada_em, atualizada_em, concluida_em`

func gerarTokenEnvio() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func contemIdentificadorExato(corpus, alvo string) bool {
	a := strings.ToLower(strings.TrimSpace(alvo))
	if a == "" {
		return false
	}
	re := regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.-])` + regexp.QuoteMeta(a) + `(?:$|[^a-z0-9_.-])`)
	return re.MatchString(corpus)
}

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
	if r.Papel != nil {
		d["papel"] = *r.Papel
	}
	if r.ReservaID != nil {
		d["reserva_id"] = *r.ReservaID
	}
	if r.Geracao != nil {
		d["geracao"] = *r.Geracao
	}
	if r.PRURL != nil {
		d["pr_url"] = *r.PRURL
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

// despachoVigente é o despacho vigente resolvido pela própria Central (despacho_controle + reserva).
type despachoVigente struct {
	ID        int64 // 0 quando a reserva é anterior ao contrato (sem linha em despacho_controle)
	ReservaID int64
	Geracao   int64
	Ciclo     int
	Rodada    int
	Papel     string
	Dono      string
	SHA       string
	Pane      string
}

// conferirDespachoVigenteTx é a regra comum de despacho vigente e titular (US #145, R12: O1 e O12),
// aplicada do mesmo jeito na criação da tentativa, na confirmação pré-envio e na criação da intervenção
// P3. A partir da reserva efetiva exige: reserva de agente da própria US, ativa e não vencida; dono da
// reserva igual ao coordenador que pede (titular); despacho_controle da reserva na mesma geração, no
// ciclo atual da US e na rodada vigente; e, quando o chamador informa um ID de despacho, que seja
// exatamente o despacho vigente (nunca o ID da reserva, um ID antigo ou inexistente). Devolve o código
// do impedimento (vazio quando tudo confere); o chamador não persiste nada para coordenador_divergente.
func (s *Store) conferirDespachoVigenteTx(
	ctx context.Context, tx *tx, projeto string, ref int, reservaID int64, despachoInformado *int64, rodada int, titular, agora string,
) (despachoVigente, string, error) {
	var dv despachoVigente
	var rProj, rClasse, rEstado, rVence, rDono string
	var rRef int
	var rGer int64
	err := tx.QueryRowContext(ctx, `SELECT projeto, ref, classe, estado, vence_em, dono, geracao FROM reserva WHERE id = ?`, reservaID).
		Scan(&rProj, &rRef, &rClasse, &rEstado, &rVence, &rDono, &rGer)
	if semLinha(err) {
		return dv, fmt.Sprintf("reserva_nao_encontrada:%d", reservaID), nil
	}
	if err != nil {
		return dv, "", err
	}
	dv.ReservaID, dv.Geracao, dv.Dono = reservaID, rGer, rDono
	if rProj != projeto || rRef != ref {
		return dv, "reserva_outra_us", nil
	}
	if rClasse != ClasseExecutor && rClasse != ClasseRevisor {
		return dv, "reserva_nao_e_agente:" + rClasse, nil
	}
	if titular != "" && rDono != titular {
		return dv, "coordenador_divergente", nil
	}
	if rEstado != ReservaAtiva {
		return dv, "despacho_nao_vigente:reserva_" + rEstado, nil
	}
	if expT, errT := time.Parse(time.RFC3339, rVence); errT == nil {
		if agoraT, errA := time.Parse(time.RFC3339, agora); errA == nil && !expT.After(agoraT) {
			return dv, "despacho_nao_vigente:reserva_expirada", nil
		}
	}
	var usCiclo int
	var usRodada sql.NullInt64
	var usStatus string
	if err := tx.QueryRowContext(ctx, `SELECT ciclo, rodada, status FROM us WHERE projeto = ? AND ref = ?`, projeto, ref).
		Scan(&usCiclo, &usRodada, &usStatus); err != nil {
		return dv, "", err
	}
	if usStatus == "done" || usStatus == "wait" {
		return dv, "despacho_nao_vigente:us_" + usStatus, nil
	}
	if s.ultima < 24 {
		if despachoInformado != nil {
			return dv, fmt.Sprintf("despacho_nao_vigente:%d", *despachoInformado), nil
		}
		return dv, "", nil
	}
	var dGer int64
	var dSHA string
	var dPane sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id, geracao, ciclo, rodada, papel, sha, pane_observado FROM despacho_controle WHERE reserva_id = ?`, reservaID).
		Scan(&dv.ID, &dGer, &dv.Ciclo, &dv.Rodada, &dv.Papel, &dSHA, &dPane)
	if semLinha(err) {
		dv.ID = 0
		if despachoInformado != nil {
			return dv, fmt.Sprintf("despacho_nao_vigente:%d", *despachoInformado), nil
		}
		return dv, "", nil
	}
	if err != nil {
		return dv, "", err
	}
	dv.SHA, dv.Pane = dSHA, dPane.String
	if despachoInformado != nil && *despachoInformado != dv.ID {
		return dv, fmt.Sprintf("despacho_divergente:%d!=%d", *despachoInformado, dv.ID), nil
	}
	if dGer != rGer {
		return dv, fmt.Sprintf("despacho_geracao_divergente:%d!=%d", dGer, rGer), nil
	}
	if dv.Ciclo != usCiclo {
		return dv, fmt.Sprintf("despacho_ciclo_divergente:%d!=%d", dv.Ciclo, usCiclo), nil
	}
	if usRodada.Valid && int(usRodada.Int64) != dv.Rodada {
		return dv, fmt.Sprintf("despacho_rodada_nao_vigente:%d!=%d", dv.Rodada, usRodada.Int64), nil
	}
	if rodada > 0 && rodada != dv.Rodada {
		return dv, fmt.Sprintf("rodada_divergente_contrato:%d!=%d", rodada, dv.Rodada), nil
	}
	return dv, "", nil
}

// erroTitularDivergente é a recusa única (criação, confirmação e intervenção) para quem não é o dono
// da reserva do despacho vigente. Nada é gravado na US de outro coordenador.
func erroTitularDivergente(reservaID int64, dono, quem string) error {
	return &output.Error{
		Code:     "coordenador_divergente",
		Cause:    fmt.Sprintf("o despacho vigente (reserva %d) pertence ao coordenador %q e não pode ser retomado por %q", reservaID, dono, quem),
		Recovery: "somente o coordenador titular da reserva do despacho pode criar, confirmar ou registrar intervenção",
		Exit:     output.ExitConflict,
	}
}

// validarReservaAgenteTx verifica a reserva de agente (executor/revisor, nunca build_pesado)
// associada ao despacho vivo. Quando a US já usou reservas de agente ou --reserva/--geracao foram
// informados, exige reserva de agente ativa com pane vinculado (nunca faz fallback para us.pane_id
// remanescente após liberação — O1).
func (s *Store) validarReservaAgenteTx(
	ctx context.Context, tx *tx, alvo usAlvo, agora string,
	paneUS *string, reqResID, reqGer *int64, reqPane, reqPapel, reqSHA *string, reqRodada int,
) (resIDValido *int64, resGerValida *int64, resPaneValido *string, motivoImp string, err error) {
	var resPapel *string
	if reqResID != nil {
		var resProj, resClasse, resStatus, resExpira string
		var resRef int
		var resGer int64
		var resPane, resPapelAtual sql.NullString
		errRes := tx.QueryRowContext(ctx, `SELECT projeto, ref, classe, estado, geracao, vence_em, pane_id, COALESCE(papel_atual, papel) FROM reserva WHERE id = ?`, *reqResID).
			Scan(&resProj, &resRef, &resClasse, &resStatus, &resGer, &resExpira, &resPane, &resPapelAtual)
		if errRes == sql.ErrNoRows {
			return nil, nil, nil, fmt.Sprintf("reserva_nao_encontrada:%d", *reqResID), nil
		}
		if errRes != nil {
			return nil, nil, nil, "", errRes
		}
		idCopy := *reqResID
		resIDValido = &idCopy
		if resProj != alvo.Projeto || resRef != alvo.Ref {
			return resIDValido, nil, nil, "reserva_outra_us", nil
		}
		if resClasse != ClasseExecutor && resClasse != ClasseRevisor {
			return resIDValido, nil, nil, "reserva_nao_e_agente:" + resClasse, nil
		}
		if resStatus != ReservaAtiva {
			return resIDValido, nil, nil, "reserva_encerrada", nil
		}
		if expT, errT := time.Parse(time.RFC3339, resExpira); errT == nil {
			if agoraT, errA := time.Parse(time.RFC3339, agora); errA == nil && !expT.After(agoraT) {
				return resIDValido, nil, nil, "reserva_expirada", nil
			}
		}
		if reqGer != nil && *reqGer != resGer {
			return resIDValido, nil, nil, "reserva_fencing_divergente", nil
		}
		resGerValida = &resGer
		if !resPane.Valid || strings.TrimSpace(resPane.String) == "" {
			return resIDValido, resGerValida, nil, "pane_nao_vinculado_reserva", nil
		}
		pn := resPane.String
		resPaneValido = &pn
		if reqPane != nil && *reqPane != pn {
			return resIDValido, resGerValida, resPaneValido, "pane_divergente_reserva", nil
		}
		if resPapelAtual.Valid && resPapelAtual.String != "" {
			pp := resPapelAtual.String
			resPapel = &pp
		}
	} else {
		// O1: seleciona EXCLUSIVAMENTE reserva ativa de agente (executor/revisor), nunca build_pesado.
		var resID, resGer int64
		var resExpira string
		var resPane, resPapelAtual sql.NullString
		errAt := tx.QueryRowContext(ctx, `SELECT id, geracao, vence_em, pane_id, COALESCE(papel_atual, papel)
			FROM reserva
			WHERE projeto = ? AND ref = ? AND estado = 'ativa' AND classe IN ('executor', 'revisor')
			ORDER BY id DESC LIMIT 1`,
			alvo.Projeto, alvo.Ref).Scan(&resID, &resGer, &resExpira, &resPane, &resPapelAtual)
		if errAt == nil {
			resIDValido = &resID
			if expT, errT := time.Parse(time.RFC3339, resExpira); errT == nil {
				if agoraT, errA := time.Parse(time.RFC3339, agora); errA == nil && !expT.After(agoraT) {
					return resIDValido, nil, nil, "reserva_expirada", nil
				}
			}
			if reqGer != nil && *reqGer != resGer {
				return resIDValido, nil, nil, "reserva_fencing_divergente", nil
			}
			resGerValida = &resGer
			if !resPane.Valid || strings.TrimSpace(resPane.String) == "" {
				return resIDValido, resGerValida, nil, "pane_nao_vinculado_reserva", nil
			}
			pn := resPane.String
			resPaneValido = &pn
			if reqPane != nil && *reqPane != pn {
				return resIDValido, resGerValida, resPaneValido, "pane_divergente_reserva", nil
			}
			if resPapelAtual.Valid && resPapelAtual.String != "" {
				pp := resPapelAtual.String
				resPapel = &pp
			}
		} else if errAt != sql.ErrNoRows {
			return nil, nil, nil, "", errAt
		} else {
			// Nenhuma reserva ativa de agente!
			// O1: se a US já utilizou reservas de agente (ex.: foi liberada/expirada) ou se --geracao
			// foi informada, NUNCA faz fallback para o pane remanescente da US!
			var teveReservaAgente bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM reserva WHERE projeto = ? AND ref = ? AND classe IN ('executor', 'revisor'))`,
				alvo.Projeto, alvo.Ref).Scan(&teveReservaAgente); err != nil {
				return nil, nil, nil, "", err
			}
			if teveReservaAgente || reqGer != nil {
				return nil, nil, nil, "reserva_agente_inativa", nil
			}
			// Fluxo legado sem reserva: exige pane ativo vinculado à US.
			if paneUS == nil || *paneUS == "" {
				return nil, nil, nil, "sem_despacho_ativo", nil
			}
			if reqPane != nil && *reqPane != *paneUS {
				return nil, nil, nil, "pane_divergente_us", nil
			}
			resPaneValido = paneUS
		}
	}

	if reqPapel != nil && resPapel != nil && *reqPapel != *resPapel {
		return resIDValido, resGerValida, resPaneValido, fmt.Sprintf("papel_divergente_reserva:%s!=%s", *reqPapel, *resPapel), nil
	}

	if resIDValido != nil && s.ultima >= 24 {
		var dcPapel, dcSHA string
		var dcRodada int
		var dcPane sql.NullString
		errDC := tx.QueryRowContext(ctx, `SELECT papel, rodada, sha, pane_observado FROM despacho_controle WHERE reserva_id = ?`, *resIDValido).
			Scan(&dcPapel, &dcRodada, &dcSHA, &dcPane)
		if errDC == nil {
			if dcRodada != reqRodada {
				return resIDValido, resGerValida, resPaneValido, fmt.Sprintf("rodada_divergente_contrato:%d!=%d", reqRodada, dcRodada), nil
			}
			if reqPapel != nil && *reqPapel != dcPapel {
				return resIDValido, resGerValida, resPaneValido, fmt.Sprintf("papel_divergente_contrato:%s!=%s", *reqPapel, dcPapel), nil
			}
			if dcSHA != "" && reqSHA != nil && !shasIguais(dcSHA, *reqSHA) {
				return resIDValido, resGerValida, resPaneValido, "sha_divergente_contrato", nil
			}
			if dcPane.Valid && dcPane.String != "" && reqPane != nil && *reqPane != dcPane.String {
				return resIDValido, resGerValida, resPaneValido, "pane_divergente_contrato", nil
			}
		} else if errDC != sql.ErrNoRows {
			return nil, nil, nil, "", errDC
		}
	}
	return resIDValido, resGerValida, resPaneValido, "", nil
}

var (
	reNegacaoDecisao     = regexp.MustCompile(`(?i)\b(n[ãa]o|nunca|jamais|rejeit\w*|recus\w*|negad\w*|negar|veto|vetad\w*|vedad\w*|vedar|proib\w*|abort\w*|cancel\w*|imped\w*|suspen\w*|parar|desist\w*|contra|indevid\w*|interromp\w*|encerrar|bloque\w*|manter\s+bloque\w*|sem\s+reenvio|discord\w*|descart\w*)\b`)
	reIncertezaDecisao   = regexp.MustCompile(`(?i)\b(amanh[ãa]|depois|talvez|ainda\s+vou|vou\s+decidir|vou\s+pensar|posso|indecis\w*|d[úu]vid\w*|pendente|aguard\w*|esper\w*|adiar|adiad\w*|posterg\w*|somente\s+se|apenas\s+se|desde\s+que|condicion\w*|caso\s+|se\s+a\s+|se\s+o\s+|se\s+houver|se\s+for|recebimento|recebido|ci[êe]ncia|ciente|anotado|lido|acusar|em\s+aberto|deixar\s+em\s+aberto|reservar\s+a\s+decis[ãa]o|outra\s+reuni[ãa]o|analis\w*|deliber\w*|pr[óo]xim[ao]\s+(?:semana|encontro|reuni[ãa]o|dia|ciclo))\b`)
	rePerguntaInversa    = regexp.MustCompile(`(?i)\b(manter\s+bloque\w*|deixar\b.*\bbloque\w*|impedir|proibir|bloquear|cancelar|vedar|suspender|encerrar|n[ãa]o\s+reenvi\w*|n[ãa]o\s+retom\w*|descart\w*|registrar\s+no\s+di[áa]rio|arquiv\w*|ignor\w*|adiar|posterg\w*)\b`)
	rePerguntaReenvioPos = regexp.MustCompile(`(?i)\b(reenvi\w*|retom\w*|novo\s+envio|nova\s+tentativa)\b`)
	// O7 R12: no legado pré-P3 a rodada, a US e o pane do veto vêm SÓ do campo estruturado do despacho
	// (`Despacho:`/`despacho_intervencao: <us>:r<N>:<pane>`) ou do prefixo fixo do título gerado — nunca
	// da chave livre ("origem-r1") nem do texto solto.
	reDespachoLegado = regexp.MustCompile(`(?i)despacho(?:_intervencao)?:\s*([a-z0-9._-]+/[0-9]+):r([0-9]+):(w[A-Za-z0-9_-]+:p[A-Za-z0-9_-]+)`)
	reTituloLegado   = regexp.MustCompile(`^Intervenção humana para retomada de ([a-z0-9._-]+/[0-9]+) \(R([0-9]+)[,)]`)
)

func contemNegacaoOuIncerteza(s string) bool {
	if strings.Contains(s, "?") {
		return true
	}
	return reNegacaoDecisao.MatchString(s) || reIncertezaDecisao.MatchString(s)
}

func perguntaEhDeReenvio(corpus string) bool {
	s := strings.ToLower(corpus)
	// O7 R9/R10/R11: pergunta de sentido inverso ou neutra ("Descartar o reenvio...",
	// "Registrar no diário...", "Manter bloqueado...") NUNCA autoriza reenvio!
	if rePerguntaInversa.MatchString(s) {
		return false
	}
	return rePerguntaReenvioPos.MatchString(s)
}

// respostaHumanaAutorizaReenvio (O7 R12): só a opção tipada `autorizar_reenvio` exibida com um título
// canônico do catálogo autoriza. Texto livre ("Sim") e opção editada nunca autorizam.
func respostaHumanaAutorizaReenvio(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString) bool {
	return efeitoPositivoDaEscolha(resposta, opcao, opcoesJSON, "", EfeitoAutorizaReenvio)
}

// respostaHumanaResolveDecisao (O2 R12): só a opção tipada `resolver_episodio` exibida com um título
// canônico do catálogo (com a classe exata, quando o título a cita) resolve o episódio.
func respostaHumanaResolveDecisao(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString, classe string) bool {
	return efeitoPositivoDaEscolha(resposta, opcao, opcoesJSON, classe, EfeitoResolveEpisodio)
}

// pendenciaEhVetoIntervencao (O7 R12): veto do catálogo veta; escolha inconclusiva também bloqueia.
func pendenciaEhVetoIntervencao(resp sql.NullString, respOpcao sql.NullInt64, opcoes sql.NullString) bool {
	veta, _ := efeitoVetoDaEscolha(resp, respOpcao, opcoes)
	return veta
}

// despachoVetadoPorIntervencao verifica se existe decisão humana de veto/encerramento de rodada
// vinculada ao despacho (P3 Opção 1A via tabela relacional intervencao_despacho, com fallback
// seguro para registros legados pré-P3 sem colisão de rodada R1/R10 nem de pane na chave).
func (s *Store) despachoVetadoPorIntervencao(ctx context.Context, tx *tx, projeto string, ref, ciclo, rodada int, despachoID *int64, pane string) (bool, error) {
	// 1. P3 Opção 1A: vínculo relacional direto em intervencao_despacho (sem parse textual).
	if s.ultima >= 26 {
		rows, err := tx.QueryContext(ctx, `SELECT i.despacho_id, i.pane_id, p.resposta, p.resposta_opcao, p.opcoes
			FROM intervencao_despacho i
			JOIN pendencia p ON p.projeto = i.projeto AND p.ref = i.ref AND p.numero = i.pendencia_numero
			WHERE i.projeto = ? AND i.ref = ? AND i.ciclo = ? AND i.rodada = ?
			  AND (p.respondida_em IS NOT NULL OR NOT p.aberta)`,
			projeto, ref, ciclo, rodada)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var dID int64
			var iPane, resp, opcoes sql.NullString
			var respOpcao sql.NullInt64
			if err := rows.Scan(&dID, &iPane, &resp, &respOpcao, &opcoes); err != nil {
				return false, err
			}
			if despachoID != nil && *despachoID > 0 && dID == *despachoID {
				if pendenciaEhVetoIntervencao(resp, respOpcao, opcoes) {
					return true, nil
				}
				continue
			}
			if pane != "" && iPane.Valid && iPane.String != "" && iPane.String != pane {
				continue
			}
			if pendenciaEhVetoIntervencao(resp, respOpcao, opcoes) {
				return true, nil
			}
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
	}

	// 2. Legado/migração pré-P3: pendências importadas via arquivo (slug 'intervencao-%')
	// ainda sem linha em intervencao_despacho. O escopo (US, rodada, pane) vem só do campo estruturado
	// do despacho ou do prefixo fixo do título gerado; registro sem escopo reconhecível vale para a US
	// inteira (leitura conservadora: nenhum veto existente se perde na migração).
	consultaLeg := `SELECT p.slug, p.texto, p.detalhe, p.resposta, p.resposta_opcao, p.opcoes
		FROM pendencia p
		WHERE p.projeto = ? AND p.ref = ? AND p.tipo = 'decisao'
		  AND p.slug LIKE 'intervencao-%'
		  AND (p.respondida_em IS NOT NULL OR NOT p.aberta)`
	if s.ultima >= 26 {
		consultaLeg += `
		  AND NOT EXISTS (
		    SELECT 1 FROM intervencao_despacho i
		    WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero
		  )`
	}
	rowsLeg, err := tx.QueryContext(ctx, consultaLeg, projeto, ref)
	if err != nil {
		return false, err
	}
	defer rowsLeg.Close()
	usAlvo := refs.US{Projeto: projeto, Ref: ref}.Chave()
	for rowsLeg.Next() {
		var slug, texto string
		var detalhe, resp, opcoes sql.NullString
		var respOpcao sql.NullInt64
		if err := rowsLeg.Scan(&slug, &texto, &detalhe, &resp, &respOpcao, &opcoes); err != nil {
			return false, err
		}
		if !escopoLegadoAlcanca(texto, detalhe.String, usAlvo, rodada, pane) {
			continue
		}
		if pendenciaEhVetoIntervencao(resp, respOpcao, opcoes) {
			return true, nil
		}
	}
	return false, rowsLeg.Err()
}

// escopoLegadoAlcanca decide se uma intervenção legada (arquivo pré-P3) alcança a rodada e o pane
// pedidos. Fonte única: o campo estruturado `despacho_intervencao:`/`Despacho:` (US, rodada e pane) e,
// na falta dele, o prefixo fixo do título gerado (US e rodada). A chave livre e o texto solto não
// definem escopo. Sem nenhum campo reconhecível, a intervenção alcança a US inteira.
func escopoLegadoAlcanca(titulo, detalhe, usAlvo string, rodada int, pane string) bool {
	if ms := reDespachoLegado.FindAllStringSubmatch(detalhe, -1); len(ms) > 0 {
		for _, m := range ms {
			n, err := strconv.Atoi(m[2])
			if err != nil || !strings.EqualFold(m[1], usAlvo) || n != rodada {
				continue
			}
			if pane != "" && m[3] != pane {
				continue
			}
			return true
		}
		return false
	}
	if m := reTituloLegado.FindStringSubmatch(strings.TrimSpace(titulo)); len(m) == 3 {
		n, err := strconv.Atoi(m[2])
		return err == nil && strings.EqualFold(m[1], usAlvo) && n == rodada
	}
	return true
}

func entregaCorrespondeTentativa(ativa RetomadaTentativa, p PedidoRetomada) bool {
	if ativa.PRURL != nil && *ativa.PRURL != "" {
		if p.PRURL == nil || *p.PRURL == "" || *ativa.PRURL != *p.PRURL {
			return false
		}
	}
	// O10 R6: se a tentativa congelou SHA, a entrega DEVE informar SHA compatível (nunca aceita SHA vazio!).
	if ativa.SHA != nil && *ativa.SHA != "" {
		if p.SHA == nil || *p.SHA == "" || !shasIguais(*ativa.SHA, *p.SHA) {
			return false
		}
	}
	// O10 R6: se a tentativa congelou versao_entrega, a entrega DEVE ter versao_entrega >= tentativa!
	if ativa.VersaoEntrega != nil && *ativa.VersaoEntrega > 0 {
		if p.VersaoEntrega == nil || *p.VersaoEntrega < *ativa.VersaoEntrega {
			return false
		}
	}
	return true
}

func papelEsperadoDoDespacho(statusUS string, papelUS *string) *string {
	if papelUS != nil && strings.TrimSpace(*papelUS) != "" {
		pp := strings.ToLower(strings.TrimSpace(*papelUS))
		return &pp
	}
	switch strings.ToLower(strings.TrimSpace(statusUS)) {
	case "exec":
		pp := "implementacao"
		return &pp
	case "rev":
		pp := "revisao"
		return &pp
	}
	return nil
}

// SolicitarRetomada revalida atomicamente o despacho vivo (status, ciclo, rodada, papel, reserva
// de agente executor/revisor, geração, pane, SHA e autorização), relatório, pendências humanas e
// decisões de classe abertas, trabalho ativo e exclusividade antes de autorizar a retomada.
// Em ConfirmarPreEnvio, executa a transição exclusiva autorizada -> em_envio sob trava de escrita (O1/O7).
// Em DryRun, executa em transação somente-leitura sem gravar linhas (S4).
func (s *Store) SolicitarRetomada(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoRetomada) (ResultadoRetomada, error) {
	// O11 R10: rejeitar modos mutuamente exclusivos ANTES de qualquer efeito no servidor!
	if p.SomenteReconciliar && p.ConfirmarPreEnvio {
		return ResultadoRetomada{}, uso("modos --somente-reconciliar e --confirmar-pre-envio são incompatíveis", "execute reconciliação e confirmação pré-envio em chamadas separadas")
	}
	if p.SomenteReconciliar && p.DryRun {
		return ResultadoRetomada{}, uso("modos --somente-reconciliar e --dry-run são incompatíveis", "use apenas --dry-run para simular ou --somente-reconciliar para persistir reconciliação")
	}
	if p.SomenteReconciliar && p.RelatorioValido {
		return ResultadoRetomada{}, uso("modos --somente-reconciliar e --relatorio-valido são incompatíveis", "use apenas --relatorio-valido para registrar entrega")
	}
	if p.ConfirmarPreEnvio && p.DryRun {
		return ResultadoRetomada{}, uso("modos --confirmar-pre-envio e --dry-run são incompatíveis", "não combine --confirmar-pre-envio com --dry-run")
	}
	if p.ConfirmarPreEnvio && p.RelatorioValido {
		return ResultadoRetomada{}, uso("modos --confirmar-pre-envio e --relatorio-valido são incompatíveis", "use apenas um modo por chamada")
	}
	if err := validarPedidoRetomada(&p); err != nil {
		return ResultadoRetomada{}, err
	}
	var out ResultadoRetomada
	somenteLeitura := p.DryRun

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
		papelDespacho := papelEsperadoDoDespacho(statusUS, papelUS)

		// O1 + O7 + S2: modo ConfirmarPreEnvio revalida atomicamente o vínculo CONGELADO na tentativa
		// (despacho, papel, reserva, geração, pane, rodada, SHA) e realiza a transição EXCLUSIVA
		// autorizada -> em_envio sob trava de escrita antes da transmissão do prompt.
		if p.ConfirmarPreEnvio {
			ex, ok, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave)
			if err != nil {
				return err
			}
			if !ok || ex.Status != StatusRetomadaAutorizada || ex.ConcluidaEm != nil {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "autorizacao_invalida_no_envio"}
				return nil
			}
			// O1 R6: somente o coordenador titular que criou a autorização pode assumir em_envio!
			if ex.Coordenador != nil && *ex.Coordenador != "" && coordAutor != *ex.Coordenador {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "coordenador_divergente_no_envio"}
				return nil
			}
			var pendAberta int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia WHERE projeto = ? AND ref = ? AND aberta = TRUE AND respondida_em IS NULL`,
				alvo.Projeto, alvo.Ref).Scan(&pendAberta); err != nil {
				return err
			}
			if pendAberta > 0 {
				out = ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "pendencia_aberta"}
				return nil
			}
			var decAberta int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta'`,
				alvo.Projeto, alvo.Ref, cicloAtual).Scan(&decAberta); err != nil {
				return err
			}
			if decAberta > 0 {
				out = ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "decisao_classe_aberta"}
				return nil
			}
			// O7 R12: o veto é conferido mais abaixo, contra o despacho vigente resolvido pela própria Central
			// (nunca contra o ID informado pelo chamador antes de validá-lo).
			if statusUS == "done" || statusUS == "wait" {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "us_sem_despacho_ativo"}
				return nil
			}
			if ex.Ciclo != cicloAtual || (rodadaUS != nil && *rodadaUS != ex.Rodada) {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "despacho_mudou_no_envio"}
				return nil
			}
			// O1 R5: compara o conjunto completo autorizado (rodada, ciclo, PR, SHA, reserva, geração, pane, papel).
			if p.Rodada != ex.Rodada {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: fmt.Sprintf("rodada_mudou_no_envio:%d!=%d", p.Rodada, ex.Rodada)}
				return nil
			}
			if p.Ciclo != nil && *p.Ciclo != ex.Ciclo {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: fmt.Sprintf("ciclo_mudou_no_envio:%d!=%d", *p.Ciclo, ex.Ciclo)}
				return nil
			}
			// O1: nunca substitui os vínculos congelados da tentativa pelos do pedido; compara estritamente.
			if p.ReservaID != nil && ex.ReservaID != nil && *p.ReservaID != *ex.ReservaID {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "reserva_mudou_no_envio"}
				return nil
			}
			if p.Geracao != nil && ex.Geracao != nil && *p.Geracao != *ex.Geracao {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "geracao_mudou_no_envio"}
				return nil
			}
			if p.PaneID != nil && ex.PaneID != nil && *p.PaneID != *ex.PaneID {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "pane_mudou_no_envio"}
				return nil
			}
			// S2 R7: se a tentativa congelou sessao_id, exige mesma sessão na confirmação pré-envio!
			if ex.SessaoID != nil && *ex.SessaoID != "" {
				if p.SessaoID == nil || *p.SessaoID != *ex.SessaoID {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "sessao_mudou_no_envio"}
					return nil
				}
			}
			// O1 R6: PR e SHA congelados na tentativa são OBRIGATÓRIOS na confirmação pré-envio (omitir falha!).
			if ex.PRURL != nil && *ex.PRURL != "" {
				if p.PRURL == nil || *p.PRURL == "" {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "pr_obrigatoria_no_envio"}
					return nil
				}
				if *ex.PRURL != *p.PRURL {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "pr_mudou_no_envio"}
					return nil
				}
			} else if p.PRURL != nil {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "pr_mudou_no_envio"}
				return nil
			}
			if ex.SHA != nil && *ex.SHA != "" {
				if p.SHA == nil || *p.SHA == "" {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "sha_obrigatorio_no_envio"}
					return nil
				}
				if !shasIguais(*p.SHA, *ex.SHA) {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "sha_mudou_no_envio"}
					return nil
				}
			} else if p.SHA != nil {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "sha_mudou_no_envio"}
				return nil
			}
			papelCheck := ex.Papel
			if papelCheck == nil {
				papelCheck = papelDespacho
			}
			if p.Papel != nil && papelCheck != nil && *p.Papel != *papelCheck {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: fmt.Sprintf("papel_mudou_no_envio:%s!=%s", *p.Papel, *papelCheck)}
				return nil
			}
			if papelCheck != nil && papelDespacho != nil && *papelCheck != *papelDespacho {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: fmt.Sprintf("papel_divergente_despacho:%s!=%s", *papelCheck, *papelDespacho)}
				return nil
			}
			// Sempre revalida contra os vínculos congelados da tentativa (ex.ReservaID, ex.Geracao, ex.PaneID).
			_, _, _, imp, err := s.validarReservaAgenteTx(ctx, tx, alvo, agora, paneUS, ex.ReservaID, ex.Geracao, ex.PaneID, papelCheck, ex.SHA, ex.Rodada)
			if err != nil {
				return err
			}
			if imp != "" {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: imp}
				return nil
			}
			// O1 R12: mesma regra de despacho vigente e titular da criação, agora na confirmação pré-envio.
			var despEf *int64
			if ex.ReservaID != nil {
				dv, impD, errD := s.conferirDespachoVigenteTx(ctx, tx, alvo.Projeto, alvo.Ref, *ex.ReservaID, p.DespachoID, ex.Rodada, coordAutor, agora)
				if errD != nil {
					return errD
				}
				if impD == "coordenador_divergente" {
					return erroTitularDivergente(*ex.ReservaID, dv.Dono, coordAutor)
				}
				if impD != "" {
					out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: impD}
					return nil
				}
				if dv.ID > 0 {
					id := dv.ID
					despEf = &id
				}
			} else if p.DespachoID != nil {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "despacho_sem_reserva_vigente"}
				return nil
			}
			// O7 R10/R12: veto humano vinculado ao despacho vigente impede a confirmação mesmo após reinício.
			paneVet := ""
			if ex.PaneID != nil {
				paneVet = *ex.PaneID
			} else if p.PaneID != nil {
				paneVet = *p.PaneID
			}
			if vetado, errV := s.despachoVetadoPorIntervencao(ctx, tx, alvo.Projeto, alvo.Ref, ex.Ciclo, ex.Rodada, despEf, paneVet); errV != nil {
				return errV
			} else if vetado {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "retomada_vetada_por_decisao_humana"}
				return nil
			}
			if p.DryRun {
				out = ResultadoRetomada{Autorizada: true, Acao: "confirmado_pre_envio", BloqueiaApenasUS: true, Retomada: &ex}
				return nil
			}
			// Transição exclusiva autorizada -> em_envio com token criptográfico de titularidade (O7 R6).
			tokEnvio, err := gerarTokenEnvio()
			if err != nil {
				return err
			}
			resUpd, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
				SET status = ?, token_envio = ?, atualizada_em = ?
				WHERE id = ? AND status = ? AND concluida_em IS NULL`,
				StatusRetomadaEmEnvio, tokEnvio, agora, ex.ID, StatusRetomadaAutorizada)
			if err != nil {
				return err
			}
			aff, _ := resUpd.RowsAffected()
			if aff != 1 {
				out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "autorizacao_invalida_no_envio"}
				return nil
			}
			emEnvio, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave)
			if err != nil {
				return err
			}
			if err := s.registrar(ctx, tx, evento{
				coordenador: coordAutor, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
				tipo: "us.retomada_em_envio", detalhe: detalheRetomada(emEnvio),
			}); err != nil {
				return err
			}
			// Token de titularidade devolvido EXCLUSIVAMENTE na resposta desta transição (nunca gravado no diário nem listado!).
			emEnvio.TokenEnvio = &tokEnvio
			out = ResultadoRetomada{Autorizada: true, Acao: "confirmado_pre_envio", BloqueiaApenasUS: true, Retomada: &emEnvio}
			return nil
		}

		// Helper para gravar impedimento sem violar FK (O4) e sem travar outras US.
		// O11 R10: em DryRun OU SomenteReconciliar, NUNCA grava nova tentativa impedida!
		registrarImpedimento := func(motivoImp string, resIDFK *int64) error {
			if p.DryRun || p.SomenteReconciliar {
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
				(projeto, ref, onda_id, ciclo, rodada, papel, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sessao_id, pr_url, sha, versao_entrega, coordenador, max_tentativas, status, impedimento, fim_testes_em, criada_em, atualizada_em, concluida_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, papelDespacho, tent, p.Chave, p.Modo, p.Motivo,
				resIDFK, p.Geracao, p.PaneID, p.SessaoID, p.PRURL, p.SHA, p.VersaoEntrega, coordAutor, p.MaxTentativas,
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

		// 1. O8 + O10 R10: Relatório válido é avaliado ANTES do retorno por chave conhecida!
		// Assim, repetir a mesma chave (ex.: fixa-rel) com versão inferior (v1 após v3),
		// versão superior (v1 -> v3) ou outra PR (orq#76 -> skills#76) SEMPRE passa pela
		// validação de versão vigente e identidade de entrega!
		if p.RelatorioValido {
			prEnt := ""
			if p.PRURL != nil {
				prEnt = *p.PRURL
			}
			shaEnt := ""
			if p.SHA != nil {
				shaEnt = *p.SHA
			}
			var maxVerPersistida int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(versao), 0) FROM entrega_rodada
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND LOWER(pr_url) = LOWER(?)`,
				alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada, prEnt).Scan(&maxVerPersistida); err != nil {
				return err
			}
			verEnt := 1
			if p.VersaoEntrega != nil {
				verEnt = *p.VersaoEntrega
			} else if maxVerPersistida > 1 {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "entrega_incompativel",
					Impedimento:      "versao_entrega_inferior_a_vigente",
					BloqueiaApenasUS: true,
				}
				return nil
			}
			if maxVerPersistida > 0 && verEnt < maxVerPersistida {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "entrega_incompativel",
					Impedimento:      "versao_entrega_inferior_a_vigente",
					BloqueiaApenasUS: true,
				}
				return nil
			}
			if p.DryRun {
				out = ResultadoRetomada{Autorizada: false, Acao: "relatorio_ja_disponivel", BloqueiaApenasUS: true}
				return nil
			}

			rowAtiva := tx.QueryRowContext(ctx, `SELECT `+colsRetomada+` FROM retomada_tentativa
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
				  AND status IN ('autorizada', 'em_envio', 'enviada', 'incerta') AND concluida_em IS NULL
				ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada)
			if ativa, errAt := scanRetomada(rowAtiva.Scan); errAt == nil {
				if !entregaCorrespondeTentativa(ativa, p) {
					outraPR := ativa.PRURL != nil && *ativa.PRURL != "" && p.PRURL != nil && *p.PRURL != "" && *ativa.PRURL != *p.PRURL
					if outraPR {
						if _, err := tx.ExecContext(ctx, `INSERT INTO entrega_rodada
							(projeto, ref, onda_id, ciclo, rodada, pr_url, sha, versao, coordenador, registrada_em)
							VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
							ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, sha, versao) DO NOTHING`,
							alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, prEnt, shaEnt, verEnt, coordAutor, agora); err != nil {
							return err
						}
						out = ResultadoRetomada{
							Autorizada:       false,
							Acao:             "relatorio_ja_disponivel",
							BloqueiaApenasUS: true,
						}
						return nil
					}
					out = ResultadoRetomada{
						Autorizada:       false,
						Acao:             "entrega_incompativel",
						Impedimento:      "entrega_incompativel_com_tentativa",
						BloqueiaApenasUS: true,
						Retomada:         &ativa,
					}
					return nil
				}
				// O1 R9: mesma guarda transacional de titularidade na conclusão de tentativa ativa via relatório!
				if ativa.Coordenador != nil && *ativa.Coordenador != "" && coordAutor != *ativa.Coordenador {
					return &output.Error{
						Code:     "coordenador_divergente",
						Cause:    fmt.Sprintf("retomada %q pertence ao coordenador %q e não pode ser encerrada por entrega de %q", ativa.Chave, *ativa.Coordenador, coordAutor),
						Recovery: "somente o coordenador titular da tentativa ativa pode encerrá-la",
						Exit:     output.ExitConflict,
					}
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO entrega_rodada
					(projeto, ref, onda_id, ciclo, rodada, pr_url, sha, versao, coordenador, registrada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, sha, versao) DO NOTHING`,
					alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, prEnt, shaEnt, verEnt, coordAutor, agora); err != nil {
					return err
				}
				switch ativa.Status {
				case StatusRetomadaAutorizada:
					if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
						SET status = ?, atualizada_em = ?, concluida_em = ?
						WHERE id = ?`, StatusRetomadaEvitadaRelatorio, agora, agora, ativa.ID); err != nil {
						return err
					}
				case StatusRetomadaEnviada:
					if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
						SET status = ?, atualizada_em = ?, concluida_em = ?
						WHERE id = ?`, StatusRetomadaConcluida, agora, agora, ativa.ID); err != nil {
						return err
					}
				case StatusRetomadaEmEnvio, StatusRetomadaIncerta:
					impNota := "relatorio_chegou_sem_confirmacao_envio"
					if ativa.Impedimento != nil && *ativa.Impedimento != "" {
						impNota = *ativa.Impedimento + ";" + impNota
					}
					if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
						SET status = ?, impedimento = ?, atualizada_em = ?, concluida_em = ?
						WHERE id = ?`, StatusRetomadaIncerta, impNota, agora, agora, ativa.ID); err != nil {
						return err
					}
				}
				reconciliada, _, err := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, ativa.Chave)
				if err != nil {
					return err
				}
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "relatorio_ja_disponivel",
					BloqueiaApenasUS: true,
					Retomada:         &reconciliada,
				}
				return nil
			} else if errAt != sql.ErrNoRows {
				return errAt
			}
			// Somente persiste entrega_rodada após todas as validações de versão vigente!
			if _, err := tx.ExecContext(ctx, `INSERT INTO entrega_rodada
				(projeto, ref, onda_id, ciclo, rodada, pr_url, sha, versao, coordenador, registrada_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, sha, versao) DO NOTHING`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, prEnt, shaEnt, verEnt, coordAutor, agora); err != nil {
				return err
			}
			// Idempotência: se a chave já existe OU já existe tentativa encerrada nesta rodada, não duplica evitada_relatorio!
			if exCh, okCh, errCh := lerRetomadaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, p.Chave); errCh != nil {
				return errCh
			} else if okCh {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "relatorio_ja_disponivel",
					JaExiste:         true,
					BloqueiaApenasUS: true,
					Retomada:         &exCh,
				}
				return nil
			}
			rowPrev := tx.QueryRowContext(ctx, `SELECT `+colsRetomada+` FROM retomada_tentativa
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
				  AND status IN ('evitada_relatorio', 'incerta', 'concluida', 'enviada', 'em_envio')
				ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada)
			if jaPrev, errPrev := scanRetomada(rowPrev.Scan); errPrev == nil {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "relatorio_ja_disponivel",
					JaExiste:         true,
					BloqueiaApenasUS: true,
					Retomada:         &jaPrev,
				}
				return nil
			} else if errPrev != sql.ErrNoRows {
				return errPrev
			}
			tent := 1
			_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(tentativa), 0) + 1 FROM retomada_tentativa WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`,
				alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada).Scan(&tent)
			if _, err := tx.ExecContext(ctx, `INSERT INTO retomada_tentativa
				(projeto, ref, onda_id, ciclo, rodada, papel, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sessao_id, pr_url, sha, versao_entrega, coordenador, max_tentativas, status, fim_testes_em, criada_em, atualizada_em, concluida_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, papelDespacho, tent, p.Chave, p.Modo, p.Motivo,
				p.Geracao, p.PaneID, p.SessaoID, p.PRURL, p.SHA, p.VersaoEntrega, coordAutor, p.MaxTentativas,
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

		// Idempotência pela mesma chave (para pedidos de retomada não-relatório).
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

		// 2. Trabalho ativo (working ou processo em background): acompanhar sem reenviar prompt.
		if p.StatusPane == "working" || p.BackgroundAtivo {
			out = ResultadoRetomada{Autorizada: false, Acao: "aguardar_trabalho", BloqueiaApenasUS: true}
			return nil
		}

		// 3. Espera por decisão humana: pendência aberta sem resposta OU decisão de classe aberta (O2).
		var pendAberta int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia WHERE projeto = ? AND ref = ? AND aberta = TRUE AND respondida_em IS NULL`,
			alvo.Projeto, alvo.Ref).Scan(&pendAberta); err != nil {
			return err
		}
		if pendAberta > 0 {
			out = ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "pendencia_aberta"}
			return nil
		}
		var decAberta int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta'`,
			alvo.Projeto, alvo.Ref, cicloAtual).Scan(&decAberta); err != nil {
			return err
		}
		if decAberta > 0 {
			out = ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "decisao_classe_aberta"}
			return nil
		}
		// O7 R12: o veto humano é conferido logo após a validação do despacho vigente (passo 4), contra o
		// ID resolvido pela Central — mesmo após reinício, transporte restaurado, decisão omitida ou nova chave.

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
		if p.Papel != nil && papelDespacho != nil && *p.Papel != *papelDespacho {
			return registrarImpedimento(fmt.Sprintf("papel_divergente_despacho:%s!=%s", *p.Papel, *papelDespacho), nil)
		}
		// O1: mesmo quando --papel é omitido, deriva o papel obrigatório do despacho da US
		// para validar contra a classe da reserva ativa (executor vs revisor).
		papelEfetivo := p.Papel
		if papelEfetivo == nil {
			papelEfetivo = papelDespacho
		}
		if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
			return registrarImpedimento("divergencia_despacho", nil)
		}

		resIDValido, resGeracaoValida, resPaneValido, impRes, err := s.validarReservaAgenteTx(
			ctx, tx, alvo, agora, paneUS, p.ReservaID, p.Geracao, p.PaneID, papelEfetivo, p.SHA, p.Rodada,
		)
		if err != nil {
			return err
		}
		if impRes != "" {
			return registrarImpedimento(impRes, resIDValido)
		}
		// O1 + O12 R12: regra comum de despacho vigente e titular (mesma da confirmação e da intervenção P3).
		var despEf *int64
		if resIDValido != nil {
			dv, impD, errD := s.conferirDespachoVigenteTx(ctx, tx, alvo.Projeto, alvo.Ref, *resIDValido, p.DespachoID, p.Rodada, coordAutor, agora)
			if errD != nil {
				return errD
			}
			if impD == "coordenador_divergente" {
				// Quem não é titular não grava nada na US de outro coordenador.
				return erroTitularDivergente(*resIDValido, dv.Dono, coordAutor)
			}
			if impD != "" {
				return registrarImpedimento(impD, resIDValido)
			}
			if dv.ID > 0 {
				id := dv.ID
				despEf = &id
			}
		} else if p.DespachoID != nil {
			return registrarImpedimento("despacho_sem_reserva_vigente", nil)
		}
		paneVet := ""
		if p.PaneID != nil {
			paneVet = *p.PaneID
		} else if resPaneValido != nil {
			paneVet = *resPaneValido
		} else if paneUS != nil {
			paneVet = *paneUS
		}
		if vetado, errV := s.despachoVetadoPorIntervencao(ctx, tx, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada, despEf, paneVet); errV != nil {
			return errV
		} else if vetado {
			out = ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "retomada_vetada_por_decisao_humana"}
			return nil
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

		// 6. Exclusividade contra dois coordenadores, reinício, queda após autorização (O7) e envio incerto/em_envio (S3).
		rowAtiva := tx.QueryRowContext(ctx, `SELECT `+colsRetomada+` FROM retomada_tentativa
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
			  AND status IN ('autorizada', 'em_envio', 'enviada', 'incerta') AND concluida_em IS NULL
			ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada)
		if ativa, errAt := scanRetomada(rowAtiva.Scan); errAt == nil {
			if ativa.Status == StatusRetomadaEmEnvio || ativa.Status == StatusRetomadaIncerta {
				// O7 R5 (Opção 1A): após transição exclusiva para em_envio ou status incerta,
				// transmissão é possível! Texto livre em --prova-nao-envio ("done", "agente done")
				// NUNCA basta para liberar a trava! Somente decisão humana AFIRMATIVA específica
				// (--decisao-humana) pode reconciliar e encerrar a trava!
				if p.ProvaNaoEnvio != nil {
					out = ResultadoRetomada{
						Autorizada:       false,
						Acao:             "reconciliacao_pendente",
						Duplicada:        true,
						BloqueiaApenasUS: true,
						Impedimento:      "prova_nao_envio_insuficiente",
						Retomada:         &ativa,
					}
					return nil
				}
				reconciliadaPorDecisao := false
				if p.ReconciliarAnterior && p.DecisaoHumana != nil {
					// O1 R9: mesma guarda transacional de titularidade na reconciliação de incerta/em_envio por decisão!
					if ativa.Coordenador != nil && *ativa.Coordenador != "" && coordAutor != *ativa.Coordenador {
						return &output.Error{
							Code:     "coordenador_divergente",
							Cause:    fmt.Sprintf("retomada %q pertence ao coordenador %q e não pode ser reconciliada por %q", ativa.Chave, *ativa.Coordenador, coordAutor),
							Recovery: "somente o coordenador titular da tentativa pode reconciliá-la",
							Exit:     output.ExitConflict,
						}
					}
					pRef, errP := refs.ParsePend(*p.DecisaoHumana)
					if errP != nil {
						return uso(fmt.Sprintf("--decisao-humana %q inválida: %v", *p.DecisaoHumana, errP), "use <projeto>/<ref>#P<n>")
					}
					if (pRef.US.Projeto != "" && pRef.US.Projeto != alvo.Projeto) || pRef.US.Ref != alvo.Ref {
						return uso(fmt.Sprintf("pendência %q não pertence à US %s", *p.DecisaoHumana, alvo.Chave()), "informe uma pendência desta US")
					}
					var pTipo, pTexto string
					var pAberta bool
					var pDetalhe, pSlug, pResp, pRespEm, pOpcoes sql.NullString
					var pRespOpcao sql.NullInt64
					errQ := tx.QueryRowContext(ctx, `SELECT tipo, texto, detalhe, slug, aberta, resposta, resposta_opcao, opcoes, respondida_em FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`,
						alvo.Projeto, alvo.Ref, pRef.Numero).Scan(&pTipo, &pTexto, &pDetalhe, &pSlug, &pAberta, &pResp, &pRespOpcao, &pOpcoes, &pRespEm)
					if errQ == sql.ErrNoRows {
						return naoEncontrado(fmt.Sprintf("pendência %s não encontrada na US %s", *p.DecisaoHumana, alvo.Chave()), "")
					}
					if errQ != nil {
						return errQ
					}
					// O7 R6: consumo único por pendência de reconciliação (nunca reutiliza a mesma P1 para outra tentativa!).
					var chUsada string
					errJa := tx.QueryRowContext(ctx, `SELECT chave FROM retomada_tentativa
						WHERE projeto = ? AND ref = ? AND pendencia_reconciliacao_numero = ? AND id <> ? LIMIT 1`,
						alvo.Projeto, alvo.Ref, pRef.Numero, ativa.ID).Scan(&chUsada)
					if errJa == nil {
						return &output.Error{
							Code:     "decisao_ja_consumida",
							Cause:    fmt.Sprintf("pendência %s já foi consumida na reconciliação da tentativa %q", *p.DecisaoHumana, chUsada),
							Recovery: "abra e responda uma nova pendência de decisão específica para esta tentativa",
							Exit:     output.ExitConflict,
						}
					} else if errJa != sql.ErrNoRows {
						return errJa
					}
					temResp := pTipo == "decisao" && (pRespEm.Valid && strings.TrimSpace(pRespEm.String) != "" || (!pAberta && (pRespOpcao.Valid || (pResp.Valid && strings.TrimSpace(pResp.String) != ""))))
					if !temResp {
						return &output.Error{
							Code:     CodigoDecisaoSemResposta,
							Cause:    fmt.Sprintf("pendência %s não é uma decisão humana respondida para liberar tentativa %s", *p.DecisaoHumana, ativa.Chave),
							Recovery: "aguarde resposta humana afirmativa na pendência de decisão antes de reconciliar envio incerto",
							Exit:     output.ExitConflict,
						}
					}
					// O7 R7/R8: a pendência DEVE ser sobre retomada/reenvio E referenciar explicitamente a chave da tentativa!
					corpusPend := pTexto + "\n" + pDetalhe.String + "\n" + pSlug.String
					if !contemIdentificadorExato(corpusPend, ativa.Chave) || !perguntaEhDeReenvio(corpusPend) {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s não é uma decisão específica de retomada/reenvio para a tentativa %q", *p.DecisaoHumana, ativa.Chave),
							Recovery: "abra a pendência perguntando sobre reenvio/retomada e citando a chave da tentativa (" + ativa.Chave + ")",
							Exit:     output.ExitConflict,
						}
					}
					// O7 R8: exige ação afirmativa inequívoca (sem inferência por trechos soltos; bloqueia negativa, dúvida, pergunta).
					if !respostaHumanaAutorizaReenvio(pResp, pRespOpcao, pOpcoes) {
						return &output.Error{
							Code:     "decisao_humana_negativa",
							Cause:    fmt.Sprintf("resposta humana na pendência %s não autoriza reenvio da tentativa %s", *p.DecisaoHumana, ativa.Chave),
							Recovery: "respeite a decisão humana negativa ou inconclusiva e não reenvie o prompt",
							Exit:     output.ExitConflict,
						}
					}
					if !p.DryRun {
						impNota := fmt.Sprintf("reconciliada_por_decisao:%s/%d#P%d", alvo.Projeto, alvo.Ref, pRef.Numero)
						if ativa.Impedimento != nil && *ativa.Impedimento != "" {
							impNota = *ativa.Impedimento + ";" + impNota
						}
						if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
							SET status = ?, impedimento = ?, pendencia_reconciliacao_numero = ?, atualizada_em = ?, concluida_em = ?
							WHERE id = ?`, StatusRetomadaIncerta, impNota, pRef.Numero, agora, agora, ativa.ID); err != nil {
							return err
						}
					}
					reconciliadaPorDecisao = true
				}
				if !reconciliadaPorDecisao {
					impMot := "envio_incerto_pendente"
					if ativa.Status == StatusRetomadaEmEnvio {
						impMot = "envio_possivel_sem_confirmacao"
					}
					out = ResultadoRetomada{
						Autorizada:       false,
						Acao:             "reconciliacao_pendente",
						Duplicada:        true,
						BloqueiaApenasUS: true,
						Impedimento:      impMot,
						Retomada:         &ativa,
					}
					return nil
				}
			} else if p.ReconciliarAnterior && (p.StatusPane == "done" || p.StatusPane == "idle") && !p.BackgroundAtivo {
				// O1 R8: aplica a MESMA regra de titularidade na reconciliação!
				// Somente o coordenador titular da tentativa ativa pode reconciliá-la ou concluí-la.
				if ativa.Coordenador != nil && *ativa.Coordenador != "" && coordAutor != *ativa.Coordenador {
					out = ResultadoRetomada{
						Autorizada:       false,
						Acao:             "impedimento",
						Duplicada:        true,
						BloqueiaApenasUS: true,
						Impedimento:      "coordenador_divergente",
						Retomada:         &ativa,
					}
					return nil
				}
				// O7: reconciliação explícita pelo titular com evidência positiva de ociosidade (done/idle, sem background):
				// - se 'enviada' -> encerra como 'concluida';
				// - se 'autorizada' (nunca entrou em 'em_envio', logo comprovadamente sem transmissão!) ->
				//   encerra como 'impedida' ('autorizada_interrompida_antes_envio') para liberar recuperação.
				if !p.DryRun {
					if ativa.Status == StatusRetomadaEnviada {
						if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
							SET status = ?, atualizada_em = ?, concluida_em = ?
							WHERE id = ?`, StatusRetomadaConcluida, agora, agora, ativa.ID); err != nil {
							return err
						}
					} else if ativa.Status == StatusRetomadaAutorizada {
						if _, err := tx.ExecContext(ctx, `UPDATE retomada_tentativa
							SET status = ?, impedimento = ?, atualizada_em = ?, concluida_em = ?
							WHERE id = ?`, StatusRetomadaImpedida, "autorizada_interrompida_antes_envio", agora, agora, ativa.ID); err != nil {
							return err
						}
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
		var usadas int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM retomada_tentativa
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
			  AND status IN ('autorizada', 'em_envio', 'enviada', 'incerta', 'concluida')`,
			alvo.Projeto, alvo.Ref, cicloAtual, p.Rodada).Scan(&usadas); err != nil {
			return err
		}
		if usadas >= p.MaxTentativas {
			if p.SomenteReconciliar {
				out = ResultadoRetomada{
					Autorizada:       false,
					Acao:             "impedimento",
					Impedimento:      fmt.Sprintf("limite_tentativas_atingido:%d/%d", usadas, p.MaxTentativas),
					BloqueiaApenasUS: true,
				}
				return nil
			}
			return registrarImpedimento(fmt.Sprintf("limite_tentativas_atingido:%d/%d", usadas, p.MaxTentativas), resIDValido)
		}

		// DryRun: não persiste nada (S4).
		if p.DryRun {
			out = ResultadoRetomada{Autorizada: true, Acao: "dry_run", BloqueiaApenasUS: true}
			return nil
		}

		// S9 R9: reconciliação persistida separadamente do envio (sem abrir nova tentativa nem gastar orçamento)!
		if p.SomenteReconciliar {
			out = ResultadoRetomada{Autorizada: false, Acao: "reconciliada_sem_novo_envio", BloqueiaApenasUS: true}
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
			(projeto, ref, onda_id, ciclo, rodada, papel, tentativa, chave, modo, motivo, reserva_id, geracao, pane_id, sessao_id, pr_url, sha, versao_entrega, coordenador, max_tentativas, status, fim_testes_em, criada_em, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, p.Rodada, papelEfetivo, tent, p.Chave, p.Modo, p.Motivo,
			resIDValido, gerFinal, paneFinal, p.SessaoID, p.PRURL, p.SHA, p.VersaoEntrega, coordAutor, p.MaxTentativas,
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
	if somenteLeitura {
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
		// O1 R7: titularidade centralizada em TODAS as transições (autorizada, em_envio, enviada, incerta)!
		// Outro coordenador NUNCA pode cancelar ou alterar a tentativa de outro titular!
		coordAutor := autor(coord, alvo)
		if ex.Coordenador != nil && *ex.Coordenador != "" && coordAutor != *ex.Coordenador {
			return &output.Error{
				Code:     "coordenador_divergente",
				Cause:    fmt.Sprintf("retomada %q pertence ao coordenador %q e não pode ser alterada por %q", u.Chave, *ex.Coordenador, coordAutor),
				Recovery: "somente o coordenador titular da tentativa pode atualizá-la",
				Exit:     output.ExitConflict,
			}
		}
		// O7: tentativa já encerrada (concluida_em preenchido ou status terminal) não pode ser
		// reaberta por uma atualização tardia.
		if ex.ConcluidaEm != nil || ex.Status == StatusRetomadaImpedida || ex.Status == StatusRetomadaConcluida ||
			ex.Status == StatusRetomadaCancelada || ex.Status == StatusRetomadaEvitadaRelatorio {
			return &output.Error{
				Code:     "retomada_ja_encerrada",
				Cause:    fmt.Sprintf("retomada %q já está encerrada com status %q e não pode transitar para %q", u.Chave, ex.Status, u.Status),
				Recovery: "consulte o estado atual com `orq us retomada listar`",
				Exit:     output.ExitConflict,
			}
		}
		// O7 R8: matriz explícita para 'autorizada' — JAMAIS salta direto para 'enviada', 'incerta' ou 'concluida'!
		// Para chegar a 'enviada', a tentativa precisa obrigatoriamente passar por ConfirmarPreEnvio -> 'em_envio'.
		if ex.Status == StatusRetomadaAutorizada {
			permitidaAut := u.Status == StatusRetomadaCancelada ||
				u.Status == StatusRetomadaImpedida ||
				u.Status == StatusRetomadaEvitadaRelatorio
			if !permitidaAut {
				return &output.Error{
					Code:     "transicao_invalida",
					Cause:    fmt.Sprintf("retomada %q em status \"autorizada\" não pode transitar diretamente para %q sem confirmação pré-envio", u.Chave, u.Status),
					Recovery: "confirme o pré-envio (--confirmar-pre-envio) para obter --token-envio antes de registrar envio",
					Exit:     output.ExitConflict,
				}
			}
		}
		// O7 R7: tentativa já enviada (transmissão confirmada) JAMAIS pode ser cancelada ou devolvida ao orçamento!
		// Somente conclusão ('concluida') é permitida a partir de 'enviada'.
		if ex.Status == StatusRetomadaEnviada && u.Status != StatusRetomadaConcluida {
			return &output.Error{
				Code:     "transicao_invalida",
				Cause:    fmt.Sprintf("retomada %q já foi enviada e não pode transitar para %q", u.Chave, u.Status),
				Recovery: "uma transmissão confirmada só pode ser concluída ('concluida'), nunca cancelada",
				Exit:     output.ExitConflict,
			}
		}
		// O7 R5: matriz estrita de transições permitidas para em_envio e incerta!
		// Tentativa com transmissão possível (em_envio/incerta) NUNCA pode ser cancelada arbitrariamente
		// para burlar a trava!
		if ex.Status == StatusRetomadaIncerta {
			return &output.Error{
				Code:     "transicao_invalida",
				Cause:    fmt.Sprintf("retomada %q em status \"incerta\" não pode transitar diretamente para %q", u.Chave, u.Status),
				Recovery: "aguarde a entrega correspondente da mesma PR/SHA ou reconcilie com decisão humana afirmativa (--decisao-humana)",
				Exit:     output.ExitConflict,
			}
		}
		if ex.Status == StatusRetomadaEmEnvio {
			// O7 R6: exige token_envio exclusivo do titular (gerado na transição autorizada -> em_envio)
			// e flags tipadas (RecusaPreEnvio / EntregaAntesEnvio), NUNCA prefixo textual livre!
			var tokBanco sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT token_envio FROM retomada_tentativa WHERE id = ?`, ex.ID).Scan(&tokBanco); err != nil {
				return err
			}
			if tokBanco.Valid && tokBanco.String != "" {
				if u.TokenEnvio == nil || *u.TokenEnvio != tokBanco.String {
					return &output.Error{
						Code:     "token_envio_invalido",
						Cause:    fmt.Sprintf("retomada %q em status \"em_envio\" só pode ser atualizada pelo titular com --token-envio válido", u.Chave),
						Recovery: "aguarde o desfecho do titular ou reconcilie após confirmação via decisão humana",
						Exit:     output.ExitConflict,
					}
				}
			}
			permitida := u.Status == StatusRetomadaEnviada ||
				u.Status == StatusRetomadaIncerta ||
				(u.Status == StatusRetomadaImpedida && u.RecusaPreEnvio) ||
				(u.Status == StatusRetomadaEvitadaRelatorio && u.EntregaAntesEnvio)
			if !permitida {
				return &output.Error{
					Code:     "transicao_invalida",
					Cause:    fmt.Sprintf("retomada %q em status \"em_envio\" não pode transitar para %q sem comprovação tipada do titular", u.Chave, u.Status),
					Recovery: "registre enviada, incerta, --recusa-pre-envio ou --entrega-antes-envio com --token-envio válido",
					Exit:     output.ExitConflict,
				}
			}
			// O10 R7/R9: aplica a MESMA regra de versão vigente (MAX em entrega_rodada E tentativa) em EntregaAntesEnvio!
			if u.Status == StatusRetomadaEvitadaRelatorio && u.EntregaAntesEnvio {
				prEnt := ""
				if ex.PRURL != nil {
					prEnt = *ex.PRURL
				}
				shaEnt := ""
				if ex.SHA != nil {
					shaEnt = *ex.SHA
				}
				var maxVerPersistida int
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(versao), 0) FROM entrega_rodada
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND LOWER(pr_url) = LOWER(?)`,
					alvo.Projeto, alvo.Ref, ex.Ciclo, ex.Rodada, prEnt).Scan(&maxVerPersistida); err != nil {
					return err
				}
				minVer := maxVerPersistida
				if ex.VersaoEntrega != nil && *ex.VersaoEntrega > minVer {
					minVer = *ex.VersaoEntrega
				}
				verEnt := 1
				if u.VersaoEntrega != nil && *u.VersaoEntrega > 0 {
					verEnt = *u.VersaoEntrega
				} else if minVer > 1 {
					return &output.Error{
						Code:     "versao_entrega_incompativel",
						Cause:    fmt.Sprintf("entrega sem versão explícita quando a versão vigente exigida é >= %d", minVer),
						Recovery: "informe --versao-entrega igual ou superior à versão vigente",
						Exit:     output.ExitConflict,
					}
				}
				if minVer > 0 && verEnt < minVer {
					return &output.Error{
						Code:     "versao_entrega_incompativel",
						Cause:    fmt.Sprintf("entrega de versão %d inferior à versão vigente exigida (>= %d) na tentativa %q", verEnt, minVer, u.Chave),
						Recovery: "aguarde uma entrega de versão igual ou superior à vigente",
						Exit:     output.ExitConflict,
					}
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO entrega_rodada
					(projeto, ref, onda_id, ciclo, rodada, pr_url, sha, versao, coordenador, registrada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, sha, versao) DO NOTHING`,
					alvo.Projeto, alvo.Ref, alvo.ondaID, ex.Ciclo, ex.Rodada, prEnt, shaEnt, verEnt, autor(coord, alvo), s.agora()); err != nil {
					return err
				}
			}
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
		q := `SELECT rt.id, rt.projeto, rt.ref, rt.onda_id, rt.ciclo, rt.rodada, rt.papel, rt.tentativa,
			rt.chave, rt.modo, rt.motivo, rt.reserva_id, rt.geracao, rt.pane_id, rt.sessao_id, rt.pr_url, rt.sha,
			rt.versao_entrega, rt.coordenador, rt.max_tentativas, rt.status, rt.impedimento, rt.fim_testes_em,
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

// NovaIntervencaoDespacho solicita à Central o registro direto (P3 Opção 1A) de uma pendência
// de intervenção humana a partir do identificador canônico do despacho (despacho_controle.id).
// A Central deriva US, ciclo, rodada, reserva e geração do próprio registro de despacho,
// conferindo titularidade e garantindo idempotência transacional sem arquivo intermediário.
type NovaIntervencaoDespacho struct {
	DespachoID      int64   `json:"despacho_id"`
	PaneObservado   *string `json:"pane_observado,omitempty"`
	SessaoObservada *string `json:"sessao_observada,omitempty"`
	Motivo          string  `json:"motivo,omitempty"`
	Chave           *string `json:"chave,omitempty"`
	Relatorio       *string `json:"relatorio,omitempty"`
	SHA             *string `json:"sha,omitempty"`
	USEsperada      *string `json:"us_esperada,omitempty"`
	RodadaEsperada  *int    `json:"rodada_esperada,omitempty"`
	ReservaEsperada *int64  `json:"reserva_esperada,omitempty"`
	// SomenteExistente (S8 R12) consulta e atualiza a sessão vigente de uma intervenção já registrada,
	// sem nunca criar uma nova (o script usa antes de esperar por pendência aberta).
	SomenteExistente bool `json:"somente_existente,omitempty"`
}

// ResultadoIntervencaoDespacho devolve o vínculo canônico da intervenção registrada na Central.
type ResultadoIntervencaoDespacho struct {
	DespachoID      int64  `json:"despacho_id"`
	ReservaID       int64  `json:"reserva_id"`
	Geracao         int64  `json:"geracao"`
	OndaID          int64  `json:"onda_id"`
	US              string `json:"us"`
	Ciclo           int    `json:"ciclo"`
	Rodada          int    `json:"rodada"`
	PaneID          string `json:"pane_id,omitempty"`
	SessaoObservada string `json:"sessao_observada,omitempty"`
	SessaoAbertura  string `json:"sessao_abertura,omitempty"`
	Coordenador     string `json:"coordenador"`
	PendenciaNumero int    `json:"pendencia_numero,omitempty"`
	PendenciaChave  string `json:"pendencia_chave,omitempty"`
	Estado          string `json:"estado"` // aberta | respondida | resolvida | inexistente (só com SomenteExistente)
	JaExiste        bool   `json:"ja_existe"`
	Vetada          bool   `json:"vetada"`
	AcaoEscolhida   string `json:"acao_escolhida,omitempty"`
	// Vigente diz se o despacho ainda é o vigente da US (reserva ativa, mesma geração, ciclo e rodada).
	Vigente bool `json:"vigente"`
	// ImpedimentoVigencia explica por que o despacho deixou de ser vigente.
	ImpedimentoVigencia string `json:"impedimento_vigencia,omitempty"`
	// SessaoAtualizada diz que esta chamada gravou a sessão vigente no vínculo e na pendência.
	SessaoAtualizada bool `json:"sessao_atualizada"`
}

func rotuloOuPadrao(v, padrao string) string {
	if strings.TrimSpace(v) == "" {
		return padrao
	}
	return strings.TrimSpace(v)
}

// detalheIntervencao monta o texto da pendência de intervenção. A sessão exibida é sempre a vigente
// registrada no vínculo; a da abertura aparece separada, como evidência histórica (S8 R12).
func detalheIntervencao(us string, dID, resvID, geracao int64, ciclo, rodada int, papel, pane, sessaoVigente, sessaoAbertura, motivo, relatorio, sha string) string {
	paneLabel := rotuloOuPadrao(pane, "desconhecido")
	sessaoLabel := rotuloOuPadrao(sessaoVigente, "ausente")
	historico := ""
	if a := strings.TrimSpace(sessaoAbertura); a != "" && a != strings.TrimSpace(sessaoVigente) {
		historico = fmt.Sprintf(" (na abertura da intervenção: %s)", a)
	}
	return fmt.Sprintf("## Contexto\nA US %s (despacho %d, reserva %d, geração %d, ciclo %d, rodada R%d, papel %s, pane %s, sessão observada vigente %s%s) teve o envio automático suspenso conforme P2 Opção 1 (%s).\n\n## Pergunta\nComo prosseguir com o despacho %d no pane %s?\n\n## Recomendação\nOpção 1. Validar manualmente a sessão vigente no pane %s antes de acionar o worker, preservando P1 Opção 1A e P2 Opção 1.\n\n## O que fica bloqueado\nApenas o envio automático do despacho %d na US %s. Demais US, detecção e reconciliação seguem normalmente.\n\n## Evidências\n- Despacho ID: %d (reserva %d, geração %d)\n- US: %s, ciclo: %d, rodada: R%d\n- Pane: %s, sessão observada vigente: %s%s\n- Motivo P2: %s\n- Relatório esperado: %s (SHA: %s)\n",
		us, dID, resvID, geracao, ciclo, rodada, papel, paneLabel, sessaoLabel, historico, motivo,
		dID, paneLabel, paneLabel, dID, us,
		dID, resvID, geracao, us, ciclo, rodada, paneLabel, sessaoLabel, historico, motivo,
		rotuloOuPadrao(relatorio, "não informado"), rotuloOuPadrao(sha, "não informado"))
}

// opcoesIntervencao são as opções da intervenção P3, com títulos e ações do catálogo controlado.
func opcoesIntervencao(pane string) []Opcao {
	return []Opcao{
		{
			ID:          1,
			Titulo:      "Confirmar sessão e retomar manualmente",
			Descricao:   fmt.Sprintf("Validar a sessão vigente no pane %s e acionar o worker manualmente.", rotuloOuPadrao(pane, "desconhecido")),
			Recomendada: true,
			Acao:        AcaoRetomarManual,
		},
		{
			ID:        2,
			Titulo:    "Não retomar e encerrar a rodada",
			Descricao: "Manter a retomada suspensa e vetar novos envios automáticos nesta rodada.",
			Acao:      AcaoEncerrarRodada,
		},
	}
}

// RegistrarIntervencaoDespacho implementa TG-145#P3 Opção 1A: cria ou retorna de forma
// transacional e idempotente a intervenção humana vinculada ao despacho_controle.id.
//
// R12: a criação de um vínculo novo exige o despacho vigente (O12, mesma regra da criação e da
// confirmação da tentativa); a consulta de um vínculo existente continua possível depois de
// encerrado. Enquanto a pendência está aberta e o despacho é vigente, a sessão observada mais
// recente é gravada no vínculo E no texto da pendência, com evento no diário (S8).
func (s *Store) RegistrarIntervencaoDespacho(ctx context.Context, coord *Coordenador, p NovaIntervencaoDespacho) (ResultadoIntervencaoDespacho, error) {
	if s.ultima < 26 {
		return ResultadoIntervencaoDespacho{}, &output.Error{
			Code:     "schema_desatualizado",
			Cause:    "o banco ainda não tem a tabela de intervenção por despacho (schema 26)",
			Recovery: "atualize o orq servidor antes de registrar intervenções por despacho",
			Exit:     output.ExitConflict,
		}
	}
	if p.DespachoID <= 0 {
		return ResultadoIntervencaoDespacho{}, uso("--despacho obrigatório e precisa ser positivo", "informe o ID do despacho registrado em despacho_controle (não o ID da reserva)")
	}
	motivo := strings.TrimSpace(p.Motivo)
	if motivo == "" {
		motivo = "transporte_sem_garantia_sessao"
	}
	if len(motivo) > 200 || temControle(motivo) || !utf8.ValidString(motivo) {
		return ResultadoIntervencaoDespacho{}, uso("--motivo inválido (até 200 bytes, sem caractere de controle)", "")
	}
	var err error
	if p.SessaoObservada, err = normalizarTextoCurto("--sessao", p.SessaoObservada, 128); err != nil {
		return ResultadoIntervencaoDespacho{}, err
	}
	if p.PaneObservado, err = normalizarTextoCurto("--pane", p.PaneObservado, 128); err != nil {
		return ResultadoIntervencaoDespacho{}, err
	}
	if p.Relatorio, err = normalizarTextoCurto("--relatorio", p.Relatorio, 400); err != nil {
		return ResultadoIntervencaoDespacho{}, err
	}

	var out ResultadoIntervencaoDespacho
	err = s.escrever(ctx, func(tx *tx) error {
		var dID, resvID, geracao, ondaID int64
		var projeto, papel string
		var ref, ciclo, rodada int
		var dSHA, dPane sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT id, reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada, sha, pane_observado
			FROM despacho_controle WHERE id = ?`, p.DespachoID).
			Scan(&dID, &resvID, &geracao, &ondaID, &projeto, &ref, &ciclo, &papel, &rodada, &dSHA, &dPane)
		if semLinha(err) {
			return &output.Error{
				Code:     "despacho_nao_encontrado",
				Cause:    fmt.Sprintf("despacho %d não existe em despacho_controle", p.DespachoID),
				Recovery: "informe o ID retornado por orq despacho registrar (não confunda com --reserva)",
				Exit:     output.ExitNotFound,
			}
		}
		if err != nil {
			return err
		}

		// Confere titularidade pela reserva vinculada ao despacho.
		var resvCoord sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT dono FROM reserva WHERE id = ?`, resvID).Scan(&resvCoord); err != nil {
			return err
		}
		usAlvoRef := refs.US{Projeto: projeto, Ref: ref}
		alvo, err := operarUS(ctx, tx, usAlvoRef, coord)
		if err != nil {
			return err
		}
		coordChamador := autor(coord, alvo)
		if resvCoord.Valid && resvCoord.String != "" && coordChamador != "" && resvCoord.String != coordChamador {
			return &output.Error{
				Code:     "coordenador_divergente",
				Cause:    fmt.Sprintf("despacho %d (reserva %d) pertence ao coordenador %q e não pode receber intervenção de %q", dID, resvID, resvCoord.String, coordChamador),
				Recovery: "execute a intervenção com o coordenador titular da reserva/despacho",
				Exit:     output.ExitConflict,
			}
		}
		titular := coordChamador
		if resvCoord.Valid && resvCoord.String != "" {
			titular = resvCoord.String
		}

		// Conferência cruzada opcional de parâmetros informados pelo chamador (nunca substituem o despacho).
		if p.USEsperada != nil && strings.TrimSpace(*p.USEsperada) != "" {
			uEsp, errU := refs.ParseUS(*p.USEsperada)
			if errU != nil || (uEsp.Projeto != "" && uEsp.Projeto != projeto) || uEsp.Ref != ref {
				return &output.Error{
					Code:     "despacho_us_divergente",
					Cause:    fmt.Sprintf("despacho %d pertence à US %s e não a %q", dID, usAlvoRef.Chave(), *p.USEsperada),
					Recovery: "use o ID do despacho correspondente à US alvo",
					Exit:     output.ExitConflict,
				}
			}
		}
		if p.RodadaEsperada != nil && *p.RodadaEsperada > 0 && *p.RodadaEsperada != rodada {
			return &output.Error{
				Code:     "despacho_rodada_divergente",
				Cause:    fmt.Sprintf("despacho %d pertence à rodada %d e não à rodada %d", dID, rodada, *p.RodadaEsperada),
				Recovery: "use o ID do despacho da rodada vigente",
				Exit:     output.ExitConflict,
			}
		}
		if p.ReservaEsperada != nil && *p.ReservaEsperada > 0 && *p.ReservaEsperada != resvID {
			return &output.Error{
				Code:     "despacho_reserva_divergente",
				Cause:    fmt.Sprintf("despacho %d está vinculado à reserva %d e não à reserva %d", dID, resvID, *p.ReservaEsperada),
				Recovery: "confira o par --despacho e --reserva do mesmo despacho",
				Exit:     output.ExitConflict,
			}
		}

		// Se a chave da tentativa foi informada e já existe tentativa registrada, confere pertencimento.
		if p.Chave != nil && strings.TrimSpace(*p.Chave) != "" {
			ch := strings.TrimSpace(*p.Chave)
			var tCiclo, tRodada int
			var tCoord sql.NullString
			errT := tx.QueryRowContext(ctx, `SELECT ciclo, rodada, coordenador FROM retomada_tentativa
				WHERE projeto = ? AND ref = ? AND chave = ?`, projeto, ref, ch).Scan(&tCiclo, &tRodada, &tCoord)
			if errT == nil {
				if tCiclo != ciclo || tRodada != rodada {
					return &output.Error{
						Code:     "tentativa_despacho_divergente",
						Cause:    fmt.Sprintf("tentativa %q pertence ao ciclo %d/rodada %d, divergente do despacho %d (ciclo %d/rodada %d)", ch, tCiclo, tRodada, dID, ciclo, rodada),
						Recovery: "informe a chave correspondente ao despacho ou omita --chave",
						Exit:     output.ExitConflict,
					}
				}
				if tCoord.Valid && tCoord.String != "" && titular != "" && tCoord.String != titular {
					return &output.Error{
						Code:     "coordenador_divergente",
						Cause:    fmt.Sprintf("tentativa %q pertence ao coordenador %q e não a %q", ch, tCoord.String, titular),
						Recovery: "use o coordenador titular da tentativa",
						Exit:     output.ExitConflict,
					}
				}
			} else if !semLinha(errT) {
				return errT
			}
		}

		agora := s.agora()
		// O12 R12: vigência pela regra comum (reserva ativa, mesma geração, ciclo e rodada da US).
		_, impVig, err := s.conferirDespachoVigenteTx(ctx, tx, projeto, ref, resvID, &dID, 0, titular, agora)
		if err != nil {
			return err
		}
		vigente := impVig == ""

		paneEf := ""
		if dPane.Valid && strings.TrimSpace(dPane.String) != "" {
			paneEf = strings.TrimSpace(dPane.String)
		} else if p.PaneObservado != nil {
			paneEf = *p.PaneObservado
		}
		sessaoEf := ""
		if p.SessaoObservada != nil {
			sessaoEf = *p.SessaoObservada
		}
		relEf := ""
		if p.Relatorio != nil {
			relEf = *p.Relatorio
		}
		shaLabel := dSHA.String
		if p.SHA != nil && strings.TrimSpace(*p.SHA) != "" {
			shaLabel = strings.TrimSpace(*p.SHA)
		}

		base := ResultadoIntervencaoDespacho{
			DespachoID:          dID,
			ReservaID:           resvID,
			Geracao:             geracao,
			OndaID:              ondaID,
			US:                  usAlvoRef.Chave(),
			Ciclo:               ciclo,
			Rodada:              rodada,
			Coordenador:         titular,
			Vigente:             vigente,
			ImpedimentoVigencia: impVig,
		}

		// Idempotência transacional: se já existe intervenção para este despacho_id,
		// devolve o mesmo identificador preservando a resposta humana já registrada!
		var exNum int
		var exChave, exMotivo string
		var exPane, exSessao, exSessaoAbertura, exRelatorio sql.NullString
		errEx := tx.QueryRowContext(ctx, `SELECT pendencia_numero, pendencia_chave, pane_id, sessao_observada, sessao_abertura, relatorio, motivo
			FROM intervencao_despacho WHERE despacho_id = ?`, dID).
			Scan(&exNum, &exChave, &exPane, &exSessao, &exSessaoAbertura, &exRelatorio, &exMotivo)
		if errEx == nil {
			var aberta bool
			var respEm, resEm, resp, opcoes sql.NullString
			var respOp sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT aberta, respondida_em, resolvida_em, resposta, resposta_opcao, opcoes
				FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`, projeto, ref, exNum).
				Scan(&aberta, &respEm, &resEm, &resp, &respOp, &opcoes); err != nil {
				return err
			}
			estado := "aberta"
			if !aberta || resEm.Valid {
				estado = "resolvida"
			} else if respEm.Valid {
				estado = "respondida"
			}
			out = base
			out.PendenciaNumero = exNum
			out.PendenciaChave = exChave
			out.Estado = estado
			out.JaExiste = true
			out.PaneID = exPane.String
			out.SessaoObservada = exSessao.String
			out.SessaoAbertura = exSessaoAbertura.String
			if out.SessaoAbertura == "" {
				out.SessaoAbertura = exSessao.String
			}
			// S8 R12: enquanto aberta e vigente, a sessão observada agora passa a ser a vigente no vínculo
			// e no texto exibido à pessoa (a da abertura fica como evidência histórica).
			novaSessao := exSessao.String
			if sessaoEf != "" {
				novaSessao = sessaoEf
			}
			novoPane := exPane.String
			if paneEf != "" {
				novoPane = paneEf
			}
			if estado == "aberta" && vigente && (novaSessao != exSessao.String || novoPane != exPane.String) {
				abertura := out.SessaoAbertura
				novoRel := exRelatorio.String
				if relEf != "" {
					novoRel = relEf
				}
				if _, err := tx.ExecContext(ctx, `UPDATE intervencao_despacho
					SET pane_id = ?, sessao_observada = ?, sessao_abertura = ?, relatorio = ?, atualizada_em = ? WHERE despacho_id = ?`,
					nulo(novoPane), nulo(novaSessao), nulo(abertura), nulo(novoRel), agora, dID); err != nil {
					return err
				}
				det := detalheIntervencao(usAlvoRef.Chave(), dID, resvID, geracao, ciclo, rodada, papel, novoPane, novaSessao, abertura, exMotivo, novoRel, shaLabel)
				opJSON, err := json.Marshal(opcoesIntervencao(novoPane))
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET detalhe = ?, opcoes = ?, pane_origem = ?
					WHERE projeto = ? AND ref = ? AND numero = ? AND aberta = TRUE AND respondida_em IS NULL`,
					det, string(opJSON), nulo(novoPane), projeto, ref, exNum); err != nil {
					return err
				}
				if err := s.registrar(ctx, tx, evento{
					coordenador: titular, ondaID: ondaID, projeto: projeto, ref: ref,
					tipo: "us.intervencao_sessao",
					detalhe: map[string]any{
						"despacho_id":     dID,
						"pendencia_chave": exChave,
						"sessao_anterior": exSessao.String,
						"sessao_vigente":  novaSessao,
					},
				}); err != nil {
					return err
				}
				out.PaneID = novoPane
				out.SessaoObservada = novaSessao
				out.SessaoAtualizada = true
			}
			if estado != "aberta" {
				out.Vetada, out.AcaoEscolhida = efeitoVetoDaEscolha(resp, respOp, opcoes)
			}
			return nil
		} else if !semLinha(errEx) {
			return errEx
		}

		if p.SomenteExistente {
			out = base
			out.Estado = "inexistente"
			return nil
		}
		if !vigente {
			return &output.Error{
				Code:     "despacho_nao_vigente",
				Cause:    fmt.Sprintf("despacho %d da US %s não é o despacho vigente (%s); nenhuma intervenção criada", dID, usAlvoRef.Chave(), impVig),
				Recovery: "informe o ID do despacho vigente (orq despacho registrar da reserva ativa) ou consulte a intervenção já existente",
				Exit:     output.ExitConflict,
			}
		}

		// Cria a pendência e o vínculo intervencao_despacho na mesma transação!
		var numero int
		if err := tx.QueryRowContext(ctx, `UPDATE us SET proxima_pendencia = proxima_pendencia + 1 WHERE projeto = ? AND ref = ? RETURNING proxima_pendencia - 1`,
			projeto, ref).Scan(&numero); err != nil {
			return err
		}
		pendChave := fmt.Sprintf("%s#P%d", usAlvoRef.Chave(), numero)
		slug := fmt.Sprintf("intervencao-d%d", dID)
		titulo := fmt.Sprintf("Intervenção humana para retomada de %s (R%d, despacho %d)", usAlvoRef.Chave(), rodada, dID)
		opJSON, err := json.Marshal(opcoesIntervencao(paneEf))
		if err != nil {
			return err
		}
		detalhe := detalheIntervencao(usAlvoRef.Chave(), dID, resvID, geracao, ciclo, rodada, papel, paneEf, sessaoEf, sessaoEf, motivo, relEf, shaLabel)
		if _, err := tx.ExecContext(ctx, `INSERT INTO pendencia (projeto, ref, numero, tipo, texto, detalhe, opcoes, slug, pane_origem, aberta, aberta_em)
			VALUES (?, ?, ?, 'decisao', ?, ?, ?, ?, ?, TRUE, ?)`,
			projeto, ref, numero, titulo, detalhe, string(opJSON), slug, nulo(paneEf), agora); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO intervencao_despacho
			(despacho_id, reserva_id, geracao, onda_id, projeto, ref, ciclo, rodada, pane_id, sessao_observada, sessao_abertura, relatorio, coordenador, motivo, pendencia_numero, pendencia_chave, criada_em, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			dID, resvID, geracao, ondaID, projeto, ref, ciclo, rodada, nulo(paneEf), nulo(sessaoEf), nulo(sessaoEf), nulo(relEf), titular, motivo, numero, pendChave, agora, agora); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: titular,
			ondaID:      ondaID,
			projeto:     projeto,
			ref:         ref,
			tipo:        "pend.add",
			detalhe: map[string]any{
				"id":          refs.PendID(ref, numero),
				"tipo":        "decisao",
				"texto":       titulo,
				"despacho_id": dID,
				"pane_origem": nulo(paneEf),
			},
		}); err != nil {
			return err
		}

		out = base
		out.PaneID = paneEf
		out.SessaoObservada = sessaoEf
		out.SessaoAbertura = sessaoEf
		out.PendenciaNumero = numero
		out.PendenciaChave = pendChave
		out.Estado = "aberta"
		return nil
	})
	return out, err
}
