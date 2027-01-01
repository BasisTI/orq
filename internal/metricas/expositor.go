package metricas

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

const (
	CacheTTLPadrao     = 15 * time.Second
	CacheTTLMinimo     = 1 * time.Second
	TimeoutBancoPadrao = 5 * time.Second
)

// Buckets fixos dos histogramas derivados do Postgres.
var (
	BucketsOndaDuracaoSegundos     = []float64{300, 900, 1800, 3600, 7200, 14400, 28800, 86400}
	BucketsUSCicloDuracaoSegundos  = []float64{60, 300, 900, 1800, 3600, 7200, 14400, 43200}
	BucketsExecucaoDuracaoSegundos = []float64{30, 60, 180, 300, 600, 1200, 1800, 3600, 7200}
	BucketsCIDuracaoSegundos       = []float64{30, 60, 120, 300, 600, 1200, 1800, 3600}
	BucketsPendenciaEsperaSegundos = []float64{30, 60, 300, 900, 1800, 3600, 14400, 43200, 86400}
	BucketsRodadasAteAprovacao     = []float64{1, 2, 3, 4, 5, 8}
)

// Config reúne as configurações do listener dedicado de métricas (/metrics).
type Config struct {
	Escuta   string
	Token    string
	CacheTTL time.Duration
}

// Ativo diz se o endpoint /metrics está habilitado.
func (c Config) Ativo() bool { return strings.TrimSpace(c.Escuta) != "" }

// ConfigDoAmbiente lê ORQ_METRICAS_ESCUTA, ORQ_METRICAS_TOKEN e ORQ_METRICAS_CACHE_TTL.
// Nenhum erro repete o valor do token.
func ConfigDoAmbiente(env func(string) string) (Config, error) {
	c := Config{
		Escuta:   strings.TrimSpace(env("ORQ_METRICAS_ESCUTA")),
		Token:    strings.TrimSpace(env("ORQ_METRICAS_TOKEN")),
		CacheTTL: CacheTTLPadrao,
	}
	if raw := strings.TrimSpace(env("ORQ_METRICAS_CACHE_TTL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < CacheTTLMinimo {
			return Config{}, &output.Error{
				Code:     "uso",
				Cause:    "ORQ_METRICAS_CACHE_TTL precisa ser uma duração de pelo menos 1s",
				Recovery: "use, por exemplo, ORQ_METRICAS_CACHE_TTL=15s",
				Exit:     output.ExitUsage,
			}
		}
		c.CacheTTL = d
	}
	return c, nil
}

// FonteBanco é a leitura agregada do Postgres usada pelo Expositor.
type FonteBanco interface {
	ColetarMetricasPrometheus(ctx context.Context) (central.SnapshotMetricasPrometheus, error)
}

type chamadaEmVoo struct {
	feito chan struct{}
	snap  central.SnapshotMetricasPrometheus
	err   error
}

// Expositor atende GET/HEAD /metrics no listener dedicado com cache curto e coalescing.
type Expositor struct {
	Fonte        FonteBanco
	Processo     *RegistroProcesso
	Token        string
	CacheTTL     time.Duration
	TimeoutBanco time.Duration
	Agora        func() time.Time
	Log          func(format string, args ...any)

	mu       sync.Mutex
	cacheVal central.SnapshotMetricasPrometheus
	cacheEm  time.Time
	temCache bool
	emVoo    *chamadaEmVoo
}

func (e *Expositor) agora() time.Time {
	if e.Agora != nil {
		return e.Agora()
	}
	return time.Now().UTC()
}

func (e *Expositor) ttl() time.Duration {
	if e.CacheTTL >= CacheTTLMinimo {
		return e.CacheTTL
	}
	return CacheTTLPadrao
}

func (e *Expositor) timeoutBanco() time.Duration {
	if e.TimeoutBanco > 0 {
		return e.TimeoutBanco
	}
	return TimeoutBancoPadrao
}

// obterSnapshotBanco retorna o snapshot agregado do Postgres usando cache TTL + singleflight.
func (e *Expositor) obterSnapshotBanco(ctx context.Context) (central.SnapshotMetricasPrometheus, error) {
	if e.Fonte == nil {
		return central.SnapshotMetricasPrometheus{}, nil
	}
	now := e.agora()

	e.mu.Lock()
	if e.temCache && now.Sub(e.cacheEm) < e.ttl() {
		snap := e.cacheVal
		e.mu.Unlock()
		return snap, nil
	}
	if e.emVoo != nil {
		voo := e.emVoo
		e.mu.Unlock()
		select {
		case <-voo.feito:
			return voo.snap, voo.err
		case <-ctx.Done():
			return central.SnapshotMetricasPrometheus{}, ctx.Err()
		}
	}
	voo := &chamadaEmVoo{feito: make(chan struct{})}
	e.emVoo = voo
	e.mu.Unlock()

	tCtx, cancelar := context.WithTimeout(context.Background(), e.timeoutBanco())
	snap, err := e.Fonte.ColetarMetricasPrometheus(tCtx)
	cancelar()

	e.mu.Lock()
	voo.snap, voo.err = snap, err
	if err == nil {
		e.cacheVal = snap
		e.cacheEm = e.agora()
		e.temCache = true
	}
	e.emVoo = nil
	close(voo.feito)
	e.mu.Unlock()

	return snap, err
}

func (e *Expositor) autenticar(r *http.Request) bool {
	tok := strings.TrimSpace(e.Token)
	if tok == "" {
		return true
	}
	auth := r.Header.Get("Authorization")
	const prefixo = "Bearer "
	if !strings.HasPrefix(auth, prefixo) {
		return false
	}
	recebido := auth[len(prefixo):]
	return subtle.ConstantTimeCompare([]byte(recebido), []byte(tok)) == 1
}

// Handler retorna o http.Handler dedicado do listener de métricas:
// - somente /metrics (404 nas demais rotas)
// - somente GET e HEAD (405 nos demais métodos)
// - Authorization: Bearer opcional em tempo constante (401 sem repetir segredo)
func (e *Expositor) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
			return
		}
		if !e.autenticar(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "não autorizado", http.StatusUnauthorized)
			return
		}

		inicio := time.Now()
		snap, err := e.obterSnapshotBanco(r.Context())
		if e.Processo != nil {
			e.Processo.ObservarScrape(time.Since(inicio), err)
		}
		if err != nil {
			if e.Log != nil {
				e.Log("metricas: falha na coleta do banco: %s", output.AsError(err).Code)
			}
			http.Error(w, "erro ao coletar métricas", http.StatusServiceUnavailable)
			return
		}

		familias := e.montarFamilias(snap)
		openMetrics, ct := NegociarFormato(r.Header.Get("Accept"))
		corpo := Formatar(familias, openMetrics)

		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(corpo)
		}
	})
}

func (e *Expositor) montarFamilias(snap central.SnapshotMetricasPrometheus) []Familia {
	var fams []Familia

	// --- Grupo 1: Tempos de execução e latências ---
	{
		type chOnda struct{ projeto, aut string }
		grupos := map[chOnda][]float64{}
		for _, a := range snap.OndasDuracao {
			k := chOnda{projeto: a.Projeto, aut: a.AutorizacaoAte}
			grupos[k] = append(grupos[k], a.Segundos)
		}
		var hs []HistogramaSerie
		for k, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{
				{Nome: "projeto", Valor: k.projeto},
				{Nome: "autorizacao_ate", Valor: k.aut},
			}, BucketsOndaDuracaoSegundos, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_onda_duracao_segundos",
			Tipo:        TipoHistogram,
			Help:        "Duração total de ondas encerradas em segundos.",
			Histogramas: hs,
		})
	}
	{
		grupos := map[string][]float64{}
		for _, a := range snap.USCicloDuracao {
			grupos[a.Projeto] = append(grupos[a.Projeto], a.Valor)
		}
		var hs []HistogramaSerie
		for p, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{{Nome: "projeto", Valor: p}}, BucketsUSCicloDuracaoSegundos, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_us_ciclo_duracao_segundos",
			Tipo:        TipoHistogram,
			Help:        "Duração total de ciclos completos de US em segundos.",
			Histogramas: hs,
		})
	}
	{
		// Estritamente sem projeto (D4).
		type chExec struct{ papel, harness, modelo, esforco string }
		grupos := map[chExec][]float64{}
		for _, a := range snap.ExecucaoDuracao {
			k := chExec{papel: a.Papel, harness: a.Harness, modelo: a.Modelo, esforco: a.Esforco}
			grupos[k] = append(grupos[k], a.Segundos)
		}
		var hs []HistogramaSerie
		for k, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{
				{Nome: "papel", Valor: k.papel},
				{Nome: "harness", Valor: k.harness},
				{Nome: "modelo", Valor: k.modelo},
				{Nome: "esforco", Valor: k.esforco},
			}, BucketsExecucaoDuracaoSegundos, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_execucao_duracao_segundos",
			Tipo:        TipoHistogram,
			Help:        "Duração de execuções por papel, harness, modelo e esforço em segundos.",
			Histogramas: hs,
		})
	}
	{
		type chCI struct{ projeto, forja, resultado string }
		grupos := map[chCI][]float64{}
		for _, a := range snap.CIDuracao {
			k := chCI{projeto: a.Projeto, forja: a.Forja, resultado: a.Resultado}
			grupos[k] = append(grupos[k], a.Segundos)
		}
		var hs []HistogramaSerie
		for k, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{
				{Nome: "projeto", Valor: k.projeto},
				{Nome: "forja", Valor: k.forja},
				{Nome: "resultado", Valor: k.resultado},
			}, BucketsCIDuracaoSegundos, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_ci_duracao_segundos",
			Tipo:        TipoHistogram,
			Help:        "Duração total de pipelines observadas em segundos.",
			Histogramas: hs,
		})
	}

	// --- Grupo 2: Ociosidade e esperas ---
	{
		var ss []Serie
		for k, n := range snap.PendenciasAbertas {
			ss = append(ss, Serie{
				Labels: []Label{
					{Nome: "projeto", Valor: k.Projeto},
					{Nome: "tipo", Valor: k.Tipo},
					{Nome: "estado", Valor: k.Estado},
				},
				Valor: float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_pendencias_abertas",
			Tipo:   TipoGauge,
			Help:   "Contagem atual de pendências não resolvidas.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, v := range snap.PendenciaIdadeMax {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "projeto", Valor: k.Projeto}, {Nome: "tipo", Valor: k.Tipo}},
				Valor:  v,
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_pendencia_aberta_idade_max_segundos",
			Tipo:   TipoGauge,
			Help:   "Maior idade atual entre pendências abertas sem resolução em segundos.",
			Series: ss,
		})
	}
	{
		type chPend struct{ projeto, tipo, fase string }
		grupos := map[chPend][]float64{}
		for _, a := range snap.PendenciaEspera {
			k := chPend{projeto: a.Projeto, tipo: a.Tipo, fase: a.Fase}
			grupos[k] = append(grupos[k], a.Segundos)
		}
		var hs []HistogramaSerie
		for k, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{
				{Nome: "projeto", Valor: k.projeto},
				{Nome: "tipo", Valor: k.tipo},
				{Nome: "fase", Valor: k.fase},
			}, BucketsPendenciaEsperaSegundos, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_pendencia_espera_segundos",
			Tipo:        TipoHistogram,
			Help:        "Tempos de espera humana em pendências por fase em segundos.",
			Histogramas: hs,
		})
	}
	{
		var ss []Serie
		for k, v := range snap.WorkersOciosoMax {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "backend", Valor: k.Backend}, {Nome: "harness", Valor: k.Harness}},
				Valor:  v,
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_workers_ocioso_max_segundos",
			Tipo:   TipoGauge,
			Help:   "Maior duração atual de ociosidade entre workers ativos em segundos.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.USEmEspera {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "projeto", Valor: k.Projeto}, {Nome: "categoria", Valor: k.Categoria}},
				Valor:  float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_us_em_espera",
			Tipo:   TipoGauge,
			Help:   "US atualmente em espera em ondas abertas por categoria.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for p, n := range snap.EsperasTecnicasAbertas {
			ss = append(ss, Serie{Labels: []Label{{Nome: "projeto", Valor: p}}, Valor: float64(n)})
		}
		fams = append(fams, Familia{
			Nome:   "orq_espera_tecnica_abertas",
			Tipo:   TipoGauge,
			Help:   "Esperas técnicas vigentes sem encerramento.",
			Series: ss,
		})
	}

	// --- Grupo 3: Qualidade e rodadas ---
	{
		var ss []Serie
		for k, n := range snap.RevisoesRodadas {
			ss = append(ss, Serie{
				Labels: []Label{
					{Nome: "projeto", Valor: k.Projeto},
					{Nome: "resultado", Valor: k.Resultado},
					{Nome: "causa_retorno", Valor: k.CausaRetorno},
				},
				Valor: float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_revisoes_rodadas_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de rodadas de revisão por resultado e causa de retorno.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.RevisoesAchados {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "projeto", Valor: k.Projeto}, {Nome: "severidade", Valor: k.Severidade}},
				Valor:  float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_revisoes_achados_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de achados de revisão por severidade.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.RevisoesRecorrencia {
			ss = append(ss, Serie{
				Labels: []Label{
					{Nome: "projeto", Valor: k.Projeto},
					{Nome: "natureza", Valor: k.Natureza},
					{Nome: "estagio", Valor: k.Estagio},
				},
				Valor: float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_revisoes_recorrencias_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de episódios de recorrência por natureza e estágio.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for p, n := range snap.RevisoesTrocasExec {
			ss = append(ss, Serie{Labels: []Label{{Nome: "projeto", Valor: p}}, Valor: float64(n)})
		}
		fams = append(fams, Familia{
			Nome:   "orq_revisoes_trocas_executor_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de escaladas com troca de executor.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.USAprovacoes {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "projeto", Valor: k.Projeto}, {Nome: "faixa", Valor: k.Faixa}},
				Valor:  float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_us_aprovacoes_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de ciclos de US aprovados na primeira rodada vs múltiplas rodadas.",
			Series: ss,
		})
	}
	{
		grupos := map[string][]float64{}
		for _, a := range snap.USRodadasAprov {
			grupos[a.Projeto] = append(grupos[a.Projeto], a.Valor)
		}
		var hs []HistogramaSerie
		for p, vals := range grupos {
			hs = append(hs, ConstruirHistograma([]Label{{Nome: "projeto", Valor: p}}, BucketsRodadasAteAprovacao, vals))
		}
		fams = append(fams, Familia{
			Nome:        "orq_us_rodadas_ate_aprovacao",
			Tipo:        TipoHistogram,
			Help:        "Distribuição do número de rodadas até aprovação por ciclo de US.",
			Histogramas: hs,
		})
	}

	// --- Grupo 4: Saúde operacional ---
	{
		var ss []Serie
		for p, n := range snap.OndasAtivas {
			ss = append(ss, Serie{Labels: []Label{{Nome: "projeto", Valor: p}}, Valor: float64(n)})
		}
		fams = append(fams, Familia{
			Nome:   "orq_ondas_ativas",
			Tipo:   TipoGauge,
			Help:   "Número de ondas atualmente abertas por projeto.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.USTotal {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "projeto", Valor: k.Projeto}, {Nome: "status", Valor: k.Status}},
				Valor:  float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_us_total",
			Tipo:   TipoGauge,
			Help:   "Contagem atual de US em ondas abertas por projeto e status.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.WorkersAtivos {
			ss = append(ss, Serie{
				Labels: []Label{
					{Nome: "backend", Valor: k.Backend},
					{Nome: "harness", Valor: k.Harness},
					{Nome: "estado", Valor: k.Estado},
				},
				Valor: float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_workers_ativos",
			Tipo:   TipoGauge,
			Help:   "Workers ativos por backend, harness e estado.",
			Series: ss,
		})
	}
	{
		var ss []Serie
		for k, n := range snap.WorkerEnvios {
			ss = append(ss, Serie{
				Labels: []Label{{Nome: "backend", Valor: k.Backend}, {Nome: "sinal", Valor: k.Sinal}},
				Valor:  float64(n),
			})
		}
		fams = append(fams, Familia{
			Nome:   "orq_worker_envios_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de tentativas de orq worker enviar por backend e sinal.",
			Series: ss,
		})
	}
	fams = append(fams, Familia{
		Nome: "orq_maquinas_total",
		Tipo: TipoGauge,
		Help: "Máquinas registradas por estado online/offline.",
		Series: []Serie{
			{Labels: []Label{{Nome: "estado", Valor: "online"}}, Valor: float64(snap.MaquinasOnline)},
			{Labels: []Label{{Nome: "estado", Valor: "offline"}}, Valor: float64(snap.MaquinasOffline)},
		},
	})
	fams = append(fams, Familia{
		Nome:   "orq_daemon_reinicios_total",
		Tipo:   TipoCounter,
		Help:   "Total acumulado de instâncias distintas de orq daemon iniciadas.",
		Series: []Serie{{Valor: float64(snap.DaemonReinicios)}},
	})
	{
		var ss []Serie
		for sub, n := range snap.DaemonErros {
			ss = append(ss, Serie{Labels: []Label{{Nome: "subsistema", Valor: sub}}, Valor: float64(n)})
		}
		fams = append(fams, Familia{
			Nome:   "orq_daemon_erros_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de erros reportados pelos daemons por subsistema.",
			Series: ss,
		})
	}

	// Integrações (daemon + servidor) e métricas de processo
	var integCham []Serie
	var integDur []HistogramaSerie
	for k, h := range snap.DaemonIntegracoes {
		lbls := []Label{
			{Nome: "origem", Valor: "daemon"},
			{Nome: "integracao", Valor: k.Integracao},
			{Nome: "resultado", Valor: k.Resultado},
		}
		integCham = append(integCham, Serie{Labels: lbls, Valor: float64(h.Count)})
		cum := make([]int64, len(central.BucketsIntegracaoSegundos))
		var acc int64
		for i := range central.BucketsIntegracaoSegundos {
			if i < len(h.Buckets) {
				acc += h.Buckets[i]
			}
			cum[i] = acc
		}
		integDur = append(integDur, HistogramaSerie{
			Labels:     lbls,
			Limites:    central.BucketsIntegracaoSegundos,
			Cumulativo: cum,
			Count:      h.Count,
			Sum:        h.Sum,
		})
	}

	if e.Processo != nil {
		httpReq, httpDur, srvIntegCham, srvIntegDur, scrapeDur, scrapeErros, uptimeSeg, infoSerie := e.Processo.snapshotProcesso()
		integCham = append(integCham, srvIntegCham...)
		integDur = append(integDur, srvIntegDur...)

		fams = append(fams,
			Familia{
				Nome:   "orq_servidor_http_requisicoes_total",
				Tipo:   TipoCounter,
				Help:   "Total de requisições HTTP/RPC atendidas pelo orq servidor por rota e classe de status.",
				Series: httpReq,
			},
			Familia{
				Nome:        "orq_servidor_http_duracao_segundos",
				Tipo:        TipoHistogram,
				Help:        "Duração das requisições HTTP/RPC do orq servidor em segundos.",
				Histogramas: httpDur,
			},
			Familia{
				Nome:   "orq_servidor_uptime_segundos",
				Tipo:   TipoGauge,
				Help:   "Tempo de atividade do processo orq servidor em segundos.",
				Series: []Serie{{Valor: uptimeSeg}},
			},
			Familia{
				Nome:   "orq_servidor_info",
				Tipo:   TipoGauge,
				Help:   "Informações estáticas de versão, schema e API do orq servidor.",
				Series: []Serie{infoSerie},
			},
			Familia{
				Nome:        "orq_metricas_scrape_duracao_segundos",
				Tipo:        TipoHistogram,
				Help:        "Duração das coletas do endpoint /metrics em segundos.",
				Histogramas: []HistogramaSerie{scrapeDur},
			},
			Familia{
				Nome:   "orq_metricas_scrape_erros_total",
				Tipo:   TipoCounter,
				Help:   "Total de erros durante a coleta do endpoint /metrics.",
				Series: []Serie{{Valor: float64(scrapeErros)}},
			},
		)
	}

	fams = append(fams,
		Familia{
			Nome:   "orq_integracao_chamadas_total",
			Tipo:   TipoCounter,
			Help:   "Total acumulado de chamadas a integrações externas por origem, integração e resultado.",
			Series: integCham,
		},
		Familia{
			Nome:        "orq_integracao_duracao_segundos",
			Tipo:        TipoHistogram,
			Help:        "Latência das chamadas a integrações externas em segundos.",
			Histogramas: integDur,
		},
	)

	return fams
}
