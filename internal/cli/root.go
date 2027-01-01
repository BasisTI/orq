// Package cli monta a árvore de comandos do orq.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/retomar"
	orqrt "github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/web"
	"github.com/BasisTI/orq/internal/worker"
	"github.com/spf13/cobra"
)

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

	// Os testes do doctor trocam: a raiz do /proc (padrão /proc), a conferência do daemon e a
	// URL base da API do GitHub (padrão https://api.github.com).
	procRaiz             string
	confirmarDaemon      func(dir, pid string) error
	githubAPIURL         string
	herdrRetomar         retomar.Herdr
	intervaloPendAbrir   time.Duration
	intervaloOndaEsperar time.Duration
	consultarMREsperar   func(ctx context.Context, url string) (string, error)
	lerPSEsperar         func(ctx context.Context) (string, error)
	servicoWorker        *worker.Servico

	ran         bool
	output      string
	flagCoord   string
	st          *api.Cliente
	componente  string
	nowAvisoAPI func() time.Time
	avisoAPI    *limitadorAvisoAPI
	modoWorker  bool
}

var errUsage = errors.New("uso incorreto")

// errCodigoSaida permite devolver um código de saída específico sem reescrever erro em stderr
// quando o comando já emitiu resultado estruturado em stdout (ex.: preflight com --operacao).
type errCodigoSaida struct{ code int }

func (e errCodigoSaida) Error() string { return fmt.Sprintf("exit %d", e.code) }

func (a *App) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "orq",
		Short:         "Central de US do orquestrador: coordenadores, ondas, US, MRs e pendências",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			// Flags lidas: daqui em diante o erro vem do comando, não do cobra.
			a.ran = true
			if cmd.Name() == "daemon" {
				a.componente = central.ComponenteDaemon
			} else {
				a.componente = central.ComponenteCLI
			}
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
		Short: "Mostra a versão do orq e a API suportada",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := versaoAtual()
			return a.emit(info, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, formatarVersaoTexto(info))
				return err
			})
		},
	})
	root.AddCommand(a.coordCmd(), a.ondaCmd(), a.usCmd(), a.mrCmd(), a.ciCmd(), a.specCmd(), a.pendCmd(), a.msgCmd(), a.snapshotCmd(), a.diarioCmd(), a.metricasCmd(), a.consumoCmd(), a.atualizarCmd(), a.daemonCmd(), a.tuiCmd(), a.focarCmd(), a.centralCmd(), a.doctorCmd(), a.runtimeCmd(), a.workerCmd(), a.pluginCmd(), a.limparCmd(), a.recursosCmd(), a.reservaCmd(), a.despachoCmd(), a.aliasCmd(), a.relatorioCmd(), a.upgradeCmd(), a.servidorCmd(), a.loginCmd(), a.logoutCmd(), a.maquinaCmd())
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
	a.modoWorker = ehInvocacaoWorker(args)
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

func ehInvocacaoWorker(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if strings.HasPrefix(arg, "-") {
			// Pula o valor das flags globais do root que recebem argumento separado.
			if arg == "--output" || arg == "--coord" {
				i++
			}
			continue
		}
		return arg == "worker"
	}
	return false
}

// finish escreve err no stderr e devolve o código de saída, nunca 0.
// Para o grupo `orq worker *`, erros de parsing/uso também seguem o envelope JSON em stdout (S5).
func (a *App) finish(err error) int {
	var cs errCodigoSaida
	if errors.As(err, &cs) {
		return cs.code
	}
	if a.modoWorker {
		msg := err.Error()
		if after, ok := strings.CutPrefix(msg, errUsage.Error()+": "); ok {
			msg = after
		}
		env := worker.Envelope{
			OK:        false,
			Sinal:     "uso",
			Resumo:    msg,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Dados:     map[string]any{},
			Avisos:    []string{},
			Erro: &worker.ErroDetalhes{
				Codigo:   "uso",
				Mensagem: msg,
				Dica:     "rode `orq worker --help`",
			},
		}
		_ = env.EscreverJSON(a.Out)
		return worker.ExitUso
	}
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
	comp := a.componente
	if comp == "" {
		comp = central.ComponenteCLI
	}
	if a.avisoAPI == nil {
		a.avisoAPI = novoLimitadorAvisoAPI(a.Env, comp, a.Err, a.nowAvisoAPI)
	}
	c, err := credencial.Cliente(a.Env, endereco, api.Opcoes{Componente: comp, AoAvisarAPI: a.avisoAPI.Avisar})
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

func (a *App) resolucao() (central.Resolucao, error) {
	r := central.Resolucao{Flag: a.flagCoord, EnvCoord: a.Env("ORQ_COORD")}
	if r.Flag != "" || r.EnvCoord != "" {
		return r, nil
	}
	hcTerm := strings.TrimSpace(a.Env("HC_TERMINAL_ID"))
	herdrPane := strings.TrimSpace(a.Env("HERDR_PANE_ID"))
	if hcTerm != "" && herdrPane != "" {
		return central.Resolucao{}, &output.Error{
			Code:     "sessao_ambigua",
			Cause:    fmt.Sprintf("variáveis conflitantes no ambiente: HC_TERMINAL_ID=%q e HERDR_PANE_ID=%q simultâneos", hcTerm, herdrPane),
			Recovery: "limpe a variável herdada do outro runtime ou passe --coord explicitamente",
			Exit:     output.ExitUsage,
		}
	}
	if hcTerm != "" {
		r.EnvPane = hcTerm
		r.EnvRuntime = central.RuntimeHerdrCore
		r.EnvCanal = strings.TrimSpace(a.Env("HC_SESSION"))
		if cid := strings.TrimSpace(a.Env("ORQ_CORE_ID")); cid != "" {
			r.EnvCoreID = cid
		} else {
			ferr := enriquecer.Ferramentas{Env: a.Env, Timeout: 2 * time.Second}
			if _, errHC := ferr.Caminho("hc"); errHC == nil {
				ctxInfo, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				hc := &orqrt.HerdrCore{Ferramentas: ferr, Sessao: r.EnvCanal}
				if info, err := hc.CoreInfo(ctxInfo); err == nil && strings.TrimSpace(info.CoreID) != "" {
					r.EnvCoreID = strings.TrimSpace(info.CoreID)
				}
			}
		}
		return r, nil
	}
	r.EnvPane = herdrPane
	return r, nil
}

// coordAtual exige o coordenador corrente.
func (a *App) coordAtual(ctx context.Context, st api.Central) (central.Coordenador, error) {
	r, err := a.resolucao()
	if err != nil {
		return central.Coordenador{}, err
	}
	return st.ResolverCoord(ctx, r)
}

// coordOpcional resolve o coordenador quando dá. Nome pedido (--coord ou $ORQ_COORD) que não
// existe é erro; pane sem coordenador registrado só quer dizer que não há coordenador corrente.
func (a *App) coordOpcional(ctx context.Context, st api.Central) (*central.Coordenador, error) {
	r, err := a.resolucao()
	if err != nil {
		return nil, err
	}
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
