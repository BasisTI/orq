package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/output"
	"github.com/spf13/cobra"
)

// esperarLogin é a pausa entre as perguntas pela aprovação; os testes a trocam.
var esperarLogin = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ResultadoLogin é a saída do orq login. Não leva token.
type ResultadoLogin struct {
	Servidor string          `json:"servidor"`
	Usuario  central.Usuario `json:"usuario"`
	Arquivo  string          `json:"arquivo"`
}

// ResultadoLogout é a saída do orq logout.
type ResultadoLogout struct {
	Saiu    bool   `json:"saiu"`
	Arquivo string `json:"arquivo"`
}

// visivel deixa o que veio do provedor numa linha só, sem caractere de controle.
func visivel(s string) string {
	return strings.Map(func(r rune) rune {
		if output.UnsafeRune(r) || r == '\n' || r == '\t' {
			return -1
		}
		return r
	}, s)
}

func (a *App) loginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Entra no orq servidor desta máquina pelo Keycloak (device flow)",
		Long: `Mostra um endereço e um código: abra o endereço em qualquer navegador, confira o código e aprove.
Depois disso a CLI, o daemon e o TUI desta máquina se identificam sozinhos e renovam o token sem
perguntar de novo. O login fica em login.json, no diretório de estado (ORQ_STATE_DIR), com
permissão 600, e só é enviado ao ORQ_SERVIDOR_URL em que foi feito.

Máquina sem ninguém para aprovar usa um token de máquina, gerado na web (Tokens de máquina) e
posto em ORQ_TOKEN_MAQUINA, que passa na frente do login.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, parar := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer parar()
			endereco, err := a.enderecoServidor()
			if err != nil {
				return err
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			dir, err := central.DirPadrao(a.Env)
			if err != nil {
				return err
			}
			if credencial.DeMaquina(a.Env) != "" {
				fmt.Fprintf(a.Err, "aviso: %s está definida e passa na frente deste login; remova-a para usá-lo\n", credencial.VarTokenMaquina)
			}
			t, err := a.aprovar(ctx, st)
			if err != nil {
				return err
			}
			if err := credencial.Gravar(dir, endereco, t); err != nil {
				return &output.Error{Code: "estado_indisponivel", Cause: "não consegui gravar o login: " + err.Error(), Recovery: "confira o diretório de estado (ORQ_STATE_DIR) e rode orq login de novo", Exit: output.ExitUnexpected}
			}
			r := ResultadoLogin{Servidor: endereco, Usuario: t.Usuario, Arquivo: filepath.Join(dir, credencial.Arquivo)}
			return a.emit(r, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "entrou como %s (%s) em %s\n", visivel(r.Usuario.Nome), visivel(r.Usuario.ID), r.Servidor)
				return err
			})
		},
	}
}

// aprovar conduz o device flow: mostra o endereço e o código e pergunta até a pessoa decidir. O
// device code não aparece em lugar nenhum.
func (a *App) aprovar(ctx context.Context, st *api.Cliente) (api.Tokens, error) {
	d, err := st.IniciarDispositivo(ctx)
	if err != nil {
		return api.Tokens{}, err
	}
	destino := d.URLCompleta
	if destino == "" {
		destino = d.URL
	}
	fmt.Fprintf(a.Err, "Para entrar, abra no navegador:\n  %s\ne confira o código: %s\n(ou abra %s e digite-o)\nEsperando a aprovação…\n",
		visivel(destino), visivel(d.UserCode), visivel(d.URL))
	intervalo := time.Duration(max(d.IntervaloS, 1)) * time.Second
	limite := time.Now().Add(time.Duration(max(d.ValidadeS, 60)) * time.Second)
	var ultimo error
	for time.Now().Before(limite) {
		if err := esperarLogin(ctx, intervalo); err != nil {
			return api.Tokens{}, &output.Error{Code: "login_interrompido", Cause: "o login foi interrompido antes da aprovação", Recovery: "rode orq login de novo", Exit: output.ExitUnexpected}
		}
		e, err := st.TokenDispositivo(ctx, d.DeviceCode)
		if err != nil {
			if !loginPassageiro(err) {
				return api.Tokens{}, err
			}
			ultimo = err
			continue
		}
		switch e.Estado {
		case api.LoginDevagar:
			intervalo += 5 * time.Second
		case api.LoginAprovado:
			if e.Tokens != nil && e.Tokens.AccessToken != "" {
				return *e.Tokens, nil
			}
		}
	}
	if ultimo != nil {
		return api.Tokens{}, ultimo
	}
	return api.Tokens{}, &output.Error{Code: "login_expirado", Cause: "o código de verificação venceu antes da aprovação", Recovery: "rode orq login de novo", Exit: output.ExitConflict}
}

// loginPassageiro: falha que não perde o device flow em andamento.
func loginPassageiro(err error) bool {
	switch output.AsError(err).Code {
	case "servidor_indisponivel", "servidor_sem_resposta", "provedor_indisponivel", "banco_indisponivel", "banco_ocupado":
		return true
	}
	return false
}

func (a *App) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Apaga o login desta máquina",
		Long: `Apaga o login.json do diretório de estado. Não encerra a sessão no Keycloak nem revoga token de
máquina: o primeiro é no console do Keycloak, o segundo na web (Tokens de máquina).`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			dir, err := central.DirPadrao(a.Env)
			if err != nil {
				return err
			}
			havia, err := credencial.Apagar(dir)
			if err != nil {
				return &output.Error{Code: "estado_indisponivel", Cause: "não consegui apagar o login: " + err.Error(), Recovery: "confira o diretório de estado (ORQ_STATE_DIR)", Exit: output.ExitUnexpected}
			}
			if credencial.DeMaquina(a.Env) != "" {
				fmt.Fprintf(a.Err, "aviso: %s segue definida e continua identificando esta máquina\n", credencial.VarTokenMaquina)
			}
			r := ResultadoLogout{Saiu: havia, Arquivo: filepath.Join(dir, credencial.Arquivo)}
			return a.emit(r, func(w io.Writer) error {
				msg := "login apagado desta máquina"
				if !havia {
					msg = "não havia login nesta máquina"
				}
				_, err := fmt.Fprintln(w, msg)
				return err
			})
		},
	}
}
