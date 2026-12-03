// Package oidc é o lado do orq servidor no OpenID Connect com o Keycloak: descoberta do emissor,
// authorization code com PKCE (a web), device authorization grant e refresh (o orq login, que passa
// pelo servidor para o segredo do client não ir às máquinas) e a validação dos tokens.
//
// Nenhum erro daqui traz token, código nem segredo: do que o provedor responde só sai o campo
// error, e só com caracteres de identificador.
package oidc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Erros que quem chama distingue com errors.Is.
var (
	// ErrCredencial: o token, o código ou o refresh token não vale.
	ErrCredencial = errors.New("credencial recusada")
	// ErrIndisponivel: o provedor não respondeu, ou recusou o próprio orq.
	ErrIndisponivel = errors.New("provedor OIDC indisponível")
	ErrPendente     = errors.New("a aprovação ainda não aconteceu")
	ErrDevagar      = errors.New("o provedor pediu para perguntar mais devagar")
	ErrNegado       = errors.New("a aprovação foi negada")
	ErrExpirado     = errors.New("o código de verificação venceu")
)

// Config é o client do orq no provedor.
type Config struct {
	Emissor  string
	ClientID string
	Segredo  string
}

// PapelGerente é o client role do client do orq que faz de alguém um Gerente.
const PapelGerente = "orq-gerente"

// Identidade é quem o provedor diz que é.
type Identidade struct {
	ID   string // a claim sub
	Nome string
	// Gerente: o token traz o client role PapelGerente do client do orq.
	Gerente bool
}

// Login é o resultado do authorization code.
type Login struct {
	Identidade Identidade
	IDToken    string
}

// Dispositivo é um device flow iniciado. DeviceCode é segredo; UserCode e as URLs são o que a
// pessoa vê.
type Dispositivo struct {
	DeviceCode, UserCode, URL, URLCompleta string
	Validade, Intervalo                    time.Duration
}

// Tokens são os do device flow ou do refresh.
type Tokens struct {
	Identidade      Identidade
	Acesso, Refresh string
	Validade        time.Duration
}

// Escopos pedidos no device flow: offline_access dá um refresh token que não morre com a sessão do
// navegador, para o daemon seguir sem nova interação.
const (
	escoposWeb      = "openid profile"
	escoposMaquinas = "openid profile offline_access"
)

type descoberta struct {
	provedor                           *gooidc.Provider
	autorizacao, token, device, logout string
	identidade, acesso                 *gooidc.IDTokenVerifier
}

// Provedor fala com o emissor. A descoberta acontece no primeiro uso e se repete enquanto falhar:
// o orq servidor sobe mesmo com o Keycloak fora do ar.
type Provedor struct {
	cfg  Config
	http *http.Client

	mu sync.Mutex
	d  *descoberta
}

func urlSegura(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	h := u.Hostname()
	return u.Scheme == "https" || u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost" || h == "::1")
}

// Novo confere a configuração, sem ir à rede.
func Novo(c Config) (*Provedor, error) {
	if !urlSegura(c.Emissor) {
		return nil, errors.New("o emissor precisa ser uma URL https (http só no loopback), sem usuário nem query")
	}
	if c.ClientID == "" || c.Segredo == "" {
		return nil, errors.New("faltam o client_id ou o segredo do client")
	}
	return &Provedor{cfg: c, http: &http.Client{Timeout: 10 * time.Second,
		// O pedido de token leva o segredo do client: nunca segue redirecionamento.
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.Method != http.MethodGet || len(via) > 3 {
				return http.ErrUseLastResponse
			}
			return nil
		}}}, nil
}

// Emissor é a URL do realm.
func (p *Provedor) Emissor() string { return p.cfg.Emissor }

func indisponivel(causa string) error { return fmt.Errorf("%w: %s", ErrIndisponivel, causa) }
func recusada(causa string) error     { return fmt.Errorf("%w: %s", ErrCredencial, causa) }

func (p *Provedor) descobrir(ctx context.Context) (*descoberta, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.d != nil {
		return p.d, nil
	}
	// O contexto da descoberta é o das buscas de chave daí em diante: não pode ser o do pedido.
	base := gooidc.ClientContext(context.Background(), p.http)
	pr, err := gooidc.NewProvider(base, p.cfg.Emissor)
	if err != nil {
		return nil, indisponivel("descoberta do emissor: " + err.Error())
	}
	var extra struct {
		Device string `json:"device_authorization_endpoint"`
		Logout string `json:"end_session_endpoint"`
	}
	if err := pr.Claims(&extra); err != nil {
		return nil, indisponivel("descoberta do emissor: " + err.Error())
	}
	e := pr.Endpoint()
	p.d = &descoberta{provedor: pr, autorizacao: e.AuthURL, token: e.TokenURL, device: extra.Device, logout: extra.Logout,
		identidade: pr.VerifierContext(base, &gooidc.Config{ClientID: p.cfg.ClientID}),
		// O token de acesso do Keycloak não tem o client na audiência por padrão: a conferência é
		// do azp ou do aud, em ValidarAcesso.
		acesso: pr.VerifierContext(base, &gooidc.Config{SkipClientIDCheck: true})}
	return p.d, nil
}

// NovoVerificador é o code_verifier do PKCE.
func NovoVerificador() string { return oauth2.GenerateVerifier() }

// URLLogin é o endereço do provedor para o authorization code com PKCE.
func (p *Provedor) URLLogin(ctx context.Context, retorno, estado, nonce, verificador string) (string, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return "", err
	}
	c := oauth2.Config{ClientID: p.cfg.ClientID, RedirectURL: retorno, Endpoint: oauth2.Endpoint{AuthURL: d.autorizacao}, Scopes: strings.Fields(escoposWeb)}
	return c.AuthCodeURL(estado, gooidc.Nonce(nonce), oauth2.S256ChallengeOption(verificador)), nil
}

type respostaToken struct {
	Acesso   string `json:"access_token"`
	Identid  string `json:"id_token"`
	Refresh  string `json:"refresh_token"`
	Validade int64  `json:"expires_in"`
}

// codigoErro reduz o campo error do provedor ao que pode sair em mensagem.
func codigoErro(s string) string {
	if len(s) > 60 || strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && r != '_' }) {
		return ""
	}
	return s
}

// pedir faz um POST autenticado do client e decodifica a resposta em destino.
func (p *Provedor) pedir(ctx context.Context, endereco string, f url.Values, destino any) error {
	if endereco == "" {
		return indisponivel("o emissor não anuncia esse endpoint (o device flow está habilitado no client?)")
	}
	f.Set("client_id", p.cfg.ClientID)
	f.Set("client_secret", p.cfg.Segredo)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endereco, strings.NewReader(f.Encode()))
	if err != nil {
		return indisponivel("endpoint inválido")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	res, err := p.http.Do(r)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return indisponivel(err.Error())
	}
	defer res.Body.Close()
	corpo, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return indisponivel("resposta interrompida")
	}
	if res.StatusCode == http.StatusOK {
		if json.Unmarshal(corpo, destino) != nil {
			return indisponivel("resposta que não é JSON")
		}
		return nil
	}
	var e struct {
		Erro string `json:"error"`
	}
	_ = json.Unmarshal(corpo, &e)
	switch c := codigoErro(e.Erro); {
	case c == "authorization_pending":
		return ErrPendente
	case c == "slow_down":
		return ErrDevagar
	case c == "access_denied":
		return ErrNegado
	case c == "expired_token":
		return ErrExpirado
	case c == "invalid_grant":
		return recusada("o provedor recusou a concessão (invalid_grant)")
	default:
		return indisponivel(fmt.Sprintf("o provedor respondeu %d %s", res.StatusCode, c))
	}
}

// falhaDeChaves separa "não consegui buscar o JWKS" de "a assinatura não confere".
func falhaDeChaves(err error) bool { return strings.Contains(err.Error(), "fetching keys") }

func verificar(ctx context.Context, v *gooidc.IDTokenVerifier, token string) (*gooidc.IDToken, error) {
	t, err := v.Verify(ctx, token)
	switch {
	case err == nil:
		return t, nil
	case falhaDeChaves(err):
		return nil, indisponivel("não consegui buscar as chaves do emissor")
	}
	var venceu *gooidc.TokenExpiredError
	if errors.As(err, &venceu) {
		return nil, recusada("o token venceu")
	}
	// O texto do go-oidc pode citar pedaços do token: não sai daqui.
	return nil, recusada("o token não confere (assinatura, emissor, audiência ou formato)")
}

type claims struct {
	Tipo      string `json:"typ"`
	Azp       string `json:"azp"`
	Nome      string `json:"name"`
	Preferido string `json:"preferred_username"`
	// Recursos é o resource_access do Keycloak, lido à parte: um formato estranho não pode
	// impedir o login, só não faz ninguém Gerente.
	Recursos json.RawMessage `json:"resource_access"`
}

func (p *Provedor) gerente(c claims) bool {
	var r map[string]struct {
		Papeis []string `json:"roles"`
	}
	if json.Unmarshal(c.Recursos, &r) != nil {
		return false
	}
	return slices.Contains(r[p.cfg.ClientID].Papeis, PapelGerente)
}

// GerenteNoIDToken lê o papel de um ID token que este servidor já validou (Trocar) e guardou na
// sessão da web. Não confere assinatura nem validade: nunca o chame com um token que veio do
// pedido.
func (p *Provedor) GerenteNoIDToken(idToken string) bool {
	partes := strings.Split(idToken, ".")
	if len(partes) != 3 {
		return false
	}
	corpo, err := base64.RawURLEncoding.DecodeString(partes[1])
	if err != nil {
		return false
	}
	var c claims
	return json.Unmarshal(corpo, &c) == nil && p.gerente(c)
}

func (p *Provedor) identidadeDe(t *gooidc.IDToken, c claims) (Identidade, error) {
	if t.Subject == "" {
		return Identidade{}, recusada("o token não tem sub")
	}
	nome := c.Nome
	if nome == "" {
		nome = c.Preferido
	}
	return Identidade{ID: t.Subject, Nome: nome, Gerente: p.gerente(c)}, nil
}

// Trocar troca o código do callback pelos tokens e valida o ID token (assinatura, iss, aud, exp e
// nonce).
func (p *Provedor) Trocar(ctx context.Context, retorno, codigo, verificador, nonce string) (Login, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return Login{}, err
	}
	var r respostaToken
	if err := p.pedir(ctx, d.token, url.Values{"grant_type": {"authorization_code"}, "code": {codigo}, "redirect_uri": {retorno}, "code_verifier": {verificador}}, &r); err != nil {
		return Login{}, err
	}
	t, err := verificar(ctx, d.identidade, r.Identid)
	if err != nil {
		return Login{}, err
	}
	if nonce == "" || t.Nonce != nonce {
		return Login{}, recusada("o nonce do ID token não é o deste login")
	}
	var c claims
	if t.Claims(&c) != nil {
		return Login{}, recusada("claims ilegíveis")
	}
	id, err := p.identidadeDe(t, c)
	if err != nil {
		return Login{}, err
	}
	return Login{Identidade: id, IDToken: r.Identid}, nil
}

// ValidarAcesso valida o token de acesso que a CLI e o daemon apresentam: assinatura, emissor,
// validade, ser um token de acesso e ter sido emitido para o client do orq.
func (p *Provedor) ValidarAcesso(ctx context.Context, token string) (Identidade, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return Identidade{}, err
	}
	t, err := verificar(ctx, d.acesso, token)
	if err != nil {
		return Identidade{}, err
	}
	var c claims
	if t.Claims(&c) != nil {
		return Identidade{}, recusada("claims ilegíveis")
	}
	if c.Tipo != "Bearer" {
		return Identidade{}, recusada("não é um token de acesso")
	}
	if c.Azp != p.cfg.ClientID && !slices.Contains(t.Audience, p.cfg.ClientID) {
		return Identidade{}, recusada("o token foi emitido para outro client")
	}
	return p.identidadeDe(t, c)
}

// IniciarDispositivo começa um device authorization grant.
func (p *Provedor) IniciarDispositivo(ctx context.Context) (Dispositivo, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return Dispositivo{}, err
	}
	var r struct {
		DeviceCode  string `json:"device_code"`
		UserCode    string `json:"user_code"`
		URL         string `json:"verification_uri"`
		URLCompleta string `json:"verification_uri_complete"`
		Validade    int64  `json:"expires_in"`
		Intervalo   int64  `json:"interval"`
	}
	if err := p.pedir(ctx, d.device, url.Values{"scope": {escoposMaquinas}}, &r); err != nil {
		return Dispositivo{}, err
	}
	if r.DeviceCode == "" || r.UserCode == "" || r.URL == "" {
		return Dispositivo{}, indisponivel("resposta do device flow incompleta")
	}
	if r.Intervalo <= 0 {
		r.Intervalo = 5 // o padrão da RFC 8628
	}
	if r.Validade <= 0 {
		r.Validade = 600
	}
	return Dispositivo{DeviceCode: r.DeviceCode, UserCode: r.UserCode, URL: r.URL, URLCompleta: r.URLCompleta,
		Validade: time.Duration(r.Validade) * time.Second, Intervalo: time.Duration(r.Intervalo) * time.Second}, nil
}

func (p *Provedor) tokens(ctx context.Context, f url.Values) (Tokens, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return Tokens{}, err
	}
	var r respostaToken
	if err := p.pedir(ctx, d.token, f, &r); err != nil {
		return Tokens{}, err
	}
	id, err := p.ValidarAcesso(ctx, r.Acesso)
	if err != nil {
		return Tokens{}, err
	}
	if r.Validade <= 0 {
		r.Validade = 60
	}
	return Tokens{Identidade: id, Acesso: r.Acesso, Refresh: r.Refresh, Validade: time.Duration(r.Validade) * time.Second}, nil
}

// TokenDispositivo pergunta uma vez se o device flow foi aprovado.
func (p *Provedor) TokenDispositivo(ctx context.Context, deviceCode string) (Tokens, error) {
	return p.tokens(ctx, url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {deviceCode}})
}

// Renovar troca o refresh token por tokens novos.
func (p *Provedor) Renovar(ctx context.Context, refresh string) (Tokens, error) {
	t, err := p.tokens(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if err == nil && t.Refresh == "" {
		t.Refresh = refresh
	}
	return t, err
}

// URLSaida é o endereço que encerra a sessão no provedor e volta para retorno.
func (p *Provedor) URLSaida(ctx context.Context, idToken, retorno string) (string, error) {
	d, err := p.descobrir(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(d.logout)
	if d.logout == "" || err != nil {
		return "", indisponivel("o emissor não anuncia o end_session_endpoint")
	}
	q := u.Query()
	q.Set("client_id", p.cfg.ClientID)
	q.Set("post_logout_redirect_uri", retorno)
	if idToken != "" {
		q.Set("id_token_hint", idToken)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
