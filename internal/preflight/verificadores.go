package preflight

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
)

func verificarFerramentas(ctx context.Context, o Opcoes, add func(Item), addLacuna func(string, string, string, string)) {
	checar := func(nome, minima string, ops []string, correcao string) {
		res, err := o.Ferramentas.Resolver(nome)
		if err != nil {
			add(Item{
				Categoria:         "ferramentas",
				Nome:              nome,
				Estado:            "erro",
				Codigo:            "ferramenta_ausente_" + nome,
				Causa:             fmt.Sprintf("%s não encontrado pelos caminhos absolutos configurados", nome),
				Impacto:           "impede operações que dependem de " + nome,
				Correcao:          correcao,
				OperacoesAfetadas: ops,
				Origem:            "resolucao_local",
			})
			return
		}
		obs := map[string]any{"caminho": res.Caminho, "origem": res.Origem}
		if minima != "" {
			out, verr := o.Ferramentas.Rodar(ctx, nome, "--version")
			ver := extrairSemver(string(out))
			if verr != nil || ver == "" {
				add(Item{
					Categoria:         "ferramentas",
					Nome:              nome,
					Estado:            "nao_verificado",
					Codigo:            "versao_ferramenta_indeterminada_" + nome,
					Causa:             fmt.Sprintf("não foi possível confirmar a versão de %s", nome),
					Impacto:           fmt.Sprintf("compatibilidade mínima (%s) de %s não comprovada", minima, nome),
					Correcao:          fmt.Sprintf("confira `%s --version` e garanta versão >= %s", res.Caminho, minima),
					OperacoesAfetadas: ops,
					Origem:            "subprocesso_leitura",
					Observado:         obs,
				})
				addLacuna("ferramentas", nome+".versao", "versao_indeterminada", "não foi possível ler a versão de "+nome)
				return
			}
			obs["versao"] = ver
			obs["minima"] = minima
			if compararSemver(ver, minima) < 0 {
				add(Item{
					Categoria:         "ferramentas",
					Nome:              nome,
					Estado:            "erro",
					Codigo:            "versao_ferramenta_incompativel_" + nome,
					Causa:             fmt.Sprintf("%s %s está abaixo da versão mínima suportada (%s)", nome, ver, minima),
					Impacto:           fmt.Sprintf("impede operações que exigem %s >= %s", nome, minima),
					Correcao:          fmt.Sprintf("atualize %s para >= %s", nome, minima),
					OperacoesAfetadas: ops,
					Origem:            "subprocesso_leitura",
					Observado:         obs,
				})
				return
			}
		}
		add(Item{
			Categoria:         "ferramentas",
			Nome:              nome,
			Estado:            "ok",
			Codigo:            "ferramenta_ok",
			Causa:             fmt.Sprintf("%s disponível (%s)", nome, res.Origem),
			OperacoesAfetadas: ops,
			Origem:            "resolucao_local",
			Observado:         obs,
		})
	}

	checar("herdr", MinHerdrVersion, []string{OpEnvioWorker}, "instale Herdr >= "+MinHerdrVersion+" ou defina ORQ_HERDR_BIN")
	checar("git", "", []string{OpPreCriacaoWorker}, "instale git ou defina ORQ_GIT_BIN")
	checar("glab", "", []string{OpForjaGitLab}, "instale glab ou defina ORQ_GLAB_BIN")
	checar("gh", "", []string{OpForjaGitHub}, "instale gh ou defina ORQ_GH_BIN")
	checar("taiga", "", []string{OpTaiga}, "instale taiga-cli ou defina ORQ_TAIGA_BIN")
}

func sanitizarURLServidor(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "unix:") {
		return raw, true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Opaque != "" {
		return "(URL inválida)", false
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), true
}

func verificarConfigEAmbiente(ctx context.Context, o Opcoes, add func(Item), addLacuna func(string, string, string, string)) {
	// Raízes e URL do servidor.
	srvRaw := strings.TrimSpace(o.Env(api.VarServidor))
	if srvRaw == "" {
		add(Item{
			Categoria:         "configuracao",
			Nome:              api.VarServidor,
			Estado:            "erro",
			Codigo:            "servidor_nao_configurado",
			Causa:             api.VarServidor + " não está definida",
			Impacto:           "impede consultar a Central, contexto compacto e reservas",
			Correcao:          "defina " + api.VarServidor + " no ambiente ou no orq.env do plugin",
			OperacoesAfetadas: []string{OpConsultaCentral, OpContextoCompacto, OpReserva},
			Origem:            "ambiente",
		})
	} else {
		segura, ok := sanitizarURLServidor(srvRaw)
		if !ok {
			add(Item{
				Categoria:         "configuracao",
				Nome:              api.VarServidor,
				Estado:            "erro",
				Codigo:            "servidor_url_invalida",
				Causa:             api.VarServidor + " não é um endereço válido",
				Impacto:           "impede conectar ao orq servidor",
				Correcao:          "use http://127.0.0.1:<porta>, https://<host> ou unix:<caminho>",
				OperacoesAfetadas: []string{OpConsultaCentral, OpContextoCompacto, OpReserva},
				Origem:            "ambiente",
			})
		} else {
			add(Item{
				Categoria:         "configuracao",
				Nome:              api.VarServidor,
				Estado:            "ok",
				Codigo:            "servidor_url_ok",
				Causa:             api.VarServidor + " configurada",
				OperacoesAfetadas: []string{OpConsultaCentral},
				Origem:            "ambiente",
				Observado:         map[string]any{"url": segura},
			})
		}
	}

	dirEstado, errDir := central.DirPadrao(o.Env)
	if errDir != nil {
		add(Item{
			Categoria:         "configuracao",
			Nome:              "ORQ_STATE_DIR",
			Estado:            "erro",
			Codigo:            "estado_dir_indisponivel",
			Causa:             "diretório de estado indisponível",
			Impacto:           "impede verificar daemon e credenciais locais",
			Correcao:          "defina ORQ_STATE_DIR com um caminho acessível",
			OperacoesAfetadas: []string{OpCacheAutomatico},
			Origem:            "ambiente",
		})
		return
	}
	if _, err := limpeza.RaizesDe(o.Env); err != nil {
		add(Item{
			Categoria:         "configuracao",
			Nome:              "raizes_trabalho",
			Estado:            "aviso",
			Codigo:            "raizes_invalidas",
			Causa:             "ORQ_TRABALHO_DIR ou ORQ_TMP_DIR inválidas",
			Impacto:           "pode afetar limpeza automática e recursos da US",
			Correcao:          "confira ORQ_TRABALHO_DIR e ORQ_TMP_DIR no ambiente e no orq.env",
			OperacoesAfetadas: []string{OpCacheAutomatico},
			Origem:            "ambiente",
		})
	}

	// Versões locais: CLI, plugin e daemon vivo (C7).
	verificarBinariosEDaemon(ctx, o, dirEstado, add, addLacuna)
}

func verificarBinariosEDaemon(ctx context.Context, o Opcoes, dirEstado string, add func(Item), addLacuna func(string, string, string, string)) {
	add(Item{
		Categoria:         "versoes",
		Nome:              "cli",
		Estado:            "ok",
		Codigo:            "versao_cli_ok",
		Causa:             fmt.Sprintf("CLI orq %s · API v%d (piso v%d)", o.VersaoCLI.Versao, o.VersaoCLI.API, o.VersaoCLI.APIMin),
		OperacoesAfetadas: []string{OpConsultaCentral},
		Origem:            "binario_local",
		Observado: map[string]any{
			"versao":  o.VersaoCLI.Versao,
			"commit":  o.VersaoCLI.Commit,
			"api":     o.VersaoCLI.API,
			"api_min": o.VersaoCLI.APIMin,
		},
	})

	// Conferir daemon ativo e validar identidade do PID vivo (evita PID reutilizado).
	ativo, pid, errAtivo := enriquecer.DaemonAtivo(dirEstado)
	if errAtivo != nil || !ativo {
		add(Item{
			Categoria:         "versoes",
			Nome:              "daemon",
			Estado:            "nao_verificado",
			Codigo:            "daemon_inativo",
			Causa:             "nenhum daemon orq ativo para o diretório de estado atual",
			Impacto:           "atualização automática de cache e avisos do daemon ficam indisponíveis; leitura direta na Central segue possível",
			Correcao:          "inicie o daemon com `orq daemon --detach` ou pelo plugin do Herdr",
			OperacoesAfetadas: []string{OpCacheAutomatico},
			Origem:            "trava_daemon",
		})
		addLacuna("versoes", "daemon", "daemon_inativo", "daemon não está em execução neste diretório de estado")
	} else {
		confirmar := o.ConfirmarDaemon
		if confirmar == nil {
			confirmar = upgrade.ConfirmarDaemon
		}
		if err := confirmar(dirEstado, pid); err != nil {
			add(Item{
				Categoria:         "versoes",
				Nome:              "daemon",
				Estado:            "erro",
				Codigo:            "daemon_pid_invalido",
				Causa:             fmt.Sprintf("PID %s da trava não confirmado como daemon orq deste estado (possível PID reutilizado)", pid),
				Impacto:           "não há garantia de que o daemon ativo pertença a este diretório de estado",
				Correcao:          "confira o processo e reinicie o daemon com `orq upgrade` ou `orq daemon --detach`",
				OperacoesAfetadas: []string{OpCacheAutomatico},
				Origem:            "proc",
				Observado:         map[string]any{"pid": pid},
			})
		} else {
			raiz := o.ProcRaiz
			if raiz == "" {
				raiz = "/proc"
			}
			exe, errExe := os.Readlink(filepath.Join(raiz, pid, "exe"))
			consultar := o.ConsultarBin
			if consultar == nil {
				consultar = upgrade.Consultar
			}
			if errExe != nil || exe == "" {
				add(Item{
					Categoria:         "versoes",
					Nome:              "daemon",
					Estado:            "nao_verificado",
					Codigo:            "daemon_binario_ilegivel",
					Causa:             fmt.Sprintf("daemon confirmado (pid %s), mas não foi possível inspecionar o binário vivo", pid),
					Impacto:           "versão/API do daemon em execução não comprovada",
					Correcao:          "verifique permissões de /proc ou rode `orq upgrade`",
					OperacoesAfetadas: []string{OpCacheAutomatico},
					Origem:            "proc",
					Observado:         map[string]any{"pid": pid},
				})
				addLacuna("versoes", "daemon.versao", "daemon_binario_ilegivel", "executável do daemon não pôde ser lido")
			} else {
				exeLimpo := strings.TrimSuffix(exe, " (deleted)")
				infoD, errInfo := consultar(ctx, exeLimpo)
				if errInfo != nil {
					add(Item{
						Categoria:         "versoes",
						Nome:              "daemon",
						Estado:            "nao_verificado",
						Codigo:            "daemon_versao_erro",
						Causa:             fmt.Sprintf("não foi possível consultar a versão do daemon (pid %s)", pid),
						Impacto:           "compatibilidade de API do daemon não comprovada",
						Correcao:          "reinicie o daemon com `orq upgrade`",
						OperacoesAfetadas: []string{OpCacheAutomatico},
						Origem:            "binario_daemon",
						Observado:         map[string]any{"pid": pid, "binario": exeLimpo},
					})
				} else {
					obs := map[string]any{"pid": pid, "versao": infoD.Versao, "commit": infoD.Commit, "api": infoD.API}
					// Commit diferente por si só é aviso informativo; protocolo fora da janela é erro.
					if infoD.API > 0 && (infoD.API < o.VersaoCLI.APIMin || infoD.API > o.VersaoCLI.API) {
						add(Item{
							Categoria:         "versoes",
							Nome:              "daemon",
							Estado:            "erro",
							Codigo:            "daemon_api_incompativel",
							Causa:             fmt.Sprintf("daemon (pid %s) fala API v%d, incompatível com a janela da CLI (v%d–v%d)", pid, infoD.API, o.VersaoCLI.APIMin, o.VersaoCLI.API),
							Impacto:           "atualização automática de cache e avisos podem falhar por protocolo incompatível",
							Correcao:          "atualize e reinicie o daemon com `orq upgrade`",
							OperacoesAfetadas: []string{OpCacheAutomatico},
							Origem:            "binario_daemon",
							Observado:         obs,
						})
					} else if o.VersaoCLI.Commit != "" && infoD.Commit != "" && !upgrade.MesmoCommit(o.VersaoCLI.Commit, infoD.Commit) {
						add(Item{
							Categoria:         "versoes",
							Nome:              "daemon",
							Estado:            "aviso",
							Codigo:            "daemon_commit_diferente",
							Causa:             fmt.Sprintf("daemon (pid %s, API v%d) está em commit diferente da CLI (protocolo compatível)", pid, infoD.API),
							Impacto:           "protocolo compatível; apenas divergência de build entre CLI e daemon",
							Correcao:          "alinhe os binários com `orq upgrade` quando conveniente",
							OperacoesAfetadas: []string{OpCacheAutomatico},
							Origem:            "binario_daemon",
							Observado:         obs,
						})
					} else {
						add(Item{
							Categoria:         "versoes",
							Nome:              "daemon",
							Estado:            "ok",
							Codigo:            "daemon_ok",
							Causa:             fmt.Sprintf("daemon ativo (pid %s, orq %s · API v%d)", pid, infoD.Versao, infoD.API),
							OperacoesAfetadas: []string{OpCacheAutomatico},
							Origem:            "binario_daemon",
							Observado:         obs,
						})
					}
				}
			}
		}
	}

	// Conferir plugin do Herdr quando conhecido no ambiente.
	amb := upgrade.Ambiente{Env: o.Env, Dir: dirEstado, ProcRaiz: o.ProcRaiz}
	for _, b := range amb.Conhecidos(ctx) {
		ehPlugin := false
		for _, rot := range b.Rotulos {
			if rot == upgrade.RotuloPlugin {
				ehPlugin = true
				break
			}
		}
		if !ehPlugin {
			continue
		}
		if b.Erro != "" {
			add(Item{
				Categoria:         "versoes",
				Nome:              "plugin",
				Estado:            "aviso",
				Codigo:            "plugin_versao_erro",
				Causa:             "não foi possível ler a versão do binário do plugin Herdr",
				Impacto:           "comandos disparados pelo plugin podem divergir da CLI",
				Correcao:          "reinstale o plugin com `orq upgrade`",
				OperacoesAfetadas: []string{OpCacheAutomatico},
				Origem:            "binario_plugin",
			})
			continue
		}
		obs := map[string]any{"versao": b.Versao, "commit": b.Commit, "api": b.API}
		if b.API > 0 && (b.API < o.VersaoCLI.APIMin || b.API > o.VersaoCLI.API) {
			add(Item{
				Categoria:         "versoes",
				Nome:              "plugin",
				Estado:            "erro",
				Codigo:            "plugin_api_incompativel",
				Causa:             fmt.Sprintf("plugin Herdr fala API v%d, fora da janela v%d–v%d", b.API, o.VersaoCLI.APIMin, o.VersaoCLI.API),
				Impacto:           "o plugin do Herdr pode ser recusado pelo servidor",
				Correcao:          "atualize o plugin com `orq upgrade`",
				OperacoesAfetadas: []string{OpCacheAutomatico},
				Origem:            "binario_plugin",
				Observado:         obs,
			})
		} else if o.VersaoCLI.Commit != "" && b.Commit != "" && !upgrade.MesmoCommit(o.VersaoCLI.Commit, b.Commit) {
			add(Item{
				Categoria:         "versoes",
				Nome:              "plugin",
				Estado:            "aviso",
				Codigo:            "plugin_commit_diferente",
				Causa:             fmt.Sprintf("plugin Herdr (API v%d) está em commit diferente da CLI (protocolo compatível)", b.API),
				Impacto:           "protocolo compatível; apenas divergência de build entre CLI e plugin",
				Correcao:          "alinhe com `orq upgrade` quando conveniente",
				OperacoesAfetadas: []string{OpCacheAutomatico},
				Origem:            "binario_plugin",
				Observado:         obs,
			})
		} else {
			add(Item{
				Categoria:         "versoes",
				Nome:              "plugin",
				Estado:            "ok",
				Codigo:            "plugin_ok",
				Causa:             fmt.Sprintf("plugin Herdr alinhado (orq %s · API v%d)", b.Versao, b.API),
				OperacoesAfetadas: []string{OpCacheAutomatico},
				Origem:            "binario_plugin",
				Observado:         obs,
			})
		}
	}
}

func verificarCentralSomenteLeitura(ctx context.Context, o Opcoes, add func(Item), addLacuna func(string, string, string, string)) (*api.Cliente, *api.InfoServidor) {
	endereco := strings.TrimSpace(o.Env(api.VarServidor))
	if endereco == "" {
		return nil, nil
	}
	cli, err := credencial.ClienteSomenteLeitura(o.Env, endereco, api.Opcoes{
		Componente:     central.ComponenteCLI,
		Transporte:     o.TransporteHTTP,
		Prazo:          5 * time.Second,
		SomenteLeitura: true,
	})
	if err != nil {
		e := output.AsError(err)
		add(Item{
			Categoria:         "central",
			Nome:              "cliente_leitura",
			Estado:            "erro",
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "impede consultar a Central em modo somente leitura",
			Correcao:          e.Recovery,
			OperacoesAfetadas: []string{OpConsultaCentral, OpContextoCompacto, OpReserva},
			Origem:            "credencial_local",
		})
		return nil, nil
	}

	info, err := cli.InfoPreflight(ctx)
	if err != nil {
		e := output.AsError(err)
		estado := "erro"
		if e.Code == "servidor_sem_leitura_pura" {
			estado = "nao_verificado"
			addLacuna("central", "servidor.versao", e.Code, e.Cause)
		}
		ops := []string{OpConsultaCentral, OpContextoCompacto, OpReserva}
		if e.Code == "servidor_sem_leitura_pura" {
			// Em servidor antigo sem rota de leitura pura, não afirmamos compatibilidade nem bloqueamos
			// operações independentes (git/forjas); apenas consulta_central/contexto_compacto/reserva ficam nao_verificada.
			ops = []string{OpConsultaCentral, OpContextoCompacto, OpReserva}
		}
		add(Item{
			Categoria:         "central",
			Nome:              "servidor",
			Estado:            estado,
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "não foi possível confirmar versão e estado do orq servidor sem risco de escrita",
			Correcao:          e.Recovery,
			OperacoesAfetadas: ops,
			Origem:            "preflight_http",
		})
		return nil, nil
	}

	obs := map[string]any{
		"versao":  info.Versao,
		"commit":  info.Commit,
		"api":     info.API,
		"api_min": info.APIMin,
		"schema":  info.Schema,
	}
	if !info.AceitaAPI(o.VersaoCLI.API) {
		cod := "servidor_desatualizado"
		corr := "atualize e reinicie o orq servidor"
		if info.APIMin > 0 && o.VersaoCLI.API < info.APIMin {
			cod = "cliente_desatualizado"
			corr = "atualize este orq com `orq upgrade`"
		}
		add(Item{
			Categoria:         "versoes",
			Nome:              "compatibilidade_api",
			Estado:            "erro",
			Codigo:            cod,
			Causa:             fmt.Sprintf("CLI API v%d incompatível com servidor API v%d (piso v%d)", o.VersaoCLI.API, info.API, info.APIMin),
			Impacto:           "bloqueia RPCs na Central até alinhar versões",
			Correcao:          corr,
			OperacoesAfetadas: []string{OpConsultaCentral, OpContextoCompacto, OpReserva},
			Origem:            "preflight_http",
			Observado:         obs,
		})
		return nil, &info
	}

	if info.API < 16 {
		add(Item{
			Categoria:         "versoes",
			Nome:              "contexto_compacto_api",
			Estado:            "erro",
			Codigo:            "operacao_incompativel_versao",
			Causa:             fmt.Sprintf("ConsultarContexto exige servidor API v16+; servidor atual fala API v%d", info.API),
			Impacto:           "consulta compacta indisponível; operações antigas na janela seguem compatíveis",
			Correcao:          "atualize o orq servidor para API v16 ou use contingência compatível",
			OperacoesAfetadas: []string{OpContextoCompacto},
			Origem:            "preflight_http",
			Observado:         obs,
		})
	} else {
		add(Item{
			Categoria:         "versoes",
			Nome:              "servidor",
			Estado:            "ok",
			Codigo:            "servidor_compativel",
			Causa:             fmt.Sprintf("servidor orq %s · API v%d (aceita v%d–v%d) compatível com CLI v%d", info.Versao, info.API, info.APIMin, info.API, o.VersaoCLI.API),
			OperacoesAfetadas: []string{OpConsultaCentral, OpContextoCompacto},
			Origem:            "preflight_http",
			Observado:         obs,
		})
	}
	return cli, &info
}

func verificarReserva(ctx context.Context, o Opcoes, cli *api.Cliente, info *api.InfoServidor, add func(Item), addLacuna func(string, string, string, string)) {
	// Validação local do TTL (C6/#436: recusa 2h > 1h localmente sem chamar API!).
	ttlEfetivo := central.TTLPadraoReserva
	if o.TTLInformado {
		if o.TTL == 0 {
			// Zero segue semântica de reserva criar (usa padrão 5m).
			ttlEfetivo = central.TTLPadraoReserva
		} else if o.TTL < central.TTLMinimoReserva || o.TTL > central.TTLMaximoReserva {
			add(Item{
				Categoria:         "reserva",
				Nome:              "ttl_reserva",
				Estado:            "erro",
				Codigo:            "reserva_ttl_fora_do_limite",
				Causa:             fmt.Sprintf("ttl %s fora do intervalo permitido (%s a %s)", o.TTL, central.TTLMinimoReserva, central.TTLMaximoReserva),
				Impacto:           "impede criar ou renovar reserva de capacidade com este TTL; não afeta leitura nem reserva vigente válida",
				Correcao:          fmt.Sprintf("informe --ttl entre %s e %s (padrão %s)", central.TTLMinimoReserva, central.TTLMaximoReserva, central.TTLPadraoReserva),
				OperacoesAfetadas: []string{OpReserva},
				Origem:            "validacao_local",
				Observado: map[string]any{
					"ttl":    o.TTL.String(),
					"minimo": central.TTLMinimoReserva.String(),
					"maximo": central.TTLMaximoReserva.String(),
				},
			})
			return
		} else {
			ttlEfetivo = o.TTL
		}
	}

	classe := strings.TrimSpace(o.Classe)
	if classe == "" {
		classe = central.ClasseExecutor
	}
	classeValida := false
	for _, c := range central.ClassesReserva {
		if c == classe {
			classeValida = true
			break
		}
	}
	if !classeValida {
		add(Item{
			Categoria:         "reserva",
			Nome:              "classe_reserva",
			Estado:            "erro",
			Codigo:            "reserva_classe_invalida",
			Causa:             fmt.Sprintf("classe %q inválida", classe),
			Impacto:           "impede reservar capacidade",
			Correcao:          "use --classe executor, revisor ou build_pesado",
			OperacoesAfetadas: []string{OpReserva},
			Origem:            "validacao_local",
		})
		return
	}

	add(Item{
		Categoria:         "reserva",
		Nome:              "limites_reserva",
		Estado:            "ok",
		Codigo:            "reserva_limites_ok",
		Causa:             fmt.Sprintf("TTL %s e classe %s dentro dos limites (%s a %s)", ttlEfetivo, classe, central.TTLMinimoReserva, central.TTLMaximoReserva),
		OperacoesAfetadas: []string{OpReserva},
		Origem:            "validacao_local",
		Observado: map[string]any{
			"ttl":    ttlEfetivo.String(),
			"classe": classe,
			"minimo": central.TTLMinimoReserva.String(),
			"maximo": central.TTLMaximoReserva.String(),
		},
	})

	// Fotografia de capacidade da máquina quando servidor acessível e onda informada.
	if cli == nil || info == nil || o.OndaID <= 0 {
		addLacuna("reserva", "capacidade_maquina", "capacidade_nao_consultada", "fotografia de vagas não consultada (requer servidor compatível e --onda); capacidade real é sempre revalidada ao reservar")
		return
	}
	onda, err := cli.VerOnda(ctx, o.OndaID)
	if err != nil {
		e := output.AsError(err)
		add(Item{
			Categoria:         "reserva",
			Nome:              "onda_reserva",
			Estado:            "erro",
			Codigo:            e.Code,
			Causa:             e.Cause,
			Impacto:           "impede verificar máquina e capacidade da onda",
			Correcao:          e.Recovery,
			OperacoesAfetadas: []string{OpReserva},
			Origem:            "preflight_http",
		})
		return
	}
	if onda.Maquina == nil {
		addLacuna("reserva", "capacidade_maquina", "onda_sem_maquina", "onda sem máquina executora registrada")
		return
	}
	capM, err := cli.CapacidadeMaquina(ctx, onda.Maquina.ID)
	if err != nil {
		addLacuna("reserva", "capacidade_maquina", output.AsError(err).Code, "não foi possível ler fotografia de capacidade da máquina")
		return
	}
	livres := capM.Livres.Executor
	if classe == central.ClasseRevisor {
		livres = capM.Livres.Revisor
	} else if classe == central.ClasseBuildPesado {
		livres = capM.Livres.BuildPesado
	}
	obs := map[string]any{
		"maquina_id": capM.MaquinaID,
		"classe":     classe,
		"livres":     livres,
		"fotografia": true,
	}
	if livres <= 0 {
		add(Item{
			Categoria:         "reserva",
			Nome:              "capacidade_maquina",
			Estado:            "erro",
			Codigo:            central.CodigoCapacidadeEsgotada,
			Causa:             fmt.Sprintf("fotografia atual indica 0 vagas livres para classe %s na máquina %d", classe, capM.MaquinaID),
			Impacto:           "nova reserva nesta classe tende a ser recusada até liberação ou reconciliação",
			Correcao:          "aguarde conclusão de um worker ou reconcilie reservas expiradas",
			OperacoesAfetadas: []string{OpReserva},
			Origem:            "preflight_http",
			Observado:         obs,
		})
		return
	}
	add(Item{
		Categoria:         "reserva",
		Nome:              "capacidade_maquina",
		Estado:            "ok",
		Codigo:            "capacidade_fotografia_ok",
		Causa:             fmt.Sprintf("fotografia indica %d vaga(s) livre(s) em %s (sujeita a conflito de US/worktree/titular na reserva real)", livres, classe),
		OperacoesAfetadas: []string{OpReserva},
		Origem:            "preflight_http",
		Observado:         obs,
	})
}
