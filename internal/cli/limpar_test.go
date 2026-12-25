package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/limpeza"
)

// ghFalso devolve, para qualquer chamada, o conteúdo do arquivo de estado (a MR em JSON); o
// teste o reescreve para mudar o estado da MR.
func ghFalso(t *testing.T, json string) (bin, estado string) {
	t.Helper()
	dir := t.TempDir()
	estado = filepath.Join(dir, "mr.json")
	if err := os.WriteFile(estado, []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat '"+estado+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, estado
}

func TestRecursosGravarELimparRecusaComMRAberta(t *testing.T) {
	env := ambiente(t)
	env["ORQ_TRABALHO_DIR"] = filepath.Join(t.TempDir(), "trabalho")
	env["ORQ_TMP_DIR"] = filepath.Join(t.TempDir(), "tmp")
	env["HOME"] = t.TempDir()
	env["TESTCONTAINERS_RYUK_DISABLED"] = "true"
	env["ORQ_DOCKER_BIN"] = "/nao/existe/docker" // nunca o docker real da máquina
	var estadoMR string
	env["ORQ_GH_BIN"], estadoMR = ghFalso(t, `{"state":"open","merged":false,"draft":false,"mergeable_state":"clean","head":{"sha":"abc1234","ref":"TG-13"},"base":{"ref":"main"}}`)
	ok(t, env, "coord", "registrar", "c", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "13", "--ate", "merge")
	ok(t, env, "mr", "add", "13", "https://github.com/BasisTI/orq/pull/9")

	repo, wt := t.TempDir(), filepath.Join(t.TempDir(), "wt")
	var g RecursosGravados
	saida := ok(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree", wt, "--branch", "TG-13", "--pane", "tg-13_executor", "--pane", "tg-13_revisor")
	if err := json.Unmarshal([]byte(saida), &g); err != nil {
		t.Fatal(err)
	}
	if g.Env["TMPDIR"] != filepath.Join(env["ORQ_TMP_DIR"], "orq", "TG-13") || g.Env["AI_MEMORY_SESSION_ORIGIN"] != "automation" || g.Env["AI_MEMORY_AUTO_HANDOFF"] != "off" || g.Rotulos["orq.us"] != "orq/13" || g.Rotulos["orq.onda"] != "1" {
		t.Fatalf("saída = %+v", g)
	}
	if len(g.Avisos) != 1 || !strings.Contains(g.Avisos[0], "RYUK") {
		t.Fatalf("avisos = %v", g.Avisos)
	}
	if _, err := os.Stat(filepath.Join(env["ORQ_TRABALHO_DIR"], "orq", "TG-13", limpeza.ArquivoRecursos)); err != nil {
		t.Fatal(err)
	}
	// Completar o arquivo não perde o que já estava.
	ok(t, env, "recursos", "gravar", "13", "--pane", "tg-13_extra", "--aprovado", "https://github.com/BasisTI/orq/pull/9=abc1234")
	if err := json.Unmarshal([]byte(ok(t, env, "recursos", "ver", "13")), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Recursos.Repos) != 1 || len(g.Recursos.Panes) != 3 || g.Recursos.Aprovados["https://github.com/BasisTI/orq/pull/9"] != "abc1234" {
		t.Fatalf("recursos = %+v", g.Recursos)
	}
	// Reabrir só depois do merge: com a MR pronta, recusa; mesclada (head aprovado), sobe a geração.
	if r := rodar(t, env, "recursos", "reabrir", "13"); r.code != 4 || !strings.Contains(r.err, "reabrir_recusado") {
		t.Fatalf("reabrir com MR aberta: %d %s", r.code, r.err)
	}
	if err := os.WriteFile(estadoMR, []byte(`{"state":"closed","merged":true,"head":{"sha":"abc1234def","ref":"TG-13"},"base":{"ref":"main"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Reabrir sobe a geração e guarda as MRs de agora como encerradas.
	if err := json.Unmarshal([]byte(ok(t, env, "recursos", "reabrir", "13")), &g); err != nil {
		t.Fatal(err)
	}
	if g.Recursos.Geracao != 1 || len(g.Recursos.MRsEncerradas) != 1 || len(g.Recursos.Panes) != 3 {
		t.Fatalf("reabrir = %+v", g.Recursos)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree", wt, "--branch", "TG-13-r2"); r.code != 0 || !strings.Contains(r.out, "caminho novo") {
		t.Fatalf("reuso do caminho do worktree: %d %s", r.code, r.out)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo); r.code != 2 {
		t.Fatalf("--repo sem --worktree: exit %d", r.code)
	}

	// MR aberta: recusa com exit 4, nada removido, e o dry-run também.
	for _, args := range [][]string{{"limpar", "13"}, {"limpar", "13", "--dry-run"}} {
		r := rodar(t, env, args...)
		if r.code != 4 || !strings.Contains(r.err, "limpeza_recusada") || !strings.Contains(r.out, "reaberta") {
			t.Fatalf("%v: exit %d\nout %s\nerr %s", args, r.code, r.out, r.err)
		}
	}
	if _, err := os.Stat(filepath.Join(env["ORQ_TRABALHO_DIR"], "orq", "TG-13", limpeza.ArquivoRecursos)); err != nil {
		t.Fatal("a recusa mexeu na pasta de trabalho")
	}
	diario := ok(t, env, "diario", "--us", "13")
	for _, w := range []string{"recursos.gravar", "limpar.recusada"} {
		if !strings.Contains(diario, w) {
			t.Errorf("diário sem %s", w)
		}
	}
	if r := rodar(t, env, "limpar", "13", "--onda", "1"); r.code != 2 {
		t.Fatalf("ref e --onda juntos: exit %d", r.code)
	}
	if r := rodar(t, env, "limpar", "--onda", "1"); r.code != 4 || !strings.Contains(r.err, "onda_aberta") {
		t.Fatalf("--onda aberta: exit %d %s", r.code, r.err)
	}
}

func TestRecursosGravarAprovadoSemRepoAvisa(t *testing.T) {
	env := ambiente(t)
	env["ORQ_TRABALHO_DIR"] = filepath.Join(t.TempDir(), "trabalho")
	env["ORQ_TMP_DIR"] = filepath.Join(t.TempDir(), "tmp")
	env["HOME"] = t.TempDir()
	ok(t, env, "coord", "registrar", "c", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "13", "--ate", "merge")
	var g RecursosGravados
	if err := json.Unmarshal([]byte(ok(t, env, "recursos", "gravar", "13", "--aprovado", "https://github.com/BasisTI/orq/pull/9=abc1234")), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Avisos) == 0 || !strings.Contains(strings.Join(g.Avisos, "\n"), "--repo, --worktree e --branch") {
		t.Fatalf("avisos = %v", g.Avisos)
	}
}

func TestRecursosGravarWorktreeRevisao(t *testing.T) {
	env := ambiente(t)
	env["ORQ_TRABALHO_DIR"] = filepath.Join(t.TempDir(), "trabalho")
	env["ORQ_TMP_DIR"] = filepath.Join(t.TempDir(), "tmp")
	env["HOME"] = t.TempDir()
	ok(t, env, "coord", "registrar", "c", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "13", "--ate", "merge")

	repo := t.TempDir()
	wtDetached := filepath.Join(t.TempDir(), "wt-rev-detached")
	wtRev := filepath.Join(t.TempDir(), "wt-rev-branch")

	// Combinações inválidas saem com exit 2.
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree", wtDetached, "--worktree-revisao", wtRev, "--branch", "TG-13"); r.code != 2 {
		t.Fatalf("--worktree e --worktree-revisao juntos: exit %d %s", r.code, r.err)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--worktree-revisao", wtDetached); r.code != 2 {
		t.Fatalf("--worktree-revisao sem --repo: exit %d %s", r.code, r.err)
	}

	// Detached (sem --branch).
	var g RecursosGravados
	if err := json.Unmarshal([]byte(ok(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree-revisao", wtDetached)), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Recursos.Repos) != 1 || g.Recursos.Repos[0].Papel != limpeza.PapelRevisao || g.Recursos.Repos[0].Branch != "" || g.Recursos.Repos[0].Worktree != wtDetached {
		t.Fatalf("detached = %+v", g.Recursos.Repos)
	}

	// Branch local -rev.
	if err := json.Unmarshal([]byte(ok(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree-revisao", wtRev, "--branch", "TG-13-rev")), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Recursos.Repos) != 2 || g.Recursos.Repos[1].Papel != limpeza.PapelRevisao || g.Recursos.Repos[1].Branch != "TG-13-rev" {
		t.Fatalf("branch -rev = %+v", g.Recursos.Repos)
	}

	// Saída em texto exibe (detached) e (revisão).
	txt := ok(t, env, "recursos", "ver", "13", "--output", "text")
	if !strings.Contains(txt, "(detached)") || !strings.Contains(txt, "(revisão)") || !strings.Contains(txt, "TG-13-rev") {
		t.Fatalf("texto = %s", txt)
	}
}

// R90-21: a CLI recusa segmento ".." e symlinks no caminho bruto antes de normalizar.
func TestRecursosGravarRecusaTraversalESymlinkBruto(t *testing.T) {
	env := ambiente(t)
	env["ORQ_TRABALHO_DIR"] = filepath.Join(t.TempDir(), "trabalho")
	env["ORQ_TMP_DIR"] = filepath.Join(t.TempDir(), "tmp")
	env["HOME"] = t.TempDir()
	ok(t, env, "coord", "registrar", "c", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "13", "--ate", "merge")

	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	dest := filepath.Join(base, "dest", "sub")
	link := filepath.Join(base, "link")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, link); err != nil {
		t.Fatal(err)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree-revisao", link+"/../wt"); r.code != 2 {
		t.Fatalf("--worktree-revisao com .. deveria falhar com exit 2: %d %s", r.code, r.err)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree", link+"/../wt", "--branch", "TG-13"); r.code != 2 {
		t.Fatalf("--worktree com .. deveria falhar com exit 2: %d %s", r.code, r.err)
	}
	if r := rodar(t, env, "recursos", "gravar", "13", "--repo", repo, "--worktree-revisao", link); r.code != 2 {
		t.Fatalf("--worktree-revisao symlink direto deveria falhar com exit 2: %d %s", r.code, r.err)
	}
}
