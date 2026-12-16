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
	var prURL, classe, severidade, variante, sha, modelo, esforco, familia, evidencia string
	var regressao, falsoAceite bool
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
				Rodada:      rodada,
				PRURL:       prURL,
				ClasseCausa: classe,
				Severidade:  severidade,
				Variante:    variante,
				Regressao:   regressao,
				FalsoAceite: falsoAceite,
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
			res, err := st.RegistrarAchadoRevisao(ctx, coord, ref, n)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s c%d r%d classe=%s sev=%s ocorrencias=%d acao=%s\n",
					res.Achado.US, res.Achado.Ciclo, res.Achado.Rodada,
					res.Achado.ClasseCausa, res.Achado.Severidade,
					res.Avaliacao.OcorrenciasRodadas, res.Avaliacao.Acao)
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
	var prURL, classe, escalada, pendencia, alternativas, evidencias string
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
	cmd.Flags().StringVar(&alternativas, "alternativas", "", "alternativas de desenho apresentadas")
	cmd.Flags().StringVar(&evidencias, "evidencias", "", "evidências consolidadas da recorrência")
	cmd.Flags().BoolVar(&resolver, "resolver", false, "marca a decisão como resolvida")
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
