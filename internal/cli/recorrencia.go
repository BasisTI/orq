package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) usAchadoCmd() *cobra.Command {
	var ciclo, rodada int
	var prURL, classe, severidade, variante, sha, modelo, esforco, familia, evidencia, natureza, justificativa string
	var regressao, falsoAceite, decisaoImediata bool
	cmd := &cobra.Command{
		Use:   "achado <ref>",
		Short: "Registra achado de revisão com classe de causa por PR e avalia escalada",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			n := central.NovoAchadoRevisao{
				Rodada:               rodada,
				PRURL:                prURL,
				ClasseCausa:          classe,
				Severidade:           severidade,
				Variante:             variante,
				Regressao:            regressao,
				FalsoAceite:          falsoAceite,
				AbrirDecisaoImediata: decisaoImediata,
			}
			if cmd.Flags().Changed("natureza") {
				n.Natureza = natureza
			} else if decisaoImediata {
				n.Natureza = central.NaturezaRecorrenciaHumana
			}
			if cmd.Flags().Changed("ciclo") {
				n.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("sha") {
				n.SHA = &sha
			}
			if cmd.Flags().Changed("modelo") {
				n.Modelo = &modelo
			}
			if cmd.Flags().Changed("esforco") {
				n.Esforco = &esforco
			}
			if cmd.Flags().Changed("familia") {
				n.Familia = &familia
			}
			if cmd.Flags().Changed("evidencia") {
				n.Evidencia = &evidencia
			}
			if cmd.Flags().Changed("justificativa") {
				n.Justificativa = &justificativa
			}
			res, err := st.RegistrarAchadoRevisao(ctx, coord, ref, n)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s c%d r%d classe=%s sev=%s natureza=%s ocorrencias=%d acao=%s\n",
					res.Achado.US, res.Achado.Ciclo, res.Achado.Rodada,
					res.Achado.ClasseCausa, res.Achado.Severidade,
					res.Avaliacao.Natureza, res.Avaliacao.OcorrenciasRodadas, res.Avaliacao.Acao)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada (obrigatório)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringVar(&classe, "classe", "", "slug da classe de causa (obrigatória)")
	cmd.Flags().StringVar(&severidade, "severidade", "", "severidade: bloqueante, serio ou menor")
	cmd.Flags().StringVar(&variante, "variante", "", "descrição curta da variante encontrada")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA revisado (7 a 40 hex)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "id do modelo envolvido")
	cmd.Flags().StringVar(&esforco, "esforco", "", "esforço do modelo")
	cmd.Flags().StringVar(&familia, "familia", "", "família do modelo")
	cmd.Flags().BoolVar(&regressao, "regressao", false, "marca o achado como regressão de caso anterior")
	cmd.Flags().BoolVar(&falsoAceite, "falso-aceite", false, "marca o achado como falso aceite (ex.: defeito com CI verde)")
	cmd.Flags().StringVar(&evidencia, "evidencia", "", "evidência curta (até 500 caracteres)")
	cmd.Flags().StringVar(&natureza, "natureza", "", "natureza da recorrência: tecnica ou decisao_humana (omitir preserva comportamento legado para skill anterior)")
	cmd.Flags().StringVar(&justificativa, "justificativa", "", "justificativa verificável da classificação")
	cmd.Flags().BoolVar(&decisaoImediata, "decisao-humana", false, "abre episódio de decisão humana imediatamente (exige --natureza decisao_humana)")
	return cmd
}

func (a *App) usPRAprovarCmd() *cobra.Command {
	var ciclo, rodada, versao int
	var prURL, sha, modelo string
	cmd := &cobra.Command{
		Use:   "pr-aprovar <ref>",
		Short: "Registra aprovação de uma PR específica no SHA atual",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			ap := central.AprovacaoPR{Rodada: rodada, PRURL: prURL, SHA: sha}
			if cmd.Flags().Changed("ciclo") {
				ap.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("versao") {
				ap.Versao = &versao
			}
			if cmd.Flags().Changed("modelo") {
				ap.Modelo = &modelo
			}
			res, err := st.AprovarPR(ctx, coord, ref, ap)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s c%d r%d v%d aprovada pr=%s sha=%s\n", res.US, res.Ciclo, res.Rodada, res.Versao, res.PRURL, res.SHA)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada de aprovação (obrigatório)")
	cmd.Flags().IntVar(&versao, "versao", 0, "versão explícita da entrega/aprovação na rodada (opcional)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA aprovado (obrigatório)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "modelo do revisor que aprovou")
	return cmd
}

func (a *App) usClasseDecisaoCmd() *cobra.Command {
	var ciclo int
	var prURL, classe, escalada, pendencia, item, alternativas, evidencias string
	var resolver bool
	cmd := &cobra.Command{
		Use:   "classe-decisao <ref>",
		Short: "Vincula ou resolve a decisão única de uma classe de defeitos escalada",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			d := central.DecisaoClasse{PRURL: prURL, ClasseCausa: classe, Resolver: resolver}
			if cmd.Flags().Changed("ciclo") {
				d.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("escalada") {
				d.EscaladaCodigo = &escalada
			}
			if cmd.Flags().Changed("pendencia") {
				d.PendenciaChave = &pendencia
			}
			if cmd.Flags().Changed("item") {
				d.ItemCodigo = &item
			}
			if cmd.Flags().Changed("alternativas") {
				d.Alternativas = &alternativas
			}
			if cmd.Flags().Changed("evidencias") {
				d.Evidencias = &evidencias
			}
			res, err := st.RegistrarDecisaoClasse(ctx, coord, ref, d)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s c%d classe=%s escalada=%s status=%s\n", res.US, res.Ciclo, res.ClasseCausa, res.EscaladaCodigo, res.Status)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringVar(&classe, "classe", "", "slug da classe de causa (obrigatória)")
	cmd.Flags().StringVar(&escalada, "escalada", "", "código único da escalada (opcional; padrão: mais recente)")
	cmd.Flags().StringVar(&pendencia, "pendencia", "", "chave da pendência associada (ex.: orq/145#P1)")
	cmd.Flags().StringVar(&item, "item", "", "código do item quando a pendência for um lote consolidado")
	cmd.Flags().StringVar(&alternativas, "alternativas", "", "alternativas de desenho apresentadas")
	cmd.Flags().StringVar(&evidencias, "evidencias", "", "evidências consolidadas da recorrência")
	cmd.Flags().BoolVar(&resolver, "resolver", false, "marca a decisão como resolvida")
	return cmd
}

func (a *App) usClasseRedesenhoCmd() *cobra.Command {
	var ciclo, rodada int
	var prURL, loteID, causa, regra, mudanca, evidencias, validos, invalidos, regressoes string
	var execMod, execFam, revMod, revFam string
	var classes, classesEsperadas, familiasDelta []string
	var incorporarTardia bool
	cmd := &cobra.Command{
		Use:   "classe-redesenho <ref>",
		Short: "Registra redesenho técnico conjunto para classes recorrentes da mesma PR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p := central.RedesenhoTecnico{
				Rodada:             rodada,
				PRURL:              prURL,
				Classes:            classes,
				ClassesEsperadas:   classesEsperadas,
				IncorporarTardia:   incorporarTardia,
				LoteID:             loteID,
				Causa:              causa,
				RegraComportamento: regra,
				MudancaProposta:    mudanca,
				Evidencias:         evidencias,
				ControlesValidos:   validos,
				ControlesInvalidos: invalidos,
				Regressoes:         regressoes,
				ExecutorModelo:     execMod,
				ExecutorFamilia:    execFam,
				RevisorModelo:      revMod,
				RevisorFamilia:     revFam,
				FamiliasDelta:      familiasDelta,
			}
			if cmd.Flags().Changed("ciclo") {
				p.Ciclo = &ciclo
			}
			res, err := st.RegistrarRedesenhoTecnico(ctx, coord, ref, p)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "redesenho=%s episodios=%d replay=%v\n", res.LoteID, len(res.Episodios), res.Replay)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada do redesenho (obrigatório)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringSliceVar(&classes, "classe", nil, "classes técnicas incluídas no redesenho (repetível)")
	cmd.Flags().StringSliceVar(&classesEsperadas, "classes-esperadas", nil, "conjunto fechado esperado da triagem da rodada (repetível)")
	cmd.Flags().BoolVar(&incorporarTardia, "incorporar-tardia", false, "incorpora classe técnica tardia da mesma rodada no mesmo lote de redesenho existente")
	cmd.Flags().StringVar(&loteID, "lote-id", "", "identificador idempotente do redesenho")
	cmd.Flags().StringVar(&causa, "causa", "", "causa raiz")
	cmd.Flags().StringVar(&regra, "regra", "", "regra de comportamento / invariante")
	cmd.Flags().StringVar(&mudanca, "mudanca", "", "mudança proposta")
	cmd.Flags().StringVar(&evidencias, "evidencias", "", "evidências")
	cmd.Flags().StringVar(&validos, "controles-validos", "", "controles válidos")
	cmd.Flags().StringVar(&invalidos, "controles-invalidos", "", "controles inválidos")
	cmd.Flags().StringVar(&regressoes, "regressoes", "", "regressões cobertas")
	cmd.Flags().StringVar(&execMod, "executor-modelo", "", "modelo do executor")
	cmd.Flags().StringVar(&execFam, "executor-familia", "", "família do executor")
	cmd.Flags().StringVar(&revMod, "revisor-modelo", "", "modelo do revisor")
	cmd.Flags().StringVar(&revFam, "revisor-familia", "", "família do revisor")
	cmd.Flags().StringSliceVar(&familiasDelta, "familia-delta", nil, "todas as famílias executoras do delta")
	return cmd
}

func (a *App) usClasseEscalarCmd() *cobra.Command {
	var ciclo, rodada int
	var condicao, prazo string
	var prURL, modo, resultado, novoMod, novoFam, revFam, impedimento, responsavel, proximaAcao string
	var classes, classesEsperadas, familiasDelta []string
	var incorporarTardia bool
	cmd := &cobra.Command{
		Use:   "classe-escalar <ref>",
		Short: "Registra análise independente, troca autorizada de executor ou impedimento técnico",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p := central.EscaladaTecnica{
				Rodada:              rodada,
				PRURL:               prURL,
				Classes:             classes,
				ClassesEsperadas:    classesEsperadas,
				IncorporarTardia:    incorporarTardia,
				Modo:                modo,
				ResultadoAnalise:    resultado,
				NovoExecutorModelo:  novoMod,
				NovoExecutorFamilia: novoFam,
				RevisorFamilia:      revFam,
				FamiliasDelta:       familiasDelta,
				Impedimento:         impedimento,
				Responsavel:         responsavel,
				ProximaAcao:         proximaAcao,
			}
			if cmd.Flags().Changed("ciclo") {
				p.Ciclo = &ciclo
			}
			t, err := prazoEspera(prazo)
			if err != nil {
				return err
			}
			res, err := st.RegistrarEscaladaComReavaliacao(ctx, coord, ref, p, condicao, t)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "modo=%s episodios=%d\n", modo, len(res))
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada da intervenção (obrigatório)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringSliceVar(&classes, "classe", nil, "classes técnicas afetadas (repetível)")
	cmd.Flags().StringSliceVar(&classesEsperadas, "classes-esperadas", nil, "conjunto fechado esperado da triagem da rodada (repetível)")
	cmd.Flags().BoolVar(&incorporarTardia, "incorporar-tardia", false, "incorpora classe técnica tardia da mesma rodada na escalada técnica existente")
	cmd.Flags().StringVar(&modo, "modo", "", "analise_independente, troca_executor ou impedido")
	cmd.Flags().StringVar(&resultado, "resultado-analise", "", "resultado comprovado da análise técnica independente")
	cmd.Flags().StringVar(&novoMod, "novo-executor-modelo", "", "modelo do novo executor autorizado")
	cmd.Flags().StringVar(&novoFam, "novo-executor-familia", "", "família do novo executor autorizado")
	cmd.Flags().StringVar(&revFam, "revisor-familia", "", "família do revisor independente")
	cmd.Flags().StringSliceVar(&familiasDelta, "familia-delta", nil, "todas as famílias executoras do delta")
	cmd.Flags().StringVar(&impedimento, "impedimento", "", "motivo do impedimento técnico")
	cmd.Flags().StringVar(&responsavel, "responsavel", "", "responsável pelo próximo passo")
	cmd.Flags().StringVar(&condicao, "condicao", "", "condição de reavaliação")
	cmd.Flags().StringVar(&prazo, "reavaliar-em", "", "prazo RFC3339")
	cmd.Flags().StringVar(&proximaAcao, "proxima-acao", "", "próxima ação objetiva")
	return cmd
}

func (a *App) usClasseAuditarLegadaCmd() *cobra.Command {
	var ciclo int
	var prURL, escalada, classificacao, evidencia string
	cmd := &cobra.Command{
		Use:   "classe-auditar-legada <ref>",
		Short: "Audita e classifica explicitamente a elegibilidade técnica de um episódio legado migrado",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p := central.AuditoriaLegada{
				PRURL:          prURL,
				EscaladaCodigo: escalada,
				Classificacao:  classificacao,
				Evidencia:      evidencia,
			}
			if cmd.Flags().Changed("ciclo") {
				p.Ciclo = &ciclo
			}
			res, err := st.AuditarLegadaTecnica(ctx, coord, ref, p)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "escalada=%s elegibilidade=%s\n", res.EscaladaCodigo, res.ElegibilidadeTecnica)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringVar(&escalada, "escalada", "", "código da escalada legada (obrigatório)")
	cmd.Flags().StringVar(&classificacao, "classificacao", "", "tecnica_confirmada, humana_genuina ou ambigua")
	cmd.Flags().StringVar(&evidencia, "evidencia", "", "evidência auditada da classificação (obrigatória)")
	return cmd
}

func (a *App) usClasseReconciliarCmd() *cobra.Command {
	var ciclo, rodada int
	var opID, prURL, motivo string
	var itensRaw []string
	cmd := &cobra.Command{
		Use:   "classe-reconciliar <ref>",
		Short: "Reconcilia seletiva e atomicamente episódios técnicos legados sem resposta humana",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			itens := make([]central.ItemReconciliacao, 0, len(itensRaw))
			for _, raw := range itensRaw {
				partes := strings.Split(raw, "=")
				if len(partes) != 2 {
					return usoDe(fmt.Errorf("--item %q inválido: use <escalada_codigo>=<pendencia_chave>[:<versao>]", raw))
				}
				pendPart := partes[1]
				ver := 0
				if idx := strings.LastIndex(pendPart, ":"); idx > 0 {
					var errV error
					if _, errV = fmt.Sscanf(pendPart[idx+1:], "%d", &ver); errV != nil {
						return usoDe(fmt.Errorf("versão inválida em --item %q", raw))
					}
					pendPart = pendPart[:idx]
				}
				itens = append(itens, central.ItemReconciliacao{
					EscaladaCodigo:         strings.TrimSpace(partes[0]),
					PendenciaChave:         strings.TrimSpace(pendPart),
					RespostaVersaoEsperada: ver,
				})
			}
			p := central.PedidoReconciliacaoTecnica{
				OpID:   opID,
				Rodada: rodada,
				PRURL:  prURL,
				Motivo: motivo,
				Itens:  itens,
			}
			if cmd.Flags().Changed("ciclo") {
				p.Ciclo = &ciclo
			}
			res, err := st.ReconciliarClassesTecnicas(ctx, coord, ref, p)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "op=%s reconciliados=%d replay=%v\n", res.OpID, len(res.Reconciliados), res.Replay)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&opID, "op-id", "", "identificador idempotente da operação (obrigatório)")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada auditada (obrigatório)")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR ou MR (obrigatória)")
	cmd.Flags().StringVar(&motivo, "motivo", "", "motivo auditável da reconciliação (obrigatório)")
	cmd.Flags().StringSliceVar(&itensRaw, "item", nil, "par <escalada_codigo>=<pendencia_chave>[:<versao_esperada>] (repetível)")
	return cmd
}

func (a *App) usRecorrenciaCmd() *cobra.Command {
	var onda int64
	var ciclo int
	var prURL string
	cmd := &cobra.Command{
		Use:   "recorrencia [<ref>]",
		Short: "Consulta achados, avaliações por classe/PR, PRs aprovadas e decisões",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			f := central.FiltroRecorrencia{OndaID: onda, Ciclo: ciclo, PRURL: prURL}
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
			rel, err := st.ConsultarRecorrencia(ctx, coord, f)
			if err != nil {
				return err
			}
			return a.emit(rel, func(w io.Writer) error {
				if len(rel.Avaliacoes) == 0 && len(rel.PRsAprovadas) == 0 {
					_, err := fmt.Fprintln(w, "sem achados por classe ou PRs aprovadas para o filtro")
					return err
				}
				for _, av := range rel.Avaliacoes {
					if _, err := fmt.Fprintf(w, "classe=%s pr=%s ocorrencias=%d acao=%s modelos=%s\n",
						av.ClasseCausa, av.PRURL, av.OcorrenciasRodadas, av.Acao, strings.Join(av.ModelosEnvolvidos, ",")); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().Int64Var(&onda, "onda", 0, "filtra pelo id da onda")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "filtra pelo ciclo")
	cmd.Flags().StringVar(&prURL, "pr", "", "filtra por URL da PR/MR")
	return cmd
}
