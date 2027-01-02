package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

//go:embed tmpl/*.html
var modelosFS embed.FS

// estatico é o CSS, o JS, as fontes e as imagens embutidos. A forma de diretório (e não
// estatico/*) deixa de fora arquivo que começa com "." ou "_". Regenere com
// scripts/build-frontend.sh; go build não usa Node.
//
//go:embed estatico
var estaticoFS embed.FS

// Limites do POST: o corpo todo e o texto da resposta.
const (
	LimiteCorpo    = 16 << 10
	LimiteTexto    = central.LimiteResposta
	itensPorPagina = 20
	csp            = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

// Servidor atende as páginas. Não serve arquivo do disco: desenha, em HTML escapado, as
// pendências e a Central. Sem API (só nos testes da web), a única saída JSON é /avisos, com chave,
// título, projeto e link do que o navegador pode notificar; o snapshot em JSON só sai com a API.
type Servidor struct {
	St *central.Store
	// Leitura, se definida, substitui o St nas leituras (Fonte); a escrita é sempre do St.
	Leitura Fonte
	// Auth diz quem fala: sessão da web e Bearer da API. Sem ela, só a saúde responde.
	Auth *Autenticacao
	// Porta é a porta TCP, para conferir o cabeçalho Host (rebinding de DNS); zero no Unix.
	Porta int
	// Log recebe uma linha por requisição, só com a rota (o padrão) e o status.
	Log   func(format string, args ...any)
	Agora func() time.Time
	// ObservarHTTP, se definido, registra a duração e o status de cada requisição usando
	// sempre o padrão de rota do ServeMux (nunca URL crua).
	ObservarHTTP func(rota string, status int, duracao time.Duration)

	// API, se definida, liga a base da API (orq servidor). Veja unificado.go.
	API *InfoAPI
	// Parando, quando fechado, solta as esperas longas do canal do daemon.
	Parando <-chan struct{}

	modelos  *template.Template
	estatico *estaticos
}

func (s *Servidor) agora() time.Time {
	if s.Agora != nil {
		return s.Agora()
	}
	return time.Now()
}

// Handler monta as rotas e o que vale para todas: CSP, proteção contra POST de outra origem,
// identificação do usuário e o log.
func (s *Servidor) Handler() http.Handler {
	if s.modelos == nil {
		s.estatico = carregarEstaticos()
		s.modelos = template.Must(template.New("").Funcs(template.FuncMap{
			"ver":            s.estatico.versao,
			"md":             RenderizarMarkdown,
			"tipo":           rotuloTipo,
			"estadoPend":     seloEstadoPend,
			"versaoServidor": s.versaoServidor,
			"eqOpt": func(p *int, id int) bool {
				return p != nil && *p == id
			},
			"derefStr": derefStr,
		}).ParseFS(modelosFS, "tmpl/*.html"))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.inicio)
	mux.HandleFunc("GET /central", s.centralAntiga)
	mux.HandleFunc("GET /pendencias", s.pendencias)
	mux.HandleFunc("GET /p/{projeto}/{ref}/spec", s.spec)
	mux.HandleFunc("GET /p/{projeto}/{ref}/{n}", s.detalhe)
	mux.HandleFunc("GET /p/{projeto}/{ref}/{n}/corpo", s.corpo)
	mux.HandleFunc("POST /p/{projeto}/{ref}/{n}/responder", s.responder)
	mux.HandleFunc("GET /historico", s.historicoAntigo)
	mux.HandleFunc("GET /projeto/{slug}", s.projeto)
	mux.HandleFunc("GET /vivo", s.vivo)
	mux.HandleFunc("GET /avisos", s.avisos)
	mux.HandleFunc("GET /ondas", s.ondas)
	mux.HandleFunc("GET /onda/{id}", s.onda)
	mux.HandleFunc("POST /onda/{id}/mensagens", s.enviarMensagem)
	mux.HandleFunc("GET /saude", s.saude)
	mux.HandleFunc("GET /maquinas", s.maquinas)
	mux.HandleFunc("POST /maquinas/{id}/nome", s.renomearMaquina)
	mux.HandleFunc("GET /estatisticas", s.estatisticas)
	mux.HandleFunc("GET /estatico/{caminho...}", s.servirEstatico)
	s.rotasAuth(mux)
	if s.API != nil {
		s.rotasAPI(mux)
	}
	// O mux grava o padrão no Request que recebe; os de fora são cópias (WithContext), então a
	// rota é anotada aqui, depois do mux, para o log.
	comRota := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if rs, ok := r.Context().Value(chaveRota{}).(*string); ok {
			*rs = r.Pattern
		}
	})
	origem := http.NewCrossOriginProtection()
	if s.Auth != nil {
		// Um proxy que troque o Host não pode fazer o navegador na URL pública parecer outra origem.
		_ = origem.AddTrustedOrigin(s.Auth.base)
	}
	return s.comLog(s.comCabecalhos(s.comUsuario(mux, origem.Handler(comRota))))
}

type chaveRota struct{}

type respostaStatus struct {
	http.ResponseWriter
	status int
}

func (r *respostaStatus) WriteHeader(c int) {
	if r.status == 0 {
		r.status = c
	}
	r.ResponseWriter.WriteHeader(c)
}

func (r *respostaStatus) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// comLog escreve só a rota (o padrão, sem o método, o caminho nem a query) e o status: nada do
// que a pessoa digitou nem do que o agente escreveu vai para o log.
func (s *Servidor) comLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inicio := time.Now()
		rs := &respostaStatus{ResponseWriter: w}
		var rota string
		next.ServeHTTP(rs, r.WithContext(context.WithValue(r.Context(), chaveRota{}, &rota)))
		rotaLimpa := rota
		if _, resto, ok := strings.Cut(rotaLimpa, " "); ok {
			rotaLimpa = resto
		}
		if rotaLimpa == "" {
			rotaLimpa = "-"
		}
		if s.ObservarHTTP != nil {
			st := rs.status
			if st == 0 {
				st = http.StatusOK
			}
			s.ObservarHTTP(rotaLimpa, st, time.Since(inicio))
		}
		if s.Log != nil {
			// O daemon chama a API várias vezes a cada tick: do que deu certo, nada vai ao log.
			if rs.status < http.StatusBadRequest && (strings.HasPrefix(rotaLimpa, api.RotaRPC) || rotaLimpa == api.RotaAcoes) {
				return
			}
			s.Log("web %s %d", rotaLimpa, rs.status)
		}
	})
}

func (s *Servidor) comCabecalhos(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		politica := csp
		if s.Auth != nil {
			// O Sair e o POST com a sessão vencida terminam no Keycloak, e o form-action vale
			// também para o redirecionamento de um formulário.
			politica = strings.Replace(csp, "form-action 'self'", "form-action 'self' "+s.Auth.origem, 1)
		}
		h.Set("Content-Security-Policy", politica)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Servidor) hostPermitido(host string) bool {
	if s.Porta == 0 {
		return true
	}
	if s.Auth != nil && host == s.Auth.host {
		return true
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil || p != strconv.Itoa(s.Porta) {
		return false
	}
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

type base struct {
	Recorte    string
	Titulo     string
	Usuario    string
	Recarregar bool
	// Abas é a faixa do topo (a aba atual leva aria-current); vazia nas páginas de erro.
	Abas []Aba
	// Larga usa a coluna de 900 px em vez da de 760 px; Cheia, a largura toda da página (a Central).
	Larga bool
	Cheia bool
	// Maquinas é a lista compacta do cabeçalho; nula nas páginas de erro.
	Maquinas *MaqTopo
	// Ativa é a tela do cabeçalho em que se está ("tokens"); vazia nas demais. A de máquinas vai
	// em MaqTopo.Atual, porque o link dela mora no painel do cabeçalho.
	Ativa string
}

// comAbasResumo põe a faixa de abas e as máquinas na base usando a leitura resumida exclusiva do
// cabeçalho (sem carregar Snapshot completo). Em caso de erro, degrada as abas para SemN sem
// derrubar a página, preservando o comportamento de comAbas.
func (s *Servidor) comAbasResumo(r *http.Request, b base, ativa string) base {
	b.Recorte = recorteWeb(r)
	res, err := s.fonte().ResumoCabecalhoWeb(r.Context())
	if err != nil {
		b.Abas = []Aba{
			{Rotulo: "Todos", Href: "/", ID: "aba-n-todos", SemN: true, Atual: ativa == abaTodos},
			{Rotulo: "Ondas", Href: "/ondas", SemN: true, Atual: ativa == abaTabOndas, Fim: true},
			{Rotulo: "Pendências", Href: "/pendencias", ID: "aba-n-pendencias", SemN: true, Atual: ativa == abaTabPendencias, Fim: true},
		}
		return b
	}
	b.Abas = abasDeResumo(res, ativa)
	b.Maquinas = topoMaquinas(res.Maquinas, ehGerente(r))
	return b
}

// comAbas põe a faixa de abas na base de uma página, lendo as contagens do snapshot. Sem
// snapshot (banco ocupado) as abas saem sem contagem: a página não cai por causa delas.
func (s *Servidor) comAbas(r *http.Request, b base, ativa string) base {
	b, _, _ = s.comAbasSnap(r, b, ativa)
	return b
}

func (s *Servidor) comAbasSnap(r *http.Request, b base, ativa string) (base, central.Snapshot, bool) {
	b.Recorte = recorteWeb(r)
	snap, err := s.fonte().Snapshot(r.Context(), false)
	if err != nil {
		b.Abas = []Aba{
			{Rotulo: "Todos", Href: "/", ID: "aba-n-todos", SemN: true, Atual: ativa == abaTodos},
			{Rotulo: "Ondas", Href: "/ondas", SemN: true, Atual: ativa == abaTabOndas, Fim: true},
			{Rotulo: "Pendências", Href: "/pendencias", ID: "aba-n-pendencias", SemN: true, Atual: ativa == abaTabPendencias, Fim: true},
		}
		return b, central.Snapshot{}, false
	}
	b.Abas = abasDe(snap, ativa)
	b.Maquinas = topoMaquinas(snap.Maquinas, ehGerente(r))
	return b, snap, true
}

func (s *Servidor) pagina(w http.ResponseWriter, status int, nome string, dados any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.modelos.ExecuteTemplate(w, nome, dados); err != nil && s.Log != nil {
		s.Log("web: modelo %s: %v", nome, err)
	}
}

func (s *Servidor) erro(w http.ResponseWriter, r *http.Request, status int, titulo, msg, voltar string) {
	s.paginaErro(w, r, status, titulo, msg, "", voltar)
}

// paginaErro desenha a página de erro. O banner (direto sobre a página, spec §10) é só do 401 e
// do 404: os outros erros são um aviso, sem a arte. dica é uma linha a mais, esmaecida.
func (s *Servidor) paginaErro(w http.ResponseWriter, r *http.Request, status int, titulo, msg, dica, voltar string) {
	if ehFragmento(r) {
		s.erroHX(w, r, status, msg)
		return
	}
	s.pagina(w, status, "erro", struct {
		base
		Mensagem, Dica, Voltar string
		Codigo                 int
		Banner                 bool
	}{base{Titulo: titulo, Usuario: usuarioDe(r)}, msg, dica, voltar, status, status == http.StatusUnauthorized || status == http.StatusNotFound})
}

// falha traduz o erro da Central no status HTTP; o que não é do usuário vira 500 sem detalhe.
func (s *Servidor) falha(w http.ResponseWriter, r *http.Request, err error, voltar string) {
	e := output.AsError(err)
	switch {
	case e.Exit == output.ExitNotFound:
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", e.Cause, "/")
	case e.Code == "pendencia_resolvida":
		s.erro(w, r, http.StatusConflict, "Já resolvida", e.Cause, voltar)
	case e.Code == "onda_encerrada":
		s.erro(w, r, http.StatusConflict, "Onda encerrada", e.Cause, voltar)
	case e.Exit == output.ExitConflict:
		s.erro(w, r, http.StatusConflict, "Conflito ao registrar", e.Cause, voltar)
	case e.Exit == output.ExitUsage:
		s.erro(w, r, http.StatusBadRequest, "Resposta recusada", e.Cause, voltar)
	case e.Code == "banco_somente_leitura" || e.Code == "versao_do_banco" || e.Code == "banco_ocupado" || e.Code == "banco_indisponivel":
		s.erro(w, r, http.StatusServiceUnavailable, "Indisponível", "A Central está indisponível agora; tente de novo em instantes.", voltar)
	default:
		if s.Log != nil {
			s.Log("web: erro interno: %s", e.Code)
		}
		s.erro(w, r, http.StatusInternalServerError, "Erro interno", "Algo falhou do nosso lado. A resposta não foi registrada.", voltar)
	}
}

// saude confere que o banco responde e ainda aceita escrita deste orq.
func (s *Servidor) saude(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := s.St.ConferirEscrita(r.Context()); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintln(w, "indisponível")
		return
	}
	_, _ = fmt.Fprintln(w, "ok")
}

// quando formata um instante RFC 3339 como DD/MM/YYYY HH:MM em BRT.
func (s *Servidor) quando(t string) string { return hora.DataHoraRFC(t) }

// historicoAntigo redireciona /historico permanentemente (308) para a aba Histórico em /pendencias,
// preservando pagina (>= 2) e projeto válidos quando presentes.
func (s *Servidor) historicoAntigo(w http.ResponseWriter, r *http.Request) {
	qOrig := r.URL.Query()
	q := url.Values{}
	q.Set("aba", central.AbaPendenciasHistorico)
	if proj := strings.TrimSpace(qOrig.Get("projeto")); proj != "" {
		if norm, err := refs.ValidarProjeto(proj); err == nil {
			q.Set("projeto", norm)
		}
	}
	if pagStr := strings.TrimSpace(qOrig.Get("pagina")); pagStr != "" {
		if n, err := strconv.Atoi(pagStr); err == nil && n >= 2 && strconv.Itoa(n) == pagStr {
			q.Set("pagina", pagStr)
		}
	}
	http.Redirect(w, r, "/pendencias?"+q.Encode(), http.StatusPermanentRedirect)
}

// pendDe lê a referência do caminho.
func pendDe(r *http.Request) (refs.Pend, bool) {
	projeto, err := refs.ValidarProjeto(r.PathValue("projeto"))
	ref, e1 := strconv.Atoi(r.PathValue("ref"))
	n, e2 := strconv.Atoi(r.PathValue("n"))
	if err != nil || e1 != nil || e2 != nil || ref <= 0 || n <= 0 || projeto != r.PathValue("projeto") {
		return refs.Pend{}, false
	}
	return refs.Pend{US: refs.US{Projeto: projeto, Ref: ref}, Numero: n}, true
}

// linkMR é a MR na página da pendência; Precondicao só vem na MR em Draft de propósito.
type linkMR struct{ URL, Rotulo, Estado, Precondicao string }

type respostaVista struct{ Quando, Por, Texto string }

func (s *Servidor) detalhe(w http.ResponseWriter, r *http.Request) {
	s.mostrar(w, r, http.StatusOK, "")
}

// mostrar desenha a página da pendência; msg é o erro do formulário que acabou de falhar.
func (s *Servidor) mostrar(w http.ResponseWriter, r *http.Request, status int, msg string) {
	ref, ok := pendDe(r)
	if !ok {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Endereço de pendência inválido.", "/")
		return
	}
	ctx := r.Context()
	det, err := s.fonte().DetalhePendenciaWeb(ctx, ref)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	p := det.Pendencia
	b := s.comAbasResumo(r, base{Titulo: p.ID + " " + p.Texto, Usuario: usuarioDe(r)}, abaTabPendencias)
	d := struct {
		base
		P                           central.Pendencia
		USID                        string
		Contexto                    *PendContexto
		Detalhe                     template.HTML
		Aberta, ResolvidaEm         string
		RespondidaEm, RespostaAtual string
		TaigaURL, TaigaTitulo       string
		MRs                         []linkMR
		Historico                   []respostaVista
		// Spec é a spec da US na versão da validação, ao lado das opções; só nas pendências de validação.
		Spec        SpecPainel
		TemSpec     bool
		Acao        string
		Registrada  bool
		Erro        string
		LimiteTexto int
		// Os campos do formulário compartilhado com o corpo da pendência (modelo "form-resp").
		HX         bool
		ComComp    bool
		Trocar     bool
		Href       string
		AtualOpcao int
		TextoAtual string
	}{base: b, P: p, USID: refs.Exibir(ref.US.Ref), Aberta: s.quando(p.AbertaEm), Acao: refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero) + "/responder",
		Registrada: r.FormValue("registrada") == "1", Erro: msg, LimiteTexto: LimiteTexto, Href: refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero)}
	ondas := map[int64]infoOnda{}
	if det.Onda != nil {
		ondas[det.Onda.ID] = infoOndaDe(central.Onda{
			ID:      det.Onda.ID,
			Titulo:  det.Onda.Titulo,
			Dono:    det.Onda.Dono,
			Maquina: det.Onda.Maquina,
		})
	}
	tons := map[string]int{ref.US.Projeto: det.ProjetoTom % 4}
	d.Contexto = contextoPendDe(p, ondas, tons)
	d.Contexto.semDonoProprio(idDe(r))
	if p.Estado == central.EstadoRespondida {
		d.Trocar, d.TextoAtual = true, derefStr(p.Resposta)
		if p.RespostaOpcao != nil {
			d.AtualOpcao = *p.RespostaOpcao
		}
	}
	if p.Detalhe != nil {
		d.Detalhe = RenderizarMarkdown(*p.Detalhe)
	}
	d.Spec, d.TemSpec = s.specDaValidacaoDe(r, ref, p, det.Spec, det.ErroSpec)
	d.Cheia = d.TemSpec
	if p.ResolvidaEm != nil {
		d.ResolvidaEm = s.quando(*p.ResolvidaEm)
	}
	if p.RespondidaEm != nil {
		d.RespondidaEm = s.quando(*p.RespondidaEm)
		d.RespostaAtual = textoDaResposta(p.RespostaOpcao, p.Opcoes, p.Resposta)
	}
	if det.Taiga.URL != nil {
		d.TaigaURL = *det.Taiga.URL
	}
	if det.Taiga.Titulo != nil {
		d.TaigaTitulo = *det.Taiga.Titulo
	}
	for _, m := range det.MRs {
		est := ""
		if m.Estado != nil {
			est = *m.Estado
		}
		l := linkMR{URL: m.URL, Rotulo: m.RefCurta(), Estado: est}
		if m.DraftComPrecondicao() {
			l.Precondicao = *m.Precondicao
		}
		d.MRs = append(d.MRs, l)
	}
	for _, h := range det.Historico {
		por := h.Por
		if h.PorNome != "" {
			por = h.PorNome
		}
		d.Historico = append(d.Historico, respostaVista{Quando: s.quando(h.Em), Por: por, Texto: textoDoHistorico(h)})
	}
	s.pagina(w, status, "detalhe", d)
}

func textoDaResposta(opcao *int, opcoes []central.Opcao, texto *string) string {
	var partes []string
	if opcao != nil {
		t := fmt.Sprintf("opção %d", *opcao)
		for _, o := range opcoes {
			if o.ID == *opcao {
				t += " (" + o.Titulo + ")"
			}
		}
		partes = append(partes, t)
	}
	if texto != nil && *texto != "" {
		partes = append(partes, "“"+*texto+"”")
	}
	return strings.Join(partes, " · ")
}

func textoDoHistorico(h central.RespostaRegistrada) string {
	titulo := ""
	if h.TituloOpcao != nil {
		titulo = *h.TituloOpcao
	}
	var partes []string
	if h.Opcao != nil {
		t := fmt.Sprintf("opção %d", *h.Opcao)
		if titulo != "" {
			t += " (" + titulo + ")"
		}
		partes = append(partes, t)
	}
	if h.Texto != nil && *h.Texto != "" {
		partes = append(partes, "“"+*h.Texto+"”")
	}
	return strings.Join(partes, " · ")
}

// responder grava a resposta. Sem HX-Request redireciona para a página (post/redirect/get:
// recarregar o resultado não reenvia o formulário); com HX-Request devolve o fragmento do item e
// das contagens (spec §5.3), e os erros vão para dentro do formulário (erroHX).
func (s *Servidor) responder(w http.ResponseWriter, r *http.Request) {
	ref, ok := pendDe(r)
	if !ok {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Endereço de pendência inválido.", "/")
		return
	}
	voltar := refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero)
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/x-www-form-urlencoded" {
		s.erro(w, r, http.StatusUnsupportedMediaType, "Formato não aceito", "Envie o formulário da página.", voltar)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, LimiteCorpo)
	if err := r.ParseForm(); err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			s.erro(w, r, http.StatusRequestEntityTooLarge, "Resposta grande demais", fmt.Sprintf("O formulário passa de %d KiB.", LimiteCorpo>>10), voltar)
			return
		}
		s.erro(w, r, http.StatusBadRequest, "Formulário inválido", "Não consegui ler o formulário.", voltar)
		return
	}
	atual, err := s.St.VerPendencia(r.Context(), nil, ref)
	if err != nil {
		s.falha(w, r, err, voltar)
		return
	}
	if atual.EhLote {
		req := central.PedidoRespostaItens{Por: idDe(r)}
		for _, it := range atual.Itens {
			vOp := strings.TrimSpace(r.PostForm.Get("item_" + it.Codigo))
			if vOp == "" {
				continue
			}
			opN, errOp := strconv.Atoi(vOp)
			if errOp != nil || opN < 1 {
				s.erro(w, r, http.StatusBadRequest, "Opção inválida", fmt.Sprintf("Escolha uma opção válida para o item %s.", it.Codigo), voltar)
				return
			}
			txtItem := r.PostForm.Get("texto_" + it.Codigo)
			if len(txtItem) > LimiteTexto {
				s.erro(w, r, http.StatusRequestEntityTooLarge, "Resposta grande demais", fmt.Sprintf("O texto do item %s passa de %d KiB.", it.Codigo, LimiteTexto>>10), voltar)
				return
			}
			ri := central.RespostaItem{Codigo: it.Codigo, Opcao: &opN, Texto: txtItem}
			if vVer := strings.TrimSpace(r.PostForm.Get("ver_" + it.Codigo)); vVer != "" {
				verN, errV := strconv.Atoi(vVer)
				if errV != nil || verN < 0 {
					s.erro(w, r, http.StatusBadRequest, "Versão inválida", "Recarregue a página antes de responder.", voltar)
					return
				}
				ri.VersaoEsperada = &verN
			}
			req.Itens = append(req.Itens, ri)
		}
		if len(req.Itens) == 0 {
			s.erro(w, r, http.StatusBadRequest, "Resposta vazia", "Escolha a opção de ao menos um item antes de enviar.", voltar)
			return
		}
		p, err := s.St.ResponderItensPendencia(r.Context(), nil, ref, req)
		if err != nil {
			s.falha(w, r, err, voltar)
			return
		}
		if !ehFragmento(r) {
			http.Redirect(w, r, voltar+"?registrada=1", http.StatusSeeOther)
			return
		}
		s.respostaFragmento(w, r, p)
		return
	}
	resp := central.Resposta{Texto: r.PostForm.Get("texto"), Por: idDe(r)}
	if len(resp.Texto) > LimiteTexto {
		s.erro(w, r, http.StatusRequestEntityTooLarge, "Resposta grande demais", fmt.Sprintf("O texto passa de %d KiB.", LimiteTexto>>10), voltar)
		return
	}
	if v := strings.TrimSpace(r.PostForm.Get("opcao")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			s.erro(w, r, http.StatusBadRequest, "Opção inválida", "Escolha uma das opções da página.", voltar)
			return
		}
		resp.Opcao = &n
	}
	p, err := s.St.ResponderPendencia(r.Context(), nil, ref, resp)
	if err != nil {
		s.falha(w, r, err, voltar)
		return
	}
	if !ehFragmento(r) {
		http.Redirect(w, r, voltar+"?registrada=1", http.StatusSeeOther)
		return
	}
	s.respostaFragmento(w, r, p)
}

// Servir atende l até ctx acabar e então encerra com prazo. Devolve o erro do servidor, se
// houve um antes do cancelamento.
func (s *Servidor) Servir(ctx context.Context, l net.Listener) error {
	return servirHandler(ctx, s.Handler(), l)
}

func servirHandler(ctx context.Context, h http.Handler, l net.Listener) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	fim := make(chan error, 1)
	go func() { fim <- srv.Serve(l) }()
	select {
	case err := <-fim:
		return err
	case <-ctx.Done():
		parar, cancelar := contextoDe(ctx, 5*time.Second)
		defer cancelar()
		_ = srv.Shutdown(parar)
		if err := <-fim; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
