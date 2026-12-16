package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRPCRetomadaERecorrencia145(t *testing.T) {
	ctx := context.Background()
	_, cli, _ := novo(t)

	c, err := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-rpc", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := cli.CriarOnda(ctx, c, central.NovaOnda{
		Nome:   "rpc-145",
		Titulo: "Teste RPC 145",
		US:     []refs.US{{Projeto: "orq", Ref: 145}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv, err := cli.ReservarCapacidade(ctx, &c, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseExecutor,
		Papel:            "implementacao",
		Dono:             c.Nome,
		ChaveIdempotente: "rpc-resv-145",
		Worktree:         "/tmp/wt-rpc",
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	pane := "w1:p31"
	stExec := "exec"
	papel := "implementacao"
	rod1 := 1
	resv, err = cli.RenovarReserva(ctx, &c, central.PedidoRenovacao{
		ID:       resv.ID,
		Dono:     c.Nome,
		Geracao:  resv.Geracao,
		PaneID:   &pane,
		StatusUS: &stExec,
		Papel:    &papel,
		Rodada:   &rod1,
	})
	if err != nil {
		t.Fatal(err)
	}

	resRet, err := cli.SolicitarRetomada(ctx, &c, u, central.PedidoRetomada{
		Chave:      "rpc-ret-1",
		Rodada:     1,
		ReservaID:  &resv.ID,
		Geracao:    &resv.Geracao,
		PaneID:     &pane,
		StatusPane: "done",
	})
	if err != nil || !resRet.Autorizada {
		t.Fatalf("SolicitarRetomada via RPC falhou: err=%v res=%+v", err, resRet)
	}
	preRet, err := cli.SolicitarRetomada(ctx, &c, u, central.PedidoRetomada{
		Chave:             "rpc-ret-1",
		Rodada:            1,
		ReservaID:         &resv.ID,
		Geracao:           &resv.Geracao,
		PaneID:            &pane,
		ConfirmarPreEnvio: true,
	})
	if err != nil || !preRet.Autorizada || preRet.Retomada == nil || preRet.Retomada.TokenEnvio == nil {
		t.Fatalf("ConfirmarPreEnvio via RPC falhou: err=%v res=%+v", err, preRet)
	}
	if _, err := cli.AtualizarRetomada(ctx, &c, u, central.AtualizacaoRetomada{
		Chave:      "rpc-ret-1",
		Status:     central.StatusRetomadaEnviada,
		TokenEnvio: preRet.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatalf("AtualizarRetomada (enviada) via RPC falhou: %v", err)
	}
	if _, err := cli.AtualizarRetomada(ctx, &c, u, central.AtualizacaoRetomada{
		Chave:  "rpc-ret-1",
		Status: central.StatusRetomadaConcluida,
	}); err != nil {
		t.Fatalf("AtualizarRetomada via RPC falhou: %v", err)
	}
	lista, err := cli.ListarRetomadas(ctx, &c, central.FiltroRetomadas{OndaID: o.ID})
	if err != nil || len(lista) != 1 {
		t.Fatalf("ListarRetomadas via RPC: err=%v len=%d", err, len(lista))
	}

	pr := "https://github.com/BasisTI/orq/pull/99"
	var escCod string
	for r := 1; r <= 3; r++ {
		resAch, err := cli.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{
			Rodada:      r,
			PRURL:       pr,
			ClasseCausa: "classe_rpc",
			Severidade:  "bloqueante",
			Variante:    "v" + string(rune('0'+r)),
		})
		if err != nil {
			t.Fatalf("RegistrarAchadoRevisao r%d via RPC falhou: %v", r, err)
		}
		if resAch.Avaliacao.DecisaoUnica != nil {
			escCod = resAch.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	// R12 (O2): a decisão vem de uma opção tipada do catálogo controlado, nunca de texto livre.
	reg, err := cli.RegistrarPendencia(ctx, central.NovaPendencia{
		US: u, Tipo: "decisao", Titulo: "Decidir classe_rpc (" + escCod + ")", Detalhe: "Código: " + escCod,
		Opcoes: []central.Opcao{
			{ID: 1, Titulo: "Redesenhar a invariante da classe classe_rpc antes de nova rodada", Descricao: "Unifica a fonte de verdade da classe.", Recomendada: true, Acao: central.AcaoResolverEpisodio},
			{ID: 2, Titulo: "Recusar", Descricao: "Recusar a proposta.", Acao: central.AcaoRecusar},
		},
		Slug: "rpc-classe", Arquivo: "orq/TG-145/pendencias/rpc-classe.md", Autor: "coord", Hash: "h-rpc",
	})
	if err != nil {
		t.Fatal(err)
	}
	pend := reg.Pendencia
	pRef, err := refs.ParsePend(pend.Chave)
	if err != nil {
		t.Fatal(err)
	}
	op1 := 1
	if _, err := cli.ResponderPendencia(ctx, &c, pRef, central.Resposta{Opcao: &op1, Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.RegistrarDecisaoClasse(ctx, &c, u, central.DecisaoClasse{
		PRURL:          pr,
		ClasseCausa:    "classe_rpc",
		PendenciaChave: &pend.Chave,
		Resolver:       true,
	}); err != nil {
		t.Fatalf("RegistrarDecisaoClasse via RPC falhou: %v", err)
	}
	if _, err := cli.AprovarPR(ctx, &c, u, central.AprovacaoPR{
		Rodada: 4,
		PRURL:  pr,
		SHA:    "1234567abcdef",
	}); err != nil {
		t.Fatalf("AprovarPR via RPC falhou: %v", err)
	}
	rec, err := cli.ConsultarRecorrencia(ctx, &c, central.FiltroRecorrencia{OndaID: o.ID})
	if err != nil || len(rec.Achados) != 3 || len(rec.PRsAprovadas) != 1 || len(rec.Decisoes) != 1 {
		t.Fatalf("ConsultarRecorrencia via RPC inesperado: err=%v rec=%+v", err, rec)
	}
}
