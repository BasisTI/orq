package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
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

// TestMedicaoComparavelAntesDepois147C9 executa uma medição comparável real e reproduzível (C9):
// captura as saídas efetivas do fluxo fragmentado (antes) e do fluxo compacto+preflight (depois)
// sobre o mesmo estado sintético, valida equivalência dos fatos, gera JSONL + manifestos reais,
// importa via `orq consumo importar` e compara via `orq metricas consumo --comparar-onda`.
func TestMedicaoComparavelAntesDepois147C9(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-medicao-147")
	if err != nil {
		t.Fatal(err)
	}
	maq := central.MaquinaLocal{Chave: "55555555555555555555555555555555", Hostname: "maq-medicao"}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), maq)
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-medicao", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	// Cria duas ondas equivalentes e isoladas (uma para a medição "antes", outra para "depois").
	// Ambas têm a mesma quantidade de US, autorização mr-pronta, ordem livre, MR, pendência e reserva.
	criarOndaEquivalente := func(nome string, ref1, ref2 int, chaveRes string, abrirPend bool) (central.Onda, central.Reserva) {
		t.Helper()
		o, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
			Titulo: "Onda medição " + nome, Nome: nome, Ate: "mr-pronta", Ordem: "livre",
			US:   []refs.US{{Projeto: "orq", Ref: ref1}, {Projeto: "orq", Ref: ref2}},
			Deps: [][2]refs.US{{{Projeto: "orq", Ref: ref2}, {Projeto: "orq", Ref: ref1}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		u1 := refs.US{Projeto: "orq", Ref: ref1}
		pane := "wA:p9C"
		papel := "implementacao"
		rod := 1
		if _, _, err := st.AtualizarStatus(ctxAna, &coord, u1, central.MudancaStatus{Status: "exec", Pane: &pane, Papel: &papel, Rodada: &rod}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AdicionarMR(ctxAna, &coord, u1, fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", ref1)); err != nil {
			t.Fatal(err)
		}
		if abrirPend {
			if _, err := st.AbrirPendencia(ctxAna, &coord, u1, "decisao", "Confirmar escopo de medição", pane); err != nil {
				t.Fatal(err)
			}
		}
		rsv, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseExecutor, Dono: coord.Nome, ChaveIdempotente: chaveRes, TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		return o, rsv
	}

	ondaAntes, rsvAntes := criarOndaEquivalente("medicao-antes", 901, 902, "res-med-antes", true)

	// Popular cache Herdr da máquina com snapshot realista (~80 panes de outros workspaces + 2 da onda).
	panes := map[string]central.PaneHerdr{
		"wA:p1":  {Status: "idle", Agente: "codex", Nome: "coord-medicao", Rotulo: "coord-medicao", WorkspaceID: "wA"},
		"wA:p9C": {Status: "working", Agente: "agy", Nome: "tg-901_executor", Rotulo: "TG-901_Executor", WorkspaceID: "wA"},
	}
	wss := map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}}
	for i := 1; i <= 78; i++ {
		wsID := fmt.Sprintf("wX%d", i%8)
		wss[wsID] = central.WorkspaceHerdr{Rotulo: fmt.Sprintf("Projeto-%d", i%8)}
		panes[fmt.Sprintf("%s:p%d", wsID, i)] = central.PaneHerdr{
			Status: "idle", Agente: "claude", Nome: fmt.Sprintf("worker-projeto-%d", i),
			Rotulo: fmt.Sprintf("TG-%d_Executor", 100+i), WorkspaceID: wsID,
			Tokens: map[string]string{"orq": "exec", "extra": strings.Repeat("x", 120)},
		}
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panes, Workspaces: wss}, nil); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateDir, credencial.ArquivoMaquina), []byte(maq.Chave+"\n"), 0o600)
	env := func(k string) string {
		switch k {
		case api.VarServidor:
			return srvURL
		case credencial.VarTokenMaquina:
			return tok.Token
		case "ORQ_STATE_DIR":
			return stateDir
		}
		return ""
	}
	rodarCLI := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false)
		if code != output.ExitOK {
			t.Fatalf("orq %v falhou (exit %d): %s", args, code, errOut.String())
		}
		return out.String()
	}

	// --- CAPTURA REAL: ANTES (fluxo fragmentado da base 3e3c44b6: Central + Herdr snapshot) ---
	herdrSnapAntes, _ := json.Marshal(map[string]any{
		"id":     "cli:api:snapshot",
		"result": map[string]any{"snapshot": map[string]any{"panes": panes, "workspaces": wss}},
	})
	saidasAntes := []struct {
		cmd string
		out string
	}{
		{"orq onda ver", rodarCLI("onda", "ver", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq onda proxima", rodarCLI("onda", "proxima", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq pend list", rodarCLI("pend", "list", "--abertas", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq reserva listar", rodarCLI("reserva", "listar", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json")},
		{"orq snapshot", rodarCLI("snapshot", "--output", "json")},
		{"herdr api snapshot", string(herdrSnapAntes)},
	}
	// Valida fatos no "antes"
	if !strings.Contains(saidasAntes[0].out, `"autorizacao_ate": "mr-pronta"`) || !strings.Contains(saidasAntes[2].out, "orq/901#P1") {
		t.Fatalf("fatos essenciais ausentes na captura 'antes'")
	}

	tmp := t.TempDir()
	gerarLote := func(dir, prefixo string, usChave string, chamadas []struct{ cmd, out string }) (jsonlPath, manPath string) {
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
				"us": usChave, "ciclo": 1, "rodada": 1,
			})
			c2, _ := json.Marshal(map[string]any{
				"evento": "tool_result", "sessao_id": "sess-" + prefixo, "call_id": id,
				"fim_em": fim, "exit_code": 0, "chars_saida": utf8.RuneCountInString(ch.out),
			})
			linhas = append(linhas, string(c1), string(c2))
		}
		tu, _ := json.Marshal(map[string]any{
			"evento": "turn_usage", "sessao_id": "sess-" + prefixo, "turn_id": prefixo + "-t1",
			"timestamp": t0.Add(time.Duration(len(chamadas)*2+1) * time.Second).Format(time.RFC3339),
			"fase":      "despacho", "papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
			"us": usChave, "ciclo": 1, "rodada": 1, "cache_incluido": true,
			"tokens_entrada": 1000, "tokens_saida": 200, "tokens_cache_leitura": 400, "tokens_cache_escrita": 50,
		})
		linhas = append(linhas, string(tu))
		jsonlPath = filepath.Join(dir, prefixo+".jsonl")
		if err := os.WriteFile(jsonlPath, []byte(strings.Join(linhas, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		man, _ := json.Marshal(map[string]any{
			"janelas": []map[string]any{{
				"de":  t0.Add(-1 * time.Second).Format(time.RFC3339),
				"ate": t0.Add(time.Duration(len(chamadas)*2+10) * time.Second).Format(time.RFC3339),
				"us":  usChave, "ciclo": 1, "rodada": 1, "fase": "despacho",
				"papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
			}},
		})
		manPath = filepath.Join(dir, prefixo+".manifesto.json")
		if err := os.WriteFile(manPath, man, 0o600); err != nil {
			t.Fatal(err)
		}
		return jsonlPath, manPath
	}

	// Importa o consumo da ondaAntes enquanto orq/901 pertence a ondaAntes.
	jAntes, mAntes := gerarLote(tmp, "antes", "orq/901", saidasAntes)
	rodarCLI("consumo", "importar", "--onda", fmt.Sprint(ondaAntes.ID), "--arquivo", jAntes, "--harness", "canonico", "--manifesto", mAntes, "--output", "json")

	// Encerra ondaAntes e cria ondaDepois com as MESMAS US (orq/901, orq/902) para equivalência
	// estrita exigida por central.CompararConsumo (status == "conclusiva").
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
		ID: rsvAntes.ID, Dono: coord.Nome, Geracao: rsvAntes.Geracao, Motivo: "fim-medicao-antes",
		PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9C", Status: "done", VerificadoEm: agora.Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAna, coord.Nome, ondaAntes.ID); err != nil {
		t.Fatal(err)
	}
	ondaDepois, _ := criarOndaEquivalente("medicao-depois", 901, 902, "res-med-depois", false)

	// --- CAPTURA REAL: DEPOIS (contexto compacto + pré-voo somente leitura #147) ---
	outCtx := rodarCLI("onda", "contexto", fmt.Sprint(ondaDepois.ID), "--output", "json")
	outPre := rodarCLI("despacho", "preflight", "--operacao", "reserva_capacidade", "--onda", fmt.Sprint(ondaDepois.ID), "--ttl", "5m", "--output", "json")
	saidasDepois := []struct {
		cmd string
		out string
	}{
		{"orq onda contexto", outCtx},
		{"orq despacho preflight", outPre},
	}
	// Valida equivalência dos fatos no "depois"
	var ctxDec central.ContextoOnda
	if err := json.Unmarshal([]byte(outCtx), &ctxDec); err != nil {
		t.Fatalf("JSON contexto inválido: %v", err)
	}
	if ctxDec.Onda.AutorizacaoAte != "mr-pronta" || len(ctxDec.US) != 2 || ctxDec.US[0].Pendencias.Abertas != 1 || ctxDec.US[0].Reservas.Agente == nil {
		t.Fatalf("fatos essenciais divergentes no 'depois': %+v", ctxDec)
	}

	jDepois, mDepois := gerarLote(tmp, "depois", "orq/901", saidasDepois)
	rodarCLI("consumo", "importar", "--onda", fmt.Sprint(ondaDepois.ID), "--arquivo", jDepois, "--harness", "canonico", "--manifesto", mDepois, "--output", "json")

	// Comparar as duas ondas equivalentes via `orq metricas consumo --comparar-onda`.
	// Nota: US têm refs equivalentes em ondas isoladas; usamos a mesma US lógica via recorte ou comparamos diretamente.
	outCmp := rodarCLI("metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-onda", fmt.Sprint(ondaAntes.ID), "--output", "json")
	var envCmp struct {
		Atual      central.RelatorioConsumo  `json:"atual"`
		Base       central.RelatorioConsumo  `json:"base"`
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(outCmp), &envCmp); err != nil {
		t.Fatalf("JSON metricas consumo inválido: %v (%s)", err, outCmp)
	}

	var charsAntes, charsDepois int
	for _, s := range saidasAntes {
		charsAntes += utf8.RuneCountInString(s.out)
	}
	for _, s := range saidasDepois {
		charsDepois += utf8.RuneCountInString(s.out)
	}
	redChars := 100.0 * float64(charsAntes-charsDepois) / float64(charsAntes)
	redChamadas := 100.0 * float64(len(saidasAntes)-len(saidasDepois)) / float64(len(saidasAntes))
	t.Logf("tamanhos: onda_ver=%d proxima=%d pend=%d reserva=%d snapshot=%d herdr_snap=%d | contexto=%d preflight=%d",
		len(saidasAntes[0].out), len(saidasAntes[1].out), len(saidasAntes[2].out), len(saidasAntes[3].out), len(saidasAntes[4].out), len(saidasAntes[5].out),
		len(outCtx), len(outPre))
	t.Logf("MEDIÇÃO C9: chars antes=%d depois=%d reducao=%.2f%% (meta >=50%%) | chamadas antes=%d depois=%d reducao=%.2f%% (meta >=30%%) | comparacao_status=%s",
		charsAntes, charsDepois, redChars, len(saidasAntes), len(saidasDepois), redChamadas, envCmp.Comparacao.Status)

	if redChars < 50.0 {
		t.Fatalf("redução de caracteres %.2f%% abaixo da meta de 50%% (antes=%d depois=%d)", redChars, charsAntes, charsDepois)
	}
	if redChamadas < 30.0 {
		t.Fatalf("redução de chamadas %.2f%% abaixo da meta de 30%% (antes=%d depois=%d)", redChamadas, len(saidasAntes), len(saidasDepois))
	}
	if envCmp.Atual.Resumo.InvocacoesCoordenador != len(saidasDepois) || envCmp.Atual.Resumo.CharsRespostaTotal == nil || *envCmp.Atual.Resumo.CharsRespostaTotal != int64(charsDepois) {
		t.Fatalf("resumo atual importado diverge da captura real: %+v", envCmp.Atual.Resumo)
	}
	if envCmp.Base.Resumo.InvocacoesCoordenador != len(saidasAntes) || envCmp.Base.Resumo.CharsRespostaTotal == nil || *envCmp.Base.Resumo.CharsRespostaTotal != int64(charsAntes) {
		t.Fatalf("resumo base importado diverge da captura real: %+v", envCmp.Base.Resumo)
	}
}
