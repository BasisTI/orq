package despacho_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// storeMudaParaWorkingNaReivindicacao intercepta ReivindicarEnvioDespacho para simular
// a corrida exata da R8/R9: o worker muda de idle para working (ou reported=false) após
// a reivindicação na Central e antes de EnviarPrompt, mantendo a mesma identidade física.
type storeMudaParaWorkingNaReivindicacao struct {
	*central.Store
	mu       sync.Mutex
	disparou bool
	onReiv   func()
}

func (s *storeMudaParaWorkingNaReivindicacao) ReivindicarEnvioDespacho(ctx context.Context, coord *central.Coordenador, u refs.US, p central.PedidoEnvioDespacho) (central.ResultadoEnvioDespacho, error) {
	res, err := s.Store.ReivindicarEnvioDespacho(ctx, coord, u, p)
	if err == nil {
		s.mu.Lock()
		if !s.disparou && s.onReiv != nil {
			s.disparou = true
			fn := s.onReiv
			s.mu.Unlock()
			fn()
			return res, nil
		}
		s.mu.Unlock()
	}
	return res, err
}

func TestR9_DespachoRecusaWorkerQuePassouAWorkingEntreReivindicacaoEEnvio(t *testing.T) {
	for _, caso := range []struct {
		nome     string
		reported bool
		status   string
	}{
		{nome: "transita_para_working", reported: true, status: "working"},
		{nome: "transita_para_inconclusivo_reported_false", reported: false, status: ""},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			c := novoCenarioR4Desktop(t, "tg-148_executor")
			_, _, tm := prepararLancamentoParcialP2(t, c)
			tm.Reported = true
			tm.StatusState = "idle"
			definirEstadoTerminalFalso(c, tm)

			stCorrida := &storeMudaParaWorkingNaReivindicacao{
				Store: c.st,
				onReiv: func() {
					tmBusy := tm
					tmBusy.Reported = caso.reported
					tmBusy.StatusState = caso.status
					definirEstadoTerminalFalso(c, tmBusy)
				},
			}
			adCorrida := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			res, err := despacho.ExecutarDespacho(c.ctx, stCorrida, &c.coord, c.adaptadores(adCorrida), c.opts)
			if err == nil {
				t.Fatalf("esperava recusa pré-envio quando worker mudou para %s/%v, obteve sucesso: %+v", caso.status, caso.reported, res)
			}
			if cod := output.AsError(err).Code; cod != "envio_recusado_pre_envio" && !strings.Contains(err.Error(), "recusado_bloqueado") {
				t.Fatalf("código inesperado: code=%q err=%v", cod, err)
			}
			if c.sink.total() != 0 {
				t.Fatalf("worker ocupado/inconclusivo recebeu %d entregas (esperava 0)", c.sink.total())
			}

			// Recomeço seguro quando o worker volta a idle: entrega exatamente 1 vez!
			tm.Reported = true
			tm.StatusState = "idle"
			definirEstadoTerminalFalso(c, tm)
			adRetry := &despacho.ExecHerdrCore{Core: c.hc, Cwd: c.opts.WorktreeDir}
			resOK, errOK := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, c.adaptadores(adRetry), c.opts)
			if errOK != nil || resOK.EstadoFinal != central.DespachoEnviado || c.sink.total() != 1 {
				t.Fatalf("recomeço seguro após voltar a idle falhou: res=%+v err=%v consumos=%d", resOK, errOK, c.sink.total())
			}
		})
	}
}
