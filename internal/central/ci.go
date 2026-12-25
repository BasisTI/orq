package central

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// Forjas suportadas pelo observador consolidado de CI (US #143 / Roadmap 2D).
const (
	ForjaGitLab = "gitlab"
	ForjaGitHub = "github"
)

// Estados de aceite de uma observação de pipeline. Aviso antecipado nunca promove estado para aceita.
const (
	EstadoAceitePendente     = "pendente"
	EstadoAceiteAceita       = "aceita"
	EstadoAceiteReprovada    = "reprovada"
	EstadoAceiteSemAnalise   = "sem_analise"
	EstadoAceiteInconclusivo = "inconclusivo"
	EstadoAceiteObsoleta     = "obsoleta"
)

// TipoSinalFalhaObrigatoria é o tipo canônico do sinal antecipado (compatível com a PR #96 de skills).
const TipoSinalFalhaObrigatoria = "falha-job-obrigatorio"

// PrefixoMotivoSuperado marca uma entrega como cancelada definitivamente em RegistrarFalhaAvisoCI.
const PrefixoMotivoSuperado = "superado:"

// AssinaturaCI registra um assinante interessado nos sinais e no estado de CI de uma MR.
// Múltiplos assinantes do mesmo escopo (dono, máquina) na mesma MR compartilham um único observador.
type AssinaturaCI struct {
	ID               int64  `json:"id,omitempty"`
	Forja            string `json:"forja"`
	Instancia        string `json:"instancia,omitempty"`
	Projeto          string `json:"projeto"`
	MRIID            int    `json:"mr_iid"`
	MRURL            string `json:"mr_url"`
	Assinante        string `json:"assinante"`
	Coordenador      string `json:"coordenador,omitempty"`
	PaneID           string `json:"pane_id,omitempty"`
	OndaID           *int64 `json:"onda_id,omitempty"`
	USProjeto        string `json:"us_projeto,omitempty"`
	USRef            int    `json:"us_ref,omitempty"`
	MaquinaID        int64  `json:"maquina_id,omitempty"`
	JobsObrigatorios string `json:"jobs_obrigatorios,omitempty"`
	Ativa            bool   `json:"ativa"`
	CriadaEm         string `json:"criada_em,omitempty"`
	AtualizadaEm     string `json:"atualizada_em,omitempty"`
}

// FiltroAssinaturasCI restringe ListarAssinaturasCI.
type FiltroAssinaturasCI struct {
	Forja     string `json:"forja,omitempty"`
	Instancia string `json:"instancia,omitempty"`
	Projeto   string `json:"projeto,omitempty"`
	MRIID     int    `json:"mr_iid,omitempty"`
	MRURL     string `json:"mr_url,omitempty"`
	Assinante string `json:"assinante,omitempty"`
	SoAtivas  bool   `json:"so_ativas,omitempty"`
	SoDaqui   bool   `json:"so_daqui,omitempty"`
}

// ObservacaoCI representa o estado consolidado de um observador único por
// (dono, máquina, forja, instancia, projeto, mr_iid, sha, pipeline_id), incluindo métricas de fila,
// primeira falha obrigatória e término da pipeline.
type ObservacaoCI struct {
	ID                         int64   `json:"id,omitempty"`
	Forja                      string  `json:"forja"`
	Instancia                  string  `json:"instancia,omitempty"`
	Projeto                    string  `json:"projeto"`
	ProjectID                  string  `json:"project_id,omitempty"`
	MRIID                      int     `json:"mr_iid"`
	MRURL                      string  `json:"mr_url"`
	SHA                        string  `json:"sha"`
	PipelineID                 int64   `json:"pipeline_id"`
	PipelineSource             string  `json:"pipeline_source,omitempty"`
	PipelineStatus             string  `json:"pipeline_status"`
	PipelineURL                string  `json:"pipeline_url,omitempty"`
	EstadoAceite               string  `json:"estado_aceite"`
	CheckQualityStatus         string  `json:"check_quality_status,omitempty"`
	CheckQualityEvidencia      string  `json:"check_quality_evidencia,omitempty"`
	PipelineCriadaEm           *string `json:"pipeline_criada_em,omitempty"`
	PipelineIniciadaEm         *string `json:"pipeline_iniciada_em,omitempty"`
	PipelineFinalizadaEm       *string `json:"pipeline_finalizada_em,omitempty"`
	PrimeiraObservacaoEm       string  `json:"primeira_observacao_em,omitempty"`
	PrimeiraFalhaObrigatoriaEm *string `json:"primeira_falha_obrigatoria_em,omitempty"`
	TerminoEm                  *string `json:"termino_em,omitempty"`
	FilaS                      *int64  `json:"fila_s,omitempty"`
	PrimeiraFalhaS             *int64  `json:"primeira_falha_s,omitempty"`
	DuracaoTotalS              *int64  `json:"duracao_total_s,omitempty"`
	UltimoErroCodigo           string  `json:"ultimo_erro_codigo,omitempty"`
	UltimoErroMensagem         string  `json:"ultimo_erro_mensagem,omitempty"`
	UltimoErroHTTP             *int    `json:"ultimo_erro_http,omitempty"`
	UltimoErroEm               *string `json:"ultimo_erro_em,omitempty"`
	AtualizadaEm               string  `json:"atualizada_em,omitempty"`
}

// SinalCI é o sinal antecipado consumível, compatível com o contrato JSON da PR #96 de skills.
// DiagnosticoAntecipado é sempre true e Aceite é sempre false.
type SinalCI struct {
	ID                    int64   `json:"id,omitempty"`
	ObservacaoID          int64   `json:"observacao_id,omitempty"`
	Tipo                  string  `json:"tipo"`
	DiagnosticoAntecipado bool    `json:"diagnostico_antecipado"`
	Aceite                bool    `json:"aceite"`
	Forja                 string  `json:"forja,omitempty"`
	Instancia             string  `json:"instancia,omitempty"`
	Projeto               string  `json:"projeto"`
	ProjectID             string  `json:"project_id,omitempty"`
	MRIID                 int     `json:"mr_iid"`
	MRURL                 string  `json:"mr_url,omitempty"`
	PipelineID            int64   `json:"pipeline_id"`
	PipelineStatus        string  `json:"pipeline_status"`
	PipelineSource        string  `json:"pipeline_source"`
	Job                   string  `json:"job"`
	Produtor              string  `json:"produtor,omitempty"`
	ExternalID            string  `json:"external_id,omitempty"`
	JobID                 int64   `json:"job_id"`
	Tentativa             int     `json:"tentativa"`
	SHA                   string  `json:"sha"`
	Status                string  `json:"status"`
	FailureReason         *string `json:"failure_reason"`
	AllowFailure          bool    `json:"allow_failure"`
	WebURL                string  `json:"web_url"`
	IniciadoEm            *string `json:"iniciado_em,omitempty"`
	FinalizadoEm          *string `json:"finalizado_em,omitempty"`
	ConflitoIdentidade    bool    `json:"conflito_identidade,omitempty"`
	DetectadoEm           string  `json:"detectado_em"`
}

// CheckCI representa um check-run (inclusive verde ou em curso) persistido no histórico completo
// de uma observação GitHub, identificado por job_id imutável no escopo (dono, máquina, observação).
type CheckCI struct {
	ID                 int64   `json:"id,omitempty"`
	ObservacaoID       int64   `json:"observacao_id,omitempty"`
	Forja              string  `json:"forja"`
	Instancia          string  `json:"instancia,omitempty"`
	Projeto            string  `json:"projeto"`
	MRIID              int     `json:"mr_iid"`
	SHA                string  `json:"sha"`
	PipelineID         int64   `json:"pipeline_id"`
	Job                string  `json:"job"`
	Produtor           string  `json:"produtor,omitempty"`
	ExternalID         string  `json:"external_id,omitempty"`
	JobID              int64   `json:"job_id"`
	Status             string  `json:"status"`
	FailureReason      *string `json:"failure_reason,omitempty"`
	AllowFailure       bool    `json:"allow_failure"`
	WebURL             string  `json:"web_url,omitempty"`
	IniciadoEm         *string `json:"iniciado_em,omitempty"`
	FinalizadoEm       *string `json:"finalizado_em,omitempty"`
	VistoLote          int64   `json:"visto_lote,omitempty"`
	UltimoLote         int64   `json:"ultimo_lote,omitempty"`
	Conflito           bool    `json:"conflito,omitempty"`
	ConflitoIdentidade bool    `json:"conflito_identidade,omitempty"`
	AtualizadoEm       string  `json:"atualizado_em,omitempty"`
}

// AvisoCI é um sinal pendente de entrega para um assinante específico.
type AvisoCI struct {
	Sinal              SinalCI           `json:"sinal"`
	Assinante          string            `json:"assinante"`
	Coordenador        string            `json:"coordenador,omitempty"`
	PaneID             string            `json:"pane_id,omitempty"`
	OndaID             *int64            `json:"onda_id,omitempty"`
	VinculoInstanciaID *int64            `json:"vinculo_instancia_id,omitempty"`
	Vinculo            *VinculoInstancia `json:"vinculo,omitempty"`
}

// ChaveAvisoCI identifica uma entrega durável de sinal de CI para um assinante.
type ChaveAvisoCI struct {
	SinalID            int64  `json:"sinal_id"`
	Assinante          string `json:"assinante"`
	VinculoInstanciaID *int64 `json:"vinculo_instancia_id,omitempty"`
}

// FiltroSinaisCI restringe ListarSinaisCI.
type FiltroSinaisCI struct {
	Forja      string `json:"forja,omitempty"`
	Instancia  string `json:"instancia,omitempty"`
	Projeto    string `json:"projeto,omitempty"`
	MRIID      int    `json:"mr_iid,omitempty"`
	MRURL      string `json:"mr_url,omitempty"`
	SHA        string `json:"sha,omitempty"`
	PipelineID int64  `json:"pipeline_id,omitempty"`
	Job        string `json:"job,omitempty"`
	SoDaqui    bool   `json:"so_daqui,omitempty"`
}

// FiltroMetricasCI restringe ConsultarMetricasCI.
type FiltroMetricasCI struct {
	Forja     string `json:"forja,omitempty"`
	Instancia string `json:"instancia,omitempty"`
	Projeto   string `json:"projeto,omitempty"`
	MRIID     int    `json:"mr_iid,omitempty"`
	De        string `json:"de,omitempty"`
	Ate       string `json:"ate,omitempty"`
}

// ResumoMetricasCI agrega contadores e latências de CI. Campos sem amostras ficam nulos.
type ResumoMetricasCI struct {
	TotalObservacoes      int    `json:"total_observacoes"`
	Aceitas               int    `json:"aceitas"`
	Reprovadas            int    `json:"reprovadas"`
	SemAnalise            int    `json:"sem_analise"`
	Inconclusivas         int    `json:"inconclusivas"`
	Obsoletas             int    `json:"obsoletas"`
	Pendentes             int    `json:"pendentes"`
	TotalSinais           int    `json:"total_sinais"`
	AmostrasFila          int    `json:"amostras_fila"`
	FilaMediaS            *int64 `json:"fila_media_s"`
	FilaMaxS              *int64 `json:"fila_max_s"`
	AmostrasPrimeiraFalha int    `json:"amostras_primeira_falha"`
	PrimeiraFalhaMediaS   *int64 `json:"primeira_falha_media_s"`
	PrimeiraFalhaMaxS     *int64 `json:"primeira_falha_max_s"`
	AmostrasDuracaoTotal  int    `json:"amostras_duracao_total"`
	DuracaoTotalMediaS    *int64 `json:"duracao_total_media_s"`
	DuracaoTotalMaxS      *int64 `json:"duracao_total_max_s"`
}

// MetricaCIProjeto agrega métricas de CI por forja, instância e projeto.
type MetricaCIProjeto struct {
	Forja     string           `json:"forja"`
	Instancia string           `json:"instancia,omitempty"`
	Projeto   string           `json:"projeto"`
	Resumo    ResumoMetricasCI `json:"resumo"`
}

// RelatorioMetricasCI é o retorno de ConsultarMetricasCI.
type RelatorioMetricasCI struct {
	Resumo      ResumoMetricasCI   `json:"resumo"`
	PorProjeto  []MetricaCIProjeto `json:"por_projeto"`
	Observacoes []ObservacaoCI     `json:"observacoes"`
}

// ForjaInstanciaDeURL deduz forja ("gitlab" ou "github") e instância normalizada (host em minúsculas)
// a partir de uma URL de MR/PR.
func ForjaInstanciaDeURL(rawURL string) (forja, instancia string, m refs.MR, err error) {
	m, err = refs.ParseMR(rawURL)
	if err != nil {
		return "", "", refs.MR{}, err
	}
	u, err := url.Parse(m.URL)
	if err != nil {
		return "", "", refs.MR{}, err
	}
	instancia = normalizarInstancia(u.Host)
	if strings.Contains(u.Path, "/-/merge_requests/") {
		return ForjaGitLab, instancia, m, nil
	}
	return ForjaGitHub, instancia, m, nil
}

// ForjaDeURL deduz a forja ("gitlab" ou "github") a partir de uma URL de MR/PR.
func ForjaDeURL(rawURL string) (string, refs.MR, error) {
	f, _, m, err := ForjaInstanciaDeURL(rawURL)
	return f, m, err
}

func normalizarInstancia(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}

func validarForja(f string) error {
	if f != ForjaGitLab && f != ForjaGitHub {
		return uso(fmt.Sprintf("forja %q inválida", f), "use gitlab ou github")
	}
	return nil
}

func validarEstadoAceite(e string) error {
	switch e {
	case EstadoAceitePendente, EstadoAceiteAceita, EstadoAceiteReprovada,
		EstadoAceiteSemAnalise, EstadoAceiteInconclusivo, EstadoAceiteObsoleta:
		return nil
	}
	return uso(fmt.Sprintf("estado de aceite %q inválido", e), "")
}

func estadoAceiteTerminal(e string) bool {
	return e == EstadoAceiteAceita || e == EstadoAceiteReprovada || e == EstadoAceiteSemAnalise
}

// validarInvarianteAceite impede no servidor a gravação de estado_aceite=aceita sem as condições
// mínimas de pipeline/evidência (B1).
func validarInvarianteAceite(obs ObservacaoCI) error {
	if obs.EstadoAceite != EstadoAceiteAceita {
		return nil
	}
	if obs.PipelineStatus != "success" {
		return uso(fmt.Sprintf("estado_aceite=aceita exige pipeline_status=success (recebido %q)", obs.PipelineStatus), "")
	}
	if obs.Forja == ForjaGitLab {
		if obs.PipelineSource != "merge_request_event" {
			return uso(fmt.Sprintf("aceite no GitLab exige pipeline_source=merge_request_event (recebido %q)", obs.PipelineSource), "")
		}
		if obs.CheckQualityStatus != "success" {
			return uso(fmt.Sprintf("aceite no GitLab exige check_quality_status=success (recebido %q)", obs.CheckQualityStatus), "")
		}
		if strings.TrimSpace(obs.CheckQualityEvidencia) == "" {
			return uso("aceite no GitLab exige check_quality_evidencia não vazia", "")
		}
	}
	return nil
}

func normalizarAlvoCI(forja, instancia, projeto string, mrIID int, mrURL string) (string, string, string, int, string, error) {
	if strings.TrimSpace(mrURL) != "" {
		f, inst, m, err := ForjaInstanciaDeURL(mrURL)
		if err != nil {
			return "", "", "", 0, "", uso(err.Error(), "")
		}
		if forja != "" && strings.ToLower(strings.TrimSpace(forja)) != f {
			return "", "", "", 0, "", uso(fmt.Sprintf("forja %q não combina com a URL %s (%s)", forja, m.URL, f), "")
		}
		if instNorm := normalizarInstancia(instancia); instNorm != "" && instNorm != inst {
			return "", "", "", 0, "", uso(fmt.Sprintf("instância %q não combina com a URL %s (%s)", instancia, m.URL, inst), "")
		}
		return f, inst, m.ProjetoPath, m.IID, m.URL, nil
	}
	forja = strings.TrimSpace(strings.ToLower(forja))
	instancia = normalizarInstancia(instancia)
	projeto = strings.TrimSpace(projeto)
	if err := validarForja(forja); err != nil {
		return "", "", "", 0, "", err
	}
	if projeto == "" || mrIID <= 0 {
		return "", "", "", 0, "", uso("informe a URL da MR ou (forja, projeto, mr_iid)", "")
	}
	if instancia == "" && forja == ForjaGitHub {
		instancia = "github.com"
	}
	return forja, instancia, projeto, mrIID, fmt.Sprintf("%s:%s/%s#%d", forja, instancia, projeto, mrIID), nil
}

func normalizarJobsCSV(csv string) string {
	if strings.TrimSpace(csv) == "" {
		return ""
	}
	vistos := map[string]bool{}
	var out []string
	for _, parte := range strings.Split(csv, ",") {
		p := strings.TrimSpace(parte)
		if p != "" && !vistos[p] {
			vistos[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func jobCoincideFiltroCSV(csv, job string) bool {
	if strings.TrimSpace(csv) == "" {
		return true
	}
	for _, parte := range strings.Split(csv, ",") {
		if strings.TrimSpace(parte) == job {
			return true
		}
	}
	return false
}

// escopoEscritaCI devolve o (dono_id, maquina_id) efetivo da escrita corrente, garantindo
// separação completa entre donos e máquinas desde a chave SQL.
func (s *Store) escopoEscritaCI(ctx context.Context, tx *tx) (string, int64, error) {
	donoID := ""
	if u, ok := UsuarioDoContexto(ctx); ok {
		donoID = u.ID
	}
	maquinaID, err := s.maquinaID(ctx, tx)
	if err != nil {
		return "", 0, err
	}
	return donoID, maquinaID, nil
}

// autorizarEscritaAlvoCI garante que um usuário autenticado só escreve observações/sinais no seu
// próprio escopo (dono_id, maquina_id) e apenas para alvos onde possui assinatura ativa própria.
func autorizarEscritaAlvoCI(ctx context.Context, tx *tx, donoID string, maquinaID int64, forja, instancia, projeto string, mrIID int) error {
	u, ok := UsuarioDoContexto(ctx)
	if !ok {
		return nil
	}
	var total, minhas int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE dono_id = ? AND maquina_id = ?)
		FROM ci_assinatura
		WHERE ativa = TRUE AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ?`,
		donoID, maquinaID, forja, instancia, projeto, mrIID).Scan(&total, &minhas)
	if err != nil {
		return err
	}
	if minhas > 0 {
		return nil
	}
	alvo := fmt.Sprintf("a MR %s/%s#%d", instancia, projeto, mrIID)
	if u.Gerente && total > 0 {
		return somenteComunicacao(alvo)
	}
	return naoEncontrado("assinatura ativa de CI para "+alvo+" não encontrada neste escopo", "")
}

// autorizarEntregaCI garante que apenas o dono e a máquina proprietários do sinal/entrega podem
// confirmar ou atualizar o estado da entrega.
func autorizarEntregaCI(ctx context.Context, tx *tx, sinalID int64, assinante string) error {
	u, ok := UsuarioDoContexto(ctx)
	if !ok {
		return nil
	}
	m, err := maquinaLida(ctx, tx)
	if err != nil {
		return err
	}
	var dono string
	var maqID int64
	err = tx.QueryRowContext(ctx, `
		SELECT s.dono_id, s.maquina_id
		FROM ci_aviso_entrega e
		JOIN ci_sinal s ON s.id = e.sinal_id
		WHERE e.sinal_id = ? AND e.assinante = ?`,
		sinalID, assinante).Scan(&dono, &maqID)
	if semLinha(err) {
		return naoEncontrado(fmt.Sprintf("entrega de aviso CI %d/%s não encontrada", sinalID, assinante), "")
	}
	if err != nil {
		return err
	}
	if dono != u.ID {
		if u.Gerente {
			return somenteComunicacao("o aviso de CI de " + assinante)
		}
		return naoEncontrado(fmt.Sprintf("entrega de aviso CI %d/%s não encontrada", sinalID, assinante), "")
	}
	if maqID != m {
		return naoEncontrado(fmt.Sprintf("entrega de aviso CI %d/%s pertence a outra máquina", sinalID, assinante), "")
	}
	return nil
}

// AssinarCI cria ou reativa a assinatura de um assinante na observação consolidada de uma MR no
// escopo (dono_id, maquina_id) corrente.
func (s *Store) AssinarCI(ctx context.Context, coord *Coordenador, a AssinaturaCI) (AssinaturaCI, error) {
	forja, instancia, projeto, mrIID, mrURL, err := normalizarAlvoCI(a.Forja, a.Instancia, a.Projeto, a.MRIID, a.MRURL)
	if err != nil {
		return AssinaturaCI{}, err
	}
	assinante := strings.TrimSpace(a.Assinante)
	if assinante == "" && coord != nil {
		assinante = coord.Nome
	}
	if assinante == "" {
		return AssinaturaCI{}, uso("informe --assinante ou um coordenador corrente", "")
	}
	jobsCSV := normalizarJobsCSV(a.JobsObrigatorios)

	var out AssinaturaCI
	err = s.escrever(ctx, func(tx *tx) error {
		donoID, maquinaID, err := s.escopoEscritaCI(ctx, tx)
		if err != nil {
			return err
		}
		var ondaID *int64
		var usProj *string
		var usRef *int
		coordNome := strings.TrimSpace(a.Coordenador)
		paneID := strings.TrimSpace(a.PaneID)
		if coord != nil {
			if coordNome == "" {
				coordNome = coord.Nome
			}
			if paneID == "" && coord.PaneID != nil {
				paneID = *coord.PaneID
			}
		}
		if a.USProjeto != "" && a.USRef > 0 {
			alvo, err := operarUS(ctx, tx, refs.US{Projeto: a.USProjeto, Ref: a.USRef}, coord)
			if err != nil {
				return err
			}
			oid := alvo.ondaID
			ondaID = &oid
			usProj = &alvo.Projeto
			ur := alvo.Ref
			usRef = &ur
			if coordNome == "" {
				coordNome = alvo.coordenador
			}
		} else if a.OndaID != nil && *a.OndaID > 0 {
			if err := operarOnda(ctx, tx, *a.OndaID); err != nil {
				return err
			}
			oid := *a.OndaID
			ondaID = &oid
		}

		var vinculoID *int64
		if ondaID != nil && *ondaID > 0 {
			var rtOnda string
			if err := tx.QueryRowContext(ctx, `SELECT runtime, vinculo_instancia_id FROM onda WHERE id = ?`, *ondaID).Scan(&rtOnda, &vinculoID); err != nil && !semLinha(err) {
				return err
			}
			if rtOnda == RuntimeHerdrCore {
				if err := exigirAPIDesktop(ctx, "AssinarCI"); err != nil {
					return err
				}
			}
		} else if coordNome != "" {
			// S11: `ci assinar` sem --us herda o vínculo imutável e o runtime do coordenador registrado.
			if cCoord, errC := s.coordPorNome(ctx, tx, coordNome); errC == nil {
				if cCoord.Runtime == RuntimeHerdrCore {
					if err := exigirAPIDesktop(ctx, "AssinarCI"); err != nil {
						return err
					}
				}
				vinculoID = cCoord.VinculoInstanciaID
			}
		}

		agora := s.agora()
		var id int64
		err = tx.QueryRowContext(ctx, `
			INSERT INTO ci_assinatura (
				dono_id, maquina_id, forja, instancia, projeto, mr_iid, mr_url, assinante,
				coordenador, pane_id, onda_id, us_projeto, us_ref, jobs_obrigatorios,
				vinculo_instancia_id, ativa, criada_em, atualizada_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?)
			ON CONFLICT (dono_id, maquina_id, forja, instancia, projeto, mr_iid, assinante) DO UPDATE SET
				mr_url = excluded.mr_url,
				coordenador = COALESCE(NULLIF(excluded.coordenador, ''), ci_assinatura.coordenador),
				pane_id = COALESCE(NULLIF(excluded.pane_id, ''), ci_assinatura.pane_id),
				onda_id = COALESCE(excluded.onda_id, ci_assinatura.onda_id),
				us_projeto = COALESCE(excluded.us_projeto, ci_assinatura.us_projeto),
				us_ref = COALESCE(excluded.us_ref, ci_assinatura.us_ref),
				jobs_obrigatorios = excluded.jobs_obrigatorios,
				vinculo_instancia_id = COALESCE(excluded.vinculo_instancia_id, ci_assinatura.vinculo_instancia_id),
				ativa = TRUE,
				atualizada_em = excluded.atualizada_em
			RETURNING id`,
			donoID, maquinaID, forja, instancia, projeto, mrIID, mrURL, assinante,
			nullStr(coordNome), nullStr(paneID), ondaID, usProj, usRef, nullStr(jobsCSV), vinculoID, agora, agora,
		).Scan(&id)
		if err != nil {
			return err
		}
		if ondaID != nil {
			ev := evento{
				coordenador: coordNome,
				ondaID:      *ondaID,
				tipo:        "ci.assinar",
				detalhe: map[string]any{
					"forja":     forja,
					"projeto":   projeto,
					"mr_iid":    mrIID,
					"url":       mrURL,
					"assinante": assinante,
				},
			}
			if usProj != nil && usRef != nil {
				ev.projeto = *usProj
				ev.ref = *usRef
			}
			if err := s.registrar(ctx, tx, ev); err != nil {
				return err
			}
		}
		out, err = scanAssinaturaCI(tx.QueryRowContext(ctx, colsAssinaturaCI+` WHERE id = ?`, id))
		return err
	})
	return out, err
}

// CancelarAssinaturaCI desativa a assinatura de CI de um assinante no escopo (dono_id, maquina_id).
func (s *Store) CancelarAssinaturaCI(ctx context.Context, coord *Coordenador, forja, instancia, projeto string, mrIID int, assinante string) error {
	forja = strings.TrimSpace(strings.ToLower(forja))
	instancia = normalizarInstancia(instancia)
	projeto = strings.TrimSpace(projeto)
	assinante = strings.TrimSpace(assinante)
	if assinante == "" && coord != nil {
		assinante = coord.Nome
	}
	if err := validarForja(forja); err != nil {
		return err
	}
	if projeto == "" || mrIID <= 0 || assinante == "" {
		return uso("informe forja, projeto, mr_iid e assinante", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		donoID, maquinaID, err := s.escopoEscritaCI(ctx, tx)
		if err != nil {
			return err
		}
		var id int64
		if instancia != "" {
			err = tx.QueryRowContext(ctx, `
				SELECT id FROM ci_assinatura
				WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND assinante = ?`,
				donoID, maquinaID, forja, instancia, projeto, mrIID, assinante).Scan(&id)
		} else {
			err = tx.QueryRowContext(ctx, `
				SELECT id FROM ci_assinatura
				WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND projeto = ? AND mr_iid = ? AND assinante = ?
				ORDER BY id LIMIT 1`,
				donoID, maquinaID, forja, projeto, mrIID, assinante).Scan(&id)
		}
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("assinatura de CI %s para %s/%s#%d não encontrada", assinante, forja, projeto, mrIID), "")
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ci_assinatura SET ativa = FALSE, atualizada_em = ? WHERE id = ?`, s.agora(), id)
		return err
	})
}

const colsAssinaturaCI = `SELECT id, forja, instancia, projeto, mr_iid, mr_url, assinante, COALESCE(coordenador, ''), COALESCE(pane_id, ''),
	onda_id, COALESCE(us_projeto, ''), COALESCE(us_ref, 0), maquina_id, COALESCE(jobs_obrigatorios, ''), ativa, criada_em, atualizada_em
	FROM ci_assinatura`

func scanAssinaturaCI(r scanner) (AssinaturaCI, error) {
	var a AssinaturaCI
	err := r.Scan(&a.ID, &a.Forja, &a.Instancia, &a.Projeto, &a.MRIID, &a.MRURL, &a.Assinante, &a.Coordenador, &a.PaneID,
		&a.OndaID, &a.USProjeto, &a.USRef, &a.MaquinaID, &a.JobsObrigatorios, &a.Ativa, &a.CriadaEm, &a.AtualizadaEm)
	return a, err
}

// ListarAssinaturasCI devolve as assinaturas de CI conforme o filtro e o recorte de papéis/máquina.
func (s *Store) ListarAssinaturasCI(ctx context.Context, f FiltroAssinaturasCI) ([]AssinaturaCI, error) {
	out := []AssinaturaCI{}
	err := s.ler(ctx, func(tx *tx) error {
		qctx := ctx
		if f.SoDaqui {
			qctx = soProprias(ctx)
		}
		var where []string
		var args []any
		if f.SoAtivas {
			where = append(where, "ativa = TRUE")
		}
		if f.Forja != "" {
			where = append(where, "forja = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Forja)))
		}
		if f.Instancia != "" {
			where = append(where, "instancia = ?")
			args = append(args, normalizarInstancia(f.Instancia))
		}
		if f.Projeto != "" {
			where = append(where, "projeto = ?")
			args = append(args, strings.TrimSpace(f.Projeto))
		}
		if f.MRIID > 0 {
			where = append(where, "mr_iid = ?")
			args = append(args, f.MRIID)
		}
		if f.MRURL != "" {
			if m, err := refs.ParseMR(f.MRURL); err == nil {
				where = append(where, "mr_url = ?")
				args = append(args, m.URL)
			} else {
				where = append(where, "mr_url = ?")
				args = append(args, strings.TrimSpace(f.MRURL))
			}
		}
		if f.Assinante != "" {
			where = append(where, "assinante = ?")
			args = append(args, strings.TrimSpace(f.Assinante))
		}
		if f.SoDaqui {
			m, err := maquinaLida(ctx, tx)
			if err != nil {
				return err
			}
			where = append(where, "maquina_id = ?")
			args = append(args, m)
		}
		filtroDono, argsDono := condicaoDono(qctx, "dono_id")
		sqlStr := colsAssinaturaCI + " WHERE 1=1"
		if len(where) > 0 {
			sqlStr += " AND " + strings.Join(where, " AND ")
		}
		sqlStr += filtroDono + " ORDER BY id"
		args = append(args, argsDono...)
		rows, err := tx.QueryContext(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAssinaturaCI(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

func diffSegundos(inicio, fim *string) *int64 {
	if inicio == nil || fim == nil || *inicio == "" || *fim == "" {
		return nil
	}
	t0, _, ok0 := ParseInstanteCI(*inicio)
	t1, _, ok1 := ParseInstanteCI(*fim)
	if !ok0 || !ok1 {
		return nil
	}
	d := int64(t1.Sub(t0).Seconds())
	if d < 0 {
		return nil
	}
	return &d
}

func primeiroNaoNulo(ps ...*string) *string {
	for _, p := range ps {
		if p != nil && strings.TrimSpace(*p) != "" {
			return p
		}
	}
	return nil
}

func calcularMetricasObservacao(o *ObservacaoCI) {
	if o.FilaS == nil {
		o.FilaS = diffSegundos(o.PipelineCriadaEm, o.PipelineIniciadaEm)
	}
	baseInicio := primeiroNaoNulo(o.PipelineCriadaEm, o.PipelineIniciadaEm, ptr(o.PrimeiraObservacaoEm))
	if o.PrimeiraFalhaS == nil && o.PrimeiraFalhaObrigatoriaEm != nil {
		o.PrimeiraFalhaS = diffSegundos(baseInicio, o.PrimeiraFalhaObrigatoriaEm)
	}
	// Duração total só é calculada em estado terminal e recalculada ao receber o fim definitivo (S5).
	if !estadoAceiteTerminal(o.EstadoAceite) {
		o.DuracaoTotalS = nil
		return
	}
	fim := primeiroNaoNulo(o.PipelineFinalizadaEm, o.TerminoEm)
	if fim != nil {
		o.DuracaoTotalS = diffSegundos(baseInicio, fim)
	}
}

const colsObservacaoCI = `SELECT id, forja, instancia, projeto, COALESCE(project_id, ''), mr_iid, mr_url, sha, pipeline_id,
	COALESCE(pipeline_source, ''), pipeline_status, COALESCE(pipeline_url, ''), estado_aceite,
	COALESCE(check_quality_status, ''), COALESCE(check_quality_evidencia, ''),
	pipeline_criada_em, pipeline_iniciada_em, pipeline_finalizada_em,
	primeira_observacao_em, primeira_falha_obrigatoria_em, termino_em,
	fila_s, primeira_falha_s, duracao_total_s,
	COALESCE(ultimo_erro_codigo, ''), COALESCE(ultimo_erro_mensagem, ''), ultimo_erro_http, ultimo_erro_em, atualizada_em
	FROM ci_observacao`

func scanObservacaoCI(r scanner) (ObservacaoCI, error) {
	var o ObservacaoCI
	err := r.Scan(&o.ID, &o.Forja, &o.Instancia, &o.Projeto, &o.ProjectID, &o.MRIID, &o.MRURL, &o.SHA, &o.PipelineID,
		&o.PipelineSource, &o.PipelineStatus, &o.PipelineURL, &o.EstadoAceite,
		&o.CheckQualityStatus, &o.CheckQualityEvidencia,
		&o.PipelineCriadaEm, &o.PipelineIniciadaEm, &o.PipelineFinalizadaEm,
		&o.PrimeiraObservacaoEm, &o.PrimeiraFalhaObrigatoriaEm, &o.TerminoEm,
		&o.FilaS, &o.PrimeiraFalhaS, &o.DuracaoTotalS,
		&o.UltimoErroCodigo, &o.UltimoErroMensagem, &o.UltimoErroHTTP, &o.UltimoErroEm, &o.AtualizadaEm)
	return o, err
}

// RegistrarObservacaoCI persiste ou atualiza o estado de um observador único no escopo
// (dono_id, maquina_id, forja, instancia, projeto, mr_iid, sha, pipeline_id), exigindo assinatura
// ativa própria quando autenticado e validando no servidor as condições mínimas de aceite (B1).
func (s *Store) RegistrarObservacaoCI(ctx context.Context, obs ObservacaoCI) (ObservacaoCI, error) {
	forja, instancia, projeto, mrIID, mrURL, err := normalizarAlvoCI(obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.MRURL)
	if err != nil {
		return ObservacaoCI{}, err
	}
	obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.MRURL = forja, instancia, projeto, mrIID, mrURL
	obs.SHA = strings.TrimSpace(obs.SHA)
	obs.PipelineStatus = strings.TrimSpace(obs.PipelineStatus)
	if obs.SHA == "" || obs.PipelineStatus == "" {
		return ObservacaoCI{}, uso("observação de CI exige sha e pipeline_status", "")
	}
	if obs.EstadoAceite == "" {
		obs.EstadoAceite = EstadoAceitePendente
	}
	if err := validarEstadoAceite(obs.EstadoAceite); err != nil {
		return ObservacaoCI{}, err
	}
	if err := validarInvarianteAceite(obs); err != nil {
		return ObservacaoCI{}, err
	}

	var out ObservacaoCI
	err = s.escrever(ctx, func(tx *tx) error {
		donoID, maquinaID, err := s.escopoEscritaCI(ctx, tx)
		if err != nil {
			return err
		}
		if err := autorizarEscritaAlvoCI(ctx, tx, donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID); err != nil {
			return err
		}
		out, err = s.registrarObservacaoCITx(ctx, tx, donoID, maquinaID, obs)
		return err
	})
	return out, err
}

func (s *Store) registrarObservacaoCITx(ctx context.Context, tx *tx, donoID string, maquinaID int64, obs ObservacaoCI) (ObservacaoCI, error) {
	agora := s.agora()
	// Novo SHA na mesma MR dentro do MESMO escopo (dono_id, maquina_id) torna obsoletas observações pendentes.
	if _, err := tx.ExecContext(ctx, `
		UPDATE ci_observacao
		SET estado_aceite = ?, atualizada_em = ?
		WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha <> ? AND estado_aceite = ?`,
		EstadoAceiteObsoleta, agora, donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, EstadoAceitePendente,
	); err != nil {
		return ObservacaoCI{}, err
	}

	// Invalida entregas pendentes de sinais de SHAs ou pipelines superados apenas dentro do mesmo (dono_id, maquina_id).
	if _, err := tx.ExecContext(ctx, `
		UPDATE ci_aviso_entrega e
		SET cancelada_em = ?, cancelada_motivo = ?
		FROM ci_sinal s
		WHERE e.sinal_id = s.id
		  AND e.entregue_em IS NULL AND e.cancelada_em IS NULL
		  AND s.dono_id = ? AND s.maquina_id = ?
		  AND s.forja = ? AND s.instancia = ? AND s.projeto = ? AND s.mr_iid = ?
		  AND (s.sha <> ? OR s.pipeline_id <> ?)`,
		agora, PrefixoMotivoSuperado+" novo sha ou pipeline",
		donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID,
	); err != nil {
		return ObservacaoCI{}, err
	}

	// Carrega existente (se houver) no mesmo escopo para preservar marcos iniciais sem congelar duração definitiva.
	var existente ObservacaoCI
	temExistente := false
	row := tx.QueryRowContext(ctx, colsObservacaoCI+` WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ?`,
		donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID)
	if cur, err := scanObservacaoCI(row); err == nil {
		existente = cur
		temExistente = true
	} else if !semLinha(err) {
		return ObservacaoCI{}, err
	}

	if temExistente {
		obs.PrimeiraObservacaoEm = existente.PrimeiraObservacaoEm
		if obs.ProjectID == "" {
			obs.ProjectID = existente.ProjectID
		}
		if obs.PipelineSource == "" {
			obs.PipelineSource = existente.PipelineSource
		}
		if obs.PipelineURL == "" {
			obs.PipelineURL = existente.PipelineURL
		}
		if obs.CheckQualityStatus == "" {
			obs.CheckQualityStatus = existente.CheckQualityStatus
		}
		if obs.CheckQualityEvidencia == "" {
			obs.CheckQualityEvidencia = existente.CheckQualityEvidencia
		}
		if obs.PipelineCriadaEm == nil {
			obs.PipelineCriadaEm = existente.PipelineCriadaEm
		}
		if obs.PipelineIniciadaEm == nil {
			obs.PipelineIniciadaEm = existente.PipelineIniciadaEm
		}
		if obs.PipelineFinalizadaEm == nil && estadoAceiteTerminal(obs.EstadoAceite) {
			obs.PipelineFinalizadaEm = existente.PipelineFinalizadaEm
		}
		if existente.PrimeiraFalhaObrigatoriaEm != nil {
			obs.PrimeiraFalhaObrigatoriaEm = existente.PrimeiraFalhaObrigatoriaEm
		}
		if existente.TerminoEm != nil && obs.TerminoEm == nil && estadoAceiteTerminal(obs.EstadoAceite) {
			obs.TerminoEm = existente.TerminoEm
		}
		if existente.FilaS != nil && obs.FilaS == nil {
			obs.FilaS = existente.FilaS
		}
		if existente.PrimeiraFalhaS != nil && obs.PrimeiraFalhaS == nil {
			obs.PrimeiraFalhaS = existente.PrimeiraFalhaS
		}
		if obs.UltimoErroCodigo == "" && obs.EstadoAceite == EstadoAceiteInconclusivo {
			obs.UltimoErroCodigo = existente.UltimoErroCodigo
			obs.UltimoErroMensagem = existente.UltimoErroMensagem
			obs.UltimoErroHTTP = existente.UltimoErroHTTP
			obs.UltimoErroEm = existente.UltimoErroEm
		}
	} else {
		if obs.PrimeiraObservacaoEm == "" {
			obs.PrimeiraObservacaoEm = agora
		}
	}

	if obs.UltimoErroCodigo != "" && obs.UltimoErroEm == nil {
		obs.UltimoErroEm = &agora
	}
	calcularMetricasObservacao(&obs)

	// Resolve a origem histórica (US, ciclo e onda) no momento da observação, preservando-a
	// mesmo se a US for reaberta posteriormente (avançando us.ciclo) ou movida de onda.
	var (
		usProjOrigem  sql.NullString
		usRefOrigem   sql.NullInt64
		usCicloOrigem sql.NullInt64
		ondaIDOrigem  sql.NullInt64
	)
	_ = tx.QueryRowContext(ctx, `
		SELECT u.projeto, u.ref, u.ciclo, COALESCE(a.onda_id, u.onda_id)
		FROM ci_assinatura a
		JOIN us u ON u.projeto = a.us_projeto AND u.ref = a.us_ref
		WHERE a.dono_id = ? AND a.maquina_id = ? AND a.forja = ? AND a.instancia = ? AND a.projeto = ? AND a.mr_iid = ?
		  AND a.us_projeto IS NOT NULL AND a.us_ref IS NOT NULL
		ORDER BY a.ativa DESC, a.id DESC LIMIT 1`,
		donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID,
	).Scan(&usProjOrigem, &usRefOrigem, &usCicloOrigem, &ondaIDOrigem)
	if !usProjOrigem.Valid && obs.MRURL != "" {
		_ = tx.QueryRowContext(ctx, `
			SELECT u.projeto, u.ref, u.ciclo, u.onda_id
			FROM mr m
			JOIN us u ON u.projeto = m.projeto AND u.ref = m.ref
			WHERE m.url = ?
			ORDER BY u.onda_id DESC LIMIT 1`,
			obs.MRURL,
		).Scan(&usProjOrigem, &usRefOrigem, &usCicloOrigem, &ondaIDOrigem)
	}

	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO ci_observacao (
			dono_id, maquina_id, forja, instancia, projeto, project_id, mr_iid, mr_url, sha, pipeline_id,
			pipeline_source, pipeline_status, pipeline_url, estado_aceite,
			check_quality_status, check_quality_evidencia,
			pipeline_criada_em, pipeline_iniciada_em, pipeline_finalizada_em,
			primeira_observacao_em, primeira_falha_obrigatoria_em, termino_em,
			fila_s, primeira_falha_s, duracao_total_s,
			ultimo_erro_codigo, ultimo_erro_mensagem, ultimo_erro_http, ultimo_erro_em, atualizada_em,
			us_projeto, us_ref, us_ciclo, onda_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (dono_id, maquina_id, forja, instancia, projeto, mr_iid, sha, pipeline_id) DO UPDATE SET
			project_id = excluded.project_id,
			mr_url = excluded.mr_url,
			pipeline_source = excluded.pipeline_source,
			pipeline_status = excluded.pipeline_status,
			pipeline_url = excluded.pipeline_url,
			estado_aceite = excluded.estado_aceite,
			check_quality_status = excluded.check_quality_status,
			check_quality_evidencia = excluded.check_quality_evidencia,
			pipeline_criada_em = excluded.pipeline_criada_em,
			pipeline_iniciada_em = excluded.pipeline_iniciada_em,
			pipeline_finalizada_em = excluded.pipeline_finalizada_em,
			primeira_falha_obrigatoria_em = excluded.primeira_falha_obrigatoria_em,
			termino_em = excluded.termino_em,
			fila_s = excluded.fila_s,
			primeira_falha_s = excluded.primeira_falha_s,
			duracao_total_s = excluded.duracao_total_s,
			ultimo_erro_codigo = excluded.ultimo_erro_codigo,
			ultimo_erro_mensagem = excluded.ultimo_erro_mensagem,
			ultimo_erro_http = excluded.ultimo_erro_http,
			ultimo_erro_em = excluded.ultimo_erro_em,
			atualizada_em = excluded.atualizada_em
		RETURNING id`,
		donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, nullStr(obs.ProjectID), obs.MRIID, obs.MRURL, obs.SHA, obs.PipelineID,
		nullStr(obs.PipelineSource), obs.PipelineStatus, nullStr(obs.PipelineURL), obs.EstadoAceite,
		nullStr(obs.CheckQualityStatus), nullStr(limitar(obs.CheckQualityEvidencia, 500)),
		obs.PipelineCriadaEm, obs.PipelineIniciadaEm, obs.PipelineFinalizadaEm,
		obs.PrimeiraObservacaoEm, obs.PrimeiraFalhaObrigatoriaEm, obs.TerminoEm,
		obs.FilaS, obs.PrimeiraFalhaS, obs.DuracaoTotalS,
		nullStr(obs.UltimoErroCodigo), nullStr(limitar(obs.UltimoErroMensagem, 500)), obs.UltimoErroHTTP, obs.UltimoErroEm, agora,
		usProjOrigem, usRefOrigem, usCicloOrigem, ondaIDOrigem,
	).Scan(&id)
	if err != nil {
		return ObservacaoCI{}, err
	}
	salva, err := scanObservacaoCI(tx.QueryRowContext(ctx, colsObservacaoCI+` WHERE id = ?`, id))
	if err != nil {
		return ObservacaoCI{}, err
	}
	if err := s.emitirResultadoCITx(ctx, tx, donoID, maquinaID, salva, false, usProjOrigem, usRefOrigem, usCicloOrigem, ondaIDOrigem); err != nil {
		return ObservacaoCI{}, err
	}
	return salva, nil
}

const colsSinalCI = `SELECT id, observacao_id, forja, instancia, projeto, COALESCE(project_id, ''), mr_iid, mr_url,
	pipeline_id, pipeline_status, pipeline_source, sha, job, produtor, external_id, job_id, tentativa, status,
	failure_reason, allow_failure, COALESCE(web_url, ''), iniciado_em, finalizado_em, conflito_identidade, diagnostico_antecipado, aceite, detectado_em
	FROM ci_sinal`

func scanSinalCI(r scanner) (SinalCI, error) {
	var s SinalCI
	s.Tipo = TipoSinalFalhaObrigatoria
	err := r.Scan(&s.ID, &s.ObservacaoID, &s.Forja, &s.Instancia, &s.Projeto, &s.ProjectID, &s.MRIID, &s.MRURL,
		&s.PipelineID, &s.PipelineStatus, &s.PipelineSource, &s.SHA, &s.Job, &s.Produtor, &s.ExternalID, &s.JobID, &s.Tentativa, &s.Status,
		&s.FailureReason, &s.AllowFailure, &s.WebURL, &s.IniciadoEm, &s.FinalizadoEm, &s.ConflitoIdentidade, &s.DiagnosticoAntecipado, &s.Aceite, &s.DetectadoEm)
	return s, err
}

// reconciliarEntregasSinalTx garante entrega idempotente para todos os assinantes ativos do mesmo
// escopo (dono_id, maquina_id), sem jamais duplicar nem reabrir entregas já existentes (S1).
func reconciliarEntregasSinalTx(ctx context.Context, tx *tx, sinalID int64, donoID string, maquinaID int64, forja, instancia, projeto string, mrIID int, job string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT a.assinante, COALESCE(a.jobs_obrigatorios, ''), COALESCE(a.vinculo_instancia_id, w.vinculo_instancia_id)
		FROM ci_assinatura a
		LEFT JOIN onda w ON w.id = a.onda_id
		WHERE a.ativa = TRUE AND a.dono_id = ? AND a.maquina_id = ? AND a.forja = ? AND a.instancia = ? AND a.projeto = ? AND a.mr_iid = ?
		ORDER BY a.id`,
		donoID, maquinaID, forja, instancia, projeto, mrIID)
	if err != nil {
		return err
	}
	type assVinculo struct {
		ass       string
		vinculoID *int64
	}
	var assinantes []assVinculo
	for rows.Next() {
		var ass, jobs string
		var vid *int64
		if err := rows.Scan(&ass, &jobs, &vid); err != nil {
			rows.Close()
			return err
		}
		if jobCoincideFiltroCSV(jobs, job) {
			assinantes = append(assinantes, assVinculo{ass: ass, vinculoID: vid})
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, av := range assinantes {
		// S11: grava vinculo_instancia_id na linha do aviso gerado, preservando a identidade
		// mesmo se a assinatura for atualizada depois para outra onda.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ci_aviso_entrega (sinal_id, assinante, vinculo_instancia_id) VALUES (?, ?, ?)
			ON CONFLICT (sinal_id, assinante) DO NOTHING`, sinalID, av.ass, av.vinculoID); err != nil {
			return err
		}
	}
	return nil
}

// RegistrarSinalCI grava um sinal antecipado de falha obrigatória de forma idempotente por
// (dono_id, maquina_id, forja, instancia, projeto, mr_iid, sha, pipeline_id, job, job_id),
// derivando a tentativa com base no histórico persistido quando a forja não retorna tentativas
// anteriores (S4) e reconciliando entregas idempotentes para todos os assinantes do escopo (S1).
// Nunca aprova nem altera o estado de aceite para aceita.
func (s *Store) RegistrarSinalCI(ctx context.Context, sig SinalCI) (SinalCI, bool, error) {
	forja, instancia, projeto, mrIID, mrURL, err := normalizarAlvoCI(sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.MRURL)
	if err != nil {
		return SinalCI{}, false, err
	}
	sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.MRURL = forja, instancia, projeto, mrIID, mrURL
	sig.Tipo = TipoSinalFalhaObrigatoria
	sig.DiagnosticoAntecipado = true
	sig.Aceite = false
	sig.AllowFailure = false
	sig.SHA = strings.TrimSpace(sig.SHA)
	sig.Job = strings.TrimSpace(sig.Job)
	sig.Produtor = NormalizarProdutorCI(sig.Produtor)
	sig.ExternalID = strings.TrimSpace(sig.ExternalID)
	if sig.IniciadoEm != nil {
		if ini, _ := MesclarInstanteCI("", *sig.IniciadoEm, ModoInstanteInicio); ini != "" {
			sig.IniciadoEm = ptrStrOuNil(ini)
		} else {
			sig.IniciadoEm = nil
		}
	}
	if sig.FinalizadoEm != nil {
		if fim, _ := MesclarInstanteCI("", *sig.FinalizadoEm, ModoInstanteFim); fim != "" {
			sig.FinalizadoEm = ptrStrOuNil(fim)
		} else {
			sig.FinalizadoEm = nil
		}
	}
	sig.PipelineStatus = strings.TrimSpace(sig.PipelineStatus)
	sig.PipelineSource = strings.TrimSpace(sig.PipelineSource)
	sig.Status = strings.TrimSpace(sig.Status)
	if sig.SHA == "" || sig.Job == "" || sig.JobID <= 0 || sig.Tentativa <= 0 || sig.PipelineStatus == "" || sig.PipelineSource == "" || sig.Status == "" {
		return SinalCI{}, false, uso("sinal de CI incompleto: exige sha, job, job_id > 0, tentativa > 0, pipeline_status, pipeline_source e status", "")
	}

	var out SinalCI
	criado := false
	err = s.escrever(ctx, func(tx *tx) error {
		donoID, maquinaID, err := s.escopoEscritaCI(ctx, tx)
		if err != nil {
			return err
		}
		if err := autorizarEscritaAlvoCI(ctx, tx, donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID); err != nil {
			return err
		}
		agora := s.agora()
		if sig.DetectadoEm == "" {
			sig.DetectadoEm = agora
		}
		// Garante a observação correspondente no mesmo escopo e registra o marco de primeira falha obrigatória.
		obs, err := s.registrarObservacaoCITx(ctx, tx, donoID, maquinaID, ObservacaoCI{
			Forja:                      sig.Forja,
			Instancia:                  sig.Instancia,
			Projeto:                    sig.Projeto,
			ProjectID:                  sig.ProjectID,
			MRIID:                      sig.MRIID,
			MRURL:                      sig.MRURL,
			SHA:                        sig.SHA,
			PipelineID:                 sig.PipelineID,
			PipelineSource:             sig.PipelineSource,
			PipelineStatus:             sig.PipelineStatus,
			EstadoAceite:               EstadoAceitePendente,
			PrimeiraFalhaObrigatoriaEm: &sig.DetectadoEm,
		})
		if err != nil {
			return err
		}

		// Idempotência pela identidade imutável da execução (job_id) dentro do escopo (dono_id, maquina_id),
		// independente de variações em metadados opcionais (app, suite, external_id) entre leituras/reinícios (B1).
		existente, err := scanSinalCI(tx.QueryRowContext(ctx, colsSinalCI+`
			WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ? AND job_id = ?`,
			donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.SHA, sig.PipelineID, sig.JobID))
		if err == nil {
			// Enriquece campos ausentes e funde metadados semanticamente quando o mesmo job_id
			// for reconfirmado, jamais complementando identidade a partir de amostra incompatível (B1 R16).
			novoProd := existente.Produtor
			novoExt := existente.ExternalID
			confIdent := existente.ConflitoIdentidade || sig.ConflitoIdentidade
			if !existente.ConflitoIdentidade {
				_, pMesclado, eMesclado, ci := MesclarIdentidadeCI(existente.Job, existente.Produtor, existente.ExternalID, sig.Job, sig.Produtor, sig.ExternalID)
				if ci {
					confIdent = true
				} else {
					novoProd = pMesclado
					novoExt = eMesclado
				}
			}
			if novoProd != existente.Produtor {
				var conflito int
				if err := tx.QueryRowContext(ctx, `
					SELECT COUNT(*) FROM ci_sinal
					WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ? AND job = ? AND produtor = ? AND tentativa = ? AND id <> ?`,
					donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.SHA, sig.PipelineID, existente.Job, novoProd, existente.Tentativa, existente.ID).Scan(&conflito); err != nil || conflito > 0 {
					novoProd = existente.Produtor
				}
			}
			novoIniStr, _ := MesclarInstanteCI(valorPtrStr(existente.IniciadoEm), valorPtrStr(sig.IniciadoEm), ModoInstanteInicio)
			novoFimStr, _ := MesclarInstanteCI(valorPtrStr(existente.FinalizadoEm), valorPtrStr(sig.FinalizadoEm), ModoInstanteFim)
			novoIni := ptrStrOuNil(novoIniStr)
			novoFim := ptrStrOuNil(novoFimStr)
			if novoProd != existente.Produtor || novoExt != existente.ExternalID || novoIniStr != valorPtrStr(existente.IniciadoEm) || novoFimStr != valorPtrStr(existente.FinalizadoEm) || confIdent != existente.ConflitoIdentidade {
				if _, err := tx.ExecContext(ctx, `
					UPDATE ci_sinal SET produtor = ?, external_id = ?, iniciado_em = ?, finalizado_em = ?, conflito_identidade = ? WHERE id = ?`,
					novoProd, novoExt, novoIni, novoFim, confIdent, existente.ID); err == nil {
					existente.Produtor = novoProd
					existente.ExternalID = novoExt
					existente.IniciadoEm = novoIni
					existente.FinalizadoEm = novoFim
					existente.ConflitoIdentidade = confIdent
				}
			}
			// Mesmo job_id já registrado: reconcilia entregas pelo nome literal para eventuais novos assinantes sem repetir entregues (S1).
			if err := reconciliarEntregasSinalTx(ctx, tx, existente.ID, donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, existente.Job); err != nil {
				return err
			}
			out = existente
			return nil
		}
		if !semLinha(err) {
			return err
		}

		// Novo job_id: deriva tentativa estável usando histórico persistido do mesmo (job, produtor) no escopo (S4/B2).
		var maxTent int
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(tentativa), 0)
			FROM ci_sinal
			WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ? AND job = ? AND produtor = ?`,
			donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.SHA, sig.PipelineID, sig.Job, sig.Produtor).Scan(&maxTent); err != nil {
			return err
		}
		if sig.Tentativa <= maxTent {
			sig.Tentativa = maxTent + 1
		}

		var id int64
		err = tx.QueryRowContext(ctx, `
			INSERT INTO ci_sinal (
				observacao_id, dono_id, maquina_id, forja, instancia, projeto, project_id, mr_iid, mr_url,
				pipeline_id, pipeline_status, pipeline_source, sha, job, produtor, external_id, job_id, tentativa, status,
				failure_reason, allow_failure, web_url, iniciado_em, finalizado_em, conflito_identidade, diagnostico_antecipado, aceite, detectado_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, ?, ?, ?, ?, TRUE, FALSE, ?)
			RETURNING id`,
			obs.ID, donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, nullStr(sig.ProjectID), sig.MRIID, sig.MRURL,
			sig.PipelineID, sig.PipelineStatus, sig.PipelineSource, sig.SHA, sig.Job, sig.Produtor, sig.ExternalID, sig.JobID, sig.Tentativa, sig.Status,
			sig.FailureReason, nullStr(sig.WebURL), sig.IniciadoEm, sig.FinalizadoEm, sig.ConflitoIdentidade, sig.DetectadoEm,
		).Scan(&id)
		if err != nil {
			return err
		}
		criado = true
		if err := s.emitirResultadoCITx(ctx, tx, donoID, maquinaID, obs, true, sql.NullString{}, sql.NullInt64{}, sql.NullInt64{}, sql.NullInt64{}); err != nil {
			return err
		}

		if err := reconciliarEntregasSinalTx(ctx, tx, id, donoID, maquinaID, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.Job); err != nil {
			return err
		}

		out, err = scanSinalCI(tx.QueryRowContext(ctx, colsSinalCI+` WHERE id = ?`, id))
		return err
	})
	return out, criado, err
}

// AvisosCIPendentes lista os avisos antecipados de CI ainda não entregues nem cancelados para
// assinantes ativos no escopo (dono_id, maquina_id) corrente (excluindo 'incerta').
func (s *Store) AvisosCIPendentes(ctx context.Context) ([]AvisoCI, error) {
	return s.avisosCIFiltrados(ctx, false)
}

// AvisosCIIncertosParaReconciliar lista exclusivamente avisos de CI cujo registro durável
// está em 'incerta', para reconciliação somente-leitura de recibo no receptor dedicado
// (nunca reenvio automático) (S12).
func (s *Store) AvisosCIIncertosParaReconciliar(ctx context.Context) ([]AvisoCI, error) {
	return s.avisosCIFiltrados(ctx, true)
}

func (s *Store) avisosCIFiltrados(ctx context.Context, somenteIncerta bool) ([]AvisoCI, error) {
	out := []AvisoCI{}
	err := s.ler(ctx, func(tx *tx) error {
		qctx := soProprias(ctx)
		m, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		var where []string
		var args []any
		where = append(where, "e.entregue_em IS NULL", "e.cancelada_em IS NULL", "a.ativa = TRUE", "o.estado_aceite <> ?", "s.maquina_id = ?")
		args = append(args, EstadoAceiteObsoleta, m)
		if somenteIncerta {
			where = append(where, "e.status = ?")
			args = append(args, StatusAvisoIncerta)
		} else {
			where = append(where, "e.status NOT IN ('entregue', 'incerta')")
		}
		filtroDono, argsDono := condicaoDono(qctx, "s.dono_id")
		sqlStr := `SELECT s.id, s.observacao_id, s.forja, s.instancia, s.projeto, COALESCE(s.project_id, ''), s.mr_iid, s.mr_url,
			s.pipeline_id, s.pipeline_status, s.pipeline_source, s.sha, s.job, s.produtor, s.external_id, s.job_id, s.tentativa, s.status,
			s.failure_reason, s.allow_failure, COALESCE(s.web_url, ''), s.iniciado_em, s.finalizado_em, s.conflito_identidade, s.diagnostico_antecipado, s.aceite, s.detectado_em,
			e.assinante, COALESCE(a.coordenador, ''), COALESCE(a.pane_id, ''), a.onda_id, COALESCE(e.vinculo_instancia_id, a.vinculo_instancia_id, w.vinculo_instancia_id)
			FROM ci_aviso_entrega e
			JOIN ci_sinal s ON s.id = e.sinal_id
			JOIN ci_observacao o ON o.id = s.observacao_id
			JOIN ci_assinatura a ON a.dono_id = s.dono_id AND a.maquina_id = s.maquina_id
			  AND a.forja = s.forja AND a.instancia = s.instancia AND a.projeto = s.projeto AND a.mr_iid = s.mr_iid AND a.assinante = e.assinante
			LEFT JOIN onda w ON w.id = a.onda_id
			WHERE ` + strings.Join(where, " AND ") + filtroDono + ` ORDER BY s.id, e.assinante`
		args = append(args, argsDono...)
		rows, err := tx.QueryContext(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var av AvisoCI
			av.Sinal.Tipo = TipoSinalFalhaObrigatoria
			if err := rows.Scan(
				&av.Sinal.ID, &av.Sinal.ObservacaoID, &av.Sinal.Forja, &av.Sinal.Instancia, &av.Sinal.Projeto, &av.Sinal.ProjectID, &av.Sinal.MRIID, &av.Sinal.MRURL,
				&av.Sinal.PipelineID, &av.Sinal.PipelineStatus, &av.Sinal.PipelineSource, &av.Sinal.SHA, &av.Sinal.Job, &av.Sinal.Produtor, &av.Sinal.ExternalID, &av.Sinal.JobID, &av.Sinal.Tentativa, &av.Sinal.Status,
				&av.Sinal.FailureReason, &av.Sinal.AllowFailure, &av.Sinal.WebURL, &av.Sinal.IniciadoEm, &av.Sinal.FinalizadoEm, &av.Sinal.ConflitoIdentidade, &av.Sinal.DiagnosticoAntecipado, &av.Sinal.Aceite, &av.Sinal.DetectadoEm,
				&av.Assinante, &av.Coordenador, &av.PaneID, &av.OndaID, &av.VinculoInstanciaID,
			); err != nil {
				return err
			}
			out = append(out, av)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if out[i].VinculoInstanciaID != nil && *out[i].VinculoInstanciaID > 0 {
				v, errV := carregarVinculoInstancia(ctx, tx, *out[i].VinculoInstanciaID)
				if errV != nil {
					return errV
				}
				if v != nil {
					out[i].Vinculo = v
					if v.PaneID != "" {
						out[i].PaneID = v.PaneID
					}
				}
			}
		}
		return nil
	})
	return out, err
}

// ReservarAvisosCI reivindica exclusivamente avisos de CI antes do envio, derivando
// vinculo_instancia_id da onda (A1 + A2 + R2 #1/#2). Reservas expiradas sem recibo
// passam para 'incerta' em vez de reenviar automaticamente.
func (s *Store) ReservarAvisosCI(ctx context.Context, emissor string, itens []ChaveAvisoCI) ([]ChaveAvisoCI, error) {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return nil, uso("emissor obrigatório para reservar avisos de CI", "")
	}
	if len(itens) == 0 {
		return nil, nil
	}
	var reservadas []ChaveAvisoCI
	err := s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		for _, it := range itens {
			if it.SinalID <= 0 || strings.TrimSpace(it.Assinante) == "" {
				return uso("sinal_id e assinante são obrigatórios", "")
			}
			if err := autorizarEntregaCI(ctx, tx, it.SinalID, it.Assinante); err != nil {
				return err
			}
			// Deriva vínculo imutável priorizando o vínculo congelado na própria entrega histórica (S11),
			// depois a onda e a assinatura atual (A1 + A2 + R2 #1/#2).
			var vinculoOnda *int64
			var rtOnda string
			errV := tx.QueryRowContext(ctx, `SELECT COALESCE(v.runtime, w.runtime, 'herdr'), COALESCE(e.vinculo_instancia_id, w.vinculo_instancia_id, a.vinculo_instancia_id)
				FROM ci_aviso_entrega e
				JOIN ci_sinal s ON s.id = e.sinal_id
				JOIN ci_assinatura a ON a.dono_id = s.dono_id AND a.maquina_id = s.maquina_id
				  AND a.forja = s.forja AND a.instancia = s.instancia AND a.projeto = s.projeto AND a.mr_iid = s.mr_iid AND a.assinante = e.assinante
				LEFT JOIN onda w ON w.id = a.onda_id
				LEFT JOIN coordenador_vinculo_instancia v ON v.id = COALESCE(e.vinculo_instancia_id, w.vinculo_instancia_id, a.vinculo_instancia_id)
				WHERE e.sinal_id = ? AND e.assinante = ? LIMIT 1`, it.SinalID, it.Assinante).Scan(&rtOnda, &vinculoOnda)
			if errV != nil && !semLinha(errV) {
				return errV
			}
			if rtOnda == RuntimeHerdrCore {
				if err := exigirAPIDesktop(ctx, "ReservarAvisosCI"); err != nil {
					return err
				}
			}
			if it.VinculoInstanciaID != nil && vinculoOnda != nil && *it.VinculoInstanciaID != *vinculoOnda {
				return conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo de instância %d diverge do vínculo fixado na onda (%d)", *it.VinculoInstanciaID, *vinculoOnda),
					"derive a reserva de CI do vínculo imutável fixado na criação da onda")
			}
			var stAtual string
			var resEm, entEm, cancEm sql.NullString
			errQ := tx.QueryRowContext(ctx, `SELECT status, reservada_em, entregue_em, cancelada_em FROM ci_aviso_entrega WHERE sinal_id = ? AND assinante = ?`, it.SinalID, it.Assinante).
				Scan(&stAtual, &resEm, &entEm, &cancEm)
			if semLinha(errQ) || entEm.Valid || cancEm.Valid {
				continue
			}
			if errQ != nil {
				return errQ
			}
			switch {
			case stAtual == StatusAvisoPendente || stAtual == StatusAvisoFalhaPreEnvio:
				if _, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
					SET status = ?, emissor = ?, reservada_em = ?, vinculo_instancia_id = COALESCE(vinculo_instancia_id, ?), falha_motivo = NULL, atualizada_em = ?
					WHERE sinal_id = ? AND assinante = ?`,
					StatusAvisoReservada, emissor, agora, vinculoOnda, agora, it.SinalID, it.Assinante); err != nil {
					return err
				}
				it.VinculoInstanciaID = vinculoOnda
				reservadas = append(reservadas, it)
			case stAtual == StatusAvisoReservada && reservaExpirada(resEm, agora, TTLReservaAvisoPadrao):
				if _, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
					SET status = ?, falha_em = ?, falha_motivo = ?, atualizada_em = ?
					WHERE sinal_id = ? AND assinante = ?`,
					StatusAvisoIncerta, agora, "reserva_expirada_sem_recibo", agora, it.SinalID, it.Assinante); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return reservadas, err
}

// ConfirmarEntregaAvisoCI conclui uma reserva de aviso de CI após evidência atribuível
// ('entregue'), falha comprovadamente pré-envio ('falha_pre_envio') ou resultado incerto ('incerta').
func (s *Store) ConfirmarEntregaAvisoCI(ctx context.Context, emissor string, it ChaveAvisoCI, status, motivo string) error {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return uso("emissor obrigatório para confirmar entrega de aviso de CI", "")
	}
	if status != StatusAvisoEntregue && status != StatusAvisoFalhaPreEnvio && status != StatusAvisoIncerta {
		return uso(fmt.Sprintf("status de confirmação %q inválido", status), "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := autorizarEntregaCI(ctx, tx, it.SinalID, it.Assinante); err != nil {
			return err
		}
		var exEmissor sql.NullString
		var exStatus string
		if err := tx.QueryRowContext(ctx, `SELECT emissor, status FROM ci_aviso_entrega WHERE sinal_id = ? AND assinante = ?`, it.SinalID, it.Assinante).
			Scan(&exEmissor, &exStatus); err != nil {
			if semLinha(err) {
				return naoEncontrado("reserva de aviso de CI não encontrada", "")
			}
			return err
		}
		// B5: exige reserva ativa válida e titularidade estrita do emissor (recusa baixa sem reserva ou por outro emissor).
		if exStatus == StatusAvisoEntregue && status == StatusAvisoEntregue && exEmissor.Valid && exEmissor.String == emissor {
			return nil
		}
		// S12: promoção explícita de 'incerta' -> 'entregue' mediante prova de recibo recuperado
		// do receptor dedicado após queda/reinício (sem reenviar).
		if exStatus == StatusAvisoIncerta && status == StatusAvisoEntregue && strings.HasPrefix(strings.TrimSpace(motivo), "recibo:") {
			if !motivoPromocaoReciboValido(motivo) {
				return conflito("recibo_invalido",
					fmt.Sprintf("recibo vazio ou malformado no motivo %q para o aviso de CI (%d/%s)", motivo, it.SinalID, it.Assinante),
					"informe o identificador do recibo após recibo:")
			}
			agora := s.agora()
			_, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
				SET status = ?, emissor = ?, entregue_em = COALESCE(entregue_em, ?), falha_em = NULL, falha_motivo = NULL, atualizada_em = ?
				WHERE sinal_id = ? AND assinante = ? AND status = ?`, StatusAvisoEntregue, emissor, agora, agora, it.SinalID, it.Assinante, StatusAvisoIncerta)
			return err
		}
		if exStatus != StatusAvisoReservada {
			return conflito("sem_reserva_ativa",
				fmt.Sprintf("aviso de CI (%d/%s) está em estado %q e não possui reserva ativa para confirmação", it.SinalID, it.Assinante, exStatus),
				"reserve o aviso via ReservarAvisosCI antes de confirmar entrega")
		}
		if !exEmissor.Valid || strings.TrimSpace(exEmissor.String) == "" || exEmissor.String != emissor {
			return conflito("emissor_divergente", "reserva de aviso de CI não pertence a este emissor", "")
		}
		agora := s.agora()
		switch status {
		case StatusAvisoEntregue:
			_, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
				SET status = ?, entregue_em = COALESCE(entregue_em, ?), falha_em = NULL, falha_motivo = NULL, atualizada_em = ?
				WHERE sinal_id = ? AND assinante = ?`, StatusAvisoEntregue, agora, agora, it.SinalID, it.Assinante)
			return err
		case StatusAvisoFalhaPreEnvio:
			_, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
				SET status = ?, falha_em = ?, falha_motivo = ?, atualizada_em = ?
				WHERE sinal_id = ? AND assinante = ? AND entregue_em IS NULL`, StatusAvisoFalhaPreEnvio, agora, limitar(motivo, 300), agora, it.SinalID, it.Assinante)
			return err
		default: // incerta
			_, err := tx.ExecContext(ctx, `UPDATE ci_aviso_entrega
				SET status = ?, falha_em = ?, falha_motivo = ?, atualizada_em = ?
				WHERE sinal_id = ? AND assinante = ? AND entregue_em IS NULL`, StatusAvisoIncerta, agora, limitar(motivo, 300), agora, it.SinalID, it.Assinante)
			return err
		}
	})
}

// MarcarAvisoCIEntregue registra a entrega do aviso antecipado ao assinante (idempotente),
// exigindo autorização do dono/máquina quando há usuário no contexto (B1).
// Em avisos herdr-core (Desktop), a baixa legada sem reserva é recusada (B5): use ReservarAvisosCI
// e ConfirmarEntregaAvisoCI.
func (s *Store) MarcarAvisoCIEntregue(ctx context.Context, sinalID int64, assinante string) error {
	assinante = strings.TrimSpace(assinante)
	if sinalID <= 0 || assinante == "" {
		return uso("sinal_id e assinante são obrigatórios", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := autorizarEntregaCI(ctx, tx, sinalID, assinante); err != nil {
			return err
		}
		if s.ultima >= 33 {
			var rtAviso string
			errRT := tx.QueryRowContext(ctx, `SELECT COALESCE(v.runtime, w.runtime, 'herdr')
				FROM ci_aviso_entrega e
				JOIN ci_sinal s ON s.id = e.sinal_id
				JOIN ci_assinatura a ON a.dono_id = s.dono_id AND a.maquina_id = s.maquina_id
				  AND a.forja = s.forja AND a.instancia = s.instancia AND a.projeto = s.projeto AND a.mr_iid = s.mr_iid AND a.assinante = e.assinante
				LEFT JOIN onda w ON w.id = a.onda_id
				LEFT JOIN coordenador_vinculo_instancia v ON v.id = COALESCE(e.vinculo_instancia_id, a.vinculo_instancia_id, w.vinculo_instancia_id)
				WHERE e.sinal_id = ? AND e.assinante = ? LIMIT 1`, sinalID, assinante).Scan(&rtAviso)
			if errRT != nil && !semLinha(errRT) {
				return errRT
			}
			if rtAviso == RuntimeHerdrCore {
				if err := exigirAPIDesktop(ctx, "MarcarAvisoCIEntregue"); err != nil {
					return err
				}
				return conflito("sem_reserva_ativa",
					fmt.Sprintf("baixa legada MarcarAvisoCIEntregue não é permitida para aviso herdr-core (%d/%s)", sinalID, assinante),
					"reserve o aviso via ReservarAvisosCI e confirme via ConfirmarEntregaAvisoCI")
			}
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE ci_aviso_entrega
			SET entregue_em = COALESCE(entregue_em, ?), falha_em = NULL, falha_motivo = NULL
			WHERE sinal_id = ? AND assinante = ? AND cancelada_em IS NULL`,
			s.agora(), sinalID, assinante)
		return err
	})
}

// RegistrarFalhaAvisoCI anota uma tentativa de entrega que falhou para diagnóstico.
// Quando motivo começa com PrefixoMotivoSuperado ("superado:"), cancela definitivamente a entrega
// pendente para que avisos de tentativas comprovadamente substituídas por retry/push não sejam reenviados.
func (s *Store) RegistrarFalhaAvisoCI(ctx context.Context, sinalID int64, assinante, motivo string) error {
	assinante = strings.TrimSpace(assinante)
	if sinalID <= 0 || assinante == "" {
		return uso("sinal_id e assinante são obrigatórios", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := autorizarEntregaCI(ctx, tx, sinalID, assinante); err != nil {
			return err
		}
		agora := s.agora()
		if strings.HasPrefix(motivo, PrefixoMotivoSuperado) {
			_, err := tx.ExecContext(ctx, `
				UPDATE ci_aviso_entrega
				SET cancelada_em = COALESCE(cancelada_em, ?), cancelada_motivo = ?
				WHERE sinal_id = ? AND assinante = ? AND entregue_em IS NULL`,
				agora, limitar(motivo, 300), sinalID, assinante)
			return err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE ci_aviso_entrega
			SET falha_em = ?, falha_motivo = ?
			WHERE sinal_id = ? AND assinante = ? AND entregue_em IS NULL AND cancelada_em IS NULL`,
			agora, limitar(motivo, 300), sinalID, assinante)
		return err
	})
}

// ListarSinaisCI devolve os sinais antecipados de CI conforme o filtro e o recorte direto por dono_id (B1).
func (s *Store) ListarSinaisCI(ctx context.Context, f FiltroSinaisCI) ([]SinalCI, error) {
	out := []SinalCI{}
	err := s.ler(ctx, func(tx *tx) error {
		qctx := ctx
		if f.SoDaqui {
			qctx = soProprias(ctx)
		}
		var where []string
		var args []any
		if f.Forja != "" {
			where = append(where, "forja = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Forja)))
		}
		if f.Instancia != "" {
			where = append(where, "instancia = ?")
			args = append(args, normalizarInstancia(f.Instancia))
		}
		if f.Projeto != "" {
			where = append(where, "projeto = ?")
			args = append(args, strings.TrimSpace(f.Projeto))
		}
		if f.MRIID > 0 {
			where = append(where, "mr_iid = ?")
			args = append(args, f.MRIID)
		}
		if f.MRURL != "" {
			if m, err := refs.ParseMR(f.MRURL); err == nil {
				where = append(where, "mr_url = ?")
				args = append(args, m.URL)
			} else {
				where = append(where, "mr_url = ?")
				args = append(args, strings.TrimSpace(f.MRURL))
			}
		}
		if f.SHA != "" {
			where = append(where, "sha = ?")
			args = append(args, strings.TrimSpace(f.SHA))
		}
		if f.PipelineID > 0 {
			where = append(where, "pipeline_id = ?")
			args = append(args, f.PipelineID)
		}
		if f.Job != "" {
			where = append(where, "job = ?")
			args = append(args, strings.TrimSpace(f.Job))
		}
		if f.SoDaqui {
			m, err := maquinaLida(ctx, tx)
			if err != nil {
				return err
			}
			where = append(where, "maquina_id = ?")
			args = append(args, m)
		}
		filtroDono, argsDono := condicaoDono(qctx, "dono_id")
		sqlStr := colsSinalCI + " WHERE 1=1"
		if len(where) > 0 {
			sqlStr += " AND " + strings.Join(where, " AND ")
		}
		sqlStr += filtroDono + " ORDER BY id"
		args = append(args, argsDono...)
		rows, err := tx.QueryContext(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sig, err := scanSinalCI(rows)
			if err != nil {
				return err
			}
			out = append(out, sig)
		}
		return rows.Err()
	})
	return out, err
}

// RegistrarChecksCI persiste o histórico completo de check-runs observados (verdes, em curso, falhos)
// no escopo (dono_id, maquina_id, observação) por job_id imutável, sem alterar o estado_aceite nem a
// duração de uma observação já existente. Campos opcionais ausentes são enriquecidos quando chegam
// em leituras posteriores, sem nunca sobrescrever valores já preenchidos nem alterar visto_lote.
func (s *Store) RegistrarChecksCI(ctx context.Context, obs ObservacaoCI, checks []CheckCI) error {
	if len(checks) == 0 {
		return nil
	}
	forja, instancia, projeto, mrIID, mrURL, err := normalizarAlvoCI(obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.MRURL)
	if err != nil {
		return err
	}
	obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.MRURL = forja, instancia, projeto, mrIID, mrURL
	obs.SHA = strings.TrimSpace(obs.SHA)
	if obs.SHA == "" {
		return uso("sha é obrigatório ao registrar checks de CI", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		donoID, maquinaID, err := s.escopoEscritaCI(ctx, tx)
		if err != nil {
			return err
		}
		if err := autorizarEscritaAlvoCI(ctx, tx, donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID); err != nil {
			return err
		}
		// Localiza observação existente SEM alterá-la (preserva estado_aceite e duracao_total_s em push/erro).
		var obsID int64
		err = tx.QueryRowContext(ctx, `
			SELECT id FROM ci_observacao
			WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ?`,
			donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID).Scan(&obsID)
		if semLinha(err) {
			if obs.PipelineStatus == "" {
				obs.PipelineStatus = "running"
			}
			obs.EstadoAceite = EstadoAceitePendente
			criada, err := s.registrarObservacaoCITx(ctx, tx, donoID, maquinaID, obs)
			if err != nil {
				return err
			}
			obsID = criada.ID
		} else if err != nil {
			return err
		}

		// Carrega checks já persistidos no escopo para aplicar a fusão semântica centralizada
		// (produtor por componentes, instantes RFC3339Nano com envelope temporal e preservação terminal).
		existentes := map[int64]CheckCI{}
		rows, err := tx.QueryContext(ctx, `
			SELECT id, observacao_id, forja, instancia, projeto, mr_iid, sha, pipeline_id,
				job, produtor, external_id, job_id, status, failure_reason, allow_failure,
				COALESCE(web_url, ''), iniciado_em, finalizado_em, visto_lote, ultimo_lote, conflito, conflito_identidade, atualizado_em
			FROM ci_check
			WHERE dono_id = ? AND maquina_id = ? AND forja = ? AND instancia = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ?`,
			donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID)
		if err != nil {
			return err
		}
		var maxLote int64
		for rows.Next() {
			var e CheckCI
			if err := rows.Scan(
				&e.ID, &e.ObservacaoID, &e.Forja, &e.Instancia, &e.Projeto, &e.MRIID, &e.SHA, &e.PipelineID,
				&e.Job, &e.Produtor, &e.ExternalID, &e.JobID, &e.Status, &e.FailureReason, &e.AllowFailure,
				&e.WebURL, &e.IniciadoEm, &e.FinalizadoEm, &e.VistoLote, &e.UltimoLote, &e.Conflito, &e.ConflitoIdentidade, &e.AtualizadoEm,
			); err != nil {
				rows.Close()
				return err
			}
			existentes[e.JobID] = e
			if e.VistoLote > maxLote {
				maxLote = e.VistoLote
			}
			if e.UltimoLote > maxLote {
				maxLote = e.UltimoLote
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		lote := maxLote + 1
		agora := s.agora()

		for _, c := range checks {
			nome := strings.TrimSpace(c.Job)
			st := strings.TrimSpace(c.Status)
			if nome == "" || c.JobID <= 0 || st == "" {
				continue
			}
			c.VistoLote = lote
			c.UltimoLote = lote
			if atual, ok := existentes[c.JobID]; ok {
				fundido := MesclarCheckCI(atual, c)
				if _, err := tx.ExecContext(ctx, `
					UPDATE ci_check
					SET produtor = ?, external_id = ?, status = ?, failure_reason = ?, allow_failure = ?,
						web_url = ?, iniciado_em = ?, finalizado_em = ?, ultimo_lote = ?, conflito = ?, conflito_identidade = ?, atualizado_em = ?
					WHERE id = ?`,
					fundido.Produtor, fundido.ExternalID, fundido.Status, fundido.FailureReason, fundido.AllowFailure,
					nullStr(fundido.WebURL), fundido.IniciadoEm, fundido.FinalizadoEm, fundido.UltimoLote, fundido.Conflito, fundido.ConflitoIdentidade, agora,
					atual.ID,
				); err != nil {
					return err
				}
				existentes[c.JobID] = fundido
				continue
			}
			novo := NormalizarNovoCheckCI(c)
			var novoID int64
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO ci_check (
					observacao_id, dono_id, maquina_id, forja, instancia, projeto, mr_iid, sha, pipeline_id,
					job, produtor, external_id, job_id, status, failure_reason, allow_failure, web_url,
					iniciado_em, finalizado_em, visto_lote, ultimo_lote, conflito, conflito_identidade, atualizado_em
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				RETURNING id`,
				obsID, donoID, maquinaID, obs.Forja, obs.Instancia, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID,
				novo.Job, novo.Produtor, novo.ExternalID, novo.JobID, novo.Status, novo.FailureReason, novo.AllowFailure, nullStr(novo.WebURL),
				novo.IniciadoEm, novo.FinalizadoEm, lote, lote, novo.Conflito, novo.ConflitoIdentidade, agora,
			).Scan(&novoID); err != nil {
				return err
			}
			novo.ID = novoID
			existentes[c.JobID] = novo
		}
		return nil
	})
}

// ListarChecksCI devolve o histórico persistido de check-runs conforme o filtro (somente leitura).
func (s *Store) ListarChecksCI(ctx context.Context, f FiltroSinaisCI) ([]CheckCI, error) {
	out := []CheckCI{}
	err := s.ler(ctx, func(tx *tx) error {
		qctx := ctx
		if f.SoDaqui {
			qctx = soProprias(ctx)
		}
		var where []string
		var args []any
		if f.Forja != "" {
			where = append(where, "forja = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Forja)))
		}
		if f.Instancia != "" {
			where = append(where, "instancia = ?")
			args = append(args, normalizarInstancia(f.Instancia))
		}
		if f.Projeto != "" {
			where = append(where, "projeto = ?")
			args = append(args, strings.TrimSpace(f.Projeto))
		}
		if f.MRIID > 0 {
			where = append(where, "mr_iid = ?")
			args = append(args, f.MRIID)
		}
		if f.SHA != "" {
			where = append(where, "sha = ?")
			args = append(args, strings.TrimSpace(f.SHA))
		}
		if f.PipelineID > 0 {
			where = append(where, "pipeline_id = ?")
			args = append(args, f.PipelineID)
		}
		if f.Job != "" {
			where = append(where, "job = ?")
			args = append(args, strings.TrimSpace(f.Job))
		}
		if f.SoDaqui {
			m, err := maquinaLida(ctx, tx)
			if err != nil {
				return err
			}
			where = append(where, "maquina_id = ?")
			args = append(args, m)
		}
		filtroDono, argsDono := condicaoDono(qctx, "dono_id")
		sqlStr := `SELECT id, observacao_id, forja, instancia, projeto, mr_iid, sha, pipeline_id,
			job, produtor, external_id, job_id, status, failure_reason, allow_failure,
			COALESCE(web_url, ''), iniciado_em, finalizado_em, visto_lote, ultimo_lote, conflito, conflito_identidade, atualizado_em
			FROM ci_check WHERE 1=1`
		if len(where) > 0 {
			sqlStr += " AND " + strings.Join(where, " AND ")
		}
		sqlStr += filtroDono + " ORDER BY job_id"
		args = append(args, argsDono...)
		rows, err := tx.QueryContext(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c CheckCI
			if err := rows.Scan(
				&c.ID, &c.ObservacaoID, &c.Forja, &c.Instancia, &c.Projeto, &c.MRIID, &c.SHA, &c.PipelineID,
				&c.Job, &c.Produtor, &c.ExternalID, &c.JobID, &c.Status, &c.FailureReason, &c.AllowFailure,
				&c.WebURL, &c.IniciadoEm, &c.FinalizadoEm, &c.VistoLote, &c.UltimoLote, &c.Conflito, &c.ConflitoIdentidade, &c.AtualizadoEm,
			); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// ConsultarMetricasCI agrega tempo de fila, tempo até a primeira falha obrigatória e tempo até o
// término da pipeline por observação e por (forja, instancia, projeto), recortando diretamente por dono_id (B1).
func (s *Store) ConsultarMetricasCI(ctx context.Context, f FiltroMetricasCI) (RelatorioMetricasCI, error) {
	de, err := parseLimitePeriodo("--de", f.De, false)
	if err != nil {
		return RelatorioMetricasCI{}, err
	}
	ate, err := parseLimitePeriodo("--ate", f.Ate, true)
	if err != nil {
		return RelatorioMetricasCI{}, err
	}
	out := RelatorioMetricasCI{
		PorProjeto:  []MetricaCIProjeto{},
		Observacoes: []ObservacaoCI{},
	}
	sinaisPorObs := map[int64]int{}
	err = s.ler(ctx, func(tx *tx) error {
		var where []string
		var args []any
		if f.Forja != "" {
			where = append(where, "forja = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Forja)))
		}
		if f.Instancia != "" {
			where = append(where, "instancia = ?")
			args = append(args, normalizarInstancia(f.Instancia))
		}
		if f.Projeto != "" {
			where = append(where, "projeto = ?")
			args = append(args, strings.TrimSpace(f.Projeto))
		}
		if f.MRIID > 0 {
			where = append(where, "mr_iid = ?")
			args = append(args, f.MRIID)
		}
		if de != "" {
			where = append(where, "primeira_observacao_em >= ?")
			args = append(args, de)
		}
		if ate != "" {
			where = append(where, "primeira_observacao_em <= ?")
			args = append(args, ate)
		}
		filtroDono, argsDono := condicaoDono(ctx, "dono_id")
		sqlStr := colsObservacaoCI + " WHERE 1=1"
		if len(where) > 0 {
			sqlStr += " AND " + strings.Join(where, " AND ")
		}
		sqlStr += filtroDono + " ORDER BY id"
		args = append(args, argsDono...)
		rows, err := tx.QueryContext(ctx, sqlStr, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			o, err := scanObservacaoCI(rows)
			if err != nil {
				return err
			}
			out.Observacoes = append(out.Observacoes, o)
			ids = append(ids, o.ID)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) > 0 {
			marcas := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
			qArgs := make([]any, len(ids))
			for i, id := range ids {
				qArgs[i] = id
			}
			srows, err := tx.QueryContext(ctx, `SELECT observacao_id, COUNT(*) FROM ci_sinal WHERE observacao_id IN (`+marcas+`) GROUP BY observacao_id`, qArgs...)
			if err != nil {
				return err
			}
			defer srows.Close()
			for srows.Next() {
				var oid int64
				var n int
				if err := srows.Scan(&oid, &n); err != nil {
					return err
				}
				sinaisPorObs[oid] = n
			}
			if err := srows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return RelatorioMetricasCI{}, err
	}

	type acum struct {
		resumo                      ResumoMetricasCI
		somaFila, somaFalha, somaDt int64
	}
	acumular := func(a *acum, o ObservacaoCI, nSinais int) {
		a.resumo.TotalObservacoes++
		a.resumo.TotalSinais += nSinais
		switch o.EstadoAceite {
		case EstadoAceiteAceita:
			a.resumo.Aceitas++
		case EstadoAceiteReprovada:
			a.resumo.Reprovadas++
		case EstadoAceiteSemAnalise:
			a.resumo.SemAnalise++
		case EstadoAceiteInconclusivo:
			a.resumo.Inconclusivas++
		case EstadoAceiteObsoleta:
			a.resumo.Obsoletas++
		default:
			a.resumo.Pendentes++
		}
		if o.FilaS != nil {
			a.resumo.AmostrasFila++
			a.somaFila += *o.FilaS
			if a.resumo.FilaMaxS == nil || *o.FilaS > *a.resumo.FilaMaxS {
				v := *o.FilaS
				a.resumo.FilaMaxS = &v
			}
		}
		if o.PrimeiraFalhaS != nil {
			a.resumo.AmostrasPrimeiraFalha++
			a.somaFalha += *o.PrimeiraFalhaS
			if a.resumo.PrimeiraFalhaMaxS == nil || *o.PrimeiraFalhaS > *a.resumo.PrimeiraFalhaMaxS {
				v := *o.PrimeiraFalhaS
				a.resumo.PrimeiraFalhaMaxS = &v
			}
		}
		if o.DuracaoTotalS != nil {
			a.resumo.AmostrasDuracaoTotal++
			a.somaDt += *o.DuracaoTotalS
			if a.resumo.DuracaoTotalMaxS == nil || *o.DuracaoTotalS > *a.resumo.DuracaoTotalMaxS {
				v := *o.DuracaoTotalS
				a.resumo.DuracaoTotalMaxS = &v
			}
		}
	}
	fechar := func(a *acum) ResumoMetricasCI {
		if a.resumo.AmostrasFila > 0 {
			v := a.somaFila / int64(a.resumo.AmostrasFila)
			a.resumo.FilaMediaS = &v
		}
		if a.resumo.AmostrasPrimeiraFalha > 0 {
			v := a.somaFalha / int64(a.resumo.AmostrasPrimeiraFalha)
			a.resumo.PrimeiraFalhaMediaS = &v
		}
		if a.resumo.AmostrasDuracaoTotal > 0 {
			v := a.somaDt / int64(a.resumo.AmostrasDuracaoTotal)
			a.resumo.DuracaoTotalMediaS = &v
		}
		return a.resumo
	}

	var geral acum
	type chaveProj struct{ forja, instancia, projeto string }
	porProj := map[chaveProj]*acum{}
	for _, o := range out.Observacoes {
		ns := sinaisPorObs[o.ID]
		acumular(&geral, o, ns)
		k := chaveProj{o.Forja, o.Instancia, o.Projeto}
		p, ok := porProj[k]
		if !ok {
			p = &acum{}
			porProj[k] = p
		}
		acumular(p, o, ns)
	}
	out.Resumo = fechar(&geral)
	chaves := make([]chaveProj, 0, len(porProj))
	for k := range porProj {
		chaves = append(chaves, k)
	}
	sort.Slice(chaves, func(i, j int) bool {
		if chaves[i].forja != chaves[j].forja {
			return chaves[i].forja < chaves[j].forja
		}
		if chaves[i].instancia != chaves[j].instancia {
			return chaves[i].instancia < chaves[j].instancia
		}
		return chaves[i].projeto < chaves[j].projeto
	})
	for _, k := range chaves {
		out.PorProjeto = append(out.PorProjeto, MetricaCIProjeto{
			Forja:     k.forja,
			Instancia: k.instancia,
			Projeto:   k.projeto,
			Resumo:    fechar(porProj[k]),
		})
	}
	return out, nil
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}
