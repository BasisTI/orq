// Package api é a API do orq servidor: o contrato que a CLI, o daemon e o TUI usam, o cliente
// HTTP dele e o lado do servidor. É um RPC em JSON sobre a Central: cada método da interface vira
// POST /api/v1/rpc/<Método>, com os argumentos na ordem, e as regras continuam na store, no
// servidor. O canal do daemon (POST /api/v1/daemon/acoes) é uma espera longa, aberta pela máquina.
package api

import (
	"context"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// VarServidor é a variável de ambiente com o endereço do orq servidor.
const VarServidor = "ORQ_SERVIDOR_URL"

// Versao é a versão da API. Suba quando um método mudar de assinatura ou de sentido, inclusive
// quando um tipo que cruza a API ganhar campo: o servidor aceita a janela móvel [VersaoMinima..Versao]
// (versão atual e pelo menos duas versões publicadas anteriores em main) e recusa fora dela.
// (v7 reservada à 2B / orq #87; v8 inclui reservas 2C / orq #142; v9 inclui observação e aviso de CI 2D / orq #143; v10 inclui métricas integradas 2E com espera de CI, P50/P90 e lacunas / orq #144; v11 inclui retomada idempotente, classes de causa por PR/achado e métricas de recorrência / orq #145; v12 inclui a intervenção só de consulta e a vigência do despacho na intervenção / orq #145 R12; v13 vincula a decisão à tentativa e fornece as opções do episódio; v14 introduz janela móvel de compatibilidade, aviso antecipado e diagnóstico por componente / orq #151; v15 inclui telemetria sanitizada e consulta de consumo de ferramentas do coordenador / orq #146; v16 inclui recorrências técnicas com redesenho/escalada/impedimento, pendências consolidadas com respostas por item, reconciliação seletiva e controle durável de avisos / orq #158; v17 inclui contexto compacto da onda/US e rotas exclusivas somente leitura do pré-voo / orq #147; v18 inclui automação recuperável de despacho e transições entre implementação e revisão / orq #148.)
// v19 inclui acompanhamento por eventos (#149) e v20 inclui vigilância (#167).
// A v21 descobre ondas e reconcilia entregas (#168).
// A v22 inclui a condução de esperas técnicas (#169).
// A v23 inclui a classificação do pré-voo por US, ciclo e dono (#170).
// A v24 inclui a procedência de observações e os tempos por onda (#171).
// A v25 inclui a matriz de validação por variante (#172).
// A v26 introduz escalada automática trocar_executor na 3ª recorrência técnica (#186).
// A v27 inclui suporte ao Herdr Desktop (herdr-core/hc), domínio canônico de sessão, vínculo imutável de instância e entrega segura (#159) e confirmação atômica de despacho com CapacidadesDespacho (#180).
// A v28 inclui modelo e esforço em PedidoRenovacao para persistir a identidade da US em orq reserva renovar --status (#160).
// A v29 inclui registro, consulta e observabilidade dos workers gerenciados por `orq worker *` (#192).
// A v30 inclui pausa explícita de onda e detecção/aviso autoritativo de onda parada (#194).
// A v31 inclui observabilidade operacional (telemetria de envios de worker, telemetria do daemon e estatísticas consolidadas) (#195).
const Versao = 31

// Rotas e cabeçalho da API.
const (
	RotaRPC                   = "/api/v1/rpc/"
	RotaAcoes                 = "/api/v1/daemon/acoes"
	RotaAcompanhamento        = "/api/v1/acompanhamento/eventos"
	RotaVersao                = "/api/v1/versao"
	RotaPreflightVersao       = "/api/v1/preflight/versao"
	RotaPreflightRPC          = "/api/v1/preflight/rpc/"
	CabecalhoVersao           = "X-Orq-Api"
	CabecalhoPreflightLeitura = "X-Orq-Preflight-Leitura"
)

// LimiteCorpo é o maior pedido aceito: uma spec inteira (central.LimiteSpec) escapada em JSON.
const LimiteCorpo = 64 << 20

// EsperaMaxima é a espera mais longa de um pedido de ações; fica abaixo do prazo de escrita do
// servidor.
const EsperaMaxima = 20 * time.Second

// Central é o que a CLI, o daemon e o TUI pedem à Central. O *central.Store a implementa (o
// servidor e os testes das regras) e o *Cliente a implementa pela rede.
type Central interface {
	RegistrarEscaladaComReavaliacao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.EscaladaTecnica, condicao string, prazo *time.Time) ([]central.RevisaoClasseDecisao, error)
	AtualizarStatusComEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, m central.MudancaStatus, p central.PedidoEspera) (central.US, bool, error)
	VerificarEsperasTecnicas(ctx context.Context, onda int64) ([]central.EventoAcompanhamento, error)
	ConsultarEsperasTecnicas(ctx context.Context, onda int64, ref *refs.US) ([]central.EsperaTecnica, error)
	ResolverEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error)
	AtualizarEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error)
	RegistrarEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error)
	// Coordenadores.
	RegistrarCoord(ctx context.Context, r central.Registro) (central.Coordenador, error)
	ResolverCoord(ctx context.Context, r central.Resolucao) (central.Coordenador, error)
	ListarCoords(ctx context.Context) ([]central.Coordenador, error)
	ConsultarVinculoInstancia(ctx context.Context, id int64) (*central.VinculoInstancia, error)

	// Ondas, US e MRs.
	CriarOnda(ctx context.Context, coord central.Coordenador, n central.NovaOnda) (central.Onda, error)
	AdicionarUS(ctx context.Context, coord *central.Coordenador, id int64, n central.NovaAdicao) (central.Onda, error)
	VerOnda(ctx context.Context, id int64) (central.Onda, error)
	OndaAberta(ctx context.Context, coord string) (central.Onda, error)
	ListarOndas(ctx context.Context, f central.FiltroOndas) ([]central.Onda, error)
	EncerrarOnda(ctx context.Context, coord string, id int64) (central.Onda, error)
	EncerrarOndaSePronta(ctx context.Context, coord string, id int64) (bool, error)
	ConferirOperacao(ctx context.Context, ondaID int64) error
	ProximaUS(ctx context.Context, id int64) (central.Proxima, error)
	RegistrarClassificacao(ctx context.Context, coord *central.Coordenador, u refs.US, p central.PedidoClassificacao) (central.ClassificacaoCiclo, error)
	ConsultarContexto(ctx context.Context, coord *central.Coordenador, f central.FiltroContexto) (central.ContextoOnda, error)
	PanesEsperados(ctx context.Context) ([]central.PaneEsperado, error)
	PaneEsperadoDe(ctx context.Context, coord string) (*central.PaneEsperado, error)
	AtualizarStatus(ctx context.Context, coord *central.Coordenador, ref refs.US, m central.MudancaStatus) (central.US, bool, error)
	DefinirEspera(ctx context.Context, coord *central.Coordenador, ref refs.US, motivo *string) (central.US, bool, error)
	RegistrarRevisao(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovaRevisao) (central.ResultadoRegistroRevisao, error)
	RegistrarTelemetria(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovoEventoTelemetria) (central.ResultadoTelemetria, error)
	ConsultarMetricas(ctx context.Context, coord *central.Coordenador, f central.FiltroMetricas) (central.RelatorioMetricas, error)
	RegistrarConsumo(ctx context.Context, coord *central.Coordenador, ondaID int64, lote central.LoteConsumo) (central.ResultadoRegistroConsumo, error)
	ConsultarConsumo(ctx context.Context, coord *central.Coordenador, f central.FiltroConsumo) (central.RelatorioConsumo, error)
	AdicionarMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL string) (central.MR, bool, error)
	RemoverMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL string) (central.MR, error)
	DefinirPrecondicaoMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL, texto string) (central.MR, error)
	LocalizarUS(ctx context.Context, coord *central.Coordenador, ref refs.US) (central.Localizacao, central.US, error)

	// Pendências.
	AbrirPendencia(ctx context.Context, coord *central.Coordenador, ref refs.US, tipo, texto, pane string) (central.Pendencia, error)
	AbrirValidacao(ctx context.Context, coord *central.Coordenador, ref refs.US, sha, pane string) (central.Pendencia, error)
	ResponderPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, r central.Resposta) (central.Pendencia, error)
	ResponderItensPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, req central.PedidoRespostaItens) (central.Pendencia, error)
	ResolverPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, resposta string) (central.Pendencia, error)
	ListarPendencias(ctx context.Context, f central.FiltroPendencias) ([]central.Pendencia, error)
	VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error)
	HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error)
	RegistrarPendencia(ctx context.Context, n central.NovaPendencia) (central.ResultadoRegistro, error)
	PendenciasImportadas(ctx context.Context) (map[central.ChaveSlug]central.Importada, error)
	ConferirArquivoPendencia(ctx context.Context, u refs.US, slug, arquivo, hash string) (bool, error)
	AvisosPendentes(ctx context.Context) ([]central.Aviso, error)
	AvisosIncertosParaReconciliar(ctx context.Context) ([]central.Aviso, error)
	MarcarAvisada(ctx context.Context, a central.Aviso) error
	MarcarAvisadas(ctx context.Context, avisos []central.Aviso) error
	RegistrarFalhaAviso(ctx context.Context, a central.Aviso, motivo string) error
	ReservarAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega) ([]central.ChaveAvisoEntrega, error)
	ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error
	ConsumirAviso(ctx context.Context, it central.ChaveAvisoEntrega, por string) error
	ListarAvisosEntrega(ctx context.Context, ref *refs.US, status string) ([]central.AvisoEntrega, error)

	// Mensagens ao coordenador.
	VerMensagem(ctx context.Context, id int64) (central.Mensagem, error)
	ListarMensagens(ctx context.Context, f central.FiltroMensagens) ([]central.Mensagem, error)
	ResponderMensagem(ctx context.Context, coord *central.Coordenador, id int64, texto string) (central.Mensagem, error)
	MensagensParaAvisar(ctx context.Context) ([]central.AvisoMensagem, error)
	MarcarMensagemAvisada(ctx context.Context, id int64) error
	RegistrarFalhaAvisoMensagem(ctx context.Context, id int64, motivo string) error

	// Specs e links públicos.
	RegistrarSpec(ctx context.Context, coord *central.Coordenador, ref refs.US, caminho, rawMR string, substituir bool) (central.ResultadoSpec, error)
	LerSpec(ctx context.Context, coord *central.Coordenador, ref refs.US) (*central.SpecUS, error)
	SpecDaUS(ctx context.Context, u refs.US) (*central.SpecUS, error)
	SpecsParaConferir(ctx context.Context) ([]central.SpecParaConferir, error)
	GravarConferenciaSpec(ctx context.Context, u refs.US, valor *central.ConferenciaSpec, erro *central.Erro) error
	SpecsParaLer(ctx context.Context) ([]central.SpecParaLer, error)
	GravarVersaoSpec(ctx context.Context, u refs.US, caminho, mrURL, sha string, atual bool, arquivos []central.ArquivoSpec) error
	MarcarLeituraSpec(ctx context.Context, u refs.US, sha string) error
	GravarErroLeituraSpec(ctx context.Context, u refs.US, erro central.Erro) error
	GerarLink(ctx context.Context, coord *central.Coordenador, ref refs.US, rotulo string, validade time.Duration) (central.LinkGerado, error)
	ListarLinks(ctx context.Context, coord *central.Coordenador, ref refs.US) ([]central.LinkSpec, error)
	RevogarLink(ctx context.Context, coord *central.Coordenador, ref refs.US, id int64) (central.LinkSpec, error)

	// Cache dos enriquecedores e tokens.
	LerCache(ctx context.Context, fonte string) (map[string]central.Cache, error)
	GravarCache(ctx context.Context, fonte, chave string, valor any, erro *central.Erro) error
	GravarMR(ctx context.Context, url string, valor central.ValorMR, erro *central.Erro) error
	ReconciliarMRsOnda(ctx context.Context, ondaID int64, urls []string) error
	Suspender(ctx context.Context, ferramenta string, e central.Erro) error
	Retomar(ctx context.Context, ferramenta string) error
	Suspensoes(ctx context.Context) (map[string]central.Erro, error)
	TokensPublicados(ctx context.Context) ([]central.Token, error)
	MarcarToken(ctx context.Context, t central.Token) error
	DesmarcarToken(ctx context.Context, t central.Token) error
	LerSessaoHerdr(ctx context.Context) (*central.SessaoHerdr, *central.Erro, error)
	ReferenciaPane(ctx context.Context, id string) string

	// Máquinas.
	PulsarMaquina(ctx context.Context) (central.Pulso, error)
	ListarMaquinas(ctx context.Context) ([]central.Maquina, error)
	RenomearMaquina(ctx context.Context, id int64, nome string) (central.Maquina, error)

	// Reservas de capacidade (US #142).
	ReservarCapacidade(ctx context.Context, coord *central.Coordenador, p central.PedidoReserva) (central.Reserva, error)
	RenovarReserva(ctx context.Context, coord *central.Coordenador, p central.PedidoRenovacao) (central.Reserva, error)
	LiberarReserva(ctx context.Context, coord *central.Coordenador, p central.PedidoLiberacao) (central.Reserva, error)
	ConferirReserva(ctx context.Context, id int64, dono string, geracao int64) (central.Reserva, error)
	ListarReservas(ctx context.Context, f central.FiltroReservas) ([]central.Reserva, error)
	CapacidadeMaquina(ctx context.Context, maquinaID int64) (central.Capacidade, error)
	DefinirCapacidadeMaquina(ctx context.Context, maquinaID int64, lim central.LimitesCapacidade) (central.Capacidade, error)

	// Controle de despacho e conferência de modelo real (US #144).
	RegistrarDespacho(ctx context.Context, coord *central.Coordenador, reservaID int64, c central.ContratoDespacho, alvo central.AlvoDespacho) (central.ControleDespacho, error)
	RegistrarConferenciaDespacho(ctx context.Context, coord *central.Coordenador, reservaID int64, c central.ContratoDespacho, obs central.IdentidadeObservada) (central.ResultadoConferenciaModelo, error)

	// Fluxo recuperável de despacho e transições (US #148 / #180).
	CapacidadesDespacho(ctx context.Context) (central.CapacidadesDespacho, error)
	PlanejarDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoPlanoDespacho) (central.PlanoDespacho, error)
	IniciarDespachoExecucao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoIniciarDespacho) (central.ResultadoDespachoExecucao, error)
	ReivindicarEfeitoDespacho(ctx context.Context, coord *central.Coordenador, p central.PedidoEfeitoDespacho) (central.EfeitoDespachoLock, error)
	ConcluirEfeitoDespacho(ctx context.Context, coord *central.Coordenador, p central.PedidoEfeitoDespacho) (central.EfeitoDespachoLock, error)
	VincularDestinoDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoVinculoDestinoDespacho) (central.DespachoExecucao, error)
	AtualizarDespachoExecucao(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AtualizacaoDespachoExecucao) (central.DespachoExecucao, error)
	ReivindicarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEnvioDespacho) (central.ResultadoEnvioDespacho, error)
	ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error)
	AbrirDecisaoReenvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, despachoID int64) (central.Pendencia, error)
	ConsultarDespachoExecucao(ctx context.Context, coord *central.Coordenador, f central.FiltroDespachoExecucao) ([]central.DespachoExecucao, error)
	PlanejarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoPlanoTransicao) (central.PlanoTransicao, error)
	IniciarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoIniciarTransicao) (central.ResultadoTransicao, error)
	AtualizarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AtualizacaoTransicao) (central.TransicaoExecucao, error)
	ConsultarTransicaoExecucao(ctx context.Context, coord *central.Coordenador, f central.FiltroTransicaoExecucao) ([]central.TransicaoExecucao, error)

	// Retomada idempotente e recorrência por classe de causa/PR (US #145).
	SolicitarRetomada(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoRetomada) (central.ResultadoRetomada, error)
	AtualizarRetomada(ctx context.Context, coord *central.Coordenador, ref refs.US, u central.AtualizacaoRetomada) (central.RetomadaTentativa, error)
	ListarRetomadas(ctx context.Context, coord *central.Coordenador, f central.FiltroRetomadas) ([]central.RetomadaTentativa, error)
	AbrirDecisaoReenvio(ctx context.Context, coord *central.Coordenador, ref refs.US, id int64) (central.Pendencia, error)
	RegistrarIntervencaoDespacho(ctx context.Context, coord *central.Coordenador, p central.NovaIntervencaoDespacho) (central.ResultadoIntervencaoDespacho, error)
	AprovarPR(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AprovacaoPR) (central.PRAprovada, error)
	RegistrarAchadoRevisao(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovoAchadoRevisao) (central.ResultadoAchadoRevisao, error)
	RegistrarDecisaoClasse(ctx context.Context, coord *central.Coordenador, ref refs.US, d central.DecisaoClasse) (central.RevisaoClasseDecisao, error)
	RegistrarRedesenhoTecnico(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.RedesenhoTecnico) (central.ResultadoRedesenhoTecnico, error)
	RegistrarEscaladaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.EscaladaTecnica) ([]central.RevisaoClasseDecisao, error)
	ReconciliarClassesTecnicas(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoReconciliacaoTecnica) (central.ResultadoReconciliacaoTecnica, error)
	AuditarLegadaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.AuditoriaLegada) (central.RevisaoClasseDecisao, error)
	ConsultarValidacaoVariantes(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.AlvoVariantes) (central.MatrizVariantes, error)
	RegistrarValidacaoVariantes(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.LoteVariantes) (central.MatrizVariantes, error)
	ConsultarRecorrencia(ctx context.Context, coord *central.Coordenador, f central.FiltroRecorrencia) (central.RelatorioRecorrencia, error)

	// Observação consolidada e aviso antecipado de CI (US #143).
	AssinarCI(ctx context.Context, coord *central.Coordenador, a central.AssinaturaCI) (central.AssinaturaCI, error)
	CancelarAssinaturaCI(ctx context.Context, coord *central.Coordenador, forja, instancia, projeto string, mrIID int, assinante string) error
	ListarAssinaturasCI(ctx context.Context, f central.FiltroAssinaturasCI) ([]central.AssinaturaCI, error)
	RegistrarObservacaoCI(ctx context.Context, obs central.ObservacaoCI) (central.ObservacaoCI, error)
	RegistrarSinalCI(ctx context.Context, s central.SinalCI) (central.SinalCI, bool, error)
	AvisosCIPendentes(ctx context.Context) ([]central.AvisoCI, error)
	AvisosCIIncertosParaReconciliar(ctx context.Context) ([]central.AvisoCI, error)
	ReservarAvisosCI(ctx context.Context, emissor string, itens []central.ChaveAvisoCI) ([]central.ChaveAvisoCI, error)
	ConfirmarEntregaAvisoCI(ctx context.Context, emissor string, it central.ChaveAvisoCI, status, motivo string) error
	MarcarAvisoCIEntregue(ctx context.Context, sinalID int64, assinante string) error
	RegistrarFalhaAvisoCI(ctx context.Context, sinalID int64, assinante, motivo string) error
	ListarSinaisCI(ctx context.Context, f central.FiltroSinaisCI) ([]central.SinalCI, error)
	RegistrarChecksCI(ctx context.Context, obs central.ObservacaoCI, checks []central.CheckCI) error
	ListarChecksCI(ctx context.Context, f central.FiltroSinaisCI) ([]central.CheckCI, error)
	ConsultarMetricasCI(ctx context.Context, f central.FiltroMetricasCI) (central.RelatorioMetricasCI, error)

	// Vigilância passiva por onda e US (US #167).
	AvaliarVigilancia(ctx context.Context, ondaID int64) error
	ConsultarVigilancia(ctx context.Context, ondaID int64, us *refs.US) ([]central.DiagnosticoVigilancia, error)
	RegistrarEntregaVencida(ctx context.Context, obs central.ObservacaoLocalAcompanhamento) error

	// Acompanhamento orientado a eventos (US #149).
	RegistrarObservacaoAcompanhamento(ctx context.Context, obs central.ObservacaoLocalAcompanhamento) (central.EventoAcompanhamento, bool, error)
	SalvarEstadoObservacaoAcompanhamento(ctx context.Context, st central.EstadoObservacaoLocal) error
	ListarEstadosObservacaoAcompanhamento(ctx context.Context, ondaID int64) ([]central.EstadoObservacaoLocal, error)
	VerificarReservasAcompanhamento(ctx context.Context, ondaID int64, margem time.Duration) ([]central.EventoAcompanhamento, error)
	ListarOndasAcompanhamento(context.Context, central.DescobertaOndas) (central.ConjuntoOndas, error)
	ReconciliarEntregasOnda(context.Context, central.PedidoEntregas) (central.QuadroEntregas, error)
	ConsultarAcompanhamento(ctx context.Context, coord *central.Coordenador, req central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error)
	ConfirmarCursorAcompanhamento(ctx context.Context, req central.PedidoConfirmacaoCursor) (central.ResultadoConfirmacaoCursor, error)
	RegistrarMetricaAcompanhamento(ctx context.Context, m central.AmostraMetricaAcompanhamento) (bool, error)
	ConsultarMetricasAcompanhamento(ctx context.Context, f central.FiltroMetricasAcompanhamento) (central.ResumoMetricasAcompanhamento, error)

	// Workers gerenciados por `orq worker *` (US #192).
	RegistrarWorker(ctx context.Context, r central.WorkerRegistro) (central.WorkerSessao, error)
	AtualizarWorker(ctx context.Context, u central.WorkerAtualizacao) (central.WorkerSessao, error)
	ConsultarWorkerAtivo(ctx context.Context, f central.FiltroWorkerAtivo) (*central.WorkerSessao, error)
	ListarWorkersAtivos(ctx context.Context, f central.FiltroWorkers) ([]central.WorkerSessao, error)

	// Pausa explícita e monitoramento de inatividade de onda (US #194).
	PausarOnda(ctx context.Context, coord string, id int64, motivo string) (central.Onda, error)
	RetomarOnda(ctx context.Context, coord string, id int64) (central.Onda, error)
	AvaliarInatividade(ctx context.Context, ondaID int64) error
	AvisosInatividadePendentes(ctx context.Context) ([]central.AvisoInatividade, error)
	ConfirmarAvisoInatividade(ctx context.Context, ondaID int64, chave string) error
	RegistrarFalhaAvisoInatividade(ctx context.Context, ondaID int64, chave, motivo string) error

	// Observabilidade operacional e estatísticas consolidadas (US #195).
	RegistrarEnvioWorker(ctx context.Context, e central.EnvioWorkerEvento) error
	ReportarTelemetriaDaemon(ctx context.Context, r central.ReporteTelemetriaDaemon) error
	ConsultarEstatisticasConsolidadas(ctx context.Context, f central.FiltroEstatisticas) (central.RelatorioEstatisticas, error)

	// Estado geral.
	Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error)
	SnapshotProprio(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error)
	Diario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) ([]central.Evento, error)
	RegistrarExternos(ctx context.Context, coord *central.Coordenador, u refs.US, es []central.EventoExterno) error
	RegistrarExternosOnda(ctx context.Context, ondaID int64, es []central.EventoExterno) error
	ConferirEscrita(ctx context.Context) error
}

var _ Central = (*central.Store)(nil)

// metodos são os que o servidor atende; o valor diz se o método escreve (e então uma resposta
// perdida não prova que nada foi gravado). Fora desta tabela nada da store sai pela rede.
var metodos = map[string]bool{
	"RegistrarCoord": true, "ResolverCoord": false, "ListarCoords": false, "ConsultarVinculoInstancia": false,
	"CriarOnda": true, "AdicionarUS": true, "VerOnda": false, "OndaAberta": false, "ListarOndas": false,
	"EncerrarOnda": true, "EncerrarOndaSePronta": true, "ProximaUS": false, "ConsultarContexto": false, "PanesEsperados": false, "PaneEsperadoDe": false,
	"RegistrarClassificacao":          true,
	"RegistrarEsperaTecnica":          true,
	"AtualizarEsperaTecnica":          true,
	"ResolverEsperaTecnica":           true,
	"ConsultarEsperasTecnicas":        false,
	"VerificarEsperasTecnicas":        true,
	"AtualizarStatusComEsperaTecnica": true,
	"RegistrarEscaladaComReavaliacao": true,
	"AtualizarStatus":                 true, "DefinirEspera": true, "RegistrarRevisao": true, "RegistrarTelemetria": true, "ConsultarMetricas": false, "RegistrarConsumo": true, "ConsultarConsumo": false, "AdicionarMR": true, "RemoverMR": true, "DefinirPrecondicaoMR": true, "LocalizarUS": false,
	"AbrirPendencia": true, "AbrirValidacao": true, "ResponderPendencia": true, "ResponderItensPendencia": true, "ResolverPendencia": true,
	"ListarPendencias": false, "VerPendencia": false, "HistoricoRespostas": false, "RegistrarPendencia": true,
	"PendenciasImportadas": false, "ConferirArquivoPendencia": true, "AvisosPendentes": false, "AvisosIncertosParaReconciliar": false, "MarcarAvisada": true, "MarcarAvisadas": true, "RegistrarFalhaAviso": true,
	"ReservarAvisos": true, "ConfirmarEntregaAvisos": true, "ConsumirAviso": true, "ListarAvisosEntrega": false,
	"VerMensagem": false, "ListarMensagens": false, "ResponderMensagem": true, "MensagensParaAvisar": false,
	"MarcarMensagemAvisada": true, "RegistrarFalhaAvisoMensagem": true,
	"RegistrarSpec": true, "LerSpec": false, "SpecDaUS": false, "SpecsParaConferir": false, "GravarConferenciaSpec": true,
	"SpecsParaLer": false, "GravarVersaoSpec": true, "MarcarLeituraSpec": true, "GravarErroLeituraSpec": true,
	"GerarLink": true, "ListarLinks": false, "RevogarLink": true,
	"LerCache": false, "GravarCache": true, "GravarMR": true, "ReconciliarMRsOnda": true, "Suspender": true, "Retomar": true, "Suspensoes": false,
	"TokensPublicados": false, "MarcarToken": true, "DesmarcarToken": true, "LerSessaoHerdr": false, "ReferenciaPane": false,
	"PulsarMaquina": true, "ListarMaquinas": false, "RenomearMaquina": true,
	"ReservarCapacidade": true, "RenovarReserva": true, "LiberarReserva": true, "ConferirReserva": false,
	"ListarReservas": false, "CapacidadeMaquina": false, "DefinirCapacidadeMaquina": true,
	"RegistrarDespacho": true, "RegistrarConferenciaDespacho": true,
	"CapacidadesDespacho": false,
	"PlanejarDespacho":    false, "IniciarDespachoExecucao": true, "ReivindicarEfeitoDespacho": true, "ConcluirEfeitoDespacho": true, "VincularDestinoDespacho": true,
	"AtualizarDespachoExecucao": true, "ReivindicarEnvioDespacho": true, "ConfirmarEnvioDespacho": true, "AbrirDecisaoReenvioDespacho": true,
	"ConsultarDespachoExecucao": false, "PlanejarTransicao": false, "IniciarTransicao": true, "AtualizarTransicao": true, "ConsultarTransicaoExecucao": false,
	"SolicitarRetomada": true, "AtualizarRetomada": true, "ListarRetomadas": false, "RegistrarIntervencaoDespacho": true, "AbrirDecisaoReenvio": true,
	"AprovarPR": true, "RegistrarAchadoRevisao": true, "RegistrarDecisaoClasse": true, "RegistrarRedesenhoTecnico": true, "RegistrarEscaladaTecnica": true, "ReconciliarClassesTecnicas": true, "AuditarLegadaTecnica": true, "ConsultarRecorrencia": false, "ConsultarValidacaoVariantes": false, "RegistrarValidacaoVariantes": true,
	"AssinarCI": true, "CancelarAssinaturaCI": true, "ListarAssinaturasCI": false,
	"RegistrarObservacaoCI": true, "RegistrarSinalCI": true, "AvisosCIPendentes": false, "AvisosCIIncertosParaReconciliar": false,
	"ReservarAvisosCI": true, "ConfirmarEntregaAvisoCI": true,
	"MarcarAvisoCIEntregue": true, "RegistrarFalhaAvisoCI": true, "ListarSinaisCI": false,
	"RegistrarChecksCI": true, "ListarChecksCI": false,
	"ConsultarMetricasCI": false,
	"AvaliarVigilancia":   true, "RegistrarEntregaVencida": true, "ConsultarVigilancia": false,
	"RegistrarObservacaoAcompanhamento": true, "SalvarEstadoObservacaoAcompanhamento": true,
	"ListarEstadosObservacaoAcompanhamento": false, "VerificarReservasAcompanhamento": true,
	"ListarOndasAcompanhamento": false, "ReconciliarEntregasOnda": false,
	"ConsultarAcompanhamento": false, "ConfirmarCursorAcompanhamento": true,
	"RegistrarMetricaAcompanhamento": true, "ConsultarMetricasAcompanhamento": false,
	"RegistrarWorker": true, "AtualizarWorker": true, "ConsultarWorkerAtivo": false, "ListarWorkersAtivos": false,
	"PausarOnda": true, "RetomarOnda": true, "AvaliarInatividade": true, "AvisosInatividadePendentes": false,
	"ConfirmarAvisoInatividade": true, "RegistrarFalhaAvisoInatividade": true,
	"RegistrarEnvioWorker": true, "ReportarTelemetriaDaemon": true, "ConsultarEstatisticasConsolidadas": false,
	"Snapshot": false, "SnapshotProprio": false, "ConferirOperacao": false, "Diario": false, "RegistrarExternos": true, "RegistrarExternosOnda": true, "ConferirEscrita": false,
}

// Atende diz se o servidor atende o método.
func Atende(metodo string) bool {
	_, ok := metodos[metodo]
	return ok
}

// metodosPreflight é a lista fechada de métodos exclusivamente de leitura aceitos na rota
// /api/v1/preflight/rpc/{metodo}, garantindo zero efeito colateral operacional (C4).
var metodosPreflight = map[string]bool{
	"ConsultarValidacaoVariantes": true,
	"ConsultarEsperasTecnicas":    true,
	"ListarCoords":                true,
	"ResolverCoord":               true,
	"ConsultarVinculoInstancia":   true,
	"VerOnda":                     true,
	"OndaAberta":                  true,
	"ListarOndas":                 true,
	"CapacidadeMaquina":           true,
	"ListarReservas":              true,
	"ConsultarContexto":           true,
	"ListarMaquinas":              true,
	"PlanejarDespacho":            true,
	"PlanejarTransicao":           true,
	"ConsultarDespachoExecucao":   true,
	"ConsultarTransicaoExecucao":  true,
}

// PermitePreflight diz se metodo pode ser executado pela rota exclusiva de pré-voo somente leitura.
func PermitePreflight(metodo string) bool {
	return metodosPreflight[metodo] && !metodos[metodo]
}

// pedido é o corpo de uma chamada: os argumentos do método, sem o contexto.
type pedido[T any] struct {
	Args []T `json:"args"`
}

// erroFio é o output.Error na rede, com o código de saída.
type erroFio struct {
	Code     string `json:"code"`
	Cause    string `json:"cause,omitempty"`
	Recovery string `json:"recovery,omitempty"`
	Exit     int    `json:"exit,omitempty"`
}
