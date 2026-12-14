package enriquecer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// AlvoCI identifica a MR/PR observada na forja (incluindo a instância normalizada).
type AlvoCI struct {
	Forja   string // gitlab ou github
	Host    string // instância normalizada (ex.: gitlab.example, github.com)
	Projeto string
	MRIID   int
	MRURL   string
}

// AlvoCIDeURL deriva AlvoCI a partir da URL da MR/PR.
func AlvoCIDeURL(rawURL string) (AlvoCI, error) {
	fj, err := forjaDe(rawURL)
	if err != nil {
		return AlvoCI{}, err
	}
	m, err := refs.ParseMR(rawURL)
	if err != nil {
		return AlvoCI{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: err.Error()}
	}
	f := central.ForjaGitLab
	if fj.ferramenta == "gh" {
		f = central.ForjaGitHub
	}
	return AlvoCI{
		Forja:   f,
		Host:    strings.ToLower(strings.TrimSpace(fj.host)),
		Projeto: m.ProjetoPath,
		MRIID:   m.IID,
		MRURL:   m.URL,
	}, nil
}

// PipelineCI é o resumo da head_pipeline da MR.
type PipelineCI struct {
	ID         int64
	SHA        string
	Status     string
	Source     string
	WebURL     string
	CreatedAt  *string
	StartedAt  *string
	FinishedAt *string
}

// MRCI é a leitura de uma MR/PR para observação de CI.
type MRCI struct {
	Forja        string
	Instancia    string
	Projeto      string
	ProjectID    string
	MRIID        int
	MRURL        string
	SHA          string
	HeadPipeline *PipelineCI
}

// JobCI representa um job (ou check-run no GitHub) de uma pipeline.
type JobCI struct {
	ID            int64
	Name          string
	Status        string
	AllowFailure  bool
	FailureReason string
	Retried       bool
	WebURL        string
	CreatedAt     *string
	StartedAt     *string
	FinishedAt    *string
}

// ErroHTTPCI preserva o código HTTP e o contexto da falha de leitura da forja (inclusive na
// segunda consulta de jobs para confirmação de tentativa ativa).
type ErroHTTPCI struct {
	Contexto   string
	StatusHTTP int
	Codigo     string
	Mensagem   string
	Permanente bool
}

func (e *ErroHTTPCI) Error() string {
	if e.StatusHTTP > 0 {
		return fmt.Sprintf("%s: HTTP %d (%s): %s", e.Contexto, e.StatusHTTP, e.Codigo, e.Mensagem)
	}
	return fmt.Sprintf("%s (%s): %s", e.Contexto, e.Codigo, e.Mensagem)
}

// LeitorCI abstrai as consultas somente leitura de CI numa forja (produção via Ferramentas ou
// HTTP fake via LeitorCIHTTP em testes).
type LeitorCI interface {
	LerMR(ctx context.Context, alvo AlvoCI) (MRCI, error)
	LerJobs(ctx context.Context, alvo AlvoCI, pipelineID int64, sha string) ([]JobCI, error)
	LerTrace(ctx context.Context, alvo AlvoCI, jobID int64) (string, error)
}

// FalhaTransitoriaCI diz se failure_reason é falha transitória de infraestrutura/runner e não deve
// gerar sinal antecipado de bloqueio definitivo.
func FalhaTransitoriaCI(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "runner_system_failure",
		"api_failure",
		"stuck_or_timeout_failure",
		"scheduler_failure",
		"data_integrity_failure",
		"job_execution_timeout",
		"runner_unsupported",
		"unmet_prerequisites",
		"stale_schedule",
		"archived_failure",
		"unknown_failure",
		"timed_out",
		"startup_failure",
		"stale":
		return true
	}
	return false
}

// JobStatusAtivoCI diz se o status indica execução ainda em andamento.
func JobStatusAtivoCI(status string) bool {
	switch status {
	case "running", "pending", "created", "waiting_for_resource", "preparing", "scheduled", "queued", "in_progress":
		return true
	}
	return false
}

// JobStatusTerminalValidoAceite diz se o status de um job obrigatório é aceitável numa pipeline success.
func JobStatusTerminalValidoAceite(status string) bool {
	switch status {
	case "success", "skipped", "manual", "neutral":
		return true
	}
	return false
}

var (
	reHTTPStatus     = regexp.MustCompile(`(?i)\bHTTP\s+([1-5][0-9]{2})\b|\b([45][0-9]{2})\s+(Unauthorized|Forbidden|Not\s+Found|Internal\s+Server\s+Error|Bad\s+Gateway|Service\s+Unavailable)\b`)
	reANSI           = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)
	reComandoEco     = regexp.MustCompile(`^(\$\s|\+\s)`)
	reAnaliseNegGlob = regexp.MustCompile(`(?i)(\[quality\]\s*falhou:|quality\s+gate\s+failed|\b0\s+target(\(s\)|s)?\s+analisad|\ban[aá]lise\b[^\n]*\b(ignorada|desabilitada|desativada|pulada|skip(ped)?)\b|\b(ignorando|pulando|desabilitando|desativando)\b[^\n]*\ban[aá]lise\b|\banalysis\b[^\n]*\b(skipped|ignored|disabled)\b|\b(skipping|ignoring)\b[^\n]*\b(analysis|sonar|quality|check-quality)\b|\bsonar(qube|scanner)?\b[^\n]*\b(desativad[oa]|desabilitad[oa]|ignorad[oa]|skipped|disabled)\b|\bquality\s+gate\b[^\n]*\b(skipped|disabled|desativad[oa]|desabilitad[oa]|failed|error)\b|\bcheck-quality\b[^\n]*\b(ignorad[oa]|desabilitad[oa]|desativad[oa]|skipped|disabled|failed)\b|\bsem\s+an[aá]lise\b)`)
	reLinhaNeg       = regexp.MustCompile(`(?i)(desativad[oa]|desabilitad[oa]|disabled|ignorad[oa]|puland[oa]|not\s+configured|n[aã]o\s+configurad[oa]|no\s+tests|nenhum\s+teste|\b0\s+tests?\s+run\b|tests\s+run:\s*0\b|\bskipped\b|\bfailed\b)`)
	reTargetsAnuncio = regexp.MustCompile(`Targets para quality check:\s*\[([^\]]*)\]`)
	reQualityOK      = regexp.MustCompile(`\[Quality\]\s+OK:\s*(\S+)`)
	reMavenTestsRun  = regexp.MustCompile(`(?i)\btests\s+run:\s*([0-9]+)`)
	reMavenFailures  = regexp.MustCompile(`(?i)\bfailures:\s*([0-9]+)`)
	reMavenErrors    = regexp.MustCompile(`(?i)\berrors:\s*([0-9]+)`)
	reMavenSkipped   = regexp.MustCompile(`(?i)\bskipped:\s*([0-9]+)`)
	reEvidenciaTerm  = regexp.MustCompile(`(?i)(analysis\s+successful|info:\s*analysis\s+total\s+time:|quality\s+gate(\s+status)?\s*[:=]\s*(ok|passed|aprovad[oa])\b|test\s+suites:\s*[1-9][0-9]*\s+passed|\b[1-9][0-9]*\s+passed\b)`)
	reEvidenciaGo    = regexp.MustCompile(`^(---\s*PASS:\s+\S+|ok\s+\S+\s+([0-9]+\.[0-9]+s|\(cached\)))`)
	reRunnerLine     = regexp.MustCompile(`(?i)^(running\s+with\s+gitlab-runner|preparing\s+the\s+.*executor|preparing\s+environment|getting\s+source\s+from\s+git|executing\s+"step_script"|restoring\s+cache|saving\s+cache|uploading\s+artifacts|cleaning\s+up\s+project\s+directory|job\s+succeeded|section_start:|section_end:|using\s+docker\s+executor|pulling\s+docker\s+image|authenticated\s+with\s+image\s+registry|skipping\s+git\s+submodules|checking\s+out\s+[0-9a-f]+|fetching\s+changes)`)
	reLinkNext       = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)
)

// mavenTestsRunPositivo verifica um resumo Maven `Tests run: R, Failures: F, Errors: E, Skipped: S`
// exigindo ao menos 1 teste efetivamente executado (R > 0, F == 0, E == 0 e R > S) (B2).
func mavenTestsRunPositivo(linha string) bool {
	mRun := reMavenTestsRun.FindStringSubmatch(linha)
	if len(mRun) != 2 {
		return false
	}
	run, err := strconv.Atoi(mRun[1])
	if err != nil || run <= 0 {
		return false
	}
	if mFail := reMavenFailures.FindStringSubmatch(linha); len(mFail) == 2 {
		if f, err := strconv.Atoi(mFail[1]); err != nil || f > 0 {
			return false
		}
	}
	if mErr := reMavenErrors.FindStringSubmatch(linha); len(mErr) == 2 {
		if e, err := strconv.Atoi(mErr[1]); err != nil || e > 0 {
			return false
		}
	}
	if mSkip := reMavenSkipped.FindStringSubmatch(linha); len(mSkip) == 2 {
		s, err := strconv.Atoi(mSkip[1])
		if err != nil || s >= run {
			return false
		}
	}
	return true
}

func extrairStatusHTTP(texto string) int {
	m := reHTTPStatus.FindStringSubmatch(texto)
	if len(m) == 0 {
		return 0
	}
	for _, g := range m[1:3] {
		if g != "" {
			if n, err := strconv.Atoi(g); err == nil {
				return n
			}
		}
	}
	return 0
}

func erroDeStatusHTTP(contexto string, status int, detalhe string) *ErroHTTPCI {
	codigo := ErrFalhaComando
	permanente := false
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		codigo = ErrAutenticacao
		permanente = true
	case http.StatusNotFound:
		codigo = ErrNaoEncontrado
		permanente = true
	}
	return &ErroHTTPCI{
		Contexto:   contexto,
		StatusHTTP: status,
		Codigo:     codigo,
		Mensagem:   resumir([]byte(detalhe)),
		Permanente: permanente,
	}
}

func erroDeFalhaFerramenta(contexto string, err error) *ErroHTTPCI {
	f := comoFalha(classificarForja(err))
	bruto := string(f.Erro) + "\n" + string(f.Saida) + "\n" + f.Mensagem
	status := extrairStatusHTTP(bruto)
	if status > 0 {
		return erroDeStatusHTTP(contexto, status, f.Mensagem)
	}
	perm := f.Codigo == ErrAutenticacao || f.Codigo == ErrNaoEncontrado
	return &ErroHTTPCI{
		Contexto:   contexto,
		Codigo:     f.Codigo,
		Mensagem:   f.Mensagem,
		Permanente: perm,
	}
}

// AnalisarTraceCheckQuality valida o trace do job check-quality exigindo, além do rodapé do runner
// ("Job succeeded"), evidência positiva específica de análise nos templates suportados.
// Descarta comandos ecoados (inclusive com ANSI), logs explícitos de análise ignorada/desabilitada,
// contagem zero de targets/testes e mero nome/versão de ferramenta (B2).
func AnalisarTraceCheckQuality(trace string) (estado string, evidencia string, err error) {
	if strings.TrimSpace(trace) == "" {
		return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
			Contexto: "trace de check-quality",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "trace de check-quality vazio",
		}
	}
	trim := strings.TrimSpace(trace)
	if strings.HasPrefix(trim, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(trim), &obj) == nil {
			_, temMsg := obj["message"]
			_, temErr := obj["error"]
			if temMsg || temErr {
				return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
					Contexto:   "trace de check-quality",
					StatusHTTP: extrairStatusHTTP(trim),
					Codigo:     ErrRespostaInvalida,
					Mensagem:   "erro JSON ao ler trace: " + resumir([]byte(trim)),
				}
			}
		}
	}
	if strings.Contains(trace, "Nenhuma mudança detectada") {
		return central.EstadoAceiteSemAnalise, "Nenhuma mudança detectada", nil
	}
	if !strings.Contains(trace, "Job succeeded") {
		return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
			Contexto: "trace de check-quality",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "trace de check-quality incompleto (sem conclusão Job succeeded)",
		}
	}

	var linhasUteis []string
	for _, linha := range strings.Split(trace, "\n") {
		l := strings.TrimSpace(reANSI.ReplaceAllString(strings.TrimRight(linha, "\r"), ""))
		if l == "" || reRunnerLine.MatchString(l) || reComandoEco.MatchString(l) {
			continue
		}
		// Evidência explícita de análise ignorada/desabilitada ou 0 targets invalida o trace inteiro.
		if reAnaliseNegGlob.MatchString(l) {
			return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
				Contexto: "trace de check-quality",
				Codigo:   ErrRespostaInvalida,
				Mensagem: "trace indica análise ignorada, desabilitada ou sem targets: " + resumir([]byte(l)),
			}
		}
		linhasUteis = append(linhasUteis, l)
	}

	// Template 1 — Daggerverse orchestrator:
	// Anúncio `🎯 Targets para quality check: [t1 t2 ...]` exige cobertura de TODOS os alvos
	// anunciados com linha terminal `✅ [Quality] OK: <alvo>`. Anúncio ou `Verificando:` sozinho nunca vale.
	var anunciados []string
	teveAnuncio := false
	concluidos := map[string]bool{}
	primeiraOK := ""
	for _, l := range linhasUteis {
		if m := reTargetsAnuncio.FindStringSubmatch(l); len(m) == 2 {
			teveAnuncio = true
			anunciados = append(anunciados, strings.Fields(strings.TrimSpace(m[1]))...)
		}
		if m := reQualityOK.FindStringSubmatch(l); len(m) == 2 {
			concluidos[m[1]] = true
			if primeiraOK == "" {
				primeiraOK = l
			}
		}
	}
	if teveAnuncio {
		if len(anunciados) == 0 {
			return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
				Contexto: "trace de check-quality",
				Codigo:   ErrRespostaInvalida,
				Mensagem: "trace anunciou lista vazia de targets para quality check",
			}
		}
		for _, alvo := range anunciados {
			if !concluidos[alvo] {
				return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
					Contexto: "trace de check-quality",
					Codigo:   ErrRespostaInvalida,
					Mensagem: fmt.Sprintf("trace sem conclusão terminal [Quality] OK para o target anunciado %q", alvo),
				}
			}
		}
		return central.EstadoAceiteAceita, resumir([]byte(primeiraOK)), nil
	}
	if primeiraOK != "" {
		return central.EstadoAceiteAceita, resumir([]byte(primeiraOK)), nil
	}

	// Templates 2, 3 e 4 — Conclusão terminal positiva de SonarQube, Maven Surefire/Failsafe, Go, Jest/Vitest/Pytest.
	for _, l := range linhasUteis {
		if mavenTestsRunPositivo(l) {
			return central.EstadoAceiteAceita, resumir([]byte(l)), nil
		}
		if reLinhaNeg.MatchString(l) {
			continue
		}
		if reEvidenciaTerm.MatchString(l) || reEvidenciaGo.MatchString(l) {
			return central.EstadoAceiteAceita, resumir([]byte(l)), nil
		}
	}
	return central.EstadoAceiteInconclusivo, "", &ErroHTTPCI{
		Contexto: "trace de check-quality",
		Codigo:   ErrRespostaInvalida,
		Mensagem: "trace de check-quality sem evidência terminal de análise além do rodapé do runner",
	}
}

// limparControleJSON remove caracteres de controle ASCII (exceto espaço/tab/LF/CR) que costumam
// aparecer em descrições de MR do GitLab e quebram parsers estritos.
func limparControleJSON(b []byte) []byte {
	return bytes.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			return -1
		}
		return r
	}, b)
}

func parseMRGitLabJSON(alvo AlvoCI, raw []byte) (MRCI, error) {
	limpo := limparControleJSON(raw)
	var r struct {
		IID        int    `json:"iid"`
		ProjectID  any    `json:"project_id"`
		SHA        string `json:"sha"`
		WebURL     string `json:"web_url"`
		References struct {
			Full string `json:"full"`
		} `json:"references"`
		HeadPipeline *struct {
			ID         int64   `json:"id"`
			SHA        string  `json:"sha"`
			Status     string  `json:"status"`
			Source     string  `json:"source"`
			WebURL     string  `json:"web_url"`
			CreatedAt  *string `json:"created_at"`
			StartedAt  *string `json:"started_at"`
			FinishedAt *string `json:"finished_at"`
		} `json:"head_pipeline"`
	}
	if err := json.Unmarshal(limpo, &r); err != nil || strings.TrimSpace(r.SHA) == "" {
		return MRCI{}, &ErroHTTPCI{
			Contexto: "leitura da MR",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta da MR inválida ou sem sha: " + resumir(raw),
		}
	}
	proj := alvo.Projeto
	if proj == "" && strings.Contains(r.References.Full, "!") {
		proj = strings.SplitN(r.References.Full, "!", 2)[0]
	}
	pidStr := ""
	if r.ProjectID != nil {
		pidStr = strings.TrimSpace(fmt.Sprintf("%v", r.ProjectID))
	}
	mr := MRCI{
		Forja:     central.ForjaGitLab,
		Instancia: alvo.Host,
		Projeto:   proj,
		ProjectID: pidStr,
		MRIID:     alvo.MRIID,
		MRURL:     valorOu(r.WebURL, alvo.MRURL),
		SHA:       strings.TrimSpace(r.SHA),
	}
	if r.HeadPipeline != nil && r.HeadPipeline.ID > 0 {
		mr.HeadPipeline = &PipelineCI{
			ID:         r.HeadPipeline.ID,
			SHA:        strings.TrimSpace(r.HeadPipeline.SHA),
			Status:     strings.TrimSpace(r.HeadPipeline.Status),
			Source:     strings.TrimSpace(r.HeadPipeline.Source),
			WebURL:     strings.TrimSpace(r.HeadPipeline.WebURL),
			CreatedAt:  r.HeadPipeline.CreatedAt,
			StartedAt:  r.HeadPipeline.StartedAt,
			FinishedAt: r.HeadPipeline.FinishedAt,
		}
	}
	return mr, nil
}

// parseJobsGitLabPaginado decodifica um ou mais arrays JSON concatenados (saída de glab --paginate
// ou páginas HTTP individuais) e valida que todo item possui id > 0, name, status e allow_failure
// presentes (S1: impede payload parcial de mascarar obrigatoriedade).
func parseJobsGitLabPaginado(raw []byte) ([]JobCI, error) {
	limpo := bytes.TrimSpace(limparControleJSON(raw))
	if len(limpo) == 0 {
		return []JobCI{}, nil
	}
	type rawJob struct {
		ID            *int64  `json:"id"`
		Name          *string `json:"name"`
		Status        *string `json:"status"`
		AllowFailure  *bool   `json:"allow_failure"`
		FailureReason *string `json:"failure_reason"`
		Retried       bool    `json:"retried"`
		WebURL        string  `json:"web_url"`
		CreatedAt     *string `json:"created_at"`
		StartedAt     *string `json:"started_at"`
		FinishedAt    *string `json:"finished_at"`
	}
	dec := json.NewDecoder(bytes.NewReader(limpo))
	var out []JobCI
	vistosID := map[int64]bool{}
	paginas := 0
	for {
		var pagina []rawJob
		err := dec.Decode(&pagina)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, &ErroHTTPCI{
				Contexto:   "leitura de jobs da pipeline",
				StatusHTTP: extrairStatusHTTP(string(limpo)),
				Codigo:     ErrRespostaInvalida,
				Mensagem:   "resposta de jobs inválida ou parcial: " + resumir(limpo),
			}
		}
		paginas++
		for _, j := range pagina {
			if j.ID == nil || *j.ID <= 0 || j.Name == nil || strings.TrimSpace(*j.Name) == "" ||
				j.Status == nil || strings.TrimSpace(*j.Status) == "" || j.AllowFailure == nil {
				return nil, &ErroHTTPCI{
					Contexto: "leitura de jobs da pipeline",
					Codigo:   ErrRespostaInvalida,
					Mensagem: "job incompleto na resposta (falta id, name, status ou allow_failure)",
				}
			}
			if vistosID[*j.ID] {
				return nil, &ErroHTTPCI{
					Contexto: "leitura de jobs da pipeline",
					Codigo:   ErrRespostaInvalida,
					Mensagem: fmt.Sprintf("sobreposição/duplicação do job #%d entre páginas", *j.ID),
				}
			}
			vistosID[*j.ID] = true
			reason := ""
			if j.FailureReason != nil {
				reason = strings.TrimSpace(*j.FailureReason)
			}
			out = append(out, JobCI{
				ID:            *j.ID,
				Name:          strings.TrimSpace(*j.Name),
				Status:        strings.TrimSpace(*j.Status),
				AllowFailure:  *j.AllowFailure,
				FailureReason: reason,
				Retried:       j.Retried,
				WebURL:        strings.TrimSpace(j.WebURL),
				CreatedAt:     j.CreatedAt,
				StartedAt:     j.StartedAt,
				FinishedAt:    j.FinishedAt,
			})
		}
	}
	if paginas == 0 {
		return nil, &ErroHTTPCI{
			Contexto: "leitura de jobs da pipeline",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta de jobs vazia ou não é array JSON",
		}
	}
	return out, nil
}

func parsePRGitHubJSON(alvo AlvoCI, raw []byte) (MRCI, error) {
	var r struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || strings.TrimSpace(r.Head.SHA) == "" {
		return MRCI{}, &ErroHTTPCI{
			Contexto: "leitura do PR",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta do PR inválida ou sem head.sha: " + resumir(raw),
		}
	}
	return MRCI{
		Forja:     central.ForjaGitHub,
		Instancia: valorOu(alvo.Host, "github.com"),
		Projeto:   alvo.Projeto,
		MRIID:     alvo.MRIID,
		MRURL:     valorOu(r.HTMLURL, alvo.MRURL),
		SHA:       strings.TrimSpace(r.Head.SHA),
		HeadPipeline: &PipelineCI{
			ID:     int64(alvo.MRIID),
			SHA:    strings.TrimSpace(r.Head.SHA),
			Status: "running",
			Source: "pull_request",
			WebURL: valorOu(r.HTMLURL, alvo.MRURL) + "/checks",
		},
	}, nil
}

type rawCheckRunsGitHub struct {
	TotalCount *int `json:"total_count"`
	CheckRuns  []struct {
		ID          *int64  `json:"id"`
		Name        *string `json:"name"`
		Status      *string `json:"status"`
		Conclusion  *string `json:"conclusion"`
		HTMLURL     string  `json:"html_url"`
		StartedAt   *string `json:"started_at"`
		CompletedAt *string `json:"completed_at"`
	} `json:"check_runs"`
}

func converterCheckRunsGitHub(r rawCheckRunsGitHub) ([]JobCI, *int, error) {
	if r.CheckRuns == nil {
		return nil, nil, &ErroHTTPCI{
			Contexto: "leitura de check-runs",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta de check-runs sem campo check_runs",
		}
	}
	out := make([]JobCI, 0, len(r.CheckRuns))
	for _, c := range r.CheckRuns {
		if c.ID == nil || *c.ID <= 0 || c.Name == nil || strings.TrimSpace(*c.Name) == "" || c.Status == nil || strings.TrimSpace(*c.Status) == "" {
			return nil, nil, &ErroHTTPCI{
				Contexto: "leitura de check-runs",
				Codigo:   ErrRespostaInvalida,
				Mensagem: "check-run incompleto (falta id, name ou status)",
			}
		}
		st := strings.ToLower(strings.TrimSpace(*c.Status))
		reason := ""
		if c.Conclusion != nil && *c.Conclusion != "" {
			conc := strings.ToLower(strings.TrimSpace(*c.Conclusion))
			switch conc {
			case "success", "neutral", "skipped":
				st = conc
			case "failure", "action_required":
				st = "failed"
				reason = conc
			case "timed_out", "startup_failure", "stale":
				st = "failed"
				reason = conc
			case "cancelled":
				st = "canceled"
				reason = conc
			default:
				st = conc
			}
		}
		out = append(out, JobCI{
			ID:            *c.ID,
			Name:          strings.TrimSpace(*c.Name),
			Status:        st,
			FailureReason: reason,
			WebURL:        c.HTMLURL,
			StartedAt:     c.StartedAt,
			FinishedAt:    c.CompletedAt,
		})
	}
	return out, r.TotalCount, nil
}

// parseCheckRunsGitHubPaginado decodifica um ou mais objetos JSON concatenados (saída de
// `gh api --paginate`) e valida conjunto único coerente de IDs distintos contra total_count (B3/B4).
func parseCheckRunsGitHubPaginado(raw []byte) ([]JobCI, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	var todos []JobCI
	vistosID := map[int64]bool{}
	var maxTotal *int
	paginas := 0
	for {
		var r rawCheckRunsGitHub
		err := dec.Decode(&r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, &ErroHTTPCI{
				Contexto: "leitura de check-runs",
				Codigo:   ErrRespostaInvalida,
				Mensagem: "resposta de check-runs inválida: " + resumir(raw),
			}
		}
		paginas++
		lote, tc, err := converterCheckRunsGitHub(r)
		if err != nil {
			return nil, err
		}
		for _, j := range lote {
			if vistosID[j.ID] {
				return nil, &ErroHTTPCI{
					Contexto: "leitura de check-runs",
					Codigo:   ErrRespostaInvalida,
					Mensagem: fmt.Sprintf("sobreposição/duplicação do check-run #%d entre páginas", j.ID),
				}
			}
			vistosID[j.ID] = true
			todos = append(todos, j)
		}
		if tc != nil && (maxTotal == nil || *tc > *maxTotal) {
			v := *tc
			maxTotal = &v
		}
	}
	if paginas == 0 {
		return nil, &ErroHTTPCI{
			Contexto: "leitura de check-runs",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta de check-runs vazia",
		}
	}
	if maxTotal != nil && len(vistosID) < *maxTotal {
		return nil, &ErroHTTPCI{
			Contexto: "leitura de check-runs",
			Codigo:   ErrRespostaInvalida,
			Mensagem: fmt.Sprintf("listagem de check-runs incompleta: recebidos %d IDs distintos de %d", len(vistosID), *maxTotal),
		}
	}
	return todos, nil
}

func parseCheckRunsGitHubPagina(raw []byte) ([]JobCI, *int, error) {
	var r rawCheckRunsGitHub
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, nil, &ErroHTTPCI{
			Contexto: "leitura de check-runs",
			Codigo:   ErrRespostaInvalida,
			Mensagem: "resposta de check-runs inválida: " + resumir(raw),
		}
	}
	return converterCheckRunsGitHub(r)
}

func extrairLinkNext(hdr http.Header) string {
	for _, h := range hdr.Values("Link") {
		if m := reLinkNext.FindStringSubmatch(h); len(m) == 2 {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

// LeitorCIFerramentas consulta GitLab e GitHub somente leitura usando Ferramentas (glab/gh).
type LeitorCIFerramentas struct {
	F Ferramentas
}

func (l LeitorCIFerramentas) LerMR(ctx context.Context, alvo AlvoCI) (MRCI, error) {
	if alvo.Forja == central.ForjaGitHub {
		args := []string{"api"}
		if alvo.Host != "" && alvo.Host != "github.com" {
			args = append(args, "--hostname", alvo.Host)
		}
		args = append(args, "repos/"+alvo.Projeto+"/pulls/"+strconv.Itoa(alvo.MRIID))
		out, err := l.F.Rodar(ctx, "gh", args...)
		if err != nil {
			return MRCI{}, erroDeFalhaFerramenta("leitura do PR", err)
		}
		return parsePRGitHubJSON(alvo, out)
	}
	caminho := "projects/" + url.QueryEscape(alvo.Projeto) + "/merge_requests/" + strconv.Itoa(alvo.MRIID)
	out, err := l.F.Rodar(ctx, "glab", "api", "--hostname", alvo.Host, caminho)
	if err != nil {
		return MRCI{}, erroDeFalhaFerramenta("leitura da MR", err)
	}
	return parseMRGitLabJSON(alvo, out)
}

func (l LeitorCIFerramentas) LerJobs(ctx context.Context, alvo AlvoCI, pipelineID int64, sha string) ([]JobCI, error) {
	if alvo.Forja == central.ForjaGitHub {
		args := []string{"api", "--paginate"}
		if alvo.Host != "" && alvo.Host != "github.com" {
			args = append(args, "--hostname", alvo.Host)
		}
		args = append(args, fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", alvo.Projeto, sha))
		out, err := l.F.Rodar(ctx, "gh", args...)
		if err != nil {
			return nil, erroDeFalhaFerramenta("leitura de check-runs", err)
		}
		return parseCheckRunsGitHubPaginado(out)
	}
	caminho := fmt.Sprintf("projects/%s/pipelines/%d/jobs?per_page=100&include_retried=true", url.QueryEscape(alvo.Projeto), pipelineID)
	out, err := l.F.Rodar(ctx, "glab", "api", "--hostname", alvo.Host, "--paginate", caminho)
	if err != nil {
		return nil, erroDeFalhaFerramenta(fmt.Sprintf("leitura de jobs da pipeline #%d", pipelineID), err)
	}
	return parseJobsGitLabPaginado(out)
}

func (l LeitorCIFerramentas) LerTrace(ctx context.Context, alvo AlvoCI, jobID int64) (string, error) {
	if alvo.Forja == central.ForjaGitHub {
		return "", nil
	}
	caminho := fmt.Sprintf("projects/%s/jobs/%d/trace", url.QueryEscape(alvo.Projeto), jobID)
	out, err := l.F.Rodar(ctx, "glab", "api", "--hostname", alvo.Host, caminho)
	if err != nil {
		return "", erroDeFalhaFerramenta(fmt.Sprintf("leitura do trace do job #%d", jobID), err)
	}
	return string(out), nil
}

// LeitorCIHTTP consulta diretamente a API HTTP da forja (usado em testes isolados com httptest).
type LeitorCIHTTP struct {
	BaseURL string
	Client  *http.Client
}

func (l *LeitorCIHTTP) client() *http.Client {
	if l.Client != nil {
		return l.Client
	}
	return http.DefaultClient
}

func (l *LeitorCIHTTP) get(ctx context.Context, contexto, fullURL string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, nil, &ErroHTTPCI{Contexto: contexto, Codigo: ErrFalhaComando, Mensagem: err.Error()}
	}
	res, err := l.client().Do(req)
	if err != nil {
		return nil, nil, &ErroHTTPCI{Contexto: contexto, Codigo: ErrFalhaComando, Mensagem: err.Error()}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, nil, &ErroHTTPCI{Contexto: contexto, StatusHTTP: res.StatusCode, Codigo: ErrRespostaInvalida, Mensagem: err.Error()}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, res.Header, erroDeStatusHTTP(contexto, res.StatusCode, string(body))
	}
	return body, res.Header, nil
}

func (l *LeitorCIHTTP) LerMR(ctx context.Context, alvo AlvoCI) (MRCI, error) {
	base := strings.TrimRight(l.BaseURL, "/")
	if alvo.Forja == central.ForjaGitHub {
		u := fmt.Sprintf("%s/repos/%s/pulls/%d", base, alvo.Projeto, alvo.MRIID)
		b, _, err := l.get(ctx, "leitura do PR", u)
		if err != nil {
			return MRCI{}, err
		}
		return parsePRGitHubJSON(alvo, b)
	}
	u := fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d", base, url.PathEscape(alvo.Projeto), alvo.MRIID)
	b, _, err := l.get(ctx, "leitura da MR", u)
	if err != nil {
		return MRCI{}, err
	}
	return parseMRGitLabJSON(alvo, b)
}

func (l *LeitorCIHTTP) LerJobs(ctx context.Context, alvo AlvoCI, pipelineID int64, sha string) ([]JobCI, error) {
	base := strings.TrimRight(l.BaseURL, "/")
	if alvo.Forja == central.ForjaGitHub {
		var todos []JobCI
		vistosID := map[int64]bool{}
		var maxTotal *int
		nextURL := fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=100&page=1", base, alvo.Projeto, sha)
		vistosURL := map[string]bool{}
		for pag := 1; pag <= 100 && nextURL != ""; pag++ {
			if vistosURL[nextURL] {
				break
			}
			vistosURL[nextURL] = true
			b, hdr, err := l.get(ctx, "leitura de check-runs", nextURL)
			if err != nil {
				return nil, err
			}
			lote, tc, err := parseCheckRunsGitHubPagina(b)
			if err != nil {
				return nil, err
			}
			for _, j := range lote {
				if vistosID[j.ID] {
					return nil, &ErroHTTPCI{
						Contexto: "leitura de check-runs",
						Codigo:   ErrRespostaInvalida,
						Mensagem: fmt.Sprintf("sobreposição/duplicação do check-run #%d entre páginas", j.ID),
					}
				}
				vistosID[j.ID] = true
				todos = append(todos, j)
			}
			if tc != nil && (maxTotal == nil || *tc > *maxTotal) {
				v := *tc
				maxTotal = &v
			}
			if lnk := extrairLinkNext(hdr); lnk != "" {
				if strings.HasPrefix(lnk, "/") {
					nextURL = base + lnk
				} else {
					nextURL = lnk
				}
				continue
			}
			if maxTotal != nil && len(vistosID) < *maxTotal && len(lote) > 0 {
				nextURL = fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=100&page=%d", base, alvo.Projeto, sha, pag+1)
				continue
			}
			nextURL = ""
		}
		if maxTotal != nil && len(vistosID) < *maxTotal {
			return nil, &ErroHTTPCI{
				Contexto: "leitura de check-runs",
				Codigo:   ErrRespostaInvalida,
				Mensagem: fmt.Sprintf("listagem de check-runs incompleta: recebidos %d IDs distintos de %d", len(vistosID), *maxTotal),
			}
		}
		return todos, nil
	}
	contexto := fmt.Sprintf("leitura de jobs da pipeline #%d", pipelineID)
	var todos []JobCI
	vistosID := map[int64]bool{}
	page := "1"
	for {
		u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines/%d/jobs?per_page=100&include_retried=true&page=%s",
			base, url.PathEscape(alvo.Projeto), pipelineID, page)
		b, hdr, err := l.get(ctx, contexto, u)
		if err != nil {
			return nil, err
		}
		lote, err := parseJobsGitLabPaginado(b)
		if err != nil {
			return nil, err
		}
		for _, j := range lote {
			if vistosID[j.ID] {
				return nil, &ErroHTTPCI{
					Contexto: contexto,
					Codigo:   ErrRespostaInvalida,
					Mensagem: fmt.Sprintf("sobreposição/duplicação do job #%d entre páginas", j.ID),
				}
			}
			vistosID[j.ID] = true
			todos = append(todos, j)
		}
		next := strings.TrimSpace(hdr.Get("X-Next-Page"))
		if next == "" || next == page {
			break
		}
		page = next
	}
	return todos, nil
}

func (l *LeitorCIHTTP) LerTrace(ctx context.Context, alvo AlvoCI, jobID int64) (string, error) {
	if alvo.Forja == central.ForjaGitHub {
		return "", nil
	}
	base := strings.TrimRight(l.BaseURL, "/")
	u := fmt.Sprintf("%s/api/v4/projects/%s/jobs/%d/trace", base, url.PathEscape(alvo.Projeto), jobID)
	b, _, err := l.get(ctx, fmt.Sprintf("leitura do trace do job #%d", jobID), u)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
