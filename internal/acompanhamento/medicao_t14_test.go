package acompanhamento_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// envIsoladoMinimo constrói um ambiente mínimo explícito sem herdar nenhuma variável ORQ_*,
// HERDR_SOCKET_PATH ou HOME real do processo (B8).
func envIsoladoMinimo(baseURL, token, stateDir, trabDir, tmpDir, homeDir string) []string {
	return []string{
		"PATH=/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin",
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		"ORQ_SERVIDOR_URL=" + baseURL,
		"ORQ_TOKEN_MAQUINA=" + token,
		"ORQ_STATE_DIR=" + stateDir,
		"ORQ_TRABALHO_DIR=" + trabDir,
		"ORQ_TMP_DIR=" + tmpDir,
		"ORQ_LIMPEZA_AUTOMATICA=0",
		"HERDR_SOCKET_PATH=" + filepath.Join(stateDir, "sem.sock"),
		"ORQ_HERDR_BIN=/nao/existe",
		"ORQ_GH_BIN=/nao/existe",
		"ORQ_GLAB_BIN=/nao/existe",
		"ORQ_GIT_BIN=/nao/existe",
		"ORQ_TAIGA_BIN=/nao/existe",
		"ORQ_DOCKER_BIN=/nao/existe",
	}
}

// envServidorIsolado constrói o ambiente mínimo explícito para um `orq servidor` descartável (B8).
func envServidorIsolado(bancoURL, emissor, clientID, segredo, urlPublica, homeDir, tmpDir string) []string {
	return []string{
		"PATH=/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin",
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		central.VarBanco + "=" + bancoURL,
		"ORQ_OIDC_EMISSOR=" + emissor,
		"ORQ_OIDC_CLIENT_ID=" + clientID,
		"ORQ_OIDC_CLIENT_SEGREDO=" + segredo,
		"ORQ_URL_PUBLICA=" + urlPublica,
	}
}

// executorCLIReal executa um binário `orq` real (ou comando top-level equivalente) gravando
// timestamps reais, exit code real, stdout/stderr reais e runas retornadas no transcript canônico.
type executorCLIReal struct {
	bin      string
	env      []string
	sessaoID string
	buf      bytes.Buffer
	seq      int
}

func (e *executorCLIReal) registrarChamada(fase, us, comando string, ini, fim time.Time, exitCode int, saidaTotal string) {
	e.seq++
	callID := fmt.Sprintf("cli-%d", e.seq)
	chars := utf8.RuneCountInString(saidaTotal)
	evCall := map[string]any{
		"evento":     "tool_call",
		"sessao_id":  e.sessaoID,
		"call_id":    callID,
		"inicio_em":  ini.Format(time.RFC3339Nano),
		"ferramenta": "shell",
		"comando":    comando,
		"fase":       fase,
		"papel":      "coordenador",
		"modelo":     "gemini-4-neon-medium",
		"esforco":    "medium",
		"ciclo":      1,
	}
	evRes := map[string]any{
		"evento":      "tool_result",
		"sessao_id":   e.sessaoID,
		"call_id":     callID,
		"fim_em":      fim.Format(time.RFC3339Nano),
		"exit_code":   exitCode,
		"is_error":    exitCode != 0,
		"saida":       saidaTotal,
		"chars_saida": chars,
		"fase":        fase,
		"papel":       "coordenador",
		"ciclo":       1,
	}
	if strings.TrimSpace(us) != "" {
		evCall["us"] = us
		evRes["us"] = us
	}
	for _, ev := range []map[string]any{evCall, evRes} {
		ln, _ := json.Marshal(ev)
		e.buf.Write(ln)
		e.buf.WriteByte('\n')
	}
}

func (e *executorCLIReal) rodar(t *testing.T, fase, us string, args ...string) ([]byte, []byte, int) {
	t.Helper()
	ini := time.Now().UTC()
	cmd := exec.Command(e.bin, args...)
	cmd.Env = e.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	fim := time.Now().UTC()

	exitCode := 0
	if err != nil {
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		} else {
			exitCode = 1
		}
	}
	saidaTotal := stdout.String()
	if stderr.Len() > 0 && exitCode != 0 {
		saidaTotal += "\n" + stderr.String()
	}
	e.registrarChamada(fase, us, "orq "+strings.Join(args, " "), ini, fim, exitCode, saidaTotal)
	return stdout.Bytes(), stderr.Bytes(), exitCode
}

func montarAmbienteCLI(t *testing.T, bin string) (srvURL string, st *central.Store, env []string, coord central.Coordenador, onda central.Onda, uss []refs.US) {
	t.Helper()
	ctx := context.Background()
	banco := pgteste.Novo(t)
	var err error
	st, err = central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ = apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario: %v", err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	tok, err := st.GerarTokenMaquina(ctxAna, ana.ID, "tok-t14")
	if err != nil {
		t.Fatalf("GerarTokenMaquina: %v", err)
	}

	env = envIsoladoMinimo(srvURL, tok.Token, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())

	coord, err = st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-t14", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 201}
	u2 := refs.US{Projeto: "orq", Ref: 202}
	u3 := refs.US{Projeto: "orq", Ref: 203}
	uss = []refs.US{u1, u2, u3}
	onda, err = st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Nome:   "t14onda",
		Titulo: "Cenário Controlado 3 US",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     uss,
		Deps:   [][2]refs.US{{u3, u1}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	_ = st.GravarCache(ctxAna, central.FonteHerdr, "", map[string]any{"panes": map[string]any{"w1:p1": map[string]any{"status": "idle"}}}, nil)
	for i, u := range uss {
		mrURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+i)
		_, _, _ = st.AdicionarMR(ctxAna, &coord, u, mrURL)
		_ = st.GravarMR(ctxAna, mrURL, central.ValorMR{Estado: "aberta", SHA: sha40A, Pipeline: "sucesso", Aprovacao: "pendente"}, nil)
		_, _ = st.AbrirPendencia(ctxAna, &coord, u, "duvida", "Pendência operacional "+u.Chave(), "w1:p2")
	}
	return srvURL, st, env, coord, onda, uss
}

func esperarSaudeHTTP(t *testing.T, url string, prazo time.Duration) {
	t.Helper()
	fim := time.Now().Add(prazo)
	for time.Now().Before(fim) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("servidor não respondeu 200 em %s dentro de %s", url, prazo)
}

// ============================================================================
// Ferramentas simuladas executáveis com diário externo independente (B7 R4)
// ============================================================================

type ferramentasSimuladasT14 struct {
	dir        string
	diarioPath string
	herdrBin   string
	forjaBin   string
	gitBin     string
	seletorBin string
	validador  string
}

func criarFerramentasSimuladasT14(t *testing.T) *ferramentasSimuladasT14 {
	t.Helper()
	dir := t.TempDir()
	diario := filepath.Join(dir, "diario-externo.jsonl")
	f := &ferramentasSimuladasT14{
		dir:        dir,
		diarioPath: diario,
		herdrBin:   filepath.Join(dir, "herdr-fake.sh"),
		forjaBin:   filepath.Join(dir, "gh-fake.sh"),
		gitBin:     filepath.Join(dir, "git-fake.sh"),
		seletorBin: filepath.Join(dir, "selecionar-alias-fake.sh"),
		validador:  filepath.Join(dir, "validar-relatorio-fake.py"),
	}
	logSnippet := `printf '{"servico":"%s","cmd":"%s","exit":%d}\n' "$SVC" "$*" "$RC" >> "` + diario + `"` + "\n"
	escrever := func(p, body string) {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatalf("escrever %s: %v", p, err)
		}
	}
	escrever(f.herdrBin, "#!/bin/sh\nSVC=herdr\nRC=0\n"+logSnippet+`echo '{"ok":true}'`+"\nexit $RC\n")
	escrever(f.forjaBin, "#!/bin/sh\nSVC=forja\nRC=0\n"+logSnippet+`echo '{"estado":"open","draft":true,"ci_verde":true,"sha":"`+sha40A+`"}'`+"\nexit $RC\n")
	escrever(f.gitBin, "#!/bin/sh\nSVC=git\nRC=0\n"+logSnippet+`echo "`+sha40A+`"`+"\nexit $RC\n")
	escrever(f.seletorBin, "#!/bin/sh\nSVC=seletor\nRC=0\n"+logSnippet+`echo '{"status":"selecionado"}'`+"\nexit $RC\n")
	escrever(f.validador, `#!/usr/bin/env python3
import json, pathlib, re, sys
args = sys.argv[1:]
def arg(flag):
    if flag in args:
        i = args.index(flag)
        if i + 1 < len(args):
            return args[i + 1]
    return ""
arq = arg("--arquivo")
sha_esp = arg("--sha")
pr_esp = arg("--pr")
rod_esp = int(arg("--rodada") or "0")
txt = pathlib.Path(arq).read_text(encoding="utf-8") if arq and pathlib.Path(arq).exists() else ""
m_rod = re.search(r"(?im)^Rodada:\s*(\d+)", txt)
rod = int(m_rod.group(1)) if m_rod else 0
m_sha = re.search(r"\b([0-9a-fA-F]{40})\b", txt)
sha = m_sha.group(1).lower() if m_sha else ""
m_pr = re.search(r"https?://[^\s|)>]+/(?:pull|merge_requests)/\d+", txt)
pr = m_pr.group(0) if m_pr else ""
valido = True
motivo = "ok"
if rod_esp > 0 and rod != rod_esp:
    valido, motivo = False, "rodada_divergente"
elif sha_esp and sha != sha_esp.lower():
    valido, motivo = False, "sha_divergente"
elif pr_esp and pr.lower() != pr_esp.lower():
    valido, motivo = False, "pr_divergente"
rc = 0 if valido else 1
with open(`+fmt.Sprintf("%q", diario)+`, "a", encoding="utf-8") as df:
    df.write(json.dumps({"servico": "validador", "cmd": " ".join(args), "exit": rc}) + "\n")
print(json.dumps({"valido": valido, "motivo": motivo, "sha_encontrado": sha, "rodada_encontrada": rod, "pr_encontrada": pr}))
sys.exit(rc)
`)
	return f
}

func (f *ferramentasSimuladasT14) contarDiarioExterno(t *testing.T) map[string]int64 {
	t.Helper()
	cont := map[string]int64{}
	raw, err := os.Open(f.diarioPath)
	if err != nil {
		t.Fatalf("ler diário externo %s: %v", f.diarioPath, err)
	}
	defer raw.Close()
	sc := bufio.NewScanner(raw)
	for sc.Scan() {
		var linha struct {
			Servico string `json:"servico"`
			Exit    int    `json:"exit"`
		}
		if json.Unmarshal(sc.Bytes(), &linha) == nil && linha.Servico != "" {
			cont[linha.Servico]++
			if linha.Exit != 0 {
				cont[linha.Servico+"_falhas"]++
			}
		}
	}
	return cont
}

// ============================================================================
// Adaptadores da #148 que executam os scripts reais com diário externo (B7 R4)
// ============================================================================

type herdrExecT14 struct {
	mu      sync.Mutex
	bin     string
	seqPane int
	agentes map[string]despacho.HerdrAgent
}

func (h *herdrExecT14) invocar(ctx context.Context, args ...string) {
	_ = exec.CommandContext(ctx, h.bin, args...).Run()
}
func (h *herdrExecT14) Snapshot(ctx context.Context) (despacho.HerdrSnapshot, error) {
	h.invocar(ctx, "api", "snapshot")
	h.mu.Lock()
	defer h.mu.Unlock()
	snap := despacho.HerdrSnapshot{
		Workspaces: []despacho.HerdrWorkspace{{ID: "ws-t14", Label: "t14"}},
		Tabs:       []despacho.HerdrTab{{ID: "tab-1", WorkspaceID: "ws-t14", Label: "t14"}},
		Panes:      []despacho.HerdrPane{{ID: "w1:p1", WorkspaceID: "ws-t14", TabID: "tab-1", Label: "coord"}},
	}
	for _, ag := range h.agentes {
		snap.Agents = append(snap.Agents, ag)
		snap.Panes = append(snap.Panes, despacho.HerdrPane{ID: ag.PaneID, WorkspaceID: "ws-t14", TabID: "tab-1", Label: ag.Name})
	}
	return snap, nil
}
func (h *herdrExecT14) CriarTab(ctx context.Context, workspaceID, cwd, label string, env map[string]string) (string, string, error) {
	h.invocar(ctx, "tab", "create", label)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seqPane++
	return fmt.Sprintf("tab-%d", h.seqPane), fmt.Sprintf("w1:p%d", 10+h.seqPane), nil
}
func (h *herdrExecT14) DividirPane(ctx context.Context, paneID, direction, cwd string, env map[string]string) (string, error) {
	h.invocar(ctx, "pane", "split", paneID)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seqPane++
	return fmt.Sprintf("w1:p%d", 10+h.seqPane), nil
}
func (h *herdrExecT14) RenomearPane(ctx context.Context, paneID, rotulo string) error {
	h.invocar(ctx, "pane", "rename", paneID, rotulo)
	return nil
}
func (h *herdrExecT14) LerPaneVisivel(ctx context.Context, agente string) (string, error) {
	h.invocar(ctx, "pane", "read", agente)
	return "worker ativo", nil
}
func (h *herdrExecT14) SuportaSessao(ctx context.Context) (bool, error) {
	h.invocar(ctx, "version")
	return true, nil
}
func (h *herdrExecT14) StartAgente(ctx context.Context, kind, nome, pane string, args []string) (despacho.ResultadoStartHerdr, error) {
	h.invocar(ctx, "agent", "start", nome, pane)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agentes == nil {
		h.agentes = map[string]despacho.HerdrAgent{}
	}
	sess := "sess-" + nome + "-" + pane
	h.agentes[nome] = despacho.HerdrAgent{Name: nome, PaneID: pane, WorkspaceID: "ws-t14", Kind: kind, Status: "idle", SessionID: sess}
	var res despacho.ResultadoStartHerdr
	res.Sinal = "ok"
	res.Resultados = append(res.Resultados, struct {
		Nome     string `json:"nome"`
		Pane     string `json:"pane"`
		OK       bool   `json:"ok"`
		Codigo   string `json:"codigo"`
		Mensagem string `json:"mensagem"`
	}{Nome: nome, Pane: pane, OK: true})
	return res, nil
}
func (h *herdrExecT14) EstadoAgente(ctx context.Context, agente string) (despacho.EstadoAgenteHerdr, error) {
	h.invocar(ctx, "agent", "get", agente)
	h.mu.Lock()
	defer h.mu.Unlock()
	ag, ok := h.agentes[agente]
	if !ok {
		return despacho.EstadoAgenteHerdr{Sinal: "sumiu", Agente: agente, Estado: "sumiu"}, nil
	}
	return despacho.EstadoAgenteHerdr{Sinal: ag.Status, Agente: agente, Estado: ag.Status, Pane: ag.PaneID, Sessao: ag.SessionID}, nil
}
func (h *herdrExecT14) FilhosAgente(ctx context.Context, agente string) (despacho.FilhosAgenteHerdr, error) {
	h.invocar(ctx, "pane", "process-info", agente)
	return despacho.FilhosAgenteHerdr{Sinal: "sem_filhos", Agente: agente}, nil
}
func (h *herdrExecT14) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, timeoutMS int) (despacho.ResultadoPromptHerdr, error) {
	h.invocar(ctx, "agent", "prompt", agente)
	h.mu.Lock()
	defer h.mu.Unlock()
	ag := h.agentes[agente]
	ag.Status = "working"
	h.agentes[agente] = ag
	return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: agente, Estado: "working", Sessao: ag.SessionID}, nil
}
func (h *herdrExecT14) marcarDone(agente string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ag, ok := h.agentes[agente]; ok {
		ag.Status = "done"
		h.agentes[agente] = ag
	}
}

type gitExecT14 struct {
	bin string
	sha string
}

func (g *gitExecT14) HeadAtual(ctx context.Context, dir string) (string, string, error) {
	_ = exec.CommandContext(ctx, g.bin, "rev-parse", "HEAD").Run()
	return g.sha, "TG-201", nil
}
func (g *gitExecT14) PrepararWorktree(ctx context.Context, repo, worktree, branch, base string) (despacho.WorktreeInfo, error) {
	_ = exec.CommandContext(ctx, g.bin, "worktree", "add", worktree, branch).Run()
	return despacho.WorktreeInfo{Repo: repo, Worktree: worktree, Branch: branch, HeadSHA: g.sha}, nil
}
func (g *gitExecT14) ConfiarHooksCodex(ctx context.Context, worktree string) error {
	_ = exec.CommandContext(ctx, g.bin, "config", "hooks").Run()
	return nil
}

type forjaExecT14 struct {
	bin string
	sha string
}

func (f *forjaExecT14) ConsultarPR(ctx context.Context, prURL string) (despacho.EstadoPRForja, error) {
	_ = exec.CommandContext(ctx, f.bin, "pr", "view", prURL).Run()
	return despacho.EstadoPRForja{
		PRURL: prURL, HeadSHA: f.sha, BaseBranch: "main", Draft: true, Estado: "open",
		CIVerde: true, CISHA: f.sha, SonarOK: true, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}
func (f *forjaExecT14) TirarDraft(ctx context.Context, prURL, shaEsperado string) error {
	_ = exec.CommandContext(ctx, f.bin, "pr", "ready", prURL).Run()
	return nil
}

type seletorExecT14 struct {
	bin            string
	forcarMesmaFam bool
	familiaExec    string
	familiaRevisor string
}

func (s *seletorExecT14) Selecionar(ctx context.Context, req despacho.PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	_ = exec.CommandContext(ctx, s.bin, "--papel", req.Papel, "--us", req.US).Run()
	fam := s.familiaExec
	alias := "implementacao-padrao"
	harness := "agy"
	modelo := "gemini-4-neon-medium"
	if req.Papel == "revisao" {
		if s.forcarMesmaFam {
			fam = s.familiaExec
		} else {
			fam = s.familiaRevisor
			alias = "revisao-padrao"
			harness = "codex"
			modelo = "gpt-6.3-astra"
		}
	}
	execFam := s.familiaExec
	var execFams []string
	var execFamPtr *string
	if req.Papel == "revisao" {
		execFamPtr = &execFam
		execFams = []string{execFam}
	}
	c := central.ContratoDespacho{
		VersaoContrato:   "1.0",
		Politica:         "separacao-familias-v1",
		HashPolitica:     "sha256:" + hashHex("politica-t14"),
		Status:           "selecionado",
		Acao:             "selecionar",
		Onda:             req.Onda,
		Projeto:          req.Projeto,
		US:               req.US,
		Papel:            req.Papel,
		Rodada:           req.Rodada,
		Base:             req.Base,
		SHA:              req.SHA,
		ExecutorFamilia:  execFamPtr,
		ExecutorFamilias: execFams,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo: "mr-pronta",
		},
		Escolhido: &central.ModeloContrato{
			Alias: alias, Harness: harness, Modelo: modelo, Esforco: "medium", Familia: fam,
		},
	}
	raw, _ := json.Marshal(c)
	return c, raw, nil
}

// validadorExecT14 usa o verdadeiro ValidadorScriptRelatorio sobre o script executável real
// (com diário externo e extração canônica S2 compartilhada com a Store).
type validadorExecT14 struct {
	script string
}

func (v *validadorExecT14) Validar(ctx context.Context, arquivo, repo, prURL, sha string, rodada int, inicioEpoch int64) (despacho.RelatorioValidado, error) {
	papel := "implementacao"
	if strings.Contains(arquivo, string(filepath.Separator)+"revisao"+string(filepath.Separator)) {
		papel = "revisao"
	}
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: v.script}
	res, err := val.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{
		Arquivo: arquivo, SHAEsperado: sha, Rodada: rodada, Papel: papel, InicioEpoch: inicioEpoch, PREsperada: prURL,
	})
	if err != nil {
		return despacho.RelatorioValidado{Valido: false, Motivo: err.Error()}, err
	}
	var ach *central.AchadosRevisao
	if res.AchadosBloqueantes != nil && res.AchadosSerios != nil {
		men := 0
		if res.AchadosMenores != nil {
			men = *res.AchadosMenores
		}
		ach = &central.AchadosRevisao{Bloqueante: *res.AchadosBloqueantes, Serio: *res.AchadosSerios, Menor: men}
	}
	ver := res.Veredito
	if papel == "implementacao" && ver == "" {
		ver = "entregue"
	}
	return despacho.RelatorioValidado{
		Valido: res.Valido, Motivo: res.Motivo, Arquivo: arquivo, HashSHA256: res.SHA256,
		SHA: res.SHAEncontrado, Rodada: res.RodadaEncontrada, PRURL: res.PRURL, VersaoEntrega: 1,
		Veredito: ver, Achados: ach, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// ============================================================================
// T14 — Comparação equivalente ponta a ponta (#146–#149) com diário externo
// ============================================================================
func TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS(t *testing.T) {
	ctx := context.Background()

	// 1. Preservação da base versionada da #146 (entradas históricas permanecem inconclusivas).
	basePath := filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json")
	arqBase, err := consumo.CarregarLinhaDeBase(basePath)
	if err != nil {
		t.Fatalf("CarregarLinhaDeBase: %v", err)
	}
	for _, idHist := range []string{"onda-434-inicial", "onda-435-inicial", "onda-436-despacho-inicial"} {
		ent, err := arqBase.BuscarEntrada(idHist)
		if err != nil {
			t.Fatalf("entrada histórica %s ausente: %v", idHist, err)
		}
		compHist := central.CompararConsumo(central.RecorteBaseConsumo{
			Identificador: "cand-149", Escopo: ent.Recorte.Escopo, AutorizacaoAte: "mr-pronta",
			US: []string{"orq/201", "orq/202", "orq/203"}, Fases: []string{"despacho", "espera", "revisao"},
			CoberturaMinimaOK: true,
		}, ent.Recorte, central.ResumoConsumo{InvocacoesCoordenador: 10}, ent.Resumo)
		if compHist.Status != "inconclusiva" {
			t.Fatalf("comparação com base histórica %s deveria permanecer inconclusiva, veio %s", idHist, compHist.Status)
		}
	}

	binDir := t.TempDir()
	binV19 := filepath.Join(binDir, "orq-v19")
	if out, err := exec.Command("go", "build", "-o", binV19, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
	}

	binV15 := strings.TrimSpace(os.Getenv("ORQ_TEST_BIN_V15"))
	usouBinarioV15 := false
	if binV15 != "" {
		if _, err := os.Stat(binV15); err == nil {
			usouBinarioV15 = true
		}
	}

	// ========================================================================
	// 2. FLUXO DE REFERÊNCIA (orq-v15 real com etapas manuais equivalentes,
	//    diário externo independente e 3 revisões independentes validadas)
	// ========================================================================
	ferrRef := criarFerramentasSimuladasT14(t)
	var cliRef *executorCLIReal
	var relRef central.RelatorioConsumo
	esperadosUS := []refs.US{{Projeto: "orq", Ref: 201}, {Projeto: "orq", Ref: 202}, {Projeto: "orq", Ref: 203}}

	{
		var bancoRefAgg string
		var stRefAgg *central.Store
		var coordRefAgg central.Coordenador
		var ondaRefAgg central.Onda
		var ctxRefAgg context.Context

		if usouBinarioV15 {
			bancoV15 := pgteste.Novo(t)
			prov := oidcfalso.Novo(t)
			ln, errL := net.Listen("tcp", "127.0.0.1:0")
			if errL != nil {
				t.Fatalf("porta livre v15: %v", errL)
			}
			addr := ln.Addr().String()
			_ = ln.Close()
			baseURL := "http://" + addr
			srvCmd := exec.Command(binV15, "servidor", "--escuta", addr)
			srvCmd.Env = envServidorIsolado(bancoV15, prov.Emissor(), oidcfalso.ClientID, oidcfalso.Segredo, baseURL, t.TempDir(), t.TempDir())
			if err := srvCmd.Start(); err != nil {
				t.Fatalf("iniciar servidor v15: %v", err)
			}
			t.Cleanup(func() {
				_ = srvCmd.Process.Kill()
				_ = srvCmd.Wait()
			})
			esperarSaudeHTTP(t, baseURL+"/api/v1/saude", 15*time.Second)

			tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
			envV15 := envIsoladoMinimo(baseURL, tokOIDC, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())
			cliRef = &executorCLIReal{bin: binV15, env: envV15, sessaoID: "sess-ref-v15-real"}

			cmdReg := exec.Command(binV15, "coord", "registrar", "coord-t14", "--projeto", "orq", "--pane", "w1:p1")
			cmdReg.Env = envV15
			if out, err := cmdReg.CombinedOutput(); err != nil {
				t.Fatalf("v15 coord registrar: %v (%s)", err, string(out))
			}
			cmdOnda := exec.Command(binV15, "--output", "json", "onda", "criar", "t14ref", "--nome", "t14ref",
				"--us", "orq/201,orq/202,orq/203", "--depende", "203:201", "--projeto", "orq", "--ate", "mr-pronta", "--ordem", "livre", "--coord", "coord-t14")
			cmdOnda.Env = envV15
			outO, errO := cmdOnda.CombinedOutput()
			if errO != nil {
				t.Fatalf("v15 onda criar: %v (%s)", errO, string(outO))
			}
			var oParsed struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(outO, &oParsed); err != nil || oParsed.ID <= 0 {
				t.Fatalf("v15 onda criar JSON inválido: %v (%s)", err, string(outO))
			}
			ondaV15ID := oParsed.ID
			for _, u := range esperadosUS {
				cP := exec.Command(binV15, "pend", "add", u.Chave(), "--tipo", "duvida", "Pendência "+u.Chave(), "--coord", "coord-t14")
				cP.Env = envV15
				if outP, errP := cP.CombinedOutput(); errP != nil {
					t.Fatalf("v15 pend add %s: %v (%s)", u.Chave(), errP, string(outP))
				}
			}
			errRespCh := make(chan error, 3)
			var wgV15 sync.WaitGroup
			wgV15.Add(1)
			go func() {
				defer wgV15.Done()
				for _, u := range esperadosUS {
					time.Sleep(150 * time.Millisecond)
					cR := exec.Command(binV15, "pend", "responder", u.Chave()+"#P1", "ok-local")
					cR.Env = envV15
					if outR, errR := cR.CombinedOutput(); errR != nil {
						errRespCh <- fmt.Errorf("v15 pend responder %s: %v (%s)", u.Chave(), errR, string(outR))
					}
				}
			}()

			// Despacho manual equivalente nas 3 US (v15): consultas + subprocessos reais de preparo/herdr/seletor.
			trabRef := t.TempDir()
			for idx, u := range esperadosUS {
				prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
				for _, args := range [][]string{
					{"--output", "json", "snapshot"},
					{"--output", "json", "onda", "ver", fmt.Sprint(ondaV15ID)},
					{"--output", "json", "onda", "proxima", fmt.Sprint(ondaV15ID)},
					{"--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaV15ID)},
				} {
					if _, errOut, rc := cliRef.rodar(t, "despacho", u.Chave(), args...); rc != 0 {
						t.Fatalf("v15 despacho %v rc=%d stderr=%s", args, rc, string(errOut))
					}
				}
				// Execução manual equivalente (git + seletor + herdr + validador) registrada no diário externo ref.
				iniSub := time.Now().UTC()
				_ = exec.CommandContext(ctx, ferrRef.seletorBin, "--papel", "implementacao", "--us", u.Chave()).Run()
				_ = exec.CommandContext(ctx, ferrRef.gitBin, "worktree", "add", trabRef, refs.Exibir(u.Ref)).Run()
				_ = exec.CommandContext(ctx, ferrRef.herdrBin, "agent", "start", fmt.Sprintf("tg-%d_executor", u.Ref)).Run()
				_ = exec.CommandContext(ctx, ferrRef.herdrBin, "agent", "prompt", fmt.Sprintf("tg-%d_executor", u.Ref)).Run()
				relImpl := filepath.Join(trabRef, refs.Exibir(u.Ref), "implementacao", "r1", "relatorio.md")
				_ = os.MkdirAll(filepath.Dir(relImpl), 0o755)
				_ = os.WriteFile(relImpl, []byte(fmt.Sprintf("# Impl %s\nRodada: 1\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
				if outV, errV := exec.CommandContext(ctx, "/usr/bin/python3", ferrRef.validador, "--arquivo", relImpl, "--sha", sha40A, "--pr", prURL, "--rodada", "1").CombinedOutput(); errV != nil {
					t.Fatalf("v15 validar impl %s: %v (%s)", u.Chave(), errV, string(outV))
				}
				cliRef.registrarChamada("despacho", u.Chave(), "scripts-despacho-manual "+u.Chave(), iniSub, time.Now().UTC(), 0, fmt.Sprintf(`{"us":%q,"pr":%q,"sha":%q}`, u.Chave(), prURL, sha40A))
			}

			// Espera por polling manual até 3/3 respostas reais confirmadas (escopo onda: us="").
			recebidasV15 := map[string]bool{}
			for prazo := time.Now().Add(8 * time.Second); len(recebidasV15) < 3 && time.Now().Before(prazo); {
				if _, errOut, rc := cliRef.rodar(t, "espera", "", "--output", "json", "snapshot"); rc != 0 {
					t.Fatalf("v15 espera snapshot rc=%d stderr=%s", rc, string(errOut))
				}
				outP, errOut, rc := cliRef.rodar(t, "espera", "", "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaV15ID))
				if rc != 0 {
					t.Fatalf("v15 espera pend list rc=%d stderr=%s", rc, string(errOut))
				}
				var respList []struct {
					US string `json:"us"`
				}
				if err := json.Unmarshal(outP, &respList); err != nil {
					t.Fatalf("v15 pend list JSON inválido: %v", err)
				}
				for _, item := range respList {
					if item.US != "" {
						recebidasV15[item.US] = true
					}
				}
				if len(recebidasV15) >= 3 {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
			wgV15.Wait()
			close(errRespCh)
			for errR := range errRespCh {
				t.Fatal(errR)
			}
			for _, u := range esperadosUS {
				if !recebidasV15[u.Chave()] {
					t.Fatalf("B7 v15: US %s ausente nas respostas recebidas", u.Chave())
				}
			}

			// Fase revisão independente manual equivalente nas 3 US (v15) + aplicação do parecer.
			for idx, u := range esperadosUS {
				prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
				iniRev := time.Now().UTC()
				_ = exec.CommandContext(ctx, ferrRef.seletorBin, "--papel", "revisao", "--us", u.Chave()).Run()
				_ = exec.CommandContext(ctx, ferrRef.herdrBin, "agent", "start", fmt.Sprintf("tg-%d_revisor", u.Ref)).Run()
				_ = exec.CommandContext(ctx, ferrRef.herdrBin, "agent", "prompt", fmt.Sprintf("tg-%d_revisor", u.Ref)).Run()
				_ = exec.CommandContext(ctx, ferrRef.forjaBin, "pr", "view", prURL).Run()
				relRev := filepath.Join(trabRef, refs.Exibir(u.Ref), "revisao", "r1", "relatorio.md")
				_ = os.MkdirAll(filepath.Dir(relRev), 0o755)
				_ = os.WriteFile(relRev, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
				valRev := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: ferrRef.validador}
				vr, errV := valRev.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{
					Arquivo: relRev, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao", PREsperada: prURL,
				})
				if errV != nil || !vr.Valido || vr.Veredito != "aprovada" {
					t.Fatalf("v15 validar revisao %s falhou: %+v err=%v", u.Chave(), vr, errV)
				}
				cliRef.registrarChamada("revisao", u.Chave(), "scripts-revisao-manual "+u.Chave(), iniRev, time.Now().UTC(), 0, fmt.Sprintf(`{"us":%q,"veredito":%q,"pr":%q,"sha":%q}`, u.Chave(), vr.Veredito, prURL, sha40A))
				if _, errOut, rc := cliRef.rodar(t, "revisao", u.Chave(), "--output", "json", "onda", "ver", fmt.Sprint(ondaV15ID)); rc != 0 {
					t.Fatalf("v15 revisao onda ver rc=%d stderr=%s", rc, string(errOut))
				}
			}

			bancoRefAgg = pgteste.Novo(t)
			stRefAgg, err = central.Open(ctx, bancoRefAgg)
			if err != nil {
				t.Fatalf("Open agg ref: %v", err)
			}
			t.Cleanup(func() { _ = stRefAgg.Close() })
			ctxRefAgg = ctx
			coordRefAgg, _ = stRefAgg.RegistrarCoord(ctxRefAgg, central.Registro{Nome: "agg-ref", Projeto: "orq", Pane: "w1:p1"})
			ondaRefAgg, _ = stRefAgg.CriarOnda(ctxRefAgg, coordRefAgg, central.NovaOnda{
				Nome: "t14ref", Titulo: "Ref", Ate: "mr-pronta", Ordem: "livre", US: esperadosUS, Deps: [][2]refs.US{{esperadosUS[2], esperadosUS[0]}},
			})
		} else {
			_, stRef, envRef, coordRef, ondaRef, ussRef := montarAmbienteCLI(t, binV19)
			anaRef, _ := stRef.GarantirUsuario(ctx, "ana", "Ana")
			ctxRefAgg = central.ComUsuario(ctx, anaRef)
			stRefAgg, coordRefAgg, ondaRefAgg = stRef, coordRef, ondaRef
			cliRef = &executorCLIReal{bin: binV19, env: envRef, sessaoID: "sess-ref-mesmo-binario-v19"}

			errRespCh := make(chan error, 3)
			var wgRef sync.WaitGroup
			wgRef.Add(1)
			go func() {
				defer wgRef.Done()
				for _, u := range ussRef {
					time.Sleep(150 * time.Millisecond)
					if _, err := stRef.ResponderPendencia(ctxRefAgg, &coordRef, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok-local", Por: "local"}); err != nil {
						errRespCh <- err
					}
				}
			}()
			trabRef := t.TempDir()
			for idx, u := range ussRef {
				prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
				for _, args := range [][]string{
					{"--output", "json", "snapshot"},
					{"--output", "json", "onda", "ver", fmt.Sprint(ondaRef.ID)},
					{"--output", "json", "onda", "proxima", fmt.Sprint(ondaRef.ID)},
					{"--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRef.ID)},
				} {
					if _, errOut, rc := cliRef.rodar(t, "despacho", u.Chave(), args...); rc != 0 {
						t.Fatalf("ref despacho %v rc=%d stderr=%s", args, rc, string(errOut))
					}
				}
				iniSub := time.Now().UTC()
				_ = exec.CommandContext(ctx, ferrRef.seletorBin, "--papel", "implementacao", "--us", u.Chave()).Run()
				_ = exec.CommandContext(ctx, ferrRef.gitBin, "worktree", "add", trabRef, refs.Exibir(u.Ref)).Run()
				_ = exec.CommandContext(ctx, ferrRef.herdrBin, "agent", "start", fmt.Sprintf("tg-%d_executor", u.Ref)).Run()
				cliRef.registrarChamada("despacho", u.Chave(), "scripts-despacho-manual "+u.Chave(), iniSub, time.Now().UTC(), 0, fmt.Sprintf(`{"us":%q,"pr":%q,"sha":%q}`, u.Chave(), prURL, sha40A))
			}
			recebidasRef := map[string]bool{}
			for prazo := time.Now().Add(8 * time.Second); len(recebidasRef) < 3 && time.Now().Before(prazo); {
				if _, errOut, rc := cliRef.rodar(t, "espera", "", "--output", "json", "snapshot"); rc != 0 {
					t.Fatalf("ref espera snapshot rc=%d stderr=%s", rc, string(errOut))
				}
				outP, errOut, rc := cliRef.rodar(t, "espera", "", "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRef.ID))
				if rc != 0 {
					t.Fatalf("ref espera pend list rc=%d stderr=%s", rc, string(errOut))
				}
				var respList []struct {
					US string `json:"us"`
				}
				_ = json.Unmarshal(outP, &respList)
				for _, item := range respList {
					if item.US != "" {
						recebidasRef[item.US] = true
					}
				}
				if len(recebidasRef) >= 3 {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
			wgRef.Wait()
			close(errRespCh)
			for errR := range errRespCh {
				t.Fatal(errR)
			}
			for idx, u := range ussRef {
				prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
				iniRev := time.Now().UTC()
				_ = exec.CommandContext(ctx, ferrRef.seletorBin, "--papel", "revisao", "--us", u.Chave()).Run()
				_ = exec.CommandContext(ctx, ferrRef.forjaBin, "pr", "view", prURL).Run()
				relRev := filepath.Join(trabRef, refs.Exibir(u.Ref), "revisao", "r1", "relatorio.md")
				_ = os.MkdirAll(filepath.Dir(relRev), 0o755)
				_ = os.WriteFile(relRev, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
				valRev := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: ferrRef.validador}
				if vr, errV := valRev.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: relRev, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao", PREsperada: prURL}); errV != nil || !vr.Valido {
					t.Fatalf("ref validar revisao %s: %+v err=%v", u.Chave(), vr, errV)
				}
				cliRef.registrarChamada("revisao", u.Chave(), "scripts-revisao-manual "+u.Chave(), iniRev, time.Now().UTC(), 0, fmt.Sprintf(`{"us":%q,"veredito":"aprovada","pr":%q,"sha":%q}`, u.Chave(), prURL, sha40A))
				if _, errOut, rc := cliRef.rodar(t, "revisao", u.Chave(), "--output", "json", "onda", "ver", fmt.Sprint(ondaRef.ID)); rc != 0 {
					t.Fatalf("ref revisao onda ver rc=%d stderr=%s", rc, string(errOut))
				}
			}
		}

		// Registra no agregador de referência os 3 controles de execução (gemini) e 3 revisões independentes validadas (gpt).
		for _, u := range esperadosUS {
			rExec, err := stRefAgg.ReservarCapacidade(ctxRefAgg, &coordRefAgg, central.PedidoReserva{
				OndaID: ondaRefAgg.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coordRefAgg.Nome, ChaveIdempotente: fmt.Sprintf("ref-exec-%d", u.Ref), TTLMS: 900000,
			})
			if err != nil {
				t.Fatalf("ref reserva %s: %v", u.Chave(), err)
			}
			cExec := central.ContratoDespacho{
				VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:" + hashHex("pol-ref"),
				Status: "selecionado", Acao: "selecionar", Onda: fmt.Sprint(ondaRefAgg.ID), Projeto: u.Projeto, US: u.Chave(),
				Papel: "implementacao", Rodada: 1, Base: "main", SHA: sha40A,
				EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
				Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
				Observado:         &central.ObservadoContrato{Conferido: true, Modelo: ptrStrT14("gemini-4-neon-medium"), Familia: ptrStrT14("gemini")},
			}
			if _, err := stRefAgg.RegistrarDespacho(ctxRefAgg, &coordRefAgg, rExec.ID, cExec, central.AlvoDespacho{
				Onda: fmt.Sprint(ondaRefAgg.ID), Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1, SHA: sha40A, AteOnda: "mr-pronta",
			}); err != nil {
				t.Fatalf("ref RegistrarDespacho %s: %v", u.Chave(), err)
			}
			if _, err := stRefAgg.RegistrarConferenciaDespacho(ctxRefAgg, &coordRefAgg, rExec.ID, cExec, central.IdentidadeObservada{
				PaneID: "w1:p2", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini",
			}); err != nil {
				t.Fatalf("ref RegistrarConferenciaDespacho %s: %v", u.Chave(), err)
			}
			_, _ = stRefAgg.LiberarReserva(ctxRefAgg, &coordRefAgg, central.PedidoLiberacao{ID: rExec.ID, Geracao: rExec.Geracao, Dono: coordRefAgg.Nome})
			if _, err := stRefAgg.RegistrarRevisao(ctxRefAgg, &coordRefAgg, u, central.NovaRevisao{
				Rodada: 1, Resultado: "aprovada", SHA: ptrStrT14(sha40A), Familia: ptrStrT14("gpt"), Modelo: ptrStrT14("gpt-6.3-astra"),
				Achados: &central.AchadosRevisao{Bloqueante: 0, Serio: 0, Menor: 0},
			}); err != nil {
				t.Fatalf("ref RegistrarRevisao %s: %v", u.Chave(), err)
			}
			_, _, _ = stRefAgg.AtualizarStatus(ctxRefAgg, &coordRefAgg, u, central.MudancaStatus{Status: "done"})
		}
		loteRef, err := consumo.ExtrairDeReader(bytes.NewReader(cliRef.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("Extrair ref: %v", err)
		}
		if _, err := stRefAgg.RegistrarConsumo(ctxRefAgg, &coordRefAgg, ondaRefAgg.ID, loteRef); err != nil {
			t.Fatalf("RegistrarConsumo ref: %v", err)
		}
		relRef, err = stRefAgg.ConsultarConsumo(ctxRefAgg, &coordRefAgg, central.FiltroConsumo{OndaID: ondaRefAgg.ID})
		if err != nil {
			t.Fatalf("ConsultarConsumo ref: %v", err)
		}
	}

	// ========================================================================
	// 3. FLUXO CANDIDATO (orq-v19 real): contexto compacto (#147), despacho +
	//    transição + revisão independente + aplicação real do parecer de saída
	//    (#148 com scripts executáveis e diário externo), espera por eventos +
	//    confirmação via HTTP/RPC (#149), controles negativos e auditoria de IDs.
	// ========================================================================
	ferrCand := criarFerramentasSimuladasT14(t)
	srvCandURL, stCand, envCand, coordCand, ondaCand, ussCand := montarAmbienteCLI(t, binV19)
	anaCand, _ := stCand.GarantirUsuario(ctx, "ana", "Ana")
	ctxAnaCand := central.ComUsuario(ctx, anaCand)
	tokCand, _ := stCand.GerarTokenMaquina(ctxAnaCand, anaCand.ID, "tok-ack-http")
	cliHTTPCand, err := api.Novo(srvCandURL, api.Opcoes{Credencial: credFixa(tokCand.Token)})
	if err != nil {
		t.Fatalf("api.Novo cand: %v", err)
	}
	cliCand := &executorCLIReal{bin: binV19, env: envCand, sessaoID: "sess-cand-v19-real"}

	var injMu sync.Mutex
	injetadosEm := map[string]time.Time{}
	errCandResp := make(chan error, 3)
	var wgCand sync.WaitGroup
	wgCand.Add(1)
	go func() {
		defer wgCand.Done()
		for _, u := range ussCand {
			time.Sleep(150 * time.Millisecond)
			injMu.Lock()
			injetadosEm[u.Chave()] = time.Now().UTC()
			injMu.Unlock()
			if _, err := stCand.ResponderPendencia(ctxAnaCand, &coordCand, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok-local", Por: "local"}); err != nil {
				errCandResp <- err
			}
		}
	}()

	// Fase despacho (#147): 1 contexto compacto da onda (escopo onda: us="").
	if _, errCtx, rcCtx := cliCand.rodar(t, "despacho", "", "--output", "json", "onda", "contexto", fmt.Sprint(ondaCand.ID)); rcCtx != 0 {
		t.Fatalf("cand onda contexto rc=%d stderr=%s", rcCtx, string(errCtx))
	}

	// Ciclo completo #148 com scripts executáveis reais e aplicação real do parecer de saída (OrigemEtapa="revisao").
	herdrCand := &herdrExecT14{bin: ferrCand.herdrBin}
	gitCand := &gitExecT14{bin: ferrCand.gitBin, sha: sha40A}
	forjaCand := &forjaExecT14{bin: ferrCand.forjaBin, sha: sha40A}
	seletorCand := &seletorExecT14{bin: ferrCand.seletorBin, familiaExec: "gemini", familiaRevisor: "gpt"}
	validadorCand := &validadorExecT14{script: ferrCand.validador}
	adCand := despacho.Adaptadores{Herdr: herdrCand, Git: gitCand, Forja: forjaCand, Seletor: seletorCand, Validador: validadorCand}
	trabCand := t.TempDir()
	raizesCand := limpeza.Raizes{Trabalho: trabCand, Tmp: t.TempDir()}

	// Controle negativo 1: orq/203 bloqueada por dependência antes de orq/201 concluir.
	outPlano203, _, _ := cliCand.rodar(t, "despacho", ussCand[2].Chave(), "--output", "json", "despacho", "plano", ussCand[2].Chave(), "--papel", "implementacao", "--rodada", "1")
	var pl203 struct {
		Elegivel bool `json:"elegivel"`
	}
	_ = json.Unmarshal(outPlano203, &pl203)
	if pl203.Elegivel {
		t.Fatalf("B7 controle negativo falhou: orq/203 não deveria ser elegível antes de orq/201 concluir")
	}

	controlesNeg := 1
	executarUSCand := func(idx int, u refs.US) {
		prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
		wtUS := filepath.Join(trabCand, "wt-"+refs.Exibir(u.Ref))
		_ = os.MkdirAll(wtUS, 0o755)

		// 1. Despacho de implementação (#148) capturado no transcript da fase despacho para a US exata.
		iniDesp := time.Now().UTC()
		contratoExec, _, _ := seletorCand.Selecionar(ctxAnaCand, despacho.PedidoSeletor{
			Onda: fmt.Sprint(ondaCand.ID), Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1, Base: "main", SHA: sha40A,
		})
		pacExec := filepath.Join(trabCand, u.Projeto, refs.Exibir(u.Ref), "implementacao", "r1", "pacote.md")
		_ = os.MkdirAll(filepath.Dir(pacExec), 0o755)
		outExec, err := despacho.ExecutarDespacho(ctxAnaCand, stCand, &coordCand, adCand, despacho.OpcoesExecutar{
			US: u, OndaID: ondaCand.ID, OndaNome: ondaCand.Nome, Rodada: 1, Papel: "implementacao", Tentativa: 1, VersaoEntrega: 1,
			PRURL: prURL, SHA: sha40A, Contrato: contratoExec,
			TTLReserva: 15 * time.Minute, RepoDir: trabCand, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
			WorkspaceID: "ws-t14", AgenteNome: fmt.Sprintf("tg-%d_executor", u.Ref), PaneRotulo: fmt.Sprintf("TG-%d_Executor", u.Ref),
			PacoteConteudo: "# Pacote " + u.Chave(), PacoteCaminho: pacExec, PromptTexto: "Implemente " + u.Chave(),
			ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
			RaizesLimpeza: raizesCand,
		})
		if err != nil || outExec.EstadoFinal != central.DespachoEnviado {
			t.Fatalf("B7 cand ExecutarDespacho %s: estado=%s err=%v", u.Chave(), outExec.EstadoFinal, err)
		}
		rawExecJSON, _ := json.Marshal(outExec)
		cliCand.registrarChamada("despacho", u.Chave(), "orq despacho executar "+u.Chave(), iniDesp, time.Now().UTC(), 0, string(rawExecJSON))

		// 2. Relatório sintético real de implementação + transição implementacao -> revisao independente (gpt != gemini).
		herdrCand.marcarDone(fmt.Sprintf("tg-%d_executor", u.Ref))
		relExec := filepath.Join(filepath.Dir(pacExec), "relatorio.md")
		_ = os.WriteFile(relExec, []byte(fmt.Sprintf("# Impl %s\nRodada: 1\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
		resID, resGer := outExec.ReservaID, outExec.ReservaGeracao

		if idx == 0 {
			// Controle negativo 2: mesma família -> recusado (familia_conflitante).
			seletorCand.forcarMesmaFam = true
			pacRevNeg := filepath.Join(trabCand, u.Projeto, refs.Exibir(u.Ref), "revisao", "r1", "pacote-neg.md")
			_, errFam := despacho.ExecutarTransicao(ctxAnaCand, stCand, &coordCand, adCand, despacho.OpcoesTransicao{
				US: u, OndaID: ondaCand.ID, OndaNome: ondaCand.Nome, Rodada: 1, OrigemEtapa: "implementacao",
				PRURL: prURL, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: relExec,
				ReservaProdutoraID: &resID, ReservaProdutoraGeracao: &resGer,
				AgenteProdutor: fmt.Sprintf("tg-%d_executor", u.Ref), PaneProdutor: outExec.PaneID,
				ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini", ExecutoresDeltaFamilias: []string{"gemini"},
				RepoDir: trabCand, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
				WorkspaceID: "ws-t14", RaizesLimpeza: raizesCand,
				PacoteSucessorTexto: "# Rev", PacoteSucessorCaminho: pacRevNeg, PromptSucessorTexto: "Revise",
				TTLReserva: 15 * time.Minute,
			})
			seletorCand.forcarMesmaFam = false
			if errFam == nil || output.AsError(errFam).Code != "familia_conflitante" {
				t.Fatalf("B7 controle negativo familia_conflitante falhou: %v", errFam)
			}
			controlesNeg++
		}

		iniTrRev := time.Now().UTC()
		pacRev := filepath.Join(trabCand, u.Projeto, refs.Exibir(u.Ref), "revisao", "r1", "pacote.md")
		outTrRev, err := despacho.ExecutarTransicao(ctxAnaCand, stCand, &coordCand, adCand, despacho.OpcoesTransicao{
			US: u, OndaID: ondaCand.ID, OndaNome: ondaCand.Nome, Rodada: 1, OrigemEtapa: "implementacao",
			PRURL: prURL, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: relExec,
			ReservaProdutoraID: &resID, ReservaProdutoraGeracao: &resGer,
			AgenteProdutor: fmt.Sprintf("tg-%d_executor", u.Ref), PaneProdutor: outExec.PaneID,
			ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini", ExecutoresDeltaFamilias: []string{"gemini"},
			RepoDir: trabCand, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
			WorkspaceID: "ws-t14", RaizesLimpeza: raizesCand,
			PacoteSucessorTexto: "# Revisão " + u.Chave(), PacoteSucessorCaminho: pacRev, PromptSucessorTexto: "Revise " + u.Chave(),
			ModeloObservadoSucessor: "gpt-6.3-astra", TTLReserva: 15 * time.Minute,
		})
		if err != nil || outTrRev.Sucessor == nil || outTrRev.Sucessor.EstadoFinal != central.DespachoEnviado {
			t.Fatalf("B7 ExecutarTransicao %s -> revisao: %+v err=%v", u.Chave(), outTrRev, err)
		}
		rawTrRevJSON, _ := json.Marshal(outTrRev)
		cliCand.registrarChamada("revisao", u.Chave(), "orq despacho transicao "+u.Chave()+" implementacao", iniTrRev, time.Now().UTC(), 0, string(rawTrRevJSON))

		// 3. Controle negativo 3 (S2/B7 falso aceite): parecer com "Veredito: com" truncado DEVE ser rejeitado
		//    tanto pelo validador quanto pela Store, com zero crédito!
		z := 0
		if idx == 0 {
			relInv := filepath.Join(filepath.Dir(pacRev), "relatorio-invalido.md")
			_ = os.WriteFile(relInv, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: com\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
			vrInv, _ := validadorCand.Validar(ctxAnaCand, relInv, "orq", prURL, sha40A, 1, 0)
			if vrInv.Valido {
				t.Fatalf("B7/S2 falso aceite: parecer com 'Veredito: com' deveria ser rejeitado pelo validador: %+v", vrInv)
			}
			_, _, errStoreInv := stCand.RegistrarObservacaoAcompanhamento(ctxAnaCand, central.ObservacaoLocalAcompanhamento{
				OndaID: ondaCand.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				DespachoID: outTrRev.Sucessor.Execucao.ID, ReservaID: outTrRev.Sucessor.ReservaID, ReservaGeracao: outTrRev.Sucessor.ReservaGeracao,
				SessaoID: outTrRev.Sucessor.SessaoID, Tipo: central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("veredito-com"), RelatorioPapel: "revisao", RelatorioVeredito: "com",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prURL,
				},
			})
			if errStoreInv == nil {
				t.Fatalf("B7/S2 falso aceite: Store deveria recusar relatorio_veredito='com'")
			}
			controlesNeg++

			// Controle negativo 4 (B6): PR alheia pull/999 com mesmo SHA -> recusada.
			_, _, errPRAlheia := stCand.RegistrarObservacaoAcompanhamento(ctxAnaCand, central.ObservacaoLocalAcompanhamento{
				OndaID: ondaCand.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				DespachoID: outTrRev.Sucessor.Execucao.ID, ReservaID: outTrRev.Sucessor.ReservaID, ReservaGeracao: outTrRev.Sucessor.ReservaGeracao,
				SessaoID: outTrRev.Sucessor.SessaoID, Tipo: central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("pr-999"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: "https://github.com/BasisTI/orq/pull/999",
				},
			})
			if errPRAlheia == nil {
				t.Fatalf("B7/B6 controle negativo falhou: PR alheia deveria ser recusada")
			}
			controlesNeg++
		}

		// 4. Relatório real sintético de revisão independente (gpt != gemini) validado e aplicado pela
		//    transição de saída real da #148 (OrigemEtapa="revisao") — sem injetar aprovação direta na Store!
		herdrCand.marcarDone(fmt.Sprintf("tg-%d_revisor", u.Ref))
		relRev := filepath.Join(filepath.Dir(pacRev), "relatorio.md")
		_ = os.WriteFile(relRev, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
		vrRev, errVR := validadorCand.Validar(ctxAnaCand, relRev, "orq", prURL, sha40A, 1, 0)
		if errVR != nil || !vrRev.Valido || vrRev.Veredito != "aprovada" {
			t.Fatalf("B7 validação real do parecer %s falhou: %+v err=%v", u.Chave(), vrRev, errVR)
		}
		evRev, novoRev, err := stCand.RegistrarObservacaoAcompanhamento(ctxAnaCand, central.ObservacaoLocalAcompanhamento{
			OndaID: ondaCand.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
			DespachoID: outTrRev.Sucessor.Execucao.ID, ReservaID: outTrRev.Sucessor.ReservaID, ReservaGeracao: outTrRev.Sucessor.ReservaGeracao,
			SessaoID: outTrRev.Sucessor.SessaoID, Tipo: central.TipoEventoRelatorioEntregue,
			Evidencia: central.EvidenciaObservacaoLocal{
				RelatorioHash: vrRev.HashSHA256, RelatorioPapel: "revisao", RelatorioVeredito: vrRev.Veredito,
				AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prURL, VersaoEntrega: 1,
			},
		})
		if err != nil || !novoRev || evRev.AcaoPossivel != central.AcaoExecutarTransicao {
			t.Fatalf("B7 entrega de revisão %s falhou: novo=%v acao=%q err=%v", u.Chave(), novoRev, evRev.AcaoPossivel, err)
		}

		iniTrSaida := time.Now().UTC()
		resRevID, resRevGer := outTrRev.Sucessor.ReservaID, outTrRev.Sucessor.ReservaGeracao
		outTrSaida, err := despacho.ExecutarTransicao(ctxAnaCand, stCand, &coordCand, adCand, despacho.OpcoesTransicao{
			US: u, OndaID: ondaCand.ID, OndaNome: ondaCand.Nome, Rodada: 1, OrigemEtapa: "revisao",
			PRURL: prURL, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: relRev,
			ReservaProdutoraID: &resRevID, ReservaProdutoraGeracao: &resRevGer,
			AgenteProdutor: fmt.Sprintf("tg-%d_revisor", u.Ref), PaneProdutor: outTrRev.Sucessor.PaneID,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			ExecutoresDeltaFamilias: []string{"gemini"},
			RepoDir:                 trabCand, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
			WorkspaceID: "ws-t14", RaizesLimpeza: raizesCand,
		})
		estadoSaidaOK := outTrSaida.EstadoFinal == central.TransicaoConcluida || outTrSaida.EstadoFinal == central.TransicaoAguardandoMergeHumano
		if err != nil || !estadoSaidaOK || outTrSaida.AprovacaoPR == nil || !outTrSaida.ReservaLiberada {
			t.Fatalf("B7 aplicação do parecer de saída %s falhou: %+v err=%v", u.Chave(), outTrSaida, err)
		}
		rawSaidaJSON, _ := json.Marshal(outTrSaida)
		cliCand.registrarChamada("revisao", u.Chave(), "orq despacho transicao "+u.Chave()+" revisao", iniTrSaida, time.Now().UTC(), 0, string(rawSaidaJSON))

		// Conclui a US após parecer aprovado aplicado pela transição de saída (desbloqueia 203 quando 201 conclui).
		if _, _, err := stCand.AtualizarStatus(ctxAnaCand, &coordCand, u, central.MudancaStatus{Status: "done"}); err != nil {
			t.Fatalf("AtualizarStatus done %s: %v", u.Chave(), err)
		}
	}

	executarUSCand(0, ussCand[0]) // orq/201 -> desbloqueia orq/203
	executarUSCand(1, ussCand[1]) // orq/202
	executarUSCand(2, ussCand[2]) // orq/203

	// Aguarda todas as 3 respostas assíncronas e consome TODOS os eventos via CLI real (#149, us="").
	wgCand.Wait()
	close(errCandResp)
	for errR := range errCandResp {
		t.Fatal(errR)
	}

	// Lista independente de TODOS os eventos produzidos na Store (pendências, relatórios entregues, dependências).
	rTodosFonte, err := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-fonte-todos", OndaID: ondaCand.ID, SomenteLeituraPura: true, Limite: 100,
	})
	if err != nil {
		t.Fatalf("fonte independente: %v", err)
	}
	uidsEsperadosTodos := map[string]string{}
	for _, ev := range rTodosFonte.Eventos {
		uidsEsperadosTodos[ev.EventoUID] = ev.Tipo
	}
	if len(uidsEsperadosTodos) < 7 {
		// Esperados no mínimo: 3 pendencia_respondida + 3 relatorio_entregue + 1 dependencia_satisfeita (orq/203).
		t.Fatalf("B7 esperava >=7 eventos produzidos (3 pend + 3 rev + 1 dep), obteve %d", len(uidsEsperadosTodos))
	}

	uidsConfirmadosTodos := map[string]bool{}
	var latenciasEntregaMS []int64
	for prazo := time.Now().Add(8 * time.Second); len(uidsConfirmadosTodos) < len(uidsEsperadosTodos) && time.Now().Before(prazo); {
		outA, errA, rcA := cliCand.rodar(t, "espera", "", "--output", "json",
			"onda", "acompanhar", fmt.Sprint(ondaCand.ID), "--consumidor", "t14-audit", "--ate-mudanca", "--confirmar", "--limite-s", "3")
		if rcA != 0 {
			t.Fatalf("cand onda acompanhar rc=%d stderr=%s", rcA, string(errA))
		}
		agoraEnt := time.Now().UTC()
		var resp central.RespostaAcompanhamento
		if err := json.Unmarshal(outA, &resp); err != nil {
			t.Fatalf("JSON inválido de onda acompanhar: %v", err)
		}
		for _, ev := range resp.Eventos {
			uidsConfirmadosTodos[ev.EventoUID] = true
			if ev.Tipo == central.TipoEventoPendenciaRespondida && ev.US != "" {
				injMu.Lock()
				if tInj, ok := injetadosEm[ev.US]; ok {
					lat := agoraEnt.Sub(tInj).Milliseconds()
					if lat < 0 {
						lat = 0
					}
					latenciasEntregaMS = append(latenciasEntregaMS, lat)
					delete(injetadosEm, ev.US)
				}
				injMu.Unlock()
			}
		}
	}

	var perdidos int64
	for uid := range uidsEsperadosTodos {
		if !uidsConfirmadosTodos[uid] {
			perdidos++
		}
	}
	if perdidos != 0 {
		t.Fatalf("B7 auditoria total de IDs falhou: produzidos=%d confirmados=%d perdidos=%d",
			len(uidsEsperadosTodos), len(uidsConfirmadosTodos), perdidos)
	}
	rAudit, _ := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-audit", OndaID: ondaCand.ID, SomenteLeituraPura: true,
	})
	if rAudit.CursorConfirmado < rAudit.MaxSeqAtual || len(rAudit.Eventos) != 0 {
		t.Fatalf("B7 cursor pós-confirmação divergente: cursor=%d max=%d pendentes=%d", rAudit.CursorConfirmado, rAudit.MaxSeqAtual, len(rAudit.Eventos))
	}

	// Medição separada do custo real da confirmação via RPC/HTTP (`api.Cliente`) + controle negativo sem confirmação.
	rSemAck, err := cliHTTPCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-http-ack", OndaID: ondaCand.ID, OferecerLote: true, Limite: 100,
	})
	if err != nil || len(rSemAck.Eventos) != len(uidsEsperadosTodos) {
		t.Fatalf("controle HTTP sem confirmação: %+v err=%v", rSemAck, err)
	}
	rSemAckCheck, _ := cliHTTPCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-http-ack", OndaID: ondaCand.ID, SomenteLeituraPura: true, Limite: 100,
	})
	if rSemAckCheck.CursorConfirmado != 0 || len(rSemAckCheck.Eventos) != len(uidsEsperadosTodos) {
		t.Fatalf("B7 controle negativo sem confirmação falhou: cursor=%d pendentes=%d", rSemAckCheck.CursorConfirmado, len(rSemAckCheck.Eventos))
	}
	tIniAck := time.Now()
	ackHTTPRes, err := cliHTTPCand.ConfirmarCursorAcompanhamento(ctxAnaCand, central.PedidoConfirmacaoCursor{
		Consumidor: "t14-http-ack", OndaID: ondaCand.ID, GeracaoHistoria: rSemAck.GeracaoHistoria,
		EsperadoSeq: rSemAck.CursorConfirmado, ConfirmarSeq: rSemAck.OferecidoAteSeq, LoteID: rSemAck.LoteID,
	})
	custoAckHTTPUS := time.Since(tIniAck).Microseconds()
	if err != nil || !ackHTTPRes.Alterado || ackHTTPRes.UltimoSeq != rSemAck.OferecidoAteSeq {
		t.Fatalf("B7 confirmação HTTP separada falhou: %+v err=%v", ackHTTPRes, err)
	}

	// Leitura independente dos diários externos de subprocessos (ref vs cand).
	diarioRef := ferrRef.contarDiarioExterno(t)
	diarioCand := ferrCand.contarDiarioExterno(t)
	if diarioCand["herdr"] == 0 || diarioCand["forja"] == 0 || diarioCand["validador"] == 0 || diarioRef["validador"] == 0 {
		t.Fatalf("B7 diário externo incompleto: ref=%v cand=%v", diarioRef, diarioCand)
	}

	loteCand, err := consumo.ExtrairDeReader(bytes.NewReader(cliCand.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("Extrair cand: %v", err)
	}
	if _, err := stCand.RegistrarConsumo(ctxAnaCand, &coordCand, ondaCand.ID, loteCand); err != nil {
		t.Fatalf("RegistrarConsumo cand: %v", err)
	}
	relCand, err := stCand.ConsultarConsumo(ctxAnaCand, &coordCand, central.FiltroConsumo{OndaID: ondaCand.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo cand: %v", err)
	}

	// 4. Conferência obrigatória de equivalência de recortes e qualidade real derivada pela Store (B7 R4).
	if relCand.Resumo.Qualidade.RevisoesExigidas != 3 || relCand.Resumo.Qualidade.RevisoesRealizadas != 3 ||
		relCand.Resumo.Qualidade.RevisoesIndependentes != 3 || !relCand.Resumo.Qualidade.QualidadeCompletaVerificav {
		t.Fatalf("B7 qualidade candidata não comprovada: %+v", relCand.Resumo.Qualidade)
	}
	if relRef.Resumo.Qualidade.RevisoesExigidas != 3 || relRef.Resumo.Qualidade.RevisoesRealizadas != 3 ||
		relRef.Resumo.Qualidade.RevisoesIndependentes != 3 || !relRef.Resumo.Qualidade.QualidadeCompletaVerificav {
		t.Fatalf("B7 qualidade referência não comprovada: %+v", relRef.Resumo.Qualidade)
	}
	if relCand.Resumo.Tokens.Entrada != nil || relCand.Resumo.Tokens.Saida != nil {
		t.Fatalf("tokens não devem ser fabricados sem LLM real: %+v", relCand.Resumo.Tokens)
	}

	refLabel := "ref-mesmo-binario-v19"
	if usouBinarioV15 {
		refLabel = "ref-binario-v15-real"
	}
	recRef := central.RecorteDeRelatorio(refLabel, "onda", relRef)
	recCand := central.RecorteDeRelatorio("cand-binario-v19-real", "onda", relCand)
	if len(recRef.US) != 3 || len(recCand.US) != 3 {
		t.Fatalf("B7 conjunto de US incompleto no recorte: ref=%v cand=%v", recRef.US, recCand.US)
	}

	comp := central.CompararConsumo(recCand, recRef, relCand.Resumo, relRef.Resumo)
	if comp.Status == "inconclusiva" {
		t.Fatalf("B7: com recortes equivalentes e 3/3 revisões independentes reais em ambos os lados, CompararConsumo não deveria ficar inconclusiva por falta de instrumentação: motivos=%v recRef=%+v recCand=%+v",
			comp.MotivosIncompatibilidad, recRef, recCand)
	}

	var indResumo []string
	for _, ind := range comp.Indicadores {
		indResumo = append(indResumo, fmt.Sprintf("%s(status=%s,var=%.2f%%)", ind.Indicador, ind.Status, derefFloat(ind.VariacaoPct)))
	}
	t.Logf("T14 R4 (%s vs cand-v19): comparador_oficial=%s | indicadores=%v | invocacoes ref=%d cand=%d | chars ref=%d cand=%d | tempo_ms ref=%d cand=%d | ack_http_us=%d | us_ref=%v us_cand=%v | qualidade_ref=%d/%d/%d qualidade_cand=%d/%d/%d | eventos_auditados=%d/%d perdidos=%d | controles_neg=%d | lat_ms=%v | diario_ref=%v | diario_cand=%v",
		refLabel, comp.Status, indResumo,
		relRef.Resumo.InvocacoesCoordenador, relCand.Resumo.InvocacoesCoordenador,
		*relRef.Resumo.CharsRespostaTotal, *relCand.Resumo.CharsRespostaTotal,
		*relRef.Resumo.TempoOcupadoMS, *relCand.Resumo.TempoOcupadoMS,
		custoAckHTTPUS, recRef.US, recCand.US,
		relRef.Resumo.Qualidade.RevisoesExigidas, relRef.Resumo.Qualidade.RevisoesRealizadas, relRef.Resumo.Qualidade.RevisoesIndependentes,
		relCand.Resumo.Qualidade.RevisoesExigidas, relCand.Resumo.Qualidade.RevisoesRealizadas, relCand.Resumo.Qualidade.RevisoesIndependentes,
		len(uidsConfirmadosTodos), len(uidsEsperadosTodos), perdidos, controlesNeg, latenciasEntregaMS,
		diarioRef, diarioCand)
}

func ptrStrT14(s string) *string { return &s }

func derefFloat(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
