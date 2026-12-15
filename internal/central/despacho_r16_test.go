package central_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// R16: a rodada efetiva e a autoria de uma mudança de status são resolvidas uma única vez, antes
// de qualquer efeito (inclusive gravar divergência). Pedido identificado cuja rodada efetiva não é
// a da tentativa é recusado fora de escopo sem escrita; o esforço da decisão do mesmo produtor é
// achado pela rodada da tentativa; e um pane novo sem identidade não herda o modelo do anterior.

// r16Preparar reproduz o preparo comum da revisão R15: R1 devolvida por GPT medium em P31 (reserva
// 1/1) e liberada; R2 (reserva 2/2, contrato GPT high sem esforço) conferida conforme o modo, com a
// US ainda na rodada 1.
//   - "sem_pane": `despacho conferir` sem pane;
//   - "pane_conf": `despacho conferir --pane w1:p32`;
//   - "renovar_r2": `reserva renovar --pane w1:p32 --status rev --rodada 2` (US passa à rodada 2).
func r16Preparar(t *testing.T, modo, esfObs string) (r15Ambiente, central.Reserva, central.Reserva) {
	t.Helper()
	ctx := context.Background()
	a := r15NovoAmbiente(t)
	res1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa1"})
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
	res2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa2"})
	if err != nil {
		t.Fatalf("reservar R2: %v", err)
	}
	c2 := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, "")
	obs := central.IdentidadeObservada{Harness: "codex", Modelo: r15ModGPTH, Esforco: esfObs}
	switch modo {
	case "sem_pane":
		_, err = a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res2.ID, c2, obs)
	case "pane_conf":
		obs.PaneID = r15PaneP32
		_, err = a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res2.ID, c2, obs)
	case "renovar_r2":
		obs.PaneID = r15PaneP32
		_, err = a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(r15PaneP32), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(2), Contrato: &c2, Observado: &obs})
	default:
		t.Fatalf("modo %q", modo)
	}
	if err != nil {
		t.Fatalf("conferir R2 (%s): %v", modo, err)
	}
	return a, res1, res2
}

// r16Entrega monta a mudança de status de cada tipo de entrega da tentativa.
func r16Entrega(tipo string, res central.Reserva, modelo string, rodada *int) central.MudancaStatus {
	m := central.MudancaStatus{ReservaID: r15Ptr(res.ID), Geracao: r15Ptr(res.Geracao), Pane: r15Ptr(r15PaneP32), Modelo: r15Ptr(modelo), Rodada: rodada}
	switch tipo {
	case "exec_combinado":
		m.Status, m.SHA, m.Achados, m.CausaRetorno = "exec", r15Ptr(r15SHA2), &central.AchadosRevisao{Menor: 1}, r15Ptr("codigo")
	case "rev_identificado":
		m.Status = "rev"
	default:
		panic(tipo)
	}
	return m
}

func r16Codigo(err error) string {
	if err == nil {
		return ""
	}
	return output.AsError(err).Code
}

// TestAchadosR16RodadaEfetivaAntesDeQualquerEfeito reproduz o B1 da revisão R15 e cruza rodada
// omitida, antiga e vigente com identidade compatível e incompatível, repetindo a entrega válida
// depois de cada recusa.
func TestAchadosR16RodadaEfetivaAntesDeQualquerEfeito(t *testing.T) {
	ctx := context.Background()
	todas := []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"}
	for _, modo := range []string{"sem_pane", "pane_conf"} {
		for _, tipo := range []string{"exec_combinado", "rev_identificado"} {
			for _, ident := range []string{r15ModGPTH, r15ModClaud} {
				for _, rod := range []string{"omitida", "antiga", "vigente"} {
					nome := fmt.Sprintf("%s/%s/%s/rodada_%s", modo, tipo, ident, rod)
					t.Run(nome, func(t *testing.T) {
						a, _, res2 := r16Preparar(t, modo, "")
						var rodada *int
						switch rod {
						case "antiga":
							rodada = r15Ptr(1)
						case "vigente":
							rodada = r15Ptr(2)
						}
						antes := r15Estado(t, a)
						ultimo := r15UltimoEvento(t, a)
						_, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, r16Entrega(tipo, res2, ident, rodada))
						depois := r15Estado(t, a)
						switch {
						case rod != "vigente":
							// A US está na rodada 1 e a tentativa 2/2 é da rodada 2: pedido fora de escopo,
							// recusado sem escrita alguma, qualquer que seja a identidade declarada.
							if r16Codigo(err) != "contrato_divergente" {
								t.Fatalf("esperava contrato_divergente, veio %v", err)
							}
							r15Iguais(t, "recusa fora de escopo", antes, depois, todas...)
						case ident == r15ModClaud:
							// Rodada vigente e modelo incompatível: divergência real, só controle e evento.
							if r16Codigo(err) != "divergencia_modelo" {
								t.Fatalf("esperava divergencia_modelo, veio %v", err)
							}
							r15Iguais(t, "divergência real", antes, depois, "us", "reserva", "revisao_rodada")
							if evs := r15NovosEventos(t, a, ultimo); len(evs) != 1 || evs[0].tipo != "us.despacho_divergencia" {
								t.Fatalf("esperava só us.despacho_divergencia, veio %+v", evs)
							}
						default:
							if err != nil {
								t.Fatalf("entrega válida recusada: %v", err)
							}
						}
						// A entrega válida, com rodada explícita, vem depois de cada recusa.
						valida := r16Entrega(tipo, res2, r15ModGPTH, r15Ptr(2))
						antesValida := r15Estado(t, a)
						_, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, valida)
						switch {
						case rod == "vigente" && ident == r15ModClaud:
							if r16Codigo(err) != "divergencia_modelo" {
								t.Fatalf("após divergência real a tentativa deveria seguir bloqueada, veio %v", err)
							}
							return
						case rod == "vigente":
							if err != nil || alt {
								t.Fatalf("repetição da entrega válida deveria ser inerte: alt=%v err=%v", alt, err)
							}
							r15Iguais(t, "repetição", antesValida, r15Estado(t, a), todas...)
						default:
							if err != nil || !alt {
								t.Fatalf("a recusa fora de escopo não pode afetar a tentativa vigente: alt=%v err=%v", alt, err)
							}
						}
						got, err := a.st.LerUS(ctx, a.u)
						if err != nil {
							t.Fatalf("LerUS: %v", err)
						}
						if got.Rodada == nil || *got.Rodada != 2 || got.Status != valida.Status {
							t.Fatalf("US deveria estar em %s r2, veio %s r%v", valida.Status, got.Status, got.Rodada)
						}
						if tipo == "exec_combinado" {
							var r2 *central.RevisaoRodada
							for i := range got.Revisoes {
								if got.Revisoes[i].Rodada == 2 {
									r2 = &got.Revisoes[i]
								}
							}
							if r2 == nil || r15Str(r2.Modelo) != r15ModGPTH || r2.ReservaID == nil || *r2.ReservaID != res2.ID {
								t.Fatalf("rodada 2 deveria ser de GPT high pela reserva %d, veio %+v", res2.ID, r2)
							}
						}
					})
				}
			}
		}
	}

	// Outras entregas inválidas seguidas da válida: tentativa antiga, par incompleto, geração errada.
	invalidas := []struct {
		nome   string
		mudar  func(m *central.MudancaStatus, res1 central.Reserva)
		codigo string
	}{
		{"tentativa_antiga_sem_rodada", func(m *central.MudancaStatus, res1 central.Reserva) {
			m.ReservaID, m.Geracao, m.Rodada = r15Ptr(res1.ID), r15Ptr(res1.Geracao), nil
		}, "tentativa_encerrada"},
		{"tentativa_antiga_rodada_vigente", func(m *central.MudancaStatus, res1 central.Reserva) {
			m.ReservaID, m.Geracao = r15Ptr(res1.ID), r15Ptr(res1.Geracao)
		}, "tentativa_encerrada"},
		{"par_incompleto", func(m *central.MudancaStatus, _ central.Reserva) { m.Geracao = nil }, "tentativa_obrigatoria"},
		{"geracao_errada", func(m *central.MudancaStatus, res1 central.Reserva) { m.Geracao = r15Ptr(res1.Geracao) }, "tentativa_encerrada"},
		{"sha_errado", func(m *central.MudancaStatus, _ central.Reserva) { m.SHA = r15Ptr(r15SHA1) }, "contrato_divergente"},
		{"papel_errado", func(m *central.MudancaStatus, _ central.Reserva) { m.Papel = r15Ptr("implementacao") }, "contrato_divergente"},
	}
	for _, modo := range []string{"sem_pane", "pane_conf"} {
		for _, inv := range invalidas {
			t.Run(modo+"/invalida_"+inv.nome, func(t *testing.T) {
				a, res1, res2 := r16Preparar(t, modo, "")
				m := r16Entrega("exec_combinado", res2, r15ModClaud, r15Ptr(2))
				inv.mudar(&m, res1)
				antes := r15Estado(t, a)
				if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m); r16Codigo(err) != inv.codigo {
					t.Fatalf("esperava %s, veio %v", inv.codigo, err)
				}
				r15Iguais(t, inv.nome, antes, r15Estado(t, a), todas...)
				if _, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, r16Entrega("exec_combinado", res2, r15ModGPTH, r15Ptr(2))); err != nil || !alt {
					t.Fatalf("entrega válida depois da inválida: alt=%v err=%v", alt, err)
				}
			})
		}
	}

	// Pares com e sem --rodada quando a rodada omitida não é ambígua (US na rodada da tentativa, ou
	// sem rodada): mesmo estado persistido, mesmo diário, mesma resposta.
	for _, caso := range []struct {
		nome  string
		prep  func(t *testing.T) (r15Ambiente, central.Reserva)
		ident string
	}{
		{"us_na_rodada_da_tentativa_gpt", func(t *testing.T) (r15Ambiente, central.Reserva) {
			a, _, r := r16Preparar(t, "renovar_r2", "")
			return a, r
		}, r15ModGPTH},
		{"us_na_rodada_da_tentativa_claude", func(t *testing.T) (r15Ambiente, central.Reserva) {
			a, _, r := r16Preparar(t, "renovar_r2", "")
			return a, r
		}, r15ModClaud},
		{"us_sem_rodada_gpt", r16PrepararSemRodada, r15ModGPTH},
		{"us_sem_rodada_claude", r16PrepararSemRodada, r15ModClaud},
	} {
		for _, tipo := range []string{"exec_combinado", "rev_identificado"} {
			t.Run("par/"+caso.nome+"/"+tipo, func(t *testing.T) {
				aOmit, rOmit := caso.prep(t)
				aExpl, rExpl := caso.prep(t)
				_, _, errOmit := aOmit.st.AtualizarStatus(ctx, &aOmit.coord, aOmit.u, r16Entrega(tipo, rOmit, caso.ident, nil))
				_, _, errExpl := aExpl.st.AtualizarStatus(ctx, &aExpl.coord, aExpl.u, r16Entrega(tipo, rExpl, caso.ident, r15Ptr(2)))
				if r16Codigo(errOmit) != r16Codigo(errExpl) {
					t.Fatalf("omitida=%v explícita=%v", errOmit, errExpl)
				}
				r15Iguais(t, "par omitida/explícita", r15Estado(t, aExpl), r15Estado(t, aOmit), todas...)
			})
		}
	}
}

// r16PrepararSemRodada: US nova, sem rodada, com a tentativa 1/1 de revisão da rodada 2 conferida
// com pane (sem renovar a US): a rodada omitida só pode ser a da tentativa.
func r16PrepararSemRodada(t *testing.T) (r15Ambiente, central.Reserva) {
	t.Helper()
	ctx := context.Background()
	a := r15NovoAmbiente(t)
	res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa-nr"})
	if err != nil {
		t.Fatalf("reservar: %v", err)
	}
	if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res.ID, r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, ""), central.IdentidadeObservada{PaneID: r15PaneP32, Harness: "codex", Modelo: r15ModGPTH}); err != nil {
		t.Fatalf("conferir: %v", err)
	}
	return a, res
}

// TestAchadosR16EsforcoDaDecisaoPelaRodadaDaTentativa reproduz o S1 da revisão R15.
func TestAchadosR16EsforcoDaDecisaoPelaRodadaDaTentativa(t *testing.T) {
	ctx := context.Background()
	todas := []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"}

	t.Run("revisor_de_r2_status_sem_rodada_com_us_em_r1", func(t *testing.T) {
		for _, rod := range []string{"omitida", "explicita"} {
			t.Run(rod, func(t *testing.T) {
				a, _, res2 := r16Preparar(t, "sem_pane", "")
				if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, SHA: r15Ptr(r15SHA2), Resultado: "devolvida", Modelo: r15Ptr(r15ModGPTH), Esforco: r15Ptr("high"), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo")}); err != nil {
					t.Fatalf("devolvida direta: %v", err)
				}
				m := central.MudancaStatus{Status: "rev", ReservaID: &res2.ID, Geracao: &res2.Geracao, Modelo: r15Ptr(r15ModGPTH)}
				if rod == "explicita" {
					m.Rodada = r15Ptr(2)
				}
				antes := r15Estado(t, a)
				ultimo := r15UltimoEvento(t, a)
				_, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m)
				if rod == "omitida" {
					if r16Codigo(err) != "contrato_divergente" {
						t.Fatalf("pedido sem rodada com a US em r1 e tentativa de r2: esperava contrato_divergente, veio %v", err)
					}
					r15Iguais(t, "recusa", antes, r15Estado(t, a), todas...)
				} else if err != nil {
					t.Fatalf("status explícito: %v", err)
				}
				got, _ := a.st.LerUS(ctx, a.u)
				if r15Str(got.EsforcoRevisor) != "high" || r15Str(got.ModeloRevisor) != r15ModGPTH {
					t.Fatalf("US perdeu o par da decisão de 2/2: (%s,%s)", r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor))
				}
				for _, ev := range r15NovosEventos(t, a, ultimo) {
					if v, ok := ev.detalhe["esforco_revisor"]; ok && v == nil {
						t.Fatalf("diário apagou esforco_revisor: %v", ev.detalhe)
					}
				}
			})
		}
	})

	t.Run("done_identificado_sem_rodada_us_sem_rodada", func(t *testing.T) {
		estados := map[string]map[string]string{}
		for _, rod := range []string{"omitida", "explicita"} {
			a := r15NovoAmbiente(t)
			res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa-s1b"})
			if err != nil {
				t.Fatalf("reservar: %v", err)
			}
			c := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, "")
			if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res.ID, Geracao: res.Geracao, PaneID: r15Ptr(r15PaneP32), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Contrato: &c, Observado: &central.IdentidadeObservada{PaneID: r15PaneP32, Harness: "codex", Modelo: r15ModGPTH}}); err != nil {
				t.Fatalf("renovar sem rodada: %v", err)
			}
			if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, Pane: r15Ptr(r15PaneP32), SHA: r15Ptr(r15SHA2), Resultado: "aprovada", Esforco: r15Ptr("high"), Achados: &central.AchadosRevisao{}}); err != nil {
				t.Fatalf("aprovação direta: %v", err)
			}
			ultimo := r15UltimoEvento(t, a)
			m := central.MudancaStatus{Status: "done", ReservaID: &res.ID, Geracao: &res.Geracao, Modelo: r15Ptr(r15ModGPTH)}
			if rod == "explicita" {
				m.Rodada = r15Ptr(2)
			}
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m); err != nil {
				t.Fatalf("done identificado (%s): %v", rod, err)
			}
			got, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got.EsforcoRevisor) != "high" {
				t.Fatalf("%s: US perdeu o esforço da aprovação de 1/1: %s", rod, r15Str(got.EsforcoRevisor))
			}
			for _, ev := range r15NovosEventos(t, a, ultimo) {
				if v, ok := ev.detalhe["esforco_revisor"]; ok && v == nil {
					t.Fatalf("%s: diário apagou esforco_revisor: %v", rod, ev.detalhe)
				}
			}
			snap, _ := a.st.Snapshot(ctx, false)
			if s := snap.Coordenadores[0].Ondas[0].US[0]; r15Str(s.EsforcoRevisor) != "high" {
				t.Fatalf("%s: snapshot sem high: %s", rod, r15Str(s.EsforcoRevisor))
			}
			estados[rod] = r15Estado(t, a)
		}
		r15Iguais(t, "par omitida/explícita", estados["explicita"], estados["omitida"], todas...)
	})
}

// TestAchadosR16PaneNovoSemIdentidadeNaoHerdaModeloAntigo reproduz o S2 da revisão R15: a US
// não pode associar ao pane novo o par genérico (modelo, esforço) deixado pelo pane anterior.
func TestAchadosR16PaneNovoSemIdentidadeNaoHerdaModeloAntigo(t *testing.T) {
	ctx := context.Background()
	t.Run("exec_combinado_sem_pane_conferido", func(t *testing.T) {
		a, _, res2 := r16Preparar(t, "sem_pane", "high")
		m := central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), SHA: r15Ptr(r15SHA2), CausaRetorno: r15Ptr("ci"), ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32)}
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m); err != nil {
			t.Fatalf("exec combinado: %v", err)
		}
		for i := 0; i < 2; i++ {
			antes := r15Estado(t, a)
			if _, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m); err != nil || alt {
				t.Fatalf("repetição %d: alt=%v err=%v", i, alt, err)
			}
			r15Iguais(t, "repetição", antes, r15Estado(t, a), "us", "reserva", "despacho_controle", "revisao_rodada", "evento")
		}
		snap, _ := a.st.Snapshot(ctx, false)
		u := snap.Coordenadores[0].Ondas[0].US[0]
		if r15Str(u.PaneID) != r15PaneP32 {
			t.Fatalf("pane %s", r15Str(u.PaneID))
		}
		if u.Modelo != nil || u.Esforco != nil || u.ModeloRevisor != nil || u.EsforcoRevisor != nil {
			t.Fatalf("pane novo sem identidade herdou par antigo: modelo=(%s,%s) revisor=(%s,%s)", r15Str(u.Modelo), r15Str(u.Esforco), r15Str(u.ModeloRevisor), r15Str(u.EsforcoRevisor))
		}
	})
	t.Run("status_administrativo_troca_pane_sob_controle", func(t *testing.T) {
		a, _, _ := r16Preparar(t, "sem_pane", "")
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "rev", Pane: r15Ptr("w1:p33")}); err != nil {
			t.Fatalf("rev administrativo: %v", err)
		}
		got, _ := a.st.LerUS(ctx, a.u)
		if got.Modelo != nil || got.Esforco != nil {
			t.Fatalf("pane novo herdou o par genérico (%s,%s)", r15Str(got.Modelo), r15Str(got.Esforco))
		}
		// O par por papel é histórico do produtor, não do pane: segue o da R1.
		if r15Str(got.ModeloRevisor) != r15ModGPTM {
			t.Fatalf("par do revisor não deveria mudar: %s", r15Str(got.ModeloRevisor))
		}
	})
	t.Run("legado_sem_controle_preserva_apresentacao", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Pane: r15Ptr(r15PaneP1), Modelo: r15Ptr(r15ModGem), Esforco: r15Ptr("medium")}); err != nil {
			t.Fatalf("exec legado: %v", err)
		}
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Pane: r15Ptr("w1:p2")}); err != nil {
			t.Fatalf("troca de pane legada: %v", err)
		}
		got, _ := a.st.LerUS(ctx, a.u)
		if r15Str(got.Modelo) != r15ModGem || r15Str(got.Esforco) != "medium" {
			t.Fatalf("legado deveria manter o par (%s,%s)", r15Str(got.Modelo), r15Str(got.Esforco))
		}
	})
}

// TestAchadosR16SequenciasPareadas compara, em bancos separados, a mesma sequência de entregas com
// e sem --rodada no status (a US já na rodada da tentativa): esforço explícito e omitido, entrega
// direta e combinada, repetição da mesma decisão e troca de produtor (R1 GPT medium → R2 GPT high).
// O estado persistido inteiro, o diário, o snapshot, a rodada e o PorModelo têm de coincidir.
func TestAchadosR16SequenciasPareadas(t *testing.T) {
	ctx := context.Background()
	todas := []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"}
	type passo struct {
		direta  bool
		alvo    string
		esforco *string
		inerte  bool
	}
	high := r15Ptr("high")
	casos := []struct {
		nome     string
		passos   []passo
		esfFinal string
	}{
		{"direta_high_combinada_omitida", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done"}}, "high"},
		{"direta_high_combinada_explicita", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done", esforco: high}}, "high"},
		{"combinada_high_repetida_omitida", []passo{{alvo: "done", esforco: high}, {alvo: "done", inerte: true}}, "high"},
		{"exec_high_done_omitido", []passo{{alvo: "exec", esforco: high}, {alvo: "done"}}, "high"},
		{"exec_high_rev_identificado_omitido", []passo{{alvo: "exec", esforco: high}, {alvo: "rev"}}, "high"},
		{"troca_de_produtor_sem_origem", []passo{{alvo: "exec"}, {alvo: "exec", inerte: true}}, ""},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			estados := map[string]map[string]string{}
			for _, rod := range []string{"omitida", "explicita"} {
				a, _, res2 := r16Preparar(t, "renovar_r2", "")
				for i, p := range tc.passos {
					antes := r15Estado(t, a)
					var err error
					var alt bool
					if p.direta {
						var r central.ResultadoRegistroRevisao
						r, err = a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32), SHA: r15Ptr(r15SHA2), Resultado: p.alvo, Esforco: p.esforco, Achados: &central.AchadosRevisao{}})
						alt = r.Criada || r.Atualizada
					} else {
						m := central.MudancaStatus{Status: p.alvo, ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32), Esforco: p.esforco}
						switch p.alvo {
						case "done":
							m.SHA, m.Achados = r15Ptr(r15SHA2), &central.AchadosRevisao{}
						case "exec":
							m.SHA, m.Achados, m.CausaRetorno = r15Ptr(r15SHA2), &central.AchadosRevisao{Menor: 1}, r15Ptr("codigo")
						case "rev":
							m.Modelo = r15Ptr(r15ModGPTH)
						}
						if rod == "explicita" {
							m.Rodada = r15Ptr(2)
						}
						_, alt, err = a.st.AtualizarStatus(ctx, &a.coord, a.u, m)
					}
					if err != nil {
						t.Fatalf("%s passo %d: %v", rod, i, err)
					}
					if p.inerte {
						if alt {
							t.Fatalf("%s passo %d: repetição deveria ser inerte", rod, i)
						}
						r15Iguais(t, "repetição", antes, r15Estado(t, a), todas...)
					}
				}
				snap, _ := a.st.Snapshot(ctx, false)
				u := snap.Coordenadores[0].Ondas[0].US[0]
				if r15Str(u.EsforcoRevisor) != r15Str(nilSeVazio(tc.esfFinal)) || r15Str(u.ModeloRevisor) != r15ModGPTH {
					t.Fatalf("%s: snapshot revisor (%s,%s), esperava (%s,%s)", rod, r15Str(u.ModeloRevisor), r15Str(u.EsforcoRevisor), r15ModGPTH, tc.esfFinal)
				}
				met, err := a.st.ConsultarMetricas(ctx, &a.coord, central.FiltroMetricas{US: &a.u, Modelo: r15ModGPTH})
				if err != nil || len(met.Revisoes) != 1 || len(met.PorModelo) != 1 || r15Str(met.PorModelo[0].Esforco) != r15Str(nilSeVazio(tc.esfFinal)) || r15Str(met.Revisoes[0].Esforco) != r15Str(nilSeVazio(tc.esfFinal)) {
					t.Fatalf("%s: rodada/PorModelo divergem: %+v %+v err=%v", rod, met.Revisoes, met.PorModelo, err)
				}
				estados[rod] = r15Estado(t, a)
			}
			r15Iguais(t, "par omitida/explícita", estados["explicita"], estados["omitida"], todas...)
		})
	}
}

// TestAchadosR16QAAdversarial cobre os achados do QA adversarial sobre o delta R16 (problemas que
// já existiam no HEAD, da mesma classe da R16):
//   - A: `reserva renovar --pane <novo> --status` leva a US ao pane novo sem deixar nele o par do
//     pane anterior; o par passa à identidade conferida com pane;
//   - B: a segunda tentativa do executor não herda o esforço da primeira (outro produtor);
//   - C: o status administrativo com conferência sem pane usa a rodada resolvida (a da US) e não
//     grava divergência na tentativa de outra rodada.
func TestAchadosR16QAAdversarial(t *testing.T) {
	ctx := context.Background()
	todas := []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"}

	for _, esfObs := range []string{"", "high"} {
		t.Run("A_renovar_pane_novo_esforco_"+esfObs, func(t *testing.T) {
			a, _, res2 := r16Preparar(t, "renovar_r2", esfObs)
			conferir := func(contexto string) {
				t.Helper()
				got, _ := a.st.LerUS(ctx, a.u)
				if r15Str(got.PaneID) != r15PaneP32 || r15Str(got.Modelo) != r15ModGPTH || r15Str(got.Esforco) != r15Str(nilSeVazio(esfObs)) ||
					r15Str(got.ModeloRevisor) != r15ModGPTH || r15Str(got.EsforcoRevisor) != r15Str(nilSeVazio(esfObs)) {
					t.Fatalf("%s: pane %s com genérico (%s,%s) e revisor (%s,%s); esperava a identidade conferida (%s,%s)", contexto,
						r15Str(got.PaneID), r15Str(got.Modelo), r15Str(got.Esforco), r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15ModGPTH, esfObs)
				}
			}
			conferir("depois da renovação")
			antes := r15Estado(t, a)
			if _, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "rev", ReservaID: &res2.ID, Geracao: &res2.Geracao, Pane: r15Ptr(r15PaneP32)}); err != nil || alt {
				t.Fatalf("status identificado no mesmo pane deveria ser inerte: alt=%v err=%v", alt, err)
			}
			r15Iguais(t, "status inerte", antes, r15Estado(t, a), todas...)
			conferir("depois do status")
		})
	}

	t.Run("B_executor_segunda_tentativa_nao_herda_esforco", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		contratoExec := func(rod int, harness, modelo, esforco, familia string) central.ContratoDespacho {
			c := contratoImplementacaoValido()
			c.Onda, c.US, c.Rodada = fmt.Sprint(a.ondaID), a.u.Chave(), rod
			c.Escolhido = &central.ModeloContrato{Alias: "implementacao-padrao", Harness: harness, Modelo: modelo, Esforco: esforco, Familia: familia}
			return c
		}
		e1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "e1"})
		if err != nil {
			t.Fatalf("reservar e1: %v", err)
		}
		c1 := contratoExec(1, "claude", r15ModClaud, "high", "claude")
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e1.ID, Geracao: e1.Geracao, PaneID: r15Ptr("w1:p10"), StatusUS: r15Ptr("exec"), Papel: r15Ptr("implementacao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: "w1:p10", Harness: "claude", Modelo: r15ModClaud, Esforco: "high"}}); err != nil {
			t.Fatalf("renovar e1: %v", err)
		}
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", ReservaID: &e1.ID, Geracao: &e1.Geracao, Modelo: r15Ptr(r15ModClaud), Esforco: r15Ptr("high")}); err != nil {
			t.Fatalf("status e1: %v", err)
		}
		a.avancar(2 * time.Second)
		if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: e1.ID, Geracao: e1.Geracao, Motivo: "falhou", PaneVerificado: &central.PaneVerificado{PaneID: "w1:p10", Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: e1.Geracao}}); err != nil {
			t.Fatalf("liberar e1: %v", err)
		}
		e2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "e2"})
		if err != nil {
			t.Fatalf("reservar e2: %v", err)
		}
		c2 := contratoExec(2, "agy", r15ModGem, "", "gemini")
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: e2.ID, Geracao: e2.Geracao, PaneID: r15Ptr("w1:p11"), StatusUS: r15Ptr("exec"), Papel: r15Ptr("implementacao"), Rodada: r15Ptr(2), Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: "w1:p11", Harness: "agy", Modelo: r15ModGem}}); err != nil {
			t.Fatalf("renovar e2: %v", err)
		}
		for i := 0; i < 2; i++ {
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", ReservaID: &e2.ID, Geracao: &e2.Geracao, Pane: r15Ptr("w1:p11"), Modelo: r15Ptr(r15ModGem)}); err != nil {
				t.Fatalf("status e2 (%d): %v", i, err)
			}
			got, _ := a.st.LerUS(ctx, a.u)
			if r15Str(got.ModeloExecutor) != r15ModGem || got.EsforcoExecutor != nil || r15Str(got.Modelo) != r15ModGem || got.Esforco != nil {
				t.Fatalf("e2 herdou o esforço de e1: executor (%s,%s) genérico (%s,%s)", r15Str(got.ModeloExecutor), r15Str(got.EsforcoExecutor), r15Str(got.Modelo), r15Str(got.Esforco))
			}
		}
	})

	t.Run("C_administrativo_sem_pane_usa_rodada_resolvida", func(t *testing.T) {
		a, _, res2 := r16Preparar(t, "sem_pane", "")
		antes := r15Estado(t, a)
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "rev", Modelo: r15Ptr(r15ModClaud)}); r16Codigo(err) != "contrato_divergente" {
			t.Fatalf("status administrativo da rodada 1 contra a tentativa da rodada 2: esperava contrato_divergente, veio %v", err)
		}
		r15Iguais(t, "recusa administrativa", antes, r15Estado(t, a), todas...)
		if _, alt, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, r16Entrega("exec_combinado", res2, r15ModGPTH, r15Ptr(2))); err != nil || !alt {
			t.Fatalf("entrega válida depois da recusa: alt=%v err=%v", alt, err)
		}
	})

	t.Run("D_planejamento_nao_sobrescreve_executor", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		contratoPapel := func(papel string, rod int, harness, modelo, esforco, familia string) central.ContratoDespacho {
			c := contratoImplementacaoValido()
			c.Onda, c.US, c.Papel, c.Rodada = fmt.Sprint(a.ondaID), a.u.Chave(), papel, rod
			c.Escolhido = &central.ModeloContrato{Alias: papel + "-padrao", Harness: harness, Modelo: modelo, Esforco: esforco, Familia: familia}
			return c
		}
		e1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "d-e1"})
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
		p2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseExecutor, Papel: "planejamento", ChaveIdempotente: "d-p2"})
		if err != nil {
			t.Fatalf("reservar p2: %v", err)
		}
		c2 := contratoPapel("planejamento", 1, "agy", r15ModGem, "", "gemini")
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: p2.ID, Geracao: p2.Geracao, PaneID: r15Ptr("w1:p20"), StatusUS: r15Ptr("plan"), Papel: r15Ptr("planejamento"), Rodada: r15Ptr(1), Contrato: &c2, Observado: &central.IdentidadeObservada{PaneID: "w1:p20", Harness: "agy", Modelo: r15ModGem}}); err != nil {
			t.Fatalf("renovar p2: %v", err)
		}
		got, _ := a.st.LerUS(ctx, a.u)
		if r15Str(got.PaneID) != "w1:p20" || r15Str(got.Modelo) != r15ModGem || got.Esforco != nil {
			t.Fatalf("pane novo de planejamento deveria ter genérico (%s,<nil>), veio (%s,%s)", r15ModGem, r15Str(got.Modelo), r15Str(got.Esforco))
		}
		if r15Str(got.ModeloExecutor) != r15ModClaud || r15Str(got.EsforcoExecutor) != "high" {
			t.Fatalf("planejamento não pode sobrescrever executor (%s,high), veio (%s,%s)", r15ModClaud, r15Str(got.ModeloExecutor), r15Str(got.EsforcoExecutor))
		}
	})
}
