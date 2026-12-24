package acompanhamento_test

import (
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
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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

// executorCLIReal executa um binário `orq` real via exec.Command contra um `orq servidor` HTTP real,
// medindo timestamps reais de início/fim, exit code real, stdout/stderr reais e runas retornadas.
type executorCLIReal struct {
	bin      string
	env      []string
	sessaoID string
	buf      bytes.Buffer
	seq      int
}

func (e *executorCLIReal) rodar(t *testing.T, fase, us string, args ...string) ([]byte, []byte, int) {
	t.Helper()
	e.seq++
	callID := fmt.Sprintf("cli-%d", e.seq)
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
	chars := utf8.RuneCountInString(saidaTotal)

	evCall := map[string]any{
		"evento":     "tool_call",
		"sessao_id":  e.sessaoID,
		"call_id":    callID,
		"inicio_em":  ini.Format(time.RFC3339Nano),
		"ferramenta": "shell",
		"comando":    "orq " + strings.Join(args, " "),
		"fase":       fase,
		"papel":      "coordenador",
		"modelo":     "gemini-4-neon-medium",
		"esforco":    "medium",
		"us":         us,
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
		"us":          us,
		"ciclo":       1,
	}
	for _, ev := range []map[string]any{evCall, evRes} {
		ln, _ := json.Marshal(ev)
		e.buf.Write(ln)
		e.buf.WriteByte('\n')
	}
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
// Adaptadores simulados instrumentados para o ciclo completo da #148 em T14 (B7)
// ============================================================================

type herdrInstT14 struct {
	mu       sync.Mutex
	chamadas atomic.Int64
	seqPane  int
	agentes  map[string]despacho.HerdrAgent
}

func (h *herdrInstT14) Snapshot(ctx context.Context) (despacho.HerdrSnapshot, error) {
	h.chamadas.Add(1)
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
func (h *herdrInstT14) CriarTab(ctx context.Context, workspaceID, cwd, label string, env map[string]string) (string, string, error) {
	h.chamadas.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seqPane++
	return fmt.Sprintf("tab-%d", h.seqPane), fmt.Sprintf("w1:p%d", 10+h.seqPane), nil
}
func (h *herdrInstT14) DividirPane(ctx context.Context, paneID, direction, cwd string, env map[string]string) (string, error) {
	h.chamadas.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seqPane++
	return fmt.Sprintf("w1:p%d", 10+h.seqPane), nil
}
func (h *herdrInstT14) RenomearPane(ctx context.Context, paneID, rotulo string) error {
	h.chamadas.Add(1)
	return nil
}
func (h *herdrInstT14) LerPaneVisivel(ctx context.Context, agente string) (string, error) {
	h.chamadas.Add(1)
	return "worker ativo", nil
}
func (h *herdrInstT14) SuportaSessao(ctx context.Context) (bool, error) {
	h.chamadas.Add(1)
	return true, nil
}
func (h *herdrInstT14) StartAgente(ctx context.Context, kind, nome, pane string, args []string) (despacho.ResultadoStartHerdr, error) {
	h.chamadas.Add(1)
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
func (h *herdrInstT14) EstadoAgente(ctx context.Context, agente string) (despacho.EstadoAgenteHerdr, error) {
	h.chamadas.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	ag, ok := h.agentes[agente]
	if !ok {
		return despacho.EstadoAgenteHerdr{Sinal: "sumiu", Agente: agente, Estado: "sumiu"}, nil
	}
	return despacho.EstadoAgenteHerdr{Sinal: ag.Status, Agente: agente, Estado: ag.Status, Pane: ag.PaneID, Sessao: ag.SessionID}, nil
}
func (h *herdrInstT14) FilhosAgente(ctx context.Context, agente string) (despacho.FilhosAgenteHerdr, error) {
	h.chamadas.Add(1)
	return despacho.FilhosAgenteHerdr{Sinal: "sem_filhos", Agente: agente}, nil
}
func (h *herdrInstT14) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, timeoutMS int) (despacho.ResultadoPromptHerdr, error) {
	h.chamadas.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	ag := h.agentes[agente]
	ag.Status = "working"
	h.agentes[agente] = ag
	return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: agente, Estado: "working", Sessao: ag.SessionID}, nil
}

func (h *herdrInstT14) marcarDone(agente string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ag, ok := h.agentes[agente]; ok {
		ag.Status = "done"
		h.agentes[agente] = ag
	}
}

type gitInstT14 struct {
	chamadas atomic.Int64
	sha      string
}

func (g *gitInstT14) HeadAtual(ctx context.Context, dir string) (string, string, error) {
	g.chamadas.Add(1)
	return g.sha, "TG-201", nil
}
func (g *gitInstT14) PrepararWorktree(ctx context.Context, repo, worktree, branch, base string) (despacho.WorktreeInfo, error) {
	g.chamadas.Add(1)
	return despacho.WorktreeInfo{Repo: repo, Worktree: worktree, Branch: branch, HeadSHA: g.sha}, nil
}
func (g *gitInstT14) ConfiarHooksCodex(ctx context.Context, worktree string) error {
	g.chamadas.Add(1)
	return nil
}

type forjaInstT14 struct {
	chamadas atomic.Int64
	sha      string
}

func (f *forjaInstT14) ConsultarPR(ctx context.Context, prURL string) (despacho.EstadoPRForja, error) {
	f.chamadas.Add(1)
	return despacho.EstadoPRForja{
		PRURL: prURL, HeadSHA: f.sha, BaseBranch: "main", Draft: true, Estado: "open",
		CIVerde: true, CISHA: f.sha, SonarOK: true, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}
func (f *forjaInstT14) TirarDraft(ctx context.Context, prURL, shaEsperado string) error {
	f.chamadas.Add(1)
	return nil
}

type seletorInstT14 struct {
	chamadas       atomic.Int64
	forcarMesmaFam bool
	familiaExec    string
	familiaRevisor string
}

func (s *seletorInstT14) Selecionar(ctx context.Context, req despacho.PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	s.chamadas.Add(1)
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

type validadorInstT14 struct {
	chamadas atomic.Int64
}

func (v *validadorInstT14) Validar(ctx context.Context, arquivo, repo, prURL, sha string, rodada int, inicioEpoch int64) (despacho.RelatorioValidado, error) {
	v.chamadas.Add(1)
	raw, err := os.ReadFile(arquivo)
	if err != nil {
		return despacho.RelatorioValidado{Valido: false, Motivo: "ausente"}, err
	}
	ver := "aprovada"
	if strings.Contains(string(raw), "com achados") {
		ver = "com achados"
	}
	return despacho.RelatorioValidado{
		Valido: true, Motivo: "ok", Arquivo: arquivo, HashSHA256: hashHex(string(raw)),
		SHA: sha, Rodada: rodada, PRURL: prURL, VersaoEntrega: 1, Veredito: ver,
		Achados:     &central.AchadosRevisao{Bloqueante: 0, Serio: 0, Menor: 0},
		ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

type resumoCiclo148 struct {
	DespachosExec      int
	TransicoesRev      int
	RevisoesIndepOK    int
	ControlesNegativos int
	ChamadasHerdr      int64
	ChamadasForja      int64
	ChamadasGit        int64
	ChamadasSeletor    int64
	ChamadasValidador  int64
}

// executarCicloDespachoTransicaoInstrumentado executa o fluxo real da #148 (plano, despacho,
// entrega validada, transição para revisão independente de outra família, controles negativos
// e desbloqueio de dependência 203 -> 201) com adaptadores simulados instrumentados.
func executarCicloDespachoTransicaoInstrumentado(t *testing.T, ctx context.Context, st *central.Store, coord central.Coordenador, onda central.Onda, uss []refs.US) resumoCiclo148 {
	t.Helper()
	var res resumoCiclo148
	herdr := &herdrInstT14{}
	gitAd := &gitInstT14{sha: sha40A}
	forja := &forjaInstT14{sha: sha40A}
	seletor := &seletorInstT14{familiaExec: "gemini", familiaRevisor: "gpt"}
	validador := &validadorInstT14{}
	ad := despacho.Adaptadores{Herdr: herdr, Git: gitAd, Forja: forja, Seletor: seletor, Validador: validador}

	trabDir := t.TempDir()
	tmpDir := t.TempDir()
	raizes := limpeza.Raizes{Trabalho: trabDir, Tmp: tmpDir}

	// Controle negativo 1: orq/203 depende de orq/201 -> plano deve acusar bloqueio por dependência.
	plano203Antes, err := st.PlanejarDespacho(ctx, &coord, uss[2], central.PedidoPlanoDespacho{Rodada: 1, Papel: "implementacao"})
	if err != nil {
		t.Fatalf("PlanejarDespacho 203 antes: %v", err)
	}
	if plano203Antes.Elegivel {
		t.Fatalf("B7 controle negativo falhou: orq/203 não deveria ser elegível antes de orq/201 concluir")
	}
	res.ControlesNegativos++

	executarUS := func(idx int, u refs.US) {
		prURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 801+idx)
		contratoExec, _, _ := seletor.Selecionar(ctx, despacho.PedidoSeletor{
			Onda: fmt.Sprint(onda.ID), Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1, Base: "main", SHA: sha40A,
		})
		pacExec := filepath.Join(trabDir, u.Projeto, refs.Exibir(u.Ref), "implementacao", "r1", "pacote.md")
		_ = os.MkdirAll(filepath.Dir(pacExec), 0o755)
		wtUS := filepath.Join(trabDir, "wt-"+refs.Exibir(u.Ref))
		_ = os.MkdirAll(wtUS, 0o755)
		outExec, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, Papel: "implementacao", Tentativa: 1, VersaoEntrega: 1,
			PRURL: prURL, SHA: sha40A, Contrato: contratoExec,
			TTLReserva: 15 * time.Minute, RepoDir: trabDir, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
			WorkspaceID: "ws-t14", AgenteNome: fmt.Sprintf("tg-%d_executor", u.Ref), PaneRotulo: fmt.Sprintf("TG-%d_Executor", u.Ref),
			PacoteConteudo: "# Pacote " + u.Chave(), PacoteCaminho: pacExec, PromptTexto: "Implemente " + u.Chave(),
			ModeloObservado: "gemini-4-neon-medium", EsforcoObservado: "medium", FamiliaObservada: "gemini",
			RaizesLimpeza: raizes,
		})
		if err != nil || outExec.EstadoFinal != central.DespachoEnviado {
			t.Fatalf("B7 ExecutarDespacho %s falhou: estado=%s err=%v", u.Chave(), outExec.EstadoFinal, err)
		}
		res.DespachosExec++

		// Worker simulado conclui a implementação (done) e entrega o relatório validado.
		herdr.marcarDone(fmt.Sprintf("tg-%d_executor", u.Ref))
		relExec := filepath.Join(filepath.Dir(pacExec), "relatorio.md")
		_ = os.WriteFile(relExec, []byte(fmt.Sprintf("# Impl %s\nRodada: 1\n| orq | %s | %s |\n", u.Chave(), prURL, sha40A)), 0o600)
		resID := outExec.ReservaID
		resGer := outExec.ReservaGeracao

		// Controle negativo 2 (na primeira US): seletor devolvendo mesma família (gemini) -> recusado com familia_conflitante.
		if idx == 0 {
			seletor.forcarMesmaFam = true
			pacRevNeg := filepath.Join(trabDir, u.Projeto, refs.Exibir(u.Ref), "revisao", "r1", "pacote-neg.md")
			_, errFam := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
				US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "implementacao",
				PRURL: prURL, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: relExec,
				ReservaProdutoraID: &resID, ReservaProdutoraGeracao: &resGer,
				AgenteProdutor: fmt.Sprintf("tg-%d_executor", u.Ref), PaneProdutor: outExec.PaneID,
				ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
				ExecutoresDeltaFamilias: []string{"gemini"},
				RepoDir:                 trabDir, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
				WorkspaceID: "ws-t14", RaizesLimpeza: raizes,
				PacoteSucessorTexto: "# Rev", PacoteSucessorCaminho: pacRevNeg, PromptSucessorTexto: "Revise",
				TTLReserva: 15 * time.Minute,
			})
			seletor.forcarMesmaFam = false
			if errFam == nil || output.AsError(errFam).Code != "familia_conflitante" {
				t.Fatalf("B7 controle negativo familia_conflitante falhou: %v", errFam)
			}
			res.ControlesNegativos++
		}

		// Transição real implementacao -> revisao independente (família gpt != gemini).
		pacRev := filepath.Join(trabDir, u.Projeto, refs.Exibir(u.Ref), "revisao", "r1", "pacote.md")
		outTr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "implementacao",
			PRURL: prURL, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: relExec,
			ReservaProdutoraID: &resID, ReservaProdutoraGeracao: &resGer,
			AgenteProdutor: fmt.Sprintf("tg-%d_executor", u.Ref), PaneProdutor: outExec.PaneID,
			ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
			ExecutoresDeltaFamilias: []string{"gemini"},
			RepoDir:                 trabDir, WorktreeDir: wtUS, Branch: refs.Exibir(u.Ref), BranchBase: "main",
			WorkspaceID: "ws-t14", RaizesLimpeza: raizes,
			PacoteSucessorTexto: "# Revisão " + u.Chave(), PacoteSucessorCaminho: pacRev, PromptSucessorTexto: "Revise " + u.Chave(),
			ModeloObservadoSucessor: "gpt-6.3-astra",
			TTLReserva:              15 * time.Minute,
		})
		if err != nil || outTr.Sucessor == nil || outTr.Sucessor.EstadoFinal != central.DespachoEnviado {
			t.Fatalf("B7 ExecutarTransicao %s -> revisao falhou: %+v err=%v", u.Chave(), outTr, err)
		}
		res.TransicoesRev++

		// Controle negativo 3 (na primeira US): relatório de revisão com PR alheia (pull/999) e mesmo SHA -> recusado (B6).
		z := 0
		if idx == 0 {
			_, _, errPRAlheia := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				DespachoID: outTr.Sucessor.Execucao.ID, ReservaID: outTr.Sucessor.ReservaID, ReservaGeracao: outTr.Sucessor.ReservaGeracao,
				SessaoID: outTr.Sucessor.SessaoID,
				Tipo:     central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("pr-alheia"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: "https://github.com/BasisTI/orq/pull/999",
				},
			})
			if errPRAlheia == nil {
				t.Fatalf("B7/B6 controle negativo falhou: PR alheia deveria ser recusada")
			}
			res.ControlesNegativos++
		}

		// Entrega de parecer independente aprovado vinculado à PR canônica, SHA, despacho, reserva, geração e sessão.
		evRev, novoRev, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
			OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
			DespachoID: outTr.Sucessor.Execucao.ID, ReservaID: outTr.Sucessor.ReservaID, ReservaGeracao: outTr.Sucessor.ReservaGeracao,
			SessaoID: outTr.Sucessor.SessaoID,
			Tipo:     central.TipoEventoRelatorioEntregue,
			Evidencia: central.EvidenciaObservacaoLocal{
				RelatorioHash: hashHex("rev-ok-" + u.Chave()), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
				AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prURL,
			},
		})
		if err != nil || !novoRev || evRev.AcaoPossivel != central.AcaoExecutarTransicao {
			t.Fatalf("B7 parecer independente válido %s falhou: novo=%v acao=%q err=%v", u.Chave(), novoRev, evRev.AcaoPossivel, err)
		}
		res.RevisoesIndepOK++

		// Conclui a US para disparar desbloqueio de dependência (orq/201 -> orq/203).
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); err != nil {
			t.Fatalf("AtualizarStatus done %s: %v", u.Chave(), err)
		}
	}

	executarUS(0, uss[0]) // orq/201 -> desbloqueia orq/203
	executarUS(1, uss[1]) // orq/202

	// Confirma que orq/203 ficou elegível após orq/201 concluir (S3/B7).
	plano203Depois, err := st.PlanejarDespacho(ctx, &coord, uss[2], central.PedidoPlanoDespacho{Rodada: 1, Papel: "implementacao"})
	if err != nil || !plano203Depois.Elegivel {
		t.Fatalf("B7 orq/203 deveria estar elegível após orq/201 concluir: %+v err=%v", plano203Depois, err)
	}
	executarUS(2, uss[2]) // orq/203

	res.ChamadasHerdr = herdr.chamadas.Load()
	res.ChamadasForja = forja.chamadas.Load()
	res.ChamadasGit = gitAd.chamadas.Load()
	res.ChamadasSeletor = seletor.chamadas.Load()
	res.ChamadasValidador = validador.chamadas.Load()
	return res
}

// ============================================================================
// T14 — Medição controlada CLI+HTTP (#146–#149) isolada, auditada e honesta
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
			US: []string{"orq/201", "orq/202", "orq/203"}, Fases: []string{"despacho", "espera"},
			CoberturaMinimaOK: true,
		}, ent.Recorte, central.ResumoConsumo{InvocacoesCoordenador: 10}, ent.Resumo)
		if compHist.Status != "inconclusiva" {
			t.Fatalf("comparação com base histórica %s deveria permanecer inconclusiva, veio %s", idHist, compHist.Status)
		}
	}

	// Compila o binário candidato atual (`orq` v19).
	binDir := t.TempDir()
	binV19 := filepath.Join(binDir, "orq-v19")
	if out, err := exec.Command("go", "build", "-o", binV19, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
	}

	// Se ORQ_TEST_BIN_V15 (binário real da #146, commit 3e3c44b) estiver presente, executa a
	// referência em binário e servidor v15 distintos com ambiente mínimo isolado (B8);
	// senão, rotula explicitamente como ref-mesmo-binario-v19.
	binV15 := strings.TrimSpace(os.Getenv("ORQ_TEST_BIN_V15"))
	usouBinarioV15 := false
	if binV15 != "" {
		if _, err := os.Stat(binV15); err == nil {
			usouBinarioV15 = true
		}
	}

	// ========================================================================
	// 2. FLUXO DE REFERÊNCIA: lista única de 3 US, dependência 203->201,
	//    textos posicionais no v15, exigindo saída 0 e 3/3 respostas reais (B7).
	// ========================================================================
	var cliRef *executorCLIReal
	var ondaRefID int64
	var relRef central.RelatorioConsumo
	esperadosUS := map[string]bool{"orq/201": true, "orq/202": true, "orq/203": true}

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

		// Prepara onda no v15 exclusivamente no ambiente isolado (B8) e exige sucesso em cada passo (B7).
		cmdReg := exec.Command(binV15, "coord", "registrar", "coord-t14", "--projeto", "orq", "--pane", "w1:p1")
		cmdReg.Env = envV15
		if out, err := cmdReg.CombinedOutput(); err != nil {
			t.Fatalf("v15 coord registrar: %v (%s)", err, string(out))
		}
		// B7: lista única das 3 US, dependência 203:201 e autorização mr-pronta idênticas ao candidato.
		cmdOnda := exec.Command(binV15, "--output", "json", "onda", "criar", "t14ref", "--nome", "t14ref",
			"--us", "orq/201,orq/202,orq/203", "--depende", "203:201", "--projeto", "orq", "--ate", "mr-pronta", "--ordem", "livre", "--coord", "coord-t14")
		cmdOnda.Env = envV15
		outO, errO := cmdOnda.CombinedOutput()
		if errO != nil {
			t.Fatalf("v15 onda criar: %v (%s)", errO, string(outO))
		}
		var oParsed struct {
			ID int64 `json:"id"`
			US []struct {
				Chave string `json:"chave"`
			} `json:"us"`
		}
		if err := json.Unmarshal(outO, &oParsed); err != nil || oParsed.ID <= 0 {
			t.Fatalf("v15 onda criar JSON inválido: %v (%s)", err, string(outO))
		}
		ondaRefID = oParsed.ID
		// B7: textos posicionais exigidos pelo v15 e conferência obrigatória de saída 0.
		for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
			cP := exec.Command(binV15, "pend", "add", ref, "--tipo", "duvida", "Pendência "+ref, "--coord", "coord-t14")
			cP.Env = envV15
			if outP, errP := cP.CombinedOutput(); errP != nil {
				t.Fatalf("v15 pend add %s falhou: %v (%s)", ref, errP, string(outP))
			}
		}

		errRespCh := make(chan error, 3)
		var wgV15 sync.WaitGroup
		wgV15.Add(1)
		go func() {
			defer wgV15.Done()
			for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
				time.Sleep(150 * time.Millisecond)
				cR := exec.Command(binV15, "pend", "responder", ref+"#P1", "ok-local")
				cR.Env = envV15
				if outR, errR := cR.CombinedOutput(); errR != nil {
					errRespCh <- fmt.Errorf("v15 pend responder %s: %v (%s)", ref, errR, string(outR))
				}
			}
		}()

		for _, ref := range []string{"orq/201", "orq/202", "orq/203"} {
			for _, args := range [][]string{
				{"--output", "json", "snapshot"},
				{"--output", "json", "onda", "ver", fmt.Sprint(ondaRefID)},
				{"--output", "json", "onda", "proxima", fmt.Sprint(ondaRefID)},
				{"--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRefID)},
			} {
				if _, errOut, rc := cliRef.rodar(t, "despacho", ref, args...); rc != 0 {
					t.Fatalf("v15 despacho %v rc=%d stderr=%s", args, rc, string(errOut))
				}
			}
		}

		recebidasV15 := map[string]bool{}
		for prazo := time.Now().Add(8 * time.Second); len(recebidasV15) < 3 && time.Now().Before(prazo); {
			if _, errOut, rc := cliRef.rodar(t, "espera", "orq/201", "--output", "json", "snapshot"); rc != 0 {
				t.Fatalf("v15 espera snapshot rc=%d stderr=%s", rc, string(errOut))
			}
			outP, errOut, rc := cliRef.rodar(t, "espera", "orq/201", "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRefID))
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
		// B7: atestar no estado real que todas as 3 US esperadas foram respondidas e recebidas no v15.
		for uExp := range esperadosUS {
			if !recebidasV15[uExp] {
				t.Fatalf("B7 referência v15: US %s ausente nas respostas recebidas (%v)", uExp, recebidasV15)
			}
		}

		loteRef, err := consumo.ExtrairDeReader(bytes.NewReader(cliRef.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("Extrair ref v15: %v", err)
		}
		bancoAgg := pgteste.Novo(t)
		stAgg, _ := central.Open(ctx, bancoAgg)
		defer stAgg.Close()
		cAgg, _ := stAgg.RegistrarCoord(ctx, central.Registro{Nome: "agg", Projeto: "orq", Pane: "w1:p1"})
		oAgg, _ := stAgg.CriarOnda(ctx, cAgg, central.NovaOnda{Nome: "agg", Titulo: "Agg", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "orq", Ref: 201}, {Projeto: "orq", Ref: 202}, {Projeto: "orq", Ref: 203}}})
		_, _ = stAgg.RegistrarConsumo(ctx, &cAgg, oAgg.ID, loteRef)
		relRef, _ = stAgg.ConsultarConsumo(ctx, &cAgg, central.FiltroConsumo{OndaID: oAgg.ID})
	} else {
		_, stRef, envRef, coordRef, ondaRef, ussRef := montarAmbienteCLI(t, binV19)
		anaRef, _ := stRef.GarantirUsuario(ctx, "ana", "Ana")
		ctxAnaRef := central.ComUsuario(ctx, anaRef)
		cliRef = &executorCLIReal{bin: binV19, env: envRef, sessaoID: "sess-ref-mesmo-binario-v19"}
		ondaRefID = ondaRef.ID

		errRespCh := make(chan error, 3)
		var wgRef sync.WaitGroup
		wgRef.Add(1)
		go func() {
			defer wgRef.Done()
			for _, u := range ussRef {
				time.Sleep(150 * time.Millisecond)
				if _, err := stRef.ResponderPendencia(ctxAnaRef, &coordRef, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok-local", Por: "local"}); err != nil {
					errRespCh <- err
				}
			}
		}()
		for _, u := range ussRef {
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
		}
		recebidasRef := map[string]bool{}
		for prazo := time.Now().Add(8 * time.Second); len(recebidasRef) < 3 && time.Now().Before(prazo); {
			if _, errOut, rc := cliRef.rodar(t, "espera", ussRef[0].Chave(), "--output", "json", "snapshot"); rc != 0 {
				t.Fatalf("ref espera snapshot rc=%d stderr=%s", rc, string(errOut))
			}
			outP, errOut, rc := cliRef.rodar(t, "espera", ussRef[0].Chave(), "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRef.ID))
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
		for uExp := range esperadosUS {
			if !recebidasRef[uExp] {
				t.Fatalf("B7 referência: US %s ausente nas respostas recebidas", uExp)
			}
		}

		loteRef, err := consumo.ExtrairDeReader(bytes.NewReader(cliRef.buf.Bytes()), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("Extrair ref: %v", err)
		}
		if _, err := stRef.RegistrarConsumo(ctxAnaRef, &coordRef, ondaRef.ID, loteRef); err != nil {
			t.Fatalf("RegistrarConsumo ref: %v", err)
		}
		relRef, err = stRef.ConsultarConsumo(ctxAnaRef, &coordRef, central.FiltroConsumo{OndaID: ondaRef.ID})
		if err != nil {
			t.Fatalf("ConsultarConsumo ref: %v", err)
		}
	}

	// ========================================================================
	// 3. FLUXO CANDIDATO (v19): contexto compacto (#147), espera por eventos +
	//    confirmação auditada com custo medido separadamente (#149), ciclo real
	//    de despacho/transição/revisão independente controlada (#148) e
	//    contabilidade independente de subprocessos Herdr/Forja (B7).
	// ========================================================================
	_, stCand, envCand, coordCand, ondaCand, ussCand := montarAmbienteCLI(t, binV19)
	anaCand, _ := stCand.GarantirUsuario(ctx, "ana", "Ana")
	ctxAnaCand := central.ComUsuario(ctx, anaCand)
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

	// Fase despacho (#147): 1 contexto compacto da onda.
	_, errCtx, rcCtx := cliCand.rodar(t, "despacho", ussCand[0].Chave(), "--output", "json", "onda", "contexto", fmt.Sprint(ondaCand.ID))
	if rcCtx != 0 {
		t.Fatalf("cand onda contexto rc=%d stderr=%s", rcCtx, string(errCtx))
	}

	// Fase espera (#149): acompanhamento real com confirmação paga no custo real da CLI.
	pendRecebidas := map[string]string{} // US -> evento_uid
	uidsConfirmados := map[string]bool{}
	var latenciasEntregaMS []int64
	for prazo := time.Now().Add(8 * time.Second); len(pendRecebidas) < 3 && time.Now().Before(prazo); {
		outA, errA, rcA := cliCand.rodar(t, "espera", ussCand[0].Chave(), "--output", "json",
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
			if ev.Tipo == central.TipoEventoPendenciaRespondida && ev.US != "" {
				if _, ja := pendRecebidas[ev.US]; !ja {
					pendRecebidas[ev.US] = ev.EventoUID
					uidsConfirmados[ev.EventoUID] = true
					injMu.Lock()
					if tInj, ok := injetadosEm[ev.US]; ok {
						lat := agoraEnt.Sub(tInj).Milliseconds()
						if lat < 0 {
							lat = 0
						}
						latenciasEntregaMS = append(latenciasEntregaMS, lat)
					}
					injMu.Unlock()
				}
			}
		}
	}
	wgCand.Wait()
	close(errCandResp)
	for errR := range errCandResp {
		t.Fatal(errR)
	}

	// B7: contabilização independente de IDs produzidos na Store vs entregues/confirmados no consumidor.
	rFonte, err := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-fonte-independente", OndaID: ondaCand.ID, SomenteLeituraPura: true,
	})
	if err != nil {
		t.Fatalf("fonte independente: %v", err)
	}
	uidsProduzidos := map[string]string{} // evento_uid -> US
	for _, ev := range rFonte.Eventos {
		if ev.Tipo == central.TipoEventoPendenciaRespondida {
			uidsProduzidos[ev.EventoUID] = ev.US
		}
	}
	var perdidos int64
	for uid := range uidsProduzidos {
		if !uidsConfirmados[uid] {
			perdidos++
		}
	}
	if len(uidsProduzidos) != 3 || perdidos != 0 {
		t.Fatalf("B7 controle de perda por ID independente falhou: produzidos=%d confirmados=%d perdidos=%d",
			len(uidsProduzidos), len(uidsConfirmados), perdidos)
	}

	// Auditoria pós-confirmação do consumidor t14-audit.
	rAudit, err := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-audit", OndaID: ondaCand.ID, SomenteLeituraPura: true,
	})
	if err != nil {
		t.Fatalf("auditoria pós-confirmação: %v", err)
	}
	if rAudit.CursorConfirmado == 0 || rAudit.CursorConfirmado < rAudit.MaxSeqAtual || len(rAudit.Eventos) != 0 {
		t.Fatalf("B7: confirmação de cursor não comprovada: cursor=%d max=%d pendentes=%d",
			rAudit.CursorConfirmado, rAudit.MaxSeqAtual, len(rAudit.Eventos))
	}

	// B7: medição separada do custo interno da confirmação + controle negativo sem confirmação.
	rSemAck, err := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-sem-ack", OndaID: ondaCand.ID, OferecerLote: true,
	})
	if err != nil || len(rSemAck.Eventos) != 3 {
		t.Fatalf("controle sem confirmação: %+v err=%v", rSemAck, err)
	}
	rSemAckCheck, _ := stCand.ConsultarAcompanhamento(ctxAnaCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-sem-ack", OndaID: ondaCand.ID, SomenteLeituraPura: true,
	})
	if rSemAckCheck.CursorConfirmado != 0 || len(rSemAckCheck.Eventos) != 3 {
		t.Fatalf("B7 controle negativo sem confirmação falhou: cursor=%d pendentes=%d", rSemAckCheck.CursorConfirmado, len(rSemAckCheck.Eventos))
	}
	tIniAck := time.Now()
	ackRes, err := stCand.ConfirmarCursorAcompanhamento(ctxAnaCand, central.PedidoConfirmacaoCursor{
		Consumidor: "t14-sem-ack", OndaID: ondaCand.ID, GeracaoHistoria: rSemAck.GeracaoHistoria,
		EsperadoSeq: rSemAck.CursorConfirmado, ConfirmarSeq: rSemAck.OferecidoAteSeq, LoteID: rSemAck.LoteID,
	})
	custoAckUS := time.Since(tIniAck).Microseconds()
	if err != nil || !ackRes.Alterado || ackRes.UltimoSeq != rSemAck.OferecidoAteSeq {
		t.Fatalf("B7 medição separada da confirmação falhou: %+v err=%v", ackRes, err)
	}

	// B7: execução real do ciclo completo da #148 (despacho, transição, revisão independente controlada,
	// controles negativos e contabilidade independente de Herdr/Forja/Git/Seletor/Validador).
	ciclo148 := executarCicloDespachoTransicaoInstrumentado(t, ctxAnaCand, stCand, coordCand, ondaCand, ussCand)
	if ciclo148.DespachosExec != 3 || ciclo148.TransicoesRev != 3 || ciclo148.RevisoesIndepOK != 3 || ciclo148.ControlesNegativos != 3 {
		t.Fatalf("B7 ciclo #148 incompleto: %+v", ciclo148)
	}
	if ciclo148.ChamadasHerdr == 0 || ciclo148.ChamadasForja == 0 || ciclo148.ChamadasValidador == 0 {
		t.Fatalf("B7 contadores independentes de subprocessos zerados: %+v", ciclo148)
	}

	// Registra métricas internas reais (custos internos do ciclo + amostras individuais de latência).
	_, _ = stCand.RegistrarMetricaAcompanhamento(ctxAnaCand, central.AmostraMetricaAcompanhamento{
		ChaveAmostra:        "t14-custos-internos-148",
		OndaID:              ondaCand.ID,
		Origem:              "daemon",
		ChamadasHerdr:       ciclo148.ChamadasHerdr,
		ChamadasForjaGitHub: ciclo148.ChamadasForja,
	})
	for idx, lat := range latenciasEntregaMS {
		l := lat
		_, _ = stCand.RegistrarMetricaAcompanhamento(ctxAnaCand, central.AmostraMetricaAcompanhamento{
			ChaveAmostra:      fmt.Sprintf("t14-lat-%d", idx),
			OndaID:            ondaCand.ID,
			Origem:            "consumidor",
			LatenciaEntregaMS: &l,
			EventosEmitidos:   1,
			EventosPerdidos:   perdidos,
		})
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
	metInterna, err := stCand.ConsultarMetricasAcompanhamento(ctxAnaCand, central.FiltroMetricasAcompanhamento{OndaID: ondaCand.ID})
	if err != nil {
		t.Fatalf("ConsultarMetricasAcompanhamento: %v", err)
	}
	if metInterna.ChamadasHerdr != ciclo148.ChamadasHerdr || metInterna.ChamadasForjaGitHub != ciclo148.ChamadasForja ||
		metInterna.EventosEmitidos != 3 || metInterna.EventosPerdidos != 0 {
		t.Fatalf("B7 divergência entre contadores independentes e métricas na Store: met=%+v ciclo148=%+v", metInterna, ciclo148)
	}

	// 4. Comparação oficial via central.CompararConsumo SEM preencher qualidade de LLM a priori:
	//    Tokens permanecem nil e QualidadeCompletaVerificav permanece false no extrator CLI sem LLM real,
	//    mantendo o veredito oficial `inconclusiva` para as metas conjuntas (B7).
	refLabel := "ref-mesmo-binario-v19"
	if usouBinarioV15 {
		refLabel = "ref-binario-v15-real"
	}
	recRef := central.RecorteDeRelatorio(refLabel, "onda", relRef)
	recCand := central.RecorteDeRelatorio("cand-binario-v19-real", "onda", relCand)
	comp := central.CompararConsumo(recCand, recRef, relCand.Resumo, relRef.Resumo)
	if comp.Status != "inconclusiva" {
		t.Fatalf("B7: sem LLM real no cenário automatizado, CompararConsumo deve permanecer inconclusiva, veio %s", comp.Status)
	}
	if relCand.Resumo.Tokens.Entrada != nil || relCand.Resumo.Tokens.Saida != nil {
		t.Fatalf("tokens não devem ser fabricados em execução CLI pura: %+v", relCand.Resumo.Tokens)
	}

	redInv := float64(relRef.Resumo.InvocacoesCoordenador-relCand.Resumo.InvocacoesCoordenador) / float64(relRef.Resumo.InvocacoesCoordenador) * 100
	redChars := float64(*relRef.Resumo.CharsRespostaTotal-*relCand.Resumo.CharsRespostaTotal) / float64(*relRef.Resumo.CharsRespostaTotal) * 100
	t.Logf("T14 (%s vs cand-v19): invocacoes ref=%d cand=%d delta_aritm=%.2f%% | chars ref=%d cand=%d delta_aritm=%.2f%% | tempo_ms ref=%d cand=%d | ack_us=%d | comparador_oficial=%s (motivos=%v) | cursor=%d/%d | perdidos=%d | lat_ms=%v | ciclo148(desp=%d,tr=%d,rev=%d,neg=%d,herdr=%d,forja=%d,git=%d,val=%d)",
		refLabel,
		relRef.Resumo.InvocacoesCoordenador, relCand.Resumo.InvocacoesCoordenador, redInv,
		*relRef.Resumo.CharsRespostaTotal, *relCand.Resumo.CharsRespostaTotal, redChars,
		*relRef.Resumo.TempoOcupadoMS, *relCand.Resumo.TempoOcupadoMS,
		custoAckUS,
		comp.Status, comp.MotivosIncompatibilidad,
		rAudit.CursorConfirmado, rAudit.MaxSeqAtual,
		perdidos, latenciasEntregaMS,
		ciclo148.DespachosExec, ciclo148.TransicoesRev, ciclo148.RevisoesIndepOK, ciclo148.ControlesNegativos,
		ciclo148.ChamadasHerdr, ciclo148.ChamadasForja, ciclo148.ChamadasGit, ciclo148.ChamadasValidador)
}
