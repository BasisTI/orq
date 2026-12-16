package central

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestRegressaoR4_O1PapelOmitidoETrocaReservaNoPreEnvio(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r4-o1", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r4-o1", Titulo: "Regressão R4 O1",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}

	// 1. Cria executor 1, vincula w1:p31 (US em exec/implementacao/R1), depois libera executor 1
	// e cria revisor 2 no mesmo pane w1:p31 sem transitar o status da US.
	resExec := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)
	agora = agora.Add(5 * time.Second)
	if _, err := st.LiberarReserva(ctx, &c, PedidoLiberacao{
		ID: resExec.ID, Dono: c.Nome, Geracao: resExec.Geracao, Motivo: "fim_exec",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: agora.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	resRev, err := st.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &u, Classe: ClasseRevisor, Papel: "revisao",
		Dono: c.Nome, ChaveIdempotente: "resv-rev-r4", Worktree: "/tmp/wt-r4",
		TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenovarReserva(ctx, &c, PedidoRenovacao{
		ID: resRev.ID, Dono: c.Nome, Geracao: resRev.Geracao, PaneID: ponteiro("w1:p31"),
	}); err != nil {
		t.Fatal(err)
	}

	// O1 R4: omitir --papel DEVE derivar papel do despacho (implementacao) e falhar contra reserva revisor!
	rSemPapel, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-sem-papel", Rodada: 1, PaneID: ponteiro("w1:p31"), StatusPane: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rSemPapel.Autorizada || !strings.HasPrefix(rSemPapel.Impedimento, "papel_divergente_reserva") {
		t.Fatalf("O1 R4: omitir --papel com US em exec e reserva revisor deveria falhar, veio %+v", rSemPapel)
	}

	// 2. Troca de reserva/geração entre autorização e pré-envio (caso troca de var.log):
	agora = agora.Add(5 * time.Second)
	if _, err := st.LiberarReserva(ctx, &c, PedidoLiberacao{
		ID: resRev.ID, Dono: c.Nome, Geracao: resRev.Geracao, Motivo: "limpar_rev",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: agora.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	res1, err := st.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &u, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: c.Nome, ChaveIdempotente: "resv-exec-orig", Worktree: "/tmp/wt-r4",
		TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenovarReserva(ctx, &c, PedidoRenovacao{
		ID: res1.ID, Dono: c.Nome, Geracao: res1.Geracao, PaneID: ponteiro("w1:p31"),
		StatusUS: ponteiro("exec"), Papel: ponteiro("implementacao"), Rodada: ponteiro(1),
	}); err != nil {
		t.Fatal(err)
	}
	rOrig, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-orig", Rodada: 1, ReservaID: ponteiro(res1.ID), Geracao: ponteiro(res1.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done",
	})
	if err != nil || !rOrig.Autorizada {
		t.Fatalf("esperava autorizar na res1, err=%v res=%+v", err, rOrig)
	}
	// Libera res1 e cria res2 (mesmo pane, nova geração).
	agora = agora.Add(5 * time.Second)
	if _, err := st.LiberarReserva(ctx, &c, PedidoLiberacao{
		ID: res1.ID, Dono: c.Nome, Geracao: res1.Geracao, Motivo: "troca",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: agora.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	res2, err := st.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &u, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: c.Nome, ChaveIdempotente: "resv-exec-nova", Worktree: "/tmp/wt-r4",
		TTLMS: int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenovarReserva(ctx, &c, PedidoRenovacao{
		ID: res2.ID, Dono: c.Nome, Geracao: res2.Geracao, PaneID: ponteiro("w1:p31"),
	}); err != nil {
		t.Fatal(err)
	}
	// ConfirmarPreEnvio passando res2/geracao2 (ou omitindo) DEVE falhar porque a tentativa estava congelada em res1!
	preComRes2, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-orig", Rodada: 1, ReservaID: ponteiro(res2.ID), Geracao: ponteiro(res2.Geracao),
		PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || preComRes2.Autorizada {
		t.Fatalf("O1 R4: pré-envio com reserva trocada deveria falhar, err=%v res=%+v", err, preComRes2)
	}
	preSemRes, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o1-orig", Rodada: 1, PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || preSemRes.Autorizada || preSemRes.Impedimento != "reserva_encerrada" {
		t.Fatalf("O1 R4: pré-envio sem --reserva após liberação de res1 deveria falhar com reserva_encerrada, err=%v res=%+v", err, preSemRes)
	}
}

func TestRegressaoR4_O7TransicaoExclusivaEmEnvioCorridaEPerdaGravacao(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 22, 10, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r4-o7", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r4-o7", Titulo: "Regressão R4 O7",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)

	// 1. Corrida: tentativa 1 autorizada -> reconciliada antes do envio -> ConfirmarPreEnvio e AtualizarRetomada(enviada) devem FALHAR!
	r1, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr1", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 1,
	})
	if err != nil || !r1.Autorizada {
		t.Fatalf("esperava autorizar o7-corr1, err=%v res=%+v", err, r1)
	}
	// Processo 2 reconcilia autorizada antes de entrar em em_envio e abre o7-corr2.
	r2, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr2", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 1, ReconciliarAnterior: true,
	})
	if err != nil || !r2.Autorizada {
		t.Fatalf("esperava reconciliar autorizada e abrir o7-corr2, err=%v res=%+v", err, r2)
	}
	// Processo 1 tenta assumir em_envio de o7-corr1 -> FALHA!
	pre1, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr1", Rodada: 1, ConfirmarPreEnvio: true,
	})
	if err != nil || pre1.Autorizada {
		t.Fatalf("O7 R4: o7-corr1 já impedida não pode assumir em_envio, err=%v res=%+v", err, pre1)
	}
	// Processo 1 tenta atualização tardia para enviada -> ERRO retomada_ja_encerrada!
	_, errTardia := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: "o7-corr1", Status: StatusRetomadaEnviada})
	var oe *output.Error
	if !errors.As(errTardia, &oe) || oe.Code != "retomada_ja_encerrada" {
		t.Fatalf("O7 R4: atualização tardia em tentativa impedida deveria retornar retomada_ja_encerrada, veio %v", errTardia)
	}

	// 2. Processo 2 assume transição exclusiva autorizada -> em_envio (simula perda de gravação após envio!).
	pre2, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr2", Rodada: 1, ConfirmarPreEnvio: true,
	})
	if err != nil || !pre2.Autorizada || pre2.Retomada == nil || pre2.Retomada.Status != StatusRetomadaEmEnvio {
		t.Fatalf("O7 R4: esperava status em_envio após ConfirmarPreEnvio, err=%v res=%+v", err, pre2)
	}
	// Processo 3 tenta --reconciliar-anterior com Herdr done sem filhos -> BLOQUEADO (envio possível sem confirmação)!
	r3, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr3", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2, ReconciliarAnterior: true,
	})
	if err != nil || r3.Autorizada || r3.Acao != "reconciliacao_pendente" {
		t.Fatalf("O7 R4: em_envio não pode ser reconciliado só por Herdr ocioso, err=%v res=%+v", err, r3)
	}
	// Com decisão humana respondida (--decisao-humana), permite reconciliar em_envio e abrir nova tentativa (se limite permitir).
	pDec, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Confirmar nova tentativa após envio sem confirmação de o7-corr2", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	pRef, _ := refs.ParsePend(pDec.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pRef, Resposta{Texto: "Autorizado reenviar", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	r4, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o7-corr4", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2,
		ReconciliarAnterior: true, DecisaoHumana: ponteiro(pDec.Chave),
	})
	if err != nil || !r4.Autorizada {
		t.Fatalf("O7 R4: com decisão humana respondida deveria reconciliar e autorizar, err=%v res=%+v", err, r4)
	}
}

func TestRegressaoR4_O8ReleituraAposIncertaEConcluida(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 22, 20, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r4-o8", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r4-o8", Titulo: "Regressão R4 O8",
		US: []refs.US{{Projeto: "orq", Ref: 145}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	resv := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)

	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o8-prim", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done",
	}); err != nil {
		t.Fatal(err)
	}
	prePrim, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o8-prim", Rodada: 1, ReservaID: ponteiro(resv.ID), Geracao: ponteiro(resv.Geracao),
		PaneID: ponteiro("w1:p31"), ConfirmarPreEnvio: true,
	})
	if err != nil || !prePrim.Autorizada {
		t.Fatalf("prePrim falhou: err=%v res=%+v", err, prePrim)
	}
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{
		Chave: "o8-prim", Status: StatusRetomadaIncerta, TokenEnvio: prePrim.Retomada.TokenEnvio, Impedimento: ponteiro("envio_incerto:nao_confirmado"),
	}); err != nil {
		t.Fatal(err)
	}
	// 1ª leitura de relatório válido: encerra a trava incerta mantendo incertas=1, evitadas=0.
	if _, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o8-rel-1", Rodada: 1, RelatorioValido: true,
	}); err != nil {
		t.Fatal(err)
	}
	// 2ª leitura com OUTRA chave do mesmo arquivo: NÃO pode inserir evitada_relatorio!
	res2, err := st.SolicitarRetomada(ctx, &c, u, PedidoRetomada{
		Chave: "o8-rel-2", Rodada: 1, RelatorioValido: true,
	})
	if err != nil || res2.Acao != "relatorio_ja_disponivel" || !res2.JaExiste {
		t.Fatalf("O8 R4: releitura deveria ser no-op idempotente, err=%v res=%+v", err, res2)
	}
	rel, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rel.Resumo.Retomadas.Incertas != 1 || rel.Resumo.Retomadas.EvitadasPorRelatorio != 0 || rel.Resumo.Retomadas.Automaticas != 0 {
		t.Fatalf("O8 R4: esperava Incertas=1, Evitadas=0, Automaticas=0 após releitura, veio %+v", rel.Resumo.Retomadas)
	}
	lista, err := st.ListarRetomadas(ctx, &c, FiltroRetomadas{OndaID: o.ID})
	if err != nil || len(lista) != 1 {
		t.Fatalf("O8 R4: esperava exatamente 1 linha em retomada_tentativa, veio %d (%v)", len(lista), err)
	}
}

func TestRegressaoR4_O2RespostaCruzadaP1VsP10EO9HistoricoEpisodios(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 22, 30, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r4-o2", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r4-o2", Titulo: "Regressão R4 O2 e O9",
		US: []refs.US{{Projeto: "orq", Ref: 143}}, Ate: "mr-pronta", Ordem: "livre",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/76"

	// 1. Duas PRs com mesma classe 'alfa' (orq#76 e skills#76): resposta P1 de orq#76 NÃO resolve skills#76!
	var escOrq1 string
	for r := 1; r <= 3; r++ {
		agora = agora.Add(2 * time.Minute)
		res, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: prOrq, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "orq-v" + string(rune('0'+r)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Avaliacao.DecisaoUnica != nil {
			escOrq1 = res.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	if escOrq1 == "" {
		t.Fatalf("esperava escalada_codigo para orq#76")
	}
	pOrq, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Recorrência da classe alfa na PR orq#76 ("+escOrq1+")", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(10 * time.Minute)
	pOrqRef, _ := refs.ParsePend(pOrq.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pOrqRef, Resposta{Texto: "Sim, autorizo redesenhar para orq#76", Por: "chat"}); err != nil {
		t.Fatal(err)
	}

	// Abre escalada da mesma classe 'alfa' em skills#76.
	for r := 1; r <= 3; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: prSkills, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "sk-v" + string(rune('0'+r)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Tentar usar P1 (de orq#76) para resolver skills#76 -> DEVE RECUSAR!
	_, errCruz := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: prSkills, ClasseCausa: "alfa", PendenciaChave: ponteiro(pOrq.Chave), Resolver: true,
	})
	var oe *output.Error
	if !errors.As(errCruz, &oe) || oe.Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("O2 R4: P1 de orq#76 não pode resolver skills#76, veio %v", errCruz)
	}
	// P1 continua disponível e resolve corretamente orq#76!
	dec1, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "alfa", PendenciaChave: ponteiro(pOrq.Chave), Resolver: true,
	})
	if err != nil || dec1.Status != StatusDecisaoClasseResolvida || dec1.Sequencia != 1 {
		t.Fatalf("O2 R4: P1 deveria resolver orq#76 episódio 1, err=%v dec=%+v", err, dec1)
	}

	// 2. O9: R4–R6 abrem NOVO episódio (sequencia=2) preservando histórico e tempo_ate_decisao_s do episódio 1!
	var escOrq2 string
	for r := 4; r <= 6; r++ {
		agora = agora.Add(5 * time.Minute)
		res, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: prOrq, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "orq-v" + string(rune('0'+r)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Avaliacao.DecisaoUnica != nil {
			escOrq2 = res.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	if escOrq2 == "" || escOrq2 == escOrq1 {
		t.Fatalf("O9/S5 R4: episódio 2 deve ter escalada_codigo distinto (%q vs %q)", escOrq2, escOrq1)
	}
	// Antes de P2: tempo_ate_decisao_s do episódio 1 NÃO pode virar null!
	mAntesP2, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	achouOrq := false
	for _, cl := range mAntesP2.PorClasse {
		if strings.EqualFold(cl.PRURL, prOrq) && cl.ClasseCausa == "alfa" {
			achouOrq = true
			if cl.TempoAteDecisaoS == nil || *cl.TempoAteDecisaoS <= 0 || cl.DecisoesDesenho != 1 || cl.EscaladasClasse != 2 {
				t.Fatalf("O9 R4: antes de P2 esperava TempoAteDecisaoS>0, DecisoesDesenho=1, EscaladasClasse=2, veio %+v", cl)
			}
		}
	}
	if !achouOrq {
		t.Fatalf("O9 R4: classe alfa de orq#76 não encontrada em métricas")
	}

	// Abre P2 (e mais pendências até P10 para testar P1 vs P10 também!) e resolve episódio 2.
	pOrq2, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Recorrência da classe alfa na PR orq#76 ("+escOrq2+")", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(12 * time.Minute)
	pOrq2Ref, _ := refs.ParsePend(pOrq2.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, pOrq2Ref, Resposta{Texto: "Sim, autorizo redesenhar episodio 2", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	dec2, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "alfa", PendenciaChave: ponteiro(pOrq2.Chave), Resolver: true,
	})
	if err != nil || dec2.Sequencia != 2 || dec2.Status != StatusDecisaoClasseResolvida {
		t.Fatalf("O9 R4: esperava episódio 2 resolvido, err=%v dec=%+v", err, dec2)
	}
	mPosP2, err := st.ConsultarMetricas(ctx, &c, FiltroMetricas{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, cl := range mPosP2.PorClasse {
		if cl.PRURL == prOrq && cl.ClasseCausa == "alfa" {
			if cl.DecisoesDesenho != 2 || cl.TempoAteDecisaoS == nil {
				t.Fatalf("O9 R4: após P2 esperava DecisoesDesenho=2 e TempoAteDecisaoS!=nil, veio %+v", cl)
			}
		}
	}

	// 3. O2 P1 vs P10: escala beta primeiro (3 ocorrências), depois cria pendências até P10 (beta);
	// resolver beta com P10 NÃO pode colidir com P1 (já usada) nem com outra pendência cujo número seja prefixo!
	for r := 1; r <= 3; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: prOrq, ClasseCausa: "beta", Severidade: "bloqueante", Variante: "b" + string(rune('0'+r)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 7; i++ {
		if _, err := st.AbrirPendencia(ctx, &c, u, "duvida", "filler", "w1:p31"); err != nil {
			t.Fatal(err)
		}
	}
	escBeta1 := gerarCodigoEscalada(u.Projeto, u.Ref, 1, prOrq, "beta", 1)
	p10, err := st.AbrirPendencia(ctx, &c, u, "decisao", "Redesenhar beta em "+prOrq+" ("+escBeta1+")", "w1:p31")
	if err != nil {
		t.Fatal(err)
	}
	p10Ref, _ := refs.ParsePend(p10.Chave)
	if _, err := st.ResponderPendencia(ctx, &c, p10Ref, Resposta{Texto: "ok beta", Por: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: prOrq, ClasseCausa: "beta", PendenciaChave: ponteiro(p10.Chave), Resolver: true,
	}); err != nil {
		t.Fatalf("O2 R4 (P10): esperava resolver beta com %s, veio %v", p10.Chave, err)
	}
}

func TestRegressaoR4_O3MesmaRodadaReplayEHistoricoImutavel(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 15, 22, 40, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-r4-o3", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, c, NovaOnda{
		Nome: "onda-r4-o3", Titulo: "Regressão R4 O3",
		US: []refs.US{{Projeto: "orq", Ref: 143}}, Ate: "mr-pronta", Ordem: "livre",
	}); err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 143}
	pr := "https://github.com/BasisTI/orq/pull/78"

	// Caso mesmarodada: R2 aprova aaaaaaa -> atualiza para bbbbbbb -> replay de aaaaaaa!
	ap1, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 2, PRURL: pr, SHA: "aaaaaaa"})
	if err != nil || ap1.SHA != "aaaaaaa" || ap1.Versao != 1 {
		t.Fatalf("esperava aaaaaaa v1, err=%v ap=%+v", err, ap1)
	}
	ap2, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 2, PRURL: pr, SHA: "bbbbbbb"})
	if err != nil || ap2.SHA != "bbbbbbb" || ap2.Versao != 2 {
		t.Fatalf("esperava bbbbbbb v2, err=%v ap=%+v", err, ap2)
	}
	apRep, err := st.AprovarPR(ctx, &c, u, AprovacaoPR{Rodada: 2, PRURL: pr, SHA: "aaaaaaa"})
	if err != nil || apRep.SHA != "bbbbbbb" || apRep.Versao != 2 {
		t.Fatalf("O3 R4: replay de aaaaaaa na mesma rodada NÃO pode sobrescrever bbbbbbb v2, err=%v ap=%+v", err, apRep)
	}
	// Achado R3 no último HEAD aprovado bbbbbbb DEVE ser recusado!
	_, errReabrir := st.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 3, PRURL: pr, ClasseCausa: "alfa", Severidade: "bloqueante", Variante: "v3", SHA: ponteiro("bbbbbbb"),
	})
	var oe *output.Error
	if !errors.As(errReabrir, &oe) || oe.Code != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("O3 R4: esperava recusa %s para bbbbbbb após replay, veio %v", CodigoPRJaAprovadaMesmoSHA, errReabrir)
	}
}
