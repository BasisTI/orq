package pendencias_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

type avisadorLegadoContadorR16 struct {
	sink *sinkContadorR15
}

func (a avisadorLegadoContadorR16) Avisar(ctx context.Context, _ pendencias.Destino, texto string) error {
	_, err := a.sink.EntregarAoAgente(ctx, "", "", texto)
	return err
}

func novoDirEstadoCurtoR16(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "r16-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	dirEstado := filepath.Join(root, "st")
	if err := os.MkdirAll(filepath.Join(dirEstado, "receptores"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dirEstado
}

// TestR16_CorrelacaoReciboImpedeConfirmacaoCruzadaEPreservaReplay cobre o Achado 1 (Bloqueante):
// - Recibo real de P1 ou P2 na mesma onda NÃO pode confirmar P3 (reservada sem recibo), via RPC v27;
// - Recibo forjado/sem tag correlacionada NÃO pode confirmar P3;
// - Replay do recibo próprio de P1 é idempotente; recibo de P2 no replay de P1 é recusado;
// - Em lote (a:v1 + b:v1), recibo só de a:v1 falha para o par inteiro sem promover parcialmente.
func TestR16_CorrelacaoReciboImpedeConfirmacaoCruzadaEPreservaReplay(t *testing.T) {
	ctx := context.Background()
	db := pgteste.Novo(t)
	st, err := central.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-r16-rpc", Hostname: "m-pend-r16-rpc"}),
		central.VersaoAPIDesktop,
	)

	dirEstado := novoDirEstadoCurtoR16(t)
	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r16-rpc", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r16-rpc", CoreID: "core-r16-rpc",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":16}`,
	})
	if err != nil || coord.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	sink := &sinkContadorR15{}
	rcp := &runtime.Receptor{
		InstanciaID:        instID,
		VinculoInstanciaID: *coord.VinculoInstanciaID,
		Papel:              runtime.PapelReceptorCoordenador,
		DirEstado:          dirEstado,
		Sink:               sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatalf("iniciar receptor: %v", err)
	}
	defer rcp.Fechar()

	usRef := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r16-rpc", Titulo: "Onda R16 RPC", US: []refs.US{usRef}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}

	sv := &pendencias.Servico{
		St:        st,
		Av:        avisadorReceptorR15{dirEstado: dirEstado},
		DirEstado: dirEstado,
		Emissor:   "daemon-1",
	}

	// Entrega P1 e P2 (2 entregas, 2 recibos reais distintos no receptor).
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1", "P1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "R1", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends1, _ := st.AvisosPendentes(ctx)
	if len(pends1) != 1 {
		t.Fatalf("esperava P1 pendente, obtive %d", len(pends1))
	}
	chP1 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends1[0]), Projeto: usRef.Projeto, Ref: usRef.Ref,
		OndaID: onda.ID, Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoRespostaPendencia,
		TipoAviso: pends1[0].Tipo, PendNumero: p1.Numero, Referencia: "orq/159#P1",
		Versao: pends1[0].Pendencia.RespostaVersao, VinculoInstanciaID: coord.VinculoInstanciaID,
	}
	if err := sv.Avisar(ctx); err != nil {
		t.Fatalf("Avisar P1: %v", err)
	}

	p2, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P2", "P2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p2.Numero}, central.Resposta{Texto: "R2", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends2, _ := st.AvisosPendentes(ctx)
	if len(pends2) != 1 {
		t.Fatalf("esperava P2 pendente, obtive %d", len(pends2))
	}
	chP2 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends2[0]), Projeto: usRef.Projeto, Ref: usRef.Ref,
		OndaID: onda.ID, Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoRespostaPendencia,
		TipoAviso: pends2[0].Tipo, PendNumero: p2.Numero, Referencia: "orq/159#P2",
		Versao: pends2[0].Pendencia.RespostaVersao, VinculoInstanciaID: coord.VinculoInstanciaID,
	}
	if err := sv.Avisar(ctx); err != nil {
		t.Fatalf("Avisar P2: %v", err)
	}
	if sink.total() != 2 {
		t.Fatalf("esperava 2 entregas (P1+P2), obtive %d", sink.total())
	}

	// P3 reservada por outro emissor vivo, sem recibo no receptor.
	p3, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P3", "P3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p3.Numero}, central.Resposta{Texto: "R3", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends3, _ := st.AvisosPendentes(ctx)
	if len(pends3) != 1 {
		t.Fatalf("esperava P3 pendente, obtive %d", len(pends3))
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

	sock := runtime.CaminhoSocketReceptor(dirEstado, instID)
	recs, err := runtime.ConsultarRecibosReceptor(ctx, sock, instID, *coord.VinculoInstanciaID, []string{chP1.Chave, chP2.Chave, chP3.Chave})
	if err != nil {
		t.Fatal(err)
	}
	recP1, ok1 := recs[chP1.Chave]
	recP2, ok2 := recs[chP2.Chave]
	_, ok3 := recs[chP3.Chave]
	if !ok1 || !ok2 || ok3 || recP1.ReciboID == "" || recP2.ReciboID == "" {
		t.Fatalf("recibos inesperados: ok1=%v ok2=%v ok3=%v recs=%+v", ok1, ok2, ok3, recs)
	}

	// Cliente RPC v27 sobre servidor Unix real.
	cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
		Maquina: central.MaquinaLocal{Chave: "m-pend-r16-rpc", Hostname: "m-pend-r16-rpc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	// Ataques cruzados: recibo real de P1, recibo real de P2 e recibo forjado NÃO podem confirmar P3.
	for nome, motivo := range map[string]string{
		"recibo_P1_em_P3": "recibo:" + recP1.ReciboID,
		"recibo_P2_em_P3": "recibo:" + recP2.ReciboID,
		"recibo_forjado":  "recibo:rec-" + instID + "-000000000000000000000000-123456789",
	} {
		errAtq := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP3}, central.StatusAvisoEntregue, motivo)
		if errAtq == nil || output.AsError(errAtq).Code != "recibo_invalido" {
			t.Fatalf("%s: esperava recibo_invalido, obtive: %v", nome, errAtq)
		}
	}

	// Verifica preservação total de P3: reserva mantida, emissor preservado, fila == 1, linhas == 2.
	pnd, err := st.AvisosPendentes(ctx)
	if err != nil || len(pnd) != 1 || pnd[0].Pendencia.Numero != p3.Numero {
		t.Fatalf("fila de P3 deveria estar preservada: len=%d err=%v", len(pnd), err)
	}
	lista, err := st.ListarAvisosEntrega(ctx, &usRef, "")
	if err != nil {
		t.Fatal(err)
	}
	achouP3 := false
	for _, it := range lista {
		if it.Chave == chP3.Chave {
			achouP3 = true
			if it.Status != central.StatusAvisoReservada || it.Emissor == nil || *it.Emissor != "daemon-outro-vivo" {
				t.Fatalf("P3 adulterada após tentativas cruzadas: %+v", it)
			}
		}
	}
	if !achouP3 || sink.total() != 2 {
		t.Fatalf("P3 não encontrada (%v) ou linhas alteradas (%d)", achouP3, sink.total())
	}

	// Controle positivo: replay do recibo próprio de P1 é idempotente; recibo de P2 no replay de P1 falha.
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+recP1.ReciboID); err != nil {
		t.Fatalf("replay do recibo próprio de P1 falhou: %v", err)
	}
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+recP2.ReciboID); err == nil || output.AsError(err).Code != "recibo_invalido" {
		t.Fatalf("replay de P1 com recibo de P2 deveria falhar com recibo_invalido, obtive: %v", err)
	}
	if sink.total() != 2 {
		t.Fatalf("replays não podem gerar envio: linhas=%d", sink.total())
	}
}

// TestR16_LotePosMarcaConvergeParaEntregueSemReenvio cobre o Achado 2 (Sério):
//   - Lote com 2 itens (a:v1, b:v1), queda na confirmação e MarcarAvisada já executada:
//     novo emissor reconcilia ambas as chaves unitárias para 'entregue' com 0 reenvios.
//   - Controle antes da marca: igualmente converge para 'entregue' com 0 reenvios.
//   - Controle negativo (recibo só para a:v1, sem recibo para b:v1): promove só a:v1 e preserva b:v1 reservada.
func TestR16_LotePosMarcaConvergeParaEntregueSemReenvio(t *testing.T) {
	rodarVariante := func(t *testing.T, aposMarca bool) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-lote-r16", Hostname: "m-lote-r16"}),
			central.VersaoAPIDesktop,
		)

		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-lote-r16", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-lote-r16", CoreID: "core-lote-r16",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":16}`,
		})
		if err != nil || coord.VinculoInstanciaID == nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		sink := &sinkContadorR15{}
		rcp := &runtime.Receptor{
			InstanciaID:        instID,
			VinculoInstanciaID: *coord.VinculoInstanciaID,
			Papel:              runtime.PapelReceptorCoordenador,
			DirEstado:          dirEstado,
			Sink:               sink,
		}
		if err := rcp.Iniciar(); err != nil {
			t.Fatal(err)
		}
		defer rcp.Fechar()

		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-lote-r16", Titulo: "Onda Lote R16", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote R16", Autor: "coord", Detalhe: "det", Slug: "lote-r16",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 16},
			Itens: []central.NovoItemPendencia{
				{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
				{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		op := 1
		if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
			Por:   "ana",
			Itens: []central.RespostaItem{{Codigo: "a", Opcao: &op}, {Codigo: "b", Opcao: &op}},
		}); err != nil {
			t.Fatal(err)
		}
		pends, err := st.AvisosPendentes(ctx)
		if err != nil || len(pends) != 1 {
			t.Fatalf("esperava 1 lote pendente, obtive %d err=%v", len(pends), err)
		}
		avLote := pends[0]

		stFalha := &storeFalhaConfirmacaoR15{Central: st}
		stFalha.falharConf.Store(true)
		sv1 := &pendencias.Servico{
			St: stFalha, Av: avisadorReceptorR15{dirEstado: dirEstado},
			DirEstado: dirEstado, Emissor: "daemon-1103343",
		}
		if err := sv1.Avisar(ctx); err == nil {
			t.Fatal("esperava falha na confirmação simulada de daemon-1")
		}
		if sink.total() != 1 {
			t.Fatalf("esperava 1 entrega de daemon-1, obtive %d", sink.total())
		}

		if aposMarca {
			if err := st.MarcarAvisada(ctx, avLote); err != nil {
				t.Fatalf("MarcarAvisada: %v", err)
			}
		}

		sv2 := &pendencias.Servico{
			St: st, Av: avisadorReceptorR15{dirEstado: dirEstado},
			DirEstado: dirEstado, Emissor: "daemon-2",
		}
		for i := 0; i < 2; i++ {
			if err := sv2.Avisar(ctx); err != nil {
				t.Fatalf("ciclo %d de daemon-2 falhou: %v", i+1, err)
			}
		}

		ls, err := st.ListarAvisosEntrega(ctx, &usRef, "")
		if err != nil || len(ls) != 2 {
			t.Fatalf("esperava 2 chaves unitárias (a:v1, b:v1), obtive %+v err=%v", ls, err)
		}
		for _, x := range ls {
			if x.Status != central.StatusAvisoEntregue {
				t.Fatalf("item %s não convergiu para entregue: status=%s", x.Chave, x.Status)
			}
		}
		if sink.total() != 1 {
			t.Fatalf("reconciliação reenviou o lote: linhas=%d (esperado 1)", sink.total())
		}
		if fila, err := st.AvisosPendentes(ctx); err != nil || len(fila) != 0 {
			t.Fatalf("fila deveria estar vazia, obtive %d err=%v", len(fila), err)
		}
		if inc, err := st.AvisosIncertosParaReconciliar(ctx); err != nil || len(inc) != 0 {
			t.Fatalf("incertas/reservadas deveria estar vazia, obtive %d err=%v", len(inc), err)
		}
	}

	t.Run("dois_itens_apos_marca", func(t *testing.T) { rodarVariante(t, true) })
	t.Run("dois_itens_antes_marca_controle", func(t *testing.T) { rodarVariante(t, false) })

	// Controle negativo: se só a:v1 tem recibo no receptor e b:v1 não tem, promove só a:v1 e preserva b:v1.
	t.Run("lote_parcial_sem_recibo_para_b_preserva_b", func(t *testing.T) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-lote-parcial", Hostname: "m-lote-parcial"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-lote-p", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-lote-p", CoreID: "core-lote-p",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":16}`,
		})
		if err != nil || coord.VinculoInstanciaID == nil {
			t.Fatal(err)
		}
		sink := &sinkContadorR15{}
		rcp := &runtime.Receptor{
			InstanciaID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
			Papel: runtime.PapelReceptorCoordenador, DirEstado: dirEstado, Sink: sink,
		}
		if err := rcp.Iniciar(); err != nil {
			t.Fatal(err)
		}
		defer rcp.Fechar()

		usRef := refs.US{Projeto: "orq", Ref: 159}
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-lp", Titulo: "Onda LP", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote parcial", Autor: "coord", Detalhe: "det", Slug: "lote-parcial",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 16},
			Itens: []central.NovoItemPendencia{
				{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
				{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		op := 1
		if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
			Por:   "ana",
			Itens: []central.RespostaItem{{Codigo: "a", Opcao: &op}, {Codigo: "b", Opcao: &op}},
		}); err != nil {
			t.Fatal(err)
		}
		pends, _ := st.AvisosPendentes(ctx)
		if len(pends) != 1 {
			t.Fatalf("esperava 1 lote, obtive %d", len(pends))
		}
		chLote := central.ChaveAvisoEntrega{
			Chave: central.ChaveDuravelAviso(pends[0]), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
			Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
			TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
			Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: pends[0].Tipo, PendNumero: 1,
			ItensVersao: map[string]int{"a": 1, "b": 1},
		}
		if _, err := st.ReservarAvisos(ctx, "daemon-1", []central.ChaveAvisoEntrega{chLote}); err != nil {
			t.Fatal(err)
		}
		// Apenas a:v1 tem recibo entregue no receptor!
		chA := "aviso:coord-lote-p:resposta_item:orq/159#P1:a:v1"
		respA, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
			InstanciaReceptorID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
			ChaveOperacao: chA, ChavesItens: []string{chA}, TipoOperacao: "aviso_pendencia", Texto: "item a",
		})
		if err != nil || respA.Estado != runtime.EntregaEntregue {
			t.Fatalf("EnviarParaReceptor a:v1: resp=%+v err=%v", respA, err)
		}
		if err := st.MarcarAvisada(ctx, pends[0]); err != nil {
			t.Fatal(err)
		}
		// Tentar confirmar ambos (a+b) só com o recibo de a:v1 deve falhar e manter ambos reservados.
		if err := st.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chLote}, central.StatusAvisoEntregue, "recibo:"+respA.ReciboID); err == nil || output.AsError(err).Code != "recibo_invalido" {
			t.Fatalf("confirmar a+b só com recibo de a deveria falhar com recibo_invalido, obtive: %v", err)
		}
		// Ciclo do daemon-2 promove só a:v1 (que tem recibo) e preserva b:v1 (sem recibo) em reservada.
		sv2 := &pendencias.Servico{
			St: st, Av: avisadorReceptorR15{dirEstado: dirEstado},
			DirEstado: dirEstado, Emissor: "daemon-2",
		}
		if err := sv2.Avisar(ctx); err != nil {
			t.Fatal(err)
		}
		ls, err := st.ListarAvisosEntrega(ctx, &usRef, "")
		if err != nil || len(ls) != 2 {
			t.Fatalf("esperava 2 itens, obtive %+v err=%v", ls, err)
		}
		stPorCh := map[string]string{}
		for _, x := range ls {
			stPorCh[x.Chave] = x.Status
		}
		chB := "aviso:coord-lote-p:resposta_item:orq/159#P1:b:v1"
		if stPorCh[chA] != central.StatusAvisoEntregue || stPorCh[chB] != central.StatusAvisoReservada {
			t.Fatalf("esperava a:v1=entregue e b:v1=reservada, obtive %+v", stPorCh)
		}
		if sink.total() != 1 {
			t.Fatalf("não podia reenviar: linhas=%d", sink.total())
		}
	})
}

// TestR16_RetomadaHerdrLegadoComEmissorNovoEControles cobre o Achado 3 (Sério):
//   - Herdr legado sem receptor: daemon-1 entrega, grava avisos-entregues.json com emissor original e
//     falha confirmação; daemon-2 (emissor novo, mesmo DirEstado) conclui sem reenvio (offset 0s e 250s).
//   - Controle mesmo emissor: converge sem reenvio.
//   - Controle negativo: outro emissor SEM registro local continua barrado por emissor_divergente.
//   - Controle compatibilidade: leitura de avisos-entregues.json no formato antigo ([]string).
func TestR16_RetomadaHerdrLegadoComEmissorNovoEControles(t *testing.T) {
	rodarLegado := func(t *testing.T, emissorRetomada string, semRegistroLocal bool) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-leg-r16", Hostname: "m-leg-r16"}),
			central.VersaoAPIDesktop,
		)

		dirEstado := novoDirEstadoCurtoR16(t)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-leg-r16", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		sink := &sinkContadorR15{}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-leg-r16", Titulo: "Onda Leg R16", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 legado", "P1 legado")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
			t.Fatal(err)
		}

		stFalha := &storeFalhaConfirmacaoR15{Central: st}
		stFalha.falharConf.Store(true)
		sv1 := &pendencias.Servico{
			St: stFalha, Av: avisadorLegadoContadorR16{sink: sink},
			DirEstado: dirEstado, Emissor: "daemon-1103343",
		}
		if err := sv1.Avisar(ctx); err == nil {
			t.Fatal("esperava falha na confirmação de daemon-1")
		}
		if sink.total() != 1 {
			t.Fatalf("esperava 1 entrega de daemon-1, obtive %d", sink.total())
		}

		if semRegistroLocal {
			// Controle negativo: outro emissor SEM o registro local não pode confirmar a reserva de daemon-1.
			pends, _ := st.AvisosPendentes(ctx)
			chP1 := central.ChaveAvisoEntrega{
				Chave: central.ChaveDuravelAviso(pends[0]), OndaID: pends[0].Pendencia.OndaID,
				Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
				TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: pends[0].Pendencia.Chave,
				Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: pends[0].Tipo, PendNumero: p1.Numero,
			}
			if err := st.ConfirmarEntregaAvisos(ctx, emissorRetomada, []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "emissor_divergente" {
				t.Fatalf("outro emissor sem registro local deveria falhar com emissor_divergente, obtive: %v", err)
			}
			dirVazio := novoDirEstadoCurtoR16(t)
			svOutro := &pendencias.Servico{
				St: st, Av: avisadorLegadoContadorR16{sink: sink},
				DirEstado: dirVazio, Emissor: emissorRetomada,
			}
			if err := svOutro.Avisar(ctx); err != nil {
				t.Fatalf("Avisar de outro emissor sem registro local: %v", err)
			}
			ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
			if len(ls) != 1 || ls[0].Status != central.StatusAvisoReservada || sink.total() != 1 {
				t.Fatalf("reserva deveria ser preservada sem reenvio: ls=%+v linhas=%d", ls, sink.total())
			}
			return
		}

		sv2 := &pendencias.Servico{
			St: st, Av: avisadorLegadoContadorR16{sink: sink},
			DirEstado: dirEstado, Emissor: emissorRetomada,
		}
		for _, offset := range []int{0, 250} {
			st.Now = func() time.Time { return time.Now().Add(time.Duration(offset) * time.Second) }
			if err := sv2.Avisar(ctx); err != nil {
				t.Fatalf("offset=%ds emissor=%s Avisar falhou: %v", offset, emissorRetomada, err)
			}
			ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
			pends, _ := st.AvisosPendentes(ctx)
			if len(ls) != 1 || ls[0].Status != central.StatusAvisoEntregue || len(pends) != 0 || sink.total() != 1 {
				t.Fatalf("offset=%ds estado inesperado: ls=%+v fila=%d linhas=%d", offset, ls, len(pends), sink.total())
			}
		}
	}

	t.Run("outro_emissor_retoma_com_registro_local", func(t *testing.T) { rodarLegado(t, "daemon-2", false) })
	t.Run("mesmo_emissor_controle", func(t *testing.T) { rodarLegado(t, "daemon-1103343", false) })
	t.Run("outro_emissor_sem_registro_bloqueado", func(t *testing.T) { rodarLegado(t, "daemon-intruso", true) })

	t.Run("formato_antigo_array_json_compat", func(t *testing.T) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-leg-arr", Hostname: "m-leg-arr"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-leg-arr", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-leg-arr", Titulo: "Onda", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		p1, _ := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 arr", "P1 arr")
		_, _ = st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"})
		pends, _ := st.AvisosPendentes(ctx)
		chLoc := "pendencia " + pends[0].Tipo + " " + pends[0].Pendencia.Chave + " " + pends[0].Pendencia.AbertaEm + " 1"
		b, _ := json.Marshal([]string{chLoc})
		if err := os.WriteFile(filepath.Join(dirEstado, pendencias.ArquivoEntregues), b, 0o600); err != nil {
			t.Fatal(err)
		}
		sink := &sinkContadorR15{}
		sv := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-arr"}
		if err := sv.Avisar(ctx); err != nil {
			t.Fatalf("Avisar formato legado array: %v", err)
		}
		if sink.total() != 0 {
			t.Fatalf("formato legado array não podia reenviar: linhas=%d", sink.total())
		}
		if fila, _ := st.AvisosPendentes(ctx); len(fila) != 0 {
			t.Fatalf("esperava fila vazia, obtive %d", len(fila))
		}
	})
}
