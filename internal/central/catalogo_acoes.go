package central

import (
	"database/sql"
	"regexp"
	"strings"
	"unicode"
)

// Catálogo controlado das ações tipadas de decisão humana (US #145, R12: O2 e O7).
//
// Regra comum: uma escolha humana só produz efeito positivo (autorizar reenvio, resolver episódio)
// quando a opção escolhida traz uma ação do catálogo E o título exibido à pessoa é um dos títulos
// canônicos dessa mesma ação. Ação e título têm, assim, uma única origem. A Central nunca interpreta
// linguagem livre para conceder efeito: resposta em texto livre, opção fora do catálogo, título
// editado ("Autorizar somente o estudo da proposta") ou ação que não casa com o título são
// inconclusivos. Texto livre só pode retirar efeito (filtro conservador de negação ou dúvida na
// descrição), nunca concedê-lo. Para o veto vale o contrário: o inconclusivo bloqueia.
const (
	AcaoRetomarManual    = "retomar_manual"
	AcaoEncerrarRodada   = "encerrar_rodada"
	AcaoVetarReenvio     = "vetar_reenvio"
	AcaoRecusar          = "recusar"
	AcaoAdiar            = "adiar"
	AcaoAutorizarReenvio = "autorizar_reenvio"
	AcaoResolverEpisodio = "resolver_episodio"
)

// EfeitoAcao é o efeito que a Central aplica a uma ação do catálogo.
type EfeitoAcao string

// Efeitos distintos: adiar não veta nem autoriza; vetar bloqueia a rodada; autorizar libera
// uma nova tentativa; resolver encerra o episódio; retomar manualmente devolve o envio à pessoa.
const (
	EfeitoNenhum           EfeitoAcao = "nenhum"
	EfeitoVeto             EfeitoAcao = "veto"
	EfeitoAutorizaReenvio  EfeitoAcao = "autoriza_reenvio"
	EfeitoResolveEpisodio  EfeitoAcao = "resolve_episodio"
	EfeitoRetomadaManual   EfeitoAcao = "retomada_manual"
	EfeitoInconclusivo     EfeitoAcao = "inconclusivo"
	marcadorClasseCatalogo            = "{classe}"
)

// EntradaCatalogo associa uma ação tipada aos títulos canônicos que podem exibi-la.
type EntradaCatalogo struct {
	Acao    string     `json:"acao"`
	Efeito  EfeitoAcao `json:"efeito"`
	Titulos []string   `json:"titulos"`
}

// CatalogoAcoes é o catálogo controlado. Título novo entra aqui (e nos testes), nunca por
// interpretação do texto de uma pendência.
var CatalogoAcoes = []EntradaCatalogo{
	{Acao: AcaoRetomarManual, Efeito: EfeitoRetomadaManual, Titulos: []string{"Confirmar sessão e retomar manualmente"}},
	{Acao: AcaoEncerrarRodada, Efeito: EfeitoVeto, Titulos: []string{"Não retomar e encerrar a rodada"}},
	{Acao: AcaoVetarReenvio, Efeito: EfeitoVeto, Titulos: []string{"Vetar o reenvio da tentativa", "Não reenviar"}},
	{Acao: AcaoRecusar, Efeito: EfeitoVeto, Titulos: []string{"Recusar"}},
	{Acao: AcaoAdiar, Efeito: EfeitoNenhum, Titulos: []string{"Adiar a decisão"}},
	{Acao: AcaoAutorizarReenvio, Efeito: EfeitoAutorizaReenvio, Titulos: []string{"Autorizar novo envio", "Autorizar o reenvio da tentativa"}},
	{Acao: AcaoResolverEpisodio, Efeito: EfeitoResolveEpisodio, Titulos: []string{
		"Redesenhar a invariante da classe {classe} antes de nova rodada",
		"Aceitar limite documentado e isolar a variante residual",
		"Redesenhar agora",
		"Redesenhar a invariante",
		"Aceitar limite documentado",
	}},
}

var reEspacosCatalogo = regexp.MustCompile(`\s+`)

// normalizarTituloCatalogo compara títulos sem depender de caixa, espaços repetidos ou ponto final.
func normalizarTituloCatalogo(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = reEspacosCatalogo.ReplaceAllString(s, " ")
	s = strings.TrimRightFunc(s, func(r rune) bool { return r == '.' || r == '!' || unicode.IsSpace(r) })
	return s
}

func entradaCatalogo(acao string) (EntradaCatalogo, bool) {
	a := strings.ToLower(strings.TrimSpace(acao))
	for _, e := range CatalogoAcoes {
		if e.Acao == a {
			return e, true
		}
	}
	return EntradaCatalogo{}, false
}

// tituloCasaEntrada diz se o título exibido é um dos títulos canônicos da entrada. O marcador
// {classe} só casa com a classe exata (quando conhecida) ou com um slug de classe válido.
func tituloCasaEntrada(e EntradaCatalogo, titulo, classe string) bool {
	t := normalizarTituloCatalogo(titulo)
	if t == "" || strings.Contains(t, "?") {
		return false
	}
	for _, canon := range e.Titulos {
		c := normalizarTituloCatalogo(canon)
		if !strings.Contains(c, marcadorClasseCatalogo) {
			if t == c {
				return true
			}
			continue
		}
		partes := strings.SplitN(c, marcadorClasseCatalogo, 2)
		if !strings.HasPrefix(t, partes[0]) || !strings.HasSuffix(t, partes[1]) || len(t) <= len(partes[0])+len(partes[1]) {
			continue
		}
		meio := t[len(partes[0]) : len(t)-len(partes[1])]
		if classe != "" {
			if meio == strings.ToLower(strings.TrimSpace(classe)) {
				return true
			}
			continue
		}
		if _, err := normalizarClasseCausa(meio); err == nil {
			return true
		}
	}
	return false
}

// AcaoOpcao é a leitura de uma opção escolhida pelo catálogo.
type AcaoOpcao struct {
	Acao     string     // ação do catálogo (vazia quando inconclusiva)
	Efeito   EfeitoAcao // efeito aplicado pela Central
	Coerente bool       // ação e título têm origem comum no catálogo
	Tipada   bool       // a opção declarou a ação explicitamente
}

// classificarOpcao lê a opção pelo catálogo. Com ação declarada, exige que o título exibido seja um
// título canônico dela. Sem ação (registros anteriores à ação tipada), só reconhece título exato do
// catálogo — e o chamador decide se aceita esse reconhecimento (o veto aceita; efeito positivo não).
func classificarOpcao(o Opcao, classe string) AcaoOpcao {
	acao := strings.ToLower(strings.TrimSpace(o.Acao))
	if acao != "" {
		e, ok := entradaCatalogo(acao)
		if !ok || !tituloCasaEntrada(e, o.Titulo, classe) {
			return AcaoOpcao{Efeito: EfeitoInconclusivo, Tipada: true}
		}
		return AcaoOpcao{Acao: e.Acao, Efeito: e.Efeito, Coerente: true, Tipada: true}
	}
	for _, e := range CatalogoAcoes {
		if tituloCasaEntrada(e, o.Titulo, classe) {
			return AcaoOpcao{Acao: e.Acao, Efeito: e.Efeito, Coerente: true}
		}
	}
	return AcaoOpcao{Efeito: EfeitoInconclusivo}
}

// escolhaHumana devolve a opção escolhida na pendência (se a resposta foi uma opção do catálogo da
// pendência) e o texto livre (se a resposta foi texto).
func escolhaHumana(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString) (o Opcao, ehOpcao, opcaoExiste bool, textoLivre string) {
	if opcao.Valid {
		var opPtr *string
		if opcoesJSON.Valid {
			s := opcoesJSON.String
			opPtr = &s
		}
		if achada, ok := achar(decodificarOpcoes(opPtr), int(opcao.Int64)); ok {
			return achada, true, true, ""
		}
		return Opcao{}, true, false, ""
	}
	return Opcao{}, false, false, strings.TrimSpace(resposta.String)
}

// efeitoPositivoDaEscolha só concede o efeito pedido quando a escolha é uma opção tipada coerente com
// o catálogo e sem negação ou dúvida no título e na descrição exibidos.
func efeitoPositivoDaEscolha(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString, classe string, quer EfeitoAcao) bool {
	o, ehOpcao, existe, _ := escolhaHumana(resposta, opcao, opcoesJSON)
	if !ehOpcao || !existe {
		// Texto livre nunca concede efeito positivo (sem interpretação de linguagem livre).
		return false
	}
	a := classificarOpcao(o, classe)
	if !a.Coerente || !a.Tipada || a.Efeito != quer {
		return false
	}
	if strings.Contains(o.Titulo, "?") || strings.Contains(o.Descricao, "?") {
		return false
	}
	return !contemNegacaoOuIncerteza(o.Descricao)
}

// efeitoVetoDaEscolha aplica a leitura conservadora do veto: veto do catálogo veta; ação coerente que
// não é veto não veta; qualquer escolha inconclusiva (texto livre, opção fora do catálogo, ação que não
// casa com o título) também bloqueia o envio automático da rodada.
func efeitoVetoDaEscolha(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString) (veta bool, acao string) {
	o, ehOpcao, existe, livre := escolhaHumana(resposta, opcao, opcoesJSON)
	if !ehOpcao {
		return livre != "", ""
	}
	if !existe {
		return true, ""
	}
	a := classificarOpcao(o, "")
	if !a.Coerente {
		return true, ""
	}
	return a.Efeito == EfeitoVeto, a.Acao
}
