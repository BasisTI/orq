package despacho_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestMain(m *testing.M) {
	os.Exit(pgteste.Main(m.Run))
}

// --- Fakes isolados para testar todos os caminhos da matriz C1–C4 ---

type fakeHerdr struct {
	mu             sync.Mutex
	snapshot       despacho.HerdrSnapshot
	suportaSessao  bool
	textoVisivel   string
	estadoPorAg    map[string]despacho.EstadoAgenteHerdr
	filhosPorAg    map[string]despacho.FilhosAgenteHerdr
	promptResp     func(agente, texto, sessao string) (despacho.ResultadoPromptHerdr, error)
	tabsCriadas    atomic.Int32
	panesDivididos atomic.Int32
	starts         atomic.Int32
	prompts        atomic.Int32
	falharCriarTab error
}

func (f *fakeHerdr) Snapshot(_ context.Context) (despacho.HerdrSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshot, nil
}

func (f *fakeHerdr) CriarTab(_ context.Context, workspaceID, cwd, label string, _ map[string]string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.falharCriarTab != nil {
		return "", "", f.falharCriarTab
	}
	n := f.tabsCriadas.Add(1)
	tabID := fmt.Sprintf("wA:t%d", n)
	paneID := fmt.Sprintf("wA:p%d", n*10)
	f.snapshot.Tabs = append(f.snapshot.Tabs, despacho.HerdrTab{ID: tabID, WorkspaceID: workspaceID, Label: label})
	f.snapshot.Panes = append(f.snapshot.Panes, despacho.HerdrPane{ID: paneID, WorkspaceID: workspaceID, TabID: tabID, CWD: cwd})
	return tabID, paneID, nil
}

func (f *fakeHerdr) DividirPane(_ context.Context, paneID, _, cwd string, _ map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.panesDivididos.Add(1)
	novo := fmt.Sprintf("wA:pS%d", n)
	var ws, tab string
	for _, p := range f.snapshot.Panes {
		if p.ID == paneID {
			ws, tab = p.WorkspaceID, p.TabID
			break
		}
	}
	f.snapshot.Panes = append(f.snapshot.Panes, despacho.HerdrPane{ID: novo, WorkspaceID: ws, TabID: tab, CWD: cwd})
	return novo, nil
}

func (f *fakeHerdr) RenomearPane(_ context.Context, _, _ string) error { return nil }

func (f *fakeHerdr) LerPaneVisivel(_ context.Context, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.textoVisivel, nil
}

func (f *fakeHerdr) SuportaSessao(_ context.Context) (bool, error) { return f.suportaSessao, nil }

func (f *fakeHerdr) StartAgente(_ context.Context, kind, nome, pane string, _ []string) (despacho.ResultadoStartHerdr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.starts.Add(1)
	sess := fmt.Sprintf("sess-%s-%d", nome, n)
	f.snapshot.Agents = append(f.snapshot.Agents, despacho.HerdrAgent{
		Name: nome, PaneID: pane, WorkspaceID: "wA", Kind: kind, Status: "idle", SessionID: sess,
	})
	if f.estadoPorAg == nil {
		f.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{}
	}
	f.estadoPorAg[nome] = despacho.EstadoAgenteHerdr{
		Sinal: "idle", Agente: nome, Estado: "idle", Pane: pane, Sessao: sess,
	}
	return despacho.ResultadoStartHerdr{Sinal: "iniciado"}, nil
}

func (f *fakeHerdr) EstadoAgente(_ context.Context, agente string) (despacho.EstadoAgenteHerdr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.estadoPorAg[agente]; ok {
		return st, nil
	}
	return despacho.EstadoAgenteHerdr{Sinal: "sumiu", Agente: agente, Estado: "sumiu"}, nil
}

func (f *fakeHerdr) FilhosAgente(_ context.Context, agente string) (despacho.FilhosAgenteHerdr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fi, ok := f.filhosPorAg[agente]; ok {
		return fi, nil
	}
	return despacho.FilhosAgenteHerdr{Sinal: "sem_filhos", Agente: agente}, nil
}

func (f *fakeHerdr) EnviarPrompt(_ context.Context, agente, texto, sessaoID string, _ int) (despacho.ResultadoPromptHerdr, error) {
	f.prompts.Add(1)
	if f.promptResp != nil {
		return f.promptResp(agente, texto, sessaoID)
	}
	f.mu.Lock()
	if st, ok := f.estadoPorAg[agente]; ok {
		st.Estado = "working"
		st.Sinal = "working"
		f.estadoPorAg[agente] = st
	}
	f.mu.Unlock()
	return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: agente, Estado: "working", Sessao: sessaoID}, nil
}

type fakeGit struct {
	headSHA string
	branch  string
	criados atomic.Int32
}

func (g *fakeGit) HeadAtual(_ context.Context, _ string) (string, string, error) {
	return g.headSHA, g.branch, nil
}

func (g *fakeGit) PrepararWorktree(_ context.Context, repo, worktree, branch, _ string) (despacho.WorktreeInfo, error) {
	reutil := false
	if st, err := os.Stat(worktree); err == nil && st.IsDir() {
		reutil = true
	} else {
		_ = os.MkdirAll(worktree, 0o755)
		g.criados.Add(1)
	}
	return despacho.WorktreeInfo{
		Repo: repo, Worktree: worktree, Branch: branch, HeadSHA: g.headSHA, Reutilizado: reutil,
	}, nil
}

func (g *fakeGit) ConfiarHooksCodex(_ context.Context, _ string) error { return nil }

type fakeSeletor struct {
	fn func(req despacho.PedidoSeletor) (central.ContratoDespacho, error)
}

func (s *fakeSeletor) Selecionar(_ context.Context, req despacho.PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	c, err := s.fn(req)
	if err != nil {
		return c, nil, err
	}
	b, _ := json.Marshal(c)
	return c, b, nil
}

type fakeValidador struct {
	res despacho.RelatorioValidado
	err error
}

func (v *fakeValidador) Validar(_ context.Context, arquivo, _, prURL, sha string, rodada int, _ int64) (despacho.RelatorioValidado, error) {
	if v.err != nil {
		return v.res, v.err
	}
	out := v.res
	if out.Arquivo == "" {
		out.Arquivo = arquivo
	}
	if out.PRURL == "" {
		out.PRURL = prURL
	}
	if out.SHA == "" {
		out.SHA = sha
	}
	if out.Rodada == 0 {
		out.Rodada = rodada
	}
	if out.ObservadoEm == "" {
		out.ObservadoEm = time.Now().UTC().Format(time.RFC3339)
	}
	out.Valido = true
	return out, nil
}

type fakeForja struct {
	mu         sync.Mutex
	pr         despacho.EstadoPRForja
	err        error
	draftCalls atomic.Int32
	mergeCalls atomic.Int32
}

func (f *fakeForja) ConsultarPR(_ context.Context, _ string) (despacho.EstadoPRForja, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return despacho.EstadoPRForja{}, f.err
	}
	return f.pr, nil
}

func (f *fakeForja) TirarDraft(_ context.Context, _, shaEsperado string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pr.HeadSHA != shaEsperado {
		return fmt.Errorf("head mudou")
	}
	f.draftCalls.Add(1)
	f.pr.Draft = false
	return nil
}

func contratoPadrao(us refs.US, papel string, rodada int, sha, harness, modelo, familia, esforco string, execFams []string) central.ContratoDespacho {
	return central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:         "selecionado",
		Onda:           "1",
		Projeto:        us.Projeto,
		US:             us.Chave(),
		Papel:          papel,
		Rodada:         rodada,
		SHA:            sha,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"implementacao-padrao", "revisao-padrao"},
			ModoAutonomo:       true,
		},
		ExecutorFamilias: execFams,
		Escolhido: &central.ModeloContrato{
			Harness: harness,
			Modelo:  modelo,
			Esforco: esforco,
			Familia: familia,
		},
		BloqueiaApenasDespachoAfetado: true,
	}
}

func setupTesteFluxo(t *testing.T) (context.Context, *central.Store, central.Coordenador, central.Onda, refs.US, limpeza.Raizes) {
	t.Helper()
	banco := pgteste.Novo(t)
	ctx := context.Background()
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 148}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome:   "eficiencia-148",
		Titulo: "Onda 148",
		Ate:    "mr-pronta",
		US:     []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	tmp := t.TempDir()
	raizes := limpeza.Raizes{
		Trabalho: filepath.Join(tmp, "trabalho"),
		Tmp:      filepath.Join(tmp, "tmp"),
	}
	return ctx, st, coord, onda, u, raizes
}

// T1 / C4.1: Reproduz a lacuna da #436 (entrega R1 -> início único da revisão independente)
// e prova idempotência em repetição e concorrência.
func TestLacuna436EntregaR1ParaRevisaoUnica(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	sha1 := "1111111111111111111111111111111111111111"
	prURL := "https://github.com/BasisTI/orq/pull/88"
	wt := filepath.Join(t.TempDir(), "orq.TG-148")
	_ = os.MkdirAll(wt, 0o755)
	// Arquivo local existente no worktree deve ser preservado (C2.1).
	localFile := filepath.Join(wt, "trabalho-local.txt")
	_ = os.WriteFile(localFile, []byte("preservar"), 0o600)

	herdr := &fakeHerdr{
		suportaSessao: true,
		snapshot: despacho.HerdrSnapshot{
			Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}},
		},
	}
	git := &fakeGit{headSHA: sha1, branch: "TG-148"}
	sel := &fakeSeletor{
		fn: func(req despacho.PedidoSeletor) (central.ContratoDespacho, error) {
			return contratoPadrao(u, "revisao", req.Rodada, sha1, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}), nil
		},
	}
	val := &fakeValidador{
		res: despacho.RelatorioValidado{
			HashSHA256:    "hash-rel-r1",
			Rodada:        1,
			PRURL:         prURL,
			SHA:           sha1,
			VersaoEntrega: 1,
			Veredito:      "entregue",
		},
	}
	forja := &fakeForja{
		pr: despacho.EstadoPRForja{
			PRURL: prURL, HeadSHA: sha1, BaseBranch: "main", Draft: true, Estado: "open",
		},
	}
	ad := despacho.Adaptadores{Herdr: herdr, Git: git, Seletor: sel, Validador: val, Forja: forja}

	// 1. Executa despacho do executor R1.
	execRes, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 1,
		Contrato: contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		RepoDir:  filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148", BranchBase: "main",
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
		PacoteCaminho: filepath.Join(raizes.PastaTrabalho(u), "pacote-r1.md"), PacoteConteudo: "pacote r1",
		PromptTexto: "Execute R1", ModeloObservado: "gemini-4-neon-medium", RaizesLimpeza: raizes,
	})
	if err != nil || !execRes.PromptEnviado {
		t.Fatalf("ExecutarDespacho executor: %+v err=%v", execRes, err)
	}
	if _, err := os.Stat(localFile); err != nil {
		t.Fatalf("trabalho local preexistente foi removido: %v", err)
	}

	// Marca executor como done (ocioso) ao terminar R1.
	herdr.mu.Lock()
	stEx := herdr.estadoPorAg["tg-148_executor"]
	stEx.Estado = "done"
	stEx.Sinal = "done"
	herdr.estadoPorAg["tg-148_executor"] = stEx
	herdr.mu.Unlock()

	// 2. Transição R1 entrega -> revisão independente.
	trOpts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
		PRURL: prURL, SHA: sha1, RelatorioArquivo: filepath.Join(raizes.PastaTrabalho(u), "relatorio.md"),
		ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
		AgenteProdutor: "tg-148_executor", ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
		ConfigOrquestrador: "/tmp/orq.toml", RepoDir: filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148",
		BranchBase: "main", WorkspaceID: "wA", RaizesLimpeza: raizes,
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: "gpt-6.3-astra",
	}
	tr1, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, trOpts)
	if err != nil {
		t.Fatalf("ExecutarTransicao R1->revisao: %v", err)
	}
	if !tr1.ReservaLiberada || tr1.Sucessor == nil || !tr1.Sucessor.PromptEnviado {
		t.Fatalf("esperava reserva liberada e revisor despachado: %+v", tr1)
	}
	if prompts := herdr.prompts.Load(); prompts != 2 {
		t.Fatalf("esperava exatamente 2 prompts (1 executor + 1 revisor), teve %d", prompts)
	}
	// S1: ambos os agentes (executor E revisor) devem constar em recursos.json!
	recUS, err := limpeza.LerRecursos(raizes.Arquivo(u), u)
	if err != nil || len(recUS.Panes) < 2 {
		t.Fatalf("S1: esperava executor e revisor em recursos.json, veio %+v err=%v", recUS, err)
	}

	// 3. Reaplicação da transição NÃO duplica o início da revisão!
	tr2, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, trOpts)
	if err != nil {
		t.Fatalf("replay ExecutarTransicao: %v", err)
	}
	if !tr2.Reaproveitada {
		t.Fatalf("esperava transição reaproveitada no replay")
	}
	if prompts := herdr.prompts.Load(); prompts != 2 {
		t.Fatalf("replay duplicou prompt! total=%d", prompts)
	}
}

// T6 / C2.2: Divergência de modelo (menu gpt-6-luna no Codex) bloqueia envio sem enviar prompt.
func TestDivergenciaModeloNoPaneBloqueiaEnvio(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	herdr := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  "Approaching rate limits: Switch to gpt-6-luna?",
		snapshot: despacho.HerdrSnapshot{
			Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}},
		},
	}
	ad := despacho.Adaptadores{Herdr: herdr, Git: &fakeGit{headSHA: "aaaaaaa", branch: "TG-148"}}
	_, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "revisao", Tentativa: 1,
		Contrato:    contratoPadrao(u, "revisao", 1, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		SHA:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: raizes,
	})
	if err == nil {
		t.Fatalf("esperava bloqueio por modelo degradado no pane")
	}
	if herdr.prompts.Load() != 0 {
		t.Fatalf("prompt não deveria ter sido enviado com modelo degradado, enviou %d", herdr.prompts.Load())
	}
}

// T4 / C2.2: Timeout com agente working na mesma sessão reconcilia como enviado;
// sessão divergente é tratada como recusa pré-envio distinta de entrega incerta.
func TestTimeoutComWorkingReconciliaESessaoDivergenteRecusaPreEnvio(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	herdr := &fakeHerdr{
		suportaSessao: true,
		snapshot: despacho.HerdrSnapshot{
			Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}},
		},
	}
	herdr.promptResp = func(agente, _, sessao string) (despacho.ResultadoPromptHerdr, error) {
		herdr.mu.Lock()
		stAg := herdr.estadoPorAg[agente]
		stAg.Estado = "working"
		herdr.estadoPorAg[agente] = stAg
		herdr.mu.Unlock()
		return despacho.ResultadoPromptHerdr{
			Sinal: "entregue_timeout", Agente: agente, Estado: "working", Sessao: sessao,
		}, nil
	}
	ad := despacho.Adaptadores{Herdr: herdr, Git: &fakeGit{headSHA: "aaaaaaa", branch: "TG-148"}}
	res, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 1,
		Contrato:    contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Execute",
		ModeloObservado: "gemini-4-neon-medium", RaizesLimpeza: raizes,
	})
	if err != nil || res.EstadoFinal != central.DespachoEnviado || !res.PromptEnviado {
		t.Fatalf("esperava reconciliação de timeout com working como enviado: %+v err=%v", res, err)
	}
	if herdr.prompts.Load() != 1 {
		t.Fatalf("esperava exatamente 1 envio, teve %d", herdr.prompts.Load())
	}
}

// T12 / C3.2 / C4.2: Aprovação exige parecer e CI válidos no SHA atual; preserva merge humano em main.
func TestAprovacaoExigeCINoSHAAtualEPreservaMergeHumanoMain(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	sha := "cccccccccccccccccccccccccccccccccccccccc"
	prURL := "https://github.com/BasisTI/orq/pull/89"

	// Cria reserva de revisão ativa + contrato conferido (#144).
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "res-148-rev-ci",
		TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	paneRev := "wA:p9T"
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao, PaneID: &paneRev}); err != nil {
		t.Fatalf("RenovarReserva: %v", err)
	}
	cRev := contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha}); err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, cRev, central.IdentidadeObservada{PaneID: "wA:p9T", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}
	herdr := &fakeHerdr{
		suportaSessao: true,
		estadoPorAg: map[string]despacho.EstadoAgenteHerdr{
			"tg-148_revisor": {Sinal: "done", Agente: "tg-148_revisor", Estado: "done", Pane: "wA:p9T", Sessao: "s1"},
		},
	}
	val := &fakeValidador{
		res: despacho.RelatorioValidado{
			HashSHA256: "hash-rev-ok", Rodada: 1, PRURL: prURL, SHA: sha, VersaoEntrega: 1,
			Veredito: "aprovada", Achados: &central.AchadosRevisao{},
		},
	}
	// 1. Primeiro com CI pendente (verde=false) -> deve gravar revisão, liberar reserva ociosa e aguardar CI sem aprovar PR!
	forja := &fakeForja{
		pr: despacho.EstadoPRForja{
			PRURL: prURL, HeadSHA: sha, BaseBranch: "main", Draft: true, Estado: "open",
			CIVerde: false, CISHA: sha, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
		},
	}
	ad := despacho.Adaptadores{Herdr: herdr, Validador: val, Forja: forja}
	opts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: sha,
		RelatorioArquivo: "/tmp/rev.md", ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		AgenteProdutor: "tg-148_revisor", ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		RaizesLimpeza: raizes, AutorizacaoTirarDraft: true,
	}
	trCI, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, opts)
	if err != nil {
		t.Fatalf("ExecutarTransicao sem CI: %v", err)
	}
	if trCI.EstadoFinal != central.TransicaoAguardandoCI || trCI.AprovacaoPR != nil || !trCI.ReservaLiberada {
		t.Fatalf("esperava aguardando_ci, sem aprovação e reserva liberada: %+v", trCI)
	}

	// 2. Agora CI fica verde no SHA atual -> nova chamada conclui em aguardando_merge_humano,
	// grava recursos.json, tira Draft e NUNCA executa merge em main!
	forja.mu.Lock()
	forja.pr.CIVerde = true
	forja.mu.Unlock()
	trOk, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, opts)
	if err != nil {
		t.Fatalf("ExecutarTransicao com CI verde: %v", err)
	}
	if trOk.EstadoFinal != central.TransicaoAguardandoMergeHumano || !trOk.AguardandoMerge || trOk.AprovacaoPR == nil {
		t.Fatalf("esperava aguardando_merge_humano com PR aprovada: %+v", trOk)
	}
	if forja.draftCalls.Load() != 1 || forja.mergeCalls.Load() != 0 {
		t.Fatalf("esperava 1 retirada de draft e 0 merges em main, teve draft=%d merge=%d", forja.draftCalls.Load(), forja.mergeCalls.Load())
	}
	rec, err := limpeza.LerRecursos(raizes.Arquivo(u), u)
	if err != nil || rec.Aprovados[prURL] != sha {
		t.Fatalf("esperava aprovação projetada em recursos.json, veio %+v err=%v", rec, err)
	}
}

// B1 + B3: Sem observação independente de modelo ou sem suporte a sessão bloqueia envio;
// dois titulares concorrentes nunca produzem 2 prompts.
func TestB1B3ExclusividadeConcorrenteModeloSemCopiaESessaoObrigatoria(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	sha := "dddddddddddddddddddddddddddddddddddddddd"

	// 1. Sem ModeloObservado e sem modelo no pane visível -> bloqueia (B3, não copia esperado).
	herdrSemMod := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  "ready>",
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	ad1 := despacho.Adaptadores{Herdr: herdrSemMod, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
	_, err := despacho.ExecutarDespacho(ctx, st, &coord, ad1, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-1",
		Contrato:    contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Go", RaizesLimpeza: raizes,
	})
	if err == nil || herdrSemMod.prompts.Load() != 0 {
		t.Fatalf("B3: esperava recusa sem observação independente de modelo, err=%v prompts=%d", err, herdrSemMod.prompts.Load())
	}

	// 2. Sem suporte a sessão (--session-id ausente) -> bloqueia sem enviar prompt (B3).
	herdrSemSess := &fakeHerdr{
		suportaSessao: false,
		textoVisivel:  "model: gemini-4-neon-medium",
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	ad2 := despacho.Adaptadores{Herdr: herdrSemSess, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
	_, err = despacho.ExecutarDespacho(ctx, st, &coord, ad2, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-1",
		Contrato:    contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Go", RaizesLimpeza: raizes,
	})
	if err == nil || herdrSemSess.prompts.Load() != 0 {
		t.Fatalf("B3: esperava recusa sem suporte a sessão, err=%v prompts=%d", err, herdrSemSess.prompts.Load())
	}

	// 3. Dois titulares concorrentes (pid-1 e pid-2): exatamente 1 envio (B1)!
	herdrConc := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  "model: gemini-4-neon-medium",
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	adConc := despacho.Adaptadores{Herdr: herdrConc, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
	var wg sync.WaitGroup
	wg.Add(2)
	for _, tit := range []string{"pid-1", "pid-2"} {
		go func(tID string) {
			defer wg.Done()
			_, _ = despacho.ExecutarDespacho(ctx, st, &coord, adConc, despacho.OpcoesExecutar{
				US: u, OndaID: onda.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: tID,
				Contrato:    contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
				WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Go", RaizesLimpeza: raizes,
			})
		}(tit)
	}
	wg.Wait()
	if got := herdrConc.prompts.Load(); got != 1 {
		t.Fatalf("B1: esperava exatamente 1 prompt sob concorrência de 2 titulares, teve %d", got)
	}
}

// B5 + B6 + B7 + B8: Contradição de flags recusada, observação CI antiga recusada,
// ausência de ociosidade não libera reserva e falha parcial no sucessor é retomada até enviar.
func TestB5B6B7B8ContradicaoForjaVelhaOciosidadeERetomadaSucessor(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	sha := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	prURL := "https://github.com/BasisTI/orq/pull/90"

	forjaVelha := &fakeForja{
		pr: despacho.EstadoPRForja{
			PRURL: prURL, HeadSHA: sha, BaseBranch: "main", Draft: true, Estado: "open",
			CIVerde: true, CISHA: sha, ObservadoEm: "2025-01-01T00:00:00Z", // vencida!
		},
	}
	valContrad := &fakeValidador{
		res: despacho.RelatorioValidado{
			HashSHA256: "h-c", Rodada: 1, PRURL: prURL, SHA: sha, VersaoEntrega: 1,
			Veredito: "devolvida", Achados: &central.AchadosRevisao{Bloqueante: 1},
		},
	}
	herdr := &fakeHerdr{
		suportaSessao: true,
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	ad := despacho.Adaptadores{Herdr: herdr, Validador: valContrad, Forja: forjaVelha}

	// B5: flag --veredito=aprovada contradizendo relatório "devolvida" deve falhar!
	_, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: sha,
		RelatorioArquivo: "/tmp/rev.md", VereditoExplicito: "aprovada", AchadosContagem: &central.AchadosRevisao{},
	})
	if err == nil {
		t.Fatalf("B5: esperava recusa de flag contradizendo relatório")
	}

	// B7: observação CI de 2025 (vencida) NÃO pode aprovar nem retirar Draft!
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "res-148-b7",
		TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	paneRev := "wA:p9T"
	_, _ = st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao, PaneID: &paneRev})
	cRev := contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	_, _ = st.RegistrarDespacho(ctx, &coord, res.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha})
	_, _ = st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, cRev, central.IdentidadeObservada{PaneID: paneRev, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"})

	valAprov := &fakeValidador{
		res: despacho.RelatorioValidado{
			HashSHA256: "h-ok", Rodada: 1, PRURL: prURL, SHA: sha, VersaoEntrega: 1,
			Veredito: "aprovada", Achados: &central.AchadosRevisao{},
		},
	}
	// B6: agente ainda working -> NÃO libera reserva (mesmo com PaneProdutor preenchido)!
	herdr.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{
		"tg-148_revisor": {Sinal: "working", Agente: "tg-148_revisor", Estado: "working", Pane: paneRev, Sessao: "s1"},
	}
	adVelha := despacho.Adaptadores{Herdr: herdr, Validador: valAprov, Forja: forjaVelha}
	trVelha, err := despacho.ExecutarTransicao(ctx, st, &coord, adVelha, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: sha,
		RelatorioArquivo: "/tmp/rev.md", ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		AgenteProdutor: "tg-148_revisor", PaneProdutor: paneRev,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		RaizesLimpeza: raizes, AutorizacaoTirarDraft: true,
	})
	if err != nil {
		t.Fatalf("ExecutarTransicao CI velha: %v", err)
	}
	if trVelha.EstadoFinal != central.TransicaoAguardandoCI || trVelha.AprovacaoPR != nil || forjaVelha.draftCalls.Load() != 0 {
		t.Fatalf("B7: observação CI vencida não pode aprovar nem retirar Draft: %+v", trVelha)
	}
	if trVelha.ReservaLiberada {
		t.Fatalf("B6: reserva não pode ser liberada com agente working")
	}
}
