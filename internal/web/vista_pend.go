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
	m := make(map[int64]infoOnda, len(pw.Ondas))
	for _, o := range pw.Ondas {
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
	Respondida, SemDetalhe      bool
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
		Versao: p.RespostaVersao, Estado: p.Estado, Respondida: p.Estado == central.EstadoRespondida,
		SemDetalhe: !p.TemDetalhe && p.Tipo != "validacao", SemCoordenador: p.SemCoordenador,
	}
}

// FiltroPend são os filtros da aba Pendências, como vieram da URL ou, depois de opcoesCascata, já
// normalizados. Usuario (o dono da onda) só vale para o Gerente. Eu é quem pede (o id) e não é
// filtro nem vai à URL: decide se o selo de dono aparece.
type FiltroPend struct {
	Usuario, Projeto, Coord, Onda string
	Eu                            string
}

// Query é a query canônica do filtro (só o que não está em "todos", sempre na mesma ordem).
func (f FiltroPend) Query() string {
	v := url.Values{}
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
	return v.Encode()
}

// URL é o endereço canônico da aba com o filtro.
func (f FiltroPend) URL() string {
	if q := f.Query(); q != "" {
		return "/pendencias?" + q
	}
	return "/pendencias"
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
	var out []ondaAberta
	for _, o := range pw.Ondas {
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
	vistos := map[string]central.Usuario{}
	for _, o := range pw.Ondas {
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
	return append(abas, Aba{Rotulo: "Pendências", Href: "/pendencias", ID: "aba-n-pendencias", N: pend, Aviso: pend > 0, Atual: ativa == abaTabPendencias, Fim: true})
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
		f, c.Normalizado = FiltroPend{Eu: f.Eu}, true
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

// Pendencias é a aba Pendências inteira, pronta para o modelo.
type Pendencias struct {
	Abas []Aba
	Cascata
	Esperam, Respondidas []PendItem
	// Hash identifica o filtro, as opções dos selects e as abas; Composicao, os itens de cada grupo.
	// O /vivo compara os dois com o que a página diz ter (hx-vals estático e o campo #comp) e, se
	// mudou, avisa em vez de mexer na lista.
	Hash string
	// Fontes e FontesOob alimentam a coluna lateral ("Idade dos dados").
	Fontes    []FonteVista
	TopoOob   *MaqTopo
	FontesOob bool
	// Oob e Igual só valem na resposta do /vivo.
	Igual bool
}

// Legenda são os selos que a aba Pendências pode mostrar; os de MR ficam na Central.
func (p Pendencias) Legenda() []LegendaItem {
	return []LegendaItem{
		{Selo{Cls: "ok", Texto: "respondida", Icone: "check"}, "continua aberta até o coordenador ler a resposta e resolver"},
		{Selo{Cls: "aviso", Texto: "sem coordenador"}, "a resposta não foi entregue: o coordenador não existe mais"},
		{Selo{Cls: "apagado", Texto: "[sem detalhe]"}, "pendência antiga, só com o título"},
		legendaVencido,
	}
}

// NEsp e NResp são as contagens dos dois grupos.
func (p Pendencias) NEsp() int  { return len(p.Esperam) }
func (p Pendencias) NResp() int { return len(p.Respondidas) }

// URL é o endereço canônico da aba com o filtro normalizado.
func (p Pendencias) URL() string { return p.Filtro.URL() }

// vistaPendencias monta a aba Pendências do snapshot. Função pura: não abre banco nem lê relógio.
func vistaPendencias(snap central.Snapshot, agora time.Time, f FiltroPend, gerente bool) Pendencias {
	return vistaPendenciasComOndas(snap, agora, f, gerente, nil)
}

// vistaPendenciasComOndas é como vistaPendencias, aceitando um mapa pré-populado de ondas (ex.:
// incluindo ondas encerradas buscadas pontualmente via VerOnda para pendências ainda abertas).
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

// vistaPendenciasDe monta a aba Pendências a partir da leitura dedicada PendenciasWeb.
// Função pura: não abre banco nem lê relógio.
func vistaPendenciasDe(pw central.PendenciasWeb, agora time.Time, f FiltroPend, gerente bool) Pendencias {
	return montarVistaPendencias(
		ondasAbertasDePendenciasWeb(pw),
		donosDePendenciasWeb(pw),
		abasDePendenciasWeb(pw, abaTabPendencias),
		pw.PendenciasAbertas,
		infosOndasDePendenciasWeb(pw),
		tonsDeProjetos(pw.Projetos),
		fontesDeMapa(pw.Fontes, agora),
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
	p := Pendencias{Cascata: opcoesCascataDe(abertas, donos, f, gerente)}
	p.Abas = abas
	f = p.Filtro
	var resp []central.Pendencia
	doUsuario := map[int64]bool{}
	for _, o := range ondasDoDono(abertas, f.Usuario) {
		doUsuario[o.id] = true
	}
	for _, pe := range pends {
		if pe.Estado != central.EstadoAberta && pe.Estado != central.EstadoRespondida {
			continue
		}
		if f.Usuario != "" && !doUsuario[pe.OndaID] {
			continue
		}
		if f.Projeto != "" && pe.RefUS().Projeto != f.Projeto || f.Coord != "" && pe.Coordenador != f.Coord || f.Onda != "" && strconv.FormatInt(pe.OndaID, 10) != f.Onda {
			continue
		}
		if pe.Estado == central.EstadoRespondida {
			resp = append(resp, pe)
			continue
		}
		it := pendItemDe(pe, agora)
		it.Contexto = contextoPendDe(pe, ondas, tons)
		p.Esperam = append(p.Esperam, it)
	}
	// A respondida mais recente em cima: é onde a resposta nova entra (afterbegin) sem a lista
	// mudar de ordem embaixo da mão de quem lê.
	sort.SliceStable(resp, func(i, j int) bool { return derefStr(resp[i].RespondidaEm) > derefStr(resp[j].RespondidaEm) })
	for _, pe := range resp {
		it := pendItemDe(pe, agora)
		it.Contexto = contextoPendDe(pe, ondas, tons)
		p.Respondidas = append(p.Respondidas, it)
	}
	soDonosDeOutros(f.Eu, p.Esperam, p.Respondidas)
	p.Fontes = fontes
	p.Hash = hashPendencias(p)
	return p
}

// hashPendencias é o começo do SHA-256 do filtro, das opções e das abas: o que a resposta de um
// POST nunca muda na página. Os itens e o grupo de cada um vão na Composicao.
func hashPendencias(p Pendencias) string {
	h := sha256.New()
	fmt.Fprintf(h, "f%s\n", p.Filtro.Query())
	for _, grupo := range [][]OpcaoFiltro{p.Usuarios, p.Projetos, p.Coords, p.Ondas} {
		for _, o := range grupo {
			fmt.Fprintf(h, "%s,", o.Valor)
		}
		h.Write([]byte{'\n'})
	}
	for _, a := range p.Abas {
		fmt.Fprintf(h, "a%s\n", a.ID)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Composicao é a lista de itens de cada grupo, sem depender da ordem: "e:a,b;r:c". É o que a página
// diz ter renderizado (campo #comp). O POST a atualiza com a mudança que ele mesmo aplicou ao DOM
// (o item que passou de grupo) e nada além: a pendência que chegou depois da carga continua
// diferente do que a página tem, e o /vivo avisa.
func (p Pendencias) Composicao() string {
	var e, r []string
	for _, it := range p.Esperam {
		e = append(e, it.Anchor)
	}
	for _, it := range p.Respondidas {
		r = append(r, it.Anchor)
	}
	return montarComp(e, r)
}

func montarComp(e, r []string) string {
	sort.Strings(e)
	sort.Strings(r)
	return "e:" + strings.Join(e, ",") + ";r:" + strings.Join(r, ",")
}

var compValida = regexp.MustCompile(`^e:[a-z0-9_,-]*;r:[a-z0-9_,-]*$`)

// lerComp lê a composição que a página mandou (campo #comp). Inválida ou grande demais: ok falso.
func lerComp(s string) (e, r []string, ok bool) {
	if len(s) > 8192 || !compValida.MatchString(s) {
		return nil, nil, false
	}
	pe, pr, _ := strings.Cut(s, ";r:")
	for _, x := range strings.Split(strings.TrimPrefix(pe, "e:"), ",") {
		if x != "" {
			e = append(e, x)
		}
	}
	for _, x := range strings.Split(pr, ",") {
		if x != "" {
			r = append(r, x)
		}
	}
	return e, r, true
}

// Vals é o hx-vals estático do #vivo da aba Pendências: o hash da lista e as abas que a página
// tem. "g" diz que a página tem os contadores dos grupos.
func (p Pendencias) Vals() string {
	var abas []string
	for _, a := range p.Abas {
		abas = append(abas, a.ID)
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
