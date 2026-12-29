package pendencias_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

// TestR19_ConsumoDerivaNumeroDaReferenciaEProtegeRespostaFutura cobre o achado 1 da R18:
// consumo de resposta_item usa o número derivado da referência mesmo sem pend_numero,
// recusa versão futura sem qualquer mutação e não perde a resposta futura; o consumo
// legítimo e o replay seguem funcionando, inclusive sem receptor.
func TestR19_ConsumoDerivaNumeroDaReferenciaEProtegeRespostaFutura(t *testing.T) {
	rodarFuturo := func(t *testing.T, pendNumero int) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-r19", Hostname: "m-pend-r19"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-r19", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r19", CoreID: "core-r19",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":19}`,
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
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r19", Titulo: "Onda R19", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote R19", Autor: "coord", Detalhe: "det", Slug: "lote-r19",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 19},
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
		cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
			Maquina: central.MaquinaLocal{Chave: "m-pend-r19", Hostname: "m-pend-r19"},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()

		chaveB := "aviso:" + coord.Nome + ":resposta_item:" + pends[0].Pendencia.Chave + ":b:v1"
		ch := central.ChaveAvisoEntrega{
			Chave: chaveB, OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
			Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
			TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
			Versao: 1, TipoAviso: pends[0].Tipo, PendNumero: pendNumero,
			ItensVersao: map[string]int{"b": 1},
		}
		err = cli.ConsumirAviso(ctx, ch, "coordenador")
		if err == nil || output.AsError(err).Code != "versao_inexistente" {
			t.Fatalf("consumo futuro b:v1 (pend_numero=%d) deveria falhar com versao_inexistente, obtive: %v", pendNumero, err)
		}
		if ls, _ := st.ListarAvisosEntrega(ctx, &usRef, ""); len(ls) != 0 {
			t.Fatalf("consumo futuro (pend_numero=%d) não podia gravar aviso: %+v", pendNumero, ls)
		}
		pAntes, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if pAntes.Itens[1].AvisadaVersao != 0 || pAntes.AvisadaEm != nil {
			t.Fatalf("consumo futuro (pend_numero=%d) mutou item/pendência: %+v", pendNumero, pAntes)
		}

		// A resposta futura de b chega e precisa ser avisada/entregue normalmente (uma linha consolidada).
		if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: 1}, central.PedidoRespostaItens{
			Por: "ana", Itens: []central.RespostaItem{{Codigo: "b", Opcao: &op}},
		}); err != nil {
			t.Fatal(err)
		}
		sv := &pendencias.Servico{St: st, Av: avisadorReceptorR15{dirEstado: dirEstado}, DirEstado: dirEstado, Emissor: "daemon-2"}
		for i := 0; i < 2; i++ {
			if err := sv.Avisar(ctx); err != nil {
				t.Fatalf("ciclo %d após resposta futura (pend_numero=%d): %v", i+1, pendNumero, err)
			}
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		if len(ls) != 2 {
			t.Fatalf("esperava avisos de a:v1 e b:v1, obtive %+v", ls)
		}
		for _, x := range ls {
			if x.Status != central.StatusAvisoEntregue {
				t.Fatalf("item %s não foi entregue: %+v", x.Chave, x)
			}
		}
		pDep, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if pDep.Itens[0].AvisadaVersao != 1 || pDep.Itens[1].AvisadaVersao != 1 || pDep.AvisadaEm == nil {
			t.Fatalf("itens não marcados após resposta futura: %+v", pDep)
		}
		if fila, _ := st.AvisosPendentes(ctx); len(fila) != 0 {
			t.Fatalf("fila deveria esvaziar após resposta futura, obtive %d", len(fila))
		}
		rs, err := runtime.ConsultarRecibosReceptor(ctx, runtime.CaminhoSocketReceptor(dirEstado, instID), instID, *coord.VinculoInstanciaID, []string{chaveB})
		if err != nil || rs[chaveB].Estado != runtime.EntregaEntregue {
			t.Fatalf("recibo de b:v1 ausente: %+v err=%v", rs, err)
		}
		if sink.total() != 1 {
			t.Fatalf("esperava uma linha consolidada, obtive %d", sink.total())
		}

		// Versão ainda mais futura b:v2 também é recusada sem mutar o estado já entregue.
		chV2 := ch
		chV2.Chave = "aviso:" + coord.Nome + ":resposta_item:" + pends[0].Pendencia.Chave + ":b:v2"
		chV2.Versao = 2
		chV2.ItensVersao = map[string]int{"b": 2}
		if err := cli.ConsumirAviso(ctx, chV2, "coordenador"); err == nil || output.AsError(err).Code != "versao_inexistente" {
			t.Fatalf("consumo b:v2 deveria falhar com versao_inexistente, obtive: %v", err)
		}
		pDep2, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if pDep2.Itens[1].AvisadaVersao != 1 || pDep2.AvisadaEm == nil || sink.total() != 1 {
			t.Fatalf("consumo b:v2 mutou estado: %+v linhas=%d", pDep2, sink.total())
		}

		// Replay do consumo legítimo de b:v1: idempotente, com o número derivado ou explícito.
		chOk := ch
		chOk.ItensVersao = map[string]int{"b": 1}
		for i := 0; i < 2; i++ {
			if err := cli.ConsumirAviso(ctx, chOk, "coordenador"); err != nil {
				t.Fatalf("consumo legítimo/replay b:v1 (pend_numero=%d, rodada %d): %v", pendNumero, i+1, err)
			}
		}
		lsFim, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		for _, x := range lsFim {
			if x.Chave == chaveB && x.Status != central.StatusAvisoConsumida {
				t.Fatalf("b:v1 deveria estar consumida após replay: %+v", x)
			}
			if x.Chave != chaveB && x.Status != central.StatusAvisoEntregue {
				t.Fatalf("consume de b:v1 não podia alterar a:v1: %+v", x)
			}
		}
		pFim, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if pFim.Itens[0].AvisadaVersao != 1 || pFim.Itens[1].AvisadaVersao != 1 || pFim.AvisadaEm == nil || sink.total() != 1 {
			t.Fatalf("estado final inesperado: %+v linhas=%d", pFim, sink.total())
		}
	}
	t.Run("futuro_com_pend_numero", func(t *testing.T) { rodarFuturo(t, 1) })
	t.Run("futuro_sem_pend_numero", func(t *testing.T) { rodarFuturo(t, 0) })

	// Uso legítimo sem receptor: resposta simples consome com número derivado da referência e replay.
	t.Run("simples_sem_numero_e_sem_receptor", func(t *testing.T) {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-r19-s", Hostname: "m-pend-r19-s"}),
			central.VersaoAPIDesktop,
		)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r19-s", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r19-s", Titulo: "Onda R19 S", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 sem receptor", "P1 sem receptor")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
			t.Fatal(err)
		}
		ch := central.ChaveAvisoEntrega{
			Chave:  "aviso:" + coord.Nome + ":resposta_pendencia:" + p1.Chave + ":v1",
			OndaID: p1.OndaID, Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
			TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: p1.Chave,
			Versao: 1, TipoAviso: central.AvisoResposta,
		}
		// Número omitido é derivado de orq/159#P1; versão futura 2 é recusada sem mutação.
		chFutura := ch
		chFutura.Chave = "aviso:" + coord.Nome + ":resposta_pendencia:" + p1.Chave + ":v2"
		chFutura.Versao = 2
		if err := st.ConsumirAviso(ctx, chFutura, "coordenador"); err == nil || output.AsError(err).Code != "versao_inexistente" {
			t.Fatalf("resposta simples futura sem número deveria falhar com versao_inexistente, obtive: %v", err)
		}
		if ls, _ := st.ListarAvisosEntrega(ctx, &usRef, ""); len(ls) != 0 {
			t.Fatalf("recusa futura não podia gravar aviso: %+v", ls)
		}
		if err := st.ConsumirAviso(ctx, ch, "coordenador"); err != nil {
			t.Fatalf("consumo legítimo sem pend_numero: %v", err)
		}
		for i := 0; i < 2; i++ {
			if err := st.ConsumirAviso(ctx, ch, "coordenador"); err != nil {
				t.Fatalf("replay do consumo legítimo %d: %v", i+1, err)
			}
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		pv, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoConsumida || pv.AvisadaEm == nil {
			t.Fatalf("estado após consumo simples inesperado: ls=%+v avisada=%v", ls, pv.AvisadaEm)
		}
		// Resposta de pendência sem referência derivável e sem número é recusada sem mutação.
		chSemRef := ch
		chSemRef.Chave = "aviso:" + coord.Nome + ":resposta_pendencia:sem-referencia:v1"
		chSemRef.Referencia = "sem-referencia"
		if err := st.ConsumirAviso(ctx, chSemRef, "coordenador"); err == nil || output.AsError(err).Code != "uso" {
			t.Fatalf("consumo sem referência derivável e sem número deveria falhar com uso, obtive: %v", err)
		}
	})
}

// TestR19_ConsumoVinculoDivergenteEPersistido cobre o achado 2 da R18 e os controles de vínculo:
// vínculo divergente (com e sem pend_numero) é recusado sem mutação; vínculo correto ou omitido
// em uso legítimo é aceito e o replay é idempotente.
func TestR19_ConsumoVinculoDivergenteEPersistido(t *testing.T) {
	type cenario struct {
		ctx       context.Context
		st        *central.Store
		db        string
		usRef     refs.US
		onda      central.Onda
		coord     central.Coordenador
		dirEstado string
		instID    string
		cli       *api.Cliente
		sink      *sinkContadorR15
		avP1      central.Aviso
	}
	preparar := func(t *testing.T) *cenario {
		ctx := context.Background()
		db := pgteste.Novo(t)
		st, err := central.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
		if err != nil {
			t.Fatal(err)
		}
		ctx = central.ComVersaoAPI(
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-pend-r19-v", Hostname: "m-pend-r19-v"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-r19-v", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r19-v", CoreID: "core-r19-v",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":19}`,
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
		t.Cleanup(func() { _ = rcp.Fechar() })
		usRef := refs.US{Projeto: "orq", Ref: 159}
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r19-v", Titulo: "Onda R19 V", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote R19 V", Autor: "coord", Detalhe: "det", Slug: "lote-r19-v",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 19},
			Itens: []central.NovoItemPendencia{
				{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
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
			t.Fatalf("esperava 1 aviso: %d err=%v", len(pends), err)
		}
		// daemon-1 entrega a:v1 no receptor e falha a confirmação; em seguida titula incerta.
		stFalha := &storeFalhaConfirmacaoR15{Central: st}
		stFalha.falharConf.Store(true)
		sv1 := &pendencias.Servico{St: stFalha, Av: avisadorReceptorR15{dirEstado: dirEstado}, DirEstado: dirEstado, Emissor: "daemon-1103343"}
		if err := sv1.Avisar(ctx); err == nil {
			t.Fatal("esperava falha simulada de confirmação")
		}
		if sink.total() != 1 {
			t.Fatalf("esperava 1 entrega, obtive %d", sink.total())
		}
		k := central.ChaveDuravelAviso(pends[0])
		if err := st.ConfirmarEntregaAvisos(ctx, "daemon-1103343", []central.ChaveAvisoEntrega{{
			Chave: k, OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
			TipoEfeito: central.TipoEfeitoRespostaItem, Referencia: pends[0].Pendencia.Chave,
			Versao: 1, TipoAviso: pends[0].Tipo, PendNumero: 1,
			VinculoInstanciaID: coord.VinculoInstanciaID, ItensVersao: map[string]int{"a": 1},
		}}, central.StatusAvisoIncerta, "falha"); err != nil {
			t.Fatalf("transição para incerta: %v", err)
		}
		cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
			Maquina: central.MaquinaLocal{Chave: "m-pend-r19-v", Hostname: "m-pend-r19-v"},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cli.Close() })
		return &cenario{ctx: ctx, st: st, db: db, usRef: usRef, onda: onda, coord: coord, dirEstado: dirEstado, instID: instID, cli: cli, sink: sink, avP1: pends[0]}
	}
	chPara := func(c *cenario, pendNumero int, vinculo *int64) central.ChaveAvisoEntrega {
		return central.ChaveAvisoEntrega{
			Chave:  "aviso:" + c.coord.Nome + ":resposta_item:" + c.avP1.Pendencia.Chave + ":a:v1",
			OndaID: c.onda.ID, Projeto: c.usRef.Projeto, Ref: c.usRef.Ref, Coordenador: c.coord.Nome,
			VinculoInstanciaID: vinculo,
			TipoEfeito:         central.TipoEfeitoRespostaItem, Referencia: c.avP1.Pendencia.Chave,
			Versao: 1, TipoAviso: c.avP1.Tipo, PendNumero: pendNumero,
			ItensVersao: map[string]int{"a": 1},
		}
	}

	t.Run("vinculo_divergente_com_numero", func(t *testing.T) {
		c := preparar(t)
		v := *c.coord.VinculoInstanciaID + 100
		ch := chPara(c, 1, &v)
		if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err == nil || output.AsError(err).Code != "vinculo_instancia_divergente" {
			t.Fatalf("esperava vinculo_instancia_divergente, obtive: %v", err)
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoIncerta || pv.Itens[0].AvisadaVersao != 0 || pv.AvisadaEm != nil || c.sink.total() != 1 {
			t.Fatalf("recusa de vínculo mutou estado: ls=%+v item=%d avisada=%v linhas=%d", ls, pv.Itens[0].AvisadaVersao, pv.AvisadaEm, c.sink.total())
		}
	})
	t.Run("vinculo_divergente_sem_numero", func(t *testing.T) {
		c := preparar(t)
		v := *c.coord.VinculoInstanciaID + 100
		ch := chPara(c, 0, &v)
		if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err == nil || output.AsError(err).Code != "vinculo_instancia_divergente" {
			t.Fatalf("esperava vinculo_instancia_divergente, obtive: %v", err)
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoIncerta || pv.Itens[0].AvisadaVersao != 0 || pv.AvisadaEm != nil || c.sink.total() != 1 {
			t.Fatalf("recusa de vínculo mutou estado: ls=%+v item=%d avisada=%v linhas=%d", ls, pv.Itens[0].AvisadaVersao, pv.AvisadaEm, c.sink.total())
		}
	})
	t.Run("vinculo_correto_replay_idempotente", func(t *testing.T) {
		c := preparar(t)
		ch := chPara(c, 0, c.coord.VinculoInstanciaID)
		for i := 0; i < 2; i++ {
			if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err != nil {
				t.Fatalf("consumo legítimo/replay %d: %v", i+1, err)
			}
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoConsumida || pv.Itens[0].AvisadaVersao != 1 || pv.AvisadaEm == nil || c.sink.total() != 1 {
			t.Fatalf("consumo legítimo inesperado: ls=%+v item=%d avisada=%v linhas=%d", ls, pv.Itens[0].AvisadaVersao, pv.AvisadaEm, c.sink.total())
		}
	})
	t.Run("vinculo_omitido_legitimo", func(t *testing.T) {
		c := preparar(t)
		ch := chPara(c, 0, nil)
		if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err != nil {
			t.Fatalf("consumo legítimo sem vínculo explícito falhou: %v", err)
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoConsumida || pv.Itens[0].AvisadaVersao != 1 || pv.AvisadaEm == nil {
			t.Fatalf("consumo sem vínculo explícito inesperado: ls=%+v item=%d avisada=%v", ls, pv.Itens[0].AvisadaVersao, pv.AvisadaEm)
		}
	})
}
