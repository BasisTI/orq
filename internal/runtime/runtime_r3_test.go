package runtime_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
)

func TestR3_B4_SinkProcessoExigeAckExatoEIncertoSemAck(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r3-b4-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	// (a) Sem --prefixo-ack, filho que NÃO lê stdin -> DEVE retornar incerta (0 recibos entregue)!
	instA := runtime.GerarInstanciaID()
	sinkA, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: instA,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", "sleep 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sinkA.Fechar()
	rcpA := &runtime.Receptor{InstanciaID: instA, TentativaID: "tent-r3-a", CoreID: "c-r3", EnderecoHC: "t1", TerminalPID: 11, TerminalCreatedMs: 1701, DirEstado: dir, Sink: sinkA}
	if err := rcpA.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpA.Fechar()

	respA, _ := runtime.EnviarParaReceptor(ctx, rcpA.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instA,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, instA, "tent-r3-a"),
		TentativaID:         "tent-r3-a",
		CoreID:              "c-r3",
		PaneID:              "t1",
		TerminalPID:         11,
		TerminalCreatedMs:   1701,
		ChaveOperacao:       "nunca-lido",
		TipoOperacao:        "despacho",
		Texto:               "nao-sera-lido",
	})
	if respA.Estado != runtime.EntregaIncerta {
		t.Fatalf("sem --prefixo-ack deveria retornar incerta (nunca entregue), veio %+v", respA)
	}

	// (b) Com --prefixo-ack, filho que emite ACK vazio, "ok" genérico e substring errada -> DEVE retornar incerta!
	instB := runtime.GerarInstanciaID()
	sinkB, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: instB,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", "IFS= read -r l; printf 'ACK:\\nACK:ok\\nACK:op-1-extra\\n'"},
		PrefixoAck:  "ACK:",
		TimeoutAck:  300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sinkB.Fechar()
	rcpB := &runtime.Receptor{InstanciaID: instB, TentativaID: "tent-r3-b", CoreID: "c-r3", EnderecoHC: "t2", TerminalPID: 12, TerminalCreatedMs: 1702, DirEstado: dir, Sink: sinkB}
	if err := rcpB.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpB.Fechar()

	respB, _ := runtime.EnviarParaReceptor(ctx, rcpB.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instB,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, instB, "tent-r3-b"),
		TentativaID:         "tent-r3-b",
		CoreID:              "c-r3",
		PaneID:              "t2",
		TerminalPID:         12,
		TerminalCreatedMs:   1702,
		ChaveOperacao:       "op-1",
		TipoOperacao:        "despacho",
		Texto:               "instrucao-b",
	})
	if respB.Estado != runtime.EntregaIncerta {
		t.Fatalf("ACK vazio/ok/substring deveria retornar incerta, veio %+v", respB)
	}

	// (c) Com --prefixo-ack, filho que lê stdin e devolve ACK exato da chave -> entregue com contagem = 1!
	outFile := filepath.Join(dir, "filho-c.log")
	instC := runtime.GerarInstanciaID()
	sinkC, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: instC,
		DirEstado:   dir,
		Argv:        []string{"sh", "-c", "while IFS= read -r l; do printf '%s\\n' \"$l\" >> " + outFile + "; printf 'ACK:op-1\\n'; done"},
		PrefixoAck:  "ACK:",
		TimeoutAck:  2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sinkC.Fechar()
	rcpC := &runtime.Receptor{InstanciaID: instC, TentativaID: "tent-r3-c", CoreID: "c-r3", EnderecoHC: "t3", TerminalPID: 13, TerminalCreatedMs: 1703, DirEstado: dir, Sink: sinkC}
	if err := rcpC.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpC.Fechar()

	respC, err := runtime.EnviarParaReceptor(ctx, rcpC.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instC,
		IdInicializacao:     sondarInitIDTeste(t, ctx, dir, instC, "tent-r3-c"),
		TentativaID:         "tent-r3-c",
		CoreID:              "c-r3",
		PaneID:              "t3",
		TerminalPID:         13,
		TerminalCreatedMs:   1703,
		ChaveOperacao:       "op-1",
		TipoOperacao:        "despacho",
		Texto:               "instrucao-c",
	})
	if err != nil || respC.Estado != runtime.EntregaEntregue {
		t.Fatalf("ACK exato deveria retornar entregue, veio %+v err=%v", respC, err)
	}
	raw, _ := os.ReadFile(outFile)
	if strings.TrimSpace(string(raw)) != "instrucao-c" {
		t.Fatalf("esperado contagem=1 ('instrucao-c'), veio %q", string(raw))
	}
}

func TestR3_S12_LoteReagrupadoApenasCEntregue(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r3-s12-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	var recebidos []string
	sink := &sinkMemoriaR3{fn: func(chave, texto string) (string, error) {
		recebidos = append(recebidos, texto)
		return "ev:" + chave, nil
	}}
	instID := runtime.GerarInstanciaID()
	rcp := &runtime.Receptor{InstanciaID: instID, DirEstado: dir, Sink: sink}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()

	// Lote 1: A + B
	resp1, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID,
		ChaveOperacao:       "lote-AB",
		Itens: []runtime.ItemEntrega{
			{Chave: "itemA:v1", Texto: "TEXTO-A"},
			{Chave: "itemB:v1", Texto: "TEXTO-B"},
		},
		TipoOperacao: "aviso_pendencia",
		Texto:        "TEXTO-A\nTEXTO-B",
	})
	if err != nil || resp1.Estado != runtime.EntregaEntregue {
		t.Fatalf("lote A+B: resp=%+v err=%v", resp1, err)
	}

	// Lote 2 reagrupado: A + C -> consumidor final DEVE receber SOMENTE "TEXTO-C" (nunca "TEXTO-A" de novo!).
	resp2, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID,
		ChaveOperacao:       "lote-AC",
		Itens: []runtime.ItemEntrega{
			{Chave: "itemA:v1", Texto: "TEXTO-A"},
			{Chave: "itemC:v1", Texto: "TEXTO-C"},
		},
		TipoOperacao: "aviso_pendencia",
		Texto:        "TEXTO-A\nTEXTO-C",
	})
	if err != nil || resp2.Estado != runtime.EntregaEntregue {
		t.Fatalf("lote A+C: resp=%+v err=%v", resp2, err)
	}

	if len(recebidos) != 2 {
		t.Fatalf("esperado 2 entregas no sink, veio %d: %v", len(recebidos), recebidos)
	}
	if recebidos[1] != "TEXTO-C" {
		t.Fatalf("lote reagrupado A+C deveria encaminhar EXCLUSIVAMENTE 'TEXTO-C', encaminhou %q", recebidos[1])
	}
}

type sinkMemoriaR3 struct {
	fn func(chave, texto string) (string, error)
}

func (s *sinkMemoriaR3) EntregarAoAgente(_ context.Context, chave, _, texto string) (string, error) {
	return s.fn(chave, texto)
}

// TestR3_EnsaioRealHC0123KillProcessoVivo comprova no hc 0.1.23 real (em sessão XDG isolada)
// que RemoverTerminalSeguro: (1) preserva terminal vivo com reported=false (B2), e
// (2) executa kill -> finished -> rm na mesma conexão quando o terminal vivo reporta idle via OSC 7501.
func TestR3_EnsaioRealHC0123KillProcessoVivo(t *testing.T) {
	hcBin := "/home/cedric/.local/bin/hc"
	if _, err := os.Stat(hcBin); err != nil {
		t.Skip("hc real não instalado neste ambiente")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("/tmp", "hc159-kill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sessao := "t159kill"
	for _, sub := range []string{"cfg", "st", "data", "run"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	envMap := map[string]string{
		"HOME":            dir,
		"XDG_RUNTIME_DIR": filepath.Join(dir, "run"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "cfg"),
		"XDG_STATE_HOME":  filepath.Join(dir, "st"),
		"XDG_DATA_HOME":   filepath.Join(dir, "data"),
		"HC_SESSION":      sessao,
		"ORQ_HC_BIN":      hcBin,
	}
	envSlice := append([]string{}, os.Environ()...)
	for k, v := range envMap {
		envSlice = append(envSlice, k+"="+v)
	}
	t.Cleanup(func() {
		c := exec.Command(hcBin, "server", "stop")
		c.Env = envSlice
		_ = c.Run()
	})
	start := exec.CommandContext(ctx, hcBin, "server", "start")
	start.Env = envSlice
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("hc server start: %v (%s)", err, string(out))
	}

	ad := &runtime.HerdrCore{
		Sessao:    sessao,
		DirEstado: dir,
		EnvExtra:  envSlice,
		Conectar: func(c context.Context) (*runtime.ConexaoRPC, error) {
			return runtime.AbrirConexaoHC(c, hcBin, sessao, envSlice)
		},
	}
	info, err := ad.CoreInfo(ctx)
	if err != nil {
		t.Fatalf("CoreInfo: %v", err)
	}

	// 1. Processo vivo sem OSC 7501 (reported=false) -> RemoverTerminalSeguro DEVE recusar e preservar!
	tSemOSC, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{"sh", "-c", "sleep 30"},
		Cwd:           dir,
		Labels:        map[string]string{"orq.tentativa_id": "vivo-sem-osc"},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("ExecutarHeadless sem OSC: %v", err)
	}
	if err := ad.RemoverTerminalSeguro(ctx, tSemOSC, info.CoreID); err == nil {
		t.Fatal("RemoverTerminalSeguro deveria recusar processo vivo com reported=false")
	}

	// 2. Processo vivo que emite OSC 7501 idle e permanece vivo (sleep 30) -> kill -> finished -> rm real!
	tVivoIdle, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{"sh", "-c", `printf '\033]7501;state=idle\007\033]7501;idle\007'; sleep 30`},
		Cwd:           dir,
		Labels:        map[string]string{"orq.tentativa_id": "vivo-com-osc-idle"},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("ExecutarHeadless com OSC: %v", err)
	}
	var atual runtime.TerminalInfo
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		atual, err = ad.ObterTerminal(ctx, tVivoIdle.Address)
		if err == nil && atual.State == "live" && atual.Reported && atual.Status == "idle" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if atual.State != "live" || !atual.Reported || atual.Status != "idle" {
		t.Fatalf("esperado terminal vivo com OSC 7501 idle reportado no hc 0.1.23, veio %+v (err=%v)", atual, err)
	}
	if err := ad.RemoverTerminalSeguro(ctx, atual, info.CoreID); err != nil {
		t.Fatalf("RemoverTerminalSeguro (kill -> finished -> rm de processo vivo idle) falhou: %v", err)
	}
	t.Logf("hc 0.1.23 real kill->finished->rm OK em processo vivo %s (pid=%d, core=%s)", atual.Address, atual.PID, info.CoreID)
}
