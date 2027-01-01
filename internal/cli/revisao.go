package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) usRevisaoCmd() *cobra.Command {
	var rodada, ciclo int
	var reservaID, geracao int64
	var pane, resultado, sha, modelo, esforco, familia, achadosStr, causa, obs string
	var corrigirHistorico bool
	cmd := &cobra.Command{
		Use:   "revisao <ref>",
		Short: "Registra (ou corrige) uma rodada de revisão da US com achados, modelo e causa",
		Long: "Registra o resultado de uma rodada de revisão da US (aprovada, devolvida, bloqueada ou falhou), " +
			"com totais de achados por severidade (--achados bloqueante=N,serio=N,menor=N ou --achados 0 para zero achados; " +
			"omitir --achados grava informação ausente), SHA, modelo efetivo, esforço, família e causa de retorno separadamente. " +
			"Reenvio idêntico da mesma (US, ciclo, rodada) é idempotente; mudança de campo atualiza sem dupla contagem.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			n := central.NovaRevisao{Rodada: rodada, Resultado: resultado}
			if cmd.Flags().Changed("ciclo") {
				n.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("reserva") {
				n.ReservaID = &reservaID
			}
			if cmd.Flags().Changed("geracao") {
				n.Geracao = &geracao
			}
			if cmd.Flags().Changed("pane") {
				n.Pane = &pane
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
			if cmd.Flags().Changed("achados") {
				ach, err := central.ParseAchados(achadosStr)
				if err != nil {
					return err
				}
				n.Achados = ach
			}
			if cmd.Flags().Changed("causa-retorno") {
				n.CausaRetorno = &causa
			}
			if cmd.Flags().Changed("observacao") {
				n.Observacao = &obs
			}
			n.CorrigirHistorico = corrigirHistorico
			res, err := st.RegistrarRevisao(ctx, coord, ref, n)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				sufixo := ""
				switch {
				case res.Atualizada:
					sufixo = " (atualizada)"
				case !res.Criada:
					sufixo = " (sem mudança)"
				}
				r := res.Revisao
				achTxt := "achados=ausente"
				if r.Achados != nil {
					achTxt = fmt.Sprintf("achados=B:%d S:%d M:%d", r.Achados.Bloqueante, r.Achados.Serio, r.Achados.Menor)
				}
				extra := ""
				if r.CausaRetorno != nil {
					extra += " causa=" + q(*r.CausaRetorno)
				}
				if r.Modelo != nil {
					extra += " modelo=" + q(*r.Modelo)
				}
				_, err := fmt.Fprintf(w, "%s c%d r%d %s %s%s%s\n", r.US, r.Ciclo, r.Rodada, r.Resultado, achTxt, extra, sufixo)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada de revisão (1, 2…)")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().Int64Var(&reservaID, "reserva", 0, "id da reserva da tentativa produtora")
	cmd.Flags().Int64Var(&geracao, "geracao", 0, "geração da reserva da tentativa produtora")
	cmd.Flags().StringVar(&pane, "pane", "", "pane da tentativa produtora (ex.: w1:p31)")
	cmd.Flags().StringVar(&resultado, "resultado", "", "resultado: aprovada, devolvida, bloqueada ou falhou")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA do commit revisado (7 a 40 hex)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "id do modelo efetivo do revisor")
	cmd.Flags().StringVar(&esforco, "esforco", "", "nível de esforço do revisor")
	cmd.Flags().StringVar(&familia, "familia", "", "família do modelo (padrão: derivada do --modelo)")
	cmd.Flags().StringVar(&achadosStr, "achados", "", "totais por severidade: bloqueante=N,serio=N,menor=N ou 0")
	cmd.Flags().StringVar(&causa, "causa-retorno", "", "causa do retorno: codigo, ci, rebase, evidencia_insuficiente, escopo, spec, outro")
	cmd.Flags().StringVar(&obs, "observacao", "", "observação curta (até 500 caracteres)")
	cmd.Flags().BoolVar(&corrigirHistorico, "corrigir-historico", false, "autoriza explicitamente corrigir uma rodada histórica já encerrada")
	return cmd
}

func (a *App) usEventoCmd() *cobra.Command {
	var ciclo, rodada int
	var chave, origem, observado, papel, modelo, esforco, familia, sha, referencia, causa, obs string
	cmd := &cobra.Command{
		Use:   "evento <ref> <tipo>",
		Short: "Registra um evento idempotente de telemetria de tempos ou causas da US",
		Long: "Registra um marco de ciclo de vida da US: elegivel, despacho, fim_testes, relatorio_disponivel, " +
			"revisao_inicio, revisao_fim, bloqueio, resposta ou retomada. " +
			"A chave (--chave) garante idempotência: reenvios com o mesmo (US, tipo, chave) não duplicam.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			n := central.NovoEventoTelemetria{Tipo: args[1], Chave: chave}
			if cmd.Flags().Changed("ciclo") {
				n.Ciclo = &ciclo
			}
			if cmd.Flags().Changed("rodada") {
				n.Rodada = &rodada
			}
			if cmd.Flags().Changed("origem") {
				n.OrigemEm = &origem
			}
			if cmd.Flags().Changed("observado") {
				n.ObservadoEm = &observado
			}
			if cmd.Flags().Changed("papel") {
				n.Papel = &papel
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
			if cmd.Flags().Changed("sha") {
				n.SHA = &sha
			}
			if cmd.Flags().Changed("referencia") {
				n.Referencia = &referencia
			}
			if cmd.Flags().Changed("causa") {
				n.Causa = &causa
			}
			if cmd.Flags().Changed("observacao") {
				n.Observacao = &obs
			}
			res, err := st.RegistrarTelemetria(ctx, coord, ref, n)
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				sufixo := ""
				if !res.Criado {
					sufixo = " (já registrado)"
				}
				e := res.Evento
				_, err := fmt.Fprintf(w, "%s c%d %s chave=%s%s\n", e.US, e.Ciclo, e.Tipo, q(e.Chave), sufixo)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&chave, "chave", "", "chave determinística de idempotência (obrigatória)")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US (padrão: ciclo atual)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "rodada associada (1, 2…)")
	cmd.Flags().StringVar(&origem, "origem", "", "horário de origem do evento em RFC 3339 (opcional)")
	cmd.Flags().StringVar(&observado, "observado", "", "horário de observação em RFC 3339 (padrão: agora)")
	cmd.Flags().StringVar(&papel, "papel", "", "papel: planejamento, implementacao ou revisao")
	cmd.Flags().StringVar(&modelo, "modelo", "", "id do modelo efetivo")
	cmd.Flags().StringVar(&esforco, "esforco", "", "nível de esforço")
	cmd.Flags().StringVar(&familia, "familia", "", "família do modelo (padrão: derivada do --modelo)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA associado")
	cmd.Flags().StringVar(&referencia, "referencia", "", "referência para parear bloqueio/resposta/retomada (ex. TG-87#P1)")
	cmd.Flags().StringVar(&causa, "causa", "", "causa do evento ou bloqueio")
	cmd.Flags().StringVar(&obs, "observacao", "", "observação curta (até 500 caracteres)")
	return cmd
}

func (a *App) metricasCmd() *cobra.Command {
	var projeto, de, ate, modelo, familia, us string
	var onda, compararOnda int64
	cmd := &cobra.Command{
		Use:   "metricas",
		Short: "Consulta achados por modelo/projeto/período, rodadas até aprovação, espera de CI, P50/P90 e lacunas",
		Long: "Consulta revisões e tempos por ciclo usando união de intervalos (sem dupla contagem de esperas sobrepostas). " +
			"Filtros por --modelo ou --familia selecionam os ciclos em que o modelo/família atuou e medem todos os marcos " +
			"desses ciclos. Os percentis P50/P90 de ciclo incluem apenas ciclos completos (com marco inicial, conclusão " +
			"comprovada no recorte, sem truncamento em --de/--ate e com todos os pares de despacho, revisão e bloqueio fechados).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			f := central.FiltroMetricas{
				Projeto: projeto,
				De:      de,
				Ate:     ate,
				Modelo:  modelo,
				Familia: familia,
				OndaID:  onda,
			}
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
			rel, err := st.ConsultarMetricas(ctx, coord, f)
			if err != nil {
				return err
			}
			if compararOnda != 0 {
				if onda == 0 {
					return usoErr("--comparar-onda exige --onda explícita para evitar misturar a linha de base no recorte atual")
				}
				if onda == compararOnda {
					return usoErr("--onda e --comparar-onda devem ser ondas distintas")
				}
				if de != "" || ate != "" {
					return usoErr("--comparar-onda não pode ser combinado com --de/--ate")
				}
				oAtual, err := st.VerOnda(ctx, onda)
				if err != nil {
					return err
				}
				oBase, err := st.VerOnda(ctx, compararOnda)
				if err != nil {
					return err
				}
				fBase := f
				fBase.OndaID = compararOnda
				base, err := st.ConsultarMetricas(ctx, coord, fBase)
				if err != nil {
					return err
				}
				comp := central.CompararRelatorios(onda, compararOnda, oAtual.AutorizacaoAte, oBase.AutorizacaoAte, rel, base)
				saida := struct {
					Atual      central.RelatorioMetricas  `json:"atual"`
					Base       central.RelatorioMetricas  `json:"base"`
					Comparacao central.ComparacaoMetricas `json:"comparacao"`
				}{Atual: rel, Base: base, Comparacao: comp}
				return a.emit(saida, func(w io.Writer) error { return textoComparacaoMetricas(w, comp) })
			}
			return a.emit(rel, func(w io.Writer) error { return textoMetricas(w, rel) })
		},
	}
	cmd.Flags().StringVar(&projeto, "projeto", "", "filtra pelo slug do projeto Taiga")
	cmd.Flags().StringVar(&de, "de", "", "início do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().StringVar(&ate, "ate", "", "fim do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "filtra pelo id do modelo")
	cmd.Flags().StringVar(&familia, "familia", "", "filtra pela família do modelo (claude, gpt, gemini…)")
	cmd.Flags().Int64Var(&onda, "onda", 0, "filtra pelo id da onda")
	cmd.Flags().Int64Var(&compararOnda, "comparar-onda", 0, "compara com a onda de linha de base usando o mesmo recorte")
	cmd.Flags().StringVar(&us, "us", "", "filtra por uma US")
	cmd.AddCommand(a.metricasConsumoCmd(), a.metricasAcompanhamentoCmd(), a.metricasResumoCmd())
	return cmd
}

func textoMetricas(w io.Writer, rel central.RelatorioMetricas) error {
	for _, c := range rel.Classificacoes {
		if err := textoClassificacao(w, c); err != nil {
			return err
		}
	}
	if len(rel.PorModelo) == 0 && len(rel.Ciclos) == 0 && len(rel.Classificacoes) == 0 {
		_, err := fmt.Fprintln(w, "sem dados de revisão ou telemetria para o filtro informado")
		return err
	}
	if len(rel.PorModelo) > 0 {
		if _, err := fmt.Fprintln(w, "Por modelo:"); err != nil {
			return err
		}
		for _, m := range rel.PorModelo {
			nome := ou(m.Modelo)
			if m.Esforco != nil {
				nome += " " + q(*m.Esforco)
			}
			if m.Familia != nil {
				nome += " [" + q(*m.Familia) + "]"
			}
			causas := formatarCausas(m.CausasRetorno)
			if _, err := fmt.Fprintf(w, "  %s  rodadas=%d (aprov=%d dev=%d bloq=%d falha=%d)  achados=B:%d S:%d M:%d (inf=%d aus=%d zero=%d)%s\n",
				nome, m.Rodadas, m.Aprovadas, m.Devolvidas, m.Bloqueadas, m.Falhas,
				m.Achados.Bloqueante, m.Achados.Serio, m.Achados.Menor,
				m.ComAchadosInformados, m.SemAchadosInformados, m.AprovadasZeroAchados, causas); err != nil {
				return err
			}
		}
	}
	if len(rel.USRodadas) > 0 {
		if _, err := fmt.Fprintln(w, "Rodadas por US:"); err != nil {
			return err
		}
		for _, u := range rel.USRodadas {
			aprov := "pendente"
			if u.Aprovada && u.RodadasAteAprovacao != nil {
				aprov = fmt.Sprintf("aprovada em %d", *u.RodadasAteAprovacao)
			}
			if _, err := fmt.Fprintf(w, "  %s c%d  rodadas=%d  %s%s\n", u.US, u.Ciclo, u.Rodadas, aprov, formatarCausas(u.CausasRetorno)); err != nil {
				return err
			}
		}
	}
	if len(rel.PorClasse) > 0 {
		if _, err := fmt.Fprintln(w, "Por classe de causa:"); err != nil {
			return err
		}
		for _, cl := range rel.PorClasse {
			if _, err := fmt.Fprintf(w, "  %s (%s)  rodadas=%d achados=%d reg=%d falso_aceite=%d escaladas=%d decisoes=%d ate_decisao=%s\n",
				cl.ClasseCausa, cl.PRURL, cl.Rodadas, cl.Ocorrencias, cl.Regressoes, cl.FalsosAceites, cl.EscaladasClasse, cl.DecisoesDesenho, fmtSeg(cl.TempoAteDecisaoS)); err != nil {
				return err
			}
		}
	}
	if len(rel.Ciclos) > 0 {
		if _, err := fmt.Fprintln(w, "Tempos por ciclo (união de intervalos):"); err != nil {
			return err
		}
		for _, c := range rel.Ciclos {
			estadoCiclo := ""
			if !c.CicloCompleto {
				estadoCiclo = " parcial"
			}
			if _, err := fmt.Fprintf(w, "  %s c%d  fila=%s exec=%s fim_testes=%s ci=%s rev=%s bloq=%s resp=%s decisao=%s crit=%s ret(auto=%d,man=%d) (abertos=%d%s)\n",
				c.US, c.Ciclo, fmtSeg(c.FilaS), fmtSeg(c.ExecucaoS), fmtSeg(c.FimTestesAteEntregaS), fmtSeg(c.EsperaCIS), fmtSeg(c.RevisaoS), fmtSeg(c.BloqueioS), fmtSeg(c.RespostaS), fmtSeg(c.TempoAteDecisaoS), fmtSeg(c.CaminhoCriticoS), c.RetomadasAutomaticas, c.RetomadasManuais, c.BloqueiosEmAberto, estadoCiclo); err != nil {
				return err
			}
			for _, t := range c.TemposPorOnda {
				if _, err := fmt.Fprintf(w, "    onda %d  execução=%s planejamento=%s revisão=%s espera=%s entrega até transição=%s (estimativas separadas no JSON, lacunas=%d)\n", t.OndaID, fmtSeg(t.Execucao.Segundos), fmtSeg(t.Planejamento.Segundos), fmtSeg(t.Revisao.Segundos), fmtSeg(t.Espera.Segundos), fmtSeg(t.EntregaAteTransicao.Segundos), t.Execucao.Lacunas+t.Planejamento.Lacunas+t.Revisao.Lacunas+t.Espera.Lacunas+t.EntregaAteTransicao.Lacunas); err != nil {
					return err
				}
			}
		}
		r := rel.Resumo
		if _, err := fmt.Fprintf(w, "Resumo (P50/P90, n=%d ciclos, %d US):\n", r.TotalCiclos, r.TotalUS); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  despacho=%s  fim_testes=%s  espera_ci=%s  revisao=%s  decisao=%s  ciclo=%s%s\n",
			fmtPercentis(r.TempoAteDespacho), fmtPercentis(r.FimTestesAteEntrega), fmtPercentis(r.EsperaCI), fmtPercentis(r.Revisao), fmtPercentis(r.TempoAteDecisao), fmtPercentis(r.Ciclo), formatarCausas(r.CausasRetorno)); err != nil {
			return err
		}
		if r.Retomadas.Automaticas > 0 || r.Retomadas.Manuais > 0 || r.Retomadas.Impedidas > 0 || r.Retomadas.EvitadasPorRelatorio > 0 {
			if _, err := fmt.Fprintf(w, "  retomadas: auto=%d manual=%d impedidas=%d evitadas=%d\n",
				r.Retomadas.Automaticas, r.Retomadas.Manuais, r.Retomadas.Impedidas, r.Retomadas.EvitadasPorRelatorio); err != nil {
				return err
			}
		}
		if r.Qualidade.Regressoes > 0 || r.Qualidade.FalsosAceites > 0 || r.Qualidade.ClassesRecorrentes > 0 || r.Qualidade.DecisoesDesenho > 0 {
			if _, err := fmt.Fprintf(w, "  qualidade: regressoes=%d falsos_aceites=%d classes_recorrentes=%d decisoes_desenho=%d\n",
				r.Qualidade.Regressoes, r.Qualidade.FalsosAceites, r.Qualidade.ClassesRecorrentes, r.Qualidade.DecisoesDesenho); err != nil {
				return err
			}
		}
		if lac := formatarLacunas(r.Lacunas); lac != "" {
			if _, err := fmt.Fprintf(w, "  lacunas: %s\n", lac); err != nil {
				return err
			}
		}
	}
	return nil
}

func textoComparacaoMetricas(w io.Writer, comp central.ComparacaoMetricas) error {
	if !comp.RecorteCompativel {
		if _, err := fmt.Fprintf(w, "Comparação onda #%d (%s) vs linha de base #%d (%s): recorte incompatível — %s (deltas omitidos):\n",
			comp.OndaAtual, comp.LimiteOndaAtual, comp.OndaBase, comp.LimiteOndaBase, comp.MotivoIncompatibilidade); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(w, "Comparação onda #%d (%s) vs linha de base #%d (%s) (mesmo recorte, união de intervalos):\n",
			comp.OndaAtual, comp.LimiteOndaAtual, comp.OndaBase, comp.LimiteOndaBase); err != nil {
			return err
		}
	}
	linha := func(nome string, d central.DeltaPercentis) error {
		_, err := fmt.Fprintf(w, "  %-10s atual=%s  base=%s  delta(P50=%s, P90=%s)\n",
			nome+":", fmtPercentis(d.Atual), fmtPercentis(d.Base), fmtDeltaSeg(d.DeltaP50), fmtDeltaSeg(d.DeltaP90))
		return err
	}
	for _, item := range []struct {
		nome string
		d    central.DeltaPercentis
	}{
		{"despacho", comp.TempoAteDespacho},
		{"fim_testes", comp.FimTestesAteEntrega},
		{"espera_ci", comp.EsperaCI},
		{"revisao", comp.Revisao},
		{"decisao", comp.TempoAteDecisao},
		{"ciclo", comp.Ciclo},
	} {
		if err := linha(item.nome, item.d); err != nil {
			return err
		}
	}
	if lac := formatarLacunas(comp.Atual.Lacunas); lac != "" {
		if _, err := fmt.Fprintf(w, "  lacunas_atual: %s\n", lac); err != nil {
			return err
		}
	}
	if lac := formatarLacunas(comp.Base.Lacunas); lac != "" {
		if _, err := fmt.Fprintf(w, "  lacunas_base: %s\n", lac); err != nil {
			return err
		}
	}
	return nil
}

func fmtPercentis(p central.PercentisSegundos) string {
	return fmt.Sprintf("P50=%s/P90=%s(n=%d)", fmtSeg(p.P50S), fmtSeg(p.P90S), p.Amostras)
}

func fmtDeltaSeg(s *int64) string {
	if s == nil {
		return "-"
	}
	if *s > 0 {
		return fmt.Sprintf("+%ds", *s)
	}
	return fmt.Sprintf("%ds", *s)
}

func formatarLacunas(l central.LacunasMetricas) string {
	var p []string
	if l.CiclosSemDespacho > 0 {
		p = append(p, fmt.Sprintf("sem_despacho=%d", l.CiclosSemDespacho))
	}
	if l.CiclosSemFimTestes > 0 {
		p = append(p, fmt.Sprintf("sem_fim_testes=%d", l.CiclosSemFimTestes))
	}
	if l.CiclosSemEsperaCI > 0 {
		p = append(p, fmt.Sprintf("sem_espera_ci=%d", l.CiclosSemEsperaCI))
	}
	if l.CiclosSemRevisao > 0 {
		p = append(p, fmt.Sprintf("sem_revisao=%d", l.CiclosSemRevisao))
	}
	if l.CiclosSemCaminhoCritico > 0 {
		p = append(p, fmt.Sprintf("sem_caminho_critico=%d", l.CiclosSemCaminhoCritico))
	}
	if l.CiclosIncompletos > 0 {
		p = append(p, fmt.Sprintf("ciclos_incompletos=%d", l.CiclosIncompletos))
	}
	if l.ObservacoesCISemCicloOrigem > 0 {
		p = append(p, fmt.Sprintf("ci_sem_ciclo_origem=%d", l.ObservacoesCISemCicloOrigem))
	}
	if l.RevisoesSemAchados > 0 {
		p = append(p, fmt.Sprintf("revisoes_sem_achados=%d", l.RevisoesSemAchados))
	}
	if l.RevisoesSemCausaRetorno > 0 {
		p = append(p, fmt.Sprintf("revisoes_sem_causa=%d", l.RevisoesSemCausaRetorno))
	}
	if l.RevisoesSemClasseCausa > 0 {
		p = append(p, fmt.Sprintf("revisoes_sem_classe=%d", l.RevisoesSemClasseCausa))
	}
	return strings.Join(p, ", ")
}

func formatarCausas(m map[string]int) string {
	if len(m) == 0 {
		return ""
	}
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	partes := make([]string, 0, len(ks))
	for _, k := range ks {
		partes = append(partes, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return "  causas=" + strings.Join(partes, ",")
}

func fmtSeg(s *int64) string {
	if s == nil {
		return "-"
	}
	return fmt.Sprintf("%ds", *s)
}
