package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	orqrt "github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/worker"
	"github.com/spf13/cobra"
)

// workerCmd expõe o grupo `orq worker <verbo>` (US #192), abstraindo os runtimes
// `herdr` TUI e `hc` (`herdr-core`/`herdr-app`) com saída padrão em JSON (uma linha
// em stdout) e códigos de saída 0..6.
func (a *App) workerCmd() *cobra.Command {
	var flagBackend string
	var flagOnda int64

	cmd := &cobra.Command{
		Use:   "worker",
		Short: "Controla workers de agentes abstraindo herdr TUI e hc/herdr-app",
	}
	cmd.PersistentFlags().StringVar(&flagBackend, "backend", "", "override explícito do backend (herdr ou hc)")
	cmd.PersistentFlags().Int64Var(&flagOnda, "onda", 0, "id opcional da onda para registro e consulta na Central")

	emitir := func(res worker.Resultado) error {
		_ = res.Envelope.EscreverJSON(a.Out)
		if res.ExitCode == worker.ExitOK {
			return nil
		}
		return errCodigoSaida{code: res.ExitCode}
	}

	erroUsoWorker := func(msg, dica string) error {
		return emitir(worker.Resultado{
			Envelope: worker.Envelope{
				OK:        false,
				Sinal:     "uso",
				Resumo:    msg,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
				Dados:     map[string]any{},
				Avisos:    []string{},
				Erro: &worker.ErroDetalhes{
					Codigo:   "uso",
					Mensagem: msg,
					Dica:     dica,
				},
			},
			ExitCode: worker.ExitUso,
		})
	}

	// 1. orq worker abrir <nome>
	var (
		harness, modelo, esforco, papel, usRef, aliasNome, familia string
		rodada                                                     int
		cwd, rotulo, tab, timeoutAbrir                             string
		envsAbrir                                                  []string
		exigirLayout                                               bool
	)
	abrirCmd := &cobra.Command{
		Use:   "abrir <nome> [flags] [-- <args...>]",
		Short: "Cria terminal/pane, inicia o harness e registra o worker na Central",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			var pos, harnessArgs []string
			if dash >= 0 {
				pos = args[:dash]
				harnessArgs = args[dash:]
			} else {
				pos = args
			}
			if len(pos) < 1 {
				return erroUsoWorker("nome do worker obrigatório", "use: orq worker abrir <nome> [flags] [-- <args...>]")
			}
			if len(pos) > 1 {
				return erroUsoWorker("argumentos extras antes de --; passe argumentos do harness após --", "use: orq worker abrir <nome> [flags] -- <args...>")
			}
			envMap, err := parseParesKV(envsAbrir, "--env")
			if err != nil {
				return erroUsoWorker(err.Error(), "use --env CHAVE=VALOR")
			}
			dur, err := worker.ParseTimeout(timeoutAbrir, 30*time.Second)
			if err != nil {
				return erroUsoWorker(err.Error(), "use --timeout 30000 ou --timeout 30s")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Abrir(cmd.Context(), flagBackend, worker.OpcoesAbrir{
				Nome:         pos[0],
				Harness:      harness,
				Modelo:       modelo,
				Esforco:      esforco,
				Papel:        papel,
				Alias:        aliasNome,
				Familia:      familia,
				Onda:         flagOnda,
				US:           usRef,
				Rodada:       rodada,
				Cwd:          cwd,
				Env:          envMap,
				Rotulo:       rotulo,
				Tab:          tab,
				Timeout:      dur,
				ExigirLayout: exigirLayout,
				Args:         harnessArgs,
			})
			return emitir(res)
		},
	}
	abrirCmd.Flags().StringVar(&harness, "harness", "", "harness a iniciar (claude, codex, agy, ...)")
	abrirCmd.Flags().StringVar(&modelo, "modelo", "", "modelo do agente para observabilidade")
	abrirCmd.Flags().StringVar(&esforco, "esforco", "", "nível de esforço do modelo para observabilidade")
	abrirCmd.Flags().StringVar(&papel, "papel", "", "papel do worker (implementacao, revisao, planejamento, ...)")
	abrirCmd.Flags().StringVar(&usRef, "us", "", "referência da US (ex.: TG-192)")
	abrirCmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada")
	abrirCmd.Flags().StringVar(&aliasNome, "alias", "", "alias selecionado para o worker")
	abrirCmd.Flags().StringVar(&familia, "familia", "", "família do modelo (inferida se omitida)")
	abrirCmd.Flags().StringVar(&cwd, "cwd", "", "diretório de trabalho do worker")
	abrirCmd.Flags().StringArrayVar(&envsAbrir, "env", nil, "variável de ambiente K=V (repetível)")
	abrirCmd.Flags().StringVar(&rotulo, "rotulo", "", "rótulo visual do worker")
	abrirCmd.Flags().StringVar(&tab, "tab", "", "aba/tab desejada (best-effort no hc sem herdr-app)")
	abrirCmd.Flags().StringVar(&timeoutAbrir, "timeout", "", "tempo máximo de inicialização (ms ou duração Go)")
	abrirCmd.Flags().BoolVar(&exigirLayout, "exigir-layout", false, "falha se o layout visual (herdr-app) não puder ser aplicado")

	// 2. orq worker enviar <nome> [<texto>]
	var (
		arquivoEnviar, timeoutEnviar, sessaoEnviar string
		esperarTurno                               bool
	)
	enviarCmd := &cobra.Command{
		Use:   "enviar <nome> [<texto>]",
		Short: "Envia prompt ao worker com semântica idempotente-segura",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 {
				return erroUsoWorker("nome do worker obrigatório", "use: orq worker enviar <nome> [<texto>|--arquivo <path>]")
			}
			nome := args[0]
			var texto string
			if len(args) > 1 {
				texto = strings.Join(args[1:], " ")
			}
			if strings.TrimSpace(arquivoEnviar) != "" {
				if strings.TrimSpace(texto) != "" {
					return erroUsoWorker("informe <texto> ou --arquivo, não ambos", "remova um dos dois")
				}
				b, err := os.ReadFile(strings.TrimSpace(arquivoEnviar))
				if err != nil {
					return erroUsoWorker(fmt.Sprintf("não foi possível ler --arquivo %q: %v", arquivoEnviar, err), "verifique o caminho do arquivo")
				}
				texto = string(b)
			}
			if strings.TrimSpace(texto) == "" {
				return erroUsoWorker("texto do prompt obrigatório", "passe <texto> ou --arquivo <caminho>")
			}
			dur, err := worker.ParseTimeout(timeoutEnviar, 30*time.Second)
			if err != nil {
				return erroUsoWorker(err.Error(), "use --timeout 30000 ou --timeout 30s")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Enviar(cmd.Context(), flagBackend, flagOnda, nome, worker.OpcoesEnviar{
				Texto:        texto,
				Timeout:      dur,
				Sessao:       sessaoEnviar,
				EsperarTurno: esperarTurno,
			})
			return emitir(res)
		},
	}
	enviarCmd.Flags().StringVar(&arquivoEnviar, "arquivo", "", "arquivo contendo o texto do prompt")
	enviarCmd.Flags().StringVar(&timeoutEnviar, "timeout", "", "tempo máximo de envio/espera (ms ou duração Go)")
	enviarCmd.Flags().StringVar(&sessaoEnviar, "sessao", "", "sessão esperada (falha fechada se o backend não garantir atomicidade)")
	enviarCmd.Flags().BoolVar(&esperarTurno, "esperar-turno", false, "aguarda o fim do turno iniciado pelo envio")

	// 3. orq worker tecla <nome> <tecla...>
	var timeoutTecla string
	teclaCmd := &cobra.Command{
		Use:   "tecla <nome> <tecla...>",
		Short: "Envia teclas lógicas normalizadas ao worker",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return erroUsoWorker("nome do worker e ao menos uma tecla são obrigatórios", "use: orq worker tecla <nome> <tecla...>")
			}
			dur, err := worker.ParseTimeout(timeoutTecla, 10*time.Second)
			if err != nil {
				return erroUsoWorker(err.Error(), "use --timeout 10000 ou --timeout 10s")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Tecla(cmd.Context(), flagBackend, flagOnda, args[0], args[1:], dur)
			return emitir(res)
		},
	}
	teclaCmd.Flags().StringVar(&timeoutTecla, "timeout", "", "tempo máximo para envio de teclas (ms ou duração Go)")

	// 4. orq worker estado <nome>
	var comFilhos bool
	estadoCmd := &cobra.Command{
		Use:   "estado <nome>",
		Short: "Consulta o estado canônico, identidade nativa e filhos opcionais do worker",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return erroUsoWorker("informe exatamente o nome do worker", "use: orq worker estado <nome> [--filhos]")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Estado(cmd.Context(), flagBackend, flagOnda, args[0], comFilhos)
			return emitir(res)
		},
	}
	estadoCmd.Flags().BoolVar(&comFilhos, "filhos", false, "inclui processos filhos ativos no terminal/pane")

	// 5. orq worker ler <nome>
	var fonteLer string
	var linhasLer int
	lerCmd := &cobra.Command{
		Use:   "ler <nome>",
		Short: "Lê a tela visível ou histórico recente do worker",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return erroUsoWorker("informe exatamente o nome do worker", "use: orq worker ler <nome> [--fonte visivel|recente] [--linhas N]")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Ler(cmd.Context(), flagBackend, flagOnda, args[0], worker.OpcoesLer{
				Fonte:  fonteLer,
				Linhas: linhasLer,
			})
			return emitir(res)
		},
	}
	lerCmd.Flags().StringVar(&fonteLer, "fonte", "visivel", "origem da leitura: visivel ou recente")
	lerCmd.Flags().IntVar(&linhasLer, "linhas", 0, "número de linhas acima da tela em --fonte recente (padrão 120)")

	// 6. orq worker renomear <nome>
	var rotuloRen string
	var labelsRen []string
	renomearCmd := &cobra.Command{
		Use:   "renomear <nome>",
		Short: "Atualiza o rótulo e/ou labels do worker",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return erroUsoWorker("informe exatamente o nome do worker", "use: orq worker renomear <nome> [--rotulo txt] [--label K=V]")
			}
			labelMap, err := parseParesKV(labelsRen, "--label")
			if err != nil {
				return erroUsoWorker(err.Error(), "use --label CHAVE=VALOR")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Renomear(cmd.Context(), flagBackend, flagOnda, args[0], worker.OpcoesRenomear{
				Rotulo: rotuloRen,
				Labels: labelMap,
			})
			return emitir(res)
		},
	}
	renomearCmd.Flags().StringVar(&rotuloRen, "rotulo", "", "novo rótulo do worker")
	renomearCmd.Flags().StringArrayVar(&labelsRen, "label", nil, "label K=V (repetível)")

	// 7. orq worker fechar <nome>
	var forcarFechar bool
	fecharCmd := &cobra.Command{
		Use:   "fechar <nome>",
		Short: "Encerra e remove o worker (recusa se working/blocked sem --forcar)",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return erroUsoWorker("informe exatamente o nome do worker", "use: orq worker fechar <nome> [--forcar]")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Fechar(cmd.Context(), flagBackend, flagOnda, args[0], forcarFechar)
			return emitir(res)
		},
	}
	fecharCmd.Flags().BoolVar(&forcarFechar, "forcar", false, "encerra mesmo se o worker estiver working ou blocked")

	// 8. orq worker listar
	listarCmd := &cobra.Command{
		Use:   "listar",
		Short: "Lista workers ativos no backend resolvido",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return erroUsoWorker("listar não aceita argumentos posicionais", "use: orq worker listar [--onda <id>]")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Listar(cmd.Context(), flagBackend, flagOnda)
			return emitir(res)
		},
	}

	// 9. orq worker capacidades
	capacidadesCmd := &cobra.Command{
		Use:   "capacidades",
		Short: "Inspeciona o backend resolvido, origem, versão e capacidades",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return erroUsoWorker("capacidades não aceita argumentos posicionais", "use: orq worker capacidades")
			}
			svc := a.novoServicoWorker(cmd.Context())
			res := svc.Capacidades(cmd.Context(), flagBackend, flagOnda)
			return emitir(res)
		},
	}

	cmd.AddCommand(abrirCmd, enviarCmd, teclaCmd, estadoCmd, lerCmd, renomearCmd, fecharCmd, listarCmd, capacidadesCmd)
	return cmd
}

// novoServicoWorker instancia o serviço `worker.Servico` com os adaptadores reais (ou injetados
// em testes) e cliente opcional da Central (nunca bloqueia quando offline ou sem URL).
func (a *App) novoServicoWorker(ctx context.Context) *worker.Servico {
	if a.servicoWorker != nil {
		return a.servicoWorker
	}
	ferr := enriquecer.Ferramentas{Env: a.Env, Timeout: 30 * time.Second}
	hcCore := &orqrt.HerdrCore{
		Ferramentas: ferr,
		Sessao:      strings.TrimSpace(a.Env("HC_SESSION")),
	}
	var st worker.ConsultaCentral
	if strings.TrimSpace(a.Env("ORQ_SERVIDOR_URL")) != "" {
		if cli, err := a.store(ctx); err == nil {
			st = cli
		}
	}
	return &worker.Servico{
		Env:   a.Env,
		Store: st,
		Backends: map[string]worker.Backend{
			worker.BackendHC: &worker.BackendHCAdapter{
				Core:        hcCore,
				Ferramentas: ferr,
				ProcRaiz:    a.procRaiz,
			},
			worker.BackendHerdr: &worker.BackendHerdrAdapter{
				Ferramentas: ferr,
				ProcRaiz:    a.procRaiz,
			},
		},
	}
}

func parseParesKV(itens []string, flagNome string) (map[string]string, error) {
	if len(itens) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(itens))
	for _, raw := range itens {
		k, v, ok := strings.Cut(raw, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%s %q inválido: esperado formato K=V", flagNome, raw)
		}
		out[k] = v
	}
	return out, nil
}
