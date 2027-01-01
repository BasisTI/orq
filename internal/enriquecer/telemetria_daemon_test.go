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
