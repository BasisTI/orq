package upgrade

import (
	"context"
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

	"github.com/BasisTI/orq/internal/semdaemon"
)

const marcadorProvaUpgradeOK = "ORQ_PROVA_UPGRADE_ASSERCOES_OK"

// Capturados antes de semdaemon.Main limpar ORQ_* para propagar apenas o contexto de Postgres/Docker
// necessário ao subprocesso de regressão e o modo de prova negativa da guarda.
var (
	upgEnvTestDB     string
	upgEnvTestImg    string
	upgEnvTestLabels string
	upgProvaEscape   string
	upgAlvoEscape    string
)

func init() {
	upgEnvTestDB = os.Getenv("ORQ_TEST_DATABASE_URL")
	upgEnvTestImg = os.Getenv("ORQ_TEST_POSTGRES_IMAGE")
	upgEnvTestLabels = os.Getenv("ORQ_TEST_DOCKER_LABELS")
	upgProvaEscape = os.Getenv("ORQ_TEST_PROVA_UPGRADE_ESCAPE")
	upgAlvoEscape = os.Getenv("ORQ_TEST_ALVO_UPGRADE_ESCAPE")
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

// Regressão R3.1 / R3.2 / R3.3: qualquer lançamento dos binários compilados de teste do upgrade
// (Consultar direto, c.versao ou daemon) sob alteração transitória de ambiente (restaurada no
// t.Cleanup) é bloqueado antes de ler o orq.env externo e faz semdaemon.Main falhar com código 1.
func TestGuardaUpgradeDetectaEscapeEmTempoDeExecucao(t *testing.T) {
	switch upgProvaEscape {
	case "consulta_versao_direta":
		c := novaCasa(t)
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", upgAlvoEscape)
		if info, err := Consultar(context.Background(), c.goBin); err == nil {
			t.Fatalf("Consultar(%s) passou apesar de HERDR_PLUGIN_CONFIG_DIR externa: %+v", c.goBin, info)
		}
		t.Log(marcadorProvaUpgradeOK)
		return
	case "daemon_transitorio":
		c := novaCasa(t)
		t.Setenv("HERDR_PLUGIN_CONFIG_DIR", upgAlvoEscape)
		cmd := exec.Command(c.plugin, "daemon", "--detach", "--output", "json")
		cmd.Env = append(os.Environ(), "ORQ_STATE_DIR="+c.estado, "ORQ_SERVIDOR_URL="+c.servidor)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("daemon subiu apesar de HERDR_PLUGIN_CONFIG_DIR externa: %s", out)
		}
		t.Log(marcadorProvaUpgradeOK)
		return
	}
	if testing.Short() {
		t.Skip("sobe subprocesso de teste")
	}

	dirExclusivo := semdaemon.DirCurto(t, "orq-ue")
	cfgDir := filepath.Join(dirExclusivo, "cfg")
	cfgArq := filepath.Join(cfgDir, "orq.env")
	escrever(t, cfgArq, "ORQ_TEST_SENTINELA_ESCAPE=vazou\n", 0o600)

	for _, modo := range []string{"consulta_versao_direta", "daemon_transitorio"} {
		t.Run(modo, func(t *testing.T) {
			if err := os.Chtimes(cfgArq, time.Unix(1, 0), time.Unix(1000, 0)); err != nil {
				t.Fatalf("fixar atime inicial: %v", err)
			}
			cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestGuardaUpgradeDetectaEscapeEmTempoDeExecucao$")
			env := []string{
				"ORQ_TEST_PROVA_UPGRADE_ESCAPE=" + modo,
				"ORQ_TEST_ALVO_UPGRADE_ESCAPE=" + cfgDir,
			}
			for _, k := range []string{"PATH", "GOCACHE", "GOPATH", "GOMODCACHE", "DOCKER_HOST"} {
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
			if verr := validarSaidaGuardaUpgrade("TestGuardaUpgradeDetectaEscapeEmTempoDeExecucao", string(out), exitCodeUpgrade(err), cfgDir); verr != nil {
				t.Fatalf("%v\n%s", verr, out)
			}
			if at := atimeUnixUpgrade(t, cfgArq); at != 1 {
				t.Errorf("atime do orq.env externo %s avançou para %d (esperava 1, sem leitura)", cfgArq, at)
			}
		})
	}
}

func validarSaidaGuardaUpgrade(teste, saida string, code int, quer string) error {
	if code != 1 {
		return fmt.Errorf("esperava falha da guarda (exit 1), veio exit %d", code)
	}
	if strings.Contains(saida, "--- FAIL:") {
		return errors.New("o teste filho falhou em asserção (--- FAIL:); o exit 1 não veio só da guarda")
	}
	if !strings.Contains(saida, "--- PASS: "+teste) {
		return fmt.Errorf("ausente '--- PASS: %s' antes da reprovação pela guarda", teste)
	}
	if !strings.Contains(saida, marcadorProvaUpgradeOK) {
		return fmt.Errorf("ausente marcador %q de conclusão das asserções do filho", marcadorProvaUpgradeOK)
	}
	if !strings.Contains(saida, "FAIL: teste resolveu configuração ou socket fora dos temporários do pacote") || !strings.Contains(saida, quer) {
		return fmt.Errorf("saída sem relatório esperado da guarda (%q)", quer)
	}
	return nil
}

func exitCodeUpgrade(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func atimeUnixUpgrade(t *testing.T, caminho string) int64 {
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
