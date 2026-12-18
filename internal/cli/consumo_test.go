package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Matrizes #7, #8 e #9 pela CLI: dry-run sanitizado, importação idempotente, consulta,
// comparação contra linha de base versionada, sinalização de lote parcial e regressão de `orq metricas`.
func TestConsumoCLIImportarConsultarECompararBase(t *testing.T) {
	env := ambiente(t)

	// 1. Cria coordenador e onda com US orq/146.
	ok(t, env, "coord", "registrar", "coord-cli", "--projeto", "orq")
	outOnda := ok(t, env, "--coord", "coord-cli", "onda", "criar", "Onda CLI 146", "--nome", "onda-cli-146", "--us", "146")
	var onda central.Onda
	if err := json.Unmarshal([]byte(outOnda), &onda); err != nil {
		t.Fatalf("unmarshal onda: %v (%s)", err, outOnda)
	}
	ondaIDStr := strconv.FormatInt(onda.ID, 10)

	// 2. Fixture com marcador privado sintético para provar zero vazamento em --dry-run e importação.
	dir := t.TempDir()
	arqSessao := filepath.Join(dir, "sessao.jsonl")
	sentinela := "SEGREDO_CLI_SENTINELA_146"
	conteudo := strings.Join([]string{
		`{"evento":"tool_call","sessao_id":"s-cli-1","call_id":"k1","turn_id":"t1","inicio_em":"2026-12-18T10:00:00Z","ferramenta":"shell","comando":"orq snapshot && echo ` + sentinela + `","fase":"despacho","papel":"coordenador","modelo":"claude-fable-5-2","esforco":"medium","us":"orq/146","ciclo":1}`,
		`{"evento":"tool_result","sessao_id":"s-cli-1","call_id":"k1","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"retorno com ` + sentinela + `"}`,
		`{"evento":"turn_usage","sessao_id":"s-cli-1","turn_id":"t1","timestamp":"2026-12-18T10:00:01Z","fase":"despacho","papel":"coordenador","modelo":"claude-fable-5-2","esforco":"medium","us":"orq/146","ciclo":1,"tokens_entrada":500,"tokens_saida":120}`,
	}, "\n")
	if err := os.WriteFile(arqSessao, []byte(conteudo), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Prévia --dry-run não exige servidor nem vaza sentinela.
	outDry := ok(t, env, "consumo", "importar", "--arquivo", arqSessao, "--dry-run")
	if strings.Contains(outDry, sentinela) {
		t.Fatalf("dry-run vazou sentinela privada: %s", outDry)
	}

	// 4. Importação real + replay idempotente.
	outImp1 := ok(t, env, "--coord", "coord-cli", "consumo", "importar", "--onda", ondaIDStr, "--arquivo", arqSessao)
	if strings.Contains(outImp1, sentinela) {
		t.Fatalf("saída da importação vazou sentinela: %s", outImp1)
	}
	outImp2 := ok(t, env, "--coord", "coord-cli", "consumo", "importar", "--onda", ondaIDStr, "--arquivo", arqSessao)
	if !strings.Contains(outImp2, `"duplicados": 1`) && !strings.Contains(outImp2, `"duplicados":1`) {
		t.Fatalf("esperava duplicados=1 no replay, veio: %s", outImp2)
	}

	// 5. Consulta `orq metricas consumo` com filtros e comparação contra linha de base versionada (#436 despacho -> inconclusiva).
	basePath := filepath.Join("..", "..", "docs", "eficiencia", "linha-de-base-v1.json")
	outComp := ok(t, env, "metricas", "consumo", "--onda", ondaIDStr, "--fase", "despacho", "--comparar-base", basePath, "--base-id", "onda-436-despacho-inicial")
	var compEnv struct {
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(outComp), &compEnv); err != nil {
		t.Fatalf("unmarshal comparação: %v (%s)", err, outComp)
	}
	if compEnv.Comparacao.Status != "inconclusiva" {
		t.Fatalf("comparação contra #436 pendente de revalidação deve ser inconclusiva, veio %+v", compEnv.Comparacao)
	}

	// 5b. Saída em texto de `orq metricas consumo`.
	outTxt := ok(t, env, "metricas", "consumo", "--onda", ondaIDStr, "--output", "text")
	if !strings.Contains(outTxt, "Consumo do coordenador:") || !strings.Contains(outTxt, "tokens (separados):") {
		t.Fatalf("saída em texto inesperada:\n%s", outTxt)
	}

	// 6. Regressão: comando antigo `orq metricas` segue funcionando intacto.
	ok(t, env, "metricas", "--onda", ondaIDStr)

	// 7. Sinalização de importação parcial: 2 eventos em tamanho-lote=1, onde o 2º falha por US sem vínculo.
	arqParcial := filepath.Join(dir, "parcial.jsonl")
	contParcial := strings.Join([]string{
		`{"evento":"tool_call","sessao_id":"s-parcial","call_id":"p1","inicio_em":"2026-12-18T10:05:00Z","ferramenta":"shell","comando":"orq snapshot","fase":"despacho","papel":"coordenador","us":"orq/146","ciclo":1}`,
		`{"evento":"tool_call","sessao_id":"s-parcial","call_id":"p2","inicio_em":"2026-12-18T10:06:00Z","ferramenta":"shell","comando":"orq snapshot","fase":"despacho","papel":"coordenador","us":"orq/999","ciclo":1}`,
	}, "\n")
	if err := os.WriteFile(arqParcial, []byte(contParcial), 0o600); err != nil {
		t.Fatal(err)
	}
	resParcial := rodar(t, env, "--coord", "coord-cli", "consumo", "importar", "--onda", ondaIDStr, "--arquivo", arqParcial, "--tamanho-lote", "1")
	if resParcial.code == output.ExitOK {
		t.Fatal("esperava falha no 2º lote")
	}
	if !strings.Contains(resParcial.err, "importacao_parcial") {
		t.Fatalf("esperava sinalização de importacao_parcial, veio: %s", resParcial.err)
	}
}
