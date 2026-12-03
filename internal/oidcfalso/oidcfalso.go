// Package oidcfalso é um provedor OIDC de mentira, para os testes: descoberta, JWKS,
// authorization code com PKCE, device authorization grant, refresh e logout, com os tokens
// assinados em RS256 como os do Keycloak. Nenhum teste fala com um Keycloak real. Só _test.go e o
// apiteste o importam.
package oidcfalso

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// ClientID e Segredo são os do client registrado no provedor falso.
const (
	ClientID = "orq"
	Segredo  = "segredo-do-client-falso-7f3a9c"
)

// Usuario é uma pessoa do provedor.
type Usuario struct{ ID, Nome string }

type concessao struct {
	usuario                       Usuario
	nonce, desafio, redirect, par string
}

type dispositivo struct {
	userCode string
	estado   string // pendente, aprovado, negado, expirado, devagar
	usuario  Usuario
}

// Provedor é o provedor falso no ar.
type Provedor struct {
	srv *httptest.Server

	mu            sync.Mutex
	chave, outra  *rsa.PrivateKey
	usuario       Usuario
	codigos       map[string]concessao
	dispositivos  map[string]*dispositivo
	refresh       map[string]Usuario
	emitidos      []string
	saidas        []url.Values
	validade      time.Duration
	gerentes      map[string]bool
	adulterar     func(tipo string, claims map[string]any)
	assinaErrado  bool
	foraDoAr      bool
	semDispositor bool
}

// Novo sobe o provedor e o derruba no fim do teste.
func Novo(t testing.TB) *Provedor {
	t.Helper()
	p, err := Subir()
	if err != nil {
		t.Fatalf("oidcfalso: %v", err)
	}
	t.Cleanup(p.Fechar)
	return p
}

// Subir sobe o provedor; quem chama o fecha.
func Subir() (*Provedor, error) {
	chave, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	outra, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	p := &Provedor{chave: chave, outra: outra, usuario: Usuario{"sub-ana", "Ana Souza"}, codigos: map[string]concessao{},
		dispositivos: map[string]*dispositivo{}, refresh: map[string]Usuario{}, gerentes: map[string]bool{}, validade: 5 * time.Minute}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.descoberta)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.autorizar)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("POST /device", p.device)
	mux.HandleFunc("GET /logout", p.logout)
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		fora := p.foraDoAr
		p.mu.Unlock()
		if fora {
			http.Error(w, "fora do ar", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return p, nil
}

// Fechar derruba o provedor.
func (p *Provedor) Fechar() { p.srv.Close() }

// Emissor é a URL do emissor.
func (p *Provedor) Emissor() string { return p.srv.URL }

func (p *Provedor) com(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

// Entrar troca a pessoa que aprova o próximo login.
func (p *Provedor) Entrar(u Usuario) { p.com(func() { p.usuario = u }) }

// Validade troca a vida dos tokens de acesso e de identidade emitidos daqui em diante.
func (p *Provedor) Validade(d time.Duration) { p.com(func() { p.validade = d }) }

// Gerente dá ou tira de uma pessoa o client role orq-gerente; vale nos tokens emitidos daqui em
// diante, como no Keycloak.
func (p *Provedor) Gerente(id string, v bool) { p.com(func() { p.gerentes[id] = v }) }

// Adulterar muda as claims dos próximos tokens; tipo é "ID" ou "Bearer". nil desfaz.
func (p *Provedor) Adulterar(f func(tipo string, claims map[string]any)) {
	p.com(func() { p.adulterar = f })
}

// AssinarErrado passa a assinar com uma chave que o JWKS não publica.
func (p *Provedor) AssinarErrado(v bool) { p.com(func() { p.assinaErrado = v }) }

// ForaDoAr faz o provedor responder 503 a tudo.
func (p *Provedor) ForaDoAr(v bool) { p.com(func() { p.foraDoAr = v }) }

// RevogarRefresh invalida todos os refresh tokens emitidos.
func (p *Provedor) RevogarRefresh() { p.com(func() { p.refresh = map[string]Usuario{} }) }

// Segredos são todos os valores secretos que o provedor emitiu: tokens, códigos e o segredo do
// client. Os testes de vazamento os procuram no diário e nos logs.
func (p *Provedor) Segredos() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{Segredo}, p.emitidos...)
}

// Saidas são os pedidos de logout recebidos.
func (p *Provedor) Saidas() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]url.Values(nil), p.saidas...)
}

// Decidir resolve o device flow do código mostrado à pessoa: aprovado, negado, expirado, devagar
// ou pendente.
func (p *Provedor) Decidir(userCode, estado string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.dispositivos {
		if d.userCode == userCode {
			d.estado, d.usuario = estado, p.usuario
			return nil
		}
	}
	return fmt.Errorf("oidcfalso: não há device flow com o código %q", userCode)
}

// Acesso emite um token de acesso para u, como o do device flow.
func (p *Provedor) Acesso(u Usuario) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.assinar("Bearer", u, "")
}

// Identidade emite um ID token para u.
func (p *Provedor) Identidade(u Usuario) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.assinar("ID", u, "")
}

// Refresh emite um refresh token válido para u.
func (p *Provedor) Refresh(u Usuario) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.aleatorio("rt-")
	p.refresh[r] = u
	return r
}

func (p *Provedor) aleatorio(prefixo string) string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	s := prefixo + base64.RawURLEncoding.EncodeToString(b[:])
	p.emitidos = append(p.emitidos, s)
	return s
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// assinar monta o JWT; chame com a trava tomada.
func (p *Provedor) assinar(tipo string, u Usuario, nonce string) string {
	agora := time.Now()
	c := map[string]any{"iss": p.srv.URL, "sub": u.ID, "name": u.Nome, "preferred_username": u.ID,
		"iat": agora.Unix(), "exp": agora.Add(p.validade).Unix(), "typ": tipo, "azp": ClientID}
	if tipo == "ID" {
		c["aud"] = ClientID
	} else {
		c["aud"] = "account"
	}
	if nonce != "" {
		c["nonce"] = nonce
	}
	if p.gerentes[u.ID] {
		c["resource_access"] = map[string]any{ClientID: map[string]any{"roles": []string{"orq-gerente"}}}
	}
	var j [8]byte
	_, _ = rand.Read(j[:])
	c["jti"] = fmt.Sprint(binary.BigEndian.Uint64(j[:]))
	if p.adulterar != nil {
		p.adulterar(tipo, c)
	}
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	corpo, _ := json.Marshal(c)
	base := b64(h) + "." + b64(corpo)
	soma := sha256.Sum256([]byte(base))
	chave := p.chave
	if p.assinaErrado {
		chave = p.outra
	}
	ass, err := rsa.SignPKCS1v15(rand.Reader, chave, crypto.SHA256, soma[:])
	if err != nil {
		panic(err)
	}
	t := base + "." + b64(ass)
	p.emitidos = append(p.emitidos, t)
	return t
}

func escrever(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func recusar(w http.ResponseWriter, status int, codigo string) {
	escrever(w, status, map[string]string{"error": codigo})
}

func (p *Provedor) descoberta(w http.ResponseWriter, _ *http.Request) {
	u := p.srv.URL
	escrever(w, http.StatusOK, map[string]any{"issuer": u, "authorization_endpoint": u + "/authorize", "token_endpoint": u + "/token",
		"jwks_uri": u + "/jwks", "device_authorization_endpoint": u + "/device", "end_session_endpoint": u + "/logout",
		"id_token_signing_alg_values_supported": []string{"RS256"}})
}

func (p *Provedor) jwks(w http.ResponseWriter, _ *http.Request) {
	n := p.chave.N.Bytes()
	var e [4]byte
	binary.BigEndian.PutUint32(e[:], uint32(p.chave.E))
	escrever(w, http.StatusOK, map[string]any{"keys": []map[string]string{{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1", "n": b64(n), "e": b64(e[1:])}}})
}

func (p *Provedor) autorizar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || !strings.Contains(q.Get("scope"), "openid") {
		recusar(w, http.StatusBadRequest, "invalid_request")
		return
	}
	var codigo string
	p.com(func() {
		codigo = p.aleatorio("code-")
		p.codigos[codigo] = concessao{usuario: p.usuario, nonce: q.Get("nonce"), desafio: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	})
	v := url.Values{"code": {codigo}, "state": {q.Get("state")}}
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+v.Encode(), http.StatusFound)
}

func clienteValido(r *http.Request) bool {
	if id, s, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(id)
		s, _ = url.QueryUnescape(s)
		return id == ClientID && s == Segredo
	}
	return r.PostForm.Get("client_id") == ClientID && r.PostForm.Get("client_secret") == Segredo
}

// tokens emite o conjunto de tokens de u; chame com a trava tomada.
func (p *Provedor) tokens(u Usuario, nonce string) map[string]any {
	rt := p.aleatorio("rt-")
	p.refresh[rt] = u
	return map[string]any{"token_type": "Bearer", "access_token": p.assinar("Bearer", u, ""), "id_token": p.assinar("ID", u, nonce),
		"refresh_token": rt, "expires_in": int(p.validade.Seconds())}
}

func (p *Provedor) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !clienteValido(r) {
		recusar(w, http.StatusUnauthorized, "unauthorized_client")
		return
	}
	f := r.PostForm
	p.mu.Lock()
	defer p.mu.Unlock()
	switch f.Get("grant_type") {
	case "authorization_code":
		c, ok := p.codigos[f.Get("code")]
		delete(p.codigos, f.Get("code"))
		soma := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || b64(soma[:]) != c.desafio || f.Get("redirect_uri") != c.redirect {
			recusar(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		escrever(w, http.StatusOK, p.tokens(c.usuario, c.nonce))
	case "urn:ietf:params:oauth:grant-type:device_code":
		d, ok := p.dispositivos[f.Get("device_code")]
		if !ok {
			recusar(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		switch d.estado {
		case "aprovado":
			delete(p.dispositivos, f.Get("device_code"))
			escrever(w, http.StatusOK, p.tokens(d.usuario, ""))
		case "negado":
			recusar(w, http.StatusBadRequest, "access_denied")
		case "expirado":
			recusar(w, http.StatusBadRequest, "expired_token")
		case "devagar":
			d.estado = "pendente"
			recusar(w, http.StatusBadRequest, "slow_down")
		default:
			recusar(w, http.StatusBadRequest, "authorization_pending")
		}
	case "refresh_token":
		u, ok := p.refresh[f.Get("refresh_token")]
		if !ok {
			recusar(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		// Com rotação, como um realm com "Revoke Refresh Token": o usado deixa de valer.
		delete(p.refresh, f.Get("refresh_token"))
		escrever(w, http.StatusOK, p.tokens(u, ""))
	default:
		recusar(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (p *Provedor) device(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !clienteValido(r) {
		recusar(w, http.StatusUnauthorized, "unauthorized_client")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	codigo := p.aleatorio("device-")
	user := fmt.Sprintf("WDJB-%04d", len(p.dispositivos)+len(p.emitidos))
	p.dispositivos[codigo] = &dispositivo{userCode: user, estado: "pendente"}
	escrever(w, http.StatusOK, map[string]any{"device_code": codigo, "user_code": user, "verification_uri": p.srv.URL + "/ativar",
		"verification_uri_complete": p.srv.URL + "/ativar?user_code=" + user, "expires_in": 600, "interval": 1})
}

func (p *Provedor) logout(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.com(func() { p.saidas = append(p.saidas, q) })
	if v := q.Get("post_logout_redirect_uri"); v != "" {
		http.Redirect(w, r, v, http.StatusFound)
		return
	}
	escrever(w, http.StatusOK, map[string]bool{"ok": true})
}
