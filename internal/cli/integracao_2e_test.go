package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
	herdr := novoHerdrGrade(t)
	env := herdr.env
	herdrBin := env["ORQ_HERDR_BIN"]
	dir := t.TempDir()

	// Registrar dois coordenadores no mesmo ambiente isolado.
	ok(t, env, "coord", "registrar", "coord-a", "--projeto", "orq", "--pane", "w1:pa")
	ok(t, env, "coord", "registrar", "coord-b", "--projeto", "orq", "--pane", "w1:pb")

	// 0. Onda de referência sintética (mesmo limite mr-pronta) + onda de limite distinto (merge)
	// para validar o cálculo de comparação e a rejeição de limites incompatíveis.
	var ondaBase central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "onda", "criar", "base-sintetica", "--nome", "base-sintetica", "--ate", "mr-pronta", "--us", "90")), &ondaBase); err != nil {
		t.Fatalf("onda base: %v", err)
	}
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "elegivel", "--chave", "b90-e", "--origem", "2026-12-02T10:00:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "despacho", "--chave", "b90-d", "--rodada", "1", "--origem", "2026-12-02T10:02:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "relatorio_disponivel", "--chave", "b90-rel", "--rodada", "1", "--origem", "2026-12-02T10:03:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "bloqueio", "--chave", "b90-ci1", "--referencia", "ci-90", "--causa", "ci", "--origem", "2026-12-02T10:02:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "retomada", "--chave", "b90-ci2", "--referencia", "ci-90", "--origem", "2026-12-02T10:05:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "revisao_inicio", "--chave", "b90-ri", "--rodada", "1", "--origem", "2026-12-02T10:05:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "90", "revisao_fim", "--chave", "b90-rf", "--rodada", "1", "--origem", "2026-12-02T10:07:00Z")
	ok(t, env, "--coord", "coord-a", "us", "revisao", "90", "--rodada", "1", "--resultado", "aprovada", "--modelo", "gpt-6.3-astra-medium", "--achados", "0")
	ok(t, env, "--coord", "coord-a", "us", "status", "90", "done")
	ok(t, env, "--coord", "coord-a", "onda", "encerrar", fmt.Sprint(ondaBase.ID))

	var ondaMerge central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "onda", "criar", "base-merge", "--nome", "base-merge", "--ate", "merge", "--us", "91")), &ondaMerge); err != nil {
		t.Fatalf("onda merge: %v", err)
	}
	ok(t, env, "--coord", "coord-a", "onda", "encerrar", fmt.Sprint(ondaMerge.ID))

	// 1. Criar onda principal: duas US independentes (1, 2) e uma dependente (3 depende de 1).
	var ondaAtual central.Onda
	// A série explícita cobre também os inícios reais das renovações.
	// A união dos intervalos não deve contar esses segundos em dobro.
	baseUS1 := time.Now().UTC().Truncate(time.Second)
	origemUS1 := func(seg int) string {
		return baseUS1.Add(time.Duration(seg) * time.Second).Format(time.RFC3339)
	}
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "onda", "criar", "onda-2e", "--nome", "onda-2e", "--ate", "mr-pronta", "--us", "1,2,3", "--depende", "3:1")), &ondaAtual); err != nil {
		t.Fatalf("onda atual: %v", err)
	}
	ondaIDStr := fmt.Sprint(ondaAtual.ID)

	// Confirmar que US 3 (dependente de 1) não pode ser reservada antes de US 1 concluir.
	if resDep := rodar(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "3", "--classe", "executor", "--chave", "k-us3-cedo"); resDep.code == 0 {
		t.Fatalf("US 3 dependente não deveria ser reservada enquanto US 1 está em wait")
	}

	const (
		sha1  = "1111111111111111111111111111111111111111"
		sha2  = "2222222222222222222222222222222222222222"
		mrURL = "https://gitlab.example/basis/orq/-/merge_requests/144"
	)

	// 2. Validar contrato da US 1 antes do despacho e disputar reserva entre 2 coordenadores.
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
			Esforco: "medium",
			Familia: "gemini",
		},
	}
	pContrato1 := escreverContratoTemp(t, dir, "contrato-us1.json", contratoUS1)
	ok(t, env, "--coord", "coord-a", "despacho", "validar", "--contrato", pContrato1, "--onda", ondaIDStr, "--us", "orq/1", "--papel", "implementacao", "--rodada", "1", "--sha", sha1, "--conferir-central")

	// Dois coordenadores tentam reservar a mesma US 1 em paralelo: exatamente 1 vence,
	// o perdedor recebe exatamente us_ja_reservada, e apenas 1 pane é efetivamente lançado no Herdr falso!
	panesAntes := len(herdr.estado().Panes)
	var (
		wg          sync.WaitGroup
		muRes       sync.Mutex
		vencedores  []central.Reserva
		codigosPerd []string
		vencedorCrd string
		paneLancado string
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
				// Só quem venceu a reserva lança um pane real no Herdr falso!
				outSplit, err := exec.Command(herdrBin, "pane", "split", "w1:p1", "--direction", "right").CombinedOutput()
				if err != nil {
					t.Errorf("herdr pane split falhou: %v: %s", err, string(outSplit))
					return
				}
				var splitRes struct {
					Result struct {
						Pane struct {
							PaneID string `json:"pane_id"`
						} `json:"pane"`
					} `json:"result"`
				}
				if err := json.Unmarshal(outSplit, &splitRes); err != nil || splitRes.Result.Pane.PaneID == "" {
					t.Errorf("decode pane split: %v out=%s", err, string(outSplit))
					return
				}
				paneLancado = splitRes.Result.Pane.PaneID
				if outRun, err := exec.Command(herdrBin, "pane", "run", paneLancado, "--", "agy").CombinedOutput(); err != nil {
					t.Errorf("herdr pane run falhou: %v: %s", err, string(outRun))
					return
				}
				vencedores = append(vencedores, res)
				vencedorCrd = coordNome
			} else {
				codigosPerd = append(codigosPerd, erroCLI(t, r))
			}
		}(par.coord, par.chave, par.wt)
	}
	wg.Wait()
	panesCriadosNoHerdr := len(herdr.estado().Panes) - panesAntes
	splitsLogados, runsLogados := 0, 0
	for _, linha := range herdr.log() {
		if strings.HasPrefix(linha, "pane|split|") {
			splitsLogados++
		}
		if strings.HasPrefix(linha, "pane|run|") {
			runsLogados++
		}
	}
	if len(vencedores) != 1 || len(codigosPerd) != 1 || codigosPerd[0] != central.CodigoUSJaReservada || panesCriadosNoHerdr != 1 || splitsLogados != 1 || runsLogados != 1 || paneLancado == "" {
		t.Fatalf("disputa entre 2 coordenadores: vencedores=%d perdedores=%v panesCriados=%d splitsLogados=%d runsLogados=%d pane=%q (esperado 1, [%s], 1, 1, 1)",
			len(vencedores), codigosPerd, panesCriadosNoHerdr, splitsLogados, runsLogados, paneLancado, central.CodigoUSJaReservada)
	}
	resUS1 := vencedores[0]

	// Vincular o contrato à reserva da US 1 na Central.
	ok(t, env, "--coord", vencedorCrd, "despacho", "validar", "--contrato", pContrato1, "--reserva", fmt.Sprint(resUS1.ID), "--sha", sha1)

	// Sem conferência de modelo ainda -> renovar com status exec bloqueia (conferencia_pendente)!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--pane", paneLancado, "--status", "exec")); code != "conferencia_pendente" {
		t.Fatalf("esperava conferencia_pendente antes de conferir, veio %q", code)
	}

	// Regressão R2 (troca de contrato na conferência): enviar contrato de Claude para reserva validada
	// para Gemini deve ser recusado com contrato_divergente!
	contratoTrocaClaude := contratoUS1
	contratoTrocaClaude.Escolhido = &central.ModeloContrato{
		Alias:   "implementacao-fallback",
		Harness: "claude",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
		Familia: "claude",
	}
	pTrocaClaude := escreverContratoTemp(t, dir, "contrato-us1-troca.json", contratoTrocaClaude)
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "despacho", "conferir", "--contrato", pTrocaClaude, "--reserva", fmt.Sprint(resUS1.ID), "--harness", "claude", "--modelo", "claude-sonnet-4", "--esforco", "medium", "--pane", paneLancado)); code != "contrato_divergente" {
		t.Fatalf("troca de contrato na conferência deveria falhar com contrato_divergente, veio %q", code)
	}

	// Conferência DIVERGENTE (claude-sonnet-4 no pane contratado para gemini) persiste bloqueio real na Central!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "despacho", "conferir", "--contrato", pContrato1, "--reserva", fmt.Sprint(resUS1.ID), "--harness", "agy", "--modelo", "claude-sonnet-4", "--esforco", "medium", "--pane", paneLancado)); code != "divergencia_modelo" {
		t.Fatalf("esperava divergencia_modelo para modelo diferente, veio %q", code)
	}

	// Regressão R2 (revalidar após divergência): repetir `despacho validar --reserva` JAMAIS limpa a divergência!
	ok(t, env, "--coord", vencedorCrd, "despacho", "validar", "--contrato", pContrato1, "--reserva", fmt.Sprint(resUS1.ID), "--sha", sha1)

	// Regressão Achado #1 (Bloqueante): mesmo após revalidar, TODAS as transições de avanço continuam bloqueadas!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--pane", paneLancado, "--status", "exec")); code != "divergencia_modelo" {
		t.Fatalf("reserva renovar --status exec deveria bloquear após divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "evento", "1", "despacho", "--chave", "u1-d-bloq")); code != "divergencia_modelo" {
		t.Fatalf("us evento despacho deveria bloquear após divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "aprovada", "--achados", "0")); code != "divergencia_modelo" {
		t.Fatalf("us revisao aprovada deveria bloquear após divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done")); code != "divergencia_modelo" {
		t.Fatalf("us status done deveria bloquear após divergência, veio %q", code)
	}

	// Reconciliação: conferência positiva do contrato persistido destrava a US 1!
	ok(t, env, "--coord", vencedorCrd, "despacho", "conferir", "--contrato", pContrato1, "--reserva", fmt.Sprint(resUS1.ID), "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--esforco", "medium", "--pane", paneLancado)

	// Agora a transição atômica passa!
	ok(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--pane", paneLancado, "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "elegivel", "--chave", "u1-e", "--origem", origemUS1(0))
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "despacho", "--chave", "u1-d1", "--rodada", "1", "--papel", "implementacao", "--modelo", "gemini-4-neon-medium", "--origem", origemUS1(30))
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "relatorio_disponivel", "--chave", "u1-rel1", "--rodada", "1", "--papel", "implementacao", "--modelo", "gemini-4-neon-medium", "--origem", origemUS1(120))
	// A entrega sem referência não encerra a tentativa da reserva.
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "relatorio_disponivel", "--chave", "u1-renovacao", "--rodada", "1", "--papel", "implementacao", "--referencia", fmt.Sprintf("res:%d", resUS1.ID), "--origem", origemUS1(120))

	// 3. US 2 independente em paralelo: validada desde o início + troca por cota com fencing.
	contratoUS2 := contratoUS1
	contratoUS2.US = "TG-2"
	pContrato2 := escreverContratoTemp(t, dir, "contrato-us2.json", contratoUS2)
	var resUS2 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "2", "--classe", "executor", "--papel", "implementacao", "--chave", "k-us2-g1", "--worktree", filepath.Join(dir, "wt-2"))), &resUS2); err != nil {
		t.Fatalf("reserva US 2 g1: %v", err)
	}
	ok(t, env, "--coord", "coord-a", "despacho", "validar", "--contrato", pContrato2, "--reserva", fmt.Sprint(resUS2.ID))
	ok(t, env, "--coord", "coord-a", "despacho", "conferir", "--contrato", pContrato2, "--reserva", fmt.Sprint(resUS2.ID), "--harness", "agy", "--modelo", "gemini-4-neon-medium", "--esforco", "medium", "--pane", "w1:p20")
	ok(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--pane", "w1:p20", "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "elegivel", "--chave", "u2-e", "--origem", "2026-12-14T10:00:00Z")
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "despacho", "--chave", "u2-d1", "--rodada", "1", "--modelo", "gemini-4-neon-medium", "--origem", "2026-12-14T10:00:40Z")

	// Esgotamento de cota na US 2: bloqueio por cota, libera vaga geração 1, novo contrato substituto,
	// nova reserva geração 2, fencing na geração 1 e conferência do novo modelo.
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "bloqueio", "--chave", "u2-cota-b", "--referencia", "cota-1", "--causa", "cota", "--origem", "2026-12-14T10:01:00Z")
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--motivo", "troca_por_cota", "--pane", "w1:p20", "--pane-status", "done")

	contratoUS2Sub := contratoUS2
	contratoUS2Sub.Escolhido = &central.ModeloContrato{
		Alias:   "implementacao-fallback",
		Harness: "claude",
		Modelo:  "claude-sonnet-4",
		Esforco: "medium",
		Familia: "claude",
	}
	pContrato2Sub := escreverContratoTemp(t, dir, "contrato-us2-cota.json", contratoUS2Sub)

	var resUS2g2 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--us", "2", "--classe", "executor", "--papel", "implementacao", "--chave", "k-us2-g2", "--geracao-esperada", fmt.Sprint(resUS2.Geracao), "--worktree", filepath.Join(dir, "wt-2"))), &resUS2g2); err != nil {
		t.Fatalf("reserva US 2 g2: %v", err)
	}
	if resUS2g2.Geracao <= resUS2.Geracao {
		t.Fatalf("esperava geração crescente na troca por cota: g1=%d g2=%d", resUS2.Geracao, resUS2g2.Geracao)
	}
	ok(t, env, "--coord", "coord-a", "despacho", "validar", "--contrato", pContrato2Sub, "--reserva", fmt.Sprint(resUS2g2.ID))
	ok(t, env, "--coord", "coord-a", "despacho", "conferir", "--contrato", pContrato2Sub, "--reserva", fmt.Sprint(resUS2g2.ID), "--harness", "claude", "--modelo", "claude-sonnet-4", "--esforco", "medium", "--pane", "w1:p21")

	// Fencing: geração antiga não pode mais renovar a reserva.
	if resStale := rodar(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2.Geracao), "--pane", "w1:p20"); resStale.code == 0 {
		t.Fatalf("geração antiga deveria ser recusada pelo fencing")
	}
	ok(t, env, "--coord", "coord-a", "us", "evento", "2", "retomada", "--chave", "u2-cota-r", "--referencia", "cota-1", "--modelo", "claude-sonnet-4", "--origem", "2026-12-14T10:01:30Z")
	ok(t, env, "--coord", "coord-a", "reserva", "renovar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2g2.Geracao), "--pane", "w1:p21", "--status", "exec", "--papel", "implementacao", "--rodada", "1")
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS2g2.ID), "--geracao", fmt.Sprint(resUS2g2.Geracao), "--motivo", "entrega_pronta", "--pane", "w1:p21", "--pane-status", "done")
	// US 2 segue propositalmente em andamento (sem done nem aprovação) para comprovar que tempos parciais NÃO entram no P50/P90 de ciclo!

	// 4. Falha de CI na US 1 seguida de retry, reinício do observador e troca de SHA.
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
	// 4a. Primeira falha no sha1 -> 1 aviso antecipado entregue.
	if err := obs1.Ciclo(ctx); err != nil {
		t.Fatalf("ObservadorCI ciclo 1 (falha sha1): %v", err)
	}
	if len(entregas) != 1 || entregas[0].Sinal.Tentativa != 1 || entregas[0].Sinal.Job != "unit" {
		t.Fatalf("esperava 1 aviso de falha (t1), veio %+v", entregas)
	}

	// 4b. Retry no mesmo sha1 (job 702 falha também) -> tentativa 2 entregue.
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

	// 4c. Reinício do observador: nova instância limpa NÃO reenvia avisos já entregues.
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

	// Libera vaga do executor da US 1 antes de abrir a vaga de revisor (transição limpa de vagas!).
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", vencedorCrd, "reserva", "liberar", fmt.Sprint(resUS1.ID), "--geracao", fmt.Sprint(resUS1.Geracao), "--motivo", "pronta_para_revisao", "--pane", paneLancado, "--pane-status", "done")

	// 5a. Revisão R1 no sha1: reserva de revisor própria + contrato R1/sha1 + conferência + devolução por CI.
	famExec := "gemini"
	contratoRevR1 := contratoUS1
	contratoRevR1.Papel = "revisao"
	contratoRevR1.Rodada = 1
	contratoRevR1.SHA = sha1
	contratoRevR1.ExecutorFamilia = &famExec
	contratoRevR1.Escolhido = &central.ModeloContrato{
		Alias:   "revisor-padrao",
		Harness: "codex",
		Modelo:  "gpt-6.3-astra-medium",
		Esforco: "medium",
		Familia: "gpt",
	}
	pRevR1 := escreverContratoTemp(t, dir, "contrato-rev-r1.json", contratoRevR1)

	var resRevR1 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", vencedorCrd, "reserva", "criar", ondaIDStr, "--us", "1", "--classe", "revisor", "--papel", "revisao", "--chave", "k-us1-rev1")), &resRevR1); err != nil {
		t.Fatalf("reserva revisor R1: %v", err)
	}
	ok(t, env, "--coord", vencedorCrd, "despacho", "validar", "--contrato", pRevR1, "--reserva", fmt.Sprint(resRevR1.ID), "--papel", "revisao", "--rodada", "1", "--sha", sha1)
	ok(t, env, "--coord", vencedorCrd, "despacho", "conferir", "--contrato", pRevR1, "--reserva", fmt.Sprint(resRevR1.ID), "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium", "--pane", "w1:p30")
	ok(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--pane", "w1:p30", "--status", "rev", "--papel", "revisao", "--rodada", "1")
	// Regressão R7 (Bloqueante): devolução sob controle 2E sem --reserva/--geracao falha com tentativa_obrigatoria!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "devolvida", "--sha", sha1, "--modelo", "gpt-6.3-astra-medium", "--causa-retorno", "ci", "--achados", "bloqueante=1,serio=0,menor=0")); code != "tentativa_obrigatoria" {
		t.Fatalf("devolução R1 sem --reserva/--geracao deveria falhar com tentativa_obrigatoria, veio %q", code)
	}
	ok(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--reserva", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--pane", "w1:p30", "--resultado", "devolvida", "--sha", sha1, "--modelo", "gpt-6.3-astra-medium", "--causa-retorno", "ci", "--achados", "bloqueante=1,serio=0,menor=0")
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", vencedorCrd, "reserva", "liberar", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--motivo", "devolvida_r1", "--pane", "w1:p30", "--pane-status", "done")

	// 4d. Troca de SHA (sha1 -> sha2) com pipeline verde aceita.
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

	// 5b. Revisão R2 no sha2: rejeita mesma família do executor, aceita família distinta com contrato próprio R2/sha2.
	contratoRevInvalido := contratoRevR1
	contratoRevInvalido.Rodada = 2
	contratoRevInvalido.SHA = sha2
	contratoRevInvalido.Escolhido = contratoUS1.Escolhido
	pRevInvalido := escreverContratoTemp(t, dir, "contrato-rev-invalido.json", contratoRevInvalido)
	if code := erroCLI(t, rodar(t, env, "despacho", "validar", "--contrato", pRevInvalido)); code != "violacao_separacao_familias" {
		t.Fatalf("revisão na mesma família deveria ser bloqueada, veio %q", code)
	}

	contratoRevR2 := contratoRevR1
	contratoRevR2.Rodada = 2
	contratoRevR2.SHA = sha2
	pRevR2 := escreverContratoTemp(t, dir, "contrato-rev-r2.json", contratoRevR2)

	var resRevR2 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", vencedorCrd, "reserva", "criar", ondaIDStr, "--us", "1", "--classe", "revisor", "--papel", "revisao", "--chave", "k-us1-rev2")), &resRevR2); err != nil {
		t.Fatalf("reserva revisor R2: %v", err)
	}
	// Conferência + transição atômica na mesma transação via `reserva renovar --contrato ...` (Desenho A)!
	ok(t, env, "--coord", vencedorCrd, "reserva", "renovar", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--status", "rev", "--papel", "revisao", "--rodada", "2", "--contrato", pRevR2, "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "revisao_inicio", "--chave", "u1-ri2", "--rodada", "2", "--origem", origemUS1(300))
	// Regressão R6-1 (CLI/RPC): --corrigir-historico não pode criar aprovação em rodada ativa sem registro!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--resultado", "aprovada", "--sha", sha1, "--modelo", "gemini-4-neon-medium", "--achados", "0", "--corrigir-historico")); code != "uso" {
		t.Fatalf("--corrigir-historico em R2 ativa sem registro deveria falhar com uso, veio %q", code)
	}
	// Regressão R6-2 (CLI/RPC): aprovação 2E sem --reserva/--geracao falha com tentativa_obrigatoria!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--resultado", "aprovada", "--sha", sha2, "--achados", "0")); code != "tentativa_obrigatoria" {
		t.Fatalf("aprovação R2 sem --reserva/--geracao deveria falhar com tentativa_obrigatoria, veio %q", code)
	}
	// Regressão R6-4 (CLI/RPC): esforço low com modelo herdado na aprovação falha com divergencia_modelo!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--resultado", "aprovada", "--sha", sha2, "--esforco", "low", "--achados", "0")); code != "divergencia_modelo" {
		t.Fatalf("aprovação R2 com modelo herdado e esforço low deveria falhar com divergencia_modelo, veio %q", code)
	}
	// Regressão R2 (aprovação no SHA errado): com contrato R2 conferido no sha2, aprovar R2 no sha1 falha!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--resultado", "aprovada", "--sha", sha1, "--modelo", "gpt-6.3-astra-medium", "--achados", "0")); code != "contrato_divergente" {
		t.Fatalf("aprovação R2 no sha1 com contrato sha2 deveria falhar com contrato_divergente, veio %q", code)
	}
	// Regressão R4-1 (CLI/RPC): tentar alterar pane/modelo via `us status` durante revisão conferida
	// falha com divergencia_modelo e invalida a confirmação até reconferência positiva!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "rev", "--pane", "w1:p30", "--papel", "revisao", "--modelo", "gemini-4-neon-medium")); code != "divergencia_modelo" {
		t.Fatalf("us status com modelo do executor durante revisão conferida deveria falhar com divergencia_modelo, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--resultado", "aprovada", "--sha", sha2, "--achados", "0")); code != "divergencia_modelo" {
		t.Fatalf("aprovação após invalidação por us status deveria falhar com divergencia_modelo, veio %q", code)
	}
	// Reconferência positiva no pane/modelo corretos destrava!
	ok(t, env, "--coord", vencedorCrd, "despacho", "conferir", "--contrato", pRevR2, "--reserva", fmt.Sprint(resRevR2.ID), "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium", "--pane", "w1:p31")

	// Regressão R4-3 + R6-3 (CLI/RPC): resposta tardia tentando aprovar R1/sha1 OU reescrever achados/causa
	// mantendo devolvida na R1 encerrada sem --corrigir-historico falha com tentativa_encerrada!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "aprovada", "--sha", sha1, "--achados", "0")); code != "tentativa_encerrada" {
		t.Fatalf("resposta tardia na R1 encerrada deveria falhar com tentativa_encerrada, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "devolvida", "--sha", sha1, "--achados", "menor=1")); code != "tentativa_encerrada" {
		t.Fatalf("alterar achados e omitir causa mantendo devolvida na R1 encerrada deveria falhar com tentativa_encerrada, veio %q", code)
	}

	// Regressão R7 (Menor 1): repetição histórica integral da R1 COM os identificadores da tentativa
	// produtora (resRevR1) após início da R2 deve ser idempotente (criada=false, atualizada=false)!
	var repHistR1 central.ResultadoRegistroRevisao
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--reserva", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--pane", "w1:p30", "--resultado", "devolvida", "--sha", sha1, "--modelo", "gpt-6.3-astra-medium", "--causa-retorno", "ci", "--achados", "bloqueante=1,serio=0,menor=0")), &repHistR1); err != nil {
		t.Fatalf("repetição histórica identificada da R1 falhou: %v", err)
	}
	if repHistR1.Criada || repHistR1.Atualizada {
		t.Fatalf("repetição histórica identificada da R1 deveria ser idempotente, veio %+v", repHistR1)
	}
	// Regressão R7 (Menor 2): chamada combinada `us status 1 done --rodada 2 --sha ... --achados 0`
	// sem --reserva/--geracao sob controle 2E falha com tentativa_obrigatoria (orientando o uso).
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--sha", sha2, "--achados", "0")); code != "tentativa_obrigatoria" {
		t.Fatalf("chamada combinada us status done sem --reserva/--geracao deveria falhar com tentativa_obrigatoria, veio %q", code)
	}

	// Regressão R8 + R9 (CLI/RPC): entrega combinada obsoleta (resRevR1 com pane antigo w1:p30),
	// entregas sem par completo (apenas pane, apenas reserva, exec combinado sem IDs) e `wait` com
	// identificação obsoleta DEVEM ser recusadas SEM invalidar resRevR2 (w1:p31) nem alterar a US!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--sha", sha2, "--achados", "0", "--reserva", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--pane", "w1:p30")); code != "tentativa_encerrada" {
		t.Fatalf("done combinado com tentativa obsoleta e pane antigo deveria falhar com tentativa_encerrada, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--sha", sha2, "--achados", "0", "--pane", "w1:p30")); code != "tentativa_obrigatoria" {
		t.Fatalf("done combinado apenas com pane antigo deveria falhar com tentativa_obrigatoria sem gravar divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--sha", sha2, "--achados", "0", "--reserva", fmt.Sprint(resRevR2.ID), "--pane", "w1:p30")); code != "tentativa_obrigatoria" {
		t.Fatalf("done combinado apenas com reserva (sem geração) deveria falhar com tentativa_obrigatoria sem gravar divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "exec", "--rodada", "2", "--sha", sha2, "--achados", "bloqueante=1", "--causa-retorno", "ci", "--pane", "w1:p30")); code != "tentativa_obrigatoria" {
		t.Fatalf("exec combinado sem par completo deveria falhar com tentativa_obrigatoria sem gravar divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "wait", "--reserva", fmt.Sprint(resRevR1.ID), "--geracao", fmt.Sprint(resRevR1.Geracao), "--pane", "w1:p30")); code != "tentativa_encerrada" {
		t.Fatalf("wait com identificação obsoleta deveria falhar com tentativa_encerrada sem alterar US, veio %q", code)
	}
	// Regressões R10 (CLI/RPC): ciclo futuro, wait administrativo com pane e escopo contraditório (sha1 + p30)
	// DEVEM ser recusados SEM gravar divergência nem bloquear resRevR2!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--ciclo", "2", "--rodada", "2", "--resultado", "aprovada", "--sha", sha2, "--achados", "0")); code != "contrato_divergente" {
		t.Fatalf("aprovação em ciclo futuro C2 deveria falhar com contrato_divergente, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "wait", "--pane", "w1:p30")); code != "uso" {
		t.Fatalf("wait administrativo com --pane sob controle 2E deveria falhar com uso, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--sha", sha1, "--achados", "0", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p30")); code != "contrato_divergente" {
		t.Fatalf("escopo contraditório (sha1 + p30) deveria falhar com contrato_divergente sem gravar divergência, veio %q", code)
	}
	// Regressões R11 (CLI/RPC): wait identificado com pane divergente, done sem SHA com P30 e
	// devolvida direta com SHA de R1 sob contrato R2 DEVEM falhar sem gravar divergência nem bloquear resRevR2!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "wait", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p30")); code != "uso" {
		t.Fatalf("wait identificado com --pane divergente deveria falhar com uso, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--rodada", "2", "--achados", "0", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p30")); code != "contrato_divergente" {
		t.Fatalf("done combinado sem SHA com pane divergente deveria falhar com contrato_divergente sem gravar divergência, veio %q", code)
	}
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--resultado", "devolvida", "--sha", sha1, "--causa-retorno", "ci", "--achados", "bloqueante=1")); code != "contrato_divergente" {
		t.Fatalf("devolvida direta com sha1 sob contrato R2 deveria falhar com contrato_divergente, veio %q", code)
	}
	// Regressão R8 (Menor 1 CLI/RPC): --corrigir-historico em R1 não pode trocar produtor para resRevR2!
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "1", "--resultado", "devolvida", "--sha", sha1, "--causa-retorno", "ci", "--achados", "menor=1", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--corrigir-historico")); code != "uso" {
		t.Fatalf("--corrigir-historico tentando trocar produtor de R1 por R2 deveria falhar com uso, veio %q", code)
	}

	ok(t, env, "--coord", vencedorCrd, "us", "revisao", "1", "--rodada", "2", "--reserva", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--pane", "w1:p31", "--resultado", "aprovada", "--sha", sha2, "--modelo", "gpt-6.3-astra-medium", "--achados", "0")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "revisao_fim", "--chave", "u1-rf2", "--rodada", "2", "--origem", origemUS1(360))

	// Preservação de decisão humana: abre pendência, registra bloqueio -> resposta humana -> retomada.
	var pend central.Pendencia
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", vencedorCrd, "pend", "add", "1", "--tipo", "decisao", "Confirmar escopo de merge")), &pend); err != nil {
		t.Fatalf("pend add: %v", err)
	}
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "bloqueio", "--chave", "u1-p1-b", "--referencia", pend.ID, "--causa", "pendencia_humana", "--origem", origemUS1(360))
	ok(t, env, "--coord", vencedorCrd, "pend", "responder", pend.ID, "Aprovado para seguir até mr-pronta")
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "resposta", "--chave", "u1-p1-resp", "--referencia", pend.ID, "--origem", origemUS1(390))
	ok(t, env, "--coord", vencedorCrd, "us", "evento", "1", "retomada", "--chave", "u1-p1-ret", "--referencia", pend.ID, "--origem", origemUS1(405))

	// Liberar vaga do revisor R2; done com papel/rodada divergentes falha; done herdando revisão R2 passa!
	time.Sleep(10 * time.Millisecond)
	ok(t, env, "--coord", vencedorCrd, "reserva", "liberar", fmt.Sprint(resRevR2.ID), "--geracao", fmt.Sprint(resRevR2.Geracao), "--motivo", "aprovada_r2", "--pane", "w1:p31", "--pane-status", "done")
	if code := erroCLI(t, rodar(t, env, "--coord", vencedorCrd, "us", "status", "1", "done", "--papel", "implementacao", "--rodada", "1")); code != "contrato_divergente" {
		t.Fatalf("done com papel implementacao e rodada 1 (revisão R2 conferida) deveria falhar com contrato_divergente, veio %q", code)
	}
	ok(t, env, "--coord", vencedorCrd, "us", "status", "1", "done")

	var resUS3 central.Reserva
	if err := json.Unmarshal([]byte(ok(t, env, "--coord", "coord-a", "reserva", "criar", ondaIDStr, "--classe", "executor", "--chave", "k-us3-auto")), &resUS3); err != nil {
		t.Fatalf("reserva automática US 3 após conclusão da US 1: %v", err)
	}
	if resUS3.ChaveUS != "orq/3" {
		t.Fatalf("esperava seleção atômica da US dependente orq/3 após US 1 done, veio %q", resUS3.ChaveUS)
	}
	ok(t, env, "--coord", "coord-a", "reserva", "liberar", fmt.Sprint(resUS3.ID), "--geracao", fmt.Sprint(resUS3.Geracao), "--motivo", "fim_teste")

	// 6. Consultar métricas 2E: US 1 completa entra em Ciclo (n=1, 315s), US 2 parcial e US 3 em fila ficam fora.
	var compOut struct {
		Atual      central.RelatorioMetricas  `json:"atual"`
		Base       central.RelatorioMetricas  `json:"base"`
		Comparacao central.ComparacaoMetricas `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(ok(t, env, "metricas", "--onda", ondaIDStr, "--comparar-onda", fmt.Sprint(ondaBase.ID))), &compOut); err != nil {
		t.Fatalf("metricas --comparar-onda: %v", err)
	}
	if !compOut.Comparacao.RecorteCompativel {
		t.Fatalf("ondas com mesmo limite mr-pronta deveriam ser compatíveis: %+v", compOut.Comparacao)
	}
	if compOut.Atual.Resumo.Ciclo.Amostras != 1 || *compOut.Atual.Resumo.Ciclo.P50S != 315 {
		t.Fatalf("apenas US 1 completa com pares fechados deveria entrar nos percentis de ciclo (n=1, 315s), veio %+v", compOut.Atual.Resumo.Ciclo)
	}
	if compOut.Atual.Resumo.Lacunas.CiclosIncompletos != 2 {
		t.Fatalf("US 2 parcial e US 3 em fila deveriam constar em lacunas.ciclos_incompletos=2, veio %+v", compOut.Atual.Resumo.Lacunas)
	}
	if compOut.Atual.Resumo.EsperaCI.P50S == nil || *compOut.Atual.Resumo.EsperaCI.P50S != 90 {
		t.Fatalf("esperava P50 espera_ci=90s (10:03:00->10:04:30 do sha2), veio %+v", compOut.Atual.Resumo.EsperaCI)
	}
	if compOut.Atual.Resumo.CausasRetorno["ci"] != 1 {
		t.Fatalf("esperava causa_retorno ci=1, veio %+v", compOut.Atual.Resumo.CausasRetorno)
	}

	// Regressão Achado #4: --comparar-onda sem --onda é recusado; limites distintos (mr-pronta vs merge)
	// retornam recorte_compativel=false com deltas nulos!
	if code := erroCLI(t, rodar(t, env, "metricas", "--comparar-onda", fmt.Sprint(ondaBase.ID))); code != "uso" {
		t.Fatalf("esperava erro de uso sem --onda, veio %q", code)
	}
	var compIncomp struct {
		Comparacao central.ComparacaoMetricas `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(ok(t, env, "metricas", "--onda", ondaIDStr, "--comparar-onda", fmt.Sprint(ondaMerge.ID))), &compIncomp); err != nil {
		t.Fatalf("metricas --comparar-onda merge: %v", err)
	}
	if compIncomp.Comparacao.RecorteCompativel || compIncomp.Comparacao.Ciclo.DeltaP50 != nil {
		t.Fatalf("limites distintos (mr-pronta vs merge) não podem publicar deltas: %+v", compIncomp.Comparacao)
	}

	// Regressão Achado #2: reabrir US 1 sem nova CI preserva ci=90s no ciclo 1 e não reatribui para ciclo 2!
	ok(t, env, "--coord", vencedorCrd, "us", "status", "1", "exec", "--forcar")
	var relPosReabrir central.RelatorioMetricas
	if err := json.Unmarshal([]byte(ok(t, env, "metricas", "--onda", ondaIDStr)), &relPosReabrir); err != nil {
		t.Fatalf("metricas pós-reabertura: %v", err)
	}
	for _, c := range relPosReabrir.Ciclos {
		if c.US == "orq/1" && c.Ciclo == 1 {
			if c.EsperaCIS == nil || *c.EsperaCIS != 90 {
				t.Fatalf("US 1 c1 perdeu espera_ci=90s após reabertura: %+v", c)
			}
		}
		if c.US == "orq/1" && c.Ciclo == 2 {
			t.Fatalf("US 1 c2 não deveria receber CI histórica do c1: %+v", c)
		}
	}
}
