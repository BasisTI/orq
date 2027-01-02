package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

type storeObservabilidadeFalso struct {
	eventos []central.EnvioWorkerEvento
	err     error
}

func (s *storeObservabilidadeFalso) RegistrarWorker(context.Context, central.WorkerRegistro) (central.WorkerSessao, error) {
	return central.WorkerSessao{}, nil
}
func (s *storeObservabilidadeFalso) AtualizarWorker(context.Context, central.WorkerAtualizacao) (central.WorkerSessao, error) {
	return central.WorkerSessao{}, nil
}
func (s *storeObservabilidadeFalso) ConsultarWorkerAtivo(context.Context, central.FiltroWorkerAtivo) (*central.WorkerSessao, error) {
	return nil, nil
}
func (s *storeObservabilidadeFalso) ListarWorkersAtivos(context.Context, central.FiltroWorkers) ([]central.WorkerSessao, error) {
	return nil, nil
}
func (s *storeObservabilidadeFalso) RegistrarEnvioWorker(_ context.Context, e central.EnvioWorkerEvento) error {
	s.eventos = append(s.eventos, e)
	return s.err
}

type backendEnvioFalso struct {
	Backend
	res ResultadoEnviar
	err error
}

func (b *backendEnvioFalso) Nome() string { return BackendHerdr }
func (b *backendEnvioFalso) Enviar(context.Context, OpcoesEnviar) (ResultadoEnviar, error) {
	return b.res, b.err
}

func TestEnviarReportaBestEffortSucessoEFalhasSemMudarExitCode(t *testing.T) {
	st := &storeObservabilidadeFalso{err: errors.New("central offline")}
	srv := &Servico{
		Store: st,
		Backends: map[string]Backend{
			BackendHerdr: &backendEnvioFalso{
				res: ResultadoEnviar{
					Worker:    WorkerInfo{Nome: "w1", Estado: EstadoWorking, Harness: "agy"},
					Sinal:     "entregue",
					DuracaoMs: 55,
				},
			},
		},
	}

	// Sucesso mesmo com a Central retornando erro no reporte best-effort
	r := srv.Enviar(context.Background(), BackendHerdr, 10, "w1", OpcoesEnviar{Texto: "prompt secreto"})
	if r.ExitCode != ExitOK || !r.Envelope.OK {
		t.Fatalf("esperava ExitOK mesmo com Central offline, got exit=%d", r.ExitCode)
	}
	if len(st.eventos) != 1 || st.eventos[0].Sinal != "entregue" || !st.eventos[0].OK {
		t.Fatalf("evento de sucesso não registrado: %+v", st.eventos)
	}

	// Falha recusado_bloqueado mantém exit code original e reporta o sinal
	srv.Backends[BackendHerdr] = &backendEnvioFalso{
		err: &ErroBackend{Codigo: "recusado_bloqueado", Mensagem: "bloqueado", ExitCode: ExitRecusado},
	}
	rFail := srv.Enviar(context.Background(), BackendHerdr, 10, "w1", OpcoesEnviar{Texto: "prompt secreto"})
	if rFail.ExitCode != ExitRecusado || rFail.Envelope.Sinal != "recusado_bloqueado" {
		t.Fatalf("exit code alterado: %+v", rFail)
	}
	if len(st.eventos) != 2 || st.eventos[1].Sinal != "recusado_bloqueado" || st.eventos[1].OK {
		t.Fatalf("evento de falha não registrado: %+v", st.eventos)
	}
}

type storeTravadaFalsa struct {
	storeObservabilidadeFalso
}

func (s *storeTravadaFalsa) RegistrarEnvioWorker(ctx context.Context, _ central.EnvioWorkerEvento) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestRegressaoS3CentralTravadaNaoBloqueiaEnviar(t *testing.T) {
	srv := &Servico{
		Store: &storeTravadaFalsa{},
		Backends: map[string]Backend{
			BackendHerdr: &backendEnvioFalso{
				res: ResultadoEnviar{
					Worker:    WorkerInfo{Nome: "w1", Estado: EstadoWorking, Harness: "agy"},
					Sinal:     "entregue",
					DuracaoMs: 12,
				},
			},
		},
	}
	ini := time.Now()
	r := srv.Enviar(context.Background(), BackendHerdr, 10, "w1", OpcoesEnviar{Texto: "oi"})
	dur := time.Since(ini)
	if r.ExitCode != ExitOK || !r.Envelope.OK {
		t.Fatalf("esperava ExitOK mesmo com Central travada, got exit=%d", r.ExitCode)
	}
	if dur >= 500*time.Millisecond {
		t.Fatalf("Enviar bloqueou por %s esperando telemetria best-effort (limite < 500ms)", dur)
	}
}
