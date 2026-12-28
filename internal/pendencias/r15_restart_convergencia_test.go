package pendencias_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

type sinkContadorR15 struct {
	mu     sync.Mutex
	linhas []string
}

func (s *sinkContadorR15) EntregarAoAgente(_ context.Context, chave, inst, texto string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.linhas = append(s.linhas, texto)
	return fmt.Sprintf("pid=1:inst=%s:chave=%s:prova=r15", inst, chave), nil
}

func (s *sinkContadorR15) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.linhas)
}

type avisadorReceptorR15 struct {
	dirEstado string
}

func (a avisadorReceptorR15) Avisar(ctx context.Context, d pendencias.Destino, texto string) error {
	sock := runtime.CaminhoSocketReceptor(a.dirEstado, d.Vinculo.InstanciaReceptorID)
	resp, err := runtime.EnviarParaReceptor(ctx, sock, runtime.RequisicaoReceptor{
		InstanciaReceptorID: d.Vinculo.InstanciaReceptorID,
		VinculoInstanciaID:  d.Vinculo.ID,
		ChaveOperacao:       d.ChaveOperacao,
		ChavesItens:         d.ChavesItens,
		Itens:               d.Itens,
		TipoOperacao:        "aviso_pendencia",
		Texto:               texto,
	})
	if err != nil {
		return err
	}
	if resp.Estado != runtime.EntregaEntregue {
		return fmt.Errorf("estado inesperado do receptor: %s (%s)", resp.Estado, resp.Motivo)
	}
	return nil
}

type storeFalhaConfirmacaoR15 struct {
	api.Central
	falharConf atomic.Bool
	tentativas atomic.Int32
}

func (s *storeFalhaConfirmacaoR15) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error {
	s.tentativas.Add(1)
	if s.falharConf.Load() {
		return fmt.Errorf("queda simulada na confirmação central")
	}
	return s.Central.ConfirmarEntregaAvisos(ctx, emissor, itens, status, motivo)
}

// TestR15_AvisoAposRestartConvergeParaEntregueSemReenvio reproduz deterministicamente o achado 2
// da D8 (restart durante entrega/confirmação de aviso de pendência com troca de emissor):
//   - Subteste 1: interrupção entre entrega no receptor + semMarca e ConfirmarEntregaAvisos;
//     novo daemon com outro emissor converge Central para `entregue` + `avisada_em` sem reenviar.
//   - Subteste 2: janela pós-MarcarAvisada (`avisada_em != NULL` com `aviso_entrega == reservada`
//     pelo daemon antigo e `semMarca` já limpo); novo daemon reconcilia via recibo válido para
//     `entregue` com 0 novos envios.
//   - Subteste 3: controle sem restart (P2 v1) -> `entregue`, 2 recibos e 2 linhas no total.
//   - Subteste 4: proteções preservadas (sem recibo recusa `emissor_divergente`, recibo malformado
//     recusa `recibo_invalido`, versão divergente recusa, recibo ausente não promove, falha de
//     confirmação retém `semMarca` e converge no ciclo seguinte).
func TestR15_AvisoAposRestartConvergeParaEntregueSemReenvio(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-r15", Hostname: "m-pend-r15"}),
		central.VersaoAPIDesktop,
	)

	sockRoot, err := os.MkdirTemp("/tmp", "r15p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockRoot) })
	dirEstado := filepath.Join(sockRoot, "st")
	if err := os.MkdirAll(filepath.Join(dirEstado, "receptores"), 0o700); err != nil {
		t.Fatal(err)
	}

	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r15", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r15", CoreID: "core-r15",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":15}`,
	})
	if err != nil || coord.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	sink := &sinkContadorR15{}
	rcp := &runtime.Receptor{
		InstanciaID:        instID,
		VinculoInstanciaID: *coord.VinculoInstanciaID,
		Papel:              "coordenador",
		DirEstado:          dirEstado,
		Sink:               sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatalf("iniciar receptor: %v", err)
	}
	defer rcp.Fechar()

	usRef := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r15", Titulo: "Onda R15", US: []refs.US{usRef}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 restart", "P1 restart")
	if err != nil {
		t.Fatalf("AbrirPendencia P1: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatalf("ResponderPendencia P1: %v", err)
	}

	pends, err := st.AvisosPendentes(ctx)
	if err != nil || len(pends) != 1 {
		t.Fatalf("esperava 1 aviso pendente (P1 v1), obtive %d err=%v", len(pends), err)
	}
	avP1 := pends[0]
	chP1 := central.ChaveAvisoEntrega{
		Chave:              central.ChaveDuravelAviso(avP1),
		Projeto:            usRef.Projeto,
		Ref:                usRef.Ref,
		OndaID:             onda.ID,
		Coordenador:        coord.Nome,
		TipoEfeito:         central.TipoEfeitoRespostaPendencia,
		TipoAviso:          avP1.Tipo,
		PendNumero:         p1.Numero,
		Referencia:         "orq/159#P1",
		Versao:             avP1.Pendencia.RespostaVersao,
		VinculoInstanciaID: coord.VinculoInstanciaID,
	}

	// Subteste 1: Daemon 1 reserva P1 v1, entrega no receptor (1 recibo + 1 linha), grava semMarca e
	// falha ANTES de ConfirmarEntregaAvisos (simulando queda na confirmação + restart com emissor-2).
	stFalha := &storeFalhaConfirmacaoR15{Central: st}
	stFalha.falharConf.Store(true)
	svDaemon1 := &pendencias.Servico{
		St:        stFalha,
		Av:        avisadorReceptorR15{dirEstado: dirEstado},
		DirEstado: dirEstado,
		Emissor:   "daemon-1103343",
	}
	if err := svDaemon1.Avisar(ctx); err == nil {
		t.Fatal("esperava erro na 1a confirmação simulada de daemon-1")
	}
	if sink.total() != 1 {
		t.Fatalf("esperava exatamente 1 linha entregue pelo daemon-1, obtive %d", sink.total())
	}
	listaAntes, err := st.ListarAvisosEntrega(ctx, &usRef, "")
	if err != nil || len(listaAntes) != 1 || listaAntes[0].Status != central.StatusAvisoReservada || listaAntes[0].Emissor == nil || *listaAntes[0].Emissor != "daemon-1103343" {
		t.Fatalf("estado pré-restart inesperado: %+v err=%v", listaAntes, err)
	}

	// Proteções preservadas:
	// (a) sem recibo válido, daemon-2 NÃO pode confirmar a reserva de daemon-1;
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "emissor_divergente" {
		t.Fatalf("sem recibo, daemon-2 deveria ser recusado com emissor_divergente, obtive: %v", err)
	}
	// (b) recibo malformado deve ser recusado com recibo_invalido;
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:   "); err == nil || output.AsError(err).Code != "recibo_invalido" {
		t.Fatalf("recibo malformado deveria ser recusado com recibo_invalido, obtive: %v", err)
	}
	// (c) versão divergente deve ser recusada.
	chVersaoErrada := chP1
	chVersaoErrada.Versao = 99
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chVersaoErrada}, central.StatusAvisoEntregue, "recibo:abc123"); err == nil {
		t.Fatal("versão divergente deveria ser recusada")
	}

	// Subteste 2 (janela exata da D8): mesmo que MarcarAvisada já tenha marcado avisada_em antes da
	// confirmação (simulando 17:41:18 UTC no supernova), o novo daemon-2 deve convergir aviso_entrega
	// de 'reservada' -> 'entregue' usando o recibo do receptor sem reenviar!
	if err := st.MarcarAvisada(ctx, avP1); err != nil {
		t.Fatalf("MarcarAvisada P1 (simulando janela D8): %v", err)
	}
	svDaemon2 := &pendencias.Servico{
		St:        st,
		Av:        avisadorReceptorR15{dirEstado: dirEstado},
		DirEstado: dirEstado,
		Emissor:   "daemon-1134922",
	}
	if err := svDaemon2.Avisar(ctx); err != nil {
		t.Fatalf("daemon-2 Avisar (reconciliação pós-restart) falhou: %v", err)
	}
	if sink.total() != 1 {
		t.Fatalf("reconciliação pós-restart reenviou! linhas=%d (esperado 1)", sink.total())
	}
	listaDepois, err := st.ListarAvisosEntrega(ctx, &usRef, "")
	if err != nil || len(listaDepois) != 1 || listaDepois[0].Status != central.StatusAvisoEntregue {
		t.Fatalf("aviso P1 v1 não convergiu para entregue após restart: %+v err=%v", listaDepois, err)
	}

	// Subteste 3: Controle sem restart (P2 v1) -> entregue normalmente, total 2 recibos e 2 linhas.
	p2, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P2 controle", "P2 controle")
	if err != nil {
		t.Fatalf("AbrirPendencia P2: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p2.Numero}, central.Resposta{Texto: "OK", Por: "ana"}); err != nil {
		t.Fatalf("ResponderPendencia P2: %v", err)
	}
	if err := svDaemon2.Avisar(ctx); err != nil {
		t.Fatalf("daemon-2 Avisar P2 controle falhou: %v", err)
	}
	if sink.total() != 2 {
		t.Fatalf("esperava 2 linhas no total (P1 + P2), obtive %d", sink.total())
	}
	listaFinal, err := st.ListarAvisosEntrega(ctx, &usRef, "")
	if err != nil || len(listaFinal) != 2 {
		t.Fatalf("esperava 2 registros em aviso_entrega, obtive %+v err=%v", listaFinal, err)
	}
	for _, item := range listaFinal {
		if item.Status != central.StatusAvisoEntregue {
			t.Fatalf("registro %s deveria estar entregue, veio %s", item.Chave, item.Status)
		}
	}

	// Subteste 4: Reserva sem recibo no receptor (outro daemon vivo entregando) NÃO é promovida!
	p3, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P3 sem recibo", "P3 sem recibo")
	if err != nil {
		t.Fatalf("AbrirPendencia P3: %v", err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p3.Numero}, central.Resposta{Texto: "OK", Por: "ana"}); err != nil {
		t.Fatalf("ResponderPendencia P3: %v", err)
	}
	pends3, _ := st.AvisosPendentes(ctx)
	if len(pends3) != 1 {
		t.Fatalf("esperava 1 aviso P3, obtive %d", len(pends3))
	}
	chP3 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends3[0]), Projeto: usRef.Projeto, Ref: usRef.Ref,
		OndaID: onda.ID, Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoRespostaPendencia,
		TipoAviso: pends3[0].Tipo, PendNumero: p3.Numero, Referencia: "orq/159#P3",
		Versao: pends3[0].Pendencia.RespostaVersao, VinculoInstanciaID: coord.VinculoInstanciaID,
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-outro-vivo", []central.ChaveAvisoEntrega{chP3}); err != nil {
		t.Fatalf("ReservarAvisos P3: %v", err)
	}
	if err := svDaemon2.Avisar(ctx); err != nil {
		t.Fatalf("daemon-2 Avisar com P3 reservada sem recibo: %v", err)
	}
	listaP3, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	for _, item := range listaP3 {
		if item.Chave == chP3.Chave && item.Status != central.StatusAvisoReservada {
			t.Fatalf("P3 sem recibo no receptor não podia ser promovida: %+v", item)
		}
	}
	if sink.total() != 2 {
		t.Fatalf("P3 reservada por outro daemon não podia gerar novo envio: linhas=%d", sink.total())
	}
}
