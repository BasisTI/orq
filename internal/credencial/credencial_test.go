package credencial

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

const servidor = "https://orq.exemplo"

// renovadorFalso entrega tokens numerados e conta as chamadas.
type renovadorFalso struct {
	mu     sync.Mutex
	n      int
	usados []string
	erro   error
}

func (f *renovadorFalso) Renovar(_ context.Context, refresh string) (api.Tokens, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.erro != nil {
		f.n++
		return api.Tokens{}, f.erro
	}
	f.n++
	f.usados = append(f.usados, refresh)
	time.Sleep(20 * time.Millisecond)
	s := strconv.Itoa(f.n)
	return api.Tokens{AccessToken: "acesso-" + s, RefreshToken: "refresh-" + s, ValidadeS: 300, Usuario: central.Usuario{ID: "sub-ana", Nome: "Ana"}}, nil
}

func ambiente(t *testing.T) (map[string]string, func(string) string) {
	t.Helper()
	m := map[string]string{"ORQ_STATE_DIR": t.TempDir()}
	return m, func(k string) string { return m[k] }
}

func gravar(t *testing.T, dir string, validade time.Duration) {
	t.Helper()
	err := Gravar(dir, servidor, api.Tokens{AccessToken: "acesso-0", RefreshToken: "refresh-0", ValidadeS: int(validade / time.Second), Usuario: central.Usuario{ID: "sub-ana", Nome: "Ana"}})
	if err != nil {
		t.Fatal(err)
	}
}

func pega(t *testing.T, c *Credencial, recusado string) string {
	t.Helper()
	tk, err := c.Token(context.Background(), recusado)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestSemLoginNaoHaToken(t *testing.T) {
	_, env := ambiente(t)
	f := &renovadorFalso{}
	c := Nova(env, servidor)
	c.Renovador = f
	if tk := pega(t, c, ""); tk != "" || f.n != 0 {
		t.Fatalf("token %q, renovações %d", tk, f.n)
	}
}

func TestTokenDeMaquinaVemAntesDoLogin(t *testing.T) {
	m, env := ambiente(t)
	gravar(t, m["ORQ_STATE_DIR"], time.Hour)
	m[VarTokenMaquina] = " orqm_abc \n"
	f := &renovadorFalso{}
	c := Nova(env, servidor)
	c.Renovador = f
	for _, recusado := range []string{"", "orqm_abc"} {
		if tk := pega(t, c, recusado); tk != "orqm_abc" {
			t.Fatalf("token = %q", tk)
		}
	}
	if f.n != 0 {
		t.Fatal("renovou com token de máquina")
	}
}

func TestRenovaVencidoEGuardaORefreshNovo(t *testing.T) {
	m, env := ambiente(t)
	dir := m["ORQ_STATE_DIR"]
	gravar(t, dir, time.Hour)
	f := &renovadorFalso{}
	c := Nova(env, servidor+"/")
	c.Renovador = f
	if tk := pega(t, c, ""); tk != "acesso-0" || f.n != 0 {
		t.Fatalf("válido: %q, %d", tk, f.n)
	}
	// Dentro da margem: renova antes de vencer.
	gravar(t, dir, 10*time.Second)
	if tk := pega(t, c, ""); tk != "acesso-1" {
		t.Fatalf("na margem: %q", tk)
	}
	st, err := os.Stat(filepath.Join(dir, Arquivo))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("arquivo: %v %v", st, err)
	}
	// Outro processo lê o que foi renovado.
	outro := Nova(env, servidor)
	outro.Renovador = f
	if tk := pega(t, outro, ""); tk != "acesso-1" || f.n != 1 {
		t.Fatalf("outro processo: %q, %d", tk, f.n)
	}
	// Recusado pelo servidor: renova com o refresh rotacionado.
	if tk := pega(t, c, "acesso-1"); tk != "acesso-2" || f.usados[1] != "refresh-1" {
		t.Fatalf("recusado: %q %v", tk, f.usados)
	}
	// Quem teve recusado um token que outro processo já trocou usa o novo, sem renovar.
	if tk := pega(t, outro, "acesso-1"); tk != "acesso-2" || f.n != 2 {
		t.Fatalf("recusado antigo: %q, %d", tk, f.n)
	}
}

func TestLoginNaoVaiAOutroServidor(t *testing.T) {
	m, env := ambiente(t)
	gravar(t, m["ORQ_STATE_DIR"], time.Second)
	f := &renovadorFalso{}
	c := Nova(env, "https://outro.exemplo")
	c.Renovador = f
	if tk := pega(t, c, ""); tk != "" || f.n != 0 {
		t.Fatalf("outro servidor: %q, %d", tk, f.n)
	}
}

func TestRefreshInvalidoNaoEhRepetido(t *testing.T) {
	m, env := ambiente(t)
	dir := m["ORQ_STATE_DIR"]
	gravar(t, dir, -time.Second)
	f := &renovadorFalso{erro: &output.Error{Code: "nao_autenticado", Cause: "o token não vale", Exit: output.ExitConflict}}
	c := Nova(env, servidor)
	c.Renovador = f
	for range 3 {
		_, err := c.Token(context.Background(), "")
		e := output.AsError(err)
		if err == nil || e.Code != "nao_autenticado" || !strings.Contains(e.Recovery, "orq login") {
			t.Fatalf("erro = %v", err)
		}
		if strings.Contains(err.Error()+e.Recovery, "refresh-0") {
			t.Fatal("o erro repete o token")
		}
	}
	if f.n != 1 {
		t.Fatalf("%d renovações", f.n)
	}
	// Um login novo volta a valer.
	f.erro = nil
	gravar(t, dir, time.Hour)
	if tk := pega(t, c, ""); tk != "acesso-0" {
		t.Fatalf("depois do login: %q", tk)
	}
}

func TestServidorForaDoArNaoInvalidaOLogin(t *testing.T) {
	m, env := ambiente(t)
	dir := m["ORQ_STATE_DIR"]
	gravar(t, dir, 20*time.Second) // na margem, ainda não vencido
	fora := &output.Error{Code: "servidor_indisponivel", Cause: "fora", Exit: output.ExitUnexpected}
	f := &renovadorFalso{erro: fora}
	c := Nova(env, servidor)
	c.Renovador = f
	if tk := pega(t, c, ""); tk != "acesso-0" {
		t.Fatalf("ainda válido: %q", tk)
	}
	if _, err := c.Token(context.Background(), "acesso-0"); !errors.Is(err, fora) {
		t.Fatalf("recusado e fora do ar: %v", err)
	}
	f.erro = nil
	if tk := pega(t, c, "acesso-0"); !strings.HasPrefix(tk, "acesso-") || tk == "acesso-0" {
		t.Fatalf("de volta: %q", tk)
	}
}

func TestRenovacoesSimultaneasRenovamUmaVez(t *testing.T) {
	m, env := ambiente(t)
	gravar(t, m["ORQ_STATE_DIR"], time.Second)
	f := &renovadorFalso{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := Nova(env, servidor)
			c.Renovador = f
			if tk, err := c.Token(context.Background(), ""); err != nil || tk != "acesso-1" {
				t.Errorf("%q %v", tk, err)
			}
		}()
	}
	wg.Wait()
	if f.n != 1 {
		t.Fatalf("%d renovações", f.n)
	}
}

func TestApagar(t *testing.T) {
	m, env := ambiente(t)
	dir := m["ORQ_STATE_DIR"]
	if havia, err := Apagar(dir); havia || err != nil {
		t.Fatalf("sem login: %v %v", havia, err)
	}
	gravar(t, dir, time.Hour)
	if havia, err := Apagar(dir); !havia || err != nil {
		t.Fatalf("com login: %v %v", havia, err)
	}
	c := Nova(env, servidor)
	if tk := pega(t, c, ""); tk != "" {
		t.Fatal("sobrou token")
	}
}

// renovadorPreso segura a renovação até o teste soltar: o login e o logout chegam no meio dela.
type renovadorPreso struct {
	entrou, solta chan struct{}
	erro          error
}

func (r *renovadorPreso) Renovar(context.Context, string) (api.Tokens, error) {
	close(r.entrou)
	<-r.solta
	return api.Tokens{AccessToken: "da-renovacao", RefreshToken: "r", ValidadeS: 300}, r.erro
}

func TestLoginELogoutNaoSaoDesfeitosPorRenovacaoEmAndamento(t *testing.T) {
	recusa := &output.Error{Code: "nao_autenticado", Cause: "não vale", Exit: output.ExitConflict}
	for nome, c := range map[string]struct {
		erro   error
		logout bool
		quer   string
	}{
		"login durante renovação recusada": {erro: recusa, quer: "login-novo"},
		"login durante renovação":          {quer: "login-novo"},
		"logout durante renovação":         {logout: true},
	} {
		t.Run(nome, func(t *testing.T) {
			m, env := ambiente(t)
			dir := m["ORQ_STATE_DIR"]
			gravar(t, dir, -time.Second)
			r := &renovadorPreso{entrou: make(chan struct{}), solta: make(chan struct{}), erro: c.erro}
			daemon := Nova(env, servidor)
			daemon.Renovador = r
			renovou := make(chan struct{})
			go func() {
				defer close(renovou)
				_, _ = daemon.Token(context.Background(), "")
			}()
			<-r.entrou
			pessoa := make(chan error, 1)
			go func() {
				if c.logout {
					_, err := Apagar(dir)
					pessoa <- err
					return
				}
				pessoa <- Gravar(dir, servidor, api.Tokens{AccessToken: "login-novo", RefreshToken: "novo", ValidadeS: 300})
			}()
			time.Sleep(100 * time.Millisecond)
			close(r.solta)
			<-renovou
			if err := <-pessoa; err != nil {
				t.Fatal(err)
			}
			l, ok, err := Ler(dir)
			if err != nil || ok == c.logout || l.AccessToken != c.quer || l.Invalido {
				t.Fatalf("ficou %+v (há=%v) %v", l, ok, err)
			}
		})
	}
}
