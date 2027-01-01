package despacho_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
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
	envsTab        []map[string]string
	envsSplit      []map[string]string
	falharCriarTab error
}

func (f *fakeHerdr) Snapshot(_ context.Context) (despacho.HerdrSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshot, nil
}

func (f *fakeHerdr) CriarTab(_ context.Context, workspaceID, cwd, label string, env map[string]string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.falharCriarTab != nil {
		return "", "", f.falharCriarTab
	}
	copia := make(map[string]string, len(env))
	for k, v := range env {
		copia[k] = v
	}
	f.envsTab = append(f.envsTab, copia)
	n := f.tabsCriadas.Add(1)
	tabID := fmt.Sprintf("wA:t%d", n)
	paneID := fmt.Sprintf("wA:p%d", n*10)
	f.snapshot.Tabs = append(f.snapshot.Tabs, despacho.HerdrTab{ID: tabID, WorkspaceID: workspaceID, Label: label})
	f.snapshot.Panes = append(f.snapshot.Panes, despacho.HerdrPane{ID: paneID, WorkspaceID: workspaceID, TabID: tabID, CWD: cwd})
	return tabID, paneID, nil
}

func (f *fakeHerdr) DividirPane(_ context.Context, paneID, _, cwd string, env map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copia := make(map[string]string, len(env))
	for k, v := range env {
		copia[k] = v
	}
	f.envsSplit = append(f.envsSplit, copia)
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
			HashSHA256:    strings.Repeat("a", 64),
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
	if len(herdr.envsTab) != 1 || herdr.envsTab[0]["AI_MEMORY_SESSION_ORIGIN"] != "automation" || herdr.envsTab[0]["AI_MEMORY_AUTO_HANDOFF"] != "off" {
		t.Fatalf("CriarTab não repassou AI_MEMORY_* esperados: %+v", herdr.envsTab)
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

	ds, err := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{OndaID: onda.ID, Papel: "implementacao"})
	if err != nil || len(ds) != 1 || ds[0].EnviadoEm == nil {
		t.Fatalf("despacho: %+v %v", ds, err)
	}
	d := ds[0]
	obs := central.ObservacaoLocalAcompanhamento{OndaID: onda.ID, US: &u, Ciclo: d.Ciclo, Rodada: d.Rodada, Papel: d.Papel, ReservaID: execRes.ReservaID, ReservaGeracao: execRes.ReservaGeracao, DespachoID: d.ID, Tipo: central.TipoEventoRelatorioEntregue, OcorridoEm: *d.EnviadoEm, Evidencia: central.EvidenciaObservacaoLocal{SomenteMetrica: true, ModificadoEm: *d.EnviadoEm, RelatorioHash: val.res.HashSHA256, SHAAlvo: sha1, PRURL: prURL, VersaoEntrega: 1}}
	envio, err := time.Parse(time.RFC3339, *d.EnviadoEm)
	if err != nil {
		t.Fatal(err)
	}
	local := envio.In(time.FixedZone("local", -3*3600)).Format(time.RFC3339)
	anterior := envio.Format("2006-01-02T15:04:05") + "+03:00"
	bg := obs
	bg.Tipo = central.TipoEventoFimBackground
	bg.Evidencia = central.EvidenciaObservacaoLocal{FimTestesEm: anterior}
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, bg); err == nil {
		t.Fatal("fim anterior ao despacho")
	}
	bg.Evidencia.FimTestesEm = local
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, bg); err != nil {
		t.Fatal(err)
	}
	obs.Evidencia.PRURL = ""
	obs.Evidencia.ModificadoEm = anterior
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, obs); err == nil {
		t.Fatal("arquivo anterior ao despacho")
	}
	obs.Evidencia.ModificadoEm = local
	if _, novo, err := st.RegistrarObservacaoAcompanhamento(ctx, obs); err != nil || !novo {
		t.Fatalf("histórica inicial: %v %v", novo, err)
	}
	// Uma evidência exclusiva das métricas não confirma a entrega operacional
	// nem oculta o envio pendente no quadro de reconciliação da #168.
	quadro, err := st.ReconciliarEntregasOnda(ctx, central.PedidoEntregas{OndaID: onda.ID, Coordenador: coord.Nome})
	if err != nil || len(quadro.Entregas) != 1 || quadro.Entregas[0].DespachoID != d.ID || quadro.Entregas[0].Situacao != "em_andamento" {
		t.Fatalf("reconciliação após observação histórica: %+v %v", quadro.Entregas, err)
	}
	if _, err := st.AssinarCI(ctx, &coord, central.AssinaturaCI{MRURL: prURL, USProjeto: u.Projeto, USRef: u.Ref}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{Forja: "github", Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 88, MRURL: prURL, SHA: sha1, PipelineID: 9, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita}); err != nil {
		t.Fatal(err)
	}

	// 2. Transição R1 entrega -> revisão independente.
	trOpts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
		PRURL: prURL, SHA: sha1, RelatorioArquivo: filepath.Join(raizes.PastaTrabalho(u), "relatorio.md"),
		ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
		AgenteProdutor: "tg-148_executor", ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
		ConfigOrquestrador: "/tmp/orq.toml", RepoDir: filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148",
		BranchBase: "main", WorkspaceID: "wA", RaizesLimpeza: raizes,
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium",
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
	if len(herdr.envsSplit) != 1 || herdr.envsSplit[0]["AI_MEMORY_SESSION_ORIGIN"] != "automation" || herdr.envsSplit[0]["AI_MEMORY_AUTO_HANDOFF"] != "off" {
		t.Fatalf("DividirPane não repassou AI_MEMORY_* esperados: %+v", herdr.envsSplit)
	}
	// S1: ambos os agentes (executor E revisor) devem constar em recursos.json!
	recUS, err := limpeza.LerRecursos(raizes.Arquivo(u), u)
	if err != nil || len(recUS.Panes) < 2 {
		t.Fatalf("S1: esperava executor e revisor em recursos.json, veio %+v err=%v", recUS, err)
	}

	// A leitura após a liberação é só histórica. Nem o replay da entrega
	// nem o da transição podem gerar uma segunda decisão ou linha de tempo.
	obs.Evidencia.PRURL = prURL + "/files?view=1"
	for i := range 2 {
		ev, novo, err := st.RegistrarObservacaoAcompanhamento(ctx, obs)
		if err != nil || novo || ev.AcaoPossivel != "" {
			t.Fatalf("entrega histórica %d: %+v %v", i, ev, err)
		}
	}
	rel, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{OndaID: onda.ID})
	if err != nil || len(rel.Ciclos) != 1 {
		t.Fatalf("métricas: %+v %v", rel, err)
	}
	tempos := rel.Ciclos[0].TemposPorOnda[0]
	entregas, fins, filas := 0, 0, 0
	for _, m := range tempos.Marcos {
		switch m.Tipo {
		case "elegivel":
			filas++
		case "relatorio_disponivel":
			entregas++
			if m.Causa != nil || m.ModificadoEm == nil || *m.ModificadoEm != *d.EnviadoEm || strings.Count(m.Referencia, ":") != 2 {
				t.Fatalf("promoção %+v", m)
			}
		case "fim_testes":
			fins++
			if m.OrigemEm == nil || *m.OrigemEm != *d.EnviadoEm {
				t.Fatalf("fim %+v", m)
			}
		}
	}
	if entregas != 1 || fins != 1 || filas != 2 {
		t.Fatalf("marcos %+v", tempos.Marcos)
	}
	if tempos.Execucao.EstimativaS == nil || tempos.Execucao.Segundos != nil || tempos.EntregaAteTransicao.Pares != 1 {
		t.Fatalf("tempos: %+v", tempos)
	}
	obs.Ciclo++
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, obs); err == nil {
		t.Fatal("aceitou ciclo incorreto")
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
	trs, err := st.ConsultarTransicaoExecucao(ctx, &coord, central.FiltroTransicaoExecucao{OndaID: onda.ID})
	if err != nil || len(trs) != 1 {
		t.Fatalf("transições %d %v", len(trs), err)
	}
	if _, err := st.AtualizarTransicao(ctx, &coord, u, central.AtualizacaoTransicao{ID: trs[0].ID, TitularExecucao: trs[0].TitularExecucao, Estado: central.TransicaoSuperada}); err != nil {
		t.Fatal(err)
	}
	depois, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	if x := depois.Ciclos[0].TemposPorOnda[0]; x.EntregaAteTransicao.Pares != 0 || x.Execucao.EstimativaS == nil {
		t.Fatalf("transição superada ou perda da estimativa original: %+v", x)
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

// TestR3RegressoesB3B5B6B7S1S3S4 cobre as regressões diretas da revisão R2:
//   - B3: flag --modelo-observado contradizendo texto visível do pane é recusada (0 prompts);
//   - B5: parecer de revisão sem veredito/achados ou sem reserva produtora é recusado mesmo com flags, e v3 é preservada;
//   - B6: FilhosAgente com sinal "erro" e lista vazia não libera reserva produtora;
//   - B7: retomada de Draft quando CI fica vermelha no mesmo SHA mantém Draft (draftCalls == 0);
//   - S1: replay com HEAD alterado no worktree recusa com sha_local_divergente;
//   - S4: achado misto (corrigir_caso + decisao_humana) preserva ação técnica e troca técnica exige análise independente.
func TestR3RegressoesB3B5B6B7S1S3S4(t *testing.T) {
	shaA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	prURL := "https://github.com/BasisTI/orq/pull/95"

	t.Run("B3_ModeloContraditorio", func(t *testing.T) {
		ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
		herdrB3 := &fakeHerdr{
			suportaSessao: true,
			textoVisivel:  "model: gemini-4-neon-medium",
			snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
		}
		adB3 := despacho.Adaptadores{Herdr: herdrB3, Git: &fakeGit{headSHA: shaA, branch: "TG-148"}}
		_, err := despacho.ExecutarDespacho(ctx, st, &coord, adB3, despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, Rodada: 1, Papel: "revisao", Tentativa: 1, TitularExecucao: "pid-b3",
			SHA: shaA, PRURL: prURL,
			Contrato:    contratoPadrao(u, "revisao", 1, shaA, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise",
			ModeloObservado: "gpt-6.3-astra", EsforcoObservado: "medium", RaizesLimpeza: raizes,
		})
		if err == nil || !strings.Contains(err.Error(), "modelo_contraditorio") || herdrB3.prompts.Load() != 0 {
			t.Fatalf("B3: esperava modelo_contraditorio com 0 prompts, err=%v prompts=%d", err, herdrB3.prompts.Load())
		}
	})

	t.Run("S1_HeadAlteradoNoReplay", func(t *testing.T) {
		ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
		gitS1 := &fakeGit{headSHA: shaA, branch: "TG-148"}
		herdrS1 := &fakeHerdr{
			suportaSessao: true,
			textoVisivel:  "pronto>", // sem modelo na 1ª tentativa
			snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
		}
		adS1 := despacho.Adaptadores{Herdr: herdrS1, Git: gitS1}
		optsS1 := despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-s1",
			SHA: shaA, RepoDir: "/tmp/repo", WorktreeDir: "/tmp/wt", Branch: "TG-148", BranchBase: "main",
			Contrato:    contratoPadrao(u, "implementacao", 1, shaA, "agy", "gemini-4-neon-medium", "gemini", "", nil),
			WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Go", RaizesLimpeza: raizes,
		}
		if _, err := despacho.ExecutarDespacho(ctx, st, &coord, adS1, optsS1); err == nil {
			t.Fatalf("S1: primeira tentativa deveria parar por modelo ausente")
		}
		// Muda HEAD no worktree e torna modelo visível no replay.
		gitS1.headSHA = shaB
		herdrS1.textoVisivel = "model: gemini-4-neon-medium"
		if _, err := despacho.ExecutarDespacho(ctx, st, &coord, adS1, optsS1); err == nil || !strings.Contains(err.Error(), "sha_local_divergente") || herdrS1.prompts.Load() != 0 {
			t.Fatalf("S1: esperava sha_local_divergente no replay com 0 prompts, err=%v prompts=%d", err, herdrS1.prompts.Load())
		}
	})

	t.Run("B5_B6_B7_ParecerCompletoOciosidadeEDraftCIVermelha", func(t *testing.T) {
		ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
		forjaVerde := &fakeForja{
			pr: despacho.EstadoPRForja{
				PRURL: prURL, HeadSHA: shaA, BaseBranch: "main", Draft: true, Estado: "open",
				CIVerde: true, CISHA: shaA, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
			},
		}
		valIncompleto := &fakeValidador{
			res: despacho.RelatorioValidado{
				HashSHA256: "h-inc", Rodada: 1, PRURL: prURL, SHA: shaA, VersaoEntrega: 3,
				Veredito: "", Achados: nil,
			},
		}
		herdrErroFilhos := &fakeHerdr{
			suportaSessao: true,
			estadoPorAg: map[string]despacho.EstadoAgenteHerdr{
				"tg-148_revisor": {Sinal: "done", Agente: "tg-148_revisor", Estado: "done", Pane: "wA:p9T", Sessao: "s1"},
			},
			filhosPorAg: map[string]despacho.FilhosAgenteHerdr{
				"tg-148_revisor": {Sinal: "erro", Agente: "tg-148_revisor", Pane: "wA:p9T", Filhos: nil},
			},
		}
		adB5 := despacho.Adaptadores{Herdr: herdrErroFilhos, Validador: valIncompleto, Forja: forjaVerde}
		if _, err := despacho.ExecutarTransicao(ctx, st, &coord, adB5, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: shaA,
			RelatorioArquivo: "/tmp/rev-v3.md", VereditoExplicito: "aprovada", AchadosContagem: &central.AchadosRevisao{},
		}); err == nil || !strings.Contains(err.Error(), "veredito_ausente_no_relatorio") {
			t.Fatalf("B5: esperava recusa de parecer sem veredito mesmo com flag, veio: %v", err)
		}

		resRev, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
			Dono: coord.Nome, ChaveIdempotente: "res-r3-b6b7", TTLMS: 300000,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade rev: %v", err)
		}
		paneRev := "wA:p9T"
		_, _ = st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: resRev.ID, Dono: coord.Nome, Geracao: resRev.Geracao, PaneID: &paneRev})
		cRev := contratoPadrao(u, "revisao", 1, shaA, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
		_, _ = st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaA})
		_, _ = st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{PaneID: paneRev, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"})

		valV3 := &fakeValidador{
			res: despacho.RelatorioValidado{
				HashSHA256: "h-v3", Rodada: 1, PRURL: prURL, SHA: shaA, VersaoEntrega: 3,
				Veredito: "aprovada", Achados: &central.AchadosRevisao{},
			},
		}
		adB6B7 := despacho.Adaptadores{Herdr: herdrErroFilhos, Validador: valV3, Forja: forjaVerde}
		tr1, err := despacho.ExecutarTransicao(ctx, st, &coord, adB6B7, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: shaA,
			RelatorioArquivo: "/tmp/rev-v3.md", ReservaProdutoraID: &resRev.ID, ReservaProdutoraGeracao: &resRev.Geracao,
			AgenteProdutor: "tg-148_revisor", PaneProdutor: paneRev,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			RaizesLimpeza: raizes, AutorizacaoTirarDraft: true, PrecondicaoPendente: true,
		})
		if err != nil {
			t.Fatalf("ExecutarTransicao v3: %v", err)
		}
		if tr1.Transicao.VersaoEntrega != 3 {
			t.Fatalf("B5: esperava versão 3 preservada na transição, veio %d", tr1.Transicao.VersaoEntrega)
		}
		if tr1.ReservaLiberada {
			t.Fatalf("B6: FilhosAgente com sinal='erro' não pode liberar reserva produtora")
		}
		if forjaVerde.draftCalls.Load() != 0 {
			t.Fatalf("B7: pré-condição pendente não pode retirar Draft")
		}

		// Ao resolver pré-condição, CI fica vermelha no mesmo SHA -> retomada NÃO pode chamar TirarDraft!
		forjaVerde.pr.CIVerde = false
		tr2, err := despacho.ExecutarTransicao(ctx, st, &coord, adB6B7, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: shaA,
			RelatorioArquivo: "/tmp/rev-v3.md", ReservaProdutoraID: &resRev.ID, ReservaProdutoraGeracao: &resRev.Geracao,
			AgenteProdutor: "tg-148_revisor", PaneProdutor: paneRev,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			RaizesLimpeza: raizes, AutorizacaoTirarDraft: true, PrecondicaoPendente: false,
		})
		if err != nil {
			t.Fatalf("ExecutarTransicao replay CI vermelha: %v", err)
		}
		if forjaVerde.draftCalls.Load() != 0 || tr2.Transicao.DraftRemovido {
			t.Fatalf("B7: retomada com CI vermelha no mesmo SHA não pode retirar Draft (calls=%d, removed=%v)", forjaVerde.draftCalls.Load(), tr2.Transicao.DraftRemovido)
		}
	})

	t.Run("B8_RetomadaTelemetriaRevisaoInicio", func(t *testing.T) {
		ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
		herdr := &fakeHerdr{
			suportaSessao: true,
			textoVisivel:  "model: gemini-4-neon-medium",
			snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
		}
		seletor := &fakeSeletor{
			fn: func(despacho.PedidoSeletor) (central.ContratoDespacho, error) {
				return contratoPadrao(u, "revisao", 1, shaA, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}), nil
			},
		}
		forja := &fakeForja{
			pr: despacho.EstadoPRForja{
				PRURL: prURL, HeadSHA: shaA, BaseBranch: "main", Draft: true, Estado: "open",
				CIVerde: true, CISHA: shaA, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
			},
		}
		ad := despacho.Adaptadores{
			Herdr: herdr, Git: &fakeGit{headSHA: shaA, branch: "TG-148"}, Seletor: seletor, Forja: forja,
			Validador: &fakeValidador{res: despacho.RelatorioValidado{
				HashSHA256: "h-b8", Rodada: 1, PRURL: prURL, SHA: shaA, VersaoEntrega: 1, Veredito: "entregue",
			}},
		}
		// 1. Executa implementação normal.
		resExec, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-b8",
			Contrato:    contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
			WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Implemente", RaizesLimpeza: raizes,
		})
		if err != nil {
			t.Fatalf("ExecutarDespacho impl: %v", err)
		}
		herdr.mu.Lock()
		herdr.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{
			"tg-148_executor": {Sinal: "done", Agente: "tg-148_executor", Estado: "done", Pane: resExec.PaneID, Sessao: resExec.SessaoID},
		}
		herdr.textoVisivel = "model: gpt-6.3-astra medium"
		herdr.mu.Unlock()

		// 2. Wrapper que falha APENAS a 1ª gravação de revisao_inicio após envio confirmado do revisor!
		stWrap := &storeFalhaTelOnce{Central: st, tipoAlvo: "revisao_inicio"}
		optsTr := despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "implementacao", PRURL: prURL, SHA: shaA,
			RelatorioArquivo: "/tmp/impl.md", ReservaProdutoraID: &resExec.ReservaID, ReservaProdutoraGeracao: &resExec.ReservaGeracao,
			AgenteProdutor: "tg-148_executor", PaneProdutor: resExec.PaneID, TitularExecucao: "pid-b8",
			ConfigOrquestrador: "/tmp/orq.toml", WorkspaceID: "wA", RaizesLimpeza: raizes, PromptSucessorTexto: "Revise",
		}
		if _, err := despacho.ExecutarTransicao(ctx, stWrap, &coord, ad, optsTr); err == nil {
			t.Fatalf("B8: esperava erro na 1ª gravação de revisao_inicio")
		}
		if herdr.prompts.Load() != 2 {
			t.Fatalf("B8: esperava 2 prompts (impl + rev) após envio confirmado, teve %d", herdr.prompts.Load())
		}
		// 3. Replay recupera revisao_inicio, conclui a transição na Store e NÃO reenvia prompt!
		tr2, err := despacho.ExecutarTransicao(ctx, stWrap, &coord, ad, optsTr)
		if err != nil {
			t.Fatalf("B8: replay deveria recuperar revisao_inicio e concluir: %v", err)
		}
		if tr2.EstadoFinal != central.TransicaoConcluida || tr2.Transicao.Estado != central.TransicaoConcluida {
			t.Fatalf("B8: transição deveria ficar concluida na Store após replay, veio %+v", tr2.Transicao)
		}
		if herdr.prompts.Load() != 2 {
			t.Fatalf("B8: replay não pode reenviar prompt (esperado 2, teve %d)", herdr.prompts.Load())
		}
		// O replay do cliente legado não pode duplicar linhas nem diário.
		o, err := st.VerOnda(ctx, onda.ID)
		if err != nil {
			t.Fatal(err)
		}
		cont := map[string]int{}
		for _, ev := range o.US[0].Telemetria {
			cont[ev.Tipo]++
			if len(ev.Chave) > 120 {
				t.Fatal("chave longa")
			}
		}
		if cont["despacho"] != 2 || cont["relatorio_disponivel"] != 1 || cont["revisao_inicio"] != 1 {
			t.Fatalf("duplicidade após replay: %+v", o.US[0].Telemetria)
		}
		diario, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: onda.ID})
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, ev := range diario {
			if ev.Tipo == "us.telemetria" {
				total++
			}
		}
		if total != len(o.US[0].Telemetria) {
			t.Fatalf("%d eventos para %d marcos", total, len(o.US[0].Telemetria))
		}
		if stWrap.tentativas.Load() != 2 {
			t.Fatalf("B8: esperava 2 tentativas de gravar revisao_inicio, teve %d", stWrap.tentativas.Load())
		}
	})

	t.Run("S4_MistoETrocaTecnicaComRetomada", func(t *testing.T) {
		ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
		resRev, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
			Dono: coord.Nome, ChaveIdempotente: "res-s4-r1", TTLMS: 300000,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade rev: %v", err)
		}
		paneRev := "wA:p9T"
		_, _ = st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: resRev.ID, Dono: coord.Nome, Geracao: resRev.Geracao, PaneID: &paneRev})
		cRev := contratoPadrao(u, "revisao", 1, shaA, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
		_, _ = st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaA})
		_, _ = st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{PaneID: paneRev, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"})

		forja := &fakeForja{
			pr: despacho.EstadoPRForja{
				PRURL: prURL, HeadSHA: shaA, BaseBranch: "main", Draft: true, Estado: "open",
				CIVerde: true, CISHA: shaA, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
			},
		}
		herdr := &fakeHerdr{
			suportaSessao: true,
			estadoPorAg: map[string]despacho.EstadoAgenteHerdr{
				"tg-148_revisor": {Sinal: "done", Agente: "tg-148_revisor", Estado: "done", Pane: paneRev, Sessao: "s1"},
			},
		}
		valDev := &fakeValidador{
			res: despacho.RelatorioValidado{
				HashSHA256: "h-s4", Rodada: 1, PRURL: prURL, SHA: shaA, VersaoEntrega: 1,
				Veredito: "devolvida", Achados: &central.AchadosRevisao{Bloqueante: 1, Serio: 1},
			},
		}
		ad := despacho.Adaptadores{Herdr: herdr, Validador: valDev, Forja: forja}
		// Caso misto: 1 classe técnica (1ª ocorrência -> corrigir_caso) + 1 decisão humana -> preserva ambos!
		trMisto, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: prURL, SHA: shaA,
			RelatorioArquivo: "/tmp/rev-s4.md", ReservaProdutoraID: &resRev.ID, ReservaProdutoraGeracao: &resRev.Geracao,
			AgenteProdutor: "tg-148_revisor", PaneProdutor: paneRev,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			AchadosLista: []despacho.AchadoEstruturado{
				{ClasseCausa: "bug_tecnico", Severidade: "bloqueante", Variante: "v1", Natureza: central.NaturezaRecorrenciaTecnica},
				{ClasseCausa: "regra_negocio", Severidade: "serio", Variante: "v1", Natureza: central.NaturezaRecorrenciaHumana, Justificativa: "escopo"},
			},
			RaizesLimpeza: raizes,
		})
		if err != nil {
			t.Fatalf("ExecutarTransicao misto: %v", err)
		}
		if trMisto.AcaoRecorrencia != "corrigir_caso" || !trMisto.TemDecisaoHumana {
			t.Fatalf("S4: esperava acao_recorrencia=corrigir_caso e tem_decisao_humana=true, veio %+v", trMisto)
		}
	})
}

type storeFalhaTelOnce struct {
	api.Central
	tipoAlvo   string
	tentativas atomic.Int32
}

func (s *storeFalhaTelOnce) RegistrarTelemetria(ctx context.Context, coord *central.Coordenador, ref refs.US, e central.NovoEventoTelemetria) (central.ResultadoTelemetria, error) {
	if e.Tipo == s.tipoAlvo {
		if s.tentativas.Add(1) == 1 {
			return central.ResultadoTelemetria{}, fmt.Errorf("falha_simulada_telemetria")
		}
	}
	return s.Central.RegistrarTelemetria(ctx, coord, ref, e)
}

func TestR3Devolucao171(t *testing.T) {
	const pr = "https://github.com/BasisTI/orq/pull/107"
	sha := strings.Repeat("a", 40)
	for _, modo := range []string{"automatico", "manual", "aprovada"} {
		t.Run(modo, func(t *testing.T) {
			c := prepararRevisaoR5(t, sha, func(c *cenarioRevisaoR5) {
				// A entrada pertence à implementação. A revisão depende da CI da sua PR.
				impl, r1 := "implementacao", 1
				if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.u, central.MudancaStatus{Status: "exec", Papel: &impl, Rodada: &r1}); err != nil {
					t.Fatal(err)
				}
				if _, err := c.st.IniciarTransicao(c.ctx, &c.coord, c.u, central.PedidoIniciarTransicao{OrigemEtapa: impl, Rodada: 1, PRURL: pr, SHA: sha, TitularExecucao: "teste", RelatorioHash: "h", Veredito: "entregue"}); err != nil {
					t.Fatal(err)
				}
				if _, err := c.st.AssinarCI(c.ctx, &c.coord, central.AssinaturaCI{MRURL: pr, USProjeto: c.u.Projeto, USRef: c.u.Ref}); err != nil {
					t.Fatal(err)
				}
				if _, err := c.st.RegistrarObservacaoCI(c.ctx, central.ObservacaoCI{Forja: "github", Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 107, MRURL: pr, SHA: sha, PipelineID: 107, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita}); err != nil {
					t.Fatal(err)
				}
			})
			papel, rodada := "revisao", 1
			if _, _, err := c.st.AtualizarStatus(c.ctx, &c.coord, c.u, central.MudancaStatus{Status: "rev", Papel: &papel, Rodada: &rodada}); err != nil {
				t.Fatal(err)
			}
			var ocupada central.Reserva
			if modo == "manual" {
				outra := refs.US{Projeto: "orq", Ref: 149}
				if _, err := c.st.AdicionarUS(c.ctx, &c.coord, c.onda.ID, central.NovaAdicao{US: []refs.US{outra}}); err != nil {
					t.Fatal(err)
				}
				if _, err := c.st.DefinirCapacidadeMaquina(c.ctx, 0, central.LimitesCapacidade{Executor: 1, Revisor: 4, BuildPesado: 3}); err != nil {
					t.Fatal(err)
				}
				var err error
				ocupada, err = c.st.ReservarCapacidade(c.ctx, &c.coord, central.PedidoReserva{OndaID: c.onda.ID, US: &outra, Classe: central.ClasseExecutor, Dono: c.coord.Nome, ChaveIdempotente: "sem-vaga"})
				if err != nil {
					t.Fatal(err)
				}
			}
			h := c.ad.Herdr.(*fakeHerdr)
			h.snapshot = despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}
			h.textoVisivel = "model: gemini-4-neon-medium"
			contrato := contratoPadrao(c.u, "implementacao", 2, "", "agy", "gemini-4-neon-medium", "gemini", "", nil)
			c.ad.Seletor = &fakeSeletor{fn: func(p despacho.PedidoSeletor) (central.ContratoDespacho, error) { return contrato, nil }}
			c.opts.ModoAutonomo = modo == "automatico"
			c.opts.ConfigOrquestrador = "/tmp/orq.toml"
			c.opts.WorkspaceID = "wA"
			c.opts.PromptSucessorTexto = "Corrigir R2"
			c.opts.ModeloObservadoSucessor = "gemini-4-neon-medium"
			veredito := "devolvida"
			if modo == "aprovada" {
				veredito = "aprovada"
			}
			tr, err := c.parecer(pr, sha, veredito, true, false, "gpt-6.3-astra")
			if err != nil {
				t.Fatal(err)
			}
			conferir := func(enviado bool) {
				t.Helper()
				o, err := c.st.VerOnda(c.ctx, c.onda.ID)
				if err != nil {
					t.Fatal(err)
				}
				var fila, envio []central.EventoTelemetria
				for _, e := range o.US[0].Telemetria {
					if e.Rodada == nil || *e.Rodada != 2 || e.Papel == nil || *e.Papel != "implementacao" {
						continue
					}
					switch e.Tipo {
					case "elegivel":
						fila = append(fila, e)
					case "despacho":
						envio = append(envio, e)
					}
				}
				if modo == "aprovada" {
					if len(fila)+len(envio) != 0 {
						t.Fatal("aprovação abriu correção")
					}
					return
				}
				if len(fila) != 1 || fila[0].OrigemEm == nil || *fila[0].OrigemEm != tr.Transicao.CriadoEm {
					t.Fatalf("fila R2 %v, estado %s", fila, tr.EstadoFinal)
				}
				di, err := c.st.Diario(c.ctx, &c.coord, central.FiltroDiario{OndaID: c.onda.ID, US: &c.u})
				if err != nil {
					t.Fatal(err)
				}
				var decisao, entrada, saida int64
				for _, ev := range di {
					if ev.Tipo == "transicao.iniciada" {
						decisao = ev.ID
					}
					if ev.Tipo != "us.telemetria" {
						continue
					}
					var det struct {
						Chave string `json:"chave"`
					}
					if err := json.Unmarshal(ev.Detalhe, &det); err != nil {
						t.Fatal(err)
					}
					if det.Chave == fila[0].Chave {
						if entrada != 0 {
							t.Fatal("fila repetida no diário")
						}
						entrada = ev.ID
					}
					if len(envio) == 1 && det.Chave == envio[0].Chave {
						saida = ev.ID
					}
				}
				if decisao == 0 || entrada <= decisao || (enviado && saida <= entrada) {
					t.Fatalf("ordem do diário decisão=%d fila=%d envio=%d", decisao, entrada, saida)
				}
				if !enviado {
					if len(envio) != 0 {
						t.Fatal("envio antecipado")
					}
					return
				}
				if len(envio) != 1 || fila[0].Referencia == nil || envio[0].Referencia == nil || envio[0].OrigemEm == nil || fila[0].ID >= envio[0].ID || *fila[0].Referencia != *envio[0].Referencia || *fila[0].OrigemEm > *envio[0].OrigemEm {
					t.Fatalf("fila órfã %+v envio %+v", fila, envio)
				}
				rel, err := c.st.ConsultarMetricas(c.ctx, &c.coord, central.FiltroMetricas{OndaID: c.onda.ID})
				if err != nil || rel.Ciclos[0].TemposPorOnda[0].Espera.Pares != 3 || rel.Ciclos[0].TemposPorOnda[0].Espera.Lacunas != 0 {
					t.Fatalf("espera R2 %v %+v", err, rel.Ciclos)
				}
			}
			if modo == "manual" {
				if tr.EstadoFinal != central.TransicaoAguardandoSucessor {
					t.Fatal(tr.EstadoFinal)
				}
				conferir(false)
				st, err := central.Open(c.ctx, c.banco)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				c.st = st
				conferir(false)
				if _, err := st.LiberarReserva(c.ctx, &c.coord, central.PedidoLiberacao{ID: ocupada.ID, Dono: c.coord.Nome, Geracao: ocupada.Geracao}); err != nil {
					t.Fatal(err)
				}
				op := despacho.OpcoesExecutar{US: c.u, OndaID: c.onda.ID, Rodada: 2, Papel: "implementacao", Tentativa: 1, Contrato: contrato, TransicaoOrigemID: &tr.Transicao.ID, WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Corrigir", RaizesLimpeza: c.opts.RaizesLimpeza}
				for range 2 {
					if _, err := despacho.ExecutarDespacho(c.ctx, st, &c.coord, c.ad, op); err != nil {
						t.Fatal(err)
					}
				}
			}
			if modo == "automatico" && tr.EstadoFinal != central.TransicaoConcluida {
				t.Fatalf("estado %s motivo %s", tr.EstadoFinal, tr.Motivo)
			}
			conferir(true)
			if modo == "automatico" {
				if _, err := c.parecer(pr, sha, veredito, true, false, "gpt-6.3-astra"); err != nil {
					t.Fatal(err)
				}
				conferir(true)
			}
		})
	}
}

func TestR3ReplayDivergencia171(t *testing.T) {
	ctx, st, c, o, u, raizes := setupTesteFluxo(t)
	h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gemini-4-neon-medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
	contrato := contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil)
	res, err := despacho.ExecutarDespacho(ctx, st, &c, despacho.Adaptadores{Herdr: h}, despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, Contrato: contrato, WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Implemente", RaizesLimpeza: raizes})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.RegistrarConferenciaDespacho(ctx, &c, res.ReservaID, contrato, central.IdentidadeObservada{PaneID: res.PaneID, Harness: "agy", Modelo: "gpt-6.3-astra", Familia: "gpt"})
	if err == nil {
		t.Fatal("divergência não registrada")
	}
	antes, err := st.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{18, 19} {
		for _, tent := range []int{2, 1} {
			k := "despacho:" + central.ChaveDespachoExecucao(o.ID, u.Projeto, u.Ref, 1, 1, "implementacao", tent)
			r, err := st.RegistrarTelemetria(central.ComVersaoAPI(ctx, v), &c, u, central.NovoEventoTelemetria{Tipo: "despacho", Chave: k})
			if tent == 2 {
				if err == nil {
					t.Fatal("nova tentativa escapou do bloqueio")
				}
				continue
			}
			if err != nil || r.Criado || r.Evento.Chave != k {
				t.Fatalf("v%d replay %+v %v", v, r, err)
			}
		}
	}
	depois, err := st.Diario(ctx, &c, central.FiltroDiario{OndaID: o.ID})
	if err != nil || len(antes) != len(depois) {
		t.Fatal("replay alterou diário", err)
	}
}

func TestR4Fila171(t *testing.T) {
	for _, via := range []string{"automatico", "manual", "status", "troca-sha", "renovacao", "ambiguo", "outra-pr", "outro-sha", "manual-antes", "status-antes", "sem-transicao", "inicial-livre", "multi-pr", "outra-rodada"} {
		for _, cedo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ci-antes-%t", via, cedo), func(t *testing.T) {
				ctx, st, c, o, u, raizes := setupTesteFluxo(t)
				ini, err := time.Parse(time.RFC3339, *o.US[0].Telemetria[0].OrigemEm)
				if err != nil {
					t.Fatal(err)
				}
				agora := ini.Add(3 * time.Second)
				st.Now = func() time.Time { return agora }
				r, p := 1, "implementacao"
				if via != "inicial-livre" {
					if _, _, err := st.AtualizarStatus(ctx, &c, u, central.MudancaStatus{Status: "exec", Papel: &p, Rodada: &r}); err != nil {
						t.Fatal(err)
					}
				}
				pr, sha := "https://github.com/BasisTI/orq/pull/107", strings.Repeat("a", 40)
				outra := "https://github.com/BasisTI/orq/pull/108"
				transicao := func(url string) int64 {
					t.Helper()
					tr, err := st.IniciarTransicao(ctx, &c, u, central.PedidoIniciarTransicao{OrigemEtapa: "implementacao", Rodada: 1, PRURL: url, SHA: sha, TitularExecucao: "teste", RelatorioHash: "h", Veredito: "entregue"})
					if err != nil {
						t.Fatal(err)
					}
					return tr.Transicao.ID
				}
				aceitar := func(url string, n int) {
					t.Helper()
					if _, err := st.AssinarCI(ctx, &c, central.AssinaturaCI{MRURL: url, USProjeto: u.Projeto, USRef: u.Ref}); err != nil {
						t.Fatal(err)
					}
					if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{Forja: "github", Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: n, MRURL: url, SHA: sha, PipelineID: int64(n), PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita}); err != nil {
						t.Fatal(err)
					}
				}
				atrasada := via == "manual-antes" || via == "status-antes"
				var id int64
				primeiro := func() {
					if cedo {
						aceitar(pr, 107)
					} else if via != "sem-transicao" {
						id = transicao(pr)
					}
				}
				segundo := func() {
					if !cedo {
						aceitar(pr, 107)
					} else if via != "sem-transicao" {
						id = transicao(pr)
					}
				}
				agora = ini.Add(5 * time.Second)
				primeiro()
				if via == "ambiguo" || via == "multi-pr" {
					transicao(outra)
					aceitar(outra, 108)
				}
				agora = ini.Add(10 * time.Second)
				if !atrasada {
					segundo()
				}
				if via == "troca-sha" {
					agora = ini.Add(14 * time.Second)
					sha = strings.Repeat("b", 40)
					if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{Forja: "github", Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 107, MRURL: pr, SHA: sha, PipelineID: 207, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita}); err != nil {
						t.Fatal(err)
					}
				}
				agora = ini.Add(17 * time.Second)
				p = "revisao"
				switch via {
				case "status", "troca-sha", "ambiguo", "status-antes", "inicial-livre", "outra-rodada":
					if via == "outra-rodada" {
						r = 2
					}
					resultados := make(chan error, 2)
					for range 2 {
						go func() {
							_, _, err := st.AtualizarStatus(ctx, &c, u, central.MudancaStatus{Status: "rev", Papel: &p, Rodada: &r})
							resultados <- err
						}()
					}
					for range 2 {
						if err := <-resultados; err != nil {
							t.Error(err)
						}
					}
				case "renovacao":
					res, err := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: p, Dono: c.Nome, ChaveIdempotente: "rev"})
					if err != nil {
						t.Fatal(err)
					}
					pane, status := "wA:p91", "rev"
					for range 2 {
						if _, err := st.RenovarReserva(ctx, &c, central.PedidoRenovacao{ID: res.ID, Geracao: res.Geracao, Dono: c.Nome, PaneID: &pane, StatusUS: &status, Papel: &p, Rodada: &r}); err != nil {
							t.Fatal(err)
						}
					}
				default:
					h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
					url, head := pr+"/files?view=1", sha
					if via == "outra-pr" {
						url = outra
					}
					if via == "outro-sha" {
						head = strings.Repeat("b", 40)
					}
					op := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: r, Papel: p, Tentativa: 1, PRURL: url, SHA: head, Contrato: contratoPadrao(u, p, r, head, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}), WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: raizes}
					if via == "automatico" {
						op.TransicaoOrigemID = &id
					}
					if res, err := despacho.ExecutarDespacho(ctx, st, &c, despacho.Adaptadores{Herdr: h}, op); err != nil || !res.PromptEnviado {
						t.Fatalf("envio %v %v", res.PromptEnviado, err)
					}
				}
				agora = ini.Add(21 * time.Second)
				if atrasada {
					segundo()
				}
				aceitar(pr, 107)
				rel, err := st.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
				if err != nil {
					t.Fatal(err)
				}
				x := rel.Ciclos[0].TemposPorOnda[0]
				pares, seg, lac := 2, int64(10), 0
				switch via {
				case "ambiguo":
					pares, seg, lac = 1, 3, 3
				case "outra-pr", "outro-sha", "troca-sha", "outra-rodada":
					pares, seg, lac = 1, 3, 2
				case "manual-antes", "status-antes", "sem-transicao":
					pares, seg, lac = 1, 3, 1
				case "inicial-livre":
					pares, seg, lac = 1, 7, 1
				case "multi-pr":
					lac = 1
				}
				if x.Espera.Pares != pares || x.Espera.Segundos == nil || *x.Espera.Segundos != seg || x.Espera.Lacunas != lac {
					t.Fatalf("espera %+v, esperado %d/%ds/%d, marcos %+v", x.Espera, pares, seg, lac, x.Marcos)
				}
			})
		}
	}
}

func prepararEntrega(t *testing.T, rodada int) (context.Context, *central.Store, central.Coordenador, refs.US, limpeza.Raizes, *fakeHerdr, despacho.Adaptadores, despacho.OpcoesTransicao) {
	t.Helper()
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
			HashSHA256:    strings.Repeat("a", 64),
			Rodada:        rodada,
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

	// 1. Executa despacho do executor.
	execRes, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: rodada, Papel: "implementacao", Tentativa: 1,
		Contrato: contratoPadrao(u, "implementacao", rodada, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		RepoDir:  filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148", BranchBase: "main",
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
		PacoteCaminho: filepath.Join(raizes.PastaTrabalho(u), "pacote-r1.md"), PacoteConteudo: "pacote r1",
		PromptTexto: "Execute R1", ModeloObservado: "gemini-4-neon-medium", RaizesLimpeza: raizes,
	})
	if err != nil || !execRes.PromptEnviado {
		t.Fatalf("ExecutarDespacho executor: %+v err=%v", execRes, err)
	}
	if len(herdr.envsTab) != 1 || herdr.envsTab[0]["AI_MEMORY_SESSION_ORIGIN"] != "automation" || herdr.envsTab[0]["AI_MEMORY_AUTO_HANDOFF"] != "off" {
		t.Fatalf("CriarTab não repassou AI_MEMORY_* esperados: %+v", herdr.envsTab)
	}
	if _, err := os.Stat(localFile); err != nil {
		t.Fatalf("trabalho local preexistente foi removido: %v", err)
	}

	// Marca executor como done (ocioso) ao terminar a implementação.
	herdr.mu.Lock()
	stEx := herdr.estadoPorAg["tg-148_executor"]
	stEx.Estado = "done"
	stEx.Sinal = "done"
	herdr.estadoPorAg["tg-148_executor"] = stEx
	herdr.mu.Unlock()

	// 2. Transição entrega -> revisão independente.
	trOpts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: rodada, OrigemEtapa: "implementacao",
		PRURL: prURL, SHA: sha1, RelatorioArquivo: filepath.Join(raizes.PastaTrabalho(u), "relatorio.md"),
		ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
		AgenteProdutor: "tg-148_executor", ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
		ConfigOrquestrador: "/tmp/orq.toml", RepoDir: filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148",
		BranchBase: "main", WorkspaceID: "wA", RaizesLimpeza: raizes,
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium",
	}
	return ctx, st, coord, u, raizes, herdr, ad, trOpts
}
