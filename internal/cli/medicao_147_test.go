package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/BasisTI/orq/internal/preflight"
	"github.com/BasisTI/orq/internal/refs"
)

var (
	orqMedicaoBinBase   = os.Getenv("ORQ_TEST_BIN_V15")
	orqMedicaoExigirBin = os.Getenv("ORQ_TEST_EXIGIR_BINARIOS")
	orqMedicaoSaidaDir  = os.Getenv("ORQ_MEDICAO_SAIDA_DIR")
)

type capturaMedicao struct {
	Comando  string `json:"comando"`
	Stdout   string `json:"stdout"`
	Chars    int    `json:"chars"`
	Bytes    int    `json:"bytes"`
	ExitCode int    `json:"exit_code"`
}

// validarVersaoBaseC9 garante que o binário da base C9 histórica (#146, 3e3c44b6) fala
// exatamente API v15 (rejeitando substituição acidental por binário v16/v17 candidato)
// e, quando o commit está embutido no binário, exige correspondência com 3e3c44b6.
func validarVersaoBaseC9(apiVersao int, commit string) error {
	if apiVersao != 15 {
		return fmt.Errorf("binário base C9 inválido: reportou API v%d, esperava API v15 (base histórica 3e3c44b6)", apiVersao)
	}
	if c := strings.TrimSpace(commit); c != "" && !strings.HasPrefix(c, "3e3c44b6") {
		return fmt.Errorf("binário base C9 inválido: commit %q diverge da base histórica 3e3c44b6", c)
	}
	return nil
}

type alvoHerdrC9 struct {
	PaneID      string
	WorkspaceID string
	Nome        string
	Agente      string
}

type entradaHerdrC9 struct {
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	AgentStatus string `json:"agent_status"`
}

func statusVivoC9(st string) bool {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "idle", "done", "working", "running", "waiting":
		return true
	default:
		return false
	}
}

// validarSnapshotHerdrC9 valida estruturalmente (independentemente da ordem nos arrays) que o
// snapshot efetivamente servido pelo Herdr contém o envelope result.snapshot válido e ambos os
// alvos reais (coordenador e worker) com pane_id, workspace_id, nome, harness e status vivo
// coerentes entre `panes` e `agents`. Devolve o total real de panes observados.
func validarSnapshotHerdrC9(origem, raw string, alvos ...alvoHerdrC9) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, fmt.Errorf("snapshot Herdr efetivamente servido (%s) ausente ou vazio", origem)
	}
	var env struct {
		Error  any `json:"error"`
		Result *struct {
			Snapshot *struct {
				Panes  []entradaHerdrC9 `json:"panes"`
				Agents []entradaHerdrC9 `json:"agents"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return 0, fmt.Errorf("snapshot Herdr (%s) não é JSON válido: %w", origem, err)
	}
	if env.Error != nil || env.Result == nil || env.Result.Snapshot == nil {
		return 0, fmt.Errorf("snapshot Herdr (%s) sem envelope result.snapshot válido", origem)
	}
	panesByID := make(map[string]entradaHerdrC9, len(env.Result.Snapshot.Panes))
	for _, p := range env.Result.Snapshot.Panes {
		if p.PaneID != "" {
			panesByID[p.PaneID] = p
		}
	}
	agentsByID := make(map[string]entradaHerdrC9, len(env.Result.Snapshot.Agents))
	for _, a := range env.Result.Snapshot.Agents {
		if a.PaneID != "" {
			agentsByID[a.PaneID] = a
		}
	}
	for _, alvo := range alvos {
		p, okP := panesByID[alvo.PaneID]
		if !okP {
			return 0, fmt.Errorf("snapshot Herdr (%s) perdeu alvo obrigatório %s em panes", origem, alvo.PaneID)
		}
		if p.WorkspaceID != alvo.WorkspaceID {
			return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com workspace_id=%q (esperado %q)", origem, alvo.PaneID, p.WorkspaceID, alvo.WorkspaceID)
		}
		if p.Name != alvo.Nome {
			return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com name=%q (esperado %q)", origem, alvo.PaneID, p.Name, alvo.Nome)
		}
		if p.Agent != alvo.Agente {
			return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com agent=%q (esperado %q)", origem, alvo.PaneID, p.Agent, alvo.Agente)
		}
		if !statusVivoC9(p.AgentStatus) {
			return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s sem status vivo verificável (status=%q)", origem, alvo.PaneID, p.AgentStatus)
		}
		if a, okA := agentsByID[alvo.PaneID]; okA {
			if a.WorkspaceID != "" && a.WorkspaceID != alvo.WorkspaceID {
				return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com workspace_id=%q divergente em agents (esperado %q)", origem, alvo.PaneID, a.WorkspaceID, alvo.WorkspaceID)
			}
			if a.Name != "" && a.Name != alvo.Nome {
				return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com name=%q divergente em agents (esperado %q)", origem, alvo.PaneID, a.Name, alvo.Nome)
			}
			if a.Agent != "" && a.Agent != alvo.Agente {
				return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s com agent=%q divergente em agents (esperado %q)", origem, alvo.PaneID, a.Agent, alvo.Agente)
			}
			if a.AgentStatus != "" && !statusVivoC9(a.AgentStatus) {
				return 0, fmt.Errorf("snapshot Herdr (%s) alvo %s inativo em agents (status=%q)", origem, alvo.PaneID, a.AgentStatus)
			}
		}
	}
	return len(panesByID), nil
}

// validarEquivalenciaMedicaoC9 garante que base e candidato capturaram exatamente os mesmos
// fatos operacionais, ambos os alvos reais (coordenador e worker) no snapshot Herdr efetivamente
// servido a cada lado, coerência com o contexto e base v15 verdadeira (S5).
func validarEquivalenciaMedicaoC9(baseOrigem string, baseAPI int, baseCommit string, antes, depois []capturaMedicao, herdrCandidatoRaw string) error {
	if strings.TrimSpace(baseOrigem) == "" {
		return fmt.Errorf("base real ausente: não é permitido substituir base pelo candidato")
	}
	if err := validarVersaoBaseC9(baseAPI, baseCommit); err != nil {
		return err
	}
	porCmd := func(xs []capturaMedicao) map[string]capturaMedicao {
		m := map[string]capturaMedicao{}
		for _, c := range xs {
			m[c.Comando] = c
		}
		return m
	}
	mA := porCmd(antes)
	for _, req := range []string{"orq onda ver", "orq onda proxima", "orq pend list", "orq reserva listar", "orq snapshot", "herdr api snapshot"} {
		c, ok := mA[req]
		if !ok || strings.TrimSpace(c.Stdout) == "" || c.ExitCode != 0 {
			return fmt.Errorf("chamada obrigatória ausente ou vazia no 'antes': %s", req)
		}
	}
	// Fatos obrigatórios no 'antes': nunca aceitar `{}` nem `{"us":null}` sem motivo+bloqueadas,
	// nem `{"coordenadores":null}` ou vazio em `orq snapshot`.
	var proxDec map[string]any
	if err := json.Unmarshal([]byte(mA["orq onda proxima"].Stdout), &proxDec); err != nil || len(proxDec) == 0 {
		return fmt.Errorf("saída de 'orq onda proxima' vazia ou inválida")
	}
	usVal, temUS := proxDec["us"]
	usPreenchida := false
	switch v := usVal.(type) {
	case string:
		usPreenchida = strings.TrimSpace(v) != ""
	case map[string]any:
		usPreenchida = len(v) > 0
	}
	if !temUS || !usPreenchida {
		motivoStr, _ := proxDec["motivo"].(string)
		bloqArr, _ := proxDec["bloqueadas"].([]any)
		if strings.TrimSpace(motivoStr) == "" || len(bloqArr) == 0 {
			return fmt.Errorf("saída de 'orq onda proxima' sem US elegível nem par motivo+bloqueadas válido")
		}
	}
	var snapDec struct {
		Versao        int   `json:"versao"`
		Coordenadores []any `json:"coordenadores"`
	}
	if err := json.Unmarshal([]byte(mA["orq snapshot"].Stdout), &snapDec); err != nil || snapDec.Versao <= 0 || len(snapDec.Coordenadores) == 0 {
		return fmt.Errorf("saída de 'orq snapshot' sem versao válida ou com coordenadores ausentes/nulos")
	}
	if !strings.Contains(mA["orq onda ver"].Stdout, `"autorizacao_ate": "mr-pronta"`) ||
		!strings.Contains(mA["orq onda ver"].Stdout, `"orq/901"`) ||
		!strings.Contains(mA["orq onda ver"].Stdout, `"orq/902"`) {
		return fmt.Errorf("fatos de onda/US ausentes em 'orq onda ver'")
	}
	if !strings.Contains(mA["orq pend list"].Stdout, "orq/901#P1") {
		return fmt.Errorf("pendência orq/901#P1 ausente em 'orq pend list'")
	}
	if !strings.Contains(mA["orq reserva listar"].Stdout, `"estado": "ativa"`) {
		return fmt.Errorf("reserva ativa ausente em 'orq reserva listar'")
	}

	mD := porCmd(depois)
	for _, req := range []string{"orq onda contexto", "orq despacho preflight"} {
		c, ok := mD[req]
		if !ok || strings.TrimSpace(c.Stdout) == "" || c.ExitCode != 0 {
			return fmt.Errorf("chamada obrigatória ausente ou vazia no 'depois': %s", req)
		}
	}
	var ctxDec central.ContextoOnda
	if err := json.Unmarshal([]byte(mD["orq onda contexto"].Stdout), &ctxDec); err != nil {
		return fmt.Errorf("JSON de 'orq onda contexto' inválido: %w", err)
	}
	if ctxDec.Versao != central.VersaoContexto || ctxDec.Onda.AutorizacaoAte != "mr-pronta" || len(ctxDec.US) != 2 ||
		ctxDec.US[0].Chave != "orq/901" || ctxDec.US[1].Chave != "orq/902" ||
		ctxDec.US[0].Pendencias.Abertas != 1 || ctxDec.US[0].Reservas.Agente == nil ||
		!ctxDec.US[0].Atividade.Confirmada || ctxDec.Onda.CoordenadorPane == nil {
		return fmt.Errorf("fatos essenciais divergentes ou incompletos em 'orq onda contexto'")
	}
	// Deriva os dois alvos reais (coordenador e worker) a partir do contexto e confere presença e
	// coerência de pane, workspace, nome, harness e status vivo no snapshot Herdr efetivamente servido
	// à base E no snapshot Herdr efetivamente servido ao candidato (S5 R6: impede perda/troca de alvos).
	if ctxDec.US[0].Agente.PaneID == nil || strings.TrimSpace(*ctxDec.US[0].Agente.PaneID) == "" {
		return fmt.Errorf("pane do worker ausente no contexto de orq/901")
	}
	workerPaneID := strings.TrimSpace(*ctxDec.US[0].Agente.PaneID)
	coordPaneID := "wA:p1"
	if !strings.Contains(*ctxDec.Onda.CoordenadorPane, coordPaneID) {
		return fmt.Errorf("coordenador_pane no contexto (%q) não referencia %s", *ctxDec.Onda.CoordenadorPane, coordPaneID)
	}
	alvosEsperados := []alvoHerdrC9{
		{PaneID: coordPaneID, WorkspaceID: "wA", Nome: "coord-medicao", Agente: "codex"},
		{PaneID: workerPaneID, WorkspaceID: "wA", Nome: "tg-901_executor", Agente: "agy"},
	}
	if _, err := validarSnapshotHerdrC9("base", mA["herdr api snapshot"].Stdout, alvosEsperados...); err != nil {
		return err
	}
	panesServidosDepois, err := validarSnapshotHerdrC9("candidato", herdrCandidatoRaw, alvosEsperados...)
	if err != nil {
		return err
	}

	var preDec preflight.Relatorio
	if err := json.Unmarshal([]byte(mD["orq despacho preflight"].Stdout), &preDec); err != nil {
		return fmt.Errorf("JSON de 'orq despacho preflight' inválido: %w", err)
	}
	if preDec.Operacoes[preflight.OpReserva].Estado != preflight.EstadoLiberada {
		return fmt.Errorf("preflight no 'depois' não liberou reserva_capacidade: %+v", preDec.Operacoes[preflight.OpReserva])
	}
	// S5 (R5/R6): exigir leitura efetiva do snapshot Herdr sem erro e com contagem coerente com
	// o snapshot efetivamente servido ao pré-voo.
	temSnapshotHerdrValido := false
	for _, it := range preDec.Itens {
		if it.Codigo == "herdr_indisponivel" || it.Codigo == "herdr_snapshot_invalido" || it.Codigo == "herdr_incompativel" {
			return fmt.Errorf("preflight no 'depois' reportou falha de Herdr (%s): condição desigual frente à base", it.Codigo)
		}
		if it.Origem == "herdr_leitura" && it.Estado == "erro" {
			return fmt.Errorf("preflight no 'depois' falhou leitura do Herdr (%s): condição desigual frente à base", it.Codigo)
		}
		if it.Nome == "alvo_envio" && it.Observado != nil {
			if n, ok := it.Observado["panes_no_snapshot"].(float64); ok && int(n) == panesServidosDepois && int(n) >= len(alvosEsperados) {
				temSnapshotHerdrValido = true
			}
		}
		if it.Nome == "identidade_alvo" && it.Estado == "ok" && it.Observado != nil {
			if ws, _ := it.Observado["workspace_real"].(string); ws != "" {
				temSnapshotHerdrValido = true
			}
		}
	}
	if !temSnapshotHerdrValido {
		return fmt.Errorf("preflight no 'depois' sem evidência efetiva de snapshot Herdr coerente com os %d panes servidos", panesServidosDepois)
	}
	return nil
}

// TestQANegativoC9 comprova que retirar qualquer chamada, fato, alvo (coordenador ou worker),
// substituir IDs conservando a quantidade, cache desatualizado, snapshot Herdr ausente/inválido,
// versão/commit da base ou saídas nulas invalida a equivalência antes de computar qualquer percentual (S5).
func TestQANegativoC9(t *testing.T) {
	ctxValido, _ := json.Marshal(central.ContextoOnda{
		Versao: central.VersaoContexto,
		Onda:   central.OndaContexto{AutorizacaoAte: "mr-pronta", CoordenadorPane: ptrStr("Assistente/coord-medicao (wA:p1)")},
		US: []central.USContexto{
			{
				Chave:      "orq/901",
				Agente:     central.AgenteContexto{PaneID: ptrStr("wA:p9C")},
				Pendencias: central.PendenciasContexto{Abertas: 1},
				Reservas:   central.ReservasUSContexto{Agente: &central.ReservaResumo{ID: 1}},
				Atividade:  central.AtividadeContexto{Confirmada: true},
			},
			{Chave: "orq/902"},
		},
	})
	snapValido := `{"result":{"snapshot":{"panes":[{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"},{"pane_id":"wA:p9C","workspace_id":"wA","name":"tg-901_executor","agent":"agy","agent_status":"working"},{"pane_id":"w2:p1","workspace_id":"w2","name":"worker-1","agent":"claude","agent_status":"idle"}],"agents":[{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"},{"pane_id":"wA:p9C","workspace_id":"wA","name":"tg-901_executor","agent":"agy","agent_status":"working"}]}}}`
	// Ordem permutada dos arrays panes/agents (controle positivo de independência de ordem).
	snapPermutado := `{"result":{"snapshot":{"panes":[{"pane_id":"w2:p1","workspace_id":"w2","name":"worker-1","agent":"claude","agent_status":"idle"},{"pane_id":"wA:p9C","workspace_id":"wA","name":"tg-901_executor","agent":"agy","agent_status":"working"},{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"}],"agents":[{"pane_id":"wA:p9C","workspace_id":"wA","name":"tg-901_executor","agent":"agy","agent_status":"working"},{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"}]}}}`
	preValido, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens: []preflight.Item{
			{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"},
			{Categoria: "identidade", Nome: "alvo_envio", Estado: "nao_verificado", Observado: map[string]any{"panes_no_snapshot": 3}},
		},
	})
	antesBase := []capturaMedicao{
		{Comando: "orq onda ver", Stdout: `{"autorizacao_ate": "mr-pronta", "us": ["orq/901","orq/902"]}`, ExitCode: 0},
		{Comando: "orq onda proxima", Stdout: `{"us": null, "motivo": "aguardando", "bloqueadas": [{"us":"orq/902"}]}`, ExitCode: 0},
		{Comando: "orq pend list", Stdout: `[{"chave":"orq/901#P1"}]`, ExitCode: 0},
		{Comando: "orq reserva listar", Stdout: `[{"estado": "ativa"}]`, ExitCode: 0},
		{Comando: "orq snapshot", Stdout: `{"versao":1,"coordenadores":[{"nome":"coord"}]}`, ExitCode: 0},
		{Comando: "herdr api snapshot", Stdout: snapValido, ExitCode: 0},
	}
	depoisBase := []capturaMedicao{
		{Comando: "orq onda contexto", Stdout: string(ctxValido), ExitCode: 0},
		{Comando: "orq despacho preflight", Stdout: string(preValido), ExitCode: 0},
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "3e3c44b64a1025f3879fb9ee3db88e8bed235761", antesBase, depoisBase, snapValido); err != nil {
		t.Fatalf("controle positivo de equivalência falhou: %v", err)
	}
	// Controle positivo com ordem permutada nos arrays panes e agents.
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "3e3c44b64a1025f3879fb9ee3db88e8bed235761", antesBase, depoisBase, snapPermutado); err != nil {
		t.Fatalf("controle positivo com ordem permutada falhou: %v", err)
	}
	// 1. Sem base real, API != 15 ou commit divergente de 3e3c44b6.
	if err := validarEquivalenciaMedicaoC9("", 15, "", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar base ausente")
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v17", api.Versao, "", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar binário base com API %d != 15", api.Versao)
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15-outro", 15, "deadbeef", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar commit divergente de 3e3c44b6")
	}
	// 2. Retirar onda proxima e snapshot + esvaziar Herdr.
	antesTrunc := []capturaMedicao{antesBase[0], antesBase[2], antesBase[3], {Comando: "herdr api snapshot", Stdout: ""}}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesTrunc, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar remoção de onda proxima/snapshot e Herdr vazio")
	}
	// 3. Substituir onda proxima por `{"us":null}` e snapshot por `{"coordenadores":null}`.
	antesNull := append([]capturaMedicao(nil), antesBase...)
	antesNull[1].Stdout = `{"us":null}`
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesNull, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar onda proxima com {\"us\":null} sem motivo+bloqueadas")
	}
	antesSnapNull := append([]capturaMedicao(nil), antesBase...)
	antesSnapNull[4].Stdout = `{"versao":1,"coordenadores":null}`
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesSnapNull, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar snapshot com coordenadores:null")
	}
	// 4. Perda do worker wA:p9C na base ou no candidato (sonda one.go R5: cache ainda confirma, fonte perde wA:p9C!).
	snapSemWorker := `{"result":{"snapshot":{"panes":[{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"},{"pane_id":"w2:p1","workspace_id":"w2","name":"worker-1","agent":"claude","agent_status":"idle"}],"agents":[{"pane_id":"wA:p1","workspace_id":"wA","name":"coord-medicao","agent":"codex","agent_status":"idle"}]}}}`
	antesSemPane := append([]capturaMedicao(nil), antesBase...)
	antesSemPane[5].Stdout = snapSemWorker
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesSemPane, depoisBase, snapValido); err == nil || !strings.Contains(err.Error(), "wA:p9C") {
		t.Fatalf("deveria rejeitar ausência de wA:p9C na base mencionando wA:p9C, veio: %v", err)
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, depoisBase, snapSemWorker); err == nil || !strings.Contains(err.Error(), "wA:p9C") {
		t.Fatalf("S5 R6 (one.go): deveria rejeitar perda de wA:p9C no candidato mencionando wA:p9C, veio: %v", err)
	}
	// 5. Substituição dos dois IDs conservando a mesma quantidade de panes (sonda missing.go R5!).
	snapIDsTrocados := strings.NewReplacer("wA:p9C", "wA:p99", `"wA:p1"`, `"wA:p7"`).Replace(snapValido)
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, depoisBase, snapIDsTrocados); err == nil || !strings.Contains(err.Error(), "wA:p1") {
		t.Fatalf("S5 R6 (missing.go): deveria rejeitar troca de IDs mantendo total, veio: %v", err)
	}
	// 6. Cache desatualizado: mesmo pane_id wA:p9C, mas agente trocado ou status offline ou workspace divergente.
	snapWorkerOffline := strings.ReplaceAll(snapValido, `"agent_status":"working"`, `"agent_status":"offline"`)
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, depoisBase, snapWorkerOffline); err == nil || !strings.Contains(err.Error(), "status vivo") {
		t.Fatalf("S5 R6: deveria rejeitar worker offline no snapshot servido ao candidato, veio: %v", err)
	}
	snapWorkerOutroAgente := strings.ReplaceAll(snapValido, `"tg-901_executor"`, `"tg-999_outro"`)
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, depoisBase, snapWorkerOutroAgente); err == nil || !strings.Contains(err.Error(), "tg-901_executor") {
		t.Fatalf("S5 R6: deveria rejeitar troca de nome do agente no mesmo pane_id, veio: %v", err)
	}
	// 7. Fonte Herdr do candidato ausente (chamada faltou — nunca suprir com captura anterior).
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, depoisBase, ""); err == nil || !strings.Contains(err.Error(), "ausente") {
		t.Fatalf("S5 R6: deveria rejeitar ausência de captura Herdr do candidato, veio: %v", err)
	}
	// 8. Preflight com herdr ok na ferramenta MAS herdr_snapshot_invalido (contraprova hf.log R4).
	preSnapInv, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens: []preflight.Item{
			{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"},
			{Categoria: "identidade", Nome: "herdr_snapshot", Estado: "erro", Codigo: "herdr_snapshot_invalido", Origem: "herdr_leitura"},
		},
	})
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, []capturaMedicao{depoisBase[0], {Comando: "orq despacho preflight", Stdout: string(preSnapInv), ExitCode: 0}}, snapValido); err == nil {
		t.Fatalf("deveria rejeitar preflight com herdr_snapshot_invalido mesmo com ferramenta herdr ok")
	}
	// 9. Preflight sem evidência de snapshot Herdr.
	preSemSnap, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens:     []preflight.Item{{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"}},
	})
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15", 15, "", antesBase, []capturaMedicao{depoisBase[0], {Comando: "orq despacho preflight", Stdout: string(preSemSnap), ExitCode: 0}}, snapValido); err == nil {
		t.Fatalf("deveria rejeitar preflight sem evidência de leitura de snapshot Herdr")
	}
}

func ptrStr(s string) *string { return &s }

// TestMedicaoComparavelAntesDepois147C9 executa a medição comparável S5 entre o binário real
// da base 3e3c44b6 (ORQ_TEST_BIN_V15) e o candidato atual, usando o mesmo canal (stdout),
// a mesma fonte Herdr real (subprocesso) e validação estrita de equivalência.
func TestMedicaoComparavelAntesDepois147C9(t *testing.T) {
	binBase := strings.TrimSpace(orqMedicaoBinBase)
	if binBase == "" {
		if orqMedicaoExigirBin == "1" {
			t.Fatalf("ORQ_TEST_BIN_V15 obrigatória não definida (nunca substituir base pelo candidato)")
		}
		t.Skip("defina ORQ_TEST_BIN_V15 com o binário real da base 3e3c44b6 para executar a medição C9")
	}
	// S5: provar a versão/API real do binário base antes de medir (nunca aceitar candidato API 16/17 como base v15!).
	verOut, errVer := exec.Command(binBase, "--output", "json", "version").CombinedOutput()
	if errVer != nil {
		t.Fatalf("S5: não foi possível consultar versão do binário base %s: %v (%s)", binBase, errVer, string(verOut))
	}
	var baseInfo struct {
		API    int    `json:"api"`
		Commit string `json:"commit"`
		Schema int    `json:"schema"`
	}
	if err := json.Unmarshal(verOut, &baseInfo); err != nil {
		t.Fatalf("S5: saída version do binário base inválida: %v (%s)", err, string(verOut))
	}
	if err := validarVersaoBaseC9(baseInfo.API, baseInfo.Commit); err != nil {
		t.Fatalf("S5: %v (saída=%s)", err, string(verOut))
	}
	baseBytes, errReadBin := os.ReadFile(binBase)
	if errReadBin != nil {
		t.Fatalf("S5: ler binário base para hash: %v", errReadBin)
	}
	baseSum := sha256.Sum256(baseBytes)
	baseSHA256 := hex.EncodeToString(baseSum[:])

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
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-medicao-147-r3")
	if err != nil {
		t.Fatal(err)
	}
	maq := central.MaquinaLocal{Chave: "55555555555555555555555555555555", Hostname: "maq-medicao-r3"}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), maq)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-medicao", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot oficial result.snapshot (arrays) servido por um binário `herdr` falso real para AMBOS os lados.
	panesCache := map[string]central.PaneHerdr{
		"wA:p1":  {Status: "idle", Agente: "codex", Nome: "coord-medicao", Rotulo: "coord-medicao", WorkspaceID: "wA", TabID: "wA:t1"},
		"wA:p9C": {Status: "working", Agente: "agy", Nome: "tg-901_executor", Rotulo: "TG-901_Executor", WorkspaceID: "wA", TabID: "wA:t2"},
	}
	wssCache := map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}}
	panesArr := []map[string]any{
		{"pane_id": "wA:p1", "workspace_id": "wA", "tab_id": "wA:t1", "agent": "codex", "agent_status": "idle", "name": "coord-medicao", "label": "coord-medicao"},
		{"pane_id": "wA:p9C", "workspace_id": "wA", "tab_id": "wA:t2", "agent": "agy", "agent_status": "working", "name": "tg-901_executor", "label": "TG-901_Executor"},
	}
	agentsArr := append([]map[string]any(nil), panesArr...)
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

	tmp := t.TempDir()
	herdrSnapBytes, _ := json.Marshal(map[string]any{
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
	snapFile := filepath.Join(tmp, "herdr_snapshot.json")
	herdrCaptureFile := filepath.Join(tmp, "herdr_last_served.json")
	_ = os.WriteFile(snapFile, herdrSnapBytes, 0o600)
	herdrBin := filepath.Join(tmp, "herdr")
	// O Herdr falso grava em herdrCaptureFile uma cópia byte-a-byte exata do snapshot efetivamente
	// servido naquela invocação (via tee), sem acrescentar chamadas do coordenador nem alterar stdout.
	_ = os.WriteFile(herdrBin, []byte("#!/bin/sh\ncase \"$1 $2\" in\n  \"--version \"*) echo \"herdr 0.9.3\" ;;\n  \"api snapshot\") cat \""+snapFile+"\" | tee \""+herdrCaptureFile+"\" ;;\n  *) exit 99 ;;\nesac\n"), 0o755)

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
		modExec, modRev := "gemini-4-neon-medium", "gpt-6.3-astra"
		famExec, famRev := "gemini", "gpt"
		esf := "medium"
		rod := 1
		if _, _, err := st.AtualizarStatus(ctxAna, &coord, u1, central.MudancaStatus{
			Status: "exec", Pane: &pane, Papel: &papel, Rodada: &rod, Modelo: &modExec, Esforco: &esf, Forcar: forcarCiclo,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AdicionarMR(ctxAna, &coord, u1, "https://github.com/BasisTI/orq/pull/901"); err != nil {
			t.Fatal(err)
		}
		if abrirPend {
			if _, err := st.AbrirPendencia(ctxAna, &coord, u1, "decisao", "Confirmar escopo", pane); err != nil {
				t.Fatal(err)
			}
		}
		// Qualidade controlada por fixture sintética (diferenciada de revisão humana real no relatório).
		rsvRev, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseRevisor, Papel: "revisao", Dono: coord.Nome, ChaveIdempotente: chaveRes + "-rev", TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		sha1 := "1111111111111111111111111111111111111111"
		contratoRev := central.ContratoDespacho{
			VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
			HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-901",
			Papel: "revisao", Rodada: 1, SHA: sha1, ExecutorFamilia: &famExec, ExecutorFamilias: []string{famExec},
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"revisao-padrao"}, ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev},
		}
		if _, err := st.RenovarReserva(ctxAna, &coord, central.PedidoRenovacao{ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, PaneID: &pane}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.AlvoDespacho{}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.IdentidadeObservada{
			PaneID: pane, Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarRevisao(ctxAna, &coord, u1, central.NovaRevisao{
			Ciclo: &ciclo, Rodada: 1, ReservaID: &rsvRev.ID, Geracao: &rsvRev.Geracao,
			SHA: &sha1, Resultado: "aprovada", Modelo: &modRev, Esforco: &esf, Familia: &famRev, Achados: &central.AchadosRevisao{},
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond)
		if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
			ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, Motivo: "fim-rev-setup",
			PaneVerificado: &central.PaneVerificado{PaneID: pane, Status: "done", Geracao: rsvRev.Geracao, VerificadoEm: time.Now().UTC().Format(time.RFC3339)},
		}); err != nil {
			t.Fatal(err)
		}
		rsv, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseExecutor, Papel: "implementacao", Dono: coord.Nome, ChaveIdempotente: chaveRes, TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		contratoExec := central.ContratoDespacho{
			VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
			HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-901",
			Papel: "implementacao", Rodada: 1, SHA: sha1,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: modExec, Esforco: esf, Familia: famExec},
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
		"ORQ_HERDR_BIN":            herdrBin,
	}
	env := func(k string) string { return envMap[k] }

	// Mesmo canal (apenas stdout) tanto na base v15 quanto no candidato!
	rodarSubproc := func(label, bin string, args ...string) capturaMedicao {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			api.VarServidor + "=" + srvURL,
			credencial.VarTokenMaquina + "=" + tok.Token,
			"ORQ_STATE_DIR=" + stateDir,
			"ORQ_HERDR_BIN=" + herdrBin,
		}
		var out, errOut bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errOut
		err := cmd.Run()
		if err != nil {
			t.Fatalf("%s (%s %v) falhou: %v\nstderr=%s", label, bin, args, err, errOut.String())
		}
		s := out.String()
		return capturaMedicao{Comando: label, Stdout: s, Chars: utf8.RuneCountInString(s), Bytes: len(s), ExitCode: 0}
	}
	rodarCandidato := func(label string, args ...string) capturaMedicao {
		t.Helper()
		var out, errOut bytes.Buffer
		code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false)
		if code != output.ExitOK {
			t.Fatalf("candidato %s (%v) falhou (exit %d): stderr=%s", label, args, code, errOut.String())
		}
		s := out.String()
		return capturaMedicao{Comando: label, Stdout: s, Chars: utf8.RuneCountInString(s), Bytes: len(s), ExitCode: code}
	}

	// --- ONDA ANTES (base real v15 + subprocesso real herdr api snapshot) ---
	ondaAntes, rsvAntes := criarOndaEquivalente("med-r3-antes", "res-r3-antes", true, false, 1)
	saidasAntes := []capturaMedicao{
		rodarSubproc("orq onda ver", binBase, "onda", "ver", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq onda proxima", binBase, "onda", "proxima", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq pend list", binBase, "pend", "list", "--abertas", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq reserva listar", binBase, "reserva", "listar", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq snapshot", binBase, "snapshot", "--output", "json"),
		rodarSubproc("herdr api snapshot", herdrBin, "api", "snapshot"),
	}

	saidaDir := tmp
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		saidaDir = strings.TrimSpace(orqMedicaoSaidaDir)
		_ = os.MkdirAll(saidaDir, 0o755)
	}
	gerarLote := func(prefixo string, ciclo int, chamadas []capturaMedicao) (string, string) {
		t.Helper()
		t0 := time.Date(2026, 12, 18, 22, 10, 0, 0, time.UTC)
		var linhas []string
		for i, ch := range chamadas {
			ini := t0.Add(time.Duration(i*2) * time.Second).Format(time.RFC3339)
			fim := t0.Add(time.Duration(i*2+1) * time.Second).Format(time.RFC3339)
			id := fmt.Sprintf("%s-call-%d", prefixo, i+1)
			c1, _ := json.Marshal(map[string]any{
				"evento": "tool_call", "sessao_id": "sess-" + prefixo, "call_id": id, "turn_id": prefixo + "-t1",
				"inicio_em": ini, "ferramenta": "shell", "comando": ch.Comando,
				"fase": "despacho", "papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
				"us": "orq/901", "ciclo": ciclo, "rodada": 1,
			})
			c2, _ := json.Marshal(map[string]any{
				"evento": "tool_result", "sessao_id": "sess-" + prefixo, "call_id": id,
				"fim_em": fim, "exit_code": ch.ExitCode, "chars_saida": ch.Chars,
			})
			linhas = append(linhas, string(c1), string(c2))
		}
		jp := filepath.Join(saidaDir, prefixo+".jsonl")
		_ = os.WriteFile(jp, []byte(strings.Join(linhas, "\n")+"\n"), 0o600)
		man, _ := json.MarshalIndent(map[string]any{
			"janelas": []map[string]any{{
				"de":  t0.Add(-1 * time.Second).Format(time.RFC3339),
				"ate": t0.Add(time.Duration(len(chamadas)*2+10) * time.Second).Format(time.RFC3339),
				"us":  "orq/901", "ciclo": ciclo, "rodada": 1, "fase": "despacho",
				"papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
			}},
		}, "", "  ")
		mp := filepath.Join(saidaDir, prefixo+".manifesto.json")
		_ = os.WriteFile(mp, man, 0o600)
		return jp, mp
	}

	jAntes, mAntes := gerarLote("antes", 1, saidasAntes)
	rodarCandidato("consumo importar antes", "consumo", "importar", "--onda", fmt.Sprint(ondaAntes.ID), "--arquivo", jAntes, "--harness", "canonico", "--manifesto", mAntes, "--output", "json")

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

	// --- ONDA DEPOIS (candidato #147 com a MESMA fonte Herdr válida) ---
	ondaDepois, _ := criarOndaEquivalente("med-r3-depois", "res-r3-depois", false, true, 2)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panesCache, Workspaces: wssCache}, nil); err != nil {
		t.Fatal(err)
	}
	// Remove qualquer captura auxiliar anterior antes do candidato para impedir reuso caso a consulta falte!
	_ = os.Remove(herdrCaptureFile)
	saidasDepois := []capturaMedicao{
		rodarCandidato("orq onda contexto", "onda", "contexto", fmt.Sprint(ondaDepois.ID), "--output", "json"),
		rodarCandidato("orq despacho preflight", "despacho", "preflight", "--operacao", "reserva_capacidade", "--onda", fmt.Sprint(ondaDepois.ID), "--ttl", "5m", "--output", "json"),
	}
	herdrServidoDepoisBytes, _ := os.ReadFile(herdrCaptureFile)
	herdrServidoDepois := string(herdrServidoDepoisBytes)

	// Valida equivalência estrita dos fatos, dos dois alvos reais no Herdr servido a cada lado e da base v15 ANTES de importar/calcular (S5)!
	if err := validarEquivalenciaMedicaoC9(binBase, baseInfo.API, baseInfo.Commit, saidasAntes, saidasDepois, herdrServidoDepois); err != nil {
		t.Fatalf("S5 equivalência falhou: %v", err)
	}
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		salvarCapturas := func(sub string, xs []capturaMedicao) {
			dirCap := filepath.Join(saidaDir, sub)
			_ = os.MkdirAll(dirCap, 0o755)
			for i, c := range xs {
				slug := strings.NewReplacer(" ", "_", "/", "_").Replace(c.Comando)
				_ = os.WriteFile(filepath.Join(dirCap, fmt.Sprintf("%02d_%s.json", i+1, slug)), []byte(c.Stdout), 0o600)
			}
		}
		salvarCapturas("capturas-antes", saidasAntes)
		salvarCapturas("capturas-depois", saidasDepois)
		_ = os.WriteFile(filepath.Join(saidaDir, "capturas-depois", "herdr_snapshot_servido_aux.json"), []byte(herdrServidoDepois), 0o600)
		provBytes, _ := json.MarshalIndent(map[string]any{
			"base_bin":                   binBase,
			"base_sha256":                baseSHA256,
			"base_api":                   baseInfo.API,
			"base_commit":                baseInfo.Commit,
			"candidato_api":              api.Versao,
			"operacoes_antes":            []string{"onda ver", "onda proxima", "pend list", "reserva listar", "snapshot", "herdr api snapshot"},
			"operacoes_depois":           []string{"onda contexto", "despacho preflight --operacao reserva_capacidade"},
			"us_fixture":                 []string{"orq/901", "orq/902"},
			"panes_alvo":                 []string{"wA:p1", "wA:p9C"},
			"panes_total_herdr":          len(panesArr),
			"qualidade_simulada_fixture": true,
		}, "", "  ")
		_ = os.WriteFile(filepath.Join(saidaDir, "proveniencia.json"), provBytes, 0o600)
	}

	jDepois, mDepois := gerarLote("depois", 2, saidasDepois)
	rodarCandidato("consumo importar depois", "consumo", "importar", "--onda", fmt.Sprint(ondaDepois.ID), "--arquivo", jDepois, "--harness", "canonico", "--manifesto", mDepois, "--output", "json")

	capCmp := rodarCandidato("metricas consumo", "metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-onda", fmt.Sprint(ondaAntes.ID), "--fase", "despacho", "--output", "json")
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		_ = os.WriteFile(filepath.Join(saidaDir, "comparacao.json"), []byte(capCmp.Stdout), 0o600)
	}
	var envCmp struct {
		Atual      central.RelatorioConsumo  `json:"atual"`
		Base       central.RelatorioConsumo  `json:"base"`
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(capCmp.Stdout), &envCmp); err != nil {
		t.Fatalf("JSON metricas consumo inválido: %v", err)
	}
	if !envCmp.Comparacao.RecorteEquivalente || !envCmp.Comparacao.QualidadeAtual.QualidadeCompletaVerificav || !envCmp.Comparacao.QualidadeBase.QualidadeCompletaVerificav {
		t.Fatalf("S5: recorte e qualidade simulada deveriam ser equivalentes e verificáveis: %+v", envCmp.Comparacao)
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
		t.Fatalf("S5: indicadores chars e chamadas devem ser conclusivos na Store: chars=%s chamadas=%s", charsStatus, chamadasStatus)
	}
	if tokStatus != "inconclusiva" {
		t.Fatalf("S5: tokens_entrada deve permanecer inconclusiva sem usage real: %s", tokStatus)
	}
	var bytesAntes, charsAntes, bytesDepois, charsDepois int
	for _, s := range saidasAntes {
		bytesAntes += s.Bytes
		charsAntes += s.Chars
	}
	for _, s := range saidasDepois {
		bytesDepois += s.Bytes
		charsDepois += s.Chars
	}
	t.Logf("MEDIÇÃO C9 R6 [base_real=%s(api=%d,commit=%s,sha256=%s), candidato_api=%d, us=2(orq/901,orq/902), panes_alvo=2/%d, canal=stdout, herdr=real, qualidade=simulada_fixture] recorte_equivalente=true | chars antes=%d (bytes=%d) depois=%d (bytes=%d) variacao_store=%.2f%% reducao=%.2f%% | chamadas antes=%d depois=%d variacao_store=%.2f%% reducao=%.2f%% | tokens=indisponiveis(status=%s,cobertura=%.0f%%)",
		binBase, baseInfo.API, baseInfo.Commit, baseSHA256[:12], api.Versao, len(panesArr), charsAntes, bytesAntes, charsDepois, bytesDepois, *charsVar, -*charsVar,
		len(saidasAntes), len(saidasDepois), *chamadasVar, -*chamadasVar, tokStatus, envCmp.Atual.Resumo.Tokens.CoberturaTokensPct)

	// Controle negativo na Store contra base histórica pendente.
	capNeg := rodarCandidato("metricas consumo negativo", "metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-base", "../../docs/eficiencia/linha-de-base-v1.json", "--base-id", "onda-436-despacho-inicial", "--fase", "despacho", "--output", "json")
	var envNeg struct {
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(capNeg.Stdout), &envNeg); err != nil || envNeg.Comparacao.Status != "inconclusiva" {
		t.Fatalf("S5 controle negativo histórico deveria ser inconclusiva: %+v", envNeg.Comparacao)
	}
}
