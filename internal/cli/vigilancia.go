package cli

import (
	"fmt"
	"io"

	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) vigilanciaCmd() *cobra.Command {
	var filtro string
	cmd := &cobra.Command{Use: "vigilancia <id>", Short: "Mostra o acompanhamento por US sem iniciar trabalho", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id, err := ondaID(args[0])
		if err != nil {
			return err
		}
		var u *refs.US
		if filtro != "" {
			v, err := refs.ParseUS(filtro)
			if err != nil || v.Projeto == "" {
				return &output.Error{Code: "uso", Cause: "use --us projeto/ref", Exit: output.ExitUsage}
			}
			u = &v
		}
		ctx := cmd.Context()
		st, err := a.store(ctx)
		if err != nil {
			return err
		}
		linhas, err := st.ConsultarVigilancia(ctx, id, u)
		if err != nil {
			return err
		}
		return a.emit(linhas, func(w io.Writer) error {
			for _, d := range linhas {
				if _, err := fmt.Fprintf(w, "Onda #%d (%s) %s ciclo %d R%d %s — %s (%s) | ocorrência %d\n  Coordenador %s | %s em %s (idade %ds) | desde %s (%ds) | amostra %s | cobertura %s\n  %s\n", d.Onda, d.Coordenador, d.US, d.Ciclo, d.Rodada, d.Papel, d.Situacao, d.Motivo, d.Ocorrencia, d.Pane, d.Evidencia, hora.DataHoraRFC(d.Fato), d.Idade, hora.DataHoraRFC(d.Desde), d.Duracao, hora.DataHoraRFC(d.Ultima), hora.DataHoraRFC(d.Cobertura), d.Acao); err != nil {
					return err
				}
				for _, p := range d.Entregas {
					if _, err := fmt.Fprintf(w, "  %s %s v%d\n", p.PR, p.SHA, p.Versao); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}}
	cmd.Flags().StringVar(&filtro, "us", "", "filtrar por projeto/ref")
	return cmd
}
