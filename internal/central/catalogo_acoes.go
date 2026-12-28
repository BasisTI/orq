package central

import (
	"database/sql"
	"regexp"
	"strings"
	"unicode"
)

// A Central fornece as opções completas. A descrição não é linguagem livre
// quando uma resposta pode autorizar uma transição.
const (
	AcaoRetomarManual    = "retomar_manual"
	AcaoEncerrarRodada   = "encerrar_rodada"
	AcaoVetarReenvio     = "vetar_reenvio"
	AcaoRecusar          = "recusar"
	AcaoAdiar            = "adiar"
	AcaoAutorizarReenvio = "autorizar_reenvio"
	AcaoResolverEpisodio = "resolver_episodio"
	AcaoDecisaoNegocio   = "decisao_negocio"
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
	if acao == AcaoDecisaoNegocio {
		t := normalizarTituloCatalogo(o.Titulo)
		if t == "" || strings.Contains(t, "?") || strings.Contains(o.Descricao, "?") {
			return AcaoOpcao{Efeito: EfeitoInconclusivo, Tipada: true}
		}
		return AcaoOpcao{Acao: AcaoDecisaoNegocio, Efeito: EfeitoResolveEpisodio, Coerente: true, Tipada: true}
	}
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

// A primeira formulação de cada ação é a exibida nas decisões novas.
// Títulos alternativos do catálogo servem para decisões já registradas.
func opcaoCatalogo(id int, acao string, indice int, classe, descricao string) Opcao {
	entrada, _ := entradaCatalogo(acao)
	titulo := strings.ReplaceAll(entrada.Titulos[indice], marcadorClasseCatalogo, classe)
	return Opcao{ID: id, Acao: acao, Titulo: titulo, Descricao: descricao}
}

func opcoesReenvio() []Opcao {
	return []Opcao{
		opcaoCatalogo(1, AcaoAutorizarReenvio, 0, "", "Reenviar agora."),
		opcaoCatalogo(2, AcaoVetarReenvio, 0, "", "Impedir novo envio para esta tentativa."),
		opcaoCatalogo(3, AcaoAdiar, 0, "", "Manter a tentativa em espera para decidir depois."),
	}
}

func opcoesEpisodio(classe string) []Opcao {
	redesenhar := opcaoCatalogo(1, AcaoResolverEpisodio, 0, classe, "Unifica a fonte de verdade da classe.")
	redesenhar.Recomendada = true
	return []Opcao{
		redesenhar,
		opcaoCatalogo(2, AcaoResolverEpisodio, 1, classe, "Encerrar o episódio e registrar o limite e a variante residual."),
	}
}

// Só aceita pares completos gerados pelo catálogo. Os formatos curtos antigos
// sem descrição e o par literal de redesenho continuam reconhecíveis.
func efeitoPositivoDaEscolha(resposta sql.NullString, opcao sql.NullInt64, opcoesJSON sql.NullString, classe string, quer EfeitoAcao) bool {
	o, ehOpcao, existe, _ := escolhaHumana(resposta, opcao, opcoesJSON)
	if !ehOpcao || !existe {
		return false
	}
	a := classificarOpcao(o, classe)
	if !a.Coerente || !a.Tipada || a.Efeito != quer {
		return false
	}
	// Opção explícita de decisão de negócio aceita título e descrição legíveis em linguagem de
	// negócio sem obrigar o enum rígido do catálogo de recorrência (nunca autoriza reenvio).
	if a.Acao == AcaoDecisaoNegocio && quer == EfeitoResolveEpisodio {
		return true
	}
	if o.Descricao == "" {
		return true
	}
	if quer == EfeitoResolveEpisodio && o.Titulo == "Redesenhar agora" && o.Descricao == "Redesenhar agora." {
		return true
	}
	opcoes := opcoesEpisodio(classe)
	if quer == EfeitoAutorizaReenvio {
		opcoes = opcoesReenvio()
	}
	for _, padrao := range opcoes {
		if padrao.Acao == o.Acao && padrao.Titulo == o.Titulo && padrao.Descricao == o.Descricao {
			return true
		}
	}
	return false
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
	// decisao_negocio é texto livre de negócio: nunca desarma o veto conservador de intervenção.
	if !a.Coerente || a.Acao == AcaoDecisaoNegocio {
		return true, ""
	}
	return a.Efeito == EfeitoVeto, a.Acao
}
