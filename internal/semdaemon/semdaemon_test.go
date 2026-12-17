package semdaemon

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Com ORQ_SEMDAEMON_FILHO, o binário de teste faz o papel de um `orq daemon` que não sai.
func TestMain(m *testing.M) {
	switch os.Getenv("ORQ_SEMDAEMON_FILHO") {
	case "1":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "ignora":
		// Ignora SIGTERM sem gerar filho (o runtime do Go não faz fork) e só avisa que está pronto
		// depois de instalar o Ignore, para o teste não mandar o SIGTERM antes.
		signal.Ignore(syscall.SIGTERM)
		if err := os.WriteFile(os.Getenv("ORQ_SEMDAEMON_PRONTO"), nil, 0o600); err != nil {
			os.Exit(2)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Cada processo filho tem um único Wait, numa goroutine do helper: dois Wait no mesmo exec.Cmd
// são uma corrida de dados. O teste espera pelo canal devolvido; o Cleanup mata e espera o mesmo
// canal, sem chamar Wait de novo.
func esperar(t *testing.T, cmd *exec.Cmd) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return done
}

func falso(t *testing.T, estado string) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "daemon")
	cmd.Env = append(os.Environ(), "ORQ_SEMDAEMON_FILHO=1", "ORQ_STATE_DIR="+estado)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, esperar(t, cmd)
}

// ignoraTerm é o binário de teste reexecutado como um processo que ignora SIGTERM, não gera
// filhos e só devolve depois de avisar que está pronto. O estado vai como argumento, que é onde
// a varredura o acha, como no processo falso do teste do upgrade.
func ignoraTerm(t *testing.T, estado string) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	pronto := filepath.Join(t.TempDir(), "pronto")
	cmd := exec.Command(os.Args[0], "daemon", estado)
	cmd.Env = append(os.Environ(), "ORQ_SEMDAEMON_FILHO=ignora", "ORQ_SEMDAEMON_PRONTO="+pronto)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := esperar(t, cmd)
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(pronto); err == nil {
			return cmd, done
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("o processo que ignora SIGTERM não ficou pronto")
	return nil, nil
}

func raizPrivada(t *testing.T) string {
	t.Helper()
	raiz, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(raiz) })
	return raiz
}

func vivo(pid int) bool { return syscall.Kill(pid, 0) == nil }

// O teste que deixa um daemon vivo é achado, nomeado e encerrado.
func TestAcharEEncerrarDaemonDeixadoDeProposito(t *testing.T) {
	raiz := raizPrivada(t)
	estado := filepath.Join(raiz, "TestQueVaza123", "001", "estado")
	cmd, done := falso(t, estado)

	vazados := Encerrar(raiz)
	if len(vazados) != 1 || vazados[0].PID != cmd.Process.Pid || vazados[0].Teste != "TestQueVaza" || vazados[0].Caminho != estado {
		t.Fatalf("vazados = %+v", vazados)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("o daemon continuou vivo")
	}
	if rel := Relatorio(vazados); !strings.Contains(rel, "TestQueVaza") || !strings.Contains(rel, "FAIL") {
		t.Fatalf("relatório = %q", rel)
	}
	if again := Procurar(raiz); len(again) != 0 {
		t.Fatalf("sobrou %+v", again)
	}
}

// Daemon fora da raiz (o real, o de outro pacote) e processo que não é `daemon` ficam em paz.
func TestIgnoraProcessoForaDaRaiz(t *testing.T) {
	raiz := raizPrivada(t)
	fora, _ := falso(t, filepath.Join(t.TempDir(), "estado"))
	if v := Procurar(raiz); len(v) != 0 {
		t.Fatalf("achou %+v", v)
	}
	if !vivo(fora.Process.Pid) {
		t.Fatal("o daemon de fora foi encerrado")
	}
}

// Um estado cujo nome só começa igual à raiz não está sob ela.
func TestSobNaoCasaPrefixoDeNome(t *testing.T) {
	if sob("/tmp/a", "/tmp/ab/x") || sob("/tmp/a", "/tmp/a") || !sob("/tmp/a", "/tmp/a/x") {
		t.Fatal("sob errado")
	}
}

// Qualquer processo do mesmo UID preso à raiz é achado, e o que ignora SIGTERM leva SIGKILL.
// O processo não tem filhos: o shell com `sleep` expunha, na varredura, o filho entre fork e exec.
func TestEncerraShellQueIgnoraTerm(t *testing.T) {
	raiz, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(raiz)
	cmd, done := ignoraTerm(t, filepath.Join(raiz, "TestDoShell42", "001", "estado"))

	vazados := Encerrar(raiz)
	if len(vazados) != 1 || vazados[0].PID != cmd.Process.Pid || vazados[0].Teste != "TestDoShell" {
		t.Fatalf("vazados = %+v", vazados)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("o shell sobreviveu")
	}
}

// A raiz é sempre um diretório novo desta execução, nunca o TMPDIR herdado, e Procurar recusa
// uma raiz que não seja assim.
func TestRaizEPrivadaENova(t *testing.T) {
	herdado := os.TempDir()
	base := herdado // com TMPDIR longo, a raiz vai para /tmp (o caminho do socket Unix tem limite)
	if len(herdado) > maxTmpdir {
		base = "/tmp"
	}
	a, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	b, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(a)
	defer os.RemoveAll(b)
	if a == b || a == herdado || !strings.HasPrefix(filepath.Base(a), prefixoRaiz) || !sob(base, a) {
		t.Fatalf("raízes = %q, %q (herdado %q)", a, b, herdado)
	}
	if ls, _ := os.ReadDir(a); len(ls) != 0 {
		t.Fatalf("a raiz nova não está vazia: %v", ls)
	}
	for _, ruim := range []string{herdado, "/", "/tmp"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Procurar(%q) não recusou", ruim)
				}
			}()
			Procurar(ruim)
		}()
	}
}

// O ambiente de teste não enxerga a máquina: HOME, XDG, plugin config e raízes ORQ dentro da raiz
// privada (o orq.env real fica fora do alcance) e nenhuma ORQ_*/HERDR_* herdada, como ORQ_WEB.
func TestIsolarAmbiente(t *testing.T) {
	for _, k := range []string{"HOME", "TMPDIR", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "HERDR_PLUGIN_CONFIG_DIR", "ORQ_WEB", "ORQ_TRABALHO_DIR", "ORQ_TMP_DIR", "HERDR_SOCKET_PATH", "GOCACHE", "GOPATH"} {
		t.Setenv(k, os.Getenv(k)) // o t.Setenv restaura o valor de agora no fim
	}
	t.Setenv("ORQ_WEB", "unix:/run/user/1000/orq.sock")
	t.Setenv("HERDR_SOCKET_PATH", "/real/herdr.sock")
	t.Setenv("XDG_CONFIG_HOME", "/real/config")
	t.Setenv("HERDR_PLUGIN_CONFIG_DIR", "/real/plugin")
	t.Setenv("ORQ_TRABALHO_DIR", "/real/trabalho")
	t.Setenv("ORQ_TMP_DIR", "/real/tmp")
	t.Setenv("HOME", "/home/real")
	raiz, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(raiz)
	if err := isolarAmbiente(raiz); err != nil {
		t.Fatal(err)
	}
	for k, quer := range map[string]string{
		"HOME":                    filepath.Join(raiz, "home"),
		"TMPDIR":                  raiz,
		"XDG_RUNTIME_DIR":         filepath.Join(raiz, "run"),
		"XDG_CONFIG_HOME":         filepath.Join(raiz, "config"),
		"HERDR_PLUGIN_CONFIG_DIR": filepath.Join(raiz, "config", "herdr", "plugins", "config", "orq"),
		"ORQ_TRABALHO_DIR":        filepath.Join(raiz, "trabalho"),
		"ORQ_TMP_DIR":             filepath.Join(raiz, "tmp"),
		"ORQ_WEB":                 "",
		"HERDR_SOCKET_PATH":       "",
	} {
		if got := os.Getenv(k); got != quer {
			t.Errorf("%s = %q, queria %q", k, got, quer)
		}
	}
	if escapes := ConferirIsolamento(raiz, os.Getenv); len(escapes) != 0 {
		t.Fatalf("escapes após isolarAmbiente = %+v", escapes)
	}
}

func TestAmbienteIsolado(t *testing.T) {
	t.Setenv("ORQ_WEB", "unix:/run/user/1000/orq.sock")
	t.Setenv("HERDR_SOCKET_PATH", "/real/herdr.sock")
	t.Setenv("XDG_CONFIG_HOME", "/real/config")
	raiz := raizPrivada(t)
	envList := AmbienteIsolado(raiz, map[string]string{
		"ORQ_STATE_DIR":  filepath.Join(raiz, "estado"),
		"ORQ_TEST_MARCA": "preservada",
	})
	m := map[string]string{}
	for _, kv := range envList {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	for _, proibida := range []string{"ORQ_WEB", "HERDR_SOCKET_PATH"} {
		if _, ok := m[proibida]; ok {
			t.Errorf("herdou %s=%q", proibida, m[proibida])
		}
	}
	if m["HOME"] != filepath.Join(raiz, "home") ||
		m["XDG_CONFIG_HOME"] != filepath.Join(raiz, "config") ||
		m["HERDR_PLUGIN_CONFIG_DIR"] != filepath.Join(raiz, "config", "herdr", "plugins", "config", "orq") ||
		m["XDG_RUNTIME_DIR"] != filepath.Join(raiz, "run") ||
		m["ORQ_TRABALHO_DIR"] != filepath.Join(raiz, "trabalho") ||
		m["ORQ_TMP_DIR"] != filepath.Join(raiz, "tmp") ||
		m["ORQ_STATE_DIR"] != filepath.Join(raiz, "estado") ||
		m["ORQ_TEST_MARCA"] != "preservada" {
		t.Fatalf("ambiente isolado inesperado: %+v", m)
	}
	if escapes := ConferirIsolamento(raiz, func(k string) string { return m[k] }); len(escapes) != 0 {
		t.Fatalf("escapes = %+v", escapes)
	}
}

func TestConferirIsolamento(t *testing.T) {
	raiz := raizPrivada(t)
	dentro := func(extra map[string]string) func(string) string {
		m := map[string]string{
			"HOME":                    filepath.Join(raiz, "home"),
			"XDG_CONFIG_HOME":         filepath.Join(raiz, "config"),
			"HERDR_PLUGIN_CONFIG_DIR": filepath.Join(raiz, "config", "herdr", "plugins", "config", "orq"),
			"XDG_RUNTIME_DIR":         filepath.Join(raiz, "run"),
			"ORQ_TRABALHO_DIR":        filepath.Join(raiz, "trabalho"),
			"ORQ_TMP_DIR":             filepath.Join(raiz, "tmp"),
		}
		for k, v := range extra {
			if v == "" {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		return func(k string) string { return m[k] }
	}
	if got := ConferirIsolamento(raiz, dentro(map[string]string{"ORQ_SERVIDOR_ESCUTA": "127.0.0.1:0"})); len(got) != 0 {
		t.Fatalf("controle positivo falhou: %+v", got)
	}
	casos := []struct {
		nome  string
		extra map[string]string
		tipo  string
	}{
		{"HERDR_PLUGIN_CONFIG_DIR fora", map[string]string{"HERDR_PLUGIN_CONFIG_DIR": "/tmp/fora/plugin"}, "config_plugin"},
		{"XDG_CONFIG_HOME fora", map[string]string{"HERDR_PLUGIN_CONFIG_DIR": "", "XDG_CONFIG_HOME": "/tmp/fora/xdg"}, "config_plugin"},
		{"HOME fora", map[string]string{"HERDR_PLUGIN_CONFIG_DIR": "", "XDG_CONFIG_HOME": "", "HOME": "/tmp/fora/home"}, "config_plugin"},
		{"XDG_RUNTIME_DIR fora", map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, "socket_web"},
		{"ORQ_WEB unix fora", map[string]string{"ORQ_WEB": "unix:/run/user/1000/orq.sock"}, "socket_web"},
		{"ORQ_WEB_PUBLICO unix fora", map[string]string{"ORQ_WEB_PUBLICO": "unix:/tmp/fora.sock"}, "socket_web"},
		{"ORQ_SERVIDOR_ESCUTA unix fora", map[string]string{"ORQ_SERVIDOR_ESCUTA": "unix:/tmp/fora.sock"}, "socket_web"},
		{"ORQ_TRABALHO_DIR fora", map[string]string{"ORQ_TRABALHO_DIR": "/tmp/fora/trab"}, "ambiente"},
		{"ORQ_TMP_DIR fora", map[string]string{"ORQ_TMP_DIR": "/tmp/fora/tmp"}, "ambiente"},
	}
	for _, c := range casos {
		got := ConferirIsolamento(raiz, dentro(c.extra))
		if len(got) == 0 || got[0].Tipo != c.tipo {
			t.Errorf("%s: got = %+v, queria tipo %q", c.nome, got, c.tipo)
		}
	}
}

// A guarda em tempo de execução bloqueia e registra escapes na hora de uso mesmo se o ambiente
// voltar ao normal antes do fim da suíte, inclusive quando o caminho novo passa por symlink interno.
func TestGuardaEmTempoDeExecucao(t *testing.T) {
	raiz := raizPrivada(t)
	ativarGuarda(raiz)
	defer desativarGuarda()

	// Dentro da raiz: nada registrado e sem erro.
	if err := RegistrarConfigPlugin(filepath.Join(raiz, "config", "herdr", "plugins", "config", "orq")); err != nil {
		t.Fatalf("falso positivo config dentro da raiz: %v", err)
	}
	if err := RegistrarSocketWeb(filepath.Join(raiz, "run", "orq", "web.sock")); err != nil {
		t.Fatalf("falso positivo socket dentro da raiz: %v", err)
	}
	if got := coletarEscapes(); len(got) != 0 {
		t.Fatalf("falsos positivos dentro da raiz: %+v", got)
	}

	// Fora da raiz: bloqueado (erro não nulo) e registrado imediatamente.
	externo := t.TempDir()
	cfgFora := filepath.Join(externo, "orq")
	sockFora := filepath.Join(externo, "web.sock")
	if err := RegistrarConfigPlugin(cfgFora); err == nil {
		t.Fatal("esperava bloqueio de config fora da raiz")
	}
	if err := RegistrarSocketWeb(sockFora); err == nil {
		t.Fatal("esperava bloqueio de socket fora da raiz")
	}

	// Symlink interno apontando para pasta externa com arquivo final ainda inexistente.
	atalho := filepath.Join(raiz, "atalho")
	if err := os.Symlink(externo, atalho); err != nil {
		t.Fatal(err)
	}
	sockViaLink := filepath.Join(atalho, "novo.sock")
	if err := RegistrarSocketWeb(sockViaLink); err == nil {
		t.Fatal("esperava bloqueio de socket novo sob symlink para fora da raiz")
	}

	got := coletarEscapes()
	if len(got) != 3 {
		t.Fatalf("escapes = %+v, queria 3", got)
	}
	rel := RelatorioIsolamento(got)
	for _, quer := range []string{"FAIL:", cfgFora, sockFora, sockViaLink} {
		if !strings.Contains(rel, quer) {
			t.Fatalf("relatório sem %q: %q", quer, rel)
		}
	}
}

// Um TMPDIR longo não leva a raiz nem o DirCurto para um caminho que estoura o socket Unix.
func TestRaizEDirCurtoComTmpdirLongo(t *testing.T) {
	longo := filepath.Join(t.TempDir(), strings.Repeat("x", 80))
	if err := os.MkdirAll(longo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", longo)
	raiz, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(raiz)
	if len(raiz) > maxTmpdir {
		t.Errorf("raiz longa (%d): %s", len(raiz), raiz)
	}
	dir := DirCurto(t, "orq")
	if len(filepath.Join(dir, "web.sock")) > 60 {
		t.Errorf("DirCurto longo: %s", dir)
	}
}

// Parar encerra o daemon de teste e o que mais estiver preso ao diretório, e espera sumir.
func TestPararEsperaOProcessoSumir(t *testing.T) {
	raiz, err := novaRaiz()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(raiz)
	t.Setenv("TMPDIR", raiz)
	estado := filepath.Join(raiz, "casa", "estado")
	if err := os.MkdirAll(estado, 0o755); err != nil {
		t.Fatal(err)
	}
	_, done := falso(t, estado)
	for i := 0; i < 100 && len(procurar(filepath.Join(raiz, "casa"))) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if v := Parar(filepath.Join(raiz, "casa")); len(v) != 1 {
		t.Fatalf("vazados = %+v", v)
	}
	if v := procurar(filepath.Join(raiz, "casa")); len(v) != 0 {
		t.Fatalf("ainda vivo: %+v", v)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("o daemon continuou vivo")
	}
}
