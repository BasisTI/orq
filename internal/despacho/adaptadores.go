// Package despacho orquestra, de forma síncrona, idempotente e recuperável, os comandos de
// plano, despacho e transição entre implementação e revisão (US #148).
// Toda autoridade de estado, geração e exclusividade reside na Store PostgreSQL via api.Central;
// nenhuma transação de banco permanece aberta durante subprocessos locais.
package despacho

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/alias"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/relatorio"
)

// HerdrSnapshot resume a fotografia somente leitura retornada por `herdr api snapshot`.
type HerdrSnapshot struct {
	Workspaces []HerdrWorkspace `json:"workspaces"`
	Tabs       []HerdrTab       `json:"tabs"`
	Panes      []HerdrPane      `json:"panes"`
	Agents     []HerdrAgent     `json:"agents"`
}

type HerdrWorkspace struct {
	ID    string `json:"workspace_id"`
	Label string `json:"label"`
}

type HerdrTab struct {
	ID          string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
}

type HerdrPane struct {
	ID          string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	TabID       string `json:"tab_id"`
	Label       string `json:"label"`
	CWD         string `json:"cwd"`
}

type HerdrAgent struct {
	Name        string `json:"name"`
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	Kind        string `json:"agent"`
	Status      string `json:"agent_status"`
	SessionID   string `json:"session_id"`
	Keep        bool   `json:"keep,omitempty"`
}

// EstadoAgenteHerdr é a saída estruturada de `herdr-workers.sh estado <agente>`.
type EstadoAgenteHerdr struct {
	Sinal  string `json:"sinal"`
	Resumo string `json:"resumo"`
	Agente string `json:"agente"`
	Estado string `json:"estado"`
	Pane   string `json:"pane"`
	Sessao string `json:"sessao"`
}

// FilhosAgenteHerdr é a saída estruturada de `herdr-workers.sh filhos <agente>`.
type FilhosAgenteHerdr struct {
	Sinal  string          `json:"sinal"`
	Resumo string          `json:"resumo"`
	Agente string          `json:"agente"`
	Pane   string          `json:"pane"`
	Filhos []ProcessoFilho `json:"filhos"`
}

type ProcessoFilho struct {
	PID  int    `json:"pid"`
	Nome string `json:"nome"`
}

// ResultadoStartHerdr é a saída estruturada de `herdr-workers.sh start`.
type ResultadoStartHerdr struct {
	Sinal      string `json:"sinal"`
	Resumo     string `json:"resumo"`
	Resultados []struct {
		Nome     string `json:"nome"`
		Pane     string `json:"pane"`
		OK       bool   `json:"ok"`
		Codigo   string `json:"codigo"`
		Mensagem string `json:"mensagem"`
	} `json:"resultados"`
}

// ResultadoPromptHerdr é a saída estruturada de `herdr-workers.sh prompt`.
type ResultadoPromptHerdr struct {
	Sinal  string `json:"sinal"`
	Resumo string `json:"resumo"`
	Agente string `json:"agente"`
	Estado string `json:"estado"`
	Sessao string `json:"sessao"`
	Codigo string `json:"codigo"`
}

// WorktreeInfo descreve um worktree Git verificado ou criado preservando trabalho local.
type WorktreeInfo struct {
	Repo        string `json:"repo"`
	Worktree    string `json:"worktree"`
	Branch      string `json:"branch"`
	HeadSHA     string `json:"head_sha"`
	Reutilizado bool   `json:"reutilizado"`
	Limpo       bool   `json:"limpo"`
}

// PedidoSeletor encapsula os argumentos da seleção de alias.
type PedidoSeletor struct {
	ConfigPath        string
	Papel             string
	Complexidade      string
	Onda              string
	Projeto           string
	US                string
	Rodada            int
	Base              string
	SHA               string
	Risco             string
	EscopoAutorizacao string
	EscolhaAvulsa     string
	Autorizados       string
	RevisorAtivo      string
	ExecutorModelos   []string
	ExecutorFamilias  []string
	CotasEsgotadas    []string
	Indisponiveis     []string
	SomenteLeitura    bool
	SaidaPath         string
}

// RelatorioValidado combina a validação estrutural com a leitura estável do arquivo.
type RelatorioValidado struct {
	Valido        bool                    `json:"valido"`
	Arquivo       string                  `json:"arquivo"`
	HashSHA256    string                  `json:"hash_sha256"`
	Rodada        int                     `json:"rodada"`
	PRURL         string                  `json:"pr_url"`
	SHA           string                  `json:"sha"`
	VersaoEntrega int                     `json:"versao_entrega"`
	Veredito      string                  `json:"veredito"` // entregue | aprovada | devolvida | bloqueada | falhou
	Achados       *central.AchadosRevisao `json:"achados,omitempty"`
	CausaRetorno  string                  `json:"causa_retorno,omitempty"`
	ParecerErro   string                  `json:"parecer_erro,omitempty"` // defeito do parecer de revisão (central.ExtrairParecerRevisao)
	Motivo        string                  `json:"motivo,omitempty"`
	ObservadoEm   string                  `json:"observado_em"`
}

// EstadoPRForja representa o estado atual da PR/MR conferido na forja (ou observação fresca).
type EstadoPRForja struct {
	PRURL       string `json:"pr_url"`
	HeadSHA     string `json:"head_sha"`
	BaseBranch  string `json:"base_branch"`
	Draft       bool   `json:"draft"`
	Estado      string `json:"estado"` // open | merged | closed
	CIVerde     bool   `json:"ci_verde"`
	CISHA       string `json:"ci_sha"`
	SonarOK     bool   `json:"sonar_ok"`
	ExigeSonar  bool   `json:"exige_sonar"`
	ObservadoEm string `json:"observado_em"`
	Erro        string `json:"erro,omitempty"`
}

// Interfaces de adaptadores locais (testáveis por injeção de fakes isolados).

type HerdrAdapter interface {
	Snapshot(ctx context.Context) (HerdrSnapshot, error)
	CriarTab(ctx context.Context, workspaceID, cwd, label string, env map[string]string) (tabID, paneID string, err error)
	DividirPane(ctx context.Context, paneID, direction, cwd string, env map[string]string) (novoPaneID string, err error)
	RenomearPane(ctx context.Context, paneID, rotulo string) error
	LerPaneVisivel(ctx context.Context, agente string) (string, error)
	SuportaSessao(ctx context.Context) (bool, error)
	StartAgente(ctx context.Context, kind, nome, pane string, args []string) (ResultadoStartHerdr, error)
	EstadoAgente(ctx context.Context, agente string) (EstadoAgenteHerdr, error)
	FilhosAgente(ctx context.Context, agente string) (FilhosAgenteHerdr, error)
	EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, timeoutMS int) (ResultadoPromptHerdr, error)
}

type GitAdapter interface {
	HeadAtual(ctx context.Context, dir string) (sha, branch string, err error)
	PrepararWorktree(ctx context.Context, repo, worktree, branch, base string) (WorktreeInfo, error)
	ConfiarHooksCodex(ctx context.Context, worktree string) error
}

type SeletorAdapter interface {
	Selecionar(ctx context.Context, req PedidoSeletor) (central.ContratoDespacho, []byte, error)
}

type ValidadorRelatorioAdapter interface {
	Validar(ctx context.Context, arquivo, repo, prURL, sha string, rodada int, inicioEpoch int64) (RelatorioValidado, error)
}

type ForjaAdapter interface {
	ConsultarPR(ctx context.Context, prURL string) (EstadoPRForja, error)
	TirarDraft(ctx context.Context, prURL, shaEsperado string) error
}

// Adaptadores reúne as dependências locais da CLI para despacho e transição.
type Adaptadores struct {
	Herdr     HerdrAdapter
	Git       GitAdapter
	Seletor   SeletorAdapter
	Validador ValidadorRelatorioAdapter
	Forja     ForjaAdapter
	Now       func() time.Time
}

func (a Adaptadores) agora() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

// DetectarModeloDegradadoNoPane detecta sinais de menu de limite ou troca silenciosa de modelo no Codex/pane.
var reDegradacaoCodex = regexp.MustCompile(`(?i)(Switch to gpt-6-luna|GPT-6-Luna|Approaching rate limits)`)

func DetectarModeloDegradadoNoPane(textoVisivel string) (bool, string) {
	if m := reDegradacaoCodex.FindString(textoVisivel); m != "" {
		return true, fmt.Sprintf("pane exibe alerta ou modelo degradado (%s)", m)
	}
	return false, ""
}

// --- Implementações de produção via caminho absoluto ---

type ExecHerdr struct {
	Ferramentas   enriquecer.Ferramentas
	WorkersScript string
}

func (e ExecHerdr) herdrBin() (string, error) {
	p, err := e.Ferramentas.Caminho("herdr")
	if err != nil {
		return "", &output.Error{Code: "herdr_indisponivel", Cause: err.Error(), Recovery: "verifique a instalação do herdr", Exit: output.ExitConflict}
	}
	return p, nil
}

func (e ExecHerdr) scriptWorkers() (string, error) {
	p := strings.TrimSpace(e.WorkersScript)
	if p == "" || !filepath.IsAbs(p) {
		return "", &output.Error{Code: "script_indisponivel", Cause: "caminho absoluto de herdr-workers.sh não informado", Recovery: "informe --herdr-workers ou ORQ_SKILL_DIR", Exit: output.ExitUsage}
	}
	if _, err := os.Stat(p); err != nil {
		return "", &output.Error{Code: "script_indisponivel", Cause: fmt.Sprintf("herdr-workers.sh não encontrado em %q", p), Exit: output.ExitConflict}
	}
	return p, nil
}

func (e ExecHerdr) Snapshot(ctx context.Context) (HerdrSnapshot, error) {
	bin, err := e.herdrBin()
	if err != nil {
		return HerdrSnapshot{}, err
	}
	out, err := exec.CommandContext(ctx, bin, "api", "snapshot").Output()
	if err != nil {
		return HerdrSnapshot{}, fmt.Errorf("herdr api snapshot falhou: %w", err)
	}
	var env struct {
		Result struct {
			Snapshot HerdrSnapshot `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return HerdrSnapshot{}, fmt.Errorf("herdr api snapshot retornou JSON inválido: %w", err)
	}
	return env.Result.Snapshot, nil
}

func (e ExecHerdr) CriarTab(ctx context.Context, workspaceID, cwd, label string, env map[string]string) (string, string, error) {
	bin, err := e.herdrBin()
	if err != nil {
		return "", "", err
	}
	args := []string{"tab", "create", "--workspace", workspaceID, "--cwd", cwd, "--label", label, "--no-focus"}
	chaves := make([]string, 0, len(env))
	for k := range env {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	for _, k := range chaves {
		args = append(args, "--env", k+"="+env[k])
	}
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("herdr tab create falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var resp struct {
		Result struct {
			TabID  string `json:"tab_id"`
			PaneID string `json:"pane_id"`
			Tab    struct {
				TabID string `json:"tab_id"`
			} `json:"tab"`
			Pane struct {
				PaneID string `json:"pane_id"`
			} `json:"pane"`
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", "", fmt.Errorf("herdr tab create JSON inválido: %w", err)
	}
	tabID := strings.TrimSpace(resp.Result.TabID)
	if tabID == "" {
		tabID = strings.TrimSpace(resp.Result.Tab.TabID)
	}
	paneID := strings.TrimSpace(resp.Result.PaneID)
	if paneID == "" {
		paneID = strings.TrimSpace(resp.Result.Pane.PaneID)
	}
	if paneID == "" {
		paneID = strings.TrimSpace(resp.Result.RootPane.PaneID)
	}
	if tabID == "" || paneID == "" {
		return "", "", fmt.Errorf("herdr tab create não retornou tab_id/pane_id válidos (%s)", strings.TrimSpace(string(out)))
	}
	return tabID, paneID, nil
}

func (e ExecHerdr) DividirPane(ctx context.Context, paneID, direction, cwd string, env map[string]string) (string, error) {
	bin, err := e.herdrBin()
	if err != nil {
		return "", err
	}
	if direction == "" {
		direction = "right"
	}
	args := []string{"pane", "split", "--pane", paneID, "--direction", direction, "--cwd", cwd, "--no-focus"}
	chaves := make([]string, 0, len(env))
	for k := range env {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	for _, k := range chaves {
		args = append(args, "--env", k+"="+env[k])
	}
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("herdr pane split falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var resp struct {
		Result struct {
			PaneID string `json:"pane_id"`
			Pane   struct {
				PaneID string `json:"pane_id"`
			} `json:"pane"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("herdr pane split JSON inválido: %w", err)
	}
	novo := strings.TrimSpace(resp.Result.PaneID)
	if novo == "" {
		novo = strings.TrimSpace(resp.Result.Pane.PaneID)
	}
	if novo == "" {
		return "", fmt.Errorf("herdr pane split não retornou pane_id válido (%s)", strings.TrimSpace(string(out)))
	}
	return novo, nil
}

func (e ExecHerdr) RenomearPane(ctx context.Context, paneID, rotulo string) error {
	bin, err := e.herdrBin()
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, bin, "pane", "rename", paneID, rotulo).CombinedOutput()
	if err != nil {
		return fmt.Errorf("herdr pane rename falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (e ExecHerdr) LerPaneVisivel(ctx context.Context, agente string) (string, error) {
	bin, err := e.herdrBin()
	if err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, bin, "agent", "read", agente, "--source", "visible").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("herdr agent read falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func ultimaLinhaJSON(b []byte) []byte {
	linhas := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	for i := len(linhas) - 1; i >= 0; i-- {
		l := bytes.TrimSpace(linhas[i])
		if len(l) > 0 && l[0] == '{' {
			return l
		}
	}
	return bytes.TrimSpace(b)
}

func (e ExecHerdr) SuportaSessao(ctx context.Context) (bool, error) {
	sc, err := e.scriptWorkers()
	if err != nil {
		return false, err
	}
	out, _ := exec.CommandContext(ctx, sc, "suporta-sessao").CombinedOutput()
	var resp struct {
		SuportaSessao bool `json:"suporta_sessao"`
	}
	if err := json.Unmarshal(ultimaLinhaJSON(out), &resp); err != nil {
		return false, nil
	}
	return resp.SuportaSessao, nil
}

func (e ExecHerdr) StartAgente(ctx context.Context, kind, nome, pane string, args []string) (ResultadoStartHerdr, error) {
	sc, err := e.scriptWorkers()
	if err != nil {
		return ResultadoStartHerdr{}, err
	}
	cmdArgs := []string{"start", "--kind", kind, nome + "=" + pane}
	if len(args) > 0 {
		cmdArgs = append(cmdArgs, "--")
		cmdArgs = append(cmdArgs, args...)
	}
	out, err := exec.CommandContext(ctx, sc, cmdArgs...).CombinedOutput()
	var res ResultadoStartHerdr
	_ = json.Unmarshal(ultimaLinhaJSON(out), &res)
	if err != nil && res.Sinal == "" {
		return res, fmt.Errorf("herdr-workers.sh start falhou: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return res, nil
}

func (e ExecHerdr) EstadoAgente(ctx context.Context, agente string) (EstadoAgenteHerdr, error) {
	sc, err := e.scriptWorkers()
	if err != nil {
		return EstadoAgenteHerdr{}, err
	}
	out, cmdErr := exec.CommandContext(ctx, sc, "estado", agente).CombinedOutput()
	var res EstadoAgenteHerdr
	if err := json.Unmarshal(ultimaLinhaJSON(out), &res); err != nil {
		return res, fmt.Errorf("herdr-workers.sh estado retornou saída ilegível: %w (%v)", err, cmdErr)
	}
	if cmdErr != nil || res.Sinal == "erro" || res.Estado == "erro" {
		return res, fmt.Errorf("herdr-workers.sh estado falhou (sinal=%q estado=%q): %v", res.Sinal, res.Estado, cmdErr)
	}
	return res, nil
}

func (e ExecHerdr) FilhosAgente(ctx context.Context, agente string) (FilhosAgenteHerdr, error) {
	sc, err := e.scriptWorkers()
	if err != nil {
		return FilhosAgenteHerdr{}, err
	}
	out, cmdErr := exec.CommandContext(ctx, sc, "filhos", agente).CombinedOutput()
	var res FilhosAgenteHerdr
	if err := json.Unmarshal(ultimaLinhaJSON(out), &res); err != nil {
		return res, fmt.Errorf("herdr-workers.sh filhos retornou saída ilegível: %w (%v)", err, cmdErr)
	}
	if cmdErr != nil || res.Sinal == "erro" || (res.Sinal != "" && res.Sinal != "sem_filhos" && res.Sinal != "com_filhos") {
		return res, fmt.Errorf("herdr-workers.sh filhos falhou (sinal=%q): %v", res.Sinal, cmdErr)
	}
	return res, nil
}

func (e ExecHerdr) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, timeoutMS int) (ResultadoPromptHerdr, error) {
	sc, err := e.scriptWorkers()
	if err != nil {
		return ResultadoPromptHerdr{}, err
	}
	args := []string{"prompt", agente, texto}
	if timeoutMS > 0 {
		args = append(args, "--timeout", strconv.Itoa(timeoutMS))
	}
	if strings.TrimSpace(sessaoID) != "" {
		args = append(args, "--sessao", strings.TrimSpace(sessaoID))
	}
	out, err := exec.CommandContext(ctx, sc, args...).CombinedOutput()
	var res ResultadoPromptHerdr
	if uerr := json.Unmarshal(ultimaLinhaJSON(out), &res); uerr != nil {
		return res, fmt.Errorf("herdr-workers.sh prompt retornou saída ilegível: %w (%v)", uerr, err)
	}
	return res, nil
}

// ExecGit executa Git por caminho absoluto com leitura pura e preservação de worktrees existentes.
type ExecGit struct {
	Ferramentas      enriquecer.Ferramentas
	CodexHooksScript string
}

func (g ExecGit) gitBin() (string, error) {
	p, err := g.Ferramentas.Caminho("git")
	if err != nil {
		return "", &output.Error{Code: "git_indisponivel", Cause: err.Error(), Exit: output.ExitConflict}
	}
	return p, nil
}

func (g ExecGit) HeadAtual(ctx context.Context, dir string) (string, string, error) {
	bin, err := g.gitBin()
	if err != nil {
		return "", "", err
	}
	shaB, err := exec.CommandContext(ctx, bin, "--no-optional-locks", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", "", fmt.Errorf("git rev-parse HEAD falhou: %w", err)
	}
	brB, _ := exec.CommandContext(ctx, bin, "--no-optional-locks", "-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	return strings.TrimSpace(string(shaB)), strings.TrimSpace(string(brB)), nil
}

func (g ExecGit) PrepararWorktree(ctx context.Context, repo, worktree, branch, base string) (WorktreeInfo, error) {
	bin, err := g.gitBin()
	if err != nil {
		return WorktreeInfo{}, err
	}
	// Se o worktree já existe, NUNCA destrói trabalho local: valida e reutiliza.
	if st, err := os.Stat(worktree); err == nil && st.IsDir() {
		sha, br, herr := g.HeadAtual(ctx, worktree)
		if herr != nil {
			return WorktreeInfo{}, fmt.Errorf("worktree existente %q inválido: %w", worktree, herr)
		}
		if branch != "" && br != "" && br != branch {
			return WorktreeInfo{}, &output.Error{
				Code:     "worktree_branch_divergente",
				Cause:    fmt.Sprintf("worktree %q está na branch %q, esperado %q", worktree, br, branch),
				Recovery: "verifique o worktree existente sem sobrescrever trabalho local",
				Exit:     output.ExitConflict,
			}
		}
		return WorktreeInfo{
			Repo:        repo,
			Worktree:    worktree,
			Branch:      br,
			HeadSHA:     sha,
			Reutilizado: true,
		}, nil
	}
	if base == "" {
		base = "HEAD"
	}
	out, err := exec.CommandContext(ctx, bin, "-C", repo, "worktree", "add", "-b", branch, worktree, base).CombinedOutput()
	if err != nil {
		// Se a branch já existe localmente, reutiliza-a sem resetar.
		out2, err2 := exec.CommandContext(ctx, bin, "-C", repo, "worktree", "add", worktree, branch).CombinedOutput()
		if err2 != nil {
			return WorktreeInfo{}, fmt.Errorf("git worktree add falhou: %w (%s / %s)", err2, strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
		}
	}
	sha, br, err := g.HeadAtual(ctx, worktree)
	if err != nil {
		return WorktreeInfo{}, err
	}
	return WorktreeInfo{
		Repo:        repo,
		Worktree:    worktree,
		Branch:      br,
		HeadSHA:     sha,
		Reutilizado: false,
		Limpo:       true,
	}, nil
}

func (g ExecGit) ConfiarHooksCodex(ctx context.Context, worktree string) error {
	sc := strings.TrimSpace(g.CodexHooksScript)
	if sc == "" {
		return nil
	}
	if !filepath.IsAbs(sc) {
		return &output.Error{Code: "script_indisponivel", Cause: "caminho de codex-confiar-hooks.sh deve ser absoluto", Exit: output.ExitUsage}
	}
	out, err := exec.CommandContext(ctx, sc, worktree).CombinedOutput()
	if err != nil {
		return &output.Error{
			Code:     "codex_hooks_recusados",
			Cause:    fmt.Sprintf("codex-confiar-hooks.sh recusou o worktree %q: %s", worktree, strings.TrimSpace(string(out))),
			Recovery: "confira .codex/hooks.json no checkout principal",
			Exit:     output.ExitConflict,
		}
	}
	return nil
}

// ExecSeletor usa a seleção nativa, salvo quando um script é informado explicitamente.
type ExecSeletor struct {
	ScriptPath string
}

func selecionarNativo(req PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	opcional := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	opts := alias.OpcoesSelecionar{
		ConfigPath:        req.ConfigPath,
		Papel:             req.Papel,
		Complexidade:      req.Complexidade,
		Risco:             req.Risco,
		Onda:              opcional(req.Onda),
		Projeto:           opcional(req.Projeto),
		US:                opcional(req.US),
		Base:              opcional(req.Base),
		SHA:               opcional(req.SHA),
		EscopoAutorizacao: opcional(strings.TrimSpace(req.EscopoAutorizacao)),
		EscolhaAvulsa:     opcional(strings.TrimSpace(req.EscolhaAvulsa)),
		Autorizados:       opcional(strings.TrimSpace(req.Autorizados)),
		RevisorAtivo:      opcional(strings.TrimSpace(req.RevisorAtivo)),
		ExecutorModelos:   req.ExecutorModelos,
		ExecutorFamilias:  req.ExecutorFamilias,
		CotasEsgotadas:    req.CotasEsgotadas,
		Indisponiveis:     req.Indisponiveis,
	}
	if req.Rodada > 0 {
		opts.Rodada = &req.Rodada
	}
	if !req.SomenteLeitura {
		opts.SaidaPath = strings.TrimSpace(req.SaidaPath)
	}
	resp, rc := alias.Selecionar(opts)
	raw, err := json.Marshal(resp)
	if err != nil {
		return central.ContratoDespacho{}, nil, err
	}
	// Sem candidato é um resultado de domínio tratado pela transição.
	if rc != alias.ExitOK && rc != alias.ExitIndisponivel {
		if motivo, ok := resp["erro"].(string); ok {
			return central.ContratoDespacho{}, raw, fmt.Errorf("seleção de alias: %s", motivo)
		}
		return central.ContratoDespacho{}, raw, fmt.Errorf("seleção de alias: %v", resp["status"])
	}
	c, err := central.ParseContratoDespacho(raw)
	return c, raw, err
}

func (s ExecSeletor) Selecionar(ctx context.Context, req PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	if err := ctx.Err(); err != nil {
		return central.ContratoDespacho{}, nil, err
	}
	if s.ScriptPath == "" {
		return selecionarNativo(req)
	}
	sc := s.ScriptPath
	if !filepath.IsAbs(sc) {
		return central.ContratoDespacho{}, nil, &output.Error{Code: "script_indisponivel", Cause: "--seletor exige caminho absoluto", Exit: output.ExitUsage}
	}
	args := []string{"--config", req.ConfigPath, "--papel", req.Papel}
	if req.Onda != "" {
		args = append(args, "--onda", req.Onda)
	}
	if req.Projeto != "" {
		args = append(args, "--projeto", req.Projeto)
	}
	if req.US != "" {
		args = append(args, "--us", req.US)
	}
	if req.Rodada > 0 {
		args = append(args, "--rodada", strconv.Itoa(req.Rodada))
	}
	if req.Base != "" {
		args = append(args, "--base", req.Base)
	}
	if req.SHA != "" {
		args = append(args, "--sha", req.SHA)
	}
	if req.Risco != "" {
		args = append(args, "--risco", req.Risco)
	}
	if req.Complexidade != "" {
		args = append(args, "--complexidade", req.Complexidade)
	}
	if strings.TrimSpace(req.EscopoAutorizacao) != "" {
		args = append(args, "--escopo-autorizacao", strings.TrimSpace(req.EscopoAutorizacao))
	}
	if strings.TrimSpace(req.EscolhaAvulsa) != "" {
		args = append(args, "--escolha-avulsa", strings.TrimSpace(req.EscolhaAvulsa))
	}
	if strings.TrimSpace(req.Autorizados) != "" {
		args = append(args, "--autorizados", strings.TrimSpace(req.Autorizados))
	}
	if strings.TrimSpace(req.RevisorAtivo) != "" {
		args = append(args, "--revisor-ativo", strings.TrimSpace(req.RevisorAtivo))
	}
	for _, m := range req.ExecutorModelos {
		args = append(args, "--executor-modelo", m)
	}
	for _, f := range req.ExecutorFamilias {
		args = append(args, "--executor-familia", f)
	}
	for _, c := range req.CotasEsgotadas {
		args = append(args, "--cota-esgotada", c)
	}
	for _, ind := range req.Indisponiveis {
		args = append(args, "--indisponivel", ind)
	}
	if !req.SomenteLeitura && strings.TrimSpace(req.SaidaPath) != "" {
		args = append(args, "--saida", strings.TrimSpace(req.SaidaPath))
	}
	out, err := exec.CommandContext(ctx, sc, args...).CombinedOutput()
	raw := ultimaLinhaJSON(out)
	if len(raw) == 0 || raw[0] != '{' {
		return central.ContratoDespacho{}, nil, fmt.Errorf("selecionar-alias.py não retornou JSON válido: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	c, perr := central.ParseContratoDespacho(raw)
	if perr != nil {
		return central.ContratoDespacho{}, raw, perr
	}
	return c, raw, nil
}

// ExecValidadorRelatorio valida o relatório em Go ou por script explícito e confere a estabilidade do arquivo.
type ExecValidadorRelatorio struct {
	ScriptPath string
}

var (
	reVereditoRel = regexp.MustCompile(`(?im)^\s*[-*]?\s*(?:\*\*)?(?:veredito|resultado)(?:\*\*)?\s*[:=-]\s*([a-zA-ZÀ-ÿ_-]+)`)
	reCausaRel    = regexp.MustCompile(`(?im)^\s*[-*]?\s*(?:\*\*)?causa(?:\s+de\s+retorno)?(?:\*\*)?\s*[:=-]\s*([a-zA-Z0-9_-]+)`)
	reAchadosRel  = regexp.MustCompile(`(?im)^\s*[-*]?\s*(?:\*\*)?achados(?:\*\*)?\s*[:=-]\s*(.+)$`)
)

func (v ExecValidadorRelatorio) Validar(ctx context.Context, arquivo, repo, prURL, sha string, rodada int, inicioEpoch int64) (RelatorioValidado, error) {
	infoArq, statErr := os.Stat(arquivo)
	if statErr != nil {
		return RelatorioValidado{}, &output.Error{Code: "relatorio_ausente", Cause: fmt.Sprintf("não acessei relatório %q: %v", arquivo, statErr), Exit: output.ExitConflict}
	}
	if !infoArq.Mode().IsRegular() {
		return RelatorioValidado{}, erroConflito("relatorio_invalido", "o relatório precisa ser um arquivo regular", "")
	}
	dados, err := os.ReadFile(arquivo)
	if err != nil {
		return RelatorioValidado{}, &output.Error{Code: "relatorio_ausente", Cause: fmt.Sprintf("não li relatório %q: %v", arquivo, err), Exit: output.ExitConflict}
	}
	sum := sha256.Sum256(dados)
	hashHex := hex.EncodeToString(sum[:])

	if err := ctx.Err(); err != nil {
		return RelatorioValidado{}, err
	}
	var parsed relatorio.Resultado
	if v.ScriptPath == "" {
		parsed, _ = relatorio.Validar(relatorio.Opcoes{Arquivo: arquivo, Repo: repo, PR: prURL, SHA: sha, Rodada: rodada, InicioEpoch: inicioEpoch})
	} else {
		parsed, err = v.validarExterno(ctx, arquivo, repo, prURL, sha, rodada, inicioEpoch)
		if err != nil {
			return RelatorioValidado{}, err
		}
	}
	// Reconfere que o arquivo não foi substituído entre leitura e validação!
	dadosDepois, err2 := os.ReadFile(arquivo)
	if err2 != nil {
		return RelatorioValidado{}, &output.Error{Code: "relatorio_alterado", Cause: "relatório desapareceu durante a validação", Exit: output.ExitConflict}
	}
	sumDepois := sha256.Sum256(dadosDepois)
	if sumDepois != sum {
		return RelatorioValidado{}, &output.Error{Code: "relatorio_alterado", Cause: "relatório foi substituído durante a validação", Exit: output.ExitConflict}
	}

	var rodObs int
	var shaObs string
	verObs := 1
	if parsed.RodadaEncontrada != nil {
		rodObs = *parsed.RodadaEncontrada
	}
	if parsed.SHAEncontrado != nil {
		shaObs = strings.ToLower(strings.TrimSpace(*parsed.SHAEncontrado))
	}
	if parsed.VersaoEncontrada != nil && *parsed.VersaoEncontrada > 0 {
		verObs = *parsed.VersaoEncontrada
	}
	res := RelatorioValidado{
		Valido:        parsed.Valido,
		Arquivo:       arquivo,
		HashSHA256:    hashHex,
		Rodada:        rodObs,
		PRURL:         prURL,
		SHA:           shaObs,
		VersaoEntrega: verObs,
		Motivo:        parsed.Motivo,
		// S5: usa o mtime real do arquivo (disponibilidade real), nunca time.Now() na leitura.
		ObservadoEm: infoArq.ModTime().UTC().Format(time.RFC3339),
	}
	texto := string(dados)
	if m := reVereditoRel.FindStringSubmatch(texto); len(m) == 2 {
		res.Veredito = strings.ToLower(strings.TrimSpace(m[1]))
	}
	if m := reCausaRel.FindStringSubmatch(texto); len(m) == 2 {
		res.CausaRetorno = strings.ToLower(strings.TrimSpace(m[1]))
	}
	if m := reAchadosRel.FindStringSubmatch(texto); len(m) == 2 {
		if ach, aerr := central.ParseAchados(strings.TrimSpace(m[1])); aerr == nil {
			res.Achados = ach
		}
	}
	// S2 (R5/R6 da #149): o parecer de revisão vem do mesmo extrator que o acompanhamento usa
	// (central.ExtrairParecerRevisao). "Veredito: com achados" chega como devolvida, com todas as
	// linhas de contagem conferidas entre si. Qualquer defeito do parecer — inclusive
	// "veredito_ausente" (ex.: "Resultado: aprovada parcialmente" sem veredito canônico) — fica em
	// ParecerErro e a transição de revisão o recusa, mesmo com flag --veredito explícita.
	// Demais etapas (implementacao, "Resultado: entregue") ignoram ParecerErro e mantêm a leitura
	// alternativa acima.
	switch parecer := central.ExtrairParecerRevisao(texto); parecer.Erro {
	case "":
		res.Veredito = parecer.Veredito
		res.Achados = parecer.Achados
		if parecer.Causa != "" {
			res.CausaRetorno = parecer.Causa
		}
	default:
		res.ParecerErro = parecer.Erro
	}
	if !res.Valido {
		mot := res.Motivo
		if mot == "" {
			mot = "relatório recusado pelo validador"
		}
		return res, &output.Error{Code: "relatorio_invalido", Cause: mot, Exit: output.ExitConflict}
	}
	return res, nil
}

func (v ExecValidadorRelatorio) validarExterno(ctx context.Context, arquivo, repo, prURL, sha string, rodada int, inicioEpoch int64) (relatorio.Resultado, error) {
	sc := v.ScriptPath
	if !filepath.IsAbs(sc) {
		return relatorio.Resultado{}, &output.Error{Code: "script_indisponivel", Cause: "--validador-relatorio exige caminho absoluto", Exit: output.ExitUsage}
	}
	args := []string{"--arquivo", arquivo}
	if repo != "" {
		args = append(args, "--repo", repo)
	}
	if prURL != "" {
		args = append(args, "--pr", prURL)
	}
	if sha != "" {
		args = append(args, "--sha", sha)
	}
	if rodada > 0 {
		args = append(args, "--rodada", strconv.Itoa(rodada))
	}
	if inicioEpoch > 0 {
		args = append(args, "--inicio-epoch", strconv.FormatInt(inicioEpoch, 10))
	}
	out, runErr := exec.CommandContext(ctx, sc, args...).CombinedOutput()
	if ctx.Err() != nil {
		return relatorio.Resultado{}, ctx.Err()
	}
	if runErr != nil && len(out) == 0 {
		return relatorio.Resultado{}, &output.Error{Code: "script_indisponivel", Cause: runErr.Error(), Exit: output.ExitUsage}
	}
	var parsed struct {
		relatorio.Resultado
		Rodada        int    `json:"rodada"`
		SHA           string `json:"sha"`
		VersaoEntrega int    `json:"versao_entrega"`
	}
	if err := json.Unmarshal(ultimaLinhaJSON(out), &parsed); err != nil {
		return relatorio.Resultado{}, &output.Error{Code: "relatorio_invalido", Cause: fmt.Sprintf("validador externo retornou saída ilegível: %v", err), Exit: output.ExitConflict}
	}
	if parsed.RodadaEncontrada == nil || *parsed.RodadaEncontrada <= 0 {
		parsed.RodadaEncontrada = &parsed.Rodada
	}
	if parsed.SHAEncontrado == nil || strings.TrimSpace(*parsed.SHAEncontrado) == "" {
		parsed.SHAEncontrado = &parsed.SHA
	}
	if parsed.VersaoEncontrada == nil || *parsed.VersaoEncontrada <= 0 {
		parsed.VersaoEncontrada = &parsed.VersaoEntrega
	}
	parsed.Valido = parsed.Valido && runErr == nil
	return parsed.Resultado, nil
}

// Helper para erros estruturados de conflito no pacote despacho.
func erroConflito(codigo, causa, recovery string) error {
	return &output.Error{Code: codigo, Cause: causa, Recovery: recovery, Exit: output.ExitConflict}
}

func erroUso(causa, recovery string) error {
	return &output.Error{Code: "uso", Cause: causa, Recovery: recovery, Exit: output.ExitUsage}
}

func eConflito(err error, codigo string) bool {
	var oe *output.Error
	return errors.As(err, &oe) && oe.Code == codigo
}

// ExtrairModeloDoPane procura o modelo ATIVO inequívoco na região ativa do pane (B3 / C7 R11).
// Delega a ExtrairObservacaoDoPane (sem copiar o contrato, sem aceitar por prefixo e sem
// ressuscitar linhas antigas quando o rodapé atual for inválido ou ambíguo).
func ExtrairModeloDoPane(textoVisivel string) string {
	obs := ExtrairObservacaoDoPane(textoVisivel, OpcoesObservacaoPane{})
	if obs.Estado != ObsModeloValida {
		return ""
	}
	return obs.Modelo
}

// validarOciosidadeProdutor verifica de forma unificada (B6) se as observações de estado e filhos
// pertencem ao MESMO agente, MESMO pane e MESMA sessão (quando informados), sem erro e sem filhos ativos.
func validarOciosidadeProdutor(est EstadoAgenteHerdr, filhos FilhosAgenteHerdr, agenteEsperado, paneEsperado, sessaoEsperada string) (bool, string) {
	if est.Sinal == "erro" || est.Estado == "erro" {
		return false, "estado_com_erro"
	}
	if est.Estado != "done" && est.Estado != "idle" && est.Estado != "sumiu" {
		return false, "agente_nao_ocioso"
	}
	if filhos.Sinal == "erro" || (filhos.Sinal != "" && filhos.Sinal != "sem_filhos") {
		return false, "filhos_sinal_invalido"
	}
	if len(filhos.Filhos) > 0 {
		return false, "agente_com_filhos_ativos"
	}
	if agenteEsperado != "" {
		if est.Agente != "" && est.Agente != agenteEsperado {
			return false, "estado_agente_divergente"
		}
		if filhos.Agente != "" && filhos.Agente != agenteEsperado {
			return false, "filhos_agente_divergente"
		}
	}
	if est.Pane != "" && filhos.Pane != "" && est.Pane != filhos.Pane {
		return false, "filhos_pane_divergente"
	}
	if paneEsperado != "" {
		if est.Pane != "" && est.Pane != paneEsperado {
			return false, "estado_pane_divergente"
		}
		if filhos.Pane != "" && filhos.Pane != paneEsperado {
			return false, "filhos_pane_divergente"
		}
	}
	// B6 (R5): com sessão vinculada à tentativa produtora, a observação precisa repeti-la. Sessão
	// diferente ou ausente não comprova o término da original (só "sumiu" sem sessão relatada
	// comprova que o agente da tentativa encerrou).
	if sessaoEsperada != "" {
		if est.Sessao != "" && est.Sessao != sessaoEsperada {
			return false, "sessao_divergente"
		}
		if est.Sessao == "" && est.Estado != "sumiu" {
			return false, "sessao_nao_confirmada"
		}
	}
	return true, ""
}

// ExecForja consulta PR/MR e retira Draft via gh/glab por caminho absoluto (B7).
// Nunca executa merge em main.
type ExecForja struct {
	Ferramentas enriquecer.Ferramentas
}

func (f ExecForja) ConsultarPR(ctx context.Context, prURL string) (EstadoPRForja, error) {
	u := strings.TrimSpace(prURL)
	if u == "" {
		return EstadoPRForja{}, erroUso("pr_url vazia", "")
	}
	if strings.Contains(strings.ToLower(u), "github.com") {
		bin, err := f.Ferramentas.Caminho("gh")
		if err != nil {
			return EstadoPRForja{}, erroConflito("forja_indisponivel", err.Error(), "verifique gh no ambiente")
		}
		out, err := exec.CommandContext(ctx, bin, "pr", "view", u, "--json", "headRefOid,baseRefName,isDraft,state,statusCheckRollup").CombinedOutput()
		if err != nil {
			return EstadoPRForja{}, erroConflito("forja_indisponivel", fmt.Sprintf("gh pr view falhou: %v (%s)", err, strings.TrimSpace(string(out))), "")
		}
		var ghResp struct {
			HeadRefOid        string `json:"headRefOid"`
			BaseRefName       string `json:"baseRefName"`
			IsDraft           bool   `json:"isDraft"`
			State             string `json:"state"`
			StatusCheckRollup []struct {
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				State      string `json:"state"`
			} `json:"statusCheckRollup"`
		}
		if err := json.Unmarshal(out, &ghResp); err != nil {
			return EstadoPRForja{}, erroConflito("forja_invalida", fmt.Sprintf("gh pr view JSON inválido: %v", err), "")
		}
		// B7: exige ao menos um check pertinente com SUCCESS e nenhum check pendente, falho ou cancelado.
		// Apenas SKIPPED ou NEUTRAL sem nenhum SUCCESS NÃO comprova CI verde!
		ciVerde := len(ghResp.StatusCheckRollup) > 0
		sucessos := 0
		for _, c := range ghResp.StatusCheckRollup {
			st := strings.ToUpper(strings.TrimSpace(c.Status))
			conc := strings.ToUpper(strings.TrimSpace(c.Conclusion))
			cState := strings.ToUpper(strings.TrimSpace(c.State))
			if cState != "" {
				if cState == "SUCCESS" {
					sucessos++
				} else {
					ciVerde = false
				}
				continue
			}
			if st != "COMPLETED" {
				ciVerde = false
				continue
			}
			switch conc {
			case "SUCCESS":
				sucessos++
			case "SKIPPED", "NEUTRAL":
				// Permitido apenas quando acompanhado por ao menos um check SUCCESS.
			default:
				ciVerde = false
			}
		}
		if sucessos == 0 {
			ciVerde = false
		}
		head := strings.ToLower(strings.TrimSpace(ghResp.HeadRefOid))
		return EstadoPRForja{
			PRURL:       u,
			HeadSHA:     head,
			BaseBranch:  strings.TrimSpace(ghResp.BaseRefName),
			Draft:       ghResp.IsDraft,
			Estado:      strings.ToLower(strings.TrimSpace(ghResp.State)),
			CIVerde:     ciVerde,
			CISHA:       head,
			ObservadoEm: time.Now().UTC().Format(time.RFC3339),
		}, nil
	}
	bin, err := f.Ferramentas.Caminho("glab")
	if err != nil {
		return EstadoPRForja{}, erroConflito("forja_indisponivel", err.Error(), "verifique glab no ambiente")
	}
	out, err := exec.CommandContext(ctx, bin, "mr", "view", u, "--output", "json").CombinedOutput()
	if err != nil {
		return EstadoPRForja{}, erroConflito("forja_indisponivel", fmt.Sprintf("glab mr view falhou: %v (%s)", err, strings.TrimSpace(string(out))), "")
	}
	var glResp struct {
		SHA          string `json:"sha"`
		TargetBranch string `json:"target_branch"`
		Draft        bool   `json:"draft"`
		State        string `json:"state"`
		HeadPipeline *struct {
			SHA    string `json:"sha"`
			Status string `json:"status"`
		} `json:"head_pipeline"`
	}
	if err := json.Unmarshal(out, &glResp); err != nil {
		return EstadoPRForja{}, erroConflito("forja_invalida", fmt.Sprintf("glab mr view JSON inválido: %v", err), "")
	}
	head := strings.ToLower(strings.TrimSpace(glResp.SHA))
	ciSHA := ""
	ciVerde := false
	if glResp.HeadPipeline != nil {
		ciSHA = strings.ToLower(strings.TrimSpace(glResp.HeadPipeline.SHA))
		ciVerde = strings.EqualFold(glResp.HeadPipeline.Status, "success") && strings.EqualFold(ciSHA, head)
	}
	est := strings.ToLower(strings.TrimSpace(glResp.State))
	if est == "opened" {
		est = "open"
	}
	return EstadoPRForja{
		PRURL:       u,
		HeadSHA:     head,
		BaseBranch:  strings.TrimSpace(glResp.TargetBranch),
		Draft:       glResp.Draft,
		Estado:      est,
		CIVerde:     ciVerde,
		CISHA:       ciSHA,
		ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (f ExecForja) TirarDraft(ctx context.Context, prURL, shaEsperado string) error {
	// B7: Reconfere head, estado aberto e CI íntegra no SHA atual ANTES de retirar Draft!
	antes, err := f.ConsultarPR(ctx, prURL)
	if err != nil {
		return err
	}
	if antes.Estado != "open" || !strings.EqualFold(antes.HeadSHA, shaEsperado) {
		return erroConflito("sha_alterado", fmt.Sprintf("PR %s está %s no SHA %s (esperado open/%s)", prURL, antes.Estado, antes.HeadSHA, shaEsperado), "")
	}
	if !antes.CIVerde || !strings.EqualFold(antes.CISHA, shaEsperado) || (antes.ExigeSonar && !antes.SonarOK) {
		return erroConflito("ci_nao_verde_para_retirar_draft",
			fmt.Sprintf("CI da PR %s não está verde no SHA %s (ci_verde=%v ci_sha=%s)", prURL, shaEsperado, antes.CIVerde, antes.CISHA),
			"aguarde CI verde no SHA atual antes de retirar Draft")
	}
	if strings.Contains(strings.ToLower(prURL), "github.com") {
		bin, err := f.Ferramentas.Caminho("gh")
		if err != nil {
			return erroConflito("forja_indisponivel", err.Error(), "")
		}
		if out, err := exec.CommandContext(ctx, bin, "pr", "ready", prURL).CombinedOutput(); err != nil {
			return erroConflito("retirar_draft_falhou", fmt.Sprintf("gh pr ready falhou: %v (%s)", err, strings.TrimSpace(string(out))), "")
		}
		return nil
	}
	bin, err := f.Ferramentas.Caminho("glab")
	if err != nil {
		return erroConflito("forja_indisponivel", err.Error(), "")
	}
	if out, err := exec.CommandContext(ctx, bin, "mr", "update", prURL, "--ready").CombinedOutput(); err != nil {
		return erroConflito("retirar_draft_falhou", fmt.Sprintf("glab mr update --ready falhou: %v (%s)", err, strings.TrimSpace(string(out))), "")
	}
	return nil
}
