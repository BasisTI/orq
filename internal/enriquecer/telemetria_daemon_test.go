package enriquecer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type centralTelemetriaFalsa struct {
	api.Central
	reportes []central.ReporteTelemetriaDaemon
	err      error
}

func (c *centralTelemetriaFalsa) ReportarTelemetriaDaemon(_ context.Context, r central.ReporteTelemetriaDaemon) error {
	c.reportes = append(c.reportes, r)
	return c.err
}

func TestTelemetriaDaemonRetryIdempotenteEDegradacaoSilenciosa(t *testing.T) {
	ctx := context.Background()
	tel := NovaTelemetriaDaemon("1.0.0")
	tel.RegistrarErro("herdr")
	tel.RegistrarIntegracao("glab", true, 120*time.Millisecond)

	// 1. Falha transitória mantém o mesmo seq para retry idempotente
	st := &centralTelemetriaFalsa{err: errors.New("rede indisponível")}
	tel.EnviarPendente(ctx, st)
	if len(st.reportes) != 1 || st.reportes[0].Seq != 1 {
		t.Fatalf("primeiro envio inesperado: %+v", st.reportes)
	}
	// Retry bem-sucedido reenvia exatamente seq=1
	st.err = nil
	tel.EnviarPendente(ctx, st)
	if len(st.reportes) != 2 || st.reportes[1].Seq != 1 || st.reportes[1].InstanciaUID != tel.InstanciaUID {
		t.Fatalf("retry não preservou seq=1: %+v", st.reportes)
	}

	// 2. Servidor antigo (operacao_incompativel_versao) desativa silenciosamente
	tel2 := NovaTelemetriaDaemon("1.0.0")
	tel2.RegistrarErro("ci")
	stAntigo := &centralTelemetriaFalsa{err: &output.Error{Code: "operacao_incompativel_versao"}}
	tel2.EnviarPendente(ctx, stAntigo)
	tel2.RegistrarErro("ci")
	tel2.EnviarPendente(ctx, stAntigo)
	if len(stAntigo.reportes) != 1 {
		t.Fatalf("deveria parar de enviar após operacao_incompativel_versao, enviou %d vezes", len(stAntigo.reportes))
	}
}

type centralHerdrFalsa struct {
	api.Central
	reportes []central.ReporteTelemetriaDaemon
}

func (c *centralHerdrFalsa) SnapshotProprio(context.Context, bool) (central.Snapshot, error) {
	return central.Snapshot{}, nil
}
func (c *centralHerdrFalsa) GravarCache(context.Context, string, string, any, *central.Erro) error {
	return nil
}
func (c *centralHerdrFalsa) ReportarTelemetriaDaemon(_ context.Context, r central.ReporteTelemetriaDaemon) error {
	c.reportes = append(c.reportes, r)
	return nil
}

type pulsoFalhaUmaVez struct {
	n int
}

func (p *pulsoFalhaUmaVez) PulsarMaquina(context.Context) (central.Pulso, error) {
	p.n++
	if p.n == 1 {
		return central.Pulso{}, &output.Error{Code: "servidor_indisponivel", Cause: "fora"}
	}
	return central.Pulso{IntervaloMS: 50}, nil
}

type canalFalhaUmaVez struct {
	n int
}

func (c *canalFalhaUmaVez) EsperarAcoes(ctx context.Context, _ int64, _ time.Duration) (central.Acoes, error) {
	c.n++
	if c.n == 1 {
		return central.Acoes{}, &output.Error{Code: "servidor_indisponivel", Cause: "fora"}
	}
	<-ctx.Done()
	return central.Acoes{}, ctx.Err()
}

func TestRegressaoS1ConsultarHerdrHeartbeatECanalAlimentamDelta(t *testing.T) {
	st := &centralHerdrFalsa{}
	tel := NovaTelemetriaDaemon("1.0.0")
	e := &Enriquecedor{
		St:         st,
		F:          Ferramentas{},
		Telemetria: tel,
	}
	_, _ = e.AtualizarHerdr(context.Background())

	// Exercita falha transitória recuperável de heartbeat e canal
	ctxHB, cancelHB := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancelHB()
	d := &Daemon{
		E:          e,
		Pulso:      &pulsoFalhaUmaVez{},
		Canal:      &canalFalhaUmaVez{},
		Reconexao:  10 * time.Millisecond,
		Telemetria: tel,
	}
	_ = d.heartbeat(ctxHB, 1*time.Millisecond)

	ctxCan, cancelCan := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancelCan()
	_ = d.canal(ctxCan, chamados{}, func() {})

	tel.EnviarPendente(context.Background(), st)
	if len(st.reportes) != 1 {
		t.Fatalf("esperava 1 reporte, teve %d", len(st.reportes))
	}
	rep := st.reportes[0]
	if rep.Erros["heartbeat"] < 1 || rep.Erros["canal"] < 1 {
		t.Fatalf("falhas transitórias de heartbeat/canal ausentes no delta: %+v", rep.Erros)
	}
	achouHerdr := false
	for _, it := range rep.Integracoes {
		if it.Integracao == "herdr" && it.Chamadas >= 1 {
			achouHerdr = true
		}
	}
	if !achouHerdr {
		t.Fatalf("chamada a ConsultarHerdr não foi registrada nas integrações do delta: %+v", rep.Integracoes)
	}
}
