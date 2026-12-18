package central_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestRegressaoR2TodosOsAchadosStore converte todos os contraexemplos da R1 (B1, B2, B4, B5, B6, B7, B8, B9, B10, S2, S3, S5)
// em asserções estritas sobre PostgreSQL real.
func TestRegressaoR2TodosOsAchadosStore(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-r2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	novaOnda := func(n int) int64 {
		o, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
			Titulo: "Onda R2",
			Nome:   "r2-" + string(rune('a'+n%26)) + string(rune('0'+n%10)),
			US:     []refs.US{{Projeto: "orq", Ref: n}},
		})
		if err != nil {
			t.Fatalf("CriarOnda(%d): %v", n, err)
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

	// --- S5: Validar os 3 cenários sintéticos contra docs/eficiencia/linha-de-base-v1.json pela Store real! ---
	t.Run("S5_cenarios_sinteticos_store_bate_com_json", func(t *testing.T) {
		arq, err := consumo.CarregarLinhaDeBase(filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json"))
		if err != nil {
			t.Fatalf("CarregarLinhaDeBase: %v", err)
		}
		oCen := novaOnda(146)
		for _, fase := range []string{"despacho", "revisao", "espera"} {
			b, err := os.ReadFile(filepath.Join("..", "consumo", "testdata", "cenario_"+fase+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.RegistrarConsumo(ctxAna, &coord, oCen, extrair(string(b))); err != nil {
				t.Fatalf("RegistrarConsumo(%s): %v", fase, err)
			}
			rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oCen, Fase: fase})
			if err != nil {
				t.Fatalf("ConsultarConsumo(%s): %v", fase, err)
			}
			ent, err := arq.BuscarEntrada("cenario-" + fase + "-v1")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(rel.Resumo, ent.Resumo) {
				t.Fatalf("S5 divergência no cenário %s:\n  store = %+v\n  json  = %+v", fase, rel.Resumo, ent.Resumo)
			}
		}

		// B6: --de 2026-12-18T12:00:00Z não pode excluir eventos com .600Z!
		relB6, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oCen, Fase: "espera", De: "2026-12-18T12:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		if relB6.Resumo.InvocacoesCoordenador != 4 || relB6.Resumo.TempoEsperaLiquidoMS == nil || *relB6.Resumo.TempoEsperaLiquidoMS != 1000 {
			t.Fatalf("B6: --de 12:00:00Z deveria preservar 4 chamadas e 1000ms líquidos, veio inv=%d liq=%v",
				relB6.Resumo.InvocacoesCoordenador, relB6.Resumo.TempoEsperaLiquidoMS)
		}

		// B8: No cenário despacho (turno compartilhado), filtrar por ferramenta web/read/shell NÃO replica 1200 tokens!
		for _, ferr := range []string{"web", "read", "shell"} {
			relF, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oCen, Fase: "despacho", Ferramenta: ferr})
			if err != nil {
				t.Fatal(err)
			}
			if relF.Resumo.Tokens.Entrada != nil {
				t.Fatalf("B8: ferramenta %s não deveria herdar tokens de turno compartilhado, veio %d", ferr, *relF.Resumo.Tokens.Entrada)
			}
		}
	})

	// --- B1: Transferência de US entre donos não contamina atividade global da onda antiga ---
	t.Run("B1_visibilidade_atividade_global_apos_transferencia", func(t *testing.T) {
		oTransf := novaOnda(150)
		lAtiv := extrair(`{"evento":"tool_call","sessao_id":"sb1","call_id":"a1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot","us":"orq/150","ciclo":1}` + "\n" +
			`{"evento":"tool_result","sessao_id":"sb1","call_id":"a1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"ok"}`)
		lSleep := extrair(`{"evento":"tool_call","sessao_id":"sb1","call_id":"sl1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"sleep 1"}` + "\n" +
			`{"evento":"tool_result","sessao_id":"sb1","call_id":"sl1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"ok"}`)
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oTransf, lAtiv); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oTransf, lSleep); err != nil {
			t.Fatal(err)
		}
		if _, err := st.EncerrarOnda(ctxAna, coord.Nome, oTransf); err != nil {
			t.Fatal(err)
		}
		bob, _ := st.GarantirUsuario(ctx, "bob-b1", "Bob B1")
		ctxBob := central.ComUsuario(ctx, bob)
		cBob, _ := st.RegistrarCoord(ctxBob, central.Registro{Nome: "coord-bob-b1", Projeto: "orq"})
		if _, err := st.CriarOnda(ctxBob, cBob, central.NovaOnda{Titulo: "Bob", Nome: "bob-b1", US: []refs.US{{Projeto: "orq", Ref: 150}}}); err != nil {
			t.Fatal(err)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oTransf})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.InvocacoesCoordenador != 1 || rel.Resumo.TempoOcupadoMS != nil {
			t.Fatalf("B1: Ana deveria ver apenas 1 chamada (sleep) e ocupado=nil, veio inv=%d ocu=%v", rel.Resumo.InvocacoesCoordenador, rel.Resumo.TempoOcupadoMS)
		}
		if rel.Resumo.TempoEsperaLiquidoMS == nil || *rel.Resumo.TempoEsperaLiquidoMS != 1000 || *rel.Resumo.TempoSobrepostoMS != 0 {
			t.Fatalf("B1: atividade transferida para Bob não pode subtrair espera de Ana; esperava liq=1000 sob=0, veio liq=%v sob=%v",
				rel.Resumo.TempoEsperaLiquidoMS, rel.Resumo.TempoSobrepostoMS)
		}
	})

	// --- B2: Store recusa modelo e subferramenta fora do catálogo fechado ---
	t.Run("B2_store_recusa_catalogo_aberto", func(t *testing.T) {
		oB2 := novaOnda(151)
		_, err := st.RegistrarConsumo(ctxAna, &coord, oB2, central.LoteConsumo{
			Harness: "canonico",
			Eventos: []central.EventoConsumoFerramenta{{
				SessaoHash: hash64("sb2"), ChaveEvento: hash64("kb2"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Modelo: ptrStr("gpt-marcador-sintetico"),
				Resultado: "ok", ComandosEscritos: 1,
			}},
		})
		if err == nil {
			t.Fatal("B2: Store deveria recusar modelo livre gpt-marcador-sintetico")
		}
		_, err = st.RegistrarConsumo(ctxAna, &coord, oB2, central.LoteConsumo{
			Harness: "canonico",
			Eventos: []central.EventoConsumoFerramenta{{
				SessaoHash: hash64("sb2"), ChaveEvento: hash64("kb2b"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("script:marcador-sintetico"),
				Resultado: "ok", ComandosEscritos: 1,
			}},
		})
		if err == nil {
			t.Fatal("B2: Store deveria recusar subferramenta livre script:marcador-sintetico")
		}
	})

	// --- B4 + B5: Complemento de tool_result isolado entre arquivos + recusa de replay entre ondas ---
	t.Run("B4_B5_complemento_isolado_e_replay_entre_ondas", func(t *testing.T) {
		o1 := novaOnda(152)
		o2 := novaOnda(153)
		call := `{"evento":"tool_call","sessao_id":"sb4","call_id":"c1","inicio_em":"2026-12-18T14:00:00Z","ferramenta":"shell","comando":"orq snapshot"}`
		res := `{"evento":"tool_result","sessao_id":"sb4","call_id":"c1","fim_em":"2026-12-18T14:00:01Z","exit_code":0,"saida":"Olá"}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, o1, extrair(call)); err != nil {
			t.Fatalf("B4 call: %v", err)
		}
		rc, err := st.RegistrarConsumo(ctxAna, &coord, o1, extrair(res))
		if err != nil {
			t.Fatalf("B4 result isolado deveria completar sem conflito_consumo: %v", err)
		}
		if rc.Completados != 1 {
			t.Fatalf("B4 esperava completados=1, veio %+v", rc)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: o1})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.TempoOcupadoMS == nil || *rel.Resumo.TempoOcupadoMS != 1000 || rel.Resumo.CharsRespostaTotal == nil || *rel.Resumo.CharsRespostaTotal != 3 {
			t.Fatalf("B4 duração/chars após completar inválidos: ocu=%v chars=%v", rel.Resumo.TempoOcupadoMS, rel.Resumo.CharsRespostaTotal)
		}
		// B5: reimportar mesma sessão/chamada na onda o2 deve ser recusado com conflito_consumo!
		_, err = st.RegistrarConsumo(ctxAna, &coord, o2, extrair(call+"\n"+res))
		if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
			t.Fatalf("B5: reimportar mesma chamada em outra onda deveria retornar conflito_consumo, veio %v", err)
		}
	})

	// --- B7: Pareamento de telemetria inclui onda_id (não junta ondas distintas da mesma US/ciclo) ---
	t.Run("B7_pareamento_nao_cruza_ondas", func(t *testing.T) {
		oA := novaOnda(154)
		u := refs.US{Projeto: "orq", Ref: 154}
		if _, err := st.RegistrarTelemetria(ctxAna, &coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "b7-d", OrigemEm: ptrStr("2026-12-18T17:00:00Z"),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.EncerrarOnda(ctxAna, coord.Nome, oA); err != nil {
			t.Fatal(err)
		}
		_ = novaOnda(154) // move orq/154 sem mudar ciclo
		if _, err := st.RegistrarTelemetria(ctxAna, &coord, u, central.NovoEventoTelemetria{
			Tipo: "relatorio_disponivel", Chave: "b7-r", OrigemEm: ptrStr("2026-12-18T17:00:20Z"),
		}); err != nil {
			t.Fatal(err)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{US: &u, De: "2026-12-18T16:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.TempoEsperaBrutoMS != nil || rel.Resumo.Lacunas.ParesEsperaEmAberto != 1 {
			t.Fatalf("B7: consulta por US não pode parear despacho da onda 1 com relatório da onda 2; espera=%v abertos=%d",
				rel.Resumo.TempoEsperaBrutoMS, rel.Resumo.Lacunas.ParesEsperaEmAberto)
		}
	})

	// --- B9: Continuidade de contadores acumulados entre arquivos sucessivos + reinício ---
	t.Run("B9_acumulado_continuidade_entre_arquivos", func(t *testing.T) {
		oB9 := novaOnda(155)
		t1 := `{"evento":"turn_usage","sessao_id":"sb9","turn_id":"t1","timestamp":"2026-12-18T15:00:00Z","modo_tokens":"acumulado","tokens_entrada":100}`
		t2 := `{"evento":"turn_usage","sessao_id":"sb9","turn_id":"t2","timestamp":"2026-12-18T15:01:00Z","modo_tokens":"acumulado","tokens_entrada":130}`
		t3 := `{"evento":"turn_usage","sessao_id":"sb9","turn_id":"t3","timestamp":"2026-12-18T15:02:00Z","modo_tokens":"acumulado","tokens_entrada":40}`
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB9, extrair(t1)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB9, extrair(t2)); err != nil {
			t.Fatal(err)
		}
		rel12, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB9})
		if err != nil {
			t.Fatal(err)
		}
		if rel12.Resumo.Tokens.Entrada == nil || *rel12.Resumo.Tokens.Entrada != 130 {
			t.Fatalf("B9: 100 + delta(130-100) deveria somar 130 (não 230), veio %v", rel12.Resumo.Tokens.Entrada)
		}
		// Reinício de contador (40 < 130) -> soma +40 = 170 sem negativo!
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oB9, extrair(t3)); err != nil {
			t.Fatal(err)
		}
		rel123, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oB9})
		if err != nil {
			t.Fatal(err)
		}
		if rel123.Resumo.Tokens.Entrada == nil || *rel123.Resumo.Tokens.Entrada != 170 {
			t.Fatalf("B9: após reinício para 40 deveria somar 170, veio %v", rel123.Resumo.Tokens.Entrada)
		}
	})

	// --- B10: Equivalência exige presença em ambos os lados + qualidade não verificável sem revisões ---
	t.Run("B10_equivalencia_e_qualidade", func(t *testing.T) {
		recVazio := central.RecorteBaseConsumo{
			Identificador:     "atual",
			Escopo:            "onda",
			AutorizacaoAte:    "mr-pronta",
			CoberturaMinimaOK: true,
		}
		recBase := central.RecorteBaseConsumo{
			Identificador:     "base",
			Escopo:            "onda",
			AutorizacaoAte:    "mr-pronta",
			US:                []string{"orq/146"},
			Fases:             []string{"revisao"},
			Rodadas:           4,
			CoberturaMinimaOK: true,
		}
		res := central.ResumoConsumo{InvocacoesCoordenador: 5, CharsRespostaTotal: ptrI64(100), TempoOcupadoMS: ptrI64(500)}
		comp := central.CompararConsumo(recVazio, recBase, res, res)
		if comp.Status != "inconclusiva" || comp.RecorteEquivalente {
			t.Fatalf("B10: recorte sem US/fases/rodadas vs base preenchida deve ser inconclusiva: %+v", comp)
		}
	})

	// --- S2 e S3 na Store: filho antes do pai entre lotes + sleep misto não vira espera ---
	t.Run("S2_S3_filho_entre_lotes_e_sleep_misto", func(t *testing.T) {
		oS2 := novaOnda(156)
		kid := `{"evento":"script_call","sessao_id":"ss2","call_id":"kid1","pai_call_id":"pai1","ferramenta":"shell"}`
		pai := `{"evento":"tool_call","sessao_id":"ss2","call_id":"pai1","inicio_em":"2026-12-18T16:00:00Z","ferramenta":"shell","comando":"sleep 2 && orq snapshot"}` + "\n" +
			`{"evento":"tool_result","sessao_id":"ss2","call_id":"pai1","fim_em":"2026-12-18T16:00:02Z","exit_code":0,"saida":"ok"}`
		// Lote 1 só com filho (inicialmente órfão)
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oS2, extrair(kid)); err != nil {
			t.Fatal(err)
		}
		// Lote 2 com pai (reconcilia órfão para confirmado + mantém EsperaExplicita=false para grupo misto!)
		if _, err := st.RegistrarConsumo(ctxAna, &coord, oS2, extrair(pai)); err != nil {
			t.Fatal(err)
		}
		rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: oS2})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Resumo.ChamadasInternasScript != 1 || rel.Resumo.FilhosOrfaos != 0 {
			t.Fatalf("S2: chegada posterior do pai deveria reconciliar filho órfão; filhos=%d orfaos=%d",
				rel.Resumo.ChamadasInternasScript, rel.Resumo.FilhosOrfaos)
		}
		if rel.Resumo.TempoOcupadoMS == nil || *rel.Resumo.TempoOcupadoMS != 2000 || rel.Resumo.TempoEsperaBrutoMS != nil {
			t.Fatalf("S3: sleep 2 && orq snapshot deve contar em ocupado (2000ms), não em espera; ocu=%v esp=%v",
				rel.Resumo.TempoOcupadoMS, rel.Resumo.TempoEsperaBrutoMS)
		}
	})
}
