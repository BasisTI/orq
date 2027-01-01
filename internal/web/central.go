package web

import (
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

const (
	eventosPorPagina = 25
	// detalheMaximo corta o detalhe de um evento na página; o diário inteiro está no orq diario.
	detalheMaximo = 600
	abaOndaUS     = "us"
	abaOndaDiario = "diario"
)

// frescor é a idade de um valor em cache, como o rodapé do TUI a escreve, e se ela passou do
// prazo da fonte.
type Frescor struct {
	Idade   string
	Vencido bool
	Nunca   bool
	Erro    string
}

func (s *Servidor) frescor(fonte string, atualizadoEm *string, erro *central.Erro) Frescor {
	return frescorEm(s.agora(), fonte, atualizadoEm, erro)
}

type pendLink struct {
	ID, Href, Tipo, Estado string
}

type mrVista struct {
	URL, Rotulo string
	Estado      string // vazio: o cache ainda não tem estado
	// Pipeline e Aprovacao são sempre preenchidos: "desconhecido" quando o cache não tem o dado.
	Pipeline, Aprovacao       string
	PipelineCls, AprovacaoCls string
	// Situacao é a idade de Pipeline e Aprovacao e a falha da consulta extra, no padrão das fontes.
	Situacao Frescor
	Frescor
}

type usVista struct {
	ID, Titulo, Status, StatusTaiga, TaigaURL string
	Dependencias                              []string
	Agente                                    string // estado do agente, nunca o pane
	AgenteVencido                             bool
	Taiga                                     Frescor
	MRs                                       []mrVista
	Pendencias                                []pendLink
}

type ondaVista struct {
	ID                   int64
	Href, Titulo, Ate    string
	Ordem, Dono, donoID  string
	Maquina              *MaqVista
	PaneCoord            PaneCoordVista
	Concluida, Encerrada bool
	ParadaSelo           *Selo
	PausadaSelo          *Selo
	UltimaAtividade      string
	AvisoCoord           string
	Feitas               int
	US                   []usVista
}

var (
	rotuloPipeline  = map[string]string{"sucesso": "sucesso", "falhou": "falhou", "rodando": "rodando", "pendente": "pendente", "sem": "sem pipeline"}
	rotuloAprovacao = map[string]string{"aprovada": "aprovada", "pendente": "pendente", "nao_exigida": "não exigida"}
)

// rotuloSituacao escreve o pipeline ou a aprovação da MR e a classe do selo; valor ausente ou
// que esta versão não conhece é "desconhecido", dito por extenso.
func rotuloSituacao(v *string, rotulos map[string]string) (texto, cls string) {
	if v != nil {
		if t, ok := rotulos[*v]; ok {
			return t, *v
		}
	}
	return "desconhecido", "desconhecido"
}

var rotuloAte = map[string]string{"plano": "plano", "mr-pronta": "MR pronta", "merge": "merge"}

// vistaOnda preserva a ordem das US e expõe apenas a apresentação do pane.
func (s *Servidor) vistaOnda(o central.Onda, proj *central.PaneCoordApresentacao) ondaVista {
	ov := ondaVista{Dono: nomeDono(o.Dono), donoID: nomeDonoID(o.Dono), Maquina: maqDaOnda(o), PaneCoord: paneCoordDe(o, proj), ID: o.ID, Href: "/onda/" + strconv.FormatInt(o.ID, 10), Titulo: o.Titulo, Ate: rotuloAte[o.AutorizacaoAte], Ordem: o.Ordem, Encerrada: o.EncerradaEm != nil}
	if ov.Ate == "" {
		ov.Ate = o.AutorizacaoAte
	}
	if enc := central.EncerramentoDe(o); enc != nil && enc.Pronta {
		ov.Concluida = true
	}
	if !ov.Encerrada {
		agora := s.agora()
		ultAtiv := o.CriadaEm
		if o.UltimaAtividadeEm != nil && *o.UltimaAtividadeEm != "" {
			ultAtiv = *o.UltimaAtividadeEm
		}
		ov.UltimaAtividade = central.Idade(ultAtiv, agora)
		if o.PausadaEm != nil {
			sp := seloPausadaDe(o)
			ov.PausadaSelo = &sp
		} else if o.Inatividade != nil && o.Inatividade.Estado == central.InatividadeParada {
			sp, aviso := seloParadaDe(o.Inatividade, agora)
			ov.ParadaSelo = &sp
			ov.AvisoCoord = aviso
		}
	}
	for _, u := range o.US {
		if u.Status == "done" {
			ov.Feitas++
		}
		uv := usVista{ID: u.ID, Status: u.Status, Dependencias: u.DependeDe, Taiga: s.frescor(central.FonteTaiga, u.Taiga.AtualizadoEm, u.Taiga.Erro)}
		if u.Taiga.Titulo != nil {
			uv.Titulo = *u.Taiga.Titulo
		}
		if u.Taiga.Status != nil {
			uv.StatusTaiga = *u.Taiga.Status
		}
		if u.Taiga.URL != nil {
			uv.TaigaURL = *u.Taiga.URL
		}
		uv.Agente, uv.AgenteVencido = s.agente(u.Herdr)
		for _, m := range u.MRs {
			mv := mrVista{URL: m.URL, Rotulo: m.RefCurta(), Frescor: s.frescor(central.FonteMR, m.AtualizadoEm, m.Erro)}
			if m.Estado != nil {
				mv.Estado = *m.Estado
			}
			mv.Pipeline, mv.PipelineCls = rotuloSituacao(m.Pipeline, rotuloPipeline)
			mv.Aprovacao, mv.AprovacaoCls = rotuloSituacao(m.Aprovacao, rotuloAprovacao)
			mv.Situacao = s.frescor(central.FonteMR, m.SituacaoEm, m.SituacaoErro)
			uv.MRs = append(uv.MRs, mv)
		}
		for _, p := range u.Pendencias {
			if p.Estado != central.EstadoRespondida && p.Estado != central.EstadoAberta {
				continue
			}
			r := p.RefUS()
			uv.Pendencias = append(uv.Pendencias, pendLink{ID: p.ID, Href: refs.RotaPendencia(r.Projeto, r.Ref, p.Numero), Tipo: p.Tipo, Estado: p.Estado})
		}
		ov.US = append(ov.US, uv)
	}
	return ov
}

// agente devolve o estado do agente e se o dado do Herdr venceu. Vazio sem pane ou sem resposta.
func (s *Servidor) agente(h *central.Herdr) (string, bool) {
	if h == nil || h.Status == nil {
		return "", false
	}
	return *h.Status, central.Vencido(central.FonteHerdr, h.AtualizadoEm, s.agora())
}

func paginaLegadaValida(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && strconv.Itoa(n) == s
}

func resolverAbaOnda(q url.Values) string {
	if !q.Has(paramAba) {
		if paginaLegadaValida(q.Get("pagina")) {
			return abaOndaDiario
		}
		return abaOndaUS
	}
	if q.Get(paramAba) == abaOndaDiario {
		return abaOndaDiario
	}
	return abaOndaUS
}

func montarURLOnda(base0 string, q url.Values) string {
	if len(q) == 0 {
		return base0
	}
	return base0 + "?" + q.Encode()
}

func clonarQuery(q url.Values) url.Values {
	out := make(url.Values, len(q))
	maps.Copy(out, q)
	return out
}

func (s *Servidor) onda(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("id") {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Endereço de onda inválido.", "/")
		return
	}
	ctx := r.Context()
	o, pane, err := s.fonte().OndaWeb(ctx, id)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	if o == nil {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Não há onda com esse número.", "/")
		return
	}
	alvo := s.vistaOnda(*o, pane)
	if alvo.donoID == idDe(r) {
		alvo.Dono = ""
	}
	hist, err := s.fonte().HistoricoDaOnda(ctx, id)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	ativaOnda := ""
	if r.URL.Query().Get("origem") == "ondas" {
		ativaOnda = abaTabOndas
	}
	cab, snap, _ := s.comAbasSnap(r, base{Titulo: "Onda " + strconv.FormatInt(id, 10), Usuario: usuarioDe(r), Recarregar: !alvo.Encerrada, Larga: true}, ativaOnda)
	acompanhamentoUS := acompanhamento(*o, hist, tonsDe(snap), s.agora())
	alvo.Feitas = acompanhamentoUS.Feitas
	totalUS := len(acompanhamentoUS.US)

	voltar := ""
	params := r.URL.Query()
	filtro := filtroHistorico(params)
	qBase := queryHistorico(central.FiltroHistorico{})
	if params.Get("origem") == "ondas" && validarHistorico(filtro) == "" {
		qBase = queryHistorico(filtro)
		voltar = urlHistorico(filtro)
		qBase.Set("origem", "ondas")
	}
	base0 := "/onda/" + strconv.FormatInt(id, 10)
	aba := resolverAbaOnda(params)
	hrefUS := montarURLOnda(base0, qBase)
	qDiario := clonarQuery(qBase)
	qDiario.Set(paramAba, abaOndaDiario)
	hrefDiario := montarURLOnda(base0, qDiario)

	d := struct {
		base
		Onda                      ondaVista
		Coordenador               string
		Aba                       string
		HrefUS, HrefDiario        string
		HrefTentar                string
		DiarioErro                string
		TotalUS                   int
		Eventos                   []eventoVista
		Total                     int
		Pagina, Paginas           int
		Anterior, Proxima, Voltar string
		US                        []USVista
		Historico                 central.HistoricoUS
	}{
		base:        cab,
		Onda:        alvo,
		Coordenador: o.Coordenador,
		Aba:         aba,
		HrefUS:      hrefUS,
		HrefDiario:  hrefDiario,
		TotalUS:     totalUS,
		Voltar:      voltar,
	}

	if aba == abaOndaUS {
		d.US = acompanhamentoUS.US
		d.Historico = hist
		s.pagina(w, http.StatusOK, "onda", d)
		return
	}

	pagina, _ := strconv.Atoi(params.Get("pagina"))
	pagina = max(pagina, 1)
	qTentar := clonarQuery(qDiario)
	if pagina > 1 {
		qTentar.Set("pagina", strconv.Itoa(pagina))
	}
	d.HrefTentar = montarURLOnda(base0, qTentar)

	f := central.FiltroDiario{OndaID: id}
	total, err := s.fonte().ContarDiario(ctx, nil, f)
	if err != nil {
		status, msg := s.erroDiario(err)
		d.DiarioErro = msg
		s.pagina(w, status, "onda", d)
		return
	}
	paginas := max((total+eventosPorPagina-1)/eventosPorPagina, 1)
	pagina = min(pagina, paginas)
	f.Limite, f.Deslocamento = eventosPorPagina, (pagina-1)*eventosPorPagina
	es, err := s.fonte().Diario(ctx, nil, f)
	if err != nil {
		status, msg := s.erroDiario(err)
		d.DiarioErro = msg
		s.pagina(w, status, "onda", d)
		return
	}
	// O mais recente primeiro: é o que se quer ver no celular.
	evs := make([]eventoVista, 0, len(es))
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		ev := vistaEvento(e.Tipo, e.Detalhe)
		ev.ID = e.ID
		ev.Quando = s.quando(e.TS)
		if e.US != nil {
			ev.US = *e.US
		}
		evs = append(evs, ev)
	}
	d.Eventos = evs
	d.Total = total
	d.Pagina = pagina
	d.Paginas = paginas
	if pagina > 1 {
		qAnt := clonarQuery(qDiario)
		qAnt.Set("pagina", strconv.Itoa(pagina-1))
		d.Anterior = montarURLOnda(base0, qAnt)
	}
	if pagina < paginas {
		qProx := clonarQuery(qDiario)
		qProx.Set("pagina", strconv.Itoa(pagina+1))
		d.Proxima = montarURLOnda(base0, qProx)
	}
	s.pagina(w, http.StatusOK, "onda", d)
}

func (s *Servidor) erroDiario(err error) (int, string) {
	e := output.AsError(err)
	if e.Code == "banco_somente_leitura" || e.Code == "versao_do_banco" || e.Code == "banco_ocupado" || e.Code == "banco_indisponivel" {
		return http.StatusServiceUnavailable, "A Central está indisponível agora; tente carregar o diário novamente em instantes."
	}
	if s.Log != nil {
		s.Log("web: diario: %s", e.Code)
	}
	return http.StatusInternalServerError, "Não foi possível carregar o diário desta onda agora."
}

// camposDoDiario é a lista do que pode sair, por tipo de evento: só estes campos aparecem na
// página. Tipo fora da lista não mostra detalhe nenhum, e campo novo num tipo conhecido fica
// escondido até alguém conferir que ele é seguro e o incluir aqui. Ficam de fora, de propósito,
// pane_id, workspace_id, pane_origem e pane_liberado_de.
var camposDoDiario = map[string][]string{
	"coord.registrar":                {"projeto_padrao", "modelo", "esforco"},
	"projeto.tom":                    {"projeto", "indice"},
	"onda.criar":                     {"titulo", "nome", "autorizacao_ate", "ordem", "modelo", "esforco", "us", "depende_de", "movidas"},
	"onda.adicionar":                 {"us", "apos", "movidas"},
	"onda.pausar":                    {"motivo", "por"},
	"onda.retomar":                   {"automatica", "gatilho", "por"},
	"onda.encerrar":                  {},
	"inatividade.alerta":             {"patamar", "patamar_indice", "parada_desde", "motivo"},
	"inatividade.resolvida":          {"motivo", "gatilho", "patamar", "patamar_indice"},
	"inatividade.aviso_coord":        {"patamar", "patamar_indice", "chave"},
	"inatividade.aviso_coord_falhou": {"patamar", "patamar_indice", "chave", "motivo"},
	"us.classificacao":               {"ciclo", "versao", "onda_id", "complexidade", "fluxo", "origem", "escalada"},
	"us.status":                      {"de", "para", "status", "ciclo", "papel", "rodada", "modelo", "modelo_antes", "esforco", "modelo_executor", "esforco_executor", "modelo_revisor", "esforco_revisor", "forcado", "motivo"},
	"us.espera_tecnica":              {"espera_id", "origem", "origem_id", "ciclo", "revisao", "geracao", "acao", "autor", "motivo_antes", "proxima_acao_antes", "condicao_antes", "reavaliar_em_antes", "responsavel_antes", "responsavel", "motivo", "proxima_acao", "condicao", "reavaliar_em", "evidencia"},
	"us.espera":                      {"motivo", "motivo_antes", "limpou", "motivo_da_limpeza"},
	"us.revisao":                     {"ciclo", "rodada", "sha", "resultado", "modelo", "esforco", "familia", "achados", "causa_retorno", "observacao", "atualizada", "anterior"},
	"us.telemetria":                  {"ciclo", "rodada", "tipo", "chave", "origem_em", "observado_em", "papel", "modelo", "esforco", "familia", "sha", "referencia", "causa", "observacao"},
	"mr.add":                         {"url", "projeto_path", "iid", "iac"},
	"mr.rm":                          {"url"},
	"vigilancia.alerta":              {"ocorrencia", "ciclo", "motivo", "rodada", "papel", "idade_s", "acao", "evidencia", "estado_coordenador"},
	"vigilancia.resolvida":           {"ocorrencia", "ciclo", "motivo", "rodada", "papel", "idade_s", "acao", "evidencia", "estado_coordenador"},
	"mr.estado":                      {"url", "de", "para"},
	"mr.precondicao":                 {"url", "de", "para"},
	"spec.registrar":                 {"caminho", "mr_url", "mr_ligada", "substituiu", "anterior"},
	"pend.add":                       {"id", "tipo", "texto", "origem", "slug", "arquivo", "autor", "opcoes", "sha"},
	"pend.responder":                 {"id", "por", "por_nome", "usuario", "opcao", "texto", "titulo_opcao", "anterior"},
	"pend.resolver":                  {"id", "resposta"},
	"pend.arquivo_alterado":          {"id", "slug", "arquivo", "hash_registrado", "hash_atual"},
	"pend.arquivo_restaurado":        {"id", "slug", "arquivo"},
	"pend.avisada":                   {"id", "aviso", "coordenador"},
	"pend.aviso_falhou":              {"id", "aviso", "coordenador", "motivo"},
	"msg.enviar":                     {"id", "por", "por_nome", "texto"},
	"usuario.entrar":                 {"usuario", "nome"},
	"usuario.registrar":              {"usuario", "nome"},
	"sessao.abrir":                   {"usuario"},
	"sessao.encerrar":                {"usuario"},
	"token_maquina.gerar":            {"id", "usuario", "maquina"},
	"token_maquina.revogar":          {"id", "usuario", "maquina"},
	"maquina.registrar":              {"id", "usuario", "maquina"},
	"maquina.renomear":               {"id", "usuario", "de", "para"},
	"msg.avisada":                    {"id", "coordenador"},
	"msg.aviso_falhou":               {"id", "coordenador", "motivo"},
	"msg.responder":                  {"id", "por", "resposta"},
	"limpar.removido":                {"tipo", "alvo", "motivo"},
	"limpar.preservado":              {"tipo", "alvo", "motivo"},
	"limpar.falhou":                  {"tipo", "alvo", "motivo"},
	"limpar.recusada":                {"motivo"},
	"limpar.onda":                    {"acao", "motivo"},
	"onda.pane_nome":                 {"nome", "rotulo", "agente", "notas", "erros"},
	"central.importar":               {"usuario", "maquina", "importadas"},
	"recursos.gravar":                {"arquivo", "repos", "panes", "aprovados"},
	"recursos.reabrir":               {"geracao", "mrs_encerradas"},
	"reserva.criar":                  {"id", "maquina_id", "classe", "dono", "geracao", "worktree", "vence_em"},
	"reserva.renovar":                {"id", "dono", "geracao", "vence_em"},
	"reserva.liberar":                {"id", "dono", "geracao", "motivo"},
	"reserva.expirar":                {"id", "maquina_id", "classe", "dono", "geracao", "motivo"},
	"capacidade.definir":             {"maquina_id", "executor", "revisor", "build_pesado"},
	"ci.assinar":                     {"forja", "projeto", "mr_iid", "url", "assinante"},
	"us.despacho_validado":           {"reserva_id", "papel", "rodada", "modelo", "familia", "sha"},
	"us.despacho_conferido":          {"reserva_id", "papel", "rodada", "pane", "esperado_modelo", "observado_modelo", "divergencia"},
	"us.despacho_divergencia":        {"reserva_id", "papel", "rodada", "pane", "esperado_modelo", "observado_modelo", "divergencia", "motivo"},
	"us.retomada_solicitada":         {"ciclo", "rodada", "papel", "tentativa", "chave", "modo", "motivo", "reserva_id", "geracao", "pr_url", "sha", "max_tentativas", "status", "fim_testes_em"},
	"us.retomada_em_envio":           {"ciclo", "rodada", "papel", "tentativa", "chave", "modo", "motivo", "reserva_id", "geracao", "pr_url", "sha", "max_tentativas", "status"},
	"us.retomada_atualizada":         {"ciclo", "rodada", "papel", "tentativa", "chave", "modo", "motivo", "pr_url", "status", "impedimento"},
	"us.retomada_impedida":           {"ciclo", "rodada", "papel", "tentativa", "chave", "modo", "motivo", "pr_url", "status", "impedimento"},
	"revisao.variantes_validadas":    {"lote_id", "ciclo", "rodada", "quantidade"},
	"us.achado":                      {"ciclo", "rodada", "pr_url", "classe_causa", "severidade", "variante", "sha", "modelo", "regressao", "falso_aceite", "ocorrencias", "acao"},
	"us.pr_aprovada":                 {"ciclo", "rodada", "versao", "pr_url", "sha", "modelo"},
	"us.classe_escalada":             {"ciclo", "rodada", "pr_url", "classe_causa", "sequencia", "escalada_codigo", "natureza", "estagio", "ocorrencias", "acao"},
	"us.classe_decisao":              {"ciclo", "pr_url", "classe_causa", "sequencia", "escalada_codigo", "status", "pendencia_chave"},
	"us.classe_redesenho":            {"ciclo", "rodada", "pr_url", "lote_id", "classes"},
	"us.classe_escalada_tecnica":     {"ciclo", "rodada", "pr_url", "classe_causa", "escalada_codigo", "estagio", "modo", "classes", "responsavel", "proxima_acao"},
	"us.classe_impedimento":          {"ciclo", "rodada", "pr_url", "classe_causa", "escalada_codigo", "modo", "classes", "impedimento", "responsavel", "proxima_acao"},
	"us.classe_reconciliada":         {"op_id", "ciclo", "rodada", "pr_url", "motivo", "pendencias_encerradas"},
	"us.classe_legada_auditada":      {"ciclo", "pr_url", "escalada_codigo", "classificacao", "evidencia"},
	"pend.itens_responder":           {"id", "por", "itens", "faltantes"},
	"us.intervencao_sessao":          {"despacho_id", "pendencia_chave", "sessao_anterior", "sessao_vigente"},
	"onda.consumo_importado":         {"harness", "inseridos", "completados", "duplicados", "turnos_inseridos", "turnos_completados"},
	"despacho.iniciado":              {"id", "ciclo", "rodada", "papel", "tentativa", "reserva", "geracao", "escopo"},
	"despacho.etapa":                 {"id", "etapa", "estado", "motivo"},
	"despacho.falha_parcial":         {"id", "etapa", "estado", "motivo"},
	"despacho.envio_reivindicado":    {"id", "ciclo", "rodada", "papel"},
	"despacho.enviado":               {"id", "resultado", "estado", "motivo"},
	"despacho.reconciliado":          {"id", "resultado", "estado", "motivo"},
	"despacho.entrega_incerta":       {"id", "resultado", "estado", "motivo"},
	"transicao.iniciada":             {"id", "ciclo", "rodada", "origem", "veredito", "sha"},
	"transicao.concluida":            {"id", "estado", "motivo"},
	"transicao.bloqueada":            {"id", "estado", "motivo"},
	"worker.abrir":                   {"nome", "backend", "harness", "modelo", "esforco", "papel", "alias", "familia", "us", "rodada", "rotulo"},
	"worker.enviar":                  {"nome", "backend", "sinal", "duracao_ms"},
	"worker.fechar":                  {"nome", "backend", "estado", "duracao_ms"},
	"worker.renomear":                {"nome", "backend", "rotulo"},
}

const detalheOmitido = "detalhe omitido"

// idHerdr casa o id de pane (w…:p…) ou de tab (w…:t…) do Herdr, com o nome entre parênteses que
// vem junto no formato "id (nome)" e que o painel de limpeza escreve.
var idHerdr = regexp.MustCompile(`\bw[0-9A-Za-z_-]*:[pt][0-9A-Za-z_-]+(?:\s*\([^)]*\))?`)

// mascarar troca, em todo texto do valor (inclusive dentro de listas e objetos), o id de pane
// pelo marcador "[pane]".
func mascarar(v any) any {
	switch x := v.(type) {
	case string:
		return idHerdr.ReplaceAllString(x, "[pane]")
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if l := strings.ToLower(k); strings.Contains(l, "pane") || strings.Contains(l, "workspace") {
				continue
			}
			out[k] = mascarar(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = mascarar(e)
		}
		return out
	}
	return v
}

func corte(s string) (string, bool) {
	if len(s) <= detalheMaximo {
		return s, false
	}
	i := detalheMaximo
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i], true
}
