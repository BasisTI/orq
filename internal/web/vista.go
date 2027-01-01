package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/refs"
)

// A tela sai do snapshot (spec §2.1): vistaCentral não abre banco, não chama ferramenta e não lê
// relógio. O que o modelo desenha está todo aqui, em texto puro; o escape é do html/template e
// nenhum campo é template.HTML.

// Filtro é o que a rota pede da Central. Projeto vazio é a aba Todos. Usuario é o dono pedido na
// aba Todos e só vale para o Gerente. Eu é quem pede (o id): o selo de dono só aparece quando a
// lista tem onda de outra pessoa; vazio, todo dono conta como outra pessoa.
type Filtro struct {
	Projeto string
	Usuario string
	Gerente bool
	Eu      string
}

// Selo é uma pílula com texto sempre; Icone é o nome de um símbolo do sprite (vazio: sem ícone).
type Selo struct {
	Cls, Texto, Icone, Title string
}

// Aba é uma aba da faixa do topo. ID é o do <span> da contagem, que o /vivo troca por oob.
type Aba struct {
	Rotulo, Href, ID string
	N                int
	SemN             bool // sem contagem (o snapshot não pôde ser lido)
	Atual            bool
	Aviso            bool // contagem âmbar: há pendência esperando
	Tom              int
	TemTom           bool
	Fim              bool // à direita, a partir de 900 px
	Oob              bool
}

// Identificadores das abas (o que as páginas passam como "ativa").
const (
	abaTodos         = "todos"
	abaTabOndas      = "ondas"
	abaTabPendencias = "pendencias"
	abaProjeto       = "projeto:"
)

// ProjetoTag é o slug do projeto com o tom dele (4 tons: o ponto, o chip e o filete lateral da onda).
type ProjetoTag struct {
	Slug string
	Tom  int
}

// AgenteVista é o estado do agente em português; o código do snapshot vai no title. Nome, pane e
// workspace do Herdr nunca chegam aqui.
type AgenteVista struct {
	Texto, Cls, Title string
	Vencido           bool
}

// ModeloVista é o modelo do pane da US: o ícone da família (vazio para família desconhecida,
// que sai só como texto), o modelo curto com o esforço e o title com o id inteiro.
type ModeloVista struct {
	Familia string // chave da família ("claude"), que escolhe o ícone e a cor; vazio se desconhecida
	Texto   string // "fable-5-2 medium"
	Title   string // "Claude · claude-fable-5-2 · esforço medium"
}

// modeloDePar monta o selo de um modelo e esforço; sem modelo devolve o valor zero (nada na tela).
func modeloDePar(modelo, esforco *string) ModeloVista {
	if modelo == nil || *modelo == "" {
		return ModeloVista{}
	}
	m := ModeloVista{Texto: central.RotuloModelo(*modelo, esforco), Title: "modelo: " + *modelo}
	if f, ok := central.FamiliaDe(*modelo); ok {
		m.Familia = f.Chave
		m.Title = f.Nome + " · " + *modelo
	}
	if esforco != nil && *esforco != "" {
		m.Title += " · esforço " + *esforco
	}
	return m
}

// MRVista é uma MR dentro da US.
type MRVista struct {
	URL, Rotulo, Caminho string
	Estado               Selo
	IaC                  bool
	Pipeline, Aprovacao  Selo
	// Precondicao é o texto de "Mesclar depois de …" da MR em Draft de propósito; vazio nos outros casos.
	Precondicao string
	Vencido     bool
	// ExtraFalhou é o código da falha da consulta extra (vazio: não falhou); ValoresLidos diz
	// há quanto tempo pipeline e aprovação foram lidos.
	ExtraFalhou, ValoresLidos string
	// Erro é o código da última consulta à forja, se falhou (o estado e os valores são os últimos bons).
	Erro string
}

// SpecVista é o indicador da spec da US: o estado e o SHA a que ele se refere. Tem é falso sem spec
// registrada (nada é mostrado).
type SpecVista struct {
	Tem             bool
	Selo            Selo
	SHA             string // SHA curto do estado: o da validação ou da aprovação; vazio no registrada
	Caminho, MR     string
	MRURL           string
	Href            string // a página da spec na Central
	Vencida         bool   // a máquina que confere está offline
	Conferencia     string // a frase da conferência da pasta; vazia sem conferência
	ForaDaPasta     int    // arquivos de fora da pasta que a MR altera (outro sinal, não reprova a spec)
	ConferidaEm     string
	ConferenciaErro string
}

// selosSpec traduz o estado da spec do snapshot. Os textos são os cinco do épico.
var selosSpec = map[string]Selo{
	central.SpecRegistrada:  {Cls: "neutro", Texto: "spec registrada", Icone: "arquivo"},
	central.SpecEmValidacao: {Cls: "aviso", Texto: "spec em validação", Icone: "relogio"},
	central.SpecAprovada:    {Cls: "ok", Texto: "spec aprovada", Icone: "check"},
	central.SpecMudou:       {Cls: "erro", Texto: "spec mudou além do decisoes.md", Icone: "alerta"},
	central.SpecMesclada:    {Cls: "ok", Texto: "spec mesclada", Icone: "merge"},
}

func shaCurto(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func vistaSpec(sp *central.SpecUS, agora time.Time, href string) SpecVista {
	if sp == nil {
		return SpecVista{}
	}
	s, ok := selosSpec[sp.Estado]
	if !ok {
		s = Selo{Cls: "neutro", Texto: "spec " + sp.Estado}
	}
	v := SpecVista{Tem: true, Selo: s, Caminho: sp.Caminho, MRURL: sp.MRURL, Href: href}
	switch sp.Estado {
	case central.SpecEmValidacao:
		v.SHA = shaCurto(derefStr(sp.SHAValidacao))
	case central.SpecAprovada, central.SpecMudou, central.SpecMesclada:
		v.SHA = shaCurto(derefStr(sp.SHAAprovado))
	}
	if v.SHA != "" {
		v.Selo.Texto += " " + v.SHA
	}
	if sp.Estado == central.SpecMudou {
		v.Selo.Title = "a pasta da spec mudou além do decisoes.md desde a aprovação (" + v.SHA + ")"
	}
	if c := sp.Conferencia; c != nil {
		switch {
		case c.PodeMesclar:
			v.Conferencia = "pode mesclar: só o decisoes.md mudou desde a aprovação"
		default:
			v.Conferencia = "mudou além do decisoes.md: " + strings.Join(c.MudouNaPasta, ", ")
		}
		v.ForaDaPasta = len(c.ForaDaPasta)
	}
	if sp.ConferidaEm != nil {
		v.ConferidaEm = central.Idade(*sp.ConferidaEm, agora)
	}
	if sp.ConferenciaErro != nil {
		v.ConferenciaErro = sp.ConferenciaErro.Codigo
	}
	return v
}

// USVista é uma linha de US.
type USVista struct {
	Historica          bool
	Tempos             []tempoVista
	ID, Anchor, Titulo string
	Status             Selo
	Agente             AgenteVista
	Modelo             ModeloVista // legado: preenchido só quando nem executor nem revisor têm modelo
	ModeloExecutor     ModeloVista
	ModeloRevisor      ModeloVista
	Spec               SpecVista
	Espera             string // motivo da espera da US; vazio sem motivo
	TaigaStatus        string
	TaigaURL           string
	TaigaIdade         string
	TaigaNunca         bool
	TaigaVencido       bool
	TaigaErro          string
	Projeto            ProjetoTag
	Dependencias       []string
	Papel              string
	MRs                []MRVista
	ResumoMRs          []Selo
	SemMRs             bool
	MRsQtd             int
	Pendencias         []PendItem
	Esperam            int
	Oob                bool
	// PendMuda é o que o /vivo muda na lista de pendências da US em relação ao que a página tem.
	PendMuda []PendMuda
}

// Vencido diz se algo que a barra da US mostra passou do prazo (o agente ou a spec): a barra leva
// um selo "vencido" só, qualquer que seja o número de dados velhos.
func (u USVista) Vencido() bool { return u.Agente.Vencido || u.Spec.Tem && u.Spec.Vencida }

// TemModelos diz se a US tem algum modelo registrado (executor, revisor ou legado).
func (u USVista) TemModelos() bool {
	return u.ModeloExecutor.Texto != "" || u.ModeloRevisor.Texto != "" || u.Modelo.Texto != ""
}

// TemDoisModelos diz se a US tem tanto executor quanto revisor registrados.
func (u USVista) TemDoisModelos() bool {
	return u.ModeloExecutor.Texto != "" && u.ModeloRevisor.Texto != ""
}

// EpicoVista é um épico no resumo da onda: o número e, se o Taiga deu a URL, o link.
type EpicoVista struct {
	Ref    int
	Titulo string
	URL    string
}

// MsgVista é uma mensagem enviada ao coordenador e sua resposta (se houver).
// Texto e Resposta ficam em texto puro; o template escapa Texto e renderiza Resposta com goldmark (md).
type MsgVista struct {
	ID            int64
	Texto         string
	EnviadaPor    string
	EnviadaEm     string
	Estado        string // "aguardando envio", "enviada ao coordenador", "sem coordenador" (vazio se respondida)
	EstadoCls     string // "neutro", "info", "aviso"
	Respondida    bool
	Resposta      string
	RespondidaPor string
	RespondidaEm  string
}

// quemFoi é o nome legível de quem agiu; sem ele (o chat, um coordenador), o que foi gravado.
func quemFoi(id, nome *string) string {
	if nome != nil && *nome != "" {
		return *nome
	}
	return derefStr(id)
}

func vistaMsgs(ms []central.Mensagem) []MsgVista {
	out := make([]MsgVista, 0, len(ms))
	for _, m := range ms {
		mv := MsgVista{
			ID:         m.ID,
			Texto:      m.Texto,
			EnviadaPor: quemFoi(&m.EnviadaPor, m.EnviadaPorNome),
			EnviadaEm:  hora.DataHoraRFC(m.EnviadaEm),
		}
		if m.RespondidaEm != nil {
			mv.Respondida = true
			mv.Resposta = derefStr(m.Resposta)
			mv.RespondidaPor = derefStr(m.RespondidaPor)
			mv.RespondidaEm = hora.DataHoraRFC(*m.RespondidaEm)
		} else if m.SemCoordenador {
			mv.Estado = "sem coordenador"
			mv.EstadoCls = "aviso"
		} else if m.AvisadaEm != nil {
			mv.Estado = "enviada ao coordenador"
			mv.EstadoCls = "info"
		} else {
			mv.Estado = "aguardando envio"
			mv.EstadoCls = "neutro"
		}
		out = append(out, mv)
	}
	return out
}

// PaneCoordVista é a identificação do pane do coordenador exibida no cartão e no detalhe da onda.
// Principal vai ao lado do ícone de pessoa (rótulo real do pane no Herdr, ou fallback quando
// indisponível); NomeOnda só aparece quando difere do rótulo atual do pane (coordenador
// compartilhado ou onda encerrada); Coordenador é a chave estável, exibida separadamente no
// detalhe quando difere de Principal.
type PaneCoordVista struct {
	Principal    string
	PrincipalTit string
	NomeOnda     string
	Coordenador  string
	Indisponivel bool
	IndispTexto  string
	IndispTitle  string
}

func paneCoordDe(o central.Onda, proj *central.PaneCoordApresentacao) PaneCoordVista {
	chave := o.Coordenador
	nomeOnda := strings.TrimSpace(o.Nome)
	if proj != nil && !proj.Indisponivel && proj.Rotulo != "" {
		v := PaneCoordVista{
			Principal:    proj.Rotulo,
			PrincipalTit: "pane no Herdr: " + proj.Rotulo,
		}
		if nomeOnda != "" && nomeOnda != proj.Rotulo {
			v.NomeOnda = nomeOnda
		}
		if chave != "" && chave != proj.Rotulo {
			v.Coordenador = chave
			v.PrincipalTit += " · coordenador: " + chave
		}
		return v
	}
	motivo := "sem_sessao"
	if proj != nil && proj.Motivo != "" {
		motivo = proj.Motivo
	}
	v := PaneCoordVista{Indisponivel: true, IndispTexto: "pane indisponível"}
	switch motivo {
	case "sem_rotulo":
		v.IndispTexto = "sem rótulo"
		v.IndispTitle = "pane do coordenador sem rótulo no Herdr"
	case "pane_ausente":
		v.IndispTitle = "pane do coordenador ausente no Herdr"
	case "erro_herdr":
		v.IndispTitle = "erro ao consultar o Herdr; rótulo atual indisponível"
	case "maquina_offline":
		v.IndispTitle = "máquina da onda offline; rótulo atual indisponível"
	case "sem_pane":
		v.IndispTitle = "coordenador sem pane registrado na máquina desta onda"
	default:
		v.IndispTitle = "sem sessão do Herdr em cache"
	}
	if nomeOnda != "" {
		v.Principal = nomeOnda
		v.PrincipalTit = "nome da onda (rótulo do pane indisponível)"
		if chave != "" && chave != nomeOnda {
			v.Coordenador = chave
			v.PrincipalTit += " · coordenador: " + chave
		}
	} else {
		v.Principal = chave
		v.PrincipalTit = "coordenador (onda sem nome e rótulo do pane indisponível)"
	}
	return v
}

// OndaVista é a barra e o corpo de uma onda.
type OndaVista struct {
	// Dono é o nome do usuário dono da onda; vazio quando toda onda da lista é de quem pede.
	Dono   string
	donoID string
	// Maquina é onde a onda executa; offline, o que as US mostram sai vencido.
	Maquina                              *MaqVista
	ID                                   int64
	Anchor, BarraID                      string
	Titulo                               string
	Coordenador                          string
	PaneCoord                            PaneCoordVista
	Modelo                               ModeloVista
	Projetos                             []ProjetoTag
	Limite                               string // "até mr-pronta · estrita"
	Href                                 string // diário
	Criada                               string
	UltimaAtividade                      string
	AvisoCoord                           string
	PausaMotivo                          string
	Parada                               bool
	Pausada                              bool
	Epicos                               []EpicoVista // sem repetição; vazio esconde o rótulo
	Feitas, Total                        int
	Esperam                              int
	Sinais                               []Selo
	US                                   []USVista
	Msgs                                 []MsgVista
	MsgsQtd                              int
	LimiteMsg                            int
	Atencao                              int
	Concluida                            bool
	Oob                                  bool
	falhando, prontas                    int
	esperaMerge, paraRevisao             int
	falhandoAtuais                       int
	esperaMergeAtuais, paraRevisaoAtuais int
}

// MaxProg é o máximo do <progress>: nunca zero, para a onda sem US não dar um elemento inválido.
func (o OndaVista) MaxProg() int { return max(o.Total, 1) }

// ProgPct é o percentual inteiro de US prontas (0 a 100).
func (o OndaVista) ProgPct() int {
	if o.Total <= 0 {
		return 0
	}
	return (o.Feitas * 100) / o.Total
}

// ProgCls escolhe a classe visual da barra de progresso conforme o avanço da onda.
func (o OndaVista) ProgCls() string {
	if o.Total > 0 && o.Feitas >= o.Total {
		return "prog-ok"
	}
	if o.Feitas == 0 {
		return "prog-zero"
	}
	return ""
}

// FileteCls é o sufixo da classe do filete lateral do cartão da onda: o tom do primeiro projeto
// listado ("0" a "3", o mesmo do chip); "neutro" na onda sem projeto. O estado da onda não mora
// no filete: está nos selos de sinal, com texto.
func (o OndaVista) FileteCls() string {
	if len(o.Projetos) == 0 {
		return "neutro"
	}
	return strconv.Itoa(o.Projetos[0].Tom)
}

// LimiteCls diferencia visualmente ondas autorizadas até merge das demais.
func (o OndaVista) LimiteCls() string {
	if strings.HasPrefix(o.Limite, "até merge") {
		return "merge"
	}
	return "mr"
}

// FonteVista é uma linha de "Idade dos dados".
type FonteVista struct {
	Nome, Idade, Erro string
	Vencido, Nunca    bool
}

// ItemSituacao é um fato da linha de situação.
type ItemSituacao struct {
	Cls, Icone, Texto, Href string
}

// SituacaoVista é a linha de situação: uma frase, os fatos e o aviso de fonte vencida.
type SituacaoVista struct {
	Ondas    int
	OndasRot string
	Itens    []ItemSituacao
	Vencidas string // "herdr (há 2 min), taiga (há 1 h)"; vazio: nenhuma
	Oob      bool
}

// Central é a tela inteira, pronta para o modelo.
type Central struct {
	Projeto   string // slug da aba; vazio: Todos
	H1        string
	Abas      []Aba
	Situacao  SituacaoVista
	Ondas     []OndaVista
	Fontes    []FonteVista
	FontesOob bool
	// TopoOob leva o estado das máquinas ao cabeçalho no /vivo.
	TopoOob *MaqTopo
	// Hash identifica a lista (ids e ordem das ondas, das US e das abas): o /vivo compara o que a
	// página tem com o do servidor e, se mudou, avisa em vez de mexer na lista.
	Hash string
	// Coordenadores são os nomes registrados (a tela vazia os cita: a ausência de ondas é global).
	Coordenadores []string
	// ProjetoSemOnda: a aba de projeto pedida não tem onda aberta (a rota responde 404).
	ProjetoSemOnda bool
	// Donos é o filtro por usuário, só do Gerente e só na aba Todos. Normalizado: o usuário pedido
	// não vale (não é dono de onda aberta, ou quem pede não tem o filtro).
	Donos       []LinkDono
	Normalizado bool
}

func plural(n int, um, varios string) string {
	if n == 1 {
		return um
	}
	return varios
}

// vistaCentral monta a Central (aba Todos ou a de um projeto) do snapshot.
func vistaCentral(snap central.Snapshot, agora time.Time, f Filtro) Central {
	return vistaCentralComPanes(snap, nil, agora, f)
}

func vistaCentralComPanes(snap central.Snapshot, panes map[int64]central.PaneCoordApresentacao, agora time.Time, f Filtro) Central {
	return vistaCentralComPanesEAbas(snap, panes, nil, agora, f)
}

func vistaCentralComPanesEAbas(snap central.Snapshot, panes map[int64]central.PaneCoordApresentacao, abas []Aba, agora time.Time, f Filtro) Central {
	ativa := abaTodos
	if f.Projeto != "" {
		ativa = abaProjeto + f.Projeto
	}
	if abas == nil {
		abas = abasDe(snap, ativa)
	}
	c := Central{Projeto: f.Projeto, Abas: abas}
	c.H1 = "Ondas abertas"
	if f.Projeto != "" {
		c.H1 = "Ondas com US de " + f.Projeto
	}

	donos := donosDe(snap)
	if f.Usuario != "" && (!f.Gerente || f.Projeto != "" || !temDono(donos, f.Usuario)) {
		f.Usuario, c.Normalizado = "", true
	}
	if f.Gerente && f.Projeto == "" {
		c.Donos = linksDeDono(donos, f.Usuario)
	}

	tons := tonsDe(snap)
	esperam := esperamPorOnda(snap)
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm != nil || f.Usuario != "" && !doDono(o, f.Usuario) {
				continue
			}
			var proj *central.PaneCoordApresentacao
			if p, ok := panes[o.ID]; ok {
				proj = &p
			}
			ov := vistaOnda(o, proj, esperam[o.ID], tons, agora)
			if f.Projeto != "" && !temProjeto(ov, f.Projeto) {
				continue
			}
			c.Ondas = append(c.Ondas, ov)
		}
	}
	sort.SliceStable(c.Ondas, func(i, j int) bool {
		if c.Ondas[i].Atencao != c.Ondas[j].Atencao {
			return c.Ondas[i].Atencao > c.Ondas[j].Atencao
		}
		return c.Ondas[i].ID < c.Ondas[j].ID
	})
	// O selo de dono só informa na visão com mais de uma pessoa: some quando toda onda é de quem pede.
	outros := false
	for _, o := range c.Ondas {
		outros = outros || o.donoID != "" && o.donoID != f.Eu
	}
	if !outros {
		for i := range c.Ondas {
			c.Ondas[i].Dono = ""
		}
	}
	c.ProjetoSemOnda = f.Projeto != "" && len(c.Ondas) == 0
	c.Situacao = vistaSituacao(c.Ondas, snap, agora)
	for i := range c.Situacao.Itens {
		if c.Situacao.Itens[i].Href == "/pendencias" {
			c.Situacao.Itens[i].Href = urlDoDono("/pendencias", f.Usuario)
		}
	}
	c.Fontes = fontesDe(snap, agora)
	c.Hash = hashLista(c.Ondas, c.Abas)
	for _, co := range snap.Coordenadores {
		c.Coordenadores = append(c.Coordenadores, co.Nome)
	}
	return c
}

func temProjeto(o OndaVista, slug string) bool {
	for _, p := range o.Projetos {
		if p.Slug == slug {
			return true
		}
	}
	return false
}

// hashLista é o começo do SHA-256 dos ids e da ordem das ondas, das US de cada uma e das abas. As pendências de cada US não entram: o /vivo as atualiza no lugar (pendMuda), para
// que a contagem do título e a lista concordem. Ele muda quando a lista de ondas e US que a
// página mostra deixa de ser a do servidor.
func hashLista(ondas []OndaVista, abas []Aba) string {
	h := sha256.New()
	for _, o := range ondas {
		fmt.Fprintf(h, "o%d:", o.ID)
		for _, u := range o.US {
			fmt.Fprintf(h, "%s", u.Anchor)
			h.Write([]byte{','})
		}
		h.Write([]byte{'\n'})
	}
	for _, a := range abas {
		fmt.Fprintf(h, "a%s\n", a.ID)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// tonsDe é o índice de tom de cada projeto; os 4 tons do design se repetem a partir do quinto.
func tonsDe(snap central.Snapshot) map[string]int {
	m := make(map[string]int, len(snap.Projetos))
	for _, p := range snap.Projetos {
		m[p.Projeto] = p.Indice % 4
	}
	return m
}

// esperamPorOnda conta as pendências sem resposta de cada onda. A respondida sai da contagem
// (mas segura o "concluída": isso é do EncerramentoDe).
func esperamPorOnda(snap central.Snapshot) map[int64]int {
	m := map[int64]int{}
	for _, p := range snap.PendenciasAbertas {
		if p.Estado == central.EstadoAberta {
			m[p.OndaID]++
		}
	}
	return m
}

// abasDe monta a faixa de abas: Todos, uma por projeto com onda aberta e Pendências.
func abasDe(snap central.Snapshot, ativa string) []Aba {
	tons := tonsDe(snap)
	porProjeto := map[string]int{}
	total := 0
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			total++
			vistos := map[string]bool{}
			for _, u := range o.US {
				if !vistos[u.Projeto] {
					vistos[u.Projeto] = true
					porProjeto[u.Projeto]++
				}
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
	for _, p := range snap.PendenciasAbertas {
		if p.Estado == central.EstadoAberta {
			pend++
		}
	}
	return append(abas,
		Aba{Rotulo: "Ondas", Href: "/ondas", SemN: true, Atual: ativa == abaTabOndas, Fim: true},
		Aba{Rotulo: "Pendências", Href: "/pendencias", ID: "aba-n-pendencias", N: pend, Aviso: pend > 0, Atual: ativa == abaTabPendencias, Fim: true},
	)
}

// abasDeResumo monta a mesma faixa de abas de abasDe a partir do resumo leve do cabeçalho.
func abasDeResumo(r central.ResumoCabecalhoWeb, ativa string) []Aba {
	abas := make([]Aba, 0, len(r.Projetos)+3)
	abas = append(abas, Aba{Rotulo: "Todos", Href: "/", ID: "aba-n-todos", N: r.TotalOndasAbertas, Atual: ativa == abaTodos})
	projetos := append([]central.ProjetoAbaWeb(nil), r.Projetos...)
	sort.Slice(projetos, func(i, j int) bool { return projetos[i].Projeto < projetos[j].Projeto })
	for _, p := range projetos {
		abas = append(abas, Aba{
			Rotulo: p.Projeto,
			Href:   "/projeto/" + p.Projeto,
			ID:     "aba-n-p-" + p.Projeto,
			N:      p.Ondas,
			Atual:  ativa == abaProjeto+p.Projeto,
			Tom:    p.Indice % 4,
			TemTom: true,
		})
	}
	return append(abas,
		Aba{
			Rotulo: "Ondas",
			Href:   "/ondas",
			SemN:   true,
			Atual:  ativa == abaTabOndas,
			Fim:    true,
		},
		Aba{
			Rotulo: "Pendências",
			Href:   "/pendencias",
			ID:     "aba-n-pendencias",
			N:      r.PendenciasAbertas,
			Aviso:  r.PendenciasAbertas > 0,
			Atual:  ativa == abaTabPendencias,
			Fim:    true,
		},
	)
}

var (
	statusUS = map[string]Selo{
		"wait": {Cls: "neutro", Texto: "espera"},
		"plan": {Cls: "info", Texto: "plano"},
		"exec": {Cls: "info", Texto: "execução"},
		"rev":  {Cls: "info", Texto: "revisão"},
		"done": {Cls: "ok", Texto: "pronta"},
	}
	agentes = map[string]AgenteVista{
		"working": {Texto: "trabalhando", Cls: "info"},
		"idle":    {Texto: "ocioso", Cls: "neutro"},
		"done":    {Texto: "concluído", Cls: "ok"},
		"blocked": {Texto: "bloqueado", Cls: "aviso"},
		"unknown": {Texto: "sem agente", Cls: "apagado"},
		"ausente": {Texto: "pane ausente", Cls: "apagado"},
	}
	selosPipeline = map[string]Selo{
		"sucesso":  {Cls: "ok", Texto: "sucesso", Icone: "check"},
		"falhou":   {Cls: "erro", Texto: "falhou", Icone: "x"},
		"rodando":  {Cls: "info", Texto: "rodando", Icone: "rodando"},
		"pendente": {Cls: "aviso", Texto: "pendente", Icone: "relogio"},
		"sem":      {Cls: "neutro", Texto: "sem pipeline"},
	}
	selosAprovacao = map[string]Selo{
		"aprovada":    {Cls: "ok", Texto: "aprovada", Icone: "check"},
		"pendente":    {Cls: "aviso", Texto: "pendente", Icone: "relogio"},
		"nao_exigida": {Cls: "neutro", Texto: "não exigida"},
	}
	selosEstadoMR = map[string]Selo{
		"draft":    {Cls: "neutro", Texto: "draft"},
		"aberta":   {Cls: "info", Texto: "aberta"},
		"pronta":   {Cls: "ok", Texto: "pronta"},
		"mesclada": {Cls: "neutro", Texto: "mesclada"},
		"fechada":  {Cls: "apagado", Texto: "fechada"},
	}
	papeis = map[string]string{"planejamento": "planejamento", "implementacao": "implementação", "revisao": "revisão"}
)

// seloDe devolve o selo do valor, ou o selo tracejado "desconhecido" quando o snapshot não o deu
// ou esta versão não o conhece.
func seloDe(v *string, tabela map[string]Selo) Selo {
	if v != nil {
		if s, ok := tabela[*v]; ok {
			return s
		}
	}
	return Selo{Cls: "tracejado", Texto: "desconhecido", Icone: "duvida"}
}

// seloVencido é o selo de dado que passou do prazo da fonte.
var seloVencido = Selo{Cls: "aviso", Texto: "vencido", Icone: "relogio", Title: "o cache passou do prazo da fonte"}

// agenteDe traduz o estado do pane/terminal diferenciando explicitamente:
//   - sem pane associado ("sem agente");
//   - runtime indisponível (h.Erro != nil);
//   - terminal ausente (*h.Status == "ausente");
//   - dado vencido (a.Vencido == true).
func agenteDe(h *central.Herdr, agora time.Time) AgenteVista {
	if h == nil {
		return AgenteVista{Texto: "sem agente", Cls: "apagado", Title: "estado do agente: sem pane"}
	}
	if h.Status == nil {
		if h.Erro != nil {
			return AgenteVista{
				Texto: "indisponível",
				Cls:   "erro",
				Title: "runtime indisponível: " + h.Erro.Codigo,
			}
		}
		return AgenteVista{Texto: "sem resposta", Cls: "apagado", Title: "estado do agente: o runtime não respondeu"}
	}
	a, ok := agentes[*h.Status]
	if !ok {
		a = AgenteVista{Texto: "sem resposta", Cls: "apagado"}
	}
	a.Title = "estado do agente: " + *h.Status
	a.Vencido = central.Vencido(central.FonteHerdr, h.AtualizadoEm, agora)
	if h.Erro != nil {
		a.Vencido = true
		a.Title = "runtime indisponível (" + h.Erro.Codigo + "); último estado conhecido: " + *h.Status
	}
	return a
}

// frescorEm é a idade de um valor em cache, como o rodapé do TUI a escreve, e se ela passou do
// prazo da fonte.
func frescorEm(agora time.Time, fonte string, atualizadoEm *string, erro *central.Erro) Frescor {
	f := Frescor{}
	if atualizadoEm == nil {
		f.Nunca = true
	} else {
		f.Idade = central.Idade(*atualizadoEm, agora)
		f.Vencido = central.Vencido(fonte, atualizadoEm, agora)
		// "agora" ao lado de "vencido" se contradiz (o prazo do Herdr é de 15 s): dá os segundos.
		if t, err := time.Parse(time.RFC3339, *atualizadoEm); err == nil && f.Vencido && agora.Sub(t) < time.Minute {
			f.Idade = fmt.Sprintf("há %d s", int(agora.Sub(t)/time.Second))
		}
	}
	if erro != nil {
		f.Erro = erro.Codigo
	}
	return f
}

func vistaOnda(o central.Onda, proj *central.PaneCoordApresentacao, esperam int, tons map[string]int, agora time.Time) OndaVista {
	id := strconv.FormatInt(o.ID, 10)
	ov := OndaVista{
		Dono: nomeDono(o.Dono), donoID: nomeDonoID(o.Dono), Maquina: maqDaOnda(o),
		ID: o.ID, Anchor: "onda-" + id, BarraID: "onda-" + id + "-barra", Titulo: o.Titulo, Coordenador: o.Coordenador,
		PaneCoord: paneCoordDe(o, proj),
		Modelo:    modeloDePar(o.Modelo, o.Esforco),
		Limite:    "até " + o.AutorizacaoAte + " · " + o.Ordem, Href: "/onda/" + id, Total: len(o.US), Esperam: esperam,
		Msgs: vistaMsgs(o.Mensagens), MsgsQtd: len(o.Mensagens), LimiteMsg: LimiteTexto,
	}
	ov.Criada = hora.DataRFC(o.CriadaEm)
	ultAtiv := o.CriadaEm
	if o.UltimaAtividadeEm != nil && *o.UltimaAtividadeEm != "" {
		ultAtiv = *o.UltimaAtividadeEm
	}
	ov.UltimaAtividade = central.Idade(ultAtiv, agora)
	if ov.Titulo == "" {
		ov.Titulo = "onda " + id
	}
	visto := map[string]bool{}
	nomes := map[string]string{}
	for _, u := range o.US {
		nomes[u.Chave] = u.ID
	}
	merge := o.AutorizacaoAte == "merge"
	epicos := map[string]bool{}
	for _, u := range o.US {
		if u.Status == "done" {
			ov.Feitas++
		}
		for _, e := range u.Taiga.Epicos {
			k := u.Projeto + "/" + strconv.Itoa(e.Ref)
			if e.URL != "" {
				k = e.URL
			}
			if !epicos[k] {
				epicos[k] = true
				ov.Epicos = append(ov.Epicos, EpicoVista{Ref: e.Ref, Titulo: e.Titulo, URL: e.URL})
			}
		}
		if !visto[u.Projeto] {
			visto[u.Projeto] = true
			ov.Projetos = append(ov.Projetos, ProjetoTag{Slug: u.Projeto, Tom: tons[u.Projeto]})
		}
		uv := vistaUS(u, merge, tons, nomes, agora)
		if maquinaOffline(o) {
			uv.vencer()
		}
		ov.US = append(ov.US, uv)
		for i, m := range u.MRs {
			if m.Estado != nil && (*m.Estado == "mesclada" || *m.Estado == "fechada") {
				continue
			}
			fresca := !uv.MRs[i].Vencido
			if m.Pipeline != nil && *m.Pipeline == "falhou" {
				ov.falhando++
				if fresca {
					ov.falhandoAtuais++
				}
			}
			if m.Estado != nil && *m.Estado == "pronta" {
				ov.prontas++
				if merge {
					ov.esperaMerge++
					if fresca {
						ov.esperaMergeAtuais++
					}
				} else {
					ov.paraRevisao++
					if fresca {
						ov.paraRevisaoAtuais++
					}
				}
			}
		}
	}
	if enc := central.EncerramentoDe(o); enc != nil && enc.Pronta {
		ov.Concluida = true
	}
	var seloParada, seloPausada *Selo
	if o.PausadaEm != nil {
		ov.Pausada = true
		ov.PausaMotivo = derefStr(o.PausaMotivo)
		s := seloPausadaDe(o)
		seloPausada = &s
	} else if o.Inatividade != nil && o.Inatividade.Estado == central.InatividadeParada {
		ov.Parada = true
		s, aviso := seloParadaDe(o.Inatividade, agora)
		seloParada = &s
		ov.AvisoCoord = aviso
	}
	switch {
	case esperam > 0:
		ov.Atencao = 4
	case ov.falhando > 0:
		ov.Atencao = 3
	case ov.Parada:
		ov.Atencao = 2
	case ov.prontas > 0:
		ov.Atencao = 1
	}
	if esperam > 0 {
		ov.Sinais = append(ov.Sinais, Selo{Cls: "aviso-forte", Texto: fmt.Sprintf("%d %s", esperam, plural(esperam, "espera você", "esperam você")), Icone: "user"})
	}
	if ov.falhando > 0 {
		ov.Sinais = append(ov.Sinais, Selo{Cls: "erro", Texto: fmt.Sprintf("%d %s", ov.falhando, plural(ov.falhando, "pipeline falhou", "pipelines falharam")), Icone: "x"})
	}
	if seloParada != nil {
		ov.Sinais = append(ov.Sinais, *seloParada)
	}
	if seloPausada != nil {
		ov.Sinais = append(ov.Sinais, *seloPausada)
	}
	if ov.esperaMerge > 0 {
		ov.Sinais = append(ov.Sinais, Selo{Cls: "info", Texto: fmt.Sprintf("%d %s", ov.esperaMerge, plural(ov.esperaMerge, "MR espera merge", "MRs esperam merge")), Icone: "merge"})
	}
	if ov.paraRevisao > 0 {
		ov.Sinais = append(ov.Sinais, Selo{Cls: "info", Texto: fmt.Sprintf("%d %s", ov.paraRevisao, plural(ov.paraRevisao, "MR pronta", "MRs prontas")), Icone: "merge", Title: "pronta para a revisão humana; esta onda não autoriza merge"})
	}
	if ov.Concluida {
		ov.Sinais = append(ov.Sinais, Selo{Cls: "ok", Texto: "concluída", Icone: "check"})
	}
	return ov
}

func seloPausadaDe(o central.Onda) Selo {
	title := "pausada em " + hora.DataHoraRFC(derefStr(o.PausadaEm))
	if m := strings.TrimSpace(derefStr(o.PausaMotivo)); m != "" {
		title += " — " + m
	}
	return Selo{Cls: "neutro", Texto: "pausada", Icone: "relogio", Title: title}
}

func seloParadaDe(in *central.InatividadeOnda, agora time.Time) (Selo, string) {
	texto := "parada"
	if in.ParadaDesde != nil && *in.ParadaDesde != "" {
		idade := central.Idade(*in.ParadaDesde, agora)
		if strings.HasPrefix(idade, "há ") {
			texto = "parada " + idade
		} else {
			texto = "parada há " + idade
		}
	}
	aviso := ""
	switch in.AvisoCoordEstado {
	case central.AvisoCoordEnviado:
		if in.AvisoCoordEm != nil && *in.AvisoCoordEm != "" {
			aviso = "coordenador avisado às " + hora.HoraRFC(*in.AvisoCoordEm)
		} else {
			aviso = "coordenador avisado"
		}
	case central.AvisoCoordPendente:
		aviso = "aviso ao coordenador pendente"
	case central.AvisoCoordFalhou:
		aviso = "aviso ao coordenador falhou"
	}
	var partes []string
	if p := derefStr(in.PatamarAtual); p != "" {
		partes = append(partes, "patamar "+p)
	}
	if aviso != "" {
		partes = append(partes, aviso)
	}
	return Selo{Cls: "aviso", Texto: texto, Icone: "relogio", Title: strings.Join(partes, " · ")}, aviso
}

// esperaDe é o motivo da espera da US; vazio sem motivo. O html/template escapa o texto.
func esperaDe(u central.US) string {
	if u.EsperaMotivo == nil {
		return ""
	}
	return *u.EsperaMotivo
}

// vencer marca como velho o que a US mostra e depende do daemon local da máquina offline:
// o agente (Herdr) e a conferência da spec. Taiga e MRs seguem o próprio frescor, pois podem
// estar sendo atualizados em dia pelo servidor.
func (u *USVista) vencer() {
	u.Agente.Vencido = true
	if u.Spec.Tem {
		u.Spec.Vencida = true
	}
}

func vistaUS(u central.US, merge bool, tons map[string]int, nomes map[string]string, agora time.Time) USVista {
	modExec := modeloDePar(u.ModeloExecutor, u.EsforcoExecutor)
	modRev := modeloDePar(u.ModeloRevisor, u.EsforcoRevisor)
	var modLegado ModeloVista
	if modExec.Texto == "" && modRev.Texto == "" {
		modLegado = modeloDePar(u.Modelo, u.Esforco)
	}
	uv := USVista{
		ID: u.ID, Anchor: "us-" + u.Projeto + "-" + strconv.Itoa(u.Ref), Projeto: ProjetoTag{Slug: u.Projeto, Tom: tons[u.Projeto]},
		Agente: agenteDe(u.Herdr, agora), Modelo: modLegado, ModeloExecutor: modExec, ModeloRevisor: modRev,
		Spec: vistaSpec(u.Spec, agora, refs.RotaSpec(u.Projeto, u.Ref)), Espera: esperaDe(u), SemMRs: len(u.MRs) == 0, MRsQtd: len(u.MRs),
	}
	if s, ok := statusUS[u.Status]; ok {
		uv.Status = s
	} else {
		uv.Status = Selo{Cls: "neutro", Texto: u.Status}
	}
	if u.Taiga.Titulo != nil {
		uv.Titulo = *u.Taiga.Titulo
	}
	if u.Taiga.Status != nil {
		uv.TaigaStatus = *u.Taiga.Status
	}
	if u.Taiga.URL != nil {
		uv.TaigaURL = *u.Taiga.URL
	}
	fr := frescorEm(agora, central.FonteTaiga, u.Taiga.AtualizadoEm, u.Taiga.Erro)
	uv.TaigaIdade, uv.TaigaNunca, uv.TaigaVencido, uv.TaigaErro = fr.Idade, fr.Nunca, fr.Vencido, fr.Erro
	for _, d := range u.DependeDe {
		if n, ok := nomes[d]; ok {
			d = n
		}
		uv.Dependencias = append(uv.Dependencias, d)
	}
	if p, ok := papeis[derefStr(u.Papel)]; ok {
		uv.Papel = p
		if u.Rodada != nil {
			uv.Papel += ", rodada " + strconv.Itoa(*u.Rodada)
		}
	}
	var falhando, prontas, comPrecond int
	desconhecido := false
	for _, m := range u.MRs {
		mv := vistaMR(m, merge, agora)
		uv.MRs = append(uv.MRs, mv)
		if m.DraftComPrecondicao() {
			comPrecond++
		}
		if m.Estado == nil || m.Pipeline == nil {
			desconhecido = true
		}
		if m.Estado != nil && (*m.Estado == "mesclada" || *m.Estado == "fechada") {
			continue
		}
		if m.Pipeline != nil && *m.Pipeline == "falhou" {
			falhando++
		}
		if m.Estado != nil && *m.Estado == "pronta" {
			prontas++
		}
	}
	if falhando > 0 {
		uv.ResumoMRs = append(uv.ResumoMRs, Selo{Cls: "erro", Texto: fmt.Sprintf("%d %s", falhando, plural(falhando, "pipeline falhou", "pipelines falharam")), Icone: "x"})
	}
	if prontas > 0 {
		t := plural(prontas, "MR pronta", "MRs prontas")
		if merge {
			t = plural(prontas, "MR espera merge", "MRs esperam merge")
		}
		uv.ResumoMRs = append(uv.ResumoMRs, Selo{Cls: "info", Texto: fmt.Sprintf("%d %s", prontas, t), Icone: "merge"})
	}
	if comPrecond > 0 {
		uv.ResumoMRs = append(uv.ResumoMRs, Selo{Cls: "aviso", Texto: fmt.Sprintf("%d %s", comPrecond, plural(comPrecond, "MR em draft com pré-condição", "MRs em draft com pré-condição")), Icone: "relogio"})
	}
	if desconhecido {
		uv.ResumoMRs = append(uv.ResumoMRs, Selo{Cls: "tracejado", Texto: "desconhecido"})
	}
	for _, p := range u.Pendencias {
		switch p.Estado {
		case central.EstadoAberta:
			uv.Esperam++
		case central.EstadoRespondida:
		default:
			continue
		}
		uv.Pendencias = append(uv.Pendencias, pendItemDe(p, agora))
	}
	return uv
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func vistaMR(m central.MR, merge bool, agora time.Time) MRVista {
	mv := MRVista{URL: m.URL, Rotulo: m.RefCurta(), Caminho: m.ProjetoPath, IaC: m.IaC, Pipeline: seloDe(m.Pipeline, selosPipeline), Aprovacao: seloDe(m.Aprovacao, selosAprovacao)}
	if m.Estado == nil {
		mv.Estado = Selo{Cls: "tracejado", Texto: "sem estado"}
	} else if s, ok := selosEstadoMR[*m.Estado]; ok {
		mv.Estado = s
		if *m.Estado == "pronta" && merge {
			mv.Estado = Selo{Cls: "info", Texto: "espera merge"}
		}
		if m.DraftComPrecondicao() {
			mv.Estado = Selo{Cls: "aviso", Texto: "draft com pré-condição", Icone: "relogio", Title: "em Draft de propósito, não pronta: " + *m.Precondicao}
			mv.Precondicao = *m.Precondicao
		}
	} else {
		mv.Estado = Selo{Cls: "tracejado", Texto: "desconhecido"}
	}
	mv.Vencido = central.Vencido(central.FonteMR, m.AtualizadoEm, agora)
	if m.Erro != nil {
		mv.Erro = m.Erro.Codigo
	}
	// Pipeline e aprovação valem desde SituacaoEm; sem ele (e sem falha) valem desde AtualizadoEm.
	lidosEm := m.SituacaoEm
	if lidosEm == nil && m.SituacaoErro == nil {
		lidosEm = m.AtualizadoEm
	}
	if central.Vencido(central.FonteMR, lidosEm, agora) {
		mv.Vencido = true
	}
	if m.SituacaoErro != nil {
		mv.ExtraFalhou = m.SituacaoErro.Codigo
		if m.SituacaoEm == nil {
			mv.ValoresLidos = "nunca"
		} else {
			mv.ValoresLidos = central.Idade(*m.SituacaoEm, agora)
		}
	}
	return mv
}

func vistaSituacao(ondas []OndaVista, snap central.Snapshot, agora time.Time) SituacaoVista {
	var s SituacaoVista
	s.Ondas, s.OndasRot = len(ondas), plural(len(ondas), "onda aberta", "ondas abertas")
	var esperam, falhando, paradas, merge, revisao, concluidas, fora int
	for _, o := range ondas {
		esperam += o.Esperam
		if o.Concluida {
			concluidas++
		}
		if o.Parada {
			paradas++
		}
		// Em máquina offline, só entram na situação MRs ainda frescas (ex.: atualizadas pelo servidor).
		if o.Maquina != nil && !o.Maquina.Online {
			fora++
			falhando += o.falhandoAtuais
			merge += o.esperaMergeAtuais
			revisao += o.paraRevisaoAtuais
			continue
		}
		falhando += o.falhando
		merge += o.esperaMerge
		revisao += o.paraRevisao
	}
	if esperam > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "aviso", Icone: "user", Href: "/pendencias", Texto: fmt.Sprintf("%d %s", esperam, plural(esperam, "pendência espera você", "pendências esperam você"))})
	}
	if falhando > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "erro", Icone: "x", Texto: fmt.Sprintf("%d %s", falhando, plural(falhando, "pipeline falhou", "pipelines falharam"))})
	}
	if paradas > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "aviso", Icone: "relogio", Texto: fmt.Sprintf("%d %s", paradas, plural(paradas, "onda parada", "ondas paradas"))})
	}
	if merge > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "info", Icone: "merge", Texto: fmt.Sprintf("%d %s", merge, plural(merge, "MR espera merge", "MRs esperam merge"))})
	}
	if revisao > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "info", Icone: "merge", Texto: fmt.Sprintf("%d %s", revisao, plural(revisao, "MR pronta para revisão", "MRs prontas para revisão"))})
	}
	if concluidas > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "ok", Icone: "check", Texto: fmt.Sprintf("%d %s", concluidas, plural(concluidas, "onda concluída", "ondas concluídas"))})
	}
	if fora > 0 {
		s.Itens = append(s.Itens, ItemSituacao{Cls: "aviso", Icone: "maquina", Texto: fmt.Sprintf("%d %s, com dados vencidos", fora, plural(fora, "onda em máquina offline", "ondas em máquina offline"))})
	}
	var venc []string
	for _, nome := range central.Fontes {
		if f, ok := snap.Fontes[nome]; ok && central.Vencido(nome, f.AtualizadoEm, agora) {
			venc = append(venc, nome+" ("+strings.TrimPrefix(frescorEm(agora, nome, f.AtualizadoEm, nil).Idade, "há ")+")")
		}
	}
	s.Vencidas = strings.Join(venc, ", ")
	return s
}

// LegendaItem é uma linha de "Como ler": o selo e o que ele quer dizer.
type LegendaItem struct {
	Selo Selo
	Desc string
}

var (
	legendaVencido      = LegendaItem{Selo{Cls: "aviso", Texto: "vencido", Icone: "relogio"}, "cache velho: não é o estado de agora"}
	legendaDesconhecido = LegendaItem{Selo{Cls: "tracejado", Texto: "desconhecido", Icone: "duvida"}, "a fonte ainda não disse"}
)

// Legenda são os selos que a Central (aba Todos ou de projeto) pode mostrar.
func (c Central) Legenda() []LegendaItem {
	return []LegendaItem{
		{Selo{Cls: "aviso-forte", Texto: "esperam você", Icone: "user"}, "pendências que só você responde"},
		{Selo{Cls: "erro", Texto: "pipeline falhou", Icone: "x"}, "MR aberta com pipeline que falhou (o mesmo texto na onda, na US e na MR)"},
		{Selo{Cls: "aviso", Texto: "parada", Icone: "relogio"}, "onda aberta sem atualizações acima do patamar configurado"},
		{Selo{Cls: "neutro", Texto: "pausada", Icone: "relogio"}, "onda pausada explicitamente pela CLI (monitoramento suspenso)"},
		{Selo{Cls: "info", Texto: "MR espera merge", Icone: "merge"}, "MR mesclável em onda até merge; o merge é do coordenador"},
		{Selo{Cls: "info", Texto: "MR pronta", Icone: "merge"}, "MR mesclável em onda que não autoriza merge: espera a revisão humana"},
		{Selo{Cls: "ok", Texto: "concluída", Icone: "check"}, "pronta para encerrar"},
		legendaVencido,
		legendaDesconhecido,
	}
}

// Vals é o hx-vals estático do #vivo: o hash da lista e a composição que a página renderizou
// (ondas na ordem, US e abas). O /vivo só manda oob para esses ids, então a lista de uma página
// desatualizada nunca ganha alvo que ela não tem (spec §6).
func (c Central) Vals() string {
	var ondas, us, abas []string
	for _, o := range c.Ondas {
		ondas = append(ondas, strconv.FormatInt(o.ID, 10))
		for _, u := range o.US {
			us = append(us, u.Anchor)
		}
	}
	for _, a := range c.Abas {
		abas = append(abas, a.ID)
	}
	b, _ := json.Marshal(map[string]string{"v": c.Hash, "o": strings.Join(ondas, ","), "u": strings.Join(us, ","), "a": strings.Join(abas, ",")})
	return string(b)
}
