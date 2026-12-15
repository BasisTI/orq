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

	// 1. Retomada idempotente via CLI
	ret1Out := mustOK("us", "retomada", "solicitar", "orq/143", "--chave", "r6-auto-1", "--rodada", "6", "--status-pane", "done", "--fim-testes", "2026-12-14T00:25:00Z")
	var ret1 struct {
		Autorizada bool   `json:"autorizada"`
		Acao       string `json:"acao"`
	}
	if err := json.Unmarshal([]byte(ret1Out), &ret1); err != nil || !ret1.Autorizada || ret1.Acao != "retomar" {
		t.Fatalf("ret1 inesperado: err=%v out=%s", err, ret1Out)
	}
	// Reinício com chave nova enquanto ativa -> ja_em_andamento (não duplica)
	retDupOut := mustOK("us", "retomada", "solicitar", "orq/143", "--chave", "r6-auto-2", "--rodada", "6", "--status-pane", "done")
	var retDup struct {
		Autorizada bool   `json:"autorizada"`
		Duplicada  bool   `json:"duplicada"`
		Acao       string `json:"acao"`
	}
	if err := json.Unmarshal([]byte(retDupOut), &retDup); err != nil || retDup.Autorizada || !retDup.Duplicada || retDup.Acao != "ja_em_andamento" {
		t.Fatalf("retDup inesperado: err=%v out=%s", err, retDupOut)
	}
	mustOK("us", "retomada", "atualizar", "orq/143", "--chave", "r6-auto-1", "--status", "concluida")

	// 2. Recorrência A/B/A/B/A na PR orq#76 + aprovação preservada na skills#100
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
	mustOK("us", "classe-decisao", "orq/143", "--pr", prOrq, "--classe", "aceite_indevido_ci", "--pendencia", "orq/143#P1", "--resolver")

	mustOK("us", "pr-aprovar", "orq/143", "--rodada", "9", "--pr", prSkills, "--sha", "aaaaaaa1111111")
	codeRe, _, errRe := rodarCLI(t, baseURL, "us", "achado", "orq/143", "--rodada", "10", "--pr", prSkills, "--classe", "nova", "--severidade", "serio", "--variante", "reabrir", "--sha", "aaaaaaa1111111")
	if codeRe == 0 || !strings.Contains(errRe, "pr_ja_aprovada_mesmo_sha") {
		t.Fatalf("esperava recusa pr_ja_aprovada_mesmo_sha, code=%d err=%s", codeRe, errRe)
	}

	// 3. Marco relatorio_disponivel e consulta de métricas
	mustOK("us", "evento", "orq/143", "relatorio_disponivel", "--chave", "r6-rel", "--rodada", "6", "--origem", "2026-12-14T00:27:00Z")
	metOut := mustOK("metricas", "--onda", jsonNumber(onda.ID))
	if !strings.Contains(metOut, `"fim_testes_ate_entrega_s":120`) && !strings.Contains(metOut, `"fim_testes_ate_entrega_s": 120`) {
		t.Fatalf("esperava fim_testes_ate_entrega_s=120 em metricas: %s", metOut)
	}
	if !strings.Contains(metOut, `"por_classe"`) || !strings.Contains(metOut, `"aceite_indevido_ci"`) {
		t.Fatalf("esperava por_classe com aceite_indevido_ci em metricas: %s", metOut)
	}

	// 4. Integração real com os scripts do worktree skills-TG-145 quando ORQ_TEST_SKILLS_DIR e ORQ_TEST_BIN estão definidos
	skillsDir := os.Getenv("ORQ_TEST_SKILLS_DIR")
	orqBin := os.Getenv("ORQ_TEST_BIN")
	if skillsDir != "" && orqBin != "" {
		tmp := t.TempDir()
		fakeBin := filepath.Join(tmp, "bin")
		if err := os.MkdirAll(fakeBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(orqBin, filepath.Join(fakeBin, "orq")); err != nil {
			t.Fatal(err)
		}
		// herdr e ps falsos (ocioso sem filhos)
		herdrFake := "#!/bin/bash\ncase \"$1:$2\" in\n  agent:get) echo '{\"result\":{\"agent\":{\"name\":\"w1\",\"agent_status\":\"done\",\"pane_id\":\"w1:p31\"}}}' ;;\n  pane:process-info) echo '{\"result\":{\"process_info\":{\"foreground_processes\":[{\"pid\":999}]}}}' ;;\n  agent:prompt) echo '{\"result\":{\"ok\":true}}' ;;\nesac\n"
		if err := os.WriteFile(filepath.Join(fakeBin, "herdr"), []byte(herdrFake), 0o755); err != nil {
			t.Fatal(err)
		}
		psFake := "#!/bin/bash\nprintf '  999     1 agy\\n'\n"
		if err := os.WriteFile(filepath.Join(fakeBin, "ps"), []byte(psFake), 0o755); err != nil {
			t.Fatal(err)
		}

		retScript := filepath.Join(skillsDir, "skills", "orquestrador", "scripts", "retomar-worker.sh")
		relPath := filepath.Join(tmp, "relatorio-r1.md")
		cmd := exec.Command("bash", retScript,
			"--agente", "w1",
			"--relatorio", relPath,
			"--us", "orq/145",
			"--rodada", "1",
			"--chave", "int-cross-1",
			"--sha", "43dabb8",
		)
		cmd.Env = append(os.Environ(),
			"PATH="+fakeBin+":"+os.Getenv("PATH"),
			"ORQ_SERVIDOR_URL="+baseURL,
			"ORQ_COORD=coord-145",
		)
		outBytes, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("integração retomar-worker.sh + orq real falhou: %v\n%s", err, string(outBytes))
		}
		if !strings.Contains(string(outBytes), `"acao":"retomado"`) {
			t.Fatalf("esperava acao=retomado na integração entre worktrees, veio: %s", string(outBytes))
		}
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
