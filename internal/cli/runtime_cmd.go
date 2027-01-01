package cli

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/spf13/cobra"
)

// runtimeCmd expõe o subcomando `orq runtime receptor`, usado no bootstrap de workers
// (via terminal.run) e disponível para coordenadores no Herdr Desktop (B4 / A1 / A2).
func (a *App) runtimeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Operações de runtime e receptor dedicado por instância (Herdr Desktop)",
	}
	var instanciaID, dirEstado, prefixoAck, hcAddress, tentativaID string
	var vinculoID int64
	receptorCmd := &cobra.Command{
		Use:   "receptor --instancia <id> [--vinculo <id>] [--dir-estado <dir>] -- <comando> [args...]",
		Short: "Inicia o receptor dedicado por instância sobre socket Unix exclusivo e encapsula o agente filho",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if instanciaID == "" {
				instanciaID = runtime.GerarInstanciaID()
			}
			if dirEstado == "" {
				var err error
				dirEstado, err = central.DirPadrao(a.Env)
				if err != nil {
					return err
				}
			}
			papelRcp := runtime.PapelReceptorCoordenador
			if strings.TrimSpace(tentativaID) != "" {
				papelRcp = runtime.PapelReceptorWorker
			}
			op := runtime.OpcoesReceptorProcesso{
				InstanciaID:        instanciaID,
				VinculoInstanciaID: vinculoID,
				DirEstado:          dirEstado,
				Argv:               args,
				Stdin:              a.In,
				Stdout:             a.Out,
				Stderr:             a.Err,
				PrefixoAck:         prefixoAck,
				ExigirOciosoHC:     papelRcp == runtime.PapelReceptorWorker,
				Ctx:                cmd.Context(),
			}
			if end := strings.TrimSpace(hcAddress); end != "" {
				obs := &runtime.HerdrCore{
					Ferramentas: enriquecer.Ferramentas{Env: a.Env, Timeout: 5 * time.Second},
					Sessao:      strings.TrimSpace(a.Env("HC_SESSION")),
					DirEstado:   dirEstado,
				}
				op.EnderecoHC = end
				op.ObservadorHC = obs
			}
			sink, err := runtime.IniciarSinkProcesso(op)
			if err != nil {
				return err
			}
			rcp := &runtime.Receptor{
				InstanciaID:        instanciaID,
				VinculoInstanciaID: vinculoID,
				Papel:              papelRcp,
				TentativaID:        strings.TrimSpace(tentativaID),
				DirEstado:          dirEstado,
				Sink:               sink,
			}
			if cid, addr, pid, cms, okHC := sink.BaselineHC(); okHC {
				rcp.CoreID = cid
				rcp.EnderecoHC = addr
				rcp.TerminalPID = pid
				rcp.TerminalCreatedMs = cms
			}
			if err := rcp.Iniciar(); err != nil {
				_ = sink.Fechar()
				return err
			}
			fmt.Fprintf(a.Err, "orq runtime receptor ativo: instancia=%s socket=%s pid_filho=%d\n", instanciaID, rcp.SocketPath, sink.PID())

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			winchCh := make(chan os.Signal, 4)
			signal.Notify(winchCh, syscall.SIGWINCH)
			defer signal.Stop(winchCh)
			go func() {
				for {
					select {
					case <-ctx.Done():
						return
					case <-winchCh:
						sink.SincronizarTamanhoPTY()
					}
				}
			}()
			done := make(chan error, 1)
			go func() { done <- sink.Aguardar() }()
			var errSaida error
			select {
			case <-ctx.Done():
			case errSaida = <-done:
			}
			// B4 R6: conclui conexões/recibos/respostas JSON em voo antes de encerrar o sink/CLI.
			_ = rcp.Fechar()
			_ = sink.Fechar()
			return errSaida
		},
	}
	receptorCmd.Flags().StringVar(&instanciaID, "instancia", "", "identificador único da instância do receptor (padrão: gerado)")
	receptorCmd.Flags().Int64Var(&vinculoID, "vinculo", 0, "vinculo_instancia_id autorizado")
	receptorCmd.Flags().StringVar(&tentativaID, "tentativa-id", "", "orq.tentativa_id esperado (validado na sonda viva de coerência)")
	receptorCmd.Flags().StringVar(&dirEstado, "dir-estado", "", "diretório de estado do orq (padrão: ORQ_STATE_DIR)")
	receptorCmd.Flags().StringVar(&prefixoAck, "prefixo-ack", "", "prefixo de linha em stdout seguido da chave exata da operação para confirmar recebimento (sem prefixo, confirma por saída efetiva pós-escrita ou observador hc)")
	receptorCmd.Flags().StringVar(&hcAddress, "hc-address", strings.TrimSpace(a.Env("HC_TERMINAL_ID")), "endereço do terminal no hc para observador de consumo pós-escrita (padrão: $HC_TERMINAL_ID)")
	cmd.AddCommand(receptorCmd)
	return cmd
}
