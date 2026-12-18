package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) consumoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "consumo",
		Short: "Importa metadados sanitizados de consumo de ferramentas do coordenador",
	}
	cmd.AddCommand(a.consumoImportarCmd())
	return cmd
}

func (a *App) consumoImportarCmd() *cobra.Command {
	var ondaID int64
	var arquivo, harness, manifestoPath, scriptLogPath, sessaoID, fase, papel, modelo, esforco, usStr string
	var ciclo, tamanhoLote int
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "importar --onda <id> --arquivo <caminho>",
		Short: "Extrai localmente metadados sanitizados de sessão e importa de forma idempotente na Central",
		Long: "Lê o arquivo JSONL localmente (formato canônico ou claude), descarta prompts, comandos, caminhos e saídas brutas " +
			"e envia apenas metadados permitidos e agregados para a onda informada. Em --dry-run, exibe somente a prévia " +
			"sanitizada sem falar com o servidor.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !dryRun && ondaID <= 0 {
				return usoErr("--onda é obrigatório fora de --dry-run")
			}
			if strings.TrimSpace(arquivo) == "" {
				return usoErr("--arquivo é obrigatório")
			}
			opts := consumo.OpcoesExtracao{
				Harness:      harness,
				SessaoID:     sessaoID,
				FasePadrao:   fase,
				PapelPadrao:  papel,
				ModeloPadrao: modelo,
				EsforcoPad:   esforco,
			}
			if usStr != "" {
				u, err := refs.ParseUS(usStr)
				if err != nil {
					return usoDe(err)
				}
				opts.USPadrao = &u
			}
			if cmd.Flags().Changed("ciclo") {
				opts.CicloPadrao = &ciclo
			}
			if manifestoPath != "" {
				m, err := consumo.CarregarManifesto(manifestoPath)
				if err != nil {
					return err
				}
				opts.Manifesto = m
			}
			var r io.Reader
			if arquivo == "-" {
				r = a.In
			} else {
				f, err := os.Open(arquivo)
				if err != nil {
					return usoErr("não foi possível abrir o arquivo de sessão")
				}
				defer f.Close()
				r = f
			}
			if scriptLogPath != "" {
				sf, err := os.Open(scriptLogPath)
				if err != nil {
					return usoErr("não foi possível abrir o arquivo de --script-log")
				}
				defer sf.Close()
				opts.ScriptLog = sf
			}

			lote, err := consumo.ExtrairDeReader(r, opts)
			if err != nil {
				return err
			}

			if dryRun {
				previa := struct {
					DryRun           bool   `json:"dry_run"`
					Harness          string `json:"harness"`
					EventosExtraidos int    `json:"eventos_extraidos"`
					TurnosExtraidos  int    `json:"turnos_extraidos"`
					LotesPrevistos   int    `json:"lotes_previstos"`
				}{
					DryRun:           true,
					Harness:          lote.Harness,
					EventosExtraidos: len(lote.Eventos),
					TurnosExtraidos:  len(lote.Turnos),
					LotesPrevistos:   len(consumo.ParticionarLote(lote, tamanhoLote, tamanhoLote)),
				}
				return a.emit(previa, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "prévia sanitizada (dry-run): harness=%s eventos=%d turnos=%d lotes=%d\n",
						previa.Harness, previa.EventosExtraidos, previa.TurnosExtraidos, previa.LotesPrevistos)
					return err
				})
			}

			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}

			partes := consumo.ParticionarLote(lote, tamanhoLote, tamanhoLote)
			acum := struct {
				OndaID            int64  `json:"onda_id"`
				Harness           string `json:"harness"`
				LotesEnviados     int    `json:"lotes_enviados"`
				LotesTotal        int    `json:"lotes_total"`
				ImportacaoParcial bool   `json:"importacao_parcial"`
				Inseridos         int    `json:"inseridos"`
				Completados       int    `json:"completados"`
				Duplicados        int    `json:"duplicados"`
				TurnosInseridos   int    `json:"turnos_inseridos"`
				TurnosCompletados int    `json:"turnos_completados"`
				TurnosDuplicados  int    `json:"turnos_duplicados"`
			}{
				OndaID:     ondaID,
				Harness:    lote.Harness,
				LotesTotal: len(partes),
			}

			for i, p := range partes {
				res, err := st.RegistrarConsumo(ctx, coord, ondaID, p)
				if err != nil {
					if i > 0 {
						// Sinaliza explicitamente importação parcial (Matriz #8).
						base := output.AsError(err)
						return &output.Error{
							Code:     "importacao_parcial",
							Cause:    fmt.Sprintf("importação parcial: %d/%d lotes gravados (inseridos=%d completados=%d turnos=%d); lote %d falhou: %s", i, len(partes), acum.Inseridos, acum.Completados, acum.TurnosInseridos, i+1, base.Cause),
							Recovery: "corrija a causa e reexecute `orq consumo importar` com os mesmos argumentos (a importação é idempotente)",
							Exit:     base.Exit,
						}
					}
					return err
				}
				acum.LotesEnviados++
				acum.Inseridos += res.Inseridos
				acum.Completados += res.Completados
				acum.Duplicados += res.Duplicados
				acum.TurnosInseridos += res.TurnosInseridos
				acum.TurnosCompletados += res.TurnosCompletados
				acum.TurnosDuplicados += res.TurnosDuplicados
			}

			return a.emit(acum, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "onda #%d consumo (%s): inseridos=%d completados=%d duplicados=%d turnos(ins=%d comp=%d dup=%d) lotes=%d/%d\n",
					acum.OndaID, acum.Harness, acum.Inseridos, acum.Completados, acum.Duplicados,
					acum.TurnosInseridos, acum.TurnosCompletados, acum.TurnosDuplicados, acum.LotesEnviados, acum.LotesTotal)
				return err
			})
		},
	}

	cmd.Flags().Int64Var(&ondaID, "onda", 0, "id da onda destino")
	cmd.Flags().StringVar(&arquivo, "arquivo", "", "caminho do arquivo JSONL da sessão (ou - para stdin)")
	cmd.Flags().StringVar(&harness, "harness", "auto", "formato da sessão: auto, canonico ou claude")
	cmd.Flags().StringVar(&manifestoPath, "manifesto", "", "manifesto JSON com janelas semiabertas [de, ate) para atribuição por fase/US")
	cmd.Flags().StringVar(&scriptLogPath, "script-log", "", "JSONL opcional de chamadas internas de scripts")
	cmd.Flags().StringVar(&sessaoID, "sessao", "", "identificador lógico da sessão (hash opaco) caso ausente no arquivo")
	cmd.Flags().StringVar(&fase, "fase", "", "fase padrão quando não definida no evento ou manifesto")
	cmd.Flags().StringVar(&papel, "papel", "", "papel padrão (padrão: coordenador)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "modelo padrão quando não definido no evento ou manifesto")
	cmd.Flags().StringVar(&esforco, "esforco", "", "esforço padrão")
	cmd.Flags().StringVar(&usStr, "us", "", "US padrão (projeto/ref) quando não definida no evento ou manifesto")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo padrão da US")
	cmd.Flags().IntVar(&tamanhoLote, "tamanho-lote", central.LimiteEventosPorLoteConsumo, "máximo de eventos por lote enviado à API")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "valida e exibe apenas a prévia local sanitizada sem enviar ao servidor")
	return cmd
}

func (a *App) metricasConsumoCmd() *cobra.Command {
	var projeto, usStr, fase, papel, modelo, familia, ferramenta, subferramenta, de, ate string
	var ondaID, compararOnda int64
	var compararBase, baseID, escopo string

	cmd := &cobra.Command{
		Use:   "consumo",
		Short: "Consulta consumo de ferramentas, contexto, tempos ocupado/espera, tokens e comparação com linha de base",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if compararOnda != 0 && compararBase != "" {
				return usoErr("use apenas um entre --comparar-onda e --comparar-base")
			}
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			f := central.FiltroConsumo{
				OndaID:        ondaID,
				Projeto:       projeto,
				Fase:          fase,
				Papel:         papel,
				Modelo:        modelo,
				Familia:       familia,
				Ferramenta:    ferramenta,
				Subferramenta: subferramenta,
				De:            de,
				Ate:           ate,
			}
			var coord *central.Coordenador
			if usStr != "" {
				ref, err := refs.ParseUS(usStr)
				if err != nil {
					return usoDe(err)
				}
				f.US = &ref
				if coord, err = a.coordOpcional(ctx, st); err != nil {
					return err
				}
			}

			rel, err := st.ConsultarConsumo(ctx, coord, f)
			if err != nil {
				return err
			}

			escopoAtual := escopo
			if escopoAtual == "" {
				if fase != "" {
					escopoAtual = fase
				} else {
					escopoAtual = "onda"
				}
			}

			if compararOnda != 0 {
				if ondaID == 0 {
					return usoErr("--comparar-onda exige --onda explícita")
				}
				fBase := f
				fBase.OndaID = compararOnda
				relBase, err := st.ConsultarConsumo(ctx, coord, fBase)
				if err != nil {
					return err
				}
				recAtual := central.RecorteDeRelatorio(fmt.Sprintf("onda-%d", ondaID), escopoAtual, rel)
				recBase := central.RecorteDeRelatorio(fmt.Sprintf("onda-%d", compararOnda), escopoAtual, relBase)
				comp := central.CompararConsumo(recAtual, recBase, rel.Resumo, relBase.Resumo)
				saida := struct {
					Atual      central.RelatorioConsumo  `json:"atual"`
					Base       central.RelatorioConsumo  `json:"base"`
					Comparacao central.ComparacaoConsumo `json:"comparacao"`
				}{Atual: rel, Base: relBase, Comparacao: comp}
				return a.emit(saida, func(w io.Writer) error { return textoComparacaoConsumo(w, comp) })
			}

			if compararBase != "" {
				arq, err := consumo.CarregarLinhaDeBase(compararBase)
				if err != nil {
					return err
				}
				ent, err := arq.BuscarEntrada(baseID)
				if err != nil {
					return err
				}
				idAtual := "recorte-atual"
				if ondaID > 0 {
					idAtual = fmt.Sprintf("onda-%d", ondaID)
				}
				recAtual := central.RecorteDeRelatorio(idAtual, escopoAtual, rel)
				comp := central.CompararConsumo(recAtual, ent.Recorte, rel.Resumo, ent.Resumo)
				saida := struct {
					Atual      central.RelatorioConsumo   `json:"atual"`
					Base       consumo.EntradaLinhaDeBase `json:"base"`
					Comparacao central.ComparacaoConsumo  `json:"comparacao"`
				}{Atual: rel, Base: ent, Comparacao: comp}
				return a.emit(saida, func(w io.Writer) error { return textoComparacaoConsumo(w, comp) })
			}

			return a.emit(rel, func(w io.Writer) error { return textoConsumo(w, rel) })
		},
	}

	cmd.Flags().Int64Var(&ondaID, "onda", 0, "filtra pelo id da onda")
	cmd.Flags().StringVar(&projeto, "projeto", "", "filtra pelo slug do projeto")
	cmd.Flags().StringVar(&usStr, "us", "", "filtra por uma US (projeto/ref)")
	cmd.Flags().StringVar(&fase, "fase", "", "filtra pela fase (despacho, execucao, revisao, espera, acompanhamento, fechamento, nao_classificada)")
	cmd.Flags().StringVar(&papel, "papel", "", "filtra pelo papel (coordenador, planejamento, implementacao, revisao)")
	cmd.Flags().StringVar(&modelo, "modelo", "", "filtra pelo modelo")
	cmd.Flags().StringVar(&familia, "familia", "", "filtra pela família do modelo")
	cmd.Flags().StringVar(&ferramenta, "ferramenta", "", "filtra pela categoria de ferramenta")
	cmd.Flags().StringVar(&subferramenta, "subferramenta", "", "filtra pela subferramenta")
	cmd.Flags().StringVar(&de, "de", "", "início do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().StringVar(&ate, "ate", "", "fim do período (YYYY-MM-DD ou RFC 3339 UTC)")
	cmd.Flags().Int64Var(&compararOnda, "comparar-onda", 0, "compara com outra onda na Central")
	cmd.Flags().StringVar(&compararBase, "comparar-base", "", "compara com arquivo JSON versionado de linha de base")
	cmd.Flags().StringVar(&baseID, "base-id", "", "id da entrada dentro do arquivo de linha de base")
	cmd.Flags().StringVar(&escopo, "escopo", "", "escopo explícito para equivalência na comparação (ex.: onda, despacho, revisao, espera)")
	return cmd
}

func textoConsumo(w io.Writer, rel central.RelatorioConsumo) error {
	r := rel.Resumo
	if r.InvocacoesCoordenador == 0 && r.ChamadasInternasScript == 0 && r.Tokens.TotalTurnos == 0 {
		_, err := fmt.Fprintln(w, "sem dados de consumo para o filtro informado")
		return err
	}
	fmtI64 := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *p)
	}
	fmtMS := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%dms", *p)
	}
	if _, err := fmt.Fprintf(w, "Consumo do coordenador: invocacoes=%d (agrupadas=%d, comandos_escritos=%d, curto_circuito=%d) scripts_internos=%d orfaos=%d\n",
		r.InvocacoesCoordenador, r.InvocacoesAgrupadas, r.ComandosEscritosTotal, r.InvocacoesCurtoCircuito, r.ChamadasInternasScript, r.FilhosOrfaos); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  contexto: chars_resposta=%s  sinais: erros_uso=%d ajuda=%d truncamentos=%d leituras_repetidas=%d\n",
		fmtI64(r.CharsRespostaTotal), r.ErrosUso, r.ConsultasAjuda, r.Truncamentos, r.LeiturasRepetidasSemMud); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  tempo (união): ocupado=%s  espera_bruta=%s  espera_liquida=%s  sobreposto=%s  duracao_tool(P50=%s, P90=%s)\n",
		fmtMS(r.TempoOcupadoMS), fmtMS(r.TempoEsperaBrutoMS), fmtMS(r.TempoEsperaLiquidoMS), fmtMS(r.TempoSobrepostoMS),
		fmtMS(r.DuracaoFerramentaP50MS), fmtMS(r.DuracaoFerramentaP90MS)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  tokens (separados): turnos=%d (com_usage=%d sem_usage=%d compartilhados=%d cob=%.1f%%) entrada=%s saida=%s cache_leitura=%s cache_escrita=%s\n",
		r.Tokens.TotalTurnos, r.Tokens.TurnosComUsage, r.Tokens.TurnosSemUsage, r.Tokens.TurnosCompartilhados, r.Tokens.CoberturaTokensPct,
		fmtI64(r.Tokens.Entrada), fmtI64(r.Tokens.Saida), fmtI64(r.Tokens.CacheLeitura), fmtI64(r.Tokens.CacheEscrita)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  cobertura: duracao=%.1f%% chars=%.1f%% fase=%.1f%% us=%.1f%% modelo=%.1f%% scripts_observados=%v\n",
		r.Cobertura.DuracaoPct, r.Cobertura.CharsRespostaPct, r.Cobertura.FasePct, r.Cobertura.USPct, r.Cobertura.ModeloPct, r.Cobertura.ScriptsObservados); err != nil {
		return err
	}
	if len(rel.PorFerramenta) > 0 {
		if _, err := fmt.Fprintln(w, "Por ferramenta:"); err != nil {
			return err
		}
		for _, q := range rel.PorFerramenta {
			if _, err := fmt.Fprintf(w, "  %-20s coord=%d (agrup=%d cmds=%d) scripts=%d chars=%s erros_uso=%d\n",
				q.Chave, q.InvocacoesCoordenador, q.InvocacoesAgrupadas, q.ComandosEscritosTotal, q.ChamadasInternasScript, fmtI64(q.CharsRespostaTotal), q.ErrosUso); err != nil {
				return err
			}
		}
	}
	return nil
}

func textoComparacaoConsumo(w io.Writer, comp central.ComparacaoConsumo) error {
	if _, err := fmt.Fprintf(w, "Comparação consumo: %s vs %s — status=%s (equivalente=%v)\n",
		comp.Atual.Identificador, comp.Base.Identificador, comp.Status, comp.RecorteEquivalente); err != nil {
		return err
	}
	if len(comp.MotivosIncompatibilidad) > 0 {
		if _, err := fmt.Fprintf(w, "  motivos: %s\n", strings.Join(comp.MotivosIncompatibilidad, "; ")); err != nil {
			return err
		}
	}
	fmtI64 := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *p)
	}
	for _, ind := range comp.Indicadores {
		pctStr := "-"
		if ind.VariacaoPct != nil {
			pctStr = fmt.Sprintf("%+.2f%%", *ind.VariacaoPct)
		}
		motivo := ""
		if ind.Motivo != "" {
			motivo = " [" + ind.Motivo + "]"
		}
		if _, err := fmt.Fprintf(w, "  %-24s status=%-12s atual=%s(n=%d) base=%s(n=%d) var=%s%s\n",
			ind.Indicador, ind.Status, fmtI64(ind.ValorAtual), ind.AmostraAtual, fmtI64(ind.ValorBase), ind.AmostraBase, pctStr, motivo); err != nil {
			return err
		}
	}
	return nil
}
