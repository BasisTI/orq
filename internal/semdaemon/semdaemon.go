// Package semdaemon é a rede de segurança dos testes que sobem um `orq daemon`, ou qualquer
// processo falso, direta ou indiretamente (upgrade, --detach, subprocesso): no fim da suíte do
// pacote, procura os processos ainda vivos presos aos temporários dele, encerra e falha a suíte
// nomeando o teste.
//
// A raiz é privada: Main cria, a cada execução, um diretório novo (os.MkdirTemp) e o põe no
// TMPDIR, nunca varre o TMPDIR herdado. Tudo o que está sob ela foi criado por esta execução,
// então qualquer processo do mesmo UID preso a ela (pela linha de comando, pelo executável ou
// pelo ORQ_STATE_DIR) é alvo legítimo, seja ou não um orq. Processo de outro UID nunca é
// sinalizado.
//
// Só os testes importam este pacote. Ele varre /proc, então só funciona em Linux; em outro
// sistema a varredura não acha nada.
package semdaemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// VarRaiz propaga a raiz privada do pacote para processos auxiliares de teste (ex.: ORQ_TEST_MAIN,
// ORQ_TEST_HELPER) para que a guarda de isolamento continue ativa também nos filhos.
const VarRaiz = "ORQ_SEMDAEMON_RAIZ"

const arquivoEscapes = ".semdaemon-escapes.log"

// Escape é uma resolução de configuração do plugin, socket web ou diretório de trabalho fora da
// raiz privada do pacote.
type Escape struct {
	Tipo    string // "config_plugin", "socket_web", "ambiente"
	Caminho string
	Origem  string
}

var (
	guardaMu  sync.Mutex
	raizAtiva string
	escapes   []Escape
)

// Vazado é um daemon que sobrou vivo debaixo da raiz de temporários do pacote.
type Vazado struct {
	PID     int
	Teste   string // primeiro componente sob a raiz, que o t.TempDir() deriva do nome do teste
	Caminho string // o executável ou o ORQ_STATE_DIR que prendeu o daemon à raiz
}

// Main roda a suíte do pacote com uma raiz de temporários própria (TMPDIR), para que a varredura
// só enxergue o que este pacote subiu e não o de outro pacote rodando em paralelo. Devolve o
// código de saída para o os.Exit do TestMain: 1 se a suíte passou mas deixou daemon vivo ou
// escapou do isolamento (configuração do plugin ou socket web fora da raiz privada).
func Main(m *testing.M) int {
	raiz, err := novaRaiz()
	if err != nil {
		fmt.Fprintln(os.Stderr, "semdaemon:", err)
		return 1
	}
	if err := isolarAmbiente(raiz); err != nil {
		fmt.Fprintln(os.Stderr, "semdaemon:", err)
		return 1
	}
	os.Setenv(VarRaiz, raiz)
	ativarGuarda(raiz)
	defer desativarGuarda()
	registrarEscapes(ConferirIsolamento(raiz, os.Getenv))

	code := m.Run()

	registrarEscapes(ConferirIsolamento(raiz, os.Getenv))
	carregarEscapesDeFilhos(raiz)
	if achados := coletarEscapes(); len(achados) > 0 {
		fmt.Fprint(os.Stderr, RelatorioIsolamento(achados))
		if code == 0 {
			code = 1
		}
	}
	vazados := Encerrar(raiz)
	if len(vazados) > 0 {
		fmt.Fprint(os.Stderr, Relatorio(vazados))
		if code == 0 {
			code = 1
		}
	}
	os.RemoveAll(raiz)
	return code
}

const prefixoRaiz = "orq-teste-"

// maxTmpdir é o maior TMPDIR herdado que ainda deixa sobrar caminho para um socket Unix (cerca
// de 100 bytes) debaixo da raiz privada, do t.TempDir() e do nome do socket.
const maxTmpdir = 30

// isolarAmbiente põe o processo de teste, e com ele todo subprocesso que herda os.Environ(), fora
// da máquina: TMPDIR na raiz privada, HOME, XDG_CONFIG_HOME, HERDR_PLUGIN_CONFIG_DIR,
// XDG_RUNTIME_DIR, ORQ_TRABALHO_DIR e ORQ_TMP_DIR dentro dela e nenhuma ORQ_*/HERDR_*/XDG_*
// herdada. Sem isso o teste lê o orq.env real (HOME/.config/herdr/plugins/config/orq) ou toca em
// diretórios/sockets reais. As caches do Go são fixadas antes de trocar o HOME, para o `go build`
// dos testes não recomeçar do zero.
func isolarAmbiente(raiz string) error {
	if os.Getenv("GOCACHE") == "" {
		if c, err := os.UserCacheDir(); err == nil {
			os.Setenv("GOCACHE", filepath.Join(c, "go-build"))
		}
	}
	if os.Getenv("GOPATH") == "" && os.Getenv("GOMODCACHE") == "" {
		if h, err := os.UserHomeDir(); err == nil {
			os.Setenv("GOPATH", filepath.Join(h, "go"))
		}
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "ORQ_") || strings.HasPrefix(k, "HERDR_") || strings.HasPrefix(k, "XDG_") {
			os.Unsetenv(k)
		}
	}
	dirs := subdirsIsolados(raiz)
	for _, d := range []string{dirs.home, dirs.config, dirs.pluginCfg, dirs.runtime, dirs.trabalho, dirs.tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	os.Setenv("TMPDIR", raiz)
	os.Setenv("HOME", dirs.home)
	os.Setenv("XDG_CONFIG_HOME", dirs.config)
	os.Setenv("HERDR_PLUGIN_CONFIG_DIR", dirs.pluginCfg)
	os.Setenv("XDG_RUNTIME_DIR", dirs.runtime)
	os.Setenv("ORQ_TRABALHO_DIR", dirs.trabalho)
	os.Setenv("ORQ_TMP_DIR", dirs.tmp)
	return nil
}

type dirsIsolados struct {
	home, config, pluginCfg, runtime, trabalho, tmp string
}

func subdirsIsolados(raiz string) dirsIsolados {
	cfg := filepath.Join(raiz, "config")
	return dirsIsolados{
		home:      filepath.Join(raiz, "home"),
		config:    cfg,
		pluginCfg: filepath.Join(cfg, "herdr", "plugins", "config", "orq"),
		runtime:   filepath.Join(raiz, "run"),
		trabalho:  filepath.Join(raiz, "trabalho"),
		tmp:       filepath.Join(raiz, "tmp"),
	}
}

// AmbienteIsolado monta um ambiente mínimo para subprocessos de teste ancorado em raiz, sem herdar
// ORQ_*, HERDR_* ou XDG_* do processo atual. Preserva apenas variáveis essenciais de sistema/build
// e fixa HOME, XDG_CONFIG_HOME, HERDR_PLUGIN_CONFIG_DIR, XDG_RUNTIME_DIR, TMPDIR, ORQ_TRABALHO_DIR
// e ORQ_TMP_DIR sob raiz antes de aplicar extra. Quando a guarda de Main está ativa, confere o
// ambiente resultante no momento da construção.
func AmbienteIsolado(raiz string, extra map[string]string) []string {
	dirs := subdirsIsolados(raiz)
	for _, d := range []string{dirs.home, dirs.config, dirs.pluginCfg, dirs.runtime, dirs.trabalho, dirs.tmp} {
		_ = os.MkdirAll(d, 0o700)
	}
	m := map[string]string{}
	for _, k := range []string{"PATH", "GOCACHE", "GOPATH", "GOMODCACHE", "LANG", "LC_ALL", "TZ", "USER", "TERM"} {
		if v := os.Getenv(k); v != "" {
			m[k] = v
		}
	}
	m["TMPDIR"] = raiz
	m["HOME"] = dirs.home
	m["XDG_CONFIG_HOME"] = dirs.config
	m["HERDR_PLUGIN_CONFIG_DIR"] = dirs.pluginCfg
	m["XDG_RUNTIME_DIR"] = dirs.runtime
	m["ORQ_TRABALHO_DIR"] = dirs.trabalho
	m["ORQ_TMP_DIR"] = dirs.tmp
	for k, v := range extra {
		if v == "" {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	guardaMu.Lock()
	ativa := raizAtiva
	guardaMu.Unlock()
	if ativa != "" {
		if _, tem := m[VarRaiz]; !tem {
			m[VarRaiz] = ativa
		}
		registrarEscapes(ConferirIsolamento(ativa, func(k string) string { return m[k] }))
	}
	chaves := make([]string, 0, len(m))
	for k := range m {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	out := make([]string, 0, len(chaves))
	for _, k := range chaves {
		out = append(out, k+"="+m[k])
	}
	return out
}

func ativarGuarda(raiz string) {
	guardaMu.Lock()
	defer guardaMu.Unlock()
	raizAtiva = raiz
	escapes = nil
}

func desativarGuarda() {
	guardaMu.Lock()
	defer guardaMu.Unlock()
	raizAtiva = ""
}

func registrarEscapes(novos []Escape) {
	if len(novos) == 0 {
		return
	}
	guardaMu.Lock()
	ativa := raizAtiva
	var adicionados []Escape
	for _, e := range novos {
		if !contemEscape(escapes, e) {
			escapes = append(escapes, e)
			adicionados = append(adicionados, e)
		}
	}
	guardaMu.Unlock()
	if ativa != "" && len(adicionados) > 0 {
		persistirEscapes(ativa, adicionados)
	}
}

func persistirEscapes(raiz string, lista []Escape) {
	f, err := os.OpenFile(filepath.Join(raiz, arquivoEscapes), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	for _, e := range lista {
		fmt.Fprintf(f, "%s\t%s\t%s\n", e.Tipo, e.Origem, e.Caminho)
	}
}

func carregarEscapesDeFilhos(raiz string) {
	b, err := os.ReadFile(filepath.Join(raiz, arquivoEscapes))
	if err != nil {
		return
	}
	var lidos []Escape
	for _, linha := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if linha == "" {
			continue
		}
		partes := strings.SplitN(linha, "\t", 3)
		if len(partes) != 3 {
			continue
		}
		lidos = append(lidos, Escape{Tipo: partes[0], Origem: partes[1], Caminho: partes[2]})
	}
	if len(lidos) == 0 {
		return
	}
	guardaMu.Lock()
	defer guardaMu.Unlock()
	for _, e := range lidos {
		if !contemEscape(escapes, e) {
			escapes = append(escapes, e)
		}
	}
}

// AtivarGuardaFilho ativa a guarda de isolamento num processo auxiliar de teste (como ORQ_TEST_MAIN
// ou ORQ_TEST_HELPER) a partir de ORQ_SEMDAEMON_RAIZ e valida o ambiente efetivo do filho antes de
// ele executar código da CLI. Se houver escape, registra-o no arquivo da raiz (para o TestMain do
// pai sempre reprovar a suíte) e devolve erro para impedir a leitura/abertura externa.
func AtivarGuardaFilho() error {
	raiz := os.Getenv(VarRaiz)
	if raiz == "" {
		return nil
	}
	ativarGuarda(raiz)
	if achados := ConferirIsolamento(raiz, os.Getenv); len(achados) > 0 {
		registrarEscapes(achados)
		return fmt.Errorf("%s", strings.TrimSpace(RelatorioIsolamento(achados)))
	}
	return nil
}

// ConferirAmbienteAtual valida o ambiente atual do processo contra a raiz ativa de semdaemon.Main.
// Útil antes de lançar binários externos compilados separadamente (como em internal/upgrade).
func ConferirAmbienteAtual() error {
	guardaMu.Lock()
	ativa := raizAtiva
	guardaMu.Unlock()
	if ativa == "" {
		return nil
	}
	if achados := ConferirIsolamento(ativa, os.Getenv); len(achados) > 0 {
		registrarEscapes(achados)
		return fmt.Errorf("%s", strings.TrimSpace(RelatorioIsolamento(achados)))
	}
	return nil
}

func coletarEscapes() []Escape {
	guardaMu.Lock()
	defer guardaMu.Unlock()
	out := make([]Escape, len(escapes))
	copy(out, escapes)
	return out
}

func contemEscape(lista []Escape, alvo Escape) bool {
	for _, e := range lista {
		if e == alvo {
			return true
		}
	}
	return false
}

// RegistrarConfigPlugin confere, na hora da leitura do orq.env, se dir está sob a raiz privada do
// pacote. Quando fora da raiz, registra o escape e devolve erro para bloquear a leitura.
// Quando chamado fora de semdaemon.Main/AtivarGuardaFilho, não faz nada.
func RegistrarConfigPlugin(dir string) error {
	if dir == "" {
		return nil
	}
	guardaMu.Lock()
	ativa := raizAtiva
	guardaMu.Unlock()
	if ativa == "" {
		return nil
	}
	if !sobOuIgual(ativa, dir) {
		e := Escape{Tipo: "config_plugin", Caminho: dir, Origem: "leitura de orq.env"}
		registrarEscapes([]Escape{e})
		return fmt.Errorf("semdaemon: leitura de orq.env bloqueada fora da raiz privada: %s", dir)
	}
	return nil
}

// RegistrarSocketWeb confere, na hora da abertura de um socket Unix da web, se caminho está sob a
// raiz privada do pacote. Quando fora da raiz, registra o escape e devolve erro para bloquear a
// criação ou conexão ao socket. Quando chamado fora de semdaemon.Main/AtivarGuardaFilho, não faz nada.
func RegistrarSocketWeb(caminho string) error {
	if caminho == "" {
		return nil
	}
	guardaMu.Lock()
	ativa := raizAtiva
	guardaMu.Unlock()
	if ativa == "" {
		return nil
	}
	if !sobOuIgual(ativa, caminho) {
		e := Escape{Tipo: "socket_web", Caminho: caminho, Origem: "abertura de socket unix"}
		registrarEscapes([]Escape{e})
		return fmt.Errorf("semdaemon: abertura de socket unix bloqueada fora da raiz privada: %s", caminho)
	}
	return nil
}

// ConferirIsolamento verifica se o diretório de configuração do plugin, o socket web padrão,
// qualquer socket Unix explícito (ORQ_WEB, ORQ_WEB_PUBLICO, ORQ_SERVIDOR_ESCUTA) e as raízes
// ORQ_TRABALHO_DIR/ORQ_TMP_DIR resolvem dentro de raiz.
func ConferirIsolamento(raiz string, env func(string) string) []Escape {
	var out []Escape
	if dir, origem := resolverConfigPlugin(env); dir != "" && !sobOuIgual(raiz, dir) {
		out = append(out, Escape{Tipo: "config_plugin", Caminho: dir, Origem: origem})
	}
	if xdg := env("XDG_RUNTIME_DIR"); xdg != "" && filepath.IsAbs(xdg) {
		sock := filepath.Join(xdg, "orq", "web.sock")
		if !sobOuIgual(raiz, sock) {
			out = append(out, Escape{Tipo: "socket_web", Caminho: sock, Origem: "XDG_RUNTIME_DIR"})
		}
	}
	for _, k := range []string{"ORQ_WEB", "ORQ_WEB_PUBLICO", "ORQ_SERVIDOR_ESCUTA"} {
		v := env(k)
		if c, ok := strings.CutPrefix(v, "unix:"); ok && c != "" && !sobOuIgual(raiz, c) {
			out = append(out, Escape{Tipo: "socket_web", Caminho: c, Origem: k})
		}
	}
	for _, k := range []string{"ORQ_TRABALHO_DIR", "ORQ_TMP_DIR"} {
		if v := env(k); v != "" && !sobOuIgual(raiz, v) {
			out = append(out, Escape{Tipo: "ambiente", Caminho: v, Origem: k})
		}
	}
	return out
}

func resolverConfigPlugin(env func(string) string) (dir, origem string) {
	if d := env("HERDR_PLUGIN_CONFIG_DIR"); d != "" {
		return d, "HERDR_PLUGIN_CONFIG_DIR"
	}
	if x := env("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "herdr", "plugins", "config", "orq"), "XDG_CONFIG_HOME"
	}
	if h := env("HOME"); h != "" {
		return filepath.Join(h, ".config", "herdr", "plugins", "config", "orq"), "HOME"
	}
	return "", ""
}

// RelatorioIsolamento descreve escapes de isolamento detectados pela rede de segurança.
func RelatorioIsolamento(achados []Escape) string {
	var b strings.Builder
	b.WriteString("FAIL: teste resolveu configuração ou socket fora dos temporários do pacote:\n")
	for _, e := range achados {
		fmt.Fprintf(&b, "  %s (%s): %s\n", e.Tipo, e.Origem, e.Caminho)
	}
	return b.String()
}

func sobOuIgual(raiz, caminho string) bool {
	if !filepath.IsAbs(caminho) {
		return false
	}
	r := resolverAncestral(raiz)
	c := resolverAncestral(caminho)
	return c == r || sob(r, c)
}

// resolverAncestral resolve symlinks no maior prefixo existente de caminho e anexa os componentes
// ainda inexistentes, impedindo que um caminho novo sob um symlink interno escape da raiz.
func resolverAncestral(caminho string) string {
	cur := filepath.Clean(caminho)
	var resto []string
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(resto) - 1; i >= 0; i-- {
				real = filepath.Join(real, resto[i])
			}
			return real
		}
		pai := filepath.Dir(cur)
		if pai == cur {
			return filepath.Clean(caminho)
		}
		resto = append(resto, filepath.Base(cur))
		cur = pai
	}
}

// novaRaiz cria o diretório privado desta execução, sempre novo, com o caminho real (sem links).
func novaRaiz() (string, error) {
	// TMPDIR longo estoura o limite do caminho do socket Unix (bind: invalid argument): a raiz
	// vai para um diretório curto, que continua sendo só desta execução.
	base := ""
	if len(os.TempDir()) > maxTmpdir {
		base = "/tmp"
	}
	raiz, err := os.MkdirTemp(base, prefixoRaiz)
	if err != nil && base != "" {
		raiz, err = os.MkdirTemp("", prefixoRaiz)
	}
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(raiz)
}

// Relatorio descreve os daemons vazados, um por linha, com o teste que os deixou.
func Relatorio(vazados []Vazado) string {
	var b strings.Builder
	b.WriteString("FAIL: daemon do orq deixado vivo pelos testes (encerrado pela suíte):\n")
	for _, v := range vazados {
		fmt.Fprintf(&b, "  pid %d, teste %q, preso a %s\n", v.PID, v.Teste, v.Caminho)
	}
	return b.String()
}

// Procurar acha os processos do mesmo UID vivos cuja linha de comando, executável ou
// ORQ_STATE_DIR estão sob raiz. Recusa (panic) uma raiz que não seja a privada de novaRaiz,
// para que um TMPDIR herdado nunca vire alvo.
func Procurar(raiz string) []Vazado {
	if !strings.HasPrefix(filepath.Base(raiz), prefixoRaiz) {
		panic("semdaemon: a raiz não é privada: " + raiz)
	}
	return procurar(raiz)
}

func procurar(raiz string) []Vazado {
	entradas, _ := os.ReadDir("/proc")
	var out []Vazado
	for _, e := range entradas {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		if caminho, ok := daemonSob(pid, raiz); ok {
			out = append(out, Vazado{PID: pid, Teste: testeDe(raiz, caminho), Caminho: caminho})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// Encerrar procura, manda SIGTERM aos daemons achados (o daemon limpa o que publicou ao sair),
// espera um pouco, usa SIGKILL nos que ficaram e devolve o que achou.
func Encerrar(raiz string) []Vazado {
	vazados := Procurar(raiz)
	for _, v := range vazados {
		_ = syscall.Kill(v.PID, syscall.SIGTERM)
	}
	limite := time.Now().Add(3 * time.Second)
	for time.Now().Before(limite) && len(Procurar(raiz)) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	for _, v := range Procurar(raiz) {
		_ = syscall.Kill(v.PID, syscall.SIGKILL)
	}
	return vazados
}

// DirCurto cria um diretório temporário de caminho curto, apagado no fim do teste, para o
// socket Unix que o teste vai abrir: o sun_path tem ~108 bytes, e um TMPDIR longo (o de um worker
// do orq, por exemplo) com o nome do teste estoura o bind ("invalid argument"). Vai para /tmp
// quando o TMPDIR é longo.
func DirCurto(t testing.TB, prefixo string) string {
	t.Helper()
	base := ""
	if len(os.TempDir()) > maxTmpdir {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, prefixo)
	if err != nil && base != "" {
		dir, err = os.MkdirTemp("", prefixo)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// Parar encerra, e espera sumir, todo processo do mesmo UID preso a dir, que tem de estar sob a
// raiz privada desta execução (o TMPDIR que Main pôs). Serve ao Cleanup de um teste que subiu
// daemon: SIGTERM, até 10 s de espera e SIGKILL no que sobrar, inclusive os filhos do daemon
// (um herdr falso ainda no meio de uma consulta), que a trava do daemon não enxerga. Devolve
// o que ainda estava vivo ao ser chamada.
func Parar(dir string) []Vazado {
	raiz := os.Getenv("TMPDIR")
	if !strings.HasPrefix(filepath.Base(raiz), prefixoRaiz) || !sob(raiz, dir) {
		panic("semdaemon: " + dir + " não está sob a raiz privada " + raiz)
	}
	vazados := procurar(dir)
	for _, v := range vazados {
		_ = syscall.Kill(v.PID, syscall.SIGTERM)
	}
	limite := time.Now().Add(10 * time.Second)
	for time.Now().Before(limite) && len(procurar(dir)) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	for _, v := range procurar(dir) {
		_ = syscall.Kill(v.PID, syscall.SIGKILL)
	}
	limite = time.Now().Add(3 * time.Second)
	for time.Now().Before(limite) && len(procurar(dir)) > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	return vazados
}

// daemonSob diz se o pid é um processo do mesmo UID preso a raiz, e por qual caminho.
func daemonSob(pid int, raiz string) (string, bool) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	st, err := os.Stat(dir)
	if err != nil {
		return "", false
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != os.Getuid() {
		return "", false
	}
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil && sob(raiz, strings.TrimSuffix(exe, " (deleted)")) {
		return strings.TrimSuffix(exe, " (deleted)"), true
	}
	if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		// Casa o caminho dentro de qualquer argumento, inclusive o texto de um `sh -c`.
		if cmd := strings.ReplaceAll(strings.TrimRight(string(b), "\x00"), "\x00", " "); strings.Contains(cmd, raiz+string(filepath.Separator)) {
			return emTorno(cmd, raiz), true
		}
	}
	if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
		for _, kv := range strings.Split(string(env), "\x00") {
			if v, ok := strings.CutPrefix(kv, "ORQ_STATE_DIR="); ok && (v == raiz || sob(raiz, v)) {
				return v, true
			}
		}
	}
	return "", false
}

// emTorno devolve do texto o caminho que começa na raiz, até o próximo espaço ou aspa.
func emTorno(texto, raiz string) string {
	i := strings.Index(texto, raiz)
	fim := strings.IndexAny(texto[i:], " '\"")
	if fim < 0 {
		return texto[i:]
	}
	return texto[i : i+fim]
}

func sob(raiz, caminho string) bool {
	rel, err := filepath.Rel(raiz, filepath.Clean(caminho))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// testeDe tira do caminho o primeiro componente sob a raiz: o t.TempDir() cria
// <raiz>/<NomeDoTeste><número>/001, então o componente carrega o nome do teste.
func testeDe(raiz, caminho string) string {
	rel, err := filepath.Rel(raiz, filepath.Clean(caminho))
	if err != nil {
		return "?"
	}
	nome, _, _ := strings.Cut(rel, string(filepath.Separator))
	return strings.TrimRight(nome, "0123456789")
}
