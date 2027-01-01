package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/upgrade"
	"github.com/spf13/cobra"
)

// enriquecedor monta o enriquecedor com o servidor e o ambiente da execução.
func (a *App) enriquecedor(ctx context.Context) (*enriquecer.Enriquecedor, error) {
	st, err := a.store(ctx)
	if err != nil {
		return nil, err
	}
	f := enriquecer.Ferramentas{Env: a.Env}
	return &enriquecer.Enriquecedor{
		St: st,
		F:  f,
		ConsultarDesktop: func(c context.Context, canal string) (central.SessaoHerdr, error) {
			hc := &runtime.HerdrCore{Ferramentas: f, Sessao: canal}
			return hc.Snapshot(c)
		},
	}, nil
}

func (a *App) atualizarCmd() *cobra.Command {
	var fontes []string
	var forcar bool
	var usRef string
	cmd := &cobra.Command{
		Use:   "atualizar [--fonte herdr|mr|taiga] [--forcar] [--us <ref>]",
		Short: "Consulta Herdr, MRs e Taiga uma vez, grava o cache e confere os tokens de sidebar",
		Long: `Consulta as fontes uma vez (todas, sem --fonte) e grava o cache que o snapshot mostra.
Cada chave respeita o TTL da fonte (Herdr 5 s, MR 60 s, Taiga 5 min; MRs não terminais de ondas
encerradas há até 24 h usam TTL de 15 min); --forcar ignora o TTL e a suspensão por erro de
autenticação. Com o Herdr entre as fontes, confere também os tokens de sidebar (orq no pane do
coordenador, orq_mrs no workspace). Valor de outro produtor nesses nomes não é adotado,
sobrescrito nem limpo; aparece em avisos.

Com --us <ref>, consulta apenas a US informada (mr e taiga por padrão; não aceita --fonte herdr),
mesmo que a onda dela já esteja encerrada. O filtro delimita as consultas à forja; uma URL de MR
compartilhada entre US próprias tem o estado propagado a todos os vínculos próprios dessa URL.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if err := enriquecer.ValidarFontes(fontes); err != nil {
				return usoDe(err)
			}
			if cmd.Flags().Changed("us") {
				for _, f := range fontes {
					if f == central.FonteHerdr {
						return usoErr("--us não se aplica à fonte herdr")
					}
				}
				ref, err := refs.ParseUS(strings.TrimSpace(usRef))
				if err != nil {
					return usoDe(err)
				}
				e, err := a.enriquecedor(ctx)
				if err != nil {
					return err
				}
				coord, err := a.coordOpcional(ctx, e.St)
				if err != nil {
					return err
				}
				_, u, err := e.St.LocalizarUS(ctx, coord, ref)
				if err != nil {
					return err
				}
				r, err := e.AtualizarUS(ctx, u, enriquecer.Opcoes{Fontes: fontes, Forcar: forcar})
				if err != nil {
					return err
				}
				return a.emit(r, func(w io.Writer) error { return textoAtualizar(w, r) })
			}
			e, err := a.enriquecedor(ctx)
			if err != nil {
				return err
			}
			r, err := e.Atualizar(ctx, enriquecer.Opcoes{Fontes: fontes, Forcar: forcar})
			if err != nil {
				return err
			}
			if h, ok := r.Fontes[central.FonteHerdr]; ok && len(h.Erros) == 0 {
				t, err := e.PublicarTokens(ctx)
				if err != nil {
					return err
				}
				r.Tokens = &t
			}
			return a.emit(r, func(w io.Writer) error { return textoAtualizar(w, r) })
		},
	}
	cmd.Flags().StringSliceVar(&fontes, "fonte", nil, "fonte a consultar: herdr, mr ou taiga (repetível; padrão: todas, ou mr,taiga com --us)")
	cmd.Flags().BoolVar(&forcar, "forcar", false, "ignora o TTL e a suspensão por erro de autenticação")
	cmd.Flags().StringVar(&usRef, "us", "", "atualiza apenas esta US (ex. orq/61 ou TG-61), mesmo com a onda encerrada")
	return cmd
}

func textoAtualizar(w io.Writer, r enriquecer.Resultado) error {
	for _, f := range central.Fontes {
		rf, ok := r.Fontes[f]
		if !ok {
			continue
		}
		if _, err := fmt.Fprintf(w, "%-6s consultadas %d  em dia %d  suspensas %d  erros %d\n", f, rf.Consultadas, rf.EmDia, rf.Suspensas, len(rf.Erros)); err != nil {
			return err
		}
		for _, e := range rf.Erros {
			chave := e.Chave
			if chave == "" {
				chave = f
			}
			if _, err := fmt.Fprintf(w, "       %s: %s: %s\n", q(chave), q(e.Erro.Codigo), q(e.Erro.Mensagem)); err != nil {
				return err
			}
		}
	}
	if t := r.Tokens; t != nil {
		if t.Pulado != nil {
			_, err := fmt.Fprintf(w, "tokens não conferidos: %s\n", q(*t.Pulado))
			return err
		}
		for _, tk := range t.Publicados {
			if _, err := fmt.Fprintf(w, "token %s=%s publicado em %s %s\n", tk.Nome, q(tk.Valor), tk.Alvo, q(tk.AlvoID)); err != nil {
				return err
			}
		}
		for _, tk := range t.Limpos {
			if _, err := fmt.Fprintf(w, "token %s limpo em %s %s\n", tk.Nome, tk.Alvo, q(tk.AlvoID)); err != nil {
				return err
			}
		}
		if len(t.Erros) > 0 {
			if _, err := fmt.Fprintf(w, "erros nos tokens: %s\n", q(strings.Join(t.Erros, "; "))); err != nil {
				return err
			}
		}
		for _, a := range t.Avisos {
			if _, err := fmt.Fprintf(w, "aviso: %s\n", q(a)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) daemonCmd() *cobra.Command {
	var tick, remoto time.Duration
	var detach bool
	var esperaServidor time.Duration
	var prontoFD int
	var urlWeb string
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Mantém o cache e os tokens de sidebar vivos, em primeiro plano (um por máquina)",
		Long: `Roda em primeiro plano até SIGTERM ou SIGINT. A cada tick consulta o Herdr e confere os
tokens de sidebar; MR e Taiga são olhados a cada --intervalo-remoto, respeitando o TTL de cada
um. Tudo é consultado com as credenciais desta máquina e enviado ao orq servidor de
ORQ_SERVIDOR_URL (também no orq.env do plugin), inclusive o conteúdo das specs lidas pela forja; o
daemon não abre o banco. Assina pane.agent_status_changed no socket do Herdr ($HERDR_SOCKET_PATH ou
~/.config/herdr/herdr.sock) e republica na hora. Ao sair, relê o Herdr e limpa os tokens que publicou e ainda têm o valor dele.
Só roda um por diretório de estado: o segundo sai com daemon_ativo. O log vai para o stderr.

Registra esta máquina na Central (com o hostname; orq maquina renomear troca o nome) e manda um
heartbeat no intervalo que o servidor pede (ORQ_HEARTBEAT, 15s): sem ele por ORQ_OFFLINE_APOS (1m) a
máquina aparece offline e o que veio dela, vencido.

Mantém aberta, daqui para o servidor, a conexão por onde chegam as ações desta máquina: avisos ao
coordenador, limpeza depois do merge e nome do pane. O servidor nunca conecta na máquina; o que
ficou por fazer enquanto ela estava fora é entregue na volta. Os ciclos de tempo continuam como
rede de segurança.

Com --detach (o startup do plugin), sobe o daemon como outro processo, numa sessão própria e
com o log em daemon.log no diretório de estado, espera ele estar pronto — trava de daemon
tomada, servidor respondendo e compatível com este orq — e sai. Se o filho sai antes (servidor de
outra versão da API, por exemplo), o --detach falha com o erro dele, tirado do daemon.log. Se
já há um daemon, não sobe outro e sai com sucesso dizendo o pid dele.

Na partida, servidor que não responde é falha, a não ser com --espera-servidor (o startup do plugin
usa 10m): aí o daemon tenta de novo até o prazo, e o --detach que não o viu pronto em 20 s sai
dizendo esperando_servidor. Com ele no ar, servidor ou banco fora do alcance é passageiro: o daemon
registra no log e tenta no ciclo seguinte.

Ele se identifica com ORQ_TOKEN_MAQUINA (também no orq.env do plugin) ou, sem ela, com o login do
orq login desta máquina, que renova sozinho. Sem credencial que o servidor aceite, fica no ar com
os envios suspensos, avisa no log e no orq plugin doctor, e retoma sozinho depois de um orq login. Se o servidor passa a falar uma API mais nova que a deste
orq (cliente_desatualizado), o daemon registra o erro, solta a trava e sai com código 4; rode orq
upgrade.

A cada --tick o daemon também importa os arquivos de pendência da pasta de trabalho
($ORQ_TRABALHO_DIR/<projeto>/TG-<ref>/…/pendencias/<slug>.md) e avisa o coordenador da US quando uma
pendência abre e quando a pessoa responde (só com ele idle ou done). --web-url (ou ORQ_WEB_URL) é o
endereço da web do orq servidor que entra nos avisos e no registrada.json.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := central.DirPadrao(a.Env)
			if err != nil {
				return err
			}
			if detach {
				r, err := a.desacoplarDaemon(cmd.Context(), dir, tick, remoto, esperaServidor, urlWeb)
				if err != nil {
					return err
				}
				return a.emit(r, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "daemon %s, pid %s, log %s\n", r.Estado, r.PID, r.Log)
					return err
				})
			}
			var pronto *os.File
			if prontoFD > 0 {
				// Primeiro de tudo: o descritor do --detach não pode vazar para o herdr, o go e o
				// resto dos subprocessos que o daemon lança.
				syscall.CloseOnExec(prontoFD)
				pronto = os.NewFile(uintptr(prontoFD), "pronto")
			}
			soltar, err := enriquecer.TravarDaemon(dir)
			if err != nil {
				return err
			}
			defer soltar()
			ctx, parar := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer parar()
			logw := func(format string, args ...any) {
				fmt.Fprintf(a.Err, "%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
			}
			for _, v := range []string{"ORQ_WEB", "ORQ_WEB_PUBLICO"} {
				if a.Env(v) != "" {
					logw("%s ignorada: o daemon não serve mais a web; ela é do orq servidor", v)
				}
			}
			if err := a.esperarServidor(ctx, esperaServidor, logw); err != nil {
				return err
			}
			e, err := a.enriquecedor(ctx)
			if err != nil {
				return err
			}
			d := &enriquecer.Daemon{E: e, Socket: enriquecer.CaminhoSocket(a.Env), Tick: tick, IntervaloRemoto: remoto, Log: a.Err, Canal: a.st, Pulso: a.st, DirEstado: dir, Versao: versaoAtual().Versao}
			// S9: assinatura dinâmica de eventos herdr-core por canal_runtime distinto de todas as ondas/coordenadores ativos.
			if _, errHC := e.F.Caminho("hc"); errHC == nil {
				d.EventosDesktopCanal = func(ectx context.Context, canal string, aoEvento func()) error {
					hc := &runtime.HerdrCore{Ferramentas: e.F, Sessao: canal, DirEstado: dir}
					for {
						if ectx.Err() != nil {
							return ectx.Err()
						}
						ch, err := hc.AssinarEventos(ectx)
						if err != nil {
							select {
							case <-ectx.Done():
								return ectx.Err()
							case <-time.After(5 * time.Second):
								continue
							}
						}
						for ev := range ch {
							if ev.Kind == "snapshot" || ev.Kind == "terminal" || ev.Missed {
								aoEvento()
							}
						}
						select {
						case <-ectx.Done():
							return ectx.Err()
						case <-time.After(5 * time.Second):
						}
					}
				}
			}
			imp, err := a.importador(e.St)
			if err != nil {
				return err
			}
			imp.BaseURL, imp.Forja, imp.Log = urlWeb, e.F, func(format string, args ...any) { logw("pendências: "+format, args...) }
			avRoteado := pendencias.Roteado{Legado: pendencias.Herdr{F: e.F}, DirEstado: dir}
			d.Pendencias = &pendencias.Servico{St: e.St, Imp: imp, Av: avRoteado, DirEstado: dir, BackoffBase: time.Second, BackoffMax: 30 * time.Second, Log: func(format string, args ...any) { logw("pendências: "+format, args...) }}
			d.Specs = &enriquecer.ConferenciaSpecs{E: e, Log: func(format string, args ...any) { logw(format, args...) }}
			d.LeituraSpecs = &enriquecer.LeituraSpecs{E: e, Log: func(format string, args ...any) { logw(format, args...) }}
			d.Nomes = &enriquecer.Nomes{St: e.St, F: e.F, Log: func(format string, args ...any) { logw(format, args...) }}
			obsCI := &enriquecer.ObservadorCI{St: e.St, F: e.F, Log: func(format string, args ...any) { logw("ci: "+format, args...) }}
			obsCI.ConsultarRecibo = func(ctx context.Context, av central.AvisoCI) (string, bool, error) {
				if av.Vinculo == nil || av.Vinculo.Runtime != central.RuntimeHerdrCore || av.Vinculo.InstanciaReceptorID == "" {
					return "", false, nil
				}
				chave := fmt.Sprintf("ci:%d:%s", av.Sinal.ID, av.Assinante)
				sock := runtime.CaminhoSocketReceptor(dir, av.Vinculo.InstanciaReceptorID)
				recibos, err := runtime.ConsultarRecibosReceptor(ctx, sock, av.Vinculo.InstanciaReceptorID, av.Vinculo.ID, []string{chave})
				if err != nil {
					return "", false, err
				}
				if rec, ok := recibos[chave]; ok && rec.Estado == runtime.EntregaEntregue && strings.TrimSpace(rec.ReciboID) != "" && strings.TrimSpace(rec.InstanciaID) == strings.TrimSpace(av.Vinculo.InstanciaReceptorID) {
					return rec.ReciboID, true, nil
				}
				return "", false, nil
			}
			obsCI.Entregar = func(ctx context.Context, av central.AvisoCI) error {
				if av.Vinculo != nil && av.Vinculo.Runtime == central.RuntimeHerdrCore {
					hc := &runtime.HerdrCore{Ferramentas: e.F, Sessao: av.Vinculo.CanalRuntime, DirEstado: dir}
					res, err := hc.Entregar(ctx, runtime.PedidoEntrega{
						ChaveOperacao: fmt.Sprintf("ci:%d:%s", av.Sinal.ID, av.Assinante),
						TipoOperacao:  "aviso_ci",
						Vinculo:       av.Vinculo,
						Texto:         enriquecer.TextoAvisoCI(av),
					})
					switch res.Estado {
					case runtime.EntregaEntregue:
						return nil
					case runtime.EntregaFalhaPre, runtime.EntregaIndisponivel:
						if err != nil {
							return fmt.Errorf("%w: %v", enriquecer.ErrCIPreEnvio, err)
						}
						return fmt.Errorf("%w: %s", enriquecer.ErrCIPreEnvio, res.Motivo)
					default:
						// B6: EntregaIncerta ou erro após escrita no socket NUNCA vira pré-envio.
						if err != nil {
							return fmt.Errorf("%w: %v", enriquecer.ErrCIIncerto, err)
						}
						return fmt.Errorf("%w: %s", enriquecer.ErrCIIncerto, res.Motivo)
					}
				}
				err := avRoteado.Legado.Avisar(ctx, pendencias.Destino{Coordenador: av.Coordenador, Pane: av.PaneID}, enriquecer.TextoAvisoCI(av))
				if errors.Is(err, pendencias.ErrOcupado) || errors.Is(err, pendencias.ErrPreEnvio) || errors.Is(err, pendencias.ErrSemCoordenador) || errors.Is(err, pendencias.ErrSemAvisador) {
					return fmt.Errorf("%w: %v", enriquecer.ErrCIPreEnvio, err)
				}
				return err
			}
			d.ObservadorCI = obsCI
			// B5: acopla o produtor passivo de acompanhamento ao daemon real.
			prodAcomp := &acompanhamento.Produtor{St: e.St, Validador: acompanhamento.ValidadorScriptRelatorio{}}
			if rz, errRz := limpeza.RaizesDe(a.Env); errRz == nil {
				prodAcomp.TrabalhoDir = rz.Trabalho
			}
			if scHerdr := a.Env("ORQ_HERDR_WORKERS_SCRIPT"); scHerdr != "" {
				prodAcomp.Herdr = acompanhamento.AdaptadorHerdrScript{Script: scHerdr, HerdrBin: a.Env("ORQ_HERDR_BIN")}
			}
			if scVal := a.Env("ORQ_VALIDAR_RELATORIO_SCRIPT"); scVal != "" {
				prodAcomp.Validador = acompanhamento.ValidadorScriptRelatorio{Script: scVal}
			}
			if scVigia := a.Env("ORQ_VIGIA_AGY_SCRIPT"); scVigia != "" {
				prodAcomp.ClassifAgy = acompanhamento.AdaptadorVigiaAgyPassivo{Script: scVigia}
			}
			d.Acompanhamento = prodAcomp
			d.Wakeup = &acompanhamento.Despertador{St: e.St, Av: pendencias.Herdr{F: e.F}, DirEstado: dir, BackoffBase: time.Second, BackoffMax: 30 * time.Second, Log: func(format string, args ...any) { logw("wakeup: "+format, args...) }}
			d.Inatividade = &pendencias.ServicoInatividade{St: e.St, Av: avRoteado, DirEstado: dir, BackoffBase: time.Second, BackoffMax: 30 * time.Second, Log: func(format string, args ...any) { logw("inatividade: "+format, args...) }}
			if limpeza.LigadaPeloAmbiente(a.Env) {
				l, err := a.limpador(ctx)
				if err != nil {
					return err
				}
				d.Limpeza = &limpeza.Auto{L: l, Log: func(format string, args ...any) {
					fmt.Fprintf(a.Err, "%s limpeza: %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
				}}
			}
			// A máquina fica registrada e online antes de o daemon se dizer pronto; depois, o
			// heartbeat do laço a mantém.
			if _, err := a.st.PulsarMaquina(ctx); err != nil && !enriquecer.Passageiro(err) {
				return err
			}
			if pronto != nil {
				_, _ = pronto.Write([]byte{1})
				_ = pronto.Close()
			}
			return d.Rodar(ctx)
		},
	}
	cmd.Flags().DurationVar(&tick, "tick", 5*time.Second, "intervalo da consulta ao Herdr e da conferência dos tokens")
	cmd.Flags().DurationVar(&remoto, "intervalo-remoto", 15*time.Second, "intervalo com que MR e Taiga são olhados (cada um ainda respeita o TTL)")
	cmd.Flags().StringVar(&urlWeb, "web-url", a.Env("ORQ_WEB_URL"), "URL da web do orq servidor, que entra nos avisos e no registrada.json (padrão: só o caminho)")
	cmd.Flags().BoolVar(&detach, "detach", false, "sobe o daemon em segundo plano, com o log em daemon.log, e sai")
	cmd.Flags().DurationVar(&esperaServidor, "espera-servidor", 0, "na partida, quanto esperar por um orq servidor que ainda não responde (0 não espera)")
	cmd.Flags().IntVar(&prontoFD, "pronto-fd", 0, "uso interno do --detach: descritor em que avisar que o servidor respondeu")
	_ = cmd.Flags().MarkHidden("pronto-fd")
	cmd.AddCommand(&cobra.Command{
		Use:   "instalar-servico",
		Short: "Grava a unidade systemd --user do orq daemon (em primeiro plano, lendo ~/.config/orq/orq.env)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			caminho := upgrade.CaminhoUnidadeSystemd(a.Env)
			if caminho == "" {
				return usoErr("HOME ou XDG_CONFIG_HOME não definido para gravar a unidade systemd --user")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			envFile := ""
			if dirXDG := DirConfigXDG(a.Env); dirXDG != "" {
				envFile = filepath.Join(dirXDG, ArquivoAmbientePlugin)
			}
			conteudo := upgrade.RenderizarUnidadeSystemd(exe, envFile)
			if err := os.MkdirAll(filepath.Dir(caminho), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(caminho, []byte(conteudo), 0o644); err != nil {
				return err
			}
			res := map[string]string{
				"unidade":  caminho,
				"binario":  exe,
				"env_file": envFile,
				"proximo":  "systemctl --user daemon-reload && systemctl --user enable --now orq-daemon.service",
			}
			return a.emit(res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "unidade gravada em %s\nproximo passo: %s\n", caminho, res["proximo"])
				return err
			})
		},
	})
	return cmd
}

// ArquivoLogDaemon recebe o stdout e o stderr do daemon desacoplado, no diretório de estado.
const ArquivoLogDaemon = "daemon.log"

// limiteLogDaemon: acima disso, o log vira daemon.log.1 antes de um daemon novo subir.
const limiteLogDaemon = 5 << 20

// ResultadoDetach é a saída de orq daemon --detach.
type ResultadoDetach struct {
	Estado string `json:"estado"` // iniciado, ja_ativo ou esperando_servidor
	PID    string `json:"pid"`
	Log    string `json:"log"`
}

func (a *App) desacoplarDaemon(ctx context.Context, dir string, tick, remoto, esperaServidor time.Duration, urlWeb string) (ResultadoDetach, error) {
	log := filepath.Join(dir, ArquivoLogDaemon)
	r := ResultadoDetach{Log: log}
	if ativo, pid, err := enriquecer.DaemonAtivo(dir); err != nil {
		return r, err
	} else if ativo {
		r.Estado, r.PID = "ja_ativo", pid
		return r, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return r, err
	}
	if st, err := os.Stat(log); err == nil && st.Size() > limiteLogDaemon {
		_ = os.Rename(log, log+".1")
	}
	lf, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return r, err
	}
	defer lf.Close()
	exe, err := os.Executable()
	if err != nil {
		return r, err
	}
	// O filho avisa por este pipe quando o servidor respondeu: só a trava de daemon não basta,
	// porque ele ainda pode sair com cliente_desatualizado (ou esperar o servidor subir).
	pr, pw, err := os.Pipe()
	if err != nil {
		return r, err
	}
	defer pr.Close()
	var tamanhoLog int64
	if st, err := lf.Stat(); err == nil {
		tamanhoLog = st.Size()
	}
	args := []string{"daemon", "--tick", tick.String(), "--intervalo-remoto", remoto.String(), "--pronto-fd", "3"}
	if urlWeb != "" {
		args = append(args, "--web-url="+urlWeb)
	}
	if esperaServidor > 0 {
		args = append(args, "--espera-servidor="+esperaServidor.String())
	}
	cmd := exec.Command(exe, args...)
	cmd.ExtraFiles = []*os.File{pw}
	// O filho recebe o ambiente do processo e, por cima, o ORQ_* que esta execução resolveu
	// (inclusive o do orq.env do plugin), com o diretório de estado fixado.
	cmd.Env = append(os.Environ(), "ORQ_STATE_DIR="+dir)
	for _, k := range []string{api.VarServidor, "ORQ_HERDR_WORKERS_SCRIPT", "ORQ_VALIDAR_RELATORIO_SCRIPT", "ORQ_VIGIA_AGY_SCRIPT", "ORQ_HERDR_BIN", "ORQ_HC_BIN", "HC_SESSION", "ORQ_RUNTIME", "ORQ_GLAB_BIN", "ORQ_GH_BIN", "ORQ_TAIGA_BIN", "ORQ_GIT_BIN", "ORQ_DOCKER_BIN", "ORQ_TRABALHO_DIR", "ORQ_TMP_DIR", "ORQ_LIMPEZA_AUTOMATICA", "ORQ_WEB_URL", credencial.VarTokenMaquina} {
		if v := a.Env(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Stdout, cmd.Stderr = lf, lf
	desacoplar(cmd)
	err = cmd.Start()
	_ = pw.Close()
	if err != nil {
		return r, &output.Error{Code: "daemon_nao_subiu", Cause: err.Error(), Recovery: "rode orq daemon em primeiro plano para ver o erro", Exit: output.ExitUnexpected}
	}
	saiu := make(chan error, 1)
	go func() { saiu <- cmd.Wait() }()
	pronto := make(chan bool, 1)
	go func() {
		var b [1]byte
		n, _ := pr.Read(b[:])
		pronto <- n == 1
	}()
	limite := time.NewTimer(prontidaoDaemon)
	defer limite.Stop()
	for {
		select {
		case err := <-saiu:
			// Saiu antes de ficar pronto. Outro --detach pode ter ganho a corrida.
			if ativo, pid, _ := enriquecer.DaemonAtivo(dir); ativo {
				r.Estado, r.PID = "ja_ativo", pid
				return r, nil
			}
			return r, &output.Error{Code: "daemon_nao_subiu", Cause: fmt.Sprintf("o daemon saiu ao subir (%v): %s", err, caudaDoLog(log, tamanhoLog)), Recovery: "veja " + log, Exit: output.ExitConflict}
		case ok := <-pronto:
			if ok {
				r.Estado, r.PID = "iniciado", strconv.Itoa(cmd.Process.Pid)
				return r, nil
			}
			// Pipe fechado sem aviso: o filho saiu, e o ramo acima traz o motivo.
			pronto = nil
		case <-limite.C:
			if esperaServidor > prontidaoDaemon {
				// O filho foi mandado esperar o servidor por mais que isto: segue tentando.
				r.Estado, r.PID = "esperando_servidor", strconv.Itoa(cmd.Process.Pid)
				return r, nil
			}
			return r, &output.Error{Code: "daemon_nao_subiu", Cause: fmt.Sprintf("o daemon (pid %d) não ficou pronto em %s: o orq servidor não respondeu", cmd.Process.Pid, prontidaoDaemon), Recovery: "veja " + log, Exit: output.ExitUnexpected}
		case <-ctx.Done():
			return r, ctx.Err()
		}
	}
}

// esperarServidor confere, na partida do daemon, que o servidor responde e aceita a escrita deste
// orq. Com espera, o que o tempo resolve (o servidor ou o Postgres dele ainda subindo no boot, ou o
// servidor por atualizar) é tentado de novo, com recuo, até o prazo; os outros erros saem na hora.
func (a *App) esperarServidor(ctx context.Context, espera time.Duration, logw func(string, ...any)) error {
	st, err := a.store(ctx)
	if err != nil {
		return err
	}
	limite := time.Now().Add(espera)
	pausa := 500 * time.Millisecond
	for avisou := false; ; avisou = true {
		err := st.ConferirEscrita(ctx)
		// Sem credencial o daemon sobe assim mesmo, com os envios suspensos: um orq login basta
		// para ele retomar.
		if err != nil && output.AsError(err).Code == "nao_autenticado" {
			return nil
		}
		if err == nil || !enriquecer.Passageiro(err) || time.Now().After(limite) {
			return err
		}
		if !avisou {
			logw("esperando o orq servidor por até %s: %s", espera, output.AsError(err).Cause)
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pausa):
		}
		pausa = min(2*pausa, 10*time.Second)
	}
}

// prontidaoDaemon é quanto o --detach espera o filho falar com o servidor.
const prontidaoDaemon = 20 * time.Second

// caudaDoLog devolve o que o filho escreveu no log a partir de desde, em uma linha.
func caudaDoLog(log string, desde int64) string {
	b, err := os.ReadFile(log)
	if err != nil || int64(len(b)) <= desde {
		return "sem saída no log"
	}
	t := strings.Join(strings.Fields(string(b[desde:])), " ")
	if r := []rune(t); len(r) > 600 {
		t = string(r[len(r)-600:])
	}
	return t
}
