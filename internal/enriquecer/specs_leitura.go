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
	// EsperaAposFalha: depois de uma falha, a spec (ou validação) só é tentada de novo depois disso.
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

type chaveValidacaoSpec struct {
	reg chaveRegistroSpec
	sha string
}

type estadoFalhaValidacao struct {
	ultimoEm time.Time
	codigo   string
	mensagem string
}

// assinaturaCacheMR captura o estado observável de uma URL em FonteMR no instante em que um
// fechamento local foi memorizado, permitindo detectar reaberturas gravadas até no mesmo segundo
// sem perder o silêncio quando a entrada remota permanece inalterada.
type assinaturaCacheMR struct {
	existe       bool
	estado       string
	valorEm      string
	consultadoEm string
}

// LeituraSpecs é o ciclo do daemon que lê a spec registrada pela forja e guarda o conteúdo no cache
// da Central (central.GravarVersaoSpec). A ref é a branch de origem da MR da spec enquanto ela está
// aberta e a branch alvo depois de mesclada. Compartilha DetalheMR em memória com o enriquecedor de
// MR, compara a assinatura da pasta e dos .md diretos do épico antes de baixar blobs e mantém as
// falhas de versões de validação separadas da ref atual.
type LeituraSpecs struct {
	E   *Enriquecedor
	Log func(format string, args ...any)

	// LimiteCacheBytes limita a memória usada pelo cache local de arquivos; zero usa 32 MiB.
	LimiteCacheBytes int64

	// ultimo é a hora da última tentativa da ref atual e falhou diz se ela falhou; o ciclo só usa
	// para espaçar as consultas, e perdê-los num reinício só repete uma consulta.
	ultimo map[string]time.Time
	falhou map[string]bool

	// alvoConsultado guarda, por registro ativo, a hora da última consulta bem-sucedida à branch
	// alvo de uma MR mesclada (inclusive quando o merge foi observado localmente antes da Store).
	alvoConsultado map[chaveRegistroSpec]time.Time

	// urlsAtivas guarda as URLs de MR presentes na última seleção da Store para invalidar fechamento
	// local quando uma spec sai da fila e depois retorna reaberta.
	urlsAtivas map[string]bool

	// fechadoBaseline guarda a assinatura de FonteMR observada quando o fechamento local nasceu.
	fechadoBaseline map[string]assinaturaCacheMR

	// cache guarda a última versão confirmada (assinatura + arquivos) por registro ativo.
	cache      map[chaveRegistroSpec]*cacheSpecMemoria
	cacheBytes int64

	// falhasVal guarda o backoff e o último erro logado por validação ativa, sem marcar spec_leitura.
	falhasVal map[chaveValidacaoSpec]estadoFalhaValidacao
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
func (l *LeituraSpecs) podarMemoria(specs []central.SpecParaLer) {
	usAtivas := make(map[string]bool, len(specs))
	regsAtivos := make(map[chaveRegistroSpec]bool, len(specs))
	urlsAgora := make(map[string]bool, len(specs))
	valsAtivas := map[chaveValidacaoSpec]bool{}
	for _, s := range specs {
		chave := s.US.Chave()
		reg := chaveRegistroSpec{us: chave, mrURL: s.MRURL, caminho: s.Caminho}
		usAtivas[chave] = true
		regsAtivos[reg] = true
		urlsAgora[normalizarURLMR(s.MRURL)] = true
		for _, v := range s.Validacoes {
			if !s.Versoes[v] {
				valsAtivas[chaveValidacaoSpec{reg: reg, sha: v}] = true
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
			delete(l.falhou, k)
		}
	}
	for reg := range l.alvoConsultado {
		if !regsAtivos[reg] {
			delete(l.alvoConsultado, reg)
		}
	}
	for reg, ent := range l.cache {
		if !regsAtivos[reg] {
			l.cacheBytes -= ent.bytes
			delete(l.cache, reg)
		}
	}
	for cv := range l.falhasVal {
		if !valsAtivas[cv] {
			delete(l.falhasVal, cv)
		}
	}
}

func assinaturaDeCacheMR(cacheMR map[string]central.Cache, rawURL string) (assinaturaCacheMR, time.Time, bool) {
	c, ok := cacheMR[rawURL]
	if !ok {
		c, ok = cacheMR[normalizarURLMR(rawURL)]
	}
	if !ok || c.Valor == nil || c.ValorEm == nil {
		return assinaturaCacheMR{}, time.Time{}, false
	}
	var v central.ValorMR
	if json.Unmarshal(c.Valor, &v) != nil {
		return assinaturaCacheMR{}, time.Time{}, false
	}
	tRemoto, err := time.Parse(time.RFC3339, *c.ValorEm)
	if err != nil {
		return assinaturaCacheMR{}, time.Time{}, false
	}
	return assinaturaCacheMR{
		existe:       true,
		estado:       v.Estado,
		valorEm:      *c.ValorEm,
		consultadoEm: c.ConsultadoEm,
	}, tRemoto, true
}

func (l *LeituraSpecs) registrarBaselineFechada(ctx context.Context, rawURL string) {
	chave := normalizarURLMR(rawURL)
	if l.fechadoBaseline == nil {
		l.fechadoBaseline = map[string]assinaturaCacheMR{}
	}
	if _, ok := l.fechadoBaseline[chave]; ok {
		return
	}
	cacheMR, err := l.E.St.LerCache(ctx, central.FonteMR)
	if err != nil {
		l.fechadoBaseline[chave] = assinaturaCacheMR{}
		return
	}
	ass, _, _ := assinaturaDeCacheMR(cacheMR, rawURL)
	l.fechadoBaseline[chave] = ass
}

// reconciliarFechadasLocais consulta o cache remoto de FonteMR somente quando existe alguma spec
// na fila com fechamento memorizado localmente. Se outro processo gravou um estado não-fechado
// mais recente em FonteMR (inclusive no mesmo segundo, quando a entrada mudou desde o baseline
// capturado no fechamento), invalida o fechamento local.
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
		if !ok || ass.estado == "" || ass.estado == "fechada" {
			continue
		}
		fechadoSeg := p.fechadoEm.UTC().Truncate(time.Second)
		chave := normalizarURLMR(p.url)
		base := l.fechadoBaseline[chave]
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
	l.podarMemoria(specs)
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
		l.ultimo, l.falhou = map[string]time.Time{}, map[string]bool{}
	}
	if l.alvoConsultado == nil {
		l.alvoConsultado = map[chaveRegistroSpec]time.Time{}
	}
	if l.falhasVal == nil {
		l.falhasVal = map[chaveValidacaoSpec]estadoFalhaValidacao{}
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
		if l.falhou[chave] {
			if t, ok := l.ultimo[chave]; ok && agora.Sub(t) < EsperaAposFalha {
				tentarAtual = false
			}
		} else if s.SHAAtual != "" && s.Erro == nil {
			if tAlvo, ok := l.alvoConsultado[reg]; ok {
				if agora.Sub(tAlvo) < IntervaloMesclada {
					tentarAtual = false
				}
			} else if s.Mesclada {
				if t, ok := l.ultimo[chave]; ok && agora.Sub(t) < IntervaloMesclada {
					tentarAtual = false
				}
			}
		}

		shaAtual := s.SHAAtual
		shaTentado := ""
		if tentarAtual {
			l.ultimo[chave] = agora
			res := l.lerAtual(ctx, s, reg)
			shaTentado = res.shaTentado
			switch {
			case res.errBanco != nil:
				primeiro = errors.Join(primeiro, res.errBanco)
				// Erro de escrita/marcação aplica espera de 60 s para a ref atual e para validação
				// coincidente no mesmo SHA, sem gravar erro falso de forja nem promover cache.
				l.falhou[chave] = true
				if shaTentado != "" {
					cv := chaveValidacaoSpec{reg: reg, sha: shaTentado}
					prev := l.falhasVal[cv]
					prev.ultimoEm = agora
					l.falhasVal[cv] = prev
				}
			case res.errForja != nil:
				l.falhou[chave] = true
				f := comoFalha(res.errForja)
				if f.Codigo == ErrAutenticacao {
					if e := l.E.St.Suspender(ctx, fj.ferramenta, *f.cache()); e != nil && primeiro == nil {
						primeiro = e
					}
					sus[fj.ferramenta] = central.Erro{Codigo: f.Codigo, Mensagem: f.Mensagem, Em: agora.UTC().Format("2006-01-02T15:04:05Z")}
				}
				// Compartilha o backoff com qualquer validação aberta no mesmo SHA que acabou de falhar.
				if shaTentado != "" && f.Codigo != ErrAutenticacao {
					cv := chaveValidacaoSpec{reg: reg, sha: shaTentado}
					l.falhasVal[cv] = estadoFalhaValidacao{ultimoEm: agora, codigo: f.Codigo, mensagem: f.Mensagem}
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
				l.falhou[chave] = false
				if res.fechada {
					l.registrarBaselineFechada(ctx, s.MRURL)
					continue
				}
				delete(l.fechadoBaseline, normalizarURLMR(s.MRURL))
				if res.consultouAlvo {
					l.alvoConsultado[reg] = agora
				}
				shaAtual = res.shaLido
				delete(l.falhasVal, chaveValidacaoSpec{reg: reg, sha: shaAtual})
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
			cv := chaveValidacaoSpec{reg: reg, sha: v}
			agoraVal := l.E.agora()
			if fv, ok := l.falhasVal[cv]; ok && agoraVal.Sub(fv.ultimoEm) < EsperaAposFalha {
				continue
			}
			errForja, errBanco := l.lerValidacao(ctx, s, reg, v)
			switch {
			case errBanco != nil:
				primeiro = errors.Join(primeiro, errBanco)
				prev := l.falhasVal[cv]
				prev.ultimoEm = agoraVal
				l.falhasVal[cv] = prev
			case errForja != nil:
				f := comoFalha(errForja)
				if f.Codigo == ErrAutenticacao {
					if e := l.E.St.Suspender(ctx, fj.ferramenta, *f.cache()); e != nil && primeiro == nil {
						primeiro = e
					}
					sus[fj.ferramenta] = central.Erro{Codigo: f.Codigo, Mensagem: f.Mensagem, Em: agoraVal.UTC().Format("2006-01-02T15:04:05Z")}
				}
				prev := l.falhasVal[cv]
				if prev.codigo != f.Codigo || prev.mensagem != f.Mensagem {
					l.logf("spec %s: leitura validação %s: %s", chave, shaCurto(v), f.Error())
				}
				l.falhasVal[cv] = estadoFalhaValidacao{ultimoEm: agoraVal, codigo: f.Codigo, mensagem: f.Mensagem}
				if f.Codigo == ErrAutenticacao {
					break validacoes
				}
			default:
				delete(l.falhasVal, cv)
				l.logf("spec %s: validação lida em %s", chave, shaCurto(v))
			}
		}
	}
	return primeiro
}

type resultadoLeituraAtual struct {
	shaLido       string
	shaTentado    string
	fechada       bool
	consultouAlvo bool
	errForja      error
	errBanco      error
}

// lerAtual lê a ref atual da spec, reutilizando DetalheMR em memória e a assinatura da árvore.
// Separa falhas da forja (gravadas em spec_leitura) de erros do banco/API (retornados ao daemon)
// e sempre devolve shaTentado quando o SHA já foi resolvido antes de falhar.
func (l *LeituraSpecs) lerAtual(ctx context.Context, s central.SpecParaLer, reg chaveRegistroSpec) resultadoLeituraAtual {
	d, err := l.E.obterDetalheMR(ctx, s.MRURL, false, true)
	if err != nil {
		return resultadoLeituraAtual{errForja: err}
	}
	if !s.Mesclada && d.Estado == "fechada" {
		return resultadoLeituraAtual{fechada: true}
	}
	// O estado mesclada já confirmado pela Store prevalece sobre detalhe local antigo.
	mesclada := s.Mesclada || d.Estado == "mesclada"
	var sha string
	consultouAlvo := false
	if mesclada {
		if d.Alvo == "" {
			if d, err = l.E.obterDetalheMR(ctx, s.MRURL, true, false); err != nil {
				return resultadoLeituraAtual{errForja: err}
			}
		}
		if sha, err = l.E.F.SHADaBranch(ctx, s.MRURL, d.Alvo); err != nil {
			return resultadoLeituraAtual{errForja: err}
		}
		consultouAlvo = true
	} else {
		sha = d.Head
	}
	if sha == "" {
		return resultadoLeituraAtual{errForja: &Falha{Codigo: ErrRespostaInvalida, Mensagem: "a forja não disse o SHA da ref da MR da spec"}}
	}
	if s.Versoes[sha] {
		if s.SHAAtual != sha || s.Erro != nil {
			if err := l.E.St.MarcarLeituraSpec(ctx, s.US, sha); err != nil {
				return resultadoLeituraAtual{shaTentado: sha, errBanco: err}
			}
			l.logf("spec %s: lida em %s", s.US.Chave(), shaCurto(sha))
		}
		return resultadoLeituraAtual{shaLido: sha, shaTentado: sha, consultouAlvo: consultouAlvo}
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
	return resultadoLeituraAtual{shaLido: sha, shaTentado: sha, consultouAlvo: consultouAlvo}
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
