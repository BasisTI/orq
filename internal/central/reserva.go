package central

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

// Classes de capacidade reservável por máquina (US #142).
const (
	ClasseExecutor    = "executor"
	ClasseRevisor     = "revisor"
	ClasseBuildPesado = "build_pesado"
)

// ClassesReserva lista as classes de capacidade conhecidas.
var ClassesReserva = []string{ClasseExecutor, ClasseRevisor, ClasseBuildPesado}

// Limites padrão por máquina (4 executores, 4 revisores, 3 builds pesados).
const (
	LimitePadraoExecutor    = 4
	LimitePadraoRevisor     = 4
	LimitePadraoBuildPesado = 3
)

// Validade (lease) das reservas.
const (
	TTLPadraoReserva = 5 * time.Minute
	TTLMinimoReserva = 5 * time.Second
	TTLMaximoReserva = time.Hour
)

// Estados do ciclo de vida de uma reserva.
const (
	ReservaAtiva    = "ativa"
	ReservaLiberada = "liberada"
	ReservaExpirada = "expirada"
)

// Códigos de erro de conflito específicos das reservas.
const (
	CodigoCapacidadeEsgotada    = "capacidade_esgotada"
	CodigoWorktreeOcupado       = "worktree_ocupado"
	CodigoUSJaReservada         = "us_ja_reservada"
	CodigoOrdemEstrita          = "ordem_estrita"
	CodigoDependenciaPendente   = "dependencia_pendente"
	CodigoAutorizacaoInsuf      = "autorizacao_insuficiente"
	CodigoUSConcluida           = "us_concluida"
	CodigoReservaExpirada       = "reserva_expirada"
	CodigoReservaEncerrada      = "reserva_encerrada"
	CodigoReservaFencing        = "reserva_fencing"
	CodigoChaveIdempotenteUso   = "chave_idempotente_em_uso"
	CodigoChaveIdempotenteDiv   = "chave_idempotente_divergente"
	CodigoPaneAtivo             = "pane_ativo"
	CodigoReconciliacaoPendente = "reconciliacao_pendente"
)

// LimitesCapacidade define quantas vagas simultâneas cada classe suporta numa máquina.
type LimitesCapacidade struct {
	Executor    int `json:"executor"`
	Revisor     int `json:"revisor"`
	BuildPesado int `json:"build_pesado"`
}

// LimitesPadrao devolve a configuração padrão de capacidade por máquina (4, 4, 3).
func LimitesPadrao() LimitesCapacidade {
	return LimitesCapacidade{
		Executor:    LimitePadraoExecutor,
		Revisor:     LimitePadraoRevisor,
		BuildPesado: LimitePadraoBuildPesado,
	}
}

func (l LimitesCapacidade) para(classe string) int {
	switch classe {
	case ClasseExecutor:
		return l.Executor
	case ClasseRevisor:
		return l.Revisor
	case ClasseBuildPesado:
		return l.BuildPesado
	default:
		return 0
	}
}

// Capacidade mostra os limites, o uso atual e as vagas livres de uma máquina.
type Capacidade struct {
	MaquinaID int64             `json:"maquina_id"`
	Limites   LimitesCapacidade `json:"limites"`
	EmUso     LimitesCapacidade `json:"em_uso"`
	Livres    LimitesCapacidade `json:"livres"`
}

// PaneVerificado é o estado de um pane observado no Herdr fora da transação (pelo chamador ou
// daemon) para reconciliar antes de reatribuir ou liberar, sem esperar o Herdr dentro do banco.
// VerificadoEm (RFC 3339 / RFC 3339Nano) é obrigatório e precisa ser posterior ao vínculo do pane.
type PaneVerificado struct {
	PaneID       string `json:"pane_id"`
	Status       string `json:"status"`
	VerificadoEm string `json:"verificado_em,omitempty"`
	Geracao      int64  `json:"geracao,omitempty"`
}

// Reserva é uma vaga de despacho reservada em uma máquina para uma US, com dono, chave
// idempotente, geração monotônica (fencing token) e vencimento.
type Reserva struct {
	ID                   int64   `json:"id"`
	MaquinaID            int64   `json:"maquina_id"`
	OndaID               int64   `json:"onda_id"`
	Projeto              string  `json:"projeto"`
	Ref                  int     `json:"ref"`
	ChaveUS              string  `json:"chave_us"`
	Classe               string  `json:"classe"`
	Papel                *string `json:"papel,omitempty"`
	AutorizacaoRequerida *string `json:"autorizacao_requerida,omitempty"`
	PapelAtual           *string `json:"papel_atual,omitempty"`
	Dono                 string  `json:"dono"`
	ChaveIdempotente     string  `json:"chave_idempotente"`
	Geracao              int64   `json:"geracao"`
	Worktree             *string `json:"worktree"`
	PaneID               *string `json:"pane_id"`
	PaneVinculadoEm      *string `json:"pane_vinculado_em,omitempty"`
	UltimoInicioEm       *string `json:"ultimo_inicio_em,omitempty"`
	Estado               string  `json:"estado"`
	CriadaEm             string  `json:"criada_em"`
	RenovadaEm           string  `json:"renovada_em"`
	VenceEm              string  `json:"vence_em"`
	LiberadaEm           *string `json:"liberada_em"`
	MotivoFim            *string `json:"motivo_fim"`
	// Idempotente é verdadeiro quando a reserva devolvida já existia para a mesma chave idempotente.
	Idempotente bool `json:"idempotente,omitempty"`
}

// PedidoReserva são os dados para reservar capacidade antes de lançar um agente.
type PedidoReserva struct {
	OndaID int64 `json:"onda_id"`
	// US opcional: quando nula, escolhe atomicamente a próxima US elegível em wait da onda.
	US *refs.US `json:"us,omitempty"`
	// Classe: executor, revisor ou build_pesado.
	Classe string `json:"classe"`
	// Papel opcional (planejamento, implementacao, revisao) e AutorizacaoRequerida opcional
	// (plano, mr-pronta, merge) para revalidar contra a autorização da onda.
	Papel                string `json:"papel,omitempty"`
	AutorizacaoRequerida string `json:"autorizacao_requerida,omitempty"`
	// Dono identifica quem detém a reserva (ex.: nome do coordenador ou instância).
	Dono string `json:"dono"`
	// ChaveIdempotente identifica a tentativa para evitar duplicação em retry.
	ChaveIdempotente string `json:"chave_idempotente"`
	// Worktree opcional: quando informado, garante exclusividade por máquina.
	Worktree string `json:"worktree,omitempty"`
	// TTLMS é a validade da reserva em milissegundos (zero usa TTLPadraoReserva).
	TTLMS int64 `json:"ttl_ms,omitempty"`
	// GeracaoEsperada opcional: quando > 0, exige que a última geração da US seja exatamente esta,
	// rejeitando retomada por dono antigo com visão obsoleta.
	GeracaoEsperada int64 `json:"geracao_esperada,omitempty"`
	// PanesVerificados opcional: observações reais do Herdr obtidas fora da transação para
	// reconciliar reservas vencidas antes de reatribuir.
	PanesVerificados []PaneVerificado `json:"panes_verificados,omitempty"`
}

// PedidoRenovacao renova a validade de uma reserva ativa, opcionalmente vincula o pane_id criado
// e pode transitar o status da US atomicamente na mesma transação.
type PedidoRenovacao struct {
	ID        int64                `json:"id"`
	Dono      string               `json:"dono"`
	Geracao   int64                `json:"geracao"`
	PaneID    *string              `json:"pane_id,omitempty"`
	TTLMS     int64                `json:"ttl_ms,omitempty"`
	StatusUS  *string              `json:"status_us,omitempty"`
	Papel     *string              `json:"papel,omitempty"`
	Rodada    *int                 `json:"rodada,omitempty"`
	Modelo    *string              `json:"modelo,omitempty"`
	Esforco   *string              `json:"esforco,omitempty"`
	Contrato  *ContratoDespacho    `json:"contrato,omitempty"`
	Observado *IdentidadeObservada `json:"observado,omitempty"`
}

// PedidoLiberacao libera explicitamente uma reserva ativa, somente quando a capacidade está ociosa.
type PedidoLiberacao struct {
	ID             int64           `json:"id"`
	Dono           string          `json:"dono"`
	Geracao        int64           `json:"geracao"`
	Motivo         string          `json:"motivo,omitempty"`
	PaneVerificado *PaneVerificado `json:"pane_verificado,omitempty"`
}

// FiltroReservas restringe ListarReservas.
type FiltroReservas struct {
	OndaID       int64    `json:"onda_id,omitempty"`
	US           *refs.US `json:"us,omitempty"`
	MaquinaID    *int64   `json:"maquina_id,omitempty"`
	Classe       string   `json:"classe,omitempty"`
	ApenasAtivas bool     `json:"apenas_ativas,omitempty"`
}

// paneOcioso diz se o status observado do pane no Herdr comprova que ele não está executando
// nem escrevendo no worktree.
func paneOcioso(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ausente", "done", "idle":
		return true
	default:
		return false
	}
}

func nivelAutorizacao(a string) int {
	switch a {
	case "plano":
		return 1
	case "mr-pronta":
		return 2
	case "merge":
		return 3
	default:
		return 0
	}
}

func validarTTL(ms int64) (time.Duration, error) {
	if ms == 0 {
		return TTLPadraoReserva, nil
	}
	d := time.Duration(ms) * time.Millisecond
	if d < TTLMinimoReserva || d > TTLMaximoReserva {
		return 0, uso(fmt.Sprintf("ttl %s fora do intervalo permitido (%s a %s)", d, TTLMinimoReserva, TTLMaximoReserva), "")
	}
	return d, nil
}

func validarTextoSimples(campo, valor string, limite int) (string, error) {
	v := strings.TrimSpace(valor)
	if v == "" || len(v) > limite || !utf8.ValidString(v) || temControle(v) {
		return "", uso(fmt.Sprintf("%s inválido (1 a %d bytes, sem caractere de controle)", campo, limite), "")
	}
	return v, nil
}

func normalizarOpcional(campo, valor string, limite int) (*string, error) {
	v := strings.TrimSpace(valor)
	if v == "" {
		return nil, nil
	}
	if len(v) > limite || !utf8.ValidString(v) || temControle(v) {
		return nil, uso(fmt.Sprintf("%s inválido (até %d bytes, sem caractere de controle)", campo, limite), "")
	}
	return &v, nil
}

func normalizarWorktree(valor string) (*string, error) {
	v := strings.TrimSpace(valor)
	if v == "" {
		return nil, nil
	}
	if len(v) > 512 || !utf8.ValidString(v) || temControle(v) {
		return nil, uso("worktree inválido (até 512 bytes, sem caractere de controle)", "")
	}
	limpo := filepath.Clean(v)
	if len(limpo) > 512 {
		return nil, uso("worktree inválido (até 512 bytes, sem caractere de controle)", "")
	}
	return &limpo, nil
}

func parseInstante(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

const formatoNanoUTC = "2006-01-02T15:04:05.000000000Z"

// autorizacaoMinima devolve o maior nível de autorização exigido entre o status da US, o papel e
// a autorização explicitamente requerida no pedido ou persistida na reserva.
func autorizacaoMinima(statusUS, papel, autReq string) string {
	melhor := autReq
	escolher := func(cand string) {
		if nivelAutorizacao(cand) > nivelAutorizacao(melhor) {
			melhor = cand
		}
	}
	switch statusUS {
	case "plan":
		escolher("plano")
	case "exec", "rev":
		escolher("mr-pronta")
	}
	switch papel {
	case "planejamento":
		escolher("plano")
	case "implementacao", "revisao":
		escolher("mr-pronta")
	}
	return melhor
}

// estadoUSReserva consolida, na mesma transação, o estado da onda e da US associado a uma reserva.
type estadoUSReserva struct {
	ondaID         int64
	autorizacaoAte string
	encerradaEm    *string
	status         string
	papel          *string
	paneID         *string
	atualizadoEm   string
}

func carregarEstadoUSReserva(ctx context.Context, q querier, projeto string, ref int) (estadoUSReserva, error) {
	var e estadoUSReserva
	err := q.QueryRowContext(ctx, `SELECT us.onda_id, o.autorizacao_ate, o.encerrada_em, us.status, us.papel, us.pane_id, us.atualizado_em
		FROM us JOIN onda o ON o.id = us.onda_id
		WHERE us.projeto = ? AND us.ref = ?`, projeto, ref).
		Scan(&e.ondaID, &e.autorizacaoAte, &e.encerradaEm, &e.status, &e.papel, &e.paneID, &e.atualizadoEm)
	return e, err
}

// validarAutorizacaoDespacho é o ponto único de validação de autorização efetiva entre onda, US e
// reserva, considerando todos os campos efetivos (inclusive o papel persistido na US quando a
// operação não o substitui na mesma transação).
func validarAutorizacaoDespacho(ondaID int64, autorizacaoAte string, statusEfetivo, papelUS, papelSolicitado, papelReserva, papelAtualReserva, autReqReserva, autReqPedido string) error {
	minimo := autorizacaoMinima(statusEfetivo, papelUS, autReqPedido)
	for _, cand := range []string{
		autorizacaoMinima("", papelSolicitado, ""),
		autorizacaoMinima("", papelReserva, autReqReserva),
		autorizacaoMinima("", papelAtualReserva, ""),
	} {
		if nivelAutorizacao(cand) > nivelAutorizacao(minimo) {
			minimo = cand
		}
	}
	if minimo != "" && nivelAutorizacao(autorizacaoAte) < nivelAutorizacao(minimo) {
		return conflito(CodigoAutorizacaoInsuf,
			fmt.Sprintf("onda %d autorizada até %s, mas o estado/despacho exige %s", ondaID, autorizacaoAte, minimo),
			"respeite o limite da onda ou crie uma onda com --ate "+minimo)
	}
	return nil
}

// validarAutorizacaoUSComReservaAtiva valida, dentro da transação de AtualizarStatus, se a
// transição solicitada respeita a autorização da onda quando há reserva ativa para a US.
// Sem reserva ativa, preserva 100% o comportamento dos clientes existentes.
func (s *Store) validarAutorizacaoUSComReservaAtiva(ctx context.Context, tx *tx, alvo usAlvo, atual US, m MudancaStatus) error {
	ativas, err := carregarReservas(ctx, tx, `WHERE projeto = ? AND ref = ? AND estado = ?`, alvo.Projeto, alvo.Ref, ReservaAtiva)
	if err != nil || len(ativas) == 0 {
		return err
	}
	// Transições para done/wait seguem livres para conclusão e recuperação por etapas.
	if m.Status == "done" || m.Status == "wait" {
		return nil
	}
	var autorizacaoAte string
	if err := tx.QueryRowContext(ctx, `SELECT autorizacao_ate FROM onda WHERE id = ?`, alvo.ondaID).Scan(&autorizacaoAte); err != nil {
		return err
	}
	// Quando m.Papel != nil, AtualizarStatus substitui efetivamente o papel gravado na US;
	// quando omitido, conserva atual.Papel.
	papelEfetivo := derefStr(atual.Papel)
	if m.Papel != nil {
		papelEfetivo = *m.Papel
	}
	for _, r := range ativas {
		if err := validarAutorizacaoDespacho(alvo.ondaID, autorizacaoAte, m.Status, papelEfetivo, "", derefStr(r.Papel), derefStr(r.PapelAtual), derefStr(r.AutorizacaoRequerida), ""); err != nil {
			return err
		}
	}
	return nil
}

// marcarInicioReservaAtiva registra ultimo_inicio_em com precisão de nanossegundos na reserva
// ativa resolvida (ou nas reservas ativas da US no fluxo legado/administrativo) somente quando
// AtualizarStatus produziu mudança relevante (início/transição ativa ou troca de pane/papel/rodada),
// sem invalidar evidência de ociosidade em repetição no-op.
func (s *Store) marcarInicioReservaAtiva(ctx context.Context, tx *tx, alvo usAlvo, atual US, m MudancaStatus, resResolvidaID int64, agora time.Time) error {
	mudouPane := m.Pane != nil && !iguais(atual.PaneID, m.Pane)
	mudouStatusAtivo := m.Status != "wait" && m.Status != "done" && atual.Status != m.Status
	mudouPapelAtivo := m.Status != "wait" && m.Status != "done" && m.Papel != nil && !iguais(atual.Papel, m.Papel)
	mudouRodadaAtiva := m.Status != "wait" && m.Status != "done" && m.Rodada != nil && (atual.Rodada == nil || *atual.Rodada != *m.Rodada)
	if !mudouPane && !mudouStatusAtivo && !mudouPapelAtivo && !mudouRodadaAtiva {
		return nil
	}
	inicioNano := agora.UTC().Format(formatoNanoUTC)
	if resResolvidaID > 0 {
		_, err := tx.ExecContext(ctx, `UPDATE reserva SET ultimo_inicio_em = ? WHERE id = ? AND estado = ?`,
			inicioNano, resResolvidaID, ReservaAtiva)
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE reserva SET ultimo_inicio_em = ? WHERE projeto = ? AND ref = ? AND estado = ?`,
		inicioNano, alvo.Projeto, alvo.Ref, ReservaAtiva)
	return err
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

type paneAlvo struct {
	paneID     string
	desde      time.Time
	desdeExato bool // verdadeiro quando desde tem precisão de nanossegundo (não truncado em 1s)
}

type alvoReconciliacao struct {
	panes   []paneAlvo
	incerto bool
}

// alvoReconciliacaoReserva reúne TODOS os panes relevantes para a reserva (tanto o vinculado na
// reserva quanto o registrado na US, independentemente do status lógico da US) e marca início
// incerto quando a US está ativa sem pane registrado. Nunca usa renovada_em de heartbeat de TTL
// para apagar incerteza.
func alvoReconciliacaoReserva(ctx context.Context, q querier, r Reserva) (alvoReconciliacao, error) {
	var alvo alvoReconciliacao
	criada, _ := parseInstante(r.CriadaEm)

	var usStatus, usAtualizado string
	var usPane *string
	err := q.QueryRowContext(ctx, `SELECT status, pane_id, atualizado_em FROM us WHERE projeto = ? AND ref = ?`, r.Projeto, r.Ref).
		Scan(&usStatus, &usPane, &usAtualizado)
	if err != nil && !semLinha(err) {
		return alvo, err
	}
	usAtu, temUSAtu := parseInstante(usAtualizado)

	adicionarPane := func(id string, desde time.Time, exato bool) {
		for i := range alvo.panes {
			if alvo.panes[i].paneID == id {
				switch {
				case desde.After(alvo.panes[i].desde):
					alvo.panes[i].desde = desde
					alvo.panes[i].desdeExato = exato
				case !exato && alvo.panes[i].desdeExato && desde.Truncate(time.Second).Equal(alvo.panes[i].desde.Truncate(time.Second)):
					// Se uma atualização imprecisa (truncada ao segundo) ocorreu no mesmo segundo
					// sem marco exato posterior, preserva o marco exato se já veio de ultimo_inicio_em;
					// se a atualização imprecisa for de segundo posterior, o caso acima já a promoveu.
				}
				return
			}
		}
		alvo.panes = append(alvo.panes, paneAlvo{paneID: id, desde: desde, desdeExato: exato})
	}

	// Marco preciso mais recente da reserva (vínculo inicial ou último início de execução).
	marcoReserva := criada
	marcoExato := false
	for _, raw := range []*string{r.PaneVinculadoEm, r.UltimoInicioEm} {
		if raw != nil {
			if t, ok := parseInstante(*raw); ok && (!marcoExato || t.After(marcoReserva)) && !t.Before(criada) {
				marcoReserva, marcoExato = t, true
			}
		}
	}

	if r.PaneID != nil && *r.PaneID != "" {
		adicionarPane(*r.PaneID, marcoReserva, marcoExato)
	}

	// Qualquer pane registrado na US precisa ser reconciliado (mesmo se a US voltou a wait ou foi
	// para done, e mesmo se diverge do pane vinculado na reserva).
	if usPane != nil && *usPane != "" {
		desde := marcoReserva
		exato := marcoExato
		if temUSAtu {
			// Só substitui por us.atualizado_em (truncado em 1s) se for de um segundo estritamente
			// posterior ao marco exato da reserva (ex.: atualização externa sem marco exato).
			if usAtu.After(desde.Truncate(time.Second)) {
				desde, exato = usAtu, false
			}
		}
		adicionarPane(*usPane, desde, exato)
	}

	// Se não há nenhum pane registrado (nem na reserva nem na US), mas a US está ativa
	// (plan/exec/rev) com atualização a partir da criação da reserva, o início é incerto.
	usAtiva := usStatus != "" && usStatus != "wait" && usStatus != "done"
	if len(alvo.panes) == 0 && usAtiva && temUSAtu && !usAtu.Before(criada) {
		alvo.incerto = true
	}
	return alvo, nil
}

// estadoPaneNoHerdr avalia, sem I/O externo, se paneID está comprovadamente ocioso na máquina.
// Exige observação estritamente posterior a desde (rejeitando mesmo segundo quando desde é
// truncado), dentro de offlineApos e nunca no futuro (ts <= agora).
func (s *Store) estadoPaneNoHerdr(ctx context.Context, q querier, maquinaID int64, pa paneAlvo, geracao int64, verificados map[string]PaneVerificado, agora time.Time) (ocioso bool, conhecido bool, status string, err error) {
	posterior := func(ts time.Time) bool {
		if pa.desdeExato {
			return ts.After(pa.desde)
		}
		return ts.Truncate(time.Second).After(pa.desde)
	}
	fresca := func(ts time.Time) bool {
		return posterior(ts) && agora.Sub(ts) < s.offlineApos() && !ts.After(agora)
	}

	var temPV, pvOcioso bool
	var pvStatus string
	var pvTime time.Time
	if pv, ok := verificados[pa.paneID]; ok {
		st := strings.TrimSpace(pv.Status)
		if st != "" && (pv.Geracao == 0 || pv.Geracao == geracao) {
			if ts, okTS := parseInstante(pv.VerificadoEm); okTS && fresca(ts) {
				temPV, pvOcioso, pvStatus, pvTime = true, paneOcioso(st), st, ts
			}
		}
	}

	var temCache, cacheOcioso bool
	var cacheStatus string
	var cacheTime time.Time
	var valor, valorEm, erroCod *string
	err = q.QueryRowContext(ctx, `SELECT valor, valor_em, erro_codigo FROM cache WHERE fonte = ? AND chave = ?`, FonteHerdr, chaveHerdr(maquinaID)).Scan(&valor, &valorEm, &erroCod)
	if err != nil && !semLinha(err) {
		return false, false, "", err
	}
	if err == nil && erroCod == nil && valor != nil && valorEm != nil {
		if ts, okTS := parseInstante(*valorEm); okTS && fresca(ts) {
			var sessao SessaoHerdr
			if jerr := json.Unmarshal([]byte(*valor), &sessao); jerr == nil {
				if p, existe := sessao.Panes[pa.paneID]; existe {
					temCache, cacheOcioso, cacheStatus, cacheTime = true, paneOcioso(p.Status), p.Status, ts
				} else {
					temCache, cacheOcioso, cacheStatus, cacheTime = true, true, "ausente", ts
				}
			}
		}
	}

	switch {
	case !temPV && !temCache:
		return false, false, "", nil
	case temPV && !temCache:
		return pvOcioso, true, pvStatus, nil
	case !temPV && temCache:
		return cacheOcioso, true, cacheStatus, nil
	default:
		// Ambas as fontes são válidas e frescas (<= agora): a mais recente prevalece, com
		// fail-closed em empate ou contradição dentro do mesmo segundo.
		if cacheTime.After(pvTime) {
			return cacheOcioso, true, cacheStatus, nil
		}
		if pvTime.After(cacheTime) {
			if pvOcioso && !cacheOcioso && pvTime.Sub(cacheTime) < time.Second {
				return false, true, cacheStatus, nil
			}
			return pvOcioso, true, pvStatus, nil
		}
		if !cacheOcioso {
			return false, true, cacheStatus, nil
		}
		if !pvOcioso {
			return false, true, pvStatus, nil
		}
		return true, true, pvStatus, nil
	}
}

type resultadoReconciliacao struct {
	podeLiberar bool
	motivoOK    string
	paneAtivo   string
	statusAtivo string
	panePend    string
	incerto     bool
}

// verificarOciosidadeReserva comprova que TODOS os panes relevantes da reserva (e da US) estão
// ociosos com evidência fresca e posterior ao vínculo, e que não há início incerto.
func (s *Store) verificarOciosidadeReserva(ctx context.Context, q querier, r Reserva, verificados map[string]PaneVerificado, agora time.Time) (resultadoReconciliacao, error) {
	alvo, err := alvoReconciliacaoReserva(ctx, q, r)
	if err != nil {
		return resultadoReconciliacao{}, err
	}
	if alvo.incerto {
		return resultadoReconciliacao{incerto: true}, nil
	}
	if len(alvo.panes) == 0 {
		return resultadoReconciliacao{podeLiberar: true, motivoOK: "expirada_sem_pane"}, nil
	}
	var ultimoStatus string
	var pendente string
	for _, pa := range alvo.panes {
		ocioso, conhecido, st, err := s.estadoPaneNoHerdr(ctx, q, r.MaquinaID, pa, r.Geracao, verificados, agora)
		if err != nil {
			return resultadoReconciliacao{}, err
		}
		if conhecido && !ocioso {
			return resultadoReconciliacao{paneAtivo: pa.paneID, statusAtivo: st}, nil
		}
		if !conhecido {
			if pendente == "" {
				pendente = pa.paneID
			}
			continue
		}
		ultimoStatus = st
	}
	if pendente != "" {
		return resultadoReconciliacao{panePend: pendente}, nil
	}
	return resultadoReconciliacao{podeLiberar: true, motivoOK: "expirada_pane_" + ultimoStatus}, nil
}

// reconciliarVencidas percorre as reservas ativas já vencidas (vence_em <= agora) da máquina e
// expira SOMENTE aquelas sem pane/início ativo ou em que TODOS os panes relevantes estão
// comprovadamente ociosos com observação fresca e posterior ao vínculo.
func (s *Store) reconciliarVencidas(ctx context.Context, tx *tx, maquinaID int64, verificados map[string]PaneVerificado, agora time.Time) (retidas []Reserva, err error) {
	agoraStr := agora.UTC().Format(time.RFC3339)
	vencidas, err := carregarReservas(ctx, tx, `WHERE maquina_id = ? AND estado = ? AND vence_em <= ?`, maquinaID, ReservaAtiva, agoraStr)
	if err != nil {
		return nil, err
	}
	for _, r := range vencidas {
		// B2 (US #148): nunca expirar automaticamente reserva cujo despacho está em_envio ou entrega_incerta.
		if err := s.verificarReservaSemEnvioPendente(ctx, tx, r.ID); err != nil {
			retidas = append(retidas, r)
			continue
		}
		res, err := s.verificarOciosidadeReserva(ctx, tx, r, verificados, agora)
		if err != nil {
			return nil, err
		}
		if res.podeLiberar {
			if err := s.expirarReservaTx(ctx, tx, r, agoraStr, res.motivoOK); err != nil {
				return nil, err
			}
			continue
		}
		retidas = append(retidas, r)
	}
	return retidas, nil
}

func (s *Store) expirarReservaTx(ctx context.Context, tx *tx, r Reserva, agoraStr, motivo string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE reserva SET estado = ?, liberada_em = ?, motivo_fim = ? WHERE id = ?`,
		ReservaExpirada, agoraStr, motivo, r.ID); err != nil {
		return err
	}
	return s.registrar(ctx, tx, evento{
		coordenador: r.Dono,
		ondaID:      r.OndaID,
		projeto:     r.Projeto,
		ref:         r.Ref,
		tipo:        "reserva.expirar",
		detalhe: map[string]any{
			"id":         r.ID,
			"maquina_id": r.MaquinaID,
			"classe":     r.Classe,
			"dono":       r.Dono,
			"geracao":    r.Geracao,
			"motivo":     motivo,
		},
	})
}

func carregarLimites(ctx context.Context, q querier, maquinaID int64) (LimitesCapacidade, error) {
	l := LimitesPadrao()
	err := q.QueryRowContext(ctx, `SELECT executor, revisor, build_pesado FROM capacidade_maquina WHERE maquina_id = ?`, maquinaID).
		Scan(&l.Executor, &l.Revisor, &l.BuildPesado)
	if semLinha(err) {
		return l, nil
	}
	return l, err
}

func contarUsoMaquina(ctx context.Context, q querier, maquinaID int64) (LimitesCapacidade, error) {
	var uso LimitesCapacidade
	rows, err := q.QueryContext(ctx, `SELECT classe, COUNT(*) FROM reserva WHERE maquina_id = ? AND estado = ? GROUP BY classe`, maquinaID, ReservaAtiva)
	if err != nil {
		return uso, err
	}
	defer rows.Close()
	for rows.Next() {
		var classe string
		var n int
		if err := rows.Scan(&classe, &n); err != nil {
			return uso, err
		}
		switch classe {
		case ClasseExecutor:
			uso.Executor = n
		case ClasseRevisor:
			uso.Revisor = n
		case ClasseBuildPesado:
			uso.BuildPesado = n
		}
	}
	return uso, rows.Err()
}

func carregarReservas(ctx context.Context, q querier, clause string, args ...any) ([]Reserva, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, maquina_id, onda_id, projeto, ref, classe, papel, autorizacao_requerida, papel_atual, dono, chave_idempotente, geracao, worktree, pane_id, pane_vinculado_em, ultimo_inicio_em, estado, criada_em, renovada_em, vence_em, liberada_em, motivo_fim
		FROM reserva `+clause+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Reserva{}
	for rows.Next() {
		var r Reserva
		if err := rows.Scan(&r.ID, &r.MaquinaID, &r.OndaID, &r.Projeto, &r.Ref, &r.Classe, &r.Papel, &r.AutorizacaoRequerida, &r.PapelAtual, &r.Dono, &r.ChaveIdempotente, &r.Geracao, &r.Worktree, &r.PaneID, &r.PaneVinculadoEm, &r.UltimoInicioEm, &r.Estado, &r.CriadaEm, &r.RenovadaEm, &r.VenceEm, &r.LiberadaEm, &r.MotivoFim); err != nil {
			return nil, err
		}
		r.ChaveUS = refs.US{Projeto: r.Projeto, Ref: r.Ref}.Chave()
		out = append(out, r)
	}
	return out, rows.Err()
}

func reservaPorID(ctx context.Context, q querier, id int64) (Reserva, error) {
	rs, err := carregarReservas(ctx, q, `WHERE id = ?`, id)
	if err != nil {
		return Reserva{}, err
	}
	if len(rs) == 0 {
		return Reserva{}, naoEncontrado(fmt.Sprintf("reserva %d não existe", id), "veja as reservas com orq reserva listar")
	}
	return rs[0], nil
}

// ReservarCapacidade reserva atomicamente uma vaga na máquina da onda em transação curta,
// revalidando autorização, estado, dependências, ordem, exclusividade do worktree, fencing e
// capacidade por máquina. Nunca espera o Herdr dentro da transação.
func (s *Store) ReservarCapacidade(ctx context.Context, coord *Coordenador, p PedidoReserva) (Reserva, error) {
	if p.OndaID <= 0 {
		return Reserva{}, uso("onda_id precisa ser positivo", "")
	}
	if !contem(ClassesReserva, p.Classe) {
		return Reserva{}, uso(fmt.Sprintf("classe %q inválida", p.Classe), "use "+strings.Join(ClassesReserva, ", "))
	}
	if p.Papel != "" && !contem(Papeis, p.Papel) {
		return Reserva{}, uso(fmt.Sprintf("papel %q inválido", p.Papel), "use "+strings.Join(Papeis, ", "))
	}
	if p.AutorizacaoRequerida != "" && !contem(Autorizacoes, p.AutorizacaoRequerida) {
		return Reserva{}, uso(fmt.Sprintf("autorizacao_requerida %q inválida", p.AutorizacaoRequerida), "use "+strings.Join(Autorizacoes, ", "))
	}
	dono := strings.TrimSpace(p.Dono)
	if dono == "" && coord != nil {
		dono = coord.Nome
	}
	dono, err := validarTextoSimples("dono", dono, 128)
	if err != nil {
		return Reserva{}, err
	}
	chave, err := validarTextoSimples("chave_idempotente", p.ChaveIdempotente, 160)
	if err != nil {
		return Reserva{}, err
	}
	worktree, err := normalizarWorktree(p.Worktree)
	if err != nil {
		return Reserva{}, err
	}
	ttl, err := validarTTL(p.TTLMS)
	if err != nil {
		return Reserva{}, err
	}
	if p.GeracaoEsperada < 0 {
		return Reserva{}, uso("geracao_esperada não pode ser negativa", "")
	}
	verificados := map[string]PaneVerificado{}
	for _, pv := range p.PanesVerificados {
		if id := strings.TrimSpace(pv.PaneID); id != "" {
			verificados[id] = pv
		}
	}

	var out Reserva
	err = s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, p.OndaID); err != nil {
			return err
		}
		agora := s.Now().UTC()
		agoraStr := agora.Format(time.RFC3339)

		// 1. Carrega a onda e confere se está aberta e a autorização é suficiente.
		os, err := s.carregarOndas(ctx, tx, `WHERE id = ?`, p.OndaID)
		if err != nil {
			return err
		}
		if len(os) == 0 {
			return ondaNaoEncontrada(p.OndaID)
		}
		o := os[0]
		if o.EncerradaEm != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d foi encerrada em %s", o.ID, *o.EncerradaEm), "crie uma onda com orq onda criar")
		}
		if err := validarAutorizacaoDespacho(o.ID, o.AutorizacaoAte, "", "", p.Papel, "", "", "", p.AutorizacaoRequerida); err != nil {
			return err
		}

		var maquinaID int64
		if o.Maquina != nil {
			maquinaID = o.Maquina.ID
		}

		// 2. Reconcilia reservas vencidas da máquina antes de checar idempotência, conflitos e cota.
		retidas, err := s.reconciliarVencidas(ctx, tx, maquinaID, verificados, agora)
		if err != nil {
			return err
		}

		statusUS := map[string]string{}
		usPorChave := map[string]US{}
		for _, u := range o.US {
			statusUS[u.Chave] = u.Status
			usPorChave[u.Chave] = u
		}
		depsPendentes := func(u US) []string {
			var faltam []string
			for _, d := range u.DependeDe {
				if st, ok := statusUS[d]; !ok || st != "done" {
					if !ok {
						st = "fora da onda"
					}
					faltam = append(faltam, fmt.Sprintf("%s (%s)", d, st))
				}
			}
			return faltam
		}

		// 3. Confere idempotência pela chave, revalidando estado e dependências da US antes de
		// confirmar novo despacho.
		existentes, err := carregarReservas(ctx, tx, `WHERE chave_idempotente = ?`, chave)
		if err != nil {
			return err
		}
		if len(existentes) > 0 {
			ex := existentes[0]
			if ex.Dono != dono {
				return conflito(CodigoChaveIdempotenteUso, fmt.Sprintf("chave idempotente %q já pertence a outro dono (%s)", chave, ex.Dono), "use uma chave idempotente nova")
			}
			if ex.OndaID != o.ID || ex.Classe != p.Classe || !iguais(ex.Worktree, worktree) || derefStr(ex.Papel) != p.Papel || derefStr(ex.AutorizacaoRequerida) != p.AutorizacaoRequerida {
				return conflito(CodigoChaveIdempotenteDiv, fmt.Sprintf("chave idempotente %q já foi usada com outros parâmetros", chave), "use uma chave idempotente nova")
			}
			if p.US != nil {
				if p.US.Ref != ex.Ref || (p.US.Projeto != "" && p.US.Projeto != ex.Projeto) {
					return conflito(CodigoChaveIdempotenteDiv, fmt.Sprintf("chave idempotente %q já foi usada para %s", chave, ex.ChaveUS), "use uma chave idempotente nova")
				}
			}
			if ex.Estado != ReservaAtiva {
				return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d da chave %q já foi encerrada (%s)", ex.ID, chave, ex.Estado), "gere uma nova chave idempotente para reservar novamente")
			}
			if ex.VenceEm <= agoraStr {
				return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d da chave %q já venceu em %s", ex.ID, chave, ex.VenceEm), "reconcilie o pane e gere uma nova chave idempotente")
			}
			uEx, okUS := usPorChave[ex.ChaveUS]
			if !okUS {
				return naoEncontrado(fmt.Sprintf("%s não está mais na onda %d", ex.ChaveUS, o.ID), "libere a reserva obsoleta")
			}
			if uEx.vetoTecnico {
				return erroVetoTecnico()
			}
			if uEx.Status == "done" {
				return conflito(CodigoUSConcluida, fmt.Sprintf("%s já está em done; não é permitido confirmar novo despacho", uEx.Chave), "libere a reserva ociosa em vez de retomar a US concluída")
			}
			if err := validarAutorizacaoDespacho(o.ID, o.AutorizacaoAte, uEx.Status, derefStr(uEx.Papel), p.Papel, derefStr(ex.Papel), derefStr(ex.PapelAtual), derefStr(ex.AutorizacaoRequerida), p.AutorizacaoRequerida); err != nil {
				return err
			}
			if faltam := depsPendentes(uEx); len(faltam) > 0 {
				return conflito(CodigoDependenciaPendente, fmt.Sprintf("%s depende de %s", uEx.Chave, strings.Join(faltam, ", ")), "conclua as dependências antes de confirmar o despacho")
			}
			ex.Idempotente = true
			out = ex
			return nil
		}

		// 4. Carrega reservas ativas na onda para validar ordem, US, worktree e capacidade.
		ativasOnda, err := carregarReservas(ctx, tx, `WHERE onda_id = ? AND estado = ?`, o.ID, ReservaAtiva)
		if err != nil {
			return err
		}
		ativaPorUS := map[string][]Reserva{}
		for _, r := range ativasOnda {
			ativaPorUS[r.ChaveUS] = append(ativaPorUS[r.ChaveUS], r)
		}

		// 5. Resolve a US alvo (explícita ou próxima elegível em wait da onda).
		var alvo *US
		if p.US != nil {
			var candidatas []US
			for i := range o.US {
				u := o.US[i]
				if u.Ref == p.US.Ref && (p.US.Projeto == "" || u.Projeto == p.US.Projeto) {
					candidatas = append(candidatas, u)
				}
			}
			if len(candidatas) == 0 {
				return naoEncontrado(fmt.Sprintf("%s não está na onda %d", p.US.Chave(), o.ID), "veja as US da onda com orq onda ver "+fmt.Sprint(o.ID))
			}
			if len(candidatas) > 1 {
				chaves := make([]string, len(candidatas))
				for i, c := range candidatas {
					chaves[i] = c.Chave
				}
				return uso(fmt.Sprintf("%s existe em mais de um projeto na onda %d: %s", refs.Exibir(p.US.Ref), o.ID, strings.Join(chaves, ", ")), "use projeto/ref")
			}
			c := candidatas[0]
			alvo = &c
		} else {
			// Seleção automática: primeira US em wait elegível (sem reserva ativa, dependências done, ordem respeitada).
			if o.Ordem == "estrita" {
				for _, u := range o.US {
					if u.Status != "done" && u.Status != "wait" {
						return conflito(CodigoOrdemEstrita, fmt.Sprintf("ordem estrita: %s ainda em %s", u.Chave, u.Status), "conclua a US ativa antes de reservar outra")
					}
					if len(ativaPorUS[u.Chave]) > 0 {
						return conflito(CodigoOrdemEstrita, fmt.Sprintf("ordem estrita: %s já possui reserva ativa", u.Chave), "aguarde ou libere a reserva ativa")
					}
				}
			}
			for i := range o.US {
				u := o.US[i]
				if u.Status == "done" {
					continue
				}
				if u.Status != "wait" || len(ativaPorUS[u.Chave]) > 0 {
					continue
				}
				if u.vetoTecnico {
					if o.Ordem == "estrita" {
						return erroVetoTecnico()
					}
					continue
				}
				if faltam := depsPendentes(u); len(faltam) > 0 {
					if o.Ordem == "estrita" {
						return conflito(CodigoDependenciaPendente, fmt.Sprintf("%s depende de %s", u.Chave, strings.Join(faltam, ", ")), "conclua as dependências antes de reservar")
					}
					continue
				}
				c := u
				alvo = &c
				break
			}
			if alvo == nil {
				return conflito("sem_us_elegivel", fmt.Sprintf("nenhuma US em wait elegível na onda %d", o.ID), "veja orq onda proxima "+fmt.Sprint(o.ID))
			}
		}

		// 6. Revalida estado, autorização efetiva (considerando tanto o papel persistido na US
		// quanto o papel solicitado, já que a criação não substitui o papel gravado na US),
		// dependências e ordem da US alvo.
		if alvo.vetoTecnico {
			return erroVetoTecnico()
		}
		if alvo.Status == "done" {
			return conflito(CodigoUSConcluida, fmt.Sprintf("%s já está em done", alvo.Chave), "reabra a US antes de despachar novo agente")
		}
		if err := validarAutorizacaoDespacho(o.ID, o.AutorizacaoAte, alvo.Status, derefStr(alvo.Papel), p.Papel, p.Papel, p.Papel, p.AutorizacaoRequerida, p.AutorizacaoRequerida); err != nil {
			return err
		}
		if faltam := depsPendentes(*alvo); len(faltam) > 0 {
			return conflito(CodigoDependenciaPendente, fmt.Sprintf("%s depende de %s", alvo.Chave, strings.Join(faltam, ", ")), "conclua as dependências antes de reservar")
		}
		if o.Ordem == "estrita" {
			// Em ordem estrita, nenhuma OUTRA US pode estar ativa (por status ou por reserva ativa).
			for _, u := range o.US {
				if u.Chave == alvo.Chave {
					continue
				}
				if u.Status != "done" && u.Status != "wait" {
					return conflito(CodigoOrdemEstrita, fmt.Sprintf("ordem estrita: %s ainda em %s", u.Chave, u.Status), "conclua a US ativa antes de reservar outra")
				}
				if len(ativaPorUS[u.Chave]) > 0 {
					return conflito(CodigoOrdemEstrita, fmt.Sprintf("ordem estrita: %s já possui reserva ativa", u.Chave), "aguarde ou libere a reserva ativa")
				}
			}
			// Se a US alvo ainda está em wait, ela tem de ser a primeira não-done da onda.
			if alvo.Status == "wait" {
				for _, u := range o.US {
					if u.Status == "done" {
						continue
					}
					if u.Chave != alvo.Chave {
						return conflito(CodigoOrdemEstrita, fmt.Sprintf("ordem estrita: %s vem antes de %s", u.Chave, alvo.Chave), "reserve a primeira US pendente da onda")
					}
					break
				}
			}
		}

		// 7. Confere se há reserva ativa conflitante na mesma US ou no mesmo worktree (inclusive
		// reservas vencidas retidas porque algum pane relevante ainda não foi comprovado ocioso).
		erroBloqueioVencida := func(r Reserva) error {
			if r.VenceEm <= agoraStr {
				res, perr := s.verificarOciosidadeReserva(ctx, tx, r, verificados, agora)
				if perr != nil {
					return perr
				}
				if res.incerto {
					return conflito(CodigoReconciliacaoPendente,
						fmt.Sprintf("reserva %d de %s venceu em %s, mas %s já está ativa sem pane vinculado na reserva", r.ID, r.Dono, r.VenceEm, r.ChaveUS),
						"reconcilie a US e os panes da máquina no Herdr antes de reatribuir")
				}
				if res.paneAtivo != "" {
					return conflito(CodigoPaneAtivo,
						fmt.Sprintf("reserva %d de %s venceu em %s, mas o pane %s segue ativo (%s); reatribuição bloqueada para evitar dois escritores", r.ID, r.Dono, r.VenceEm, res.paneAtivo, res.statusAtivo),
						"encerre o pane ou aguarde ficar ocioso (done/idle/ausente) antes de reatribuir")
				}
				if res.panePend != "" {
					return conflito(CodigoReconciliacaoPendente,
						fmt.Sprintf("reserva %d de %s venceu em %s, mas não há evidência fresca e posterior ao vínculo para o pane %s no Herdr", r.ID, r.Dono, r.VenceEm, res.panePend),
						"verifique o pane no Herdr com observação atual e reenvie ou aguarde o daemon atualizar o cache")
				}
			}
			return nil
		}

		// Conflito na mesma US.
		for _, r := range ativaPorUS[alvo.Chave] {
			if r.Classe == p.Classe || r.Dono != dono || ((p.Classe == ClasseExecutor || p.Classe == ClasseRevisor) && (r.Classe == ClasseExecutor || r.Classe == ClasseRevisor)) {
				if err := erroBloqueioVencida(r); err != nil {
					return err
				}
				return conflito(CodigoUSJaReservada,
					fmt.Sprintf("%s já possui reserva ativa (%d, classe %s, dono %s, geração %d)", alvo.Chave, r.ID, r.Classe, r.Dono, r.Geracao),
					"aguarde a conclusão ou liberação da reserva atual")
			}
		}

		// Exclusividade do worktree na máquina.
		if worktree != nil {
			noWT, err := carregarReservas(ctx, tx, `WHERE maquina_id = ? AND worktree = ? AND estado = ?`, maquinaID, *worktree, ReservaAtiva)
			if err != nil {
				return err
			}
			for _, r := range noWT {
				mesmaUSEMesmoDono := r.Projeto == alvo.Projeto && r.Ref == alvo.Ref && r.Dono == dono
				buildComplementar := mesmaUSEMesmoDono && ((p.Classe == ClasseBuildPesado && r.Classe != ClasseBuildPesado) || (p.Classe != ClasseBuildPesado && r.Classe == ClasseBuildPesado))
				if buildComplementar {
					continue
				}
				if err := erroBloqueioVencida(r); err != nil {
					return err
				}
				return conflito(CodigoWorktreeOcupado,
					fmt.Sprintf("worktree %q já está reservado na máquina %d pela reserva %d (%s, classe %s, dono %s)", *worktree, maquinaID, r.ID, r.ChaveUS, r.Classe, r.Dono),
					"use outro worktree ou aguarde a liberação da reserva atual")
			}
		}

		// 8. Revalida fencing (GeracaoEsperada) e calcula a próxima geração monotônica da US.
		var ultimaGeracao int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(geracao), 0) FROM reserva WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&ultimaGeracao); err != nil {
			return err
		}
		if p.GeracaoEsperada > 0 && ultimaGeracao != p.GeracaoEsperada {
			return conflito(CodigoReservaFencing,
				fmt.Sprintf("geração atual de %s é %d, diferente da esperada %d (dono obsoleto)", alvo.Chave, ultimaGeracao, p.GeracaoEsperada),
				"atualize o estado da US antes de retomar")
		}
		novaGeracao := ultimaGeracao + 1

		// 9. Revalida capacidade da classe na máquina.
		limites, err := carregarLimites(ctx, tx, maquinaID)
		if err != nil {
			return err
		}
		usoAtual, err := contarUsoMaquina(ctx, tx, maquinaID)
		if err != nil {
			return err
		}
		limiteClasse := limites.para(p.Classe)
		usadasClasse := usoAtual.para(p.Classe)
		if usadasClasse >= limiteClasse {
			// Se há reserva vencida retida nesta classe/máquina, sinaliza claramente o motivo real.
			for _, r := range retidas {
				if r.Classe == p.Classe {
					if err := erroBloqueioVencida(r); err != nil {
						return err
					}
				}
			}
			return conflito(CodigoCapacidadeEsgotada,
				fmt.Sprintf("capacidade de %s na máquina %d esgotada (%d/%d em uso)", p.Classe, maquinaID, usadasClasse, limiteClasse),
				"aguarde a liberação de uma vaga ociosa antes de lançar novo agente")
		}

		// 10. Grava a reserva e o evento no diário na mesma transação curta.
		venceStr := agora.Add(ttl).Format(time.RFC3339)
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO reserva (maquina_id, onda_id, projeto, ref, classe, papel, autorizacao_requerida, papel_atual, dono, chave_idempotente, geracao, worktree, estado, criada_em, renovada_em, vence_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			maquinaID, o.ID, alvo.Projeto, alvo.Ref, p.Classe, nulo(p.Papel), nulo(p.AutorizacaoRequerida), nulo(p.Papel), dono, chave, novaGeracao, worktree, ReservaAtiva, agoraStr, agoraStr, venceStr).Scan(&id); err != nil {
			return err
		}
		detalhe := map[string]any{
			"id":         id,
			"maquina_id": maquinaID,
			"classe":     p.Classe,
			"dono":       dono,
			"geracao":    novaGeracao,
			"vence_em":   venceStr,
		}
		if worktree != nil {
			detalhe["worktree"] = *worktree
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      o.ID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "reserva.criar",
			detalhe:     detalhe,
		}); err != nil {
			return err
		}
		out, err = reservaPorID(ctx, tx, id)
		return err
	})
	return out, err
}

// RenovarReserva estende o vencimento de uma reserva ativa e opcionalmente vincula o pane_id
// criado no Herdr após a confirmação. Rejeita dono/geração antigos e renovações tardias.
func (s *Store) RenovarReserva(ctx context.Context, coord *Coordenador, p PedidoRenovacao) (Reserva, error) {
	if p.ID <= 0 {
		return Reserva{}, uso("id da reserva precisa ser positivo", "")
	}
	dono := strings.TrimSpace(p.Dono)
	if dono == "" && coord != nil {
		dono = coord.Nome
	}
	dono, err := validarTextoSimples("dono", dono, 128)
	if err != nil {
		return Reserva{}, err
	}
	if p.Geracao < 1 {
		return Reserva{}, uso("geracao precisa ser 1 ou mais", "")
	}
	ttl, err := validarTTL(p.TTLMS)
	if err != nil {
		return Reserva{}, err
	}
	var pane *string
	if p.PaneID != nil {
		v, err := validarTextoSimples("pane_id", *p.PaneID, 128)
		if err != nil {
			return Reserva{}, err
		}
		pane = &v
	}
	if p.StatusUS != nil {
		if *p.StatusUS != "plan" && *p.StatusUS != "exec" && *p.StatusUS != "rev" {
			return Reserva{}, uso(fmt.Sprintf("status_us %q inválido na renovação (use plan, exec ou rev)", *p.StatusUS), "")
		}
	}
	if p.Papel != nil && !contem(Papeis, *p.Papel) {
		return Reserva{}, uso(fmt.Sprintf("papel %q inválido", *p.Papel), "use "+strings.Join(Papeis, ", "))
	}
	if p.Rodada != nil && *p.Rodada < 1 {
		return Reserva{}, uso("rodada precisa ser 1 ou mais", "")
	}
	if err := validarModelo("--modelo", p.Modelo); err != nil {
		return Reserva{}, err
	}
	if err := validarModelo("--esforco", p.Esforco); err != nil {
		return Reserva{}, err
	}
	if (p.Contrato != nil) != (p.Observado != nil) {
		return Reserva{}, uso("contrato e observado devem ser informados juntos na renovação atômica", "")
	}

	var out Reserva
	var errDivergencia error
	err = s.escrever(ctx, func(tx *tx) error {
		r, err := reservaPorID(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if err := operarOnda(ctx, tx, r.OndaID); err != nil {
			return err
		}
		if r.Dono != dono || r.Geracao != p.Geracao {
			return conflito(CodigoReservaFencing,
				fmt.Sprintf("reserva %d pertence a %s (geração %d), não a %s (geração %d)", r.ID, r.Dono, r.Geracao, dono, p.Geracao),
				"obtenha uma nova reserva em vez de reutilizar geração ou dono antigo")
		}
		if r.Estado != ReservaAtiva {
			return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d já está %s", r.ID, r.Estado), "faça uma nova reserva se ainda precisa da vaga")
		}
		agora := s.Now().UTC()
		agoraStr := agora.Format(time.RFC3339)
		if r.VenceEm <= agoraStr {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("renovação tardia rejeitada: reserva %d venceu em %s", r.ID, r.VenceEm), "reconcilie o pane e faça uma nova reserva")
		}
		if pane != nil && r.PaneID != nil && *r.PaneID != "" && *r.PaneID != *pane {
			return conflito(CodigoReservaFencing, fmt.Sprintf("reserva %d já está vinculada ao pane %s", r.ID, *r.PaneID), "libere a reserva antes de vincular outro pane")
		}
		est, err := carregarEstadoUSReserva(ctx, tx, r.Projeto, r.Ref)
		if err != nil {
			return err
		}
		if est.ondaID != r.OndaID {
			return naoEncontrado(fmt.Sprintf("%s não pertence mais à onda %d", r.ChaveUS, r.OndaID), "")
		}
		if est.encerradaEm != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d foi encerrada em %s", r.OndaID, *est.encerradaEm), "")
		}
		if est.status == "done" {
			return conflito(CodigoUSConcluida, fmt.Sprintf("%s já está em done", r.ChaveUS), "libere a reserva ociosa ou reabra a US com --forcar")
		}
		// Revalida sempre o mínimo de autorização combinando estado atual da US, reserva e pedido.
		// Só substitui o papel persistido da US na validação quando esta transação efetivamente o
		// grava na US (p.StatusUS != nil && p.Papel != nil); senão considera ambos.
		statusEfetivo := est.status
		if p.StatusUS != nil {
			statusEfetivo = *p.StatusUS
		}
		papelUSEfetivo := derefStr(est.papel)
		papelSolicitado := ""
		if p.Papel != nil {
			if p.StatusUS != nil {
				papelUSEfetivo = *p.Papel
			} else {
				papelSolicitado = *p.Papel
			}
		}
		if err := validarAutorizacaoDespacho(r.OndaID, est.autorizacaoAte, statusEfetivo, papelUSEfetivo, papelSolicitado, derefStr(r.Papel), derefStr(r.PapelAtual), derefStr(r.AutorizacaoRequerida), ""); err != nil {
			return err
		}

		paneEfetivo := pane
		if paneEfetivo == nil {
			paneEfetivo = r.PaneID
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, r.Projeto, r.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		// Conferência atômica na mesma transação quando contrato e identidade são enviados juntos.
		if p.Contrato != nil && p.Observado != nil {
			// Valida escopo (papel e rodada) contra o contrato ANTES de gravar observação/divergência!
			if p.Papel != nil && strings.TrimSpace(*p.Papel) != "" && strings.TrimSpace(p.Contrato.Papel) != "" &&
				strings.TrimSpace(*p.Papel) != strings.TrimSpace(p.Contrato.Papel) {
				return erroContrato("contrato_divergente", fmt.Sprintf("papel %q na renovação diverge do papel %q do contrato", *p.Papel, p.Contrato.Papel), "informe o mesmo papel do contrato")
			}
			if p.Rodada != nil && *p.Rodada > 0 && p.Contrato.Rodada > 0 && *p.Rodada != p.Contrato.Rodada {
				return erroContrato("contrato_divergente", fmt.Sprintf("rodada %d na renovação diverge da rodada %d do contrato", *p.Rodada, p.Contrato.Rodada), "informe a mesma rodada do contrato")
			}
			obs := *p.Observado
			if strings.TrimSpace(obs.PaneID) == "" && paneEfetivo != nil {
				obs.PaneID = *paneEfetivo
			}
			_, errNeg, errTx := s.conferirDespachoTx(ctx, tx, coord, r.ID, r.Geracao, r.OndaID, r.Projeto, r.Ref, cicloAtual, r.Classe, derefStr(r.Papel), derefStr(paneEfetivo), est.autorizacaoAte, *p.Contrato, obs)
			if errTx != nil {
				return errTx
			}
			if errNeg != nil {
				// Retorna nil para commitar a divergência persistida e devolve errNeg fora da transação.
				errDivergencia = errNeg
				return nil
			}
		}
		// Mesmo SEM StatusUS, mudar o pane ou geração após conferência positiva invalida a confirmação!
		paneEfetivoStr := ""
		if paneEfetivo != nil {
			paneEfetivoStr = *paneEfetivo
		}
		if p.StatusUS != nil {
			if paneEfetivo == nil || *paneEfetivo == "" {
				return uso("status_us exige pane_id vinculado na reserva antes de iniciar a execução", "passe pane_id na mesma renovação")
			}
			if err := s.verificarBloqueioDivergenciaUS(ctx, tx, r.Projeto, r.Ref); err != nil {
				return err
			}
			errNeg, persistiuDiv, errTx := s.verificarConferenciaReservaTx(ctx, tx, coord, r.ID, r.Geracao, r.OndaID, r.Projeto, r.Ref, cicloAtual, paneEfetivoStr, p.Papel, p.Rodada, true)
			if errTx != nil {
				return errTx
			}
			if errNeg != nil {
				if persistiuDiv {
					// Commit da invalidação de divergência antes de retornar erro ao chamador.
					errDivergencia = errNeg
					return nil
				}
				return errNeg
			}
		} else {
			errNeg, persistiuDiv, errTx := s.verificarConferenciaReservaTx(ctx, tx, coord, r.ID, r.Geracao, r.OndaID, r.Projeto, r.Ref, cicloAtual, paneEfetivoStr, p.Papel, p.Rodada, false)
			if errTx != nil {
				return errTx
			}
			if errNeg != nil {
				if persistiuDiv {
					errDivergencia = errNeg
					return nil
				}
				return errNeg
			}
		}
		if p.StatusUS != nil {
			if s.ultima >= 34 && (*p.StatusUS == "done" || est.status == "wait" && *p.StatusUS != "wait") {
				if err := validarSemEspera(ctx, tx, r.Projeto, r.Ref); err != nil {
					return err
				}
			}
			var usEspera *string
			var usRodada *int
			var usModelo, usEsforco, usModExec, usEsfExec, usModRev, usEsfRev *string
			if err := tx.QueryRowContext(ctx, `SELECT rodada, espera_motivo, modelo, esforco, modelo_executor, esforco_executor, modelo_revisor, esforco_revisor FROM us WHERE projeto = ? AND ref = ?`, r.Projeto, r.Ref).
				Scan(&usRodada, &usEspera, &usModelo, &usEsforco, &usModExec, &usEsfExec, &usModRev, &usEsfRev); err != nil {
				return err
			}
			if usEspera != nil {
				if _, err := tx.ExecContext(ctx, `UPDATE us SET espera_motivo = NULL WHERE projeto = ? AND ref = ?`, r.Projeto, r.Ref); err != nil {
					return err
				}
				if err := s.registrar(ctx, tx, evento{
					coordenador: dono,
					ondaID:      r.OndaID,
					projeto:     r.Projeto,
					ref:         r.Ref,
					tipo:        "us.espera",
					detalhe:     map[string]any{"limpou": true, "motivo_antes": *usEspera, "motivo_da_limpeza": "a US saiu de wait (" + *p.StatusUS + ")"},
				}); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE us SET status = ?, pane_id = ?, papel = COALESCE(?, papel), rodada = COALESCE(?, rodada), atualizado_em = ? WHERE projeto = ? AND ref = ?`,
				*p.StatusUS, *paneEfetivo, p.Papel, p.Rodada, agoraStr, r.Projeto, r.Ref); err != nil {
				return err
			}
			detUS := map[string]any{"status": *p.StatusUS, "pane_id": *paneEfetivo}
			// A tentativa assume o status da US: reconcilia o par genérico e o par do papel dela pela
			// autoria efetiva (decisão do mesmo produtor -> conferência com pane -> nulo), sem depender
			// de o identificador do pane mudar — preserva esforço já declarado pela mesma decisão e
			// substitui/limpa a identidade do produtor anterior mesmo com pane reutilizado (S1 e S2 R16).
			if dcRen, errDC := lerControleDespachoTx(ctx, tx, r.ID); errDC == nil {
				modConf, esfConf, _ := identidadeConferidaComPane(dcRen, r.Geracao)
				resID, resGen := r.ID, r.Geracao
				modEf, esfEf, errID := s.resolverIdentidadeTentativaTx(ctx, tx, r.Projeto, r.Ref, cicloAtual, dcRen.Papel, dcRen.Rodada, &resID, &resGen, p.Modelo, p.Esforco, modConf, esfConf, r.ID)
				if errID != nil {
					return errID
				}
				novoModExec, novoEsfExec, novoModRev, novoEsfRev := usModExec, usEsfExec, usModRev, usEsfRev
				switch dcRen.Papel {
				case "revisao":
					novoModRev, novoEsfRev = modEf, esfEf
				case "implementacao":
					novoModExec, novoEsfExec = modEf, esfEf
				}
				if _, err := tx.ExecContext(ctx, `UPDATE us SET modelo = ?, esforco = ?, modelo_executor = ?, esforco_executor = ?, modelo_revisor = ?, esforco_revisor = ? WHERE projeto = ? AND ref = ?`,
					modEf, esfEf, novoModExec, novoEsfExec, novoModRev, novoEsfRev, r.Projeto, r.Ref); err != nil {
					return err
				}
				for _, c := range []struct {
					campo         string
					antes, depois *string
				}{
					{"modelo", usModelo, modEf}, {"esforco", usEsforco, esfEf},
					{"modelo_executor", usModExec, novoModExec}, {"esforco_executor", usEsfExec, novoEsfExec},
					{"modelo_revisor", usModRev, novoModRev}, {"esforco_revisor", usEsfRev, novoEsfRev},
				} {
					if iguais(c.antes, c.depois) {
						continue
					}
					if c.depois != nil {
						detUS[c.campo] = *c.depois
					} else {
						detUS[c.campo] = nil
					}
					if c.campo == "modelo" && c.antes != nil {
						detUS["modelo_antes"] = *c.antes
					}
				}
			} else if !semLinha(errDC) {
				return errDC
			} else if p.Modelo != nil || p.Esforco != nil {
				novoMod, novoEsf := usModelo, usEsforco
				if p.Modelo != nil {
					novoMod = p.Modelo
				}
				if p.Esforco != nil {
					novoEsf = p.Esforco
				}
				novoModExec, novoEsfExec, novoModRev, novoEsfRev := usModExec, usEsfExec, usModRev, usEsfRev
				papelMod := papelDoModelo(MudancaStatus{Status: *p.StatusUS, Papel: p.Papel}, US{Status: est.status, Papel: est.papel})
				somenteLegado := usModExec == nil && usModRev == nil && usModelo != nil
				switch papelMod {
				case "implementacao":
					if somenteLegado && ((est.papel != nil && *est.papel == "revisao") || (est.papel == nil && est.status == "rev")) {
						novoModRev, novoEsfRev = usModelo, usEsforco
					}
					if p.Modelo != nil {
						novoModExec = p.Modelo
					}
					if p.Esforco != nil {
						novoEsfExec = p.Esforco
					}
				case "revisao":
					if somenteLegado && ((est.papel != nil && *est.papel == "implementacao") || (est.papel == nil && (est.status == "exec" || est.status == "done"))) {
						novoModExec, novoEsfExec = usModelo, usEsforco
					}
					if p.Modelo != nil {
						novoModRev = p.Modelo
					}
					if p.Esforco != nil {
						novoEsfRev = p.Esforco
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE us SET modelo = ?, esforco = ?, modelo_executor = ?, esforco_executor = ?, modelo_revisor = ?, esforco_revisor = ? WHERE projeto = ? AND ref = ?`,
					novoMod, novoEsf, novoModExec, novoEsfExec, novoModRev, novoEsfRev, r.Projeto, r.Ref); err != nil {
					return err
				}
				for _, c := range []struct {
					campo         string
					antes, depois *string
				}{
					{"modelo", usModelo, novoMod}, {"esforco", usEsforco, novoEsf},
					{"modelo_executor", usModExec, novoModExec}, {"esforco_executor", usEsfExec, novoEsfExec},
					{"modelo_revisor", usModRev, novoModRev}, {"esforco_revisor", usEsfRev, novoEsfRev},
				} {
					if iguais(c.antes, c.depois) {
						continue
					}
					if c.depois != nil {
						detUS[c.campo] = *c.depois
					} else {
						detUS[c.campo] = nil
					}
					if c.campo == "modelo" && c.antes != nil {
						detUS["modelo_antes"] = *c.antes
					}
				}
			}
			if est.status != *p.StatusUS {
				detUS["de"], detUS["para"] = est.status, *p.StatusUS
			}
			if p.Papel != nil && !iguais(est.papel, p.Papel) {
				detUS["papel"] = *p.Papel
			}
			if p.Rodada != nil && (usRodada == nil || *usRodada != *p.Rodada) {
				detUS["rodada"] = *p.Rodada
			}
			if err := s.registrar(ctx, tx, evento{
				coordenador: dono,
				ondaID:      r.OndaID,
				projeto:     r.Projeto,
				ref:         r.Ref,
				tipo:        "us.status",
				detalhe:     detUS,
			}); err != nil {
				return err
			}
			if p.Papel != nil && p.Rodada != nil && map[string]string{"exec": "implementacao", "rev": "revisao", "plan": "planejamento"}[*p.StatusUS] == *p.Papel {
				alvo := usAlvo{US: refs.US{Projeto: r.Projeto, Ref: r.Ref}, ondaID: r.OndaID, coordenador: dono}
				if err := s.inicioStatusTx(ctx, tx, alvo, cicloAtual, *p.Rodada, *p.Papel, r.ID, agoraStr); err != nil {
					return err
				}
			}
		}
		var paneVinculadoEm, ultimoInicioEm *string
		agoraNano := agora.Format(formatoNanoUTC)
		vinculouPane := pane != nil && (r.PaneID == nil || *r.PaneID == "")
		if vinculouPane {
			paneVinculadoEm = &agoraNano
		}
		if vinculouPane || p.StatusUS != nil {
			ultimoInicioEm = &agoraNano
		}
		venceStr := agora.Add(ttl).Format(time.RFC3339)
		if _, err := tx.ExecContext(ctx, `UPDATE reserva SET renovada_em = ?, vence_em = ?, pane_id = COALESCE(?, pane_id), pane_vinculado_em = COALESCE(pane_vinculado_em, ?), ultimo_inicio_em = COALESCE(?, ultimo_inicio_em), papel_atual = COALESCE(?, papel_atual) WHERE id = ?`,
			agoraStr, venceStr, pane, paneVinculadoEm, ultimoInicioEm, p.Papel, r.ID); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      r.OndaID,
			projeto:     r.Projeto,
			ref:         r.Ref,
			tipo:        "reserva.renovar",
			detalhe: map[string]any{
				"id":       r.ID,
				"dono":     dono,
				"geracao":  r.Geracao,
				"vence_em": venceStr,
			},
		}); err != nil {
			return err
		}
		out, err = reservaPorID(ctx, tx, r.ID)
		return err
	})
	if err != nil {
		return Reserva{}, err
	}
	if errDivergencia != nil {
		return Reserva{}, errDivergencia
	}
	return out, nil
}

// LiberarReserva libera uma reserva ativa, exigindo dono e geração válidos e comprovando que o
// pane vinculado (se houver) está realmente ocioso (ausente, done ou idle).
func (s *Store) LiberarReserva(ctx context.Context, coord *Coordenador, p PedidoLiberacao) (Reserva, error) {
	if p.ID <= 0 {
		return Reserva{}, uso("id da reserva precisa ser positivo", "")
	}
	dono := strings.TrimSpace(p.Dono)
	if dono == "" && coord != nil {
		dono = coord.Nome
	}
	dono, err := validarTextoSimples("dono", dono, 128)
	if err != nil {
		return Reserva{}, err
	}
	if p.Geracao < 1 {
		return Reserva{}, uso("geracao precisa ser 1 ou mais", "")
	}
	motivo, err := normalizarOpcional("motivo", p.Motivo, 200)
	if err != nil {
		return Reserva{}, err
	}
	verificados := map[string]PaneVerificado{}
	if p.PaneVerificado != nil && strings.TrimSpace(p.PaneVerificado.PaneID) != "" {
		verificados[strings.TrimSpace(p.PaneVerificado.PaneID)] = *p.PaneVerificado
	}

	var out Reserva
	err = s.escrever(ctx, func(tx *tx) error {
		r, err := reservaPorID(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if err := operarOnda(ctx, tx, r.OndaID); err != nil {
			return err
		}
		if r.Dono != dono || r.Geracao != p.Geracao {
			return conflito(CodigoReservaFencing,
				fmt.Sprintf("reserva %d pertence a %s (geração %d), não a %s (geração %d)", r.ID, r.Dono, r.Geracao, dono, p.Geracao),
				"somente o dono atual com a geração correta pode liberar a reserva")
		}
		if r.Estado == ReservaLiberada {
			out = r
			return nil
		}
		if r.Estado == ReservaExpirada {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d já foi expirada", r.ID), "")
		}

		agora := s.Now().UTC()
		agoraStr := agora.Format(time.RFC3339)

		// Protege contra liberação de reserva cujo despacho está em envio ou com entrega incerta (US #148).
		if err := s.verificarReservaSemEnvioPendente(ctx, tx, r.ID); err != nil {
			return err
		}

		// Só liberar capacidade realmente ociosa: TODOS os panes relevantes (na reserva e na US)
		// precisam estar comprovadamente ociosos com observação fresca e posterior ao vínculo.
		resRec, err := s.verificarOciosidadeReserva(ctx, tx, r, verificados, agora)
		if err != nil {
			return err
		}
		if resRec.incerto {
			return conflito(CodigoReconciliacaoPendente,
				fmt.Sprintf("não é possível liberar a reserva %d: %s está ativa sem pane vinculado", r.ID, r.ChaveUS),
				"reconcilie a US e o pane no Herdr antes de liberar a capacidade")
		}
		if resRec.paneAtivo != "" {
			return conflito(CodigoPaneAtivo,
				fmt.Sprintf("não é possível liberar a reserva %d: o pane %s ainda está ativo (%s)", r.ID, resRec.paneAtivo, resRec.statusAtivo),
				"encerre o agente ou aguarde o pane ficar ocioso (done/idle/ausente)")
		}
		if resRec.panePend != "" {
			return conflito(CodigoReconciliacaoPendente,
				fmt.Sprintf("não é possível liberar a reserva %d sem observação fresca e posterior ao vínculo para o pane %s no Herdr", r.ID, resRec.panePend),
				"confirme o pane no Herdr (ausente, done ou idle) com horário atual antes de liberar a capacidade")
		}

		mot := "liberada"
		if motivo != nil {
			mot = *motivo
		}
		if (mot == CodigoVariantes || mot == CodigoPRJaAprovadaMesmoSHA) && s.ultima >= 36 {
			// A compensação só se aplica antes de iniciar a execução.
			// A chave original permanece vinculada à reserva encerrada.
			var usada bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM despacho_execucao WHERE reserva_id=?)", r.ID).Scan(&usada); err != nil {
				return err
			}
			if usada || r.PaneID != nil || r.Classe != ClasseRevisor {
				return conflito(CodigoReconciliacaoPendente, "reserva de revisão já em uso", "recupere o despacho")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reserva SET estado = ?, liberada_em = ?, motivo_fim = ? WHERE id = ?`,
			ReservaLiberada, agoraStr, mot, r.ID); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      r.OndaID,
			projeto:     r.Projeto,
			ref:         r.Ref,
			tipo:        "reserva.liberar",
			detalhe: map[string]any{
				"id":      r.ID,
				"dono":    dono,
				"geracao": r.Geracao,
				"motivo":  mot,
			},
		}); err != nil {
			return err
		}
		out, err = reservaPorID(ctx, tx, r.ID)
		return err
	})
	return out, err
}

// ConferirReserva valida, sem efeitos colaterais, se (id, dono, geracao) continua sendo o detentor
// ativo e vigente da reserva (fencing check antes de retomar ou lançar trabalho).
func (s *Store) ConferirReserva(ctx context.Context, id int64, dono string, geracao int64) (Reserva, error) {
	if id <= 0 {
		return Reserva{}, uso("id da reserva precisa ser positivo", "")
	}
	dono, err := validarTextoSimples("dono", dono, 128)
	if err != nil {
		return Reserva{}, err
	}
	if geracao < 1 {
		return Reserva{}, uso("geracao precisa ser 1 ou mais", "")
	}
	var out Reserva
	err = s.ler(ctx, func(tx *tx) error {
		r, err := reservaPorID(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := verOndaID(ctx, tx, r.OndaID); err != nil {
			return err
		}
		if r.Dono != dono || r.Geracao != geracao {
			return conflito(CodigoReservaFencing,
				fmt.Sprintf("reserva %d pertence a %s (geração %d), não a %s (geração %d)", r.ID, r.Dono, r.Geracao, dono, geracao),
				"dono antigo ou geração obsoleta não pode retomar")
		}
		if r.Estado != ReservaAtiva {
			return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "faça uma nova reserva")
		}
		if r.VenceEm <= s.agora() {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "reconcilie e faça uma nova reserva")
		}
		est, err := carregarEstadoUSReserva(ctx, tx, r.Projeto, r.Ref)
		if err != nil {
			return err
		}
		if est.ondaID != r.OndaID {
			return naoEncontrado(fmt.Sprintf("%s não pertence mais à onda %d", r.ChaveUS, r.OndaID), "")
		}
		if est.encerradaEm != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d foi encerrada em %s", r.OndaID, *est.encerradaEm), "")
		}
		if est.status == "done" {
			return conflito(CodigoUSConcluida, fmt.Sprintf("%s já está em done; não é permitido confirmar novo despacho", r.ChaveUS), "libere a reserva ociosa")
		}
		if err := validarAutorizacaoDespacho(r.OndaID, est.autorizacaoAte, est.status, derefStr(est.papel), "", derefStr(r.Papel), derefStr(r.PapelAtual), derefStr(r.AutorizacaoRequerida), ""); err != nil {
			return err
		}
		out = r
		return nil
	})
	return out, err
}

// ListarReservas devolve as reservas visíveis para quem pede.
func (s *Store) ListarReservas(ctx context.Context, f FiltroReservas) ([]Reserva, error) {
	if f.Classe != "" && !contem(ClassesReserva, f.Classe) {
		return nil, uso(fmt.Sprintf("classe %q inválida", f.Classe), "use "+strings.Join(ClassesReserva, ", "))
	}
	var out []Reserva
	err := s.ler(ctx, func(tx *tx) error {
		where := []string{"TRUE"}
		var args []any
		filtro, extra := condicaoDono(ctx, "o.dono_id")
		if filtro != "" {
			where = append(where, strings.TrimPrefix(filtro, " AND "))
			args = append(args, extra...)
		}
		if f.OndaID > 0 {
			where, args = append(where, "r.onda_id = ?"), append(args, f.OndaID)
		}
		if f.US != nil {
			where, args = append(where, "r.ref = ?"), append(args, f.US.Ref)
			if f.US.Projeto != "" {
				where, args = append(where, "r.projeto = ?"), append(args, f.US.Projeto)
			}
		}
		if f.MaquinaID != nil {
			where, args = append(where, "r.maquina_id = ?"), append(args, *f.MaquinaID)
		}
		if f.Classe != "" {
			where, args = append(where, "r.classe = ?"), append(args, f.Classe)
		}
		if f.ApenasAtivas {
			where, args = append(where, "r.estado = ?"), append(args, ReservaAtiva)
		}
		rows, err := tx.QueryContext(ctx, `SELECT r.id, r.maquina_id, r.onda_id, r.projeto, r.ref, r.classe, r.papel, r.autorizacao_requerida, r.papel_atual, r.dono, r.chave_idempotente, r.geracao, r.worktree, r.pane_id, r.pane_vinculado_em, r.ultimo_inicio_em, r.estado, r.criada_em, r.renovada_em, r.vence_em, r.liberada_em, r.motivo_fim
			FROM reserva r JOIN onda o ON o.id = r.onda_id WHERE `+strings.Join(where, " AND ")+` ORDER BY r.id`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = []Reserva{}
		for rows.Next() {
			var r Reserva
			if err := rows.Scan(&r.ID, &r.MaquinaID, &r.OndaID, &r.Projeto, &r.Ref, &r.Classe, &r.Papel, &r.AutorizacaoRequerida, &r.PapelAtual, &r.Dono, &r.ChaveIdempotente, &r.Geracao, &r.Worktree, &r.PaneID, &r.PaneVinculadoEm, &r.UltimoInicioEm, &r.Estado, &r.CriadaEm, &r.RenovadaEm, &r.VenceEm, &r.LiberadaEm, &r.MotivoFim); err != nil {
				return err
			}
			r.ChaveUS = refs.US{Projeto: r.Projeto, Ref: r.Ref}.Chave()
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) resolverMaquinaCapacidade(ctx context.Context, q querier, maquinaID int64, escrita bool) (int64, error) {
	alvo := maquinaID
	if alvo < 0 {
		return 0, uso("maquina_id não pode ser negativo", "")
	}
	if alvo == 0 {
		id, err := maquinaLida(ctx, q)
		if err != nil {
			return 0, err
		}
		if id > 0 {
			alvo = id
		}
	}
	if alvo == 0 {
		return 0, nil
	}
	var dono, nome string
	err := q.QueryRowContext(ctx, `SELECT usuario_id, nome FROM maquina WHERE id = ?`, alvo).Scan(&dono, &nome)
	if semLinha(err) {
		return 0, maquinaNaoExiste()
	}
	if err != nil {
		return 0, err
	}
	if escrita {
		if !ehDono(ctx, dono) {
			if u, ok := UsuarioDoContexto(ctx); ok && u.Gerente {
				return 0, somenteComunicacao("a máquina " + nome)
			}
			return 0, maquinaNaoExiste()
		}
	} else if !ve(ctx, dono) {
		return 0, maquinaNaoExiste()
	}
	return alvo, nil
}

// CapacidadeMaquina devolve os limites, uso atual e vagas livres por classe da máquina (0 = atual).
func (s *Store) CapacidadeMaquina(ctx context.Context, maquinaID int64) (Capacidade, error) {
	var out Capacidade
	err := s.ler(ctx, func(tx *tx) error {
		alvo, err := s.resolverMaquinaCapacidade(ctx, tx, maquinaID, false)
		if err != nil {
			return err
		}
		lim, err := carregarLimites(ctx, tx, alvo)
		if err != nil {
			return err
		}
		emUso, err := contarUsoMaquina(ctx, tx, alvo)
		if err != nil {
			return err
		}
		out = Capacidade{
			MaquinaID: alvo,
			Limites:   lim,
			EmUso:     emUso,
			Livres: LimitesCapacidade{
				Executor:    max(0, lim.Executor-emUso.Executor),
				Revisor:     max(0, lim.Revisor-emUso.Revisor),
				BuildPesado: max(0, lim.BuildPesado-emUso.BuildPesado),
			},
		}
		return nil
	})
	return out, err
}

// DefinirCapacidadeMaquina ajusta os limites de capacidade por classe de uma máquina (0 = atual).
func (s *Store) DefinirCapacidadeMaquina(ctx context.Context, maquinaID int64, lim LimitesCapacidade) (Capacidade, error) {
	if lim.Executor < 0 || lim.Revisor < 0 || lim.BuildPesado < 0 {
		return Capacidade{}, uso("limites de capacidade não podem ser negativos", "")
	}
	var alvo int64
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if maquinaID == 0 {
			id, err := s.maquinaID(ctx, tx)
			if err != nil {
				return err
			}
			alvo = id
		} else {
			alvo, err = s.resolverMaquinaCapacidade(ctx, tx, maquinaID, true)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO capacidade_maquina (maquina_id, executor, revisor, build_pesado, atualizado_em)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (maquina_id) DO UPDATE SET executor = excluded.executor, revisor = excluded.revisor, build_pesado = excluded.build_pesado, atualizado_em = excluded.atualizado_em`,
			alvo, lim.Executor, lim.Revisor, lim.BuildPesado, s.agora()); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			tipo: "capacidade.definir",
			detalhe: map[string]any{
				"maquina_id":   alvo,
				"executor":     lim.Executor,
				"revisor":      lim.Revisor,
				"build_pesado": lim.BuildPesado,
			},
		})
	})
	if err != nil {
		return Capacidade{}, err
	}
	return s.CapacidadeMaquina(ctx, alvo)
}
