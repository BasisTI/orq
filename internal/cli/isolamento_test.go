package cli

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/BasisTI/orq/internal/semdaemon"
	"github.com/BasisTI/orq/internal/web"
)

// Capturados antes de semdaemon.Main limpar ORQ_*: usados apenas nos testes de regressão que
// reexecutam o binário de teste com ambiente hostil ou em modo de prova negativa da guarda.
var (
	cliEnvTestDB     string
	cliEnvTestImg    string
	cliEnvTestLabels string
	cliProvaEscape   string
)

func init() {
	cliEnvTestDB = os.Getenv("ORQ_TEST_DATABASE_URL")
	cliEnvTestImg = os.Getenv("ORQ_TEST_POSTGRES_IMAGE")
	cliEnvTestLabels = os.Getenv("ORQ_TEST_DOCKER_LABELS")
	cliProvaEscape = os.Getenv("ORQ_TEST_PROVA_ESCAPE")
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

// Regressão da guarda em tempo de execução (R1.3): mesmo quando o teste restaura o ambiente no
// cleanup (t.Setenv), a resolução de config do plugin ou de socket web fora da raiz do pacote na
// hora de uso faz semdaemon.Main falhar com código 1.
func TestGuardaDetectaEscapeEmTempoDeExecucao(t *testing.T) {
	switch cliProvaEscape {
	case "config_plugin":
		fora := "/tmp/escape-config-orq-27"
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", fora)
		_ = rodar(t, map[string]string{"HERDR_PLUGIN_CONFIG_DIR": fora}, "version")
		return
	case "socket_web":
		fora := "/tmp/nao-existe-orq-27/web.sock"
		_, _ = web.Abrir("unix:"+fora, func(string) string { return "" })
		return
	}
	if testing.Short() {
		t.Skip("sobe subprocesso de teste")
	}
	for _, caso := range []struct {
		modo, quer string
	}{
		{"config_plugin", "/tmp/escape-config-orq-27"},
		{"socket_web", "/tmp/nao-existe-orq-27/web.sock"},
	} {
		t.Run(caso.modo, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestGuardaDetectaEscapeEmTempoDeExecucao$")
			env := []string{"ORQ_TEST_PROVA_ESCAPE=" + caso.modo}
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
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 1 {
				t.Fatalf("esperava falha da guarda (exit 1), veio %v\n%s", err, out)
			}
			s := string(out)
			if !strings.Contains(s, "FAIL: teste resolveu configuração ou socket fora dos temporários do pacote") || !strings.Contains(s, caso.quer) {
				t.Fatalf("saída sem relatório esperado (%q):\n%s", caso.quer, s)
			}
		})
	}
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
