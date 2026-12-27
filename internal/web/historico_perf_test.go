package web

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

	// 7. Falha em PaginaHistoricoWeb devolve erro HTTP 500 sem expor detalhe interno.
	espia.falharResumo = false
	espia.falharHistorico = true
	code, erroHTML := c.get("/historico")
	if code != http.StatusInternalServerError {
		t.Fatalf("GET /historico com erro de página = %d, quer 500", code)
	}
	naoContem(t, erroHTML, "erro simulado")
	espia.falharHistorico = false

	// 8. Regressão estrutural: ZERO chamadas a Snapshot em todas as requisições de /historico.
	if espia.snapChamadas != 0 {
		t.Errorf("Snapshot foi chamado %d vezes em /historico, quer 0", espia.snapChamadas)
	}
	if espia.resumoChamadas == 0 || espia.paginaChamadas == 0 {
		t.Errorf("esperava chamadas aos métodos dedicados: resumo=%d pagina=%d", espia.resumoChamadas, espia.paginaChamadas)
	}
}

// perfilMassaHistorico define o volume sintético parametrizável para comparar consultas e tempos
// em volumes distintos.
type perfilMassaHistorico struct {
	coords     int
	ondasPorCo int
	usPorOnda  int
	resolvidas int
}

var (
	massaPequena = perfilMassaHistorico{coords: 2, ondasPorCo: 2, usPorOnda: 3, resolvidas: 40}
	massaPadrao  = perfilMassaHistorico{coords: 8, ondasPorCo: 3, usPorOnda: 5, resolvidas: 400}
)

// popularMassaHistoricoCom cria um cenário isolado parametrizado e devolve o contexto da Ana (dev).
func popularMassaHistoricoCom(tb testing.TB, st *central.Store, baseCtx context.Context, p perfilMassaHistorico) context.Context {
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
	anaCoords := max((p.coords*5)/8, 1)

	for ci := 0; ci < p.coords; ci++ {
		ctxDono := ctxAnaM
		if ci >= anaCoords {
			ctxDono = ctxBiaM
		}
		proj := projetos[ci%len(projetos)]
		coNome := fmt.Sprintf("coord-%02d", ci+1)
		paneCoord := fmt.Sprintf("wA:pC%02d", ci+1)
		panes[paneCoord] = central.PaneHerdr{Status: "idle", WorkspaceID: "wA"}
		co, err := st.RegistrarCoord(ctxDono, central.Registro{Nome: coNome, Pane: paneCoord, Projeto: proj})
		ok(err)
		for oi := 0; oi < p.ondasPorCo; oi++ {
			uss := make([]refs.US, 0, p.usPorOnda)
			for ui := 0; ui < p.usPorOnda; ui++ {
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
	for i := 1; i <= p.resolvidas; i++ {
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
	st.Now = func() time.Time { return agora.Add(time.Duration(p.resolvidas+100) * time.Second) }
	_, err = st.PulsarMaquina(ctxAnaM)
	ok(err)
	_, err = st.PulsarMaquina(ctxBiaM)
	ok(err)
	return ctxAna
}

func popularMassaHistorico(tb testing.TB, st *central.Store, baseCtx context.Context) context.Context {
	return popularMassaHistoricoCom(tb, st, baseCtx, massaPadrao)
}

// proxyContagemPG intercepta o protocolo wire v3 do PostgreSQL entre o Store e o pgteste para
// contar exatamente todas as execuções SQL (SELECTs e comandos de controle como BEGIN/COMMIT),
// no mesmo perímetro para os caminhos legado e otimizado, sem alterar código de produção.
type proxyContagemPG struct {
	ln       net.Listener
	alvo     string
	selects  atomic.Int64
	controle atomic.Int64
	total    atomic.Int64
}

func novoProxyContagemPG(tb testing.TB, pgURL string) (*proxyContagemPG, string) {
	tb.Helper()
	u, err := url.Parse(pgURL)
	if err != nil {
		tb.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	p := &proxyContagemPG{ln: ln, alvo: u.Host}
	go p.aceitar()
	tb.Cleanup(func() { _ = ln.Close() })
	uProxy := *u
	uProxy.Host = ln.Addr().String()
	return p, uProxy.String()
}

func (p *proxyContagemPG) reset() {
	p.selects.Store(0)
	p.controle.Store(0)
	p.total.Store(0)
}

func (p *proxyContagemPG) leitura() (selects, controle, total int64) {
	return p.selects.Load(), p.controle.Load(), p.total.Load()
}

func (p *proxyContagemPG) aceitar() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.atender(c)
	}
}

func (p *proxyContagemPG) registrarSQL(sqlTxt string) {
	p.total.Add(1)
	up := strings.ToUpper(strings.TrimSpace(sqlTxt))
	if strings.HasPrefix(up, "SELECT") || strings.HasPrefix(up, "WITH") {
		p.selects.Add(1)
	} else {
		p.controle.Add(1)
	}
}

func (p *proxyContagemPG) atender(cli net.Conn) {
	defer cli.Close()
	srv, err := net.Dial("tcp", p.alvo)
	if err != nil {
		return
	}
	defer srv.Close()
	go func() { _, _ = io.Copy(cli, srv) }()

	br := bufio.NewReader(cli)
	// StartupMessage (ou SSLRequest seguido de StartupMessage): [len:4][code:4][payload...]
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint32(hdr[:4]))
		code := binary.BigEndian.Uint32(hdr[4:8])
		resto := make([]byte, max(n-8, 0))
		if _, err := io.ReadFull(br, resto); err != nil {
			return
		}
		if _, err := srv.Write(hdr[:]); err != nil {
			return
		}
		if len(resto) > 0 {
			if _, err := srv.Write(resto); err != nil {
				return
			}
		}
		// 80877103 = SSLRequest (cliente manda StartupMessage logo após resposta 'N' do servidor).
		if code != 80877103 {
			break
		}
	}

	stmts := map[string]string{}
	portais := map[string]string{}
	for {
		var hdr [5]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		tipo := hdr[0]
		n := int(binary.BigEndian.Uint32(hdr[1:5]))
		payload := make([]byte, max(n-4, 0))
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		switch tipo {
		case 'Q': // Simple Query
			q := strings.TrimRight(string(payload), "\x00")
			p.registrarSQL(q)
		case 'P': // Parse: stmt\0query\0...
			if i := strings.IndexByte(string(payload), 0); i >= 0 {
				nome := string(payload[:i])
				resto := payload[i+1:]
				if j := strings.IndexByte(string(resto), 0); j >= 0 {
					stmts[nome] = string(resto[:j])
				}
			}
		case 'B': // Bind: portal\0stmt\0...
			if i := strings.IndexByte(string(payload), 0); i >= 0 {
				portal := string(payload[:i])
				resto := payload[i+1:]
				if j := strings.IndexByte(string(resto), 0); j >= 0 {
					stmt := string(resto[:j])
					portais[portal] = stmts[stmt]
				}
			}
		case 'E': // Execute: portal\0maxrows:4
			if i := strings.IndexByte(string(payload), 0); i >= 0 {
				portal := string(payload[:i])
				p.registrarSQL(portais[portal])
			}
		}
		if _, err := srv.Write(hdr[:]); err != nil {
			return
		}
		if len(payload) > 0 {
			if _, err := srv.Write(payload); err != nil {
				return
			}
		}
	}
}

// fonteCronometrada mede o tempo exato de cada leitura dentro da própria requisição HTTP,
// sem pré-executar nenhuma consulta fora do GET.
type fonteCronometrada struct {
	Fonte
	mu      sync.Mutex
	dContar time.Duration
	dListar time.Duration
	dSnap   time.Duration
	dPagina time.Duration
	dResumo time.Duration
}

func (f *fonteCronometrada) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dContar, f.dListar, f.dSnap, f.dPagina, f.dResumo = 0, 0, 0, 0, 0
}

func (f *fonteCronometrada) ler() (contar, listar, snap, pagina, resumo time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dContar, f.dListar, f.dSnap, f.dPagina, f.dResumo
}

func (f *fonteCronometrada) ContarPendencias(ctx context.Context, fl central.FiltroPendencias) (int, error) {
	t0 := time.Now()
	n, err := f.Fonte.ContarPendencias(ctx, fl)
	f.mu.Lock()
	f.dContar += time.Since(t0)
	f.mu.Unlock()
	return n, err
}

func (f *fonteCronometrada) ListarPendencias(ctx context.Context, fl central.FiltroPendencias) ([]central.Pendencia, error) {
	t0 := time.Now()
	ps, err := f.Fonte.ListarPendencias(ctx, fl)
	f.mu.Lock()
	f.dListar += time.Since(t0)
	f.mu.Unlock()
	return ps, err
}

func (f *fonteCronometrada) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	t0 := time.Now()
	s, err := f.Fonte.Snapshot(ctx, incluirEncerradas)
	f.mu.Lock()
	f.dSnap += time.Since(t0)
	f.mu.Unlock()
	return s, err
}

func (f *fonteCronometrada) PaginaHistoricoWeb(ctx context.Context, pagina, limite int) (central.PaginaHistoricoWeb, error) {
	t0 := time.Now()
	p, err := f.Fonte.PaginaHistoricoWeb(ctx, pagina, limite)
	f.mu.Lock()
	f.dPagina += time.Since(t0)
	f.mu.Unlock()
	return p, err
}

func (f *fonteCronometrada) ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error) {
	t0 := time.Now()
	r, err := f.Fonte.ResumoCabecalhoWeb(ctx)
	f.mu.Lock()
	f.dResumo += time.Since(t0)
	f.mu.Unlock()
	return r, err
}

// rwCronometrado marca o instante do WriteHeader (início imediato do ExecuteTemplate em s.pagina)
// para medir a renderização dentro da própria requisição HTTP.
type rwCronometrado struct {
	http.ResponseWriter
	inicioRender time.Time
}

func (w *rwCronometrado) WriteHeader(code int) {
	if w.inicioRender.IsZero() {
		w.inicioRender = time.Now()
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *rwCronometrado) Write(b []byte) (int, error) {
	if w.inicioRender.IsZero() {
		w.inicioRender = time.Now()
	}
	return w.ResponseWriter.Write(b)
}

// historicoLegado reproduz exatamente o fluxo anterior (ContarPendencias + ListarPendencias + comAbas->Snapshot)
// para medição controlada antes/depois no mesmo ambiente e massa.
func (s *Servidor) historicoLegado(w http.ResponseWriter, r *http.Request) {
	pagina, _ := strconv.Atoi(r.FormValue("pagina"))
	if pagina < 1 {
		pagina = 1
	}
	f := central.FiltroPendencias{Resolvidas: true}
	total, err := s.fonte().ContarPendencias(r.Context(), f)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	paginas := max((total+itensPorPagina-1)/itensPorPagina, 1)
	pagina = min(pagina, paginas)
	f.Limite, f.Deslocamento = itensPorPagina, (pagina-1)*itensPorPagina
	ps, err := s.fonte().ListarPendencias(r.Context(), f)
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
	d := struct {
		base
		Itens             []itemLista
		Pagina, Paginas   int
		Anterior, Proxima string
	}{base: s.comAbas(r, base{Titulo: "Histórico", Usuario: usuarioDe(r)}, abaTabPendencias), Itens: itens, Pagina: pagina, Paginas: paginas}
	if pagina > 1 {
		d.Anterior = "/historico?pagina=" + strconv.Itoa(pagina-1)
	}
	if pagina < paginas {
		d.Proxima = "/historico?pagina=" + strconv.Itoa(pagina+1)
	}
	s.pagina(w, http.StatusOK, "historico", d)
}

type medicaoRequisicao struct {
	dConsultas time.Duration
	dRender    time.Duration
	dServidor  time.Duration
	dTTFB      time.Duration
	dTransfer  time.Duration
	dTotalHTTP time.Duration
	sqlSelect  int64
	sqlCtrl    int64
	sqlTotal   int64
	bytes      int
	html       string
}

func executarGetMedido(t *testing.T, client *http.Client, urlAlvo, cookie string, proxy *proxyContagemPG, cron *fonteCronometrada, ultSrv, ultRen *time.Duration) medicaoRequisicao {
	t.Helper()
	proxy.reset()
	cron.reset()
	*ultSrv, *ultRen = 0, 0

	var tIni, tPrimeiroByte time.Time
	trace := &httptrace.ClientTrace{
		GotFirstResponseByte: func() {
			tPrimeiroByte = time.Now()
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), "GET", urlAlvo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	tIni = time.Now()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	tFim := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", urlAlvo, resp.StatusCode)
	}
	if tPrimeiroByte.IsZero() {
		tPrimeiroByte = tFim
	}
	c, l, sn, pg, rs := cron.ler()
	sel, ctrl, tot := proxy.leitura()
	return medicaoRequisicao{
		dConsultas: c + l + sn + pg + rs,
		dRender:    *ultRen,
		dServidor:  *ultSrv,
		dTTFB:      tPrimeiroByte.Sub(tIni),
		dTransfer:  tFim.Sub(tPrimeiroByte),
		dTotalHTTP: tFim.Sub(tIni),
		sqlSelect:  sel,
		sqlCtrl:    ctrl,
		sqlTotal:   tot,
		bytes:      len(body),
		html:       string(body),
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func TestHistoricoContagemSQLVolumesDistintos(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando teste de contagem SQL em volumes distintos com -short")
	}
	type resVol struct {
		nome           string
		legSelect      int64
		legCtrl        int64
		novoSelect     int64
		novoCtrl       int64
		novoSemItemSel int64
	}
	rodar := func(nome string, p perfilMassaHistorico) resVol {
		dbURL := pgteste.Novo(t)
		proxy, proxyURL := novoProxyContagemPG(t, dbURL)
		st, err := central.Open(context.Background(), proxyURL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ctxAna := popularMassaHistoricoCom(t, st, context.Background(), p)

		srv := &Servidor{St: st}
		_ = srv.Handler()

		// Medição do legado no mesmo perímetro SQL.
		proxy.reset()
		wLeg := httptest.NewRecorder()
		srv.historicoLegado(wLeg, httptest.NewRequest("GET", "/historico", nil).WithContext(ctxAna))
		if wLeg.Code != 200 {
			t.Fatalf("legado = %d", wLeg.Code)
		}
		legSel, legCtrl, _ := proxy.leitura()

		// Medição do novo no mesmo perímetro SQL.
		proxy.reset()
		wNovo := httptest.NewRecorder()
		srv.historico(wNovo, httptest.NewRequest("GET", "/historico", nil).WithContext(ctxAna))
		if wNovo.Code != 200 {
			t.Fatalf("novo = %d", wNovo.Code)
		}
		novoSel, novoCtrl, _ := proxy.leitura()

		// Também mede o novo para usuário sem pendências resolvidas (Bia): pula SELECT da lista.
		uBia, err := st.GarantirUsuario(context.Background(), "bia", "Bia Lima")
		if err != nil {
			t.Fatal(err)
		}
		ctxBia := central.ComUsuario(context.Background(), uBia)
		proxy.reset()
		wVazio := httptest.NewRecorder()
		srv.historico(wVazio, httptest.NewRequest("GET", "/historico", nil).WithContext(ctxBia))
		if wVazio.Code != 200 {
			t.Fatalf("novo vazio = %d", wVazio.Code)
		}
		vazioSel, _, _ := proxy.leitura()

		t.Logf("[%s] legado: SELECT=%d ctrl=%d | novo: SELECT=%d ctrl=%d | novo(sem resolvidas): SELECT=%d",
			nome, legSel, legCtrl, novoSel, novoCtrl, vazioSel)
		return resVol{nome: nome, legSelect: legSel, legCtrl: legCtrl, novoSelect: novoSel, novoCtrl: novoCtrl, novoSemItemSel: vazioSel}
	}

	peq := rodar("pequeno(2c/4o/12us/40res)", massaPequena)
	grd := rodar("padrao(8c/24o/120us/400res)", massaPadrao)

	if grd.legSelect <= peq.legSelect {
		t.Errorf("esperava crescimento de SELECTs no legado com o volume: pequeno=%d padrao=%d", peq.legSelect, grd.legSelect)
	}
	if grd.novoSelect != peq.novoSelect {
		t.Errorf("esperava contagem constante de SELECTs no fluxo novo entre volumes: pequeno=%d padrao=%d", peq.novoSelect, grd.novoSelect)
	}
	if grd.novoSelect > 12 {
		t.Errorf("fluxo novo executou %d SELECTs (limite esperado <= 12)", grd.novoSelect)
	}
	if grd.novoSemItemSel >= grd.novoSelect {
		t.Errorf("sem resolvidas deveria pular SELECT da listagem: vazio=%d comItens=%d", grd.novoSemItemSel, grd.novoSelect)
	}
}

func TestHistoricoMedicaoAntesEDepois(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando medição de volume com -short")
	}
	// Um único banco/esquema populado com a massa padrão, acessado por dois Stores distintos
	// (cada um atrás de seu próprio proxy de contagem SQL) para que a 1ª abertura de ANTES e de
	// DEPOIS sejam ambas genuinamente frias, sem pré-executar nenhuma consulta fora do GET.
	dbURL := pgteste.Novo(t)
	stSetup, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := popularMassaHistorico(t, stSetup, context.Background())
	// Cria sessão autenticada real da Ana com o relógio atual para não expirar quando
	// stAntes/stDepois abrirem com time.Now().
	stSetup.Now = time.Now
	segSessao, err := stSetup.CriarSessao(context.Background(), "ana", "x.e30.y", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cookieAna := "__Host-orq_sessao=" + segSessao
	_ = stSetup.Close()

	// Store + Servidor ANTES (legado), percorrendo o mesmo middleware real de sessão/CSP.
	proxyAntes, urlAntes := novoProxyContagemPG(t, dbURL)
	stAntes, err := central.Open(context.Background(), urlAntes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stAntes.Close() })
	cronAntes := &fonteCronometrada{Fonte: stAntes}
	srvAntes := &Servidor{St: stAntes, Leitura: cronAntes}
	_ = autenticar(t, srvAntes)
	_ = srvAntes.Handler()
	muxAntes := http.NewServeMux()
	muxAntes.HandleFunc("GET /historico", srvAntes.historicoLegado)
	hAntes := srvAntes.comCabecalhos(srvAntes.comUsuario(muxAntes, muxAntes))

	var srvAntesDur, renAntesDur time.Duration
	tsAntes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &rwCronometrado{ResponseWriter: w}
		t0 := time.Now()
		hAntes.ServeHTTP(rw, r)
		tFim := time.Now()
		srvAntesDur = tFim.Sub(t0)
		if !rw.inicioRender.IsZero() {
			renAntesDur = tFim.Sub(rw.inicioRender)
		}
	}))
	defer tsAntes.Close()

	// Store + Servidor DEPOIS (otimizado), usando o Handler() real completo (auth + CSP + headers + /historico).
	proxyDepois, urlDepois := novoProxyContagemPG(t, dbURL)
	stDepois, err := central.Open(context.Background(), urlDepois)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stDepois.Close() })
	cronDepois := &fonteCronometrada{Fonte: stDepois}
	srvDepois := &Servidor{St: stDepois, Leitura: cronDepois}
	_ = autenticar(t, srvDepois)
	hDepois := srvDepois.Handler()

	var srvDepoisDur, renDepoisDur time.Duration
	tsDepois := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &rwCronometrado{ResponseWriter: w}
		t0 := time.Now()
		hDepois.ServeHTTP(rw, r)
		tFim := time.Now()
		srvDepoisDur = tFim.Sub(t0)
		if !rw.inicioRender.IsZero() {
			renDepoisDur = tFim.Sub(rw.inicioRender)
		}
	}))
	defer tsDepois.Close()

	// Remove variável não usada no setup (sessão autenticada via cookieAna).
	_ = ctxAna

	client := &http.Client{Timeout: 10 * time.Second}
	const aberturas = 6 // 1ª abertura fria + 5 repetições

	for _, caminho := range []string{"/historico", "/historico?pagina=2"} {
		t.Logf("=== Cenário %s (volume: 8 coords, 24 ondas abertas, 120 US, 2 maqs, 400 resolvidas) ===", caminho)

		var htmlLegado, htmlNovo string
		for i := 0; i < aberturas; i++ {
			m := executarGetMedido(t, client, tsAntes.URL+caminho, cookieAna, proxyAntes, cronAntes, &srvAntesDur, &renAntesDur)
			if i == 0 {
				htmlLegado = m.html
			}
			fase := "rep"
			if i == 0 {
				fase = "1a "
			}
			t.Logf("[ANTES  %s #%d] sql=%d(sel=%d,ctrl=%d) db=%.2fms render=%.2fms srv=%.2fms ttfb=%.2fms transfer=%.2fms total_http=%.2fms bytes=%d",
				fase, i+1, m.sqlTotal, m.sqlSelect, m.sqlCtrl,
				ms(m.dConsultas), ms(m.dRender), ms(m.dServidor), ms(m.dTTFB), ms(m.dTransfer), ms(m.dTotalHTTP), m.bytes)
		}

		for i := 0; i < aberturas; i++ {
			m := executarGetMedido(t, client, tsDepois.URL+caminho, cookieAna, proxyDepois, cronDepois, &srvDepoisDur, &renDepoisDur)
			if i == 0 {
				htmlNovo = m.html
			}
			if m.dTotalHTTP > time.Second {
				t.Errorf("otimizado %s abertura #%d levou %v (> 1s)", caminho, i+1, m.dTotalHTTP)
			}
			fase := "rep"
			if i == 0 {
				fase = "1a "
			}
			t.Logf("[DEPOIS %s #%d] sql=%d(sel=%d,ctrl=%d) db=%.2fms render=%.2fms srv=%.2fms ttfb=%.2fms transfer=%.2fms total_http=%.2fms bytes=%d",
				fase, i+1, m.sqlTotal, m.sqlSelect, m.sqlCtrl,
				ms(m.dConsultas), ms(m.dRender), ms(m.dServidor), ms(m.dTTFB), ms(m.dTransfer), ms(m.dTotalHTTP), m.bytes)
		}

		// Garante equivalência byte-a-byte do HTML entre legado e otimizado no mesmo pipeline.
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
