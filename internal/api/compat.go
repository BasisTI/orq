package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// Janela móvel de compatibilidade do protocolo da API (US #151):
// O servidor suporta a versão atual e pelo menos duas versões publicadas anteriores em main.
// Em main, o histórico publicado teve o salto v10 (43dabb8) -> v13 (3247ab2); v11 e v12 só
// existiram em commits intermediários do PR #78. Na v14, o piso é v10 (faixa contínua 10..14),
// cobrindo v10 e v13 já publicadas e as intermediárias v11/v12. Na v15, o piso sobe para v13
// (encerrando v10/v11/v12); na v16, sobe para v14 (encerrando v13).
// Na v18, o piso era v16 (faixa 16..18), encerrando v15; na v19, sobe para v17 (faixa
// contínua 17..19), encerrando v16 e cobrindo as versões publicadas 17, 18 e 19.
// A v31 mantém o piso da v20 e aceita a faixa contínua 18..31.
const VersaoMinima = 18

var versoesPublicadasJanela = []int{18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}

// Cabeçalhos informativos de compatibilidade e aviso antecipado enviados nas respostas HTTP,
// além do cabeçalho opcional X-Orq-Componente enviado por clientes v14+ ("daemon" ou "cli").
const (
	CabecalhoComponente   = "X-Orq-Componente"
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
	"RegistrarClassificacao":                central.APIClassificacao,
	"SolicitarRetomada":                     11,
	"AtualizarRetomada":                     11,
	"ListarRetomadas":                       11,
	"AprovarPR":                             11,
	"RegistrarAchadoRevisao":                11,
	"RegistrarDecisaoClasse":                11,
	"ConsultarValidacaoVariantes":           central.APIVariantes,
	"RegistrarValidacaoVariantes":           central.APIVariantes,
	"ConsultarRecorrencia":                  11,
	"RegistrarIntervencaoDespacho":          12,
	"AbrirDecisaoReenvio":                   13,
	"RegistrarConsumo":                      15,
	"ConsultarConsumo":                      15,
	"ResponderItensPendencia":               16,
	"MarcarAvisadas":                        16,
	"ReservarAvisos":                        16,
	"ConfirmarEntregaAvisos":                16,
	"ConsumirAviso":                         16,
	"ListarAvisosEntrega":                   16,
	"RegistrarRedesenhoTecnico":             16,
	"RegistrarEsperaTecnica":                22,
	"AtualizarEsperaTecnica":                22,
	"ResolverEsperaTecnica":                 22,
	"ConsultarEsperasTecnicas":              22,
	"VerificarEsperasTecnicas":              22,
	"AtualizarStatusComEsperaTecnica":       22,
	"RegistrarEscaladaComReavaliacao":       22,
	"RegistrarEscaladaTecnica":              16,
	"ReconciliarClassesTecnicas":            16,
	"AuditarLegadaTecnica":                  16,
	"ConsultarContexto":                     17,
	"PlanejarDespacho":                      18,
	"IniciarDespachoExecucao":               18,
	"ReivindicarEfeitoDespacho":             18,
	"ConcluirEfeitoDespacho":                18,
	"VincularDestinoDespacho":               18,
	"AtualizarDespachoExecucao":             18,
	"ReivindicarEnvioDespacho":              18,
	"ConfirmarEnvioDespacho":                18,
	"AbrirDecisaoReenvioDespacho":           18,
	"ConsultarDespachoExecucao":             18,
	"PlanejarTransicao":                     18,
	"IniciarTransicao":                      18,
	"AtualizarTransicao":                    18,
	"ConsultarTransicaoExecucao":            18,
	"AvaliarVigilancia":                     20,
	"ConsultarVigilancia":                   20,
	"RegistrarEntregaVencida":               20,
	"RegistrarObservacaoAcompanhamento":     19,
	"SalvarEstadoObservacaoAcompanhamento":  19,
	"ListarEstadosObservacaoAcompanhamento": 19,
	"VerificarReservasAcompanhamento":       19,
	"ListarOndasAcompanhamento":             21,
	"ReconciliarEntregasOnda":               21,
	"ConsultarAcompanhamento":               19,
	"ConfirmarCursorAcompanhamento":         19,
	"RegistrarMetricaAcompanhamento":        19,
	"ConsultarMetricasAcompanhamento":       19,
	"ConsultarVinculoInstancia":             central.VersaoAPIDesktop,
	"ReservarAvisosCI":                      central.VersaoAPIDesktop,
	"ConfirmarEntregaAvisoCI":               central.VersaoAPIDesktop,
	"CapacidadesDespacho":                   central.VersaoAPIConfirmacaoAtomica,
	"AvisosIncertosParaReconciliar":         central.VersaoAPIDesktop,
	"AvisosCIIncertosParaReconciliar":       central.VersaoAPIDesktop,
	"RegistrarWorker":                       central.VersaoAPIWorker,
	"AtualizarWorker":                       central.VersaoAPIWorker,
	"ConsultarWorkerAtivo":                  central.VersaoAPIWorker,
	"ListarWorkersAtivos":                   central.VersaoAPIWorker,
	"PausarOnda":                            central.VersaoAPIInatividade,
	"RetomarOnda":                           central.VersaoAPIInatividade,
	"AvaliarInatividade":                    central.VersaoAPIInatividade,
	"AvisosInatividadePendentes":            central.VersaoAPIInatividade,
	"ConfirmarAvisoInatividade":             central.VersaoAPIInatividade,
	"RegistrarFalhaAvisoInatividade":        central.VersaoAPIInatividade,
	"RegistrarEnvioWorker":                  central.VersaoAPIObservabilidade,
	"ReportarTelemetriaDaemon":              central.VersaoAPIObservabilidade,
	"ConsultarEstatisticasConsolidadas":     central.VersaoAPIObservabilidade,
}

// versaoMinimaRota delimita rotas HTTP dedicadas (fora de /rpc/) que exigem versão mínima
// específica dentro da janela móvel, impedindo acesso ou mutação na autenticação por clientes
// antigos compatíveis na janela (Sério 3, US #149).
var versaoMinimaRota = map[string]int{
	RotaAcompanhamento: 19,
}

// ConferirRotaNaVersao valida se a rota HTTP dedicada está disponível para versaoCliente.
func ConferirRotaNaVersao(versaoCliente int, rota string) *output.Error {
	minV, ok := versaoMinimaRota[rota]
	if !ok || versaoCliente >= minV {
		return nil
	}
	return &output.Error{
		Code: "operacao_incompativel_versao",
		Cause: fmt.Sprintf("a rota %s exige a API v%d ou superior e este cliente fala a API v%d; as demais operações da API v%d seguem disponíveis",
			rota, minV, versaoCliente, versaoCliente),
		Recovery: "atualize este orq com orq upgrade",
		Exit:     output.ExitConflict,
	}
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

// OrigemRequisicao separa a origem declarada (X-Orq-Componente em clientes v14+) da evidência
// observável em clientes legados e do impacto permitido sobre a disponibilidade do daemon (R4).
type OrigemRequisicao struct {
	Componente           string
	Declarada            bool
	AfetaDisponibilidade bool
}

// PodeRegistrarRecusa informa se uma recusa desta origem pode atualizar maquina_api_diagnostico.
// Recusas de CLI nunca afetam disponibilidade e sempre registram diagnóstico da CLI; recusas de
// daemon só gravam diagnóstico (e derrubam disponibilidade) quando vêm de origem declarada ou de
// sinal inequívoco de ciclo de vida do daemon (PulsarMaquina, /daemon/acoes ou ConferirEscrita v<10).
func (o OrigemRequisicao) PodeRegistrarRecusa() bool {
	if o.Componente == central.ComponenteCLI {
		return true
	}
	return o.Componente == central.ComponenteDaemon && o.AfetaDisponibilidade
}

// metodosDaemonExclusivos lista exclusivamente os RPCs inalcançáveis direta ou indiretamente por
// qualquer comando CLI em clientes legados (sem X-Orq-Componente). Métodos alcançados por rotinas
// compartilhadas como PublicarTokens (LerSessaoHerdr, TokensPublicados, MarcarToken, DesmarcarToken),
// Enriquecedor, NomePane, Limpador, Importador, `central abrir` e `despacho validar` (v10+) ficam
// fora de ambas as listas e são tratados como indeterminados ("").
var metodosDaemonExclusivos = map[string]bool{
	"AvaliarVigilancia":                     true,
	"RegistrarEntregaVencida":               true,
	"PulsarMaquina":                         true,
	"AvisosPendentes":                       true,
	"AvisosIncertosParaReconciliar":         true,
	"MarcarAvisada":                         true,
	"MarcarAvisadas":                        true,
	"ReservarAvisos":                        true,
	"ConfirmarEntregaAvisos":                true,
	"RegistrarFalhaAviso":                   true,
	"MensagensParaAvisar":                   true,
	"MarcarMensagemAvisada":                 true,
	"RegistrarFalhaAvisoMensagem":           true,
	"SpecsParaConferir":                     true,
	"GravarConferenciaSpec":                 true,
	"RegistrarObservacaoAcompanhamento":     true,
	"SalvarEstadoObservacaoAcompanhamento":  true,
	"ListarEstadosObservacaoAcompanhamento": true,
	"SpecsParaLer":                          true,
	"GravarVersaoSpec":                      true,
	"MarcarLeituraSpec":                     true,
	"GravarErroLeituraSpec":                 true,
	"EncerrarOndaSePronta":                  true,
	"AvisosCIPendentes":                     true,
	"AvisosCIIncertosParaReconciliar":       true,
	"ReservarAvisosCI":                      true,
	"ConfirmarEntregaAvisoCI":               true,
	"MarcarAvisoCIEntregue":                 true,
	"RegistrarFalhaAvisoCI":                 true,
	"RegistrarObservacaoCI":                 true,
	"RegistrarSinalCI":                      true,
	"RegistrarChecksCI":                     true,
	"ListarChecksCI":                        true,
	"AvaliarInatividade":                    true,
	"AvisosInatividadePendentes":            true,
	"ConfirmarAvisoInatividade":             true,
	"RegistrarFalhaAvisoInatividade":        true,
	"ReportarTelemetriaDaemon":              true,
}

// metodosCLIExclusivos lista exclusivamente os RPCs chamados apenas pela CLI em clientes legados
// (sem X-Orq-Componente). Qualquer método fora destas duas listas (compartilhado ou desconhecido)
// retorna "" (indeterminado).
var metodosCLIExclusivos = map[string]bool{
	"RegistrarClassificacao":            true,
	"ConsultarVigilancia":               true,
	"RegistrarCoord":                    true,
	"ConsultarContexto":                 true,
	"ResolverCoord":                     true,
	"CriarOnda":                         true,
	"AdicionarUS":                       true,
	"VerOnda":                           true,
	"OndaAberta":                        true,
	"ListarOndas":                       true,
	"EncerrarOnda":                      true,
	"PausarOnda":                        true,
	"RetomarOnda":                       true,
	"ConferirOperacao":                  true,
	"ProximaUS":                         true,
	"AtualizarStatus":                   true,
	"DefinirEspera":                     true,
	"RegistrarRevisao":                  true,
	"RegistrarTelemetria":               true,
	"ConsultarMetricas":                 true,
	"RegistrarConsumo":                  true,
	"ConsultarConsumo":                  true,
	"AdicionarMR":                       true,
	"RemoverMR":                         true,
	"DefinirPrecondicaoMR":              true,
	"AbrirPendencia":                    true,
	"AbrirValidacao":                    true,
	"ResponderPendencia":                true,
	"ResolverPendencia":                 true,
	"ListarPendencias":                  true,
	"VerPendencia":                      true,
	"HistoricoRespostas":                true,
	"VerMensagem":                       true,
	"ListarMensagens":                   true,
	"ResponderMensagem":                 true,
	"RegistrarSpec":                     true,
	"LerSpec":                           true,
	"GerarLink":                         true,
	"ListarLinks":                       true,
	"RevogarLink":                       true,
	"ReferenciaPane":                    true,
	"ListarMaquinas":                    true,
	"RenomearMaquina":                   true,
	"ReservarCapacidade":                true,
	"RenovarReserva":                    true,
	"LiberarReserva":                    true,
	"ListarReservas":                    true,
	"CapacidadeMaquina":                 true,
	"DefinirCapacidadeMaquina":          true,
	"RegistrarDespacho":                 true,
	"RegistrarConferenciaDespacho":      true,
	"PlanejarDespacho":                  true,
	"IniciarDespachoExecucao":           true,
	"ReivindicarEfeitoDespacho":         true,
	"ConcluirEfeitoDespacho":            true,
	"VincularDestinoDespacho":           true,
	"AtualizarDespachoExecucao":         true,
	"ReivindicarEnvioDespacho":          true,
	"ConfirmarEnvioDespacho":            true,
	"AbrirDecisaoReenvioDespacho":       true,
	"ConsultarDespachoExecucao":         true,
	"PlanejarTransicao":                 true,
	"IniciarTransicao":                  true,
	"AtualizarTransicao":                true,
	"ConsultarTransicaoExecucao":        true,
	"SolicitarRetomada":                 true,
	"AtualizarRetomada":                 true,
	"ListarRetomadas":                   true,
	"AbrirDecisaoReenvio":               true,
	"RegistrarIntervencaoDespacho":      true,
	"AprovarPR":                         true,
	"RegistrarAchadoRevisao":            true,
	"RegistrarDecisaoClasse":            true,
	"ConsultarValidacaoVariantes":       true,
	"RegistrarValidacaoVariantes":       true,
	"ConsultarRecorrencia":              true,
	"AssinarCI":                         true,
	"CancelarAssinaturaCI":              true,
	"ConsultarMetricasCI":               true,
	"ConsultarEstatisticasConsolidadas": true,
	"RegistrarEnvioWorker":              true,
	"Diario":                            true,
}

// ClassificarOrigem classifica o pedido HTTP separando origem declarada (X-Orq-Componente),
// evidência observável em clientes legados e permissão de impacto sobre a disponibilidade do daemon.
func ClassificarOrigem(r *http.Request) OrigemRequisicao {
	switch strings.TrimSpace(r.Header.Get(CabecalhoComponente)) {
	case central.ComponenteDaemon:
		return OrigemRequisicao{Componente: central.ComponenteDaemon, Declarada: true, AfetaDisponibilidade: true}
	case central.ComponenteCLI:
		return OrigemRequisicao{Componente: central.ComponenteCLI, Declarada: true}
	}
	if r.URL.Path == RotaAcoes {
		return OrigemRequisicao{Componente: central.ComponenteDaemon, AfetaDisponibilidade: true}
	}
	if metodo, ok := strings.CutPrefix(r.URL.Path, RotaRPC); ok {
		if metodo == "PulsarMaquina" {
			return OrigemRequisicao{Componente: central.ComponenteDaemon, AfetaDisponibilidade: true}
		}
		// ConferirEscrita era exclusivo da partida do daemon até a v9; a partir da v10 (US #144)
		// também é usado por `orq despacho validar --conferir-central`, tornando-se compartilhado.
		if metodo == "ConferirEscrita" {
			if v, err := strconv.Atoi(r.Header.Get(CabecalhoVersao)); err == nil && v > 0 && v < 10 {
				return OrigemRequisicao{Componente: central.ComponenteDaemon, AfetaDisponibilidade: true}
			}
			return OrigemRequisicao{}
		}
		if metodosDaemonExclusivos[metodo] {
			return OrigemRequisicao{Componente: central.ComponenteDaemon}
		}
		if metodosCLIExclusivos[metodo] {
			return OrigemRequisicao{Componente: central.ComponenteCLI}
		}
	}
	return OrigemRequisicao{}
}

// ComponenteDaRequisicao devolve o componente classificado ("daemon", "cli" ou "").
func ComponenteDaRequisicao(r *http.Request) string {
	return ClassificarOrigem(r).Componente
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
