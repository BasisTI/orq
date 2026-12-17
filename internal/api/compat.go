package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Janela móvel de compatibilidade do protocolo da API (US #151):
// O servidor suporta a versão atual e pelo menos duas versões publicadas anteriores em main.
// Em main, o histórico publicado teve o salto v10 (43dabb8) -> v13 (3247ab2); v11 e v12 só
// existiram em commits intermediários do PR #78. Na v14, o piso é v10 (faixa contínua 10..14),
// cobrindo v10 e v13 já publicadas e as intermediárias v11/v12. Na v15, o piso sobe para v13
// (encerrando v10/v11/v12); na v16, sobe para v14 (encerrando v13).
const VersaoMinima = 10

var versoesPublicadasJanela = []int{10, 13, 14}

// Cabeçalhos informativos de compatibilidade e aviso antecipado enviados nas respostas HTTP.
const (
	CabecalhoAPIServidor  = "X-Orq-Api-Servidor"
	CabecalhoAPIMin       = "X-Orq-Api-Min"
	CabecalhoAPIAviso     = "X-Orq-Api-Aviso"
	CabecalhoAPIEncerraEm = "X-Orq-Api-Encerra-Em"
)

const ValorAvisoAtualizacao = "atualizacao_recomendada"

// AvisoAPI descreve o aviso antecipado recebido por um cliente dentro da janela de suporte, mas
// abaixo da versão atual do servidor.
type AvisoAPI struct {
	Servidor    string
	ClienteAPI  int
	ServidorAPI int
	MinimaAPI   int
	EncerraEm   int
}

// Mensagem formata o aviso conciso para stderr ou log do daemon.
func (a AvisoAPI) Mensagem() string {
	if a.EncerraEm > 0 {
		return fmt.Sprintf("aviso: este orq fala a API v%d e o servidor em %s fala a v%d (aceita v%d–v%d); a API v%d encerrará o suporte à v%d — rode `orq upgrade`",
			a.ClienteAPI, a.Servidor, a.ServidorAPI, a.MinimaAPI, a.ServidorAPI, a.EncerraEm, a.ClienteAPI)
	}
	return fmt.Sprintf("aviso: este orq fala a API v%d e o servidor em %s fala a v%d (aceita v%d–v%d) — rode `orq upgrade`",
		a.ClienteAPI, a.Servidor, a.ServidorAPI, a.MinimaAPI, a.ServidorAPI)
}

// VersoesSuportadas devolve todas as versões de protocolo aceitas por este servidor (faixa
// contínua de VersaoMinima até Versao).
func VersoesSuportadas() []int {
	return VersoesSuportadasFaixa(VersaoMinima, Versao)
}

// VersoesSuportadasFaixa devolve a faixa contínua [minima..atual].
func VersoesSuportadasFaixa(minima, atual int) []int {
	if minima <= 0 || atual < minima {
		return nil
	}
	out := make([]int, 0, atual-minima+1)
	for v := minima; v <= atual; v++ {
		out = append(out, v)
	}
	return out
}

// VersoesPublicadas devolve o histórico de versões publicadas em main cobertas pela janela atual.
func VersoesPublicadas() []int {
	out := make([]int, len(versoesPublicadasJanela))
	copy(out, versoesPublicadasJanela)
	return out
}

// PoliticaPadrao devolve a política de compatibilidade deste servidor para a Store.
func PoliticaPadrao() *central.PoliticaAPI {
	return &central.PoliticaAPI{
		Atual:     Versao,
		Minima:    VersaoMinima,
		EncerraEm: EncerraEm,
	}
}

// EncerraEm informa em qual versão futura do servidor o suporte à versaoCliente será encerrado.
// Retorna 0 se versaoCliente está em dia ou já está fora da janela.
func EncerraEm(versaoCliente int) int {
	return EncerraEmCom(Versao, VersaoMinima, versaoCliente, versoesPublicadasJanela)
}

// EncerraEmCom calcula a versão de encerramento para uma política parametrizada (usada em testes
// de viradas futuras v15/v16).
func EncerraEmCom(atual, minima, cliente int, publicadas []int) int {
	if cliente < minima || cliente >= atual {
		return 0
	}
	if len(publicadas) >= 2 {
		degrau := 0
		for i := 0; i < len(publicadas)-1; i++ {
			if cliente >= publicadas[i] {
				degrau = i
			}
		}
		return atual + degrau + 1
	}
	return cliente + (atual - minima) + 1
}

// versaoMinimaMetodo delimita métodos que exigem contrato de versão mais recente dentro da janela.
// Qualquer tentativa de um cliente anterior é recusada antes de qualquer efeito, preservando as
// demais operações suportadas pela versão dele.
var versaoMinimaMetodo = map[string]int{
	"SolicitarRetomada":            11,
	"AtualizarRetomada":            11,
	"ListarRetomadas":              11,
	"AprovarPR":                    11,
	"RegistrarAchadoRevisao":       11,
	"RegistrarDecisaoClasse":       11,
	"ConsultarRecorrencia":         11,
	"RegistrarIntervencaoDespacho": 12,
	"AbrirDecisaoReenvio":          13,
}

// ConferirMetodoNaVersao devolve erro acionável (antes de qualquer efeito) quando um cliente
// dentro da janela tenta chamar uma operação que só existe ou só é segura a partir de uma versão
// posterior.
func ConferirMetodoNaVersao(versaoCliente int, metodo string) *output.Error {
	minV, ok := versaoMinimaMetodo[metodo]
	if !ok || versaoCliente >= minV {
		return nil
	}
	return &output.Error{
		Code: "operacao_incompativel_versao",
		Cause: fmt.Sprintf("a operação %s exige a API v%d ou superior e este cliente fala a API v%d; as demais operações da API v%d seguem disponíveis",
			metodo, minV, versaoCliente, versaoCliente),
		Recovery: "atualize este orq com orq upgrade",
		Exit:     output.ExitConflict,
	}
}

// ComponenteDaRequisicao classifica o pedido HTTP como "daemon" (heartbeat ou canal de ações)
// ou "cli" (demais RPCs e autenticação), para isolar o diagnóstico na Central.
func ComponenteDaRequisicao(r *http.Request) string {
	if r.URL.Path == RotaAcoes || r.URL.Path == RotaRPC+"PulsarMaquina" {
		return central.ComponenteDaemon
	}
	return central.ComponenteCLI
}

// DiagnosticoRecusa classifica uma versão fora da janela para diagnóstico isolado na Central.
// Devolve (versaoCliente, situacao, true) somente quando a versão é um inteiro positivo fora da
// janela [VersaoMinima..Versao].
func DiagnosticoRecusa(r *http.Request) (versao int, situacao string, fora bool) {
	h := r.Header.Get(CabecalhoVersao)
	if h == "" {
		return 0, "", false
	}
	v, err := strconv.Atoi(h)
	if err != nil || v < 1 {
		return 0, "", false
	}
	switch {
	case v < VersaoMinima:
		return v, central.DiagnosticoClienteAntigo, true
	case v > Versao:
		return v, central.DiagnosticoServidorAntigo, true
	default:
		return 0, "", false
	}
}

// VersaoNegociada lê a versão de API do pedido quando ela está dentro da janela suportada.
func VersaoNegociada(r *http.Request) (int, bool) {
	h := r.Header.Get(CabecalhoVersao)
	if h == "" {
		return 0, false
	}
	v, err := strconv.Atoi(h)
	if err != nil || v < VersaoMinima || v > Versao {
		return 0, false
	}
	return v, true
}

// EscreverCabecalhosVersao inclui os cabeçalhos informativos de faixa e, quando o cliente está
// abaixo da versão atual do servidor, o aviso antecipado de fim de suporte.
func EscreverCabecalhosVersao(w http.ResponseWriter, versaoCliente int) {
	w.Header().Set(CabecalhoAPIServidor, strconv.Itoa(Versao))
	w.Header().Set(CabecalhoAPIMin, strconv.Itoa(VersaoMinima))
	if versaoCliente >= VersaoMinima && versaoCliente < Versao {
		w.Header().Set(CabecalhoAPIAviso, ValorAvisoAtualizacao)
		if encerra := EncerraEm(versaoCliente); encerra > 0 {
			w.Header().Set(CabecalhoAPIEncerraEm, strconv.Itoa(encerra))
		}
	}
}

func lerAvisoAPI(servidor string, h http.Header) (AvisoAPI, bool) {
	if h.Get(CabecalhoAPIAviso) != ValorAvisoAtualizacao {
		return AvisoAPI{}, false
	}
	srv, err1 := strconv.Atoi(h.Get(CabecalhoAPIServidor))
	minV, err2 := strconv.Atoi(h.Get(CabecalhoAPIMin))
	if err1 != nil || err2 != nil || srv <= 0 || minV <= 0 {
		return AvisoAPI{}, false
	}
	encerra, _ := strconv.Atoi(h.Get(CabecalhoAPIEncerraEm))
	return AvisoAPI{
		Servidor:    servidor,
		ClienteAPI:  Versao,
		ServidorAPI: srv,
		MinimaAPI:   minV,
		EncerraEm:   encerra,
	}, true
}
