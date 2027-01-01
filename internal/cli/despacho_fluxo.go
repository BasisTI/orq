package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/spf13/cobra"
)

func (a *App) storeSomenteLeitura(ctx context.Context) (api.Central, error) {
	endereco := strings.TrimSpace(a.Env(api.VarServidor))
	cli, err := credencial.ClienteSomenteLeitura(a.Env, endereco, api.Opcoes{
		Componente:     central.ComponenteCLI,
		SomenteLeitura: true,
	})
	if err != nil {
		return nil, err
	}
	// Negociação sem credencial e verificação de leitura pura + API >= 18 antes de qualquer RPC.
	suporta, err := cli.SuportaPreflightLeitura(ctx)
	if err != nil {
		return nil, err
	}
	if !suporta {
		return nil, &output.Error{
			Code:     "servidor_sem_leitura_pura",
			Cause:    fmt.Sprintf("o servidor em %s não anuncia leitura pura no pré-voo", endereco),
			Recovery: "atualize o servidor para a API v18+",
			Exit:     output.ExitConflict,
		}
	}
	info, err := cli.InfoPreflight(ctx)
	if err != nil {
		return nil, err
	}
	if info.API < 18 {
		return nil, &output.Error{
			Code:     "operacao_incompativel_versao",
			Cause:    fmt.Sprintf("o servidor em %s fala a API v%d; este comando exige API v18+", endereco, info.API),
			Recovery: "atualize o servidor com orq upgrade antes de usar o fluxo consolidado",
			Exit:     output.ExitConflict,
		}
	}
	return cli, nil
}

func (a *App) resolverAdaptadoresDespacho(herdrWorkers, seletor, validador, codexHooks string) despacho.Adaptadores {
	return a.resolverAdaptadoresDespachoParaOnda(context.Background(), nil, nil, 0, herdrWorkers, seletor, validador, codexHooks)
}

// resolverAdaptadoresDespachoParaOnda resolve o runtime da onda/coordenador antes de
// plano/executar/transicao e seleciona ExecHerdrCore para ondas herdr-core (B3 / A1 / A3 / A5).
func (a *App) resolverAdaptadoresDespachoParaOnda(ctx context.Context, st api.Central, coord *central.Coordenador, ondaID int64, herdrWorkers, seletor, validador, codexHooks string) despacho.Adaptadores {
	skillDir := strings.TrimSpace(a.Env("ORQ_SKILL_DIR"))
	if herdrWorkers == "" && skillDir != "" {
		herdrWorkers = filepath.Join(skillDir, "scripts", "herdr-workers.sh")
	}
	if codexHooks == "" && skillDir != "" {
		codexHooks = filepath.Join(skillDir, "scripts", "codex-confiar-hooks.sh")
	}
	ferr := enriquecer.Ferramentas{Env: a.Env, Timeout: 15 * time.Second}
	var herdrAd despacho.HerdrAdapter = despacho.ExecHerdr{Ferramentas: ferr, WorkersScript: herdrWorkers}

	rtResolvido := ""
	canalResolvido := strings.TrimSpace(a.Env("HC_SESSION"))
	parentPane := strings.TrimSpace(a.Env("HC_TERMINAL_ID"))
	var vinculo *central.VinculoInstancia
	if st != nil {
		if ondaID > 0 {
			if o, err := st.VerOnda(ctx, ondaID); err == nil {
				rtResolvido = o.Runtime
				if o.CanalRuntime != "" {
					canalResolvido = o.CanalRuntime
				}
				if o.VinculoInstancia != nil && o.VinculoInstancia.PaneID != "" {
					parentPane = o.VinculoInstancia.PaneID
				}
			}
		} else if coord != nil && coord.Nome != "" {
			// B3: na transição sem --onda, resolve o domínio da onda aberta mais recente do coordenador.
			if snap, err := st.SnapshotProprio(ctx, false); err == nil {
				for _, c := range snap.Coordenadores {
					if c.Nome != coord.Nome {
						continue
					}
					if len(c.Ondas) > 0 {
						o := c.Ondas[0]
						ondaID = o.ID
						rtResolvido = o.Runtime
						if o.CanalRuntime != "" {
							canalResolvido = o.CanalRuntime
						}
						if o.VinculoInstancia != nil && o.VinculoInstancia.PaneID != "" {
							parentPane = o.VinculoInstancia.PaneID
						}
					}
					if rtResolvido == "" {
						rtResolvido = c.Runtime
					}
					if canalResolvido == "" && c.CanalRuntime != "" {
						canalResolvido = c.CanalRuntime
					}
					if parentPane == "" && c.PaneID != nil {
						parentPane = *c.PaneID
					}
					break
				}
			}
		}
		if rtResolvido == "" && coord != nil && coord.Nome != "" {
			if cs, err := st.ListarCoords(ctx); err == nil {
				for _, c := range cs {
					if c.Nome == coord.Nome {
						rtResolvido = c.Runtime
						if c.CanalRuntime != "" {
							canalResolvido = c.CanalRuntime
						}
						if parentPane == "" && c.PaneID != nil {
							parentPane = *c.PaneID
						}
						break
					}
				}
			}
		}
	}
	if rtResolvido == "" {
		_, errHerdr := ferr.Caminho("herdr")
		_, errHC := ferr.Caminho("hc")
		if id, err := runtime.DetectarAmbiente(a.Env, errHerdr == nil, errHC == nil); err == nil {
			rtResolvido = id.Runtime
			if id.Canal != "" {
				canalResolvido = id.Canal
			}
		}
	}
	if rtResolvido == central.RuntimeHerdrCore {
		dirEstado, _ := central.DirPadrao(a.Env)
		orqBin, _ := os.Executable()
		labelsBase := map[string]string{}
		if ondaID > 0 {
			labelsBase["orq.onda"] = fmt.Sprintf("%d", ondaID)
		}
		herdrAd = &despacho.ExecHerdrCore{
			Core: &runtime.HerdrCore{
				Ferramentas: ferr,
				Sessao:      canalResolvido,
				DirEstado:   dirEstado,
			},
			Parent:       parentPane,
			LabelsBase:   labelsBase,
			Vinculo:      vinculo,
			OrqBin:       orqBin,
			UsarReceptor: orqBin != "" && dirEstado != "",
			PrefixoAck:   strings.TrimSpace(a.Env("ORQ_RECEPTOR_PREFIXO_ACK")),
		}
	}

	return despacho.Adaptadores{
		Herdr:     herdrAd,
		Git:       despacho.ExecGit{Ferramentas: ferr, CodexHooksScript: codexHooks},
		Seletor:   despacho.ExecSeletor{ScriptPath: seletor},
		Validador: despacho.ExecValidadorRelatorio{ScriptPath: validador},
		Forja:     despacho.ExecForja{Ferramentas: ferr},
	}
}

func (a *App) coordSomenteLeitura(st api.Central) *central.Coordenador {
	nome := strings.TrimSpace(a.flagCoord)
	if nome == "" {
		nome = strings.TrimSpace(a.Env("ORQ_COORD"))
	}
	if nome == "" {
		return nil
	}
	return &central.Coordenador{Nome: nome}
}

// Valida antes de acessar a Central ou liberar a reserva do produtor.
func validarScriptsDespacho(cmd *cobra.Command) error {
	for _, nome := range []string{"seletor", "validador-relatorio"} {
		f := cmd.Flags().Lookup(nome)
		if f == nil || !f.Changed {
			continue
		}
		path := f.Value.String()
		if !filepath.IsAbs(path) {
			return &output.Error{Code: "script_indisponivel", Cause: "--" + nome + " exige caminho absoluto", Exit: output.ExitUsage}
		}
		if _, err := exec.LookPath(path); err != nil {
			return &output.Error{Code: "script_indisponivel", Cause: fmt.Sprintf("--%s: %v", nome, err), Exit: output.ExitUsage}
		}
	}
	return nil
}

func (a *App) despachoPlanoCmd() *cobra.Command {
	var ondaID int64
	var ciclo, rodada, tentativa, versao int
	var papel, prURL, sha, contratoPath, repoDir, worktreeDir, workspace, configOrq, base, pacoteHash string
	var herdrWorkers, seletor string
	var exigePrevia, previaAprovada bool
	cmd := &cobra.Command{
		Use:   "plano <ref>",
		Short: "Gera plano estritamente somente leitura do despacho sem mutar banco, Git, disco ou Herdr",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validarScriptsDespacho(cmd); err != nil {
				return err
			}
			ref, err := refs.ParseUS(args[0])
			if err != nil {
				return usoErr("referência de US inválida: %v", err)
			}
			st, err := a.storeSomenteLeitura(cmd.Context())
			if err != nil {
				return err
			}
			var contrato *central.ContratoDespacho
			if strings.TrimSpace(contratoPath) != "" {
				c, cerr := a.lerContratoArquivo(contratoPath)
				if cerr != nil {
					return cerr
				}
				contrato = &c
			}
			var pedSel *despacho.PedidoSeletor
			if contrato == nil && strings.TrimSpace(configOrq) != "" {
				pedSel = &despacho.PedidoSeletor{
					ConfigPath:     configOrq,
					Papel:          papel,
					Projeto:        ref.Projeto,
					US:             ref.Chave(),
					Rodada:         rodada,
					Base:           base,
					SHA:            sha,
					SomenteLeitura: true,
				}
			}
			var cicloPtr *int
			if cmd.Flags().Changed("ciclo") {
				cicloPtr = &ciclo
			}
			coordSL := a.coordSomenteLeitura(st)
			ad := a.resolverAdaptadoresDespachoParaOnda(cmd.Context(), st, coordSL, ondaID, herdrWorkers, seletor, "", "")
			res, err := despacho.PlanejarDespacho(cmd.Context(), st, coordSL, ad, despacho.OpcoesPlanoDespacho{
				US:             ref,
				OndaID:         ondaID,
				Ciclo:          cicloPtr,
				Rodada:         rodada,
				Papel:          papel,
				Tentativa:      tentativa,
				VersaoEntrega:  versao,
				PRURL:          prURL,
				SHA:            sha,
				RepoDir:        repoDir,
				WorktreeDir:    worktreeDir,
				WorkspaceID:    workspace,
				Contrato:       contrato,
				PedidoSeletor:  pedSel,
				PacoteHash:     pacoteHash,
				ExigePrevia:    exigePrevia,
				PreviaAprovada: previaAprovada,
			})
			if err != nil {
				return err
			}
			if err := a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "plano despacho %s r%d %s (somente leitura) · elegivel=%v · chave=%s · bloqueios=%d\n",
					res.Central.US, res.Central.Rodada, res.Central.Papel, res.Elegivel, res.Central.ChaveIdempotente, len(res.Bloqueios))
				return err
			}); err != nil {
				return err
			}
			if !res.Elegivel {
				return errCodigoSaida{code: output.ExitConflict}
			}
			return nil
		},
	}
	cmd.Flags().Int64Var(&ondaID, "onda", 0, "id da onda")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US")
	cmd.Flags().IntVar(&rodada, "rodada", 1, "rodada do despacho")
	cmd.Flags().IntVar(&tentativa, "tentativa", 1, "tentativa do despacho")
	cmd.Flags().IntVar(&versao, "versao", 1, "versão da entrega")
	cmd.Flags().StringVar(&papel, "papel", "implementacao", "papel: planejamento, implementacao ou revisao")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR/MR")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA completo alvo")
	cmd.Flags().StringVar(&contratoPath, "contrato", "", "caminho do contrato JSON (ou - para stdin)")
	cmd.Flags().StringVar(&configOrq, "config-orquestrador", "", "caminho do orquestrador.toml para seleção somente leitura")
	cmd.Flags().StringVar(&repoDir, "repo", "", "caminho do repositório Git")
	cmd.Flags().StringVar(&worktreeDir, "worktree", "", "caminho do worktree Git")
	cmd.Flags().StringVar(&base, "base", "", "branch base")
	cmd.Flags().StringVar(&workspace, "workspace", "", "workspace_id real do Herdr")
	cmd.Flags().StringVar(&pacoteHash, "pacote-hash", "", "SHA-256 do pacote")
	cmd.Flags().StringVar(&herdrWorkers, "herdr-workers", "", "caminho absoluto de herdr-workers.sh")
	cmd.Flags().StringVar(&seletor, "seletor", "", "seletor externo opcional (caminho absoluto; padrão: seleção nativa)")
	cmd.Flags().BoolVar(&exigePrevia, "exige-previa", false, "indica que a US exige etapa prévia consolidada")
	cmd.Flags().BoolVar(&previaAprovada, "previa-aprovada", false, "indica que a etapa prévia foi consolidada")
	return cmd
}

func (a *App) despachoExecutarCmd() *cobra.Command {
	var ondaID int64
	var ciclo, rodada, tentativa, versao, promptTimeoutMS int
	var papel, prURL, sha, contratoPath, ondaNome, repoDir, worktreeDir, branch, base, workspace string
	var agenteNome, paneRotulo, pacotePath, promptTexto, glabDir, titular string
	var modeloObs, esforcoObs, familiaObs, catalogoAgyPath, versaoAgy string
	var herdrWorkers, codexHooks string
	var ttl time.Duration
	var exigePrevia, previaAprovada bool
	var argsAgente, itensAplicadosExec []string

	cmd := &cobra.Command{
		Use:   "executar <ref>",
		Short: "Executa o despacho recuperável e idempotente (worktree, recursos, pane sem foco, modelo e envio único)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			contrato, err := a.lerContratoArquivo(contratoPath)
			if err != nil {
				return err
			}
			raizes, err := limpeza.RaizesDe(a.Env)
			if err != nil {
				return err
			}
			var pacoteConteudo string
			if strings.TrimSpace(pacotePath) != "" {
				if b, rerr := os.ReadFile(pacotePath); rerr == nil {
					pacoteConteudo = string(b)
				}
			}
			var cicloPtr *int
			if cmd.Flags().Changed("ciclo") {
				cicloPtr = &ciclo
			}
			itensSel, err := parseItensAplicados(itensAplicadosExec)
			if err != nil {
				return err
			}
			catAgy, err := carregarCatalogoAgyCLI(catalogoAgyPath)
			if err != nil {
				return err
			}
			ad := a.resolverAdaptadoresDespachoParaOnda(ctx, st, coord, ondaID, herdrWorkers, "", "", codexHooks)
			res, err := despacho.ExecutarDespacho(ctx, st, coord, ad, despacho.OpcoesExecutar{
				US:               ref,
				OndaID:           ondaID,
				OndaNome:         ondaNome,
				Ciclo:            cicloPtr,
				Rodada:           rodada,
				Papel:            papel,
				Tentativa:        tentativa,
				VersaoEntrega:    versao,
				PRURL:            prURL,
				SHA:              sha,
				Contrato:         contrato,
				TitularExecucao:  titular,
				TTLReserva:       ttl,
				RepoDir:          repoDir,
				WorktreeDir:      worktreeDir,
				Branch:           branch,
				BranchBase:       base,
				WorkspaceID:      workspace,
				AgenteNome:       agenteNome,
				PaneRotulo:       paneRotulo,
				PacoteConteudo:   pacoteConteudo,
				PacoteCaminho:    pacotePath,
				PromptTexto:      promptTexto,
				PromptTimeoutMS:  promptTimeoutMS,
				RaizesLimpeza:    raizes,
				GlabConfigDir:    glabDir,
				ArgsAgente:       argsAgente,
				ModeloObservado:  modeloObs,
				EsforcoObservado: esforcoObs,
				FamiliaObservada: familiaObs,
				CatalogoAgy:      catAgy,
				VersaoAgy:        versaoAgy,
				ExigePrevia:      exigePrevia,
				PreviaAprovada:   previaAprovada,
				ItensAplicados:   itensSel,
			})
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "despacho #%d %s r%d %s · estado=%s · reaproveitada=%v · prompt_enviado=%v\n",
					res.Execucao.ID, res.Execucao.US, res.Execucao.Rodada, res.Execucao.Papel, res.EstadoFinal, res.Reaproveitada, res.PromptEnviado)
				return err
			})
		},
	}
	cmd.Flags().Int64Var(&ondaID, "onda", 0, "id da onda")
	cmd.Flags().StringVar(&ondaNome, "onda-nome", "", "nome curto da onda para a aba de workers")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US")
	cmd.Flags().IntVar(&rodada, "rodada", 1, "rodada do despacho")
	cmd.Flags().IntVar(&tentativa, "tentativa", 1, "tentativa do despacho")
	cmd.Flags().IntVar(&versao, "versao", 1, "versão da entrega")
	cmd.Flags().StringVar(&papel, "papel", "implementacao", "papel: planejamento, implementacao ou revisao")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR/MR")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA completo alvo")
	cmd.Flags().StringVar(&contratoPath, "contrato", "", "caminho do contrato JSON (obrigatório)")
	cmd.Flags().StringVar(&titular, "titular", "", "identificador do titular da execução")
	cmd.Flags().DurationVar(&ttl, "ttl", central.TTLPadraoReserva, "validade da reserva (5s..1h)")
	cmd.Flags().StringVar(&repoDir, "repo", "", "caminho do repositório Git")
	cmd.Flags().StringVar(&worktreeDir, "worktree", "", "caminho do worktree Git")
	cmd.Flags().StringVar(&branch, "branch", "", "branch da US")
	cmd.Flags().StringVar(&base, "base", "", "branch base")
	cmd.Flags().StringVar(&workspace, "workspace", "", "workspace_id real do Herdr")
	cmd.Flags().StringVar(&agenteNome, "agente", "", "nome do agente no Herdr")
	cmd.Flags().StringVar(&paneRotulo, "pane-rotulo", "", "rótulo visual do pane (ex.: TG-148_Executor)")
	cmd.Flags().StringVar(&pacotePath, "pacote", "", "caminho do arquivo de pacote da rodada")
	cmd.Flags().StringVar(&promptTexto, "prompt", "", "texto do prompt de despacho")
	cmd.Flags().IntVar(&promptTimeoutMS, "prompt-timeout-ms", 60000, "timeout em ms do envio do prompt")
	cmd.Flags().StringVar(&glabDir, "glab-config-dir", "", "GLAB_CONFIG_DIR do papel")
	cmd.Flags().StringSliceVar(&argsAgente, "arg-agente", nil, "argumento extra repassado ao agente no start")
	cmd.Flags().StringVar(&modeloObs, "modelo-observado", "", "modelo real observado no pane")
	cmd.Flags().StringVar(&esforcoObs, "esforco-observado", "", "esforço real observado no pane")
	cmd.Flags().StringVar(&familiaObs, "familia-observada", "", "família real observada no pane")
	cmd.Flags().StringVar(&catalogoAgyPath, "catalogo-agy-arquivo", "", "artefato local gerado por `agy --version` + `agy models` (versão lida do próprio arquivo, sem rede)")
	cmd.Flags().StringVar(&versaoAgy, "versao-agy", "", "versão ativa efetivamente identificada do agy (comparada com a versão contida no artefato)")
	cmd.Flags().StringVar(&herdrWorkers, "herdr-workers", "", "caminho absoluto de herdr-workers.sh")
	cmd.Flags().StringVar(&codexHooks, "codex-hooks", "", "caminho absoluto de codex-confiar-hooks.sh")
	cmd.Flags().BoolVar(&exigePrevia, "exige-previa", false, "indica que a US exige etapa prévia consolidada")
	cmd.Flags().BoolVar(&previaAprovada, "previa-aprovada", false, "indica que a etapa prévia foi consolidada")
	cmd.Flags().StringArrayVar(&itensAplicadosExec, "item-aplicado", nil, "item de lote aplicado por este envio como codigo:versao ou pendencia/codigo:versao (repetível; S4)")
	return cmd
}

func (a *App) despachoTransicaoCmd() *cobra.Command {
	var plano, modoAutonomo, tirarDraft, precondicaoPendente, manterReserva bool
	var ondaID, resID, resGen, inicioEpoch int64
	var ciclo, rodada, versao, promptTimeoutMS int
	var origem, prURL, sha, relatorio, ondaNome, veredito, achadosStr, causaRetorno, analiseIndep string
	var agenteProd, paneProd, modeloProd, esforcoProd, familiaProd, titular string
	var configOrq, repoDir, worktreeDir, branch, base, workspace, glabDirSuc, pacoteSuc, promptSuc string
	var modeloObsSuc, esforcoObsSuc, catalogoAgyPath, versaoAgy string
	var herdrWorkers, seletor, validador, codexHooks, achadosArquivo string
	var execModelos, execFamilias, cotasEsgotadas, indisponiveis, achadosItens, itensAplicadosTr []string
	var ttl time.Duration

	cmd := &cobra.Command{
		Use:   "transicao <ref>",
		Short: "Valida relatório, persiste decisão com reserva vigente, libera vaga ociosa e conduz a próxima etapa",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validarScriptsDespacho(cmd); err != nil {
				return err
			}
			ref, err := refs.ParseUS(args[0])
			if err != nil {
				return usoErr("referência de US inválida: %v", err)
			}
			var cicloPtr *int
			if cmd.Flags().Changed("ciclo") {
				cicloPtr = &ciclo
			}
			if plano {
				st, err := a.storeSomenteLeitura(cmd.Context())
				if err != nil {
					return err
				}
				coordSL := a.coordSomenteLeitura(st)
				ad := a.resolverAdaptadoresDespachoParaOnda(cmd.Context(), st, coordSL, 0, herdrWorkers, seletor, validador, codexHooks)
				res, err := despacho.PlanejarTransicao(cmd.Context(), st, coordSL, ad, despacho.OpcoesPlanoTransicao{
					US:               ref,
					Ciclo:            cicloPtr,
					Rodada:           rodada,
					OrigemEtapa:      origem,
					PRURL:            prURL,
					SHA:              sha,
					VersaoEntrega:    versao,
					RelatorioArquivo: relatorio,
					InicioEpoch:      inicioEpoch,
				})
				if err != nil {
					return err
				}
				if err := a.emit(res, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "plano transicao %s r%d %s (somente leitura) · elegivel=%v · bloqueios=%d\n",
						res.Central.US, res.Central.Rodada, res.Central.OrigemEtapa, res.Elegivel, len(res.Bloqueios))
					return err
				}); err != nil {
					return err
				}
				if !res.Elegivel {
					return errCodigoSaida{code: output.ExitConflict}
				}
				return nil
			}

			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			ad := a.resolverAdaptadoresDespachoParaOnda(ctx, st, coord, 0, herdrWorkers, seletor, validador, codexHooks)
			raizes, err := limpeza.RaizesDe(a.Env)
			if err != nil {
				return err
			}
			var ach *central.AchadosRevisao
			if strings.TrimSpace(achadosStr) != "" {
				ach, err = central.ParseAchados(achadosStr)
				if err != nil {
					return err
				}
			}
			var achLista []despacho.AchadoEstruturado
			if strings.TrimSpace(achadosArquivo) != "" {
				rawAch, rerr := os.ReadFile(achadosArquivo)
				if rerr != nil {
					return usoErr("não li --achados-arquivo %q: %v", achadosArquivo, rerr)
				}
				if uerr := json.Unmarshal(rawAch, &achLista); uerr != nil {
					return usoErr("--achados-arquivo JSON inválido: %v", uerr)
				}
			}
			for _, rawItem := range achadosItens {
				var it despacho.AchadoEstruturado
				if uerr := json.Unmarshal([]byte(rawItem), &it); uerr != nil {
					return usoErr("--achado-item JSON inválido: %v", uerr)
				}
				achLista = append(achLista, it)
			}
			itensSelTr, err := parseItensAplicados(itensAplicadosTr)
			if err != nil {
				return err
			}
			catAgyTr, err := carregarCatalogoAgyCLI(catalogoAgyPath)
			if err != nil {
				return err
			}
			var resIDPtr, resGenPtr *int64
			if resID > 0 {
				resIDPtr = &resID
			}
			if resGen > 0 {
				resGenPtr = &resGen
			}
			res, err := despacho.ExecutarTransicao(ctx, st, coord, ad, despacho.OpcoesTransicao{
				US:                       ref,
				OndaID:                   ondaID,
				OndaNome:                 ondaNome,
				Ciclo:                    cicloPtr,
				Rodada:                   rodada,
				OrigemEtapa:              origem,
				PRURL:                    prURL,
				SHA:                      sha,
				VersaoEntrega:            versao,
				RelatorioArquivo:         relatorio,
				InicioEpoch:              inicioEpoch,
				ReservaProdutoraID:       resIDPtr,
				ReservaProdutoraGeracao:  resGenPtr,
				ManterReservaProdutora:   manterReserva,
				AgenteProdutor:           agenteProd,
				PaneProdutor:             paneProd,
				ModeloProdutor:           modeloProd,
				EsforcoProdutor:          esforcoProd,
				FamiliaProdutor:          familiaProd,
				VereditoExplicito:        veredito,
				AchadosContagem:          ach,
				CausaRetorno:             causaRetorno,
				AchadosLista:             achLista,
				AnaliseIndependente:      analiseIndep,
				ItensAplicados:           itensSelTr,
				TitularExecucao:          titular,
				ConfigOrquestrador:       configOrq,
				RepoDir:                  repoDir,
				WorktreeDir:              worktreeDir,
				Branch:                   branch,
				BranchBase:               base,
				WorkspaceID:              workspace,
				RaizesLimpeza:            raizes,
				GlabConfigDirSucessor:    glabDirSuc,
				PacoteSucessorCaminho:    pacoteSuc,
				PromptSucessorTexto:      promptSuc,
				PromptTimeoutMS:          promptTimeoutMS,
				ModeloObservadoSucessor:  modeloObsSuc,
				EsforcoObservadoSucessor: esforcoObsSuc,
				CatalogoAgy:              catAgyTr,
				VersaoAgy:                versaoAgy,
				ExecutoresDeltaModelos:   execModelos,
				ExecutoresDeltaFamilias:  execFamilias,
				CotasEsgotadas:           cotasEsgotadas,
				Indisponiveis:            indisponiveis,
				ModoAutonomo:             modoAutonomo,
				AutorizacaoTirarDraft:    tirarDraft,
				PrecondicaoPendente:      precondicaoPendente,
				TTLReserva:               ttl,
			})
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "transicao #%d %s r%d %s · estado=%s · reaproveitada=%v · reserva_liberada=%v\n",
					res.Transicao.ID, res.Transicao.US, res.Transicao.Rodada, res.Transicao.OrigemEtapa,
					res.EstadoFinal, res.Reaproveitada, res.ReservaLiberada)
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&plano, "plano", false, "executa somente leitura sem mutar banco, disco, Git ou Herdr")
	cmd.Flags().Int64Var(&ondaID, "onda", 0, "id da onda")
	cmd.Flags().StringVar(&ondaNome, "onda-nome", "", "nome curto da onda")
	cmd.Flags().IntVar(&ciclo, "ciclo", 0, "ciclo da US")
	cmd.Flags().IntVar(&rodada, "rodada", 1, "rodada da entrega/revisão")
	cmd.Flags().IntVar(&versao, "versao", 0, "versão da entrega (0 = adotar versão lida do relatório)")
	cmd.Flags().StringVar(&origem, "origem", "implementacao", "etapa de origem: implementacao ou revisao")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR/MR (obrigatória)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA completo da entrega/revisão (obrigatório)")
	cmd.Flags().StringVar(&relatorio, "relatorio", "", "caminho do relatório do worker (obrigatório)")
	cmd.Flags().Int64Var(&inicioEpoch, "inicio-epoch", 0, "epoch Unix do início da rodada para validar frescor do relatório")
	cmd.Flags().Int64Var(&resID, "reserva", 0, "id da reserva produtora vigente")
	cmd.Flags().Int64Var(&resGen, "geracao", 0, "geração da reserva produtora vigente")
	cmd.Flags().BoolVar(&manterReserva, "manter-reserva", false, "mantém a reserva produtora vigente ao registrar uma PR intermediária da rodada (S3)")
	cmd.Flags().StringVar(&agenteProd, "agente-produtor", "", "nome do agente produtor no Herdr")
	cmd.Flags().StringVar(&paneProd, "pane-produtor", "", "pane_id do produtor")
	cmd.Flags().StringVar(&modeloProd, "modelo-produtor", "", "modelo efetivo do produtor")
	cmd.Flags().StringVar(&esforcoProd, "esforco-produtor", "", "esforço efetivo do produtor")
	cmd.Flags().StringVar(&familiaProd, "familia-produtor", "", "família efetiva do produtor")
	cmd.Flags().StringVar(&veredito, "veredito", "", "veredito explícito (aprovada, devolvida, bloqueada, falhou)")
	cmd.Flags().StringVar(&achadosStr, "achados", "", "contagem explícita de achados (bloqueante=N,serio=N,menor=N ou 0)")
	cmd.Flags().StringVar(&achadosArquivo, "achados-arquivo", "", "arquivo JSON com lista estruturada de achados por PR/classe (S4)")
	cmd.Flags().StringArrayVar(&achadosItens, "achado-item", nil, "achado estruturado em JSON por PR/classe (repetível)")
	cmd.Flags().StringArrayVar(&itensAplicadosTr, "item-aplicado", nil, "item de lote aplicado pelo envio ao sucessor como codigo:versao ou pendencia/codigo:versao (repetível; S4)")
	cmd.Flags().StringVar(&analiseIndep, "analise-independente", "", "resultado comprovado da análise independente (causa, efeito e controles) para 1ª troca técnica (S4)")
	cmd.Flags().StringVar(&causaRetorno, "causa-retorno", "", "causa de retorno controlada")
	cmd.Flags().StringVar(&titular, "titular", "", "identificador do titular da execução")
	cmd.Flags().StringVar(&configOrq, "config-orquestrador", "", "caminho do orquestrador.toml")
	cmd.Flags().StringVar(&repoDir, "repo", "", "caminho do repositório Git")
	cmd.Flags().StringVar(&worktreeDir, "worktree", "", "caminho do worktree Git")
	cmd.Flags().StringVar(&branch, "branch", "", "branch da US")
	cmd.Flags().StringVar(&base, "base", "", "branch base")
	cmd.Flags().StringVar(&workspace, "workspace", "", "workspace_id real do Herdr")
	cmd.Flags().StringVar(&glabDirSuc, "glab-config-dir-sucessor", "", "GLAB_CONFIG_DIR do papel sucessor")
	cmd.Flags().StringVar(&pacoteSuc, "pacote-sucessor", "", "caminho do pacote do sucessor")
	cmd.Flags().StringVar(&promptSuc, "prompt-sucessor", "", "texto do prompt do sucessor")
	cmd.Flags().StringVar(&modeloObsSuc, "modelo-observado-sucessor", "", "modelo real observado no pane do sucessor (conferência manual assistida; nunca apaga conflito/ambiguidade)")
	cmd.Flags().StringVar(&esforcoObsSuc, "esforco-observado-sucessor", "", "esforço real observado no pane do sucessor (conferência manual assistida)")
	cmd.Flags().StringVar(&catalogoAgyPath, "catalogo-agy-arquivo", "", "artefato local gerado por `agy --version` + `agy models` (versão lida do próprio arquivo, sem rede)")
	cmd.Flags().StringVar(&versaoAgy, "versao-agy", "", "versão ativa efetivamente identificada do agy (comparada com a versão contida no artefato)")
	cmd.Flags().IntVar(&promptTimeoutMS, "prompt-timeout-ms", 60000, "timeout em ms do envio do prompt")
	cmd.Flags().StringSliceVar(&execModelos, "executor-modelo", nil, "modelo de executor do delta (repetível)")
	cmd.Flags().StringSliceVar(&execFamilias, "executor-familia", nil, "família de executor do delta (repetível)")
	cmd.Flags().StringSliceVar(&cotasEsgotadas, "cota-esgotada", nil, "grupo/alias com cota esgotada (repetível)")
	cmd.Flags().StringSliceVar(&indisponiveis, "indisponivel", nil, "alias indisponível (repetível)")
	cmd.Flags().BoolVar(&modoAutonomo, "modo-autonomo", false, "autoriza acionar correção r+1 automaticamente")
	cmd.Flags().BoolVar(&tirarDraft, "tirar-draft", false, "autoriza retirar Draft após aprovação + CI no SHA atual")
	cmd.Flags().BoolVar(&precondicaoPendente, "precondicao-pendente", false, "mantém Draft quando há pré-condição pendente")
	cmd.Flags().DurationVar(&ttl, "ttl", central.TTLPadraoReserva, "validade da reserva do sucessor (5s..1h)")
	cmd.Flags().StringVar(&herdrWorkers, "herdr-workers", "", "caminho absoluto de herdr-workers.sh")
	cmd.Flags().StringVar(&seletor, "seletor", "", "seletor externo opcional (caminho absoluto; padrão: seleção nativa)")
	cmd.Flags().StringVar(&validador, "validador-relatorio", "", "validador externo opcional (caminho absoluto; padrão: validação nativa)")
	cmd.Flags().StringVar(&codexHooks, "codex-hooks", "", "caminho absoluto de codex-confiar-hooks.sh")
	return cmd
}

// parseItensAplicados lê a seleção explícita de itens de lote (S4): "codigo:versao" ou
// "pendencia/codigo:versao". A seleção nunca é inferida do texto do prompt.
func parseItensAplicados(brutos []string) ([]central.ItemAplicadoLote, error) {
	var out []central.ItemAplicadoLote
	for _, b := range brutos {
		b = strings.TrimSpace(b)
		i := strings.LastIndex(b, ":")
		if i <= 0 || i == len(b)-1 {
			return nil, usoErr("--item-aplicado %q inválido: use codigo:versao", b)
		}
		v, err := strconv.Atoi(b[i+1:])
		if err != nil || v < 1 {
			return nil, usoErr("--item-aplicado %q com versão inválida", b)
		}
		it := central.ItemAplicadoLote{Codigo: b[:i], Versao: v}
		if j := strings.Index(it.Codigo, "/"); j > 0 {
			n, err := strconv.Atoi(it.Codigo[:j])
			if err != nil || n < 1 {
				return nil, usoErr("--item-aplicado %q com pendência inválida", b)
			}
			it.PendenciaNumero, it.Codigo = n, it.Codigo[j+1:]
		}
		out = append(out, it)
	}
	return out, nil
}

func carregarCatalogoAgyCLI(caminho string) (*despacho.CatalogoAgy, error) {
	p := strings.TrimSpace(caminho)
	if p == "" {
		return nil, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, usoErr("não li --catalogo-agy-arquivo %q: %v", p, err)
	}
	return despacho.ParseCatalogoAgyModels(string(b)), nil
}
