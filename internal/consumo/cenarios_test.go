package consumo_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/consumo"
)

// Matriz #9: Valida a linha de base versionada, os três cenários repetíveis (despacho, revisao, espera)
// e a regra de inconclusividade para base zero, pendente de revalidação e recorte incompatível.
func TestMatriz9LinhaDeBaseVersionadaECenariosRepetiveis(t *testing.T) {
	basePath := filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json")
	arq, err := consumo.CarregarLinhaDeBase(basePath)
	if err != nil {
		t.Fatalf("CarregarLinhaDeBase: %v", err)
	}

	// 1. Entradas históricas (#434, #435, #436 despacho) devem estar marcadas com revalidacao_pendente=true
	// e resultar em comparação inconclusiva.
	for _, id := range []string{"onda-434-inicial", "onda-435-inicial", "onda-436-despacho-inicial"} {
		ent, err := arq.BuscarEntrada(id)
		if err != nil {
			t.Fatalf("BuscarEntrada(%s): %v", id, err)
		}
		if ent.OrigemDados != "historico_taiga_pendente_revalidacao" || !ent.Recorte.RevalidacaoPendente {
			t.Fatalf("entrada histórica %s deveria estar pendente de revalidação: %+v", id, ent)
		}
		recAtual := central.RecorteBaseConsumo{
			Identificador:     "atual-teste",
			Escopo:            ent.Recorte.Escopo,
			Fases:             ent.Recorte.Fases,
			CoberturaMinimaOK: true,
		}
		chars := int64(100000)
		comp := central.CompararConsumo(recAtual, ent.Recorte, central.ResumoConsumo{
			InvocacoesCoordenador: 10,
			CharsRespostaTotal:    &chars,
		}, ent.Resumo)
		if comp.Status != "inconclusiva" || comp.RecorteEquivalente {
			t.Fatalf("comparação com base pendente %s deveria ser inconclusiva: %+v", id, comp)
		}
		for _, ind := range comp.Indicadores {
			if ind.VariacaoPct != nil {
				t.Fatalf("indicador %s com base pendente não pode ter VariacaoPct: %+v", ind.Indicador, ind)
			}
		}
	}

	// 2. Trecho #436 só vale para despacho: comparar com escopo "onda" é incompatível.
	ent436, _ := arq.BuscarEntrada("onda-436-despacho-inicial")
	if ent436.Recorte.Escopo != "despacho" {
		t.Fatalf("onda-436-despacho-inicial deve ter escopo=despacho, veio %q", ent436.Recorte.Escopo)
	}

	// 3. Os três cenários sintéticos repetíveis existem, extraem limpo e batem com o contrato esperado.
	cenarios := []struct {
		arquivo    string
		baseID     string
		invCoord   int
		scriptsInt int
		errosUso   int
		ajuda      int
		truncs     int
		repetidas  int
	}{
		{"cenario_despacho.jsonl", "cenario-despacho-v1", 3, 2, 0, 0, 0, 1},
		{"cenario_revisao.jsonl", "cenario-revisao-v1", 4, 0, 1, 1, 1, 0},
		{"cenario_espera.jsonl", "cenario-espera-v1", 3, 0, 0, 0, 0, 0},
	}
	for _, c := range cenarios {
		f, err := os.Open(filepath.Join("testdata", c.arquivo))
		if err != nil {
			t.Fatalf("abrir %s: %v", c.arquivo, err)
		}
		lote, err := consumo.ExtrairDeReader(f, consumo.OpcoesExtracao{Harness: "canonico"})
		_ = f.Close()
		if err != nil {
			t.Fatalf("extrair %s: %v", c.arquivo, err)
		}
		ent, err := arq.BuscarEntrada(c.baseID)
		if err != nil {
			t.Fatalf("BuscarEntrada(%s): %v", c.baseID, err)
		}
		if ent.OrigemDados != "cenario_sintetico_repetivel" {
			t.Fatalf("%s deveria ter origem cenario_sintetico_repetivel", c.baseID)
		}
		var nCoord, nScripts, nErroUso, nAjuda, nTrunc, nRep int
		for _, ev := range lote.Eventos {
			if ev.Origem == "script_interno" {
				nScripts++
				continue
			}
			nCoord++
			if ev.ErroUso {
				nErroUso++
			}
			if ev.ConsultaAjuda {
				nAjuda++
			}
			if ev.Truncamento {
				nTrunc++
			}
			if ev.LeituraRepetidaSemMudanca {
				nRep++
			}
		}
		if nCoord != c.invCoord || nScripts != c.scriptsInt || nErroUso != c.errosUso || nAjuda != c.ajuda || nTrunc != c.truncs || nRep != c.repetidas {
			t.Fatalf("%s divergiu: got coord=%d scripts=%d erroUso=%d ajuda=%d trunc=%d rep=%d",
				c.arquivo, nCoord, nScripts, nErroUso, nAjuda, nTrunc, nRep)
		}
	}

	// 4. Comparação equivalente conclusiva vs base zero inconclusiva.
	entDesp, _ := arq.BuscarEntrada("cenario-despacho-v1")
	charsReduzido := int64(180) // -55% sobre 400
	ocuReduzido := int64(1000)  // -50% sobre 2000
	tIn := int64(600)
	tOut := int64(150)
	resAtual := central.ResumoConsumo{
		InvocacoesCoordenador: 2, // -33.33% sobre 3
		CharsRespostaTotal:    &charsReduzido,
		TempoOcupadoMS:        &ocuReduzido,
		Tokens: central.ResumoTokensConsumo{
			TotalTurnos:    1,
			TurnosComUsage: 1,
			Entrada:        &tIn,
			Saida:          &tOut,
		},
	}
	recAtual := entDesp.Recorte
	recAtual.Identificador = "cenario-despacho-pos-melhoria"
	compOK := central.CompararConsumo(recAtual, entDesp.Recorte, resAtual, entDesp.Resumo)
	if !compOK.RecorteEquivalente {
		t.Fatalf("esperava recorte equivalente: %+v", compOK)
	}
	if compOK.Indicadores[0].Status != "conclusiva" || compOK.Indicadores[0].VariacaoPct == nil || *compOK.Indicadores[0].VariacaoPct != -33.33 {
		t.Fatalf("variação de invocações esperada -33.33%%, veio %+v", compOK.Indicadores[0])
	}
	if compOK.Indicadores[1].Status != "conclusiva" || compOK.Indicadores[1].VariacaoPct == nil || *compOK.Indicadores[1].VariacaoPct != -55 {
		t.Fatalf("variação de chars esperada -55%%, veio %+v", compOK.Indicadores[1])
	}
	// Base zero -> inconclusiva
	zero := int64(0)
	resBaseZero := entDesp.Resumo
	resBaseZero.CharsRespostaTotal = &zero
	compZero := central.CompararConsumo(recAtual, entDesp.Recorte, resAtual, resBaseZero)
	if compZero.Indicadores[1].Status != "inconclusiva" || compZero.Indicadores[1].VariacaoPct != nil {
		t.Fatalf("base zero deveria resultar em indicador inconclusivo: %+v", compZero.Indicadores[1])
	}
}
