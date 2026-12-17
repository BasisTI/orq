package upgrade

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/BasisTI/orq/internal/semdaemon"
)

// Capturados antes de semdaemon.Main limpar ORQ_* para propagar apenas o contexto de Postgres/Docker
// necessário ao subprocesso de regressão.
var (
	upgEnvTestDB     string
	upgEnvTestImg    string
	upgEnvTestLabels string
)

func init() {
	upgEnvTestDB = os.Getenv("ORQ_TEST_DATABASE_URL")
	upgEnvTestImg = os.Getenv("ORQ_TEST_POSTGRES_IMAGE")
	upgEnvTestLabels = os.Getenv("ORQ_TEST_DOCKER_LABELS")
}

// Regressão da orq #27 (equivalente em Go ao reproduzir-isolamento.py): com um HOME, XDG_CONFIG_HOME
// e HERDR_PLUGIN_CONFIG_DIR sintéticos contendo orq.env hostil apontando para um socket ocupado e
// diretórios sentinela, TestUpgradeAtualizaOsDoisBinariosEODaemon passa sem tocar em nada fora dos
// temporários do pacote.
func TestRegressaoUpgradeAmbienteHostil(t *testing.T) {
	if testing.Short() {
		t.Skip("sobe subprocesso de teste")
	}
	dir := semdaemon.DirCurto(t, "orq-uh")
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
		filepath.Join(homeHostil, ".config", "herdr", "plugins", "config", "orq", "orq.env"),
		filepath.Join(xdgHostil, "herdr", "plugins", "config", "orq", "orq.env"),
		filepath.Join(pluginHostil, "orq.env"),
	} {
		escrever(t, arq, orqEnvHostil, 0o600)
	}

	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestUpgradeAtualizaOsDoisBinariosEODaemon$")
	env := []string{
		"HOME=" + homeHostil,
		"XDG_CONFIG_HOME=" + xdgHostil,
		"HERDR_PLUGIN_CONFIG_DIR=" + pluginHostil,
		"XDG_RUNTIME_DIR=" + filepath.Join(dir, "run"),
		"ORQ_WEB=unix:" + sockOcupado,
		"ORQ_WEB_PUBLICO=unix:" + sockOcupado,
		"ORQ_SERVIDOR_ESCUTA=unix:" + sockOcupado,
		"ORQ_SERVIDOR_URL=http://127.0.0.1:1",
		"ORQ_STATE_DIR=" + filepath.Join(sentinela, "state"),
		"ORQ_TRABALHO_DIR=" + filepath.Join(sentinela, "trabalho"),
		"ORQ_TMP_DIR=" + filepath.Join(sentinela, "tmp"),
		"HERDR_SOCKET_PATH=" + sockOcupado,
	}
	for _, k := range []string{"PATH", "GOCACHE", "GOPATH", "GOMODCACHE", "DOCKER_HOST", "LANG", "LC_ALL", "TZ", "USER"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if upgEnvTestDB != "" {
		env = append(env, "ORQ_TEST_DATABASE_URL="+upgEnvTestDB)
	}
	if upgEnvTestImg != "" {
		env = append(env, "ORQ_TEST_POSTGRES_IMAGE="+upgEnvTestImg)
	}
	if upgEnvTestLabels != "" {
		env = append(env, "ORQ_TEST_DOCKER_LABELS="+upgEnvTestLabels)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("upgrade falhou sob ambiente hostil: %v\n%s", err, out)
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
