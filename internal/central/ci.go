package central

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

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

// AssinaturaCI registra um assinante interessado nos sinais e no estado de CI de uma MR.
// Múltiplos assinantes na mesma MR compartilham um único observador e um único fluxo de consultas.
type AssinaturaCI struct {
	ID               int64  `json:"id,omitempty"`
	Forja            string `json:"forja"`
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
	Projeto   string `json:"projeto,omitempty"`
	MRIID     int    `json:"mr_iid,omitempty"`
	MRURL     string `json:"mr_url,omitempty"`
	Assinante string `json:"assinante,omitempty"`
	SoAtivas  bool   `json:"so_ativas,omitempty"`
	SoDaqui   bool   `json:"so_daqui,omitempty"`
}

// ObservacaoCI representa o estado consolidado de um observador único por
// (forja, projeto, mr_iid, sha, pipeline_id), incluindo métricas de fila, primeira falha
// obrigatória e término da pipeline.
type ObservacaoCI struct {
	ID                         int64   `json:"id,omitempty"`
	Forja                      string  `json:"forja"`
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
	Projeto               string  `json:"projeto"`
	ProjectID             string  `json:"project_id,omitempty"`
	MRIID                 int     `json:"mr_iid"`
	MRURL                 string  `json:"mr_url,omitempty"`
	PipelineID            int64   `json:"pipeline_id"`
	PipelineStatus        string  `json:"pipeline_status"`
	PipelineSource        string  `json:"pipeline_source"`
	Job                   string  `json:"job"`
	JobID                 int64   `json:"job_id"`
	Tentativa             int     `json:"tentativa"`
	SHA                   string  `json:"sha"`
	Status                string  `json:"status"`
	FailureReason         *string `json:"failure_reason"`
	AllowFailure          bool    `json:"allow_failure"`
	WebURL                string  `json:"web_url"`
	DetectadoEm           string  `json:"detectado_em"`
}

// AvisoCI é um sinal pendente de entrega para um assinante específico.
type AvisoCI struct {
	Sinal       SinalCI `json:"sinal"`
	Assinante   string  `json:"assinante"`
	Coordenador string  `json:"coordenador,omitempty"`
	PaneID      string  `json:"pane_id,omitempty"`
}

// FiltroSinaisCI restringe ListarSinaisCI.
type FiltroSinaisCI struct {
	Forja      string `json:"forja,omitempty"`
	Projeto    string `json:"projeto,omitempty"`
	MRIID      int    `json:"mr_iid,omitempty"`
	MRURL      string `json:"mr_url,omitempty"`
	SHA        string `json:"sha,omitempty"`
	PipelineID int64  `json:"pipeline_id,omitempty"`
	Job        string `json:"job,omitempty"`
}

// FiltroMetricasCI restringe ConsultarMetricasCI.
type FiltroMetricasCI struct {
	Forja   string `json:"forja,omitempty"`
	Projeto string `json:"projeto,omitempty"`
	MRIID   int    `json:"mr_iid,omitempty"`
	De      string `json:"de,omitempty"`
	Ate     string `json:"ate,omitempty"`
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

// MetricaCIProjeto agrega métricas de CI por forja e projeto.
type MetricaCIProjeto struct {
	Forja   string           `json:"forja"`
	Projeto string           `json:"projeto"`
	Resumo  ResumoMetricasCI `json:"resumo"`
}

// RelatorioMetricasCI é o retorno de ConsultarMetricasCI.
type RelatorioMetricasCI struct {
	Resumo      ResumoMetricasCI   `json:"resumo"`
	PorProjeto  []MetricaCIProjeto `json:"por_projeto"`
	Observacoes []ObservacaoCI     `json:"observacoes"`
}

// ForjaDeURL deduz a forja ("gitlab" ou "github") a partir de uma URL de MR/PR.
func ForjaDeURL(rawURL string) (string, refs.MR, error) {
	m, err := refs.ParseMR(rawURL)
	if err != nil {
		return "", refs.MR{}, err
	}
	u, err := url.Parse(m.URL)
	if err != nil {
		return "", refs.MR{}, err
	}
	if strings.Contains(u.Path, "/-/merge_requests/") {
		return ForjaGitLab, m, nil
	}
	return ForjaGitHub, m, nil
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

func normalizarAlvoCI(forja, projeto string, mrIID int, mrURL string) (string, string, int, string, error) {
	if strings.TrimSpace(mrURL) != "" {
		f, m, err := ForjaDeURL(mrURL)
		if err != nil {
			return "", "", 0, "", uso(err.Error(), "")
		}
		if forja != "" && forja != f {
			return "", "", 0, "", uso(fmt.Sprintf("forja %q não combina com a URL %s (%s)", forja, m.URL, f), "")
		}
		return f, m.ProjetoPath, m.IID, m.URL, nil
	}
	forja = strings.TrimSpace(strings.ToLower(forja))
	projeto = strings.TrimSpace(projeto)
	if err := validarForja(forja); err != nil {
		return "", "", 0, "", err
	}
	if projeto == "" || mrIID <= 0 {
		return "", "", 0, "", uso("informe a URL da MR ou (forja, projeto, mr_iid)", "")
	}
	return forja, projeto, mrIID, fmt.Sprintf("%s:%s#%d", forja, projeto, mrIID), nil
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

// AssinarCI cria ou reativa a assinatura de um assinante na observação consolidada de uma MR.
func (s *Store) AssinarCI(ctx context.Context, coord *Coordenador, a AssinaturaCI) (AssinaturaCI, error) {
	forja, projeto, mrIID, mrURL, err := normalizarAlvoCI(a.Forja, a.Projeto, a.MRIID, a.MRURL)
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
		maquinaID, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		var dono *string
		if u, ok := UsuarioDoContexto(ctx); ok {
			dono = ptr(u.ID)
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

		// Se já existe assinatura deste assinante para outra pessoa, impede sobrescrever.
		var donoExistente *string
		err = tx.QueryRowContext(ctx, `SELECT dono_id FROM ci_assinatura WHERE forja = ? AND projeto = ? AND mr_iid = ? AND assinante = ?`,
			forja, projeto, mrIID, assinante).Scan(&donoExistente)
		if err != nil && !semLinha(err) {
			return err
		}
		if err == nil && donoExistente != nil && !ehDono(ctx, *donoExistente) {
			return somenteComunicacao("a assinatura de CI " + assinante)
		}

		agora := s.agora()
		var id int64
		err = tx.QueryRowContext(ctx, `
			INSERT INTO ci_assinatura (
				forja, projeto, mr_iid, mr_url, assinante, coordenador, pane_id,
				onda_id, us_projeto, us_ref, dono_id, maquina_id, jobs_obrigatorios,
				ativa, criada_em, atualizada_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?)
			ON CONFLICT (forja, projeto, mr_iid, assinante) DO UPDATE SET
				mr_url = excluded.mr_url,
				coordenador = COALESCE(NULLIF(excluded.coordenador, ''), ci_assinatura.coordenador),
				pane_id = COALESCE(NULLIF(excluded.pane_id, ''), ci_assinatura.pane_id),
				onda_id = COALESCE(excluded.onda_id, ci_assinatura.onda_id),
				us_projeto = COALESCE(excluded.us_projeto, ci_assinatura.us_projeto),
				us_ref = COALESCE(excluded.us_ref, ci_assinatura.us_ref),
				dono_id = COALESCE(ci_assinatura.dono_id, excluded.dono_id),
				maquina_id = excluded.maquina_id,
				jobs_obrigatorios = excluded.jobs_obrigatorios,
				ativa = TRUE,
				atualizada_em = excluded.atualizada_em
			RETURNING id`,
			forja, projeto, mrIID, mrURL, assinante, nullStr(coordNome), nullStr(paneID),
			ondaID, usProj, usRef, dono, maquinaID, nullStr(jobsCSV), agora, agora,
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

// CancelarAssinaturaCI desativa a assinatura de CI de um assinante para uma MR.
func (s *Store) CancelarAssinaturaCI(ctx context.Context, coord *Coordenador, forja, projeto string, mrIID int, assinante string) error {
	forja = strings.TrimSpace(strings.ToLower(forja))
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
		var id int64
		var dono *string
		err := tx.QueryRowContext(ctx, `SELECT id, dono_id FROM ci_assinatura WHERE forja = ? AND projeto = ? AND mr_iid = ? AND assinante = ?`,
			forja, projeto, mrIID, assinante).Scan(&id, &dono)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("assinatura de CI %s para %s/%s#%d não encontrada", assinante, forja, projeto, mrIID), "")
		}
		if err != nil {
			return err
		}
		if dono != nil && !ehDono(ctx, *dono) {
			return somenteComunicacao("a assinatura de CI " + assinante)
		}
		_, err = tx.ExecContext(ctx, `UPDATE ci_assinatura SET ativa = FALSE, atualizada_em = ? WHERE id = ?`, s.agora(), id)
		return err
	})
}

const colsAssinaturaCI = `SELECT id, forja, projeto, mr_iid, mr_url, assinante, COALESCE(coordenador, ''), COALESCE(pane_id, ''),
	onda_id, COALESCE(us_projeto, ''), COALESCE(us_ref, 0), maquina_id, COALESCE(jobs_obrigatorios, ''), ativa, criada_em, atualizada_em
	FROM ci_assinatura`

func scanAssinaturaCI(r scanner) (AssinaturaCI, error) {
	var a AssinaturaCI
	err := r.Scan(&a.ID, &a.Forja, &a.Projeto, &a.MRIID, &a.MRURL, &a.Assinante, &a.Coordenador, &a.PaneID,
		&a.OndaID, &a.USProjeto, &a.USRef, &a.MaquinaID, &a.JobsObrigatorios, &a.Ativa, &a.CriadaEm, &a.AtualizadaEm)
	return a, err
}

// ListarAssinaturasCI devolve as assinaturas de CI conforme o filtro e o recorte de papéis.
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
			if m != 0 {
				where = append(where, "(maquina_id = ? OR maquina_id = 0)")
				args = append(args, m)
			}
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
	t0, err0 := time.Parse(time.RFC3339, *inicio)
	t1, err1 := time.Parse(time.RFC3339, *fim)
	if err0 != nil || err1 != nil {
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
	fim := primeiroNaoNulo(o.PipelineFinalizadaEm, o.TerminoEm)
	if o.DuracaoTotalS == nil && fim != nil {
		o.DuracaoTotalS = diffSegundos(baseInicio, fim)
	}
}

const colsObservacaoCI = `SELECT id, forja, projeto, COALESCE(project_id, ''), mr_iid, mr_url, sha, pipeline_id,
	COALESCE(pipeline_source, ''), pipeline_status, COALESCE(pipeline_url, ''), estado_aceite,
	COALESCE(check_quality_status, ''), COALESCE(check_quality_evidencia, ''),
	pipeline_criada_em, pipeline_iniciada_em, pipeline_finalizada_em,
	primeira_observacao_em, primeira_falha_obrigatoria_em, termino_em,
	fila_s, primeira_falha_s, duracao_total_s,
	COALESCE(ultimo_erro_codigo, ''), COALESCE(ultimo_erro_mensagem, ''), ultimo_erro_http, ultimo_erro_em, atualizada_em
	FROM ci_observacao`

func scanObservacaoCI(r scanner) (ObservacaoCI, error) {
	var o ObservacaoCI
	err := r.Scan(&o.ID, &o.Forja, &o.Projeto, &o.ProjectID, &o.MRIID, &o.MRURL, &o.SHA, &o.PipelineID,
		&o.PipelineSource, &o.PipelineStatus, &o.PipelineURL, &o.EstadoAceite,
		&o.CheckQualityStatus, &o.CheckQualityEvidencia,
		&o.PipelineCriadaEm, &o.PipelineIniciadaEm, &o.PipelineFinalizadaEm,
		&o.PrimeiraObservacaoEm, &o.PrimeiraFalhaObrigatoriaEm, &o.TerminoEm,
		&o.FilaS, &o.PrimeiraFalhaS, &o.DuracaoTotalS,
		&o.UltimoErroCodigo, &o.UltimoErroMensagem, &o.UltimoErroHTTP, &o.UltimoErroEm, &o.AtualizadaEm)
	return o, err
}

// RegistrarObservacaoCI persiste ou atualiza o estado de um observador único por
// (forja, projeto, mr_iid, sha, pipeline_id), marcando observações pendentes de SHAs antigos da
// mesma MR como obsoletas e atualizando as métricas de fila, primeira falha obrigatória e término.
func (s *Store) RegistrarObservacaoCI(ctx context.Context, obs ObservacaoCI) (ObservacaoCI, error) {
	forja, projeto, mrIID, mrURL, err := normalizarAlvoCI(obs.Forja, obs.Projeto, obs.MRIID, obs.MRURL)
	if err != nil {
		return ObservacaoCI{}, err
	}
	obs.Forja, obs.Projeto, obs.MRIID, obs.MRURL = forja, projeto, mrIID, mrURL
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

	var out ObservacaoCI
	err = s.escrever(ctx, func(tx *tx) error {
		var err error
		out, err = s.registrarObservacaoCITx(ctx, tx, obs)
		return err
	})
	return out, err
}

func (s *Store) registrarObservacaoCITx(ctx context.Context, tx *tx, obs ObservacaoCI) (ObservacaoCI, error) {
	agora := s.agora()
	// Novo SHA na mesma MR torna obsoletas observações ainda pendentes de SHAs anteriores.
	if _, err := tx.ExecContext(ctx, `
		UPDATE ci_observacao
		SET estado_aceite = ?, atualizada_em = ?
		WHERE forja = ? AND projeto = ? AND mr_iid = ? AND sha <> ? AND estado_aceite = ?`,
		EstadoAceiteObsoleta, agora, obs.Forja, obs.Projeto, obs.MRIID, obs.SHA, EstadoAceitePendente,
	); err != nil {
		return ObservacaoCI{}, err
	}

	// Carrega existente (se houver) para preservar marcos iniciais e calcular métricas sem regredir.
	var existente ObservacaoCI
	temExistente := false
	row := tx.QueryRowContext(ctx, colsObservacaoCI+` WHERE forja = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ?`,
		obs.Forja, obs.Projeto, obs.MRIID, obs.SHA, obs.PipelineID)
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
		if obs.PipelineFinalizadaEm == nil {
			obs.PipelineFinalizadaEm = existente.PipelineFinalizadaEm
		}
		if existente.PrimeiraFalhaObrigatoriaEm != nil {
			obs.PrimeiraFalhaObrigatoriaEm = existente.PrimeiraFalhaObrigatoriaEm
		}
		if existente.TerminoEm != nil && obs.TerminoEm == nil {
			obs.TerminoEm = existente.TerminoEm
		}
		if existente.FilaS != nil && obs.FilaS == nil {
			obs.FilaS = existente.FilaS
		}
		if existente.PrimeiraFalhaS != nil && obs.PrimeiraFalhaS == nil {
			obs.PrimeiraFalhaS = existente.PrimeiraFalhaS
		}
		if existente.DuracaoTotalS != nil && obs.DuracaoTotalS == nil {
			obs.DuracaoTotalS = existente.DuracaoTotalS
		}
		// Se o erro não foi limpo nem atualizado, preserva o último erro quando o estado segue inconclusivo.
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

	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO ci_observacao (
			forja, projeto, project_id, mr_iid, mr_url, sha, pipeline_id,
			pipeline_source, pipeline_status, pipeline_url, estado_aceite,
			check_quality_status, check_quality_evidencia,
			pipeline_criada_em, pipeline_iniciada_em, pipeline_finalizada_em,
			primeira_observacao_em, primeira_falha_obrigatoria_em, termino_em,
			fila_s, primeira_falha_s, duracao_total_s,
			ultimo_erro_codigo, ultimo_erro_mensagem, ultimo_erro_http, ultimo_erro_em, atualizada_em
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (forja, projeto, mr_iid, sha, pipeline_id) DO UPDATE SET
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
		obs.Forja, obs.Projeto, nullStr(obs.ProjectID), obs.MRIID, obs.MRURL, obs.SHA, obs.PipelineID,
		nullStr(obs.PipelineSource), obs.PipelineStatus, nullStr(obs.PipelineURL), obs.EstadoAceite,
		nullStr(obs.CheckQualityStatus), nullStr(limitar(obs.CheckQualityEvidencia, 500)),
		obs.PipelineCriadaEm, obs.PipelineIniciadaEm, obs.PipelineFinalizadaEm,
		obs.PrimeiraObservacaoEm, obs.PrimeiraFalhaObrigatoriaEm, obs.TerminoEm,
		obs.FilaS, obs.PrimeiraFalhaS, obs.DuracaoTotalS,
		nullStr(obs.UltimoErroCodigo), nullStr(limitar(obs.UltimoErroMensagem, 500)), obs.UltimoErroHTTP, obs.UltimoErroEm, agora,
	).Scan(&id)
	if err != nil {
		return ObservacaoCI{}, err
	}
	return scanObservacaoCI(tx.QueryRowContext(ctx, colsObservacaoCI+` WHERE id = ?`, id))
}

const colsSinalCI = `SELECT id, observacao_id, forja, projeto, COALESCE(project_id, ''), mr_iid, mr_url,
	pipeline_id, pipeline_status, pipeline_source, sha, job, job_id, tentativa, status,
	failure_reason, allow_failure, COALESCE(web_url, ''), diagnostico_antecipado, aceite, detectado_em
	FROM ci_sinal`

func scanSinalCI(r scanner) (SinalCI, error) {
	var s SinalCI
	s.Tipo = TipoSinalFalhaObrigatoria
	err := r.Scan(&s.ID, &s.ObservacaoID, &s.Forja, &s.Projeto, &s.ProjectID, &s.MRIID, &s.MRURL,
		&s.PipelineID, &s.PipelineStatus, &s.PipelineSource, &s.SHA, &s.Job, &s.JobID, &s.Tentativa, &s.Status,
		&s.FailureReason, &s.AllowFailure, &s.WebURL, &s.DiagnosticoAntecipado, &s.Aceite, &s.DetectadoEm)
	return s, err
}

// RegistrarSinalCI grava um sinal antecipado de falha obrigatória de forma idempotente por
// (forja, projeto, mr_iid, sha, pipeline_id, job, tentativa). Quando é um sinal novo (criado=true),
// enfileira exatamente uma entrega pendente em ci_aviso_entrega para cada assinante ativo da MR.
// Nunca aprova nem altera o estado de aceite para aceita.
func (s *Store) RegistrarSinalCI(ctx context.Context, sig SinalCI) (SinalCI, bool, error) {
	forja, projeto, mrIID, mrURL, err := normalizarAlvoCI(sig.Forja, sig.Projeto, sig.MRIID, sig.MRURL)
	if err != nil {
		return SinalCI{}, false, err
	}
	sig.Forja, sig.Projeto, sig.MRIID, sig.MRURL = forja, projeto, mrIID, mrURL
	sig.Tipo = TipoSinalFalhaObrigatoria
	sig.DiagnosticoAntecipado = true
	sig.Aceite = false
	sig.AllowFailure = false
	sig.SHA = strings.TrimSpace(sig.SHA)
	sig.Job = strings.TrimSpace(sig.Job)
	sig.PipelineStatus = strings.TrimSpace(sig.PipelineStatus)
	sig.PipelineSource = strings.TrimSpace(sig.PipelineSource)
	sig.Status = strings.TrimSpace(sig.Status)
	if sig.SHA == "" || sig.Job == "" || sig.JobID <= 0 || sig.Tentativa <= 0 || sig.PipelineStatus == "" || sig.PipelineSource == "" || sig.Status == "" {
		return SinalCI{}, false, uso("sinal de CI incompleto: exige sha, job, job_id > 0, tentativa > 0, pipeline_status, pipeline_source e status", "")
	}

	var out SinalCI
	criado := false
	err = s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		if sig.DetectadoEm == "" {
			sig.DetectadoEm = agora
		}
		// Garante a observação correspondente e registra o marco de primeira falha obrigatória.
		obs, err := s.registrarObservacaoCITx(ctx, tx, ObservacaoCI{
			Forja:                      sig.Forja,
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
		var id int64
		err = tx.QueryRowContext(ctx, `
			INSERT INTO ci_sinal (
				observacao_id, forja, projeto, project_id, mr_iid, mr_url,
				pipeline_id, pipeline_status, pipeline_source, sha, job, job_id, tentativa, status,
				failure_reason, allow_failure, web_url, diagnostico_antecipado, aceite, detectado_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, ?, TRUE, FALSE, ?)
			ON CONFLICT (forja, projeto, mr_iid, sha, pipeline_id, job, tentativa) DO NOTHING
			RETURNING id`,
			obs.ID, sig.Forja, sig.Projeto, nullStr(sig.ProjectID), sig.MRIID, sig.MRURL,
			sig.PipelineID, sig.PipelineStatus, sig.PipelineSource, sig.SHA, sig.Job, sig.JobID, sig.Tentativa, sig.Status,
			sig.FailureReason, nullStr(sig.WebURL), sig.DetectadoEm,
		).Scan(&id)
		if err == nil {
			criado = true
		} else if semLinha(err) {
			// Já existe: reconcilia sem repetir alertas.
			out, err = scanSinalCI(tx.QueryRowContext(ctx, colsSinalCI+`
				WHERE forja = ? AND projeto = ? AND mr_iid = ? AND sha = ? AND pipeline_id = ? AND job = ? AND tentativa = ?`,
				sig.Forja, sig.Projeto, sig.MRIID, sig.SHA, sig.PipelineID, sig.Job, sig.Tentativa))
			return err
		} else {
			return err
		}

		// Enfileira entrega única por assinante ativo compatível com o filtro de jobs obrigatórios.
		rows, err := tx.QueryContext(ctx, `
			SELECT assinante, COALESCE(jobs_obrigatorios, '')
			FROM ci_assinatura
			WHERE ativa = TRUE AND forja = ? AND projeto = ? AND mr_iid = ?
			ORDER BY id`,
			sig.Forja, sig.Projeto, sig.MRIID)
		if err != nil {
			return err
		}
		var assinantes []string
		for rows.Next() {
			var ass, jobs string
			if err := rows.Scan(&ass, &jobs); err != nil {
				rows.Close()
				return err
			}
			if jobCoincideFiltroCSV(jobs, sig.Job) {
				assinantes = append(assinantes, ass)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, ass := range assinantes {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO ci_aviso_entrega (sinal_id, assinante) VALUES (?, ?)
				ON CONFLICT (sinal_id, assinante) DO NOTHING`, id, ass); err != nil {
				return err
			}
		}

		out, err = scanSinalCI(tx.QueryRowContext(ctx, colsSinalCI+` WHERE id = ?`, id))
		return err
	})
	return out, criado, err
}

// AvisosCIPendentes lista os avisos antecipados de CI ainda não entregues para assinantes ativos
// (recortados pela máquina que fala e pelo dono quando há usuário no contexto). Sinais de
// observações já marcadas como obsoletas não são entregues.
func (s *Store) AvisosCIPendentes(ctx context.Context) ([]AvisoCI, error) {
	out := []AvisoCI{}
	err := s.ler(ctx, func(tx *tx) error {
		qctx := soProprias(ctx)
		m, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		var where []string
		var args []any
		where = append(where, "e.entregue_em IS NULL", "a.ativa = TRUE", "o.estado_aceite <> ?")
		args = append(args, EstadoAceiteObsoleta)
		if m != 0 {
			where = append(where, "(a.maquina_id = ? OR a.maquina_id = 0)")
			args = append(args, m)
		}
		filtroDono, argsDono := condicaoDono(qctx, "a.dono_id")
		sqlStr := `SELECT s.id, s.observacao_id, s.forja, s.projeto, COALESCE(s.project_id, ''), s.mr_iid, s.mr_url,
			s.pipeline_id, s.pipeline_status, s.pipeline_source, s.sha, s.job, s.job_id, s.tentativa, s.status,
			s.failure_reason, s.allow_failure, COALESCE(s.web_url, ''), s.diagnostico_antecipado, s.aceite, s.detectado_em,
			e.assinante, COALESCE(a.coordenador, ''), COALESCE(a.pane_id, '')
			FROM ci_aviso_entrega e
			JOIN ci_sinal s ON s.id = e.sinal_id
			JOIN ci_observacao o ON o.id = s.observacao_id
			JOIN ci_assinatura a ON a.forja = s.forja AND a.projeto = s.projeto AND a.mr_iid = s.mr_iid AND a.assinante = e.assinante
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
				&av.Sinal.ID, &av.Sinal.ObservacaoID, &av.Sinal.Forja, &av.Sinal.Projeto, &av.Sinal.ProjectID, &av.Sinal.MRIID, &av.Sinal.MRURL,
				&av.Sinal.PipelineID, &av.Sinal.PipelineStatus, &av.Sinal.PipelineSource, &av.Sinal.SHA, &av.Sinal.Job, &av.Sinal.JobID, &av.Sinal.Tentativa, &av.Sinal.Status,
				&av.Sinal.FailureReason, &av.Sinal.AllowFailure, &av.Sinal.WebURL, &av.Sinal.DiagnosticoAntecipado, &av.Sinal.Aceite, &av.Sinal.DetectadoEm,
				&av.Assinante, &av.Coordenador, &av.PaneID,
			); err != nil {
				return err
			}
			out = append(out, av)
		}
		return rows.Err()
	})
	return out, err
}

// MarcarAvisoCIEntregue registra a entrega do aviso antecipado ao assinante (idempotente).
func (s *Store) MarcarAvisoCIEntregue(ctx context.Context, sinalID int64, assinante string) error {
	if sinalID <= 0 || strings.TrimSpace(assinante) == "" {
		return uso("sinal_id e assinante são obrigatórios", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE ci_aviso_entrega
			SET entregue_em = COALESCE(entregue_em, ?), falha_em = NULL, falha_motivo = NULL
			WHERE sinal_id = ? AND assinante = ?`,
			s.agora(), sinalID, strings.TrimSpace(assinante))
		return err
	})
}

// RegistrarFalhaAvisoCI anota uma tentativa de entrega que falhou para diagnóstico.
func (s *Store) RegistrarFalhaAvisoCI(ctx context.Context, sinalID int64, assinante, motivo string) error {
	if sinalID <= 0 || strings.TrimSpace(assinante) == "" {
		return uso("sinal_id e assinante são obrigatórios", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE ci_aviso_entrega
			SET falha_em = ?, falha_motivo = ?
			WHERE sinal_id = ? AND assinante = ? AND entregue_em IS NULL`,
			s.agora(), limitar(motivo, 300), sinalID, strings.TrimSpace(assinante))
		return err
	})
}

// ListarSinaisCI devolve os sinais antecipados de CI conforme o filtro.
func (s *Store) ListarSinaisCI(ctx context.Context, f FiltroSinaisCI) ([]SinalCI, error) {
	out := []SinalCI{}
	err := s.ler(ctx, func(tx *tx) error {
		var where []string
		var args []any
		if f.Forja != "" {
			where = append(where, "forja = ?")
			args = append(args, strings.ToLower(strings.TrimSpace(f.Forja)))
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
		sqlStr := colsSinalCI
		if len(where) > 0 {
			sqlStr += " WHERE " + strings.Join(where, " AND ")
		}
		sqlStr += " ORDER BY id"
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

// ConsultarMetricasCI agrega tempo de fila, tempo até a primeira falha obrigatória e tempo até o
// término da pipeline por observação e por (forja, projeto).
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
		sqlStr := colsObservacaoCI
		if len(where) > 0 {
			sqlStr += " WHERE " + strings.Join(where, " AND ")
		}
		sqlStr += " ORDER BY id"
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
	type chaveProj struct{ forja, projeto string }
	porProj := map[chaveProj]*acum{}
	for _, o := range out.Observacoes {
		ns := sinaisPorObs[o.ID]
		acumular(&geral, o, ns)
		k := chaveProj{o.Forja, o.Projeto}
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
		return chaves[i].projeto < chaves[j].projeto
	})
	for _, k := range chaves {
		out.PorProjeto = append(out.PorProjeto, MetricaCIProjeto{
			Forja:   k.forja,
			Projeto: k.projeto,
			Resumo:  fechar(porProj[k]),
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
