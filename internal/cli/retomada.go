package cli

import (
	"fmt"
	"io"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) usRetomadaCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "retomada",
		Short: "Coordena retomada idempotente de sessões ociosas da US",
	}
	cmd.AddCommand(a.usRetomadaSolicitarCmd(), a.usRetomadaAtualizarCmd(), a.usRetomadaListarCmd(), a.usRetomadaIntervencaoCmd(), a.usRetomadaDecisaoCmd())
	return cmd
}

func (a *App) usRetomadaSolicitarCmd() *cobra.Command {
	var ciclo, rodada, maxTentativas, versaoEntrega int
	var despachoID, reservaID, geracao int64
	var chave, papel, modo, motivo, pane, sessao, prURL, sha, statusPane, fimTestes, provaNaoEnvio, decisaoHumana string
	var backgroundAtivo, relatorioValido, dryRun, somenteReconciliar, reconciliarAnterior, confirmarPreEnvio bool
	cmd := &cobra.Command{
		Use:   "solicitar <ref>",
		Short: "Revalida e reivindica atomicamente uma retomada idempotente",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p := central.PedidoRetomada{
				Chave:               chave,
				Rodada:              rodada,
				Modo:                modo,
				Motivo:              motivo,
				StatusPane:          statusPane,
				BackgroundAtivo:     backgroundAtivo,
				RelatorioValido:     relatorioValido,
				MaxTentativas:       maxTentativas,
				DryRun:              dryRun,
				SomenteReconciliar:  somenteReconciliar,
				ReconciliarAnterior: reconciliarAnterior,
				ConfirmarPreEnvio:   confirmarPreEnvio,
			}
			if cmd.Flags().Changed("ciclo") {
				p.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("papel") {
				p.Papel = &papel
			}
			if cmd.Flags().Changed("despacho") {
				p.DespachoID = &despachoID
			}
			if cmd.Flags().Changed("reserva") {
				p.ReservaID = &reservaID
			}
			if cmd.Flags().Changed("geracao") {
				p.Geracao = &geracao
			}
			if cmd.Flags().Changed("pane") {
				p.PaneID = &pane
			}
			if cmd.Flags().Changed("sessao") {
				p.SessaoID = &sessao
			}
			if cmd.Flags().Changed("pr") {
				p.PRURL = &prURL
			}
			if cmd.Flags().Changed("sha") {
				p.SHA = &sha
			}
			if cmd.Flags().Changed("versao-entrega") {
				p.VersaoEntrega = &versaoEntrega
			}
			if cmd.Flags().Changed("fim-testes") {
				p.FimTestesEm = &fimTestes
			}
			if cmd.Flags().Changed("prova-nao-envio") {
				p.ProvaNaoEnvio = &provaNaoEnvio
			}
			if cmd.Flags().Changed("decisao-humana") {
				p.DecisaoHumana = &decisaoHumana
			}
			res, err := st.SolicitarRetomada(ctx, coord, ref, p)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				extra := ""
				if res.Impedimento != "" {
					extra = " impedimento=" + q(res.Impedimento)
				}
				if res.Retomada != nil {
					extra += fmt.Sprintf(" chave=%s tentativa=%d/%d status=%s", q(res.Retomada.Chave), res.Retomada.Tentativa, res.Retomada.MaxTentativas, res.Retomada.Status)
				}
				_, err := fmt.Fprintf(w, "retomada acao=%s autorizada=%v%s\n", res.Acao, res.Autorizada, extra)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&chave, "chave", "", "chave determinística de idempotência (obrigatória)")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada (obrigatório)")
	cmd.Flags().StringVar(&papel, "papel", "", "papel esperado no despacho (planejamento, implementacao ou revisao)")
	cmd.Flags().StringVar(&modo, "modo", central.ModoRetomadaAutomatica, "modo: automatica ou manual")
	cmd.Flags().StringVar(&motivo, "motivo", "ocioso_sem_relatorio", "motivo da retomada")
	cmd.Flags().Int64Var(&despachoID, "despacho", 0, "id do despacho registrado (despacho_controle.id)")
	cmd.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva ativa para revalidação")
	cmd.Flags().Int64Var(&geracao, "geracao", 0, "geração (fencing) da reserva ativa")
	cmd.Flags().StringVar(&pane, "pane", "", "pane da sessão (ex.: w1:p31)")
	cmd.Flags().StringVar(&sessao, "sessao", "", "identificador da sessão/terminal no pane (ex.: session_id ou terminal_id)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL da PR/MR vinculada à tentativa ou entrega")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA esperado da rodada")
	cmd.Flags().IntVar(&versaoEntrega, "versao-entrega", 0, "versão da entrega registrada (opcional)")
	cmd.Flags().StringVar(&statusPane, "status-pane", "", "estado observado do pane (working, idle, done, blocked, sumiu, falhou)")
	cmd.Flags().BoolVar(&backgroundAtivo, "background-ativo", false, "indica processo/testes em segundo plano ainda ativos")
	cmd.Flags().BoolVar(&relatorioValido, "relatorio-valido", false, "indica que o relatório válido já está disponível")
	cmd.Flags().StringVar(&fimTestes, "fim-testes", "", "instante de término dos testes em background (RFC 3339)")
	cmd.Flags().IntVar(&maxTentativas, "max-tentativas", central.MaxTentativasRetomadaPadrao, "limite máximo de tentativas na rodada")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "valida sem gravar tentativa nem consumir vaga")
	cmd.Flags().BoolVar(&somenteReconciliar, "somente-reconciliar", false, "persiste reconciliação de tentativa anterior sem abrir nova tentativa nem gastar orçamento")
	cmd.Flags().BoolVar(&reconciliarAnterior, "reconciliar-anterior", false, "encerra tentativa anterior enviada/autorizada (com evidência positiva de ociosidade) antes de abrir a próxima")
	cmd.Flags().BoolVar(&confirmarPreEnvio, "confirmar-pre-envio", false, "revalida vínculo congelado e realiza transição exclusiva autorizada -> em_envio no instante do envio")
	cmd.Flags().StringVar(&provaNaoEnvio, "prova-nao-envio", "", "prova verificável de que o prompt anterior não foi transmitido (libera em_envio/incerta)")
	cmd.Flags().StringVar(&decisaoHumana, "decisao-humana", "", "chave de pendência de decisão respondida que autoriza reconciliar envio incerto (ex.: orq/145#P1)")
	return cmd
}

func (a *App) usRetomadaAtualizarCmd() *cobra.Command {
	var chave, status, impedimento, tokenEnvio string
	var recusaPreEnvio, entregaAntesEnvio bool
	var versaoEntrega int
	cmd := &cobra.Command{
		Use:   "atualizar <ref>",
		Short: "Atualiza o desfecho de uma tentativa de retomada",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			u := central.AtualizacaoRetomada{
				Chave:             chave,
				Status:            status,
				RecusaPreEnvio:    recusaPreEnvio,
				EntregaAntesEnvio: entregaAntesEnvio,
			}
			if cmd.Flags().Changed("impedimento") {
				u.Impedimento = &impedimento
			}
			if cmd.Flags().Changed("token-envio") {
				u.TokenEnvio = &tokenEnvio
			}
			if cmd.Flags().Changed("versao-entrega") {
				u.VersaoEntrega = &versaoEntrega
			}
			res, err := st.AtualizarRetomada(ctx, coord, ref, u)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s c%d r%d retomada chave=%s status=%s\n", res.US, res.Ciclo, res.Rodada, q(res.Chave), res.Status)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&chave, "chave", "", "chave da retomada (obrigatória)")
	cmd.Flags().StringVar(&status, "status", "", "novo status: enviada, incerta, concluida, impedida, cancelada ou evitada_relatorio")
	cmd.Flags().StringVar(&impedimento, "impedimento", "", "motivo do impedimento quando status=impedida")
	cmd.Flags().StringVar(&tokenEnvio, "token-envio", "", "token exclusivo devolvido por --confirmar-pre-envio (obrigatório a partir de em_envio)")
	cmd.Flags().BoolVar(&recusaPreEnvio, "recusa-pre-envio", false, "declaração tipada de recusa comprovada anterior à transmissão")
	cmd.Flags().BoolVar(&entregaAntesEnvio, "entrega-antes-envio", false, "declaração tipada de relatório válido detectado antes do envio")
	cmd.Flags().IntVar(&versaoEntrega, "versao-entrega", 0, "versão da entrega detectada antes do envio")
	return cmd
}

func (a *App) usRetomadaListarCmd() *cobra.Command {
	var onda int64
	var ciclo, rodada int
	cmd := &cobra.Command{
		Use:   "listar [<ref>]",
		Short: "Lista tentativas de retomada registradas",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			f := central.FiltroRetomadas{OndaID: onda, Ciclo: ciclo, Rodada: rodada}
			var coord *central.Coordenador
			if len(args) == 1 {
				ref, err := refs.ParseUS(args[0])
				if err != nil {
					return usoDe(err)
				}
				f.US = &ref
				if coord, err = a.coordOpcional(ctx, st); err != nil {
					return err
				}
			}
			lista, err := st.ListarRetomadas(ctx, coord, f)
			if err != nil {
				return err
			}
			return a.emit(lista, func(w io.Writer) error {
				if len(lista) == 0 {
					_, err := fmt.Fprintln(w, "nenhuma retomada registrada")
					return err
				}
				for _, r := range lista {
					if _, err := fmt.Fprintf(w, "%s c%d r%d #%d [%s] %s chave=%s\n", r.US, r.Ciclo, r.Rodada, r.Tentativa, r.Modo, r.Status, q(r.Chave)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().Int64Var(&onda, "onda", 0, "filtra pelo id da onda")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "filtra pelo ciclo")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "filtra pela rodada")
	return cmd
}

func (a *App) usRetomadaIntervencaoCmd() *cobra.Command {
	var despachoID, reservaID int64
	var rodada int
	var pane, sessao, motivo, chave, relatorio, sha, usEsperada string
	var somenteExistente bool
	cmd := &cobra.Command{
		Use:   "intervencao",
		Short: "Registra diretamente na Central a intervenção humana vinculada a um despacho (P3 Opção 1A)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			p := central.NovaIntervencaoDespacho{
				DespachoID:       despachoID,
				Motivo:           motivo,
				SomenteExistente: somenteExistente,
			}
			if cmd.Flags().Changed("pane") {
				p.PaneObservado = &pane
			}
			if cmd.Flags().Changed("sessao") {
				p.SessaoObservada = &sessao
			}
			if cmd.Flags().Changed("chave") {
				p.Chave = &chave
			}
			if cmd.Flags().Changed("relatorio") {
				p.Relatorio = &relatorio
			}
			if cmd.Flags().Changed("sha") {
				p.SHA = &sha
			}
			if cmd.Flags().Changed("us") {
				p.USEsperada = &usEsperada
			}
			if cmd.Flags().Changed("rodada") {
				p.RodadaEsperada = &rodada
			}
			if cmd.Flags().Changed("reserva") {
				p.ReservaEsperada = &reservaID
			}
			res, err := st.RegistrarIntervencaoDespacho(ctx, coord, p)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "intervencao despacho=%d us=%s r%d pendencia=%s estado=%s ja_existe=%v vetada=%v vigente=%v sessao=%s\n",
					res.DespachoID, res.US, res.Rodada, res.PendenciaChave, res.Estado, res.JaExiste, res.Vetada, res.Vigente, res.SessaoObservada)
				return err
			})
		},
	}
	cmd.Flags().Int64Var(&despachoID, "despacho", 0, "id do despacho registrado na Central (despacho_controle.id, obrigatório)")
	cmd.Flags().StringVar(&pane, "pane", "", "pane observado do worker")
	cmd.Flags().StringVar(&sessao, "sessao", "", "sessão observada do worker")
	cmd.Flags().StringVar(&motivo, "motivo", "transporte_sem_garantia_sessao", "motivo da intervenção humana")
	cmd.Flags().StringVar(&chave, "chave", "", "chave da tentativa de retomada (opcional, validada se já existir)")
	cmd.Flags().StringVar(&relatorio, "relatorio", "", "caminho do relatório esperado (evidência)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA esperado da rodada (evidência)")
	cmd.Flags().StringVar(&usEsperada, "us", "", "US esperada para conferência cruzada (opcional; destino deriva do despacho)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada esperada para conferência cruzada (opcional; destino deriva do despacho)")
	cmd.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva esperada para conferência cruzada (opcional; não substitui --despacho)")
	cmd.Flags().BoolVar(&somenteExistente, "somente-existente", false, "só consulta a intervenção já registrada e grava a sessão vigente; nunca cria uma nova")
	return cmd
}

func (a *App) usRetomadaDecisaoCmd() *cobra.Command {
	var id int64
	cmd := &cobra.Command{Use: "decisao <ref> --tentativa-id <id>", Short: "Pede decisão sobre reenvio de uma tentativa incerta", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p, err := st.AbrirDecisaoReenvio(ctx, coord, ref, id)
			if err != nil {
				return err
			}
			return a.emit(p, func(w io.Writer) error { _, err := fmt.Fprintln(w, p.Chave); return err })
		}}
	cmd.Flags().Int64Var(&id, "tentativa-id", 0, "ID da tentativa em orq us retomada listar")
	return cmd
}
