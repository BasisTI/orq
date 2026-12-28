package cli

import (
	"context"
	"encoding/json"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// herdrCentral é um herdr falso com o mínimo de estado para orq central abrir: o workspace
// passa a existir depois do create, pane list devolve panes.json, split numera os panes.
// Cada chamada vai para log, uma por linha, com os argumentos separados por |.
const herdrCentral = `#!/bin/sh
d='%DIR%'
printf '%s|' "$@" >> "$d/log"; echo >> "$d/log"
case "$1 $2" in
"workspace list")
	if [ -f "$d/criado" ]; then echo '{"result":{"workspaces":[{"workspace_id":"w1","label":"outro"},{"workspace_id":"wT","label":"Central teste"}]}}'
	else echo '{"result":{"workspaces":[{"workspace_id":"w1","label":"outro"}]}}'; fi ;;
"workspace create") touch "$d/criado"; echo '{"result":{"workspace":{"workspace_id":"wT"},"tab":{"tab_id":"wT:t1"},"root_pane":{"pane_id":"wT:p1"}}}' ;;
"pane list") cat "$d/panes.json" ;;
"pane split") n=$(cat "$d/n" 2>/dev/null || echo 1); n=$((n+1)); echo $n > "$d/n"; echo "{\"result\":{\"pane\":{\"pane_id\":\"wT:p$n\"}}}" ;;
"plugin list") cat "$d/plugins.json" 2>/dev/null || echo '{"result":{"plugins":[]}}' ;;
"config check") if grep -q REPROVAR "$HERDR_CONFIG_PATH" 2>/dev/null; then echo 'config: issues found'; echo 'unknown config key x' >&2; exit 1; fi; echo 'config: ok' ;;
"pane run") f="$d/proc-$(printf %s "$3" | tr ':' '_').json"
	if [ ! -f "$d/tui-nao-sobe" ]; then cmd=$4; eval "set -- $cmd"; a=""; for x in "$@"; do a="$a\"$x\","; done
		echo "{\"result\":{\"process_info\":{\"shell_pid\":10,\"foreground_process_group_id\":20,\"foreground_processes\":[{\"pid\":20,\"argv\":[${a%,}]}]}}}" > "$f"; fi ;;
"pane process-info") f="$d/proc-$(printf %s "$4" | tr ':' '_').json"
	if [ -f "$f" ]; then cat "$f"; else echo '{"result":{"process_info":{"shell_pid":10,"foreground_process_group_id":10,"foreground_processes":[{"pid":10,"argv":["/usr/bin/zsh"]}]}}}'; fi ;;
"agent focus") if [ "$3" = "wX:p0" ]; then echo '{"error":{"code":"agent_not_found","message":"no agent"}}'; exit 1; fi; echo '{"result":{}}' ;;
*) echo '{"result":{}}' ;;
esac
`

func novoHerdrCentral(t *testing.T) (dir string, env map[string]string) {
	t.Helper()
	dir = t.TempDir()
	bin := filepath.Join(dir, "herdr")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(herdrCentral, "%DIR%", dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	env = ambiente(t)
	env["ORQ_HERDR_BIN"] = bin
	env["HOME"] = dir
	return dir, env
}

func chamadas(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func escrever(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEhTUI(t *testing.T) {
	cases := map[string]bool{
		"/x/orq tui --coord a":      true,
		"/x/orq tui --coord=a":      true,
		"/x/orq tui --coord ab":     false,
		"/x/orq tui --todos":        false,
		"/x/orq --coord a snapshot": false,
	}
	for s, quer := range cases {
		if ehTUI(strings.Fields(s), "a") != quer {
			t.Errorf("%s", s)
		}
	}
}

func TestCentralAbrirSemOnda(t *testing.T) {
	dir, env := novoHerdrCentral(t)
	ok(t, env, "coord", "registrar", "a")
	var r ResultadoCentral
	if err := json.Unmarshal([]byte(ok(t, env, "central", "abrir", "--nome", "Central teste")), &r); err != nil {
		t.Fatal(err)
	}
	if r.WorkspaceID != nil || r.Criado || len(r.Panes) != 0 {
		t.Fatalf("r = %+v", r)
	}
	if log := strings.Join(chamadas(t, dir), "\n"); strings.Contains(log, "create") {
		t.Fatalf("criou workspace sem coordenador com onda:\n%s", log)
	}
}

func TestCentralAbrirHerdrFora(t *testing.T) {
	env := ambiente(t)
	env["ORQ_HERDR_BIN"] = "/nao/existe/herdr"
	ok(t, env, "coord", "registrar", "a")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "1", "--projeto", "orq")
	if r := rodar(t, env, "central", "abrir"); r.code != 1 || !strings.Contains(r.err, `"herdr_falhou"`) {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
}

func TestComandoShell(t *testing.T) {
	if s := comandoShell("/x y/orq", "tui", "--coord", "o'brien"); s != `'/x y/orq' 'tui' '--coord' 'o'\''brien'` {
		t.Fatal(s)
	}
}

func TestPaneDaURL(t *testing.T) {
	bons := map[string]string{
		"https://orq.local/pane/w2A:p9":       "w2A:p9",
		"https://orq.local/pane/w2A%3Ap9":     "w2A:p9",
		"https://orq.local/pane/wB:p3/":       "wB:p3",
		"https://orq.local/pane/wB:p3?x=1#ab": "wB:p3",
	}
	for u, quer := range bons {
		if p, err := PaneDaURL(u); err != nil || p != quer {
			t.Errorf("%s = %q, %v", u, p, err)
		}
	}
	for _, u := range []string{"https://orq.local/pane/", "https://orq.local/pane/-rf", "https://orq.local/pane/a%20b", "https://evil.local/pane/wB:p3", "http://orq.local/pane/wB:p3", "https://orq.local/pane/a/b"} {
		if p, err := PaneDaURL(u); err == nil {
			t.Errorf("%s aceito como %q", u, p)
		}
	}
}

// focar roteia a URL do link handler ($HERDR_PLUGIN_CLICKED_URL) para herdr agent focus.
func TestFocarPelaURLDoLink(t *testing.T) {
	dir, env := novoHerdrCentral(t)
	env["HERDR_PLUGIN_CLICKED_URL"] = "https://orq.local/pane/w2A%3Ap9"
	if out := ok(t, env, "focar"); !strings.Contains(out, `"pane": "w2A:p9"`) {
		t.Fatalf("out = %s", out)
	}
	ok(t, env, "focar", "wB:p3")
	log := chamadas(t, dir)
	if len(log) != 2 || log[0] != "agent|focus|w2A:p9|" || log[1] != "agent|focus|wB:p3|" {
		t.Fatalf("chamadas = %q", log)
	}
	if r := rodar(t, env, "focar", "wX:p0"); r.code != 1 || !strings.Contains(r.err, `"foco_falhou"`) || !strings.Contains(r.err, "agent_not_found") {
		t.Fatalf("pane sem agente: %d %s", r.code, r.err)
	}
	if r := rodar(t, env, "focar", "--", "-rf"); r.code != 2 {
		t.Fatalf("pane inválido: %d %s", r.code, r.err)
	}
	if r := rodar(t, env, "focar", "https://outro/pane/x"); r.code != 2 {
		t.Fatalf("URL alheia: %d %s", r.code, r.err)
	}
	delete(env, "HERDR_PLUGIN_CLICKED_URL")
	env["HERDR_PLUGIN_CONTEXT_JSON"] = `{"invocation_source":"link_click","clicked_url":"https://orq.local/pane/wC:p2","link_handler_id":"pane"}`
	ok(t, env, "focar")
	if log := chamadas(t, dir); log[len(log)-1] != "agent|focus|wC:p2|" {
		t.Fatalf("contexto: %q", log)
	}
	delete(env, "HERDR_PLUGIN_CONTEXT_JSON")
	if r := rodar(t, env, "focar"); r.code != 2 {
		t.Fatalf("sem alvo: %d %s", r.code, r.err)
	}
}

func TestTUIRecusaTodosComCoord(t *testing.T) {
	env := ambiente(t)
	if r := rodar(t, env, "--coord", "a", "tui", "--todos"); r.code != 2 {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
}

// O orq.env do diretório de configuração do plugin fornece ORQ_* sem passar por cima do
// ambiente do processo.
func TestAmbientePlugin(t *testing.T) {
	banco := pgteste.Novo(t)
	servidor := apiteste.Servidor(t, banco)
	cfg := t.TempDir()
	estado := t.TempDir()
	escrever(t, filepath.Join(cfg, ArquivoAmbientePlugin), "# estado de teste\nexport ORQ_STATE_DIR='"+estado+"'\nHOME=/nao\nORQ_COORD = \"x\"\nORQ_SERVIDOR_URL="+servidor+"\n")
	base := map[string]string{"HERDR_PLUGIN_CONFIG_DIR": cfg, "ORQ_COORD": "do-processo"}
	env := comAmbientePlugin(func(k string) string { return base[k] })
	if env("ORQ_STATE_DIR") != estado || env("ORQ_COORD") != "do-processo" || env("HOME") != "" {
		t.Fatalf("STATE=%q COORD=%q HOME=%q", env("ORQ_STATE_DIR"), env("ORQ_COORD"), env("HOME"))
	}
	// Pela CLI: o servidor é o da URL do arquivo.
	r := rodar(t, map[string]string{"HERDR_PLUGIN_CONFIG_DIR": cfg}, "coord", "registrar", "p", "--modelo", "gemini-4-neon-medium")
	if r.code != 0 {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if cs, err := st.ListarCoords(context.Background()); err != nil || len(cs) != 1 || cs[0].Nome != "p" {
		t.Fatalf("a escrita não foi ao servidor da URL do orq.env: %+v, %v", cs, err)
	}
}

func TestPluginConfigurarPelaCLI(t *testing.T) {
	dir, env := novoHerdrCentral(t)
	cfg := filepath.Join(dir, "config.toml")
	escrever(t, cfg, "[ui]\nsidebar_width = 44\n")
	out := ok(t, env, "plugin", "configurar", "--config", cfg)
	var r struct {
		Mudancas []string `json:"mudancas"`
		Backup   *string  `json:"backup"`
		Check    *string  `json:"check"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Mudancas) != 4 || r.Backup == nil || r.Check == nil || *r.Check != "config: ok" {
		t.Fatalf("r = %s", out)
	}
	if log := strings.Join(chamadas(t, dir), "\n"); strings.Count(log, "config|check|") != 2 {
		t.Fatalf("checks:\n%s", log)
	}
	// Idempotente.
	if out := ok(t, env, "--output", "text", "plugin", "configurar", "--config", cfg); !strings.Contains(out, "nada a mudar") {
		t.Fatalf("segunda: %s", out)
	}
	// desconfigurar volta ao original; tecla ocupada é conflito, sem escrever.
	if r := rodar(t, env, "plugin", "desconfigurar", "--config", cfg); r.code != 0 {
		t.Fatalf("desconfigurar: %d %s", r.code, r.err)
	}
	limpo, _ := os.ReadFile(cfg)
	// As tabelas que configurar criou ficam com as rows padrão do Herdr, sem os tokens.
	if !strings.HasPrefix(string(limpo), "[ui]\nsidebar_width = 44\n") || strings.Contains(string(limpo), "orq") {
		t.Fatalf("desconfigurar não voltou:\n%s", limpo)
	}
	if r := rodar(t, env, "plugin", "configurar", "--config", cfg, "--tecla", "prefix+z"); r.code != 4 || !strings.Contains(r.err, `"tecla_ocupada"`) {
		t.Fatalf("tecla ocupada: %d %s", r.code, r.err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != string(limpo) {
		t.Fatalf("tecla ocupada escreveu:\n%s", b)
	}
	// Outra tecla e sem a de abrir-central.
	out = ok(t, env, "plugin", "configurar", "--config", cfg, "--tecla", "prefix+alt+u", "--tecla-central", "")
	if !strings.Contains(out, "prefix+alt+u → orq.popup-todos") || strings.Contains(out, "abrir-central") {
		t.Fatalf("out = %s", out)
	}
}

func TestPluginConfigurarCheckReprovaRestaura(t *testing.T) {
	dir, env := novoHerdrCentral(t)
	cfg := filepath.Join(dir, "config.toml")
	original := "[ui]\nsidebar_width = 44\n"
	escrever(t, cfg, original)
	// Um herdr que aprova o arquivo atual e reprova o editado (que tem orq.popup-todos).
	bin := filepath.Join(dir, "herdr-reprova")
	escrever(t, bin, "#!/bin/sh\nif grep -q popup-todos \"$HERDR_CONFIG_PATH\"; then echo 'config: issues found'; exit 1; fi; echo 'config: ok'\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	env["ORQ_HERDR_BIN"] = bin
	r := rodar(t, env, "plugin", "configurar", "--config", cfg)
	if r.code != 4 || !strings.Contains(r.err, `"config_check_falhou"`) || !strings.Contains(r.err, "restaurado") {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != original {
		t.Fatalf("não restaurou:\n%s", b)
	}
	baks, _ := filepath.Glob(cfg + ".orq-*.bak")
	if len(baks) != 1 {
		t.Fatalf("backups = %v", baks)
	}
	// Arquivo que já reprova não é tocado.
	escrever(t, cfg, original+"# REPROVAR popup-todos\n")
	if r := rodar(t, env, "plugin", "configurar", "--config", cfg); r.code != 4 || !strings.Contains(r.err, `"config_invalida"`) {
		t.Fatalf("exit %d %s", r.code, r.err)
	}
}

func TestPluginDoctor(t *testing.T) {
	dir, env := novoHerdrCentral(t)
	cfg := filepath.Join(dir, "config.toml")
	escrever(t, filepath.Join(dir, "plugins.json"), `{"result":{"plugins":[{"plugin_id":"orq","enabled":true,"plugin_root":"/x/orq"}]}}`)
	ok(t, env, "plugin", "configurar", "--config", cfg)
	env["ORQ_DOCTOR_GITHUB_API"] = "http://127.0.0.1:1"
	var d Doctor
	res := rodar(t, env, "plugin", "doctor", "--config", cfg)
	if res.code != output.ExitConflict {
		t.Fatalf("exit %d, queria %d: %s", res.code, output.ExitConflict, res.err)
	}
	if err := json.Unmarshal([]byte(res.out), &d); err != nil {
		t.Fatal(err)
	}
	estado := map[string]string{}
	for _, it := range d.Itens {
		estado[it.Nome] = it.Estado
	}
	// Sem daemon: ok falso; o resto em dia.
	if d.OK || estado["daemon"] != "erro" || estado["plugin"] != "ok" || estado["sidebar agentes"] != "ok" || estado["sidebar espaços"] != "ok" ||
		estado["tecla popup-todos"] != "ok" || estado["tecla abrir-central"] != "ok" || estado["servidor"] != "ok" || estado["binario herdr"] != "ok" {
		t.Fatalf("doctor = %+v", d)
	}
}
