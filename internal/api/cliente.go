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
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Opcoes ajusta o cliente.
type Opcoes struct {
	// Cabecalho e Usuario identificam quem fala num socket Unix, onde o servidor exige o
	// cabeçalho do usuário; vazios usam X-Orq-User e o usuário do sistema.
	Cabecalho, Usuario string
	// Prazo de uma chamada; zero usa 45 s (acima da espera pela trava de escrita no servidor).
	Prazo time.Duration
}

const prazoPadrao = 45 * time.Second

// Cliente fala com um orq servidor.
type Cliente struct {
	base      string
	endereco  string // o ORQ_SERVIDOR_URL, para as mensagens
	cabecalho string
	usuario   string
	prazo     time.Duration
	http      *http.Client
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
	c := &Cliente{endereco: endereco, cabecalho: o.Cabecalho, usuario: o.Usuario, prazo: o.Prazo}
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
		if c.cabecalho == "" {
			c.cabecalho = "X-Orq-User"
		}
		if c.usuario == "" {
			c.usuario = "local"
			if u, err := user.Current(); err == nil && u.Username != "" {
				c.usuario = u.Username
			}
		}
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
		// Os cabeçalhos de usuário são do socket Unix.
		c.cabecalho = ""
		c.base = u.Scheme + "://" + u.Host
	}
	c.http = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
	URL    string               `json:"url,omitempty"`
	Versao string               `json:"versao"`
	Commit string               `json:"commit,omitempty"`
	API    int                  `json:"api"`
	Schema int                  `json:"schema"`
	Banco  central.EstadoVersao `json:"banco"`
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
	if c.cabecalho != "" {
		r.Header.Set(c.cabecalho, c.usuario)
	}
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		return i, c.indisponivel(semURL(err), false)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&i) != nil || i.Versao == "" {
		return InfoServidor{}, c.indisponivel(fmt.Errorf("resposta %d de %s que não é de um orq servidor", res.StatusCode, RotaVersao), false)
	}
	i.URL = c.endereco
	return i, nil
}

// enviar faz um POST e devolve o corpo de uma resposta 200; o resto vira output.Error.
func (c *Cliente) enviar(ctx context.Context, rota string, corpo any, escrita bool, prazo time.Duration) ([]byte, error) {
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
	if c.cabecalho != "" {
		r.Header.Set(c.cabecalho, c.usuario)
	}
	res, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, c.indisponivel(op, escrita)
		}
		return nil, c.semResposta(semURL(err), escrita)
	}
	defer res.Body.Close()
	dados, err := io.ReadAll(res.Body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.semResposta(err, escrita)
	}
	if res.StatusCode == http.StatusOK {
		return dados, nil
	}
	var e struct {
		Error *erroFio `json:"error"`
	}
	if json.Unmarshal(dados, &e) == nil && e.Error != nil && e.Error.Code != "" {
		saida := e.Error.Exit
		if saida == 0 {
			saida = output.ExitUnexpected
		}
		return nil, &output.Error{Code: e.Error.Code, Cause: e.Error.Cause, Recovery: e.Error.Recovery, Exit: saida}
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
	if args == nil {
		args = []any{}
	}
	dados, err := c.enviar(ctx, RotaRPC+metodo, pedido[any]{Args: args}, escrita, c.prazo)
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
