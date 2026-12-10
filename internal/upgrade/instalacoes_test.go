package upgrade

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Simula o layout real do Herdr (github-installations/<id>/<n>-0/checkout) em diretório temporário:
// - link do PATH apontando para instalação numerada anterior (orq#112)
// - upgrade cria nova instalação numerada, atualiza o link estável e o link do PATH, reinicia o daemon
// - termina "tudo na mesma versão" e remove as instalações antigas sem uso.
func TestUpgradeSincronizaLinkPATHLayoutNumeradoELimpaAntigas(t *testing.T) {
	c := novaCasa(t)
	c.instalarNovo()

	// Substitui o plugin simples da casa pelo layout github-installations/orq/<n>-0/checkout.
	baseInst := filepath.Join(c.raiz, ".config", "herdr", "plugins", "github-installations", "orq")
	inst1 := filepath.Join(baseInst, "1-0", "checkout")
	inst2 := filepath.Join(baseInst, "2-0", "checkout")
	inst3 := filepath.Join(baseInst, "3-0", "checkout")
	copiar(t, c.antigo, filepath.Join(inst1, "bin", "orq"))
	copiar(t, c.antigo, filepath.Join(inst2, "bin", "orq"))

	// Remove o go install para testar o fluxo focado no plugin + link do PATH.
	if err := os.Remove(c.goBin); err != nil {
		t.Fatal(err)
	}
	// Link do PATH apontando para a instalação numerada anterior (2-0), como na orq#112.
	if err := os.Remove(c.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst2, "bin", "orq"), c.path); err != nil {
		t.Fatal(err)
	}

	// Estado do herdr falso: antes do install retorna 2-0; depois do install cria 3-0 e retorna 3-0.
	marcador := filepath.Join(c.raiz, "instalou-3")
	escrever(t, filepath.Join(c.raiz, "bin", "herdr"), `#!/bin/sh
case "$1 $2" in
"plugin list")
	if [ -e '`+marcador+`' ]; then
		echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"`+inst3+`","enabled":true}],"type":"plugin_list"}}'
	else
		echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"`+inst2+`","enabled":true}],"type":"plugin_list"}}'
	fi ;;
"plugin install")
	mkdir -p '`+filepath.Join(inst3, "bin")+`'
	cp '`+c.fonteNova()+`' '`+filepath.Join(inst3, "bin", "orq")+`'
	touch '`+marcador+`' ;;
esac
`, 0o755)

	c.subirDaemon(filepath.Join(inst2, "bin", "orq"))

	amb := c.ambiente()
	amb.ProcRaiz = t.TempDir() // /proc simulado sem processos extras usando 1-0 ou 2-0
	r, err := Executar(context.Background(), amb, Opcoes{Ref: "main"})
	if err != nil || !r.OK {
		t.Fatalf("upgrade falhou: %v\n%+v", err, r)
	}

	// O link do PATH agora aponta para o caminho estável, que resolve para 3-0/checkout/bin/orq.
	alvoPATH, err := os.Readlink(c.path)
	if err != nil || alvoPATH != amb.LinkEstavel() {
		t.Fatalf("link do PATH = %q (err=%v), queria %q", alvoPATH, err, amb.LinkEstavel())
	}
	if got := c.versao(c.path).Commit; got != commitNovo {
		t.Fatalf("versão do PATH = %s, queria %s", got, commitNovo)
	}

	// Sobrou apenas 3-0; 1-0 e 2-0 foram removidos.
	for _, antiga := range []string{filepath.Join(baseInst, "1-0"), filepath.Join(baseInst, "2-0")} {
		if _, err := os.Stat(antiga); !os.IsNotExist(err) {
			t.Errorf("instalação antiga não foi removida: %s", antiga)
		}
	}
	if _, err := os.Stat(filepath.Join(baseInst, "3-0", "checkout", "bin", "orq")); err != nil {
		t.Errorf("instalação corrente sumiu: %v", err)
	}
	if len(r.InstalacoesRemovidas) != 2 {
		t.Errorf("InstalacoesRemovidas = %v, queria 2", r.InstalacoesRemovidas)
	}
}

// Instalações antigas em uso por um processo vivo (ex.: um orq tui aberto) são preservadas.
func TestUpgradePreservaInstalacaoEmUsoPorProcessoVivo(t *testing.T) {
	c := novaCasa(t)
	c.instalarNovo()
	if err := os.Remove(c.goBin); err != nil {
		t.Fatal(err)
	}

	baseInst := filepath.Join(c.raiz, ".config", "herdr", "plugins", "github-installations", "orq")
	inst1 := filepath.Join(baseInst, "1-0", "checkout")
	inst2 := filepath.Join(baseInst, "2-0", "checkout")
	inst3 := filepath.Join(baseInst, "3-0", "checkout")
	copiar(t, c.antigo, filepath.Join(inst1, "bin", "orq"))
	copiar(t, c.antigo, filepath.Join(inst2, "bin", "orq"))
	// Diretório fora do padrão nunca deve ser removido.
	estranho := filepath.Join(baseInst, "nao-tocar")
	escrever(t, filepath.Join(estranho, "arquivo.txt"), "ok", 0o644)

	if err := os.Remove(c.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst2, "bin", "orq"), c.path); err != nil {
		t.Fatal(err)
	}

	marcador := filepath.Join(c.raiz, "instalou-3")
	escrever(t, filepath.Join(c.raiz, "bin", "herdr"), `#!/bin/sh
case "$1 $2" in
"plugin list")
	if [ -e '`+marcador+`' ]; then
		echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"`+inst3+`","enabled":true}],"type":"plugin_list"}}'
	else
		echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"`+inst2+`","enabled":true}],"type":"plugin_list"}}'
	fi ;;
"plugin install")
	mkdir -p '`+filepath.Join(inst3, "bin")+`'
	cp '`+c.fonteNova()+`' '`+filepath.Join(inst3, "bin", "orq")+`'
	touch '`+marcador+`' ;;
esac
`, 0o755)

	// Simula um processo vivo usando 1-0/checkout/bin/orq em /proc falso.
	procFalso := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procFalso, "4242"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst1, "bin", "orq"), filepath.Join(procFalso, "4242", "exe")); err != nil {
		t.Fatal(err)
	}

	amb := c.ambiente()
	amb.ProcRaiz = procFalso
	r, err := Executar(context.Background(), amb, Opcoes{Ref: "main"})
	if err != nil || !r.OK {
		t.Fatalf("upgrade falhou: %v\n%+v", err, r)
	}

	// 1-0 foi preservada (em uso), 2-0 foi removida, nao-tocar intocado.
	if _, err := os.Stat(filepath.Join(baseInst, "1-0")); err != nil {
		t.Errorf("1-0 (em uso) foi removida: %v", err)
	}
	if _, err := os.Stat(filepath.Join(baseInst, "2-0")); !os.IsNotExist(err) {
		t.Errorf("2-0 (sem uso) não foi removida")
	}
	if _, err := os.Stat(filepath.Join(estranho, "arquivo.txt")); err != nil {
		t.Errorf("diretório fora do padrão foi removido: %v", err)
	}
	if len(r.InstalacoesPreservadas) != 1 || !strings.HasSuffix(r.InstalacoesPreservadas[0], "/1-0") {
		t.Errorf("InstalacoesPreservadas = %v", r.InstalacoesPreservadas)
	}
	if len(r.InstalacoesRemovidas) != 1 || !strings.HasSuffix(r.InstalacoesRemovidas[0], "/2-0") {
		t.Errorf("InstalacoesRemovidas = %v", r.InstalacoesRemovidas)
	}
}

// Link do PATH no layout antigo do Herdr (~/.config/herdr/plugins/orq/bin/orq) também é migrado.
func TestUpgradeLinkPATHLayoutAntigo(t *testing.T) {
	c := novaCasa(t)
	c.instalarNovo()
	if err := os.Remove(c.goBin); err != nil {
		t.Fatal(err)
	}
	antigoHerdr := filepath.Join(c.raiz, ".config", "herdr", "plugins", "orq", "bin", "orq")
	copiar(t, c.antigo, antigoHerdr)
	if err := os.Remove(c.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(antigoHerdr, c.path); err != nil {
		t.Fatal(err)
	}

	r, err := c.executar(Opcoes{})
	if err != nil || !r.OK {
		t.Fatalf("upgrade falhou: %v\n%+v", err, r)
	}
	if got := c.versao(c.path).Commit; got != commitNovo {
		t.Fatalf("PATH commit = %s, queria %s", got, commitNovo)
	}
}

func TestDiretorioInstalacoesValidaLayout(t *testing.T) {
	dir := t.TempDir()
	valido := filepath.Join(dir, "github-installations", "orq", "12-0", "checkout")
	if err := os.MkdirAll(valido, 0o755); err != nil {
		t.Fatal(err)
	}
	pai, atual, ok := diretorioInstalacoes(valido)
	if !ok || !strings.HasSuffix(pai, "/github-installations/orq") || !strings.HasSuffix(atual, "/12-0") {
		t.Fatalf("valido = (%q, %q, %v)", pai, atual, ok)
	}
	for _, invalido := range []string{
		"",
		filepath.Join(dir, "plugins", "orq"),
		filepath.Join(dir, "github-installations", "orq", "main", "checkout"),
		filepath.Join(dir, "github-installations", "orq", "12-0", "outro"),
		filepath.Join(dir, "outro-pai", "orq", "12-0", "checkout"),
	} {
		if _, _, ok := diretorioInstalacoes(invalido); ok {
			t.Errorf("aceitou caminho inválido: %q", invalido)
		}
	}
}
