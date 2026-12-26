package web

import (
	"context"
	"encoding/base64"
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

func strPtr(s string) *string { return &s }

// fonteControleCentral redireciona SnapshotCentralWeb para SnapshotWeb(false) para comparar o
// caminho antigo com o caminho novo no mesmo banco e no mesmo ambiente.
type fonteControleCentral struct {
	Fonte
	chamadasCentralWeb atomic.Int64
	chamadasProjetoWeb atomic.Int64
	chamadasWeb        atomic.Int64
	usarAntigo         bool
}

func (f *fonteControleCentral) SnapshotCentralWeb(ctx context.Context) (central.SnapshotWeb, error) {
	f.chamadasCentralWeb.Add(1)
	if f.usarAntigo {
		return f.Fonte.SnapshotWeb(ctx, false)
	}
	return f.Fonte.SnapshotCentralWeb(ctx)
}

func (f *fonteControleCentral) SnapshotProjetoWeb(ctx context.Context, slug string) (central.SnapshotProjetoWeb, error) {
	f.chamadasProjetoWeb.Add(1)
	return f.Fonte.SnapshotProjetoWeb(ctx, slug)
}

func (f *fonteControleCentral) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error) {
	f.chamadasWeb.Add(1)
	return f.Fonte.SnapshotWeb(ctx, incluirEncerradas)
}

func sessaoGerenteStore(t testing.TB, ctx context.Context, st *central.Store, id string) string {
	t.Helper()
	if _, err := st.EntrarUsuario(ctx, id, id); err != nil {
		t.Fatal(err)
	}
	idToken := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"resource_access":{"orq":{"roles":["orq-gerente"]}}}`)) + ".y"
	seg, err := st.CriarSessao(ctx, id, idToken, 240*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return "__Host-orq_sessao=" + seg
}

func semearCenarioCentralCompleto(t testing.TB, st *central.Store, agora time.Time, nCoords, nOndas, usPorOnda int) (cookieAna, cookieBruno, cookieGerente string) {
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

	cookieAna = sessaoDe(t, ctx, st, "ana")
	cookieBruno = sessaoDe(t, ctx, st, "bruno")
	cookieGerente = sessaoGerenteStore(t, ctx, st, "ger")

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

	coords := make([]central.Coordenador, 0, nCoords)
	ctxs := make([]context.Context, 0, nCoords)
	for i := 0; i < nCoords; i++ {
		pane := fmt.Sprintf("wA:p%d", i+1)
		nome := fmt.Sprintf("coord-%02d", i+1)
		var cctx context.Context
		switch i % 3 {
		case 0:
			cctx = ctxAnaOn
			panesAnaOn[pane] = central.PaneHerdr{Status: "idle", Rotulo: fmt.Sprintf("pane-ana-on-%02d", i+1), WorkspaceID: "wA"}
		case 1:
			cctx = ctxAnaOff
			panesAnaOff[pane] = central.PaneHerdr{Status: "idle", Rotulo: fmt.Sprintf("pane-ana-off-%02d", i+1), WorkspaceID: "wA"}
		default:
			cctx = ctxBrunoOn
			panesBrunoOn[pane] = central.PaneHerdr{Status: "working", Rotulo: fmt.Sprintf("pane-bruno-%02d", i+1), WorkspaceID: "wA"}
		}
		co, err := st.RegistrarCoord(cctx, central.Registro{Nome: nome, Pane: pane, Workspace: "wA", Projeto: "orq"})
		if err != nil {
			t.Fatal(err)
		}
		coords = append(coords, co)
		ctxs = append(ctxs, cctx)
	}

	refSeq := 1
	for i := 0; i < nOndas; i++ {
		idx := i % len(coords)
		co := coords[idx]
		cctx := ctxs[idx]
		proj := "orq"
		if i%2 == 1 {
			proj = "sgo"
		}
		usRefs := make([]refs.US, 0, usPorOnda)
		for j := 0; j < usPorOnda; j++ {
			usRefs = append(usRefs, refs.US{Projeto: proj, Ref: refSeq})
			refSeq++
		}
		o, err := st.CriarOnda(cctx, co, central.NovaOnda{
			Titulo: fmt.Sprintf("Onda %d de teste", i+1),
			Nome:   fmt.Sprintf("onda-%d", i+1),
			Ate:    "mr-pronta",
			Ordem:  "livre",
			US:     usRefs,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.EnviarMensagem(central.ComUsuario(ctx, gerente), o.ID, fmt.Sprintf("Mensagem na onda %d", i+1), ""); err != nil {
			t.Fatal(err)
		}
		for j, u := range usRefs {
			paneUS := fmt.Sprintf("wA:p%d", 100+u.Ref)
			switch idx % 3 {
			case 0:
				panesAnaOn[paneUS] = central.PaneHerdr{Status: "working", Rotulo: fmt.Sprintf("TG-%d", u.Ref), WorkspaceID: "wA"}
			case 1:
				panesAnaOff[paneUS] = central.PaneHerdr{Status: "idle", Rotulo: fmt.Sprintf("TG-%d", u.Ref), WorkspaceID: "wA"}
			default:
				panesBrunoOn[paneUS] = central.PaneHerdr{Status: "done", Rotulo: fmt.Sprintf("TG-%d", u.Ref), WorkspaceID: "wA"}
			}
			if j == 0 {
				if _, _, err := st.AtualizarStatus(cctx, &co, u, central.MudancaStatus{
					Status: "exec", Pane: strPtr(paneUS), Papel: strPtr("implementacao"), Modelo: strPtr("gemini-4-neon-medium"), Esforco: strPtr("medium"),
				}); err != nil {
					t.Fatal(err)
				}
			}
			bTaiga, _ := json.Marshal(central.ValorTaiga{
				Titulo: fmt.Sprintf("Story %s", u.Chave()), Status: "In progress", URL: fmt.Sprintf("https://taiga.local/%d", u.Ref),
				Epicos: []central.EpicoTaiga{{Ref: 10 + i, Titulo: fmt.Sprintf("Épico %d", 10+i)}},
			})
			if err := st.GravarCache(cctx, central.FonteTaiga, u.Chave(), bTaiga, nil); err != nil {
				t.Fatal(err)
			}
			mrURL := fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", proj, u.Ref)
			if _, _, err := st.AdicionarMR(cctx, &co, u, mrURL); err != nil {
				t.Fatal(err)
			}
			estadoMR := "pronta"
			pipeMR := "sucesso"
			if j == 0 && i == 0 {
				estadoMR = "aberta"
				pipeMR = "falhou"
			}
			if err := st.GravarMR(cctx, mrURL, central.ValorMR{
				Estado: estadoMR, Pipeline: pipeMR, Aprovacao: "aprovada", SituacaoEm: agora.Format(time.RFC3339),
			}, nil); err != nil {
				t.Fatal(err)
			}
			if j%2 == 0 {
				if _, err := st.RegistrarSpec(cctx, &co, u, fmt.Sprintf("docs/specs/e/tg-%d", u.Ref), mrURL, false); err != nil {
					t.Fatal(err)
				}
			}
			if j == 0 {
				if _, err := st.AbrirPendencia(cctx, &co, u, "duvida", fmt.Sprintf("Dúvida da %s", u.Chave()), paneUS); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	// Onda encerrada de controle (não deve aparecer em /).
	oEnc, err := st.CriarOnda(ctxAnaOn, coords[0], central.NovaOnda{
		Titulo: "Onda Encerrada Controle",
		US:     []refs.US{{Projeto: "orq", Ref: 999}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAnaOn, coords[0].Nome, oEnc.ID); err != nil {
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

	return cookieAna, cookieBruno, cookieGerente
}

func novoServidorControle(t testing.TB, st *central.Store, agora time.Time, usarAntigo bool) (http.Handler, *fonteControleCentral) {
	t.Helper()
	fc := &fonteControleCentral{Fonte: st, usarAntigo: usarAntigo}
	s := &Servidor{St: st, Leitura: fc, Agora: func() time.Time { return agora }}
	autenticar(t, s)
	return s.Handler(), fc
}

func TestCentralTodosEVivoEquivalenciaHTML(t *testing.T) {
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cookieAna, cookieBruno, cookieGerente := semearCenarioCentralCompleto(t, st, agora, 6, 4, 4)

	hNovo, fcNovo := novoServidorControle(t, st, agora, false)
	hAntigo, _ := novoServidorControle(t, st, agora, true)

	fazerGET := func(h http.Handler, cookie, alvo string, headers map[string]string) (int, string, string) {
		req := httptest.NewRequest(http.MethodGet, alvo, nil)
		req.Host = "pend.exemplo"
		req.Header.Set("Cookie", cookie)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String(), w.Header().Get("Location")
	}

	// 1. Comparação byte-a-byte em /, /?usuario=..., /?usuario=invalido para Gerente, Ana e Bruno.
	rotas := []struct {
		nome   string
		cookie string
		url    string
	}{
		{"gerente_todos", cookieGerente, "/"},
		{"gerente_filtro_ana", cookieGerente, "/?usuario=ana"},
		{"gerente_filtro_invalido", cookieGerente, "/?usuario=ninguem"},
		{"dev_ana_todos", cookieAna, "/"},
		{"dev_bruno_todos", cookieBruno, "/"},
	}
	for _, r := range rotas {
		t.Run(r.nome, func(t *testing.T) {
			cAnt, bAnt, locAnt := fazerGET(hAntigo, r.cookie, r.url, nil)
			cNov, bNov, locNov := fazerGET(hNovo, r.cookie, r.url, nil)
			if cAnt != cNov || locAnt != locNov || bAnt != bNov {
				t.Fatalf("divergência em %s: status %d vs %d, loc %q vs %q, len %d vs %d", r.nome, cAnt, cNov, locAnt, locNov, len(bAnt), len(bNov))
			}
			if cNov == http.StatusOK {
				// Conteúdo utilizável já entregue no HTML inicial, sem indicadores artificiais de espera.
				if !strings.Contains(bNov, `class="ondas"`) {
					t.Fatalf("HTML inicial de %s sem lista de ondas utilizável", r.nome)
				}
			}
		})
	}

	// 2. Comparação byte-a-byte de /vivo para a aba Todos.
	_, htmlGer, _ := fazerGET(hNovo, cookieGerente, "/", nil)
	vStart := strings.Index(htmlGer, `hx-vals="`)
	if vStart < 0 {
		t.Fatal("hx-vals não encontrado em /")
	}
	rawVals := htmlGer[vStart+len(`hx-vals="`):]
	rawVals = rawVals[:strings.IndexByte(rawVals, '"')]
	rawVals = strings.ReplaceAll(rawVals, "&#34;", `"`)
	rawVals = strings.ReplaceAll(rawVals, "&quot;", `"`)
	var vals map[string]string
	if err := json.Unmarshal([]byte(rawVals), &vals); err != nil {
		t.Fatalf("hx-vals inválido (%s): %v", rawVals, err)
	}
	q := url.Values{"v": {vals["v"]}, "o": {vals["o"]}, "u": {vals["u"]}, "a": {vals["a"]}}
	cAnt, bAnt, _ := fazerGET(hAntigo, cookieGerente, "/vivo?"+q.Encode(), map[string]string{"HX-Current-URL": "https://pend.exemplo/"})
	cNov, bNov, _ := fazerGET(hNovo, cookieGerente, "/vivo?"+q.Encode(), map[string]string{"HX-Current-URL": "https://pend.exemplo/"})
	if cAnt != http.StatusOK || cNov != http.StatusOK || bAnt != bNov {
		t.Fatalf("divergência em /vivo (Todos): status %d vs %d, len %d vs %d", cAnt, cNov, len(bAnt), len(bNov))
	}

	// 3. Limites de escopo do contrato: /projeto/{slug} usa SnapshotProjetoWeb (#175), e /vivo de
	// pendências (#176) não deve usar SnapshotCentralWeb nem SnapshotProjetoWeb.
	antesWeb := fcNovo.chamadasWeb.Load()
	antesCentral := fcNovo.chamadasCentralWeb.Load()
	antesProjeto := fcNovo.chamadasProjetoWeb.Load()
	codeProj, _, _ := fazerGET(hNovo, cookieGerente, "/projeto/orq", nil)
	if codeProj != http.StatusOK {
		t.Fatalf("GET /projeto/orq = %d", codeProj)
	}
	if fcNovo.chamadasProjetoWeb.Load() != antesProjeto+1 || fcNovo.chamadasCentralWeb.Load() != antesCentral || fcNovo.chamadasWeb.Load() != antesWeb {
		t.Fatalf("/projeto/orq deve usar SnapshotProjetoWeb (projeto=%d->%d, central=%d->%d, web=%d->%d)",
			antesProjeto, fcNovo.chamadasProjetoWeb.Load(), antesCentral, fcNovo.chamadasCentralWeb.Load(), antesWeb, fcNovo.chamadasWeb.Load())
	}

	antesCentral = fcNovo.chamadasCentralWeb.Load()
	antesProjeto = fcNovo.chamadasProjetoWeb.Load()
	codeVivoPend, _, _ := fazerGET(hNovo, cookieGerente, "/vivo?v=abc", map[string]string{"HX-Current-URL": "https://pend.exemplo/pendencias"})
	if codeVivoPend != http.StatusOK {
		t.Fatalf("GET /vivo (pendencias) = %d", codeVivoPend)
	}
	if fcNovo.chamadasCentralWeb.Load() != antesCentral || fcNovo.chamadasProjetoWeb.Load() != antesProjeto {
		t.Fatalf("/vivo (pendencias) não deve usar SnapshotCentralWeb nem SnapshotProjetoWeb (central=%d->%d, projeto=%d->%d)",
			antesCentral, fcNovo.chamadasCentralWeb.Load(), antesProjeto, fcNovo.chamadasProjetoWeb.Load())
	}
}

type medicaoAbertura struct {
	Consultas int
	// DBExec soma apenas o tempo das chamadas observadas no querier (antes de Next/Scan).
	DBExec time.Duration
	// RestanteHandler é o tempo total do handler menos DBExec: inclui Next/Scan, controle de
	// transação, montagem da vista, execução do template e escrita HTTP.
	RestanteHandler time.Duration
	TTFB            time.Duration
	Transfer        time.Duration
	Total           time.Duration
	BytesCorpo      int
}

// TestCentralTodosMedicaoAntesDepois mede em laboratório isolado (Postgres + HTTP loopback) a
// 1ª abertura (fria) e 5 repetições de GET / e GET /vivo antes (SnapshotWeb) e depois
// (SnapshotCentralWeb), com volume equivalente (4 ondas abertas, 8 coordenadores, 24 US).
func TestCentralTodosMedicaoAntesDepois(t *testing.T) {
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	_, _, cookieGerente := semearCenarioCentralCompleto(t, st, agora, 8, 4, 6)

	medirCenario := func(nome string, usarAntigo bool, rota string, headers map[string]string) []medicaoAbertura {
		h, _ := novoServidorControle(t, st, agora, usarAntigo)

		var curQueries atomic.Int64
		var curDBNs atomic.Int64
		var curRestanteNs atomic.Int64

		// Envolve o servidor com observador SQL no contexto.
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
			req.Header.Set("Cookie", cookieGerente)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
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
			ttfb := primeiroByte.Sub(inicio)
			transfer := fim.Sub(primeiroByte)
			m := medicaoAbertura{
				Consultas:       int(curQueries.Load()),
				DBExec:          time.Duration(curDBNs.Load()),
				RestanteHandler: time.Duration(curRestanteNs.Load()),
				TTFB:            ttfb,
				Transfer:        transfer,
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

	antesTodos := medirCenario("antes_todos", true, "/", nil)
	depoisTodos := medirCenario("depois_todos", false, "/", nil)

	// Coleta query de /vivo para medir /vivo também.
	hTmp, _ := novoServidorControle(t, st, agora, false)
	wTmp := httptest.NewRecorder()
	rTmp := httptest.NewRequest(http.MethodGet, "/", nil)
	rTmp.Host = "pend.exemplo"
	rTmp.Header.Set("Cookie", cookieGerente)
	hTmp.ServeHTTP(wTmp, rTmp)
	html := wTmp.Body.String()
	vIdx := strings.Index(html, `hx-vals="`)
	rawVals := html[vIdx+len(`hx-vals="`):]
	rawVals = rawVals[:strings.IndexByte(rawVals, '"')]
	rawVals = strings.ReplaceAll(strings.ReplaceAll(rawVals, "&#34;", `"`), "&quot;", `"`)
	var vals map[string]string
	_ = json.Unmarshal([]byte(rawVals), &vals)
	vivoURL := "/vivo?" + url.Values{"v": {vals["v"]}, "o": {vals["o"]}, "u": {vals["u"]}, "a": {vals["a"]}}.Encode()
	hdrVivo := map[string]string{"HX-Current-URL": "https://pend.exemplo/"}

	antesVivo := medirCenario("antes_vivo", true, vivoURL, hdrVivo)
	depoisVivo := medirCenario("depois_vivo", false, vivoURL, hdrVivo)

	// Nota: autenticação de sessão executa consultas extras fora do Snapshot (2-3 queries de sessão).
	for i, m := range depoisTodos {
		if m.Consultas > 20 {
			t.Fatalf("depois_todos[%d]: queries=%d (> 20)", i, m.Consultas)
		}
		if m.Total > time.Second {
			t.Fatalf("depois_todos[%d]: total=%v (> 1s)", i, m.Total)
		}
		if m.BytesCorpo != antesTodos[i].BytesCorpo {
			t.Fatalf("depois_todos[%d]: bytes=%d difere de antes=%d", i, m.BytesCorpo, antesTodos[i].BytesCorpo)
		}
	}
	for i, m := range depoisVivo {
		if m.Consultas > 20 {
			t.Fatalf("depois_vivo[%d]: queries=%d (> 20)", i, m.Consultas)
		}
		if m.Total > time.Second {
			t.Fatalf("depois_vivo[%d]: total=%v (> 1s)", i, m.Total)
		}
		if m.BytesCorpo != antesVivo[i].BytesCorpo {
			t.Fatalf("depois_vivo[%d]: bytes=%d difere de antes=%d", i, m.BytesCorpo, antesVivo[i].BytesCorpo)
		}
	}
	if depoisTodos[0].Consultas >= antesTodos[0].Consultas {
		t.Fatalf("esperava redução de consultas: antes=%d depois=%d", antesTodos[0].Consultas, depoisTodos[0].Consultas)
	}
}

func BenchmarkCentralWebTodos(b *testing.B) {
	st, err := central.Open(context.Background(), pgteste.Novo(b))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	_, _, cookieGerente := semearCenarioCentralCompleto(b, st, agora, 8, 4, 6)

	for _, tc := range []struct {
		nome       string
		usarAntigo bool
	}{
		{nome: "Antes_SnapshotWeb", usarAntigo: true},
		{nome: "Depois_SnapshotCentralWeb", usarAntigo: false},
	} {
		b.Run(tc.nome, func(b *testing.B) {
			h, _ := novoServidorControle(b, st, agora, tc.usarAntigo)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Host = "pend.exemplo"
				req.Header.Set("Cookie", cookieGerente)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					b.Fatalf("GET / = %d", w.Code)
				}
			}
		})
	}
}
