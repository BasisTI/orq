package despacho_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Regressões da R5 para as sete classes persistentes da revisão R4 (B3, B5, B6, S1, S3, S4).
// S5 fica em internal/cli/medicao_148_test.go. Cada teste confere o efeito e o estado durável,
// inclusive no replay, e traz o controle positivo que mostra o caminho válido ainda funcionando.

func setupR5(t *testing.T) (context.Context, *central.Store, central.Coordenador, central.Onda, refs.US, limpeza.Raizes, string) {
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
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "eficiencia-148", Titulo: "Onda 148", Ate: "mr-pronta", US: []refs.US{u}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	tmp := t.TempDir()
	return ctx, st, coord, onda, u, limpeza.Raizes{Trabalho: filepath.Join(tmp, "trabalho"), Tmp: filepath.Join(tmp, "tmp")}, banco
}

func sessaoGravadaR5(t *testing.T, ctx context.Context, st *central.Store, c *central.Coordenador, u refs.US) (string, string) {
	t.Helper()
	ds, err := st.ConsultarDespachoExecucao(ctx, c, central.FiltroDespachoExecucao{US: &u})
	if err != nil || len(ds) == 0 {
		t.Fatalf("ConsultarDespachoExecucao: %v (%d)", err, len(ds))
	}
	s, e := "", ds[0].Estado
	if ds[0].SessaoID != nil {
		s = *ds[0].SessaoID
	}
	return s, e
}

// B3: a sessão substituta recusada no mesmo pane nunca vira vínculo; repetir continua recusando e
// só a sessão autorizada recebe o envio.
func TestR5B3RecusaDeSessaoNaoViraVinculo(t *testing.T) {
	ctx, st, c, o, u, r, _ := setupR5(t)
	sha := strings.Repeat("a", 40)
	h := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
	ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
	opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
		Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
	opts.RepoDir = t.TempDir()
	opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
	opts.Branch = "TG-148"
	trocar := func(sess string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: sess}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: sess}}
	}
	var enviadas []string
	h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
		enviadas = append(enviadas, s)
		return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
	}

	// 1ª chamada: sessão A observada, para por falta de observação do modelo e grava A como vínculo.
	trocar("A")
	if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "modelo_nao_observado") {
		t.Fatalf("esperava modelo_nao_observado, veio %v", err)
	}
	if s, _ := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" {
		t.Fatalf("vínculo inicial esperado A, veio %q", s)
	}
	// Retomadas com a sessão substituta B no mesmo pane: recusa sem gravar B, inclusive na repetição.
	h.textoVisivel = "model: gpt-6.3-astra medium"
	trocar("B")
	for i := 0; i < 2; i++ {
		_, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
		if err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
			t.Fatalf("retomada %d: esperava sessao_alterada, veio %v", i, err)
		}
		s, est := sessaoGravadaR5(t, ctx, st, &c, u)
		if s != "A" || est != central.DespachoFalhaParcial {
			t.Fatalf("retomada %d: a recusa gravou sessão %q (estado %s); o vínculo autorizado é A", i, s, est)
		}
		if h.prompts.Load() != 0 {
			t.Fatalf("retomada %d: envio para a sessão substituta (%v)", i, enviadas)
		}
	}
	// Controle positivo: a sessão autorizada volta e recebe um único envio; replay não reenvia.
	trocar("A")
	for i := 0; i < 2; i++ {
		res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
		if err != nil || !res.PromptEnviado {
			t.Fatalf("controle %d: esperava envio confirmado, veio %+v err=%v", i, res, err)
		}
	}
	if h.prompts.Load() != 1 || len(enviadas) != 1 || enviadas[0] != "A" {
		t.Fatalf("esperava um envio para A, veio %v", enviadas)
	}
	if s, est := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" || est != central.DespachoEnviado {
		t.Fatalf("estado final: sessão %q estado %s", s, est)
	}
}

type herdrTrocaHeadR5 struct {
	*fakeHerdr
	g    *fakeGit
	novo string
}

func (m herdrTrocaHeadR5) LerPaneVisivel(c context.Context, a string) (string, error) {
	m.g.headSHA = m.novo
	return m.fakeHerdr.LerPaneVisivel(c, a)
}

// S1: o HEAD trocado durante as leituras do pane impede o envio no checkout errado, sem tocar no
// pacote nem no trabalho local; com o checkout de volta ao SHA, o envio único acontece.
func TestR5S1HeadTrocadoNaLeituraDoPaneBloqueiaEnvio(t *testing.T) {
	ctx, st, c, o, u, r, _ := setupR5(t)
	shaA, shaB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	h := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
	g := &fakeGit{headSHA: shaA, branch: "TG-148"}
	ad := despacho.Adaptadores{Herdr: h, Git: g}
	opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: shaA,
		Contrato:    contratoPadrao(u, "revisao", 1, shaA, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
	opts.RepoDir = t.TempDir()
	opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
	opts.Branch = "TG-148"
	opts.PacoteCaminho = filepath.Join(t.TempDir(), "pacote")
	if err := os.WriteFile(opts.PacoteCaminho, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(opts.WorktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(opts.WorktreeDir, "trabalho-local.txt")
	if err := os.WriteFile(local, []byte("preservar"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "modelo_nao_observado") {
		t.Fatalf("preparo: esperava modelo_nao_observado, veio %v", err)
	}
	h.textoVisivel = "model: gpt-6.3-astra medium"
	ad.Herdr = herdrTrocaHeadR5{fakeHerdr: h, g: g, novo: shaB}
	for i := 0; i < 2; i++ {
		_, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
		if err == nil || !strings.Contains(err.Error(), "sha_local_divergente") {
			t.Fatalf("retomada %d: esperava sha_local_divergente com HEAD trocado na leitura do pane, veio %v", i, err)
		}
		if h.prompts.Load() != 0 {
			t.Fatalf("retomada %d: enviou no checkout %s", i, g.headSHA)
		}
		g.headSHA = shaA // a retomada seguinte entra no SHA certo e o troca de novo durante a leitura
	}
	if b, _ := os.ReadFile(opts.PacoteCaminho); string(b) != "original" {
		t.Fatalf("pacote alterado: %q", b)
	}
	if b, _ := os.ReadFile(local); string(b) != "preservar" {
		t.Fatalf("trabalho local alterado: %q", b)
	}
	// Controle positivo: checkout estável no SHA do parecer -> um envio.
	ad.Herdr = h
	g.headSHA = shaA
	res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
	if err != nil || !res.PromptEnviado || h.prompts.Load() != 1 {
		t.Fatalf("controle: esperava um envio, veio %+v prompts=%d err=%v", res, h.prompts.Load(), err)
	}
}

// B6: a ociosidade de outra sessão no mesmo pane não libera a vaga do produtor nem chama o
// sucessor; a sessão vinculada, ociosa, libera uma vez e o sucessor recebe um envio.
func TestR5B6OciosidadeDeOutraSessaoRetemVaga(t *testing.T) {
	ctx, st, coord, onda, u, raizes, _ := setupR5(t)
	sha1 := strings.Repeat("1", 40)
	prURL := "https://github.com/BasisTI/orq/pull/88"
	wt := filepath.Join(t.TempDir(), "orq.TG-148")
	_ = os.MkdirAll(wt, 0o755)
	herdr := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}}}}
	sel := &fakeSeletor{fn: func(req despacho.PedidoSeletor) (central.ContratoDespacho, error) {
		return contratoPadrao(u, "revisao", req.Rodada, sha1, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}), nil
	}}
	val := &fakeValidador{res: despacho.RelatorioValidado{HashSHA256: "hash-rel-r1", Rodada: 1, PRURL: prURL, SHA: sha1, VersaoEntrega: 1, Veredito: "entregue"}}
	forja := &fakeForja{pr: despacho.EstadoPRForja{PRURL: prURL, HeadSHA: sha1, BaseBranch: "main", Draft: true, Estado: "open"}}
	ad := despacho.Adaptadores{Herdr: herdr, Git: &fakeGit{headSHA: sha1, branch: "TG-148"}, Seletor: sel, Validador: val, Forja: forja}
	execRes, err := despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 1,
		Contrato: contratoPadrao(u, "implementacao", 1, "", "agy", "gemini-4-neon-medium", "gemini", "", nil),
		RepoDir:  filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148", BranchBase: "main",
		WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
		PromptTexto: "Execute R1", ModeloObservado: "gemini-4-neon-medium", RaizesLimpeza: raizes,
	})
	if err != nil || !execRes.PromptEnviado {
		t.Fatalf("ExecutarDespacho executor: %+v err=%v", execRes, err)
	}
	marcar := func(sess string) {
		herdr.mu.Lock()
		defer herdr.mu.Unlock()
		st := herdr.estadoPorAg["tg-148_executor"]
		st.Sessao, st.Estado, st.Sinal = sess, "done", "done"
		herdr.estadoPorAg["tg-148_executor"] = st
		herdr.filhosPorAg = map[string]despacho.FilhosAgenteHerdr{"tg-148_executor": {Sinal: "sem_filhos", Pane: execRes.PaneID, Agente: "tg-148_executor"}}
	}
	trOpts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
		PRURL: prURL, SHA: sha1, RelatorioArquivo: filepath.Join(raizes.PastaTrabalho(u), "relatorio.md"),
		ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
		AgenteProdutor: "tg-148_executor", PaneProdutor: execRes.PaneID, ModeloProdutor: "gemini-4-neon-medium", FamiliaProdutor: "gemini",
		ConfigOrquestrador: "/tmp/orq.toml", RepoDir: filepath.Dir(wt), WorktreeDir: wt, Branch: "TG-148",
		BranchBase: "main", WorkspaceID: "wA", RaizesLimpeza: raizes,
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: "gpt-6.3-astra", EsforcoObservadoSucessor: "medium", TitularExecucao: "pid-tr",
	}
	reservaProdutora := func() string {
		rs, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if r.ID == execRes.ReservaID {
				return r.Estado
			}
		}
		return ""
	}
	marcar("substituta")
	for i := 0; i < 2; i++ {
		tr, _ := despacho.ExecutarTransicao(ctx, st, &coord, ad, trOpts)
		if tr.ReservaLiberada || tr.Sucessor != nil || herdr.prompts.Load() != 1 {
			t.Fatalf("tentativa %d: sessão substituta liberou=%v sucessor=%v prompts=%d", i, tr.ReservaLiberada, tr.Sucessor != nil, herdr.prompts.Load())
		}
		if est := reservaProdutora(); est != central.ReservaAtiva {
			t.Fatalf("tentativa %d: reserva produtora %s; esperava ativa", i, est)
		}
	}
	// Sem sessão observada também não comprova o término da original.
	marcar("")
	if tr, _ := despacho.ExecutarTransicao(ctx, st, &coord, ad, trOpts); tr.ReservaLiberada || herdr.prompts.Load() != 1 {
		t.Fatalf("sessão ausente liberou=%v prompts=%d", tr.ReservaLiberada, herdr.prompts.Load())
	}
	// Controle positivo: a sessão vinculada termina -> libera uma vez e envia ao revisor; replay não reenvia.
	marcar(*sessaoExecutorR5(t, ctx, st, &coord, u))
	for i := 0; i < 2; i++ {
		tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, trOpts)
		if err != nil || !tr.ReservaLiberada || tr.EstadoFinal != central.TransicaoConcluida {
			t.Fatalf("controle %d: %+v err=%v", i, tr, err)
		}
	}
	if herdr.prompts.Load() != 2 || reservaProdutora() != central.ReservaLiberada {
		t.Fatalf("controle: prompts=%d reserva=%s", herdr.prompts.Load(), reservaProdutora())
	}
}

func sessaoExecutorR5(t *testing.T, ctx context.Context, st *central.Store, c *central.Coordenador, u refs.US) *string {
	t.Helper()
	ds, err := st.ConsultarDespachoExecucao(ctx, c, central.FiltroDespachoExecucao{US: &u, Papel: "implementacao"})
	if err != nil || len(ds) != 1 || ds[0].SessaoID == nil {
		t.Fatalf("despacho do executor sem sessão: %v %+v", err, ds)
	}
	return ds[0].SessaoID
}

type cenarioRevisaoR5 struct {
	ctx   context.Context
	st    *central.Store
	coord central.Coordenador
	onda  central.Onda
	u     refs.US
	banco string
	res   central.Reserva
	val   *fakeValidador
	forja *fakeForja
	ad    despacho.Adaptadores
	opts  despacho.OpcoesTransicao
}

// novoCenarioRevisaoR5 prepara a reserva do revisor com contrato conferido para gpt-6.3-astra.
func novoCenarioRevisaoR5(t *testing.T, shaContrato string) *cenarioRevisaoR5 {
	t.Helper()
	return prepararRevisaoR5(t, shaContrato, nil)
}

func prepararRevisaoR5(t *testing.T, shaContrato string, antes func(*cenarioRevisaoR5)) *cenarioRevisaoR5 {
	t.Helper()
	ctx, st, coord, onda, u, raizes, banco := setupR5(t)
	if antes != nil {
		antes(&cenarioRevisaoR5{ctx: ctx, st: st, coord: coord, onda: onda, u: u, banco: banco})
	}
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "res-148-rev-r5", TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	pane := "wA:p9T"
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao, PaneID: &pane}); err != nil {
		t.Fatalf("RenovarReserva: %v", err)
	}
	cRev := contratoPadrao(u, "revisao", 1, shaContrato, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaContrato}); err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, cRev, central.IdentidadeObservada{PaneID: pane, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}
	herdr := &fakeHerdr{suportaSessao: true, estadoPorAg: map[string]despacho.EstadoAgenteHerdr{
		"tg-148_revisor": {Sinal: "done", Agente: "tg-148_revisor", Estado: "done", Pane: pane, Sessao: "s1"},
	}}
	c := &cenarioRevisaoR5{ctx: ctx, st: st, coord: coord, onda: onda, u: u, banco: banco, res: res,
		val: &fakeValidador{}, forja: &fakeForja{}}
	c.ad = despacho.Adaptadores{Herdr: herdr, Validador: c.val, Forja: c.forja}
	c.opts = despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", RelatorioArquivo: "/tmp/rev.md",
		ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		AgenteProdutor: "tg-148_revisor", ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		RaizesLimpeza: raizes, TitularExecucao: "pid-r5",
	}
	return c
}

// parecer roda a transição de um parecer v3 para a PR e o SHA informados.
func (c *cenarioRevisaoR5) parecer(pr, sha, veredito string, ciVerde, manter bool, modelo string) (despacho.ResultadoTransicaoLocal, error) {
	ach := &central.AchadosRevisao{}
	causa := ""
	if veredito != "aprovada" {
		ach.Bloqueante = 1
		causa = "codigo"
	}
	c.val.res = despacho.RelatorioValidado{HashSHA256: "hash-" + pr + sha, Rodada: 1, PRURL: pr, SHA: sha, VersaoEntrega: 3, Veredito: veredito, Achados: ach, CausaRetorno: causa}
	c.forja.mu.Lock()
	c.forja.pr = despacho.EstadoPRForja{PRURL: pr, HeadSHA: sha, BaseBranch: "main", Draft: true, Estado: "open", CIVerde: ciVerde, CISHA: sha, ObservadoEm: time.Now().UTC().Format(time.RFC3339)}
	c.forja.mu.Unlock()
	o := c.opts
	o.PRURL, o.SHA, o.ManterReservaProdutora, o.ModeloProdutor, o.CausaRetorno = pr, sha, manter, modelo, causa
	return despacho.ExecutarTransicao(c.ctx, c.st, &c.coord, c.ad, o)
}

func (c *cenarioRevisaoR5) transicoes(t *testing.T) []central.TransicaoExecucao {
	t.Helper()
	rows, err := c.st.ConsultarTransicaoExecucao(c.ctx, &c.coord, central.FiltroTransicaoExecucao{US: &c.u})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (c *cenarioRevisaoR5) reserva(t *testing.T) string {
	t.Helper()
	rs, err := c.st.ListarReservas(c.ctx, central.FiltroReservas{OndaID: c.onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.ID == c.res.ID {
			return r.Estado
		}
	}
	return ""
}

func (c *cenarioRevisaoR5) resumo(t *testing.T) (resultado, sha, causa string, bloq int) {
	t.Helper()
	db, err := pgx.Connect(c.ctx, c.banco)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(c.ctx)
	if err := db.QueryRow(c.ctx, `SELECT resultado, coalesce(sha,''), coalesce(causa_retorno,'-'), coalesce(achados_bloqueante,0) FROM revisao_rodada WHERE ref = 148 AND rodada = 1`).Scan(&resultado, &sha, &causa, &bloq); err != nil {
		t.Fatalf("revisao_rodada: %v", err)
	}
	return
}

func (c *cenarioRevisaoR5) aprovacoes(t *testing.T) int {
	t.Helper()
	db, err := pgx.Connect(c.ctx, c.banco)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(c.ctx)
	var n int
	if err := db.QueryRow(c.ctx, `SELECT count(*) FROM revisao_pr_aprovacao WHERE ref = 148`).Scan(&n); err != nil {
		t.Fatalf("revisao_pr_aprovacao: %v", err)
	}
	return n
}

// B5: o replay do mesmo parecer com modelo divergente do produtor conferido é recusado antes de
// aprovar, projetar ou liberar; o replay com o produtor conferido aprova uma vez.
func TestR5B5ReplayComModeloDivergenteNaoAprova(t *testing.T) {
	shaA := strings.Repeat("a", 40)
	pr := "https://github.com/BasisTI/orq/pull/99"
	c := novoCenarioRevisaoR5(t, shaA)
	tr, err := c.parecer(pr, shaA, "aprovada", false, true, "gpt-6.3-astra")
	if err != nil || tr.EstadoFinal != central.TransicaoAguardandoCI || tr.AprovacaoPR != nil {
		t.Fatalf("parecer com CI pendente: %+v err=%v", tr, err)
	}
	for i := 0; i < 2; i++ {
		tr, err = c.parecer(pr, shaA, "aprovada", true, false, "gemini-4-neon-medium")
		if err == nil || !strings.Contains(err.Error(), "divergencia_modelo") || tr.AprovacaoPR != nil {
			t.Fatalf("replay %d com modelo divergente: %+v err=%v", i, tr, err)
		}
		if n := c.aprovacoes(t); n != 0 || c.reserva(t) != central.ReservaAtiva || len(c.transicoes(t)) != 1 {
			t.Fatalf("replay %d: aprovações=%d reserva=%s transições=%d", i, n, c.reserva(t), len(c.transicoes(t)))
		}
	}
	tr, err = c.parecer(pr, shaA, "aprovada", true, false, "gpt-6.3-astra")
	if err != nil || tr.AprovacaoPR == nil || tr.AprovacaoPR.Modelo == nil || *tr.AprovacaoPR.Modelo != "gpt-6.3-astra" {
		t.Fatalf("controle com produtor conferido: %+v err=%v", tr, err)
	}
	if c.aprovacoes(t) != 1 || c.reserva(t) != central.ReservaLiberada || len(c.transicoes(t)) != 1 {
		t.Fatalf("controle: aprovações=%d reserva=%s transições=%d", c.aprovacoes(t), c.reserva(t), len(c.transicoes(t)))
	}
}

// B5: um novo head da mesma PR na mesma versão é recusado antes de gravar e preserva as duas
// decisões e a reserva.
func TestR5B5NovoSHANaMesmaVersaoRecusadoAntesDeGravar(t *testing.T) {
	shaA, shaB, shaC := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	pr99, pr100 := "https://github.com/BasisTI/orq/pull/99", "https://github.com/BasisTI/orq/pull/100"
	c := novoCenarioRevisaoR5(t, shaB)
	if _, err := c.parecer(pr100, shaB, "devolvida", true, true, "gpt-6.3-astra"); err != nil {
		t.Fatalf("PR100: %v", err)
	}
	if _, err := c.parecer(pr99, shaA, "aprovada", true, true, "gpt-6.3-astra"); err != nil {
		t.Fatalf("PR99: %v", err)
	}
	for i := 0; i < 2; i++ {
		_, err := c.parecer(pr99, shaC, "aprovada", true, false, "gpt-6.3-astra")
		if err == nil || !strings.Contains(err.Error(), "sha_divergente_mesma_versao") {
			t.Fatalf("tentativa %d: esperava sha_divergente_mesma_versao, veio %v", i, err)
		}
		rows := c.transicoes(t)
		if len(rows) != 2 || c.reserva(t) != central.ReservaAtiva {
			t.Fatalf("tentativa %d: transições=%d reserva=%s", i, len(rows), c.reserva(t))
		}
	}
	res, sha, causa, bloq := c.resumo(t)
	if res != "devolvida" || sha != shaB || causa != "codigo" || bloq != 1 {
		t.Fatalf("resumo alterado pela recusa: %s %s %s %d", res, sha, causa, bloq)
	}
}

// S3: a procedência do resumo de duas PRs (SHA e causa) é a da PR decisiva, igual nas duas ordens.
func TestR5S3ResumoDuasPRsIndependenteDaOrdem(t *testing.T) {
	shaA, shaB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	pr99, pr100 := "https://github.com/BasisTI/orq/pull/99", "https://github.com/BasisTI/orq/pull/100"
	type passo struct {
		pr, sha, vered string
	}
	ordens := map[string][]passo{
		"AB": {{pr99, shaA, "aprovada"}, {pr100, shaB, "devolvida"}},
		"BA": {{pr100, shaB, "devolvida"}, {pr99, shaA, "aprovada"}},
	}
	for nome, passos := range ordens {
		t.Run(nome, func(t *testing.T) {
			c := novoCenarioRevisaoR5(t, passos[0].sha)
			for i, p := range passos {
				manter := i == 0
				for rep := 0; rep < 2 && i == 0; rep++ { // a primeira PR repetida não duplica contagens
					if _, err := c.parecer(p.pr, p.sha, p.vered, true, manter, "gpt-6.3-astra"); err != nil {
						t.Fatalf("%s rep %d: %v", p.pr, rep, err)
					}
				}
				if i == 1 {
					// produtor inválido na segunda PR é recusado e preserva a reserva
					if _, err := c.parecer(p.pr, p.sha, p.vered, true, false, "gemini-4-neon-medium"); err == nil {
						t.Fatalf("segunda PR com produtor divergente aceita")
					}
					if c.reserva(t) != central.ReservaAtiva || len(c.transicoes(t)) != 1 {
						t.Fatalf("recusa alterou estado: reserva=%s transições=%d", c.reserva(t), len(c.transicoes(t)))
					}
					if _, err := c.parecer(p.pr, p.sha, p.vered, true, false, "gpt-6.3-astra"); err != nil {
						t.Fatalf("segunda PR válida: %v", err)
					}
				}
			}
			res, sha, causa, bloq := c.resumo(t)
			t.Logf("ordem %s: resumo=%s sha=%s causa=%s bloqueante=%d", nome, res, sha, causa, bloq)
			if res != "devolvida" || sha != shaB || causa != "codigo" || bloq != 1 {
				t.Fatalf("ordem %s: resumo %s sha %s causa %s bloqueante %d; esperava devolvida/%s/codigo/1", nome, res, sha, causa, bloq, shaB)
			}
			rows := c.transicoes(t)
			porPR := map[string]string{}
			for _, r := range rows {
				porPR[r.PRURL] = r.SHA + ":" + r.Veredito
			}
			if len(rows) != 2 || porPR[strings.ToLower(pr99)] != shaA+":aprovada" || porPR[strings.ToLower(pr100)] != shaB+":devolvida" || c.reserva(t) != central.ReservaLiberada {
				t.Fatalf("ordem %s: detalhe por PR %v reserva %s", nome, porPR, c.reserva(t))
			}
		})
	}
}

// S4: o envio consome só os itens explicitamente selecionados, nas versões declaradas; seleção com
// versão divergente ou item fora do escopo recusa antes de transmitir; sem seleção nada é consumido.
func TestR5S4ConsumoSoDosItensSelecionados(t *testing.T) {
	ctx, st, coord, onda, u, _, _ := setupR5(t)
	prURL := "https://github.com/BasisTI/orq/pull/89"
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "res-s4", TTLMS: 300000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cExec := contratoPadrao(u, "implementacao", 1, "", "agy", "claude-opus-5-5", "claude", "", []string{"gemini"})
	ctrl, err := st.RegistrarDespacho(ctx, &coord, res.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, cExec, central.IdentidadeObservada{PaneID: "wA:p9R", Harness: "agy", Modelo: "claude-opus-5-5", Familia: "claude"}); err != nil {
		t.Fatal(err)
	}
	opc := []central.Opcao{{ID: 1, Titulo: "Manter", Descricao: "manter escopo", Recomendada: true}, {ID: 2, Titulo: "Separar", Descricao: "separar escopo"}}
	var itens []central.NovoItemPendencia
	for _, cod := range []string{"escopo_a", "escopo_b", "escopo_c"} {
		itens = append(itens, central.NovoItemPendencia{Codigo: cod, Titulo: "Escolha " + cod, Efeito: "Definir escopo", Recomendacao: "manter", Opcoes: opc})
	}
	reg, err := st.RegistrarPendencia(ctx, central.NovaPendencia{US: u, Tipo: "decisao", Titulo: "Escopo", Autor: "coordenador", Detalhe: "Separar escopos", Slug: "escopos-r5",
		Lote: &central.LotePendencia{PRURL: prURL, Ciclo: 1, Rodada: 1}, Itens: itens})
	if err != nil {
		t.Fatalf("RegistrarPendencia: %v", err)
	}
	p := refs.Pend{US: u, Numero: reg.Pendencia.Numero}
	zero, um, dois := 0, 1, 2
	if _, err := st.ResponderItensPendencia(ctx, &coord, p, central.PedidoRespostaItens{Por: central.PorChat, Itens: []central.RespostaItem{
		{Codigo: "escopo_a", Opcao: &um, VersaoEsperada: &zero}, {Codigo: "escopo_b", Opcao: &um, VersaoEsperada: &zero}}}); err != nil {
		t.Fatalf("ResponderItensPendencia: %v", err)
	}
	ini, err := st.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
		Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-s4", PRURL: prURL,
		ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoControleID: &ctrl.ID,
		EscopoContrato: "mr-pronta", PoliticaHash: "sha256:1111", PacoteHash: "pkg-s4",
		ModeloEsperado: "claude-opus-5-5", FamiliaEsperada: "claude",
	})
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao: %v", err)
	}
	if _, err := st.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: ini.Execucao.ID, TitularExecucao: "pid-s4", ReservaGeracao: res.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err != nil {
		t.Fatal(err)
	}
	pedido := func(sel ...central.ItemAplicadoLote) central.PedidoEnvioDespacho {
		return central.PedidoEnvioDespacho{ID: ini.Execucao.ID, TitularExecucao: "pid-s4", ReservaGeracao: res.Geracao,
			PaneID: "wA:p9R", AgenteNome: "tg-148_executor", SessaoID: "sess-s4", ItensAplicados: sel}
	}
	consumos := func() map[string]string {
		l, err := st.VerPendencia(ctx, &coord, p)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, it := range l.Itens {
			v := "nil"
			if it.ConsumidaVersao != nil {
				v = string(rune('0' + *it.ConsumidaVersao))
			}
			if it.DivergenciaPosConsumo {
				v += "!"
			}
			out[it.Codigo] = v
		}
		return out
	}
	for _, ruim := range [][]central.ItemAplicadoLote{
		{{Codigo: "escopo_a", Versao: 2}},
		{{Codigo: "escopo_c", Versao: 1}},
		{{Codigo: "escopo_a", Versao: 1}, {Codigo: "escopo_a", Versao: 1}},
	} {
		if _, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, pedido(ruim...)); err == nil {
			t.Fatalf("seleção inválida %+v aceita", ruim)
		}
		ds, _ := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &u})
		if ds[0].Estado != central.DespachoProntoParaEnvio {
			t.Fatalf("seleção inválida %+v alterou o despacho para %s", ruim, ds[0].Estado)
		}
	}
	env, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, pedido(central.ItemAplicadoLote{Codigo: "escopo_a", Versao: 1}))
	if err != nil {
		t.Fatalf("ReivindicarEnvioDespacho: %v", err)
	}
	if c := consumos(); c["escopo_a"] != "nil" || c["escopo_b"] != "nil" || c["escopo_c"] != "nil" {
		t.Fatalf("consumo antes da confirmação: %v", c)
	}
	// Edição de A durante o transporte.
	if _, err := st.ResponderItensPendencia(ctx, &coord, p, central.PedidoRespostaItens{Por: central.PorChat, Itens: []central.RespostaItem{{Codigo: "escopo_a", Opcao: &dois, VersaoEsperada: &um}}}); err != nil {
		t.Fatalf("edição de A: %v", err)
	}
	if _, err := st.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{ID: ini.Execucao.ID, TitularExecucao: "pid-s4", TokenEnvio: env.TokenEnvio, Resultado: "entregue"}); err != nil {
		t.Fatalf("ConfirmarEnvioDespacho: %v", err)
	}
	c := consumos()
	t.Logf("consumo após confirmação: %v", c)
	if c["escopo_a"] != "1!" || c["escopo_b"] != "nil" || c["escopo_c"] != "nil" {
		t.Fatalf("esperava A consumida v1 com divergência, B adiada e C pendente; veio %v", c)
	}
	// O diário guarda o subconjunto aplicado pelo efeito confirmado.
	ev, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	achou := false
	for _, e := range ev {
		if e.Tipo == "despacho.enviado" && strings.Contains(string(e.Detalhe), `"item_codigo":"escopo_a"`) && !strings.Contains(string(e.Detalhe), "escopo_b") {
			achou = true
		}
	}
	if !achou {
		t.Fatalf("diário sem o subconjunto aplicado no despacho.enviado")
	}
}

// B3 (R6): a primeira divergência A/B acontece antes de existir sessão gravada (o snapshot mostra
// A e o estado já mostra B). A sessão inicial A vira o vínculo durável na própria recusa: as
// repetições com B em todas as leituras, um reinício e outro titular não entregam a B; só a volta
// de A recebe um único envio.
func TestR6B3PrimeiraDivergenciaSemVinculoGravado(t *testing.T) {
	ctx, st, c, o, u, r, _ := setupR5(t)
	sha := strings.Repeat("a", 40)
	h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
	ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
	opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
		Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
	opts.RepoDir = t.TempDir()
	opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
	opts.Branch = "TG-148"
	ler := func(snap, est string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: snap}}
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: est}}
	}
	var enviadas []string
	h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
		enviadas = append(enviadas, s)
		return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
	}
	conferir := func(etapa, querSessao, querEstado string) {
		t.Helper()
		s, e := sessaoGravadaR5(t, ctx, st, &c, u)
		if s != querSessao || e != querEstado {
			t.Fatalf("%s: Store sessão %q estado %s; esperava %q %s", etapa, s, e, querSessao, querEstado)
		}
	}
	// 1ª chamada: snapshot A, estado B, nenhuma sessão gravada ainda.
	ler("A", "B")
	if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
		t.Fatalf("primeira divergência: esperava sessao_alterada, veio %v", err)
	}
	conferir("primeira divergência", "A", central.DespachoFalhaParcial)
	// Repetições (equivalentes a reinício do processo com o mesmo titular) com B nas duas leituras.
	ler("B", "B")
	for i := 0; i < 2; i++ {
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
			t.Fatalf("repetição %d: esperava sessao_alterada, veio %v", i, err)
		}
		conferir("repetição", "A", central.DespachoFalhaParcial)
	}
	// Concorrência: outro titular não assume a tentativa nem envia.
	outro := opts
	outro.TitularExecucao = "outro"
	if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, outro); err == nil {
		t.Fatalf("outro titular aceito")
	}
	if len(enviadas) != 0 || h.prompts.Load() != 0 {
		t.Fatalf("envio à sessão substituta: %v", enviadas)
	}
	// Recuperação legítima: A volta; um envio a A, replay sem reenvio.
	ler("A", "A")
	for i := 0; i < 2; i++ {
		res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
		if err != nil || !res.PromptEnviado {
			t.Fatalf("recuperação %d: %+v err=%v", i, res, err)
		}
	}
	if len(enviadas) != 1 || enviadas[0] != "A" {
		t.Fatalf("esperava um envio a A, veio %v", enviadas)
	}
	conferir("recuperação", "A", central.DespachoEnviado)
}

type storeBarreiraR7 struct {
	*central.Store
	etapaAlvo       string
	modo            string // antes | antes_offline_total | depois | paralelo | outro
	falharConcluir  bool
	chegou, liberar chan struct{}
	acionou         bool
}

func (w *storeBarreiraR7) AtualizarDespachoExecucao(ctx context.Context, c *central.Coordenador, u refs.US, a central.AtualizacaoDespachoExecucao) (central.DespachoExecucao, error) {
	if a.EtapaAtual == w.etapaAlvo && !w.acionou {
		w.acionou = true
		switch w.modo {
		case "antes", "antes_offline_total":
			return central.DespachoExecucao{}, fmt.Errorf("offline antes de %s", w.etapaAlvo)
		case "depois":
			d, err := w.Store.AtualizarDespachoExecucao(ctx, c, u, a)
			if err != nil {
				return d, err
			}
			return d, fmt.Errorf("resposta perdida após commit em %s", w.etapaAlvo)
		case "paralelo", "outro":
			close(w.chegou)
			<-w.liberar
		}
	}
	return w.Store.AtualizarDespachoExecucao(ctx, c, u, a)
}

func (w *storeBarreiraR7) VincularDestinoDespacho(ctx context.Context, c *central.Coordenador, u refs.US, p central.PedidoVinculoDestinoDespacho) (central.DespachoExecucao, error) {
	if p.EtapaAtual == w.etapaAlvo && !w.acionou {
		w.acionou = true
		switch w.modo {
		case "antes", "antes_offline_total":
			return central.DespachoExecucao{}, fmt.Errorf("offline antes de %s", w.etapaAlvo)
		case "depois":
			d, err := w.Store.VincularDestinoDespacho(ctx, c, u, p)
			if err != nil {
				return d, err
			}
			return d, fmt.Errorf("resposta perdida após commit em %s", w.etapaAlvo)
		case "paralelo", "outro":
			close(w.chegou)
			<-w.liberar
		}
	}
	return w.Store.VincularDestinoDespacho(ctx, c, u, p)
}

func (w *storeBarreiraR7) ConcluirEfeitoDespacho(ctx context.Context, c *central.Coordenador, p central.PedidoEfeitoDespacho) (central.EfeitoDespachoLock, error) {
	if w.falharConcluir && w.acionou {
		return central.EfeitoDespachoLock{}, fmt.Errorf("rede offline ao concluir efeito %s", p.Chave)
	}
	return w.Store.ConcluirEfeitoDespacho(ctx, c, p)
}

// B3 (R7): provas determinísticas com barreiras de falha antes do commit, resposta perdida após
// commit, concorrência do mesmo titular, titular alheio, recuperação legítima de A e replay sem
// duplicação — tanto em conferencia_identidade quanto diretamente em vinculo_sessao e na Store.
func TestR7B3PersistenciaEConcorrenciaVinculoSessao(t *testing.T) {
	sha := strings.Repeat("a", 40)

	// Parte 1: falha/barreira na etapa conferencia_identidade (reprodução da sonda R6) —
	// o vínculo A já foi gravado em vinculo_sessao antes de EstadoAgente, e execLock serializa
	// instâncias concorrentes do mesmo titular.
	for _, modo := range []string{"antes", "depois", "paralelo", "outro"} {
		t.Run("conferencia_identidade/"+modo, func(t *testing.T) {
			ctx, st, c, o, u, r, _ := setupR5(t)
			h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
			ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
			opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
				Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
				WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
			opts.RepoDir = t.TempDir()
			opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
			opts.Branch = "TG-148"
			var enviadas []string
			h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
				enviadas = append(enviadas, s)
				return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
			}
			definir := func(snap, est string) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: snap}}
				h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
				h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: est}}
			}
			definir("A", "B")
			w := &storeBarreiraR7{Store: st, etapaAlvo: "conferencia_identidade", modo: modo, chegou: make(chan struct{}), liberar: make(chan struct{})}
			fim := make(chan error, 1)
			go func() { _, err := despacho.ExecutarDespacho(ctx, w, &c, ad, opts); fim <- err }()
			if modo == "paralelo" || modo == "outro" {
				select {
				case <-w.chegou:
				case <-time.After(10 * time.Second):
					t.Fatal("barreira não atingida")
				}
				definir("B", "B")
				p := opts
				if modo == "outro" {
					p.TitularExecucao = "outro"
				}
				_, errConc := despacho.ExecutarDespacho(ctx, st, &c, ad, p)
				if errConc == nil {
					t.Fatalf("chamada concorrente (%s) não foi recusada", modo)
				}
				if modo == "outro" && !strings.Contains(errConc.Error(), "titular_divergente") {
					t.Fatalf("outro titular: esperava titular_divergente, veio %v", errConc)
				}
				if modo == "paralelo" && !strings.Contains(errConc.Error(), "efeito_em_andamento") {
					t.Fatalf("mesmo titular paralelo: esperava efeito_em_andamento, veio %v", errConc)
				}
				if h.prompts.Load() != 0 {
					t.Fatalf("concorrente enviou prompt a B: %v", enviadas)
				}
				close(w.liberar)
			}
			if err1 := <-fim; err1 == nil || !strings.Contains(err1.Error(), "sessao_alterada") {
				t.Fatalf("primeira chamada: esperava sessao_alterada, veio %v", err1)
			}
			if s, _ := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" {
				t.Fatalf("vínculo na Store deveria ser A, veio %q", s)
			}
			// Retomadas com B/B: recusadas, zero prompts.
			definir("B", "B")
			for i := 0; i < 2; i++ {
				if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
					t.Fatalf("retoma B #%d: esperava sessao_alterada, veio %v", i, err)
				}
				if h.prompts.Load() != 0 {
					t.Fatalf("retoma B #%d enviou prompt: %v", i, enviadas)
				}
			}
			// Recuperação legítima de A + replay sem duplicação.
			definir("A", "A")
			for i := 0; i < 2; i++ {
				res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
				if err != nil || !res.PromptEnviado {
					t.Fatalf("retoma A #%d: %+v err=%v", i, res, err)
				}
			}
			if len(enviadas) != 1 || enviadas[0] != "A" {
				t.Fatalf("esperava um único envio a A, veio %v", enviadas)
			}
			if s, est := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" || est != central.DespachoEnviado {
				t.Fatalf("estado final: sessão=%q estado=%s", s, est)
			}
		})
	}

	// Parte 2: falha/barreira DIRETAMENTE na etapa vinculo_sessao (write-ahead).
	for _, modo := range []string{"antes", "antes_offline_total", "depois", "paralelo", "outro"} {
		t.Run("vinculo_sessao/"+modo, func(t *testing.T) {
			ctx, st, c, o, u, r, _ := setupR5(t)
			agora := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
			st.Now = func() time.Time { return agora }
			h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
			ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
			opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
				Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
				WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
			opts.RepoDir = t.TempDir()
			opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
			opts.Branch = "TG-148"
			var enviadas []string
			h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
				enviadas = append(enviadas, s)
				return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
			}
			definir := func(snap, est string) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: snap}}
				h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
				h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: est}}
			}
			definir("A", "B")
			w := &storeBarreiraR7{
				Store: st, etapaAlvo: "vinculo_sessao", modo: modo,
				falharConcluir: modo == "antes_offline_total",
				chegou:         make(chan struct{}), liberar: make(chan struct{}),
			}
			fim := make(chan error, 1)
			go func() { _, err := despacho.ExecutarDespacho(ctx, w, &c, ad, opts); fim <- err }()
			if modo == "paralelo" || modo == "outro" {
				select {
				case <-w.chegou:
				case <-time.After(10 * time.Second):
					t.Fatal("barreira vinculo_sessao não atingida")
				}
				definir("B", "B")
				p := opts
				if modo == "outro" {
					p.TitularExecucao = "outro"
				}
				_, errConc := despacho.ExecutarDespacho(ctx, st, &c, ad, p)
				if errConc == nil {
					t.Fatalf("concorrente (%s) em vinculo_sessao foi aceito", modo)
				}
				if h.prompts.Load() != 0 {
					t.Fatalf("concorrente (%s) enviou prompt a B: %v", modo, enviadas)
				}
				close(w.liberar)
			}
			err1 := <-fim
			if err1 == nil {
				t.Fatalf("primeira chamada (%s) deveria falhar", modo)
			}

			definir("B", "B")
			switch modo {
			case "antes", "antes_offline_total":
				// Falha ANTES do commit do vínculo: Store não tem sessão, mas lock write-ahead impede
				// adoção de B tanto imediatamente quanto após vencimento do TTL do lock!
				if s, _ := sessaoGravadaR5(t, ctx, st, &c, u); s != "" {
					t.Fatalf("falha antes do commit não deveria gravar sessão, veio %q", s)
				}
				for i := 0; i < 2; i++ {
					if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil {
						t.Fatalf("retomada B #%d após falha antes do commit aceita", i)
					}
				}
				if modo == "antes_offline_total" {
					// Avança o relógio além do TTL de 60s do efeito lock (mantendo reserva válida de 5m).
					agora = agora.Add(90 * time.Second)
					if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "vinculo_sessao_incerto") {
						t.Fatalf("após expiração do lock offline, esperava vinculo_sessao_incerto, veio %v", err)
					}
				}
				if len(enviadas) != 0 || h.prompts.Load() != 0 {
					t.Fatalf("envio indevido a B após falha pré-commit: %v", enviadas)
				}
			case "depois", "paralelo", "outro":
				// Commit chegou à Store (A gravada): B/B é recusada e A/A recupera legitimamente uma vez.
				if s, _ := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" {
					t.Fatalf("%s: vínculo na Store deveria ser A, veio %q", modo, s)
				}
				for i := 0; i < 2; i++ {
					if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
						t.Fatalf("%s retoma B #%d: esperava sessao_alterada, veio %v", modo, i, err)
					}
				}
				if len(enviadas) != 0 {
					t.Fatalf("%s enviou a B: %v", modo, enviadas)
				}
				definir("A", "A")
				for i := 0; i < 2; i++ {
					res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
					if err != nil || !res.PromptEnviado {
						t.Fatalf("%s retoma A #%d: %+v err=%v", modo, i, res, err)
					}
				}
				if len(enviadas) != 1 || enviadas[0] != "A" {
					t.Fatalf("%s esperava 1 envio a A, veio %v", modo, enviadas)
				}
				if s, est := sessaoGravadaR5(t, ctx, st, &c, u); s != "A" || est != central.DespachoEnviado {
					t.Fatalf("%s estado final: sessão=%q estado=%s", modo, s, est)
				}
			}
		})
	}

	// Parte 3: defesa em profundidade na própria Store — após gravar sessão A, nenhuma RPC
	// (AtualizarDespachoExecucao ou ReivindicarEnvioDespacho) consegue substituir por B.
	t.Run("store_imutabilidade_vinculo", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: "A"}}
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A"}}
		// Para por modelo_nao_observado já com vínculo A gravado.
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "modelo_nao_observado") {
			t.Fatalf("esperava modelo_nao_observado, veio %v", err)
		}
		ds, err := st.ConsultarDespachoExecucao(ctx, &c, central.FiltroDespachoExecucao{US: &u})
		if err != nil || len(ds) != 1 || ds[0].SessaoID == nil || *ds[0].SessaoID != "A" {
			t.Fatalf("despacho esperado com sessão A: %+v err=%v", ds, err)
		}
		d := ds[0]
		sessB := "B"
		if _, err := st.AtualizarDespachoExecucao(ctx, &c, u, central.AtualizacaoDespachoExecucao{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
			SessaoID: &sessB,
		}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
			t.Fatalf("Store aceitou trocar sessão A para B em AtualizarDespachoExecucao: %v", err)
		}
		if _, err := st.AtualizarDespachoExecucao(ctx, &c, u, central.AtualizacaoDespachoExecucao{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
		}); err != nil {
			t.Fatalf("marcar pronto_para_envio mantendo A: %v", err)
		}
		if _, err := st.ReivindicarEnvioDespacho(ctx, &c, u, central.PedidoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "B", SHA: sha,
		}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
			t.Fatalf("Store aceitou reivindicar envio com sessão B: %v", err)
		}
	})
}

type aprovacaoIgnorada169 struct{ *central.Store }

func (s aprovacaoIgnorada169) AprovarPR(context.Context, *central.Coordenador, refs.US, central.AprovacaoPR) (central.PRAprovada, error) {
	return central.PRAprovada{ReplayIgnorado: true}, nil
}

func TestEsperaTecnicaRetomadaR2(t *testing.T) {
	sha := strings.Repeat("a", 40)
	pr := "https://github.com/BasisTI/orq/pull/99"
	c := novoCenarioRevisaoR5(t, sha)
	c.opts.TitularExecucao = ""
	if _, err := c.parecer(pr, sha, "aprovada", false, true, "gpt-6.3-astra"); err != nil {
		t.Fatal(err)
	}
	c.forja.mu.Lock()
	c.forja.pr.CIVerde = true
	c.forja.mu.Unlock()
	opts := c.opts
	opts.PRURL, opts.SHA, opts.ManterReservaProdutora, opts.ModeloProdutor = pr, sha, true, "gpt-6.3-astra"
	for i, n := range []int{1, 1, 2} {
		out, err := despacho.ExecutarTransicao(c.ctx, aprovacaoIgnorada169{c.st}, &c.coord, c.ad, opts)
		if err == nil || !strings.Contains(err.Error(), "aprovacao_replay_ignorado_ou_sha_divergente") || out.EstadoFinal != central.TransicaoImpedida {
			t.Fatal(out, err)
		}
		es, err := c.st.ConsultarEsperasTecnicas(c.ctx, c.onda.ID, &c.u)
		if err != nil || len(es) != n {
			t.Fatal(es, err)
		}
		if i == 1 {
			e := es[0]
			if _, err := c.st.ResolverEsperaTecnica(c.ctx, &c.coord, c.u, central.PedidoEspera{OndaID: c.onda.ID, Ciclo: 1, Chave: "resolver", ID: e.ID, Revisao: e.Revisao, Evidencia: "reavaliada"}); err != nil {
				t.Fatal(err)
			}
		}
	}
}
