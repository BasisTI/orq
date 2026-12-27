package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/output"
)

// Rotas do login na web.
const (
	rotaEntrar  = "/auth/entrar"
	rotaRetorno = "/auth/callback"
	rotaSair    = "/auth/sair"
	rotaSaiu    = "/auth/saiu"
)

// ValidadeSessao é quanto vale a sessão da web; vencida, a pessoa passa de novo pelo Keycloak.
const ValidadeSessao = 12 * time.Hour

const validadeLogin = 10 * time.Minute

// Autenticacao é como o servidor sabe quem fala: o provedor OIDC e a URL pública dele.
type Autenticacao struct {
	OIDC *oidc.Provedor

	base   string // a URL pública, sem barra no fim
	host   string // o Host dela
	segura bool   // https
	origem string // a origem do emissor, para o form-action da CSP
	chave  []byte // assina o cookie do login em andamento
}

// NovaAutenticacao confere a configuração, sem ir à rede.
func NovaAutenticacao(c oidc.Config, urlPublica string) (*Autenticacao, error) {
	u, err := url.Parse(strings.TrimSpace(urlPublica))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("a URL pública precisa ser https://<host>, sem usuário, caminho nem query")
	}
	h := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost" || h == "::1")) {
		return nil, errors.New("a URL pública precisa de https (http só no loopback)")
	}
	// Como o navegador manda o Host: minúsculas e sem a porta padrão do esquema.
	u.Host = strings.ToLower(u.Host)
	if porta := map[string]string{"https": "443", "http": "80"}[u.Scheme]; u.Port() == porta {
		u.Host = strings.TrimSuffix(u.Host, ":"+porta)
	}
	h = u.Hostname()
	p, err := oidc.Novo(c)
	if err != nil {
		return nil, err
	}
	e, err := url.Parse(c.Emissor)
	if err != nil {
		return nil, err
	}
	// A chave sai do segredo do client: vale entre reinícios e réplicas, sem outra configuração.
	m := hmac.New(sha256.New, []byte(c.Segredo))
	m.Write([]byte("orq/cookie-do-login"))
	return &Autenticacao{OIDC: p, base: u.Scheme + "://" + u.Host, host: u.Host, segura: u.Scheme == "https",
		origem: e.Scheme + "://" + e.Host, chave: m.Sum(nil)}, nil
}

// URLPublica é o endereço do servidor para quem está de fora.
func (a *Autenticacao) URLPublica() string { return a.base }

// URLRetorno é o redirect_uri a registrar no client do Keycloak.
func (a *Autenticacao) URLRetorno() string { return a.base + rotaRetorno }

// URLSaiu é o post_logout_redirect_uri a registrar no client do Keycloak.
func (a *Autenticacao) URLSaiu() string { return a.base + rotaSaiu }

// nomeCookie: com https o prefixo __Host- impede que um subdomínio plante o cookie.
func (a *Autenticacao) nomeCookie(n string) string {
	if a.segura {
		return "__Host-" + n
	}
	return n
}

const (
	cookieSessao = "orq_sessao"
	cookieLogin  = "orq_login"
)

func (a *Autenticacao) cookie(w http.ResponseWriter, nome, valor string, validade time.Duration) {
	c := &http.Cookie{Name: a.nomeCookie(nome), Value: valor, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(validade.Seconds())}
	if valor == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func (a *Autenticacao) lerCookie(r *http.Request, nome string) string {
	c, err := r.Cookie(a.nomeCookie(nome))
	if err != nil {
		return ""
	}
	return c.Value
}

// loginEmAndamento é o que o callback precisa lembrar do começo do login.
type loginEmAndamento struct {
	Estado      string `json:"e"`
	Nonce       string `json:"n"`
	Verificador string `json:"v"`
	Voltar      string `json:"r"`
	Vence       int64  `json:"x"`
}

func (a *Autenticacao) assinatura(corpo string) []byte {
	m := hmac.New(sha256.New, a.chave)
	m.Write([]byte(corpo))
	return m.Sum(nil)
}

func (a *Autenticacao) selar(l loginEmAndamento) (string, error) {
	b, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	corpo := base64.RawURLEncoding.EncodeToString(b)
	return corpo + "." + base64.RawURLEncoding.EncodeToString(a.assinatura(corpo)), nil
}

func (a *Autenticacao) abrir(v string, agora time.Time) (loginEmAndamento, bool) {
	var l loginEmAndamento
	corpo, ass, ok := strings.Cut(v, ".")
	if !ok {
		return l, false
	}
	x, err := base64.RawURLEncoding.DecodeString(ass)
	if err != nil || !hmac.Equal(x, a.assinatura(corpo)) {
		return l, false
	}
	b, err := base64.RawURLEncoding.DecodeString(corpo)
	if err != nil || json.Unmarshal(b, &l) != nil || agora.Unix() > l.Vence {
		return loginEmAndamento{}, false
	}
	return l, true
}

func aleatorio() string {
	var b [24]byte
	_, _ = rand.Read(b[:]) // crypto/rand não falha
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// voltarSeguro aceita só um caminho deste servidor como destino depois do login.
func voltarSeguro(v string) string {
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || len(v) > 1000 || strings.HasPrefix(v, "/auth/") ||
		strings.ContainsFunc(v, func(r rune) bool { return r == '\\' || output.UnsafeRune(r) || r == '\n' || r == '\t' }) {
		return "/"
	}
	return v
}

func (s *Servidor) rotasAuth(mux *http.ServeMux) {
	mux.HandleFunc("GET "+rotaEntrar, s.entrar)
	mux.HandleFunc("GET "+rotaRetorno, s.retorno)
	mux.HandleFunc("POST "+rotaSair, s.sair)
	mux.HandleFunc("GET "+rotaSaiu, s.saiu)
	mux.HandleFunc("GET /tokens", s.tokens)
	mux.HandleFunc("POST /tokens", s.gerarToken)
	mux.HandleFunc("POST /tokens/{id}/revogar", s.revogarToken)
}

// entradaRecusada é a página do login que não deu certo. O motivo vai ao log só como texto do
// orq: nada do que veio na URL ou do provedor.
func (s *Servidor) entradaRecusada(w http.ResponseWriter, r *http.Request, err error, motivo string) {
	status, titulo := http.StatusUnauthorized, "Não foi possível entrar"
	msg := "O login não foi concluído: " + motivo + ". Tente de novo."
	if errors.Is(err, oidc.ErrIndisponivel) {
		status, msg = http.StatusServiceUnavailable, "O Keycloak não respondeu agora. Tente de novo em instantes."
	}
	if s.Log != nil {
		if err != nil {
			s.Log("web: login: %s: %v", motivo, err)
		} else {
			s.Log("web: login: %s", motivo)
		}
	}
	s.paginaErro(w, r, status, titulo, msg, "", rotaEntrar)
}

func (s *Servidor) entrar(w http.ResponseWriter, r *http.Request) {
	a := s.Auth
	l := loginEmAndamento{Estado: aleatorio(), Nonce: aleatorio(), Verificador: oidc.NovoVerificador(),
		Voltar: voltarSeguro(r.URL.Query().Get("voltar")), Vence: s.agora().Add(validadeLogin).Unix()}
	destino, err := a.OIDC.URLLogin(r.Context(), a.URLRetorno(), l.Estado, l.Nonce, l.Verificador)
	if err != nil {
		s.entradaRecusada(w, r, err, "não consegui falar com o Keycloak")
		return
	}
	v, err := a.selar(l)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	a.cookie(w, cookieLogin, v, validadeLogin)
	http.Redirect(w, r, destino, http.StatusSeeOther)
}

func (s *Servidor) retorno(w http.ResponseWriter, r *http.Request) {
	a := s.Auth
	l, ok := a.abrir(a.lerCookie(r, cookieLogin), s.agora())
	a.cookie(w, cookieLogin, "", 0)
	q := r.URL.Query()
	switch {
	case !ok:
		s.entradaRecusada(w, r, nil, "o pedido de login venceu ou não começou neste navegador")
		return
	case subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.Estado)) != 1:
		s.entradaRecusada(w, r, nil, "o retorno não é deste pedido de login")
		return
	case q.Get("error") != "" || q.Get("code") == "":
		s.entradaRecusada(w, r, nil, "o Keycloak não autorizou a entrada")
		return
	}
	login, err := a.OIDC.Trocar(r.Context(), a.URLRetorno(), q.Get("code"), l.Verificador, l.Nonce)
	if err != nil {
		s.entradaRecusada(w, r, err, "o Keycloak não confirmou a identidade")
		return
	}
	u, err := s.St.EntrarUsuario(r.Context(), login.Identidade.ID, login.Identidade.Nome)
	if err != nil {
		s.falha(w, r, err, rotaEntrar)
		return
	}
	seg, err := s.St.CriarSessao(r.Context(), u.ID, login.IDToken, ValidadeSessao)
	if err != nil {
		s.falha(w, r, err, rotaEntrar)
		return
	}
	a.cookie(w, cookieSessao, seg, ValidadeSessao)
	http.Redirect(w, r, voltarSeguro(l.Voltar), http.StatusSeeOther)
}

// sair encerra a sessão no orq e leva o navegador a encerrá-la no Keycloak.
func (s *Servidor) sair(w http.ResponseWriter, r *http.Request) {
	a := s.Auth
	idToken := ""
	if seg := a.lerCookie(r, cookieSessao); seg != "" {
		var err error
		if idToken, err = s.St.EncerrarSessao(r.Context(), seg); err != nil {
			s.falha(w, r, err, "/")
			return
		}
	}
	a.cookie(w, cookieSessao, "", 0)
	destino, err := a.OIDC.URLSaida(r.Context(), idToken, a.URLSaiu())
	if err != nil {
		if s.Log != nil {
			s.Log("web: logout: %v", err)
		}
		destino = rotaSaiu + "?keycloak=falhou"
	}
	http.Redirect(w, r, destino, http.StatusSeeOther)
}

func (s *Servidor) saiu(w http.ResponseWriter, r *http.Request) {
	s.pagina(w, http.StatusOK, "saiu", struct {
		base
		SemKeycloak bool
	}{base{Titulo: "Você saiu"}, r.URL.Query().Get("keycloak") == "falhou"})
}

// livres são as rotas que respondem sem sessão nem credencial. A conferência é pelo padrão que o
// mux casou, e não pelo caminho, para nenhum jeito de escrever a URL passar por uma delas.
var livres = map[string]bool{
	"GET /saude": true, "GET " + saudeAPI: true, "GET /estatico/{caminho...}": true,
	"GET " + rotaEntrar: true, "GET " + rotaRetorno: true, "POST " + rotaSair: true, "GET " + rotaSaiu: true,
	rotaDispositivo: true, rotaTokenDispositivo: true, rotaRenovar: true,
}

// comUsuario decide quem fala: na API, o token do Bearer; nas páginas, o cookie de sessão. Nada
// que venha em outro cabeçalho identifica alguém.
func (s *Servidor) comUsuario(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, padrao := mux.Handler(r)
		saude := padrao == "GET /saude" || padrao == "GET "+saudeAPI
		if !saude && !s.hostPermitido(r.Host) {
			http.Error(w, "host não permitido", http.StatusMisdirectedRequest)
			return
		}
		switch {
		case saude:
			next.ServeHTTP(w, r)
		case s.Auth == nil:
			// Sem autenticação configurada ninguém entra.
			http.Error(w, "o orq servidor está sem autenticação configurada", http.StatusServiceUnavailable)
		case livres[padrao]:
			next.ServeHTTP(w, r)
		case s.API != nil && strings.HasPrefix(r.URL.Path, prefixoAPI):
			s.autenticarAPI(w, r, next)
		default:
			s.autenticarSessao(w, r, next)
		}
	})
}

type chaveNome struct{}

func comQuem(r *http.Request, u central.Usuario) *http.Request {
	return r.WithContext(context.WithValue(central.ComUsuario(r.Context(), u), chaveNome{}, u.Nome))
}

// usuarioDe é o nome legível de quem fez o pedido, para a tela.
func usuarioDe(r *http.Request) string {
	n, _ := r.Context().Value(chaveNome{}).(string)
	return n
}

// idDe é o identificador estável de quem fez o pedido.
func idDe(r *http.Request) string {
	u, _ := central.UsuarioDoContexto(r.Context())
	return u.ID
}

// Marca opaca do recorte para detectar troca de conta ou papel entre dois GETs.
// A autorização continua sendo feita pelo servidor em cada pedido.
func recorteWeb(r *http.Request) string {
	return hashDe([]byte(idDe(r) + "/" + strconv.FormatBool(ehGerente(r))))
}

func (s *Servidor) autenticarSessao(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if seg := s.Auth.lerCookie(r, cookieSessao); seg != "" {
		se, err := s.St.SessaoPorSegredo(r.Context(), seg)
		if err == nil {
			// O papel é o do ID token deste login, lido a cada pedido; o orq não o guarda. Token de
			// máquina e sessão sem o ID token são de Desenvolvedor.
			se.Usuario.Gerente = s.Auth.OIDC.GerenteNoIDToken(se.IDToken)
			r = comQuem(r, se.Usuario)
			if r.Method == http.MethodGet && (ehFragmento(r) || r.Header.Get("X-Orq-Pagina") == "1") {
				w.Header().Set("X-Orq-Recorte", recorteWeb(r))
			}
			next.ServeHTTP(w, r)
			return
		}
		if output.AsError(err).Code != "nao_autenticado" {
			s.falha(w, r, err, "")
			return
		}
	}
	const acabou = "Sua sessão acabou. Recarregue a página para entrar de novo."
	switch {
	case r.Method == http.MethodGet && r.Header.Get("X-Orq-Pagina") == "1":
		http.Error(w, acabou, http.StatusUnauthorized)
	case ehFragmento(r) && r.URL.Path == "/vivo":
		// A atualização de fundo não navega sozinha: levaria o texto que a pessoa está digitando.
		erroFragmento(w, http.StatusUnauthorized, "#aviso", "<p>"+acabou+"</p>")
	case ehFragmento(r):
		s.erroHX(w, r, http.StatusUnauthorized, acabou)
	case r.URL.Path == "/avisos":
		http.Error(w, "sem sessão", http.StatusUnauthorized)
	default:
		voltar := "/"
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			voltar = r.URL.RequestURI()
		}
		// Pela URL pública: o cookie do login tem de nascer no mesmo host do callback.
		http.Redirect(w, r, s.Auth.base+rotaEntrar+"?voltar="+url.QueryEscape(voltar), http.StatusSeeOther)
	}
}
