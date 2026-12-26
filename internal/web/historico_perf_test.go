package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type fonteEspiaHistorico struct {
	Fonte
	snapChamadas    int
	resumoChamadas  int
	paginaChamadas  int
	falharResumo    bool
	falharHistorico bool
}

func (f *fonteEspiaHistorico) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	f.snapChamadas++
	return f.Fonte.Snapshot(ctx, incluirEncerradas)
}

func (f *fonteEspiaHistorico) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error) {
	f.snapChamadas++
	return f.Fonte.SnapshotWeb(ctx, incluirEncerradas)
}

func (f *fonteEspiaHistorico) ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error) {
	f.resumoChamadas++
	if f.falharResumo {
		return central.ResumoCabecalhoWeb{}, errors.New("banco ocupado simulado")
	}
	return f.Fonte.ResumoCabecalhoWeb(ctx)
}

func (f *fonteEspiaHistorico) PaginaHistoricoWeb(ctx context.Context, pagina, limite int) (central.PaginaHistoricoWeb, error) {
	f.paginaChamadas++
	if f.falharHistorico {
		return central.PaginaHistoricoWeb{}, errors.New("erro simulado")
	}
	return f.Fonte.PaginaHistoricoWeb(ctx, pagina, limite)
}

func TestHistoricoNaoChamaSnapshotEValidaPaginasAbasEMaquinas(t *testing.T) {
	c := vazia(t, false)
	agora := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	c.st.Now = func() time.Time { return agora }

	uAna, err := c.st.GarantirUsuario(c.ctx, "ana", "ana")
	c.ok(err)
	uBia, err := c.st.GarantirUsuario(c.ctx, "bia", "Bia Lima")
	c.ok(err)
	ctxAna := central.ComUsuario(c.ctx, uAna)
	ctxBia := central.ComUsuario(c.ctx, uBia)

	// Máquinas da Ana (online) e da Bia (online).
	ctxAnaM := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "maq-ana", Hostname: "desk-ana"})
	ctxBiaM := central.ComMaquina(ctxBia, central.MaquinaLocal{Chave: "maq-bia", Hostname: "desk-bia"})
	_, err = c.st.PulsarMaquina(ctxAnaM)
	c.ok(err)
	_, err = c.st.PulsarMaquina(ctxBiaM)
	c.ok(err)

	// Ondas abertas da Ana e da Bia.
	coAna, err := c.st.RegistrarCoord(ctxAnaM, central.Registro{Nome: "ca", Pane: "wA:ca", Projeto: "proja"})
	c.ok(err)
	_, err = c.st.CriarOnda(ctxAnaM, coAna, central.NovaOnda{Titulo: "Onda Ana", US: []refs.US{{Projeto: "proja", Ref: 10}}})
	c.ok(err)
	_, err = c.st.AbrirPendencia(ctxAnaM, nil, refs.US{Projeto: "proja", Ref: 10}, "duvida", "pendencia aberta ana", "")
	c.ok(err)

	coBia, err := c.st.RegistrarCoord(ctxBiaM, central.Registro{Nome: "cb", Pane: "wB:cb", Projeto: "projb"})
	c.ok(err)
	_, err = c.st.CriarOnda(ctxBiaM, coBia, central.NovaOnda{Titulo: "Onda Bia", US: []refs.US{{Projeto: "projb", Ref: 20}}})
	c.ok(err)
	_, err = c.st.AbrirPendencia(ctxBiaM, nil, refs.US{Projeto: "projb", Ref: 20}, "duvida", "pendencia aberta bia", "")
	c.ok(err)

	// 45 pendências resolvidas da Ana (3 páginas: 20, 20, 5) e 10 da Bia.
	for i := 1; i <= 45; i++ {
		c.st.Now = func() time.Time { return agora.Add(time.Duration(i) * time.Second) }
		p, err := c.st.AbrirPendencia(ctxAnaM, nil, refs.US{Projeto: "proja", Ref: 10}, "duvida", fmt.Sprintf("ana hist %02d", i), "")
		c.ok(err)
		_, err = c.st.ResolverPendencia(ctxAnaM, nil, refs.Pend{US: refs.US{Projeto: "proja", Ref: 10}, Numero: p.Numero}, "ok")
		c.ok(err)
	}
	for i := 1; i <= 10; i++ {
		c.st.Now = func() time.Time { return agora.Add(time.Duration(100+i) * time.Second) }
		p, err := c.st.AbrirPendencia(ctxBiaM, nil, refs.US{Projeto: "projb", Ref: 20}, "autorizacao", fmt.Sprintf("bia hist %02d", i), "")
		c.ok(err)
		_, err = c.st.ResolverPendencia(ctxBiaM, nil, refs.Pend{US: refs.US{Projeto: "projb", Ref: 20}, Numero: p.Numero}, "ok")
		c.ok(err)
	}
	c.st.Now = func() time.Time { return agora.Add(120 * time.Second) }
	// Atualiza heartbeat para manter máquinas online após avançar o relógio.
	_, err = c.st.PulsarMaquina(ctxAnaM)
	c.ok(err)
	_, err = c.st.PulsarMaquina(ctxBiaM)
	c.ok(err)

	espia := &fonteEspiaHistorico{Fonte: c.st}
	c.f.srv.Leitura = espia

	// 1. Primeira página (Ana dev): 20 itens, ordem decrescente (45..26), abas e máquina apenas da Ana.
	code, p1 := c.get("/historico")
	if code != 200 {
		t.Fatalf("GET /historico = %d", code)
	}
	if got := strings.Count(p1, "hist-item"); got != 20 {
		t.Fatalf("p1 itens = %d, quer 20", got)
	}
	contem(t, p1,
		"página 1 de 3",
		`href="/historico?pagina=2"`,
		"ana hist 45",
		"ana hist 26",
		`id="aba-n-todos">1</span>`,
		`id="aba-n-p-proja">1</span>`,
		`id="aba-n-pendencias">1</span>`,
		"desk-ana",
		`href="/p/proja/10/`,
		"[sem detalhe]",
	)
	naoContem(t, p1, "mais recentes", "bia hist", "projb", "desk-bia", "ana hist 25")

	// 2. Segunda página (Ana dev): 20 itens (25..06), links anterior e próxima.
	code, p2 := c.get("/historico?pagina=2")
	if code != 200 {
		t.Fatalf("GET /historico?pagina=2 = %d", code)
	}
	if got := strings.Count(p2, "hist-item"); got != 20 {
		t.Fatalf("p2 itens = %d, quer 20", got)
	}
	contem(t, p2, "página 2 de 3", `href="/historico?pagina=1"`, `href="/historico?pagina=3"`, "ana hist 25", "ana hist 06")
	naoContem(t, p2, "ana hist 26", "ana hist 05")

	// 3. Última página (Ana dev): 5 itens (05..01), apenas link anterior.
	code, p3 := c.get("/historico?pagina=3")
	if code != 200 {
		t.Fatalf("GET /historico?pagina=3 = %d", code)
	}
	if got := strings.Count(p3, "hist-item"); got != 5 {
		t.Fatalf("p3 itens = %d, quer 5", got)
	}
	contem(t, p3, "página 3 de 3", `href="/historico?pagina=2"`, "ana hist 05", "ana hist 01")
	naoContem(t, p3, "mais antigas")

	// 4. Bordas de parâmetro de página.
	for _, q := range []struct {
		caminho, espera string
	}{
		{"/historico?pagina=0", "página 1 de 3"},
		{"/historico?pagina=-4", "página 1 de 3"},
		{"/historico?pagina=abc", "página 1 de 3"},
		{"/historico?pagina=999", "página 3 de 3"},
	} {
		code, h := c.get(q.caminho)
		if code != 200 || !strings.Contains(h, q.espera) {
			t.Errorf("GET %s = %d, esperava %q", q.caminho, code, q.espera)
		}
	}

	// 5. Gerente vê todas as 55 resolvidas (3 páginas: 20, 20, 15), abas globais e máquinas de ambos.
	c.f.cookie = sessaoGerente(c, "gil")
	code, gp1 := c.get("/historico")
	if code != 200 {
		t.Fatalf("GET /historico (gerente) = %d", code)
	}
	contem(t, gp1,
		"página 1 de 3",
		"bia hist 10",
		"ana hist 45",
		`id="aba-n-todos">2</span>`,
		`id="aba-n-p-proja">1</span>`,
		`id="aba-n-p-projb">1</span>`,
		`id="aba-n-pendencias">2</span>`,
		"desk-ana",
		"desk-bia",
	)
	code, gp3 := c.get("/historico?pagina=3")
	if code != 200 || strings.Count(gp3, "hist-item") != 15 {
		t.Fatalf("GET /historico?pagina=3 (gerente) = %d, itens=%d, quer 15", code, strings.Count(gp3, "hist-item"))
	}

	// 6. Degradação graciosa: erro em ResumoCabecalhoWeb não derruba /historico.
	espia.falharResumo = true
	code, deg := c.get("/historico")
	if code != 200 {
		t.Fatalf("GET /historico degradado = %d, quer 200", code)
	}
	contem(t, deg, "página 1 de 3", "bia hist 10", `<a href="/">Todos</a>`, `<a href="/pendencias" aria-current="page">Pendências</a>`)
	naoContem(t, deg, `id="aba-n-todos"`)

	// 7. Regressão estrutural: ZERO chamadas a Snapshot em todas as requisições de /historico.
	if espia.snapChamadas != 0 {
		t.Errorf("Snapshot foi chamado %d vezes em /historico, quer 0", espia.snapChamadas)
	}
	if espia.resumoChamadas == 0 || espia.paginaChamadas == 0 {
		t.Errorf("esperava chamadas aos métodos dedicados: resumo=%d pagina=%d", espia.resumoChamadas, espia.paginaChamadas)
	}
}

// popularMassaHistorico cria um cenário isolado com volume equivalente ao observado em produção
// (8 coordenadores, 24 ondas abertas, 120 US com MRs/cache/pendências e 400 pendências resolvidas)
// e devolve o contexto autenticado da Ana (dev).
func popularMassaHistorico(tb testing.TB, st *central.Store, baseCtx context.Context) context.Context {
	tb.Helper()
	ok := func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatal(err)
		}
	}
	agora := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	uAna, err := st.GarantirUsuario(baseCtx, "ana", "ana")
	ok(err)
	uBia, err := st.GarantirUsuario(baseCtx, "bia", "Bia Lima")
	ok(err)
	ctxAna := central.ComUsuario(baseCtx, uAna)
	ctxBia := central.ComUsuario(baseCtx, uBia)

	ctxAnaM := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "m-ana-1", Hostname: "desk-ana"})
	ctxBiaM := central.ComMaquina(ctxBia, central.MaquinaLocal{Chave: "m-bia-1", Hostname: "desk-bia"})
	_, err = st.PulsarMaquina(ctxAnaM)
	ok(err)
	_, err = st.PulsarMaquina(ctxBiaM)
	ok(err)

	projetos := []string{"orq", "ecm", "catalogo", "faturamento"}
	panes := map[string]central.PaneHerdr{}
	refSeq := 100

	for ci := 0; ci < 8; ci++ {
		ctxDono := ctxAnaM
		if ci >= 5 {
			ctxDono = ctxBiaM
		}
		proj := projetos[ci%len(projetos)]
		coNome := fmt.Sprintf("coord-%02d", ci+1)
		paneCoord := fmt.Sprintf("wA:pC%02d", ci+1)
		panes[paneCoord] = central.PaneHerdr{Status: "idle", WorkspaceID: "wA"}
		co, err := st.RegistrarCoord(ctxDono, central.Registro{Nome: coNome, Pane: paneCoord, Projeto: proj})
		ok(err)
		for oi := 0; oi < 3; oi++ {
			uss := make([]refs.US, 0, 5)
			for ui := 0; ui < 5; ui++ {
				refSeq++
				uss = append(uss, refs.US{Projeto: proj, Ref: refSeq})
			}
			_, err := st.CriarOnda(ctxDono, co, central.NovaOnda{
				Titulo: fmt.Sprintf("Onda %s-%d", coNome, oi+1),
				US:     uss,
			})
			ok(err)
			for idx, u := range uss {
				paneUS := fmt.Sprintf("wA:pU%d", u.Ref)
				panes[paneUS] = central.PaneHerdr{Status: "working", WorkspaceID: "wA"}
				ok(st.GravarCache(ctxDono, central.FonteTaiga, u.Chave(), central.ValorTaiga{
					Titulo: fmt.Sprintf("Story %s #%d", u.Projeto, u.Ref),
					Status: "In Progress",
					URL:    fmt.Sprintf("https://taiga.exemplo.invalid/project/%s/us/%d", u.Projeto, u.Ref),
				}, nil))
				mrURL := fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", u.Projeto, u.Ref)
				_, _, err := st.AdicionarMR(ctxDono, &co, u, mrURL)
				ok(err)
				if idx == 0 {
					_, err := st.AbrirPendencia(ctxDono, &co, u, "duvida", fmt.Sprintf("aberta %d", u.Ref), paneUS)
					ok(err)
				}
			}
		}
	}
	ok(st.GravarCache(ctxAnaM, central.FonteHerdr, "", central.SessaoHerdr{Panes: panes, Workspaces: map[string]central.WorkspaceHerdr{}}, nil))

	alvo := refs.US{Projeto: "orq", Ref: 101}
	for i := 1; i <= 400; i++ {
		st.Now = func() time.Time { return agora.Add(time.Duration(i) * time.Second) }
		res, err := st.RegistrarPendencia(ctxAnaM, central.NovaPendencia{
			US:      alvo,
			Tipo:    "decisao",
			Titulo:  fmt.Sprintf("Decisão histórica %03d", i),
			Autor:   "worker",
			Detalhe: "Detalhe markdown com contexto suficiente para simular pendência real.",
			Opcoes:  []central.Opcao{{ID: 1, Titulo: "Aprovar"}, {ID: 2, Titulo: "Ajustar"}},
			Slug:    fmt.Sprintf("hist-%03d", i),
			Hash:    fmt.Sprintf("h-%03d", i),
		})
		ok(err)
		_, err = st.ResolverPendencia(ctxAnaM, nil, refs.Pend{US: alvo, Numero: res.Pendencia.Numero}, "aprovado")
		ok(err)
	}
	st.Now = func() time.Time { return agora.Add(500 * time.Second) }
	_, err = st.PulsarMaquina(ctxAnaM)
	ok(err)
	_, err = st.PulsarMaquina(ctxBiaM)
	ok(err)
	return ctxAna
}

func montarMassaHistorico(t *testing.T) (*cena, context.Context) {
	t.Helper()
	c := vazia(t, false)
	ctxAna := popularMassaHistorico(t, c.st, c.ctx)
	return c, ctxAna
}

// historicoLegado reproduz exatamente o fluxo anterior (ContarPendencias + ListarPendencias + comAbas->Snapshot)
// para medição controlada antes/depois no mesmo ambiente e massa.
func (s *Servidor) historicoLegado(w http.ResponseWriter, r *http.Request) (dContar, dListar, dSnap, dRender time.Duration) {
	pagina, _ := strconv.Atoi(r.FormValue("pagina"))
	if pagina < 1 {
		pagina = 1
	}
	f := central.FiltroPendencias{Resolvidas: true}
	t0 := time.Now()
	total, err := s.fonte().ContarPendencias(r.Context(), f)
	dContar = time.Since(t0)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	paginas := max((total+itensPorPagina-1)/itensPorPagina, 1)
	pagina = min(pagina, paginas)
	f.Limite, f.Deslocamento = itensPorPagina, (pagina-1)*itensPorPagina
	t1 := time.Now()
	ps, err := s.fonte().ListarPendencias(r.Context(), f)
	dListar = time.Since(t1)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	itens := make([]itemLista, len(ps))
	for i, p := range ps {
		itens[i] = s.item(p)
		if p.ResolvidaEm != nil {
			itens[i].Quando = "resolvida " + s.quando(*p.ResolvidaEm)
		}
	}
	t2 := time.Now()
	b := s.comAbas(r, base{Titulo: "Histórico", Usuario: usuarioDe(r)}, abaTabPendencias)
	dSnap = time.Since(t2)
	d := struct {
		base
		Itens             []itemLista
		Pagina, Paginas   int
		Anterior, Proxima string
	}{base: b, Itens: itens, Pagina: pagina, Paginas: paginas}
	if pagina > 1 {
		d.Anterior = "/historico?pagina=" + strconv.Itoa(pagina-1)
	}
	if pagina < paginas {
		d.Proxima = "/historico?pagina=" + strconv.Itoa(pagina+1)
	}
	t3 := time.Now()
	s.pagina(w, http.StatusOK, "historico", d)
	dRender = time.Since(t3)
	return
}

func TestHistoricoMedicaoAntesEDepois(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando medição de volume com -short")
	}
	c, ctxAna := montarMassaHistorico(t)
	// Garante modelos carregados no servidor.
	_ = c.f.srv.Handler()
	srvAtual := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.f.srv.historico(w, r.WithContext(ctxAna))
	}))
	defer srvAtual.Close()

	// Handler para o fluxo legado usando o mesmo Servidor/Store.
	var ultContar, ultListar, ultSnap, ultRender time.Duration
	srvLegado := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ultContar, ultListar, ultSnap, ultRender = c.f.srv.historicoLegado(w, r.WithContext(ctxAna))
	}))
	defer srvLegado.Close()

	client := &http.Client{Timeout: 10 * time.Second}
	const aberturas = 6 // 1ª abertura + 5 repetições

	for _, caminho := range []string{"/historico", "/historico?pagina=2"} {
		t.Logf("=== Cenário %s (volume: 8 coords, 24 ondas abertas, 120 US, 400 resolvidas) ===", caminho)

		// 1. ANTES (legado)
		var htmlLegado string
		for i := 0; i < aberturas; i++ {
			req, _ := http.NewRequest("GET", srvLegado.URL+caminho, nil)
			tIni := time.Now()
			resp, err := client.Do(req)
			c.ok(err)
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			c.ok(err)
			dHTTP := time.Since(tIni)
			if resp.StatusCode != 200 {
				t.Fatalf("legado %s = %d", caminho, resp.StatusCode)
			}
			if i == 0 {
				htmlLegado = string(body)
			}
			fase := "rep"
			if i == 0 {
				fase = "1a "
			}
			t.Logf("[ANTES  %s #%d] contar=%.2fms listar=%.2fms snapshot=%.2fms render=%.2fms total_http=%.2fms bytes=%d",
				fase, i+1,
				float64(ultContar.Microseconds())/1000,
				float64(ultListar.Microseconds())/1000,
				float64(ultSnap.Microseconds())/1000,
				float64(ultRender.Microseconds())/1000,
				float64(dHTTP.Microseconds())/1000,
				len(body),
			)
		}

		// 2. DEPOIS (otimizado — medição de etapas internas + HTTP completo)
		var htmlNovo string
		for i := 0; i < aberturas; i++ {
			pagina := 1
			if strings.Contains(caminho, "pagina=2") {
				pagina = 2
			}
			tP := time.Now()
			pag, err := c.st.PaginaHistoricoWeb(ctxAna, pagina, itensPorPagina)
			dPag := time.Since(tP)
			c.ok(err)

			tR := time.Now()
			res, err := c.st.ResumoCabecalhoWeb(ctxAna)
			dRes := time.Since(tR)
			c.ok(err)

			// Renderização isolada em buffer.
			var buf bytes.Buffer
			itens := make([]itemLista, len(pag.Itens))
			for j, p := range pag.Itens {
				itens[j] = c.f.srv.item(p)
				if p.ResolvidaEm != nil {
					itens[j].Quando = "resolvida " + c.f.srv.quando(*p.ResolvidaEm)
				}
			}
			dDados := struct {
				base
				Itens             []itemLista
				Pagina, Paginas   int
				Anterior, Proxima string
			}{
				base:    base{Titulo: "Histórico", Usuario: "ana", Abas: abasDeResumo(res, abaTabPendencias), Maquinas: topoMaquinas(res.Maquinas, false)},
				Itens:   itens,
				Pagina:  pag.Pagina,
				Paginas: pag.Paginas,
			}
			tRen := time.Now()
			c.ok(c.f.srv.modelos.ExecuteTemplate(&buf, "historico", dDados))
			dRen := time.Since(tRen)

			// Requisição HTTP real ponta a ponta (servidor + renderização + transferência).
			req, _ := http.NewRequest("GET", srvAtual.URL+caminho, nil)
			tIni := time.Now()
			resp, err := client.Do(req)
			c.ok(err)
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			c.ok(err)
			dHTTP := time.Since(tIni)
			if resp.StatusCode != 200 {
				t.Fatalf("otimizado %s = %d", caminho, resp.StatusCode)
			}
			if i == 0 {
				htmlNovo = string(body)
			}
			if dHTTP > time.Second {
				t.Errorf("otimizado %s abertura #%d levou %v (> 1s)", caminho, i+1, dHTTP)
			}
			fase := "rep"
			if i == 0 {
				fase = "1a "
			}
			t.Logf("[DEPOIS %s #%d] pagina_db=%.2fms resumo_db=%.2fms render=%.2fms total_http=%.2fms bytes=%d",
				fase, i+1,
				float64(dPag.Microseconds())/1000,
				float64(dRes.Microseconds())/1000,
				float64(dRen.Microseconds())/1000,
				float64(dHTTP.Microseconds())/1000,
				len(body),
			)
		}

		// Garante equivalência exata do HTML entre legado e otimizado.
		if htmlNovo != htmlLegado {
			t.Errorf("HTML divergiu entre legado e otimizado em %s (len novo=%d, legado=%d)", caminho, len(htmlNovo), len(htmlLegado))
		}
	}
}

func BenchmarkHistoricoWeb(b *testing.B) {
	st, err := central.Open(context.Background(), pgteste.Novo(b))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	ctxAna := popularMassaHistorico(b, st, context.Background())
	srv := &Servidor{St: st}
	_ = srv.Handler()

	b.Run("Antes/Pagina1", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/historico", nil).WithContext(ctxAna)
			srv.historicoLegado(w, r)
			if w.Code != 200 {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
	b.Run("Depois/Pagina1", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/historico", nil).WithContext(ctxAna)
			srv.historico(w, r)
			if w.Code != 200 {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
	b.Run("Antes/Pagina2", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/historico?pagina=2", nil).WithContext(ctxAna)
			srv.historicoLegado(w, r)
			if w.Code != 200 {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
	b.Run("Depois/Pagina2", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/historico?pagina=2", nil).WithContext(ctxAna)
			srv.historico(w, r)
			if w.Code != 200 {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
}
