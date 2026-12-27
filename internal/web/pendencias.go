package web

import (
	"context"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// ehFragmento diz se a requisição pede só o fragmento (htmx). A restauração do histórico (botão
// Voltar) também chega com HX-Request, mas o htmx troca o <body> pela resposta: ali o servidor
// devolve a página inteira (spec §2.2, B3). A meta do htmx já tira o HX-Request desse pedido
// (historyRestoreAsHxRequest:false); esta é a segunda defesa, e as duas são obrigatórias.
func ehFragmento(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true"
}

// erroFragmento responde um 4xx/5xx de fragmento. Com alvo, os cabeçalhos HX-Retarget e HX-Reswap
// mandam a mensagem para o espaço reservado do formulário, que fica com o texto digitado (spec
// §5.3, B2): o responseHandling da meta troca o 4xx no alvo do pedido, e sem isso o erro ocuparia
// o lugar do item. Sem alvo (o /corpo), os dois cabeçalhos são omitidos: o pedido já declara o
// próprio alvo, e o erro entra nele sem apagar o <summary>.
func erroFragmento(w http.ResponseWriter, status int, alvo, corpo string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	if alvo != "" {
		h.Set("HX-Retarget", alvo)
		h.Set("HX-Reswap", "innerHTML")
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, corpo)
}

// erroHX é o erro de qualquer rota quando o pedido é de fragmento: o POST da resposta vai para o
// espaço reservado do formulário, o filtro da aba Pendências para o aviso da página, e o /corpo
// (e o /vivo, que não troca nada) ficam sem cabeçalho de retarget.
func (s *Servidor) erroHX(w http.ResponseWriter, r *http.Request, status int, msg string) {
	corpo := "<p>" + html.EscapeString(msg) + "</p>"
	switch {
	case r.Method == http.MethodPost:
		erroFragmento(w, status, "find .erro", corpo)
	case r.URL.Path == "/pendencias":
		erroFragmento(w, status, "#pend-aviso", corpo)
	default:
		corpo = `<p class="aviso erro" role="alert">` + html.EscapeString(msg)
		if ref, ok := pendDe(r); ok {
			corpo += ` <a href="` + html.EscapeString(refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero)) + `">Abrir a pendência numa página</a>`
		}
		corpo += `</p>`
		erroFragmento(w, status, "", corpo)
	}
}

// pendenciasPagina é o que o modelo "pendencias" recebe.
type pendenciasPagina struct {
	base
	Pendencias
	// Abas desfaz a ambiguidade entre base.Abas e Pendencias.Abas (a mesma faixa).
	Abas []Aba
}

// completarOndas preenche, via VerOnda pontual e deduplicado, as ondas de pendências que não
// vieram no snapshot de ondas abertas (ex.: pendência aberta em onda encerrada).
func (s *Servidor) completarOndas(ctx context.Context, ondas map[int64]infoOnda, pends ...central.Pendencia) {
	if ondas == nil {
		return
	}
	tentadas := map[int64]bool{}
	for _, p := range pends {
		if p.OndaID <= 0 {
			continue
		}
		if _, ok := ondas[p.OndaID]; ok || tentadas[p.OndaID] {
			continue
		}
		tentadas[p.OndaID] = true
		if o, err := s.fonte().VerOnda(ctx, p.OndaID); err == nil {
			ondas[p.OndaID] = infoOndaDe(o)
		}
	}
}

func filtroCentralDe(f FiltroPend, gerente bool) central.FiltroPendenciasWeb {
	return central.FiltroPendenciasWeb{
		Aba:     f.Aba,
		Gerente: gerente,
		Usuario: f.Usuario,
		Projeto: f.Projeto,
		Coord:   f.Coord,
		Onda:    f.Onda,
		Pagina:  f.Pagina,
		Limite:  itensPorPagina,
	}
}

// pendencias atende /pendencias: as abas Atuais e Histórico, com filtros e paginação de 20 em 20
// na URL. Com HX-Request devolve só o #pend-conteudo; com HX-History-Restore-Request, a página inteira.
func (s *Servidor) pendencias(w http.ResponseWriter, r *http.Request) {
	gerente := ehGerente(r)
	eu := idDe(r)
	f, normQuery := parseFiltroPend(r.URL.Query(), eu)
	pag, err := s.fonte().PaginaPendenciasWeb(r.Context(), filtroCentralDe(f, gerente))
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	v := vistaPaginaPendencias(pag, s.agora(), eu, gerente, normQuery)
	w.Header().Add("Vary", "HX-Request, HX-History-Restore-Request")
	if !ehFragmento(r) {
		// Valor impossível ou redundante na URL (onda encerrada, página fora de faixa, link velho):
		// redireciona para a URL canônica.
		if v.Normalizado {
			http.Redirect(w, r, v.URL(), http.StatusSeeOther)
			return
		}
		s.pagina(w, http.StatusOK, "pendencias", pendenciasPagina{
			base:       base{Recorte: recorteWeb(r), Titulo: "Pendências", Usuario: usuarioDe(r), Cheia: true, Maquinas: topoMaquinas(pag.ResumoAbas.Maquinas, gerente)},
			Pendencias: v,
			Abas:       v.Abas,
		})
		return
	}
	// O botão Voltar depende de cada filtro ser uma entrada do histórico: o endereço canônico
	// entra (push). Se o servidor normalizou, a entrada atual é corrigida no lugar (replace).
	if v.Normalizado {
		w.Header().Set("HX-Replace-Url", v.URL())
	} else {
		w.Header().Set("HX-Push-Url", v.URL())
	}
	s.pagina(w, http.StatusOK, "pend-conteudo", v)
}

// vivoPendencias é o /vivo da aba Pendências (spec §6): só as contagens das abas com badge, a idade
// dos dados e, se a lista da aba/página ativa é a que a página tem, o contador do grupo. Se a lista
// mudou, nada é inserido nem movido: a resposta traz o aviso.
func (s *Servidor) vivoPendencias(w http.ResponseWriter, r *http.Request, q url.Values, aba AbaAtual) {
	gerente := ehGerente(r)
	eu := idDe(r)
	f, _ := parseFiltroPend(aba.Query, eu)
	pag, err := s.fonte().PaginaPendenciasWeb(r.Context(), filtroCentralDe(f, gerente))
	if err != nil {
		// hx-swap="none": o erro não troca nada na página; o próximo ciclo tenta de novo.
		if s.Log != nil {
			s.Log("web: vivo: %v", err)
		}
		http.Error(w, "indisponível", http.StatusServiceUnavailable)
		return
	}
	v := vistaPaginaPendencias(pag, s.agora(), eu, gerente, false)
	abas := conjunto(q.Get("a"))
	var as []Aba
	for _, a := range v.Abas {
		if a.ID != "" && abas[a.ID] {
			a.Oob = true
			as = append(as, a)
		}
	}
	v.Abas, v.FontesOob = as, true
	v.TopoOob = topoMaquinas(pag.ResumoAbas.Maquinas, gerente)
	v.TopoOob.Oob = true
	v.Igual = q.Get("v") == v.Hash && q.Get("comp") == v.Composicao()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.modelos.ExecuteTemplate(w, "vivo-pend", struct {
		Pendencias
		Grupos bool
	}{v, q.Get("g") != ""}); err != nil && s.Log != nil {
		s.Log("web: modelo vivo-pend: %v", err)
	}
}

// RespostaAtual é a resposta já dada, como o corpo da pendência respondida a mostra.
type RespostaAtual struct {
	Opcao      int
	Titulo     string
	Por, Idade string
	Comentario string
}

// corpoPend é o que os modelos "pend-corpo" e "form-resp" recebem.
type corpoPend struct {
	P                           central.Pendencia
	USID                        string
	Contexto                    *PendContexto
	Detalhe                     template.HTML
	SemDetalhe, ArquivoAlterado bool
	Href, CorpoHref, Acao       string
	LimiteTexto                 int
	// HX: o formulário envia por hx-post (no corpo do accordion); na página /p/… é um formulário comum.
	HX bool
	// ComComp: a página tem o campo #comp (aba Pendências) e o POST o inclui.
	ComComp bool
	// Trocar: o formulário abre com a resposta atual indicada.
	Trocar      bool
	AtualOpcao  int
	TextoAtual  string
	Resposta    RespostaAtual
	ResolvidaEm string
	// Spec é o painel da spec na versão da validação; só nas pendências de validação.
	Spec    SpecPainel
	TemSpec bool
}

func (s *Servidor) dadosCorpo(p central.Pendencia, ref refs.Pend, trocar bool) corpoPend {
	href := refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero)
	d := corpoPend{P: p, USID: refs.Exibir(ref.US.Ref), SemDetalhe: !p.TemDetalhe && p.Tipo != "validacao", ArquivoAlterado: p.ArquivoAlterado, Href: href, CorpoHref: href + "/corpo", Acao: href + "/responder", LimiteTexto: LimiteTexto, HX: true,
		Trocar: trocar && p.Estado == central.EstadoRespondida}
	if p.Detalhe != nil {
		d.Detalhe = RenderizarMarkdown(*p.Detalhe)
	}
	if p.ResolvidaEm != nil {
		d.ResolvidaEm = s.quando(*p.ResolvidaEm)
	}
	if p.Estado == central.EstadoRespondida {
		r := RespostaAtual{Por: quemFoi(p.RespondidaPor, p.RespondidaPorNome), Comentario: derefStr(p.Resposta)}
		if p.RespondidaEm != nil {
			r.Idade = central.Idade(*p.RespondidaEm, s.agora())
		}
		if p.RespostaOpcao != nil {
			r.Opcao = *p.RespostaOpcao
			for _, o := range p.Opcoes {
				if o.ID == r.Opcao {
					r.Titulo = o.Titulo
				}
			}
		}
		d.Resposta = r
		if d.Trocar {
			d.AtualOpcao, d.TextoAtual = r.Opcao, r.Comentario
		}
	}
	return d
}

// corpo atende /p/…/corpo: o fragmento do accordion da pendência (contexto, opções, formulário),
// carregado na primeira abertura. Sem HX-Request vai para a página da pendência.
func (s *Servidor) corpo(w http.ResponseWriter, r *http.Request) {
	ref, ok := pendDe(r)
	if !ok {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Endereço de pendência inválido.", "/")
		return
	}
	if !ehFragmento(r) {
		http.Redirect(w, r, refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero), http.StatusSeeOther)
		return
	}
	det, err := s.fonte().DetalhePendenciaWeb(r.Context(), ref)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	p := det.Pendencia
	d := s.dadosCorpo(p, ref, r.URL.Query().Get("trocar") == "1")
	ondas := map[int64]infoOnda{}
	if det.Onda != nil {
		ondas[det.Onda.ID] = infoOndaDe(central.Onda{
			ID:      det.Onda.ID,
			Titulo:  det.Onda.Titulo,
			Dono:    det.Onda.Dono,
			Maquina: det.Onda.Maquina,
		})
	}
	tons := map[string]int{ref.US.Projeto: det.ProjetoTom % 4}
	d.Contexto = contextoPendDe(p, ondas, tons)
	d.Contexto.semDonoProprio(idDe(r))
	d.Spec, d.TemSpec = s.specDaValidacaoDe(r, ref, p, det.Spec, det.ErroSpec)
	if d.TemSpec {
		d.Spec.ID = "spec-" + ref.US.Projeto + "-" + strconv.Itoa(ref.US.Ref) + "-" + strconv.Itoa(ref.Numero)
	}
	d.ComComp = abaDe(r.Header.Get("HX-Current-URL")).Tipo == abaDePend
	s.pagina(w, http.StatusOK, "pend-corpo", d)
}

// pagerDados representa os controles de paginação da lista de pendências (também usado em OOB).
type pagerDados struct {
	Pagina, Paginas   int
	Anterior, Proxima string
	Oob               bool
}

// insercaoPend representa uma faixa contígua de itens inseridos via hx-swap-oob mirando sempre
// uma âncora que já existe no DOM ("beforebegin:#<sobrev>" ou "beforeend:#lista-esp").
type insercaoPend struct {
	Oob   string
	Itens []PendItem
}

// respostaDados é o que o modelo "resposta" recebe: o item respondido e as contagens/diff que
// mudaram (spec §5.3).
type respostaDados struct {
	Item PendItem
	// Principal: o item é a resposta principal (o outerHTML do closest .pend o troca no lugar);
	// falso na aba Atuais quando o item saiu de não respondidas (outerHTML vazio o remove).
	Principal bool
	// AtualizarAtuais aplica o diff determinístico da leitura fresca PaginaPendenciasWeb no DOM:
	// remove IDs que saíram, insere faltantes na posição exata de v.Itens sem tocar nos <details>
	// sobreviventes, e atualiza #grupo-n-esp (v.Total), #vazio-esp e #pend-pager.
	AtualizarAtuais bool
	RemoverIDs      []string
	Insercoes       []insercaoPend
	Pager           *pagerDados
	// VivoOob reatualiza #vivo quando a página efetiva mudou (ex.: página 2 -> página 1).
	VivoOob *Pendencias
	// Comp é a composição exata dos itens renderizados após o POST (v.Composicao()).
	Comp     string
	NEsp     int
	VazioEsp bool
	AbaPend  *Aba
	Situacao *SituacaoVista
	Onda     *OndaVista
	US       *USVista
	Aviso    string
}

// diffListaAtuais calcula, sem heurísticas, as remoções e inserções OOB necessárias para levar
// os anchors do DOM atual (compItens) exatamente à lista ordenada v.Itens do servidor, sem tocar
// nos <details> que permanecem na página (preservando rascunhos e foco).
func diffListaAtuais(compItens []string, alvoAnchor string, alvoPermanece bool, novos []PendItem) (removerIDs []string, insercoes []insercaoPend) {
	emAlvo := make(map[string]bool, len(novos))
	for _, it := range novos {
		emAlvo[it.Anchor] = true
	}
	sobrev := make(map[string]bool, len(compItens))
	for _, x := range compItens {
		anc, _, _ := strings.Cut(x, ":")
		if anc == "" {
			continue
		}
		if anc == alvoAnchor {
			if alvoPermanece && emAlvo[anc] {
				sobrev[anc] = true
			}
			continue
		}
		if emAlvo[anc] {
			sobrev[anc] = true
		} else {
			removerIDs = append(removerIDs, anc)
		}
	}
	// Agrupa cada faixa contígua de itens faltantes em um único OOB mirando sempre uma âncora
	// que já existe no DOM (o próximo sobrevivente, via beforebegin:#<anc>, ou o fim da lista,
	// via beforeend:#lista-esp), garantindo ordem idêntica a novos sem encadear OOBs.
	var bloco []PendItem
	for _, it := range novos {
		if sobrev[it.Anchor] {
			if len(bloco) > 0 {
				insercoes = append(insercoes, insercaoPend{Oob: "beforebegin:#" + it.Anchor, Itens: bloco})
				bloco = nil
			}
			continue
		}
		bloco = append(bloco, it)
	}
	if len(bloco) > 0 {
		insercoes = append(insercoes, insercaoPend{Oob: "beforeend:#lista-esp", Itens: bloco})
	}
	return removerIDs, insercoes
}

// respostaFragmento responde o POST com HX-Request: o item respondido e as contagens, escolhidas
// pela aba em que a pessoa está (HX-Current-URL).
func (s *Servidor) respostaFragmento(w http.ResponseWriter, r *http.Request, p central.Pendencia) {
	agora := s.agora()
	trocou := p.RespostaVersao > 1
	loteParcial := p.EhLote && p.Estado == central.EstadoAberta
	d := respostaDados{Item: pendItemDe(p, agora), Principal: true}
	d.Item.Nova = true
	switch {
	case loteParcial:
		d.Aviso = "Resposta parcial enviada: " + p.ID + ". Restam itens no lote."
	case trocou:
		d.Aviso = "Resposta trocada: " + p.ID + ". O coordenador é avisado."
	default:
		d.Aviso = "Resposta enviada: " + p.ID + ". O coordenador é avisado."
	}
	aba := abaDe(r.Header.Get("HX-Current-URL"))
	if aba.Tipo == abaDePend {
		gerente := ehGerente(r)
		eu := idDe(r)
		f, _ := parseFiltroPend(aba.Query, eu)
		pag, err := s.fonte().PaginaPendenciasWeb(r.Context(), filtroCentralDe(f, gerente))
		if err != nil {
			ondas := map[int64]infoOnda{}
			s.completarOndas(r.Context(), ondas, p)
			d.Item.Contexto = contextoPendDe(p, ondas, nil)
			d.Item.Contexto.semDonoProprio(eu)
			if !f.EhHistorico() && !loteParcial {
				d.Principal = false
			}
		} else {
			ondas := infosOndasDeSlice(pag.OndasContexto)
			s.completarOndas(r.Context(), ondas, p)
			d.Item.Contexto = contextoPendDe(p, ondas, tonsDeProjetos(pag.ProjetosTom))
			v := vistaPaginaPendencias(pag, agora, eu, gerente, false)
			soDonosDeOutros(eu, v.Itens, []PendItem{d.Item})
			d.AbaPend = abaPendencias(v.Abas)

			cAba, cPag, itens, ok := lerComp(r.PostForm.Get("comp"))
			if v.EhHistorico() {
				// Na aba Histórico, o item permanece no lugar atualizado (respondida, ou aberta se lote parcial).
				d.Principal = true
				if ok && cAba == central.AbaPendenciasHistorico {
					itens = atualizarEstadoComp(itens, d.Item.Anchor, d.Item.Estado)
					d.Comp = montarComp(cAba, cPag, itens)
				} else {
					d.Comp = v.Composicao()
				}
			} else {
				// Na aba Atuais: reconcilia exatamente com v (leitura fresca do servidor) via diff
				// determinístico por identidade, sem destruir <details> sobreviventes e sem heurísticas.
				alvoPermanece := loteParcial
				d.Principal = alvoPermanece
				d.AtualizarAtuais = true
				d.NEsp = v.Total
				d.VazioEsp = v.Total == 0
				pgr := v.Pager()
				pgr.Oob = true
				d.Pager = &pgr
				d.Comp = v.Composicao()
				if ok && cAba == central.AbaPendenciasAtuais {
					d.RemoverIDs, d.Insercoes = diffListaAtuais(itens, d.Item.Anchor, alvoPermanece, v.Itens)
				}
				if f.Pagina != v.Pagina || pag.Normalizado {
					w.Header().Set("HX-Replace-Url", v.URL())
					d.VivoOob = &v
				}
			}
		}
	} else {
		sw, err := s.fonte().SnapshotWeb(r.Context(), false)
		if err == nil && (aba.Tipo == abaDeTodos || aba.Tipo == abaDeProjeto) {
			// Contagem do servidor, idempotente: serve também à troca de resposta.
			c := vistaCentralComPanes(sw.Snapshot, sw.PanesCoord, agora, filtroDaAba(aba, r))
			d.AbaPend = abaPendencias(c.Abas)
			c.Situacao.Oob = true
			d.Situacao = &c.Situacao
			for _, o := range c.Ondas {
				if o.ID != p.OndaID {
					continue
				}
				o.Oob = true
				d.Onda = &o
				anchor := "us-" + p.RefUS().Projeto + "-" + strconv.Itoa(p.RefUS().Ref)
				for _, u := range o.US {
					if u.Anchor == anchor {
						u.Oob = true
						d.US = &u
					}
				}
			}
		}
	}
	if d.AbaPend != nil {
		d.AbaPend.Oob = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.modelos.ExecuteTemplate(w, "resposta", d); err != nil && s.Log != nil {
		s.Log("web: modelo resposta: %v", err)
	}
}

// abaPendencias devolve a cópia da aba Pendências da faixa.
func abaPendencias(abas []Aba) *Aba {
	for _, a := range abas {
		if a.ID == "aba-n-pendencias" {
			return &a
		}
	}
	return nil
}

func removerAnchorComp(itens []string, anchor string) []string {
	prefixo := anchor + ":"
	out := make([]string, 0, len(itens))
	for _, x := range itens {
		if !strings.HasPrefix(x, prefixo) {
			out = append(out, x)
		}
	}
	return out
}

func atualizarEstadoComp(itens []string, anchor, estado string) []string {
	prefixo := anchor + ":"
	out := make([]string, len(itens))
	for i, x := range itens {
		if strings.HasPrefix(x, prefixo) {
			out[i] = prefixo + estado
		} else {
			out[i] = x
		}
	}
	return out
}
