package metricas

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

// Buckets padrão para histogramas em processo.
var (
	BucketsHTTPDuracaoSegundos   = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	BucketsScrapeDuracaoSegundos = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}
)

// InfoServidor descreve a identidade estática do processo orq servidor para orq_servidor_info.
type InfoServidor struct {
	Versao string
	Schema int
	API    int
}

type chaveHTTP struct {
	rota   string
	classe string
}

type chaveInteg struct {
	integracao string
	resultado  string
}

type histEstado struct {
	limites []float64
	buckets []int64 // não-cumulativos por faixa; len(limites)+1
	count   int64
	sum     float64
}

func novoHistEstado(limites []float64) *histEstado {
	return &histEstado{
		limites: limites,
		buckets: make([]int64, len(limites)+1),
	}
}

func (h *histEstado) observar(v float64) {
	if v < 0 {
		v = 0
	}
	h.count++
	h.sum += v
	for i, lim := range h.limites {
		if v <= lim {
			h.buckets[i]++
			return
		}
	}
	h.buckets[len(h.limites)]++
}

func (h *histEstado) paraSerie(labels []Label) HistogramaSerie {
	cum := make([]int64, len(h.limites))
	var acc int64
	for i := range h.limites {
		acc += h.buckets[i]
		cum[i] = acc
	}
	return HistogramaSerie{
		Labels:     labels,
		Limites:    h.limites,
		Cumulativo: cum,
		Count:      h.count,
		Sum:        h.sum,
	}
}

// RegistroProcesso mantém as métricas em memória do próprio processo orq servidor.
type RegistroProcesso struct {
	Info       InfoServidor
	IniciadoEm time.Time
	Agora      func() time.Time

	mu          sync.Mutex
	httpReq     map[chaveHTTP]int64
	httpDur     map[chaveHTTP]*histEstado
	integCham   map[chaveInteg]int64
	integDur    map[chaveInteg]*histEstado
	scrapeDur   *histEstado
	scrapeErros int64
}

// NovoRegistroProcesso cria o coletor em memória do processo orq servidor.
func NovoRegistroProcesso(info InfoServidor) *RegistroProcesso {
	now := time.Now().UTC()
	return &RegistroProcesso{
		Info:       info,
		IniciadoEm: now,
		httpReq:    map[chaveHTTP]int64{},
		httpDur:    map[chaveHTTP]*histEstado{},
		integCham:  map[chaveInteg]int64{},
		integDur:   map[chaveInteg]*histEstado{},
		scrapeDur:  novoHistEstado(BucketsScrapeDuracaoSegundos),
	}
}

func (r *RegistroProcesso) agora() time.Time {
	if r.Agora != nil {
		return r.Agora()
	}
	return time.Now().UTC()
}

func classeStatusHTTP(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500 && status < 600:
		return "5xx"
	default:
		return "outro"
	}
}

// ObservarHTTP registra uma requisição HTTP/RPC atendida pelo orq servidor.
// rota deve ser sempre o padrão do ServeMux (nunca a URL crua).
func (r *RegistroProcesso) ObservarHTTP(rota string, status int, duracao time.Duration) {
	if r == nil {
		return
	}
	rota = strings.TrimSpace(rota)
	if _, resto, ok := strings.Cut(rota, " "); ok {
		rota = resto
	}
	if rota == "" {
		rota = "-"
	}
	if status == 0 {
		status = 200
	}
	ch := chaveHTTP{rota: rota, classe: classeStatusHTTP(status)}
	seg := duracao.Seconds()

	r.mu.Lock()
	r.httpReq[ch]++
	h := r.httpDur[ch]
	if h == nil {
		h = novoHistEstado(BucketsHTTPDuracaoSegundos)
		r.httpDur[ch] = h
	}
	h.observar(seg)
	r.mu.Unlock()
}

// ObservarIntegracao registra uma chamada externa feita pelo enriquecedor HTTP do servidor.
func (r *RegistroProcesso) ObservarIntegracao(integracao string, ok bool, duracao time.Duration) {
	if r == nil {
		return
	}
	nome := strings.ToLower(strings.TrimSpace(integracao))
	switch nome {
	case "gitlab", "github", "taiga", "herdr", "hc":
	default:
		return
	}
	res := "ok"
	if !ok {
		res = "erro"
	}
	ch := chaveInteg{integracao: nome, resultado: res}
	seg := duracao.Seconds()

	r.mu.Lock()
	r.integCham[ch]++
	h := r.integDur[ch]
	if h == nil {
		h = novoHistEstado(central.BucketsIntegracaoSegundos)
		r.integDur[ch] = h
	}
	h.observar(seg)
	r.mu.Unlock()
}

// ObservarScrape registra a duração e eventual erro de uma coleta de /metrics.
func (r *RegistroProcesso) ObservarScrape(duracao time.Duration, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.scrapeDur.observar(duracao.Seconds())
	if err != nil {
		r.scrapeErros++
	}
	r.mu.Unlock()
}

// snapshotProcesso devolve as séries de processo para combinação com o snapshot do Postgres.
func (r *RegistroProcesso) snapshotProcesso() (
	httpReq []Serie,
	httpDur []HistogramaSerie,
	integCham []Serie,
	integDur []HistogramaSerie,
	scrapeDur HistogramaSerie,
	scrapeErros int64,
	uptimeSeg float64,
	infoSerie Serie,
) {
	if r == nil {
		return
	}
	r.mu.Lock()
	for ch, n := range r.httpReq {
		httpReq = append(httpReq, Serie{
			Labels: []Label{{Nome: "rota", Valor: ch.rota}, {Nome: "classe_status", Valor: ch.classe}},
			Valor:  float64(n),
		})
	}
	for ch, h := range r.httpDur {
		httpDur = append(httpDur, h.paraSerie([]Label{{Nome: "rota", Valor: ch.rota}, {Nome: "classe_status", Valor: ch.classe}}))
	}
	for ch, n := range r.integCham {
		integCham = append(integCham, Serie{
			Labels: []Label{{Nome: "origem", Valor: "servidor"}, {Nome: "integracao", Valor: ch.integracao}, {Nome: "resultado", Valor: ch.resultado}},
			Valor:  float64(n),
		})
	}
	for ch, h := range r.integDur {
		integDur = append(integDur, h.paraSerie([]Label{{Nome: "origem", Valor: "servidor"}, {Nome: "integracao", Valor: ch.integracao}, {Nome: "resultado", Valor: ch.resultado}}))
	}
	scrapeDur = r.scrapeDur.paraSerie(nil)
	scrapeErros = r.scrapeErros
	versao := r.Info.Versao
	if versao == "" {
		versao = "dev"
	}
	infoSerie = Serie{
		Labels: []Label{
			{Nome: "versao", Valor: versao},
			{Nome: "schema", Valor: strconv.Itoa(r.Info.Schema)},
			{Nome: "api", Valor: fmt.Sprintf("v%d", r.Info.API)},
		},
		Valor: 1,
	}
	ini := r.IniciadoEm
	r.mu.Unlock()

	uptimeSeg = r.agora().Sub(ini).Seconds()
	if uptimeSeg < 0 {
		uptimeSeg = 0
	}
	return
}

// ResumoProcesso devolve um resumo enxuto da saúde do processo orq servidor (HTTP/RPC e
// integrações HTTP do enriquecedor) para o recorte global do Gerente (S2).
func (r *RegistroProcesso) ResumoProcesso() *central.SaudeServidorResumo {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	var totalReq, erros5xx int64
	for ch, n := range r.httpReq {
		totalReq += n
		if ch.classe == "5xx" {
			erros5xx += n
		}
	}
	integMap := map[string]*central.IntegracaoResumo{}
	for ch, n := range r.integCham {
		res := integMap[ch.integracao]
		if res == nil {
			res = &central.IntegracaoResumo{Integracao: ch.integracao}
			integMap[ch.integracao] = res
		}
		if ch.resultado == "ok" {
			res.OK += n
		} else {
			res.Erro += n
		}
	}
	ini := r.IniciadoEm
	r.mu.Unlock()

	uptime := int64(r.agora().Sub(ini).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	nomes := make([]string, 0, len(integMap))
	for k := range integMap {
		nomes = append(nomes, k)
	}
	sort.Strings(nomes)
	integs := make([]central.IntegracaoResumo, 0, len(nomes))
	for _, k := range nomes {
		integs = append(integs, *integMap[k])
	}
	return &central.SaudeServidorResumo{
		UptimeSegundos:      uptime,
		HTTPRequisicoes:     totalReq,
		HTTPErros5xx:        erros5xx,
		IntegracoesServidor: integs,
	}
}
