package metricas_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/metricas"
)

type fonteFalsa struct {
	mu       sync.Mutex
	snap     central.SnapshotMetricasPrometheus
	err      error
	chamadas atomic.Int64
	atraso   time.Duration
}

func (f *fonteFalsa) ColetarMetricasPrometheus(ctx context.Context) (central.SnapshotMetricasPrometheus, error) {
	f.chamadas.Add(1)
	if f.atraso > 0 {
		select {
		case <-time.After(f.atraso):
		case <-ctx.Done():
			return central.SnapshotMetricasPrometheus{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, f.err
}

func snapshotExemplo() central.SnapshotMetricasPrometheus {
	return central.SnapshotMetricasPrometheus{
		ColetadoEm: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC),
		OndasDuracao: []central.AmostraHistogramaOnda{
			{Projeto: "orq", AutorizacaoAte: "merge", Segundos: 1800},
		},
		USCicloDuracao: []central.AmostraHistogramaProjeto{
			{Projeto: "orq", Valor: 600},
		},
		ExecucaoDuracao: []central.AmostraHistogramaExecucao{
			{Papel: "implementacao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Segundos: 420},
		},
		CIDuracao: []central.AmostraHistogramaCI{
			{Projeto: "orq", Forja: "github", Resultado: "aceita", Segundos: 150},
		},
		PendenciaEspera: []central.AmostraHistogramaPendencia{
			{Projeto: "orq", Tipo: "validacao", Fase: "ate_resposta", Segundos: 90},
		},
		USRodadasAprov: []central.AmostraHistogramaProjeto{
			{Projeto: "orq", Valor: 1},
		},
		PendenciasAbertas: map[central.ChavePendenciaAberta]int64{
			{Projeto: "orq", Tipo: "duvida", Estado: "aberta"}: 2,
		},
		PendenciaIdadeMax: map[central.ChaveProjetoTipo]float64{
			{Projeto: "orq", Tipo: "duvida"}: 300,
		},
		WorkersOciosoMax: map[central.ChaveBackendHarness]float64{
			{Backend: "herdr", Harness: "codex"}: 120,
		},
		USEmEspera: map[central.ChaveProjetoCategoria]int64{
			{Projeto: "orq", Categoria: "ci"}: 1,
		},
		EsperasTecnicasAbertas: map[string]int64{"orq": 1},
		RevisoesRodadas: map[central.ChaveRevisaoRodada]int64{
			{Projeto: "orq", Resultado: "aprovada", CausaRetorno: "nenhuma"}: 3,
		},
		RevisoesAchados: map[central.ChaveProjetoSeveridade]int64{
			{Projeto: "orq", Severidade: "serio"}: 2,
		},
		RevisoesRecorrencia: map[central.ChaveRecorrencia]int64{
			{Projeto: "orq", Natureza: "tecnica", Estagio: "redesenho_tecnico"}: 1,
		},
		RevisoesTrocasExec: map[string]int64{"orq": 1},
		USAprovacoes: map[central.ChaveProjetoFaixa]int64{
			{Projeto: "orq", Faixa: "primeira_rodada"}: 2,
		},
		OndasAtivas: map[string]int64{"orq": 1},
		USTotal: map[central.ChaveProjetoStatus]int64{
			{Projeto: "orq", Status: "exec"}: 1,
		},
		WorkersAtivos: map[central.ChaveWorkerAtivo]int64{
			{Backend: "herdr", Harness: "agy", Estado: "working"}: 1,
		},
		WorkerEnvios: map[central.ChaveWorkerEnvio]int64{
			{Backend: "herdr", Sinal: "entregue"}:       4,
			{Backend: "herdr", Sinal: "nao_confirmado"}: 1,
		},
		MaquinasOnline:  1,
		MaquinasOffline: 0,
		DaemonReinicios: 2,
		DaemonErros:     map[string]int64{"herdr": 1},
		DaemonIntegracoes: map[central.ChaveIntegracao]*central.HistogramaAcumulado{
			{Integracao: "herdr", Resultado: "ok"}: {
				Count:   3,
				Sum:     0.6,
				Buckets: []int64{0, 1, 2, 0, 0, 0, 0, 0, 0, 0, 0},
			},
		},
	}
}

func TestExpositorSegurancaMetodosRotasEToken(t *testing.T) {
	segredo := "tok-super-secreto-999"
	var logs []string
	exp := &metricas.Expositor{
		Fonte: &fonteFalsa{snap: snapshotExemplo()},
		Token: segredo,
		Log:   func(format string, args ...any) { logs = append(logs, format) },
	}
	h := exp.Handler()

	// Outra rota -> 404
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/outro", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /outro = %d, queria 404", rec.Code)
	}

	// Método não permitido -> 405
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics = %d, queria 405", rec.Code)
	}

	// Sem token -> 401 sem vazar segredo
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics sem token = %d, queria 401", rec.Code)
	}
	if strings.Contains(rec.Body.String(), segredo) {
		t.Fatalf("resposta 401 vazou o segredo")
	}

	// Token errado -> 401
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer errado")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics token errado = %d, queria 401", rec.Code)
	}

	// Token válido em HEAD -> 200 sem corpo
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodHead, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+segredo)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /metrics = %d (len=%d), queria 200 e corpo vazio", rec.Code, rec.Body.Len())
	}

	// Token válido em GET -> 200 sem vazar segredo
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+segredo)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics válido = %d, queria 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), segredo) {
		t.Fatalf("corpo de /metrics vazou ORQ_METRICAS_TOKEN")
	}
}

func TestFormatoPrometheusOpenMetricsECardinalidadeEstrita(t *testing.T) {
	proc := metricas.NovoRegistroProcesso(metricas.InfoServidor{Versao: "1.2.3", Schema: 40, API: 31})
	proc.ObservarHTTP("GET /api/v1/snapshot", 200, 15*time.Millisecond)
	proc.ObservarIntegracao("gitlab", true, 250*time.Millisecond)

	exp := &metricas.Expositor{
		Fonte:    &fonteFalsa{snap: snapshotExemplo()},
		Processo: proc,
	}
	h := exp.Handler()

	// Prometheus 0.0.4
	recProm := httptest.NewRecorder()
	h.ServeHTTP(recProm, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recProm.Code != http.StatusOK {
		t.Fatalf("status=%d", recProm.Code)
	}
	if ct := recProm.Header().Get("Content-Type"); ct != metricas.ContentTypePrometheus {
		t.Fatalf("Content-Type=%q, queria %q", ct, metricas.ContentTypePrometheus)
	}
	corpoProm := recProm.Body.String()
	if strings.HasSuffix(corpoProm, "# EOF\n") {
		t.Fatalf("formato Prometheus 0.0.4 não deve terminar com # EOF")
	}

	// OpenMetrics 1.0
	recOM := httptest.NewRecorder()
	reqOM := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqOM.Header.Set("Accept", "application/openmetrics-text; version=1.0.0")
	h.ServeHTTP(recOM, reqOM)
	if ct := recOM.Header().Get("Content-Type"); ct != metricas.ContentTypeOpenMetrics {
		t.Fatalf("Content-Type OM=%q, queria %q", ct, metricas.ContentTypeOpenMetrics)
	}
	corpoOM := recOM.Body.String()
	if !strings.HasSuffix(corpoOM, "# EOF\n") {
		t.Fatalf("formato OpenMetrics 1.0 deve terminar com # EOF")
	}

	// Confere presença do catálogo mínimo dos 4 blocos
	esperadas := []string{
		"orq_onda_duracao_segundos_bucket",
		"orq_us_ciclo_duracao_segundos_bucket",
		"orq_execucao_duracao_segundos_bucket",
		"orq_ci_duracao_segundos_bucket",
		"orq_pendencias_abertas",
		"orq_pendencia_aberta_idade_max_segundos",
		"orq_pendencia_espera_segundos_bucket",
		"orq_workers_ocioso_max_segundos",
		"orq_us_em_espera",
		"orq_espera_tecnica_abertas",
		"orq_revisoes_rodadas_total",
		"orq_revisoes_achados_total",
		"orq_revisoes_recorrencias_total",
		"orq_revisoes_trocas_executor_total",
		"orq_us_aprovacoes_total",
		"orq_us_rodadas_ate_aprovacao_bucket",
		"orq_ondas_ativas",
		"orq_us_total",
		"orq_workers_ativos",
		"orq_worker_envios_total",
		"orq_maquinas_total",
		"orq_daemon_reinicios_total",
		"orq_daemon_erros_total",
		"orq_integracao_chamadas_total",
		"orq_integracao_duracao_segundos_bucket",
		"orq_servidor_http_requisicoes_total",
		"orq_servidor_http_duracao_segundos_bucket",
		"orq_servidor_uptime_segundos",
		"orq_servidor_info",
		"orq_metricas_scrape_duracao_segundos_bucket",
	}
	for _, m := range esperadas {
		if !strings.Contains(corpoProm, m) {
			t.Errorf("métrica esperada ausente em /metrics: %s", m)
		}
	}

	// Varredura estrita de cardinalidade (D4): zero labels proibidos e orq_execucao_duracao_segundos sem projeto.
	for _, linha := range strings.Split(corpoProm, "\n") {
		if linha == "" || strings.HasPrefix(linha, "#") {
			continue
		}
		i := strings.IndexByte(linha, '{')
		j := strings.LastIndexByte(linha, '}')
		if i < 0 || j <= i {
			continue
		}
		nomeSerie := linha[:i]
		labelsRaw := linha[i+1 : j]
		for _, par := range strings.Split(labelsRaw, ",") {
			k, _, ok := strings.Cut(par, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			if metricas.LabelsProibidos[k] {
				t.Errorf("label proibido %q encontrado na série %s", k, linha)
			}
			if strings.HasPrefix(nomeSerie, "orq_execucao_duracao_segundos") && k == "projeto" {
				t.Errorf("orq_execucao_duracao_segundos não pode multiplicar por projeto: %s", linha)
			}
		}
	}
}

func TestCacheESingleflightNoScrape(t *testing.T) {
	agora := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var muAgora sync.Mutex
	fonte := &fonteFalsa{
		snap:   snapshotExemplo(),
		atraso: 40 * time.Millisecond,
	}
	exp := &metricas.Expositor{
		Fonte:    fonte,
		CacheTTL: 10 * time.Second,
		Agora: func() time.Time {
			muAgora.Lock()
			defer muAgora.Unlock()
			return agora
		},
	}
	h := exp.Handler()

	// 8 scrapes concorrentes dentro do TTL -> exatamente 1 leitura no banco (singleflight + cache).
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("scrape concorrente = %d, queria 200", rec.Code)
			}
		}()
	}
	wg.Wait()
	if got := fonte.chamadas.Load(); got != 1 {
		t.Fatalf("esperava 1 leitura no Postgres com singleflight/cache, teve %d", got)
	}

	// Após expirar TTL -> faz 2ª leitura.
	muAgora.Lock()
	agora = agora.Add(11 * time.Second)
	muAgora.Unlock()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape pós-TTL = %d, queria 200", rec.Code)
	}
	if got := fonte.chamadas.Load(); got != 2 {
		t.Fatalf("esperava 2 leituras após expirar TTL, teve %d", got)
	}
}

func TestConfigDoAmbienteValidacao(t *testing.T) {
	// Desligado por padrão
	cfg, err := metricas.ConfigDoAmbiente(func(string) string { return "" })
	if err != nil || cfg.Ativo() || cfg.CacheTTL != metricas.CacheTTLPadrao {
		t.Fatalf("config padrão inesperada: %+v err=%v", cfg, err)
	}
	// TTL inválido rejeitado
	_, err = metricas.ConfigDoAmbiente(func(k string) string {
		if k == "ORQ_METRICAS_CACHE_TTL" {
			return "100ms"
		}
		return ""
	})
	if err == nil {
		t.Fatalf("esperava erro para ORQ_METRICAS_CACHE_TTL < 1s")
	}
	// Erro do banco no scrape -> 503 + incrementa contador de erros
	proc := metricas.NovoRegistroProcesso(metricas.InfoServidor{Versao: "1.0", Schema: 40, API: 31})
	exp := &metricas.Expositor{
		Fonte:    &fonteFalsa{err: errors.New("banco fora")},
		Processo: proc,
	}
	rec := httptest.NewRecorder()
	exp.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("erro no banco deveria devolver 503, got %d", rec.Code)
	}
}

func TestRegressaoM2NegociarFormatoComPesoQ(t *testing.T) {
	casos := []struct {
		accept string
		querOM bool
	}{
		{"", false},
		{"text/plain, application/openmetrics-text;q=0", false},
		{"application/openmetrics-text;q=0", false},
		{"text/plain;q=0.9, application/openmetrics-text;q=0.5", false},
		{"text/plain;q=0.5, application/openmetrics-text;q=0.9", true},
		{"application/openmetrics-text; version=1.0.0; q=1.0", true},
		{"application/openmetrics-text;version=1.0.0", true},
	}
	for _, c := range casos {
		gotOM, _ := metricas.NegociarFormato(c.accept)
		if gotOM != c.querOM {
			t.Errorf("NegociarFormato(%q) = %v, queria %v", c.accept, gotOM, c.querOM)
		}
	}
}
