package cli

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/semdaemon"
	"github.com/BasisTI/orq/internal/web"
)

const marcadorProvaOK = "ORQ_PROVA_ASSERCOES_OK"

// Capturados antes de semdaemon.Main limpar ORQ_*: usados apenas nos testes de regressão que
// reexecutam o binário de teste com ambiente hostil ou em modo de prova negativa da guarda.
var (
	cliEnvTestDB     string
	cliEnvTestImg    string
	cliEnvTestLabels string
	cliProvaEscape   string
	cliAlvoEscape    string
)

func init() {
	cliEnvTestDB = os.Getenv("ORQ_TEST_DATABASE_URL")
	cliEnvTestImg = os.Getenv("ORQ_TEST_POSTGRES_IMAGE")
	cliEnvTestLabels = os.Getenv("ORQ_TEST_DOCKER_LABELS")
	cliProvaEscape = os.Getenv("ORQ_TEST_PROVA_ESCAPE")
	cliAlvoEscape = os.Getenv("ORQ_TEST_ALVO_ESCAPE")
}

// Regressão da orq #27 (equivalente em Go ao reproduzir-isolamento.py): com um HOME, XDG_CONFIG_HOME
// e HERDR_PLUGIN_CONFIG_DIR sintéticos contendo orq.env hostil apontando para um socket ocupado e
// diretórios sentinela, os testes que sobem daemon (--detach) e servidor passam sem tocar em nada
// fora dos temporários do pacote.
func TestRegressaoAmbienteHostil(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe subprocesso de teste")
	}
	dir := semdaemon.DirCurto(t, "orq-h")
	sockOcupado := filepath.Join(dir, "web.sock")
	ln, err := net.Listen("unix", sockOcupado)
	if err != nil {
		t.Fatalf("abrir socket ocupado: %v", err)
	}
	var conexoes atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conexoes.Add(1)
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })

	sentinela := filepath.Join(dir, "sentinela")
	orqEnvHostil := strings.Join([]string{
		"ORQ_WEB=unix:" + sockOcupado,
		"ORQ_WEB_PUBLICO=unix:" + sockOcupado,
		"ORQ_SERVIDOR_ESCUTA=unix:" + sockOcupado,
		"ORQ_SERVIDOR_URL=http://127.0.0.1:1",
		"ORQ_STATE_DIR=" + filepath.Join(sentinela, "state"),
		"ORQ_TRABALHO_DIR=" + filepath.Join(sentinela, "trabalho"),
		"ORQ_TMP_DIR=" + filepath.Join(sentinela, "tmp"),
		"ORQ_HERDR_BIN=/nao/existe/herdr-hostil",
	}, "\n") + "\n"

	homeHostil := filepath.Join(dir, "home")
	xdgHostil := filepath.Join(dir, "xdg")
	pluginHostil := filepath.Join(dir, "plugin")
	for _, arq := range []string{
		filepath.Join(homeHostil, ".config", "herdr", "plugins", "config", "orq", ArquivoAmbientePlugin),
		filepath.Join(xdgHostil, "herdr", "plugins", "config", "orq", ArquivoAmbientePlugin),
		filepath.Join(pluginHostil, ArquivoAmbientePlugin),
	} {
		escreverMkdir(t, arq, orqEnvHostil)
	}

	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^(TestDaemonDetach|TestServidorSobeEEncerra)$")
	cmd.Env = montarEnvHostilCLI(homeHostil, xdgHostil, pluginHostil, filepath.Join(dir, "run"), sockOcupado, sentinela)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("testes falharam sob ambiente hostil: %v\n%s", err, out)
	}
	if conexoes.Load() != 0 {
		t.Errorf("o socket ocupado recebeu %d conexões", conexoes.Load())
	}
	if _, err := os.Stat(sockOcupado); err != nil {
		t.Errorf("o socket ocupado sumiu ou foi alterado: %v", err)
	}
	if _, err := os.Stat(sentinela); !os.IsNotExist(err) {
		t.Errorf("o diretório sentinela foi tocado: %v", err)
	}
}

// Regressão da guarda em tempo de execução (R1.3 / R3.2 / R3.3 / R3.4): usa exclusivamente alvos
// temporários do pai fora da raiz do filho, bloqueia a leitura/abertura antes de tocar no disco e
// exige que todas as asserções do filho passem (ORQ_PROVA_ASSERCOES_OK e --- PASS:, sem --- FAIL:)
// antes de semdaemon.Main reprovar o pacote com código 1.
func TestGuardaDetectaEscapeEmTempoDeExecucao(t *testing.T) {
	switch cliProvaEscape {
	case "config_plugin":
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", cliAlvoEscape)
		comArq, lido := ambientePlugin(func(k string) string {
			if k == "HERDR_PLUGIN_CONFIG_DIR" {
				return cliAlvoEscape
			}
			return ""
		})
		if len(lido) != 0 || comArq("ORQ_TEST_SENTINELA_ESCAPE") != "" {
			t.Fatalf("orq.env externo foi lido apesar da guarda: %+v", lido)
		}
		t.Log(marcadorProvaOK)
		return
	case "socket_web":
		esc, err := web.Abrir("unix:"+cliAlvoEscape, func(string) string { return "" })
		if esc != nil {
			_ = esc.Close()
		}
		if err == nil {
			t.Fatal("esperava bloqueio antes de abrir socket fora da raiz")
		}
		t.Log(marcadorProvaOK)
		return
	case "socket_link":
		atalho := filepath.Join(t.TempDir(), "atalho")
		if err := os.Symlink(cliAlvoEscape, atalho); err != nil {
			t.Fatal(err)
		}
		esc, err := web.Abrir("unix:"+filepath.Join(atalho, "web.sock"), func(string) string { return "" })
		if esc != nil {
			_ = esc.Close()
		}
		if err == nil {
			t.Fatal("esperava bloqueio de socket novo sob symlink para fora da raiz")
		}
		t.Log(marcadorProvaOK)
		return
	case "filho_detach":
		t.Setenv("ORQ_TEST_MAIN", "1")
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", cliAlvoEscape)
		env := ambiente(t)
		for _, v := range enriquecer.VariavelBin {
			env[v] = "/nao/existe/bin"
		}
		sockFalso := filepath.Join(t.TempDir(), "sem.sock")
		env["HERDR_SOCKET_PATH"] = sockFalso
		t.Setenv("HERDR_SOCKET_PATH", sockFalso)
		t.Cleanup(func() { semdaemon.Parar(env["ORQ_STATE_DIR"]) })
		r := rodar(t, env, "daemon", "--detach", "--tick", "1h")
		if r.code == 0 {
			t.Fatalf("filho detach subiu apesar de HERDR_PLUGIN_CONFIG_DIR externa: %s", r.out)
		}
		t.Log(marcadorProvaOK)
		return
	case "filho_helper":
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", cliAlvoEscape)
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), "ORQ_TEST_HELPER=1", "ORQ_TEST_REPETIR=1", `ORQ_TEST_ARGS=["version"]`)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("filho helper passou apesar de HERDR_PLUGIN_CONFIG_DIR externa: %s", out)
		}
		t.Log(marcadorProvaOK)
		return
	}
	if testing.Short() {
		t.Skip("sobe subprocesso de teste")
	}

	dirExclusivo := semdaemon.DirCurto(t, "orq-esc")
	cfgDir := filepath.Join(dirExclusivo, "cfg")
	cfgArq := filepath.Join(cfgDir, ArquivoAmbientePlugin)
	escreverMkdir(t, cfgArq, "ORQ_TEST_SENTINELA_ESCAPE=vazou\n")
	sockNovoDir := filepath.Join(dirExclusivo, "sock-novo")
	sockNovo := filepath.Join(sockNovoDir, "web.sock")
	linkDestino := filepath.Join(dirExclusivo, "link-destino")
	if err := os.MkdirAll(linkDestino, 0o700); err != nil {
		t.Fatal(err)
	}

	casos := []struct {
		modo, alvo, quer string
		naoExiste        string
		conferirAtime    string
	}{
		{"config_plugin", cfgDir, cfgDir, "", cfgArq},
		{"socket_web", sockNovo, sockNovo, sockNovoDir, ""},
		{"socket_link", linkDestino, "web.sock", filepath.Join(linkDestino, "web.sock"), ""},
		{"filho_detach", cfgDir, cfgDir, "", cfgArq},
		{"filho_helper", cfgDir, cfgDir, "", cfgArq},
	}
	for _, caso := range casos {
		t.Run(caso.modo, func(t *testing.T) {
			if caso.conferirAtime != "" {
				if err := os.Chtimes(caso.conferirAtime, time.Unix(1, 0), time.Unix(1000, 0)); err != nil {
					t.Fatalf("fixar atime inicial: %v", err)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestGuardaDetectaEscapeEmTempoDeExecucao$")
			env := []string{
				"ORQ_TEST_PROVA_ESCAPE=" + caso.modo,
				"ORQ_TEST_ALVO_ESCAPE=" + caso.alvo,
			}
			for _, k := range []string{"PATH", "GOCACHE", "GOPATH", "GOMODCACHE", "DOCKER_HOST"} {
				if v := os.Getenv(k); v != "" {
					env = append(env, k+"="+v)
				}
			}
			if cliEnvTestDB != "" {
				env = append(env, "ORQ_TEST_DATABASE_URL="+cliEnvTestDB)
			}
			if cliEnvTestImg != "" {
				env = append(env, "ORQ_TEST_POSTGRES_IMAGE="+cliEnvTestImg)
			}
			if cliEnvTestLabels != "" {
				env = append(env, "ORQ_TEST_DOCKER_LABELS="+cliEnvTestLabels)
			}
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if verr := validarSaidaGuarda("TestGuardaDetectaEscapeEmTempoDeExecucao", string(out), exitCodeDe(err), caso.quer); verr != nil {
				t.Fatalf("%v\n%s", verr, out)
			}
			if caso.naoExiste != "" {
				if _, statErr := os.Stat(caso.naoExiste); !os.IsNotExist(statErr) {
					t.Errorf("caminho externo foi criado apesar do bloqueio: %s (%v)", caso.naoExiste, statErr)
				}
			}
			if caso.conferirAtime != "" {
				if at := atimeUnix(t, caso.conferirAtime); at != 1 {
					t.Errorf("atime do arquivo externo %s avançou para %d (esperava 1, sem leitura)", caso.conferirAtime, at)
				}
			}
		})
	}
}

// Regressão R3.3: se o teste filho falhar em alguma asserção (ou parar antes do marcador), o
// controle negativo tem de ficar vermelho, mesmo que semdaemon.Main também emita exit 1 com o
// relatório da guarda.
func TestControleNegativoRejeitaFalhaDeAssercaoDoFilho(t *testing.T) {
	const teste = "TestGuardaDetectaEscapeEmTempoDeExecucao"
	const alvo = "/tmp/exclusivo/cfg"
	valida := strings.Join([]string{
		"=== RUN   " + teste,
		"    isolamento_test.go:120: " + marcadorProvaOK,
		"--- PASS: " + teste + " (0.00s)",
		"PASS",
		"FAIL: teste resolveu configuração ou socket fora dos temporários do pacote:",
		"  config_plugin (leitura de orq.env): " + alvo,
	}, "\n")
	if err := validarSaidaGuarda(teste, valida, 1, alvo); err != nil {
		t.Fatalf("controle válido rejeitado: %v", err)
	}
	falhaAssercao := strings.Join([]string{
		"=== RUN   " + teste,
		"    isolamento_test.go:118: orq.env externo foi lido apesar da guarda",
		"--- FAIL: " + teste + " (0.00s)",
		"FAIL",
		"FAIL: teste resolveu configuração ou socket fora dos temporários do pacote:",
		"  config_plugin (leitura de orq.env): " + alvo,
	}, "\n")
	if err := validarSaidaGuarda(teste, falhaAssercao, 1, alvo); err == nil {
		t.Fatal("aceitou falha de asserção do filho como sucesso da guarda")
	}
	semMarcador := strings.Join([]string{
		"=== RUN   " + teste,
		"--- PASS: " + teste + " (0.00s)",
		"PASS",
		"FAIL: teste resolveu configuração ou socket fora dos temporários do pacote:",
		"  config_plugin (leitura de orq.env): " + alvo,
	}, "\n")
	if err := validarSaidaGuarda(teste, semMarcador, 1, alvo); err == nil {
		t.Fatal("aceitou saída sem marcador de conclusão das asserções")
	}
	if err := validarSaidaGuarda(teste, valida, 0, alvo); err == nil {
		t.Fatal("aceitou exit 0")
	}
}

func validarSaidaGuarda(teste, saida string, code int, quer string) error {
	if code != 1 {
		return fmt.Errorf("esperava falha da guarda (exit 1), veio exit %d", code)
	}
	if strings.Contains(saida, "--- FAIL:") {
		return errors.New("o teste filho falhou em asserção (--- FAIL:); o exit 1 não veio só da guarda")
	}
	if !strings.Contains(saida, "--- PASS: "+teste) {
		return fmt.Errorf("ausente '--- PASS: %s' antes da reprovação pela guarda", teste)
	}
	if !strings.Contains(saida, marcadorProvaOK) {
		return fmt.Errorf("ausente marcador %q de conclusão das asserções do filho", marcadorProvaOK)
	}
	if !strings.Contains(saida, "FAIL: teste resolveu configuração ou socket fora dos temporários do pacote") || !strings.Contains(saida, quer) {
		return fmt.Errorf("saída sem relatório esperado da guarda (%q)", quer)
	}
	return nil
}

func exitCodeDe(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func atimeUnix(t *testing.T, caminho string) int64 {
	t.Helper()
	st, err := os.Stat(caminho)
	if err != nil {
		t.Fatalf("stat %s: %v", caminho, err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("Stat_t indisponível")
	}
	return sys.Atim.Sec
}

func montarEnvHostilCLI(home, xdg, plugin, runtime, sock, sentinela string) []string {
	env := []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + xdg,
		"HERDR_PLUGIN_CONFIG_DIR=" + plugin,
		"XDG_RUNTIME_DIR=" + runtime,
		"ORQ_WEB=unix:" + sock,
		"ORQ_WEB_PUBLICO=unix:" + sock,
		"ORQ_SERVIDOR_ESCUTA=unix:" + sock,
		"ORQ_SERVIDOR_URL=http://127.0.0.1:1",
		"ORQ_STATE_DIR=" + filepath.Join(sentinela, "state"),
		"ORQ_TRABALHO_DIR=" + filepath.Join(sentinela, "trabalho"),
		"ORQ_TMP_DIR=" + filepath.Join(sentinela, "tmp"),
		"HERDR_SOCKET_PATH=" + sock,
	}
	for _, k := range []string{"PATH", "GOCACHE", "GOPATH", "GOMODCACHE", "DOCKER_HOST", "LANG", "LC_ALL", "TZ", "USER"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if cliEnvTestDB != "" {
		env = append(env, "ORQ_TEST_DATABASE_URL="+cliEnvTestDB)
	}
	if cliEnvTestImg != "" {
		env = append(env, "ORQ_TEST_POSTGRES_IMAGE="+cliEnvTestImg)
	}
	if cliEnvTestLabels != "" {
		env = append(env, "ORQ_TEST_DOCKER_LABELS="+cliEnvTestLabels)
	}
	return env
}
