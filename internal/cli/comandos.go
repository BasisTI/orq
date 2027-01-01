package cli

import (
	"context"
	"fmt"
	"github.com/BasisTI/orq/internal/api"
	"io"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/spf13/cobra"
)

func (a *App) coordCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "coord", Short: "Registra e lista coordenadores"}
	var pane, workspace, projeto, modelo, esforco, rtFlag, canalFlag, coreIDFlag, receptorFlag string
	registrar := &cobra.Command{
		Use:   "registrar <nome> --modelo <id>",
		Short: "Registra o coordenador (detecta $HC_TERMINAL_ID ou $HERDR_PANE_ID; exige --modelo ou $ORQ_MODELO)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			hcTerm := strings.TrimSpace(a.Env("HC_TERMINAL_ID"))
			herdrPane := strings.TrimSpace(a.Env("HERDR_PANE_ID"))
			if !cmd.Flags().Changed("runtime") && !cmd.Flags().Changed("pane") && hcTerm != "" && herdrPane != "" {
				return &output.Error{
					Code:     "sessao_ambigua",
					Cause:    fmt.Sprintf("variáveis conflitantes no ambiente: HC_TERMINAL_ID=%q e HERDR_PANE_ID=%q simultâneos", hcTerm, herdrPane),
					Recovery: "limpe a variável herdada do outro runtime ou passe --runtime e --pane explicitamente",
					Exit:     output.ExitUsage,
				}
			}
			if !cmd.Flags().Changed("runtime") {
				if hcTerm != "" {
					rtFlag = central.RuntimeHerdrCore
				} else if rEnv := strings.TrimSpace(a.Env("ORQ_RUNTIME")); rEnv != "" {
					rtFlag = rEnv
				}
			}
			if !cmd.Flags().Changed("pane") {
				if rtFlag == central.RuntimeHerdrCore || (rtFlag == "" && hcTerm != "") {
					pane = hcTerm
				} else {
					pane = herdrPane
				}
			}
			if !cmd.Flags().Changed("canal") {
				if rtFlag == central.RuntimeHerdrCore {
					canalFlag = strings.TrimSpace(a.Env("HC_SESSION"))
				} else if s := strings.TrimSpace(a.Env("HERDR_SOCKET_PATH")); s != "" {
					canalFlag = s
				} else if s := strings.TrimSpace(a.Env("HERDR_SESSION")); s != "" {
					canalFlag = s
				}
			}
			if rtFlag == central.RuntimeHerdrCore && coreIDFlag == "" {
				f := enriquecer.Ferramentas{Env: a.Env}
				hc := &runtime.HerdrCore{Ferramentas: f, Sessao: canalFlag}
				if info, ierr := hc.CoreInfo(ctx); ierr == nil && info.CoreID != "" {
					coreIDFlag = info.CoreID
				}
			}
			if !cmd.Flags().Changed("modelo") {
				modelo = strings.TrimSpace(a.Env("ORQ_MODELO"))
			}
			if strings.TrimSpace(modelo) == "" {
				if cmd.Flags().Changed("modelo") {
					return usoErr("--modelo inválido")
				}
				return &output.Error{
					Code:     "uso",
					Cause:    "falta --modelo no registro do coordenador",
					Recovery: "passe --modelo <id> (ex.: --modelo claude-opus-4-6 ou --modelo gemini-4-neon-medium) ou defina ORQ_MODELO",
					Exit:     output.ExitUsage,
				}
			}
			if cmd.Flags().Changed("esforco") && strings.TrimSpace(esforco) == "" {
				return usoErr("--esforco inválido")
			}
			c, err := st.RegistrarCoord(ctx, central.Registro{
				Nome:                args[0],
				Pane:                pane,
				Workspace:           workspace,
				Projeto:             projeto,
				Modelo:              modelo,
				Esforco:             esforco,
				Runtime:             rtFlag,
				CanalRuntime:        canalFlag,
				CoreID:              coreIDFlag,
				InstanciaReceptorID: receptorFlag,
			})
			if err != nil {
				return err
			}
			return a.emit(c, func(w io.Writer) error { return textoCoord(w, c, refPane(ctx, st, c)) })
		},
	}
	registrar.Flags().StringVar(&pane, "pane", "", "pane/terminal do coordenador (padrão: $HC_TERMINAL_ID ou $HERDR_PANE_ID)")
	registrar.Flags().StringVar(&workspace, "workspace", "", "workspace do Herdr")
	registrar.Flags().StringVar(&projeto, "projeto", "", "slug do projeto Taiga padrão, usado em TG-<n> sem projeto")
	registrar.Flags().StringVar(&modelo, "modelo", "", "id do modelo do coordenador (obrigatório; padrão: $ORQ_MODELO), ex. claude-opus-4-6")
	registrar.Flags().StringVar(&esforco, "esforco", "", "esforço do coordenador, ex. high")
	registrar.Flags().StringVar(&rtFlag, "runtime", "", "runtime do coordenador: herdr ou herdr-core")
	registrar.Flags().StringVar(&canalFlag, "canal", "", "sessão/socket canônica do runtime (ex.: HC_SESSION)")
	registrar.Flags().StringVar(&coreIDFlag, "core-id", "", "identificador CoreInfo.id do herdr-core")
	registrar.Flags().StringVar(&receptorFlag, "receptor", "", "instancia_receptor_id autorizada para entrega segura")
	list := &cobra.Command{
		Use:   "list",
		Short: "Lista os coordenadores",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			cs, err := st.ListarCoords(ctx)
			if err != nil {
				return err
			}
			return a.emit(cs, func(w io.Writer) error {
				for _, c := range cs {
					if err := textoCoord(w, c, refPane(ctx, st, c)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.AddCommand(registrar, list)
	return cmd
}

func (a *App) ondaCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "onda", Short: "Cria, amplia, consulta e encerra ondas de US"}
	cmd.AddCommand(a.vigilanciaCmd())

	var projeto, us, ate, ordem, nome, modeloOnda, esforcoOnda string
	var depende []string
	criar := &cobra.Command{
		Use:   "criar <titulo> --nome <nome> --us <refs>",
		Short: "Cria uma onda com as US em wait, na ordem dada, e dá o nome dela ao pane do coordenador",
		Long: `--nome é o nome da onda: o rótulo e o nome de agente que o orq põe no pane do coordenador
(letra minúscula, depois até 31 letras minúsculas, dígitos, - ou _). Com várias ondas abertas, o
pane leva o nome da mais recente; o orq renomeia ao criar, ao ampliar e ao encerrar, e o daemon
corrige divergência feita à mão. Falha do Herdr não impede criar a onda: aparece na saída e no
diário.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordAtual(ctx, st)
			if err != nil {
				return err
			}
			if strings.TrimSpace(nome) == "" {
				return usoErr("falta --nome: o nome da onda, que o orq põe no pane do coordenador (ex. --nome orq-comunicacao)")
			}
			n := central.NovaOnda{Titulo: args[0], Nome: nome, Projeto: projeto, Ate: ate, Ordem: ordem}
			if cmd.Flags().Changed("modelo") {
				n.Modelo = &modeloOnda
			}
			if cmd.Flags().Changed("esforco") {
				n.Esforco = &esforcoOnda
			}
			for _, s := range strings.Split(us, ",") {
				if s = strings.TrimSpace(s); s == "" {
					continue
				}
				u, err := refs.ParseUS(s)
				if err != nil {
					return usoDe(err)
				}
				n.US = append(n.US, u)
			}
			for _, d := range depende {
				de, para, ok := strings.Cut(d, ":")
				if !ok {
					return usoErr("--depende %q inválido: use <dependente>:<dependência>, ex. 216:215", d)
				}
				for _, p := range strings.Split(para, "+") {
					u1, err := refs.ParseUS(de)
					if err != nil {
						return usoDe(err)
					}
					u2, err := refs.ParseUS(p)
					if err != nil {
						return usoDe(err)
					}
					n.Deps = append(n.Deps, [2]refs.US{u1, u2})
				}
			}
			o, err := st.CriarOnda(ctx, coord, n)
			if err != nil {
				return err
			}
			return a.emitOnda(ctx, st, o, textoOnda)
		},
	}
	criar.Flags().StringVar(&nome, "nome", "", "nome da onda no pane do coordenador (obrigatório): [a-z][a-z0-9_-]{0,31}")
	criar.Flags().StringVar(&projeto, "projeto", "", "slug do projeto Taiga das US sem projeto (padrão: o do coordenador)")
	criar.Flags().StringVar(&us, "us", "", "US da onda, na ordem: 215,216 ou projeto/215")
	criar.Flags().StringVar(&ate, "ate", "mr-pronta", "até onde a onda está autorizada: plano, mr-pronta ou merge")
	criar.Flags().StringVar(&ordem, "ordem", "livre", "estrita (uma de cada vez, na ordem) ou livre")
	criar.Flags().StringVar(&modeloOnda, "modelo", "", "id do modelo do coordenador desta onda (padrão: o do coordenador registrado)")
	criar.Flags().StringVar(&esforcoOnda, "esforco", "", "esforço do coordenador desta onda")
	criar.Flags().StringSliceVar(&depende, "depende", nil, "dependências <dependente>:<dependência>, ex. 216:215 ou 218:216+217 (repetível)")

	ver := &cobra.Command{
		Use:   "ver [<id>]",
		Short: "Mostra a onda (sem id, a única onda aberta do coordenador)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := a.ondaArg(cmd, args)
			if err != nil {
				return err
			}
			return a.emit(o, func(w io.Writer) error { return textoOnda(w, o) })
		},
	}

	var abertas bool
	list := &cobra.Command{
		Use:   "list",
		Short: "Lista as ondas (com --coord, só as do coordenador)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			os, err := st.ListarOndas(ctx, central.FiltroOndas{Coord: a.flagCoord, Abertas: abertas})
			if err != nil {
				return err
			}
			return a.emit(os, func(w io.Writer) error {
				for _, o := range os {
					if err := textoOndaResumo(w, o); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	list.Flags().BoolVar(&abertas, "abertas", false, "só as ondas não encerradas")

	proxima := &cobra.Command{
		Use:   "proxima [<id>]",
		Short: "Próxima US em wait que a ordem, as dependências e a autorização permitem",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			o, err := a.ondaArg(cmd, args)
			if err != nil {
				return err
			}
			p, err := a.st.ProximaUS(ctx, o.ID)
			if err != nil {
				return err
			}
			return a.emit(p, func(w io.Writer) error { return textoProxima(w, p) })
		},
	}

	encerrar := &cobra.Command{
		Use:   "encerrar <id>",
		Short: "Consulta MRs não terminais e encerra a onda; as US ficam como estão",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := ondaID(args[0])
			if err != nil {
				return err
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			nome := ""
			if coord != nil {
				nome = coord.Nome
			}
			if err := st.ConferirOperacao(ctx, id); err != nil {
				return err
			}
			antes, err := st.VerOnda(ctx, id)
			if err != nil {
				return err
			}
			enr := &enriquecer.Enriquecedor{St: st, F: enriquecer.Ferramentas{Env: a.Env}}
			var mrsRes *enriquecer.ResultadoFonte
			estados1 := map[string]enriquecer.EstadoConsulta{}
			if antes.EncerradaEm == nil {
				if urls := enriquecer.URLsMRsNaoTerminais(antes); len(urls) > 0 {
					r, est, err := enr.AtualizarMRsURLsDetalhe(ctx, urls, true)
					if err != nil {
						return err
					}
					mrsRes = &r
					estados1 = est
				}
			}
			o, err := st.EncerrarOnda(ctx, nome, id)
			if err != nil {
				return err
			}
			// Reconciliação pós-encerramento:
			// 1) URLs com ConsultaOK na passada 1 cujo vínculo ainda está nulo (vínculo tardio em
			//    outra US ou reinclusão após sucesso) são preenchidas via ReconciliarMRsOnda sem
			//    regravar o cache nem reconsultar a forja.
			// 2) URLs inéditas (ausentes de estados1) são consultadas uma única vez na forja.
			// 3) URLs com erro ou suspensão permanecem nulas para recuperação global na janela de 24 h.
			var confirmadas, novas []string
			vistasConfirmadas := map[string]bool{}
			vistasNovas := map[string]bool{}
			for _, u := range o.US {
				for _, m := range u.MRs {
					if enriquecer.MRTerminal(m) {
						continue
					}
					est, jaAvaliada := estados1[m.URL]
					if !jaAvaliada {
						if !vistasNovas[m.URL] {
							vistasNovas[m.URL] = true
							novas = append(novas, m.URL)
						}
						continue
					}
					if est == enriquecer.ConsultaOK && m.Estado == nil && !vistasConfirmadas[m.URL] {
						vistasConfirmadas[m.URL] = true
						confirmadas = append(confirmadas, m.URL)
					}
				}
			}
			recarregar := false
			if len(confirmadas) > 0 {
				if errRec := st.ReconciliarMRsOnda(ctx, id, confirmadas); errRec != nil {
					// Servidor v13 anterior sem o método aditivo responde servidor_desatualizado
					// para "ReconciliarMRsOnda": mantém o vínculo nulo (recuperável em 24 h).
					// Qualquer outro erro genuíno é preservado e reportado na saída.
					e := output.AsError(errRec)
					if e.Code != "servidor_desatualizado" || !strings.Contains(e.Cause, `"ReconciliarMRsOnda"`) {
						if mrsRes == nil {
							mrsRes = &enriquecer.ResultadoFonte{Erros: []enriquecer.ErroChave{}}
						}
						for _, u := range confirmadas {
							mrsRes.Erros = append(mrsRes.Erros, enriquecer.ErroChave{
								Chave: u,
								Erro:  central.Erro{Codigo: e.Code, Mensagem: e.Cause},
							})
						}
					}
				} else {
					recarregar = true
				}
			}
			if len(novas) > 0 {
				r2, _, err2 := enr.AtualizarMRsURLsDetalhe(ctx, novas, true)
				if mrsRes == nil {
					mrsRes = &enriquecer.ResultadoFonte{Erros: []enriquecer.ErroChave{}}
				}
				if err2 != nil {
					e := output.AsError(err2)
					for _, u := range novas {
						mrsRes.Erros = append(mrsRes.Erros, enriquecer.ErroChave{
							Chave: u,
							Erro:  central.Erro{Codigo: e.Code, Mensagem: e.Cause},
						})
					}
				} else {
					mrsRes.Consultadas += r2.Consultadas
					mrsRes.EmDia += r2.EmDia
					mrsRes.Suspensas += r2.Suspensas
					mrsRes.Erros = append(mrsRes.Erros, r2.Erros...)
					recarregar = true
				}
			}
			if recarregar {
				if atual, errVer := st.VerOnda(ctx, id); errVer == nil {
					o = atual
				}
			}
			a.avisarPendenciasAbertas(ctx, st, o.ID, "")
			return a.emitOndaComMRs(ctx, st, o, mrsRes, textoOndaResumo)
		},
	}
	var projetoAdd, apos string
	adicionar := &cobra.Command{
		Use:   "adicionar <id> <ref>… [--apos <ref>] [--projeto <slug>]",
		Short: "Inclui US numa onda aberta, no fim ou depois de --apos (em wait; mantém o status se veio de onda encerrada de mesmo limite)",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := ondaID(args[0])
			if err != nil {
				return err
			}
			n := central.NovaAdicao{Projeto: projetoAdd}
			for _, s := range args[1:] {
				for _, p := range strings.Split(s, ",") {
					if p = strings.TrimSpace(p); p == "" {
						continue
					}
					u, err := refs.ParseUS(p)
					if err != nil {
						return usoDe(err)
					}
					n.US = append(n.US, u)
				}
			}
			if cmd.Flags().Changed("apos") {
				u, err := refs.ParseUS(apos)
				if err != nil {
					return usoDe(err)
				}
				n.Apos = &u
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			o, err := st.AdicionarUS(ctx, coord, id, n)
			if err != nil {
				return err
			}
			return a.emitOnda(ctx, st, o, textoOnda)
		},
	}
	adicionar.Flags().StringVar(&projetoAdd, "projeto", "", "slug do projeto Taiga das US sem projeto (padrão: o do coordenador)")
	adicionar.Flags().StringVar(&apos, "apos", "", "põe as US logo depois desta, que já está na onda (padrão: no fim)")

	var motivoPausa string
	pausar := &cobra.Command{
		Use:   "pausar [<id>]",
		Short: "Pausa uma onda aberta, suspendendo avisos de inatividade, vigilância e wakeup",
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
			nome := ""
			if coord != nil {
				nome = coord.Nome
			}
			atual, err := a.st.PausarOnda(ctx, nome, o.ID, motivoPausa)
			if err != nil {
				return err
			}
			return a.emit(atual, func(w io.Writer) error { return textoOndaResumo(w, atual) })
		},
	}
	pausar.Flags().StringVar(&motivoPausa, "motivo", "", "motivo opcional da pausa (até 200 caracteres)")

	retomar := &cobra.Command{
		Use:   "retomar [<id>]",
		Short: "Retoma manualmente uma onda pausada e reinicia o relógio de inatividade",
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
			nome := ""
			if coord != nil {
				nome = coord.Nome
			}
			atual, err := a.st.RetomarOnda(ctx, nome, o.ID)
			if err != nil {
				return err
			}
			return a.emit(atual, func(w io.Writer) error { return textoOndaResumo(w, atual) })
		},
	}

	cmd.AddCommand(criar, adicionar, ver, list, proxima, a.ondaContextoCmd(), a.ondaAcompanharCmd(), a.ondaEsperarCmd(), pausar, retomar, encerrar)
	return cmd
}

// ondaArg abre a onda do argumento ou, sem ele, a única onda aberta do coordenador corrente.
func (a *App) ondaArg(cmd *cobra.Command, args []string) (central.Onda, error) {
	ctx := cmd.Context()
	st, err := a.store(ctx)
	if err != nil {
		return central.Onda{}, err
	}
	if len(args) == 1 {
		id, err := ondaID(args[0])
		if err != nil {
			return central.Onda{}, err
		}
		return st.VerOnda(ctx, id)
	}
	coord, err := a.coordAtual(ctx, st)
	if err != nil {
		return central.Onda{}, err
	}
	return st.OndaAberta(ctx, coord.Nome)
}

func ondaID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, usoErr("id de onda %q inválido", s)
	}
	return id, nil
}

func (a *App) usCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "us", Short: "Atualiza o status, revisões e telemetria das US"}
	var pane, papel, modelo, esforco, achadosStr, causaRetorno, sha string
	var rodada int
	var reservaID, geracao int64
	var forcar bool
	var fStatus, fEspera flagsEspera
	status := &cobra.Command{
		Use:   "status <ref> <wait|plan|exec|rev|done>",
		Short: "Muda o status da US (sair de done exige --forcar)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ref, err := refs.ParseUS(args[0])
			if err != nil {
				return usoDe(err)
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			m := central.MudancaStatus{Status: args[1], Forcar: forcar}
			if cmd.Flags().Changed("pane") {
				m.Pane = &pane
			}
			if cmd.Flags().Changed("papel") {
				m.Papel = &papel
			}
			if cmd.Flags().Changed("rodada") {
				m.Rodada = &rodada
			}
			if cmd.Flags().Changed("modelo") {
				m.Modelo = &modelo
			}
			if cmd.Flags().Changed("esforco") {
				m.Esforco = &esforco
			}
			if cmd.Flags().Changed("achados") {
				ach, err := central.ParseAchados(achadosStr)
				if err != nil {
					return err
				}
				m.Achados = ach
			}
			if cmd.Flags().Changed("causa-retorno") {
				m.CausaRetorno = &causaRetorno
			}
			if cmd.Flags().Changed("sha") {
				m.SHA = &sha
			}
			if cmd.Flags().Changed("reserva") {
				m.ReservaID = &reservaID
			}
			if cmd.Flags().Changed("geracao") {
				m.Geracao = &geracao
			}
			if err := fStatus.validar(cmd); err != nil {
				return err
			}
			var u central.US
			var alterada bool
			if fStatus.tecnica {
				p, errP := fStatus.pedido(ctx, st, coord, ref)
				if errP != nil {
					return errP
				}
				u, alterada, err = st.AtualizarStatusComEsperaTecnica(ctx, coord, ref, m, p)
			} else {
				u, alterada, err = st.AtualizarStatus(ctx, coord, ref, m)
			}
			if err != nil {
				return err
			}
			if alterada && u.Status == "done" {
				a.avisarPendenciasAbertas(ctx, st, u.OndaID, u.Chave)
			}
			res := struct {
				Alterada bool       `json:"alterada"`
				US       central.US `json:"us"`
			}{alterada, u}
			return a.emit(res, func(w io.Writer) error {
				sufixo := ""
				if !alterada {
					sufixo = " (sem mudança)"
				}
				_, err := fmt.Fprintf(w, "%s %s%s\n", u.Chave, linhaStatus(u), sufixo)
				return err
			})
		},
	}
	status.Flags().StringVar(&pane, "pane", "", "pane do Herdr que conduz a US agora")
	status.Flags().StringVar(&papel, "papel", "", "papel do pane: planejamento, implementacao ou revisao")
	status.Flags().IntVar(&rodada, "rodada", 0, "rodada corrente (1, 2…)")
	status.Flags().StringVar(&modelo, "modelo", "", "id do modelo do pane, ex. claude-fable-5-2")
	status.Flags().StringVar(&esforco, "esforco", "", "esforço do pane, ex. medium")
	status.Flags().BoolVar(&forcar, "forcar", false, "permite sair de done")
	status.Flags().StringVar(&achadosStr, "achados", "", "achados da rodada de revisão: bloqueante=N,serio=N,menor=N ou 0")
	status.Flags().StringVar(&causaRetorno, "causa-retorno", "", "causa do retorno: codigo, ci, rebase, evidencia_insuficiente, escopo, spec, outro")
	status.Flags().StringVar(&sha, "sha", "", "SHA do commit revisado (usado junto com --achados ou --causa-retorno)")
	status.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva da tentativa produtora (para chamada combinada com revisão)")
	status.Flags().Int64Var(&geracao, "geracao", 0, "geração da reserva da tentativa produtora (para chamada combinada com revisão)")
	cmd.AddCommand(status)
	var limpar bool
	espera := &cobra.Command{
		Use:   "espera <ref> [motivo]",
		Short: "Registra, troca ou limpa (--limpar) o motivo da espera da US",
		Long: "Registra o motivo curto (até 200 caracteres, numa linha) por que a US espera, ex. algo externo. " +
			"Ele aparece na lista de US da Central, depois da MR. Um novo motivo troca o anterior; --limpar o remove. " +
			"Não muda o status da US.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limpar == (len(args) == 2) {
				return usoErr("use um motivo ou --limpar, não os dois nem nenhum")
			}
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			var motivo *string
			if !limpar {
				motivo = &args[1]
			}
			if err := fEspera.validar(cmd); err != nil {
				return err
			}
			if fEspera.tecnica {
				if limpar {
					return usoErr("use impedimento resolver para encerrar uma espera técnica")
				}
				p, err := fEspera.pedido(ctx, st, coord, ref)
				if err != nil {
					return err
				}
				p.Motivo = *motivo
				return a.emitirEspera(st.RegistrarEsperaTecnica(ctx, coord, ref, p))
			}
			u, alterada, err := st.DefinirEspera(ctx, coord, ref, motivo)
			if err != nil {
				return err
			}
			res := struct {
				Alterada bool       `json:"alterada"`
				US       central.US `json:"us"`
			}{alterada, u}
			return a.emit(res, func(w io.Writer) error {
				sufixo := ""
				if !alterada {
					sufixo = " (sem mudança)"
				}
				txt := "sem motivo de espera"
				if u.EsperaMotivo != nil {
					txt = "espera: " + q(*u.EsperaMotivo)
				}
				_, err := fmt.Fprintf(w, "%s %s%s\n", u.Chave, txt, sufixo)
				return err
			})
		},
	}
	espera.Flags().BoolVar(&limpar, "limpar", false, "remove o motivo da espera")
	fStatus.ligar(status, "status")
	fEspera.ligar(espera, "espera")
	cmd.AddCommand(a.usClassificarCmd(), a.impedimentoCmd(), espera, a.usContextoCmd(), a.usAcompanharCmd(), a.usRevisaoCmd(), a.usEventoCmd(), a.usRetomadaCmd(), a.usRetomarCmd(), a.usAchadoCmd(), a.usPRAprovarCmd(), a.usClasseDecisaoCmd(), a.usClasseRedesenhoCmd(), a.usClasseEscalarCmd(), a.usClasseAuditarLegadaCmd(), a.usClasseReconciliarCmd(), a.usRecorrenciaCmd(), a.variantesCmd(false), a.variantesCmd(true))
	return cmd
}

func (a *App) mrCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "mr", Short: "Liga e desliga merge requests das US"}
	var precondicao string
	add := &cobra.Command{
		Use:   "add <ref> <url>",
		Short: "Liga a MR (GitLab) ou PR (GitHub) à US",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("precondicao") {
				// Valida antes de ligar: texto inválido não deixa a MR ligada pela metade.
				if _, err := central.NormalizarPrecondicao(precondicao); err != nil {
					return err
				}
			}
			m, criada, err := st.AdicionarMR(ctx, coord, ref, args[1])
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("precondicao") {
				if m, err = st.DefinirPrecondicaoMR(ctx, coord, ref, args[1], precondicao); err != nil {
					return err
				}
			}
			res := struct {
				Criada bool       `json:"criada"`
				MR     central.MR `json:"mr"`
			}{criada, m}
			return a.emit(res, func(w io.Writer) error {
				sufixo := ""
				if !criada {
					sufixo = " (já estava ligada)"
				}
				_, err := fmt.Fprintf(w, "%s%s%s\n", m.URL, iacTexto(m.IaC), sufixo)
				return err
			})
		},
	}
	add.Flags().StringVar(&precondicao, "precondicao", "", "registra a pré-condição da MR em Draft, por exemplo \"Mesclar depois de orq#27\"")
	var limpar bool
	pre := &cobra.Command{
		Use:   "precondicao <ref> <url> [texto]",
		Short: "Registra ou limpa a pré-condição de uma MR em Draft (Mesclar depois de …)",
		Long:  "Registra o que falta para a MR em Draft sair dele. A Central mostra a MR como Draft com pré-condição, distinta de pronta e de Draft comum. Com --limpar, remove. O texto só aparece enquanto a MR está em Draft.",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			texto := ""
			if len(args) == 3 {
				texto = args[2]
			}
			if limpar == (strings.TrimSpace(texto) != "") {
				return &output.Error{Code: "uso", Cause: "informe o texto da pré-condição ou --limpar, não os dois nem nenhum", Recovery: "orq mr precondicao <ref> <url> \"Mesclar depois de orq#27\"", Exit: output.ExitUsage}
			}
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			m, err := st.DefinirPrecondicaoMR(ctx, coord, ref, args[1], texto)
			if err != nil {
				return err
			}
			return a.emit(m, func(w io.Writer) error {
				if m.Precondicao == nil {
					_, err := fmt.Fprintf(w, "pré-condição removida de %s\n", m.URL)
					return err
				}
				_, err := fmt.Fprintf(w, "%s: %s\n", m.URL, *m.Precondicao)
				return err
			})
		},
	}
	pre.Flags().BoolVar(&limpar, "limpar", false, "remove a pré-condição")
	rm := &cobra.Command{
		Use:   "rm <ref> <url>",
		Short: "Desliga a MR da US",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			m, err := st.RemoverMR(ctx, coord, ref, args[1])
			if err != nil {
				return err
			}
			return a.emit(m, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "removida %s\n", m.URL)
				return err
			})
		},
	}
	cmd.AddCommand(add, pre, rm)
	return cmd
}

func (a *App) snapshotCmd() *cobra.Command {
	var encerradas bool
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Estado consolidado em JSON versionado (docs/snapshot.md), sempre em JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			s, err := st.Snapshot(ctx, encerradas)
			if err != nil {
				return err
			}
			return writeJSON(a.Out, s)
		},
	}
	cmd.Flags().BoolVar(&encerradas, "incluir-encerradas", false, "traz também as ondas encerradas")
	// --json é a forma do desenho e da story; não muda nada, o snapshot já é sempre JSON.
	cmd.Flags().Bool("json", false, "aceito por compatibilidade: a saída já é sempre JSON")
	return cmd
}

func (a *App) diarioCmd() *cobra.Command {
	var us string
	var onda int64
	var limite int
	cmd := &cobra.Command{
		Use:   "diario",
		Short: "Eventos gravados (toda escrita gera um), do mais antigo ao mais novo",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			f := central.FiltroDiario{OndaID: onda, Coord: a.flagCoord, Limite: limite}
			var coord *central.Coordenador
			if us != "" {
				ref, err := refs.ParseUS(us)
				if err != nil {
					return usoDe(err)
				}
				f.US = &ref
				if coord, err = a.coordOpcional(ctx, st); err != nil {
					return err
				}
			}
			es, err := st.Diario(ctx, coord, f)
			if err != nil {
				return err
			}
			return a.emit(es, func(w io.Writer) error {
				for _, e := range es {
					if err := textoEvento(w, e); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&us, "us", "", "só os eventos desta US")
	cmd.Flags().Int64Var(&onda, "onda", 0, "só os eventos desta onda")
	cmd.Flags().IntVar(&limite, "limite", 50, "quantos eventos, os mais recentes (0 = todos)")
	return cmd
}

// preparar abre o banco, resolve o coordenador (se houver) e lê a ref da US.
func (a *App) preparar(cmd *cobra.Command, arg string) (ctx context.Context, st api.Central, coord *central.Coordenador, ref refs.US, err error) {
	ctx = cmd.Context()
	if ref, err = refs.ParseUS(arg); err != nil {
		return ctx, nil, nil, ref, usoDe(err)
	}
	if st, err = a.store(ctx); err != nil {
		return
	}
	coord, err = a.coordOpcional(ctx, st)
	return
}
