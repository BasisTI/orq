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
	HarnessesConsumo   = []string{"claude", "codex", "agy", "canonico", "script"}
	OrigensConsumo     = []string{"coordenador", "script_interno"}
	FasesConsumo       = []string{"despacho", "execucao", "revisao", "espera", "acompanhamento", "fechamento", "nao_classificada"}
	PapeisConsumo      = []string{"coordenador", "planejamento", "implementacao", "revisao"}
	FerramentasConsumo = []string{"shell", "read", "edit", "write", "grep", "glob", "web", "mcp", "script", "agent", "outro"}
	ResultadosConsumo  = []string{"ok", "erro_execucao", "erro_uso", "timeout", "cancelada", "desconhecido"}
	EsforcosConsumo    = []string{"low", "medium", "high", "max", "none", "outro"}
	FamiliasConsumo    = []string{"claude", "gpt", "gemini", "deepseek", "glm", "kimi", "outro"}
	EscoposTurno       = []string{"unico", "compartilhado"}
)

var subferramentasPermitidas = map[string]bool{
	"orq": true, "herdr": true, "taiga": true, "gh": true, "glab": true,
	"git": true, "go": true, "npm": true, "node": true, "python": true,
	"docker": true, "kubectl": true, "sleep": true, "grep": true, "rg": true,
	"find": true, "cat": true, "ls": true, "sed": true, "awk": true,
	"jq": true, "curl": true, "diff": true, "mv": true, "cp": true,
	"rm": true, "mkdir": true, "bash": true, "sh": true, "outro": true,
}

const (
	// LimiteEventosPorLoteConsumo protege o tamanho do pedido bem abaixo de api.LimiteCorpo.
	LimiteEventosPorLoteConsumo = 2000
	LimiteTurnosPorLoteConsumo  = 2000

	CodigoConflitoConsumo        = "conflito_consumo"
	CodigoVinculoUSNaoComprovado = "vinculo_us_nao_comprovado"
)

var (
	hashHex64Re     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	slugControlado  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	modeloConsumoRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,79}$`)
)

// EventoConsumoFerramenta representa metadados sanitizados de uma invocação de ferramenta ou chamada interna de script.
type EventoConsumoFerramenta struct {
	Projeto                   *string `json:"projeto,omitempty"`
	Ref                       *int    `json:"ref,omitempty"`
	Ciclo                     *int    `json:"ciclo,omitempty"`
	Rodada                    *int    `json:"rodada,omitempty"`
	SessaoHash                string  `json:"sessao_hash"`
	ChaveEvento               string  `json:"chave_evento"`
	PaiChave                  *string `json:"pai_chave,omitempty"`
	Harness                   string  `json:"harness"`
	Origem                    string  `json:"origem"`
	Fase                      string  `json:"fase"`
	Papel                     string  `json:"papel"`
	Modelo                    *string `json:"modelo,omitempty"`
	Esforco                   *string `json:"esforco,omitempty"`
	Familia                   *string `json:"familia,omitempty"`
	Ferramenta                string  `json:"ferramenta"`
	Subferramenta             *string `json:"subferramenta,omitempty"`
	InicioEm                  *string `json:"inicio_em,omitempty"`
	FimEm                     *string `json:"fim_em,omitempty"`
	DuracaoMS                 *int64  `json:"duracao_ms,omitempty"`
	Resultado                 string  `json:"resultado"`
	ComandosEscritos          int     `json:"comandos_escritos"`
	Agrupada                  bool    `json:"agrupada"`
	CurtoCircuito             bool    `json:"curto_circuito"`
	EsperaExplicita           bool    `json:"espera_explicita"`
	ErroUso                   bool    `json:"erro_uso"`
	ConsultaAjuda             bool    `json:"consulta_ajuda"`
	Truncamento               bool    `json:"truncamento"`
	LeituraRepetidaSemMudanca bool    `json:"leitura_repetida_sem_mudanca"`
	IdentidadeAmbigua         bool    `json:"identidade_ambigua"`
	FilhoOrfao                bool    `json:"filho_orfao"`
	CharsResposta             *int64  `json:"chars_resposta,omitempty"`
}

// EventoConsumoTurno representa o uso de tokens de uma unidade faturada (turno) do harness, sem replicar por ferramenta.
type EventoConsumoTurno struct {
	Projeto            *string `json:"projeto,omitempty"`
	Ref                *int    `json:"ref,omitempty"`
	Ciclo              *int    `json:"ciclo,omitempty"`
	SessaoHash         string  `json:"sessao_hash"`
	ChaveTurno         string  `json:"chave_turno"`
	Harness            string  `json:"harness"`
	Fase               string  `json:"fase"`
	Papel              string  `json:"papel"`
	EscopoTurno        string  `json:"escopo_turno"`
	Modelo             *string `json:"modelo,omitempty"`
	Esforco            *string `json:"esforco,omitempty"`
	Familia            *string `json:"familia,omitempty"`
	OcorridoEm         *string `json:"ocorrido_em,omitempty"`
	TemUsage           bool    `json:"tem_usage"`
	CacheIncluido      bool    `json:"cache_incluido"`
	TokensEntrada      *int64  `json:"tokens_entrada,omitempty"`
	TokensSaida        *int64  `json:"tokens_saida,omitempty"`
	TokensCacheLeitura *int64  `json:"tokens_cache_leitura,omitempty"`
	TokensCacheEscrita *int64  `json:"tokens_cache_escrita,omitempty"`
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

// --- Validação estrita de privacidade e enums ---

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
	s := *v
	if s == "outro" {
		return nil
	}
	if !modeloConsumoRe.MatchString(s) {
		return uso("modelo inválido", "use um identificador de modelo conhecido ou \"outro\"")
	}
	if _, ok := FamiliaDe(s); !ok {
		return uso("modelo fora do catálogo de famílias conhecidas", "use um id de modelo de família conhecida (claude-, gpt-, gemini-, deepseek-, glm-, kimi-) ou \"outro\"")
	}
	return nil
}

func validarSubferramenta(v *string) error {
	if v == nil {
		return nil
	}
	s := *v
	if subferramentasPermitidas[s] {
		return nil
	}
	if rest, ok := strings.CutPrefix(s, "script:"); ok && slugControlado.MatchString(rest) {
		return nil
	}
	if rest, ok := strings.CutPrefix(s, "mcp:"); ok && slugControlado.MatchString(rest) {
		return nil
	}
	return uso("subferramenta fora da allowlist", "use uma subferramenta conhecida, script:<slug>, mcp:<slug> ou \"outro\"")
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
	u := t.UTC().Format(time.RFC3339Nano)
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
	if e.Subferramenta != nil && *e.Subferramenta == "sleep" {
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

// comprovarVinculoUSOnda exige vínculo exato entre (ondaID, projeto, ref, ciclo):
// ou a US está atualmente na ondaID com aquele ciclo, ou existe prova histórica autorizada
// em telemetria_evento, revisao_rodada, despacho_controle ou retomada_tentativa naquela ondaID.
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
	// Procura prova histórica exata de (onda_id, projeto, ref, ciclo) na própria onda.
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

// --- Mesclagem parcial idempotente (Matriz #3) ---

func strPtrEq(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func intPtrEq(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func int64PtrEq(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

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

func mesclarEventoConsumo(atual, novo EventoConsumoFerramenta) (EventoConsumoFerramenta, bool, error) {
	if atual.Harness != novo.Harness {
		return atual, false, conflitoConsumo("harness")
	}
	if atual.Origem != novo.Origem {
		return atual, false, conflitoConsumo("origem")
	}
	if atual.Papel != novo.Papel {
		return atual, false, conflitoConsumo("papel")
	}
	if atual.Ferramenta != novo.Ferramenta {
		return atual, false, conflitoConsumo("ferramenta")
	}
	if atual.ComandosEscritos != novo.ComandosEscritos {
		return atual, false, conflitoConsumo("comandos_escritos")
	}
	eraParcial := atual.FimEm == nil || atual.Resultado == "desconhecido"
	mudou := false
	res := atual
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
	if res.CharsResposta, err = mesclarInt64Opt("chars_resposta", atual.CharsResposta, novo.CharsResposta, &mudou); err != nil {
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
		if atual.Resultado == "desconhecido" && novo.Resultado != "desconhecido" {
			res.Resultado = novo.Resultado
			mudou = true
		} else if novo.Resultado != "desconhecido" {
			return atual, false, conflitoConsumo("resultado")
		}
	}
	// Sinais derivados da resposta só podem avançar de false -> true ao completar uma chamada antes parcial.
	completarBool := func(campo string, cur, nw bool) (bool, error) {
		if cur == nw {
			return cur, nil
		}
		if !cur && nw && eraParcial {
			mudou = true
			return true, nil
		}
		if cur && !nw && novo.FimEm == nil {
			// Replay parcial mais antigo de uma chamada já completada: mantém o já conhecido.
			return cur, nil
		}
		return cur, conflitoConsumo(campo)
	}
	if res.ErroUso, err = completarBool("erro_uso", atual.ErroUso, novo.ErroUso); err != nil {
		return atual, false, err
	}
	if res.Truncamento, err = completarBool("truncamento", atual.Truncamento, novo.Truncamento); err != nil {
		return atual, false, err
	}
	if res.LeituraRepetidaSemMudanca, err = completarBool("leitura_repetida_sem_mudanca", atual.LeituraRepetidaSemMudanca, novo.LeituraRepetidaSemMudanca); err != nil {
		return atual, false, err
	}
	if atual.FilhoOrfao && !novo.FilhoOrfao && res.PaiChave != nil {
		res.FilhoOrfao = false
		mudou = true
	}
	return res, mudou, nil
}

func mesclarTurnoConsumo(atual, novo EventoConsumoTurno) (EventoConsumoTurno, bool, error) {
	if atual.Harness != novo.Harness {
		return atual, false, conflitoConsumo("turno.harness")
	}
	if atual.Papel != novo.Papel {
		return atual, false, conflitoConsumo("turno.papel")
	}
	if atual.EscopoTurno != novo.EscopoTurno {
		return atual, false, conflitoConsumo("turno.escopo_turno")
	}
	mudou := false
	res := atual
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
	if res.Modelo, err = mesclarStrOpt("turno.modelo", atual.Modelo, novo.Modelo, &mudou); err != nil {
		return atual, false, err
	}
	if res.Esforco, err = mesclarStrOpt("turno.esforco", atual.Esforco, novo.Esforco, &mudou); err != nil {
		return atual, false, err
	}
	if res.Familia, err = mesclarStrOpt("turno.familia", atual.Familia, novo.Familia, &mudou); err != nil {
		return atual, false, err
	}
	if res.OcorridoEm, err = mesclarStrOpt("turno.ocorrido_em", atual.OcorridoEm, novo.OcorridoEm, &mudou); err != nil {
		return atual, false, err
	}
	if atual.Fase != novo.Fase {
		if atual.Fase == "nao_classificada" && novo.Fase != "nao_classificada" {
			res.Fase = novo.Fase
			mudou = true
		} else if novo.Fase != "nao_classificada" {
			return atual, false, conflitoConsumo("turno.fase")
		}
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
	if !atual.TemUsage && novo.TemUsage {
		res.TemUsage = true
		res.CacheIncluido = novo.CacheIncluido
		mudou = true
	} else if atual.TemUsage && novo.TemUsage && atual.CacheIncluido != novo.CacheIncluido {
		return atual, false, conflitoConsumo("turno.cache_incluido")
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
		if err := tx.QueryRowContext(ctx, `SELECT coordenador FROM onda WHERE id = ?`, ondaID).Scan(&coordOnda); err != nil {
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

		// 2. Verifica filhos de script contra pais já presentes no lote ou no banco.
		chavesLote := map[string]bool{}
		for _, e := range lote.Eventos {
			if e.Origem == "coordenador" {
				chavesLote[e.SessaoHash+":"+e.ChaveEvento] = true
			}
		}

		for i := range lote.Eventos {
			e := lote.Eventos[i]
			if e.Origem == "script_interno" {
				if e.PaiChave == nil {
					e.FilhoOrfao = true
				} else if !chavesLote[e.SessaoHash+":"+*e.PaiChave] {
					var temPai bool
					if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM consumo_ferramenta WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ? AND origem = 'coordenador')`,
						ondaID, e.SessaoHash, *e.PaiChave).Scan(&temPai); err != nil {
						return err
					}
					if !temPai {
						e.FilhoOrfao = true
					}
				}
			}

			existente, idExistente, achou, err := lerEventoConsumoPorChave(ctx, tx, ondaID, e.SessaoHash, e.ChaveEvento)
			if err != nil {
				return err
			}
			if !achou {
				if _, err := tx.ExecContext(ctx, `INSERT INTO consumo_ferramenta
					(onda_id, projeto, ref, ciclo, rodada, sessao_hash, chave_evento, pai_chave,
					 harness, origem, fase, papel, modelo, esforco, familia, ferramenta, subferramenta,
					 inicio_em, fim_em, duracao_ms, resultado, comandos_escritos, agrupada, curto_circuito,
					 espera_explicita, erro_uso, consulta_ajuda, truncamento, leitura_repetida_sem_mudanca,
					 identidade_ambigua, filho_orfao, chars_resposta, registrado_em, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ondaID, e.Projeto, e.Ref, e.Ciclo, e.Rodada, e.SessaoHash, e.ChaveEvento, e.PaiChave,
					e.Harness, e.Origem, e.Fase, e.Papel, e.Modelo, e.Esforco, e.Familia, e.Ferramenta, e.Subferramenta,
					e.InicioEm, e.FimEm, e.DuracaoMS, e.Resultado, e.ComandosEscritos, e.Agrupada, e.CurtoCircuito,
					e.EsperaExplicita, e.ErroUso, e.ConsultaAjuda, e.Truncamento, e.LeituraRepetidaSemMudanca,
					e.IdentidadeAmbigua, e.FilhoOrfao, e.CharsResposta, agora, agora); err != nil {
					return err
				}
				res.Inseridos++
				continue
			}
			mesclado, mudou, err := mesclarEventoConsumo(existente, e)
			if err != nil {
				return err
			}
			if !mudou {
				res.Duplicados++
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE consumo_ferramenta
				SET projeto = ?, ref = ?, ciclo = ?, rodada = ?, pai_chave = ?, fase = ?,
				    modelo = ?, esforco = ?, familia = ?, subferramenta = ?,
				    inicio_em = ?, fim_em = ?, duracao_ms = ?, resultado = ?,
				    erro_uso = ?, truncamento = ?, leitura_repetida_sem_mudanca = ?,
				    filho_orfao = ?, chars_resposta = ?, atualizado_em = ?
				WHERE id = ?`,
				mesclado.Projeto, mesclado.Ref, mesclado.Ciclo, mesclado.Rodada, mesclado.PaiChave, mesclado.Fase,
				mesclado.Modelo, mesclado.Esforco, mesclado.Familia, mesclado.Subferramenta,
				mesclado.InicioEm, mesclado.FimEm, mesclado.DuracaoMS, mesclado.Resultado,
				mesclado.ErroUso, mesclado.Truncamento, mesclado.LeituraRepetidaSemMudanca,
				mesclado.FilhoOrfao, mesclado.CharsResposta, agora, idExistente); err != nil {
				return err
			}
			res.Completados++
		}

		// 3. Insere/mescla turnos de tokens.
		for _, t := range lote.Turnos {
			existente, idExistente, achou, err := lerTurnoConsumoPorChave(ctx, tx, ondaID, t.SessaoHash, t.ChaveTurno)
			if err != nil {
				return err
			}
			if !achou {
				if _, err := tx.ExecContext(ctx, `INSERT INTO consumo_turno_tokens
					(onda_id, projeto, ref, ciclo, sessao_hash, chave_turno, harness, fase, papel, escopo_turno,
					 modelo, esforco, familia, ocorrido_em, tem_usage, cache_incluido,
					 tokens_entrada, tokens_saida, tokens_cache_leitura, tokens_cache_escrita, registrado_em, atualizado_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ondaID, t.Projeto, t.Ref, t.Ciclo, t.SessaoHash, t.ChaveTurno, t.Harness, t.Fase, t.Papel, t.EscopoTurno,
					t.Modelo, t.Esforco, t.Familia, t.OcorridoEm, t.TemUsage, t.CacheIncluido,
					t.TokensEntrada, t.TokensSaida, t.TokensCacheLeitura, t.TokensCacheEscrita, agora, agora); err != nil {
					return err
				}
				res.TurnosInseridos++
				continue
			}
			mesclado, mudou, err := mesclarTurnoConsumo(existente, t)
			if err != nil {
				return err
			}
			if !mudou {
				res.TurnosDuplicados++
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE consumo_turno_tokens
				SET projeto = ?, ref = ?, ciclo = ?, fase = ?, modelo = ?, esforco = ?, familia = ?,
				    ocorrido_em = ?, tem_usage = ?, cache_incluido = ?,
				    tokens_entrada = ?, tokens_saida = ?, tokens_cache_leitura = ?, tokens_cache_escrita = ?,
				    atualizado_em = ?
				WHERE id = ?`,
				mesclado.Projeto, mesclado.Ref, mesclado.Ciclo, mesclado.Fase, mesclado.Modelo, mesclado.Esforco, mesclado.Familia,
				mesclado.OcorridoEm, mesclado.TemUsage, mesclado.CacheIncluido,
				mesclado.TokensEntrada, mesclado.TokensSaida, mesclado.TokensCacheLeitura, mesclado.TokensCacheEscrita,
				agora, idExistente); err != nil {
				return err
			}
			res.TurnosCompletados++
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
	err := q.QueryRowContext(ctx, `SELECT id, projeto, ref, ciclo, rodada, sessao_hash, chave_evento, pai_chave,
		harness, origem, fase, papel, modelo, esforco, familia, ferramenta, subferramenta,
		inicio_em, fim_em, duracao_ms, resultado, comandos_escritos, agrupada, curto_circuito,
		espera_explicita, erro_uso, consulta_ajuda, truncamento, leitura_repetida_sem_mudanca,
		identidade_ambigua, filho_orfao, chars_resposta
		FROM consumo_ferramenta WHERE onda_id = ? AND sessao_hash = ? AND chave_evento = ?`,
		ondaID, sessaoHash, chave).Scan(
		&id, &e.Projeto, &e.Ref, &e.Ciclo, &e.Rodada, &e.SessaoHash, &e.ChaveEvento, &e.PaiChave,
		&e.Harness, &e.Origem, &e.Fase, &e.Papel, &e.Modelo, &e.Esforco, &e.Familia, &e.Ferramenta, &e.Subferramenta,
		&e.InicioEm, &e.FimEm, &e.DuracaoMS, &e.Resultado, &e.ComandosEscritos, &e.Agrupada, &e.CurtoCircuito,
		&e.EsperaExplicita, &e.ErroUso, &e.ConsultaAjuda, &e.Truncamento, &e.LeituraRepetidaSemMudanca,
		&e.IdentidadeAmbigua, &e.FilhoOrfao, &e.CharsResposta)
	if err == sql.ErrNoRows {
		return EventoConsumoFerramenta{}, 0, false, nil
	}
	if err != nil {
		return EventoConsumoFerramenta{}, 0, false, err
	}
	return e, id, true, nil
}

func lerTurnoConsumoPorChave(ctx context.Context, q querier, ondaID int64, sessaoHash, chave string) (EventoConsumoTurno, int64, bool, error) {
	var id int64
	var t EventoConsumoTurno
	err := q.QueryRowContext(ctx, `SELECT id, projeto, ref, ciclo, sessao_hash, chave_turno,
		harness, fase, papel, escopo_turno, modelo, esforco, familia, ocorrido_em,
		tem_usage, cache_incluido, tokens_entrada, tokens_saida, tokens_cache_leitura, tokens_cache_escrita
		FROM consumo_turno_tokens WHERE onda_id = ? AND sessao_hash = ? AND chave_turno = ?`,
		ondaID, sessaoHash, chave).Scan(
		&id, &t.Projeto, &t.Ref, &t.Ciclo, &t.SessaoHash, &t.ChaveTurno,
		&t.Harness, &t.Fase, &t.Papel, &t.EscopoTurno, &t.Modelo, &t.Esforco, &t.Familia, &t.OcorridoEm,
		&t.TemUsage, &t.CacheIncluido, &t.TokensEntrada, &t.TokensSaida, &t.TokensCacheLeitura, &t.TokensCacheEscrita)
	if err == sql.ErrNoRows {
		return EventoConsumoTurno{}, 0, false, nil
	}
	if err != nil {
		return EventoConsumoTurno{}, 0, false, err
	}
	return t, id, true, nil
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
	if deT != nil && fim.Before(*deT) {
		return intervalo{}, false
	}
	if ateT != nil && ini.After(*ateT) {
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
	return intervalo{inicio: ini, fim: fim}, true
}

func msParaSegOpt(ms *int64) *int64 {
	if ms == nil {
		return nil
	}
	s := *ms / 1000
	return &s
}

func parseLimitePeriodoConsumo(nome, s string, fimDoDia bool) (string, *time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		u := t.UTC()
		return u.Format(time.RFC3339Nano), &u, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		if fimDoDia {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		u := t.UTC()
		return u.Format(time.RFC3339Nano), &u, nil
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

		// 1. Eventos de consumo de ferramentas (pré-agregados sem JOIN com achados/revisões).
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
			w, a = append(w, "COALESCE(c.fim_em, c.inicio_em, c.registrado_em) >= ?"), append(a, deStr)
		}
		if ateStr != "" {
			w, a = append(w, "COALESCE(c.inicio_em, c.fim_em, c.registrado_em) <= ?"), append(a, ateStr)
		}

		q := `SELECT c.onda_id, o.autorizacao_ate,
			c.projeto, c.ref, c.ciclo, c.rodada, c.sessao_hash, c.chave_evento, c.pai_chave,
			c.harness, c.origem, c.fase, c.papel, c.modelo, c.esforco, c.familia, c.ferramenta, c.subferramenta,
			c.inicio_em, c.fim_em, c.duracao_ms, c.resultado, c.comandos_escritos, c.agrupada, c.curto_circuito,
			c.espera_explicita, c.erro_uso, c.consulta_ajuda, c.truncamento, c.leitura_repetida_sem_mudanca,
			c.identidade_ambigua, c.filho_orfao, c.chars_resposta
			FROM consumo_ferramenta c
			JOIN onda o ON o.id = c.onda_id
			LEFT JOIN us u ON u.projeto = c.projeto AND u.ref = c.ref
			LEFT JOIN onda ou ON ou.id = u.onda_id
			WHERE 1=1` + filtroDono
		argsQ := append([]any{}, argsDono...)
		// Quando uma US foi transferida para outro dono, só permite ver a linha vinculada a ela se o usuário também vê a onda atual da US.
		if dono, restrito := recorte(ctx); restrito {
			q += ` AND (c.projeto IS NULL OR ou.dono_id = ?)`
			argsQ = append(argsQ, dono)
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
				&lc.ev.IdentidadeAmbigua, &lc.ev.FilhoOrfao, &lc.ev.CharsResposta,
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

		// 1b. Atividade simultânea do coordenador na mesma onda (para subtrair sobreposição de outras US antes da quebra).
		ondaSet := map[int64]bool{}
		if f.OndaID != 0 {
			ondaSet[f.OndaID] = true
		}
		for _, lc := range linhas {
			ondaSet[lc.ondaID] = true
		}
		if len(ondaSet) > 0 {
			for oid := range ondaSet {
				grows, err := tx.QueryContext(ctx, `SELECT c.inicio_em, c.fim_em
					FROM consumo_ferramenta c JOIN onda o ON o.id = c.onda_id
					WHERE c.onda_id = ? AND c.origem = 'coordenador' AND c.espera_explicita = FALSE
					  AND c.inicio_em IS NOT NULL AND c.fim_em IS NOT NULL`+filtroDono,
					append([]any{oid}, argsDono...)...)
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

		// 2. Turnos de tokens (sem replicar por ferramenta).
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
		if deStr != "" {
			wt, at = append(wt, "COALESCE(t.ocorrido_em, t.registrado_em) >= ?"), append(at, deStr)
		}
		if ateStr != "" {
			wt, at = append(wt, "COALESCE(t.ocorrido_em, t.registrado_em) <= ?"), append(at, ateStr)
		}
		qt := `SELECT t.projeto, t.ref, t.ciclo, t.sessao_hash, t.chave_turno,
			t.harness, t.fase, t.papel, t.escopo_turno, t.modelo, t.esforco, t.familia, t.ocorrido_em,
			t.tem_usage, t.cache_incluido, t.tokens_entrada, t.tokens_saida, t.tokens_cache_leitura, t.tokens_cache_escrita
			FROM consumo_turno_tokens t
			JOIN onda o ON o.id = t.onda_id
			LEFT JOIN us u ON u.projeto = t.projeto AND u.ref = t.ref
			LEFT JOIN onda ou ON ou.id = u.onda_id
			WHERE 1=1` + filtroDono
		argsT := append([]any{}, argsDono...)
		if dono, restrito := recorte(ctx); restrito {
			qt += ` AND (t.projeto IS NULL OR ou.dono_id = ?)`
			argsT = append(argsT, dono)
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
				&tr.Harness, &tr.Fase, &tr.Papel, &tr.EscopoTurno, &tr.Modelo, &tr.Esforco, &tr.Familia, &tr.OcorridoEm,
				&tr.TemUsage, &tr.CacheIncluido, &tr.TokensEntrada, &tr.TokensSaida, &tr.TokensCacheLeitura, &tr.TokensCacheEscrita,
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

		// 3. Telemetria (#87/#145): carrega sem cortar a janela para parear primeiro por (US, ciclo, rodada, ref) e cortar depois.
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
			WHERE 1=1` + filtroDono + cTel + ` ORDER BY t.projeto, t.ref, t.ciclo, COALESCE(t.origem_em, t.observado_em), t.id`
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

		// 4. CI (#143/#144): observa intervalos congelados por us_ciclo e visibilidade atual.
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

		// 5. Revisões, achados, retomadas e controles de despacho (#87, #144, #145) — cada um filtrado por visibilidade atual.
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
				COALESCE(dc.familia_observada, dc.esperado_familia), dc.excecao_familia
				FROM despacho_controle dc JOIN us u ON u.projeto = dc.projeto AND u.ref = dc.ref JOIN onda o ON o.id = u.onda_id
				WHERE 1=1` + filtroDono + cCtrl + ` ORDER BY dc.id`
			crows, err := tx.QueryContext(ctx, qCtrl, append(append([]any{}, argsDono...), aCtrl...)...)
			if err != nil {
				return err
			}
			for crows.Next() {
				var c ctrlRev
				if err := crows.Scan(&c.projeto, &c.ref, &c.ciclo, &c.rodada, &c.papel, &c.sha, &c.familia, &c.excecaoFamilia); err != nil {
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

	var ivOcupado, ivEspera []intervalo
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

		// Origem == "coordenador"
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

	// Pareamento de telemetria por (US, ciclo, rodada, referencia) antes de cortar na janela.
	telIvs, paresAbertos := parearEsperasTelemetria(telEventos, deT, ateT)
	ivEspera = append(ivEspera, telIvs...)
	ivEspera = append(ivEspera, ciIntervalos...)
	out.Resumo.Lacunas.ParesEsperaEmAberto = paresAbertos
	out.Resumo.Lacunas.ObservacoesCISemCicloOrigem = obsCISemCiclo

	// Tempo ocupado vs espera pela união de intervalos em precisão nativa.
	// Subtrai atividade simultânea do coordenador (ivOcupadoGlobal quando presente, somada a ivOcupado).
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
			// Espera totalmente coberta por atividade vale 0 (distinto de nil/ausente!).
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

	// Tokens por turno (deduplicados, sem replicar por ferramenta).
	var tEnt, tEntLiq, tSai, tCacheL, tCacheE int64
	temEnt, temSai, temCacheL, temCacheE := false, false, false, false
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
	if temEnt {
		out.Resumo.Tokens.Entrada = &tEnt
		out.Resumo.Tokens.EntradaLiquida = &tEntLiq
	}
	if temSai {
		out.Resumo.Tokens.Saida = &tSai
	}
	if temCacheL {
		out.Resumo.Tokens.CacheLeitura = &tCacheL
	}
	if temCacheE {
		out.Resumo.Tokens.CacheEscrita = &tCacheE
	}

	// Cobertura percentual.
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

	// Qualidade e cobertura de revisão independente por SHA e famílias (Matriz #9).
	out.Rodadas = len(revisoes)
	type shaKey struct {
		projeto string
		ref     int
		ciclo   int
		sha     string
	}
	execFamsPorUSCiclo := map[chaveCicloMetrica]map[string]bool{}
	execFamsPorSHA := map[shaKey]map[string]bool{}
	revExigidas := map[shaKey]bool{}
	revExcecao := map[shaKey]bool{}
	for _, c := range controles {
		kCiclo := chaveCicloMetrica{c.projeto, c.ref, c.ciclo}
		if c.papel == "implementacao" && c.familia != "" {
			if execFamsPorUSCiclo[kCiclo] == nil {
				execFamsPorUSCiclo[kCiclo] = map[string]bool{}
			}
			execFamsPorUSCiclo[kCiclo][strings.ToLower(c.familia)] = true
			if c.sha != "" {
				sk := shaKey{c.projeto, c.ref, c.ciclo, strings.ToLower(c.sha)}
				if execFamsPorSHA[sk] == nil {
					execFamsPorSHA[sk] = map[string]bool{}
				}
				execFamsPorSHA[sk][strings.ToLower(c.familia)] = true
			}
		}
		if c.papel == "revisao" && c.sha != "" {
			sk := shaKey{c.projeto, c.ref, c.ciclo, strings.ToLower(c.sha)}
			revExigidas[sk] = true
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
		sk := shaKey{r.Projeto, r.Ref, r.Ciclo, shaStr}
		if shaStr != "" {
			revExigidas[sk] = true
		}
		out.Resumo.Qualidade.RevisoesRealizadas++
		if revExcecao[sk] {
			out.Resumo.Qualidade.RevisoesComExcecaoFamilia++
			continue
		}
		revFam := ""
		if r.Familia != nil {
			revFam = strings.ToLower(*r.Familia)
		}
		execFams := execFamsPorSHA[sk]
		if len(execFams) == 0 {
			execFams = execFamsPorUSCiclo[chaveCicloMetrica{r.Projeto, r.Ref, r.Ciclo}]
		}
		if shaStr == "" || revFam == "" || len(execFams) == 0 {
			out.Resumo.Qualidade.RevisoesSemProvaIndep++
			out.Resumo.Lacunas.RevisoesSemProvaIndep++
			continue
		}
		if !execFams[revFam] {
			out.Resumo.Qualidade.RevisoesIndependentes++
		} else {
			out.Resumo.Qualidade.RevisoesSemProvaIndep++
			out.Resumo.Lacunas.RevisoesSemProvaIndep++
		}
	}
	out.Resumo.Qualidade.RevisoesExigidas = len(revExigidas)
	if out.Resumo.Qualidade.RevisoesRealizadas > out.Resumo.Qualidade.RevisoesExigidas {
		out.Resumo.Qualidade.RevisoesExigidas = out.Resumo.Qualidade.RevisoesRealizadas
	}
	if out.Resumo.Qualidade.RevisoesExigidas > 0 {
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
	out.Resumo.Qualidade.QualidadeCompletaVerificav = out.Resumo.Qualidade.RevisoesSemAchados == 0 && out.Resumo.Qualidade.RevisoesSemProvaIndep == 0

	// Finaliza listas ordenadas.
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
// revisao_inicio->revisao_fim) por (US, ciclo, rodada, referencia) ANTES de cortar pela janela [deT, ateT].
func parearEsperasTelemetria(evs []EventoTelemetria, deT, ateT *time.Time) ([]intervalo, int) {
	grupos := map[chaveCicloMetrica][]EventoTelemetria{}
	for _, e := range evs {
		k := chaveCicloMetrica{e.Projeto, e.Ref, e.Ciclo}
		grupos[k] = append(grupos[k], e)
	}
	type aberto struct {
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
		fechar := func(ab *[]aberto, match func(aberto) bool, fim time.Time) {
			for i, a := range *ab {
				if match(a) && !fim.Before(a.t) {
					if iv, ok := recortarIntervalo(intervalo{inicio: a.t, fim: fim}, deT, ateT); ok {
						out = append(out, iv)
					}
					*ab = append((*ab)[:i], (*ab)[i+1:]...)
					return
				}
			}
		}
		for _, x := range ord {
			switch x.e.Tipo {
			case "despacho":
				if x.e.Papel == nil || *x.e.Papel != "revisao" {
					despAbertos = append(despAbertos, aberto{rodada: rodDe(x.e), t: x.t})
				}
			case "relatorio_disponivel":
				if x.e.Papel == nil || *x.e.Papel != "revisao" {
					r := rodDe(x.e)
					fechar(&despAbertos, func(a aberto) bool { return r == 0 || a.rodada == 0 || a.rodada == r }, x.t)
				}
			case "revisao_inicio":
				revAbertas = append(revAbertas, aberto{rodada: rodDe(x.e), t: x.t})
			case "revisao_fim":
				r := rodDe(x.e)
				fechar(&revAbertas, func(a aberto) bool { return r == 0 || a.rodada == 0 || a.rodada == r }, x.t)
			case "bloqueio":
				bloqAbertos = append(bloqAbertos, aberto{ref: refDe(x.e), t: x.t})
			case "retomada":
				rf := refDe(x.e)
				fechar(&bloqAbertos, func(a aberto) bool { return (rf == "" && a.ref == "") || (rf != "" && a.ref == rf) }, x.t)
			}
		}
		abertosTotal += len(despAbertos) + len(revAbertas) + len(bloqAbertos)
	}
	return out, abertosTotal
}

// --- Comparação por indicador com regra estrita de inconclusividade (Matriz #9) ---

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

// CompararConsumo compara dois resumos de consumo por indicador, marcando como inconclusiva
// qualquer base zero, incompleta, pendente de revalidação ou de recorte não equivalente.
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
	if recAtual.Escopo != "" && recBase.Escopo != "" && recAtual.Escopo != recBase.Escopo {
		motivos = append(motivos, fmt.Sprintf("escopos incompatíveis: atual=%q vs base=%q", recAtual.Escopo, recBase.Escopo))
	}
	if recAtual.AutorizacaoAte != "" && recBase.AutorizacaoAte != "" && recAtual.AutorizacaoAte != recBase.AutorizacaoAte {
		motivos = append(motivos, fmt.Sprintf("limite de autorização distinto: atual=%q vs base=%q", recAtual.AutorizacaoAte, recBase.AutorizacaoAte))
	}
	if len(recAtual.US) > 0 && len(recBase.US) > 0 && !igualSliceStr(recAtual.US, recBase.US) {
		motivos = append(motivos, "conjunto de US divergente entre atual e linha de base")
	}
	if len(recAtual.Fases) > 0 && len(recBase.Fases) > 0 && !igualSliceStr(recAtual.Fases, recBase.Fases) {
		motivos = append(motivos, "conjunto de fases divergente entre atual e linha de base")
	}
	if recAtual.Rodadas > 0 && recBase.Rodadas > 0 && recAtual.Rodadas != recBase.Rodadas {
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
	motivoTokens := ""
	if resAtual.Tokens.TurnosSemUsage > 0 || resBase.Tokens.TurnosSemUsage > 0 {
		motivoTokens = "há turnos sem usage de tokens no recorte"
	}

	comp.Indicadores = []IndicadorComparado{
		compararInd("invocacoes_coordenador", resAtual.InvocacoesCoordenador, resBase.InvocacoesCoordenador, pInvAtual, pInvBase, ""),
		compararInd("chars_resposta_total", resAtual.InvocacoesCoordenador-resAtual.Lacunas.EventosSemCharsResposta, resBase.InvocacoesCoordenador-resBase.Lacunas.EventosSemCharsResposta, resAtual.CharsRespostaTotal, resBase.CharsRespostaTotal, motivoChars),
		compararInd("tempo_ocupado_ms", resAtual.InvocacoesCoordenador-resAtual.Lacunas.EventosSemDuracao, resBase.InvocacoesCoordenador-resBase.Lacunas.EventosSemDuracao, resAtual.TempoOcupadoMS, resBase.TempoOcupadoMS, ""),
		compararInd("tempo_espera_liquido_ms", resAtual.InvocacoesCoordenador, resBase.InvocacoesCoordenador, resAtual.TempoEsperaLiquidoMS, resBase.TempoEsperaLiquidoMS, ""),
		compararInd("tokens_entrada", resAtual.Tokens.TurnosComUsage, resBase.Tokens.TurnosComUsage, resAtual.Tokens.Entrada, resBase.Tokens.Entrada, motivoTokens),
		compararInd("tokens_saida", resAtual.Tokens.TurnosComUsage, resBase.Tokens.TurnosComUsage, resAtual.Tokens.Saida, resBase.Tokens.Saida, motivoTokens),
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
