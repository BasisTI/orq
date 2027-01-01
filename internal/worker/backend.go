package worker

import (
	"context"
	"errors"
	"time"
)

// Erros sentinela retornados pelos adaptadores de backend.
var (
	ErrSumiu             = errors.New("worker não encontrado")
	ErrRecusadoBloqueado = errors.New("worker está blocked")
	ErrRecusadoOcupado   = errors.New("worker está ocupado")
	ErrRecusadoAtivo     = errors.New("worker está ativo")
	ErrNaoSuportado      = errors.New("capacidade não suportada pelo backend")
	ErrNaoConfirmado     = errors.New("entrega não confirmada após timeout")
)

// ErroBackend encapsula uma falha de backend preservando código, dica e saída nativa.
type ErroBackend struct {
	Base     error
	Codigo   string
	Mensagem string
	Dica     string
	Nativo   string
	ExitCode int
}

func (e *ErroBackend) Error() string { return e.Mensagem }
func (e *ErroBackend) Unwrap() error { return e.Base }

// OpcoesAbrir são os parâmetros de `orq worker abrir`.
type OpcoesAbrir struct {
	Nome         string
	Harness      string
	Modelo       string
	Esforco      string
	Papel        string
	Alias        string
	Familia      string
	Onda         int64
	US           string
	Rodada       int
	Cwd          string
	Env          map[string]string
	Rotulo       string
	Tab          string
	Timeout      time.Duration
	ExigirLayout bool
	Args         []string
}

// ResultadoAbrir é o retorno do backend ao abrir um worker.
type ResultadoAbrir struct {
	Worker         WorkerInfo
	CoreID         string
	CanalRuntime   string
	LayoutAplicado bool
	Tab            string
	Avisos         []string
}

// VinculoAlvo identifica estritamente o terminal/sessão esperado no destino (B1),
// impedindo atuação acidental em outro core, canal ou terminal homônimo.
type VinculoAlvo struct {
	NomeEsperado string
	IDNativo     string
	CoreID       string
	CanalRuntime string
	DaCentral    bool // true quando resolvido ou redirecionado a partir da Central
}

// OpcoesEnviar são os parâmetros de `orq worker enviar`.
type OpcoesEnviar struct {
	Alvo         string // nome ou id_nativo
	Vinculo      VinculoAlvo
	Texto        string
	Timeout      time.Duration
	Sessao       string
	EsperarTurno bool
}

// ResultadoEnviar é o retorno do backend ao enviar um prompt.
type ResultadoEnviar struct {
	Worker            WorkerInfo
	Sinal             string // entregue | entregue_timeout
	ConfirmadoWorking bool
	CodigoNativo      string
	EnviadoEm         string
	DuracaoMs         int64
	Avisos            []string
}

// OpcoesTecla são os parâmetros de `orq worker tecla`.
type OpcoesTecla struct {
	Alvo    string
	Vinculo VinculoAlvo
	Teclas  []string
	Timeout time.Duration
}

// OpcoesEstado são os parâmetros de `orq worker estado`.
type OpcoesEstado struct {
	Alvo      string
	Vinculo   VinculoAlvo
	ComFilhos bool
}

// ResultadoEstado é o retorno do backend para `orq worker estado`.
type ResultadoEstado struct {
	Worker      WorkerInfo
	CoreID      string
	Canal       string
	PID         int
	Filhos      []FilhoProcesso
	TemFilhos   bool
	OciosoDesde string
	Avisos      []string
}

// OpcoesLer são os parâmetros de `orq worker ler`.
type OpcoesLer struct {
	Alvo    string
	Vinculo VinculoAlvo
	Fonte   string // visivel | recente
	Linhas  int
}

// ResultadoLer é o retorno do backend para `orq worker ler`.
type ResultadoLer struct {
	Worker           WorkerInfo
	Fonte            string
	Texto            string
	Incompleto       bool
	MotivoIncompleto string
	Avisos           []string
}

// OpcoesRenomear são os parâmetros de `orq worker renomear`.
type OpcoesRenomear struct {
	Alvo    string
	Vinculo VinculoAlvo
	Rotulo  string
	Labels  map[string]string
}

// ResultadoRenomear é o retorno do backend para `orq worker renomear`.
type ResultadoRenomear struct {
	Worker         WorkerInfo
	LayoutAplicado bool
	Avisos         []string
}

// OpcoesFechar são os parâmetros de `orq worker fechar`.
type OpcoesFechar struct {
	Alvo    string
	Vinculo VinculoAlvo
	Forcar  bool
}

// ResultadoFechar é o retorno do backend para `orq worker fechar`.
type ResultadoFechar struct {
	Worker      WorkerInfo
	EncerradoEm string
	Avisos      []string
}

// ResultadoListar é o retorno do backend para `orq worker listar`, carregando
// a identidade da sessão/core consultada para cruzamento seguro com a Central (S3).
type ResultadoListar struct {
	Workers      []WorkerInfo
	CoreID       string
	CanalRuntime string
	Avisos       []string
}

// Backend é o contrato interno implementado por `hc` e `herdr`.
type Backend interface {
	Nome() string
	Abrir(ctx context.Context, op OpcoesAbrir) (ResultadoAbrir, error)
	Enviar(ctx context.Context, op OpcoesEnviar) (ResultadoEnviar, error)
	Tecla(ctx context.Context, op OpcoesTecla) (WorkerInfo, []string, error)
	Estado(ctx context.Context, op OpcoesEstado) (ResultadoEstado, error)
	Ler(ctx context.Context, op OpcoesLer) (ResultadoLer, error)
	Renomear(ctx context.Context, op OpcoesRenomear) (ResultadoRenomear, error)
	Fechar(ctx context.Context, op OpcoesFechar) (ResultadoFechar, error)
	Listar(ctx context.Context) (ResultadoListar, error)
	Capacidades(ctx context.Context) (Capacidades, []string, error)
}
