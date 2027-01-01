package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func canonicalizarWorktreeCLI(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if abs, err := filepath.Abs(v); err == nil {
		v = abs
	}
	if resolvido, err := filepath.EvalSymlinks(v); err == nil {
		return filepath.Clean(resolvido)
	}
	return filepath.Clean(v)
}

func (a *App) reservaCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "reserva", Short: "Reserva, renova e libera capacidade de despacho por máquina"}

	var usRef, classe, papel, ateReq, dono, chave, worktree string
	var ttl time.Duration
	var geracaoEsperada int64
	criar := &cobra.Command{
		Use:   "criar [<onda-id>] --classe <executor|revisor|build_pesado> --chave <idempotente>",
		Short: "Reserva capacidade na máquina da onda antes de lançar um agente",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			o, err := a.ondaArg(cmd, args)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, a.st)
			if err != nil {
				return err
			}
			var u *refs.US
			if strings.TrimSpace(usRef) != "" {
				parsed, err := refs.ParseUS(usRef)
				if err != nil {
					return usoDe(err)
				}
				u = &parsed
			}
			r, err := a.st.ReservarCapacidade(ctx, coord, central.PedidoReserva{
				OndaID:               o.ID,
				US:                   u,
				Classe:               classe,
				Papel:                papel,
				AutorizacaoRequerida: ateReq,
				Dono:                 dono,
				ChaveIdempotente:     chave,
				Worktree:             canonicalizarWorktreeCLI(worktree),
				TTLMS:                ttl.Milliseconds(),
				GeracaoEsperada:      geracaoEsperada,
			})
			if err != nil {
				return err
			}
			return a.emit(r, func(w io.Writer) error { return textoReserva(w, r) })
		},
	}
	criar.Flags().StringVar(&usRef, "us", "", "US alvo (omita para selecionar atomicamente a próxima elegível em wait)")
	criar.Flags().StringVar(&classe, "classe", central.ClasseExecutor, "classe de capacidade: executor, revisor ou build_pesado")
	criar.Flags().StringVar(&papel, "papel", "", "papel opcional (planejamento, implementacao, revisao) para validar contra --ate da onda")
	criar.Flags().StringVar(&ateReq, "ate", "", "autorização mínima exigida (plano, mr-pronta, merge)")
	criar.Flags().StringVar(&dono, "dono", "", "dono da reserva (padrão: coordenador corrente)")
	criar.Flags().StringVar(&chave, "chave", "", "chave idempotente da tentativa (obrigatória)")
	criar.Flags().StringVar(&worktree, "worktree", "", "caminho do worktree para exclusividade por máquina")
	criar.Flags().DurationVar(&ttl, "ttl", 0, "validade da reserva (ex.: 5m; padrão: 5m)")
	criar.Flags().Int64Var(&geracaoEsperada, "geracao-esperada", 0, "geração anterior esperada da US (fencing na retomada)")

	var renDono, renPane, renStatus, renPapel, renContrato, renHarness, renModelo, renEsforco, renFamilia string
	var renGeracao int64
	var renRodada int
	var renTTL time.Duration
	renovar := &cobra.Command{
		Use:   "renovar <id> --geracao <n>",
		Short: "Renova uma reserva ativa, vincula o pane criado e opcionalmente transita o status da US atomicamente",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil || id <= 0 {
				return usoErr("id da reserva inválido: %q", args[0])
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			p := central.PedidoRenovacao{ID: id, Dono: renDono, Geracao: renGeracao, TTLMS: renTTL.Milliseconds()}
			if cmd.Flags().Changed("pane") {
				p.PaneID = &renPane
			}
			if cmd.Flags().Changed("status") {
				p.StatusUS = &renStatus
			}
			if cmd.Flags().Changed("papel") {
				p.Papel = &renPapel
			}
			if cmd.Flags().Changed("rodada") {
				p.Rodada = &renRodada
			}
			if strings.TrimSpace(renContrato) != "" {
				ct, err := a.lerContratoArquivo(renContrato)
				if err != nil {
					return err
				}
				p.Contrato = &ct
				p.Observado = &central.IdentidadeObservada{
					PaneID:  renPane,
					Harness: renHarness,
					Modelo:  renModelo,
					Esforco: renEsforco,
					Familia: renFamilia,
				}
			} else {
				if cmd.Flags().Changed("modelo") {
					p.Modelo = &renModelo
				}
				if cmd.Flags().Changed("esforco") {
					p.Esforco = &renEsforco
				}
			}
			r, err := st.RenovarReserva(ctx, coord, p)
			if err != nil {
				return err
			}
			return a.emit(r, func(w io.Writer) error { return textoReserva(w, r) })
		},
	}
	renovar.Flags().Int64Var(&renGeracao, "geracao", 0, "geração da reserva (obrigatória)")
	renovar.Flags().StringVar(&renDono, "dono", "", "dono da reserva (padrão: coordenador corrente)")
	renovar.Flags().StringVar(&renPane, "pane", "", "pane_id do Herdr criado após a confirmação da reserva")
	renovar.Flags().DurationVar(&renTTL, "ttl", 0, "nova validade a partir de agora (padrão: 5m)")
	renovar.Flags().StringVar(&renStatus, "status", "", "transita o status da US atomicamente junto com o vínculo do pane (plan, exec, rev)")
	renovar.Flags().StringVar(&renPapel, "papel", "", "papel da US na transição atômica (planejamento, implementacao, revisao)")
	renovar.Flags().IntVar(&renRodada, "rodada", 0, "rodada da US na transição atômica")
	renovar.Flags().StringVar(&renContrato, "contrato", "", "caminho do JSON do contrato para conferir e transitar na mesma transação")
	renovar.Flags().StringVar(&renHarness, "harness", "", "harness real observado no agente (usado com --contrato)")
	renovar.Flags().StringVar(&renModelo, "modelo", "", "modelo do agente (gravado na US com --status e/ou validado com --contrato)")
	renovar.Flags().StringVar(&renEsforco, "esforco", "", "esforço do agente (gravado na US com --status e/ou validado com --contrato)")
	renovar.Flags().StringVar(&renFamilia, "familia", "", "família observada (padrão: derivada de --modelo)")

	var libDono, libMotivo, libPane, libPaneStatus, libVerificadoEm string
	var libGeracao int64
	liberar := &cobra.Command{
		Use:   "liberar <id> --geracao <n>",
		Short: "Libera uma reserva ativa quando a capacidade estiver realmente ociosa",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil || id <= 0 {
				return usoErr("id da reserva inválido: %q", args[0])
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			p := central.PedidoLiberacao{ID: id, Dono: libDono, Geracao: libGeracao, Motivo: libMotivo}
			if libPane != "" || libPaneStatus != "" {
				verEm := strings.TrimSpace(libVerificadoEm)
				if verEm == "" {
					verEm = time.Now().UTC().Format(time.RFC3339Nano)
				}
				p.PaneVerificado = &central.PaneVerificado{
					PaneID:       libPane,
					Status:       libPaneStatus,
					VerificadoEm: verEm,
					Geracao:      libGeracao,
				}
			}
			r, err := st.LiberarReserva(ctx, coord, p)
			if err != nil {
				return err
			}
			return a.emit(r, func(w io.Writer) error { return textoReserva(w, r) })
		},
	}
	liberar.Flags().Int64Var(&libGeracao, "geracao", 0, "geração da reserva (obrigatória)")
	liberar.Flags().StringVar(&libDono, "dono", "", "dono da reserva (padrão: coordenador corrente)")
	liberar.Flags().StringVar(&libMotivo, "motivo", "", "motivo da liberação")
	liberar.Flags().StringVar(&libPane, "pane", "", "pane_id verificado fora da transação")
	liberar.Flags().StringVar(&libPaneStatus, "pane-status", "", "status observado do pane (ausente, done, idle, ...)")
	liberar.Flags().StringVar(&libVerificadoEm, "verificado-em", "", "instante RFC 3339 da observação do pane (padrão: agora)")

	var listOnda int64
	var listClasse string
	var listTodas bool
	listar := &cobra.Command{
		Use:   "listar",
		Short: "Lista reservas (ativas por padrão)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			rs, err := st.ListarReservas(ctx, central.FiltroReservas{
				OndaID:       listOnda,
				Classe:       listClasse,
				ApenasAtivas: !listTodas,
			})
			if err != nil {
				return err
			}
			return a.emit(rs, func(w io.Writer) error {
				for _, r := range rs {
					if err := textoReserva(w, r); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	listar.Flags().Int64Var(&listOnda, "onda", 0, "filtra por onda")
	listar.Flags().StringVar(&listClasse, "classe", "", "filtra por classe (executor, revisor, build_pesado)")
	listar.Flags().BoolVar(&listTodas, "todas", false, "inclui reservas liberadas e expiradas")

	var capMaquina int64
	var capExec, capRev, capBuild int
	capacidade := &cobra.Command{
		Use:   "capacidade",
		Short: "Mostra ou define os limites de capacidade por máquina (padrão: 4 executor, 4 revisor, 3 build_pesado)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			alterar := cmd.Flags().Changed("executor") || cmd.Flags().Changed("revisor") || cmd.Flags().Changed("build-pesado")
			var cap central.Capacidade
			if alterar {
				atual, err := st.CapacidadeMaquina(ctx, capMaquina)
				if err != nil {
					return err
				}
				lim := atual.Limites
				if cmd.Flags().Changed("executor") {
					lim.Executor = capExec
				}
				if cmd.Flags().Changed("revisor") {
					lim.Revisor = capRev
				}
				if cmd.Flags().Changed("build-pesado") {
					lim.BuildPesado = capBuild
				}
				cap, err = st.DefinirCapacidadeMaquina(ctx, capMaquina, lim)
				if err != nil {
					return err
				}
			} else {
				cap, err = st.CapacidadeMaquina(ctx, capMaquina)
				if err != nil {
					return err
				}
			}
			return a.emit(cap, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "máquina %d: executor %d/%d · revisor %d/%d · build_pesado %d/%d\n",
					cap.MaquinaID,
					cap.EmUso.Executor, cap.Limites.Executor,
					cap.EmUso.Revisor, cap.Limites.Revisor,
					cap.EmUso.BuildPesado, cap.Limites.BuildPesado)
				return err
			})
		},
	}
	capacidade.Flags().Int64Var(&capMaquina, "maquina", 0, "id da máquina (0 = máquina atual)")
	capacidade.Flags().IntVar(&capExec, "executor", central.LimitePadraoExecutor, "limite de executores")
	capacidade.Flags().IntVar(&capRev, "revisor", central.LimitePadraoRevisor, "limite de revisores")
	capacidade.Flags().IntVar(&capBuild, "build-pesado", central.LimitePadraoBuildPesado, "limite de builds pesados")

	cmd.AddCommand(criar, renovar, liberar, listar, capacidade)
	return cmd
}

func textoReserva(w io.Writer, r central.Reserva) error {
	extra := ""
	if r.Worktree != nil {
		extra += " wt=" + *r.Worktree
	}
	if r.PaneID != nil {
		extra += " pane=" + *r.PaneID
	}
	if r.Idempotente {
		extra += " (idempotente)"
	}
	_, err := fmt.Fprintf(w, "#%d [%s] %s (%s) dono=%s gen=%d maq=%d vence=%s%s\n",
		r.ID, r.Estado, r.ChaveUS, r.Classe, r.Dono, r.Geracao, r.MaquinaID, hora.DataHoraRFC(r.VenceEm), extra)
	return err
}
