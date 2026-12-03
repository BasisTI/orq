// Package cli monta a árvore de comandos do orq.
package cli

import (
	"context"
	"errors"
	"fmt"
	"github.com/BasisTI/orq/internal/api"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
	"github.com/BasisTI/orq/internal/web"
	"github.com/spf13/cobra"
)

// Version é definida no build com -ldflags "-X github.com/BasisTI/orq/internal/cli.Version=...".
var Version = "dev"

// Commit é o commit completo do build, definido com -ldflags "-X github.com/BasisTI/orq/internal/cli.Commit=...".
// Sem ele, vale o vcs.revision do go build ou o commit que a versão carrega (go install @ref).
var Commit = ""

// App carrega a E/S e o ambiente do processo, para os comandos serem testáveis.
type App struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	Env    func(string) string
	OutTTY bool

	// envProcesso e arquivoEnv são o que compõe Env: o ambiente do processo e as chaves do
	// orq.env. Só o doctor os separa; nil quando a App não nasceu de Main.
	envProcesso func(string) string
	arquivoEnv  map[string]string

	// Os testes do doctor trocam: a raiz do /proc (padrão /proc) e a conferência do daemon.
	procRaiz        string
	confirmarDaemon func(dir, pid string) error

	ran       bool
	output    string
	flagCoord string
	st        *api.Cliente
}

var errUsage = errors.New("uso incorreto")

func (a *App) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "orq",
		Short:         "Central de US do orquestrador: coordenadores, ondas, US, MRs e pendências",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			// Flags lidas: daqui em diante o erro vem do comando, não do cobra.
			a.ran = true
			_, err := output.DetectMode(a.output, a.OutTTY)
			return err
		},
	}
	root.PersistentFlags().StringVar(&a.output, "output", "", "formato da saída: json ou text (padrão: text num terminal, json fora dele)")
	root.PersistentFlags().StringVar(&a.flagCoord, "coord", "", "coordenador corrente (padrão: $ORQ_COORD ou o registrado em $HERDR_PANE_ID)")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return fmt.Errorf("%w: %v", errUsage, err)
	})
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Mostra a versão do orq",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			v := currentVersion()
			info := versaoInfo{Versao: v, Commit: currentCommit(v), Schema: central.Schema(), API: api.Versao}
			return a.emit(info, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, "orq "+v)
				return err
			})
		},
	})
	root.AddCommand(a.coordCmd(), a.ondaCmd(), a.usCmd(), a.mrCmd(), a.specCmd(), a.pendCmd(), a.msgCmd(), a.snapshotCmd(), a.diarioCmd(), a.atualizarCmd(), a.daemonCmd(), a.tuiCmd(), a.focarCmd(), a.centralCmd(), a.pluginCmd(), a.limparCmd(), a.recursosCmd(), a.upgradeCmd(), a.servidorCmd(), a.loginCmd(), a.logoutCmd(), a.maquinaCmd())
	return root
}

// Main roda a CLI e devolve o código de saída.
func Main(args []string, in io.Reader, out, errOut io.Writer, env func(string) string, outTTY bool) int {
	comArquivo, arquivo := ambientePlugin(env)
	a := &App{In: in, Out: out, Err: errOut, Env: comArquivo, OutTTY: outTTY, envProcesso: env, arquivoEnv: arquivo}
	return a.Run(args)
}

// Run executa args e devolve o código de saída.
func (a *App) Run(args []string) int {
	root := a.root()
	root.SetArgs(args)
	root.SetIn(a.In)
	root.SetOut(a.Out)
	root.SetErr(a.Err)
	err := root.Execute()
	if a.st != nil {
		_ = a.st.Close()
	}
	if err == nil {
		return output.ExitOK
	}
	return a.finish(err)
}

// finish escreve err no stderr e devolve o código de saída, nunca 0.
func (a *App) finish(err error) int {
	mode, merr := output.DetectMode(a.output, a.OutTTY)
	if merr != nil {
		mode = output.Text
	}
	var e *output.Error
	switch {
	case errors.Is(err, errUsage) || !a.ran:
		e = &output.Error{Code: "uso", Cause: err.Error(), Recovery: "rode `orq --help`", Exit: output.ExitUsage}
	default:
		e = output.AsError(err)
	}
	if e.Exit == output.ExitOK {
		e.Exit = output.ExitUnexpected
	}
	_ = output.WriteError(a.Err, mode, e)
	return e.Exit
}

func (a *App) mode() output.Mode {
	m, _ := output.DetectMode(a.output, a.OutTTY)
	return m
}

// emit escreve v em JSON ou chama text, conforme o formato.
func (a *App) emit(v any, text func(w io.Writer) error) error {
	if a.mode() == output.JSON {
		return output.WriteJSON(a.Out, v)
	}
	return text(a.Out)
}

// store monta o cliente do orq servidor uma vez por execução. Nada vai à rede aqui: a primeira
// chamada é a que descobre se o servidor responde.
func (a *App) store(context.Context) (*api.Cliente, error) {
	if a.st != nil {
		return a.st, nil
	}
	endereco, err := a.enderecoServidor()
	if err != nil {
		return nil, err
	}
	c, err := credencial.Cliente(a.Env, endereco, api.Opcoes{})
	if err != nil {
		if endereco == "" {
			err = a.lembrarDoSQLite(err)
		}
		return nil, err
	}
	a.st = c
	return c, nil
}

// enderecoServidor é o ORQ_SERVIDOR_URL desta execução, com o unix: sem caminho resolvido para
// o socket padrão do orq servidor.
func (a *App) enderecoServidor() (string, error) {
	endereco := strings.TrimSpace(a.Env(api.VarServidor))
	if endereco != "unix:" {
		return endereco, nil
	}
	p, err := web.SocketPadrao(a.Env)
	if err != nil {
		return "", err
	}
	return "unix:" + p, nil
}

// ultimoComSQLite é o último commit do main em que o orq guardava o estado no central.db.
// Vai inteiro: o `herdr plugin install` busca o ref com git fetch, que recusa o SHA curto.
const ultimoComSQLite = "87ed6245d86223fc2e5b243a76fec280bd6e3e98"

// lembrarDoSQLite completa o erro de banco ou de servidor não configurado de quem tem um
// central.db: sem isso, quem atualiza e segue o recovery vê uma Central vazia e acha que perdeu os
// dados.
func (a *App) lembrarDoSQLite(err error) error {
	dir, derr := central.DirPadrao(a.Env)
	if derr != nil {
		return err
	}
	antigo := filepath.Join(dir, "central.db")
	if _, serr := os.Stat(antigo); serr != nil {
		return err
	}
	e := *output.AsError(err)
	voltar := "orq upgrade --ref " + ultimoComSQLite
	e.Cause += "; o " + antigo + " do orq anterior segue intacto, mas este orq não o lê, só o importa (orq servidor importar, US #125): para voltar, rode " + voltar
	e.Recovery = "para passar a Central do central.db ao orq servidor, siga a virada de docs/virada-cedagente.md; fora dela, volte com " + voltar + "; um orq servidor sobre um ORQ_DATABASE_URL novo, sem a importação, começa uma Central vazia"
	return &e
}

// banco abre o PostgreSQL da Central. Só o orq servidor o usa.
func (a *App) banco(ctx context.Context) (*central.Store, error) {
	url, err := central.URLBanco(a.Env)
	if err != nil {
		return nil, a.lembrarDoSQLite(err)
	}
	return central.Open(ctx, url)
}

func (a *App) resolucao() central.Resolucao {
	return central.Resolucao{Flag: a.flagCoord, EnvCoord: a.Env("ORQ_COORD"), EnvPane: a.Env("HERDR_PANE_ID")}
}

// coordAtual exige o coordenador corrente.
func (a *App) coordAtual(ctx context.Context, st api.Central) (central.Coordenador, error) {
	return st.ResolverCoord(ctx, a.resolucao())
}

// coordOpcional resolve o coordenador quando dá. Nome pedido (--coord ou $ORQ_COORD) que não
// existe é erro; pane sem coordenador registrado só quer dizer que não há coordenador corrente.
func (a *App) coordOpcional(ctx context.Context, st api.Central) (*central.Coordenador, error) {
	r := a.resolucao()
	c, err := st.ResolverCoord(ctx, r)
	if err == nil {
		return &c, nil
	}
	if r.Flag == "" && r.EnvCoord == "" && output.AsError(err).Code == "coord_nao_resolvido" {
		return nil, nil
	}
	return nil, err
}

func usoErr(format string, args ...any) error {
	return &output.Error{Code: "uso", Cause: fmt.Sprintf(format, args...), Exit: output.ExitUsage}
}

func usoDe(err error) error {
	return &output.Error{Code: "uso", Cause: err.Error(), Exit: output.ExitUsage}
}

// versaoInfo é a saída de orq version. O orq upgrade lê o commit para conferir se os binários
// estão na mesma versão e a API para saber se cada um fala com o orq servidor; o schema é o do
// banco que o orq servidor deste binário atende.
type versaoInfo struct {
	Versao string `json:"versao"`
	Commit string `json:"commit,omitempty"`
	Schema int    `json:"schema"`
	API    int    `json:"api"`
}

// currentCommit prefere o ldflags, depois o vcs.revision do go build e, por fim, o commit que
// a versão carrega (pseudo-versão do go install, git describe).
func currentCommit(versao string) string {
	if Commit != "" {
		return Commit
	}
	if info, ok := debug.ReadBuildInfo(); ok && info != nil {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value
			}
		}
	}
	return upgrade.CommitDe(versao)
}

// moduleVersion casa a versão de módulo que `go install …@versão` grava.
var moduleVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// currentVersion prefere o valor do ldflags; enquanto ele for "dev", usa a versão do módulo
// principal gravada no binário, sem o v inicial.
func currentVersion() string {
	info, ok := debug.ReadBuildInfo()
	if Version != "dev" || !ok || info == nil || !moduleVersion.MatchString(info.Main.Version) {
		return Version
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}
