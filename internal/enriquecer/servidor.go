package enriquecer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// IntervaloServidorPadrao é a cadência padrão do enriquecimento periódico no orq servidor.
const IntervaloServidorPadrao = 30 * time.Second

const limiteCorpoHTTP = 4 << 20

// ConfigServidor reúne as credenciais opcionais de leitura para o orq servidor enriquecer MRs
// (GitLab/GitHub) e Taiga diretamente via HTTP, sem depender dos binários glab, gh ou taiga.
// Nenhum token vai ao log, a erro ou ao banco.
type ConfigServidor struct {
	GitLabToken   string
	GitLabURL     string // opcional: https://gitlab.basis.com.br (restringe o envio do token a esse host)
	GitHubToken   string
	GitHubAPIURL  string // opcional: padrão https://api.github.com (ou https://<host>/api/v3)
	TaigaURL      string // ex.: https://agile.basis.com.br
	TaigaToken    string
	TaigaAuthTipo string // opcional: padrão "Bearer" (ex.: "Application")
	Intervalo     time.Duration
}

// Ativo diz se ao menos uma fonte remota está configurada para o servidor.
func (c ConfigServidor) Ativo() bool {
	return c.TemGitLab() || c.TemGitHub() || c.TemTaiga()
}

// TemGitLab diz se o servidor está configurado para consultar MRs no GitLab.
func (c ConfigServidor) TemGitLab() bool { return c.GitLabToken != "" }

// TemGitHub diz se o servidor está configurado para consultar PRs no GitHub.
func (c ConfigServidor) TemGitHub() bool { return c.GitHubToken != "" }

// TemTaiga diz se o servidor está configurado para consultar US no Taiga.
func (c ConfigServidor) TemTaiga() bool { return c.TaigaURL != "" && c.TaigaToken != "" }

// DescricaoFontes resume quais fontes opcionais estão ligadas, sem expor tokens.
func (c ConfigServidor) DescricaoFontes() string {
	var partes []string
	var forjas []string
	if c.TemGitLab() {
		forjas = append(forjas, "gitlab")
	}
	if c.TemGitHub() {
		forjas = append(forjas, "github")
	}
	if len(forjas) > 0 {
		partes = append(partes, "mr ("+strings.Join(forjas, ", ")+")")
	}
	if c.TemTaiga() {
		partes = append(partes, "taiga")
	}
	return strings.Join(partes, ", ")
}

// ConfigServidorDoAmbiente lê as variáveis opcionais de enriquecimento do orq servidor. Nenhum
// erro repete valores de token.
func ConfigServidorDoAmbiente(env func(string) string) (ConfigServidor, error) {
	c := ConfigServidor{
		GitLabToken:   strings.TrimSpace(env("ORQ_GITLAB_TOKEN")),
		GitLabURL:     strings.TrimRight(strings.TrimSpace(env("ORQ_GITLAB_URL")), "/"),
		GitHubToken:   strings.TrimSpace(env("ORQ_GITHUB_TOKEN")),
		GitHubAPIURL:  strings.TrimRight(strings.TrimSpace(env("ORQ_GITHUB_API_URL")), "/"),
		TaigaURL:      strings.TrimRight(strings.TrimSpace(env("ORQ_TAIGA_URL")), "/"),
		TaigaToken:    strings.TrimSpace(env("ORQ_TAIGA_TOKEN")),
		TaigaAuthTipo: strings.TrimSpace(env("ORQ_TAIGA_AUTH_TIPO")),
		Intervalo:     IntervaloServidorPadrao,
	}
	if c.TaigaAuthTipo == "" {
		c.TaigaAuthTipo = "Bearer"
	}
	if (c.TaigaURL == "") != (c.TaigaToken == "") {
		return ConfigServidor{}, &output.Error{
			Code:     "uso",
			Cause:    "ORQ_TAIGA_URL e ORQ_TAIGA_TOKEN precisam ser definidos juntos",
			Recovery: "defina ambos para ativar o enriquecimento do Taiga no servidor, ou deixe os dois vazios",
			Exit:     output.ExitUsage,
		}
	}
	for _, par := range []struct{ nome, valor string }{
		{"ORQ_GITLAB_URL", c.GitLabURL},
		{"ORQ_GITHUB_API_URL", c.GitHubAPIURL},
		{"ORQ_TAIGA_URL", c.TaigaURL},
	} {
		if par.valor == "" {
			continue
		}
		if err := validarURLBase(par.nome, par.valor); err != nil {
			return ConfigServidor{}, err
		}
	}
	if raw := strings.TrimSpace(env("ORQ_ENRIQUECER_INTERVALO")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 5*time.Second {
			return ConfigServidor{}, &output.Error{
				Code:     "uso",
				Cause:    "ORQ_ENRIQUECER_INTERVALO precisa ser uma duração de pelo menos 5s",
				Recovery: "use, por exemplo, ORQ_ENRIQUECER_INTERVALO=30s",
				Exit:     output.ExitUsage,
			}
		}
		c.Intervalo = d
	}
	return c, nil
}

func validarURLBase(nome, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return &output.Error{
			Code:     "uso",
			Cause:    nome + " precisa ser uma URL http:// ou https:// válida sem credenciais",
			Recovery: "use, por exemplo, " + nome + "=https://exemplo.com",
			Exit:     output.ExitUsage,
		}
	}
	return nil
}

// Servidor enriquece MR (GitLab/GitHub) e Taiga diretamente no orq servidor via HTTP. O Herdr
// nunca é consultado aqui: ele segue vinculado ao daemon da máquina local.
type Servidor struct {
	St        api.Central
	Config    ConfigServidor
	HTTP      *http.Client
	Now       func() time.Time
	TTL       map[string]time.Duration
	Suspensao time.Duration
	Log       func(format string, args ...any)
}

func (s *Servidor) agora() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Servidor) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (s *Servidor) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Servidor) enriquecedorBase() *Enriquecedor {
	return &Enriquecedor{
		St:        s.St,
		Now:       s.Now,
		TTL:       s.TTL,
		Suspensao: s.Suspensao,
	}
}

// Rodar executa o enriquecimento periódico até ctx ser cancelado.
func (s *Servidor) Rodar(ctx context.Context) {
	if !s.Config.Ativo() {
		return
	}
	intervalo := s.Config.Intervalo
	if intervalo <= 0 {
		intervalo = IntervaloServidorPadrao
	}
	rodar := func() {
		if _, err := s.Ciclo(ctx); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			s.logf("servidor: enriquecer: %s", output.AsError(err).Code)
		}
	}
	rodar()
	t := time.NewTicker(intervalo)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			rodar()
		}
	}
}

// Ciclo executa uma rodada de atualização de MR e Taiga para todas as ondas abertas.
func (s *Servidor) Ciclo(ctx context.Context) (Resultado, error) {
	res := Resultado{Fontes: map[string]*ResultadoFonte{}}
	if !s.Config.Ativo() {
		return res, nil
	}
	snap, err := s.St.Snapshot(ctx, false)
	if err != nil {
		return res, err
	}
	base := s.enriquecedorBase()
	if s.Config.TemGitLab() || s.Config.TemGitHub() {
		r, err := s.atualizarMRs(ctx, base, snap)
		if r.Erros == nil {
			r.Erros = []ErroChave{}
		}
		res.Fontes[central.FonteMR] = &r
		if err != nil {
			return res, err
		}
	}
	if s.Config.TemTaiga() {
		r, err := s.atualizarTaiga(ctx, base, snap)
		if r.Erros == nil {
			r.Erros = []ErroChave{}
		}
		res.Fontes[central.FonteTaiga] = &r
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

func (s *Servidor) atualizarMRs(ctx context.Context, base *Enriquecedor, snap central.Snapshot) (ResultadoFonte, error) {
	var cs []consultaChave
	vistas := map[string]bool{}
	var hostGitLab string
	if s.Config.GitLabURL != "" {
		if u, err := url.Parse(s.Config.GitLabURL); err == nil {
			hostGitLab = strings.ToLower(u.Host)
		}
	}
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			for _, u := range o.US {
				for _, m := range u.MRs {
					if vistas[m.URL] {
						continue
					}
					vistas[m.URL] = true
					fj, err := forjaDe(m.URL)
					if err != nil {
						continue
					}
					switch fj.ferramenta {
					case "glab":
						if !s.Config.TemGitLab() {
							continue
						}
						if hostGitLab != "" && strings.ToLower(fj.host) != hostGitLab {
							continue
						}
					case "gh":
						if !s.Config.TemGitHub() {
							continue
						}
					default:
						continue
					}
					mrURL := m.URL
					forjaLocal := fj
					cs = append(cs, consultaChave{
						chave:      mrURL,
						ferramenta: forjaLocal.ferramenta,
						consultar: func() (any, error) {
							if forjaLocal.ferramenta == "glab" {
								return s.consultarMRGitLab(ctx, forjaLocal)
							}
							return s.consultarMRGitHub(ctx, forjaLocal)
						},
						gravar: func(v any, erro *central.Erro) error {
							vm, _ := v.(central.ValorMR)
							return s.St.GravarMR(ctx, mrURL, vm, erro)
						},
					})
				}
			}
		}
	}
	return base.consultarChaves(ctx, central.FonteMR, cs, false)
}

func (s *Servidor) atualizarTaiga(ctx context.Context, base *Enriquecedor, snap central.Snapshot) (ResultadoFonte, error) {
	var cs []consultaChave
	vistas := map[string]bool{}
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			for _, u := range o.US {
				if vistas[u.Chave] {
					continue
				}
				vistas[u.Chave] = true
				chave, projeto, ref := u.Chave, u.Projeto, u.Ref
				cs = append(cs, consultaChave{
					chave:      chave,
					ferramenta: "taiga",
					consultar:  func() (any, error) { return s.consultarTaiga(ctx, projeto, ref) },
					gravar: func(v any, erro *central.Erro) error {
						if erro != nil {
							return s.St.GravarCache(ctx, central.FonteTaiga, chave, nil, erro)
						}
						return s.St.GravarCache(ctx, central.FonteTaiga, chave, v, nil)
					},
				})
			}
		}
	}
	return base.consultarChaves(ctx, central.FonteTaiga, cs, false)
}

func (s *Servidor) fazerGET(ctx context.Context, origem, destino string, headers map[string]string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, destino, nil)
	if err != nil {
		return nil, 0, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": pedido inválido"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "orq")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, &Falha{Codigo: ErrTempoEsgotado, Mensagem: origem + ": tempo esgotado"}
		}
		return nil, 0, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": falha de rede"}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limiteCorpoHTTP))
	if err != nil {
		return nil, resp.StatusCode, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": erro ao ler resposta"}
	}
	return body, resp.StatusCode, nil
}

func classificarHTTP(origem string, status int) error {
	switch status {
	case http.StatusUnauthorized:
		return &Falha{Codigo: ErrAutenticacao, Mensagem: fmt.Sprintf("%s: HTTP %d", origem, status)}
	case http.StatusNotFound:
		return &Falha{Codigo: ErrNaoEncontrado, Mensagem: fmt.Sprintf("%s: HTTP %d", origem, status)}
	default:
		return &Falha{Codigo: ErrFalhaComando, Mensagem: fmt.Sprintf("%s: HTTP %d", origem, status)}
	}
}

func (s *Servidor) consultarMRGitLab(ctx context.Context, fj forja) (central.ValorMR, error) {
	base := s.Config.GitLabURL
	if base == "" {
		base = "https://" + fj.host
	}
	endpoint := base + "/api/v4/projects/" + url.PathEscape(fj.projeto) + "/merge_requests/" + strconv.Itoa(fj.iid)
	body, status, err := s.fazerGET(ctx, "gitlab", endpoint, map[string]string{
		"PRIVATE-TOKEN": s.Config.GitLabToken,
	})
	if err != nil {
		return central.ValorMR{}, err
	}
	if status != http.StatusOK {
		return central.ValorMR{}, classificarHTTP("gitlab", status)
	}
	var r struct {
		State               string          `json:"state"`
		Draft               bool            `json:"draft"`
		WorkInProgress      bool            `json:"work_in_progress"`
		DetailedMergeStatus string          `json:"detailed_merge_status"`
		MergedAt            *string         `json:"merged_at"`
		WebURL              string          `json:"web_url"`
		HeadPipeline        json.RawMessage `json:"head_pipeline"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.State == "" {
		return central.ValorMR{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "gitlab: resposta não é uma MR"}
	}
	pipe, aprov := SituacaoGitLab(r.HeadPipeline, r.DetailedMergeStatus)
	return central.ValorMR{
		Estado:    NormalizarGitLab(r.State, r.Draft || r.WorkInProgress, r.DetailedMergeStatus, r.MergedAt != nil),
		WebURL:    r.WebURL,
		Pipeline:  pipe,
		Aprovacao: aprov,
	}, nil
}

func (s *Servidor) consultarMRGitHub(ctx context.Context, fj forja) (central.ValorMR, error) {
	base := s.Config.GitHubAPIURL
	if base == "" {
		if fj.host == "github.com" {
			base = "https://api.github.com"
		} else {
			base = "https://" + fj.host + "/api/v3"
		}
	}
	headers := map[string]string{
		"Authorization":        "Bearer " + s.Config.GitHubToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	endpoint := base + "/repos/" + fj.projeto + "/pulls/" + strconv.Itoa(fj.iid)
	body, status, err := s.fazerGET(ctx, "github", endpoint, headers)
	if err != nil {
		return central.ValorMR{}, err
	}
	if status != http.StatusOK {
		return central.ValorMR{}, classificarHTTP("github", status)
	}
	var r struct {
		State          string `json:"state"`
		Draft          bool   `json:"draft"`
		Merged         bool   `json:"merged"`
		MergeableState string `json:"mergeable_state"`
		HTMLURL        string `json:"html_url"`
		Head           struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.State == "" {
		return central.ValorMR{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: resposta não é um PR"}
	}
	estado := NormalizarGitHub(r.State, r.Draft, r.Merged, r.MergeableState)
	vm := central.ValorMR{Estado: estado, WebURL: r.HTMLURL}
	if estado != "mesclada" && estado != "fechada" && r.Head.SHA != "" {
		pipe, aprov, errSit := s.situacaoGitHubHTTP(ctx, base, fj.projeto, fj.iid, r.Head.SHA, headers)
		if errSit != nil {
			vm.SituacaoErro = comoFalha(errSit).cache()
		} else {
			vm.Pipeline, vm.Aprovacao = pipe, aprov
		}
	}
	return vm, nil
}

func (s *Servidor) situacaoGitHubHTTP(ctx context.Context, base, repo string, iid int, sha string, headers map[string]string) (pipeline, aprovacao string, err error) {
	checksURL := base + "/repos/" + repo + "/commits/" + url.PathEscape(sha) + "/check-runs"
	bodyChecks, status, err := s.fazerGET(ctx, "github", checksURL, headers)
	if err != nil {
		return "", "", err
	}
	if status != http.StatusOK {
		return "", "", classificarHTTP("github", status)
	}
	var checksResp struct {
		CheckRuns *[]struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_runs"`
	}
	if err := json.Unmarshal(bodyChecks, &checksResp); err != nil || checksResp.CheckRuns == nil {
		return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: check-runs inválido"}
	}
	pipeline = "sem"
	rank := 0
	for _, c := range *checksResp.CheckRuns {
		v, n := "sucesso", 1
		switch strings.ToUpper(c.Conclusion) {
		case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
			v, n = "falhou", 4
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		default:
			if strings.ToUpper(c.Status) == "IN_PROGRESS" {
				v, n = "rodando", 3
			} else {
				v, n = "pendente", 2
			}
		}
		if n > rank {
			pipeline, rank = v, n
		}
	}

	reviewsURL := base + "/repos/" + repo + "/pulls/" + strconv.Itoa(iid) + "/reviews"
	bodyReviews, status, err := s.fazerGET(ctx, "github", reviewsURL, headers)
	if err != nil {
		return "", "", err
	}
	if status != http.StatusOK {
		return "", "", classificarHTTP("github", status)
	}
	var reviews []struct {
		State string `json:"state"`
		User  struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(bodyReviews, &reviews); err != nil {
		return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: reviews inválido"}
	}
	porUsuario := map[int64]string{}
	for _, rev := range reviews {
		st := strings.ToUpper(rev.State)
		if st == "APPROVED" || st == "CHANGES_REQUESTED" || st == "DISMISSED" {
			porUsuario[rev.User.ID] = st
		}
	}
	temAprov := false
	for _, st := range porUsuario {
		if st == "CHANGES_REQUESTED" {
			return pipeline, "pendente", nil
		}
		if st == "APPROVED" {
			temAprov = true
		}
	}
	if temAprov {
		aprovacao = "aprovada"
	}
	return pipeline, aprovacao, nil
}

func (s *Servidor) consultarTaiga(ctx context.Context, projeto string, ref int) (central.ValorTaiga, error) {
	q := url.Values{}
	q.Set("ref", strconv.Itoa(ref))
	q.Set("project__slug", projeto)
	endpoint := s.Config.TaigaURL + "/api/v1/userstories/by_ref?" + q.Encode()
	body, status, err := s.fazerGET(ctx, "taiga", endpoint, map[string]string{
		"Authorization": s.Config.TaigaAuthTipo + " " + s.Config.TaigaToken,
	})
	if err != nil {
		return central.ValorTaiga{}, err
	}
	if status != http.StatusOK {
		return central.ValorTaiga{}, classificarHTTP("taiga", status)
	}
	var r struct {
		Subject         string `json:"subject"`
		StatusExtraInfo struct {
			Name     string `json:"name"`
			IsClosed bool   `json:"is_closed"`
		} `json:"status_extra_info"`
		Epics []struct {
			Ref     int    `json:"ref"`
			Subject string `json:"subject"`
			Project struct {
				Slug string `json:"slug"`
			} `json:"project"`
		} `json:"epics"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Subject == "" {
		return central.ValorTaiga{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "taiga: resposta não é uma story"}
	}
	usURL := s.Config.TaigaURL + "/project/" + projeto + "/us/" + strconv.Itoa(ref)
	v := central.ValorTaiga{
		Titulo:  r.Subject,
		Status:  r.StatusExtraInfo.Name,
		Fechada: r.StatusExtraInfo.IsClosed,
		URL:     usURL,
	}
	for _, e := range r.Epics {
		slug := e.Project.Slug
		if slug == "" {
			slug = projeto
		}
		v.Epicos = append(v.Epicos, central.EpicoTaiga{
			Ref:    e.Ref,
			Titulo: e.Subject,
			URL:    urlEpico(usURL, slug, e.Ref),
		})
	}
	return v, nil
}
