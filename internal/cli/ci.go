package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) ciCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ci",
		Short: "Observação consolidada, assinantes, sinais antecipados e métricas de CI",
	}
	cmd.AddCommand(
		a.ciAssinarCmd(),
		a.ciCancelarCmd(),
		a.ciAssinaturasCmd(),
		a.ciSinaisCmd(),
		a.ciMetricasCmd(),
	)
	return cmd
}

func (a *App) ciAssinarCmd() *cobra.Command {
	var assinante, pane, usRef, jobs string
	cmd := &cobra.Command{
		Use:   "assinar <url-mr>",
		Short: "Assina a observação consolidada de CI de uma MR/PR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(cmd.Context(), st)
			if err != nil {
				return err
			}
			req := central.AssinaturaCI{
				MRURL:            args[0],
				Assinante:        assinante,
				PaneID:           pane,
				JobsObrigatorios: jobs,
			}
			if strings.TrimSpace(usRef) != "" {
				u, err := refs.ParseUS(usRef)
				if err != nil {
					return usoDe(err)
				}
				req.USProjeto, req.USRef = u.Projeto, u.Ref
			}
			out, err := st.AssinarCI(cmd.Context(), coord, req)
			if err != nil {
				return err
			}
			return a.emit(out, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "assinatura de CI ativa: %s %s#%d assinante=%s\n", out.Forja, out.Projeto, out.MRIID, out.Assinante)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&assinante, "assinante", "", "identificador do assinante (padrão: coordenador corrente)")
	cmd.Flags().StringVar(&pane, "pane", "", "pane do Herdr para entrega de avisos (padrão: pane do coordenador)")
	cmd.Flags().StringVar(&usRef, "us", "", "US associada (projeto/ref ou TG-ref)")
	cmd.Flags().StringVar(&jobs, "jobs-obrigatorios", "", "CSV de nomes de jobs obrigatórios (vazio = todos com allow_failure=false)")
	return cmd
}

func (a *App) ciCancelarCmd() *cobra.Command {
	var assinante string
	cmd := &cobra.Command{
		Use:   "cancelar <url-mr>",
		Short: "Cancela a assinatura de CI de um assinante numa MR/PR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			forja, instancia, mr, err := central.ForjaInstanciaDeURL(args[0])
			if err != nil {
				return usoDe(err)
			}
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(cmd.Context(), st)
			if err != nil {
				return err
			}
			if err := st.CancelarAssinaturaCI(cmd.Context(), coord, forja, instancia, mr.ProjetoPath, mr.IID, assinante); err != nil {
				return err
			}
			res := map[string]any{"forja": forja, "instancia": instancia, "projeto": mr.ProjetoPath, "mr_iid": mr.IID, "assinante": assinante, "ativa": false}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "assinatura cancelada: %s %s/%s#%d\n", forja, instancia, mr.ProjetoPath, mr.IID)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&assinante, "assinante", "", "identificador do assinante (padrão: coordenador corrente)")
	return cmd
}

func (a *App) ciAssinaturasCmd() *cobra.Command {
	var mrURL, assinante string
	var todas bool
	cmd := &cobra.Command{
		Use:   "assinaturas",
		Short: "Lista assinaturas de observação de CI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			lista, err := st.ListarAssinaturasCI(cmd.Context(), central.FiltroAssinaturasCI{
				MRURL:     mrURL,
				Assinante: assinante,
				SoAtivas:  !todas,
			})
			if err != nil {
				return err
			}
			return a.emit(lista, func(w io.Writer) error {
				if len(lista) == 0 {
					_, err := fmt.Fprintln(w, "nenhuma assinatura de CI")
					return err
				}
				for _, x := range lista {
					estado := "ativa"
					if !x.Ativa {
						estado = "cancelada"
					}
					if _, err := fmt.Fprintf(w, "%s %s#%d  assinante=%s  %s\n", x.Forja, x.Projeto, x.MRIID, x.Assinante, estado); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&mrURL, "mr", "", "filtrar pela URL da MR/PR")
	cmd.Flags().StringVar(&assinante, "assinante", "", "filtrar pelo assinante")
	cmd.Flags().BoolVar(&todas, "todas", false, "incluir assinaturas canceladas")
	return cmd
}

func (a *App) ciSinaisCmd() *cobra.Command {
	var mrURL, sha, job string
	var pipelineID int64
	cmd := &cobra.Command{
		Use:   "sinais",
		Short: "Lista sinais antecipados de falha obrigatória registrados",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			lista, err := st.ListarSinaisCI(cmd.Context(), central.FiltroSinaisCI{
				MRURL:      mrURL,
				SHA:        sha,
				PipelineID: pipelineID,
				Job:        job,
			})
			if err != nil {
				return err
			}
			return a.emit(lista, func(w io.Writer) error {
				if len(lista) == 0 {
					_, err := fmt.Fprintln(w, "nenhum sinal de CI registrado")
					return err
				}
				for _, s := range lista {
					shaCurto := s.SHA
					if len(shaCurto) > 8 {
						shaCurto = shaCurto[:8]
					}
					if _, err := fmt.Fprintf(w, "%s#%d  pipeline=%d  sha=%s  job=%s (t%d)  %s\n",
						s.Projeto, s.MRIID, s.PipelineID, shaCurto, s.Job, s.Tentativa, s.DetectadoEm); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&mrURL, "mr", "", "filtrar pela URL da MR/PR")
	cmd.Flags().StringVar(&sha, "sha", "", "filtrar pelo SHA")
	cmd.Flags().Int64Var(&pipelineID, "pipeline", 0, "filtrar pelo ID da pipeline")
	cmd.Flags().StringVar(&job, "job", "", "filtrar pelo nome do job")
	return cmd
}

func (a *App) ciMetricasCmd() *cobra.Command {
	var forja, projeto, de, ate string
	var mrIID int
	cmd := &cobra.Command{
		Use:   "metricas",
		Short: "Consulta métricas de CI (fila, primeira falha obrigatória e término da pipeline)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.store(cmd.Context())
			if err != nil {
				return err
			}
			rel, err := st.ConsultarMetricasCI(cmd.Context(), central.FiltroMetricasCI{
				Forja:   forja,
				Projeto: projeto,
				MRIID:   mrIID,
				De:      de,
				Ate:     ate,
			})
			if err != nil {
				return err
			}
			return a.emit(rel, func(w io.Writer) error {
				r := rel.Resumo
				fmtSeg := func(v *int64) string {
					if v == nil {
						return "-"
					}
					return fmt.Sprintf("%ds", *v)
				}
				_, err := fmt.Fprintf(w, "observações: %d (aceitas=%d reprovadas=%d sem_analise=%d inconclusivas=%d obsoletas=%d pendentes=%d)  sinais=%d\nfila: média=%s max=%s  primeira_falha: média=%s max=%s  duração: média=%s max=%s\n",
					r.TotalObservacoes, r.Aceitas, r.Reprovadas, r.SemAnalise, r.Inconclusivas, r.Obsoletas, r.Pendentes, r.TotalSinais,
					fmtSeg(r.FilaMediaS), fmtSeg(r.FilaMaxS),
					fmtSeg(r.PrimeiraFalhaMediaS), fmtSeg(r.PrimeiraFalhaMaxS),
					fmtSeg(r.DuracaoTotalMediaS), fmtSeg(r.DuracaoTotalMaxS))
				return err
			})
		},
	}
	cmd.Flags().StringVar(&forja, "forja", "", "filtrar por forja (gitlab ou github)")
	cmd.Flags().StringVar(&projeto, "projeto", "", "filtrar por projeto")
	cmd.Flags().IntVar(&mrIID, "mr", 0, "filtrar pelo número da MR/PR")
	cmd.Flags().StringVar(&de, "de", "", "início do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().StringVar(&ate, "ate", "", "fim do período (YYYY-MM-DD ou RFC 3339 UTC)")
	return cmd
}
