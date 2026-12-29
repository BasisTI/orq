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

// TestR20_ConsumoVinculoOndaEmTodosOsRamos cobre o achado da R19: o vínculo da onda é
// validado antes de qualquer unidade, inclusive no primeiro consumo sem registro prévio,
// recusando vínculo alheio com/sem pend_numero e lote misto sem mutação; vínculo correto,
// omitido e replay seguem legítimos e a resposta continua sendo entregue após a recusa.
func TestR20_ConsumoVinculoOndaEmTodosOsRamos(t *testing.T) {
	type cenario struct {
		ctx       context.Context
		st        *central.Store
		usRef     refs.US
		onda      central.Onda
		coord     central.Coordenador
		outro     central.Coordenador
		dirEstado string
		instID    string
		cli       *api.Cliente
		sink      *sinkContadorR15
		av        central.Aviso
	}
	preparar := func(t *testing.T, doisItens bool) *cenario {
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
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r20-v", Hostname: "m-r20-v"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-r20", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r20", CoreID: "core-r20",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":20}`,
		})
		if err != nil || coord.VinculoInstanciaID == nil {
			t.Fatalf("RegistrarCoord: %v", err)
		}
		outro, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "outro-r20", Modelo: "claude-opus-4-6", Pane: "t2",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-outro-r20", CoreID: "core-outro-r20",
			InstanciaReceptorID: "rcp-outro-r20", InstanciaFingerprint: `{"pid":21}`,
		})
		if err != nil || outro.VinculoInstanciaID == nil || *outro.VinculoInstanciaID == *coord.VinculoInstanciaID {
			t.Fatalf("segundo vínculo: %+v err=%v", outro, err)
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
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r20", Titulo: "Onda R20", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: usRef, Tipo: "decisao", Titulo: "Lote R20", Autor: "coord", Detalhe: "det", Slug: "lote-r20",
			Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/94", Ciclo: 1, Rodada: 20},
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
			t.Fatalf("esperava 1 aviso pendente: len=%d err=%v", len(pends), err)
		}
		cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
			Maquina: central.MaquinaLocal{Chave: "m-r20-v", Hostname: "m-r20-v"},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cli.Close() })
		return &cenario{ctx: ctx, st: st, usRef: usRef, onda: onda, coord: coord, outro: outro, dirEstado: dirEstado, instID: instID, cli: cli, sink: sink, av: pends[0]}
	}
	chaveItem := func(c *cenario, itens map[string]int, pendNumero int, vinculo *int64) central.ChaveAvisoEntrega {
		cods := make([]string, 0, len(itens))
		for cod := range itens {
			cods = append(cods, cod)
		}
		// Ordem determinística para os casos de um ou dois itens fixos "a" e "b".
		if len(itens) == 2 {
			cods = []string{"a", "b"}
		}
		partes := ""
		for i, cod := range cods {
			if i > 0 {
				partes += ","
			}
			partes += cod + ":v1"
		}
		return central.ChaveAvisoEntrega{
			Chave:  "aviso:" + c.coord.Nome + ":resposta_item:" + c.av.Pendencia.Chave + ":" + partes,
			OndaID: c.onda.ID, Projeto: c.usRef.Projeto, Ref: c.usRef.Ref, Coordenador: c.coord.Nome,
			VinculoInstanciaID: vinculo,
			TipoEfeito:         central.TipoEfeitoRespostaItem, Referencia: c.av.Pendencia.Chave,
			Versao: 1, TipoAviso: c.av.Tipo, PendNumero: pendNumero,
			ItensVersao: itens,
		}
	}
	conferirRecusaSemRegistro := func(c *cenario, ch central.ChaveAvisoEntrega, itens int) {
		t.Helper()
		for i := 0; i < 2; i++ {
			if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err == nil || output.AsError(err).Code != "vinculo_instancia_divergente" {
				t.Fatalf("tentativa %d: esperava vinculo_instancia_divergente, obtive: %v", i+1, err)
			}
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 0 || pv.AvisadaEm != nil || c.sink.total() != 0 {
			t.Fatalf("recusa mutou estado: ls=%+v avisada=%v linhas=%d", ls, pv.AvisadaEm, c.sink.total())
		}
		for i := 0; i < itens; i++ {
			if pv.Itens[i].AvisadaVersao != 0 {
				t.Fatalf("item %d marcado após recusa: %+v", i, pv.Itens[i])
			}
		}
		if fila, _ := c.st.AvisosPendentes(c.ctx); len(fila) != 1 {
			t.Fatalf("fila deveria preservar o aviso pendente, obtive %d", len(fila))
		}
	}

	for _, pendNumero := range []int{1, 0} {
		nome := "alheio_com_numero"
		if pendNumero == 0 {
			nome = "alheio_sem_numero"
		}
		t.Run("primeiro_consumo_"+nome, func(t *testing.T) {
			c := preparar(t, false)
			ch := chaveItem(c, map[string]int{"a": 1}, pendNumero, c.outro.VinculoInstanciaID)
			conferirRecusaSemRegistro(c, ch, 1)
			// A recusa não pode consumir a resposta: o ciclo normal entrega a:v1 com recibo e marca.
			sv := &pendencias.Servico{St: c.st, Av: avisadorReceptorR15{dirEstado: c.dirEstado}, DirEstado: c.dirEstado, Emissor: "daemon-2"}
			if err := sv.Avisar(c.ctx); err != nil {
				t.Fatalf("ciclo após recusa: %v", err)
			}
			k := chaveItem(c, map[string]int{"a": 1}, 1, c.coord.VinculoInstanciaID).Chave
			ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
			pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
			rs, err := runtime.ConsultarRecibosReceptor(c.ctx, runtime.CaminhoSocketReceptor(c.dirEstado, c.instID), c.instID, *c.coord.VinculoInstanciaID, []string{k})
			if err != nil || len(rs) != 1 || rs[k].Estado != runtime.EntregaEntregue || c.sink.total() != 1 {
				t.Fatalf("resposta não foi entregue após recusa: recibos=%+v linhas=%d err=%v", rs, c.sink.total(), err)
			}
			if len(ls) != 1 || ls[0].Status != central.StatusAvisoEntregue || pv.Itens[0].AvisadaVersao != 1 || pv.AvisadaEm == nil {
				t.Fatalf("estado após entrega inesperado: ls=%+v itens=%+v avisada=%v", ls, pv.Itens, pv.AvisadaEm)
			}
		})
	}

	t.Run("lote_misto_alheio_recusa_atomico_e_valido_replay", func(t *testing.T) {
		c := preparar(t, true)
		chAlheio := chaveItem(c, map[string]int{"a": 1, "b": 1}, 0, c.outro.VinculoInstanciaID)
		conferirRecusaSemRegistro(c, chAlheio, 2)
		// Controle válido no lote: primeiro consumo com vínculo correto, número omitido, e replay.
		chOk := chaveItem(c, map[string]int{"a": 1, "b": 1}, 0, c.coord.VinculoInstanciaID)
		for i := 0; i < 2; i++ {
			if err := c.cli.ConsumirAviso(c.ctx, chOk, "coordenador"); err != nil {
				t.Fatalf("consumo válido/replay do lote %d: %v", i+1, err)
			}
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 2 || ls[0].Status != central.StatusAvisoConsumida || ls[1].Status != central.StatusAvisoConsumida ||
			pv.Itens[0].AvisadaVersao != 1 || pv.Itens[1].AvisadaVersao != 1 || pv.AvisadaEm == nil || c.sink.total() != 0 {
			t.Fatalf("lote válido inesperado: ls=%+v itens=%+v avisada=%v linhas=%d", ls, pv.Itens, pv.AvisadaEm, c.sink.total())
		}
	})

	t.Run("primeiro_consumo_valido_com_numero_e_replay", func(t *testing.T) {
		c := preparar(t, false)
		ch := chaveItem(c, map[string]int{"a": 1}, 1, c.coord.VinculoInstanciaID)
		for i := 0; i < 2; i++ {
			if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err != nil {
				t.Fatalf("consumo válido/replay %d: %v", i+1, err)
			}
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoConsumida || pv.Itens[0].AvisadaVersao != 1 || pv.AvisadaEm == nil {
			t.Fatalf("primeiro consumo válido inesperado: ls=%+v itens=%+v avisada=%v", ls, pv.Itens, pv.AvisadaEm)
		}
	})

	t.Run("primeiro_consumo_vinculo_omitido_legitimo", func(t *testing.T) {
		c := preparar(t, false)
		ch := chaveItem(c, map[string]int{"a": 1}, 0, nil)
		for i := 0; i < 2; i++ {
			if err := c.cli.ConsumirAviso(c.ctx, ch, "coordenador"); err != nil {
				t.Fatalf("consumo sem vínculo/replay %d: %v", i+1, err)
			}
		}
		ls, _ := c.st.ListarAvisosEntrega(c.ctx, &c.usRef, "")
		pv, _ := c.st.VerPendencia(c.ctx, nil, refs.Pend{US: c.usRef, Numero: 1})
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoConsumida || pv.Itens[0].AvisadaVersao != 1 || pv.AvisadaEm == nil {
			t.Fatalf("consumo sem vínculo inesperado: ls=%+v itens=%+v avisada=%v", ls, pv.Itens, pv.AvisadaEm)
		}
	})
}
