package central_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestRegressaoR5SondasStore converte em asserções rigorosas todas as sondas da revisão R4
// (qa-r4/recheck.go: pair 0..5 e tie-filter 0..3) nos cinco modos (lote único, direto, inverso,
// replay puro e concorrência) num único PostgreSQL isolado.
func TestRegressaoR5SondasStore(t *testing.T) {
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
	coordAna, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-r5", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	criarOnda := func(refNum int) int64 {
		t.Helper()
		o, err := st.CriarOnda(ctxAna, coordAna, central.NovaOnda{
			Titulo: fmt.Sprintf("R5 %d", refNum),
			Nome:   fmt.Sprintf("r5-%d", refNum),
			US:     []refs.US{{Projeto: "orq", Ref: refNum}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return o.ID
	}
	executarCincoModos := func(t *testing.T, baseRef int, p0, p1 string, validar func(t *testing.T, modo int, oid int64, errs []error, ultimoDiario bool)) {
		t.Helper()
		modos := [][]string{
			{p0 + p1},        // 0: lote único
			{p0, p1},         // 1: direto
			{p1, p0},         // 2: inverso
			{p0, p1, p0, p1}, // 3: replay
			{p0, p1},         // 4: concorrência
		}
		for j, ord := range modos {
			num := baseRef + j
			oid := criarOnda(num)
			sess := fmt.Sprintf("r5s%d", num)
			var errs []error
			ultimoDiario := false
			ch := make(chan error, len(ord))
			for idx, raw := range ord {
				r := strings.ReplaceAll(strings.ReplaceAll(raw, `"s"`, fmt.Sprintf(`"%s"`, sess)), `"tie"`, fmt.Sprintf(`"%s"`, sess))
				lote, err := consumo.ExtrairDeReader(strings.NewReader(r), consumo.OpcoesExtracao{})
				if err != nil {
					errs = append(errs, err)
					continue
				}
				if j == 4 {
					go func(l central.LoteConsumo) {
						_, er := st.RegistrarConsumo(ctxAna, &coordAna, oid, l)
						ch <- er
					}(lote)
				} else {
					rr, er := st.RegistrarConsumo(ctxAna, &coordAna, oid, lote)
					if er != nil {
						errs = append(errs, er)
					} else if idx >= 2 {
						ultimoDiario = ultimoDiario || rr.DiarioRegistrado
					}
				}
			}
			if j == 4 {
				for k := 0; k < len(ord); k++ {
					if er := <-ch; er != nil {
						errs = append(errs, er)
					}
				}
			}
			validar(t, j, oid, errs, ultimoDiario)
		}
	}

	call := `{"evento":"tool_call","sessao_id":"s","call_id":"1","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}` + "\n"
	result := `{"evento":"tool_result","sessao_id":"s","call_id":"1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}` + "\n"
	usage := `{"evento":"turn_usage","sessao_id":"s","turn_id":"t","timestamp":"2026-12-18T14:00:01Z","tokens_entrada":25}` + "\n"
	newCall := `{"evento":"tool_call","sessao_id":"s","call_id":"2","turn_id":"t","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"read","alvo":"a.go"}` + "\n"

	// P6 · B3 (pair 0): dois fragmentos distintos (a=3, b=3) -> 6 nos cinco modos + combinação com entrega final + conflito no mesmo fragmento.
	t.Run("P6_B3_pair0_fragmentos_distintos_cinco_modos", func(t *testing.T) {
		fragA := strings.Replace(result, `"saida"`, `"fragmento_id":"a","saida"`, 1)
		fragB := strings.Replace(result, `"saida"`, `"fragmento_id":"b","saida"`, 1)
		executarCincoModos(t, 900, call+fragA, fragB, func(t *testing.T, modo int, oid int64, errs []error, ultimoDiario bool) {
			if len(errs) != 0 {
				t.Fatalf("pair 0 modo %d erros inesperados: %v", modo, errs)
			}
			if modo == 3 && ultimoDiario {
				t.Fatalf("pair 0 replay puro gerou diário")
			}
			rel, err := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if err != nil {
				t.Fatal(err)
			}
			if rel.Resumo.CharsRespostaTotal == nil || *rel.Resumo.CharsRespostaTotal != 6 {
				t.Fatalf("pair 0 modo %d queria 6 chars, veio %v", modo, rel.Resumo.CharsRespostaTotal)
			}
			// Combinar com entrega final de 6 chars não duplica nem conflita.
			final6 := strings.ReplaceAll(strings.Replace(result, `"Olá"`, `"OláOlá"`, 1), `"s"`, fmt.Sprintf(`"r5s%d"`, 900+modo))
			lf, err := consumo.ExtrairDeReader(strings.NewReader(final6), consumo.OpcoesExtracao{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, lf); err != nil {
				t.Fatalf("pair 0 modo %d entrega final compatível falhou: %v", modo, err)
			}
			rel2, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if rel2.Resumo.CharsRespostaTotal == nil || *rel2.Resumo.CharsRespostaTotal != 6 {
				t.Fatalf("pair 0 modo %d após final queria 6 chars, veio %v", modo, rel2.Resumo.CharsRespostaTotal)
			}
			// Mesmo fragmento_id "a" com tamanho divergente (5 chars) deve conflitar sem alterar o 6 confirmado.
			fragAConflito := strings.ReplaceAll(strings.Replace(fragA, `"Olá"`, `"longo"`, 1), `"s"`, fmt.Sprintf(`"r5s%d"`, 900+modo))
			lc, err := consumo.ExtrairDeReader(strings.NewReader(fragAConflito), consumo.OpcoesExtracao{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, lc); err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
				t.Fatalf("pair 0 modo %d fragmento divergente deveria conflitar, veio %v", modo, err)
			}
		})
	})

	// P3 · B4 (pair 1 e pair 5): revisão vs coordenador explícito conflita nos 5 modos; sem papel + revisão -> 1 em revisão nos 5 modos.
	t.Run("P3_B4_pair1_e_pair5_cinco_modos", func(t *testing.T) {
		rcall := strings.Replace(call, `"ferramenta"`, `"papel":"revisao","ferramenta"`, 1)
		coordRes := strings.Replace(result, `"saida"`, `"papel":"coordenador","saida"`, 1)
		executarCincoModos(t, 910, rcall, coordRes, func(t *testing.T, modo int, oid int64, errs []error, _ bool) {
			if len(errs) == 0 || output.AsError(errs[0]).Code != central.CodigoConflitoConsumo {
				t.Fatalf("pair 1 modo %d esperava conflito_consumo, veio %v", modo, errs)
			}
		})

		revRes := strings.Replace(result, `"saida"`, `"papel":"revisao","saida"`, 1)
		executarCincoModos(t, 920, call, revRes, func(t *testing.T, modo int, oid int64, errs []error, ultimoDiario bool) {
			if len(errs) != 0 {
				t.Fatalf("pair 5 modo %d erros inesperados: %v", modo, errs)
			}
			if modo == 3 && ultimoDiario {
				t.Fatalf("pair 5 replay puro gerou diário")
			}
			qRev, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Papel: "revisao"})
			qCoord, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Papel: "coordenador"})
			if qRev.Resumo.InvocacoesCoordenador != 1 || qCoord.Resumo.InvocacoesCoordenador != 0 {
				t.Fatalf("pair 5 modo %d queria revisao=1 coord=0, veio %d/%d", modo, qRev.Resumo.InvocacoesCoordenador, qCoord.Resumo.InvocacoesCoordenador)
			}
		})
	})

	// P1 · B8 (pair 2): shell 1 sem turn_id + read 2 no turno t + usage 25 + complemento de 1 no turno t -> 25 total, read=nil, shell=nil nos 5 modos.
	t.Run("P1_B8_pair2_vinculo_tardio_cinco_modos", func(t *testing.T) {
		callSemTurno := strings.Replace(call, `"turn_id":"t",`, "", 1)
		executarCincoModos(t, 930, callSemTurno+newCall+usage, call, func(t *testing.T, modo int, oid int64, errs []error, ultimoDiario bool) {
			if len(errs) != 0 {
				t.Fatalf("pair 2 modo %d erros inesperados: %v", modo, errs)
			}
			if modo == 3 && ultimoDiario {
				t.Fatalf("pair 2 replay puro gerou diário")
			}
			relTot, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			relRead, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Ferramenta: "read"})
			relShell, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Ferramenta: "shell"})
			if relTot.Resumo.Tokens.Entrada == nil || *relTot.Resumo.Tokens.Entrada != 25 {
				t.Fatalf("pair 2 modo %d total queria 25, veio %v", modo, relTot.Resumo.Tokens.Entrada)
			}
			if relRead.Resumo.Tokens.Entrada != nil || relShell.Resumo.Tokens.Entrada != nil {
				t.Fatalf("pair 2 modo %d nenhuma ferramenta deveria ter tokens exclusivos: read=%v shell=%v", modo, relRead.Resumo.Tokens.Entrada, relShell.Resumo.Tokens.Entrada)
			}
		})
	})

	// P2 · B9 (pair 3, pair 4 e tie-filter 0..3): modo omitido compatível, acumulado divergente conflita, e empate propaga através do filtro de fase.
	t.Run("P2_B9_pair3_pair4_e_tie_filter", func(t *testing.T) {
		tie := `{"evento":"turn_usage","sessao_id":"tie","turn_id":"a","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100,"fase":"despacho"}` + "\n"
		omit := strings.Replace(tie, `"modo_tokens":"acumulado",`, "", 1)
		// pair 3: modo omitido 100 + acumulado 100 -> aceito nos 5 modos com total 100.
		executarCincoModos(t, 940, omit, tie, func(t *testing.T, modo int, oid int64, errs []error, ultimoDiario bool) {
			if len(errs) != 0 {
				t.Fatalf("pair 3 modo %d erros inesperados: %v", modo, errs)
			}
			if modo == 3 && ultimoDiario {
				t.Fatalf("pair 3 replay puro gerou diário")
			}
			rel, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			if rel.Resumo.Tokens.Entrada == nil || *rel.Resumo.Tokens.Entrada != 100 {
				t.Fatalf("pair 3 modo %d queria 100 tokens, veio %v", modo, rel.Resumo.Tokens.Entrada)
			}
		})

		// pair 4: acumulado 100 vs 130 no mesmo turno -> conflito nos 5 modos.
		tie130 := strings.Replace(tie, "100", "130", 1)
		executarCincoModos(t, 950, tie, tie130, func(t *testing.T, modo int, oid int64, errs []error, _ bool) {
			if len(errs) == 0 || output.AsError(errs[0]).Code != central.CodigoConflitoConsumo {
				t.Fatalf("pair 4 modo %d esperava conflito_consumo, veio %v", modo, errs)
			}
		})

		// tie-filter: empate de timestamp ou ausência na espera propaga lacuna e omite totais/percentuais mesmo após filtro Fase="despacho".
		bFix, err := os.ReadFile("../consumo/testdata/cenario_despacho.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		base, err := consumo.CarregarLinhaDeBase("../../docs/eficiencia/linha-de-base-v1.json")
		if err != nil {
			t.Fatal(err)
		}
		ed, err := base.BuscarEntrada("cenario-despacho-v1")
		if err != nil {
			t.Fatal(err)
		}

		for i := 0; i < 6; i++ {
			num := 960 + i
			oid := criarOnda(num)
			valDesp, valEsp := 100, 130
			if i >= 4 {
				valDesp, valEsp = 130, 100 // valores trocados (probe.log)
			}
			x := fmt.Sprintf(`{"evento":"turn_usage","sessao_id":"tie%d","turn_id":"a","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":%d,"fase":"despacho"}`, num, valDesp)
			y := fmt.Sprintf(`{"evento":"turn_usage","sessao_id":"tie%d","turn_id":"b","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":%d,"fase":"espera"}`, num, valEsp)
			if i%2 == 1 {
				y = strings.ReplaceAll(y, `"timestamp":"2026-12-18T15:00:00Z",`, "")
			}
			if i == 2 || i == 3 || i == 5 {
				x = strings.Replace(x, `"a"`, `"b"`, 1)
				y = strings.Replace(y, `"b"`, `"a"`, 1)
			}
			fixture := strings.ReplaceAll(strings.ReplaceAll(string(bFix), "cen-desp-1", fmt.Sprintf("fixture%d", num)), "orq/146", fmt.Sprintf("orq/%d", num))
			lote, err := consumo.ExtrairDeReader(strings.NewReader(fixture+"\n"+x+"\n"+y), consumo.OpcoesExtracao{})
			if err != nil {
				t.Fatalf("tie-filter %d extrair: %v", i, err)
			}
			if _, err := st.RegistrarConsumo(ctxAna, &coordAna, oid, lote); err != nil {
				t.Fatalf("tie-filter %d registrar: %v", i, err)
			}
			relAll, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid})
			relDesp, _ := st.ConsultarConsumo(ctxAna, &coordAna, central.FiltroConsumo{OndaID: oid, Fase: "despacho"})
			if relAll.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta == 0 || relAll.Resumo.Tokens.Entrada != nil {
				t.Errorf("tie-filter %d global: queria lacuna > 0 e Tokens.Entrada == nil, veio lacuna=%d entrada=%v", i, relAll.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta, relAll.Resumo.Tokens.Entrada)
			}
			if relDesp.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta == 0 || relDesp.Resumo.Tokens.Entrada != nil {
				t.Errorf("tie-filter %d filtrado despacho: queria lacuna > 0 e Tokens.Entrada == nil, veio lacuna=%d entrada=%v", i, relDesp.Resumo.Lacunas.TurnosAcumuladoOrdemIncerta, relDesp.Resumo.Tokens.Entrada)
			}
			rbase := ed.Recorte
			rbase.US = []string{fmt.Sprintf("orq/%d", num)}
			cmp := central.CompararConsumo(central.RecorteDeRelatorio("teste", "despacho", relDesp), rbase, relDesp.Resumo, ed.Resumo)
			for _, ind := range cmp.Indicadores {
				if ind.Indicador == "tokens_entrada" {
					if ind.Status != "inconclusiva" || ind.VariacaoPct != nil {
						t.Errorf("tie-filter %d tokens_entrada deveria ser inconclusiva com pct nil, veio status=%s pct=%v", i, ind.Status, ind.VariacaoPct)
					}
				} else if ind.Indicador == "invocacoes_coordenador" || ind.Indicador == "chars_resposta_total" {
					if ind.Status != "conclusiva" {
						t.Errorf("tie-filter %d %s deveria permanecer conclusiva, veio %s (%s)", i, ind.Indicador, ind.Status, ind.Motivo)
					}
				}
			}
		}
	})
}
