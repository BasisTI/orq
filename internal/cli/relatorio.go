package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/relatorio"
	"github.com/spf13/cobra"
)

func (a *App) relatorioCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "relatorio",
		Short: "Valida relatórios estruturais de entrega de workers",
	}
	cmd.AddCommand(a.relatorioValidarCmd())
	return cmd
}

func (a *App) relatorioValidarCmd() *cobra.Command {
	var arquivo, sha, pr, repo string
	var rodada int
	var inicioEpoch int64

	cmd := &cobra.Command{
		Use:   "validar --arquivo <caminho>",
		Short: "Valida relatório de entrega por rodada, SHA, PR canônica, versão, completude e data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := relatorio.Opcoes{
				Arquivo:     arquivo,
				SHA:         sha,
				Rodada:      rodada,
				PR:          pr,
				PRInformada: cmd.Flags().Changed("pr"),
				Repo:        repo,
				InicioEpoch: inicioEpoch,
			}
			res, rc := relatorio.Validar(opts)
			if a.mode() == output.JSON {
				enc := json.NewEncoder(a.Out)
				enc.SetEscapeHTML(false)
				if err := enc.Encode(res); err != nil {
					return err
				}
			} else if err := a.emit(res, func(w io.Writer) error {
				extra := ""
				if res.Detalhe != "" {
					extra += " detalhe=" + q(res.Detalhe)
				}
				if res.SHAEncontrado != nil && *res.SHAEncontrado != "" {
					extra += " sha=" + *res.SHAEncontrado
				}
				if res.RodadaEncontrada != nil {
					extra += fmt.Sprintf(" rodada=%d", *res.RodadaEncontrada)
				}
				if res.VersaoEncontrada != nil {
					extra += fmt.Sprintf(" versao=%d", *res.VersaoEncontrada)
				}
				_, err := fmt.Fprintf(w, "relatorio valido=%v motivo=%s%s\n", res.Valido, res.Motivo, extra)
				return err
			}); err != nil {
				return err
			}
			if rc != 0 {
				return errCodigoSaida{code: rc}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&arquivo, "arquivo", "", "caminho do relatório (obrigatório)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA esperado da rodada (7 a 40 hex)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada esperada (>= 1)")
	cmd.Flags().StringVar(&pr, "pr", "", "PR/MR alvo (URL, [org/]repo#num ou [grupo/]repo!num)")
	cmd.Flags().StringVar(&repo, "repo", "", "repositório alvo (ex.: orq) para vincular SHA na tabela")
	cmd.Flags().Int64Var(&inicioEpoch, "inicio-epoch", 0, "epoch mínimo de modificação do relatório")
	return cmd
}
