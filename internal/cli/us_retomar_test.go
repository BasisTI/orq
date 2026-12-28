package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/retomar"
)

type herdrFakeCLI struct {
	estado            string
	pane              string
	sessao            string
	bgAtivo           bool
	semGarantiaSessao bool
	promptTimeout     bool
	prompts           []string
}

func (f *herdrFakeCLI) Estado(_ context.Context, agente string) retomar.EstadoAgente {
	st := f.estado
	if st == "" {
		st = "done"
	}
	pn := f.pane
	if pn == "" {
		pn = "w1:p31"
	}
	sid := f.sessao
	if sid == "" {
		sid = "sess-A"
	}
	cod := retomar.CodEstadoDone
	switch st {
	case "working":
		cod = retomar.CodEstadoWorking
	case "idle":
		cod = retomar.CodEstadoIdle
	case "blocked":
		cod = retomar.CodEstadoBlocked
	case "done":
		cod = retomar.CodEstadoDone
	}
	return retomar.EstadoAgente{Sinal: st, Estado: st, Agente: agente, Pane: pn, Sessao: sid, Codigo: cod}
}

func (f *herdrFakeCLI) Filhos(_ context.Context, agente string) retomar.FilhosAgente {
	if f.bgAtivo {
		return retomar.FilhosAgente{
			Sinal:  "com_filhos",
			Agente: agente,
			Pane:   f.pane,
			Filhos: []retomar.ProcessoFilho{{PID: 200, Nome: "bash"}},
			Codigo: retomar.CodFilhosCom,
		}
	}
	return retomar.FilhosAgente{Sinal: "sem_filhos", Agente: agente, Pane: f.pane, Codigo: retomar.CodFilhosSem}
}

func (f *herdrFakeCLI) SuportaSessao(_ context.Context) bool {
	return !f.semGarantiaSessao
}

func (f *herdrFakeCLI) Prompt(_ context.Context, alvo, _, _ string, _ int) retomar.ResultadoPrompt {
	f.prompts = append(f.prompts, alvo)
	if f.promptTimeout {
		return retomar.ResultadoPrompt{Sinal: "nao_confirmado", Agente: alvo, Estado: "done", Codigo: "timeout", Exit: retomar.CodPromptNaoConfirmado}
	}
	return retomar.ResultadoPrompt{Sinal: "entregue", Agente: alvo, Estado: "working", Exit: retomar.CodPromptEntregue}
}

func rodarComHerdr(t *testing.T, env map[string]string, h retomar.Herdr, args ...string) resultado {
	t.Helper()
	var out, errBuf bytes.Buffer
	app := &App{
		In:           strings.NewReader(""),
		Out:          &out,
		Err:          &errBuf,
		Env:          func(k string) string { return env[k] },
		herdrRetomar: h,
	}
	code := app.Run(args)
	return resultado{code: code, out: out.String(), err: errBuf.String()}
}

func TestUSRetomarContraCentral(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "coord-189", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	ondaOut := ok(t, env, "onda", "criar", "Onda 189", "--nome", "onda-189", "--us", "189")
	var onda struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(ondaOut), &onda); err != nil {
		t.Fatalf("parse onda: %v (%s)", err, ondaOut)
	}

	resvOut := ok(t, env, "reserva", "criar", fmt.Sprint(onda.ID), "--us", "orq/189", "--classe", "executor", "--papel", "implementacao", "--dono", "coord-189", "--chave", "resv-189-r1", "--worktree", "/tmp/wt-189")
	var resv struct {
		ID      int64 `json:"id"`
		Geracao int64 `json:"geracao"`
	}
	if err := json.Unmarshal([]byte(resvOut), &resv); err != nil {
		t.Fatalf("parse reserva: %v (%s)", err, resvOut)
	}
	resvID := fmt.Sprint(resv.ID)
	ger := fmt.Sprint(resv.Geracao)
	ok(t, env, "reserva", "renovar", resvID, "--dono", "coord-189", "--geracao", ger, "--pane", "w1:p31", "--status", "exec", "--papel", "implementacao", "--rodada", "1")

	dir := t.TempDir()
	rel := filepath.Join(dir, "executor.md")
	sha := "0bc48059b5d9948237395c59d04a0d2dab65871c"

	// 1. Uso inválido (sem --agente e --pr curta) -> exit 2
	h := &herdrFakeCLI{estado: "done", pane: "w1:p31", sessao: "sess-A"}
	rUso := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--relatorio", rel, "--rodada", "1", "--chave", "k-uso")
	if rUso.code != 2 || !strings.Contains(rUso.out, `"estado": "uso"`) {
		t.Fatalf("uso inválido: code=%d out=%s err=%s", rUso.code, rUso.out, rUso.err)
	}
	rPRCurta := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--pr", "BasisTI/orq#117", "--chave", "k-uso-pr")
	if rPRCurta.code != 2 || !strings.Contains(rPRCurta.out, `"estado": "uso"`) {
		t.Fatalf("--pr curta deveria falhar com exit 2: code=%d out=%s err=%s", rPRCurta.code, rPRCurta.out, rPRCurta.err)
	}

	// 2. Trabalhando -> exit 10
	h.estado = "working"
	rWork := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--sha", sha, "--chave", "k-work")
	if rWork.code != 10 || !strings.Contains(rWork.out, `"estado": "trabalhando"`) {
		t.Fatalf("trabalhando: code=%d out=%s err=%s", rWork.code, rWork.out, rWork.err)
	}

	// 3. Background ativo -> exit 11
	h.estado = "done"
	h.bgAtivo = true
	rBG := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--sha", sha, "--chave", "k-bg")
	if rBG.code != 11 || !strings.Contains(rBG.out, `"estado": "background_ativo"`) {
		t.Fatalf("background: code=%d out=%s err=%s", rBG.code, rBG.out, rBG.err)
	}
	h.bgAtivo = false

	// 4. Dry-run contra Central real -> exit 0 sem enviar prompt nem gravar tentativa
	rDry := rodarComHerdr(t, env, h, "us", "retomar", "--us", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-dry", "--dry-run")
	if rDry.code != 0 || !strings.Contains(rDry.out, `"acao": "dry_run"`) || len(h.prompts) != 0 {
		t.Fatalf("dry-run: code=%d out=%s prompts=%v", rDry.code, rDry.out, h.prompts)
	}

	// 5. Ocioso sem relatório -> retoma uma única vez via Central real (solicitar -> pre-envio -> prompt -> enviada)
	rRet := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-ret-1")
	if rRet.code != 0 || !strings.Contains(rRet.out, `"acao": "retomado"`) || !strings.Contains(rRet.out, `"status_central": "enviada"`) {
		t.Fatalf("retomada real: code=%d out=%s err=%s", rRet.code, rRet.out, rRet.err)
	}
	if len(h.prompts) != 1 || h.prompts[0] != "w1:p31" {
		t.Fatalf("esperava 1 prompt para w1:p31, veio %v", h.prompts)
	}

	// 6. Segunda chamada com a mesma chave -> idempotente (exit 13, 0 prompts extras)
	rDup := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "1", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-ret-1")
	if rDup.code != 13 || len(h.prompts) != 1 {
		t.Fatalf("duplicata: code=%d out=%s prompts=%v", rDup.code, rDup.out, h.prompts)
	}

	// 7. Timeout incerto na rodada 2 -> exit 15 e grava status=incerta na Central real
	ok(t, env, "reserva", "renovar", resvID, "--dono", "coord-189", "--geracao", ger, "--pane", "w1:p31", "--status", "exec", "--papel", "implementacao", "--rodada", "2")
	h.promptTimeout = true
	rInc := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "2", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-inc-2")
	if rInc.code != 15 || !strings.Contains(rInc.out, `"acao": "envio_incerto"`) || !strings.Contains(rInc.out, `"status_central": "incerta"`) {
		t.Fatalf("envio incerto: code=%d out=%s err=%s", rInc.code, rInc.out, rInc.err)
	}
	h.promptTimeout = false

	// Nova tentativa na rodada 2 bloqueada por reconciliacao_pendente (exit 13)
	rRec := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "2", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-inc-2b")
	if rRec.code != 13 || !strings.Contains(rRec.out, `"acao": "reconciliacao_pendente"`) {
		t.Fatalf("reconciliacao_pendente: code=%d out=%s", rRec.code, rRec.out)
	}

	// 8. Pane divergente -> exit 14 sem enviar prompt
	h.pane = "w1:p99"
	rDiv := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "3", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-div-3")
	if rDiv.code != 14 || !strings.Contains(rDiv.out, `"impedimento": "pane_divergente_herdr"`) {
		t.Fatalf("pane divergente: code=%d out=%s", rDiv.code, rDiv.out)
	}
	h.pane = "w1:p31"

	// 9. Transporte sem garantia de sessão sem --despacho -> exit 14 erro_intervencao
	ok(t, env, "reserva", "renovar", resvID, "--dono", "coord-189", "--geracao", ger, "--pane", "w1:p31", "--status", "exec", "--papel", "implementacao", "--rodada", "3")
	h.semGarantiaSessao = true
	rSemGar := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "3", "--sha", sha, "--reserva", resvID, "--geracao", ger, "--pane", "w1:p31", "--chave", "k-semgar-3")
	if rSemGar.code != 14 || !strings.Contains(rSemGar.out, `"acao": "erro_intervencao"`) {
		t.Fatalf("sem garantia sem despacho: code=%d out=%s", rSemGar.code, rSemGar.out)
	}
	h.semGarantiaSessao = false

	// 10. Pendência aberta na Central real -> exit 12 (espera_decisao)
	ok(t, env, "pend", "add", "orq/189", "--tipo", "decisao", "Confirmar prosseguimento")
	rPend := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "3", "--sha", sha, "--pane", "w1:p31", "--chave", "k-pend-3")
	if rPend.code != 12 || !strings.Contains(rPend.out, `"estado": "espera_decisao"`) {
		t.Fatalf("pendência aberta: code=%d out=%s err=%s", rPend.code, rPend.out, rPend.err)
	}

	// 11. Entrega válida na rodada 3 -> exit 0 (liberar_revisao) e confirma na Central
	if err := os.WriteFile(rel, []byte("# Relatório R3\nRodada: 3\nSHA: "+sha+"\nEvidências: go test -race ./... verde\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rEnt := rodarComHerdr(t, env, h, "us", "retomar", "orq/189", "--agente", "exec1", "--relatorio", rel, "--rodada", "3", "--sha", sha, "--chave", "k-ent-3")
	if rEnt.code != 0 || !strings.Contains(rEnt.out, `"acao": "liberar_revisao"`) {
		t.Fatalf("entrega válida: code=%d out=%s err=%s", rEnt.code, rEnt.out, rEnt.err)
	}

	// Conferir que as tentativas foram persistidas na Central real
	lstOut := ok(t, env, "us", "retomada", "listar", "orq/189")
	var lista []struct {
		Chave  string `json:"chave"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(lstOut), &lista); err != nil {
		t.Fatalf("listar retomadas: %v (%s)", err, lstOut)
	}
	achouEnviada, achouIncerta := false, false
	for _, it := range lista {
		if it.Chave == "k-ret-1" && it.Status == "enviada" {
			achouEnviada = true
		}
		if it.Chave == "k-inc-2" && it.Status == "incerta" {
			achouIncerta = true
		}
	}
	if !achouEnviada || !achouIncerta {
		t.Fatalf("esperava k-ret-1=enviada e k-inc-2=incerta na Central real, veio %+v", lista)
	}
}
