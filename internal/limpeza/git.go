package limpeza

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/refs"
)

// branches que a limpeza nunca apaga, qualquer que seja a MR.
var branchesProtegidas = map[string]bool{"main": true, "master": true, "develop": true, "trunk": true, "HEAD": true}

// git roda o git em dir. O caminho do binário vem de Ferramentas (ORQ_GIT_BIN).
func (l *Limpador) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := l.F.RodarComEnv(ctx, []string{"GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}, "git", append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(string(out)), err
}

func mensagem(err error) string { return enriquecer.ComoFalha(err).Mensagem }

// planejarRepo monta os itens de um repositório: worktree, branch local e (no papel padrão)
// branch remota. Primeiro confere existência física/git para tratar como Ausente o que já não
// existe, antes de exigir branch de origem de MR; cada item existente só sai Remover se o
// conteúdo já está integrado, senão fica Preservado com o motivo.
func (l *Limpador) planejarRepo(ctx context.Context, r Repo, rec *Recursos, mrs map[string]enriquecer.DetalheMR) []*Item {
	if r.Papel == PapelRevisao {
		return l.planejarRepoRevisao(ctx, r, rec, mrs)
	}
	wt := &Item{Tipo: "worktree", Alvo: r.Worktree, caminho: r.Worktree}
	bl := &Item{Tipo: "branch_local", Alvo: r.Repo + " " + r.Branch}
	br := &Item{Tipo: "branch_remota", Alvo: remotoDe(r) + "/" + r.Branch + " em " + r.Repo}
	bl.deps = []*Item{wt}
	todos := []*Item{wt, bl, br}
	preservarPendentes := func(motivo string) []*Item {
		for _, i := range todos {
			if i.Estado == "" {
				i.Estado, i.Motivo = Preservado, motivo
			}
		}
		return todos
	}
	if _, err := l.git(ctx, r.Repo, "rev-parse", "--git-dir"); err != nil {
		return preservarPendentes("repositório " + r.Repo + " inacessível: " + mensagem(err))
	}

	// Existência de worktree e branch local antes de qualquer conferência de MR ou remoto.
	alvo, infoPlano, gitInfoPlano := l.classificarExistenciaWorktree(ctx, wt, r)
	tipLocal, existeLocal, errLocal := l.lerRefLocal(ctx, r.Repo, "refs/heads/"+r.Branch)
	switch {
	case errLocal != nil:
		bl.Estado, bl.Motivo = Preservado, errLocal.Error()
	case !existeLocal:
		bl.Estado = Ausente
	}

	remoto := remotoDe(r)
	if _, err := l.git(ctx, r.Repo, "fetch", "--prune", remoto); err != nil {
		return preservarPendentes("não consegui atualizar o remoto " + remoto + ": " + mensagem(err))
	}
	tipRemoto, existeRemoto, errRemoto := l.lerRefRemota(ctx, r.Repo, remoto, r.Branch)
	switch {
	case errRemoto != nil:
		br.Estado, br.Motivo = Preservado, errRemoto.Error()
	case !existeRemoto:
		br.Estado = Ausente
	}

	// Se tudo já está ausente ou preservado, não há nada a conferir contra MR.
	if wt.Estado != "" && bl.Estado != "" && br.Estado != "" {
		return todos
	}

	mr, ok := mrs[r.Branch]
	if !ok {
		return preservarPendentes(fmt.Sprintf("nenhuma MR mesclada da US tem a branch %s como origem", r.Branch))
	}
	if branchesProtegidas[r.Branch] || r.Branch == mr.Alvo {
		return preservarPendentes("branch protegida: " + r.Branch)
	}
	base := remoto + "/" + mr.Alvo
	if _, err := l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/remotes/"+base+"^{commit}"); err != nil {
		return preservarPendentes(base + " não existe no repositório")
	}

	if wt.Estado == "" {
		l.planejarWorktreeExistente(ctx, wt, r, rec, alvo, infoPlano, gitInfoPlano, mr, base)
	}
	if bl.Estado == "" {
		if ok, motivo := l.integrado(ctx, r.Repo, tipLocal, base, mr.Head); !ok {
			bl.Estado, bl.Motivo = Preservado, motivo
		} else {
			bl.Estado = Remover
			bl.exec = func(ctx context.Context) error {
				if atual, err := l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/heads/"+r.Branch+"^{commit}"); err != nil || atual != tipLocal {
					return preservar("a branch local mudou depois do plano")
				}
				_, err := l.git(ctx, r.Repo, "branch", "-D", r.Branch)
				return err
			}
		}
	}
	if br.Estado == "" {
		if ok, motivo := l.integrado(ctx, r.Repo, tipRemoto, base, mr.Head); !ok {
			br.Estado, br.Motivo = Preservado, "remota: "+motivo
		} else {
			br.Estado = Remover
			br.exec = func(ctx context.Context) error {
				// A trava de escrita do push só apaga se o remoto ainda está no commit conferido.
				_, err := l.git(ctx, r.Repo, "push", "--force-with-lease=refs/heads/"+r.Branch+":"+tipRemoto, remoto, "--delete", r.Branch)
				return err
			}
		}
	}
	return todos
}

// planejarRepoRevisao planeja a limpeza de um worktree de revisão do coordenador (detached ou em
// branch local -rev), sem exigir que a branch seja origem de MR: basta estar limpo e com o HEAD
// contido em alguma MR mesclada da US. Nunca apaga branch remota.
func (l *Limpador) planejarRepoRevisao(ctx context.Context, r Repo, rec *Recursos, mrs map[string]enriquecer.DetalheMR) []*Item {
	wt := &Item{Tipo: "worktree", Alvo: r.Worktree, caminho: r.Worktree}
	todos := []*Item{wt}
	var bl *Item
	if r.Branch != "" {
		bl = &Item{Tipo: "branch_local", Alvo: r.Repo + " " + r.Branch}
		bl.deps = []*Item{wt}
		todos = append(todos, bl)
	}
	preservarPendentes := func(motivo string) []*Item {
		for _, i := range todos {
			if i.Estado == "" {
				i.Estado, i.Motivo = Preservado, motivo
			}
		}
		return todos
	}
	if _, err := l.git(ctx, r.Repo, "rev-parse", "--git-dir"); err != nil {
		return preservarPendentes("repositório " + r.Repo + " inacessível: " + mensagem(err))
	}

	alvo, infoPlano, gitInfoPlano := l.classificarExistenciaWorktree(ctx, wt, r)
	var tipLocal string
	if bl != nil {
		var existeLocal bool
		var errLocal error
		tipLocal, existeLocal, errLocal = l.lerRefLocal(ctx, r.Repo, "refs/heads/"+r.Branch)
		switch {
		case errLocal != nil:
			bl.Estado, bl.Motivo = Preservado, errLocal.Error()
		case !existeLocal:
			bl.Estado = Ausente
		}
	}

	if wt.Estado != "" && (bl == nil || bl.Estado != "") {
		return todos
	}
	if r.Branch != "" && (branchesProtegidas[r.Branch] || ehAlvoDeMR(r.Branch, mrs)) {
		return preservarPendentes("branch protegida: " + r.Branch)
	}

	remoto := remotoDe(r)
	if _, err := l.git(ctx, r.Repo, "fetch", "--prune", remoto); err != nil {
		return preservarPendentes("não consegui atualizar o remoto " + remoto + ": " + mensagem(err))
	}

	if wt.Estado == "" {
		l.planejarWorktreeRevisaoExistente(ctx, wt, r, rec, alvo, infoPlano, gitInfoPlano, remoto, mrs)
	}
	if bl != nil && bl.Estado == "" {
		if ok, motivo := l.contidoEmMR(ctx, r.Repo, remoto, tipLocal, mrs); !ok {
			bl.Estado, bl.Motivo = Preservado, motivo
		} else {
			bl.Estado = Remover
			bl.exec = func(ctx context.Context) error {
				if atual, err := l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/heads/"+r.Branch+"^{commit}"); err != nil || atual != tipLocal {
					return preservar("a branch local mudou depois do plano")
				}
				_, err := l.git(ctx, r.Repo, "branch", "-D", r.Branch)
				return err
			}
		}
	}
	return todos
}

func ehAlvoDeMR(branch string, mrs map[string]enriquecer.DetalheMR) bool {
	for _, mr := range mrs {
		if mr.Alvo == branch {
			return true
		}
	}
	return false
}

type worktreeInfo struct {
	caminho  string
	resolv   string
	branch   string
	locked   bool
	prunable bool
}

func (l *Limpador) listarWorktrees(ctx context.Context, repo string) ([]worktreeInfo, error) {
	lista, err := l.git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var wts []worktreeInfo
	for _, linha := range strings.Split(lista, "\n") {
		if p, ok := strings.CutPrefix(linha, "worktree "); ok {
			rp, _ := resolver(p)
			wts = append(wts, worktreeInfo{caminho: p, resolv: rp})
		} else if len(wts) > 0 {
			cur := &wts[len(wts)-1]
			if b, ok := strings.CutPrefix(linha, "branch refs/heads/"); ok {
				cur.branch = b
			} else if linha == "locked" || strings.HasPrefix(linha, "locked ") {
				cur.locked = true
			} else if linha == "prunable" || strings.HasPrefix(linha, "prunable ") {
				cur.prunable = true
			}
		}
	}
	return wts, nil
}

// lerRefLocal distingue ref realmente ausente de erro operacional/permissão (ex.: arquivo da ref
// em modo 000 ou diretório .git/refs inacessível): só retorna existe=false quando o git responde
// sem erro, nenhuma ref exata corresponde (ignorando descendentes como TG-13-rev/teste) e o
// arquivo loose (não diretório) / packed-refs não apresenta erro de leitura.
func (l *Limpador) lerRefLocal(ctx context.Context, repo, ref string) (sha string, existe bool, err error) {
	if tip, errRev := l.git(ctx, repo, "rev-parse", "--verify", "-q", ref+"^{commit}"); errRev == nil && tip != "" {
		return tip, true, nil
	}
	out, errForEach := l.git(ctx, repo, "for-each-ref", "--format=%(refname) %(objectname)", ref)
	if errForEach != nil {
		return "", false, fmt.Errorf("não consegui consultar %s: %s", ref, mensagem(errForEach))
	}
	for _, linha := range strings.Split(out, "\n") {
		campos := strings.Fields(linha)
		if len(campos) >= 2 && campos[0] == ref {
			return "", false, fmt.Errorf("a ref local %s existe mas não pôde ser resolvida como commit", ref)
		}
	}
	commonDir, errDir := l.git(ctx, repo, "rev-parse", "--git-common-dir")
	if errDir != nil {
		return "", false, fmt.Errorf("não consegui conferir o diretório git de %s: %s", repo, mensagem(errDir))
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repo, commonDir)
	}
	refPath := filepath.Join(commonDir, filepath.FromSlash(ref))
	if st, errStat := os.Lstat(refPath); errStat == nil {
		if !st.IsDir() {
			return "", false, fmt.Errorf("a ref local %s existe no repositório mas não pôde ser lida", ref)
		}
	} else if !errors.Is(errStat, os.ErrNotExist) {
		return "", false, fmt.Errorf("não consegui verificar %s: %v", ref, errStat)
	}
	packed := filepath.Join(commonDir, "packed-refs")
	if f, errOpen := os.Open(packed); errOpen == nil {
		_ = f.Close()
	} else if !errors.Is(errOpen, os.ErrNotExist) {
		return "", false, fmt.Errorf("não consegui ler packed-refs de %s: %v", repo, errOpen)
	}
	return "", false, nil
}

// lerRefRemota confere a branch remota localmente (após fetch --prune) e, se não constar nas
// refs locais (ex.: clone com refspec parcial / single-branch), confirma diretamente no remoto
// via git ls-remote antes de classificá-la como ausente.
func (l *Limpador) lerRefRemota(ctx context.Context, repo, remoto, branch string) (sha string, existe bool, err error) {
	if tip, errRev := l.git(ctx, repo, "rev-parse", "--verify", "-q", "refs/remotes/"+remoto+"/"+branch+"^{commit}"); errRev == nil && tip != "" {
		return tip, true, nil
	}
	out, errLS := l.git(ctx, repo, "ls-remote", "--heads", remoto, "refs/heads/"+branch)
	if errLS != nil {
		return "", false, fmt.Errorf("não consegui conferir a branch remota %s/%s: %s", remoto, branch, mensagem(errLS))
	}
	for _, linha := range strings.Split(out, "\n") {
		campos := strings.Fields(linha)
		if len(campos) >= 2 && campos[1] == "refs/heads/"+branch {
			return campos[0], true, nil
		}
	}
	return "", false, nil
}

// TemSymlinkProprio diz se há um link simbólico em algum componente de caminho abaixo do prefixo
// comum com repo (protege contra redirecionamento para outro checkout sem rejeitar symlinks de
// raiz do sistema compartilhados, como /var -> /private/var).
func TemSymlinkProprio(repo, caminho string) bool {
	rLimpo := filepath.Clean(repo)
	cLimpo := filepath.Clean(caminho)
	rp := strings.Split(filepath.ToSlash(rLimpo), "/")
	cp := strings.Split(filepath.ToSlash(cLimpo), "/")
	comum := 0
	for comum < len(rp) && comum < len(cp) && rp[comum] == cp[comum] {
		comum++
	}
	atual := "/"
	if comum > 1 {
		atual = filepath.FromSlash(strings.Join(cp[:comum], "/"))
	}
	for i := comum; i < len(cp); i++ {
		if cp[i] == "" {
			continue
		}
		atual = filepath.Join(atual, cp[i])
		if st, err := os.Lstat(atual); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// classificarExistenciaWorktree decide se o worktree já está Ausente ou se deve ser Preservado
// por condição estrutural (symlink, checkout principal, não registrado, pasta sumiu mas
// registrado, travado no git). Retorna o caminho resolvido, o FileInfo do diretório e o
// FileInfo do metadado .git no plano quando o worktree existe e segue para conferência.
func (l *Limpador) classificarExistenciaWorktree(ctx context.Context, it *Item, r Repo) (string, os.FileInfo, os.FileInfo) {
	if ContemPontoPonto(r.Worktree) {
		it.Estado, it.Motivo = Preservado, "caminho do worktree contém '..'"
		return "", nil, nil
	}
	st, errStat := os.Lstat(r.Worktree)
	if errStat == nil && st.Mode()&os.ModeSymlink != 0 {
		it.Estado, it.Motivo = Preservado, r.Worktree+" é um link simbólico"
		return "", nil, nil
	}
	if errStat == nil && TemSymlinkProprio(r.Repo, r.Worktree) {
		it.Estado, it.Motivo = Preservado, r.Worktree+" contém link simbólico no caminho"
		return "", nil, nil
	}
	wts, err := l.listarWorktrees(ctx, r.Repo)
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui listar os worktrees: "+mensagem(err)
		return "", nil, nil
	}
	alvo, err := resolver(r.Worktree)
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui resolver o caminho: "+err.Error()
		return "", nil, nil
	}
	registrado := -1
	for i, w := range wts {
		if w.resolv == alvo {
			registrado = i
		}
	}
	switch {
	case registrado == 0:
		it.Estado, it.Motivo = Preservado, "é o checkout principal do repositório"
		return "", nil, nil
	case errors.Is(errStat, os.ErrNotExist) && registrado < 0:
		it.Estado = Ausente
		return "", nil, nil
	case registrado < 0:
		it.Estado, it.Motivo = Preservado, "não é um worktree registrado de "+r.Repo
		return "", nil, nil
	case errStat != nil:
		it.Estado, it.Motivo = Preservado, "a pasta sumiu mas o worktree segue registrado (git worktree prune)"
		return "", nil, nil
	case wts[registrado].locked:
		it.Estado, it.Motivo = Preservado, "worktree travado no git (git worktree unlock)"
		return "", nil, nil
	}
	gitInfo, errGit := os.Lstat(filepath.Join(alvo, ".git"))
	if errGit != nil || gitInfo.Mode()&os.ModeSymlink != 0 {
		it.Estado, it.Motivo = Preservado, "metadado .git do worktree ausente ou link simbólico"
		return "", nil, nil
	}
	return alvo, st, gitInfo
}

// reconfirmarIdentidadeWorktree protege contra TOCTOU entre plano e execução: revalida ausência
// de "..", Lstat não symlink no diretório e no metadado .git, ausência de symlink intermediário,
// mesmo inode/dispositivo (os.SameFile) e mesmo caminho real resolvido.
func (l *Limpador) reconfirmarIdentidadeWorktree(r Repo, alvoEsperado string, infoPlano, gitInfoPlano os.FileInfo) error {
	if ContemPontoPonto(r.Worktree) {
		return preservar("caminho do worktree contém '..'")
	}
	st, err := os.Lstat(r.Worktree)
	if err != nil {
		return preservar("o worktree desapareceu ou ficou inacessível depois do plano: " + err.Error())
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return preservar(r.Worktree + " passou a ser um link simbólico depois do plano")
	}
	if TemSymlinkProprio(r.Repo, r.Worktree) {
		return preservar(r.Worktree + " passou a conter link simbólico no caminho depois do plano")
	}
	if infoPlano != nil && !os.SameFile(infoPlano, st) {
		return preservar("o diretório do worktree mudou depois do plano")
	}
	alvoAtual, err := filepath.EvalSymlinks(r.Worktree)
	if err != nil || alvoAtual != alvoEsperado {
		return preservar("o destino real do worktree mudou depois do plano")
	}
	stGit, err := os.Lstat(filepath.Join(alvoEsperado, ".git"))
	if err != nil || stGit.Mode()&os.ModeSymlink != 0 {
		return preservar("o metadado .git do worktree mudou ou virou link simbólico depois do plano")
	}
	if gitInfoPlano != nil && !os.SameFile(gitInfoPlano, stGit) {
		return preservar("o metadado .git do worktree mudou depois do plano")
	}
	return nil
}

// executarRemocaoWorktree é o fluxo único pré-remoção compartilhado pelos papéis padrão e
// revisão: (1) reconfirma identidade física antes da inspeção custosa de descendentes;
// (2) inspeciona descendentes Git; (3) revalida branch/detached, HEAD e status limpo;
// (4) reconfirma identidade física (sem symlink, mesmo dev/ino e mesmo .git) imediatamente após
// as consultas Git finais e imediatamente antes de `git worktree remove`.
func (l *Limpador) executarRemocaoWorktree(ctx context.Context, r Repo, rec *Recursos, alvo string, infoPlano, gitInfoPlano os.FileInfo, tip string, conferirHead func(context.Context) error) error {
	if err := l.reconfirmarIdentidadeWorktree(r, alvo, infoPlano, gitInfoPlano); err != nil {
		return err
	}
	if motivo := l.inspecionarDescendentesGit(ctx, alvo, rec, nil, true); motivo != "" {
		return preservar(motivo)
	}
	if err := conferirHead(ctx); err != nil {
		return err
	}
	if h, err := l.git(ctx, alvo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil || h != tip {
		return preservar("o HEAD do worktree mudou depois do plano")
	}
	if st, err := l.git(ctx, alvo, "status", "--porcelain", "--untracked-files=all"); err != nil || st != "" {
		return preservar("o worktree não está mais limpo")
	}
	if err := l.reconfirmarIdentidadeWorktree(r, alvo, infoPlano, gitInfoPlano); err != nil {
		return err
	}
	// Sem --force: o git recusa se a árvore sujou desde a conferência.
	_, err := l.git(ctx, r.Repo, "worktree", "remove", alvo)
	if err != nil {
		return preservar("git worktree remove recusou: " + mensagem(err))
	}
	return nil
}

// estadoHeadWorktree lê o estado do HEAD de um worktree. Só confirma detached=true quando o
// symbolic-ref falha explicitamente com "not a symbolic ref" e rev-parse --abbrev-ref HEAD
// confirma "HEAD"; qualquer outra falha operacional retorna erro (preservando o worktree).
func (l *Limpador) estadoHeadWorktree(ctx context.Context, alvo string) (branch string, detached bool, err error) {
	b, errSym := l.git(ctx, alvo, "symbolic-ref", "--short", "HEAD")
	if errSym == nil {
		return b, false, nil
	}
	if strings.Contains(strings.ToLower(mensagem(errSym)), "not a symbolic ref") {
		if abbrev, errRev := l.git(ctx, alvo, "rev-parse", "--abbrev-ref", "HEAD"); errRev == nil && abbrev == "HEAD" {
			return "", true, nil
		}
	}
	return "", false, fmt.Errorf("não consegui conferir o HEAD do worktree: %s", mensagem(errSym))
}

func (l *Limpador) contemCwd(alvo string) bool {
	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	rc, err := filepath.EvalSymlinks(cwd)
	return err == nil && (rc == alvo || dentro(alvo, rc))
}

func (l *Limpador) planejarWorktreeExistente(ctx context.Context, it *Item, r Repo, rec *Recursos, alvo string, infoPlano, gitInfoPlano os.FileInfo, mr enriquecer.DetalheMR, base string) {
	if l.contemCwd(alvo) {
		it.Estado, it.Motivo = Preservado, "o processo roda dentro do worktree"
		return
	}
	if atual, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || atual != r.Branch {
		it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree está em %q, não em %s", atual, r.Branch)
		return
	}
	st, err := l.git(ctx, alvo, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui ler o status: "+mensagem(err)
		return
	}
	if st != "" {
		it.Estado, it.Motivo = Preservado, fmt.Sprintf("árvore suja (%d entrada(s) por commitar)", len(strings.Split(st, "\n")))
		return
	}
	tip, err := l.git(ctx, alvo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui ler o HEAD: "+mensagem(err)
		return
	}
	if ok, motivo := l.integrado(ctx, r.Repo, tip, base, mr.Head); !ok {
		it.Estado, it.Motivo = Preservado, motivo
		return
	}
	it.Estado = Remover
	it.exec = func(ctx context.Context) error {
		return l.executarRemocaoWorktree(ctx, r, rec, alvo, infoPlano, gitInfoPlano, tip, func(ctx context.Context) error {
			if b, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || b != r.Branch {
				return preservar(fmt.Sprintf("o worktree agora está em %q, não em %s", b, r.Branch))
			}
			return nil
		})
	}
}

func (l *Limpador) planejarWorktreeRevisaoExistente(ctx context.Context, it *Item, r Repo, rec *Recursos, alvo string, infoPlano, gitInfoPlano os.FileInfo, remoto string, mrs map[string]enriquecer.DetalheMR) {
	if l.contemCwd(alvo) {
		it.Estado, it.Motivo = Preservado, "o processo roda dentro do worktree"
		return
	}
	branchAtual, detached, errHead := l.estadoHeadWorktree(ctx, alvo)
	if errHead != nil {
		it.Estado, it.Motivo = Preservado, errHead.Error()
		return
	}
	if r.Branch == "" {
		if !detached {
			it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree de revisão está na branch %q, esperado detached HEAD", branchAtual)
			return
		}
	} else {
		if detached || branchAtual != r.Branch {
			it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree está em %q, não em %s", branchAtual, r.Branch)
			return
		}
	}
	st, err := l.git(ctx, alvo, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui ler o status: "+mensagem(err)
		return
	}
	if st != "" {
		it.Estado, it.Motivo = Preservado, fmt.Sprintf("árvore suja (%d entrada(s) por commitar)", len(strings.Split(st, "\n")))
		return
	}
	tip, err := l.git(ctx, alvo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui ler o HEAD: "+mensagem(err)
		return
	}
	if ok, motivo := l.contidoEmMR(ctx, r.Repo, remoto, tip, mrs); !ok {
		it.Estado, it.Motivo = Preservado, motivo
		return
	}
	it.Estado = Remover
	it.exec = func(ctx context.Context) error {
		return l.executarRemocaoWorktree(ctx, r, rec, alvo, infoPlano, gitInfoPlano, tip, func(ctx context.Context) error {
			b, det, errHead := l.estadoHeadWorktree(ctx, alvo)
			if errHead != nil {
				return preservar(errHead.Error())
			}
			if r.Branch == "" {
				if !det {
					return preservar(fmt.Sprintf("o worktree de revisão agora está na branch %q, esperado detached HEAD", b))
				}
			} else if det || b != r.Branch {
				return preservar(fmt.Sprintf("o worktree agora está em %q, não em %s", b, r.Branch))
			}
			return nil
		})
	}
}

// contidoEmMR diz se sha está contido em alguma MR mesclada da US: é o head mesclado dela,
// é ancestral desse head no repositório local, ou está integrado na branch de destino dela.
func (l *Limpador) contidoEmMR(ctx context.Context, repo, remoto, sha string, mrs map[string]enriquecer.DetalheMR) (bool, string) {
	chaves := make([]string, 0, len(mrs))
	for k := range mrs {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	for _, k := range chaves {
		mr := mrs[k]
		if mr.Head != "" && sha == mr.Head {
			return true, ""
		}
		if mr.Head != "" {
			if _, err := l.git(ctx, repo, "merge-base", "--is-ancestor", sha, mr.Head); err == nil {
				return true, ""
			}
		}
		if mr.Alvo != "" {
			base := remoto + "/" + mr.Alvo
			if _, err := l.git(ctx, repo, "rev-parse", "--verify", "-q", "refs/remotes/"+base+"^{commit}"); err == nil {
				if ok, _ := l.integrado(ctx, repo, sha, base, mr.Head); ok {
					return true, ""
				}
			}
		}
	}
	return false, fmt.Sprintf("o commit %s não está contido em nenhuma MR mesclada da US", abreviar(sha))
}

func remotoDe(r Repo) string {
	if r.Remoto != "" {
		return r.Remoto
	}
	return "origin"
}

// integrado diz se o que a branch tem em sha já está na branch de destino: sha é o head
// mesclado da MR, ou mesclar sha em base não muda a árvore de base (cobre merge, fast-forward e
// squash, em que a conferência é por conteúdo). Senão devolve o motivo, que separa o commit que
// nunca saiu da máquina do conteúdo que só falta mesclar.
func (l *Limpador) integrado(ctx context.Context, repo, sha, base, headMesclado string) (bool, string) {
	if headMesclado != "" && sha == headMesclado {
		return true, ""
	}
	arvoreBase, err := l.git(ctx, repo, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return false, "não consegui ler " + base + ": " + mensagem(err)
	}
	out, err := l.git(ctx, repo, "merge-tree", "--write-tree", "--no-messages", base, sha)
	if err == nil {
		if linha := strings.SplitN(out, "\n", 2)[0]; linha == arvoreBase {
			return true, ""
		}
	} else if enriquecer.ComoFalha(err).Status != 1 {
		return false, "não consegui comparar com " + base + ": " + mensagem(err)
	}
	n, err := l.git(ctx, repo, "rev-list", "--count", sha, "--not", "--remotes")
	if err == nil && n != "0" {
		return false, fmt.Sprintf("%s commit(s) não enviado(s) ao remoto e com conteúdo que %s não tem (%s)", n, base, abreviar(sha))
	}
	return false, fmt.Sprintf("o conteúdo de %s não está em %s", abreviar(sha), base)
}

func abreviar(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// planejarWorktreesNaoRegistrados lista, nos repositórios do recursos.json, os worktrees em
// branch TG-<ref>* (e qualquer worktree, inclusive detached, dentro da pasta de trabalho ou da
// pasta temporária da US) que o arquivo não registra. Só aparecem (Preservado): quem decide é o
// coordenador. Sem repo registrado não há onde procurar.
func (l *Limpador) planejarWorktreesNaoRegistrados(ctx context.Context, u refs.US, rec *Recursos) []*Item {
	registrados := map[string]bool{}
	for _, r := range rec.Repos {
		if p, err := resolver(r.Worktree); err == nil {
			registrados[p] = true
		}
	}
	pastaTrabalho, _ := resolver(l.Raizes.PastaTrabalho(u))
	pastaTmp, _ := resolver(l.Raizes.PastaTmp(u))
	prefixo := refs.Exibir(u.Ref)
	var itens []*Item
	vistos := map[string]bool{}
	for _, r := range rec.Repos {
		if vistos[r.Repo] {
			continue
		}
		vistos[r.Repo] = true
		wts, err := l.listarWorktrees(ctx, r.Repo)
		if err != nil {
			continue
		}
		repoResolv := mustResolver(r.Repo)
		for _, w := range wts {
			if w.prunable {
				continue // prunable: a pasta já sumiu, não há o que preservar (o orq não faz prune)
			}
			rp := w.resolv
			if rp == "" || registrados[rp] || rp == repoResolv {
				continue
			}
			dentroPastaUS := (pastaTrabalho != "" && (rp == pastaTrabalho || dentro(pastaTrabalho, rp))) ||
				(pastaTmp != "" && (rp == pastaTmp || dentro(pastaTmp, rp)))
			b := w.branch
			casaBranch := strings.HasPrefix(b, prefixo)
			if casaBranch {
				if resto := b[len(prefixo):]; resto != "" && resto[0] >= '0' && resto[0] <= '9' {
					casaBranch = false // TG-380 não é TG-38
				}
			}
			if !casaBranch && !dentroPastaUS {
				continue
			}
			descBranch := "detached HEAD"
			if b != "" {
				descBranch = "branch " + b
			}
			itens = append(itens, &Item{
				Tipo: "worktree_nao_registrado", Alvo: fmt.Sprintf("%s (%s)", w.caminho, descBranch),
				Estado:  Preservado,
				Motivo:  "não registrado no recursos.json, preservado (registre com orq recursos gravar --repo --worktree --branch ou --worktree-revisao)",
				caminho: w.caminho,
			})
		}
	}
	return itens
}

// inspecionarDescendentesGit verifica, de forma fail-closed (qualquer erro de permissão ou de
// listagem preserva), se existe qualquer worktree ou checkout Git dentro de caminho:
//   - via `git worktree list` em todos os repositórios registrados em rec.Repos;
//   - via varredura física `filepath.WalkDir` procurando qualquer entrada `.git` (inclusive em
//     subdiretórios ignorados por .gitignore/.git/info/exclude, detached ou de outro repo).
//
// ignorar contém caminhos resolvidos de worktrees já planejados como Remover (usado no plano;
// na execução passa-se nil, pois os dependentes já foram removidos). permitirGitNaRaiz é true
// quando caminho é o próprio worktree sendo removido (ignora apenas o `.git` da própria raiz).
func (l *Limpador) inspecionarDescendentesGit(ctx context.Context, caminho string, rec *Recursos, ignorar map[string]bool, permitirGitNaRaiz bool) string {
	raizResolv, err := filepath.EvalSymlinks(caminho)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		return "não consegui inspecionar " + caminho + ": " + err.Error()
	}
	if rec != nil {
		vistos := map[string]bool{}
		for _, r := range rec.Repos {
			if vistos[r.Repo] {
				continue
			}
			vistos[r.Repo] = true
			wts, err := l.listarWorktrees(ctx, r.Repo)
			if err != nil {
				return fmt.Sprintf("não consegui conferir worktrees de %s antes de remover %s: %s", r.Repo, caminho, mensagem(err))
			}
			for _, w := range wts {
				if w.resolv == "" || ignorar[w.resolv] {
					continue
				}
				contido := dentro(raizResolv, w.resolv)
				if !permitirGitNaRaiz && w.resolv == raizResolv {
					contido = true
				}
				if !contido {
					continue
				}
				if _, errStat := os.Lstat(w.caminho); errStat == nil || !errors.Is(errStat, os.ErrNotExist) {
					return fmt.Sprintf("contém worktree ativo em %s", w.caminho)
				}
			}
		}
	}
	var motivo string
	_ = filepath.WalkDir(raizResolv, func(p string, d fs.DirEntry, err error) error {
		if motivo != "" {
			return filepath.SkipAll
		}
		if err != nil {
			motivo = fmt.Sprintf("não consegui inspecionar %s: %v", p, err)
			return filepath.SkipAll
		}
		if p == raizResolv {
			return nil
		}
		if d.Name() == ".git" {
			checkoutDir := filepath.Dir(p)
			if permitirGitNaRaiz && checkoutDir == raizResolv {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if ignorar[checkoutDir] {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			motivo = fmt.Sprintf("contém checkout git ativo em %s", checkoutDir)
			return filepath.SkipAll
		}
		return nil
	})
	return motivo
}

func mustResolver(p string) string {
	r, err := resolver(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return r
}
