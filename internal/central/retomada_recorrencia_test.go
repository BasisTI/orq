package central

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func prepararDespachoVivo(t *testing.T, st *Store, c *Coordenador, ondaID int64, u refs.US, pane string, rodada int) Reserva {
	t.Helper()
	ctx := context.Background()
	resv, err := st.ReservarCapacidade(ctx, c, PedidoReserva{
		OndaID:           ondaID,
		US:               &u,
		Classe:           ClasseExecutor,
		Papel:            "implementacao",
		Dono:             c.Nome,
		ChaveIdempotente: "resv-" + u.Chave() + "-" + pane,
		Worktree:         "/tmp/wt-" + u.Chave(),
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade %s: %v", u.Chave(), err)
	}
	resv, err = st.RenovarReserva(ctx, c, PedidoRenovacao{
		ID:       resv.ID,
		Dono:     c.Nome,
		Geracao:  resv.Geracao,
		PaneID:   ponteiro(pane),
		StatusUS: ponteiro("exec"),
		Papel:    ponteiro("implementacao"),
		Rodada:   ponteiro(rodada),
	})
	if err != nil {
		t.Fatalf("RenovarReserva %s: %v", u.Chave(), err)
	}
	return resv
}

func TestRetomadaIdempotenteConcorrenciaReinicioEImpedimentos(t *testing.T) {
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

	// O1: US em wait sem reserva/despacho ativo -> impedimento (não autoriza!)
	rWait, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      "c1-r1-wait",
		Rodada:     1,
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rWait.Autorizada || rWait.Acao != "impedimento" || rWait.Impedimento != "us_sem_despacho_ativo" {
		t.Fatalf("O1: esperava impedimento us_sem_despacho_ativo, veio %+v", rWait)
	}

	resv := prepararDespachoVivo(t, st, &c1, o.ID, u145, "w1:p31", 1)

	// O1: ciclo divergente (99 != 1) e rodada divergente (2 != 1) -> impedimento sem gravar fim_testes
	rCiclo, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:       "c1-r1-ciclo99",
		Ciclo:       ponteiro(99),
		Rodada:      1,
		ReservaID:   ponteiro(resv.ID),
		Geracao:     ponteiro(resv.Geracao),
		PaneID:      ponteiro("w1:p31"),
		StatusPane:  "done",
		FimTestesEm: ponteiro(baseT.Add(-10 * time.Second).Format(time.RFC3339)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rCiclo.Autorizada || !strings.HasPrefix(rCiclo.Impedimento, "ciclo_divergente") {
		t.Fatalf("O1: esperava ciclo_divergente, veio %+v", rCiclo)
	}
	rRod2, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      "c1-r2-errada",
		Rodada:     2,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rRod2.Autorizada || !strings.HasPrefix(rRod2.Impedimento, "rodada_divergente_despacho") {
		t.Fatalf("O1: esperava rodada_divergente_despacho, veio %+v", rRod2)
	}

	// O4: reserva ausente (9999) grava impedimento durável sem erro de FK (SQLSTATE 23503)
	rAus, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      "c1-r1-resv9999",
		Rodada:     1,
		ReservaID:  ponteiro(int64(9999)),
		StatusPane: "done",
	})
	if err != nil {
		t.Fatalf("O4: reserva inexistente não deve causar erro de FK: %v", err)
	}
	if rAus.Autorizada || rAus.Acao != "impedimento" || rAus.Impedimento != "reserva_nao_encontrada:9999" || rAus.Retomada == nil || rAus.Retomada.ReservaID != nil {
		t.Fatalf("O4: impedimento inesperado para reserva ausente: %+v", rAus)
	}

	// S4: DryRun valida sem persistir linha nem bloquear a tentativa real seguinte
	rDry, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:      "c1-r1-dry",
		Rodada:     1,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
		DryRun:     true,
	})
	if err != nil || !rDry.Autorizada || rDry.Acao != "dry_run" || rDry.Retomada != nil {
		t.Fatalf("S4: esperava dry_run sem gravar, err=%v res=%+v", err, rDry)
	}

	// 1. Relatório válido já disponível -> não retoma
	rRel, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:           "c1-r1-evitada",
		Rodada:          1,
		RelatorioValido: true,
		StatusPane:      "done",
	})
	if err != nil || rRel.Autorizada || rRel.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("esperava relatorio_ja_disponivel, err=%v res=%+v", err, rRel)
	}

	// 2. Trabalho ativo -> aguardar_trabalho
	rBg, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:           "c1-r1-bg",
		Rodada:          1,
		StatusPane:      "done",
		BackgroundAtivo: true,
	})
	if err != nil || rBg.Autorizada || rBg.Acao != "aguardar_trabalho" {
		t.Fatalf("esperava aguardar_trabalho, err=%v res=%+v", err, rBg)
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
	if err != nil || rPend.Autorizada || rPend.Acao != "aguardar_decisao" {
		t.Fatalf("esperava aguardar_decisao com pendência aberta, err=%v res=%+v", err, rPend)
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
	// O1 R12: só o titular da reserva cria tentativa; a disputa é entre dois processos do mesmo titular.
	for i, sufixo := range []string{"a", "b"} {
		wg.Add(1)
		go func(idx int, coord *Coordenador, sufixo string) {
			defer wg.Done()
			resultados[idx], erros[idx] = st.SolicitarRetomada(ctx, coord, u145, PedidoRetomada{
				Chave:         "c1-r1-conc-" + sufixo,
				Rodada:        1,
				ReservaID:     ponteiro(resv.ID),
				Geracao:       ponteiro(resv.Geracao),
				PaneID:        ponteiro("w1:p31"),
				StatusPane:    "done",
				FimTestesEm:   ponteiro(fimTestes),
				MaxTentativas: 2,
			})
		}(i, &c1, sufixo)
	}
	wg.Wait()
	for i, e := range erros {
		if e != nil {
			t.Fatalf("goroutine %d retornou erro: %v", i, e)
		}
	}
	autorizadas, duplicadas := 0, 0
	var chaveVencedora string
	coordVencedor := &c1
	coordPerdedor := &c2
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
	// O1 R12: outro coordenador nem chega a disputar: a Central recusa por titularidade sem gravar nada.
	if _, err := st.SolicitarRetomada(ctx, &c2, u145, PedidoRetomada{
		Chave: "c1-r1-conc-c2", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2,
	}); codigoErro(err) != "coordenador_divergente" {
		t.Fatalf("O1 R12: outro coordenador deveria receber coordenador_divergente, veio %v", err)
	}

	// O1 R7: outro coordenador (perdedor) NÃO pode atualizar a tentativa do titular!
	if _, err := st.AtualizarRetomada(ctx, coordPerdedor, u145, AtualizacaoRetomada{Chave: chaveVencedora, Status: StatusRetomadaCancelada}); err == nil {
		t.Fatalf("esperava recusa coordenador_divergente ao tentar cancelar tentativa de outro coordenador")
	}

	// 5. Reinício com mesma chave -> ja_registrada
	rReinicio, err := st.SolicitarRetomada(ctx, coordVencedor, u145, PedidoRetomada{
		Chave:      chaveVencedora,
		Rodada:     1,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil || rReinicio.Autorizada || !rReinicio.JaExiste || rReinicio.Acao != "ja_registrada" {
		t.Fatalf("esperava ja_registrada após reinício, err=%v res=%+v", err, rReinicio)
	}

	// 6. O7: confirma pré-envio e marca enviada pelo titular; com ReconciliarAnterior=true e evidência positiva (done, sem bg),
	// reconcilia a tentativa 1 e autoriza a tentativa 2 (modo manual)
	rPre, err := st.SolicitarRetomada(ctx, coordVencedor, u145, PedidoRetomada{
		Chave: chaveVencedora, Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !rPre.Autorizada || rPre.Retomada.TokenEnvio == nil {
		t.Fatalf("esperava confirmado_pre_envio com token, err=%v res=%+v", err, rPre)
	}
	if _, err := st.AtualizarRetomada(ctx, coordVencedor, u145, AtualizacaoRetomada{
		Chave: chaveVencedora, Status: StatusRetomadaEnviada, TokenEnvio: rPre.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatal(err)
	}
	r2, err := st.SolicitarRetomada(ctx, coordVencedor, u145, PedidoRetomada{
		Chave:               "c1-r1-tent2",
		Rodada:              1,
		Modo:                ModoRetomadaManual,
		ReservaID:           ponteiro(resv.ID),
		Geracao:             ponteiro(resv.Geracao),
		PaneID:              ponteiro("w1:p31"),
		StatusPane:          "done",
		MaxTentativas:       2,
		ReconciliarAnterior: true,
	})
	if err != nil || !r2.Autorizada {
		t.Fatalf("O7: esperava reconciliar enviada e autorizar tentativa 2, err=%v res=%+v", err, r2)
	}

	// S3: confirma pré-envio e marca tentativa 2 como 'incerta' (timeout sem confirmação) -> bloqueia nova tentativa
	// mesmo com ReconciliarAnterior=true (nunca reenvia cegamente após timeout incerto!)
	rPre2, err := st.SolicitarRetomada(ctx, coordVencedor, u145, PedidoRetomada{
		Chave: "c1-r1-tent2", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !rPre2.Autorizada {
		t.Fatalf("rPre2 falhou: err=%v res=%+v", err, rPre2)
	}
	if _, err := st.AtualizarRetomada(ctx, coordVencedor, u145, AtualizacaoRetomada{
		Chave:       "c1-r1-tent2",
		Status:      StatusRetomadaIncerta,
		TokenEnvio:  rPre2.Retomada.TokenEnvio,
		Impedimento: ponteiro("timeout_nao_confirmado"),
	}); err != nil {
		t.Fatal(err)
	}
	rIncerta, err := st.SolicitarRetomada(ctx, &c1, u145, PedidoRetomada{
		Chave:               "c1-r1-tent3-incerta",
		Rodada:              1,
		ReservaID:           ponteiro(resv.ID),
		Geracao:             ponteiro(resv.Geracao),
		PaneID:              ponteiro("w1:p31"),
		StatusPane:          "done",
		MaxTentativas:       3,
		ReconciliarAnterior: true,
	})
	if err != nil || rIncerta.Autorizada || rIncerta.Acao != "reconciliacao_pendente" {
		t.Fatalf("S3: esperava reconciliacao_pendente para tentativa incerta, err=%v res=%+v", err, rIncerta)
	}

	// 7. Outra US da mesma onda (orq/146) com despacho vivo continua independente!
	resv146 := prepararDespachoVivo(t, st, &c1, o.ID, u146, "w1:p32", 1)
	r146, err := st.SolicitarRetomada(ctx, &c1, u146, PedidoRetomada{
		Chave:      "c1-r1-146",
		Rodada:     1,
		ReservaID:  ponteiro(resv146.ID),
		Geracao:    ponteiro(resv146.Geracao),
		PaneID:     ponteiro("w1:p32"),
		StatusPane: "done",
	})
	if err != nil || !r146.Autorizada {
		t.Fatalf("outra US deveria continuar independente, err=%v res=%+v", err, r146)
	}
}

func TestRecorrenciaO2O3EscaladaIntercaladaEReplayPreservaAprovacao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-rec", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "onda-435-sim",
		Titulo: "Simulação #435",
		US:     []refs.US{{Projeto: "orq", Ref: 143}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/100"
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 5)

	// Sequência intercalada A/B/A/B/A com troca de modelo
	for _, p := range []struct {
		rodada    int
		classe    string
		variante  string
		modelo    string
		querOcorr int
		querAcao  string
	}{
		{1, "aceite_indevido_ci", "checks homonimos", "gemini-4-neon-medium", 1, AcaoClasseCorrigirCaso},
		{2, "identidade_tentativa", "pane antigo", "gemini-4-neon-medium", 1, AcaoClasseCorrigirCaso},
		{3, "aceite_indevido_ci", "resposta parcial", "claude-opus-5-5", 2, AcaoClasseCorrigirComMatriz},
		{4, "identidade_tentativa", "esforco herdado", "claude-opus-5-5", 2, AcaoClasseCorrigirComMatriz},
		{5, "aceite_indevido_ci", "reinicio sem snapshot", "gemini-4-neon-medium", 3, AcaoClasseInterromperEDecidir},
	} {
		agora = agora.Add(10 * time.Minute)
		res, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada:      p.rodada,
			PRURL:       prOrq,
			ClasseCausa: p.classe,
			Severidade:  "bloqueante",
			Variante:    p.variante,
			Modelo:      ponteiro(p.modelo),
			Natureza:    NaturezaRecorrenciaHumana,
		})
		if err != nil {
			t.Fatalf("rodada %d: %v", p.rodada, err)
		}
		if res.Avaliacao.OcorrenciasRodadas != p.querOcorr || res.Avaliacao.Acao != p.querAcao {
			t.Fatalf("rodada %d: veio %d/%s, quer %d/%s", p.rodada, res.Avaliacao.OcorrenciasRodadas, res.Avaliacao.Acao, p.querOcorr, p.querAcao)
		}
	}

	// O2: decisão de classe aberta bloqueia SolicitarRetomada (aguardar_decisao)
	rBloq, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave:      "ret-bloq-dec",
		Rodada:     5,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil || rBloq.Autorizada || rBloq.Acao != "aguardar_decisao" || rBloq.Impedimento != "decisao_classe_aberta" {
		t.Fatalf("O2: decisão de classe aberta deveria bloquear retomada, err=%v res=%+v", err, rBloq)
	}

	// O2: resolver com pendência inexistente (P999) deve FALHAR
	if _, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL:          prOrq,
		ClasseCausa:    "aceite_indevido_ci",
		PendenciaChave: ponteiro("orq/143#P999"),
		Resolver:       true,
	}); err == nil {
		t.Fatalf("O2: esperava erro ao vincular pendência inexistente P999")
	}

	// O2: abrir pendência real com código da escalada SEM resposta humana -> --resolver deve FALHAR com decisao_sem_resposta_humana
	escCod := gerarCodigoEscalada(u.Projeto, u.Ref, 1, prOrq, "aceite_indevido_ci", 1)
	pend, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Redesenhar classe aceite_indevido_ci ("+escCod+")?", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	_, errSemResp := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL:          prOrq,
		ClasseCausa:    "aceite_indevido_ci",
		PendenciaChave: ponteiro(pend.Chave),
		Resolver:       true,
	})
	var oe *output.Error
	if !errors.As(errSemResp, &oe) || oe.Code != CodigoDecisaoSemResposta {
		t.Fatalf("O2: esperava erro %s sem resposta humana, veio %v", CodigoDecisaoSemResposta, errSemResp)
	}

	// O2: após resposta humana real na pendência, --resolver funciona e distingue desenho decidido!
	agora = agora.Add(15 * time.Minute)
	pRef, err := refs.ParsePend(pend.Chave)
	if err != nil {
		t.Fatal(err)
	}
	if err := responderOpcaoCatalogo(st, &c, pRef, AcaoResolverEpisodio, "Redesenhar agora"); err != nil {
		t.Fatal(err)
	}
	decRes, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL:          prOrq,
		ClasseCausa:    "aceite_indevido_ci",
		PendenciaChave: ponteiro(pend.Chave),
		Resolver:       true,
	})
	if err != nil || decRes.Status != StatusDecisaoClasseResolvida || decRes.RodadaDecisao == nil || *decRes.RodadaDecisao != 5 {
		t.Fatalf("O2: decisão resolvida inesperada: err=%v dec=%+v", err, decRes)
	}
	// Nova ocorrência após decisão (R6) inicia contagem no novo desenho (corrigir_caso, preservando 4 ocorrências históricas)
	resPosDec, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      6,
		PRURL:       prOrq,
		ClasseCausa: "aceite_indevido_ci",
		Severidade:  "serio",
		Variante:    "variante no novo desenho",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resPosDec.Avaliacao.OcorrenciasRodadas != 4 || resPosDec.Avaliacao.Acao != AcaoClasseCorrigirCaso {
		t.Fatalf("O2: após decisão resolvida, 1ª nova ocorrência deve ser corrigir_caso preservando histórico (4), veio %+v", resPosDec.Avaliacao)
	}

	// O3: replay de achado histórico R1 (SHA aaaaaaa) após aprovação R2 (SHA bbbbbbb) NÃO apaga aprovação!
	if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      1,
		PRURL:       prSkills,
		ClasseCausa: "alfa",
		Severidade:  "bloqueante",
		Variante:    "v1",
		SHA:         ponteiro("aaaaaaa1111111"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{
		Rodada: 2,
		PRURL:  prSkills,
		SHA:    "bbbbbbb2222222",
	}); err != nil {
		t.Fatal(err)
	}
	// Replay idêntico do achado R1 (SHA antigo aaaaaaa1111111) -> não pode apagar aprovação de R2!
	rep, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      1,
		PRURL:       prSkills,
		ClasseCausa: "alfa",
		Severidade:  "bloqueante",
		Variante:    "v1",
		SHA:         ponteiro("aaaaaaa1111111"),
	})
	if err != nil || rep.Criado {
		t.Fatalf("O3: replay idêntico deveria ser no-op, err=%v rep=%+v", err, rep)
	}
	// Agora tentar registrar achado R3 no mesmo SHA aprovado bbbbbbb2222222 -> DEVE RECUSAR!
	_, errReabrir := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada:      3,
		PRURL:       prSkills,
		ClasseCausa: "alfa",
		Severidade:  "bloqueante",
		Variante:    "v2",
		SHA:         ponteiro("bbbbbbb2222222"),
	})
	if !errors.As(errReabrir, &oe) || oe.Code != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("O3: aprovação deveria ter sobrevivido ao replay e recusado mesmo SHA, veio %v", errReabrir)
	}
}

func TestMetricas145CorrelacaoSHASemSobreposicaoES4(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	t0 := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	agora := t0
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-m", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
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
	if _, err := st.EncerrarOnda(ctx, c.Nome, oBase.ID); err != nil {
		t.Fatal(err)
	}

	oAtual, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome:   "atual-436",
		Titulo: "Onda atual 436",
		US:     []refs.US{{Projeto: "orq", Ref: 145}, {Projeto: "orq", Ref: 146}},
		Ate:    "mr-pronta",
		Ordem:  "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u145 := refs.US{Projeto: "orq", Ref: 145}
	u146 := refs.US{Projeto: "orq", Ref: 146}

	// O5: em u146, fim_testes tem SHA aaaaaaa e relatorio_disponivel tem SHA bbbbbbb -> NÃO pareia!
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "fim_testes", Chave: "ft-div", Rodada: ponteiro(3), SHA: ponteiro("aaaaaaa1111111"), OrigemEm: ponteiro(t0.Add(60 * time.Second).Format(time.RFC3339))},
		{Tipo: "relatorio_disponivel", Chave: "rel-div", Rodada: ponteiro(3), SHA: ponteiro("bbbbbbb2222222"), OrigemEm: ponteiro(t0.Add(180 * time.Second).Format(time.RFC3339))},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u146, ev); err != nil {
			t.Fatal(err)
		}
	}

	// Em u145: dois pares compatíveis parcialmente sobrepostos -> união = 180s (não 240s)
	for _, ev := range []NovoEventoTelemetria{
		{Tipo: "fim_testes", Chave: "ft-1", Rodada: ponteiro(1), SHA: ponteiro("aaaaaaa"), OrigemEm: ponteiro(t0.Add(60 * time.Second).Format(time.RFC3339))},
		{Tipo: "fim_testes", Chave: "ft-2", Rodada: ponteiro(2), SHA: ponteiro("bbbbbbb"), OrigemEm: ponteiro(t0.Add(120 * time.Second).Format(time.RFC3339))},
		{Tipo: "relatorio_disponivel", Chave: "rel-1", Rodada: ponteiro(1), SHA: ponteiro("aaaaaaa"), OrigemEm: ponteiro(t0.Add(180 * time.Second).Format(time.RFC3339))},
		{Tipo: "relatorio_disponivel", Chave: "rel-2", Rodada: ponteiro(2), SHA: ponteiro("bbbbbbb"), OrigemEm: ponteiro(t0.Add(240 * time.Second).Format(time.RFC3339))},
	} {
		if _, err := st.RegistrarTelemetria(ctx, &c, u145, ev); err != nil {
			t.Fatal(err)
		}
	}

	// S4: uma retomada apenas 'autorizada' (sem envio) não conta como automática enviada;
	// só a 'concluida' conta em Retomadas.Automaticas.
	resv := prepararDespachoVivo(t, st, &c, oAtual.ID, u145, "w1:p31", 1)
	if _, err := st.SolicitarRetomada(ctx, &c, u145, PedidoRetomada{
		Chave: "ret-1", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	preMet, err := st.SolicitarRetomada(ctx, &c, u145, PedidoRetomada{
		Chave: "ret-1", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !preMet.Autorizada {
		t.Fatalf("preMet falhou: err=%v res=%+v", err, preMet)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u145, AtualizacaoRetomada{Chave: "ret-1", Status: StatusRetomadaEnviada, TokenEnvio: preMet.Retomada.TokenEnvio}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u145, AtualizacaoRetomada{Chave: "ret-1", Status: StatusRetomadaConcluida}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u145, PedidoRetomada{
		Chave: "ret-2-sem-envio", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao), PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}

	relAtual, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: oAtual.ID})
	if err != nil {
		t.Fatal(err)
	}
	if relAtual.Resumo.Retomadas.Automaticas != 1 || relAtual.Resumo.Retomadas.AutorizadasSemEnvio != 1 {
		t.Fatalf("S4: esperava auto=1 e autorizadas_sem_envio=1, veio %+v", relAtual.Resumo.Retomadas)
	}
	for _, mc := range relAtual.Ciclos {
		if mc.Ref == 145 && (mc.FimTestesAteEntregaS == nil || *mc.FimTestesAteEntregaS != 180) {
			t.Fatalf("esperava u145 FimTestesAteEntregaS=180s, veio %+v", mc)
		}
		if mc.Ref == 146 && mc.FimTestesAteEntregaS != nil {
			t.Fatalf("O5: SHAs divergentes em u146 não devem parear (esperava nil), veio %ds", *mc.FimTestesAteEntregaS)
		}
	}
}
