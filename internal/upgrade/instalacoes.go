package upgrade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// reVersaoHerdr casa o diretório numerado de uma instalação do GitHub no Herdr (ex.: "1-0", "12-0").
var reVersaoHerdr = regexp.MustCompile(`^\d+-\d+$`)

// LinkEstavel devolve o caminho estável mantido pelo orq para o binário do plugin corrente.
func (a Ambiente) LinkEstavel() string {
	if a.Dir == "" {
		return ""
	}
	return filepath.Join(a.Dir, "bin", "orq")
}

// linksNoPATH lista os caminhos chamados `orq` nos diretórios do PATH e em ~/.local/bin que são
// symlinks (mesmo quebrados), preservando a ordem e sem duplicar.
func (a Ambiente) linksNoPATH() []string {
	var dirs []string
	dirs = append(dirs, filepath.SplitList(a.Env("PATH"))...)
	if h := a.Env("HOME"); h != "" {
		dirs = append(dirs, filepath.Join(h, ".local", "bin"))
	}
	vistos := map[string]bool{}
	var out []string
	for _, d := range dirs {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		p := filepath.Clean(filepath.Join(d, "orq"))
		if vistos[p] {
			continue
		}
		vistos[p] = true
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
			out = append(out, p)
		}
	}
	return out
}

// estaDentro diz se caminho é igual a base ou está dentro dela.
func estaDentro(caminho, base string) bool {
	if caminho == "" || base == "" {
		return false
	}
	c := filepath.Clean(caminho)
	b := filepath.Clean(base)
	if c == b {
		return true
	}
	return strings.HasPrefix(c, b+string(filepath.Separator))
}

// ehInstalacaoHerdr reconhece o caminho de um binário `orq` dentro de uma instalação do plugin
// no Herdr: tanto o layout numerado (`github-installations/<id>/<n>-0/checkout/bin/orq`, orq#112)
// quanto o layout antigo (`.../herdr/plugins/.../bin/orq`).
func ehInstalacaoHerdr(caminho string) bool {
	if caminho == "" {
		return false
	}
	c := filepath.ToSlash(filepath.Clean(caminho))
	if !strings.HasSuffix(c, "/bin/orq") {
		return false
	}
	if strings.Contains(c, "/github-installations/") {
		return true
	}
	if strings.Contains(c, "/herdr/plugins/") {
		return true
	}
	return false
}

// diretorioInstalacoes valida que pluginRoot segue exatamente o layout
// `<base>/github-installations/<id>/<n>-<m>/checkout` e devolve o diretório-pai (`<id>`) e o
// diretório da versão atual (`<n>-<m>`). Só limpa quando todas as conferências passam.
func diretorioInstalacoes(pluginRoot string) (pai, atual string, ok bool) {
	if pluginRoot == "" {
		return "", "", false
	}
	p := filepath.Clean(resolver(pluginRoot))
	if filepath.Base(p) != "checkout" {
		return "", "", false
	}
	atual = filepath.Dir(p)
	if !reVersaoHerdr.MatchString(filepath.Base(atual)) {
		return "", "", false
	}
	pai = filepath.Dir(atual)
	if filepath.Base(filepath.Dir(pai)) != "github-installations" {
		return "", "", false
	}
	return pai, atual, true
}

func ehLinkDePlugin(alvoBruto, alvoReal, pluginAntes, pluginAtual, linkEstavel string) bool {
	if linkEstavel != "" {
		est := filepath.Clean(linkEstavel)
		if filepath.Clean(alvoBruto) == est || filepath.Clean(alvoReal) == est {
			return true
		}
	}
	for _, raiz := range []string{pluginAntes, pluginAtual} {
		if raiz == "" {
			continue
		}
		raizReal := resolver(raiz)
		if estaDentro(alvoBruto, raiz) || estaDentro(alvoReal, raiz) || estaDentro(alvoReal, raizReal) {
			return true
		}
	}
	if pai, _, ok := diretorioInstalacoes(pluginAtual); ok {
		if estaDentro(alvoBruto, pai) || estaDentro(alvoReal, pai) {
			return true
		}
	}
	return ehInstalacaoHerdr(alvoBruto) || ehInstalacaoHerdr(alvoReal)
}

func atualizarSymlinkAtomico(destino, alvo string) error {
	dir := filepath.Dir(destino)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".orq-link-%d-%d.tmp", os.Getpid(), time.Now().UnixNano()))
	if err := os.Symlink(alvo, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, destino); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// sincronizarLinks mantém o link estável (`<dir_estado>/bin/orq` -> `<pluginAtual>/bin/orq`) e
// garante que o `orq` do PATH (e eventuais symlinks para instalações anteriores do plugin, seja
// layout antigo ou numerado) aponte para esse caminho estável. Binários regulares que o usuário
// instalou à mão não são sobrescritos.
func (a Ambiente) sincronizarLinks(ctx context.Context, pluginAntes, pluginAtual string) (estavel string, atualizados []string, err error) {
	if pluginAtual == "" {
		return "", nil, nil
	}
	binPlugin := filepath.Join(pluginAtual, "bin", "orq")
	if !executavel(binPlugin) {
		return "", nil, fmt.Errorf("binário do plugin não encontrado em %s", binPlugin)
	}
	estavel = a.LinkEstavel()
	if estavel == "" {
		return "", nil, nil
	}
	if err := atualizarSymlinkAtomico(estavel, binPlugin); err != nil {
		return estavel, nil, fmt.Errorf("atualizar link estável %s: %w", estavel, err)
	}

	candidatos := a.linksNoPATH()
	if d := a.binDoGo(ctx); d != "" {
		p := filepath.Clean(filepath.Join(d, "orq"))
		if st, serr := os.Lstat(p); serr == nil && st.Mode()&os.ModeSymlink != 0 {
			ja := false
			for _, c := range candidatos {
				if c == p {
					ja = true
					break
				}
			}
			if !ja {
				candidatos = append(candidatos, p)
			}
		}
	}

	temLinkNoPATH := false
	for _, p := range candidatos {
		if filepath.Clean(p) == filepath.Clean(estavel) {
			temLinkNoPATH = true
			continue
		}
		alvoBruto, rerr := os.Readlink(p)
		if rerr != nil {
			continue
		}
		if !filepath.IsAbs(alvoBruto) {
			alvoBruto = filepath.Join(filepath.Dir(p), alvoBruto)
		}
		alvoReal := resolver(p)
		if !ehLinkDePlugin(alvoBruto, alvoReal, pluginAntes, pluginAtual, estavel) {
			continue
		}
		temLinkNoPATH = true
		if filepath.Clean(alvoBruto) == filepath.Clean(estavel) {
			continue
		}
		if err := atualizarSymlinkAtomico(p, estavel); err != nil {
			return estavel, atualizados, fmt.Errorf("atualizar link %s: %w", p, err)
		}
		atualizados = append(atualizados, p)
	}

	if !temLinkNoPATH {
		if h := a.Env("HOME"); h != "" {
			localBin := filepath.Join(h, ".local", "bin", "orq")
			if _, serr := os.Lstat(localBin); os.IsNotExist(serr) {
				if err := atualizarSymlinkAtomico(localBin, estavel); err != nil {
					return estavel, atualizados, fmt.Errorf("criar link %s: %w", localBin, err)
				}
				atualizados = append(atualizados, localBin)
			}
		}
	}
	return estavel, atualizados, nil
}

// limparInstalacoesAntigas remove instalações antigas do plugin em `github-installations/<id>/`
// que nenhum processo vivo nem o binário do PATH estão usando. Só atua quando o caminho passa
// por todas as conferências de `diretorioInstalacoes`.
func (a Ambiente) limparInstalacoesAntigas(ctx context.Context, pluginAtual string) (removidas, preservadas []string, err error) {
	pai, atual, ok := diretorioInstalacoes(pluginAtual)
	if !ok {
		return nil, nil, nil
	}
	entradas, rerr := os.ReadDir(pai)
	if rerr != nil {
		return nil, nil, rerr
	}

	emUso := a.caminhosEmUso(ctx)
	var erros []string
	for _, e := range entradas {
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !reVersaoHerdr.MatchString(e.Name()) {
			continue
		}
		cand := filepath.Join(pai, e.Name())
		if filepath.Clean(cand) == filepath.Clean(atual) {
			continue
		}
		// Conferência extra: só remove diretórios que realmente têm o subdiretório checkout.
		if st, serr := os.Stat(filepath.Join(cand, "checkout")); serr != nil || !st.IsDir() {
			continue
		}
		usado := false
		for _, u := range emUso {
			if estaDentro(u, cand) {
				usado = true
				break
			}
		}
		if usado {
			preservadas = append(preservadas, cand)
			continue
		}
		if rerr := os.RemoveAll(cand); rerr != nil {
			erros = append(erros, fmt.Sprintf("%s: %v", cand, rerr))
			continue
		}
		removidas = append(removidas, cand)
	}
	if len(erros) > 0 {
		return removidas, preservadas, fmt.Errorf("falha ao remover instalações antigas: %s", strings.Join(erros, "; "))
	}
	return removidas, preservadas, nil
}

// caminhosEmUso lista os caminhos de executáveis em uso por processos vivos em /proc (incluindo o
// daemon) e pelos binários `orq` do PATH / go install.
func (a Ambiente) caminhosEmUso(ctx context.Context) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSuffix(strings.TrimSpace(p), " (deleted)")
		if p != "" {
			out = append(out, filepath.Clean(p))
			if r := resolver(p); r != "" && r != p {
				out = append(out, filepath.Clean(r))
			}
		}
	}
	if d := a.Daemon(); d != nil {
		add(d.real)
	}
	for _, p := range a.doPATH() {
		add(p)
	}
	if d := a.binDoGo(ctx); d != "" {
		if p := filepath.Join(d, "orq"); executavel(p) {
			add(p)
		}
	}
	proc := a.ProcRaiz
	if proc == "" {
		proc = "/proc"
	}
	exes, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", "exe"))
	for _, e := range exes {
		pid := filepath.Base(filepath.Dir(e))
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		if alvo, err := os.Readlink(e); err == nil {
			add(alvo)
		}
	}
	return out
}
