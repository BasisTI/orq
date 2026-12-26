package central

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func (s *Store) relogio() time.Time { return s.Now().UTC() }

func deNulo(ns sql.NullString) *string {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	v := ns.String
	return &v
}

// Tipos fechados de eventos de acompanhamento (US #149).
const (
	TipoEventoRelatorioEntregue     = "relatorio_entregue"
	TipoEventoRelatorioInvalido     = "relatorio_invalido"
	TipoEventoFimBackground         = "fim_background"
	TipoEventoWorkerParado          = "worker_parado"
	TipoEventoWorkerBloqueado       = "worker_bloqueado"
	TipoEventoPaneSumido            = "pane_sumido"
	TipoEventoPendenciaRespondida   = "pendencia_respondida"
	TipoEventoReservaProximaVencer  = "reserva_proxima_vencer"
	TipoEventoReservaVencida        = "reserva_vencida"
	TipoEventoSHAAlterado           = "sha_alterado"
	TipoEventoCIResultado           = "ci_resultado"
	TipoEventoPRMesclada            = "pr_mesclada"
	TipoEventoPRFechada             = "pr_fechada"
	TipoEventoPRReaberta            = "pr_reaberta"
	TipoEventoDependenciaSatisfeita = "dependencia_satisfeita"
	TipoEventoFonteIndisponivel     = "fonte_indisponivel"
	TipoEventoFonteRecuperada       = "fonte_recuperada"
	TipoEventoEstadoDesconhecido    = "estado_desconhecido"
)

// Origens fechadas de um evento de acompanhamento.
const (
	OrigemAcompCentral  = "central"
	OrigemAcompObsLocal = "observacao_local"
	OrigemAcompCI       = "ci"
	OrigemAcompCacheMR  = "cache_mr"
)

// Estados operacionais de espera devolvidos ao consumidor.
const (
	EsperaMudancaRelevante   = "mudanca_relevante"
	EsperaNormal             = "espera_normal"
	EsperaFonteIndisponivel  = "fonte_indisponivel"
	EsperaEstadoDesconhecido = "estado_desconhecido"
)

// Ações possíveis sugeridas (nunca aprovação automática nem merge em main).
const (
	AcaoExecutarTransicao          = "executar_transicao"
	AcaoInspecionarRelatorioInv    = "inspecionar_relatorio_invalido"
	AcaoRevalidarERetomar          = "revalidar_e_retomar"
	AcaoInspecionarOuRetomar       = "inspecionar_ou_retomar"
	AcaoDecidirAprovacaoAgy        = "decidir_aprovacao_agy"
	AcaoReconciliarPaneSumido      = "reconciliar_pane_sumido"
	AcaoLerEAplicarPendencia       = "ler_e_aplicar_pendencia"
	AcaoRenovarOuReconciliar       = "renovar_ou_reconciliar"
	AcaoRevalidarSHAOuRevisar      = "revalidar_sha_ou_revisar"
	AcaoTratarFalhaCI              = "tratar_falha_ci"
	AcaoVerificarPrecondicoes      = "verificar_precondicoes_com_parecer"
	AcaoPosMergeEDependentes       = "pos_merge_e_dependentes"
	AcaoAvaliarPRFechada           = "avaliar_pr_fechada"
	AcaoAvaliarPRReaberta          = "avaliar_pr_reaberta"
	AcaoDespacharDependente        = "despachar_dependente"
	AcaoVerificarFonteIndisponivel = "verificar_fonte_indisponivel"
	AcaoInvestigarEstadoIncerto    = "investigar_estado_desconhecido"
	AcaoIgnorarObsoleto            = "ignorar_obsoleto"
)

// Estados persistidos do produtor local por tentativa/reserva.
const (
	ObsEstadoWorking            = "working"
	ObsEstadoBackgroundAtivo    = "background_ativo"
	ObsEstadoPosBackgroundGraca = "pos_background_graca"
	ObsEstadoOcioso             = "ocioso"
	ObsEstadoParado             = "parado"
	ObsEstadoBloqueado          = "bloqueado"
	ObsEstadoPaneSumido         = "pane_sumido"
	ObsEstadoEsperaDecisao      = "espera_decisao"
	ObsEstadoEntregaTardia      = "entrega_tardia"
	ObsEstadoDesconhecido       = "estado_desconhecido"
	ObsEstadoFonteIndisponivel  = "fonte_indisponivel"
)

// LimiteEventosAcompanhamentoPadrao e Max limitam a paginação por lote.
const (
	LimiteEventosAcompanhamentoPadrao = 50
	LimiteEventosAcompanhamentoMax    = 200
	MargemReservaVencerPadrao         = 5 * time.Minute
	LeaseTitularCursorPadrao          = 45 * time.Second
)

// tiposObservacaoLocalPermitidos delimita estritamente quais tipos o produtor local pode submeter.
// Fatos centrais (pr_mesclada, pendencia_respondida, ci_resultado, sha_alterado, reservas, etc.)
// são produzidos EXCLUSIVAMENTE pela Store.
var tiposObservacaoLocalPermitidos = map[string]bool{
	TipoEventoRelatorioEntregue:  true,
	TipoEventoRelatorioInvalido:  true,
	TipoEventoFimBackground:      true,
	TipoEventoWorkerParado:       true,
	TipoEventoWorkerBloqueado:    true,
	TipoEventoPaneSumido:         true,
	TipoEventoFonteIndisponivel:  true,
	TipoEventoFonteRecuperada:    true,
	TipoEventoEstadoDesconhecido: true,
}

// EventoAcompanhamento representa uma mudança relevante persistida no feed ordenado.
type EventoAcompanhamento struct {
	Seq             int64          `json:"seq"`
	EventoUID       string         `json:"evento_uid"`
	GeracaoHistoria string         `json:"geracao_historia"`
	OndaID          int64          `json:"onda_id"`
	Projeto         string         `json:"projeto,omitempty"`
	Ref             int            `json:"ref,omitempty"`
	US              string         `json:"us,omitempty"`
	Ciclo           int            `json:"ciclo,omitempty"`
	Rodada          int            `json:"rodada,omitempty"`
	Tipo            string         `json:"tipo"`
	OrigemTipo      string         `json:"origem_tipo"`
	Evidencia       map[string]any `json:"evidencia"`
	AcaoPossivel    string         `json:"acao_possivel"`
	Obsoleto        bool           `json:"obsoleto,omitempty"`
	MotivoObsoleto  string         `json:"motivo_obsoleto,omitempty"`
	OcorridoEm      string         `json:"ocorrido_em"`
	RegistradoEm    string         `json:"registrado_em"`
	MaquinaID       int64          `json:"maquina_id,omitempty"`
}

// EvidenciaObservacaoLocal é o contrato fechado e sanitizado aceito de produtores locais.
// Nunca transporta caminhos locais brutos, comandos de shell, sessão bruta, texto livre ou segredos.
type EvidenciaObservacaoLocal struct {
	ModificadoEm   string `json:"modificado_em,omitempty"`
	SomenteMetrica bool   `json:"somente_metrica,omitempty"`
	// Identidade de artefato/relatório (hashes e metadados verificáveis)
	RelatorioHash      string `json:"relatorio_hash,omitempty"`
	RelatorioPapel     string `json:"relatorio_papel,omitempty"`
	RelatorioVeredito  string `json:"relatorio_veredito,omitempty"`
	AchadosBloqueantes *int   `json:"achados_bloqueantes,omitempty"`
	AchadosSerios      *int   `json:"achados_serios,omitempty"`
	AchadosMenores     *int   `json:"achados_menores,omitempty"`
	SHAAlvo            string `json:"sha_alvo,omitempty"`
	PRURL              string `json:"pr_url,omitempty"`
	VersaoEntrega      int    `json:"versao_entrega,omitempty"`
	EntregaTardia      bool   `json:"entrega_tardia,omitempty"`
	MotivoCodigo       string `json:"motivo_codigo,omitempty"`
	// Estado do worker / background / fonte
	EstadoAgente        string `json:"estado_agente,omitempty"`
	ComFilhos           *bool  `json:"com_filhos,omitempty"`
	QtdFilhos           *int   `json:"qtd_filhos,omitempty"`
	DuracaoParadoS      *int64 `json:"duracao_parado_s,omitempty"`
	FimTestesEm         string `json:"fim_testes_em,omitempty"`
	Fonte               string `json:"fonte,omitempty"`
	FalhasConsecutivas  *int   `json:"falhas_consecutivas,omitempty"`
	UltimaLeituraValida string `json:"ultima_leitura_valida,omitempty"`
	ClassificacaoAgy    string `json:"classificacao_agy,omitempty"` // aprova_candidato | decisao | desconhecido
	OcorrenciaID        string `json:"ocorrencia_id,omitempty"`     // identificador opaco da ocorrência local (ex. hash/epoch)
}

// EstadoObservacaoLocal persiste o acompanhamento por tentativa na Store para sobreviver a reinícios
// (inclusive durante a janela de graça pós-background).
type EstadoObservacaoLocal struct {
	PaneObservado    string  `json:"pane_observado,omitempty"`
	SessaoObservada  string  `json:"sessao_observada,omitempty"`
	MaquinaID        int64   `json:"maquina_id"`
	OndaID           int64   `json:"onda_id"`
	Projeto          string  `json:"projeto"`
	Ref              int     `json:"ref"`
	Ciclo            int     `json:"ciclo"`
	Rodada           int     `json:"rodada"`
	Papel            string  `json:"papel"`
	ReservaID        int64   `json:"reserva_id"`
	ReservaGeracao   int64   `json:"reserva_geracao"`
	EstadoObservado  string  `json:"estado_observado"`
	ComFilhos        bool    `json:"com_filhos"`
	ParadoDesde      *string `json:"parado_desde,omitempty"`
	PosBGDesde       *string `json:"pos_bg_desde,omitempty"`
	FimTestesEm      *string `json:"fim_testes_em,omitempty"`
	FalhasEstado     int     `json:"falhas_estado"`
	FalhasFilhos     int     `json:"falhas_filhos"`
	AlertaSuperadoEm *string `json:"alerta_superado_em,omitempty"`
	RelatorioHash    *string `json:"relatorio_hash,omitempty"`
	AtualizadoEm     string  `json:"atualizado_em,omitempty"`
}

// ObservacaoLocalAcompanhamento é o pedido tipado que um produtor local (daemon) envia à Store.
type ObservacaoLocalAcompanhamento struct {
	OndaID         int64                    `json:"onda_id"`
	US             *refs.US                 `json:"us,omitempty"`
	Ciclo          int                      `json:"ciclo,omitempty"`
	Rodada         int                      `json:"rodada,omitempty"`
	Papel          string                   `json:"papel,omitempty"`
	ReservaID      int64                    `json:"reserva_id,omitempty"`
	ReservaGeracao int64                    `json:"reserva_geracao,omitempty"`
	DespachoID     int64                    `json:"despacho_id,omitempty"`
	SessaoID       string                   `json:"sessao_id,omitempty"`
	Tipo           string                   `json:"tipo"`
	OcorridoEm     string                   `json:"ocorrido_em,omitempty"`
	Evidencia      EvidenciaObservacaoLocal `json:"evidencia"`
	EstadoLocal    *EstadoObservacaoLocal   `json:"estado_local,omitempty"`
}

// SaudeFonteAcompanhamento descreve a saúde de uma fonte específica no recorte consultado.
type SaudeFonteAcompanhamento struct {
	Fonte               string  `json:"fonte"`
	Status              string  `json:"status"` // saudavel | indisponivel | desconhecido | cobertura_ausente
	US                  string  `json:"us,omitempty"`
	CodigoErro          string  `json:"codigo_erro,omitempty"`
	Mensagem            string  `json:"mensagem,omitempty"`
	AtualizadoEm        *string `json:"atualizado_em,omitempty"`
	IdadeS              *int64  `json:"idade_s,omitempty"`
	Vencido             bool    `json:"vencido,omitempty"`
	DaemonVersaoAPI     int     `json:"daemon_versao_api,omitempty"`
	CoberturaObservacao bool    `json:"cobertura_observacao"`
}

// PedidoConsultaAcompanhamento define os parâmetros de leitura de eventos e estado de espera.
type PedidoConsultaAcompanhamento struct {
	Consumidor         string   `json:"consumidor"`
	OndaID             int64    `json:"onda_id,omitempty"`
	US                 *refs.US `json:"us,omitempty"`
	Ciclo              int      `json:"ciclo,omitempty"`
	DesdeSeq           *int64   `json:"desde_seq,omitempty"`
	GeracaoHistoria    string   `json:"geracao_historia,omitempty"`
	Limite             int      `json:"limite,omitempty"`
	OferecerLote       bool     `json:"oferecer_lote,omitempty"`
	Titular            string   `json:"titular,omitempty"`
	Exclusivo          bool     `json:"exclusivo,omitempty"`
	IncluirObsoletos   bool     `json:"incluir_obsoletos,omitempty"`
	VerificarReservas  bool     `json:"verificar_reservas,omitempty"`
	MargemReservaS     int      `json:"margem_reserva_s,omitempty"`
	SomenteLeituraPura bool     `json:"somente_leitura_pura,omitempty"`
}

// ResumoReconciliadoAcompanhamento traz a fotografia compacta no marco superior quando há
// reconciliação (troca de história, cursor novo ou lacuna).
type ResumoReconciliadoAcompanhamento struct {
	MarcoSuperiorSeq  int64          `json:"marco_superior_seq"`
	ProximaAcao       AcaoContexto   `json:"proxima_acao"`
	PendenciasAbertas int            `json:"pendencias_abertas"`
	PendenciasResp    int            `json:"pendencias_respondidas"`
	ReservasAtivas    int            `json:"reservas_ativas"`
	ReservasVencidas  int            `json:"reservas_vencidas"`
	USPorStatus       map[string]int `json:"us_por_status"`
}

// RespostaAcompanhamento é o retorno estruturado do acompanhamento orientado a eventos.
type RespostaAcompanhamento struct {
	Versao                  int                               `json:"versao"`
	GeracaoHistoria         string                            `json:"geracao_historia"`
	OndaID                  int64                             `json:"onda_id"`
	EscopoTipo              string                            `json:"escopo_tipo"` // onda | us
	US                      string                            `json:"us,omitempty"`
	EstadoEspera            string                            `json:"estado_espera"`
	CursorConfirmado        int64                             `json:"cursor_confirmado"`
	OferecidoAteSeq         int64                             `json:"oferecido_ate_seq"`
	LoteID                  string                            `json:"lote_id,omitempty"`
	MaxSeqAtual             int64                             `json:"max_seq_atual"`
	TemMais                 bool                              `json:"tem_mais"`
	ReconciliacaoNecessaria bool                              `json:"reconciliacao_necessaria"`
	LacunaHistorico         bool                              `json:"lacuna_historico"`
	MotivoReconciliacao     string                            `json:"motivo_reconciliacao,omitempty"`
	Eventos                 []EventoAcompanhamento            `json:"eventos"`
	SaudeFontes             []SaudeFonteAcompanhamento        `json:"saude_fontes"`
	Permissoes              PermissoesContexto                `json:"permissoes"`
	ResumoReconciliado      *ResumoReconciliadoAcompanhamento `json:"resumo_reconciliado,omitempty"`
}

// PedidoConfirmacaoCursor confirma explicitamente um prefixo oferecido e processado.
type PedidoConfirmacaoCursor struct {
	Consumidor      string   `json:"consumidor"`
	OndaID          int64    `json:"onda_id,omitempty"`
	US              *refs.US `json:"us,omitempty"`
	Ciclo           int      `json:"ciclo,omitempty"`
	GeracaoHistoria string   `json:"geracao_historia"`
	EsperadoSeq     int64    `json:"esperado_seq"`
	ConfirmarSeq    int64    `json:"confirmar_seq"`
	LoteID          string   `json:"lote_id"`
	Titular         string   `json:"titular,omitempty"`
}

// ResultadoConfirmacaoCursor devolve o resultado idempotente da confirmação do cursor.
type ResultadoConfirmacaoCursor struct {
	Alterado        bool   `json:"alterado"`
	GeracaoHistoria string `json:"geracao_historia"`
	UltimoSeq       int64  `json:"ultimo_seq"`
	OferecidoAteSeq int64  `json:"oferecido_ate_seq"`
	GeracaoCursor   int64  `json:"geracao_cursor"`
}

// AmostraMetricaAcompanhamento registra custos internos e latência com deduplicação por amostra.
type AmostraMetricaAcompanhamento struct {
	ChaveAmostra         string   `json:"chave_amostra"`
	OndaID               int64    `json:"onda_id"`
	US                   *refs.US `json:"us,omitempty"`
	Origem               string   `json:"origem"` // daemon | consumidor | enriquecedor | ci_observador | adaptador
	ChamadasForjaGitHub  int64    `json:"chamadas_forja_github,omitempty"`
	ChamadasForjaGitLab  int64    `json:"chamadas_forja_gitlab,omitempty"`
	ChamadasHerdr        int64    `json:"chamadas_herdr,omitempty"`
	ChamadasCacheEmDia   int64    `json:"chamadas_cache_em_dia,omitempty"`
	LatenciaObsMS        *int64   `json:"latencia_obs_ms,omitempty"`
	LatenciaEntregaMS    *int64   `json:"latencia_entrega_ms,omitempty"`
	EventosEmitidos      int64    `json:"eventos_emitidos,omitempty"`
	EventosDeduplicados  int64    `json:"eventos_deduplicados,omitempty"`
	EventosReapresentado int64    `json:"eventos_reapresentados,omitempty"`
	EventosPerdidos      int64    `json:"eventos_perdidos,omitempty"`
}

// FiltroMetricasAcompanhamento filtra a consulta de métricas internas de acompanhamento.
type FiltroMetricasAcompanhamento struct {
	OndaID int64    `json:"onda_id"`
	US     *refs.US `json:"us,omitempty"`
}

// ResumoMetricasAcompanhamento agrega custos internos, latências e perdas por onda/US.
type ResumoMetricasAcompanhamento struct {
	OndaID                 int64  `json:"onda_id"`
	Amostras               int    `json:"amostras"`
	ChamadasForjaGitHub    int64  `json:"chamadas_forja_github"`
	ChamadasForjaGitLab    int64  `json:"chamadas_forja_gitlab"`
	ChamadasHerdr          int64  `json:"chamadas_herdr"`
	ChamadasCacheEmDia     int64  `json:"chamadas_cache_em_dia"`
	EventosEmitidos        int64  `json:"eventos_emitidos"`
	EventosDeduplicados    int64  `json:"eventos_deduplicados"`
	EventosReapresentados  int64  `json:"eventos_reapresentados"`
	EventosPerdidos        int64  `json:"eventos_perdidos"`
	AmostrasLatenciaObs    int    `json:"amostras_latencia_obs"`
	LatenciaObsP50MS       *int64 `json:"latencia_obs_p50_ms"`
	LatenciaObsP90MS       *int64 `json:"latencia_obs_p90_ms"`
	LatenciaObsMaxMS       *int64 `json:"latencia_obs_max_ms"`
	AmostrasLatenciaEntreg int    `json:"amostras_latencia_entrega"`
	LatenciaEntregaP50MS   *int64 `json:"latencia_entrega_p50_ms"`
	LatenciaEntregaP90MS   *int64 `json:"latencia_entrega_p90_ms"`
	LatenciaEntregaMaxMS   *int64 `json:"latencia_entrega_max_ms"`
}

// notificadorAcompanhamento acorda esperas longas em memória sem reter conexões de banco.
type notificadorAcompanhamento struct {
	mu       sync.Mutex
	ouvintes map[chan struct{}]struct{}
}

func (n *notificadorAcompanhamento) inscrever() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	if n.ouvintes == nil {
		n.ouvintes = map[chan struct{}]struct{}{}
	}
	n.ouvintes[ch] = struct{}{}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		delete(n.ouvintes, ch)
		n.mu.Unlock()
	}
}

func (n *notificadorAcompanhamento) acordar() {
	n.mu.Lock()
	for ch := range n.ouvintes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	n.mu.Unlock()
}

// InscreverAcompanhamento registra um canal acordado quando novos eventos de acompanhamento
// são gravados nesta instância da Store (usado pelo long-polling do api.Servidor).
func (s *Store) InscreverAcompanhamento() (<-chan struct{}, func()) {
	return s.acompNotif.inscrever()
}

func gerarTokenHistoria() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("hist-%d", time.Now().UnixNano())
	}
	return "hist-" + hex.EncodeToString(b[:])
}

func gerarLoteID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("lote-%d", time.Now().UnixNano())
	}
	return "lote-" + hex.EncodeToString(b[:])
}

func calcularEventoUID(historia, chaveDedup string) string {
	h := sha256.Sum256([]byte(historia + "\x00" + chaveDedup))
	return "ev-" + hex.EncodeToString(h[:16])
}

func (s *Store) obterOuCriarHistoriaTx(ctx context.Context, tx *tx) (string, error) {
	var hist string
	err := tx.QueryRowContext(ctx, `SELECT geracao_historia FROM acompanhamento_historia WHERE id = 1`).Scan(&hist)
	if err == nil && strings.TrimSpace(hist) != "" {
		return hist, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	agora := s.agora()
	hist = gerarTokenHistoria()
	if _, err := tx.ExecContext(ctx, `INSERT INTO acompanhamento_historia (id, geracao_historia, criada_em, atualizada_em)
		VALUES (1, ?, ?, ?) ON CONFLICT (id) DO NOTHING`, hist, agora, agora); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, `SELECT geracao_historia FROM acompanhamento_historia WHERE id = 1`).Scan(&hist); err != nil {
		return "", err
	}
	return hist, nil
}

func obterHistoriaLeituraTx(ctx context.Context, tx *tx) (string, error) {
	var hist string
	err := tx.QueryRowContext(ctx, `SELECT geracao_historia FROM acompanhamento_historia WHERE id = 1`).Scan(&hist)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hist, err
}

// RenovarHistoriaAcompanhamento renova o marcador de história da tabela acompanhamento_historia.
// Restrito ao procedimento administrativo local de restauração (sem usuário remoto no contexto;
// nunca exposto como RPC para usuários comuns — B3).
func (s *Store) RenovarHistoriaAcompanhamento(ctx context.Context) (string, error) {
	if _, autenticado := UsuarioDoContexto(ctx); autenticado {
		return "", conflito("operacao_administrativa_restrita",
			"renovar história de acompanhamento é exclusivo do procedimento administrativo local de restauração",
			"execute a renovação somente no servidor/processo administrativo de restauração")
	}
	var nova string
	err := s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		nova = gerarTokenHistoria()
		_, err := tx.ExecContext(ctx, `INSERT INTO acompanhamento_historia (id, geracao_historia, criada_em, atualizada_em)
			VALUES (1, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET geracao_historia = EXCLUDED.geracao_historia, atualizada_em = EXCLUDED.atualizada_em`,
			nova, agora, agora)
		return err
	})
	if err == nil {
		s.acompNotif.acordar()
	}
	return nova, err
}

type novoEventoAcomp struct {
	chaveDedup   string
	ondaID       int64
	projeto      string
	ref          int
	ciclo        int
	rodada       int
	tipo         string
	origemTipo   string
	evidencia    map[string]any
	acaoPossivel string
	ocorridoEm   string
	maquinaID    int64
}

func (s *Store) emitirEventoAcompanhamentoTx(ctx context.Context, tx *tx, n novoEventoAcomp) (EventoAcompanhamento, bool, error) {
	hist, err := s.obterOuCriarHistoriaTx(ctx, tx)
	if err != nil {
		return EventoAcompanhamento{}, false, err
	}
	agora := s.agora()
	ocorrido := strings.TrimSpace(n.ocorridoEm)
	if ocorrido == "" {
		ocorrido = agora
	}
	evMap := n.evidencia
	if evMap == nil {
		evMap = map[string]any{}
	}
	evBytes, err := json.Marshal(evMap)
	if err != nil {
		return EventoAcompanhamento{}, false, err
	}
	uid := calcularEventoUID(hist, n.chaveDedup)
	var seq int64
	err = tx.QueryRowContext(ctx, `INSERT INTO acompanhamento_evento
		(evento_uid, chave_dedup, geracao_historia, onda_id, projeto, ref, ciclo, rodada, tipo, origem_tipo, evidencia_json, acao_possivel, ocorrido_em, registrado_em, maquina_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (chave_dedup) DO NOTHING
		RETURNING seq`,
		uid, n.chaveDedup, hist, n.ondaID, n.projeto, n.ref, n.ciclo, n.rodada, n.tipo, n.origemTipo, string(evBytes), n.acaoPossivel, ocorrido, agora, n.maquinaID).Scan(&seq)
	novo := true
	if errors.Is(err, sql.ErrNoRows) {
		novo = false
		var evJSON string
		if err2 := tx.QueryRowContext(ctx, `SELECT seq, evento_uid, geracao_historia, evidencia_json, acao_possivel, ocorrido_em, registrado_em, maquina_id
			FROM acompanhamento_evento WHERE chave_dedup = ?`, n.chaveDedup).Scan(
			&seq, &uid, &hist, &evJSON, &n.acaoPossivel, &ocorrido, &agora, &n.maquinaID); err2 != nil {
			return EventoAcompanhamento{}, false, err2
		}
		evMap = map[string]any{}
		_ = json.Unmarshal([]byte(evJSON), &evMap)
	} else if err != nil {
		return EventoAcompanhamento{}, false, err
	}
	ev := EventoAcompanhamento{
		Seq:             seq,
		EventoUID:       uid,
		GeracaoHistoria: hist,
		OndaID:          n.ondaID,
		Projeto:         n.projeto,
		Ref:             n.ref,
		Ciclo:           n.ciclo,
		Rodada:          n.rodada,
		Tipo:            n.tipo,
		OrigemTipo:      n.origemTipo,
		Evidencia:       evMap,
		AcaoPossivel:    n.acaoPossivel,
		OcorridoEm:      ocorrido,
		RegistradoEm:    agora,
		MaquinaID:       n.maquinaID,
	}
	if ev.Projeto != "" && ev.Ref > 0 {
		ev.US = refs.US{Projeto: ev.Projeto, Ref: ev.Ref}.Chave()
	}
	if novo {
		tx.acordarAcomp = true
	}
	return ev, novo, nil
}

func validarHexSHA(sha string, exigir40 bool) bool {
	s := strings.TrimSpace(sha)
	if exigir40 && len(s) != 40 {
		return false
	}
	if !exigir40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func usoAcomp(causa string) error {
	return uso(causa, "revise os parâmetros do acompanhamento")
}

// CodigoReservaNaoAtiva é o conflito de uma entrega cuja reserva já foi liberada ou expirou (B6 R5).
const CodigoReservaNaoAtiva = "reserva_nao_ativa"

// MotivoResultadoDivergenteTentativa marca o relatório que substituiu, na mesma tentativa, a
// entrega já registrada (B6 R5). Gera relatorio_invalido para inspeção, nunca nova transição.
const MotivoResultadoDivergenteTentativa = "resultado_divergente_na_tentativa"

// CodigoRelatorioDivergeVigente é o conflito da transição que tenta aplicar um relatório diferente
// do resultado vigente registrado pelo acompanhamento para a mesma tentativa (B6 R5).
const CodigoRelatorioDivergeVigente = "relatorio_diverge_do_resultado_vigente"

// validarRelatorioVigenteTentativaTx garante, dentro da transação da transição, que o relatório
// aplicado corresponde ao resultado vigente já registrado pelo acompanhamento para a mesma
// tentativa (reserva/geração, versão, rodada, PR e SHA). Sem evento vigente para a tentativa,
// preserva o fluxo sem produtor local; havendo evento, hash, veredito e contagens precisam bater.
func validarRelatorioVigenteTentativaTx(ctx context.Context, tx *tx, ondaID int64, projeto string, ref, ciclo, rodada, versao int, prURL, sha, relatorioHash, veredito string, reservaID, geracao *int64, achados *AchadosRevisao) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT seq, evidencia_json FROM acompanhamento_evento
		WHERE onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
		  AND tipo = ?
		ORDER BY seq ASC`, ondaID, projeto, ref, ciclo, rodada, TipoEventoRelatorioEntregue)
	if err != nil {
		return err
	}
	defer rows.Close()
	num := func(m map[string]any, k string) (int64, bool) {
		switch v := m[k].(type) {
		case float64:
			return int64(v), true
		case int64:
			return v, true
		case int:
			return int64(v), true
		case json.Number:
			n, err := v.Int64()
			return n, err == nil
		}
		return 0, false
	}
	str := func(m map[string]any, k string) string {
		s, _ := m[k].(string)
		return strings.TrimSpace(s)
	}
	alvoRes := int64(0)
	if reservaID != nil && *reservaID > 0 {
		alvoRes = *reservaID
	}
	alvoGer := int64(0)
	if geracao != nil && *geracao > 0 {
		alvoGer = *geracao
	}
	for rows.Next() {
		var seq int64
		var raw string
		if err := rows.Scan(&seq, &raw); err != nil {
			return err
		}
		ev := map[string]any{}
		if json.Unmarshal([]byte(raw), &ev) != nil {
			continue
		}
		if ev["somente_metrica"] == true {
			continue
		}

		if str(ev, "relatorio_papel") != "revisao" {
			continue
		}
		r, okRes := num(ev, "reserva_id")
		if !okRes || r <= 0 || alvoRes <= 0 || r != alvoRes {
			continue
		}
		if g, okGer := num(ev, "reserva_geracao"); okGer && g > 0 {
			if alvoGer > 0 && g != alvoGer {
				continue
			}
		} else if alvoGer > 0 {
			continue
		}
		if v, okVer := num(ev, "versao_entrega"); okVer && v > 0 && int(v) != versao {
			continue
		}
		if evPR := str(ev, "pr_url"); evPR != "" && !mesmaPRObservada(evPR, prURL) {
			continue
		}
		if evSHA := str(ev, "sha_alvo"); evSHA != "" && !strings.EqualFold(evSHA, strings.TrimSpace(sha)) {
			continue
		}
		// Evento vigente da mesma tentativa/PR/SHA/versão encontrado: exige o mesmo resultado.
		hashVigente := str(ev, "relatorio_hash")
		if strings.TrimSpace(relatorioHash) == "" || !strings.EqualFold(hashVigente, strings.TrimSpace(relatorioHash)) {
			return conflito(CodigoRelatorioDivergeVigente,
				fmt.Sprintf("relatório (hash %q) diverge do resultado vigente registrado pelo acompanhamento (hash %q) para a tentativa da reserva %d", strings.TrimSpace(relatorioHash), hashVigente, r),
				"aplique exatamente o resultado vigente da tentativa ou abra nova entrega")
		}
		if vEv := strings.ToLower(str(ev, "relatorio_veredito")); vEv != "" && !strings.EqualFold(vEv, strings.TrimSpace(veredito)) {
			return conflito(CodigoRelatorioDivergeVigente,
				fmt.Sprintf("veredito %q diverge do resultado vigente %q registrado pelo acompanhamento para a tentativa", veredito, vEv),
				"aplique exatamente o resultado vigente da tentativa")
		}
		if achados != nil {
			if b, ok := num(ev, "achados_bloqueantes"); ok && int(b) != achados.Bloqueante {
				return conflito(CodigoRelatorioDivergeVigente,
					fmt.Sprintf("contagem de bloqueantes %d diverge do resultado vigente %d registrado pelo acompanhamento", achados.Bloqueante, b),
					"preserve as contagens vigentes do parecer")
			}
			if s, ok := num(ev, "achados_serios"); ok && int(s) != achados.Serio {
				return conflito(CodigoRelatorioDivergeVigente,
					fmt.Sprintf("contagem de sérios %d diverge do resultado vigente %d registrado pelo acompanhamento", achados.Serio, s),
					"preserve as contagens vigentes do parecer")
			}
			if m, ok := num(ev, "achados_menores"); ok && int(m) != achados.Menor {
				return conflito(CodigoRelatorioDivergeVigente,
					fmt.Sprintf("contagem de menores %d diverge do resultado vigente %d registrado pelo acompanhamento", achados.Menor, m),
					"preserve as contagens vigentes do parecer")
			}
		}
	}
	return rows.Err()
}

// NormalizarVereditoRevisao converte e valida o veredito de um relatório de revisão para a
// representação canônica compartilhada entre extrator, adaptador, Store e a transição da #148
// (S2 R5): aprovada, devolvida, bloqueada ou falhou. "com achados" e "reprovada" chegam como
// devolvida, que é o resultado que a transição aplica. Rejeita valores truncados (ex.: "com").
func NormalizarVereditoRevisao(bruto string) (string, bool) {
	return VereditoTransicaoRevisao(bruto)
}

func sanitizarEvidenciaLocal(ev EvidenciaObservacaoLocal) (map[string]any, error) {
	m := map[string]any{}
	if ev.ModificadoEm != "" {
		t, err := time.Parse(time.RFC3339, ev.ModificadoEm)
		if err != nil {
			return nil, usoAcomp("modificado_em inválido")
		}
		m["modificado_em"] = t.UTC().Format(time.RFC3339)
	}
	if ev.SomenteMetrica {
		m["somente_metrica"] = true
	}
	if ev.RelatorioHash != "" {
		if !validarHexSHA(ev.RelatorioHash, false) {
			return nil, usoAcomp("relatorio_hash deve ser SHA-256 hexadecimal de 64 caracteres")
		}
		m["relatorio_hash"] = strings.ToLower(ev.RelatorioHash)
	}
	if ev.RelatorioPapel != "" {
		if ev.RelatorioPapel != "planejamento" && ev.RelatorioPapel != "implementacao" && ev.RelatorioPapel != "revisao" {
			return nil, usoAcomp("relatorio_papel inválido")
		}
		m["relatorio_papel"] = ev.RelatorioPapel
	}
	if ev.RelatorioVeredito != "" {
		v, ok := NormalizarVereditoRevisao(ev.RelatorioVeredito)
		if !ok {
			return nil, usoAcomp(fmt.Sprintf("relatorio_veredito %q inválido; use veredito canônico (aprovada, devolvida, bloqueada, falhou)", ev.RelatorioVeredito))
		}
		// S2: aprovação com achados bloqueantes ou sérios > 0 é contradição proibida.
		if v == "aprovada" && ((ev.AchadosBloqueantes != nil && *ev.AchadosBloqueantes > 0) || (ev.AchadosSerios != nil && *ev.AchadosSerios > 0)) {
			return nil, usoAcomp("relatorio_veredito 'aprovada' contradiz achados bloqueantes/sérios > 0")
		}
		m["relatorio_veredito"] = v
	}
	if ev.AchadosBloqueantes != nil {
		m["achados_bloqueantes"] = *ev.AchadosBloqueantes
	}
	if ev.AchadosSerios != nil {
		m["achados_serios"] = *ev.AchadosSerios
	}
	if ev.AchadosMenores != nil {
		m["achados_menores"] = *ev.AchadosMenores
	}
	if ev.SHAAlvo != "" {
		if !validarHexSHA(ev.SHAAlvo, true) {
			return nil, usoAcomp("sha_alvo deve ser um SHA integral de 40 caracteres hexadecimais")
		}
		m["sha_alvo"] = strings.ToLower(ev.SHAAlvo)
	}
	if ev.PRURL != "" {
		if !strings.HasPrefix(ev.PRURL, "http://") && !strings.HasPrefix(ev.PRURL, "https://") {
			return nil, usoAcomp("pr_url deve ser URL HTTP(S) válida")
		}
		// O evento expõe a rota da forja. A identidade para comparação
		// não é uma URL de acesso nem a chave do cache de MR.
		mr, err := refs.ParseMR(ev.PRURL)
		if err != nil {
			return nil, usoAcomp("pr_url deve identificar uma PR ou MR válida")
		}
		m["pr_url"] = textoGuardavel(mr.URL)
	}
	if ev.VersaoEntrega > 0 {
		m["versao_entrega"] = ev.VersaoEntrega
	}
	if ev.EntregaTardia {
		m["entrega_tardia"] = true
	}
	if ev.MotivoCodigo != "" {
		c := strings.TrimSpace(ev.MotivoCodigo)
		if len(c) > 64 || strings.ContainsAny(c, "\n\r\t /\\") {
			return nil, usoAcomp("motivo_codigo deve ser identificador curto sem espaços")
		}
		m["motivo_codigo"] = c
	}
	if ev.EstadoAgente != "" {
		st := strings.TrimSpace(ev.EstadoAgente)
		switch st {
		case "working", "idle", "blocked", "done", "sumiu", "desconhecido", "erro":
			m["estado_agente"] = st
		default:
			return nil, usoAcomp("estado_agente inválido")
		}
	}
	if ev.ComFilhos != nil {
		m["com_filhos"] = *ev.ComFilhos
	}
	if ev.QtdFilhos != nil {
		m["qtd_filhos"] = *ev.QtdFilhos
	}
	if ev.DuracaoParadoS != nil {
		m["duracao_parado_s"] = *ev.DuracaoParadoS
	}
	if ev.FimTestesEm != "" {
		fim, err := time.Parse(time.RFC3339, ev.FimTestesEm)
		if err != nil {
			return nil, usoAcomp("fim_testes_em deve estar em RFC 3339 UTC")
		}
		m["fim_testes_em"] = fim.UTC().Format(time.RFC3339)
	}
	if ev.Fonte != "" {
		switch ev.Fonte {
		case FonteHerdr, FonteMR, FonteTaiga, "ci", "servidor", "relatorio":
			m["fonte"] = ev.Fonte
		default:
			return nil, usoAcomp("fonte inválida")
		}
	}
	if ev.FalhasConsecutivas != nil {
		m["falhas_consecutivas"] = *ev.FalhasConsecutivas
	}
	if ev.UltimaLeituraValida != "" {
		if _, err := time.Parse(time.RFC3339, ev.UltimaLeituraValida); err != nil {
			return nil, usoAcomp("ultima_leitura_valida deve estar em RFC 3339 UTC")
		}
		m["ultima_leitura_valida"] = ev.UltimaLeituraValida
	}
	if ev.ClassificacaoAgy != "" {
		switch ev.ClassificacaoAgy {
		case "aprova_candidato", "decisao", "desconhecido":
			m["classificacao_agy"] = ev.ClassificacaoAgy
		default:
			return nil, usoAcomp("classificacao_agy inválida")
		}
	}
	if ev.OcorrenciaID != "" {
		id := strings.TrimSpace(ev.OcorrenciaID)
		if len(id) > 80 || strings.ContainsAny(id, "\n\r\t /\\") {
			return nil, usoAcomp("ocorrencia_id deve ser identificador opaco sem espaços")
		}
		m["ocorrencia_id"] = id
	}
	return m, nil
}

func acaoParaObservacaoLocal(tipo string, ev EvidenciaObservacaoLocal) string {
	switch tipo {
	case TipoEventoRelatorioEntregue:
		return AcaoExecutarTransicao
	case TipoEventoRelatorioInvalido:
		return AcaoInspecionarRelatorioInv
	case TipoEventoFimBackground:
		return AcaoRevalidarERetomar
	case TipoEventoWorkerParado:
		return AcaoInspecionarOuRetomar
	case TipoEventoWorkerBloqueado:
		if ev.ClassificacaoAgy != "" {
			return AcaoDecidirAprovacaoAgy
		}
		return AcaoInspecionarOuRetomar
	case TipoEventoPaneSumido:
		return AcaoReconciliarPaneSumido
	case TipoEventoFonteIndisponivel:
		return AcaoVerificarFonteIndisponivel
	case TipoEventoFonteRecuperada:
		return ""
	case TipoEventoEstadoDesconhecido:
		return AcaoInvestigarEstadoIncerto
	default:
		return ""
	}
}

// identidadePRSQL recebe apenas expressões SQL fixas sobre rotas de ParseMR.
// Espelha refs.IdentidadePR nos joins de registros históricos e atuais.
// Preserve portas não padrão (inclusive em IPv6) e a URL original do cache.
func identidadePRSQL(campo string) string {
	return `regexp_replace(regexp_replace(lower(trim(` + campo + `)),
 '^https?://([^/]+?)[.]?:0*([0-9]+)/', 'https://\1:\2/'),
 '^https?://([^/]+?)[.]?(:0*(80|443))?/', 'https://\1/')`
}

func identidadeObservada(url string) string {
	id, _ := canonicalizarURLPR(url)
	return id
}

func mesmaPRObservada(a, b string) bool {
	x, err := refs.IdentidadePR(a)
	if err != nil {
		return false
	}
	y, err := refs.IdentidadePR(b)
	return err == nil && x == y
}

func chaveDedupObservacaoLocal(ondaID int64, projeto string, ref, ciclo, rodada int, reservaID, reservaGeracao, despachoID int64, tipo string, ev EvidenciaObservacaoLocal) string {
	usParte := ""
	if projeto != "" && ref > 0 {
		usParte = fmt.Sprintf("%s/%d", projeto, ref)
	}
	switch tipo {
	case TipoEventoRelatorioEntregue:
		// B6 (R5/R6): a entrega vinculada a uma tentativa é única por tentativa (sem hash nem SHA na
		// chave). Sem despacho vinculado, versão omitida (0) e versão 1 representam a mesma entrega
		// inicial da tentativa. Sem vínculo de tentativa a entrega não é acionável e mantém a chave por conteúdo.
		versao := ev.VersaoEntrega
		if versao <= 0 {
			versao = 1
		}
		switch {
		case despachoID > 0:
			return fmt.Sprintf("obs:%d:%s:c%d:r%d:%s:%s:tent:d%d:v%d", ondaID, usParte, ciclo, rodada, ev.RelatorioPapel, tipo, despachoID, versao)
		case reservaID > 0:
			return fmt.Sprintf("obs:%d:%s:c%d:r%d:%s:%s:tent:res%d:g%d:v%d", ondaID, usParte, ciclo, rodada, ev.RelatorioPapel, tipo, reservaID, reservaGeracao, versao)
		}
		return fmt.Sprintf("obs:%d:%s:c%d:r%d:%s:%s:%s:%s", ondaID, usParte, ciclo, rodada, ev.RelatorioPapel, tipo, ev.SHAAlvo, ev.RelatorioHash)
	case TipoEventoRelatorioInvalido:
		// O mesmo arquivo pode ser rejeitado em PRs, tentativas e versões distintas.
		return fmt.Sprintf("obs:%d:%s:c%d:r%d:%s:res%d:g%d:d%d:v%d:%q:%s:%s", ondaID, usParte, ciclo, rodada, tipo, reservaID, reservaGeracao, despachoID, max(1, ev.VersaoEntrega), identidadeObservada(ev.PRURL), ev.RelatorioHash, ev.MotivoCodigo)
	case TipoEventoFimBackground:
		return fmt.Sprintf("obs:%d:%s:c%d:r%d:res%d:g%d:%s:%s", ondaID, usParte, ciclo, rodada, reservaID, reservaGeracao, tipo, ev.FimTestesEm)
	case TipoEventoWorkerParado, TipoEventoWorkerBloqueado, TipoEventoPaneSumido:
		return fmt.Sprintf("obs:%d:%s:c%d:r%d:res%d:g%d:%s:%s", ondaID, usParte, ciclo, rodada, reservaID, reservaGeracao, tipo, ev.OcorrenciaID)
	case TipoEventoFonteIndisponivel, TipoEventoFonteRecuperada, TipoEventoEstadoDesconhecido:
		return fmt.Sprintf("obs:%d:%s:%s:%s:%s", ondaID, usParte, tipo, ev.Fonte, ev.OcorrenciaID)
	default:
		return fmt.Sprintf("obs:%d:%s:%s:%s", ondaID, usParte, tipo, ev.OcorrenciaID)
	}
}

// RegistrarObservacaoAcompanhamento registra uma observação local tipada e validada contra
// titularidade, máquina vinculada, onda, US, ciclo, reserva, geração e destino reais.
// Nunca aceita tipos centrais nem chave de deduplicação livre do cliente.
func (s *Store) RegistrarObservacaoAcompanhamento(ctx context.Context, obs ObservacaoLocalAcompanhamento) (EventoAcompanhamento, bool, error) {
	return s.registrarObservacao(ctx, obs, false)
}

// RegistrarEntregaVencida repete a validação da tentativa sem produzir evento
// confirmável, recomendação de transição ou renovação da reserva.
func (s *Store) RegistrarEntregaVencida(ctx context.Context, obs ObservacaoLocalAcompanhamento) error {
	if obs.Tipo != TipoEventoRelatorioEntregue || obs.ReservaID <= 0 || obs.Ciclo <= 0 {
		return usoAcomp("informe a entrega, a reserva e o ciclo")
	}
	_, _, err := s.registrarObservacao(ctx, obs, true)
	return err
}

func (s *Store) registrarObservacao(ctx context.Context, obs ObservacaoLocalAcompanhamento, vencida bool) (EventoAcompanhamento, bool, error) {
	if v, ok := VersaoAPIDoContexto(ctx); ok && v < APIMarcos && (obs.Evidencia.ModificadoEm != "" || obs.Evidencia.SomenteMetrica) {
		return EventoAcompanhamento{}, false, usoAcomp("modificado_em e somente_metrica exigem API v24")
	}
	if vencida && obs.Evidencia.SomenteMetrica {
		return EventoAcompanhamento{}, false, usoAcomp("entrega histórica não é uma observação de reserva vencida")
	}
	if !tiposObservacaoLocalPermitidos[obs.Tipo] {
		return EventoAcompanhamento{}, false, conflito("tipo_observacao_invalido",
			fmt.Sprintf("tipo %q não é aceito como observação local; fatos centrais são gerados pela Store", obs.Tipo),
			"use apenas tipos de observação local tipados")
	}
	if obs.OndaID <= 0 {
		return EventoAcompanhamento{}, false, usoAcomp("onda_id obrigatório")
	}
	evMap, err := sanitizarEvidenciaLocal(obs.Evidencia)
	if err != nil {
		return EventoAcompanhamento{}, false, err
	}
	// Validações, comparações SQL e chave de replay usam os mesmos valores persistidos.
	obs.Evidencia.ModificadoEm, _ = evMap["modificado_em"].(string)
	obs.Evidencia.FimTestesEm, _ = evMap["fim_testes_em"].(string)
	obs.Evidencia.PRURL, _ = evMap["pr_url"].(string)
	if obs.Tipo == TipoEventoRelatorioEntregue {
		if obs.US == nil || obs.US.Projeto == "" || obs.US.Ref <= 0 || obs.Rodada < 1 {
			return EventoAcompanhamento{}, false, usoAcomp("relatorio_entregue exige US e rodada >= 1")
		}
		papelEfetivo := strings.TrimSpace(obs.Papel)
		if papelEfetivo == "" {
			papelEfetivo = strings.TrimSpace(obs.Evidencia.RelatorioPapel)
		}
		if papelEfetivo != "planejamento" && papelEfetivo != "implementacao" && papelEfetivo != "revisao" {
			return EventoAcompanhamento{}, false, usoAcomp("relatorio_entregue exige papel válido (planejamento, implementacao ou revisao)")
		}
		if obs.Evidencia.RelatorioPapel != "" && obs.Evidencia.RelatorioPapel != papelEfetivo {
			return EventoAcompanhamento{}, false, usoAcomp("relatorio_papel diverge do papel da observação")
		}
		obs.Papel = papelEfetivo
		obs.Evidencia.RelatorioPapel = papelEfetivo
		evMap["relatorio_papel"] = papelEfetivo
		if obs.Evidencia.RelatorioHash == "" || (papelEfetivo != "planejamento" && obs.Evidencia.SHAAlvo == "") {
			return EventoAcompanhamento{}, false, usoAcomp("relatorio_entregue exige relatorio_hash (SHA-256) e sha_alvo (40 hex)")
		}
		if papelEfetivo == "revisao" && (obs.Evidencia.RelatorioVeredito == "" || obs.Evidencia.AchadosBloqueantes == nil || obs.Evidencia.AchadosSerios == nil) {
			return EventoAcompanhamento{}, false, usoAcomp("relatorio_entregue de revisão exige veredito e contagens explícitas de achados")
		}
	}

	var out EventoAcompanhamento
	var novo bool
	err = s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, obs.OndaID); err != nil {
			return err
		}
		var ondaMaq sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT maquina_id FROM onda WHERE id = ?`, obs.OndaID).Scan(&ondaMaq); err != nil {
			return err
		}
		maqCtxID, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		maqEfetiva := int64(0)
		if maqCtxID == semRegistro {
			return conflito("maquina_nao_registrada", "máquina do contexto ainda não está registrada", "registre a máquina ou rode o daemon")
		}
		if maqCtxID > 0 {
			maqEfetiva = maqCtxID
			if ondaMaq.Valid && ondaMaq.Int64 > 0 && ondaMaq.Int64 != maqCtxID {
				return conflito("maquina_divergente",
					fmt.Sprintf("onda #%d pertence à máquina %d, não à máquina %d", obs.OndaID, ondaMaq.Int64, maqCtxID),
					"execute o observador na máquina vinculada à onda")
			}
		} else if ondaMaq.Valid && ondaMaq.Int64 > 0 {
			// B6: quando há usuário autenticado e a onda pertence a uma máquina específica,
			// omitir a identidade de máquina não pode contornar a validação de afinidade.
			if _, temUsu := UsuarioDoContexto(ctx); temUsu {
				return conflito("maquina_obrigatoria",
					fmt.Sprintf("onda #%d pertence à máquina %d; informe a identidade da máquina", obs.OndaID, ondaMaq.Int64),
					"envie a observação a partir da máquina vinculada à onda")
			}
			maqEfetiva = ondaMaq.Int64
		}

		proj, refNum := "", 0
		ciclo := obs.Ciclo
		historica := obs.Tipo == TipoEventoRelatorioEntregue && obs.Evidencia.SomenteMetrica
		if historica {
			if obs.US == nil || obs.DespachoID <= 0 || obs.ReservaID <= 0 || ciclo < 1 || obs.Evidencia.ModificadoEm == "" {
				return usoAcomp("entrega histórica exige despacho, reserva, ciclo e modificado_em")
			}
			if _, err := validarMaquinaDaOnda(ctx, tx, obs.OndaID); err != nil {
				return err
			}
			proj, refNum = obs.US.Projeto, obs.US.Ref
			obs.EstadoLocal = nil
		} else if obs.US != nil && obs.US.Projeto != "" && obs.US.Ref > 0 {
			alvo, err := operarUS(ctx, tx, *obs.US, nil)
			if err != nil {
				return err
			}
			if alvo.ondaID != obs.OndaID {
				return conflito("us_fora_da_onda",
					fmt.Sprintf("%s pertence à onda #%d, não à onda #%d", obs.US.Chave(), alvo.ondaID, obs.OndaID),
					"informe a onda correta da US")
			}
			proj, refNum = alvo.Projeto, alvo.Ref
			cicloAtual := cicloDaUSTx(ctx, tx, proj, refNum)
			if ciclo <= 0 {
				ciclo = cicloAtual
			} else if ciclo != cicloAtual {
				return conflito("ciclo_divergente",
					fmt.Sprintf("ciclo %d diverge do ciclo atual %d de %s", ciclo, cicloAtual, obs.US.Chave()),
					"reconcilie o ciclo atual da US antes de registrar observação")
			}
		}

		// B6: revisão entregue exige vínculo explícito com tentativa autorizada (despacho ou reserva+geração).
		if obs.Tipo == TipoEventoRelatorioEntregue && obs.Papel == "revisao" && obs.DespachoID <= 0 && obs.ReservaID <= 0 {
			return conflito("tentativa_obrigatoria",
				"relatorio_entregue de revisão exige vínculo com despacho ou reserva ativa da tentativa",
				"informe despacho_id ou reserva_id e reserva_geracao correspondentes à tentativa")
		}

		// Valida reserva, geração e vínculo com despacho_execucao quando informados.
		temVinculoReserva := false
		if obs.ReservaID > 0 {
			if obs.Tipo == TipoEventoRelatorioEntregue && obs.ReservaGeracao <= 0 {
				return conflito("geracao_reserva_obrigatoria",
					fmt.Sprintf("relatorio_entregue com reserva %d exige reserva_geracao > 0", obs.ReservaID),
					"informe a geração atual da reserva")
			}
			var resProj string
			var resRef int
			var resOnda int64
			var resGer int64
			var resPapel string
			err := tx.QueryRowContext(ctx, `SELECT projeto, ref, onda_id, geracao, papel FROM reserva WHERE id = ?`, obs.ReservaID).Scan(
				&resProj, &resRef, &resOnda, &resGer, &resPapel)
			if errors.Is(err, sql.ErrNoRows) {
				return conflito("reserva_inexistente", fmt.Sprintf("reserva %d não encontrada", obs.ReservaID), "verifique a reserva ativa")
			}
			if err != nil {
				return err
			}
			if resOnda != obs.OndaID || (proj != "" && (resProj != proj || resRef != refNum)) {
				return conflito("reserva_divergente", "reserva não pertence à onda/US informada", "reconcilie a reserva antes de observar")
			}
			if obs.ReservaGeracao > 0 && obs.ReservaGeracao != resGer {
				return conflito("geracao_reserva_divergente",
					fmt.Sprintf("geração %d diverge da geração %d da reserva %d", obs.ReservaGeracao, resGer, obs.ReservaID),
					"reconcilie a geração atual da reserva")
			}
			if obs.Papel != "" && resPapel != "" && obs.Papel != resPapel {
				return conflito("papel_reserva_divergente",
					fmt.Sprintf("papel %q diverge do papel %q da reserva %d", obs.Papel, resPapel, obs.ReservaID),
					"use o papel vinculado à reserva")
			}
			// B6 (R5): a entrega só vale enquanto a tentativa está viva. Reserva liberada ou
			// expirada é conferida aqui, na mesma transação que grava o evento, e não na descoberta
			// dos alvos (que pode ter acontecido antes da liberação).
			if obs.Tipo == TipoEventoRelatorioEntregue {
				rAtual, errR := reservaPorID(ctx, tx, obs.ReservaID)
				if errR != nil {
					return errR
				}
				if historica {
					fim := rAtual.VenceEm
					if rAtual.LiberadaEm != nil && *rAtual.LiberadaEm < fim {
						fim = *rAtual.LiberadaEm
					}
					if obs.Evidencia.ModificadoEm > fim || obs.Evidencia.ModificadoEm < rAtual.CriadaEm {
						return usoAcomp("arquivo fora da vigência da tentativa")
					}
				}
				if !historica && (rAtual.Estado != ReservaAtiva || rAtual.LiberadaEm != nil) {
					return conflito(CodigoReservaNaoAtiva,
						fmt.Sprintf("reserva %d da tentativa está %s; a entrega não pode mais gerar decisão", obs.ReservaID, rAtual.Estado),
						"reconcilie a tentativa vigente antes de aceitar a entrega")
				}
				if vencida && rAtual.VenceEm > s.agora() {
					return conflito("reserva_vigente", "a reserva ainda está vigente", "use a observação normal")
				}
				if !historica && !vencida && rAtual.VenceEm <= s.agora() {
					return conflito(CodigoReservaNaoAtiva,
						fmt.Sprintf("reserva %d da tentativa venceu em %s; a entrega não pode mais gerar decisão", obs.ReservaID, rAtual.VenceEm),
						"renove a reserva ou obtenha uma nova tentativa antes de aceitar a entrega")
				}
			}
			evMap["reserva_id"] = obs.ReservaID
			evMap["reserva_geracao"] = resGer
			temVinculoReserva = true

			// B6: se não informou DespachoID mas a reserva pertence a um despacho_execucao,
			// vincula automaticamente para impedir bypass de rodada, versão de entrega, PR ou sessão.
			if obs.DespachoID <= 0 && obs.Tipo == TipoEventoRelatorioEntregue {
				var despVincID int64
				if errDV := tx.QueryRowContext(ctx, `SELECT id FROM despacho_execucao WHERE reserva_id = ? ORDER BY id DESC LIMIT 1`, obs.ReservaID).Scan(&despVincID); errDV == nil && despVincID > 0 {
					obs.DespachoID = despVincID
				}
			}
		}
		temVinculoDespacho := false
		if obs.DespachoID > 0 {
			var despOnda, despReservaID, despReservaGer int64
			var despProj, despPapel, despSHA, despPRURL, despSessaoID string
			var despRef, despRodada, despVersaoEntrega int
			err := tx.QueryRowContext(ctx, `SELECT onda_id, projeto, ref, COALESCE(papel, ''), rodada, COALESCE(versao_entrega, 1), COALESCE(sha, ''), COALESCE(pr_url, ''), COALESCE(reserva_id, 0), COALESCE(reserva_geracao, 0), COALESCE(sessao_id, '')
				FROM despacho_execucao WHERE id = ?`, obs.DespachoID).Scan(
				&despOnda, &despProj, &despRef, &despPapel, &despRodada, &despVersaoEntrega, &despSHA, &despPRURL, &despReservaID, &despReservaGer, &despSessaoID)
			if errors.Is(err, sql.ErrNoRows) {
				return conflito("despacho_inexistente", fmt.Sprintf("despacho %d não encontrado", obs.DespachoID), "verifique o despacho vinculado")
			}
			if err != nil {
				return err
			}
			if despOnda != obs.OndaID || (proj != "" && (despProj != proj || despRef != refNum)) {
				return conflito("despacho_divergente", "despacho não pertence à onda/US informada", "reconcilie o despacho")
			}
			if despPapel != "" && obs.Papel != "" && despPapel != obs.Papel {
				return conflito("papel_despacho_divergente",
					fmt.Sprintf("papel %q diverge do papel %q do despacho %d", obs.Papel, despPapel, obs.DespachoID),
					"use o papel vinculado ao despacho")
			}
			if despRodada > 0 && obs.Rodada > 0 && despRodada != obs.Rodada {
				return conflito("rodada_despacho_divergente",
					fmt.Sprintf("rodada %d diverge da rodada %d do despacho %d", obs.Rodada, despRodada, obs.DespachoID),
					"valide o relatório contra a rodada real do despacho")
			}
			if obs.Tipo == TipoEventoRelatorioEntregue && despVersaoEntrega > 0 && obs.Evidencia.VersaoEntrega <= 0 {
				// B6 (R5): com despacho vinculado, a versão da entrega faz parte da identidade da tentativa.
				return conflito("versao_entrega_obrigatoria_do_despacho",
					fmt.Sprintf("despacho %d exige confirmação da versao_entrega %d", obs.DespachoID, despVersaoEntrega),
					"valide o relatório contra a versão de entrega do despacho")
			}
			if obs.Tipo == TipoEventoRelatorioEntregue && despVersaoEntrega > 0 && obs.Evidencia.VersaoEntrega > 0 && obs.Evidencia.VersaoEntrega != despVersaoEntrega {
				return conflito("versao_entrega_divergente",
					fmt.Sprintf("versao_entrega %d diverge da versão %d do despacho %d", obs.Evidencia.VersaoEntrega, despVersaoEntrega, obs.DespachoID),
					"valide o relatório contra a versão de entrega do despacho")
			}
			if despReservaID > 0 {
				if obs.Tipo == TipoEventoRelatorioEntregue && (obs.ReservaID <= 0 || obs.ReservaGeracao <= 0) {
					return conflito("reserva_obrigatoria_do_despacho",
						fmt.Sprintf("despacho %d exige confirmação de reserva_id (%d) e reserva_geracao", obs.DespachoID, despReservaID),
						"informe a reserva e a geração vinculadas ao despacho")
				}
				if obs.ReservaID > 0 && despReservaID != obs.ReservaID {
					return conflito("reserva_despacho_divergente",
						fmt.Sprintf("reserva %d diverge da reserva %d do despacho %d", obs.ReservaID, despReservaID, obs.DespachoID),
						"reconcilie a reserva do despacho")
				}
				if obs.Tipo == TipoEventoRelatorioEntregue && despReservaGer > 0 && obs.ReservaGeracao > 0 && obs.ReservaGeracao != despReservaGer {
					// Confere também contra a geração atual da tabela reserva (já validada se obs.ReservaID > 0);
					// se a reserva não foi renovada, exige coerência com o despacho.
					var gerAtual int64
					if tx.QueryRowContext(ctx, `SELECT geracao FROM reserva WHERE id = ?`, despReservaID).Scan(&gerAtual) == nil && obs.ReservaGeracao != gerAtual {
						return conflito("geracao_reserva_divergente",
							fmt.Sprintf("geração %d diverge da geração atual %d da reserva %d", obs.ReservaGeracao, gerAtual, despReservaID),
							"reconcilie a geração atual da reserva")
					}
				}
			}
			if despSessaoID != "" {
				sessObs := strings.TrimSpace(obs.SessaoID)
				if !historica && obs.Tipo == TipoEventoRelatorioEntregue && sessObs == "" {
					return conflito("sessao_obrigatoria_do_despacho",
						fmt.Sprintf("despacho %d exige confirmação da sessão vinculada", obs.DespachoID),
						"informe a sessão observada do worker para validar a entrega")
				}
				if sessObs != "" && sessObs != despSessaoID {
					return conflito("sessao_divergente_do_despacho",
						fmt.Sprintf("sessão informada diverge da sessão vinculada ao despacho %d", obs.DespachoID),
						"reconcilie a sessão atual antes de registrar a entrega")
				}
			}
			if obs.Tipo == TipoEventoRelatorioEntregue && despPRURL != "" {
				if strings.TrimSpace(obs.Evidencia.PRURL) == "" {
					return conflito("pr_obrigatoria_do_despacho",
						fmt.Sprintf("despacho %d exige confirmação da PR canônica %s", obs.DespachoID, despPRURL),
						"valide o relatório contra a PR canônica do despacho")
				}
				if !mesmaPRObservada(despPRURL, obs.Evidencia.PRURL) {
					return conflito("pr_divergente_do_despacho",
						fmt.Sprintf("pr_url %s diverge da PR %s do despacho %d", obs.Evidencia.PRURL, despPRURL, obs.DespachoID),
						"valide o relatório contra a PR canônica do despacho")
				}
			}
			if obs.Tipo == TipoEventoRelatorioEntregue && despSHA != "" && !strings.EqualFold(despSHA, obs.Evidencia.SHAAlvo) {
				return conflito("sha_divergente_do_despacho",
					fmt.Sprintf("sha_alvo %s diverge do SHA %s do despacho %d", obs.Evidencia.SHAAlvo, despSHA, obs.DespachoID),
					"valide o relatório contra o SHA real do despacho")
			}
			evMap["despacho_id"] = obs.DespachoID
			temVinculoDespacho = true
		}
		// B6: sem despacho vinculado, revisão com rodada > 1 ou versao_entrega > 1 exige despacho correspondente.
		if obs.Tipo == TipoEventoRelatorioEntregue && !temVinculoDespacho && obs.Papel == "revisao" {
			if obs.Rodada > 1 {
				return conflito("rodada_sem_despacho",
					fmt.Sprintf("rodada %d de revisão sem despacho correspondente não é autorizada", obs.Rodada),
					"informe o despacho vinculado à rodada")
			}
			if obs.Evidencia.VersaoEntrega > 1 {
				return conflito("versao_entrega_sem_despacho",
					fmt.Sprintf("versao_entrega %d sem despacho correspondente não é autorizada", obs.Evidencia.VersaoEntrega),
					"informe o despacho vinculado à versão de entrega")
			}
		}
		// B6 (R6): sem despacho vinculado, versão omitida (0) e versão 1 na mesma reserva têm a
		// mesma identidade inicial, impedindo segunda recomendação vigente e mantendo replays idempotentes.
		if obs.Tipo == TipoEventoRelatorioEntregue && !temVinculoDespacho && obs.Evidencia.VersaoEntrega <= 0 {
			obs.Evidencia.VersaoEntrega = 1
			evMap["versao_entrega"] = 1
		}
		// B6: em relatorio_entregue, validar PR canônica e SHA contra as MRs conhecidas da US.
		if !historica && obs.Tipo == TipoEventoRelatorioEntregue && proj != "" && refNum > 0 && obs.Evidencia.SHAAlvo != "" {
			rowsMR, errMR := tx.QueryContext(ctx, `SELECT m.url, COALESCE(c.valor, '') FROM mr m
				LEFT JOIN cache c ON c.fonte = ? AND c.chave = m.url
				WHERE m.projeto = ? AND m.ref = ?`, FonteMR, proj, refNum)
			if errMR != nil {
				return errMR
			}
			type mrConhecida struct {
				url string
				sha string
			}
			var mrs []mrConhecida
			var shasMR []string
			for rowsMR.Next() {
				var murl, raw string
				if err := rowsMR.Scan(&murl, &raw); err != nil {
					rowsMR.Close()
					return err
				}
				item := mrConhecida{url: strings.TrimSpace(murl)}
				if raw != "" {
					if vc, ok := s.lerValorMRCache([]byte(raw)); ok && vc.SHA != "" {
						item.sha = strings.ToLower(vc.SHA)
						shasMR = append(shasMR, item.sha)
					}
				}
				mrs = append(mrs, item)
			}
			rowsMR.Close()
			if err := rowsMR.Err(); err != nil {
				return err
			}
			prInf := strings.TrimSpace(obs.Evidencia.PRURL)
			if prInf != "" {
				encontrada := false
				for _, mr := range mrs {
					if !mesmaPRObservada(mr.url, prInf) {
						continue
					}
					encontrada = true
					// Confira todas as grafias registradas. Um cache divergente
					// não pode ser ocultado pela ordem de leitura das linhas.
					if mr.sha != "" && !strings.EqualFold(mr.sha, obs.Evidencia.SHAAlvo) {
						return conflito("sha_divergente_da_mr",
							fmt.Sprintf("sha_alvo %s diverge da cabeça %s da PR %s", obs.Evidencia.SHAAlvo, mr.sha, mr.url),
							"revalide o relatório contra o SHA atual da PR/MR")
					}
				}
				if !encontrada {
					return conflito("pr_divergente_da_mr",
						fmt.Sprintf("pr_url %s não corresponde a nenhuma PR/MR registrada da US %s/%d", prInf, proj, refNum),
						"valide o relatório contra a PR canônica registrada da US")
				}
			} else if len(shasMR) > 0 {
				bateu := false
				for _, sMR := range shasMR {
					if strings.EqualFold(sMR, obs.Evidencia.SHAAlvo) {
						bateu = true
						break
					}
				}
				if !bateu {
					return conflito("sha_divergente_da_mr",
						fmt.Sprintf("sha_alvo %s não corresponde a nenhuma cabeça de MR conhecida da US (%s)", obs.Evidencia.SHAAlvo, strings.Join(shasMR, ",")),
						"revalide o relatório contra o SHA atual da PR/MR")
				}
			}
		}

		var medicao *marco
		if (obs.Tipo == TipoEventoRelatorioEntregue || obs.Tipo == TipoEventoFimBackground) && obs.ReservaID > 0 && obs.ReservaGeracao > 0 && obs.Rodada > 0 && obs.Papel != "" {
			m := marco{ciclo, obs.Rodada, obs.Papel, referenciaReserva(obs.ReservaID, obs.Evidencia.PRURL)}
			if obs.DespachoID > 0 {
				d, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, "SELECT "+colsDespachoExecucao+" FROM despacho_execucao WHERE id=?", obs.DespachoID))
				if err != nil {
					return err
				}
				if d.Ciclo != ciclo || d.ReservaID == nil || *d.ReservaID != obs.ReservaID || d.EnviadoEm == nil {
					if historica {
						return usoAcomp("tentativa histórica não comprovada")
					}
				} else {
					instante := obs.Evidencia.ModificadoEm
					if obs.Tipo == TipoEventoFimBackground {
						instante = obs.Evidencia.FimTestesEm
					}
					if instante != "" && instante < *d.EnviadoEm {
						return usoAcomp("arquivo anterior ao envio")
					}
					if d.PRURL != "" || obs.Evidencia.PRURL == "" {
						m.ref = refDesp(d)
					}
					medicao = &m
				}
			} else {
				var valida bool
				limiteArquivo := obs.Evidencia.ModificadoEm
				if obs.Tipo == TipoEventoFimBackground {
					limiteArquivo = obs.Evidencia.FimTestesEm
				}
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM reserva r JOIN us u ON u.onda_id=r.onda_id AND u.projeto=r.projeto AND u.ref=r.ref
 WHERE r.id=? AND r.papel=? AND u.ciclo=? AND (u.rodada=? AND u.papel=r.papel OR EXISTS(
 SELECT 1 FROM despacho_controle dc WHERE dc.reserva_id=r.id AND dc.onda_id=r.onda_id AND dc.ciclo=u.ciclo AND dc.papel=r.papel AND dc.rodada=? AND NOT dc.divergencia)) AND r.criada_em<=?)`, obs.ReservaID, obs.Papel, ciclo, obs.Rodada, obs.Rodada, limiteArquivo).Scan(&valida); err != nil {
					return err
				}
				if valida {
					medicao = &m
				}
			}
			if medicao != nil {
				evMap["referencia_marco"] = m.ref
			}
		}
		if vencida {
			// A observação tardia não entra na fila da #149. Fixar a posição
			// relativa aos eventos já registrados, inclusive dentro do mesmo segundo.
			var apos int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq),0) FROM acompanhamento_evento WHERE onda_id=?`, obs.OndaID).Scan(&apos); err != nil {
				return err
			}
			evMap["apos_seq"] = apos
			// Derivar a identidade da tentativa validada, sem aceitar outro alvo
			// enviado no estado local nem persistir sessão ou pane do produtor.
			if obs.EstadoLocal != nil {
				st := *obs.EstadoLocal
				st.ReservaID, st.ReservaGeracao = obs.ReservaID, obs.ReservaGeracao
				st.Rodada, st.Papel = obs.Rodada, obs.Papel
				st.EstadoObservado = ObsEstadoEntregaTardia
				st.RelatorioHash = &obs.Evidencia.RelatorioHash
				if err := s.gravarEstadoObservacaoTx(ctx, tx, maqEfetiva, obs.OndaID, proj, refNum, ciclo, st); err != nil {
					return err
				}
			}
			hist, err := s.obterOuCriarHistoriaTx(ctx, tx)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(evMap)
			if err != nil {
				return err
			}
			chave := calcularEventoUID(hist, chaveDedupObservacaoLocal(obs.OndaID, proj, refNum, ciclo, obs.Rodada, obs.ReservaID, obs.ReservaGeracao, obs.DespachoID, obs.Tipo, obs.Evidencia)+":"+identidadeObservada(obs.Evidencia.PRURL)+":"+strings.ToLower(obs.Evidencia.RelatorioHash))
			_, err = tx.ExecContext(ctx, `INSERT INTO vigilancia_entrega(onda_id,maquina_id,geracao_historia,projeto,ref,ciclo,rodada,chave,evidencia_json,registrado_em)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, obs.OndaID, maqEfetiva, hist, proj, refNum, ciclo, obs.Rodada, chave, string(raw), s.agora())
			return err
		}
		// Persiste estado local por tentativa (para sobreviver a reinício durante janela de graça).
		if obs.EstadoLocal != nil && proj != "" && refNum > 0 && ciclo >= 1 && obs.EstadoLocal.Rodada >= 1 && obs.EstadoLocal.Papel != "" {
			if err := s.gravarEstadoObservacaoTx(ctx, tx, maqEfetiva, obs.OndaID, proj, refNum, ciclo, *obs.EstadoLocal); err != nil {
				return err
			}
		}

		chave := chaveDedupObservacaoLocal(obs.OndaID, proj, refNum, ciclo, obs.Rodada, obs.ReservaID, obs.ReservaGeracao, obs.DespachoID, obs.Tipo, obs.Evidencia)
		if historica {
			// Se a entrega ativa já foi persistida, um ciclo posterior à liberação
			// continua usando a chave original, inclusive para detectar divergência.
			var existe bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM acompanhamento_evento WHERE chave_dedup=?)", chave).Scan(&existe); err != nil {
				return err
			}
			if !existe {
				chave = "historico:" + chave
			}
		}
		acao := acaoParaObservacaoLocal(obs.Tipo, obs.Evidencia)
		// B6: nunca sugerir executar_transicao sem vínculo de tentativa comprovado (despacho ou reserva+geração).
		if historica || (obs.Tipo == TipoEventoRelatorioEntregue && !temVinculoDespacho && !temVinculoReserva) {
			acao = ""
		}
		out, novo, err = s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
			chaveDedup:   chave,
			ondaID:       obs.OndaID,
			projeto:      proj,
			ref:          refNum,
			ciclo:        ciclo,
			rodada:       obs.Rodada,
			tipo:         obs.Tipo,
			origemTipo:   OrigemAcompObsLocal,
			evidencia:    evMap,
			acaoPossivel: acao,
			ocorridoEm:   obs.OcorridoEm,
			maquinaID:    maqEfetiva,
		})
		if err != nil {
			return err
		}
		// B6 (R5): um resultado vigente por tentativa. A chave da entrega identifica a tentativa
		// (despacho ou reserva+geração, papel e versão) sem o hash do arquivo; um relatório
		// substituído na mesma tentativa colide com a entrega vigente e vira relatorio_invalido para
		// inspeção, nunca uma segunda recomendação de transição. Replays do mesmo conteúdo seguem
		// idempotentes; replays do conteúdo substituído deduplicam pelo hash novo.
		if !novo && obs.Tipo == TipoEventoRelatorioEntregue && (temVinculoDespacho || temVinculoReserva) {
			hashVigente, _ := out.Evidencia["relatorio_hash"].(string)
			if hashNovo, _ := evMap["relatorio_hash"].(string); hashNovo != "" && !strings.EqualFold(hashNovo, hashVigente) {
				evInv := map[string]any{
					"relatorio_hash":         hashNovo,
					"relatorio_hash_vigente": hashVigente,
					"relatorio_papel":        obs.Papel,
					"motivo_codigo":          MotivoResultadoDivergenteTentativa,
					"evento_vigente_uid":     out.EventoUID,
				}
				for _, k := range []string{"reserva_id", "reserva_geracao", "despacho_id", "sha_alvo", "pr_url", "versao_entrega"} {
					if v, ok := evMap[k]; ok {
						evInv[k] = v
					}
				}
				evidInv := EvidenciaObservacaoLocal{PRURL: obs.Evidencia.PRURL, VersaoEntrega: obs.Evidencia.VersaoEntrega, RelatorioHash: hashNovo, MotivoCodigo: MotivoResultadoDivergenteTentativa}
				out, novo, err = s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
					chaveDedup:   chaveDedupObservacaoLocal(obs.OndaID, proj, refNum, ciclo, obs.Rodada, obs.ReservaID, obs.ReservaGeracao, obs.DespachoID, TipoEventoRelatorioInvalido, evidInv),
					ondaID:       obs.OndaID,
					projeto:      proj,
					ref:          refNum,
					ciclo:        ciclo,
					rodada:       obs.Rodada,
					tipo:         TipoEventoRelatorioInvalido,
					origemTipo:   OrigemAcompObsLocal,
					evidencia:    evInv,
					acaoPossivel: AcaoInspecionarRelatorioInv,
					ocorridoEm:   obs.OcorridoEm,
					maquinaID:    maqEfetiva,
				})
			}
		}
		if historica {
			out.AcaoPossivel = ""
		}
		if err == nil && medicao != nil && out.Tipo == obs.Tipo {
			tipo := tipoEntrega(obs.Papel)
			if obs.Tipo == TipoEventoFimBackground {
				tipo = "fim_testes"
			}
			a := usAlvo{US: refs.US{Projeto: proj, Ref: refNum}, ondaID: obs.OndaID}
			var sha *string
			if obs.Evidencia.SHAAlvo != "" {
				sha = &obs.Evidencia.SHAAlvo
			}
			if historica {
				causa := "entrega_historica"
				return s.registrarMarcoTx(ctx, tx, a, *medicao, tipo, "", sha, &causa)
			}
			origem := ""
			if tipo == "fim_testes" {
				origem = obs.Evidencia.FimTestesEm
			}
			return s.marcoTx(ctx, tx, a, *medicao, tipo, origem, sha)
		}
		return err
	})
	if err == nil && novo {
		s.acompNotif.acordar()
	}
	return out, novo, err
}

func chaveAlvoObservacao(maquinaID, ondaID int64, projeto string, ref, ciclo, rodada int, papel string, reservaID, reservaGeracao int64) string {
	return fmt.Sprintf("m%d:o%d:%s/%d:c%d:r%d:%s:res%d:g%d", maquinaID, ondaID, projeto, ref, ciclo, rodada, papel, reservaID, reservaGeracao)
}

func (s *Store) gravarEstadoObservacaoTx(ctx context.Context, tx *tx, maquinaID, ondaID int64, projeto string, ref, ciclo int, st EstadoObservacaoLocal) error {
	chave := chaveAlvoObservacao(maquinaID, ondaID, projeto, ref, ciclo, st.Rodada, st.Papel, st.ReservaID, st.ReservaGeracao)
	agora := s.agora()
	_, err := tx.ExecContext(ctx, `INSERT INTO acompanhamento_observacao_estado
		(chave_alvo, maquina_id, onda_id, projeto, ref, ciclo, rodada, papel, reserva_id, reserva_geracao,
		 estado_observado, com_filhos, parado_desde, pos_bg_desde, fim_testes_em, falhas_estado, falhas_filhos,
		 alerta_superado_em, relatorio_hash, atualizado_em,vinculo_verificado)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, EXISTS (
 SELECT 1 FROM reserva r LEFT JOIN despacho_execucao d ON d.reserva_id=r.id
 WHERE r.id=? AND r.geracao=? AND r.pane_id=? AND r.pane_id<>'' AND
 (d.id IS NULL OR (d.pane_id=r.pane_id AND d.sessao_id=? AND d.sessao_id<>'' AND d.ciclo=? AND d.rodada=? AND d.estado='enviado'))))
		ON CONFLICT (chave_alvo) DO UPDATE SET
		 vinculo_verificado=EXCLUDED.vinculo_verificado,
 estado_observado = EXCLUDED.estado_observado,
		 com_filhos = EXCLUDED.com_filhos,
		 parado_desde = EXCLUDED.parado_desde,
		 pos_bg_desde = EXCLUDED.pos_bg_desde,
		 fim_testes_em = EXCLUDED.fim_testes_em,
		 falhas_estado = EXCLUDED.falhas_estado,
		 falhas_filhos = EXCLUDED.falhas_filhos,
		 alerta_superado_em = EXCLUDED.alerta_superado_em,
		 relatorio_hash = EXCLUDED.relatorio_hash,
		 atualizado_em = EXCLUDED.atualizado_em`,
		chave, maquinaID, ondaID, projeto, ref, ciclo, st.Rodada, st.Papel, st.ReservaID, st.ReservaGeracao,
		st.EstadoObservado, st.ComFilhos, st.ParadoDesde, st.PosBGDesde, st.FimTestesEm, st.FalhasEstado, st.FalhasFilhos,
		st.AlertaSuperadoEm, st.RelatorioHash, agora, st.ReservaID, st.ReservaGeracao, st.PaneObservado, st.SessaoObservada, ciclo, st.Rodada)
	return err
}

// SalvarEstadoObservacaoAcompanhamento persiste apenas o estado de observação por tentativa
// (sem emitir evento novo), validando onda, US, ciclo, máquina vinculada e reserva/geração (B6).
func (s *Store) SalvarEstadoObservacaoAcompanhamento(ctx context.Context, st EstadoObservacaoLocal) error {
	if st.OndaID <= 0 || st.Projeto == "" || st.Ref <= 0 || st.Ciclo < 1 || st.Rodada < 1 || st.Papel == "" {
		return usoAcomp("estado de observação exige onda_id, projeto, ref, ciclo, rodada e papel")
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, st.OndaID); err != nil {
			return err
		}
		var ondaMaq sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT maquina_id FROM onda WHERE id = ?`, st.OndaID).Scan(&ondaMaq); err != nil {
			return err
		}
		maqCtxID, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		if maqCtxID == semRegistro {
			return conflito("maquina_nao_registrada", "máquina do contexto ainda não está registrada", "registre a máquina ou rode o daemon")
		}
		maqID := st.MaquinaID
		if maqCtxID > 0 {
			if ondaMaq.Valid && ondaMaq.Int64 > 0 && ondaMaq.Int64 != maqCtxID {
				return conflito("maquina_divergente", "onda pertence a outra máquina", "execute na máquina vinculada à onda")
			}
			maqID = maqCtxID
		} else if ondaMaq.Valid && ondaMaq.Int64 > 0 {
			if _, temUsu := UsuarioDoContexto(ctx); temUsu {
				return conflito("maquina_obrigatoria", "onda vinculada a máquina exige identidade de máquina", "envie com X-Orq-Maquina")
			}
			maqID = ondaMaq.Int64
		}
		alvo, err := operarUS(ctx, tx, refs.US{Projeto: st.Projeto, Ref: st.Ref}, nil)
		if err != nil {
			return err
		}
		if alvo.ondaID != st.OndaID {
			return conflito("us_fora_da_onda", "US não pertence à onda informada", "informe a onda correta")
		}
		if cicloAtual := cicloDaUSTx(ctx, tx, alvo.Projeto, alvo.Ref); st.Ciclo != cicloAtual {
			return conflito("ciclo_divergente", fmt.Sprintf("ciclo %d diverge do ciclo atual %d", st.Ciclo, cicloAtual), "reconcilie o ciclo")
		}
		if st.ReservaID > 0 {
			var resOnda, resGer int64
			if err := tx.QueryRowContext(ctx, `SELECT onda_id, geracao FROM reserva WHERE id = ?`, st.ReservaID).Scan(&resOnda, &resGer); err != nil {
				return conflito("reserva_inexistente", "reserva informada não existe", "verifique a reserva ativa")
			}
			if resOnda != st.OndaID || (st.ReservaGeracao > 0 && st.ReservaGeracao != resGer) {
				return conflito("reserva_divergente", "reserva ou geração diverge da onda", "reconcilie a reserva")
			}
		}
		return s.gravarEstadoObservacaoTx(ctx, tx, maqID, st.OndaID, st.Projeto, st.Ref, st.Ciclo, st)
	})
}

// ListarEstadosObservacaoAcompanhamento devolve os estados persistidos de observação de uma onda
// para reconstrução após reinício do daemon.
func (s *Store) ListarEstadosObservacaoAcompanhamento(ctx context.Context, ondaID int64) ([]EstadoObservacaoLocal, error) {
	var lista []EstadoObservacaoLocal
	err := s.ler(ctx, func(tx *tx) error {
		if _, err := verOndaID(ctx, tx, ondaID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT maquina_id, onda_id, projeto, ref, ciclo, rodada, papel,
			reserva_id, reserva_geracao, estado_observado, com_filhos, parado_desde, pos_bg_desde,
			fim_testes_em, falhas_estado, falhas_filhos, alerta_superado_em, relatorio_hash, atualizado_em
			FROM acompanhamento_observacao_estado WHERE onda_id = ? ORDER BY atualizado_em DESC`, ondaID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st EstadoObservacaoLocal
			var parado, posBG, fimT, sup, relH sql.NullString
			if err := rows.Scan(&st.MaquinaID, &st.OndaID, &st.Projeto, &st.Ref, &st.Ciclo, &st.Rodada, &st.Papel,
				&st.ReservaID, &st.ReservaGeracao, &st.EstadoObservado, &st.ComFilhos, &parado, &posBG,
				&fimT, &st.FalhasEstado, &st.FalhasFilhos, &sup, &relH, &st.AtualizadoEm); err != nil {
				return err
			}
			st.ParadoDesde = deNulo(parado)
			st.PosBGDesde = deNulo(posBG)
			st.FimTestesEm = deNulo(fimT)
			st.AlertaSuperadoEm = deNulo(sup)
			st.RelatorioHash = deNulo(relH)
			lista = append(lista, st)
		}
		return rows.Err()
	})
	return lista, err
}

// VerificarReservasAcompanhamento verifica reservas ativas da onda contra o relógio atual da Store
// e emite reserva_proxima_vencer ou reserva_vencida de forma idempotente por (reserva_id, geracao, vence_em, tipo).
// Nunca libera nem altera nenhuma reserva por relógio.
func (s *Store) VerificarReservasAcompanhamento(ctx context.Context, ondaID int64, margem time.Duration) ([]EventoAcompanhamento, error) {
	if ondaID <= 0 {
		return nil, usoAcomp("onda_id obrigatório")
	}
	if margem <= 0 {
		margem = MargemReservaVencerPadrao
	}
	var emitidos []EventoAcompanhamento
	pendente := false
	verificar := func(tx *tx, gravar bool) error {
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		agoraT := s.relogio()
		rows, err := tx.QueryContext(ctx, `SELECT r.id, r.projeto, r.ref, r.geracao, r.papel, r.vence_em, u.ciclo
			FROM reserva r
			JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref
			WHERE r.onda_id = ? AND r.liberada_em IS NULL`, ondaID)
		if err != nil {
			return err
		}
		type itemRes struct {
			id      int64
			projeto string
			ref     int
			geracao int64
			papel   string
			venceEm string
			ciclo   int
		}
		var itens []itemRes
		for rows.Next() {
			var it itemRes
			if err := rows.Scan(&it.id, &it.projeto, &it.ref, &it.geracao, &it.papel, &it.venceEm, &it.ciclo); err != nil {
				rows.Close()
				return err
			}
			itens = append(itens, it)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, it := range itens {
			venceT, err := time.Parse(time.RFC3339, it.venceEm)
			if err != nil {
				continue
			}
			restante := venceT.Sub(agoraT)
			var tipo string
			if restante <= 0 {
				tipo = TipoEventoReservaVencida
			} else if restante <= margem {
				tipo = TipoEventoReservaProximaVencer
			} else {
				continue
			}
			chave := fmt.Sprintf("central:res:%d:g%d:%s:%s", it.id, it.geracao, it.venceEm, tipo)
			if !gravar {
				var existe bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM acompanhamento_evento WHERE chave_dedup = ?)`, chave).Scan(&existe); err != nil {
					return err
				}
				if !existe {
					pendente = true
					return nil
				}
				continue
			}
			var emEnvioOuIncerto bool
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM despacho_execucao
				WHERE reserva_id = ? AND estado IN ('em_envio', 'entrega_incerta')`, it.id).Scan(&cnt); err == nil && cnt > 0 {
				emEnvioOuIncerto = true
			}
			ev, novo, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
				chaveDedup: chave,
				ondaID:     ondaID,
				projeto:    it.projeto,
				ref:        it.ref,
				ciclo:      it.ciclo,
				tipo:       tipo,
				origemTipo: OrigemAcompCentral,
				evidencia: map[string]any{
					"reserva_id":          it.id,
					"reserva_geracao":     it.geracao,
					"papel":               it.papel,
					"vence_em":            it.venceEm,
					"restante_s":          int64(restante.Seconds()),
					"em_envio_ou_incerto": emEnvioOuIncerto,
				},
				acaoPossivel: AcaoRenovarOuReconciliar,
			})
			if err != nil {
				return err
			}
			if novo {
				emitidos = append(emitidos, ev)
			}
		}
		return nil
	}
	// A espera longa ociosa não disputa a trava de escrita do esquema.
	err := s.ler(ctx, func(tx *tx) error { return verificar(tx, false) })
	if err == nil && pendente {
		err = s.escrever(ctx, func(tx *tx) error { return verificar(tx, true) })
	}
	if err == nil && len(emitidos) > 0 {
		s.acompNotif.acordar()
	}
	return emitidos, err
}

func usuarioChaveCursor(ctx context.Context) string {
	if u, ok := UsuarioDoContexto(ctx); ok && strings.TrimSpace(u.ID) != "" {
		return u.ID
	}
	return "anonimo"
}

func normalizarEscopoCursor(req PedidoConsultaAcompanhamento, ondaID int64) (escopo, proj string, refNum, ciclo int) {
	if req.US != nil && req.US.Projeto != "" && req.US.Ref > 0 {
		return "us", req.US.Projeto, req.US.Ref, req.Ciclo
	}
	return "onda", "", 0, req.Ciclo
}

// ConsultarAcompanhamento lê os eventos pendentes após o cursor, classifica o estado operacional
// (mudanca_relevante | espera_normal | fonte_indisponivel | estado_desconhecido) e devolve saúde
// das fontes e reconciliação quando necessário.
func (s *Store) ConsultarAcompanhamento(ctx context.Context, coord *Coordenador, req PedidoConsultaAcompanhamento) (RespostaAcompanhamento, error) {
	consumidor := strings.TrimSpace(req.Consumidor)
	if consumidor == "" {
		consumidor = "padrao"
	}
	limite := req.Limite
	if limite <= 0 {
		limite = LimiteEventosAcompanhamentoPadrao
	}
	if limite > LimiteEventosAcompanhamentoMax {
		limite = LimiteEventosAcompanhamentoMax
	}

	// S4: resolve ondaID inclusive quando o chamador filtrou por --us sem --onda, antes de
	// verificar reservas próximas de vencer/vencidas.
	if !req.SomenteLeituraPura {
		ondaRes := req.OndaID
		if ondaRes <= 0 {
			err := s.ler(ctx, func(tx *tx) error {
				if req.US != nil && req.US.Projeto != "" && req.US.Ref > 0 {
					alvo, err := resolverUS(ctx, tx, *req.US, coord)
					if err != nil {
						return err
					}
					ondaRes = alvo.ondaID
				} else if coord != nil && strings.TrimSpace(coord.Nome) != "" {
					o, err := s.ondaAbertaTx(ctx, tx, coord.Nome)
					if err != nil {
						return err
					}
					ondaRes = o.ID
				}
				return nil
			})
			if err != nil {
				return RespostaAcompanhamento{}, err
			}
			req.OndaID = ondaRes
		}
		if ondaRes > 0 {
			margem := time.Duration(req.MargemReservaS) * time.Second
			if margem <= 0 {
				margem = MargemReservaVencerPadrao
			}
			// Ignora erro de permissão de escrita para Gerente em onda alheia (Gerente segue em leitura).
			if req.VerificarReservas {
				_, _ = s.VerificarReservasAcompanhamento(ctx, ondaRes, margem)
			}
			if _, err := s.VerificarEsperasTecnicas(ctx, ondaRes); err != nil {
				// Um observador em outra máquina ou com papel de comunicação ainda pode ler.
				switch output.AsError(err).Code {
				case CodigoSomenteComunicacao, "maquina_divergente", "banco_somente_leitura":
				default:
					return RespostaAcompanhamento{}, err
				}
			}
		}
	}

	var resp RespostaAcompanhamento
	var gravarOferta, renovarCobertura bool
	executar := func(tx *tx, podeMutarCursor bool) error {
		// 1. Resolver onda e permissões aplicando papel.go.
		ondaID := req.OndaID
		if req.US != nil && req.US.Projeto != "" && req.US.Ref > 0 {
			alvo, err := resolverUS(ctx, tx, *req.US, coord)
			if err != nil {
				return err
			}
			if ondaID > 0 && alvo.ondaID != ondaID {
				return naoEncontrado(fmt.Sprintf("US %s não está na onda #%d", req.US.Chave(), ondaID), "")
			}
			ondaID = alvo.ondaID
		} else if ondaID <= 0 {
			if coord == nil || strings.TrimSpace(coord.Nome) == "" {
				return usoAcomp("informe --onda ou --us")
			}
			o, err := s.ondaAbertaTx(ctx, tx, coord.Nome)
			if err != nil {
				return err
			}
			ondaID = o.ID
		} else {
			if _, err := verOndaID(ctx, tx, ondaID); err != nil {
				return err
			}
		}

		perm := permissoesDaOndaTx(ctx, tx, ondaID)
		escopo, proj, refNum, ciclo := normalizarEscopoCursor(req, ondaID)
		usuarioID := usuarioChaveCursor(ctx)

		hist, err := obterHistoriaLeituraTx(ctx, tx)
		if err != nil {
			return err
		}
		if hist == "" && podeMutarCursor && perm.PodeOperar {
			hist, err = s.obterOuCriarHistoriaTx(ctx, tx)
			if err != nil {
				return err
			}
		}

		var maxSeq int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM acompanhamento_evento WHERE onda_id = ?`, ondaID).Scan(&maxSeq); err != nil {
			return err
		}

		// 2. Ler cursor existente do usuário autenticado (isolado por usuario_id + escopo canônico).
		var cursorSeq, offeredSeq int64
		var cursorHist, offeredLote, titularAtivo, titularVence string
		cursorExiste := false
		err = tx.QueryRowContext(ctx, `SELECT geracao_historia, ultimo_seq, oferecido_ate_seq, oferecido_lote_id, titular_ativo, titular_vence_em
			FROM acompanhamento_cursor
			WHERE usuario_id = ? AND consumidor = ? AND escopo_tipo = ? AND onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ? AND maquina_id = 0`,
			usuarioID, consumidor, escopo, ondaID, proj, refNum, ciclo).Scan(
			&cursorHist, &cursorSeq, &offeredSeq, &offeredLote, &titularAtivo, &titularVence)
		if err == nil {
			cursorExiste = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// B2: titularidade exclusiva vigente bloqueia QUALQUER oferta mutante (exclusiva ou comum,
		// com outro titular ou sem titular) para nunca substituir o lote nem esvaziar o titular ativo.
		renovarTitular := false
		leaseTitularAtivo := false
		if cursorExiste && titularAtivo != "" && titularVence != "" {
			if tv, errT := time.Parse(time.RFC3339, titularVence); errT == nil && tv.After(s.relogio()) {
				leaseTitularAtivo = true
				renovarTitular = tv.Sub(s.relogio()) < LeaseTitularCursorPadrao/2
			}
		}
		if leaseTitularAtivo && !req.SomenteLeituraPura && perm.PodeOperar && (req.Exclusivo || req.OferecerLote) {
			if strings.TrimSpace(req.Titular) != titularAtivo {
				return conflito("cursor_em_uso",
					fmt.Sprintf("cursor do consumidor %q está sob titularidade ativa até %s", consumidor, titularVence),
					"aguarde o fim do lote atual ou use outro identificador de consumidor")
			}
		}

		renovarTitular = req.Exclusivo && (renovarTitular || !leaseTitularAtivo)
		desde := cursorSeq
		if req.DesdeSeq != nil {
			desde = *req.DesdeSeq
		}

		reconciliar := false
		lacuna := false
		motivoRec := ""
		histCliente := strings.TrimSpace(req.GeracaoHistoria)
		if histCliente == "" && cursorExiste {
			histCliente = cursorHist
		}
		switch {
		case !cursorExiste && req.DesdeSeq == nil:
			reconciliar = true
			motivoRec = "cursor_inicial"
		case hist != "" && histCliente != "" && histCliente != hist:
			reconciliar = true
			lacuna = true
			motivoRec = "historia_alterada"
			desde = 0
		case desde > maxSeq:
			reconciliar = true
			lacuna = true
			motivoRec = "cursor_acima_do_maximo"
			desde = 0
		}

		// 3. Buscar eventos ordenados por seq > desde com paginação (limite + 1 para detectar tem_mais).
		q := `SELECT seq, evento_uid, geracao_historia, onda_id, projeto, ref, ciclo, rodada, tipo, origem_tipo, evidencia_json, acao_possivel, ocorrido_em, registrado_em, maquina_id
			FROM acompanhamento_evento WHERE onda_id = ? AND seq > ?`
		args := []any{ondaID, desde}
		if escopo == "us" {
			q += ` AND ((projeto = ? AND ref = ?) OR (projeto = '' AND ref = 0))`
			args = append(args, proj, refNum)
		}
		q += ` ORDER BY seq ASC LIMIT ?`
		args = append(args, limite+1)

		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		var eventos []EventoAcompanhamento
		for rows.Next() {
			var ev EventoAcompanhamento
			var evJSON string
			if err := rows.Scan(&ev.Seq, &ev.EventoUID, &ev.GeracaoHistoria, &ev.OndaID, &ev.Projeto, &ev.Ref,
				&ev.Ciclo, &ev.Rodada, &ev.Tipo, &ev.OrigemTipo, &evJSON, &ev.AcaoPossivel, &ev.OcorridoEm, &ev.RegistradoEm, &ev.MaquinaID); err != nil {
				rows.Close()
				return err
			}
			ev.Evidencia = map[string]any{}
			_ = json.Unmarshal([]byte(evJSON), &ev.Evidencia)
			if ev.Projeto != "" && ev.Ref > 0 {
				ev.US = refs.US{Projeto: ev.Projeto, Ref: ev.Ref}.Chave()
			}
			eventos = append(eventos, ev)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		temMais := false
		if len(eventos) > limite {
			temMais = true
			eventos = eventos[:limite]
		}

		// 4. Marcar eventos fora de ordem / obsoletos contra o estado atual na Store.
		s.marcarEventosObsoletosTx(ctx, tx, ondaID, eventos)
		if !req.IncluirObsoletos {
			filtrados := make([]EventoAcompanhamento, 0, len(eventos))
			for _, ev := range eventos {
				filtrados = append(filtrados, ev)
			}
			eventos = filtrados
		}

		// 5. Avaliar saúde das fontes da onda (máquina online, versão daemon, cache Herdr/MR/CI/Taiga).
		saude, estadoSaude := s.avaliarSaudeFontesTx(ctx, tx, ondaID, proj, refNum)

		// 6. Registrar oferta de lote no cursor (somente quando OferecerLote && podeMutarCursor && perm.PodeOperar).
		oferecidoAte := cursorSeq
		if lacuna {
			oferecidoAte = 0
		}
		if len(eventos) > 0 {
			oferecidoAte = eventos[len(eventos)-1].Seq
		} else if reconciliar && maxSeq > oferecidoAte {
			oferecidoAte = maxSeq
		}
		loteID := offeredLote
		// Uma atualização isolada da cobertura não substitui o lote anterior.
		gravarOferta = len(eventos) > 0 || reconciliar || req.DesdeSeq != nil || renovarTitular
		if gravarOferta && req.OferecerLote && podeMutarCursor && perm.PodeOperar {
			// B2: não permite oferecer lote confirmável pulando eventos entre cursorSeq e desde.
			if !reconciliar && req.DesdeSeq != nil && *req.DesdeSeq > cursorSeq {
				return conflito("lacuna_nao_confirmavel",
					fmt.Sprintf("desde_seq %d pula eventos após o cursor confirmado %d; não é permitido oferecer lote com lacuna", *req.DesdeSeq, cursorSeq),
					"consulte a partir do cursor atual sem pular eventos ou use --somente-leitura")
			}
			loteID = gerarLoteID()
			agora := s.agora()
			novoTitular := ""
			novoVence := ""
			if req.Exclusivo && strings.TrimSpace(req.Titular) != "" {
				novoTitular = strings.TrimSpace(req.Titular)
				novoVence = s.relogio().Add(LeaseTitularCursorPadrao).UTC().Format(time.RFC3339)
			} else if leaseTitularAtivo && strings.TrimSpace(req.Titular) == titularAtivo {
				// B2: preserva titularidade vigente quando o próprio titular relê o lote.
				novoTitular = titularAtivo
				novoVence = titularVence
			}
			if !cursorExiste {
				_, err = tx.ExecContext(ctx, `INSERT INTO acompanhamento_cursor
					(usuario_id, consumidor, escopo_tipo, onda_id, projeto, ref, ciclo, maquina_id, geracao_historia,
					 ultimo_seq, oferecido_desde_seq, oferecido_ate_seq, oferecido_lote_id, titular_ativo, titular_vence_em, geracao, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
					usuarioID, consumidor, escopo, ondaID, proj, refNum, ciclo, hist,
					0, desde, oferecidoAte, loteID, novoTitular, novoVence, agora)
			} else {
				novoUltimo := cursorSeq
				if reconciliar && (motivoRec == "historia_alterada" || motivoRec == "cursor_acima_do_maximo") {
					novoUltimo = 0
				}
				// B2: vincula exatamente [oferecido_desde_seq, oferecido_ate_seq] à oferta atual (sem GREATEST!).
				_, err = tx.ExecContext(ctx, `UPDATE acompanhamento_cursor
					SET geracao_historia = ?, ultimo_seq = ?, oferecido_desde_seq = ?, oferecido_ate_seq = ?,
					    oferecido_lote_id = ?, titular_ativo = ?, titular_vence_em = ?, atualizado_em = ?
					WHERE usuario_id = ? AND consumidor = ? AND escopo_tipo = ? AND onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ? AND maquina_id = 0`,
					hist, novoUltimo, desde, oferecidoAte, loteID, novoTitular, novoVence, agora,
					usuarioID, consumidor, escopo, ondaID, proj, refNum, ciclo)
				if reconciliar && (motivoRec == "historia_alterada" || motivoRec == "cursor_acima_do_maximo") {
					cursorSeq = 0
				}
			}
			if err != nil {
				return err
			}
		}

		if s.ultima >= 33 && req.OferecerLote && !req.SomenteLeituraPura && perm.PodeOperar && !reconciliar && consumidor == "coordenador" {
			renovarCobertura, err = s.cobrirVigilancia(ctx, tx, ondaID, hist, proj, refNum, ciclo, podeMutarCursor)
			if err != nil {
				return err
			}
		}
		// 7. Montar resumo reconciliado na mesma transação quando necessário.
		var resumo *ResumoReconciliadoAcompanhamento
		if reconciliar {
			r, err := s.resumoReconciliadoTx(ctx, tx, ondaID, maxSeq)
			if err != nil {
				return err
			}
			resumo = &r
		}

		// 8. Classificar estado_espera final.
		estadoEspera := estadoSaude
		temRelevante := false
		for _, ev := range eventos {
			if !ev.Obsoleto && ev.Tipo != TipoEventoFonteRecuperada {
				temRelevante = true
				break
			}
		}
		if temRelevante {
			estadoEspera = EsperaMudancaRelevante
		} else if estadoEspera == "" {
			estadoEspera = EsperaNormal
		}

		usStr := ""
		if proj != "" && refNum > 0 {
			usStr = refs.US{Projeto: proj, Ref: refNum}.Chave()
		}
		if eventos == nil {
			eventos = []EventoAcompanhamento{}
		}
		resp = RespostaAcompanhamento{
			Versao:                  1,
			GeracaoHistoria:         hist,
			OndaID:                  ondaID,
			EscopoTipo:              escopo,
			US:                      usStr,
			EstadoEspera:            estadoEspera,
			CursorConfirmado:        cursorSeq,
			OferecidoAteSeq:         oferecidoAte,
			LoteID:                  loteID,
			MaxSeqAtual:             maxSeq,
			TemMais:                 temMais,
			ReconciliacaoNecessaria: reconciliar,
			LacunaHistorico:         lacuna,
			MotivoReconciliacao:     motivoRec,
			Eventos:                 eventos,
			SaudeFontes:             saude,
			Permissoes:              perm,
			ResumoReconciliado:      resumo,
		}
		return nil
	}

	// Revalidar dentro da escrita. Sondagens ociosas preservam o lote existente.
	err := s.ler(ctx, func(tx *tx) error { return executar(tx, false) })
	if err == nil && req.OferecerLote && !req.SomenteLeituraPura && resp.Permissoes.PodeOperar &&
		(gravarOferta || renovarCobertura) {
		err = s.escrever(ctx, func(tx *tx) error { return executar(tx, true) })
	}
	return resp, err
}

func (s *Store) ondaAbertaTx(ctx context.Context, tx *tx, coord string) (Onda, error) {
	var id int64
	cond, args := condicaoDono(ctx, "dono_id")
	q := `SELECT id FROM onda WHERE coordenador = ? AND encerrada_em IS NULL` + cond + ` ORDER BY id DESC LIMIT 1`
	err := tx.QueryRowContext(ctx, q, append([]any{coord}, args...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Onda{}, naoEncontrado("nenhuma onda aberta para o coordenador "+coord, "")
	}
	if err != nil {
		return Onda{}, err
	}
	return Onda{ID: id}, nil
}

func permissoesDaOndaTx(ctx context.Context, tx *tx, ondaID int64) PermissoesContexto {
	u, ok := UsuarioDoContexto(ctx)
	if !ok {
		return PermissoesContexto{PapelUsuario: "desenvolvedor", PodeOperar: true}
	}
	papel := "desenvolvedor"
	if u.Gerente {
		papel = "gerente"
	}
	pode := operarOnda(ctx, tx, ondaID) == nil
	return PermissoesContexto{
		PapelUsuario:       papel,
		PodeOperar:         pode,
		SomenteComunicacao: !pode && u.Gerente,
	}
}

func (s *Store) marcarEventosObsoletosTx(ctx context.Context, tx *tx, ondaID int64, eventos []EventoAcompanhamento) {
	if len(eventos) == 0 {
		return
	}
	// Carrega SHA mais recente conhecido por MR (via cache MR ou ci_observacao) e geração atual por reserva.
	shaAtualMR := map[string]string{}
	if rows, err := tx.QueryContext(ctx, `SELECT m.url, COALESCE(c.valor, '') FROM mr m
		JOIN us u ON u.projeto = m.projeto AND u.ref = m.ref
		LEFT JOIN cache c ON c.fonte = ? AND c.chave = m.url
		WHERE u.onda_id = ?`, FonteMR, ondaID); err == nil {
		for rows.Next() {
			var u, val string
			if rows.Scan(&u, &val) == nil && val != "" {
				if vc, ok := s.lerValorMRCache([]byte(val)); ok && vc.SHA != "" {
					shaAtualMR[u] = strings.ToLower(vc.SHA)
				}
			}
		}
		rows.Close()
	}

	geracaoReserva := map[int64]int64{}
	liberadaReserva := map[int64]bool{}
	venceReserva := map[int64]string{}
	if rows, err := tx.QueryContext(ctx, `SELECT id, geracao, liberada_em IS NOT NULL, vence_em FROM reserva WHERE onda_id = ?`, ondaID); err == nil {
		for rows.Next() {
			var id, ger int64
			var lib bool
			var vem string
			if rows.Scan(&id, &ger, &lib, &vem) == nil {
				geracaoReserva[id] = ger
				liberadaReserva[id] = lib
				venceReserva[id] = vem
			}
		}
		rows.Close()
	}

	// S1: carrega o maior seq de relatorio_entregue e estados de atividade/superação por (US, ciclo, rodada).
	maxSeqEntrega := map[string]int64{}
	if rows, err := tx.QueryContext(ctx, `SELECT projeto, ref, ciclo, rodada, MAX(seq) FROM acompanhamento_evento
		WHERE onda_id = ? AND tipo = ? AND (evidencia_json::jsonb->>'somente_metrica') IS DISTINCT FROM 'true'
		GROUP BY projeto, ref, ciclo, rodada`, ondaID, TipoEventoRelatorioEntregue); err == nil {
		for rows.Next() {
			var p string
			var r, c, rod int
			var mseq int64
			if rows.Scan(&p, &r, &c, &rod, &mseq) == nil {
				maxSeqEntrega[fmt.Sprintf("%s/%d:c%d:r%d", p, r, c, rod)] = mseq
			}
		}
		rows.Close()
	}
	estadoObsWorkingOuSuperado := map[string]string{}
	if rows, err := tx.QueryContext(ctx, `SELECT projeto, ref, ciclo, rodada, estado_observado, COALESCE(alerta_superado_em, atualizado_em)
		FROM acompanhamento_observacao_estado WHERE onda_id = ?`, ondaID); err == nil {
		for rows.Next() {
			var p, est, em string
			var r, c, rod int
			if rows.Scan(&p, &r, &c, &rod, &est, &em) == nil {
				if est == ObsEstadoWorking || est == ObsEstadoEntregaTardia {
					estadoObsWorkingOuSuperado[fmt.Sprintf("%s/%d:c%d:r%d", p, r, c, rod)] = em
				}
			}
		}
		rows.Close()
	}

	ciclos := map[string]int{}
	rodadaAtualUS := map[string]int{}
	if rows, err := tx.QueryContext(ctx, `SELECT u.projeto,u.ref,u.ciclo,COALESCE(MAX(r.rodada),0) FROM us u LEFT JOIN revisao_rodada r USING(projeto,ref,ciclo) WHERE u.onda_id=? GROUP BY u.projeto,u.ref,u.ciclo`, ondaID); err == nil {
		for rows.Next() {
			var p string
			var r, rod, ciclo int
			if rows.Scan(&p, &r, &ciclo, &rod) == nil {
				ciclos[refs.US{Projeto: p, Ref: r}.Chave()] = ciclo
				rodadaAtualUS[refs.US{Projeto: p, Ref: r}.Chave()] = rod
			}
		}
		rows.Close()
	}

	for i := range eventos {
		ev := &eventos[i]
		switch ev.Tipo {
		case esperaIncompleta, esperaVencida:
			var atual bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM espera_tecnica WHERE onda_id=? AND id=? AND geracao=? AND encerrada_em IS NULL AND escalada_em IS NOT NULL)`, ondaID, ev.Evidencia["espera_id"], ev.Evidencia["geracao"]).Scan(&atual); err != nil || !atual {
				ev.Obsoleto = true
				ev.MotivoObsoleto = "reavaliacao_superada"
				ev.AcaoPossivel = AcaoIgnorarObsoleto
			}
		case TipoEventoCIResultado:
			mrURL, _ := ev.Evidencia["mr_url"].(string)
			shaEv, _ := ev.Evidencia["sha"].(string)
			if atual, ok := shaAtualMR[mrURL]; ok && atual != "" && shaEv != "" && !strings.EqualFold(atual, shaEv) {
				ev.Obsoleto = true
				ev.MotivoObsoleto = "sha_superado"
				ev.AcaoPossivel = AcaoIgnorarObsoleto
			}
		case TipoEventoReservaProximaVencer, TipoEventoReservaVencida:
			if ridF, ok := ev.Evidencia["reserva_id"].(float64); ok {
				rid := int64(ridF)
				if liberadaReserva[rid] {
					ev.Obsoleto = true
					ev.MotivoObsoleto = "reserva_ja_liberada"
					ev.AcaoPossivel = AcaoIgnorarObsoleto
				} else if gerF, okG := ev.Evidencia["reserva_geracao"].(float64); okG {
					if gerAtual, okA := geracaoReserva[rid]; okA && int64(gerF) < gerAtual {
						ev.Obsoleto = true
						ev.MotivoObsoleto = "geracao_reserva_superada"
						ev.AcaoPossivel = AcaoIgnorarObsoleto
					}
				}
				// S4: se a reserva foi renovada na mesma geração (vence_em atual > vence_em do alerta), invalida o alerta antigo.
				if !ev.Obsoleto {
					if vEv, _ := ev.Evidencia["vence_em"].(string); vEv != "" {
						if vAt, okV := venceReserva[rid]; okV && vAt != "" && vAt > vEv {
							ev.Obsoleto = true
							ev.MotivoObsoleto = "reserva_renovada"
							ev.AcaoPossivel = AcaoIgnorarObsoleto
						}
					}
				}
			}
		case TipoEventoWorkerParado, TipoEventoFimBackground:
			if ev.US != "" && ev.Ciclo > 0 && ev.Rodada > 0 {
				k := fmt.Sprintf("%s:c%d:r%d", ev.US, ev.Ciclo, ev.Rodada)
				if mseq, ok := maxSeqEntrega[k]; ok && mseq > ev.Seq {
					ev.Obsoleto = true
					ev.MotivoObsoleto = "superado_por_relatorio_entregue"
					ev.AcaoPossivel = AcaoIgnorarObsoleto
				} else if emSup, ok := estadoObsWorkingOuSuperado[k]; ok && emSup >= ev.RegistradoEm {
					ev.Obsoleto = true
					ev.MotivoObsoleto = "superado_por_atividade_ou_entrega"
					ev.AcaoPossivel = AcaoIgnorarObsoleto
				}
			}
		case TipoEventoRelatorioEntregue, TipoEventoRelatorioInvalido:
			if ev.Ciclo > 0 && ciclos[ev.US] > ev.Ciclo {
				ev.Obsoleto = true
				ev.MotivoObsoleto = "ciclo_superado"
				ev.AcaoPossivel = AcaoIgnorarObsoleto
			} else if ev.US != "" && ev.Rodada > 0 {
				if rodAtual, ok := rodadaAtualUS[ev.US]; ok && ev.Rodada < rodAtual {
					ev.Obsoleto = true
					ev.MotivoObsoleto = "rodada_superada"
					ev.AcaoPossivel = AcaoIgnorarObsoleto
				}
			}
		}
	}
}

func (s *Store) avaliarSaudeFontesTx(ctx context.Context, tx *tx, ondaID int64, proj string, refNum int) ([]SaudeFonteAcompanhamento, string) {
	var saude []SaudeFonteAcompanhamento
	temIndisponivel := false
	temDesconhecido := false

	// 1. Máquina vinculada à onda e versão de API do daemon.
	var maqID sql.NullInt64
	_ = tx.QueryRowContext(ctx, `SELECT maquina_id FROM onda WHERE id = ?`, ondaID).Scan(&maqID)
	if maqID.Valid && maqID.Int64 > 0 {
		var hb sql.NullString
		var apiVer sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT m.ultimo_heartbeat, d.versao_cliente
			FROM maquina m
			LEFT JOIN maquina_api_diagnostico d ON d.maquina_id = m.id AND d.componente = 'daemon'
			WHERE m.id = ?`, maqID.Int64).Scan(&hb, &apiVer); err == nil {
			online := false
			var idadePtr *int64
			if hb.Valid && hb.String != "" {
				if t, errT := time.Parse(time.RFC3339, hb.String); errT == nil {
					idS := int64(s.relogio().Sub(t).Seconds())
					if idS < 0 {
						idS = 0
					}
					idadePtr = &idS
					offlineApos := s.OfflineApos
					if offlineApos <= 0 {
						offlineApos = OfflinePadrao
					}
					online = s.relogio().Sub(t) <= offlineApos
				}
			}
			sf := SaudeFonteAcompanhamento{
				Fonte:               "maquina_daemon",
				AtualizadoEm:        deNulo(hb),
				IdadeS:              idadePtr,
				CoberturaObservacao: true,
			}
			if apiVer.Valid && apiVer.Int64 > 0 {
				sf.DaemonVersaoAPI = int(apiVer.Int64)
				if apiVer.Int64 < 19 {
					sf.Status = "cobertura_ausente"
					sf.CodigoErro = "daemon_sem_produtor_v19"
					sf.Mensagem = fmt.Sprintf("daemon da máquina fala API v%d (sem produtor de acompanhamento v19)", apiVer.Int64)
					sf.CoberturaObservacao = false
					temDesconhecido = true
				}
			}
			if !online {
				sf.Status = "desconhecido"
				sf.CodigoErro = "maquina_offline"
				sf.Mensagem = "máquina executora da onda está offline"
				sf.CoberturaObservacao = false
				temDesconhecido = true
			} else if sf.Status == "" {
				sf.Status = "saudavel"
			}
			saude = append(saude, sf)
		}
	}

	// 2. Cache Herdr da máquina da onda (S5: cache.go grava a chave decimal strconv.FormatInt(maqID, 10)).
	var herdrVal, herdrEm, herdrErroCod, herdrErroMsg sql.NullString
	var herdrErr error
	if maqID.Valid && maqID.Int64 > 0 {
		herdrErr = tx.QueryRowContext(ctx, `SELECT valor, valor_em, erro_codigo, erro_mensagem FROM cache WHERE fonte = ? AND chave = ?`,
			FonteHerdr, strconv.FormatInt(maqID.Int64, 10)).Scan(&herdrVal, &herdrEm, &herdrErroCod, &herdrErroMsg)
		if errors.Is(herdrErr, sql.ErrNoRows) {
			herdrErr = tx.QueryRowContext(ctx, `SELECT valor, valor_em, erro_codigo, erro_mensagem FROM cache WHERE fonte = ? AND chave = ''`, FonteHerdr).Scan(&herdrVal, &herdrEm, &herdrErroCod, &herdrErroMsg)
		}
	} else {
		herdrErr = tx.QueryRowContext(ctx, `SELECT valor, valor_em, erro_codigo, erro_mensagem FROM cache WHERE fonte = ? AND chave = ''`, FonteHerdr).Scan(&herdrVal, &herdrEm, &herdrErroCod, &herdrErroMsg)
	}
	sfHerdr := SaudeFonteAcompanhamento{Fonte: FonteHerdr, CoberturaObservacao: true}
	switch {
	case errors.Is(herdrErr, sql.ErrNoRows):
		sfHerdr.Status = "desconhecido"
		sfHerdr.CodigoErro = "sem_primeira_leitura"
		sfHerdr.Mensagem = "Herdr ainda sem primeira leitura registrada"
		temDesconhecido = true
	case herdrErr != nil:
		sfHerdr.Status = "desconhecido"
		temDesconhecido = true
	default:
		sfHerdr.AtualizadoEm = deNulo(herdrEm)
		if herdrErroCod.Valid && herdrErroCod.String != "" {
			sfHerdr.Status = "indisponivel"
			sfHerdr.CodigoErro = herdrErroCod.String
			sfHerdr.Mensagem = herdrErroMsg.String
			temIndisponivel = true
		}
		if sfHerdr.Status == "" {
			sfHerdr.Status = "saudavel"
		}
	}
	saude = append(saude, sfHerdr)

	// 3. MRs da onda/US (permite exibir saúde degradada de uma US junto a eventos de outra US).
	qMR := `SELECT m.projeto, m.ref, m.url, c.valor_em, c.erro_codigo, c.erro_mensagem FROM mr m
		JOIN us u ON u.projeto = m.projeto AND u.ref = m.ref
		LEFT JOIN cache c ON c.fonte = ? AND c.chave = m.url
		WHERE u.onda_id = ?`
	argsMR := []any{FonteMR, ondaID}
	if proj != "" && refNum > 0 {
		qMR += ` AND m.projeto = ? AND m.ref = ?`
		argsMR = append(argsMR, proj, refNum)
	}
	if rows, err := tx.QueryContext(ctx, qMR, argsMR...); err == nil {
		for rows.Next() {
			var mp, murl string
			var mref int
			var vem, verrCod, verrMsg sql.NullString
			if rows.Scan(&mp, &mref, &murl, &vem, &verrCod, &verrMsg) == nil {
				usStr := refs.US{Projeto: mp, Ref: mref}.Chave()
				if verrCod.Valid && verrCod.String != "" {
					saude = append(saude, SaudeFonteAcompanhamento{
						Fonte:               FonteMR,
						Status:              "indisponivel",
						US:                  usStr,
						CodigoErro:          verrCod.String,
						Mensagem:            verrMsg.String,
						AtualizadoEm:        deNulo(vem),
						CoberturaObservacao: true,
					})
					temIndisponivel = true
				} else if !vem.Valid || vem.String == "" {
					saude = append(saude, SaudeFonteAcompanhamento{
						Fonte:               FonteMR,
						Status:              "desconhecido",
						US:                  usStr,
						CodigoErro:          "sem_primeira_leitura",
						Mensagem:            "MR ainda sem primeira leitura de cache",
						CoberturaObservacao: true,
					})
					temDesconhecido = true
				}
			}
		}
		rows.Close()
	}

	// 4. Último estado de fonte_indisponivel / estado_desconhecido registrado no feed sem recuperação posterior.
	// S5: isola por US quando a consulta é por US (não vaza indisponibilidade de outra US no recorte).
	qSaude := `SELECT tipo, projeto, ref, evidencia_json, registrado_em
		FROM acompanhamento_evento
		WHERE onda_id = ? AND tipo IN (?, ?, ?)`
	argsSaude := []any{ondaID, TipoEventoFonteIndisponivel, TipoEventoFonteRecuperada, TipoEventoEstadoDesconhecido}
	if proj != "" && refNum > 0 {
		qSaude += ` AND ((projeto = ? AND ref = ?) OR (projeto = '' AND ref = 0))`
		argsSaude = append(argsSaude, proj, refNum)
	}
	qSaude += ` ORDER BY seq DESC LIMIT 50`
	if rows, err := tx.QueryContext(ctx, qSaude, argsSaude...); err == nil {
		vistos := map[string]bool{}
		for rows.Next() {
			var tp, ep, evJSON, regEm string
			var er int
			if rows.Scan(&tp, &ep, &er, &evJSON, &regEm) == nil {
				var evM map[string]any
				_ = json.Unmarshal([]byte(evJSON), &evM)
				fonte, _ := evM["fonte"].(string)
				chave := fmt.Sprintf("%s:%d:%s", ep, er, fonte)
				if vistos[chave] {
					continue
				}
				vistos[chave] = true
				if tp == TipoEventoFonteRecuperada {
					continue
				}
				usStr := ""
				if ep != "" && er > 0 {
					usStr = refs.US{Projeto: ep, Ref: er}.Chave()
				}
				cod, _ := evM["motivo_codigo"].(string)
				if tp == TipoEventoFonteIndisponivel {
					temIndisponivel = true
					saude = append(saude, SaudeFonteAcompanhamento{
						Fonte:               fonte,
						Status:              "indisponivel",
						US:                  usStr,
						CodigoErro:          cod,
						AtualizadoEm:        &regEm,
						CoberturaObservacao: true,
					})
				} else if tp == TipoEventoEstadoDesconhecido {
					temDesconhecido = true
					saude = append(saude, SaudeFonteAcompanhamento{
						Fonte:               fonte,
						Status:              "desconhecido",
						US:                  usStr,
						CodigoErro:          cod,
						AtualizadoEm:        &regEm,
						CoberturaObservacao: true,
					})
				}
			}
		}
		rows.Close()
	}

	switch {
	case temIndisponivel:
		return saude, EsperaFonteIndisponivel
	case temDesconhecido:
		return saude, EsperaEstadoDesconhecido
	default:
		return saude, EsperaNormal
	}
}

func (s *Store) resumoReconciliadoTx(ctx context.Context, tx *tx, ondaID, maxSeq int64) (ResumoReconciliadoAcompanhamento, error) {
	ondas, err := s.carregarOndas(ctx, tx, "WHERE id = ?", ondaID)
	if err != nil {
		return ResumoReconciliadoAcompanhamento{}, err
	}
	if len(ondas) == 0 {
		return ResumoReconciliadoAcompanhamento{}, naoEncontrado(fmt.Sprintf("onda #%d não encontrada", ondaID), "")
	}
	o := ondas[0]
	prox := proxima(o)
	acao := AcaoContexto{Acao: "aguardar", Motivo: prox.Motivo}
	if len(prox.Elegiveis) > 0 {
		u := prox.Elegiveis[0]
		acao = AcaoContexto{Acao: "despachar", US: &u, Motivo: "US elegível na onda"}
	}
	porStatus := map[string]int{}
	for _, u := range o.US {
		porStatus[u.Status]++
	}
	var pendAb, pendResp int
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN p.resolvida_em IS NULL AND p.respondida_em IS NULL THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN p.resolvida_em IS NULL AND p.respondida_em IS NOT NULL THEN 1 ELSE 0 END), 0)
		FROM pendencia p JOIN us u ON u.projeto = p.projeto AND u.ref = p.ref
		WHERE u.onda_id = ?`, ondaID).Scan(&pendAb, &pendResp); err != nil {
		return ResumoReconciliadoAcompanhamento{}, err
	}

	agora := s.agora()
	var resAtivas, resVenc int
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN vence_em > ? THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN vence_em <= ? THEN 1 ELSE 0 END), 0)
		FROM reserva WHERE onda_id = ? AND liberada_em IS NULL`, agora, agora, ondaID).Scan(&resAtivas, &resVenc); err != nil {
		return ResumoReconciliadoAcompanhamento{}, err
	}

	return ResumoReconciliadoAcompanhamento{
		MarcoSuperiorSeq:  maxSeq,
		ProximaAcao:       acao,
		PendenciasAbertas: pendAb,
		PendenciasResp:    pendResp,
		ReservasAtivas:    resAtivas,
		ReservasVencidas:  resVenc,
		USPorStatus:       porStatus,
	}, nil
}

// ConfirmarCursorAcompanhamento confirma explicitamente um prefixo oferecido e processado
// pelo usuário autenticado. Valida geração de história, limite efetivamente oferecido, posição
// esperada e titularidade.
func (s *Store) ConfirmarCursorAcompanhamento(ctx context.Context, req PedidoConfirmacaoCursor) (ResultadoConfirmacaoCursor, error) {
	consumidor := strings.TrimSpace(req.Consumidor)
	if consumidor == "" {
		consumidor = "padrao"
	}
	if req.OndaID <= 0 && (req.US == nil || req.US.Projeto == "" || req.US.Ref <= 0) {
		return ResultadoConfirmacaoCursor{}, usoAcomp("informe onda_id ou us")
	}
	if req.ConfirmarSeq < 0 || req.EsperadoSeq < 0 {
		return ResultadoConfirmacaoCursor{}, usoAcomp("sequência do cursor não pode ser negativa")
	}
	if strings.TrimSpace(req.GeracaoHistoria) == "" {
		return ResultadoConfirmacaoCursor{}, usoAcomp("geracao_historia obrigatória na confirmação do cursor")
	}

	var res ResultadoConfirmacaoCursor
	err := s.escrever(ctx, func(tx *tx) error {
		ondaID := req.OndaID
		if req.US != nil && req.US.Projeto != "" && req.US.Ref > 0 {
			alvo, err := operarUS(ctx, tx, *req.US, nil)
			if err != nil {
				return err
			}
			ondaID = alvo.ondaID
		} else {
			if err := operarOnda(ctx, tx, ondaID); err != nil {
				return err
			}
		}

		histAtual, err := s.obterOuCriarHistoriaTx(ctx, tx)
		if err != nil {
			return err
		}
		if req.GeracaoHistoria != histAtual {
			return conflito("historia_alterada",
				fmt.Sprintf("história informada %q diverge da história atual %q", req.GeracaoHistoria, histAtual),
				"releia o acompanhamento para reconciliar o estado atual")
		}

		escopo, proj, refNum, ciclo := "onda", "", 0, req.Ciclo
		if req.US != nil && req.US.Projeto != "" && req.US.Ref > 0 {
			escopo, proj, refNum = "us", req.US.Projeto, req.US.Ref
		}
		usuarioID := usuarioChaveCursor(ctx)

		var id, ultimoSeq, offeredDesde, offeredSeq, gerCursor int64
		var offeredLote, titularAtivo, titularVence string
		err = tx.QueryRowContext(ctx, `SELECT id, ultimo_seq, oferecido_desde_seq, oferecido_ate_seq, oferecido_lote_id, titular_ativo, titular_vence_em, geracao
			FROM acompanhamento_cursor
			WHERE usuario_id = ? AND consumidor = ? AND escopo_tipo = ? AND onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ? AND maquina_id = 0`,
			usuarioID, consumidor, escopo, ondaID, proj, refNum, ciclo).Scan(
			&id, &ultimoSeq, &offeredDesde, &offeredSeq, &offeredLote, &titularAtivo, &titularVence, &gerCursor)
		if errors.Is(err, sql.ErrNoRows) {
			return conflito("cursor_nao_oferecido",
				"não há lote oferecido para este consumidor e escopo",
				"consulte os eventos com oferta de lote antes de confirmar o cursor")
		}
		if err != nil {
			return err
		}

		// B2: se há titular exclusivo vigente, exige correspondência exata (omitir titular é recusado).
		if titularAtivo != "" && titularVence != "" {
			if tv, errT := time.Parse(time.RFC3339, titularVence); errT == nil && tv.After(s.relogio()) {
				if strings.TrimSpace(req.Titular) != titularAtivo {
					return conflito("cursor_titular_divergente",
						"outro titular detém o lote ativo deste cursor (informe o titular correspondente)",
						"releia o acompanhamento antes de confirmar")
				}
			}
		}

		// B2: exige lote_id explícito compatível com a oferta efetiva.
		if offeredLote != "" && strings.TrimSpace(req.LoteID) != offeredLote {
			return conflito("lote_divergente",
				fmt.Sprintf("lote %q diverge do lote oferecido %q", req.LoteID, offeredLote),
				"releia o acompanhamento e informe o lote_id da oferta atual")
		}

		// Repetição exata é inerte (idempotente).
		if req.ConfirmarSeq == ultimoSeq {
			res = ResultadoConfirmacaoCursor{
				Alterado:        false,
				GeracaoHistoria: histAtual,
				UltimoSeq:       ultimoSeq,
				OferecidoAteSeq: offeredSeq,
				GeracaoCursor:   gerCursor,
			}
			return nil
		}

		if offeredDesde > ultimoSeq {
			return conflito("lacuna_nao_confirmavel",
				fmt.Sprintf("a oferta iniciou em %d acima do cursor confirmado %d", offeredDesde, ultimoSeq),
				"releia o acompanhamento a partir do cursor confirmado")
		}
		if req.ConfirmarSeq > offeredSeq {
			return conflito("cursor_acima_do_oferecido",
				fmt.Sprintf("não é permitido confirmar seq %d acima do limite oferecido %d", req.ConfirmarSeq, offeredSeq),
				"confirme apenas até o último evento efetivamente recebido")
		}
		if req.ConfirmarSeq < ultimoSeq {
			return conflito("cursor_retrocesso",
				fmt.Sprintf("não é permitido retroceder cursor de %d para %d", ultimoSeq, req.ConfirmarSeq),
				"releia o acompanhamento a partir do cursor atual")
		}
		if req.EsperadoSeq != ultimoSeq {
			return conflito("cursor_conflito",
				fmt.Sprintf("cursor esperado %d diverge do cursor atual %d", req.EsperadoSeq, ultimoSeq),
				"releia o acompanhamento antes de confirmar")
		}

		novaGer := gerCursor + 1
		if _, err := tx.ExecContext(ctx, `UPDATE acompanhamento_cursor
			SET ultimo_seq = ?, geracao = ?, titular_ativo = '', titular_vence_em = '', atualizado_em = ?
			WHERE id = ?`, req.ConfirmarSeq, novaGer, s.agora(), id); err != nil {
			return err
		}
		res = ResultadoConfirmacaoCursor{
			Alterado:        true,
			GeracaoHistoria: histAtual,
			UltimoSeq:       req.ConfirmarSeq,
			OferecidoAteSeq: offeredSeq,
			GeracaoCursor:   novaGer,
		}
		return nil
	})
	return res, err
}

// RegistrarMetricaAcompanhamento grava uma amostra de métricas internas deduplicada por chave_amostra.
func (s *Store) RegistrarMetricaAcompanhamento(ctx context.Context, m AmostraMetricaAcompanhamento) (bool, error) {
	if strings.TrimSpace(m.ChaveAmostra) == "" {
		return false, usoAcomp("chave_amostra obrigatória")
	}
	if m.OndaID <= 0 {
		return false, usoAcomp("onda_id obrigatório")
	}
	switch m.Origem {
	case "daemon", "consumidor", "enriquecedor", "ci_observador", "adaptador":
	default:
		return false, usoAcomp("origem de métrica inválida")
	}
	var inserida bool
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, m.OndaID); err != nil {
			return err
		}
		proj, refNum := "", 0
		if m.US != nil && m.US.Projeto != "" && m.US.Ref > 0 {
			alvo, err := operarUS(ctx, tx, *m.US, nil)
			if err != nil {
				return err
			}
			if alvo.ondaID != m.OndaID {
				return conflito("us_fora_da_onda", "US não pertence à onda informada", "informe a onda correta")
			}
			proj, refNum = alvo.Projeto, alvo.Ref
		}
		maqID := int64(0)
		if mID, err := maquinaLida(ctx, tx); err == nil && mID > 0 {
			maqID = mID
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO acompanhamento_metrica
			(chave_amostra, onda_id, projeto, ref, maquina_id, origem,
			 chamadas_forja_github, chamadas_forja_gitlab, chamadas_herdr, chamadas_cache_em_dia,
			 latencia_obs_ms, latencia_entrega_ms, eventos_emitidos, eventos_deduplicados, eventos_reapresentados, eventos_perdidos, registrado_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (chave_amostra) DO NOTHING`,
			m.ChaveAmostra, m.OndaID, proj, refNum, maqID, m.Origem,
			m.ChamadasForjaGitHub, m.ChamadasForjaGitLab, m.ChamadasHerdr, m.ChamadasCacheEmDia,
			m.LatenciaObsMS, m.LatenciaEntregaMS, m.EventosEmitidos, m.EventosDeduplicados, m.EventosReapresentado, m.EventosPerdidos, s.agora())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		inserida = n > 0
		return nil
	})
	return inserida, err
}

// ConsultarMetricasAcompanhamento agrega custos internos, latências (P50/P90/máximo) e perdas
// aplicando papel.go antes de agregar.
func (s *Store) ConsultarMetricasAcompanhamento(ctx context.Context, f FiltroMetricasAcompanhamento) (ResumoMetricasAcompanhamento, error) {
	if f.OndaID <= 0 {
		return ResumoMetricasAcompanhamento{}, usoAcomp("onda_id obrigatório")
	}
	res := ResumoMetricasAcompanhamento{OndaID: f.OndaID}
	err := s.ler(ctx, func(tx *tx) error {
		if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
			return err
		}
		q := `SELECT chamadas_forja_github, chamadas_forja_gitlab, chamadas_herdr, chamadas_cache_em_dia,
			latencia_obs_ms, latencia_entrega_ms, eventos_emitidos, eventos_deduplicados, eventos_reapresentados, eventos_perdidos
			FROM acompanhamento_metrica WHERE onda_id = ?`
		args := []any{f.OndaID}
		if f.US != nil && f.US.Projeto != "" && f.US.Ref > 0 {
			q += ` AND projeto = ? AND ref = ?`
			args = append(args, f.US.Projeto, f.US.Ref)
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var latObs, latEnt []int64
		for rows.Next() {
			var gh, gl, hd, ca, em, dd, rp, pd int64
			var lo, le sql.NullInt64
			if err := rows.Scan(&gh, &gl, &hd, &ca, &lo, &le, &em, &dd, &rp, &pd); err != nil {
				return err
			}
			res.Amostras++
			res.ChamadasForjaGitHub += gh
			res.ChamadasForjaGitLab += gl
			res.ChamadasHerdr += hd
			res.ChamadasCacheEmDia += ca
			res.EventosEmitidos += em
			res.EventosDeduplicados += dd
			res.EventosReapresentados += rp
			res.EventosPerdidos += pd
			if lo.Valid {
				latObs = append(latObs, lo.Int64)
			}
			if le.Valid {
				latEnt = append(latEnt, le.Int64)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		res.AmostrasLatenciaObs = len(latObs)
		res.LatenciaObsP50MS, res.LatenciaObsP90MS, res.LatenciaObsMaxMS = percentisInt64(latObs)
		res.AmostrasLatenciaEntreg = len(latEnt)
		res.LatenciaEntregaP50MS, res.LatenciaEntregaP90MS, res.LatenciaEntregaMaxMS = percentisInt64(latEnt)
		return nil
	})
	return res, err
}

func percentisInt64(vals []int64) (p50, p90, max *int64) {
	if len(vals) == 0 {
		return nil, nil, nil
	}
	cp := append([]int64(nil), vals...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	pick := func(p float64) *int64 {
		idx := int(math.Ceil(p*float64(len(cp)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(cp) {
			idx = len(cp) - 1
		}
		v := cp[idx]
		return &v
	}
	m := cp[len(cp)-1]
	return pick(0.50), pick(0.90), &m
}
