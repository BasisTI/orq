package enriquecer

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// ConsultarHerdr lê a sessão do Herdr com `herdr api snapshot` (session.snapshot): numa chamada
// só vêm os agentes (o mesmo registro de `herdr agent list`, com status e nome), os panes sem
// agente e os tokens dos panes e workspaces.
func (f Ferramentas) ConsultarHerdr(ctx context.Context) (central.SessaoHerdr, error) {
	out, err := f.Rodar(ctx, "herdr", "api", "snapshot")
	if err != nil {
		return central.SessaoHerdr{}, err
	}
	return ParseSessaoHerdr(out)
}

// ParseSessaoHerdr converte a resposta de `herdr api snapshot`.
func ParseSessaoHerdr(b []byte) (central.SessaoHerdr, error) {
	type pane struct {
		PaneID      string            `json:"pane_id"`
		WorkspaceID string            `json:"workspace_id"`
		Agent       *string           `json:"agent"`
		AgentStatus string            `json:"agent_status"`
		Name        *string           `json:"name"`
		Label       *string           `json:"label"`
		Tokens      map[string]string `json:"tokens"`
		Cwd         string            `json:"cwd"`
		FgCwd       string            `json:"foreground_cwd"`
		TabID       string            `json:"tab_id"`
	}
	var r struct {
		Result *struct {
			Snapshot *struct {
				Panes      []pane `json:"panes"`
				Agents     []pane `json:"agents"`
				Workspaces []struct {
					WorkspaceID string            `json:"workspace_id"`
					Label       string            `json:"label"`
					Tokens      map[string]string `json:"tokens"`
				} `json:"workspaces"`
				Tabs []struct {
					TabID string `json:"tab_id"`
					Label string `json:"label"`
				} `json:"tabs"`
			} `json:"snapshot"`
		} `json:"result"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return central.SessaoHerdr{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "herdr api snapshot: " + err.Error()}
	}
	if r.Error != nil {
		return central.SessaoHerdr{}, &Falha{Codigo: ErrFalhaComando, Mensagem: "herdr api snapshot: " + r.Error.Code + ": " + r.Error.Message}
	}
	if r.Result == nil || r.Result.Snapshot == nil {
		return central.SessaoHerdr{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "herdr api snapshot sem result.snapshot"}
	}
	snap := r.Result.Snapshot
	s := central.SessaoHerdr{Panes: map[string]central.PaneHerdr{}, Workspaces: map[string]central.WorkspaceHerdr{}, Tabs: map[string]central.TabHerdr{}}
	for _, w := range snap.Workspaces {
		s.Workspaces[w.WorkspaceID] = central.WorkspaceHerdr{Rotulo: w.Label, Tokens: w.Tokens}
	}
	for _, t := range snap.Tabs {
		s.Tabs[t.TabID] = central.TabHerdr{Rotulo: t.Label}
	}
	for _, p := range snap.Panes {
		s.Panes[p.PaneID] = central.PaneHerdr{Status: valorOu(p.AgentStatus, "unknown"), Agente: deref(p.Agent), Nome: deref(p.Name), Rotulo: deref(p.Label), WorkspaceID: p.WorkspaceID, TabID: p.TabID, Tokens: p.Tokens, Cwd: p.Cwd, CwdPrimeiroPlano: p.FgCwd}
	}
	// O registro do agente é o de `herdr agent list`: vale mais que o do pane.
	for _, a := range snap.Agents {
		p, ok := s.Panes[a.PaneID]
		if !ok {
			p = central.PaneHerdr{WorkspaceID: a.WorkspaceID, TabID: a.TabID, Tokens: a.Tokens}
		}
		if p.TabID == "" {
			p.TabID = a.TabID
		}
		p.Status = valorOu(a.AgentStatus, p.Status)
		if a.Agent != nil {
			p.Agente = *a.Agent
		}
		if a.Name != nil {
			p.Nome = *a.Name
		}
		if a.Cwd != "" {
			p.Cwd = a.Cwd
		}
		if a.FgCwd != "" {
			p.CwdPrimeiroPlano = a.FgCwd
		}
		s.Panes[a.PaneID] = p
	}
	return s, nil
}

// Forja de uma MR.
type forja struct {
	ferramenta string // glab ou gh
	host       string
	projeto    string
	iid        int
}

func forjaDe(rawURL string) (forja, error) {
	m, err := refs.ParseMR(rawURL)
	if err != nil {
		return forja{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: err.Error()}
	}
	u, _ := url.Parse(m.URL)
	f := forja{ferramenta: "glab", host: u.Host, projeto: m.ProjetoPath, iid: m.IID}
	if !strings.Contains(u.Path, "/-/merge_requests/") {
		f.ferramenta = "gh"
	}
	return f, nil
}

// DetalheMR é o que a forja diz de uma MR: o estado normalizado, o head (o último commit da
// branch de origem, que numa MR mesclada é o head mesclado) e as branches.
type DetalheMR struct {
	Estado string
	// Pipeline e Aprovacao são a situação separada de cada coisa (central.ValorMR); vazio é
	// desconhecido: a forja não disse (versão antiga, ou a consulta extra falhou).
	Pipeline  string
	Aprovacao string
	WebURL    string
	Head      string
	Origem    string // branch de origem
	Alvo      string // branch de destino
}

// ConsultarMR lê a MR na forja (só leitura) e devolve o estado normalizado.
func (f Ferramentas) ConsultarMR(ctx context.Context, rawURL string) (central.ValorMR, error) {
	d, err := f.ConsultarMRDetalhe(ctx, rawURL)
	if err != nil {
		return central.ValorMR{}, err
	}
	return f.valorMR(ctx, rawURL, d), nil
}

// valorMR aplica a mesma projeção do detalhe à consulta direta e à do daemon.
func (f Ferramentas) valorMR(ctx context.Context, rawURL string, d DetalheMR) central.ValorMR {
	// O GitLab traz pipeline e aprovação na própria resposta da MR; o GitHub precisa de uma
	// consulta a mais (gh pr view), só para PR aberto. Falha dela não derruba a consulta: o
	// estado sai novo e SituacaoErro leva a falha, para o Store manter o último pipeline e a
	// última aprovação bons.
	var situacaoErro *central.Erro
	if fj, err := forjaDe(rawURL); err == nil && fj.ferramenta == "gh" && d.Estado != "mesclada" && d.Estado != "fechada" {
		var errSit error
		d.Pipeline, d.Aprovacao, errSit = f.situacaoGitHub(ctx, fj)
		if errSit != nil {
			situacaoErro = comoFalha(errSit).cache()
		}
	}
	return central.ValorMR{Estado: d.Estado, WebURL: d.WebURL, SHA: d.Head, Pipeline: d.Pipeline, Aprovacao: d.Aprovacao, SituacaoErro: situacaoErro}
}

// situacaoGitHub lê o pipeline (statusCheckRollup) e a aprovação (reviewDecision) do PR.
func (f Ferramentas) situacaoGitHub(ctx context.Context, fj forja) (pipeline, aprovacao string, err error) {
	repo := fj.projeto
	if fj.host != "github.com" {
		repo = fj.host + "/" + repo
	}
	out, err := f.Rodar(ctx, "gh", "pr", "view", strconv.Itoa(fj.iid), "-R", repo, "--json", "statusCheckRollup,reviewDecision")
	if err != nil {
		return "", "", err
	}
	pipeline, aprovacao = ParseSituacaoGitHub(out)
	// Saída 0 sem dado algum (não é JSON, `{}`, campos nulos) é falha da consulta, não "sem
	// checks" (`[]` é `sem`) nem "sem exigência" (`""` é `nao_exigida`): ambos têm valor.
	if pipeline == "" && aprovacao == "" {
		return "", "", &Falha{Codigo: ErrRespostaInvalida, Mensagem: "gh pr view sem statusCheckRollup nem reviewDecision"}
	}
	return pipeline, aprovacao, nil
}

// ParseSituacaoGitHub converte a saída de `gh pr view --json statusCheckRollup,reviewDecision`.
// Pipeline: falhou > rodando > pendente > sucesso, e sem quando não há check. Aprovação:
// reviewDecision vazio é repositório sem exigência de revisão (nao_exigida). Campo ausente
// (gh ou forja antiga) deixa o valor vazio, que é desconhecido.
func ParseSituacaoGitHub(b []byte) (pipeline, aprovacao string) {
	var r struct {
		Checks *[]struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
		ReviewDecision *string `json:"reviewDecision"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", ""
	}
	if r.Checks != nil {
		pipeline = "sem"
		rank := 0
		for _, c := range *r.Checks {
			v, n := "sucesso", 1
			switch strings.ToUpper(firstNonEmpty(c.Conclusion, c.State)) {
			case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
				v, n = "falhou", 4
			case "SUCCESS", "NEUTRAL", "SKIPPED":
			default:
				// Só SUCCESS, NEUTRAL e SKIPPED são sucesso. STALE e qualquer conclusão ou
				// estado que esta versão não conhece (e COMPLETED sem conclusão) ficam
				// pendentes: o conservador entre "sucesso" e "falhou".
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
	}
	if r.ReviewDecision != nil {
		switch strings.ToUpper(*r.ReviewDecision) {
		case "APPROVED":
			aprovacao = "aprovada"
		case "CHANGES_REQUESTED", "REVIEW_REQUIRED":
			aprovacao = "pendente"
		case "":
			aprovacao = "nao_exigida"
		}
	}
	return pipeline, aprovacao
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// SituacaoGitLab traduz o head_pipeline.status e o detailed_merge_status da MR do GitLab.
// pipeline: nulo na resposta é "sem"; ausente (versão antiga) fica vazio. Aprovação: o GitLab só
// diz que falta (not_approved); mergeable prova que a aprovação não bloqueia (aprovada, ou não
// exigida); os demais bloqueios mascaram a aprovação, então ficam desconhecidos.
func SituacaoGitLab(headPipeline json.RawMessage, detailedMergeStatus string) (pipeline, aprovacao string) {
	if headPipeline != nil {
		var hp *struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(headPipeline, &hp) == nil {
			switch {
			case hp == nil:
				pipeline = "sem"
			default:
				switch hp.Status {
				case "success":
					pipeline = "sucesso"
				case "failed", "canceled", "canceling":
					pipeline = "falhou"
				case "running":
					pipeline = "rodando"
				case "pending", "created", "waiting_for_resource", "preparing", "scheduled", "manual", "waiting_for_callback":
					pipeline = "pendente"
				case "skipped":
					pipeline = "sem"
				}
			}
		}
	}
	switch detailedMergeStatus {
	case "not_approved":
		aprovacao = "pendente"
	case "mergeable":
		aprovacao = "aprovada"
	}
	return pipeline, aprovacao
}

// ConsultarMRDetalhe é o ConsultarMR com o head e as branches, que a limpeza confere.
func (f Ferramentas) ConsultarMRDetalhe(ctx context.Context, rawURL string) (DetalheMR, error) {
	fj, err := forjaDe(rawURL)
	if err != nil {
		return DetalheMR{}, err
	}
	if fj.ferramenta == "glab" {
		// O path do projeto vai inteiro codificado num segmento: basis%2Fiac%2Fplataforma.
		caminho := "projects/" + url.QueryEscape(fj.projeto) + "/merge_requests/" + strconv.Itoa(fj.iid)
		out, err := f.Rodar(ctx, "glab", "api", "--hostname", fj.host, caminho)
		if err != nil {
			return DetalheMR{}, classificarForja(err)
		}
		var r struct {
			State               string          `json:"state"`
			Draft               bool            `json:"draft"`
			WorkInProgress      bool            `json:"work_in_progress"`
			DetailedMergeStatus string          `json:"detailed_merge_status"`
			MergedAt            *string         `json:"merged_at"`
			WebURL              string          `json:"web_url"`
			SHA                 string          `json:"sha"`
			SourceBranch        string          `json:"source_branch"`
			TargetBranch        string          `json:"target_branch"`
			HeadPipeline        json.RawMessage `json:"head_pipeline"`
		}
		if err := json.Unmarshal(out, &r); err != nil || r.State == "" {
			return DetalheMR{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "glab api devolveu algo que não é uma MR: " + resumir(out)}
		}
		pipe, aprov := SituacaoGitLab(r.HeadPipeline, r.DetailedMergeStatus)
		return DetalheMR{Estado: NormalizarGitLab(r.State, r.Draft || r.WorkInProgress, r.DetailedMergeStatus, r.MergedAt != nil), WebURL: r.WebURL,
			Pipeline: pipe, Aprovacao: aprov, Head: r.SHA, Origem: r.SourceBranch, Alvo: r.TargetBranch}, nil
	}
	args := []string{"api"}
	if fj.host != "github.com" {
		args = append(args, "--hostname", fj.host)
	}
	args = append(args, "repos/"+fj.projeto+"/pulls/"+strconv.Itoa(fj.iid))
	out, err := f.Rodar(ctx, "gh", args...)
	if err != nil {
		return DetalheMR{}, classificarForja(err)
	}
	var r struct {
		State          string `json:"state"`
		Draft          bool   `json:"draft"`
		Merged         bool   `json:"merged"`
		MergeableState string `json:"mergeable_state"`
		HTMLURL        string `json:"html_url"`
		Head           struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.State == "" {
		return DetalheMR{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "gh api devolveu algo que não é um PR: " + resumir(out)}
	}
	return DetalheMR{Estado: NormalizarGitHub(r.State, r.Draft, r.Merged, r.MergeableState), WebURL: r.HTMLURL,
		Head: r.Head.SHA, Origem: r.Head.Ref, Alvo: r.Base.Ref}, nil
}

// NormalizarGitLab traduz a MR do GitLab: mesclada, fechada, draft, pronta (aberta e
// mesclável) ou aberta (aberta com pendência: conflito, pipeline, discussão, ou o GitLab ainda
// não calculou).
func NormalizarGitLab(state string, draft bool, detailedMergeStatus string, mesclada bool) string {
	switch {
	case state == "merged" || mesclada:
		return "mesclada"
	case state == "closed":
		return "fechada"
	case draft:
		return "draft"
	case detailedMergeStatus == "mergeable":
		return "pronta"
	}
	return "aberta"
}

// NormalizarGitHub traduz o PR do GitHub. Pronta é aberta, não draft e com mergeable_state
// clean ou has_hooks; unstable (check falhando), blocked, behind, dirty e unknown ficam aberta.
func NormalizarGitHub(state string, draft, merged bool, mergeableState string) string {
	switch {
	case merged:
		return "mesclada"
	case state == "closed":
		return "fechada"
	case draft:
		return "draft"
	case mergeableState == "clean" || mergeableState == "has_hooks":
		return "pronta"
	}
	return "aberta"
}

// classificarForja separa autenticação e "não encontrado" das outras falhas do glab e do gh.
func classificarForja(err error) error {
	f := comoFalha(err)
	if f.Codigo != ErrFalhaComando {
		return f
	}
	saida := string(f.Erro) + "\n" + string(f.Saida)
	baixa := strings.ToLower(saida)
	// Só o status HTTP conta: um "401" solto pode ser o número do PR na URL do erro.
	switch {
	case strings.Contains(saida, "HTTP 401") || strings.Contains(baixa, "401 unauthorized") || strings.Contains(baixa, "bad credentials") ||
		strings.Contains(baixa, "auth login") || strings.Contains(baixa, "not logged in"):
		f.Codigo = ErrAutenticacao
	case strings.Contains(saida, "HTTP 404") || strings.Contains(baixa, "404 not found"):
		f.Codigo = ErrNaoEncontrado
	}
	return f
}

// ConsultarTaiga lê a US no Taiga (só leitura) pela CLI taiga.
func (f Ferramentas) ConsultarTaiga(ctx context.Context, projeto string, ref int) (central.ValorTaiga, error) {
	out, err := f.Rodar(ctx, "taiga", "story", "get", strconv.Itoa(ref), "--project", projeto, "--output", "json")
	if err != nil {
		return central.ValorTaiga{}, classificarTaiga(err)
	}
	var r struct {
		Subject         string `json:"subject"`
		URL             string `json:"url"`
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
	if err := json.Unmarshal(out, &r); err != nil || r.Subject == "" {
		return central.ValorTaiga{}, &Falha{Codigo: ErrRespostaInvalida, Mensagem: "taiga story get devolveu algo que não é uma story: " + resumir(out)}
	}
	v := central.ValorTaiga{Titulo: r.Subject, Status: r.StatusExtraInfo.Name, Fechada: r.StatusExtraInfo.IsClosed, URL: r.URL}
	for _, e := range r.Epics {
		v.Epicos = append(v.Epicos, central.EpicoTaiga{Ref: e.Ref, Titulo: e.Subject, URL: urlEpico(r.URL, e.Project.Slug, e.Ref)})
	}
	return v, nil
}

// urlEpico monta o link do épico a partir da URL base que o Taiga já deu para a US
// (https://host/project/<slug>/us/N). Sem o formato esperado, não há link: devolve "".
func urlEpico(urlUS, slug string, ref int) string {
	i := strings.Index(urlUS, "/project/")
	if i < 0 || slug == "" || ref <= 0 {
		return ""
	}
	return urlUS[:i] + "/project/" + slug + "/epic/" + strconv.Itoa(ref)
}

// classificarTaiga separa autenticação e "não encontrado" das outras falhas da CLI taiga. A
// taiga-cli sai com 3 em erro de autenticação ou credencial (auth_*, session_*, secret_*,
// keyring_*, *_secret_*, password_file_*); os prefixos do código no envelope
// {"error":{"code"}} reforçam quando o código de saída se perde. not_found é não encontrado.
func classificarTaiga(err error) error {
	f := comoFalha(err)
	if f.Codigo != ErrFalhaComando {
		return f
	}
	for _, s := range [][]byte{f.Saida, f.Erro} {
		var env struct {
			Error *struct {
				Code  string `json:"code"`
				Cause string `json:"cause"`
			} `json:"error"`
		}
		if json.Unmarshal(s, &env) != nil || env.Error == nil {
			continue
		}
		c := env.Error.Code
		f.Mensagem = "taiga: " + c
		if env.Error.Cause != "" {
			f.Mensagem += ": " + resumir([]byte(env.Error.Cause))
		}
		switch {
		case codigoCredencialTaiga(c):
			f.Codigo = ErrAutenticacao
		case c == "not_found":
			f.Codigo = ErrNaoEncontrado
		}
		break
	}
	if f.Status == 3 {
		f.Codigo = ErrAutenticacao
	}
	return f
}

func codigoCredencialTaiga(c string) bool {
	for _, p := range []string{"auth_", "session_", "secret_", "keyring_", "password_file_"} {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	return strings.Contains(c, "_secret_")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func valorOu(s, padrao string) string {
	if s == "" {
		return padrao
	}
	return s
}
