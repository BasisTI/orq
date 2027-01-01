package acompanhamento_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// envIsoladoMinimo constrói um ambiente mínimo explícito sem herdar nenhuma variável ORQ_*,
// HERDR_SOCKET_PATH ou HOME real do processo (B8).
func envIsoladoMinimo(baseURL, token, stateDir, trabDir, tmpDir, homeDir string) []string {
	return []string{
		"PATH=/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin",
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		"ORQ_SERVIDOR_URL=" + baseURL,
		"ORQ_TOKEN_MAQUINA=" + token,
		"ORQ_STATE_DIR=" + stateDir,
		"ORQ_TRABALHO_DIR=" + trabDir,
		"ORQ_TMP_DIR=" + tmpDir,
		"ORQ_LIMPEZA_AUTOMATICA=0",
		"HERDR_SOCKET_PATH=" + filepath.Join(stateDir, "sem.sock"),
		"ORQ_HERDR_BIN=/nao/existe",
		"ORQ_GH_BIN=/nao/existe",
		"ORQ_GLAB_BIN=/nao/existe",
		"ORQ_GIT_BIN=/nao/existe",
		"ORQ_TAIGA_BIN=/nao/existe",
		"ORQ_DOCKER_BIN=/nao/existe",
	}
}

// envServidorIsolado constrói o ambiente mínimo explícito para um `orq servidor` descartável (B8).
func envServidorIsolado(bancoURL, emissor, clientID, segredo, urlPublica, homeDir, tmpDir string) []string {
	return []string{
		"PATH=/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin",
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		central.VarBanco + "=" + bancoURL,
		"ORQ_OIDC_EMISSOR=" + emissor,
		"ORQ_OIDC_CLIENT_ID=" + clientID,
		"ORQ_OIDC_CLIENT_SEGREDO=" + segredo,
		"ORQ_URL_PUBLICA=" + urlPublica,
	}
}

func comEnv(env []string, chave, valor string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, chave+"=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, chave+"="+valor)
}

// executorCLIReal executa comandos reais gravando timestamps, exit code e a saída efetivamente
// retornada (stdout+stderr) no transcript canônico usado pelo extrator de consumo.
type executorCLIReal struct {
	bin      string
	env      []string
	sessaoID string
	buf      bytes.Buffer
	seq      int
}

func (e *executorCLIReal) registrarChamada(fase, us, comando string, ini, fim time.Time, exitCode int, saidaTotal string) {
	e.seq++
	callID := fmt.Sprintf("cli-%d", e.seq)
	chars := utf8.RuneCountInString(saidaTotal)
	evCall := map[string]any{
		"evento":     "tool_call",
		"sessao_id":  e.sessaoID,
		"call_id":    callID,
		"inicio_em":  ini.Format(time.RFC3339Nano),
		"ferramenta": "shell",
		"comando":    comando,
		"fase":       fase,
		"papel":      "coordenador",
		"modelo":     "gemini-4-neon-medium",
		"esforco":    "medium",
		"ciclo":      1,
	}
	evRes := map[string]any{
		"evento":      "tool_result",
		"sessao_id":   e.sessaoID,
		"call_id":     callID,
		"fim_em":      fim.Format(time.RFC3339Nano),
		"exit_code":   exitCode,
		"is_error":    exitCode != 0,
		"saida":       saidaTotal,
		"chars_saida": chars,
		"fase":        fase,
		"papel":       "coordenador",
		"ciclo":       1,
	}
	if strings.TrimSpace(us) != "" {
		evCall["us"] = us
		evRes["us"] = us
	}
	for _, ev := range []map[string]any{evCall, evRes} {
		ln, _ := json.Marshal(ev)
		e.buf.Write(ln)
		e.buf.WriteByte('\n')
	}
}

func (e *executorCLIReal) rodarComEnv(t *testing.T, fase, us string, env []string, comando string, bin string, args ...string) ([]byte, []byte, int) {
	t.Helper()
	ini := time.Now().UTC()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	fim := time.Now().UTC()
	exitCode := 0
	if err != nil {
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		} else {
			exitCode = 1
		}
	}
	saidaTotal := stdout.String()
	if stderr.Len() > 0 {
		if saidaTotal != "" && !strings.HasSuffix(saidaTotal, "\n") {
			saidaTotal += "\n"
		}
		saidaTotal += stderr.String()
	}
	e.registrarChamada(fase, us, comando, ini, fim, exitCode, saidaTotal)
	return stdout.Bytes(), stderr.Bytes(), exitCode
}

func (e *executorCLIReal) rodar(t *testing.T, fase, us string, args ...string) ([]byte, []byte, int) {
	t.Helper()
	return e.rodarComEnv(t, fase, us, e.env, "orq "+strings.Join(args, " "), e.bin, args...)
}

func (e *executorCLIReal) rodarOK(t *testing.T, fase, us string, args ...string) []byte {
	t.Helper()
	out, errOut, rc := e.rodar(t, fase, us, args...)
	if rc != 0 {
		t.Fatalf("%s %v rc=%d stdout=%s stderr=%s", e.bin, args, rc, trechoLog(out), trechoLog(errOut))
	}
	return out
}

func (e *executorCLIReal) rodarExternoOK(t *testing.T, fase, us string, env []string, nome, bin string, args ...string) []byte {
	t.Helper()
	out, errOut, rc := e.rodarComEnv(t, fase, us, env, nome+" "+strings.Join(args, " "), bin, args...)
	if rc != 0 {
		t.Fatalf("%s %v rc=%d stdout=%s stderr=%s", nome, args, rc, trechoLog(out), trechoLog(errOut))
	}
	return out
}

func trechoLog(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 800 {
		return s[:800] + "…"
	}
	return s
}

func montarAmbienteCLI(t *testing.T, bin string) (srvURL string, st *central.Store, env []string, coord central.Coordenador, onda central.Onda, uss []refs.US) {
	t.Helper()
	ctx := context.Background()
	banco := pgteste.Novo(t)
	var err error
	st, err = central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ = apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario: %v", err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	tok, err := st.GerarTokenMaquina(ctxAna, ana.ID, "tok-t14")
	if err != nil {
		t.Fatalf("GerarTokenMaquina: %v", err)
	}

	env = envIsoladoMinimo(srvURL, tok.Token, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())

	coord, err = st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-t14", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 201}
	u2 := refs.US{Projeto: "orq", Ref: 202}
	u3 := refs.US{Projeto: "orq", Ref: 203}
	uss = []refs.US{u1, u2, u3}
	onda, err = st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Nome:   "t14onda",
		Titulo: "Cenário Controlado 3 US",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     uss,
		Deps:   [][2]refs.US{{u3, u1}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	_ = st.GravarCache(ctxAna, central.FonteHerdr, "", map[string]any{"panes": map[string]any{"w1:p1": map[string]any{"status": "idle"}}}, nil)
	for i, u := range uss {
		mrURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 201+i)
		if _, _, err := st.AdicionarMR(ctxAna, &coord, u, mrURL); err != nil {
			t.Fatalf("AdicionarMR %s: %v", u.Chave(), err)
		}
		if err := st.GravarMR(ctxAna, mrURL, central.ValorMR{Estado: "aberta", SHA: sha40A, Pipeline: "sucesso", Aprovacao: "pendente"}, nil); err != nil {
			t.Fatalf("GravarMR %s: %v", u.Chave(), err)
		}
		if _, err := st.AbrirPendencia(ctxAna, &coord, u, "duvida", "Pendência operacional "+u.Chave(), "w1:p2"); err != nil {
			t.Fatalf("AbrirPendencia %s: %v", u.Chave(), err)
		}
	}
	return srvURL, st, env, coord, onda, uss
}

func esperarSaudeHTTP(t *testing.T, url string, prazo time.Duration) {
	t.Helper()
	fim := time.Now().Add(prazo)
	for time.Now().Before(fim) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("servidor não respondeu 200 em %s dentro de %s", url, prazo)
}

// ============================================================================
// Ferramentas simuladas executáveis com diário externo independente
// ============================================================================

type ferramentasT14 struct {
	dir          string
	diarioPath   string
	herdrState   string
	herdrBin     string
	ghBin        string
	gitBin       string
	seletorBin   string
	validador    string
	workers      string
	homeDir      string
	tmpDir       string
	repoDir      string
	trabalhoDir  string
	estadoTmpDir string
}

const scriptHerdrT14 = `#!/usr/bin/env python3
import fcntl, json, os, sys
state_path = os.environ.get("T14_HERDR_STATE", "")
diario = os.environ.get("T14_DIARIO", "")
args = sys.argv[1:]
rc = 0

def carregar():
    try:
        with open(state_path, "r", encoding="utf-8") as f:
            e = json.load(f)
    except Exception:
        e = {}
    e.setdefault("prox", 10)
    e.setdefault("tabs", {})
    e.setdefault("panes", {})
    e.setdefault("agents", {})
    return e

def salvar(e):
    tmp = state_path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(e, f)
    os.replace(tmp, state_path)

def responder(v, code=0):
    print(json.dumps({"result": v}))
    return code

def erro(code, msg, stderr=False):
    b = json.dumps({"error": {"code": code, "message": msg}})
    print(b, file=sys.stderr if stderr else sys.stdout)
    return 1

def opcao(nome, default=""):
    if nome in args:
        i = args.index(nome)
        if i + 1 < len(args):
            return args[i+1]
    return default

def posicionais(inicio):
    out = []
    skip = False
    for a in args[inicio:]:
        if skip:
            skip = False
            continue
        if a.startswith("--"):
            if a in ("--wait", "--no-focus"):
                continue
            skip = True
            continue
        out.append(a)
    return out

try:
    if os.environ.get("T14_FALHAR") == "herdr":
        rc = 7
        print(json.dumps({"error": {"code": "falha_injetada", "message": "herdr falhou"}}), file=sys.stderr)
    elif len(args) >= 2 and args[0] == "agent" and args[1] == "prompt" and "--help" in args:
        print("Usage: herdr agent prompt <agente> <texto> [--wait] [--timeout ms] [--session-id id]")
        rc = 0
    elif args[:2] == ["api", "snapshot"]:
        e = carregar()
        panes, agentes = [], []
        for pid, p in e["panes"].items():
            panes.append({"pane_id": pid, "workspace_id": "ws-t14", "tab_id": p.get("tab_id", ""), "label": p.get("label", ""), "cwd": p.get("cwd", "")})
        for nome, a in e["agents"].items():
            agentes.append({"name": nome, "pane_id": a.get("pane_id", ""), "workspace_id": "ws-t14", "agent": a.get("agent", ""), "agent_status": a.get("agent_status", ""), "session_id": a.get("session_id", "")})
        tabs = [{"tab_id": tid, "workspace_id": "ws-t14", "label": t.get("label", "")} for tid, t in e["tabs"].items()]
        rc = responder({"snapshot": {"workspaces": [{"workspace_id": "ws-t14", "label": "t14"}], "tabs": tabs, "panes": panes, "agents": agentes}})
    elif args[:2] == ["tab", "create"]:
        e = carregar()
        e["prox"] += 1
        n = e["prox"]
        tid = "ws-t14:t%d" % n
        pid = "ws-t14:p%d" % n
        e["tabs"][tid] = {"label": opcao("--label"), "cwd": opcao("--cwd")}
        e["panes"][pid] = {"tab_id": tid, "label": "", "cwd": opcao("--cwd")}
        salvar(e)
        rc = responder({"tab_id": tid, "pane_id": pid, "tab": {"tab_id": tid}, "pane": {"pane_id": pid}})
    elif args[:2] == ["pane", "split"]:
        e = carregar()
        alvo = opcao("--pane", args[2] if len(args) > 2 else "")
        base = e["panes"].get(alvo)
        if not base:
            rc = erro("pane_not_found", alvo)
        else:
            e["prox"] += 1
            pid = "ws-t14:p%d" % e["prox"]
            e["panes"][pid] = {"tab_id": base.get("tab_id", ""), "label": "", "cwd": opcao("--cwd")}
            salvar(e)
            rc = responder({"pane_id": pid, "pane": {"pane_id": pid}})
    elif args[:2] == ["pane", "rename"]:
        pos = posicionais(2)
        e = carregar()
        if len(pos) >= 2 and pos[0] in e["panes"]:
            e["panes"][pos[0]]["label"] = pos[1]
            salvar(e)
        rc = responder({})
    elif args[:2] == ["agent", "start"]:
        pos = posicionais(2)
        if not pos:
            rc = erro("uso", "agent start sem nome")
        else:
            nome = pos[0]
            pane = opcao("--pane")
            kind = opcao("--kind", "codex")
            e = carregar()
            if pane not in e["panes"]:
                e["tabs"].setdefault("ws-t14:t-manual", {"label": "manual"})
                e["panes"][pane] = {"tab_id": "ws-t14:t-manual", "label": "", "cwd": ""}
            sess = "sess-" + nome.replace("_", "-")
            e["agents"][nome] = {"pane_id": pane, "agent": kind, "agent_status": "idle", "session_id": sess}
            salvar(e)
            rc = responder({"agente": nome, "pane": pane})
    elif args[:2] == ["agent", "get"]:
        pos = posicionais(2)
        e = carregar()
        alvo = pos[0] if pos else ""
        a = e["agents"].get(alvo)
        if not a:
            # aceitar alvo por pane também
            for nome, x in e["agents"].items():
                if x.get("pane_id") == alvo:
                    alvo, a = nome, x
                    break
        if not a:
            rc = erro("agent_not_found", "agent target " + alvo + " not found", True)
        else:
            rc = responder({"type": "agent_info", "agent": {"pane_id": a["pane_id"], "name": alvo, "agent_status": a["agent_status"], "session_id": a["session_id"], "agent_session": {"value": a["session_id"]}}})
    elif args[:2] == ["pane", "process-info"]:
        pane = opcao("--pane")
        e = carregar()
        if pane and pane not in e["panes"]:
            rc = erro("pane_not_found", pane)
        else:
            rc = responder({"process_info": {"foreground_processes": [{"pid": 100, "argv": ["agy"]}]}})
    elif args[:2] == ["agent", "read"]:
        pos = posicionais(2)
        nome = pos[0] if pos else ""
        modelo = "gpt-6.3-astra" if nome.endswith("_revisor") else "gemini-4-neon-medium"
        print("worker ativo\nmodelo ativo: %s medium" % modelo)
        rc = 0
    elif args[:2] == ["agent", "prompt"]:
        pos = posicionais(2)
        e = carregar()
        nome = pos[0] if pos else ""
        a = e["agents"].get(nome)
        if not a:
            rc = erro("agent_not_found", "agent target " + nome + " not found", True)
        else:
            sess = opcao("--session-id")
            if sess and sess != a.get("session_id"):
                rc = erro("session_mismatch", "session mismatch", True)
            else:
                a["agent_status"] = "working"
                salvar(e)
                rc = responder({})
    else:
        rc = responder({})
except Exception as ex:
    print(json.dumps({"error": {"code": "erro_fake", "message": str(ex)}}), file=sys.stderr)
    rc = 1

try:
    if diario:
        with open(diario, "a", encoding="utf-8") as f:
            f.write(json.dumps({"servico": "herdr", "cmd": " ".join(args), "exit": rc}) + "\n")
except Exception:
    pass
sys.exit(rc)
`

const scriptWorkersT14 = `#!/usr/bin/env python3
import json, subprocess, sys
args = sys.argv[1:]

def herdr(hargs):
    p = subprocess.run(["herdr"] + hargs, capture_output=True, text=True)
    return p.returncode, p.stdout.strip(), p.stderr.strip()

def emitir(v, code=0):
    print(json.dumps(v))
    return code

if not args:
    sys.exit(emitir({"sinal": "uso", "resumo": "subcomando ausente"}, 2))
sub = args[0]
rest = args[1:]
if sub == "suporta-sessao":
    sys.exit(emitir({"sinal": "suportado", "resumo": "suporta --session-id", "suporta_sessao": True}, 0))
if sub == "start":
    kind, timeout, pares = "", "30000", []
    i = 0
    while i < len(rest):
        a = rest[i]
        if a == "--kind":
            kind = rest[i+1]; i += 2
        elif a == "--timeout":
            timeout = rest[i+1]; i += 2
        elif a == "--":
            break
        elif a.startswith("-"):
            i += 2
        else:
            pares.append(a); i += 1
    resultados, falhas = [], 0
    for par in pares:
        nome, _, pane = par.partition("=")
        rc, out, erro = herdr(["agent", "start", nome, "--kind", kind, "--pane", pane, "--timeout", timeout])
        ok = rc == 0
        if not ok:
            falhas += 1
        resultados.append({"nome": nome, "pane": pane, "ok": ok, "codigo": "" if ok else "falha", "mensagem": "" if ok else erro})
    sinal = "iniciado" if falhas == 0 else "falhou"
    sys.exit(emitir({"sinal": sinal, "resumo": "%d par(es)" % len(pares), "resultados": resultados}, 0 if falhas == 0 else 1))
if sub == "estado":
    agente = rest[0]
    rc, out, erro = herdr(["agent", "get", agente])
    if rc != 0:
        if "agent_not_found" in (erro + out):
            sys.exit(emitir({"sinal": "sumiu", "estado": "sumiu", "agente": agente}, 13))
        sys.exit(emitir({"sinal": "erro", "estado": "erro", "agente": agente}, 1))
    try:
        ag = json.loads(out)["result"]["agent"]
    except Exception:
        sys.exit(emitir({"sinal": "erro", "estado": "erro", "agente": agente}, 1))
    st = ag.get("agent_status", "") or "desconhecido"
    ses = ag.get("session_id", "") or (ag.get("agent_session") or {}).get("value", "")
    sys.exit(emitir({"sinal": st, "estado": st, "agente": agente, "pane": ag.get("pane_id", ""), "sessao": ses}, 0))
if sub == "filhos":
    agente = rest[0]
    rc, out, erro = herdr(["agent", "get", agente])
    if rc != 0:
        sys.exit(emitir({"sinal": "sumiu", "agente": agente}, 13))
    try:
        ag = json.loads(out)["result"]["agent"]
    except Exception:
        sys.exit(emitir({"sinal": "erro", "agente": agente}, 1))
    pane = ag.get("pane_id", "")
    herdr(["pane", "process-info", "--pane", pane])
    sys.exit(emitir({"sinal": "sem_filhos", "agente": agente, "pane": pane}, 0))
if sub == "prompt":
    agente, texto, timeout, sessao = "", "", "60000", ""
    pos = []
    i = 0
    while i < len(rest):
        a = rest[i]
        if a == "--timeout":
            timeout = rest[i+1]; i += 2
        elif a == "--sessao":
            sessao = rest[i+1]; i += 2
        else:
            pos.append(a); i += 1
    agente = pos[0] if pos else ""
    texto = pos[1] if len(pos) > 1 else ""
    hargs = ["agent", "prompt", agente, texto, "--wait", "--timeout", timeout]
    if sessao:
        hargs += ["--session-id", sessao]
    rc, out, erro = herdr(hargs)
    if rc != 0:
        sys.exit(emitir({"sinal": "erro", "resumo": "prompt falhou", "agente": agente}, 1))
    _, gout, _ = herdr(["agent", "get", agente])
    try:
        ag = json.loads(gout)["result"]["agent"]
        estado = ag.get("agent_status", "")
    except Exception:
        estado = ""
    sys.exit(emitir({"sinal": "entregue", "resumo": "prompt entregue", "agente": agente, "estado": estado}, 0))
sys.exit(emitir({"sinal": "uso", "resumo": "subcomando desconhecido"}, 2))
`

const scriptGitT14 = `#!/usr/bin/env python3
import json, os, re, sys
args = sys.argv[1:]
diario = os.environ.get("T14_DIARIO", "")
SHA = "` + sha40A + `"
rc = 0
def logar():
    if diario:
        with open(diario, "a", encoding="utf-8") as f:
            f.write(json.dumps({"servico": "git", "cmd": " ".join(args), "exit": rc}) + "\n")
try:
    if os.environ.get("T14_FALHAR") == "git":
        rc = 7
        print("git falhou (injetado)", file=sys.stderr)
    else:
        dirq = ""
        if "-C" in args:
            i = args.index("-C")
            if i + 1 < len(args):
                dirq = args[i+1]
        if "rev-parse" in args and "HEAD" in args:
            print(SHA)
        elif "symbolic-ref" in args:
            m = re.search(r"wt-(\d+)", dirq)
            print("TG-" + m.group(1) if m else "main")
        elif "worktree" in args and "add" in args:
            wt = ""
            for a in args:
                if "wt-" in a or a.endswith("/worktree"):
                    wt = a
            if wt:
                os.makedirs(wt, exist_ok=True)
                with open(os.path.join(wt, ".branch"), "w", encoding="utf-8") as f:
                    m = re.search(r"wt-(\d+)", wt)
                    f.write("TG-" + m.group(1) if m else "main")
            print("Preparing worktree ...")
            print("HEAD is now at " + SHA[:7])
        elif "config" in args:
            rc = 0
        else:
            rc = 0
except Exception as ex:
    print(str(ex), file=sys.stderr)
    rc = 1
logar()
sys.exit(rc)
`

const scriptGhT14 = `#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
diario = os.environ.get("T14_DIARIO", "")
SHA = "` + sha40A + `"
rc = 0
try:
    if os.environ.get("T14_FALHAR") == "forja":
        rc = 7
        print("gh falhou (injetado)", file=sys.stderr)
    elif len(args) >= 2 and args[0] == "pr" and args[1] == "view":
        print(json.dumps({
            "headRefOid": SHA, "baseRefName": "main", "isDraft": True, "state": "OPEN",
            "statusCheckRollup": [{"__typename": "CheckRun", "status": "COMPLETED", "conclusion": "SUCCESS", "state": "SUCCESS"}],
        }))
    elif len(args) >= 2 and args[0] == "pr" and args[1] == "ready":
        print("")
    else:
        print("{}")
except Exception as ex:
    print(str(ex), file=sys.stderr)
    rc = 1
if diario:
    with open(diario, "a", encoding="utf-8") as f:
        f.write(json.dumps({"servico": "forja", "cmd": " ".join(args), "exit": rc}) + "\n")
sys.exit(rc)
`

const scriptSeletorT14 = `#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
diario = os.environ.get("T14_DIARIO", "")
SHA = "` + sha40A + `"
def arg(nome, default=""):
    if nome in args:
        i = args.index(nome)
        if i + 1 < len(args):
            return args[i+1]
    return default
rc = 0
try:
    if os.environ.get("T14_FALHAR") == "seletor":
        rc = 7
        raise RuntimeError("seletor falhou (injetado)")
    papel = arg("--papel", "implementacao") or "implementacao"
    us = arg("--us", "orq/201") or "orq/201"
    projeto = arg("--projeto", "orq") or "orq"
    if "/" in us:
        projeto = us.split("/", 1)[0]
    rodada = int(arg("--rodada", "1") or "1")
    c = {
        "versao_contrato": "1.0",
        "politica": "separacao-familias-v1",
        "hash_politica": "sha256:" + "b" * 64,
        "status": "selecionado",
        "acao": "selecionar",
        "onda": arg("--onda"),
        "projeto": projeto,
        "us": us,
        "papel": papel,
        "rodada": rodada,
        "base": arg("--base", "main") or "main",
        "sha": arg("--sha", SHA) or SHA,
        "escopo_autorizacao": {"escopo": "mr-pronta", "aliases_autorizados": None, "excecao_familia": False, "modo_autonomo": False},
        "executor_familia": None,
        "executor_familias": [],
        "escolhido": {"alias": "implementacao-padrao", "harness": "agy", "modelo": "gemini-4-neon-medium", "esforco": "medium", "familia": "gemini"},
        "descartes": [],
        "propor_para_outras_us": False,
        "bloqueia_apenas_despacho_afetado": False,
    }
    if papel == "revisao":
        c["executor_familia"] = "gemini"
        c["executor_familias"] = ["gemini"]
        c["escolhido"] = {"alias": "revisao-padrao", "harness": "codex", "modelo": "gpt-6.3-astra", "esforco": "medium", "familia": "gpt"}
    raw = json.dumps(c)
    saida = arg("--saida")
    if saida:
        with open(saida, "w", encoding="utf-8") as f:
            f.write(raw)
    print(raw)
except Exception as ex:
    if rc == 0:
        rc = 1
    print(str(ex), file=sys.stderr)
if diario:
    with open(diario, "a", encoding="utf-8") as f:
        f.write(json.dumps({"servico": "seletor", "cmd": " ".join(args), "exit": rc}) + "\n")
sys.exit(rc)
`

const scriptValidadorT14 = `#!/usr/bin/env python3
import json, os, pathlib, re, sys
args = sys.argv[1:]
diario = os.environ.get("T14_DIARIO", "")
SHA = "` + sha40A + `"
def arg(f):
    return args[args.index(f)+1] if f in args else ""
rc = 0
try:
    if os.environ.get("T14_FALHAR") == "validador":
        rc = 7
        raise RuntimeError("validador falhou (injetado)")
    arq = arg("--arquivo")
    sha_esp = arg("--sha")
    pr_esp = arg("--pr")
    rod_esp = int(arg("--rodada") or "0")
    txt = pathlib.Path(arq).read_text(encoding="utf-8") if arq and pathlib.Path(arq).exists() else ""
    m_rod = re.search(r"(?im)^\s*Rodada:\s*(\d+)", txt)
    rod = int(m_rod.group(1)) if m_rod else 0
    m_sha = re.search(r"\b([0-9a-fA-F]{40})\b", txt)
    sha = m_sha.group(1).lower() if m_sha else ""
    m_pr = re.search(r"https?://[^\s|)>]+/(?:pull|merge_requests)/\d+", txt)
    pr = m_pr.group(0) if m_pr else ""
    valido, motivo = True, "ok"
    if rod_esp > 0 and rod != rod_esp:
        valido, motivo = False, "rodada_divergente"
    elif sha_esp and sha != sha_esp.lower():
        valido, motivo = False, "sha_divergente"
    elif pr_esp and pr.lower() != pr_esp.lower():
        valido, motivo = False, "pr_divergente"
    rc = 0 if valido else 1
    print(json.dumps({"valido": valido, "motivo": motivo, "sha_encontrado": sha, "rodada_encontrada": rod, "pr_encontrada": pr}))
except Exception as ex:
    if rc == 0:
        rc = 1
    print(json.dumps({"valido": False, "motivo": str(ex)}))
if diario:
    with open(diario, "a", encoding="utf-8") as f:
        f.write(json.dumps({"servico": "validador", "cmd": " ".join(args), "exit": rc}) + "\n")
sys.exit(rc)
`

func criarFerramentasT14(t *testing.T) *ferramentasT14 {
	t.Helper()
	dir := t.TempDir()
	f := &ferramentasT14{
		dir:         dir,
		diarioPath:  filepath.Join(dir, "diario-externo.jsonl"),
		herdrState:  filepath.Join(dir, "herdr-estado.json"),
		herdrBin:    filepath.Join(dir, "herdr"),
		ghBin:       filepath.Join(dir, "gh"),
		gitBin:      filepath.Join(dir, "git"),
		seletorBin:  filepath.Join(dir, "selecionar-alias.py"),
		validador:   filepath.Join(dir, "validar-relatorio.py"),
		workers:     filepath.Join(dir, "herdr-workers.sh"),
		homeDir:     t.TempDir(),
		tmpDir:      t.TempDir(),
		repoDir:     filepath.Join(dir, "repo"),
		trabalhoDir: t.TempDir(),
	}
	escrever := func(p, body string, modo os.FileMode) {
		if err := os.WriteFile(p, []byte(body), modo); err != nil {
			t.Fatalf("escrever %s: %v", p, err)
		}
	}
	escrever(f.herdrBin, scriptHerdrT14, 0o755)
	escrever(f.ghBin, scriptGhT14, 0o755)
	escrever(f.gitBin, scriptGitT14, 0o755)
	escrever(f.seletorBin, scriptSeletorT14, 0o755)
	escrever(f.validador, scriptValidadorT14, 0o755)
	escrever(f.workers, scriptWorkersT14, 0o755)
	_ = os.MkdirAll(f.repoDir, 0o755)
	escrever(f.herdrState, `{"prox":10,"tabs":{},"panes":{},"agents":{}}`, 0o600)
	return f
}

func (f *ferramentasT14) envFerramenta() []string {
	return []string{
		"PATH=" + f.dir + ":/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin",
		"HOME=" + f.homeDir,
		"TMPDIR=" + f.tmpDir,
		"T14_HERDR_STATE=" + f.herdrState,
		"T14_DIARIO=" + f.diarioPath,
	}
}

func (f *ferramentasT14) enviarDiario(t *testing.T, servico string, args ...string) []byte {
	t.Helper()
	var bin string
	switch servico {
	case "herdr":
		bin = f.herdrBin
	case "git":
		bin = f.gitBin
	case "gh":
		bin = f.ghBin
	case "seletor":
		bin = f.seletorBin
	case "validador":
		bin = "/usr/bin/python3"
		if len(args) == 0 {
			args = []string{f.validador}
		} else {
			args = append([]string{f.validador}, args...)
		}
	default:
		t.Fatalf("serviço desconhecido: %s", servico)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = f.envFerramenta()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ferramenta %s %v falhou: %v (%s)", servico, args, err, trechoLog(out))
	}
	return out
}

func (f *ferramentasT14) gerarContrato(t *testing.T, papel, us, onda, sha, destino string) {
	t.Helper()
	args := []string{"--papel", papel, "--us", us, "--onda", onda, "--projeto", "orq", "--rodada", "1", "--base", "main", "--sha", sha}
	if destino != "" {
		args = append(args, "--saida", destino)
	}
	_ = f.enviarDiario(t, "seletor", args...)
}

type estadoHerdrT14 struct {
	Prox   int                       `json:"prox"`
	Tabs   map[string]map[string]any `json:"tabs"`
	Panes  map[string]map[string]any `json:"panes"`
	Agents map[string]map[string]any `json:"agents"`
}

func (f *ferramentasT14) marcarAgente(t *testing.T, nome, status string) {
	t.Helper()
	b, err := os.ReadFile(f.herdrState)
	if err != nil {
		t.Fatalf("ler estado herdr: %v", err)
	}
	var e estadoHerdrT14
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("estado herdr inválido: %v", err)
	}
	if e.Agents == nil {
		e.Agents = map[string]map[string]any{}
	}
	a, ok := e.Agents[nome]
	if !ok {
		t.Fatalf("agente %q não existe no estado Herdr", nome)
	}
	a["agent_status"] = status
	nb, _ := json.Marshal(e)
	if err := os.WriteFile(f.herdrState, nb, 0o600); err != nil {
		t.Fatalf("gravar estado herdr: %v", err)
	}
}

func sessaoAgenteT14(nome string) string {
	return "sess-" + strings.ReplaceAll(nome, "_", "-")
}

// ============================================================================
// Proxy HTTP de instrumentação: mede a confirmação de cursor dentro da CLI
// ============================================================================

type registroProxyT14 struct {
	Metodo  string
	Caminho string
	Inicio  time.Time
	Duracao time.Duration
	Status  int
	Cliente string
}

type proxyT14 struct {
	mu    sync.Mutex
	regs  []registroProxyT14
	proxy *httputil.ReverseProxy
}

type respostaCapturadaT14 struct {
	http.ResponseWriter
	status int
}

func (r *respostaCapturadaT14) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *respostaCapturadaT14) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func novoProxyT14(t *testing.T, srvURL string) (string, *proxyT14) {
	t.Helper()
	alvo, err := url.Parse(srvURL)
	if err != nil {
		t.Fatalf("url servidor: %v", err)
	}
	rp := httputil.NewSingleHostReverseProxy(alvo)
	dirOriginal := rp.Director
	rp.Director = func(req *http.Request) {
		dirOriginal(req)
		req.Host = alvo.Host
	}
	p := &proxyT14{proxy: rp}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	srv := &http.Server{Handler: p}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String(), p
}

func (p *proxyT14) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ini := time.Now()
	cap := &respostaCapturadaT14{ResponseWriter: w, status: http.StatusOK}
	p.proxy.ServeHTTP(cap, r)
	fim := time.Now()
	p.mu.Lock()
	p.regs = append(p.regs, registroProxyT14{
		Metodo: r.Method, Caminho: r.URL.Path, Inicio: ini, Duracao: fim.Sub(ini), Status: cap.status,
	})
	p.mu.Unlock()
}

func (p *proxyT14) registros() []registroProxyT14 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]registroProxyT14, len(p.regs))
	copy(out, p.regs)
	return out
}

func (p *proxyT14) confirmacoes() []registroProxyT14 {
	var out []registroProxyT14
	for _, r := range p.registros() {
		if strings.HasSuffix(r.Caminho, "ConfirmarCursorAcompanhamento") {
			out = append(out, r)
		}
	}
	return out
}

// ============================================================================
// Auditoria independente de eventos e do diário externo
// ============================================================================

type eventoEsperadoT14 struct {
	Tipo     string
	US       string
	Veredito string
	PR       string
	SHA      string
}

func chaveEventoEsperado(e eventoEsperadoT14) string {
	return strings.Join([]string{e.Tipo, e.US, e.Veredito, strings.ToLower(e.PR), strings.ToLower(e.SHA)}, "|")
}

func chaveEventoProduzido(ev central.EventoAcompanhamento) string {
	ver, _ := ev.Evidencia["relatorio_veredito"].(string)
	pr, _ := ev.Evidencia["pr_url"].(string)
	sha, _ := ev.Evidencia["sha_alvo"].(string)
	return chaveEventoEsperado(eventoEsperadoT14{Tipo: ev.Tipo, US: ev.US, Veredito: ver, PR: pr, SHA: sha})
}

// auditarEventosT14 confronta o multiconjunto produzido na Store com a lista independente
// esperada do cenário e exige que confirmados cubram todos os produzidos (sem perda, sem sobra).
func auditarEventosT14(esperados []eventoEsperadoT14, produzidos []central.EventoAcompanhamento, confirmados map[string]bool) error {
	contaEsp := map[string]int{}
	for _, e := range esperados {
		contaEsp[chaveEventoEsperado(e)]++
	}
	contaProd := map[string]int{}
	uids := map[string]bool{}
	for _, ev := range produzidos {
		k := chaveEventoProduzido(ev)
		contaProd[k]++
		uids[ev.EventoUID] = true
	}
	if len(contaEsp) != len(contaProd) {
		return fmt.Errorf("tipos/portas de eventos divergentes: esperados=%v produzidos=%v", contaEsp, contaProd)
	}
	for k, n := range contaEsp {
		if contaProd[k] != n {
			return fmt.Errorf("evento %q: esperados=%d produzidos=%d", k, n, contaProd[k])
		}
	}
	for uid := range uids {
		if !confirmados[uid] {
			return fmt.Errorf("evento produzido %s não foi confirmado pelo consumidor", uid)
		}
	}
	for uid := range confirmados {
		if !uids[uid] {
			return fmt.Errorf("evento confirmado %s não existe entre os produzidos", uid)
		}
	}
	return nil
}

// auditarEventosRecebidosT14 (B7 R6) confronta três fontes independentes:
// 1. expectativas independentes do cenário (esperados),
// 2. eventos produzidos na Store (produzidos) com Seq <= cursorConfirmado, e
// 3. eventos efetivamente recebidos na saída JSON da CLI `onda acompanhar --confirmar` (recebidosCLI).
// Recusa perda, duplicação, EventoUID ausente/divergente ou divergência de conteúdo.
func auditarEventosRecebidosT14(esperados []eventoEsperadoT14, produzidos, recebidosCLI []central.EventoAcompanhamento, cursorConfirmado int64) error {
	prodPorUID := map[string]central.EventoAcompanhamento{}
	for _, ev := range produzidos {
		if ev.EventoUID == "" {
			return fmt.Errorf("evento produzido sem EventoUID: %+v", ev)
		}
		if ev.Seq > cursorConfirmado {
			return fmt.Errorf("evento produzido %s (seq=%d) não foi coberto pelo cursor confirmado (%d)", ev.EventoUID, ev.Seq, cursorConfirmado)
		}
		prodPorUID[ev.EventoUID] = ev
	}
	recebidosPorUID := map[string]bool{}
	for _, ev := range recebidosCLI {
		if strings.TrimSpace(ev.EventoUID) == "" {
			return fmt.Errorf("evento recebido na CLI sem EventoUID: %+v", ev)
		}
		if recebidosPorUID[ev.EventoUID] {
			return fmt.Errorf("evento duplicado na saída da CLI: EventoUID %s recebido mais de uma vez", ev.EventoUID)
		}
		prod, existe := prodPorUID[ev.EventoUID]
		if !existe {
			return fmt.Errorf("EventoUID %s recebido na saída da CLI não existe entre os eventos produzidos", ev.EventoUID)
		}
		if chaveEventoProduzido(ev) != chaveEventoProduzido(prod) {
			return fmt.Errorf("EventoUID %s recebido na CLI diverge do produzido: recebido=%q produzido=%q", ev.EventoUID, chaveEventoProduzido(ev), chaveEventoProduzido(prod))
		}
		recebidosPorUID[ev.EventoUID] = true
	}
	return auditarEventosT14(esperados, produzidos, recebidosPorUID)
}

type regraOperacaoDiarioT14 struct {
	Nome       string
	Servico    string
	Substrings []string
	MinPorUS   int
}

func regrasOperacaoT14() []regraOperacaoDiarioT14 {
	return []regraOperacaoDiarioT14{
		{Nome: "herdr_agent_start", Servico: "herdr", Substrings: []string{"agent", "start"}, MinPorUS: 2},
		{Nome: "herdr_agent_prompt", Servico: "herdr", Substrings: []string{"agent", "prompt"}, MinPorUS: 2},
		{Nome: "forja_pr_view", Servico: "forja", Substrings: []string{"pr", "view"}, MinPorUS: 1},
		{Nome: "seletor_implementacao", Servico: "seletor", Substrings: []string{"--papel", "implementacao"}, MinPorUS: 1},
		{Nome: "seletor_revisao", Servico: "seletor", Substrings: []string{"--papel", "revisao"}, MinPorUS: 1},
		{Nome: "validador_arquivo", Servico: "validador", Substrings: []string{"--arquivo"}, MinPorUS: 2},
		{Nome: "git_operacao", Servico: "git", Substrings: nil, MinPorUS: 1},
	}
}

func auditarDiarioT14(caminho string, minimos map[string]int, refsUS []string, operacoes ...regraOperacaoDiarioT14) (map[string]int64, error) {
	raw, err := os.Open(caminho)
	if err != nil {
		return nil, fmt.Errorf("abrir diário externo: %w", err)
	}
	defer raw.Close()
	tot := map[string]int64{}
	porServicoUS := map[string]int{}
	porOperacaoUS := map[string]int{}
	sc := bufio.NewScanner(raw)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var linha struct {
			Servico string `json:"servico"`
			Cmd     string `json:"cmd"`
			Exit    int    `json:"exit"`
		}
		if err := json.Unmarshal(sc.Bytes(), &linha); err != nil {
			return nil, fmt.Errorf("linha inválida no diário externo: %v", err)
		}
		if linha.Exit != 0 {
			return nil, fmt.Errorf("subprocesso %s falhou com exit %d: %s", linha.Servico, linha.Exit, linha.Cmd)
		}
		tot[linha.Servico]++
		for _, us := range refsUS {
			if strings.Contains(linha.Cmd, us) {
				porServicoUS[linha.Servico+"|"+us]++
				for _, op := range operacoes {
					if op.Servico != linha.Servico {
						continue
					}
					bateu := true
					for _, sub := range op.Substrings {
						if !strings.Contains(linha.Cmd, sub) {
							bateu = false
							break
						}
					}
					if bateu {
						porOperacaoUS[op.Nome+"|"+us]++
					}
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for svc, n := range minimos {
		if tot[svc] < int64(n) {
			return tot, fmt.Errorf("serviço %s: %d chamadas, mínimo independente %d", svc, tot[svc], n)
		}
		for _, us := range refsUS {
			if porServicoUS[svc+"|"+us] < n {
				return tot, fmt.Errorf("serviço %s para %s: %d chamadas, mínimo independente %d", svc, us, porServicoUS[svc+"|"+us], n)
			}
		}
	}
	for _, op := range operacoes {
		for _, us := range refsUS {
			if porOperacaoUS[op.Nome+"|"+us] < op.MinPorUS {
				return tot, fmt.Errorf("operação %s (%s %v) para %s: %d chamadas, mínimo independente %d", op.Nome, op.Servico, op.Substrings, us, porOperacaoUS[op.Nome+"|"+us], op.MinPorUS)
			}
		}
	}
	return tot, nil
}

func lerContratoT14(caminho string) (central.ContratoDespacho, error) {
	b, err := os.ReadFile(caminho)
	if err != nil {
		return central.ContratoDespacho{}, fmt.Errorf("ler contrato %s: %w", caminho, err)
	}
	c, err := central.ParseContratoDespacho(b)
	if err != nil {
		return central.ContratoDespacho{}, fmt.Errorf("parse contrato %s: %w", caminho, err)
	}
	if c.Escolhido == nil {
		return central.ContratoDespacho{}, fmt.Errorf("contrato %s sem modelo escolhido", caminho)
	}
	return c, nil
}

// aplicarRevisaoRefT14 (B7 R6) deriva todas as ações de revisão da referência (orq-v15)
// a partir do parecer canônico validado no arquivo relRev e da identidade conferida do contrato,
// sem aprovação fixa. Parecer inválido recusa sem gravar revisão/aprovação; devolução grava
// devolvida com as contagens reais sem aprovar PR nem marcar done.
func aplicarRevisaoRefT14(
	t *testing.T,
	cliRef *executorCLIReal,
	envFerrRef []string,
	ferrRef *ferramentasT14,
	u refs.US,
	pr, sha, relRev, contractRev string,
	resRefRev central.Reserva,
	paneRev string,
) (central.ParecerRevisao, bool, error) {
	t.Helper()
	contrato, err := lerContratoT14(contractRev)
	if err != nil {
		return central.ParecerRevisao{}, false, err
	}
	if contrato.ExecutorFamilia != nil && strings.EqualFold(*contrato.ExecutorFamilia, contrato.Escolhido.Familia) {
		return central.ParecerRevisao{}, false, fmt.Errorf("familia_conflitante: executor=%s revisor=%s", *contrato.ExecutorFamilia, contrato.Escolhido.Familia)
	}
	dadosAntes, err := os.ReadFile(relRev)
	if err != nil {
		return central.ParecerRevisao{}, false, fmt.Errorf("ler relatório de revisão %s: %w", relRev, err)
	}
	outVal, errVal, rcVal := cliRef.rodarComEnv(t, "revisao", u.Chave(), envFerrRef,
		"validador "+strings.Join([]string{ferrRef.validador, "--arquivo", relRev, "--sha", sha, "--pr", pr, "--rodada", "1"}, " "),
		"/usr/bin/python3", ferrRef.validador, "--arquivo", relRev, "--sha", sha, "--pr", pr, "--rodada", "1")
	if rcVal != 0 {
		return central.ParecerRevisao{}, false, fmt.Errorf("validador recusou relatório (rc=%d): stdout=%s stderr=%s", rcVal, trechoLog(outVal), trechoLog(errVal))
	}
	dadosDepois, err := os.ReadFile(relRev)
	if err != nil || string(dadosAntes) != string(dadosDepois) {
		return central.ParecerRevisao{}, false, fmt.Errorf("relatório alterado durante validação")
	}
	parecer := central.ExtrairParecerRevisao(string(dadosAntes))
	if parecer.Erro != "" || parecer.Achados == nil {
		motivo := parecer.Erro
		if motivo == "" {
			motivo = "achados_ausentes"
		}
		return parecer, false, fmt.Errorf("parecer_revisao_invalido: %s", motivo)
	}
	modelo := contrato.Escolhido.Modelo
	esforco := contrato.Escolhido.Esforco
	familia := contrato.Escolhido.Familia
	achStr := fmt.Sprintf("bloqueante=%d,serio=%d,menor=%d", parecer.Achados.Bloqueante, parecer.Achados.Serio, parecer.Achados.Menor)

	cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "us", "status", u.Chave(), "rev",
		"--pane", paneRev, "--papel", "revisao", "--rodada", "1", "--modelo", modelo, "--esforco", esforco,
		"--reserva", fmt.Sprint(resRefRev.ID), "--geracao", fmt.Sprint(resRefRev.Geracao))
	cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "us", "revisao", u.Chave(),
		"--rodada", "1", "--resultado", parecer.Veredito, "--sha", sha, "--achados", achStr,
		"--modelo", modelo, "--esforco", esforco, "--familia", familia,
		"--reserva", fmt.Sprint(resRefRev.ID), "--geracao", fmt.Sprint(resRefRev.Geracao), "--pane", paneRev)

	if parecer.Veredito == "aprovada" && parecer.Achados.Bloqueante == 0 && parecer.Achados.Serio == 0 {
		cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "us", "pr-aprovar", u.Chave(),
			"--rodada", "1", "--pr", pr, "--sha", sha, "--modelo", modelo)
		cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "liberar", fmt.Sprint(resRefRev.ID),
			"--geracao", fmt.Sprint(resRefRev.Geracao), "--dono", resRefRev.Dono, "--motivo", "concluido",
			"--pane", paneRev, "--pane-status", "done")
		cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "us", "status", u.Chave(), "done",
			"--papel", "revisao", "--rodada", "1", "--modelo", modelo, "--esforco", esforco)
		return parecer, true, nil
	}

	cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "liberar", fmt.Sprint(resRefRev.ID),
		"--geracao", fmt.Sprint(resRefRev.Geracao), "--dono", resRefRev.Dono, "--motivo", "concluido",
		"--pane", paneRev, "--pane-status", "done")
	return parecer, false, nil
}

func p50MaxT14(v []int64) (int64, int64) {
	if len(v) == 0 {
		return 0, 0
	}
	c := append([]int64(nil), v...)
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	return c[(len(c)-1)/2], c[len(c)-1]
}

func resumoDiarioT14(m map[string]int64) string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var parts []string
	for _, k := range ks {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, ",")
}

// ============================================================================
// T14 — Comparação equivalente ponta a ponta (#146–#149)
// ============================================================================

func TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS(t *testing.T) {
	ctx := context.Background()

	// 1. Preservação da base versionada da #146 (entradas históricas permanecem inconclusivas).
	basePath := filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json")
	arqBase, err := consumo.CarregarLinhaDeBase(basePath)
	if err != nil {
		t.Fatalf("CarregarLinhaDeBase: %v", err)
	}
	for _, idHist := range []string{"onda-434-inicial", "onda-435-inicial", "onda-436-despacho-inicial"} {
		ent, err := arqBase.BuscarEntrada(idHist)
		if err != nil {
			t.Fatalf("entrada histórica %s ausente: %v", idHist, err)
		}
		compHist := central.CompararConsumo(central.RecorteBaseConsumo{
			Identificador: "cand-149", Escopo: ent.Recorte.Escopo, AutorizacaoAte: "mr-pronta",
			US: []string{"orq/201", "orq/202", "orq/203"}, Fases: []string{"despacho", "espera", "revisao"},
			CoberturaMinimaOK: true,
		}, ent.Recorte, central.ResumoConsumo{InvocacoesCoordenador: 10}, ent.Resumo)
		if compHist.Status != "inconclusiva" {
			t.Fatalf("comparação com base histórica %s deveria permanecer inconclusiva, veio %s", idHist, compHist.Status)
		}
	}

	binDir := t.TempDir()
	binV19 := filepath.Join(binDir, "orq-v19")
	if out, err := exec.Command("go", "build", "-o", binV19, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
	}

	binV15 := strings.TrimSpace(os.Getenv("ORQ_TEST_BIN_V15"))
	usouBinarioV15 := false
	if binV15 != "" {
		if _, err := os.Stat(binV15); err == nil {
			usouBinarioV15 = true
		}
	}
	binRef := binV19
	refLabel := "ref-mesmo-binario-v19"
	if usouBinarioV15 {
		binRef = binV15
		refLabel = "ref-binario-v15-real"
	}
	uss := []refs.US{{Projeto: "orq", Ref: 201}, {Projeto: "orq", Ref: 202}, {Projeto: "orq", Ref: 203}}
	refsUS := []string{"201", "202", "203"}
	prDe := func(i int) string { return fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 201+i) }
	latRefMS := []int64{}

	// ========================================================================
	// 2. FLUXO DE REFERÊNCIA (v15 real com etapas manuais equivalentes; efeitos
	//    aplicados e verificados no próprio servidor; diário externo real).
	// ========================================================================
	ferrRef := criarFerramentasT14(t)
	cliRef := &executorCLIReal{sessaoID: "sess-ref-" + refLabel}
	envFerrRef := ferrRef.envFerramenta()
	refDir := t.TempDir()
	var ondaRefID int64
	var envRef []string

	{
		bancoRef := pgteste.Novo(t)
		prov := oidcfalso.Novo(t)
		ln, errL := net.Listen("tcp", "127.0.0.1:0")
		if errL != nil {
			t.Fatalf("porta livre ref: %v", errL)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		baseURL := "http://" + addr
		srvCmd := exec.Command(binRef, "servidor", "--escuta", addr)
		srvCmd.Env = envServidorIsolado(bancoRef, prov.Emissor(), oidcfalso.ClientID, oidcfalso.Segredo, baseURL, t.TempDir(), t.TempDir())
		if err := srvCmd.Start(); err != nil {
			t.Fatalf("iniciar servidor ref: %v", err)
		}
		t.Cleanup(func() {
			_ = srvCmd.Process.Kill()
			_ = srvCmd.Wait()
		})
		esperarSaudeHTTP(t, baseURL+"/api/v1/saude", 20*time.Second)
		tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
		envRef = comEnv(envIsoladoMinimo(baseURL, tokOIDC, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()), "ORQ_COORD", "coord-t14")
		cliRef.bin, cliRef.env = binRef, envRef

		// Configuração comum do cenário no servidor real da referência (não entra no transcript).
		rodarDireto := func(env []string, args ...string) []byte {
			t.Helper()
			cmd := exec.Command(binRef, args...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("v15 setup %v: %v (%s)", args, err, trechoLog(out))
			}
			return out
		}
		rodarDireto(envRef, "coord", "registrar", "coord-t14", "--projeto", "orq", "--pane", "w1:p1", "--modelo", "gemini-4-neon-medium")
		outO := rodarDireto(envRef, "--output", "json", "onda", "criar", "t14ref", "--nome", "t14ref",
			"--us", "orq/201,orq/202,orq/203", "--depende", "203:201", "--projeto", "orq", "--ate", "mr-pronta", "--ordem", "livre", "--coord", "coord-t14")
		var oParsed struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(outO, &oParsed); err != nil || oParsed.ID <= 0 {
			t.Fatalf("v15 onda criar JSON inválido: %v (%s)", err, trechoLog(outO))
		}
		ondaRefID = oParsed.ID
		for i, u := range uss {
			rodarDireto(envRef, "pend", "add", u.Chave(), "--tipo", "duvida", "Pendência "+u.Chave(), "--coord", "coord-t14")
			rodarDireto(envRef, "mr", "add", u.Chave(), prDe(i), "--coord", "coord-t14")
		}

		// Roteiro manual equivalente: cada US executa despacho, espera e revisão na ordem
		// 201, 202, 203 (203 bloqueada por 201 até a conclusão real de 201).
		for idx, u := range uss {
			pr := prDe(idx)
			// Consultas do coordenador (4 chamadas reais por US) + verificação de dependência.
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "snapshot")
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "onda", "ver", fmt.Sprint(ondaRefID))
			outProx := cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "onda", "proxima", fmt.Sprint(ondaRefID))
			var prox central.Proxima
			if err := json.Unmarshal(outProx, &prox); err != nil {
				t.Fatalf("v15 onda proxima JSON inválido: %v", err)
			}
			tem203 := false
			for _, e := range prox.Elegiveis {
				if strings.HasSuffix(e, "/203") {
					tem203 = true
				}
			}
			if idx == 0 && tem203 {
				t.Fatalf("v15: orq/203 não podia estar elegível antes de orq/201 concluir (US %s)", u.Chave())
			}
			if idx == 2 && !tem203 {
				t.Fatalf("v15: orq/203 deveria estar elegível após conclusão de orq/201: %+v", prox)
			}
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "pend", "list", "--onda", fmt.Sprint(ondaRefID))

			// Contrato de implementação selecionado (subprocesso seletor registrado no diário).
			contractImpl := filepath.Join(refDir, fmt.Sprintf("contrato-impl-%d.json", u.Ref))
			ferrRef.gerarContrato(t, "implementacao", u.Chave(), fmt.Sprint(ondaRefID), sha40A, contractImpl)
			cImpl, err := lerContratoT14(contractImpl)
			if err != nil {
				t.Fatalf("v15 contrato impl %s: %v", u.Chave(), err)
			}

			// Reserva + contrato + conferência no próprio servidor v15 (identidade derivada do contrato).
			outRes := cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "reserva", "criar", fmt.Sprint(ondaRefID),
				"--us", u.Chave(), "--classe", "executor", "--papel", "implementacao", "--ate", "mr-pronta",
				"--chave", fmt.Sprintf("ref-res-%d", u.Ref), "--ttl", "30m")
			var resRef central.Reserva
			if err := json.Unmarshal(outRes, &resRef); err != nil || resRef.ID <= 0 {
				t.Fatalf("v15 reserva criar JSON inválido: %v (%s)", err, trechoLog(outRes))
			}
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "despacho", "validar", "--contrato", contractImpl,
				"--reserva", fmt.Sprint(resRef.ID), "--onda", fmt.Sprint(ondaRefID), "--projeto", "orq",
				"--us", u.Chave(), "--papel", "implementacao", "--rodada", "1", "--sha", sha40A, "--ate", "mr-pronta")
			paneExec := fmt.Sprintf("w1:p91%d", idx+1)
			agExec := fmt.Sprintf("tg-%d_executor", u.Ref)
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "reserva", "renovar", fmt.Sprint(resRef.ID),
				"--geracao", fmt.Sprint(resRef.Geracao), "--dono", "coord-t14", "--pane", paneExec, "--ttl", "30m")
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "despacho", "conferir", "--contrato", contractImpl,
				"--reserva", fmt.Sprint(resRef.ID), "--pane", paneExec, "--harness", cImpl.Escolhido.Harness,
				"--modelo", cImpl.Escolhido.Modelo, "--esforco", cImpl.Escolhido.Esforco, "--familia", cImpl.Escolhido.Familia)

			// Execução manual do worker (git + herdr + validador), com saída real e diário externo.
			wt := filepath.Join(ferrRef.trabalhoDir, fmt.Sprintf("wt-%d", u.Ref))
			cliRef.rodarExternoOK(t, "despacho", u.Chave(), envFerrRef, "git", ferrRef.gitBin,
				"-C", ferrRef.repoDir, "worktree", "add", "-b", fmt.Sprintf("TG-%d", u.Ref), wt, "main")
			cliRef.rodarExternoOK(t, "despacho", u.Chave(), envFerrRef, "herdr", ferrRef.herdrBin,
				"agent", "start", agExec, "--kind", cImpl.Escolhido.Harness, "--pane", paneExec, "--timeout", "60000")
			cliRef.rodarExternoOK(t, "despacho", u.Chave(), envFerrRef, "herdr", ferrRef.herdrBin,
				"agent", "prompt", agExec, "Implemente "+u.Chave(), "--wait", "--timeout", "60000", "--session-id", sessaoAgenteT14(agExec))
			ferrRef.marcarAgente(t, agExec, "done")
			relImpl := filepath.Join(wt, "implementacao", "r1", "relatorio.md")
			_ = os.MkdirAll(filepath.Dir(relImpl), 0o755)
			_ = os.WriteFile(relImpl, []byte(fmt.Sprintf("# Impl %s\nRodada: 1\n| orq | %s | %s |\n", u.Chave(), pr, sha40A)), 0o600)
			cliRef.rodarExternoOK(t, "despacho", u.Chave(), envFerrRef, "validador", "/usr/bin/python3", ferrRef.validador,
				"--arquivo", relImpl, "--sha", sha40A, "--pr", pr, "--rodada", "1")
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "us", "status", u.Chave(), "exec",
				"--pane", paneExec, "--papel", "implementacao", "--rodada", "1",
				"--modelo", cImpl.Escolhido.Modelo, "--esforco", cImpl.Escolhido.Esforco)
			cliRef.rodarOK(t, "despacho", u.Chave(), "--output", "json", "reserva", "liberar", fmt.Sprint(resRef.ID),
				"--geracao", fmt.Sprint(resRef.Geracao), "--dono", "coord-t14", "--motivo", "concluido",
				"--pane", paneExec, "--pane-status", "done")

			// Resposta assíncrona da pendência + polling real de espera.
			cmdResp := exec.Command(binRef, "pend", "responder", u.Chave()+"#P1", "ok-local")
			cmdResp.Env = envRef
			if outR, errR := cmdResp.CombinedOutput(); errR != nil {
				t.Fatalf("v15 pend responder %s: %v (%s)", u.Chave(), errR, trechoLog(outR))
			}
			tInj := time.Now().UTC()
			visto := false
			for tent := 0; tent < 20 && !visto; tent++ {
				cliRef.rodarOK(t, "espera", "", "--output", "json", "snapshot")
				outP := cliRef.rodarOK(t, "espera", "", "--output", "json", "pend", "list", "--respondidas", "--onda", fmt.Sprint(ondaRefID))
				var respList []struct {
					US string `json:"us"`
				}
				if err := json.Unmarshal(outP, &respList); err != nil {
					t.Fatalf("v15 pend list JSON inválido: %v", err)
				}
				for _, item := range respList {
					if item.US == u.Chave() {
						visto = true
					}
				}
				if !visto {
					time.Sleep(50 * time.Millisecond)
				}
			}
			if !visto {
				t.Fatalf("v15: resposta real de %s não observada", u.Chave())
			}
			latRefMS = append(latRefMS, time.Since(tInj).Milliseconds())

			// Revisão independente manual: seleção (família distinta), reserva/contrato/conferência,
			// worker, forja, validação e parecer derivados do arquivo e da identidade conferida.
			contractRev := filepath.Join(refDir, fmt.Sprintf("contrato-rev-%d.json", u.Ref))
			ferrRef.gerarContrato(t, "revisao", u.Chave(), fmt.Sprint(ondaRefID), sha40A, contractRev)
			cRev, err := lerContratoT14(contractRev)
			if err != nil {
				t.Fatalf("v15 contrato rev %s: %v", u.Chave(), err)
			}
			paneRev := fmt.Sprintf("w1:p92%d", idx+1)
			agRev := fmt.Sprintf("tg-%d_revisor", u.Ref)
			outResRev := cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "criar", fmt.Sprint(ondaRefID),
				"--us", u.Chave(), "--classe", "revisor", "--papel", "revisao", "--ate", "mr-pronta",
				"--chave", fmt.Sprintf("ref-rev-%d", u.Ref), "--ttl", "30m")
			var resRefRev central.Reserva
			if err := json.Unmarshal(outResRev, &resRefRev); err != nil || resRefRev.ID <= 0 {
				t.Fatalf("v15 reserva revisao JSON inválido: %v (%s)", err, trechoLog(outResRev))
			}
			cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "validar", "--contrato", contractRev,
				"--reserva", fmt.Sprint(resRefRev.ID), "--onda", fmt.Sprint(ondaRefID), "--projeto", "orq",
				"--us", u.Chave(), "--papel", "revisao", "--rodada", "1", "--sha", sha40A, "--ate", "mr-pronta")
			cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "renovar", fmt.Sprint(resRefRev.ID),
				"--geracao", fmt.Sprint(resRefRev.Geracao), "--dono", "coord-t14", "--pane", paneRev, "--ttl", "30m")
			cliRef.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "conferir", "--contrato", contractRev,
				"--reserva", fmt.Sprint(resRefRev.ID), "--pane", paneRev, "--harness", cRev.Escolhido.Harness,
				"--modelo", cRev.Escolhido.Modelo, "--esforco", cRev.Escolhido.Esforco, "--familia", cRev.Escolhido.Familia)
			cliRef.rodarExternoOK(t, "revisao", u.Chave(), envFerrRef, "herdr", ferrRef.herdrBin,
				"agent", "start", agRev, "--kind", cRev.Escolhido.Harness, "--pane", paneRev, "--timeout", "60000")
			cliRef.rodarExternoOK(t, "revisao", u.Chave(), envFerrRef, "herdr", ferrRef.herdrBin,
				"agent", "prompt", agRev, "Revise "+u.Chave(), "--wait", "--timeout", "60000", "--session-id", sessaoAgenteT14(agRev))
			ferrRef.marcarAgente(t, agRev, "done")
			cliRef.rodarExternoOK(t, "revisao", u.Chave(), envFerrRef, "gh", ferrRef.ghBin, "pr", "view", pr,
				"--json", "headRefOid,baseRefName,isDraft,state,statusCheckRollup")
			relRev := filepath.Join(wt, "revisao", "r1", "relatorio.md")
			_ = os.MkdirAll(filepath.Dir(relRev), 0o755)
			_ = os.WriteFile(relRev, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), pr, sha40A)), 0o600)
			parecerRef, aprovRef, errRevRef := aplicarRevisaoRefT14(t, cliRef, envFerrRef, ferrRef, u, pr, sha40A, relRev, contractRev, resRefRev, paneRev)
			if errRevRef != nil {
				t.Fatalf("B7 v15 revisão de %s recusada (sem crédito): %v", u.Chave(), errRevRef)
			}
			if !aprovRef {
				t.Fatalf("B7 v15 revisão de %s não aprovou a PR (veredito=%s achados=%+v); cenário de conclusão interrompido sem crédito de aprovação", u.Chave(), parecerRef.Veredito, parecerRef.Achados)
			}
		}
	}

	// Verificação final do estado real no servidor v15 (chamadas de inspeção fora do transcript).
	verificarOndaT14 := func(env []string, bin string, ondaID int64, uss []refs.US) central.Onda {
		t.Helper()
		cmd := exec.Command(bin, "--output", "json", "onda", "ver", fmt.Sprint(ondaID))
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("onda ver final: %v (%s)", err, trechoLog(out))
		}
		var o central.Onda
		if err := json.Unmarshal(out, &o); err != nil {
			t.Fatalf("onda ver JSON: %v", err)
		}
		for i, u := range uss {
			achou := false
			for _, x := range o.US {
				if x.Chave != u.Chave() {
					continue
				}
				achou = true
				if x.Status != "done" {
					t.Fatalf("US %s deveria estar done no servidor, está %s", u.Chave(), x.Status)
				}
				pr := prDe(i)
				achouMR := false
				for _, m := range x.MRs {
					if strings.EqualFold(m.URL, pr) {
						achouMR = true
					}
				}
				if !achouMR {
					t.Fatalf("US %s sem a PR %s registrada no servidor: %+v", u.Chave(), pr, x.MRs)
				}
				if len(x.Revisoes) == 0 {
					t.Fatalf("US %s sem revisão aplicada no servidor", u.Chave())
				}
				rev := x.Revisoes[len(x.Revisoes)-1]
				if rev.Resultado != "aprovada" || rev.Achados == nil || rev.Achados.Total() != 0 || rev.SHA == nil || !strings.EqualFold(*rev.SHA, sha40A) {
					t.Fatalf("US %s revisão aplicada divergente no servidor: %+v", u.Chave(), rev)
				}
			}
			if !achou {
				t.Fatalf("US %s ausente na onda final do servidor", u.Chave())
			}
		}
		return o
	}
	verificarAprovacoesT14 := func(env []string, bin string, ondaID int64) {
		t.Helper()
		cmd := exec.Command(bin, "--output", "json", "us", "recorrencia", "--onda", fmt.Sprint(ondaID))
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("us recorrencia final: %v (%s)", err, trechoLog(out))
		}
		var rec central.RelatorioRecorrencia
		if err := json.Unmarshal(out, &rec); err != nil {
			t.Fatalf("us recorrencia JSON: %v", err)
		}
		if len(rec.PRsAprovadas) != 3 {
			t.Fatalf("esperava 3 PRs aprovadas no servidor, veio %d: %+v", len(rec.PRsAprovadas), rec.PRsAprovadas)
		}
	}
	verificarOndaT14(envRef, binRef, ondaRefID, uss)
	verificarAprovacoesT14(envRef, binRef, ondaRefID)

	// Importa o transcript real e consulta consumo/qualidade no próprio servidor v15.
	arqTransRef := filepath.Join(t.TempDir(), "transcript-ref.jsonl")
	if err := os.WriteFile(arqTransRef, cliRef.buf.Bytes(), 0o600); err != nil {
		t.Fatalf("gravar transcript ref: %v", err)
	}
	rodarConsumoT14 := func(env []string, bin string, ondaID int64, arq string) central.RelatorioConsumo {
		t.Helper()
		c1 := exec.Command(bin, "--output", "json", "consumo", "importar", "--onda", fmt.Sprint(ondaID), "--arquivo", arq, "--harness", "canonico")
		c1.Env = env
		if out, err := c1.CombinedOutput(); err != nil {
			t.Fatalf("consumo importar: %v (%s)", err, trechoLog(out))
		}
		c2 := exec.Command(bin, "--output", "json", "metricas", "consumo", "--onda", fmt.Sprint(ondaID))
		c2.Env = env
		out, err := c2.CombinedOutput()
		if err != nil {
			t.Fatalf("metricas consumo: %v (%s)", err, trechoLog(out))
		}
		var rel central.RelatorioConsumo
		if err := json.Unmarshal(out, &rel); err != nil {
			t.Fatalf("metricas consumo JSON: %v", err)
		}
		return rel
	}
	relRef := rodarConsumoT14(envRef, binRef, ondaRefID, arqTransRef)
	if relRef.Resumo.Qualidade.RevisoesExigidas != 3 || relRef.Resumo.Qualidade.RevisoesRealizadas != 3 ||
		relRef.Resumo.Qualidade.RevisoesIndependentes != 3 || !relRef.Resumo.Qualidade.QualidadeCompletaVerificav {
		t.Fatalf("B7 qualidade referência não comprovada no próprio servidor: %+v", relRef.Resumo.Qualidade)
	}
	diarioRef, err := auditarDiarioT14(ferrRef.diarioPath, map[string]int{
		"herdr": 4, "forja": 1, "git": 1, "seletor": 2, "validador": 2,
	}, refsUS, regrasOperacaoT14()...)
	if err != nil {
		t.Fatalf("B7 diário externo referência rejeitado: %v", err)
	}

	// ========================================================================
	// 3. FLUXO CANDIDATO (orq-v19 real): contexto compacto, despacho/transição
	//    #148 via CLI real com ferramentas simuladas, produtor #149 e consumo
	//    via CLI com confirmação dentro de `onda acompanhar`.
	// ========================================================================
	ferrCand := criarFerramentasT14(t)
	srvCandURL, stCand, envBaseCand, coordCand, ondaCand, ussCand := montarAmbienteCLI(t, binV19)
	anaCand, err := stCand.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario ana: %v", err)
	}
	ctxCand := central.ComUsuario(ctx, anaCand)
	proxyURL, proxy := novoProxyT14(t, srvCandURL)
	envCand := comEnv(envBaseCand, "ORQ_SERVIDOR_URL", proxyURL)
	envCand = comEnv(envCand, "ORQ_COORD", coordCand.Nome)
	envCand = comEnv(envCand, "ORQ_HERDR_BIN", ferrCand.herdrBin)
	envCand = comEnv(envCand, "ORQ_GH_BIN", ferrCand.ghBin)
	envCand = comEnv(envCand, "ORQ_GIT_BIN", ferrCand.gitBin)
	envCand = comEnv(envCand, "PATH", ferrCand.dir+":/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin")
	envCand = comEnv(envCand, "T14_HERDR_STATE", ferrCand.herdrState)
	envCand = comEnv(envCand, "T14_DIARIO", ferrCand.diarioPath)
	cliCand := &executorCLIReal{bin: binV19, env: envCand, sessaoID: "sess-cand-v19-real"}
	// O produtor passivo lê o Herdr pelo script real no processo de teste: PATH/T14 explícitos mínimos.
	t.Setenv("PATH", ferrCand.dir+":/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin")
	t.Setenv("T14_HERDR_STATE", ferrCand.herdrState)
	t.Setenv("T14_DIARIO", ferrCand.diarioPath)

	trabCand := ferrCand.trabalhoDir

	// Controle negativo 1: orq/203 bloqueada por dependência antes de orq/201 concluir.
	outPlano203, errPlano203, rc203 := cliCand.rodar(t, "despacho", ussCand[2].Chave(), "--output", "json", "despacho", "plano", ussCand[2].Chave(), "--papel", "implementacao", "--rodada", "1")
	var pl203 struct {
		Elegivel bool `json:"elegivel"`
	}
	if err := json.Unmarshal(outPlano203, &pl203); err != nil || pl203.Elegivel || rc203 == 0 {
		t.Fatalf("B7 controle negativo 203: rc=%d elegivel=%v json=%s errOut=%s err=%v", rc203, pl203.Elegivel, trechoLog(outPlano203), trechoLog(errPlano203), err)
	}
	controlesNeg := 1

	// Contexto compacto da onda (1 chamada do coordenador).
	cliCand.rodarOK(t, "despacho", "", "--output", "json", "onda", "contexto", fmt.Sprint(ondaCand.ID))

	prod := &acompanhamento.Produtor{
		St:        stCand,
		Validador: acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: ferrCand.validador},
		Herdr:     acompanhamento.AdaptadorHerdrScript{Script: ferrCand.workers, HerdrBin: ferrCand.herdrBin},
	}
	var latCandMS []int64
	var latEventoConfMS []int64
	var recebidosCLI []central.EventoAcompanhamento
	var primeiraConfirmacao time.Time
	chamadasAcompanhar := 0
	confPorFase := map[string]time.Duration{}
	registrarLatenciaConfirmacao := func(eventos []central.EventoAcompanhamento, regAntes int) {
		confAgora := proxy.confirmacoes()
		if len(confAgora) <= regAntes {
			return
		}
		ultima := confAgora[len(confAgora)-1]
		fimConf := ultima.Inicio.Add(ultima.Duracao)
		if primeiraConfirmacao.IsZero() {
			primeiraConfirmacao = ultima.Inicio
		}
		for _, ev := range eventos {
			if ev.OcorridoEm == "" {
				continue
			}
			if tEv, err := time.Parse(time.RFC3339Nano, ev.OcorridoEm); err == nil {
				d := fimConf.Sub(tEv).Milliseconds()
				if d < 0 {
					d = 0
				}
				latEventoConfMS = append(latEventoConfMS, d)
			}
		}
	}
	coletarConf := func(desde int, fase string) {
		t.Helper()
		novos := proxy.confirmacoes()
		if len(novos) <= desde {
			t.Fatalf("B7: confirmação de cursor não ocorreu dentro de onda acompanhar (%s)", fase)
		}
		for _, c := range novos[desde:] {
			confPorFase[fase] += c.Duracao
		}
	}

	for idx, u := range ussCand {
		pr := prDe(idx)
		wt := filepath.Join(trabCand, fmt.Sprintf("wt-%d", u.Ref))
		contractImpl := filepath.Join(trabCand, fmt.Sprintf("contrato-impl-%d.json", u.Ref))
		ferrCand.gerarContrato(t, "implementacao", u.Chave(), fmt.Sprint(ondaCand.ID), sha40A, contractImpl)
		cImplCand, err := lerContratoT14(contractImpl)
		if err != nil {
			t.Fatalf("cand contrato impl %s: %v", u.Chave(), err)
		}
		pacote := filepath.Join(wt, "implementacao", "r1", "pacote.md")
		_ = os.MkdirAll(filepath.Dir(pacote), 0o755)
		_ = os.WriteFile(pacote, []byte("# Pacote "+u.Chave()), 0o600)
		outExec := cliCand.rodarOK(t, "despacho", u.Chave(), "--output", "json", "despacho", "executar", u.Chave(),
			"--contrato", contractImpl, "--onda", fmt.Sprint(ondaCand.ID), "--onda-nome", ondaCand.Nome, "--rodada", "1",
			"--papel", "implementacao", "--pr", pr, "--sha", sha40A, "--versao", "1",
			"--repo", ferrCand.repoDir, "--worktree", wt, "--branch", fmt.Sprintf("TG-%d", u.Ref), "--base", "main",
			"--workspace", "ws-t14", "--agente", fmt.Sprintf("tg-%d_executor", u.Ref),
			"--pane-rotulo", fmt.Sprintf("TG-%d_Executor", u.Ref), "--pacote", pacote, "--prompt", "Implemente "+u.Chave(),
			"--prompt-timeout-ms", "60000", "--modelo-observado", cImplCand.Escolhido.Modelo, "--esforco-observado", cImplCand.Escolhido.Esforco,
			"--familia-observada", cImplCand.Escolhido.Familia, "--ttl", "30m", "--herdr-workers", ferrCand.workers)
		var execRes despacho.ResultadoExecucao
		if err := json.Unmarshal(outExec, &execRes); err != nil {
			t.Fatalf("despacho executar JSON inválido: %v (%s)", err, trechoLog(outExec))
		}
		if execRes.EstadoFinal != central.DespachoEnviado || !execRes.PromptEnviado || execRes.PaneID == "" || execRes.SessaoID == "" {
			t.Fatalf("B7 cand ExecutarDespacho %s não confirmou envio: %+v", u.Chave(), execRes)
		}
		agExec := fmt.Sprintf("tg-%d_executor", u.Ref)
		ferrCand.marcarAgente(t, agExec, "done")
		relImpl := filepath.Join(filepath.Dir(pacote), "relatorio.md")
		_ = os.WriteFile(relImpl, []byte(fmt.Sprintf("# Impl %s\nRodada: 1\n| orq | %s | %s |\n", u.Chave(), pr, sha40A)), 0o600)

		// Controle negativo 2: família conflitante recusada pela transição real.
		if idx == 0 {
			seletorMesmaFam := filepath.Join(ferrCand.dir, "seletor-mesma-familia.py")
			body, _ := os.ReadFile(ferrCand.seletorBin)
			_ = os.WriteFile(seletorMesmaFam, []byte(strings.Replace(string(body), `"familia": "gpt"`, `"familia": "gemini"`, 1)), 0o755)
			_, _, rcNeg := cliCand.rodar(t, "revisao", u.Chave(), "--output", "json", "despacho", "transicao", u.Chave(),
				"--onda", fmt.Sprint(ondaCand.ID), "--onda-nome", ondaCand.Nome, "--rodada", "1", "--origem", "implementacao",
				"--pr", pr, "--sha", sha40A, "--versao", "1", "--relatorio", relImpl,
				"--reserva", fmt.Sprint(execRes.ReservaID), "--geracao", fmt.Sprint(execRes.ReservaGeracao),
				"--agente-produtor", agExec, "--pane-produtor", execRes.PaneID,
				"--modelo-produtor", "gemini-4-neon-medium", "--esforco-produtor", "medium", "--familia-produtor", "gemini",
				"--repo", ferrCand.repoDir, "--worktree", wt, "--branch", fmt.Sprintf("TG-%d", u.Ref), "--base", "main",
				"--workspace", "ws-t14", "--pacote-sucessor", filepath.Join(wt, "revisao", "r1", "pacote-neg.md"),
				"--prompt-sucessor", "Revise", "--seletor", seletorMesmaFam, "--validador-relatorio", ferrCand.validador,
				"--herdr-workers", ferrCand.workers)
			if rcNeg == 0 {
				t.Fatalf("B7 controle familia_conflitante deveria falhar")
			}
			controlesNeg++
		}

		// Resposta assíncrona da pendência + acompanhamento com confirmação dentro da CLI.
		cmdResp := exec.Command(binV19, "--output", "json", "pend", "responder", u.Chave()+"#P1", "ok-local")
		cmdResp.Env = envCand
		if outR, errR := cmdResp.CombinedOutput(); errR != nil {
			t.Fatalf("pend responder %s: %v (%s)", u.Chave(), errR, trechoLog(outR))
		}
		tInj := time.Now().UTC()
		iniAcomp := time.Now()
		regPend := len(proxy.confirmacoes())
		outAcomp := cliCand.rodarOK(t, "espera", u.Chave(), "--output", "json", "onda", "acompanhar", fmt.Sprint(ondaCand.ID),
			"--consumidor", "t14-audit", "--ate-mudanca", "--confirmar", "--limite-s", "5")
		chamadasAcompanhar++
		coletarConf(regPend, "espera")
		returnAcomp := time.Now().UTC()
		var respAcomp central.RespostaAcompanhamento
		if err := json.Unmarshal(outAcomp, &respAcomp); err != nil {
			t.Fatalf("onda acompanhar JSON inválido: %v (%s)", err, trechoLog(outAcomp))
		}
		recebidosCLI = append(recebidosCLI, respAcomp.Eventos...)
		registrarLatenciaConfirmacao(respAcomp.Eventos, regPend)
		achouPend := false
		for _, ev := range respAcomp.Eventos {
			if ev.Tipo == central.TipoEventoPendenciaRespondida && ev.US == u.Chave() {
				achouPend = true
			}
		}
		if !achouPend {
			t.Fatalf("B7 cand: pendencia_respondida de %s não veio no lote: %+v", u.Chave(), respAcomp.Eventos)
		}
		latCandMS = append(latCandMS, returnAcomp.Sub(tInj).Milliseconds())
		_ = iniAcomp

		// Transição implementação -> revisão: aplica parecer real no despacho do sucessor.
		pacoteRev := filepath.Join(wt, "revisao", "r1", "pacote.md")
		_ = os.MkdirAll(filepath.Dir(pacoteRev), 0o755)
		_ = os.WriteFile(pacoteRev, []byte("# Revisão "+u.Chave()), 0o600)
		outTrRev := cliCand.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "transicao", u.Chave(),
			"--onda", fmt.Sprint(ondaCand.ID), "--onda-nome", ondaCand.Nome, "--rodada", "1", "--origem", "implementacao",
			"--pr", pr, "--sha", sha40A, "--versao", "1", "--relatorio", relImpl,
			"--reserva", fmt.Sprint(execRes.ReservaID), "--geracao", fmt.Sprint(execRes.ReservaGeracao),
			"--agente-produtor", agExec, "--pane-produtor", execRes.PaneID,
			"--modelo-produtor", cImplCand.Escolhido.Modelo, "--esforco-produtor", cImplCand.Escolhido.Esforco, "--familia-produtor", cImplCand.Escolhido.Familia,
			"--repo", ferrCand.repoDir, "--worktree", wt, "--branch", fmt.Sprintf("TG-%d", u.Ref), "--base", "main",
			"--workspace", "ws-t14", "--pacote-sucessor", pacoteRev,
			"--prompt-sucessor", "Revise "+u.Chave(), "--seletor", ferrCand.seletorBin,
			"--validador-relatorio", ferrCand.validador, "--herdr-workers", ferrCand.workers, "--ttl", "30m")
		var trRev despacho.ResultadoTransicaoLocal
		if err := json.Unmarshal(outTrRev, &trRev); err != nil {
			t.Fatalf("transicao para revisao JSON inválido: %v (%s)", err, trechoLog(outTrRev))
		}
		if trRev.Sucessor == nil || trRev.Sucessor.EstadoFinal != central.DespachoEnviado || !trRev.Sucessor.PromptEnviado {
			t.Fatalf("B7 cand transicao para revisao %s falhou: %+v", u.Chave(), trRev)
		}
		suc := trRev.Sucessor
		agRev := fmt.Sprintf("tg-%d_revisor", u.Ref)
		ferrCand.marcarAgente(t, agRev, "done")
		relRev := filepath.Join(wt, "revisao", "r1", "relatorio.md")
		_ = os.MkdirAll(filepath.Dir(relRev), 0o755)
		_ = os.WriteFile(relRev, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), pr, sha40A)), 0o600)
		// Produtor passivo #149 observa o relatório real (identidade antes/depois e validador real no diário).
		if _, err := prod.ObservarAlvos(ctx, ondaCand.ID, []acompanhamento.AlvoObservacaoWorker{{
			OndaID: ondaCand.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
			ReservaID: suc.ReservaID, ReservaGeracao: suc.ReservaGeracao, DespachoID: suc.Execucao.ID,
			Agente: agRev, PaneEsperado: suc.PaneID, SessaoEsperada: suc.SessaoID,
			RelatorioPath: relRev, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
		}}); err != nil {
			t.Fatalf("B7 cand produtor observar %s: %v", u.Chave(), err)
		}
		// Controle negativo 3 (S2/Store): parecer truncado "Veredito: com" não pode gerar entrega/acréscimo.
		if idx == 0 {
			relInv := filepath.Join(wt, "revisao", "r1", "relatorio-invalido.md")
			_ = os.WriteFile(relInv, []byte(fmt.Sprintf("# Revisão %s\nRodada: 1\n- Veredito: com\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", u.Chave(), pr, sha40A)), 0o600)
			vrInv, errV := prod.Validador.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{
				Arquivo: relInv, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao", PREsperada: pr,
			})
			if errV != nil || vrInv.Valido {
				t.Fatalf("B7/S2 falso aceite: 'Veredito: com' deveria ser rejeitado pelo validador: %+v err=%v", vrInv, errV)
			}
			z := 0
			_, _, errStoreInv := stCand.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: ondaCand.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				DespachoID: suc.Execucao.ID, ReservaID: suc.ReservaID, ReservaGeracao: suc.ReservaGeracao,
				SessaoID: suc.SessaoID, Tipo: central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("veredito-com"), RelatorioPapel: "revisao", RelatorioVeredito: "com",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 1,
				},
			})
			if errStoreInv == nil {
				t.Fatalf("B7/S2 falso aceite: Store deveria recusar relatorio_veredito='com'")
			}
			// Controle negativo 4 (B6): PR alheia pull/999 com mesmo SHA -> recusada.
			_, _, errPRAlheia := stCand.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: ondaCand.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				DespachoID: suc.Execucao.ID, ReservaID: suc.ReservaID, ReservaGeracao: suc.ReservaGeracao,
				SessaoID: suc.SessaoID, Tipo: central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("pr-999"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: "https://github.com/BasisTI/orq/pull/999", VersaoEntrega: 1,
				},
			})
			if errPRAlheia == nil {
				t.Fatalf("B7/B6 controle negativo: PR alheia deveria ser recusada")
			}
			controlesNeg += 2
		}

		// Consome o relatorio_entregue com confirmação dentro da CLI (relógios fact→observação→confirmação).
		regAntes := len(proxy.confirmacoes())
		tInjRel := time.Now().UTC()
		outAcomp2 := cliCand.rodarOK(t, "revisao", u.Chave(), "--output", "json", "onda", "acompanhar", fmt.Sprint(ondaCand.ID),
			"--consumidor", "t14-audit", "--ate-mudanca", "--confirmar", "--limite-s", "5")
		chamadasAcompanhar++
		retRel := time.Now().UTC()
		coletarConf(regAntes, "revisao")
		var respAcomp2 central.RespostaAcompanhamento
		if err := json.Unmarshal(outAcomp2, &respAcomp2); err != nil {
			t.Fatalf("onda acompanhar (revisao) JSON inválido: %v (%s)", err, trechoLog(outAcomp2))
		}
		recebidosCLI = append(recebidosCLI, respAcomp2.Eventos...)
		achouRel := false
		for _, ev := range respAcomp2.Eventos {
			if ev.Tipo == central.TipoEventoRelatorioEntregue && ev.US == u.Chave() {
				achouRel = true
				if ev.AcaoPossivel != central.AcaoExecutarTransicao {
					t.Fatalf("B7 cand: relatorio_entregue sem executar_transicao: %+v", ev)
				}
			}
		}
		if !achouRel {
			t.Fatalf("B7 cand: relatorio_entregue de %s não entregue: %+v", u.Chave(), respAcomp2.Eventos)
		}
		latCandMS = append(latCandMS, retRel.Sub(tInjRel).Milliseconds())
		confAgora := proxy.confirmacoes()
		if len(confAgora) <= regAntes {
			t.Fatalf("B7: confirmação de cursor não ocorreu dentro de onda acompanhar (antes=%d depois=%d)", regAntes, len(confAgora))
		}
		registrarLatenciaConfirmacao(respAcomp2.Eventos, regAntes)

		// Transição de saída: identidade derivada do sucessor conferido e parecer do relatório real.
		strPtr := func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		}
		modRev := strPtr(suc.Execucao.ModeloObservado)
		famRev := strPtr(suc.Execucao.FamiliaObservada)
		if famRev == "" {
			famRev = strPtr(suc.Execucao.FamiliaEsperada)
		}
		if modRev == "" || famRev == "" {
			t.Fatalf("B7 cand sucessor sem identidade conferida: %+v", suc.Execucao)
		}
		outTrSaida := cliCand.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "transicao", u.Chave(),
			"--onda", fmt.Sprint(ondaCand.ID), "--onda-nome", ondaCand.Nome, "--rodada", "1", "--origem", "revisao",
			"--pr", pr, "--sha", sha40A, "--versao", "1", "--relatorio", relRev,
			"--reserva", fmt.Sprint(suc.ReservaID), "--geracao", fmt.Sprint(suc.ReservaGeracao),
			"--agente-produtor", agRev, "--pane-produtor", suc.PaneID,
			"--modelo-produtor", modRev, "--familia-produtor", famRev,
			"--executor-familia", cImplCand.Escolhido.Familia, "--repo", ferrCand.repoDir, "--worktree", wt,
			"--branch", fmt.Sprintf("TG-%d", u.Ref), "--base", "main", "--workspace", "ws-t14",
			"--validador-relatorio", ferrCand.validador, "--herdr-workers", ferrCand.workers)
		var trSaida despacho.ResultadoTransicaoLocal
		if err := json.Unmarshal(outTrSaida, &trSaida); err != nil {
			t.Fatalf("transicao de saida JSON inválido: %v (%s)", err, trechoLog(outTrSaida))
		}
		if trSaida.AprovacaoPR == nil || (trSaida.EstadoFinal != central.TransicaoAguardandoMergeHumano && trSaida.EstadoFinal != central.TransicaoConcluida) {
			t.Fatalf("B7 cand transicao de saida %s falhou: %+v", u.Chave(), trSaida)
		}
		if !trSaida.ReservaLiberada {
			t.Fatalf("B7 cand transicao de saida %s não liberou reserva produtora: %+v", u.Chave(), trSaida)
		}
		cliCand.rodarOK(t, "revisao", u.Chave(), "--output", "json", "us", "status", u.Chave(), "done")
	}

	// Consome e confirma qualquer evento restante (ex.: dependencia_satisfeita emitida ao concluir 201).
	for i := 0; i < 8; i++ {
		r, err := stCand.ConsultarAcompanhamento(ctxCand, &coordCand, central.PedidoConsultaAcompanhamento{
			Consumidor: "t14-audit", OndaID: ondaCand.ID, SomenteLeituraPura: true, Limite: 100,
		})
		if err != nil {
			t.Fatalf("consulta eventos pendentes: %v", err)
		}
		if len(r.Eventos) == 0 {
			break
		}
		regExtra := len(proxy.confirmacoes())
		outExtra := cliCand.rodarOK(t, "espera", "", "--output", "json", "onda", "acompanhar", fmt.Sprint(ondaCand.ID),
			"--consumidor", "t14-audit", "--ate-mudanca", "--confirmar", "--limite-s", "5")
		chamadasAcompanhar++
		coletarConf(regExtra, "espera")
		var respExtra central.RespostaAcompanhamento
		if err := json.Unmarshal(outExtra, &respExtra); err != nil {
			t.Fatalf("onda acompanhar (dreno) JSON inválido: %v (%s)", err, trechoLog(outExtra))
		}
		recebidosCLI = append(recebidosCLI, respExtra.Eventos...)
		registrarLatenciaConfirmacao(respExtra.Eventos, regExtra)
	}

	// Verificação final do estado real no servidor candidato (inspeção fora do transcript).
	verificarOndaT14(envCand, binV19, ondaCand.ID, ussCand)
	verificarAprovacoesT14(envCand, binV19, ondaCand.ID)

	// Auditoria independente de eventos (multiconjunto esperado do cenário: 3 pendências,
	// 3 relatórios entregues de revisão e 1 dependência satisfeita de orq/203).
	fonte, err := stCand.ConsultarAcompanhamento(ctxCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-fonte-independente", OndaID: ondaCand.ID, SomenteLeituraPura: true, Limite: 200,
	})
	if err != nil {
		t.Fatalf("fonte independente: %v", err)
	}
	esperados := []eventoEsperadoT14{
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/201"},
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/202"},
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/203"},
		{Tipo: central.TipoEventoDependenciaSatisfeita, US: "orq/203"},
	}
	for idx, u := range ussCand {
		esperados = append(esperados, eventoEsperadoT14{
			Tipo: central.TipoEventoRelatorioEntregue, US: u.Chave(), Veredito: "aprovada",
			PR: prDe(idx), SHA: sha40A,
		})
	}
	rAudit, err := stCand.ConsultarAcompanhamento(ctxCand, &coordCand, central.PedidoConsultaAcompanhamento{
		Consumidor: "t14-audit", OndaID: ondaCand.ID, SomenteLeituraPura: true, Limite: 200,
	})
	if err != nil {
		t.Fatalf("auditoria cursor: %v", err)
	}
	if rAudit.CursorConfirmado < rAudit.MaxSeqAtual || len(rAudit.Eventos) != 0 {
		t.Fatalf("B7 cursor pós-confirmação divergente: cursor=%d max=%d pendentes=%d", rAudit.CursorConfirmado, rAudit.MaxSeqAtual, len(rAudit.Eventos))
	}
	// B7 (R6): audita os EventoUID efetivamente recebidos na saída JSON da CLI contra a fonte
	// independente na Store, o cursor confirmado e as expectativas independentes (sem perda,
	// sem duplicação e sem troca de UID).
	produzidos := fonte.Eventos
	if len(produzidos) < len(esperados) {
		t.Fatalf("B7 esperava ao menos %d eventos produzidos, veio %d", len(esperados), len(produzidos))
	}
	if err := auditarEventosRecebidosT14(esperados, produzidos, recebidosCLI, rAudit.CursorConfirmado); err != nil {
		t.Fatalf("B7 auditoria de eventos recebidos/confirmados falhou: %v", err)
	}
	eventosAuditados := len(recebidosCLI)
	eventosPerdidos := 0

	// Custo real da confirmação dentro da CLI (proxy HTTP) + contagem de chamadas de acompanhamento.
	confs := proxy.confirmacoes()
	if len(confs) == 0 {
		t.Fatalf("B7: nenhuma confirmação de cursor observada dentro das chamadas CLI")
	}
	if len(confs) != chamadasAcompanhar {
		t.Fatalf("B7: esperava 1 confirmação por onda acompanhar (%d), observei %d", chamadasAcompanhar, len(confs))
	}
	var somaConf time.Duration
	var maxConf time.Duration
	var somasUS []string
	for _, c := range confs {
		somaConf += c.Duracao
		if c.Duracao > maxConf {
			maxConf = c.Duracao
		}
		somasUS = append(somasUS, fmt.Sprintf("%dµs", c.Duracao.Microseconds()))
	}
	_ = primeiraConfirmacao

	// Importa transcript e consulta consumo/qualidade no próprio servidor candidato.
	arqTransCand := filepath.Join(t.TempDir(), "transcript-cand.jsonl")
	if err := os.WriteFile(arqTransCand, cliCand.buf.Bytes(), 0o600); err != nil {
		t.Fatalf("gravar transcript cand: %v", err)
	}
	relCand := rodarConsumoT14(envCand, binV19, ondaCand.ID, arqTransCand)
	if relCand.Resumo.Qualidade.RevisoesExigidas != 3 || relCand.Resumo.Qualidade.RevisoesRealizadas != 3 ||
		relCand.Resumo.Qualidade.RevisoesIndependentes != 3 || !relCand.Resumo.Qualidade.QualidadeCompletaVerificav {
		t.Fatalf("B7 qualidade candidata não comprovada no próprio servidor: %+v", relCand.Resumo.Qualidade)
	}
	if relCand.Resumo.Tokens.Entrada != nil || relCand.Resumo.Tokens.Saida != nil {
		t.Fatalf("tokens não devem ser fabricados sem LLM real: %+v", relCand.Resumo.Tokens)
	}

	// Diário externo candidato: nenhuma falha, mínimo independente por serviço/US e por operação/comando.
	diarioCand, err := auditarDiarioT14(ferrCand.diarioPath, map[string]int{
		"herdr": 4, "forja": 1, "git": 1, "seletor": 2, "validador": 3,
	}, refsUS, regrasOperacaoT14()...)
	if err != nil {
		t.Fatalf("B7 diário externo candidato rejeitado: %v", err)
	}

	// Comparador oficial (sem forçar cobertura/qualidade).
	recRef := central.RecorteDeRelatorio(refLabel, "onda", relRef)
	recCand := central.RecorteDeRelatorio("cand-binario-v19-real", "onda", relCand)
	if len(recRef.US) != 3 || len(recCand.US) != 3 || !igualConjunto(recRef.US, recCand.US) {
		t.Fatalf("B7 conjunto de US divergente: ref=%v cand=%v", recRef.US, recCand.US)
	}
	if !igualConjunto(recRef.Fases, recCand.Fases) {
		t.Fatalf("B7 fases divergentes: ref=%v cand=%v", recRef.Fases, recCand.Fases)
	}
	comp := central.CompararConsumo(recCand, recRef, relCand.Resumo, relRef.Resumo)
	if !comp.RecorteEquivalente {
		t.Fatalf("B7 recorte equivalente esperado, motivos=%v ref=%+v cand=%+v", comp.MotivosIncompatibilidad, recRef, recCand)
	}
	var indResumo []string
	for _, ind := range comp.Indicadores {
		indResumo = append(indResumo, fmt.Sprintf("%s(status=%s,var=%.2f%%)", ind.Indicador, ind.Status, derefFloat(ind.VariacaoPct)))
	}
	p50Ref, maxRef := p50MaxT14(latRefMS)
	p50Cand, maxCand := p50MaxT14(latCandMS)
	p50Conf, maxConfEv := p50MaxT14(latEventoConfMS)
	var confFases []string
	for _, fase := range []string{"despacho", "espera", "revisao"} {
		if d, ok := confPorFase[fase]; ok {
			confFases = append(confFases, fmt.Sprintf("%s=%dµs", fase, d.Microseconds()))
		}
	}
	quebra := func(qs []central.QuebraConsumo) string {
		var out []string
		for _, q := range qs {
			out = append(out, fmt.Sprintf("%s:inv=%d,chars=%d,dur=%dms", q.Chave, q.InvocacoesCoordenador, int64Val(q.CharsRespostaTotal), int64Val(q.DuracaoTotalMS)))
		}
		return strings.Join(out, ";")
	}
	t.Logf("T14 R6 (%s vs cand-v19): comparador_oficial=%s | indicadores=%v | invocacoes ref=%d cand=%d | chars ref=%d cand=%d | tempo_ms ref=%d cand=%d | ack_cli_n=%d soma_ack_cli=%dµs max_ack_cli=%dµs ack_lista=%v ack_fases=%s | us_ref=%v us_cand=%v | qualidade_ref=%d/%d/%d qualidade_cand=%d/%d/%d | eventos_auditados=%d/%d perdidos=%d | controles_neg=%d | lat_ref_ms=%v p50=%d max=%d | lat_cand_ms=%v p50=%d max=%d | lat_evento_confirmacao_ms=%v p50=%d max=%d | fases_ref=%s | fases_cand=%s | diario_ref=%s | diario_cand=%s",
		refLabel, comp.Status, indResumo,
		relRef.Resumo.InvocacoesCoordenador, relCand.Resumo.InvocacoesCoordenador,
		int64Val(relRef.Resumo.CharsRespostaTotal), int64Val(relCand.Resumo.CharsRespostaTotal),
		int64Val(relRef.Resumo.TempoOcupadoMS), int64Val(relCand.Resumo.TempoOcupadoMS),
		len(confs), somaConf.Microseconds(), maxConf.Microseconds(), somasUS, strings.Join(confFases, ","),
		recRef.US, recCand.US,
		relRef.Resumo.Qualidade.RevisoesExigidas, relRef.Resumo.Qualidade.RevisoesRealizadas, relRef.Resumo.Qualidade.RevisoesIndependentes,
		relCand.Resumo.Qualidade.RevisoesExigidas, relCand.Resumo.Qualidade.RevisoesRealizadas, relCand.Resumo.Qualidade.RevisoesIndependentes,
		eventosAuditados, len(esperados), eventosPerdidos, controlesNeg,
		latRefMS, p50Ref, maxRef,
		latCandMS, p50Cand, maxCand,
		latEventoConfMS, p50Conf, maxConfEv,
		quebra(relRef.PorFase), quebra(relCand.PorFase),
		resumoDiarioT14(diarioRef), resumoDiarioT14(diarioCand))
}

func igualConjunto(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	ca := append([]string(nil), a...)
	cb := append([]string(nil), b...)
	sort.Strings(ca)
	sort.Strings(cb)
	for i := range ca {
		if ca[i] != cb[i] {
			return false
		}
	}
	return true
}

func int64Val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefFloat(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
