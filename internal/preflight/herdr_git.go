package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	orqrt "github.com/BasisTI/orq/internal/runtime"
)

func verificarContrato(o Opcoes, add func(Item), addLacuna func(string, string, string, string)) *central.ContratoDespacho {
	var dados []byte
	var err error
	if len(o.ContratoDados) > 0 {
		dados = o.ContratoDados
	} else if strings.TrimSpace(o.ContratoPath) != "" {
		dados, err = os.ReadFile(strings.TrimSpace(o.ContratoPath))
		if err != nil {
			add(Item{
				Categoria:         "contrato",
				Nome:              "arquivo_contrato",
				Estado:            "erro",
				Codigo:            "contrato_ilegivel",
				Causa:             "não foi possível ler o arquivo de contrato informado",
				Impacto:           "impede validar seleção de agente, família e escopo de autorização",
				Correcao:          "informe um --contrato existente gerado por orq alias selecionar",
				OperacoesAfetadas: []string{OpPreCriacaoWorker, OpEnvioWorker},
				Origem:            "arquivo_local",
			})
			return nil
		}
	} else {
		add(Item{
			Categoria:         "contrato",
			Nome:              "contrato_despacho",
			Estado:            "nao_verificado",
			Codigo:            "contrato_nao_informado",
			Causa:             "--contrato não foi informado; seleção de agente e escopo não verificados",
			Impacto:           "pré-criação e envio de worker não podem ser liberados sem contrato validado",
			Correcao:          "passe --contrato <arquivo.json> emitido por orq alias selecionar",
			OperacoesAfetadas: []string{OpPreCriacaoWorker, OpEnvioWorker},
			Origem:            "validacao_local",
		})
		addLacuna("contrato", "contrato_despacho", "contrato_nao_informado", "contrato de seleção não fornecido")
		return nil
	}

	c, err := central.ParseContratoDespacho(dados)
	if err != nil {
		e := output.AsError(err)
		add(Item{
			Categoria:         "contrato",
			Nome:              "contrato_despacho",
			Estado:            "erro",
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "contrato inválido bloqueia pré-criação e envio do worker",
			Correcao:          e.Recovery,
			OperacoesAfetadas: []string{OpPreCriacaoWorker, OpEnvioWorker},
			Origem:            "validacao_local",
		})
		return nil
	}
	alvo := central.AlvoDespacho{}
	if o.OndaID > 0 {
		alvo.Onda = strconv.FormatInt(o.OndaID, 10)
	}
	res, err := central.ValidarContratoDespacho(c, alvo)
	if err != nil {
		e := output.AsError(err)
		add(Item{
			Categoria:         "contrato",
			Nome:              "contrato_despacho",
			Estado:            "erro",
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "contrato recusado pelas regras de separação/autorização",
			Correcao:          e.Recovery,
			OperacoesAfetadas: []string{OpPreCriacaoWorker, OpEnvioWorker},
			Origem:            "validacao_local",
		})
		return nil
	}
	add(Item{
		Categoria:         "contrato",
		Nome:              "contrato_despacho",
		Estado:            "ok",
		Codigo:            "contrato_valido",
		Causa:             fmt.Sprintf("contrato válido para %s/%s %s r%d (%s/%s [%s])", res.Projeto, res.US, res.Papel, res.Rodada, res.Harness, res.Modelo, res.Familia),
		OperacoesAfetadas: []string{OpPreCriacaoWorker, OpEnvioWorker},
		Origem:            "validacao_local",
		Observado: map[string]any{
			"projeto": res.Projeto,
			"us":      res.US,
			"papel":   res.Papel,
			"rodada":  res.Rodada,
			"harness": res.Harness,
			"modelo":  res.Modelo,
			"familia": res.Familia,
			"escopo":  res.Escopo,
		},
	})
	return &c
}

func verificarGitSomenteLeitura(ctx context.Context, o Opcoes, add func(Item), addLacuna func(string, string, string, string)) {
	dir := strings.TrimSpace(o.WorktreeDir)
	if dir == "" {
		dir = strings.TrimSpace(o.RepoDir)
	}
	if dir == "" {
		add(Item{
			Categoria:         "git",
			Nome:              "base_git",
			Estado:            "nao_verificado",
			Codigo:            "repo_nao_informado",
			Causa:             "--repo/--worktree não informado; base Git não verificada",
			Impacto:           "pré-criação de worker não pode ser liberada sem conferir a base Git",
			Correcao:          "informe --repo <caminho> ou --worktree <caminho> (e --base <branch>)",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
		})
		addLacuna("git", "base_git", "repo_nao_informado", "repositório/worktree alvo não informado")
		return
	}

	rodarGit := func(args ...string) (string, error) {
		// Estritamente somente leitura (C6/M1): sem optional locks, sem fsmonitor, sem
		// untrackedCache e sem regravar split-index/sharedindex.
		full := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.splitIndex=false", "-C", dir}, args...)
		out, err := o.Ferramentas.Rodar(ctx, "git", full...)
		return strings.TrimSpace(string(out)), err
	}

	if inside, err := rodarGit("rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		add(Item{
			Categoria:         "git",
			Nome:              "base_git",
			Estado:            "erro",
			Codigo:            "git_repo_invalido",
			Causa:             "caminho informado não é um repositório/worktree Git legível",
			Impacto:           "bloqueia preparação de worktree e pré-criação",
			Correcao:          "confira o caminho de --repo/--worktree",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
		})
		return
	}

	headSHA, errHead := rodarGit("rev-parse", "HEAD")
	if errHead != nil || headSHA == "" {
		add(Item{
			Categoria:         "git",
			Nome:              "git_head",
			Estado:            "erro",
			Codigo:            "git_head_indisponivel",
			Causa:             "não foi possível resolver HEAD no repositório local",
			Impacto:           "impede validar commit base do despacho",
			Correcao:          "confira o estado do repositório Git",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
		})
		return
	}

	branchAtual, errSym := rodarGit("symbolic-ref", "--quiet", "--short", "HEAD")
	headDestacado := errSym != nil || branchAtual == ""
	shallow, _ := rodarGit("rev-parse", "--is-shallow-repository")
	historicoIncompleto := shallow == "true"

	// M1: detectar split-index (sharedindex.*) e clone parcial/promisor (extensions.partialclone,
	// remote.*.promisor, remote.*.partialclonefilter ou *.promisor em objects/pack) via caminho
	// literal ANTES de qualquer comando que leia o índice ou possa disparar busca implícita de objetos.
	if gitDir, errGD := rodarGit("rev-parse", "--git-dir"); errGD == nil && gitDir != "" {
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
		temParcial := false
		if extPC, errPC := rodarGit("config", "--get", "extensions.partialclone"); errPC == nil && strings.TrimSpace(extPC) != "" {
			temParcial = true
		}
		if !temParcial {
			if remPC, errRPC := rodarGit("config", "--get-regexp", `^remote\..*\.(promisor|partialclonefilter)$`); errRPC == nil && strings.TrimSpace(remPC) != "" {
				temParcial = true
			}
		}
		if !temParcial {
			if entsPack, errPack := os.ReadDir(filepath.Join(gitDir, "objects", "pack")); errPack == nil {
				for _, ent := range entsPack {
					if strings.HasSuffix(ent.Name(), ".promisor") {
						temParcial = true
						break
					}
				}
			}
		}
		if temParcial {
			add(Item{
				Categoria:         "git",
				Nome:              "git_arvore",
				Estado:            "nao_verificado",
				Codigo:            "git_clone_parcial_sem_leitura_pura",
				Causa:             "repositório é clone parcial (promisor); inspeção de objetos/índice omitida para não disparar busca implícita nem gravar packs",
				Impacto:           "limpeza da árvore e histórico não comprovados em modo estritamente somente leitura",
				Correcao:          "use clone completo local ou confira a árvore fora do pré-voo somente leitura",
				OperacoesAfetadas: []string{OpPreCriacaoWorker},
				Origem:            "git_leitura",
				Observado:         map[string]any{"head_sha": headSHA, "branch": branchAtual, "clone_parcial": true},
			})
			addLacuna("git", "git_arvore", "git_clone_parcial_sem_leitura_pura", "clone parcial/promisor; leitura de árvore omitida para evitar busca implícita de objetos")
			return
		}

		temShared := false
		if ents, errDir := os.ReadDir(gitDir); errDir == nil {
			for _, ent := range ents {
				if strings.HasPrefix(ent.Name(), "sharedindex.") {
					temShared = true
					break
				}
			}
		}
		if temShared {
			add(Item{
				Categoria:         "git",
				Nome:              "git_arvore",
				Estado:            "nao_verificado",
				Codigo:            "git_split_index_sem_leitura_pura",
				Causa:             "repositório usa split-index (sharedindex.*); inspeção do índice omitida para não alterar metadados",
				Impacto:           "limpeza da árvore não comprovada em modo estritamente somente leitura",
				Correcao:          "confira `git status` manualmente fora do pré-voo ou desative core.splitIndex",
				OperacoesAfetadas: []string{OpPreCriacaoWorker},
				Origem:            "git_leitura",
				Observado:         map[string]any{"head_sha": headSHA, "branch": branchAtual, "split_index": true},
			})
			addLacuna("git", "git_arvore", "git_split_index_sem_leitura_pura", "repositório com split-index; leitura do índice omitida para preservar metadados")
			return
		}
	}

	// M1: usar diff-index + ls-files em vez de `git status` para nunca regravar .git/index!
	diffOut, errDiff := rodarGit("diff-index", "--name-only", "HEAD")
	untrackedOut, errUnt := rodarGit("ls-files", "--others", "--exclude-standard")
	if errDiff != nil || errUnt != nil {
		add(Item{
			Categoria:         "git",
			Nome:              "git_arvore",
			Estado:            "nao_verificado",
			Codigo:            "git_status_falhou",
			Causa:             "não foi possível inspecionar a árvore de trabalho em modo somente leitura",
			Impacto:           "limpeza da árvore não comprovada",
			Correcao:          "verifique permissões do repositório Git",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
		})
		addLacuna("git", "git_arvore", "git_status_falhou", "inspeção somente leitura da árvore Git falhou")
		return
	}
	arvoreSuja := diffOut != "" || untrackedOut != ""

	obs := map[string]any{
		"head_sha":             headSHA,
		"branch":               branchAtual,
		"head_destacado":       headDestacado,
		"arvore_suja":          arvoreSuja,
		"historico_incompleto": historicoIncompleto,
		"escopo_comparacao":    "local_sem_fetch",
	}

	if historicoIncompleto {
		add(Item{
			Categoria:         "git",
			Nome:              "git_historico",
			Estado:            "aviso",
			Codigo:            "git_historico_incompleto",
			Causa:             "repositório shallow (histórico incompleto); comparação de ancestralidade pode ser parcial",
			Impacto:           "cálculo de divergência com a base pode ser impreciso sem histórico completo",
			Correcao:          "se necessário, atualize o clone antes do despacho (fora do pré-voo)",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
			Observado:         obs,
		})
		addLacuna("git", "git_historico", "git_historico_incompleto", "repositório shallow sem histórico completo")
	}
	if headDestacado {
		add(Item{
			Categoria:         "git",
			Nome:              "git_head",
			Estado:            "erro",
			Codigo:            "git_head_destacado",
			Causa:             "repositório em HEAD destacado (detached HEAD)",
			Impacto:           "impede assumir branch ativa segura para o despacho",
			Correcao:          "posicione o worktree numa branch explícita antes de despachar",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
			Observado:         obs,
		})
	}
	if arvoreSuja {
		add(Item{
			Categoria:         "git",
			Nome:              "git_arvore",
			Estado:            "erro",
			Codigo:            "git_arvore_suja",
			Causa:             "árvore de trabalho possui alterações locais não commitadas",
			Impacto:           "despacho sobre árvore suja pode misturar mudanças não rastreadas",
			Correcao:          "limpe, guarde ou isole as alterações em outro worktree antes de despachar",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
			Observado:         obs,
		})
	}

	base := strings.TrimSpace(o.BranchBase)
	if base == "" {
		// B4: omitir --base não pode liberar pre_criacao_worker sem comparar a referência base.
		add(Item{
			Categoria:         "git",
			Nome:              "git_base",
			Estado:            "nao_verificado",
			Codigo:            "git_base_nao_informada",
			Causa:             "--base não informada; alinhamento com a branch base não verificado",
			Impacto:           "pré-criação de worker não pode ser liberada sem conferir a referência base",
			Correcao:          "informe --base <branch> para validar o alinhamento local",
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
			Observado:         obs,
		})
		addLacuna("git", "git_base", "git_base_nao_informada", "branch base não informada")
		return
	}
	if base != "" {
		baseSHA, errBase := rodarGit("rev-parse", "--verify", base+"^{commit}")
		if errBase != nil || baseSHA == "" {
			add(Item{
				Categoria:         "git",
				Nome:              "git_base",
				Estado:            "erro",
				Codigo:            "git_base_ausente",
				Causa:             fmt.Sprintf("referência base local %q não encontrada (sem fetch implícito)", base),
				Impacto:           "impede comprovar alinhamento com a branch base esperada",
				Correcao:          fmt.Sprintf("confira o nome de --base ou atualize refs locais antes do pré-voo"),
				OperacoesAfetadas: []string{OpPreCriacaoWorker},
				Origem:            "git_leitura",
				Observado:         obs,
			})
			return
		}
		obs["base"] = base
		obs["base_sha"] = baseSHA
		cont, errCnt := rodarGit("rev-list", "--left-right", "--count", base+"...HEAD")
		if errCnt == nil {
			partes := strings.Fields(cont)
			if len(partes) == 2 {
				atras, _ := strconv.Atoi(partes[0])
				frente, _ := strconv.Atoi(partes[1])
				obs["atras_base_local"] = atras
				obs["frente_base_local"] = frente
				if atras > 0 {
					add(Item{
						Categoria:         "git",
						Nome:              "git_base",
						Estado:            "erro",
						Codigo:            "git_branch_divergente",
						Causa:             fmt.Sprintf("HEAD local está %d commit(s) atrás da base local %s (%d à frente); comparação apenas local, sem afirmar atualidade remota", atras, base, frente),
						Impacto:           "despachar sem incorporar a base local pode gerar conflitos ou revisão sobre base obsoleta",
						Correcao:          fmt.Sprintf("atualize a branch sobre %s antes do despacho", base),
						OperacoesAfetadas: []string{OpPreCriacaoWorker},
						Origem:            "git_leitura",
						Observado:         obs,
					})
					return
				}
			}
		}
	}

	if !headDestacado && !arvoreSuja {
		add(Item{
			Categoria:         "git",
			Nome:              "base_git",
			Estado:            "ok",
			Codigo:            "git_base_ok",
			Causa:             fmt.Sprintf("repositório local limpo em %s (%s); sem fetch implícito", branchAtual, headSHA[:min(7, len(headSHA))]),
			OperacoesAfetadas: []string{OpPreCriacaoWorker},
			Origem:            "git_leitura",
			Observado:         obs,
		})
	}
}

func verificarHerdrEIdentidade(ctx context.Context, o Opcoes, cli *api.Cliente, contrato *central.ContratoDespacho, herdrOK bool, add func(Item), addLacuna func(string, string, string, string)) {
	// B3: no perfil Desktop (herdr-core), lê snapshot via hc connect sem exigir `herdr api snapshot`.
	rtExplicito := strings.TrimSpace(o.Env("ORQ_RUNTIME"))
	_, errHerdrBin := o.Ferramentas.Resolver("herdr")
	_, errHCBin := o.Ferramentas.Resolver("hc")
	ehDesktop := rtExplicito == central.RuntimeHerdrCore || strings.TrimSpace(o.Env("HC_TERMINAL_ID")) != "" || (rtExplicito == "" && errHCBin == nil && errHerdrBin != nil)

	var sessao central.SessaoHerdr
	var outSnap []byte
	if ehDesktop {
		hc := &orqrt.HerdrCore{
			Ferramentas: o.Ferramentas,
			Sessao:      strings.TrimSpace(o.Env("HC_SESSION")),
		}
		var errHC error
		sessao, errHC = hc.Snapshot(ctx)
		if errHC != nil {
			add(Item{
				Categoria:         "identidade",
				Nome:              "herdr_snapshot",
				Estado:            "erro",
				Codigo:            "hc_indisponivel",
				Causa:             fmt.Sprintf("não foi possível consultar snapshot do herdr-core (hc): %v", errHC),
				Impacto:           "impede comprovar core_id e terminais reais no herdr-core",
				Correcao:          "confira se o servidor hc está ativo e acessível em HC_SESSION",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_core_leitura",
			})
			return
		}
	} else {
		// Ler snapshot real do Herdr via `herdr api snapshot` (envelope result.snapshot, #436).
		var errSnap error
		outSnap, errSnap = o.Ferramentas.Rodar(ctx, "herdr", "api", "snapshot")
		if errSnap != nil {
			add(Item{
				Categoria:         "identidade",
				Nome:              "herdr_snapshot",
				Estado:            "erro",
				Codigo:            "herdr_indisponivel",
				Causa:             "não foi possível consultar `herdr api snapshot`",
				Impacto:           "impede comprovar workspace, pane e agente reais no Herdr",
				Correcao:          "confira se o Herdr está ativo e acessível via socket",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
			})
			return
		}
		var errParse error
		sessao, errParse = enriquecer.ParseSessaoHerdr(outSnap)
		if errParse != nil {
			add(Item{
				Categoria:         "identidade",
				Nome:              "herdr_snapshot",
				Estado:            "erro",
				Codigo:            "herdr_snapshot_invalido",
				Causa:             "resposta de `herdr api snapshot` sem envelope result.snapshot válido",
				Impacto:           "impede identificar panes e workspaces reais do Herdr",
				Correcao:          "confira a versão do Herdr (>= " + MinHerdrVersion + ") e a integridade do servidor Herdr",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
				Observado:         map[string]any{"bytes_brutos": len(outSnap)},
			})
			return
		}
	}
	bruto := inspecionarSnapshotBrutoHerdr(outSnap)

	// Confrontar variáveis herdadas ($HERDR_PANE_ID / $HC_TERMINAL_ID, $HERDR_WORKSPACE_ID) com o snapshot real (#436 / B3).
	envPane := strings.TrimSpace(o.Env("HERDR_PANE_ID"))
	if ehDesktop && envPane == "" {
		envPane = strings.TrimSpace(o.Env("HC_TERMINAL_ID"))
	}
	envWS := strings.TrimSpace(o.Env("HERDR_WORKSPACE_ID"))
	paneAlvo := strings.TrimSpace(o.PaneAlvo)
	wsAlvo := strings.TrimSpace(o.WorkspaceAlvo)

	// Coordenador registrado na Central (B1: não silenciar falha quando --coord foi informado).
	var coordPaneReg string
	var coordWSReg string
	identidadeOK := true
	if strings.TrimSpace(o.CoordNome) != "" {
		if cli == nil {
			identidadeOK = false
			add(Item{
				Categoria:         "identidade",
				Nome:              "coordenador_central",
				Estado:            "nao_verificado",
				Codigo:            "coordenador_nao_comprovado",
				Causa:             fmt.Sprintf("não foi possível comprovar o coordenador %q na Central em modo somente leitura", o.CoordNome),
				Impacto:           "identidade do coordenador chamador não verificada",
				Correcao:          "garanta acesso somente leitura à Central ou confira o registro do coordenador",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "preflight_http",
			})
		} else {
			coords, errCoords := cli.ListarCoords(ctx)
			if errCoords != nil {
				identidadeOK = false
				add(Item{
					Categoria:         "identidade",
					Nome:              "coordenador_central",
					Estado:            "nao_verificado",
					Codigo:            "coordenador_nao_comprovado",
					Causa:             fmt.Sprintf("falha ao consultar coordenador %q na Central", o.CoordNome),
					Impacto:           "identidade do coordenador chamador não verificada",
					Correcao:          "confira acesso à Central",
					OperacoesAfetadas: []string{OpEnvioWorker},
					Origem:            "preflight_http",
				})
			} else {
				achouCoord := false
				for _, c := range coords {
					if c.Nome == strings.TrimSpace(o.CoordNome) {
						achouCoord = true
						if c.PaneID != nil {
							coordPaneReg = *c.PaneID
						}
						if c.WorkspaceID != nil {
							coordWSReg = *c.WorkspaceID
						}
						break
					}
				}
				if !achouCoord {
					identidadeOK = false
					add(Item{
						Categoria:         "identidade",
						Nome:              "coordenador_central",
						Estado:            "erro",
						Codigo:            "coordenador_nao_registrado",
						Causa:             fmt.Sprintf("coordenador %q não está registrado na Central", o.CoordNome),
						Impacto:           "identidade do chamador não comprovada",
						Correcao:          "registre o coordenador com `orq coord registrar <nome> --modelo <id>`",
						OperacoesAfetadas: []string{OpEnvioWorker},
						Origem:            "preflight_http",
					})
				} else if strings.TrimSpace(coordPaneReg) == "" {
					// B1/B2 (R5): a Central preserva o nome do coordenador antigo com pane_id=NULL
					// após outro coordenador assumir o pane; nunca preencher vínculo ausente pelo ambiente herdado.
					identidadeOK = false
					add(Item{
						Categoria:         "identidade",
						Nome:              "coordenador_central",
						Estado:            "erro",
						Codigo:            "coordenador_sem_pane_vinculado",
						Causa:             fmt.Sprintf("coordenador %q não possui pane vinculado ativo na Central (vínculo removido ou transferido)", o.CoordNome),
						Impacto:           "impede comprovar a titularidade do chamador para envio ou leitura de pane",
						Correcao:          "reassuma o pane com `orq coord registrar <nome> --modelo <id>` ou use o coordenador titular atual",
						OperacoesAfetadas: []string{OpEnvioWorker},
						Origem:            "preflight_http",
					})
				} else if pCoordReal, okCoordReal := bruto.panes[coordPaneReg]; !okCoordReal {
					identidadeOK = false
					add(Item{
						Categoria:         "identidade",
						Nome:              "coordenador_pane",
						Estado:            "erro",
						Codigo:            "coordenador_pane_inexistente",
						Causa:             fmt.Sprintf("pane registrado (%s) do coordenador %q não existe na lista real `panes` do Herdr", coordPaneReg, o.CoordNome),
						Impacto:           "impede comprovar a existência real do chamador no Herdr",
						Correcao:          "atualize o registro do coordenador com `orq coord registrar <nome> --modelo <id>`",
						OperacoesAfetadas: []string{OpEnvioWorker},
						Origem:            "herdr_e_central",
						Observado:         map[string]any{"coordenador_pane": coordPaneReg},
					})
				} else if strings.TrimSpace(coordWSReg) != "" && strings.TrimSpace(pCoordReal.WorkspaceID) != "" && pCoordReal.WorkspaceID != coordWSReg {
					identidadeOK = false
					add(Item{
						Categoria:         "identidade",
						Nome:              "coordenador_workspace",
						Estado:            "erro",
						Codigo:            "coordenador_workspace_divergente",
						Causa:             fmt.Sprintf("workspace real (%s) do pane do coordenador %q difere do registrado (%s)", pCoordReal.WorkspaceID, o.CoordNome, coordWSReg),
						Impacto:           "identidade do coordenador chamador contradiz o workspace registrado",
						Correcao:          "confira o workspace do coordenador registrado com `orq coord registrar <nome> --modelo <id>`",
						OperacoesAfetadas: []string{OpEnvioWorker},
						Origem:            "herdr_e_central",
						Observado:         map[string]any{"workspace_real": pCoordReal.WorkspaceID, "coordenador_workspace": coordWSReg},
					})
				}
			}
		}
	}

	// Detectar variável herdada apontando para outro pane ou workspace errado (#436 / C5).
	if envPane != "" {
		pEnv, existeEnv := sessao.Panes[envPane]
		if !existeEnv {
			identidadeOK = false
			add(Item{
				Categoria:         "identidade",
				Nome:              "variaveis_herdadas",
				Estado:            "erro",
				Codigo:            "identidade_pane_divergente",
				Causa:             fmt.Sprintf("$HERDR_PANE_ID (%s) não existe no snapshot real do Herdr", envPane),
				Impacto:           "comandos implícitos podem endereçar pane inexistente",
				Correcao:          "informe --pane explicitamente e confira o registro do coordenador",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
				Observado:         map[string]any{"env_pane": envPane},
			})
		} else {
			if envWS != "" && pEnv.WorkspaceID != "" && pEnv.WorkspaceID != envWS {
				identidadeOK = false
				add(Item{
					Categoria:         "identidade",
					Nome:              "variaveis_herdadas",
					Estado:            "erro",
					Codigo:            "identidade_workspace_divergente",
					Causa:             fmt.Sprintf("$HERDR_WORKSPACE_ID (%s) diverge do workspace real (%s) do pane %s", envWS, pEnv.WorkspaceID, envPane),
					Impacto:           "variáveis herdadas inconsistentes podem abrir workers no workspace errado",
					Correcao:          "informe --workspace e --pane explicitamente a partir do snapshot real",
					OperacoesAfetadas: []string{OpEnvioWorker},
					Origem:            "herdr_leitura",
					Observado:         map[string]any{"env_pane": envPane, "env_workspace": envWS, "workspace_real": pEnv.WorkspaceID},
				})
			}
			if coordPaneReg != "" && envPane != coordPaneReg {
				identidadeOK = false
				add(Item{
					Categoria:         "identidade",
					Nome:              "coordenador_pane",
					Estado:            "erro",
					Codigo:            "identidade_pane_divergente",
					Causa:             fmt.Sprintf("$HERDR_PANE_ID herdado (%s) aponta para pane diferente do coordenador registrado (%s)", envPane, coordPaneReg),
					Impacto:           "identidade herdada contraditória impede confiar em resolução implícita de pane",
					Correcao:          "passe --pane explícito ou confira `orq coord registrar <nome> --modelo <id>` no pane real do coordenador",
					OperacoesAfetadas: []string{OpEnvioWorker},
					Origem:            "herdr_e_central",
					Observado:         map[string]any{"env_pane": envPane, "coordenador_pane": coordPaneReg, "env_agente": pEnv.Nome},
				})
			}
			if coordWSReg != "" && pEnv.WorkspaceID != "" && pEnv.WorkspaceID != coordWSReg {
				identidadeOK = false
				add(Item{
					Categoria:         "identidade",
					Nome:              "coordenador_workspace",
					Estado:            "erro",
					Codigo:            "coordenador_workspace_divergente",
					Causa:             fmt.Sprintf("workspace real do pane (%s) difere do workspace registrado no coordenador (%s)", pEnv.WorkspaceID, coordWSReg),
					Impacto:           "identidade do coordenador chamador contradiz o workspace registrado",
					Correcao:          "confira o workspace do coordenador registrado com `orq coord registrar <nome> --modelo <id>`",
					OperacoesAfetadas: []string{OpEnvioWorker},
					Origem:            "herdr_e_central",
					Observado:         map[string]any{"workspace_real": pEnv.WorkspaceID, "coordenador_workspace": coordWSReg},
				})
			}
		}
	}

	// Para envio_worker: exigir evidência do alvo real (pane, workspace, ocupante vivo, modelo/harness com origem).
	if paneAlvo == "" {
		add(Item{
			Categoria:         "identidade",
			Nome:              "alvo_envio",
			Estado:            "nao_verificado",
			Codigo:            "pane_alvo_nao_informado",
			Causa:             "--pane do worker alvo não foi informado; identidade real para envio não verificada",
			Impacto:           "bloqueia apenas envio_worker; pré-criação segue independente",
			Correcao:          "após criar o pane do worker, passe --pane, --modelo, --harness e --origem-evidencia",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "validacao_local",
			Observado:         map[string]any{"panes_no_snapshot": len(sessao.Panes)},
		})
		addLacuna("identidade", "alvo_envio", "pane_alvo_nao_informado", "pane alvo ainda não informado para envio")
		return
	}

	pReal, existePaneReal := bruto.panes[paneAlvo]
	pAlvo, okAlvo := sessao.Panes[paneAlvo]
	if !existePaneReal || !okAlvo {
		add(Item{
			Categoria:         "identidade",
			Nome:              "pane_alvo",
			Estado:            "erro",
			Codigo:            "pane_alvo_inexistente",
			Causa:             fmt.Sprintf("pane alvo %s não existe na lista real `panes` do snapshot do Herdr (nunca sintetizado apenas por `agents`)", paneAlvo),
			Impacto:           "impede enviar prompt ou ler texto de um pane inexistente no snapshot real",
			Correcao:          "confira o pane criado no Herdr antes do envio",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "em_panes": existePaneReal},
		})
		return
	}
	// B1/B2: exigir concordância estrita entre `panes` e `agents` (workspace_id e status).
	for _, ag := range bruto.agentesPorPane[paneAlvo] {
		if strings.TrimSpace(ag.WorkspaceID) != "" && strings.TrimSpace(pReal.WorkspaceID) != "" && ag.WorkspaceID != pReal.WorkspaceID {
			add(Item{
				Categoria:         "identidade",
				Nome:              "workspace_alvo",
				Estado:            "erro",
				Codigo:            "workspace_agente_divergente",
				Causa:             fmt.Sprintf("snapshot contraditório para pane %s: `panes` reporta workspace %s, mas `agents` reporta %s", paneAlvo, pReal.WorkspaceID, ag.WorkspaceID),
				Impacto:           "identidade contraditória entre `panes` e `agents` bloqueia envio e leitura do pane",
				Correcao:          "reconcilie o estado do Herdr antes de enviar trabalho ao pane alvo",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
				Observado:         map[string]any{"pane_alvo": paneAlvo, "workspace_pane": pReal.WorkspaceID, "workspace_agent": ag.WorkspaceID},
			})
			return
		}
		if ag.AgentStatus != nil && !statusAgenteVivo(*ag.AgentStatus) {
			add(Item{
				Categoria:         "identidade",
				Nome:              "agente_alvo",
				Estado:            "erro",
				Codigo:            "agente_alvo_inativo",
				Causa:             fmt.Sprintf("agente no pane %s não está em estado vivo verificável (`agents` reporta status=%q)", paneAlvo, *ag.AgentStatus),
				Impacto:           "impede enviar prompt ou ler texto de agente offline/inativo",
				Correcao:          "confira se o agente está ativo no pane alvo antes do envio",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
				Observado:         map[string]any{"pane_alvo": paneAlvo, "status_agent": *ag.AgentStatus},
			})
			return
		}
	}
	if pReal.AgentStatus != nil && !statusAgenteVivo(*pReal.AgentStatus) {
		add(Item{
			Categoria:         "identidade",
			Nome:              "agente_alvo",
			Estado:            "erro",
			Codigo:            "agente_alvo_inativo",
			Causa:             fmt.Sprintf("pane %s não está em estado vivo verificável (`panes` reporta status=%q)", paneAlvo, *pReal.AgentStatus),
			Impacto:           "impede enviar prompt ou ler texto de pane com agente offline/inativo",
			Correcao:          "confira se o agente está ativo no pane alvo antes do envio",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "status_pane": *pReal.AgentStatus},
		})
		return
	}
	// B1: exigir prova independente do destinatário (--workspace e --agente obrigatórios para envio_worker).
	if wsAlvo == "" {
		add(Item{
			Categoria:         "identidade",
			Nome:              "workspace_alvo",
			Estado:            "nao_verificado",
			Codigo:            "workspace_alvo_nao_informado",
			Causa:             "--workspace esperado do alvo não foi informado; não é possível comprovar o workspace de destino",
			Impacto:           "impede liberar envio_worker sem prova independente do workspace",
			Correcao:          "passe --workspace <id> esperado do worker alvo",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "validacao_local",
		})
		addLacuna("identidade", "workspace_alvo", "workspace_alvo_nao_informado", "workspace esperado não informado")
		return
	}
	if pAlvo.WorkspaceID != wsAlvo || pReal.WorkspaceID != wsAlvo {
		add(Item{
			Categoria:         "identidade",
			Nome:              "workspace_alvo",
			Estado:            "erro",
			Codigo:            "workspace_alvo_divergente",
			Causa:             fmt.Sprintf("pane alvo %s está no workspace %s, diferente do esperado %s", paneAlvo, pReal.WorkspaceID, wsAlvo),
			Impacto:           "impede enviar prompt ao workspace errado",
			Correcao:          "confira o workspace real do pane alvo",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "workspace_esperado": wsAlvo, "workspace_real": pReal.WorkspaceID},
		})
		return
	}
	// B1: exigir ocupante vivo (agente detectado com status vivo verificável) e --agente esperado explícito.
	if strings.TrimSpace(pAlvo.Agente) == "" || !statusAgenteVivo(pAlvo.Status) {
		add(Item{
			Categoria:         "identidade",
			Nome:              "agente_alvo",
			Estado:            "erro",
			Codigo:            "agente_alvo_ausente",
			Causa:             fmt.Sprintf("pane alvo %s está sem agente vivo verificável no Herdr (status=%q)", paneAlvo, pAlvo.Status),
			Impacto:           "impede enviar prompt a um shell vazio ou agente offline/encerrado",
			Correcao:          "inicie o agente esperado no pane alvo antes do envio",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "status_real": pAlvo.Status},
		})
		return
	}
	if strings.TrimSpace(o.AgenteAlvo) == "" {
		add(Item{
			Categoria:         "identidade",
			Nome:              "agente_alvo",
			Estado:            "nao_verificado",
			Codigo:            "agente_alvo_nao_informado",
			Causa:             "--agente esperado do alvo não foi informado; risco de enviar para worker de outra US",
			Impacto:           "impede liberar envio_worker sem prova independente do ocupante esperado",
			Correcao:          "passe --agente <nome> esperado do worker alvo (ex.: tg-147_executor)",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "validacao_local",
		})
		addLacuna("identidade", "agente_alvo", "agente_alvo_nao_informado", "nome de agente esperado não informado")
		return
	}
	if pAlvo.Nome != strings.TrimSpace(o.AgenteAlvo) || (pReal.Name != nil && strings.TrimSpace(*pReal.Name) != "" && strings.TrimSpace(*pReal.Name) != strings.TrimSpace(o.AgenteAlvo)) {
		add(Item{
			Categoria:         "identidade",
			Nome:              "agente_alvo",
			Estado:            "erro",
			Codigo:            "agente_alvo_divergente",
			Causa:             fmt.Sprintf("pane %s hospeda o agente %q, diferente do alvo esperado %q", paneAlvo, pAlvo.Nome, strings.TrimSpace(o.AgenteAlvo)),
			Impacto:           "impede enviar prompt para o agente errado",
			Correcao:          "confira o nome do agente no pane alvo",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "agente_esperado": strings.TrimSpace(o.AgenteAlvo), "agente_real": pAlvo.Nome},
		})
		return
	}
	// B1: --harness informado não pode sobrepor harness real divergente observado no snapshot (`panes` ou `agents`).
	if strings.TrimSpace(o.HarnessObs) != "" && (!strings.EqualFold(strings.TrimSpace(o.HarnessObs), strings.TrimSpace(pAlvo.Agente)) || (pReal.Agent != nil && strings.TrimSpace(*pReal.Agent) != "" && !strings.EqualFold(strings.TrimSpace(o.HarnessObs), strings.TrimSpace(*pReal.Agent)))) {
		add(Item{
			Categoria:         "identidade",
			Nome:              "harness_alvo",
			Estado:            "erro",
			Codigo:            "harness_alvo_divergente",
			Causa:             fmt.Sprintf("pane %s roda harness real %q no Herdr, divergente do informado %q", paneAlvo, pAlvo.Agente, strings.TrimSpace(o.HarnessObs)),
			Impacto:           "impede enviar prompt para agente de harness diferente do esperado",
			Correcao:          "confira o harness real no snapshot do Herdr antes do envio",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado:         map[string]any{"pane_alvo": paneAlvo, "harness_real": pAlvo.Agente, "harness_informado": strings.TrimSpace(o.HarnessObs)},
		})
		return
	}

	// Conferência do modelo real observado contra o contrato (nunca inferido por alias/nome/terminal).
	if contrato == nil {
		return
	}
	if strings.TrimSpace(o.ModeloObs) == "" || strings.TrimSpace(o.OrigemEvidencia) == "" {
		add(Item{
			Categoria:         "identidade",
			Nome:              "modelo_observado",
			Estado:            "nao_verificado",
			Codigo:            "evidencia_modelo_ausente",
			Causa:             "snapshot do Herdr não expõe modelo/esforço; falta --modelo e --origem-evidencia para comprovar o alvo real",
			Impacto:           "impede liberar envio_worker sem comprovar modelo real (nunca inferido pelo alias)",
			Correcao:          "forneça --modelo, --esforco, --harness e --origem-evidencia com a fonte da observação real",
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "herdr_leitura",
			Observado: map[string]any{
				"pane_alvo":       paneAlvo,
				"referencia_alvo": sessao.Referencia(paneAlvo),
				"workspace_real":  pAlvo.WorkspaceID,
				"agente_real":     pAlvo.Nome,
				"status_real":     pAlvo.Status,
			},
		})
		addLacuna("identidade", "modelo_observado", "evidencia_modelo_ausente", "modelo real não comprovado com origem declarada")
		return
	}

	// Usa sempre o harness real observado no snapshot do Herdr (nunca sobrescrito pela flag).
	resConf, errConf := central.ConferirModeloObservado(*contrato, central.IdentidadeObservada{
		PaneID:  paneAlvo,
		Harness: strings.TrimSpace(pAlvo.Agente),
		Modelo:  strings.TrimSpace(o.ModeloObs),
		Esforco: strings.TrimSpace(o.EsforcoObs),
		Familia: strings.TrimSpace(o.FamiliaObs),
	})
	if errConf != nil {
		e := output.AsError(errConf)
		add(Item{
			Categoria:         "identidade",
			Nome:              "modelo_observado",
			Estado:            "erro",
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "divergência de modelo/harness/família bloqueia envio ao worker",
			Correcao:          e.Recovery,
			OperacoesAfetadas: []string{OpEnvioWorker},
			Origem:            "evidencia:" + SanitizarTexto(o.OrigemEvidencia, 40),
			Observado: map[string]any{
				"pane_alvo":        paneAlvo,
				"referencia_alvo":  sessao.Referencia(paneAlvo),
				"modelo_observado": strings.TrimSpace(o.ModeloObs),
				"origem_evidencia": SanitizarTexto(o.OrigemEvidencia, 40),
			},
		})
		return
	}
	add(Item{
		Categoria:         "identidade",
		Nome:              "identidade_alvo",
		Estado:            "ok",
		Codigo:            "identidade_alvo_ok",
		Causa:             fmt.Sprintf("alvo %s conferido: %s [%s] (harness=%s, origem=%s)", sessao.Referencia(paneAlvo), resConf.ObservadoModelo, resConf.ObservadoFamilia, resConf.EsperadoHarness, SanitizarTexto(o.OrigemEvidencia, 40)),
		OperacoesAfetadas: []string{OpEnvioWorker},
		Origem:            "evidencia:" + SanitizarTexto(o.OrigemEvidencia, 40),
		Observado: map[string]any{
			"pane_alvo":        paneAlvo,
			"referencia_alvo":  sessao.Referencia(paneAlvo),
			"workspace_real":   pAlvo.WorkspaceID,
			"agente_real":      pAlvo.Nome,
			"status_real":      pAlvo.Status,
			"modelo_observado": resConf.ObservadoModelo,
			"familia":          resConf.ObservadoFamilia,
			"origem_evidencia": SanitizarTexto(o.OrigemEvidencia, 40),
		},
	})

	// B2: somente DEPOIS de comprovar versão compatível do Herdr (>= 0.9.3), chamador, workspace,
	// pane, ocupante e contrato é que exercitamos `herdr pane read`, devolvendo apenas metadados.
	if o.LerPaneTexto && herdrOK && identidadeOK {
		outRead, errRead := o.Ferramentas.Rodar(ctx, "herdr", "pane", "read", paneAlvo)
		if errRead != nil {
			add(Item{
				Categoria:         "identidade",
				Nome:              "herdr_pane_read",
				Estado:            "aviso",
				Codigo:            "herdr_pane_read_falhou",
				Causa:             "não foi possível ler texto do pane via `herdr pane read`",
				Impacto:           "leitura auxiliar do pane indisponível",
				Correcao:          "confira se o pane existe no Herdr",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
			})
		} else {
			add(Item{
				Categoria:         "identidade",
				Nome:              "herdr_pane_read",
				Estado:            "ok",
				Codigo:            "herdr_pane_read_ok",
				Causa:             "leitura textual do pane processada sem exigir JSON e sem expor texto livre",
				OperacoesAfetadas: []string{OpEnvioWorker},
				Origem:            "herdr_leitura",
				Observado:         SanitizarPaneRead(outRead),
			})
		}
	}
}

type rawPaneHerdr struct {
	PaneID      string  `json:"pane_id"`
	WorkspaceID string  `json:"workspace_id"`
	Agent       *string `json:"agent"`
	Name        *string `json:"name"`
	AgentStatus *string `json:"agent_status"`
}

type rawAgentHerdr struct {
	PaneID      string  `json:"pane_id"`
	WorkspaceID string  `json:"workspace_id"`
	AgentStatus *string `json:"agent_status"`
}

type snapshotBrutoHerdr struct {
	panes          map[string]rawPaneHerdr
	agentesPorPane map[string][]rawAgentHerdr
}

func inspecionarSnapshotBrutoHerdr(b []byte) snapshotBrutoHerdr {
	out := snapshotBrutoHerdr{
		panes:          map[string]rawPaneHerdr{},
		agentesPorPane: map[string][]rawAgentHerdr{},
	}
	var env struct {
		Result *struct {
			Snapshot *struct {
				Panes  []rawPaneHerdr  `json:"panes"`
				Agents []rawAgentHerdr `json:"agents"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal(b, &env); err != nil || env.Result == nil || env.Result.Snapshot == nil {
		return out
	}
	for _, p := range env.Result.Snapshot.Panes {
		if p.PaneID != "" {
			out.panes[p.PaneID] = p
		}
	}
	for _, a := range env.Result.Snapshot.Agents {
		if a.PaneID != "" {
			out.agentesPorPane[a.PaneID] = append(out.agentesPorPane[a.PaneID], a)
		}
	}
	return out
}

// statusAgenteVivo aceita apenas estados vivos verificáveis do agente no Herdr,
// rejeitando vazio, unknown, offline, stopped, exited, dead, error ou similares (B1/B2).
func statusAgenteVivo(st string) bool {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "idle", "done", "working", "running", "waiting":
		return true
	default:
		return false
	}
}
