package acompanhamento_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

const (
	sha40A = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sha40B = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sha40C = "cccccccccccccccccccccccccccccccccccccccc"
)

func hashHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

type servidorTeste struct {
	URL     string
	Token   string
	Cliente *api.Cliente
	Store   *central.Store
}

type credFixa string

func (c credFixa) Token(context.Context, string) (string, error) { return string(c), nil }

func novoServidorTeste(t *testing.T) servidorTeste {
	t.Helper()
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario: %v", err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-acomp")
	if err != nil {
		t.Fatalf("GerarTokenMaquina: %v", err)
	}
	cli, err := api.Novo(srvURL, api.Opcoes{Credencial: credFixa(tok.Token)})
	if err != nil {
		t.Fatalf("api.Novo: %v", err)
	}
	return servidorTeste{URL: srvURL, Token: tok.Token, Cliente: cli, Store: st}
}

func novaStoreComOnda(t *testing.T, usRefs ...string) (*central.Store, central.Coordenador, central.Onda) {
	t.Helper()
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-t", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	if len(usRefs) == 0 {
		usRefs = []string{"orq/149"}
	}
	var lista []refs.US
	for _, raw := range usRefs {
		u, err := refs.ParseUS(raw)
		if err != nil {
			t.Fatalf("ParseUS(%s): %v", raw, err)
		}
		lista = append(lista, u)
	}
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome:   "onda-acomp",
		Titulo: "Onda Teste #149",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     lista,
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	return st, coord, o
}

// ============================================================================
// T1 — Desconexão e retomada por cursor persistente (zero perda, zero duplicata)
// ============================================================================
func TestAcompanhamentoT1_DesconexaoERetomadaCursor(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := context.Background()
	coord, err := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "c-t1", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u149 := refs.US{Projeto: "orq", Ref: 149}
	onda, err := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "t1", Titulo: "T1", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u149},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	p1, err := srv.Cliente.AbrirPendencia(ctx, &coord, u149, "duvida", "Pergunta T1", "w1:p2")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}

	// 1. Primeira leitura inicial (reconciliação + oferta do cursor).
	r0, err := srv.Cliente.EsperarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t1", OndaID: onda.ID, OferecerLote: true,
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("EsperarAcompanhamento inicial: %v", err)
	}
	if !r0.ReconciliacaoNecessaria || r0.ResumoReconciliado == nil {
		t.Fatalf("esperava reconciliação inicial, veio: %+v", r0)
	}

	// 2. Inicia long-polling e cancela a conexão no meio enquanto um evento chega.
	ctxCortado, cancelar := context.WithTimeout(ctx, 150*time.Millisecond)
	_, _ = srv.Cliente.EsperarAcompanhamento(ctxCortado, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: r0.GeracaoHistoria, OferecerLote: true,
	}, 5*time.Second)
	cancelar()

	// Emite evento após desconexão.
	if _, err := srv.Cliente.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p1.Numero}, central.Resposta{Texto: "ok", Por: "local"}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}

	// 3. Reconecta: recebe evento sem perda e testa recusa de confirmação acima do oferecido (--cursor 900).
	r1, err := srv.Cliente.EsperarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: r0.GeracaoHistoria, OferecerLote: true,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("EsperarAcompanhamento reconexão: %v", err)
	}
	if len(r1.Eventos) != 1 || r1.Eventos[0].Tipo != central.TipoEventoPendenciaRespondida {
		t.Fatalf("esperava 1 pendencia_respondida, veio: %+v", r1.Eventos)
	}
	if _, err := srv.Cliente.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: r1.GeracaoHistoria,
		EsperadoSeq: r1.CursorConfirmado, ConfirmarSeq: 900, LoteID: r1.LoteID,
	}); err == nil || output.AsError(err).Code != "cursor_acima_do_oferecido" {
		t.Fatalf("deveria recusar confirmar acima do oferecido, veio: %v", err)
	}

	// 4. Simula queda ANTES de confirmar: releitura reapresenta exatamente o mesmo evento_uid.
	rReap, err := srv.Cliente.EsperarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: r1.GeracaoHistoria, OferecerLote: true,
	}, 2*time.Second)
	if err != nil || len(rReap.Eventos) != 1 || rReap.Eventos[0].EventoUID != r1.Eventos[0].EventoUID {
		t.Fatalf("reapresentação deveria manter o mesmo evento_uid: %+v err=%v", rReap.Eventos, err)
	}

	// 5. Confirma explicitamente o prefixo oferecido e repete (idempotência após perda de resposta).
	conf1, err := srv.Cliente.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: rReap.GeracaoHistoria,
		EsperadoSeq: rReap.CursorConfirmado, ConfirmarSeq: rReap.OferecidoAteSeq, LoteID: rReap.LoteID,
	})
	if err != nil || !conf1.Alterado || conf1.UltimoSeq != rReap.OferecidoAteSeq {
		t.Fatalf("confirmacao falhou: %+v err=%v", conf1, err)
	}
	confDup, err := srv.Cliente.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "coord-t1", OndaID: onda.ID, GeracaoHistoria: rReap.GeracaoHistoria,
		EsperadoSeq: rReap.CursorConfirmado, ConfirmarSeq: rReap.OferecidoAteSeq, LoteID: rReap.LoteID,
	})
	if err != nil || confDup.Alterado {
		t.Fatalf("repetição exata deveria ser inerte: %+v err=%v", confDup, err)
	}
}

// ============================================================================
// T2 — Reinício de consumidor/daemon/servidor e troca de história pós-restauração
// ============================================================================
func TestAcompanhamentoT2_ReinicioETrocaHistoria(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}

	// Grava evento 1 e confirma cursor.
	p1, err := st.AbrirPendencia(ctx, &coord, u149, "duvida", "P1", "w1:p2")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p1.Numero}, central.Resposta{Texto: "resp1", Por: "local"}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}
	r1, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t2", OndaID: onda.ID, OferecerLote: true,
	})
	if err != nil || len(r1.Eventos) != 1 {
		t.Fatalf("r1: %+v err=%v", r1, err)
	}
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "coord-t2", OndaID: onda.ID, GeracaoHistoria: r1.GeracaoHistoria,
		EsperadoSeq: r1.CursorConfirmado, ConfirmarSeq: r1.OferecidoAteSeq, LoteID: r1.LoteID,
	}); err != nil {
		t.Fatalf("ConfirmarCursor: %v", err)
	}

	// Simula restauração com renovação de história e max_seq maior que o cursor antigo.
	histNova, err := st.RenovarHistoriaAcompanhamento(ctx)
	if err != nil || histNova == r1.GeracaoHistoria {
		t.Fatalf("RenovarHistoria: %q err=%v", histNova, err)
	}
	p2, _ := st.AbrirPendencia(ctx, &coord, u149, "duvida", "P2", "w1:p2")
	_, _ = st.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p2.Numero}, central.Resposta{Texto: "resp2", Por: "local"})

	// Confirmação com história antiga deve ser recusada.
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "coord-t2", OndaID: onda.ID, GeracaoHistoria: r1.GeracaoHistoria,
		EsperadoSeq: r1.OferecidoAteSeq, ConfirmarSeq: r1.OferecidoAteSeq, LoteID: r1.LoteID,
	}); err == nil || output.AsError(err).Code != "historia_alterada" {
		t.Fatalf("esperava historia_alterada, veio: %v", err)
	}

	// Releitura detecta troca de história mesmo com max_seq > cursor antigo e reconcilia sem perder eventos.
	r2, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "coord-t2", OndaID: onda.ID, GeracaoHistoria: r1.GeracaoHistoria, OferecerLote: true,
	})
	if err != nil {
		t.Fatalf("r2: %v", err)
	}
	if !r2.ReconciliacaoNecessaria || !r2.LacunaHistorico || r2.MotivoReconciliacao != "historia_alterada" || r2.ResumoReconciliado == nil {
		t.Fatalf("esperava reconciliação por historia_alterada: %+v", r2)
	}
	if len(r2.Eventos) < 2 {
		t.Fatalf("esperava recuperar histórico completo após troca de história, veio %d eventos", len(r2.Eventos))
	}
}

// ============================================================================
// T3 & T4 — Eventos simultâneos, dois leitores, paginação e deduplicação
// ============================================================================
func TestAcompanhamentoT3T4_SimultaneosDuplicadosEPaginacao(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}

	// Emissão concorrente de 3 fatos distintos + 5 replays duplicados do mesmo relatório.
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var errs []error
	recErr := func(err error) {
		if err != nil {
			errMu.Lock()
			errs = append(errs, err)
			errMu.Unlock()
		}
	}

	relHash := hashHex("relatorio-concorrente-r1")
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: onda.ID, US: &u149, Ciclo: 1, Rodada: 1, Papel: "implementacao",
				Tipo: central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: relHash, RelatorioPapel: "implementacao", SHAAlvo: sha40A,
				},
			})
			recErr(err)
		}()
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		p, err := st.AbrirPendencia(ctx, &coord, u149, "duvida", "Concorrente", "w1:p2")
		if err != nil {
			recErr(err)
			return
		}
		_, err = st.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p.Numero}, central.Resposta{Texto: "ok", Por: "local"})
		recErr(err)
	}()
	go func() {
		defer wg.Done()
		mrURL := "https://github.com/BasisTI/orq/pull/999"
		_, _, err := st.AdicionarMR(ctx, &coord, u149, mrURL)
		if err != nil {
			recErr(err)
			return
		}
		err = st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "mesclada", SHA: sha40A}, nil)
		recErr(err)
	}()
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("erros concorrentes: %v", errs)
	}

	// Paginação de 2 em 2: deve entregar exatamente 3 eventos únicos (5 replays viraram 1).
	rP1, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "pag-t3", OndaID: onda.ID, Limite: 2, OferecerLote: true, Exclusivo: true, Titular: "leitor-A",
	})
	if err != nil || len(rP1.Eventos) != 2 || !rP1.TemMais {
		t.Fatalf("página 1 inesperada: len=%d temMais=%v err=%v", len(rP1.Eventos), rP1.TemMais, err)
	}
	// Segundo leitor exclusivo no mesmo consumidor deve receber conflito cursor_em_uso.
	if _, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "pag-t3", OndaID: onda.ID, Limite: 2, OferecerLote: true, Exclusivo: true, Titular: "leitor-B",
	}); err == nil || output.AsError(err).Code != "cursor_em_uso" {
		t.Fatalf("segundo leitor exclusivo deveria receber cursor_em_uso, veio: %v", err)
	}

	// Confirma página 1 e lê página 2.
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "pag-t3", OndaID: onda.ID, GeracaoHistoria: rP1.GeracaoHistoria,
		EsperadoSeq: rP1.CursorConfirmado, ConfirmarSeq: rP1.OferecidoAteSeq, LoteID: rP1.LoteID, Titular: "leitor-A",
	}); err != nil {
		t.Fatalf("Confirmar página 1: %v", err)
	}
	rP2, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "pag-t3", OndaID: onda.ID, Limite: 2, OferecerLote: true,
	})
	if err != nil || len(rP2.Eventos) != 1 || rP2.TemMais {
		t.Fatalf("página 2 inesperada: len=%d temMais=%v err=%v", len(rP2.Eventos), rP2.TemMais, err)
	}
	if rP2.Eventos[0].Seq <= rP1.Eventos[1].Seq {
		t.Fatalf("ordem estrita violada: %d <= %d", rP2.Eventos[0].Seq, rP1.Eventos[1].Seq)
	}
}

// ============================================================================
// T5 — Eventos fora de ordem (CI de SHA antigo após troca de SHA, geração antiga)
// ============================================================================
func TestAcompanhamentoT5_EventosForaDeOrdemObsoletos(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}
	mrURL := "https://github.com/BasisTI/orq/pull/501"
	if _, _, err := st.AdicionarMR(ctx, &coord, u149, mrURL); err != nil {
		t.Fatalf("AdicionarMR: %v", err)
	}
	// Grava MR em Draft com SHA A, depois push para SHA B (sem pipeline!).
	if err := st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "draft", SHA: sha40A}, nil); err != nil {
		t.Fatalf("GravarMR A: %v", err)
	}
	if err := st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "draft", SHA: sha40B}, nil); err != nil {
		t.Fatalf("GravarMR B: %v", err)
	}
	// CI atrasada referente ao SHA A chega depois do push B.
	if _, err := st.AssinarCI(ctx, &coord, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 501, MRURL: mrURL,
		Assinante: "coord-t5", OndaID: &onda.ID, USProjeto: "orq", USRef: 149,
	}); err != nil {
		t.Fatalf("AssinarCI: %v", err)
	}
	if _, err := st.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 501, MRURL: mrURL,
		SHA: sha40A, PipelineID: 10, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita,
	}); err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}

	r, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "t5", OndaID: onda.ID, IncluirObsoletos: true,
	})
	if err != nil {
		t.Fatalf("ConsultarAcompanhamento: %v", err)
	}
	achouSHA := false
	achouCIObsoleto := false
	for _, ev := range r.Eventos {
		if ev.Tipo == central.TipoEventoSHAAlterado && !ev.Obsoleto {
			achouSHA = true
		}
		if ev.Tipo == central.TipoEventoCIResultado && ev.Obsoleto && ev.MotivoObsoleto == "sha_superado" && ev.AcaoPossivel == central.AcaoIgnorarObsoleto {
			achouCIObsoleto = true
		}
	}
	if !achouSHA || !achouCIObsoleto {
		t.Fatalf("esperava sha_alterado ativo e ci_resultado obsoleto por sha_superado; eventos=%+v", r.Eventos)
	}
}

// ============================================================================
// T6 — Duas US independentes e uma dependente (bloqueio isolado, desbloqueio real)
// ============================================================================
func TestAcompanhamentoT6_DuasIndependentesEUmaDependente(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c-t6", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 101}
	u2 := refs.US{Projeto: "orq", Ref: 102}
	u3 := refs.US{Projeto: "orq", Ref: 103}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "t6", Titulo: "T6", Ate: "mr-pronta", Ordem: "livre",
		US:   []refs.US{u1, u2, u3},
		Deps: [][2]refs.US{{u3, u1}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	// Bloqueia US2 (independente) com fonte indisponível.
	_, _, _ = st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u2, Ciclo: 1, Rodada: 1, Tipo: central.TipoEventoFonteIndisponivel,
		Evidencia: central.EvidenciaObservacaoLocal{Fonte: central.FonteMR, MotivoCodigo: "timeout_forja", OcorrenciaID: "us2-mr-down"},
	})

	// Merge parcial de MR em US1 (ainda em exec, não done) NÃO desbloqueia US3.
	mr1 := "https://github.com/BasisTI/orq/pull/101"
	_, _, _ = st.AdicionarMR(ctx, &coord, u1, mr1)
	_ = st.GravarMR(ctx, mr1, central.ValorMR{Estado: "mesclada", SHA: sha40A}, nil)

	rAntes, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "t6", OndaID: onda.ID,
	})
	if err != nil {
		t.Fatalf("rAntes: %v", err)
	}
	for _, ev := range rAntes.Eventos {
		if ev.Tipo == central.TipoEventoDependenciaSatisfeita {
			t.Fatalf("US3 não deveria desbloquear antes de US1 ficar done: %+v", ev)
		}
	}

	// US1 conclui (done): US3 deve receber dependencia_satisfeita mesmo com US2 bloqueada!
	if _, _, err := st.AtualizarStatus(ctx, &coord, u1, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatalf("AtualizarStatus u1 done: %v", err)
	}
	rDepois, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "t6", OndaID: onda.ID,
	})
	if err != nil {
		t.Fatalf("rDepois: %v", err)
	}
	desbloqueou := false
	saudeUS2Degradada := false
	for _, ev := range rDepois.Eventos {
		if ev.Tipo == central.TipoEventoDependenciaSatisfeita && ev.US == "orq/103" {
			desbloqueou = true
		}
	}
	for _, sf := range rDepois.SaudeFontes {
		if sf.US == "orq/102" && sf.Status == "indisponivel" {
			saudeUS2Degradada = true
		}
	}
	if !desbloqueou {
		t.Fatalf("esperava dependencia_satisfeita para orq/103; eventos=%+v", rDepois.Eventos)
	}
	if !saudeUS2Degradada {
		t.Fatalf("esperava saúde degradada de orq/102 visível junto ao evento de orq/103; saude=%+v", rDepois.SaudeFontes)
	}
}

// ============================================================================
// T7 & T8 — agy done com processo ativo, falha filhos, entrega tardia, blocked passivo
// ============================================================================
type fakeHerdrObs struct {
	mu      sync.Mutex
	estados []acompanhamento.LeituraEstadoAgente
	filhos  []acompanhamento.LeituraFilhosAgente
	errEst  error
	errFil  error
	teclas  int32 // invariante: SEMPRE 0!
}

func (f *fakeHerdrObs) Estado(_ context.Context, _ string) (acompanhamento.LeituraEstadoAgente, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errEst != nil {
		return acompanhamento.LeituraEstadoAgente{Estado: "erro", ChamadasHerdr: 1}, f.errEst
	}
	if len(f.estados) == 0 {
		return acompanhamento.LeituraEstadoAgente{Estado: "done", PaneID: "w1:p9", SessaoID: "s1", ChamadasHerdr: 1}, nil
	}
	v := f.estados[0]
	if len(f.estados) > 1 {
		f.estados = f.estados[1:]
	}
	if v.ChamadasHerdr == 0 {
		v.ChamadasHerdr = 1
	}
	return v, nil
}

func (f *fakeHerdrObs) Filhos(_ context.Context, _ string) (acompanhamento.LeituraFilhosAgente, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errFil != nil {
		return acompanhamento.LeituraFilhosAgente{Status: "erro", ChamadasHerdr: 1}, f.errFil
	}
	if len(f.filhos) == 0 {
		return acompanhamento.LeituraFilhosAgente{Status: "sem_filhos", PaneID: "w1:p9", ChamadasHerdr: 2}, nil
	}
	v := f.filhos[0]
	if len(f.filhos) > 1 {
		f.filhos = f.filhos[1:]
	}
	if v.ChamadasHerdr == 0 {
		v.ChamadasHerdr = 2
	}
	return v, nil
}

type fakeValidadorRel struct {
	res acompanhamento.ResultadoValidacaoRelatorio
}

func (f *fakeValidadorRel) Validar(_ context.Context, _ acompanhamento.PedidoValidacaoRelatorio) (acompanhamento.ResultadoValidacaoRelatorio, error) {
	return f.res, nil
}

type fakeClassifAgy struct {
	resultado string
	chamadas  int32
}

func (f *fakeClassifAgy) Classificar(_ context.Context, _ string) (string, error) {
	atomic.AddInt32(&f.chamadas, 1)
	return f.resultado, nil
}

func TestAcompanhamentoT7T8_AgyDoneProcessoAtivoEntregaTardiaEBlockedPassivo(t *testing.T) {
	st, _, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}

	agora := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	herdr := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{
			{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
			{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		},
		filhos: []acompanhamento.LeituraFilhosAgente{
			{Status: "com_filhos", QtdFilhos: 1, IncluiNaoShel: true, PaneID: "w1:p9"},
		},
	}
	val := &fakeValidadorRel{}
	classif := &fakeClassifAgy{resultado: "aprova_candidato"}

	prod := &acompanhamento.Produtor{
		St: st, Herdr: herdr, Validador: val, ClassifAgy: classif,
		Config: acompanhamento.ConfigProdutor{ParadoS: 60 * time.Second, BackgroundS: 600 * time.Second, PosBackgroundS: 30 * time.Second, FalhasMax: 2},
		Now:    func() time.Time { return agora },
	}
	alvo := acompanhamento.AlvoObservacaoWorker{
		OndaID: onda.ID, US: u149, Ciclo: 1, Rodada: 1, Papel: "implementacao",
		Agente: "tg-149_executor", PaneEsperado: "w1:p9", SessaoEsperada: "s1",
		RelatorioPath: "/tmp/fake-relatorio.md", SHAEsperado: sha40A, VersaoEntrega: 1,
	}

	// 1. agy done com processo ativo -> espera_normal (background_ativo), ZERO worker_parado.
	cont, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})
	if err != nil {
		t.Fatalf("passo 1: %v", err)
	}
	if cont.Herdr != 4 { // estado(1) + filhos(2) + estado_depois(1)
		t.Fatalf("esperava 4 chamadas Herdr (antes+filhos+depois), veio %d", cont.Herdr)
	}
	r1, _ := st.ConsultarAcompanhamento(ctx, nil, central.PedidoConsultaAcompanhamento{Consumidor: "t7", OndaID: onda.ID})
	if len(r1.Eventos) != 0 {
		t.Fatalf("done com processo ativo não deveria emitir worker_parado: %+v", r1.Eventos)
	}

	// 2. Falha de leitura de filhos (raizes_ausentes) não prova fim_background -> estado_desconhecido.
	herdr.filhos = []acompanhamento.LeituraFilhosAgente{{Status: "raizes_ausentes", PaneID: "w1:p9"}}
	herdr.estados = []acompanhamento.LeituraEstadoAgente{
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
	}
	_, _ = prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})
	r2, _ := st.ConsultarAcompanhamento(ctx, nil, central.PedidoConsultaAcompanhamento{Consumidor: "t7", OndaID: onda.ID})
	if len(r2.Eventos) != 1 || r2.Eventos[0].Tipo != central.TipoEventoEstadoDesconhecido {
		t.Fatalf("raizes_ausentes deveria emitir estado_desconhecido, veio: %+v", r2.Eventos)
	}

	// 3. Troca de sessão entre antes e depois da leitura de filhos -> estado_desconhecido.
	herdr.filhos = []acompanhamento.LeituraFilhosAgente{{Status: "sem_filhos", PaneID: "w1:p9"}}
	herdr.estados = []acompanhamento.LeituraEstadoAgente{
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s2-trocada"},
	}
	agora = agora.Add(10 * time.Second)
	_, _ = prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})

	// 4. Transição com_filhos -> sem_filhos inicia janela de graça persistida na Store (simula reinício do produtor!).
	herdr.estados = []acompanhamento.LeituraEstadoAgente{
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
	}
	herdr.filhos = []acompanhamento.LeituraFilhosAgente{{Status: "sem_filhos", PaneID: "w1:p9"}}
	agora = agora.Add(10 * time.Second)
	_, _ = prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})

	// Novo objeto Produtor (reinício em memória) durante a graça: após 35s (> PosBackgroundS=30s) emite fim_background.
	prodReiniciado := &acompanhamento.Produtor{
		St: st, Herdr: herdr, Validador: val, ClassifAgy: classif,
		Config: prod.Config, Now: func() time.Time { return agora },
	}
	agora = agora.Add(35 * time.Second)
	herdr.estados = []acompanhamento.LeituraEstadoAgente{
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
	}
	_, _ = prodReiniciado.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})

	// 5. Entrega tardia de relatório válido após fim_background: emite relatorio_entregue (entrega_tardia=true).
	val.res = acompanhamento.ResultadoValidacaoRelatorio{
		Existe: true, Valido: true, SHA256: hashHex("rel-tardio"), SHAEncontrado: sha40A, RodadaEncontrada: 1,
	}
	agora = agora.Add(5 * time.Second)
	_, _ = prodReiniciado.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo})

	rFinal, _ := st.ConsultarAcompanhamento(ctx, nil, central.PedidoConsultaAcompanhamento{Consumidor: "t7", OndaID: onda.ID})
	achouFimBG := false
	achouEntregaTardia := false
	for _, ev := range rFinal.Eventos {
		if ev.Tipo == central.TipoEventoFimBackground {
			achouFimBG = true
		}
		if ev.Tipo == central.TipoEventoRelatorioEntregue {
			if tardia, _ := ev.Evidencia["entrega_tardia"].(bool); tardia {
				achouEntregaTardia = true
			}
		}
	}
	if !achouFimBG || !achouEntregaTardia {
		t.Fatalf("esperava fim_background e relatorio_entregue(entrega_tardia=true); eventos=%+v", rFinal.Eventos)
	}

	// 6. T8: agy blocked usa classificação passiva pura (zero teclas enviadas!).
	val.res = acompanhamento.ResultadoValidacaoRelatorio{}
	herdr.estados = []acompanhamento.LeituraEstadoAgente{{Estado: "blocked", PaneID: "w1:p9", SessaoID: "s1"}}
	alvoBloq := alvo
	alvoBloq.ComandoAgyTela = "go test ./..."
	_, _ = prodReiniciado.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvoBloq})
	if atomic.LoadInt32(&herdr.teclas) != 0 || atomic.LoadInt32(&classif.chamadas) != 1 {
		t.Fatalf("esperava 0 teclas e 1 classificação passiva: teclas=%d classif=%d", herdr.teclas, classif.chamadas)
	}

	// 7. Validador real rejeita arquivo temporário (.relatorio.md.tmp) e SHA curto.
	tmpDir := t.TempDir()
	tmpArq := filepath.Join(tmpDir, ".relatorio.md.tmp")
	_ = os.WriteFile(tmpArq, []byte("conteudo"), 0o600)
	vReal := acompanhamento.ValidadorScriptRelatorio{Script: "/nao/usado"}
	vrTmp, err := vReal.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: tmpArq, SHAEsperado: sha40A})
	if err != nil || vrTmp.Valido || vrTmp.Motivo != "arquivo_temporario_ignorado" {
		t.Fatalf("arquivo temporário deveria ser ignorado: %+v err=%v", vrTmp, err)
	}
	arqReg := filepath.Join(tmpDir, "relatorio.md")
	_ = os.WriteFile(arqReg, []byte("conteudo"), 0o600)
	vrCurto, err := vReal.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: arqReg, SHAEsperado: "abcdef12"})
	if err != nil || vrCurto.Valido || vrCurto.Motivo != "sha_esperado_nao_integral" {
		t.Fatalf("SHA curto deveria ser recusado: %+v err=%v", vrCurto, err)
	}
}

// ============================================================================
// T9 & T10 — Pendência respondida (sem consumir aviso #158) e reserva próxima de vencer
// ============================================================================
func TestAcompanhamentoT9T10_PendenciaLoteEReservaSemLiberacaoPorRelogio(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}

	agora := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	// T9: pendência simples respondida emite pendencia_respondida sem consumir aviso_entrega.
	p1, err := st.AbrirPendencia(ctx, &coord, u149, "duvida", "Dúvida T9", "w1:p2")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p1.Numero}, central.Resposta{Texto: "resp", Por: "local"}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}
	// Confere que o aviso de resposta da #158 segue intacto/disponível para o canal de aviso.
	avisos, err := st.AvisosPendentes(ctx)
	if err != nil {
		t.Fatalf("AvisosPendentes: %v", err)
	}
	achouAvisoResp := false
	for _, av := range avisos {
		if av.Pendencia.Numero == p1.Numero && av.Tipo == central.AvisoResposta {
			achouAvisoResp = true
		}
	}
	if !achouAvisoResp {
		t.Fatalf("acompanhamento não deveria ter consumido o aviso da pendência")
	}

	// T10: reserva próxima de vencer emite uma vez por (reserva_id, geracao, vence_em) e nunca libera por relógio.
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u149, Classe: central.ClasseExecutor, Papel: "implementacao", Dono: "coord-t", ChaveIdempotente: "t10-res-1", TTLMS: (10 * time.Minute).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	// Avança para faltar 3 minutos (dentro da margem de 5 min).
	agora = agora.Add(7 * time.Minute)
	evs1, err := st.VerificarReservasAcompanhamento(ctx, onda.ID, 5*time.Minute)
	if err != nil || len(evs1) != 1 || evs1[0].Tipo != central.TipoEventoReservaProximaVencer {
		t.Fatalf("esperava 1 reserva_proxima_vencer, veio: %+v err=%v", evs1, err)
	}
	// Repetir na mesma janela é idempotente (zero novos).
	evsDup, err := st.VerificarReservasAcompanhamento(ctx, onda.ID, 5*time.Minute)
	if err != nil || len(evsDup) != 0 {
		t.Fatalf("esperava idempotência na mesma janela, veio: %+v err=%v", evsDup, err)
	}
	// Avança além do vencimento: emite reserva_vencida mas reserva permanece retida (liberada_em IS NULL).
	agora = agora.Add(5 * time.Minute)
	evsVenc, err := st.VerificarReservasAcompanhamento(ctx, onda.ID, 5*time.Minute)
	if err != nil || len(evsVenc) != 1 || evsVenc[0].Tipo != central.TipoEventoReservaVencida {
		t.Fatalf("esperava 1 reserva_vencida, veio: %+v err=%v", evsVenc, err)
	}
	reservas, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID, ApenasAtivas: true})
	if err != nil || len(reservas) != 1 || reservas[0].ID != res.ID {
		t.Fatalf("reserva não deveria ter sido liberada pelo relógio: %+v err=%v", reservas, err)
	}
}

// ============================================================================
// T11 & T12 — Fechada->aberta->fechada, saúde degradada vs desconhecido vs normal
// ============================================================================
func TestAcompanhamentoT11T12_ReaberturaPRESaudeFontes(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u149 := refs.US{Projeto: "orq", Ref: 149}
	mrURL := "https://github.com/BasisTI/orq/pull/601"
	_, _, _ = st.AdicionarMR(ctx, &coord, u149, mrURL)

	// fechada -> aberta -> fechada deve gerar 3 ocorrências distintas.
	_ = st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "fechada", SHA: sha40A}, nil)
	_ = st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil)
	_ = st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "fechada", SHA: sha40B}, nil)

	r, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "t11", OndaID: onda.ID,
	})
	if err != nil {
		t.Fatalf("ConsultarAcompanhamento: %v", err)
	}
	fechadas, reabertas, shas := 0, 0, 0
	for _, ev := range r.Eventos {
		switch ev.Tipo {
		case central.TipoEventoPRFechada:
			fechadas++
		case central.TipoEventoPRReaberta:
			reabertas++
		case central.TipoEventoSHAAlterado:
			shas++
		}
	}
	if fechadas != 2 || reabertas != 1 || shas != 1 {
		t.Fatalf("esperava 2 fechadas, 1 reaberta, 1 sha_alterado; veio f=%d r=%d s=%d", fechadas, reabertas, shas)
	}

	// T12: sem primeira leitura do Herdr, estado de espera sem eventos novos deve ser estado_desconhecido (nunca espera_normal).
	st2, coord2, onda2 := novaStoreComOnda(t, "orq/150")
	rDesc, err := st2.ConsultarAcompanhamento(ctx, &coord2, central.PedidoConsultaAcompanhamento{
		Consumidor: "t12", OndaID: onda2.ID,
	})
	if err != nil {
		t.Fatalf("rDesc: %v", err)
	}
	if rDesc.EstadoEspera != central.EsperaEstadoDesconhecido {
		t.Fatalf("sem primeira leitura do Herdr deveria ser estado_desconhecido, veio %q", rDesc.EstadoEspera)
	}
	// Após gravar leitura boa do Herdr, vira espera_normal.
	if err := st2.GravarCache(ctx, central.FonteHerdr, "", map[string]any{"panes": map[string]any{}}, nil); err != nil {
		t.Fatalf("GravarCache Herdr: %v", err)
	}
	rNorm, err := st2.ConsultarAcompanhamento(ctx, &coord2, central.PedidoConsultaAcompanhamento{
		Consumidor: "t12", OndaID: onda2.ID,
	})
	if err != nil || rNorm.EstadoEspera != central.EsperaNormal {
		t.Fatalf("com Herdr saudável deveria ser espera_normal, veio %q err=%v", rNorm.EstadoEspera, err)
	}
}

// ============================================================================
// T13 — Controles negativos: CI verde, tempo e silêncio NUNCA produzem aprovação
// + Segurança: recusa de tipo central pelo RPC local, isolamento de papéis e barreira HTTP v19
// ============================================================================
func TestAcompanhamentoT13_ControlesNegativosESegurancaV19(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := context.Background()
	coord, _ := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "c-t13", Projeto: "orq", Pane: "w1:p1"})
	u149 := refs.US{Projeto: "orq", Ref: 149}
	onda, _ := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "t13", Titulo: "T13", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u149},
	})
	mrURL := "https://github.com/BasisTI/orq/pull/777"
	_, _, _ = srv.Cliente.AdicionarMR(ctx, &coord, u149, mrURL)
	_, _ = srv.Cliente.AssinarCI(ctx, &coord, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 777, MRURL: mrURL,
		Assinante: "c-t13", OndaID: &onda.ID, USProjeto: "orq", USRef: 149,
	})
	// CI verde isolada (sem parecer de revisão) emite ci_resultado com acao verificar_precondicoes_com_parecer (NUNCA aprovar/merge).
	_, err := srv.Cliente.RegistrarObservacaoCI(ctx, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 777, MRURL: mrURL,
		SHA: sha40A, PipelineID: 77, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita,
	})
	if err != nil {
		t.Fatalf("RegistrarObservacaoCI: %v", err)
	}
	rCI, err := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "t13", OndaID: onda.ID,
	})
	if err != nil || len(rCI.Eventos) == 0 {
		t.Fatalf("esperava evento ci_resultado: %+v err=%v", rCI, err)
	}
	for _, ev := range rCI.Eventos {
		if strings.Contains(ev.AcaoPossivel, "aprovar") || strings.Contains(ev.AcaoPossivel, "merge_automatico") {
			t.Fatalf("CI verde isolada nunca pode sugerir aprovação/merge: %+v", ev)
		}
	}
	// Confere que a US permanece em wait/sem revisão aprovada.
	_, usAtual, err := srv.Cliente.LocalizarUS(ctx, &coord, u149)
	if err != nil || usAtual.Status == "done" {
		t.Fatalf("US não deveria ter sido promovida por CI verde isolada: %+v err=%v", usAtual, err)
	}

	// Segurança 1: chamador tentando injetar fato central (pr_mesclada) via observação local é recusado.
	if _, _, err := srv.Cliente.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u149, Tipo: central.TipoEventoPRMesclada,
	}); err == nil || output.AsError(err).Code != "tipo_observacao_invalido" {
		t.Fatalf("deveria recusar fato central no RPC local, veio: %v", err)
	}

	// Segurança 2: rota HTTP dedicada POST /api/v1/acompanhamento/eventos recusa cliente v18 (409 operacao_incompativel_versao)
	// e cliente v16 (409 cliente_desatualizado) ANTES de entrar na espera.
	for _, tc := range []struct {
		ver  string
		code string
	}{
		{"18", "operacao_incompativel_versao"},
		{"16", "cliente_desatualizado"},
	} {
		body, _ := json.Marshal(api.PedidoAcompanhamentoHTTP{Pedido: central.PedidoConsultaAcompanhamento{OndaID: onda.ID}})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+api.RotaAcompanhamento, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.CabecalhoVersao, tc.ver)
		req.Header.Set("Authorization", "Bearer "+srv.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("HTTP v%s: %v", tc.ver, err)
		}
		var parsed struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict || parsed.Error.Code != tc.code {
			t.Fatalf("v%s esperava 409 %s, veio %d %s", tc.ver, tc.code, resp.StatusCode, parsed.Error.Code)
		}
	}
}

// Teste de consumidor em laço com reconexão automática e zero confirmação quando onLote falha.
func TestAcompanhamentoConsumidor_FalhaSaidaNaoConfirma(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := context.Background()
	coord, _ := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "c-cons", Projeto: "orq", Pane: "w1:p1"})
	u149 := refs.US{Projeto: "orq", Ref: 149}
	onda, _ := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "cons", Titulo: "Cons", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u149},
	})
	p1, _ := srv.Cliente.AbrirPendencia(ctx, &coord, u149, "duvida", "P", "w1:p2")
	_, _ = srv.Cliente.ResponderPendencia(ctx, &coord, refs.Pend{US: u149, Numero: p1.Numero}, central.Resposta{Texto: "ok", Por: "local"})

	errFalha := errors.New("falha simulada na saída")
	_, err := acompanhamento.Acompanhar(ctx, srv.Cliente, acompanhamento.OpcoesConsumidor{
		Coord: &coord, Consumidor: "cons-1", OndaID: onda.ID,
		LimiteTotal: 3 * time.Second, EsperaPorPedido: time.Second, AteMudanca: true, ConfirmarAuto: true,
	}, func(central.RespostaAcompanhamento) error {
		return errFalha
	})
	if !errors.Is(err, errFalha) {
		t.Fatalf("esperava errFalha, veio: %v", err)
	}
	// Cursor NÃO foi confirmado: próxima leitura entrega o mesmo evento.
	r, err := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "cons-1", OndaID: onda.ID,
	})
	if err != nil || r.CursorConfirmado != 0 || len(r.Eventos) != 1 {
		t.Fatalf("cursor não deveria ter avançado após falha de saída: cursor=%d len=%d err=%v", r.CursorConfirmado, len(r.Eventos), err)
	}
}

func TestEsperaTecnicaDaemonSemReserva(t *testing.T) {
	st, coord, o := novaStoreComOnda(t)
	ctx := context.Background()
	agora := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }
	prazo := agora.Add(time.Minute)
	_, err := st.RegistrarEsperaTecnica(ctx, &coord, refs.US{Projeto: "orq", Ref: 149}, central.PedidoEspera{
		OndaID: o.ID, Ciclo: 1, Chave: "daemon", ConducaoTecnica: central.ConducaoTecnica{Responsavel: coord.Nome, Motivo: "ambiente", ProximaAcao: "repetir", ReavaliarEm: &prazo},
	})
	if err != nil {
		t.Fatal(err)
	}
	agora = prazo
	for range 2 {
		p := acompanhamento.Produtor{St: st}
		if err := p.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: o.ID, SomenteLeituraPura: true})
	if err != nil || len(resp.Eventos) != 1 || resp.Eventos[0].Tipo != "espera_tecnica_vencida" {
		t.Fatal(resp.Eventos, err)
	}
}
