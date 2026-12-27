package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type modoLeituraProjeto int

const (
	modoProjetoNovo modoLeituraProjeto = iota
	modoProjetoAntigo
	modoProjetoCentralGlobal
)

// fonteControleProjeto permite comparar no mesmo banco e no mesmo ambiente o caminho antigo
// (SnapshotWeb(false)), o intermediário (SnapshotCentralWeb global com projetos alheios) e o
// caminho novo (SnapshotProjetoWeb filtrado por slug).
type fonteControleProjeto struct {
	Fonte
	modo             modoLeituraProjeto
	chamadasProjeto  atomic.Int64
	chamadasCentral  atomic.Int64
	chamadasSnapshot atomic.Int64
}

func (f *fonteControleProjeto) SnapshotProjetoWeb(ctx context.Context, slug string) (central.SnapshotProjetoWeb, error) {
	f.chamadasProjeto.Add(1)
	switch f.modo {
	case modoProjetoAntigo:
		sw, err := f.Fonte.SnapshotWeb(ctx, false)
		if err != nil {
			return central.SnapshotProjetoWeb{}, err
		}
		return central.SnapshotProjetoWeb{
			SnapshotWeb: sw,
			ResumoAbas:  resumoAbasDeSnapshotTeste(sw.Snapshot),
		}, nil
	case modoProjetoCentralGlobal:
		sw, err := f.Fonte.SnapshotCentralWeb(ctx)
		if err != nil {
			return central.SnapshotProjetoWeb{}, err
		}
		return central.SnapshotProjetoWeb{
			SnapshotWeb: sw,
			ResumoAbas:  resumoAbasDeSnapshotTeste(sw.Snapshot),
		}, nil
	default:
		return f.Fonte.SnapshotProjetoWeb(ctx, slug)
	}
}

func (f *fonteControleProjeto) SnapshotCentralWeb(ctx context.Context) (central.SnapshotWeb, error) {
	f.chamadasCentral.Add(1)
	return f.Fonte.SnapshotCentralWeb(ctx)
}

func (f *fonteControleProjeto) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error) {
	f.chamadasSnapshot.Add(1)
	return f.Fonte.SnapshotWeb(ctx, incluirEncerradas)
}

func resumoAbasDeSnapshotTeste(snap central.Snapshot) central.ResumoCabecalhoWeb {
	tons := make(map[string]int, len(snap.Projetos))
	for _, p := range snap.Projetos {
		tons[p.Projeto] = p.Indice
	}
	porProj := map[string]int{}
	total := 0
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			total++
			vistos := map[string]bool{}
			for _, u := range o.US {
				if !vistos[u.Projeto] {
					vistos[u.Projeto] = true
					porProj[u.Projeto]++
				}
			}
		}
	}
	projs := make([]central.ProjetoAbaWeb, 0, len(porProj))
	for slug, n := range porProj {
		projs = append(projs, central.ProjetoAbaWeb{Projeto: slug, Ondas: n, Indice: tons[slug]})
	}
	pends := 0
	for _, p := range snap.PendenciasAbertas {
		if p.Estado == central.EstadoAberta {
			pends++
		}
	}
	return central.ResumoCabecalhoWeb{
		TotalOndasAbertas: total,
		Projetos:          projs,
		PendenciasAbertas: pends,
		Maquinas:          snap.Maquinas,
	}
}

type cenarioProjetosSemeado struct {
	cookieAna     string
	cookieBruno   string
	cookieGerente string
	ondaIacID     int64
	coordBruno    central.Coordenador
	ctxBrunoOn    context.Context
}

// semearCenarioProjetosCentral cria massa isolada equivalente ao ambiente da story #175:
// orq (2 ondas), liven-painel (1 onda) e plataforma-iac (1 onda), com coordenadores, máquinas
// online e offline, US, Taiga, MRs, specs, pendências, mensagens e onda encerrada de controle.
// Opcionalmente adiciona ondas em projetos alheios para medir o custo de projetos fora do filtro.
func semearCenarioProjetosCentral(t testing.TB, st *central.Store, agora time.Time, usPorOnda, projetosAlheios, ondasPorAlheio int, comMultiProjeto bool) cenarioProjetosSemeado {
	t.Helper()
	ctx := context.Background()
	st.Now = func() time.Time { return agora }

	ana, err := st.EntrarUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	bruno, err := st.EntrarUsuario(ctx, "bruno", "Bruno")
	if err != nil {
		t.Fatal(err)
	}
	gerente, err := st.EntrarUsuario(ctx, "ger", "Gerente")
	if err != nil {
		t.Fatal(err)
	}
	gerente.Gerente = true

	cookieAna := sessaoDe(t, ctx, st, "ana")
	cookieBruno := sessaoDe(t, ctx, st, "bruno")
	cookieGerente := sessaoGerenteStore(t, ctx, st, "ger")

	ctxAna := central.ComUsuario(ctx, ana)
	ctxBruno := central.ComUsuario(ctx, bruno)
	ctxAnaOn := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "ana-on", Hostname: "host-ana-on"})
	ctxAnaOff := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "ana-off", Hostname: "host-ana-off"})
	ctxBrunoOn := central.ComMaquina(ctxBruno, central.MaquinaLocal{Chave: "bruno-on", Hostname: "host-bruno-on"})

	st.Now = func() time.Time { return agora.Add(-2 * time.Hour) }
	if _, err := st.PulsarMaquina(ctxAnaOff); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return agora }
	if _, err := st.PulsarMaquina(ctxAnaOn); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxBrunoOn); err != nil {
		t.Fatal(err)
	}

	panesAnaOn := map[string]central.PaneHerdr{}
	panesAnaOff := map[string]central.PaneHerdr{}
	panesBrunoOn := map[string]central.PaneHerdr{}

	coAnaOn1, err := st.RegistrarCoord(ctxAnaOn, central.Registro{Nome: "coord-orq-1", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	coAnaOff, err := st.RegistrarCoord(ctxAnaOff, central.Registro{Nome: "coord-orq-2", Pane: "wA:p2", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	coAnaLiven, err := st.RegistrarCoord(ctxAnaOn, central.Registro{Nome: "coord-liven", Pane: "wA:p3", Workspace: "wA", Projeto: "liven-painel"})
	if err != nil {
		t.Fatal(err)
	}
	coBruno, err := st.RegistrarCoord(ctxBrunoOn, central.Registro{Nome: "coord-iac", Pane: "wA:p4", Workspace: "wA", Projeto: "plataforma-iac"})
	if err != nil {
		t.Fatal(err)
	}
	panesAnaOn["wA:p1"] = central.PaneHerdr{Status: "idle", Rotulo: "pane-orq-1", WorkspaceID: "wA"}
	panesAnaOff["wA:p2"] = central.PaneHerdr{Status: "idle", Rotulo: "pane-orq-2-off", WorkspaceID: "wA"}
	panesAnaOn["wA:p3"] = central.PaneHerdr{Status: "working", Rotulo: "pane-liven", WorkspaceID: "wA"}
	panesBrunoOn["wA:p4"] = central.PaneHerdr{Status: "idle", Rotulo: "pane-iac", WorkspaceID: "wA"}

	refSeq := 1
	criarOnda := func(cctx context.Context, co central.Coordenador, panes map[string]central.PaneHerdr, titulo, nome string, usRefs []refs.US) int64 {
		o, err := st.CriarOnda(cctx, co, central.NovaOnda{
			Titulo: titulo,
			Nome:   nome,
			Ate:    "mr-pronta",
			Ordem:  "livre",
			US:     usRefs,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.EnviarMensagem(central.ComUsuario(ctx, gerente), o.ID, "Mensagem na "+nome, ""); err != nil {
			t.Fatal(err)
		}
		for j, u := range usRefs {
			paneUS := fmt.Sprintf("wA:p%d", 200+u.Ref)
			panes[paneUS] = central.PaneHerdr{Status: "working", Rotulo: fmt.Sprintf("TG-%d", u.Ref), WorkspaceID: "wA"}
			if j == 0 {
				if _, _, err := st.AtualizarStatus(cctx, &co, u, central.MudancaStatus{
					Status: "exec", Pane: strPtr(paneUS), Papel: strPtr("implementacao"), Modelo: strPtr("gemini-4-neon-medium"), Esforco: strPtr("medium"),
				}); err != nil {
					t.Fatal(err)
				}
			}
			bTaiga, _ := json.Marshal(central.ValorTaiga{
				Titulo: fmt.Sprintf("Story %s", u.Chave()), Status: "In progress", URL: fmt.Sprintf("https://taiga.local/%d", u.Ref),
				Epicos: []central.EpicoTaiga{{Ref: 10 + j%2, Titulo: fmt.Sprintf("Épico %d", 10+j%2)}},
			})
			if err := st.GravarCache(cctx, central.FonteTaiga, u.Chave(), bTaiga, nil); err != nil {
				t.Fatal(err)
			}
			mrURL := fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", u.Projeto, u.Ref)
			if _, _, err := st.AdicionarMR(cctx, &co, u, mrURL); err != nil {
				t.Fatal(err)
			}
			pipe := "sucesso"
			estado := "pronta"
			if j == 0 {
				pipe = "falhou"
				estado = "aberta"
			}
			if err := st.GravarMR(cctx, mrURL, central.ValorMR{
				Estado: estado, Pipeline: pipe, Aprovacao: "aprovada", SituacaoEm: agora.Format(time.RFC3339),
			}, nil); err != nil {
				t.Fatal(err)
			}
			if j%2 == 0 {
				if _, err := st.RegistrarSpec(cctx, &co, u, fmt.Sprintf("docs/specs/e/tg-%d", u.Ref), mrURL, false); err != nil {
					t.Fatal(err)
				}
			}
			if j == 0 {
				if _, err := st.AbrirPendencia(cctx, &co, u, "duvida", fmt.Sprintf("Dúvida %s", u.Chave()), paneUS); err != nil {
					t.Fatal(err)
				}
			}
		}
		return o.ID
	}

	montarUS := func(proj string, n int) []refs.US {
		out := make([]refs.US, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, refs.US{Projeto: proj, Ref: refSeq})
			refSeq++
		}
		return out
	}

	// 1. orq (2 ondas): onda 1 em ana-on e onda 2 em ana-off.
	criarOnda(ctxAnaOn, coAnaOn1, panesAnaOn, "Onda Orq 1", "onda-orq-1", montarUS("orq", usPorOnda))
	usOrq2 := montarUS("orq", usPorOnda)
	if comMultiProjeto {
		// Intercala uma US de projeto secundário "sgo" mantendo a ordem exata das US.
		usOrq2 = append(usOrq2[:1], append([]refs.US{{Projeto: "sgo", Ref: refSeq}}, usOrq2[1:]...)...)
		refSeq++
	}
	criarOnda(ctxAnaOff, coAnaOff, panesAnaOff, "Onda Orq 2", "onda-orq-2", usOrq2)

	// 2. liven-painel (1 onda): ana-on.
	criarOnda(ctxAnaOn, coAnaLiven, panesAnaOn, "Onda Liven Painel", "onda-liven", montarUS("liven-painel", usPorOnda))

	// 3. plataforma-iac (1 onda): bruno-on (invisível para Ana, visível para Bruno e Gerente).
	ondaIacID := criarOnda(ctxBrunoOn, coBruno, panesBrunoOn, "Onda Plataforma IaC", "onda-iac", montarUS("plataforma-iac", usPorOnda))

	// 4. Projetos alheios opcionais (para quantificar o custo de projetos fora do filtro).
	for p := 0; p < projetosAlheios; p++ {
		proj := fmt.Sprintf("alheio-%02d", p+1)
		for k := 0; k < ondasPorAlheio; k++ {
			criarOnda(ctxAnaOn, coAnaOn1, panesAnaOn, fmt.Sprintf("Onda %s %d", proj, k+1), fmt.Sprintf("onda-%s-%d", proj, k+1), montarUS(proj, usPorOnda))
		}
	}

	// 5. Onda encerrada de controle (projeto exclusivo encerrado-only deve retornar 404).
	oEnc, err := st.CriarOnda(ctxAnaOn, coAnaOn1, central.NovaOnda{
		Titulo: "Onda Encerrada Controle",
		US:     []refs.US{{Projeto: "encerrado-only", Ref: 9999}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAnaOn, coAnaOn1.Nome, oEnc.ID); err != nil {
		t.Fatal(err)
	}

	gravarHerdr := func(cctx context.Context, ps map[string]central.PaneHerdr) {
		b, _ := json.Marshal(central.SessaoHerdr{Panes: ps, Workspaces: map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}}})
		if err := st.GravarCache(cctx, central.FonteHerdr, "", b, nil); err != nil {
			t.Fatal(err)
		}
	}
	gravarHerdr(ctxAnaOn, panesAnaOn)
	gravarHerdr(ctxAnaOff, panesAnaOff)
	gravarHerdr(ctxBrunoOn, panesBrunoOn)

	return cenarioProjetosSemeado{
		cookieAna:     cookieAna,
		cookieBruno:   cookieBruno,
		cookieGerente: cookieGerente,
		ondaIacID:     ondaIacID,
		coordBruno:    coBruno,
		ctxBrunoOn:    ctxBrunoOn,
	}
}

func novoServidorProjetoControle(t testing.TB, st *central.Store, agora time.Time, modo modoLeituraProjeto) (http.Handler, *fonteControleProjeto) {
	t.Helper()
	fc := &fonteControleProjeto{Fonte: st, modo: modo}
	s := &Servidor{St: st, Leitura: fc, Agora: func() time.Time { return agora }}
	autenticar(t, s)
	return s.Handler(), fc
}

func extrairVivoQuery(t *testing.T, html string) string {
	t.Helper()
	vStart := strings.Index(html, `hx-vals="`)
	if vStart < 0 {
		t.Fatal("hx-vals não encontrado no HTML")
	}
	rawVals := html[vStart+len(`hx-vals="`):]
	rawVals = rawVals[:strings.IndexByte(rawVals, '"')]
	rawVals = strings.ReplaceAll(strings.ReplaceAll(rawVals, "&#34;", `"`), "&quot;", `"`)
	var vals map[string]string
	if err := json.Unmarshal([]byte(rawVals), &vals); err != nil {
		t.Fatalf("hx-vals inválido (%s): %v", rawVals, err)
	}
	return "/vivo?" + url.Values{"v": {vals["v"]}, "o": {vals["o"]}, "u": {vals["u"]}, "a": {vals["a"]}}.Encode()
}

func TestProjetoEquivalenciaHTMLVisibilidadeEBordas(t *testing.T) {
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cen := semearCenarioProjetosCentral(t, st, agora, 4, 0, 0, true)

	hNovo, fcNovo := novoServidorProjetoControle(t, st, agora, modoProjetoNovo)
	hAntigo, _ := novoServidorProjetoControle(t, st, agora, modoProjetoAntigo)

	fazerGET := func(h http.Handler, cookie, alvo string, headers map[string]string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, alvo, nil)
		req.Host = "pend.exemplo"
		req.Header.Set("Cookie", cookie)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	casos := []struct {
		nome       string
		cookie     string
		url        string
		wantStatus int
	}{
		{"gerente_orq", cen.cookieGerente, "/projeto/orq", http.StatusOK},
		{"gerente_liven_painel", cen.cookieGerente, "/projeto/liven-painel", http.StatusOK},
		{"gerente_plataforma_iac", cen.cookieGerente, "/projeto/plataforma-iac", http.StatusOK},
		{"gerente_sgo_multiprojeto", cen.cookieGerente, "/projeto/sgo", http.StatusOK},
		{"gerente_encerrado_404", cen.cookieGerente, "/projeto/encerrado-only", http.StatusNotFound},
		{"gerente_inexistente_404", cen.cookieGerente, "/projeto/inexistente", http.StatusNotFound},
		{"dev_ana_orq", cen.cookieAna, "/projeto/orq", http.StatusOK},
		{"dev_ana_liven_painel", cen.cookieAna, "/projeto/liven-painel", http.StatusOK},
		{"dev_ana_iac_alheio_404", cen.cookieAna, "/projeto/plataforma-iac", http.StatusNotFound},
		{"dev_bruno_iac", cen.cookieBruno, "/projeto/plataforma-iac", http.StatusOK},
		{"dev_bruno_orq_alheio_404", cen.cookieBruno, "/projeto/orq", http.StatusNotFound},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			cAnt, bAnt := fazerGET(hAntigo, tc.cookie, tc.url, nil)
			cNov, bNov := fazerGET(hNovo, tc.cookie, tc.url, nil)
			if cAnt != tc.wantStatus || cNov != tc.wantStatus {
				t.Fatalf("status inesperado em %s: antigo=%d novo=%d want=%d", tc.nome, cAnt, cNov, tc.wantStatus)
			}
			if bAnt != bNov {
				t.Fatalf("divergência HTML byte-a-byte em %s (len antigo=%d novo=%d)", tc.nome, len(bAnt), len(bNov))
			}
		})
	}

	// Verifica /vivo byte-a-byte para cada um dos três slugs no perfil Gerente.
	for _, slug := range []string{"orq", "liven-painel", "plataforma-iac"} {
		t.Run("vivo_"+slug, func(t *testing.T) {
			_, html := fazerGET(hNovo, cen.cookieGerente, "/projeto/"+slug, nil)
			vivoURL := extrairVivoQuery(t, html)
			hdr := map[string]string{"HX-Current-URL": "https://pend.exemplo/projeto/" + slug}

			antesProj := fcNovo.chamadasProjeto.Load()
			antesCentral := fcNovo.chamadasCentral.Load()
			cAnt, bAnt := fazerGET(hAntigo, cen.cookieGerente, vivoURL, hdr)
			cNov, bNov := fazerGET(hNovo, cen.cookieGerente, vivoURL, hdr)
			if cAnt != http.StatusOK || cNov != http.StatusOK || bAnt != bNov {
				t.Fatalf("divergência em /vivo (%s): status %d vs %d, len %d vs %d", slug, cAnt, cNov, len(bAnt), len(bNov))
			}
			if fcNovo.chamadasProjeto.Load() != antesProj+1 || fcNovo.chamadasCentral.Load() != antesCentral {
				t.Fatalf("/vivo (%s) deve usar SnapshotProjetoWeb (projeto=%d->%d, central=%d->%d)",
					slug, antesProj, fcNovo.chamadasProjeto.Load(), antesCentral, fcNovo.chamadasCentral.Load())
			}
		})
	}

	// Encerra a única onda de plataforma-iac e verifica que /vivo continua equivalente ao antigo
	// (avisa que a lista mudou e atualiza as abas) e /projeto/plataforma-iac passa a retornar 404.
	_, htmlIacAntes := fazerGET(hNovo, cen.cookieGerente, "/projeto/plataforma-iac", nil)
	vivoIac := extrairVivoQuery(t, htmlIacAntes)
	if _, err := st.EncerrarOnda(cen.ctxBrunoOn, cen.coordBruno.Nome, cen.ondaIacID); err != nil {
		t.Fatal(err)
	}
	hdrIac := map[string]string{"HX-Current-URL": "https://pend.exemplo/projeto/plataforma-iac"}
	cAnt, bAnt := fazerGET(hAntigo, cen.cookieGerente, vivoIac, hdrIac)
	cNov, bNov := fazerGET(hNovo, cen.cookieGerente, vivoIac, hdrIac)
	if cAnt != http.StatusOK || cNov != http.StatusOK || bAnt != bNov {
		t.Fatalf("divergência em /vivo após encerrar última onda: status %d vs %d, len %d vs %d", cAnt, cNov, len(bAnt), len(bNov))
	}
	c404, _ := fazerGET(hNovo, cen.cookieGerente, "/projeto/plataforma-iac", nil)
	if c404 != http.StatusNotFound {
		t.Fatalf("esperava 404 após encerrar última onda de plataforma-iac, obteve %d", c404)
	}
}

// TestProjetoMedicaoAntesDepoisPorSlug mede em laboratório isolado (Postgres + HTTP loopback) a
// 1ª abertura (fria) e 5 repetições separadamente para /projeto/orq (2 ondas), /projeto/liven-painel
// (1 onda) e /projeto/plataforma-iac (1 onda), nos modos Antes (SnapshotWeb), Intermediário
// (SnapshotCentralWeb global) e Depois (SnapshotProjetoWeb), incluindo cenário com projetos alheios.
func TestProjetoMedicaoAntesDepoisPorSlug(t *testing.T) {
	medirCenario := func(t *testing.T, st *central.Store, agora time.Time, cookie, nome string, modo modoLeituraProjeto, rota string) []medicaoAbertura {
		t.Helper()
		h, _ := novoServidorProjetoControle(t, st, agora, modo)

		var curQueries atomic.Int64
		var curDBNs atomic.Int64
		var curRestanteNs atomic.Int64

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			curQueries.Store(0)
			curDBNs.Store(0)
			curRestanteNs.Store(0)
			r.Host = "pend.exemplo"
			ctx := central.ComObservadorSQL(r.Context(), func(_ string, d time.Duration) {
				curQueries.Add(1)
				curDBNs.Add(d.Nanoseconds())
			})
			inicioSrv := time.Now()
			h.ServeHTTP(w, r.WithContext(ctx))
			totalSrv := time.Since(inicioSrv)
			dbDur := time.Duration(curDBNs.Load())
			if totalSrv > dbDur {
				curRestanteNs.Store((totalSrv - dbDur).Nanoseconds())
			}
		})

		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: false}}

		resultados := make([]medicaoAbertura, 0, 6)
		for i := 0; i < 6; i++ {
			var inicio, primeiroByte time.Time
			req, err := http.NewRequest(http.MethodGet, srv.URL+rota, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Cookie", cookie)
			trace := &httptrace.ClientTrace{
				GotFirstResponseByte: func() { primeiroByte = time.Now() },
			}
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
			inicio = time.Now()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s abertura %d: %v", nome, i+1, err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			fim := time.Now()
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("%s abertura %d: status=%d err=%v", nome, i+1, resp.StatusCode, err)
			}
			m := medicaoAbertura{
				Consultas:       int(curQueries.Load()),
				DBExec:          time.Duration(curDBNs.Load()),
				RestanteHandler: time.Duration(curRestanteNs.Load()),
				TTFB:            primeiroByte.Sub(inicio),
				Transfer:        fim.Sub(primeiroByte),
				Total:           fim.Sub(inicio),
				BytesCorpo:      len(body),
			}
			resultados = append(resultados, m)
			rotulo := "fria"
			if i > 0 {
				rotulo = fmt.Sprintf("rep%d", i)
			}
			t.Logf("[%s] %s: queries=%d db_exec=%v restante_handler=%v ttfb=%v transfer=%v total=%v bytes=%d",
				nome, rotulo, m.Consultas, m.DBExec, m.RestanteHandler, m.TTFB, m.Transfer, m.Total, m.BytesCorpo)
		}
		return resultados
	}

	// Cenário 1: volume equivalente ao relatado na story #175 (orq: 2 ondas, liven-painel: 1, plataforma-iac: 1; 6 US/onda).
	t.Run("volume_equivalente", func(t *testing.T) {
		st, err := central.Open(context.Background(), pgteste.Novo(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		cen := semearCenarioProjetosCentral(t, st, agora, 6, 0, 0, false)

		for _, slug := range []string{"orq", "liven-painel", "plataforma-iac"} {
			rota := "/projeto/" + slug
			antes := medirCenario(t, st, agora, cen.cookieGerente, "antes_"+slug, modoProjetoAntigo, rota)
			interm := medirCenario(t, st, agora, cen.cookieGerente, "interm_todos_"+slug, modoProjetoCentralGlobal, rota)
			depois := medirCenario(t, st, agora, cen.cookieGerente, "depois_"+slug, modoProjetoNovo, rota)

			for i, m := range depois {
				if m.Consultas > 22 {
					t.Fatalf("depois_%s[%d]: queries=%d (> 22)", slug, i, m.Consultas)
				}
				if m.Total > time.Second {
					t.Fatalf("depois_%s[%d]: total=%v (> 1s)", slug, i, m.Total)
				}
				if m.BytesCorpo != antes[i].BytesCorpo || m.BytesCorpo != interm[i].BytesCorpo {
					t.Fatalf("depois_%s[%d]: bytes=%d difere de antes=%d interm=%d", slug, i, m.BytesCorpo, antes[i].BytesCorpo, interm[i].BytesCorpo)
				}
			}
			if depois[0].Consultas >= antes[0].Consultas {
				t.Fatalf("%s: esperava redução de queries: antes=%d depois=%d", slug, antes[0].Consultas, depois[0].Consultas)
			}
		}
	})

	// Cenário 2: carga com projetos alheios (+8 ondas em 4 projetos alheios) para isolar o custo
	// de projetos fora do filtro comparando SnapshotCentralWeb global vs SnapshotProjetoWeb.
	t.Run("com_projetos_alheios", func(t *testing.T) {
		st, err := central.Open(context.Background(), pgteste.Novo(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		cen := semearCenarioProjetosCentral(t, st, agora, 6, 4, 2, false)

		for _, slug := range []string{"liven-painel", "plataforma-iac"} {
			rota := "/projeto/" + slug
			antes := medirCenario(t, st, agora, cen.cookieGerente, "alheios_antes_"+slug, modoProjetoAntigo, rota)
			interm := medirCenario(t, st, agora, cen.cookieGerente, "alheios_interm_"+slug, modoProjetoCentralGlobal, rota)
			depois := medirCenario(t, st, agora, cen.cookieGerente, "alheios_depois_"+slug, modoProjetoNovo, rota)

			for i, m := range depois {
				if m.Consultas > 22 {
					t.Fatalf("alheios_depois_%s[%d]: queries=%d (> 22)", slug, i, m.Consultas)
				}
				if m.Total > time.Second {
					t.Fatalf("alheios_depois_%s[%d]: total=%v (> 1s)", slug, i, m.Total)
				}
				if m.BytesCorpo != antes[i].BytesCorpo || m.BytesCorpo != interm[i].BytesCorpo {
					t.Fatalf("alheios_depois_%s[%d]: bytes=%d difere de antes=%d interm=%d", slug, i, m.BytesCorpo, antes[i].BytesCorpo, interm[i].BytesCorpo)
				}
			}
		}
	})
}

func BenchmarkCentralWebProjeto(b *testing.B) {
	st, err := central.Open(context.Background(), pgteste.Novo(b))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cen := semearCenarioProjetosCentral(b, st, agora, 6, 4, 2, false)

	for _, slug := range []string{"orq", "liven-painel", "plataforma-iac"} {
		for _, tc := range []struct {
			nome string
			modo modoLeituraProjeto
		}{
			{nome: "Antes_SnapshotWeb", modo: modoProjetoAntigo},
			{nome: "Interm_SnapshotCentralWeb", modo: modoProjetoCentralGlobal},
			{nome: "Depois_SnapshotProjetoWeb", modo: modoProjetoNovo},
		} {
			b.Run(slug+"/"+tc.nome, func(b *testing.B) {
				h, _ := novoServidorProjetoControle(b, st, agora, tc.modo)
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					req := httptest.NewRequest(http.MethodGet, "/projeto/"+slug, nil)
					req.Host = "pend.exemplo"
					req.Header.Set("Cookie", cen.cookieGerente)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, req)
					if w.Code != http.StatusOK {
						b.Fatalf("GET /projeto/%s = %d", slug, w.Code)
					}
				}
			})
		}
	}
}
