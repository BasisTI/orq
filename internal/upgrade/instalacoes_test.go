package upgrade

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// Regressão r1 (Bloqueante + Menor): limpeza preserva geração com cwd vivo, trava .in-use /
// trava de mutação ativa e recusa checkout simbólico.
func TestLimpezaPreservaCwdTravasECheckoutSimbolico(t *testing.T) {
	raiz := t.TempDir()
	base := filepath.Join(raiz, "github-installations", "orq")
	mkGen := func(nome string) string {
		p := filepath.Join(base, nome, "checkout")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	atual := mkGen("1-0")
	genCwd := mkGen("2-0")
	genInUse := mkGen("3-0")
	genLivre := mkGen("5-0")
	_ = genLivre

	// 4-0: checkout simbólico + arquivo irmão não podem ser removidos.
	alvoExterno := filepath.Join(raiz, "alvo-externo")
	if err := os.MkdirAll(alvoExterno, 0o755); err != nil {
		t.Fatal(err)
	}
	genSym := filepath.Join(base, "4-0")
	if err := os.MkdirAll(genSym, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(alvoExterno, filepath.Join(genSym, "checkout")); err != nil {
		t.Fatal(err)
	}
	escrever(t, filepath.Join(genSym, "backup.txt"), "manter", 0o644)

	// /proc falso com processo cujo exe é /usr/bin/go e cwd é genCwd (simulando build em curso).
	procFalso := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procFalso, "5151"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/go", filepath.Join(procFalso, "5151", "exe")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(genCwd, filepath.Join(procFalso, "5151", "cwd")); err != nil {
		t.Fatal(err)
	}

	// Trava .in-use em 3-0 segurada com flock.
	inUsePath := filepath.Join(filepath.Dir(genInUse), ".in-use")
	fInUse, err := os.OpenFile(inUsePath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(fInUse.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Flock(int(fInUse.Fd()), syscall.LOCK_UN); _ = fInUse.Close() }()

	herdrFake := filepath.Join(raiz, "herdr-fake")
	escrever(t, herdrFake, `#!/bin/sh
echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"`+atual+`","enabled":true}],"type":"plugin_list"}}'
`, 0o755)
	amb := Ambiente{
		Env: func(k string) string {
			if k == "ORQ_HERDR_BIN" {
				return herdrFake
			}
			return ""
		},
		Dir:      filepath.Join(raiz, "estado"),
		ProcRaiz: procFalso,
	}

	// Primeiro: com trava de mutação no diretório-pai, nada (nem 5-0) é removido.
	mutLockPath := filepath.Join(base, ".lock")
	fMut, err := os.OpenFile(mutLockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(fMut.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	rem, pres, err := amb.limparInstalacoesAntigas(context.Background(), atual)
	if err != nil || len(rem) != 0 || len(pres) != 0 {
		t.Fatalf("com trava de mutação: rem=%v pres=%v err=%v", rem, pres, err)
	}
	if _, err := os.Stat(filepath.Join(base, "5-0")); err != nil {
		t.Fatalf("5-0 foi removida sob trava de mutação: %v", err)
	}
	_ = syscall.Flock(int(fMut.Fd()), syscall.LOCK_UN)
	_ = fMut.Close()

	// Sem trava de mutação: 5-0 é removida; 2-0 (cwd), 3-0 (.in-use) e 4-0 (checkout simbólico) ficam intactas.
	rem, pres, err = amb.limparInstalacoesAntigas(context.Background(), atual)
	if err != nil {
		t.Fatalf("limparInstalacoesAntigas: %v", err)
	}
	if len(rem) != 1 || !strings.HasSuffix(rem[0], "/5-0") {
		t.Errorf("removidas = %v, queria apenas 5-0", rem)
	}
	if len(pres) != 2 {
		t.Errorf("preservadas = %v, queria 2-0 e 3-0", pres)
	}
	for _, manter := range []string{
		filepath.Join(base, "1-0", "checkout"),
		filepath.Join(base, "2-0", "checkout"),
		filepath.Join(base, "3-0", "checkout"),
		filepath.Join(base, "4-0", "backup.txt"),
	} {
		if _, err := os.Stat(manter); err != nil {
			t.Errorf("deveria ter preservado %s: %v", manter, err)
		}
	}
}

// Regressão r1 (Sério): symlink em GOBIN apontando para geração anterior do plugin não dispara
// `go install` e termina com sucesso mesmo com o proxy Go indisponível.
func TestUpgradeLinkAntigoEmGOBINNaoDisparaGoInstall(t *testing.T) {
	c := novaCasa(t)
	c.instalarNovo()
	c.falha("go") // proxy Go fora do ar

	baseInst := filepath.Join(c.raiz, ".config", "herdr", "plugins", "github-installations", "orq")
	inst1 := filepath.Join(baseInst, "1-0", "checkout")
	inst2 := filepath.Join(baseInst, "2-0", "checkout")
	inst3 := filepath.Join(baseInst, "3-0", "checkout")
	copiar(t, c.antigo, filepath.Join(inst1, "bin", "orq"))
	copiar(t, c.antigo, filepath.Join(inst2, "bin", "orq"))

	// GOBIN/orq é symlink para a geração 1-0 (anterior à 2-0 registrada no Herdr), e é o único no PATH.
	if err := os.Remove(c.goBin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst1, "bin", "orq"), c.goBin); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(c.path)
	c.env["PATH"] = filepath.Dir(c.goBin)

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

	amb := c.ambiente()
	amb.ProcRaiz = t.TempDir()
	r, err := Executar(context.Background(), amb, Opcoes{Ref: "main"})
	if err != nil || !r.OK {
		t.Fatalf("upgrade falhou com link antigo em GOBIN: %v\n%+v", err, r)
	}
	if e := etapa(r, "go install"); e.Estado != "pulado" {
		t.Errorf("go install deveria ser pulado, veio %+v", e)
	}
	if got := c.versao(c.goBin).Commit; got != commitNovo {
		t.Errorf("GOBIN/orq commit = %s, queria %s", got, commitNovo)
	}
}

// Regressão r2 (Bloqueante): trava real do Herdr em `plugins/.locks/.<id>.lock`, reconsulta
// falhando aborta sem remover nada, e reconsulta sob trava vendo nova geração `2-0` preserva `2-0`.
func TestLimpezaRespeitaTravaRealHerdrEReconsultaSobTrava(t *testing.T) {
	raiz := t.TempDir()
	pluginsDir := filepath.Join(raiz, "plugins")
	id := "orq-dd9c25967736"
	base := filepath.Join(pluginsDir, "github-installations", id)
	mkGen := func(nome string) string {
		p := filepath.Join(base, nome, "checkout")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		escrever(t, filepath.Join(p, "bin", "orq"), "#!/bin/sh\nexit 0\n", 0o755)
		return p
	}
	gen1 := mkGen("1-0")
	gen2 := mkGen("2-0")
	gen3 := mkGen("3-0")

	estadoHerdr := filepath.Join(raiz, "herdr-atual")
	falharHerdr := filepath.Join(raiz, "herdr-falhar")
	herdrFake := filepath.Join(raiz, "herdr-fake")
	escrever(t, herdrFake, `#!/bin/sh
if [ -e '`+falharHerdr+`' ]; then exit 1; fi
raiz=$(cat '`+estadoHerdr+`')
echo '{"id":"cli:plugin","result":{"plugins":[{"plugin_id":"orq","plugin_root":"'"$raiz"'","enabled":true}],"type":"plugin_list"}}'
`, 0o755)
	escrever(t, estadoHerdr, gen1, 0o644)

	amb := Ambiente{
		Env: func(k string) string {
			if k == "ORQ_HERDR_BIN" {
				return herdrFake
			}
			return ""
		},
		Dir:      filepath.Join(raiz, "estado"),
		ProcRaiz: t.TempDir(),
	}

	// (a) Trava real do Herdr em plugins/.locks/.<id>.lock ocupada -> pula limpeza inteira.
	travaReal := filepath.Join(pluginsDir, ".locks", "."+id+".lock")
	if err := os.MkdirAll(filepath.Dir(travaReal), 0o755); err != nil {
		t.Fatal(err)
	}
	fLock, err := os.OpenFile(travaReal, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(fLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	rem, pres, err := amb.limparInstalacoesAntigas(context.Background(), gen1)
	if err != nil || len(rem) != 0 || len(pres) != 0 {
		t.Fatalf("sob trava real do Herdr: rem=%v pres=%v err=%v", rem, pres, err)
	}
	for _, p := range []string{gen1, gen2, gen3} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("removeu %s sob trava real do Herdr: %v", p, err)
		}
	}
	_ = syscall.Flock(int(fLock.Fd()), syscall.LOCK_UN)
	_ = fLock.Close()

	// (b) Reconsulta falhando -> aborta sem remover nada.
	escrever(t, falharHerdr, "1", 0o644)
	rem, pres, err = amb.limparInstalacoesAntigas(context.Background(), gen1)
	if err != nil || len(rem) != 0 || len(pres) != 0 {
		t.Fatalf("com reconsulta falhando: rem=%v pres=%v err=%v", rem, pres, err)
	}
	for _, p := range []string{gen1, gen2, gen3} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("removeu %s com reconsulta falhando: %v", p, err)
		}
	}
	_ = os.Remove(falharHerdr)

	// (c) Reconsulta sob trava vê que a geração ativa mudou para 2-0 -> preserva 2-0 e remove 1-0 e 3-0.
	escrever(t, estadoHerdr, gen2, 0o644)
	rem, _, err = amb.limparInstalacoesAntigas(context.Background(), gen1)
	if err != nil {
		t.Fatalf("limparInstalacoesAntigas: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gen2, "bin", "orq")); err != nil {
		t.Fatalf("geração ativa 2-0 foi removida: %v", err)
	}
	if len(rem) != 2 {
		t.Errorf("removidas = %v, queria 1-0 e 3-0", rem)
	}
}
