package central_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func abrirBancoDespachoFluxo(t *testing.T) *central.Store {
	t.Helper()
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func prepararOndaDespachoFluxo(t *testing.T, st *central.Store, ate string) (central.Coordenador, central.Onda, refs.US) {
	t.Helper()
	ctx := context.Background()
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 148}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome:   "eficiencia-148",
		Titulo: "Onda 148",
		Ate:    ate,
		US:     []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	return coord, onda, u
}

func TestPlanoDespachoSomenteLeituraEAutoridade(t *testing.T) {
	st := abrirBancoDespachoFluxo(t)
	ctx := context.Background()
	coord, onda, u := prepararOndaDespachoFluxo(t, st, "plano")

	diarioAntes, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatalf("Diario antes: %v", err)
	}

	// Escopo "plano" não autoriza "implementacao" (C1.2).
	pl, err := st.PlanejarDespacho(ctx, &coord, u, central.PedidoPlanoDespacho{
		OndaID:         onda.ID,
		Rodada:         1,
		Papel:          "implementacao",
		Tentativa:      1,
		EscopoContrato: "mr-pronta",
		ExigePrevia:    true,
		PreviaAprovada: false,
	})
	if err != nil {
		t.Fatalf("PlanejarDespacho: %v", err)
	}
	if !pl.SomenteLeitura {
		t.Fatalf("esperava somente_leitura=true")
	}
	if pl.Elegivel {
		t.Fatalf("esperava elegivel=false quando onda=plano e previa não consolidada")
	}
	if pl.EscopoEfetivo != "plano" {
		t.Fatalf("escopo efetivo = %q, esperava menor escopo 'plano'", pl.EscopoEfetivo)
	}
	var temAut, temPrev bool
	for _, b := range pl.Bloqueios {
		if b.Codigo == central.CodigoAutorizacaoInsuf {
			temAut = true
		}
		if b.Codigo == "previa_nao_consolidada" {
			temPrev = true
		}
	}
	if !temAut || !temPrev {
		t.Fatalf("esperava bloqueios de autorização e prévia, veio %+v", pl.Bloqueios)
	}

	// Leitura pura não grava nenhum evento no diário (C1.1).
	diarioDepois, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatalf("Diario depois: %v", err)
	}
	if len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("plano alterou o diário: antes=%d depois=%d", len(diarioAntes), len(diarioDepois))
	}
}

func TestDespachoIdempotenciaFencingEnvioEProtecaoRPCsAntigas(t *testing.T) {
	st := abrirBancoDespachoFluxo(t)
	ctx := context.Background()
	coord, onda, u := prepararOndaDespachoFluxo(t, st, "mr-pronta")

	// Reserva ativa + controle conferido (#144, B1/B2).
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           onda.ID,
		US:               &u,
		Classe:           central.ClasseExecutor,
		Papel:            "implementacao",
		Dono:             coord.Nome,
		ChaveIdempotente: "res-148-r1-exec",
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	contratoExec := central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:         "selecionado",
		Onda:           "1",
		Projeto:        u.Projeto,
		US:             u.Chave(),
		Papel:          "implementacao",
		Rodada:         1,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"implementacao-padrao"},
			ModoAutonomo:       true,
		},
		Escolhido: &central.ModeloContrato{
			Harness: "agy",
			Modelo:  "gemini-4-neon-medium",
			Familia: "gemini",
		},
		BloqueiaApenasDespachoAfetado: true,
	}
	ctrl, err := st.RegistrarDespacho(ctx, &coord, res.ID, contratoExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
	if err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, contratoExec, central.IdentidadeObservada{PaneID: "wA:p9R", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini"}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}

	// B2: ciclo divergente (ciclo 2 em US ainda no ciclo 1) é recusado!
	cicloErrado := 2
	if _, err := st.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
		Ciclo: &cicloErrado, Rodada: 1, Papel: "implementacao", Tentativa: 1,
		TitularExecucao: "coord-148:pid1", ReservaID: res.ID, ReservaGeracao: res.Geracao,
		DespachoControleID: &ctrl.ID, EscopoContrato: "mr-pronta",
	}); err == nil || !strings.Contains(err.Error(), "ciclo") {
		t.Fatalf("esperava recusa de ciclo divergente, veio: %v", err)
	}

	// Inicia despacho.
	ped := central.PedidoIniciarDespacho{
		Rodada:             1,
		Papel:              "implementacao",
		Tentativa:          1,
		TitularExecucao:    "coord-148:pid1",
		ReservaID:          res.ID,
		ReservaGeracao:     res.Geracao,
		DespachoControleID: &ctrl.ID,
		EscopoContrato:     "mr-pronta",
		PoliticaHash:       "abc123",
		PacoteHash:         "pkg1",
		ModeloEsperado:     "gemini-4-neon-medium",
		FamiliaEsperada:    "gemini",
	}
	r1, err := st.IniciarDespachoExecucao(ctx, &coord, u, ped)
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao: %v", err)
	}
	if r1.Reaproveitada {
		t.Fatalf("primeira chamada não deve ser reaproveitada")
	}

	// Avança para pronto_para_envio antes de reivindicar envio (B1: envio de reservado é recusado!).
	if _, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
		ID: r1.Execucao.ID, TitularExecucao: "coord-148:pid1", ReservaGeracao: res.Geracao,
		PaneID: "wA:p9R", AgenteNome: "tg-148_executor", SessaoID: "sess-a",
	}); err == nil {
		t.Fatalf("esperava recusa de envio a partir de reservado (sem pronto_para_envio)")
	}
	if _, err := st.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: r1.Execucao.ID, TitularExecucao: "coord-148:pid1", ReservaGeracao: res.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err != nil {
		t.Fatalf("AtualizarDespachoExecucao(pronto_para_envio): %v", err)
	}

	// A espera não cancela trabalho em curso, mas veda novo despacho e envio.
	espera, err := st.RegistrarEsperaTecnica(ctx, &coord, u, central.PedidoEspera{
		OndaID: onda.ID, Ciclo: 1, Chave: "incidente", ConducaoTecnica: central.ConducaoTecnica{
			Motivo: "CI", Responsavel: coord.Nome, ProximaAcao: "verificar", Condicao: "ambiente restaurado"}})
	if err != nil {
		t.Fatal(err)
	}
	novo := ped
	novo.Tentativa++
	if _, err := st.IniciarDespachoExecucao(ctx, &coord, u, novo); err == nil || !strings.Contains(err.Error(), "impedimento_tecnico") {
		t.Fatalf("novo despacho: %v", err)
	}
	if _, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
		ID: r1.Execucao.ID, TitularExecucao: ped.TitularExecucao, ReservaGeracao: res.Geracao, PaneID: "wA:p9R", AgenteNome: "tg-148_executor", SessaoID: "sess-a",
	}); err == nil || !strings.Contains(err.Error(), "impedimento_tecnico") {
		t.Fatalf("envio: %v", err)
	}
	// Replay idêntico -> reaproveitado.
	r2, err := st.IniciarDespachoExecucao(ctx, &coord, u, ped)
	if err != nil {
		t.Fatalf("replay IniciarDespachoExecucao: %v", err)
	}
	if !r2.Reaproveitada || r2.Execucao.ID != r1.Execucao.ID {
		t.Fatalf("esperava reaproveitamento da execução #%d, veio %+v", r1.Execucao.ID, r2)
	}

	// Mesma chave com pacote divergente -> conflito!
	pedDiv := ped
	pedDiv.PacoteHash = "pkg2-divergente"
	if _, err := st.IniciarDespachoExecucao(ctx, &coord, u, pedDiv); err == nil || !strings.Contains(err.Error(), "divergente") {
		t.Fatalf("esperava conflito de chave idempotente divergente, veio: %v", err)
	}

	if _, err := st.ResolverEsperaTecnica(ctx, &coord, u, central.PedidoEspera{OndaID: onda.ID, Ciclo: 1, ID: espera.ID, Revisao: espera.Revisao, Chave: "retomar", Evidencia: "CI voltou"}); err != nil {
		t.Fatal(err)
	}
	// Exclusividade de efeito local e recusa de transferência em estado incerto (C2.1).
	efKey := "aba:0:wA:1"
	lk1, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: efKey, Titular: "coord-148:pid1", DespachoID: &r1.Execucao.ID, TTLSegundos: 60,
	})
	if err != nil || lk1.Estado != central.EfeitoEmAndamento {
		t.Fatalf("ReivindicarEfeitoDespacho: %+v err=%v", lk1, err)
	}
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: efKey, Titular: "coord-148:pid2", DespachoID: &r1.Execucao.ID, TTLSegundos: 60,
	}); err == nil {
		t.Fatalf("esperava recusa para segundo titular enquanto efeito em andamento")
	}
	// Marca incerto -> segundo titular sem reconciliação é recusado!
	if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: efKey, Titular: "coord-148:pid1", Estado: central.EfeitoIncerto,
	}); err != nil {
		t.Fatalf("ConcluirEfeitoDespacho(incerto): %v", err)
	}
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: efKey, Titular: "coord-148:pid2", DespachoID: &r1.Execucao.ID,
	}); err == nil {
		t.Fatalf("esperava recusa de transferência de efeito incerto sem reconciliação")
	}

	// Reivindicar envio gera token exclusivo só para o vencedor (C2.2).
	env, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
		ID:              r1.Execucao.ID,
		TitularExecucao: "coord-148:pid1",
		ReservaGeracao:  res.Geracao,
		PaneID:          "wA:p9R",
		AgenteNome:      "tg-148_executor",
		SessaoID:        "sess-a",
	})
	if err != nil || env.TokenEnvio == "" {
		t.Fatalf("ReivindicarEnvioDespacho: %+v err=%v", env, err)
	}
	// Segunda reivindicação falha (sem duplicar envio).
	if _, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
		ID:              r1.Execucao.ID,
		TitularExecucao: "coord-148:pid1",
		ReservaGeracao:  res.Geracao,
		PaneID:          "wA:p9R",
		AgenteNome:      "tg-148_executor",
		SessaoID:        "sess-a",
	}); err == nil {
		t.Fatalf("esperava recusa de segunda reivindicação de envio")
	}

	// B1: regressão de em_envio -> pronto_para_envio por atualização genérica é PROIBIDA!
	if _, err := st.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: r1.Execucao.ID, TitularExecucao: "coord-148:pid1", ReservaGeracao: res.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err == nil {
		t.Fatalf("esperava recusa de regressão de em_envio para pronto_para_envio")
	}

	// Proteção de RPCs antigas: LiberarReserva é recusada enquanto em_envio/entrega_incerta!
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao,
	}); err == nil || !strings.Contains(err.Error(), "em_envio") {
		t.Fatalf("esperava proteção em LiberarReserva durante em_envio, veio: %v", err)
	}

	// Proteção da rota antiga de retomada: SolicitarRetomada é recusada enquanto despacho inicial está em_envio/entrega_incerta!
	if _, err := st.SolicitarRetomada(ctx, &coord, u, central.PedidoRetomada{
		Chave:  "ret-paralela-1",
		Rodada: 1,
	}); err == nil || !strings.Contains(err.Error(), "em_envio") {
		t.Fatalf("esperava proteção em SolicitarRetomada durante em_envio, veio: %v", err)
	}

	// Marca nao_confirmado -> entrega_incerta; abre decisão vinculada ao despacho (sem gastar retomada #145).
	inc, err := st.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{
		ID:              r1.Execucao.ID,
		TitularExecucao: "coord-148:pid1",
		TokenEnvio:      env.TokenEnvio,
		Resultado:       "nao_confirmado",
		Motivo:          "timeout sem working",
	})
	if err != nil || inc.Estado != central.DespachoEntregaIncerta {
		t.Fatalf("ConfirmarEnvioDespacho(nao_confirmado): %+v err=%v", inc, err)
	}
	pend, err := st.AbrirDecisaoReenvioDespacho(ctx, &coord, u, r1.Execucao.ID)
	if err != nil || pend.Numero != 1 {
		t.Fatalf("AbrirDecisaoReenvioDespacho: %+v err=%v", pend, err)
	}
	// Idempotente ao repetir.
	pend2, err := st.AbrirDecisaoReenvioDespacho(ctx, &coord, u, r1.Execucao.ID)
	if err != nil || pend2.Numero != pend.Numero {
		t.Fatalf("AbrirDecisaoReenvioDespacho idempotente: %+v err=%v", pend2, err)
	}

	// Verifica que o token_envio NUNCA vazou no diário!
	diario, err := st.Diario(ctx, &coord, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatalf("Diario: %v", err)
	}
	for _, ev := range diario {
		if strings.Contains(string(ev.Detalhe), env.TokenEnvio) {
			t.Fatalf("token_envio vazou no diário: %s", string(ev.Detalhe))
		}
	}
}

func TestTransicaoDuasPRsERegistroRevisaoComReservaVigente(t *testing.T) {
	st := abrirBancoDespachoFluxo(t)
	ctx := context.Background()
	coord, onda, u := prepararOndaDespachoFluxo(t, st, "mr-pronta")

	// Cria reserva de revisão ativa + contrato conferido.
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           onda.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		Dono:             coord.Nome,
		ChaveIdempotente: "res-148-r1-rev",
		TTLMS:            int64((5 * time.Minute) / time.Millisecond),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	shaA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	prA := "https://github.com/BasisTI/orq/pull/91"
	prB := "https://github.com/BasisTI/orq/pull/92"
	zeroAch := &central.AchadosRevisao{}
	bloqAch := &central.AchadosRevisao{Bloqueante: 1}
	causa := "codigo"
	mod := "gpt-6.3-astra"
	esf := "medium"
	fam := "gpt"

	// Vincula contrato e confere modelo real na reserva de revisão (#144).
	contratoRev := central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:         "selecionado",
		Onda:           "1",
		Projeto:        u.Projeto,
		US:             u.Chave(),
		Papel:          "revisao",
		Rodada:         1,
		SHA:            shaA,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"revisao-padrao"},
			ModoAutonomo:       true,
		},
		ExecutorFamilias: []string{"gemini"},
		Escolhido: &central.ModeloContrato{
			Harness: "codex",
			Modelo:  mod,
			Esforco: esf,
			Familia: fam,
		},
		BloqueiaApenasDespachoAfetado: true,
	}
	paneRev := "wA:p9T"
	if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao, PaneID: &paneRev}); err != nil {
		t.Fatalf("RenovarReserva: %v", err)
	}
	if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, contratoRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaA}); err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, contratoRev, central.IdentidadeObservada{PaneID: "wA:p9T", Harness: "codex", Modelo: mod, Esforco: esf, Familia: fam}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}

	// PR A: aprovada com revisão gravada atomicamente enquanto reserva ainda vigente (C3.2).
	trA, err := st.IniciarTransicao(ctx, &coord, u, central.PedidoIniciarTransicao{
		Rodada:                  1,
		OrigemEtapa:             "revisao",
		PRURL:                   prA,
		SHA:                     shaA,
		VersaoEntrega:           1,
		ReservaProdutoraID:      &res.ID,
		ReservaProdutoraGeracao: &res.Geracao,
		Veredito:                "aprovada",
		RelatorioHash:           "hash-a",
		TitularExecucao:         "coord-148:pid1",
		RegistrarRevisao: &central.NovaRevisao{
			Rodada:    1,
			Resultado: "aprovada",
			SHA:       &shaA,
			Modelo:    &mod,
			Esforco:   &esf,
			Familia:   &fam,
			Achados:   zeroAch,
			ReservaID: &res.ID,
			Geracao:   &res.Geracao,
		},
	})
	if err != nil {
		t.Fatalf("IniciarTransicao PR A: %v", err)
	}
	if trA.Revisao == nil || trA.Transicao.RevisaoID == nil {
		t.Fatalf("esperava revisão gravada atomicamente na transição A")
	}

	// PR B na mesma US/rodada com RegistrarRevisao preenchido: preservada separadamente sem colidir com PR A (S3).
	trB, err := st.IniciarTransicao(ctx, &coord, u, central.PedidoIniciarTransicao{
		Rodada:                  1,
		OrigemEtapa:             "revisao",
		PRURL:                   prB,
		SHA:                     shaB,
		VersaoEntrega:           1,
		ReservaProdutoraID:      &res.ID,
		ReservaProdutoraGeracao: &res.Geracao,
		Veredito:                "devolvida",
		AchadosJSON:             `{"bloqueante":1,"causa":"` + causa + `"}`,
		RelatorioHash:           "hash-b",
		TitularExecucao:         "coord-148:pid1",
		RegistrarRevisao: &central.NovaRevisao{
			Rodada:       1,
			Resultado:    "devolvida",
			SHA:          &shaB,
			Modelo:       &mod,
			Esforco:      &esf,
			Familia:      &fam,
			Achados:      bloqAch,
			CausaRetorno: &causa,
			ReservaID:    &res.ID,
			Geracao:      &res.Geracao,
		},
	})
	if err != nil {
		t.Fatalf("IniciarTransicao PR B: %v", err)
	}
	if trB.Transicao.ID == trA.Transicao.ID {
		t.Fatalf("PR B não pode sobrescrever PR A")
	}

	lista, err := st.ConsultarTransicaoExecucao(ctx, &coord, central.FiltroTransicaoExecucao{US: &u, Rodada: 1})
	if err != nil || len(lista) != 2 {
		t.Fatalf("esperava 2 transições distintas (PR A e PR B), veio %d (err=%v)", len(lista), err)
	}
}

// TestB2TravaExclusivaMesmoTitularETitularAlheio garante que:
//   - titular alheio não adquire efeito vinculado à execução de outro titular antes do vencimento;
//   - duas aquisições simultâneas (ou repetidas) do MESMO titular sobre efeito em andamento só concedem uma;
//   - somente após concluir/liberar o mesmo titular pode adquirir novamente.
func TestB2TravaExclusivaMesmoTitularETitularAlheio(t *testing.T) {
	st := abrirBancoDespachoFluxo(t)
	ctx := context.Background()
	coord, onda, u := prepararOndaDespachoFluxo(t, st, "mr-pronta")

	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "res-b2-trava", TTLMS: 300000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	r1, err := st.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
		Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "coord-148:pid1",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, EscopoContrato: "mr-pronta",
		PoliticaHash: "sha256:1111", PacoteHash: "pkg1", ModeloEsperado: "gemini-4-neon-medium", FamiliaEsperada: "gemini",
	})
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao: %v", err)
	}

	// 1. Titular alheio tentando adquirir efeito vinculado ao despacho de pid1 antes do vencimento -> RECUSADO!
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: "aba-lock:0:wA:1", Titular: "outro-titular", DespachoID: &r1.Execucao.ID, TTLSegundos: 60,
	}); err == nil || !strings.Contains(err.Error(), "titular_divergente") {
		t.Fatalf("B2: esperava titular_divergente para titular alheio, veio: %v", err)
	}

	// 2. Titular vinculado adquire recursos-lock uma vez; segunda aquisição do MESMO titular -> RECUSADA!
	lk1, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: "recursos-lock:orq/148", Titular: "coord-148:pid1", DespachoID: &r1.Execucao.ID, US: &u, TTLSegundos: 60,
	})
	if err != nil || lk1.Estado != central.EfeitoEmAndamento {
		t.Fatalf("primeira aquisição deveria passar: %+v err=%v", lk1, err)
	}
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: "recursos-lock:orq/148", Titular: "coord-148:pid1", DespachoID: &r1.Execucao.ID, US: &u, TTLSegundos: 60,
	}); err == nil || !strings.Contains(err.Error(), "efeito_em_andamento") {
		t.Fatalf("B2: esperava recusa de segunda aquisição simultânea pelo mesmo titular, veio: %v", err)
	}

	// 3. Após liberar, o titular pode adquirir novamente.
	if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: "recursos-lock:orq/148", Titular: "coord-148:pid1", DespachoID: &r1.Execucao.ID, US: &u, Liberar: true,
	}); err != nil {
		t.Fatalf("ConcluirEfeitoDespacho(Liberar): %v", err)
	}
	if lk2, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: "recursos-lock:orq/148", Titular: "coord-148:pid1", DespachoID: &r1.Execucao.ID, US: &u, TTLSegundos: 60,
	}); err != nil || lk2.Estado != central.EfeitoEmAndamento {
		t.Fatalf("aquisição após liberação deveria passar: %+v err=%v", lk2, err)
	}
}
