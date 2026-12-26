package central

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Enums fechados e limites de privacidade para telemetria de consumo do coordenador (US #146).
var (
	HarnessesConsumo     = []string{"claude", "codex", "agy", "canonico", "script"}
	OrigensConsumo       = []string{"coordenador", "script_interno"}
	FasesConsumo         = []string{"despacho", "execucao", "revisao", "espera", "acompanhamento", "fechamento", "nao_classificada"}
	PapeisConsumo        = []string{"coordenador", "planejamento", "implementacao", "revisao"}
	FerramentasConsumo   = []string{"shell", "read", "edit", "write", "grep", "glob", "web", "mcp", "script", "agent", "outro"}
	ResultadosConsumo    = []string{"ok", "erro_execucao", "erro_uso", "timeout", "cancelada", "desconhecido"}
	EsforcosConsumo      = []string{"low", "medium", "high", "max", "none", "outro"}
	FamiliasConsumo      = []string{"claude", "gpt", "gemini", "deepseek", "glm", "kimi", "outro"}
	EscoposTurno         = []string{"unico", "compartilhado"}
	ModosTokensConsumo   = []string{"delta", "acumulado"}
	SinaisErroUsoConsumo = []string{"nenhum", "envelope_uso", "texto_uso", "saida_teste"}
)

// ModelosConsumoPermitidos é o catálogo fechado de identificadores de modelo aceitos na telemetria
// de consumo (B2). Modelos desconhecidos ou com sufixos livres devem ser mapeados para "outro".
var ModelosConsumoPermitidos = map[string]bool{
	"claude-fable-5-2":     true,
	"claude-sonnet-4-5":    true,
	"claude-opus-4-5":      true,
	"claude-haiku-4-5":     true,
	"claude-3-7-sonnet":    true,
	"claude-3-5-sonnet":    true,
	"gpt-6.3-astra":        true,
	"gpt-6.1-sol":          true,
	"gpt-5.5":              true,
	"gpt-5":                true,
	"gpt-5-codex":          true,
	"gpt-4.1":              true,
	"gpt-4o":               true,
	"gemini-4-neon":        true,
	"gemini-4-neon-medium": true,
	"gemini-3-pro":         true,
	"gemini-2.5-pro":       true,
	"gemini-2.5-flash":     true,
	"deepseek-r1":          true,
	"deepseek-v3":          true,
	"glm-5":                true,
	"kimi-k2":              true,
	"outro":                true,
}

// SubferramentasConsumoPermitidas é o catálogo fechado de subferramentas (B2):
// nenhum basename de script ou nome livre de servidor MCP é persistido.
var SubferramentasConsumoPermitidas = map[string]bool{
	"orq": true, "herdr": true, "taiga": true, "gh": true, "glab": true,
	"git": true, "go": true, "npm": true, "node": true, "python": true,
	"docker": true, "kubectl": true, "sleep": true, "grep": true, "rg": true,
	"find": true, "cat": true, "ls": true, "sed": true, "awk": true,
	"jq": true, "curl": true, "diff": true, "mv": true, "cp": true,
	"rm": true, "mkdir": true, "bash": true, "sh": true,
	"script": true, "mcp": true, "outro": true,
}

const (
	// LimiteEventosPorLoteConsumo protege o tamanho do pedido bem abaixo de api.LimiteCorpo.
	LimiteEventosPorLoteConsumo = 2000
	LimiteTurnosPorLoteConsumo  = 2000

	// formatoInstanteFixo garante ordenação lexicográfica idêntica à cronológica (B6).
	formatoInstanteFixo = "2006-01-02T15:04:05.000000000Z"

	CodigoConflitoConsumo        = "conflito_consumo"
	CodigoVinculoUSNaoComprovado = "vinculo_us_nao_comprovado"
)

var (
	hashHex64Re    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	slugControlado = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
)

// FragmentoConsumoFerramenta representa metadados permitidos de um fragmento de saída
// identificado por hash opaco, permitindo deduplicação e soma exata entre lotes (P6/B3).
type FragmentoConsumoFerramenta struct {
	ChaveFragmento string  `json:"chave_fragmento"`
	CharsResposta  *int64  `json:"chars_resposta,omitempty"`
	FimEm          *string `json:"fim_em,omitempty"`
	DuracaoMS      *int64  `json:"duracao_ms,omitempty"`
	CodigoSaida    *int    `json:"codigo_saida,omitempty"`
	IsError        *bool   `json:"is_error,omitempty"`
	Timeout        bool    `json:"timeout,omitempty"`
	Cancelada      bool    `json:"cancelada,omitempty"`
	Truncado       bool    `json:"truncado,omitempty"`
}

// EventoConsumoFerramenta representa metadados sanitizados de uma invocação de ferramenta ou chamada interna de script.
type EventoConsumoFerramenta struct {
	Projeto                   *string                      `json:"projeto,omitempty"`
	Ref                       *int                         `json:"ref,omitempty"`
	Ciclo                     *int                         `json:"ciclo,omitempty"`
	Rodada                    *int                         `json:"rodada,omitempty"`
	SessaoHash                string                       `json:"sessao_hash"`
	ChaveEvento               string                       `json:"chave_evento"`
	ChaveTurno                *string                      `json:"chave_turno,omitempty"`
	PaiChave                  *string                      `json:"pai_chave,omitempty"`
	Harness                   string                       `json:"harness"`
	Origem                    string                       `json:"origem"`
	Fase                      string                       `json:"fase"`
	Papel                     string                       `json:"papel"`
	Modelo                    *string                      `json:"modelo,omitempty"`
	Esforco                   *string                      `json:"esforco,omitempty"`
	Familia                   *string                      `json:"familia,omitempty"`
	Ferramenta                string                       `json:"ferramenta"`
	Subferramenta             *string                      `json:"subferramenta,omitempty"`
	InicioEm                  *string                      `json:"inicio_em,omitempty"`
	FimEm                     *string                      `json:"fim_em,omitempty"`
	DuracaoMS                 *int64                       `json:"duracao_ms,omitempty"`
	Resultado                 string                       `json:"resultado"`
	ComandosEscritos          int                          `json:"comandos_escritos"`
	Agrupada                  bool                         `json:"agrupada"`
	CurtoCircuito             bool                         `json:"curto_circuito"`
	EsperaExplicita           bool                         `json:"espera_explicita"`
	EhExecucaoTeste           bool                         `json:"eh_execucao_teste,omitempty"`
	CodigoSaida               *int                         `json:"codigo_saida,omitempty"`
	SinalErroUso              *string                      `json:"sinal_erro_uso,omitempty"`
	ErroUso                   bool                         `json:"erro_uso"`
	ConsultaAjuda             bool                         `json:"consulta_ajuda"`
	Truncamento               bool                         `json:"truncamento"`
	LeituraRepetidaSemMudanca bool                         `json:"leitura_repetida_sem_mudanca"`
	IdentidadeAmbigua         bool                         `json:"identidade_ambigua"`
	FilhoOrfao                bool                         `json:"filho_orfao"`
	ResultadoIsolado          bool                         `json:"resultado_isolado,omitempty"`
	PapelImplicito            bool                         `json:"papel_implicito,omitempty"`
	CharsResposta             *int64                       `json:"chars_resposta,omitempty"`
	Fragmentos                []FragmentoConsumoFerramenta `json:"fragmentos,omitempty"`
	ResultadoFinalChars       *int64                       `json:"resultado_final_chars,omitempty"`
}

// EventoConsumoTurno representa o uso de tokens de uma unidade faturada (turno) do harness, sem replicar por ferramenta.
type EventoConsumoTurno struct {
	Projeto                *string `json:"projeto,omitempty"`
	Ref                    *int    `json:"ref,omitempty"`
	Ciclo                  *int    `json:"ciclo,omitempty"`
	SessaoHash             string  `json:"sessao_hash"`
	ChaveTurno             string  `json:"chave_turno"`
	Harness                string  `json:"harness"`
	Fase                   string  `json:"fase"`
	Papel                  string  `json:"papel"`
	PapelImplicito         bool    `json:"papel_implicito,omitempty"`
	EscopoTurno            string  `json:"escopo_turno"`
	Ferramenta             *string `json:"ferramenta,omitempty"`
	Subferramenta          *string `json:"subferramenta,omitempty"`
	Modelo                 *string `json:"modelo,omitempty"`
	Esforco                *string `json:"esforco,omitempty"`
	Familia                *string `json:"familia,omitempty"`
	OcorridoEm             *string `json:"ocorrido_em,omitempty"`
	OcorridoEmInferido     bool    `json:"ocorrido_em_inferido,omitempty"`
	TemUsage               bool    `json:"tem_usage"`
	ModoTokens             string  `json:"modo_tokens,omitempty"` // "delta" (padrão) ou "acumulado"
	ModoImplicito          bool    `json:"modo_implicito,omitempty"`
	OrdemIncerta           bool    `json:"ordem_incerta,omitempty"`
	CacheIncluido          bool    `json:"cache_incluido"`
	CacheIncluidoImplicito bool    `json:"cache_incluido_implicito,omitempty"`
	TokensEntrada          *int64  `json:"tokens_entrada,omitempty"`
	TokensSaida            *int64  `json:"tokens_saida,omitempty"`
	TokensCacheLeitura     *int64  `json:"tokens_cache_leitura,omitempty"`
	TokensCacheEscrita     *int64  `json:"tokens_cache_escrita,omitempty"`
	AcumEntrada            *int64  `json:"acum_entrada,omitempty"`
	AcumSaida              *int64  `json:"acum_saida,omitempty"`
	AcumCacheLeitura       *int64  `json:"acum_cache_leitura,omitempty"`
	AcumCacheEscrita       *int64  `json:"acum_cache_escrita,omitempty"`
}

// LoteConsumo é o payload enviado por orq consumo importar para RegistrarConsumo.
type LoteConsumo struct {
	Harness string                    `json:"harness"`
	Eventos []EventoConsumoFerramenta `json:"eventos,omitempty"`
	Turnos  []EventoConsumoTurno      `json:"turnos,omitempty"`
}

// ResultadoRegistroConsumo resume a ingestão idempotente de um lote.
type ResultadoRegistroConsumo struct {
	OndaID            int64 `json:"onda_id"`
	Inseridos         int   `json:"inseridos"`
	Completados       int   `json:"completados"`
	Duplicados        int   `json:"duplicados"`
	TurnosInseridos   int   `json:"turnos_inseridos"`
	TurnosCompletados int   `json:"turnos_completados"`
	TurnosDuplicados  int   `json:"turnos_duplicados"`
	DiarioRegistrado  bool  `json:"diario_registrado"`
}

// FiltroConsumo restringe ConsultarConsumo por onda, US, projeto, fase, papel, modelo, família, ferramenta e período.
type FiltroConsumo struct {
	OndaID        int64    `json:"onda_id,omitempty"`
	Projeto       string   `json:"projeto,omitempty"`
	US            *refs.US `json:"us,omitempty"`
	Fase          string   `json:"fase,omitempty"`
	Papel         string   `json:"papel,omitempty"`
	Modelo        string   `json:"modelo,omitempty"`
	Familia       string   `json:"familia,omitempty"`
	Ferramenta    string   `json:"ferramenta,omitempty"`
	Subferramenta string   `json:"subferramenta,omitempty"`
	De            string   `json:"de,omitempty"`
	Ate           string   `json:"ate,omitempty"`
}

// ResumoTokensConsumo agrega tokens separadamente dos caracteres operacionais.
type ResumoTokensConsumo struct {
	TotalTurnos          int     `json:"total_turnos"`
	TurnosComUsage       int     `json:"turnos_com_usage"`
	TurnosSemUsage       int     `json:"turnos_sem_usage"`
	TurnosCompartilhados int     `json:"turnos_compartilhados"`
	CoberturaTokensPct   float64 `json:"cobertura_tokens_pct"`
	Entrada              *int64  `json:"entrada"`
	EntradaLiquida       *int64  `json:"entrada_liquida"`
	Saida                *int64  `json:"saida"`
	CacheLeitura         *int64  `json:"cache_leitura"`
	CacheEscrita         *int64  `json:"cache_escrita"`
}

// LacunasConsumo explicita ausências de dados e cobertura no recorte consultado.
type LacunasConsumo struct {
	EventosSemInicio            int `json:"eventos_sem_inicio"`
	EventosSemFim               int `json:"eventos_sem_fim"`
	EventosSemDuracao           int `json:"eventos_sem_duracao"`
	EventosSemCharsResposta     int `json:"eventos_sem_chars_resposta"`
	EventosSemFase              int `json:"eventos_sem_fase"`
	EventosSemUS                int `json:"eventos_sem_us"`
	EventosSemModelo            int `json:"eventos_sem_modelo"`
	EventosIdentidadeAmbigua    int `json:"eventos_identidade_ambigua"`
	FilhosOrfaos                int `json:"filhos_orfaos"`
	TurnosSemUsage              int `json:"turnos_sem_usage"`
	TurnosAcumuladoOrdemIncerta int `json:"turnos_acumulado_ordem_incerta,omitempty"`
	ParesEsperaEmAberto         int `json:"pares_espera_em_aberto"`
	ObservacoesCISemCicloOrigem int `json:"observacoes_ci_sem_ciclo_origem"`
	RevisoesSemAchados          int `json:"revisoes_sem_achados"`
	RevisoesSemProvaIndep       int `json:"revisoes_sem_prova_independencia"`
}

// CoberturaConsumo resume os percentuais de preenchimento por dimensão.
type CoberturaConsumo struct {
	DuracaoPct         float64 `json:"duracao_pct"`
	CharsRespostaPct   float64 `json:"chars_resposta_pct"`
	FasePct            float64 `json:"fase_pct"`
	USPct              float64 `json:"us_pct"`
	ModeloPct          float64 `json:"modelo_pct"`
	TokensPct          float64 `json:"tokens_pct"`
	ScriptsObservados  bool    `json:"scripts_observados"`
	ComScriptsInternos int     `json:"com_scripts_internos"`
}

// QualidadeConsumo cruza regressões, falsos aceites e cobertura de revisão independente por SHA e famílias.
type QualidadeConsumo struct {
	RevisoesExigidas           int      `json:"revisoes_exigidas"`
	RevisoesRealizadas         int      `json:"revisoes_realizadas"`
	RevisoesIndependentes      int      `json:"revisoes_independentes"`
	RevisoesComExcecaoFamilia  int      `json:"revisoes_com_excecao_familia"`
	RevisoesSemProvaIndep      int      `json:"revisoes_sem_prova_independencia"`
	CoberturaRevisaoIndepPct   *float64 `json:"cobertura_revisao_independente_pct"`
	Regressoes                 int      `json:"regressoes"`
	FalsosAceites              int      `json:"falsos_aceites"`
	RevisoesComAchados         int      `json:"revisoes_com_achados"`
	RevisoesSemAchados         int      `json:"revisoes_sem_achados"`
	QualidadeCompletaVerificav bool     `json:"qualidade_completa_verificavel"`
}

// ResumoConsumo traz os totais operacionais, tempos por união de intervalos, tokens, qualidade e lacunas.
type ResumoConsumo struct {
	InvocacoesCoordenador   int                 `json:"invocacoes_coordenador"`
	InvocacoesAgrupadas     int                 `json:"invocacoes_agrupadas"`
	ComandosEscritosTotal   int                 `json:"comandos_escritos_total"`
	InvocacoesCurtoCircuito int                 `json:"invocacoes_curto_circuito"`
	ChamadasInternasScript  int                 `json:"chamadas_internas_script"`
	FilhosOrfaos            int                 `json:"filhos_orfaos"`
	CharsRespostaTotal      *int64              `json:"chars_resposta_total"`
	PorResultado            map[string]int      `json:"por_resultado"`
	ErrosUso                int                 `json:"erros_uso"`
	ConsultasAjuda          int                 `json:"consultas_ajuda"`
	Truncamentos            int                 `json:"truncamentos"`
	LeiturasRepetidasSemMud int                 `json:"leituras_repetidas_sem_mudanca"`
	DuracaoFerramentaP50MS  *int64              `json:"duracao_ferramenta_p50_ms"`
	DuracaoFerramentaP90MS  *int64              `json:"duracao_ferramenta_p90_ms"`
	TempoOcupadoMS          *int64              `json:"tempo_ocupado_ms"`
	TempoEsperaBrutoMS      *int64              `json:"tempo_espera_bruto_ms"`
	TempoEsperaLiquidoMS    *int64              `json:"tempo_espera_liquido_ms"`
	TempoSobrepostoMS       *int64              `json:"tempo_sobreposto_ms"`
	TempoOcupadoS           *int64              `json:"tempo_ocupado_s"`
	TempoEsperaBrutoS       *int64              `json:"tempo_espera_bruto_s"`
	TempoEsperaLiquidoS     *int64              `json:"tempo_espera_liquido_s"`
	TempoSobrepostoS        *int64              `json:"tempo_sobreposto_s"`
	Tokens                  ResumoTokensConsumo `json:"tokens"`
	Retomadas               ResumoRetomadas     `json:"retomadas"`
	Qualidade               QualidadeConsumo    `json:"qualidade"`
	Lacunas                 LacunasConsumo      `json:"lacunas"`
	Cobertura               CoberturaConsumo    `json:"cobertura"`
}

// QuebraConsumo agrega métricas de consumo por uma dimensão (fase, papel, modelo, ferramenta ou US).
type QuebraConsumo struct {
	Chave                   string `json:"chave"`
	InvocacoesCoordenador   int    `json:"invocacoes_coordenador"`
	InvocacoesAgrupadas     int    `json:"invocacoes_agrupadas"`
	ComandosEscritosTotal   int    `json:"comandos_escritos_total"`
	ChamadasInternasScript  int    `json:"chamadas_internas_script"`
	CharsRespostaTotal      *int64 `json:"chars_resposta_total"`
	DuracaoTotalMS          *int64 `json:"duracao_total_ms"`
	ErrosUso                int    `json:"erros_uso"`
	ConsultasAjuda          int    `json:"consultas_ajuda"`
	Truncamentos            int    `json:"truncamentos"`
	LeiturasRepetidasSemMud int    `json:"leituras_repetidas_sem_mudanca"`
}

// RelatorioConsumo é o retorno de ConsultarConsumo.
type RelatorioConsumo struct {
	Filtro        FiltroConsumo   `json:"filtro"`
	OndaIDs       []int64         `json:"onda_ids"`
	Autorizacoes  []string        `json:"autorizacoes"`
	USChaves      []string        `json:"us_chaves"`
	Fases         []string        `json:"fases"`
	Rodadas       int             `json:"rodadas"`
	Resumo        ResumoConsumo   `json:"resumo"`
	PorFase       []QuebraConsumo `json:"por_fase"`
	PorPapel      []QuebraConsumo `json:"por_papel"`
	PorModelo     []QuebraConsumo `json:"por_modelo"`
	PorFerramenta []QuebraConsumo `json:"por_ferramenta"`
	PorUS         []QuebraConsumo `json:"por_us"`
}

// IndicadorComparado compara um indicador numérico individual entre atual e linha de base.
type IndicadorComparado struct {
	Indicador    string   `json:"indicador"`
	Status       string   `json:"status"` // "conclusiva" ou "inconclusiva"
	AmostraAtual int      `json:"amostra_atual"`
	AmostraBase  int      `json:"amostra_base"`
	ValorAtual   *int64   `json:"valor_atual"`
	ValorBase    *int64   `json:"valor_base"`
	Delta        *int64   `json:"delta"`
	VariacaoPct  *float64 `json:"variacao_pct"`
	Motivo       string   `json:"motivo,omitempty"`
}

// RecorteBaseConsumo descreve os metadados de equivalência de um lado da comparação.
type RecorteBaseConsumo struct {
	Identificador       string   `json:"identificador"`
	Escopo              string   `json:"escopo"` // ex.: "onda", "despacho", "revisao", "espera"
	AutorizacaoAte      string   `json:"autorizacao_ate,omitempty"`
	US                  []string `json:"us,omitempty"`
	Fases               []string `json:"fases,omitempty"`
	Rodadas             int      `json:"rodadas,omitempty"`
	RevalidacaoPendente bool     `json:"revalidacao_pendente,omitempty"`
	CoberturaMinimaOK   bool     `json:"cobertura_minima_ok"`
}

// ComparacaoConsumo compara dois recortes de consumo respeitando equivalência e regra de inconclusividade.
type ComparacaoConsumo struct {
	Status                  string               `json:"status"` // "conclusiva", "parcial" ou "inconclusiva"
	RecorteEquivalente      bool                 `json:"recorte_equivalente"`
	MotivosIncompatibilidad []string             `json:"motivos_incompatibilidade,omitempty"`
	Atual                   RecorteBaseConsumo   `json:"atual"`
	Base                    RecorteBaseConsumo   `json:"base"`
	QualidadeAtual          QualidadeConsumo     `json:"qualidade_atual"`
	QualidadeBase           QualidadeConsumo     `json:"qualidade_base"`
	Indicadores             []IndicadorComparado `json:"indicadores"`
}

// --- Validação estrita de privacidade e catálogos fechados (B2) ---

func validarHashOpaco(campo, valor string) error {
	if !hashHex64Re.MatchString(valor) {
		return uso(fmt.Sprintf("%s inválido", campo), "use hash SHA-256 hexadecimal minúsculo de 64 caracteres (sem conteúdo bruto nem caminho)")
	}
	return nil
}

func validarHashOpacoOpt(campo string, v *string) error {
	if v == nil {
		return nil
	}
	return validarHashOpaco(campo, *v)
}

func validarModeloConsumo(v *string) error {
	if v == nil {
		return nil
	}
	if !ModelosConsumoPermitidos[*v] {
		return uso("modelo fora do catálogo fechado", "use um modelo do catálogo conhecido ou \"outro\"")
	}
	return nil
}

func validarSubferramenta(v *string) error {
	if v == nil {
		return nil
	}
	if !SubferramentasConsumoPermitidas[*v] {
		return uso("subferramenta fora do catálogo fechado", "use uma subferramenta conhecida, \"script\", \"mcp\" ou \"outro\"")
	}
	return nil
}

func normalizarInstantePrecisoOpt(campo string, v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*v)
	if s == "" {
		return nil, uso(campo+" vazio", "use data/hora em RFC 3339 (UTC)")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil, uso(campo+" inválido", "use data/hora em RFC 3339 (UTC)")
	}
	u := t.UTC().Format(formatoInstanteFixo)
	return &u, nil
}

func validarEventoConsumo(e *EventoConsumoFerramenta) error {
	if err := validarHashOpaco("sessao_hash", e.SessaoHash); err != nil {
		return err
	}
	if err := validarHashOpaco("chave_evento", e.ChaveEvento); err != nil {
		return err
	}
	if err := validarHashOpacoOpt("pai_chave", e.PaiChave); err != nil {
		return err
	}
	if !contem(HarnessesConsumo, e.Harness) {
		return uso("harness inválido", "use "+strings.Join(HarnessesConsumo, ", "))
	}
	if !contem(OrigensConsumo, e.Origem) {
		return uso("origem inválida", "use "+strings.Join(OrigensConsumo, ", "))
	}
	if !contem(FasesConsumo, e.Fase) {
		return uso("fase inválida", "use "+strings.Join(FasesConsumo, ", "))
	}
	if !contem(PapeisConsumo, e.Papel) {
		return uso("papel inválido", "use "+strings.Join(PapeisConsumo, ", "))
	}
	if !contem(FerramentasConsumo, e.Ferramenta) {
		return uso("ferramenta inválida", "use "+strings.Join(FerramentasConsumo, ", "))
	}
	if !contem(ResultadosConsumo, e.Resultado) {
		return uso("resultado inválido", "use "+strings.Join(ResultadosConsumo, ", "))
	}
	if err := validarModeloConsumo(e.Modelo); err != nil {
		return err
	}
	if e.Esforco != nil && !contem(EsforcosConsumo, *e.Esforco) {
		return uso("esforco inválido", "use "+strings.Join(EsforcosConsumo, ", "))
	}
	if e.Familia != nil {
		f := strings.ToLower(*e.Familia)
		if !contem(FamiliasConsumo, f) {
			return uso("familia inválida", "use "+strings.Join(FamiliasConsumo, ", "))
		}
		e.Familia = &f
	} else if e.Modelo != nil && *e.Modelo != "outro" {
		if f, ok := FamiliaDe(*e.Modelo); ok {
			ch := f.Chave
			e.Familia = &ch
		}
	}
	if err := validarSubferramenta(e.Subferramenta); err != nil {
		return err
	}
	if (e.Projeto == nil) != (e.Ref == nil) {
		return uso("projeto e ref devem ser informados juntos", "informe ambos ou omita ambos")
	}
	if e.Projeto != nil {
		if !slugControlado.MatchString(*e.Projeto) {
			return uso("projeto inválido", "use slug de projeto válido")
		}
		if *e.Ref <= 0 {
			return uso("ref de US inválida", "use número positivo")
		}
	}
	if e.Ciclo != nil && *e.Ciclo < 1 {
		return uso("ciclo inválido", "use 1 ou mais")
	}
	if e.Rodada != nil && *e.Rodada < 1 {
		return uso("rodada inválida", "use 1 ou mais")
	}
	if e.ComandosEscritos < 0 {
		return uso("comandos_escritos negativo", "use 0 ou mais")
	}
	if e.DuracaoMS != nil && *e.DuracaoMS < 0 {
		return uso("duracao_ms negativa", "use 0 ou mais")
	}
	if e.CharsResposta != nil && *e.CharsResposta < 0 {
		return uso("chars_resposta negativo", "use 0 ou mais")
	}
	if e.ChaveTurno != nil {
		if err := validarHashOpaco("chave_turno", *e.ChaveTurno); err != nil {
			return err
		}
	}
	if e.SinalErroUso != nil && !contem(SinaisErroUsoConsumo, *e.SinalErroUso) {
		return uso("sinal_erro_uso inválido", "use "+strings.Join(SinaisErroUsoConsumo, ", "))
	}
	if e.ResultadoFinalChars != nil && *e.ResultadoFinalChars < 0 {
		return uso("resultado_final_chars negativo", "use 0 ou mais")
	}
	for i := range e.Fragmentos {
		fr := &e.Fragmentos[i]
		if err := validarHashOpaco("fragmento.chave_fragmento", fr.ChaveFragmento); err != nil {
			return err
		}
		if fr.CharsResposta != nil && *fr.CharsResposta < 0 {
			return uso("fragmento.chars_resposta negativo", "use 0 ou mais")
		}
		if fr.DuracaoMS != nil && *fr.DuracaoMS < 0 {
			return uso("fragmento.duracao_ms negativa", "use 0 ou mais")
		}
		var err error
		if fr.FimEm, err = normalizarInstantePrecisoOpt("fragmento.fim_em", fr.FimEm); err != nil {
			return err
		}
	}
	var err error
	if e.InicioEm, err = normalizarInstantePrecisoOpt("inicio_em", e.InicioEm); err != nil {
		return err
	}
	if e.FimEm, err = normalizarInstantePrecisoOpt("fim_em", e.FimEm); err != nil {
		return err
	}
	if e.InicioEm != nil && e.FimEm != nil {
		t1, _ := time.Parse(time.RFC3339Nano, *e.InicioEm)
		t2, _ := time.Parse(time.RFC3339Nano, *e.FimEm)
		if t2.Before(t1) {
			return uso("fim_em anterior a inicio_em", "verifique os timestamps da invocação")
		}
		if e.DuracaoMS == nil {
			d := t2.Sub(t1).Milliseconds()
			e.DuracaoMS = &d
		}
	}
	// S3: só marca espera explícita automaticamente quando é um comando único de sleep (nunca em grupo misto como "sleep 2 && orq snapshot").
	if !e.Agrupada && e.ComandosEscritos == 1 && e.Subferramenta != nil && *e.Subferramenta == "sleep" {
		e.EsperaExplicita = true
	}
	return nil
}

func validarTurnoConsumo(t *EventoConsumoTurno) error {
	if err := validarHashOpaco("sessao_hash", t.SessaoHash); err != nil {
		return err
	}
	if err := validarHashOpaco("chave_turno", t.ChaveTurno); err != nil {
		return err
	}
	if !contem(HarnessesConsumo, t.Harness) {
		return uso("harness inválido", "use "+strings.Join(HarnessesConsumo, ", "))
	}
	if !contem(FasesConsumo, t.Fase) {
		return uso("fase inválida", "use "+strings.Join(FasesConsumo, ", "))
	}
	if !contem(PapeisConsumo, t.Papel) {
		return uso("papel inválido", "use "+strings.Join(PapeisConsumo, ", "))
	}
	if !contem(EscoposTurno, t.EscopoTurno) {
		return uso("escopo_turno inválido", "use "+strings.Join(EscoposTurno, ", "))
	}
	if t.Ferramenta != nil && !contem(FerramentasConsumo, *t.Ferramenta) {
		return uso("ferramenta inválida no turno", "use "+strings.Join(FerramentasConsumo, ", "))
	}
	if err := validarSubferramenta(t.Subferramenta); err != nil {
		return err
	}
	if t.ModoTokens == "" {
		t.ModoTokens = "delta"
	}
	if !contem(ModosTokensConsumo, t.ModoTokens) {
		return uso("modo_tokens inválido", "use "+strings.Join(ModosTokensConsumo, ", "))
	}
	if err := validarModeloConsumo(t.Modelo); err != nil {
		return err
	}
	if t.Esforco != nil && !contem(EsforcosConsumo, *t.Esforco) {
		return uso("esforco inválido", "use "+strings.Join(EsforcosConsumo, ", "))
	}
	if t.Familia != nil {
		f := strings.ToLower(*t.Familia)
		if !contem(FamiliasConsumo, f) {
			return uso("familia inválida", "use "+strings.Join(FamiliasConsumo, ", "))
		}
		t.Familia = &f
	} else if t.Modelo != nil && *t.Modelo != "outro" {
		if f, ok := FamiliaDe(*t.Modelo); ok {
			ch := f.Chave
			t.Familia = &ch
		}
	}
	if (t.Projeto == nil) != (t.Ref == nil) {
		return uso("projeto e ref devem ser informados juntos", "informe ambos ou omita ambos")
	}
	if t.Projeto != nil {
		if !slugControlado.MatchString(*t.Projeto) || *t.Ref <= 0 {
			return uso("US inválida no turno", "use projeto e ref válidos")
		}
	}
	if t.Ciclo != nil && *t.Ciclo < 1 {
		return uso("ciclo inválido", "use 1 ou mais")
	}
	var err error
	if t.OcorridoEm, err = normalizarInstantePrecisoOpt("ocorrido_em", t.OcorridoEm); err != nil {
		return err
	}
	for nome, p := range map[string]*int64{
		"tokens_entrada":       t.TokensEntrada,
		"tokens_saida":         t.TokensSaida,
		"tokens_cache_leitura": t.TokensCacheLeitura,
		"tokens_cache_escrita": t.TokensCacheEscrita,
		"acum_entrada":         t.AcumEntrada,
		"acum_saida":           t.AcumSaida,
		"acum_cache_leitura":   t.AcumCacheLeitura,
		"acum_cache_escrita":   t.AcumCacheEscrita,
	} {
		if p != nil && *p < 0 {
			return uso(nome+" negativo", "use 0 ou mais")
		}
	}
	if t.TokensEntrada != nil || t.TokensSaida != nil || t.TokensCacheLeitura != nil || t.TokensCacheEscrita != nil {
		t.TemUsage = true
	}
	return nil
}

// comprovarVinculoUSOnda exige vínculo exato entre (ondaID, projeto, ref, ciclo).
func comprovarVinculoUSOnda(ctx context.Context, tx *tx, ondaID int64, projeto string, ref int, ciclo *int) (int, error) {
	var ondaAtual int64
	var cicloAtual int
	err := tx.QueryRowContext(ctx, `SELECT onda_id, ciclo FROM us WHERE projeto = ? AND ref = ?`, projeto, ref).Scan(&ondaAtual, &cicloAtual)
	if semLinha(err) {
		return 0, &output.Error{
			Code:     CodigoVinculoUSNaoComprovado,
			Cause:    fmt.Sprintf("US %s/%d não encontrada para vínculo com a onda #%d", projeto, ref, ondaID),
			Recovery: "verifique a US ou omita a atribuição de US para registrar como lacuna",
			Exit:     output.ExitConflict,
		}
	}
	if err != nil {
		return 0, err
	}
	if ondaAtual == ondaID {
		if ciclo == nil || *ciclo == cicloAtual {
			return cicloAtual, nil
		}
	}
	if ciclo == nil {
		return 0, &output.Error{
			Code:     CodigoVinculoUSNaoComprovado,
			Cause:    fmt.Sprintf("US %s/%d não está na onda #%d; vínculo histórico exige ciclo explícito comprovado", projeto, ref, ondaID),
			Recovery: "informe o ciclo histórico da US na onda ou omita a US para registrar como lacuna",
			Exit:     output.ExitConflict,
		}
	}
	c := *ciclo
	var achou bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM telemetria_evento WHERE onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ?
		UNION ALL
		SELECT 1 FROM revisao_rodada WHERE onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ?
		UNION ALL
		SELECT 1 FROM despacho_controle WHERE onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ?
		UNION ALL
		SELECT 1 FROM retomada_tentativa WHERE onda_id = ? AND projeto = ? AND ref = ? AND ciclo = ?
	)`, ondaID, projeto, ref, c, ondaID, projeto, ref, c, ondaID, projeto, ref, c, ondaID, projeto, ref, c).Scan(&achou)
	if err != nil {
		return 0, err
	}
	if !achou {
		return 0, &output.Error{
			Code:     CodigoVinculoUSNaoComprovado,
			Cause:    fmt.Sprintf("sem prova histórica autorizada de %s/%d ciclo %d na onda #%d", projeto, ref, c, ondaID),
			Recovery: "use a onda correta ou omita a US para registrar lacuna explícita",
			Exit:     output.ExitConflict,
		}
	}
	return c, nil
}

// --- Mesclagem parcial idempotente (Matriz #3 + B4) ---

func conflitoConsumo(campo string) error {
	return &output.Error{
		Code:     CodigoConflitoConsumo,
		Cause:    fmt.Sprintf("conflito ao reimportar consumo: campo %s diverge do registro já persistido", campo),
		Recovery: "verifique a identidade do evento/turno; a Central só completa campos ausentes e recusa sobrescrita divergente",
		Exit:     output.ExitConflict,
	}
}

func mesclarStrOpt(campo string, atual, novo *string, mudou *bool) (*string, error) {
	if novo == nil {
		return atual, nil
	}
	if atual == nil {
		*mudou = true
		return novo, nil
	}
	if *atual != *novo {
		return nil, conflitoConsumo(campo)
	}
	return atual, nil
}

func mesclarIntOpt(campo string, atual, novo *int, mudou *bool) (*int, error) {
	if novo == nil {
		return atual, nil
	}
	if atual == nil {
		*mudou = true
		return novo, nil
	}
	if *atual != *novo {
		return nil, conflitoConsumo(campo)
	}
	return atual, nil
}

func mesclarInt64Opt(campo string, atual, novo *int64, mudou *bool) (*int64, error) {
	if novo == nil {
		return atual, nil
	}
	if atual == nil {
		*mudou = true
		return novo, nil
	}
	if *atual != *novo {
		return nil, conflitoConsumo(campo)
	}
	return atual, nil
}

// ClassificarErroUsoEstruturado aplica a regra fechada de erro de uso a partir de fatos
// conciliados da chamada (ferramenta, subferramenta, ehExecucaoTeste) e da resposta
// (codigoSaida, sinal), sem depender de texto bruto (P3/B4).
func ClassificarErroUsoEstruturado(ferramenta, subferramenta string, ehExecucaoTeste bool, codigoSaida *int, sinal string) bool {
	if ferramenta == "read" || ferramenta == "grep" || ferramenta == "glob" {
		return false
	}
	if ehExecucaoTeste || sinal == "saida_teste" {
		return false
	}
	if sinal == "envelope_uso" || sinal == "texto_uso" {
		return true
	}
	if subferramenta == "orq" && codigoSaida != nil && *codigoSaida == 2 {
		return true
	}
	return false
}

func reconciliarClassificacaoEvento(ev *EventoConsumoFerramenta) {
	if ev.Resultado != "erro_execucao" && ev.Resultado != "erro_uso" {
		return
	}
	if ev.SinalErroUso == nil && ev.CodigoSaida == nil {
		return
	}
	subf := ""
	if ev.Subferramenta != nil {
		subf = *ev.Subferramenta
	}
	sinal := ""
	if ev.SinalErroUso != nil {
		sinal = *ev.SinalErroUso
	}
	ev.ErroUso = ClassificarErroUsoEstruturado(ev.Ferramenta, subf, ev.EhExecucaoTeste, ev.CodigoSaida, sinal)
	if ev.ErroUso {
		ev.Resultado = "erro_uso"
	} else {
		ev.Resultado = "erro_execucao"
	}
}

func mesclarEventoConsumo(atual, novo EventoConsumoFerramenta, temFrags bool) (EventoConsumoFerramenta, bool, error) {
	if atual.Harness != novo.Harness {
		return atual, false, conflitoConsumo("harness")
	}
	if atual.Origem != novo.Origem {
		return atual, false, conflitoConsumo("origem")
	}
	mudou := false
	res := atual

	// P3/B4: presença e origem do papel são separadas do valor padrão.
	// Um papel explícito vence uma ausência (implícito) nos dois sentidos; dois papéis explícitos
	// divergentes geram conflito.
	switch {
	case atual.PapelImplicito && !novo.PapelImplicito:
		res.Papel = novo.Papel
		res.PapelImplicito = false
		mudou = true
	case !atual.PapelImplicito && novo.PapelImplicito:
		// preserva atual.Papel explícito
	case atual.Papel != novo.Papel:
		return atual, false, conflitoConsumo("papel")
	}

	// P3/B4: conciliação entre metadados da chamada (tool_call) e da resposta (tool_result).
	houveConciliacaoChamadaResposta := false
	switch {
	case novo.ResultadoIsolado && !atual.ResultadoIsolado:
		// Mantém Ferramenta, Subferramenta, ComandosEscritos, Agrupada, CurtoCircuito, EsperaExplicita, ConsultaAjuda, EhExecucaoTeste de atual.
		if novo.Ferramenta != "outro" && novo.Ferramenta != atual.Ferramenta {
			return atual, false, conflitoConsumo("ferramenta")
		}
		houveConciliacaoChamadaResposta = true
	case atual.ResultadoIsolado && !novo.ResultadoIsolado:
		res.Ferramenta = novo.Ferramenta
		res.ComandosEscritos = novo.ComandosEscritos
		res.Agrupada = novo.Agrupada
		res.CurtoCircuito = novo.CurtoCircuito
		res.EsperaExplicita = novo.EsperaExplicita
		res.EhExecucaoTeste = novo.EhExecucaoTeste
		res.ConsultaAjuda = novo.ConsultaAjuda
		res.ResultadoIsolado = false
		mudou = true
		houveConciliacaoChamadaResposta = true
	default:
		if atual.Ferramenta != novo.Ferramenta {
			return atual, false, conflitoConsumo("ferramenta")
		}
		if atual.ComandosEscritos != novo.ComandosEscritos {
			return atual, false, conflitoConsumo("comandos_escritos")
		}
	}

	eraParcial := atual.FimEm == nil || atual.Resultado == "desconhecido"
	var err error
	if res.Projeto, err = mesclarStrOpt("projeto", atual.Projeto, novo.Projeto, &mudou); err != nil {
		return atual, false, err
	}
	if res.Ref, err = mesclarIntOpt("ref", atual.Ref, novo.Ref, &mudou); err != nil {
		return atual, false, err
	}
	if res.Ciclo, err = mesclarIntOpt("ciclo", atual.Ciclo, novo.Ciclo, &mudou); err != nil {
		return atual, false, err
	}
	if res.Rodada, err = mesclarIntOpt("rodada", atual.Rodada, novo.Rodada, &mudou); err != nil {
		return atual, false, err
	}
	if res.ChaveTurno, err = mesclarStrOpt("chave_turno", atual.ChaveTurno, novo.ChaveTurno, &mudou); err != nil {
		return atual, false, err
	}
	if res.PaiChave, err = mesclarStrOpt("pai_chave", atual.PaiChave, novo.PaiChave, &mudou); err != nil {
		return atual, false, err
	}
	if res.Modelo, err = mesclarStrOpt("modelo", atual.Modelo, novo.Modelo, &mudou); err != nil {
		return atual, false, err
	}
	if res.Esforco, err = mesclarStrOpt("esforco", atual.Esforco, novo.Esforco, &mudou); err != nil {
		return atual, false, err
	}
	if res.Familia, err = mesclarStrOpt("familia", atual.Familia, novo.Familia, &mudou); err != nil {
		return atual, false, err
	}
	if res.Subferramenta, err = mesclarStrOpt("subferramenta", atual.Subferramenta, novo.Subferramenta, &mudou); err != nil {
		return atual, false, err
	}
	if res.InicioEm, err = mesclarStrOpt("inicio_em", atual.InicioEm, novo.InicioEm, &mudou); err != nil {
		return atual, false, err
	}
	if res.FimEm, err = mesclarStrOpt("fim_em", atual.FimEm, novo.FimEm, &mudou); err != nil {
		return atual, false, err
	}
	if res.DuracaoMS, err = mesclarInt64Opt("duracao_ms", atual.DuracaoMS, novo.DuracaoMS, &mudou); err != nil {
		return atual, false, err
	}
	if res.ResultadoFinalChars, err = mesclarInt64Opt("resultado_final_chars", atual.ResultadoFinalChars, novo.ResultadoFinalChars, &mudou); err != nil {
		return atual, false, err
	}
	if !temFrags && len(novo.Fragmentos) == 0 && res.ResultadoFinalChars == nil {
		if res.CharsResposta, err = mesclarInt64Opt("chars_resposta", atual.CharsResposta, novo.CharsResposta, &mudou); err != nil {
			return atual, false, err
		}
	} else if res.ResultadoFinalChars != nil && (res.CharsResposta == nil || *res.CharsResposta != *res.ResultadoFinalChars) {
		fc := *res.ResultadoFinalChars
		res.CharsResposta = &fc
		mudou = true
	}
	if res.CodigoSaida, err = mesclarIntOpt("codigo_saida", atual.CodigoSaida, novo.CodigoSaida, &mudou); err != nil {
		return atual, false, err
	}
	if res.SinalErroUso, err = mesclarStrOpt("sinal_erro_uso", atual.SinalErroUso, novo.SinalErroUso, &mudou); err != nil {
		return atual, false, err
	}
	if atual.Fase != novo.Fase {
		if atual.Fase == "nao_classificada" && novo.Fase != "nao_classificada" {
			res.Fase = novo.Fase
			mudou = true
		} else if novo.Fase != "nao_classificada" {
			return atual, false, conflitoConsumo("fase")
		}
	}
	if atual.Resultado != novo.Resultado {
		ehParErro := (atual.Resultado == "erro_execucao" || atual.Resultado == "erro_uso") &&
			(novo.Resultado == "erro_execucao" || novo.Resultado == "erro_uso")
		if atual.Resultado == "desconhecido" && novo.Resultado != "desconhecido" {
			res.Resultado = novo.Resultado
			mudou = true
		} else if ehParErro && houveConciliacaoChamadaResposta {
			// Será reclassificado de forma determinística abaixo com os fatos conciliados.
		} else if novo.Resultado != "desconhecido" {
			return atual, false, conflitoConsumo("resultado")
		}
	}

	// B4: valida e recalcula duração após completar inicio_em + fim_em.
	if res.InicioEm != nil && res.FimEm != nil {
		t1, err1 := time.Parse(time.RFC3339Nano, *res.InicioEm)
		t2, err2 := time.Parse(time.RFC3339Nano, *res.FimEm)
		if err1 == nil && err2 == nil {
			if t2.Before(t1) {
				return atual, false, uso("fim_em anterior a inicio_em ao completar chamada", "verifique os timestamps da invocação")
			}
			if res.DuracaoMS == nil {
				d := t2.Sub(t1).Milliseconds()
				res.DuracaoMS = &d
				mudou = true
			}
		}
	}

	completarBool := func(campo string, cur, nw bool) (bool, error) {
		if cur == nw {
			return cur, nil
		}
		if !cur && nw && eraParcial {
			mudou = true
			return true, nil
		}
		if cur && !nw && novo.FimEm == nil {
			return cur, nil
		}
		return cur, conflitoConsumo(campo)
	}
	if res.Truncamento, err = completarBool("truncamento", atual.Truncamento, novo.Truncamento); err != nil {
		return atual, false, err
	}
	if res.LeituraRepetidaSemMudanca, err = completarBool("leitura_repetida_sem_mudanca", atual.LeituraRepetidaSemMudanca, novo.LeituraRepetidaSemMudanca); err != nil {
		return atual, false, err
	}
	// P3/B4: classifica erro_uso após conciliar chamada e resposta com sinais estruturados fechados.
	if (res.Resultado == "erro_execucao" || res.Resultado == "erro_uso") && (res.SinalErroUso != nil || res.CodigoSaida != nil) {
		antesErroUso := res.ErroUso
		antesResultado := res.Resultado
		reconciliarClassificacaoEvento(&res)
		if res.ErroUso != antesErroUso || res.Resultado != antesResultado {
			mudou = true
		}
	} else {
		if res.ErroUso, err = completarBool("erro_uso", atual.ErroUso, novo.ErroUso); err != nil {
			return atual, false, err
		}
	}
	if atual.FilhoOrfao && !novo.FilhoOrfao && res.PaiChave != nil {
		res.FilhoOrfao = false
		mudou = true
	}
	return res, mudou, nil
}

// MesclarTurnoConsumo concilia dois fatos do mesmo turno (usada no extrator e na Store, P2/B9 + P1/B8).
// Separa presença do modo (ModoImplicito) do modo efetivo, recusa troca explícita de modo ou
// divergência de contadores originais e preserva escopo derivado.
func MesclarTurnoConsumo(atual, novo EventoConsumoTurno) (EventoConsumoTurno, bool, error) {
	if atual.Harness != novo.Harness {
		return atual, false, conflitoConsumo("turno.harness")
	}
	mudou := false
	res := atual

	// P3/B4: presença e origem do papel do turno são separadas do valor padrão.
	switch {
	case atual.PapelImplicito && !novo.PapelImplicito:
		res.Papel = novo.Papel
		res.PapelImplicito = false
		mudou = true
	case !atual.PapelImplicito && novo.PapelImplicito:
		// preserva papel explícito atual
	case atual.Papel != novo.Papel:
		return atual, false, conflitoConsumo("turno.papel")
	}

	// P2/B9: quando ambos têm usage e ambos têm modo explícito, divergência de modo é sempre conflito,
	// mesmo com valores numéricos iguais (ex.: delta 100 vs acumulado 100).
	if atual.TemUsage && novo.TemUsage && !atual.ModoImplicito && !novo.ModoImplicito && atual.ModoTokens != novo.ModoTokens {
		return atual, false, conflitoConsumo("turno.modo_tokens")
	}
	// P1/B8: replay parcial antigo sem usage de um turno que já tem usage efetivo no banco:
	// o escopo, papel e horário inferido serão reconciliados sem descartar melhorias de papel/escopo.
	if atual.TemUsage && !novo.TemUsage {
		if res.EscopoTurno == "unico" && novo.EscopoTurno == "compartilhado" {
			res.EscopoTurno = "compartilhado"
			res.Ferramenta = nil
			res.Subferramenta = nil
			mudou = true
		}
		if res.OcorridoEmInferido && novo.OcorridoEm != nil {
			if res.OcorridoEm == nil || *novo.OcorridoEm < *res.OcorridoEm {
				s := *novo.OcorridoEm
				res.OcorridoEm = &s
				mudou = true
			}
		}
		return res, mudou, nil
	}

	inferidoParaEfetivo := !atual.TemUsage && novo.TemUsage

	if atual.EscopoTurno != novo.EscopoTurno {
		switch {
		case atual.EscopoTurno == "unico" && novo.EscopoTurno == "compartilhado":
			res.EscopoTurno = "compartilhado"
			res.Ferramenta = nil
			res.Subferramenta = nil
			mudou = true
		case atual.EscopoTurno == "compartilhado" && novo.EscopoTurno == "unico":
			// P1/B8: escopo_turno é derivado do conjunto persistido de vínculos; um lote parcial
			// (com ou sem usage) que contém apenas uma das chamadas não rebaixa nem conflita com
			// um turno já conhecido como compartilhado.
		default:
			return atual, false, conflitoConsumo("turno.escopo_turno")
		}
	}
	var err error
	if res.Projeto, err = mesclarStrOpt("turno.projeto", atual.Projeto, novo.Projeto, &mudou); err != nil {
		return atual, false, err
	}
	if res.Ref, err = mesclarIntOpt("turno.ref", atual.Ref, novo.Ref, &mudou); err != nil {
		return atual, false, err
	}
	if res.Ciclo, err = mesclarIntOpt("turno.ciclo", atual.Ciclo, novo.Ciclo, &mudou); err != nil {
		return atual, false, err
	}
	if res.EscopoTurno == "unico" {
		// P1/B8: ferramenta e escopo do turno são derivados do conjunto de chamadas vinculadas;
		// ferramentas distintas no mesmo turno (com ou sem usage) promovem o turno a compartilhado.
		if atual.Ferramenta != nil && novo.Ferramenta != nil && *atual.Ferramenta != *novo.Ferramenta {
			res.EscopoTurno = "compartilhado"
			res.Ferramenta = nil
			res.Subferramenta = nil
			mudou = true
		} else {
			if res.Ferramenta, err = mesclarStrOpt("turno.ferramenta", atual.Ferramenta, novo.Ferramenta, &mudou); err != nil {
				return atual, false, err
			}
			if res.Subferramenta, err = mesclarStrOpt("turno.subferramenta", atual.Subferramenta, novo.Subferramenta, &mudou); err != nil {
				return atual, false, err
			}
		}
	}
	if res.Modelo, err = mesclarStrOpt("turno.modelo", atual.Modelo, novo.Modelo, &mudou); err != nil {
		return atual, false, err
	}
	if res.Esforco, err = mesclarStrOpt("turno.esforco", atual.Esforco, novo.Esforco, &mudou); err != nil {
		return atual, false, err
	}
	if res.Familia, err = mesclarStrOpt("turno.familia", atual.Familia, novo.Familia, &mudou); err != nil {
		return atual, false, err
	}
	// P1/B8: separa horário inferido das chamadas (OcorridoEmInferido=true) do horário observado do usage.
	// Dois horários inferidos de chamadas distintas do mesmo turno nunca conflitam (usa-se o menor);
	// um dado observado vence qualquer inferência; dois observados divergentes conflitam.
	switch {
	case atual.OcorridoEmInferido && !novo.OcorridoEmInferido && novo.OcorridoEm != nil:
		if atual.OcorridoEm == nil || *atual.OcorridoEm != *novo.OcorridoEm {
			s := *novo.OcorridoEm
			res.OcorridoEm = &s
		}
		res.OcorridoEmInferido = false
		mudou = true
	case !atual.OcorridoEmInferido && novo.OcorridoEmInferido:
		// preserva horário observado atual
	case atual.OcorridoEmInferido && novo.OcorridoEmInferido:
		if novo.OcorridoEm != nil && (atual.OcorridoEm == nil || *novo.OcorridoEm < *atual.OcorridoEm) {
			s := *novo.OcorridoEm
			res.OcorridoEm = &s
			mudou = true
		}
	default:
		if res.OcorridoEm, err = mesclarStrOpt("turno.ocorrido_em", atual.OcorridoEm, novo.OcorridoEm, &mudou); err != nil {
			return atual, false, err
		}
	}
	if atual.Fase != novo.Fase {
		if atual.Fase == "nao_classificada" && novo.Fase != "nao_classificada" {
			res.Fase = novo.Fase
			mudou = true
		} else if novo.Fase != "nao_classificada" {
			return atual, false, conflitoConsumo("turno.fase")
		}
	}

	// P2/B9: reconciliação de proveniência do modo (ModoImplicito), unidade de cache (CacheIncluidoImplicito)
	// e contadores originais.
	if atual.TemUsage && novo.TemUsage {
		switch {
		case atual.CacheIncluidoImplicito && !novo.CacheIncluidoImplicito:
			res.CacheIncluido = novo.CacheIncluido
			res.CacheIncluidoImplicito = false
			mudou = true
		case !atual.CacheIncluidoImplicito && novo.CacheIncluidoImplicito:
			// preserva unidade explícita atual
		case atual.CacheIncluido != novo.CacheIncluido:
			return atual, false, conflitoConsumo("turno.cache_incluido")
		}
		// Helper para obter os contadores originais de um turno (Acum* se acumulado, Tokens* se delta/implícito).
		origDe := func(tr EventoConsumoTurno) (in, out, cl, ce *int64) {
			if tr.ModoTokens == "acumulado" {
				return tr.AcumEntrada, tr.AcumSaida, tr.AcumCacheLeitura, tr.AcumCacheEscrita
			}
			return tr.TokensEntrada, tr.TokensSaida, tr.TokensCacheLeitura, tr.TokensCacheEscrita
		}
		aIn, aOut, aCL, aCE := origDe(atual)
		nIn, nOut, nCL, nCE := origDe(novo)
		var mIn, mOut, mCL, mCE *int64
		if mIn, err = mesclarInt64Opt("turno.tokens_entrada", aIn, nIn, &mudou); err != nil {
			return atual, false, err
		}
		if mOut, err = mesclarInt64Opt("turno.tokens_saida", aOut, nOut, &mudou); err != nil {
			return atual, false, err
		}
		if mCL, err = mesclarInt64Opt("turno.tokens_cache_leitura", aCL, nCL, &mudou); err != nil {
			return atual, false, err
		}
		if mCE, err = mesclarInt64Opt("turno.tokens_cache_escrita", aCE, nCE, &mudou); err != nil {
			return atual, false, err
		}
		// Promove modo implícito quando chega modo explícito compatível (ex.: omitido 100 + acumulado 100).
		if atual.ModoImplicito && !novo.ModoImplicito {
			res.ModoTokens = novo.ModoTokens
			res.ModoImplicito = false
			mudou = true
		}
		if res.ModoTokens == "acumulado" {
			res.AcumEntrada, res.AcumSaida, res.AcumCacheLeitura, res.AcumCacheEscrita = mIn, mOut, mCL, mCE
		} else {
			res.TokensEntrada, res.TokensSaida, res.TokensCacheLeitura, res.TokensCacheEscrita = mIn, mOut, mCL, mCE
		}
		return res, mudou, nil
	}

	if res.TokensEntrada, err = mesclarInt64Opt("turno.tokens_entrada", atual.TokensEntrada, novo.TokensEntrada, &mudou); err != nil {
		return atual, false, err
	}
	if res.TokensSaida, err = mesclarInt64Opt("turno.tokens_saida", atual.TokensSaida, novo.TokensSaida, &mudou); err != nil {
		return atual, false, err
	}
	if res.TokensCacheLeitura, err = mesclarInt64Opt("turno.tokens_cache_leitura", atual.TokensCacheLeitura, novo.TokensCacheLeitura, &mudou); err != nil {
		return atual, false, err
	}
	if res.TokensCacheEscrita, err = mesclarInt64Opt("turno.tokens_cache_escrita", atual.TokensCacheEscrita, novo.TokensCacheEscrita, &mudou); err != nil {
		return atual, false, err
	}
	if inferidoParaEfetivo {
		res.TemUsage = true
		res.ModoTokens = novo.ModoTokens
		res.ModoImplicito = novo.ModoImplicito
		res.CacheIncluido = novo.CacheIncluido
		res.CacheIncluidoImplicito = novo.CacheIncluidoImplicito
		res.AcumEntrada = novo.AcumEntrada
		res.AcumSaida = novo.AcumSaida
		res.AcumCacheLeitura = novo.AcumCacheLeitura
		res.AcumCacheEscrita = novo.AcumCacheEscrita
		mudou = true
	}
	return res, mudou, nil
}

// RegistrarConsumo grava um lote sanitizado de metadados de consumo na onda, de forma idempotente.
// Requer permissão de operação na onda (somente o dono). Em replay puro, não gera evento no diário.
func (s *Store) RegistrarConsumo(ctx context.Context, coord *Coordenador, ondaID int64, lote LoteConsumo) (ResultadoRegistroConsumo, error) {
	if ondaID <= 0 {
		return ResultadoRegistroConsumo{}, uso("onda_id inválido", "informe --onda com um id positivo")
	}
	if !contem(HarnessesConsumo, lote.Harness) {
		return ResultadoRegistroConsumo{}, uso("harness do lote inválido", "use "+strings.Join(HarnessesConsumo, ", "))
	}
	if len(lote.Eventos) > LimiteEventosPorLoteConsumo {
		return ResultadoRegistroConsumo{}, uso(fmt.Sprintf("lote excede o limite de %d eventos", LimiteEventosPorLoteConsumo), "particione a importação em lotes menores")
	}
	if len(lote.Turnos) > LimiteTurnosPorLoteConsumo {
		return ResultadoRegistroConsumo{}, uso(fmt.Sprintf("lote excede o limite de %d turnos", LimiteTurnosPorLoteConsumo), "particione a importação em lotes menores")
	}
	if len(lote.Eventos) == 0 && len(lote.Turnos) == 0 {
		return ResultadoRegistroConsumo{}, uso("lote vazio", "forneça ao menos um evento ou turno de consumo")
	}
	for i := range lote.Eventos {
		if err := validarEventoConsumo(&lote.Eventos[i]); err != nil {
			return ResultadoRegistroConsumo{}, err
		}
	}
	for i := range lote.Turnos {
		if err := validarTurnoConsumo(&lote.Turnos[i]); err != nil {
			return ResultadoRegistroConsumo{}, err
		}
	}

	res := ResultadoRegistroConsumo{OndaID: ondaID}
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		var coordOnda string
		var donoOnda *string
		if err := tx.QueryRowContext(ctx, `SELECT coordenador, dono_id FROM onda WHERE id = ?`, ondaID).Scan(&coordOnda, &donoOnda); err != nil {
			return err
		}
		agora := s.agora()

		// 1. Valida vínculos de US antes de gravar qualquer linha do lote.
		for i := range lote.Eventos {
			e := &lote.Eventos[i]
			if e.Projeto != nil && e.Ref != nil {
				c, err := comprovarVinculoUSOnda(ctx, tx, ondaID, *e.Projeto, *e.Ref, e.Ciclo)
				if err != nil {
					return err
				}
				e.Ciclo = &c
			}
		}
		for i := range lote.Turnos {
			t := &lote.Turnos[i]
			if t.Projeto != nil && t.Ref != nil {
				c, err := comprovarVinculoUSOnda(ctx, tx, ondaID, *t.Projeto, *t.Ref, t.Ciclo)
				if err != nil {
					return err
				}
				t.Ciclo = &c
			}
		}

		// 2. Verifica filhos de script contra pais presentes no lote inteiro (S2) ou no banco.
		chavesLote := map[string]bool{}
		for _, e := range lote.Eventos {
			if e.Origem == "coordenador" {
				chavesLote[e.SessaoHash+":"+e.ChaveEvento] = true
			}
		}

		type chaveTurnoSessao struct {
			sessaoHash string
			chaveTurno string
		}
		turnosParaReconciliar := map[chaveTurnoSessao]bool{}

		for i := range lote.Eventos {
			e := lote.Eventos[i]
			if e.ChaveTurno != nil {
				turnosParaReconciliar[chaveTurnoSessao{e.SessaoHash, *e.ChaveTurno}] = true
			}
			if e.Origem == "script_interno" {
				if e.PaiChave == nil {
					e.FilhoOrfao = true
				} else if chavesLote[e.SessaoHash+":"+*e.PaiChave] {
					e.FilhoOrfao = false
				} else {
					var temPai bool
					if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM consumo_ferramenta WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ? AND origem = 'coordenador')`,
						ondaID, e.SessaoHash, *e.PaiChave).Scan(&temPai); err != nil {
						return err
					}
					e.FilhoOrfao = !temPai
				}
			}

			// B5: impede reimportação da mesma (sessao_hash, chave_evento) em outra onda do mesmo dono.
			var outraOnda int64
			errDupOnda := tx.QueryRowContext(ctx, `SELECT c.onda_id FROM consumo_ferramenta c JOIN onda o ON o.id = c.onda_id
				WHERE c.sessao_hash = ? AND c.chave_evento = ? AND c.onda_id <> ? AND o.dono_id IS NOT DISTINCT FROM ? LIMIT 1`,
				e.SessaoHash, e.ChaveEvento, ondaID, donoOnda).Scan(&outraOnda)
			if errDupOnda == nil {
				return &output.Error{
					Code:     CodigoConflitoConsumo,
					Cause:    fmt.Sprintf("evento de consumo já registrado na onda #%d; reatribuição para a onda #%d recusada", outraOnda, ondaID),
					Recovery: "reimporte na onda original para preservar a identidade única do evento",
					Exit:     output.ExitConflict,
				}
			}
			if !semLinha(errDupOnda) {
				return errDupOnda
			}

			existente, idExistente, achou, err := lerEventoConsumoPorChave(ctx, tx, ondaID, e.SessaoHash, e.ChaveEvento)
			if err != nil {
				return err
			}
			if !achou {
				var novoID int64
				if err := tx.QueryRowContext(ctx, `INSERT INTO consumo_ferramenta
					(onda_id, projeto, ref, ciclo, rodada, sessao_hash, chave_evento, chave_turno, pai_chave,
					 harness, origem, fase, papel, papel_implicito, modelo, esforco, familia, ferramenta, subferramenta,
					 inicio_em, fim_em, duracao_ms, resultado, comandos_escritos, agrupada, curto_circuito,
					 espera_explicita, eh_execucao_teste, codigo_saida, sinal_erro_uso, erro_uso, consulta_ajuda, truncamento, leitura_repetida_sem_mudanca,
					 identidade_ambigua, filho_orfao, resultado_isolado, chars_resposta, resultado_final_chars, registrado_em, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
					RETURNING id`,
					ondaID, e.Projeto, e.Ref, e.Ciclo, e.Rodada, e.SessaoHash, e.ChaveEvento, e.ChaveTurno, e.PaiChave,
					e.Harness, e.Origem, e.Fase, e.Papel, e.PapelImplicito, e.Modelo, e.Esforco, e.Familia, e.Ferramenta, e.Subferramenta,
					e.InicioEm, e.FimEm, e.DuracaoMS, e.Resultado, e.ComandosEscritos, e.Agrupada, e.CurtoCircuito,
					e.EsperaExplicita, e.EhExecucaoTeste, e.CodigoSaida, e.SinalErroUso, e.ErroUso, e.ConsultaAjuda, e.Truncamento, e.LeituraRepetidaSemMudanca,
					e.IdentidadeAmbigua, e.FilhoOrfao, e.ResultadoIsolado, e.CharsResposta, e.ResultadoFinalChars, agora, agora).Scan(&novoID); err != nil {
					return err
				}
				if len(e.Fragmentos) > 0 {
					if _, _, err := reconciliarFragmentosEvento(ctx, tx, ondaID, novoID, e.SessaoHash, e.ChaveEvento, e.Fragmentos, e.ResultadoFinalChars, e.CharsResposta, agora); err != nil {
						return err
					}
				}
				res.Inseridos++
				// S2: se um pai coordenador chegou depois de filhos gravados como órfãos, reconcilia o vínculo.
				if e.Origem == "coordenador" {
					if _, err := tx.ExecContext(ctx, `UPDATE consumo_ferramenta SET filho_orfao = FALSE, atualizado_em = ?
						WHERE onda_id = ? AND sessao_hash = ? AND origem = 'script_interno' AND pai_chave = ? AND filho_orfao = TRUE`,
						agora, ondaID, e.SessaoHash, e.ChaveEvento); err != nil {
						return err
					}
				}
				continue
			}
			var qtdFrags int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM consumo_ferramenta_fragmento WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ?`,
				ondaID, e.SessaoHash, e.ChaveEvento).Scan(&qtdFrags); err != nil {
				return err
			}
			temFrags := qtdFrags > 0
			mesclado, mudou, err := mesclarEventoConsumo(existente, e, temFrags)
			if err != nil {
				return err
			}
			if mesclado.ChaveTurno != nil {
				turnosParaReconciliar[chaveTurnoSessao{mesclado.SessaoHash, *mesclado.ChaveTurno}] = true
			}
			mudouFrags := false
			if len(e.Fragmentos) > 0 || temFrags {
				var novoChars *int64
				novoChars, mudouFrags, err = reconciliarFragmentosEvento(ctx, tx, ondaID, idExistente, e.SessaoHash, e.ChaveEvento, e.Fragmentos, mesclado.ResultadoFinalChars, mesclado.CharsResposta, agora)
				if err != nil {
					return err
				}
				if novoChars != nil {
					if mesclado.CharsResposta == nil || *mesclado.CharsResposta != *novoChars {
						mesclado.CharsResposta = novoChars
						mudou = true
					}
				}
			}
			if !mudou && !mudouFrags {
				res.Duplicados++
				continue
			}
			if mudou {
				if _, err := tx.ExecContext(ctx, `UPDATE consumo_ferramenta
					SET projeto = ?, ref = ?, ciclo = ?, rodada = ?, chave_turno = ?, pai_chave = ?, fase = ?,
					    papel = ?, papel_implicito = ?,
					    modelo = ?, esforco = ?, familia = ?, ferramenta = ?, subferramenta = ?,
					    inicio_em = ?, fim_em = ?, duracao_ms = ?, resultado = ?,
					    comandos_escritos = ?, agrupada = ?, curto_circuito = ?, espera_explicita = ?,
					    eh_execucao_teste = ?, codigo_saida = ?, sinal_erro_uso = ?, consulta_ajuda = ?,
					    erro_uso = ?, truncamento = ?, leitura_repetida_sem_mudanca = ?,
					    filho_orfao = ?, resultado_isolado = ?, chars_resposta = ?, resultado_final_chars = ?, atualizado_em = ?
					WHERE id = ?`,
					mesclado.Projeto, mesclado.Ref, mesclado.Ciclo, mesclado.Rodada, mesclado.ChaveTurno, mesclado.PaiChave, mesclado.Fase,
					mesclado.Papel, mesclado.PapelImplicito,
					mesclado.Modelo, mesclado.Esforco, mesclado.Familia, mesclado.Ferramenta, mesclado.Subferramenta,
					mesclado.InicioEm, mesclado.FimEm, mesclado.DuracaoMS, mesclado.Resultado,
					mesclado.ComandosEscritos, mesclado.Agrupada, mesclado.CurtoCircuito, mesclado.EsperaExplicita,
					mesclado.EhExecucaoTeste, mesclado.CodigoSaida, mesclado.SinalErroUso, mesclado.ConsultaAjuda,
					mesclado.ErroUso, mesclado.Truncamento, mesclado.LeituraRepetidaSemMudanca,
					mesclado.FilhoOrfao, mesclado.ResultadoIsolado, mesclado.CharsResposta, mesclado.ResultadoFinalChars, agora, idExistente); err != nil {
					return err
				}
			}
			res.Completados++
		}

		// 3. Insere/mescla turnos de tokens (com recálculo determinístico de acumulados B9 e unicidade entre ondas B5).
		sessoesAcumParaRecalcular := map[string]bool{}

		for _, t := range lote.Turnos {
			turnosParaReconciliar[chaveTurnoSessao{t.SessaoHash, t.ChaveTurno}] = true
			var outraOnda int64
			errDupOnda := tx.QueryRowContext(ctx, `SELECT t.onda_id FROM consumo_turno_tokens t JOIN onda o ON o.id = t.onda_id
				WHERE t.sessao_hash = ? AND t.chave_turno = ? AND t.onda_id <> ? AND o.dono_id IS NOT DISTINCT FROM ? LIMIT 1`,
				t.SessaoHash, t.ChaveTurno, ondaID, donoOnda).Scan(&outraOnda)
			if errDupOnda == nil {
				return &output.Error{
					Code:     CodigoConflitoConsumo,
					Cause:    fmt.Sprintf("turno de tokens já registrado na onda #%d; reatribuição para a onda #%d recusada", outraOnda, ondaID),
					Recovery: "reimporte na onda original para preservar a identidade única do turno",
					Exit:     output.ExitConflict,
				}
			}
			if !semLinha(errDupOnda) {
				return errDupOnda
			}

			existente, idExistente, achou, err := lerTurnoConsumoPorChave(ctx, tx, ondaID, t.SessaoHash, t.ChaveTurno)
			if err != nil {
				return err
			}
			if !achou {
				if _, err := tx.ExecContext(ctx, `INSERT INTO consumo_turno_tokens
					(onda_id, projeto, ref, ciclo, sessao_hash, chave_turno, harness, fase, papel, papel_implicito, escopo_turno,
					 ferramenta, subferramenta, modelo, esforco, familia, ocorrido_em, ocorrido_em_inferido, tem_usage, modo_tokens, modo_implicito, ordem_incerta, cache_incluido, cache_incluido_implicito,
					 tokens_entrada, tokens_saida, tokens_cache_leitura, tokens_cache_escrita,
					 acum_entrada, acum_saida, acum_cache_leitura, acum_cache_escrita, registrado_em, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ondaID, t.Projeto, t.Ref, t.Ciclo, t.SessaoHash, t.ChaveTurno, t.Harness, t.Fase, t.Papel, t.PapelImplicito, t.EscopoTurno,
					t.Ferramenta, t.Subferramenta, t.Modelo, t.Esforco, t.Familia, t.OcorridoEm, t.OcorridoEmInferido, t.TemUsage, t.ModoTokens, t.ModoImplicito, false, t.CacheIncluido, t.CacheIncluidoImplicito,
					t.TokensEntrada, t.TokensSaida, t.TokensCacheLeitura, t.TokensCacheEscrita,
					t.AcumEntrada, t.AcumSaida, t.AcumCacheLeitura, t.AcumCacheEscrita, agora, agora); err != nil {
					return err
				}
				res.TurnosInseridos++
				if t.ModoTokens == "acumulado" && t.TemUsage {
					sessoesAcumParaRecalcular[t.SessaoHash] = true
				}
				continue
			}
			mesclado, mudou, err := MesclarTurnoConsumo(existente, t)
			if err != nil {
				return err
			}
			if !mudou {
				res.TurnosDuplicados++
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE consumo_turno_tokens
				SET projeto = ?, ref = ?, ciclo = ?, fase = ?, papel = ?, papel_implicito = ?, escopo_turno = ?, ferramenta = ?, subferramenta = ?,
				    modelo = ?, esforco = ?, familia = ?,
				    ocorrido_em = ?, ocorrido_em_inferido = ?, tem_usage = ?, modo_tokens = ?, modo_implicito = ?, cache_incluido = ?, cache_incluido_implicito = ?,
				    tokens_entrada = ?, tokens_saida = ?, tokens_cache_leitura = ?, tokens_cache_escrita = ?,
				    acum_entrada = ?, acum_saida = ?, acum_cache_leitura = ?, acum_cache_escrita = ?,
				    atualizado_em = ?
				WHERE id = ?`,
				mesclado.Projeto, mesclado.Ref, mesclado.Ciclo, mesclado.Fase, mesclado.Papel, mesclado.PapelImplicito, mesclado.EscopoTurno, mesclado.Ferramenta, mesclado.Subferramenta,
				mesclado.Modelo, mesclado.Esforco, mesclado.Familia,
				mesclado.OcorridoEm, mesclado.OcorridoEmInferido, mesclado.TemUsage, mesclado.ModoTokens, mesclado.ModoImplicito, mesclado.CacheIncluido, mesclado.CacheIncluidoImplicito,
				mesclado.TokensEntrada, mesclado.TokensSaida, mesclado.TokensCacheLeitura, mesclado.TokensCacheEscrita,
				mesclado.AcumEntrada, mesclado.AcumSaida, mesclado.AcumCacheLeitura, mesclado.AcumCacheEscrita,
				agora, idExistente); err != nil {
				return err
			}
			res.TurnosCompletados++
			if mesclado.ModoTokens == "acumulado" && mesclado.TemUsage {
				sessoesAcumParaRecalcular[t.SessaoHash] = true
			}
		}

		// 3a. P1/B8: deriva escopo e ferramenta de cada turno tocado a partir do conjunto persistido
		// de chamadas distintas vinculadas a (onda_id, sessao_hash, chave_turno).
		for tk := range turnosParaReconciliar {
			mudouEscopo, err := reconciliarEscopoTurno(ctx, tx, ondaID, tk.sessaoHash, tk.chaveTurno, agora)
			if err != nil {
				return err
			}
			if mudouEscopo {
				res.TurnosCompletados++
			}
		}

		// B9: recalcula deltas em ordem temporal para toda sessão que recebeu/completou turnos acumulados,
		// garantindo resultado determinístico sob ordem inversa, concorrência e complementação.
		for sessHash := range sessoesAcumParaRecalcular {
			if err := recalcularAcumuladosSessao(ctx, tx, ondaID, sessHash, agora); err != nil {
				return err
			}
		}

		// 4. Replay puro não gera novo evento no diário (Matriz #3).
		if res.Inseridos+res.Completados+res.TurnosInseridos+res.TurnosCompletados > 0 {
			autorNome := coordOnda
			if coord != nil && coord.Nome != "" {
				autorNome = coord.Nome
			}
			detalhe := map[string]any{
				"harness":            lote.Harness,
				"inseridos":          res.Inseridos,
				"completados":        res.Completados,
				"duplicados":         res.Duplicados,
				"turnos_inseridos":   res.TurnosInseridos,
				"turnos_completados": res.TurnosCompletados,
			}
			if err := s.registrar(ctx, tx, evento{
				coordenador: autorNome,
				ondaID:      ondaID,
				tipo:        "onda.consumo_importado",
				detalhe:     detalhe,
			}); err != nil {
				return err
			}
			res.DiarioRegistrado = true
		}
		return nil
	})
	return res, err
}

func lerEventoConsumoPorChave(ctx context.Context, q querier, ondaID int64, sessaoHash, chave string) (EventoConsumoFerramenta, int64, bool, error) {
	var id int64
	var e EventoConsumoFerramenta
	err := q.QueryRowContext(ctx, `SELECT id, projeto, ref, ciclo, rodada, sessao_hash, chave_evento, chave_turno, pai_chave,
		harness, origem, fase, papel, papel_implicito, modelo, esforco, familia, ferramenta, subferramenta,
		inicio_em, fim_em, duracao_ms, resultado, comandos_escritos, agrupada, curto_circuito,
		espera_explicita, eh_execucao_teste, codigo_saida, sinal_erro_uso, erro_uso, consulta_ajuda, truncamento, leitura_repetida_sem_mudanca,
		identidade_ambigua, filho_orfao, resultado_isolado, chars_resposta, resultado_final_chars
		FROM consumo_ferramenta WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ?`,
		ondaID, sessaoHash, chave).Scan(
		&id, &e.Projeto, &e.Ref, &e.Ciclo, &e.Rodada, &e.SessaoHash, &e.ChaveEvento, &e.ChaveTurno, &e.PaiChave,
		&e.Harness, &e.Origem, &e.Fase, &e.Papel, &e.PapelImplicito, &e.Modelo, &e.Esforco, &e.Familia, &e.Ferramenta, &e.Subferramenta,
		&e.InicioEm, &e.FimEm, &e.DuracaoMS, &e.Resultado, &e.ComandosEscritos, &e.Agrupada, &e.CurtoCircuito,
		&e.EsperaExplicita, &e.EhExecucaoTeste, &e.CodigoSaida, &e.SinalErroUso, &e.ErroUso, &e.ConsultaAjuda, &e.Truncamento, &e.LeituraRepetidaSemMudanca,
		&e.IdentidadeAmbigua, &e.FilhoOrfao, &e.ResultadoIsolado, &e.CharsResposta, &e.ResultadoFinalChars)
	if err == sql.ErrNoRows {
		return EventoConsumoFerramenta{}, 0, false, nil
	}
	if err != nil {
		return EventoConsumoFerramenta{}, 0, false, err
	}
	return e, id, true, nil
}

// reconciliarEscopoTurno deriva escopo_turno, ferramenta, subferramenta e US de um turno a partir
// do conjunto persistido de chamadas distintas vinculadas por (onda_id, sessao_hash, chave_turno) (P1/B8).
func reconciliarEscopoTurno(ctx context.Context, tx *tx, ondaID int64, sessaoHash, chaveTurno, agora string) (bool, error) {
	turno, idTurno, achou, err := lerTurnoConsumoPorChave(ctx, tx, ondaID, sessaoHash, chaveTurno)
	if err != nil || !achou {
		return false, err
	}
	type callVinculo struct {
		ferramenta     string
		subferramenta  *string
		projeto        *string
		ref            *int
		ciclo          *int
		inicioEm       *string
		papel          string
		papelImplicito bool
	}
	rows, err := tx.QueryContext(ctx, `SELECT ferramenta, subferramenta, projeto, ref, ciclo, inicio_em, papel, papel_implicito
		FROM consumo_ferramenta
		WHERE onda_id = ? AND sessao_hash = ? AND chave_turno = ? AND origem = 'coordenador'`,
		ondaID, sessaoHash, chaveTurno)
	if err != nil {
		return false, err
	}
	var calls []callVinculo
	for rows.Next() {
		var c callVinculo
		if err := rows.Scan(&c.ferramenta, &c.subferramenta, &c.projeto, &c.ref, &c.ciclo, &c.inicioEm, &c.papel, &c.papelImplicito); err != nil {
			rows.Close()
			return false, err
		}
		calls = append(calls, c)
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(calls) == 0 {
		return false, nil
	}

	usDistintas := map[string]bool{}
	papeisExplicitos := map[string]bool{}
	var minInicio *string
	for _, c := range calls {
		if c.projeto != nil && c.ref != nil {
			usDistintas[fmt.Sprintf("%s/%d", *c.projeto, *c.ref)] = true
		}
		if !c.papelImplicito && c.papel != "" {
			papeisExplicitos[c.papel] = true
		}
		if c.inicioEm != nil && (minInicio == nil || *c.inicioEm < *minInicio) {
			s := *c.inicioEm
			minInicio = &s
		}
	}

	novoEscopo := turno.EscopoTurno
	novaFerr := turno.Ferramenta
	novaSubf := turno.Subferramenta
	novoProj, novoRef, novoCiclo := turno.Projeto, turno.Ref, turno.Ciclo
	novoOcorrido := turno.OcorridoEm
	novoPapel := turno.Papel
	novoPapelImp := turno.PapelImplicito

	if len(calls) > 1 || len(usDistintas) > 1 {
		novoEscopo = "compartilhado"
		novaFerr = nil
		novaSubf = nil
		if len(usDistintas) > 1 {
			novoProj, novoRef, novoCiclo = nil, nil, nil
		}
	} else if turno.EscopoTurno == "unico" {
		f := calls[0].ferramenta
		novaFerr = &f
		novaSubf = calls[0].subferramenta
	}
	// P1/B8: recalcula horário inferido do conjunto de vínculos sem sobrescrever horário observado.
	if turno.OcorridoEmInferido && minInicio != nil {
		novoOcorrido = minInicio
	}
	// P3/B4: se o turno ainda tem papel implícito e há papel explícito unânime nas chamadas vinculadas, promove.
	if turno.PapelImplicito && len(papeisExplicitos) == 1 {
		for p := range papeisExplicitos {
			novoPapel = p
			novoPapelImp = false
		}
	}

	eqStrPtr := func(a, b *string) bool {
		if a == nil && b == nil {
			return true
		}
		if a == nil || b == nil {
			return false
		}
		return *a == *b
	}
	eqIntPtr := func(a, b *int) bool {
		if a == nil && b == nil {
			return true
		}
		if a == nil || b == nil {
			return false
		}
		return *a == *b
	}
	if novoEscopo == turno.EscopoTurno &&
		eqStrPtr(novaFerr, turno.Ferramenta) &&
		eqStrPtr(novaSubf, turno.Subferramenta) &&
		eqStrPtr(novoProj, turno.Projeto) &&
		eqIntPtr(novoRef, turno.Ref) &&
		eqIntPtr(novoCiclo, turno.Ciclo) &&
		eqStrPtr(novoOcorrido, turno.OcorridoEm) &&
		novoPapel == turno.Papel &&
		novoPapelImp == turno.PapelImplicito {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE consumo_turno_tokens
		SET escopo_turno = ?, ferramenta = ?, subferramenta = ?, projeto = ?, ref = ?, ciclo = ?, ocorrido_em = ?, papel = ?, papel_implicito = ?, atualizado_em = ?
		WHERE id = ?`,
		novoEscopo, novaFerr, novaSubf, novoProj, novoRef, novoCiclo, novoOcorrido, novoPapel, novoPapelImp, agora, idTurno); err != nil {
		return false, err
	}
	return true, nil
}

// reconciliarFragmentosEvento persiste e deduplica fragmentos por (onda_id, sessao_hash, chave_evento, chave_fragmento),
// rejeita divergências no mesmo fragmento e deriva chars_resposta agregado sem duplicar (P6/B3).
func reconciliarFragmentosEvento(
	ctx context.Context, tx *tx, ondaID, idEvento int64, sessaoHash, chaveEvento string,
	novos []FragmentoConsumoFerramenta, finalChars, charsAtual *int64, agora string,
) (*int64, bool, error) {
	mudouAlgo := false
	for _, fr := range novos {
		var idFrag int64
		var cur FragmentoConsumoFerramenta
		err := tx.QueryRowContext(ctx, `SELECT id, chave_fragmento, chars_resposta, fim_em, duracao_ms, codigo_saida, is_error, timeout, cancelada, truncado
			FROM consumo_ferramenta_fragmento
			WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ? AND chave_fragmento = ?`,
			ondaID, sessaoHash, chaveEvento, fr.ChaveFragmento).Scan(
			&idFrag, &cur.ChaveFragmento, &cur.CharsResposta, &cur.FimEm, &cur.DuracaoMS, &cur.CodigoSaida, &cur.IsError, &cur.Timeout, &cur.Cancelada, &cur.Truncado)
		if err == sql.ErrNoRows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO consumo_ferramenta_fragmento
				(onda_id, sessao_hash, chave_evento, chave_fragmento, chars_resposta, fim_em, duracao_ms, codigo_saida, is_error, timeout, cancelada, truncado, registrado_em, atualizado_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ondaID, sessaoHash, chaveEvento, fr.ChaveFragmento, fr.CharsResposta, fr.FimEm, fr.DuracaoMS, fr.CodigoSaida, fr.IsError, fr.Timeout, fr.Cancelada, fr.Truncado, agora, agora); err != nil {
				return nil, false, err
			}
			mudouAlgo = true
			continue
		}
		if err != nil {
			return nil, false, err
		}
		mudouFrag := false
		if cur.CharsResposta, err = mesclarInt64Opt("fragmento.chars_resposta", cur.CharsResposta, fr.CharsResposta, &mudouFrag); err != nil {
			return nil, false, err
		}
		if cur.FimEm, err = mesclarStrOpt("fragmento.fim_em", cur.FimEm, fr.FimEm, &mudouFrag); err != nil {
			return nil, false, err
		}
		if cur.DuracaoMS, err = mesclarInt64Opt("fragmento.duracao_ms", cur.DuracaoMS, fr.DuracaoMS, &mudouFrag); err != nil {
			return nil, false, err
		}
		if cur.CodigoSaida, err = mesclarIntOpt("fragmento.codigo_saida", cur.CodigoSaida, fr.CodigoSaida, &mudouFrag); err != nil {
			return nil, false, err
		}
		if cur.IsError != nil && fr.IsError != nil && *cur.IsError != *fr.IsError {
			return nil, false, conflitoConsumo("fragmento.is_error")
		}
		if cur.IsError == nil && fr.IsError != nil {
			cur.IsError = fr.IsError
			mudouFrag = true
		}
		if !cur.Timeout && fr.Timeout {
			cur.Timeout = true
			mudouFrag = true
		}
		if !cur.Cancelada && fr.Cancelada {
			cur.Cancelada = true
			mudouFrag = true
		}
		if !cur.Truncado && fr.Truncado {
			cur.Truncado = true
			mudouFrag = true
		}
		if mudouFrag {
			if _, err := tx.ExecContext(ctx, `UPDATE consumo_ferramenta_fragmento
				SET chars_resposta = ?, fim_em = ?, duracao_ms = ?, codigo_saida = ?, is_error = ?, timeout = ?, cancelada = ?, truncado = ?, atualizado_em = ?
				WHERE id = ?`,
				cur.CharsResposta, cur.FimEm, cur.DuracaoMS, cur.CodigoSaida, cur.IsError, cur.Timeout, cur.Cancelada, cur.Truncado, agora, idFrag); err != nil {
				return nil, false, err
			}
			mudouAlgo = true
		}
	}

	// Soma os fragmentos persistidos (deduplicados por chave_fragmento).
	var somaFrags int64
	var temFragChars bool
	rows, err := tx.QueryContext(ctx, `SELECT chars_resposta FROM consumo_ferramenta_fragmento
		WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ?`,
		ondaID, sessaoHash, chaveEvento)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var c *int64
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, false, err
		}
		if c != nil {
			somaFrags += *c
			temFragChars = true
		}
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	var resultadoChars *int64
	if temFragChars {
		s := somaFrags
		resultadoChars = &s
	}
	// P6/B3: o fato final confirmado é separado da soma parcial dos fragmentos.
	// Se a soma dos fragmentos exceder o final, há conflito real; caso contrário (parcial <= final),
	// o total confirmado pelo final é preservado sem reduzir nem somar duas vezes.
	if finalChars != nil {
		if temFragChars && somaFrags > *finalChars {
			return nil, false, conflitoConsumo("chars_resposta")
		}
		f := *finalChars
		resultadoChars = &f
	}
	if resultadoChars != nil && (charsAtual == nil || *charsAtual != *resultadoChars) {
		if _, err := tx.ExecContext(ctx, `UPDATE consumo_ferramenta SET chars_resposta = ?, atualizado_em = ? WHERE id = ?`,
			*resultadoChars, agora, idEvento); err != nil {
			return nil, false, err
		}
	}
	return resultadoChars, mudouAlgo, nil
}

func lerTurnoConsumoPorChave(ctx context.Context, q querier, ondaID int64, sessaoHash, chave string) (EventoConsumoTurno, int64, bool, error) {
	var id int64
	var t EventoConsumoTurno
	err := q.QueryRowContext(ctx, `SELECT id, projeto, ref, ciclo, sessao_hash, chave_turno,
		harness, fase, papel, papel_implicito, escopo_turno, ferramenta, subferramenta, modelo, esforco, familia, ocorrido_em, ocorrido_em_inferido,
		tem_usage, modo_tokens, modo_implicito, ordem_incerta, cache_incluido, cache_incluido_implicito, tokens_entrada, tokens_saida, tokens_cache_leitura, tokens_cache_escrita,
		acum_entrada, acum_saida, acum_cache_leitura, acum_cache_escrita
		FROM consumo_turno_tokens WHERE onda_id = ? AND sessao_hash = ? AND chave_turno = ?`,
		ondaID, sessaoHash, chave).Scan(
		&id, &t.Projeto, &t.Ref, &t.Ciclo, &t.SessaoHash, &t.ChaveTurno,
		&t.Harness, &t.Fase, &t.Papel, &t.PapelImplicito, &t.EscopoTurno, &t.Ferramenta, &t.Subferramenta, &t.Modelo, &t.Esforco, &t.Familia, &t.OcorridoEm, &t.OcorridoEmInferido,
		&t.TemUsage, &t.ModoTokens, &t.ModoImplicito, &t.OrdemIncerta, &t.CacheIncluido, &t.CacheIncluidoImplicito, &t.TokensEntrada, &t.TokensSaida, &t.TokensCacheLeitura, &t.TokensCacheEscrita,
		&t.AcumEntrada, &t.AcumSaida, &t.AcumCacheLeitura, &t.AcumCacheEscrita)
	if err == sql.ErrNoRows {
		return EventoConsumoTurno{}, 0, false, nil
	}
	if err != nil {
		return EventoConsumoTurno{}, 0, false, err
	}
	return t, id, true, nil
}

// recalcularAcumuladosSessao recalcula deterministicamente os deltas e a incerteza de ordem
// de todos os turnos em modo "acumulado" de (ondaID, sessaoHash) ANTES de qualquer filtro (P2/B9).
func recalcularAcumuladosSessao(ctx context.Context, tx *tx, ondaID int64, sessaoHash, agora string) error {
	type rowAcum struct {
		id                  int64
		ocorridoEm          *string
		ordemIncerta        bool
		in, out, cl, ce     *int64
		aIn, aOut, aCL, aCE *int64
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, ocorrido_em, ordem_incerta, tokens_entrada, tokens_saida, tokens_cache_leitura, tokens_cache_escrita,
		acum_entrada, acum_saida, acum_cache_leitura, acum_cache_escrita
		FROM consumo_turno_tokens
		WHERE onda_id = ? AND sessao_hash = ? AND modo_tokens = 'acumulado' AND tem_usage = TRUE
		ORDER BY COALESCE(ocorrido_em, '9999-12-31T23:59:59.999999999Z') ASC, chave_turno ASC`,
		ondaID, sessaoHash)
	if err != nil {
		return err
	}
	var lista []rowAcum
	for rows.Next() {
		var r rowAcum
		if err := rows.Scan(&r.id, &r.ocorridoEm, &r.ordemIncerta, &r.in, &r.out, &r.cl, &r.ce, &r.aIn, &r.aOut, &r.aCL, &r.aCE); err != nil {
			rows.Close()
			return err
		}
		lista = append(lista, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// P2/B9: deriva incerteza de ordem sobre toda a sessão antes de qualquer filtro.
	// Se há 2+ turnos acumulados e algum não tem timestamp, toda a sequência tem ordem incerta;
	// se há empate de timestamp entre 2+ turnos, todos os turnos empatados e os sucessores dependentes
	// ficam marcados com ordem_incerta = TRUE.
	contTS := map[string]int{}
	temSemTS := false
	for _, r := range lista {
		if r.ocorridoEm == nil {
			temSemTS = true
		} else {
			contTS[*r.ocorridoEm]++
		}
	}
	sessaoTodaIncerta := len(lista) >= 2 && temSemTS
	eqOpt := func(a, b *int64) bool {
		if a == nil && b == nil {
			return true
		}
		if a == nil || b == nil {
			return false
		}
		return *a == *b
	}
	calcDelta := func(cur *int64, prev **int64) *int64 {
		if cur == nil {
			return nil
		}
		v := *cur
		var d int64
		if *prev == nil || v < **prev {
			d = v
		} else {
			d = v - **prev
		}
		pv := v
		*prev = &pv
		return &d
	}
	var pIn, pOut, pCL, pCE *int64
	viuEmpate := false
	for _, r := range lista {
		nIn := calcDelta(r.aIn, &pIn)
		nOut := calcDelta(r.aOut, &pOut)
		nCL := calcDelta(r.aCL, &pCL)
		nCE := calcDelta(r.aCE, &pCE)
		if r.ocorridoEm != nil && contTS[*r.ocorridoEm] >= 2 {
			viuEmpate = true
		}
		novaIncerta := sessaoTodaIncerta || viuEmpate || (len(lista) == 1 && r.ocorridoEm == nil)
		if eqOpt(r.in, nIn) && eqOpt(r.out, nOut) && eqOpt(r.cl, nCL) && eqOpt(r.ce, nCE) && r.ordemIncerta == novaIncerta {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE consumo_turno_tokens
			SET tokens_entrada = ?, tokens_saida = ?, tokens_cache_leitura = ?, tokens_cache_escrita = ?, ordem_incerta = ?, atualizado_em = ?
			WHERE id = ?`,
			nIn, nOut, nCL, nCE, novaIncerta, agora, r.id); err != nil {
			return err
		}
	}
	return nil
}

// --- Operações de intervalo em precisão nativa (Matriz #4) ---

func fundirIntervalos(ivs []intervalo) []intervalo {
	var validos []intervalo
	for _, iv := range ivs {
		if !iv.fim.Before(iv.inicio) {
			validos = append(validos, iv)
		}
	}
	if len(validos) == 0 {
		return nil
	}
	sort.Slice(validos, func(i, j int) bool {
		if !validos[i].inicio.Equal(validos[j].inicio) {
			return validos[i].inicio.Before(validos[j].inicio)
		}
		return validos[i].fim.Before(validos[j].fim)
	})
	out := []intervalo{validos[0]}
	for _, iv := range validos[1:] {
		last := &out[len(out)-1]
		if !iv.inicio.After(last.fim) {
			if iv.fim.After(last.fim) {
				last.fim = iv.fim
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

func duracaoIntervalosMS(ivs []intervalo) *int64 {
	fundidos := fundirIntervalos(ivs)
	if len(fundidos) == 0 {
		return nil
	}
	var total time.Duration
	for _, iv := range fundidos {
		total += iv.fim.Sub(iv.inicio)
	}
	ms := total.Milliseconds()
	return &ms
}

func subtrairIntervalos(base, retirar []intervalo) []intervalo {
	b := fundirIntervalos(base)
	if len(b) == 0 {
		return nil
	}
	r := fundirIntervalos(retirar)
	if len(r) == 0 {
		return b
	}
	var out []intervalo
	j := 0
	for _, iv := range b {
		curIni := iv.inicio
		for j < len(r) && !r[j].fim.After(curIni) {
			j++
		}
		k := j
		for k < len(r) && r[k].inicio.Before(iv.fim) {
			if r[k].inicio.After(curIni) {
				out = append(out, intervalo{inicio: curIni, fim: r[k].inicio})
			}
			if r[k].fim.After(curIni) {
				curIni = r[k].fim
			}
			if !curIni.Before(iv.fim) {
				break
			}
			k++
		}
		if curIni.Before(iv.fim) {
			out = append(out, intervalo{inicio: curIni, fim: iv.fim})
		}
	}
	return out
}

func intersecaoIntervalos(a, b []intervalo) []intervalo {
	fa := fundirIntervalos(a)
	fb := fundirIntervalos(b)
	var out []intervalo
	i, j := 0, 0
	for i < len(fa) && j < len(fb) {
		ini := fa[i].inicio
		if fb[j].inicio.After(ini) {
			ini = fb[j].inicio
		}
		fim := fa[i].fim
		if fb[j].fim.Before(fim) {
			fim = fb[j].fim
		}
		if fim.After(ini) {
			out = append(out, intervalo{inicio: ini, fim: fim})
		}
		if fa[i].fim.Before(fb[j].fim) {
			i++
		} else {
			j++
		}
	}
	return out
}

func recortarIntervalo(iv intervalo, deT, ateT *time.Time) (intervalo, bool) {
	ini, fim := iv.inicio, iv.fim
	if fim.Before(ini) {
		return intervalo{}, false
	}
	// B6: janela semiaberta [de, ate); intervalos com duração exigem interseção positiva após o corte.
	if deT != nil && !fim.After(*deT) {
		if iv.fim.After(iv.inicio) || fim.Before(*deT) {
			return intervalo{}, false
		}
	}
	if ateT != nil && !ini.Before(*ateT) {
		return intervalo{}, false
	}
	if deT != nil && ini.Before(*deT) {
		ini = *deT
	}
	if ateT != nil && fim.After(*ateT) {
		fim = *ateT
	}
	if fim.Before(ini) {
		return intervalo{}, false
	}
	if iv.fim.After(iv.inicio) && !fim.After(ini) {
		return intervalo{}, false
	}
	return intervalo{inicio: ini, fim: fim}, true
}

func msParaSegOpt(ms *int64) *int64 {
	if ms == nil {
		return nil
	}
	s := *ms / 1000
	return &s
}

// parseLimitePeriodoConsumo retorna limite em formatoInstanteFixo e time.Time UTC.
// Para YYYY-MM-DD em --ate, devolve o início do dia seguinte (exclusivo) para manter janela semiaberta [de, ate).
func parseLimitePeriodoConsumo(nome, s string, fimDoDia bool) (string, *time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		u := t.UTC()
		return u.Format(formatoInstanteFixo), &u, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		if fimDoDia {
			t = t.Add(24 * time.Hour)
		}
		u := t.UTC()
		return u.Format(formatoInstanteFixo), &u, nil
	}
	return "", nil, uso(fmt.Sprintf("%s %q inválido", nome, s), "use YYYY-MM-DD ou RFC 3339 UTC")
}

// ConsultarConsumo agrega consumo de ferramentas, tokens, intervalos ocupado/espera e qualidade
// respeitando visibilidade por usuário em cada fonte (US #57) e reaproveitando telemetria (#87, #144, #145).
func (s *Store) ConsultarConsumo(ctx context.Context, coord *Coordenador, f FiltroConsumo) (RelatorioConsumo, error) {
	if f.Fase != "" && !contem(FasesConsumo, f.Fase) {
		return RelatorioConsumo{}, uso("fase inválida", "use "+strings.Join(FasesConsumo, ", "))
	}
	if f.Papel != "" && !contem(PapeisConsumo, f.Papel) {
		return RelatorioConsumo{}, uso("papel inválido", "use "+strings.Join(PapeisConsumo, ", "))
	}
	if f.Ferramenta != "" && !contem(FerramentasConsumo, f.Ferramenta) {
		return RelatorioConsumo{}, uso("ferramenta inválida", "use "+strings.Join(FerramentasConsumo, ", "))
	}
	deStr, deT, err := parseLimitePeriodoConsumo("--de", f.De, false)
	if err != nil {
		return RelatorioConsumo{}, err
	}
	ateStr, ateT, err := parseLimitePeriodoConsumo("--ate", f.Ate, true)
	if err != nil {
		return RelatorioConsumo{}, err
	}

	out := RelatorioConsumo{
		Filtro:        f,
		OndaIDs:       []int64{},
		Autorizacoes:  []string{},
		USChaves:      []string{},
		Fases:         []string{},
		PorFase:       []QuebraConsumo{},
		PorPapel:      []QuebraConsumo{},
		PorModelo:     []QuebraConsumo{},
		PorFerramenta: []QuebraConsumo{},
		PorUS:         []QuebraConsumo{},
		Resumo: ResumoConsumo{
			PorResultado: map[string]int{},
		},
	}

	type linhaConsumo struct {
		ondaID int64
		autAte string
		ev     EventoConsumoFerramenta
	}
	var linhas []linhaConsumo
	var turnos []EventoConsumoTurno
	var ivOcupadoCross, ivEsperaCross []intervalo
	var ivOcupadoGlobal []intervalo
	var telEventos []EventoTelemetria
	var ciIntervalos []intervalo
	var obsCISemCiclo int
	var revisoes []RevisaoRodada
	var achados []AchadoRevisao
	var retomadas []RetomadaTentativa
	type ctrlRev struct {
		projeto, sha, familia string
		ref, ciclo, rodada    int
		papel                 string
		conferido, diverg     bool
		excecaoFamilia        bool
	}
	var controles []ctrlRev

	err = s.ler(ctx, func(tx *tx) error {
		if f.OndaID != 0 {
			if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
				return err
			}
		}
		var alvoUS *usAlvo
		if f.US != nil {
			a, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			alvoUS = &a
		}
		filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")
		donoRec, restritoRec := recorte(ctx)

		// 1. Eventos de consumo de ferramentas (comparação temporal real via timestamptz B6).
		var w []string
		var a []any
		if f.OndaID != 0 {
			w, a = append(w, "c.onda_id = ?"), append(a, f.OndaID)
		}
		if f.Projeto != "" {
			w, a = append(w, "c.projeto = ?"), append(a, f.Projeto)
		}
		if alvoUS != nil {
			w, a = append(w, "c.projeto = ? AND c.ref = ?"), append(a, alvoUS.Projeto, alvoUS.Ref)
		}
		if f.Fase != "" {
			w, a = append(w, "c.fase = ?"), append(a, f.Fase)
		}
		if f.Papel != "" {
			w, a = append(w, "c.papel = ?"), append(a, f.Papel)
		}
		if f.Modelo != "" {
			w, a = append(w, "c.modelo = ?"), append(a, f.Modelo)
		}
		if f.Familia != "" {
			w, a = append(w, "c.familia = ?"), append(a, strings.ToLower(f.Familia))
		}
		if f.Ferramenta != "" {
			w, a = append(w, "c.ferramenta = ?"), append(a, f.Ferramenta)
		}
		if f.Subferramenta != "" {
			w, a = append(w, "c.subferramenta = ?"), append(a, f.Subferramenta)
		}
		if deStr != "" {
			// B6: atribuição única de contador discreto pela âncora [de, ate) evita dupla contagem em janelas adjacentes.
			w, a = append(w, "CAST(COALESCE(c.inicio_em, c.fim_em, c.registrado_em) AS timestamptz) >= CAST(? AS timestamptz)"), append(a, deStr)
		}
		if ateStr != "" {
			w, a = append(w, "CAST(COALESCE(c.inicio_em, c.fim_em, c.registrado_em) AS timestamptz) < CAST(? AS timestamptz)"), append(a, ateStr)
		}

		q := `SELECT c.onda_id, o.autorizacao_ate,
			c.projeto, c.ref, c.ciclo, c.rodada, c.sessao_hash, c.chave_evento, c.pai_chave,
			c.harness, c.origem, c.fase, c.papel, c.modelo, c.esforco, c.familia, c.ferramenta, c.subferramenta,
			c.inicio_em, c.fim_em, c.duracao_ms, c.resultado, c.comandos_escritos, c.agrupada, c.curto_circuito,
			c.espera_explicita, c.erro_uso, c.consulta_ajuda, c.truncamento, c.leitura_repetida_sem_mudanca,
			c.identidade_ambigua, c.filho_orfao, c.resultado_isolado, c.chars_resposta
			FROM consumo_ferramenta c
			JOIN onda o ON o.id = c.onda_id
			LEFT JOIN us u ON u.projeto = c.projeto AND u.ref = c.ref
			LEFT JOIN onda ou ON ou.id = u.onda_id
			WHERE 1=1` + filtroDono
		argsQ := append([]any{}, argsDono...)
		if restritoRec {
			q += ` AND (c.projeto IS NULL OR ou.dono_id = ?)`
			argsQ = append(argsQ, donoRec)
		}
		if len(w) > 0 {
			q += " AND " + strings.Join(w, " AND ")
			argsQ = append(argsQ, a...)
		}
		q += " ORDER BY COALESCE(c.inicio_em, c.registrado_em), c.id"
		rows, err := tx.QueryContext(ctx, q, argsQ...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var lc linhaConsumo
			if err := rows.Scan(
				&lc.ondaID, &lc.autAte,
				&lc.ev.Projeto, &lc.ev.Ref, &lc.ev.Ciclo, &lc.ev.Rodada, &lc.ev.SessaoHash, &lc.ev.ChaveEvento, &lc.ev.PaiChave,
				&lc.ev.Harness, &lc.ev.Origem, &lc.ev.Fase, &lc.ev.Papel, &lc.ev.Modelo, &lc.ev.Esforco, &lc.ev.Familia, &lc.ev.Ferramenta, &lc.ev.Subferramenta,
				&lc.ev.InicioEm, &lc.ev.FimEm, &lc.ev.DuracaoMS, &lc.ev.Resultado, &lc.ev.ComandosEscritos, &lc.ev.Agrupada, &lc.ev.CurtoCircuito,
				&lc.ev.EsperaExplicita, &lc.ev.ErroUso, &lc.ev.ConsultaAjuda, &lc.ev.Truncamento, &lc.ev.LeituraRepetidaSemMudanca,
				&lc.ev.IdentidadeAmbigua, &lc.ev.FilhoOrfao, &lc.ev.ResultadoIsolado, &lc.ev.CharsResposta,
			); err != nil {
				rows.Close()
				return err
			}
			linhas = append(linhas, lc)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// 1a. P5/B6: forma primeiro a população visível de ondas e intervalos, incluindo os que
		// atravessam --de (inicio_em < de && fim_em > de) sem começar na janela.
		ondaSet := map[int64]bool{}
		if f.OndaID != 0 {
			ondaSet[f.OndaID] = true
		}
		for _, lc := range linhas {
			ondaSet[lc.ondaID] = true
		}

		if deStr != "" {
			var wCross []string
			var aCross []any
			if f.OndaID != 0 {
				wCross, aCross = append(wCross, "c.onda_id = ?"), append(aCross, f.OndaID)
			}
			if f.Projeto != "" {
				wCross, aCross = append(wCross, "c.projeto = ?"), append(aCross, f.Projeto)
			}
			if alvoUS != nil {
				wCross, aCross = append(wCross, "c.projeto = ? AND c.ref = ?"), append(aCross, alvoUS.Projeto, alvoUS.Ref)
			}
			if f.Fase != "" {
				wCross, aCross = append(wCross, "c.fase = ?"), append(aCross, f.Fase)
			}
			if f.Papel != "" {
				wCross, aCross = append(wCross, "c.papel = ?"), append(aCross, f.Papel)
			}
			if f.Modelo != "" {
				wCross, aCross = append(wCross, "c.modelo = ?"), append(aCross, f.Modelo)
			}
			if f.Familia != "" {
				wCross, aCross = append(wCross, "c.familia = ?"), append(aCross, strings.ToLower(f.Familia))
			}
			if f.Ferramenta != "" {
				wCross, aCross = append(wCross, "c.ferramenta = ?"), append(aCross, f.Ferramenta)
			}
			if f.Subferramenta != "" {
				wCross, aCross = append(wCross, "c.subferramenta = ?"), append(aCross, f.Subferramenta)
			}
			qCross := `SELECT c.onda_id, c.inicio_em, c.fim_em, c.espera_explicita
				FROM consumo_ferramenta c
				JOIN onda o ON o.id = c.onda_id
				LEFT JOIN us u ON u.projeto = c.projeto AND u.ref = c.ref
				LEFT JOIN onda ou ON ou.id = u.onda_id
				WHERE c.origem = 'coordenador' AND c.inicio_em IS NOT NULL AND c.fim_em IS NOT NULL
				  AND CAST(c.inicio_em AS timestamptz) < CAST(? AS timestamptz)
				  AND CAST(c.fim_em AS timestamptz) > CAST(? AS timestamptz)` + filtroDono
			argsCross := append([]any{deStr, deStr}, argsDono...)
			if restritoRec {
				qCross += ` AND (c.projeto IS NULL OR ou.dono_id = ?)`
				argsCross = append(argsCross, donoRec)
			}
			if len(wCross) > 0 {
				qCross += " AND " + strings.Join(wCross, " AND ")
				argsCross = append(argsCross, aCross...)
			}
			crows, err := tx.QueryContext(ctx, qCross, argsCross...)
			if err != nil {
				return err
			}
			for crows.Next() {
				var oidCross int64
				var iniS, fimS string
				var esp bool
				if err := crows.Scan(&oidCross, &iniS, &fimS, &esp); err != nil {
					crows.Close()
					return err
				}
				t1, err1 := time.Parse(time.RFC3339Nano, iniS)
				t2, err2 := time.Parse(time.RFC3339Nano, fimS)
				if err1 == nil && err2 == nil {
					if iv, ok := recortarIntervalo(intervalo{inicio: t1.UTC(), fim: t2.UTC()}, deT, ateT); ok {
						ondaSet[oidCross] = true
						if esp {
							ivEsperaCross = append(ivEsperaCross, iv)
						} else {
							ivOcupadoCross = append(ivOcupadoCross, iv)
						}
					}
				}
			}
			crows.Close()
			if err := crows.Err(); err != nil {
				return err
			}
		}

		// 1b. Atividade simultânea do coordenador nas ondas visíveis (incluindo travessias) — B1/P5: aplica o MESMO recorte de dono atual da US!
		if len(ondaSet) > 0 {
			for oid := range ondaSet {
				qGlob := `SELECT c.inicio_em, c.fim_em
					FROM consumo_ferramenta c
					JOIN onda o ON o.id = c.onda_id
					LEFT JOIN us u ON u.projeto = c.projeto AND u.ref = c.ref
					LEFT JOIN onda ou ON ou.id = u.onda_id
					WHERE c.onda_id = ? AND c.origem = 'coordenador' AND c.espera_explicita = FALSE
					  AND c.inicio_em IS NOT NULL AND c.fim_em IS NOT NULL` + filtroDono
				argsGlob := append([]any{oid}, argsDono...)
				if restritoRec {
					qGlob += ` AND (c.projeto IS NULL OR ou.dono_id = ?)`
					argsGlob = append(argsGlob, donoRec)
				}
				grows, err := tx.QueryContext(ctx, qGlob, argsGlob...)
				if err != nil {
					return err
				}
				for grows.Next() {
					var iniS, fimS string
					if err := grows.Scan(&iniS, &fimS); err != nil {
						grows.Close()
						return err
					}
					t1, err1 := time.Parse(time.RFC3339Nano, iniS)
					t2, err2 := time.Parse(time.RFC3339Nano, fimS)
					if err1 == nil && err2 == nil {
						if iv, ok := recortarIntervalo(intervalo{inicio: t1.UTC(), fim: t2.UTC()}, deT, ateT); ok {
							ivOcupadoGlobal = append(ivOcupadoGlobal, iv)
						}
					}
				}
				grows.Close()
				if err := grows.Err(); err != nil {
					return err
				}
			}
		}

		// 2. Turnos de tokens (B6: timestamptz semiaberto; B8: filtro por ferramenta só inclui turnos unicos daquela ferramenta!).
		var wt []string
		var at []any
		if f.OndaID != 0 {
			wt, at = append(wt, "t.onda_id = ?"), append(at, f.OndaID)
		}
		if f.Projeto != "" {
			wt, at = append(wt, "t.projeto = ?"), append(at, f.Projeto)
		}
		if alvoUS != nil {
			wt, at = append(wt, "t.projeto = ? AND t.ref = ?"), append(at, alvoUS.Projeto, alvoUS.Ref)
		}
		if f.Fase != "" {
			wt, at = append(wt, "t.fase = ?"), append(at, f.Fase)
		}
		if f.Papel != "" {
			wt, at = append(wt, "t.papel = ?"), append(at, f.Papel)
		}
		if f.Modelo != "" {
			wt, at = append(wt, "t.modelo = ?"), append(at, f.Modelo)
		}
		if f.Familia != "" {
			wt, at = append(wt, "t.familia = ?"), append(at, strings.ToLower(f.Familia))
		}
		if f.Ferramenta != "" {
			wt, at = append(wt, "t.escopo_turno = 'unico' AND t.ferramenta = ?"), append(at, f.Ferramenta)
		}
		if f.Subferramenta != "" {
			wt, at = append(wt, "t.escopo_turno = 'unico' AND t.subferramenta = ?"), append(at, f.Subferramenta)
		}
		if deStr != "" {
			wt, at = append(wt, "CAST(COALESCE(t.ocorrido_em, t.registrado_em) AS timestamptz) >= CAST(? AS timestamptz)"), append(at, deStr)
		}
		if ateStr != "" {
			wt, at = append(wt, "CAST(COALESCE(t.ocorrido_em, t.registrado_em) AS timestamptz) < CAST(? AS timestamptz)"), append(at, ateStr)
		}
		qt := `SELECT t.projeto, t.ref, t.ciclo, t.sessao_hash, t.chave_turno,
			t.harness, t.fase, t.papel, t.escopo_turno, t.ferramenta, t.subferramenta,
			t.modelo, t.esforco, t.familia, t.ocorrido_em,
			t.tem_usage, t.modo_tokens, t.modo_implicito, t.ordem_incerta, t.cache_incluido,
			t.tokens_entrada, t.tokens_saida, t.tokens_cache_leitura, t.tokens_cache_escrita
			FROM consumo_turno_tokens t
			JOIN onda o ON o.id = t.onda_id
			LEFT JOIN us u ON u.projeto = t.projeto AND u.ref = t.ref
			LEFT JOIN onda ou ON ou.id = u.onda_id
			WHERE 1=1` + filtroDono
		argsT := append([]any{}, argsDono...)
		if restritoRec {
			qt += ` AND (t.projeto IS NULL OR ou.dono_id = ?)`
			argsT = append(argsT, donoRec)
		}
		if len(wt) > 0 {
			qt += " AND " + strings.Join(wt, " AND ")
			argsT = append(argsT, at...)
		}
		qt += " ORDER BY COALESCE(t.ocorrido_em, t.registrado_em), t.id"
		trows, err := tx.QueryContext(ctx, qt, argsT...)
		if err != nil {
			return err
		}
		for trows.Next() {
			var tr EventoConsumoTurno
			if err := trows.Scan(
				&tr.Projeto, &tr.Ref, &tr.Ciclo, &tr.SessaoHash, &tr.ChaveTurno,
				&tr.Harness, &tr.Fase, &tr.Papel, &tr.EscopoTurno, &tr.Ferramenta, &tr.Subferramenta,
				&tr.Modelo, &tr.Esforco, &tr.Familia, &tr.OcorridoEm,
				&tr.TemUsage, &tr.ModoTokens, &tr.ModoImplicito, &tr.OrdemIncerta, &tr.CacheIncluido,
				&tr.TokensEntrada, &tr.TokensSaida, &tr.TokensCacheLeitura, &tr.TokensCacheEscrita,
			); err != nil {
				trows.Close()
				return err
			}
			turnos = append(turnos, tr)
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return err
		}

		// 3. Telemetria (#87/#145): pareada por (onda_id, US, ciclo, rodada, referencia) antes de cortar janela (B7).
		montarFiltroFonte := func(aliasOnda, aliasProj, aliasRef string) (string, []any) {
			var wf []string
			var af []any
			if f.OndaID != 0 {
				wf, af = append(wf, aliasOnda+" = ?"), append(af, f.OndaID)
			}
			if f.Projeto != "" {
				wf, af = append(wf, aliasProj+" = ?"), append(af, f.Projeto)
			}
			if alvoUS != nil {
				wf, af = append(wf, aliasProj+" = ? AND "+aliasRef+" = ?"), append(af, alvoUS.Projeto, alvoUS.Ref)
			}
			if len(wf) == 0 {
				return "", nil
			}
			return " AND " + strings.Join(wf, " AND "), af
		}

		cTel, aTel := montarFiltroFonte("t.onda_id", "t.projeto", "t.ref")
		qTel := `SELECT t.id, t.projeto, t.ref, t.onda_id, t.ciclo, t.rodada, t.tipo, t.chave, t.origem_em, t.observado_em,
			t.papel, t.modelo, t.esforco, t.familia, t.sha, t.referencia, t.causa, t.observacao
			FROM telemetria_evento t
			JOIN us u ON u.projeto = t.projeto AND u.ref = t.ref
			JOIN onda o ON o.id = u.onda_id
			WHERE 1=1` + filtroDono + cTel + ` ORDER BY t.onda_id, t.projeto, t.ref, t.ciclo, COALESCE(t.origem_em, t.observado_em), t.id`
		telRows, err := tx.QueryContext(ctx, qTel, append(append([]any{}, argsDono...), aTel...)...)
		if err != nil {
			return err
		}
		for telRows.Next() {
			ev, err := scanTelemetria(telRows.Scan)
			if err != nil {
				telRows.Close()
				return err
			}
			telEventos = append(telEventos, ev)
		}
		telRows.Close()
		if err := telRows.Err(); err != nil {
			return err
		}

		// 4. CI (#143/#144).
		cCI, aCI := montarFiltroFonte("COALESCE(ci.onda_id, a.onda_id, u.onda_id)", "u.projeto", "u.ref")
		qCI := `SELECT DISTINCT ci.id, ci.us_ciclo,
			COALESCE(ci.pipeline_criada_em, ci.primeira_observacao_em),
			COALESCE(ci.pipeline_finalizada_em, ci.termino_em, '')
			FROM ci_observacao ci
			LEFT JOIN ci_assinatura a ON a.dono_id = ci.dono_id AND a.maquina_id = ci.maquina_id
				AND a.forja = ci.forja AND a.instancia = ci.instancia
				AND a.projeto = ci.projeto AND a.mr_iid = ci.mr_iid
				AND a.us_projeto IS NOT NULL AND a.us_ref IS NOT NULL
			LEFT JOIN mr m ON m.url = ci.mr_url
			JOIN us u ON u.projeto = COALESCE(ci.us_projeto, a.us_projeto, m.projeto)
				AND u.ref = COALESCE(ci.us_ref, a.us_ref, m.ref)
			JOIN onda o ON o.id = u.onda_id
			WHERE 1=1` + filtroDono + cCI
		ciRows, err := tx.QueryContext(ctx, qCI, append(append([]any{}, argsDono...), aCI...)...)
		if err != nil {
			return err
		}
		for ciRows.Next() {
			var id int64
			var cicloNull sql.NullInt64
			var iniS, fimS string
			if err := ciRows.Scan(&id, &cicloNull, &iniS, &fimS); err != nil {
				ciRows.Close()
				return err
			}
			if fimS == "" {
				continue
			}
			if !cicloNull.Valid || cicloNull.Int64 <= 0 {
				obsCISemCiclo++
				continue
			}
			t1, err1 := time.Parse(time.RFC3339Nano, iniS)
			t2, err2 := time.Parse(time.RFC3339Nano, fimS)
			if err1 == nil && err2 == nil {
				if iv, ok := recortarIntervalo(intervalo{inicio: t1.UTC(), fim: t2.UTC()}, deT, ateT); ok {
					ciIntervalos = append(ciIntervalos, iv)
				}
			}
		}
		ciRows.Close()
		if err := ciRows.Err(); err != nil {
			return err
		}

		// 5. Revisões, achados, retomadas e controles de despacho (#87, #144, #145).
		cRev, aRev := montarFiltroFonte("r.onda_id", "r.projeto", "r.ref")
		qRev := `SELECT ` + s.colsRevisaoSQL("r.") + `
			FROM revisao_rodada r JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref JOIN onda o ON o.id = u.onda_id
			WHERE 1=1` + filtroDono + cRev + ` ORDER BY r.registrada_em, r.id`
		rrows, err := tx.QueryContext(ctx, qRev, append(append([]any{}, argsDono...), aRev...)...)
		if err != nil {
			return err
		}
		for rrows.Next() {
			r, err := scanRevisao(rrows.Scan)
			if err != nil {
				rrows.Close()
				return err
			}
			revisoes = append(revisoes, r)
		}
		rrows.Close()
		if err := rrows.Err(); err != nil {
			return err
		}

		if s.ultima >= 25 {
			cAch, aAch := montarFiltroFonte("a.onda_id", "a.projeto", "a.ref")
			qAch := `SELECT a.id, a.projeto, a.ref, a.onda_id, a.ciclo, a.rodada,
				a.pr_url, a.classe_causa, a.severidade, a.variante,
				a.sha, a.modelo, a.esforco, a.familia, a.regressao, a.falso_aceite, a.evidencia, a.registrado_em
				FROM revisao_achado a JOIN us u ON u.projeto = a.projeto AND u.ref = a.ref JOIN onda o ON o.id = u.onda_id
				WHERE 1=1` + filtroDono + cAch + ` ORDER BY a.id`
			arows, err := tx.QueryContext(ctx, qAch, append(append([]any{}, argsDono...), aAch...)...)
			if err != nil {
				return err
			}
			for arows.Next() {
				ach, err := scanAchado(arows.Scan)
				if err != nil {
					arows.Close()
					return err
				}
				achados = append(achados, ach)
			}
			arows.Close()
			if err := arows.Err(); err != nil {
				return err
			}

			cRet, aRet := montarFiltroFonte("rt.onda_id", "rt.projeto", "rt.ref")
			qRet := `SELECT rt.id, rt.projeto, rt.ref, rt.onda_id, rt.ciclo, rt.rodada, rt.papel, rt.tentativa,
				rt.chave, rt.modo, rt.motivo, rt.reserva_id, rt.geracao, rt.pane_id, rt.sessao_id, rt.pr_url, rt.sha,
				rt.versao_entrega, rt.coordenador, rt.max_tentativas, rt.status, rt.impedimento, rt.fim_testes_em,
				rt.criada_em, rt.atualizada_em, rt.concluida_em
				FROM retomada_tentativa rt JOIN us u ON u.projeto = rt.projeto AND u.ref = rt.ref JOIN onda o ON o.id = u.onda_id
				WHERE 1=1` + filtroDono + cRet + ` ORDER BY rt.id`
			rtrows, err := tx.QueryContext(ctx, qRet, append(append([]any{}, argsDono...), aRet...)...)
			if err != nil {
				return err
			}
			for rtrows.Next() {
				rt, err := scanRetomada(rtrows.Scan)
				if err != nil {
					rtrows.Close()
					return err
				}
				retomadas = append(retomadas, rt)
			}
			rtrows.Close()
			if err := rtrows.Err(); err != nil {
				return err
			}
		}

		if s.ultima >= 24 {
			cCtrl, aCtrl := montarFiltroFonte("dc.onda_id", "dc.projeto", "dc.ref")
			qCtrl := `SELECT dc.projeto, dc.ref, dc.ciclo, dc.rodada, dc.papel, dc.sha,
				COALESCE(dc.familia_observada, ''), dc.conferido, dc.divergencia, dc.excecao_familia
				FROM despacho_controle dc JOIN us u ON u.projeto = dc.projeto AND u.ref = dc.ref JOIN onda o ON o.id = u.onda_id
				WHERE 1=1` + filtroDono + cCtrl + ` ORDER BY dc.id`
			crows, err := tx.QueryContext(ctx, qCtrl, append(append([]any{}, argsDono...), aCtrl...)...)
			if err != nil {
				return err
			}
			for crows.Next() {
				var c ctrlRev
				if err := crows.Scan(&c.projeto, &c.ref, &c.ciclo, &c.rodada, &c.papel, &c.sha, &c.familia, &c.conferido, &c.diverg, &c.excecaoFamilia); err != nil {
					crows.Close()
					return err
				}
				controles = append(controles, c)
			}
			crows.Close()
			if err := crows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return RelatorioConsumo{}, err
	}

	// --- Agregação em memória (pré-agregada por origem, sem multiplicação) ---
	ondasVistas := map[int64]bool{}
	autVistas := map[string]bool{}
	usVistas := map[string]bool{}
	fasesVistas := map[string]bool{}

	type acumQuebra struct {
		q          QuebraConsumo
		temChars   bool
		chars      int64
		temDuracao bool
		durMS      int64
	}
	porFase := map[string]*acumQuebra{}
	porPapel := map[string]*acumQuebra{}
	porModelo := map[string]*acumQuebra{}
	porFerr := map[string]*acumQuebra{}
	porUS := map[string]*acumQuebra{}

	somarQuebra := func(m map[string]*acumQuebra, chave string, ev EventoConsumoFerramenta) {
		a, ok := m[chave]
		if !ok {
			a = &acumQuebra{q: QuebraConsumo{Chave: chave}}
			m[chave] = a
		}
		if ev.Origem == "coordenador" {
			a.q.InvocacoesCoordenador++
			if ev.Agrupada {
				a.q.InvocacoesAgrupadas++
			}
			a.q.ComandosEscritosTotal += ev.ComandosEscritos
			if ev.CharsResposta != nil {
				a.temChars = true
				a.chars += *ev.CharsResposta
			}
			if ev.DuracaoMS != nil {
				a.temDuracao = true
				a.durMS += *ev.DuracaoMS
			}
			if ev.ErroUso {
				a.q.ErrosUso++
			}
			if ev.ConsultaAjuda {
				a.q.ConsultasAjuda++
			}
			if ev.Truncamento {
				a.q.Truncamentos++
			}
			if ev.LeituraRepetidaSemMudanca {
				a.q.LeiturasRepetidasSemMud++
			}
		} else if !ev.FilhoOrfao {
			a.q.ChamadasInternasScript++
		}
	}

	ivOcupado := append([]intervalo(nil), ivOcupadoCross...)
	ivEspera := append([]intervalo(nil), ivEsperaCross...)
	var duracoesMS []int64
	var charsTotal int64
	temChars := false
	comDuracao, comChars, comFase, comUS, comModelo := 0, 0, 0, 0, 0

	for _, lc := range linhas {
		ev := lc.ev
		ondasVistas[lc.ondaID] = true
		if lc.autAte != "" {
			autVistas[lc.autAte] = true
		}
		if ev.Fase != "nao_classificada" {
			fasesVistas[ev.Fase] = true
		}
		usChave := "(sem_us)"
		if ev.Projeto != nil && ev.Ref != nil {
			usChave = refs.US{Projeto: *ev.Projeto, Ref: *ev.Ref}.Chave()
			usVistas[usChave] = true
		}
		modeloChave := "(sem_modelo)"
		if ev.Modelo != nil {
			modeloChave = *ev.Modelo
		}
		ferrChave := ev.Ferramenta
		if ev.Subferramenta != nil && *ev.Subferramenta != "" {
			ferrChave = ev.Ferramenta + ":" + *ev.Subferramenta
		}

		somarQuebra(porFase, ev.Fase, ev)
		somarQuebra(porPapel, ev.Papel, ev)
		somarQuebra(porModelo, modeloChave, ev)
		somarQuebra(porFerr, ferrChave, ev)
		somarQuebra(porUS, usChave, ev)

		if ev.Origem == "script_interno" {
			if ev.FilhoOrfao {
				out.Resumo.FilhosOrfaos++
				out.Resumo.Lacunas.FilhosOrfaos++
			} else {
				out.Resumo.ChamadasInternasScript++
				out.Resumo.Cobertura.ScriptsObservados = true
				out.Resumo.Cobertura.ComScriptsInternos++
			}
			continue
		}

		out.Resumo.InvocacoesCoordenador++
		out.Resumo.ComandosEscritosTotal += ev.ComandosEscritos
		if ev.Agrupada {
			out.Resumo.InvocacoesAgrupadas++
		}
		if ev.CurtoCircuito {
			out.Resumo.InvocacoesCurtoCircuito++
		}
		out.Resumo.PorResultado[ev.Resultado]++
		if ev.ErroUso {
			out.Resumo.ErrosUso++
		}
		if ev.ConsultaAjuda {
			out.Resumo.ConsultasAjuda++
		}
		if ev.Truncamento {
			out.Resumo.Truncamentos++
		}
		if ev.LeituraRepetidaSemMudanca {
			out.Resumo.LeiturasRepetidasSemMud++
		}
		if ev.IdentidadeAmbigua {
			out.Resumo.Lacunas.EventosIdentidadeAmbigua++
		}

		if ev.InicioEm == nil {
			out.Resumo.Lacunas.EventosSemInicio++
		}
		if ev.FimEm == nil {
			out.Resumo.Lacunas.EventosSemFim++
		}
		if ev.DuracaoMS != nil {
			comDuracao++
			duracoesMS = append(duracoesMS, *ev.DuracaoMS)
		} else {
			out.Resumo.Lacunas.EventosSemDuracao++
		}
		if ev.CharsResposta != nil {
			comChars++
			temChars = true
			charsTotal += *ev.CharsResposta
		} else {
			out.Resumo.Lacunas.EventosSemCharsResposta++
		}
		if ev.Fase == "nao_classificada" {
			out.Resumo.Lacunas.EventosSemFase++
		} else {
			comFase++
		}
		if ev.Projeto == nil {
			out.Resumo.Lacunas.EventosSemUS++
		} else {
			comUS++
		}
		if ev.Modelo == nil {
			out.Resumo.Lacunas.EventosSemModelo++
		} else {
			comModelo++
		}

		if ev.InicioEm != nil && ev.FimEm != nil {
			t1, err1 := time.Parse(time.RFC3339Nano, *ev.InicioEm)
			t2, err2 := time.Parse(time.RFC3339Nano, *ev.FimEm)
			if err1 == nil && err2 == nil {
				if iv, ok := recortarIntervalo(intervalo{inicio: t1.UTC(), fim: t2.UTC()}, deT, ateT); ok {
					if ev.EsperaExplicita {
						ivEspera = append(ivEspera, iv)
					} else {
						ivOcupado = append(ivOcupado, iv)
					}
				}
			}
		}
	}

	if temChars {
		out.Resumo.CharsRespostaTotal = &charsTotal
	}
	if p := calcularPercentis(duracoesMS); p.Amostras > 0 {
		out.Resumo.DuracaoFerramentaP50MS = p.P50S
		out.Resumo.DuracaoFerramentaP90MS = p.P90S
	}

	// Pareamento de telemetria por (onda_id, US, ciclo, rodada, referencia) antes de cortar janela (B7).
	telIvs, paresAbertos := parearEsperasTelemetria(telEventos, deT, ateT)
	ivEspera = append(ivEspera, telIvs...)
	ivEspera = append(ivEspera, ciIntervalos...)
	out.Resumo.Lacunas.ParesEsperaEmAberto = paresAbertos
	out.Resumo.Lacunas.ObservacoesCISemCicloOrigem = obsCISemCiclo

	atividadeParaSubtrair := append([]intervalo(nil), ivOcupado...)
	atividadeParaSubtrair = append(atividadeParaSubtrair, ivOcupadoGlobal...)

	out.Resumo.TempoOcupadoMS = duracaoIntervalosMS(ivOcupado)
	out.Resumo.TempoOcupadoS = msParaSegOpt(out.Resumo.TempoOcupadoMS)
	out.Resumo.TempoEsperaBrutoMS = duracaoIntervalosMS(ivEspera)
	out.Resumo.TempoEsperaBrutoS = msParaSegOpt(out.Resumo.TempoEsperaBrutoMS)

	if len(fundirIntervalos(ivEspera)) > 0 {
		liquidoIvs := subtrairIntervalos(ivEspera, atividadeParaSubtrair)
		liqMS := duracaoIntervalosMS(liquidoIvs)
		if liqMS == nil {
			z := int64(0)
			liqMS = &z
		}
		out.Resumo.TempoEsperaLiquidoMS = liqMS
		out.Resumo.TempoEsperaLiquidoS = msParaSegOpt(liqMS)

		sobrepIvs := intersecaoIntervalos(ivEspera, atividadeParaSubtrair)
		sobMS := duracaoIntervalosMS(sobrepIvs)
		if sobMS == nil {
			z := int64(0)
			sobMS = &z
		}
		out.Resumo.TempoSobrepostoMS = sobMS
		out.Resumo.TempoSobrepostoS = msParaSegOpt(sobMS)
	}

	// Tokens por turno (deduplicados, sem replicar por ferramenta) + propagação de ordem incerta POR CONTADOR (P2/B9).
	var tEnt, tEntLiq, tSai, tCacheL, tCacheE int64
	temEnt, temSai, temCacheL, temCacheE := false, false, false, false
	entIncerta, entLiqIncerta, saiIncerta, cacheLIncerta, cacheEIncerta := false, false, false, false, false
	for _, tr := range turnos {
		out.Resumo.Tokens.TotalTurnos++
		if tr.EscopoTurno == "compartilhado" {
			out.Resumo.Tokens.TurnosCompartilhados++
		}
		if !tr.TemUsage {
			out.Resumo.Tokens.TurnosSemUsage++
			out.Resumo.Lacunas.TurnosSemUsage++
			continue
		}
		if tr.OrdemIncerta {
			out.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta++
			if tr.TokensEntrada != nil {
				entIncerta = true
				entLiqIncerta = true
			}
			if tr.TokensSaida != nil {
				saiIncerta = true
			}
			if tr.TokensCacheLeitura != nil {
				cacheLIncerta = true
				if tr.CacheIncluido {
					entLiqIncerta = true
				}
			}
			if tr.TokensCacheEscrita != nil {
				cacheEIncerta = true
			}
		}
		out.Resumo.Tokens.TurnosComUsage++
		if tr.TokensEntrada != nil {
			temEnt = true
			tEnt += *tr.TokensEntrada
			entLiq := *tr.TokensEntrada
			if tr.CacheIncluido && tr.TokensCacheLeitura != nil {
				entLiq -= *tr.TokensCacheLeitura
				if entLiq < 0 {
					entLiq = 0
				}
			}
			tEntLiq += entLiq
		}
		if tr.TokensSaida != nil {
			temSai = true
			tSai += *tr.TokensSaida
		}
		if tr.TokensCacheLeitura != nil {
			temCacheL = true
			tCacheL += *tr.TokensCacheLeitura
		}
		if tr.TokensCacheEscrita != nil {
			temCacheE = true
			tCacheE += *tr.TokensCacheEscrita
		}
	}
	// P2/B9: omite apenas os contadores que dependem de turnos acumulados com ordem incerta,
	// preservando indicadores independentes (ex.: saída delta 7 quando só a entrada empatou).
	if temEnt && !entIncerta {
		out.Resumo.Tokens.Entrada = &tEnt
	}
	if temEnt && !entLiqIncerta {
		out.Resumo.Tokens.EntradaLiquida = &tEntLiq
	}
	if temSai && !saiIncerta {
		out.Resumo.Tokens.Saida = &tSai
	}
	if temCacheL && !cacheLIncerta {
		out.Resumo.Tokens.CacheLeitura = &tCacheL
	}
	if temCacheE && !cacheEIncerta {
		out.Resumo.Tokens.CacheEscrita = &tCacheE
	}

	pct := func(num, den int) float64 {
		if den <= 0 {
			return 0
		}
		return math.Round(float64(num)*10000/float64(den)) / 100
	}
	nCoord := out.Resumo.InvocacoesCoordenador
	out.Resumo.Cobertura.DuracaoPct = pct(comDuracao, nCoord)
	out.Resumo.Cobertura.CharsRespostaPct = pct(comChars, nCoord)
	out.Resumo.Cobertura.FasePct = pct(comFase, nCoord)
	out.Resumo.Cobertura.USPct = pct(comUS, nCoord)
	out.Resumo.Cobertura.ModeloPct = pct(comModelo, nCoord)
	out.Resumo.Cobertura.TokensPct = pct(out.Resumo.Tokens.TurnosComUsage, out.Resumo.Tokens.TotalTurnos)
	out.Resumo.Tokens.CoberturaTokensPct = out.Resumo.Cobertura.TokensPct

	// Retomadas (#145).
	for _, rt := range retomadas {
		switch rt.Status {
		case StatusRetomadaEnviada, StatusRetomadaConcluida:
			if rt.Modo == ModoRetomadaManual {
				out.Resumo.Retomadas.Manuais++
			} else {
				out.Resumo.Retomadas.Automaticas++
			}
		case StatusRetomadaAutorizada:
			out.Resumo.Retomadas.AutorizadasSemEnvio++
		case StatusRetomadaEmEnvio, StatusRetomadaIncerta:
			out.Resumo.Retomadas.Incertas++
		case StatusRetomadaImpedida:
			out.Resumo.Retomadas.Impedidas++
		case StatusRetomadaEvitadaRelatorio:
			out.Resumo.Retomadas.EvitadasPorRelatorio++
		}
	}

	// Qualidade e cobertura de revisão independente por conjunto de SHAs únicos e famílias conferidas (P4/B10).
	// Separa estritamente revisões exigidas (evidência de execução por SHA), realizadas e independentes comprovadas.
	// Uma revisão NÃO prova a própria exigência e NÃO herda família executora de outro SHA do mesmo ciclo.
	out.Rodadas = len(revisoes)
	type shaKey struct {
		projeto string
		ref     int
		ciclo   int
		sha     string
	}
	execFamsPorSHA := map[shaKey]map[string]bool{}
	revExigidas := map[shaKey]bool{}
	revExcecao := map[shaKey]bool{}
	revRealizadasSHAs := map[shaKey]bool{}
	revIndepSHAs := map[shaKey]bool{}
	revSemProvaSHAs := map[shaKey]bool{}

	for _, c := range controles {
		if c.papel == "implementacao" && c.sha != "" {
			sk := shaKey{c.projeto, c.ref, c.ciclo, strings.ToLower(c.sha)}
			revExigidas[sk] = true
			// P4/B10: só considera família executora quando conferida sem divergência para aquele SHA exato.
			if c.conferido && !c.diverg && c.familia != "" {
				if execFamsPorSHA[sk] == nil {
					execFamsPorSHA[sk] = map[string]bool{}
				}
				execFamsPorSHA[sk][strings.ToLower(c.familia)] = true
			}
		}
		if c.papel == "revisao" && c.sha != "" {
			sk := shaKey{c.projeto, c.ref, c.ciclo, strings.ToLower(c.sha)}
			if c.excecaoFamilia {
				revExcecao[sk] = true
			}
		}
	}
	for _, r := range revisoes {
		if r.Achados != nil {
			out.Resumo.Qualidade.RevisoesComAchados++
		} else {
			out.Resumo.Qualidade.RevisoesSemAchados++
			out.Resumo.Lacunas.RevisoesSemAchados++
		}
		shaStr := ""
		if r.SHA != nil {
			shaStr = strings.ToLower(*r.SHA)
		}
		if shaStr == "" {
			// Revisão sem SHA não pode comprovar independência por SHA.
			out.Resumo.Qualidade.RevisoesSemProvaIndep++
			out.Resumo.Lacunas.RevisoesSemProvaIndep++
			continue
		}
		sk := shaKey{r.Projeto, r.Ref, r.Ciclo, shaStr}
		revRealizadasSHAs[sk] = true
		if revExcecao[sk] {
			continue
		}
		revFam := ""
		if r.Familia != nil {
			revFam = strings.ToLower(*r.Familia)
		}
		// P4/B10: exige prova de execução vinculada exatamente ao SHA revisto (sem fallback para outro SHA do ciclo).
		execFams := execFamsPorSHA[sk]
		if revFam == "" || len(execFams) == 0 {
			revSemProvaSHAs[sk] = true
			continue
		}
		if !execFams[revFam] {
			revIndepSHAs[sk] = true
			delete(revSemProvaSHAs, sk)
		} else if !revIndepSHAs[sk] {
			revSemProvaSHAs[sk] = true
		}
	}
	out.Resumo.Qualidade.RevisoesExigidas = len(revExigidas)
	out.Resumo.Qualidade.RevisoesRealizadas = len(revRealizadasSHAs)
	out.Resumo.Qualidade.RevisoesIndependentes = len(revIndepSHAs)
	out.Resumo.Qualidade.RevisoesComExcecaoFamilia = len(revExcecao)
	out.Resumo.Qualidade.RevisoesSemProvaIndep += len(revSemProvaSHAs)
	out.Resumo.Lacunas.RevisoesSemProvaIndep = out.Resumo.Qualidade.RevisoesSemProvaIndep
	// P4/B10: sem evidência do SHA revisto (ou com qualquer revisão sem prova de independência),
	// retorna lacuna explícita e percentual nulo.
	if out.Resumo.Qualidade.RevisoesExigidas > 0 && out.Resumo.Qualidade.RevisoesSemProvaIndep == 0 {
		v := pct(out.Resumo.Qualidade.RevisoesIndependentes, out.Resumo.Qualidade.RevisoesExigidas)
		out.Resumo.Qualidade.CoberturaRevisaoIndepPct = &v
	}
	for _, ach := range achados {
		if ach.Regressao {
			out.Resumo.Qualidade.Regressoes++
		}
		if ach.FalsoAceite {
			out.Resumo.Qualidade.FalsosAceites++
		}
	}
	// P4/B10: qualidade só é completamente verificável quando existem revisões exigidas,
	// TODAS as exigidas foram realizadas para o respectivo SHA, todas têm achados informados
	// e não há nenhuma lacuna de prova de independência.
	todasExigidasRealizadas := len(revExigidas) > 0
	for sk := range revExigidas {
		if !revRealizadasSHAs[sk] {
			todasExigidasRealizadas = false
			break
		}
	}
	out.Resumo.Qualidade.QualidadeCompletaVerificav = todasExigidasRealizadas &&
		out.Resumo.Qualidade.RevisoesSemAchados == 0 &&
		out.Resumo.Qualidade.RevisoesSemProvaIndep == 0

	finalizarQuebra := func(m map[string]*acumQuebra) []QuebraConsumo {
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		res := make([]QuebraConsumo, 0, len(ks))
		for _, k := range ks {
			a := m[k]
			if a.temChars {
				c := a.chars
				a.q.CharsRespostaTotal = &c
			}
			if a.temDuracao {
				d := a.durMS
				a.q.DuracaoTotalMS = &d
			}
			res = append(res, a.q)
		}
		return res
	}
	out.PorFase = finalizarQuebra(porFase)
	out.PorPapel = finalizarQuebra(porPapel)
	out.PorModelo = finalizarQuebra(porModelo)
	out.PorFerramenta = finalizarQuebra(porFerr)
	out.PorUS = finalizarQuebra(porUS)

	for oid := range ondasVistas {
		out.OndaIDs = append(out.OndaIDs, oid)
	}
	sort.Slice(out.OndaIDs, func(i, j int) bool { return out.OndaIDs[i] < out.OndaIDs[j] })
	for a := range autVistas {
		out.Autorizacoes = append(out.Autorizacoes, a)
	}
	sort.Strings(out.Autorizacoes)
	for u := range usVistas {
		out.USChaves = append(out.USChaves, u)
	}
	sort.Strings(out.USChaves)
	for fs := range fasesVistas {
		out.Fases = append(out.Fases, fs)
	}
	sort.Strings(out.Fases)

	return out, nil
}

// parearEsperasTelemetria pareia eventos de espera (bloqueio->retomada, despacho->relatorio_disponivel,
// revisao_inicio->revisao_fim) por (onda_id, US, ciclo, rodada, referencia) ANTES de cortar pela janela (B7).
func parearEsperasTelemetria(evs []EventoTelemetria, deT, ateT *time.Time) ([]intervalo, int) {
	type chaveOndaCiclo struct {
		ondaID  int64
		projeto string
		ref     int
		ciclo   int
	}
	grupos := map[chaveOndaCiclo][]EventoTelemetria{}
	for _, e := range esperasSemDuplicatas(evs) {
		k := chaveOndaCiclo{e.OndaID, e.Projeto, e.Ref, e.Ciclo}
		grupos[k] = append(grupos[k], e)
	}
	type aberto struct {
		evento EventoTelemetria
		rodada int
		ref    string
		t      time.Time
	}
	var out []intervalo
	abertosTotal := 0
	for _, lista := range grupos {
		type evT struct {
			e EventoTelemetria
			t time.Time
		}
		var ord []evT
		for _, e := range lista {
			if t, ok := instanteEvento(e); ok {
				ord = append(ord, evT{e: e, t: t})
			}
		}
		sort.Slice(ord, func(i, j int) bool {
			if !ord[i].t.Equal(ord[j].t) {
				return ord[i].t.Before(ord[j].t)
			}
			if a, b := ordemMarco(ord[i].e.Tipo), ordemMarco(ord[j].e.Tipo); a != b {
				return a < b
			}
			return ord[i].e.ID < ord[j].e.ID
		})
		var despAbertos, revAbertas, bloqAbertos []aberto
		rodDe := func(e EventoTelemetria) int {
			if e.Rodada != nil {
				return *e.Rodada
			}
			return 0
		}
		refDe := func(e EventoTelemetria) string {
			if e.Referencia != nil {
				return *e.Referencia
			}
			return ""
		}
		// P7/B7: resolve pares sobre o conjunto de candidatos compatíveis.
		// Quando a rodada de fechamento é omitida (r == 0), só admite vínculo unívoco;
		// múltiplos candidatos compatíveis deixam os pares abertos (lacuna visível, sem escolha arbitrária).
		fechar := func(ab *[]aberto, match func(aberto) bool, r int, fim time.Time) {
			var candidatos []int
			for i, a := range *ab {
				if match(a) && !fim.Before(a.t) {
					candidatos = append(candidatos, i)
				}
			}
			if len(candidatos) == 0 {
				return
			}
			escolhido := -1
			if r == 0 {
				if len(candidatos) == 1 {
					escolhido = candidatos[0]
				}
			} else {
				var exatos, semRodada []int
				for _, idx := range candidatos {
					if (*ab)[idx].rodada == r {
						exatos = append(exatos, idx)
					} else if (*ab)[idx].rodada == 0 {
						semRodada = append(semRodada, idx)
					}
				}
				if len(exatos) > 0 {
					escolhido = exatos[0]
				} else if len(semRodada) == 1 {
					escolhido = semRodada[0]
				}
			}
			if escolhido < 0 {
				return
			}
			a := (*ab)[escolhido]
			if iv, ok := recortarIntervalo(intervalo{inicio: a.t, fim: fim}, deT, ateT); ok {
				out = append(out, iv)
			}
			*ab = append((*ab)[:escolhido], (*ab)[escolhido+1:]...)
		}
		for _, x := range ord {
			switch x.e.Tipo {
			case "despacho":
				if x.e.Papel == nil || *x.e.Papel != "revisao" {
					despAbertos = append(despAbertos, aberto{evento: x.e, rodada: rodDe(x.e), t: x.t})
				}
			case "relatorio_disponivel":
				if x.e.Papel == nil || *x.e.Papel != "revisao" {
					r := rodDe(x.e)
					fechar(&despAbertos, func(a aberto) bool {
						return compativelMarco(a.evento, x.e) && (r == 0 || a.rodada == 0 || a.rodada == r)
					}, r, x.t)
				}
			case "revisao_inicio":
				revAbertas = append(revAbertas, aberto{evento: x.e, rodada: rodDe(x.e), t: x.t})
			case "revisao_fim":
				r := rodDe(x.e)
				fechar(&revAbertas, func(a aberto) bool {
					return compativelMarco(a.evento, x.e) && (r == 0 || a.rodada == 0 || a.rodada == r)
				}, r, x.t)
			case "bloqueio":
				bloqAbertos = append(bloqAbertos, aberto{evento: x.e, rodada: rodDe(x.e), ref: refDe(x.e), t: x.t})
			case "retomada":
				rf := refDe(x.e)
				r := rodDe(x.e)
				// P7/B7: exige compatibilidade de referência E de rodadas explícitas; rodada omitida exige candidato único.
				fechar(&bloqAbertos, func(a aberto) bool {
					refOK := (rf == "" && a.ref == "") || (rf != "" && a.ref == rf)
					rodOK := r == 0 || a.rodada == 0 || a.rodada == r
					return refOK && rodOK
				}, r, x.t)
			}
		}
		abertosTotal += len(despAbertos) + len(revAbertas) + len(bloqAbertos)
	}
	return out, abertosTotal
}

// --- Comparação por indicador com regra estrita de inconclusividade e equivalência (B10 / Matriz #9) ---

func igualSliceStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sa := append([]string(nil), a...)
	sb := append([]string(nil), b...)
	sort.Strings(sa)
	sort.Strings(sb)
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

// CompararConsumo compara dois resumos de consumo por indicador, exigindo evidência equivalente
// de escopo, US, fases, rodadas, autorização e qualidade (B10).
func CompararConsumo(recAtual, recBase RecorteBaseConsumo, resAtual, resBase ResumoConsumo) ComparacaoConsumo {
	comp := ComparacaoConsumo{
		Atual:          recAtual,
		Base:           recBase,
		QualidadeAtual: resAtual.Qualidade,
		QualidadeBase:  resBase.Qualidade,
	}
	var motivos []string
	if recAtual.Identificador != "" && recAtual.Identificador == recBase.Identificador {
		motivos = append(motivos, "recorte atual e linha de base têm o mesmo identificador")
	}
	if recAtual.Escopo == "" || recBase.Escopo == "" || recAtual.Escopo != recBase.Escopo {
		motivos = append(motivos, fmt.Sprintf("escopos incompatíveis ou ausentes: atual=%q vs base=%q", recAtual.Escopo, recBase.Escopo))
	}
	if recAtual.AutorizacaoAte == "" || recBase.AutorizacaoAte == "" || recAtual.AutorizacaoAte != recBase.AutorizacaoAte {
		motivos = append(motivos, fmt.Sprintf("limite de autorização ausente ou distinto: atual=%q vs base=%q", recAtual.AutorizacaoAte, recBase.AutorizacaoAte))
	}
	// B10: exige evidência positiva de US e fases em ambos os lados (dois vazios não provam equivalência).
	if len(recAtual.US) == 0 || len(recBase.US) == 0 || !igualSliceStr(recAtual.US, recBase.US) {
		motivos = append(motivos, "conjunto de US ausente ou divergente entre atual e linha de base")
	}
	if len(recAtual.Fases) == 0 || len(recBase.Fases) == 0 || !igualSliceStr(recAtual.Fases, recBase.Fases) {
		motivos = append(motivos, "conjunto de fases ausente ou divergente entre atual e linha de base")
	}
	if recAtual.Rodadas != recBase.Rodadas {
		motivos = append(motivos, fmt.Sprintf("quantidade de rodadas distinta: atual=%d vs base=%d", recAtual.Rodadas, recBase.Rodadas))
	}
	if recBase.RevalidacaoPendente {
		motivos = append(motivos, "linha de base marcada com revalidação pendente")
	}
	if recAtual.RevalidacaoPendente {
		motivos = append(motivos, "recorte atual marcado com revalidação pendente")
	}
	if !recBase.CoberturaMinimaOK {
		motivos = append(motivos, "linha de base com cobertura incompleta")
	}
	if !recAtual.CoberturaMinimaOK {
		motivos = append(motivos, "recorte atual com cobertura incompleta")
	}
	// B10: quando o recorte envolve revisão ou onda completa, exige prova de revisão independente e achados em ambos os lados.
	exigeQualidade := recBase.Rodadas > 0 || recAtual.Rodadas > 0 ||
		recBase.Escopo == "revisao" || recAtual.Escopo == "revisao" ||
		recBase.Escopo == "onda" || recAtual.Escopo == "onda" ||
		contem(recBase.Fases, "revisao") || contem(recAtual.Fases, "revisao")
	if exigeQualidade {
		if !resAtual.Qualidade.QualidadeCompletaVerificav || !resBase.Qualidade.QualidadeCompletaVerificav {
			motivos = append(motivos, "qualidade/cobertura de revisão independente não comprovada em ambos os lados")
		}
	}

	comp.RecorteEquivalente = len(motivos) == 0
	comp.MotivosIncompatibilidad = motivos

	compararInd := func(nome string, amAtual, amBase int, vAtual, vBase *int64, motivoExtra string) IndicadorComparado {
		ind := IndicadorComparado{
			Indicador:    nome,
			AmostraAtual: amAtual,
			AmostraBase:  amBase,
			ValorAtual:   vAtual,
			ValorBase:    vBase,
		}
		if !comp.RecorteEquivalente {
			ind.Status = "inconclusiva"
			ind.Motivo = strings.Join(motivos, "; ")
			return ind
		}
		if motivoExtra != "" {
			ind.Status = "inconclusiva"
			ind.Motivo = motivoExtra
			return ind
		}
		if vBase == nil || amBase <= 0 {
			ind.Status = "inconclusiva"
			ind.Motivo = "base ausente ou sem amostra"
			return ind
		}
		if *vBase == 0 {
			ind.Status = "inconclusiva"
			ind.Motivo = "base zero impede variação percentual"
			return ind
		}
		if vAtual == nil || amAtual <= 0 {
			ind.Status = "inconclusiva"
			ind.Motivo = "recorte atual ausente ou sem amostra"
			return ind
		}
		d := *vAtual - *vBase
		p := math.Round((float64(d)/float64(*vBase))*10000) / 100
		ind.Status = "conclusiva"
		ind.Delta = &d
		ind.VariacaoPct = &p
		return ind
	}

	invAtual := int64(resAtual.InvocacoesCoordenador)
	invBase := int64(resBase.InvocacoesCoordenador)
	var pInvAtual, pInvBase *int64
	if resAtual.InvocacoesCoordenador > 0 {
		pInvAtual = &invAtual
	}
	if resBase.InvocacoesCoordenador > 0 {
		pInvBase = &invBase
	}

	motivoChars := ""
	if resAtual.Lacunas.EventosSemCharsResposta > 0 || resBase.Lacunas.EventosSemCharsResposta > 0 {
		motivoChars = "há eventos sem contagem de caracteres de resposta"
	}
	motivoTokensEnt := ""
	motivoTokensSai := ""
	if resAtual.Tokens.TurnosSemUsage > 0 || resBase.Tokens.TurnosSemUsage > 0 {
		motivoTokensEnt = "há turnos sem usage de tokens no recorte"
		motivoTokensSai = "há turnos sem usage de tokens no recorte"
	} else {
		if (resAtual.Lacunas.TurnosAcumuladoOrdemIncerta > 0 && resAtual.Tokens.Entrada == nil) ||
			(resBase.Lacunas.TurnosAcumuladoOrdemIncerta > 0 && resBase.Tokens.Entrada == nil) {
			motivoTokensEnt = "há turnos acumulados com ordem temporal incerta para tokens de entrada"
		}
		if (resAtual.Lacunas.TurnosAcumuladoOrdemIncerta > 0 && resAtual.Tokens.Saida == nil) ||
			(resBase.Lacunas.TurnosAcumuladoOrdemIncerta > 0 && resBase.Tokens.Saida == nil) {
			motivoTokensSai = "há turnos acumulados com ordem temporal incerta para tokens de saída"
		}
	}

	comp.Indicadores = []IndicadorComparado{
		compararInd("invocacoes_coordenador", resAtual.InvocacoesCoordenador, resBase.InvocacoesCoordenador, pInvAtual, pInvBase, ""),
		compararInd("chars_resposta_total", resAtual.InvocacoesCoordenador-resAtual.Lacunas.EventosSemCharsResposta, resBase.InvocacoesCoordenador-resBase.Lacunas.EventosSemCharsResposta, resAtual.CharsRespostaTotal, resBase.CharsRespostaTotal, motivoChars),
		compararInd("tempo_ocupado_ms", resAtual.InvocacoesCoordenador-resAtual.Lacunas.EventosSemDuracao, resBase.InvocacoesCoordenador-resBase.Lacunas.EventosSemDuracao, resAtual.TempoOcupadoMS, resBase.TempoOcupadoMS, ""),
		compararInd("tempo_espera_liquido_ms", resAtual.InvocacoesCoordenador, resBase.InvocacoesCoordenador, resAtual.TempoEsperaLiquidoMS, resBase.TempoEsperaLiquidoMS, ""),
		compararInd("tokens_entrada", resAtual.Tokens.TurnosComUsage, resBase.Tokens.TurnosComUsage, resAtual.Tokens.Entrada, resBase.Tokens.Entrada, motivoTokensEnt),
		compararInd("tokens_saida", resAtual.Tokens.TurnosComUsage, resBase.Tokens.TurnosComUsage, resAtual.Tokens.Saida, resBase.Tokens.Saida, motivoTokensSai),
	}

	conclusivos := 0
	for _, ind := range comp.Indicadores {
		if ind.Status == "conclusiva" {
			conclusivos++
		}
	}
	switch {
	case !comp.RecorteEquivalente || conclusivos == 0:
		comp.Status = "inconclusiva"
	case conclusivos == len(comp.Indicadores):
		comp.Status = "conclusiva"
	default:
		comp.Status = "parcial"
	}
	return comp
}

// RecorteDeRelatorio extrai os metadados de equivalência de um RelatorioConsumo.
func RecorteDeRelatorio(id, escopo string, rel RelatorioConsumo) RecorteBaseConsumo {
	aut := ""
	if len(rel.Autorizacoes) == 1 {
		aut = rel.Autorizacoes[0]
	} else if len(rel.Autorizacoes) > 1 {
		aut = strings.Join(rel.Autorizacoes, ",")
	}
	coberturaOK := rel.Resumo.InvocacoesCoordenador > 0 &&
		rel.Resumo.Lacunas.EventosSemCharsResposta == 0 &&
		rel.Resumo.Lacunas.EventosSemDuracao == 0 &&
		rel.Resumo.Lacunas.EventosIdentidadeAmbigua == 0
	return RecorteBaseConsumo{
		Identificador:     id,
		Escopo:            escopo,
		AutorizacaoAte:    aut,
		US:                rel.USChaves,
		Fases:             rel.Fases,
		Rodadas:           rel.Rodadas,
		CoberturaMinimaOK: coberturaOK,
	}
}
