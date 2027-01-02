package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	orqrt "github.com/BasisTI/orq/internal/runtime"
)

// --- Fake store em memória ---

type storeFake struct {
	mu      sync.Mutex
	workers map[string]central.WorkerSessao
	offline bool
	calls   int
}

func novoStoreFake() *storeFake {
	return &storeFake{workers: map[string]central.WorkerSessao{}}
}

func (s *storeFake) RegistrarWorker(_ context.Context, r central.WorkerRegistro) (central.WorkerSessao, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.offline {
		return central.WorkerSessao{}, errors.New("central offline")
	}
	w := central.WorkerSessao{
		ID:           int64(len(s.workers) + 1),
		OndaID:       r.OndaID,
		Nome:         r.Nome,
		Backend:      r.Backend,
		IDNativo:     r.IDNativo,
		CoreID:       r.CoreID,
		CanalRuntime: r.CanalRuntime,
		Sessao:       r.Sessao,
		Estado:       r.Estado,
		Ativo:        true,
		Harness:      r.Harness,
		Modelo:       r.Modelo,
		Esforco:      r.Esforco,
		Papel:        r.Papel,
		Alias:        r.Alias,
		Familia:      r.Familia,
		US:           r.US,
		Rodada:       r.Rodada,
		Rotulo:       r.Rotulo,
		Tab:          r.Tab,
		Cwd:          r.Cwd,
		IniciadoEm:   r.IniciadoEm,
		AtualizadoEm: r.IniciadoEm,
	}
	s.workers[r.Nome] = w
	return w, nil
}

func (s *storeFake) AtualizarWorker(_ context.Context, u central.WorkerAtualizacao) (central.WorkerSessao, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.offline {
		return central.WorkerSessao{}, errors.New("central offline")
	}
	w, ok := s.workers[u.Nome]
	if !ok {
		return central.WorkerSessao{}, errors.New("nao_encontrado")
	}
	if u.Estado != "" {
		w.Estado = u.Estado
	}
	if u.Sessao != "" {
		w.Sessao = u.Sessao
	}
	if u.Rotulo != "" {
		w.Rotulo = u.Rotulo
	}
	if u.UltimoEnvioEm != "" {
		w.UltimoEnvioEm = u.UltimoEnvioEm
	}
	if u.LimparOcioso || (u.Estado != "" && u.Estado != "idle") {
		w.OciosoDesde = ""
	} else if u.OciosoDesde != "" && w.OciosoDesde == "" {
		w.OciosoDesde = u.OciosoDesde
	}
	if u.Ativo != nil {
		w.Ativo = *u.Ativo
	}
	if u.EncerradoEm != "" {
		w.EncerradoEm = u.EncerradoEm
	}
	if u.DuracaoMs > 0 {
		w.DuracaoMs = u.DuracaoMs
	}
	if u.AtualizadoEm != "" {
		w.AtualizadoEm = u.AtualizadoEm
	}
	s.workers[u.Nome] = w
	return w, nil
}

func (s *storeFake) ConsultarWorkerAtivo(_ context.Context, f central.FiltroWorkerAtivo) (*central.WorkerSessao, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.offline {
		return nil, errors.New("central offline")
	}
	w, ok := s.workers[f.Nome]
	if !ok || !w.Ativo {
		return nil, nil
	}
	if f.OndaID > 0 && w.OndaID != f.OndaID {
		return nil, nil
	}
	copia := w
	return &copia, nil
}

func (s *storeFake) ListarWorkersAtivos(_ context.Context, f central.FiltroWorkers) ([]central.WorkerSessao, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.offline {
		return nil, errors.New("central offline")
	}
	var out []central.WorkerSessao
	for _, w := range s.workers {
		if !w.Ativo {
			continue
		}
		if f.OndaID > 0 && w.OndaID != f.OndaID {
			continue
		}
		if f.Backend != "" && w.Backend != f.Backend {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

// --- Fake servidor JSON-RPC do hc (em memória sobre io.Pipe) ---

type hcFakeServer struct {
	mu           sync.Mutex
	coreID       string
	version      string
	terminals    map[string]map[string]any
	sendCount    atomic.Int32
	sendMode     string // ok | timeout_working | timeout_idle | blocked
	readText     string
	readIncomp   bool
	readWhy      string
	keysReceived [][]string
	interrupted  atomic.Int32
}

func novoHCFake() *hcFakeServer {
	return &hcFakeServer{
		coreID:    "core-fake-1",
		version:   "0.1.23",
		terminals: map[string]map[string]any{},
		sendMode:  "ok",
		readText:  "tela visivel hc",
	}
}

func (f *hcFakeServer) conectar(ctx context.Context) (*orqrt.ConexaoRPC, error) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	go func() {
		defer s2cW.Close()
		defer c2sR.Close()
		sc := bufio.NewScanner(c2sR)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			res, rpcErr := f.handle(req.Method, req.Params)
			resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				resp["result"] = res
			}
			b, _ := json.Marshal(resp)
			_, _ = s2cW.Write(append(b, '\n'))
		}
	}()

	return orqrt.NovaConexaoRPC(c2sW, s2cR, func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	}), nil
}

func (f *hcFakeServer) findLocked(ref string) (string, map[string]any, bool) {
	if t, ok := f.terminals[ref]; ok {
		return ref, t, true
	}
	for addr, t := range f.terminals {
		if n, _ := t["name"].(string); n == ref {
			return addr, t, true
		}
	}
	return "", nil, false
}

func (f *hcFakeServer) handle(method string, raw json.RawMessage) (any, map[string]any) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)

	f.mu.Lock()
	defer f.mu.Unlock()

	switch method {
	case "hello":
		return map[string]any{
			"core":    map[string]any{"id": f.coreID, "name": "local"},
			"version": f.version,
		}, nil
	case "server.status":
		return map[string]any{
			"core":    map[string]any{"id": f.coreID, "name": "local"},
			"version": f.version,
			"pid":     1234,
		}, nil
	case "terminal.run":
		addr := "t1"
		if len(f.terminals) > 0 {
			addr = "t" + string(rune('1'+len(f.terminals)))
		}
		name, _ := p["name"].(string)
		labels, _ := p["labels"].(map[string]any)
		t := map[string]any{
			"address":    addr,
			"name":       name,
			"pid":        int64(4242),
			"created_ms": time.Now().UnixMilli(),
			"state":      "live",
			"status":     map[string]any{"state": "idle"},
			"reported":   true,
			"labels":     labels,
		}
		f.terminals[addr] = t
		return t, nil
	case "terminal.get":
		ref, _ := p["terminal"].(string)
		_, t, ok := f.findLocked(ref)
		if !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		return t, nil
	case "terminal.list":
		list := make([]any, 0, len(f.terminals))
		for _, t := range f.terminals {
			list = append(list, t)
		}
		return map[string]any{"terminals": list}, nil
	case "terminal.send":
		f.sendCount.Add(1)
		ref, _ := p["terminal"].(string)
		_, t, ok := f.findLocked(ref)
		if !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		switch f.sendMode {
		case "blocked":
			return nil, map[string]any{"code": -32009, "message": "blocked"}
		case "timeout_working":
			t["status"] = map[string]any{"state": "working"}
			return nil, map[string]any{"code": -32002, "message": "timeout waiting for turn"}
		case "timeout_idle":
			t["status"] = map[string]any{"state": "idle"}
			return nil, map[string]any{"code": -32002, "message": "timeout waiting for turn"}
		default:
			t["status"] = map[string]any{"state": "working"}
			return map[string]any{"ok": true}, nil
		}
	case "terminal.keys":
		ref, _ := p["terminal"].(string)
		if _, _, ok := f.findLocked(ref); !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		var ks []string
		if rawK, ok := p["keys"].([]any); ok {
			for _, it := range rawK {
				if s, ok := it.(string); ok {
					ks = append(ks, s)
				}
			}
		}
		f.keysReceived = append(f.keysReceived, ks)
		return map[string]any{"ok": true}, nil
	case "terminal.interrupt":
		ref, _ := p["terminal"].(string)
		if _, _, ok := f.findLocked(ref); !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		f.interrupted.Add(1)
		return map[string]any{"ok": true}, nil
	case "terminal.read":
		ref, _ := p["terminal"].(string)
		if _, _, ok := f.findLocked(ref); !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		return map[string]any{
			"text":       f.readText,
			"incomplete": f.readIncomp,
			"why":        f.readWhy,
		}, nil
	case "terminal.label":
		ref, _ := p["terminal"].(string)
		_, t, ok := f.findLocked(ref)
		if !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		lbls, _ := t["labels"].(map[string]any)
		if lbls == nil {
			lbls = map[string]any{}
		}
		if novos, ok := p["labels"].(map[string]any); ok {
			for k, v := range novos {
				lbls[k] = v
			}
		}
		t["labels"] = lbls
		return map[string]any{"ok": true}, nil
	case "terminal.kill":
		ref, _ := p["terminal"].(string)
		_, t, ok := f.findLocked(ref)
		if !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		t["state"] = "finished"
		t["reason"] = "exited"
		return map[string]any{"ok": true}, nil
	case "terminal.rm":
		ref, _ := p["terminal"].(string)
		addr, _, ok := f.findLocked(ref)
		if !ok {
			return nil, map[string]any{"code": -32001, "message": "not_found"}
		}
		delete(f.terminals, addr)
		return map[string]any{"ok": true}, nil
	default:
		return nil, map[string]any{"code": -32601, "message": "method not found"}
	}
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// --- Testes ---

func TestGuardasHarness(t *testing.T) {
	if err := ValidarGuardasHarness("agy", []string{"--settings", "/tmp/x"}); err == nil {
		t.Fatal("esperava rejeição de --settings no agy")
	}
	if err := ValidarGuardasHarness("agy", []string{"--settings=/tmp/x"}); err == nil {
		t.Fatal("esperava rejeição de --settings=... no agy")
	}
	if err := ValidarGuardasHarness("agy", []string{"--dangerously-skip-permissions"}); err == nil {
		t.Fatal("esperava rejeição de --dangerously-skip-permissions no agy")
	}
	if err := ValidarGuardasHarness("agy", []string{"--model", "gemini-4"}); err != nil {
		t.Fatalf("agy com args válidos não deveria falhar: %+v", err)
	}
	if err := ValidarGuardasHarness("codex", []string{"--model", "gpt-6"}); err == nil {
		t.Fatal("esperava exigência de --no-daemon no codex")
	}
	if err := ValidarGuardasHarness("codex", []string{"--no-daemon", "--model", "gpt-6"}); err != nil {
		t.Fatalf("codex com --no-daemon não deveria falhar: %+v", err)
	}
}

func TestResolucaoOpcaoCPrecedenciaEFalhaFechada(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "orquestrador.toml")
	if err := os.WriteFile(cfgPath, []byte("[ambientes.local]\nruntime = \"herdr\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := novoStoreFake()
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		Nome:     "w-central",
		Backend:  BackendHC,
		IDNativo: "t9",
	})

	// 1. --backend vence tudo.
	r, e := ResolverBackend(context.Background(), PedidoResolucao{
		FlagBackend: "herdr",
		Env:         envMap(map[string]string{"ORQ_BACKEND": "hc", "HC_TERMINAL_ID": "t1"}),
		Store:       st,
		NomeAlvo:    "w-central",
		ConfigPath:  cfgPath,
	})
	if e != nil || r.Backend != BackendHerdr || r.Origem != OrigemFlag {
		t.Fatalf("passo 1 falhou: r=%+v e=%+v", r, e)
	}

	// 2. ORQ_BACKEND vence env vars de terminal.
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env:        envMap(map[string]string{"ORQ_BACKEND": "hc", "HERDR_ENV": "1"}),
		ConfigPath: cfgPath,
	})
	if e != nil || r.Backend != BackendHC || r.Origem != OrigemEnvOrqBackend {
		t.Fatalf("passo 2 falhou: r=%+v e=%+v", r, e)
	}

	// 3a. HC_TERMINAL_ID vence HERDR_ENV=1.
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env: envMap(map[string]string{"HC_TERMINAL_ID": "t1", "HERDR_ENV": "1"}),
	})
	if e != nil || r.Backend != BackendHC || r.Origem != OrigemEnvHCTerminalID || !r.DoAmbienteTerm {
		t.Fatalf("passo 3a falhou: r=%+v e=%+v", r, e)
	}

	// 3b. HERDR_ENV=1 -> herdr.
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env: envMap(map[string]string{"HERDR_ENV": "1"}),
	})
	if e != nil || r.Backend != BackendHerdr || r.Origem != OrigemEnvHerdrEnv || !r.DoAmbienteTerm {
		t.Fatalf("passo 3b falhou: r=%+v e=%+v", r, e)
	}

	// 4. Sem env var de terminal -> consulta Central.
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env:        envMap(map[string]string{}),
		Store:      st,
		NomeAlvo:   "w-central",
		ConfigPath: cfgPath,
	})
	if e != nil || r.Backend != BackendHC || r.Origem != OrigemCentral || r.RegistroAtivo == nil {
		t.Fatalf("passo 4 falhou: r=%+v e=%+v", r, e)
	}

	// 5. Sem env var e sem registro na Central -> config/orquestrador.toml.
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env:        envMap(map[string]string{}),
		Store:      st,
		NomeAlvo:   "inexistente",
		ConfigPath: cfgPath,
	})
	if e != nil || r.Backend != BackendHerdr || r.Origem != OrigemConfig {
		t.Fatalf("passo 5 falhou: r=%+v e=%+v", r, e)
	}

	// 6. Sem nada -> falha fechada backend_indefinido (nunca infere pelo PATH).
	r, e = ResolverBackend(context.Background(), PedidoResolucao{
		Env:     envMap(map[string]string{"PATH": "/usr/bin:/bin"}),
		WorkDir: t.TempDir(),
	})
	if e == nil || e.Codigo != "backend_indefinido" {
		t.Fatalf("passo 6 deveria falhar fechado com backend_indefinido: r=%+v e=%+v", r, e)
	}
}

func TestCicloCompletoHCEDegradacaoHeadless(t *testing.T) {
	fake := novoHCFake()
	st := novoStoreFake()
	hcAdapter := &BackendHCAdapter{
		Core:               &orqrt.HerdrCore{Conectar: fake.conectar},
		HerdrAppDisponivel: func(context.Context) bool { return false },
	}
	svc := &Servico{
		Env:      envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Store:    st,
		Backends: map[string]Backend{BackendHC: hcAdapter},
	}

	// Abrir com --tab sem herdr-app (sem --exigir-layout): ok=true, layout_aplicado=false + aviso.
	resAbrir := svc.Abrir(context.Background(), "", OpcoesAbrir{
		Nome:    "tg-192_exec",
		Harness: "codex",
		Modelo:  "gpt-6.1-sol",
		Esforco: "medium",
		Papel:   "implementacao",
		US:      "TG-192",
		Rodada:  1,
		Onda:    528,
		Tab:     "workers",
		Args:    []string{"--no-daemon"},
	})
	if resAbrir.ExitCode != ExitOK || !resAbrir.Envelope.OK || resAbrir.Envelope.Sinal != "iniciado" {
		t.Fatalf("abrir headless falhou: %+v", resAbrir)
	}
	if resAbrir.Envelope.Dados["layout_aplicado"] != false {
		t.Fatalf("esperava layout_aplicado=false, veio %v", resAbrir.Envelope.Dados["layout_aplicado"])
	}
	if len(resAbrir.Envelope.Avisos) == 0 {
		t.Fatalf("esperava aviso de degradação headless")
	}
	if resAbrir.Envelope.Worker == nil || resAbrir.Envelope.Worker.Modelo != "gpt-6.1-sol" || resAbrir.Envelope.Worker.IniciadoEm == "" {
		t.Fatalf("metadados de observabilidade ausentes: %+v", resAbrir.Envelope.Worker)
	}

	// Abrir com --exigir-layout sem herdr-app -> falha (exit 1).
	resExigir := svc.Abrir(context.Background(), "", OpcoesAbrir{
		Nome:         "tg-192_exigir",
		Harness:      "claude",
		Tab:          "workers",
		ExigirLayout: true,
	})
	if resExigir.ExitCode != ExitErroBackend || resExigir.Envelope.OK {
		t.Fatalf("esperava falha com --exigir-layout sem herdr-app: %+v", resExigir)
	}

	// Capacidades em modo headless.
	resCap := svc.Capacidades(context.Background(), "", 0)
	if resCap.ExitCode != ExitOK || resCap.Envelope.Dados["layout_visual"] != false || resCap.Envelope.Dados["garantia_sessao"] != false {
		t.Fatalf("capacidades inesperadas: %+v", resCap)
	}

	// Enviar com --sessao -> nao_suportado (exit 6).
	resSess := svc.Enviar(context.Background(), "", 528, "tg-192_exec", OpcoesEnviar{
		Texto:  "oi",
		Sessao: "conv-1",
	})
	if resSess.ExitCode != ExitNaoSuportado || resSess.Envelope.Sinal != "nao_suportado" {
		t.Fatalf("esperava exit 6 nao_suportado com --sessao: %+v", resSess)
	}

	// Enviar normal -> entregue (exit 0).
	resEnv := svc.Enviar(context.Background(), "", 528, "tg-192_exec", OpcoesEnviar{Texto: "executa"})
	if resEnv.ExitCode != ExitOK || resEnv.Envelope.Sinal != "entregue" {
		t.Fatalf("enviar falhou: %+v", resEnv)
	}

	// Timeout com confirmação working -> entregue_timeout (exit 0), sem reenvio!
	antes := fake.sendCount.Load()
	fake.sendMode = "timeout_working"
	resTO := svc.Enviar(context.Background(), "", 528, "tg-192_exec", OpcoesEnviar{Texto: "segundo"})
	if resTO.ExitCode != ExitOK || resTO.Envelope.Sinal != "entregue_timeout" || resTO.Envelope.Dados["confirmado_working"] != true {
		t.Fatalf("esperava entregue_timeout com confirmado_working: %+v", resTO)
	}
	if fake.sendCount.Load()-antes != 1 {
		t.Fatalf("nunca deveria reenviar em timeout; envios=%d", fake.sendCount.Load()-antes)
	}

	// Timeout sem confirmação working -> nao_confirmado (exit 5), sem reenvio!
	antes = fake.sendCount.Load()
	fake.sendMode = "timeout_idle"
	resNC := svc.Enviar(context.Background(), "", 528, "tg-192_exec", OpcoesEnviar{Texto: "terceiro"})
	if resNC.ExitCode != ExitNaoConfirmado || resNC.Envelope.Sinal != "nao_confirmado" {
		t.Fatalf("esperava exit 5 nao_confirmado: %+v", resNC)
	}
	if fake.sendCount.Load()-antes != 1 {
		t.Fatalf("nunca deveria reenviar em timeout; envios=%d", fake.sendCount.Load()-antes)
	}

	// Recusa em blocked (exit 4).
	fake.mu.Lock()
	fake.terminals["t1"]["status"] = map[string]any{"state": "blocked"}
	fake.mu.Unlock()
	resBlk := svc.Enviar(context.Background(), "", 528, "tg-192_exec", OpcoesEnviar{Texto: "bloqueado"})
	if resBlk.ExitCode != ExitRecusado || resBlk.Envelope.Sinal != "recusado_bloqueado" {
		t.Fatalf("esperava exit 4 recusado_bloqueado: %+v", resBlk)
	}

	// Fechar sem --forcar enquanto blocked -> recusado_ativo (exit 4).
	resFechRec := svc.Fechar(context.Background(), "", 528, "tg-192_exec", false)
	if resFechRec.ExitCode != ExitRecusado || resFechRec.Envelope.Sinal != "recusado_ativo" {
		t.Fatalf("esperava exit 4 recusado_ativo: %+v", resFechRec)
	}

	// Ler recente enquanto blocked -> propaga incompleto + motivo_incompleto.
	resLer := svc.Ler(context.Background(), "", 528, "tg-192_exec", OpcoesLer{Fonte: "recente", Linhas: 50})
	if resLer.ExitCode != ExitOK || resLer.Envelope.Dados["incompleto"] != true || resLer.Envelope.Dados["motivo_incompleto"] != EstadoBlocked {
		t.Fatalf("ler recente em blocked deveria marcar incompleto: %+v", resLer)
	}

	// Tecla ctrl+c -> chama terminal.interrupt.
	resTecla := svc.Tecla(context.Background(), "", 528, "tg-192_exec", []string{"C-c"}, 5*time.Second)
	if resTecla.ExitCode != ExitOK || fake.interrupted.Load() != 1 {
		t.Fatalf("tecla ctrl+c falhou: res=%+v interrupted=%d", resTecla, fake.interrupted.Load())
	}

	// Renomear com --rotulo e --label.
	resRen := svc.Renomear(context.Background(), "", 528, "tg-192_exec", OpcoesRenomear{
		Rotulo: "Executor R1",
		Labels: map[string]string{"fase": "impl"},
	})
	if resRen.ExitCode != ExitOK {
		t.Fatalf("renomear falhou: %+v", resRen)
	}

	// Listar.
	resList := svc.Listar(context.Background(), "", 528)
	if resList.ExitCode != ExitOK {
		t.Fatalf("listar falhou: %+v", resList)
	}

	// Fechar com --forcar -> ok (exit 0) e grava encerrado_em.
	resFech := svc.Fechar(context.Background(), "", 528, "tg-192_exec", true)
	if resFech.ExitCode != ExitOK || resFech.Envelope.Dados["encerrado_em"] == "" {
		t.Fatalf("fechar --forcar falhou: %+v", resFech)
	}

	// Serialização em uma única linha JSON.
	var buf bytes.Buffer
	if err := resFech.Envelope.EscreverJSON(&buf); err != nil {
		t.Fatal(err)
	}
	linhas := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(linhas) != 1 {
		t.Fatalf("esperava saída JSON em exatamente 1 linha, obteve %d", len(linhas))
	}
}

func TestFallbackCentralEmSumiuECaminhoQuenteOffline(t *testing.T) {
	hcFake := novoHCFake()
	// Cria worker somente no hcFake.
	hcFake.terminals["t7"] = map[string]any{
		"address":  "t7",
		"name":     "w-hibrido",
		"state":    "live",
		"status":   map[string]any{"state": "idle"},
		"reported": true,
	}

	// Cria fake CLI do herdr que sempre retorna not_found para w-hibrido.
	dir := t.TempDir()
	herdrBin := filepath.Join(dir, "herdr")
	script := `#!/bin/sh
if [ "$1" = "agent" ] && [ "$2" = "get" ]; then
  echo '{"error":{"code":"agent_not_found","message":"not found"}}'
  exit 1
fi
echo '{"result":{}}'
`
	if err := os.WriteFile(herdrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st := novoStoreFake()
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		Nome:         "w-hibrido",
		Backend:      BackendHC,
		IDNativo:     "t7",
		CoreID:       hcFake.coreID,
		CanalRuntime: CanalPadraoHC,
		Modelo:       "gpt-6.1-sol",
	})

	svc := &Servico{
		Env:   envMap(map[string]string{"HERDR_ENV": "1", "ORQ_HERDR_BIN": herdrBin}),
		Store: st,
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Conectar: hcFake.conectar}},
			BackendHerdr: &BackendHerdrAdapter{
				Ferramentas: enriquecer.Ferramentas{Env: envMap(map[string]string{"ORQ_HERDR_BIN": herdrBin})},
			},
		},
	}

	// Chamador está em HERDR_ENV=1, mas worker só existe no hc -> fallback guiado pela Central!
	res := svc.Estado(context.Background(), "", 0, "w-hibrido", false)
	if res.ExitCode != ExitOK || !res.Envelope.OK {
		t.Fatalf("fallback central falhou: %+v", res)
	}
	if res.Envelope.Backend != BackendHC || res.Envelope.BackendOrigem != OrigemCentralFallback {
		t.Fatalf("esperava backend=hc origem=central:fallback, veio %s / %s", res.Envelope.Backend, res.Envelope.BackendOrigem)
	}
	if len(res.Envelope.Avisos) == 0 {
		t.Fatalf("esperava aviso de redirecionamento em avisos")
	}

	// Caminho quente com Central offline: chamador em HC_TERMINAL_ID encontra direto no hc sem falhar!
	st.offline = true
	svcQuente := &Servico{
		Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Store: st,
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Conectar: hcFake.conectar}},
		},
	}
	resQuente := svcQuente.Estado(context.Background(), "", 0, "w-hibrido", false)
	if resQuente.ExitCode != ExitOK || !resQuente.Envelope.OK || resQuente.Envelope.BackendOrigem != OrigemEnvHCTerminalID {
		t.Fatalf("caminho quente deveria funcionar com Central offline: %+v", resQuente)
	}
}

func TestListarFilhosProc(t *testing.T) {
	proc := t.TempDir()
	criarProc := func(pid, ppid int, nome string) {
		d := filepath.Join(proc, strings.TrimSpace(filepath.Base(filepath.Join("/", string(rune('0'+pid))))))
		_ = d
	}
	_ = criarProc
	for _, p := range []struct {
		pid, ppid string
		nome      string
	}{
		{"100", "1", "zsh"},
		{"101", "100", "go test"},
		{"102", "101", "compile"},
		{"200", "1", "outro"},
	} {
		dir := filepath.Join(proc, p.pid)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := p.pid + " (" + p.nome + ") S " + p.ppid + " 0 0 0 0\n"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	filhos := listarFilhosProc(proc, 100)
	if len(filhos) != 2 || filhos[0].PID != 101 || filhos[1].PID != 102 {
		t.Fatalf("filhos inesperados: %+v", filhos)
	}
}

func TestB1_FallbackNaoAtuaEmTerminalDeOutroCoreOuNome(t *testing.T) {
	coreA := novoHCFake()
	coreA.coreID = "core-A"
	coreA.terminals["t1"] = map[string]any{
		"address":  "t1",
		"name":     "X",
		"state":    "live",
		"status":   map[string]any{"state": "idle"},
		"reported": true,
	}

	coreB := novoHCFake()
	coreB.coreID = "core-B"
	coreB.terminals["t1"] = map[string]any{
		"address":  "t1",
		"name":     "Y",
		"state":    "live",
		"status":   map[string]any{"state": "idle"},
		"reported": true,
	}

	st := novoStoreFake()
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		Nome:         "X",
		Backend:      BackendHC,
		IDNativo:     "t1",
		CoreID:       "core-A",
		CanalRuntime: "sess-A",
	})

	// Caso 1: conexão cai no core-B (onde t1 é Y), mas registro exige core-A / nome X.
	// Tanto fechar quanto enviar devem falhar com ExitSumiu sem tocar em Y.
	svcDesviado := &Servico{
		Env:   envMap(map[string]string{}),
		Store: st,
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{
				Core: &orqrt.HerdrCore{Conectar: coreB.conectar, Sessao: "sess-B"},
			},
		},
	}
	resFech := svcDesviado.Fechar(context.Background(), "", 0, "X", false)
	if resFech.ExitCode != ExitSumiu || resFech.Envelope.OK {
		t.Fatalf("fechar X em core-B deveria recusar com sumiu: %+v", resFech)
	}
	resEnv := svcDesviado.Enviar(context.Background(), "", 0, "X", OpcoesEnviar{Texto: "nao envie para Y"})
	if resEnv.ExitCode != ExitSumiu || resEnv.Envelope.OK {
		t.Fatalf("enviar X em core-B deveria recusar com sumiu: %+v", resEnv)
	}
	if _, existeY := coreB.terminals["t1"]; !existeY {
		t.Fatal("terminal Y em core-B foi removido indevidamente")
	}
	if coreB.sendCount.Load() != 0 {
		t.Fatalf("terminal Y em core-B recebeu %d envio(s) indevido(s)", coreB.sendCount.Load())
	}

	// Caso 2: ConectarSessao roteia pelo CanalRuntime gravado ("sess-A" -> coreA).
	// Agora fechar X atua exclusivamente em core-A e preserva Y em core-B.
	svcRoteado := &Servico{
		Env:   envMap(map[string]string{}),
		Store: st,
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{
				Core: &orqrt.HerdrCore{Sessao: "sess-B"},
				ConectarSessao: func(ctx context.Context, canal string) (*orqrt.ConexaoRPC, error) {
					if canal == "sess-A" {
						return coreA.conectar(ctx)
					}
					return coreB.conectar(ctx)
				},
			},
		},
	}
	resOK := svcRoteado.Fechar(context.Background(), "", 0, "X", false)
	if resOK.ExitCode != ExitOK || !resOK.Envelope.OK {
		t.Fatalf("fechar X roteado para sess-A deveria suceder: %+v", resOK)
	}
	if _, existeX := coreA.terminals["t1"]; existeX {
		t.Fatal("terminal X em core-A deveria ter sido removido")
	}
	if _, existeY := coreB.terminals["t1"]; !existeY {
		t.Fatal("terminal Y em core-B deveria continuar intacto")
	}
}

func TestS1_GuardasArgvDiretoHC(t *testing.T) {
	fake := novoHCFake()
	svc := &Servico{
		Env: envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Conectar: fake.conectar}},
		},
	}

	for _, caso := range []struct {
		nome string
		args []string
	}{
		{"codex-sem-no-daemon", []string{"codex"}},
		{"codex-path-sem-no-daemon", []string{"/usr/local/bin/codex", "--model", "gpt-6"}},
		{"agy-com-settings", []string{"agy", "--settings", "/tmp/x"}},
		{"agy-com-skip-perms", []string{"/usr/local/bin/agy", "--dangerously-skip-permissions"}},
	} {
		res := svc.Abrir(context.Background(), "", OpcoesAbrir{
			Nome: caso.nome,
			Args: caso.args,
		})
		if res.ExitCode != ExitUso || res.Envelope.OK {
			t.Fatalf("caso %s deveria falhar com exit 2 antes de abrir: %+v", caso.nome, res)
		}
	}
	if len(fake.terminals) != 0 {
		t.Fatalf("nenhum terminal deveria ter sido criado em falhas de guarda, criou %d", len(fake.terminals))
	}

	// Argv direto válido (codex --no-daemon) passa na guarda e cria terminal.
	resOK := svc.Abrir(context.Background(), "", OpcoesAbrir{
		Nome: "codex-ok",
		Args: []string{"codex", "--no-daemon"},
	})
	if resOK.ExitCode != ExitOK || !resOK.Envelope.OK {
		t.Fatalf("codex --no-daemon no argv direto deveria abrir: %+v", resOK)
	}
}

func TestS2_ExigirLayoutNaoDeixaTerminalOrfao(t *testing.T) {
	// 2a: herdr-app ausente -> recusa ANTES de chamar terminal.run.
	fake1 := novoHCFake()
	svc1 := &Servico{
		Env: envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{
				Core:               &orqrt.HerdrCore{Conectar: fake1.conectar},
				HerdrAppDisponivel: func(context.Context) bool { return false },
			},
		},
	}
	res1 := svc1.Abrir(context.Background(), "", OpcoesAbrir{
		Nome:         "orfao-pre",
		Harness:      "claude",
		Tab:          "workers",
		ExigirLayout: true,
	})
	if res1.ExitCode != ExitErroBackend || res1.Envelope.OK {
		t.Fatalf("esperava falha com --exigir-layout: %+v", res1)
	}
	if len(fake1.terminals) != 0 {
		t.Fatalf("terminal não deveria ter sido criado quando herdr-app ausente: %d", len(fake1.terminals))
	}

	// 2b: falha de layout posterior à criação -> encerra e remove terminal órfão.
	fake2 := novoHCFake()
	svc2 := &Servico{
		Env: envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{
				Core:               &orqrt.HerdrCore{Conectar: fake2.conectar},
				HerdrAppDisponivel: func(context.Context) bool { return true },
				AplicarLayoutApp: func(context.Context, string, string, string, string) error {
					return errors.New("gui não respondeu")
				},
			},
		},
	}
	res2 := svc2.Abrir(context.Background(), "", OpcoesAbrir{
		Nome:         "orfao-pos",
		Harness:      "claude",
		Tab:          "workers",
		ExigirLayout: true,
	})
	if res2.ExitCode != ExitErroBackend || res2.Envelope.OK {
		t.Fatalf("esperava falha quando AplicarLayoutApp erra: %+v", res2)
	}
	if len(fake2.terminals) != 0 {
		t.Fatalf("terminal órfão deveria ter sido removido após erro de layout, restaram %d", len(fake2.terminals))
	}
}

func TestS3_ListarPorOndaComCentralOffline(t *testing.T) {
	fake := novoHCFake()
	fake.terminals["t1"] = map[string]any{
		"address": "t1", "name": "w-528", "state": "live",
		"labels": map[string]any{"orq.onda": "528"},
	}
	fake.terminals["t2"] = map[string]any{
		"address": "t2", "name": "w-529", "state": "live",
		"labels": map[string]any{"orq.onda": "529"},
	}
	st := novoStoreFake()
	st.offline = true
	svc := &Servico{
		Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Store: st,
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Conectar: fake.conectar}},
		},
	}

	// Todos os terminais têm label orq.onda -> filtra estritamente para onda 528.
	res := svc.Listar(context.Background(), "", 528)
	if res.ExitCode != ExitOK || !res.Envelope.OK {
		t.Fatalf("listar --onda 528 com labels locais deveria suceder: %+v", res)
	}
	ws, _ := res.Envelope.Dados["workers"].([]WorkerInfo)
	if len(ws) != 1 || ws[0].Nome != "w-528" {
		t.Fatalf("esperava apenas w-528, veio %+v", ws)
	}

	// Com terminal sem label de onda e Central offline -> falha fechado sem vazar outras ondas.
	fake.terminals["t3"] = map[string]any{
		"address": "t3", "name": "w-sem-onda", "state": "live",
	}
	resFalha := svc.Listar(context.Background(), "", 528)
	if resFalha.ExitCode != ExitErroBackend || resFalha.Envelope.OK {
		t.Fatalf("listar --onda com pertença não comprovável deveria falhar fechado: %+v", resFalha)
	}
}

func TestS4_RenomearHerdrUsaTokenEFalhaSeNenhumaAlteracao(t *testing.T) {
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.log")
	herdrBin := filepath.Join(dir, "herdr")
	script := `#!/bin/sh
echo "$@" >> "` + argsLog + `"
if [ "$1" = "agent" ] && [ "$2" = "get" ]; then
  echo '{"result":{"agent":{"pane_id":"wA:p9","name":"w1","agent":"claude","agent_status":"idle"}}}'
  exit 0
fi
if [ "$1" = "pane" ] && [ "$2" = "report-metadata" ]; then
  if [ "$3" = "--source" ] && [ "$4" = "orq" ] && [ "$5" = "--token" ] && [ "$6" = "fase=r1" ] && [ "$7" = "wA:p9" ]; then
    echo '{"result":{"ok":true}}'
    exit 0
  fi
  echo '{"error":{"code":"bad_args","message":"invalid args"}}'
  exit 1
fi
exit 1
`
	if err := os.WriteFile(herdrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &Servico{
		Env: envMap(map[string]string{"HERDR_ENV": "1", "ORQ_HERDR_BIN": herdrBin}),
		Backends: map[string]Backend{
			BackendHerdr: &BackendHerdrAdapter{
				Ferramentas: enriquecer.Ferramentas{Env: envMap(map[string]string{"ORQ_HERDR_BIN": herdrBin})},
			},
		},
	}

	// Caso válido: verifica argv com --token fase=r1.
	resOK := svc.Renomear(context.Background(), "", 0, "w1", OpcoesRenomear{
		Labels: map[string]string{"fase": "r1"},
	})
	if resOK.ExitCode != ExitOK || !resOK.Envelope.OK || resOK.Envelope.Dados["layout_aplicado"] != true {
		t.Fatalf("renomear com --label válido falhou: %+v", resOK)
	}

	// Caso falha: todas as alterações solicitadas falham -> retorna erro real (exit 1), nunca ok:true.
	resErr := svc.Renomear(context.Background(), "", 0, "w1", OpcoesRenomear{
		Labels: map[string]string{"invalido": "x"},
	})
	if resErr.ExitCode != ExitErroBackend || resErr.Envelope.OK {
		t.Fatalf("renomear quando nenhuma mudança foi aplicada deveria falhar com exit 1: %+v", resErr)
	}
}

func TestM1_OciosoDesdePreservadoEnquantoIdle(t *testing.T) {
	fake := novoHCFake()
	fake.terminals["t1"] = map[string]any{
		"address": "t1", "name": "w-idle", "state": "live",
		"status": map[string]any{"state": "idle"}, "reported": true,
	}
	st := novoStoreFake()
	t0 := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	agora := t0
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		Nome: "w-idle", Backend: BackendHC, IDNativo: "t1", Estado: EstadoIdle, IniciadoEm: t0.Format(time.RFC3339),
	})

	svc := &Servico{
		Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
		Store: st,
		Now:   func() time.Time { return agora },
		Backends: map[string]Backend{
			BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Conectar: fake.conectar}, Now: func() time.Time { return agora }},
		},
	}

	// Consulta às 10:00 -> grava ocioso_desde = 10:00.
	res1 := svc.Estado(context.Background(), "", 0, "w-idle", false)
	if res1.ExitCode != ExitOK || res1.Envelope.Dados["ocioso_desde"] != t0.Format(time.RFC3339) {
		t.Fatalf("primeira consulta ocioso_desde inesperada: %+v", res1.Envelope.Dados)
	}

	// Consulta às 10:05 ainda idle -> preserva 10:00!
	agora = t0.Add(5 * time.Minute)
	res2 := svc.Estado(context.Background(), "", 0, "w-idle", false)
	if res2.ExitCode != ExitOK || res2.Envelope.Dados["ocioso_desde"] != t0.Format(time.RFC3339) {
		t.Fatalf("segunda consulta deveria preservar ocioso_desde=10:00, veio %v", res2.Envelope.Dados["ocioso_desde"])
	}

	// Passa a working -> limpa ocioso_desde.
	fake.terminals["t1"]["status"] = map[string]any{"state": "working"}
	agora = t0.Add(7 * time.Minute)
	res3 := svc.Estado(context.Background(), "", 0, "w-idle", false)
	if _, tem := res3.Envelope.Dados["ocioso_desde"]; tem {
		t.Fatalf("em working não deveria ter ocioso_desde: %+v", res3.Envelope.Dados)
	}

	// Volta a idle às 10:10 -> novo ocioso_desde = 10:10.
	fake.terminals["t1"]["status"] = map[string]any{"state": "idle"}
	t10 := t0.Add(10 * time.Minute)
	agora = t10
	res4 := svc.Estado(context.Background(), "", 0, "w-idle", false)
	if res4.Envelope.Dados["ocioso_desde"] != t10.Format(time.RFC3339) {
		t.Fatalf("ao voltar a idle deveria registrar 10:10, veio %v", res4.Envelope.Dados["ocioso_desde"])
	}
}

func TestB1_MatrizIdentidadeSessaoHC(t *testing.T) {
	// 1. Abrir captura CoreID e CanalPadraoHC na mesma conexão (1 única conexão, sem segunda conexão).
	t.Run("abrir_captura_core_e_canal_na_mesma_conexao", func(t *testing.T) {
		coreA := novoHCFake()
		coreA.coreID = "core-A"
		var conexoes atomic.Int32
		st := novoStoreFake()
		svc := &Servico{
			Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
			Store: st,
			Backends: map[string]Backend{
				BackendHC: &BackendHCAdapter{
					Core: &orqrt.HerdrCore{Sessao: ""},
					ConectarSessao: func(ctx context.Context, canal string) (*orqrt.ConexaoRPC, error) {
						conexoes.Add(1)
						return coreA.conectar(ctx)
					},
				},
			},
		}
		res := svc.Abrir(context.Background(), "", OpcoesAbrir{
			Nome:    "X",
			Harness: "claude",
			Onda:    528,
			Timeout: 500 * time.Millisecond,
		})
		if res.ExitCode != ExitOK || !res.Envelope.OK {
			t.Fatalf("abrir falhou: %+v", res)
		}
		if conexoes.Load() != 1 {
			t.Fatalf("esperava exatamente 1 conexão em abrir, usou %d", conexoes.Load())
		}
		reg, err := st.ConsultarWorkerAtivo(context.Background(), central.FiltroWorkerAtivo{Nome: "X", OndaID: 528})
		if err != nil || reg == nil {
			t.Fatalf("registro na Central ausente: %v", err)
		}
		if reg.CoreID != "core-A" || reg.CanalRuntime != CanalPadraoHC {
			t.Fatalf("esperava CoreID=core-A CanalRuntime=%q, veio core=%q canal=%q", CanalPadraoHC, reg.CoreID, reg.CanalRuntime)
		}
	})

	// 2 e 3. Registros incompletos na Central (CoreID vazio e/ou CanalRuntime vazio) são recusados.
	for _, caso := range []struct {
		nome  string
		core  string
		canal string
	}{
		{"registro_sem_core_id", "", CanalPadraoHC},
		{"registro_sem_canal", "core-A", ""},
		{"registro_sem_core_nem_canal", "", ""},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			coreB := novoHCFake()
			coreB.coreID = "core-B"
			coreB.terminals["t1"] = map[string]any{
				"address": "t1", "name": "X", "state": "live",
				"status": map[string]any{"state": "idle"}, "reported": true,
			}
			st := novoStoreFake()
			_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
				OndaID:       528,
				Nome:         "X",
				Backend:      BackendHC,
				IDNativo:     "t1",
				CoreID:       caso.core,
				CanalRuntime: caso.canal,
			})
			svc := &Servico{
				Env:   envMap(map[string]string{"HC_SESSION": "b"}),
				Store: st,
				Backends: map[string]Backend{
					BackendHC: &BackendHCAdapter{
						Core: &orqrt.HerdrCore{Sessao: "b", Conectar: coreB.conectar},
					},
				},
			}
			resFech := svc.Fechar(context.Background(), "", 528, "X", false)
			if resFech.ExitCode != ExitSumiu || resFech.Envelope.OK {
				t.Fatalf("fechar com registro incompleto deveria recusar (sumiu): %+v", resFech)
			}
			resEnv := svc.Enviar(context.Background(), "", 528, "X", OpcoesEnviar{Texto: "nao enviar"})
			if resEnv.ExitCode != ExitSumiu || resEnv.Envelope.OK {
				t.Fatalf("enviar com registro incompleto deveria recusar (sumiu): %+v", resEnv)
			}
			if _, vivo := coreB.terminals["t1"]; !vivo {
				t.Fatal("terminal homônimo X em core-B foi encerrado indevidamente")
			}
			if coreB.sendCount.Load() != 0 {
				t.Fatalf("terminal homônimo X em core-B recebeu %d envio(s) indevido(s)", coreB.sendCount.Load())
			}
		})
	}

	// 4. Sessão padrão vs sessão nomeada (HC_SESSION=b) nunca colidem.
	t.Run("sessao_padrao_vs_nomeada_b", func(t *testing.T) {
		coreA := novoHCFake()
		coreA.coreID = "core-A"
		coreA.terminals["t1"] = map[string]any{
			"address": "t1", "name": "X", "state": "live",
			"status": map[string]any{"state": "idle"}, "reported": true,
		}
		coreB := novoHCFake()
		coreB.coreID = "core-B"
		coreB.terminals["t1"] = map[string]any{
			"address": "t1", "name": "X", "state": "live",
			"status": map[string]any{"state": "idle"}, "reported": true,
		}
		st := novoStoreFake()
		_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
			OndaID:       528,
			Nome:         "X",
			Backend:      BackendHC,
			IDNativo:     "t1",
			CoreID:       "core-A",
			CanalRuntime: CanalPadraoHC,
		})
		svc := &Servico{
			Env:   envMap(map[string]string{"HC_SESSION": "b"}),
			Store: st,
			Backends: map[string]Backend{
				BackendHC: &BackendHCAdapter{
					Core: &orqrt.HerdrCore{Sessao: "b"},
					ConectarSessao: func(ctx context.Context, sessao string) (*orqrt.ConexaoRPC, error) {
						if sessao == "" {
							return coreA.conectar(ctx)
						}
						return coreB.conectar(ctx)
					},
				},
			},
		}
		res := svc.Fechar(context.Background(), "", 528, "X", false)
		if res.ExitCode != ExitOK || !res.Envelope.OK {
			t.Fatalf("fechar X na sessão padrão deveria suceder: %+v", res)
		}
		if _, existeA := coreA.terminals["t1"]; existeA {
			t.Fatal("X em core-A (sessão padrão) deveria ter sido removido")
		}
		if _, existeB := coreB.terminals["t1"]; !existeB {
			t.Fatal("X em core-B (sessão b) deveria continuar intacto")
		}
	})
}

func TestS3_MatrizListagemEntreCoresECanais(t *testing.T) {
	st := novoStoreFake()
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		OndaID:       528,
		Nome:         "X",
		Backend:      BackendHC,
		IDNativo:     "t1",
		CoreID:       "core-A",
		CanalRuntime: CanalPadraoHC,
		US:           "TG-192",
	})

	// Os 3 casos negativos em core-B (sessão b) com t1 rotulado orq.onda=529.
	for _, caso := range []struct {
		sub  string
		nome string
	}{
		{"core_B_nome_X", "X"},
		{"core_B_sem_nome", ""},
		{"core_B_nome_Y", "Y"},
	} {
		t.Run(caso.sub, func(t *testing.T) {
			coreB := novoHCFake()
			coreB.coreID = "core-B"
			coreB.terminals["t1"] = map[string]any{
				"address": "t1",
				"name":    caso.nome,
				"state":   "live",
				"labels":  map[string]any{"orq.onda": "529"},
			}
			svc := &Servico{
				Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0", "HC_SESSION": "b"}),
				Store: st,
				Backends: map[string]Backend{
					BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Sessao: "b", Conectar: coreB.conectar}},
				},
			}
			res := svc.Listar(context.Background(), "", 528)
			if res.ExitCode != ExitOK || !res.Envelope.OK {
				t.Fatalf("listar falhou: %+v", res)
			}
			ws, _ := res.Envelope.Dados["workers"].([]WorkerInfo)
			if len(ws) != 0 {
				t.Fatalf("esperava 0 workers da onda 528 em core-B (%s), veio %+v", caso.sub, ws)
			}
		})
	}

	// Mesmo core-A mas label local orq.onda=529 conflita com onda 528 da Central -> 0 itens.
	t.Run("mesmo_core_conflito_label_onda", func(t *testing.T) {
		coreA := novoHCFake()
		coreA.coreID = "core-A"
		coreA.terminals["t1"] = map[string]any{
			"address": "t1",
			"name":    "X",
			"state":   "live",
			"labels":  map[string]any{"orq.onda": "529"},
		}
		svc := &Servico{
			Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
			Store: st,
			Backends: map[string]Backend{
				BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Sessao: "", Conectar: coreA.conectar}},
			},
		}
		res := svc.Listar(context.Background(), "", 528)
		if res.ExitCode != ExitOK || !res.Envelope.OK {
			t.Fatalf("listar falhou: %+v", res)
		}
		ws, _ := res.Envelope.Dados["workers"].([]WorkerInfo)
		if len(ws) != 0 {
			t.Fatalf("conflito de onda local deveria excluir da onda 528, veio %+v", ws)
		}
	})

	// Caso positivo: mesmo core-A, mesma sessão padrão, nome X e onda 528 -> 1 item com US TG-192.
	t.Run("positivo_mesmo_core_canal_onda", func(t *testing.T) {
		coreA := novoHCFake()
		coreA.coreID = "core-A"
		coreA.terminals["t1"] = map[string]any{
			"address": "t1",
			"name":    "X",
			"state":   "live",
			"labels":  map[string]any{"orq.onda": "528"},
		}
		svc := &Servico{
			Env:   envMap(map[string]string{"HC_TERMINAL_ID": "t0"}),
			Store: st,
			Backends: map[string]Backend{
				BackendHC: &BackendHCAdapter{Core: &orqrt.HerdrCore{Sessao: "", Conectar: coreA.conectar}},
			},
		}
		res := svc.Listar(context.Background(), "", 528)
		if res.ExitCode != ExitOK || !res.Envelope.OK {
			t.Fatalf("listar positivo falhou: %+v", res)
		}
		ws, _ := res.Envelope.Dados["workers"].([]WorkerInfo)
		if len(ws) != 1 || ws[0].Nome != "X" || ws[0].US != "TG-192" {
			t.Fatalf("esperava 1 worker X (TG-192), veio %+v", ws)
		}
	})
}

func TestR2_RenomearRotuloHerdrPreservaIdentidadeB1(t *testing.T) {
	dir := t.TempDir()
	agentNameFile := filepath.Join(dir, "agent_name")
	paneTitleFile := filepath.Join(dir, "pane_title")
	_ = os.WriteFile(agentNameFile, []byte("X"), 0o644)
	_ = os.WriteFile(paneTitleFile, []byte("X"), 0o644)
	herdrBin := filepath.Join(dir, "herdr")
	// Simula o comportamento real do herdr 0.9.5:
	// - `pane rename` altera apenas o rótulo visual do pane (paneTitleFile)
	// - `agent rename` altera o nome devolvido por `agent get` (agentNameFile)
	script := `#!/bin/sh
AGENT_NAME="` + agentNameFile + `"
PANE_TITLE="` + paneTitleFile + `"
if [ "$1" = "agent" ] && [ "$2" = "get" ]; then
  nome="$(cat "$AGENT_NAME")"
  echo '{"result":{"agent":{"pane_id":"wA:p9","name":"'"$nome"'","agent":"claude","agent_status":"idle"}}}'
  exit 0
fi
if [ "$1" = "pane" ] && [ "$2" = "rename" ]; then
  echo "$4" > "$PANE_TITLE"
  echo '{"result":{"ok":true}}'
  exit 0
fi
if [ "$1" = "agent" ] && [ "$2" = "rename" ]; then
  echo "$4" > "$AGENT_NAME"
  echo '{"result":{"ok":true}}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(herdrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st := novoStoreFake()
	_, _ = st.RegistrarWorker(context.Background(), central.WorkerRegistro{
		Nome:     "X",
		Backend:  BackendHerdr,
		IDNativo: "wA:p9",
	})

	svc := &Servico{
		Env:   envMap(map[string]string{"ORQ_HERDR_BIN": herdrBin}),
		Store: st,
		Backends: map[string]Backend{
			BackendHerdr: &BackendHerdrAdapter{
				Ferramentas: enriquecer.Ferramentas{Env: envMap(map[string]string{"ORQ_HERDR_BIN": herdrBin})},
			},
		},
	}

	// Renomear rótulo via Central: atualiza apenas o rótulo visual do pane.
	resRen := svc.Renomear(context.Background(), "", 0, "X", OpcoesRenomear{Rotulo: "Revisao"})
	if resRen.ExitCode != ExitOK || !resRen.Envelope.OK || resRen.Envelope.Dados["rotulo"] != "Revisao" {
		t.Fatalf("renomear --rotulo falhou: %+v", resRen)
	}

	// Estado subsequente via Central continua encontrando X (validação B1 preservada!).
	resEst := svc.Estado(context.Background(), "", 0, "X", false)
	if resEst.ExitCode != ExitOK || !resEst.Envelope.OK || resEst.Envelope.Worker == nil || resEst.Envelope.Worker.Nome != "X" {
		t.Fatalf("estado X após renomear --rotulo falhou: %+v", resEst)
	}

	// Confirma que o rótulo do pane mudou para "Revisao" e o nome do agente permaneceu "X".
	tituloBytes, _ := os.ReadFile(paneTitleFile)
	nomeBytes, _ := os.ReadFile(agentNameFile)
	if strings.TrimSpace(string(tituloBytes)) != "Revisao" {
		t.Fatalf("esperava título do pane=Revisao, veio %q", string(tituloBytes))
	}
	if strings.TrimSpace(string(nomeBytes)) != "X" {
		t.Fatalf("esperava nome do agente preservado em X, veio %q", string(nomeBytes))
	}
}

func TestInferirFamilia(t *testing.T) {
	casos := []struct {
		harness string
		modelo  string
		quer    string
	}{
		{"", "claude-fable-5-2", "claude"},
		{"", "anthropic/claude-opus-4-6", "claude"},
		{"", "gpt-5.5", "gpt"},
		{"", "openrouter/openai/gpt-5.5", "gpt"},
		{"", "openai/o3-mini", "gpt"},
		{"", "gemini-4-neon-medium", "gemini"},
		{"", "google/gemini-3-pro", "gemini"},
		{"", "deepseek-v4-pro", "deepseek"},
		{"", "deepseek", "deepseek"},
		{"", "opencode-go/deepseek-v4.1-flash", "deepseek"},
		{"", "glm-5", "glm"},
		{"", "glm", "glm"},
		{"", "chatglm-4", "glm"},
		{"", "opencode-go/glm-5.3-flash", "glm"},
		{"", "openrouter/z-ai/glm-5", "glm"},
		{"", "openrouter/zhipu/chatglm-6b", "glm"},
		{"", "kimi-k3", "kimi"},
		{"", "kimi", "kimi"},
		{"", "opencode-go/kimi-k3.2-flash", "kimi"},
		{"", "moonshotai/kimi-k3.2-flash", "kimi"},
		{"opencode", "opencode-go/deepseek-v4.1-flash", "deepseek"},
		{"opencode", "opencode-go/glm-5.3-flash", "glm"},
		{"opencode", "opencode-go/kimi-k3.2-flash", "kimi"},
		{"claude", "", "claude"},
		{"agy", "", "gemini"},
		{"codex", "", "gpt"},
		{"opencode", "llama-4", ""},
		{"", "opencode-go/", ""},
	}
	for _, c := range casos {
		if got := InferirFamilia(c.harness, c.modelo); got != c.quer {
			t.Errorf("InferirFamilia(%q, %q) = %q, quer %q", c.harness, c.modelo, got, c.quer)
		}
	}
}
