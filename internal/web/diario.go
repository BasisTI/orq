package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/hora"
)

// eventoVista é um evento do diário na página da onda (US #138): o título e o resumo em português,
// e o detalhe técnico (o tipo e o JSON) recolhido em "Ver dados brutos". Tudo o que aparece, no
// resumo e no bruto, sai do mesmo mapa já filtrado por camposDoDiario e mascarado: nem pane nem
// workspace do Herdr chegam aqui.
type eventoVista struct {
	ID               int64
	Quando, Tipo, US string
	// Titulo é o que aconteceu ("Status da US"); num tipo que esta versão não conhece, é o tipo.
	Titulo string
	// Frase é a linha principal do resumo; Partes, os dados curtos ao lado dela.
	Frase  string
	Partes []parteEvento
	// Link é a MR do evento, com a referência curta no lugar da URL.
	Link *linkEvento
	// Citacao é o texto longo (pendência, resposta, mensagem, motivo); CitacaoCortada diz que foi cortado.
	Citacao        string
	CitacaoCortada bool
	// Bruto é o JSON dos campos permitidos; Cortado diz que ele não coube. Omitido marca o tipo
	// desconhecido ou o detalhe ilegível: não há o que mostrar.
	Bruto   string
	Cortado bool
	Omitido bool
}

// parteEvento é um dado curto do resumo, com rótulo opcional ("modelo", "por").
type parteEvento struct {
	Rotulo, Texto string
}

type linkEvento struct {
	Rotulo, URL string
}

// titulosDoDiario dá o nome legível de cada tipo de evento. Todo tipo de camposDoDiario tem um
// (há teste): tipo novo entra nas duas tabelas.
var titulosDoDiario = map[string]string{
	"coord.registrar":                "Coordenador registrado",
	"projeto.tom":                    "Cor do projeto definida",
	"onda.criar":                     "Onda criada",
	"onda.adicionar":                 "US adicionadas à onda",
	"onda.pausar":                    "Onda pausada",
	"onda.retomar":                   "Onda retomada",
	"onda.encerrar":                  "Onda encerrada",
	"inatividade.alerta":             "Onda parada sem atualizações",
	"inatividade.resolvida":          "Alerta de onda parada resolvido",
	"inatividade.aviso_coord":        "Coordenador avisado de onda parada",
	"inatividade.aviso_coord_falhou": "Aviso de onda parada ao coordenador falhou",
	"us.classificacao":               "Classificação da US",
	"us.status":                      "Status da US",
	"us.espera_tecnica":              "Espera técnica",
	"us.espera":                      "Motivo da espera",
	"us.revisao":                     "Rodada de revisão",
	"us.telemetria":                  "Marco de telemetria",
	"mr.add":                         "MR adicionada",
	"mr.rm":                          "MR removida",
	"vigilancia.alerta":              "Acompanhamento interrompido",
	"vigilancia.resolvida":           "Alerta de acompanhamento resolvido",
	"mr.estado":                      "Estado da MR",
	"mr.precondicao":                 "Pré-condição da MR",
	"spec.registrar":                 "Spec registrada",
	"pend.add":                       "Pendência aberta",
	"pend.responder":                 "Pendência respondida",
	"pend.resolver":                  "Pendência resolvida",
	"pend.arquivo_alterado":          "Arquivo da pendência alterado",
	"pend.arquivo_restaurado":        "Arquivo da pendência restaurado",
	"pend.avisada":                   "Coordenador avisado da pendência",
	"pend.aviso_falhou":              "Aviso da pendência falhou",
	"msg.enviar":                     "Mensagem enviada",
	"msg.avisada":                    "Coordenador avisado da mensagem",
	"msg.aviso_falhou":               "Aviso da mensagem falhou",
	"msg.responder":                  "Mensagem respondida",
	"usuario.entrar":                 "Usuário entrou",
	"usuario.registrar":              "Usuário registrado",
	"sessao.abrir":                   "Sessão aberta",
	"sessao.encerrar":                "Sessão encerrada",
	"token_maquina.gerar":            "Token de máquina gerado",
	"token_maquina.revogar":          "Token de máquina revogado",
	"maquina.registrar":              "Máquina registrada",
	"maquina.renomear":               "Máquina renomeada",
	"limpar.removido":                "Limpeza: recurso removido",
	"limpar.preservado":              "Limpeza: recurso preservado",
	"limpar.falhou":                  "Limpeza: remoção falhou",
	"limpar.recusada":                "Limpeza recusada",
	"limpar.onda":                    "Limpeza da onda",
	"onda.pane_nome":                 "Nome da onda aplicado ao coordenador",
	"central.importar":               "Central importada",
	"recursos.gravar":                "Recursos da US gravados",
	"recursos.reabrir":               "Recursos da US reabertos",
	"reserva.criar":                  "Capacidade reservada",
	"reserva.renovar":                "Reserva renovada",
	"reserva.liberar":                "Reserva liberada",
	"reserva.expirar":                "Reserva expirada",
	"capacidade.definir":             "Capacidade da máquina definida",
	"ci.assinar":                     "Assinatura de CI registrada",
	"us.despacho_validado":           "Contrato de despacho validado",
	"us.despacho_conferido":          "Identidade e modelo conferidos",
	"us.despacho_divergencia":        "Divergência de identidade ou modelo",
	"us.retomada_solicitada":         "Retomada de sessão autorizada",
	"us.retomada_em_envio":           "Retomada de sessão assumida para envio",
	"us.retomada_atualizada":         "Retomada de sessão atualizada",
	"us.retomada_impedida":           "Retomada de sessão impedida",
	"revisao.variantes_validadas":    "Validação de variantes registrada",
	"us.achado":                      "Achado de revisão registrado",
	"us.pr_aprovada":                 "PR aprovada no SHA",
	"us.classe_escalada":             "Classe de defeitos escalada para decisão",
	"us.classe_decisao":              "Decisão de classe de defeitos atualizada",
	"us.classe_redesenho":            "Redesenho técnico de classes registrado",
	"us.classe_escalada_tecnica":     "Escalada técnica pós-redesenho registrada",
	"us.classe_impedimento":          "Impedimento técnico de recorrência registrado",
	"us.classe_reconciliada":         "Classes técnicas legadas reconciliadas",
	"us.classe_legada_auditada":      "Elegibilidade técnica de classe legada auditada",
	"pend.itens_responder":           "Itens de pendência consolidada respondidos",
	"us.intervencao_sessao":          "Sessão vigente da intervenção atualizada",
	"onda.consumo_importado":         "Consumo do coordenador importado",
	"despacho.iniciado":              "Despacho recuperável iniciado",
	"despacho.etapa":                 "Etapa de despacho atualizada",
	"despacho.falha_parcial":         "Falha parcial no despacho",
	"despacho.envio_reivindicado":    "Envio de despacho reivindicado",
	"despacho.enviado":               "Despacho enviado",
	"despacho.reconciliado":          "Entrega de despacho reconciliada",
	"despacho.entrega_incerta":       "Entrega de despacho incerta",
	"transicao.iniciada":             "Transição iniciada",
	"transicao.concluida":            "Transição concluída",
	"transicao.bloqueada":            "Transição bloqueada ou pendente",
	"worker.abrir":                   "Worker aberto",
	"worker.enviar":                  "Prompt enviado ao worker",
	"worker.fechar":                  "Worker encerrado",
	"worker.renomear":                "Worker renomeado",
}

// vistaEvento monta o evento legível a partir do tipo e do detalhe cru do diário.
func vistaEvento(tipo string, raw json.RawMessage) eventoVista {
	ev := eventoVista{Tipo: tipo, Titulo: tipo}
	m, ok := camposPermitidos(tipo, raw)
	if !ok {
		ev.Omitido = true
		return ev
	}
	ev.Titulo = titulosDoDiario[tipo]
	if ev.Titulo == "" {
		ev.Titulo = tipo
	}
	if len(m) > 0 {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(m); err != nil {
			ev.Omitido = true
			return ev
		}
		ev.Bruto, ev.Cortado = corte(strings.TrimSpace(b.String()))
	}
	d := detalheEvento{m: m, ev: &ev}
	d.resumir(tipo)
	return ev
}

// camposPermitidos devolve só os campos da lista do tipo, com os ids de pane do Herdr (e o nome
// entre parênteses que os acompanha) mascarados nos textos. ok é falso no tipo desconhecido e no
// detalhe que não é objeto.
func camposPermitidos(tipo string, raw json.RawMessage) (map[string]any, bool) {
	campos, ok := camposDoDiario[tipo]
	if !ok {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	// O alvo de um recurso do tipo pane é o próprio pane: não há o que mostrar dele.
	if t, _ := m["tipo"].(string); t == "pane" {
		delete(m, "alvo")
	}
	hora.Anterior(m)
	out := map[string]any{}
	for _, k := range campos {
		if v, ok := m[k]; ok {
			out[k] = mascarar(v)
		}
	}
	return out, true
}

// textoDetalhe escreve o detalhe do evento como JSON compacto, só com os campos da lista do
// tipo, mascarado e cortado: é o "dados brutos" da página. O escape do HTML é do template.
func textoDetalhe(tipo string, raw json.RawMessage) (string, bool) {
	ev := vistaEvento(tipo, raw)
	if ev.Omitido {
		return detalheOmitido, false
	}
	return ev.Bruto, ev.Cortado
}

// detalheEvento lê os campos já filtrados e escreve o resumo no evento.
type detalheEvento struct {
	m  map[string]any
	ev *eventoVista
}

// texto é o campo como texto: string não vazia, número ou booleano verdadeiro ("sim").
func (d detalheEvento) texto(k string) string {
	switch v := d.m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (d detalheEvento) verdade(k string) bool {
	b, _ := d.m[k].(bool)
	return b
}

func (d detalheEvento) lista(k string) []string {
	vs, _ := d.m[k].([]any)
	var out []string
	for _, v := range vs {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (d detalheEvento) parte(rotulo, texto string) {
	if texto != "" {
		d.ev.Partes = append(d.ev.Partes, parteEvento{rotulo, texto})
	}
}

// campo acrescenta a parte do campo k, se ele veio.
func (d detalheEvento) campo(rotulo, k string) { d.parte(rotulo, d.texto(k)) }

func (d detalheEvento) citar(texto string) {
	d.ev.Citacao, d.ev.CitacaoCortada = corte(texto)
}

// mr põe o link da MR do campo k, com a referência curta. URL que não é http(s) fica só no bruto.
func (d detalheEvento) mr(k string) {
	u := d.texto(k)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return
	}
	d.ev.Link = &linkEvento{Rotulo: refCurtaDaURL(u), URL: u}
}

// modelo junta modelo e esforço numa parte só ("claude-fable-5-2 · high").
func (d detalheEvento) modelo(rotulo, km, ke string) {
	mo, es := d.texto(km), d.texto(ke)
	switch {
	case mo != "" && es != "":
		d.parte(rotulo, mo+" · "+es)
	case mo != "":
		d.parte(rotulo, mo)
	case es != "":
		d.parte(rotulo, "esforço "+es)
	}
}

// quem é a pessoa do evento: o nome quando veio, se não o id, se não o canal ("chat", "web").
func (d detalheEvento) quem() string {
	for _, k := range []string{"por_nome", "por", "usuario"} {
		if s := d.texto(k); s != "" {
			return s
		}
	}
	return ""
}

func rotuloStatus(s string) string {
	if v, ok := statusUS[s]; ok {
		return v.Texto
	}
	return s
}

func rotuloEstadoMR(s string) string {
	if v, ok := selosEstadoMR[s]; ok {
		return v.Texto
	}
	return s
}

// dePara escreve a transição; sem origem conhecida, só o destino.
func dePara(de, para string) string {
	switch {
	case de != "" && para != "":
		return "De " + de + " para " + para
	case para != "":
		return "Agora " + para
	case de != "":
		return "Antes " + de
	}
	return ""
}

// refCurtaDaURL é a referência curta de uma MR a partir só da URL (`repo!32` no GitLab,
// `repo#29` no GitHub); o que não tem essa forma vira host e caminho, sem esquema nem consulta.
func refCurtaDaURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	n := len(seg)
	if n >= 4 && seg[n-2] == "merge_requests" && seg[n-3] == "-" {
		return seg[n-4] + "!" + seg[n-1]
	}
	if n >= 3 && seg[n-2] == "pull" {
		return seg[n-3] + "#" + seg[n-1]
	}
	return u.Host + u.Path
}

func (d detalheEvento) resumir(tipo string) {
	ev := d.ev
	switch tipo {
	case "revisao.variantes_validadas":
		ev.Frase = "Lote " + d.texto("lote_id") + " · " + d.texto("quantidade") + " variantes"

	case "us.classificacao":
		ev.Frase = d.texto("complexidade") + " / " + d.texto("fluxo")
		d.campo("ciclo", "ciclo")
		d.campo("versão", "versao")
	case "us.status":
		// Sem "para" o status não mudou: o evento é da troca de papel, rodada ou modelo.
		if para := d.texto("para"); para != "" {
			ev.Frase = dePara(rotuloStatus(d.texto("de")), rotuloStatus(para))
		} else if st := d.texto("status"); st != "" {
			ev.Frase = "Continua em " + rotuloStatus(st)
		}
		if p := d.texto("papel"); p != "" {
			if r, ok := papeis[p]; ok {
				p = r
			}
			d.parte("papel", p)
		}
		d.campo("rodada", "rodada")
		d.modelo("modelo", "modelo", "esforco")
		d.campo("modelo anterior", "modelo_antes")
		d.modelo("executor", "modelo_executor", "esforco_executor")
		d.modelo("revisor", "modelo_revisor", "esforco_revisor")
		if d.verdade("forcado") {
			d.parte("", "reaberta depois de pronta")
		}
		d.citar(d.texto("motivo"))
	case "us.espera_tecnica":
		d.campo("ação", "acao")
		d.campo("responsável", "responsavel")
		d.campo("próximo passo", "proxima_acao")
		d.campo("condição", "condicao")
		d.campo("prazo", "reavaliar_em")
	case "us.espera":
		if d.verdade("limpou") {
			ev.Frase = "Motivo removido"
			d.campo("era", "motivo_antes")
			d.campo("porque", "motivo_da_limpeza")
		} else {
			ev.Frase = "Motivo registrado"
			d.citar(d.texto("motivo"))
			d.campo("antes", "motivo_antes")
		}
	case "us.revisao":
		ev.Frase = d.texto("resultado")
		if d.verdade("atualizada") {
			ev.Frase += " (corrigida)"
		}
		d.campo("ciclo", "ciclo")
		d.campo("rodada", "rodada")
		d.modelo("revisor", "modelo", "esforco")
		d.campo("família", "familia")
		if sha := d.texto("sha"); sha != "" {
			d.parte("commit", shaCurto(sha))
		}
		if ach, ok := d.m["achados"].(map[string]any); ok {
			d.parte("achados", fmt.Sprintf("B:%v S:%v M:%v", ach["bloqueante"], ach["serio"], ach["menor"]))
		}
		d.campo("causa", "causa_retorno")
		d.citar(d.texto("observacao"))
	case "us.telemetria":
		ev.Frase = d.texto("tipo")
		d.campo("ciclo", "ciclo")
		d.campo("rodada", "rodada")
		d.campo("ref", "referencia")
		d.campo("causa", "causa")
		d.modelo("modelo", "modelo", "esforco")
		d.citar(d.texto("observacao"))
	case "mr.add":
		d.mr("url")
		if d.verdade("iac") {
			d.parte("", "IaC")
		}
	case "mr.rm":
		d.mr("url")
	case "vigilancia.alerta", "vigilancia.resolvida":
		ev.Frase = d.texto("motivo")
		d.campo("Ocorrência", "ocorrencia")
		d.campo("Evidência", "evidencia")
		d.campo("Coordenador", "estado_coordenador")
		d.campo("Idade (s)", "idade_s")
		d.campo("Ação", "acao")
	case "mr.estado":
		d.mr("url")
		ev.Frase = dePara(rotuloEstadoMR(d.texto("de")), rotuloEstadoMR(d.texto("para")))
	case "mr.precondicao":
		d.mr("url")
		if para := d.texto("para"); para != "" {
			ev.Frase = "Fica em Draft de propósito"
			d.citar(para)
		} else {
			ev.Frase = "Pré-condição removida"
			d.campo("era", "de")
		}
	case "spec.registrar":
		d.campo("pasta", "caminho")
		d.mr("mr_url")
		if d.verdade("substituiu") {
			d.parte("", "substituiu a spec anterior")
		}
	case "pend.add":
		d.campo("", "id")
		if t := d.texto("tipo"); t != "" {
			d.parte("tipo", rotuloTipo(t))
		}
		d.campo("autor", "autor")
		if n := d.texto("opcoes"); n != "" && n != "0" {
			d.parte("opções", n)
		}
		if sha := d.texto("sha"); sha != "" {
			d.parte("commit", shaCurto(sha))
		}
		d.citar(d.texto("texto"))
	case "pend.responder":
		d.campo("", "id")
		d.parte("por", d.quem())
		if op := d.texto("opcao"); op != "" {
			if t := d.texto("titulo_opcao"); t != "" {
				op += " · " + t
			}
			d.parte("opção", op)
		}
		if _, trocou := d.m["anterior"].(map[string]any); trocou {
			d.parte("", "trocou a resposta anterior")
		}
		d.citar(d.texto("texto"))
	case "pend.resolver":
		d.campo("", "id")
		d.citar(d.texto("resposta"))
	case "pend.arquivo_alterado", "pend.arquivo_restaurado":
		d.campo("", "id")
		d.campo("arquivo", "arquivo")
	case "pend.avisada", "msg.avisada":
		d.campo("", "id")
		d.campo("coordenador", "coordenador")
	case "pend.aviso_falhou", "msg.aviso_falhou":
		d.campo("", "id")
		d.campo("coordenador", "coordenador")
		d.citar(d.texto("motivo"))
	case "msg.enviar":
		d.parte("por", d.quem())
		d.citar(d.texto("texto"))
	case "msg.responder":
		d.parte("por", d.quem())
		d.citar(d.texto("resposta"))
	case "onda.criar":
		ev.Frase = d.texto("titulo")
		if ev.Frase == "" {
			ev.Frase = d.texto("nome")
		}
		d.campo("até", "autorizacao_ate")
		d.campo("ordem", "ordem")
		d.modelo("modelo", "modelo", "esforco")
		d.us("us")
		d.us("movidas")
	case "onda.adicionar":
		d.us("us")
		d.campo("depois de", "apos")
		d.us("movidas")
	case "onda.pausar":
		d.parte("por", d.quem())
		d.citar(d.texto("motivo"))
	case "onda.retomar":
		if d.verdade("automatica") {
			ev.Frase = "Retomada automática por atividade"
			d.campo("gatilho", "gatilho")
		} else {
			ev.Frase = "Retomada manual"
			d.parte("por", d.quem())
		}
	case "inatividade.alerta":
		ev.Frase = "Sem atualizações há " + d.texto("patamar")
		d.campo("patamar", "patamar")
	case "inatividade.resolvida":
		d.campo("motivo", "motivo")
		d.campo("gatilho", "gatilho")
		d.campo("patamar", "patamar")
	case "inatividade.aviso_coord":
		ev.Frase = "Prompt de destravamento enviado ao coordenador"
		d.campo("patamar", "patamar")
	case "inatividade.aviso_coord_falhou":
		ev.Frase = "Não foi possível avisar o coordenador"
		d.campo("patamar", "patamar")
		d.citar(d.texto("motivo"))
	case "limpar.removido", "limpar.preservado", "limpar.falhou":
		d.parte("", strings.ReplaceAll(d.texto("tipo"), "_", " "))
		d.campo("", "alvo")
		d.citar(d.texto("motivo"))
	case "limpar.recusada":
		d.citar(d.texto("motivo"))
	case "limpar.onda":
		d.campo("", "acao")
		d.citar(d.texto("motivo"))
	case "onda.pane_nome":
		d.campo("", "nome")
	case "coord.registrar":
		d.campo("projeto padrão", "projeto_padrao")
		d.modelo("modelo", "modelo", "esforco")
	case "projeto.tom":
		d.campo("", "projeto")
	case "maquina.renomear":
		ev.Frase = dePara(d.texto("de"), d.texto("para"))
	case "maquina.registrar", "token_maquina.gerar", "token_maquina.revogar":
		d.campo("", "maquina")
		d.campo("usuário", "usuario")
	case "usuario.entrar", "usuario.registrar", "sessao.abrir", "sessao.encerrar":
		if n := d.texto("nome"); n != "" {
			d.parte("", n)
		} else {
			d.campo("", "usuario")
		}
	case "central.importar":
		d.campo("máquina", "maquina")
		d.campo("usuário", "usuario")
	case "recursos.reabrir":
		d.campo("geração", "geracao")
	case "reserva.criar":
		d.campo("classe", "classe")
		d.campo("dono", "dono")
		d.campo("geração", "geracao")
		d.campo("worktree", "worktree")
	case "reserva.renovar":
		d.campo("dono", "dono")
		d.campo("geração", "geracao")
	case "reserva.liberar", "reserva.expirar":
		d.campo("classe", "classe")
		d.campo("dono", "dono")
		d.campo("geração", "geracao")
		d.citar(d.texto("motivo"))
	case "capacidade.definir":
		d.campo("executor", "executor")
		d.campo("revisor", "revisor")
		d.campo("build pesado", "build_pesado")
	case "onda.consumo_importado":
		d.campo("harness", "harness")
		d.campo("inseridos", "inseridos")
		d.campo("completados", "completados")
		d.campo("duplicados", "duplicados")
	}
}

// us escreve a lista de US do campo k: as primeiras por extenso e o resto contado.
func (d detalheEvento) us(k string) {
	const mostra = 6
	l := d.lista(k)
	if len(l) == 0 {
		return
	}
	rotulo := "US"
	if k == "movidas" {
		rotulo = "vieram de outra onda"
	}
	texto := strings.Join(l[:min(len(l), mostra)], ", ")
	if len(l) > mostra {
		texto += fmt.Sprintf(" e mais %d", len(l)-mostra)
	}
	d.parte(rotulo, texto)
}
