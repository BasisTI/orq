// Package worker implementa o domínio unificado dos subcomandos `orq worker *`
// (US #192), abstraindo os runtimes `herdr` TUI e `hc` (`herdr-core`/`herdr-app`),
// a resolução de backend pela Opção C, as guardas de harness, o envio idempotente-seguro
// e o envelope JSON padronizado com códigos de saída 0..6.
package worker

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Backends aceitos pelo contrato `orq worker *`.
const (
	BackendHerdr = "herdr"
	BackendHC    = "hc"
)

// Origens da resolução de backend (Opção C).
const (
	OrigemFlag            = "flag"
	OrigemEnvOrqBackend   = "env:ORQ_BACKEND"
	OrigemEnvHCTerminalID = "env:HC_TERMINAL_ID"
	OrigemEnvHerdrEnv     = "env:HERDR_ENV"
	OrigemCentral         = "central"
	OrigemCentralFallback = "central:fallback"
	OrigemConfig          = "config"
)

// Estados canônicos de worker.estado.
const (
	EstadoWorking      = "working"
	EstadoIdle         = "idle"
	EstadoBlocked      = "blocked"
	EstadoDone         = "done"
	EstadoError        = "error"
	EstadoSumiu        = "sumiu"
	EstadoDesconhecido = "desconhecido"
)

// Exit codes únicos entre todos os subcomandos `orq worker *` (US #192).
const (
	ExitOK            = 0 // sucesso (inclui `estado` para worker existente)
	ExitErroBackend   = 1 // erro operacional ou backend indisponível (`erro_backend`)
	ExitUso           = 2 // erro de uso, flag inválida, guarda de harness ou `backend_indefinido`
	ExitSumiu         = 3 // worker não encontrado (`sumiu`)
	ExitRecusado      = 4 // recusado por pré-condição (`recusado_*`)
	ExitNaoConfirmado = 5 // entrega incerta / timeout sem confirmação de `working` (`nao_confirmado`)
	ExitNaoSuportado  = 6 // capacidade não suportada pelo backend (`nao_suportado`)
)

// Envelope é a saída JSON padrão (sempre uma linha em stdout) de `orq worker *`.
type Envelope struct {
	OK            bool           `json:"ok"`
	Sinal         string         `json:"sinal"`
	Resumo        string         `json:"resumo"`
	Backend       string         `json:"backend"`
	BackendOrigem string         `json:"backend_origem"`
	Worker        *WorkerInfo    `json:"worker,omitempty"`
	Timestamp     string         `json:"timestamp"`
	Dados         map[string]any `json:"dados"`
	Avisos        []string       `json:"avisos"`
	Erro          *ErroDetalhes  `json:"erro"`
}

// WorkerInfo carrega identidade, estado e metadados de observabilidade do worker.
type WorkerInfo struct {
	Nome         string `json:"nome"`
	ID           string `json:"id,omitempty"`
	Estado       string `json:"estado,omitempty"`
	Sessao       string `json:"sessao,omitempty"`
	Harness      string `json:"harness,omitempty"`
	Modelo       string `json:"modelo,omitempty"`
	Esforco      string `json:"esforco,omitempty"`
	Papel        string `json:"papel,omitempty"`
	Alias        string `json:"alias,omitempty"`
	Familia      string `json:"familia,omitempty"`
	Onda         int64  `json:"onda,omitempty"`
	US           string `json:"us,omitempty"`
	Rodada       int    `json:"rodada,omitempty"`
	IniciadoEm   string `json:"iniciado_em,omitempty"`
	AtualizadoEm string `json:"atualizado_em,omitempty"`
	EncerradoEm  string `json:"encerrado_em,omitempty"`
}

// ErroDetalhes descreve falhas estruturadas no envelope.
type ErroDetalhes struct {
	Codigo   string `json:"codigo"`
	Mensagem string `json:"mensagem"`
	Dica     string `json:"dica,omitempty"`
	Nativo   string `json:"nativo,omitempty"`
}

// FilhoProcesso representa um processo filho ativo no pane/terminal.
type FilhoProcesso struct {
	PID  int    `json:"pid"`
	Nome string `json:"nome"`
}

// Capacidades descreve o que o backend resolvido suporta.
type Capacidades struct {
	GarantiaSessao bool   `json:"garantia_sessao"`
	LayoutVisual   bool   `json:"layout_visual"`
	Filhos         bool   `json:"filhos"`
	Teclas         bool   `json:"teclas"`
	VersaoBackend  string `json:"versao_backend"`
}

// Resultado é o retorno interno de um subcomando com seu envelope e exit code.
type Resultado struct {
	Envelope Envelope
	ExitCode int
}

// EscreverJSON grava o envelope sempre em uma única linha JSON sem escape de HTML.
func (e Envelope) EscreverJSON(w io.Writer) error {
	if e.Dados == nil {
		e.Dados = map[string]any{}
	}
	if e.Avisos == nil {
		e.Avisos = []string{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(e)
}

// NormalizarEstado converte rótulos de estado de runtimes para o enum canônico.
func NormalizarEstado(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "working", "running", "busy":
		return EstadoWorking
	case "idle", "ready", "waiting":
		return EstadoIdle
	case "blocked", "needs_input", "waiting_approval":
		return EstadoBlocked
	case "done", "completed", "exited", "finished":
		return EstadoDone
	case "error", "failed", "killed", "crashed":
		return EstadoError
	case "sumiu", "not_found", "missing":
		return EstadoSumiu
	default:
		return EstadoDesconhecido
	}
}

// ParseTimeout aceita milissegundos puros (ex.: "5000") ou duração Go (ex.: "5s", "1m30s").
func ParseTimeout(raw string, padrao time.Duration) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return padrao, nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		if ms <= 0 {
			return 0, fmt.Errorf("timeout %q deve ser positivo", raw)
		}
		return time.Duration(ms) * time.Millisecond, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("timeout %q inválido (use milissegundos como 30000 ou duração como 30s)", raw)
	}
	return d, nil
}
