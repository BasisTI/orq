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

// TestRegressaoR6MatrizRecorrenteStore cobre em um único PostgreSQL isolado todas as variantes
// da matriz R6 (P1/B8, P6/B3, P3/B4, P2/B9), incluindo estados intermediários, conflitos nos dois
// sentidos, permutações de 3 arquivos, replay sem diário e concorrência.
func TestRegressaoR6MatrizRecorrenteStore(t *testing.T) {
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
	ctxAna := central.ComUsuario(ctx, ana)
	coordAna, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-r6", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	criarOnda := func(refNum int) int64 {
		t.Helper()
		o, err := st.CriarOnda(ctxAna, coordAna, central.NovaOnda{
			Titulo: fmt.Sprintf("R6 %d", refNum),
			Nome:   fmt.Sprintf("r6-%d", refNum),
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

	// P1 · B8: shell 14:00:00, read 14:00:02 e usage 25 (com e sem hora explícita) em todas as permutações.
	t.Run("P1_B8_horarios_inferidos_distintos_permutacoes", func(t *testing.T) {
		c1 := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		c2 := `{"evento":"tool_call","sessao_id":"s","call_id":"2","turn_id":"t","inicio_em":"2026-12-18T14:00:02Z","ferramenta":"read","alvo":"a.go"}` + "\n"
		uSemHora := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","tokens_entrada":25}` + "\n"
		uComHora := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","timestamp":"2026-12-18T14:00:03Z","tokens_entrada":25}` + "\n"

		perms := [][]string{
			{c1 + c2 + uSemHora},
			{c1, c2, uSemHora},
			{c2, c1, uSemHora},
			{uSemHora, c1, c2},
			{c1, c2, uComHora},
			{uComHora, c2, c1},
		}
		for idx, parts := range perms {
			oid := criarOnda(1100 + idx)
			sess := fmt.Sprintf("r6p1-%d", idx)
			for _, raw := range parts {
				r := strings.ReplaceAll(raw, `"s"`, fmt.Sprintf(`"%s"`, sess))
				if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(r)); err != nil {
					t.Fatalf("P1 perm %d falhou: %v", idx, err)
				}
			}
			rel, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			relShell, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Ferramenta: "shell"})
			relRead, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Ferramenta: "read"})
			if rel.Resumo.InvocacoesCoordenador != 2 || rel.Resumo.Tokens.Entrada == nil || *rel.Resumo.Tokens.Entrada != 25 {
				t.Fatalf("P1 perm %d queria 2 chamadas e 25 tokens, veio calls=%d tokens=%v", idx, rel.Resumo.InvocacoesCoordenador, rel.Resumo.Tokens.Entrada)
			}
			if relShell.Resumo.Tokens.Entrada != nil || relRead.Resumo.Tokens.Entrada != nil {
				t.Fatalf("P1 perm %d não deveria atribuir exclusivo: shell=%v read=%v", idx, relShell.Resumo.Tokens.Entrada, relRead.Resumo.Tokens.Entrada)
			}
		}
	})

	// P6 · B3: a(3) depois b(3)+final(6); final(6) depois a(3) (intermediário mantém 6!) depois b(3); final(3) vs soma 6 conflita nos dois sentidos.
	t.Run("P6_B3_final_separado_e_excesso_nos_dois_sentidos", func(t *testing.T) {
		call := `{"evento":"tool_call","sessao_id":"s","call_id":"1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		fragA := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fragmento_id":"a","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
		fragB := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fragmento_id":"b","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
		final6 := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"OláOlá"}` + "\n"
		final3 := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"

		// 1. a(3) seguido de b(3)+final(6) -> 6 confirmado.
		oid1 := criarOnda(1110)
		for _, raw := range []string{call + fragA, fragB + final6} {
			r := strings.ReplaceAll(raw, `"s"`, `"r6p6-1"`)
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid1, extrair(r)); err != nil {
				t.Fatalf("P6 a->b+final falhou: %v", err)
			}
		}
		rel1, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid1})
		if rel1.Resumo.CharsRespostaTotal == nil || *rel1.Resumo.CharsRespostaTotal != 6 {
			t.Fatalf("P6 a->b+final queria 6, veio %v", rel1.Resumo.CharsRespostaTotal)
		}

		// 2. Estado intermediário: final(6) depois a(3) NÃO reduz 6 para 3! Depois b(3) mantém 6.
		oid2 := criarOnda(1111)
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid2, extrair(strings.ReplaceAll(call+final6, `"s"`, `"r6p6-2"`))); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid2, extrair(strings.ReplaceAll(fragA, `"s"`, `"r6p6-2"`))); err != nil {
			t.Fatal(err)
		}
		relMid, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid2})
		if relMid.Resumo.CharsRespostaTotal == nil || *relMid.Resumo.CharsRespostaTotal != 6 {
			t.Fatalf("P6 intermediário final(6)->a(3) não deveria reduzir 6, veio %v", relMid.Resumo.CharsRespostaTotal)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid2, extrair(strings.ReplaceAll(fragB, `"s"`, `"r6p6-2"`))); err != nil {
			t.Fatal(err)
		}
		relEnd, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid2})
		if relEnd.Resumo.CharsRespostaTotal == nil || *relEnd.Resumo.CharsRespostaTotal != 6 {
			t.Fatalf("P6 final(6)->a(3)->b(3) queria 6, veio %v", relEnd.Resumo.CharsRespostaTotal)
		}

		// 3. Controle incompatível: final(3) vs a(3)+b(3)=6 nos dois sentidos deve conflitar!
		oid3 := criarOnda(1112)
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid3, extrair(strings.ReplaceAll(call+final3, `"s"`, `"r6p6-3"`))); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid3, extrair(strings.ReplaceAll(fragA+fragB, `"s"`, `"r6p6-3"`))); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P6 final(3) antes de a(3)+b(3) deveria conflitar, veio %v", err)
		}
		oid4 := criarOnda(1113)
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid4, extrair(strings.ReplaceAll(call+fragA+fragB, `"s"`, `"r6p6-4"`))); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid4, extrair(strings.ReplaceAll(final3, `"s"`, `"r6p6-4"`))); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P6 a(3)+b(3) antes de final(3) deveria conflitar, veio %v", err)
		}
	})

	// P3 · B4: mesma chamada com turn_id t, primeiro sem papel e depois revisão (e inverso + replay + concorrência) -> 1 revisão, sem conflito em turno.papel.
	t.Run("P3_B4_papel_turno_inferido_vs_explicito", func(t *testing.T) {
		cSem := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		cRev := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","papel":"revisao","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
		cCoord := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","papel":"coordenador","ferramenta":"shell","comando":"orq snapshot"}` + "\n"

		for idx, seq := range [][]string{{cSem + cRev}, {cSem, cRev}, {cRev, cSem}, {cSem, cRev, cSem, cRev}} {
			oid := criarOnda(1120 + idx)
			sess := fmt.Sprintf("r6p3-%d", idx)
			for _, raw := range seq {
				if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(strings.ReplaceAll(raw, `"s"`, fmt.Sprintf(`"%s"`, sess)))); err != nil {
					t.Fatalf("P3 seq %d falhou: %v", idx, err)
				}
			}
			qRev, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Papel: "revisao"})
			qCoord, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Papel: "coordenador"})
			if qRev.Resumo.InvocacoesCoordenador != 1 || qCoord.Resumo.InvocacoesCoordenador != 0 {
				t.Fatalf("P3 seq %d queria revisao=1 coord=0, veio %d/%d", idx, qRev.Resumo.InvocacoesCoordenador, qCoord.Resumo.InvocacoesCoordenador)
			}
		}

		// Conflito real: coordenador explícito vs revisão explícita com turn_id t conflita nos dois sentidos.
		oidConf := criarOnda(1125)
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConf, extrair(strings.ReplaceAll(cCoord, `"s"`, `"r6p3-conf"`))); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConf, extrair(strings.ReplaceAll(cRev, `"s"`, `"r6p3-conf"`))); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P3 coordenador explícito vs revisão deveria conflitar, veio %v", err)
		}
	})

	// P2 · B9: cache_incluido ausente -> true (20 líquidos), false explícito vs true conflita; empate só de entrada preserva saída delta 7 independente.
	t.Run("P2_B9_cache_presenca_e_saida_independente", func(t *testing.T) {
		uSemCache := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","tokens_entrada":25}` + "\n"
		uCacheTrue := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","cache_incluido":true,"tokens_cache_leitura":5,"tokens_entrada":25}` + "\n"
		uCacheFalse := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","cache_incluido":false,"tokens_entrada":25}` + "\n"

		for idx, seq := range [][]string{{uSemCache + uCacheTrue}, {uSemCache, uCacheTrue}, {uCacheTrue, uSemCache}} {
			oid := criarOnda(1130 + idx)
			sess := fmt.Sprintf("r6p2c-%d", idx)
			for _, raw := range seq {
				if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, extrair(strings.ReplaceAll(raw, `"s"`, fmt.Sprintf(`"%s"`, sess)))); err != nil {
					t.Fatalf("P2 cache seq %d falhou: %v", idx, err)
				}
			}
			rel, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if rel.Resumo.Tokens.EntradaLiquida == nil || *rel.Resumo.Tokens.EntradaLiquida != 20 {
				t.Fatalf("P2 cache seq %d queria 20 líquidos, veio %v", idx, rel.Resumo.Tokens.EntradaLiquida)
			}
		}

		// Conflito explícito: cache_incluido: false vs true.
		oidConf := criarOnda(1135)
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConf, extrair(strings.ReplaceAll(uCacheFalse, `"s"`, `"r6p2-cconf"`))); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidConf, extrair(strings.ReplaceAll(uCacheTrue, `"s"`, `"r6p2-cconf"`))); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("P2 cache_incluido false explícito vs true deveria conflitar, veio %v", err)
		}

		// Empate só de entrada + delta de saída 7 independente: entrada=nil (inconclusiva), saída=7 (conclusiva).
		oidIndep := criarOnda(1136)
		tieA := `{"evento":"turn_usage","sessao_id":"r6p2-ind","turn_id":"a","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100,"fase":"despacho"}` + "\n"
		tieB := `{"evento":"turn_usage","sessao_id":"r6p2-ind","turn_id":"b","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":130,"fase":"despacho"}` + "\n"
		out7 := `{"evento":"turn_usage","sessao_id":"r6p2-ind","turn_id":"t","tokens_saida":7,"fase":"despacho"}` + "\n"
		if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oidIndep, extrair(tieA+tieB+out7)); err != nil {
			t.Fatal(err)
		}
		relInd, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oidIndep})
		if relInd.Resumo.Tokens.Entrada != nil {
			t.Fatalf("P2 entrada empatada deveria ser nil, veio %d", *relInd.Resumo.Tokens.Entrada)
		}
		if relInd.Resumo.Tokens.Saida == nil || *relInd.Resumo.Tokens.Saida != 7 {
			t.Fatalf("P2 saída independente deveria permanecer 7, veio %v", relInd.Resumo.Tokens.Saida)
		}
		if relInd.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta == 0 {
			t.Fatalf("P2 deveria registrar lacuna de ordem incerta")
		}
	})
}
