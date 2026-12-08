package cli

import (
	"fmt"
	"io"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/spf13/cobra"
)

func (a *App) maquinaCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "maquina", Short: "Máquinas registradas: onde cada onda executa e se está online"}
	listar := &cobra.Command{
		Use:   "listar",
		Short: "Lista as máquinas que você vê (o Gerente vê as de todos)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			ms, err := st.ListarMaquinas(cmd.Context())
			if err != nil {
				return err
			}
			return a.emit(ms, func(w io.Writer) error {
				if len(ms) == 0 {
					_, err := fmt.Fprintln(w, "nenhuma máquina registrada: o orq daemon registra a dele ao subir")
					return err
				}
				for _, m := range ms {
					if err := textoMaquina(w, m); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	var id int64
	renomear := &cobra.Command{
		Use:   "renomear <nome> [--id N]",
		Short: "Troca o nome desta máquina (ou, com --id, de outra sua)",
		Long: `Troca o nome de uma máquina sua. Sem --id, a desta máquina, que precisa já estar registrada
(o orq daemon a registra com o hostname ao subir). Duas máquinas suas não têm o mesmo nome.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			m, err := st.RenomearMaquina(cmd.Context(), id, args[0])
			if err != nil {
				return err
			}
			return a.emit(m, func(w io.Writer) error { return textoMaquina(w, m) })
		},
	}
	renomear.Flags().Int64Var(&id, "id", 0, "id da máquina (orq maquina listar); sem ele, esta")
	cmd.AddCommand(listar, renomear)
	return cmd
}

func estadoMaquina(m central.Maquina) string {
	if m.Online {
		return "online"
	}
	if m.MotivoOffline != nil && *m.MotivoOffline == central.MotivoOfflineAPIDesatualizada {
		if m.APICliente != nil && m.APIServidor != nil {
			return fmt.Sprintf("offline · API v%d ≠ v%d", *m.APICliente, *m.APIServidor)
		}
		return "offline · API desatualizada"
	}
	return "offline"
}

func textoMaquina(w io.Writer, m central.Maquina) error {
	visto := "nunca"
	if m.UltimoHeartbeat != nil {
		visto = hora.DataHoraRFC(*m.UltimoHeartbeat)
	}
	estado := estadoMaquina(m)
	if !m.Online && m.MotivoOffline != nil && *m.MotivoOffline == central.MotivoOfflineTimeout {
		estado = "offline (timeout)"
	}
	esta := ""
	if m.Esta {
		esta = "  (esta máquina)"
	}
	_, err := fmt.Fprintf(w, "%d  %s  %s  último heartbeat %s  de %s%s\n", m.ID, q(m.Nome), estado, visto, q(m.Dono.Nome), esta)
	return err
}
