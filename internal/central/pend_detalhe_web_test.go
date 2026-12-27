package central

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestDetalhePendenciaWebEquivalenteAosMetodosLegados(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }

	ana := pessoa(t, s, "sub-ana", "Ana Silva", false)
	bia := pessoa(t, s, "sub-bia", "Bia Lima", false)
	gil := pessoa(t, s, "sub-gil", "Gil Souza", true)

	anaM := ComMaquina(ana, MaquinaLocal{Chave: "k-ana-det", Hostname: "desk-ana"})
	biaM := ComMaquina(bia, MaquinaLocal{Chave: "k-bia-det", Hostname: "desk-bia"})
	if _, err := s.PulsarMaquina(anaM); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PulsarMaquina(biaM); err != nil {
		t.Fatal(err)
	}

	coAna, err := s.RegistrarCoord(anaM, Registro{Nome: "co-ana", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRes := refs.US{Projeto: "orq", Ref: 148}
	ondaEnc, err := s.CriarOnda(anaM, coAna, NovaOnda{Titulo: "Onda encerrada #148", US: []refs.US{uRes}})
	if err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/orq/pull/99"
	if _, _, err := s.AdicionarMR(anaM, &coAna, uRes, mrURL); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(anaM, FonteTaiga, uRes.Chave(), ValorTaiga{
		Titulo: "Orquestração de despacho",
		Status: "Done",
		URL:    "https://agile.basis.com.br/project/orq/us/148",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(anaM, FonteMR, mrURL, ValorMR{Estado: "merged"}, nil); err != nil {
		t.Fatal(err)
	}

	pRes, err := s.RegistrarPendencia(anaM, NovaPendencia{
		US:      uRes,
		Tipo:    "decisao",
		Titulo:  "Escolher abordagem",
		Autor:   "worker-1",
		Detalhe: "## Contexto\nDetalhes da decisão.",
		Slug:    "dec-148",
		Hash:    "h148",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Opção A", Descricao: "Primeira", Recomendada: true},
			{ID: 2, Titulo: "Opção B", Descricao: "Segunda"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	refRes := refs.Pend{US: uRes, Numero: pRes.Pendencia.Numero}
	op1, op2 := 1, 2
	if _, err := s.ResponderPendencia(anaM, nil, refRes, Resposta{Opcao: &op1, Texto: "vamos de A", Por: "sub-ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(gil, nil, refRes, Resposta{Opcao: &op2, Texto: "troca para B", Por: "sub-gil"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(anaM, &coAna, refRes, "aplicado"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(anaM, coAna.Nome, ondaEnc.ID); err != nil {
		t.Fatal(err)
	}

	// Segunda onda da Bia (outro projeto e outra dona), aberta, com pendência de validação e spec.
	coBia, err := s.RegistrarCoord(biaM, Registro{Nome: "co-bia", Pane: "wB:p1", Projeto: "sgo"})
	if err != nil {
		t.Fatal(err)
	}
	uVal := refs.US{Projeto: "sgo", Ref: 210}
	if _, err := s.CriarOnda(biaM, coBia, NovaOnda{Titulo: "Onda aberta #210", US: []refs.US{uVal}}); err != nil {
		t.Fatal(err)
	}
	specMR := "https://github.com/BasisTI/sgo/pull/12"
	specPath := "docs/specs/ep/tg-210-val"
	if _, err := s.RegistrarSpec(biaM, &coBia, uVal, specPath, specMR, false); err != nil {
		t.Fatal(err)
	}
	shaVal := "abcdef1234567890abcdef1234567890abcdef12"
	if err := s.GravarVersaoSpec(biaM, uVal, specPath, specMR, shaVal, true, []ArquivoSpec{
		{Caminho: specPath + "/spec.md", Papel: PapelPasta, Ordem: 1, Conteudo: "# Spec 210\nTexto."},
		{Caminho: specPath + "/plano.md", Papel: PapelPasta, Ordem: 2, Conteudo: "# Plano 210\nPassos."},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarcarLeituraSpec(biaM, uVal, shaVal); err != nil {
		t.Fatal(err)
	}
	pVal, err := s.AbrirValidacao(biaM, &coBia, uVal, shaVal, "wB:p2")
	if err != nil {
		t.Fatal(err)
	}
	refVal := refs.Pend{US: uVal, Numero: pVal.Numero}

	// 1. Pendência resolvida em onda encerrada (Ana vê sua própria pendência; projeto "orq" sem onda aberta).
	detRes, err := s.DetalhePendenciaWeb(ana, refRes)
	if err != nil {
		t.Fatalf("DetalhePendenciaWeb(ana, refRes): %v", err)
	}
	legPend, err := s.VerPendencia(ana, nil, refRes)
	if err != nil {
		t.Fatal(err)
	}
	legHist, err := s.HistoricoRespostas(ana, refRes)
	if err != nil {
		t.Fatal(err)
	}
	legUS, err := s.LerUS(ana, uRes)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(detRes.Pendencia, legPend) {
		t.Errorf("Pendencia divergiu:\ngot:  %+v\nwant: %+v", detRes.Pendencia, legPend)
	}
	if !reflect.DeepEqual(detRes.Historico, legHist) {
		t.Errorf("Historico divergiu:\ngot:  %+v\nwant: %+v", detRes.Historico, legHist)
	}
	if len(detRes.Historico) != 2 || detRes.Historico[0].PorNome != "Ana Silva" || detRes.Historico[1].PorNome != "Gil Souza" {
		t.Errorf("nomes no histórico inesperados: %+v", detRes.Historico)
	}
	if !reflect.DeepEqual(detRes.Taiga, legUS.Taiga) {
		t.Errorf("Taiga divergiu:\ngot:  %+v\nwant: %+v", detRes.Taiga, legUS.Taiga)
	}
	if !reflect.DeepEqual(detRes.MRs, legUS.MRs) {
		t.Errorf("MRs divergiram:\ngot:  %+v\nwant: %+v", detRes.MRs, legUS.MRs)
	}
	if detRes.Onda == nil || detRes.Onda.ID != ondaEnc.ID || detRes.Onda.Titulo != "Onda encerrada #148" {
		t.Fatalf("contexto da onda encerrada inesperado: %+v", detRes.Onda)
	}
	if detRes.Onda.Dono == nil || detRes.Onda.Dono.ID != "sub-ana" || detRes.Onda.Dono.Nome != "Ana Silva" {
		t.Errorf("dono da onda inesperado: %+v", detRes.Onda.Dono)
	}
	if detRes.Onda.Maquina == nil || detRes.Onda.Maquina.Hostname != "desk-ana" || !detRes.Onda.Maquina.Online {
		t.Errorf("máquina da onda inesperada: %+v", detRes.Onda.Maquina)
	}
	if detRes.Spec != nil || detRes.ErroSpec != nil {
		t.Errorf("não esperava spec em pendência de decisão: spec=%v err=%v", detRes.Spec, detRes.ErroSpec)
	}

	// 2. Pendência de validação com spec (Bia vê; Ana recebe 404/naoEncontrado; Gil gerente vê).
	detVal, err := s.DetalhePendenciaWeb(bia, refVal)
	if err != nil {
		t.Fatalf("DetalhePendenciaWeb(bia, refVal): %v", err)
	}
	if detVal.ErroSpec != nil || detVal.Spec == nil || detVal.Spec.Versao == nil || len(detVal.Spec.Versao.Arquivos) != 2 {
		t.Fatalf("spec da validação inesperada: spec=%+v err=%v", detVal.Spec, detVal.ErroSpec)
	}
	if detVal.Onda == nil || detVal.Onda.Titulo != "Onda aberta #210" {
		t.Errorf("contexto da onda aberta inesperado: %+v", detVal.Onda)
	}

	if _, err := s.DetalhePendenciaWeb(ana, refVal); output.AsError(err).Exit != output.ExitNotFound {
		t.Errorf("Ana não deveria ver pendência da Bia: err=%v", err)
	}
	if _, err := s.DetalhePendenciaWeb(bia, refRes); output.AsError(err).Exit != output.ExitNotFound {
		t.Errorf("Bia não deveria ver pendência da Ana: err=%v", err)
	}

	detGil, err := s.DetalhePendenciaWeb(gil, refRes)
	if err != nil || detGil.Pendencia.ID != pRes.Pendencia.ID {
		t.Errorf("Gerente deveria ver pendência da Ana: det=%+v err=%v", detGil, err)
	}
	detGilVal, err := s.DetalhePendenciaWeb(gil, refVal)
	if err != nil || detGilVal.Spec == nil {
		t.Errorf("Gerente deveria ver pendência de validação da Bia: det=%+v err=%v", detGilVal, err)
	}

	// 3. Pendência inexistente retorna naoEncontrado.
	if _, err := s.DetalhePendenciaWeb(ana, refs.Pend{US: uRes, Numero: 999}); output.AsError(err).Exit != output.ExitNotFound {
		t.Errorf("pendência inexistente deveria retornar ExitNotFound: err=%v", err)
	}
}

func TestDetalhePendenciaWebDegradaMetadadosOpcionaisSemOcultarErrosCriticos(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }

	ana := pessoa(t, s, "sub-ana", "Ana Silva", false)
	bia := pessoa(t, s, "sub-bia", "Bia Lima", false)
	anaM := ComMaquina(ana, MaquinaLocal{Chave: "k-ana-deg", Hostname: "desk-ana"})
	if _, err := s.PulsarMaquina(anaM); err != nil {
		t.Fatal(err)
	}

	co, err := s.RegistrarCoord(anaM, Registro{Nome: "co-ana", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 178}
	onda, err := s.CriarOnda(anaM, co, NovaOnda{Titulo: "Onda #178", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/orq/pull/112"
	if _, _, err := s.AdicionarMR(anaM, &co, u, mrURL); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(anaM, FonteTaiga, u.Chave(), ValorTaiga{
		Titulo: "Abrir detalhe em 1s",
		URL:    "https://agile.basis.com.br/project/orq/us/178",
	}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.AbrirPendencia(anaM, &co, u, "duvida", "Pergunta degradável", "wA:p2")
	if err != nil {
		t.Fatal(err)
	}
	ref := refs.Pend{US: u, Numero: p.Numero}
	if _, err := s.ResponderPendencia(anaM, nil, ref, Resposta{Texto: "resposta registrada", Por: "sub-ana"}); err != nil {
		t.Fatal(err)
	}

	// 1. Falha isolada em tabela auxiliar (mr): preserva pendência, histórico, onda e Taiga; degrada apenas MRs.
	if _, err := s.db.ExecContext(context.Background(), `ALTER TABLE mr RENAME TO mr_indisponivel_teste`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.db.ExecContext(context.Background(), `ALTER TABLE IF EXISTS mr_indisponivel_teste RENAME TO mr`)
	})

	det, err := s.DetalhePendenciaWeb(ana, ref)
	if err != nil {
		t.Fatalf("falha isolada em mr não deveria derrubar DetalhePendenciaWeb: %v", err)
	}
	if det.Pendencia.ID != p.ID || len(det.Historico) != 1 || det.Onda == nil || det.Onda.ID != onda.ID {
		t.Errorf("dados essenciais/outros auxiliares deveriam ser preservados: %+v", det)
	}
	if det.Taiga.URL == nil || *det.Taiga.URL != "https://agile.basis.com.br/project/orq/us/178" {
		t.Errorf("Taiga deveria permanecer preenchido: %+v", det.Taiga)
	}
	if len(det.MRs) != 0 {
		t.Errorf("MRs deveria degradar para vazio quando tabela mr falha: %+v", det.MRs)
	}

	// 2. Autorização NÃO é relaxada durante degradação auxiliar.
	if _, err := s.DetalhePendenciaWeb(bia, ref); output.AsError(err).Exit != output.ExitNotFound {
		t.Errorf("Bia não pode ver pendência da Ana mesmo com mr indisponível: err=%v", err)
	}

	// Restaura mr e simula falha isolada em projeto_tom.
	if _, err := s.db.ExecContext(context.Background(), `ALTER TABLE mr_indisponivel_teste RENAME TO mr`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(context.Background(), `ALTER TABLE projeto_tom RENAME TO projeto_tom_indisponivel_teste`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.db.ExecContext(context.Background(), `ALTER TABLE IF EXISTS projeto_tom_indisponivel_teste RENAME TO projeto_tom`)
	})

	detTom, err := s.DetalhePendenciaWeb(ana, ref)
	if err != nil {
		t.Fatalf("falha isolada em projeto_tom não deveria derrubar DetalhePendenciaWeb: %v", err)
	}
	if detTom.ProjetoTom != 0 || len(detTom.MRs) != 1 || detTom.Onda == nil || detTom.Onda.ID != onda.ID {
		t.Errorf("deveria degradar apenas ProjetoTom preservando MRs e Onda: %+v", detTom)
	}

	// 3. Erro crítico de contexto cancelado nunca é ocultado.
	ctxCancel, cancelar := context.WithCancel(ana)
	cancelar()
	if _, err := s.DetalhePendenciaWeb(ctxCancel, ref); !errors.Is(err, context.Canceled) {
		t.Errorf("erro crítico de contexto cancelado deveria ser retornado: got=%v", err)
	}
}
