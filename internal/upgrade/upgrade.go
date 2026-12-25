package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/web"
)

// Módulo e pacote que o go install baixa; o plugin vem de BasisTI/orq no Herdr.
const (
	PacoteGo    = "github.com/BasisTI/orq/cmd/orq"
	RepoPlugin  = "BasisTI/orq"
	RefPadrao   = "main"
	estadoOK    = "ok"
	estadoPulou = "pulado"
	estadoFalha = "falhou"
)

// Opcoes ajusta uma execução do upgrade.
type Opcoes struct {
	Ref   string
	Canal string // S13: canal explícito ("release", "plugin", "go" ou vazio)
	// ReleaseBaseURL permite sobrepor a URL base da release (usado em testes).
	ReleaseBaseURL string
	// ReleaseAPIURL permite sobrepor a URL base da API GitHub para resolver latest (usado em testes).
	ReleaseAPIURL string
	// DestinoRelease sobrepõe o destino do binário no canal release (padrão ~/.local/bin/orq).
	DestinoRelease string
	// ReiniciarDaemonFn, quando não nil, substitui o reinício/prova de saúde do daemon no canal release (testes).
	ReiniciarDaemonFn func(ctx context.Context, bin string) error
	// Log recebe o andamento, uma linha por etapa; pode ser nil.
	Log func(format string, args ...any)
	// EsperaParada é quanto esperar o daemon antigo soltar a trava; zero usa 30 s.
	EsperaParada time.Duration
	// TempoInstalacao limita cada go install e cada build do plugin; zero usa 10 min.
	TempoInstalacao time.Duration
}

// Etapa é um passo do upgrade e o que aconteceu com ele.
type Etapa struct {
	Nome    string `json:"nome"`
	Estado  string `json:"estado"` // ok, pulado, falhou
	Detalhe string `json:"detalhe,omitempty"`
}

// Atraso é um binário ou processo que não ficou na versão de referência.
type Atraso struct {
	Quem   string `json:"quem"`
	Motivo string `json:"motivo"`
}

// TUI é um `orq tui` aberto que segue com o binário antigo.
type TUI struct {
	PID    string `json:"pid"`
	Versao string `json:"versao,omitempty"`
}

// Resultado é a saída de orq upgrade.
type Resultado struct {
	OK     bool    `json:"ok"`
	Ref    string  `json:"ref"`
	Etapas []Etapa `json:"etapas"`
	// Referencia é o commit em que todos os binários têm de estar: o do que o upgrade instalou.
	Referencia             string            `json:"referencia,omitempty"`
	Antes                  []*Binario        `json:"antes"`
	Depois                 []*Binario        `json:"depois"`
	Atrasados              []Atraso          `json:"atrasados"`
	TUIs                   []TUI             `json:"tuis_para_reabrir"`
	LinkEstavel            string            `json:"link_estavel,omitempty"`
	LinksAtualizados       []string          `json:"links_atualizados,omitempty"`
	InstalacoesRemovidas   []string          `json:"instalacoes_removidas,omitempty"`
	InstalacoesPreservadas []string          `json:"instalacoes_preservadas,omitempty"`
	Servidor               *api.InfoServidor `json:"servidor,omitempty"`
	Avisos                 []string          `json:"avisos,omitempty"`
}

func (r *Resultado) etapa(nome, estado, detalhe string) {
	r.Etapas = append(r.Etapas, Etapa{nome, estado, detalhe})
}

func (r *Resultado) falhou() bool {
	for _, e := range r.Etapas {
		if e.Estado == estadoFalha {
			return true
		}
	}
	return false
}

// interpretarSaidaVersion extrai versão e commit da saída exata de `orq version`, aceitando
// tanto o JSON (saída fora de terminal) quanto o texto "orq <versao> (<commit>)". A comparação
// de versão é por igualdade exata do token, nunca por substring (S13).
func interpretarSaidaVersion(saida string) (Info, error) {
	saida = strings.TrimSpace(saida)
	if saida == "" {
		return Info{}, errors.New("saída de version vazia")
	}
	if strings.HasPrefix(saida, "{") {
		var info Info
		if err := json.Unmarshal([]byte(saida), &info); err == nil && strings.TrimSpace(info.Versao) != "" {
			info.Versao = strings.TrimSpace(info.Versao)
			info.Commit = strings.TrimSpace(info.Commit)
			if info.Commit == "" {
				info.Commit = CommitDe(info.Versao)
			}
			return info, nil
		}
	}
	campos := strings.Fields(saida)
	if len(campos) == 0 {
		return Info{}, errors.New("saída de version vazia")
	}
	info := Info{}
	inicio := 0
	if campos[0] == "orq" {
		if len(campos) < 2 {
			return Info{}, fmt.Errorf("saída de version sem versão: %q", saida)
		}
		info.Versao = campos[1]
		inicio = 2
	} else {
		info.Versao = campos[0]
		inicio = 1
	}
	info.Commit = CommitDe(info.Versao)
	if info.Commit == "" {
		for _, c := range campos[inicio:] {
			t := strings.Trim(c, "()[]{},;")
			if ehCommitHex(t) {
				info.Commit = strings.ToLower(t)
				break
			}
		}
	}
	return info, nil
}

func ehCommitHex(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// ValidarRef recusa um ref que o go install ou o Herdr leriam como opção ou que não é um nome
// de branch, tag ou commit.
func ValidarRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsFunc(ref, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/+-", r))
	}) {
		return fmt.Errorf("ref %q inválido: use o nome de uma branch, tag ou commit", ref)
	}
	return nil
}

// goBin acha o go: ORQ_GO_BIN, os lugares de instalação e, por último, o PATH. O upgrade roda de
// um terminal, onde o PATH tem o go; o daemon e as ações do plugin é que não têm.
func (a Ambiente) goBin() (string, error) {
	f := a.ferramentas()
	p, err := f.Caminho("go")
	if err == nil {
		return p, nil
	}
	if p, lerr := exec.LookPath("go"); lerr == nil && a.Env("PATH") == os.Getenv("PATH") {
		return p, nil
	}
	for _, d := range filepath.SplitList(a.Env("PATH")) {
		if d != "" && filepath.IsAbs(d) && executavel(filepath.Join(d, "go")) {
			return filepath.Join(d, "go"), nil
		}
	}
	return "", err
}

// Executar atualiza os binários, reinicia o daemon e confere as versões. Devolve sempre o
// resultado; o erro, quando há, descreve o que ficou para trás.
func Executar(ctx context.Context, a Ambiente, o Opcoes) (*Resultado, error) {
	if o.Ref == "" && o.Canal != CanalRelease {
		o.Ref = RefPadrao
	}
	if o.Ref != "" {
		if err := ValidarRef(o.Ref); err != nil {
			return nil, &output.Error{Code: "uso", Cause: err.Error(), Exit: output.ExitUsage}
		}
	}
	if err := ValidarCanal(o.Canal); err != nil {
		return nil, &output.Error{Code: "uso", Cause: err.Error(), Exit: output.ExitUsage}
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
	if o.EsperaParada == 0 {
		o.EsperaParada = 30 * time.Second
	}
	if o.TempoInstalacao == 0 {
		o.TempoInstalacao = 10 * time.Minute
	}
	r := &Resultado{Ref: o.Ref, Etapas: []Etapa{}, Atrasados: []Atraso{}, TUIs: []TUI{}}

	antes := a.Conhecidos(ctx)
	r.Antes = antes
	hoje := temRotulo(antes, RotuloGoInstall)
	plugin, errPlugin := a.pluginRaiz(ctx)

	// S13: canal explícito "release" usa exclusivamente GitHub Releases (tag v*, checksum,
	// troca atômica com prova da versão esperada, reinício do daemon e reversão automática em falha).
	if o.Canal == CanalRelease {
		tag := strings.TrimSpace(o.Ref)
		if tag == "" || tag == RefPadrao {
			var errTag error
			tag, errTag = ResolverUltimaTagRelease(ctx, o.ReleaseAPIURL, RepoPlugin, nil)
			if errTag != nil {
				r.etapa("release", estadoFalha, errTag.Error())
				return r, &output.Error{Code: "upgrade_incompleto", Cause: errTag.Error(), Exit: output.ExitConflict}
			}
		}
		if !strings.HasPrefix(tag, "v") {
			msg := fmt.Sprintf("referência %q inválida para canal release (esperada tag v*)", tag)
			r.etapa("release", estadoFalha, msg)
			return r, &output.Error{Code: "upgrade_incompleto", Cause: msg, Exit: output.ExitConflict}
		}
		r.Ref = tag
		baseURL := strings.TrimSpace(o.ReleaseBaseURL)
		if baseURL == "" {
			baseURL = fmt.Sprintf("https://github.com/%s/releases/download/%s", RepoPlugin, tag)
		}
		dest := strings.TrimSpace(o.DestinoRelease)
		if dest == "" {
			home := a.Env("HOME")
			if home == "" {
				return nil, &output.Error{Code: "uso", Cause: "HOME não definido para instalar binário de release", Exit: output.ExitUsage}
			}
			dest = filepath.Join(home, ".local", "bin", "orq")
		}
		tmpDir, err := os.MkdirTemp("", "orq-release-")
		if err != nil {
			r.etapa("release", estadoFalha, err.Error())
			return r, err
		}
		defer os.RemoveAll(tmpDir)
		o.Log("baixando release %s de %s", tag, baseURL)
		novoBin, err := BaixarEValidarRelease(ctx, OpcoesRelease{BaseURL: baseURL, Versao: tag}, tmpDir)
		if err != nil {
			r.etapa("release", estadoFalha, err.Error())
			return r, &output.Error{Code: "upgrade_incompleto", Cause: err.Error(), Exit: output.ExitConflict}
		}
		versaoEsperada := strings.TrimPrefix(tag, "v")
		err = TrocarBinarioAtomico(dest, novoBin, func(bin string) error {
			out, verr := exec.CommandContext(ctx, bin, "version").CombinedOutput()
			if verr != nil {
				return fmt.Errorf("falha ao executar %s version: %w (%s)", bin, verr, strings.TrimSpace(string(out)))
			}
			saida := strings.TrimSpace(string(out))
			info, perr := interpretarSaidaVersion(saida)
			if perr != nil || info.Versao != versaoEsperada {
				return fmt.Errorf("versão divergente após troca: esperado %q exato na saída de version, obtido %q", versaoEsperada, saida)
			}
			binarioNovo := &Binario{
				Caminho: dest,
				Rotulos: []string{RotuloRelease},
				Versao:  info.Versao,
				Commit:  info.Commit,
				Schema:  info.Schema,
				API:     info.API,
			}
			if info.Commit != "" {
				r.Referencia = info.Commit
			}
			if o.ReiniciarDaemonFn != nil {
				if derr := o.ReiniciarDaemonFn(ctx, bin); derr != nil {
					return fmt.Errorf("reinício/saúde do daemon falhou após troca: %w", derr)
				}
				r.etapa("daemon", estadoOK, "reiniciado e saudável")
				return nil
			}
			// S13: o reinício real do daemon também ocorre DENTRO da troca atômica; se ele
			// falhar (etapa daemon = falhou), o erro restaura .prev no destino.
			antesDaemon := len(r.Etapas)
			a.reiniciarDaemon(ctx, r, o, []*Binario{binarioNovo})
			for _, e := range r.Etapas[antesDaemon:] {
				if e.Nome == "daemon" && e.Estado == estadoFalha {
					return fmt.Errorf("reinício/saúde do daemon falhou após troca: %s", e.Detalhe)
				}
			}
			return nil
		})
		if err != nil {
			r.etapa("release", estadoFalha, err.Error())
			return r, &output.Error{Code: "upgrade_incompleto", Cause: err.Error(), Exit: output.ExitConflict}
		}
		r.etapa("release", estadoOK, dest+" ("+tag+")")
		a.conferirServidor(ctx, r)
		r.OK = !r.falhou()
		if !r.OK {
			return r, erroIncompleto(r)
		}
		return r, nil
	}

	var instalados []string // rótulos dos que o upgrade atualizou
	// go install (pulado quando --canal plugin)
	switch {
	case o.Canal == CanalPlugin:
		r.etapa("go install", estadoPulou, "canal explícito=plugin")
	case !hoje:
		r.etapa("go install", estadoPulou, "não há orq do go install distinto do do plugin")
	default:
		o.Log("go install %s@%s", PacoteGo, o.Ref)
		if err := a.goInstall(ctx, o); err != nil {
			r.etapa("go install", estadoFalha, err.Error())
		} else {
			r.etapa("go install", estadoOK, PacoteGo+"@"+o.Ref)
			instalados = append(instalados, RotuloGoInstall)
		}
	}
	// plugin (pulado quando --canal go)
	var pluginAtual string
	switch {
	case o.Canal == CanalGo:
		r.etapa("plugin", estadoPulou, "canal explícito=go")
	case errors.Is(errPlugin, errNaoInstalado):
		r.etapa("plugin", estadoPulou, errPlugin.Error())
	case errPlugin != nil:
		r.etapa("plugin", estadoFalha, "não consegui consultar o Herdr: "+errPlugin.Error())
	default:
		o.Log("herdr plugin install %s --ref %s --yes (%s)", RepoPlugin, o.Ref, plugin)
		if err := a.instalarPlugin(ctx, o); err != nil {
			r.etapa("plugin", estadoFalha, err.Error())
		} else {
			r.etapa("plugin", estadoOK, RepoPlugin+" --ref "+o.Ref)
			instalados = append(instalados, RotuloPlugin)
			if p, perr := a.pluginRaiz(ctx); perr == nil {
				pluginAtual = p
			} else {
				pluginAtual = plugin
			}
			// Mantém o caminho estável e atualiza links do PATH (layouts antigos ou numerados)
			// antes de conferir as versões.
			estavel, atualizados, lerr := a.sincronizarLinks(ctx, plugin, pluginAtual)
			r.LinkEstavel = estavel
			r.LinksAtualizados = atualizados
			if lerr != nil {
				r.etapa("link", estadoFalha, lerr.Error())
			} else if estavel != "" {
				det := estavel + " -> " + filepath.Join(pluginAtual, "bin", "orq")
				if len(atualizados) > 0 {
					det += " (atualizados: " + strings.Join(atualizados, ", ") + ")"
				}
				r.etapa("link", estadoOK, det)
			}
		}
	}

	depoisInstalar := a.Descobrir(ctx)
	Versoes(ctx, depoisInstalar)
	for _, rot := range instalados {
		for _, b := range depoisInstalar {
			if b.tem(rot) && b.Commit != "" {
				r.Referencia = b.Commit
				break
			}
		}
		if r.Referencia != "" {
			break
		}
	}
	if len(instalados) == 0 || r.Referencia == "" {
		r.Depois = a.Conhecidos(ctx)
		return r, a.erroSemReferencia(r, len(instalados) > 0)
	}

	// Daemon: só depois de os binários estarem no lugar, e só se um deles ficou novo.
	a.reiniciarDaemon(ctx, r, o, depoisInstalar)

	// Limpeza de instalações antigas do plugin que nenhum processo vivo nem o PATH usam.
	if pluginAtual != "" {
		removidas, preservadas, cerr := a.limparInstalacoesAntigas(ctx, pluginAtual)
		r.InstalacoesRemovidas = removidas
		r.InstalacoesPreservadas = preservadas
		switch {
		case cerr != nil:
			r.Avisos = append(r.Avisos, cerr.Error())
		case len(removidas) > 0 || len(preservadas) > 0:
			var partes []string
			if len(removidas) > 0 {
				partes = append(partes, fmt.Sprintf("%d removida(s)", len(removidas)))
			}
			if len(preservadas) > 0 {
				partes = append(partes, fmt.Sprintf("%d preservada(s) em uso", len(preservadas)))
			}
			r.etapa("limpeza", estadoOK, strings.Join(partes, ", "))
		}
	}

	// Conferência final, com tudo o que existe agora.
	r.Depois = a.Conhecidos(ctx)
	a.conferirServidor(ctx, r)
	for _, b := range r.Depois {
		if motivo := a.atraso(b, r); motivo != "" {
			r.Atrasados = append(r.Atrasados, Atraso{Quem: nome(b), Motivo: motivo})
		}
	}
	r.TUIs = tuisAbertos(r.Referencia)
	r.OK = len(r.Atrasados) == 0 && !r.falhou()
	if r.OK {
		return r, nil
	}
	return r, erroIncompleto(r)
}

func temRotulo(bs []*Binario, rot string) bool {
	for _, b := range bs {
		if b.tem(rot) {
			return true
		}
	}
	return false
}

func nome(b *Binario) string {
	n := strings.Join(b.Rotulos, " + ")
	if b.tem(RotuloDaemon) {
		return "daemon (pid " + b.PID + ")"
	}
	return n + " (" + b.Caminho + ")"
}

// conferirServidor pergunta a versão ao orq servidor do ambiente. O upgrade não o reinicia: diz
// quando ele ficou para trás ou não respondeu.
func (a Ambiente) conferirServidor(ctx context.Context, r *Resultado) {
	url := strings.TrimSpace(a.Env(api.VarServidor))
	if url == "" {
		r.Avisos = append(r.Avisos, api.VarServidor+" não está definida: os comandos e o daemon precisam de um orq servidor")
		return
	}
	// unix: sem caminho é o socket padrão do orq servidor.
	if url == "unix:" {
		p, err := web.SocketPadrao(a.Env)
		if err != nil {
			r.Avisos = append(r.Avisos, "não conferi o orq servidor: "+output.AsError(err).Cause)
			return
		}
		url = "unix:" + p
	}
	c, err := credencial.Cliente(a.Env, url, api.Opcoes{Prazo: 10 * time.Second})
	if err != nil {
		r.Avisos = append(r.Avisos, output.AsError(err).Cause)
		return
	}
	defer func() { _ = c.Close() }()
	i, err := c.Info(ctx)
	if err != nil {
		r.Avisos = append(r.Avisos, "não conferi o orq servidor: "+output.AsError(err).Cause)
		return
	}
	r.Servidor = &i
	if i.Commit != "" && !MesmoCommit(i.Commit, r.Referencia) {
		r.Avisos = append(r.Avisos, fmt.Sprintf("o orq servidor em %s está em %s (versão %s) e a referência é %s: o upgrade não o reinicia; atualize-o e reinicie-o", i.URL, abrev(i.Commit), i.Versao, abrev(r.Referencia)))
	}
}

// atraso diz por que b não está na versão de referência; "" quando está.
func (a Ambiente) atraso(b *Binario, r *Resultado) string {
	switch {
	case b.Erro != "":
		return "não respondeu a `version`: " + b.Erro
	case b.Commit == "":
		return fmt.Sprintf("versão %q não diz o commit, então não dá para conferir", b.Versao)
	case MesmoCommit(b.Commit, r.Referencia):
		return ""
	}
	m := fmt.Sprintf("está em %s (versão %s) e a referência é %s", abrev(b.Commit), b.Versao, abrev(r.Referencia))
	if r.Servidor != nil && r.Servidor.API > 0 {
		switch {
		case b.API == 0:
			m += "; é anterior à API: abre o banco direto e não fala com o orq servidor"
		case !r.Servidor.AceitaAPI(b.API):
			if r.Servidor.APIMin > 0 {
				m += fmt.Sprintf("; fala a API %d, fora da faixa aceita pelo orq servidor (v%d–v%d)", b.API, r.Servidor.APIMin, r.Servidor.API)
			} else {
				m += fmt.Sprintf("; fala a API %d e o orq servidor, a %d", b.API, r.Servidor.API)
			}
		case b.API < r.Servidor.API:
			m += fmt.Sprintf("; fala a API %d (compatível com o orq servidor v%d, atualização recomendada)", b.API, r.Servidor.API)
		}
	}
	if !b.tem(RotuloDaemon) && !b.tem(RotuloGoInstall) && !b.tem(RotuloPlugin) {
		m += "; não é o orq do go install nem o do plugin, então o upgrade não o atualiza: troque-o à mão"
	}
	return m
}

func abrev(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func (a Ambiente) goInstall(ctx context.Context, o Opcoes) error {
	bin, err := a.goBin()
	if err != nil {
		return fmt.Errorf("go não encontrado: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, o.TempoInstalacao)
	defer cancel()
	// Fora de qualquer módulo: o go install com @versão ignora o go.mod do diretório atual.
	saida, err := rodarEm(ctx, os.TempDir(), nil, bin, "install", PacoteGo+"@"+o.Ref)
	if err != nil {
		return fmt.Errorf("go install %s@%s falhou: %v: %s", PacoteGo, o.Ref, err, resumo(saida))
	}
	return nil
}

func (a Ambiente) instalarPlugin(ctx context.Context, o Opcoes) error {
	f := a.ferramentas()
	f.Timeout = o.TempoInstalacao
	if _, err := f.Rodar(ctx, "herdr", "plugin", "install", RepoPlugin, "--ref", o.Ref, "--yes"); err != nil {
		return fmt.Errorf("herdr plugin install %s --ref %s --yes falhou: %v", RepoPlugin, o.Ref, err)
	}
	return nil
}

// reiniciarDaemon troca o daemon pelo da versão nova: para o antigo, espera a trava soltar e
// sobe o novo. Se nenhum binário novo sobe, volta ao que rodava antes; o daemon só fica parado
// se nem isso for possível, e a etapa diz.
func (a Ambiente) reiniciarDaemon(ctx context.Context, r *Resultado, o Opcoes, bs []*Binario) {
	const nomeEtapa = "daemon"
	velho := a.Daemon()
	if velho != nil {
		Versoes(ctx, []*Binario{velho})
		if velho.Erro == "" && MesmoCommit(velho.Commit, r.Referencia) {
			r.etapa(nomeEtapa, estadoPulou, "o daemon (pid "+velho.PID+") já roda a versão "+abrev(r.Referencia))
			return
		}
	}
	var (
		args   []string
		env    []string
		backup string
	)
	if velho != nil {
		args = argsDoDaemon(velho.PID)
		env = ambienteDoProcesso(velho.PID)
		backup = filepath.Join(a.Dir, "upgrade", "orq-anterior")
		if err := copiarExecutavel(velho.Caminho, backup); err != nil {
			backup = ""
			r.Avisos = append(r.Avisos, "não guardei cópia do daemon antigo para voltar atrás: "+err.Error())
		}
		defer os.RemoveAll(filepath.Join(a.Dir, "upgrade"))
		o.Log("parando o daemon antigo (pid %s)", velho.PID)
		if err := a.parar(ctx, velho.PID, o.EsperaParada); err != nil {
			r.etapa(nomeEtapa, estadoFalha, "o daemon antigo segue rodando, sem a versão nova: "+err.Error())
			return
		}
	}
	if env == nil {
		env = os.Environ()
	} else {
		env = comServidor(env, a.Env(api.VarServidor))
	}
	// Candidatos: os binários que ficaram na versão nova, o do plugin primeiro (é o que o
	// startup do Herdr usa), e por último o que rodava antes.
	var candidatos []string
	vistos := map[*Binario]bool{}
	for _, rot := range []string{RotuloRelease, RotuloPlugin, RotuloGoInstall, RotuloPATH} {
		for _, b := range bs {
			if b.tem(rot) && !vistos[b] && b.Erro == "" && MesmoCommit(b.Commit, r.Referencia) {
				vistos[b] = true
				candidatos = append(candidatos, b.Caminho)
			}
		}
	}
	var falhas []string
	for _, c := range candidatos {
		o.Log("subindo o daemon novo com %s", c)
		pid, err := a.subir(ctx, c, env, args)
		if err == nil {
			r.etapa(nomeEtapa, estadoOK, fmt.Sprintf("daemon novo, pid %s, de %s", pid, c))
			return
		}
		falhas = append(falhas, err.Error())
	}
	if backup != "" {
		o.Log("o daemon novo não subiu; voltando ao anterior")
		if pid, err := a.subir(ctx, backup, env, args); err == nil {
			r.etapa(nomeEtapa, estadoFalha, fmt.Sprintf("o daemon novo não subiu (%s); voltei ao daemon anterior (pid %s, versão %s)", strings.Join(falhas, "; "), pid, abrev(velho.Commit)))
			return
		} else {
			falhas = append(falhas, "daemon anterior: "+err.Error())
		}
	}
	r.etapa(nomeEtapa, estadoFalha, "daemon PARADO: nenhum candidato subiu ("+strings.Join(falhas, "; ")+"); suba com `orq daemon --detach`")
}

// comServidor acrescenta o endereço do servidor ao ambiente repetido do daemon antigo quando ele
// não o tem (o daemon anterior à API).
func comServidor(env []string, url string) []string {
	if url == "" || slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, api.VarServidor+"=") }) {
		return env
	}
	return append(env, api.VarServidor+"="+url)
}

func (a Ambiente) erroSemReferencia(r *Resultado, instalou bool) error {
	cause := "nenhum binário foi atualizado"
	for _, e := range r.Etapas {
		if e.Estado != estadoOK {
			cause += "; " + e.Nome + " " + e.Estado + ": " + e.Detalhe
		}
	}
	if instalou {
		cause = "o upgrade instalou, mas nenhum binário atualizado informa o commit, então não dá para conferir as versões"
	}
	rec := "o daemon não foi tocado e segue rodando; corrija o que está acima e rode `orq upgrade` de novo"
	return &output.Error{Code: "upgrade_incompleto", Cause: cause, Recovery: rec, Exit: output.ExitConflict}
}

func erroIncompleto(r *Resultado) error {
	var partes []string
	for _, e := range r.Etapas {
		if e.Estado == estadoFalha {
			partes = append(partes, e.Nome+": "+e.Detalhe)
		}
	}
	for _, at := range r.Atrasados {
		partes = append(partes, "ficou para trás: "+at.Quem+": "+at.Motivo)
	}
	return &output.Error{
		Code:     "upgrade_incompleto",
		Cause:    strings.Join(partes, "; "),
		Recovery: "corrija o que está acima e rode `orq upgrade` de novo: ele só repete o que falta (o daemon que já roda a versão nova não é reiniciado)",
		Exit:     output.ExitConflict,
	}
}
