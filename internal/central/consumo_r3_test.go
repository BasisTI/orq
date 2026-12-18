package central_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestRegressaoR3VariantesStore cobre todas as variantes da matriz ampliada R3 na Store real
// em um único esquema Postgres isolado com subtestes para evitar setup redundante.
func TestRegressaoR3VariantesStore(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, err := st.GarantirUsuario(ctx, "ana-r3", "Ana R3")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-r3", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	seqOnda := 0
	novaOnda := func(usRef int) int64 {
		seqOnda++
		o, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
			Titulo: "Onda R3",
			Nome:   "r3-" + string(rune('a'+seqOnda%26)) + string(rune('0'+seqOnda%10)),
			US:     []refs.US{{Projeto: "orq", Ref: usRef}},
		})
		if err != nil {
			t.Fatalf("CriarOnda(%d): %v", usRef, err)
		}
		return o.ID
	}
	extrair := func(s string) central.LoteConsumo {
		l, err := consumo.ExtrairDeReader(strings.NewReader(s), consumo.OpcoesExtracao{Harness: "canonico"})
		if err != nil {
			t.Fatalf("ExtrairDeReader: %v", err)
		}
		return l
	}

	// B8: Parcial (1ª linha de cenario_despacho.jsonl) -> completo e ordem inversa (completo -> replay parcial).
	t.Run("B8_parcial_para_completo_e_inverso", func(t *testing.T) {
		b, err := os.ReadFile(filepath.Join("..", "consumo", "testdata", "cenario_despacho.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		linhas := strings.Split(strings.TrimSpace(string(b)), "\n")
		primeira := linhas[0]

		// 1. Parcial -> completo na onda 1 (substitui ocorrido_em inferido 10:00:00 pelo usage real 10:00:02).
		o1 := novaOnda(146)
		if _, err := st.RegistrarConsumo(ctxAna, &coord, o1, extrair(primeira)); err != nil {
			t.Fatalf("B8 parcial: %v", err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, o1, extrair(string(b))); err != nil {
			t.Fatalf("B8 completar após parcial não deveria dar conflito_consumo: %v", err)
		}
		rel1, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: o1})
		if err != nil {
			t.Fatal(err)
		}
		if rel1.Resumo.Tokens.Entrada == nil || *rel1.Resumo.Tokens.Entrada != 1200 || rel1.Resumo.Tokens.TurnosCompartilhados != 1 {
			t.Fatalf("B8 após completar esperava 1200 tokens e 1 compartilhado, veio %+v", rel1.Resumo.Tokens)
		}

		// 2. Ordem inversa: completo -> replay parcial da 1ª linha preserva compartilhado sem conflito nem novo diário!
		rInv, err := st.RegistrarConsumo(ctxAna, &coord, o1, extrair(primeira))
		if err != nil {
			t.Fatalf("B8 replay parcial após completo não deveria conflitar: %v", err)
		}
		if rInv.DiarioRegistrado {
			t.Fatalf("B8 replay parcial puro não deveria gravar novo evento no diário: %+v", rInv)
		}
		rel2, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: o1})
		if err != nil {
			t.Fatal(err)
		}
		if rel2.Resumo.Tokens.TurnosCompartilhados != 1 || *rel2.Resumo.Tokens.Entrada != 1200 {
			t.Fatalf("B8 replay parcial rebaixou ou alterou turno: %+v", rel2.Resumo.Tokens)
		}
	})

	// B9: Acumulados 100->130 em ordem inversa, concorrente, replay só do segundo, completar sem usage, reinício 40 e empate temporal.
	t.Run("B9_acumulado_inverso_concorrente_replay_e_empate", func(t *testing.T) {
		t1 := `{"evento":"turn_usage","sessao_id":"s-b9-inv","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		t2 := `{"evento":"turn_usage","sessao_id":"s-b9-inv","turn_id":"t2","timestamp":"2026-12-18T15:01:00Z","modo_tokens":"acumulado","tokens_entrada":130}`
		t3 := `{"evento":"turn_usage","sessao_id":"s-b9-inv","turn_id":"t3","timestamp":"2026-12-18T15:02:00Z","modo_tokens":"acumulado","tokens_entrada":40}`

		// 1. Ordem inversa: 130 primeiro, depois 100 -> total determinístico 130!
		oInv := novaOnda(201)
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oInv, extrair(t2)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oInv, extrair(t1)); err != nil {
			t.Fatal(err)
		}
		relInv, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oInv})
		if err != nil {
			t.Fatal(err)
		}
		if relInv.Resumo.Tokens.Entrada == nil || *relInv.Resumo.Tokens.Entrada != 130 {
			t.Fatalf("B9 ordem inversa 130->100 deveria totalizar 130, veio %v", relInv.Resumo.Tokens.Entrada)
		}

		// 2. Replay só do segundo arquivo (130) -> sem conflito e sem novo diário!
		rRep, err := st.RegistrarConsumo(ctxAna, &coord, oInv, extrair(t2))
		if err != nil {
			t.Fatalf("B9 replay só do segundo arquivo não deveria conflitar: %v", err)
		}
		if rRep.TurnosDuplicados != 1 || rRep.DiarioRegistrado {
			t.Fatalf("B9 replay só do segundo deveria ser replay puro: %+v", rRep)
		}

		// 3. Reinício em 40 -> total 170!
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oInv, extrair(t3)); err != nil {
			t.Fatal(err)
		}
		relRei, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oInv})
		if err != nil {
			t.Fatal(err)
		}
		if relRei.Resumo.Tokens.Entrada == nil || *relRei.Resumo.Tokens.Entrada != 170 {
			t.Fatalf("B9 após reinício em 40 esperava 170, veio %v", relRei.Resumo.Tokens.Entrada)
		}

		// 4. Concorrência: 100 e 130 em goroutines simultâneas -> sempre 130!
		oConc := novaOnda(202)
		c1 := strings.ReplaceAll(t1, "s-b9-inv", "s-b9-conc")
		c2 := strings.ReplaceAll(t2, "s-b9-inv", "s-b9-conc")
		var wg sync.WaitGroup
		wg.Add(2)
		var e1, e2 error
		go func() { defer wg.Done(); _, e1 = st.RegistrarConsumo(ctxAna, &coord, oConc, extrair(c1)) }()
		go func() { defer wg.Done(); _, e2 = st.RegistrarConsumo(ctxAna, &coord, oConc, extrair(c2)) }()
		wg.Wait()
		if e1 != nil || e2 != nil {
			t.Fatalf("B9 concorrente erros: e1=%v e2=%v", e1, e2)
		}
		relConc, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oConc})
		if err != nil {
			t.Fatal(err)
		}
		if relConc.Resumo.Tokens.Entrada == nil || *relConc.Resumo.Tokens.Entrada != 130 {
			t.Fatalf("B9 concorrente deveria ser deterministicamente 130, veio %v", relConc.Resumo.Tokens.Entrada)
		}

		// 5. Completar turno sem usage com acumulado 100 e depois receber 130 -> 130!
		oComp := novaOnda(203)
		semU := `{"evento":"turn_usage","sessao_id":"s-b9-comp","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","tem_usage":false}`
		comU1 := `{"evento":"turn_usage","sessao_id":"s-b9-comp","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		comU2 := `{"evento":"turn_usage","sessao_id":"s-b9-comp","turn_id":"t2","timestamp":"2026-12-18T15:01:00Z","modo_tokens":"acumulado","tokens_entrada":130}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oComp, extrair(semU)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oComp, extrair(comU1)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oComp, extrair(comU2)); err != nil {
			t.Fatal(err)
		}
		relComp, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oComp})
		if err != nil {
			t.Fatal(err)
		}
		if relComp.Resumo.Tokens.Entrada == nil || *relComp.Resumo.Tokens.Entrada != 130 {
			t.Fatalf("B9 completar sem usage -> acumulado 100 -> 130 deveria somar 130, veio %v", relComp.Resumo.Tokens.Entrada)
		}

		// 6. Empate temporal em acumulados -> registra lacuna TurnosAcumuladoOrdemIncerta.
		oEmp := novaOnda(204)
		em1 := `{"evento":"turn_usage","sessao_id":"s-b9-emp","turn_id":"a","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		em2 := `{"evento":"turn_usage","sessao_id":"s-b9-emp","turn_id":"b","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":130}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oEmp, extrair(em1+"\n"+em2)); err != nil {
			t.Fatal(err)
		}
		relEmp, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oEmp})
		if err != nil {
			t.Fatal(err)
		}
		if relEmp.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta < 1 {
			t.Fatalf("B9 empate temporal deveria marcar lacuna TurnosAcumuladoOrdemIncerta >= 1, veio %d", relEmp.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta)
		}
	})

	// B6: Janelas adjacentes [de, ate) sem dupla contagem na fronteira + chamada atravessando o corte.
	t.Run("B6_janelas_adjacentes_e_travessia", func(t *testing.T) {
		oB6 := novaOnda(205)
		ev1 := `{"evento":"tool_call","sessao_id":"sb6","call_id":"c1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n" +
			`{"evento":"tool_result","sessao_id":"sb6","call_id":"c1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB6, extrair(ev1)); err != nil {
			t.Fatal(err)
		}
		j1, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB6, Ate: "2026-12-18T14:00:01Z"})
		if err != nil {
			t.Fatal(err)
		}
		j2, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB6, De: "2026-12-18T14:00:01Z"})
		if err != nil {
			t.Fatal(err)
		}
		if j1.Resumo.InvocacoesCoordenador != 1 || *j1.Resumo.CharsRespostaTotal != 3 || *j1.Resumo.TempoOcupadoMS != 1000 {
			t.Fatalf("B6 1ª janela esperada 1/3/1000ms, veio %d/%v/%v", j1.Resumo.InvocacoesCoordenador, j1.Resumo.CharsRespostaTotal, j1.Resumo.TempoOcupadoMS)
		}
		if j2.Resumo.InvocacoesCoordenador != 0 || j2.Resumo.CharsRespostaTotal != nil || j2.Resumo.TempoOcupadoMS != nil {
			t.Fatalf("B6 2ª janela adjacente deveria ter 0/nil/nil (sem dupla contagem), veio %d/%v/%v", j2.Resumo.InvocacoesCoordenador, j2.Resumo.CharsRespostaTotal, j2.Resumo.TempoOcupadoMS)
		}

		// Chamada atravessando a fronteira 14:10:00 -> 14:10:02: contador só na 1ª janela, duração recortada (1000ms + 1000ms).
		evCross := `{"evento":"tool_call","sessao_id":"sb6","call_id":"c2","inicio_em":"2026-12-18T14:10:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n" +
			`{"evento":"tool_result","sessao_id":"sb6","call_id":"c2","fim_em":"2026-12-18T14:10:02Z","exit_code":0,"saida":"Olá"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB6, extrair(evCross)); err != nil {
			t.Fatal(err)
		}
		c1, _ := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB6, De: "2026-12-18T14:10:00Z", Ate: "2026-12-18T14:10:01Z"})
		c2, _ := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB6, De: "2026-12-18T14:10:01Z", Ate: "2026-12-18T14:10:03Z"})
		if c1.Resumo.InvocacoesCoordenador != 1 || c2.Resumo.InvocacoesCoordenador != 0 {
			t.Fatalf("B6 chamada atravessando fronteira não pode contar em duas janelas: c1=%d c2=%d", c1.Resumo.InvocacoesCoordenador, c2.Resumo.InvocacoesCoordenador)
		}
		if c1.Resumo.TempoOcupadoMS == nil || *c1.Resumo.TempoOcupadoMS != 1000 || c2.Resumo.TempoOcupadoMS == nil || *c2.Resumo.TempoOcupadoMS != 1000 {
			t.Fatalf("B6 duração recortada esperada 1000ms + 1000ms, veio c1=%v c2=%v", c1.Resumo.TempoOcupadoMS, c2.Resumo.TempoOcupadoMS)
		}
	})

	// B4: Resultado isolado sem papel preserva papel "revisao", conflita se papel explícito divergir, e mantém erro de uso orq.
	t.Run("B4_papel_implicito_conflito_e_erro_uso", func(t *testing.T) {
		oB4 := novaOnda(206)
		callRev := `{"evento":"tool_call","sessao_id":"sb4r3","call_id":"r1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq metricas --invalido","papel":"revisao"}`
		resSemPapel := `{"evento":"tool_result","sessao_id":"sb4r3","call_id":"r1","fim_em":"2026-12-18T14:00:01Z","exit_code":2,"is_error":true,"saida":"{\"error\":{\"code\":\"uso\",\"cause\":\"unknown flag\"}}"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB4, extrair(callRev)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB4, extrair(resSemPapel)); err != nil {
			t.Fatalf("B4 resultado isolado sem papel deveria completar preservando revisao: %v", err)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB4, Papel: "revisao"})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.InvocacoesCoordenador != 1 || rel.Resumo.ErrosUso != 1 {
			t.Fatalf("B4 esperava papel=revisao preservado e ErrosUso=1, veio inv=%d errosUso=%d", rel.Resumo.InvocacoesCoordenador, rel.Resumo.ErrosUso)
		}

		// Papel explicitamente conflitante deve ser recusado!
		resPapelConf := `{"evento":"tool_result","sessao_id":"sb4r3","call_id":"r1","papel":"implementacao","fim_em":"2026-12-18T14:00:01Z","exit_code":2,"is_error":true}`
		_, err = st.RegistrarConsumo(ctxAna, &coord, oB4, extrair(resPapelConf))
		if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("B4 papel explicitamente conflitante deveria retornar conflito_consumo, veio %v", err)
		}
	})

	// B10: Dois escopos sem US/fases -> inconclusiva; escopo revisao sem qualidade verificável -> inconclusiva.
	t.Run("B10_dois_ausentes_e_revisao_sem_qualidade", func(t *testing.T) {
		res := central.ResumoConsumo{InvocacoesCoordenador: 4, CharsRespostaTotal: ptrI64(240), TempoOcupadoMS: ptrI64(2000)}
		recV1 := central.RecorteBaseConsumo{Identificador: "a", Escopo: "onda", AutorizacaoAte: "mr-pronta", CoberturaMinimaOK: true}
		recV2 := central.RecorteBaseConsumo{Identificador: "b", Escopo: "onda", AutorizacaoAte: "mr-pronta", CoberturaMinimaOK: true}
		compAus := central.CompararConsumo(recV1, recV2, res, res)
		if compAus.Status != "inconclusiva" || compAus.RecorteEquivalente {
			t.Fatalf("B10 dois recortes sem US/fases não podem ser conclusivos: %+v", compAus)
		}

		recRev1 := central.RecorteBaseConsumo{Identificador: "atual", Escopo: "revisao", AutorizacaoAte: "mr-pronta", US: []string{"orq/146"}, Fases: []string{"revisao"}, CoberturaMinimaOK: true}
		recRev2 := central.RecorteBaseConsumo{Identificador: "cenario-revisao-v1", Escopo: "revisao", AutorizacaoAte: "mr-pronta", US: []string{"orq/146"}, Fases: []string{"revisao"}, CoberturaMinimaOK: true}
		compRev := central.CompararConsumo(recRev1, recRev2, res, res)
		if compRev.Status != "inconclusiva" || compRev.RecorteEquivalente {
			t.Fatalf("B10 revisão sem qualidade comprovada não pode ser conclusiva: %+v", compRev)
		}
	})

	// B7 (menor): Bloqueio rodada 1 e retomada rodada 2 com mesma referência NÃO fecham par.
	t.Run("B7_bloqueio_retomada_rodadas_distintas", func(t *testing.T) {
		oB7 := novaOnda(207)
		u := refs.US{Projeto: "orq", Ref: 207}
		if _, err := st.RegistrarTelemetria(ctxAna, &coord, u, central.NovoEventoTelemetria{
			Tipo: "bloqueio", Chave: "b7-blq-r1", Rodada: ptrInt(1), Referencia: ptrStr("P1"), OrigemEm: ptrStr("2026-12-18T18:00:00Z"),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarTelemetria(ctxAna, &coord, u, central.NovoEventoTelemetria{
			Tipo: "retomada", Chave: "b7-ret-r2", Rodada: ptrInt(2), Referencia: ptrStr("P1"), OrigemEm: ptrStr("2026-12-18T18:00:20Z"),
		}); err != nil {
			t.Fatal(err)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB7, US: &u})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.TempoEsperaBrutoMS != nil || rel.Resumo.Lacunas.ParesEsperaEmAberto != 1 {
			t.Fatalf("B7 bloqueio r1 + retomada r2 não devem fechar par; espera=%v abertos=%d", rel.Resumo.TempoEsperaBrutoMS, rel.Resumo.Lacunas.ParesEsperaEmAberto)
		}
	})
}
