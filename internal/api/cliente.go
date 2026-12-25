package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Opcoes ajusta o cliente.
type Opcoes struct {
	// Maquina é a máquina que fala; zero não apresenta nenhuma.
	Maquina central.MaquinaLocal
	// Credencial identifica quem fala; nil não manda nenhuma.
	Credencial Credencial
	// Transporte substitui o transporte HTTP (os testes, com o certificado deles).
	Transporte http.RoundTripper
	// Prazo de uma chamada; zero usa 45 s (acima da espera pela trava de escrita no servidor).
	Prazo time.Duration
	// Componente identifica quem fala ("daemon" ou "cli") via X-Orq-Componente para diagnóstico
	// isolado por componente na Central (US #151).
	Componente string
	// AoAvisarAPI é chamado quando o servidor devolve cabeçalhos de aviso antecipado de fim de
	// suporte da versão de API deste cliente; nunca altera stdout nem o resultado da chamada.
	AoAvisarAPI func(AvisoAPI)
	// SomenteLeitura restringe o cliente às rotas exclusivas /api/v1/preflight/*, sem retry
	// mutante em 401 e recusando qualquer método fora de PermitePreflight (C4).
	SomenteLeitura bool
}

const prazoPadrao = 45 * time.Second

// Cliente fala com um orq servidor.
type Cliente struct {
	base           string
	endereco       string // o ORQ_SERVIDOR_URL, para as mensagens
	credencial     Credencial
	maquina        central.MaquinaLocal
	prazo          time.Duration
	http           *http.Client
	componente     string
	aoAvisarAPI    func(AvisoAPI)
	somenteLeitura bool
}

var _ Central = (*Cliente)(nil)

const recoveryURL = "rode o orq servidor (com ORQ_DATABASE_URL) e defina ORQ_SERVIDOR_URL=http://127.0.0.1:8377 no ambiente ou no orq.env do plugin (veja o README, \"Servidor central\")"

func urlInvalida(causa string) error {
	return &output.Error{Code: "servidor_nao_configurado", Cause: causa, Recovery: recoveryURL, Exit: output.ExitUsage}
}

// Novo interpreta o endereço do servidor: http://<loopback>:<porta>, https://<host> ou
// unix:<caminho absoluto>. HTTP sem TLS só no loopback. O erro não repete o endereço recusado,
// que pode trazer senha.
func Novo(endereco string, o Opcoes) (*Cliente, error) {
	endereco = strings.TrimSpace(endereco)
	if endereco == "" {
		return nil, urlInvalida(VarServidor + " não está definida")
	}
	c := &Cliente{endereco: endereco, credencial: o.Credencial, maquina: o.Maquina, prazo: o.Prazo, componente: o.Componente, aoAvisarAPI: o.AoAvisarAPI, somenteLeitura: o.SomenteLeitura}
	if c.prazo <= 0 {
		c.prazo = prazoPadrao
	}
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: 8, IdleConnTimeout: 50 * time.Second}
	if caminho, ok := strings.CutPrefix(endereco, "unix:"); ok {
		if !filepath.IsAbs(caminho) {
			return nil, urlInvalida(VarServidor + ": o socket precisa de caminho absoluto (unix:/caminho/web.sock)")
		}
		d := &net.Dialer{Timeout: 10 * time.Second}
		t.Proxy = nil
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", caminho) }
		c.base = "http://orq"
	} else {
		u, err := url.Parse(endereco)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return nil, urlInvalida(VarServidor + " não é um endereço de servidor: use http://127.0.0.1:<porta>, https://<host> ou unix:<caminho>, sem usuário, caminho nem query")
		}
		loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
		if u.Scheme == "http" && !loopback {
			return nil, urlInvalida(VarServidor + ": http sem TLS só vale no loopback; para outra máquina, use https")
		}
		if loopback {
			t.Proxy = nil
		}
		c.base = u.Scheme + "://" + u.Host
	}
	var rt http.RoundTripper = t
	if o.Transporte != nil {
		rt = o.Transporte
	}
	c.http = &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c, nil
}

// Endereco é o ORQ_SERVIDOR_URL deste cliente.
func (c *Cliente) Endereco() string { return c.endereco }

// Close solta as conexões ociosas.
func (c *Cliente) Close() error {
	c.http.CloseIdleConnections()
	return nil
}

func (c *Cliente) indisponivel(causa error, escrita bool) error {
	rec := "suba o orq servidor, ou confira " + VarServidor + " e a rede (orq plugin doctor), e rode de novo"
	if escrita {
		rec += "; esta escrita não foi gravada"
	}
	return &output.Error{Code: "servidor_indisponivel", Cause: fmt.Sprintf("o orq servidor em %s não respondeu: %v", c.endereco, causa), Recovery: rec, Exit: output.ExitUnexpected}
}

// semResposta é o pedido que saiu e não teve resposta que se entenda: numa leitura o servidor está
// indisponível; numa escrita não se sabe se ela foi gravada.
func (c *Cliente) semResposta(causa error, escrita bool) error {
	if !escrita {
		return c.indisponivel(causa, false)
	}
	return &output.Error{Code: "servidor_sem_resposta", Cause: fmt.Sprintf("o pedido saiu para %s e a resposta não chegou: %v", c.endereco, causa),
		Recovery: "a escrita pode ter sido gravada: confira com orq diario (ou o comando de leitura correspondente) antes de repetir", Exit: output.ExitUnexpected}
}

// InfoServidor é o que o GET /api/v1/versao do servidor diz dele e do banco que atende.
type InfoServidor struct {
	URL           string               `json:"url,omitempty"`
	Versao        string               `json:"versao"`
	Commit        string               `json:"commit,omitempty"`
	API           int                  `json:"api"`
	APIMin        int                  `json:"api_min,omitempty"`
	APISuportadas []int                `json:"api_suportadas,omitempty"`
	APIPublicadas []int                `json:"api_publicadas,omitempty"`
	Schema        int                  `json:"schema"`
	Banco         central.EstadoVersao `json:"banco"`
}

// AceitaAPI diz se o servidor descrito por InfoServidor aceita a versão v. Com servidores antigos
// (APIMin == 0), vale igualdade exata com API.
func (i InfoServidor) AceitaAPI(v int) bool {
	if i.API <= 0 || v <= 0 {
		return false
	}
	if i.APIMin <= 0 {
		return v == i.API
	}
	return v >= i.APIMin && v <= i.API
}

// erroRede marca um erro do cliente causado por falha de transporte/rede (sem resposta HTTP).
// O *output.Error interno continua acessível via errors.As / output.AsError.
type erroRede struct{ err error }

func (e erroRede) Error() string { return e.err.Error() }
func (e erroRede) Unwrap() error { return e.err }

// EhErroDeRede informa se err ocorreu por falha de transporte/conexão (sem resposta HTTP do
// servidor ou proxy). Respostas HTTP de erro (ex.: 502 ou 401 em HTML) devolvem false.
func EhErroDeRede(err error) bool {
	var r erroRede
	return errors.As(err, &r)
}

// Info pergunta ao servidor a versão dele. Vale mesmo com a API incompatível: a rota não muda.
func (c *Cliente) Info(ctx context.Context) (InfoServidor, error) {
	var i InfoServidor
	pctx, cancelar := context.WithTimeout(ctx, c.prazo)
	defer cancelar()
	r, err := http.NewRequestWithContext(pctx, http.MethodGet, c.base+RotaVersao, nil)
	if err != nil {
		return i, err
	}
	token, err := c.token(pctx, "")
	if err != nil {
		return i, err
	}
	autorizar(r, token)
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		return i, erroRede{c.indisponivel(semURL(err), false)}
	}
	defer res.Body.Close()
	dados, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		return InfoServidor{}, erroRede{c.indisponivel(semURL(err), false)}
	}
	if res.StatusCode == http.StatusUnauthorized {
		if e := erroDe(dados); e != nil {
			return InfoServidor{}, e
		}
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(dados, &i) != nil || i.Versao == "" {
		return InfoServidor{}, c.indisponivel(fmt.Errorf("resposta %d de %s que não é de um orq servidor", res.StatusCode, RotaVersao), false)
	}
	i.URL = c.endereco
	return i, nil
}

// SuportaPreflightLeitura confere sem credencial se o servidor anuncia suporte à rota exclusiva
// somente leitura (/api/v1/preflight/versao com cabeçalho X-Orq-Preflight-Leitura: 1).
// Como não envia token, servidores antigos (< v16) não executam autenticação nem escrita alguma.
func (c *Cliente) SuportaPreflightLeitura(ctx context.Context) (bool, error) {
	pctx, cancelar := context.WithTimeout(ctx, c.prazo)
	defer cancelar()
	r, err := http.NewRequestWithContext(pctx, http.MethodGet, c.base+RotaPreflightVersao, nil)
	if err != nil {
		return false, err
	}
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, erroRede{c.indisponivel(semURL(err), false)}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	return res.Header.Get(CabecalhoPreflightLeitura) == "1", nil
}

// InfoPreflight consulta a versão do servidor exclusivamente pela rota somente leitura
// (/api/v1/preflight/versao), negociando antes sem credencial para garantir zero escrita em
// servidores antigos. Nunca aciona refresh nem retry mutante.
func (c *Cliente) InfoPreflight(ctx context.Context) (InfoServidor, error) {
	ok, err := c.SuportaPreflightLeitura(ctx)
	if err != nil {
		return InfoServidor{}, err
	}
	if !ok {
		return InfoServidor{}, &output.Error{
			Code:     "servidor_sem_leitura_pura",
			Cause:    fmt.Sprintf("o servidor em %s não anuncia suporte à rota somente leitura do pré-voo; sondagem autenticada omitida para garantir zero escrita", c.endereco),
			Recovery: "atualize o orq servidor para API v16 ou superior",
			Exit:     output.ExitConflict,
		}
	}
	var i InfoServidor
	pctx, cancelar := context.WithTimeout(ctx, c.prazo)
	defer cancelar()
	r, err := http.NewRequestWithContext(pctx, http.MethodGet, c.base+RotaPreflightVersao, nil)
	if err != nil {
		return i, err
	}
	token, err := c.token(pctx, "")
	if err != nil {
		return i, err
	}
	autorizar(r, token)
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		return i, erroRede{c.indisponivel(semURL(err), false)}
	}
	defer res.Body.Close()
	dados, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		return InfoServidor{}, erroRede{c.indisponivel(semURL(err), false)}
	}
	if res.StatusCode == http.StatusUnauthorized {
		if e := erroDe(dados); e != nil {
			return InfoServidor{}, e
		}
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(dados, &i) != nil || i.Versao == "" {
		return InfoServidor{}, c.indisponivel(fmt.Errorf("resposta %d de %s que não é de um orq servidor", res.StatusCode, RotaPreflightVersao), false)
	}
	i.URL = c.endereco
	return i, nil
}

var errRespostaIlegivel = errors.New("resposta que não se entende")

func (c *Cliente) token(ctx context.Context, recusado string) (string, error) {
	if c.credencial == nil {
		return "", nil
	}
	return c.credencial.Token(ctx, recusado)
}

func autorizar(r *http.Request, token string) {
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
}

// enviar faz um POST autenticado e devolve o corpo de uma resposta 200; o resto vira
// output.Error. Um token recusado é renovado e o pedido, repetido uma vez: o 401 prova que nada
// foi executado.
func (c *Cliente) enviar(ctx context.Context, rota string, corpo any, escrita bool, prazo time.Duration) ([]byte, error) {
	token, err := c.token(ctx, "")
	if err != nil {
		return nil, err
	}
	dados, err := c.enviarCom(ctx, rota, corpo, escrita, prazo, token)
	if c.somenteLeitura || token == "" || err == nil || output.AsError(err).Code != "nao_autenticado" {
		return dados, err
	}
	novo, errToken := c.token(ctx, token)
	if errToken != nil {
		return nil, errToken
	}
	if novo == "" || novo == token {
		return nil, err
	}
	return c.enviarCom(ctx, rota, corpo, escrita, prazo, novo)
}

// erroDe é o output.Error do envelope, ou nil.
func erroDe(dados []byte) error {
	var e struct {
		Error *erroFio `json:"error"`
	}
	if json.Unmarshal(dados, &e) != nil || e.Error == nil || e.Error.Code == "" {
		return nil
	}
	saida := e.Error.Exit
	if saida == 0 {
		saida = output.ExitUnexpected
	}
	return &output.Error{Code: e.Error.Code, Cause: e.Error.Cause, Recovery: e.Error.Recovery, Exit: saida}
}

func (c *Cliente) enviarCom(ctx context.Context, rota string, corpo any, escrita bool, prazo time.Duration, token string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(corpo); err != nil {
		return nil, err
	}
	pctx, cancelar := context.WithTimeout(ctx, prazo)
	defer cancelar()
	r, err := http.NewRequestWithContext(pctx, http.MethodPost, c.base+rota, bytes.NewReader(b.Bytes()))
	if err != nil {
		return nil, err
	}
	// Sem GetBody o transporte não repete o pedido sozinho numa conexão reaproveitada que caiu.
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(CabecalhoVersao, strconv.Itoa(Versao))
	if c.componente != "" {
		r.Header.Set(CabecalhoComponente, c.componente)
	}
	apresentar(r, c.maquina)
	autorizar(r, token)
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, erroRede{c.indisponivel(op, escrita)}
		}
		return nil, erroRede{c.semResposta(semURL(err), escrita)}
	}
	defer res.Body.Close()
	dados, err := io.ReadAll(res.Body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, erroRede{c.semResposta(err, escrita)}
	}
	if res.StatusCode == http.StatusOK {
		if c.aoAvisarAPI != nil {
			if av, ok := lerAvisoAPI(c.endereco, res.Header); ok {
				c.aoAvisarAPI(av)
			}
		}
		return dados, nil
	}
	if e := erroDe(dados); e != nil {
		return nil, e
	}
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
		return nil, &output.Error{Code: "servidor_desatualizado", Cause: fmt.Sprintf("%s respondeu %d em %s: não é um orq servidor com esta API", c.endereco, res.StatusCode, rota),
			Recovery: "confira " + VarServidor + " e atualize o orq do servidor", Exit: output.ExitConflict}
	}
	return nil, c.semResposta(fmt.Errorf("resposta %d que não é do orq servidor", res.StatusCode), escrita)
}

// semURL tira do erro do net/http o "Post "…":", que repetiria o endereço interno do cliente.
func semURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// chamar executa um método da Central no servidor e preenche os destinos com os resultados.
func (c *Cliente) chamar(ctx context.Context, metodo string, destinos []any, args ...any) error {
	escrita := metodos[metodo]
	rota := RotaRPC + metodo
	if c.somenteLeitura {
		if escrita || !PermitePreflight(metodo) {
			return &output.Error{
				Code:     "operacao_nao_permitida_em_leitura",
				Cause:    fmt.Sprintf("o método %s não é permitido no cliente somente leitura do pré-voo", metodo),
				Recovery: "use apenas consultas de leitura no pré-voo",
				Exit:     output.ExitConflict,
			}
		}
		rota = RotaPreflightRPC + metodo
	}
	if args == nil {
		args = []any{}
	}
	dados, err := c.enviar(ctx, rota, pedido[any]{Args: args}, escrita, c.prazo)
	if err != nil {
		return err
	}
	var res struct {
		Result []json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(dados, &res); err != nil || len(res.Result) != len(destinos) {
		return c.semResposta(fmt.Errorf("resposta de %s que não se entende", metodo), escrita)
	}
	for i, d := range destinos {
		if err := json.Unmarshal(res.Result[i], d); err != nil {
			return c.semResposta(fmt.Errorf("resposta de %s que não se entende: %v", metodo, err), escrita)
		}
	}
	return nil
}

// PedidoAcompanhamentoHTTP é o corpo de POST /api/v1/acompanhamento/eventos.
type PedidoAcompanhamentoHTTP struct {
	Coord    *central.Coordenador                 `json:"coord,omitempty"`
	Pedido   central.PedidoConsultaAcompanhamento `json:"pedido"`
	EsperaMS int64                                `json:"espera_ms,omitempty"`
}

// EsperarAcompanhamento abre uma espera longa (limitada a EsperaMaxima) na rota dedicada de
// acompanhamento orientado a eventos (API v19+).
func (c *Cliente) EsperarAcompanhamento(ctx context.Context, coord *central.Coordenador, req central.PedidoConsultaAcompanhamento, espera time.Duration) (central.RespostaAcompanhamento, error) {
	if espera <= 0 || espera > EsperaMaxima {
		espera = EsperaMaxima
	}
	prazo := espera + c.prazo
	dados, err := c.enviar(ctx, RotaAcompanhamento, PedidoAcompanhamentoHTTP{
		Coord:    coord,
		Pedido:   req,
		EsperaMS: espera.Milliseconds(),
	}, false, prazo)
	if err != nil {
		return central.RespostaAcompanhamento{}, err
	}
	var out central.RespostaAcompanhamento
	if err := json.Unmarshal(dados, &out); err != nil {
		return central.RespostaAcompanhamento{}, c.semResposta(fmt.Errorf("resposta de acompanhamento que não se entende: %v", err), false)
	}
	return out, nil
}
