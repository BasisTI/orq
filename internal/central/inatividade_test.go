package central_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestPatamaresInatividadeDoAmbiente(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == central.VarInatividadePatamares {
				return v
			}
			return ""
		}
	}

	ps, off, err := central.PatamaresInatividadeDoAmbiente(env(""))
	if err != nil || off || len(ps) != 2 || ps[0].Duracao != time.Hour || ps[1].Duracao != 2*time.Hour {
		t.Fatalf("padrão inesperado: ps=%+v off=%v err=%v", ps, off, err)
	}

	for _, v := range []string{"off", "OFF", "0", "desligado"} {
		ps, off, err := central.PatamaresInatividadeDoAmbiente(env(v))
		if err != nil || !off || len(ps) != 0 {
			t.Fatalf("%q deveria desligar: ps=%+v off=%v err=%v", v, ps, off, err)
		}
	}

	ps, off, err = central.PatamaresInatividadeDoAmbiente(env("30m, 1h, 3h"))
	if err != nil || off || len(ps) != 3 || ps[0].Rotulo != "30m" || ps[2].Duracao != 3*time.Hour {
		t.Fatalf("customizado inesperado: ps=%+v off=%v err=%v", ps, off, err)
	}

	for _, invalido := range []string{"-5m", "1h,1h", "2h,1h", "abc", "1h,,2h", "0s"} {
		if _, _, err := central.PatamaresInatividadeDoAmbiente(env(invalido)); err == nil {
			t.Fatalf("esperava erro para %q", invalido)
		}
	}
}

func abrirLoja(t *testing.T) *central.Store {
	t.Helper()
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestOndaPausaERetomada(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana Souza")
	if err != nil {
		t.Fatal(err)
	}
	gerente, err := st.GarantirUsuario(ctx, "ger", "Gerente")
	if err != nil {
		t.Fatal(err)
	}
	gerente.Gerente = true
	ctxAna := central.ComUsuario(ctx, ana)
	ctxGer := central.ComUsuario(ctx, gerente)

	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda pausa",
		US:     []refs.US{{Projeto: "orq", Ref: 194}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Gerente em onda alheia não pode pausar (exige operarOnda).
	if _, err := st.PausarOnda(ctxGer, "c1", onda.ID, "teste"); output.AsError(err).Code != "somente_comunicacao" {
		t.Fatalf("gerente pausando onda alheia: got %v", err)
	}

	// Motivo longo (>200 chars) é recusado.
	if _, err := st.PausarOnda(ctxAna, "c1", onda.ID, strings.Repeat("a", 201)); output.AsError(err).Code != "uso" {
		t.Fatalf("motivo longo deveria falhar com uso, got %v", err)
	}

	// Retomar onda não pausada retorna onda_nao_pausada.
	if _, err := st.RetomarOnda(ctxAna, "c1", onda.ID); output.AsError(err).Code != "onda_nao_pausada" {
		t.Fatalf("esperava onda_nao_pausada, got %v", err)
	}

	// Pausar com motivo.
	agora = agora.Add(10 * time.Minute)
	pausada, err := st.PausarOnda(ctxAna, "c1", onda.ID, "janela de deploy")
	if err != nil {
		t.Fatal(err)
	}
	if pausada.PausadaEm == nil || pausada.PausaMotivo == nil || *pausada.PausaMotivo != "janela de deploy" {
		t.Fatalf("onda não pausada corretamente: %+v", pausada)
	}
	if pausada.Inatividade == nil || pausada.Inatividade.Estado != central.InatividadePausada {
		t.Fatalf("inatividade esperada pausada, got %+v", pausada.Inatividade)
	}

	// Pausar novamente retorna onda_pausada.
	if _, err := st.PausarOnda(ctxAna, "c1", onda.ID, ""); output.AsError(err).Code != "onda_pausada" {
		t.Fatalf("esperava onda_pausada, got %v", err)
	}

	// Passam 3 horas com onda pausada: AvaliarInatividade não gera alerta.
	agora = agora.Add(3 * time.Hour)
	if err := st.AvaliarInatividade(ctxAna, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, err := st.VerOnda(ctxAna, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadePausada {
		t.Fatalf("onda pausada não deveria ficar parada: %+v", v.Inatividade)
	}

	// Retomada manual reinicia o relógio de inatividade.
	retomada, err := st.RetomarOnda(ctxAna, "c1", onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retomada.PausadaEm != nil || retomada.UltimaAtividadeEm == nil || *retomada.UltimaAtividadeEm != agora.Format(time.RFC3339) {
		t.Fatalf("retomada manual não limpou pausa / reiniciou relógio: %+v", retomada)
	}
	if retomada.Inatividade == nil || retomada.Inatividade.Estado != central.InatividadeAtiva {
		t.Fatalf("após retomada esperava ativa, got %+v", retomada.Inatividade)
	}

	// Pausa novamente e testa sinal passivo (mr.estado) NÃO despausando, mas evento operacional despausando.
	mrURL := "https://github.com/BasisTI/orq/pull/999"
	if _, _, err := st.AdicionarMR(ctxAna, &coord, refs.US{Projeto: "orq", Ref: 194}, mrURL); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(5 * time.Minute)
	if _, err := st.PausarOnda(ctxAna, "c1", onda.ID, "pausa 2"); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(5 * time.Minute)
	if err := st.GravarMR(ctxAna, mrURL, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	v, err = st.VerOnda(ctxAna, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.PausadaEm == nil {
		t.Fatalf("mr.estado não deveria despausar onda pausada manualmente")
	}

	// Evento operacional (us.status) despausa automaticamente e grava onda.retomar (automatica: true).
	agora = agora.Add(5 * time.Minute)
	if _, _, err := st.AtualizarStatus(ctxAna, &coord, refs.US{Projeto: "orq", Ref: 194}, central.MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	v, err = st.VerOnda(ctxAna, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.PausadaEm != nil {
		t.Fatalf("us.status deveria retomar onda pausada automaticamente")
	}
	evs, err := st.Diario(ctxAna, nil, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	achouAuto := false
	for _, ev := range evs {
		if ev.Tipo == "onda.retomar" && strings.Contains(string(ev.Detalhe), `"automatica":true`) && strings.Contains(string(ev.Detalhe), `"gatilho":"us.status"`) {
			achouAuto = true
		}
	}
	if !achouAuto {
		t.Fatalf("esperava evento onda.retomar automático com gatilho us.status no diário")
	}

	// Encerrar onda e confirmar conflito onda_encerrada ao tentar pausar.
	if _, err := st.EncerrarOnda(ctxAna, "c1", onda.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PausarOnda(ctxAna, "c1", onda.ID, ""); output.AsError(err).Code != "onda_encerrada" {
		t.Fatalf("esperava onda_encerrada, got %v", err)
	}
}

func TestInatividadePatamaresESupressoes(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda inativa",
		US:     []refs.US{{Projeto: "orq", Ref: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 59 min: ainda ativa.
	agora = agora.Add(59 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ := st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadeAtiva {
		t.Fatalf("59m deveria estar ativa, got %+v", v.Inatividade)
	}

	// 1h05: cruza patamar 1 (1h), grava 1 alerta e enfileira aviso ao coordenador.
	agora = agora.Add(6 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	// Segunda avaliação no mesmo patamar não repete alerta.
	agora = agora.Add(10 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadeParada || v.Inatividade.PatamarIndice != 1 || v.Inatividade.AvisoCoordEstado != central.AvisoCoordPendente {
		t.Fatalf("1h15 estado inesperado: %+v", v.Inatividade)
	}
	ultAntes := *v.UltimaAtividadeEm

	// Confirmar aviso ao coordenador NÃO altera ultima_atividade_em nem reseta ciclo.
	pends, err := st.AvisosInatividadePendentes(ctx)
	if err != nil || len(pends) != 1 {
		t.Fatalf("esperava 1 aviso pendente, got %d err=%v", len(pends), err)
	}
	if err := st.ConfirmarAvisoInatividade(ctx, onda.ID, pends[0].Chave); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if *v.UltimaAtividadeEm != ultAntes || v.Inatividade.AvisoCoordEstado != central.AvisoCoordEnviado {
		t.Fatalf("confirmar aviso alterou ultima_atividade_em ou estado: ult=%s antes=%s inat=%+v", *v.UltimaAtividadeEm, ultAntes, v.Inatividade)
	}

	// 2h10: cruza patamar 2 (2h), mantém aviso_coord_estado == enviado (não enfileira novo prompt!).
	agora = agora.Add(time.Hour)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if v.Inatividade.PatamarIndice != 2 || v.Inatividade.AvisoCoordEstado != central.AvisoCoordEnviado {
		t.Fatalf("2h15 esperava patamar 2 com aviso enviado, got %+v", v.Inatividade)
	}
	pends, _ = st.AvisosInatividadePendentes(ctx)
	if len(pends) != 0 {
		t.Fatalf("patamar 2 não deve gerar novo aviso ao coordenador, got %d", len(pends))
	}

	// Verifica contagem exata de alertas no diário (2: p1 e p2).
	evs, _ := st.Diario(ctx, nil, central.FiltroDiario{OndaID: onda.ID})
	alertas := 0
	for _, ev := range evs {
		if ev.Tipo == "inatividade.alerta" {
			alertas++
		}
	}
	if alertas != 2 {
		t.Fatalf("esperava 2 eventos inatividade.alerta, got %d", alertas)
	}

	// Nova atividade resolve inatividade e reinicia o relógio.
	agora = agora.Add(5 * time.Minute)
	if _, _, err := st.AtualizarStatus(ctx, &coord, refs.US{Projeto: "orq", Ref: 10}, central.MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if v.Inatividade.Estado != central.InatividadeAtiva {
		t.Fatalf("após atividade esperava ativa, got %+v", v.Inatividade)
	}

	// Supressão por espera humana: pendência aberta sem resposta.
	if _, err := st.AbrirPendencia(ctx, &coord, refs.US{Projeto: "orq", Ref: 10}, "decisao", "qual opção?", "p1"); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(2 * time.Hour)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if v.Inatividade.Estado != central.InatividadeSuprimida || v.Inatividade.Motivo == nil || *v.Inatividade.Motivo != central.MotivoInatividadeEsperaHumana {
		t.Fatalf("pendência sem resposta deveria suprimir por espera_humana, got %+v", v.Inatividade)
	}
}

func TestVigilanciaOndaPausada(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda vigilancia",
		US:     []refs.US{{Projeto: "orq", Ref: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PausarOnda(ctx, "c1", onda.ID, "pausada para teste"); err != nil {
		t.Fatal(err)
	}
	diags, err := st.ConsultarVigilancia(ctx, onda.ID, nil)
	if err != nil || len(diags) != 1 {
		t.Fatalf("ConsultarVigilancia: len=%d err=%v", len(diags), err)
	}
	if diags[0].Situacao != "espera_legitima" || diags[0].Motivo != "onda_pausada" {
		t.Fatalf("vigilância em onda pausada esperava espera_legitima/onda_pausada, got %s/%s", diags[0].Situacao, diags[0].Motivo)
	}
}

func TestRegressaoR1RecorteEscritaGerente(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ger, err := st.GarantirUsuario(ctx, "ger", "Gerente")
	if err != nil {
		t.Fatal(err)
	}
	ger.Gerente = true
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "maq-ana", Hostname: "host-ana"})
	ctxGer := central.ComMaquina(central.ComUsuario(ctx, ger), central.MaquinaLocal{Chave: "maq-ger", Hostname: "host-ger"})

	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxGer); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-ana", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda da Ana",
		US:     []refs.US{{Projeto: "orq", Ref: 301}},
	})
	if err != nil {
		t.Fatal(err)
	}

	agora = agora.Add(65 * time.Minute)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxGer); err != nil {
		t.Fatal(err)
	}

	// Gerente avalia em lote: NÃO pode alterar diário nem fila da onda da Ana.
	if err := st.AvaliarInatividade(ctxGer, 0); err != nil {
		t.Fatal(err)
	}
	pendsAna, err := st.AvisosInatividadePendentes(ctxAna)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendsAna) != 0 {
		t.Fatalf("gerente avaliando lote não deveria enfileirar aviso para onda da Ana: %+v", pendsAna)
	}
	evs, err := st.Diario(ctxAna, nil, central.FiltroDiario{OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Tipo == "inatividade.alerta" {
			t.Fatalf("gerente avaliando lote não deveria gravar inatividade.alerta na onda da Ana")
		}
	}

	// Avaliação interna sem usuário (orq servidor) continua avaliando globalmente.
	if err := st.AvaliarInatividade(ctx, 0); err != nil {
		t.Fatal(err)
	}
	pendsAna, err = st.AvisosInatividadePendentes(ctxAna)
	if err != nil || len(pendsAna) != 1 {
		t.Fatalf("avaliação global interna deveria enfileirar 1 aviso para Ana, got %d err=%v", len(pendsAna), err)
	}
}

func TestRegressaoR1DuplicacaoAposOffline(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "maq-ana", Hostname: "host-ana"})
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda offline",
		US:     []refs.US{{Projeto: "orq", Ref: 302}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1h05 online: dispara p1 e confirma envio ao coordenador.
	agora = agora.Add(65 * time.Minute)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.AvaliarInatividade(ctxAna, 0); err != nil {
		t.Fatal(err)
	}
	pends, err := st.AvisosInatividadePendentes(ctxAna)
	if err != nil || len(pends) != 1 {
		t.Fatalf("esperava 1 pendente em p1, got %d err=%v", len(pends), err)
	}
	if err := st.ConfirmarAvisoInatividade(ctxAna, onda.ID, pends[0].Chave); err != nil {
		t.Fatal(err)
	}

	// Queda breve de heartbeat (2 min > OfflinePadrao 1 min): máquina fica offline.
	agora = agora.Add(2 * time.Minute)
	if err := st.AvaliarInatividade(ctx, 0); err != nil {
		t.Fatal(err)
	}
	vOff, _ := st.VerOnda(ctxAna, onda.ID)
	if vOff.Inatividade == nil || vOff.Inatividade.Estado != central.InatividadeSuprimida {
		t.Fatalf("máquina offline deveria suprimir no snapshot, got %+v", vOff.Inatividade)
	}

	// Volta online sem nova atividade: NÃO pode recriar p1 na fila nem repetir alerta.
	agora = agora.Add(10 * time.Second)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.AvaliarInatividade(ctxAna, 0); err != nil {
		t.Fatal(err)
	}
	pends, err = st.AvisosInatividadePendentes(ctxAna)
	if err != nil || len(pends) != 0 {
		t.Fatalf("retorno online sem atividade não pode duplicar aviso p1 na fila: %+v err=%v", pends, err)
	}
	vOn, _ := st.VerOnda(ctxAna, onda.ID)
	if vOn.Inatividade == nil || vOn.Inatividade.Estado != central.InatividadeParada || vOn.Inatividade.AvisoCoordEstado != central.AvisoCoordEnviado {
		t.Fatalf("retorno online deveria manter parada com aviso_coord_estado=enviado, got %+v", vOn.Inatividade)
	}
}

func TestRegressaoR1FilaComAlertasDesligados(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda off",
		US:     []refs.US{{Projeto: "orq", Ref: 303}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(65 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	if pends, err := st.AvisosInatividadePendentes(ctx); err != nil || len(pends) != 1 {
		t.Fatalf("antes de off esperava 1 pendente, got %d err=%v", len(pends), err)
	}

	// Reconfigura com ORQ_INATIVIDADE_PATAMARES=off.
	st.InatividadeDesligada = true
	st.InatividadePatamares = nil
	pends, err := st.AvisosInatividadePendentes(ctx)
	if err != nil || len(pends) != 0 {
		t.Fatalf("com inatividade desligada esperava fila vazia, got %+v err=%v", pends, err)
	}
	v, _ := st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadeAtiva {
		t.Fatalf("com inatividade desligada não deveria expor parada, got %+v", v.Inatividade)
	}
}

func TestRegressaoR1SaltoDePatamarP2(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda salto p2",
		US:     []refs.US{{Projeto: "orq", Ref: 304}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Primeira avaliação já após 2h05: nasce em p2 e NÃO agenda prompt ao coordenador (D6).
	agora = agora.Add(125 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	pends, err := st.AvisosInatividadePendentes(ctx)
	if err != nil || len(pends) != 0 {
		t.Fatalf("entrada direta em p2 não deve agendar prompt na fila: %+v err=%v", pends, err)
	}
	v, _ := st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.PatamarIndice != 2 || v.Inatividade.AvisoCoordEstado != central.AvisoCoordNaoAplicavel {
		t.Fatalf("entrada direta em p2 deveria ficar patamar=2 e aviso=nao_aplicavel, got %+v", v.Inatividade)
	}

	// Caso complementar: p1 já pendente que sobe para p2 preserva retentativas de p1.
	coord2, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c2", Pane: "p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda2, err := st.CriarOnda(ctx, coord2, central.NovaOnda{
		Titulo: "Onda p1 depois p2",
		US:     []refs.US{{Projeto: "orq", Ref: 305}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(65 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda2.ID); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(60 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda2.ID); err != nil {
		t.Fatal(err)
	}
	pends, err = st.AvisosInatividadePendentes(ctx)
	if err != nil || len(pends) != 1 || pends[0].OndaID != onda2.ID {
		t.Fatalf("p1 previamente pendente deveria seguir na fila ao subir para p2: %+v err=%v", pends, err)
	}
}

func TestRegressaoR1SupressaoMRDesconhecida(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda mr-pronta sem estado",
		Ate:    "mr-pronta",
		US:     []refs.US{{Projeto: "orq", Ref: 306}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/orq/pull/306"
	if _, _, err := st.AdicionarMR(ctx, &coord, refs.US{Projeto: "orq", Ref: 306}, mrURL); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, refs.US{Projeto: "orq", Ref: 306}, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}

	// Após 70 min sem estado da MR conhecido: deve ficar parada (não suprimida).
	agora = agora.Add(70 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ := st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadeParada {
		t.Fatalf("MR sem estado conhecido não deve suprimir como espera_humana, got %+v", v.Inatividade)
	}

	// Quando a forja confirma estado "pronta" aguardando revisão/merge humano, aí suprime.
	if err := st.GravarMR(ctx, mrURL, central.ValorMR{Estado: "pronta"}, nil); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(70 * time.Minute)
	if err := st.AvaliarInatividade(ctx, onda.ID); err != nil {
		t.Fatal(err)
	}
	v, _ = st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.Estado != central.InatividadeSuprimida || v.Inatividade.Motivo == nil || *v.Inatividade.Motivo != central.MotivoInatividadeEsperaHumana {
		t.Fatalf("MR pronta em --ate mr-pronta deveria suprimir por espera_humana, got %+v", v.Inatividade)
	}
}

func TestRegressaoR1EncerramentoLimpaPausa(t *testing.T) {
	ctx := context.Background()
	st := abrirLoja(t)
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	// 1. Encerramento manual.
	onda1, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda manual",
		US:     []refs.US{{Projeto: "orq", Ref: 307}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PausarOnda(ctx, "c1", onda1.ID, "pausa manual"); err != nil {
		t.Fatal(err)
	}
	enc1, err := st.EncerrarOnda(ctx, "c1", onda1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if enc1.PausadaEm != nil || enc1.PausaMotivo != nil || enc1.PausadaPor != nil {
		t.Fatalf("EncerrarOnda deveria limpar campos de pausa: %+v", enc1)
	}

	// 2. Encerramento automático (EncerrarOndaSePronta).
	onda2, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda auto",
		Ate:    "plano",
		US:     []refs.US{{Projeto: "orq", Ref: 308}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &coord, refs.US{Projeto: "orq", Ref: 308}, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PausarOnda(ctx, "c1", onda2.ID, "pausa auto"); err != nil {
		t.Fatal(err)
	}
	fechou, err := st.EncerrarOndaSePronta(ctx, "c1", onda2.ID)
	if err != nil || !fechou {
		t.Fatalf("EncerrarOndaSePronta: fechou=%v err=%v", fechou, err)
	}
	enc2, err := st.VerOnda(ctx, onda2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if enc2.PausadaEm != nil || enc2.PausaMotivo != nil || enc2.PausadaPor != nil {
		t.Fatalf("EncerrarOndaSePronta deveria limpar campos de pausa: %+v", enc2)
	}
}
