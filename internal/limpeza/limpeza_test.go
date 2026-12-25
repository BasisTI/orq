package limpeza

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/BasisTI/orq/internal/pgteste"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/refs"
)

// Ferramentas falsas: herdr, gh e docker gravam o argv em log/<nome> e respondem com
// resp/<nome>/<chave>.out (stdout) ou .err (stderr, saída 1), onde a chave é o argv juntado por
// "_". O git é o de verdade, em repositórios temporários. Nenhum recurso real é tocado.
const scriptFalso = `#!/bin/sh
d='%DIR%'; t='%NOME%'
printf '%s\037' "$@" >> "$d/log/$t"; echo >> "$d/log/$t"
key=$(printf '%s_' "$@" | LC_ALL=C tr -c 'A-Za-z0-9_.-' '_')
if [ -f "$d/resp/$t/$key.err" ]; then cat "$d/resp/$t/$key.err" >&2; exit 1; fi
if [ -f "$d/resp/$t/$key.out" ]; then cat "$d/resp/$t/$key.out"; exit 0; fi
exit 0
`

var naoChave = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

func chave(args ...string) string { return naoChave.ReplaceAllString(strings.Join(args, "_")+"_", "_") }

type cen struct {
	t      *testing.T
	dir    string
	st     *central.Store
	banco  string
	l      *Limpador
	u      refs.US
	url    string
	origin string
	repo   string
	wt     string
	tip    string
	env    map[string]string
	coord  central.Coordenador
	ondaID int64
	// extras são panes do Herdr que não pertencem à US (outro board).
	extras []map[string]any
	// cwdPane é o diretório que o Herdr informa para os panes da US; vazio usa o worktree.
	cwdPane string
	semCwd  bool
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v em %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func novo(t *testing.T) *cen {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	dir := t.TempDir()
	c := &cen{t: t, dir: dir, u: refs.US{Projeto: "orq", Ref: 13}, url: "https://github.com/BasisTI/orq/pull/9", env: map[string]string{"HOME": dir}}
	for _, n := range []string{"herdr", "gh", "docker", "taiga"} {
		for _, sub := range []string{"log", "resp/" + n, "bin"} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		s := strings.NewReplacer("%DIR%", dir, "%NOME%", n).Replace(scriptFalso)
		p := filepath.Join(dir, "bin", n)
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
		c.env[enriquecer.VariavelBin[n]] = p
	}
	// Repositórios: origin (bare), repo (checkout principal) e o worktree da US.
	c.origin = filepath.Join(dir, "origin.git")
	c.repo = filepath.Join(dir, "repos", "orq")
	c.wt = filepath.Join(dir, "repos", "orq.TG-13")
	git(t, dir, "init", "-q", "--bare", "-b", "main", c.origin)
	git(t, dir, "init", "-q", "-b", "main", c.repo)
	git(t, c.repo, "remote", "add", "origin", c.origin)
	escrever(t, filepath.Join(c.repo, "a.txt"), "a\n")
	git(t, c.repo, "add", ".")
	git(t, c.repo, "commit", "-q", "-m", "base")
	git(t, c.repo, "push", "-q", "-u", "origin", "main")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13", c.wt)
	escrever(t, filepath.Join(c.wt, "b.txt"), "b\n")
	git(t, c.wt, "add", ".")
	git(t, c.wt, "commit", "-q", "-m", "feature")
	git(t, c.wt, "push", "-q", "-u", "origin", "TG-13")
	c.tip = git(t, c.wt, "rev-parse", "HEAD")

	c.banco = pgteste.Novo(t)
	st, err := central.Open(context.Background(), c.banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c.st = st
	c.coord, err = st.RegistrarCoord(context.Background(), central.Registro{Nome: "c", Pane: "wB:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(context.Background(), c.coord, central.NovaOnda{Titulo: "onda", Ate: "merge", US: []refs.US{c.u}})
	if err != nil {
		t.Fatal(err)
	}
	c.ondaID = o.ID
	if _, _, err := st.AdicionarMR(context.Background(), &c.coord, c.u, c.url); err != nil {
		t.Fatal(err)
	}
	raizes := Raizes{Trabalho: filepath.Join(dir, "trabalho"), Tmp: filepath.Join(dir, "tmp")}
	c.l = &Limpador{St: st, F: enriquecer.Ferramentas{Env: func(k string) string { return c.env[k] }, Timeout: 20 * time.Second}, Raizes: raizes, PaneProprio: "wA:p99", Cwd: dir}
	rec := &Recursos{Repos: []Repo{{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"}}, Panes: []string{"tg-13_executor"}, Aprovados: map[string]string{c.url: c.tip}}
	if _, err := rec.Gravar(raizes, c.u); err != nil {
		t.Fatal(err)
	}
	escrever(t, filepath.Join(raizes.PastaTrabalho(c.u), "pacote.md"), "x")
	escrever(t, filepath.Join(raizes.PastaTmp(c.u), "lixo", "f"), "x")
	c.mr("closed", true, c.tip)
	c.herdr(map[string]string{"wA:p2": "idle"})
	c.taiga("Done", true)
	return c
}

// taiga responde a leitura da US no board: o status e se ele é de US concluída.
func (c *cen) taiga(status string, fechada bool) {
	c.t.Helper()
	b, _ := json.Marshal(map[string]any{"subject": "titulo", "url": "https://taiga.example/project/orq/us/13",
		"status_extra_info": map[string]any{"name": status, "is_closed": fechada}})
	c.responder("taiga", string(b), "story", "get", "13", "--project", "orq", "--output", "json")
}

func escrever(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *cen) responder(nome, saida string, args ...string) {
	c.t.Helper()
	p := filepath.Join(c.dir, "resp", nome, chave(args...)+".out")
	if err := os.WriteFile(p, []byte(saida), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// mr responde a consulta da MR na forja: mesclada (state closed + merged) ou aberta.
func (c *cen) mr(state string, merged bool, head string) {
	c.t.Helper()
	b, _ := json.Marshal(map[string]any{"state": state, "merged": merged, "draft": false, "mergeable_state": "clean", "html_url": c.url,
		"head": map[string]string{"sha": head, "ref": "TG-13"}, "base": map[string]string{"ref": "main"}})
	c.responder("gh", string(b), "api", "repos/BasisTI/orq/pulls/9")
}

// herdr responde o snapshot: o pane do coordenador e os panes dados (id → status), todos
// chamados tg-13_executor, mais um pane de outra US que nunca pode ser fechado.
func (c *cen) herdr(panes map[string]string) {
	c.t.Helper()
	ps := []map[string]any{
		{"pane_id": "wB:p1", "workspace_id": "wB", "agent": "claude", "agent_status": "idle", "name": "orq-coordenador"},
		{"pane_id": "wA:p7", "workspace_id": "wA", "agent": "claude", "agent_status": "idle", "name": "tg-130_executor"},
	}
	ps = append(ps, c.extras...)
	ids := make([]string, 0, len(panes))
	for id := range panes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		p := map[string]any{"pane_id": id, "workspace_id": "wA", "agent": "claude", "agent_status": panes[id], "name": "tg-13_executor"}
		if !c.semCwd {
			cwd := c.cwdPane
			if cwd == "" {
				cwd = c.wt
			}
			p["cwd"], p["foreground_cwd"] = cwd, cwd
		}
		ps = append(ps, p)
	}
	b, _ := json.Marshal(map[string]any{"result": map[string]any{"type": "session_snapshot", "snapshot": map[string]any{"panes": ps, "agents": ps, "workspaces": []any{}}}})
	c.responder("herdr", string(b), "api", "snapshot")
}

// docker responde a listagem de cada tipo (contêiner, rede, volume, imagem) para o rótulo.
func (c *cen) docker(chaveRotulo, valor string, ids ...string) {
	c.t.Helper()
	for i, rd := range recursosDocker {
		args := append(append([]string(nil), rd.listar...), "--filter", "label="+chaveRotulo+"="+valor)
		c.responder("docker", ids[i]+"\n", args...)
		if ids[i] != "" {
			id := strings.Fields(ids[i])[0]
			c.responder("docker", valor+"\n", rd.inspect, "inspect", "--format", fmt.Sprintf(rd.rotulo, chaveRotulo), id)
		}
	}
}

// dockerIds é o de uma US com um recurso de cada tipo.
func (c *cen) dockerUS() {
	c.docker("orq.us", "orq/13", "abcdef123456 orq-13-pg", "112233445566 orq-13_default", "orq-13_dados", "sha256:aabbccddeeff00112233")
}

func (c *cen) chamadas(nome string) [][]string {
	c.t.Helper()
	p := filepath.Join(c.dir, "log", nome)
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		c.t.Fatal(err)
	}
	_ = os.Remove(p)
	var out [][]string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		out = append(out, strings.Split(strings.TrimSuffix(l, "\x1f"), "\x1f"))
	}
	return out
}

// escritas filtra as chamadas que mudam algo (fechar pane, remover no Docker).
func (c *cen) escritas(nome string) []string {
	var out []string
	for _, ch := range c.chamadas(nome) {
		j := strings.Join(ch, " ")
		switch nome {
		case "herdr":
			if strings.HasPrefix(j, "pane close") {
				out = append(out, j)
			}
		case "docker":
			if !strings.Contains(j, " ls") && !strings.Contains(j, "inspect") && !strings.HasPrefix(j, "ps") && !strings.Contains(j, "--filter") {
				out = append(out, j)
			}
		}
	}
	return out
}

// mergeNaMain integra a branch em main no origin, por merge ou por squash, e apaga a remota.
func (c *cen) mergeNaMain(squash, apagarRemota bool) {
	c.t.Helper()
	if squash {
		git(c.t, c.repo, "merge", "-q", "--squash", "TG-13")
		git(c.t, c.repo, "commit", "-q", "-m", "squash")
	} else {
		git(c.t, c.repo, "merge", "-q", "--no-ff", "-m", "merge", "TG-13")
	}
	git(c.t, c.repo, "push", "-q", "origin", "main")
	if apagarRemota {
		git(c.t, c.repo, "push", "-q", "origin", "--delete", "TG-13")
	}
}

// aprovar regrava o head aprovado da MR no recursos.json.
func (c *cen) aprovar(sha string) {
	c.t.Helper()
	rec, err := LerRecursos(c.l.Raizes.Arquivo(c.u), c.u)
	if err != nil {
		c.t.Fatal(err)
	}
	if sha == "" {
		rec.Aprovados = nil
	} else {
		rec.Aprovados = map[string]string{c.url: sha}
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		c.t.Fatal(err)
	}
}

func existe(p string) bool { _, err := os.Lstat(p); return err == nil }

func (c *cen) limpar(dry bool) Resultado {
	c.t.Helper()
	r, err := c.l.Limpar(context.Background(), &c.coord, c.u, Opcoes{DryRun: dry})
	if err != nil {
		c.t.Fatal(err)
	}
	return r
}

func estados(r Resultado) map[string]string {
	m := map[string]string{}
	for _, i := range r.Itens {
		m[i.Tipo+" "+i.Alvo] = i.Estado
	}
	return m
}

func (c *cen) estadoDe(r Resultado, tipo string) []*Item {
	var out []*Item
	for _, i := range r.Itens {
		if i.Tipo == tipo {
			out = append(out, i)
		}
	}
	return out
}

func (c *cen) tipos() []string {
	es, err := c.st.Diario(context.Background(), nil, central.FiltroDiario{US: &c.u})
	if err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Tipo+" "+string(e.Detalhe))
	}
	return out
}

func (c *cen) trabalho() string { return c.l.Raizes.PastaTrabalho(c.u) }
func (c *cen) tmp() string      { return c.l.Raizes.PastaTmp(c.u) }

func TestLimparTudoNoMerge(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	r := c.limpar(false)
	if r.Recusa != "" || !r.Completa || !r.Agiu {
		t.Fatalf("resultado = %+v %s", r, estados(r))
	}
	for _, i := range r.Itens {
		if i.Estado != Removido {
			t.Errorf("%s %s: %s %s", i.Tipo, i.Alvo, i.Estado, i.Motivo)
		}
	}
	for _, p := range []string{c.wt, c.tmp(), c.trabalho()} {
		if existe(p) {
			t.Errorf("%s ainda existe", p)
		}
	}
	if git(t, c.repo, "branch", "--list", "TG-13") != "" {
		t.Error("branch local ficou")
	}
	if git(t, c.repo, "ls-remote", "origin", "refs/heads/TG-13") != "" {
		t.Error("branch remota ficou")
	}
	if got := c.escritas("herdr"); len(got) != 1 || got[0] != "pane close wA:p2" {
		t.Errorf("herdr = %v", got)
	}
	want := []string{"rm -f -v abcdef123456", "network rm 112233445566", "volume rm orq-13_dados", "rmi sha256:aabbccddeeff00112233"}
	if got := c.escritas("docker"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("docker = %v", got)
	}
	tipos := strings.Join(c.tipos(), "\n")
	for _, w := range []string{"limpar.removido", `"tipo":"worktree"`, `"tipo":"docker_volume"`} {
		if !strings.Contains(tipos, w) {
			t.Errorf("diário sem %s:\n%s", w, tipos)
		}
	}
}

func TestLimparSquashConferePorConteudo(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(true, true)
	// O head da forja não é o da branch local: a conferência cai no conteúdo.
	c.aprovar(strings.Repeat("0", 40))
	c.mr("closed", true, strings.Repeat("0", 40))
	r := c.limpar(false)
	if r.Recusa != "" || !r.Completa {
		t.Fatalf("squash: %+v %s", r, estados(r))
	}
	if existe(c.wt) || git(t, c.repo, "branch", "--list", "TG-13") != "" {
		t.Error("worktree ou branch local ficou")
	}
}

func TestLimparSquashComMudancaDepoisNaMainPreserva(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(true, true)
	// Alguém mexeu no mesmo arquivo na main depois do squash: não dá para provar o conteúdo.
	escrever(t, filepath.Join(c.repo, "b.txt"), "b mudou\n")
	git(t, c.repo, "commit", "-q", "-am", "depois")
	git(t, c.repo, "push", "-q", "origin", "main")
	c.aprovar(strings.Repeat("0", 40))
	c.mr("closed", true, strings.Repeat("0", 40))
	r := c.limpar(false)
	if r.Completa || !existe(c.wt) {
		t.Fatalf("devia preservar: %s", estados(r))
	}
}

func TestLimparMRAbertaRecusa(t *testing.T) {
	c := novo(t)
	c.mr("open", false, c.tip)
	c.dockerUS()
	r := c.limpar(false)
	if !strings.Contains(r.Recusa, "MR não mesclada") || r.Agiu || len(r.Itens) != 0 {
		t.Fatalf("resultado = %+v", r)
	}
	if !existe(c.wt) || !existe(c.tmp()) || !existe(c.trabalho()) {
		t.Error("algo foi removido")
	}
	if len(c.escritas("herdr"))+len(c.escritas("docker")) != 0 {
		t.Error("escreveu no Herdr ou no Docker")
	}
	if !strings.Contains(strings.Join(c.tipos(), "\n"), "limpar.recusada") {
		t.Error("sem evento limpar.recusada")
	}
}

func TestLimparHeadDiferenteDoAprovado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	rec, _ := LerRecursos(c.l.Raizes.Arquivo(c.u), c.u)
	rec.Aprovados = map[string]string{c.url: "1111111"}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	if !strings.Contains(r.Recusa, "não é o aprovado") || existe(c.trabalho()) == false {
		t.Fatalf("resultado = %+v", r)
	}
	// Com o head aprovado certo (prefixo), segue.
	rec.Aprovados[c.url] = c.tip[:10]
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	if r := c.limpar(false); r.Recusa != "" || !r.Completa {
		t.Fatalf("com o aprovado certo: %+v", r)
	}
}

func TestLimparSemRecursosOuSemMR(t *testing.T) {
	c := novo(t)
	if err := os.Remove(c.l.Raizes.Arquivo(c.u)); err != nil {
		t.Fatal(err)
	}
	if r := c.limpar(false); !strings.Contains(r.Recusa, "sem recursos gravados") {
		t.Fatalf("sem recursos: %+v", r)
	}
}

func TestLimparArvoreSuja(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	escrever(t, filepath.Join(c.wt, "novo.txt"), "não commitado")
	r := c.limpar(false)
	wt := c.estadoDe(r, "worktree")[0]
	if wt.Estado != Preservado || !strings.Contains(wt.Motivo, "árvore suja") {
		t.Fatalf("worktree = %+v", wt)
	}
	if bl := c.estadoDe(r, "branch_local")[0]; bl.Estado != Preservado {
		t.Errorf("branch local = %+v", bl)
	}
	if tr := c.estadoDe(r, "pasta_trabalho")[0]; tr.Estado != Preservado || !existe(c.trabalho()) {
		t.Errorf("a pasta de trabalho some com recursos por limpar: %+v", tr)
	}
	// O que não depende do worktree segue: o TMPDIR e o pane.
	if existe(c.tmp()) || len(c.escritas("herdr")) != 1 {
		t.Error("o TMPDIR e o pane eram para sair")
	}
	if !existe(filepath.Join(c.wt, "novo.txt")) || r.Completa {
		t.Error("o worktree sujo foi tocado")
	}
	if !strings.Contains(strings.Join(c.tipos(), "\n"), "limpar.preservado") {
		t.Error("sem evento limpar.preservado")
	}
}

func TestLimparCommitNaoEnviado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	escrever(t, filepath.Join(c.wt, "so-local.txt"), "só aqui")
	git(t, c.wt, "add", ".")
	git(t, c.wt, "commit", "-q", "-m", "local")
	r := c.limpar(false)
	wt := c.estadoDe(r, "worktree")[0]
	if wt.Estado != Preservado || !strings.Contains(wt.Motivo, "não enviado") {
		t.Fatalf("worktree = %+v", wt)
	}
	if bl := c.estadoDe(r, "branch_local")[0]; bl.Estado != Preservado || git(t, c.repo, "branch", "--list", "TG-13") == "" {
		t.Errorf("branch local = %+v", bl)
	}
	if !existe(filepath.Join(c.wt, "so-local.txt")) {
		t.Error("o commit local sumiu")
	}
}

func TestLimparBranchRemotaComCommitDepoisDoMerge(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	// Mais um commit na branch remota depois do merge: a remota não pode ser apagada.
	escrever(t, filepath.Join(c.wt, "depois.txt"), "d")
	git(t, c.wt, "add", ".")
	git(t, c.wt, "commit", "-q", "-m", "depois")
	git(t, c.wt, "push", "-q", "origin", "TG-13")
	r := c.limpar(false)
	if br := c.estadoDe(r, "branch_remota")[0]; br.Estado != Preservado {
		t.Fatalf("branch remota = %+v", br)
	}
	if git(t, c.repo, "ls-remote", "origin", "refs/heads/TG-13") == "" {
		t.Error("a remota foi apagada")
	}
}

func TestLimparAgenteWorking(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.herdr(map[string]string{"wA:p2": "working"})
	c.dockerUS()
	r := c.limpar(false)
	if r.Agiu || r.Completa {
		t.Fatalf("resultado = %s", estados(r))
	}
	p := c.estadoDe(r, "pane")[0]
	if p.Estado != Preservado || !strings.Contains(p.Motivo, "working") {
		t.Fatalf("pane = %+v", p)
	}
	for _, p := range []string{c.wt, c.tmp(), c.trabalho()} {
		if !existe(p) {
			t.Errorf("%s foi removido com o agente trabalhando", p)
		}
	}
	if len(c.escritas("herdr"))+len(c.escritas("docker")) != 0 {
		t.Error("escreveu no Herdr ou no Docker")
	}
	// Só os panes da US entram: o tg-130 e o do coordenador nunca aparecem como alvo de fechar.
	if n := len(c.estadoDe(r, "pane")); n != 1 {
		t.Errorf("%d panes no plano, queria 1", n)
	}
}

func TestLimparNuncaFechaOPaneProprioNemOCoordenador(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.l.PaneProprio = "wA:p2"
	r := c.limpar(false)
	if p := c.estadoDe(r, "pane")[0]; p.Estado != Preservado || !strings.Contains(p.Motivo, "roda este comando") {
		t.Fatalf("pane = %+v", p)
	}
	if len(c.escritas("herdr")) != 0 {
		t.Error("fechou o próprio pane")
	}
}

func TestLimparDockerDeOutraUS(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	// O contêiner listado carrega, na hora da conferência, o rótulo de outra US.
	rd := recursosDocker[0]
	c.responder("docker", "orq/99\n", rd.inspect, "inspect", "--format", fmt.Sprintf(rd.rotulo, "orq.us"), "abcdef123456")
	r := c.limpar(false)
	d := c.estadoDe(r, "docker_container")[0]
	if d.Estado != Preservado || !strings.Contains(d.Motivo, "orq/99") {
		t.Fatalf("contêiner = %+v", d)
	}
	for _, e := range c.escritas("docker") {
		if strings.Contains(e, "abcdef123456") {
			t.Errorf("removeu o contêiner de outra US: %s", e)
		}
	}
	if r.Completa || !existe(c.trabalho()) {
		t.Error("a pasta de trabalho some com recurso preservado")
	}
}

func TestLimparNuncaUsaPrune(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	c.limpar(false)
	for _, ch := range c.chamadas("docker") {
		if strings.Contains(strings.Join(ch, " "), "prune") {
			t.Fatalf("prune: %v", ch)
		}
	}
}

func TestLimparCaminhosForaDasRaizes(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	vitima := filepath.Join(c.dir, "vitima")
	escrever(t, filepath.Join(vitima, "importante"), "x")

	// 1. recursos.json declara uma pasta temporária fora da raiz.
	arq := c.l.Raizes.Arquivo(c.u)
	var rec map[string]any
	b, _ := os.ReadFile(arq)
	_ = json.Unmarshal(b, &rec)
	rec["tmp"] = vitima
	b, _ = json.Marshal(rec)
	if err := os.WriteFile(arq, b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	if tmp := c.estadoDe(r, "pasta_tmp")[0]; tmp.Estado != Preservado || !strings.Contains(tmp.Motivo, "fora do caminho") {
		t.Fatalf("tmp declarado fora = %+v", tmp)
	}
	if !existe(filepath.Join(vitima, "importante")) {
		t.Fatal("apagou fora da raiz")
	}
}

func TestLimparSymlinks(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	vitima := filepath.Join(c.dir, "vitima")
	escrever(t, filepath.Join(vitima, "importante"), "x")

	// O TMPDIR da US é um link para fora.
	if err := os.RemoveAll(c.tmp()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(vitima, c.tmp()); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	if tmp := c.estadoDe(r, "pasta_tmp")[0]; tmp.Estado != Preservado || !strings.Contains(tmp.Motivo, "link simbólico") {
		t.Fatalf("tmp symlink = %+v", tmp)
	}
	if !existe(filepath.Join(vitima, "importante")) {
		t.Fatal("seguiu o link")
	}

	// O pai (<tmp>/<projeto>) é um link: o caminho resolve para fora de <raiz>/<projeto>/TG-ref.
	if err := os.Remove(c.tmp()); err != nil {
		t.Fatal(err)
	}
	pai := filepath.Dir(c.tmp())
	if err := os.RemoveAll(pai); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vitima, "TG-13"), 0o755); err != nil {
		t.Fatal(err)
	}
	escrever(t, filepath.Join(vitima, "TG-13", "dentro"), "x")
	if err := os.Symlink(vitima, pai); err != nil {
		t.Fatal(err)
	}
	r = c.limpar(false)
	if tmp := c.estadoDe(r, "pasta_tmp")[0]; tmp.Estado != Preservado || !strings.Contains(tmp.Motivo, "fora de") {
		t.Fatalf("tmp com pai symlink = %+v", tmp)
	}
	if !existe(filepath.Join(vitima, "TG-13", "dentro")) {
		t.Fatal("apagou através do link do pai")
	}
}

func TestPastaSeguraRecusaVazioRelativoERaizInvalida(t *testing.T) {
	u := refs.US{Projeto: "orq", Ref: 13}
	for _, c := range []struct{ raiz, caminho string }{{"", "/x/orq/TG-13"}, {"/tmp", ""}, {"rel", "rel/orq/TG-13"}, {"/tmp", "tmp/orq/TG-13"}} {
		if existe, motivo := pastaSegura(c.raiz, c.caminho, u); existe || motivo == "" {
			t.Errorf("%q %q: existe=%v motivo=%q", c.raiz, c.caminho, existe, motivo)
		}
	}
	for _, v := range []string{"/", "", "relativo"} {
		_, err := RaizesDe(func(k string) string {
			return map[string]string{"ORQ_TMP_DIR": v, "ORQ_TRABALHO_DIR": "/t", "HOME": "/h"}[k]
		})
		if v == "" {
			continue // vazio usa o padrão
		}
		if err == nil {
			t.Errorf("raiz %q devia ser recusada", v)
		}
	}
}

func TestLimparWorktreeComCwdDentro(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.l.Cwd = filepath.Join(c.wt)
	r := c.limpar(false)
	if wt := c.estadoDe(r, "worktree")[0]; wt.Estado != Preservado || !strings.Contains(wt.Motivo, "dentro do worktree") {
		t.Fatalf("worktree = %+v", wt)
	}
}

func TestLimparNaoRemoveOCheckoutPrincipal(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	rec, _ := LerRecursos(c.l.Raizes.Arquivo(c.u), c.u)
	rec.Repos[0].Worktree = c.repo
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	if wt := c.estadoDe(r, "worktree")[0]; wt.Estado != Preservado || !existe(c.repo) {
		t.Fatalf("worktree = %+v", wt)
	}
}

func TestDryRunListaExatamenteOQueSeriaRemovido(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(true, false)
	c.dockerUS()
	antes := c.tipos()
	dry := c.limpar(true)
	if !dry.DryRun || dry.Agiu {
		t.Fatalf("dry = %+v", dry)
	}
	for _, p := range []string{c.wt, c.tmp(), c.trabalho()} {
		if !existe(p) {
			t.Fatalf("o dry-run removeu %s", p)
		}
	}
	if len(c.escritas("herdr"))+len(c.escritas("docker")) != 0 {
		t.Fatal("o dry-run escreveu no Herdr ou no Docker")
	}
	if git(t, c.repo, "branch", "--list", "TG-13") == "" || git(t, c.repo, "ls-remote", "origin", "refs/heads/TG-13") == "" {
		t.Fatal("o dry-run apagou branch")
	}
	if len(c.tipos()) != len(antes) {
		t.Fatal("o dry-run gravou no diário")
	}
	plano := map[string]bool{}
	for _, i := range dry.Itens {
		if i.Estado == Remover {
			plano[i.Tipo+" "+i.Alvo] = true
		}
	}
	if len(plano) < 8 {
		t.Fatalf("plano pequeno: %v", plano)
	}
	real := c.limpar(false)
	feito := map[string]bool{}
	for _, i := range real.Itens {
		if i.Estado == Removido {
			feito[i.Tipo+" "+i.Alvo] = true
		}
	}
	if fmt.Sprint(sortado(plano)) != fmt.Sprint(sortado(feito)) {
		t.Fatalf("dry-run != real\n dry: %v\nreal: %v", sortado(plano), sortado(feito))
	}
}

func sortado(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestDryRunMostraPreservadoPorDependencia(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	escrever(t, filepath.Join(c.wt, "sujo"), "x")
	r := c.limpar(true)
	for _, i := range r.Itens {
		if i.Tipo == "pasta_trabalho" && i.Estado != Preservado {
			t.Errorf("o dry-run promete remover a pasta de trabalho com recursos preservados: %+v", i)
		}
	}
}

func TestRecursosValidar(t *testing.T) {
	u := refs.US{Projeto: "orq", Ref: 13}
	ok := func() *Recursos {
		return &Recursos{Versao: 1, Projeto: "orq", Ref: 13, Repos: []Repo{{Repo: "/r", Worktree: "/w", Branch: "TG-13"}}, Panes: []string{"tg-13_executor"}}
	}
	if err := ok().Validar(u); err != nil {
		t.Fatal(err)
	}
	for nome, mut := range map[string]func(*Recursos){
		"worktree relativo":  func(r *Recursos) { r.Repos[0].Worktree = "w" },
		"branch com ..":      func(r *Recursos) { r.Repos[0].Branch = "a..b" },
		"branch com opção":   func(r *Recursos) { r.Repos[0].Branch = "--delete" },
		"pane com espaço":    func(r *Recursos) { r.Panes = []string{"a b"} },
		"outra US":           func(r *Recursos) { r.Ref = 14 },
		"versão":             func(r *Recursos) { r.Versao = 9 },
		"aprovado não é sha": func(r *Recursos) { r.Aprovados = map[string]string{"https://github.com/a/b/pull/1": "zz"} },
	} {
		r := ok()
		mut(r)
		if err := r.Validar(u); err == nil {
			t.Errorf("%s: aceitou", nome)
		}
	}
}

func TestLigadaPeloAmbiente(t *testing.T) {
	for v, want := range map[string]bool{"": true, "1": true, "sim": true, "0": false, "false": false, "OFF": false, "não": false, " nao ": false} {
		if got := LigadaPeloAmbiente(func(string) string { return v }); got != want {
			t.Errorf("%q = %v", v, got)
		}
	}
}

// --- limpeza automática no daemon ---

func (c *cen) mesclarNoBanco() {
	c.t.Helper()
	if err := c.st.GravarMR(context.Background(), c.url, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
		c.t.Fatal(err)
	}
	if _, _, err := c.st.AtualizarStatus(context.Background(), &c.coord, c.u, central.MudancaStatus{Status: "done"}); err != nil {
		c.t.Fatal(err)
	}
}

func TestAutoLimpaNoMergeEEncerraAOnda(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	c.docker("orq.onda", fmt.Sprint(c.ondaID), "", "", "onda-vol", "")
	var linhas []string
	a := &Auto{L: c.l, Log: func(f string, args ...any) { linhas = append(linhas, fmt.Sprintf(f, args...)) }}

	// MR ainda não mesclada no cache: nada acontece.
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !existe(c.wt) || len(c.escritas("herdr")) != 0 {
		t.Fatal("agiu sem MR mesclada")
	}

	c.mesclarNoBanco()
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if existe(c.wt) || existe(c.trabalho()) || existe(c.tmp()) {
		t.Fatalf("a limpeza automática não terminou: %v", linhas)
	}
	o, err := c.st.VerOnda(context.Background(), c.ondaID)
	if err != nil {
		t.Fatal(err)
	}
	if o.EncerradaEm == nil {
		t.Fatalf("a onda não foi encerrada: %v", linhas)
	}
	docker := strings.Join(c.escritas("docker"), "|")
	if !strings.Contains(docker, "volume rm orq-13_dados") || !strings.Contains(docker, "volume rm onda-vol") {
		t.Errorf("docker = %s", docker)
	}
	es, _ := c.st.Diario(context.Background(), nil, central.FiltroDiario{OndaID: c.ondaID})
	tipos := ""
	for _, e := range es {
		tipos += e.Tipo + "\n"
	}
	for _, w := range []string{"onda.encerrar", "limpar.onda", "limpar.removido"} {
		if !strings.Contains(tipos, w) {
			t.Errorf("diário sem %s", w)
		}
	}
	// Ciclo de novo: nada a fazer, sem eventos novos.
	n := len(es)
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if es2, _ := c.st.Diario(context.Background(), nil, central.FiltroDiario{OndaID: c.ondaID}); len(es2) != n {
		t.Errorf("eventos repetidos: %d → %d", n, len(es2))
	}
}

func TestAutoNaoRepeteEventoNemTentaAntesDoReintento(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.mesclarNoBanco()
	c.herdr(map[string]string{"wA:p2": "working"})
	agora := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	a := &Auto{L: c.l, Agora: func() time.Time { return agora }}
	rodar := func() int {
		if err := a.Ciclo(context.Background()); err != nil {
			t.Fatal(err)
		}
		return len(c.tipos())
	}
	n1 := rodar()
	if n1 == 0 || !existe(c.wt) {
		t.Fatalf("1º ciclo: %d eventos", n1)
	}
	chamadasAntes := len(c.chamadas("herdr"))
	if n := rodar(); n != n1 || len(c.chamadas("herdr")) != 0 {
		t.Errorf("tentou de novo antes do reintento (eventos %d → %d, herdr %d→)", n1, n, chamadasAntes)
	}
	agora = agora.Add(6 * time.Minute)
	if n := rodar(); n != n1 {
		t.Errorf("repetiu o mesmo desfecho no diário: %d → %d", n1, n)
	}
	// O agente para: o próximo ciclo (depois do reintento) termina o serviço.
	c.herdr(map[string]string{"wA:p2": "idle"})
	agora = agora.Add(6 * time.Minute)
	rodar()
	if existe(c.wt) || existe(c.trabalho()) {
		t.Error("não limpou depois que o agente parou")
	}
}

func TestAutoIgnoraUSSemRecursos(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.mesclarNoBanco()
	if err := os.Remove(c.l.Raizes.Arquivo(c.u)); err != nil {
		t.Fatal(err)
	}
	a := &Auto{L: c.l}
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !existe(c.wt) || len(c.tipos()) != 0 && strings.Contains(strings.Join(c.tipos(), ""), "limpar.") {
		t.Fatal("agiu numa US sem recursos gravados")
	}
}

func TestAutoNaoEncerraOndaDePlano(t *testing.T) {
	c := novo(t)
	o, err := c.st.CriarOnda(context.Background(), c.coord, central.NovaOnda{Titulo: "p", Ate: "plano", US: []refs.US{{Projeto: "orq", Ref: 77}}})
	if err == nil {
		_ = o
	}
	// A US 13 está na onda aberta de merge; criar outra com a 77 só falha se a 77 já estiver em onda aberta.
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.st.AtualizarStatus(context.Background(), &c.coord, refs.US{Projeto: "orq", Ref: 77}, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	a := &Auto{L: c.l}
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	o2, _ := c.st.VerOnda(context.Background(), o.ID)
	if o2.EncerradaEm != nil {
		t.Fatal("encerrou onda de plano sozinho")
	}
}

// --- achados da revisão r1 ---

// F1: o plano foi montado, a US foi reaberta (mesmo worktree em branch nova, MR nova, recursos
// regravados, evidência nova no TMPDIR) e só então a execução rodou: nada da geração nova some.
func TestReaberturaDepoisDoPlanoPreservaAGeracaoNova(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.l.aposPlano = func() {
		git(t, c.wt, "checkout", "-q", "-b", "TG-13-correcao")
		escrever(t, filepath.Join(c.wt, "correcao.txt"), "c")
		git(t, c.wt, "add", ".")
		git(t, c.wt, "commit", "-q", "-m", "correção")
		if _, _, err := c.st.AdicionarMR(context.Background(), &c.coord, c.u, "https://github.com/BasisTI/orq/pull/10"); err != nil {
			t.Fatal(err)
		}
		rec := &Recursos{Repos: []Repo{{Repo: c.repo, Worktree: c.wt, Branch: "TG-13-correcao"}}, Panes: []string{"tg-13_executor"}}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		escrever(t, filepath.Join(c.tmp(), "evidencia-nova"), "e")
	}
	r := c.limpar(false)
	if r.Agiu {
		t.Fatalf("removeu algo de um plano velho: %s", estados(r))
	}
	for _, p := range []string{c.wt, c.l.Raizes.Arquivo(c.u), filepath.Join(c.tmp(), "evidencia-nova")} {
		if !existe(p) {
			t.Errorf("%s sumiu", p)
		}
	}
	if len(c.escritas("herdr")) != 0 {
		t.Error("fechou pane com o plano velho")
	}
	if b := git(t, c.wt, "symbolic-ref", "--short", "HEAD"); b != "TG-13-correcao" {
		t.Errorf("branch = %s", b)
	}
	for _, i := range r.Itens {
		if i.Estado == Preservado && !strings.Contains(i.Motivo, "mudou") && !strings.Contains(i.Motivo, "ficou") {
			t.Errorf("motivo estranho: %+v", i)
		}
	}
}

// F1, variante: só o worktree muda de branch (sem regravar o arquivo): a identidade é reconferida.
func TestWorktreeEmOutraBranchNaHoraDeRemover(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.l.aposPlano = func() { git(t, c.wt, "checkout", "-q", "-b", "outra") }
	r := c.limpar(false)
	if wt := c.estadoDe(r, "worktree")[0]; wt.Estado != Preservado || !existe(c.wt) {
		t.Fatalf("worktree = %+v", wt)
	}
}

// F2: um pane com nome parecido, de outro board e fora do recursos.json, nunca é fechado.
func TestPaneDeOutroBoardNaoEFechado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.extras = []map[string]any{
		{"pane_id": "wOutro:p1", "workspace_id": "wOutro", "agent": "claude", "agent_status": "idle", "name": "tg-13_revisor"},
		{"pane_id": "wOutro:p2", "workspace_id": "wOutro", "agent": "claude", "agent_status": "idle", "name": "orq-tg-13_executor"},
	}
	c.herdr(map[string]string{"wA:p2": "idle"})
	r := c.limpar(false)
	if got := c.escritas("herdr"); len(got) != 1 || got[0] != "pane close wA:p2" {
		t.Fatalf("panes fechados = %v", got)
	}
	if n := len(c.estadoDe(r, "pane")); n != 1 {
		t.Errorf("%d panes no plano", n)
	}
}

// F3: o TMPDIR que o orq recursos gravar publica existe antes de o worker começar.
func TestTmpExisteDepoisDeGravar(t *testing.T) {
	raizes := Raizes{Trabalho: filepath.Join(t.TempDir(), "t"), Tmp: filepath.Join(t.TempDir(), "tmp")}
	u := refs.US{Projeto: "orq", Ref: 13}
	rec := &Recursos{}
	if _, err := rec.Gravar(raizes, u); err != nil {
		t.Fatal(err)
	}
	d, err := os.MkdirTemp(raizes.PastaTmp(u), "worker-")
	if err != nil {
		t.Fatalf("MkdirTemp no TMPDIR publicado: %v", err)
	}
	if st, _ := os.Stat(raizes.PastaTmp(u)); st.Mode().Perm() != 0o700 {
		t.Errorf("modo %v", st.Mode())
	}
	_ = d
}

// F4: sem head aprovado registrado, a limpeza recusa, mesmo com o conteúdo integrado.
func TestSemAprovadoRecusa(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.aprovar("")
	r := c.limpar(false)
	if !strings.Contains(r.Recusa, "sem head aprovado") || r.Agiu {
		t.Fatalf("resultado = %+v", r)
	}
	for _, p := range []string{c.wt, c.tmp(), c.trabalho()} {
		if !existe(p) {
			t.Errorf("%s removido sem aprovação", p)
		}
	}
	if len(c.escritas("herdr")) != 0 {
		t.Error("fechou pane sem aprovação")
	}
}

// F5: Docker da onda que falha não deixa a onda fechada sem nova tentativa.
func TestOndaSegueAbertaAteODockerLimpar(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.docker("orq.onda", fmt.Sprint(c.ondaID), "", "", "onda-volume", "")
	c.mesclarNoBanco()
	err := os.WriteFile(filepath.Join(c.dir, "resp", "docker", chave("volume", "rm", "onda-volume")+".err"), []byte("volume is in use"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	agora := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	a := &Auto{L: c.l, Agora: func() time.Time { return agora }}
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	o, _ := c.st.VerOnda(context.Background(), c.ondaID)
	if o.EncerradaEm != nil {
		t.Fatal("encerrou a onda com o Docker dela falhando")
	}
	if !strings.Contains(strings.Join(c.escritas("docker"), "|"), "volume rm onda-volume") {
		t.Fatal("não tentou remover")
	}
	// Antes do reintento, nada de nova tentativa; depois dele, com o erro resolvido, fecha.
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(c.escritas("docker")) != 0 {
		t.Error("tentou antes do reintento")
	}
	if err := os.Remove(filepath.Join(c.dir, "resp", "docker", chave("volume", "rm", "onda-volume")+".err")); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(6 * time.Minute)
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	o, _ = c.st.VerOnda(context.Background(), c.ondaID)
	if o.EncerradaEm == nil || !strings.Contains(strings.Join(c.escritas("docker"), "|"), "volume rm onda-volume") {
		t.Fatalf("onda = %+v", o)
	}
}

// --- achado F1 da revisão r2: exclusão mútua entre a limpeza e a reabertura ---

// reabrirDuranteItem segura a limpeza no momento de executar um item do tipo dado (ou, com
// espera != nil, dentro do próprio comando), reabre a US de outro lado e confere que a reabertura
// espera a limpeza terminar: o worktree novo só nasce depois, e nada da rodada nova é apagado.
func (c *cen) reabrirDuranteItem(tipo string, preparar func(), segurar func(liberar func())) {
	c.t.Helper()
	c.mergeNaMain(false, false)
	c.dockerUS()
	if preparar != nil {
		preparar()
	}
	parado, soltar := make(chan struct{}), make(chan struct{})
	var uma sync.Once
	if segurar == nil {
		c.l.antesDoItem = func(i *Item) {
			if i.Tipo == tipo {
				uma.Do(func() { close(parado); <-soltar })
			}
		}
	} else {
		segurar(func() { close(soltar) })
	}
	feito := make(chan Resultado, 1)
	var limparTerminou atomic.Bool
	go func() {
		r, err := c.l.Limpar(context.Background(), &c.coord, c.u, Opcoes{})
		if err != nil {
			c.t.Error(err)
		}
		limparTerminou.Store(true)
		feito <- r
	}()
	if segurar == nil {
		<-parado
	} else {
		esperarArquivo(c.t, filepath.Join(c.dir, "git.parado"))
	}
	reaberta := make(chan *Recursos, 1)
	var reabriuAntes atomic.Bool
	go func() {
		rec, _, err := c.l.Reabrir(context.Background(), &c.coord, c.u)
		if err != nil {
			c.t.Error(err)
		}
		reabriuAntes.Store(!limparTerminou.Load())
		reaberta <- rec
	}()
	select {
	case <-reaberta:
		c.t.Fatal("a reabertura não esperou a limpeza em andamento")
	case <-time.After(400 * time.Millisecond):
	}
	if segurar == nil {
		close(soltar)
	} else {
		segurar(nil)
	}
	r := <-feito
	rec := <-reaberta
	if reabriuAntes.Load() {
		c.t.Error("a reabertura terminou antes da limpeza")
	}
	if !r.Completa {
		c.t.Errorf("a limpeza da geração antiga devia terminar inteira: %s", estados(r))
	}
	if rec == nil || rec.Geracao != 1 || len(rec.MRsEncerradas) != 1 {
		c.t.Fatalf("recursos reabertos = %+v", rec)
	}
	// Só agora o coordenador recria o worktree (caminho novo) e grava a rodada nova.
	novoWt := c.wt + "-r2"
	git(c.t, c.repo, "worktree", "add", "-q", "-b", "TG-13-r2", novoWt)
	rec.Repos = []Repo{{Repo: c.repo, Worktree: novoWt, Branch: "TG-13-r2"}}
	rec.Panes = []string{"tg-13_executor"}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		c.t.Fatal(err)
	}
	escrever(c.t, filepath.Join(c.tmp(), "evidencia-nova"), "e")
	// Reaberta e sem MR nova ligada: a limpeza recusa e não toca em nada.
	r2 := c.limpar(false)
	if !strings.Contains(r2.Recusa, "reaberta") || !existe(novoWt) || !existe(filepath.Join(c.tmp(), "evidencia-nova")) || !existe(c.l.Raizes.Arquivo(c.u)) {
		c.t.Fatalf("depois da reabertura: %+v", r2)
	}
}

func esperarArquivo(t *testing.T, p string) {
	t.Helper()
	limite := time.Now().Add(10 * time.Second)
	for !existe(p) {
		if time.Now().After(limite) {
			t.Fatalf("esperando %s", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReaberturaEsperaALimpezaEmCadaTipoDeItem(t *testing.T) {
	for _, tipo := range []string{"pane", "worktree", "pasta_tmp", "docker_volume", "pasta_trabalho"} {
		t.Run(tipo, func(t *testing.T) {
			c := novo(t)
			c.reabrirDuranteItem(tipo, nil, nil)
		})
	}
}

// A variante do revisor: o próprio `git worktree remove` fica parado num wrapper do git.
func TestReaberturaEsperaOGitWorktreeRemove(t *testing.T) {
	c := novo(t)
	wrapper := filepath.Join(c.dir, "bin", "git-lento")
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
  if [ "$a" = "remove" ]; then
    touch '%[1]s/git.parado'
    while [ ! -f '%[1]s/git.liberar' ]; do sleep 0.02; done
  fi
done
exec /usr/bin/git "$@"
`, c.dir)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c.env["ORQ_GIT_BIN"] = wrapper
	c.reabrirDuranteItem("", nil, func(liberar func()) {
		if liberar == nil {
			escrever(t, filepath.Join(c.dir, "git.liberar"), "")
		}
	})
}

// A trava ocupada faz o limpar recusar (o daemon tenta depois), e a gravação espera.
func TestLimparRecusaComATravaOcupadaEGravarEspera(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	soltar, err := c.l.Raizes.TravarUS(c.u, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.limpar(false); !strings.Contains(r.Recusa, "em andamento") || !existe(c.wt) {
		t.Fatalf("resultado = %+v", r)
	}
	if _, err := c.l.Raizes.TravarUS(c.u, 100*time.Millisecond); err == nil {
		t.Fatal("pegou a trava duas vezes")
	}
	soltar()
	if r := c.limpar(false); r.Recusa != "" || !r.Completa {
		t.Fatalf("depois de soltar: %+v", r)
	}
}

// Reabrir com a geração antiga ainda no disco: a limpeza só segue com uma MR nova ligada,
// mesclada e aprovada.
func TestDepoisDeReabrirALimpezaExigeAMRNovaMesclada(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	if _, _, err := c.l.Reabrir(context.Background(), &c.coord, c.u); err != nil {
		t.Fatal(err)
	}
	if r := c.limpar(false); !strings.Contains(r.Recusa, "reaberta") {
		t.Fatalf("sem MR nova: %+v", r)
	}
	nova := "https://github.com/BasisTI/orq/pull/10"
	if _, _, err := c.st.AdicionarMR(context.Background(), &c.coord, c.u, nova); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"state": "open", "merged": false, "mergeable_state": "clean", "head": map[string]string{"sha": c.tip, "ref": "TG-13-r2"}, "base": map[string]string{"ref": "main"}})
	c.responder("gh", string(b), "api", "repos/BasisTI/orq/pulls/10")
	if r := c.limpar(false); !strings.Contains(r.Recusa, "MR não mesclada") {
		t.Fatalf("MR nova aberta: %+v", r)
	}
}

// --- R3-S1: o ciclo completo de duas gerações ---

// segundaGeracao recria worktree e branch novos depois do reabrir, liga a MR 10 (mesclada na
// main, se mesclar) e devolve o sha da cabeça dela.
func (c *cen) segundaGeracao(rec *Recursos, mesclar bool) (url, sha string) {
	c.t.Helper()
	novoWt := c.wt + "-r2"
	git(c.t, c.repo, "worktree", "add", "-q", "-b", "TG-13-r2", novoWt, "main")
	escrever(c.t, filepath.Join(novoWt, "r2.txt"), "r2\n")
	git(c.t, novoWt, "add", ".")
	git(c.t, novoWt, "commit", "-q", "-m", "correção")
	git(c.t, novoWt, "push", "-q", "-u", "origin", "TG-13-r2")
	sha = git(c.t, novoWt, "rev-parse", "HEAD")
	url = "https://github.com/BasisTI/orq/pull/10"
	if _, _, err := c.st.AdicionarMR(context.Background(), &c.coord, c.u, url); err != nil {
		c.t.Fatal(err)
	}
	rec.Repos = append(rec.Repos, Repo{Repo: c.repo, Worktree: novoWt, Branch: "TG-13-r2"})
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		c.t.Fatal(err)
	}
	escrever(c.t, filepath.Join(c.tmp(), "evidencia-r2"), "e")
	estado, merged := "open", false
	if mesclar {
		git(c.t, c.repo, "merge", "-q", "--no-ff", "-m", "merge r2", "TG-13-r2")
		git(c.t, c.repo, "push", "-q", "origin", "main")
		estado, merged = "closed", true
	}
	b, _ := json.Marshal(map[string]any{"state": estado, "merged": merged, "mergeable_state": "clean", "html_url": url,
		"head": map[string]string{"sha": sha, "ref": "TG-13-r2"}, "base": map[string]string{"ref": "main"}})
	c.responder("gh", string(b), "api", "repos/BasisTI/orq/pulls/10")
	return url, sha
}

func TestCicloCompletoDeDuasGeracoes(t *testing.T) {
	for _, arquivoAntigo := range []bool{false, true} {
		name := "apos_limpeza_completa"
		if arquivoAntigo {
			name = "reabrir_com_o_arquivo_antigo_presente"
		}
		t.Run(name, func(t *testing.T) {
			c := novo(t)
			c.mergeNaMain(false, true)
			if !arquivoAntigo {
				// Geração 1 limpa por inteiro: o recursos.json (e os aprovados) somem.
				if r := c.limpar(false); !r.Completa || existe(c.l.Raizes.Arquivo(c.u)) {
					t.Fatalf("geração 1: %+v", r)
				}
			}
			rec, _, err := c.l.Reabrir(context.Background(), &c.coord, c.u)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Geracao != 1 || len(rec.MRsEncerradas) != 1 {
				t.Fatalf("reabrir = %+v", rec)
			}
			url, sha := c.segundaGeracao(rec, true)
			rec.Panes = []string{"tg-13_executor"}
			// MR nova mesclada sem aprovação: recusa, e nada some.
			r := c.limpar(false)
			if !strings.Contains(r.Recusa, "sem head aprovado") || !strings.Contains(r.Recusa, url) {
				t.Fatalf("MR nova sem aprovação passou: %+v", r)
			}
			if !existe(c.wt+"-r2") || !existe(filepath.Join(c.tmp(), "evidencia-r2")) {
				t.Fatal("removeu algo sem aprovação da MR nova")
			}
			// Aprovação de outro head: recusa.
			rec.Aprovados = map[string]string{url: strings.Repeat("1", 40)}
			if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
				t.Fatal(err)
			}
			if r := c.limpar(false); !strings.Contains(r.Recusa, "não é o aprovado") {
				t.Fatalf("head errado: %+v", r)
			}
			// Aprovada: a limpeza da geração 2 termina, e leva a 1 junto se ainda existia.
			rec.Aprovados[url] = sha
			if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
				t.Fatal(err)
			}
			c.cwdPane = c.wt + "-r2"
			c.herdr(map[string]string{"wA:p2": "idle"})
			r = c.limpar(false)
			if r.Recusa != "" || !r.Completa {
				t.Fatalf("geração 2: %+v %s", r, estados(r))
			}
			for _, p := range []string{c.wt, c.wt + "-r2", c.tmp(), c.trabalho()} {
				if existe(p) {
					t.Errorf("%s ficou", p)
				}
			}
			if git(t, c.repo, "branch", "--list", "TG-13-r2", "TG-13") != "" {
				t.Error("branches locais ficaram")
			}
		})
	}
}

func TestReabrirSoDepoisDoMerge(t *testing.T) {
	c := novo(t)
	// MR aberta: não se reabre.
	c.mr("open", false, c.tip)
	_, _, err := c.l.Reabrir(context.Background(), &c.coord, c.u)
	if err == nil || !strings.Contains(err.Error(), "só se reabre depois do merge") {
		t.Fatalf("MR aberta: %v", err)
	}
	// Mesclada sem o head aprovado (arquivo existe): não vira "encerrada" de graça.
	c.mr("closed", true, c.tip)
	c.aprovar("")
	_, _, err = c.l.Reabrir(context.Background(), &c.coord, c.u)
	if err == nil || !strings.Contains(err.Error(), "sem o head aprovado") {
		t.Fatalf("sem aprovado: %v", err)
	}
	c.aprovar(c.tip)
	if _, _, err = c.l.Reabrir(context.Background(), &c.coord, c.u); err != nil {
		t.Fatal(err)
	}
}

// Regressão (r1, S1): a US adicionada enquanto o daemon limpa o Docker da onda pronta tira a
// onda de pronta; o daemon não a encerra nem grava limpar.onda.
func TestAutoNaoEncerraOndaQueGanhouUSDuranteALimpeza(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	c.docker("orq.onda", fmt.Sprint(c.ondaID), "", "", "onda-vol", "")
	c.mesclarNoBanco()
	adicionou := 0
	a := &Auto{L: c.l, Log: func(string, ...any) {}, antesDeEncerrar: func() {
		adicionou++
		if _, err := c.st.AdicionarUS(context.Background(), nil, c.ondaID, central.NovaAdicao{US: []refs.US{{Projeto: "orq", Ref: 77}}}); err != nil {
			t.Error(err)
		}
	}}
	if err := a.Ciclo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if adicionou != 1 {
		t.Fatalf("o gancho rodou %d vezes", adicionou)
	}
	o, err := c.st.VerOnda(context.Background(), c.ondaID)
	if err != nil {
		t.Fatal(err)
	}
	if o.EncerradaEm != nil || len(o.US) != 2 {
		t.Fatalf("onda encerrada com a US nova em wait: %+v", o)
	}
	es, _ := c.st.Diario(context.Background(), nil, central.FiltroDiario{OndaID: c.ondaID})
	for _, e := range es {
		if e.Tipo == "onda.encerrar" || e.Tipo == "limpar.onda" {
			t.Fatalf("evento %s gravado: %s", e.Tipo, e.Detalhe)
		}
	}
}

// semRegistro regrava o recursos.json da US com o que o teste pede (vazio por padrão).
func (c *cen) semRegistro(repos []Repo, panes []string) {
	c.t.Helper()
	rec := &Recursos{Repos: repos, Panes: panes, Aprovados: map[string]string{c.url: c.tip}}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		c.t.Fatal(err)
	}
}

func TestLimparMRMescladaSemRepoNemPaneRecusaEPreserva(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.semRegistro(nil, nil)
	for _, dry := range []bool{true, false} {
		r := c.limpar(dry)
		if !strings.Contains(r.Recusa, "não registra repo nem pane") || !strings.Contains(r.Recusa, "--forcar") {
			t.Fatalf("dry=%v: recusa = %q", dry, r.Recusa)
		}
		// O pane tg-13_executor está vivo e fora do arquivo: aparece, preservado, mesmo na recusa.
		if ps := c.estadoDe(r, "pane_nao_registrado"); r.Agiu || len(r.Itens) != 1 || len(ps) != 1 || ps[0].Estado != Preservado {
			t.Fatalf("dry=%v: itens da recusa = %+v", dry, r.Itens)
		}
		for _, p := range []string{c.trabalho(), c.tmp(), c.wt} {
			if !existe(p) {
				t.Fatalf("dry=%v: %s sumiu", dry, p)
			}
		}
	}
	if !strings.Contains(strings.Join(c.tipos(), "\n"), "limpar.recusada") {
		t.Error("a recusa não foi para o diário")
	}
}

func TestLimparForcarSemRegistroRemoveAPasta(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.semRegistro(nil, nil)
	c.herdr(nil) // sem pane da US vivo: o que sobra é só a pasta
	r, err := c.l.Limpar(context.Background(), &c.coord, c.u, Opcoes{Forcar: true})
	if err != nil || r.Recusa != "" || !r.Completa {
		t.Fatalf("forçar: %+v %v %s", r, err, estados(r))
	}
	if existe(c.trabalho()) {
		t.Error("a pasta de trabalho ficou com --forcar")
	}
}

func TestLimparSemRepoMasComPanePreservaAPastaDeTrabalho(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.semRegistro(nil, []string{"tg-13_executor"})
	r := c.limpar(false)
	if r.Recusa != "" {
		t.Fatalf("recusou: %s", r.Recusa)
	}
	// Sem worktree registrado não há como provar que o pane é desta US: preserva.
	if got := c.escritas("herdr"); len(got) != 0 {
		t.Errorf("herdr = %v", got)
	}
	if p := c.estadoDe(r, "pane"); len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "não registra worktree") {
		t.Errorf("pane = %+v", p)
	}
	it := c.estadoDe(r, "pasta_trabalho")[0]
	if it.Estado != Preservado || !strings.Contains(it.Motivo, "nenhum repo registrado") || r.Completa {
		t.Fatalf("pasta_trabalho = %+v completa=%v", it, r.Completa)
	}
	if !existe(c.trabalho()) || !existe(filepath.Join(c.trabalho(), ArquivoRecursos)) {
		t.Error("a pasta de trabalho ou o recursos.json sumiu")
	}
}

func TestLimparMostraNaoRegistradosEPreservaAPasta(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	// Worktree TG-13-fix (e TG-130, que é de outra US) fora do recursos.json; pane tg-13_extra solto.
	outro := filepath.Join(c.dir, "repos", "orq.TG-13-fix")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-fix", outro)
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-130", filepath.Join(c.dir, "repos", "orq.TG-130"))
	c.extras = []map[string]any{
		{"pane_id": "wA:p5", "workspace_id": "wA", "agent": "claude", "agent_status": "idle", "name": "tg-13_extra"},
	}
	c.herdr(map[string]string{"wA:p2": "idle"})
	for _, dry := range []bool{true, false} {
		r := c.limpar(dry)
		wts := c.estadoDe(r, "worktree_nao_registrado")
		if len(wts) != 1 || wts[0].Estado != Preservado || !strings.Contains(wts[0].Alvo, "TG-13-fix") || !strings.Contains(wts[0].Motivo, "não registrado") {
			t.Fatalf("dry=%v worktrees soltos = %+v", dry, wts)
		}
		ps := c.estadoDe(r, "pane_nao_registrado")
		if len(ps) != 1 || ps[0].Estado != Preservado || !strings.Contains(ps[0].Alvo, "tg-13_extra") {
			t.Fatalf("dry=%v panes soltos = %+v", dry, ps)
		}
		if p := c.estadoDe(r, "pasta_trabalho")[0]; p.Estado != Preservado {
			t.Fatalf("dry=%v: pasta_trabalho = %+v", dry, p)
		}
	}
	if !existe(c.trabalho()) || !existe(outro) {
		t.Error("removeu o que não estava registrado")
	}
	if got := c.escritas("herdr"); len(got) != 1 || got[0] != "pane close wA:p2" {
		t.Errorf("herdr = %v", got)
	}
}

func TestPaneSoltoNaoSeguraNada(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.dockerUS()
	// tg-13_revisor vivo, fora do recursos.json (outro board ou --pane esquecido).
	c.extras = []map[string]any{
		{"pane_id": "wX:p1", "workspace_id": "wX", "agent": "claude", "agent_status": "working", "name": "tg-13_revisor"},
	}
	c.herdr(map[string]string{"wA:p2": "idle"})
	r := c.limpar(false)
	if r.Recusa != "" || !r.Completa || !r.Agiu {
		t.Fatalf("resultado = %+v %s", r, estados(r))
	}
	for _, i := range r.Itens {
		want := Removido
		if i.Tipo == "pane_nao_registrado" {
			want = Preservado
		}
		if i.Estado != want {
			t.Errorf("%s %s: %s %s", i.Tipo, i.Alvo, i.Estado, i.Motivo)
		}
	}
	for _, p := range []string{c.wt, c.tmp(), c.trabalho()} {
		if existe(p) {
			t.Errorf("%s ficou por causa do pane solto", p)
		}
	}
	if got := c.escritas("herdr"); len(got) != 1 || got[0] != "pane close wA:p2" {
		t.Errorf("herdr = %v", got)
	}
	if len(c.escritas("docker")) != 4 {
		t.Errorf("docker = %v", c.escritas("docker"))
	}
}

func TestWorktreePrunableNaoSeguraAPasta(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	extra := filepath.Join(c.dir, "repos", "orq.TG-13-velho")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-velho", extra)
	if err := os.RemoveAll(extra); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	if n := len(c.estadoDe(r, "worktree_nao_registrado")); n != 0 || !r.Completa || existe(c.trabalho()) {
		t.Fatalf("prunable segurou: completa=%v %s", r.Completa, estados(r))
	}
}

// US reaberta (status aberto no board): o pane fica, e com ele o resto, com o motivo.
func TestUSReabertaNoBoardNaoFechaOPane(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.taiga("In progress", false)
	r := c.limpar(false)
	if got := c.escritas("herdr"); len(got) != 0 {
		t.Fatalf("fechou pane de US reaberta: %v", got)
	}
	p := c.estadoDe(r, "pane")
	if len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "não está concluída no Taiga") {
		t.Fatalf("pane = %+v", p)
	}
	if r.Completa || !existe(c.wt) || !existe(c.trabalho()) {
		t.Errorf("limpou além do pane: %+v", estados(r))
	}
}

// Sem resposta do Taiga, na dúvida preserva.
func TestTaigaIndisponivelPreservaOPane(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	if err := os.Remove(filepath.Join(c.dir, "resp", "taiga", chave("story", "get", "13", "--project", "orq", "--output", "json")+".out")); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "Taiga") {
		t.Fatalf("pane = %+v", p)
	}
}

// O Central registra o pane na US 14: o nome igual ao do recursos.json da US 13 não basta.
func TestPaneRegistradoEmOutraUSNaoEFechado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	outra := refs.US{Projeto: "orq", Ref: 14}
	if _, err := c.st.CriarOnda(context.Background(), c.coord, central.NovaOnda{Titulo: "outra", Ate: "merge", US: []refs.US{outra}}); err != nil {
		t.Fatal(err)
	}
	pane := "wA:p2"
	if _, _, err := c.st.AtualizarStatus(context.Background(), &c.coord, outra, central.MudancaStatus{Status: "exec", Pane: &pane}); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "orq/14") {
		t.Fatalf("pane = %+v", p)
	}
}

// O pane registrado no recursos.json com nome de outra US (nome reaproveitado) é preservado.
func TestPaneComNomeDeOutraUSNaoEFechado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	rec, err := LerRecursos(c.l.Raizes.Arquivo(c.u), c.u)
	if err != nil {
		t.Fatal(err)
	}
	rec.Panes = []string{"tg-130_executor"}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "outra US") {
		t.Fatalf("pane = %+v", p)
	}
}

// A US é reaberta entre o plano e o fechamento: a conferência na hora de fechar segura o pane.
func TestReaberturaNoBoardDepoisDoPlanoPreservaOPane(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.l.antesDoItem = func(i *Item) {
		if i.Tipo == "pane" {
			c.taiga("In progress", false)
		}
	}
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado {
		t.Fatalf("pane = %+v", p)
	}
}

// Agente trabalhando no pane da US concluída: não fecha.
func TestPaneComAgenteTrabalhandoNaoEFechadoMesmoComBoardConcluido(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.herdr(map[string]string{"wA:p2": "working"})
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "working") {
		t.Fatalf("pane = %+v", p)
	}
}

// Outro board com o mesmo ref e o mesmo nome de pane: o diretório não é o worktree da US.
func TestPaneHomonimoDeOutroBoardNaoEFechado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.cwdPane = "/home/u/Projetos/plataforma-iac.TG-13"
	c.herdr(map[string]string{"wA:p2": "idle"})
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "fora dos worktrees") {
		t.Fatalf("pane = %+v", p)
	}
}

func TestPaneSemCwdNoHerdrEPreservado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.semCwd = true
	c.herdr(map[string]string{"wA:p2": "idle"})
	r := c.limpar(false)
	p := c.estadoDe(r, "pane")
	if len(c.escritas("herdr")) != 0 || len(p) != 1 || p[0].Estado != Preservado || !strings.Contains(p[0].Motivo, "não informou o diretório") {
		t.Fatalf("pane = %+v", p)
	}
}

// Subpasta do worktree e o sufixo " (deleted)" do Herdr contam como o worktree.
func TestPaneNaSubpastaOuComSufixoDeletedFecha(t *testing.T) {
	for _, suf := range []string{"/internal/x", " (deleted)", "/internal (deleted)"} {
		c := novo(t)
		c.mergeNaMain(false, false)
		c.cwdPane = c.wt + suf
		c.herdr(map[string]string{"wA:p2": "idle"})
		c.limpar(false)
		if got := c.escritas("herdr"); len(got) != 1 || got[0] != "pane close wA:p2" {
			t.Errorf("cwd %q: panes fechados = %v", suf, got)
		}
	}
}

// Um diretório irmão com o mesmo prefixo (TG-13-r2) não é o worktree TG-13.
func TestPaneEmDiretorioDePrefixoParecidoNaoFecha(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.cwdPane = c.wt + "-r2"
	c.herdr(map[string]string{"wA:p2": "idle"})
	c.limpar(false)
	if got := c.escritas("herdr"); len(got) != 0 {
		t.Fatalf("fechou %v", got)
	}
}

// Depois do merge, a US esperando teste ou deploy conta como concluída; a limpeza roda e a
// onda encerra.
func TestStatusPosMergeLimpaEEncerraAOnda(t *testing.T) {
	for _, st := range []string{"Ready for test", "ready to TEST", "Waiting for deployment"} {
		t.Run(st, func(t *testing.T) {
			c := novo(t)
			c.mergeNaMain(false, false)
			c.taiga(st, false)
			r := c.limpar(false)
			if !r.Completa || existe(c.wt) || existe(c.trabalho()) {
				t.Fatalf("resultado = %+v %s", r, estados(r))
			}
		})
	}
}

func TestInProgressDepoisDoMergeSegura(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	c.taiga("In progress", false)
	r := c.limpar(false)
	if r.Completa || !existe(c.wt) || len(c.escritas("herdr")) != 0 {
		t.Fatalf("limpou: %s", estados(r))
	}
}

// O agente volta a trabalhar durante a ida ao Taiga: o Herdr é relido por último.
func TestAgenteVoltaDuranteConsultaAoTaigaPreserva(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	alvo := filepath.Join(c.dir, "resp", "herdr", chave("api", "snapshot")+".out")
	idle, _ := os.ReadFile(alvo)
	c.herdr(map[string]string{"wA:p2": "working"})
	work, _ := os.ReadFile(alvo)
	if err := os.WriteFile(alvo, idle, 0o644); err != nil {
		t.Fatal(err)
	}
	wp := filepath.Join(c.dir, "work.json")
	if err := os.WriteFile(wp, work, 0o644); err != nil {
		t.Fatal(err)
	}
	rj, _ := json.Marshal(map[string]any{"subject": "t", "url": "https://x/project/orq/us/13", "status_extra_info": map[string]any{"name": "Done", "is_closed": true}})
	c.l.antesDoItem = func(i *Item) {
		if i.Tipo == "pane" {
			s := "#!/bin/sh\ncp '" + wp + "' '" + alvo + "'\ncat <<'X'\n" + string(rj) + "\nX\n"
			_ = os.WriteFile(filepath.Join(c.dir, "bin", "taiga"), []byte(s), 0o755)
		}
	}
	c.limpar(false)
	if got := c.escritas("herdr"); len(got) != 0 {
		t.Fatalf("fechou pane com agente trabalhando: %v", got)
	}
}

// compararDryRunComExecucao confere a paridade entre --dry-run e a execução real: mesmos tipos,
// alvos e motivos, com Remover virando Removido e Ausente/Preservado inalterados.
func compararDryRunComExecucao(t *testing.T, dry, exec Resultado) {
	t.Helper()
	if len(dry.Itens) != len(exec.Itens) {
		t.Fatalf("quantidade de itens divergiu: dry=%d (%s) exec=%d (%s)", len(dry.Itens), estados(dry), len(exec.Itens), estados(exec))
	}
	for i := range dry.Itens {
		d, e := dry.Itens[i], exec.Itens[i]
		if d.Tipo != e.Tipo || d.Alvo != e.Alvo {
			t.Fatalf("item %d divergiu: dry=%+v exec=%+v", i, d, e)
		}
		esperado := d.Estado
		if esperado == Remover {
			esperado = Removido
		}
		if e.Estado != esperado || d.Motivo != e.Motivo {
			t.Fatalf("item %d (%s %s): dry=(%s, %q) exec=(%s, %q)", i, d.Tipo, d.Alvo, d.Estado, d.Motivo, e.Estado, e.Motivo)
		}
	}
}

// R90-01 e R90-07: worktree registrado (inclusive com diretórios pais apagados) e branches local
// e remota já removidos saem como ausente mesmo sem MR com aquela branch de origem, e a pasta de
// trabalho sai normalmente.
func TestWorktreeEBranchesAusentesSemMRRemovemPastaTrabalho(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	// Cria worktree em subpasta de revisão na branch TG-13-rev e depois remove tudo (como na TG-374).
	revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-rev", revWT, c.tip)
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev"},
		},
		Panes:     []string{"tg-13_executor"},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	git(t, c.repo, "worktree", "remove", revWT)
	if err := os.RemoveAll(filepath.Join(c.trabalho(), "revisao")); err != nil {
		t.Fatal(err)
	}
	git(t, c.repo, "branch", "-D", "TG-13-rev")
	// Remove também o worktree principal e suas branches para testar pasta removida quando só resta ausente.
	git(t, c.repo, "worktree", "remove", c.wt)
	git(t, c.repo, "branch", "-D", "TG-13")
	git(t, c.repo, "push", "-q", "origin", "--delete", "TG-13")
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	if !existe(c.trabalho()) {
		t.Fatal("dry-run removeu a pasta de trabalho")
	}
	exec := c.limpar(false)
	compararDryRunComExecucao(t, dry, exec)

	if !exec.Completa || !exec.Agiu {
		t.Fatalf("esperava completa=true agiu=true, got %+v (%s)", exec, estados(exec))
	}
	if existe(c.trabalho()) {
		t.Fatal("pasta de trabalho deveria ter sido removida")
	}
	for _, tipo := range []string{"worktree", "branch_local", "branch_remota"} {
		itens := c.estadoDe(exec, tipo)
		if len(itens) != 2 {
			t.Fatalf("%s: esperava 2 itens, got %+v", tipo, itens)
		}
		for _, it := range itens {
			if it.Estado != Ausente {
				t.Errorf("%s %s: esperava ausente, got %s (%s)", tipo, it.Alvo, it.Estado, it.Motivo)
			}
		}
	}
	// Itens ausentes não geram evento no diário.
	es, err := c.st.Diario(context.Background(), nil, central.FiltroDiario{US: &c.u, Limite: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Tipo == "limpar.preservado" || e.Tipo == "limpar.falhou" {
			t.Errorf("evento inesperado no diário: %+v", e)
		}
	}
}

// R90-02 e R90-07: worktree já ausente sai ausente, mas branch local ainda existente sem MR
// continua preservada e segura a pasta de trabalho.
func TestWorktreeAusenteMasBranchLocalSemMRPreserva(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	revWT := filepath.Join(c.dir, "repos", "orq.TG-13-rev")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-rev", revWT, c.tip)
	rec := &Recursos{
		Repos:     []Repo{{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev"}},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	git(t, c.repo, "worktree", "remove", revWT)
	// Remove o worktree original TG-13 para não aparecer como worktree_nao_registrado.
	git(t, c.repo, "worktree", "remove", c.wt)
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	exec := c.limpar(false)
	compararDryRunComExecucao(t, dry, exec)

	if exec.Completa || !existe(c.trabalho()) {
		t.Fatalf("esperava incompleta e pasta preservada: %s", estados(exec))
	}
	if got := c.estadoDe(exec, "worktree"); len(got) != 1 || got[0].Estado != Ausente {
		t.Fatalf("worktree = %+v", got)
	}
	if got := c.estadoDe(exec, "branch_local"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "nenhuma MR mesclada") {
		t.Fatalf("branch_local = %+v", got)
	}
	if got := c.estadoDe(exec, "branch_remota"); len(got) != 1 || got[0].Estado != Ausente {
		t.Fatalf("branch_remota = %+v", got)
	}
	if got := c.estadoDe(exec, "pasta_trabalho"); len(got) != 1 || got[0].Estado != Preservado {
		t.Fatalf("pasta_trabalho = %+v", got)
	}
}

// R90-03: worktree prunable (pasta apagada mas ainda no git worktree list) e worktree existente
// com árvore suja continuam preservados.
func TestWorktreePrunableEExistenteInvalidoContinuamPreservados(t *testing.T) {
	t.Run("prunable", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		c.herdr(map[string]string{})
		if err := os.RemoveAll(c.wt); err != nil {
			t.Fatal(err)
		}
		r := c.limpar(false)
		if r.Completa || !existe(c.trabalho()) {
			t.Fatalf("esperava preservado: %s", estados(r))
		}
		if got := c.estadoDe(r, "worktree"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "git worktree prune") {
			t.Fatalf("worktree = %+v", got)
		}
	})
	t.Run("arvore_suja", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		c.herdr(map[string]string{})
		escrever(t, filepath.Join(c.wt, "nao-commitado.txt"), "sujo\n")
		r := c.limpar(false)
		if r.Completa || !existe(c.wt) || !existe(c.trabalho()) {
			t.Fatalf("esperava preservado: %s", estados(r))
		}
		if got := c.estadoDe(r, "worktree"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "árvore suja") {
			t.Fatalf("worktree = %+v", got)
		}
	})
}

// R90-04: repositório inacessível preserva tudo; falha de fetch preserva branch_remota mas
// mantém worktree e branch_local já ausentes como ausente.
func TestRepoInacessivelEFetchFalhaNaoInventamAusente(t *testing.T) {
	t.Run("repo_inacessivel", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		c.herdr(map[string]string{})
		rec := &Recursos{
			Repos:     []Repo{{Repo: filepath.Join(c.dir, "nao-existe"), Worktree: c.wt, Branch: "TG-13"}},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		r := c.limpar(false)
		if r.Completa {
			t.Fatalf("esperava incompleta: %s", estados(r))
		}
		for _, tipo := range []string{"worktree", "branch_local", "branch_remota"} {
			if got := c.estadoDe(r, tipo); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "inacessível") {
				t.Errorf("%s = %+v", tipo, got)
			}
		}
	})
	t.Run("fetch_falha_mantem_ausentes_locais", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		c.herdr(map[string]string{})
		git(t, c.repo, "worktree", "remove", c.wt)
		git(t, c.repo, "branch", "-D", "TG-13")
		git(t, c.repo, "remote", "set-url", "origin", filepath.Join(c.dir, "remoto-sumiu.git"))
		r := c.limpar(false)
		if r.Completa || !existe(c.trabalho()) {
			t.Fatalf("esperava incompleta: %s", estados(r))
		}
		if got := c.estadoDe(r, "worktree"); len(got) != 1 || got[0].Estado != Ausente {
			t.Errorf("worktree = %+v", got)
		}
		if got := c.estadoDe(r, "branch_local"); len(got) != 1 || got[0].Estado != Ausente {
			t.Errorf("branch_local = %+v", got)
		}
		if got := c.estadoDe(r, "branch_remota"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "atualizar o remoto") {
			t.Errorf("branch_remota = %+v", got)
		}
	})
}

// R90-05 e R90-07: worktree de revisão detached (papel="revisao", branch="").
func TestWorktreeRevisaoDetached(t *testing.T) {
	t.Run("head_mesclado_limpo", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
			},
			Panes:     []string{"tg-13_executor"},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		dry := c.limpar(true)
		if !existe(revWT) || !existe(c.trabalho()) {
			t.Fatal("dry-run removeu recursos")
		}
		exec := c.limpar(false)
		compararDryRunComExecucao(t, dry, exec)
		if !exec.Completa || existe(revWT) || existe(c.wt) || existe(c.trabalho()) {
			t.Fatalf("esperava limpeza completa: %s", estados(exec))
		}
		if got := c.estadoDe(exec, "branch_local"); len(got) != 1 {
			t.Fatalf("worktree detached não deve gerar branch_local: %+v", got)
		}
		if got := c.estadoDe(exec, "branch_remota"); len(got) != 1 {
			t.Fatalf("worktree de revisão não deve gerar branch_remota: %+v", got)
		}
	})

	t.Run("ancestral_do_head_mesclado", func(t *testing.T) {
		c := novo(t)
		commitR1 := c.tip
		escrever(t, filepath.Join(c.wt, "c.txt"), "c\n")
		git(t, c.wt, "add", ".")
		git(t, c.wt, "commit", "-q", "-m", "r2")
		git(t, c.wt, "push", "-q", "origin", "TG-13")
		c.tip = git(t, c.wt, "rev-parse", "HEAD")
		c.mr("closed", true, c.tip)
		c.mergeNaMain(false, false)

		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, commitR1)
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if !r.Completa || existe(revWT) || existe(c.trabalho()) {
			t.Fatalf("esperava remoção do worktree de revisão em commit ancestral: %s", estados(r))
		}
	})

	t.Run("preservado_quando_branch_nomeada_sujo_ou_nao_integrado", func(t *testing.T) {
		for _, caso := range []string{"branch_nomeada", "sujo", "nao_integrado"} {
			t.Run(caso, func(t *testing.T) {
				c := novo(t)
				c.mergeNaMain(false, false)
				revWT := filepath.Join(c.dir, "repos", "orq.rev-"+caso)
				switch caso {
				case "branch_nomeada":
					git(t, c.repo, "worktree", "add", "-q", "-b", "outra-branch", revWT, c.tip)
				case "sujo":
					git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
					escrever(t, filepath.Join(revWT, "extra.txt"), "sujo\n")
				case "nao_integrado":
					git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
					escrever(t, filepath.Join(revWT, "novo.txt"), "nao integrado\n")
					git(t, revWT, "add", ".")
					git(t, revWT, "commit", "-q", "-m", "commit local")
				}
				rec := &Recursos{
					Repos: []Repo{
						{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
						{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
					},
					Aprovados: map[string]string{c.url: c.tip},
				}
				if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
					t.Fatal(err)
				}
				c.herdr(map[string]string{})
				r := c.limpar(false)
				if r.Completa || !existe(revWT) || !existe(c.trabalho()) {
					t.Fatalf("caso %s deveria preservar: %s", caso, estados(r))
				}
			})
		}
	})

	t.Run("ja_ausente", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if !r.Completa || existe(c.trabalho()) {
			t.Fatalf("esperava completa: %s", estados(r))
		}
		wts := c.estadoDe(r, "worktree")
		if len(wts) != 2 || wts[1].Estado != Ausente {
			t.Fatalf("worktrees = %+v", wts)
		}
	})
}

// R90-06 e R90-07: worktree de revisão em branch local -rev (papel="revisao", branch="TG-13-rev").
func TestWorktreeRevisaoBranchRev(t *testing.T) {
	t.Run("limpo_e_integrado", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-rev", revWT, c.tip)
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev", Papel: PapelRevisao},
			},
			Panes:     []string{"tg-13_executor"},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		// Pane rodando dentro do worktree de revisão continua reconhecido por foraDoWorktree.
		c.cwdPane = revWT
		c.herdr(map[string]string{"wA:p2": "idle"})

		dry := c.limpar(true)
		exec := c.limpar(false)
		compararDryRunComExecucao(t, dry, exec)

		if !exec.Completa || existe(revWT) || existe(c.trabalho()) {
			t.Fatalf("esperava limpeza completa: %s", estados(exec))
		}
		if got := c.estadoDe(exec, "worktree_nao_registrado"); len(got) != 0 {
			t.Fatalf("não deveria reportar worktree_nao_registrado: %+v", got)
		}
		if got := c.estadoDe(exec, "branch_remota"); len(got) != 1 {
			t.Fatalf("worktree de revisão não deve gerar branch_remota: %+v", got)
		}
		if out, err := exec.Itens[0], execCommandGit(c.repo, "rev-parse", "--verify", "-q", "refs/heads/TG-13-rev"); err == nil {
			t.Fatalf("branch TG-13-rev não foi apagada (item0=%+v)", out)
		}
	})

	t.Run("ja_ausente", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev", Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if !r.Completa || existe(c.trabalho()) {
			t.Fatalf("esperava completa: %s", estados(r))
		}
		if got := c.estadoDe(r, "worktree"); len(got) != 2 || got[1].Estado != Ausente {
			t.Fatalf("worktrees = %+v", got)
		}
		if got := c.estadoDe(r, "branch_local"); len(got) != 2 || got[1].Estado != Ausente {
			t.Fatalf("branches = %+v", got)
		}
	})

	t.Run("branch_protegida_preservada", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.dir, "repos", "orq.rev-main")
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: revWT, Branch: "main", Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		git(t, c.repo, "worktree", "remove", c.wt)
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if r.Completa || !existe(c.trabalho()) {
			t.Fatalf("branch protegida deveria preservar: %s", estados(r))
		}
		if got := c.estadoDe(r, "branch_local"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "branch protegida") {
			t.Fatalf("branch_local = %+v", got)
		}
	})
}

func execCommandGit(dir string, args ...string) error {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Run()
}

// R90-09: worktree detached movido dentro de pasta_trabalho ou recriado entre plano e execução
// preserva pasta_trabalho e não apaga arquivos não commitados.
func TestWorktreeAninhadoMovidoOuRecriadoPreservaPastaTrabalho(t *testing.T) {
	t.Run("detached_movido_na_pasta_trabalho", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		r1 := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		r2 := filepath.Join(c.trabalho(), "revisao", "r2")
		git(t, c.repo, "worktree", "add", "-q", "--detach", r1, c.tip)
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: r1, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		git(t, c.repo, "worktree", "move", r1, r2)
		escrever(t, filepath.Join(r2, "novo.txt"), "alteracao\n")
		c.herdr(map[string]string{})

		dry := c.limpar(true)
		execRes := c.limpar(false)
		compararDryRunComExecucao(t, dry, execRes)
		if execRes.Completa || !existe(filepath.Join(r2, "novo.txt")) || !existe(c.trabalho()) {
			t.Fatalf("deveria preservar r2 e pasta_trabalho: %s", estados(execRes))
		}
		if got := c.estadoDe(execRes, "worktree_nao_registrado"); len(got) != 1 {
			t.Fatalf("esperava worktree_nao_registrado para r2 detached: %+v", got)
		}
	})

	t.Run("recriado_entre_plano_e_exec", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		c.l.antesDoItem = func(i *Item) {
			if i.Tipo == "pasta_trabalho" {
				git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
				escrever(t, filepath.Join(revWT, "novo.txt"), "recriado\n")
			}
		}
		r := c.limpar(false)
		if r.Completa || !existe(filepath.Join(revWT, "novo.txt")) || !existe(c.trabalho()) {
			t.Fatalf("revalidação deveria preservar pasta_trabalho: %s", estados(r))
		}
		if got := c.estadoDe(r, "pasta_trabalho"); len(got) != 1 || got[0].Estado != Preservado {
			t.Fatalf("pasta_trabalho = %+v", got)
		}
	})
}

// R90-10: pasta_tmp não pode apagar worktree preservado contido dentro de $TMPDIR da US.
func TestPastaTmpPreservadaQuandoContemWorktreePreservado(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	tmpWT := filepath.Join(c.l.Raizes.PastaTmp(c.u), "wt")
	git(t, c.repo, "worktree", "add", "-q", "--detach", tmpWT, c.tip)
	escrever(t, filepath.Join(tmpWT, "novo.txt"), "sujo\n")
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: tmpWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(filepath.Join(tmpWT, "novo.txt")) {
		t.Fatalf("pasta_tmp apagou worktree sujo: %s", estados(execRes))
	}
	if got := c.estadoDe(execRes, "pasta_tmp"); len(got) != 1 || got[0].Estado != Preservado {
		t.Fatalf("pasta_tmp = %+v", got)
	}
}

// R90-11: status.showUntrackedFiles=no no repo não pode ocultar arquivos não rastreados.
func TestStatusUntrackedIgnoraShowUntrackedFilesNo(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	git(t, c.repo, "config", "status.showUntrackedFiles", "no")
	revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
	git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
	escrever(t, filepath.Join(revWT, "novo.txt"), "untracked\n")
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(filepath.Join(revWT, "novo.txt")) {
		t.Fatalf("arquivo não rastreado foi apagado: %s", estados(execRes))
	}
	wts := c.estadoDe(execRes, "worktree")
	if len(wts) != 2 || wts[1].Estado != Preservado || !strings.Contains(wts[1].Motivo, "árvore suja") {
		t.Fatalf("worktrees = %+v", wts)
	}
}

// R90-12: symlink direto, symlink em ancestral e segmento ".." não redirecionam a remoção.
func TestWorktreeSymlinkOuTraversalPreservado(t *testing.T) {
	t.Run("symlink_direto", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		externo := filepath.Join(c.dir, "externo", "wt")
		git(t, c.repo, "worktree", "add", "-q", "--detach", externo, c.tip)
		linkWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
		if err := os.MkdirAll(filepath.Dir(linkWT), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(externo, linkWT); err != nil {
			t.Fatal(err)
		}
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: linkWT, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if r.Completa || !existe(externo) {
			t.Fatalf("symlink removeu worktree externo: %s", estados(r))
		}
		wts := c.estadoDe(r, "worktree")
		if len(wts) != 2 || wts[1].Estado != Preservado || !strings.Contains(wts[1].Motivo, "link simbólico") {
			t.Fatalf("worktrees = %+v", wts)
		}
	})

	t.Run("symlink_ancestral", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		externoDir := filepath.Join(c.dir, "externo")
		externoWT := filepath.Join(externoDir, "wt")
		git(t, c.repo, "worktree", "add", "-q", "--detach", externoWT, c.tip)
		linkDir := filepath.Join(c.trabalho(), "revisao", "link")
		if err := os.MkdirAll(filepath.Dir(linkDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(externoDir, linkDir); err != nil {
			t.Fatal(err)
		}
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: filepath.Join(linkDir, "wt"), Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		c.herdr(map[string]string{})
		r := c.limpar(false)
		if r.Completa || !existe(externoWT) {
			t.Fatalf("symlink ancestral removeu worktree externo: %s", estados(r))
		}
	})

	t.Run("caminho_com_ponto_ponto_recusado", func(t *testing.T) {
		c := novo(t)
		rec := &Recursos{
			Versao:  VersaoRecursos,
			Projeto: c.u.Projeto,
			Ref:     c.u.Ref,
			Repos:   []Repo{{Repo: c.repo, Worktree: c.trabalho() + "/link/../r", Papel: PapelRevisao}},
		}
		if err := rec.Validar(c.u); err == nil {
			t.Fatal("esperava erro de validação para caminho com '..'")
		}
	})
}

// R90-13: ref local existente mas sem permissão (chmod 000) não vira ausente.
func TestRefLocalSemPermissaoPreservada(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignora chmod 000")
	}
	c := novo(t)
	c.mergeNaMain(false, false)
	revWT := filepath.Join(c.dir, "repos", "orq.TG-13-rev")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-rev", revWT, c.tip)
	git(t, c.repo, "worktree", "remove", revWT)
	git(t, c.repo, "worktree", "remove", c.wt)
	rec := &Recursos{
		Repos:     []Repo{{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev", Papel: PapelRevisao}},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	refFile := filepath.Join(c.repo, ".git", "refs", "heads", "TG-13-rev")
	if err := os.Chmod(refFile, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(refFile, 0o644) })
	c.herdr(map[string]string{})

	r := c.limpar(false)
	if r.Completa || !existe(c.trabalho()) {
		t.Fatalf("ref ilegível não pode virar ausente: %s", estados(r))
	}
	if got := c.estadoDe(r, "branch_local"); len(got) != 1 || got[0].Estado != Preservado {
		t.Fatalf("branch_local = %+v", got)
	}
}

// R90-14: clone com refspec parcial (single-branch) não trata branch remota existente como ausente.
func TestRefspecParcialNaoTrataBranchRemotaExistenteComoAusente(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	revWT := filepath.Join(c.dir, "repos", "orq.TG-13-rev")
	git(t, c.repo, "worktree", "add", "-q", "-b", "TG-13-rev", revWT, c.tip)
	git(t, revWT, "push", "-q", "origin", "TG-13-rev")
	git(t, c.repo, "worktree", "remove", revWT)
	git(t, c.repo, "branch", "-D", "TG-13-rev")
	git(t, c.repo, "update-ref", "-d", "refs/remotes/origin/TG-13-rev")
	git(t, c.repo, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	git(t, c.repo, "worktree", "remove", c.wt)
	rec := &Recursos{
		Repos:     []Repo{{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev"}},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	r := c.limpar(false)
	if r.Completa || !existe(c.trabalho()) {
		t.Fatalf("branch remota existente sob refspec parcial não pode virar ausente: %s", estados(r))
	}
	if got := c.estadoDe(r, "branch_remota"); len(got) != 1 || got[0].Estado != Preservado {
		t.Fatalf("branch_remota = %+v", got)
	}
}

// R90-15: falha operacional em symbolic-ref (exit 128 genérico) não confirma detached HEAD.
func TestErroOperacionalSymbolicRefNaoConfirmaDetached(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	revWT := filepath.Join(c.dir, "repos", "orq.rev-outra")
	git(t, c.repo, "worktree", "add", "-q", "-b", "outra", revWT, c.tip)
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fakeGit := filepath.Join(c.dir, "bin", "git-falha-symref")
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = \"symbolic-ref\" ]; then\n    echo 'fatal: falha operacional simulada' >&2\n    exit 128\n  fi\ndone\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c.env[enriquecer.VariavelBin["git"]] = fakeGit
	c.herdr(map[string]string{})

	r := c.limpar(false)
	if r.Completa || !existe(revWT) || !existe(c.trabalho()) {
		t.Fatalf("erro em symbolic-ref não pode confirmar detached: %s", estados(r))
	}
	wts := c.estadoDe(r, "worktree")
	if len(wts) != 2 || wts[1].Estado != Preservado || !strings.Contains(wts[1].Motivo, "não consegui conferir o HEAD") {
		t.Fatalf("worktrees = %+v", wts)
	}
}

// R90-16: worktree travado no git (git worktree lock) aparece preservado já no --dry-run.
func TestWorktreeTravadoPreservadoJaNoDryRun(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	git(t, c.repo, "worktree", "lock", c.wt)
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(c.wt) || !existe(c.trabalho()) {
		t.Fatalf("worktree travado deveria ficar preservado: %s", estados(execRes))
	}
	if got := c.estadoDe(execRes, "worktree"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "travado no git") {
		t.Fatalf("worktree = %+v", got)
	}
}

// R90-17: entradas duplicadas do mesmo worktree no recursos.json são recusadas na validação,
// mantendo paridade entre --dry-run e execução real.
func TestWorktreeDuplicadoRecusadoNaValidacao(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	raw, err := json.MarshalIndent(&Recursos{
		Versao:   VersaoRecursos,
		Projeto:  c.u.Projeto,
		Ref:      c.u.Ref,
		Trabalho: c.trabalho(),
		Tmp:      c.l.Raizes.PastaTmp(c.u),
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: c.wt + "/", Branch: "TG-13"},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.l.Raizes.Arquivo(c.u), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	if dry.Recusa == "" || dry.Recusa != execRes.Recusa || !strings.Contains(execRes.Recusa, "duplicado") {
		t.Fatalf("esperava recusa por duplicata em dry e exec: dry=%q exec=%q", dry.Recusa, execRes.Recusa)
	}
	if !existe(c.wt) || !existe(c.trabalho()) {
		t.Fatal("recusa por duplicata removeu recursos")
	}
}

// R90-18: worktree filho ignorado por .gitignore/info/exclude dentro de worktree pai preserva
// o worktree pai (tanto no plano quanto na execução) e não apaga arquivos não commitados.
func TestWorktreePaiPreservadoComFilhoIgnoradoPorGitignore(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	paiWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
	git(t, c.repo, "worktree", "add", "-q", "--detach", paiWT, c.tip)
	excludePath := filepath.Join(c.repo, ".git", "info", "exclude")
	escrever(t, excludePath, "bin/\n")
	filhoWT := filepath.Join(paiWT, "bin", "revisao")
	git(t, c.repo, "worktree", "add", "-q", "--detach", filhoWT, c.tip)
	escrever(t, filepath.Join(filhoWT, "novo.txt"), "alteracao\n")

	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: paiWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(filepath.Join(filhoWT, "novo.txt")) || !existe(paiWT) || !existe(c.trabalho()) {
		t.Fatalf("worktree pai apagou filho ignorado por .gitignore: %s", estados(execRes))
	}
	var paiItem *Item
	for _, it := range c.estadoDe(execRes, "worktree") {
		if it.Alvo == paiWT {
			paiItem = it
		}
	}
	if paiItem == nil || paiItem.Estado != Preservado {
		t.Fatalf("worktree pai deveria estar preservado: %+v", paiItem)
	}
}

// R90-19: diretório com permissão 000 sob $TMPDIR ou pasta_trabalho falha fechado (Preservado)
// no plano e na execução, sem descartar dependência nem executar removerArvore/chmod.
func TestPermissaoNegadaEmPastaTmpETrabalhoPreservaArvore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignora chmod 000")
	}
	t.Run("tmpdir_modo_000", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		restrito := filepath.Join(c.l.Raizes.PastaTmp(c.u), "restrito")
		wt := filepath.Join(restrito, "r1", "wt")
		git(t, c.repo, "worktree", "add", "-q", "--detach", wt, c.tip)
		escrever(t, filepath.Join(wt, "novo.txt"), "protegido\n")
		rec := &Recursos{
			Repos: []Repo{
				{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
				{Repo: c.repo, Worktree: wt, Papel: PapelRevisao},
			},
			Aprovados: map[string]string{c.url: c.tip},
		}
		if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(restrito, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(restrito, 0o755) })
		c.herdr(map[string]string{})

		dry := c.limpar(true)
		execRes := c.limpar(false)
		compararDryRunComExecucao(t, dry, execRes)
		if execRes.Completa {
			t.Fatalf("esperava preservação diante de chmod 000: %s", estados(execRes))
		}
		if got := c.estadoDe(execRes, "pasta_tmp"); len(got) != 1 || got[0].Estado != Preservado {
			t.Fatalf("pasta_tmp = %+v", got)
		}
		if err := os.Chmod(restrito, 0o755); err != nil {
			t.Fatal(err)
		}
		if !existe(filepath.Join(wt, "novo.txt")) {
			t.Fatal("arquivo sob diretório 000 foi apagado")
		}
	})

	t.Run("trabalho_modo_000", func(t *testing.T) {
		c := novo(t)
		c.mergeNaMain(false, false)
		restrito := filepath.Join(c.trabalho(), "restrito")
		escrever(t, filepath.Join(restrito, "segredo.txt"), "protegido\n")
		if err := os.Chmod(restrito, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(restrito, 0o755) })
		c.herdr(map[string]string{})

		dry := c.limpar(true)
		execRes := c.limpar(false)
		compararDryRunComExecucao(t, dry, execRes)
		if execRes.Completa {
			t.Fatalf("pasta_trabalho com subpasta 000 deveria preservar: %s", estados(execRes))
		}
		if got := c.estadoDe(execRes, "pasta_trabalho"); len(got) != 1 || got[0].Estado != Preservado {
			t.Fatalf("pasta_trabalho = %+v", got)
		}
		if err := os.Chmod(restrito, 0o755); err != nil {
			t.Fatal(err)
		}
		if !existe(filepath.Join(restrito, "segredo.txt")) {
			t.Fatal("arquivo sob pasta_trabalho 000 foi apagado")
		}
	})
}

// R90-20: trocar worktree por symlink para outro checkout no mesmo SHA entre plano e execução
// é bloqueado pela reconfirmação de identidade física (TOCTOU) e preserva o checkout externo.
func TestTrocaPorSymlinkEntrePlanoEExecPreservaCheckoutExterno(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
	externo := filepath.Join(c.dir, "externo", "wt")
	movido := filepath.Join(c.dir, "movido", "wt")
	git(t, c.repo, "worktree", "add", "-q", "--detach", revWT, c.tip)
	git(t, c.repo, "worktree", "add", "-q", "--detach", externo, c.tip)
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: revWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})
	trocado := false
	c.l.antesDoItem = func(i *Item) {
		if i.Tipo == "worktree" && i.Alvo == revWT && !trocado {
			trocado = true
			if err := os.MkdirAll(filepath.Dir(movido), 0o755); err != nil {
				t.Fatal(err)
			}
			git(t, c.repo, "worktree", "move", revWT, movido)
			if err := os.Symlink(externo, revWT); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := c.limpar(false)
	if r.Completa || !existe(externo) {
		t.Fatalf("troca por symlink apagou checkout externo: %s", estados(r))
	}
	var revItem *Item
	for _, it := range c.estadoDe(r, "worktree") {
		if it.Alvo == revWT {
			revItem = it
		}
	}
	if revItem == nil || revItem.Estado != Preservado || !strings.Contains(revItem.Motivo, "link simbólico") {
		t.Fatalf("item de revisão = %+v", revItem)
	}
}

// R90-22: repositório Git independente (git init) em $TMPDIR/resto já aparece preservado no
// --dry-run (paridade exata com a execução real).
func TestRepoIndependenteEmTmpPreservadoJaNoDryRun(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	resto := filepath.Join(c.l.Raizes.PastaTmp(c.u), "resto")
	git(t, c.dir, "init", "-q", "-b", "main", resto)
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(resto) || !existe(c.trabalho()) {
		t.Fatalf("repo independente em TMPDIR deveria preservar no dry-run e exec: %s", estados(execRes))
	}
	if got := c.estadoDe(dry, "pasta_tmp"); len(got) != 1 || got[0].Estado != Preservado || !strings.Contains(got[0].Motivo, "checkout git ativo") {
		t.Fatalf("dry pasta_tmp = %+v", got)
	}
}

// R90-23: branch descendente (TG-13-rev/teste) não é confundida com a ref exata TG-13-rev.
func TestPrefixoDeBranchNaoConfundeComRefExata(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	git(t, c.repo, "branch", "TG-13-rev/teste", c.tip)
	git(t, c.repo, "worktree", "remove", c.wt)
	git(t, c.repo, "branch", "-D", "TG-13")
	git(t, c.repo, "push", "-q", "origin", "--delete", "TG-13")
	revWT := filepath.Join(c.trabalho(), "revisao", "r1", "wt")
	rec := &Recursos{
		Repos:     []Repo{{Repo: c.repo, Worktree: revWT, Branch: "TG-13-rev", Papel: PapelRevisao}},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if !execRes.Completa || existe(c.trabalho()) {
		t.Fatalf("esperava branch_local ausente e pasta removida: %s", estados(execRes))
	}
	if got := c.estadoDe(execRes, "branch_local"); len(got) != 1 || got[0].Estado != Ausente {
		t.Fatalf("branch_local = %+v", got)
	}
	if err := execCommandGit(c.repo, "rev-parse", "--verify", "-q", "refs/heads/TG-13-rev/teste"); err != nil {
		t.Fatalf("branch TG-13-rev/teste deveria continuar intacta: %v", err)
	}
}

// R90-24: commit local concorrente realizado durante inspecionarDescendentesGit (no exec do
// worktree, tanto no papel revisao detached quanto no papel padrão) é detectado pela revalidação
// final e preserva o worktree e o novo commit.
func TestCommitDuranteInspecaoDescendentesPreservaWorktree(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, papel := range []string{"revisao_detached", "padrao"} {
		t.Run(papel, func(t *testing.T) {
			c := novo(t)
			c.mergeNaMain(false, false)
			alvoWT := c.wt
			if papel == "revisao_detached" {
				alvoWT = filepath.Join(c.trabalho(), "revisao", "r1", "wt")
				git(t, c.repo, "worktree", "add", "-q", "--detach", alvoWT, c.tip)
				rec := &Recursos{
					Repos: []Repo{
						{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
						{Repo: c.repo, Worktree: alvoWT, Papel: PapelRevisao},
					},
					Aprovados: map[string]string{c.url: c.tip},
				}
				if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
					t.Fatal(err)
				}
			}
			gatilho := filepath.Join(c.dir, "disparar-commit")
			feito := filepath.Join(c.dir, "commit-feito")
			fakeGit := filepath.Join(c.dir, "bin", "git-commit-na-inspecao")
			script := fmt.Sprintf(`#!/bin/sh
if [ -f '%s' ] && [ ! -f '%s' ]; then
  case " $* " in
    *" worktree list --porcelain "*)
      : > '%s'
      printf 'novo\n' > '%s/concorrente.txt'
      '%s' -C '%s' add concorrente.txt
      '%s' -C '%s' commit -q -m 'commit concorrente'
      ;;
  esac
fi
exec '%s' "$@"
`, gatilho, feito, feito, alvoWT, realGit, alvoWT, realGit, alvoWT, realGit)
			if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			c.env[enriquecer.VariavelBin["git"]] = fakeGit
			c.l.antesDoItem = func(i *Item) {
				if i.Tipo == "worktree" && i.Alvo == alvoWT {
					escrever(t, gatilho, "1")
				}
			}
			c.herdr(map[string]string{})

			r := c.limpar(false)
			if !existe(feito) {
				t.Fatal("gatilho de commit concorrente não disparou durante a inspeção")
			}
			if r.Completa || !existe(alvoWT) || !existe(filepath.Join(alvoWT, "concorrente.txt")) {
				t.Fatalf("commit concorrente durante inspeção deveria preservar o worktree: %s", estados(r))
			}
			var alvoItem *Item
			for _, it := range c.estadoDe(r, "worktree") {
				if it.Alvo == alvoWT {
					alvoItem = it
				}
			}
			if alvoItem == nil || alvoItem.Estado != Preservado || !strings.Contains(alvoItem.Motivo, "HEAD do worktree mudou") {
				t.Fatalf("item do worktree = %+v", alvoItem)
			}
		})
	}
}

// R90-25: relação contraditória/cíclica entre pai e filho (filho substituído por symlink para o
// ancestral do pai) termina imediatamente na ordenação e preserva o link no dry-run e na execução.
func TestCicloSymlinkNaOrdenacaoWorktreesTerminaEPreserva(t *testing.T) {
	c := novo(t)
	c.mergeNaMain(false, false)
	r1 := filepath.Join(c.trabalho(), "revisao", "r1")
	paiWT := filepath.Join(r1, "wt")
	filhoWT := filepath.Join(paiWT, "bin", "revisao")
	movido := filepath.Join(c.dir, "movido", "revisao")
	git(t, c.repo, "worktree", "add", "-q", "--detach", paiWT, c.tip)
	git(t, c.repo, "worktree", "add", "-q", "--detach", filhoWT, c.tip)
	rec := &Recursos{
		Repos: []Repo{
			{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
			{Repo: c.repo, Worktree: paiWT, Papel: PapelRevisao},
			{Repo: c.repo, Worktree: filhoWT, Papel: PapelRevisao},
		},
		Aprovados: map[string]string{c.url: c.tip},
	}
	if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(movido), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, c.repo, "worktree", "move", filhoWT, movido)
	if err := os.Symlink(r1, filhoWT); err != nil {
		t.Fatal(err)
	}
	c.herdr(map[string]string{})

	dry := c.limpar(true)
	execRes := c.limpar(false)
	compararDryRunComExecucao(t, dry, execRes)
	if execRes.Completa || !existe(paiWT) || !existe(movido) || !existe(c.trabalho()) {
		t.Fatalf("ciclo de symlink deveria terminar e preservar: %s", estados(execRes))
	}
	var linkItem *Item
	for _, it := range c.estadoDe(execRes, "worktree") {
		if it.Alvo == filhoWT {
			linkItem = it
		}
	}
	if linkItem == nil || linkItem.Estado != Preservado || !strings.Contains(linkItem.Motivo, "link simbólico") {
		t.Fatalf("item do symlink = %+v", linkItem)
	}
}

// R90-26: troca do diretório do worktree por symlink para um checkout externo durante as
// consultas Git finais (status ou symbolic-ref, após inspecionarDescendentesGit) é barrada
// pela reconfirmação física imediatamente antes de `git worktree remove`, em ambos os papéis.
func TestTrocaPorSymlinkDuranteConsultasGitFinaisPreservaExterno(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, papel := range []string{"revisao_detached", "padrao"} {
		for _, subcmd := range []string{"status", "symbolic-ref"} {
			t.Run(papel+"/"+subcmd, func(t *testing.T) {
				c := novo(t)
				c.mergeNaMain(false, false)
				alvoWT := c.wt
				externo := filepath.Join(c.dir, "externo", "wt")
				movido := filepath.Join(c.dir, "movido", "wt")
				git(t, c.repo, "worktree", "add", "-q", "--detach", externo, c.tip)
				if papel == "revisao_detached" {
					alvoWT = filepath.Join(c.trabalho(), "revisao", "r1", "wt")
					git(t, c.repo, "worktree", "add", "-q", "--detach", alvoWT, c.tip)
					rec := &Recursos{
						Repos: []Repo{
							{Repo: c.repo, Worktree: c.wt, Branch: "TG-13"},
							{Repo: c.repo, Worktree: alvoWT, Papel: PapelRevisao},
						},
						Aprovados: map[string]string{c.url: c.tip},
					}
					if _, err := rec.Gravar(c.l.Raizes, c.u); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.MkdirAll(filepath.Dir(movido), 0o755); err != nil {
					t.Fatal(err)
				}
				gatilho := filepath.Join(c.dir, "disparar-troca")
				feito := filepath.Join(c.dir, "troca-feita")
				fakeGit := filepath.Join(c.dir, "bin", "git-troca-"+subcmd)
				script := fmt.Sprintf(`#!/bin/sh
if [ -f '%s' ] && [ ! -f '%s' ]; then
  case " $* " in
    *" %s "*)
      '%s' "$@"
      rc=$?
      : > '%s'
      '%s' -C '%s' worktree move '%s' '%s'
      ln -s '%s' '%s'
      exit $rc
      ;;
  esac
fi
exec '%s' "$@"
`, gatilho, feito, subcmd, realGit, feito, realGit, c.repo, alvoWT, movido, externo, alvoWT, realGit)
				if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				c.env[enriquecer.VariavelBin["git"]] = fakeGit
				c.l.antesDoItem = func(i *Item) {
					if i.Tipo == "worktree" && i.Alvo == alvoWT {
						escrever(t, gatilho, "1")
					}
				}
				c.herdr(map[string]string{})

				r := c.limpar(false)
				if !existe(feito) {
					t.Fatalf("gatilho de troca durante %s não disparou", subcmd)
				}
				if r.Completa || !existe(externo) || !existe(movido) || !existe(c.trabalho()) {
					t.Fatalf("troca durante %s apagou checkout externo ou pasta: %s", subcmd, estados(r))
				}
				lista := git(t, c.repo, "worktree", "list", "--porcelain")
				if !strings.Contains(lista, externo) {
					t.Fatalf("checkout externo sumiu do git worktree list:\n%s", lista)
				}
				var alvoItem *Item
				for _, it := range c.estadoDe(r, "worktree") {
					if it.Alvo == alvoWT {
						alvoItem = it
					}
				}
				if alvoItem == nil || alvoItem.Estado != Preservado || !strings.Contains(alvoItem.Motivo, "link simbólico") {
					t.Fatalf("item do worktree = %+v", alvoItem)
				}
			})
		}
	}
}
