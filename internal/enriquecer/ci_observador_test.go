package enriquecer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		logComAnalise := "Running with gitlab-runner\nAnalisando target app (maven)\n" + strings.Repeat("mvn test ok\n", 20000) + "Job succeeded\n"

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
				nome:  "orchestrator-analisando-target",
				trace: "Running with gitlab-runner\n\x1b[32;1m$ dagger call check-quality --base-branch origin/develop\x1b[0;m\nAnalisando target app\nJob succeeded\n",
			},
			{
				nome:  "sonar-analysis-successful",
				trace: "Running with gitlab-runner\n[INFO] ANALYSIS SUCCESSFUL, you can find the results at: https://sonar.example\nJob succeeded\n",
			},
			{
				nome:  "maven-build-success",
				trace: "Running with gitlab-runner\n[INFO] Tests run: 12, Failures: 0\n[INFO] BUILD SUCCESS\nJob succeeded\n",
			},
			{
				nome:  "go-test-ok",
				trace: "Running with gitlab-runner\nok  github.com/BasisTI/orq/internal/central 1.2s\nJob succeeded\n",
			},
		}
		for _, tc := range positivos {
			est, ev, err := enriquecer.AnalisarTraceCheckQuality(tc.trace)
			if err != nil || est != central.EstadoAceiteAceita || ev == "" {
				t.Errorf("%s: AnalisarTraceCheckQuality = (%q, %q, %v), queria aceita com evidência", tc.nome, est, ev, err)
			}
		}
	})
}
