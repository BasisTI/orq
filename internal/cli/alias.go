package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/alias"
	"github.com/spf13/cobra"
)

func (a *App) aliasCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "alias",
		Short: "Seleciona, emite e valida contratos JSON de alias a partir de orquestrador.toml",
	}
	cmd.AddCommand(a.aliasSelecionarCmd(), a.aliasValidarCmd())
	return cmd
}

func (a *App) aliasSelecionarCmd() *cobra.Command {
	var (
		configPath        string
		localConfigPath   string
		politica          string
		papel             string
		complexidade      string
		risco             string
		onda              string
		projeto           string
		us                string
		rodada            int
		base              string
		sha               string
		shaEsperado       string
		escopoAutorizacao string
		executorAliases   []string
		executorModelos   []string
		executorFamilias  []string
		escolhaAvulsa     string
		excecaoAutorizada bool
		autorizados       string
		indisponiveis     []string
		cotasEsgotadas    []string
		agora             string
		revisorAtivo      string
		modeloEfetivoPane string
		saidaPath         string
	)

	cmd := &cobra.Command{
		Use:   "selecionar",
		Short: "Seleciona alias e emite o contrato JSON de execução",
		Long: "Lê orquestrador.toml (e opcionalmente orquestrador.local.toml), aplica separação de famílias, " +
			"regras de complexidade/risco (incluindo recorrencia-tecnica), janelas reavaliar_em e conferência do modelo efetivo no pane.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := alias.OpcoesSelecionar{
				ConfigPath:        configPath,
				LocalConfigPath:   localConfigPath,
				Papel:             papel,
				Complexidade:      complexidade,
				Risco:             risco,
				ExecutorAliases:   executorAliases,
				ExecutorModelos:   executorModelos,
				ExecutorFamilias:  executorFamilias,
				ExcecaoAutorizada: excecaoAutorizada,
				Indisponiveis:     indisponiveis,
				CotasEsgotadas:    cotasEsgotadas,
				SaidaPath:         saidaPath,
			}
			f := cmd.Flags()
			if f.Changed("politica") {
				opts.Politica = &politica
			}
			if f.Changed("onda") {
				opts.Onda = &onda
			}
			if f.Changed("projeto") {
				opts.Projeto = &projeto
			}
			if f.Changed("us") {
				opts.US = &us
			}
			if f.Changed("rodada") {
				opts.Rodada = &rodada
			}
			if f.Changed("base") {
				opts.Base = &base
			}
			if f.Changed("sha") {
				opts.SHA = &sha
			}
			if f.Changed("sha-esperado") {
				opts.SHAEsperado = &shaEsperado
			}
			if f.Changed("escopo-autorizacao") {
				opts.EscopoAutorizacao = &escopoAutorizacao
			}
			if f.Changed("escolha-avulsa") {
				opts.EscolhaAvulsa = &escolhaAvulsa
			}
			if f.Changed("autorizados") {
				opts.Autorizados = &autorizados
			}
			if f.Changed("agora") {
				opts.Agora = &agora
			}
			if f.Changed("revisor-ativo") {
				opts.RevisorAtivo = &revisorAtivo
			}
			if f.Changed("modelo-efetivo-pane") {
				opts.ModeloEfetivoPane = &modeloEfetivoPane
			}

			resp, rc := alias.Selecionar(opts)
			if err := a.emit(resp, func(w io.Writer) error { return textoAliasResultado(w, resp) }); err != nil {
				return err
			}
			if rc != 0 {
				return errCodigoSaida{code: rc}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&configPath, "config", "", "caminho para orquestrador.toml")
	cmd.Flags().StringVar(&localConfigPath, "local-config", "", "caminho opcional para orquestrador.local.toml")
	cmd.Flags().StringVar(&politica, "politica", "", "identificador da política de seleção")
	cmd.Flags().StringVar(&papel, "papel", "", "papel a resolver: implementacao, revisao ou planejamento")
	cmd.Flags().StringVar(&complexidade, "complexidade", "*", "complexidade (ex.: alta, *)")
	cmd.Flags().StringVar(&risco, "risco", "*", "risco (ex.: alto, recorrencia-tecnica, *)")
	cmd.Flags().StringVar(&onda, "onda", "", "identificador da onda")
	cmd.Flags().StringVar(&projeto, "projeto", "", "chave do projeto")
	cmd.Flags().StringVar(&us, "us", "", "identificador da US (ex.: TG-141)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada (>= 1)")
	cmd.Flags().StringVar(&base, "base", "", "branch base (ex.: main, develop)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA do commit quando disponível (7..40 hex)")
	cmd.Flags().StringVar(&shaEsperado, "sha-esperado", "", "SHA esperado/anterior; se diferir de --sha, bloqueia com sha_alterado (rc 6)")
	cmd.Flags().StringVar(&escopoAutorizacao, "escopo-autorizacao", "", "descrição curta não sensível do escopo de autorização do despacho")
	cmd.Flags().StringArrayVar(&executorAliases, "executor-alias", nil, "alias de quem implementou o delta (repetível)")
	cmd.Flags().StringArrayVar(&executorModelos, "executor-modelo", nil, "modelo efetivo de quem implementou o delta (repetível)")
	cmd.Flags().StringArrayVar(&executorFamilias, "executor-familia", nil, "família explícita de quem implementou o delta (repetível)")
	cmd.Flags().StringVar(&escolhaAvulsa, "escolha-avulsa", "", "alias escolhido explicitamente para esta rodada")
	cmd.Flags().BoolVar(&excecaoAutorizada, "excecao-autorizada", false, "autorização explícita da pessoa para exceção de mesma família nesta US")
	cmd.Flags().StringVar(&autorizados, "autorizados", "", "lista separada por vírgula de aliases autorizados na onda")
	cmd.Flags().StringArrayVar(&indisponiveis, "indisponivel", nil, "alias indisponível no formato alias[=motivo][@reavaliar_em] (repetível)")
	cmd.Flags().StringArrayVar(&cotasEsgotadas, "cota-esgotada", nil, "grupo de cota esgotada no formato grupo[=reavaliar_em] (repetível)")
	cmd.Flags().StringVar(&agora, "agora", "", "timestamp ISO-8601 atual para reavaliar janelas de cota")
	cmd.Flags().StringVar(&revisorAtivo, "revisor-ativo", "", "alias do revisor já ativo na story")
	cmd.Flags().StringVar(&modeloEfetivoPane, "modelo-efetivo-pane", "", "modelo efetivo observado no pane antes do envio do prompt")
	cmd.Flags().StringVar(&saidaPath, "saida", "", "caminho de arquivo opcional para gravar o contrato JSON atomicamente")
	return cmd
}

func (a *App) aliasValidarCmd() *cobra.Command {
	var (
		contratoPath      string
		configPath        string
		localConfigPath   string
		politica          string
		sha               string
		base              string
		modeloEfetivoPane string
	)

	cmd := &cobra.Command{
		Use:   "validar [contrato.json]",
		Short: "Valida um contrato JSON de execução já gerado",
		Long: "Valida a estrutura, versão, campos proibidos, separação de famílias e opcionalmente confere " +
			"--sha, --base, --config (+ --local-config) e --modelo-efetivo-pane.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			caminho := strings.TrimSpace(contratoPath)
			if len(args) == 1 {
				argPath := strings.TrimSpace(args[0])
				if caminho != "" && argPath != "" && caminho != argPath {
					resp := map[string]any{"status": "erro_uso", "erro": "informe o contrato por argumento posicional ou por --contrato, não ambos diferentes"}
					if err := a.emit(resp, func(w io.Writer) error { return textoAliasResultado(w, resp) }); err != nil {
						return err
					}
					return errCodigoSaida{code: alias.ExitUsoOuConfig}
				}
				if caminho == "" {
					caminho = argPath
				}
			}
			if caminho == "" {
				resp := map[string]any{"status": "erro_uso", "erro": "informe o caminho do contrato (argumento posicional ou --contrato)"}
				if err := a.emit(resp, func(w io.Writer) error { return textoAliasResultado(w, resp) }); err != nil {
					return err
				}
				return errCodigoSaida{code: alias.ExitUsoOuConfig}
			}

			opts := alias.OpcoesValidar{
				ContratoPath:    caminho,
				ConfigPath:      configPath,
				LocalConfigPath: localConfigPath,
			}
			f := cmd.Flags()
			if f.Changed("politica") {
				opts.Politica = &politica
			}
			if f.Changed("sha") {
				opts.SHA = &sha
			}
			if f.Changed("base") {
				opts.Base = &base
			}
			if f.Changed("modelo-efetivo-pane") {
				opts.ModeloEfetivoPane = &modeloEfetivoPane
			}

			resp, rc := alias.ValidarContrato(opts)
			if err := a.emit(resp, func(w io.Writer) error { return textoAliasResultado(w, resp) }); err != nil {
				return err
			}
			if rc != 0 {
				return errCodigoSaida{code: rc}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&contratoPath, "contrato", "", "caminho do contrato JSON a validar")
	cmd.Flags().StringVar(&configPath, "config", "", "caminho opcional para orquestrador.toml")
	cmd.Flags().StringVar(&localConfigPath, "local-config", "", "caminho opcional para orquestrador.local.toml")
	cmd.Flags().StringVar(&politica, "politica", "", "identificador da política de seleção")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA atual esperado para conferência")
	cmd.Flags().StringVar(&base, "base", "", "branch base atual esperada para conferência")
	cmd.Flags().StringVar(&modeloEfetivoPane, "modelo-efetivo-pane", "", "modelo efetivo observado no pane antes do envio")
	return cmd
}

func textoAliasResultado(w io.Writer, resp map[string]any) error {
	status, _ := resp["status"].(string)
	acao, _ := resp["acao"].(string)
	cab := fmt.Sprintf("status: %s", status)
	if acao != "" {
		cab += fmt.Sprintf(" · acao: %s", acao)
	}
	if _, err := fmt.Fprintln(w, cab); err != nil {
		return err
	}
	if esc, ok := resp["escolhido"].(map[string]any); ok && esc != nil {
		_, err := fmt.Fprintf(w, "escolhido: %v (%v · %v · familia=%v)\n",
			esc["alias"], esc["harness"], esc["modelo"], esc["familia"])
		if err != nil {
			return err
		}
	}
	if obs, ok := resp["observado"].(map[string]any); ok && obs != nil {
		if conf, _ := obs["conferido"].(bool); conf {
			_, err := fmt.Fprintf(w, "observado: modelo=%v familia=%v divergencia=%v\n",
				obs["modelo"], obs["familia"], obs["divergencia"])
			if err != nil {
				return err
			}
		}
	}
	if motivo, ok := resp["motivo"].(string); ok && motivo != "" {
		if _, err := fmt.Fprintf(w, "motivo: %s\n", motivo); err != nil {
			return err
		}
	}
	if erro, ok := resp["erro"].(string); ok && erro != "" {
		if _, err := fmt.Fprintf(w, "erro: %s\n", erro); err != nil {
			return err
		}
	}
	if reav, ok := resp["proximo_reavaliar_em"].(string); ok && reav != "" {
		if _, err := fmt.Fprintf(w, "proximo_reavaliar_em: %s\n", reav); err != nil {
			return err
		}
	}
	return nil
}
