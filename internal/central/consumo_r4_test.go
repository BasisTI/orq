package central_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestRegressaoR4RedesenhoStore valida em um único Postgres isolado todas as regras redesenhadas
// da R4 (P1-P7) com os contraexemplos literais da R3, tabelas de equivalência entre lote único,
// partições, ordem invertida, replay e concorrência.
func TestRegressaoR4RedesenhoStore(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := st.GarantirUsuario(ctx, "bob", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	ctxBob := central.ComUsuario(ctx, bob)

	coordAna, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-r4-ana", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	coordBob, err := st.RegistrarCoord(ctxBob, central.Registro{Nome: "coord-r4-bob", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	criarOnda := func(cCtx context.Context, cd central.Coordenador, refNum int) int64 {
		t.Helper()
		o, err := st.CriarOnda(cCtx, cd, central.NovaOnda{
			Titulo: fmt.Sprintf("R4 %d", refNum),
			Nome:   fmt.Sprintf("r4-%d", refNum),
			US:     []refs.US{{Projeto: "orq", Ref: refNum}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return o.ID
	}
	extrair := func(raw string) central.LoteConsumo {
		t.Helper()
		l, err := consumo.ExtrairDeReader(strings.NewReader(raw), consumo.OpcoesExtracao{})
		if err != nil {
			t.Fatalf("extrair falhou: %v", err)
		}
		return l
	}

	// P1 · B8: associação chamada<->turno persistente e deduplicada; lote único == ordem direta == ordem inversa == replay == concorrência.
	t.Run("P1_B8_equivalencia_vinculo_turno_chamada", func(t *testing.T) {
		callShell := `{"evento":"tool_call","sessao_id":"s-p1","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		resShell := `{"evento":"tool_result","sessao_id":"s-p1","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
		usage25 := `{"evento":"turn_usage","sessao_id":"s-p1","turn_id":"t","timestamp":"2026-12-18T14:00:01Z","tokens_entrada":25}` + "\n"
		callRead := `{"evento":"tool_call","sessao_id":"s-p1","call_id":"2","turn_id":"t","inicio_em":"2026-12-18T14:00:02Z","ferramenta":"read","alvo":"a.go"}` + "\n"

		casos := []struct {
			nome  string
			lotes []string
			ref   int
		}{
			{"lote_unico", []string{callShell + resShell + usage25 + callRead}, 801},
			{"shell_usage_depois_read", []string{callShell + resShell + usage25, callRead}, 802},
			{"read_depois_shell_usage", []string{callRead, callShell + resShell + usage25}, 803},
			{"usage_sozinho_depois_chamadas", []string{usage25, callShell + resShell, callRead}, 804},
		}

		for _, tc := range casos {
			oid := criarOnda(ctxAna, coordAna, tc.ref)
			for _, raw := range tc.lotes {
				rawSess := strings.ReplaceAll(raw, "s-p1", fmt.Sprintf("s-p1-%d", tc.ref))
				if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(rawSess)); err != nil {
					t.Fatalf("P1 %s importar falhou: %v", tc.nome, err)
				}
			}
			// Replay parcial do primeiro lote não pode gerar novo diário nem rebaixar escopo.
			replayRaw := strings.ReplaceAll(tc.lotes[0], "s-p1", fmt.Sprintf("s-p1-%d", tc.ref))
			rRep, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(replayRaw))
			if err != nil {
				t.Fatalf("P1 %s replay falhou: %v", tc.nome, err)
			}
			if rRep.DiarioRegistrado {
				t.Fatalf("P1 %s replay puro gerou diário indevidamente", tc.nome)
			}

			relTotal, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if err != nil {
				t.Fatal(err)
			}
			if relTotal.Resumo.Tokens.Entrada == nil || *relTotal.Resumo.Tokens.Entrada != 25 {
				t.Fatalf("P1 %s total tokens queria 25, veio %v", tc.nome, relTotal.Resumo.Tokens.Entrada)
			}
			if relTotal.Resumo.Tokens.TurnosCompartilhados != 1 {
				t.Fatalf("P1 %s queria 1 turno compartilhado, veio %d", tc.nome, relTotal.Resumo.Tokens.TurnosCompartilhados)
			}
			// Filtro shell NÃO pode receber 25 exclusivos (turno compartilhado entre shell e read).
			relShell, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Ferramenta: "shell"})
			if err != nil {
				t.Fatal(err)
			}
			if relShell.Resumo.Tokens.Entrada != nil {
				t.Fatalf("P1 %s filtro shell não deveria atribuir tokens exclusivos de turno compartilhado, veio %d", tc.nome, *relShell.Resumo.Tokens.Entrada)
			}
		}

		// Concorrência: shell+usage e read chegando simultaneamente.
		oidConc := criarOnda(ctxAna, coordAna, 805)
		l1 := extrair(strings.ReplaceAll(callShell+resShell+usage25, "s-p1", "s-p1-conc"))
		l2 := extrair(strings.ReplaceAll(callRead, "s-p1", "s-p1-conc"))
		ch := make(chan error, 2)
		go func() { _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConc, l1); ch <- err }()
		go func() { _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConc, l2); ch <- err }()
		if err := <-ch; err != nil {
			t.Fatalf("P1 concorrente 1: %v", err)
		}
		if err := <-ch; err != nil {
			t.Fatalf("P1 concorrente 2: %v", err)
		}
		relConcShell, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidConc, Ferramenta: "shell"})
		if err != nil {
			t.Fatal(err)
		}
		if relConcShell.Resumo.Tokens.Entrada != nil {
			t.Fatalf("P1 concorrente: shell recebeu %d em turno compartilhado", *relConcShell.Resumo.Tokens.Entrada)
		}
	})

	// P2 · B9: conflito delta 100 vs acumulado 100 recusado; acumulado 100->130 e reinício 40->170; empate torna só tokens inconclusivos em ambos os lados.
	t.Run("P2_B9_modo_conflitante_e_empate_comparativo", func(t *testing.T) {
		oidConflito := criarOnda(ctxAna, coordAna, 810)
		seedDelta := `{"evento":"turn_usage","sessao_id":"s-p2-conf","turn_id":"t1","timestamp":"2026-12-18T16:00:00Z","modo_tokens":"delta","tokens_entrada":100}`
		trocaAcum := `{"evento":"turn_usage","sessao_id":"s-p2-conf","turn_id":"t1","timestamp":"2026-12-18T16:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConflito, extrair(seedDelta)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConflito, extrair(trocaAcum)); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P2 troca delta 100 -> acumulado 100 deveria falhar com conflito_consumo, veio %v", err)
		}

		// Acumulado 100 -> 130 -> reinício 40 = 170 em ordem inversa.
		oidReset := criarOnda(ctxAna, coordAna, 811)
		u1 := `{"evento":"turn_usage","sessao_id":"s-p2-rst","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		u2 := `{"evento":"turn_usage","sessao_id":"s-p2-rst","turn_id":"t2","timestamp":"2026-12-18T15:01:00Z","modo_tokens":"acumulado","tokens_entrada":130}`
		u3 := `{"evento":"turn_usage","sessao_id":"s-p2-rst","turn_id":"t3","timestamp":"2026-12-18T15:02:00Z","modo_tokens":"acumulado","tokens_entrada":40}`
		for _, raw := range []string{u3, u1, u2} {
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidReset, extrair(raw)); err != nil {
				t.Fatal(err)
			}
		}
		relRst, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidReset})
		if err != nil {
			t.Fatal(err)
		}
		if relRst.Resumo.Tokens.Entrada == nil || *relRst.Resumo.Tokens.Entrada != 170 {
			t.Fatalf("P2 acumulado com reinício queria 170, veio %v", relRst.Resumo.Tokens.Entrada)
		}

		// Empate de timestamps: torna inconclusivo apenas tokens_entrada e tokens_saida em ambos os lados.
		oidTie := criarOnda(ctxAna, coordAna, 812)
		tieA := `{"evento":"turn_usage","sessao_id":"s-p2-tie","turn_id":"a","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100,"tokens_saida":20,"fase":"despacho"}`
		tieB := `{"evento":"turn_usage","sessao_id":"s-p2-tie","turn_id":"b","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":130,"tokens_saida":30,"fase":"despacho"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidTie, extrair(tieA+"\n"+tieB)); err != nil {
			t.Fatal(err)
		}
		relTie, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidTie})
		if err != nil {
			t.Fatal(err)
		}
		if relTie.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta == 0 {
			t.Fatalf("P2 empate deveria registrar TurnosAcumuladoOrdemIncerta > 0")
		}
		base, err := consumo.CarregarLinhaDeBase("../../docs/eficiencia/linha-de-base-v1.json")
		if err != nil {
			t.Fatal(err)
		}
		ent, err := base.BuscarEntrada("cenario-despacho-v1")
		if err != nil {
			t.Fatal(err)
		}
		resComEmpate := ent.Resumo
		resComEmpate.Tokens = relTie.Resumo.Tokens
		resComEmpate.Lacunas = relTie.Resumo.Lacunas
		recAtual := ent.Recorte
		recAtual.Identificador = "empate-lado"

		// Testar empate no lado atual E no lado base.
		for _, lado := range []string{"atual", "base"} {
			var cmp central.ComparacaoConsumo
			if lado == "atual" {
				cmp = central.CompararConsumo(recAtual, ent.Recorte, resComEmpate, ent.Resumo)
			} else {
				cmp = central.CompararConsumo(recAtual, ent.Recorte, ent.Resumo, resComEmpate)
			}
			for _, ind := range cmp.Indicadores {
				if ind.Indicador == "tokens_entrada" || ind.Indicador == "tokens_saida" {
					if ind.Status != "inconclusiva" || ind.VariacaoPct != nil {
						t.Errorf("P2 empate no lado %s: %s deveria ser inconclusiva com pct nil, veio status=%s pct=%v", lado, ind.Indicador, ind.Status, ind.VariacaoPct)
					}
				} else if ind.Indicador == "invocacoes_coordenador" || ind.Indicador == "chars_resposta_total" {
					if ind.Status != "conclusiva" {
						t.Errorf("P2 empate no lado %s: %s não depende de tokens e deveria ser conclusiva, veio %s (%s)", lado, ind.Indicador, ind.Status, ind.Motivo)
					}
				}
			}
		}
	})

	// P3 · B4: equivalência lote único vs call->result vs result->call para erro_uso (textual "uso", JSON, go test citando) e papel implícito vs explícito.
	t.Run("P3_B4_reconciliacao_papel_e_erro_uso_bidirecional", func(t *testing.T) {
		callOrq := `{"evento":"tool_call","sessao_id":"s-p3","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq metricas --invalido"}` + "\n"
		resOrqTxt := `{"evento":"tool_result","sessao_id":"s-p3","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":2,"saida":"uso"}` + "\n"
		callGoTest := `{"evento":"tool_call","sessao_id":"s-p3","call_id":"2","inicio_em":"2026-12-18T14:00:02Z","ferramenta":"shell","comando":"go test ./..."}` + "\n"
		resGoTestCite := `{"evento":"tool_result","sessao_id":"s-p3","call_id":"2","fim_em":"2026-12-18T14:00:03Z","exit_code":1,"saida":"{\"error\":{\"code\":\"uso\"}}"}` + "\n"

		ordens := []struct {
			nome  string
			lotes []string
			ref   int
		}{
			{"lote_unico", []string{callOrq + resOrqTxt + callGoTest + resGoTestCite}, 820},
			{"call_depois_result", []string{callOrq + callGoTest, resOrqTxt + resGoTestCite}, 821},
			{"result_depois_call", []string{resOrqTxt + resGoTestCite, callOrq + callGoTest}, 822},
		}
		for _, tc := range ordens {
			oid := criarOnda(ctxAna, coordAna, tc.ref)
			for _, raw := range tc.lotes {
				r := strings.ReplaceAll(raw, "s-p3", fmt.Sprintf("s-p3-%d", tc.ref))
				if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(r)); err != nil {
					t.Fatalf("P3 %s falhou: %v", tc.nome, err)
				}
			}
			rel, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if err != nil {
				t.Fatal(err)
			}
			if rel.Resumo.ErrosUso != 1 {
				t.Fatalf("P3 %s: queria ErrosUso=1 (orq metricas --invalido=true, go test citando=false), veio %d", tc.nome, rel.Resumo.ErrosUso)
			}
			if rel.Resumo.PorResultado["erro_uso"] != 1 || rel.Resumo.PorResultado["erro_execucao"] != 1 {
				t.Fatalf("P3 %s: PorResultado inesperado: %+v", tc.nome, rel.Resumo.PorResultado)
			}
		}

		// Papel: result sem papel seguido de call com papel="revisao" -> reconcilia para "revisao".
		oidRev := criarOnda(ctxAna, coordAna, 823)
		resSemPapel := `{"evento":"tool_result","sessao_id":"s-p3-rev","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"ok"}`
		callRev := `{"evento":"tool_call","sessao_id":"s-p3-rev","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","papel":"revisao","ferramenta":"shell","comando":"orq snapshot"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidRev, extrair(resSemPapel)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidRev, extrair(callRev)); err != nil {
			t.Fatal(err)
		}
		qRev, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidRev, Papel: "revisao"})
		qCoord, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidRev, Papel: "coordenador"})
		if qRev.Resumo.InvocacoesCoordenador != 1 || qCoord.Resumo.InvocacoesCoordenador != 0 {
			t.Fatalf("P3 papel reverso: queria revisao=1 coord=0, veio revisao=%d coord=%d", qRev.Resumo.InvocacoesCoordenador, qCoord.Resumo.InvocacoesCoordenador)
		}

		// Papel explícito conflitante: result com papel="coordenador" seguido de call com papel="revisao" -> conflito_consumo.
		oidConfPapel := criarOnda(ctxAna, coordAna, 824)
		resCoordExp := `{"evento":"tool_result","sessao_id":"s-p3-confp","call_id":"1","fim_em":"2026-12-18T14:00:01Z","papel":"coordenador","exit_code":0,"saida":"ok"}`
		callRevExp := `{"evento":"tool_call","sessao_id":"s-p3-confp","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","papel":"revisao","ferramenta":"shell","comando":"orq snapshot"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConfPapel, extrair(resCoordExp)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConfPapel, extrair(callRevExp)); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P3 papel explícito coordenador vs revisão deveria falhar com conflito_consumo, veio %v", err)
		}
	})

	// P4 · B10: exigência e independência vinculadas estritamente ao SHA revisto (sem fallback para outro SHA do ciclo).
	t.Run("P4_B10_qualidade_por_sha_estrito", func(t *testing.T) {
		for _, tc := range []struct {
			nome          string
			ref           int
			shaRev        string
			modeloRev     string
			semAchados    bool
			querCompleta  bool
			querIndep     int
			querSemProva  int
			querStatusCmp string
		}{
			{"mesmo_sha_familia_distinta", 830, "f85b180111111111111111111111111111111111", "gpt-6.3-astra", false, true, 1, 0, "conclusiva"},
			{"outro_sha_sem_execucao", 831, strings.Repeat("a", 40), "gpt-6.3-astra", false, false, 0, 1, "inconclusiva"},
			{"mesmo_sha_mesma_familia", 832, "f85b180111111111111111111111111111111111", "claude-sonnet-4-5", false, false, 0, 1, "inconclusiva"},
			{"mesmo_sha_sem_achados", 833, "f85b180111111111111111111111111111111111", "gpt-6.3-astra", true, false, 1, 0, "inconclusiva"},
		} {
			oid := criarOnda(ctxAna, coordAna, tc.ref)
			u := refs.US{Projeto: "orq", Ref: tc.ref}
			// Registra despacho de implementação conferido da família Claude para o SHA f85b1801...
			shaExec := "f85b180111111111111111111111111111111111"
			pane := fmt.Sprintf("w9:p%d", tc.ref)
			resv, err := st.ReservarCapacidade(ctxAna, &coordAna, central.PedidoReserva{
				OndaID: oid, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coordAna.Nome, ChaveIdempotente: fmt.Sprintf("resv-p4-%d", tc.ref),
				Worktree: fmt.Sprintf("/tmp/wt-p4-%d", tc.ref), TTLMS: 300000,
			})
			if err != nil {
				t.Fatalf("P4 %s reservar: %v", tc.nome, err)
			}
			stExec := "exec"
			papelImp := "implementacao"
			rod1 := 1
			resv, err = st.RenovarReserva(ctxAna, &coordAna, central.PedidoRenovacao{
				ID: resv.ID, Dono: coordAna.Nome, Geracao: resv.Geracao,
				PaneID: &pane, StatusUS: &stExec, Papel: &papelImp, Rodada: &rod1,
			})
			if err != nil {
				t.Fatalf("P4 %s renovar: %v", tc.nome, err)
			}
			contratoDesp := central.ContratoDespacho{
				VersaoContrato: central.VersaoContratoAtual,
				Politica:       "separacao-familias-v1",
				HashPolitica:   "sha256:r4contrato00000000000000000000000000000000000000000000000000000",
				Status:         "selecionado",
				Onda:           fmt.Sprintf("%d", oid),
				Projeto:        u.Projeto,
				US:             u.Chave(),
				Papel:          "implementacao",
				Rodada:         1,
				SHA:            shaExec,
				EscopoAutorizacao: &central.EscopoAutorizacao{
					Escopo:             "mr-pronta",
					AliasesAutorizados: []string{"claude-impl"},
					ModoAutonomo:       true,
				},
				Escolhido: &central.ModeloContrato{
					Alias:   "claude-impl",
					Harness: "claude",
					Modelo:  "claude-sonnet-4",
					Esforco: "medium",
					Familia: "claude",
				},
			}
			if _, err := st.RegistrarDespacho(ctxAna, &coordAna, resv.ID, contratoDesp, central.AlvoDespacho{}); err != nil {
				t.Fatalf("P4 %s despacho: %v", tc.nome, err)
			}
			if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coordAna, resv.ID, contratoDesp, central.IdentidadeObservada{
				PaneID: pane, Harness: "claude", Modelo: "claude-sonnet-4", Esforco: "medium",
			}); err != nil {
				t.Fatalf("P4 %s conferencia: %v", tc.nome, err)
			}
			var ach *central.AchadosRevisao
			if !tc.semAchados {
				ach = &central.AchadosRevisao{}
			}
			mod := tc.modeloRev
			shaR := tc.shaRev
			if _, err := st.RegistrarRevisao(ctxAna, &coordAna, u, central.NovaRevisao{
				Rodada: 1, Resultado: "aprovada", Modelo: &mod, SHA: &shaR, Achados: ach,
			}); err != nil {
				t.Fatalf("P4 %s revisao: %v", tc.nome, err)
			}
			dur := int64(100)
			chars := int64(20)
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, central.LoteConsumo{
				Harness: "canonico",
				Eventos: []central.EventoConsumoFerramenta{{
					Projeto: &u.Projeto, Ref: &u.Ref,
					SessaoHash: strings.Repeat("a", 64), ChaveEvento: fmt.Sprintf("%064d", tc.ref),
					Harness: "canonico", Origem: "coordenador", Papel: "coordenador", Fase: "revisao",
					Ferramenta: "shell", Resultado: "ok", ComandosEscritos: 1,
					DuracaoMS: &dur, CharsResposta: &chars,
				}},
			}); err != nil {
				t.Fatalf("P4 %s consumo: %v", tc.nome, err)
			}
			rel, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if err != nil {
				t.Fatal(err)
			}
			q := rel.Resumo.Qualidade
			if q.RevisoesExigidas != 1 || q.RevisoesIndependentes != tc.querIndep || q.RevisoesSemProvaIndep != tc.querSemProva || q.QualidadeCompletaVerificav != tc.querCompleta {
				t.Errorf("P4 %s qualidade inesperada: %+v", tc.nome, q)
			}
			if tc.querSemProva > 0 && q.CoberturaRevisaoIndepPct != nil {
				t.Errorf("P4 %s sem prova deveria retornar CoberturaRevisaoIndepPct nil, veio %v", tc.nome, *q.CoberturaRevisaoIndepPct)
			}
			recA := central.RecorteDeRelatorio("a", "revisao", rel)
			recB := recA
			recB.Identificador = "b"
			cmp := central.CompararConsumo(recA, recB, rel.Resumo, rel.Resumo)
			if cmp.Indicadores[0].Status != tc.querStatusCmp {
				t.Errorf("P4 %s comparacao status=%s, queria %s (motivos=%v)", tc.nome, cmp.Indicadores[0].Status, tc.querStatusCmp, cmp.MotivosIncompatibilidad)
			}
		}
	})

	// P5 · B6: travessia de janela com sleep e snapshot simultâneos (onda explícita == onda implícita == 0 ms líquidos) + isolamento por dono.
	t.Run("P5_B6_travessia_janela_onda_explicita_vs_implicita", func(t *testing.T) {
		oid := criarOnda(ctxAna, coordAna, 840)
		snapCall := `{"evento":"tool_call","sessao_id":"s-p5","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		snapRes := `{"evento":"tool_result","sessao_id":"s-p5","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"ok"}` + "\n"
		sleepCall := `{"evento":"tool_call","sessao_id":"s-p5","call_id":"2","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"sleep 1"}` + "\n"
		sleepRes := `{"evento":"tool_result","sessao_id":"s-p5","call_id":"2","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":""}` + "\n"
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(snapCall+snapRes+sleepCall+sleepRes)); err != nil {
			t.Fatal(err)
		}
		for _, oidFiltro := range []int64{oid, 0} {
			rel, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{
				OndaID:        oidFiltro,
				De:            "2026-12-18T11:00:00.5-03:00",
				Ate:           "2026-12-18T14:00:01Z",
				Subferramenta: "sleep",
			})
			if err != nil {
				t.Fatal(err)
			}
			if rel.Resumo.InvocacoesCoordenador != 0 {
				t.Errorf("P5 onda=%d: contagem discreta deveria ser 0 na 2a metade, veio %d", oidFiltro, rel.Resumo.InvocacoesCoordenador)
			}
			if rel.Resumo.TempoEsperaLiquidoMS == nil || *rel.Resumo.TempoEsperaLiquidoMS != 0 {
				t.Errorf("P5 onda=%d: espera líquida deveria ser 0 ms (snapshot simultâneo), veio %v", oidFiltro, rel.Resumo.TempoEsperaLiquidoMS)
			}
		}

		// Isolamento entre donos em travessia: atividade de Bob não pode ser exposta a Ana.
		oidBob := criarOnda(ctxBob, coordBob, 841)
		bobSnap := strings.ReplaceAll(snapCall+snapRes, "s-p5", "s-p5-bob")
		if _, err := st.RegistrarConsumo(ctxBob, &coordBob, oidBob, extrair(bobSnap)); err != nil {
			t.Fatal(err)
		}
		oidAnaOnlySleep := criarOnda(ctxAna, coordAna, 842)
		anaSleep := strings.ReplaceAll(sleepCall+sleepRes, "s-p5", "s-p5-ana-sleep")
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidAnaOnlySleep, extrair(anaSleep)); err != nil {
			t.Fatal(err)
		}
		relAnaSleep, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{
			OndaID:        oidAnaOnlySleep,
			De:            "2026-12-18T14:00:00.5Z",
			Ate:           "2026-12-18T14:00:01Z",
			Subferramenta: "sleep",
		})
		if err != nil {
			t.Fatal(err)
		}
		if relAnaSleep.Resumo.TempoEsperaLiquidoMS == nil || *relAnaSleep.Resumo.TempoEsperaLiquidoMS != 500 {
			t.Errorf("P5 isolamento dono: espera de Ana deveria ser 500 ms (sem atividade de Bob), veio %v", relAnaSleep.Resumo.TempoEsperaLiquidoMS)
		}
	})

	// P7 · B7: duas candidatas P1 em rodadas distintas + retomada sem rodada -> ambiguidade sem fechamento arbitrário; caso único e ordem invertida fecham.
	t.Run("P7_B7_pareamento_ambiguo_vs_univoco", func(t *testing.T) {
		pStr := func(s string) *string { return &s }
		pInt := func(n int) *int { return &n }

		// 1. Ambíguo: 2 bloqueios P1 (rodadas 1 e 2) + 1 retomada P1 sem rodada -> duração nil, 2 abertos.
		oidAmb := criarOnda(ctxAna, coordAna, 850)
		uAmb := refs.US{Projeto: "orq", Ref: 850}
		for i, ev := range []central.NovoEventoTelemetria{
			{Tipo: "bloqueio", Chave: "b1", Referencia: pStr("P1"), Rodada: pInt(1), OrigemEm: pStr("2026-12-18T19:00:00Z")},
			{Tipo: "bloqueio", Chave: "b2", Referencia: pStr("P1"), Rodada: pInt(2), OrigemEm: pStr("2026-12-18T19:00:10Z")},
			{Tipo: "retomada", Chave: "r0", Referencia: pStr("P1"), Rodada: nil, OrigemEm: pStr("2026-12-18T19:00:20Z")},
		} {
			if _, err := st.RegistrarTelemetria(ctxAna, &coordAna, uAmb, ev); err != nil {
				t.Fatalf("P7 amb %d: %v", i, err)
			}
		}
		relAmb, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidAmb})
		if err != nil {
			t.Fatal(err)
		}
		if relAmb.Resumo.TempoEsperaBrutoMS != nil {
			t.Errorf("P7 ambíguo: não deveria atribuir duração arbitrária, veio %d ms", *relAmb.Resumo.TempoEsperaBrutoMS)
		}
		if relAmb.Resumo.Lacunas.ParesEsperaEmAberto != 2 {
			t.Errorf("P7 ambíguo: queria 2 pares em aberto, veio %d", relAmb.Resumo.Lacunas.ParesEsperaEmAberto)
		}

		// 2. Caso único em ordem invertida de gravação (retomada registrada antes do bloqueio, mantendo origem_em).
		oidInv := criarOnda(ctxAna, coordAna, 851)
		uInv := refs.US{Projeto: "orq", Ref: 851}
		for i, ev := range []central.NovoEventoTelemetria{
			{Tipo: "retomada", Chave: "r-inv", Referencia: pStr("P1"), Rodada: nil, OrigemEm: pStr("2026-12-18T19:00:20Z")},
			{Tipo: "bloqueio", Chave: "b-inv", Referencia: pStr("P1"), Rodada: pInt(1), OrigemEm: pStr("2026-12-18T19:00:00Z")},
		} {
			if _, err := st.RegistrarTelemetria(ctxAna, &coordAna, uInv, ev); err != nil {
				t.Fatalf("P7 inv %d: %v", i, err)
			}
		}
		relInv, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidInv, De: "2026-12-18T19:00:10Z"})
		if err != nil {
			t.Fatal(err)
		}
		if relInv.Resumo.TempoEsperaBrutoMS == nil || *relInv.Resumo.TempoEsperaBrutoMS != 10000 || relInv.Resumo.Lacunas.ParesEsperaEmAberto != 0 {
			t.Errorf("P7 unívoco ordem invertida: queria 10000 ms e 0 abertos, veio dur=%v abertos=%d", relInv.Resumo.TempoEsperaBrutoMS, relInv.Resumo.Lacunas.ParesEsperaEmAberto)
		}
	})
}
