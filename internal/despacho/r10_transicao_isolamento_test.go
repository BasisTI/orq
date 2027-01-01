package despacho_test

import (
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/runtime"
)

func TestR10_ClonarParaDespachoIsolaEstadoEHomônimoSemAncoraContinuaRecusado(t *testing.T) {
	orig := &despacho.ExecHerdrCore{
		Cwd:          "/tmp/wt",
		Parent:       "t1",
		OrqBin:       "/usr/bin/orq",
		UsarReceptor: true,
		PrefixoAck:   "ACK:",
		EnvWorker:    map[string]string{"A": "1"},
		LabelsBase: map[string]string{
			"orq.onda":         "1",
			"orq.tentativa_id": "desp-1-r1-t1-abc",
			"orq.papel":        "implementacao",
			"orq.rodada":       "1",
			"orq.agente":       "tg-159_executor",
			"orq.receptor_id":  "rcp-produtor",
			"orq.core_id":      "core-1",
		},
		Vinculo: &central.VinculoInstancia{
			ID:                  1,
			InstanciaReceptorID: "rcp-produtor",
			PaneID:              "t13",
		},
		ChaveEnvio: "despacho:1:orq/159:implementacao:r1:t1",
		Missao: &despacho.IdentidadeMissaoHC{
			TentativaID:         "desp-1-r1-t1-abc",
			InstanciaReceptorID: "rcp-produtor",
		},
	}

	cl := orig.ClonarParaDespacho()
	if cl == orig {
		t.Fatal("ClonarParaDespacho devolveu o mesmo ponteiro")
	}
	if cl.Vinculo != nil || cl.ChaveEnvio != "" || cl.Missao != nil {
		t.Fatalf("clone reteve estado transitório: vinculo=%+v chave=%q missao=%+v", cl.Vinculo, cl.ChaveEnvio, cl.Missao)
	}
	if cl.Cwd != orig.Cwd || cl.Parent != orig.Parent || cl.OrqBin != orig.OrqBin || !cl.UsarReceptor || cl.PrefixoAck != orig.PrefixoAck {
		t.Fatalf("clone não preservou infraestrutura: %+v", cl)
	}
	if cl.LabelsBase["orq.onda"] != "1" {
		t.Fatalf("clone perdeu label base orq.onda: %+v", cl.LabelsBase)
	}
	for _, proibida := range []string{"orq.tentativa_id", "orq.papel", "orq.rodada", "orq.agente", "orq.receptor_id", "orq.core_id"} {
		if _, tem := cl.LabelsBase[proibida]; tem {
			t.Fatalf("clone reteve label de tentativa %q: %+v", proibida, cl.LabelsBase)
		}
	}
	// Mutação no clone não afeta original.
	cl.EnvWorker["A"] = "2"
	if orig.EnvWorker["A"] != "1" {
		t.Fatal("EnvWorker compartilhado entre original e clone")
	}

	// Homônimo vivo de rodada anterior SEM âncora durável em DirEstado NÃO é aceito como antecessor
	// comprovado: AvaliarRetomadaMissao continua recusando com destino_invalido.
	c := novoCenarioR4Desktop(t, "tg-159_executor")
	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address:     "t9",
		PID:         9901,
		CreatedMs:   1700009901,
		State:       "live",
		Reported:    true,
		StatusState: "done",
		Labels: map[string]string{
			"orq.agente":       "tg-159_executor",
			"orq.onda":         "1",
			"orq.us":           "orq/159",
			"orq.papel":        "implementacao",
			"orq.rodada":       "1",
			"orq.tentativa_id": "desp-ant-sem-ancora",
			"orq.receptor_id":  "rcp-falso",
			"orq.core_id":      c.srv.CoreID,
		},
	})
	ad := &despacho.ExecHerdrCore{
		Core: c.hc,
		Missao: &despacho.IdentidadeMissaoHC{
			TentativaID:         "desp-2-r2-t1-novo",
			InstanciaReceptorID: "rcp-novo",
			CoreID:              c.srv.CoreID,
			OndaID:              "1",
			US:                  "orq/159",
			Papel:               "implementacao",
			Rodada:              "2",
			Agente:              "tg-159_executor",
			Harness:             "agy",
		},
	}
	if _, err := ad.AvaliarRetomadaMissao(c.ctx); err == nil {
		t.Fatal("homônimo sem âncora durável deveria ser recusado por AvaliarRetomadaMissao")
	}
	_ = runtime.RuntimeHerdrCore
}
