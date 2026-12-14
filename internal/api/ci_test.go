package api_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

func TestAPICIRoundTrip(t *testing.T) {
	ctx := context.Background()
	_, cli, _ := novo(t)

	mrURL := "https://gitlab.example/basis/orq/-/merge_requests/143"
	sha := "1111111122222222333333334444444455555555"

	ass, err := cli.AssinarCI(ctx, nil, central.AssinaturaCI{
		MRURL:     mrURL,
		Assinante: "coord-1",
	})
	if err != nil {
		t.Fatalf("AssinarCI: %v", err)
	}
	if ass.Forja != central.ForjaGitLab || ass.MRIID != 143 || !ass.Ativa {
		t.Fatalf("AssinarCI = %+v", ass)
	}

	lista, err := cli.ListarAssinaturasCI(ctx, central.FiltroAssinaturasCI{SoAtivas: true})
	if err != nil || len(lista) != 1 {
		t.Fatalf("ListarAssinaturasCI: len=%d err=%v", len(lista), err)
	}

	obs, err := cli.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		MRURL:          mrURL,
		SHA:            sha,
		PipelineID:     900,
		PipelineSource: "merge_request_event",
		PipelineStatus: "running",
		EstadoAceite:   central.EstadoAceitePendente,
	})
	if err != nil || obs.PipelineID != 900 {
		t.Fatalf("RegistrarObservacaoCI: obs=%+v err=%v", obs, err)
	}

	motivo := "script_failure"
	sig, criado, err := cli.RegistrarSinalCI(ctx, central.SinalCI{
		MRURL:          mrURL,
		PipelineID:     900,
		PipelineStatus: "running",
		PipelineSource: "merge_request_event",
		SHA:            sha,
		Job:            "check-quality",
		JobID:          1001,
		Tentativa:      1,
		Status:         "failed",
		FailureReason:  &motivo,
		WebURL:         "https://gitlab.example/basis/orq/-/jobs/1001",
	})
	if err != nil || !criado || sig.ID == 0 {
		t.Fatalf("RegistrarSinalCI: criado=%v sig=%+v err=%v", criado, sig, err)
	}

	avisos, err := cli.AvisosCIPendentes(ctx)
	if err != nil || len(avisos) != 1 || avisos[0].Assinante != "coord-1" {
		t.Fatalf("AvisosCIPendentes: %+v err=%v", avisos, err)
	}
	if err := cli.RegistrarFalhaAvisoCI(ctx, sig.ID, "coord-1", "ocupado"); err != nil {
		t.Fatalf("RegistrarFalhaAvisoCI: %v", err)
	}
	if err := cli.MarcarAvisoCIEntregue(ctx, sig.ID, "coord-1"); err != nil {
		t.Fatalf("MarcarAvisoCIEntregue: %v", err)
	}

	sinais, err := cli.ListarSinaisCI(ctx, central.FiltroSinaisCI{MRURL: mrURL})
	if err != nil || len(sinais) != 1 {
		t.Fatalf("ListarSinaisCI: len=%d err=%v", len(sinais), err)
	}

	met, err := cli.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitLab})
	if err != nil || met.Resumo.TotalObservacoes != 1 || met.Resumo.TotalSinais != 1 {
		t.Fatalf("ConsultarMetricasCI: %+v err=%v", met, err)
	}

	if err := cli.CancelarAssinaturaCI(ctx, nil, central.ForjaGitLab, "gitlab.example", "basis/orq", 143, "coord-1"); err != nil {
		t.Fatalf("CancelarAssinaturaCI: %v", err)
	}
}
