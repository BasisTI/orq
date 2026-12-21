package pendencias

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/herdrfalso/falsotest"
	"github.com/BasisTI/orq/internal/output"
)

// semEscrita é o servidor que lê mas não grava as marcas de aviso (banco só de leitura, versão
// defasada).
type semEscrita struct {
	api.Central
	falhando bool
}

func (s *semEscrita) erro() error {
	return &output.Error{Code: "banco_somente_leitura", Cause: "teste"}
}

func (s *semEscrita) MarcarAvisada(ctx context.Context, a central.Aviso) error {
	if s.falhando {
		return s.erro()
	}
	return s.Central.MarcarAvisada(ctx, a)
}

func (s *semEscrita) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error {
	if s.falhando {
		return s.erro()
	}
	return s.Central.ConfirmarEntregaAvisos(ctx, emissor, itens, status, motivo)
}

func (s *semEscrita) MarcarMensagemAvisada(ctx context.Context, id int64) error {
	if s.falhando {
		return s.erro()
	}
	return s.Central.MarcarMensagemAvisada(ctx, id)
}

// Aviso entregue cuja marcação falha não volta ao coordenador a cada ciclo: só a marcação é
// repetida, até passar.
func TestAvisoEntregueNaoRepeteEnquantoAMarcaFalha(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord", "idle")
	st := &semEscrita{Central: a.st, falhando: true}
	s := servicoCom(t, a, herdrAvisador(h))
	s.St = st

	a.grava(worker+"decisao-yaml.md", decisao)
	if _, err := a.st.EnviarMensagem(ctx, ondaDe(t, a), "pergunta", "cedric"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := s.Ciclo(ctx); err == nil || output.AsError(err).Code != "banco_somente_leitura" {
			t.Fatalf("o erro da marcação tem de voltar: %v", err)
		}
	}
	ps := h.Prompts("wA:p1")
	if len(ps) != 2 || !strings.Contains(ps[0], "aberta") || !strings.Contains(ps[1], "orq msg ver") {
		t.Fatalf("prompts com a marcação falhando = %q", ps)
	}
	st.falhando = false
	for range 2 {
		if err := s.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
	}
	av, err := a.st.AvisosPendentes(ctx)
	ms, errM := a.st.MensagensParaAvisar(ctx)
	if err != nil || errM != nil || len(av) != 0 || len(ms) != 0 || len(h.Prompts("wA:p1")) != 2 {
		t.Fatalf("depois da volta: avisos %+v, mensagens %+v, prompts %q (%v %v)", av, ms, h.Prompts("wA:p1"), err, errM)
	}
}
