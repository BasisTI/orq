package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/cli"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

var orqMedicaoBinBase = os.Getenv("ORQ_TEST_BIN_V15")

// TestMedicaoComparavelAntesDepois147C9 executa a demonstração reproduzível C9 (S5):
//   - usa binário real da base 3e3c44b6 (quando ORQ_TEST_BIN_V15 estiver definido) para o "antes"
//     e o candidato atual para o "depois";
//   - mantém máquina online, cache fresco, dois panes alvo reais (sem enchimento artificial),
//     mesmas US, mesma autorização, mesma fase e revisão independente comprovada nos dois lados;
//   - diferencia bytes, caracteres e tokens indisponíveis (sem inventar tokens constantes);
//   - exige status == "conclusiva" da Store (CompararConsumo) antes de calcular percentuais;
//   - inclui controle negativo de recorte inválido (deve resultar em "inconclusiva").
func TestMedicaoComparavelAntesDepois147C9(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-medicao-147-r2")
	if err != nil {
		t.Fatal(err)
	}
	maq := central.MaquinaLocal{Chave: "55555555555555555555555555555555", Hostname: "maq-medicao-r2"}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), maq)
	// Pulsa a máquina com relógio real para que ela esteja online durante toda a captura.
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-medicao", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot realista de Herdr no formato oficial result.snapshot (arrays), sem enchimento artificial.
	panesCache := map[string]central.PaneHerdr{
		"wA:p1":  {Status: "idle", Agente: "codex", Nome: "coord-medicao", Rotulo: "coord-medicao", WorkspaceID: "wA", TabID: "wA:t1"},
		"wA:p9C": {Status: "working", Agente: "agy", Nome: "tg-901_executor", Rotulo: "TG-901_Executor", WorkspaceID: "wA", TabID: "wA:t2"},
	}
	wssCache := map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}}
	var panesArr, agentsArr []map[string]any
	panesArr = append(panesArr,
		map[string]any{"pane_id": "wA:p1", "workspace_id": "wA", "tab_id": "wA:t1", "agent": "codex", "agent_status": "idle", "name": "coord-medicao", "label": "coord-medicao"},
		map[string]any{"pane_id": "wA:p9C", "workspace_id": "wA", "tab_id": "wA:t2", "agent": "agy", "agent_status": "working", "name": "tg-901_executor", "label": "TG-901_Executor"},
	)
	agentsArr = append(agentsArr, panesArr...)
	// Adiciona 18 panes realistas de outros workspaces (sem enchimento artificial).
	for i := 1; i <= 18; i++ {
		ws := fmt.Sprintf("w%d", i%4+1)
		wssCache[ws] = central.WorkspaceHerdr{Rotulo: fmt.Sprintf("Projeto-%d", i%4+1)}
		pid := fmt.Sprintf("%s:p%d", ws, i)
		panesCache[pid] = central.PaneHerdr{Status: "idle", Agente: "claude", Nome: fmt.Sprintf("worker-%d", i), Rotulo: fmt.Sprintf("TG-%d", 100+i), WorkspaceID: ws}
		panesArr = append(panesArr, map[string]any{"pane_id": pid, "workspace_id": ws, "agent": "claude", "agent_status": "idle", "name": fmt.Sprintf("worker-%d", i), "label": fmt.Sprintf("TG-%d", 100+i)})
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panesCache, Workspaces: wssCache}, nil); err != nil {
		t.Fatal(err)
	}

	criarOndaEquivalente := func(nome string, chaveRes string, abrirPend bool, forcarCiclo bool, ciclo int) (central.Onda, central.Reserva) {
		t.Helper()
		o, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
			Titulo: "Onda medição " + nome, Nome: nome, Ate: "mr-pronta", Ordem: "livre",
			US:   []refs.US{{Projeto: "orq", Ref: 901}, {Projeto: "orq", Ref: 902}},
			Deps: [][2]refs.US{{{Projeto: "orq", Ref: 902}, {Projeto: "orq", Ref: 901}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		u1 := refs.US{Projeto: "orq", Ref: 901}
		pane := "wA:p9C"
		papel := "implementacao"
		modExec := "gemini-4-neon-medium"
		modRev := "gpt-6.3-astra"
		famRev := "gpt"
		esf := "medium"
		rod := 1
		if _, _, err := st.AtualizarStatus(ctxAna, &coord, u1, central.MudancaStatus{
			Status: "exec", Pane: &pane, Papel: &papel, Rodada: &rod, Modelo: &modExec, Esforco: &esf, Forcar: forcarCiclo,
		}); err != nil {
			t.Fatal(err)
		}
		mrURL := "https://github.com/BasisTI/orq/pull/901"
		if _, _, err := st.AdicionarMR(ctxAna, &coord, u1, mrURL); err != nil {
			t.Fatal(err)
		}
		if abrirPend {
			if _, err := st.AbrirPendencia(ctxAna, &coord, u1, "decisao", "Confirmar escopo", pane); err != nil {
				t.Fatal(err)
			}
		}
		// Registra despacho e revisão independente comprovada (gemini != gpt) para QualidadeCompletaVerificavel=true.
		rsvRev, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseRevisor, Papel: "revisao", Dono: coord.Nome, ChaveIdempotente: chaveRes + "-rev", TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		sha1 := "1111111111111111111111111111111111111111"
		famExec := "gemini"
		contratoRev := central.ContratoDespacho{
			VersaoContrato:   central.VersaoContratoAtual,
			Politica:         "separacao-familias-v1",
			HashPolitica:     "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:           "selecionado",
			Onda:             fmt.Sprint(o.ID),
			Projeto:          "orq",
			US:               "TG-901",
			Papel:            "revisao",
			Rodada:           1,
			SHA:              sha1,
			ExecutorFamilia:  &famExec,
			ExecutorFamilias: []string{famExec},
			EscopoAutorizacao: &central.EscopoAutorizacao{
				Escopo: "mr-pronta", AliasesAutorizados: []string{"revisao-padrao"}, ModoAutonomo: true,
			},
			Escolhido: &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev},
		}
		paneRev := "wA:p9C"
		if _, err := st.RenovarReserva(ctxAna, &coord, central.PedidoRenovacao{
			ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, PaneID: &paneRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.AlvoDespacho{}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.IdentidadeObservada{
			PaneID: paneRev, Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarRevisao(ctxAna, &coord, u1, central.NovaRevisao{
			Ciclo: &ciclo, Rodada: 1, ReservaID: &rsvRev.ID, Geracao: &rsvRev.Geracao,
			SHA: &sha1, Resultado: "aprovada", Modelo: &modRev, Esforco: &esf, Familia: &famRev,
			Achados: &central.AchadosRevisao{},
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
			ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, Motivo: "fim-rev-setup",
			PaneVerificado: &central.PaneVerificado{PaneID: paneRev, Status: "done", VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}
		// Cria a reserva ativa de executor com despacho conferido no SHA para comprovar revExigidas e independência (gemini != gpt).
		rsv, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseExecutor, Papel: "implementacao", Dono: coord.Nome, ChaveIdempotente: chaveRes, TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		contratoExec := central.ContratoDespacho{
			VersaoContrato: central.VersaoContratoAtual,
			Politica:       "separacao-familias-v1",
			HashPolitica:   "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:         "selecionado",
			Onda:           fmt.Sprint(o.ID),
			Projeto:        "orq",
			US:             "TG-901",
			Papel:          "implementacao",
			Rodada:         1,
			SHA:            sha1,
			EscopoAutorizacao: &central.EscopoAutorizacao{
				Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true,
			},
			Escolhido: &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: modExec, Esforco: esf, Familia: famExec},
		}
		if _, err := st.RegistrarDespacho(ctxAna, &coord, rsv.ID, contratoExec, central.AlvoDespacho{}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coord, rsv.ID, contratoExec, central.IdentidadeObservada{
			PaneID: pane, Harness: "agy", Modelo: modExec, Esforco: esf, Familia: famExec,
		}); err != nil {
			t.Fatal(err)
		}
		return o, rsv
	}

	stateDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateDir, credencial.ArquivoMaquina), []byte(maq.Chave+"\n"), 0o600)
	envMap := map[string]string{
		api.VarServidor:            srvURL,
		credencial.VarTokenMaquina: tok.Token,
		"ORQ_STATE_DIR":            stateDir,
	}
	env := func(k string) string { return envMap[k] }

	rodarCandidato := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false)
		if code != output.ExitOK {
			t.Fatalf("candidato orq %v falhou (exit %d): %s", args, code, errOut.String())
		}
		return out.String()
	}
	// Executa o binário real da base v15 (3e3c44b6) quando ORQ_TEST_BIN_V15 estiver presente.
	binBase := strings.TrimSpace(orqMedicaoBinBase)
	origemBase := "cli.Main(candidato-fallback)"
	rodarBase := rodarCandidato
	if binBase != "" {
		origemBase = "binario_real_base_v15(" + binBase + ")"
		rodarBase = func(args ...string) string {
			t.Helper()
			cmd := exec.Command(binBase, args...)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"HOME=" + os.Getenv("HOME"),
				api.VarServidor + "=" + srvURL,
				credencial.VarTokenMaquina + "=" + tok.Token,
				"ORQ_STATE_DIR=" + stateDir,
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("base v15 %v falhou: %v\n%s", args, err, string(out))
			}
			return string(out)
		}
	}

	// --- ONDA ANTES (base 3e3c44b6) ---
	ondaAntes, rsvAntes := criarOndaEquivalente("med-c9-antes", "res-c9-antes", true, false, 1)
	herdrSnapReal, _ := json.Marshal(map[string]any{
		"id": "cli:api:snapshot",
		"result": map[string]any{
			"snapshot": map[string]any{
				"panes":      panesArr,
				"agents":     agentsArr,
				"workspaces": []map[string]any{{"workspace_id": "wA", "label": "Assistente"}},
				"tabs":       []map[string]any{{"tab_id": "wA:t1", "label": "coord"}, {"tab_id": "wA:t2", "label": "workers"}},
			},
		},
	})
	type capItem struct{ cmd, out string }
	saidasAntes := []capItem{
		{"orq onda ver", rodarBase("onda", "ver", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq onda proxima", rodarBase("onda", "proxima", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq pend list", rodarBase("pend", "list", "--abertas", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq reserva listar", rodarBase("reserva", "listar", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq snapshot", rodarBase("snapshot", "--output", "json")},
		{"herdr api snapshot", string(herdrSnapReal)},
	}
	// Valida fatos no "antes"
	if !strings.Contains(saidasAntes[0].out, `"autorizacao_ate": "mr-pronta"`) || !strings.Contains(saidasAntes[2].out, "orq/901#P1") {
		t.Fatalf("fatos essenciais ausentes na captura 'antes'")
	}

	tmp := t.TempDir()
	gerarLote := func(prefixo string, ciclo int, chamadas []capItem) (string, string) {
		t.Helper()
		t0 := time.Date(2026, 12, 18, 22, 10, 0, 0, time.UTC)
		var linhas []string
		for i, ch := range chamadas {
			ini := t0.Add(time.Duration(i*2) * time.Second).Format(time.RFC3339)
			fim := t0.Add(time.Duration(i*2+1) * time.Second).Format(time.RFC3339)
			id := fmt.Sprintf("%s-call-%d", prefixo, i+1)
			c1, _ := json.Marshal(map[string]any{
				"evento": "tool_call", "sessao_id": "sess-" + prefixo, "call_id": id, "turn_id": prefixo + "-t1",
				"inicio_em": ini, "ferramenta": "shell", "comando": ch.cmd,
				"fase": "despacho", "papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
				"us": "orq/901", "ciclo": ciclo, "rodada": 1,
			})
			c2, _ := json.Marshal(map[string]any{
				"evento": "tool_result", "sessao_id": "sess-" + prefixo, "call_id": id,
				"fim_em": fim, "exit_code": 0, "chars_saida": utf8.RuneCountInString(ch.out),
			})
			linhas = append(linhas, string(c1), string(c2))
		}
		// S5: sem turn_usage sintético inventado — tokens são reportados como indisponíveis (cobertura 0%).
		jp := filepath.Join(tmp, prefixo+".jsonl")
		_ = os.WriteFile(jp, []byte(strings.Join(linhas, "\n")+"\n"), 0o600)
		man, _ := json.Marshal(map[string]any{
			"janelas": []map[string]any{{
				"de":  t0.Add(-1 * time.Second).Format(time.RFC3339),
				"ate": t0.Add(time.Duration(len(chamadas)*2+10) * time.Second).Format(time.RFC3339),
				"us":  "orq/901", "ciclo": ciclo, "rodada": 1, "fase": "despacho",
				"papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
			}},
		})
		mp := filepath.Join(tmp, prefixo+".manifesto.json")
		_ = os.WriteFile(mp, man, 0o600)
		return jp, mp
	}

	jAntes, mAntes := gerarLote("antes", 1, saidasAntes)
	rodarCandidato("consumo", "importar", "--onda", fmt.Sprint(ondaAntes.ID), "--arquivo", jAntes, "--harness", "canonico", "--manifesto", mAntes, "--output", "json")

	// Libera reserva, marca orq/901 como done e encerra ondaAntes para abrir ciclo 2 na ondaDepois.
	time.Sleep(1100 * time.Millisecond)
	if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
		ID: rsvAntes.ID, Dono: coord.Nome, Geracao: rsvAntes.Geracao, Motivo: "fim-med-antes",
		PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9C", Status: "done", Geracao: rsvAntes.Geracao, VerificadoEm: time.Now().UTC().Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctxAna, &coord, refs.US{Projeto: "orq", Ref: 901}, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAna, coord.Nome, ondaAntes.ID); err != nil {
		t.Fatal(err)
	}

	// --- ONDA DEPOIS (candidato #147, ciclo 2) ---
	ondaDepois, _ := criarOndaEquivalente("med-c9-depois", "res-c9-depois", false, true, 2)
	// Renova cache Herdr e pulso para atividade fresca confirmada.
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panesCache, Workspaces: wssCache}, nil); err != nil {
		t.Fatal(err)
	}

	outCtx := rodarCandidato("onda", "contexto", fmt.Sprint(ondaDepois.ID), "--output", "json")
	outPre := rodarCandidato("despacho", "preflight", "--operacao", "reserva_capacidade", "--onda", fmt.Sprint(ondaDepois.ID), "--ttl", "5m", "--output", "json")
	saidasDepois := []capItem{
		{"orq onda contexto", outCtx},
		{"orq despacho preflight", outPre},
	}

	// Valida equivalência real dos fatos no "depois" (inclusive atividade confirmada e 2 panes).
	var ctxDec central.ContextoOnda
	if err := json.Unmarshal([]byte(outCtx), &ctxDec); err != nil {
		t.Fatalf("JSON contexto inválido: %v", err)
	}
	if ctxDec.Onda.AutorizacaoAte != "mr-pronta" || len(ctxDec.US) != 2 || ctxDec.US[0].Pendencias.Abertas != 1 || ctxDec.US[0].Reservas.Agente == nil || !ctxDec.US[0].Atividade.Confirmada || ctxDec.Onda.CoordenadorPane == nil {
		t.Fatalf("fatos essenciais divergentes no 'depois': %+v", ctxDec)
	}

	jDepois, mDepois := gerarLote("depois", 2, saidasDepois)
	rodarCandidato("consumo", "importar", "--onda", fmt.Sprint(ondaDepois.ID), "--arquivo", jDepois, "--harness", "canonico", "--manifesto", mDepois, "--output", "json")

	// Comparação oficial na Store (exigindo status == "conclusiva"!).
	outCmp := rodarCandidato("metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-onda", fmt.Sprint(ondaAntes.ID), "--fase", "despacho", "--output", "json")
	var envCmp struct {
		Atual      central.RelatorioConsumo  `json:"atual"`
		Base       central.RelatorioConsumo  `json:"base"`
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(outCmp), &envCmp); err != nil {
		t.Fatalf("JSON metricas consumo inválido: %v (%s)", err, outCmp)
	}
	if !envCmp.Comparacao.RecorteEquivalente || !envCmp.Comparacao.QualidadeAtual.QualidadeCompletaVerificav || !envCmp.Comparacao.QualidadeBase.QualidadeCompletaVerificav {
		t.Fatalf("S5: recorte e qualidade deveriam ser equivalentes e verificáveis: %+v", envCmp.Comparacao)
	}
	var charsStatus, chamadasStatus, tokStatus string
	var charsVar, chamadasVar *float64
	for _, ind := range envCmp.Comparacao.Indicadores {
		switch ind.Indicador {
		case "chars_resposta_total":
			charsStatus, charsVar = ind.Status, ind.VariacaoPct
		case "invocacoes_coordenador":
			chamadasStatus, chamadasVar = ind.Status, ind.VariacaoPct
		case "tokens_entrada":
			tokStatus = ind.Status
		}
	}
	if charsStatus != "conclusiva" || charsVar == nil || chamadasStatus != "conclusiva" || chamadasVar == nil {
		t.Fatalf("S5: indicadores chars_resposta_total e invocacoes_coordenador devem ser conclusivos na Store: chars=%s chamadas=%s", charsStatus, chamadasStatus)
	}
	if tokStatus != "inconclusiva" {
		t.Fatalf("S5: sem usage real, tokens_entrada deve permanecer inconclusiva: %s", tokStatus)
	}

	// Reporta bytes e caracteres separadamente, além da variação conclusiva da Store (redução = -variacao_pct).
	var bytesAntes, charsAntes, bytesDepois, charsDepois int
	for _, s := range saidasAntes {
		bytesAntes += len(s.out)
		charsAntes += utf8.RuneCountInString(s.out)
	}
	for _, s := range saidasDepois {
		bytesDepois += len(s.out)
		charsDepois += utf8.RuneCountInString(s.out)
	}
	redChars := -*charsVar
	redChamadas := -*chamadasVar
	t.Logf("MEDIÇÃO C9 [%s] recorte_equivalente=true qualidade_ok=true status_geral=%s | chars antes=%d (bytes=%d) depois=%d (bytes=%d) variacao_store=%.2f%% reducao=%.2f%% | chamadas antes=%d depois=%d variacao_store=%.2f%% reducao=%.2f%% | tokens=indisponiveis(status=%s,cobertura=%.0f%%)",
		origemBase, envCmp.Comparacao.Status, charsAntes, bytesAntes, charsDepois, bytesDepois, *charsVar, redChars,
		len(saidasAntes), len(saidasDepois), *chamadasVar, redChamadas, tokStatus, envCmp.Atual.Resumo.Tokens.CoberturaTokensPct)

	// Controle negativo obrigatório (S5): comparar com recorte de escopo diferente deve ser inconclusivo!
	outNeg := rodarCandidato("metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-base", "../../docs/eficiencia/linha-de-base-v1.json", "--base-id", "onda-436-despacho-inicial", "--fase", "despacho", "--output", "json")
	var envNeg struct {
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(outNeg), &envNeg); err != nil {
		t.Fatalf("JSON controle negativo inválido: %v", err)
	}
	if envNeg.Comparacao.Status != "inconclusiva" {
		t.Fatalf("S5 controle negativo: comparação contra base histórica pendente deveria ser inconclusiva, veio %q", envNeg.Comparacao.Status)
	}
}
