package runtime_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/runtime"
)

// Captura real sanitizada observada no cedagente com hc 0.1.23 (PR #94#issuecomment-8092081059):
// terminal.list devolve terminals[] e foreground como objeto {argv, cwd, name, pid}.
const capturaSanitizadaListHC0123 = `{
  "terminals": [
    {
      "address": "t1",
      "name": "coord-d8",
      "pid": 20101,
      "created_ms": 1766749200000,
      "state": "live",
      "reason": "",
      "foreground": {
        "argv": ["bash", "-lc", "echo --token=SEGREDO_ARGV_180"],
        "cwd": "/privado/foreground/cwd/180",
        "name": "bash",
        "pid": 20102
      },
      "identity": "ghostty",
      "labels": {"orq.onda": "477", "orq.agente": "tg-180_executor"},
      "status": {"state": "idle", "text": ""},
      "reported": true,
      "turn": 2,
      "keep": false,
      "cwd": "/work/raiz-terminal-180"
    }
  ],
  "machines": [],
  "hidden_finished": 0
}`

// Fixture derivada do schema hc 0.1.23 para terminal.get / terminal.run (campos diretos).
const fixtureSchemaGetHC0123 = `{
  "address": "t1",
  "name": "coord-d8",
  "pid": 20101,
  "created_ms": 1766749200000,
  "state": "live",
  "foreground": {
    "argv": ["agy", "--api-key=SEGREDO_GET_180"],
    "cwd": "/privado/fg-get/180",
    "name": "agy\u0007\n",
    "pid": 20199
  },
  "identity": "kitty",
  "labels": {"orq.us": "orq/180"},
  "status": {"state": "idle"},
  "reported": true,
  "keep": false,
  "cwd": "/work/raiz-get-180"
}`

func conectarScriptJSON(t *testing.T, handler func(method string, id int64) (rawLine string, closeNow bool)) *runtime.HerdrCore {
	t.Helper()
	return &runtime.HerdrCore{
		Sessao: "teste-180",
		Conectar: func(ctx context.Context) (*runtime.ConexaoRPC, error) {
			c2sR, c2sW := io.Pipe()
			s2cR, s2cW := io.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer s2cW.Close()
				sc := bufio.NewScanner(c2sR)
				sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
				for sc.Scan() {
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						return
					}
					line, stop := handler(req.Method, req.ID)
					if line != "" {
						var compact bytes.Buffer
						if json.Compact(&compact, []byte(line)) == nil {
							line = compact.String()
						} else {
							line = strings.ReplaceAll(line, "\n", " ")
						}
						_, _ = io.WriteString(s2cW, line+"\n")
					}
					if stop {
						return
					}
				}
			}()
			return runtime.NovaConexaoRPC(c2sW, s2cR, func() error {
				_ = c2sW.Close()
				_ = c2sR.Close()
				_ = s2cR.Close()
				<-done
				return nil
			}), nil
		},
	}
}

func TestTG180_ForegroundObjetoStringNuloInvalidoEPrivacidade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Captura sanitizada real de terminal.list + terminal alheio com foreground inválido ao lado do alvo.
	hc := conectarScriptJSON(t, func(method string, id int64) (string, bool) {
		switch method {
		case "hello":
			return `{"jsonrpc":"2.0","id":` + itoa64(id) + `,"result":{"core":{"id":"core-180","name":"cedagente"},"version":"0.1.23"}}`, false
		case "terminal.list":
			return `{"jsonrpc":"2.0","id":` + itoa64(id) + `,"result":` + capturaSanitizadaListHC0123 + `}`, false
		case "terminal.get", "terminal.run":
			return `{"jsonrpc":"2.0","id":` + itoa64(id) + `,"result":` + fixtureSchemaGetHC0123 + `}`, false
		default:
			return `{"jsonrpc":"2.0","id":` + itoa64(id) + `,"error":{"code":-32601,"message":"not found"}}`, false
		}
	})

	terms, err := hc.ListarTerminais(ctx, false)
	if err != nil {
		t.Fatalf("ListarTerminais com foreground objeto falhou: %v", err)
	}
	if len(terms) != 1 {
		t.Fatalf("esperado 1 terminal, veio %d", len(terms))
	}
	if terms[0].Foreground != "bash" {
		t.Fatalf("esperado foreground=bash, veio %q", terms[0].Foreground)
	}
	if terms[0].Cwd != "/work/raiz-terminal-180" {
		t.Fatalf("cwd raiz deve ser preservado para validação local, veio %q", terms[0].Cwd)
	}

	// terminal.get e terminal.run (campos diretos) com controle em name sanitizado.
	got, err := hc.ObterTerminal(ctx, "t1")
	if err != nil {
		t.Fatalf("ObterTerminal com foreground objeto falhou: %v", err)
	}
	if got.Foreground != "agy" {
		t.Fatalf("esperado foreground sanitizado 'agy', veio %q", got.Foreground)
	}
	if got.Cwd != "/work/raiz-get-180" {
		t.Fatalf("cwd raiz do get deve ser preservado, veio %q", got.Cwd)
	}

	ran, err := hc.ExecutarHeadless(ctx, runtime.OpcoesRun{Argv: []string{"echo", "ok"}})
	if err != nil {
		t.Fatalf("ExecutarHeadless com foreground objeto falhou: %v", err)
	}
	if ran.Foreground != "agy" {
		t.Fatalf("esperado foreground sanitizado 'agy' no run, veio %q", ran.Foreground)
	}

	// Privacidade: Snapshot, FingerprintJSON e JSON serializado nunca contêm argv, foreground.cwd nem cwd raiz em PaneHerdr JSON.
	snap, err := hc.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot falhou: %v", err)
	}
	snapBytes, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal(snap): %v", err)
	}
	fp := terms[0].FingerprintJSON()
	for _, proibido := range []string{"SEGREDO_ARGV_180", "/privado/foreground/cwd/180", "SEGREDO_GET_180", "/privado/fg-get/180", "/work/raiz-terminal-180"} {
		if strings.Contains(string(snapBytes), proibido) {
			t.Fatalf("Snapshot JSON vazou dado proibido %q: %s", proibido, string(snapBytes))
		}
		if strings.Contains(fp, proibido) {
			t.Fatalf("FingerprintJSON vazou dado proibido %q: %s", proibido, fp)
		}
	}
	if snap.Panes["t1"].Cwd != "/work/raiz-terminal-180" {
		t.Fatalf("PaneHerdr.Cwd em memória deve preservar cwd raiz para validação local, veio %q", snap.Panes["t1"].Cwd)
	}
}

func TestTG180_ForegroundFormatosBordaETerminalAlheioInvalido(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-borda-180")
	// Terminal alheio com foreground inválido (número / array) ao lado do alvo válido.
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t1", State: "live", ForegroundRaw: 12345,
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t2", State: "live", ForegroundRaw: []any{"segredo-array"},
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t3", State: "live", ForegroundRaw: map[string]any{"name": 999, "argv": []string{"SEGREDO_OBJ_INV"}},
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t4", State: "finished", ForegroundNull: true,
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t7", State: "finished", ForegroundOmit: true,
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t5", State: "live", Foreground: "claude",
	})
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t6", State: "live", Foreground: "codex", ForegroundObj: true,
		ForegroundArgv: []string{"codex", "--secret=NAO_VAZAR"}, ForegroundCwd: "/segredo/codex",
	})

	hc := srv.Adaptador("borda", t.TempDir())
	terms, err := hc.ListarTerminais(ctx, true)
	if err != nil {
		t.Fatalf("ListarTerminais não deveria falhar com formatos variados/inválidos: %v", err)
	}
	porAddr := map[string]runtime.TerminalInfo{}
	for _, tm := range terms {
		porAddr[tm.Address] = tm
	}
	if porAddr["t1"].Foreground != "" || porAddr["t2"].Foreground != "" || porAddr["t3"].Foreground != "" || porAddr["t4"].Foreground != "" || porAddr["t7"].Foreground != "" {
		t.Fatalf("formatos nulos/omitidos/inválidos deveriam degradar para vazio: t1=%q t2=%q t3=%q t4=%q t7=%q",
			porAddr["t1"].Foreground, porAddr["t2"].Foreground, porAddr["t3"].Foreground, porAddr["t4"].Foreground, porAddr["t7"].Foreground)
	}
	if porAddr["t5"].Foreground != "claude" {
		t.Fatalf("string legada não preservada: %q", porAddr["t5"].Foreground)
	}
	if porAddr["t6"].Foreground != "codex" {
		t.Fatalf("objeto foreground não extraído: %q", porAddr["t6"].Foreground)
	}
	rawJSON, _ := json.Marshal(terms)
	for _, proibido := range []string{"segredo-array", "SEGREDO_OBJ_INV", "NAO_VAZAR", "/segredo/codex"} {
		if strings.Contains(string(rawJSON), proibido) {
			t.Fatalf("serialização vazou dado proibido %q", proibido)
		}
	}
}

func TestTG180_DocumentoTruncadoFalhaSemEco(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Linha NDJSON realmente truncada seguida de fechamento do fluxo (EOF):
	// deve retornar erro sem ecoar nenhum dado/segredo do payload truncado.
	hc := conectarScriptJSON(t, func(method string, id int64) (string, bool) {
		if method == "terminal.get" {
			return `{"jsonrpc":"2.0","id":` + itoa64(id) + `,"result":{"address":"t1","state":"live","foreground":{"argv":["SEGREDO_TRUNC_180"]`, true
		}
		return "", true
	})
	_, err := hc.ObterTerminal(ctx, "t1")
	if err == nil {
		t.Fatal("esperado erro ao receber linha JSON truncada com fechamento do fluxo")
	}
	if strings.Contains(err.Error(), "SEGREDO_TRUNC_180") {
		t.Fatalf("erro não deve ecoar payload bruto/segredo: %v", err)
	}
}

func TestTG180_EventsSubscribeEnvelopesReaisHeartbeatEMissed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var conexoes atomic.Int32
	hc := &runtime.HerdrCore{
		Sessao: "sub-missed",
		Conectar: func(ctx context.Context) (*runtime.ConexaoRPC, error) {
			n := conexoes.Add(1)
			c2sR, c2sW := io.Pipe()
			s2cR, s2cW := io.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer s2cW.Close()
				sc := bufio.NewScanner(c2sR)
				sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
				assinado := false
				for sc.Scan() {
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						return
					}
					if assinado {
						// Protocolo simples do hc 0.1.23: após subscribe a conexão NÃO aceita novas chamadas!
						t.Errorf("conexão %d recebeu nova chamada %q após events.subscribe (deveria reconectar)", n, req.Method)
						return
					}
					if req.Method == "events.subscribe" {
						assinado = true
						if n == 1 {
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","id":`+itoa64(req.ID)+`,"result":{"channel":"c1","seq":1,"terminals":[{"address":"t1","state":"live","foreground":{"name":"bash","argv":["SEGREDO_SUB"],"cwd":"/priv"},"reported":true,"status":{"state":"idle"}}]}}`+"\n")
							// Heartbeat real do hc 0.1.23: NÃO deve ser emitido como mudança de terminal.
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":2}}`+"\n")
							// Notificação real do hc 0.1.23: method "event" com terminal string ("t1").
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","method":"event","params":{"seq":3,"terminal":"t1","type":"status","data":{"state":"working"}}}`+"\n")
							// Emite missed sem snapshot inline para provar reconexão em nova conexão.
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","method":"missed","params":{"seq":5}}`+"\n")
						} else {
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","id":`+itoa64(req.ID)+`,"result":{"channel":"c2","seq":6,"terminals":[{"address":"t1","state":"live","foreground":{"name":"agy","argv":["SEGREDO_SUB2"],"cwd":"/priv2"},"reported":true,"status":{"state":"working"}}]}}`+"\n")
							// Notificação real pós-reconexão.
							_, _ = io.WriteString(s2cW, `{"jsonrpc":"2.0","method":"event","params":{"seq":7,"terminal":"t1","type":"status","data":{"state":"idle"}}}`+"\n")
						}
					}
				}
			}()
			return runtime.NovaConexaoRPC(c2sW, s2cR, func() error {
				_ = c2sW.Close()
				_ = c2sR.Close()
				_ = s2cR.Close()
				<-done
				return nil
			}), nil
		},
	}

	evCh, err := hc.AssinarEventos(ctx)
	if err != nil {
		t.Fatalf("AssinarEventos: %v", err)
	}
	ev1 := <-evCh
	if ev1.Kind != "snapshot" || len(ev1.Snapshot) != 1 || ev1.Snapshot[0].Foreground != "bash" {
		t.Fatalf("snapshot inicial inesperado: %+v", ev1)
	}
	// Heartbeat (seq=2) deve ter sido ignorado; próximo evento é method="event" (seq=3, terminal="t1").
	ev2 := <-evCh
	if ev2.Kind != "terminal" || ev2.Seq != 3 || ev2.Terminal == nil || ev2.Terminal.Address != "t1" {
		t.Fatalf("evento real (terminal string) inesperado (ou heartbeat não foi ignorado): %+v", ev2)
	}
	ev3 := <-evCh
	if !ev3.Missed || ev3.Seq != 6 || len(ev3.Snapshot) != 1 || ev3.Snapshot[0].Foreground != "agy" {
		t.Fatalf("reconciliação de missed inesperada: %+v", ev3)
	}
	ev4 := <-evCh
	if ev4.Kind != "terminal" || ev4.Seq != 7 || ev4.Terminal == nil || ev4.Terminal.Address != "t1" {
		t.Fatalf("evento pós-reconexão inesperado: %+v", ev4)
	}
	if conexoes.Load() != 2 {
		t.Fatalf("esperadas 2 conexões (original + reconexão após missed), houve %d", conexoes.Load())
	}
}

func TestTG180_IdentidadePreservadaESemVazamentoDeSocket(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-id-180")
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t1", State: "live", PID: 500, CreatedMs: 1000,
		Foreground: "bash", ForegroundObj: true,
		Labels: map[string]string{"orq.us": "orq/180"}, Reported: true, StatusState: "idle",
	})
	dirEstado := t.TempDir()
	hc := srv.Adaptador("id-180", dirEstado)

	// 1. Nome de foreground igual NUNCA autoriza remoção quando PID/keep/core divergem.
	err := hc.RemoverTerminalSeguro(ctx, runtime.TerminalInfo{
		Address: "t1", PID: 999, CreatedMs: 1000, Foreground: "bash",
		Labels: map[string]string{"orq.us": "orq/180"},
	}, "core-id-180")
	if !errors.Is(err, runtime.ErrInstanciaDiverge) {
		t.Fatalf("esperado ErrInstanciaDiverge com PID divergente, veio %v", err)
	}
	if srv.KillCalls != 0 || srv.RmCalls != 0 {
		t.Fatalf("terminal não deveria ter sido morto/removido: kill=%d rm=%d", srv.KillCalls, srv.RmCalls)
	}

	// 2. Sem receptor registrado -> bloqueio com causa e recuperação, sem caminho de socket.
	resSem, errSem := hc.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "op-sem-rcp",
		TipoOperacao:  "aviso_pendencia",
		Vinculo:       &central.VinculoInstancia{ID: 1, Runtime: central.RuntimeHerdrCore, CoreID: "core-id-180", PaneID: "t1"},
		Texto:         "aviso",
	})
	if !errors.Is(errSem, runtime.ErrSemReceptor) || resSem.Estado != runtime.EntregaIndisponivel {
		t.Fatalf("esperado ErrSemReceptor/indisponivel, veio res=%+v err=%v", resSem, errSem)
	}
	if !strings.Contains(resSem.Motivo, "orq runtime receptor") || !strings.Contains(resSem.Motivo, "orq coord registrar") {
		t.Fatalf("motivo deve incluir orientação de recuperação: %q", resSem.Motivo)
	}
	if strings.Contains(resSem.Motivo, dirEstado) || strings.Contains(errSem.Error(), dirEstado) {
		t.Fatalf("não deve expor caminho do socket/dirEstado: res=%q err=%v", resSem.Motivo, errSem)
	}

	// 3. Socket inativo -> ErrSemReceptor com causa e recuperação, SEM expor o caminho do socket!
	instInativa := "rcp-inativo-180"
	sockPath := filepath.Join(dirEstado, "receptores", instInativa+".sock")
	resInat, errInat := hc.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "op-sock-inat",
		TipoOperacao:  "aviso_pendencia",
		Vinculo: &central.VinculoInstancia{
			ID: 2, Runtime: central.RuntimeHerdrCore, CoreID: "core-id-180", PaneID: "t1",
			InstanciaReceptorID: instInativa,
		},
		Texto: "aviso",
	})
	if !errors.Is(errInat, runtime.ErrSemReceptor) || resInat.Estado != runtime.EntregaIndisponivel {
		t.Fatalf("esperado ErrSemReceptor/indisponivel para socket inativo, veio res=%+v err=%v", resInat, errInat)
	}
	for _, s := range []string{resInat.Motivo, errInat.Error()} {
		if strings.Contains(s, dirEstado) || strings.Contains(s, sockPath) || strings.Contains(s, ".sock") {
			t.Fatalf("mensagem de socket inativo vazou caminho do socket: %q", s)
		}
		if !strings.Contains(s, "socket inativo") {
			t.Fatalf("mensagem deve indicar causa (socket inativo): %q", s)
		}
	}
	if srv.SendCalls != 0 {
		t.Fatalf("nunca deve degradar para terminal.send: SendCalls=%d", srv.SendCalls)
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
