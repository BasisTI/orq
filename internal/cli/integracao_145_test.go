package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/cli"
	"github.com/BasisTI/orq/internal/pgteste"
)

// O6: captura ORQ_TEST_SKILLS_DIR e ORQ_TEST_BIN no init() ANTES de TestMain/semdaemon.Main
// limpar as variáveis ORQ_* do ambiente do processo.
var (
	orqTestSkillsDir = os.Getenv("ORQ_TEST_SKILLS_DIR")
	orqTestBin       = os.Getenv("ORQ_TEST_BIN")
)

func rodarCLI(t *testing.T, baseURL string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	env := func(k string) string {
		if k == "ORQ_SERVIDOR_URL" {
			return baseURL
		}
		if k == "ORQ_COORD" {
			return "coord-145"
		}
		return ""
	}
	code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false)
	return code, out.String(), errOut.String()
}

func TestIntegracaoCLI145RetomadaRecorrenciaMetricas(t *testing.T) {
	baseURL := apiteste.Servidor(t, pgteste.Novo(t))

	mustOK := func(args ...string) string {
		t.Helper()
		code, out, errOut := rodarCLI(t, baseURL, args...)
		if code != 0 {
			t.Fatalf("orq %v falhou (code=%d)\nout=%s\nerr=%s", args, code, out, errOut)
		}
		return out
	}

	mustOK("coord", "registrar", "coord-145", "--projeto", "orq", "--pane", "w1:p1")
	ondaOut := mustOK("onda", "criar", "Simulação 435", "--nome", "sim-435", "--us", "143,145", "--ate", "mr-pronta", "--ordem", "livre")
	var onda struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(ondaOut), &onda); err != nil {
		t.Fatalf("parse onda: %v (%s)", err, ondaOut)
	}

	// Prepara despacho vivo para orq/143 (rodada 6, pane w1:p31)
	resv143Out := mustOK("reserva", "criar", jsonNumber(onda.ID), "--us", "orq/143", "--classe", "executor", "--papel", "implementacao", "--dono", "coord-145", "--chave", "resv-143-r6", "--worktree", "/tmp/wt-143")
	var resv143 struct {
		ID      int64 `json:"id"`
		Geracao int64 `json:"geracao"`
	}
	if err := json.Unmarshal([]byte(resv143Out), &resv143); err != nil {
		t.Fatalf("parse reserva 143: %v (%s)", err, resv143Out)
	}
	mustOK("reserva", "renovar", jsonNumber(resv143.ID), "--dono", "coord-145", "--geracao", jsonNumber(resv143.Geracao), "--pane", "w1:p31", "--status", "exec", "--papel", "implementacao", "--rodada", "6")

	// 1. Retomada idempotente via CLI
	ret1Out := mustOK("us", "retomada", "solicitar", "orq/143", "--chave", "r6-auto-1", "--rodada", "6", "--reserva", jsonNumber(resv143.ID), "--geracao", jsonNumber(resv143.Geracao), "--pane", "w1:p31", "--sha", "0bc4805", "--status-pane", "done", "--fim-testes", "2026-12-14T00:25:00Z")
	var ret1 struct {
		Autorizada bool   `json:"autorizada"`
		Acao       string `json:"acao"`
	}
	if err := json.Unmarshal([]byte(ret1Out), &ret1); err != nil || !ret1.Autorizada || ret1.Acao != "retomar" {
		t.Fatalf("ret1 inesperado: err=%v out=%s", err, ret1Out)
	}
	// Reinício com chave nova enquanto ativa -> ja_em_andamento (não duplica)
	retDupOut := mustOK("us", "retomada", "solicitar", "orq/143", "--chave", "r6-auto-2", "--rodada", "6", "--reserva", jsonNumber(resv143.ID), "--geracao", jsonNumber(resv143.Geracao), "--pane", "w1:p31", "--status-pane", "done")
	var retDup struct {
		Autorizada bool   `json:"autorizada"`
		Duplicada  bool   `json:"duplicada"`
		Acao       string `json:"acao"`
	}
	if err := json.Unmarshal([]byte(retDupOut), &retDup); err != nil || retDup.Autorizada || !retDup.Duplicada || retDup.Acao != "ja_em_andamento" {
		t.Fatalf("retDup inesperado: err=%v out=%s", err, retDupOut)
	}
	mustOK("us", "retomada", "atualizar", "orq/143", "--chave", "r6-auto-1", "--status", "concluida")

	// 2. Recorrência A/B/A/B/A na PR orq#76 + pendência real respondida (O2) + aprovação preservada na skills#100
	prOrq := "https://github.com/BasisTI/orq/pull/76"
	prSkills := "https://github.com/BasisTI/skills/pull/100"
	mustOK("us", "achado", "orq/143", "--rodada", "1", "--pr", prOrq, "--classe", "aceite_indevido_ci", "--severidade", "bloqueante", "--variante", "checks homonimos", "--modelo", "gemini-4-neon-medium", "--falso-aceite")
	mustOK("us", "achado", "orq/143", "--rodada", "2", "--pr", prOrq, "--classe", "outra_b", "--severidade", "serio", "--variante", "b1")
	ach2Out := mustOK("us", "achado", "orq/143", "--rodada", "3", "--pr", prOrq, "--classe", "aceite_indevido_ci", "--severidade", "bloqueante", "--variante", "resposta parcial", "--modelo", "claude-opus-5-5", "--regressao", "--falso-aceite")
	if !strings.Contains(ach2Out, "corrigir_classe_com_matriz") {
		t.Fatalf("esperava corrigir_classe_com_matriz na 2ª ocorrência: %s", ach2Out)
	}
	ach3Out := mustOK("us", "achado", "orq/143", "--rodada", "5", "--pr", prOrq, "--classe", "aceite_indevido_ci", "--severidade", "bloqueante", "--variante", "reinicio", "--regressao", "--falso-aceite")
	if !strings.Contains(ach3Out, "interromper_e_decidir") {
		t.Fatalf("esperava interromper_e_decidir na 3ª ocorrência: %s", ach3Out)
	}
	// O2: cria e responde pendência real antes de resolver a decisão de classe
	pendOut := mustOK("pend", "add", "orq/143", "--tipo", "decisao", "Redesenhar classe aceite_indevido_ci")
	var pend struct {
		Chave string `json:"chave"`
	}
	if err := json.Unmarshal([]byte(pendOut), &pend); err != nil || pend.Chave == "" {
		t.Fatalf("parse pend: %v (%s)", err, pendOut)
	}
	mustOK("pend", "responder", pend.Chave, "Opção 1: redesenhar agregador")
	mustOK("us", "classe-decisao", "orq/143", "--pr", prOrq, "--classe", "aceite_indevido_ci", "--pendencia", pend.Chave, "--resolver")

	mustOK("us", "pr-aprovar", "orq/143", "--rodada", "9", "--pr", prSkills, "--sha", "aaaaaaa1111111")
	codeRe, _, errRe := rodarCLI(t, baseURL, "us", "achado", "orq/143", "--rodada", "10", "--pr", prSkills, "--classe", "nova", "--severidade", "serio", "--variante", "reabrir", "--sha", "aaaaaaa1111111")
	if codeRe == 0 || !strings.Contains(errRe, "pr_ja_aprovada_mesmo_sha") {
		t.Fatalf("esperava recusa pr_ja_aprovada_mesmo_sha, code=%d err=%s", codeRe, errRe)
	}

	// 3. Marco relatorio_disponivel com mesmo SHA e consulta de métricas
	mustOK("us", "evento", "orq/143", "relatorio_disponivel", "--chave", "r6-rel", "--rodada", "6", "--sha", "0bc4805", "--origem", "2026-12-14T00:27:00Z")
	metOut := mustOK("metricas", "--onda", jsonNumber(onda.ID))
	if !strings.Contains(metOut, `"fim_testes_ate_entrega_s":120`) && !strings.Contains(metOut, `"fim_testes_ate_entrega_s": 120`) {
		t.Fatalf("esperava fim_testes_ate_entrega_s=120 em metricas: %s", metOut)
	}
	if !strings.Contains(metOut, `"por_classe"`) || !strings.Contains(metOut, `"aceite_indevido_ci"`) {
		t.Fatalf("esperava por_classe com aceite_indevido_ci em metricas: %s", metOut)
	}

	// 4. O6: Integração real com os scripts do worktree skills-TG-145 quando ORQ_TEST_SKILLS_DIR ou ORQ_TEST_BIN são fornecidos.
	// Valida que os caminhos existem (nunca pula silenciosamente!) e executa AMBOS retomar-worker.sh e registrar-recorrencia.sh!
	if orqTestSkillsDir != "" || orqTestBin != "" {
		if orqTestSkillsDir == "" || orqTestBin == "" {
			t.Fatalf("O6: informe ORQ_TEST_SKILLS_DIR (%q) e ORQ_TEST_BIN (%q) juntos", orqTestSkillsDir, orqTestBin)
		}
		if _, err := os.Stat(orqTestSkillsDir); err != nil {
			t.Fatalf("O6: ORQ_TEST_SKILLS_DIR inexistente: %v", err)
		}
		if _, err := os.Stat(orqTestBin); err != nil {
			t.Fatalf("O6: ORQ_TEST_BIN inexistente: %v", err)
		}

		// Prepara despacho vivo para orq/145 (rodada 1, pane w1:p32)
		resv145Out := mustOK("reserva", "criar", jsonNumber(onda.ID), "--us", "orq/145", "--classe", "executor", "--papel", "implementacao", "--dono", "coord-145", "--chave", "resv-145-r1", "--worktree", "/tmp/wt-145")
		var resv145 struct {
			ID      int64 `json:"id"`
			Geracao int64 `json:"geracao"`
		}
		if err := json.Unmarshal([]byte(resv145Out), &resv145); err != nil {
			t.Fatalf("parse reserva 145: %v", err)
		}
		mustOK("reserva", "renovar", jsonNumber(resv145.ID), "--dono", "coord-145", "--geracao", jsonNumber(resv145.Geracao), "--pane", "w1:p32", "--status", "exec", "--papel", "implementacao", "--rodada", "1")

		tmp := t.TempDir()
		fakeBin := filepath.Join(tmp, "bin")
		pendDir := filepath.Join(tmp, "pendencias")
		if err := os.MkdirAll(fakeBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(orqTestBin, filepath.Join(fakeBin, "orq")); err != nil {
			t.Fatal(err)
		}
		herdrFake := "#!/bin/bash\ncase \"$1:$2\" in\n  agent:get) echo '{\"result\":{\"agent\":{\"name\":\"w1\",\"agent_status\":\"done\",\"pane_id\":\"w1:p32\"}}}' ;;\n  pane:process-info) echo '{\"result\":{\"process_info\":{\"foreground_processes\":[{\"pid\":999}]}}}' ;;\n  agent:prompt) echo '{\"result\":{\"ok\":true}}' ;;\nesac\n"
		if err := os.WriteFile(filepath.Join(fakeBin, "herdr"), []byte(herdrFake), 0o755); err != nil {
			t.Fatal(err)
		}
		psFake := "#!/bin/bash\nprintf '  999     1 agy\\n'\n"
		if err := os.WriteFile(filepath.Join(fakeBin, "ps"), []byte(psFake), 0o755); err != nil {
			t.Fatal(err)
		}
		envScripts := append(os.Environ(),
			"PATH="+fakeBin+":"+os.Getenv("PATH"),
			"ORQ_SERVIDOR_URL="+baseURL,
			"ORQ_COORD=coord-145",
		)

		// 4a. retomar-worker.sh real contra API real
		retScript := filepath.Join(orqTestSkillsDir, "skills", "orquestrador", "scripts", "retomar-worker.sh")
		relPath := filepath.Join(tmp, "relatorio-r1.md")
		cmdRet := exec.Command("bash", retScript,
			"--agente", "w1",
			"--relatorio", relPath,
			"--us", "orq/145",
			"--rodada", "1",
			"--onda", jsonNumber(onda.ID),
			"--reserva", jsonNumber(resv145.ID),
			"--geracao", jsonNumber(resv145.Geracao),
			"--pane", "w1:p32",
			"--chave", "int-cross-1",
			"--sha", "43dabb8",
		)
		cmdRet.Env = envScripts
		outRet, err := cmdRet.CombinedOutput()
		if err != nil {
			t.Fatalf("O6: retomar-worker.sh + orq real falhou: %v\n%s", err, string(outRet))
		}
		if !strings.Contains(string(outRet), `"acao":"retomado"`) {
			t.Fatalf("O6: esperava acao=retomado, veio: %s", string(outRet))
		}

		// 4b. registrar-recorrencia.sh real contra API real (3 ocorrências -> gera pendência única)
		recScript := filepath.Join(orqTestSkillsDir, "skills", "orquestrador", "scripts", "registrar-recorrencia.sh")
		prTeste := "https://github.com/BasisTI/orq/pull/78"
		for _, rod := range []string{"1", "2", "3"} {
			cmdRec := exec.Command("bash", recScript,
				"--us", "orq/145",
				"--rodada", rod,
				"--pr", prTeste,
				"--classe", "classe_int",
				"--severidade", "bloqueante",
				"--variante", "var-"+rod,
				"--pendencias-dir", pendDir,
			)
			cmdRec.Env = envScripts
			outRec, err := cmdRec.CombinedOutput()
			if err != nil {
				t.Fatalf("O6: registrar-recorrencia.sh r%s falhou: %v\n%s", rod, err, string(outRec))
			}
			if rod == "3" && !strings.Contains(string(outRec), `"sinal":"interromper_e_decidir"`) {
				t.Fatalf("O6: esperava interromper_e_decidir na r3, veio: %s", string(outRec))
			}
		}
		entries, err := os.ReadDir(pendDir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("O6: esperava exatamente 1 arquivo de pendência gerado por registrar-recorrencia.sh, veio %d (err=%v)", len(entries), err)
		}
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
