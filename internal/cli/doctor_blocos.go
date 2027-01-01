package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
)

// Requisitos mínimos verificados pelo orq plugin doctor.
const (
	MinHerdrVersion = "0.9.3" // alinhado ao herdr-plugin.toml
	MinGoVersion    = "1.27"  // alinhado ao go.mod
	MinNodeVersion  = "24"    // alinhado a internal/web/frontend/.nvmrc
	githubAPIPadrao = "https://api.github.com"
)

// Problema resume um item em erro ou aviso no formato padrão de erro do orq (code, cause, recovery).
type Problema struct {
	Bloco    string `json:"bloco"`
	Item     string `json:"item"`
	Estado   string `json:"estado"`
	Code     string `json:"code"`
	Cause    string `json:"cause"`
	Recovery string `json:"recovery,omitempty"`
}

// InfoDaemonDoctor traz os dados de saúde do daemon em execução.
type InfoDaemonDoctor struct {
	Ativo         bool     `json:"ativo"`
	PID           string   `json:"pid,omitempty"`
	Binario       string   `json:"binario,omitempty"`
	Versao        string   `json:"versao,omitempty"`
	Commit        string   `json:"commit,omitempty"`
	Uptime        string   `json:"uptime,omitempty"`
	UltimoCiclo   string   `json:"ultimo_ciclo,omitempty"`
	ErrosRecentes []string `json:"erros_recentes,omitempty"`
}

// BlocoSaude agrupa as verificações de saúde da instalação.
type BlocoSaude struct {
	OK     bool             `json:"ok"`
	Daemon InfoDaemonDoctor `json:"daemon"`
	Itens  []Item           `json:"itens"`
}

// InfoRemoto é a referência mais recente no repositório BasisTI/orq.
type InfoRemoto struct {
	Repositorio string `json:"repositorio"`
	Branch      string `json:"branch"`
	Commit      string `json:"commit"`
	Versao      string `json:"versao,omitempty"`
}

// BlocoVersoes compara os binários locais do orq entre si e contra o main do BasisTI/orq.
type BlocoVersoes struct {
	Binarios              []*upgrade.Binario `json:"binarios"`
	Remoto                *InfoRemoto        `json:"remoto,omitempty"`
	ConsultaOK            bool               `json:"consulta_ok"`
	ErroConsulta          string             `json:"erro_consulta,omitempty"`
	AtualizacaoDisponivel bool               `json:"atualizacao_disponivel"`
	CommitsAtras          int                `json:"commits_atras,omitempty"`
	ComandoAtualizar      string             `json:"comando_atualizar,omitempty"`
	Itens                 []Item             `json:"itens"`
}

// Dependencia descreve uma dependência obrigatória ou opcional do orq.
type Dependencia struct {
	Nome         string        `json:"nome"`
	Obrigatoria  bool          `json:"obrigatoria"`
	Estado       string        `json:"estado"` // ok, aviso, erro
	Caminho      string        `json:"caminho,omitempty"`
	Origem       string        `json:"origem,omitempty"`
	Versao       string        `json:"versao,omitempty"`
	Minima       string        `json:"minima,omitempty"`
	Efeito       string        `json:"efeito,omitempty"`
	ComoInstalar string        `json:"como_instalar,omitempty"`
	Erro         *output.Error `json:"erro,omitempty"`
}

// BlocoDependencias separa as dependências obrigatórias das opcionais.
type BlocoDependencias struct {
	OK           bool          `json:"ok"`
	Obrigatorias []Dependencia `json:"obrigatorias"`
	Opcionais    []Dependencia `json:"opcionais"`
	Itens        []Item        `json:"itens"`
}

var reSemver = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

func extrairVersao(s string) string {
	return reSemver.FindString(s)
}

// compararVersao compara duas versões numéricas no formato X.Y[.Z].
// Retorna -1 se atual < minima, 0 se igual, 1 se atual > minima.
func compararVersao(atual, minima string) int {
	pa := parsePartesVersao(atual)
	pm := parsePartesVersao(minima)
	for i := 0; i < 3; i++ {
		if pa[i] < pm[i] {
			return -1
		}
		if pa[i] > pm[i] {
			return 1
		}
	}
	return 0
}

func parsePartesVersao(v string) [3]int {
	var p [3]int
	for i, s := range strings.Split(v, ".") {
		if i >= 3 {
			break
		}
		n, _ := strconv.Atoi(s)
		p[i] = n
	}
	return p
}

func rodarVersao(ctx context.Context, bin string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return extrairVersao(string(out))
}

func formatarUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	horas := int(d.Hours())
	mins := int(d.Minutes()) % 60
	if horas < 24 {
		return fmt.Sprintf("%dh%02dm", horas, mins)
	}
	dias := horas / 24
	horas = horas % 24
	return fmt.Sprintf("%dd%dh%02dm", dias, horas, mins)
}

// lerLogDaemon extrai o último registro e até 5 erros recentes de daemon.log sem expor segredos.
func lerLogDaemon(dir string) (ultimo string, errosRecentes []string) {
	p := filepath.Join(dir, ArquivoLogDaemon)
	f, err := os.Open(p)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 32*1024 {
		_, _ = f.Seek(st.Size()-32*1024, io.SeekStart)
	}
	var linhas []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l != "" {
			linhas = append(linhas, l)
		}
	}
	if len(linhas) == 0 {
		return "", nil
	}
	ultimo = sanitizarLinhaLog(linhas[len(linhas)-1])
	for i := len(linhas) - 1; i >= 0 && len(errosRecentes) < 5; i-- {
		low := strings.ToLower(linhas[i])
		if strings.Contains(low, "erro") || strings.Contains(low, "falha") || strings.Contains(low, "suspens") {
			errosRecentes = append(errosRecentes, sanitizarLinhaLog(linhas[i]))
		}
	}
	return ultimo, errosRecentes
}

// sanitizarLinhaLog evita que qualquer token/segredo apareça no relatório do doctor.
var reSegredoLog = regexp.MustCompile(`(?i)(bearer\s+\S+|token[=:\s]+\S+|password[=:\s]+\S+|secret[=:\s]+\S+)`)

func sanitizarLinhaLog(l string) string {
	l = reSegredoLog.ReplaceAllString(l, "[redigido]")
	if r := []rune(l); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return l
}

// sanitizarURL remove credenciais (userinfo), query e fragmento de uma URL antes de mostrá-la
// em texto ou JSON. Se a URL não puder ser analisada ou for malformada (ex.: sem autoridade
// `//`, com Opaque preenchido ou Host vazio), não repete o valor bruto.
func sanitizarURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Opaque != "" || u.Host == "" {
		return "(URL inválida)"
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

// testarURL faz uma sondagem HTTP rápida (sem seguir redirects) para conferir se uma URL responde.
func testarURL(ctx context.Context, rawURL string) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cli := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	return resp.StatusCode, nil
}

// doctorSocketsEURLs confere o socket do Herdr e as URLs web e pública, quando configuradas.
func (a *App) doctorSocketsEURLs(ctx context.Context, add func(nome, estado, detalhe string, e *output.Error)) {
	sock := enriquecer.CaminhoSocket(a.Env)
	if sock != "" {
		var d net.Dialer
		d.Timeout = 2 * time.Second
		conn, err := d.DialContext(ctx, "unix", sock)
		if err != nil {
			add("socket herdr", "aviso", fmt.Sprintf("%s não responde (%v)", sock, err), &output.Error{
				Code:     "socket_herdr_indisponivel",
				Cause:    fmt.Sprintf("socket do Herdr em %s não responde", sock),
				Recovery: "inicie o Herdr ou confira HERDR_SOCKET_PATH",
			})
		} else {
			_ = conn.Close()
			add("socket herdr", "ok", sock+" respondendo", nil)
		}
	}
	if webURL := strings.TrimSpace(a.Env("ORQ_WEB_URL")); webURL != "" {
		webSegura := sanitizarURL(webURL)
		st, err := testarURL(ctx, webURL)
		if err != nil || st >= 500 {
			causa := fmt.Sprintf("ORQ_WEB_URL (%s) não responde", webSegura)
			if err == nil {
				causa = fmt.Sprintf("ORQ_WEB_URL (%s) respondeu HTTP %d", webSegura, st)
			}
			add("url web", "aviso", causa, &output.Error{
				Code:     "web_indisponivel",
				Cause:    causa,
				Recovery: "confira se o orq servidor e o proxy de ORQ_WEB_URL estão no ar",
			})
		} else {
			add("url web", "ok", fmt.Sprintf("%s respondendo (HTTP %d)", webSegura, st), nil)
		}
	}
	if pubURL := strings.TrimSpace(a.Env("ORQ_WEB_PUBLICO_URL")); pubURL != "" {
		pubSegura := sanitizarURL(pubURL)
		alvo := pubURL
		if u, uerr := url.Parse(pubURL); uerr == nil && u.Scheme != "" && u.Host != "" && u.Opaque == "" {
			u.Path = strings.TrimRight(u.Path, "/") + "/s/orq-doctor-check"
			alvo = u.String()
		}
		st, err := testarURL(ctx, alvo)
		if err != nil || st >= 500 {
			causa := fmt.Sprintf("ORQ_WEB_PUBLICO_URL (%s) não responde", pubSegura)
			if err == nil {
				causa = fmt.Sprintf("ORQ_WEB_PUBLICO_URL (%s) respondeu HTTP %d", pubSegura, st)
			}
			add("url publica", "aviso", causa, &output.Error{
				Code:     "web_publico_indisponivel",
				Cause:    causa,
				Recovery: "confira o proxy reverso de ORQ_WEB_PUBLICO_URL apontando para o orq servidor",
			})
		} else {
			add("url publica", "ok", fmt.Sprintf("%s respondendo (HTTP %d)", pubSegura, st), nil)
		}
	}
}

// doctorTokens confere se os tokens configurados nas CLIs de forja (gh, glab) e Taiga são válidos,
// sem jamais imprimir o valor de nenhum token.
func (a *App) doctorTokens(ctx context.Context, f enriquecer.Ferramentas, add func(nome, estado, detalhe string, e *output.Error)) {
	fAuth := f
	fAuth.Timeout = 5 * time.Second

	if _, err := fAuth.Resolver("gh"); err == nil {
		if _, err := fAuth.Rodar(ctx, "gh", "auth", "status"); err != nil {
			add("token gh", "aviso", "não autenticado no GitHub", &output.Error{
				Code:     "gh_nao_autenticado",
				Cause:    "credencial do GitHub (gh) ausente ou inválida",
				Recovery: "gh auth login",
			})
		} else {
			add("token gh", "ok", "credencial do GitHub válida", nil)
		}
	}
	if _, err := fAuth.Resolver("glab"); err == nil {
		if _, err := fAuth.Rodar(ctx, "glab", "auth", "status"); err != nil {
			add("token glab", "aviso", "não autenticado no GitLab", &output.Error{
				Code:     "glab_nao_autenticado",
				Cause:    "credencial do GitLab (glab) ausente ou inválida",
				Recovery: "glab auth login",
			})
		} else {
			add("token glab", "ok", "credencial do GitLab válida", nil)
		}
	}
	if _, err := fAuth.Resolver("taiga"); err == nil {
		if _, err := fAuth.Rodar(ctx, "taiga", "auth", "status", "--output", "json"); err != nil {
			add("token taiga", "aviso", "não autenticado no Taiga", &output.Error{
				Code:     "taiga_nao_autenticado",
				Cause:    "credencial do Taiga ausente ou sessão expirada",
				Recovery: "taiga auth login",
			})
		} else {
			add("token taiga", "ok", "credencial do Taiga válida", nil)
		}
	}
}

// doctorVersoes confere todos os binários locais do orq e os compara contra o main do BasisTI/orq.
// Sem rede, avisa que não conseguiu consultar sem falhar o comando.
func (a *App) doctorVersoes(ctx context.Context, dir string) BlocoVersoes {
	amb := upgrade.Ambiente{Env: a.Env, Dir: dir, ProcRaiz: a.procRaiz}
	bs := amb.Conhecidos(ctx)
	bloco := BlocoVersoes{Binarios: bs, Itens: []Item{}}
	add := func(nome, estado, detalhe string, e *output.Error) {
		bloco.Itens = append(bloco.Itens, Item{Bloco: "versoes", Nome: nome, Estado: estado, Detalhe: detalhe, Erro: e})
	}

	var refCommit string
	var commitsDistintos []string
	for _, b := range bs {
		quem := strings.Join(b.Rotulos, " + ")
		if b.PID != "" {
			quem += " (pid " + b.PID + ")"
		}
		if b.Erro != "" {
			add("versao "+quem, "aviso", b.Erro, &output.Error{
				Code:     "versao_binario_erro",
				Cause:    fmt.Sprintf("não consegui ler a versão de %s (%s)", quem, b.Caminho),
				Recovery: "orq upgrade",
			})
			continue
		}
		det := fmt.Sprintf("orq %s", b.Versao)
		if c := commitCurto(b.Commit); c != "" && !versaoEhCommit(b.Versao, b.Commit) {
			det += " (" + c + ")"
		}
		if b.API > 0 {
			det += fmt.Sprintf(" · api v%d", b.API)
		}
		det += " — " + b.Caminho
		add("versao "+quem, "ok", det, nil)
		if b.Commit != "" {
			if refCommit == "" || b.Rotulos[0] == upgrade.RotuloPlugin {
				refCommit = b.Commit
			}
			novo := true
			for _, c := range commitsDistintos {
				if upgrade.MesmoCommit(c, b.Commit) {
					novo = false
					break
				}
			}
			if novo {
				commitsDistintos = append(commitsDistintos, b.Commit)
			}
		}
	}
	if len(commitsDistintos) > 1 {
		add("alinhamento versoes", "aviso", "binários do orq em commits diferentes", &output.Error{
			Code:     "versoes_divergentes",
			Cause:    "os binários do orq desta máquina não estão no mesmo commit",
			Recovery: "orq upgrade",
		})
	}

	// Consulta ao main do BasisTI/orq (nunca falha o comando quando sem rede).
	base := a.githubAPIURL
	if base == "" {
		base = strings.TrimSpace(a.Env("ORQ_DOCTOR_GITHUB_API"))
	}
	if base == "" {
		base = githubAPIPadrao
	}
	remoto, statusCmp, atras, err := consultarMainRemoto(ctx, base, refCommit)
	if err != nil {
		bloco.ConsultaOK = false
		bloco.ErroConsulta = err.Error()
		add("versao remota", "aviso", "não consegui consultar main de BasisTI/orq: "+err.Error(), &output.Error{
			Code:     "versao_remota_indisponivel",
			Cause:    "não foi possível consultar a versão remota em BasisTI/orq (sem rede ou API indisponível)",
			Recovery: "tente novamente com acesso à rede ou rode `orq upgrade` quando online",
		})
		return bloco
	}
	bloco.ConsultaOK = true
	bloco.Remoto = remoto
	if refCommit != "" && (upgrade.MesmoCommit(refCommit, remoto.Commit) || statusCmp == "identical") {
		add("versao remota", "ok", fmt.Sprintf("em dia com main de BasisTI/orq (%s, %s)", remoto.Versao, commitCurto(remoto.Commit)), nil)
		return bloco
	}
	if statusCmp == "behind" && atras == 0 {
		add("versao remota", "ok", fmt.Sprintf("à frente de main de BasisTI/orq (%s, %s); nenhuma atualização necessária", remoto.Versao, commitCurto(remoto.Commit)), nil)
		return bloco
	}
	bloco.AtualizacaoDisponivel = true
	bloco.CommitsAtras = atras
	bloco.ComandoAtualizar = "orq upgrade"
	msg := fmt.Sprintf("versão nova disponível no main de BasisTI/orq (%s, %s)", remoto.Versao, commitCurto(remoto.Commit))
	if atras > 0 {
		msg = fmt.Sprintf("há versão nova no main de BasisTI/orq (%s, %s; %d commit(s) atrás)", remoto.Versao, commitCurto(remoto.Commit), atras)
	}
	add("versao remota", "aviso", msg+"; atualize com `orq upgrade`", &output.Error{
		Code:     "atualizacao_disponivel",
		Cause:    msg,
		Recovery: "orq upgrade",
	})
	return bloco
}

func consultarMainRemoto(ctx context.Context, baseURL, commitLocal string) (*InfoRemoto, string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cli := &http.Client{Timeout: 4 * time.Second}
	baseURL = strings.TrimRight(baseURL, "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/repos/BasisTI/orq/commits/main", nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "orq-doctor")
	resp, err := cli.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil || payload.SHA == "" {
		return nil, "", 0, fmt.Errorf("resposta inválida da API do GitHub")
	}
	versao := ""
	if calver, ok := calverDeRFC3339(payload.Commit.Committer.Date); ok {
		versao = calver
	}
	remoto := &InfoRemoto{
		Repositorio: "BasisTI/orq",
		Branch:      "main",
		Commit:      payload.SHA,
		Versao:      versao,
	}
	if commitLocal == "" || upgrade.MesmoCommit(commitLocal, payload.SHA) {
		return remoto, "identical", 0, nil
	}
	// Consulta quantos commits atrás está o binário local.
	creq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/repos/BasisTI/orq/compare/"+commitLocal+"...main", nil)
	if err != nil {
		return remoto, "", 0, nil
	}
	creq.Header.Set("Accept", "application/vnd.github+json")
	creq.Header.Set("User-Agent", "orq-doctor")
	cresp, err := cli.Do(creq)
	if err != nil {
		return remoto, "", 0, nil
	}
	defer cresp.Body.Close()
	if cresp.StatusCode != http.StatusOK {
		return remoto, "", 0, nil
	}
	var cmp struct {
		Status  string `json:"status"`
		AheadBy int    `json:"ahead_by"`
	}
	if err := json.NewDecoder(io.LimitReader(cresp.Body, 1<<20)).Decode(&cmp); err == nil {
		return remoto, cmp.Status, cmp.AheadBy, nil
	}
	return remoto, "", 0, nil
}

// doctorDependencias monta a lista separada de dependências obrigatórias e opcionais.
func (a *App) doctorDependencias(ctx context.Context, f enriquecer.Ferramentas) BlocoDependencias {
	bloco := BlocoDependencias{OK: true, Obrigatorias: []Dependencia{}, Opcionais: []Dependencia{}, Itens: []Item{}}

	registrar := func(dep Dependencia) {
		if dep.Obrigatoria {
			bloco.Obrigatorias = append(bloco.Obrigatorias, dep)
			if dep.Estado == "erro" {
				bloco.OK = false
			}
		} else {
			bloco.Opcionais = append(bloco.Opcionais, dep)
		}
		det := dep.Caminho
		if dep.Versao != "" {
			if det != "" {
				det += " (v" + dep.Versao
				if dep.Minima != "" {
					det += ", mín. " + dep.Minima
				}
				det += ")"
			} else {
				det = "v" + dep.Versao
			}
		} else if dep.Minima != "" && det != "" {
			det += " (mín. " + dep.Minima + ")"
		}
		if dep.Estado != "ok" && dep.Erro != nil {
			det = dep.Erro.Cause
			if dep.Efeito != "" {
				det += " — sem ele: " + dep.Efeito
			}
		}
		bloco.Itens = append(bloco.Itens, Item{
			Bloco:   "dependencias",
			Nome:    "dep " + dep.Nome,
			Estado:  dep.Estado,
			Detalhe: det,
			Origem:  dep.Origem,
			Erro:    dep.Erro,
		})
	}

	checarBin := func(nome string, obrig bool, minima, efeito, comoInstalar string, argsVersao ...string) {
		dep := Dependencia{
			Nome:         nome,
			Obrigatoria:  obrig,
			Minima:       minima,
			Efeito:       efeito,
			ComoInstalar: comoInstalar,
		}
		r, err := f.Resolver(nome)
		if err != nil {
			if obrig {
				dep.Estado = "erro"
				dep.Erro = &output.Error{
					Code:     "dependencia_ausente",
					Cause:    fmt.Sprintf("dependência obrigatória %q não encontrada", nome),
					Recovery: comoInstalar,
				}
			} else {
				dep.Estado = "aviso"
				dep.Erro = &output.Error{
					Code:     "dependencia_opcional_ausente",
					Cause:    fmt.Sprintf("dependência opcional %q não encontrada (%s)", nome, efeito),
					Recovery: comoInstalar,
				}
			}
			registrar(dep)
			return
		}
		dep.Caminho = r.Caminho
		dep.Origem = r.Origem
		if len(argsVersao) > 0 {
			dep.Versao = rodarVersao(ctx, r.Caminho, argsVersao...)
		}
		if minima != "" && dep.Versao != "" && compararVersao(dep.Versao, minima) < 0 {
			if obrig {
				dep.Estado = "erro"
				dep.Erro = &output.Error{
					Code:     nome + "_desatualizado",
					Cause:    fmt.Sprintf("%s %s abaixo do mínimo exigido (%s)", nome, dep.Versao, minima),
					Recovery: comoInstalar,
				}
			} else {
				dep.Estado = "aviso"
				dep.Erro = &output.Error{
					Code:     nome + "_desatualizado",
					Cause:    fmt.Sprintf("%s %s abaixo do recomendado (%s)", nome, dep.Versao, minima),
					Recovery: comoInstalar,
				}
			}
			registrar(dep)
			return
		}
		dep.Estado = "ok"
		registrar(dep)
	}

	// Obrigatórias
	obrigLegado := !ehPerfilDesktop(a.Env)
	checarBin("herdr", obrigLegado, MinHerdrVersion, "opcional no perfil Herdr Desktop (herdr-core)", "instale/atualize o Herdr >= "+MinHerdrVersion+" (https://github.com/ogulcancelik/herdr)", "--version")
	checarBin("go", obrigLegado, MinGoVersion, "opcional quando instalado por GitHub Release", "instale Go >= "+MinGoVersion+" (https://go.dev/dl/) ou defina ORQ_GO_BIN", "version")
	checarBin("git", true, "", "", "instale o git pelo gerenciador de pacotes do sistema", "--version")

	// Opcionais (ferramentas CLI)
	checarBin("gh", false, "", "MRs/PRs e specs no GitHub não são consultados", "instale o GitHub CLI (https://cli.github.com/) e rode `gh auth login`", "--version")
	checarBin("glab", false, "", "MRs e specs no GitLab não são consultados", "instale o GitLab CLI (https://gitlab.com/gitlab-org/cli) e rode `glab auth login`", "--version")
	checarBin("taiga", false, "", "status das US no Taiga não é consultado", "instale a CLI taiga e rode `taiga auth login`", "--version")
	checarBin("docker", false, "", "limpeza automática de recursos Docker e Postgres local indisponíveis", "instale o Docker Engine", "--version")

	// Opcional: skills do catálogo (npx skills)
	a.checarNpxSkills(ctx, f, registrar)

	// Opcional: Node/npm (somente desenvolvimento do frontend)
	a.checarNodeNpm(ctx, f, registrar)

	// Opcional: proxy reverso do link público da spec (ORQ_WEB_PUBLICO / ORQ_WEB_PUBLICO_URL)
	a.checarProxyPublico(registrar)

	return bloco
}

func (a *App) resolverDoPATHOuDirs(f enriquecer.Ferramentas, nome string) (string, string) {
	if p := f.Diretorios(nome); len(p) > 0 {
		for _, d := range p {
			cand := filepath.Join(d, nome)
			if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
				return cand, enriquecer.OrigemDiretorio
			}
		}
	}
	for _, d := range filepath.SplitList(a.Env("PATH")) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		cand := filepath.Join(d, nome)
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return cand, "PATH"
		}
	}
	return "", ""
}

func (a *App) checarNpxSkills(ctx context.Context, f enriquecer.Ferramentas, registrar func(Dependencia)) {
	dep := Dependencia{
		Nome:         "npx skills",
		Obrigatoria:  false,
		Efeito:       "atualização das skills do catálogo (`npx skills`) fica indisponível",
		ComoInstalar: "instale Node.js/npm e rode `npx skills update`",
	}
	caminho, origem := a.resolverDoPATHOuDirs(f, "npx")
	if caminho == "" {
		dep.Estado = "aviso"
		dep.Erro = &output.Error{
			Code:     "dependencia_opcional_ausente",
			Cause:    "npx não encontrado (" + dep.Efeito + ")",
			Recovery: dep.ComoInstalar,
		}
		registrar(dep)
		return
	}
	dep.Caminho = caminho
	dep.Origem = origem
	dep.Versao = rodarVersao(ctx, caminho, "--version")
	home := a.Env("HOME")
	skillsDir := ""
	if home != "" {
		skillsDir = filepath.Join(home, ".agents", "skills")
	}
	if skillsDir != "" {
		if entries, err := os.ReadDir(skillsDir); err != nil || len(entries) == 0 {
			dep.Estado = "aviso"
			dep.Erro = &output.Error{
				Code:     "skills_ausentes",
				Cause:    "nenhuma skill encontrada em " + skillsDir,
				Recovery: "rode `npx skills` para instalar/atualizar as skills do catálogo",
			}
			registrar(dep)
			return
		}
	}
	dep.Estado = "ok"
	registrar(dep)
}

func (a *App) checarNodeNpm(ctx context.Context, f enriquecer.Ferramentas, registrar func(Dependencia)) {
	dep := Dependencia{
		Nome:         "node/npm",
		Obrigatoria:  false,
		Minima:       MinNodeVersion,
		Efeito:       "build do frontend web (somente para desenvolvimento; não é necessário para usar o orq)",
		ComoInstalar: "instale Node.js " + MinNodeVersion + " (veja internal/web/frontend/.nvmrc)",
	}
	nodeBin, origem := a.resolverDoPATHOuDirs(f, "node")
	npmBin, _ := a.resolverDoPATHOuDirs(f, "npm")
	if nodeBin == "" || npmBin == "" {
		dep.Estado = "aviso"
		dep.Erro = &output.Error{
			Code:     "dependencia_opcional_ausente",
			Cause:    "node/npm não encontrado (" + dep.Efeito + ")",
			Recovery: dep.ComoInstalar,
		}
		registrar(dep)
		return
	}
	dep.Caminho = nodeBin
	dep.Origem = origem
	dep.Versao = rodarVersao(ctx, nodeBin, "--version")
	if dep.Versao != "" && compararVersao(dep.Versao, MinNodeVersion) < 0 {
		dep.Estado = "aviso"
		dep.Erro = &output.Error{
			Code:     "node_desatualizado",
			Cause:    fmt.Sprintf("node %s abaixo da versão %s usada no build do frontend", dep.Versao, MinNodeVersion),
			Recovery: dep.ComoInstalar,
		}
		registrar(dep)
		return
	}
	dep.Estado = "ok"
	registrar(dep)
}

func (a *App) checarProxyPublico(registrar func(Dependencia)) {
	dep := Dependencia{
		Nome:         "proxy publico",
		Obrigatoria:  false,
		Efeito:       "geração e abertura de links públicos de specs (`orq spec link gerar`) ficam indisponíveis",
		ComoInstalar: "configure o proxy reverso e defina ORQ_WEB_PUBLICO_URL=https://<host-publico> no orq.env",
	}
	pubURL := strings.TrimSpace(a.Env("ORQ_WEB_PUBLICO_URL"))
	antigo := strings.TrimSpace(a.Env("ORQ_WEB_PUBLICO"))
	if pubURL != "" {
		dep.Estado = "ok"
		dep.Caminho = sanitizarURL(pubURL)
		if a.origemVar("ORQ_WEB_PUBLICO_URL") != "" {
			dep.Origem = enriquecer.OrigemOrqEnv
		} else {
			dep.Origem = enriquecer.OrigemVariavel
		}
		registrar(dep)
		return
	}
	dep.Estado = "aviso"
	causa := "ORQ_WEB_PUBLICO_URL não está definida (" + dep.Efeito + ")"
	if antigo != "" {
		causa = "ORQ_WEB_PUBLICO é obsoleta; defina ORQ_WEB_PUBLICO_URL para o proxy público da spec"
	}
	dep.Erro = &output.Error{
		Code:     "proxy_publico_ausente",
		Cause:    causa,
		Recovery: dep.ComoInstalar,
	}
	registrar(dep)
}

// erroDoctor monta o erro devolvido quando orq plugin doctor encontra falhas obrigatórias ou de saúde.
func erroDoctor(d Doctor) error {
	var causas, recs []string
	for _, p := range d.Problemas {
		if p.Estado != "erro" {
			continue
		}
		causas = append(causas, fmt.Sprintf("[%s] %s", p.Code, p.Cause))
		if p.Recovery != "" {
			recs = append(recs, p.Recovery)
		}
	}
	if len(causas) == 0 {
		causas = append(causas, "foram encontrados erros no diagnóstico")
	}
	rec := "corrija os erros acima e rode `orq plugin doctor` novamente"
	if len(recs) > 0 {
		rec = strings.Join(recs, "; ")
	}
	return &output.Error{
		Code:     "doctor_falhou",
		Cause:    strings.Join(causas, "; "),
		Recovery: rec,
		Exit:     output.ExitConflict,
	}
}
