package enriquecer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

// Intervalos e limites do ciclo de leitura das specs.
const (
	// EsperaAposFalha: depois de uma falha, a tentativa de conteúdo daquele (registro, SHA) ou a
	// descoberta da ref só é repetida depois disso.
	EsperaAposFalha = time.Minute
	// IntervaloMesclada: a spec de MR mesclada é lida pela branch alvo, que anda com cada commit
	// dela; olhar a cada ciclo gastaria a cota da forja à toa.
	IntervaloMesclada = 5 * time.Minute
	// limiteCacheSpecPadrao limita o cache em memória de assinatura+arquivos no daemon.
	limiteCacheSpecPadrao = 32 << 20
)

type chaveRegistroSpec struct {
	us      string
	mrURL   string
	caminho string
}

type cacheSpecMemoria struct {
	sha        string
	assinatura assinaturaArvoreSpec
	arquivos   []central.ArquivoSpec
	bytes      int64
	usadoEm    time.Time
}

type chaveSHASpec struct {
	reg chaveRegistroSpec
	sha string
}

type diagnosticoFalha struct {
	codigo   string
	mensagem string
}

// descobertaAlvo guarda o resultado da última consulta bem-sucedida à branch alvo de uma MR
// mesclada, separado da tentativa de conteúdo e do SHA publicado em banco.
type descobertaAlvo struct {
	branch string
	sha    string
	lidoEm time.Time
}

// assinaturaCacheMR captura exclusivamente o último valor bom observável de uma URL em FonteMR no
// instante em que um fechamento local foi memorizado. observado diferencia leitura bem-sucedida
// (inclusive ausência comprovada) de falha transitória de LerCache. Metadados de tentativa/erro
// (consultado_em, erro_*) ficam de fora para que uma falha externa nunca seja confundida com reabertura.
type assinaturaCacheMR struct {
	observado bool
	existe    bool
	estado    string
	valorEm   string
	valor     string
}

// LeituraSpecs é o ciclo do daemon que lê a spec registrada pela forja e guarda o conteúdo no cache
// da Central (central.GravarVersaoSpec). A ref é a branch de origem da MR da spec enquanto ela está
// aberta e a branch alvo depois de mesclada. Compartilha DetalheMR em memória com o enriquecedor de
// MR, compara a assinatura da pasta e dos .md diretos do épico antes de baixar blobs, compartilha
// o prazo de próxima tentativa de conteúdo por (registro, SHA) entre ref atual e validações, e
// mantém diagnósticos separados por origem.
type LeituraSpecs struct {
	E   *Enriquecedor
	Log func(format string, args ...any)

	// LimiteCacheBytes limita a memória usada pelo cache local de arquivos; zero usa 32 MiB.
	LimiteCacheBytes int64

	// ultimo e refFalhou governam apenas a cadência da descoberta da referência (MR / branch alvo).
	ultimo    map[string]time.Time
	refFalhou map[string]bool

	// alvoDescoberto guarda, por registro ativo, o SHA e a hora da última consulta bem-sucedida à
	// branch alvo de uma MR mesclada (inclusive quando o merge foi observado localmente antes da
	// Store), preservando a cadência de 300 s independentemente de falhas de conteúdo.
	alvoDescoberto map[chaveRegistroSpec]descobertaAlvo

	// urlsAtivas guarda as URLs de MR presentes na última seleção da Store para invalidar fechamento
	// local quando uma spec sai da fila e depois retorna reaberta.
	urlsAtivas map[string]bool

	// fechadoBaseline guarda a assinatura do último valor bom de FonteMR quando o fechamento local nasceu.
	fechadoBaseline map[string]assinaturaCacheMR

	// cache guarda a última versão confirmada (assinatura + arquivos) por registro ativo.
	cache      map[chaveRegistroSpec]*cacheSpecMemoria
	cacheBytes int64

	// prazoSHA guarda o instante mínimo da próxima tentativa de conteúdo para (registro, SHA),
	// compartilhado entre a ref atual e o laço de validações.
	prazoSHA map[chaveSHASpec]time.Time

	// diagVal guarda o último diagnóstico logado por validação ativa para deduplicação de log.
	diagVal map[chaveSHASpec]diagnosticoFalha
}

func (l *LeituraSpecs) logf(f string, a ...any) {
	if l.Log != nil {
		l.Log(f, a...)
	}
}

func (l *LeituraSpecs) limiteCache() int64 {
	if l.LimiteCacheBytes > 0 {
		return l.LimiteCacheBytes
	}
	return limiteCacheSpecPadrao
}

func (l *LeituraSpecs) podeTentarSHA(cs chaveSHASpec, agora time.Time) bool {
	proxima, ok := l.prazoSHA[cs]
	return !ok || !agora.Before(proxima)
}

func (l *LeituraSpecs) registrarPrazoSHA(cs chaveSHASpec, agora time.Time) {
	if cs.sha == "" {
		return
	}
	if l.prazoSHA == nil {
		l.prazoSHA = map[chaveSHASpec]time.Time{}
	}
	l.prazoSHA[cs] = agora.Add(EsperaAposFalha)
}

func tamanhoArquivosSpec(arqs []central.ArquivoSpec) int64 {
	var total int64
	for _, a := range arqs {
		total += int64(len(a.Caminho) + len(a.Papel) + len(a.Conteudo) + 64)
	}
	return total
}

func clonarArquivosSpec(arqs []central.ArquivoSpec) []central.ArquivoSpec {
	out := make([]central.ArquivoSpec, len(arqs))
	copy(out, arqs)
	return out
}

func (l *LeituraSpecs) guardarCache(reg chaveRegistroSpec, sha string, ass assinaturaArvoreSpec, arqs []central.ArquivoSpec, agora time.Time) {
	if !ass.valida() || sha == "" || len(arqs) == 0 {
		return
	}
	if l.cache == nil {
		l.cache = map[chaveRegistroSpec]*cacheSpecMemoria{}
	}
	if ant, ok := l.cache[reg]; ok {
		l.cacheBytes -= ant.bytes
		delete(l.cache, reg)
	}
	tam := tamanhoArquivosSpec(arqs)
	lim := l.limiteCache()
	if tam > lim {
		return
	}
	for l.cacheBytes+tam > lim && len(l.cache) > 0 {
		var vitima chaveRegistroSpec
		var menor time.Time
		primeiro := true
		for k, v := range l.cache {
			if primeiro || v.usadoEm.Before(menor) {
				vitima, menor, primeiro = k, v.usadoEm, false
			}
		}
		l.cacheBytes -= l.cache[vitima].bytes
		delete(l.cache, vitima)
	}
	l.cache[reg] = &cacheSpecMemoria{
		sha:        sha,
		assinatura: ass,
		arquivos:   clonarArquivosSpec(arqs),
		bytes:      tam,
		usadoEm:    agora,
	}
	l.cacheBytes += tam
}

// podarMemoria descarta o estado local de specs e validações que não estão mais na fila ativa.
// Quando uma URL sai da fila, invalida eventual fechamento memorizado localmente para que uma
// futura volta à fila (reabertura confirmada por outro processo) retome a leitura imediatamente.
// Prazos ativos em prazoSHA são preservados enquanto o registro segue ativo e o prazo não expirou,
// garantindo continuidade mesmo quando um SHA muda de papel entre validação e ref atual.
func (l *LeituraSpecs) podarMemoria(specs []central.SpecParaLer, agora time.Time) {
	usAtivas := make(map[string]bool, len(specs))
	regsAtivos := make(map[chaveRegistroSpec]map[string]bool, len(specs))
	urlsAgora := make(map[string]bool, len(specs))
	valsAtivas := map[chaveSHASpec]bool{}
	for _, s := range specs {
		chave := s.US.Chave()
		reg := chaveRegistroSpec{us: chave, mrURL: s.MRURL, caminho: s.Caminho}
		usAtivas[chave] = true
		regsAtivos[reg] = s.Versoes
		urlsAgora[normalizarURLMR(s.MRURL)] = true
		for _, v := range s.Validacoes {
			if !s.Versoes[v] {
				valsAtivas[chaveSHASpec{reg: reg, sha: v}] = true
			}
		}
	}
	for u := range l.urlsAtivas {
		if !urlsAgora[u] {
			l.E.invalidarFechadaMR(u)
			delete(l.fechadoBaseline, u)
		}
	}
	l.urlsAtivas = urlsAgora

	for k := range l.ultimo {
		if !usAtivas[k] {
			delete(l.ultimo, k)
			delete(l.refFalhou, k)
		}
	}
	for reg := range l.alvoDescoberto {
		if _, ok := regsAtivos[reg]; !ok {
			delete(l.alvoDescoberto, reg)
		}
	}
	for reg, ent := range l.cache {
		if _, ok := regsAtivos[reg]; !ok {
			l.cacheBytes -= ent.bytes
			delete(l.cache, reg)
		}
	}
	for cs, proxima := range l.prazoSHA {
		if _, ativo := regsAtivos[cs.reg]; !ativo || !agora.Before(proxima) {
			delete(l.prazoSHA, cs)
		}
	}
	for cs := range l.diagVal {
		if !valsAtivas[cs] {
			delete(l.diagVal, cs)
		}
	}
}

func assinaturaDeCacheMR(cacheMR map[string]central.Cache, rawURL string) (assinaturaCacheMR, time.Time, bool) {
	c, ok := cacheMR[rawURL]
	if !ok {
		c, ok = cacheMR[normalizarURLMR(rawURL)]
	}
	if !ok || c.Valor == nil || c.ValorEm == nil {
		return assinaturaCacheMR{observado: true}, time.Time{}, false
	}
	var v central.ValorMR
	if json.Unmarshal(c.Valor, &v) != nil {
		return assinaturaCacheMR{observado: true}, time.Time{}, false
	}
	tRemoto, err := time.Parse(time.RFC3339, *c.ValorEm)
	if err != nil {
		return assinaturaCacheMR{observado: true}, time.Time{}, false
	}
	return assinaturaCacheMR{
		observado: true,
		existe:    true,
		estado:    v.Estado,
		valorEm:   *c.ValorEm,
		valor:     string(c.Valor),
	}, tRemoto, true
}

func (l *LeituraSpecs) registrarBaselineFechada(ctx context.Context, rawURL string) {
	chave := normalizarURLMR(rawURL)
	if l.fechadoBaseline == nil {
		l.fechadoBaseline = map[string]assinaturaCacheMR{}
	}
	if base, ok := l.fechadoBaseline[chave]; ok && base.observado {
		return
	}
	cacheMR, err := l.E.St.LerCache(ctx, central.FonteMR)
	if err != nil {
		l.fechadoBaseline[chave] = assinaturaCacheMR{observado: false}
		return
	}
	ass, _, _ := assinaturaDeCacheMR(cacheMR, rawURL)
	l.fechadoBaseline[chave] = ass
}

// reconciliarFechadasLocais consulta o cache remoto de FonteMR somente quando existe alguma spec
// na fila com fechamento memorizado localmente. Invalida o fechamento apenas diante de evidência
// nova e inequívoca de reabertura no último valor bom (ValorEm estritamente posterior, ou mesmo
// segundo com valor bom distinto do baseline observado no fechamento — ignorando atualizações
// exclusivas de ConsultadoEm/Erro). Quando a leitura inicial do baseline falhou, usa o primeiro
// valor recuperado como referência sem reabrir no mesmo segundo.
func (l *LeituraSpecs) reconciliarFechadasLocais(ctx context.Context, specs []central.SpecParaLer) error {
	var pendentes []struct {
		url       string
		fechadoEm time.Time
	}
	for _, s := range specs {
		if t, ok := l.E.fechadaMR(s.MRURL); ok {
			pendentes = append(pendentes, struct {
				url       string
				fechadoEm time.Time
			}{url: s.MRURL, fechadoEm: t})
		}
	}
	if len(pendentes) == 0 {
		return nil
	}
	cacheMR, err := l.E.St.LerCache(ctx, central.FonteMR)
	if err != nil {
		return err
	}
	for _, p := range pendentes {
		ass, tRemoto, ok := assinaturaDeCacheMR(cacheMR, p.url)
		fechadoSeg := p.fechadoEm.UTC().Truncate(time.Second)
		chave := normalizarURLMR(p.url)
		base := l.fechadoBaseline[chave]
		if !base.observado {
			if l.fechadoBaseline == nil {
				l.fechadoBaseline = map[string]assinaturaCacheMR{}
			}
			l.fechadoBaseline[chave] = ass
			if ok && ass.estado != "" && ass.estado != "fechada" && tRemoto.After(fechadoSeg) {
				l.E.invalidarFechadaMR(p.url)
				delete(l.fechadoBaseline, chave)
			}
			continue
		}
		if !ok || ass.estado == "" || ass.estado == "fechada" {
			continue
		}
		if tRemoto.After(fechadoSeg) || (tRemoto.Equal(fechadoSeg) && ass != base) {
			l.E.invalidarFechadaMR(p.url)
			delete(l.fechadoBaseline, chave)
		}
	}
	return nil
}

// Ciclo lê cada spec elegível. O primeiro erro de banco volta no fim.
func (l *LeituraSpecs) Ciclo(ctx context.Context) error {
	specs, err := l.E.St.SpecsParaLer(ctx)
	if err != nil {
		return err
	}
	l.podarMemoria(specs, l.E.agora())
	if len(specs) == 0 {
		return nil
	}
	if err := l.reconciliarFechadasLocais(ctx, specs); err != nil {
		return err
	}
	sus, err := l.E.St.Suspensoes(ctx)
	if err != nil {
		return err
	}
	if l.ultimo == nil {
		l.ultimo, l.refFalhou = map[string]time.Time{}, map[string]bool{}
	}
	if l.alvoDescoberto == nil {
		l.alvoDescoberto = map[chaveRegistroSpec]descobertaAlvo{}
	}
	if l.prazoSHA == nil {
		l.prazoSHA = map[chaveSHASpec]time.Time{}
	}
	if l.diagVal == nil {
		l.diagVal = map[chaveSHASpec]diagnosticoFalha{}
	}
	var primeiro error
	for _, s := range specs {
		if ctx.Err() != nil {
			break
		}
		fj, err := forjaDe(s.MRURL)
		if err != nil || l.E.suspensa(sus, fj.ferramenta) {
			continue
		}
		chave := s.US.Chave()
		reg := chaveRegistroSpec{us: chave, mrURL: s.MRURL, caminho: s.Caminho}
		agora := l.E.agora()

		tentarAtual := true
		if l.refFalhou[chave] {
			if t, ok := l.ultimo[chave]; ok && agora.Sub(t) < EsperaAposFalha {
				tentarAtual = false
			}
		}

		shaAtual := s.SHAAtual
		shaTentado := ""
		if tentarAtual {
			l.ultimo[chave] = agora
			res := l.lerAtual(ctx, s, reg, agora)
			shaTentado = res.shaTentado
			switch {
			case res.puladoPorPrazo:
				// Prazo compartilhado ainda vigente para este SHA: pula sem estender prazo,
				// sem marcar sucesso e preservando o último conteúdo bom publicado.
				l.refFalhou[chave] = false
			case res.errBanco != nil:
				l.refFalhou[chave] = false
				primeiro = errors.Join(primeiro, res.errBanco)
				if shaTentado != "" {
					l.registrarPrazoSHA(chaveSHASpec{reg: reg, sha: shaTentado}, agora)
				}
			case res.errForja != nil:
				f := comoFalha(res.errForja)
				if f.Codigo == ErrAutenticacao {
					if e := l.E.St.Suspender(ctx, fj.ferramenta, *f.cache()); e != nil && primeiro == nil {
						primeiro = e
					}
					sus[fj.ferramenta] = central.Erro{Codigo: f.Codigo, Mensagem: f.Mensagem, Em: agora.UTC().Format("2006-01-02T15:04:05Z")}
				}
				if res.errRef {
					l.refFalhou[chave] = true
				} else {
					l.refFalhou[chave] = false
					if shaTentado != "" && f.Codigo != ErrAutenticacao {
						l.registrarPrazoSHA(chaveSHASpec{reg: reg, sha: shaTentado}, agora)
					}
				}
				// O log só registra a falha nova; a falha vai sempre ao cache, porque uma leitura
				// parcial no mesmo ciclo pode ter limpado a anterior.
				if s.Erro == nil || s.Erro.Codigo != f.Codigo || s.Erro.Mensagem != f.Mensagem {
					l.logf("spec %s: leitura: %s", chave, f.Error())
				}
				if e := l.E.St.GravarErroLeituraSpec(ctx, s.US, *f.cache()); e != nil {
					primeiro = errors.Join(primeiro, e)
				}
				if f.Codigo == ErrAutenticacao {
					continue
				}
			default:
				l.refFalhou[chave] = false
				if res.fechada {
					l.registrarBaselineFechada(ctx, s.MRURL)
					continue
				}
				delete(l.fechadoBaseline, normalizarURLMR(s.MRURL))
				shaAtual = res.shaLido
				cs := chaveSHASpec{reg: reg, sha: shaAtual}
				delete(l.prazoSHA, cs)
				delete(l.diagVal, cs)
			}
		}

		if l.E.suspensa(sus, fj.ferramenta) {
			continue
		}
	validacoes:
		for _, v := range s.Validacoes {
			if ctx.Err() != nil || l.E.suspensa(sus, fj.ferramenta) {
				break validacoes
			}
			if v == shaAtual || v == shaTentado || s.Versoes[v] {
				continue
			}
			cs := chaveSHASpec{reg: reg, sha: v}
			agoraVal := l.E.agora()
			if !l.podeTentarSHA(cs, agoraVal) {
				continue
			}
			errForja, errBanco := l.lerValidacao(ctx, s, reg, v)
			switch {
			case errBanco != nil:
				primeiro = errors.Join(primeiro, errBanco)
				l.registrarPrazoSHA(cs, agoraVal)
			case errForja != nil:
				f := comoFalha(errForja)
				if f.Codigo == ErrAutenticacao {
					if e := l.E.St.Suspender(ctx, fj.ferramenta, *f.cache()); e != nil && primeiro == nil {
						primeiro = e
					}
					sus[fj.ferramenta] = central.Erro{Codigo: f.Codigo, Mensagem: f.Mensagem, Em: agoraVal.UTC().Format("2006-01-02T15:04:05Z")}
				}
				prev := l.diagVal[cs]
				if prev.codigo != f.Codigo || prev.mensagem != f.Mensagem {
					l.logf("spec %s: leitura validação %s: %s", chave, shaCurto(v), f.Error())
				}
				l.diagVal[cs] = diagnosticoFalha{codigo: f.Codigo, mensagem: f.Mensagem}
				if f.Codigo == ErrAutenticacao {
					break validacoes
				}
				l.registrarPrazoSHA(cs, agoraVal)
			default:
				delete(l.prazoSHA, cs)
				delete(l.diagVal, cs)
				l.logf("spec %s: validação lida em %s", chave, shaCurto(v))
			}
		}
	}
	return primeiro
}

type resultadoLeituraAtual struct {
	shaLido        string
	shaTentado     string
	fechada        bool
	puladoPorPrazo bool
	errRef         bool
	errForja       error
	errBanco       error
}

// lerAtual resolve a ref atual da spec e, antes de buscar ou gravar conteúdo, consulta o prazo
// compartilhado por (registro, SHA). Para MR mesclada, separa a descoberta da branch alvo
// (válida por IntervaloMesclada = 300 s) da tentativa de conteúdo (prazo de 60 s). Separa falhas
// de descoberta da ref (errRef), falhas de conteúdo na forja (errForja) e erros de banco/API (errBanco).
func (l *LeituraSpecs) lerAtual(ctx context.Context, s central.SpecParaLer, reg chaveRegistroSpec, agora time.Time) resultadoLeituraAtual {
	d, err := l.E.obterDetalheMR(ctx, s.MRURL, false, true)
	if err != nil {
		return resultadoLeituraAtual{errRef: true, errForja: err}
	}
	if !s.Mesclada && d.Estado == "fechada" {
		return resultadoLeituraAtual{fechada: true}
	}
	// O estado mesclada já confirmado pela Store prevalece sobre detalhe local antigo.
	mesclada := s.Mesclada || d.Estado == "mesclada"
	var sha string
	if mesclada {
		if d.Alvo == "" {
			if d, err = l.E.obterDetalheMR(ctx, s.MRURL, true, false); err != nil {
				return resultadoLeituraAtual{errRef: true, errForja: err}
			}
		}
		if desc, ok := l.alvoDescoberto[reg]; ok && desc.branch == d.Alvo && agora.Sub(desc.lidoEm) < IntervaloMesclada {
			sha = desc.sha
		} else {
			if sha, err = l.E.F.SHADaBranch(ctx, s.MRURL, d.Alvo); err != nil {
				return resultadoLeituraAtual{errRef: true, errForja: err}
			}
			// Registra a descoberta bem-sucedida imediatamente, independente do resultado do conteúdo.
			l.alvoDescoberto[reg] = descobertaAlvo{branch: d.Alvo, sha: sha, lidoEm: agora}
		}
	} else {
		sha = d.Head
	}
	if sha == "" {
		return resultadoLeituraAtual{errRef: true, errForja: &Falha{Codigo: ErrRespostaInvalida, Mensagem: "a forja não disse o SHA da ref da MR da spec"}}
	}
	cs := chaveSHASpec{reg: reg, sha: sha}
	if s.Versoes[sha] {
		if s.SHAAtual != sha || s.Erro != nil {
			if !l.podeTentarSHA(cs, agora) {
				return resultadoLeituraAtual{shaTentado: sha, puladoPorPrazo: true}
			}
			if err := l.E.St.MarcarLeituraSpec(ctx, s.US, sha); err != nil {
				return resultadoLeituraAtual{shaTentado: sha, errBanco: err}
			}
			l.logf("spec %s: lida em %s", s.US.Chave(), shaCurto(sha))
		}
		return resultadoLeituraAtual{shaLido: sha, shaTentado: sha}
	}
	if !l.podeTentarSHA(cs, agora) {
		return resultadoLeituraAtual{shaTentado: sha, puladoPorPrazo: true}
	}
	var anterior assinaturaArvoreSpec
	ent := l.cache[reg]
	if ent != nil && ent.sha != "" && len(ent.arquivos) > 0 && ent.assinatura.valida() {
		anterior = ent.assinatura
	}
	arquivos, ass, mudou, err := l.E.F.lerSpecSeMudou(ctx, s.MRURL, s.Caminho, sha, anterior)
	if err != nil {
		return resultadoLeituraAtual{shaTentado: sha, errForja: err}
	}
	if !mudou {
		arquivos = clonarArquivosSpec(ent.arquivos)
	}
	if err := l.E.St.GravarVersaoSpec(ctx, s.US, s.Caminho, s.MRURL, sha, true, arquivos); err != nil {
		return resultadoLeituraAtual{shaTentado: sha, errBanco: err}
	}
	// Só associa os arquivos ao novo SHA no cache local após a escrita na Central ser confirmada.
	l.guardarCache(reg, sha, ass, arquivos, l.E.agora())
	l.logf("spec %s: lida em %s", s.US.Chave(), shaCurto(sha))
	return resultadoLeituraAtual{shaLido: sha, shaTentado: sha}
}

// lerValidacao lê a versão de uma pendência de validação aberta no seu SHA específico.
func (l *LeituraSpecs) lerValidacao(ctx context.Context, s central.SpecParaLer, reg chaveRegistroSpec, sha string) (errForja, errBanco error) {
	var anterior assinaturaArvoreSpec
	ent := l.cache[reg]
	if ent != nil && ent.sha != "" && len(ent.arquivos) > 0 && ent.assinatura.valida() {
		anterior = ent.assinatura
	}
	arquivos, _, mudou, err := l.E.F.lerSpecSeMudou(ctx, s.MRURL, s.Caminho, sha, anterior)
	if err != nil {
		return err, nil
	}
	if !mudou {
		arquivos = clonarArquivosSpec(ent.arquivos)
	}
	if err := l.E.St.GravarVersaoSpec(ctx, s.US, s.Caminho, s.MRURL, sha, false, arquivos); err != nil {
		return nil, err
	}
	return nil, nil
}

func shaCurto(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
