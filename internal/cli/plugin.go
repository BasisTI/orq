package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/herdrcfg"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
	"github.com/spf13/cobra"
)

// IDPlugin é o id do plugin no herdr-plugin.toml.
const IDPlugin = "orq"

func (a *App) pluginCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "plugin", Short: "Configuração do Herdr para o plugin orq: sidebar, teclas e diagnóstico"}
	var config string
	cmd.PersistentFlags().StringVar(&config, "config", "", "config.toml do Herdr (padrão: $HERDR_CONFIG_PATH, $XDG_CONFIG_HOME/herdr/config.toml ou ~/.config/herdr/config.toml)")
	caminho := func() (string, error) {
		if config != "" {
			return config, nil
		}
		return herdrcfg.CaminhoPadrao(a.Env)
	}
	var tecla, teclaCentral string
	configurar := &cobra.Command{
		Use:   "configurar [--tecla prefix+u] [--tecla-central prefix+shift+u] [--config <arquivo>]",
		Short: "Acrescenta ao config.toml do Herdr as linhas $orq/$orq_mrs da sidebar e as teclas do plugin",
		Long: `Acrescenta [{ token = "$orq" }] em [ui.sidebar.agents] rows, [{ token = "$orq_mrs" }] em
[ui.sidebar.spaces] rows e um [[keys.command]] para a ação popup-todos (--tecla) e outro para
abrir-central (--tecla-central); "" não cria a tecla. Os tokens mrs_prontas, story e fase, da
skill manual, não são tocados. Idempotente: o que já está lá não muda.

Antes de escrever, confere o arquivo atual com herdr config check (um config que já reprova
não é tocado) e copia o arquivo para <config>.orq-AAAAMMDD-HHMMSS.bak; depois de escrever,
roda o check de novo e, se ele reprovar, restaura o arquivo anterior.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := caminho()
			if err != nil {
				return erroCfg(err)
			}
			ed := func(b []byte) ([]byte, []string, error) {
				return herdrcfg.Configurar(b, herdrcfg.Opcoes{Tecla: tecla, TeclaCentral: teclaCentral})
			}
			return a.aplicarConfig(cmd.Context(), p, ed)
		},
	}
	configurar.Flags().StringVar(&tecla, "tecla", herdrcfg.TeclaPadrao, "tecla do popup com todos os coordenadores (ação popup-todos)")
	configurar.Flags().StringVar(&teclaCentral, "tecla-central", herdrcfg.TeclaCentralPadrao, "tecla que abre o workspace Central (ação abrir-central)")
	desconfigurar := &cobra.Command{
		Use:   "desconfigurar [--config <arquivo>]",
		Short: "Tira do config.toml do Herdr só o que orq plugin configurar acrescentou",
		Long: `Tira as linhas [{ token = "$orq" }] e [{ token = "$orq_mrs" }] das rows da sidebar e os
[[keys.command]] que têm o comentário "# orq:" logo acima, pelo texto. Token do orq numa linha
do usuário e tecla do usuário para uma ação orq.* (sem a marca) ficam, como o resto do arquivo.
Mesmo backup e mesmo check de configurar.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := caminho()
			if err != nil {
				return erroCfg(err)
			}
			return a.aplicarConfig(cmd.Context(), p, herdrcfg.Desconfigurar)
		},
	}
	doctor := &cobra.Command{
		Use:   "doctor [--config <arquivo>]",
		Short: "Diagnóstico completo em três blocos: saúde, versões e dependências",
		Long: `Confere, sem mudar nada, três blocos de diagnóstico:

  1. Saúde: daemon (pid, binário, versão, uptime, último ciclo e erros recentes), orq servidor
     (URL, versão, API e banco), sockets/URLs web e pública, plugin registrado no Herdr, sidebar,
     teclas, comparação de ambiente daemon x shell e validade dos tokens (gh, glab, taiga; sem
     imprimir valores);
  2. Versões: cada binário do orq (PATH, plugin, go install, daemon) contra o main de BasisTI/orq,
     avisando quantos commits atrás e o comando para atualizar (sem rede, avisa sem falhar);
  3. Dependências: obrigatórias (Herdr >= ` + MinHerdrVersion + `, Go >= ` + MinGoVersion + `, git) e opcionais (gh, glab,
     taiga, docker, npx skills, node/npm e proxy público da spec), com versão, mínima exigida,
     efeito da ausência e como instalar.

Cada problema sai com código, causa e comando de correção; use --output json para agentes.
Termina com erro se faltar item obrigatório ou houver falha de saúde.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := caminho()
			if err != nil {
				return erroCfg(err)
			}
			d := a.doctor(cmd.Context(), p)
			if eerr := a.emit(d, func(w io.Writer) error { return textoDoctor(w, d) }); eerr != nil {
				return eerr
			}
			if !d.OK {
				return erroDoctor(d)
			}
			return nil
		},
	}
	cmd.AddCommand(configurar, desconfigurar, doctor)
	return cmd
}

func erroCfg(err error) error {
	var e *herdrcfg.Erro
	if errors.As(err, &e) {
		exit := output.ExitConflict
		if e.Codigo == "config_indisponivel" {
			exit = output.ExitUsage
		}
		return &output.Error{Code: e.Codigo, Cause: e.Causa, Recovery: e.Recuperacao, Exit: exit}
	}
	return err
}

// checarConfig roda `herdr config check` com HERDR_CONFIG_PATH apontando o arquivo.
func (a *App) checarConfig(ctx context.Context, caminho string) (string, error) {
	f := enriquecer.Ferramentas{Env: a.Env, Timeout: 20 * time.Second}
	out, err := f.RodarComEnv(ctx, []string{"HERDR_CONFIG_PATH=" + caminho}, "herdr", "config", "check")
	if err != nil {
		var fl *enriquecer.Falha
		if errors.As(err, &fl) {
			if s := strings.TrimSpace(string(fl.Saida) + "\n" + string(fl.Erro)); s != "" {
				return s, err
			}
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (a *App) aplicarConfig(ctx context.Context, caminho string, ed herdrcfg.Editor) error {
	r, err := herdrcfg.Aplicar(ctx, caminho, ed, a.checarConfig, time.Now())
	if err != nil {
		return erroCfg(err)
	}
	return a.emit(r, func(w io.Writer) error {
		if len(r.Mudancas) == 0 {
			_, err := fmt.Fprintf(w, "%s: nada a mudar\n", q(r.Config))
			return err
		}
		if _, err := fmt.Fprintf(w, "%s:\n", q(r.Config)); err != nil {
			return err
		}
		for _, m := range r.Mudancas {
			if _, err := fmt.Fprintf(w, "  %s\n", q(m)); err != nil {
				return err
			}
		}
		if r.Backup != nil {
			if _, err := fmt.Fprintf(w, "backup: %s\n", q(*r.Backup)); err != nil {
				return err
			}
		}
		if r.Check != nil {
			if _, err := fmt.Fprintf(w, "herdr config check: %s\n", q(*r.Check)); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintln(w, "o Herdr relê o config sozinho; se não, prefix+shift+r")
		return err
	})
}

// Item é uma conferência do doctor.
type Item struct {
	Bloco   string `json:"bloco,omitempty"` // saude, versoes, dependencias
	Nome    string `json:"nome"`
	Estado  string `json:"estado"` // ok, aviso, erro
	Detalhe string `json:"detalhe"`
	// Origem, nos binários, diz de onde veio o caminho: variavel, orq.env, HERDR_BIN_PATH ou diretorio.
	Origem string `json:"origem,omitempty"`
	// Erro traz código, causa e comando de correção no formato padrão do orq quando há problema.
	Erro *output.Error `json:"erro,omitempty"`
}

// Doctor é a saída de orq plugin doctor.
type Doctor struct {
	OK           bool              `json:"ok"`
	Saude        BlocoSaude        `json:"saude"`
	Versoes      BlocoVersoes      `json:"versoes"`
	Dependencias BlocoDependencias `json:"dependencias"`
	Problemas    []Problema        `json:"problemas"`
	Itens        []Item            `json:"itens"`
}

func (a *App) doctor(ctx context.Context, config string) Doctor {
	d := Doctor{
		OK:        true,
		Saude:     BlocoSaude{OK: true, Itens: []Item{}},
		Problemas: []Problema{},
		Itens:     []Item{},
	}
	registrarProblema := func(it Item) {
		if it.Estado == "ok" {
			return
		}
		p := Problema{
			Bloco:  it.Bloco,
			Item:   it.Nome,
			Estado: it.Estado,
			Code:   strings.ReplaceAll(it.Nome, " ", "_"),
			Cause:  it.Detalhe,
		}
		if it.Erro != nil {
			if it.Erro.Code != "" {
				p.Code = it.Erro.Code
			}
			if it.Erro.Cause != "" {
				p.Cause = it.Erro.Cause
			}
			p.Recovery = it.Erro.Recovery
		}
		d.Problemas = append(d.Problemas, p)
	}
	addSaude := func(nome, estado, detalhe string, e *output.Error) {
		it := Item{Bloco: "saude", Nome: nome, Estado: estado, Detalhe: detalhe, Erro: e}
		d.Saude.Itens = append(d.Saude.Itens, it)
		d.Itens = append(d.Itens, it)
		if estado == "erro" {
			d.Saude.OK = false
			d.OK = false
		}
		registrarProblema(it)
	}
	add := func(nome, estado, detalhe string) {
		var e *output.Error
		if estado != "ok" {
			e = &output.Error{Code: strings.ReplaceAll(nome, " ", "_"), Cause: detalhe}
		}
		addSaude(nome, estado, detalhe, e)
	}

	a.doctorAmbiente(add)
	f := enriquecer.Ferramentas{Env: a.Env, OrigemVar: a.origemVar, Timeout: 10 * time.Second}
	perfilDesktop := ehPerfilDesktop(a.Env)
	for _, n := range ferramentasDoctor {
		r, err := f.Resolver(n)
		switch {
		case err == nil:
			it := Item{Bloco: "dependencias", Nome: "binario " + n, Estado: "ok", Detalhe: r.Caminho, Origem: r.Origem}
			d.Itens = append(d.Itens, it)
		case perfilDesktop && (n == "herdr" || n == "go"):
			// S14: no perfil Desktop (herdr-core), herdr legado e Go são opcionais e nunca marcam erro.
			it := Item{Bloco: "dependencias", Nome: "binario " + n, Estado: "aviso", Detalhe: "opcional no perfil Desktop (" + err.Error() + ")"}
			d.Itens = append(d.Itens, it)
		case n == "herdr" || n == "go" || n == "git":
			it := Item{
				Bloco:   "dependencias",
				Nome:    "binario " + n,
				Estado:  "erro",
				Detalhe: err.Error(),
				Erro: &output.Error{
					Code:     "dependencia_ausente",
					Cause:    err.Error(),
					Recovery: "instale " + n + " ou defina " + enriquecer.VariavelBin[n],
				},
			}
			d.Itens = append(d.Itens, it)
			d.OK = false
		default:
			it := Item{Bloco: "dependencias", Nome: "binario " + n, Estado: "aviso", Detalhe: err.Error()}
			d.Itens = append(d.Itens, it)
		}
	}

	dir, err := central.DirPadrao(a.Env)
	if err != nil {
		addSaude("estado", "erro", err.Error(), &output.Error{
			Code:     "estado_indisponivel",
			Cause:    err.Error(),
			Recovery: "defina ORQ_STATE_DIR ou HOME",
		})
	} else {
		if ativo, pid, derr := enriquecer.DaemonAtivo(dir); derr != nil {
			addSaude("daemon", "erro", derr.Error(), &output.Error{
				Code:     "daemon_erro",
				Cause:    derr.Error(),
				Recovery: "confira as permissões de " + dir + " e rode `orq daemon --detach`",
			})
		} else if ativo {
			info := InfoDaemonDoctor{Ativo: true, PID: pid}
			raizProc := a.procRaiz
			if raizProc == "" {
				raizProc = "/proc"
			}
			exeLink := filepath.Join(raizProc, pid, "exe")
			if alvo, rerr := os.Readlink(exeLink); rerr == nil {
				info.Binario = strings.TrimSuffix(alvo, " (deleted)")
				if v, verr := upgrade.Consultar(ctx, exeLink); verr == nil {
					info.Versao = v.Versao
					info.Commit = v.Commit
				}
			}
			if inicio, ok := inicioDoProcesso(raizProc, pid); ok {
				info.Uptime = formatarUptime(time.Since(inicio))
			}
			ultimo, errosLog := lerLogDaemon(dir)
			info.UltimoCiclo = ultimo
			info.ErrosRecentes = errosLog
			d.Saude.Daemon = info

			partes := []string{"pid " + pid}
			if info.Versao != "" {
				vstr := "orq " + info.Versao
				if c := commitCurto(info.Commit); c != "" && !versaoEhCommit(info.Versao, info.Commit) {
					vstr += " (" + c + ")"
				}
				partes = append(partes, vstr)
			}
			if info.Uptime != "" {
				partes = append(partes, "uptime "+info.Uptime)
			}
			if info.Binario != "" {
				partes = append(partes, info.Binario)
			}
			partes = append(partes, "trava em "+dir)
			addSaude("daemon", "ok", strings.Join(partes, ", "), nil)
			if ultimo != "" {
				addSaude("daemon ultimo ciclo", "ok", ultimo, nil)
			}
			if len(errosLog) > 0 {
				addSaude("daemon erros recentes", "aviso", fmt.Sprintf("%d erro(s) recente(s) em %s (último: %s)", len(errosLog), filepath.Join(dir, ArquivoLogDaemon), errosLog[0]), &output.Error{
					Code:     "daemon_erros_recentes",
					Cause:    errosLog[0],
					Recovery: "inspecione " + filepath.Join(dir, ArquivoLogDaemon),
				})
			}
		} else {
			addSaude("daemon", "erro", "nenhum orq daemon com o estado "+dir+": o plugin o sobe no início do servidor do Herdr; à mão, orq daemon --detach", &output.Error{
				Code:     "daemon_parado",
				Cause:    "nenhum orq daemon ativo com o estado " + dir,
				Recovery: "orq daemon --detach",
			})
		}
	}
	if err == nil {
		a.doctorDaemonEShell(add, dir)
		doctorSuspensao(add, dir)
	}
	// S14: anexa o bloco Desktop tanto em `orq doctor` quanto em `orq plugin doctor`.
	for _, it := range a.diagnosticarDesktop(ctx) {
		addSaude(it.Nome, it.Estado, it.Detalhe, it.Erro)
	}
	var pl struct {
		Plugins []struct {
			ID      string `json:"plugin_id"`
			Enabled bool   `json:"enabled"`
			Root    string `json:"plugin_root"`
		} `json:"plugins"`
	}
	if perfilDesktop {
		addSaude("plugin", "ok", "opcional no perfil Herdr Desktop (herdr-core)", nil)
	} else if err := herdrJSON(ctx, f, &pl, "plugin", "list", "--json"); err != nil {
		addSaude("plugin", "erro", err.Error(), &output.Error{
			Code:     "herdr_plugin_list_falhou",
			Cause:    err.Error(),
			Recovery: "confira se o Herdr está instalado e rodando",
		})
	} else {
		achou := false
		for _, p := range pl.Plugins {
			if p.ID != IDPlugin {
				continue
			}
			achou = true
			if p.Enabled {
				addSaude("plugin", "ok", "registrado e habilitado em "+p.Root, nil)
			} else {
				addSaude("plugin", "erro", "registrado e desabilitado: herdr plugin enable "+IDPlugin, &output.Error{
					Code:     "plugin_desabilitado",
					Cause:    "plugin orq registrado mas desabilitado no Herdr",
					Recovery: "herdr plugin enable " + IDPlugin,
				})
			}
		}
		if !achou {
			addSaude("plugin", "erro", "não registrado: herdr plugin install BasisTI/orq", &output.Error{
				Code:     "plugin_nao_instalado",
				Cause:    "plugin orq não registrado no Herdr",
				Recovery: "herdr plugin install BasisTI/orq",
			})
		}
	}
	if perfilDesktop {
		addSaude("config", "ok", "config.toml da TUI opcional no perfil Herdr Desktop", nil)
	} else {
		b, err := os.ReadFile(config)
		switch {
		case errors.Is(err, os.ErrNotExist):
			addSaude("config", "erro", config+" não existe: orq plugin configurar", &output.Error{
				Code:     "config_ausente",
				Cause:    config + " não existe",
				Recovery: "orq plugin configurar",
			})
		case err != nil:
			addSaude("config", "erro", err.Error(), &output.Error{
				Code:     "config_ilegivel",
				Cause:    err.Error(),
				Recovery: "confira as permissões de " + config,
			})
		default:
			s, err := herdrcfg.Ler(b)
			if err != nil {
				addSaude("config", "erro", err.Error(), &output.Error{
					Code:     "config_invalida",
					Cause:    err.Error(),
					Recovery: "corrija a sintaxe de " + config + " e rode `herdr config check`",
				})
				break
			}
			linha := func(nome string, tem bool, token string) {
				if tem {
					addSaude(nome, "ok", token+" em "+config, nil)
				} else {
					addSaude(nome, "erro", "falta "+token+": orq plugin configurar", &output.Error{
						Code:     "sidebar_sem_token",
						Cause:    "falta " + token + " em " + config,
						Recovery: "orq plugin configurar",
					})
				}
			}
			linha("sidebar agentes", s.LinhaAgentes, herdrcfg.TokenAgentes)
			linha("sidebar espaços", s.LinhaEspacos, herdrcfg.TokenEspacos)
			if t, ok := s.Teclas[herdrcfg.AcaoPopup]; ok {
				addSaude("tecla popup-todos", "ok", t, nil)
			} else {
				addSaude("tecla popup-todos", "erro", "sem tecla para "+herdrcfg.AcaoPopup+": orq plugin configurar", &output.Error{
					Code:     "tecla_ausente",
					Cause:    "sem tecla configurada para " + herdrcfg.AcaoPopup,
					Recovery: "orq plugin configurar",
				})
			}
			if t, ok := s.Teclas[herdrcfg.AcaoCentral]; ok {
				addSaude("tecla abrir-central", "ok", t, nil)
			} else {
				addSaude("tecla abrir-central", "aviso", "sem tecla para "+herdrcfg.AcaoCentral, &output.Error{
					Code:     "tecla_central_ausente",
					Cause:    "sem tecla configurada para " + herdrcfg.AcaoCentral,
					Recovery: "orq plugin configurar",
				})
			}
			for _, av := range s.Avisos {
				addSaude("sidebar", "aviso", av, &output.Error{
					Code:     "sidebar_aviso",
					Cause:    av,
					Recovery: "revise [ui.sidebar] em " + config,
				})
			}
		}
	}
	if dir != "" {
		st, err := a.store(ctx)
		var info api.InfoServidor
		if err == nil {
			info, err = st.Info(ctx)
		}
		var snap central.Snapshot
		if err == nil {
			snap, err = st.Snapshot(ctx, false)
		}
		if err != nil {
			e := output.AsError(err)
			detalhe := e.Cause
			if e.Recovery != "" {
				detalhe += ": " + e.Recovery
			}
			// Sem rede (falha de transporte/conexão sem resposta HTTP), reporta como aviso sem
			// derrubar o doctor; respostas HTTP de erro (ex.: 502/401 HTML do proxy), erros de
			// configuração, autenticação ou incompatibilidade seguem como erro.
			estadoSrv := "erro"
			if api.EhErroDeRede(err) {
				estadoSrv = "aviso"
			}
			addSaude("servidor", estadoSrv, detalhe, e)
		} else {
			ondas := 0
			for _, c := range snap.Coordenadores {
				ondas += len(c.Ondas)
			}
			addSaude("servidor", "ok", fmt.Sprintf("%s: orq %s, API %d, banco na versão %d: %d coordenadores, %d ondas abertas, %d pendências abertas", info.URL, info.Versao, info.API, info.Banco.Banco, len(snap.Coordenadores), ondas, len(snap.PendenciasAbertas)), nil)
			for _, fo := range central.Fontes {
				x := snap.Fontes[fo]
				switch {
				case x.Erro != nil:
					addSaude("fonte "+fo, "aviso", x.Erro.Codigo+": "+x.Erro.Mensagem, &output.Error{
						Code:     "fonte_" + fo + "_" + x.Erro.Codigo,
						Cause:    x.Erro.Mensagem,
						Recovery: "orq atualizar --fonte " + fo + " --forcar",
					})
				case x.AtualizadoEm == nil:
					addSaude("fonte "+fo, "aviso", "nunca consultada", &output.Error{
						Code:     "fonte_nunca_consultada",
						Cause:    "fonte " + fo + " ainda não foi consultada",
						Recovery: "orq atualizar --fonte " + fo,
					})
				default:
					addSaude("fonte "+fo, "ok", "atualizada em "+hora.DataHoraRFC(*x.AtualizadoEm), nil)
				}
			}
		}
	}

	// Sockets/URLs web e pública e tokens da forja e Taiga (sem imprimir valores).
	a.doctorSocketsEURLs(ctx, addSaude)
	a.doctorTokens(ctx, f, addSaude)

	// Bloco 2: Versões (binários locais contra main do BasisTI/orq).
	d.Versoes = a.doctorVersoes(ctx, dir)
	for _, it := range d.Versoes.Itens {
		d.Itens = append(d.Itens, it)
		registrarProblema(it)
	}

	// Bloco 3: Dependências (obrigatórias e opcionais).
	d.Dependencias = a.doctorDependencias(ctx, f)
	if !d.Dependencias.OK {
		d.OK = false
	}
	for _, it := range d.Dependencias.Itens {
		d.Itens = append(d.Itens, it)
		registrarProblema(it)
	}

	return d
}

// origemVar diz "orq.env" para uma variável que só o arquivo fornece, "" para a do processo.
func (a *App) origemVar(k string) string {
	if a.envProcesso != nil && a.envProcesso(k) == "" && a.arquivoEnv[k] != "" {
		return enriquecer.OrigemOrqEnv
	}
	return ""
}

// doctorAmbiente mostra o orq.env que os comandos leem.
func (a *App) doctorAmbiente(add func(nome, estado, detalhe string)) {
	dir := DirConfigPlugin(a.Env)
	if dir == "" {
		add("orq.env", "aviso", "sem HERDR_PLUGIN_CONFIG_DIR, XDG_CONFIG_HOME nem HOME: o arquivo não é lido")
		return
	}
	arq := filepath.Join(dir, ArquivoAmbientePlugin)
	if _, err := os.Stat(arq); err != nil {
		add("orq.env", "ok", arq+" não existe (opcional)")
		return
	}
	add("orq.env", "ok", fmt.Sprintf("%s: %d chaves ORQ_ lidas", arq, len(a.arquivoEnv)))
}

func textoDoctor(w io.Writer, d Doctor) error {
	imprimirItem := func(it Item) error {
		marca := map[string]string{"ok": "ok   ", "aviso": "aviso", "erro": "ERRO "}[it.Estado]
		detalhe := q(it.Detalhe)
		if it.Origem != "" {
			detalhe += " (" + it.Origem + ")"
		}
		if _, err := fmt.Fprintf(w, "%s  %-22s %s\n", marca, it.Nome, detalhe); err != nil {
			return err
		}
		if it.Estado != "ok" && it.Erro != nil && it.Erro.Recovery != "" {
			if _, err := fmt.Fprintf(w, "       [%s] corrigir: %s\n", q(it.Erro.Code), q(it.Erro.Recovery)); err != nil {
				return err
			}
		}
		return nil
	}

	if _, err := fmt.Fprintln(w, "=== Saúde ==="); err != nil {
		return err
	}
	for _, it := range d.Saude.Itens {
		if err := imprimirItem(it); err != nil {
			return err
		}
	}

	if _, err := fmt.Fprintln(w, "\n=== Versões ==="); err != nil {
		return err
	}
	for _, it := range d.Versoes.Itens {
		if err := imprimirItem(it); err != nil {
			return err
		}
	}

	if _, err := fmt.Fprintln(w, "\n=== Dependências ==="); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "-- Obrigatórias --"); err != nil {
		return err
	}
	for _, dep := range d.Dependencias.Obrigatorias {
		if err := imprimirDep(w, dep); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "-- Opcionais --"); err != nil {
		return err
	}
	for _, dep := range d.Dependencias.Opcionais {
		if err := imprimirDep(w, dep); err != nil {
			return err
		}
	}

	res := "\ntudo certo"
	if !d.OK {
		res = "\nfalta algo (veja ERRO acima)"
	}
	_, err := fmt.Fprintln(w, res)
	return err
}

func imprimirDep(w io.Writer, dep Dependencia) error {
	marca := map[string]string{"ok": "ok   ", "aviso": "aviso", "erro": "ERRO "}[dep.Estado]
	var partes []string
	if dep.Versao != "" {
		partes = append(partes, "v"+dep.Versao)
	}
	if dep.Minima != "" {
		partes = append(partes, "mín. "+dep.Minima)
	}
	if dep.Caminho != "" {
		partes = append(partes, q(dep.Caminho))
	}
	if dep.Origem != "" {
		partes = append(partes, "("+dep.Origem+")")
	}
	det := strings.Join(partes, " ")
	if dep.Estado != "ok" && dep.Erro != nil {
		det = q(dep.Erro.Cause)
	}
	if _, err := fmt.Fprintf(w, "%s  %-22s %s\n", marca, dep.Nome, det); err != nil {
		return err
	}
	if dep.Estado != "ok" && dep.ComoInstalar != "" {
		if _, err := fmt.Fprintf(w, "       instalar: %s\n", q(dep.ComoInstalar)); err != nil {
			return err
		}
	}
	return nil
}
