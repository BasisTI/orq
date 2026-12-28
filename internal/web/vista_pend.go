package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// PendContexto identifica a origem de uma pendência: projeto (com tom), onda (#ID, título e link),
// usuário/dono e máquina (quando disponíveis no snapshot). Dono fica vazio quando a onda é de quem
// pede e não há pendência de outra pessoa à vista (semDonoProprio, soDonosDeOutros).
type PendContexto struct {
	Projeto    ProjetoTag
	OndaID     int64
	OndaHref   string
	OndaTitulo string
	Dono       string
	donoID     string
	Maquina    *MaqVista
}

// semDonoProprio tira o selo de dono da pendência que é de quem pede: fora de uma lista, ele só
// informa quando a onda é de outra pessoa.
func (c *PendContexto) semDonoProprio(eu string) {
	if c != nil && c.donoID == eu {
		c.Dono = ""
	}
}

// soDonosDeOutros tira o selo de dono de todos os itens quando nenhum é de outra pessoa (a visão
// de um operador só); com alguém mais na lista, todos o mantêm. Sem eu, todo dono é outra pessoa.
func soDonosDeOutros(eu string, grupos ...[]PendItem) {
	for _, g := range grupos {
		for _, it := range g {
			if c := it.Contexto; c != nil && c.donoID != "" && c.donoID != eu {
				return
			}
		}
	}
	for _, g := range grupos {
		for _, it := range g {
			if it.Contexto != nil {
				it.Contexto.Dono = ""
			}
		}
	}
}

type infoOnda struct {
	titulo  string
	dono    string
	donoID  string
	maquina *MaqVista
}

func infoOndaDe(o central.Onda) infoOnda {
	return infoOnda{
		titulo:  o.Titulo,
		dono:    nomeDono(o.Dono),
		donoID:  nomeDonoID(o.Dono),
		maquina: maqDaOnda(o),
	}
}

func infoOndaDePend(o central.OndaPendencia) infoOnda {
	var maq *MaqVista
	if o.Maquina != nil {
		v := maqVista(*o.Maquina)
		maq = &v
	}
	return infoOnda{
		titulo:  o.Titulo,
		dono:    nomeDono(o.Dono),
		donoID:  nomeDonoID(o.Dono),
		maquina: maq,
	}
}

func infosOndasDe(snap central.Snapshot) map[int64]infoOnda {
	m := make(map[int64]infoOnda)
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			m[o.ID] = infoOndaDe(o)
		}
	}
	return m
}

func infosOndasDePendenciasWeb(pw central.PendenciasWeb) map[int64]infoOnda {
	return infosOndasDeSlice(pw.Ondas)
}

func infosOndasDeSlice(ondas []central.OndaPendencia) map[int64]infoOnda {
	m := make(map[int64]infoOnda, len(ondas))
	for _, o := range ondas {
		m[o.ID] = infoOndaDePend(o)
	}
	return m
}

func tonsDeProjetos(ps []central.ProjetoTom) map[string]int {
	m := make(map[string]int, len(ps))
	for _, p := range ps {
		m[p.Projeto] = p.Indice % 4
	}
	return m
}

func contextoPendDe(p central.Pendencia, ondas map[int64]infoOnda, tons map[string]int) *PendContexto {
	u := p.RefUS()
	ctx := &PendContexto{
		Projeto: ProjetoTag{Slug: u.Projeto, Tom: tons[u.Projeto]},
		OndaID:  p.OndaID,
	}
	if p.OndaID > 0 {
		ctx.OndaHref = "/onda/" + strconv.FormatInt(p.OndaID, 10)
	}
	if info, ok := ondas[p.OndaID]; ok {
		ctx.OndaTitulo = info.titulo
		ctx.Dono, ctx.donoID = info.dono, info.donoID
		ctx.Maquina = info.maquina
	}
	return ctx
}

// PendItem é uma pendência como a Central a desenha: um <details> fechado, só com o resumo. O
// corpo (contexto, opções, formulário) é buscado em CorpoHref na primeira abertura. O mesmo item
// serve à US e à aba Pendências (spec §2.2 e §5.3).
type PendItem struct {
	Versao                      int
	Anchor, ID, Href, CorpoHref string
	Tipo, Icone, Titulo, Idade  string
	Estado                      string
	Respondida, Resolvida       bool
	SemDetalhe                  bool
	SemCoordenador              bool
	// Contexto traz projeto, onda, dono e máquina; preenchido na aba Pendências.
	Contexto *PendContexto
	// Nova marca o item que acabou de ser respondido: ele pisca uma vez.
	Nova bool
	// Oob: o /vivo troca o item no lugar (hx-swap-oob).
	Oob bool
}

// PendMuda é o que o /vivo faz com uma pendência da lista de uma US: "inserir" (no fim do
// elemento Alvo), "trocar" (o item mudou de estado) ou "remover" (saiu da lista).
type PendMuda struct {
	Acao, Alvo string
	Item       PendItem
}

var iconesTipo = map[string]string{"decisao": "decisao", "autorizacao": "autoriza", "duvida": "duvida", "validacao": "autoriza"}

// rotulosTipo é o tipo da pendência como a pessoa o lê; o código (sem acento) fica no estado e na API.
var rotulosTipo = map[string]string{"decisao": "decisão", "autorizacao": "autorização", "duvida": "dúvida", "validacao": "validação"}

// rotuloTipo escreve o tipo da pendência em português; o tipo que esta versão não conhece sai como veio.
func rotuloTipo(tipo string) string {
	if r, ok := rotulosTipo[tipo]; ok {
		return r
	}
	return tipo
}

// seloEstadoPend é o selo do estado da pendência na página dela: o mesmo vocabulário da Central.
func seloEstadoPend(estado string) Selo {
	switch estado {
	case central.EstadoAberta:
		return Selo{Cls: "aviso-forte", Texto: "espera você", Icone: "user"}
	case central.EstadoRespondida:
		return Selo{Cls: "ok", Texto: "respondida", Icone: "check"}
	}
	return Selo{Cls: "apagado", Texto: estado}
}

// pendItemDe monta o item do resumo de uma pendência do snapshot. Não lê relógio: recebe agora.
func pendItemDe(p central.Pendencia, agora time.Time) PendItem {
	u := p.RefUS()
	href := refs.RotaPendencia(u.Projeto, u.Ref, p.Numero)
	return PendItem{
		Anchor: "pend-" + u.Projeto + "-" + strconv.Itoa(u.Ref) + "-" + strconv.Itoa(p.Numero),
		ID:     p.ID, Href: href, CorpoHref: href + "/corpo",
		Tipo: rotuloTipo(p.Tipo), Icone: iconesTipo[p.Tipo], Titulo: p.Texto, Idade: central.Idade(p.AbertaEm, agora),
		Versao: p.RespostaVersao, Estado: p.Estado,
		Respondida: p.Estado == central.EstadoRespondida,
		Resolvida:  p.Estado == central.EstadoResolvida,
		SemDetalhe: !p.TemDetalhe && p.Tipo != "validacao", SemCoordenador: p.SemCoordenador,
	}
}

// FiltroPend são os filtros da aba Pendências, como vieram da URL ou já normalizados.
// Aba é "atuais" (padrão, omitido na URL) ou "historico". Pagina <= 1 é omitida na URL.
// Usuario (o dono da onda) só vale para o Gerente na aba Atuais. Eu é quem pede (o id) e não é
// filtro nem vai à URL: decide se o selo de dono aparece.
type FiltroPend struct {
	Aba                           string
	Pagina                        int
	Usuario, Projeto, Coord, Onda string
	Eu                            string
}

// EhHistorico diz se o filtro aponta para a aba Histórico.
func (f FiltroPend) EhHistorico() bool {
	return f.Aba == central.AbaPendenciasHistorico
}

// Query é a query canônica do filtro (só o que não está no padrão, sempre na mesma ordem).
func (f FiltroPend) Query() string {
	v := url.Values{}
	if f.EhHistorico() {
		v.Set("aba", central.AbaPendenciasHistorico)
		if f.Projeto != "" {
			v.Set("projeto", f.Projeto)
		}
		if f.Onda != "" {
			v.Set("onda", f.Onda)
		}
	} else {
		if f.Usuario != "" {
			v.Set("usuario", f.Usuario)
		}
		if f.Projeto != "" {
			v.Set("projeto", f.Projeto)
		}
		if f.Coord != "" {
			v.Set("coord", f.Coord)
		}
		if f.Onda != "" {
			v.Set("onda", f.Onda)
		}
	}
	if f.Pagina > 1 {
		v.Set("pagina", strconv.Itoa(f.Pagina))
	}
	return v.Encode()
}

// URL é o endereço canônico da aba com o filtro.
func (f FiltroPend) URL() string {
	if q := f.Query(); q != "" {
		return "/pendencias?" + q
	}
	return "/pendencias"
}

// URLPagina devolve a URL canônica para outra página preservando aba e filtros.
func (f FiltroPend) URLPagina(n int) string {
	f.Pagina = n
	return f.URL()
}

// OpcaoFiltro é uma <option> de um dos selects da cascata.
type OpcaoFiltro struct {
	Valor, Rotulo string
	Sel           bool
}

// Cascata são as opções dos selects e o filtro normalizado (spec §7).
type Cascata struct {
	// Gerente: há o filtro por usuário, com as opções em Usuarios.
	Gerente  bool
	Usuarios []OpcaoFiltro

	Projetos, Coords, Ondas []OpcaoFiltro
	Filtro                  FiltroPend
	// Normalizado: o filtro pedido tinha um valor impossível, que foi descartado com os de baixo.
	Normalizado bool
}

type ondaAberta struct {
	id       int64
	dono     string
	titulo   string
	coord    string
	projetos map[string]bool
}

func ondasAbertasDe(snap central.Snapshot) []ondaAberta {
	var out []ondaAberta
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			oa := ondaAberta{id: o.ID, dono: nomeDonoID(o.Dono), titulo: o.Titulo, coord: co.Nome, projetos: map[string]bool{}}
			for _, u := range o.US {
				oa.projetos[u.Projeto] = true
			}
			out = append(out, oa)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func nomeDonoID(u *central.Usuario) string {
	if u == nil {
		return ""
	}
	return u.ID
}

func ondasDoDono(ondas []ondaAberta, id string) []ondaAberta {
	var out []ondaAberta
	for _, o := range ondas {
		if o.dono == id {
			out = append(out, o)
		}
	}
	return out
}

// cortar abrevia o texto a n runas, com reticências.
func cortar(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

func ondasAbertasDePendenciasWeb(pw central.PendenciasWeb) []ondaAberta {
	return ondasAbertasDeSlice(pw.Ondas)
}

func ondasAbertasDeSlice(ondas []central.OndaPendencia) []ondaAberta {
	var out []ondaAberta
	for _, o := range ondas {
		if o.Encerrada {
			continue
		}
		oa := ondaAberta{id: o.ID, dono: nomeDonoID(o.Dono), titulo: o.Titulo, coord: o.Coordenador, projetos: map[string]bool{}}
		for _, p := range o.Projetos {
			oa.projetos[p] = true
		}
		out = append(out, oa)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func donosDePendenciasWeb(pw central.PendenciasWeb) []central.Usuario {
	return donosDeSlice(pw.Ondas)
}

func donosDeSlice(ondas []central.OndaPendencia) []central.Usuario {
	vistos := map[string]central.Usuario{}
	for _, o := range ondas {
		if !o.Encerrada && o.Dono != nil {
			vistos[o.Dono.ID] = *o.Dono
		}
	}
	out := make([]central.Usuario, 0, len(vistos))
	for _, u := range vistos {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := nomeDono(&out[i]), nomeDono(&out[j])
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func abasDePendenciasWeb(pw central.PendenciasWeb, ativa string) []Aba {
	tons := tonsDeProjetos(pw.Projetos)
	porProjeto := map[string]int{}
	total := 0
	for _, o := range pw.Ondas {
		if o.Encerrada {
			continue
		}
		total++
		vistos := map[string]bool{}
		for _, proj := range o.Projetos {
			if !vistos[proj] {
				vistos[proj] = true
				porProjeto[proj]++
			}
		}
	}
	abas := []Aba{{Rotulo: "Todos", Href: "/", ID: "aba-n-todos", N: total, Atual: ativa == abaTodos}}
	slugs := make([]string, 0, len(porProjeto))
	for s := range porProjeto {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	for _, s := range slugs {
		abas = append(abas, Aba{Rotulo: s, Href: "/projeto/" + s, ID: "aba-n-p-" + s, N: porProjeto[s], Atual: ativa == abaProjeto+s, Tom: tons[s], TemTom: true})
	}
	pend := 0
	for _, p := range pw.PendenciasAbertas {
		if p.Estado == central.EstadoAberta {
			pend++
		}
	}
	return append(abas,
		Aba{Rotulo: "Ondas", Href: "/ondas", SemN: true, Atual: ativa == abaTabOndas, Fim: true},
		Aba{Rotulo: "Pendências", Href: "/pendencias", ID: "aba-n-pendencias", N: pend, Aviso: pend > 0, Atual: ativa == abaTabPendencias, Fim: true},
	)
}

// opcoesCascata calcula as opções dos filtros usuário → projeto → coordenador → onda a partir do
// snapshot (as ondas abertas e o projeto das US), não das pendências: a onda sem pendência
// continua escolhível. Percorre de cima para baixo e, no primeiro valor que não existe naquela
// combinação, descarta esse e os de baixo. Nenhuma combinação impossível sai daqui.
func opcoesCascata(snap central.Snapshot, f FiltroPend, gerente bool) Cascata {
	return opcoesCascataDe(ondasAbertasDe(snap), donosDe(snap), f, gerente)
}

func opcoesCascataDe(ondas []ondaAberta, donos []central.Usuario, f FiltroPend, gerente bool) Cascata {
	c := Cascata{Gerente: gerente}
	switch {
	case f.Usuario == "":
	case !gerente:
		// Quem não tem o filtro perde só ele; os outros continuam valendo sobre as próprias ondas.
		f.Usuario, c.Normalizado = "", true
	case !temDono(donos, f.Usuario):
		f, c.Normalizado = FiltroPend{Aba: f.Aba, Pagina: f.Pagina, Eu: f.Eu}, true
	}
	if gerente {
		for _, u := range donos {
			c.Usuarios = append(c.Usuarios, OpcaoFiltro{Valor: u.ID, Rotulo: nomeDono(&u), Sel: u.ID == f.Usuario})
		}
	}
	if f.Usuario != "" {
		ondas = ondasDoDono(ondas, f.Usuario)
	}

	projetos := map[string]bool{}
	for _, o := range ondas {
		for p := range o.projetos {
			projetos[p] = true
		}
	}
	if f.Projeto != "" && !projetos[f.Projeto] {
		f.Projeto, f.Coord, f.Onda = "", "", ""
		c.Normalizado = true
	}

	coords := map[string]bool{}
	for _, o := range ondas {
		if f.Projeto == "" || o.projetos[f.Projeto] {
			coords[o.coord] = true
		}
	}
	if f.Coord != "" && !coords[f.Coord] {
		f.Coord, f.Onda = "", ""
		c.Normalizado = true
	}

	var daCombinacao []ondaAberta
	for _, o := range ondas {
		if (f.Projeto == "" || o.projetos[f.Projeto]) && (f.Coord == "" || o.coord == f.Coord) {
			daCombinacao = append(daCombinacao, o)
		}
	}
	if f.Onda != "" {
		ok := false
		for _, o := range daCombinacao {
			if strconv.FormatInt(o.id, 10) == f.Onda {
				ok = true
			}
		}
		if !ok {
			f.Onda = ""
			c.Normalizado = true
		}
	}

	for _, s := range chavesOrdenadas(projetos) {
		c.Projetos = append(c.Projetos, OpcaoFiltro{Valor: s, Rotulo: s, Sel: s == f.Projeto})
	}
	for _, s := range chavesOrdenadas(coords) {
		c.Coords = append(c.Coords, OpcaoFiltro{Valor: s, Rotulo: s, Sel: s == f.Coord})
	}
	for _, o := range daCombinacao {
		id := strconv.FormatInt(o.id, 10)
		rot := "onda " + id
		if o.titulo != "" {
			rot = "#" + id + " " + cortar(o.titulo, 44)
		}
		c.Ondas = append(c.Ondas, OpcaoFiltro{Valor: id, Rotulo: rot, Sel: id == f.Onda})
	}
	c.Filtro = f
	return c
}

func chavesOrdenadas(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Pendencias é a tela /pendencias inteira (abas Atuais e Histórico), pronta para o modelo.
type Pendencias struct {
	Abas []Aba
	Cascata
	// Aba é "atuais" ou "historico".
	Aba string
	// ProjetosHist são as opções de <select name="projeto"> na aba Histórico.
	ProjetosHist []OpcaoFiltro
	// Itens são as pendências da página atual (até 20).
	Itens []PendItem
	// Esperam mantém o mesmo slice de Itens quando na aba Atuais (compatibilidade com testes).
	Esperam []PendItem
	// Total, Pagina, Paginas, Anterior e Proxima controlam a paginação SQL de 20 em 20.
	Total, Pagina, Paginas int
	Anterior, Proxima      string
	// Hash identifica a aba, a página, o filtro, as opções dos selects e as abas; Composicao, os
	// itens (anchor:estado) da página atual.
	Hash string
	// Fontes e FontesOob alimentam a coluna lateral ("Idade dos dados").
	Fontes    []FonteVista
	TopoOob   *MaqTopo
	FontesOob bool
	// Igual só vale na resposta do /vivo.
	Igual bool
}

// EhHistorico diz se a tela está na aba Histórico.
func (p Pendencias) EhHistorico() bool { return p.Aba == central.AbaPendenciasHistorico }

// HrefAtuais e HrefHistorico são os links das abas internas.
func (p Pendencias) HrefAtuais() string    { return "/pendencias" }
func (p Pendencias) HrefHistorico() string { return "/pendencias?aba=historico" }

// Legenda são os selos que a aba Pendências pode mostrar; os de MR ficam na Central.
func (p Pendencias) Legenda() []LegendaItem {
	return []LegendaItem{
		{Selo{Cls: "ok", Texto: "respondida", Icone: "check"}, "continua aberta até o coordenador ler a resposta e resolver"},
		{Selo{Cls: "resolvida", Texto: "resolvida", Icone: "check"}, "encerrada pelo coordenador; aparece na aba Histórico"},
		{Selo{Cls: "aviso", Texto: "sem coordenador"}, "a resposta não foi entregue: o coordenador não existe mais"},
		{Selo{Cls: "apagado", Texto: "[sem detalhe]"}, "pendência antiga, só com o título"},
		legendaVencido,
	}
}

// NEsp é o total filtrado da aba Atuais; NHist é o total filtrado da aba Histórico.
func (p Pendencias) NEsp() int  { return p.Total }
func (p Pendencias) NHist() int { return p.Total }

// Pager devolve os dados do paginador para o template "pend-pager".
func (p Pendencias) Pager() pagerDados {
	return pagerDados{Pagina: p.Pagina, Paginas: p.Paginas, Anterior: p.Anterior, Proxima: p.Proxima}
}

// URL é o endereço canônico da aba com o filtro normalizado.
func (p Pendencias) URL() string { return p.Filtro.URL() }

// vistaPaginaPendencias monta a tela /pendencias a partir da leitura paginada PaginaPendenciasWeb.
// Função pura: não abre banco nem lê relógio.
func vistaPaginaPendencias(pag central.PaginaPendenciasWeb, agora time.Time, eu string, gerente bool, normQuery bool) Pendencias {
	f := FiltroPend{
		Aba:     pag.Aba,
		Pagina:  pag.Pagina,
		Usuario: pag.Usuario,
		Projeto: pag.Projeto,
		Coord:   pag.Coord,
		Onda:    pag.Onda,
		Eu:      eu,
	}
	p := Pendencias{
		Abas:    abasDeResumo(pag.ResumoAbas, abaTabPendencias),
		Aba:     pag.Aba,
		Total:   pag.Total,
		Pagina:  pag.Pagina,
		Paginas: pag.Paginas,
	}
	if pag.Aba == central.AbaPendenciasHistorico {
		p.Cascata = Cascata{Filtro: f, Normalizado: normQuery || pag.Normalizado}
		for _, proj := range pag.ProjetosHistorico {
			p.ProjetosHist = append(p.ProjetosHist, OpcaoFiltro{Valor: proj, Rotulo: proj, Sel: proj == pag.Projeto})
		}
	} else {
		p.Cascata = opcoesCascataDe(ondasAbertasDeSlice(pag.OndasAbertas), donosDeSlice(pag.OndasAbertas), f, gerente)
		if normQuery || pag.Normalizado {
			p.Cascata.Normalizado = true
		}
	}
	ondas := infosOndasDeSlice(pag.OndasContexto)
	tons := tonsDeProjetos(pag.ProjetosTom)
	for _, pe := range pag.Itens {
		it := pendItemDe(pe, agora)
		it.Contexto = contextoPendDe(pe, ondas, tons)
		p.Itens = append(p.Itens, it)
	}
	soDonosDeOutros(eu, p.Itens)
	if !p.EhHistorico() {
		p.Esperam = p.Itens
	}
	if p.Pagina > 1 {
		p.Anterior = p.Filtro.URLPagina(p.Pagina - 1)
	}
	if p.Pagina < p.Paginas {
		p.Proxima = p.Filtro.URLPagina(p.Pagina + 1)
	}
	p.Fontes = fontesDeMapa(pag.Fontes, agora)
	p.Hash = hashPendencias(p)
	return p
}

// vistaPendencias monta a aba Pendências (Atuais) do snapshot. Função pura mantida para testes.
func vistaPendencias(snap central.Snapshot, agora time.Time, f FiltroPend, gerente bool) Pendencias {
	return vistaPendenciasComOndas(snap, agora, f, gerente, nil)
}

func vistaPendenciasComOndas(snap central.Snapshot, agora time.Time, f FiltroPend, gerente bool, ondas map[int64]infoOnda) Pendencias {
	abertas := ondasAbertasDe(snap)
	if ondas == nil {
		ondas = infosOndasDe(snap)
	}
	return montarVistaPendencias(
		abertas,
		donosDe(snap),
		abasDe(snap, abaTabPendencias),
		snap.PendenciasAbertas,
		ondas,
		tonsDe(snap),
		fontesDe(snap, agora),
		agora,
		f,
		gerente,
	)
}

func montarVistaPendencias(
	abertas []ondaAberta,
	donos []central.Usuario,
	abas []Aba,
	pends []central.Pendencia,
	ondas map[int64]infoOnda,
	tons map[string]int,
	fontes []FonteVista,
	agora time.Time,
	f FiltroPend,
	gerente bool,
) Pendencias {
	if f.Aba == "" {
		f.Aba = central.AbaPendenciasAtuais
	}
	if f.Pagina < 1 {
		f.Pagina = 1
	}
	p := Pendencias{
		Cascata: opcoesCascataDe(abertas, donos, f, gerente),
		Abas:    abas,
		Aba:     f.Aba,
		Pagina:  f.Pagina,
		Paginas: 1,
	}
	f = p.Filtro
	doUsuario := map[int64]bool{}
	for _, o := range ondasDoDono(abertas, f.Usuario) {
		doUsuario[o.id] = true
	}
	var filtradas []central.Pendencia
	for _, pe := range pends {
		if pe.Estado != central.EstadoAberta {
			continue
		}
		if f.Usuario != "" && !doUsuario[pe.OndaID] {
			continue
		}
		if f.Projeto != "" && pe.RefUS().Projeto != f.Projeto || f.Coord != "" && pe.Coordenador != f.Coord || f.Onda != "" && strconv.FormatInt(pe.OndaID, 10) != f.Onda {
			continue
		}
		filtradas = append(filtradas, pe)
	}
	sort.SliceStable(filtradas, func(i, j int) bool {
		if filtradas[i].AbertaEm != filtradas[j].AbertaEm {
			return filtradas[i].AbertaEm > filtradas[j].AbertaEm
		}
		return filtradas[i].ID > filtradas[j].ID
	})
	p.Total = len(filtradas)
	p.Paginas = max((p.Total+itensPorPagina-1)/itensPorPagina, 1)
	if p.Pagina > p.Paginas {
		p.Pagina = p.Paginas
		p.Filtro.Pagina = p.Pagina
		p.Normalizado = true
	}
	ini := (p.Pagina - 1) * itensPorPagina
	fim := min(ini+itensPorPagina, p.Total)
	for _, pe := range filtradas[ini:fim] {
		it := pendItemDe(pe, agora)
		it.Contexto = contextoPendDe(pe, ondas, tons)
		p.Itens = append(p.Itens, it)
	}
	soDonosDeOutros(f.Eu, p.Itens)
	p.Esperam = p.Itens
	if p.Pagina > 1 {
		p.Anterior = p.Filtro.URLPagina(p.Pagina - 1)
	}
	if p.Pagina < p.Paginas {
		p.Proxima = p.Filtro.URLPagina(p.Pagina + 1)
	}
	p.Fontes = fontes
	p.Hash = hashPendencias(p)
	return p
}

// hashPendencias é o começo do SHA-256 da aba, página, filtro, opções e abas: o que a resposta de
// um POST nunca muda na página. Os itens e o estado de cada um vão na Composicao.
func hashPendencias(p Pendencias) string {
	h := sha256.New()
	fmt.Fprintf(h, "aba:%s;pag:%d;f:%s\n", p.Aba, p.Pagina, p.Filtro.Query())
	if p.EhHistorico() {
		for _, o := range p.ProjetosHist {
			fmt.Fprintf(h, "%s,", o.Valor)
		}
		h.Write([]byte{'\n'})
	} else {
		for _, grupo := range [][]OpcaoFiltro{p.Usuarios, p.Projetos, p.Coords, p.Ondas} {
			for _, o := range grupo {
				fmt.Fprintf(h, "%s,", o.Valor)
			}
			h.Write([]byte{'\n'})
		}
	}
	for _, a := range p.Abas {
		if a.ID != "" {
			fmt.Fprintf(h, "a%s\n", a.ID)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// SecaoAtuais representa o contêiner único da aba Atuais (#pend-atuais-sec), renderizado na
// carga inicial e devolvido inteiro via hx-swap-oob="outerHTML" nos POSTs de Atuais (redesenho A1).
type SecaoAtuais struct {
	Pagina int
	NEsp   int
	Itens  []PendItem
	Pager  pagerDados
	Oob    bool
}

// SecaoAtuais devolve os dados do contêiner único da aba Atuais.
func (p Pendencias) SecaoAtuais() SecaoAtuais {
	return SecaoAtuais{
		Pagina: p.Pagina,
		NEsp:   p.NEsp(),
		Itens:  p.Itens,
		Pager:  p.Pager(),
	}
}

// Composicao identifica a aba, a página e os itens (anchor:estado:versao) atualmente renderizados no DOM.
// No /vivo, o navegador recalcula este mesmo formato a partir do DOM real e o envia no parâmetro comp.
func (p Pendencias) Composicao() string {
	itens := make([]string, 0, len(p.Itens))
	for _, it := range p.Itens {
		itens = append(itens, it.Anchor+":"+it.Estado+":"+strconv.Itoa(it.Versao))
	}
	return montarComp(p.Aba, p.Pagina, itens)
}

func montarComp(aba string, pagina int, itens []string) string {
	if aba != central.AbaPendenciasHistorico {
		aba = central.AbaPendenciasAtuais
	}
	if pagina < 1 {
		pagina = 1
	}
	return "a:" + aba + ";p:" + strconv.Itoa(pagina) + ";i:" + strings.Join(itens, ",")
}

var compValida = regexp.MustCompile(`^a:(atuais|historico);p:[1-9][0-9]*;i:[a-z0-9_:, -]*$`)

// lerComp lê a composição que a página mandou (campo #comp). Inválida ou grande demais: ok falso.
func lerComp(s string) (aba string, pagina int, itens []string, ok bool) {
	if len(s) > 8192 || !compValida.MatchString(s) {
		return "", 0, nil, false
	}
	pa, resto, ok1 := strings.Cut(s, ";p:")
	pp, pi, ok2 := strings.Cut(resto, ";i:")
	if !ok1 || !ok2 {
		return "", 0, nil, false
	}
	aba = strings.TrimPrefix(pa, "a:")
	pag, err := strconv.Atoi(pp)
	if err != nil || pag < 1 {
		return "", 0, nil, false
	}
	for _, x := range strings.Split(pi, ",") {
		if x != "" {
			itens = append(itens, x)
		}
	}
	return aba, pag, itens, true
}

// Vals é o hx-vals estático do #vivo da aba Pendências: o hash da lista e os IDs das abas com
// contador que a página tem (exclui abas sem contador, como Ondas).
func (p Pendencias) Vals() string {
	var abas []string
	for _, a := range p.Abas {
		if a.ID != "" {
			abas = append(abas, a.ID)
		}
	}
	b, _ := json.Marshal(map[string]string{"v": p.Hash, "a": strings.Join(abas, ","), "g": "1"})
	return string(b)
}

// fontesDe é a lista "Idade dos dados".
func fontesDe(snap central.Snapshot, agora time.Time) []FonteVista {
	return fontesDeMapa(snap.Fontes, agora)
}

func fontesDeMapa(fontes map[string]central.Fonte, agora time.Time) []FonteVista {
	var out []FonteVista
	for _, nome := range central.Fontes {
		if fs, ok := fontes[nome]; ok {
			fr := frescorEm(agora, nome, fs.AtualizadoEm, fs.Erro)
			out = append(out, FonteVista{Nome: nome, Idade: fr.Idade, Vencido: fr.Vencido, Nunca: fr.Nunca, Erro: fr.Erro})
		}
	}
	return out
}
