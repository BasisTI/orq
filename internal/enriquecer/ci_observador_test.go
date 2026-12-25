package enriquecer_test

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/pgteste"
)

func abrirStoreCI(t *testing.T) *central.Store {
	t.Helper()
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Aceite principal: dois assinantes, um único fluxo de consultas HTTP, um único aviso por tentativa,
// reconciliação após reinício sem repetir alertas, e novo aviso em nova tentativa válida.
func TestObservadorCIDoisAssinantesFluxoUnicoReconciliacaoERetry(t *testing.T) {
	ctx := context.Background()
	st := abrirStoreCI(t)
	agora := time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	const (
		shaA  = "aaaaaaaa11111111aaaaaaaa11111111aaaaaaaa"
		mrURL = "https://gitlab.example/basis/app/-/merge_requests/10"
	)

	var (
		mu             sync.Mutex
		pipelineStatus = "running"
		jobsJSON       = `[{"id":601,"name":"check-quality","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false,"web_url":"https://gitlab.example/basis/app/-/jobs/601","started_at":"2026-12-13T18:58:30Z"}]`
		mrCalls        atomic.Int32
		jobsCalls      atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pStatus := pipelineStatus
		jBody := jobsJSON
		mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/merge_requests/10"):
			mrCalls.Add(1)
			fmt.Fprintf(w, `{"iid":10,"project_id":42,"references":{"full":"basis/app!10"},"sha":"%s","web_url":"%s","head_pipeline":{"id":200,"sha":"%s","status":"%s","source":"merge_request_event","web_url":"https://gitlab.example/basis/app/-/pipelines/200","created_at":"2026-12-13T18:58:00Z","started_at":"2026-12-13T18:58:30Z"}}`,
				shaA, mrURL, shaA, pStatus)
		case strings.Contains(r.URL.Path, "/pipelines/200/jobs"):
			jobsCalls.Add(1)
			w.Write([]byte(jBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Dois assinantes na mesma MR.
	for _, ass := range []string{"assinante-1", "assinante-2"} {
		if _, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: ass}); err != nil {
			t.Fatalf("AssinarCI %s: %v", ass, err)
		}
	}

	var entregasMu sync.Mutex
	var entregas []central.AvisoCI
	entregar := func(_ context.Context, av central.AvisoCI) error {
		entregasMu.Lock()
		defer entregasMu.Unlock()
		entregas = append(entregas, av)
		return nil
	}

	obs1 := &enriquecer.ObservadorCI{
		St:       st,
		Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		Entregar: entregar,
		Now:      func() time.Time { return agora },
	}
	if err := obs1.Ciclo(ctx); err != nil {
		t.Fatalf("Ciclo 1: %v", err)
	}

	// Fluxo único de consultas mesmo com 2 assinantes: 2 leituras de MR (inicial + revalidação) e 2 de jobs (inicial + confirmação).
	if got := mrCalls.Load(); got != 2 {
		t.Fatalf("mrCalls = %d, esperado 2 (fluxo único para 2 assinantes)", got)
	}
	if got := jobsCalls.Load(); got != 2 {
		t.Fatalf("jobsCalls = %d, esperado 2 (fluxo único para 2 assinantes)", got)
	}
	// Um único aviso por assinante para tentativa 1 (total 2 entregas).
	if len(entregas) != 2 {
		t.Fatalf("entregas = %d, esperado 2 (1 por assinante)", len(entregas))
	}
	for _, av := range entregas {
		if !av.Sinal.DiagnosticoAntecipado || av.Sinal.Aceite || av.Sinal.Tentativa != 1 || av.Sinal.JobID != 601 {
			t.Fatalf("aviso inesperado: %+v", av)
		}
	}

	// Reconciliação após reinício: nova instância de ObservadorCI sobre o mesmo banco NÃO repete alertas!
	obsReiniciado := &enriquecer.ObservadorCI{
		St:       st,
		Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		Entregar: entregar,
		Now:      func() time.Time { return agora.Add(10 * time.Second) },
	}
	if err := obsReiniciado.Ciclo(ctx); err != nil {
		t.Fatalf("Ciclo após reinício: %v", err)
	}
	if len(entregas) != 2 {
		t.Fatalf("após reinício repetiu alerta: entregas = %d, esperado 2", len(entregas))
	}

	// Nova tentativa válida (retry job_id=602, tentativa=2) falha -> emite novo aviso para os 2 assinantes.
	mu.Lock()
	pipelineStatus = "failed"
	jobsJSON = `[
		{"id":601,"name":"check-quality","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":true,"web_url":"https://gitlab.example/basis/app/-/jobs/601"},
		{"id":602,"name":"check-quality","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false,"web_url":"https://gitlab.example/basis/app/-/jobs/602","finished_at":"2026-12-13T19:02:00Z"}
	]`
	mu.Unlock()
	agora = time.Date(2026, 12, 13, 19, 2, 0, 0, time.UTC)

	if err := obsReiniciado.Ciclo(ctx); err != nil {
		t.Fatalf("Ciclo retry t2: %v", err)
	}
	if len(entregas) != 4 {
		t.Fatalf("após tentativa 2 entregas = %d, esperado 4", len(entregas))
	}
	if entregas[2].Sinal.Tentativa != 2 || entregas[2].Sinal.JobID != 602 {
		t.Fatalf("sinal tentativa 2 inesperado: %+v", entregas[2].Sinal)
	}

	// Conferir métricas (fila = 30s, primeira falha = 120s, duração total = 240s).
	met, err := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitLab, Projeto: "basis/app"})
	if err != nil {
		t.Fatalf("ConsultarMetricasCI: %v", err)
	}
	if met.Resumo.TotalObservacoes != 1 || met.Resumo.Reprovadas != 1 || met.Resumo.TotalSinais != 2 {
		t.Fatalf("resumo inesperado: %+v", met.Resumo)
	}
	if met.Resumo.FilaMediaS == nil || *met.Resumo.FilaMediaS != 30 {
		t.Fatalf("fila_media_s = %v, quer 30", met.Resumo.FilaMediaS)
	}
	if met.Resumo.PrimeiraFalhaMediaS == nil || *met.Resumo.PrimeiraFalhaMediaS != 120 {
		t.Fatalf("primeira_falha_media_s = %v, quer 120", met.Resumo.PrimeiraFalhaMediaS)
	}
	if met.Resumo.DuracaoTotalMediaS == nil || *met.Resumo.DuracaoTotalMediaS != 240 {
		t.Fatalf("duracao_total_media_s = %v, quer 240", met.Resumo.DuracaoTotalMediaS)
	}
}

// Ressalva 1 da PR #96: erro HTTP na segunda consulta de jobs é conservado (não mascarado pela MR)
// e não emite falso alerta.
func TestObservadorCIConservaErroHTTPSegundaConsultaJobs(t *testing.T) {
	ctx := context.Background()
	st := abrirStoreCI(t)
	mrURL := "https://gitlab.example/basis/app/-/merge_requests/11"
	sha := "cccccccc11111111cccccccc11111111cccccccc"

	if _, err := st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "coord"}); err != nil {
		t.Fatal(err)
	}

	var jobsCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/merge_requests/11"):
			fmt.Fprintf(w, `{"iid":11,"project_id":42,"sha":"%s","web_url":"%s","head_pipeline":{"id":300,"sha":"%s","status":"running","source":"merge_request_event"}}`, sha, mrURL, sha)
		case strings.Contains(r.URL.Path, "/pipelines/300/jobs"):
			if jobsCalls.Add(1) == 1 {
				w.Write([]byte(`[{"id":701,"name":"check-quality","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
				return
			}
			// Segunda consulta de jobs falha com HTTP 403 Forbidden!
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"403 Forbidden - sem acesso aos jobs"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var avisos int
	obs := &enriquecer.ObservadorCI{
		St:       st,
		Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		Entregar: func(context.Context, central.AvisoCI) error { avisos++; return nil },
	}
	err := obs.Ciclo(ctx)
	if err == nil {
		t.Fatal("esperava erro da segunda consulta de jobs")
	}
	if avisos != 0 {
		t.Fatalf("não deveria emitir aviso quando segunda consulta de jobs falhou: %d", avisos)
	}
	met, err := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 11})
	if err != nil || len(met.Observacoes) != 1 {
		t.Fatalf("observações = %+v err=%v", met.Observacoes, err)
	}
	o := met.Observacoes[0]
	if o.EstadoAceite != central.EstadoAceiteInconclusivo {
		t.Fatalf("estado_aceite = %q, quer inconclusivo", o.EstadoAceite)
	}
	if o.UltimoErroHTTP == nil || *o.UltimoErroHTTP != 403 {
		t.Fatalf("ultimo_erro_http = %v, quer 403 conservado da segunda consulta de jobs", o.UltimoErroHTTP)
	}
	if !strings.Contains(o.UltimoErroMensagem, "403") {
		t.Fatalf("ultimo_erro_mensagem = %q, deveria conservar 403", o.UltimoErroMensagem)
	}
}

// Ressalva 2 da PR #96 + cenários obrigatórios:
// - Trace só com rodapé do runner -> inconclusivo (nunca aceita)
// - Log longo (> 200KB) com "Nenhuma mudança detectada" -> sem_analise
// - Log longo (> 200KB) com evidência de análise -> aceita
// - Paginação (X-Next-Page), resposta parcial, pipeline externa, erro de acesso (401/403)
// - Falha opcional e transitória não emitem sinal
func TestObservadorCICenariosRessalvas96(t *testing.T) {
	ctx := context.Background()

	t.Run("trace-so-rodape-runner-inconclusivo", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/20"
		sha := "dddddddd11111111dddddddd11111111dddddddd"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/20"):
				fmt.Fprintf(w, `{"iid":20,"sha":"%s","web_url":"%s","head_pipeline":{"id":400,"sha":"%s","status":"success","source":"merge_request_event"}}`, sha, mrURL, sha)
			case strings.Contains(r.URL.Path, "/pipelines/400/jobs"):
				w.Write([]byte(`[{"id":801,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`))
			case strings.Contains(r.URL.Path, "/jobs/801/trace"):
				w.Write([]byte("Running with gitlab-runner 17.5.0\nPreparing the docker executor\nGetting source from Git repository\nExecuting \"step_script\" stage of the job script\nCleaning up project directory and file based variables\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs.Ciclo(ctx); err == nil {
			t.Fatal("trace só com rodapé do runner deveria falhar fechado (inconclusivo)")
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 20})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("esperado inconclusivo, veio %+v", met.Observacoes)
		}
	})

	t.Run("log-longo-ausencia-analise-e-log-longo-aceito-com-paginacao", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/21"
		shaA := "eeeeeeee11111111eeeeeeee11111111eeeeeeee"
		shaB := "ffffffff22222222ffffffff22222222ffffffff"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		logSemAnalise := "Running with gitlab-runner\nNenhuma mudança detectada\n" + strings.Repeat("cleanup line\n", 20000) + "Job succeeded\n"
		logComAnalise := "Running with gitlab-runner\n🎯 Targets para quality check: [app]\n🔍 [Quality] Verificando: app\n" + strings.Repeat("mvn test ok\n", 20000) + "✅ [Quality] OK: app\nJob succeeded\n"

		curSHA := shaA
		curPID := int64(401)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/21"):
				fmt.Fprintf(w, `{"iid":21,"sha":"%s","web_url":"%s","head_pipeline":{"id":%d,"sha":"%s","status":"success","source":"merge_request_event"}}`, curSHA, mrURL, curPID, curSHA)
			case strings.Contains(r.URL.Path, "/jobs") && r.URL.Query().Get("page") == "1":
				w.Header().Set("X-Next-Page", "2")
				w.Write([]byte(`[{"id":901,"name":"validate-pipeline-config","status":"success","allow_failure":false,"retried":false}]`))
			case strings.Contains(r.URL.Path, "/jobs") && r.URL.Query().Get("page") == "2":
				id := 902
				if curPID == 402 {
					id = 903
				}
				fmt.Fprintf(w, `[{"id":%d,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`, id)
			case strings.Contains(r.URL.Path, "/jobs/902/trace"):
				w.Write([]byte(logSemAnalise))
			case strings.Contains(r.URL.Path, "/jobs/903/trace"):
				w.Write([]byte(logComAnalise))
			}
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo sem analise: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 21})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteSemAnalise {
			t.Fatalf("esperado sem_analise, veio %+v", met.Observacoes)
		}

		// Novo push com análise efetiva em log longo na página 2 -> aceita!
		curSHA = shaB
		curPID = 402
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo com analise: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 21})
		if met.Resumo.Aceitas != 1 || met.Resumo.SemAnalise != 1 {
			t.Fatalf("esperado 1 aceita e 1 sem_analise, veio %+v", met.Resumo)
		}
	})

	t.Run("pipeline-externa-nunca-aceita-e-resposta-parcial-falha-fechado", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/22"
		sha := "1234567812345678123456781234567812345678"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		modo := "externa"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/22"):
				src := "external"
				pid := 500
				if modo == "parcial" {
					src = "merge_request_event"
					pid = 501
				} else if modo == "401" {
					w.WriteHeader(http.StatusUnauthorized)
					w.Write([]byte(`{"message":"401 Unauthorized"}`))
					return
				}
				fmt.Fprintf(w, `{"iid":22,"sha":"%s","web_url":"%s","head_pipeline":{"id":%d,"sha":"%s","status":"success","source":"%s"}}`, sha, mrURL, pid, sha, src)
			case strings.Contains(r.URL.Path, "/pipelines/501/jobs"):
				// Resposta JSON truncada/parcial.
				w.Write([]byte(`[{"id":1001,"name":"check-quality"`))
			}
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo externa: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 22})
		if met.Resumo.Aceitas != 0 || met.Resumo.Pendentes != 1 {
			t.Fatalf("pipeline externa não pode aceitar: %+v", met.Resumo)
		}

		modo = "parcial"
		if err := obs.Ciclo(ctx); err == nil {
			t.Fatal("resposta parcial de jobs deveria falhar fechado")
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 22})
		if met.Resumo.Inconclusivas != 1 || met.Resumo.Aceitas != 0 {
			t.Fatalf("resposta parcial deveria ficar inconclusiva: %+v", met.Resumo)
		}

		modo = "401"
		err := obs.Ciclo(ctx)
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("erro de acesso 401 deveria retornar HTTP 401: %v", err)
		}
	})

	t.Run("falha-opcional-transitoria-e-descarte-em-push-ou-retry", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/23"
		shaA := "aaaa0000aaaa0000aaaa0000aaaa0000aaaa0000"
		shaB := "bbbb0000bbbb0000bbbb0000bbbb0000bbbb0000"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mrCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/23"):
				n := mrCalls.Add(1)
				// Na 1ª leitura devolve shaA; na 2ª (revalidação) já mudou para shaB (push!).
				s := shaA
				pid := 600
				if n >= 2 {
					s = shaB
					pid = 601
				}
				fmt.Fprintf(w, `{"iid":23,"sha":"%s","web_url":"%s","head_pipeline":{"id":%d,"sha":"%s","status":"running","source":"merge_request_event"}}`, s, mrURL, pid, s)
			case strings.Contains(r.URL.Path, "/pipelines/600/jobs"):
				// Job opcional falhado, job transitório falhado, e job obrigatório falhado (que será descartado pelo push!).
				w.Write([]byte(`[
					{"id":1101,"name":"lint-opcional","status":"failed","allow_failure":true,"failure_reason":"script_failure","retried":false},
					{"id":1102,"name":"infra-job","status":"failed","allow_failure":false,"failure_reason":"runner_system_failure","retried":false},
					{"id":1103,"name":"check-quality","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}
				]`))
			}
		}))
		defer srv.Close()

		var avisos int
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { avisos++; return nil },
		}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo: %v", err)
		}
		if avisos != 0 {
			t.Fatalf("não deveria emitir nenhum aviso (opcional, transitório e push descartado), veio %d", avisos)
		}
		sinais, _ := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{MRIID: 23})
		if len(sinais) != 0 {
			b, _ := json.Marshal(sinais)
			t.Fatalf("não deveria gravar nenhum sinal: %s", b)
		}
	})

	t.Run("evidencia-trace-descarta-comando-ansi-negativo-e-nome-ferramenta", func(t *testing.T) {
		falsosPositivos := []struct {
			nome  string
			trace string
		}{
			{
				nome:  "comando-ecoado-puro",
				trace: "Running with gitlab-runner\n$ dagger call -m github.com/BasisTI/daggerverse/orchestrator@3.15.0 check-quality --base-branch origin/develop\nJob succeeded\n",
			},
			{
				nome:  "comando-ecoado-com-ansi",
				trace: "Running with gitlab-runner\n\x1b[32;1m$ dagger --progress plain call -m \"$DAGGER_MODULE\" check-quality --commit-sha abc\x1b[0;m\nJob succeeded\n",
			},
			{
				nome:  "sonar-desativado",
				trace: "Running with gitlab-runner\nSonarQube desativado\nJob succeeded\n",
			},
			{
				nome:  "quality-gate-skipped",
				trace: "Running with gitlab-runner\nQuality Gate: skipped\nJob succeeded\n",
			},
			{
				nome:  "mero-nome-versao-ferramenta",
				trace: "Running with gitlab-runner\nSonarQube 10.6.0\nApache Maven 3.9.11\npytest 8.0.0\nJob succeeded\n",
			},
			{
				nome:  "zero-testes-executados",
				trace: "Running with gitlab-runner\nTests run: 0, Failures: 0, Errors: 0\nJob succeeded\n",
			},
		}
		for _, tc := range falsosPositivos {
			est, _, err := enriquecer.AnalisarTraceCheckQuality(tc.trace)
			if err == nil || est != central.EstadoAceiteInconclusivo {
				t.Errorf("%s: AnalisarTraceCheckQuality = (%q, %v), queria inconclusivo com erro", tc.nome, est, err)
			}
		}

		positivos := []struct {
			nome  string
			trace string
		}{
			{
				nome:  "daggerverse-targets-cobertos",
				trace: "Running with gitlab-runner\n\x1b[32;1m$ dagger call check-quality --base-branch origin/develop\x1b[0;m\n🎯 Targets para quality check: [app api]\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: api\n✅ [Quality] OK: api\nJob succeeded\n",
			},
			{
				nome:  "sonar-analysis-successful",
				trace: "Running with gitlab-runner\n[INFO] ANALYSIS SUCCESSFUL, you can find the results at: https://sonar.example\nJob succeeded\n",
			},
			{
				nome:  "maven-tests-run-com-skipped-zero",
				trace: "Running with gitlab-runner\nTests run: 3, Failures: 0, Errors: 0, Skipped: 0\nJob succeeded\n",
			},
			{
				nome:  "go-test-ok",
				trace: "Running with gitlab-runner\nok  github.com/BasisTI/orq/internal/central 1.2s\nJob succeeded\n",
			},
			{
				nome:  "daggerverse-com-timestamp-gitlab",
				trace: "2026-12-13T19:00:00.000000Z 00O 🎯 Targets para quality check: [app]\n2026-12-13T19:00:01.000000Z 00O 🔍 [Quality] Verificando: app\n2026-12-13T19:00:02.000000Z 00O ✅ [Quality] OK: app\nJob succeeded\n",
			},
			{
				nome:  "sonar-com-timestamp-gitlab",
				trace: "2026-12-13T19:00:00.000000Z 00O [INFO] ANALYSIS SUCCESSFUL, you can find the results at: https://sonar.example\nJob succeeded\n",
			},
			{
				nome:  "daggerverse-sem-anuncio-verificando-concluido",
				trace: "Running with gitlab-runner\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\nJob succeeded\n",
			},
			{
				nome:  "daggerverse-recheck-mesmo-alvo-concluido",
				trace: "🎯 Targets para quality check: [app]\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\nJob succeeded\n",
			},
			{
				nome:  "vitest-resumo-positivo",
				trace: " Test Files  1 passed (1)\n      Tests  3 passed (3)\n   Duration  1.43s\nJob succeeded\n",
			},
			{
				nome:  "vitest-resumo-positivo-com-timestamp",
				trace: "2026-12-13T19:00:00.000000Z 00O      Tests  3 passed (3)\nJob succeeded\n",
			},
			{
				nome:  "vitest-resumo-positivo-com-skipped",
				trace: " Test Files  1 passed (1)\n      Tests  3 passed | 1 skipped (4)\n   Duration  1.43s\nJob succeeded\n",
			},
			{
				nome:  "vitest-resumo-positivo-com-todo",
				trace: "      Tests  3 passed | 1 todo (4)\nJob succeeded\n",
			},
			{
				nome:  "vitest-resumo-positivo-com-skipped-e-todo",
				trace: "      Tests  2 passed | 1 skipped | 1 todo (4)\nJob succeeded\n",
			},
		}
		for _, tc := range positivos {
			est, ev, err := enriquecer.AnalisarTraceCheckQuality(tc.trace)
			if err != nil || est != central.EstadoAceiteAceita || ev == "" {
				t.Errorf("%s: AnalisarTraceCheckQuality = (%q, %q, %v), queria aceita com evidência", tc.nome, est, ev, err)
			}
		}

		// Regressão B1/B2 (R2-R4): início sozinho nunca vale; cobertura parcial/vazia de alvos; contradições.
		falsosB2 := []struct {
			nome  string
			trace string
		}{
			{"zero-targets", "Running with gitlab-runner\n0 target(s) analisado(s)\nJob succeeded\n"},
			{"ignorada-e-build-success", "Running with gitlab-runner\nAnálise ignorada por configuração\n[INFO] BUILD SUCCESS\nJob succeeded\n"},
			{"ignorada-e-ok-sonarqube", "Running with gitlab-runner\nAnálise ignorada\nOK SonarQube\nJob succeeded\n"},
			{"build-success-generico-isolado", "Running with gitlab-runner\n[INFO] BUILD SUCCESS\nJob succeeded\n"},
			{"analisando-sozinho-inicio", "Running with gitlab-runner\nAnalisando target app\nJob succeeded\n"},
			{"analisando-e-analise-dois-pontos-ignorada", "Running with gitlab-runner\nAnalisando target app\nAnálise: ignorada\nJob succeeded\n"},
			{"analisando-e-analise-foi-ignorada", "Running with gitlab-runner\nAnalisando target app\nAnálise foi ignorada por configuração\nJob succeeded\n"},
			{"analisando-e-sonarscanner-skipped", "Running with gitlab-runner\nAnalisando target app\nSonarScanner skipped\nJob succeeded\n"},
			{"analisando-e-analysis-skipped", "Running with gitlab-runner\nAnalisando target app\nAnalysis skipped\nJob succeeded\n"},
			{"analisando-e-ignorando-analise", "Running with gitlab-runner\nAnalisando target app\nIgnorando análise por configuração\nJob succeeded\n"},
			{"daggerverse-so-inicio-verificando", "Running with gitlab-runner\n🎯 Targets para quality check: [app]\n🔍 [Quality] Verificando: app\nJob succeeded\n"},
			{"daggerverse-cobertura-parcial", "Running with gitlab-runner\n🎯 Targets para quality check: [app api]\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\nJob succeeded\n"},
			{"daggerverse-lista-vazia", "Running with gitlab-runner\n🎯 Targets para quality check: []\nJob succeeded\n"},
			{"daggerverse-com-falhou", "Running with gitlab-runner\n🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\n❌ [Quality] Falhou: app: erro\nJob succeeded\n"},
			{"check-quality-ok-skipped", "Running with gitlab-runner\ncheck-quality: OK (skipped)\nJob succeeded\n"},
			{"maven-todos-skipped", "Running with gitlab-runner\nTests run: 3, Failures: 0, Errors: 0, Skipped: 3\nJob succeeded\n"},
			// Regressão B1/B2 (R5): comando com timestamp GitLab, substring livre, blocos incompletos e Verificando sem OK.
			{"comando-timestamp-grep-quality-ok", "2026-12-13T19:00:00.000000Z 00O $ grep -Fq \"[Quality] OK: app\" quality.log || true\nJob succeeded\n"},
			{"comando-timestamp-grep-analysis-successful", "2026-12-13T19:00:00.000000Z 00O $ grep -Fq \"ANALYSIS SUCCESSFUL\" quality.log || true\nJob succeeded\n"},
			{"substring-livre-sem-ancora", "Running with gitlab-runner\nlog auxiliar citando [Quality] OK: app no meio da frase\nJob succeeded\n"},
			{"daggerverse-dois-blocos-incompletos", "🎯 Targets para quality check: [app api]\n✅ [Quality] OK: app\n🎯 Targets para quality check: [app api]\n✅ [Quality] OK: api\nJob succeeded\n"},
			{"daggerverse-sem-anuncio-verificando-incompleto", "🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: api\nJob succeeded\n"},
			// Regressão B1/B2/S3 (R6): alvo fora da lista após OK, novo Verificando invalidando OK anterior e Vitest negativo.
			{"daggerverse-alvo-fora-da-lista-apos-ok", "🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: api\nJob succeeded\n"},
			{"daggerverse-ok-anterior-novo-verificando-incompleto", "🎯 Targets para quality check: [app]\n🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: app\nJob succeeded\n"},
			{"daggerverse-sem-anuncio-ok-anterior-novo-verificando-incompleto", "🔍 [Quality] Verificando: app\n✅ [Quality] OK: app\n🔍 [Quality] Verificando: app\nJob succeeded\n"},
			{"vitest-comando-ecoado-com-timestamp", "2026-12-13T19:00:00.000000Z 00O $ echo \"Tests  3 passed (3)\"\nJob succeeded\n"},
			{"vitest-zero-passed", " Test Files  0 passed (0)\n      Tests  0 passed (0)\nJob succeeded\n"},
			{"vitest-com-failed", "      Tests  1 failed | 2 passed (3)\nJob succeeded\n"},
			// Regressão S2 (R7): Vitest com soma divergente, tudo skipped ou análise ignorada global.
			{"vitest-soma-divergente", "      Tests  3 passed (5)\nJob succeeded\n"},
			{"vitest-zero-passed-com-skipped", "      Tests  0 passed | 3 skipped (3)\nJob succeeded\n"},
			{"vitest-so-skipped", "      Tests  3 skipped (3)\nJob succeeded\n"},
			{"vitest-com-analysis-skipped-global", "Analysis skipped\n      Tests  3 passed | 1 skipped (4)\nJob succeeded\n"},
		}
		for _, tc := range falsosB2 {
			est, _, err := enriquecer.AnalisarTraceCheckQuality(tc.trace)
			if err == nil || est != central.EstadoAceiteInconclusivo {
				t.Errorf("B2 %s: AnalisarTraceCheckQuality = (%q, %v), queria inconclusivo com erro", tc.nome, est, err)
			}
		}
	})
}

// Regressão B3, B4, S1, S2, S3, S4 e S5 no ObservadorCI com HTTP fake e pgteste.
func TestObservadorCIRegressoesR2(t *testing.T) {
	ctx := context.Background()

	t.Run("B3-retry-verde-entre-trace-e-decisao-reavalia-nova-tentativa", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/30"
		sha := "1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var jobsCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/30"):
				fmt.Fprintf(w, `{"iid":30,"sha":"%s","web_url":"%s","head_pipeline":{"id":200,"sha":"%s","status":"success","source":"merge_request_event"}}`, sha, mrURL, sha)
			case strings.Contains(r.URL.Path, "/pipelines/200/jobs"):
				if jobsCalls.Add(1) == 1 {
					w.Write([]byte(`[{"id":501,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`))
					return
				}
				// Reconfirmação pós-trace já mostra retry 502!
				w.Write([]byte(`[
					{"id":501,"name":"check-quality","status":"success","allow_failure":false,"retried":true},
					{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}
				]`))
			case strings.Contains(r.URL.Path, "/jobs/501/trace"):
				w.Write([]byte("Running with gitlab-runner\n🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\nJob succeeded\n"))
			case strings.Contains(r.URL.Path, "/jobs/502/trace"):
				w.Write([]byte("Running with gitlab-runner\nNenhuma mudança detectada\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo B3: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 30})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteSemAnalise {
			t.Fatalf("B3: esperado sem_analise (de 502), veio %+v", met.Observacoes)
		}
	})

	t.Run("B4-github-pagina-2-com-falha-e-listagem-incompleta", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/31"
		sha := "2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var pag2Calls atomic.Int32
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/pulls/31"):
				fmt.Fprintf(w, `{"number":31,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
			case strings.Contains(r.URL.Path, "/check-runs"):
				if r.URL.Query().Get("page") == "2" {
					pag2Calls.Add(1)
					w.Write([]byte(`{"total_count":101,"check_runs":[{"id":101,"name":"check-101","status":"completed","conclusion":"failure","html_url":"https://github.com/BasisTI/app/runs/101"}]}`))
					return
				}
				var runs []string
				for i := 1; i <= 100; i++ {
					runs = append(runs, fmt.Sprintf(`{"id":%d,"name":"check-%d","status":"completed","conclusion":"success"}`, i, i))
				}
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/BasisTI/app/commits/%s/check-runs?per_page=100&page=2>; rel="next"`, srv.URL, sha))
				fmt.Fprintf(w, `{"total_count":101,"check_runs":[%s]}`, strings.Join(runs, ","))
			}
		}))
		defer srv.Close()

		var entregas []central.AvisoCI
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(_ context.Context, av central.AvisoCI) error { entregas = append(entregas, av); return nil },
		}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo B4: %v", err)
		}
		if pag2Calls.Load() == 0 {
			t.Fatal("B4: página 2 nunca foi consultada")
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 31})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteReprovada {
			t.Fatalf("B4: esperado reprovada pela falha na página 2, veio %+v", met.Observacoes)
		}
		if len(entregas) != 1 || entregas[0].Sinal.Job != "check-101" {
			t.Fatalf("B4: esperado 1 sinal para check-101, veio %+v", entregas)
		}
	})

	t.Run("S1-confirmacao-parcial-ou-reclassificada-transitoria-nao-emite-sinal", func(t *testing.T) {
		for _, modo := range []string{"parcial", "transitoria"} {
			t.Run(modo, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := "https://gitlab.example/basis/app/-/merge_requests/32"
				sha := "3333cccc3333cccc3333cccc3333cccc3333cccc"
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

				var jobsCalls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case strings.Contains(r.URL.Path, "/merge_requests/32"):
						fmt.Fprintf(w, `{"iid":32,"sha":"%s","web_url":"%s","head_pipeline":{"id":320,"sha":"%s","status":"running","source":"merge_request_event"}}`, sha, mrURL, sha)
					case strings.Contains(r.URL.Path, "/pipelines/320/jobs"):
						if jobsCalls.Add(1) == 1 {
							w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
							return
						}
						if modo == "parcial" {
							w.Write([]byte(`[{"id":501,"name":"unit","status":"failed"}]`))
						} else {
							w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"runner_system_failure","retried":false}]`))
						}
					}
				}))
				defer srv.Close()

				var avisos int
				obs := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error { avisos++; return nil },
				}
				_ = obs.Ciclo(ctx)
				if avisos != 0 {
					t.Fatalf("S1/%s: não deveria emitir sinal, emitiu %d", modo, avisos)
				}
			})
		}
	})

	t.Run("S2-aviso-pendente-nao-sobrevive-a-retry-push-ou-403", func(t *testing.T) {
		for _, cenario := range []string{"retry", "push", "403"} {
			t.Run(cenario, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := "https://gitlab.example/basis/app/-/merge_requests/33"
				shaA := "aaaa3333aaaa3333aaaa3333aaaa3333aaaa3333"
				shaB := "bbbb3333bbbb3333bbbb3333bbbb3333bbbb3333"
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

				var mu sync.Mutex
				fase := 1
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					f := fase
					mu.Unlock()
					if f == 1 {
						switch {
						case strings.Contains(r.URL.Path, "/merge_requests/33"):
							fmt.Fprintf(w, `{"iid":33,"sha":"%s","web_url":"%s","head_pipeline":{"id":330,"sha":"%s","status":"failed","source":"merge_request_event"}}`, shaA, mrURL, shaA)
						case strings.Contains(r.URL.Path, "/pipelines/330/jobs"):
							w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
						}
						return
					}
					switch cenario {
					case "403":
						w.WriteHeader(http.StatusForbidden)
						w.Write([]byte(`{"message":"403 Forbidden"}`))
					case "retry":
						switch {
						case strings.Contains(r.URL.Path, "/merge_requests/33"):
							fmt.Fprintf(w, `{"iid":33,"sha":"%s","web_url":"%s","head_pipeline":{"id":330,"sha":"%s","status":"running","source":"merge_request_event"}}`, shaA, mrURL, shaA)
						case strings.Contains(r.URL.Path, "/pipelines/330/jobs"):
							w.Write([]byte(`[
								{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":true},
								{"id":502,"name":"unit","status":"running","allow_failure":false,"retried":false}
							]`))
						}
					case "push":
						switch {
						case strings.Contains(r.URL.Path, "/merge_requests/33"):
							fmt.Fprintf(w, `{"iid":33,"sha":"%s","web_url":"%s","head_pipeline":{"id":331,"sha":"%s","status":"running","source":"merge_request_event"}}`, shaB, mrURL, shaB)
						case strings.Contains(r.URL.Path, "/pipelines/331/jobs"):
							w.Write([]byte(`[{"id":601,"name":"unit","status":"running","allow_failure":false,"retried":false}]`))
						}
					}
				}))
				defer srv.Close()

				// Fase 1: destino ocupado -> sinal 501 gravado mas fica pendente.
				obs1 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error {
						return fmt.Errorf("%w: ocupado", enriquecer.ErrCIPreEnvio)
					},
				}
				_ = obs1.Ciclo(ctx)

				// Fase 2: recria observador no mesmo banco sob novo cenário.
				mu.Lock()
				fase = 2
				mu.Unlock()
				var entregues int
				obs2 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error { entregues++; return nil },
				}
				_ = obs2.Ciclo(ctx)
				if entregues != 0 {
					t.Fatalf("S2/%s: aviso superado/suspenso não deveria ser entregue, entregou %d", cenario, entregues)
				}
			})
		}
	})

	t.Run("S3-instancias-gitlab-distintas-isoladas", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrA := "https://gitlab.example/g/app/-/merge_requests/10"
		mrB := "https://outra.example/g/app/-/merge_requests/10"
		shaA := "aaaa4444aaaa4444aaaa4444aaaa4444aaaa4444"
		shaB := "bbbb4444bbbb4444bbbb4444bbbb4444bbbb4444"

		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrA, Assinante: "a"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrB, Assinante: "b"})

		leitor := &leitorPorHost{
			mrs: map[string]enriquecer.MRCI{
				"gitlab.example": {
					Forja: central.ForjaGitLab, Instancia: "gitlab.example", Projeto: "g/app", MRIID: 10, MRURL: mrA, SHA: shaA,
					HeadPipeline: &enriquecer.PipelineCI{ID: 100, SHA: shaA, Status: "running", Source: "merge_request_event"},
				},
				"outra.example": {
					Forja: central.ForjaGitLab, Instancia: "outra.example", Projeto: "g/app", MRIID: 10, MRURL: mrB, SHA: shaB,
					HeadPipeline: &enriquecer.PipelineCI{ID: 200, SHA: shaB, Status: "running", Source: "merge_request_event"},
				},
			},
			jobs: map[string][]enriquecer.JobCI{
				"gitlab.example": {{ID: 501, Name: "unit", Status: "failed", AllowFailure: false, FailureReason: "script_failure"}},
				"outra.example":  {{ID: 901, Name: "unit", Status: "running", AllowFailure: false}},
			},
		}

		var entregas []central.AvisoCI
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   leitor,
			Entregar: func(_ context.Context, av central.AvisoCI) error { entregas = append(entregas, av); return nil },
		}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo S3: %v", err)
		}
		if len(entregas) != 1 || entregas[0].Assinante != "a" || entregas[0].Sinal.Instancia != "gitlab.example" {
			t.Fatalf("S3: aviso cruzou instâncias: %+v", entregas)
		}
	})

	t.Run("S4-github-nova-falha-sem-historico-e-S5-duracao-terminal", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/34"
		sha := "4444dddd4444dddd4444dddd4444dddd4444dddd"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		checkID := int64(501)
		rodandoOutro := true
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			cid := checkID
			outro := rodandoOutro
			mu.Unlock()
			switch {
			case strings.HasSuffix(r.URL.Path, "/pulls/34"):
				fmt.Fprintf(w, `{"number":34,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
			case strings.Contains(r.URL.Path, "/check-runs"):
				if outro {
					fmt.Fprintf(w, `{"total_count":2,"check_runs":[{"id":%d,"name":"unit","status":"completed","conclusion":"failure","started_at":"2026-12-13T12:00:00Z","completed_at":"2026-12-13T12:00:10Z"},{"id":999,"name":"build","status":"in_progress","started_at":"2026-12-13T12:00:00Z"}]}`, cid)
				} else {
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":%d,"name":"unit","status":"completed","conclusion":"failure","started_at":"2026-12-13T12:00:00Z","completed_at":"2026-12-13T12:01:00Z"}]}`, cid)
				}
			}
		}))
		defer srv.Close()

		var entregas []central.AvisoCI
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(_ context.Context, av central.AvisoCI) error { entregas = append(entregas, av); return nil },
		}
		// Rodada 1: 501 falha aos 10s enquanto build roda -> 1 entrega (t1) e duracao_total_s nil (S5).
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if len(entregas) != 1 || entregas[0].Sinal.JobID != 501 || entregas[0].Sinal.Tentativa != 1 {
			t.Fatalf("S4 rodada 1: %+v", entregas)
		}
		met1, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 34})
		if met1.Observacoes[0].DuracaoTotalS != nil {
			t.Fatalf("S5: observação running não pode congelar duracao_total_s: %v", *met1.Observacoes[0].DuracaoTotalS)
		}

		// Rodada 2: somente 502 falha aos 60s (sem histórico de 501) -> entrega t2 (S4) e duracao_total_s=60 (S5).
		mu.Lock()
		checkID = 502
		rodandoOutro = false
		mu.Unlock()
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 2: %v", err)
		}
		if len(entregas) != 2 || entregas[1].Sinal.JobID != 502 || entregas[1].Sinal.Tentativa != 2 {
			t.Fatalf("S4 rodada 2: %+v", entregas)
		}
		met2, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 34})
		if met2.Observacoes[0].DuracaoTotalS == nil || *met2.Observacoes[0].DuracaoTotalS != 60 {
			t.Fatalf("S5: duracao_total_s = %v, quer 60", met2.Observacoes[0].DuracaoTotalS)
		}
	})
}

type leitorPorHost struct {
	mrs  map[string]enriquecer.MRCI
	jobs map[string][]enriquecer.JobCI
}

func (l *leitorPorHost) LerMR(_ context.Context, alvo enriquecer.AlvoCI) (enriquecer.MRCI, error) {
	return l.mrs[alvo.Host], nil
}

func (l *leitorPorHost) LerJobs(_ context.Context, alvo enriquecer.AlvoCI, _ int64, _ string) ([]enriquecer.JobCI, error) {
	return l.jobs[alvo.Host], nil
}

func (l *leitorPorHost) LerTrace(_ context.Context, _ enriquecer.AlvoCI, _ int64) (string, error) {
	return "", nil
}

// Regressões estruturais da R3:
// - B3: páginas repetidas no GitHub (HTTP e gh --paginate) com 1 ID distinto de total_count=2 -> inconclusivo.
// - S2: confirmação incerta ([] ou failed sem failure_reason) suspende sem cancelar e retoma quando confirmada.
// - S3: retry ativo na confirmação (502 running) descarta desfecho terminal reprovada.
func TestObservadorCIRegressoesR3(t *testing.T) {
	ctx := context.Background()

	t.Run("B3-github-paginas-repetidas-http-e-gh-inconclusivo", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/40"
		sha := "aaaa5555aaaa5555aaaa5555aaaa5555aaaa5555"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/pulls/40"):
				fmt.Fprintf(w, `{"number":40,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
			case strings.Contains(r.URL.Path, "/check-runs"):
				if r.URL.Query().Get("page") != "2" {
					w.Header().Set("Link", fmt.Sprintf(`<%s/repos/BasisTI/app/commits/%s/check-runs?per_page=100&page=2>; rel="next"`, srv.URL, sha))
				}
				// Ambas as páginas devolvem o mesmo check_run id=501 com total_count=2!
				w.Write([]byte(`{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success"}]}`))
			}
		}))
		defer srv.Close()

		obsHTTP := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obsHTTP.Ciclo(ctx); err == nil {
			t.Fatal("B3 HTTP: páginas repetidas deveriam falhar fechado (inconclusivo)")
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 40})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B3 HTTP: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// Mesmo cenário no caminho de produção (LeitorCIFerramentas com gh falso devolvendo 2 objetos concatenados).
		dir := t.TempDir()
		ghFalso := filepath.Join(dir, "gh")
		script := fmt.Sprintf(`#!/usr/bin/env bash
if [[ "$*" == *"/pulls/40"* ]]; then
  printf '{"number":40,"html_url":"%s","head":{"sha":"%s"}}\n'
else
  printf '{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success"}]}\n'
  printf '{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success"}]}\n'
fi
`, mrURL, sha)
		if err := os.WriteFile(ghFalso, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		f := enriquecer.Ferramentas{Env: func(k string) string {
			if k == "ORQ_GH_BIN" {
				return ghFalso
			}
			return ""
		}}
		obsGH := &enriquecer.ObservadorCI{St: st, F: f}
		if err := obsGH.Ciclo(ctx); err == nil {
			t.Fatal("B3 gh: páginas repetidas concatenadas deveriam falhar fechado")
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 40})
		if met.Resumo.Aceitas != 0 || met.Resumo.Inconclusivas != 1 {
			t.Fatalf("B3 gh: esperado inconclusivo sem aceite, veio %+v", met.Resumo)
		}
	})

	t.Run("S2-confirmacao-incerta-suspende-nao-cancela-e-retoma", func(t *testing.T) {
		for _, modoIncerto := range []string{"vazia", "sem_reason"} {
			t.Run(modoIncerto, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := "https://gitlab.example/basis/app/-/merge_requests/41"
				sha := "bbbb5555bbbb5555bbbb5555bbbb5555bbbb5555"
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

				var mu sync.Mutex
				ciclo := 1
				chamadasJobsNoCiclo := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					c := ciclo
					mu.Unlock()
					switch {
					case strings.Contains(r.URL.Path, "/merge_requests/41"):
						fmt.Fprintf(w, `{"iid":41,"sha":"%s","web_url":"%s","head_pipeline":{"id":410,"sha":"%s","status":"running","source":"merge_request_event"}}`, sha, mrURL, sha)
					case strings.Contains(r.URL.Path, "/pipelines/410/jobs"):
						mu.Lock()
						chamadasJobsNoCiclo++
						n := chamadasJobsNoCiclo
						mu.Unlock()
						if c == 2 && n == 2 {
							if modoIncerto == "vazia" {
								w.Write([]byte(`[]`))
							} else {
								w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"retried":false}]`))
							}
							return
						}
						w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
					}
				}))
				defer srv.Close()

				// Ciclo 1: destino ocupado -> sinal 501 gravado e fica pendente.
				obs1 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error {
						return fmt.Errorf("%w: ocupado", enriquecer.ErrCIPreEnvio)
					},
				}
				_ = obs1.Ciclo(ctx)

				// Ciclo 2: resposta incerta na 2ª consulta de jobs -> suspende e NÃO cancela!
				mu.Lock()
				ciclo = 2
				chamadasJobsNoCiclo = 0
				mu.Unlock()
				var entregues int
				obs2 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error { entregues++; return nil },
				}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2: %v", err)
				}
				if entregues != 0 {
					t.Fatalf("S2/%s ciclo 2 deveria suspender entrega, entregou %d", modoIncerto, entregues)
				}

				// Ciclo 3: confirmação volta normal e destino livre -> entrega exatamente 1 vez!
				mu.Lock()
				ciclo = 3
				chamadasJobsNoCiclo = 0
				mu.Unlock()
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 3: %v", err)
				}
				if entregues != 1 {
					t.Fatalf("S2/%s ciclo 3 deveria retomar e entregar 1 vez, entregou %d", modoIncerto, entregues)
				}

				// Ciclo 4: não reemite aviso já entregue.
				mu.Lock()
				ciclo = 4
				chamadasJobsNoCiclo = 0
				mu.Unlock()
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 4: %v", err)
				}
				if entregues != 1 {
					t.Fatalf("S2/%s ciclo 4 reemitiu entrega: %d", modoIncerto, entregues)
				}
			})
		}
	})

	t.Run("S3-retry-em-execucao-na-confirmacao-descarta-reprovada-terminal", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/42"
		sha := "cccc5555cccc5555cccc5555cccc5555cccc5555"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var jobsCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/42"):
				// Resumo da MR segue em failed mesmo durante a revalidação!
				fmt.Fprintf(w, `{"iid":42,"sha":"%s","web_url":"%s","head_pipeline":{"id":420,"sha":"%s","status":"failed","source":"merge_request_event","created_at":"2026-12-13T12:00:00Z","finished_at":"2026-12-13T12:01:00Z"}}`, sha, mrURL, sha)
			case strings.Contains(r.URL.Path, "/pipelines/420/jobs"):
				if jobsCalls.Add(1) == 1 {
					w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
					return
				}
				// Confirmação já mostra retry 502 running!
				w.Write([]byte(`[
					{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":true},
					{"id":502,"name":"unit","status":"running","allow_failure":false,"retried":false}
				]`))
			}
		}))
		defer srv.Close()

		var avisos int
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { avisos++; return nil },
		}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo S3: %v", err)
		}
		if avisos != 0 {
			t.Fatalf("S3: não deveria emitir aviso de 501 substituído por 502 running, emitiu %d", avisos)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 42})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceitePendente || met.Observacoes[0].DuracaoTotalS != nil {
			t.Fatalf("S3: deveria ficar pendente sem duração terminal, veio %+v", met.Observacoes)
		}
	})
}

// Regressões R4:
// - S1: MR parcial (mesmo SHA sem head_pipeline) suspende e NÃO cancela aviso válido; retoma depois.
// - S3: sobreposição de páginas no GitLab (mesmo job_id em X-Next-Page) falha fechado sem criar tentativa 2 falsa.
func TestObservadorCIRegressoesR4(t *testing.T) {
	ctx := context.Background()

	t.Run("S1-mr-parcial-mesmo-sha-suspende-e-retoma-sem-cancelar", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/50"
		sha := "aaaa5050aaaa5050aaaa5050aaaa5050aaaa5050"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		mrParcial := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			parcial := mrParcial
			mu.Unlock()
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/50"):
				if parcial {
					// MR parcial com mesmo SHA e sem head_pipeline!
					fmt.Fprintf(w, `{"iid":50,"sha":"%s","web_url":"%s"}`, sha, mrURL)
					return
				}
				fmt.Fprintf(w, `{"iid":50,"sha":"%s","web_url":"%s","head_pipeline":{"id":200,"sha":"%s","status":"running","source":"merge_request_event"}}`, sha, mrURL, sha)
			case strings.Contains(r.URL.Path, "/pipelines/200/jobs"):
				w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
			}
		}))
		defer srv.Close()

		// Ciclo 1: destino ocupado -> grava 501 pendente.
		obs1 := &enriquecer.ObservadorCI{
			St:     st,
			Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error {
				return fmt.Errorf("%w: ocupado", enriquecer.ErrCIPreEnvio)
			},
		}
		_ = obs1.Ciclo(ctx)

		// Ciclo 2: MR parcial (mesmo SHA, sem head_pipeline) -> suspende sem cancelar!
		mu.Lock()
		mrParcial = true
		mu.Unlock()
		var entregues int
		obs2 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregues++; return nil },
		}
		if err := obs2.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 2 parcial: %v", err)
		}
		if entregues != 0 {
			t.Fatalf("S1: ciclo 2 parcial deveria suspender, entregou %d", entregues)
		}

		// Ciclo 3: pipeline 200 volta confirmada e destino livre -> entrega exatamente 1 vez!
		mu.Lock()
		mrParcial = false
		mu.Unlock()
		if err := obs2.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 recuperado: %v", err)
		}
		if entregues != 1 {
			t.Fatalf("S1: ciclo 3 deveria retomar e entregar 1 vez, entregou %d", entregues)
		}
	})

	t.Run("S3-gitlab-sobreposicao-paginas-nao-cria-tentativa-2", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/51"
		sha := "bbbb5151bbbb5151bbbb5151bbbb5151bbbb5151"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/51"):
				fmt.Fprintf(w, `{"iid":51,"sha":"%s","web_url":"%s","head_pipeline":{"id":510,"sha":"%s","status":"running","source":"merge_request_event"}}`, sha, mrURL, sha)
			case strings.Contains(r.URL.Path, "/pipelines/510/jobs"):
				if r.URL.Query().Get("page") == "1" {
					w.Header().Set("X-Next-Page", "2")
				}
				// Ambas as páginas devolvem o mesmo job id=501!
				w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
			}
		}))
		defer srv.Close()

		var avisos int
		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { avisos++; return nil },
		}
		if err := obs.Ciclo(ctx); err == nil {
			t.Fatal("S3: sobreposição de páginas GitLab deveria falhar fechado")
		}
		if avisos != 0 {
			t.Fatalf("S3: sobreposição não deveria emitir aviso, emitiu %d", avisos)
		}
		sinais, _ := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{MRIID: 51})
		if len(sinais) != 0 {
			t.Fatalf("S3: não deveria gravar sinal com tentativa falsa: %+v", sinais)
		}
	})
}

// Regressão B1 (R7): continuidade de falhas obrigatórias confirmadas após reinício do observador,
// exigindo tentativa posterior concluída com êxito nas duas leituras no mesmo contexto (dono, máquina, SHA, pipeline).
func TestObservadorCIRegressoesR7(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-reinicio-com-listagem-parcial-omite-job-falhado-nao-aceita", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/60"
		sha := "cccc6060cccc6060cccc6060cccc6060cccc6060"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		fase := 1
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			f := fase
			mu.Unlock()
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/60"):
				if f == 1 {
					fmt.Fprintf(w, `{"iid":60,"sha":"%s","web_url":"%s","head_pipeline":{"id":600,"sha":"%s","status":"failed","source":"merge_request_event"}}`, sha, mrURL, sha)
				} else {
					fmt.Fprintf(w, `{"iid":60,"sha":"%s","web_url":"%s","head_pipeline":{"id":600,"sha":"%s","status":"success","source":"merge_request_event"}}`, sha, mrURL, sha)
				}
			case strings.Contains(r.URL.Path, "/pipelines/600/jobs"):
				if f == 1 {
					w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
				} else {
					// Listagem parcial pós-reinício omite unit 501!
					w.Write([]byte(`[{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`))
				}
			case strings.Contains(r.URL.Path, "/jobs/502/trace"):
				w.Write([]byte("🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		var entregues int
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregues++; return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if entregues != 1 {
			t.Fatalf("Ciclo 1: esperado 1 entrega, houve %d", entregues)
		}

		// Recria o observador sobre o mesmo PostgreSQL com resposta parcial omitindo unit.
		mu.Lock()
		fase = 2
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{
			St:     st,
			Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
		}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 60})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B1 reinício parcial: esperado inconclusivo, veio %+v", met.Observacoes)
		}
	})

	t.Run("B1-reinicio-retry-verde-em-ambas-leituras-aceita-e-some-na-confirmacao-recusa", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/61"
		sha := "cccc6161cccc6161cccc6161cccc6161cccc6161"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		fase := 1
		jobsChamadasFase2 := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			f := fase
			mu.Unlock()
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/61"):
				if f == 1 {
					fmt.Fprintf(w, `{"iid":61,"sha":"%s","web_url":"%s","head_pipeline":{"id":610,"sha":"%s","status":"failed","source":"merge_request_event"}}`, sha, mrURL, sha)
				} else {
					fmt.Fprintf(w, `{"iid":61,"sha":"%s","web_url":"%s","head_pipeline":{"id":610,"sha":"%s","status":"success","source":"merge_request_event"}}`, sha, mrURL, sha)
				}
			case strings.Contains(r.URL.Path, "/pipelines/610/jobs"):
				if f == 1 {
					w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
				} else if f == 2 {
					mu.Lock()
					jobsChamadasFase2++
					n := jobsChamadasFase2
					mu.Unlock()
					if n == 1 {
						w.Write([]byte(`[
							{"id":503,"name":"unit","status":"success","allow_failure":false,"retried":false},
							{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}
						]`))
					} else {
						// Confirmação pós-trace omite unit 503 -> deve recusar!
						w.Write([]byte(`[{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`))
					}
				} else {
					// Ambas leituras trazem unit 503 success + check-quality 502 success -> aceita!
					w.Write([]byte(`[
						{"id":503,"name":"unit","status":"success","allow_failure":false,"retried":false},
						{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}
					]`))
				}
			case strings.Contains(r.URL.Path, "/jobs/502/trace"):
				w.Write([]byte("🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}

		// Fase 2: unit 503 aparece na 1ª leitura mas some na confirmação pós-trace -> inconclusivo!
		mu.Lock()
		fase = 2
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 61})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B1 confirmação omitindo unit: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// Fase 3: ambas leituras confirmam unit 503 success -> aceita!
		mu.Lock()
		fase = 3
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 61})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B1 retry verde em ambas leituras: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("B1-novo-head-e-outra-maquina-isolados", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/62"
		shaA := "cccc6262aaaa6262aaaa6262aaaa6262aaaa6262"
		shaB := "cccc6262bbbb6262bbbb6262bbbb6262bbbb6262"

		ctxA := central.ComMaquina(ctx, central.MaquinaLocal{Chave: "maq-a", Hostname: "host-a"})
		ctxB := central.ComMaquina(ctx, central.MaquinaLocal{Chave: "maq-b", Hostname: "host-b"})
		_, _ = st.AssinarCI(ctxA, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})
		_, _ = st.AssinarCI(ctxB, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c2"})

		var mu sync.Mutex
		shaAtual := shaA
		pidAtual := int64(620)
		statusAtual := "failed"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			s, p, stP := shaAtual, pidAtual, statusAtual
			mu.Unlock()
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/62"):
				fmt.Fprintf(w, `{"iid":62,"sha":"%s","web_url":"%s","head_pipeline":{"id":%d,"sha":"%s","status":"%s","source":"merge_request_event"}}`, s, mrURL, p, s, stP)
			case strings.Contains(r.URL.Path, "/jobs") && !strings.Contains(r.URL.Path, "/trace"):
				if stP == "failed" {
					w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
				} else {
					w.Write([]byte(`[{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}]`))
				}
			case strings.Contains(r.URL.Path, "/jobs/502/trace"):
				w.Write([]byte("🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		// Máquina A grava falha 501 em SHA_A / pipeline 620.
		obsA := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: func(context.Context, central.AvisoCI) error { return nil }}
		if err := obsA.Ciclo(ctxA); err != nil {
			t.Fatalf("Ciclo maq-a SHA_A: %v", err)
		}

		// Máquina B na mesma MR/SHA_A/pipeline 620 não é bloqueada pela falha da Máquina A.
		mu.Lock()
		statusAtual = "success"
		mu.Unlock()
		obsB := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obsB.Ciclo(ctxB); err != nil {
			t.Fatalf("Ciclo maq-b SHA_A: %v", err)
		}

		// Novo head SHA_B / pipeline 621 na Máquina A também aceita sem ser bloqueado por SHA_A.
		mu.Lock()
		shaAtual = shaB
		pidAtual = 621
		statusAtual = "success"
		mu.Unlock()
		if err := obsA.Ciclo(ctxA); err != nil {
			t.Fatalf("Ciclo maq-a SHA_B: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctxA, central.FiltroMetricasCI{MRIID: 62})
		aceitasB := 0
		for _, o := range met.Observacoes {
			if o.SHA == shaB && o.EstadoAceite == central.EstadoAceiteAceita {
				aceitasB++
			}
		}
		if aceitasB == 0 {
			t.Fatalf("B1 novo head SHA_B deveria aceitar, observacoes=%+v", met.Observacoes)
		}
	})
}

// Regressão B1 e S1 (R8): simetria da confirmação de duas leituras paginadas no GitHub e
// leitura de falhas persistidas sem efeitos colaterais preservando estado terminal e duração em push.
func TestObservadorCIRegressoesR8(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-github-confirmacao-duas-leituras-recusa-retry-falhado-e-aceita-verde", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/70"
		sha := "dddd7070dddd7070dddd7070dddd7070dddd7070"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		fase := 1
		prCallsFase2 := 0
		checksCallsFase2 := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			f := fase
			mu.Unlock()
			switch {
			case strings.HasSuffix(r.URL.Path, "/pulls/70"):
				if f == 2 {
					mu.Lock()
					prCallsFase2++
					mu.Unlock()
				}
				fmt.Fprintf(w, `{"number":70,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
			case strings.Contains(r.URL.Path, "/check-runs"):
				if f == 1 {
					w.Write([]byte(`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","html_url":"https://github.com/BasisTI/app/runs/501","app":{"id":20},"check_suite":{"id":1020}}]}`))
					return
				}
				if f == 2 {
					mu.Lock()
					checksCallsFase2++
					n := checksCallsFase2
					mu.Unlock()
					if n == 1 {
						w.Write([]byte(`{"total_count":1,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`))
					} else {
						// Na 2ª leitura após revalidação do PR, check ativo voltou a falhar (503 failure)!
						w.Write([]byte(`{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`))
					}
					return
				}
				// Fase 3: ambas leituras retornam 504 success -> deve aceitar!
				w.Write([]byte(`{"total_count":1,"check_runs":[{"id":504,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`))
			}
		}))
		defer srv.Close()

		var entregues int
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregues++; return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if entregues != 1 {
			t.Fatalf("Ciclo 1: esperado 1 entrega, houve %d", entregues)
		}

		// Fase 2 (recria observador): 1ª leitura 502 success, 2ª leitura 503 failure -> NÃO pode aceitar!
		mu.Lock()
		fase = 2
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		if prCallsFase2 != 2 || checksCallsFase2 != 2 {
			t.Fatalf("B1 GitHub: esperado 2 leituras de PR e 2 de check-runs, houve pr=%d checks=%d", prCallsFase2, checksCallsFase2)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 70})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B1 GitHub: esperado inconclusivo quando 2ª leitura falha, veio %+v", met.Observacoes)
		}

		// Fase 3 (controle positivo): ambas leituras 504 success -> aceita!
		mu.Lock()
		fase = 3
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 70})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B1 GitHub positivo: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("S1-gitlab-push-durante-revalidacao-preserva-reprovada-e-duracao", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://gitlab.example/basis/app/-/merge_requests/71"
		shaA := "dddd7171aaaa7171aaaa7171aaaa7171aaaa7171"
		shaB := "dddd7171bbbb7171bbbb7171bbbb7171bbbb7171"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "c1"})

		var mu sync.Mutex
		fase := 1
		mrCallsFase2 := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			f := fase
			mu.Unlock()
			switch {
			case strings.Contains(r.URL.Path, "/merge_requests/71"):
				if f == 1 {
					fmt.Fprintf(w, `{"iid":71,"sha":"%s","web_url":"%s","head_pipeline":{"id":710,"sha":"%s","status":"failed","source":"merge_request_event","created_at":"2026-12-13T18:00:00Z","finished_at":"2026-12-13T18:02:00Z"}}`, shaA, mrURL, shaA)
					return
				}
				mu.Lock()
				mrCallsFase2++
				n := mrCallsFase2
				mu.Unlock()
				if n == 1 {
					fmt.Fprintf(w, `{"iid":71,"sha":"%s","web_url":"%s","head_pipeline":{"id":710,"sha":"%s","status":"success","source":"merge_request_event","created_at":"2026-12-13T18:00:00Z","finished_at":"2026-12-13T18:03:00Z"}}`, shaA, mrURL, shaA)
				} else {
					// Push durante a revalidação pós-trace: head mudou para shaB!
					fmt.Fprintf(w, `{"iid":71,"sha":"%s","web_url":"%s","head_pipeline":{"id":711,"sha":"%s","status":"running","source":"merge_request_event"}}`, shaB, mrURL, shaB)
				}
			case strings.Contains(r.URL.Path, "/pipelines/710/jobs"):
				if f == 1 {
					w.Write([]byte(`[{"id":501,"name":"unit","status":"failed","allow_failure":false,"failure_reason":"script_failure","retried":false}]`))
				} else {
					w.Write([]byte(`[
						{"id":503,"name":"unit","status":"success","allow_failure":false,"retried":false},
						{"id":502,"name":"check-quality","status":"success","allow_failure":false,"retried":false}
					]`))
				}
			case strings.Contains(r.URL.Path, "/jobs/502/trace"):
				w.Write([]byte("🎯 Targets para quality check: [app]\n✅ [Quality] OK: app\nJob succeeded\n"))
			}
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { return nil },
		}
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		metAntes, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 71})
		if len(metAntes.Observacoes) != 1 || metAntes.Observacoes[0].EstadoAceite != central.EstadoAceiteReprovada || metAntes.Observacoes[0].DuracaoTotalS == nil || *metAntes.Observacoes[0].DuracaoTotalS != 120 {
			t.Fatalf("Ciclo 1: esperado reprovada com duração 120s, veio %+v", metAntes.Observacoes)
		}

		// Fase 2: push para shaB durante revalidação pós-trace -> descarta aceite sem alterar obs de shaA!
		mu.Lock()
		fase = 2
		mu.Unlock()
		if err := obs.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 2 push: %v", err)
		}
		metDepois, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{MRIID: 71})
		if len(metDepois.Observacoes) != 1 || metDepois.Observacoes[0].EstadoAceite != central.EstadoAceiteReprovada || metDepois.Observacoes[0].DuracaoTotalS == nil || *metDepois.Observacoes[0].DuracaoTotalS != 120 {
			t.Fatalf("S1 push durante revalidação: observação anterior deveria permanecer reprovada com 120s, veio %+v", metDepois.Observacoes)
		}
	})
}

// Regressão B1 e B2 (R9): identidade completa por produtor/suite no GitHub (sem confundir homônimos
// com retry), exigência do conjunto completo de obrigatórios declarados mesmo se ausentes nas duas
// leituras e igualdade exata dos conjuntos efetivos entre a 1ª e a 2ª leitura.
func TestObservadorCIRegressoesR9(t *testing.T) {
	ctx := context.Background()

	const (
		checkUnitApp20OK   = `{"id":600,"name":"unit","status":"completed","conclusion":"success","app":{"id":20,"slug":"ci-app"},"check_suite":{"id":1020}}`
		checkLintApp20OK   = `{"id":601,"name":"lint","status":"completed","conclusion":"success","app":{"id":20,"slug":"ci-app"},"check_suite":{"id":1020}}`
		checkDocsApp20OK   = `{"id":602,"name":"docs","status":"completed","conclusion":"success","app":{"id":20,"slug":"ci-app"},"check_suite":{"id":1020}}`
		checkUnitApp30Fail = `{"id":599,"name":"unit","status":"completed","conclusion":"failure","app":{"id":30,"slug":"outro-app"},"check_suite":{"id":1030}}`
		checkUnitApp20Fail = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20,"slug":"ci-app"},"check_suite":{"id":1020}}`
		checkUnitApp30OK   = `{"id":605,"name":"unit","status":"completed","conclusion":"success","app":{"id":30,"slug":"outro-app"},"check_suite":{"id":1030}}`
		checkUnitApp20R2OK = `{"id":606,"name":"unit","status":"completed","conclusion":"success","app":{"id":20,"slug":"ci-app"},"check_suite":{"id":1020}}`
	)

	rodarCenario := func(t *testing.T, mrIID int, resp1, resp2 string, esperado string) {
		t.Helper()
		st := abrirStoreCI(t)
		mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", mrIID)
		sha := fmt.Sprintf("eeee%04deeee%04deeee%04deeee%04deeee%04d", mrIID, mrIID, mrIID, mrIID, mrIID)
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{
			MRURL:            mrURL,
			Assinante:        "c1",
			JobsObrigatorios: "unit,lint",
		})
		var chamadas atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", mrIID)) {
				fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, mrIID, mrURL, sha)
				return
			}
			if chamadas.Add(1) == 1 {
				w.Write([]byte(resp1))
				return
			}
			w.Write([]byte(resp2))
		}))
		defer srv.Close()

		obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: mrIID})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != esperado {
			t.Fatalf("MR #%d: esperado %q, veio %+v", mrIID, esperado, met.Observacoes)
		}
	}

	t.Run("B1-obrigatorio-desaparece-na-segunda-leitura", func(t *testing.T) {
		rodarCenario(t, 80,
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20OK, checkLintApp20OK),
			fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, checkUnitApp20OK),
			central.EstadoAceiteInconclusivo,
		)
	})

	t.Run("B1-troca-de-identidade-mantendo-total-count", func(t *testing.T) {
		rodarCenario(t, 81,
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20OK, checkLintApp20OK),
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20OK, checkDocsApp20OK),
			central.EstadoAceiteInconclusivo,
		)
	})

	t.Run("B1-obrigatorio-declarado-ausente-nas-duas-leituras", func(t *testing.T) {
		rodarCenario(t, 82,
			fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, checkUnitApp20OK),
			fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, checkUnitApp20OK),
			central.EstadoAceiteInconclusivo,
		)
	})

	t.Run("B1-reordenacao-estavel-aceita", func(t *testing.T) {
		rodarCenario(t, 83,
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20OK, checkLintApp20OK),
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkLintApp20OK, checkUnitApp20OK),
			central.EstadoAceiteAceita,
		)
	})

	t.Run("B2-homonimo-falhado-de-outro-app-nao-e-ocultado-por-id-maior", func(t *testing.T) {
		rodarCenario(t, 84,
			fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20OK, checkLintApp20OK),
			fmt.Sprintf(`{"total_count":3,"check_runs":[%s,%s,%s]}`, checkUnitApp20OK, checkLintApp20OK, checkUnitApp30Fail),
			central.EstadoAceiteInconclusivo,
		)
	})

	t.Run("B2-outro-produtor-nao-resolve-falha-persistida-e-retry-legitimo-resolve", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/85"
		sha := "eeee8585eeee8585eeee8585eeee8585eeee8585"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{
			MRURL:            mrURL,
			Assinante:        "c1",
			JobsObrigatorios: "unit,lint",
		})

		var mu sync.Mutex
		fase := 1
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			f := fase
			mu.Unlock()
			if strings.HasSuffix(r.URL.Path, "/pulls/85") {
				fmt.Fprintf(w, `{"number":85,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			switch f {
			case 1:
				fmt.Fprintf(w, `{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20Fail, checkLintApp20OK)
			case 2:
				// Após reinício: apenas unit 605 verde do app 30 (produtor distinto!) -> NÃO pode resolver app 20!
				fmt.Fprintf(w, `{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp30OK, checkLintApp20OK)
			case 3:
				// Retry legítimo do mesmo app 20 / suite 1020 + lint 601 estáveis nas duas leituras -> aceita!
				fmt.Fprintf(w, `{"total_count":2,"check_runs":[%s,%s]}`, checkUnitApp20R2OK, checkLintApp20OK)
			}
		}))
		defer srv.Close()

		var avisos []central.AvisoCI
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(_ context.Context, av central.AvisoCI) error { avisos = append(avisos, av); return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if len(avisos) != 1 || avisos[0].Sinal.Job != "unit" || avisos[0].Sinal.Produtor != "app:20|suite:1020" {
			t.Fatalf("Ciclo 1: esperado 1 aviso para job=unit produtor=app:20|suite:1020, veio %+v", avisos)
		}

		// Fase 2 (recria observador): app 30 verde NÃO resolve falha do app 20!
		mu.Lock()
		fase = 2
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 85})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B2 outro produtor: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// Fase 3: retry legítimo do mesmo produtor app 20 / suite 1020 -> aceita!
		mu.Lock()
		fase = 3
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 85})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B2 retry legítimo: esperado aceita, veio %+v", met.Observacoes)
		}
	})
}

// Regressão B1 e S1 (R10): dedup imutável por job_id independente de transições em metadados
// opcionais (external_id, app) nas duas direções, e entrega exata pelo nome literal (inclusive com colchetes).
func TestObservadorCIRegressoesR10(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-transicoes-de-metadados-opcionais-mesmo-job-id-nao-duplicam-aviso", func(t *testing.T) {
		casos := []struct {
			nome  string
			mrIID int
			resp1 string
			resp2 string
		}{
			{
				nome:  "external_id-X-para-vazio",
				mrIID: 90,
				resp1: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"X","app":{"id":20},"check_suite":{"id":1020}}]}`,
				resp2: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "external_id-vazio-para-X",
				mrIID: 91,
				resp1: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`,
				resp2: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"X","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "app-ausente-para-app-20",
				mrIID: 92,
				resp1: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","check_suite":{"id":1020}}]}`,
				resp2: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "app-20-para-app-ausente",
				mrIID: 93,
				resp1: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`,
				resp2: `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","check_suite":{"id":1020}}]}`,
			},
		}
		for _, tc := range casos {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("ffff%04dffff%04dffff%04dffff%04dffff%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a"})

				var mu sync.Mutex
				respAtual := tc.resp1
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					body := respAtual
					mu.Unlock()
					w.Write([]byte(body))
				}))
				defer srv.Close()

				var entregues []central.AvisoCI
				obs1 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(_ context.Context, av central.AvisoCI) error { entregues = append(entregues, av); return nil },
				}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}
				if len(entregues) != 1 {
					t.Fatalf("Ciclo 1: esperado 1 entrega, houve %d", len(entregues))
				}

				// Recria ObservadorCI sobre a mesma store com a variação de metadados mantendo ID 501.
				mu.Lock()
				respAtual = tc.resp2
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(_ context.Context, av central.AvisoCI) error { entregues = append(entregues, av); return nil },
				}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2: %v", err)
				}
				if len(entregues) != 1 {
					t.Fatalf("B1 %s: mesmo job_id 501 não pode gerar 2º aviso, houve %d entregas", tc.nome, len(entregues))
				}
				sinais, _ := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(sinais) != 1 || sinais[0].JobID != 501 || sinais[0].Job != "unit" {
					t.Fatalf("B1 %s: esperado 1 sinal para job_id=501 job=unit, veio %+v", tc.nome, sinais)
				}
			})
		}
	})

	t.Run("S1-nome-literal-com-colchetes-entrega-apenas-assinante-correspondente", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/95"
		sha := "ffff9595ffff9595ffff9595ffff9595ffff9595"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit [linux]"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		bodyChecks := `{"total_count":1,"check_runs":[{"id":501,"name":"unit [linux]","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/95") {
				fmt.Fprintf(w, `{"number":95,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := bodyChecks
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		porAssinante := map[string][]central.AvisoCI{}
		entregar := func(_ context.Context, av central.AvisoCI) error {
			porAssinante[av.Assinante] = append(porAssinante[av.Assinante], av)
			return nil
		}

		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if len(porAssinante["a"]) != 1 || porAssinante["a"][0].Sinal.Job != "unit [linux]" || porAssinante["a"][0].Sinal.Produtor != "app:20|suite:1020" {
			t.Fatalf("S1: assinante a deveria receber 1 aviso literal 'unit [linux]', veio %+v", porAssinante["a"])
		}
		if len(porAssinante["b"]) != 0 {
			t.Fatalf("S1: assinante b (filtro 'unit') não deveria receber 'unit [linux]', veio %+v", porAssinante["b"])
		}

		// Reinício com o mesmo ID 501 não duplica para a nem entrega para b.
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs2.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 2 reinício: %v", err)
		}
		if len(porAssinante["a"]) != 1 || len(porAssinante["b"]) != 0 {
			t.Fatalf("S1 reinício: esperado a=1 b=0, veio a=%d b=%d", len(porAssinante["a"]), len(porAssinante["b"]))
		}

		// Falha literal de 'unit' (ID 502) entrega apenas para b.
		mu.Lock()
		bodyChecks = `{"total_count":2,"check_runs":[{"id":501,"name":"unit [linux]","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		if err := obs2.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 unit literal: %v", err)
		}
		if len(porAssinante["a"]) != 1 || len(porAssinante["b"]) != 1 || porAssinante["b"][0].Sinal.Job != "unit" {
			t.Fatalf("S1 controle unit: esperado a=1 b=1(unit), veio a=%+v b=%+v", porAssinante["a"], porAssinante["b"])
		}
	})
}

// Regressão B1 (R11): regra conservadora para check-runs simultâneos/independentes no GitHub
// (mesmo app e suíte com external_id distintos, iguais sobrepostos, ausentes sem prova temporal,
// em curso, dois verdes permutados e retry sequencial legítimo).
func TestObservadorCIRegressoesR11(t *testing.T) {
	ctx := context.Background()

	type cenario struct {
		nome             string
		mrIID            int
		resp1            string
		resp2            string
		esperadoEstado   string
		esperadoSinais   int
		esperadoJobIDSig int64
	}
	casos := []cenario{
		{
			nome:             "external_id-distinto-sobreposto-501-falho-502-verde",
			mrIID:            101,
			resp1:            `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado:   central.EstadoAceiteReprovada,
			esperadoSinais:   1,
			esperadoJobIDSig: 501,
		},
		{
			nome:           "external_id-distinto-501-em-curso-502-verde",
			mrIID:          102,
			resp1:          `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"in_progress","external_id":"linux","started_at":"2026-12-13T10:00:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado: central.EstadoAceitePendente,
			esperadoSinais: 0,
		},
		{
			nome:             "mesmo-external_id-sobreposto-501-falho-502-verde",
			mrIID:            103,
			resp1:            `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado:   central.EstadoAceiteReprovada,
			esperadoSinais:   1,
			esperadoJobIDSig: 501,
		},
		{
			nome:             "ausente-external_id-sem-timestamps-sem-prova-substituicao",
			mrIID:            104,
			resp1:            `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado:   central.EstadoAceiteReprovada,
			esperadoSinais:   1,
			esperadoJobIDSig: 501,
		},
		{
			nome:           "dois-verdes-simultaneos-com-permutacao-aceita",
			mrIID:          105,
			resp1:          `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			resp2:          `{"total_count":2,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado: central.EstadoAceiteAceita,
			esperadoSinais: 0,
		},
		{
			nome:           "retry-sequencial-legitimo-mesmo-external_id-aceita",
			mrIID:          106,
			resp1:          `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:03:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			esperadoEstado: central.EstadoAceiteAceita,
			esperadoSinais: 0,
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			st := abrirStoreCI(t)
			mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
			sha := fmt.Sprintf("1111%04d1111%04d1111%04d1111%04d1111%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
			_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{
				MRURL:            mrURL,
				Assinante:        "a",
				JobsObrigatorios: "unit",
			})

			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
					fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
					return
				}
				if calls.Add(1) > 1 && tc.resp2 != "" {
					w.Write([]byte(tc.resp2))
					return
				}
				w.Write([]byte(tc.resp1))
			}))
			defer srv.Close()

			var entregues []central.AvisoCI
			obs1 := &enriquecer.ObservadorCI{
				St:       st,
				Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
				Entregar: func(_ context.Context, av central.AvisoCI) error { entregues = append(entregues, av); return nil },
			}
			if err := obs1.Ciclo(ctx); err != nil {
				t.Fatalf("Ciclo 1: %v", err)
			}
			// Recria observador e executa 2º ciclo para validar estabilidade e ausência de duplicação.
			obs2 := &enriquecer.ObservadorCI{
				St:       st,
				Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
				Entregar: func(_ context.Context, av central.AvisoCI) error { entregues = append(entregues, av); return nil },
			}
			if err := obs2.Ciclo(ctx); err != nil {
				t.Fatalf("Ciclo 2: %v", err)
			}
			met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
			if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != tc.esperadoEstado {
				t.Fatalf("%s: esperado estado %q, veio %+v", tc.nome, tc.esperadoEstado, met.Observacoes)
			}
			sinais, _ := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
			if len(sinais) != tc.esperadoSinais || len(entregues) != tc.esperadoSinais {
				t.Fatalf("%s: esperado %d sinal/entrega, veio sinais=%d entregas=%d", tc.nome, tc.esperadoSinais, len(sinais), len(entregues))
			}
			if tc.esperadoJobIDSig > 0 && sinais[0].JobID != tc.esperadoJobIDSig {
				t.Fatalf("%s: esperado sinal para job_id=%d, veio %d", tc.nome, tc.esperadoJobIDSig, sinais[0].JobID)
			}
		})
	}
}

// Regressão B1, B2 e S1 (R12): histórico individual por falha (sem reduzir por maior ID),
// entrega independente de todas as falhas simultâneas a múltiplos assinantes, e check independente
// verde de ID menor não bloqueando aceite após retry legítimo.
func TestObservadorCIRegressoesR12(t *testing.T) {
	ctx := context.Background()

	const (
		win500OK   = `{"id":500,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}`
		lin501Fail = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`
		win502OK   = `{"id":502,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}`
		win502Fail = `{"id":502,"name":"unit","status":"completed","conclusion":"failure","external_id":"windows","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}`
		and502Fail = `{"id":502,"name":"unit","status":"completed","conclusion":"failure","external_id":"android","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}`
		lin503OK   = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}`
	)

	t.Run("B1-omissao-apos-reinicio-com-check-alheio-id-maior-nao-aceita", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/110"
		sha := "1212110012121100121211001212110012121100"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, lin501Fail, win502OK)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/110") {
				fmt.Fprintf(w, `{"number":110,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregas++; return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if entregas != 2 {
			t.Fatalf("Ciclo 1: esperado 2 entregas (a e b para 501), houve %d", entregas)
		}

		// Reinício: ambas leituras trazem apenas windows 502 verde (omite linux 501) -> inconclusivo!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, win502OK)
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 110})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B1 omit: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// Controle positivo: retry real linux 503 posterior + windows 502 -> aceita!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, win502OK, lin503OK)
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 retry real: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 110})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B1 retry real: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("B2-duas-falhas-simultaneas-entregam-quatro-avisos-em-ambos-sentidos", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			c2    string
		}{
			{"linux-e-windows", 111, win502Fail},
			{"linux-e-android-ordem-inversa", 112, and502Fail},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1212%04d1212%04d1212%04d1212%04d1212%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, lin501Fail, tc.c2)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					w.Write([]byte(body))
				}))
				defer srv.Close()

				entregas := map[string]int{}
				obs1 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(_ context.Context, av central.AvisoCI) error {
						entregas[fmt.Sprintf("%s:%d", av.Assinante, av.Sinal.JobID)]++
						return nil
					},
				}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}
				for _, k := range []string{"a:501", "a:502", "b:501", "b:502"} {
					if entregas[k] != 1 {
						t.Fatalf("B2 %s: esperado 1 entrega para %s, entregas=%+v", tc.nome, k, entregas)
					}
				}
				// Reinício: 0 novas entregas e 0 pendências.
				obs2 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(_ context.Context, av central.AvisoCI) error {
						entregas[fmt.Sprintf("%s:%d", av.Assinante, av.Sinal.JobID)]++
						return nil
					},
				}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2 reinício: %v", err)
				}
				if len(entregas) != 4 || entregas["a:501"]+entregas["a:502"]+entregas["b:501"]+entregas["b:502"] != 4 {
					t.Fatalf("B2 %s reinício: esperado exatamente 4 entregas totais, veio %+v", tc.nome, entregas)
				}
			})
		}
	})

	t.Run("S1-check-independente-verde-de-id-menor-ou-maior-aceita-apos-retry-valido", func(t *testing.T) {
		for _, tc := range []struct {
			nome     string
			mrIID    int
			winCheck string
		}{
			{"retryBaixo-id-500", 113, win500OK},
			{"retryAlto-id-502", 114, win502OK},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1212%04d1212%04d1212%04d1212%04d1212%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, tc.winCheck, lin501Fail)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				obs1 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error { return nil },
				}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}

				// Reinício + retry válido linux 503 mantendo winCheck (500 ou 502) e 501 na lista -> aceita!
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":3,"check_runs":[%s,%s,%s]}`, tc.winCheck, lin501Fail, lin503OK)
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2 retry: %v", err)
				}
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("S1 %s: esperado aceita, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})
}

// Regressão B1, B2 e S1 (R13): histórico completo de check-runs em ci_check (inclusive verdes e em
// curso) reconstruindo cadeias individuais com histórico de simultaneidade após reinício, impedindo
// verde independente de resolver falha omitida, impedindo um único sucesso de resolver duas falhas
// sobrepostas e enriquecendo metadados tardios sem duplicar entregas.
func TestObservadorCIRegressoesR13(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-sem-horarios-verde-ja-visto-independente-nao-resolve-falha-omitida", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/120"
		sha := "1313120013131200131312001313120013131200"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/120") {
				fmt.Fprintf(w, `{"number":120,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregas++; return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if entregas != 2 {
			t.Fatalf("Ciclo 1: esperado 2 entregas para 501, houve %d", entregas)
		}

		// Reinício: omite 501 e devolve somente 502 verde já visto junto com 501 no lote 1 -> inconclusivo!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 120})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B1 semTempo: verde já visto independente não pode aceitar, veio %+v", met.Observacoes)
		}

		// Controle positivo: novo retry 503 (lote posterior) resolve 501 -> aceita!
		mu.Lock()
		body = `{"total_count":2,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}},{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 novo retry: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 120})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B1 semTempo novo retry 503: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("B2-dupla-falha-sobreposta-um-sucesso-nao-resolve-ambas-e-dois-sucessos-resolvem", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/121"
		sha := "1313121013131210131312101313121013131210"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		const (
			f501 = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`
			f502 = `{"id":502,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:01Z","completed_at":"2026-12-13T10:02:00Z","app":{"id":20},"check_suite":{"id":1020}}`
			s503 = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}`
			s504 = `{"id":504,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:02Z","completed_at":"2026-12-13T10:12:30Z","app":{"id":20},"check_suite":{"id":1020}}`
		)

		var mu sync.Mutex
		body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501, f502)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/121") {
				fmt.Fprintf(w, `{"number":121,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		obs1 := &enriquecer.ObservadorCI{
			St:       st,
			Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
			Entregar: func(context.Context, central.AvisoCI) error { entregas++; return nil },
		}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1: %v", err)
		}
		if entregas != 4 {
			t.Fatalf("Ciclo 1 duplaOmitida: esperado 4 entregas, houve %d", entregas)
		}

		// Reinício: somente UM sucesso 503 posterior -> resolve só 1 cadeia, outra segue falhada -> inconclusivo!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, s503)
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 121})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("B2 duplaOmitida 1 sucesso: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// Com DOIS sucessos posteriores 503 e 504 -> ambas cadeias resolvidas -> aceita!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, s503, s504)
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 dois sucessos: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 121})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B2 duplaOmitida 2 sucessos: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("S1-metadados-tardios-fimTardio-e-extTardio-enriquecem-sem-duplicar-e-aceitam-retry", func(t *testing.T) {
		for _, tc := range []struct {
			nome   string
			mrIID  int
			c1Fail string
		}{
			{
				nome:   "fimTardio",
				mrIID:  122,
				c1Fail: `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","app":{"id":20},"check_suite":{"id":1020}}`,
			},
			{
				nome:   "extTardio",
				mrIID:  123,
				c1Fail: `{"id":501,"name":"unit","status":"completed","conclusion":"failure","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1313%04d1313%04d1313%04d1313%04d1313%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

				const (
					cCompleto = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`
					cRetry503 = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}`
				)

				var mu sync.Mutex
				body := fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, tc.c1Fail)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				// Ciclo 1: falha 501 sem metadado completo -> 1 entrega.
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}
				if entregas != 1 {
					t.Fatalf("Ciclo 1: esperado 1 entrega, houve %d", entregas)
				}

				// Ciclo 2: 501 volta completo -> enriquece sem duplicar entrega!
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, cCompleto)
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2: %v", err)
				}
				if entregas != 1 {
					t.Fatalf("Ciclo 2 %s: enriquecimento não pode duplicar entrega, houve %d", tc.nome, entregas)
				}

				// Ciclo 3: 501 completo + retry 503 verde -> aceita!
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, cCompleto, cRetry503)
				mu.Unlock()
				obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs3.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 3: %v", err)
				}
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("S1 %s: esperado aceita após retry 503, veio %+v", tc.nome, met.Observacoes)
				}
				if entregas != 1 {
					t.Fatalf("S1 %s: esperado 1 única entrega no total, houve %d", tc.nome, entregas)
				}
			})
		}
	})
}

func TestObservadorCIRegressoesR14(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-coexistencia-em-qualquer-lote-ativos-e-coexist-nunca-promove-verde-independente", func(t *testing.T) {
		for _, tc := range []struct {
			nome   string
			mrIID  int
			ciclos []string
		}{
			{
				nome:  "ativos",
				mrIID: 130,
				ciclos: []string{
					// Ciclo 0: 501 em curso
					`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"in_progress","app":{"id":20},"check_suite":{"id":1020}}]}`,
					// Ciclo 1: 501 ainda em curso + 502 já verde (coexistência!)
					`{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"in_progress","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
					// Ciclo 2: 501 falha + 502 verde
					`{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				},
			},
			{
				nome:  "coexist",
				mrIID: 131,
				ciclos: []string{
					// Ciclo 0: 501 falha sozinho
					`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}}]}`,
					// Ciclo 1: 501 falho + 502 verde no mesmo lote (coexistência!)
					`{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20},"check_suite":{"id":1020}},{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				},
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1414%04d1414%04d1414%04d1414%04d1414%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := tc.ciclos[0]
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				for i, cBody := range tc.ciclos {
					mu.Lock()
					body = cBody
					mu.Unlock()
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("%s ciclo %d: %v", tc.nome, i, err)
					}
				}
				if entregas != 2 {
					t.Fatalf("%s: esperado 2 entregas (a/b), houve %d", tc.nome, entregas)
				}

				// Reinício + omissão de 501: só 502 (que coexistiu em lote anterior) presente -> inconclusivo!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obsRestart := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obsRestart.Ciclo(ctx)
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("B1 %s omissão após coexistência: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}

				// Controle positivo: retry legítimo 503 surgindo em lote estritamente posterior -> aceita!
				mu.Lock()
				body = `{"total_count":2,"check_runs":[{"id":502,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}},{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obsRetry := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obsRetry.Ciclo(ctx); err != nil {
					t.Fatalf("B1 %s retry 503: %v", tc.nome, err)
				}
				met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("B1 %s retry 503 posterior: esperado aceita, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})

	t.Run("B2-contradicao-mesmo-id-trocaApp-trocaExt-preserva-falha-e-exige-retry", func(t *testing.T) {
		for _, tc := range []struct {
			nome      string
			mrIID     int
			c2Contrad string
		}{
			{
				nome:      "mesmoID",
				mrIID:     132,
				c2Contrad: `{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`,
			},
			{
				nome:      "trocaApp",
				mrIID:     133,
				c2Contrad: `{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":30},"check_suite":{"id":1020}}`,
			},
			{
				nome:      "trocaExt",
				mrIID:     134,
				c2Contrad: `{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"windows","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1414%04d1414%04d1414%04d1414%04d1414%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				const (
					c1Fail    = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}`
					c3RetryOK = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}`
				)

				var mu sync.Mutex
				body := fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, c1Fail)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				// Ciclo 1: falha confirmada 501 -> 2 entregas (a/b).
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("B2 %s ciclo 1: %v", tc.nome, err)
				}
				if entregas != 2 {
					t.Fatalf("B2 %s ciclo 1: esperado 2 entregas, houve %d", tc.nome, entregas)
				}

				// Ciclo 2 (após reinício): resposta contraditória para o mesmo ID 501 -> NUNCA aceita!
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, tc.c2Contrad)
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obs2.Ciclo(ctx)
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("B2 %s contradição mesmo ID: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}

				// Ciclo 3: retry legítimo posterior 503 (10:10:01 >= 10:05:00):
				// - mesmoID (sem conflito de identidade, apenas status terminal contraditório): aceita!
				// - trocaApp / trocaExt (conflito de identidade monotônico, B1 R16): permanece inconclusivo!
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, c3RetryOK)
				mu.Unlock()
				obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs3.Ciclo(ctx); err != nil {
					t.Fatalf("B2 %s ciclo 3 retry: %v", tc.nome, err)
				}
				met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				esperadoC3 := central.EstadoAceiteInconclusivo
				if tc.nome == "mesmoID" {
					esperadoC3 = central.EstadoAceiteAceita
				}
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != esperadoC3 {
					t.Fatalf("B2 %s ciclo 3 retry 503: esperado %s, veio %+v", tc.nome, esperadoC3, met.Observacoes)
				}
			})
		}
	})

	t.Run("controle-positivo-conclusao-normal-in-progress-para-success-aceita", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/135"
		sha := "1414013514140135141401351414013514140135"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"in_progress","external_id":"linux","started_at":"2026-12-13T10:00:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/135") {
				fmt.Fprintf(w, `{"number":135,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 1 in_progress: %v", err)
		}
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs2.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 2 success: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 135})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("Conclusão normal in_progress->success: esperado aceita, veio %+v", met.Observacoes)
		}
	})
}

func TestObservadorCIRegressoesR15(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-fimConflito-comutativo-em-ambas-ordens-exige-retry-posterior-a-todos-os-fins", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			fim1  string
			fim2  string
		}{
			{nome: "10h05-depois-10h11", mrIID: 140, fim1: "2026-12-13T10:05:00Z", fim2: "2026-12-13T10:11:00Z"},
			{nome: "10h11-depois-10h05", mrIID: 141, fim1: "2026-12-13T10:11:00Z", fim2: "2026-12-13T10:05:00Z"},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1515%04d1515%04d1515%04d1515%04d1515%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := fmt.Sprintf(`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"%s","app":{"id":20},"check_suite":{"id":1020}}]}`, tc.fim1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				entregar := func(context.Context, central.AvisoCI) error { return nil }

				// Ciclo 1: falha 501 com fim1
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}
				// Ciclo 2: mesmo 501 falho com fim2 contraditório
				mu.Lock()
				body = fmt.Sprintf(`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"%s","app":{"id":20},"check_suite":{"id":1020}}]}`, tc.fim2)
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2: %v", err)
				}

				// Ciclo 3a: 503 iniciando em 10:04 (antes de ambos) -> inconclusivo!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:04:00Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obs3a := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obs3a.Ciclo(ctx)
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("%s 503@10:04: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}

				// Ciclo 3b: 504 iniciando em 10:10:01 (entre 10:05 e 10:11) -> inconclusivo em AMBAS as ordens!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":504,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obs3b := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obs3b.Ciclo(ctx)
				met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("%s 504@10:10:01: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}

				// Ciclo 4 (controle positivo): 505 iniciando em 10:11:30 (posterior a TODOS os fins plausíveis) -> aceita!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":505,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:11:30Z","completed_at":"2026-12-13T10:12:30Z","app":{"id":20},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obs4 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs4.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 4: %v", err)
				}
				met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("%s 505@10:11:30: esperado aceita, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})

	t.Run("B1-precisao-subsegundos-e-fuso-na-prova-de-nao-sobreposicao", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/142"
		sha := "1515014215150142151501421515014215150142"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00.100Z","completed_at":"2026-12-13T10:05:00.500Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/142") {
				fmt.Fprintf(w, `{"number":142,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: func(context.Context, central.AvisoCI) error { return nil }}
		_ = obs1.Ciclo(ctx)

		// 503 inicia 100ms ANTES do fim de 501 (10:05:00.400Z < 10:05:00.500Z) -> inconclusivo!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:05:00.400Z","completed_at":"2026-12-13T10:06:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 142})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("Subsegundo sobreposto: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// 504 inicia exatamente no mesmo instante em fuso -03:00 (07:05:00.500-03:00 == 10:05:00.500Z) -> aceita!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":504,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T07:05:00.500-03:00","completed_at":"2026-12-13T07:06:00-03:00","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 3 subsegundo fuso: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 142})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("Subsegundo fuso -03:00 posterior: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("S1-produtor-por-componentes-appTarde-suiteTarde-appOmitido-suiteOmitida", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			c1    string
			c2    string
			c3    string
		}{
			{
				nome:  "appTarde",
				mrIID: 143,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"in_progress","check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				c3:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "suiteTarde",
				mrIID: 144,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"in_progress","app":{"id":20}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				c3:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "appOmitido",
				mrIID: 145,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","check_suite":{"id":1020}}]}`,
				c3:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "suiteOmitida",
				mrIID: 146,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20}}]}`,
				c3:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1515%04d1515%04d1515%04d1515%04d1515%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := tc.c1
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				for i, c := range []string{tc.c1, tc.c2, tc.c3} {
					mu.Lock()
					body = c
					mu.Unlock()
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("S1 %s ciclo %d: %v", tc.nome, i+1, err)
					}
					if i >= 1 {
						met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
						if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
							t.Fatalf("S1 %s ciclo %d: esperado aceita, veio %+v", tc.nome, i+1, met.Observacoes)
						}
					}
				}
			})
		}
	})

	t.Run("S2-instantes-equivalentes-Z-plus00-fuso-preservam-aceite-e-alteracao-real-marca-conflito", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/147"
		sha := "1515014715150147151501471515014715150147"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"in_progress","started_at":"2026-12-13T10:00:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/147") {
				fmt.Fprintf(w, `{"number":147,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		// Ciclo 1: em andamento com Z
		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs1.Ciclo(ctx)

		// Ciclo 2: concluído com Z -> aceita
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs2.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 147})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("S2 ciclo 2: esperado aceita, veio %+v", met.Observacoes)
		}

		// Ciclo 3: mesmo instante em +00:00 e -03:00 -> permanece aceita!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","started_at":"2026-12-13T10:00:00+00:00","completed_at":"2026-12-13T07:05:00.000-03:00","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs3.Ciclo(ctx)
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 147})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("S2 ciclo 3 (+00:00/-03:00): esperado aceita, veio %+v", met.Observacoes)
		}

		// Ciclo 4 (controle negativo): alteração real de 1 minuto no started_at -> inconclusivo!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","started_at":"2026-12-13T10:01:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs4 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}}
		_ = obs4.Ciclo(ctx)
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 147})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("S2 ciclo 4 (+1min real): esperado inconclusivo, veio %+v", met.Observacoes)
		}
	})
}

func TestObservadorCIRegressoesR16(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-mistura-ambas-ordens-nunca-incorpora-suite-de-app-contraditorio-nem-aceita-apos-omissao", func(t *testing.T) {
		for _, tc := range []struct {
			nome      string
			mrIID     int
			c0        string
			c1        string
			c3Retry   string
			esperaPrd string
		}{
			{
				nome:      "app20-depois-app30-suite1020",
				mrIID:     150,
				c0:        `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20}}]}`,
				c1:        `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":30},"check_suite":{"id":1020}}]}`,
				c3Retry:   `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
				esperaPrd: "app:20",
			},
			{
				nome:      "app30-suite1020-depois-app20",
				mrIID:     151,
				c0:        `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":30},"check_suite":{"id":1020}}]}`,
				c1:        `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20}}]}`,
				c3Retry:   `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":30},"check_suite":{"id":1020}}]}`,
				esperaPrd: "app:30|suite:1020",
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1616%04d1616%04d1616%04d1616%04d1616%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := tc.c0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				// Ciclo 0
				obs0 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs0.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 0: %v", err)
				}
				if entregas != 2 {
					t.Fatalf("Ciclo 0: esperado 2 entregas, houve %d", entregas)
				}

				// Ciclos 1 e 2: resposta contraditória de identidade
				mu.Lock()
				body = tc.c1
				mu.Unlock()
				for i := 1; i <= 2; i++ {
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("Ciclo %d: %v", i, err)
					}
				}
				if entregas != 2 {
					t.Fatalf("Ciclos 1-2 não devem duplicar entregas, houve %d", entregas)
				}

				// Confere que ListarChecksCI preservou produtor original e marcou ConflitoIdentidade=true
				checks, err := st.ListarChecksCI(ctx, central.FiltroSinaisCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID, SHA: sha})
				if err != nil || len(checks) != 1 {
					t.Fatalf("ListarChecksCI: err=%v checks=%+v", err, checks)
				}
				if checks[0].Produtor != tc.esperaPrd || !checks[0].ConflitoIdentidade {
					t.Fatalf("%s: esperado produtor=%q conflito_identidade=true, veio %+v", tc.nome, tc.esperaPrd, checks[0])
				}

				// Ciclo 3: apenas 503 verde (501 omitido) -> DEVE ficar inconclusivo em AMBAS as ordens!
				mu.Lock()
				body = tc.c3Retry
				mu.Unlock()
				obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obs3.Ciclo(ctx)
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("B1 %s ciclo 3: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})

	t.Run("B1-controle-positivo-complementacao-compativel-aceita-e-trava-restrita-ao-escopo", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/152"
		sha1 := "1616015216160152161601521616015216160152"
		sha2 := "1616015316160153161601531616015316160153"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		shaAtual := sha1
		body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			s, b := shaAtual, body
			mu.Unlock()
			if strings.HasSuffix(r.URL.Path, "/pulls/152") {
				fmt.Fprintf(w, `{"number":152,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, s)
				return
			}
			w.Write([]byte(b))
		}))
		defer srv.Close()

		entregar := func(context.Context, central.AvisoCI) error { return nil }

		// 1) Controle positivo: complementação compatível (app:20 -> app:20|suite:1020) + retry 503 -> aceita!
		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		_ = obs1.Ciclo(ctx)
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		_ = obs2.Ciclo(ctx)
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs3.Ciclo(ctx); err != nil {
			t.Fatalf("Complementação compatível retry: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 152})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("Complementação compatível: esperado aceita, veio %+v", met.Observacoes)
		}

		// 2) Agora injeta conflito de identidade no sha1 (503 muda de nome unit -> unit-2) -> sha1 fica inconclusivo
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit-2","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs4 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		_ = obs4.Ciclo(ctx)
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 152})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("Conflito de nome no sha1: esperado inconclusivo, veio %+v", met.Observacoes)
		}

		// 3) Novo push (sha2) na mesma PR: trava do sha1 NÃO vaza para o novo escopo -> aceita!
		mu.Lock()
		shaAtual = sha2
		body = `{"total_count":1,"check_runs":[{"id":601,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:20:00Z","completed_at":"2026-12-13T10:22:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obs5 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs5.Ciclo(ctx); err != nil {
			t.Fatalf("Novo push sha2: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 152})
		var achouSha2Aceita bool
		for _, o := range met.Observacoes {
			if o.SHA == sha2 && o.EstadoAceite == central.EstadoAceiteAceita {
				achouSha2Aceita = true
			}
		}
		if !achouSha2Aceita {
			t.Fatalf("Trava deveria ser restrita ao sha1; sha2 deveria aceitar, veio %+v", met.Observacoes)
		}
	})
}

func TestObservadorCIRegressoesR17(t *testing.T) {
	ctx := context.Background()

	t.Run("S1-semID-omissao-e-enriquecimento-nas-duas-ordens-recupera-retry-sem-duplicar", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			c0    string
			c1    string
			c2    string
		}{
			{
				nome:  "omissao-temporaria-id20-slug-build",
				mrIID: 160,
				c0:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build"},"check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "enriquecimento-tardio-slug-depois-id20",
				mrIID: 161,
				c0:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build"},"check_suite":{"id":1020}}]}`,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "slug-mutavel-com-id20-estavel",
				mrIID: 162,
				c0:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
				c1:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
				c2:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1717%04d1717%04d1717%04d1717%04d1717%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := tc.c0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				for i, c := range []string{tc.c0, tc.c1, tc.c2} {
					mu.Lock()
					body = c
					mu.Unlock()
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("%s ciclo %d: %v", tc.nome, i, err)
					}
				}
				if entregas != 2 {
					t.Fatalf("%s: esperado 2 entregas idempotentes, houve %d", tc.nome, entregas)
				}

				// Retry 503 sem app.id (apenas slug): não basta como prova -> inconclusivo!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"slug":"build"},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obsSemID := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				_ = obsSemID.Ciclo(ctx)
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
					t.Fatalf("%s retry 503 sem app.id: esperado inconclusivo, veio %+v", tc.nome, met.Observacoes)
				}

				// Retry 503 agora com app.id=20 completo -> aceita!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obsOK := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obsOK.Ciclo(ctx); err != nil {
					t.Fatalf("%s retry 503 completo: %v", tc.nome, err)
				}
				met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("%s retry 503 completo: esperado aceita, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})

	t.Run("S1-verde-omissao-temporaria-id-mantem-aceite-e-ids-divergentes-com-slug-igual-bloqueiam", func(t *testing.T) {
		// 1) Controle positivo: check verde que perde app.id temporariamente com slug estável permanece aceito
		st1 := abrirStoreCI(t)
		mrURL1 := "https://github.com/BasisTI/app/pull/163"
		sha1 := "1717016317170163171701631717016317170163"
		_, _ = st1.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL1, Assinante: "a", JobsObrigatorios: "unit"})

		var mu1 sync.Mutex
		body1 := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/163") {
				fmt.Fprintf(w, `{"number":163,"html_url":"%s","head":{"sha":"%s"}}`, mrURL1, sha1)
				return
			}
			mu1.Lock()
			b := body1
			mu1.Unlock()
			w.Write([]byte(b))
		}))
		defer srv1.Close()

		for i, c := range []string{
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","app":{"slug":"build"},"check_suite":{"id":1020}}]}`,
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
		} {
			mu1.Lock()
			body1 = c
			mu1.Unlock()
			obs := &enriquecer.ObservadorCI{St: st1, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv1.URL, Client: srv1.Client()}}
			if err := obs.Ciclo(ctx); err != nil {
				t.Fatalf("verde ciclo %d: %v", i, err)
			}
			met, _ := st1.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 163})
			if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
				t.Fatalf("verde ciclo %d: esperado aceita, veio %+v", i, met.Observacoes)
			}
		}

		// 2) Controle negativo: IDs divergentes (20 vs 30) com mesmo slug "build" -> conflito de identidade bloqueia!
		st2 := abrirStoreCI(t)
		mrURL2 := "https://github.com/BasisTI/app/pull/164"
		sha2 := "1717016417170164171701641717016417170164"
		_, _ = st2.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL2, Assinante: "a", JobsObrigatorios: "unit"})

		var mu2 sync.Mutex
		body2 := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/164") {
				fmt.Fprintf(w, `{"number":164,"html_url":"%s","head":{"sha":"%s"}}`, mrURL2, sha2)
				return
			}
			mu2.Lock()
			b := body2
			mu2.Unlock()
			w.Write([]byte(b))
		}))
		defer srv2.Close()

		obsA := &enriquecer.ObservadorCI{St: st2, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv2.URL, Client: srv2.Client()}, Entregar: func(context.Context, central.AvisoCI) error { return nil }}
		_ = obsA.Ciclo(ctx)
		mu2.Lock()
		body2 = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":30,"slug":"build"},"check_suite":{"id":1020}}]}`
		mu2.Unlock()
		obsB := &enriquecer.ObservadorCI{St: st2, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv2.URL, Client: srv2.Client()}, Entregar: func(context.Context, central.AvisoCI) error { return nil }}
		_ = obsB.Ciclo(ctx)
		mu2.Lock()
		body2 = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
		mu2.Unlock()
		obsC := &enriquecer.ObservadorCI{St: st2, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv2.URL, Client: srv2.Client()}, Entregar: func(context.Context, central.AvisoCI) error { return nil }}
		_ = obsC.Ciclo(ctx)
		met2, _ := st2.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 164})
		if len(met2.Observacoes) != 1 || met2.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo {
			t.Fatalf("IDs divergentes com slug igual: esperado inconclusivo, veio %+v", met2.Observacoes)
		}
	})
}

func TestObservadorCIRegressoesR18(t *testing.T) {
	ctx := context.Background()

	t.Run("S1-mudar-ou-omitir-slug-entre-primeira-e-segunda-leitura-aceita-no-mesmo-ciclo", func(t *testing.T) {
		for _, tc := range []struct {
			nome     string
			mrIID    int
			leitura2 string
		}{
			{
				nome:     "mudou",
				mrIID:    170,
				leitura2: `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:     "omitido",
				mrIID:    171,
				leitura2: `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1818%04d1818%04d1818%04d1818%04d1818%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				const (
					c1Fail  = `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
					c2Read1 = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
				)

				var mu sync.Mutex
				fase := 1
				chamadasRetry := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					f := fase
					if f == 2 {
						chamadasRetry++
					}
					n := chamadasRetry
					mu.Unlock()
					if f == 1 {
						w.Write([]byte(c1Fail))
						return
					}
					if n == 1 {
						w.Write([]byte(c2Read1))
						return
					}
					w.Write([]byte(tc.leitura2))
				}))
				defer srv.Close()

				entregar := func(context.Context, central.AvisoCI) error { return nil }
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}

				mu.Lock()
				fase = 2
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2 %s: %v", tc.nome, err)
				}
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
					t.Fatalf("S1 %s: esperado aceita imediatamente na 1a tentativa, veio %+v", tc.nome, met.Observacoes)
				}
			})
		}
	})

	t.Run("S2-renomeado-20-build-para-20-build-v2-para-semID-build-v2-preserva-app20-e-aceita-retry", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/172"
		sha := "1818017218180172181801721818017218180172"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/172") {
				fmt.Fprintf(w, `{"number":172,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		entregar := func(context.Context, central.AvisoCI) error { return nil }
		ciclos := []string{
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`,
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
			`{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
		}
		for i, c := range ciclos {
			mu.Lock()
			body = c
			mu.Unlock()
			obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
			if err := obs.Ciclo(ctx); err != nil {
				t.Fatalf("S2 ciclo %d: %v", i, err)
			}
		}

		// Confere no banco que app:20|suite:1020 foi preservado sem conflito_identidade
		checks, err := st.ListarChecksCI(ctx, central.FiltroSinaisCI{Forja: central.ForjaGitHub, MRIID: 172, SHA: sha})
		if err != nil || len(checks) != 1 || checks[0].Produtor != "app:20|suite:1020" || checks[0].ConflitoIdentidade {
			t.Fatalf("S2 histórico esperado produtor=app:20|suite:1020 conflito_identidade=false, veio err=%v checks=%+v", err, checks)
		}

		// Retry 503 verde (20, build-v2) -> aceita!
		mu.Lock()
		body = `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`
		mu.Unlock()
		obsRetry := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obsRetry.Ciclo(ctx); err != nil {
			t.Fatalf("S2 retry 503: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 172})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("S2 retry 503: esperado aceita, veio %+v", met.Observacoes)
		}
	})

	t.Run("M1-ordinal-tentativa-mantem-sequencia-ao-mudar-ou-omitir-slug-e-separa-outro-app", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			c2    string
		}{
			{
				nome:  "tentMudou",
				mrIID: 173,
				c2:    `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build-v2"},"check_suite":{"id":1020}}]}`,
			},
			{
				nome:  "tentOmitido",
				mrIID: 174,
				c2:    `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20},"check_suite":{"id":1020}}]}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("1818%04d1818%04d1818%04d1818%04d1818%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				body := `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"},"check_suite":{"id":1020}}]}`
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				entregas := map[int64][]int{}
				entregar := func(_ context.Context, av central.AvisoCI) error {
					entregas[av.Sinal.JobID] = append(entregas[av.Sinal.JobID], av.Sinal.Tentativa)
					return nil
				}

				// Ciclo 1: 501 falha -> tentativa 1 (2 assinantes)
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 1: %v", err)
				}
				// Ciclo 2: 503 falha (slug mudou ou omitido, mesmo app.id=20) -> tentativa 2!
				mu.Lock()
				body = tc.c2
				mu.Unlock()
				obs2 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs2.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 2: %v", err)
				}
				// Ciclo 3: 504 falha de outro app.id=30 (mesmo slug) -> inicia em tentativa 1!
				mu.Lock()
				body = `{"total_count":1,"check_runs":[{"id":504,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:15:00Z","completed_at":"2026-12-13T10:16:00Z","app":{"id":30,"slug":"build-v2"},"check_suite":{"id":1020}}]}`
				mu.Unlock()
				obs3 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs3.Ciclo(ctx); err != nil {
					t.Fatalf("Ciclo 3: %v", err)
				}

				if len(entregas[501]) != 2 || entregas[501][0] != 1 || entregas[501][1] != 1 {
					t.Fatalf("M1 %s 501 esperado [1,1], veio %v", tc.nome, entregas[501])
				}
				if len(entregas[503]) != 2 || entregas[503][0] != 2 || entregas[503][1] != 2 {
					t.Fatalf("M1 %s 503 esperado [2,2], veio %v", tc.nome, entregas[503])
				}
				if len(entregas[504]) != 2 || entregas[504][0] != 1 || entregas[504][1] != 1 {
					t.Fatalf("M1 %s 504 (outro app) esperado [1,1], veio %v", tc.nome, entregas[504])
				}
			})
		}
	})
}

func TestObservadorCIRegressoesR19(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-parcial-dois-produtores-vazios-nunca-provam-origem-comum-e-ids-distintos-permanecem-bloqueados", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/180"
		sha := "1919018019190180191901801919018019190180"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		const (
			f501SemID = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build"}}`
			s503SemID = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"slug":"other"}}`
			f501App20 = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"}}`
			s503App30 = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":30,"slug":"other"}}`
		)

		var mu sync.Mutex
		body := fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, f501SemID)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/180") {
				fmt.Fprintf(w, `{"number":180,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

		passos := []struct {
			body     string
			esperado string
		}{
			{fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, f501SemID), central.EstadoAceiteReprovada},
			{fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID), central.EstadoAceiteReprovada},
			{fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, s503SemID), central.EstadoAceiteInconclusivo},
			{fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App30), central.EstadoAceiteReprovada},
			{fmt.Sprintf(`{"total_count":1,"check_runs":[%s]}`, s503App30), central.EstadoAceiteInconclusivo},
		}
		for i, p := range passos {
			mu.Lock()
			body = p.body
			mu.Unlock()
			obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
			if err := obs.Ciclo(ctx); err != nil {
				t.Fatalf("B1 parcial ciclo %d: %v", i, err)
			}
			met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 180})
			if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != p.esperado {
				t.Fatalf("B1 parcial ciclo %d: esperado %s, veio %+v", i, p.esperado, met.Observacoes)
			}
		}
		if entregas != 2 {
			t.Fatalf("B1 parcial: esperado 2 entregas (a/b) para 501, houve %d", entregas)
		}
	})

	t.Run("B1-juntos-sem-ids-emite-aviso-e-enriquecimento-com-mesmo-id-aceita", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/181"
		sha := "1919018119190181191901811919018119190181"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		const (
			f501SemID = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build"}}`
			s503SemID = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"slug":"other"}}`
			f501App20 = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"}}`
			s503App20 = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build"}}`
		)

		var mu sync.Mutex
		body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/181") {
				fmt.Fprintf(w, `{"number":181,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

		// Ciclo 0: 501 falho + 503 verde juntos sem IDs -> NÃO substitui, reprovada e emite 2 avisos!
		obs0 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs0.Ciclo(ctx); err != nil {
			t.Fatalf("B1 juntos ciclo 0: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 181})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteReprovada {
			t.Fatalf("B1 juntos ciclo 0: esperado reprovada, veio %+v", met.Observacoes)
		}
		if entregas != 2 {
			t.Fatalf("B1 juntos ciclo 0: esperado 2 entregas para 501, houve %d", entregas)
		}

		// Ciclo 1 (controle positivo): ambos enriquecidos com o MESMO app.id=20 -> aceita sem duplicar avisos!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20)
		mu.Unlock()
		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("B1 juntos ciclo 1 enriquecimento mesmo ID: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 181})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
			t.Fatalf("B1 juntos ciclo 1 mesmo app.id=20: esperado aceita, veio %+v", met.Observacoes)
		}
		if entregas != 2 {
			t.Fatalf("B1 juntos ciclo 1: enriquecimento não pode duplicar entregas, houve %d", entregas)
		}
	})
}

func TestObservadorCIRegressoesR20(t *testing.T) {
	ctx := context.Background()

	const (
		f501App20 = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20,"slug":"build"}}`
		s503App20 = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20,"slug":"build"}}`
		f501SemID = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"slug":"build"}}`
		s503SemID = `{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"slug":"build"}}`
		f501App30 = `{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":30,"slug":"build"}}`
	)

	t.Run("B1-omitidos-apos-retry-comprovado-primeira-segunda-ambas-mantem-aceite-sem-sinal", func(t *testing.T) {
		for _, tc := range []struct {
			nome  string
			mrIID int
			r1    string
			r2    string
		}{
			{
				nome:  "ambas-omitem-id",
				mrIID: 190,
				r1:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID),
				r2:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID),
			},
			{
				nome:  "primeira-omite-id-segunda-restaura",
				mrIID: 191,
				r1:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID),
				r2:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20),
			},
			{
				nome:  "primeira-tem-id-segunda-omite",
				mrIID: 192,
				r1:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20),
				r2:    fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID),
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("2020%04d2020%04d2020%04d2020%04d2020%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				completo := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20)
				var mu sync.Mutex
				leitura1, leitura2 := completo, completo
				chamada := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					chamada++
					n := chamada
					b1, b2 := leitura1, leitura2
					mu.Unlock()
					if n%2 == 1 {
						w.Write([]byte(b1))
						return
					}
					w.Write([]byte(b2))
				}))
				defer srv.Close()

				var entregas int
				entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

				// Ciclo 0: recuperação comprovada com app.id=20 -> aceita, 0 sinais.
				obs0 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
				if err := obs0.Ciclo(ctx); err != nil {
					t.Fatalf("%s ciclo 0: %v", tc.nome, err)
				}
				met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
				if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita || entregas != 0 {
					t.Fatalf("%s ciclo 0: esperado aceita e 0 entregas, veio %+v entregas=%d", tc.nome, met.Observacoes, entregas)
				}

				// Ciclos 1 e 2 (após reinício): omissão de app.id -> DEVE continuar aceita com 0 sinais/entregas!
				mu.Lock()
				leitura1, leitura2 = tc.r1, tc.r2
				mu.Unlock()
				for i := 1; i <= 2; i++ {
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("%s ciclo %d: %v", tc.nome, i, err)
					}
					met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
					if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita {
						t.Fatalf("%s ciclo %d: esperado aceita, veio %+v", tc.nome, i, met.Observacoes)
					}
					sinais, _ := st.ListarSinaisCI(ctx, central.FiltroSinaisCI{Forja: central.ForjaGitHub, MRIID: tc.mrIID})
					if len(sinais) != 0 || entregas != 0 {
						t.Fatalf("%s ciclo %d: esperado 0 sinais e 0 entregas, veio sinais=%d entregas=%d", tc.nome, i, len(sinais), entregas)
					}
				}
			})
		}
	})

	t.Run("B1-fluxo-inverso-primeira-sem-id-segunda-com-id-nao-reprova-nem-alerta-e-proximo-aceita", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/193"
		sha := "2020019320200193202001932020019320200193"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		semID := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501SemID, s503SemID)
		comID := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20)
		var mu sync.Mutex
		chamada := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/193") {
				fmt.Fprintf(w, `{"number":193,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			chamada++
			n := chamada
			mu.Unlock()
			if n == 1 {
				w.Write([]byte(semID))
				return
			}
			if n == 2 {
				w.Write([]byte(comID))
				return
			}
			// Ciclo seguinte mesmo sem app.id já usa o histórico confirmado na leitura 2!
			w.Write([]byte(semID))
		}))
		defer srv.Close()

		var entregas int
		entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

		// Ciclo 0: 1ª leitura sem ID, 2ª leitura com app.id=20 -> NÃO reprova nem alerta!
		obs0 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs0.Ciclo(ctx); err != nil {
			t.Fatalf("Fluxo inverso ciclo 0: %v", err)
		}
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 193})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite == central.EstadoAceiteReprovada || entregas != 0 {
			t.Fatalf("Fluxo inverso ciclo 0: não deveria reprovar nem entregar, veio %+v entregas=%d", met.Observacoes, entregas)
		}

		// Ciclo 1 (após reinício): histórico já tem app:20 -> aceita com 0 entregas!
		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs1.Ciclo(ctx); err != nil {
			t.Fatalf("Fluxo inverso ciclo 1: %v", err)
		}
		met, _ = st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 193})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteAceita || entregas != 0 {
			t.Fatalf("Fluxo inverso ciclo 1: esperado aceita e 0 entregas, veio %+v entregas=%d", met.Observacoes, entregas)
		}
	})

	t.Run("B1-produtores-contraditorios-apos-retry-fica-inconclusivo-sem-alerta-indevido", func(t *testing.T) {
		st := abrirStoreCI(t)
		mrURL := "https://github.com/BasisTI/app/pull/194"
		sha := "2020019420200194202001942020019420200194"
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
		_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

		var mu sync.Mutex
		body := fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App20, s503App20)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pulls/194") {
				fmt.Fprintf(w, `{"number":194,"html_url":"%s","head":{"sha":"%s"}}`, mrURL, sha)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			w.Write([]byte(b))
		}))
		defer srv.Close()

		var entregas int
		entregar := func(context.Context, central.AvisoCI) error { entregas++; return nil }

		obs0 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		if err := obs0.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo 0: %v", err)
		}

		// Ciclo 1: 501 muda contraditoriamente de app 20 -> 30 -> inconclusivo sem alerta indevido!
		mu.Lock()
		body = fmt.Sprintf(`{"total_count":2,"check_runs":[%s,%s]}`, f501App30, s503App20)
		mu.Unlock()
		obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregar}
		_ = obs1.Ciclo(ctx)
		met, _ := st.ConsultarMetricasCI(ctx, central.FiltroMetricasCI{Forja: central.ForjaGitHub, MRIID: 194})
		if len(met.Observacoes) != 1 || met.Observacoes[0].EstadoAceite != central.EstadoAceiteInconclusivo || entregas != 0 {
			t.Fatalf("Contraditório após retry: esperado inconclusivo e 0 entregas, veio %+v entregas=%d", met.Observacoes, entregas)
		}
	})
}

func TestObservadorCIRegressoesR21(t *testing.T) {
	ctx := context.Background()

	t.Run("B1-coexistencia-receptor-ocupado-omissao-parcial-e-retorno-entrega-uma-vez-por-assinante", func(t *testing.T) {
		for _, tc := range []struct {
			nome      string
			mrIID     int
			c1Parcial string
		}{
			{
				nome:      "parcial-sem-app-id",
				mrIID:     200,
				c1Parcial: `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"slug":"build"}}]}`,
			},
			{
				nome:      "parcial-com-app-id",
				mrIID:     201,
				c1Parcial: `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"id":20,"slug":"build"}}]}`,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha := fmt.Sprintf("2121%04d2121%04d2121%04d2121%04d2121%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				const c0Ambos = `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20,"slug":"build"}},{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"id":20,"slug":"build"}}]}`

				var mu sync.Mutex
				body := c0Ambos
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, sha)
						return
					}
					mu.Lock()
					b := body
					mu.Unlock()
					w.Write([]byte(b))
				}))
				defer srv.Close()

				// Ciclo 0: 501 failure + 503 success juntos; receptor ocupado -> 1 sinal, 2 pendentes.
				obs0 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error {
						return fmt.Errorf("%w: ocupado", enriquecer.ErrCIPreEnvio)
					},
				}
				_ = obs0.Ciclo(ctx)
				pend0, _ := st.AvisosCIPendentes(ctx)
				if len(pend0) != 2 {
					t.Fatalf("%s ciclo 0: esperado 2 pendentes, houve %d", tc.nome, len(pend0))
				}

				// Ciclo 1 (após reinício): só 503 success (que coexistiu no lote 1!), receptor disponível ->
				// inconclusivo, NÃO cancela pendentes, 0 entregas!
				var entregas []string
				entregarOK := func(_ context.Context, av central.AvisoCI) error {
					entregas = append(entregas, fmt.Sprintf("%s/%d/%d", av.Assinante, av.Sinal.JobID, av.Sinal.Tentativa))
					return nil
				}
				mu.Lock()
				body = tc.c1Parcial
				mu.Unlock()
				obs1 := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregarOK}
				_ = obs1.Ciclo(ctx)
				pend1, _ := st.AvisosCIPendentes(ctx)
				if len(pend1) != 2 || len(entregas) != 0 {
					t.Fatalf("%s ciclo 1: deveria suspender mantendo 2 pendentes e 0 entregas, veio pend=%d entregas=%v", tc.nome, len(pend1), entregas)
				}

				// Ciclos 2 a 4 (após reinício): ambos retornam, receptor disponível -> entrega 501/1 uma vez a cada assinante!
				mu.Lock()
				body = c0Ambos
				mu.Unlock()
				for i := 2; i <= 4; i++ {
					obs := &enriquecer.ObservadorCI{St: st, Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()}, Entregar: entregarOK}
					if err := obs.Ciclo(ctx); err != nil {
						t.Fatalf("%s ciclo %d: %v", tc.nome, i, err)
					}
				}
				if len(entregas) != 2 {
					t.Fatalf("%s ciclos 2-4: esperado exatamente 2 entregas (a/501/1 e b/501/1), houve %v", tc.nome, entregas)
				}
				pendFim, _ := st.AvisosCIPendentes(ctx)
				if len(pendFim) != 0 {
					t.Fatalf("%s fim: esperado 0 pendentes, houve %d", tc.nome, len(pendFim))
				}
			})
		}
	})

	t.Run("B1-retry-verdadeiro-e-push-genuino-cancelam-avisos-pendentes-com-zero-entregas", func(t *testing.T) {
		for _, tc := range []struct {
			nome   string
			mrIID  int
			c0     string
			c1     string
			novoSH bool
		}{
			{
				nome:  "retry-com-horarios",
				mrIID: 202,
				c0:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","external_id":"linux","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:05:00Z","app":{"id":20}}]}`,
				c1:    `{"total_count":1,"check_runs":[{"id":503,"name":"unit","status":"completed","conclusion":"success","external_id":"linux","started_at":"2026-12-13T10:10:01Z","completed_at":"2026-12-13T10:12:00Z","app":{"id":20}}]}`,
			},
			{
				nome:  "retry-sem-horarios-lote-posterior",
				mrIID: 203,
				c0:    `{"total_count":1,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20}}]}`,
				c1:    `{"total_count":1,"check_runs":[{"id":504,"name":"unit","status":"completed","conclusion":"success","app":{"id":20}}]}`,
			},
			{
				nome:   "push-genuino-novo-sha",
				mrIID:  204,
				c0:     `{"total_count":2,"check_runs":[{"id":501,"name":"unit","status":"completed","conclusion":"failure","app":{"id":20}},{"id":503,"name":"unit","status":"completed","conclusion":"success","app":{"id":20}}]}`,
				c1:     `{"total_count":1,"check_runs":[{"id":601,"name":"unit","status":"completed","conclusion":"success","app":{"id":20}}]}`,
				novoSH: true,
			},
		} {
			t.Run(tc.nome, func(t *testing.T) {
				st := abrirStoreCI(t)
				mrURL := fmt.Sprintf("https://github.com/BasisTI/app/pull/%d", tc.mrIID)
				sha1 := fmt.Sprintf("2121%04d2121%04d2121%04d2121%04d2121%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				sha2 := fmt.Sprintf("2122%04d2122%04d2122%04d2122%04d2122%04d", tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID, tc.mrIID)
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "a", JobsObrigatorios: "unit"})
				_, _ = st.AssinarCI(ctx, nil, central.AssinaturaCI{MRURL: mrURL, Assinante: "b", JobsObrigatorios: "unit"})

				var mu sync.Mutex
				shaAtual, body := sha1, tc.c0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					s, b := shaAtual, body
					mu.Unlock()
					if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/pulls/%d", tc.mrIID)) {
						fmt.Fprintf(w, `{"number":%d,"html_url":"%s","head":{"sha":"%s"}}`, tc.mrIID, mrURL, s)
						return
					}
					w.Write([]byte(b))
				}))
				defer srv.Close()

				// Ciclo 0: receptor ocupado -> 2 pendentes
				obs0 := &enriquecer.ObservadorCI{
					St:     st,
					Leitor: &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error {
						return fmt.Errorf("%w: ocupado", enriquecer.ErrCIPreEnvio)
					},
				}
				_ = obs0.Ciclo(ctx)
				pend0, _ := st.AvisosCIPendentes(ctx)
				if len(pend0) != 2 {
					t.Fatalf("%s ciclo 0: esperado 2 pendentes, houve %d", tc.nome, len(pend0))
				}

				// Ciclo 1: retry verdadeiro ou push genuíno -> cancela pendentes com 0 entregas e aceita!
				var entregas int
				mu.Lock()
				body = tc.c1
				if tc.novoSH {
					shaAtual = sha2
				}
				mu.Unlock()
				obs1 := &enriquecer.ObservadorCI{
					St:       st,
					Leitor:   &enriquecer.LeitorCIHTTP{BaseURL: srv.URL, Client: srv.Client()},
					Entregar: func(context.Context, central.AvisoCI) error { entregas++; return nil },
				}
				if err := obs1.Ciclo(ctx); err != nil {
					t.Fatalf("%s ciclo 1: %v", tc.nome, err)
				}
				pend1, _ := st.AvisosCIPendentes(ctx)
				if len(pend1) != 0 || entregas != 0 {
					t.Fatalf("%s ciclo 1: esperado 0 pendentes e 0 entregas, veio pend=%d entregas=%d", tc.nome, len(pend1), entregas)
				}
			})
		}
	})
}
