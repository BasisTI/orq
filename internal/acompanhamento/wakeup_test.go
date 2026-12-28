package acompanhamento_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/herdrfalso/falsotest"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/refs"
)

type storeFalhaConfirmacao struct {
	api.Central
	falhando bool
}

func (s *storeFalhaConfirmacao) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error {
	if s.falhando && status == central.StatusAvisoEntregue {
		return errors.New("falha simulada ao confirmar entrega")
	}
	return s.Central.ConfirmarEntregaAvisos(ctx, emissor, itens, status, motivo)
}

func prepararOndaComEntrega(t *testing.T, ref int, paneCoord string) (api.Central, central.Coordenador, central.Onda, refs.US) {
	t.Helper()
	ctx := context.Background()
	srv := novoServidorTeste(t)
	st := srv.Cliente
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome:    "coord-wakeup",
		Pane:    paneCoord,
		Projeto: "orq",
		Modelo:  "gemini-4-neon-medium",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: ref}
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda Wakeup",
		Nome:   "onda-wakeup",
		US:     []refs.US{u},
	})
	if err != nil {
		t.Fatal(err)
	}
	resv, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           "executor",
		Papel:            "implementacao",
		Dono:             coord.Nome,
		ChaveIdempotente: "resv-wakeup-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID:         o.ID,
		US:             &u,
		Ciclo:          1,
		Rodada:         1,
		Papel:          "implementacao",
		ReservaID:      resv.ID,
		ReservaGeracao: resv.Geracao,
		Tipo:           central.TipoEventoRelatorioEntregue,
		OcorridoEm:     time.Now().UTC().Format(time.RFC3339),
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash:  strings.Repeat("a", 64),
			RelatorioPapel: "implementacao",
			SHAAlvo:        strings.Repeat("b", 40),
			VersaoEntrega:  1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, coord, o, u
}

func herdrAvisadorTeste(f *falsotest.Falso) pendencias.Herdr {
	return pendencias.Herdr{F: enriquecer.Ferramentas{Env: func(k string) string {
		if k == "ORQ_HERDR_BIN" {
			return f.Bin
		}
		return ""
	}}}
}

func TestDespertadorEntregaWorkingBackoffEReinicioSemDuplicata(t *testing.T) {
	ctx := context.Background()
	st, _, _, u := prepararOndaComEntrega(t, 186, "wA:p1")
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord-wakeup", "working")

	agora := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	dirEstado := t.TempDir()
	stFalha := &storeFalhaConfirmacao{Central: st, falhando: true}

	desp := &acompanhamento.Despertador{
		St:          stFalha,
		Av:          herdrAvisadorTeste(h),
		DirEstado:   dirEstado,
		Emissor:     "daemon-1",
		BackoffBase: 2 * time.Second,
		BackoffMax:  16 * time.Second,
		Now:         func() time.Time { return agora },
		Log:         t.Logf,
	}

	// 1. Corrida working: não envia prompt e ativa backoff (2s).
	if err := desp.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo working 1: %v", err)
	}
	if ps := h.Prompts("wA:p1"); len(ps) != 0 {
		t.Fatalf("não deveria enviar prompt com coordenador working: %q", ps)
	}

	// Dentro da janela de backoff (agora + 1s), mesmo que fique idle, aguarda o backoff.
	h.AgenteFixo("wA:p1", "coord-wakeup", "idle")
	agora = agora.Add(1 * time.Second)
	if err := desp.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo dentro do backoff: %v", err)
	}
	if ps := h.Prompts("wA:p1"); len(ps) != 0 {
		t.Fatalf("deveria respeitar janela de backoff antes de reenviar: %q", ps)
	}

	// Após vencer o backoff (agora + 2s), envia o prompt! A confirmação falha propositalmente.
	agora = agora.Add(2 * time.Second)
	if err := desp.Ciclo(ctx); err == nil {
		t.Fatal("esperava erro simulado na confirmação de entrega")
	}
	ps := h.Prompts("wA:p1")
	if len(ps) != 1 || !strings.Contains(ps[0], "entrega pendente") || !strings.Contains(ps[0], "orq/186") {
		t.Fatalf("prompts inesperados após liberar backoff: %q", ps)
	}

	// 2. Simula reinício do daemon (nova instância, novo emissor, mesmo DirEstado) com Central recuperada.
	stFalha.falhando = false
	despReinicio := &acompanhamento.Despertador{
		St:          stFalha,
		Av:          herdrAvisadorTeste(h),
		DirEstado:   dirEstado,
		Emissor:     "daemon-2",
		BackoffBase: 2 * time.Second,
		BackoffMax:  16 * time.Second,
		Now:         func() time.Time { return agora.Add(10 * time.Second) },
		Log:         t.Logf,
	}
	for range 3 {
		if err := despReinicio.Ciclo(ctx); err != nil {
			t.Fatalf("ciclo pós-reinício: %v", err)
		}
	}
	// Nenhum prompt duplicado após o reinício!
	if ps2 := h.Prompts("wA:p1"); len(ps2) != 1 {
		t.Fatalf("reinício duplicou prompt: %q", ps2)
	}
	// Regressão Menor R1 (reconciliacao_recibo): status durável na Central deve ser entregue
	// (nunca reservada nem incerta) mesmo quando o daemon reinicia com outro emissor.
	avisos, err := st.ListarAvisosEntrega(ctx, &u, "")
	if err != nil || len(avisos) == 0 {
		t.Fatalf("ListarAvisosEntrega: %+v err=%v", avisos, err)
	}
	achouEntregue := false
	for _, a := range avisos {
		if a.TipoEfeito == central.TipoEfeitoResumoMudanca && a.Status == central.StatusAvisoEntregue {
			achouEntregue = true
		}
	}
	if !achouEntregue {
		t.Fatalf("esperava status durável %q após reconciliação com novo emissor, veio %+v", central.StatusAvisoEntregue, avisos)
	}
}

type storePaginadoEntregas struct {
	api.Central
	chamadas int
	ent101   central.EntregaOnda
}

func (s *storePaginadoEntregas) ReconciliarEntregasOnda(ctx context.Context, p central.PedidoEntregas) (central.QuadroEntregas, error) {
	s.chamadas++
	if p.Desde == 0 {
		entregas := make([]central.EntregaOnda, 100)
		for i := range entregas {
			entregas[i] = central.EntregaOnda{
				Seq: int64(i + 1), US: "orq/186", Ciclo: 1, Rodada: 1, Papel: "implementacao", Situacao: "ja_tratada",
			}
		}
		return central.QuadroEntregas{Historia: "h-pag-1", Marco: 101, Entregas: entregas, Proxima: 100}, nil
	}
	if p.Desde == 100 && p.Historia == "h-pag-1" && p.Marco == 101 {
		return central.QuadroEntregas{Historia: "h-pag-1", Marco: 101, Entregas: []central.EntregaOnda{s.ent101}, Proxima: 0}, nil
	}
	return central.QuadroEntregas{Historia: "h-pag-1", Marco: 101}, nil
}

// Regressão Sério R1 (paginacao_entregas):
// Onda com 100 eventos já tratados na primeira página e entrega 101 pendente na página seguinte
// deve acordar o coordenador exatamente uma vez.
func TestDespertadorPaginacaoEntrega101(t *testing.T) {
	ctx := context.Background()
	st, _, _, _ := prepararOndaComEntrega(t, 186, "wA:p1")
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord-wakeup", "idle")

	stPag := &storePaginadoEntregas{
		Central: st,
		ent101: central.EntregaOnda{
			Seq: 101, US: "orq/186", Ciclo: 1, Rodada: 2, Papel: "revisao", Situacao: "pendente_avaliacao",
		},
	}
	desp := &acompanhamento.Despertador{
		St:        stPag,
		Av:        herdrAvisadorTeste(h),
		DirEstado: t.TempDir(),
		Emissor:   "daemon-pag",
		Log:       t.Logf,
	}
	if err := desp.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo paginado 1: %v", err)
	}
	if stPag.chamadas != 2 {
		t.Fatalf("esperava 2 páginas consultadas, houve %d", stPag.chamadas)
	}
	ps := h.Prompts("wA:p1")
	if len(ps) != 1 || !strings.Contains(ps[0], "r2 revisao") {
		t.Fatalf("entrega 101 não acordou coordenador: %q", ps)
	}
	// Segundo ciclo não duplica.
	if err := desp.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo paginado 2: %v", err)
	}
	if len(h.Prompts("wA:p1")) != 1 {
		t.Fatalf("entrega 101 duplicou prompt: %q", h.Prompts("wA:p1"))
	}
}

func TestPendenciasBackoffCorridaWorking(t *testing.T) {
	ctx := context.Background()
	srvTeste := novoServidorTeste(t)
	st := srvTeste.Cliente
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord-bo", "working")

	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome:    "coord-bo",
		Pane:    "wA:p1",
		Projeto: "orq",
		Modelo:  "gemini-4-neon-medium",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 186}
	if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "Onda BO", Nome: "onda-bo", US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	p, err := st.AbrirPendencia(ctx, &coord, u, "decisao", "Confirmar backoff", "wA:p2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: u, Numero: p.Numero}, central.Resposta{Texto: "pode seguir", Por: "ana"}); err != nil {
		t.Fatal(err)
	}

	agora := time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC)
	srv := &pendencias.Servico{
		St:          st,
		Av:          herdrAvisadorTeste(h),
		DirEstado:   t.TempDir(),
		BackoffBase: 2 * time.Second,
		BackoffMax:  16 * time.Second,
		Now:         func() time.Time { return agora },
		Log:         t.Logf,
	}

	// Coordenador working -> ativa backoff.
	if err := srv.Avisar(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 0 {
		t.Fatalf("enviou prompt com coordenador working")
	}

	// Dentro da janela -> não tenta.
	h.AgenteFixo("wA:p1", "coord-bo", "done")
	agora = agora.Add(1 * time.Second)
	if err := srv.Avisar(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 0 {
		t.Fatalf("não respeitou backoff antes da janela vencer")
	}

	// Após janela vencer -> entrega exatamente 1 prompt.
	agora = agora.Add(2 * time.Second)
	if err := srv.Avisar(ctx); err != nil {
		t.Fatal(err)
	}
	ps := h.Prompts("wA:p1")
	if len(ps) != 1 || !strings.Contains(ps[0], "pendência P1 respondida") {
		t.Fatalf("esperava 1 prompt de resposta de pendência, veio %q", ps)
	}
}
