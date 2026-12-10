package upgrade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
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

// ehSymlinkDePlugin diz se caminho é um symlink que aponta para o link estável ou para uma
// instalação do plugin do Herdr (atual ou anterior, layout antigo ou numerado).
func (a Ambiente) ehSymlinkDePlugin(caminho, pluginAtual string) bool {
	st, err := os.Lstat(caminho)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false
	}
	alvoBruto, err := os.Readlink(caminho)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(alvoBruto) {
		alvoBruto = filepath.Join(filepath.Dir(caminho), alvoBruto)
	}
	return ehLinkDePlugin(alvoBruto, resolver(caminho), "", pluginAtual, a.LinkEstavel())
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

// travaMutacaoHerdr devolve o caminho real da trava de mutação do Herdr 0.9.5:
// `<plugins_dir>/.locks/.<id>.lock`, onde `<plugins_dir>` é o pai de `github-installations`
// e `<id>` é o diretório da instalação gerenciada sob `github-installations/`.
func travaMutacaoHerdr(pai string) string {
	id := filepath.Base(pai)
	pluginsDir := filepath.Dir(filepath.Dir(pai))
	return filepath.Join(pluginsDir, ".locks", "."+id+".lock")
}

// tomarTravaExclusiva adquire uma flock exclusiva não-bloqueante em caminho.
// Retorna (arquivo, true) se adquiriu a trava (o chamador deve chamar soltarTrava), ou (nil, false)
// se outro processo já segura a trava ou se não foi possível criá-la/travá-la.
func tomarTravaExclusiva(caminho string) (*os.File, bool) {
	if err := os.MkdirAll(filepath.Dir(caminho), 0o755); err != nil {
		return nil, false
	}
	f, err := os.OpenFile(caminho, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return f, true
}

func soltarTrava(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// limparInstalacoesAntigas remove instalações antigas do plugin em `github-installations/<id>/`
// que nenhum processo vivo (exe ou cwd), nenhuma trava do Herdr (.in-use / trava de mutação)
// nem o binário do PATH estão usando.
//
// Protocolo de concorrência compatível com o Herdr 0.9.5:
//  1. Adquire flock exclusivo não-bloqueante em `<plugins_dir>/.locks/.<id>.lock` (e confere
//     eventuais travas no diretório-pai). Se ocupada, pula a limpeza inteira.
//  2. Mantendo a trava segurada, reconsulta a raiz ativa via `herdr plugin list`. Se a reconsulta
//     falhar, aborta a limpeza sem remover nada (nunca usa a raiz antiga).
//  3. Ainda sob a trava, confere processos vivos (exe/cwd), `.in-use` e `checkout` não-symlink,
//     e remove apenas gerações diferentes da raiz ativa recém-consultada.
//  4. Libera a trava ao final.
func (a Ambiente) limparInstalacoesAntigas(ctx context.Context, pluginAtual string) (removidas, preservadas []string, err error) {
	pai, _, ok := diretorioInstalacoes(pluginAtual)
	if !ok {
		return nil, nil, nil
	}
	// 1. Adquire a trava real de mutação do Herdr antes de qualquer decisão.
	trava, adquiriu := tomarTravaExclusiva(travaMutacaoHerdr(pai))
	if !adquiriu {
		return nil, nil, nil
	}
	defer soltarTrava(trava)

	// Respeita também eventual trava colocada diretamente em `pai`.
	if temTravaAtivaNoDir(pai) {
		return nil, nil, nil
	}

	// 2. Sob a trava segurada, reconsulta a geração ativa no Herdr. Se falhar, aborta sem remover nada.
	raizAgora, rerr := a.pluginRaiz(ctx)
	if rerr != nil || raizAgora == "" {
		return nil, nil, nil
	}
	paiAgora, atual, okAgora := diretorioInstalacoes(raizAgora)
	if !okAgora || filepath.Clean(paiAgora) != filepath.Clean(pai) {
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
		// Conferência extra: só remove diretórios que realmente têm o subdiretório `checkout` real
		// (nunca symlink).
		stCheckout, serr := os.Lstat(filepath.Join(cand, "checkout"))
		if serr != nil || !stCheckout.IsDir() || stCheckout.Mode()&os.ModeSymlink != 0 {
			continue
		}
		usado := temTravaAtivaNoDir(cand) || temTravaAtivaNoDir(filepath.Join(cand, "checkout"))
		if !usado {
			for _, u := range emUso {
				if estaDentro(u, cand) {
					usado = true
					break
				}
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

// temTravaAtivaNoDir confere se existe algum arquivo de trava do Herdr (.in-use, .lock, *.lock)
// em dir que esteja com flock exclusiva/compartilhada mantida por outro processo.
func temTravaAtivaNoDir(dir string) bool {
	entradas, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entradas {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		nome := e.Name()
		ehTrava := nome == ".in-use" || nome == ".lock" || strings.HasSuffix(nome, ".lock") || strings.Contains(nome, "lock") || strings.HasPrefix(nome, ".in-use")
		if !ehTrava {
			continue
		}
		if arquivoTravadoFlock(filepath.Join(dir, nome)) {
			return true
		}
	}
	return false
}

// arquivoTravadoFlock devolve true quando outro processo mantém uma flock sobre caminho.
func arquivoTravadoFlock(caminho string) bool {
	f, err := os.OpenFile(caminho, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// caminhosEmUso lista os caminhos em uso por processos vivos em /proc (exe e cwd, incluindo o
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
	for _, campo := range []string{"exe", "cwd"} {
		links, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", campo))
		for _, l := range links {
			pid := filepath.Base(filepath.Dir(l))
			if _, err := strconv.Atoi(pid); err != nil {
				continue
			}
			if alvo, err := os.Readlink(l); err == nil {
				add(alvo)
			}
		}
	}
	return out
}
