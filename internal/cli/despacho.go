package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/spf13/cobra"
)

func (a *App) despachoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "despacho",
		Short: "Valida contrato de seleção e confere identidade e modelo real no despacho",
	}
	cmd.AddCommand(
		a.despachoValidarCmd(),
		a.despachoConferirCmd(),
		a.despachoPreflightCmd(),
		a.despachoPlanoCmd(),
		a.despachoExecutarCmd(),
		a.despachoTransicaoCmd(),
	)
	return cmd
}

func (a *App) lerContratoArquivo(caminho string) (central.ContratoDespacho, error) {
	caminho = strings.TrimSpace(caminho)
	if caminho == "" {
		return central.ContratoDespacho{}, usoErr("--contrato é obrigatório")
	}
	var dados []byte
	var err error
	if caminho == "-" {
		dados, err = io.ReadAll(a.In)
	} else {
		dados, err = os.ReadFile(caminho)
	}
	if err != nil {
		return central.ContratoDespacho{}, usoErr("não li o contrato %q: %v", caminho, err)
	}
	return central.ParseContratoDespacho(dados)
}

func (a *App) despachoValidarCmd() *cobra.Command {
	var caminho, onda, projeto, us, papel, sha, ateOnda, pr string
	var versao int
	var rodada int
	var reservaID int64
	var conferirCentral bool
	cmd := &cobra.Command{
		Use:   "validar --contrato <arquivo>",
		Short: "Valida o contrato de seleção antes de reservar vaga e despachar um agente",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.lerContratoArquivo(caminho)
			if err != nil {
				return err
			}
			alvo := central.AlvoDespacho{
				PRURL: pr, VersaoEntrega: versao,
				Onda:    onda,
				Projeto: projeto,
				US:      us,
				Papel:   papel,
				Rodada:  rodada,
				SHA:     sha,
				AteOnda: ateOnda,
			}
			if reservaID > 0 {
				st, err := a.store(cmd.Context())
				if err != nil {
					return err
				}
				coord, err := a.coordOpcional(cmd.Context(), st)
				if err != nil {
					return err
				}
				ctrl, err := st.RegistrarDespacho(cmd.Context(), coord, reservaID, c, alvo)
				if err != nil {
					return err
				}
				return a.emit(ctrl, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "contrato vinculado à reserva #%d: %s/%d %s r%d  %s/%s [%s]  escopo=%s\n",
						ctrl.ReservaID, ctrl.Projeto, ctrl.Ref, ctrl.Papel, ctrl.Rodada,
						ctrl.EsperadoHarness, ctrl.EsperadoModelo, ctrl.EsperadoFamilia, ctrl.Escopo)
					return err
				})
			}
			if conferirCentral {
				st, err := a.store(cmd.Context())
				if err != nil {
					return err
				}
				if err := st.ConferirEscrita(cmd.Context()); err != nil {
					return err
				}
				ondaStr := strings.TrimSpace(onda)
				if ondaStr == "" {
					ondaStr = strings.TrimSpace(c.Onda)
				}
				if id, perr := strconv.ParseInt(ondaStr, 10, 64); perr == nil && id > 0 && alvo.AteOnda == "" {
					o, err := st.VerOnda(cmd.Context(), id)
					if err != nil {
						return err
					}
					alvo.AteOnda = o.AutorizacaoAte
				}
			}
			res, err := central.ValidarContratoDespacho(c, alvo)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "contrato válido: %s/%s %s r%d  %s/%s [%s]  escopo=%s\n",
					res.Projeto, res.US, res.Papel, res.Rodada, res.Harness, res.Modelo, res.Familia, res.Escopo)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&caminho, "contrato", "", "caminho do JSON do contrato de seleção (ou - para stdin)")
	cmd.Flags().StringVar(&pr, "pr", "", "URL da PR a revisar")
	cmd.Flags().IntVar(&versao, "versao-entrega", 1, "versão da entrega a revisar")
	cmd.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva ativa para vincular e persistir o contrato na Central")
	cmd.Flags().StringVar(&onda, "onda", "", "onda esperada")
	cmd.Flags().StringVar(&projeto, "projeto", "", "projeto esperado")
	cmd.Flags().StringVar(&us, "us", "", "US esperada (TG-N ou projeto/N)")
	cmd.Flags().StringVar(&papel, "papel", "", "papel esperado (planejamento, implementacao, revisao)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada esperada")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA esperado")
	cmd.Flags().StringVar(&ateOnda, "ate", "", "autorização da onda (plano, mr-pronta, merge)")
	cmd.Flags().BoolVar(&conferirCentral, "conferir-central", false, "confere compatibilidade da API e autorização da onda na Central")
	return cmd
}

func (a *App) despachoConferirCmd() *cobra.Command {
	var caminho, pane, harness, modelo, esforco, familia string
	var reservaID int64
	cmd := &cobra.Command{
		Use:   "conferir --contrato <arquivo> --modelo <modelo>",
		Short: "Confere se a identidade e o modelo real observados batem com o contrato aprovado",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.lerContratoArquivo(caminho)
			if err != nil {
				return err
			}
			obs := central.IdentidadeObservada{
				PaneID:  pane,
				Harness: harness,
				Modelo:  modelo,
				Esforco: esforco,
				Familia: familia,
			}
			var res central.ResultadoConferenciaModelo
			if reservaID > 0 {
				st, err := a.store(cmd.Context())
				if err != nil {
					return err
				}
				coord, err := a.coordOpcional(cmd.Context(), st)
				if err != nil {
					return err
				}
				res, err = st.RegistrarConferenciaDespacho(cmd.Context(), coord, reservaID, c, obs)
				if err != nil {
					return err
				}
			} else {
				res, err = central.ConferirModeloObservado(c, obs)
				if err != nil {
					return err
				}
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "modelo conferido: %s [%s] (harness=%s)\n",
					res.ObservadoModelo, res.ObservadoFamilia, res.EsperadoHarness)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&caminho, "contrato", "", "caminho do JSON do contrato de seleção (ou - para stdin)")
	cmd.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva ativa para persistir conferência/divergência na Central")
	cmd.Flags().StringVar(&pane, "pane", "", "pane_id observado no Herdr")
	cmd.Flags().StringVar(&harness, "harness", "", "harness observado no agente")
	cmd.Flags().StringVar(&modelo, "modelo", "", "id do modelo real observado (obrigatório)")
	cmd.Flags().StringVar(&esforco, "esforco", "", "nível de esforço observado")
	cmd.Flags().StringVar(&familia, "familia", "", "família observada (padrão: derivada do --modelo)")
	return cmd
}
