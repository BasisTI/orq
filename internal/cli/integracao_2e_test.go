package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/enriquecer"
)

func escreverContratoTemp(t *testing.T, dir, nome string, c central.ContratoDespacho) string {
	t.Helper()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatalf("Marshal contrato: %v", err)
	}
	p := filepath.Join(dir, nome)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("WriteFile contrato: %v", err)
	}
	return p
}

func erroCLI(t *testing.T, res resultado) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(res.err), &env); err != nil {
		t.Fatalf("esperava JSON de erro, veio code=%d stderr=%q", res.code, res.err)
	}
	return env.Error.Code
}

func TestIntegracao2EPontaAPonta(t *testing.T) {
	ctx := context.Background()
	env := ambiente(t)
	dir := t.TempDir()

	// Registrar dois coordenadores no mesmo ambiente isolado.
	ok(t, env, "coord", "registrar", "coord-a", "--projeto", "orq", "--pane", "w1:pa")
	ok(t, env, "coord", "registrar", "coord-b", "--projeto", "orq", "--pane", "w1:pb")

	// 0. Criar onda de linha de base (simulando dezembro) para comparação final pelo mesmo recorte.
	var ondaBase central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "onda", "criar", "base-dez", "--nome", "base-dez", "--ate", "mr-pronta", "--us", "90")), &ondaBase); err != nil {
		t.Fatalf("onda base: %v", err)
	}
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "elegivel", "--chave", "b90-e", "--origem", "2026-12-02T10:00:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "despacho", "--chave", "b90-d", "--rodada", "1", "--origem", "2026-12-02T10:02:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "bloqueio", "--chave", "b90-ci1", "--referencia", "ci-90", "--causa", "ci", "--origem", "2026-12-02T10:02:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "retomada", "--chave", "b90-ci2", "--referencia", "ci-90", "--origem", "2026-12-02T10:05:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "revisao_inicio", "--chave", "b90-ri", "--rodada", "1", "--origem", "2026-12-02T10:05:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "revisao_fim", "--chave", "b90-rf", "--rodada", "1", "--origem", "2026-12-02T10:07:00Z")
	ok(t, env, "--coord", "coord-a", "onda", "encerrar", fmt.Sprint(ondaBase.ID))

	// 1. Criar onda principal: duas US independentes (1, 2) e uma dependente (3 depende de 1).
	var ondaAtual central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "onda", "criar", "onda-2e", "--nome", "onda-2e", "--ate", "mr-pronta", "--us", "1,2,3", "--depende", "3:1")), &ondaAtual); err != nil {
		t.Fatalf("onda atual: %v", err)
	}
	ondaIDStr := fmt.Sprint(ondaAtual.ID)

	// Confirmar que US 3 (dependente de 1) não pode ser reservada antes de US 1 concluir.
	resDep := rodar(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "3", "--classe", "executor", "--chave", "k-us3-cedo")
	if resDep.code == 0 {
		t.Fatalf("US 3 dependente não deveria ser reservada enquanto US 1 está em wait")
	}

	// 2. Validar contrato de despacho da US 1 contra a Central (API v10 + autorização da onda).
	const (
		sha1  = "1111111111111111111111111111111111111111"
		sha2  = "2222222222222222222222222222222222222222"
		mrURL = "https://gitlab.example/basis/orq/-/merge_requests/144"
	)
	contratoUS1 := central.ContratoDespacho{
		VersaoContrato: "1.0",
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:abc123",
		Status:         "selecionado",
		Onda:           ondaIDStr,
		Projeto:        "orq",
		US:             "TG-1",
		Papel:          "implementacao",
		Rodada:         1,
		SHA:            sha1,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:       "mr-pronta",
			ModoAutonomo: true,
		},
		Escolhido: &central.ModeloContrato{
			Alias:   "implementacao-padrao",
			Harness: "agy",
			Modelo:  "gemini-4-neon-medium",
			Familia: "gemini",
		},
	}
	pContrato1 := escreverContratoTemp(t, dir, "contrato-us1.json", contratoUS1)
	ok(t, env, "--coord", "coord-a", "despacho", "validar", "--contrato", pContrato1, "--onda", ondaIDStr, "--us", "orq/1", "--papel", "implementacao", "--rodada", "1", "--conferir-central")

	// 3. Dois coordenadores tentam reservar a mesma US 1 em paralelo: exatamente um vence!
	var (
		wg          sync.WaitGroup
		muRes       sync.Mutex
		vencedores  []central.Reserva
		conflitos   int
		vencedorCrd string
	)
	for _, par := range []struct {
		coord, chave, wt string
	}{
		{"coord-a", "k-us1-a", filepath.Join(dir, "wt-1a")},
		{"coord-b", "k-us1-b", filepath.Join(dir, "wt-1b")},
	} {
		wg.Add(1)
		go func(coordNome, chave, wt string) {
			defer wg.Done()
			r := rodar(t, env, "--coord", coordNome, "reserva", "criar", ondaIDStr, "--us", "1", "--classe", "executor", "--papel", "implementacao", "--chave", chave, "--worktree", wt)
			muRes.Lock()
			defer muRes.Unlock()
			if r.code == 0 {
				var res central.Reserva
				if err := json.Unmarshal([]byte(r.out), &res); err != nil {
					t.Errorf("unmarshal reserva %s: %v", coordNome, err)
					return
				}
				vencedores = append(vencedores, res)
				vencedorCrd = coordNome
			} else {
				conflitos++
			}
		}(par.coord, par.chave, par.wt)
	}
	wg.Wait()
	if len(vencedores) != 1 || conflitos != 1 {
		t.Fatalf("disputa entre 2 coordenadores: vencedores=%d conflitos=%d (esperado 1 e 1)", len(vencedores), conflitos)
	}
	resUS1 := vencedores[0]

	// Conferir identidade e modelo real (rejeita modelo divergente, aceita o contratado).
	if code := erroCLI(t, rodar(t, env, "despacho", "conferir", "--contrato", pContrato1, "--harness", "agy", "--modelo", "claude-sonnet-4", "--pane", "w1:p10")); code != "divergencia_modelo" {
		t.Fatalf("esperava divergencia_modelo para modelo diferente, veio %q", code)
	}
	ok(t, env, "despacho", "conferir", "--contrato", pContrato1, "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--pane", "w1:p10")

	// Vincular pane e transitar status da US 1 atomicamente.
	ok(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--pane", "w1:p10", "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "elegivel", "--chave", "u1-e", "--origem", "2026-12-14T10:00:00Z")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "despacho", "--chave", "u1-d1", "--rodada", "1", "--papel", "implementacao", "--modelo", "gemini-4-neon-medium", "--origem", "2026-12-14T10:00:30Z")

	// 4. US 2 independente em paralelo + troca por cota com fencing.
	var resUS2 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "2", "--classe", "executor", "--papel", "implementacao", "--chave", "k-us2-g1", "--worktree", filepath.Join(dir, "wt-2"))), &resUS2); err != nil {
		t.Fatalf("reserva US 2 g1: %v", err)
	}
	ok(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--pane", "w1:p20", "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "elegivel", "--chave", "u2-e", "--origem", "2026-12-14T10:00:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "despacho", "--chave", "u2-d1", "--rodada", "1", "--modelo", "gemini-4-neon-medium", "--origem", "2026-12-14T10:00:40Z")

	// Simula esgotamento de cota na US 2: registra bloqueio por cota, libera vaga geração 1,
	// valida novo contrato substituto (claude-sonnet-4), cria reserva geração 2 e testa fencing da geração 1.
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "bloqueio", "--chave", "u2-cota-b", "--referencia", "cota-1", "--causa", "cota", "--origem", "2026-12-14T10:01:00Z")
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--motivo", "troca_por_cota", "--pane", "w1:p20", "--pane-status", "done")

	contratoUS2Sub := contratoUS1
	contratoUS2Sub.US = "TG-2"
	contratoUS2Sub.Escolhido = &central.ModeloContrato{
		Alias:   "implementacao-fallback",
		Harness: "claude",
		Modelo:  "claude-sonnet-4",
		Familia: "claude",
	}
	pContrato2Sub := escreverContratoTemp(t, dir, "contrato-us2-cota.json", contratoUS2Sub)
	ok(t, env, "--coord", "coord-a", "despacho", "validar", "--contrato", pContrato2Sub, "--onda", ondaIDStr, "--us", "orq/2", "--conferir-central")
	ok(t, env, "despacho", "conferir", "--contrato", pContrato2Sub, "--harness", "claude", "--modelo", "claude-sonnet-4", "--pane", "w1:p21")

	var resUS2g2 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "2", "--classe", "executor", "--papel", "implementacao", "--chave", "k-us2-g2", "--geracao-esperada", fmt.Sprint(resUS2.Geracao), "--worktree", filepath.Join(dir, "wt-2"))), &resUS2g2); err != nil {
		t.Fatalf("reserva US 2 g2: %v", err)
	}
	if resUS2g2.Geracao <= resUS2.Geracao {
		t.Fatalf("esperava geração crescente na troca por cota: g1=%d g2=%d", resUS2.Geracao, resUS2g2.Geracao)
	}
	// Fencing: geração antiga não pode mais renovar a reserva.
	if resStale := rodar(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--pane", "w1:p20"); resStale.code == 0 {
		t.Fatalf("geração antiga deveria ser recusada pelo fencing")
	}
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "retomada", "--chave", "u2-cota-r", "--referencia", "cota-1", "--modelo", "claude-sonnet-4", "--origem", "2026-12-14T10:01:30Z")
	ok(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2g2.Geracao), "--pane", "w1:p21", "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2g2.Geracao), "--motivo", "entrega_pronta", "--pane", "w1:p21", "--pane-status", "done")

	// 5. Falha de CI na US 1 seguida de retry, reinício do observador e troca de SHA.
	ok(t, env, "--coord", vencedorCrd, "mr", "adicionar", "1", mrURL)
	ok(t, env, "--coord", vencedorCrd, "ci", "assinar", mrURL, "--us", "orq/1", "--assinante", vencedorCrd, "--pane", "w1:pa")

	var (
		ciMu        sync.Mutex
		curSHA      = sha1
		curPipeID   = 500
		curPipeStat = "running"
		curPipeIni  = "2026-12-14T10:01:00Z"
		curPipeFim  = ""
		curJobsJSON = `[{"id":701,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false,"web_url":"https://gitlab.example/basis/orq/-/jobs/701","started_at":"2026-12-14T10:01:10Z","finished_at":"2026-12-14T10:01:40Z"}]`
	)
	forja := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ciMu.Lock()
		sha, pid, pstat, pini, pfim, jobs := curSHA, curPipeID, curPipeStat, curPipeIni, curPipeFim, curJobsJSON
		ciMu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/merge_requests/144"):
			fimCampo := ""
			if pfim != "" {
				fimCampo = fmt.Sprintf(`,"finished_at":"%s"`, pfim)
			}
			fmt.Fprintf(w, `{"iid":144,"project_id":99,"references":{"full":"basis/orq!144"},"sha":"%s","web_url":"%s","head_pipeline":{"id":%d,"sha":"%s","status":"%s","source":"merge_request_event","web_url":"https://gitlab.example/basis/orq/-/pipelines/%d","created_at":"%s","started_at":"%s"%s}}`,
				sha, mrURL, pid, sha, pstat, pid, pini, pini, fimCampo)
		case strings.Contains(r.URL.Path, fmt.Sprintf("/pipelines/%d/jobs", pid)):
			_, _ = w.Write([]byte(jobs))
		case strings.Contains(r.URL.Path, "/jobs/802/trace"):
			_, _ = w.Write([]byte("INFO: ANALYSIS SUCCESSFUL, you can find the results\nQuality Gate status: PASSED\nJob succeeded\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(forja.Close)

	cliAPI, err := credencial.Cliente(func(k string) string { return env[k] }, env[api.VarServidor], api.Opcoes{})
	if err != nil {
		t.Fatalf("credencial.Cliente: %v", err)
	}
	t.Cleanup(func() { _ = cliAPI.Close() })

	var entregasMu sync.Mutex
	var entregas []central.AvisoCI
	entregar := func(_ context.Context, av central.AvisoCI) error {
		entregasMu.Lock()
		defer entregasMu.Unlock()
		entregas = append(entregas, av)
		return nil
	}

	agoraCI := time.Date(2026, 12, 14, 10, 2, 0, 0, time.UTC)
	obs1 := &enriquecer.ObservadorCI{
		St:       cliAPI,
		Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: forja.URL, Client: forja.Client()},
		Entregar: entregar,
		Now:      func() time.Time { return agoraCI },
	}
	// 5a. Primeira falha no sha1 -> 1 aviso antecipado entregue.
	if err := obs1.Ciclo(ctx); err != nil {
		t.Fatalf("ObservadorCI ciclo 1 (falha sha1): %v", err)
	}
	if len(entregas) != 1 || entregas[0].Sinal.Tentativa != 1 || entregas[0].Sinal.Job != "unit" {
		t.Fatalf("esperava 1 aviso de falha (t1), veio %+v", entregas)
	}

	// 5b. Retry no mesmo sha1 (job 702 falha também) -> tentativa 2 entregue.
	ciMu.Lock()
	curJobsJSON = `[{"id":701,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":true,"web_url":"https://gitlab.example/basis/orq/-/jobs/701","started_at":"2026-12-14T10:01:10Z","finished_at":"2026-12-14T10:01:40Z"},{"id":702,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false,"web_url":"https://gitlab.example/basis/orq/-/jobs/702","started_at":"2026-12-14T10:02:00Z","finished_at":"2026-12-14T10:02:30Z"}]`
	ciMu.Unlock()
	agoraCI = agoraCI.Add(40 * time.Second)
	if err := obs1.Ciclo(ctx); err != nil {
		t.Fatalf("ObservadorCI ciclo 2 (retry sha1): %v", err)
	}
	if len(entregas) != 2 || entregas[1].Sinal.Tentativa != 2 || entregas[1].Sinal.JobID != 702 {
		t.Fatalf("esperava 2o aviso após retry (t2), veio %+v", entregas)
	}

	// 5c. Reinício do observador: nova instância limpa NÃO reenvia avisos já entregues.
	obsReiniciado := &enriquecer.ObservadorCI{
		St:       cliAPI,
		Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: forja.URL, Client: forja.Client()},
		Entregar: entregar,
		Now:      func() time.Time { return agoraCI.Add(15 * time.Second) },
	}
	if err := obsReiniciado.Ciclo(ctx); err != nil {
		t.Fatalf("ObservadorCI pós-reinício: %v", err)
	}
	if len(entregas) != 2 {
		t.Fatalf("reinício duplicou avisos: entregas=%d (esperado 2)", len(entregas))
	}

	// 5d. Troca de SHA (sha1 -> sha2) com pipeline verde aceita.
	ciMu.Lock()
	curSHA = sha2
	curPipeID = 501
	curPipeStat = "success"
	curPipeIni = "2026-12-14T10:03:00Z"
	curPipeFim = "2026-12-14T10:04:30Z"
	curJobsJSON = `[{"id":801,"name":"unit","status":"success","allow_failure":false,"retried":false,"web_url":"https://gitlab.example/basis/orq/-/jobs/801","started_at":"2026-12-14T10:03:10Z","finished_at":"2026-12-14T10:04:00Z"},{"id":802,"name":"check-quality","status":"success","allow_failure":false,"retried":false,"web_url":"https://gitlab.example/basis/orq/-/jobs/802","started_at":"2026-12-14T10:04:00Z","finished_at":"2026-12-14T10:04:30Z"}]`
	ciMu.Unlock()
	agoraCI = time.Date(2026, 12, 14, 10, 4, 35, 0, time.UTC)
	if err := obsReiniciado.Ciclo(ctx); err != nil {
		t.Fatalf("ObservadorCI ciclo sha2: %v", err)
	}
	var ciMet central.RelatorioMetricasCI
	if err := json.Unmarshal([]byte(ok(t, env, "ci", "metricas", "--projeto", "basis/orq")), &ciMet); err != nil {
		t.Fatalf("ci metricas: %v", err)
	}
	if ciMet.Resumo.Aceitas != 1 || ciMet.Resumo.TotalSinais != 2 {
		t.Fatalf("esperava 1 observação aceita (sha2) e 2 sinais (sha1 t1+t2), veio %+v", ciMet.Resumo)
	}

	// 6. Revisão independente + preservação de decisão humana + liberação de vaga.
	famExec := "gemini"
	contratoRevInvalido := contratoUS1
	contratoRevInvalido.Papel = "revisao"
	contratoRevInvalido.SHA = sha2
	contratoRevInvalido.ExecutorFamilia = &famExec
	pRevInvalido := escreverContratoTemp(t, dir, "contrato-rev-invalido.json", contratoRevInvalido)
	if code := erroCLI(t, rodar(t, env, "despacho", "validar", "--contrato", pRevInvalido)); code != "violacao_separacao_familias" {
		t.Fatalf("revisão na mesma família deveria ser bloqueada, veio %q", code)
	}

	contratoRevValido := contratoRevInvalido
	contratoRevValido.Escolhido = &central.ModeloContrato{
		Alias:   "revisor-padrao",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Familia: "gpt",
	}
	pRevValido := escreverContratoTemp(t, dir, "contrato-rev-valido.json", contratoRevValido)
	ok(t, env, "despacho", "validar", "--contrato", pRevValido, "--papel", "revisao", "--sha", sha2)
	ok(t, env, "despacho", "conferir", "--contrato", pRevValido, "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--pane", "w1:p30")

	// Registrar R1 devolvida por CI e R2 aprovada com 0 achados no sha2.
	ok(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "devolvida", "--sha", sha1, "--modelo", "gpt-6.3-astra-medium", "--causa-retorno", "ci", "--achados", "bloqueante=1,serio=0,menor=0")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "revisao_inicio", "--chave", "u1-ri2", "--rodada", "2", "--origem", "2026-12-14T10:05:00Z")
	ok(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--resultado", "aprovada", "--sha", sha2, "--modelo", "gpt-6.3-astra-medium", "--achados", "0")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "revisao_fim", "--chave", "u1-rf2", "--rodada", "2", "--origem", "2026-12-14T10:06:00Z")

	// Preservação de decisão humana: abre pendência, registra bloqueio -> resposta humana -> retomada.
	var pend central.Pendencia
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", vencedorCrd, "pend", "add", "1", "--tipo", "decisao", "Confirmar escopo de merge")), &pend); err != nil {
		t.Fatalf("pend add: %v", err)
	}
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "bloqueio", "--chave", "u1-p1-b", "--referencia", pend.ID, "--causa", "pendencia_humana", "--origem", "2026-12-14T10:06:00Z")
	ok(t, env, "--coord", vencedorCrd, "pend", "responder", pend.ID, "Aprovado para seguir até mr-pronta")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "resposta", "--chave", "u1-p1-resp", "--referencia", pend.ID, "--origem", "2026-12-14T10:06:30Z")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "retomada", "--chave", "u1-p1-ret", "--referencia", pend.ID, "--origem", "2026-12-14T10:06:45Z")

	// Liberar vaga da US 1 e concluir -> US 3 (dependente) torna-se elegível!
	ok(t, env, "--coord", vencedorCrd, "reserva", "liberar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--motivo", "concluida", "--pane", "w1:p10", "--pane-status", "done")
	ok(t, env, "--coord", vencedorCrd, "us", "status", "1", "done")

	var resUS3 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--classe", "executor", "--chave", "k-us3-auto")), &resUS3); err != nil {
		t.Fatalf("reserva automática US 3 após conclusão da US 1: %v", err)
	}
	if resUS3.ChaveUS != "orq/3" {
		t.Fatalf("esperava seleção atômica da US dependente orq/3 após US 1 done, veio %q", resUS3.ChaveUS)
	}
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS3.ID), "--geracao", fmt.Sprint(resUS3.Geracao), "--motivo", "fim_teste")

	// 7. Consultar métricas 2E e comparar com a onda de linha de base pelo mesmo recorte.
	var compOut struct {
		Atual      central.RelatorioMetricas  `json:"atual"`
		Base       central.RelatorioMetricas  `json:"base"`
		Comparacao central.ComparacaoMetricas `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(ok(t, env, "metricas", "--onda", ondaIDStr, "--comparar-onda", fmt.Sprint(ondaBase.ID))), &compOut); err != nil {
		t.Fatalf("metricas --comparar-onda: %v", err)
	}
	if compOut.Atual.Resumo.TempoAteDespacho.P50S == nil || *compOut.Atual.Resumo.TempoAteDespacho.P50S != 30 {
		t.Fatalf("esperava P50 despacho=30s na onda atual, veio %+v", compOut.Atual.Resumo.TempoAteDespacho)
	}
	if compOut.Atual.Resumo.EsperaCI.P50S == nil || *compOut.Atual.Resumo.EsperaCI.P50S != 90 {
		t.Fatalf("esperava P50 espera_ci=90s (10:03:00->10:04:30 do sha2), veio %+v", compOut.Atual.Resumo.EsperaCI)
	}
	if compOut.Atual.Resumo.Revisao.P50S == nil || *compOut.Atual.Resumo.Revisao.P50S != 60 {
		t.Fatalf("esperava P50 revisao=60s, veio %+v", compOut.Atual.Resumo.Revisao)
	}
	if compOut.Atual.Resumo.CausasRetorno["ci"] != 1 {
		t.Fatalf("esperava causa_retorno ci=1, veio %+v", compOut.Atual.Resumo.CausasRetorno)
	}
	if compOut.Comparacao.TempoAteDespacho.DeltaP50 == nil || *compOut.Comparacao.TempoAteDespacho.DeltaP50 != -90 {
		t.Fatalf("esperava delta P50 despacho=-90s (30s vs 120s), veio %+v", compOut.Comparacao.TempoAteDespacho)
	}
	if compOut.Comparacao.EsperaCI.DeltaP50 == nil || *compOut.Comparacao.EsperaCI.DeltaP50 != -90 {
		t.Fatalf("esperava delta P50 espera_ci=-90s (90s vs 180s), veio %+v", compOut.Comparacao.EsperaCI)
	}
	// Saída em texto também deve renderizar sem erro e citar P50/P90 e lacunas.
	txtComp := ok(t, env, "--output", "text", "metricas", "--onda", ondaIDStr, "--comparar-onda", fmt.Sprint(ondaBase.ID))
	if !strings.Contains(txtComp, "P50=") || !strings.Contains(txtComp, "espera_ci") || !strings.Contains(txtComp, "lacunas_atual") {
		t.Fatalf("saída texto da comparação inesperada:\n%s", txtComp)
	}
}
