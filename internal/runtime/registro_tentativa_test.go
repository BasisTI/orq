package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/BasisTI/orq/internal/runtime"
)

type sinkContadorP2 struct {
	chamadas atomic.Int32
}

func (s *sinkContadorP2) EntregarAoAgente(_ context.Context, chave, inst, _ string) (string, error) {
	s.chamadas.Add(1)
	return "ev:" + inst + ":" + chave, nil
}

// Testa um único lançador concorrente sob trava, publicação sem substituição, write-once de
// pane/PID/created_ms, detecção de corrupção e isolamento de papéis + IdInicializacao (US #180 P2).
func TestTG180_P2_RegistroTentativaConcorrenciaEProvaVersionada(t *testing.T) {
	dir, err := os.MkdirTemp("", "p2-reg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	// 1. Dois lançadores concorrentes para a mesma tentativa: exatamente 1 vence (criadoPorMim=true).
	tent := runtime.GerarTentativaUnicaID(1, 1, 1)
	inst := runtime.GerarInstanciaID()
	base := runtime.RegistroTentativaReceptor{
		TentativaID:         tent,
		InstanciaReceptorID: inst,
		CoreID:              "core-p2",
		Agente:              "tg-180_executor",
		Harness:             "agy",
	}
	var criados atomic.Int32
	var erros atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, c, rerr := runtime.ReservarLancamentoTentativa(dir, base)
			if rerr != nil {
				erros.Add(1)
				return
			}
			if c {
				criados.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if erros.Load() != 0 || criados.Load() != 1 {
		t.Fatalf("esperado exatamente 1 criador e 0 erros sob concorrência, veio criados=%d erros=%d", criados.Load(), erros.Load())
	}

	// 2. Tentativa com outra instância/core no mesmo tentativa_id -> ErrInstanciaDiverge.
	conflito := base
	conflito.InstanciaReceptorID = runtime.GerarInstanciaID()
	if _, _, err := runtime.ReservarLancamentoTentativa(dir, conflito); !errors.Is(err, runtime.ErrInstanciaDiverge) {
		t.Fatalf("esperado ErrInstanciaDiverge para instância conflitante, veio: %v", err)
	}

	// 3. CompletarTerminalTentativa write-once: primeira vez grava, repetição idêntica aceita, divergência recusa.
	if _, err := runtime.CompletarTerminalTentativa(dir, tent, inst, "core-p2", "t2", 1234, 999999); err != nil {
		t.Fatalf("CompletarTerminalTentativa 1a vez: %v", err)
	}
	if _, err := runtime.CompletarTerminalTentativa(dir, tent, inst, "core-p2", "t2", 1234, 999999); err != nil {
		t.Fatalf("CompletarTerminalTentativa repetição idêntica: %v", err)
	}
	if _, err := runtime.CompletarTerminalTentativa(dir, tent, inst, "core-p2", "t2", 9999, 999999); !errors.Is(err, runtime.ErrInstanciaDiverge) {
		t.Fatalf("CompletarTerminalTentativa com PID divergente deveria falhar com ErrInstanciaDiverge, veio: %v", err)
	}

	// 4. Registro corrompido -> erro na leitura.
	tentCorr := runtime.GerarTentativaUnicaID(2, 1, 1)
	if _, _, err := runtime.ReservarLancamentoTentativa(dir, runtime.RegistroTentativaReceptor{
		TentativaID: tentCorr, InstanciaReceptorID: runtime.GerarInstanciaID(), CoreID: "core-p2", Agente: "a", Harness: "agy",
	}); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "receptores", "tentativas"))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".json") {
			p := filepath.Join(dir, "receptores", "tentativas", e.Name())
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), tentCorr) {
				_ = os.WriteFile(p, []byte("{corrompido"), 0o600)
			}
		}
	}
	if _, err := runtime.LerRegistroTentativa(dir, tentCorr); err == nil {
		t.Fatal("esperado erro ao ler registro corrompido")
	}

	// 5. Prova versionada + isolamento de papel (coordenador recusa todo despacho; worker recusa aviso e tentativa vazia)
	// + substituição de processo receptor entre sonda e entrega (IdInicializacao).
	ctx := context.Background()
	sinkCoord := &sinkContadorP2{}
	instCoord := runtime.GerarInstanciaID()
	rcpCoord := &runtime.Receptor{
		InstanciaID: instCoord, Papel: runtime.PapelReceptorCoordenador, DirEstado: dir, Sink: sinkCoord,
	}
	if err := rcpCoord.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpCoord.Fechar()

	// Coordenador recusa sonda com tentativa de worker e recusa despacho (com ou sem tentativa).
	if _, err := runtime.SondarReceptorProva(ctx, dir, instCoord, tent); err == nil {
		t.Fatal("receptor do coordenador não pode aceitar sonda com tentativa de worker")
	}
	for _, tentReq := range []string{"", tent} {
		resp, _ := runtime.EnviarParaReceptor(ctx, rcpCoord.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: instCoord,
			TentativaID:         tentReq,
			ChaveOperacao:       "desp-no-coord-" + tentReq,
			TipoOperacao:        "despacho",
			Texto:               "prompt",
		})
		if resp.Estado != runtime.EntregaFalhaPre {
			t.Fatalf("coordenador deveria recusar despacho (tent=%q), veio %+v", tentReq, resp)
		}
	}
	if sinkCoord.chamadas.Load() != 0 {
		t.Fatalf("coordenador não podia consumir despacho: chamadas=%d", sinkCoord.chamadas.Load())
	}

	// Worker recusa aviso_pendencia, tentativa vazia e IdInicializacao de outro processo receptor!
	sinkW := &sinkContadorP2{}
	instW := runtime.GerarInstanciaID()
	rcpW1 := &runtime.Receptor{
		InstanciaID: instW, Papel: runtime.PapelReceptorWorker, TentativaID: tent,
		CoreID: "core-p2", EnderecoHC: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999,
		DirEstado: dir, Sink: sinkW,
	}
	if err := rcpW1.Iniciar(); err != nil {
		t.Fatal(err)
	}
	prova1, err := runtime.SondarReceptorProva(ctx, dir, instW, tent)
	if err != nil || prova1.VersaoProva < runtime.VersaoProvaReceptor || prova1.IdInicializacao == "" || prova1.Papel != runtime.PapelReceptorWorker {
		t.Fatalf("prova versionada do worker inválida: prova=%+v err=%v", prova1, err)
	}
	respAv, _ := runtime.EnviarParaReceptor(ctx, rcpW1.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instW, TentativaID: tent, ChaveOperacao: "av-1", TipoOperacao: "aviso_pendencia", Texto: "aviso",
	})
	if respAv.Estado != runtime.EntregaFalhaPre {
		t.Fatalf("worker deveria recusar aviso_pendencia: %+v", respAv)
	}
	// Simula troca de processo receptor entre a sonda (prova1.IdInicializacao) e a entrega!
	if err := rcpW1.Fechar(); err != nil {
		t.Fatal(err)
	}
	rcpW2 := &runtime.Receptor{
		InstanciaID: instW, Papel: runtime.PapelReceptorWorker, TentativaID: tent,
		CoreID: "core-p2", EnderecoHC: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999,
		DirEstado: dir, Sink: sinkW,
	}
	if err := rcpW2.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpW2.Fechar()
	respTroca, _ := runtime.EnviarParaReceptor(ctx, rcpW2.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instW, TentativaID: tent, IdInicializacao: prova1.IdInicializacao,
		ChaveOperacao: "op-apos-troca", TipoOperacao: "despacho", Texto: "prompt",
	})
	if respTroca.Estado != runtime.EntregaFalhaPre || !strings.Contains(respTroca.Motivo, "instancia_reiniciada_divergente") {
		t.Fatalf("troca de processo receptor entre sonda e entrega deveria ser recusada: %+v", respTroca)
	}
	if sinkW.chamadas.Load() != 0 {
		t.Fatalf("worker substituto não podia consumir prompt: chamadas=%d", sinkW.chamadas.Load())
	}

	// 6. Ausência parcial ou total de prova física (no receptor ou na requisição), divergência
	// em qualquer dos 4 campos físicos e ausência/divergência de IdInicializacao (controle
	// invertido R6 `inicio.json`) -> recusa com 0 consumos (US #180 R5/R6).
	casosFis := []struct {
		nome       string
		coreRcp    string
		endRcp     string
		pidRcp     int64
		createRcp  int64
		omitirInit bool
		initFixo   string
		motivoEsp  string
		req        runtime.RequisicaoReceptor
	}{
		{
			nome: "receptor_sem_prova_fisica_total",
			req:  runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f1", Texto: "x"},
		},
		{
			nome: "receptor_sem_created_ms_parcial", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 0,
			req: runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f2", Texto: "x"},
		},
		{
			nome: "requisicao_sem_prova_fisica_total", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 999999,
			req: runtime.RequisicaoReceptor{TentativaID: tent, TipoOperacao: "despacho", ChaveOperacao: "op-f3", Texto: "x"},
		},
		{
			nome: "requisicao_pid_divergente", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 999999,
			req: runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t2", TerminalPID: 5555, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f4", Texto: "x"},
		},
		{
			nome: "requisicao_pane_divergente", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 999999,
			req: runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t9", TerminalPID: 1234, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f5", Texto: "x"},
		},
		{
			nome: "requisicao_sem_id_inicializacao", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 999999,
			omitirInit: true, motivoEsp: "instancia_inicializacao_ausente",
			req: runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f6", Texto: "x"},
		},
		{
			nome: "requisicao_id_inicializacao_divergente", coreRcp: "core-p2", endRcp: "t2", pidRcp: 1234, createRcp: 999999,
			initFixo: "init-outro-processo", motivoEsp: "instancia_reiniciada_divergente",
			req: runtime.RequisicaoReceptor{TentativaID: tent, CoreID: "core-p2", PaneID: "t2", TerminalPID: 1234, TerminalCreatedMs: 999999, TipoOperacao: "despacho", ChaveOperacao: "op-f7", Texto: "x"},
		},
	}
	for _, cf := range casosFis {
		t.Run(cf.nome, func(t *testing.T) {
			s := &sinkContadorP2{}
			id := runtime.GerarInstanciaID()
			rcp := &runtime.Receptor{
				InstanciaID:       id,
				Papel:             runtime.PapelReceptorWorker,
				TentativaID:       tent,
				CoreID:            cf.coreRcp,
				EnderecoHC:        cf.endRcp,
				TerminalPID:       cf.pidRcp,
				TerminalCreatedMs: cf.createRcp,
				DirEstado:         dir,
				Sink:              s,
			}
			if err := rcp.Iniciar(); err != nil {
				t.Fatal(err)
			}
			defer rcp.Fechar()
			req := cf.req
			req.InstanciaReceptorID = id
			if !cf.omitirInit {
				if cf.initFixo != "" {
					req.IdInicializacao = cf.initFixo
				} else {
					req.IdInicializacao = sondarInitIDTeste(t, ctx, dir, id, tent)
				}
			}
			resp, _ := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, req)
			if resp.Estado != runtime.EntregaFalhaPre || s.chamadas.Load() != 0 {
				t.Fatalf("%s deveria recusar com falha_pre_envio e 0 consumos: resp=%+v chamadas=%d", cf.nome, resp, s.chamadas.Load())
			}
			if cf.motivoEsp != "" && !strings.Contains(resp.Motivo, cf.motivoEsp) {
				t.Fatalf("%s deveria falhar com %q, veio %+v", cf.nome, cf.motivoEsp, resp)
			}
		})
	}
}

func sondarInitIDTeste(t *testing.T, ctx context.Context, dir, inst, tent string) string {
	t.Helper()
	pr, err := runtime.SondarReceptorProva(ctx, dir, inst, tent)
	if err != nil || strings.TrimSpace(pr.IdInicializacao) == "" {
		t.Fatalf("sondar receptor %s (tent=%s): pr=%+v err=%v", inst, tent, pr, err)
	}
	return pr.IdInicializacao
}
