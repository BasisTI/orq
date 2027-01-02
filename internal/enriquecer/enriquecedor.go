package enriquecer

import (
	"context"
	"fmt"
	"github.com/BasisTI/orq/internal/api"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// TTLs padrão de cada fonte. O Herdr é consultado a cada tick do daemon.
var TTLPadrao = map[string]time.Duration{
	central.FonteHerdr: 5 * time.Second,
	central.FonteMR:    60 * time.Second,
	central.FonteTaiga: 5 * time.Minute,
}

// SuspensaoPadrao é quanto uma ferramenta fica sem ser chamada depois de erro de autenticação.
const SuspensaoPadrao = 30 * time.Minute

// JanelaEncerradasPadrao é por quanto tempo o daemon segue consultando MRs não terminais de ondas
// recém-encerradas. TTLMREncerradaPadrao é o TTL longo usado nessas consultas.
const (
	JanelaEncerradasPadrao = 24 * time.Hour
	TTLMREncerradaPadrao   = 15 * time.Minute
)

// Enriquecedor consulta as fontes e grava o cache.
type Enriquecedor struct {
	St api.Central
	F  Ferramentas
	// Now é o relógio do TTL; nil usa time.Now.
	Now func() time.Time
	// TTL por fonte; fonte ausente usa TTLPadrao.
	TTL map[string]time.Duration
	// Suspensao é a pausa depois de erro de autenticação; zero usa SuspensaoPadrao.
	Suspensao time.Duration
	// JanelaEncerradas é quanto tempo após o encerramento da onda MRs não terminais seguem sendo
	// consultadas pelo daemon; zero usa JanelaEncerradasPadrao.
	JanelaEncerradas time.Duration
	// TTLMREncerrada é o TTL das MRs não terminais de ondas encerradas dentro da janela; zero usa
	// TTLMREncerradaPadrao.
	TTLMREncerrada time.Duration
	// ConsultarDesktop consulta o snapshot de uma sessão herdr-core (hc connect) sem criar
	// ciclo de import com internal/runtime (S9 / A6).
	ConsultarDesktop func(ctx context.Context, canal string) (central.SessaoHerdr, error)
	// Telemetria, quando definida, contabiliza chamadas locais (herdr, hc, gitlab, github, taiga)
	// para envio best-effort à Central (US #195).
	Telemetria *TelemetriaDaemon

	cacheMR cacheDetalheMR
}

// Opcoes de uma atualização. Fontes vazio quer dizer todas.
type Opcoes struct {
	Fontes []string
	Forcar bool // ignora TTL e suspensão
}

// Resultado conta o que cada fonte fez.
type Resultado struct {
	Fontes map[string]*ResultadoFonte `json:"fontes"`
	Tokens *ResultadoTokens           `json:"tokens"`
}

// ResultadoFonte conta as consultas de uma fonte.
type ResultadoFonte struct {
	Consultadas int         `json:"consultadas"`
	EmDia       int         `json:"em_dia"`    // puladas pelo TTL
	Suspensas   int         `json:"suspensas"` // puladas por suspensão de autenticação
	Erros       []ErroChave `json:"erros"`
}

// EstadoConsulta é o desfecho individual de uma chave numa execução do enriquecedor, separado
// dos totais agregados de ResultadoFonte.
type EstadoConsulta string

const (
	ConsultaOK       EstadoConsulta = "ok"
	ConsultaEmDia    EstadoConsulta = "em_dia"
	ConsultaSuspensa EstadoConsulta = "suspensa"
	ConsultaErro     EstadoConsulta = "erro"
)

// ErroChave é a falha da consulta de uma chave (URL da MR, projeto/ref, ou "" no Herdr).
type ErroChave struct {
	Chave string       `json:"chave"`
	Erro  central.Erro `json:"erro"`
}

func (e *Enriquecedor) agora() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Enriquecedor) ttl(fonte string) time.Duration {
	if d, ok := e.TTL[fonte]; ok {
		return d
	}
	return TTLPadrao[fonte]
}

func (e *Enriquecedor) janelaEncerradas() time.Duration {
	if e.JanelaEncerradas > 0 {
		return e.JanelaEncerradas
	}
	return JanelaEncerradasPadrao
}

func (e *Enriquecedor) ttlMREncerrada() time.Duration {
	if e.TTLMREncerrada > 0 {
		return e.TTLMREncerrada
	}
	return TTLMREncerradaPadrao
}

// MRTerminal diz se o estado já conhecido da MR é terminal (mesclada ou fechada).
func MRTerminal(m central.MR) bool {
	return m.Estado != nil && (*m.Estado == "mesclada" || *m.Estado == "fechada")
}

// emDia diz se a última consulta da chave ainda vale pelo TTL da fonte.
func (e *Enriquecedor) emDia(c central.Cache, ok bool, fonte string) bool {
	return e.emDiaComTTL(c, ok, e.ttl(fonte))
}

func (e *Enriquecedor) emDiaComTTL(c central.Cache, ok bool, ttl time.Duration) bool {
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339, c.ConsultadoEm)
	return err == nil && e.agora().Sub(t) < ttl
}

// ValidarFontes confere os nomes de --fonte.
func ValidarFontes(fs []string) error {
	for _, f := range fs {
		if !contem(central.Fontes, f) {
			return fmt.Errorf("fonte %q desconhecida: use %s", f, strings.Join(central.Fontes, ", "))
		}
	}
	return nil
}

// Atualizar consulta as fontes pedidas. Falha de uma consulta fica no cache e no Resultado;
// o erro devolvido é só o do banco.
func (e *Enriquecedor) Atualizar(ctx context.Context, op Opcoes) (Resultado, error) {
	fontes := op.Fontes
	if len(fontes) == 0 {
		fontes = central.Fontes
	}
	res := Resultado{Fontes: map[string]*ResultadoFonte{}}
	incluirEncerradas := contem(fontes, central.FonteMR)
	snap, err := e.St.SnapshotProprio(ctx, incluirEncerradas)
	if err != nil {
		return res, err
	}
	for _, f := range central.Fontes {
		if !contem(fontes, f) {
			continue
		}
		var r ResultadoFonte
		switch f {
		case central.FonteHerdr:
			r, err = e.atualizarHerdr(ctx, op.Forcar)
		case central.FonteMR:
			r, err = e.atualizarMRs(ctx, snap, op.Forcar)
		case central.FonteTaiga:
			r, err = e.atualizarTaiga(ctx, snap, op.Forcar)
		}
		if r.Erros == nil {
			r.Erros = []ErroChave{}
		}
		res.Fontes[f] = &r
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// AtualizarHerdr consulta o Herdr agora, sem olhar o TTL (o tick do daemon).
func (e *Enriquecedor) AtualizarHerdr(ctx context.Context) (ResultadoFonte, error) {
	return e.atualizarHerdr(ctx, true)
}

func (e *Enriquecedor) atualizarHerdr(ctx context.Context, forcar bool) (ResultadoFonte, error) {
	var r ResultadoFonte
	type domDesktop struct {
		canal  string
		coreID string
	}
	sessoesDesktop := map[domDesktop]bool{}
	temLegado := false

	if snap, err := e.St.SnapshotProprio(ctx, false); err == nil {
		for _, c := range snap.Coordenadores {
			if c.Runtime == central.RuntimeHerdrCore {
				sessoesDesktop[domDesktop{canal: c.CanalRuntime, coreID: c.CoreID}] = true
			} else if c.PaneID != nil && *c.PaneID != "" {
				temLegado = true
			}
			for _, o := range c.Ondas {
				if o.Runtime == central.RuntimeHerdrCore {
					sessoesDesktop[domDesktop{canal: o.CanalRuntime, coreID: o.CoreID}] = true
				} else {
					temLegado = true
				}
			}
		}
	}

	// S9: coleta todas as sessões Desktop (herdr-core) gravando no cache particionado por domínio.
	if e.ConsultarDesktop != nil && len(sessoesDesktop) > 0 {
		for dom := range sessoesDesktop {
			r.Consultadas++
			ini := time.Now()
			sess, err := e.ConsultarDesktop(ctx, dom.canal)
			if e.Telemetria != nil {
				e.Telemetria.RegistrarIntegracao("hc", err == nil, time.Since(ini))
			}
			coreID := dom.coreID
			if err == nil && coreID == "" {
				coreID = sess.CoreID
			}
			chave := "sessao:" + central.RuntimeHerdrCore + ":" + dom.canal + ":" + coreID
			if err != nil {
				ce := comoFalha(err).cache()
				r.Erros = append(r.Erros, ErroChave{Chave: chave, Erro: *ce})
				_ = e.St.GravarCache(ctx, central.FonteHerdr, chave, nil, ce)
				continue
			}
			// Delta de S9: valida que o core_id retornado pelo hc corresponde estritamente ao core_id
			// esperado na chave do cache. Se divergir (ex.: core reiniciou A -> B), interrompe a
			// atualização de A e grava erro explícito em vez de poluir A com terminais de B.
			if dom.coreID != "" && strings.TrimSpace(sess.CoreID) != dom.coreID {
				ce := &central.Erro{
					Codigo:   "core_id_divergente",
					Mensagem: fmt.Sprintf("core_id divergente no canal %q: esperado %s, obtido %s", dom.canal, dom.coreID, strings.TrimSpace(sess.CoreID)),
				}
				r.Erros = append(r.Erros, ErroChave{Chave: chave, Erro: *ce})
				_ = e.St.GravarCache(ctx, central.FonteHerdr, chave, nil, ce)
				continue
			}
			if gerr := e.St.GravarCache(ctx, central.FonteHerdr, chave, sess, nil); gerr != nil {
				return r, gerr
			}
		}
		if !temLegado {
			return r, nil
		}
	}

	if !forcar {
		cs, err := e.St.LerCache(ctx, central.FonteHerdr)
		if err != nil {
			return r, err
		}
		if c, ok := cs[""]; e.emDia(c, ok, central.FonteHerdr) {
			r.EmDia++
			return r, nil
		}
	}
	r.Consultadas++
	iniHerdr := time.Now()
	s, err := e.F.ConsultarHerdr(ctx)
	if e.Telemetria != nil {
		e.Telemetria.RegistrarIntegracao("herdr", err == nil, time.Since(iniHerdr))
	}
	if err != nil {
		ce := comoFalha(err).cache()
		r.Erros = append(r.Erros, ErroChave{Erro: *ce})
		return r, e.St.GravarCache(ctx, central.FonteHerdr, "", nil, ce)
	}
	return r, e.St.GravarCache(ctx, central.FonteHerdr, "", s, nil)
}

// suspensa diz se a ferramenta está suspensa por autenticação e a pausa ainda não acabou.
func (e *Enriquecedor) suspensa(sus map[string]central.Erro, ferramenta string) bool {
	s, ok := sus[ferramenta]
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339, s.Em)
	pausa := e.Suspensao
	if pausa == 0 {
		pausa = SuspensaoPadrao
	}
	return err != nil || e.agora().Sub(t) < pausa
}

// consultaChave é o laço comum de MR e Taiga: TTL, suspensão, consulta e gravação.
type consultaChave struct {
	chave      string
	ferramenta string
	ttl        time.Duration // zero usa e.ttl(fonte)
	consultar  func() (any, error)
	gravar     func(valor any, erro *central.Erro) error
}

func (e *Enriquecedor) consultarChaves(ctx context.Context, fonte string, cs []consultaChave, forcar bool) (ResultadoFonte, error) {
	r, _, err := e.consultarChavesDetalhe(ctx, fonte, cs, forcar)
	return r, err
}

func (e *Enriquecedor) consultarChavesDetalhe(ctx context.Context, fonte string, cs []consultaChave, forcar bool) (ResultadoFonte, map[string]EstadoConsulta, error) {
	var r ResultadoFonte
	estados := make(map[string]EstadoConsulta, len(cs))
	cache, err := e.St.LerCache(ctx, fonte)
	if err != nil {
		return r, estados, err
	}
	sus, err := e.St.Suspensoes(ctx)
	if err != nil {
		return r, estados, err
	}
	novas := map[string]bool{}
	for _, c := range cs {
		if ctx.Err() != nil {
			return r, estados, ctx.Err()
		}
		ttl := c.ttl
		if ttl <= 0 {
			ttl = e.ttl(fonte)
		}
		if l, ok := cache[c.chave]; !forcar && e.emDiaComTTL(l, ok, ttl) {
			r.EmDia++
			estados[c.chave] = ConsultaEmDia
			continue
		}
		// --forcar passa por cima da suspensão anterior, não da que nasceu nesta execução.
		if (!forcar && e.suspensa(sus, c.ferramenta)) || novas[c.ferramenta] {
			r.Suspensas++
			estados[c.chave] = ConsultaSuspensa
			continue
		}
		r.Consultadas++
		ini := time.Now()
		v, err := c.consultar()
		if e.Telemetria != nil {
			e.Telemetria.RegistrarIntegracao(c.ferramenta, err == nil, time.Since(ini))
		}
		if err != nil {
			f := comoFalha(err)
			r.Erros = append(r.Erros, ErroChave{Chave: c.chave, Erro: *f.cache()})
			estados[c.chave] = ConsultaErro
			if err := gravarOuAnotar(&r, c, nil, f.cache()); err != nil {
				return r, estados, err
			}
			if f.Codigo == ErrAutenticacao {
				// Não tenta login nem define token: para de chamar a ferramenta e registra.
				if err := e.St.Suspender(ctx, c.ferramenta, *f.cache()); err != nil {
					return r, estados, err
				}
				novas[c.ferramenta] = true
				sus[c.ferramenta] = central.Erro{Codigo: f.Codigo, Mensagem: f.Mensagem, Em: e.agora().UTC().Format(time.RFC3339)}
			}
			continue
		}
		if _, ok := sus[c.ferramenta]; ok {
			if err := e.St.Retomar(ctx, c.ferramenta); err != nil {
				return r, estados, err
			}
			delete(sus, c.ferramenta)
		}
		antesErros := len(r.Erros)
		if err := gravarOuAnotar(&r, c, v, nil); err != nil {
			return r, estados, err
		}
		if len(r.Erros) > antesErros {
			estados[c.chave] = ConsultaErro
		} else {
			estados[c.chave] = ConsultaOK
		}
	}
	return r, estados, nil
}

// gravarOuAnotar grava a consulta de uma chave. A recusa do servidor por falta de posse (a US ou a
// MR mudou de dono depois do snapshot) fica no resultado e não interrompe as outras chaves.
func gravarOuAnotar(r *ResultadoFonte, c consultaChave, valor any, erro *central.Erro) error {
	err := c.gravar(valor, erro)
	if err == nil {
		return nil
	}
	if x := output.AsError(err); x.Code == central.CodigoSomenteComunicacao || x.Code == "nao_encontrado" {
		r.Erros = append(r.Erros, ErroChave{Chave: c.chave, Erro: central.Erro{Codigo: x.Code, Mensagem: x.Cause}})
		return nil
	}
	return err
}

func (e *Enriquecedor) consultaMR(ctx context.Context, url string, ttl time.Duration, forcar bool) consultaChave {
	ferramenta := "gh"
	if fj, err := forjaDe(url); err == nil {
		ferramenta = fj.ferramenta
	}
	return consultaChave{
		chave: url, ferramenta: ferramenta, ttl: ttl,
		consultar: func() (any, error) { return e.consultarMR(ctx, url, forcar) },
		gravar: func(v any, erro *central.Erro) error {
			vm, _ := v.(central.ValorMR)
			return e.St.GravarMR(ctx, url, vm, erro)
		},
	}
}

// URLsMRsNaoTerminais devolve as URLs deduplicadas, na ordem da onda, das MRs ainda não terminais.
func URLsMRsNaoTerminais(o central.Onda) []string {
	var urls []string
	vistas := map[string]bool{}
	for _, u := range o.US {
		for _, m := range u.MRs {
			if MRTerminal(m) || vistas[m.URL] {
				continue
			}
			vistas[m.URL] = true
			urls = append(urls, m.URL)
		}
	}
	return urls
}

// AtualizarMRsURLs consulta as MRs das URLs dadas e grava o estado na Central.
func (e *Enriquecedor) AtualizarMRsURLs(ctx context.Context, urls []string, forcar bool) (ResultadoFonte, error) {
	r, _, err := e.AtualizarMRsURLsDetalhe(ctx, urls, forcar)
	return r, err
}

// AtualizarMRsURLsDetalhe é AtualizarMRsURLs devolvendo também o desfecho individual por URL.
func (e *Enriquecedor) AtualizarMRsURLsDetalhe(ctx context.Context, urls []string, forcar bool) (ResultadoFonte, map[string]EstadoConsulta, error) {
	var cs []consultaChave
	vistas := map[string]bool{}
	for _, u := range urls {
		if u == "" || vistas[u] {
			continue
		}
		vistas[u] = true
		cs = append(cs, e.consultaMR(ctx, u, 0, forcar))
	}
	if len(cs) == 0 {
		return ResultadoFonte{Erros: []ErroChave{}}, map[string]EstadoConsulta{}, nil
	}
	r, estados, err := e.consultarChavesDetalhe(ctx, central.FonteMR, cs, forcar)
	if r.Erros == nil {
		r.Erros = []ErroChave{}
	}
	return r, estados, err
}

// AtualizarMRsOnda consulta forçadamente as MRs não terminais de uma onda (usado antes de encerrar).
func (e *Enriquecedor) AtualizarMRsOnda(ctx context.Context, o central.Onda) (ResultadoFonte, error) {
	return e.AtualizarMRsURLs(ctx, URLsMRsNaoTerminais(o), true)
}

// AtualizarUS consulta as fontes pedidas (mr e/ou taiga; padrão ambas) apenas para a US dada,
// mesmo que a onda dela esteja encerrada.
func (e *Enriquecedor) AtualizarUS(ctx context.Context, u central.US, op Opcoes) (Resultado, error) {
	fontes := op.Fontes
	if len(fontes) == 0 {
		fontes = []string{central.FonteMR, central.FonteTaiga}
	}
	res := Resultado{Fontes: map[string]*ResultadoFonte{}}
	for _, f := range []string{central.FonteMR, central.FonteTaiga} {
		if !contem(fontes, f) {
			continue
		}
		var r ResultadoFonte
		var err error
		switch f {
		case central.FonteMR:
			urls := make([]string, 0, len(u.MRs))
			for _, m := range u.MRs {
				urls = append(urls, m.URL)
			}
			r, err = e.AtualizarMRsURLs(ctx, urls, op.Forcar)
		case central.FonteTaiga:
			chave, alvo := u.Chave, refs.US{Projeto: u.Projeto, Ref: u.Ref}
			cs := []consultaChave{{
				chave: chave, ferramenta: "taiga",
				consultar: func() (any, error) { return e.F.ConsultarTaiga(ctx, alvo.Projeto, alvo.Ref) },
				gravar: func(v any, erro *central.Erro) error {
					if erro != nil {
						return e.St.GravarCache(ctx, central.FonteTaiga, chave, nil, erro)
					}
					return e.St.GravarCache(ctx, central.FonteTaiga, chave, v, nil)
				},
			}}
			r, err = e.consultarChaves(ctx, central.FonteTaiga, cs, op.Forcar)
		}
		if r.Erros == nil {
			r.Erros = []ErroChave{}
		}
		res.Fontes[f] = &r
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

func (e *Enriquecedor) atualizarMRs(ctx context.Context, snap central.Snapshot, forcar bool) (ResultadoFonte, error) {
	var cs []consultaChave
	vistas := map[string]bool{}
	// Primeiro as ondas abertas: URL compartilhada com onda encerrada prevalece com TTL normal.
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			for _, u := range o.US {
				for _, m := range u.MRs {
					if vistas[m.URL] {
						continue
					}
					vistas[m.URL] = true
					cs = append(cs, e.consultaMR(ctx, m.URL, 0, forcar))
				}
			}
		}
	}
	// Depois as ondas encerradas recentemente: só MRs não terminais, com TTL longo.
	agora := e.agora()
	janela := e.janelaEncerradas()
	ttlEnc := e.ttlMREncerrada()
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			if o.EncerradaEm == nil {
				continue
			}
			enc, err := time.Parse(time.RFC3339, *o.EncerradaEm)
			if err != nil || agora.Sub(enc) > janela {
				continue
			}
			for _, u := range o.US {
				for _, m := range u.MRs {
					if MRTerminal(m) || vistas[m.URL] {
						continue
					}
					vistas[m.URL] = true
					cs = append(cs, e.consultaMR(ctx, m.URL, ttlEnc, forcar))
				}
			}
		}
	}
	return e.consultarChaves(ctx, central.FonteMR, cs, forcar)
}

func (e *Enriquecedor) atualizarTaiga(ctx context.Context, snap central.Snapshot, forcar bool) (ResultadoFonte, error) {
	var cs []consultaChave
	vistas := map[string]bool{}
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			for _, u := range o.US {
				if vistas[u.Chave] {
					continue
				}
				vistas[u.Chave] = true
				chave, alvo := u.Chave, refs.US{Projeto: u.Projeto, Ref: u.Ref}
				cs = append(cs, consultaChave{
					chave: chave, ferramenta: "taiga",
					consultar: func() (any, error) { return e.F.ConsultarTaiga(ctx, alvo.Projeto, alvo.Ref) },
					gravar: func(v any, erro *central.Erro) error {
						if erro != nil {
							return e.St.GravarCache(ctx, central.FonteTaiga, chave, nil, erro)
						}
						return e.St.GravarCache(ctx, central.FonteTaiga, chave, v, nil)
					},
				})
			}
		}
	}
	return e.consultarChaves(ctx, central.FonteTaiga, cs, forcar)
}

func contem(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}
