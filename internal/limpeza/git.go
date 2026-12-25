package limpeza

import (
	"context"
	"errors"
	"fmt"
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
func (l *Limpador) planejarRepo(ctx context.Context, r Repo, mrs map[string]enriquecer.DetalheMR) []*Item {
	if r.Papel == PapelRevisao {
		return l.planejarRepoRevisao(ctx, r, mrs)
	}
	wt := &Item{Tipo: "worktree", Alvo: r.Worktree}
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
	alvo := l.classificarExistenciaWorktree(ctx, wt, r)
	tipLocal, errLocal := l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/heads/"+r.Branch+"^{commit}")
	if errLocal != nil {
		bl.Estado = Ausente
	}

	remoto := remotoDe(r)
	if _, err := l.git(ctx, r.Repo, "fetch", "--prune", remoto); err != nil {
		return preservarPendentes("não consegui atualizar o remoto " + remoto + ": " + mensagem(err))
	}
	tipRemoto, errRemoto := l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/remotes/"+remoto+"/"+r.Branch+"^{commit}")
	if errRemoto != nil {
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
		l.planejarWorktreeExistente(ctx, wt, r, alvo, mr, base)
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
func (l *Limpador) planejarRepoRevisao(ctx context.Context, r Repo, mrs map[string]enriquecer.DetalheMR) []*Item {
	wt := &Item{Tipo: "worktree", Alvo: r.Worktree}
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

	alvo := l.classificarExistenciaWorktree(ctx, wt, r)
	var tipLocal string
	if bl != nil {
		var errLocal error
		tipLocal, errLocal = l.git(ctx, r.Repo, "rev-parse", "--verify", "-q", "refs/heads/"+r.Branch+"^{commit}")
		if errLocal != nil {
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
		l.planejarWorktreeRevisaoExistente(ctx, wt, r, alvo, remoto, mrs)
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

// classificarExistenciaWorktree decide se o worktree já está Ausente ou se deve ser Preservado
// por condição estrutural (checkout principal, não registrado, pasta sumiu mas registrado).
// Retorna o caminho resolvido quando o worktree existe e segue para conferência de conteúdo.
func (l *Limpador) classificarExistenciaWorktree(ctx context.Context, it *Item, r Repo) string {
	lista, err := l.git(ctx, r.Repo, "worktree", "list", "--porcelain")
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui listar os worktrees: "+mensagem(err)
		return ""
	}
	var registrados []string
	for _, linha := range strings.Split(lista, "\n") {
		if p, ok := strings.CutPrefix(linha, "worktree "); ok {
			if rp, err := resolver(p); err == nil {
				registrados = append(registrados, rp)
			}
		}
	}
	alvo, err := resolver(r.Worktree)
	if err != nil {
		it.Estado, it.Motivo = Preservado, "não consegui resolver o caminho: "+err.Error()
		return ""
	}
	registrado := -1
	for i, p := range registrados {
		if p == alvo {
			registrado = i
		}
	}
	_, errStat := os.Lstat(r.Worktree)
	switch {
	case registrado == 0:
		it.Estado, it.Motivo = Preservado, "é o checkout principal do repositório"
		return ""
	case errors.Is(errStat, os.ErrNotExist) && registrado < 0:
		it.Estado = Ausente
		return ""
	case registrado < 0:
		it.Estado, it.Motivo = Preservado, "não é um worktree registrado de "+r.Repo
		return ""
	case errStat != nil:
		it.Estado, it.Motivo = Preservado, "a pasta sumiu mas o worktree segue registrado (git worktree prune)"
		return ""
	}
	return alvo
}

func (l *Limpador) contemCwd(alvo string) bool {
	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	rc, err := filepath.EvalSymlinks(cwd)
	return err == nil && (rc == alvo || dentro(alvo, rc))
}

func (l *Limpador) planejarWorktreeExistente(ctx context.Context, it *Item, r Repo, alvo string, mr enriquecer.DetalheMR, base string) {
	if l.contemCwd(alvo) {
		it.Estado, it.Motivo = Preservado, "o processo roda dentro do worktree"
		return
	}
	if atual, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || atual != r.Branch {
		it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree está em %q, não em %s", atual, r.Branch)
		return
	}
	st, err := l.git(ctx, alvo, "status", "--porcelain")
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
		// Reconfere a identidade do worktree na hora: o plano pode ter ficado velho (o worktree
		// pode estar numa branch nova, com a US reaberta).
		if b, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || b != r.Branch {
			return preservar(fmt.Sprintf("o worktree agora está em %q, não em %s", b, r.Branch))
		}
		if h, err := l.git(ctx, alvo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil || h != tip {
			return preservar("o HEAD do worktree mudou depois do plano")
		}
		if st, err := l.git(ctx, alvo, "status", "--porcelain"); err != nil || st != "" {
			return preservar("o worktree não está mais limpo")
		}
		// Sem --force: o git recusa se a árvore sujou desde a conferência.
		_, err := l.git(ctx, r.Repo, "worktree", "remove", alvo)
		if err != nil {
			return preservar("git worktree remove recusou: " + mensagem(err))
		}
		return nil
	}
}

func (l *Limpador) planejarWorktreeRevisaoExistente(ctx context.Context, it *Item, r Repo, alvo, remoto string, mrs map[string]enriquecer.DetalheMR) {
	if l.contemCwd(alvo) {
		it.Estado, it.Motivo = Preservado, "o processo roda dentro do worktree"
		return
	}
	if r.Branch == "" {
		if b, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
			it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree de revisão está na branch %q, esperado detached HEAD", b)
			return
		}
	} else {
		if atual, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || atual != r.Branch {
			it.Estado, it.Motivo = Preservado, fmt.Sprintf("o worktree está em %q, não em %s", atual, r.Branch)
			return
		}
	}
	st, err := l.git(ctx, alvo, "status", "--porcelain")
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
		if r.Branch == "" {
			if b, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
				return preservar(fmt.Sprintf("o worktree de revisão agora está na branch %q, esperado detached HEAD", b))
			}
		} else {
			if b, err := l.git(ctx, alvo, "symbolic-ref", "--short", "-q", "HEAD"); err != nil || b != r.Branch {
				return preservar(fmt.Sprintf("o worktree agora está em %q, não em %s", b, r.Branch))
			}
		}
		if h, err := l.git(ctx, alvo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil || h != tip {
			return preservar("o HEAD do worktree mudou depois do plano")
		}
		if st, err := l.git(ctx, alvo, "status", "--porcelain"); err != nil || st != "" {
			return preservar("o worktree não está mais limpo")
		}
		_, err := l.git(ctx, r.Repo, "worktree", "remove", alvo)
		if err != nil {
			return preservar("git worktree remove recusou: " + mensagem(err))
		}
		return nil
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
// branch TG-<ref>* que o arquivo não registra. Só aparecem (Preservado): quem decide é o
// coordenador. Sem repo registrado não há onde procurar.
func (l *Limpador) planejarWorktreesNaoRegistrados(ctx context.Context, u refs.US, rec *Recursos) []*Item {
	registrados := map[string]bool{}
	for _, r := range rec.Repos {
		if p, err := resolver(r.Worktree); err == nil {
			registrados[p] = true
		}
	}
	prefixo := refs.Exibir(u.Ref)
	var itens []*Item
	vistos := map[string]bool{}
	for _, r := range rec.Repos {
		if vistos[r.Repo] {
			continue
		}
		vistos[r.Repo] = true
		lista, err := l.git(ctx, r.Repo, "worktree", "list", "--porcelain")
		if err != nil {
			continue
		}
		type wt struct {
			caminho, branch string
			prunable        bool
		}
		var wts []*wt
		for _, linha := range strings.Split(lista, "\n") {
			if p, ok := strings.CutPrefix(linha, "worktree "); ok {
				wts = append(wts, &wt{caminho: p})
			} else if len(wts) > 0 {
				if b, ok := strings.CutPrefix(linha, "branch refs/heads/"); ok {
					wts[len(wts)-1].branch = b
				} else if linha == "prunable" || strings.HasPrefix(linha, "prunable ") {
					wts[len(wts)-1].prunable = true
				}
			}
		}
		for _, w := range wts {
			b := w.branch
			if w.prunable || !strings.HasPrefix(b, prefixo) {
				continue // prunable: a pasta já sumiu, não há o que preservar (o orq não faz prune)
			}
			if resto := b[len(prefixo):]; resto != "" && resto[0] >= '0' && resto[0] <= '9' {
				continue // TG-380 não é TG-38
			}
			rp, err := resolver(w.caminho)
			if err != nil || registrados[rp] || rp == mustResolver(r.Repo) {
				continue
			}
			itens = append(itens, &Item{Tipo: "worktree_nao_registrado", Alvo: fmt.Sprintf("%s (branch %s)", w.caminho, b), Estado: Preservado,
				Motivo: "não registrado no recursos.json, preservado (registre com orq recursos gravar --repo --worktree --branch)"})
		}
	}
	return itens
}

func mustResolver(p string) string {
	r, err := resolver(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return r
}
