package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/runtime"
)

// TestR2_B2_ReportedFalsePreservadoERevalidacaoAtividadeAntesDoKill comprova B2:
// (i) reported: false explícito não é sobrescrito para true mesmo com status="idle";
// (ii) RemoverTerminalSeguro revalida atividade imediatamente antes de terminal.kill e preserva
// o terminal se ele passou para working após o plano.
func TestR2_B2_ReportedFalsePreservadoERevalidacaoAtividadeAntesDoKill(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-b2")
	// Terminal com status="idle" mas reported=false -> DEVE permanecer inconclusivo!
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t7", PID: 1001, CreatedMs: 1700000, State: "live", StatusState: "idle", Reported: false, Keep: false,
	})
	ad := srv.Adaptador("sess-b2", t.TempDir())
	got, err := ad.ObterTerminal(ctx, "t7")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reported {
		t.Fatalf("B2 falhou: reported=false foi sobrescrito para true: %+v", got)
	}
	if got.OciosoComprovado() {
		t.Fatalf("B2 falhou: terminal com reported=false não pode ser considerado ocioso")
	}

	// Terminal ocioso no plano (idle + reported=true) que muda para working antes do kill.
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t8", PID: 1002, CreatedMs: 1700001, State: "live", StatusState: "idle", Reported: true, Keep: false,
	})
	planoTerm, err := ad.ObterTerminal(ctx, "t8")
	if err != nil || !planoTerm.OciosoComprovado() {
		t.Fatalf("plano esperava t8 ocioso: %+v err=%v", planoTerm, err)
	}
	// Trabalho retomado entre plano e execução!
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t8", PID: 1002, CreatedMs: 1700001, State: "live", StatusState: "working", Reported: true, Keep: false,
	})
	if err := ad.RemoverTerminalSeguro(ctx, planoTerm, "core-b2"); !errors.Is(err, runtime.ErrAtividadeInconclus) {
		t.Fatalf("B2 falhou: esperava preservação (ErrAtividadeInconclus) quando t8 passou a working, veio %v", err)
	}
	if srv.KillCalls != 0 {
		t.Fatalf("B2 falhou: terminal.kill foi chamado (%d) em terminal working!", srv.KillCalls)
	}
}

// TestR2_B4_ReceptorComProcessoFilhoReal comprova B4: entrega real pelo canal exclusivo do
// receptor a um processo filho real (SinkProcesso), com contagem=1 no arquivo gravado pelo
// agente final e recuperação idempotente de recibo sem repetir entrega.
func TestR2_B4_ReceptorComProcessoFilhoReal(t *testing.T) {
	ctx := context.Background()
	dirEstado, err := os.MkdirTemp("/tmp", "rcp-b4-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirEstado) })

	outFile := filepath.Join(dirEstado, "agente-recebido.log")
	instID := runtime.GerarInstanciaID()
	sink, err := runtime.IniciarSinkProcesso(runtime.OpcoesReceptorProcesso{
		InstanciaID: instID,
		DirEstado:   dirEstado,
		Argv:        []string{"sh", "-c", "while IFS= read -r l; do k=\"${l%% *}\"; printf '%s\\n' \"$l\" >> " + outFile + "; printf 'ACK:%s\\n' \"$k\"; done"},
		PrefixoAck:  "ACK:",
	})
	if err != nil {
		t.Fatalf("IniciarSinkProcesso: %v", err)
	}
	defer sink.Fechar()

	rcp := &runtime.Receptor{
		InstanciaID:        instID,
		VinculoInstanciaID: 77,
		DirEstado:          dirEstado,
		Sink:               sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatalf("Receptor.Iniciar: %v", err)
	}
	defer rcp.Fechar()

	// Entrega 1 -> processo filho real recebe e grava no arquivo.
	resp1, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		Acao:                "entregar",
		InstanciaReceptorID: instID,
		VinculoInstanciaID:  77,
		ChaveOperacao:       "aviso:coord:p1:v1",
		ChavesItens:         []string{"itemA:v1"},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "itemA:v1 instrucao-real-1",
	})
	if err != nil || resp1.Estado != runtime.EntregaEntregue || !strings.Contains(resp1.Evidencia, "pid=") {
		t.Fatalf("B4 entrega real falhou: resp=%+v err=%v", resp1, err)
	}

	// Retry da mesma operação -> recupera recibo persistido sem repetir efeito no processo filho!
	resp2, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		Acao:                "entregar",
		InstanciaReceptorID: instID,
		VinculoInstanciaID:  77,
		ChaveOperacao:       "aviso:coord:p1:v1",
		ChavesItens:         []string{"itemA:v1"},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "itemA:v1 instrucao-real-1",
	})
	if err != nil || resp2.Estado != runtime.EntregaEntregue || resp2.ReciboID != resp1.ReciboID {
		t.Fatalf("retry falhou: resp=%+v err=%v", resp2, err)
	}

	// S12: consulta de recibos sem executar efeito + reagrupamento de lote A+C entrega apenas C.
	recibos, err := runtime.ConsultarRecibosReceptor(ctx, rcp.SocketPath, instID, 77, []string{"itemA:v1", "itemC:v1"})
	if err != nil || recibos["itemA:v1"].Estado != runtime.EntregaEntregue {
		t.Fatalf("S12 ConsultarRecibosReceptor falhou: %+v err=%v", recibos, err)
	}
	respAC, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		Acao:                "entregar",
		InstanciaReceptorID: instID,
		VinculoInstanciaID:  77,
		ChaveOperacao:       "lote-reagrupado-AC",
		ChavesItens:         []string{"itemA:v1", "itemC:v1"},
		TipoOperacao:        "aviso_pendencia",
		Texto:               "itemC:v1 instrucao-real-C",
	})
	if err != nil || respAC.Estado != runtime.EntregaEntregue {
		t.Fatalf("S12 lote reagrupado A+C falhou: %+v err=%v", respAC, err)
	}

	// Confere contagem real no arquivo gravado pelo processo filho: exatamente 2 linhas (1 de A, 1 de C).
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	linhas := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(linhas) != 2 || linhas[0] != "itemA:v1 instrucao-real-1" || linhas[1] != "itemC:v1 instrucao-real-C" {
		t.Fatalf("contagem real no processo filho divergiu: %q", string(raw))
	}
}
