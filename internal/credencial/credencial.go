// Package credencial é como uma máquina se identifica no orq servidor: o token de máquina do
// ambiente ou o login guardado pelo orq login, renovado sozinho. CLI, daemon, TUI e upgrade o
// usam. Nenhum erro daqui repete token.
package credencial

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// VarTokenMaquina é o token de máquina, gerado na web. Com ela definida, o login é ignorado.
const VarTokenMaquina = "ORQ_TOKEN_MAQUINA"

// Arquivo guarda o login no diretório de estado, com permissão 0600.
const Arquivo = "login.json"

const arquivoTrava = "login.lock"

// margem é a folga antes do vencimento: um token que venceria no meio do caminho é renovado antes.
const margem = 30 * time.Second

// Login é o conteúdo do arquivo.
type Login struct {
	// Servidor é o ORQ_SERVIDOR_URL em que o login foi feito: os tokens só vão a ele.
	Servidor     string          `json:"servidor"`
	Usuario      central.Usuario `json:"usuario"`
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	Vence        time.Time       `json:"vence"`
	// Invalido: o servidor recusou o refresh token; só um orq login novo resolve.
	Invalido bool `json:"invalido,omitempty"`
}

// Renovador troca o refresh token por tokens novos (o api.Cliente).
type Renovador interface {
	Renovar(ctx context.Context, refresh string) (api.Tokens, error)
}

// Credencial implementa api.Credencial. Lê o arquivo a cada chamada: um orq login em outro
// terminal vale para o daemon que já está no ar.
type Credencial struct {
	// Renovador é quem renova; sem ele o token vencido não se renova.
	Renovador Renovador

	env      func(string) string
	servidor string
	mu       sync.Mutex
}

// Nova é a credencial para o servidor no endereço dado.
func Nova(env func(string) string, servidor string) *Credencial {
	return &Credencial{env: env, servidor: normalizar(servidor)}
}

// CredencialSomenteLeitura lê ORQ_TOKEN_MAQUINA ou login.json sem jamais criar login.lock,
// acionar refresh token ou regravar login.json.
type CredencialSomenteLeitura struct {
	env      func(string) string
	servidor string
}

// NovaSomenteLeitura devolve uma credencial estritamente somente leitura para o servidor.
func NovaSomenteLeitura(env func(string) string, servidor string) *CredencialSomenteLeitura {
	return &CredencialSomenteLeitura{env: env, servidor: normalizar(servidor)}
}

// Token implementa api.Credencial sem qualquer efeito colateral em disco ou rede.
func (c *CredencialSomenteLeitura) Token(_ context.Context, recusado string) (string, error) {
	if t := DeMaquina(c.env); t != "" {
		if t == recusado {
			return "", nil
		}
		return t, nil
	}
	dir, err := central.DirPadrao(c.env)
	if err != nil {
		return "", err
	}
	l, ok, err := Ler(dir)
	if err != nil || !ok || l.Servidor != c.servidor {
		return "", err
	}
	if serve(l, recusado, 0) {
		return l.AccessToken, nil
	}
	return "", loginVencido()
}

func normalizar(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }

// DeMaquina é o token de máquina do ambiente, ou "".
func DeMaquina(env func(string) string) string { return strings.TrimSpace(env(VarTokenMaquina)) }

func loginVencido() error {
	return &output.Error{Code: "nao_autenticado", Cause: "o login desta máquina venceu ou foi revogado",
		Recovery: "rode orq login nesta máquina", Exit: output.ExitConflict}
}

// Token implementa api.Credencial.
func (c *Credencial) Token(ctx context.Context, recusado string) (string, error) {
	if t := DeMaquina(c.env); t != "" {
		return t, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	dir, err := central.DirPadrao(c.env)
	if err != nil {
		return "", err
	}
	l, ok, err := Ler(dir)
	if err != nil || !ok || l.Servidor != c.servidor {
		return "", err
	}
	if serve(l, recusado, margem) {
		return l.AccessToken, nil
	}
	soltar, err := travar(ctx, filepath.Join(dir, arquivoTrava))
	if err != nil {
		return "", err
	}
	defer soltar()
	// O refresh token é de um uso só: quem esperou a trava relê o que o outro gravou.
	l, ok, err = Ler(dir)
	if err != nil || !ok || l.Servidor != c.servidor {
		return "", err
	}
	if serve(l, recusado, margem) {
		return l.AccessToken, nil
	}
	if l.Invalido {
		// O token de acesso que ainda vale segue valendo até vencer.
		if serve(l, recusado, 0) {
			return l.AccessToken, nil
		}
		return "", loginVencido()
	}
	if c.Renovador == nil || l.RefreshToken == "" {
		if serve(l, recusado, 0) {
			return l.AccessToken, nil
		}
		return "", loginVencido()
	}
	t, err := c.Renovador.Renovar(ctx, l.RefreshToken)
	if err != nil {
		if output.AsError(err).Code == "nao_autenticado" {
			l.Invalido = true
			if errGravar := escrever(dir, l); errGravar != nil {
				return "", errGravar
			}
			if serve(l, recusado, 0) {
				return l.AccessToken, nil
			}
			return "", loginVencido()
		}
		if serve(l, recusado, 0) {
			return l.AccessToken, nil
		}
		return "", err
	}
	if t.RefreshToken == "" {
		t.RefreshToken = l.RefreshToken
	}
	if err := escrever(dir, doTokens(c.servidor, t)); err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

// serve diz se o token de acesso guardado ainda pode ser usado, com a folga pedida.
func serve(l Login, recusado string, folga time.Duration) bool {
	return l.AccessToken != "" && l.AccessToken != recusado && time.Now().Add(folga).Before(l.Vence)
}

// Ler devolve o login guardado em dir; ok é false se não há.
func Ler(dir string) (Login, bool, error) {
	var l Login
	caminho := filepath.Join(dir, Arquivo)
	b, err := os.ReadFile(caminho)
	if errors.Is(err, os.ErrNotExist) {
		return l, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	if err != nil {
		return Login{}, false, &output.Error{Code: "login_ilegivel", Cause: "não consegui ler " + caminho, Recovery: "rode orq logout e orq login", Exit: output.ExitUnexpected}
	}
	return l, true, nil
}

func doTokens(servidor string, t api.Tokens) Login {
	return Login{Servidor: normalizar(servidor), Usuario: t.Usuario, AccessToken: t.AccessToken, RefreshToken: t.RefreshToken,
		Vence: time.Now().Add(time.Duration(t.ValidadeS) * time.Second).UTC()}
}

// Gravar guarda o login feito no servidor. Espera a renovação em andamento, que senão gravaria
// por cima dele.
func Gravar(dir, servidor string, t api.Tokens) error {
	soltar, err := travar(context.Background(), filepath.Join(dir, arquivoTrava))
	if err != nil {
		return err
	}
	defer soltar()
	return escrever(dir, doTokens(servidor, t))
}

// escrever troca o arquivo de uma vez, já com 0600.
func escrever(dir string, l Login) (err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+Arquivo+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(b)
	}
	if errFechar := f.Close(); err == nil {
		err = errFechar
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, Arquivo))
}

// Apagar remove o login guardado; havia diz se existia.
func Apagar(dir string) (havia bool, err error) {
	// Espera a renovação em andamento: ela recriaria o login depois do logout.
	soltar, err := travar(context.Background(), filepath.Join(dir, arquivoTrava))
	if err != nil {
		return false, err
	}
	defer soltar()
	err = os.Remove(filepath.Join(dir, Arquivo))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
