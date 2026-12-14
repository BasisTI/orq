package cli

import (
	"encoding/json"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestCLICIObservacaoAssinaturasSinaisEMetricas(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "coord-ci", "--projeto", "orq")

	mrURL := "https://gitlab.example/basis/orq/-/merge_requests/143"

	// Assina com o coordenador corrente e com um segundo assinante explícito.
	var a1 central.AssinaturaCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "assinar", mrURL)), &a1); err != nil {
		t.Fatal(err)
	}
	if a1.Assinante != "coord-ci" || a1.Forja != central.ForjaGitLab || a1.MRIID != 143 || !a1.Ativa {
		t.Fatalf("a1 = %+v", a1)
	}

	var a2 central.AssinaturaCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "assinar", mrURL, "--assinante", "coord-2", "--jobs-obrigatorios", "check-quality")), &a2); err != nil {
		t.Fatal(err)
	}
	if a2.Assinante != "coord-2" || a2.JobsObrigatorios != "check-quality" {
		t.Fatalf("a2 = %+v", a2)
	}

	var assinaturas []central.AssinaturaCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "assinaturas", "--mr", mrURL)), &assinaturas); err != nil {
		t.Fatal(err)
	}
	if len(assinaturas) != 2 {
		t.Fatalf("assinaturas = %d, quer 2", len(assinaturas))
	}

	var sinais []central.SinalCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "sinais", "--mr", mrURL)), &sinais); err != nil {
		t.Fatal(err)
	}
	if len(sinais) != 0 {
		t.Fatalf("esperava 0 sinais iniciais, veio %d", len(sinais))
	}

	var met central.RelatorioMetricasCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "metricas", "--forja", "gitlab")), &met); err != nil {
		t.Fatal(err)
	}
	if met.Resumo.TotalObservacoes != 0 {
		t.Fatalf("metricas iniciais = %+v", met.Resumo)
	}

	ok(t, env, "ci", "cancelar", mrURL, "--assinante", "coord-2")
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "assinaturas", "--mr", mrURL)), &assinaturas); err != nil {
		t.Fatal(err)
	}
	if len(assinaturas) != 1 || assinaturas[0].Assinante != "coord-ci" {
		t.Fatalf("assinaturas após cancelamento = %+v", assinaturas)
	}
}
