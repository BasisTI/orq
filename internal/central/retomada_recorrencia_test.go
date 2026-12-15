package central

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRetomadaIdempotenteConcorrenciaReinicio(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	baseT := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return baseT }

	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-1", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-2", Pane: "w1:p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{
		Nome:   "onda-retomada",
		Titulo: "Teste retomada",
		US:     []refs.US{{Projeto: "orq", Ref: 145}, {Projeto: "orq", Ref: 146}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	u146 := refs.US{Projeto: "orq", Ref: 146}

	// Reserva ativa para orq/145
	resv, err := st.ReservarCapacidade(ctx, &c1, PedidoReserva{
		OndaID:           o.ID,
		US:               &u145,
		Classe:           ClasseExecutor,
		Dono:             "coord-1",
		ChaveIdempotente: "resv-145-r1",
		Worktree:         "/tmp/wt-145",
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Vincula o pane w1:p31 na reserva via renovação
	resv, err = st.RenovarReserva(ctx, &c1, PedidoRenovacao{
		ID:      resv.ID,
		Dono:    "coord-1",
		Geracao: resv.Geracao,
		PaneID:  ponteiro("w1:p31"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Relatório válido já disponível -> não retoma
	rRel, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:           "c1-r1-evitada",
		Rodada:          1,
		RelatorioValido: true,
		StatusPane:      "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rRel.Autorizada || rRel.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("esperava relatorio_ja_disponivel sem autorizar, veio %+v", rRel)
	}

	// 2. Trabalho ativo (working ou background) -> aguardar_trabalho
	rBg, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:           "c1-r1-bg",
		Rodada:          1,
		StatusPane:      "done",
		BackgroundAtivo: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rBg.Autorizada || rBg.Acao != "aguardar_trabalho" {
		t.Fatalf("esperava aguardar_trabalho, veio %+v", rBg)
	}

	// 3. Pendência humana aberta -> aguardar_decisao
	pend, err := st.AbrirPendencia(ctx, &c1, u145, "decisao", "Escolher abordagem", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	rPend, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      "c1-r1-pend",
		Rodada:     1,
		StatusPane: "idle",
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rPend.Autorizada || rPend.Acao != "aguardar_decisao" {
		t.Fatalf("esperava aguardar_decisao com pendência aberta, veio %+v", rPend)
	}
	pRef, err := refs.ParsePend(pend.Chave)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pRef, "resolvida"); err != nil {
		t.Fatal(err)
	}

	// 4. Concorrência: dois coordenadores tentam retomar simultaneamente -> exatamente 1 autorizada
	var wg sync.WaitGroup
	resultados := make([]ResultadoRetomada, 2)
	erros := make([]error, 2)
	fimTestes := baseT.Add(-30 * time.Second).Format(time.RFC3339)
	for i, co := range []*Coordenador{&c1, &c2} {
		wg.Add(1)
		go func(idx int, coord *Coordenador) {
			defer wg.Done()
			resultados[idx], erros[idx] = st.SolicitarRetomada(ctx, coord, u145, PedidoRetomada{
				Chave:         "c1-r1-conc-" + coord.Nome,
				Rodada:        1,
				ReservaID:     ponteiro(resv.ID),
				Geracao:       ponteiro(resv.Geracao),
				PaneID:        ponteiro("w1:p31"),
				StatusPane:    "done",
				FimTestesEm:   ponteiro(fimTestes),
				MaxTentativas: 2,
			})
		}(i, co)
	}
	wg.Wait()
	for i, e := range erros {
		if e != nil {
			t.Fatalf("goroutine %d retornou erro: %v", i, e)
		}
	}
	autorizadas, duplicadas := 0, 0
	var chaveVencedora string
	for _, r := range resultados {
		if r.Autorizada {
			autorizadas++
			chaveVencedora = r.Retomada.Chave
		}
		if r.Duplicada && r.Acao == "ja_em_andamento" {
			duplicadas++
		}
	}
	if autorizadas != 1 || duplicadas != 1 {
		t.Fatalf("esperava 1 autorizada e 1 duplicada, veio aut=%d dup=%d (%+v)", autorizadas, duplicadas, resultados)
	}

	// 5. Reinício com a mesma chave -> idempotente (ja_registrada, não autoriza novamente)
	rReinicio, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      chaveVencedora,
		Rodada:     1,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rReinicio.Autorizada || !rReinicio.JaExiste || rReinicio.Acao != "ja_registrada" {
		t.Fatalf("esperava ja_registrada após reinício, veio %+v", rReinicio)
	}

	// Marca enviada e concluída para liberar a tentativa 2
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{Chave: chaveVencedora, Status: StatusRetomadaEnviada}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{Chave: chaveVencedora, Status: StatusRetomadaConcluida}); err != nil {
		t.Fatal(err)
	}

	// 6. Segunda tentativa autorizada (modo manual), terceira bloqueada pelo limite (max=2)
	r2, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "c1-r1-tent2",
		Rodada:        1,
		Modo:          ModoRetomadaManual,
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		StatusPane:    "done",
		MaxTentativas: 2,
	})
	if err != nil || !r2.Autorizada {
		t.Fatalf("esperava tentativa 2 autorizada, err=%v res=%+v", err, r2)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u145, AtualizacaoRetomada{Chave: "c1-r1-tent2", Status: StatusRetomadaConcluida}); err != nil {
		t.Fatal(err)
	}
	r3, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:         "c1-r1-tent3",
		Rodada:        1,
		ReservaID:     ponteiro(resv.ID),
		Geracao:       ponteiro(resv.Geracao),
		PaneID:        ponteiro("w1:p31"),
		StatusPane:    "done",
		MaxTentativas: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r3.Autorizada || r3.Acao != "impedimento" || !r3.BloqueiaApenasUS {
		t.Fatalf("esperava impedimento por limite de tentativas sem travar outras US, veio %+v", r3)
	}

	// 7. Outra US da mesma onda (orq/146) continua operando normalmente!
	r146, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave:      "c1-r1-146",
		Rodada:     1,
		StatusPane: "done",
	})
	if err != nil || !r146.Autorizada {
		t.Fatalf("outra US deveria continuar independente, err=%v res=%+v", err, r146)
	}
}

func TestRecorrenciaClasseEscaladaIntercaladaTrocaModeloEPRPreservada(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-rec", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "onda-435-sim",
		Titulo: "Simulação #435",
		US:     []refs.US{{Projeto: "orq", Ref: 143}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	}); err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/100"

	// Sequência intercalada A / B / A / B / A com troca de modelo (Gemini -> Opus -> Gemini)
	passos := []struct {
		rodada      int
		classe      string
		variante    string
		modelo      string
		regressao   bool
		falsoAceite bool
		querOcorr   int
		querAcao    string
	}{
		{1, "aceite_indevido_ci", "checks homônimos", "gemini-4-neon-medium", false, true, 1, AcaoClasseCorrigirCaso},
		{2, "identidade_tentativa", "pane antigo", "gemini-4-neon-medium", false, false, 1, AcaoClasseCorrigirCaso},
		{3, "aceite_indevido_ci", "resposta parcial", "claude-opus-5-5", true, true, 2, AcaoClasseCorrigirComMatriz},
		{4, "identidade_tentativa", "esforco herdado", "claude-opus-5-5", true, false, 2, AcaoClasseCorrigirComMatriz},
		{5, "aceite_indevido_ci", "reinicio sem snapshot", "gemini-4-neon-medium", true, true, 3, AcaoClasseInterromperEDecidir},
		{6, "classe_nova_c", "erro de permissao", "gemini-4-neon-medium", false, false, 1, AcaoClasseCorrigirCaso},
	}

	var decisaoID int64
	for _, p := range passos {
		agora = agora.Add(10 * time.Minute)
		res, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada:      p.rodada,
			PRURL:       prOrq,
			ClasseCausa: p.classe,
			Severidade:  "bloqueante",
			Variante:    p.variante,
			Modelo:      ponteiro(p.modelo),
			Regressao:   p.regressao,
			FalsoAceite: p.falsoAceite,
		})
		if err != nil {
			t.Fatalf("rodada %d (%s): %v", p.rodada, p.classe, err)
		}
		if res.Avaliacao.OcorrenciasRodadas != p.querOcorr || res.Avaliacao.Acao != p.querAcao {
			t.Fatalf("rodada %d (%s): veio ocorrencias=%d acao=%s, quer %d/%s",
				p.rodada, p.classe, res.Avaliacao.OcorrenciasRodadas, res.Avaliacao.Acao, p.querOcorr, p.querAcao)
		}
		if p.rodada == 3 && len(res.Avaliacao.ModelosEnvolvidos) != 2 {
			t.Fatalf("troca de modelo deve preservar histórico: modelos=%v", res.Avaliacao.ModelosEnvolvidos)
		}
		if p.rodada == 5 {
			if res.Avaliacao.DecisaoUnica == nil {
				t.Fatalf("esperava DecisaoUnica criada na 3ª ocorrência")
			}
			decisaoID = res.Avaliacao.DecisaoUnica.ID
		}
	}

	// 4ª ocorrência da classe A NÃO cria segunda decisão: retorna a mesma DecisaoUnica
	agora = agora.Add(5 * time.Minute)
	res4, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      7,
		PRURL:       prOrq,
		ClasseCausa: "aceite_indevido_ci",
		Severidade:  "serio",
		Variante:    "quarta variante antes da decisao",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res4.Avaliacao.DecisaoUnica == nil || res4.Avaliacao.DecisaoUnica.ID != decisaoID {
		t.Fatalf("esperava reutilizar a mesma decisão única id=%d, veio %+v", decisaoID, res4.Avaliacao.DecisaoUnica)
	}

	// Resolve decisão única
	agora = agora.Add(15 * time.Minute)
	decRes, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL:          prOrq,
		ClasseCausa:    "aceite_indevido_ci",
		PendenciaChave: ponteiro("orq/143#P1"),
		Alternativas:   ponteiro("1) Reestruturar agregador de checks; 2) Aceitar limite"),
		Resolver:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if decRes.Status != StatusDecisaoClasseResolvida || decRes.DecisaoEm == nil {
		t.Fatalf("esperava decisão resolvida com decisao_em, veio %+v", decRes)
	}

	// PR skills#100 aprovada na R9 no SHA aaaaaaa1111111 não pode ser reaberta com mesmo SHA
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{
		Rodada: 9,
		PRURL:  prSkills,
		SHA:    "aaaaaaa1111111",
		Modelo: ponteiro("gpt-6.3-astra"),
	}); err != nil {
		t.Fatal(err)
	}
	_, errReabrir := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      10,
		PRURL:       prSkills,
		ClasseCausa: "qualquer_classe",
		Severidade:  "serio",
		Variante:    "tentativa de reabrir mesmo SHA",
		SHA:         ponteiro("aaaaaaa1111111"),
	})
	var oe *output.Error
	if !errors.As(errReabrir, &oe) || oe.Code != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("esperava erro %s ao reabrir PR aprovada no mesmo SHA, veio %v", CodigoPRJaAprovadaMesmoSHA, errReabrir)
	}
	// Mas se o SHA mudar, aceita novo achado!
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      10,
		PRURL:       prSkills,
		ClasseCausa: "qualquer_classe",
		Severidade:  "serio",
		Variante:    "novo commit alterou SHA",
		SHA:         ponteiro("bbbbbbb2222222"),
	}); err != nil {
		t.Fatalf("novo SHA deveria permitir achado: %v", err)
	}
}

func TestMetricas145SemSobreposicaoEComparacaoLinhaBase435(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	t0 := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	agora := t0
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-m", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	// Onda base (#435 simulada): sem fim_testes e sem classe_causa
	oBase, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "base-435",
		Titulo: "Linha de base 435",
		US:     []refs.US{{Projeto: "orq", Ref: 143}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u143 := refs.US{Projeto: "orq", Ref: 143}
	if _, err := st.RegistrarRevisao(ctx, &c, u143, NovaRevisao{
		Rodada:       1,
		Resultado:    "devolvida",
		Modelo:       ponteiro("gpt-6.3-astra"),
		Achados:      &AchadosRevisao{Bloqueante: 2},
		CausaRetorno: ponteiro("codigo"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarRevisao(ctx, &c, u143, NovaRevisao{
		Rodada:    2,
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.3-astra"),
		Achados:   &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctx, c.Nome, oBase.ID); err != nil {
		t.Fatal(err)
	}

	// Onda atual (#436 simulada): com fim_testes sobrepostos, retomadas auto/manual, classes e decisão
	oAtual, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "atual-436",
		Titulo: "Onda atual 436",
		US:     []refs.US{{Projeto: "orq", Ref: 145}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	// Dois intervalos fim_testes -> relatorio_disponivel parcialmente sobrepostos:
	// [00:00, 00:02:00] (120s) e [00:01:00, 00:03:00] (120s) -> união = 180s (NÃO 240s!)
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "elegivel", Chave: "el-1", OrigemEm: ponteiro(t0.Format(time.RFC3339))},
		{Tipo: "despacho", Chave: "dp-1", Rodada: ponteiro(1), OrigemEm: ponteiro(t0.Add(10 * time.Second).Format(time.RFC3339))},
		{Tipo: "fim_testes", Chave: "ft-1", Rodada: ponteiro(1), OrigemEm: ponteiro(t0.Add(60 * time.Second).Format(time.RFC3339))},
		{Tipo: "fim_testes", Chave: "ft-2", Rodada: ponteiro(2), OrigemEm: ponteiro(t0.Add(120 * time.Second).Format(time.RFC3339))},
		{Tipo: "relatorio_disponivel", Chave: "rel-1", Rodada: ponteiro(1), OrigemEm: ponteiro(t0.Add(180 * time.Second).Format(time.RFC3339))},
		{Tipo: "relatorio_disponivel", Chave: "rel-2", Rodada: ponteiro(2), OrigemEm: ponteiro(t0.Add(240 * time.Second).Format(time.RFC3339))},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u145, ev); err != nil {
			t.Fatal(err)
		}
	}
	// Uma retomada automática e uma manual
	if _, err := st.SolicitarRetomada(ctx, &c, u145, PedidoRetomada{Chave: "ret-auto", Rodada: 1, Modo: ModoRetomadaAutomatica, StatusPane: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u145, AtualizacaoRetomada{Chave: "ret-auto", Status: StatusRetomadaConcluida}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u145, PedidoRetomada{Chave: "ret-man", Rodada: 2, Modo: ModoRetomadaManual, StatusPane: "done"}); err != nil {
		t.Fatal(err)
	}
	// 3 ocorrências da mesma classe -> abre decisão e resolve 600s após 1ª ocorrência
	prURL := "https://github.com/BasisTI/orq/pull/78"
	for r := 1; r <= 3; r++ {
		agora = t0.Add(time.Duration(r*100) * time.Second)
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u145, NovoAchadoRevisao{
			Rodada:      r,
			PRURL:       prURL,
			ClasseCausa: "aceite_indevido_ci",
			Severidade:  "bloqueante",
			Variante:    "var-" + string(rune('0'+r)),
			Regressao:   r > 1,
			FalsoAceite: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	agora = t0.Add(700 * time.Second) // 600s após 1ª ocorrência (t0+100s)
	if _, err := st.RegistrarDecisaoClasse(ctx, &c, u145, DecisaoClasse{
		PRURL:       prURL,
		ClasseCausa: "aceite_indevido_ci",
		Resolver:    true,
	}); err != nil {
		t.Fatal(err)
	}

	relBase, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oBase.ID})
	if err != nil {
		t.Fatal(err)
	}
	relAtual, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oAtual.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Confere lacunas na linha de base
	if relBase.Resumo.Lacunas.CiclosSemFimTestes != 1 || relBase.Resumo.Lacunas.RevisoesSemClasseCausa != 1 {
		t.Fatalf("lacunas esperadas na linha de base #435: %+v", relBase.Resumo.Lacunas)
	}

	// Confere união de intervalos sem sobreposição: 180s (não 240s)
	if len(relAtual.Ciclos) != 1 || relAtual.Ciclos[0].FimTestesAteEntregaS == nil || *relAtual.Ciclos[0].FimTestesAteEntregaS != 180 {
		t.Fatalf("esperava FimTestesAteEntregaS=180s (união sem sobreposição), veio %+v", relAtual.Ciclos)
	}
	if relAtual.Ciclos[0].TempoAteDecisaoS == nil || *relAtual.Ciclos[0].TempoAteDecisaoS != 600 {
		t.Fatalf("esperava TempoAteDecisaoS=600s, veio %+v", relAtual.Ciclos[0].TempoAteDecisaoS)
	}
	if relAtual.Resumo.Retomadas.Automaticas != 1 || relAtual.Resumo.Retomadas.Manuais != 1 {
		t.Fatalf("esperava retomadas auto=1 man=1, veio %+v", relAtual.Resumo.Retomadas)
	}
	if relAtual.Resumo.Qualidade.Regressoes != 2 || relAtual.Resumo.Qualidade.FalsosAceites != 3 || relAtual.Resumo.Qualidade.DecisoesDesenho != 1 {
		t.Fatalf("indicadores de qualidade inesperados: %+v", relAtual.Resumo.Qualidade)
	}
	if len(relAtual.PorClasse) != 1 || relAtual.PorClasse[0].Rodadas != 3 {
		t.Fatalf("PorClasse inesperado: %+v", relAtual.PorClasse)
	}

	comp := CompararRelatorios(oAtual.ID, oBase.ID, oAtual.AutorizacaoAte, oBase.AutorizacaoAte, relAtual, relBase)
	if !comp.RecorteCompativel {
		t.Fatalf("esperava recorte compatível: %+v", comp)
	}
	// Como a linha de base não tem fim_testes nem tempo_ate_decisao, os deltas devem ser nil (nunca inventados)
	if comp.FimTestesAteEntrega.DeltaP50 != nil || comp.TempoAteDecisao.DeltaP50 != nil {
		t.Fatalf("deltas sem base deveriam ser nil: %+v", comp)
	}
}
