package despacho

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/hcfalso"
)

func TestR3_B3_ExecHerdrCoreAdotaPaneRealNaoConfundeNomeComT(t *testing.T) {
	srv := hcfalso.Novo("core-b3")
	hc := srv.Adaptador("qa", t.TempDir())
	ad := &ExecHerdrCore{
		Core:   hc,
		Parent: "t0",
		LabelsBase: map[string]string{
			"orq.tentativa_id": "tent-b3-1",
			"orq.onda":         "466",
			"orq.us":           "orq/159",
			"orq.papel":        "revisao",
			"orq.rodada":       "3",
		},
	}

	ctx := context.Background()
	_, paneSint, err := ad.CriarTab(ctx, "core-b3", "/tmp", "rev", nil)
	if err != nil || paneSint != "headless:core-b3" {
		t.Fatalf("CriarTab: pane=%q err=%v", paneSint, err)
	}

	// Nome começando com "t" (tg-159_revisor) NÃO pode ser confundido com endereço t<N>!
	if ehAddressHC("tg-159_revisor") {
		t.Fatal("ehAddressHC não deve tratar tg-159_revisor como endereço hc")
	}
	if !ehAddressHC("t1") || !ehAddressHC("t42") {
		t.Fatal("ehAddressHC deveria aceitar t1 e t42")
	}

	stRes, err := ad.StartAgente(ctx, "codex", "tg-159_revisor", paneSint, []string{"--full-auto"})
	if err != nil {
		t.Fatalf("StartAgente: %v", err)
	}
	if len(stRes.Resultados) != 1 || stRes.Resultados[0].Pane != "t1" {
		t.Fatalf("esperado pane real t1, veio %+v", stRes.Resultados)
	}
	// EstadoAgente por nome "tg-159_revisor" deve localizar t1 via ListarTerminais sem dar terminal not found!
	est, err := ad.EstadoAgente(ctx, "tg-159_revisor")
	if err != nil {
		t.Fatalf("EstadoAgente(tg-159_revisor): %v", err)
	}
	if est.Pane != "t1" || est.Sessao != "tent-b3-1" {
		t.Fatalf("esperado pane=t1 sessao=tent-b3-1, veio %+v", est)
	}
}
