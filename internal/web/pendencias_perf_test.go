package web

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type massaPendencias struct {
	st          *central.Store
	srv         *Servidor
	h           http.Handler
	cookieAna   string
	cookieCarla string
	ctxAna      context.Context
	ctxCarla    context.Context
	uEncerrada  refs.US
}

func ptrStr(s string) *string { return &s }

// semearMassaPendencias cria um ambiente isolado com volume realista (20 ondas abertas, 120 US,
// MRs, mensagens, cache de Taiga/Herdr e máquinas) para medir /pendencias antes e depois.
func semearMassaPendencias(tb testing.TB, comPendencias bool) *massaPendencias {
	tb.Helper()
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(tb))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	srv := &Servidor{St: st, Porta: 8080, Agora: func() time.Time { return agora }}
	cookieAna := autenticar(tb, srv)

	// Usuários: ana (dev), bruno (dev), carla (gerente).
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		tb.Fatal(err)
	}
	bruno, err := st.GarantirUsuario(ctx, "bruno", "Bruno Lima")
	if err != nil {
		tb.Fatal(err)
	}
	carla, err := st.EntrarUsuario(ctx, "carla", "Carla Gerente")
	if err != nil {
		tb.Fatal(err)
	}
	carla.Gerente = true
	idTokenGerente := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"resource_access":{"orq":{"roles":["orq-gerente"]}}}`)) + ".y"
	segCarla, err := st.CriarSessao(ctx, "carla", idTokenGerente, 240*time.Hour)
	if err != nil {
		tb.Fatal(err)
	}
	cookieCarla := "__Host-orq_sessao=" + segCarla

	ctxAna := central.ComUsuario(ctx, ana)
	ctxBruno := central.ComUsuario(ctx, bruno)
	ctxCarla := central.ComUsuario(ctx, carla)

	ctxAnaMaq := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "ana-desk", Hostname: "desk-ana"})
	ctxBrunoMaq := central.ComMaquina(ctxBruno, central.MaquinaLocal{Chave: "bruno-desk", Hostname: "desk-bruno"})
	if _, err := st.PulsarMaquina(ctxAnaMaq); err != nil {
		tb.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxBrunoMaq); err != nil {
		tb.Fatal(err)
	}

	// 20 ondas abertas (10 da Ana, 10 do Bruno), 6 US cada = 120 US abertas, com MRs, cache e mensagens.
	projetos := []string{"proj-1", "proj-2", "proj-3", "proj-4", "proj-5"}
	for i := 1; i <= 20; i++ {
		donoCtx := ctxAnaMaq
		if i > 10 {
			donoCtx = ctxBrunoMaq
		}
		proj := projetos[(i-1)%len(projetos)]
		coordNome := fmt.Sprintf("coord-%02d", i)
		co, err := st.RegistrarCoord(donoCtx, central.Registro{Nome: coordNome, Projeto: proj})
		if err != nil {
			tb.Fatal(err)
		}
		uss := make([]refs.US, 0, 6)
		for j := 1; j <= 6; j++ {
			uss = append(uss, refs.US{Projeto: proj, Ref: i*100 + j})
		}
		o, err := st.CriarOnda(donoCtx, co, central.NovaOnda{
			Titulo: fmt.Sprintf("Onda aberta %02d", i),
			Ate:    "mr-pronta",
			Ordem:  "livre",
			US:     uss,
		})
		if err != nil {
			tb.Fatal(err)
		}
		if _, err := st.EnviarMensagem(donoCtx, o.ID, "ana", fmt.Sprintf("Mensagem de contexto da onda %d", i)); err != nil {
			tb.Fatal(err)
		}
		for j, u := range uss {
			if j%2 == 0 {
				if _, _, err := st.AdicionarMR(donoCtx, &co, u, fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", u.Projeto, u.Ref)); err != nil {
					tb.Fatal(err)
				}
			}
			if err := st.GravarCache(donoCtx, central.FonteTaiga, u.Chave(), central.ValorTaiga{
				Titulo: fmt.Sprintf("US %d do %s", u.Ref, u.Projeto),
				Status: "In Progress",
			}, nil); err != nil {
				tb.Fatal(err)
			}
		}
	}

	// Cache de Herdr nas máquinas.
	if err := st.GravarCache(ctxAnaMaq, central.FonteHerdr, "", central.SessaoHerdr{Panes: map[string]central.PaneHerdr{}}, nil); err != nil {
		tb.Fatal(err)
	}
	if err := st.GravarCache(ctxBrunoMaq, central.FonteHerdr, "", central.SessaoHerdr{Panes: map[string]central.PaneHerdr{}}, nil); err != nil {
		tb.Fatal(err)
	}

	var uEnc refs.US
	if comPendencias {
		// 9 pendências simples + 3 lotes em ondas abertas (8 esperando, 4 respondidas).
		for i := 1; i <= 9; i++ {
			ondaNum := i
			donoCtx := ctxAnaMaq
			if i > 5 {
				ondaNum = i + 5 // ondas 11..14 pertencem ao Bruno
				donoCtx = ctxBrunoMaq
			}
			proj := projetos[(ondaNum-1)%len(projetos)]
			u := refs.US{Projeto: proj, Ref: ondaNum*100 + 1}
			p, err := st.AbrirPendencia(donoCtx, nil, u, "duvida", fmt.Sprintf("Pendencia aberta %d", i), "")
			if err != nil {
				tb.Fatal(err)
			}
			if i <= 4 {
				if _, err := st.ResponderPendencia(donoCtx, nil, refs.Pend{US: u, Numero: p.Numero}, central.Resposta{Por: "ana", Texto: "respondida"}); err != nil {
					tb.Fatal(err)
				}
			}
		}
		for i := 1; i <= 3; i++ {
			u := refs.US{Projeto: projetos[(i-1)%len(projetos)], Ref: i*100 + 2}
			if _, err := st.RegistrarPendencia(ctxAnaMaq, central.NovaPendencia{
				US:      u,
				Tipo:    "decisao",
				Titulo:  fmt.Sprintf("Lote consolidado %d", i),
				Autor:   "coord",
				Detalhe: "## Lote",
				Slug:    fmt.Sprintf("lote-%d", i),
				Hash:    fmt.Sprintf("hash-lote-%d", i),
				Lote:    &central.LotePendencia{PRURL: fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 500+i), Ciclo: 1, Rodada: 1},
				Itens: []central.NovoItemPendencia{
					{Codigo: "I1", Titulo: "Item 1", ClasseCausa: ptrStr("arquitetura"), Efeito: "e1", Recomendacao: "r1", Opcoes: []central.Opcao{{ID: 1, Titulo: "Sim", Recomendada: true}, {ID: 2, Titulo: "Nao"}}},
					{Codigo: "I2", Titulo: "Item 2", ClasseCausa: ptrStr("teste"), Efeito: "e2", Recomendacao: "r2", Opcoes: []central.Opcao{{ID: 1, Titulo: "Ok", Recomendada: true}, {ID: 2, Titulo: "Adiar"}}},
				},
			}); err != nil {
				tb.Fatal(err)
			}
		}

		// 5 ondas encerradas (4 US cada = 20 US), cada uma com 2 pendências abertas = 10 pendências em ondas encerradas.
		for i := 1; i <= 5; i++ {
			donoCtx := ctxAnaMaq
			if i > 3 {
				donoCtx = ctxBrunoMaq
			}
			coordNome := fmt.Sprintf("coord-enc-%02d", i)
			proj := fmt.Sprintf("enc-%d", i)
			co, err := st.RegistrarCoord(donoCtx, central.Registro{Nome: coordNome, Projeto: proj})
			if err != nil {
				tb.Fatal(err)
			}
			uss := []refs.US{
				{Projeto: proj, Ref: 800 + i*10 + 1},
				{Projeto: proj, Ref: 800 + i*10 + 2},
				{Projeto: proj, Ref: 800 + i*10 + 3},
				{Projeto: proj, Ref: 800 + i*10 + 4},
			}
			o, err := st.CriarOnda(donoCtx, co, central.NovaOnda{
				Titulo: fmt.Sprintf("Onda encerrada %02d", i),
				Ate:    "mr-pronta",
				Ordem:  "livre",
				US:     uss,
			})
			if err != nil {
				tb.Fatal(err)
			}
			p1, err := st.AbrirPendencia(donoCtx, nil, uss[0], "duvida", fmt.Sprintf("Pergunta encerrada %d-1", i), "")
			if err != nil {
				tb.Fatal(err)
			}
			p2, err := st.AbrirPendencia(donoCtx, nil, uss[1], "autorizacao", fmt.Sprintf("Autorizacao encerrada %d-2", i), "")
			if err != nil {
				tb.Fatal(err)
			}
			if i <= 2 {
				if _, err := st.ResponderPendencia(donoCtx, nil, refs.Pend{US: uss[1], Numero: p2.Numero}, central.Resposta{Por: "ana", Texto: "ok"}); err != nil {
					tb.Fatal(err)
				}
			}
			_ = p1
			if _, err := st.EncerrarOnda(donoCtx, coordNome, o.ID); err != nil {
				tb.Fatal(err)
			}
			if i == 1 {
				uEnc = uss[0]
			}
		}
	}

	return &massaPendencias{
		st:          st,
		srv:         srv,
		h:           srv.Handler(),
		cookieAna:   cookieAna,
		cookieCarla: cookieCarla,
		ctxAna:      ctxAna,
		ctxCarla:    ctxCarla,
		uEncerrada:  uEnc,
	}
}

// executarPendenciasAntes reproduz exatamente o caminho anterior à #176 (Snapshot(false) + completarOndas + template)
// para comparação justa no mesmo ambiente e massa.
func executarPendenciasAntes(m *massaPendencias, ctx context.Context, gerente bool, eu string, q url.Values, fragmento bool) (queries int, durBanco, durRender time.Duration, bytes int, err error) {
	m.st.ObservadorSQL = func(string) { queries++ }
	defer func() { m.st.ObservadorSQL = nil }()

	t0 := time.Now()
	snap, err := m.st.Snapshot(ctx, false)
	if err != nil {
		return queries, 0, 0, 0, err
	}
	ondas := infosOndasDe(snap)
	m.srv.completarOndas(ctx, ondas, snap.PendenciasAbertas...)
	durBanco = time.Since(t0)

	t1 := time.Now()
	v := vistaPendenciasComOndas(snap, m.srv.agora(), filtroDe(q, eu), gerente, ondas)
	w := httptest.NewRecorder()
	if fragmento {
		m.srv.pagina(w, http.StatusOK, "pend-conteudo", v)
	} else {
		m.srv.pagina(w, http.StatusOK, "pendencias", pendenciasPagina{
			base:       base{Titulo: "Pendências", Usuario: eu, Cheia: true, Maquinas: topoMaquinas(snap.Maquinas, gerente)},
			Pendencias: v,
			Abas:       v.Abas,
		})
	}
	durRender = time.Since(t1)
	return queries, durBanco, durRender, w.Body.Len(), nil
}

// executarVivoAntes reproduz o caminho anterior à #176 de /vivo na aba Pendências (SnapshotWeb(false) + vivo-pend).
func executarVivoAntes(m *massaPendencias, ctx context.Context, gerente bool, eu string, q url.Values) (queries int, durBanco, durRender time.Duration, bytes int, err error) {
	m.st.ObservadorSQL = func(string) { queries++ }
	defer func() { m.st.ObservadorSQL = nil }()

	t0 := time.Now()
	sw, err := m.st.SnapshotWeb(ctx, false)
	if err != nil {
		return queries, 0, 0, 0, err
	}
	durBanco = time.Since(t0)

	t1 := time.Now()
	w := httptest.NewRecorder()
	v := vistaPendencias(sw.Snapshot, m.srv.agora(), filtroDe(nil, eu), gerente)
	abas := conjunto(q.Get("a"))
	var as []Aba
	for _, a := range v.Abas {
		if abas[a.ID] {
			a.Oob = true
			as = append(as, a)
		}
	}
	v.Abas, v.FontesOob = as, true
	v.TopoOob = topoMaquinas(sw.Maquinas, gerente)
	v.TopoOob.Oob = true
	v.Igual = q.Get("v") == v.Hash && q.Get("comp") == v.Composicao()
	_ = m.srv.modelos.ExecuteTemplate(w, "vivo-pend", struct {
		Pendencias
		Grupos bool
	}{v, q.Get("g") != ""})
	durRender = time.Since(t1)
	return queries, durBanco, durRender, w.Body.Len(), nil
}

func medirHTTP(m *massaPendencias, novoReq func() *http.Request) (status, queries, bytes int, dur time.Duration, corpo string, cab http.Header) {
	m.st.ObservadorSQL = func(string) { queries++ }
	defer func() { m.st.ObservadorSQL = nil }()
	t0 := time.Now()
	w := httptest.NewRecorder()
	m.h.ServeHTTP(w, novoReq())
	dur = time.Since(t0)
	return w.Code, queries, w.Body.Len(), dur, w.Body.String(), w.Header()
}

func formatarTemposMS(ts []time.Duration) string {
	partes := make([]string, len(ts))
	for i, d := range ts {
		partes[i] = fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000.0)
	}
	return strings.Join(partes, ", ")
}

func TestPendenciasDesempenhoRegressao(t *testing.T) {
	const aberturas = 6 // 1ª abertura + 5 repetições

	t.Run("lista_vazia_gerente", func(t *testing.T) {
		m := semearMassaPendencias(t, false)
		var temposAntes, temposDepois []time.Duration
		var qAntes, qDepois, bytesAntes, bytesDepois int

		for i := 0; i < aberturas; i++ {
			q, db, rd, b, err := executarPendenciasAntes(m, m.ctxCarla, true, "carla", nil, false)
			if err != nil {
				t.Fatal(err)
			}
			qAntes, bytesAntes = q, b
			temposAntes = append(temposAntes, db+rd)
		}
		for i := 0; i < aberturas; i++ {
			code, q, b, d, body, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				return r
			})
			if code != http.StatusOK {
				t.Fatalf("status = %d", code)
			}
			if !strings.Contains(body, `id="grupo-n-esp">0<`) || strings.Contains(body, `id="grupo-n-resp"`) {
				t.Fatalf("esperava 0 pendências e sem grupo respondidas na lista vazia")
			}
			if d > time.Second {
				t.Errorf("abertura %d excedeu 1s: %v", i+1, d)
			}
			qDepois, bytesDepois = q, b
			temposDepois = append(temposDepois, d)
		}
		// Sessão web (~2 queries) + PendenciasWeb (~10-12 queries) <= 16.
		if qDepois > 16 {
			t.Errorf("lista vazia executou %d consultas SQL, esperado <= 16", qDepois)
		}
		if qAntes <= qDepois*10 {
			t.Errorf("esperava redução >10x em consultas: antes=%d depois=%d", qAntes, qDepois)
		}
		t.Logf("[lista_vazia_gerente] massa=20_ondas_abertas/120_US/0_pend | ANTES: queries=%d bytes=%d 1a=%s rep=[%s] | DEPOIS: queries=%d bytes=%d 1a=%s rep=[%s]",
			qAntes, bytesAntes, formatarTemposMS(temposAntes[:1]), formatarTemposMS(temposAntes[1:]),
			qDepois, bytesDepois, formatarTemposMS(temposDepois[:1]), formatarTemposMS(temposDepois[1:]))
	})

	t.Run("lista_preenchida_filtros_htmx_voltar_vivo", func(t *testing.T) {
		m := semearMassaPendencias(t, true)

		// 1. Página inteira preenchida (Gerente: 20 ondas abertas + 5 encerradas + 22 pendências incluindo 3 lotes).
		var temposAntes, temposDepois []time.Duration
		var qAntes, qDepois, bytesAntes, bytesDepois int
		var htmlPagina string
		for i := 0; i < aberturas; i++ {
			q, db, rd, b, err := executarPendenciasAntes(m, m.ctxCarla, true, "carla", nil, false)
			if err != nil {
				t.Fatal(err)
			}
			qAntes, bytesAntes = q, b
			temposAntes = append(temposAntes, db+rd)
		}
		for i := 0; i < aberturas; i++ {
			code, q, b, d, body, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				return r
			})
			if code != http.StatusOK {
				t.Fatalf("status = %d", code)
			}
			if !strings.Contains(body, `id="grupo-n-esp">16<`) || strings.Contains(body, `id="grupo-n-resp"`) {
				t.Fatalf("contagens inesperadas na lista preenchida (gerente)")
			}
			if d > time.Second {
				t.Errorf("abertura %d excedeu 1s: %v", i+1, d)
			}
			qDepois, bytesDepois, htmlPagina = q, b, body
			temposDepois = append(temposDepois, d)
		}
		if qDepois > 18 {
			t.Errorf("lista preenchida executou %d consultas SQL, esperado <= 18", qDepois)
		}
		if qAntes <= qDepois*10 {
			t.Errorf("esperava redução >10x em consultas: antes=%d depois=%d", qAntes, qDepois)
		}
		t.Logf("[lista_preenchida_gerente] massa=20_abertas/120_US+5_encerradas/20_US+22_pend(3_lotes) | ANTES: queries=%d bytes=%d 1a=%s rep=[%s] | DEPOIS: queries=%d bytes=%d 1a=%s rep=[%s]",
			qAntes, bytesAntes, formatarTemposMS(temposAntes[:1]), formatarTemposMS(temposAntes[1:]),
			qDepois, bytesDepois, formatarTemposMS(temposDepois[:1]), formatarTemposMS(temposDepois[1:]))

		// 2. Desenvolvedor (ana): preserva recorte de dono (não vê pendências do Bruno).
		var temposDev []time.Duration
		var qDev, bytesDev int
		for i := 0; i < aberturas; i++ {
			code, q, b, d, body, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieAna)
				return r
			})
			if code != http.StatusOK {
				t.Fatalf("dev status = %d", code)
			}
			if strings.Contains(body, "Bruno Lima") || strings.Contains(body, "selo-dono") {
				t.Fatalf("visibilidade violada: desenvolvedor viu dados de outro usuário")
			}
			if d > time.Second {
				t.Errorf("dev abertura %d excedeu 1s: %v", i+1, d)
			}
			qDev, bytesDev = q, b
			temposDev = append(temposDev, d)
		}
		t.Logf("[lista_preenchida_dev_ana] DEPOIS: queries=%d bytes=%d 1a=%s rep=[%s]",
			qDev, bytesDev, formatarTemposMS(temposDev[:1]), formatarTemposMS(temposDev[1:]))

		// 3. Filtro HTMX (?projeto=proj-1) e botão Voltar (HX-History-Restore-Request: true).
		var temposHTMX []time.Duration
		var qHTMX, bytesHTMX int
		for i := 0; i < aberturas; i++ {
			code, q, b, d, body, cab := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias?projeto=proj-1", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				r.Header.Set("HX-Request", "true")
				r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
				return r
			})
			if code != http.StatusOK || !strings.HasPrefix(body, `<section id="pend-conteudo"`) || cab.Get("HX-Push-Url") != "/pendencias?projeto=proj-1" {
				t.Fatalf("fragmento HTMX inválido: code=%d push=%q", code, cab.Get("HX-Push-Url"))
			}
			if d > time.Second {
				t.Errorf("htmx abertura %d excedeu 1s: %v", i+1, d)
			}
			qHTMX, bytesHTMX = q, b
			temposHTMX = append(temposHTMX, d)
		}
		t.Logf("[filtro_htmx] DEPOIS: queries=%d bytes=%d 1a=%s rep=[%s]",
			qHTMX, bytesHTMX, formatarTemposMS(temposHTMX[:1]), formatarTemposMS(temposHTMX[1:]))

		// Botão Voltar devolve página inteira mesmo com HX-Request: true.
		codeVoltar, qVoltar, _, dVoltar, bodyVoltar, _ := medirHTTP(m, func() *http.Request {
			r := httptest.NewRequest("GET", "/pendencias?projeto=proj-1", nil)
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Cookie", m.cookieCarla)
			r.Header.Set("HX-Request", "true")
			r.Header.Set("HX-History-Restore-Request", "true")
			return r
		})
		if codeVoltar != http.StatusOK || !strings.Contains(bodyVoltar, "<!doctype html>") {
			t.Fatalf("botão voltar não devolveu página inteira: code=%d", codeVoltar)
		}
		t.Logf("[voltar_historico] DEPOIS: queries=%d tempo=%s", qVoltar, formatarTemposMS([]time.Duration{dVoltar}))

		// 4. /vivo na aba Pendências: antes (SnapshotWeb) vs depois (PendenciasWeb).
		mv := valsRe.FindStringSubmatch(htmlPagina)
		mc := compRe.FindStringSubmatch(htmlPagina)
		if mv == nil || mc == nil {
			t.Fatal("página /pendencias sem #vivo ou #comp")
		}
		qVivo, _ := url.ParseQuery(valsParaQuery(mv[1]))
		qVivo.Set("comp", mc[1])

		var temposVivoAntes, temposVivoDepois []time.Duration
		var qVivoAntes, qVivoDepois, bytesVivoAntes, bytesVivoDepois int
		for i := 0; i < aberturas; i++ {
			q, db, rd, b, err := executarVivoAntes(m, m.ctxCarla, true, "carla", qVivo)
			if err != nil {
				t.Fatal(err)
			}
			qVivoAntes, bytesVivoAntes = q, b
			temposVivoAntes = append(temposVivoAntes, db+rd)
		}
		for i := 0; i < aberturas; i++ {
			code, q, b, d, body, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/vivo?"+qVivo.Encode(), nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				r.Header.Set("HX-Request", "true")
				r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
				return r
			})
			if code != http.StatusOK || strings.Contains(body, "A lista mudou") {
				t.Fatalf("/vivo falhou ou acusou mudança indevida: code=%d", code)
			}
			if d > time.Second {
				t.Errorf("/vivo abertura %d excedeu 1s: %v", i+1, d)
			}
			qVivoDepois, bytesVivoDepois = q, b
			temposVivoDepois = append(temposVivoDepois, d)
		}
		if qVivoDepois > 18 {
			t.Errorf("/vivo em /pendencias executou %d consultas SQL, esperado <= 18", qVivoDepois)
		}
		t.Logf("[vivo_pendencias] ANTES: queries=%d bytes=%d 1a=%s rep=[%s] | DEPOIS: queries=%d bytes=%d 1a=%s rep=[%s]",
			qVivoAntes, bytesVivoAntes, formatarTemposMS(temposVivoAntes[:1]), formatarTemposMS(temposVivoAntes[1:]),
			qVivoDepois, bytesVivoDepois, formatarTemposMS(temposVivoDepois[:1]), formatarTemposMS(temposVivoDepois[1:]))

		// 5. /corpo e POST responder de pendência em onda encerrada.
		rotaCorpo := fmt.Sprintf("/p/%s/%d/1/corpo", m.uEncerrada.Projeto, m.uEncerrada.Ref)
		codeC, qC, _, dC, bodyC, _ := medirHTTP(m, func() *http.Request {
			r := httptest.NewRequest("GET", rotaCorpo, nil)
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Cookie", m.cookieCarla)
			r.Header.Set("HX-Request", "true")
			r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
			return r
		})
		if codeC != http.StatusOK || !strings.Contains(bodyC, "Onda encerrada 01") {
			t.Fatalf("/corpo em onda encerrada falhou: code=%d", codeC)
		}
		t.Logf("[corpo_onda_encerrada] DEPOIS: queries=%d tempo=%s", qC, formatarTemposMS([]time.Duration{dC}))

		rotaResp := fmt.Sprintf("/p/%s/%d/1/responder", m.uEncerrada.Projeto, m.uEncerrada.Ref)
		corpoPost := url.Values{"texto": {"Aprovado"}, "comp": {mc[1]}}.Encode()
		codeR, qR, _, dR, bodyR, _ := medirHTTP(m, func() *http.Request {
			r := httptest.NewRequest("POST", rotaResp, strings.NewReader(corpoPost))
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Cookie", m.cookieCarla)
			r.Header.Set("HX-Request", "true")
			r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
			return r
		})
		if codeR != http.StatusOK || !strings.Contains(bodyR, `id="pend-atuais-sec" data-pagina="1" hx-swap-oob="outerHTML"`) || !strings.Contains(bodyR, `id="grupo-n-esp">15<`) || strings.Contains(bodyR, `id="lista-resp"`) {
			t.Fatalf("POST responder em onda encerrada falhou: code=%d body=%s", codeR, bodyR)
		}
		t.Logf("[post_responder_pendencias] DEPOIS: queries=%d tempo=%s", qR, formatarTemposMS([]time.Duration{dR}))
	})
}

func BenchmarkPendenciasWeb(b *testing.B) {
	b.Run("lista_vazia_antes", func(b *testing.B) {
		m := semearMassaPendencias(b, false)
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			q, _, _, n, err := executarPendenciasAntes(m, m.ctxCarla, true, "carla", nil, false)
			if err != nil {
				b.Fatal(err)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("lista_vazia_depois", func(b *testing.B) {
		m := semearMassaPendencias(b, false)
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			code, q, n, _, _, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				return r
			})
			if code != http.StatusOK {
				b.Fatalf("status = %d", code)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("lista_preenchida_antes", func(b *testing.B) {
		m := semearMassaPendencias(b, true)
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			q, _, _, n, err := executarPendenciasAntes(m, m.ctxCarla, true, "carla", nil, false)
			if err != nil {
				b.Fatal(err)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("lista_preenchida_depois", func(b *testing.B) {
		m := semearMassaPendencias(b, true)
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			code, q, n, _, _, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				return r
			})
			if code != http.StatusOK {
				b.Fatalf("status = %d", code)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("filtro_htmx_depois", func(b *testing.B) {
		m := semearMassaPendencias(b, true)
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			code, q, n, _, _, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/pendencias?projeto=proj-1", nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				r.Header.Set("HX-Request", "true")
				r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
				return r
			})
			if code != http.StatusOK {
				b.Fatalf("status = %d", code)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("vivo_pendencias_antes", func(b *testing.B) {
		m := semearMassaPendencias(b, true)
		_, _, _, _, html, _ := medirHTTP(m, func() *http.Request {
			r := httptest.NewRequest("GET", "/pendencias", nil)
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Cookie", m.cookieCarla)
			return r
		})
		mv := valsRe.FindStringSubmatch(html)
		mc := compRe.FindStringSubmatch(html)
		qVivo, _ := url.ParseQuery(valsParaQuery(mv[1]))
		qVivo.Set("comp", mc[1])
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			q, _, _, n, err := executarVivoAntes(m, m.ctxCarla, true, "carla", qVivo)
			if err != nil {
				b.Fatal(err)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})

	b.Run("vivo_pendencias_depois", func(b *testing.B) {
		m := semearMassaPendencias(b, true)
		_, _, _, _, html, _ := medirHTTP(m, func() *http.Request {
			r := httptest.NewRequest("GET", "/pendencias", nil)
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Cookie", m.cookieCarla)
			return r
		})
		mv := valsRe.FindStringSubmatch(html)
		mc := compRe.FindStringSubmatch(html)
		qVivo, _ := url.ParseQuery(valsParaQuery(mv[1]))
		qVivo.Set("comp", mc[1])
		qs := qVivo.Encode()
		var qTotal, bytes int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			code, q, n, _, _, _ := medirHTTP(m, func() *http.Request {
				r := httptest.NewRequest("GET", "/vivo?"+qs, nil)
				r.Host = "127.0.0.1:8080"
				r.Header.Set("Cookie", m.cookieCarla)
				r.Header.Set("HX-Request", "true")
				r.Header.Set("HX-Current-URL", hxAtual+"/pendencias")
				return r
			})
			if code != http.StatusOK {
				b.Fatalf("status = %d", code)
			}
			qTotal += q
			bytes = n
		}
		b.ReportMetric(float64(qTotal)/float64(b.N), "queries/op")
		b.ReportMetric(float64(bytes), "bytes/resposta")
	})
}
