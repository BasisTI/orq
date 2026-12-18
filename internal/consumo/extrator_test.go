package consumo_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/consumo"
	"github.com/BasisTI/orq/internal/output"
)

// Matriz #1: Comando agrupado, heredoc, curto-circuito, filho confirmado e filho órfão.
func TestMatriz1ExtratorShellAgrupadoHeredocEScripts(t *testing.T) {
	cmdHeredoc := "orq snapshot && cat <<'EOF'\nfoo && bar | baz; qux\nEOF\ngit status || true"
	an := consumo.AnalisarComandoShell(cmdHeredoc)
	if an.ComandosEscritos != 4 {
		t.Fatalf("esperava 4 comandos escritos (ignorando operadores dentro do heredoc), veio %d", an.ComandosEscritos)
	}
	if !an.Agrupada || !an.CurtoCircuito {
		t.Fatalf("esperava agrupada=true e curto_circuito=true, veio %+v", an)
	}
	if an.Subferramenta != "orq" {
		t.Fatalf("esperava subferramenta=orq, veio %q", an.Subferramenta)
	}

	sessao := strings.Join([]string{
		`{"evento":"tool_call","sessao_id":"s1","call_id":"c1","inicio_em":"2026-12-18T10:00:00Z","ferramenta":"shell","comando":"./scripts/despachar.sh && git status"}`,
		`{"evento":"tool_result","sessao_id":"s1","call_id":"c1","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"ok"}`,
	}, "\n")
	scriptLog := strings.Join([]string{
		`{"evento":"script_call","sessao_id":"s1","call_id":"sc1","pai_call_id":"c1","inicio_em":"2026-12-18T10:00:00.200Z","fim_em":"2026-12-18T10:00:00.400Z","ferramenta":"shell","subferramenta":"orq","exit_code":0,"chars_saida":30}`,
		`{"evento":"script_call","sessao_id":"s1","call_id":"sc2","pai_call_id":"pai_inexistente","inicio_em":"2026-12-18T10:00:00.500Z","fim_em":"2026-12-18T10:00:00.600Z","ferramenta":"shell","subferramenta":"herdr","exit_code":0,"chars_saida":15}`,
	}, "\n")

	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{
		Harness:   "canonico",
		ScriptLog: strings.NewReader(scriptLog),
	})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	if len(lote.Eventos) != 3 {
		t.Fatalf("esperava 3 eventos (1 coordenador + 1 filho confirmado + 1 órfão), veio %d", len(lote.Eventos))
	}
	coord := lote.Eventos[0]
	if coord.Origem != "coordenador" || coord.ComandosEscritos != 2 || !coord.CurtoCircuito || coord.Subferramenta == nil || *coord.Subferramenta != "script" {
		t.Fatalf("evento coordenador inesperado: %+v", coord)
	}
	if lote.Eventos[1].Origem != "script_interno" || lote.Eventos[1].FilhoOrfao {
		t.Fatalf("filho confirmado marcado incorretamente: %+v", lote.Eventos[1])
	}
	if lote.Eventos[2].Origem != "script_interno" || !lote.Eventos[2].FilhoOrfao {
		t.Fatalf("filho órfão deveria ter FilhoOrfao=true: %+v", lote.Eventos[2])
	}
}

// Matriz #1: Formato comprovado Claude Code e recusa de formato desconhecido.
func TestMatriz1ClaudeSanitizadoERecusaFormatoDesconhecido(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "claude_sanitizado.jsonl"))
	if err != nil {
		t.Fatalf("abrir fixture claude: %v", err)
	}
	defer f.Close()

	lote, err := consumo.ExtrairDeReader(f, consumo.OpcoesExtracao{Harness: "auto"})
	if err != nil {
		t.Fatalf("ExtrairDeReader(claude): %v", err)
	}
	if lote.Harness != "claude" {
		t.Fatalf("esperava harness=claude, veio %q", lote.Harness)
	}
	if len(lote.Eventos) != 3 {
		t.Fatalf("esperava 3 eventos claude, veio %d", len(lote.Eventos))
	}
	// toolu_02 tinha array de fragmentos ["Olá ", "mundo 🚀"] => 11 runas Unicode!
	if lote.Eventos[1].CharsResposta == nil || *lote.Eventos[1].CharsResposta != 11 {
		t.Fatalf("esperava 11 runas Unicode em toolu_02, veio %v", lote.Eventos[1].CharsResposta)
	}
	// toolu_03 era `orq metricas --help` com exit ok => consulta_ajuda=true, erro_uso=false!
	if !lote.Eventos[2].ConsultaAjuda || lote.Eventos[2].ErroUso {
		t.Fatalf("toolu_03 deveria ser consulta_ajuda=true e erro_uso=false: %+v", lote.Eventos[2])
	}
	// Turnos: msg_01 (com usage e 2 tool_use => compartilhado) e msg_02 (sem usage => tem_usage=false).
	if len(lote.Turnos) != 2 {
		t.Fatalf("esperava 2 turnos (1 com usage + 1 sem usage), veio %d", len(lote.Turnos))
	}
	if lote.Turnos[0].EscopoTurno != "compartilhado" || !lote.Turnos[0].TemUsage {
		t.Fatalf("msg_01 esperado compartilhado com usage: %+v", lote.Turnos[0])
	}
	if lote.Turnos[1].TemUsage {
		t.Fatalf("msg_02 deveria ter TemUsage=false: %+v", lote.Turnos[1])
	}

	// Formato desconhecido deve ser recusado sem ecoar conteúdo bruto.
	_, err = consumo.ExtrairDeReader(strings.NewReader(`{"estranho":"SEGREDO_SENTINELA_146"}`), consumo.OpcoesExtracao{Harness: "auto"})
	if err == nil {
		t.Fatal("esperava erro para formato desconhecido")
	}
	oe := output.AsError(err)
	if oe.Code != "formato_desconhecido" {
		t.Fatalf("esperava code=formato_desconhecido, veio %q", oe.Code)
	}
	if strings.Contains(err.Error(), "SEGREDO_SENTINELA_146") {
		t.Fatalf("erro vazou conteúdo privado: %v", err)
	}
}

// Matriz #2: Fragmentos duplicados, Unicode truncado, ajuda real vs citada, erro real vs teste falho, repetição após mutação.
func TestMatriz2ClassificacaoErrosCitadosFragmentosERepeticao(t *testing.T) {
	sessao := strings.Join([]string{
		// 1. Fragmentos distintos + duplicado (f1 repetido não soma duas vezes) + Unicode truncado
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c1","inicio_em":"2026-12-18T10:00:00Z","ferramenta":"read","alvo":"doc.md"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c1","fragmento_id":"f1","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"ação "}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c1","fragmento_id":"f1","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"ação "}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c1","fragmento_id":"f2","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"🚀","truncado":true}`,
		// 2. Leitura repetida do mesmo alvo sem mutação intermediária -> true
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c2","inicio_em":"2026-12-18T10:00:02Z","ferramenta":"read","alvo":"doc.md"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c2","fim_em":"2026-12-18T10:00:03Z","exit_code":0,"saida":"ação 🚀"}`,
		// 3. Mutação incerta (comando shell mutante) -> avança epoch
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c3","inicio_em":"2026-12-18T10:00:03Z","ferramenta":"shell","comando":"./scripts/hook-mutante.sh"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c3","fim_em":"2026-12-18T10:00:04Z","exit_code":0,"saida":"done"}`,
		// 4. Mesma leitura após mutação incerta -> NÃO é repetição sem mudança!
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c4","inicio_em":"2026-12-18T10:00:04Z","ferramenta":"read","alvo":"doc.md"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c4","fim_em":"2026-12-18T10:00:05Z","exit_code":0,"saida":"ação 🚀"}`,
		// 5. Teste falho citando "unknown flag:" -> NÃO é erro_uso!
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c5","inicio_em":"2026-12-18T10:00:05Z","ferramenta":"shell","comando":"go test ./..."}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c5","fim_em":"2026-12-18T10:00:06Z","exit_code":1,"is_error":true,"saida":"=== RUN TestCli\n--- FAIL: TestCli\n    cli_test.go:20: unknown flag: --foo\nFAIL\tpkg"}`,
		// 6. Erro de uso real do orq -> erro_uso=true
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c6","inicio_em":"2026-12-18T10:00:06Z","ferramenta":"shell","comando":"orq metricas --invalida"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c6","fim_em":"2026-12-18T10:00:07Z","exit_code":2,"is_error":true,"saida":"{\"error\":{\"code\":\"uso\",\"cause\":\"unknown flag: --invalida\"}}"}`,
		// 7. grep citando "--help" após -- -> consulta_ajuda=false
		`{"evento":"tool_call","sessao_id":"s2","call_id":"c7","inicio_em":"2026-12-18T10:00:07Z","ferramenta":"shell","comando":"grep -- \"--help\" README.md"}`,
		`{"evento":"tool_result","sessao_id":"s2","call_id":"c7","fim_em":"2026-12-18T10:00:08Z","exit_code":0,"saida":"--help"}`,
	}, "\n")

	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	if len(lote.Eventos) != 7 {
		t.Fatalf("esperava 7 eventos, veio %d", len(lote.Eventos))
	}
	// c1: "ação " (5 runas) + "🚀" (1 runa) = 6 runas, truncado=true
	if lote.Eventos[0].CharsResposta == nil || *lote.Eventos[0].CharsResposta != 6 || !lote.Eventos[0].Truncamento {
		t.Fatalf("c1 esperado 6 runas e truncamento=true: %+v", lote.Eventos[0])
	}
	// c2: repetida sem mudança
	if !lote.Eventos[1].LeituraRepetidaSemMudanca {
		t.Fatalf("c2 deveria marcar LeituraRepetidaSemMudanca=true")
	}
	// c4: após mutação incerta -> false
	if lote.Eventos[3].LeituraRepetidaSemMudanca {
		t.Fatalf("c4 não deveria marcar repetição após mutação incerta")
	}
	// c5: teste falho citando unknown flag -> erro_execucao, erro_uso=false
	if lote.Eventos[4].ErroUso || lote.Eventos[4].Resultado != "erro_execucao" {
		t.Fatalf("c5 não deveria ser erro_uso: %+v", lote.Eventos[4])
	}
	// c6: erro real de uso -> erro_uso=true, resultado=erro_uso
	if !lote.Eventos[5].ErroUso || lote.Eventos[5].Resultado != "erro_uso" {
		t.Fatalf("c6 deveria ser erro_uso=true: %+v", lote.Eventos[5])
	}
	// c7: grep "--help" -> consulta_ajuda=false
	if lote.Eventos[6].ConsultaAjuda {
		t.Fatalf("c7 grep citando --help não deveria ser consulta_ajuda")
	}
}

// Matriz #5: Tokens acumulado, delta, cache_incluido e reinício de contador sem negativo.
func TestMatriz5TokensAcumuladoReinicioECacheIncluido(t *testing.T) {
	sessao := strings.Join([]string{
		`{"evento":"turn_usage","sessao_id":"s5","turn_id":"t1","timestamp":"2026-12-18T10:00:00Z","modo_tokens":"acumulado","cache_incluido":true,"tokens_entrada":1000,"tokens_saida":200,"tokens_cache_leitura":600}`,
		`{"evento":"turn_usage","sessao_id":"s5","turn_id":"t2","timestamp":"2026-12-18T10:01:00Z","modo_tokens":"acumulado","cache_incluido":true,"tokens_entrada":1700,"tokens_saida":350,"tokens_cache_leitura":900}`,
		// Reinício de contador (novo valor < anterior) -> usa o valor atual (400), nunca negativo!
		`{"evento":"turn_usage","sessao_id":"s5","turn_id":"t3","timestamp":"2026-12-18T10:02:00Z","modo_tokens":"acumulado","cache_incluido":false,"tokens_entrada":400,"tokens_saida":80}`,
		// Turno duplicado (mesmo turn_id) -> ignorado
		`{"evento":"turn_usage","sessao_id":"s5","turn_id":"t3","timestamp":"2026-12-18T10:02:00Z","modo_tokens":"acumulado","tokens_entrada":400,"tokens_saida":80}`,
		// Turno sem usage -> inventariado com TemUsage=false
		`{"evento":"turn_usage","sessao_id":"s5","turn_id":"t4","timestamp":"2026-12-18T10:03:00Z","tem_usage":false}`,
	}, "\n")

	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	if len(lote.Turnos) != 4 {
		t.Fatalf("esperava 4 turnos deduplicados, veio %d", len(lote.Turnos))
	}
	if *lote.Turnos[0].TokensEntrada != 1000 || *lote.Turnos[1].TokensEntrada != 700 || *lote.Turnos[2].TokensEntrada != 400 {
		t.Fatalf("deltas acumulados/reinício incorretos: t1=%v t2=%v t3=%v",
			*lote.Turnos[0].TokensEntrada, *lote.Turnos[1].TokensEntrada, *lote.Turnos[2].TokensEntrada)
	}
	if *lote.Turnos[1].TokensSaida != 150 || *lote.Turnos[1].TokensCacheLeitura != 300 {
		t.Fatalf("delta saída/cache t2 incorreto: %+v", lote.Turnos[1])
	}
	if lote.Turnos[3].TemUsage || lote.Turnos[3].TokensEntrada != nil {
		t.Fatalf("t4 deveria ter TemUsage=false e tokens nulos: %+v", lote.Turnos[3])
	}
}

// Matriz #7: Privacidade no extrator (marcadores sintéticos nunca aparecem no LoteConsumo serializado).
func TestMatriz7PrivacidadeExtratorZeroEgress(t *testing.T) {
	sentinelaCmd := "SEGREDO_CMD_146"
	sentinelaPath := "/home/pessoa-privada/segredo.txt"
	sentinelaTok := "Bearer tok_sentinela_146"
	sessao := strings.Join([]string{
		`{"evento":"tool_call","sessao_id":"sessao-privada-joao","call_id":"call-priv-1","inicio_em":"2026-12-18T10:00:00Z","ferramenta":"shell","comando":"curl -H '` + sentinelaTok + `' https://exemplo && echo ` + sentinelaCmd + `"}`,
		`{"evento":"tool_result","sessao_id":"sessao-privada-joao","call_id":"call-priv-1","fim_em":"2026-12-18T10:00:01Z","exit_code":0,"saida":"lido de ` + sentinelaPath + ` com ` + sentinelaTok + `"}`,
	}, "\n")

	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{Harness: "canonico"})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	b, err := json.Marshal(lote)
	if err != nil {
		t.Fatalf("marshal lote: %v", err)
	}
	texto := string(b)
	for _, vedado := range []string{sentinelaCmd, sentinelaPath, sentinelaTok, "sessao-privada-joao", "call-priv-1", "pessoa-privada"} {
		if strings.Contains(texto, vedado) {
			t.Fatalf("marcador privado %q vazou no lote sanitizado: %s", vedado, texto)
		}
	}
}

// Matriz #1: Manifesto com janelas semiabertas [de, ate) atribui fases/US sem contaminar sessão mista.
func TestMatriz1ManifestoJanelasSemiabertas(t *testing.T) {
	dir := t.TempDir()
	manPath := filepath.Join(dir, "manifesto.json")
	manJSON := `{
		"janelas": [
			{"de":"2026-12-18T10:00:00Z","ate":"2026-12-18T10:05:00Z","fase":"despacho","us":"orq/146","ciclo":1},
			{"de":"2026-12-18T10:05:00Z","ate":"2026-12-18T10:10:00Z","fase":"revisao","us":"orq/146","ciclo":1,"compartilhada":true}
		]
	}`
	if err := os.WriteFile(manPath, []byte(manJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	man, err := consumo.CarregarManifesto(manPath)
	if err != nil {
		t.Fatalf("CarregarManifesto: %v", err)
	}
	sessao := strings.Join([]string{
		`{"evento":"tool_call","sessao_id":"sm","call_id":"m1","inicio_em":"2026-12-18T10:00:00Z","ferramenta":"shell","comando":"orq snapshot"}`,
		`{"evento":"tool_call","sessao_id":"sm","call_id":"m2","inicio_em":"2026-12-18T10:05:00Z","ferramenta":"shell","comando":"orq metricas"}`,
		`{"evento":"tool_call","sessao_id":"sm","call_id":"m3","inicio_em":"2026-12-18T10:10:00Z","ferramenta":"shell","comando":"orq snapshot"}`,
		`{"evento":"turn_usage","sessao_id":"sm","turn_id":"tm2","timestamp":"2026-12-18T10:06:00Z","tokens_entrada":100,"tokens_saida":20}`,
	}, "\n")
	lote, err := consumo.ExtrairDeReader(strings.NewReader(sessao), consumo.OpcoesExtracao{Harness: "canonico", Manifesto: man})
	if err != nil {
		t.Fatalf("ExtrairDeReader: %v", err)
	}
	// Limite semiaberto [de, ate): 10:00 -> despacho, 10:05 -> revisao, 10:10 -> fora (nao_classificada).
	if lote.Eventos[0].Fase != "despacho" || lote.Eventos[1].Fase != "revisao" || lote.Eventos[2].Fase != "nao_classificada" {
		t.Fatalf("janelas semiabertas incorretas: %q, %q, %q", lote.Eventos[0].Fase, lote.Eventos[1].Fase, lote.Eventos[2].Fase)
	}
	if lote.Turnos[0].EscopoTurno != "compartilhado" || lote.Turnos[0].Projeto != nil {
		t.Fatalf("turno em janela compartilhada não deveria fixar US única: %+v", lote.Turnos[0])
	}
}
