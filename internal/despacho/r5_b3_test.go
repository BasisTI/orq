package despacho_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/runtime"
)

// Socket Unix fechado deixado no disco (após morte abrupta) não pode passar por receptor vivo:
// nova seleção retorna SuportaSessao()==false antes da reivindicação (B3 R5).
func TestR5_B3_RetomadaRecusaSocketMortoAntesDaReivindicacao(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-b3-dead-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	inst := runtime.GerarInstanciaID()
	sock := runtime.CaminhoSocketReceptor(dir, inst)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if st, errS := os.Stat(sock); errS != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket morto deveria permanecer no disco: err=%v st=%v", errS, st)
	}

	srv := hcfalso.Novo("core-r5")
	hc := srv.Adaptador("qa", dir)
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t4",
		Labels: map[string]string{
			"orq.agente": "morto-r5", "orq.tentativa_id": "tent-morto-r5",
			"orq.receptor_id": inst, "orq.core_id": "core-r5",
		},
		State: "live", StatusState: "idle", Reported: true,
	})
	ad := &despacho.ExecHerdrCore{Core: hc, UsarReceptor: true, OrqBin: "/tmp/orq-r5"}
	if est, err := ad.EstadoAgente(ctx, "morto-r5"); err != nil || est.Pane != "t4" {
		t.Fatalf("EstadoAgente: est=%+v err=%v", est, err)
	}
	if ok, err := ad.SuportaSessao(ctx); err != nil || ok {
		t.Fatalf("SuportaSessao com socket morto deveria ser false antes da reivindicação: ok=%v err=%v", ok, err)
	}
	if ad.Vinculo != nil {
		t.Fatalf("vínculo não pode ser preenchido com receptor morto: %+v", ad.Vinculo)
	}
	if pr, err := ad.EnviarPrompt(ctx, "morto-r5", "nao-entregar", "tent-morto-r5", 500); err == nil || pr.Sinal != "transporte_sem_garantia_sessao" {
		t.Fatalf("envio para socket morto deveria ser recusado: pr=%+v err=%v", pr, err)
	}
}

// Quando o receptor não responde à sonda viva dentro do prazo do StartAgente, e.Vinculo
// permanece nil e SuportaSessao()==false (B3 R5).
func TestR5_B3_StartTimeoutSemSocketNaoPreencheVinculo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("/tmp", "rcp-r5-b3-start-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	srv := hcfalso.Novo("core-r5-start")
	srv.RunStatus = "idle"
	srv.RunReported = true
	hc := srv.Adaptador("qa", dir)
	ad := &despacho.ExecHerdrCore{
		Core:         hc,
		UsarReceptor: true,
		OrqBin:       "/tmp/orq-r5-nao-existe",
		LabelsBase:   map[string]string{"orq.onda": "466"},
	}
	if _, err := ad.StartAgente(ctx, "codex", "agente-r5", "", nil); err == nil {
		t.Fatal("StartAgente deveria falhar quando o socket do receptor não responde à sonda viva")
	} else if !strings.Contains(err.Error(), "receptor") {
		t.Fatalf("erro do start deveria indicar receptor indisponível: %v", err)
	}
	if ad.Vinculo != nil {
		t.Fatalf("e.Vinculo deve permanecer nil no timeout do receptor: %+v", ad.Vinculo)
	}
	if ok, err := ad.SuportaSessao(ctx); err != nil || ok {
		t.Fatalf("SuportaSessao deve ser false após start sem receptor: ok=%v err=%v", ok, err)
	}
}
