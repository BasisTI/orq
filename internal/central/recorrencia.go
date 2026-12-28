package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// APITrocarExecutor é a versão mínima da API em que a 3ª recorrência técnica retorna
// trocar_executor diretamente (US #186). Clientes v18..v25 recebem redesenhar_tecnico.
const APITrocarExecutor = 26

func usaTrocarExecutor(ctx context.Context) bool {
	if v, ok := VersaoAPIDoContexto(ctx); ok && v < APITrocarExecutor {
		return false
	}
	return true
}

// Ações de escalada por classe de causa na revisão (US #145, US #158, US #186).
const (
	AcaoClasseCorrigirCaso           = "corrigir_caso"
	AcaoClasseCorrigirComMatriz      = "corrigir_classe_com_matriz"
	AcaoClasseInterromperEDecidir    = "interromper_e_decidir"
	AcaoClasseDecisaoResolvida       = "decisao_resolvida"
	AcaoClasseRedesenharTecnico      = "redesenhar_tecnico"
	AcaoClasseTrocarExecutor         = "trocar_executor"
	AcaoClasseEscalarTecnico         = "escalar_tecnico"
	AcaoClasseBloquearImpedimento    = "bloquear_impedimento"
	NaturezaRecorrenciaTecnica       = "tecnica"
	NaturezaRecorrenciaHumana        = "decisao_humana"
	EstagioAguardandoDecisao         = "aguardando_decisao"
	EstagioRedesenhoTecnico          = "redesenho_tecnico"
	EstagioRedesenhoRegistrado       = "redesenho_registrado"
	EstagioAnalisePendente           = "analise_pendente"
	EstagioAnaliseIndependente       = "analise_independente"
	EstagioTrocaExecutor             = "troca_executor"
	EstagioImpedido                  = "impedido"
	EstagioResolvido                 = "resolvido"
	EstagioEncerradoAdmin            = "encerrado_administrativo"
	CodigoPRJaAprovadaMesmoSHA       = "pr_ja_aprovada_mesmo_sha"
	CodigoDecisaoSemResposta         = "decisao_sem_resposta_humana"
	CodigoPendenciaNaoCorrespondente = "pendencia_nao_correspondente"
	StatusDecisaoClasseAberta        = "aberta"
	StatusDecisaoClasseResolvida     = "resolvida"
	LimiteClasseCausa                = 80
	LimiteVarianteAchado             = 240
	LimiteEvidenciaAchado            = 500
	LimiteAlternativasDecisaoClasse  = 1000
)

// SeveridadesAchado são as severidades aceitas para achados individuais.
var SeveridadesAchado = []string{"bloqueante", "serio", "menor"}

// AchadoRevisao registra um achado individual de revisão com classe de causa e PR específicas,
// separadas de severidade e da causa genérica da devolução.
type AchadoRevisao struct {
	ID           int64   `json:"id"`
	Projeto      string  `json:"projeto"`
	Ref          int     `json:"ref"`
	US           string  `json:"us"`
	OndaID       int64   `json:"onda_id"`
	Ciclo        int     `json:"ciclo"`
	Rodada       int     `json:"rodada"`
	PRURL        string  `json:"pr_url"`
	ClasseCausa  string  `json:"classe_causa"`
	Severidade   string  `json:"severidade"`
	Variante     string  `json:"variante"`
	SHA          *string `json:"sha,omitempty"`
	Modelo       *string `json:"modelo,omitempty"`
	Esforco      *string `json:"esforco,omitempty"`
	Familia      *string `json:"familia,omitempty"`
	Regressao    bool    `json:"regressao"`
	FalsoAceite  bool    `json:"falso_aceite"`
	Evidencia    *string `json:"evidencia,omitempty"`
	RegistradoEm string  `json:"registrado_em"`
}

// NovoAchadoRevisao são os dados de entrada para RegistrarAchadoRevisao.
type NovoAchadoRevisao struct {
	Ciclo                *int    `json:"ciclo,omitempty"`
	Rodada               int     `json:"rodada"`
	PRURL                string  `json:"pr_url"`
	ClasseCausa          string  `json:"classe_causa"`
	Severidade           string  `json:"severidade"`
	Variante             string  `json:"variante"`
	SHA                  *string `json:"sha,omitempty"`
	Modelo               *string `json:"modelo,omitempty"`
	Esforco              *string `json:"esforco,omitempty"`
	Familia              *string `json:"familia,omitempty"`
	Regressao            bool    `json:"regressao,omitempty"`
	FalsoAceite          bool    `json:"falso_aceite,omitempty"`
	Evidencia            *string `json:"evidencia,omitempty"`
	Natureza             string  `json:"natureza,omitempty"`
	Justificativa        *string `json:"justificativa,omitempty"`
	AbrirDecisaoImediata bool    `json:"abrir_decisao_imediata,omitempty"`
}

// PRAprovada registra a aprovação vigente de uma PR específica em um SHA e versão específicos.
type PRAprovada struct {
	ID             int64   `json:"id"`
	Projeto        string  `json:"projeto"`
	Ref            int     `json:"ref"`
	US             string  `json:"us"`
	OndaID         int64   `json:"onda_id"`
	Ciclo          int     `json:"ciclo"`
	PRURL          string  `json:"pr_url"`
	SHA            string  `json:"sha"`
	Rodada         int     `json:"rodada"`
	Versao         int     `json:"versao"`
	Modelo         *string `json:"modelo,omitempty"`
	AprovadaEm     string  `json:"aprovada_em"`
	Vigente        bool    `json:"vigente"`
	ReplayIgnorado bool    `json:"replay_ignorado,omitempty"`
}

// AprovacaoPR são os dados de entrada para AprovarPR.
type AprovacaoPR struct {
	Ciclo  *int    `json:"ciclo,omitempty"`
	Rodada int     `json:"rodada"`
	Versao *int    `json:"versao,omitempty"`
	PRURL  string  `json:"pr_url"`
	SHA    string  `json:"sha"`
	Modelo *string `json:"modelo,omitempty"`
}

// RevisaoClasseDecisao registra um episódio imutável de escalada técnica ou decisão humana
// quando uma classe recorre numa PR/ciclo (cada nova escalada recebe sequência e código únicos).
type RevisaoClasseDecisao struct {
	ID                        int64   `json:"id"`
	Projeto                   string  `json:"projeto"`
	Ref                       int     `json:"ref"`
	US                        string  `json:"us"`
	OndaID                    int64   `json:"onda_id"`
	Ciclo                     int     `json:"ciclo"`
	PRURL                     string  `json:"pr_url"`
	ClasseCausa               string  `json:"classe_causa"`
	Sequencia                 int     `json:"sequencia"`
	EscaladaCodigo            string  `json:"escalada_codigo"`
	PrimeiraRodada            int     `json:"primeira_rodada"`
	PrimeiraEm                string  `json:"primeira_em"`
	EscaladaRodada            *int    `json:"escalada_rodada,omitempty"`
	EscaladaEm                *string `json:"escalada_em,omitempty"`
	PendenciaNumero           *int    `json:"pendencia_numero,omitempty"`
	PendenciaChave            *string `json:"pendencia_chave,omitempty"`
	PendenciaItemCodigo       *string `json:"pendencia_item_codigo,omitempty"`
	PendenciaItemVersao       *int    `json:"pendencia_item_versao,omitempty"`
	Alternativas              *string `json:"alternativas,omitempty"`
	Evidencias                *string `json:"evidencias,omitempty"`
	Status                    string  `json:"status"`
	Natureza                  string  `json:"natureza,omitempty"`
	Estagio                   string  `json:"estagio,omitempty"`
	Justificativa             *string `json:"justificativa,omitempty"`
	LoteRedesenhoID           *string `json:"lote_redesenho_id,omitempty"`
	RedesenhoJSON             *string `json:"redesenho_json,omitempty"`
	RodadaRedesenho           *int    `json:"rodada_redesenho,omitempty"`
	RodadaEscaladaTecnica     *int    `json:"rodada_escalada_tecnica,omitempty"`
	EscaladaTecnicaJSON       *string `json:"escalada_tecnica_json,omitempty"`
	TentativasPosRedesenho    int     `json:"tentativas_pos_redesenho,omitempty"`
	Impedimento               *string `json:"impedimento,omitempty"`
	Responsavel               *string `json:"responsavel,omitempty"`
	ProximaAcao               *string `json:"proxima_acao,omitempty"`
	ReconciliacaoOpID         *string `json:"reconciliacao_op_id,omitempty"`
	ReconciliacaoMotivo       *string `json:"reconciliacao_motivo,omitempty"`
	OrigemLegada              bool    `json:"origem_legada,omitempty"`
	ElegibilidadeTecnica      string  `json:"elegibilidade_tecnica,omitempty"`
	AuditoriaTecnicaEvidencia *string `json:"auditoria_tecnica_evidencia,omitempty"`
	RodadaDecisao             *int    `json:"rodada_decisao,omitempty"`
	DecisaoEm                 *string `json:"decisao_em,omitempty"`
	CriadaEm                  string  `json:"criada_em"`
	AtualizadaEm              string  `json:"atualizada_em"`
}

// DecisaoClasse atualiza/vincula ou resolve a decisão única de um episódio de escalada.
type DecisaoClasse struct {
	Ciclo          *int    `json:"ciclo,omitempty"`
	PRURL          string  `json:"pr_url"`
	ClasseCausa    string  `json:"classe_causa"`
	EscaladaCodigo *string `json:"escalada_codigo,omitempty"`
	PendenciaChave *string `json:"pendencia_chave,omitempty"`
	ItemCodigo     *string `json:"item_codigo,omitempty"`
	Alternativas   *string `json:"alternativas,omitempty"`
	Evidencias     *string `json:"evidencias,omitempty"`
	Resolver       bool    `json:"resolver,omitempty"`
}

// AvaliacaoClasse resume a contagem de ocorrências (por rodadas distintas, mesmo intercaladas
// A/B/A/B/A e preservada em troca de modelo) e a ação de escalada para uma (PR, classe_causa).
type AvaliacaoClasse struct {
	Opcoes              []Opcao               `json:"opcoes,omitempty"`
	PRURL               string                `json:"pr_url"`
	ClasseCausa         string                `json:"classe_causa"`
	Natureza            string                `json:"natureza,omitempty"`
	Estagio             string                `json:"estagio,omitempty"`
	OcorrenciasRodadas  int                   `json:"ocorrencias_rodadas"`
	TotalAchados        int                   `json:"total_achados"`
	Regressoes          int                   `json:"regressoes"`
	FalsosAceites       int                   `json:"falsos_aceites"`
	Rodadas             []int                 `json:"rodadas"`
	VariantesAnteriores []string              `json:"variantes_anteriores"`
	ModelosEnvolvidos   []string              `json:"modelos_envolvidos"`
	Acao                string                `json:"acao"`
	ExigeMatriz         bool                  `json:"exige_matriz"`
	ExigeRedesenho      bool                  `json:"exige_redesenho,omitempty"`
	ExigeDecisao        bool                  `json:"exige_decisao"`
	DecisaoUnica        *RevisaoClasseDecisao `json:"decisao_unica,omitempty"`
}

// ResultadoAchadoRevisao devolve o achado gravado e a avaliação atualizada da classe.
type ResultadoAchadoRevisao struct {
	Achado    AchadoRevisao   `json:"achado"`
	Criado    bool            `json:"criado"`
	Avaliacao AvaliacaoClasse `json:"avaliacao"`
}

// FiltroRecorrencia restringe ConsultarRecorrencia.
type FiltroRecorrencia struct {
	OndaID  int64    `json:"onda_id,omitempty"`
	Projeto string   `json:"projeto,omitempty"`
	US      *refs.US `json:"us,omitempty"`
	Ciclo   int      `json:"ciclo,omitempty"`
	PRURL   string   `json:"pr_url,omitempty"`
}

// RelatorioRecorrencia consolida achados, avaliações por (PR, classe), PRs aprovadas e decisões.
type RelatorioRecorrencia struct {
	Achados      []AchadoRevisao        `json:"achados"`
	Avaliacoes   []AvaliacaoClasse      `json:"avaliacoes"`
	PRsAprovadas []PRAprovada           `json:"prs_aprovadas"`
	Decisoes     []RevisaoClasseDecisao `json:"decisoes"`
}

func normalizarClasseCausa(s string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(s))
	if c == "" || utf8.RuneCountInString(c) > LimiteClasseCausa {
		return "", uso("--classe inválida", fmt.Sprintf("use um slug de 1 a %d caracteres (ex.: aceite_indevido_ci)", LimiteClasseCausa))
	}
	for _, r := range c {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return "", uso(fmt.Sprintf("--classe %q inválida", s), "use apenas letras minúsculas, dígitos, '_', '-' ou '.'")
		}
	}
	return c, nil
}

func normalizarPRURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", uso("--pr obrigatório", "informe a URL completa da PR ou MR")
	}
	// O10 R12: identidade canônica única da PR em todas as leituras e escritas (esquema https, host sem
	// porta padrão, caixa da forja): http://, :443, BasisTI/basisti, barra final e query são a mesma PR.
	id, err := refs.IdentidadePR(raw)
	if err != nil {
		return "", uso(err.Error(), "informe uma URL válida de PR (GitHub) ou MR (GitLab)")
	}
	return id, nil
}

func validarNovoAchado(n *NovoAchadoRevisao) error {
	if n.Ciclo != nil && *n.Ciclo < 1 {
		return uso("--ciclo precisa ser 1 ou mais", "")
	}
	if n.Rodada < 1 {
		return uso("--rodada precisa ser 1 ou mais", "")
	}
	var err error
	if n.PRURL, err = normalizarPRURL(n.PRURL); err != nil {
		return err
	}
	if n.ClasseCausa, err = normalizarClasseCausa(n.ClasseCausa); err != nil {
		return err
	}
	sev := strings.ToLower(strings.TrimSpace(n.Severidade))
	if sev == "sério" {
		sev = "serio"
	}
	if !contem(SeveridadesAchado, sev) {
		return uso(fmt.Sprintf("--severidade %q inválida", n.Severidade), "use bloqueante, serio ou menor")
	}
	n.Severidade = sev
	v := strings.TrimSpace(n.Variante)
	if v == "" || temControle(v) || utf8.RuneCountInString(v) > LimiteVarianteAchado {
		return uso("--variante inválida", fmt.Sprintf("informe uma descrição curta de até %d caracteres", LimiteVarianteAchado))
	}
	n.Variante = v
	if n.SHA, err = normalizarSHAOpt(n.SHA); err != nil {
		return err
	}
	if err = validarModelo("--modelo", n.Modelo); err != nil {
		return err
	}
	if err = validarModelo("--esforco", n.Esforco); err != nil {
		return err
	}
	if n.Familia != nil {
		if err = validarModelo("--familia", n.Familia); err != nil {
			return err
		}
		f := strings.ToLower(*n.Familia)
		n.Familia = &f
	}
	if n.Evidencia, err = normalizarTextoCurto("--evidencia", n.Evidencia, LimiteEvidenciaAchado); err != nil {
		return err
	}
	if n.Natureza != "" {
		nat := strings.ToLower(strings.TrimSpace(n.Natureza))
		if nat != NaturezaRecorrenciaTecnica && nat != NaturezaRecorrenciaHumana {
			return uso(fmt.Sprintf("--natureza %q inválida", n.Natureza), "use tecnica ou decisao_humana")
		}
		n.Natureza = nat
	}
	if n.Justificativa, err = normalizarTextoCurto("--justificativa", n.Justificativa, LimiteEvidenciaAchado); err != nil {
		return err
	}
	if n.AbrirDecisaoImediata && n.Natureza != NaturezaRecorrenciaHumana {
		return uso("--decisao-humana imediata exige --natureza decisao_humana", "")
	}
	return nil
}

func shasIguais(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) >= 7 && len(b) >= 7 {
		return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
	}
	return false
}

func scanAchado(scan func(dest ...any) error) (AchadoRevisao, error) {
	var a AchadoRevisao
	if err := scan(
		&a.ID, &a.Projeto, &a.Ref, &a.OndaID, &a.Ciclo, &a.Rodada,
		&a.PRURL, &a.ClasseCausa, &a.Severidade, &a.Variante,
		&a.SHA, &a.Modelo, &a.Esforco, &a.Familia, &a.Regressao, &a.FalsoAceite,
		&a.Evidencia, &a.RegistradoEm,
	); err != nil {
		return AchadoRevisao{}, err
	}
	a.US = refs.US{Projeto: a.Projeto, Ref: a.Ref}.Chave()
	return a, nil
}

func scanPRAprovada(scan func(dest ...any) error) (PRAprovada, error) {
	var p PRAprovada
	if err := scan(&p.ID, &p.Projeto, &p.Ref, &p.OndaID, &p.Ciclo, &p.PRURL, &p.SHA, &p.Rodada, &p.Versao, &p.Modelo, &p.AprovadaEm); err != nil {
		return PRAprovada{}, err
	}
	p.US = refs.US{Projeto: p.Projeto, Ref: p.Ref}.Chave()
	p.Vigente = true
	return p, nil
}

const colsDecisaoClasse = `id, projeto, ref, onda_id, ciclo, pr_url, classe_causa,
	sequencia, escalada_codigo, primeira_rodada, primeira_em, escalada_rodada, escalada_em,
	pendencia_numero, pendencia_chave, pendencia_item_codigo, pendencia_item_versao, alternativas, evidencias,
	status, natureza, estagio, justificativa, lote_redesenho_id, redesenho_json, rodada_redesenho,
	rodada_escalada_tecnica, escalada_tecnica_json, tentativas_pos_redesenho, impedimento, responsavel, proxima_acao,
	reconciliacao_op_id, reconciliacao_motivo, origem_legada, elegibilidade_tecnica, auditoria_tecnica_evidencia, rodada_decisao, decisao_em, criada_em, atualizada_em`

func colsDecisaoClasseAlias(alias string) string {
	partes := strings.Split(colsDecisaoClasse, ",")
	for i, p := range partes {
		partes[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(partes, ", ")
}

func scanDecisaoClasse(scan func(dest ...any) error) (RevisaoClasseDecisao, error) {
	var d RevisaoClasseDecisao
	if err := scan(
		&d.ID, &d.Projeto, &d.Ref, &d.OndaID, &d.Ciclo, &d.PRURL, &d.ClasseCausa,
		&d.Sequencia, &d.EscaladaCodigo, &d.PrimeiraRodada, &d.PrimeiraEm, &d.EscaladaRodada, &d.EscaladaEm,
		&d.PendenciaNumero, &d.PendenciaChave, &d.PendenciaItemCodigo, &d.PendenciaItemVersao, &d.Alternativas, &d.Evidencias,
		&d.Status, &d.Natureza, &d.Estagio, &d.Justificativa, &d.LoteRedesenhoID, &d.RedesenhoJSON, &d.RodadaRedesenho,
		&d.RodadaEscaladaTecnica, &d.EscaladaTecnicaJSON, &d.TentativasPosRedesenho, &d.Impedimento, &d.Responsavel, &d.ProximaAcao,
		&d.ReconciliacaoOpID, &d.ReconciliacaoMotivo, &d.OrigemLegada, &d.ElegibilidadeTecnica, &d.AuditoriaTecnicaEvidencia, &d.RodadaDecisao, &d.DecisaoEm,
		&d.CriadaEm, &d.AtualizadaEm,
	); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	d.US = refs.US{Projeto: d.Projeto, Ref: d.Ref}.Chave()
	return d, nil
}

func gerarCodigoEscalada(projeto string, ref, ciclo int, prURL, classe string, sequencia int) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(prURL))))
	hash6 := hex.EncodeToString(sum[:])[:6]
	return fmt.Sprintf("esc-%s-%d-c%d-%s-%s-e%d", strings.ToLower(projeto), ref, ciclo, hash6, strings.ToLower(classe), sequencia)
}

var (
	reCodigoEscalada = regexp.MustCompile(`(?i)\besc-[a-z0-9._-]+-e[0-9]+\b`)
	reRefPRCurta     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_/-])([a-z0-9_.-]+)#([0-9]+)\b`)
	reURLPRouMR      = regexp.MustCompile(`(?i)https?://[^\s)>\]"']+/(?:pull|merge_requests)/([0-9]+)`)
)

func extrairRepoENumPR(prURL string) (repo string, num string) {
	u := strings.ToLower(strings.TrimSpace(prURL))
	u = strings.TrimRight(u, "/")
	for _, sep := range []string{"/pull/", "/merge_requests/"} {
		if idx := strings.Index(u, sep); idx > 0 {
			numPart := u[idx+len(sep):]
			if slash := strings.IndexByte(numPart, '/'); slash >= 0 {
				numPart = numPart[:slash]
			}
			prefix := strings.TrimSuffix(u[:idx], "/-")
			if last := strings.LastIndexByte(prefix, '/'); last >= 0 {
				repo = prefix[last+1:]
			}
			return repo, numPart
		}
	}
	return "", ""
}

func corpusCasaPR(corpus, prURL string) (casaAlvo bool, mencionaOutraPR bool) {
	cLower := strings.ToLower(corpus)
	prLower := strings.ToLower(prURL)
	repoAlvo, numAlvo := extrairRepoENumPR(prLower)
	if strings.Contains(cLower, prLower) {
		casaAlvo = true
	}
	// Confere todas as URLs de PR/MR no corpus.
	for _, m := range reURLPRouMR.FindAllString(cLower, -1) {
		r, n := extrairRepoENumPR(m)
		if r == repoAlvo && n == numAlvo && r != "" && n != "" {
			casaAlvo = true
		} else if r != "" && n != "" {
			mencionaOutraPR = true
		}
	}
	// Confere referências curtas <repo>#<num> (ignorando chaves de pendência como #P1).
	for _, sm := range reRefPRCurta.FindAllStringSubmatch(cLower, -1) {
		r, n := sm[1], sm[2]
		if r == repoAlvo && n == numAlvo && r != "" && n != "" {
			casaAlvo = true
		} else if r != "" && n != "" {
			mencionaOutraPR = true
		}
	}
	return casaAlvo, mencionaOutraPR
}

func avaliarClasseDeAchados(prURL, classe string, achados []AchadoRevisao, dec *RevisaoClasseDecisao, naturezaPedido string, abrirImediata, trocarNaTerceira bool) AvaliacaoClasse {
	acaoTerceiraTecnica := AcaoClasseRedesenharTecnico
	if trocarNaTerceira {
		acaoTerceiraTecnica = AcaoClasseTrocarExecutor
	}
	rodadasSet := map[int]bool{}
	modelosSet := map[string]bool{}
	variantes := []string{}
	var regressoes, falsosAceites int
	maxRodada := 0
	for _, a := range achados {
		rodadasSet[a.Rodada] = true
		if a.Rodada > maxRodada {
			maxRodada = a.Rodada
		}
		if a.Regressao {
			regressoes++
		}
		if a.FalsoAceite {
			falsosAceites++
		}
		if a.Modelo != nil && *a.Modelo != "" {
			modelosSet[*a.Modelo] = true
		}
		variantes = append(variantes, fmt.Sprintf("r%d: %s", a.Rodada, a.Variante))
	}
	rodadas := make([]int, 0, len(rodadasSet))
	for r := range rodadasSet {
		rodadas = append(rodadas, r)
	}
	sort.Ints(rodadas)
	modelos := make([]string, 0, len(modelosSet))
	for m := range modelosSet {
		modelos = append(modelos, m)
	}
	sort.Strings(modelos)

	// Natureza efetiva: episódio aberto existente NUNCA muda de natureza por omissão ou replay.
	// Sem episódio aberto e sem --natureza explícita, o padrão para novas ocorrências é sempre
	// técnica (US #188); para episódio já resolvido sem novas ocorrências (ocApos == 0), preserva
	// a natureza histórica do episódio resolvido na leitura.
	natureza := naturezaPedido
	if dec != nil && dec.Status == StatusDecisaoClasseAberta && dec.Natureza != "" {
		natureza = dec.Natureza
	}
	if natureza == "" {
		if dec != nil && dec.Status == StatusDecisaoClasseResolvida && dec.Natureza != "" {
			ocApos := 0
			if dec.RodadaDecisao != nil {
				for _, r := range rodadas {
					if r > *dec.RodadaDecisao {
						ocApos++
					}
				}
			}
			if ocApos == 0 {
				natureza = dec.Natureza
			} else {
				natureza = NaturezaRecorrenciaTecnica
			}
		} else {
			natureza = NaturezaRecorrenciaTecnica
		}
	}

	oc := len(rodadas)
	acao := AcaoClasseCorrigirCaso
	estagio := ""
	exigeMatriz := false
	exigeRedesenho := false
	exigeDecisao := false

	if dec != nil && dec.Status == StatusDecisaoClasseResolvida && dec.RodadaDecisao != nil {
		// O2: distingue bloqueio aberto de desenho já decidido, preservando histórico total.
		ocApos := 0
		for _, r := range rodadas {
			if r > *dec.RodadaDecisao {
				ocApos++
			}
		}
		switch {
		case ocApos == 0:
			acao = AcaoClasseDecisaoResolvida
			estagio = EstagioResolvido
		case ocApos == 1 && !abrirImediata:
			acao = AcaoClasseCorrigirCaso
		case ocApos == 2 && !abrirImediata:
			acao = AcaoClasseCorrigirComMatriz
			exigeMatriz = true
		default:
			if natureza == NaturezaRecorrenciaTecnica {
				acao = acaoTerceiraTecnica
				estagio = EstagioRedesenhoTecnico
				exigeRedesenho = true
			} else {
				acao = AcaoClasseInterromperEDecidir
				estagio = EstagioAguardandoDecisao
				exigeDecisao = true
			}
		}
	} else if dec != nil && dec.Status == StatusDecisaoClasseAberta {
		if dec.Natureza == NaturezaRecorrenciaTecnica {
			estagio = dec.Estagio
			switch dec.Estagio {
			case EstagioRedesenhoTecnico:
				acao = acaoTerceiraTecnica
				exigeRedesenho = true
			case EstagioRedesenhoRegistrado:
				if dec.RodadaRedesenho != nil && maxRodada > *dec.RodadaRedesenho {
					acao = AcaoClasseEscalarTecnico
					estagio = EstagioAnalisePendente
				} else {
					acao = AcaoClasseCorrigirComMatriz
					exigeMatriz = true
				}
			case EstagioAnalisePendente:
				acao = AcaoClasseEscalarTecnico
			case EstagioAnaliseIndependente, EstagioTrocaExecutor:
				if dec.RodadaEscaladaTecnica != nil && maxRodada > *dec.RodadaEscaladaTecnica {
					acao = AcaoClasseBloquearImpedimento
					estagio = EstagioImpedido
				} else {
					acao = AcaoClasseCorrigirComMatriz
					exigeMatriz = true
				}
			case EstagioImpedido:
				acao = AcaoClasseBloquearImpedimento
			default:
				acao = acaoTerceiraTecnica
				exigeRedesenho = true
			}
		} else {
			acao = AcaoClasseInterromperEDecidir
			estagio = EstagioAguardandoDecisao
			exigeDecisao = true
		}
	} else if abrirImediata && natureza == NaturezaRecorrenciaHumana {
		acao = AcaoClasseInterromperEDecidir
		estagio = EstagioAguardandoDecisao
		exigeDecisao = true
	} else if oc == 2 {
		acao = AcaoClasseCorrigirComMatriz
		exigeMatriz = true
	} else if oc >= 3 {
		if natureza == NaturezaRecorrenciaTecnica {
			acao = acaoTerceiraTecnica
			estagio = EstagioRedesenhoTecnico
			exigeRedesenho = true
		} else {
			acao = AcaoClasseInterromperEDecidir
			estagio = EstagioAguardandoDecisao
			exigeDecisao = true
		}
	}
	var opcoes []Opcao
	if exigeDecisao {
		opcoes = opcoesEpisodio(classe)
	}
	return AvaliacaoClasse{
		Opcoes:              opcoes,
		PRURL:               prURL,
		ClasseCausa:         classe,
		Natureza:            natureza,
		Estagio:             estagio,
		OcorrenciasRodadas:  oc,
		TotalAchados:        len(achados),
		Regressoes:          regressoes,
		FalsosAceites:       falsosAceites,
		Rodadas:             rodadas,
		VariantesAnteriores: variantes,
		ModelosEnvolvidos:   modelos,
		Acao:                acao,
		ExigeMatriz:         exigeMatriz,
		ExigeRedesenho:      exigeRedesenho,
		ExigeDecisao:        exigeDecisao,
		DecisaoUnica:        dec,
	}
}

// AprovarPR registra a aprovação de uma PR específica em um SHA e versão específicos,
// gravando o histórico imutável (revisao_pr_aprovacao_hist) e preservando a aprovação mais recente
// contra replay de rodada, versão ou SHA anterior da mesma rodada (O3).
func (s *Store) AprovarPR(ctx context.Context, coord *Coordenador, ref refs.US, a AprovacaoPR) (PRAprovada, error) {
	if a.Ciclo != nil && *a.Ciclo < 1 {
		return PRAprovada{}, uso("--ciclo precisa ser 1 ou mais", "")
	}
	if a.Rodada < 1 {
		return PRAprovada{}, uso("--rodada precisa ser 1 ou mais", "")
	}
	if a.Versao != nil && *a.Versao < 1 {
		return PRAprovada{}, uso("--versao precisa ser 1 ou mais", "")
	}
	var err error
	if a.PRURL, err = normalizarPRURL(a.PRURL); err != nil {
		return PRAprovada{}, err
	}
	shaNorm, err := normalizarSHAOpt(&a.SHA)
	if err != nil || shaNorm == nil {
		return PRAprovada{}, uso("--sha obrigatório e válido (7 a 40 hex)", "")
	}
	a.SHA = *shaNorm
	if err = validarModelo("--modelo", a.Modelo); err != nil {
		return PRAprovada{}, err
	}
	var out PRAprovada
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if a.Ciclo != nil {
			ciclo = *a.Ciclo
		}
		novaVersao := 1
		if a.Versao != nil {
			novaVersao = *a.Versao
		}
		// O3 R5: preserva ordem e histórico imutável em AprovarPR:
		// 1) avanço explícito de versão no mesmo SHA (v1 aaaaaaa -> v3 aaaaaaa) atualiza a versão vigente;
		// 2) replay de rodada/versão/SHA anterior nunca sobrescreve a aprovação vigente;
		// 3) após invalidação por achado em rodada posterior (ex.: R1 aprovou A, R2 achou B),
		//    replay de aprovação antiga (R1 A) NÃO restaura a aprovação invalidada!
		rowEx := tx.QueryRowContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, pr_url, sha, rodada, versao, modelo, aprovada_em
			FROM revisao_pr_aprovacao WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
			alvo.Projeto, alvo.Ref, ciclo, a.PRURL)
		if ex, errEx := scanPRAprovada(rowEx.Scan); errEx == nil {
			if a.Rodada < ex.Rodada {
				ex.ReplayIgnorado = true
				out = ex
				return nil
			}
			if a.Rodada == ex.Rodada {
				if shasIguais(a.SHA, ex.SHA) {
					if a.Versao != nil && *a.Versao > ex.Versao {
						novaVersao = *a.Versao
					} else {
						out = ex
						return nil
					}
				} else if a.Versao != nil {
					if *a.Versao <= ex.Versao {
						ex.ReplayIgnorado = true
						out = ex
						return nil
					}
					novaVersao = *a.Versao
				} else {
					// Verifica no histórico imutável se este SHA já foi aprovado antes nesta rodada (replay fora de ordem).
					rowsH, errH := tx.QueryContext(ctx, `SELECT sha FROM revisao_pr_aprovacao_hist
						WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND rodada = ?`,
						alvo.Projeto, alvo.Ref, ciclo, a.PRURL, a.Rodada)
					if errH != nil {
						return errH
					}
					jaVisto := false
					for rowsH.Next() {
						var shaH string
						if errS := rowsH.Scan(&shaH); errS != nil {
							rowsH.Close()
							return errS
						}
						if shasIguais(shaH, a.SHA) {
							jaVisto = true
							break
						}
					}
					rowsH.Close()
					if errH := rowsH.Err(); errH != nil {
						return errH
					}
					if jaVisto {
						ex.ReplayIgnorado = true
						out = ex
						return nil
					}
					novaVersao = ex.Versao + 1
				}
			}
		} else if errEx != sql.ErrNoRows {
			return errEx
		} else {
			// O3 R8: a ordem das rodadas vale SEMPRE, inclusive na 1ª aprovação recebida (sem histórico prévio)!
			// Se já existe achado em rodada posterior (maxRodAch > a.Rodada), uma aprovação atrasada de rodada
			// anterior (ex.: R2 após achado R3) JAMAIS pode entrar na tabela vigente nem bloquear rodadas futuras!
			var maxRodAch int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rodada), 0) FROM revisao_achado
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
				alvo.Projeto, alvo.Ref, ciclo, a.PRURL).Scan(&maxRodAch); err != nil {
				return err
			}
			if maxRodAch > a.Rodada {
				rowH := tx.QueryRowContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, pr_url, sha, rodada, versao, modelo, aprovada_em
					FROM revisao_pr_aprovacao_hist
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?
					ORDER BY rodada DESC, versao DESC, id DESC LIMIT 1`,
					alvo.Projeto, alvo.Ref, ciclo, a.PRURL)
				if hist, errH := scanPRAprovada(rowH.Scan); errH == nil {
					hist.Vigente = false
					hist.ReplayIgnorado = true
					out = hist
					return nil
				}
				out = PRAprovada{
					Projeto:        alvo.Projeto,
					Ref:            alvo.Ref,
					US:             alvo.Chave(),
					OndaID:         alvo.ondaID,
					Ciclo:          ciclo,
					PRURL:          a.PRURL,
					SHA:            a.SHA,
					Rodada:         a.Rodada,
					Versao:         0,
					Modelo:         a.Modelo,
					Vigente:        false,
					ReplayIgnorado: true,
				}
				return nil
			}
		}

		agora := s.agora()
		// Grava no histórico imutável (append-only).
		if _, err := tx.ExecContext(ctx, `INSERT INTO revisao_pr_aprovacao_hist
			(projeto, ref, onda_id, ciclo, pr_url, sha, rodada, versao, modelo, aprovada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, a.PRURL, a.SHA, a.Rodada, novaVersao, a.Modelo, agora); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO revisao_pr_aprovacao
			(projeto, ref, onda_id, ciclo, pr_url, sha, rodada, versao, modelo, aprovada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (projeto, ref, ciclo, pr_url) DO UPDATE SET
				sha = EXCLUDED.sha,
				rodada = EXCLUDED.rodada,
				versao = EXCLUDED.versao,
				modelo = EXCLUDED.modelo,
				aprovada_em = EXCLUDED.aprovada_em`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, a.PRURL, a.SHA, a.Rodada, novaVersao, a.Modelo, agora); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, pr_url, sha, rodada, versao, modelo, aprovada_em
			FROM revisao_pr_aprovacao WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
			alvo.Projeto, alvo.Ref, ciclo, a.PRURL)
		out, err = scanPRAprovada(row.Scan)
		if err != nil {
			return err
		}
		det := map[string]any{
			"ciclo":  out.Ciclo,
			"rodada": out.Rodada,
			"versao": out.Versao,
			"pr_url": out.PRURL,
			"sha":    out.SHA,
		}
		if out.Modelo != nil {
			det["modelo"] = *out.Modelo
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.pr_aprovada", detalhe: det,
		})
	})
	return out, err
}

// RegistrarAchadoRevisao grava um achado com classe de causa por PR, separado de severidade e da
// causa genérica de devolução, avalia a recorrência (incluindo A/B/A/B/A e troca de modelo),
// protege PR já aprovada com SHA inalterado e abre uma única decisão na 3ª ocorrência.
func (s *Store) RegistrarAchadoRevisao(ctx context.Context, coord *Coordenador, ref refs.US, n NovoAchadoRevisao) (ResultadoAchadoRevisao, error) {
	if err := validarNovoAchado(&n); err != nil {
		return ResultadoAchadoRevisao{}, err
	}
	if n.Familia == nil && n.Modelo != nil {
		if f, ok := FamiliaDe(*n.Modelo); ok {
			n.Familia = &f.Chave
		}
	}
	var out ResultadoAchadoRevisao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if n.Ciclo != nil {
			ciclo = *n.Ciclo
		}

		// O3: verifica PRIMEIRO se é replay idêntico de um achado já registrado.
		// Replay ou evento histórico nunca pode apagar aprovação posterior de PR!
		rowEx := tx.QueryRowContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, rodada, pr_url, classe_causa, severidade, variante,
			sha, modelo, esforco, familia, regressao, falso_aceite, evidencia, registrado_em
			FROM revisao_achado
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND pr_url = ? AND classe_causa = ? AND variante = ?`,
			alvo.Projeto, alvo.Ref, ciclo, n.Rodada, n.PRURL, n.ClasseCausa, n.Variante)
		achEx, errEx := scanAchado(rowEx.Scan)
		criado := false
		var ach AchadoRevisao
		agora := s.agora()
		if errEx == nil {
			mesmoSHA := reflect.DeepEqual(n.SHA, achEx.SHA) || n.SHA != nil && achEx.SHA != nil && shasIguais(*n.SHA, *achEx.SHA)
			if !mesmoSHA || n.Severidade != achEx.Severidade || n.Regressao != achEx.Regressao || n.FalsoAceite != achEx.FalsoAceite || !reflect.DeepEqual(n.Modelo, achEx.Modelo) || !reflect.DeepEqual(n.Familia, achEx.Familia) || !reflect.DeepEqual(n.Esforco, achEx.Esforco) || !reflect.DeepEqual(n.Evidencia, achEx.Evidencia) {
				return conflito(CodigoChaveIdempotenteDiv, "achado já registrado com conteúdo diferente", "confira a rodada e a variante originais")
			}
			// Replay idêntico: preserva aprovação intacta.
			ach = achEx
		} else if errEx != sql.ErrNoRows {
			return errEx
		} else {
			// Achado novo: preserva PR já aprovada com SHA inalterado e nunca invalida aprovação
			// posterior a partir de rodada histórica (n.Rodada <= rodadaAprov).
			var shaAprov string
			var rodadaAprov int
			errAp := tx.QueryRowContext(ctx, `SELECT sha, rodada FROM revisao_pr_aprovacao WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
				alvo.Projeto, alvo.Ref, ciclo, n.PRURL).Scan(&shaAprov, &rodadaAprov)
			if errAp == nil {
				if n.SHA == nil || shasIguais(shaAprov, *n.SHA) {
					return &output.Error{
						Code:     CodigoPRJaAprovadaMesmoSHA,
						Cause:    fmt.Sprintf("PR %s já foi aprovada na rodada %d no SHA %s e não pode ser reaberta com SHA inalterado", n.PRURL, rodadaAprov, shaAprov),
						Recovery: "preserve a PR aprovada e acompanhe apenas PRs pendentes, ou informe o novo SHA caso haja novo commit",
						Exit:     output.ExitConflict,
					}
				}
				// Somente um commit novo em rodada posterior (n.Rodada > rodadaAprov) invalida a aprovação anterior.
				if n.Rodada > rodadaAprov {
					if _, err := tx.ExecContext(ctx, `DELETE FROM revisao_pr_aprovacao WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
						alvo.Projeto, alvo.Ref, ciclo, n.PRURL); err != nil {
						return err
					}
				}
			} else if errAp != sql.ErrNoRows {
				return errAp
			}

			familia := n.Familia

			resIns, err := tx.ExecContext(ctx, `INSERT INTO revisao_achado
				(projeto, ref, onda_id, ciclo, rodada, pr_url, classe_causa, severidade, variante,
				 sha, modelo, esforco, familia, regressao, falso_aceite, evidencia, registrado_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (projeto, ref, ciclo, rodada, pr_url, classe_causa, variante) DO NOTHING`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, n.Rodada, n.PRURL, n.ClasseCausa, n.Severidade, n.Variante,
				n.SHA, n.Modelo, n.Esforco, familia, n.Regressao, n.FalsoAceite, n.Evidencia, agora)
			if err != nil {
				return err
			}
			affected, _ := resIns.RowsAffected()
			criado = affected > 0

			rowAch := tx.QueryRowContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, rodada, pr_url, classe_causa, severidade, variante,
				sha, modelo, esforco, familia, regressao, falso_aceite, evidencia, registrado_em
				FROM revisao_achado
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ? AND pr_url = ? AND classe_causa = ? AND variante = ?`,
				alvo.Projeto, alvo.Ref, ciclo, n.Rodada, n.PRURL, n.ClasseCausa, n.Variante)
			ach, err = scanAchado(rowAch.Scan)
			if err != nil {
				return err
			}
		}

		// Carrega todos os achados da mesma (US, ciclo, pr_url, classe_causa) para contar ocorrências
		// por rodada (A/B/A/B/A e troca de modelo preservados).
		rows, err := tx.QueryContext(ctx, `SELECT id, projeto, ref, onda_id, ciclo, rodada, pr_url, classe_causa, severidade, variante,
			sha, modelo, esforco, familia, regressao, falso_aceite, evidencia, registrado_em
			FROM revisao_achado
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?
			ORDER BY rodada, id`, alvo.Projeto, alvo.Ref, ciclo, n.PRURL, n.ClasseCausa)
		if err != nil {
			return err
		}
		var todos []AchadoRevisao
		for rows.Next() {
			item, err := scanAchado(rows.Scan)
			if err != nil {
				rows.Close()
				return err
			}
			todos = append(todos, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		var decPtr *RevisaoClasseDecisao
		rowDec := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
			FROM revisao_classe_decisao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?
			ORDER BY sequencia DESC LIMIT 1`,
			alvo.Projeto, alvo.Ref, ciclo, n.PRURL, n.ClasseCausa)
		if d, errD := scanDecisaoClasse(rowDec.Scan); errD == nil {
			decPtr = &d
		} else if errD != sql.ErrNoRows {
			return errD
		}

		aval := avaliarClasseDeAchados(n.PRURL, n.ClasseCausa, todos, decPtr, n.Natureza, n.AbrirDecisaoImediata, usaTrocarExecutor(ctx))

		// O2 + O9 + S5 + US #158: cria episódio imutável tanto para decisão humana quanto
		// explicitamente para recorrência técnica (3ª ocorrência -> redesenho_tecnico).
		precisaNovoEpisodio := (aval.ExigeDecisao || aval.ExigeRedesenho) && (decPtr == nil || decPtr.Status == StatusDecisaoClasseResolvida) && len(todos) > 0
		if precisaNovoEpisodio {
			seq := 1
			primRodada := todos[0].Rodada
			primEm := todos[0].RegistradoEm
			if decPtr != nil {
				seq = decPtr.Sequencia + 1
				if decPtr.RodadaDecisao != nil {
					for _, a := range todos {
						if a.Rodada > *decPtr.RodadaDecisao {
							primRodada = a.Rodada
							primEm = a.RegistradoEm
							break
						}
					}
				}
			}
			escCodigo := gerarCodigoEscalada(alvo.Projeto, alvo.Ref, ciclo, n.PRURL, n.ClasseCausa, seq)
			evResumo := strings.Join(aval.VariantesAnteriores, "; ")
			if utf8.RuneCountInString(evResumo) > LimiteEvidenciaAchado {
				evResumo = string([]rune(evResumo)[:LimiteEvidenciaAchado])
			}
			natGrav := aval.Natureza
			estGrav := EstagioAguardandoDecisao
			if natGrav == NaturezaRecorrenciaTecnica {
				estGrav = EstagioRedesenhoTecnico
			}
			// B8 (R4): origem_legada=TRUE é exclusiva de registros pré-existentes migrados do schema < 30
			// pela migration 0030. Nenhum episódio novo criado na v16 recebe origem_legada=TRUE, mesmo
			// quando --natureza é omitida (evita reclassificação indevida de histórico humano atual).
			origemLegada := false
			if _, err := tx.ExecContext(ctx, `INSERT INTO revisao_classe_decisao
				(projeto, ref, onda_id, ciclo, pr_url, classe_causa, sequencia, escalada_codigo,
				 primeira_rodada, primeira_em, escalada_rodada, escalada_em, evidencias, status, natureza, estagio, justificativa, origem_legada, criada_em, atualizada_em)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (projeto, ref, ciclo, pr_url, classe_causa, sequencia) DO NOTHING`,
				alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, n.PRURL, n.ClasseCausa, seq, escCodigo,
				primRodada, primEm, n.Rodada, agora, evResumo,
				StatusDecisaoClasseAberta, natGrav, estGrav, n.Justificativa, origemLegada, agora, agora); err != nil {
				return err
			}
			rowDec2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ? AND sequencia = ?`,
				alvo.Projeto, alvo.Ref, ciclo, n.PRURL, n.ClasseCausa, seq)
			d2, errD2 := scanDecisaoClasse(rowDec2.Scan)
			if errD2 != nil {
				return errD2
			}
			aval.DecisaoUnica = &d2
			if err := s.registrar(ctx, tx, evento{
				coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
				tipo: "us.classe_escalada",
				detalhe: map[string]any{
					"ciclo":           ciclo,
					"rodada":          n.Rodada,
					"pr_url":          n.PRURL,
					"classe_causa":    n.ClasseCausa,
					"sequencia":       seq,
					"escalada_codigo": escCodigo,
					"natureza":        natGrav,
					"estagio":         estGrav,
					"ocorrencias":     aval.OcorrenciasRodadas,
					"acao":            aval.Acao,
				},
			}); err != nil {
				return err
			}
		} else if decPtr != nil && decPtr.Status == StatusDecisaoClasseAberta && decPtr.Natureza == NaturezaRecorrenciaTecnica && criado {
			// US #158: persistência em rodada posterior ao redesenho ou à única intervenção técnica
			// avança estágio de forma monotônica (mesma rodada ou replay nunca avançam estágio).
			if decPtr.Estagio == EstagioRedesenhoRegistrado && decPtr.RodadaRedesenho != nil && n.Rodada > *decPtr.RodadaRedesenho {
				if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
					SET estagio = ?, atualizada_em = ? WHERE id = ?`,
					EstagioAnalisePendente, agora, decPtr.ID); err != nil {
					return err
				}
				decPtr.Estagio = EstagioAnalisePendente
				decPtr.AtualizadaEm = agora
				aval.DecisaoUnica = decPtr
				aval.Estagio = EstagioAnalisePendente
				aval.Acao = AcaoClasseEscalarTecnico
				if err := s.registrar(ctx, tx, evento{
					coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
					tipo: "us.classe_escalada_tecnica",
					detalhe: map[string]any{
						"ciclo":           ciclo,
						"rodada":          n.Rodada,
						"pr_url":          n.PRURL,
						"classe_causa":    n.ClasseCausa,
						"escalada_codigo": decPtr.EscaladaCodigo,
						"estagio":         EstagioAnalisePendente,
					},
				}); err != nil {
					return err
				}
			} else if (decPtr.Estagio == EstagioAnaliseIndependente || decPtr.Estagio == EstagioTrocaExecutor) &&
				decPtr.RodadaEscaladaTecnica != nil && n.Rodada > *decPtr.RodadaEscaladaTecnica {
				imp := "persistencia_pos_redesenho_e_intervencao"
				if decPtr.OndaID != alvo.ondaID {
					return conflito("onda_divergente", "classe pertence a outra onda", "")
				}
				resp := alvo.coordenador
				prox := "revisar impedimento tecnico ou abrir decisao humana consolidada de escopo/autorizacao"
				if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
					SET estagio = ?, impedimento = ?, responsavel = ?, proxima_acao = ?, atualizada_em = ? WHERE id = ?`,
					EstagioImpedido, imp, resp, prox, agora, decPtr.ID); err != nil {
					return err
				}
				if _, err := s.abrirEsperaTx(ctx, tx, alvo, EsperaTecnica{Origem: origemClasse, OrigemID: decPtr.ID, Ciclo: ciclo, Rodada: n.Rodada, PRURL: n.PRURL, Classe: n.ClasseCausa, ConducaoTecnica: ConducaoTecnica{Motivo: imp, Responsavel: resp, ProximaAcao: prox, Condicao: "Análise independente documenta correção ou necessidade de autorização para a classe"}}); err != nil {
					return err
				}
				decPtr.Estagio = EstagioImpedido
				decPtr.Impedimento = &imp
				decPtr.Responsavel = &resp
				decPtr.ProximaAcao = &prox
				decPtr.AtualizadaEm = agora
				aval.DecisaoUnica = decPtr
				aval.Estagio = EstagioImpedido
				aval.Acao = AcaoClasseBloquearImpedimento
				if err := s.registrar(ctx, tx, evento{
					coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
					tipo: "us.classe_impedimento",
					detalhe: map[string]any{
						"ciclo":           ciclo,
						"rodada":          n.Rodada,
						"pr_url":          n.PRURL,
						"classe_causa":    n.ClasseCausa,
						"escalada_codigo": decPtr.EscaladaCodigo,
						"impedimento":     imp,
						"responsavel":     resp,
						"proxima_acao":    prox,
					},
				}); err != nil {
					return err
				}
			}
		}

		if criado {
			det := map[string]any{
				"ciclo":        ach.Ciclo,
				"rodada":       ach.Rodada,
				"pr_url":       ach.PRURL,
				"classe_causa": ach.ClasseCausa,
				"severidade":   ach.Severidade,
				"variante":     ach.Variante,
				"regressao":    ach.Regressao,
				"falso_aceite": ach.FalsoAceite,
				"ocorrencias":  aval.OcorrenciasRodadas,
				"acao":         aval.Acao,
			}
			if ach.SHA != nil {
				det["sha"] = *ach.SHA
			}
			if ach.Modelo != nil {
				det["modelo"] = *ach.Modelo
			}
			if err := s.registrar(ctx, tx, evento{
				coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
				tipo: "us.achado", detalhe: det,
			}); err != nil {
				return err
			}
		}

		out = ResultadoAchadoRevisao{
			Achado:    ach,
			Criado:    criado,
			Avaliacao: aval,
		}
		return nil
	})
	return out, err
}

// RegistrarDecisaoClasse vincula pendência, alternativas e evidências à decisão única de uma classe
// escalada e opcionalmente a marca como resolvida (registrando decisao_em para métricas).
func (s *Store) RegistrarDecisaoClasse(ctx context.Context, coord *Coordenador, ref refs.US, d DecisaoClasse) (RevisaoClasseDecisao, error) {
	if d.Ciclo != nil && *d.Ciclo < 1 {
		return RevisaoClasseDecisao{}, uso("--ciclo precisa ser 1 ou mais", "")
	}
	var err error
	if d.PRURL, err = normalizarPRURL(d.PRURL); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	if d.ClasseCausa, err = normalizarClasseCausa(d.ClasseCausa); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	if d.PendenciaChave != nil {
		pk := strings.TrimSpace(*d.PendenciaChave)
		if pk == "" || strings.ContainsFunc(pk, unicode.IsSpace) || len(pk) > 120 {
			return RevisaoClasseDecisao{}, uso("--pendencia inválida", "")
		}
		d.PendenciaChave = &pk
	}
	if d.Alternativas, err = normalizarTextoCurto("--alternativas", d.Alternativas, LimiteAlternativasDecisaoClasse); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	if d.Evidencias, err = normalizarTextoCurto("--evidencias", d.Evidencias, LimiteAlternativasDecisaoClasse); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	var out RevisaoClasseDecisao
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if d.Ciclo != nil {
			ciclo = *d.Ciclo
		}
		var row *sql.Row
		if d.EscaladaCodigo != nil && strings.TrimSpace(*d.EscaladaCodigo) != "" {
			cod := strings.ToLower(strings.TrimSpace(*d.EscaladaCodigo))
			row = tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ? AND LOWER(escalada_codigo) = ?`,
				alvo.Projeto, alvo.Ref, ciclo, d.PRURL, d.ClasseCausa, cod)
		} else {
			row = tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?
				ORDER BY sequencia DESC LIMIT 1`,
				alvo.Projeto, alvo.Ref, ciclo, d.PRURL, d.ClasseCausa)
		}
		ex, err := scanDecisaoClasse(row.Scan)
		if err == sql.ErrNoRows {
			return naoEncontrado(fmt.Sprintf("nenhuma decisão aberta para classe %q em %s (%s)", d.ClasseCausa, alvo.Chave(), d.PRURL), "a decisão única é aberta automaticamente na 3ª ocorrência da classe")
		}
		if err != nil {
			return err
		}

		// O2 + B4: se a escalada já está resolvida e repetem --resolver (replay idêntico), retorna intacto
		// somente se o item/pendência não mudou de versão.
		if d.Resolver && ex.Status == StatusDecisaoClasseResolvida {
			if d.PendenciaChave == nil || (ex.PendenciaChave != nil && strings.EqualFold(*d.PendenciaChave, *ex.PendenciaChave)) {
				mesmaVerItem := true
				if ex.PendenciaNumero != nil && ex.PendenciaItemCodigo != nil && ex.PendenciaItemVersao != nil {
					var vAtual int
					if errV := tx.QueryRowContext(ctx, `SELECT resposta_versao FROM pendencia_item
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ?`,
						alvo.Projeto, alvo.Ref, *ex.PendenciaNumero, *ex.PendenciaItemCodigo).Scan(&vAtual); errV == nil && vAtual != *ex.PendenciaItemVersao {
						mesmaVerItem = false
					}
				}
				if mesmaVerItem {
					out = ex
					return nil
				}
			}
		}

		// O2 (Opção 1A): valida pendência real vinculada à mesma US, tipo 'decisao', exclusiva por
		// pendencia_numero (zero LIKE — elimina colisão P1 vs P10!) e com vínculo exato à escalada/PR
		// (elimina resposta cruzada entre duas PRs com a mesma classe!).
		pendEfetiva := ex.PendenciaChave
		if d.PendenciaChave != nil {
			pendEfetiva = d.PendenciaChave
		}
		itemEfetivo := ex.PendenciaItemCodigo
		if d.ItemCodigo != nil && strings.TrimSpace(*d.ItemCodigo) != "" {
			ic := strings.TrimSpace(*d.ItemCodigo)
			itemEfetivo = &ic
		}
		var pendTipo, pendTexto, pendAbertaEm string
		var pendDetalhe, pendSlug, pendRespondidaEm, pendResolvidaEm, pendResposta, pendOpcoes, pendLotePR sql.NullString
		var pendRespOpcao, pendLoteCiclo sql.NullInt64
		var pendAberta, pendEhLote bool
		var pendValidada bool
		var pendChaveNorm string
		var pendNumero *int
		var pendItemVersao *int
		if pendEfetiva != nil && *pendEfetiva != "" {
			pRef, errP := refs.ParsePend(*pendEfetiva)
			if errP != nil {
				return uso(fmt.Sprintf("--pendencia %q inválida: %v", *pendEfetiva, errP), "use <projeto>/<ref>#P<n> ou TG-<ref>#P<n>")
			}
			if (pRef.US.Projeto != "" && pRef.US.Projeto != alvo.Projeto) || pRef.US.Ref != alvo.Ref {
				return uso(fmt.Sprintf("pendência %q não pertence à US %s", *pendEfetiva, alvo.Chave()), "informe uma pendência desta US")
			}
			errQ := tx.QueryRowContext(ctx, `SELECT tipo, texto, detalhe, slug, aberta, aberta_em, resposta, resposta_opcao, opcoes, respondida_em, resolvida_em, eh_lote, lote_pr_url, lote_ciclo FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`,
				alvo.Projeto, alvo.Ref, pRef.Numero).Scan(&pendTipo, &pendTexto, &pendDetalhe, &pendSlug, &pendAberta, &pendAbertaEm, &pendResposta, &pendRespOpcao, &pendOpcoes, &pendRespondidaEm, &pendResolvidaEm, &pendEhLote, &pendLotePR, &pendLoteCiclo)
			if errQ == sql.ErrNoRows {
				return naoEncontrado(fmt.Sprintf("pendência %s não encontrada na US %s", *pendEfetiva, alvo.Chave()), "abra ou importe a pendência antes de vinculá-la à decisão")
			}
			if errQ != nil {
				return errQ
			}
			pendChaveNorm = fmt.Sprintf("%s/%d#P%d", alvo.Projeto, alvo.Ref, pRef.Numero)
			numCopy := pRef.Numero
			pendNumero = &numCopy
			if pendTipo != "decisao" {
				return &output.Error{
					Code:     CodigoPendenciaNaoCorrespondente,
					Cause:    fmt.Sprintf("pendência %s é do tipo %q e não uma decisão de desenho ('decisao') para a classe %q", pendChaveNorm, pendTipo, d.ClasseCausa),
					Recovery: "vincule a pendência de tipo 'decisao' correspondente a esta classe e PR",
					Exit:     output.ExitConflict,
				}
			}
			// US #158: nunca misturar vínculo simples em lote nem vínculo por item em pendência simples.
			if pendEhLote && (itemEfetivo == nil || *itemEfetivo == "") {
				return &output.Error{
					Code:     CodigoPendenciaNaoCorrespondente,
					Cause:    fmt.Sprintf("pendência %s é um lote consolidado e exige --item <codigo> específico para a classe %q", pendChaveNorm, d.ClasseCausa),
					Recovery: "informe --item <codigo> correspondente à escalada " + ex.EscaladaCodigo,
					Exit:     output.ExitConflict,
				}
			}
			if !pendEhLote && itemEfetivo != nil && *itemEfetivo != "" {
				return &output.Error{
					Code:     CodigoPendenciaNaoCorrespondente,
					Cause:    fmt.Sprintf("pendência %s é simples (não consolidada) e não aceita --item %q", pendChaveNorm, *itemEfetivo),
					Recovery: "remova --item ou vincule uma pendência consolidada",
					Exit:     output.ExitConflict,
				}
			}
			if pendEhLote {
				// Exclusividade por (pendencia_numero, pendencia_item_codigo).
				var outraClasse, outraPR, outraEsc string
				errOut := tx.QueryRowContext(ctx, `SELECT classe_causa, pr_url, escalada_codigo FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND pendencia_item_codigo = ? AND id <> ?
					LIMIT 1`,
					alvo.Projeto, alvo.Ref, pRef.Numero, *itemEfetivo, ex.ID).Scan(&outraClasse, &outraPR, &outraEsc)
				if errOut == nil {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("item %q da pendência %s já está associado à escalada %s (classe %q, PR %s)", *itemEfetivo, pendChaveNorm, outraEsc, outraClasse, outraPR),
						Recovery: "use o item específico desta escalada, classe e PR",
						Exit:     output.ExitConflict,
					}
				} else if errOut != sql.ErrNoRows {
					return errOut
				}
				var itemClasse, itemEsc sql.NullString
				var itemVersao int
				var itemDivergencia bool
				errIt := tx.QueryRowContext(ctx, `SELECT classe_causa, escalada_codigo, opcoes, resposta_opcao, resposta_texto, respondida_em, resposta_versao, divergencia_pos_consumo
					FROM pendencia_item WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ?`,
					alvo.Projeto, alvo.Ref, pRef.Numero, *itemEfetivo).Scan(&itemClasse, &itemEsc, &pendOpcoes, &pendRespOpcao, &pendResposta, &pendRespondidaEm, &itemVersao, &itemDivergencia)
				if errIt == sql.ErrNoRows {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("item %q não existe na pendência consolidada %s", *itemEfetivo, pendChaveNorm),
						Recovery: "informe o código exato do item da pendência " + pendChaveNorm,
						Exit:     output.ExitConflict,
					}
				}
				if errIt != nil {
					return errIt
				}
				// B1: exige escopo exato do lote (PR e ciclo) e vínculo explícito não vazio de escalada e classe!
				if !pendLotePR.Valid || pendLotePR.String != d.PRURL || !pendLoteCiclo.Valid || int(pendLoteCiclo.Int64) != ciclo {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("lote %s pertence a outro escopo (PR %q ciclo %d != PR %q ciclo %d)", pendChaveNorm, pendLotePR.String, pendLoteCiclo.Int64, d.PRURL, ciclo),
						Recovery: "vincule um item do lote da mesma PR e ciclo do episódio",
						Exit:     output.ExitConflict,
					}
				}
				if !itemEsc.Valid || strings.TrimSpace(itemEsc.String) == "" || !strings.EqualFold(strings.TrimSpace(itemEsc.String), ex.EscaladaCodigo) {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("item %q da pendência %s não está vinculado explicitamente à escalada %s (encontrado: %q)", *itemEfetivo, pendChaveNorm, ex.EscaladaCodigo, itemEsc.String),
						Recovery: "use o item gerado para a escalada " + ex.EscaladaCodigo,
						Exit:     output.ExitConflict,
					}
				}
				if !itemClasse.Valid || strings.TrimSpace(itemClasse.String) == "" || !strings.EqualFold(strings.TrimSpace(itemClasse.String), d.ClasseCausa) {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("item %q da pendência %s não está vinculado explicitamente à classe %q (encontrado: %q)", *itemEfetivo, pendChaveNorm, d.ClasseCausa, itemClasse.String),
						Recovery: "use o item da classe " + d.ClasseCausa,
						Exit:     output.ExitConflict,
					}
				}
				if itemDivergencia {
					return &output.Error{
						Code:     "divergencia_pos_consumo",
						Cause:    fmt.Sprintf("item %q da pendência %s teve alteração após consumo e está bloqueado para análise", *itemEfetivo, pendChaveNorm),
						Recovery: "revise o histórico de respostas do item antes de avançar",
						Exit:     output.ExitConflict,
					}
				}
				vCopy := itemVersao
				pendItemVersao = &vCopy
				pendValidada = true
			} else {
				// O2: comparação EXATA por pendencia_numero (BIGINT) contra todas as outras escaladas
				// (outra classe, outra PR ou episódio anterior da mesma classe). Zero LIKE!
				var outraClasse, outraPR, outraEsc string
				errOut := tx.QueryRowContext(ctx, `SELECT classe_causa, pr_url, escalada_codigo FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND id <> ?
					LIMIT 1`,
					alvo.Projeto, alvo.Ref, pRef.Numero, ex.ID).Scan(&outraClasse, &outraPR, &outraEsc)
				if errOut == nil {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("pendência %s já está associada à escalada %s (classe %q, PR %s)", pendChaveNorm, outraEsc, outraClasse, outraPR),
						Recovery: "abra e responda uma pendência específica desta escalada, classe e PR",
						Exit:     output.ExitConflict,
					}
				} else if errOut != sql.ErrNoRows {
					return errOut
				}

				// O2 R7: ordem temporal obrigatória — pendência aberta ou respondida ANTES da escalada
				// (ex.: resposta anterior ao 1º achado ou P2 da R3 usada no episódio 2 da R6) JAMAIS resolve!
				marcoEscalada := ex.CriadaEm
				if ex.EscaladaEm != nil && *ex.EscaladaEm != "" {
					marcoEscalada = *ex.EscaladaEm
				}
				if pendAbertaEm != "" && marcoEscalada != "" && pendAbertaEm < marcoEscalada {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("pendência %s foi aberta antes da escalada %s (%s < %s)", pendChaveNorm, ex.EscaladaCodigo, pendAbertaEm, marcoEscalada),
						Recovery: "abra e responda uma pendência após a abertura da escalada " + ex.EscaladaCodigo,
						Exit:     output.ExitConflict,
					}
				}
				if pendRespondidaEm.Valid && pendRespondidaEm.String != "" && marcoEscalada != "" && pendRespondidaEm.String < marcoEscalada {
					return &output.Error{
						Code:     CodigoPendenciaNaoCorrespondente,
						Cause:    fmt.Sprintf("pendência %s foi respondida antes da escalada %s (%s < %s)", pendChaveNorm, ex.EscaladaCodigo, pendRespondidaEm.String, marcoEscalada),
						Recovery: "obtenha uma resposta humana após a abertura da escalada " + ex.EscaladaCodigo,
						Exit:     output.ExitConflict,
					}
				}
				// O2 R7: desempate monotônico no mesmo segundo via evento.id (impede pendência aberta/respondida
				// antes da escalada no mesmo segundo de relógio, como contrato/anterior).
				var escEvID, pendAddEvID, pendRespEvID int64
				_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM evento
					WHERE projeto = ? AND ref = ? AND tipo = 'us.classe_escalada' AND detalhe LIKE ?`,
					alvo.Projeto, alvo.Ref, "%\"escalada_codigo\":\""+ex.EscaladaCodigo+"\"%").Scan(&escEvID)
				if escEvID > 0 {
					padPendID := "%\"id\":\"" + refs.PendID(alvo.Ref, pRef.Numero) + "\"%"
					_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM evento
						WHERE projeto = ? AND ref = ? AND tipo = 'pend.add' AND detalhe LIKE ?`,
						alvo.Projeto, alvo.Ref, padPendID).Scan(&pendAddEvID)
					if pendAddEvID > 0 && pendAddEvID < escEvID {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s foi aberta antes da escalada %s (evento %d < %d)", pendChaveNorm, ex.EscaladaCodigo, pendAddEvID, escEvID),
							Recovery: "abra e responda uma pendência após a abertura da escalada " + ex.EscaladaCodigo,
							Exit:     output.ExitConflict,
						}
					}
					_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM evento
						WHERE projeto = ? AND ref = ? AND tipo IN ('pend.responder', 'pend.resolver') AND detalhe LIKE ?`,
						alvo.Projeto, alvo.Ref, padPendID).Scan(&pendRespEvID)
					if pendRespEvID > 0 && pendRespEvID < escEvID {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s foi respondida antes da escalada %s (evento %d < %d)", pendChaveNorm, ex.EscaladaCodigo, pendRespEvID, escEvID),
							Recovery: "obtenha uma resposta humana após a abertura da escalada " + ex.EscaladaCodigo,
							Exit:     output.ExitConflict,
						}
					}
				}

				// O2: valida vínculo exato com a escalada/PR alvo.
				jaVinculada := ex.PendenciaNumero != nil && *ex.PendenciaNumero == pRef.Numero
				if !jaVinculada {
					corpus := pendTexto + "\n" + pendDetalhe.String + "\n" + pendSlug.String
					corpusLower := strings.ToLower(corpus)
					codigosNoCorpus := reCodigoEscalada.FindAllString(corpusLower, -1)
					casaEscalada := false
					if len(codigosNoCorpus) > 0 {
						for _, c := range codigosNoCorpus {
							if strings.EqualFold(c, ex.EscaladaCodigo) {
								casaEscalada = true
								break
							}
						}
						if !casaEscalada {
							return &output.Error{
								Code:     CodigoPendenciaNaoCorrespondente,
								Cause:    fmt.Sprintf("pendência %s referencia outra escalada (%s) e não %s", pendChaveNorm, codigosNoCorpus[0], ex.EscaladaCodigo),
								Recovery: "use a pendência gerada para o código de escalada " + ex.EscaladaCodigo,
								Exit:     output.ExitConflict,
							}
						}
					}
					// O2 R8: elimina a exceção do primeiro episódio — EXIGE o código exato da escalada em TODOS os episódios (>= 1)!
					if !casaEscalada {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s não contém o código exato da escalada %s (episódio %d)", pendChaveNorm, ex.EscaladaCodigo, ex.Sequencia),
							Recovery: "importe e responda a pendência gerada para " + ex.EscaladaCodigo,
							Exit:     output.ExitConflict,
						}
					}
					casaPR, mencionaOutraPR := corpusCasaPR(corpus, d.PRURL)
					if mencionaOutraPR && !casaPR {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s pertence a outra PR e não à PR alvo %s", pendChaveNorm, d.PRURL),
							Recovery: "use a pendência específica da PR " + d.PRURL,
							Exit:     output.ExitConflict,
						}
					}
					// Se há múltiplas PRs distintas com a mesma classe nesta US/ciclo, exige identificação explícita da PR ou escalada!
					var qtdPRsClasse int
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT pr_url) FROM revisao_achado
						WHERE projeto = ? AND ref = ? AND ciclo = ? AND classe_causa = ?`,
						alvo.Projeto, alvo.Ref, ciclo, d.ClasseCausa).Scan(&qtdPRsClasse); err != nil {
						return err
					}
					// O2 R6: identificador exato da classe (com fronteiras de palavra — "alfa" NÃO casa "alfabeto"!).
					casaClasse := contemIdentificadorExato(corpus, d.ClasseCausa)
					// O2 R5: a URL da PR sozinha NUNCA satisfaz o vínculo sem o código da escalada ou a classe alvo!
					// (Impede que "Redesenhar beta em <URL>" resolva a escalada da classe "alfa".)
					if !casaEscalada && !casaClasse {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s não menciona o código da escalada %s nem a classe %q", pendChaveNorm, ex.EscaladaCodigo, d.ClasseCausa),
							Recovery: "abra a pendência citando o código da escalada (" + ex.EscaladaCodigo + ") e a classe " + d.ClasseCausa + " antes de vinculá-la",
							Exit:     output.ExitConflict,
						}
					}
					if qtdPRsClasse > 1 && !casaEscalada && !casaPR {
						return &output.Error{
							Code:     CodigoPendenciaNaoCorrespondente,
							Cause:    fmt.Sprintf("pendência %s não identifica explicitamente a PR %s nem a escalada %s (há %d PRs com a classe %q)", pendChaveNorm, d.PRURL, ex.EscaladaCodigo, qtdPRsClasse, d.ClasseCausa),
							Recovery: "cite o código da escalada (" + ex.EscaladaCodigo + ") ou a PR alvo na pendência",
							Exit:     output.ExitConflict,
						}
					}
				}
				pendValidada = true
			}
		}

		agora := s.agora()
		novoStatus := ex.Status
		novoEstagio := ex.Estagio
		if novoEstagio == "" {
			novoEstagio = EstagioAguardandoDecisao
		}
		var decisaoEm any = ex.DecisaoEm
		var rodadaDecisao any = ex.RodadaDecisao
		if d.Resolver {
			// O2 R8: não permite resolver decisão de desenho sem pendência real respondida pela pessoa
			// com ação afirmativa/conclusiva (recusa, dúvida, pergunta ou opção negativa NÃO resolvem)!
			temRespostaHumana := pendValidada && (pendRespondidaEm.Valid && strings.TrimSpace(pendRespondidaEm.String) != "" || (!pendAberta && (pendRespOpcao.Valid || (pendResposta.Valid && strings.TrimSpace(pendResposta.String) != ""))))
			if !temRespostaHumana {
				return &output.Error{
					Code:     CodigoDecisaoSemResposta,
					Cause:    fmt.Sprintf("não é possível resolver a decisão da classe %q sem pendência real respondida para %s", d.ClasseCausa, alvo.Chave()),
					Recovery: "vincule uma pendência existente da US já respondida pela pessoa (--pendencia <chave>) antes de usar --resolver",
					Exit:     output.ExitConflict,
				}
			}
			if !respostaHumanaResolveDecisao(pendResposta, pendRespOpcao, pendOpcoes, d.ClasseCausa) {
				return &output.Error{
					Code:     "decisao_humana_negativa",
					Cause:    fmt.Sprintf("resposta humana na pendência %s não é uma decisão afirmativa conclusiva para a escalada %s", pendChaveNorm, ex.EscaladaCodigo),
					Recovery: "a pessoa precisa escolher uma opção tipada `decisao_negocio` (com título em linguagem de negócio) ou `resolver_episodio` com título do catálogo (ex.: \"Redesenhar a invariante da classe " + d.ClasseCausa + " antes de nova rodada\"); texto livre não resolve",
					Exit:     output.ExitConflict,
				}
			}
			novoStatus = StatusDecisaoClasseResolvida
			novoEstagio = EstagioResolvido
			if ex.DecisaoEm == nil {
				if pendRespondidaEm.Valid && strings.TrimSpace(pendRespondidaEm.String) != "" {
					decisaoEm = pendRespondidaEm.String
				} else if pendResolvidaEm.Valid && strings.TrimSpace(pendResolvidaEm.String) != "" {
					decisaoEm = pendResolvidaEm.String
				} else {
					decisaoEm = agora
				}
			}
			var maxRod int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rodada), ?) FROM revisao_achado WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?`,
				ex.PrimeiraRodada, alvo.Projeto, alvo.Ref, ciclo, d.PRURL, d.ClasseCausa).Scan(&maxRod); err != nil {
				return err
			}
			rodadaDecisao = maxRod
			// B4: não grava consumida_em aqui; o consumo só ocorre quando há despacho/retomada real,
			// permitindo edição e reabertura do episódio antes de qualquer efeito externo!
		}
		var pendGravar any = d.PendenciaChave
		if pendChaveNorm != "" {
			pendGravar = pendChaveNorm
		}
		if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
			SET pendencia_numero = COALESCE(?, pendencia_numero),
			    pendencia_chave = COALESCE(?, pendencia_chave),
			    pendencia_item_codigo = COALESCE(?, pendencia_item_codigo),
			    pendencia_item_versao = COALESCE(?, pendencia_item_versao),
			    alternativas = COALESCE(?, alternativas),
			    evidencias = COALESCE(?, evidencias),
			    status = ?,
			    estagio = ?,
			    rodada_decisao = ?,
			    decisao_em = ?,
			    atualizada_em = ?
			WHERE id = ?`,
			pendNumero, pendGravar, itemEfetivo, pendItemVersao, d.Alternativas, d.Evidencias, novoStatus, novoEstagio, rodadaDecisao, decisaoEm, agora, ex.ID); err != nil {
			return err
		}
		if novoStatus == StatusDecisaoClasseResolvida {
			if err := s.encerrarEsperasTx(ctx, tx, alvo.ondaID, alvo.coordenador, "decisão de classe resolvida", "AND origem=? AND origem_id=?", origemClasse, ex.ID); err != nil {
				return err
			}
		}
		row2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
			FROM revisao_classe_decisao WHERE id = ?`, ex.ID)
		out, err = scanDecisaoClasse(row2.Scan)
		if err != nil {
			return err
		}
		det := map[string]any{
			"ciclo":           out.Ciclo,
			"pr_url":          out.PRURL,
			"classe_causa":    out.ClasseCausa,
			"sequencia":       out.Sequencia,
			"escalada_codigo": out.EscaladaCodigo,
			"status":          out.Status,
		}
		if out.PendenciaChave != nil {
			det["pendencia_chave"] = *out.PendenciaChave
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.classe_decisao", detalhe: det,
		})
	})
	return out, err
}

// ConsultarRecorrencia devolve achados, avaliações por (PR, classe_causa), PRs aprovadas e decisões.
func (s *Store) ConsultarRecorrencia(ctx context.Context, coord *Coordenador, f FiltroRecorrencia) (RelatorioRecorrencia, error) {
	out := RelatorioRecorrencia{
		Achados:      []AchadoRevisao{},
		Avaliacoes:   []AvaliacaoClasse{},
		PRsAprovadas: []PRAprovada{},
		Decisoes:     []RevisaoClasseDecisao{},
	}
	var prNorm string
	if strings.TrimSpace(f.PRURL) != "" {
		var err error
		if prNorm, err = normalizarPRURL(f.PRURL); err != nil {
			return RelatorioRecorrencia{}, err
		}
	}
	err := s.ler(ctx, func(tx *tx) error {
		var alvoUS *usAlvo
		if f.US != nil {
			a, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			alvoUS = &a
		}
		filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")
		montarFiltro := func(alias string) (string, []any) {
			conds := []string{"1=1"}
			args := append([]any{}, argsDono...)
			if f.OndaID > 0 {
				conds = append(conds, alias+".onda_id = ?")
				args = append(args, f.OndaID)
			}
			if f.Projeto != "" {
				conds = append(conds, alias+".projeto = ?")
				args = append(args, f.Projeto)
			}
			if alvoUS != nil {
				conds = append(conds, alias+".projeto = ?", alias+".ref = ?")
				args = append(args, alvoUS.Projeto, alvoUS.Ref)
			}
			if f.Ciclo > 0 {
				conds = append(conds, alias+".ciclo = ?")
				args = append(args, f.Ciclo)
			}
			if prNorm != "" {
				conds = append(conds, alias+".pr_url = ?")
				args = append(args, prNorm)
			}
			return "1=1" + filtroDono + " AND " + strings.Join(conds, " AND "), args
		}

		// 1. Achados
		whereA, argsA := montarFiltro("a")
		rowsA, err := tx.QueryContext(ctx, `SELECT a.id, a.projeto, a.ref, a.onda_id, a.ciclo, a.rodada,
			a.pr_url, a.classe_causa, a.severidade, a.variante,
			a.sha, a.modelo, a.esforco, a.familia, a.regressao, a.falso_aceite, a.evidencia, a.registrado_em
			FROM revisao_achado a
			JOIN onda o ON o.id = a.onda_id
			WHERE `+whereA+`
			ORDER BY a.projeto, a.ref, a.ciclo, a.pr_url, a.rodada, a.id`, argsA...)
		if err != nil {
			return err
		}
		for rowsA.Next() {
			item, err := scanAchado(rowsA.Scan)
			if err != nil {
				rowsA.Close()
				return err
			}
			out.Achados = append(out.Achados, item)
		}
		rowsA.Close()
		if err := rowsA.Err(); err != nil {
			return err
		}

		// 2. PRs aprovadas
		whereP, argsP := montarFiltro("p")
		rowsP, err := tx.QueryContext(ctx, `SELECT p.id, p.projeto, p.ref, p.onda_id, p.ciclo, p.pr_url, p.sha, p.rodada, p.versao, p.modelo, p.aprovada_em
			FROM revisao_pr_aprovacao p
			JOIN onda o ON o.id = p.onda_id
			WHERE `+whereP+`
			ORDER BY p.id`, argsP...)
		if err != nil {
			return err
		}
		for rowsP.Next() {
			item, err := scanPRAprovada(rowsP.Scan)
			if err != nil {
				rowsP.Close()
				return err
			}
			out.PRsAprovadas = append(out.PRsAprovadas, item)
		}
		rowsP.Close()
		if err := rowsP.Err(); err != nil {
			return err
		}

		// 3. Decisões (todos os episódios preservados em ordem; decMap aponta para o episódio mais recente)
		whereD, argsD := montarFiltro("d")
		rowsD, err := tx.QueryContext(ctx, `SELECT `+colsDecisaoClasseAlias("d")+`
			FROM revisao_classe_decisao d
			JOIN onda o ON o.id = d.onda_id
			WHERE `+whereD+`
			ORDER BY d.id`, argsD...)
		if err != nil {
			return err
		}
		type chaveDec struct {
			proj   string
			ref    int
			ciclo  int
			pr     string
			classe string
		}
		decMap := map[chaveDec]RevisaoClasseDecisao{}
		for rowsD.Next() {
			item, err := scanDecisaoClasse(rowsD.Scan)
			if err != nil {
				rowsD.Close()
				return err
			}
			out.Decisoes = append(out.Decisoes, item)
			decMap[chaveDec{item.Projeto, item.Ref, item.Ciclo, item.PRURL, item.ClasseCausa}] = item
		}
		rowsD.Close()
		if err := rowsD.Err(); err != nil {
			return err
		}

		// 4. Avaliações agrupadas por (projeto, ref, ciclo, pr_url, classe_causa)
		grupos := map[chaveDec][]AchadoRevisao{}
		var ordem []chaveDec
		for _, a := range out.Achados {
			k := chaveDec{a.Projeto, a.Ref, a.Ciclo, a.PRURL, a.ClasseCausa}
			if _, ok := grupos[k]; !ok {
				ordem = append(ordem, k)
			}
			grupos[k] = append(grupos[k], a)
		}
		for _, k := range ordem {
			var dec *RevisaoClasseDecisao
			if d, ok := decMap[k]; ok {
				cp := d
				dec = &cp
			}
			out.Avaliacoes = append(out.Avaliacoes, avaliarClasseDeAchados(k.pr, k.classe, grupos[k], dec, "", false, usaTrocarExecutor(ctx)))
		}
		return nil
	})
	return out, err
}
