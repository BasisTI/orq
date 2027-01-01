package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/spf13/cobra"
)

func (a *App) metricasResumoCmd() *cobra.Command {
	var projeto, de, ate string
	var onda int64
	cmd := &cobra.Command{
		Use:   "resumo",
		Short: "Exibe estatísticas consolidadas (tempos, ociosidade, qualidade e saúde operacional)",
		Long: "Consulta o resumo consolidado dos 4 blocos de observabilidade (tempos P50/P90, " +
			"ociosidade e espera humana, qualidade/rodadas e saúde operacional) com lacunas explícitas. " +
			"Desenvolvedor vê apenas o próprio recorte; Gerente vê toda a operação.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			rel, err := st.ConsultarEstatisticasConsolidadas(ctx, central.FiltroEstatisticas{
				Projeto: projeto,
				OndaID:  onda,
				De:      de,
				Ate:     ate,
			})
			if err != nil {
				return err
			}
			return a.emit(rel, func(w io.Writer) error { return textoEstatisticasConsolidadas(w, rel) })
		},
	}
	cmd.Flags().StringVar(&projeto, "projeto", "", "filtra pelo slug do projeto Taiga")
	cmd.Flags().Int64Var(&onda, "onda", 0, "filtra pelo id da onda")
	cmd.Flags().StringVar(&de, "de", "", "início do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().StringVar(&ate, "ate", "", "fim do período (YYYY-MM-DD ou RFC 3339 UTC)")
	return cmd
}

func formatarPercentisTexto(p central.PercentisSegundos, unidade string) string {
	if p.Amostras == 0 || p.P50S == nil || p.P90S == nil {
		return "sem amostras"
	}
	if unidade == "s" {
		return fmt.Sprintf("n=%d  P50=%s  P90=%s", p.Amostras, formatarDuracaoSeg(*p.P50S), formatarDuracaoSeg(*p.P90S))
	}
	return fmt.Sprintf("n=%d  P50=%d  P90=%d", p.Amostras, *p.P50S, *p.P90S)
}

func formatarDuracaoSeg(seg int64) string {
	if seg < 60 {
		return fmt.Sprintf("%ds", seg)
	}
	if seg < 3600 {
		return fmt.Sprintf("%dm%02ds", seg/60, seg%60)
	}
	return fmt.Sprintf("%dh%02dm", seg/3600, (seg%3600)/60)
}

func textoEstatisticasConsolidadas(w io.Writer, rel central.RelatorioEstatisticas) error {
	escopo := "próprio"
	if rel.Global {
		escopo = "global (toda a operação)"
	}
	fmt.Fprintf(w, "Estatísticas consolidadas — escopo: %s\n", escopo)
	var filtros []string
	if rel.Filtro.Projeto != "" {
		filtros = append(filtros, "projeto="+rel.Filtro.Projeto)
	}
	if rel.Filtro.OndaID > 0 {
		filtros = append(filtros, fmt.Sprintf("onda=#%d", rel.Filtro.OndaID))
	}
	if rel.Filtro.De != "" {
		filtros = append(filtros, "de="+rel.Filtro.De)
	}
	if rel.Filtro.Ate != "" {
		filtros = append(filtros, "ate="+rel.Filtro.Ate)
	}
	if len(filtros) > 0 {
		fmt.Fprintf(w, "Filtros: %s\n", strings.Join(filtros, " · "))
	}

	fmt.Fprintln(w, "\n1. Tempos e latências")
	fmt.Fprintf(w, "  Ondas encerradas: %s\n", formatarPercentisTexto(rel.Tempos.OndaDuracao, "s"))
	fmt.Fprintf(w, "  Ciclo de US:      %s\n", formatarPercentisTexto(rel.Tempos.USCicloDuracao, "s"))
	fmt.Fprintf(w, "  CI (pipelines):   %s\n", formatarPercentisTexto(rel.Tempos.CIDuracao, "s"))
	for _, ep := range rel.Tempos.ExecucaoPorPapel {
		fmt.Fprintf(w, "  Execução %-14s %s\n", ep.Papel+":", formatarPercentisTexto(ep.Duracao, "s"))
	}

	fmt.Fprintln(w, "\n2. Ociosidade e espera humana")
	fmt.Fprintf(w, "  Pendências abertas: %d  (respondidas aguardando resolução: %d)\n", rel.Ociosidade.PendenciasAbertas, rel.Ociosidade.PendenciasRespondidas)
	if rel.Ociosidade.MaiorIdadePendenciaS != nil {
		fmt.Fprintf(w, "  Maior idade de pendência aberta: %s\n", formatarDuracaoSeg(*rel.Ociosidade.MaiorIdadePendenciaS))
	}
	fmt.Fprintf(w, "  Espera até resposta:  %s\n", formatarPercentisTexto(rel.Ociosidade.PendenciaAteResposta, "s"))
	fmt.Fprintf(w, "  Espera até resolução: %s\n", formatarPercentisTexto(rel.Ociosidade.PendenciaAteResolucao, "s"))
	fmt.Fprintf(w, "  Workers ociosos: %d", rel.Ociosidade.WorkersOciosos)
	if rel.Ociosidade.MaiorOciosidadeWorkerS != nil {
		fmt.Fprintf(w, " (maior ociosidade: %s)", formatarDuracaoSeg(*rel.Ociosidade.MaiorOciosidadeWorkerS))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  US em espera: %d  ·  Esperas técnicas abertas: %d\n", rel.Ociosidade.USEmEspera, rel.Ociosidade.EsperasTecnicasAbertas)

	fmt.Fprintln(w, "\n3. Qualidade e rodadas")
	fmt.Fprintf(w, "  Rodadas: %d (aprovadas=%d, devolvidas=%d, bloqueadas=%d, falhas=%d)\n",
		rel.Qualidade.RodadasRevisao, rel.Qualidade.Aprovadas, rel.Qualidade.Devolvidas, rel.Qualidade.Bloqueadas, rel.Qualidade.Falhas)
	fmt.Fprintf(w, "  Achados: bloqueante=%d, serio=%d, menor=%d\n",
		rel.Qualidade.Achados.Bloqueante, rel.Qualidade.Achados.Serio, rel.Qualidade.Achados.Menor)
	fmt.Fprintf(w, "  Recorrências: técnica=%d, decisão_humana=%d, trocas_executor=%d\n",
		rel.Qualidade.RecorrenciasTecnicas, rel.Qualidade.RecorrenciasDecisaoHumana, rel.Qualidade.TrocasExecutor)
	if rel.Qualidade.TaxaPrimeiraRodadaPct != nil {
		fmt.Fprintf(w, "  Aprovações: 1ª rodada=%d, múltiplas=%d (%.1f%% na 1ª rodada)\n",
			rel.Qualidade.AprovacoesPrimeiraRodada, rel.Qualidade.AprovacoesMultiplas, *rel.Qualidade.TaxaPrimeiraRodadaPct)
	}
	fmt.Fprintf(w, "  Rodadas até aprovação: %s\n", formatarPercentisTexto(rel.Qualidade.RodadasAteAprovacao, ""))

	fmt.Fprintln(w, "\n4. Saúde operacional")
	fmt.Fprintf(w, "  Ondas ativas: %d  ·  Workers ativos: %d\n", rel.Saude.OndasAtivas, rel.Saude.WorkersAtivos)
	fmt.Fprintf(w, "  Envios de worker: %d (falhas=%d)\n", rel.Saude.WorkerEnviosTotal, rel.Saude.WorkerEnviosFalha)
	fmt.Fprintf(w, "  Máquinas: online=%d, offline=%d  ·  Reinícios de daemon: %d\n",
		rel.Saude.MaquinasOnline, rel.Saude.MaquinasOffline, rel.Saude.DaemonReinicios)
	if len(rel.Saude.DaemonErrosPorSubsistema) > 0 {
		subs := make([]string, 0, len(rel.Saude.DaemonErrosPorSubsistema))
		for k := range rel.Saude.DaemonErrosPorSubsistema {
			subs = append(subs, k)
		}
		sort.Strings(subs)
		var partes []string
		for _, k := range subs {
			partes = append(partes, fmt.Sprintf("%s=%d", k, rel.Saude.DaemonErrosPorSubsistema[k]))
		}
		fmt.Fprintf(w, "  Erros do daemon: %s\n", strings.Join(partes, ", "))
	}
	if srv := rel.Saude.Servidor; srv != nil {
		fmt.Fprintf(w, "  Servidor: uptime=%s  ·  HTTP=%d (5xx=%d)\n",
			formatarDuracaoSeg(srv.UptimeSegundos), srv.HTTPRequisicoes, srv.HTTPErros5xx)
		for _, it := range srv.IntegracoesServidor {
			fmt.Fprintf(w, "  Integração servidor %-8s ok=%d erro=%d\n", it.Integracao+":", it.OK, it.Erro)
		}
	}
	if len(rel.Lacunas) > 0 {
		fmt.Fprintln(w, "\nLacunas no recorte:")
		for _, l := range rel.Lacunas {
			fmt.Fprintf(w, "  - %s\n", l)
		}
	}
	return nil
}
