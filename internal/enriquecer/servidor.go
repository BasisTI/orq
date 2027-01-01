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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// IntervaloServidorPadrao é a cadência padrão do enriquecimento periódico no orq servidor.
const IntervaloServidorPadrao = 30 * time.Second

const (
	limiteCorpoHTTP  = 4 << 20
	maxPaginasGitHub = 10
)

// ConfigServidor reúne as credenciais opcionais de leitura para o orq servidor enriquecer MRs
// (GitLab/GitHub) e Taiga diretamente via HTTP, sem depender dos binários glab, gh ou taiga.
// Nenhum token vai ao log, a erro ou ao banco.
type ConfigServidor struct {
	GitLabURL     string // obrigatório quando GitLabToken estiver definido (ex.: https://gitlab.basis.com.br)
	GitLabToken   string
	GitHubToken   string
	GitHubAPIURL  string // opcional: padrão https://api.github.com (só consulta PRs de github.com)
	TaigaURL      string // obrigatório quando TaigaToken estiver definido (ex.: https://agile.basis.com.br)
	TaigaToken    string
	TaigaAuthTipo string // opcional: padrão "Bearer" (ex.: "Application")
	Intervalo     time.Duration
}

// Ativo diz se ao menos uma fonte remota está configurada para o servidor.
func (c ConfigServidor) Ativo() bool {
	return c.TemGitLab() || c.TemGitHub() || c.TemTaiga()
}

// TemGitLab diz se o servidor está configurado para consultar MRs no GitLab.
func (c ConfigServidor) TemGitLab() bool { return c.GitLabURL != "" && c.GitLabToken != "" }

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
	if (c.GitLabURL == "") != (c.GitLabToken == "") {
		return ConfigServidor{}, &output.Error{
			Code:     "uso",
			Cause:    "ORQ_GITLAB_URL e ORQ_GITLAB_TOKEN precisam ser definidos juntos",
			Recovery: "defina ambos para ativar o enriquecimento do GitLab no servidor, ou deixe os dois vazios",
			Exit:     output.ExitUsage,
		}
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
// nunca é consultado aqui: ele segue vinculado ao daemon da máquina local. A suspensão por erro
// de autenticação fica isolada em memória neste processo, sem interferir nem ser afetada pelas
// suspensões de CLIs locais das máquinas.
type Servidor struct {
	St        api.Central
	Config    ConfigServidor
	HTTP      *http.Client
	Now       func() time.Time
	TTL       map[string]time.Duration
	Suspensao time.Duration
	Log       func(format string, args ...any)
	// ObservarIntegracao, se definido, registra a duração e o desfecho das chamadas HTTP
	// feitas pelo enriquecedor do servidor (gitlab, github, taiga).
	ObservarIntegracao func(integracao string, ok bool, duracao time.Duration)

	mu        sync.Mutex
	suspensas map[string]central.Erro
}

func (s *Servidor) agora() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Servidor) ttl(fonte string) time.Duration {
	if d, ok := s.TTL[fonte]; ok {
		return d
	}
	return TTLPadrao[fonte]
}

func (s *Servidor) emDia(c central.Cache, ok bool, fonte string) bool {
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339, c.ConsultadoEm)
	return err == nil && s.agora().Sub(t) < s.ttl(fonte)
}

func recusarRedirecionamento(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (s *Servidor) httpClient() *http.Client {
	if s.HTTP != nil {
		if s.HTTP.CheckRedirect != nil {
			return s.HTTP
		}
		copia := *s.HTTP
		copia.CheckRedirect = recusarRedirecionamento
		return &copia
	}
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: recusarRedirecionamento,
	}
}

func (s *Servidor) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Servidor) ferramentaSuspensa(ferramenta string) bool {
	s.mu.Lock()
	e, ok := s.suspensas[ferramenta]
	s.mu.Unlock()
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339, e.Em)
	pausa := s.Suspensao
	if pausa == 0 {
		pausa = SuspensaoPadrao
	}
	return err != nil || s.agora().Sub(t) < pausa
}

func (s *Servidor) suspender(ferramenta string, e central.Erro) {
	e.Em = s.agora().UTC().Format(time.RFC3339)
	s.mu.Lock()
	if s.suspensas == nil {
		s.suspensas = map[string]central.Erro{}
	}
	s.suspensas[ferramenta] = e
	s.mu.Unlock()
}

func (s *Servidor) retomar(ferramenta string) {
	s.mu.Lock()
	delete(s.suspensas, ferramenta)
	s.mu.Unlock()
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
	if s.Config.TemGitLab() || s.Config.TemGitHub() {
		r, err := s.atualizarMRs(ctx, snap)
		if r.Erros == nil {
			r.Erros = []ErroChave{}
		}
		res.Fontes[central.FonteMR] = &r
		if err != nil {
			return res, err
		}
	}
	if s.Config.TemTaiga() {
		r, err := s.atualizarTaiga(ctx, snap)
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

func (s *Servidor) consultarChaves(ctx context.Context, fonte string, cs []consultaChave) (ResultadoFonte, error) {
	var r ResultadoFonte
	cache, err := s.St.LerCache(ctx, fonte)
	if err != nil {
		return r, err
	}
	novas := map[string]bool{}
	for _, c := range cs {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if l, ok := cache[c.chave]; s.emDia(l, ok, fonte) {
			r.EmDia++
			continue
		}
		if s.ferramentaSuspensa(c.ferramenta) || novas[c.ferramenta] {
			r.Suspensas++
			continue
		}
		r.Consultadas++
		v, err := c.consultar()
		if err != nil {
			f := comoFalha(err)
			r.Erros = append(r.Erros, ErroChave{Chave: c.chave, Erro: *f.cache()})
			if err := gravarOuAnotar(&r, c, nil, f.cache()); err != nil {
				return r, err
			}
			if f.Codigo == ErrAutenticacao {
				s.suspender(c.ferramenta, *f.cache())
				novas[c.ferramenta] = true
			}
			continue
		}
		s.retomar(c.ferramenta)
		if err := gravarOuAnotar(&r, c, v, nil); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (s *Servidor) atualizarMRs(ctx context.Context, snap central.Snapshot) (ResultadoFonte, error) {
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
						if !s.Config.TemGitLab() || hostGitLab == "" || strings.ToLower(fj.host) != hostGitLab {
							continue
						}
					case "gh":
						// ORQ_GITHUB_TOKEN só pode ser enviado para github.com (via api.github.com ou
						// ORQ_GITHUB_API_URL), nunca para hosts arbitrários cadastrados numa MR.
						if !s.Config.TemGitHub() || strings.ToLower(fj.host) != "github.com" {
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
	return s.consultarChaves(ctx, central.FonteMR, cs)
}

func (s *Servidor) atualizarTaiga(ctx context.Context, snap central.Snapshot) (ResultadoFonte, error) {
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
	return s.consultarChaves(ctx, central.FonteTaiga, cs)
}

func (s *Servidor) fazerHTTP(ctx context.Context, origem, metodo, destino string, corpo io.Reader, headers map[string]string) ([]byte, int, error) {
	inicio := time.Now()
	observar := func(ok bool) {
		if s.ObservarIntegracao != nil {
			s.ObservarIntegracao(origem, ok, time.Since(inicio))
		}
	}
	req, err := http.NewRequestWithContext(ctx, metodo, destino, corpo)
	if err != nil {
		observar(false)
		return nil, 0, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": pedido inválido"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "orq")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		observar(false)
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, &Falha{Codigo: ErrTempoEsgotado, Mensagem: origem + ": tempo esgotado"}
		}
		return nil, 0, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": falha de rede"}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limiteCorpoHTTP))
	if err != nil {
		observar(false)
		return nil, resp.StatusCode, &Falha{Codigo: ErrFalhaComando, Mensagem: origem + ": erro ao ler resposta"}
	}
	observar(resp.StatusCode >= 200 && resp.StatusCode < 300)
	return body, resp.StatusCode, nil
}

func (s *Servidor) fazerGET(ctx context.Context, origem, destino string, headers map[string]string) ([]byte, int, error) {
	return s.fazerHTTP(ctx, origem, http.MethodGet, destino, nil, headers)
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
	endpoint := s.Config.GitLabURL + "/api/v4/projects/" + url.PathEscape(fj.projeto) + "/merge_requests/" + strconv.Itoa(fj.iid)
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
		SHA                 string          `json:"sha"`
		HeadPipeline        json.RawMessage `json:"head_pipeline"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.State == "" {
		return central.ValorMR{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "gitlab: resposta não é uma MR"}
	}
	pipe, aprov := SituacaoGitLab(r.HeadPipeline, r.DetailedMergeStatus)
	return central.ValorMR{
		Estado:    NormalizarGitLab(r.State, r.Draft || r.WorkInProgress, r.DetailedMergeStatus, r.MergedAt != nil),
		WebURL:    r.WebURL,
		SHA:       r.SHA,
		Pipeline:  pipe,
		Aprovacao: aprov,
	}, nil
}

func (s *Servidor) consultarMRGitHub(ctx context.Context, fj forja) (central.ValorMR, error) {
	base := s.Config.GitHubAPIURL
	if base == "" {
		base = "https://api.github.com"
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
	vm := central.ValorMR{Estado: estado, WebURL: r.HTMLURL, SHA: r.Head.SHA}
	if estado != "mesclada" && estado != "fechada" {
		pipe, aprov, errSit := s.situacaoGitHubGraphQL(ctx, base, fj.projeto, fj.iid, headers)
		if errSit != nil {
			vm.SituacaoErro = comoFalha(errSit).cache()
		} else {
			vm.Pipeline, vm.Aprovacao = pipe, aprov
		}
	}
	return vm, nil
}

const querySituacaoGitHub = `query($owner: String!, $repo: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) {
      reviewDecision
      commits(last: 1) {
        nodes {
          commit {
            statusCheckRollup {
              contexts(first: 100, after: $after) {
                pageInfo {
                  hasNextPage
                  endCursor
                }
                nodes {
                  __typename
                  ... on CheckRun {
                    status
                    conclusion
                  }
                  ... on StatusContext {
                    state
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`

// situacaoGitHubGraphQL consulta statusCheckRollup (CheckRun + StatusContext, paginado até 1000
// itens) e reviewDecision pela API GraphQL do GitHub — a mesma fonte do `gh pr view`.
func (s *Servidor) situacaoGitHubGraphQL(ctx context.Context, base, repoPath string, iid int, headers map[string]string) (pipeline, aprovacao string, err error) {
	owner, repo, ok := strings.Cut(repoPath, "/")
	if !ok || owner == "" || repo == "" {
		return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: repositório inválido"}
	}
	graphqlURL := strings.TrimSuffix(base, "/api/v3") + "/graphql"
	gqlHeaders := map[string]string{
		"Authorization": headers["Authorization"],
		"Content-Type":  "application/json",
	}

	type checkItem struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
	}
	checks := []checkItem{}
	var reviewDecision string
	var after *string

	for pag := 0; pag < maxPaginasGitHub; pag++ {
		vars := map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": iid,
		}
		if after != nil {
			vars["after"] = *after
		}
		payload, err := json.Marshal(map[string]any{
			"query":     querySituacaoGitHub,
			"variables": vars,
		})
		if err != nil {
			return "", "", &Falha{Codigo: ErrFalhaComando, Mensagem: "github: erro ao montar consulta"}
		}
		body, status, err := s.fazerHTTP(ctx, "github", http.MethodPost, graphqlURL, bytes.NewReader(payload), gqlHeaders)
		if err != nil {
			return "", "", err
		}
		if status != http.StatusOK {
			return "", "", classificarHTTP("github", status)
		}
		var resp struct {
			Data *struct {
				Repository *struct {
					PullRequest *struct {
						ReviewDecision *string `json:"reviewDecision"`
						Commits        struct {
							Nodes []struct {
								Commit struct {
									StatusCheckRollup *struct {
										Contexts struct {
											PageInfo struct {
												HasNextPage bool    `json:"hasNextPage"`
												EndCursor   *string `json:"endCursor"`
											} `json:"pageInfo"`
											Nodes []checkItem `json:"nodes"`
										} `json:"contexts"`
									} `json:"statusCheckRollup"`
								} `json:"commit"`
							} `json:"nodes"`
						} `json:"commits"`
					} `json:"pullRequest"`
				} `json:"repository"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: graphql inválido"}
		}
		if len(resp.Errors) > 0 {
			return "", "", &Falha{Codigo: ErrFalhaComando, Mensagem: "github: graphql falhou"}
		}
		if resp.Data == nil || resp.Data.Repository == nil || resp.Data.Repository.PullRequest == nil {
			return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: graphql sem pullRequest"}
		}
		pr := resp.Data.Repository.PullRequest
		if pag == 0 && pr.ReviewDecision != nil {
			reviewDecision = *pr.ReviewDecision
		}
		if len(pr.Commits.Nodes) == 0 || pr.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
			break
		}
		ctxs := pr.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts
		checks = append(checks, ctxs.Nodes...)
		if !ctxs.PageInfo.HasNextPage || ctxs.PageInfo.EndCursor == nil || *ctxs.PageInfo.EndCursor == "" {
			break
		}
		after = ctxs.PageInfo.EndCursor
	}

	// Reaproveita ParseSituacaoGitHub para manter 100% de paridade com `gh pr view`.
	b, err := json.Marshal(struct {
		Checks         []checkItem `json:"statusCheckRollup"`
		ReviewDecision string      `json:"reviewDecision"`
	}{
		Checks:         checks,
		ReviewDecision: reviewDecision,
	})
	if err != nil {
		return "", "", &Falha{Codigo: ErrFalhaComando, Mensagem: "github: erro ao normalizar situação"}
	}
	pipeline, aprovacao = ParseSituacaoGitHub(b)
	if pipeline == "" && aprovacao == "" {
		return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "github: situação vazia"}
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
