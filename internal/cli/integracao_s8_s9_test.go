package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/pgteste"
)

// TestIntegracaoS8S9IntervencaoEReconciliacaoP2 testa ponta a ponta o fluxo humano P2 Opção 1 (S8 e S9)
// com CLI, API e PostgreSQL reais de teste e Herdr simulado sem garantia atômica de sessão.
func TestIntegracaoS8S9IntervencaoEReconciliacaoP2(t *testing.T) {
	if orqTestSkillsDir == "" || orqTestBin == "" {
		t.Skip("defina ORQ_TEST_SKILLS_DIR e ORQ_TEST_BIN para executar integração ponta a ponta S8/S9")
	}
	if _, err := os.Stat(orqTestSkillsDir); err != nil {
		t.Fatalf("O6: ORQ_TEST_SKILLS_DIR inexistente: %v", err)
	}
	if _, err := os.Stat(orqTestBin); err != nil {
		t.Fatalf("O6: ORQ_TEST_BIN inexistente: %v", err)
	}

	db := pgteste.Novo(t)
	baseURL := apiteste.Servidor(t, db)
	mustOK := func(args ...string) string {
		t.Helper()
		code, out, errOut := rodarCLI(t, baseURL, args...)
		if code != 0 {
			t.Fatalf("orq %v falhou (code=%d)\nout=%s\nerr=%s", args, code, out, errOut)
		}
		return out
	}

	mustOK("coord", "registrar", "coord-145", "--pane", "wA:p1", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	mustOK("coord", "registrar", "coord-outro", "--pane", "wA:p2", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	ondaOut := mustOK("onda", "criar", "Onda S8 S9", "--nome", "s8-s9", "--us", "145", "--ate", "mr-pronta", "--ordem", "livre")
	var onda struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(ondaOut), &onda); err != nil {
		t.Fatalf("parse onda: %v", err)
	}
	resvOut := mustOK("reserva", "criar", jsonNumber(onda.ID), "--us", "orq/145", "--classe", "executor", "--papel", "implementacao", "--dono", "coord-145", "--chave", "resv-s8s9", "--worktree", "/tmp/wt-s8s9")
	var resv struct {
		ID      int64 `json:"id"`
		Geracao int64 `json:"geracao"`
	}
	if err := json.Unmarshal([]byte(resvOut), &resv); err != nil {
		t.Fatalf("parse reserva: %v", err)
	}
	tmp := t.TempDir()
	contratoPath := filepath.Join(tmp, "contrato-s8s9.json")
	contratoJSON := `{"versao_contrato":"1.0","politica":"separacao-familias-v1","hash_politica":"sha256:r11s8s9000000000000000000000000000000000000000000000000000000000","status":"selecionado","onda":"` + jsonNumber(onda.ID) + `","projeto":"orq","us":"orq/145","papel":"implementacao","rodada":1,"sha":"eb462b5","escopo_autorizacao":{"escopo":"mr-pronta","aliases_autorizados":["claude-impl"],"modo_autonomo":true},"escolhido":{"alias":"claude-impl","harness":"claude","modelo":"claude-sonnet-4","esforco":"medium","familia":"claude"}}`
	if err := os.WriteFile(contratoPath, []byte(contratoJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	despOut := mustOK("despacho", "validar", "--contrato", contratoPath, "--reserva", jsonNumber(resv.ID))
	var desp struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(despOut), &desp); err != nil || desp.ID <= 0 {
		t.Fatalf("parse despacho: %v (%s)", err, despOut)
	}
	mustOK("despacho", "conferir", "--contrato", contratoPath, "--reserva", jsonNumber(resv.ID), "--pane", "w1:p31", "--harness", "claude", "--modelo", "claude-sonnet-4", "--esforco", "medium")
	mustOK("reserva", "renovar", jsonNumber(resv.ID), "--dono", "coord-145", "--geracao", jsonNumber(resv.Geracao), "--pane", "w1:p31", "--status", "exec", "--papel", "implementacao", "--rodada", "1")

	fakeBin := filepath.Join(tmp, "bin")
	pendDir := filepath.Join(tmp, "orq", "TG-145", "pendencias")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(orqTestBin, filepath.Join(fakeBin, "orq")); err != nil {
		t.Fatal(err)
	}
	// Herdr simulado no formato instalado (expõe agent_session.value, mas SEM --session-id em agent prompt --help)
	herdrSemGarantia := "#!/bin/bash\ncase \"$1:$2\" in\n  agent:get) echo '{\"result\":{\"agent\":{\"name\":\"w1\",\"agent_status\":\"done\",\"pane_id\":\"w1:p31\",\"terminal_id\":\"T-31\",\"agent_session\":{\"value\":\"sess-A\"}}}}' ;;\n  pane:process-info) echo '{\"result\":{\"process_info\":{\"foreground_processes\":[{\"pid\":999}]}}}' ;;\n  agent:prompt) [ \"${3:-}\" = \"--help\" ] && echo 'Usage: herdr agent prompt <TARGET> <TEXT> [--wait]' && exit 0; echo 'ERRO_PROMPT_PROIBIDO_P2' >&2; exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "herdr"), []byte(herdrSemGarantia), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeBin, "ps"), []byte("#!/bin/bash\nprintf '  999     1 agy\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	retScript := filepath.Join(orqTestSkillsDir, "skills", "orquestrador", "scripts", "retomar-worker.sh")
	relPath := filepath.Join(tmp, "relatorio-r1.md")
	runRet := func(coord string, extra ...string) (int, string) {
		args := []string{
			retScript,
			"--agente", "w1",
			"--relatorio", relPath,
			"--us", "orq/145",
			"--rodada", "1",
			"--onda", jsonNumber(onda.ID),
			"--reserva", jsonNumber(resv.ID),
			"--geracao", jsonNumber(resv.Geracao),
			"--pane", "w1:p31",
			"--sha", "eb462b5",
		}
		args = append(args, extra...)
		cmd := exec.Command("bash", args...)
		cmd.Env = append(os.Environ(),
			"PATH="+fakeBin+":"+os.Getenv("PATH"),
			"ORQ_SERVIDOR_URL="+baseURL,
			"ORQ_COORD="+coord,
			"ORQ_TRABALHO_DIR="+tmp,
		)
		out, err := cmd.CombinedOutput()
		rc := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				rc = ee.ExitCode()
			} else {
				rc = 1
			}
		}
		return rc, string(out)
	}

	// 1. S8 (P3 Opção 1A): sem --despacho NÃO pode emitir falso intervencao_humana_sessao!
	rcSemDesp, outSemDesp := runRet("coord-145", "--chave", "s8-semdesp")
	if rcSemDesp != 14 || !strings.Contains(outSemDesp, `"acao":"erro_intervencao"`) {
		t.Fatalf("S8 (P3 1A): sem --despacho esperava rc=14 erro_intervencao, veio rc=%d out=%s", rcSemDesp, outSemDesp)
	}

	// 2. S8 (P3 Opção 1A): com --despacho cria intervenção diretamente na Central (sem arquivo em pendDir)!
	rcP2, outP2 := runRet("coord-145", "--chave", "s8-chave-1", "--despacho", jsonNumber(desp.ID), "--pendencias-dir", pendDir)
	if rcP2 != 12 || !strings.Contains(outP2, `"acao":"intervencao_humana_sessao"`) {
		t.Fatalf("S8: esperava rc=12 intervencao_humana_sessao, veio rc=%d out=%s", rcP2, outP2)
	}
	var respP2 struct {
		PendenciaChave string `json:"pendencia_chave"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(outP2)), &respP2); err != nil {
		t.Fatalf("S8: parse JSON: %v (%s)", err, outP2)
	}
	if respP2.PendenciaChave == "" {
		t.Fatalf("S8: esperava pendencia_chave preenchida, veio %+v", respP2)
	}
	// Verifica que a pendência está realmente aberta na Central (`orq pend list --abertas`)!
	abertasOut := mustOK("pend", "list", "--abertas")
	if !strings.Contains(abertasOut, respP2.PendenciaChave) {
		t.Fatalf("S8: pendência %s não apareceu em `orq pend list --abertas`: %s", respP2.PendenciaChave, abertasOut)
	}
	// Verifica zero tentativas órfãs na tabela retomada_tentativa e zero arquivos .md criados!
	listRet0 := mustOK("us", "retomada", "listar", "orq/145", "--rodada", "1")
	if strings.TrimSpace(listRet0) != "[]" {
		t.Fatalf("S8: não deveria haver tentativa órfã, veio %s", listRet0)
	}
	if mds, err := filepath.Glob(filepath.Join(pendDir, "*.md")); err != nil || len(mds) != 0 {
		t.Fatalf("S8 (P3 1A): não deveria criar arquivo .md em %s, veio %d (%v)", pendDir, len(mds), mds)
	}

	// 3. S8 idempotência: repetir a mesma chamada (ou com pendência aberta) mantém 0 arquivos e 1 pendência aberta!
	rcRep, outRep := runRet("coord-145", "--chave", "s8-chave-1", "--despacho", jsonNumber(desp.ID), "--pendencias-dir", pendDir)
	if rcRep != 12 {
		t.Fatalf("S8 idempotência: esperava rc=12, veio rc=%d out=%s", rcRep, outRep)
	}

	// Responde com opção 1 (não veto) e resolve a pendência de intervenção para limpar o estado antes de testar S9!
	mustOK("pend", "responder", respP2.PendenciaChave, "--opcao", "1")
	mustOK("pend", "resolver", respP2.PendenciaChave)

	// 4. S9: reconciliação de tentativa incerta sob transporte sem garantia (separada de envio) + titularidade + reinício!
	// Cria tentativa 's9-inc' -> em_envio -> incerta para coord-145 diretamente pela CLI.
	mustOK("us", "retomada", "solicitar", "orq/145", "--chave", "s9-inc", "--rodada", "1",
		"--reserva", jsonNumber(resv.ID), "--geracao", jsonNumber(resv.Geracao),
		"--pane", "w1:p31", "--sessao", "sess-A", "--sha", "eb462b5", "--status-pane", "done", "--max-tentativas", "1")
	preOut := mustOK("us", "retomada", "solicitar", "orq/145", "--chave", "s9-inc", "--rodada", "1",
		"--reserva", jsonNumber(resv.ID), "--geracao", jsonNumber(resv.Geracao),
		"--pane", "w1:p31", "--sessao", "sess-A", "--sha", "eb462b5", "--confirmar-pre-envio")
	var preRes struct {
		Retomada struct {
			ID         int64  `json:"id"`
			TokenEnvio string `json:"token_envio"`
		} `json:"retomada"`
	}
	if err := json.Unmarshal([]byte(preOut), &preRes); err != nil || preRes.Retomada.TokenEnvio == "" {
		t.Fatalf("parse preOut: %v (%s)", err, preOut)
	}
	mustOK("us", "retomada", "atualizar", "orq/145", "--chave", "s9-inc", "--status", "incerta",
		"--token-envio", preRes.Retomada.TokenEnvio, "--impedimento", "envio_incerto:timeout")

	// Abre e responde decisão afirmativa específica para s9-inc.
	var pDec struct {
		Chave string `json:"chave"`
	}
	decisao := mustOK("us", "retomada", "decisao", "orq/145", "--tentativa-id", jsonNumber(preRes.Retomada.ID))
	if err := json.Unmarshal([]byte(decisao), &pDec); err != nil || pDec.Chave == "" {
		t.Fatalf("decisão: %v %s", err, decisao)
	}
	mustOK("pend", "responder", pDec.Chave, "--opcao", "1")
	mustOK("pend", "resolver", pDec.Chave)

	// 4a. --dry-run explícito NÃO pode persistir reconciliação!
	rcDry, _ := runRet("coord-145", "--chave", "s9-dry", "--max-tentativas", "1", "--reconciliar-anterior", "--decisao-humana", pDec.Chave, "--dry-run")
	if rcDry != 0 && rcDry != 14 {
		t.Fatalf("S9 dry-run inesperado: rc=%d", rcDry)
	}
	listAposDry := mustOK("us", "retomada", "listar", "orq/145", "--rodada", "1")
	if !strings.Contains(listAposDry, `"concluida_em": null`) && strings.Contains(listAposDry, `"concluida_em":"`) {
		t.Fatalf("S9: --dry-run explícito não deveria encerrar s9-inc: %s", listAposDry)
	}

	// 4b. Outro coordenador (coord-outro) NÃO pode reconciliar s9-inc de coord-145!
	rcOutro, outOutro := runRet("coord-outro", "--chave", "s9-outro", "--max-tentativas", "1", "--reconciliar-anterior", "--decisao-humana", pDec.Chave, "--pendencias-dir", pendDir)
	if rcOutro != 14 || !strings.Contains(outOutro, "coordenador_divergente") {
		t.Fatalf("S9/O1: outro coordenador deveria receber coordenador_divergente, veio rc=%d out=%s", rcOutro, outOutro)
	}

	// 4c. Titular (coord-145) reconcilia s9-inc SEM enviar prompt e SEM gastar novo orçamento!
	rcRec, outRec := runRet("coord-145", "--chave", "s9-rec", "--max-tentativas", "1", "--reconciliar-anterior", "--decisao-humana", pDec.Chave, "--pendencias-dir", pendDir)
	if rcRec != 14 {
		t.Fatalf("S9: com max-tentativas=1 após reconciliar s9-inc esperava rc=14 (limite), veio rc=%d out=%s", rcRec, outRec)
	}
	// Releitura após reinício: s9-inc DEVE estar encerrada (concluida_em preenchido) e ZERO nova tentativa autorizada!
	listPos := mustOK("us", "retomada", "listar", "orq/145", "--rodada", "1")
	var itens []struct {
		Chave       string  `json:"chave"`
		Status      string  `json:"status"`
		ConcluidaEm *string `json:"concluida_em"`
	}
	if err := json.Unmarshal([]byte(listPos), &itens); err != nil {
		t.Fatalf("parse listPos: %v (%s)", err, listPos)
	}
	achouIncEncerrada := false
	for _, it := range itens {
		if it.Chave == "s9-inc" && it.ConcluidaEm != nil && *it.ConcluidaEm != "" {
			achouIncEncerrada = true
		}
		if it.Status == "autorizada" || it.Status == "em_envio" {
			t.Fatalf("S9: não deveria criar nova trava ativa sob transporte sem garantia: %+v", it)
		}
	}
	if !achouIncEncerrada {
		t.Fatalf("S9: tentativa s9-inc deveria estar reconciliada/encerrada após releitura: %s", listPos)
	}
}
