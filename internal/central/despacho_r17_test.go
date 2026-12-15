package central_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// R17: a reconciliação da US em RenovarReserva (com --status) e em AtualizarStatus identificado usa
// a autoria efetiva da tentativa e a mesma resolução de identidade (declarado -> decisão do mesmo
// produtor no ciclo/rodada da tentativa -> conferência com pane -> nulo), sem depender de o
// identificador do pane mudar.

// TestAchadosR17RenovarPreservaEsforcoDaDecisao reproduz o S1 da revisão R16 e cruza:
// aprovação e devolução diretas, reenvio ou omissão do contrato na renovação, esforço presente ou
// ausente, rodada explícita ou omitida, mesmo pane ou pane novo, e renovação sem --status.
func TestAchadosR17RenovarPreservaEsforcoDaDecisao(t *testing.T) {
	ctx := context.Background()
	todas := []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"}

	casos := []struct {
		nome         string
		resultado    string // aprovada | devolvida
		paneR2       string // w1:p32 (novo) | w1:p31 (reutilizado)
		esfDecisao   string // "high" | ""
		reenviaContr bool
		comRodada    bool
	}{
		{"aprovada_pane_novo_high_com_contrato_com_rodada", "aprovada", r15PaneP32, "high", true, true},
		{"aprovada_pane_novo_high_sem_contrato_com_rodada", "aprovada", r15PaneP32, "high", false, true},
		{"aprovada_pane_novo_high_com_contrato_sem_rodada", "aprovada", r15PaneP32, "high", true, false},
		{"aprovada_mesmo_pane_high_com_contrato_com_rodada", "aprovada", r15PaneP31, "high", true, true},
		{"devolvida_pane_novo_high_com_contrato_com_rodada", "devolvida", r15PaneP32, "high", true, true},
		{"devolvida_pane_novo_high_sem_contrato_com_rodada", "devolvida", r15PaneP32, "high", false, true},
		{"devolvida_mesmo_pane_high_sem_contrato_com_rodada", "devolvida", r15PaneP31, "high", false, true},
		{"aprovada_pane_novo_sem_esforco_nao_herda_r1", "aprovada", r15PaneP32, "", true, true},
		{"devolvida_mesmo_pane_sem_esforco_nao_herda_r1", "devolvida", r15PaneP31, "", true, true},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			a := r15NovoAmbiente(t)
			// R1 em P31 com GPT medium/medium (única origem de "medium"), devolvida e liberada.
			res1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r17-s1-r1"})
			if err != nil {
				t.Fatalf("reservar R1: %v", err)
			}
			c1 := r15Contrato(a.ondaID, a.u, 1, r15SHA1, r15ModGPTM, "medium")
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res1.ID, Geracao: res1.Geracao, PaneID: r15Ptr(r15PaneP31), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: r15PaneP31, Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}}); err != nil {
				t.Fatalf("renovar R1: %v", err)
			}
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Rodada: r15Ptr(1), SHA: r15Ptr(r15SHA1), CausaRetorno: r15Ptr("ci"), Modelo: r15Ptr(r15ModGPTM), Esforco: r15Ptr("medium"), ReservaID: &res1.ID, Geracao: &res1.Geracao}); err != nil {
				t.Fatalf("devolver R1: %v", err)
			}
			a.avancar(2 * time.Second)
			if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida", PaneVerificado: &central.PaneVerificado{PaneID: r15PaneP31, Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao}}); err != nil {
				t.Fatalf("liberar R1: %v", err)
			}

			// R2 (2/2): contrato e observação sem esforço; primeira renovação SEM --status vincula e confere.
			res2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r17-s1-r2"})
			if err != nil {
				t.Fatalf("reservar R2: %v", err)
			}
			c2 := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, "")
			obs2 := central.IdentidadeObservada{PaneID: tc.paneR2, Harness: "codex", Modelo: r15ModGPTH}
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(tc.paneR2), Contrato: &c2, Observado: &obs2}); err != nil {
				t.Fatalf("renovar R2 sem status: %v", err)
			}

			// Decisão direta de 2/2 (aprovada ou devolvida), com ou sem esforço.
			nr := central.NovaRevisao{Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(tc.paneR2), SHA: r15Ptr(r15SHA2), Resultado: tc.resultado, Esforco: nilSeVazio(tc.esfDecisao), Achados: &central.AchadosRevisao{}}
			if tc.resultado == "devolvida" {
				nr.Achados = &central.AchadosRevisao{Menor: 1}
				nr.CausaRetorno = r15Ptr("codigo")
			}
			if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, nr); err != nil {
				t.Fatalf("revisao direta: %v", err)
			}

			// Renovação sem --status (heartbeat) não altera a US nem o esforço gravado.
			antesHB := r15Estado(t, a)
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(tc.paneR2)}); err != nil {
				t.Fatalf("heartbeat sem status: %v", err)
			}
			r15Iguais(t, "heartbeat sem status", antesHB, r15Estado(t, a), "us", "revisao_rodada")

			// Renovação com --status rev (com ou sem contrato/observação e com ou sem rodada).
			ultimo := r15UltimoEvento(t, a)
			ped := central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(tc.paneR2), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao")}
			if tc.comRodada {
				ped.Rodada = r15Ptr(2)
			}
			if tc.reenviaContr {
				ped.Contrato = &c2
				ped.Observado = &obs2
			}
			if _, err := a.st.RenovarReserva(ctx, &a.coord, ped); err != nil {
				t.Fatalf("renovar com status: %v", err)
			}

			// Verifica US, snapshot, diário, rodada e PorModelo.
			esfEsp := nilSeVazio(tc.esfDecisao)
			got, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got.ModeloRevisor) != r15ModGPTH || r15Str(got.EsforcoRevisor) != r15Str(esfEsp) ||
				r15Str(got.Modelo) != r15ModGPTH || r15Str(got.Esforco) != r15Str(esfEsp) {
				t.Fatalf("US após renovar com status: revisor=(%s,%s) genérico=(%s,%s), esperava (%s,%s)",
					r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15Str(got.Modelo), r15Str(got.Esforco), r15ModGPTH, r15Str(esfEsp))
			}
			snap, _ := a.st.Snapshot(ctx, false)
			uSnap := snap.Coordenadores[0].Ondas[0].US[0]
			if r15Str(uSnap.ModeloRevisor) != r15ModGPTH || r15Str(uSnap.EsforcoRevisor) != r15Str(esfEsp) ||
				r15Str(uSnap.Modelo) != r15ModGPTH || r15Str(uSnap.Esforco) != r15Str(esfEsp) {
				t.Fatalf("Snapshot após renovar: revisor=(%s,%s) genérico=(%s,%s), esperava (%s,%s)",
					r15Str(uSnap.ModeloRevisor), r15Str(uSnap.EsforcoRevisor), r15Str(uSnap.Modelo), r15Str(uSnap.Esforco), r15ModGPTH, r15Str(esfEsp))
			}
			for _, ev := range r15NovosEventos(t, a, ultimo) {
				if ev.tipo != "us.status" {
					continue
				}
				if tc.esfDecisao != "" {
					if v, ok := ev.detalhe["esforco_revisor"]; ok && v == nil {
						t.Fatalf("diário apagou esforco_revisor: %v", ev.detalhe)
					}
					if v, ok := ev.detalhe["esforco"]; ok && v == nil {
						t.Fatalf("diário apagou esforco: %v", ev.detalhe)
					}
				}
			}
			met, err := a.st.ConsultarMetricas(ctx, &a.coord, central.FiltroMetricas{US: &a.u, Modelo: r15ModGPTH})
			if err != nil || len(met.Revisoes) != 1 || len(met.PorModelo) != 1 ||
				r15Str(met.Revisoes[0].Esforco) != r15Str(esfEsp) || r15Str(met.PorModelo[0].Esforco) != r15Str(esfEsp) {
				t.Fatalf("métricas divergiram: rev=%+v pm=%+v err=%v", met.Revisoes, met.PorModelo, err)
			}

			// Repetir a renovação com status mantém tudo coerente (não apaga esforço nem altera rodada).
			antesRep := r15Estado(t, a)
			if _, err := a.st.RenovarReserva(ctx, &a.coord, ped); err != nil {
				t.Fatalf("repetir renovar: %v", err)
			}
			r15Iguais(t, "repetir renovar", antesRep, r15Estado(t, a), "revisao_rodada")
			got2, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got2.EsforcoRevisor) != r15Str(esfEsp) || r15Str(got2.Esforco) != r15Str(esfEsp) {
				t.Fatalf("repetição apagou esforço: rev=%s gen=%s", r15Str(got2.EsforcoRevisor), r15Str(got2.Esforco))
			}
			_ = todas
		})
	}
}

// TestAchadosR17TrocaDeProdutorMesmoPane reproduz o S2 da revisão R16 nos três papéis (revisor,
// executor e planejamento), cruzando pane reutilizado, pane novo e pane indicado administrativamente
// antes de renovar, tanto via RenovarReserva(--status) quanto via AtualizarStatus identificado sem
// campos de modelo/esforço, além de divergência real de pane.
func TestAchadosR17TrocaDeProdutorMesmoPane(t *testing.T) {
	ctx := context.Background()

	// 1. Revisor: R1 (GPT medium/medium em P31) -> R2 (GPT high sem esforço) em P31 reutilizado,
	//    P32 novo e P32 já posto administrativamente na US antes de renovar.
	for _, modo := range []string{"mesmo_pane_p31", "pane_novo_p32", "p32_admin_antes"} {
		t.Run("revisor/"+modo, func(t *testing.T) {
			a := r15NovoAmbiente(t)
			// Executor inicial Gemini/medium deve ser preservado em todos os modos.
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Pane: r15Ptr(r15PaneP1), Modelo: r15Ptr(r15ModGem), Esforco: r15Ptr("medium")}); err != nil {
				t.Fatalf("exec inicial: %v", err)
			}
			res1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r17-s2-r1"})
			if err != nil {
				t.Fatalf("reservar R1: %v", err)
			}
			c1 := r15Contrato(a.ondaID, a.u, 1, r15SHA1, r15ModGPTM, "medium")
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res1.ID, Geracao: res1.Geracao, PaneID: r15Ptr(r15PaneP31), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: r15PaneP31, Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}}); err != nil {
				t.Fatalf("renovar R1: %v", err)
			}
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Rodada: r15Ptr(1), SHA: r15Ptr(r15SHA1), CausaRetorno: r15Ptr("ci"), Modelo: r15Ptr(r15ModGPTM), Esforco: r15Ptr("medium"), ReservaID: &res1.ID, Geracao: &res1.Geracao}); err != nil {
				t.Fatalf("devolver R1: %v", err)
			}
			a.avancar(2 * time.Second)
			if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida", PaneVerificado: &central.PaneVerificado{PaneID: r15PaneP31, Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao}}); err != nil {
				t.Fatalf("liberar R1: %v", err)
			}
			paneR2 := r15PaneP32
			switch modo {
			case "mesmo_pane_p31":
				paneR2 = r15PaneP31
			case "p32_admin_antes":
				if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Pane: r15Ptr(r15PaneP32)}); err != nil {
					t.Fatalf("pane admin: %v", err)
				}
			}
			res2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r17-s2-r2"})
			if err != nil {
				t.Fatalf("reservar R2: %v", err)
			}
			c2 := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, "")
			obs2 := central.IdentidadeObservada{PaneID: paneR2, Harness: "codex", Modelo: r15ModGPTH}
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(paneR2), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(2), Contrato: &c2, Observado: &obs2}); err != nil {
				t.Fatalf("renovar R2: %v", err)
			}
			got, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got.PaneID) != paneR2 || r15Str(got.Modelo) != r15ModGPTH || got.Esforco != nil ||
				r15Str(got.ModeloRevisor) != r15ModGPTH || got.EsforcoRevisor != nil {
				t.Fatalf("revisor R2 (%s): US exibiu genérico=(%s,%s) revisor=(%s,%s); esperava (%s,<nil>)",
					modo, r15Str(got.Modelo), r15Str(got.Esforco), r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15ModGPTH)
			}
			if r15Str(got.ModeloExecutor) != r15ModGem || r15Str(got.EsforcoExecutor) != "medium" {
				t.Fatalf("executor deveria permanecer (%s,medium), veio (%s,%s)", r15ModGem, r15Str(got.ModeloExecutor), r15Str(got.EsforcoExecutor))
			}
			// Status identificado seguinte sem modelo/esforço no mesmo pane deve ser inerte.
			antes := r15Estado(t, a)
			if _, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "rev", Rodada: r15Ptr(2), ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(paneR2)}); err != nil || alt {
				t.Fatalf("status identificado repetido: alt=%v err=%v", alt, err)
			}
			r15Iguais(t, "status repetido inerte", antes, r15Estado(t, a), "us", "reserva", "despacho_controle", "revisao_rodada", "evento")
		})
	}

	// 2. Executor: e1 (Claude/high em P10) -> e2 (Gemini sem esforço em P10 reutilizado), via renovar
	//    e também via conferir + status identificado sem modelo/esforço.
	for _, via := range []string{"renovar_com_status", "conferir_e_status_sem_campos"} {
		t.Run("executor_mesmo_pane/"+via, func(t *testing.T) {
			a := r15NovoAmbiente(t)
			contratoPapel := func(papel string, rod int, harness, modelo, esforco, familia string) central.ContratoDespacho {
				c := contratoImplementacaoValido()
				c.Onda, c.US, c.Papel, c.Rodada = fmt.Sprint(a.ondaID), a.u.Chave(), papel, rod
				c.Escolhido = &central.ModeloContrato{Alias: papel + "-padrao", Harness: harness, Modelo: modelo, Esforco: esforco, Familia: familia}
				return c
			}
			e1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "r17-e1"})
			if err != nil {
				t.Fatalf("reservar e1: %v", err)
			}
			c1 := contratoPapel("implementacao", 1, "claude", r15ModClaud, "high", "claude")
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e1.ID, Geracao: e1.Geracao, PaneID: r15Ptr("w1:p10"), StatusUS: r15Ptr("exec"), Papel: r15Ptr("implementacao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: "w1:p10", Harness: "claude", Modelo: r15ModClaud, Esforco: "high"}}); err != nil {
				t.Fatalf("renovar e1: %v", err)
			}
			a.avancar(2 * time.Second)
			if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: e1.ID, Geracao: e1.Geracao, Motivo: "falhou", PaneVerificado: &central.PaneVerificado{PaneID: "w1:p10", Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: e1.Geracao}}); err != nil {
				t.Fatalf("liberar e1: %v", err)
			}
			e2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "r17-e2"})
			if err != nil {
				t.Fatalf("reservar e2: %v", err)
			}
			c2 := contratoPapel("implementacao", 2, "agy", r15ModGem, "", "gemini")
			obs2 := central.IdentidadeObservada{PaneID: "w1:p10", Harness: "agy", Modelo: r15ModGem}
			if via == "renovar_com_status" {
				if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e2.ID, Geracao: e2.Geracao, PaneID: r15Ptr("w1:p10"), StatusUS: r15Ptr("exec"), Papel: r15Ptr("implementacao"), Rodada: r15Ptr(2), Contrato: &c2, Observado: &obs2}); err != nil {
					t.Fatalf("renovar e2: %v", err)
				}
			} else {
				if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e2.ID, Geracao: e2.Geracao, PaneID: r15Ptr("w1:p10"), Contrato: &c2, Observado: &obs2}); err != nil {
					t.Fatalf("renovar e2 sem status: %v", err)
				}
				if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), ReservaID: &e2.ID, Geracao: &e2.Geracao, Pane: r15Ptr("w1:p10")}); err != nil {
					t.Fatalf("status e2 sem campos: %v", err)
				}
			}
			got, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got.ModeloExecutor) != r15ModGem || got.EsforcoExecutor != nil || r15Str(got.Modelo) != r15ModGem || got.Esforco != nil {
				t.Fatalf("e2 em P10 reutilizado herdou e1: executor=(%s,%s) genérico=(%s,%s)", r15Str(got.ModeloExecutor), r15Str(got.EsforcoExecutor), r15Str(got.Modelo), r15Str(got.Esforco))
			}
		})
	}

	// 3. Planejamento no mesmo pane P10: atualiza só o par genérico e preserva executor Claude/high.
	t.Run("planejamento_mesmo_pane_preserva_executor", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		contratoPapel := func(papel string, rod int, harness, modelo, esforco, familia string) central.ContratoDespacho {
			c := contratoImplementacaoValido()
			c.Onda, c.US, c.Papel, c.Rodada = fmt.Sprint(a.ondaID), a.u.Chave(), papel, rod
			c.Escolhido = &central.ModeloContrato{Alias: papel + "-padrao", Harness: harness, Modelo: modelo, Esforco: esforco, Familia: familia}
			return c
		}
		e1, _ := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "r17-pe1"})
		c1 := contratoPapel("implementacao", 1, "claude", r15ModClaud, "high", "claude")
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e1.ID, Geracao: e1.Geracao, PaneID: r15Ptr("w1:p10"), StatusUS: r15Ptr("exec"), Papel: r15Ptr("implementacao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: "w1:p10", Harness: "claude", Modelo: r15ModClaud, Esforco: "high"}}); err != nil {
			t.Fatalf("renovar e1: %v", err)
		}
		a.avancar(2 * time.Second)
		if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: e1.ID, Geracao: e1.Geracao, Motivo: "falhou", PaneVerificado: &central.PaneVerificado{PaneID: "w1:p10", Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: e1.Geracao}}); err != nil {
			t.Fatalf("liberar e1: %v", err)
		}
		p2, _ := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "planejamento", ChaveIdempotente: "r17-pp2"})
		c2 := contratoPapel("planejamento", 1, "agy", r15ModGem, "", "gemini")
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: p2.ID, Geracao: p2.Geracao, PaneID: r15Ptr("w1:p10"), StatusUS: r15Ptr("plan"), Papel: r15Ptr("planejamento"), Rodada: r15Ptr(1), Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: "w1:p10", Harness: "agy", Modelo: r15ModGem}}); err != nil {
			t.Fatalf("renovar p2: %v", err)
		}
		got, _ := a.st.LerUS(ctx, a.u)
		if r15Str(got.Modelo) != r15ModGem || got.Esforco != nil {
			t.Fatalf("planejamento em P10 deveria atualizar genérico para (%s,<nil>), veio (%s,%s)", r15ModGem, r15Str(got.Modelo), r15Str(got.Esforco))
		}
		if r15Str(got.ModeloExecutor) != r15ModClaud || r15Str(got.EsforcoExecutor) != "high" {
			t.Fatalf("planejamento em P10 sobrescreveu executor: (%s,%s)", r15Str(got.ModeloExecutor), r15Str(got.EsforcoExecutor))
		}
	})

	// 4. Divergência real: renovar com pane diferente do conferido continua recusando com divergencia_modelo
	//    sem alterar US nem apagar decisão existente.
	t.Run("divergencia_real_pane_em_renovar", func(t *testing.T) {
		a, _, res2 := r16Preparar(t, "pane_conf", "high")
		antes := r15Estado(t, a)
		_, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(r15PaneP31), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(2)})
		if err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("esperava divergencia_modelo, veio %v", err)
		}
		r15Iguais(t, "divergencia real", antes, r15Estado(t, a), "us", "revisao_rodada")
	})
}

// TestAchadosR17BordasEAutoriaEfetiva cobre casos adicionais de cruzamento:
//   - status identificado sem campos no mesmo pane preserva esforço da decisão do mesmo produtor;
//   - decisão pendente contradita pela conferência posterior é recusada também em RenovarReserva(--status)
//     sem alterar a US nem gravar divergência espúria.
func TestAchadosR17BordasEAutoriaEfetiva(t *testing.T) {
	ctx := context.Background()

	t.Run("status_identificado_sem_campos_mesmo_pane_preserva_esforco", func(t *testing.T) {
		a, _, res2 := r16Preparar(t, "renovar_r2", "")
		if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32), SHA: r15Ptr(r15SHA2), Resultado: "aprovada", Esforco: r15Ptr("high"), Achados: &central.AchadosRevisao{}}); err != nil {
			t.Fatalf("aprovação direta: %v", err)
		}
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "done", Rodada: r15Ptr(2), ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32)}); err != nil {
			t.Fatalf("done identificado sem campos: %v", err)
		}
		got, _ := a.st.LerUS(ctx, a.u)
		if r15Str(got.ModeloRevisor) != r15ModGPTH || r15Str(got.EsforcoRevisor) != "high" || r15Str(got.Modelo) != r15ModGPTH || r15Str(got.Esforco) != "high" {
			t.Fatalf("done identificado sem campos perdeu esforço da decisão: rev=(%s,%s) gen=(%s,%s)", r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15Str(got.Modelo), r15Str(got.Esforco))
		}
	})

	t.Run("renovar_com_status_recusa_decisao_pendente_contradita", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r17-borda-p"})
		if err != nil {
			t.Fatalf("reservar: %v", err)
		}
		c := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, "high")
		if _, err := a.st.RegistrarDespacho(ctx, &a.coord, res.ID, c, central.AlvoDespacho{}); err != nil {
			t.Fatalf("validar: %v", err)
		}
		if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: r15Ptr(r15SHA2), Resultado: "devolvida", Modelo: r15Ptr(r15ModClaud), Esforco: r15Ptr("low"), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo")}); err != nil {
			t.Fatalf("devolvida pendente: %v", err)
		}
		if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res.ID, c, central.IdentidadeObservada{PaneID: r15PaneP32, Harness: "codex", Modelo: r15ModGPTH, Esforco: "high"}); err != nil {
			t.Fatalf("conferir: %v", err)
		}
		antes := r15Estado(t, a)
		_, err = a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res.ID, Geracao: res.Geracao, PaneID: r15Ptr(r15PaneP32), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(2)})
		if err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("esperava divergencia_modelo na decisão contradita, veio %v", err)
		}
		r15Iguais(t, "renovar recusado", antes, r15Estado(t, a), "us", "despacho_controle", "revisao_rodada", "evento")
	})
}
