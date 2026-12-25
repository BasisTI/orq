package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func TestCLIPendResolverLoteHistoricoEOndaProxima(t *testing.T) {
	env := ambiente(t)
	ctx := context.Background()

	// Usa a CLI para criar coordenador e onda como o usuário autenticado do servidor de teste (ana).
	ok(t, env, "coord", "registrar", "roadmap-orq", "--projeto", "orq")
	var onda central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "criar", "Onda 457", "--nome", "onda-457", "--ate", "merge", "--ordem", "livre", "--us", "147,148")), &onda); err != nil {
		t.Fatal(err)
	}

	st, err := central.Open(ctx, env["ORQ_DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	agora := base
	st.Now = func() time.Time { return agora }

	proj := "orq"
	coord := central.Coordenador{Nome: "roadmap-orq", ProjetoPadrao: &proj}
	u147 := refs.US{Projeto: "orq", Ref: 147}
	u148 := refs.US{Projeto: "orq", Ref: 148}

	montar := func(u refs.US, prURL string, loteRod, rodAlvo int, resRev string, rodAprov int) int {
		if _, _, err := st.AdicionarMR(ctx, &coord, u, prURL); err != nil {
			t.Fatal(err)
		}
		if err := st.GravarMR(ctx, prURL, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
			t.Fatal(err)
		}
		itemCod := fmt.Sprintf("r%d", rodAlvo)
		reg, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
			US: u, Tipo: "decisao", Titulo: fmt.Sprintf("Autorizar R%d", rodAlvo), Autor: "coord",
			Detalhe: "lote", Slug: fmt.Sprintf("cli-%d", u.Ref), Arquivo: fmt.Sprintf("cli-%d.md", u.Ref), Hash: fmt.Sprintf("h-%d", u.Ref),
			Lote: &central.LotePendencia{PRURL: prURL, Ciclo: 1, Rodada: loteRod},
			Itens: []central.NovoItemPendencia{{
				Codigo: itemCod, Titulo: fmt.Sprintf("R%d", rodAlvo), Efeito: "ef", Recomendacao: "rec",
				Opcoes: []central.Opcao{{ID: 1, Titulo: fmt.Sprintf("Autorizar somente a R%d", rodAlvo)}, {ID: 2, Titulo: "Não autorizar"}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef := refs.Pend{US: u, Numero: reg.Pendencia.Numero}
		agora = base.Add(10 * time.Minute)
		op1, ver0 := 1, 0
		if _, err := st.ResponderItensPendencia(ctx, &coord, pRef, central.PedidoRespostaItens{
			Por: "cedric", Itens: []central.RespostaItem{{Codigo: itemCod, Opcao: &op1, VersaoEsperada: &ver0}},
		}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(15 * time.Minute)
		papelImpl := "implementacao"
		rN := rodAlvo
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Rodada: &rN, Tipo: "despacho", Chave: fmt.Sprintf("cli-d-%d-r%d", u.Ref, rodAlvo), Papel: &papelImpl,
		}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(20 * time.Minute)
		if _, err := st.RegistrarRevisao(ctx, &coord, u, central.NovaRevisao{Rodada: rodAlvo, Resultado: resRev}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(30 * time.Minute)
		if _, err := st.AprovarPR(ctx, &coord, u, central.AprovacaoPR{Rodada: rodAprov, PRURL: prURL, SHA: "1234567890abcdef1234567890abcdef12345678"}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(40 * time.Minute)
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "done"}); err != nil {
			t.Fatal(err)
		}
		return reg.Pendencia.Numero
	}

	n147 := montar(u147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
	n148 := montar(u148, "https://github.com/BasisTI/orq/pull/88", 5, 6, "devolvida", 9)

	// Antes de resolver: onda proxima lista ambos os lotes como impedimentos.
	var prox central.Proxima
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "proxima", fmt.Sprint(onda.ID))), &prox); err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || prox.Encerramento.Pronta || len(prox.Encerramento.Faltam) != 2 {
		t.Fatalf("esperava 2 impedimentos na onda proxima, veio %+v", prox.Encerramento)
	}

	// Resolve ambos via CLI (comandos da reprodução).
	var p1, p2 central.Pendencia
	if err := json.Unmarshal([]byte(ok(t, env, "pend", "resolver", fmt.Sprintf("orq/147#P%d", n147), "--coord", "roadmap-orq")), &p1); err != nil {
		t.Fatal(err)
	}
	if p1.Aberta || p1.EncerramentoAdminMotivo == nil {
		t.Fatalf("orq/147#P%d deveria encerrar administrativamente: %+v", n147, p1)
	}
	if err := json.Unmarshal([]byte(ok(t, env, "pend", "resolver", fmt.Sprintf("orq/148#P%d", n148), "--coord", "roadmap-orq")), &p2); err != nil {
		t.Fatal(err)
	}
	if p2.Aberta || p2.EncerramentoAdminMotivo == nil {
		t.Fatalf("orq/148#P%d deveria encerrar administrativamente: %+v", n148, p2)
	}

	// pend ver em texto exibe o motivo do encerramento administrativo.
	txtVer := ok(t, env, "--output", "text", "pend", "ver", fmt.Sprintf("orq/147#P%d", n147), "--coord", "roadmap-orq")
	if !strings.Contains(txtVer, "encerramento administrativo") || !strings.Contains(txtVer, "r8: R8 aprovada") {
		t.Fatalf("pend ver sem encerramento administrativo:\n%s", txtVer)
	}

	// Agora onda proxima está pronta para encerrar!
	prox = central.Proxima{}
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "proxima", fmt.Sprint(onda.ID))), &prox); err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || !prox.Encerramento.Pronta || prox.Encerramento.Comando == nil {
		t.Fatalf("onda proxima deveria estar pronta após resolver os dois lotes, veio %+v", prox.Encerramento)
	}

	// Lote com escolha inconclusiva retorna lote_escolha_inconclusiva (distinto de veto).
	ok(t, env, "onda", "adicionar", fmt.Sprint(onda.ID), "149")
	u149 := refs.US{Projeto: "orq", Ref: 149}
	regInc, err := st.RegistrarPendencia(ctx, central.NovaPendencia{
		US: u149, Tipo: "decisao", Titulo: "Ambigua", Autor: "coord", Detalhe: "d",
		Slug: "cli-inc", Arquivo: "cli-inc.md", Hash: "h-inc",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/89", Ciclo: 1, Rodada: 2},
		Itens: []central.NovoItemPendencia{{
			Codigo: "r3", Titulo: "R3", Efeito: "ef", Recomendacao: "rec",
			Opcoes: []central.Opcao{{ID: 1, Titulo: "Talvez rodar R3"}, {ID: 2, Titulo: "Parar"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	op1, ver0 := 1, 0
	if _, err := st.ResponderItensPendencia(ctx, &coord, refs.Pend{US: u149, Numero: regInc.Pendencia.Numero}, central.PedidoRespostaItens{
		Por: "cedric", Itens: []central.RespostaItem{{Codigo: "r3", Opcao: &op1, VersaoEsperada: &ver0}},
	}); err != nil {
		t.Fatal(err)
	}
	rErr := rodar(t, env, "pend", "resolver", fmt.Sprintf("orq/149#P%d", regInc.Pendencia.Numero), "--coord", "roadmap-orq")
	if rErr.code == 0 || !strings.Contains(rErr.err, "lote_escolha_inconclusiva") {
		t.Fatalf("esperava lote_escolha_inconclusiva na CLI, veio code=%d err=%s", rErr.code, rErr.err)
	}
}
