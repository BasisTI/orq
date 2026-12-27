package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Estados da máquina de despacho recuperável (US #148).
const (
	DespachoReservado       = "reservado"
	DespachoPreparando      = "preparando"
	DespachoProntoParaEnvio = "pronto_para_envio"
	DespachoEmEnvio         = "em_envio"
	DespachoEnviado         = "enviado"
	DespachoEntregaIncerta  = "entrega_incerta"
	DespachoConcluido       = "concluido"
	DespachoFalhaParcial    = "falha_parcial"
	DespachoCancelado       = "cancelado"
	DespachoSuperado        = "superado"
)

// Estados da máquina de transição entre implementação e revisão (US #148).
const (
	TransicaoEmAndamento           = "em_andamento"
	TransicaoAguardandoSucessor    = "aguardando_sucessor"
	TransicaoAguardandoCI          = "aguardando_ci"
	TransicaoAguardandoMergeHumano = "aguardando_merge_humano"
	TransicaoAguardandoRedesenho   = "aguardando_redesenho"
	TransicaoAguardandoDecisao     = "aguardando_decisao"
	TransicaoImpedida              = "impedida"
	TransicaoConcluida             = "concluida"
	TransicaoSuperada              = "superada"
)

// Estados de lock durável por efeito local.
const (
	EfeitoEmAndamento = "em_andamento"
	EfeitoConcluido   = "concluido"
	EfeitoIncerto     = "incerto"
)

// DespachoExecucao representa o estado durável e recuperável de uma tentativa de despacho.
// TokenEnvio é omitido em consultas, planos, diário e replays.
type DespachoExecucao struct {
	ID                 int64   `json:"id"`
	ChaveIdempotente   string  `json:"chave_idempotente"`
	ConteudoHash       string  `json:"conteudo_hash"`
	OndaID             int64   `json:"onda_id"`
	Projeto            string  `json:"projeto"`
	Ref                int     `json:"ref"`
	US                 string  `json:"us"`
	Ciclo              int     `json:"ciclo"`
	Rodada             int     `json:"rodada"`
	Papel              string  `json:"papel"`
	Tentativa          int     `json:"tentativa"`
	Coordenador        string  `json:"coordenador"`
	MaquinaID          int64   `json:"maquina_id"`
	TitularExecucao    string  `json:"titular_execucao"`
	ReservaID          *int64  `json:"reserva_id,omitempty"`
	ReservaGeracao     *int64  `json:"reserva_geracao,omitempty"`
	DespachoControleID *int64  `json:"despacho_controle_id,omitempty"`
	TransicaoOrigemID  *int64  `json:"transicao_origem_id,omitempty"`
	VersaoEntrega      int     `json:"versao_entrega"`
	PRURL              string  `json:"pr_url,omitempty"`
	SHA                string  `json:"sha,omitempty"`
	PoliticaHash       string  `json:"politica_hash,omitempty"`
	EscopoEfetivo      string  `json:"escopo_efetivo,omitempty"`
	Worktree           *string `json:"worktree,omitempty"`
	Branch             *string `json:"branch,omitempty"`
	WorkspaceID        *string `json:"workspace_id,omitempty"`
	TabID              *string `json:"tab_id,omitempty"`
	PaneID             *string `json:"pane_id,omitempty"`
	AgenteNome         *string `json:"agente_nome,omitempty"`
	SessaoID           *string `json:"sessao_id,omitempty"`
	ModeloEsperado     *string `json:"modelo_esperado,omitempty"`
	FamiliaEsperada    *string `json:"familia_esperada,omitempty"`
	ModeloObservado    *string `json:"modelo_observado,omitempty"`
	FamiliaObservada   *string `json:"familia_observada,omitempty"`
	PacoteCaminho      *string `json:"pacote_caminho,omitempty"`
	PacoteHash         *string `json:"pacote_hash,omitempty"`
	EtapaAtual         string  `json:"etapa_atual"`
	EfeitoPendente     *string `json:"efeito_pendente,omitempty"`
	EvidenciaEntrega   *string `json:"evidencia_entrega,omitempty"`
	Estado             string  `json:"estado"`
	MotivoErro         *string `json:"motivo_erro,omitempty"`
	SuperadoPorID      *int64  `json:"superado_por_id,omitempty"`
	CriadoEm           string  `json:"criado_em"`
	AtualizadoEm       string  `json:"atualizado_em"`
	EnviadoEm          *string `json:"enviado_em,omitempty"`
	ConcluidoEm        *string `json:"concluido_em,omitempty"`
}

// PedidoPlanoDespacho define os parâmetros somente leitura para planejar um despacho na Central.
type PedidoPlanoDespacho struct {
	OndaID         int64  `json:"onda_id,omitempty"`
	Ciclo          *int   `json:"ciclo,omitempty"`
	Rodada         int    `json:"rodada"`
	Papel          string `json:"papel"`
	Tentativa      int    `json:"tentativa"`
	VersaoEntrega  int    `json:"versao_entrega,omitempty"`
	PRURL          string `json:"pr_url,omitempty"`
	SHA            string `json:"sha,omitempty"`
	PoliticaHash   string `json:"politica_hash,omitempty"`
	EscopoContrato string `json:"escopo_contrato,omitempty"`
	PacoteHash     string `json:"pacote_hash,omitempty"`
	ExigePrevia    bool   `json:"exige_previa,omitempty"`
	PreviaAprovada bool   `json:"previa_aprovada,omitempty"`
}

// BloqueioFluxo descreve um impedimento verificável no plano ou na execução.
type BloqueioFluxo struct {
	Codigo   string `json:"codigo"`
	Causa    string `json:"causa"`
	Recovery string `json:"recovery,omitempty"`
}

// PlanoDespacho é o diagnóstico somente leitura devolvido pela Central antes de qualquer efeito.
type PlanoDespacho struct {
	SomenteLeitura   bool              `json:"somente_leitura"`
	Elegivel         bool              `json:"elegivel"`
	PodeOperar       bool              `json:"pode_operar"`
	OndaID           int64             `json:"onda_id"`
	US               string            `json:"us"`
	Ciclo            int               `json:"ciclo"`
	Rodada           int               `json:"rodada"`
	Papel            string            `json:"papel"`
	Tentativa        int               `json:"tentativa"`
	ChaveIdempotente string            `json:"chave_idempotente"`
	ConteudoHash     string            `json:"conteudo_hash"`
	AutorizacaoOnda  string            `json:"autorizacao_onda"`
	EscopoEfetivo    string            `json:"escopo_efetivo"`
	Capacidade       Capacidade        `json:"capacidade"`
	Existente        *DespachoExecucao `json:"existente,omitempty"`
	Bloqueios        []BloqueioFluxo   `json:"bloqueios,omitempty"`
}

// PedidoIniciarDespacho reivindica ou recupera uma execução de despacho na Central.
type PedidoIniciarDespacho struct {
	ChaveIdempotente   string `json:"chave_idempotente,omitempty"`
	Ciclo              *int   `json:"ciclo,omitempty"`
	Rodada             int    `json:"rodada"`
	Papel              string `json:"papel"`
	Tentativa          int    `json:"tentativa"`
	TitularExecucao    string `json:"titular_execucao"`
	ReservaID          int64  `json:"reserva_id"`
	ReservaGeracao     int64  `json:"reserva_geracao"`
	DespachoControleID *int64 `json:"despacho_controle_id,omitempty"`
	TransicaoOrigemID  *int64 `json:"transicao_origem_id,omitempty"`
	VersaoEntrega      int    `json:"versao_entrega,omitempty"`
	PRURL              string `json:"pr_url,omitempty"`
	SHA                string `json:"sha,omitempty"`
	PoliticaHash       string `json:"politica_hash,omitempty"`
	EscopoContrato     string `json:"escopo_contrato,omitempty"`
	PacoteCaminho      string `json:"pacote_caminho,omitempty"`
	PacoteHash         string `json:"pacote_hash,omitempty"`
	ModeloEsperado     string `json:"modelo_esperado,omitempty"`
	FamiliaEsperada    string `json:"familia_esperada,omitempty"`
	SuperarAnteriorID  *int64 `json:"superar_anterior_id,omitempty"`
	ExigePrevia        bool   `json:"exige_previa,omitempty"`
	PreviaAprovada     bool   `json:"previa_aprovada,omitempty"`
}

// ResultadoDespachoExecucao indica se a execução foi criada agora ou reaproveitada idempotentemente.
type ResultadoDespachoExecucao struct {
	Execucao      DespachoExecucao `json:"execucao"`
	Reaproveitada bool             `json:"reaproveitada"`
}

// AtualizacaoDespachoExecucao persiste o avanço de etapa de uma tentativa sob fencing.
// Atualizações comuns de etapa ou erro não alteram destino; para compatibilidade com clientes
// antigos, campos de destino só são aceitos quando repetem exatamente o vínculo já gravado.
type AtualizacaoDespachoExecucao struct {
	ID               int64   `json:"id"`
	TitularExecucao  string  `json:"titular_execucao"`
	ReservaGeracao   int64   `json:"reserva_geracao"`
	EstadoEsperado   string  `json:"estado_esperado,omitempty"`
	EtapaAtual       string  `json:"etapa_atual,omitempty"`
	Estado           string  `json:"estado,omitempty"`
	EfeitoPendente   *string `json:"efeito_pendente,omitempty"`
	LimparEfeito     bool    `json:"limpar_efeito,omitempty"`
	Worktree         *string `json:"worktree,omitempty"`
	Branch           *string `json:"branch,omitempty"`
	WorkspaceID      *string `json:"workspace_id,omitempty"`
	TabID            *string `json:"tab_id,omitempty"`
	PaneID           *string `json:"pane_id,omitempty"`
	AgenteNome       *string `json:"agente_nome,omitempty"`
	SessaoID         *string `json:"sessao_id,omitempty"`
	ModeloObservado  *string `json:"modelo_observado,omitempty"`
	FamiliaObservada *string `json:"familia_observada,omitempty"`
	PacoteCaminho    *string `json:"pacote_caminho,omitempty"`
	PacoteHash       *string `json:"pacote_hash,omitempty"`
	MotivoErro       *string `json:"motivo_erro,omitempty"`
}

// PedidoVinculoDestinoDespacho fixa de forma controlada e imutável o destino da tentativa
// (workspace, tab, painel esperado, agente e sessão) sob titular, reserva vigente e geração.
// Repetir o mesmo valor é idempotente; omissão preserva o valor existente; vazio explícito,
// espaços e alteração de identidade são recusados.
type PedidoVinculoDestinoDespacho struct {
	ID              int64   `json:"id"`
	TitularExecucao string  `json:"titular_execucao"`
	ReservaGeracao  int64   `json:"reserva_geracao"`
	EtapaAtual      string  `json:"etapa_atual,omitempty"`
	WorkspaceID     *string `json:"workspace_id,omitempty"`
	TabID           *string `json:"tab_id,omitempty"`
	PaneID          *string `json:"pane_id,omitempty"`
	AgenteNome      *string `json:"agente_nome,omitempty"`
	SessaoID        *string `json:"sessao_id,omitempty"`
}

// PedidoEnvioDespacho solicita o token exclusivo de envio antes de chamar herdr-workers.sh prompt.
type PedidoEnvioDespacho struct {
	ID              int64  `json:"id"`
	TitularExecucao string `json:"titular_execucao"`
	ReservaGeracao  int64  `json:"reserva_geracao"`
	PaneID          string `json:"pane_id"`
	AgenteNome      string `json:"agente_nome"`
	SessaoID        string `json:"sessao_id,omitempty"`
	SHA             string `json:"sha,omitempty"`
	// ItensAplicados é o subconjunto explícito de itens de lote que este envio aplica, cada um com a
	// versão exata da resposta (S4). Só eles são consumidos após a confirmação; sem seleção explícita
	// nenhum item é consumido (a seleção nunca é inferida do texto do prompt).
	ItensAplicados []ItemAplicadoLote `json:"itens_aplicados,omitempty"`
}

// ItemAplicadoLote identifica um item de lote de pendência aplicado por um efeito, com a versão
// imutável da resposta escolhida. PendenciaNumero é opcional quando o código é único no escopo.
type ItemAplicadoLote struct {
	Codigo          string `json:"codigo"`
	Versao          int    `json:"versao"`
	PendenciaNumero int    `json:"pendencia_numero,omitempty"`
}

// ResultadoEnvioDespacho entrega o TokenEnvio exclusivamente ao titular vencedor da reivindicação.
type ResultadoEnvioDespacho struct {
	Execucao   DespachoExecucao `json:"execucao"`
	TokenEnvio string           `json:"token_envio"`
}

// PedidoConfirmacaoEnvioDespacho fecha a etapa de envio (entregue, timeout reconciliado, recusa pré-envio ou incerto).
type PedidoConfirmacaoEnvioDespacho struct {
	ID                 int64  `json:"id"`
	TitularExecucao    string `json:"titular_execucao"`
	TokenEnvio         string `json:"token_envio,omitempty"`
	Resultado          string `json:"resultado"` // entregue | entregue_timeout | recusado_pre_envio | nao_confirmado | reconciliado
	Evidencia          string `json:"evidencia,omitempty"`
	Motivo             string `json:"motivo,omitempty"`
	SessaoObservada    string `json:"sessao_observada,omitempty"`
	ConfirmacaoAtomica bool   `json:"confirmacao_atomica,omitempty"` // US #180 R9: projeta US + telemetria atomicamente na mesma tx
}

// PedidoEfeitoDespacho reivindica ou conclui exclusividade de um efeito local (aba, recursos.json, etapa).
type PedidoEfeitoDespacho struct {
	Chave         string   `json:"chave"`
	Titular       string   `json:"titular"`
	DespachoID    *int64   `json:"despacho_id,omitempty"`
	OndaID        int64    `json:"onda_id,omitempty"`
	US            *refs.US `json:"us,omitempty"`
	TTLSegundos   int      `json:"ttl_segundos,omitempty"`
	Estado        string   `json:"estado,omitempty"` // concluido | incerto
	ResultadoJSON string   `json:"resultado_json,omitempty"`
	Reconciliar   bool     `json:"reconciliar,omitempty"`
	Liberar       bool     `json:"liberar,omitempty"`
}

// EfeitoDespachoLock representa o estado persistido de um efeito local serializado.
type EfeitoDespachoLock struct {
	Chave         string  `json:"chave"`
	Titular       string  `json:"titular"`
	DespachoID    *int64  `json:"despacho_id,omitempty"`
	Estado        string  `json:"estado"`
	ResultadoJSON *string `json:"resultado_json,omitempty"`
	VenceEm       string  `json:"vence_em"`
	AtualizadoEm  string  `json:"atualizado_em"`
	JaConcluido   bool    `json:"ja_concluido,omitempty"`
}

// FiltroDespachoExecucao filtra consultas de despacho_execucao.
type FiltroDespachoExecucao struct {
	OndaID int64    `json:"onda_id,omitempty"`
	US     *refs.US `json:"us,omitempty"`
	Ciclo  int      `json:"ciclo,omitempty"`
	Rodada int      `json:"rodada,omitempty"`
	Papel  string   `json:"papel,omitempty"`
	Estado string   `json:"estado,omitempty"`
}

// TransicaoExecucao representa uma transição recuperável entre implementação e revisão por PR/SHA/versão.
type TransicaoExecucao struct {
	ID                      int64   `json:"id"`
	ChaveIdempotente        string  `json:"chave_idempotente"`
	ConteudoHash            string  `json:"conteudo_hash"`
	OndaID                  int64   `json:"onda_id"`
	Projeto                 string  `json:"projeto"`
	Ref                     int     `json:"ref"`
	US                      string  `json:"us"`
	Ciclo                   int     `json:"ciclo"`
	Rodada                  int     `json:"rodada"`
	OrigemEtapa             string  `json:"origem_etapa"`
	DestinoEtapa            string  `json:"destino_etapa,omitempty"`
	PRURL                   string  `json:"pr_url"`
	SHA                     string  `json:"sha"`
	VersaoEntrega           int     `json:"versao_entrega"`
	PapelProdutor           string  `json:"papel_produtor"`
	ReservaProdutoraID      *int64  `json:"reserva_produtora_id,omitempty"`
	ReservaProdutoraGeracao *int64  `json:"reserva_produtora_geracao,omitempty"`
	Veredito                string  `json:"veredito,omitempty"`
	AchadosJSON             *string `json:"achados_json,omitempty"`
	RelatorioCaminho        *string `json:"relatorio_caminho,omitempty"`
	RelatorioHash           *string `json:"relatorio_hash,omitempty"`
	RelatorioDisponivelEm   *string `json:"relatorio_disponivel_em,omitempty"`
	RevisaoID               *int64  `json:"revisao_id,omitempty"`
	DespachoSucessorID      *int64  `json:"despacho_sucessor_id,omitempty"`
	Coordenador             string  `json:"coordenador"`
	MaquinaID               int64   `json:"maquina_id"`
	TitularExecucao         string  `json:"titular_execucao"`
	Estado                  string  `json:"estado"`
	ReservaLiberada         bool    `json:"reserva_liberada"`
	AprovacaoProjetada      bool    `json:"aprovacao_projetada"`
	DraftRemovido           bool    `json:"draft_removido"`
	Motivo                  *string `json:"motivo,omitempty"`
	CriadoEm                string  `json:"criado_em"`
	AtualizadoEm            string  `json:"atualizado_em"`
	ConcluidaEm             *string `json:"concluida_em,omitempty"`
}

// PedidoPlanoTransicao consulta somente leitura se uma transição é elegível na Central.
type PedidoPlanoTransicao struct {
	Ciclo         *int   `json:"ciclo,omitempty"`
	Rodada        int    `json:"rodada"`
	OrigemEtapa   string `json:"origem_etapa"` // implementacao | revisao
	PRURL         string `json:"pr_url"`
	SHA           string `json:"sha"`
	VersaoEntrega int    `json:"versao_entrega,omitempty"`
	Veredito      string `json:"veredito,omitempty"`
	RelatorioHash string `json:"relatorio_hash,omitempty"`
}

// PlanoTransicao resume elegibilidade, chaves e bloqueios de uma transição sem mutar o banco.
type PlanoTransicao struct {
	SomenteLeitura   bool               `json:"somente_leitura"`
	Elegivel         bool               `json:"elegivel"`
	PodeOperar       bool               `json:"pode_operar"`
	OndaID           int64              `json:"onda_id"`
	US               string             `json:"us"`
	Ciclo            int                `json:"ciclo"`
	Rodada           int                `json:"rodada"`
	OrigemEtapa      string             `json:"origem_etapa"`
	PRURL            string             `json:"pr_url"`
	SHA              string             `json:"sha"`
	VersaoEntrega    int                `json:"versao_entrega"`
	ChaveIdempotente string             `json:"chave_idempotente"`
	ConteudoHash     string             `json:"conteudo_hash"`
	AutorizacaoOnda  string             `json:"autorizacao_onda"`
	PRAprovadaMesmo  bool               `json:"pr_aprovada_mesmo_sha"`
	Existente        *TransicaoExecucao `json:"existente,omitempty"`
	Bloqueios        []BloqueioFluxo    `json:"bloqueios,omitempty"`
}

// PedidoIniciarTransicao registra atomicamente uma entrega/revisão (enquanto reserva vigente) e abre a transição.
type PedidoIniciarTransicao struct {
	ChaveIdempotente        string       `json:"chave_idempotente,omitempty"`
	Ciclo                   *int         `json:"ciclo,omitempty"`
	Rodada                  int          `json:"rodada"`
	OrigemEtapa             string       `json:"origem_etapa"` // implementacao | revisao
	DestinoEtapa            string       `json:"destino_etapa,omitempty"`
	PRURL                   string       `json:"pr_url"`
	SHA                     string       `json:"sha"`
	VersaoEntrega           int          `json:"versao_entrega,omitempty"`
	PapelProdutor           string       `json:"papel_produtor,omitempty"`
	ReservaProdutoraID      *int64       `json:"reserva_produtora_id,omitempty"`
	ReservaProdutoraGeracao *int64       `json:"reserva_produtora_geracao,omitempty"`
	Veredito                string       `json:"veredito"`
	AchadosJSON             string       `json:"achados_json,omitempty"`
	RelatorioCaminho        string       `json:"relatorio_caminho,omitempty"`
	RelatorioHash           string       `json:"relatorio_hash,omitempty"`
	RelatorioDisponivelEm   string       `json:"relatorio_disponivel_em,omitempty"`
	TitularExecucao         string       `json:"titular_execucao"`
	RegistrarRevisao        *NovaRevisao `json:"registrar_revisao,omitempty"`
}

// ResultadoTransicao devolve a transição criada ou reaproveitada e o eventual registro de revisão atômico.
type ResultadoTransicao struct {
	Transicao     TransicaoExecucao         `json:"transicao"`
	Reaproveitada bool                      `json:"reaproveitada"`
	Revisao       *ResultadoRegistroRevisao `json:"revisao,omitempty"`
}

// AtualizacaoTransicao atualiza o progresso durável de uma transição (sucessor, liberação, projeção, conclusão).
type AtualizacaoTransicao struct {
	ID                 int64   `json:"id"`
	TitularExecucao    string  `json:"titular_execucao"`
	DestinoEtapa       *string `json:"destino_etapa,omitempty"`
	Estado             string  `json:"estado,omitempty"`
	DespachoSucessorID *int64  `json:"despacho_sucessor_id,omitempty"`
	ReservaLiberada    *bool   `json:"reserva_liberada,omitempty"`
	AprovacaoProjetada *bool   `json:"aprovacao_projetada,omitempty"`
	DraftRemovido      *bool   `json:"draft_removido,omitempty"`
	Motivo             *string `json:"motivo,omitempty"`
}

// FiltroTransicaoExecucao filtra consultas de transicao_execucao.
type FiltroTransicaoExecucao struct {
	OndaID      int64    `json:"onda_id,omitempty"`
	US          *refs.US `json:"us,omitempty"`
	Ciclo       int      `json:"ciclo,omitempty"`
	Rodada      int      `json:"rodada,omitempty"`
	OrigemEtapa string   `json:"origem_etapa,omitempty"`
	PRURL       string   `json:"pr_url,omitempty"`
	Estado      string   `json:"estado,omitempty"`
}

// ChaveDespachoExecucao gera a chave lógica estável de uma tentativa de despacho.
// Não usa SHA curto, destino variável nem nome de agente.
func ChaveDespachoExecucao(ondaID int64, projeto string, ref, ciclo, rodada int, papel string, tentativa int, pr ...string) string {
	sufixo := ""
	if len(pr) > 0 {
		sufixo = SufixoPR(papel, pr[0])
	}
	return fmt.Sprintf("despacho:%d:%s/%d:c%d:r%d:%s%s:t%d",
		ondaID, strings.ToLower(strings.TrimSpace(projeto)), ref, ciclo, rodada, strings.ToLower(strings.TrimSpace(papel)), sufixo, tentativa)
}

// SufixoPR separa as tentativas de revisão sem incorporar a URL na chave da reserva.
func SufixoPR(papel, pr string) string {
	if papel != "revisao" || pr == "" {
		return ""
	}
	if canon, e := refs.IdentidadePR(pr); e == nil {
		pr = canon
	}
	return fmt.Sprintf(":%x", sha256.Sum256([]byte(pr)))
}

// ChaveTransicaoExecucao gera a chave lógica estável de uma transição por PR canônica, SHA completo e versão.
func ChaveTransicaoExecucao(ondaID int64, projeto string, ref, ciclo, rodada int, origemEtapa, prURL, sha string, versao int) string {
	if versao < 1 {
		versao = 1
	}
	h := sha256.Sum256([]byte(strings.TrimSpace(prURL) + "|" + strings.ToLower(strings.TrimSpace(sha))))
	return fmt.Sprintf("transicao:%d:%s/%d:c%d:r%d:%s:v%d:%s",
		ondaID, strings.ToLower(strings.TrimSpace(projeto)), ref, ciclo, rodada,
		strings.ToLower(strings.TrimSpace(origemEtapa)), versao, hex.EncodeToString(h[:8]))
}

func hashConteudoDespacho(ondaID int64, projeto string, ref, ciclo, rodada int, papel string, tentativa, versao int, prURL, sha, politicaHash, escopo, pacoteHash string) string {
	if versao < 1 {
		versao = 1
	}
	payload := fmt.Sprintf("v1|%d|%s|%d|%d|%d|%s|%d|%d|%s|%s|%s|%s|%s",
		ondaID, strings.ToLower(strings.TrimSpace(projeto)), ref, ciclo, rodada,
		strings.ToLower(strings.TrimSpace(papel)), tentativa, versao,
		strings.TrimSpace(prURL), strings.ToLower(strings.TrimSpace(sha)),
		strings.TrimSpace(politicaHash), strings.TrimSpace(escopo), strings.TrimSpace(pacoteHash))
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func hashConteudoTransicao(ondaID int64, projeto string, ref, ciclo, rodada int, origemEtapa, prURL, sha string, versao int, veredito, relatorioHash string) string {
	if versao < 1 {
		versao = 1
	}
	payload := fmt.Sprintf("v1|%d|%s|%d|%d|%d|%s|%s|%s|%d|%s|%s",
		ondaID, strings.ToLower(strings.TrimSpace(projeto)), ref, ciclo, rodada,
		strings.ToLower(strings.TrimSpace(origemEtapa)), strings.TrimSpace(prURL),
		strings.ToLower(strings.TrimSpace(sha)), versao,
		strings.ToLower(strings.TrimSpace(veredito)), strings.TrimSpace(relatorioHash))
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func menorEscopoAutorizacao(a, b string) string {
	ordem := map[string]int{"plano": 1, "mr-pronta": 2, "merge": 3}
	va, oka := ordem[strings.TrimSpace(a)]
	vb, okb := ordem[strings.TrimSpace(b)]
	if !oka && !okb {
		return ""
	}
	if !oka {
		return strings.TrimSpace(b)
	}
	if !okb {
		return strings.TrimSpace(a)
	}
	if va <= vb {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func papelExigeEscopo(papel string) string {
	if papel == "planejamento" {
		return "plano"
	}
	return "mr-pronta"
}

func escopoPermitePapel(escopo, papel string) bool {
	ordem := map[string]int{"plano": 1, "mr-pronta": 2, "merge": 3}
	v, ok := ordem[strings.TrimSpace(escopo)]
	if !ok {
		return false
	}
	return v >= ordem[papelExigeEscopo(papel)]
}

func validarMaquinaDaOnda(ctx context.Context, tx *tx, ondaID int64) (int64, error) {
	var maqOnda sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT maquina_id FROM onda WHERE id = ?`, ondaID).Scan(&maqOnda); err != nil {
		return 0, err
	}
	maqCtx, err := maquinaLida(ctx, tx)
	if err != nil {
		return 0, err
	}
	if maqOnda.Valid && maqOnda.Int64 > 0 && maqCtx != 0 && maqOnda.Int64 != maqCtx {
		return 0, conflito("maquina_divergente",
			fmt.Sprintf("a onda %d pertence à máquina %d, não à máquina %d", ondaID, maqOnda.Int64, maqCtx),
			"execute o despacho na máquina proprietária da onda")
	}
	if maqOnda.Valid && maqOnda.Int64 > 0 {
		return maqOnda.Int64, nil
	}
	if maqCtx > 0 {
		return maqCtx, nil
	}
	return 0, nil
}

func lerDespachoExecucaoRow(row scanner) (DespachoExecucao, error) {
	var d DespachoExecucao
	var resID, resGen, ctrlID, trID, supID sql.NullInt64
	var wt, br, ws, tab, pane, ag, ses, me, fe, mo, fo, pc, ph, ef, ev, mot, envEm, concEm sql.NullString
	err := row.Scan(
		&d.ID, &d.ChaveIdempotente, &d.ConteudoHash, &d.OndaID, &d.Projeto, &d.Ref,
		&d.Ciclo, &d.Rodada, &d.Papel, &d.Tentativa, &d.Coordenador, &d.MaquinaID,
		&d.TitularExecucao, &resID, &resGen, &ctrlID, &trID, &d.VersaoEntrega,
		&d.PRURL, &d.SHA, &d.PoliticaHash, &d.EscopoEfetivo,
		&wt, &br, &ws, &tab, &pane, &ag, &ses, &me, &fe, &mo, &fo, &pc, &ph,
		&d.EtapaAtual, &ef, &ev, &d.Estado, &mot, &supID,
		&d.CriadoEm, &d.AtualizadoEm, &envEm, &concEm,
	)
	if err != nil {
		return DespachoExecucao{}, err
	}
	d.US = refs.US{Projeto: d.Projeto, Ref: d.Ref}.Chave()
	if resID.Valid {
		v := resID.Int64
		d.ReservaID = &v
	}
	if resGen.Valid {
		v := resGen.Int64
		d.ReservaGeracao = &v
	}
	if ctrlID.Valid {
		v := ctrlID.Int64
		d.DespachoControleID = &v
	}
	if trID.Valid {
		v := trID.Int64
		d.TransicaoOrigemID = &v
	}
	if supID.Valid {
		v := supID.Int64
		d.SuperadoPorID = &v
	}
	d.Worktree = nullStrPtr(wt)
	d.Branch = nullStrPtr(br)
	d.WorkspaceID = nullStrPtr(ws)
	d.TabID = nullStrPtr(tab)
	d.PaneID = nullStrPtr(pane)
	d.AgenteNome = nullStrPtr(ag)
	d.SessaoID = nullStrPtr(ses)
	d.ModeloEsperado = nullStrPtr(me)
	d.FamiliaEsperada = nullStrPtr(fe)
	d.ModeloObservado = nullStrPtr(mo)
	d.FamiliaObservada = nullStrPtr(fo)
	d.PacoteCaminho = nullStrPtr(pc)
	d.PacoteHash = nullStrPtr(ph)
	d.EfeitoPendente = nullStrPtr(ef)
	d.EvidenciaEntrega = nullStrPtr(ev)
	d.MotivoErro = nullStrPtr(mot)
	d.EnviadoEm = nullStrPtr(envEm)
	d.ConcluidoEm = nullStrPtr(concEm)
	return d, nil
}

const colsDespachoExecucao = `id, chave_idempotente, conteudo_hash, onda_id, projeto, ref,
	ciclo, rodada, papel, tentativa, coordenador, maquina_id,
	titular_execucao, reserva_id, reserva_geracao, despacho_controle_id, transicao_origem_id, versao_entrega,
	pr_url, sha, politica_hash, escopo_efetivo,
	worktree, branch, workspace_id, tab_id, pane_id, agente_nome, sessao_id,
	modelo_esperado, familia_esperada, modelo_observado, familia_observada, pacote_caminho, pacote_hash,
	etapa_atual, efeito_pendente, evidencia_entrega, estado, motivo_erro, superado_por_id,
	criado_em, atualizado_em, enviado_em, concluido_em`

func lerTransicaoExecucaoRow(row scanner) (TransicaoExecucao, error) {
	var t TransicaoExecucao
	var resID, resGen, revID, sucID sql.NullInt64
	var ach, rc, rh, rde, mot, concEm sql.NullString
	err := row.Scan(
		&t.ID, &t.ChaveIdempotente, &t.ConteudoHash, &t.OndaID, &t.Projeto, &t.Ref,
		&t.Ciclo, &t.Rodada, &t.OrigemEtapa, &t.DestinoEtapa, &t.PRURL, &t.SHA, &t.VersaoEntrega,
		&t.PapelProdutor, &resID, &resGen, &t.Veredito, &ach, &rc, &rh, &rde,
		&revID, &sucID, &t.Coordenador, &t.MaquinaID, &t.TitularExecucao,
		&t.Estado, &t.ReservaLiberada, &t.AprovacaoProjetada, &t.DraftRemovido,
		&mot, &t.CriadoEm, &t.AtualizadoEm, &concEm,
	)
	if err != nil {
		return TransicaoExecucao{}, err
	}
	t.US = refs.US{Projeto: t.Projeto, Ref: t.Ref}.Chave()
	if resID.Valid {
		v := resID.Int64
		t.ReservaProdutoraID = &v
	}
	if resGen.Valid {
		v := resGen.Int64
		t.ReservaProdutoraGeracao = &v
	}
	if revID.Valid {
		v := revID.Int64
		t.RevisaoID = &v
	}
	if sucID.Valid {
		v := sucID.Int64
		t.DespachoSucessorID = &v
	}
	t.AchadosJSON = nullStrPtr(ach)
	t.RelatorioCaminho = nullStrPtr(rc)
	t.RelatorioHash = nullStrPtr(rh)
	t.RelatorioDisponivelEm = nullStrPtr(rde)
	t.Motivo = nullStrPtr(mot)
	t.ConcluidaEm = nullStrPtr(concEm)
	return t, nil
}

const colsTransicaoExecucao = `id, chave_idempotente, conteudo_hash, onda_id, projeto, ref,
	ciclo, rodada, origem_etapa, destino_etapa, pr_url, sha, versao_entrega,
	papel_produtor, reserva_produtora_id, reserva_produtora_geracao, veredito, achados_json,
	relatorio_caminho, relatorio_hash, relatorio_disponivel_em,
	revisao_id, despacho_sucessor_id, coordenador, maquina_id, titular_execucao,
	estado, reserva_liberada, aprovacao_projetada, draft_removido,
	motivo, criado_em, atualizado_em, concluida_em`

func nullStrPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

// PlanejarDespacho avalia, em transação estritamente somente leitura, se o despacho é elegível.
func (s *Store) PlanejarDespacho(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoPlanoDespacho) (PlanoDespacho, error) {
	if p.Rodada < 1 {
		return PlanoDespacho{}, uso("rodada precisa ser 1 ou mais", "")
	}
	if p.Tentativa < 1 {
		p.Tentativa = 1
	}
	papel := strings.ToLower(strings.TrimSpace(p.Papel))
	if papel != "planejamento" && papel != "implementacao" && papel != "revisao" {
		return PlanoDespacho{}, uso(fmt.Sprintf("papel %q inválido", p.Papel), "use planejamento, implementacao ou revisao")
	}
	if p.VersaoEntrega < 1 {
		p.VersaoEntrega = 1
	}
	if p.PRURL != "" {
		if pr, e := refs.IdentidadePR(p.PRURL); e == nil {
			p.PRURL = pr
		}
	}
	var out PlanoDespacho
	err := s.ler(ctx, func(tx *tx) error {
		alvo, err := resolverUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var ondaAut, ordem string
		var encerradaEm sql.NullString
		var maqOnda sql.NullInt64
		var cicloUS int
		var statusUS string
		if err := tx.QueryRowContext(ctx, `
			SELECT o.autorizacao_ate, o.ordem, o.encerrada_em, o.maquina_id, u.ciclo, u.status
			FROM onda o JOIN us u ON u.onda_id = o.id
			WHERE u.projeto = ? AND u.ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&ondaAut, &ordem, &encerradaEm, &maqOnda, &cicloUS, &statusUS); err != nil {
			return err
		}
		ciclo := cicloUS
		if p.Ciclo != nil && *p.Ciclo >= 1 {
			ciclo = *p.Ciclo
		}
		escopoEfetivo := ondaAut
		if strings.TrimSpace(p.EscopoContrato) != "" {
			escopoEfetivo = menorEscopoAutorizacao(ondaAut, p.EscopoContrato)
		}
		chave := ChaveDespachoExecucao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa, p.PRURL)
		hash := hashConteudoDespacho(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa, p.VersaoEntrega, p.PRURL, p.SHA, p.PoliticaHash, escopoEfetivo, p.PacoteHash)

		podeOperar := operarOnda(ctx, tx, alvo.ondaID) == nil
		maqID := int64(0)
		if maqOnda.Valid {
			maqID = maqOnda.Int64
		}
		lim, err := carregarLimites(ctx, tx, maqID)
		if err != nil {
			return err
		}
		emUso, err := contarUsoMaquina(ctx, tx, maqID)
		if err != nil {
			return err
		}
		capRes := Capacidade{
			MaquinaID: maqID,
			Limites:   lim,
			EmUso:     emUso,
			Livres: LimitesCapacidade{
				Executor:    max(0, lim.Executor-emUso.Executor),
				Revisor:     max(0, lim.Revisor-emUso.Revisor),
				BuildPesado: max(0, lim.BuildPesado-emUso.BuildPesado),
			},
		}

		out = PlanoDespacho{
			SomenteLeitura:   true,
			Elegivel:         true,
			PodeOperar:       podeOperar,
			OndaID:           alvo.ondaID,
			US:               alvo.Chave(),
			Ciclo:            ciclo,
			Rodada:           p.Rodada,
			Papel:            papel,
			Tentativa:        p.Tentativa,
			ChaveIdempotente: chave,
			ConteudoHash:     hash,
			AutorizacaoOnda:  ondaAut,
			EscopoEfetivo:    escopoEfetivo,
			Capacidade:       capRes,
		}
		addBloq := func(cod, causa, rec string) {
			out.Elegivel = false
			out.Bloqueios = append(out.Bloqueios, BloqueioFluxo{Codigo: cod, Causa: causa, Recovery: rec})
		}

		var veto bool
		if err := tx.QueryRowContext(ctx, `SELECT `+vetoUS+` FROM us WHERE projeto=? AND ref=?`, alvo.Projeto, alvo.Ref).Scan(&veto); err != nil {
			return err
		}
		if veto {
			addBloq("impedimento_tecnico", "espera técnica ou classe bloqueada", "consulte orq us impedimento listar e resolva a origem antes de retomar")
		}
		if !podeOperar {
			addBloq("sem_permissao_operar", "usuário atual não pode operar esta onda (somente leitura/comunicação)", "use uma credencial proprietária da onda")
		}
		if encerradaEm.Valid && encerradaEm.String != "" {
			addBloq("onda_encerrada", fmt.Sprintf("onda %d encerrada em %s", alvo.ondaID, encerradaEm.String), "")
		}
		if maqCtx, errM := maquinaLida(ctx, tx); errM == nil && maqID > 0 && maqCtx != 0 && maqID != maqCtx {
			addBloq("maquina_divergente", fmt.Sprintf("onda %d pertence à máquina %d, não à máquina %d", alvo.ondaID, maqID, maqCtx), "execute na máquina proprietária da onda")
		}
		if !escopoPermitePapel(escopoEfetivo, papel) {
			addBloq(CodigoAutorizacaoInsuf, fmt.Sprintf("escopo efetivo %q não autoriza papel %q", escopoEfetivo, papel), "amplie a autorização da onda ou do contrato")
		}
		if p.ExigePrevia && !p.PreviaAprovada && papel == "implementacao" {
			addBloq("previa_nao_consolidada", "etapa prévia exigida pela complexidade ainda não consolidada", "conclua proposta/parecer e contrato-comportamento.md antes da R1")
		}
		if statusUS == "done" {
			addBloq(CodigoUSConcluida, fmt.Sprintf("%s já está concluída", alvo.Chave()), "")
		}
		// Dependências pendentes.
		var depPendente int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM dependencia d
			JOIN us u ON u.projeto = d.dep_projeto AND u.ref = d.dep_ref
			WHERE d.projeto = ? AND d.ref = ? AND u.status <> ?`,
			alvo.Projeto, alvo.Ref, "done").Scan(&depPendente); err != nil {
			return err
		}
		if depPendente > 0 {
			addBloq(CodigoDependenciaPendente, fmt.Sprintf("%s tem %d dependência(s) ainda não concluída(s)", alvo.Chave(), depPendente), "aguarde a conclusão e incorporação das dependências")
		}
		// Ordem estrita.
		if ordem == "estrita" {
			var posAtual int
			_ = tx.QueryRowContext(ctx, `SELECT posicao FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&posAtual)
			var anteriores int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM us
				WHERE onda_id = ? AND posicao < ? AND status <> ?`,
				alvo.ondaID, posAtual, "done").Scan(&anteriores); err != nil {
				return err
			}
			if anteriores > 0 {
				addBloq(CodigoOrdemEstrita, fmt.Sprintf("onda %d em ordem estrita com %d US anterior(es) pendente(s)", alvo.ondaID, anteriores), "conclua as US anteriores da onda")
			}
		}
		if papel == "revisao" && s.ultima >= 36 {
			m, e := matrizTx(ctx, tx, alvo, AlvoVariantes{ciclo, p.Rodada, p.PRURL, p.SHA, p.VersaoEntrega})
			if e != nil {
				return e
			}
			if b := m.Bloqueio(); b != nil {
				addBloq(b.Codigo, b.Causa, b.Recovery)
			}
		} else if strings.TrimSpace(p.PRURL) != "" && strings.TrimSpace(p.SHA) != "" {
			var shaAprov string
			errAp := tx.QueryRowContext(ctx, `
				SELECT sha FROM revisao_pr_aprovacao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
				alvo.Projeto, alvo.Ref, ciclo, strings.TrimSpace(p.PRURL)).Scan(&shaAprov)
			if errAp == nil && strings.EqualFold(strings.TrimSpace(shaAprov), strings.TrimSpace(p.SHA)) {
				addBloq("pr_ja_aprovada_mesmo_sha", fmt.Sprintf("PR %s já está aprovada no SHA %s", p.PRURL, p.SHA), "não reabra a PR sem novo commit")
			}
		}
		// Capacidade livre na classe alvo.
		classe := ClasseExecutor
		if papel == "revisao" {
			classe = ClasseRevisor
		}
		if capRes.Livres.para(classe) <= 0 {
			addBloq(CodigoCapacidadeEsgotada, fmt.Sprintf("sem vaga livre para classe %s na máquina %d (%d/%d em uso)", classe, maqID, emUso.para(classe), lim.para(classe)), "aguarde ou libere uma reserva ociosa")
		}
		// Consulta execução existente para a mesma chave (somente se schema >= 31).
		if s.ultima >= 31 {
			ex, errEx := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE chave_idempotente = ?`, chave))
			if errEx == nil {
				out.Existente = &ex
				if ex.ConteudoHash != hash {
					addBloq(CodigoChaveIdempotenteDiv, "chave idempotente já existe com alvo, política ou pacote divergente", "use nova tentativa ou sucessão explícita")
				}
			} else if !semLinha(errEx) {
				return errEx
			}
		}
		return nil
	})
	return out, err
}

// IniciarDespachoExecucao reivindica atomicamente (ou reaproveita idempotentemente) uma tentativa de despacho.
func (s *Store) IniciarDespachoExecucao(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoIniciarDespacho) (ResultadoDespachoExecucao, error) {
	if p.Rodada < 1 {
		return ResultadoDespachoExecucao{}, uso("rodada precisa ser 1 ou mais", "")
	}
	if p.Tentativa < 1 {
		p.Tentativa = 1
	}
	papel := strings.ToLower(strings.TrimSpace(p.Papel))
	if papel != "planejamento" && papel != "implementacao" && papel != "revisao" {
		return ResultadoDespachoExecucao{}, uso(fmt.Sprintf("papel %q inválido", p.Papel), "use planejamento, implementacao ou revisao")
	}
	titular := strings.TrimSpace(p.TitularExecucao)
	if titular == "" {
		return ResultadoDespachoExecucao{}, uso("titular_execucao é obrigatório", "")
	}
	if p.ReservaID <= 0 || p.ReservaGeracao < 1 {
		return ResultadoDespachoExecucao{}, uso("reserva_id e reserva_geracao válidos são obrigatórios", "")
	}
	if p.VersaoEntrega < 1 {
		p.VersaoEntrega = 1
	}

	if p.PRURL != "" {
		if pr, e := refs.IdentidadePR(p.PRURL); e == nil {
			p.PRURL = pr
		}
	}
	var res ResultadoDespachoExecucao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		maqID, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID)
		if err != nil {
			return err
		}
		var ondaAut, ordem string
		var encerradaEm sql.NullString
		var cicloUS int
		var statusUS string
		if err := tx.QueryRowContext(ctx, `
			SELECT o.autorizacao_ate, o.ordem, o.encerrada_em, u.ciclo, u.status
			FROM onda o JOIN us u ON u.onda_id = o.id
			WHERE u.projeto = ? AND u.ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&ondaAut, &ordem, &encerradaEm, &cicloUS, &statusUS); err != nil {
			return err
		}
		if encerradaEm.Valid && encerradaEm.String != "" {
			return conflito("onda_encerrada", fmt.Sprintf("onda %d encerrada em %s", alvo.ondaID, encerradaEm.String), "")
		}
		ciclo := cicloUS
		if p.Ciclo != nil && *p.Ciclo >= 1 {
			if *p.Ciclo != cicloUS {
				return conflito("ciclo_divergente", fmt.Sprintf("ciclo %d diverge do ciclo atual %d de %s", *p.Ciclo, cicloUS, alvo.Chave()), "use o ciclo atual da US")
			}
			ciclo = *p.Ciclo
		}
		escopoEfetivo := ondaAut
		if strings.TrimSpace(p.EscopoContrato) != "" {
			escopoEfetivo = menorEscopoAutorizacao(ondaAut, p.EscopoContrato)
		}
		if !escopoPermitePapel(escopoEfetivo, papel) {
			return conflito(CodigoAutorizacaoInsuf, fmt.Sprintf("escopo efetivo %q não autoriza papel %q", escopoEfetivo, papel), "amplie a autorização da onda ou do contrato")
		}
		if p.ExigePrevia && !p.PreviaAprovada && papel == "implementacao" {
			return conflito("previa_nao_consolidada", "etapa prévia exigida ainda não consolidada", "conclua contrato-comportamento.md antes da R1")
		}
		if statusUS == "done" {
			return conflito(CodigoUSConcluida, fmt.Sprintf("%s já está concluída", alvo.Chave()), "")
		}

		chave := strings.TrimSpace(p.ChaveIdempotente)
		if chave == "" {
			chave = ChaveDespachoExecucao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa, p.PRURL)
		}
		hash := hashConteudoDespacho(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa, p.VersaoEntrega, p.PRURL, p.SHA, p.PoliticaHash, escopoEfetivo, p.PacoteHash)

		// 1. Idempotência pela chave estável.
		existente, errEx := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE chave_idempotente = ?`, chave))
		if errEx == nil {
			if existente.ConteudoHash != hash {
				return conflito(CodigoChaveIdempotenteDiv,
					fmt.Sprintf("chave %q já registrada com conteúdo divergente (alvo, política ou pacote diferente)", chave),
					"use nova tentativa ou sucessão explícita para mudança legítima")
			}
			if papel == "revisao" && s.ultima >= 36 && existente.Estado != DespachoEnviado && existente.Estado != DespachoConcluido && existente.Estado != DespachoEmEnvio && existente.Estado != DespachoEntregaIncerta {
				if err := exigirVariantes(ctx, tx, alvo, AlvoVariantes{ciclo, p.Rodada, p.PRURL, p.SHA, p.VersaoEntrega}); err != nil {
					return err
				}
			}
			res = ResultadoDespachoExecucao{Execucao: existente, Reaproveitada: true}
			return nil
		}
		if !semLinha(errEx) {
			return errEx
		}

		if err := validarSemEspera(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
			return err
		}
		// 2. Revalida dependências, ordem estrita e PR aprovada no mesmo SHA.
		var depPendente int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM dependencia d
			JOIN us u ON u.projeto = d.dep_projeto AND u.ref = d.dep_ref
			WHERE d.projeto = ? AND d.ref = ? AND u.status <> ?`,
			alvo.Projeto, alvo.Ref, "done").Scan(&depPendente); err != nil {
			return err
		}
		if depPendente > 0 {
			return conflito(CodigoDependenciaPendente, fmt.Sprintf("%s tem %d dependência(s) pendente(s)", alvo.Chave(), depPendente), "")
		}
		if ordem == "estrita" {
			var posAtual, anteriores int
			_ = tx.QueryRowContext(ctx, `SELECT posicao FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&posAtual)
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM us WHERE onda_id = ? AND posicao < ? AND status <> ?`,
				alvo.ondaID, posAtual, "done").Scan(&anteriores); err != nil {
				return err
			}
			if anteriores > 0 {
				return conflito(CodigoOrdemEstrita, fmt.Sprintf("onda %d em ordem estrita com %d US anterior(es) pendente(s)", alvo.ondaID, anteriores), "")
			}
		}
		if strings.TrimSpace(p.PRURL) != "" && strings.TrimSpace(p.SHA) != "" {
			var shaAprov string
			if errAp := tx.QueryRowContext(ctx, `
				SELECT sha FROM revisao_pr_aprovacao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
				alvo.Projeto, alvo.Ref, ciclo, strings.TrimSpace(p.PRURL)).Scan(&shaAprov); errAp == nil &&
				strings.EqualFold(strings.TrimSpace(shaAprov), strings.TrimSpace(p.SHA)) {
				return conflito("pr_ja_aprovada_mesmo_sha", fmt.Sprintf("PR %s já está aprovada no SHA %s", p.PRURL, p.SHA), "")
			}
		}

		// 3. Revalida reserva ativa, dono, onda e geração (fencing).
		dono := autor(coord, alvo)
		r, err := reservaPorID(ctx, tx, p.ReservaID)
		if err != nil {
			return err
		}
		if r.Projeto != alvo.Projeto || r.Ref != alvo.Ref || r.OndaID != alvo.ondaID {
			return conflito("reserva_vinculo_divergente",
				fmt.Sprintf("reserva %d pertence a %s (onda %d), não a %s (onda %d)", r.ID, r.ChaveUS, r.OndaID, alvo.Chave(), alvo.ondaID), "")
		}
		if r.Dono != dono || r.Geracao != p.ReservaGeracao {
			return conflito(CodigoReservaFencing,
				fmt.Sprintf("reserva %d pertence a %s (geração %d), esperado %s (geração %d)", r.ID, r.Dono, r.Geracao, dono, p.ReservaGeracao), "")
		}
		if r.Estado != ReservaAtiva {
			return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "")
		}
		if r.VenceEm <= s.agora() {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "")
		}
		// B2: exige despacho_controle válido pertencente à reserva/US/papel/rodada quando informado,
		// e valida vínculo da transição de origem quando informado.
		if p.DespachoControleID != nil && *p.DespachoControleID > 0 {
			var dcResID int64
			var dcProj, dcPapel string
			var dcRef, dcRodada int
			errDC := tx.QueryRowContext(ctx, `SELECT reserva_id, projeto, ref, papel, rodada FROM despacho_controle WHERE id = ?`, *p.DespachoControleID).
				Scan(&dcResID, &dcProj, &dcRef, &dcPapel, &dcRodada)
			if errDC != nil {
				if semLinha(errDC) {
					return conflito("controle_despacho_ausente", fmt.Sprintf("despacho_controle %d não encontrado", *p.DespachoControleID), "")
				}
				return errDC
			}
			if dcResID != r.ID || dcProj != alvo.Projeto || dcRef != alvo.Ref || dcPapel != papel || dcRodada != p.Rodada {
				return conflito("controle_despacho_divergente", "despacho_controle não corresponde à reserva, US, papel ou rodada", "")
			}
		}
		if p.TransicaoOrigemID != nil && *p.TransicaoOrigemID > 0 {
			var trOnda int64
			var trProj string
			var trRef, trCiclo int
			errTr := tx.QueryRowContext(ctx, `SELECT onda_id, projeto, ref, ciclo FROM transicao_execucao WHERE id = ?`, *p.TransicaoOrigemID).
				Scan(&trOnda, &trProj, &trRef, &trCiclo)
			if errTr != nil {
				if semLinha(errTr) {
					return conflito("transicao_origem_ausente", fmt.Sprintf("transição de origem %d não encontrada", *p.TransicaoOrigemID), "")
				}
				return errTr
			}
			if trOnda != alvo.ondaID || trProj != alvo.Projeto || trRef != alvo.Ref || trCiclo != ciclo {
				return conflito("transicao_origem_divergente", "transição de origem não pertence à mesma onda/US/ciclo", "")
			}
		}

		if papel == "revisao" && s.ultima >= 36 {
			alvoRev := AlvoVariantes{ciclo, p.Rodada, p.PRURL, p.SHA, p.VersaoEntrega}
			if err := exigirVariantes(ctx, tx, alvo, alvoRev); err != nil {
				return err
			}
			if err := conferirAlvoRevisao(ctx, tx, p.ReservaID, p.TransicaoOrigemID, alvoRev); err != nil {
				return err
			}
		}
		// 4. Sucessão explícita (quando solicitada) antes de inserir nova tentativa ativa.
		agora := s.agora()
		if p.SuperarAnteriorID != nil && *p.SuperarAnteriorID > 0 {
			var estAnt, prAnt string
			errAnt := tx.QueryRowContext(ctx, `
				SELECT estado,pr_url FROM despacho_execucao
				WHERE id = ? AND projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND papel = ?`,
				*p.SuperarAnteriorID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel).Scan(&estAnt, &prAnt)
			if semLinha(errAnt) {
				return naoEncontrado("despacho anterior para sucessão não encontrado", "")
			}
			if errAnt != nil {
				return errAnt
			}
			if papel == "revisao" {
				id, _ := refs.IdentidadePR(prAnt)
				if id != p.PRURL {
					return conflito("pr_divergente", "sucessão pertence a outra PR", "")
				}
			}
			if estAnt == DespachoEmEnvio || estAnt == DespachoEntregaIncerta {
				return conflito("envio_pendente_reconciliacao",
					fmt.Sprintf("despacho anterior %d está em %s; reconcilie antes de superar", *p.SuperarAnteriorID, estAnt),
					"reconcilie a entrega incerta antes de criar nova tentativa")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE despacho_execucao SET estado = ?, atualizado_em = ? WHERE id = ?`,
				DespachoSuperado, agora, *p.SuperarAnteriorID); err != nil {
				return err
			}
		}

		// 5. Confere ausência de outra tentativa ativa concorrente para o mesmo (US, ciclo, rodada, papel).
		ativos, err := tx.QueryContext(ctx, `
 SELECT id,estado,pr_url FROM despacho_execucao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND papel = ?
			  AND estado IN ('reservado','preparando','pronto_para_envio','em_envio','entrega_incerta','enviado')`, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel)
		if err != nil {
			return err
		}
		defer ativos.Close()
		for ativos.Next() {
			var outroID int64
			var outroEst, url string
			if err = ativos.Scan(&outroID, &outroEst, &url); err != nil {
				return err
			}
			if papel == "revisao" && p.PRURL != "" {
				if pr, e := refs.IdentidadePR(url); e == nil && pr != p.PRURL {
					continue
				}
			}
			return conflito("despacho_em_andamento",
				fmt.Sprintf("já existe despacho ativo #%d (%s) para %s c%d r%d %s", outroID, outroEst, alvo.Chave(), ciclo, p.Rodada, papel),
				"recupere a tentativa existente pela mesma chave ou reconcilie antes de abrir sucessão")
		}
		if err = ativos.Err(); err != nil {
			return err
		}

		var novoID int64
		if s.ultima >= 37 {
			var rtOnda, canalOnda, coreOnda string
			var vinculoOnda *int64
			_ = tx.QueryRowContext(ctx, `SELECT runtime, canal_runtime, core_id, vinculo_instancia_id FROM onda WHERE id = ?`, alvo.ondaID).
				Scan(&rtOnda, &canalOnda, &coreOnda, &vinculoOnda)
			if rtOnda == "" {
				rtOnda = RuntimeHerdr
			}
			err = tx.QueryRowContext(ctx, `
				INSERT INTO despacho_execucao (
					chave_idempotente, conteudo_hash, onda_id, projeto, ref, ciclo, rodada, papel, tentativa,
					coordenador, maquina_id, titular_execucao, reserva_id, reserva_geracao,
					despacho_controle_id, transicao_origem_id, versao_entrega, pr_url, sha,
					politica_hash, escopo_efetivo, modelo_esperado, familia_esperada,
					pacote_caminho, pacote_hash, etapa_atual, estado, criado_em, atualizado_em,
					runtime, canal_runtime, core_id, vinculo_instancia_id
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				RETURNING id`,
				chave, hash, alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa,
				dono, maqID, titular, p.ReservaID, p.ReservaGeracao,
				p.DespachoControleID, p.TransicaoOrigemID, p.VersaoEntrega, strings.TrimSpace(p.PRURL), strings.ToLower(strings.TrimSpace(p.SHA)),
				strings.TrimSpace(p.PoliticaHash), escopoEfetivo, nullSeVazio(p.ModeloEsperado), nullSeVazio(p.FamiliaEsperada),
				nullSeVazio(p.PacoteCaminho), nullSeVazio(p.PacoteHash), DespachoReservado, DespachoReservado, agora, agora,
				rtOnda, canalOnda, coreOnda, vinculoOnda,
			).Scan(&novoID)
		} else {
			err = tx.QueryRowContext(ctx, `
				INSERT INTO despacho_execucao (
					chave_idempotente, conteudo_hash, onda_id, projeto, ref, ciclo, rodada, papel, tentativa,
					coordenador, maquina_id, titular_execucao, reserva_id, reserva_geracao,
					despacho_controle_id, transicao_origem_id, versao_entrega, pr_url, sha,
					politica_hash, escopo_efetivo, modelo_esperado, familia_esperada,
					pacote_caminho, pacote_hash, etapa_atual, estado, criado_em, atualizado_em
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				RETURNING id`,
				chave, hash, alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, papel, p.Tentativa,
				dono, maqID, titular, p.ReservaID, p.ReservaGeracao,
				p.DespachoControleID, p.TransicaoOrigemID, p.VersaoEntrega, strings.TrimSpace(p.PRURL), strings.ToLower(strings.TrimSpace(p.SHA)),
				strings.TrimSpace(p.PoliticaHash), escopoEfetivo, nullSeVazio(p.ModeloEsperado), nullSeVazio(p.FamiliaEsperada),
				nullSeVazio(p.PacoteCaminho), nullSeVazio(p.PacoteHash), DespachoReservado, DespachoReservado, agora, agora,
			).Scan(&novoID)
		}
		if err != nil {
			return err
		}
		if p.SuperarAnteriorID != nil && *p.SuperarAnteriorID > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE despacho_execucao SET superado_por_id = ? WHERE id = ?`, novoID, *p.SuperarAnteriorID); err != nil {
				return err
			}
		}
		if p.TransicaoOrigemID != nil && *p.TransicaoOrigemID > 0 {
			_, _ = tx.ExecContext(ctx, `UPDATE transicao_execucao SET despacho_sucessor_id = ?, atualizado_em = ? WHERE id = ? AND despacho_sucessor_id IS NULL`,
				novoID, agora, *p.TransicaoOrigemID)
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "despacho.iniciado",
			detalhe: map[string]any{
				"id":        novoID,
				"ciclo":     ciclo,
				"rodada":    p.Rodada,
				"papel":     papel,
				"tentativa": p.Tentativa,
				"reserva":   p.ReservaID,
				"geracao":   p.ReservaGeracao,
				"escopo":    escopoEfetivo,
			},
		}); err != nil {
			return err
		}
		criado, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ?`, novoID))
		if err != nil {
			return err
		}
		res = ResultadoDespachoExecucao{Execucao: criado, Reaproveitada: false}
		return nil
	})
	return res, err
}

func nullSeVazio(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

// ReivindicarEfeitoDespacho serializa efeitos locais (criação de aba, recursos.json, etapa de preparo)
// por chave, recusando transferência de titularidade sobre efeito incerto não reconciliado.
func (s *Store) ReivindicarEfeitoDespacho(ctx context.Context, coord *Coordenador, p PedidoEfeitoDespacho) (EfeitoDespachoLock, error) {
	chave := strings.TrimSpace(p.Chave)
	titular := strings.TrimSpace(p.Titular)
	if chave == "" || titular == "" {
		return EfeitoDespachoLock{}, uso("chave e titular são obrigatórios", "")
	}
	ttl := p.TTLSegundos
	if ttl <= 0 {
		ttl = 60
	}
	if ttl > 600 {
		ttl = 600
	}
	var out EfeitoDespachoLock
	err := s.escrever(ctx, func(tx *tx) error {
		// B2: exige autoridade operacional em TODOS os caminhos (mesmo sem DespachoID).
		if err := s.validarAutoridadeEfeito(ctx, tx, coord, p); err != nil {
			return err
		}
		if ehChaveInternaDespacho(chave) {
			return conflito("efeito_reservado_interno",
				fmt.Sprintf("efeito %q é reservado à escrita interna da Central e não pode ser reivindicado", chave),
				"registre a decisão pelo comando de status da US")
		}
		agora := s.Now().UTC()
		agoraStr := agora.Format(time.RFC3339)
		venceStr := agora.Add(time.Duration(ttl) * time.Second).Format(time.RFC3339)

		var ex EfeitoDespachoLock
		var dispID sql.NullInt64
		var resJSON sql.NullString
		errEx := tx.QueryRowContext(ctx, `
			SELECT chave, titular, despacho_id, estado, resultado_json, vence_em, atualizado_em
			FROM despacho_efeito_lock WHERE chave = ?`, chave).
			Scan(&ex.Chave, &ex.Titular, &dispID, &ex.Estado, &resJSON, &ex.VenceEm, &ex.AtualizadoEm)
		if errEx == nil {
			if dispID.Valid {
				v := dispID.Int64
				ex.DespachoID = &v
			}
			ex.ResultadoJSON = nullStrPtr(resJSON)
			if ex.Estado == EfeitoConcluido {
				ex.JaConcluido = true
				out = ex
				return nil
			}
			if ex.Estado == EfeitoIncerto && !p.Reconciliar {
				return conflito("efeito_incerto_pendente_reconciliacao",
					fmt.Sprintf("efeito %q está incerto sob titular %q; reconcilie antes de assumir", chave, ex.Titular),
					"observe o estado real do recurso e informe reconciliação explícita")
			}
			if ex.Estado == EfeitoEmAndamento && ex.VenceEm > agoraStr {
				return conflito("efeito_em_andamento",
					fmt.Sprintf("efeito %q já está em andamento sob titular %q até %s", chave, ex.Titular, ex.VenceEm),
					"aguarde a conclusão ou expiração do efeito concorrente")
			}
			if ex.Estado == EfeitoEmAndamento && ex.VenceEm <= agoraStr && !p.Reconciliar {
				// Expirou sem concluir: marca incerto e exige reconciliação antes de retomar ou transferir titularidade.
				if _, err := tx.ExecContext(ctx, `UPDATE despacho_efeito_lock SET estado = ?, atualizado_em = ? WHERE chave = ?`,
					EfeitoIncerto, agoraStr, chave); err != nil {
					return err
				}
				return conflito("efeito_incerto_pendente_reconciliacao",
					fmt.Sprintf("efeito %q de %q expirou em %s sem confirmação; reconcilie antes de retomar", chave, ex.Titular, ex.VenceEm),
					"inspecione o recurso real antes de assumir com reconciliação")
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE despacho_efeito_lock
				SET titular = ?, despacho_id = COALESCE(?, despacho_id), estado = ?, vence_em = ?, atualizado_em = ?
				WHERE chave = ?`, titular, p.DespachoID, EfeitoEmAndamento, venceStr, agoraStr, chave); err != nil {
				return err
			}
			out = EfeitoDespachoLock{
				Chave:        chave,
				Titular:      titular,
				DespachoID:   p.DespachoID,
				Estado:       EfeitoEmAndamento,
				VenceEm:      venceStr,
				AtualizadoEm: agoraStr,
			}
			return nil
		}
		if !semLinha(errEx) {
			return errEx
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO despacho_efeito_lock (chave, titular, despacho_id, estado, vence_em, atualizado_em)
			VALUES (?, ?, ?, ?, ?, ?)`, chave, titular, p.DespachoID, EfeitoEmAndamento, venceStr, agoraStr); err != nil {
			return err
		}
		out = EfeitoDespachoLock{
			Chave:        chave,
			Titular:      titular,
			DespachoID:   p.DespachoID,
			Estado:       EfeitoEmAndamento,
			VenceEm:      venceStr,
			AtualizadoEm: agoraStr,
		}
		return nil
	})
	return out, err
}

const origemEsperaExplicitaJSON = `{"origem":"wait_explicito"}`

func chaveEsperaExplicitaDespacho(despachoID int64) string {
	return fmt.Sprintf("despacho:%d:espera_explicita", despachoID)
}

func ehChaveInternaDespacho(chave string) bool {
	norm := strings.ToLower(strings.TrimSpace(chave))
	return strings.HasPrefix(norm, "despacho:") && strings.HasSuffix(norm, ":espera_explicita")
}

func ehEfeitoImutavelDespacho(chave string) bool {
	return strings.HasPrefix(chave, "despacho:") &&
		(strings.HasSuffix(chave, ":identidade_hc") ||
			strings.HasSuffix(chave, ":lancamento_hc"))
}

// ConcluirEfeitoDespacho finaliza um efeito local serializado (concluido ou incerto), gravando o resultado.
func (s *Store) ConcluirEfeitoDespacho(ctx context.Context, coord *Coordenador, p PedidoEfeitoDespacho) (EfeitoDespachoLock, error) {
	chave := strings.TrimSpace(p.Chave)
	titular := strings.TrimSpace(p.Titular)
	if chave == "" || titular == "" {
		return EfeitoDespachoLock{}, uso("chave e titular são obrigatórios", "")
	}
	estado := strings.TrimSpace(p.Estado)
	if estado == "" {
		estado = EfeitoConcluido
	}
	if estado != EfeitoConcluido && estado != EfeitoIncerto {
		return EfeitoDespachoLock{}, uso(fmt.Sprintf("estado %q inválido", estado), "use concluido ou incerto")
	}
	var out EfeitoDespachoLock
	err := s.escrever(ctx, func(tx *tx) error {
		if ehChaveInternaDespacho(chave) {
			if (p.DespachoID != nil && *p.DespachoID > 0) || p.US != nil || p.OndaID > 0 {
				if err := s.validarAutoridadeEfeito(ctx, tx, coord, p); err != nil {
					return err
				}
			}
			return conflito("efeito_reservado_interno",
				fmt.Sprintf("efeito %q é reservado à escrita interna da Central e não pode ser concluído nem liberado", chave),
				"registre a decisão pelo comando de status da US")
		}
		var atualTitular, atualEstado string
		var atualRes sql.NullString
		var dispID sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT titular, estado, resultado_json, despacho_id FROM despacho_efeito_lock WHERE chave = ?`, chave).Scan(&atualTitular, &atualEstado, &atualRes, &dispID); err != nil {
			if semLinha(err) {
				return naoEncontrado("efeito não encontrado", "")
			}
			return err
		}
		if dispID.Valid {
			var ondaID int64
			if err := tx.QueryRowContext(ctx, `SELECT onda_id FROM despacho_execucao WHERE id = ?`, dispID.Int64).Scan(&ondaID); err == nil {
				if err := operarOnda(ctx, tx, ondaID); err != nil {
					return err
				}
				if _, err := validarMaquinaDaOnda(ctx, tx, ondaID); err != nil {
					return err
				}
			}
		} else {
			if err := s.validarAutoridadeEfeito(ctx, tx, coord, p); err != nil {
				return err
			}
		}
		if atualTitular != titular {
			return conflito("titular_divergente", fmt.Sprintf("efeito %q pertence ao titular %q, não a %q", chave, atualTitular, titular), "")
		}
		// US #180 R5: identidade concluída e permissão de lançamento consumida são imutáveis,
		// inclusive via Liberar; repetição idêntica preserva o primeiro resultado.
		if atualEstado == EfeitoConcluido && ehEfeitoImutavelDespacho(chave) {
			if p.Liberar {
				return conflito("efeito_imutavel", fmt.Sprintf("efeito %q já foi concluído e não pode ser liberado nem substituído", chave), "")
			}
			atualStr := strings.TrimSpace(atualRes.String)
			novoStr := strings.TrimSpace(p.ResultadoJSON)
			if estado == EfeitoConcluido && atualStr == novoStr {
				out = EfeitoDespachoLock{
					Chave:       chave,
					Titular:     atualTitular,
					Estado:      atualEstado,
					JaConcluido: true,
				}
				if dispID.Valid {
					v := dispID.Int64
					out.DespachoID = &v
				}
				if atualStr != "" {
					out.ResultadoJSON = &atualStr
				}
				return nil
			}
			return conflito("efeito_ja_concluido", fmt.Sprintf("efeito %q já foi concluído e é imutável", chave), "")
		}
		if !p.Liberar && atualEstado == EfeitoConcluido {
			return conflito("efeito_ja_concluido", fmt.Sprintf("efeito %q já foi concluído e é imutável", chave), "")
		}
		agoraStr := s.agora()
		if p.Liberar {
			if _, err := tx.ExecContext(ctx, `DELETE FROM despacho_efeito_lock WHERE chave = ?`, chave); err != nil {
				return err
			}
			out = EfeitoDespachoLock{
				Chave:        chave,
				Titular:      titular,
				Estado:       EfeitoConcluido,
				AtualizadoEm: agoraStr,
			}
			return nil
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_efeito_lock
			SET estado = ?, resultado_json = ?, atualizado_em = ?
			WHERE chave = ?`, estado, nullSeVazio(p.ResultadoJSON), agoraStr, chave); err != nil {
			return err
		}
		out = EfeitoDespachoLock{
			Chave:        chave,
			Titular:      titular,
			Estado:       estado,
			AtualizadoEm: agoraStr,
		}
		if dispID.Valid {
			v := dispID.Int64
			out.DespachoID = &v
		}
		if strings.TrimSpace(p.ResultadoJSON) != "" {
			r := strings.TrimSpace(p.ResultadoJSON)
			out.ResultadoJSON = &r
		}
		return nil
	})
	return out, err
}

func validarCampoDestinoOpcional(campo string, v *string) error {
	if v == nil {
		return nil
	}
	return validarCampoDestinoObrigatorio(campo, *v)
}

func validarCampoDestinoObrigatorio(campo, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return conflito("destino_invalido",
			fmt.Sprintf("%s não pode ser vazio ou conter apenas espaços", campo),
			"informe um valor válido ou omita o campo")
	}
	if raw != trimmed {
		return conflito("destino_invalido",
			fmt.Sprintf("%s não pode conter espaços nas bordas (%q)", campo, raw),
			"informe exatamente a identidade sem espaços extras")
	}
	if strings.ContainsRune(raw, '\x00') {
		return conflito("destino_invalido",
			fmt.Sprintf("%s contém caractere inválido", campo),
			"informe um identificador válido")
	}
	return nil
}

func validarDestinoPersistidoIntegro(d DespachoExecucao, r *Reserva) error {
	campos := []struct {
		nome string
		val  *string
	}{
		{"workspace_id", d.WorkspaceID},
		{"tab_id", d.TabID},
		{"pane_id", d.PaneID},
		{"agente_nome", d.AgenteNome},
		{"sessao_id", d.SessaoID},
	}
	for _, c := range campos {
		if c.val != nil {
			trimmed := strings.TrimSpace(*c.val)
			if trimmed == "" || *c.val != trimmed {
				return conflito("destino_inconsistente",
					fmt.Sprintf("despacho %d possui %s inválido persistido (%q); adoção automática bloqueada", d.ID, c.nome, *c.val),
					"reconcilie o estado inconsistente ou abra nova tentativa")
			}
		}
	}
	if r != nil && r.PaneID != nil && *r.PaneID != "" && d.PaneID != nil && *d.PaneID != "" && *r.PaneID != *d.PaneID {
		return conflito("destino_inconsistente",
			fmt.Sprintf("reserva %d está vinculada ao pane %q, mas despacho %d está vinculado ao pane %q", r.ID, *r.PaneID, d.ID, *d.PaneID),
			"reconcilie a contradição de pane ou abra nova tentativa")
	}
	return nil
}

func verificarLockVinculoSemSessao(ctx context.Context, tx *tx, d DespachoExecucao, titular string, bloquearEmAndamento bool) error {
	if d.SessaoID != nil && *d.SessaoID != "" {
		return nil
	}
	var est, tit string
	chave := fmt.Sprintf("despacho:%d:vinculo_sessao", d.ID)
	err := tx.QueryRowContext(ctx, `SELECT estado, titular FROM despacho_efeito_lock WHERE chave = ?`, chave).Scan(&est, &tit)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	switch est {
	case EfeitoConcluido:
		return conflito("vinculo_sessao_inconsistente",
			fmt.Sprintf("efeito %q está concluído sem sessão vinculada no despacho %d; adoção automática bloqueada", chave, d.ID),
			"reconcilie o estado inconsistente ou abra nova tentativa")
	case EfeitoIncerto:
		return conflito("vinculo_sessao_incerto",
			fmt.Sprintf("efeito %q está incerto sem sessão confirmada no despacho %d; adoção automática bloqueada", chave, d.ID),
			"reconcilie a sessão real do agente ou abra nova tentativa")
	case EfeitoEmAndamento:
		if bloquearEmAndamento {
			return conflito("vinculo_sessao_incerto",
				fmt.Sprintf("efeito %q ainda está em andamento sem sessão vinculada no despacho %d", chave, d.ID),
				"aguarde a conclusão do vínculo ou reconcilie antes de enviar")
		}
		if titular != "" && tit != titular {
			return conflito("titular_divergente",
				fmt.Sprintf("efeito %q pertence ao titular %q, não a %q", chave, tit, titular), "")
		}
	}
	return nil
}

func codigoDivergenciaDestino(campo string) string {
	switch campo {
	case "sessao_id":
		return "sessao_alterada"
	case "pane_id":
		return "pane_divergente"
	case "agente_nome":
		return "agente_divergente"
	case "workspace_id":
		return "workspace_divergente"
	case "tab_id":
		return "tab_divergente"
	default:
		return "destino_divergente"
	}
}

// VincularDestinoDespacho fixa de forma controlada e imutável o destino da tentativa (painel esperado,
// workspace, tab, agente e sessão) em transação curta condicionada à execução, ao titular, à reserva
// vigente e à geração. Repetir o mesmo valor é idempotente; omissão mantém o valor existente; vazio
// explícito, espaços e alteração de identidade são recusados.
func (s *Store) VincularDestinoDespacho(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoVinculoDestinoDespacho) (DespachoExecucao, error) {
	titular := strings.TrimSpace(p.TitularExecucao)
	if p.ID <= 0 || titular == "" {
		return DespachoExecucao{}, uso("id e titular_execucao são obrigatórios", "")
	}
	if p.ReservaGeracao < 1 {
		return DespachoExecucao{}, uso("reserva_geracao válida é obrigatória para vincular destino", "")
	}
	for _, c := range []struct {
		nome string
		val  *string
	}{
		{"workspace_id", p.WorkspaceID},
		{"tab_id", p.TabID},
		{"pane_id", p.PaneID},
		{"agente_nome", p.AgenteNome},
		{"sessao_id", p.SessaoID},
	} {
		if err := validarCampoDestinoOpcional(c.nome, c.val); err != nil {
			return DespachoExecucao{}, err
		}
	}

	var out DespachoExecucao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		d, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ? AND projeto = ? AND ref = ?`, p.ID, alvo.Projeto, alvo.Ref))
		if err != nil {
			if semLinha(err) {
				return naoEncontrado("despacho não encontrado", "")
			}
			return err
		}
		if d.TitularExecucao != titular {
			return conflito("titular_divergente", fmt.Sprintf("despacho %d pertence ao titular %q", d.ID, d.TitularExecucao), "")
		}
		if d.Estado == DespachoEmEnvio || d.Estado == DespachoEntregaIncerta ||
			d.Estado == DespachoEnviado || d.Estado == DespachoConcluido ||
			d.Estado == DespachoSuperado || d.Estado == DespachoCancelado {
			return conflito("despacho_encerrado", fmt.Sprintf("despacho %d está em %s e não aceita vínculo de destino", d.ID, d.Estado), "")
		}
		if d.ReservaID == nil || d.ReservaGeracao == nil {
			return conflito("reserva_ausente", "despacho sem reserva vinculada", "")
		}
		if *d.ReservaGeracao != p.ReservaGeracao {
			return conflito(CodigoReservaFencing, fmt.Sprintf("geração %d diverge da vigente %d", p.ReservaGeracao, *d.ReservaGeracao), "")
		}
		r, err := reservaPorID(ctx, tx, *d.ReservaID)
		if err != nil {
			return err
		}
		dono := autor(coord, alvo)
		if r.Dono != dono || r.Geracao != *d.ReservaGeracao {
			return conflito(CodigoReservaFencing, fmt.Sprintf("reserva %d não pertence mais a %s (geração %d)", r.ID, dono, *d.ReservaGeracao), "")
		}
		if r.Estado != ReservaAtiva {
			return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "")
		}
		if r.VenceEm <= s.agora() {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "")
		}
		if err := validarDestinoPersistidoIntegro(d, &r); err != nil {
			return err
		}
		if p.SessaoID != nil && d.SessaoID == nil {
			if err := verificarLockVinculoSemSessao(ctx, tx, d, titular, false); err != nil {
				return err
			}
		}

		// Confere contra o pane já vinculado à reserva.
		if r.PaneID != nil && *r.PaneID != "" && p.PaneID != nil && *p.PaneID != *r.PaneID {
			return conflito("pane_divergente",
				fmt.Sprintf("reserva %d já está vinculada ao pane %q; pane %q recusado", r.ID, *r.PaneID, *p.PaneID),
				"use o painel esperado da reserva ou abra nova tentativa")
		}

		// Compara cada campo fornecido com o vínculo já gravado (imutável; repetição exata é idempotente).
		pares := []struct {
			nome  string
			atual *string
			novo  *string
		}{
			{"workspace_id", d.WorkspaceID, p.WorkspaceID},
			{"tab_id", d.TabID, p.TabID},
			{"pane_id", d.PaneID, p.PaneID},
			{"agente_nome", d.AgenteNome, p.AgenteNome},
			{"sessao_id", d.SessaoID, p.SessaoID},
		}
		mudou := false
		for _, par := range pares {
			if par.novo == nil {
				continue
			}
			if par.atual != nil {
				if *par.novo != *par.atual {
					return conflito(codigoDivergenciaDestino(par.nome),
						fmt.Sprintf("despacho %d já está vinculado a %s %q; valor %q recusado", d.ID, par.nome, *par.atual, *par.novo),
						"reconcilie o destino original ou abra nova tentativa")
				}
				continue
			}
			mudou = true
		}

		// Sessão só pode ser vinculada quando há painel esperado conhecido e compatível.
		paneGravar := p.PaneID
		if d.PaneID == nil && paneGravar == nil && r.PaneID != nil && *r.PaneID != "" {
			v := *r.PaneID
			paneGravar = &v
			mudou = true
		}
		if p.SessaoID != nil && d.PaneID == nil && paneGravar == nil {
			return conflito("pane_ausente",
				fmt.Sprintf("despacho %d não pode vincular sessão %q sem painel esperado", d.ID, *p.SessaoID),
				"fixe o painel esperado antes de vincular a sessão")
		}

		if !mudou {
			out = d
			return nil
		}

		novoEstado := d.Estado
		if novoEstado == DespachoReservado {
			novoEstado = DespachoPreparando
		}
		novaEtapa := strings.TrimSpace(p.EtapaAtual)
		if novaEtapa == "" {
			if p.SessaoID != nil && d.SessaoID == nil {
				novaEtapa = "vinculo_sessao"
			} else {
				novaEtapa = "vinculo_destino"
			}
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_execucao SET
				etapa_atual = ?, estado = ?,
				workspace_id = COALESCE(workspace_id, ?),
				tab_id = COALESCE(tab_id, ?),
				pane_id = COALESCE(pane_id, ?),
				agente_nome = COALESCE(agente_nome, ?),
				sessao_id = COALESCE(sessao_id, ?),
				atualizado_em = ?
			WHERE id = ?`,
			novaEtapa, novoEstado,
			p.WorkspaceID, p.TabID, paneGravar, p.AgenteNome, p.SessaoID,
			agora, d.ID,
		); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "despacho.etapa",
			detalhe: map[string]any{
				"id":     d.ID,
				"etapa":  novaEtapa,
				"estado": novoEstado,
			},
		}); err != nil {
			return err
		}
		out, err = lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ?`, d.ID))
		return err
	})
	return out, err
}

// AtualizarDespachoExecucao atualiza metadados e etapa de preparação sob verificação de titular e geração.
// Não cria nem altera vínculo de destino (workspace, tab, pane, agente, sessão); durante compatibilidade
// com clientes antigos, aceita apenas omissão ou repetição exata dos campos já vinculados.
func (s *Store) AtualizarDespachoExecucao(ctx context.Context, coord *Coordenador, ref refs.US, a AtualizacaoDespachoExecucao) (DespachoExecucao, error) {
	if a.ID <= 0 || strings.TrimSpace(a.TitularExecucao) == "" {
		return DespachoExecucao{}, uso("id e titular_execucao são obrigatórios", "")
	}
	for _, c := range []struct {
		nome string
		val  *string
	}{
		{"workspace_id", a.WorkspaceID},
		{"tab_id", a.TabID},
		{"pane_id", a.PaneID},
		{"agente_nome", a.AgenteNome},
		{"sessao_id", a.SessaoID},
	} {
		if err := validarCampoDestinoOpcional(c.nome, c.val); err != nil {
			return DespachoExecucao{}, err
		}
	}
	var out DespachoExecucao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		d, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ? AND projeto = ? AND ref = ?`, a.ID, alvo.Projeto, alvo.Ref))
		if err != nil {
			if semLinha(err) {
				return naoEncontrado("despacho não encontrado", "")
			}
			return err
		}
		if d.TitularExecucao != strings.TrimSpace(a.TitularExecucao) {
			return conflito("titular_divergente", fmt.Sprintf("despacho %d pertence ao titular %q", d.ID, d.TitularExecucao), "")
		}
		if a.ReservaGeracao > 0 && d.ReservaGeracao != nil && *d.ReservaGeracao != a.ReservaGeracao {
			return conflito(CodigoReservaFencing, fmt.Sprintf("geração %d diverge da vigente %d", a.ReservaGeracao, *d.ReservaGeracao), "")
		}
		if d.Estado == DespachoEmEnvio || d.Estado == DespachoEntregaIncerta ||
			d.Estado == DespachoEnviado || d.Estado == DespachoConcluido ||
			d.Estado == DespachoSuperado || d.Estado == DespachoCancelado {
			return conflito("despacho_encerrado", fmt.Sprintf("despacho %d está em %s e não aceita atualização genérica", d.ID, d.Estado), "")
		}
		if strings.TrimSpace(a.EstadoEsperado) != "" && d.Estado != strings.TrimSpace(a.EstadoEsperado) {
			return conflito("estado_despacho_divergente", fmt.Sprintf("despacho %d está em %s, esperado %s", d.ID, d.Estado, a.EstadoEsperado), "")
		}
		// B2: valida reserva vigente ao avançar preparo.
		var resPtr *Reserva
		if d.ReservaID != nil {
			if r, rerr := reservaPorID(ctx, tx, *d.ReservaID); rerr == nil {
				if r.Estado != ReservaAtiva {
					return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "")
				}
				if r.VenceEm <= s.agora() {
					return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "")
				}
				rCopy := r
				resPtr = &rCopy
			}
		}
		// Não permite saltar para em_envio/enviado por esta rota genérica (exige ReivindicarEnvioDespacho).
		if a.Estado == DespachoEmEnvio || a.Estado == DespachoEnviado {
			return uso("use ReivindicarEnvioDespacho e ConfirmarEnvioDespacho para transições de envio", "")
		}
		// B3 (R8): atualizações comuns de etapa ou erro não criam nem alteram destino.
		// Durante compatibilidade com clientes antigos, aceita apenas omissão ou repetição exata
		// dos campos já vinculados; qualquer valor novo, divergente, vazio ou com espaços é recusado.
		for _, par := range []struct {
			nome  string
			atual *string
			novo  *string
		}{
			{"workspace_id", d.WorkspaceID, a.WorkspaceID},
			{"tab_id", d.TabID, a.TabID},
			{"pane_id", d.PaneID, a.PaneID},
			{"agente_nome", d.AgenteNome, a.AgenteNome},
			{"sessao_id", d.SessaoID, a.SessaoID},
		} {
			if par.novo == nil {
				continue
			}
			if par.atual == nil || *par.atual == "" {
				return conflito("destino_somente_via_vinculo",
					fmt.Sprintf("atualização genérica não pode definir %s %q no despacho %d", par.nome, *par.novo, d.ID),
					"use VincularDestinoDespacho para registrar o vínculo do destino")
			}
			if *par.novo != *par.atual {
				return conflito(codigoDivergenciaDestino(par.nome),
					fmt.Sprintf("despacho %d já está vinculado a %s %q; valor %q recusado", d.ID, par.nome, *par.atual, *par.novo),
					"reconcilie o destino original ou abra nova tentativa")
			}
		}
		novoEstado := d.Estado
		if strings.TrimSpace(a.Estado) != "" {
			novoEstado = strings.TrimSpace(a.Estado)
		}
		if novoEstado == DespachoProntoParaEnvio {
			if err := validarDestinoPersistidoIntegro(d, resPtr); err != nil {
				return err
			}
			if err := verificarLockVinculoSemSessao(ctx, tx, d, d.TitularExecucao, true); err != nil {
				return err
			}
		}
		novaEtapa := d.EtapaAtual
		if strings.TrimSpace(a.EtapaAtual) != "" {
			novaEtapa = strings.TrimSpace(a.EtapaAtual)
		}
		efeito := d.EfeitoPendente
		if a.LimparEfeito {
			efeito = nil
		} else if a.EfeitoPendente != nil {
			efeito = a.EfeitoPendente
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_execucao SET
				etapa_atual = ?, estado = ?, efeito_pendente = ?,
				worktree = COALESCE(?, worktree),
				branch = COALESCE(?, branch),
				modelo_observado = COALESCE(?, modelo_observado),
				familia_observada = COALESCE(?, familia_observada),
				pacote_caminho = COALESCE(?, pacote_caminho),
				pacote_hash = COALESCE(?, pacote_hash),
				motivo_erro = COALESCE(?, motivo_erro),
				atualizado_em = ?
			WHERE id = ?`,
			novaEtapa, novoEstado, efeito,
			a.Worktree, a.Branch,
			a.ModeloObservado, a.FamiliaObservada, a.PacoteCaminho, a.PacoteHash, a.MotivoErro,
			agora, d.ID,
		); err != nil {
			return err
		}
		tipoEv := "despacho.etapa"
		if novoEstado == DespachoFalhaParcial {
			tipoEv = "despacho.falha_parcial"
		}
		det := map[string]any{
			"id":     d.ID,
			"etapa":  novaEtapa,
			"estado": novoEstado,
		}
		if a.MotivoErro != nil && strings.TrimSpace(*a.MotivoErro) != "" {
			det["motivo"] = strings.TrimSpace(*a.MotivoErro)
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo),
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        tipoEv,
			detalhe:     det,
		}); err != nil {
			return err
		}
		out, err = lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ?`, d.ID))
		return err
	})
	return out, err
}

// ReivindicarEnvioDespacho revalida reserva, geração, conferência de modelo, ausência de entrega superveniente
// e emite token_envio exclusivo apenas para o titular vencedor antes da chamada a herdr-workers.sh prompt.
func (s *Store) ReivindicarEnvioDespacho(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoEnvioDespacho) (ResultadoEnvioDespacho, error) {
	if p.ID <= 0 || strings.TrimSpace(p.TitularExecucao) == "" {
		return ResultadoEnvioDespacho{}, uso("id e titular_execucao são obrigatórios", "")
	}
	if err := validarCampoDestinoObrigatorio("pane_id", p.PaneID); err != nil {
		return ResultadoEnvioDespacho{}, err
	}
	if err := validarCampoDestinoObrigatorio("agente_nome", p.AgenteNome); err != nil {
		return ResultadoEnvioDespacho{}, err
	}
	if err := validarCampoDestinoObrigatorio("sessao_id", p.SessaoID); err != nil {
		return ResultadoEnvioDespacho{}, err
	}
	var out ResultadoEnvioDespacho
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if err := validarSemEspera(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		d, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ? AND projeto = ? AND ref = ?`, p.ID, alvo.Projeto, alvo.Ref))
		if err != nil {
			if semLinha(err) {
				return naoEncontrado("despacho não encontrado", "")
			}
			return err
		}
		if d.TitularExecucao != strings.TrimSpace(p.TitularExecucao) {
			return conflito("titular_divergente", fmt.Sprintf("despacho %d pertence ao titular %q", d.ID, d.TitularExecucao), "")
		}
		if d.Estado == DespachoEmEnvio || d.Estado == DespachoEntregaIncerta {
			return conflito("envio_ja_reivindicado", fmt.Sprintf("despacho %d já está em %s; não reenvie", d.ID, d.Estado), "reconcilie a entrega existente antes de decidir")
		}
		if d.Estado == DespachoEnviado || d.Estado == DespachoConcluido {
			return conflito("envio_ja_confirmado", fmt.Sprintf("despacho %d já foi enviado (%s)", d.ID, d.Estado), "")
		}
		if d.Estado != DespachoProntoParaEnvio {
			return conflito("despacho_nao_elegivel_envio", fmt.Sprintf("despacho %d está em %s; exige pronto_para_envio", d.ID, d.Estado), "")
		}
		if d.Papel == "revisao" && s.ultima >= 36 {
			alvoRev := AlvoVariantes{d.Ciclo, d.Rodada, d.PRURL, d.SHA, d.VersaoEntrega}
			if err := exigirVariantes(ctx, tx, alvo, alvoRev); err != nil {
				return err
			}
			if d.ReservaID != nil {
				if err := conferirAlvoRevisao(ctx, tx, *d.ReservaID, d.TransicaoOrigemID, alvoRev); err != nil {
					return err
				}
			}
		}
		// B1/B2: exige despacho_controle conferido vinculado antes de qualquer envio!
		if d.DespachoControleID == nil {
			return conflito("modelo_nao_conferido", "despacho sem controle de modelo vinculado; confira identidade e modelo antes de enviar", "")
		}
		// B3: verifica ausência de entrega superveniente para a mesma (US, ciclo, rodada, versão).
		if d.Papel == "implementacao" {
			var jaEntregue bool
			if err := tx.QueryRowContext(ctx, `
				SELECT EXISTS(SELECT 1 FROM entrega_rodada WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND versao >= ?)`,
				alvo.Projeto, alvo.Ref, d.Ciclo, d.Rodada, d.VersaoEntrega).Scan(&jaEntregue); err != nil {
				return err
			}
			if jaEntregue {
				return conflito("entrega_superveniente", "já existe entrega registrada para esta rodada; envio cancelado", "")
			}
		}
		// Revalida SHA se o despacho está vinculado a um SHA.
		if d.SHA != "" && strings.TrimSpace(p.SHA) != "" && !strings.EqualFold(d.SHA, strings.TrimSpace(p.SHA)) {
			return conflito("sha_alterado", fmt.Sprintf("SHA atual %s diverge do SHA do despacho %s", p.SHA, d.SHA), "regenere o contrato para o novo SHA")
		}
		// Revalida reserva vigente e fencing.
		if d.ReservaID == nil || d.ReservaGeracao == nil {
			return conflito("reserva_ausente", "despacho sem reserva vinculada", "")
		}
		if p.ReservaGeracao > 0 && *d.ReservaGeracao != p.ReservaGeracao {
			return conflito(CodigoReservaFencing, fmt.Sprintf("geração %d diverge da reserva %d", p.ReservaGeracao, *d.ReservaGeracao), "")
		}
		r, err := reservaPorID(ctx, tx, *d.ReservaID)
		if err != nil {
			return err
		}
		dono := autor(coord, alvo)
		if r.Dono != dono || r.Geracao != *d.ReservaGeracao {
			return conflito(CodigoReservaFencing, fmt.Sprintf("reserva %d não pertence mais a %s (geração %d)", r.ID, dono, *d.ReservaGeracao), "")
		}
		if r.Estado != ReservaAtiva {
			return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "")
		}
		if r.VenceEm <= s.agora() {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "")
		}
		// B3 (R8): valida integridade do estado persistido, efeito de vínculo e identidade completa.
		if err := validarDestinoPersistidoIntegro(d, &r); err != nil {
			return err
		}
		if err := verificarLockVinculoSemSessao(ctx, tx, d, d.TitularExecucao, true); err != nil {
			return err
		}
		if r.PaneID != nil && *r.PaneID != "" && p.PaneID != *r.PaneID {
			return conflito("pane_divergente",
				fmt.Sprintf("reserva %d exige pane vinculado %q, recebido %q", r.ID, *r.PaneID, p.PaneID),
				"reconcilie o pane original ou abra nova tentativa")
		}
		if d.PaneID != nil && p.PaneID != *d.PaneID {
			return conflito("pane_divergente",
				fmt.Sprintf("despacho %d exige pane vinculado %q, recebido %q", d.ID, *d.PaneID, p.PaneID),
				"reconcilie o pane original ou abra nova tentativa")
		}
		if d.AgenteNome != nil && p.AgenteNome != *d.AgenteNome {
			return conflito("agente_divergente",
				fmt.Sprintf("despacho %d exige agente vinculado %q, recebido %q", d.ID, *d.AgenteNome, p.AgenteNome),
				"reconcilie o agente original ou abra nova tentativa")
		}
		if d.SessaoID != nil && p.SessaoID != *d.SessaoID {
			return conflito("sessao_alterada",
				fmt.Sprintf("despacho %d exige sessão vinculada %q, recebido %q", d.ID, *d.SessaoID, p.SessaoID),
				"reconcilie a sessão original ou abra nova tentativa")
		}
		// Se há despacho_controle vinculado, exige modelo conferido e sem divergência.
		if d.DespachoControleID != nil {
			var conf, div bool
			if err := tx.QueryRowContext(ctx, `SELECT conferido, divergencia FROM despacho_controle WHERE id = ?`, *d.DespachoControleID).Scan(&conf, &div); err != nil {
				return err
			}
			if !conf || div {
				return conflito("modelo_nao_conferido", "identidade/modelo real do pane não conferido ou divergente no despacho_controle", "confira o modelo efetivo antes de enviar")
			}
		}
		// Verifica se não houve veto humano registrado para este despacho.
		var vetoAberto bool
		var respVeto, opsVeto sql.NullString
		var opcaoVeto sql.NullInt64
		errV := tx.QueryRowContext(ctx, `
			SELECT aberta, resposta, resposta_opcao, opcoes
			FROM pendencia WHERE projeto = ? AND ref = ? AND despacho_reenvio_id = ?
			ORDER BY numero DESC LIMIT 1`, alvo.Projeto, alvo.Ref, d.ID).Scan(&vetoAberto, &respVeto, &opcaoVeto, &opsVeto)
		if errV == nil {
			if vetoAberto {
				return conflito("decisao_reenvio_pendente", "há decisão humana de reenvio aberta para este despacho", "")
			}
			if veta, _ := efeitoVetoDaEscolha(respVeto, opcaoVeto, opsVeto); veta {
				return conflito("reenvio_vetado", "reenvio vetado pela pessoa para este despacho", "")
			}
		}

		tok, err := gerarTokenEnvio()
		if err != nil {
			return err
		}
		// S4: recupera o snapshot versionado dos itens de pendência autorizados na transição origem
		// (ou captura na rodada da transição origem / despacho atual) para consumir EXCLUSIVAMENTE essas versões após confirmação!
		var itensAutJSON *string
		if d.TransicaoOrigemID != nil && *d.TransicaoOrigemID > 0 {
			var snap sql.NullString
			if errSnap := tx.QueryRowContext(ctx, `SELECT resultado_json FROM despacho_efeito_lock WHERE chave = ?`,
				fmt.Sprintf("itens-lote:tr:%d", *d.TransicaoOrigemID)).Scan(&snap); errSnap == nil && snap.Valid && strings.TrimSpace(snap.String) != "" {
				s := strings.TrimSpace(snap.String)
				itensAutJSON = &s
			}
			if itensAutJSON == nil {
				var trRod int
				var trPR string
				if errTr := tx.QueryRowContext(ctx, `SELECT rodada, pr_url FROM transicao_execucao WHERE id = ?`, *d.TransicaoOrigemID).Scan(&trRod, &trPR); errTr == nil && trRod > 0 && strings.TrimSpace(trPR) != "" {
					itensAutJSON, err = capturarItensAutorizadosLote(ctx, tx, alvo.Projeto, alvo.Ref, d.Ciclo, &trPR, trRod)
					if err != nil {
						return err
					}
				}
			}
		}
		if itensAutJSON == nil {
			var prPtr *string
			if strings.TrimSpace(d.PRURL) != "" {
				prCopy := strings.TrimSpace(d.PRURL)
				prPtr = &prCopy
			}
			itensAutJSON, err = capturarItensAutorizadosLote(ctx, tx, alvo.Projeto, alvo.Ref, d.Ciclo, prPtr, d.Rodada)
			if err != nil {
				return err
			}
		}
		// S4 (R5): reduz o conjunto autorizado ao subconjunto explicitamente selecionado, conferindo
		// código e versão antes de qualquer transmissão. Item fora do escopo ou com versão diferente
		// recusa o envio; sem seleção, o envio não consome nenhum item.
		itensAutJSON, err = selecionarItensAplicados(itensAutJSON, p.ItensAplicados)
		if err != nil {
			return err
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_execucao
			SET estado = ?, etapa_atual = ?,
			    pane_id = COALESCE(pane_id, ?),
			    agente_nome = COALESCE(agente_nome, ?),
			    sessao_id = COALESCE(sessao_id, ?),
			    evidencia_entrega = COALESCE(?, evidencia_entrega),
			    token_envio = ?, atualizado_em = ?
			WHERE id = ?`,
			DespachoEmEnvio, DespachoEmEnvio, p.PaneID, p.AgenteNome,
			p.SessaoID, itensAutJSON, tok, agora, d.ID); err != nil {
			return err
		}
		// Token nunca vai ao diário!
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "despacho.envio_reivindicado",
			detalhe: map[string]any{
				"id":     d.ID,
				"ciclo":  d.Ciclo,
				"rodada": d.Rodada,
				"papel":  d.Papel,
			},
		}); err != nil {
			return err
		}
		upd, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ?`, d.ID))
		if err != nil {
			return err
		}
		out = ResultadoEnvioDespacho{Execucao: upd, TokenEnvio: tok}
		return nil
	})
	return out, err
}

// ConfirmarEnvioDespacho registra o desfecho real do envio (entregue, timeout reconciliado, recusa pré-envio ou incerto).
func (s *Store) ConfirmarEnvioDespacho(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoConfirmacaoEnvioDespacho) (DespachoExecucao, error) {
	if p.ID <= 0 || strings.TrimSpace(p.TitularExecucao) == "" {
		return DespachoExecucao{}, uso("id e titular_execucao são obrigatórios", "")
	}
	resTipo := strings.ToLower(strings.TrimSpace(p.Resultado))
	if resTipo != "entregue" && resTipo != "entregue_timeout" && resTipo != "recusado_pre_envio" && resTipo != "nao_confirmado" && resTipo != "reconciliado" {
		return DespachoExecucao{}, uso(fmt.Sprintf("resultado %q inválido", p.Resultado), "use entregue, entregue_timeout, recusado_pre_envio, nao_confirmado ou reconciliado")
	}
	var out DespachoExecucao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		d, err := lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ? AND projeto = ? AND ref = ?`, p.ID, alvo.Projeto, alvo.Ref))
		if err != nil {
			if semLinha(err) {
				return naoEncontrado("despacho não encontrado", "")
			}
			return err
		}
		obsRaw := p.SessaoObservada
		obsTrim := strings.TrimSpace(obsRaw)
		obsInformada := obsRaw != ""
		obsMalformada := obsInformada && (obsTrim == "" || obsRaw != obsTrim)
		obsDiverge := obsMalformada || (obsInformada && (d.SessaoID == nil || *d.SessaoID == "" || obsTrim != *d.SessaoID))

		if d.Estado == DespachoEnviado && (resTipo == "entregue" || resTipo == "entregue_timeout" || resTipo == "reconciliado") {
			if obsDiverge {
				return conflito("sessao_alterada",
					fmt.Sprintf("despacho %d já confirmado na sessão %q; confirmação com sessão %q recusada", d.ID, derefStr(d.SessaoID), obsRaw),
					"preserve o destino original já confirmado")
			}
			// Idempotente se já confirmado com a mesma sessão (ou sem divergência).
			out = d
			return nil
		}
		if d.Estado != DespachoEmEnvio && d.Estado != DespachoEntregaIncerta {
			return conflito("despacho_estado_invalido", fmt.Sprintf("despacho %d está em %s, esperado em_envio ou entrega_incerta", d.ID, d.Estado), "")
		}
		if d.Estado == DespachoEntregaIncerta && resTipo == "recusado_pre_envio" {
			return conflito("entrega_incerta_exige_reconciliacao",
				fmt.Sprintf("despacho %d está em entrega_incerta; não pode retroceder para recusado_pre_envio", d.ID),
				"reconcilie a entrega existente ou abra decisão vinculada ao despacho")
		}
		var tokAtual sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT token_envio FROM despacho_execucao WHERE id = ?`, d.ID).Scan(&tokAtual); err != nil {
			return err
		}
		// US #180 R9: exige o titular vigente na Store em TODAS as confirmações (inclusive reconciliado)
		// antes de qualquer escrita em despacho, US ou telemetria.
		if d.TitularExecucao != strings.TrimSpace(p.TitularExecucao) {
			return conflito("titular_divergente", fmt.Sprintf("despacho %d pertence ao titular %q", d.ID, d.TitularExecucao), "")
		}
		// Em em_envio exige também o token exclusivo do vencedor (exceto reconciliação explícita por recibo).
		if resTipo != "reconciliado" {
			if !tokAtual.Valid || tokAtual.String == "" || strings.TrimSpace(p.TokenEnvio) != tokAtual.String {
				return conflito("token_envio_invalido", "token_envio ausente ou divergente do vencedor", "")
			}
		} else {
			if strings.TrimSpace(p.Evidencia) == "" {
				return uso("reconciliação exige evidencia atribuível à tentativa", "")
			}
			if obsDiverge {
				return conflito("sessao_alterada",
					fmt.Sprintf("reconciliação do despacho %d recusada: sessão observada %q diverge do destino vinculado %q", d.ID, obsRaw, derefStr(d.SessaoID)),
					"mantenha entrega_incerta até reconciliar com a sessão original ou abrir nova tentativa")
			}
		}

		agora := s.agora()
		var novoEstado, tipoEv string
		var enviadoEm any
		var limparToken bool
		evid := strings.TrimSpace(p.Evidencia)
		motivo := strings.TrimSpace(p.Motivo)
		switch resTipo {
		case "entregue", "entregue_timeout", "reconciliado":
			if obsDiverge {
				// B3 (R8): após possível transmissão, evidência divergente nunca sobrescreve o destino
				// original nem promove a enviado; registra a evidência separadamente e sinaliza entrega incerta.
				novoEstado = DespachoEntregaIncerta
				tipoEv = "despacho.entrega_incerta"
				evidDiv := fmt.Sprintf("confirmacao_divergente:sessao_observada=%q,sessao_vinculada=%q", obsRaw, derefStr(d.SessaoID))
				if evid != "" {
					evid = evid + ";" + evidDiv
				} else {
					evid = evidDiv
				}
				motDiv := fmt.Sprintf("sessao_confirmacao_divergente: confirmação %s trouxe sessão %q divergente do destino vinculado %q", resTipo, obsRaw, derefStr(d.SessaoID))
				if motivo != "" {
					motivo = motivo + "; " + motDiv
				} else {
					motivo = motDiv
				}
			} else {
				novoEstado = DespachoEnviado
				enviadoEm = agora
				tipoEv = "despacho.enviado"
				if resTipo == "reconciliado" {
					tipoEv = "despacho.reconciliado"
				}
			}
		case "recusado_pre_envio":
			novoEstado = DespachoFalhaParcial
			limparToken = true
			tipoEv = "despacho.falha_parcial"
		case "nao_confirmado":
			novoEstado = DespachoEntregaIncerta
			tipoEv = "despacho.entrega_incerta"
		}
		var tokNovo any = tokAtual
		if limparToken {
			tokNovo = nil
		}
		if evid == "" {
			evid = resTipo
		}
		if obsInformada && !strings.Contains(evid, "sessao_observada=") {
			evid = fmt.Sprintf("%s;sessao_observada=%q", evid, obsRaw)
		}
		// B3 (R8): a confirmação registra a evidência separadamente e NUNCA muta sessao_id/pane_id.
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_execucao
			SET estado = ?, etapa_atual = ?, evidencia_entrega = ?, motivo_erro = ?,
			    token_envio = ?, enviado_em = COALESCE(?, enviado_em), atualizado_em = ?
			WHERE id = ?`,
			novoEstado, novoEstado, evid, nullSeVazio(motivo),
			tokNovo, enviadoEm, agora, d.ID); err != nil {
			return err
		}
		// S4: após confirmação do envio, consome exclusivamente os itens/versões autorizados no pré-envio!
		if novoEstado == DespachoEnviado && d.EvidenciaEntrega != nil && strings.HasPrefix(strings.TrimSpace(*d.EvidenciaEntrega), "[") {
			if err := consumirItensAutorizadosLote(ctx, tx, alvo.Projeto, alvo.Ref, d.EvidenciaEntrega, agora); err != nil {
				return err
			}
		}
		det := map[string]any{
			"id":        d.ID,
			"resultado": resTipo,
			"estado":    novoEstado,
		}
		if novoEstado == DespachoEnviado && d.EvidenciaEntrega != nil && strings.HasPrefix(strings.TrimSpace(*d.EvidenciaEntrega), "[") {
			var aplicados []itemAutorizadoLote
			if json.Unmarshal([]byte(*d.EvidenciaEntrega), &aplicados) == nil {
				det["itens_aplicados"] = aplicados
			}
		}
		if motivo != "" {
			det["motivo"] = motivo
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo),
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        tipoEv,
			detalhe:     det,
		}); err != nil {
			return err
		}
		out, err = lerDespachoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE id = ?`, d.ID))
		if err != nil {
			return err
		}
		if out.Estado == DespachoEnviado {
			if err := s.inicioTx(ctx, tx, alvo, out.Ciclo, out.Rodada, out.Papel, refDesp(out), strVal(out.EnviadoEm), &out, identidadeDespacho(&out)); err != nil {
				return err
			}
		}
		// US #180 P3 / R9: projeta o status da US (reutilizando aplicarStatusUSTx) e grava a
		// telemetria na MESMA transação SQL exclusivamente quando o cliente solicita explicitamente
		// `ConfirmacaoAtomica: true` (após conferir CapacidadesDespacho). Clientes anteriores
		// (v18–v25) preservam integralmente a semântica anterior!
		if novoEstado == DespachoEnviado && p.ConfirmacaoAtomica {
			if err := s.finalizarProjecaoDespachoTx(ctx, tx, coord, alvo, out); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// houveMudancaManualUSDepoisDeEnvioTx verifica pela ordem estritamente monotônica de `evento.id`
// (sob o advisory lock de escrita do esquema) se houve qualquer comando explícito sobre a US
// (`us.status` ou `us.espera`, inclusive `wait` sem motivo) após o evento `despacho.envio_reivindicado`
// do despacho `despachoID`. Faz parse JSON seguro apenas dos eventos `despacho.envio_reivindicado`.
func (s *Store) houveMudancaManualUSDepoisDeEnvioTx(ctx context.Context, tx *tx, projeto string, ref int, despachoID int64) (bool, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, detalhe FROM evento
		WHERE projeto = ? AND ref = ? AND tipo = 'despacho.envio_reivindicado'
		ORDER BY id DESC`, projeto, ref)
	if err != nil {
		return false, err
	}
	var idEnvio int64
	for rows.Next() {
		var evID int64
		var raw string
		if err := rows.Scan(&evID, &raw); err != nil {
			rows.Close()
			return false, err
		}
		var det struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal([]byte(raw), &det) == nil && det.ID == despachoID {
			idEnvio = evID
			break
		}
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	// US #180 R10/R11: verifica marca interna idempotente de `wait` explícito direto gravada
	// por aplicarStatusUSTx durante o envio pendente deste despacho, exigindo vínculo exato
	// com despacho_id, estado concluído e origem interna.
	var espDummy int
	errEsp := tx.QueryRowContext(ctx, `
		SELECT 1 FROM despacho_efeito_lock
		WHERE chave = ? AND despacho_id = ? AND estado = ? AND resultado_json = ?
		LIMIT 1`,
		chaveEsperaExplicitaDespacho(despachoID), despachoID, EfeitoConcluido, origemEsperaExplicitaJSON).Scan(&espDummy)
	if errEsp == nil {
		return true, nil
	}
	if !semLinha(errEsp) {
		return false, errEsp
	}
	if idEnvio <= 0 {
		return false, nil
	}
	var dummy int
	err = tx.QueryRowContext(ctx, `
		SELECT 1 FROM evento
		WHERE projeto = ? AND ref = ? AND tipo IN ('us.status', 'us.espera') AND id > ?
		LIMIT 1`, projeto, ref, idEnvio).Scan(&dummy)
	if err != nil {
		if semLinha(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// finalizarProjecaoDespachoTx projeta atomicamente o status da US (compartilhando aplicarStatusUSTx)
// e grava o evento de telemetria do despacho dentro da mesma transação de ConfirmarEnvioDespacho (US #180 P3/R9).
// Usa exclusivamente dados persistidos (despacho_execucao, despacho_controle, reserva, evento e us),
// nunca regride US que já avançou ou recebeu comando explícito posterior ao início do envio (inclusive wait sem motivo).
func (s *Store) finalizarProjecaoDespachoTx(ctx context.Context, tx *tx, coord *Coordenador, alvo usAlvo, d DespachoExecucao) error {
	if d.Estado != DespachoEnviado || d.SuperadoPorID != nil {
		return nil
	}
	papel := strings.ToLower(strings.TrimSpace(d.Papel))
	statusAlvo := statusUSDoPapelCentral(papel)
	paneAlvo := strings.TrimSpace(derefStr(d.PaneID))

	// Resolve modelo e esforço persistidos do despacho (despacho_controle prevalece; fallback para despacho_execucao).
	// Esforço vazio permanece vazio/nil para que aplicarStatusUSTx substitua o par completo sem herdar esforço antigo!
	var modStr, esfStr string
	if d.DespachoControleID != nil && *d.DespachoControleID > 0 {
		var mObs, mEsp, eObs, eEsp sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT modelo_observado, esperado_modelo, esforco_observado, esperado_esforco
			FROM despacho_controle WHERE id = ?`, *d.DespachoControleID).
			Scan(&mObs, &mEsp, &eObs, &eEsp); err == nil {
			modStr = strings.TrimSpace(mObs.String)
			if modStr == "" {
				modStr = strings.TrimSpace(mEsp.String)
			}
			esfStr = strings.TrimSpace(eObs.String)
			if esfStr == "" {
				esfStr = strings.TrimSpace(eEsp.String)
			}
		}
	} else if d.ReservaID != nil && *d.ReservaID > 0 {
		var mObs, mEsp, eObs, eEsp sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT modelo_observado, esperado_modelo, esforco_observado, esperado_esforco
			FROM despacho_controle WHERE reserva_id = ?`, *d.ReservaID).
			Scan(&mObs, &mEsp, &eObs, &eEsp); err == nil {
			modStr = strings.TrimSpace(mObs.String)
			if modStr == "" {
				modStr = strings.TrimSpace(mEsp.String)
			}
			esfStr = strings.TrimSpace(eObs.String)
			if esfStr == "" {
				esfStr = strings.TrimSpace(eEsp.String)
			}
		}
	}
	if modStr == "" {
		modStr = strings.TrimSpace(derefStr(d.ModeloObservado))
	}
	if modStr == "" {
		modStr = strings.TrimSpace(derefStr(d.ModeloEsperado))
	}

	// 1. Projeção de status da US somente se a reserva do despacho segue ativa na mesma geração,
	// não houve comando explícito posterior ao início do envio (via evento.id monotônico) e a US
	// não avançou nem está em espera administrativa prévia com motivo.
	if d.ReservaID != nil && *d.ReservaID > 0 && d.ReservaGeracao != nil && *d.ReservaGeracao > 0 {
		var resEstado, resVenceEm string
		var resGeracao int64
		rerr := tx.QueryRowContext(ctx, `SELECT estado, geracao, vence_em FROM reserva WHERE id = ?`, *d.ReservaID).
			Scan(&resEstado, &resGeracao, &resVenceEm)
		if rerr == nil && resEstado == ReservaAtiva && resGeracao == *d.ReservaGeracao && resVenceEm > s.agora() {
			mudouManual, merr := s.houveMudancaManualUSDepoisDeEnvioTx(ctx, tx, alvo.Projeto, alvo.Ref, d.ID)
			if merr != nil {
				return merr
			}
			if !mudouManual {
				var atual US
				if uerr := tx.QueryRowContext(ctx, `
					SELECT status, ciclo, pane_id, papel, rodada, modelo, esforco,
					       modelo_executor, esforco_executor, modelo_revisor, esforco_revisor, espera_motivo
					FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).
					Scan(&atual.Status, &atual.Ciclo, &atual.PaneID, &atual.Papel, &atual.Rodada,
						&atual.Modelo, &atual.Esforco, &atual.ModeloExecutor, &atual.EsforcoExecutor,
						&atual.ModeloRevisor, &atual.EsforcoRevisor, &atual.EsperaMotivo); uerr != nil {
					return uerr
				}
				if avancou, _ := USJaAvancouParaDespacho(atual, d.Ciclo, d.Rodada, statusAlvo, paneAlvo); !avancou {
					var panePtr, papelPtr, modPtr, esfPtr *string
					var rodPtr *int
					if paneAlvo != "" {
						p := paneAlvo
						panePtr = &p
					}
					if papel != "" {
						pp := papel
						papelPtr = &pp
					}
					if d.Rodada >= 1 {
						r := d.Rodada
						rodPtr = &r
					}
					if modStr != "" {
						m := modStr
						modPtr = &m
					}
					if esfStr != "" {
						e := esfStr
						esfPtr = &e
					}
					mud := MudancaStatus{
						Status: statusAlvo, Pane: panePtr, Papel: papelPtr, Rodada: rodPtr,
						Modelo: modPtr, Esforco: esfPtr, ReservaID: d.ReservaID, Geracao: d.ReservaGeracao,
					}
					// Compartilha integralmente as regras transacionais de AtualizarStatus (incluindo
					// substituição completa do par modelo/esforço e do papel, inclusive nulo).
					if _, errDiv, errSt := s.aplicarStatusUSTx(ctx, tx, coord, alvo, mud, false, "", nil); errSt != nil {
						return errSt
					} else if errDiv != nil {
						return errDiv
					}
				}
			}
		} else if rerr != nil && !semLinha(rerr) {
			return rerr
		}
	}

	// 2. Telemetria idempotente de despacho na mesma transação SQL (compartilha a mesma chave
	// normalizada de inicioTx/#171 para nunca duplicar o evento "despacho").
	chaveTel := chaveOperacaoDespacho(d.ChaveIdempotente)
	_, achou, err := lerTelemetriaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, "despacho", chaveTel)
	if err != nil {
		return err
	}
	if !achou {
		ciclo := d.Ciclo
		if ciclo < 1 {
			_ = tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&ciclo)
		}
		var rodPtr *int
		if d.Rodada >= 1 {
			r := d.Rodada
			rodPtr = &r
		}
		var papelPtr *string
		if papel != "" {
			pp := papel
			papelPtr = &pp
		}
		obs := "orq_despacho_executar"
		if _, err := tx.ExecContext(ctx, `INSERT INTO telemetria_evento
			(projeto, ref, onda_id, ciclo, rodada, tipo, chave, origem_em, observado_em,
			 papel, modelo, esforco, familia, sha, referencia, causa, observacao)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, rodPtr, "despacho", chaveTel, nil, s.agora(),
			papelPtr, nil, nil, nil, nil, nil, nil, &obs); err != nil {
			return err
		}
		novo, _, err := lerTelemetriaPorChave(ctx, tx, alvo.Projeto, alvo.Ref, "despacho", chaveTel)
		if err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID,
			projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.telemetria", detalhe: detalheTelemetria(novo),
		}); err != nil {
			return err
		}
	}
	return nil
}

// AbrirDecisaoReenvioDespacho abre decisão humana tipada para um envio inicial incerto
// sem gastar o orçamento de retomada da US #145.
func (s *Store) AbrirDecisaoReenvioDespacho(ctx context.Context, coord *Coordenador, ref refs.US, despachoID int64) (Pendencia, error) {
	if despachoID <= 0 {
		return Pendencia{}, uso("informe despacho_id positivo", "")
	}
	var alvo usAlvo
	var numero int
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		alvo, err = operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		var dono string
		var ciclo, rodada int
		var papel string
		err = tx.QueryRowContext(ctx, `
			SELECT coordenador, ciclo, rodada, papel
			FROM despacho_execucao
			WHERE id = ? AND projeto = ? AND ref = ? AND onda_id = ?
			  AND estado IN ('em_envio', 'entrega_incerta')`,
			despachoID, alvo.Projeto, alvo.Ref, alvo.ondaID).Scan(&dono, &ciclo, &rodada, &papel)
		if semLinha(err) {
			return conflito("despacho_nao_incerto", "despacho ausente ou sem envio incerto nesta US", "")
		}
		if err != nil {
			return err
		}
		if dono != autor(coord, alvo) {
			return conflito("coordenador_divergente", "apenas o titular pode abrir decisão de reenvio", "")
		}
		// Idempotência: se já há pendência aberta ou decisão definitiva (não adiada), reaproveita.
		var aberta bool
		var resp, ops sql.NullString
		var opcao sql.NullInt64
		errP := tx.QueryRowContext(ctx, `
			SELECT numero, aberta, resposta, resposta_opcao, opcoes
			FROM pendencia WHERE projeto = ? AND ref = ? AND despacho_reenvio_id = ?
			ORDER BY numero DESC LIMIT 1`, alvo.Projeto, alvo.Ref, despachoID).Scan(&numero, &aberta, &resp, &opcao, &ops)
		if errP == nil {
			_, acao := efeitoVetoDaEscolha(resp, opcao, ops)
			if aberta || acao != AcaoAdiar {
				return nil
			}
		} else if !semLinha(errP) {
			return errP
		}
		titulo := fmt.Sprintf("Reenviar o despacho %d (%s) de %s (ciclo %d, R%d)?", despachoID, papel, alvo.Chave(), ciclo, rodada)
		detalhe := fmt.Sprintf("A entrega inicial do despacho %d (%s) é incerta. Reenviar sem confirmação pode duplicar trabalho. Esta decisão vale apenas para esta transmissão.", despachoID, papel)
		opcoes, err := json.Marshal(opcoesReenvio())
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE us SET proxima_pendencia = proxima_pendencia + 1 WHERE projeto = ? AND ref = ? RETURNING proxima_pendencia - 1`, alvo.Projeto, alvo.Ref).Scan(&numero); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pendencia (projeto, ref, numero, tipo, texto, detalhe, opcoes, despacho_reenvio_id, aberta, aberta_em)
			VALUES (?, ?, ?, 'decisao', ?, ?, ?, ?, TRUE, ?)`,
			alvo.Projeto, alvo.Ref, numero, titulo, detalhe, string(opcoes), despachoID, s.agora()); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "pend.add",
			detalhe: map[string]any{
				"tipo":        "decisao",
				"texto":       titulo,
				"id":          refs.PendID(alvo.Ref, numero),
				"despacho_id": despachoID,
			},
		})
	})
	if err != nil {
		return Pendencia{}, err
	}
	return s.verPendencia(ctx, alvo.US, numero)
}

// ConsultarDespachoExecucao lista registros de despacho_execucao respeitando visibilidade de papel.
func (s *Store) ConsultarDespachoExecucao(ctx context.Context, coord *Coordenador, f FiltroDespachoExecucao) ([]DespachoExecucao, error) {
	var out []DespachoExecucao
	err := s.ler(ctx, func(tx *tx) error {
		conds := []string{"1=1"}
		var args []any
		if f.OndaID > 0 {
			if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
				return err
			}
			conds = append(conds, "onda_id = ?")
			args = append(args, f.OndaID)
		}
		if f.US != nil {
			alvo, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			conds = append(conds, "projeto = ? AND ref = ?")
			args = append(args, alvo.Projeto, alvo.Ref)
		}
		if f.Ciclo > 0 {
			conds = append(conds, "ciclo = ?")
			args = append(args, f.Ciclo)
		}
		if f.Rodada > 0 {
			conds = append(conds, "rodada = ?")
			args = append(args, f.Rodada)
		}
		if strings.TrimSpace(f.Papel) != "" {
			conds = append(conds, "papel = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Papel)))
		}
		if strings.TrimSpace(f.Estado) != "" {
			conds = append(conds, "estado = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Estado)))
		}
		// Restringe por dono quando usuário autenticado sem onda/US explícita.
		if c, a := condicaoDono(ctx, "onda_id IN (SELECT id FROM onda WHERE "+strings.TrimPrefix(func() string {
			s2, _ := condicaoDono(ctx, "")
			return s2
		}(), " AND ")+")"); c != "" && len(a) > 0 && f.OndaID == 0 && f.US == nil {
			// Fallback seguro: exige filtro de onda ou US quando há usuário restrito.
			return uso("informe --onda ou US para consultar execuções de despacho", "")
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+colsDespachoExecucao+` FROM despacho_execucao WHERE `+strings.Join(conds, " AND ")+` ORDER BY id ASC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := lerDespachoExecucaoRow(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// PlanejarTransicao avalia somente leitura se a transição de entrega/revisão é elegível.
func (s *Store) PlanejarTransicao(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoPlanoTransicao) (PlanoTransicao, error) {
	if p.Rodada < 1 {
		return PlanoTransicao{}, uso("rodada precisa ser 1 ou mais", "")
	}
	origem := strings.ToLower(strings.TrimSpace(p.OrigemEtapa))
	if origem != "implementacao" && origem != "revisao" {
		return PlanoTransicao{}, uso(fmt.Sprintf("origem_etapa %q inválida", p.OrigemEtapa), "use implementacao ou revisao")
	}
	prURL := strings.TrimSpace(p.PRURL)
	if canon, cerr := canonicalizarURLPR(prURL); cerr == nil {
		prURL = canon
	}
	sha := strings.ToLower(strings.TrimSpace(p.SHA))
	if prURL == "" || !ehSHAIntegral(sha) {
		return PlanoTransicao{}, uso("pr_url e sha integral (40 hex) são obrigatórios", "")
	}
	if p.VersaoEntrega < 1 {
		p.VersaoEntrega = 1
	}
	var out PlanoTransicao
	err := s.ler(ctx, func(tx *tx) error {
		alvo, err := resolverUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var ondaAut string
		var encerradaEm sql.NullString
		var maqOnda sql.NullInt64
		var cicloUS int
		if err := tx.QueryRowContext(ctx, `
			SELECT o.autorizacao_ate, o.encerrada_em, o.maquina_id, u.ciclo
			FROM onda o JOIN us u ON u.onda_id = o.id
			WHERE u.projeto = ? AND u.ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&ondaAut, &encerradaEm, &maqOnda, &cicloUS); err != nil {
			return err
		}
		ciclo := cicloUS
		if p.Ciclo != nil && *p.Ciclo >= 1 {
			ciclo = *p.Ciclo
		}
		chave := ChaveTransicaoExecucao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, origem, prURL, sha, p.VersaoEntrega)
		hash := hashConteudoTransicao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, origem, prURL, sha, p.VersaoEntrega, p.Veredito, p.RelatorioHash)

		podeOperar := operarOnda(ctx, tx, alvo.ondaID) == nil
		var shaAprov string
		prAprovMesmo := false
		if errAp := tx.QueryRowContext(ctx, `
			SELECT sha FROM revisao_pr_aprovacao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
			alvo.Projeto, alvo.Ref, ciclo, prURL).Scan(&shaAprov); errAp == nil && strings.EqualFold(strings.TrimSpace(shaAprov), sha) {
			prAprovMesmo = true
		}

		out = PlanoTransicao{
			SomenteLeitura:   true,
			Elegivel:         true,
			PodeOperar:       podeOperar,
			OndaID:           alvo.ondaID,
			US:               alvo.Chave(),
			Ciclo:            ciclo,
			Rodada:           p.Rodada,
			OrigemEtapa:      origem,
			PRURL:            prURL,
			SHA:              sha,
			VersaoEntrega:    p.VersaoEntrega,
			ChaveIdempotente: chave,
			ConteudoHash:     hash,
			AutorizacaoOnda:  ondaAut,
			PRAprovadaMesmo:  prAprovMesmo,
		}
		addBloq := func(cod, causa, rec string) {
			out.Elegivel = false
			out.Bloqueios = append(out.Bloqueios, BloqueioFluxo{Codigo: cod, Causa: causa, Recovery: rec})
		}
		if !podeOperar {
			addBloq("sem_permissao_operar", "usuário atual não pode operar esta onda", "")
		}
		if encerradaEm.Valid && encerradaEm.String != "" {
			addBloq("onda_encerrada", fmt.Sprintf("onda %d encerrada", alvo.ondaID), "")
		}
		if maqCtx, errM := maquinaLida(ctx, tx); errM == nil && maqOnda.Valid && maqOnda.Int64 > 0 && maqCtx != 0 && maqOnda.Int64 != maqCtx {
			addBloq("maquina_divergente", fmt.Sprintf("onda %d pertence à máquina %d", alvo.ondaID, maqOnda.Int64), "")
		}
		if origem == "implementacao" && !prAprovMesmo && s.ultima >= 36 {
			m, e := matrizTx(ctx, tx, alvo, AlvoVariantes{ciclo, p.Rodada, prURL, sha, p.VersaoEntrega})
			if e != nil {
				return e
			}
			if b := m.Bloqueio(); b != nil {
				addBloq(b.Codigo, "entrega permitida, sucessor bloqueado: "+b.Causa, b.Recovery)
			}
		}
		if prAprovMesmo && origem == "implementacao" {
			addBloq("pr_ja_aprovada_mesmo_sha", fmt.Sprintf("PR %s já aprovada no SHA %s", prURL, sha), "")
		}
		if s.ultima >= 31 {
			ex, errEx := lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE chave_idempotente = ?`, chave))
			if errEx == nil {
				out.Existente = &ex
				if ex.ConteudoHash != hash {
					addBloq(CodigoChaveIdempotenteDiv, "transição já registrada com veredito ou relatório divergente", "")
				}
			} else if !semLinha(errEx) {
				return errEx
			}
		}
		return nil
	})
	return out, err
}

// IniciarTransicao registra atomicamente uma transição (e, quando origem=revisao com RegistrarRevisao,
// grava a revisão via registrarRevisaoTx ENQUANTO a reserva produtora ainda está vigente).
func (s *Store) IniciarTransicao(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoIniciarTransicao) (ResultadoTransicao, error) {
	if p.Rodada < 1 {
		return ResultadoTransicao{}, uso("rodada precisa ser 1 ou mais", "")
	}
	origem := strings.ToLower(strings.TrimSpace(p.OrigemEtapa))
	if origem != "implementacao" && origem != "revisao" {
		return ResultadoTransicao{}, uso(fmt.Sprintf("origem_etapa %q inválida", p.OrigemEtapa), "use implementacao ou revisao")
	}
	prURL := strings.TrimSpace(p.PRURL)
	if canon, cerr := canonicalizarURLPR(prURL); cerr == nil {
		prURL = canon
	}
	sha := strings.ToLower(strings.TrimSpace(p.SHA))
	if prURL == "" || !ehSHAIntegral(sha) {
		return ResultadoTransicao{}, uso("pr_url e sha integral (40 hex) são obrigatórios", "")
	}
	titular := strings.TrimSpace(p.TitularExecucao)
	if titular == "" {
		return ResultadoTransicao{}, uso("titular_execucao é obrigatório", "")
	}
	if p.VersaoEntrega < 1 {
		p.VersaoEntrega = 1
	}
	papelProd := strings.TrimSpace(p.PapelProdutor)
	if papelProd == "" {
		papelProd = origem
	}
	if p.RegistrarRevisao != nil {
		if err := validarNovaRevisao(p.RegistrarRevisao); err != nil {
			return ResultadoTransicao{}, err
		}
	}

	var out ResultadoTransicao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		maqID, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID)
		if err != nil {
			return err
		}
		var encerradaEm sql.NullString
		var cicloUS int
		var modRev, esfRev sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT o.encerrada_em, u.ciclo, u.modelo_revisor, u.esforco_revisor
			FROM onda o JOIN us u ON u.onda_id = o.id
			WHERE u.projeto = ? AND u.ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&encerradaEm, &cicloUS, &modRev, &esfRev); err != nil {
			return err
		}
		if encerradaEm.Valid && encerradaEm.String != "" {
			return conflito("onda_encerrada", fmt.Sprintf("onda %d encerrada", alvo.ondaID), "")
		}
		ciclo := cicloUS
		if p.Ciclo != nil && *p.Ciclo >= 1 {
			if *p.Ciclo != cicloUS {
				return conflito("ciclo_divergente", fmt.Sprintf("ciclo %d diverge do ciclo atual %d de %s", *p.Ciclo, cicloUS, alvo.Chave()), "")
			}
			ciclo = *p.Ciclo
		}
		// B2/B5: valida reserva e geração produtora ANTES de gravar qualquer transição!
		if p.ReservaProdutoraID != nil && *p.ReservaProdutoraID > 0 {
			rProd, rerr := reservaPorID(ctx, tx, *p.ReservaProdutoraID)
			if rerr != nil {
				return rerr
			}
			if rProd.Projeto != alvo.Projeto || rProd.Ref != alvo.Ref || rProd.OndaID != alvo.ondaID {
				return conflito("reserva_vinculo_divergente", "reserva produtora não pertence à US/onda alvo", "")
			}
			if p.ReservaProdutoraGeracao != nil && *p.ReservaProdutoraGeracao > 0 && rProd.Geracao != *p.ReservaProdutoraGeracao {
				return conflito(CodigoReservaFencing,
					fmt.Sprintf("geração informada %d diverge da geração %d da reserva produtora %d", *p.ReservaProdutoraGeracao, rProd.Geracao, rProd.ID), "")
			}
		}
		// B5 (R5): a identidade declarada do produtor é conferida contra o vínculo comprovado da tentativa
		// (despacho_controle da reserva produtora) ANTES de qualquer escrita e em todos os caminhos:
		// primeira PR, segunda PR da rodada e replay pela chave idempotente. O hash da transição não
		// cobre o modelo; sem esta conferência o replay aceitaria um produtor divergente.
		if p.RegistrarRevisao != nil && p.ReservaProdutoraID != nil && *p.ReservaProdutoraID > 0 && s.ultima >= 24 {
			dcProd, errDC := lerControleDespachoTx(ctx, tx, *p.ReservaProdutoraID)
			if errDC != nil && !semLinha(errDC) {
				return errDC
			}
			if errDC == nil && dcProd.Conferido && !dcProd.Divergencia {
				if _, _, _, errID := validarIdentidadeEfetivaControle(dcProd, p.RegistrarRevisao.Modelo, p.RegistrarRevisao.Esforco, p.RegistrarRevisao.Familia,
					fmt.Sprintf("na revisão (%s) da tentativa vinculada à reserva %d", p.RegistrarRevisao.Resultado, dcProd.ReservaID), false); errID != nil {
					return errID
				}
			}
		}
		// B6 (R5): se o acompanhamento já registrou resultado vigente para esta tentativa
		// (reserva/geração, versão, rodada, PR e SHA), a transição só pode aplicar exatamente
		// esse relatório (mesmo hash, veredito e contagens); substituição do arquivo depois da
		// observação não pode creditar um parecer diferente.
		if s.ultima >= 32 && origem == "revisao" && p.RegistrarRevisao != nil {
			resVig := p.RegistrarRevisao.ReservaID
			if resVig == nil || *resVig <= 0 {
				resVig = p.ReservaProdutoraID
			}
			gerVig := p.RegistrarRevisao.Geracao
			if gerVig == nil || *gerVig <= 0 {
				gerVig = p.ReservaProdutoraGeracao
			}
			if errRV := validarRelatorioVigenteTentativaTx(ctx, tx, alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, p.VersaoEntrega,
				prURL, sha, p.RelatorioHash, p.RegistrarRevisao.Resultado, resVig, gerVig, p.RegistrarRevisao.Achados); errRV != nil {
				return errRV
			}
		}
		chave := strings.TrimSpace(p.ChaveIdempotente)
		if chave == "" {
			chave = ChaveTransicaoExecucao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, origem, prURL, sha, p.VersaoEntrega)
		}
		hash := hashConteudoTransicao(alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, origem, prURL, sha, p.VersaoEntrega, p.Veredito, p.RelatorioHash)

		// 1. Idempotência pela chave estável.
		existente, errEx := lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE chave_idempotente = ?`, chave))
		if errEx == nil {
			if existente.ConteudoHash != hash {
				return conflito(CodigoChaveIdempotenteDiv,
					fmt.Sprintf("transição %q já registrada com conteúdo divergente", chave), "")
			}
			out = ResultadoTransicao{Transicao: existente, Reaproveitada: true}
			return nil
		}
		if !semLinha(errEx) {
			return errEx
		}
		// B5 (R5): uma PR só tem um SHA elegível por versão de entrega. Novo head na mesma versão é
		// recusado antes de gravar revisão, transição ou liberar a reserva; exige nova versão da entrega.
		if origem == "revisao" {
			var shaAnterior string
			errSHA := tx.QueryRowContext(ctx, `
				SELECT sha FROM transicao_execucao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND origem_etapa = 'revisao'
				  AND pr_url = ? AND versao_entrega = ? AND sha <> ?
				ORDER BY id ASC LIMIT 1`, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, prURL, p.VersaoEntrega, sha).Scan(&shaAnterior)
			if errSHA == nil {
				return conflito("sha_divergente_mesma_versao",
					fmt.Sprintf("PR %s já tem parecer na versão %d da rodada %d para o SHA %s; o SHA %s exige nova versão da entrega", prURL, p.VersaoEntrega, p.Rodada, shaAnterior, sha),
					"registre a nova entrega com versão maior antes do parecer do novo SHA")
			}
			if !semLinha(errSHA) {
				return errSHA
			}
		}

		// 2. Se for origem=revisao com RegistrarRevisao, persiste revisão atomicamente ENQUANTO a reserva está vigente!
		// S3: quando já existe decisão registrada para OUTRA PR na mesma (US, ciclo, rodada),
		// preserva a decisão por PR em transicao_execucao sem sobrescrever nem exigir --corrigir-historico.
		var revID *int64
		var revRes *ResultadoRegistroRevisao
		if p.RegistrarRevisao != nil {
			outraPRNaRodada := false
			var prExistente string
			if errPR := tx.QueryRowContext(ctx, `
				SELECT pr_url FROM transicao_execucao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND origem_etapa = 'revisao' AND pr_url <> ?
				LIMIT 1`, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, prURL).Scan(&prExistente); errPR == nil && prExistente != "" {
				outraPRNaRodada = true
			}
			if outraPRNaRodada {
				// B5: aplica a MESMA validação de produtor (reserva ativa, geração, pane e despacho_controle conferido)
				// também para a 2ª PR da rodada, recusando modelo/família/esforço divergentes antes de persistir ou aprovar!
				if p.ReservaProdutoraID == nil || *p.ReservaProdutoraID <= 0 {
					return erroContrato("tentativa_obrigatoria",
						fmt.Sprintf("entrega da rodada %d (%s) exige reserva produtora vinculada", p.Rodada, p.RegistrarRevisao.Resultado),
						"informe --reserva e --geracao da tentativa vigente")
				}
				rProd, rerr := reservaPorID(ctx, tx, *p.ReservaProdutoraID)
				if rerr != nil {
					return rerr
				}
				if rProd.Estado != ReservaAtiva {
					return conflito("tentativa_encerrada", fmt.Sprintf("reserva de revisão %d já está %s", rProd.ID, rProd.Estado), "")
				}
				if rProd.VenceEm <= s.agora() {
					return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva de revisão %d venceu em %s", rProd.ID, rProd.VenceEm), "")
				}
				if err := s.verificarTentativaAtivaNaoDivergente(ctx, tx, alvo.Projeto, alvo.Ref, p.RegistrarRevisao.ReservaID, p.RegistrarRevisao.Geracao, p.RegistrarRevisao.Pane); err != nil {
					return err
				}
				if s.ultima >= 24 {
					dc, errDC := lerControleDespachoTx(ctx, tx, rProd.ID)
					if errDC != nil && !semLinha(errDC) {
						return errDC
					}
					if errDC == nil {
						if dc.Ciclo != ciclo || dc.Rodada != p.Rodada || dc.OndaID != alvo.ondaID {
							return erroContrato("tentativa_encerrada",
								fmt.Sprintf("entrega da rodada %d (ciclo %d) diverge do controle da reserva %d (rodada %d, ciclo %d)", p.Rodada, ciclo, rProd.ID, dc.Rodada, dc.Ciclo), "")
						}
						if p.RegistrarRevisao.Pane != nil && strings.TrimSpace(*p.RegistrarRevisao.Pane) != "" && dc.PaneObservado != nil && strings.TrimSpace(*dc.PaneObservado) != "" &&
							strings.TrimSpace(*p.RegistrarRevisao.Pane) != strings.TrimSpace(*dc.PaneObservado) {
							return erroContrato("tentativa_encerrada",
								fmt.Sprintf("entrega do pane %q diverge do pane conferido %q na reserva %d", strings.TrimSpace(*p.RegistrarRevisao.Pane), strings.TrimSpace(*dc.PaneObservado), rProd.ID), "")
						}
						confirmada, comPane := evidenciaDaTentativa(dc, rProd.Geracao)
						if p.RegistrarRevisao.Resultado == "aprovada" {
							if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
								return err
							}
							if dc.Divergencia || !dc.Conferido || dc.Geracao != rProd.Geracao {
								return erroContrato("divergencia_modelo", fmt.Sprintf("reserva ativa de revisão %d sem conferência positiva válida", rProd.ID), "confira a identidade real antes de aprovar")
							}
							if !comPane {
								return erroContrato("conferencia_pendente", fmt.Sprintf("aprovação na reserva %d exige pane de execução comprovado na reserva e na conferência", rProd.ID), "")
							}
						}
						if confirmada || p.RegistrarRevisao.Resultado == "aprovada" {
							if _, _, _, errID := validarIdentidadeEfetivaControle(dc, p.RegistrarRevisao.Modelo, p.RegistrarRevisao.Esforco, p.RegistrarRevisao.Familia, fmt.Sprintf("na revisão (%s)", p.RegistrarRevisao.Resultado), comPane); errID != nil {
								return errID
							}
						}
					}
				}
			} else {
				rr, err := s.registrarRevisaoTx(ctx, tx, coord, alvo, ciclo, nullStrPtr(modRev), nullStrPtr(esfRev), *p.RegistrarRevisao)
				if err != nil {
					return err
				}
				id := rr.Revisao.ID
				revID = &id
				revRes = &rr
			}
		}

		// 3. Registra entrega_rodada (idempotente) quando origem=implementacao.
		dono := autor(coord, alvo)
		agora := s.agora()
		dispEm := strings.TrimSpace(p.RelatorioDisponivelEm)
		if dispEm == "" {
			dispEm = agora
		}
		if origem == "implementacao" {
			if _, err = tx.ExecContext(ctx, `
				INSERT INTO entrega_rodada (projeto, ref, onda_id, ciclo, rodada, pr_url, sha, versao, coordenador, registrada_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, sha, versao) DO NOTHING`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, p.Rodada, prURL, sha, p.VersaoEntrega, dono, dispEm); err != nil {
				return err
			}
		}

		var novoID int64
		err = tx.QueryRowContext(ctx, `
			INSERT INTO transicao_execucao (
				chave_idempotente, conteudo_hash, onda_id, projeto, ref, ciclo, rodada,
				origem_etapa, destino_etapa, pr_url, sha, versao_entrega, papel_produtor,
				reserva_produtora_id, reserva_produtora_geracao, veredito, achados_json,
				relatorio_caminho, relatorio_hash, relatorio_disponivel_em, revisao_id,
				coordenador, maquina_id, titular_execucao, estado, criado_em, atualizado_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			RETURNING id`,
			chave, hash, alvo.ondaID, alvo.Projeto, alvo.Ref, ciclo, p.Rodada,
			origem, strings.TrimSpace(p.DestinoEtapa), prURL, sha, p.VersaoEntrega, papelProd,
			p.ReservaProdutoraID, p.ReservaProdutoraGeracao, strings.ToLower(strings.TrimSpace(p.Veredito)), nullSeVazio(achadosComProcedencia(p.AchadosJSON, p.RegistrarRevisao)),
			nullSeVazio(p.RelatorioCaminho), nullSeVazio(p.RelatorioHash), nullSeVazio(strings.TrimSpace(p.RelatorioDisponivelEm)), revID,
			dono, maqID, titular, TransicaoEmAndamento, agora, agora,
		).Scan(&novoID)
		if err != nil {
			return err
		}
		// S3: consolida revisao_rodada de forma independente da ordem (AB == BA) a partir de todas as PRs da rodada!
		if origem == "revisao" && p.RegistrarRevisao != nil {
			if err := s.consolidarRevisaoRodadaMultiPR(ctx, tx, alvo, ciclo, p.Rodada, agora); err != nil {
				return err
			}
		}
		// S4: fotografa as versões respondidas de lotes de pendência abertos nesta (US, ciclo, PR, rodada)
		// para que o sucessor vinculado consuma exclusivamente as versões aplicadas (sinalizando edição posterior).
		if origem == "revisao" {
			if itensTr, errIt := capturarItensAutorizadosLote(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, &prURL, p.Rodada); errIt == nil && itensTr != nil {
				_, _ = tx.ExecContext(ctx, `
					INSERT INTO despacho_efeito_lock (chave, titular, estado, resultado_json, vence_em, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?)
					ON CONFLICT (chave) DO NOTHING`,
					fmt.Sprintf("itens-lote:tr:%d", novoID), titular, EfeitoConcluido, *itensTr, agora, agora)
			}
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: dono,
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        "transicao.iniciada",
			detalhe: map[string]any{
				"id":       novoID,
				"ciclo":    ciclo,
				"rodada":   p.Rodada,
				"origem":   origem,
				"veredito": strings.ToLower(strings.TrimSpace(p.Veredito)),
				"sha":      sha,
			},
		}); err != nil {
			return err
		}
		tr, err := lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE id = ?`, novoID))
		if err != nil {
			return err
		}
		if tr.RelatorioHash != nil && *tr.RelatorioHash != "" {
			m := marco{tr.Ciclo, tr.Rodada, tr.OrigemEtapa, refTr(tr)}
			if err := s.marcoTx(ctx, tx, alvo, m, tipoEntrega(m.papel), "", &tr.SHA); err != nil {
				return err
			}
		}
		// A decisão já é durável antes de tentar reservar o sucessor.
		if tr.OrigemEtapa == "revisao" && tr.Veredito == "devolvida" {
			if err := s.liberarFilaTx(ctx, tx, alvo, tr.Ciclo, tr.Rodada+1, "implementacao", tr.CriadoEm); err != nil {
				return err
			}
		}
		if tr.OrigemEtapa == "implementacao" {
			if err := s.liberarRevisaoCITx(ctx, tx, alvo, tr.Ciclo, tr.PRURL, tr.SHA, tr.ID); err != nil {
				return err
			}
		}
		out = ResultadoTransicao{Transicao: tr, Reaproveitada: false, Revisao: revRes}
		return nil
	})
	return out, err
}

// AtualizarTransicao persiste o desfecho e os marcos de progresso de uma transição.
func (s *Store) AtualizarTransicao(ctx context.Context, coord *Coordenador, ref refs.US, a AtualizacaoTransicao) (TransicaoExecucao, error) {
	if a.ID <= 0 || strings.TrimSpace(a.TitularExecucao) == "" {
		return TransicaoExecucao{}, uso("id e titular_execucao são obrigatórios", "")
	}
	var out TransicaoExecucao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, alvo.ondaID); err != nil {
			return err
		}
		tr, err := lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE id = ? AND projeto = ? AND ref = ?`, a.ID, alvo.Projeto, alvo.Ref))
		if err != nil {
			if semLinha(err) {
				return naoEncontrado("transição não encontrada", "")
			}
			return err
		}
		novoEstado := tr.Estado
		if strings.TrimSpace(a.Estado) != "" {
			novoEstado = strings.TrimSpace(a.Estado)
		}
		agora := s.agora()
		var concEm any
		if novoEstado == TransicaoImpedida {
			replay, err := s.esperaTransicaoTx(ctx, tx, alvo, tr, a)
			if err != nil {
				return err
			}
			if replay {
				out = tr
				return nil
			}
		}
		if novoEstado == TransicaoConcluida || novoEstado == TransicaoAguardandoMergeHumano {
			concEm = agora
		}
		resLib := tr.ReservaLiberada
		if a.ReservaLiberada != nil {
			resLib = *a.ReservaLiberada
		}
		apProj := tr.AprovacaoProjetada
		if a.AprovacaoProjetada != nil {
			apProj = *a.AprovacaoProjetada
		}
		drRem := tr.DraftRemovido
		if a.DraftRemovido != nil {
			drRem = *a.DraftRemovido
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE transicao_execucao SET
				destino_etapa = COALESCE(?, destino_etapa),
				estado = ?,
				despacho_sucessor_id = COALESCE(?, despacho_sucessor_id),
				reserva_liberada = ?,
				aprovacao_projetada = ?,
				draft_removido = ?,
				motivo = COALESCE(?, motivo),
				atualizado_em = ?,
				concluida_em = COALESCE(?, concluida_em)
			WHERE id = ?`,
			a.DestinoEtapa, novoEstado, a.DespachoSucessorID,
			resLib, apProj, drRem, a.Motivo, agora, concEm, tr.ID); err != nil {
			return err
		}
		tipoEv := "transicao.concluida"
		if novoEstado == TransicaoImpedida || novoEstado == TransicaoAguardandoCI || novoEstado == TransicaoAguardandoDecisao || novoEstado == TransicaoAguardandoSucessor {
			tipoEv = "transicao.bloqueada"
		}
		det := map[string]any{
			"id":     tr.ID,
			"estado": novoEstado,
		}
		if a.Motivo != nil && strings.TrimSpace(*a.Motivo) != "" {
			det["motivo"] = strings.TrimSpace(*a.Motivo)
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo),
			ondaID:      alvo.ondaID,
			projeto:     alvo.Projeto,
			ref:         alvo.Ref,
			tipo:        tipoEv,
			detalhe:     det,
		}); err != nil {
			return err
		}
		out, err = lerTransicaoExecucaoRow(tx.QueryRowContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE id = ?`, tr.ID))
		return err
	})
	return out, err
}

// ConsultarTransicaoExecucao lista transições registradas respeitando visibilidade de papel.
func (s *Store) ConsultarTransicaoExecucao(ctx context.Context, coord *Coordenador, f FiltroTransicaoExecucao) ([]TransicaoExecucao, error) {
	var out []TransicaoExecucao
	err := s.ler(ctx, func(tx *tx) error {
		conds := []string{"1=1"}
		var args []any
		if f.OndaID > 0 {
			if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
				return err
			}
			conds = append(conds, "onda_id = ?")
			args = append(args, f.OndaID)
		}
		if f.US != nil {
			alvo, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			conds = append(conds, "projeto = ? AND ref = ?")
			args = append(args, alvo.Projeto, alvo.Ref)
		}
		if f.OndaID == 0 && f.US == nil {
			if _, ok := UsuarioDoContexto(ctx); ok {
				return uso("informe --onda ou US para consultar transições", "")
			}
		}
		if f.Ciclo > 0 {
			conds = append(conds, "ciclo = ?")
			args = append(args, f.Ciclo)
		}
		if f.Rodada > 0 {
			conds = append(conds, "rodada = ?")
			args = append(args, f.Rodada)
		}
		if strings.TrimSpace(f.OrigemEtapa) != "" {
			conds = append(conds, "origem_etapa = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.OrigemEtapa)))
		}
		filtroPR := ""
		if strings.TrimSpace(f.PRURL) != "" {
			id, e := normalizarPRURL(f.PRURL)
			if e != nil {
				return e
			}
			filtroPR = id
		}
		if strings.TrimSpace(f.Estado) != "" {
			conds = append(conds, "estado = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Estado)))
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+colsTransicaoExecucao+` FROM transicao_execucao WHERE `+strings.Join(conds, " AND ")+` ORDER BY id ASC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := lerTransicaoExecucaoRow(rows)
			if err != nil {
				return err
			}
			if filtroPR != "" {
				id, _ := refs.IdentidadePR(t.PRURL)
				if id != filtroPR {
					continue
				}
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// verificarReservaSemEnvioPendente protege RPCs antigos (LiberarReserva) contra liberar uma reserva
// cujo despacho está em envio ou com entrega incerta (schema >= 31).
func (s *Store) verificarReservaSemEnvioPendente(ctx context.Context, tx *tx, reservaID int64) error {
	if s.ultima < 31 || reservaID <= 0 {
		return nil
	}
	var dispID int64
	var est string
	err := tx.QueryRowContext(ctx, `
		SELECT id, estado FROM despacho_execucao
		WHERE reserva_id = ? AND estado IN ('em_envio', 'entrega_incerta')
		LIMIT 1`, reservaID).Scan(&dispID, &est)
	if err == nil {
		return conflito("envio_pendente_reconciliacao",
			fmt.Sprintf("não é possível liberar a reserva %d: despacho %d está em %s", reservaID, dispID, est),
			"reconcilie o envio do despacho antes de liberar a reserva")
	}
	if semLinha(err) {
		return nil
	}
	return err
}

// verificarSemDespachoIncerto protege a rota de retomada (#145) contra reenvio paralelo
// enquanto houver despacho inicial em envio ou com entrega incerta (schema >= 31).
func (s *Store) verificarSemDespachoIncerto(ctx context.Context, tx *tx, projeto string, ref, ciclo, rodada int) error {
	if s.ultima < 31 {
		return nil
	}
	var dispID int64
	var est string
	err := tx.QueryRowContext(ctx, `
		SELECT id, estado FROM despacho_execucao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
		  AND estado IN ('em_envio', 'entrega_incerta')
		LIMIT 1`, projeto, ref, ciclo, rodada).Scan(&dispID, &est)
	if err == nil {
		return conflito("envio_despacho_incerto",
			fmt.Sprintf("há despacho %d em %s para %s/%d c%d r%d; reconcilie ou abra decisão vinculada ao despacho", dispID, est, projeto, ref, ciclo, rodada),
			"não envie retomada paralela antes de reconciliar o despacho inicial")
	}
	if semLinha(err) {
		return nil
	}
	return err
}

func ehSHAIntegral(sha string) bool {
	if len(sha) != 40 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func canonicalizarURLPR(raw string) (string, error) {
	mr, err := refs.IdentidadePR(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw), err
	}
	return mr, nil
}

// validarAutoridadeEfeito exige autoridade operacional (operarOnda/operarUS + máquina + reserva vigente)
// em TODOS os caminhos de ReivindicarEfeitoDespacho e ConcluirEfeitoDespacho (B2).
func (s *Store) validarAutoridadeEfeito(ctx context.Context, tx *tx, coord *Coordenador, p PedidoEfeitoDespacho) error {
	if p.DespachoID != nil && *p.DespachoID > 0 {
		var ondaID int64
		var resID sql.NullInt64
		var titularExec string
		if err := tx.QueryRowContext(ctx, `SELECT onda_id, reserva_id, titular_execucao FROM despacho_execucao WHERE id = ?`, *p.DespachoID).Scan(&ondaID, &resID, &titularExec); err != nil {
			if semLinha(err) {
				return naoEncontrado("despacho não encontrado", "")
			}
			return err
		}
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		if _, err := validarMaquinaDaOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		if titularExec != "" && strings.TrimSpace(p.Titular) != titularExec {
			return conflito("titular_divergente",
				fmt.Sprintf("efeito vinculado ao despacho %d pertence ao titular %q, não a %q", *p.DespachoID, titularExec, strings.TrimSpace(p.Titular)),
				"somente o titular da execução pode operar efeitos vinculados a ela")
		}
		if !p.Liberar && resID.Valid && resID.Int64 > 0 {
			r, err := reservaPorID(ctx, tx, resID.Int64)
			if err != nil {
				return err
			}
			if r.Estado != ReservaAtiva {
				return conflito(CodigoReservaEncerrada, fmt.Sprintf("reserva %d está %s", r.ID, r.Estado), "")
			}
			if r.VenceEm <= s.agora() {
				return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s", r.ID, r.VenceEm), "")
			}
		}
		return nil
	}
	if p.US != nil {
		alvo, err := operarUS(ctx, tx, *p.US, coord)
		if err != nil {
			return err
		}
		_, err = validarMaquinaDaOnda(ctx, tx, alvo.ondaID)
		return err
	}
	if p.OndaID > 0 {
		if err := operarOnda(ctx, tx, p.OndaID); err != nil {
			return err
		}
		_, err := validarMaquinaDaOnda(ctx, tx, p.OndaID)
		return err
	}
	// Deriva alvo da chave estruturada quando possível (recursos:<proj>/<ref>, aba:<maq>:<ws>:<onda>).
	ch := strings.TrimSpace(p.Chave)
	if rest, ok := strings.CutPrefix(ch, "recursos:"); ok {
		if u, err := refs.ParseUS(rest); err == nil {
			alvo, err := operarUS(ctx, tx, u, coord)
			if err != nil {
				return err
			}
			_, err = validarMaquinaDaOnda(ctx, tx, alvo.ondaID)
			return err
		}
	}
	if rest, ok := strings.CutPrefix(ch, "recursos-lock:"); ok {
		if u, err := refs.ParseUS(rest); err == nil {
			alvo, err := operarUS(ctx, tx, u, coord)
			if err != nil {
				return err
			}
			_, err = validarMaquinaDaOnda(ctx, tx, alvo.ondaID)
			return err
		}
	}
	if strings.HasPrefix(ch, "aba:") || strings.HasPrefix(ch, "aba-lock:") {
		partes := strings.Split(ch, ":")
		if len(partes) >= 4 {
			if oid, err := strconv.ParseInt(partes[len(partes)-1], 10, 64); err == nil && oid > 0 {
				if err := operarOnda(ctx, tx, oid); err != nil {
					return err
				}
				_, err = validarMaquinaDaOnda(ctx, tx, oid)
				return err
			}
		}
	}
	return conflito("autoridade_efeito_ausente",
		fmt.Sprintf("efeito %q exige despacho_id, onda_id ou US autorizada para validação de operação", ch),
		"informe despacho_id, onda_id ou US na reivindicação do efeito")
}

// achadosComProcedencia acrescenta ao achados_json da transição de revisão a causa de retorno
// declarada para aquela PR (S3), para que o resumo multi-PR derive a procedência do conjunto validado
// sem depender da linha que a primeira PR gravou em revisao_rodada.
func achadosComProcedencia(achJSON string, rev *NovaRevisao) string {
	if rev == nil || rev.CausaRetorno == nil || strings.TrimSpace(*rev.CausaRetorno) == "" {
		return achJSON
	}
	m := map[string]any{}
	if strings.TrimSpace(achJSON) != "" {
		if err := json.Unmarshal([]byte(achJSON), &m); err != nil {
			return achJSON
		}
	}
	m["causa_retorno"] = strings.TrimSpace(*rev.CausaRetorno)
	b, err := json.Marshal(m)
	if err != nil {
		return achJSON
	}
	return string(b)
}

// consolidarRevisaoRodadaMultiPR reduz de forma independente da ordem (AB == BA) os resultados e achados
// de todas as PRs distintas registradas em transicao_execucao para a mesma (US, ciclo, rodada), atualizando
// o resumo em revisao_rodada sem duplicar contagens nem aprovar rodada com bloqueante (S3). A procedência
// (SHA e causa) vem da PR decisiva do conjunto — maior severidade de veredito, depois mais bloqueantes e
// sérios, depois a menor URL —, nunca da primeira linha gravada; o detalhe de cada PR segue em
// transicao_execucao.
func (s *Store) consolidarRevisaoRodadaMultiPR(ctx context.Context, tx *tx, alvo usAlvo, ciclo, rodada int, agora string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, pr_url, sha, versao_entrega, veredito, achados_json
		FROM transicao_execucao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND origem_etapa = 'revisao'
		ORDER BY id ASC`, alvo.Projeto, alvo.Ref, ciclo, rodada)
	if err != nil {
		return err
	}
	defer rows.Close()

	type itemPR struct {
		id      int64
		pr      string
		sha     string
		versao  int
		vered   string
		achJSON string
		b, sr   int
		causa   string
	}
	porPR := map[string]itemPR{}
	for rows.Next() {
		var it itemPR
		var ach sql.NullString
		if err := rows.Scan(&it.id, &it.pr, &it.sha, &it.versao, &it.vered, &ach); err != nil {
			return err
		}
		if ach.Valid {
			it.achJSON = ach.String
		}
		if id, e := refs.IdentidadePR(it.pr); e == nil {
			it.pr = id
		}
		if prev, ok := porPR[it.pr]; !ok || it.versao > prev.versao || (it.versao == prev.versao && it.id > prev.id) {
			porPR[it.pr] = it
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(porPR) < 2 {
		return nil
	}

	prio := map[string]int{
		"aprovada":  1,
		"devolvida": 2,
		"bloqueada": 3,
		"falhou":    4,
	}
	resAgg := "aprovada"
	var totalB, totalS, totalM int
	informados := false
	itens := make([]itemPR, 0, len(porPR))
	for _, it := range porPR {
		v := strings.ToLower(strings.TrimSpace(it.vered))
		it.vered = v
		if prio[v] > prio[resAgg] {
			resAgg = v
		}
		if it.achJSON != "" {
			var parsed struct {
				Contagem     *AchadosRevisao `json:"contagem"`
				Bloqueante   *int            `json:"bloqueante"`
				Serio        *int            `json:"serio"`
				Menor        *int            `json:"menor"`
				CausaRetorno string          `json:"causa_retorno"`
			}
			if json.Unmarshal([]byte(it.achJSON), &parsed) == nil {
				it.causa = strings.TrimSpace(parsed.CausaRetorno)
				if parsed.Contagem != nil {
					informados = true
					totalB += parsed.Contagem.Bloqueante
					totalS += parsed.Contagem.Serio
					totalM += parsed.Contagem.Menor
					it.b, it.sr = parsed.Contagem.Bloqueante, parsed.Contagem.Serio
				} else if parsed.Bloqueante != nil || parsed.Serio != nil || parsed.Menor != nil {
					informados = true
					if parsed.Bloqueante != nil {
						totalB += *parsed.Bloqueante
						it.b = *parsed.Bloqueante
					}
					if parsed.Serio != nil {
						totalS += *parsed.Serio
						it.sr = *parsed.Serio
					}
					if parsed.Menor != nil {
						totalM += *parsed.Menor
					}
				}
			}
		}
		itens = append(itens, it)
	}
	if (totalB > 0 || totalS > 0) && resAgg == "aprovada" {
		resAgg = "devolvida"
	}
	sort.Slice(itens, func(i, j int) bool {
		a, b := itens[i], itens[j]
		if prio[a.vered] != prio[b.vered] {
			return prio[a.vered] > prio[b.vered]
		}
		if a.b != b.b {
			return a.b > b.b
		}
		if a.sr != b.sr {
			return a.sr > b.sr
		}
		return a.pr < b.pr
	})
	decisiva := itens[0]
	var causaAgg any
	if resAgg != "aprovada" && decisiva.causa != "" {
		causaAgg = decisiva.causa
	}
	if s.ultima >= 24 {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('orq.escritor_revisao_2e', 'on', true)`); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE revisao_rodada
		SET resultado = ?, sha = ?, causa_retorno = ?, achados_informados = ?, achados_bloqueante = ?, achados_serio = ?, achados_menor = ?, atualizada_em = ?
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`,
		resAgg, decisiva.sha, causaAgg, informados, totalB, totalS, totalM, agora,
		alvo.Projeto, alvo.Ref, ciclo, rodada)
	return err
}
