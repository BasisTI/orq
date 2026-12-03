package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestVersionTrazCommitESchema(t *testing.T) {
	env := ambiente(t)
	var v struct {
		Versao string
		Commit string
		Schema int
	}
	if err := json.Unmarshal([]byte(ok(t, env, "version")), &v); err != nil || v.Versao == "" || v.Schema != central.Schema() {
		t.Fatalf("version = %+v, %v", v, err)
	}
	if txt := ok(t, env, "--output", "text", "version"); !strings.HasPrefix(txt, "orq ") {
		t.Fatalf("texto = %q", txt)
	}
}

func TestUpgradeRefInvalido(t *testing.T) {
	env := ambiente(t)
	if r := rodar(t, env, "upgrade", "--ref", "--yes"); r.code != 2 || !strings.Contains(r.err, `"uso"`) {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
}

// Sem go install nem plugin, o upgrade não tem o que atualizar: diz isso e não abre o banco.
func TestUpgradeSemNadaNaoAbreOBanco(t *testing.T) {
	env := ambiente(t)
	env["HOME"] = t.TempDir()
	env["ORQ_GO_BIN"] = "/nao/existe/go"
	env["ORQ_HERDR_BIN"] = "/nao/existe/herdr"
	r := rodar(t, env, "upgrade")
	if r.code != 4 || !strings.Contains(r.err, `"upgrade_incompleto"`) {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	var res struct {
		OK     bool
		Etapas []struct{ Nome, Estado string }
	}
	if err := json.Unmarshal([]byte(r.out), &res); err != nil || res.OK || len(res.Etapas) != 2 {
		t.Fatalf("saída = %q, %v", r.out, err)
	}
	if _, existe, err := central.LerEstado(context.Background(), env["ORQ_DATABASE_URL"]); err != nil || existe {
		t.Fatalf("o upgrade criou o banco: existe = %v, %v", existe, err)
	}
	if txt := rodar(t, env, "--output", "text", "upgrade"); !strings.Contains(txt.out, "pulado") {
		t.Fatalf("texto = %q", txt.out)
	}
}

// outroOrq grava um orq falso no PATH que responde a `version` com a saída dada.
func outroOrq(t *testing.T, saida string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "orq"), []byte("#!/bin/sh\ncase \"$1\" in version) echo '"+saida+"' ;; *) exit 1 ;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func ambienteSemFerramentas(t *testing.T, path string) map[string]string {
	env := ambiente(t)
	env["HOME"] = t.TempDir()
	env["PATH"] = path
	env["ORQ_GO_BIN"] = "/nao/existe/go"
	env["ORQ_HERDR_BIN"] = "/nao/existe/herdr"
	return env
}

// avisos roda o aviso que precede uma migration, com o ambiente dado, e devolve o stderr.
func avisos(env map[string]string, m central.Migracao) string {
	var errOut bytes.Buffer
	a := &App{Err: &errOut, Env: func(k string) string { return env[k] }}
	a.avisarLeitores(m)
	return errOut.String()
}

// Antes de migrar, o orq novo avisa de cada orq conhecido que deixa de abrir o banco.
func TestAvisaAntesDeMigrarQuemNaoAbreOBanco(t *testing.T) {
	// Um orq anterior ao leitor mínimo: a saída de `version` não traz schema.
	env := ambienteSemFerramentas(t, outroOrq(t, `{"versao":"0.3.0-1-gaaaaaaa"}`))
	saida := avisos(env, central.Migracao{De: 14, Para: 15, LeitorMinimo: 15, EscritorMinimo: 15})
	for _, quer := range []string{"aviso: ao migrar o banco da versão 14 para a 15", "deixa de abrir o banco (versao_do_banco)", "0.3.0-1-gaaaaaaa", "orq upgrade"} {
		if !strings.Contains(saida, quer) {
			t.Errorf("stderr sem %q:\n%s", quer, saida)
		}
	}
}

func TestNaoAvisaDeQuemAindaAbreEEscreveNoBanco(t *testing.T) {
	env := ambienteSemFerramentas(t, outroOrq(t, `{"versao":"0.5.0","commit":"cccccccccccc","schema":15}`))
	if saida := avisos(env, central.Migracao{De: 14, Para: 15, LeitorMinimo: 14, EscritorMinimo: 15}); saida != "" {
		t.Fatalf("stderr %q", saida)
	}
}

func TestAvisaDeQuemPassaASoLerOBanco(t *testing.T) {
	env := ambienteSemFerramentas(t, outroOrq(t, `{"versao":"0.4.0","commit":"cccccccccccc","schema":14}`))
	saida := avisos(env, central.Migracao{De: 14, Para: 15, LeitorMinimo: 14, EscritorMinimo: 15})
	if !strings.Contains(saida, "passa a abrir o banco só para leitura") || strings.Contains(saida, "deixa de abrir") {
		t.Fatalf("stderr %q", saida)
	}
}

// Banco novo (nenhum outro orq o usa ainda) não consulta ninguém.
func TestBancoNovoNaoConsultaOutrosBinarios(t *testing.T) {
	env := ambienteSemFerramentas(t, outroOrq(t, `{"versao":"0.3.0-1-gaaaaaaa"}`))
	if r := rodar(t, env, "coord", "list"); r.code != 0 || r.err != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.err)
	}
}
