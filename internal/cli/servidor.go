package cli

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/web"
	"github.com/spf13/cobra"
)

// escutaServidor é onde o orq servidor escuta sem --escuta nem ORQ_SERVIDOR_ESCUTA.
const escutaServidor = "127.0.0.1:8377"

func (a *App) servidorCmd() *cobra.Command {
	var escuta, cabecalho string
	padrao := a.Env("ORQ_SERVIDOR_ESCUTA")
	if padrao == "" {
		padrao = escutaServidor
	}
	cmd := &cobra.Command{
		Use:   "servidor [--escuta 127.0.0.1:8377] [--cabecalho X-Orq-User]",
		Short: "Sobe a Central num servidor só: a web, a página pública das specs e a API, sobre o Postgres",
		Long: `Roda em primeiro plano até SIGTERM ou SIGINT, sobre o PostgreSQL de ORQ_DATABASE_URL (aplica as
migrations pendentes ao abrir). Num endereço só atende:

  - a Central pela web (pendências, ondas, specs);
  - a página pública das specs, GET /s/<código>, sem usuário;
  - a API que a CLI, o daemon e o TUI usam (ORQ_SERVIDOR_URL): POST /api/v1/rpc/<Método>, a espera
    longa do daemon em /api/v1/daemon/acoes, e GET /api/v1/saude (sem usuário), /api/v1/versao e
    /api/v1/snapshot. Enquanto não há token, ela não autentica ninguém: um proxy na frente do
    socket não deve repassar /api/.

Enquanto não há login próprio, só escuta no loopback: --escuta 127.0.0.1:<porta> (também
ORQ_SERVIDOR_ESCUTA), para uso local, em que quem responde é "local"; ou --escuta unix:<caminho>
(unix: usa $XDG_RUNTIME_DIR/orq/web.sock), atrás de um proxy que autentica e manda o usuário no
cabeçalho --cabecalho. Fora do loopback ele recusa subir.

Não consulta Herdr, forjas nem Taiga, e não avisa coordenadores: isso é do orq daemon, na máquina
de quem usa, que mantém com este servidor uma conexão de saída.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, parar := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer parar()
			// A escuta vem antes do banco: endereço recusado ou porta ocupada não podem deixar uma
			// migration para trás.
			esc, err := web.Abrir(escuta, a.Env)
			if err != nil {
				return err
			}
			defer func() { _ = esc.Close() }()
			st, err := a.banco(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			if err := st.ConferirEscrita(ctx); err != nil {
				return err
			}
			logw := func(format string, args ...any) {
				fmt.Fprintf(a.Err, "%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
			}
			v := currentVersion()
			u := &web.Unificado{
				Central: &web.Servidor{St: st, Unix: esc.Unix, CabecalhoUsuario: cabecalho, Porta: esc.Porta, Log: logw,
					API: &web.InfoAPI{Versao: v, Commit: currentCommit(v)}},
				Publico: &web.Publico{Fonte: st, Log: logw},
			}
			logw("servidor: escutando em %s", esc.Descricao)
			return u.Servir(ctx, esc.Listener)
		},
	}
	cmd.Flags().StringVar(&escuta, "escuta", padrao, "endereço: 127.0.0.1:<porta> ou unix:<caminho> (unix: usa $XDG_RUNTIME_DIR/orq/web.sock)")
	cmd.Flags().StringVar(&cabecalho, "cabecalho", a.Env("ORQ_WEB_CABECALHO"), "cabeçalho com o usuário que o proxy autenticou, aceito só no socket Unix (padrão X-Orq-User)")
	return cmd
}
