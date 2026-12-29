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

// TestR18_IdentidadeCanonicaDaReservaAConfirmacaoRecusaDivergencias prova a regra canônica
// única da identidade completa (prefixo, sufixo, coordenador, tipo, número, item, versão e
// vínculo) sem mutação, com rollback de lote, replay e controle legado.
func TestR18_IdentidadeCanonicaDaReservaAConfirmacaoRecusaDivergencias(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r18-id", Hostname: "m-r18-id"}),
		central.VersaoAPIDesktop,
	)
	dirEstado := novoDirEstadoCurtoR16(t)
	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r18-id", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r18-id", CoreID: "core-r18-id",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":18}`,
	})
	if err != nil || coord.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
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
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r18-id", Titulo: "Onda R18 Id", US: []refs.US{usRef}})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 id", "P1 id")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	p2, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P2 id", "P2 id")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p2.Numero}, central.Resposta{Texto: "OK", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends, err := st.AvisosPendentes(ctx)
	if err != nil || len(pends) != 2 {
		t.Fatalf("esperava P1 e P2 pendentes: len=%d err=%v", len(pends), err)
	}
	var avP1, avP2 central.Aviso
	for _, a := range pends {
		if a.Pendencia.Numero == p1.Numero {
			avP1 = a
		}
		if a.Pendencia.Numero == p2.Numero {
			avP2 = a
		}
	}
	chP1 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(avP1), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: avP1.Pendencia.Chave,
		Versao: avP1.Pendencia.RespostaVersao, TipoAviso: central.AvisoResposta, PendNumero: p1.Numero,
	}
	chP2 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(avP2), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: avP2.Pendencia.Chave,
		Versao: avP2.Pendencia.RespostaVersao, TipoAviso: central.AvisoResposta, PendNumero: p2.Numero,
	}

	cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
		Maquina: central.MaquinaLocal{Chave: "m-r18-id", Hostname: "m-r18-id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	if _, err := cli.ReservarAvisos(ctx, "daemon-1", []central.ChaveAvisoEntrega{chP1}); err != nil {
		t.Fatalf("reserva inicial P1: %v", err)
	}
	// Entrega unitária no receptor dedicado para produzir recibo correlacionado a P1.
	resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
		ChaveOperacao: chP1.Chave, ChavesItens: []string{chP1.Chave},
		TipoOperacao: "aviso_pendencia", Texto: "P1 id",
	})
	if err != nil || resp.Estado != runtime.EntregaEntregue {
		t.Fatalf("entrega no receptor: resp=%+v err=%v", resp, err)
	}
	r1, err := runtime.ConsultarRecibosReceptor(ctx, runtime.CaminhoSocketReceptor(dirEstado, instID), instID, *coord.VinculoInstanciaID, []string{chP1.Chave})
	if err != nil || r1[chP1.Chave].Estado != runtime.EntregaEntregue || r1[chP1.Chave].ReciboID == "" {
		t.Fatalf("recibo P1: %+v err=%v", r1, err)
	}
	recP1 := r1[chP1.Chave].ReciboID

	intPtr := func(v int64) *int64 { return &v }
	variantes := []struct {
		nome  string
		chave central.ChaveAvisoEntrega
	}{
		{"prefixo", func() central.ChaveAvisoEntrega { c := chP1; c.Chave = "x" + c.Chave; return c }()},
		{"sufixo", func() central.ChaveAvisoEntrega { c := chP1; c.Chave = c.Chave + "x"; return c }()},
		{"coordenador", func() central.ChaveAvisoEntrega { c := chP1; c.Coordenador = "coord-outro"; return c }()},
		{"tipo_efeito", func() central.ChaveAvisoEntrega {
			c := chP1
			c.TipoEfeito = central.TipoEfeitoPerguntaInicial
			return c
		}()},
		{"tipo_aviso", func() central.ChaveAvisoEntrega { c := chP1; c.TipoAviso = central.AvisoAbertura; return c }()},
		{"numero", func() central.ChaveAvisoEntrega { c := chP1; c.PendNumero = p2.Numero; return c }()},
		{"referencia_p2", func() central.ChaveAvisoEntrega {
			c := chP1
			c.Referencia = "orq/159#P2"
			c.PendNumero = p2.Numero
			return c
		}()},
		{"versao", func() central.ChaveAvisoEntrega { c := chP1; c.Versao = 2; return c }()},
		{"vinculo", func() central.ChaveAvisoEntrega { c := chP1; c.VinculoInstanciaID = intPtr(999999); return c }()},
		{"item_em_simples", func() central.ChaveAvisoEntrega { c := chP1; c.ItensVersao = map[string]int{"a": 1}; return c }()},
	}
	conferirEstado := func(etapa string) {
		t.Helper()
		p1v, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		p2v, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero})
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		fila, _ := st.AvisosPendentes(ctx)
		if p1v.AvisadaEm != nil || p2v.AvisadaEm != nil || len(ls) != 1 || ls[0].Status != central.StatusAvisoReservada ||
			ls[0].Emissor == nil || *ls[0].Emissor != "daemon-1" || len(fila) != 2 || sink.total() != 1 {
			t.Fatalf("%s: estado alterado após recusa: P1.avisada=%v P2.avisada=%v ls=%+v fila=%d linhas=%d",
				etapa, p1v.AvisadaEm, p2v.AvisadaEm, ls, len(fila), sink.total())
		}
	}

	for _, v := range variantes {
		if _, err := cli.ReservarAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{v.chave}); err == nil {
			t.Fatalf("reserva divergente (%s) deveria ser recusada", v.nome)
		}
		if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{v.chave}, central.StatusAvisoEntregue, "recibo:"+recP1); err == nil {
			t.Fatalf("confirmação divergente (%s) deveria ser recusada", v.nome)
		}
	}
	conferirEstado("após variantes divergentes")

	// Lote misto de reserva (P2 válido + variante divergente) não pode criar linha para P2.
	if _, err := cli.ReservarAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP2, variantes[0].chave}); err == nil {
		t.Fatal("reserva mista com divergência deveria falhar")
	}
	conferirEstado("após reserva mista")

	// Controle válido: P1 com recibo próprio confirma apenas P1; replay é idempotente.
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+recP1); err != nil {
		t.Fatalf("controle válido P1: %v", err)
	}
	p1d, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
	p2d, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero})
	lsd, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	filad, _ := st.AvisosPendentes(ctx)
	if p1d.AvisadaEm == nil || p2d.AvisadaEm != nil || len(lsd) != 1 || lsd[0].Status != central.StatusAvisoEntregue ||
		len(filad) != 1 || filad[0].Pendencia.Numero != p2.Numero || sink.total() != 1 {
		t.Fatalf("pós-controle inválido: P1=%v P2=%v ls=%+v fila=%+v linhas=%d", p1d.AvisadaEm, p2d.AvisadaEm, lsd, filad, sink.total())
	}
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+recP1); err != nil {
		t.Fatalf("replay P1: %v", err)
	}
	if p2r, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero}); p2r.AvisadaEm != nil {
		t.Fatal("replay P1 não pode marcar P2")
	}
	// Lote misto de confirmação (replay P1 + divergente) recusa inteiro sem mutação.
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chP1, variantes[1].chave}, central.StatusAvisoEntregue, "recibo:"+recP1); err == nil {
		t.Fatal("replay misto com divergência deveria ser recusado")
	}
}

// TestR18_ItemSemMapaNaoConfirmaSemMarcarEefeito prova que resposta_item não confirma sem
// itens_versao, que a atualização do item é atômica no lote e que replay com mapa é idempotente.
func TestR18_ItemSemMapaNaoConfirmaSemMarcarEfeito(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r18-item", Hostname: "m-r18-item"}),
		central.VersaoAPIDesktop,
	)
	dirEstado := novoDirEstadoCurtoR16(t)
	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r18-item", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r18-item", CoreID: "core-r18-item",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":18}`,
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
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r18-item", Titulo: "Onda R18 Item", US: []refs.US{usRef}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
		US: usRef, Tipo: "decisao", Titulo: "Lote R18", Autor: "coord", Detalhe: "det", Slug: "lote-r18-item",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 18},
		Itens: []central.NovoItemPendencia{
			{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
			{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	op := 1
	if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
		Por: "ana", Itens: []central.RespostaItem{{Codigo: "a", Opcao: &op}},
	}); err != nil {
		t.Fatal(err)
	}
	pends, err := st.AvisosPendentes(ctx)
	if err != nil || len(pends) != 1 {
		t.Fatalf("esperava lote pendente: len=%d err=%v", len(pends), err)
	}
	chLote := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends[0]), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
		Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: central.AvisoResposta, PendNumero: 1,
		ItensVersao: map[string]int{"a": 1},
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-1", []central.ChaveAvisoEntrega{chLote}); err != nil {
		t.Fatal(err)
	}
	chA := "aviso:coord-r18-item:resposta_item:orq/159#P1:a:v1"
	resp, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
		ChaveOperacao: chA, ChavesItens: []string{chA}, TipoOperacao: "aviso_pendencia", Texto: "a",
	})
	if err != nil || resp.Estado != runtime.EntregaEntregue {
		t.Fatalf("entrega a:v1: %+v %v", resp, err)
	}
	recA := resp.ReciboID

	semMapa := chLote
	semMapa.ItensVersao = nil
	semMapa.Chave = chA
	semMapa.Versao = 1
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{semMapa}, central.StatusAvisoEntregue, "recibo:"+recA); err == nil {
		t.Fatal("confirmação de resposta_item sem itens_versao deveria ser recusada")
	}
	ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	pv, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
	if len(ls) != 1 || ls[0].Status != central.StatusAvisoReservada || pv.Itens[0].AvisadaVersao != 0 || pv.AvisadaEm != nil {
		t.Fatalf("recusa sem mapa mutou estado: ls=%+v item=%d avisada=%v", ls, pv.Itens[0].AvisadaVersao, pv.AvisadaEm)
	}

	// Lote com item inexistente: o UPDATE do aviso não pode commitar sem marcar o efeito.
	if _, err := st.ReservarAvisos(ctx, "daemon-1", []central.ChaveAvisoEntrega{{
		Chave: "aviso:coord-r18-item:resposta_item:orq/159#P1:x:v1", OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
		Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: central.AvisoResposta, PendNumero: 1,
		ItensVersao: map[string]int{"x": 1},
	}}); err != nil {
		t.Fatal(err)
	}
	chX := "aviso:coord-r18-item:resposta_item:orq/159#P1:x:v1"
	respX, err := runtime.EnviarParaReceptor(ctx, rcp.SocketPath, runtime.RequisicaoReceptor{
		InstanciaReceptorID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
		ChaveOperacao: chX, ChavesItens: []string{chX}, TipoOperacao: "aviso_pendencia", Texto: "x",
	})
	if err != nil || respX.Estado != runtime.EntregaEntregue {
		t.Fatal(err)
	}
	chXConf := central.ChaveAvisoEntrega{
		Chave: chX, OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
		Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: central.AvisoResposta, PendNumero: 1,
		ItensVersao: map[string]int{"x": 1},
	}
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chXConf}, central.StatusAvisoEntregue, "recibo:"+respX.ReciboID); err == nil {
		t.Fatal("item inexistente não pode ser confirmado")
	}
	lsX, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	for _, item := range lsX {
		if item.Chave == chX && item.Status != central.StatusAvisoReservada {
			t.Fatalf("rollback do item inexistente falhou: %+v", item)
		}
	}

	// Controle válido com mapa: confirma a:v1, marca o item e é idempotente no replay.
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chLote}, central.StatusAvisoEntregue, "recibo:"+recA); err != nil {
		t.Fatalf("confirmação com mapa: %v", err)
	}
	pv2, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
	ls2, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	if pv2.Itens[0].AvisadaVersao != 1 || pv2.AvisadaEm == nil || len(ls2) != 2 {
		t.Fatalf("item não marcado atomicamente: item=%d avisada=%v ls=%+v", pv2.Itens[0].AvisadaVersao, pv2.AvisadaEm, ls2)
	}
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-2", []central.ChaveAvisoEntrega{chLote}, central.StatusAvisoEntregue, "recibo:"+recA); err != nil {
		t.Fatalf("replay com mapa: %v", err)
	}
	pv3, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
	ls3, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	stAposReplay := map[string]string{}
	for _, item := range ls3 {
		stAposReplay[item.Chave] = item.Status
	}
	if pv3.Itens[0].AvisadaVersao != 1 || stAposReplay[chA] != central.StatusAvisoEntregue || stAposReplay[chX] != central.StatusAvisoReservada {
		t.Fatalf("replay alterou item ou aviso: item=%d status=%+v", pv3.Itens[0].AvisadaVersao, stAposReplay)
	}
}

// TestR18_ArrayHistoricoDoisItensAposTTLResolucaoExplicitaEParcial cobre a retomada de array
// histórico [](string) com lote de dois itens e mapa novo: sem repetição, sem reenvio, sem
// falsa confirmação, preservando itens elegíveis e aceitando resolução explícita parcial.
func TestR18_ArrayHistoricoDoisItensAposTTLResolucaoExplicitaEParcial(t *testing.T) {
	setupLoteArray := func(t *testing.T, doisItens bool) (context.Context, *central.Store, refs.US, string, *sinkContadorR15, central.Coordenador) {
		ctx := context.Background()
		st, err := central.Open(ctx, pgteste.Novo(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
		if err != nil {
			t.Fatal(err)
		}
		ctx = central.ComVersaoAPI(
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r18-leg", Hostname: "m-r18-leg"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r18-leg", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r18-leg", Titulo: "Onda R18 Leg", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote legado R18", Autor: "coord", Detalhe: "det", Slug: "lote-leg-r18",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 18},
			Itens: []central.NovoItemPendencia{
				{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
				{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		op := 1
		itens := []central.RespostaItem{{Codigo: "a", Opcao: &op}}
		if doisItens {
			itens = append(itens, central.RespostaItem{Codigo: "b", Opcao: &op})
		}
		if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
			Por: "ana", Itens: itens,
		}); err != nil {
			t.Fatal(err)
		}
		pends, err := st.AvisosPendentes(ctx)
		if err != nil || len(pends) != 1 {
			t.Fatalf("esperava lote pendente: len=%d err=%v", len(pends), err)
		}
		sink := &sinkContadorR15{}
		stFalha := &storeFalhaConfirmacaoR15{Central: st}
		stFalha.falharConf.Store(true)
		sv1 := &pendencias.Servico{
			St: stFalha, Av: avisadorLegadoContadorR16{sink: sink},
			DirEstado: dirEstado, Emissor: "daemon-1103343",
		}
		if err := sv1.Avisar(ctx); err == nil {
			t.Fatal("esperava falha simulada na confirmação de daemon-1")
		}
		if sink.total() != 1 {
			t.Fatalf("esperava 1 linha de daemon-1, obtive %d", sink.total())
		}
		chLoc := "pendencia " + pends[0].Tipo + " " + pends[0].Pendencia.Chave + " " + pends[0].Pendencia.AbertaEm + " " + "1"
		b, _ := json.Marshal([]string{chLoc})
		if err := os.WriteFile(filepath.Join(dirEstado, pendencias.ArquivoEntregues), b, 0o600); err != nil {
			t.Fatal(err)
		}
		return ctx, st, usRef, dirEstado, sink, coord
	}
	t.Run("dois_itens_outro_emissor_ttl_e_resolucao_parcial", func(t *testing.T) {
		ctx, st, usRef, dirEstado, sink, coord := setupLoteArray(t, true)
		sv2 := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-2"}

		// Antes do TTL: preserva reservas, não apropria nem reenvia.
		st.Now = func() time.Time { return time.Now() }
		err0 := sv2.Avisar(ctx)
		if err0 == nil || output.AsError(err0).Code != "emissor_divergente" {
			t.Fatalf("antes do TTL esperava emissor_divergente, obtive: %v", err0)
		}
		ls0, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		if len(ls0) != 2 || ls0[0].Status != central.StatusAvisoReservada || ls0[1].Status != central.StatusAvisoReservada || sink.total() != 1 {
			t.Fatalf("antes do TTL estado inesperado: ls=%+v linhas=%d", ls0, sink.total())
		}
		// Após o TTL: os dois itens viram incerta, fila vazia, sem erro nem reenvio.
		st.Now = func() time.Time { return time.Now().Add(250 * time.Second) }
		if err250 := sv2.Avisar(ctx); err250 != nil {
			t.Fatalf("após TTL esperava saída limpa, obtive: %v", err250)
		}
		ls250, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p250, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		fila250, _ := st.AvisosPendentes(ctx)
		if len(ls250) != 2 || ls250[0].Status != central.StatusAvisoIncerta || ls250[1].Status != central.StatusAvisoIncerta ||
			p250.AvisadaEm != nil || len(fila250) != 0 || sink.total() != 1 {
			t.Fatalf("após TTL estado inesperado: ls=%+v avisada=%v fila=%d linhas=%d", ls250, p250.AvisadaEm, len(fila250), sink.total())
		}
		// Ciclo seguinte não repete erro nem reenvia.
		if err300 := sv2.Avisar(ctx); err300 != nil || sink.total() != 1 {
			t.Fatalf("ciclo seguinte repetiu erro ou reenviou: err=%v linhas=%d", err300, sink.total())
		}
		// Resolução explícita parcial: consome só a:v1; b:v1 permanece incerta e não marca avisada_em.
		chBase := central.ChaveAvisoEntrega{
			Chave:  "aviso:" + coord.Nome + ":resposta_item:" + usRef.Chave() + "#P1:a:v1",
			OndaID: 1, Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
			TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: usRef.Chave() + "#P1",
			Versao: 1, TipoAviso: central.AvisoResposta, PendNumero: 1,
			ItensVersao: map[string]int{"a": 1},
		}
		if err := st.ConsumirAviso(ctx, chBase, "coordenador"); err != nil {
			t.Fatalf("consumo explícito parcial a:v1: %v", err)
		}
		lsPart, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		pPart, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		stPor := map[string]string{}
		for _, item := range lsPart {
			stPor[item.Chave] = item.Status
		}
		chA := "aviso:" + coord.Nome + ":resposta_item:" + usRef.Chave() + "#P1:a:v1"
		chB := "aviso:" + coord.Nome + ":resposta_item:" + usRef.Chave() + "#P1:b:v1"
		if stPor[chA] != central.StatusAvisoConsumida || stPor[chB] != central.StatusAvisoIncerta ||
			pPart.Itens[0].AvisadaVersao != 1 || pPart.Itens[1].AvisadaVersao != 0 || pPart.AvisadaEm != nil {
			t.Fatalf("resolução parcial inesperada: status=%+v itens=%+v avisada=%v", stPor, pPart.Itens, pPart.AvisadaEm)
		}
		// Resolve b:v1 explicitamente; agora sim fecha avisada_em sem reenvio.
		chBCompleta := chBase
		chBCompleta.Chave = chB
		chBCompleta.ItensVersao = map[string]int{"b": 1}
		if err := st.ConsumirAviso(ctx, chBCompleta, "coordenador"); err != nil {
			t.Fatalf("consumo explícito b:v1: %v", err)
		}
		pFim, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if pFim.Itens[1].AvisadaVersao != 1 || pFim.AvisadaEm == nil || sink.total() != 1 {
			t.Fatalf("fechamento final inesperado: itens=%+v avisada=%v linhas=%d", pFim.Itens, pFim.AvisadaEm, sink.total())
		}
	})

	t.Run("dois_itens_array_mesmo_emissor_converge_sem_reenvio", func(t *testing.T) {
		ctx, st, usRef, dirEstado, sink, _ := setupLoteArray(t, true)
		sv := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-1103343"}
		if err := sv.Avisar(ctx); err != nil {
			t.Fatalf("mesmo emissor com array histórico de 2 itens falhou: %v", err)
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		pv, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		fila, _ := st.AvisosPendentes(ctx)
		if len(ls) != 2 || ls[0].Status != central.StatusAvisoEntregue || ls[1].Status != central.StatusAvisoEntregue ||
			pv.Itens[0].AvisadaVersao != 1 || pv.Itens[1].AvisadaVersao != 1 ||
			pv.AvisadaEm == nil || len(fila) != 0 || sink.total() != 1 {
			t.Fatalf("array 2 itens mesmo emissor inesperado: ls=%+v itens=%+v avisada=%v fila=%d linhas=%d",
				ls, pv.Itens, pv.AvisadaEm, len(fila), sink.total())
		}
	})

	t.Run("dois_itens_um_incerto_preserva_elegivel_sem_reenvio", func(t *testing.T) {
		ctx, st, usRef, dirEstado, sink, coord := setupLoteArray(t, false) // só a:v1 respondido inicialmente
		sv2 := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-2"}
		st.Now = func() time.Time { return time.Now().Add(250 * time.Second) }
		if err := sv2.Avisar(ctx); err != nil {
			t.Fatalf("TTL a:v1: %v", err)
		}
		// Nova resposta b:v1 na mesma pendência (resposta_versao sobe) não pode ser escondida pelo a:v1 incerto.
		op := 1
		if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
			Por: "ana", Itens: []central.RespostaItem{{Codigo: "b", Opcao: &op}},
		}); err != nil {
			t.Fatal(err)
		}
		fila, err := st.AvisosPendentes(ctx)
		if err != nil || len(fila) != 1 {
			t.Fatalf("esperava lote com b:v1 elegível visível: len=%d err=%v", len(fila), err)
		}
		if len(fila[0].Pendencia.Itens) != 1 || fila[0].Pendencia.Itens[0].Codigo != "b" {
			t.Fatalf("item incerto a:v1 deveria sair da fila preservando só b:v1: %+v", fila[0].Pendencia.Itens)
		}
		// Consumir explicitamente a:v1 (parcial) não apaga b:v1 da fila nem reenvia.
		chA := central.ChaveAvisoEntrega{
			Chave:  "aviso:" + coord.Nome + ":resposta_item:" + usRef.Chave() + "#P1:a:v1",
			OndaID: 1, Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
			TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: usRef.Chave() + "#P1",
			Versao: 1, TipoAviso: central.AvisoResposta, PendNumero: 1, ItensVersao: map[string]int{"a": 1},
		}
		if err := st.ConsumirAviso(ctx, chA, "coordenador"); err != nil {
			t.Fatalf("consumo a:v1: %v", err)
		}
		fila2, _ := st.AvisosPendentes(ctx)
		if len(fila2) != 1 || len(fila2[0].Pendencia.Itens) != 1 || fila2[0].Pendencia.Itens[0].Codigo != "b" {
			t.Fatalf("b:v1 deveria permanecer elegível após resolução parcial de a:v1: %+v", fila2)
		}
		if sink.total() != 1 {
			t.Fatalf("nenhum reenvio podia ocorrer: linhas=%d", sink.total())
		}
	})

	t.Run("legado_opaco_preservado_com_controle", func(t *testing.T) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r18-op", Hostname: "m-r18-op"}),
			central.VersaoAPIDesktop,
		)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r18-op", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "alfa", Ref: 1}
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r18-op", Titulo: "Onda R18 Op", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		chLegado := central.ChaveAvisoEntrega{
			Chave: "aviso:colisao:titular:v1", OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
			Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoPerguntaInicial,
			Referencia: "alfa/1#P1", Versao: 0,
		}
		if res, err := st.ReservarAvisos(ctx, "emissor-legado", []central.ChaveAvisoEntrega{chLegado}); err != nil || len(res) != 1 {
			t.Fatalf("chave legada legítima deveria reservar: res=%+v err=%v", res, err)
		}
		// Controle de coerência: mesma chave legada com destino divergente é recusada sem mutar.
		div := chLegado
		div.PendNumero = 9
		div.Referencia = "alfa/1#P9"
		if _, err := st.ReservarAvisos(ctx, "outro", []central.ChaveAvisoEntrega{div}); err == nil {
			t.Fatal("chave legada com destino divergente do persistido deveria ser recusada")
		}
		if err := st.ConfirmarEntregaAvisos(ctx, "emissor-legado", []central.ChaveAvisoEntrega{chLegado}, central.StatusAvisoEntregue, ""); err != nil {
			t.Fatalf("confirmação de chave legada legítima falhou: %v", err)
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoEntregue {
			t.Fatalf("chave legada não convergiu: %+v", ls)
		}
	})
}
