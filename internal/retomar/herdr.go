// Package retomar implementa a máquina de estados de retomada exclusiva de workers ociosos
// (US #189 / #145), substituindo retomar-worker.sh em Go puro contra a Central (api.Central).
package retomar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
)

// Códigos de saída e limites do adaptador Herdr (paridade com herdr-workers.sh).
const (
	TimeoutMaxMS    = 7200000
	TimeoutPadraoMS = 60000

	CodEstadoWorking      = 0
	CodEstadoErro         = 1
	CodEstadoIdle         = 10
	CodEstadoBlocked      = 11
	CodEstadoDone         = 12
	CodEstadoSumiu        = 13
	CodEstadoDesconhecido = 14

	CodFilhosSem   = 0
	CodFilhosErro  = 1
	CodFilhosCom   = 10
	CodFilhosSumiu = 13

	CodPromptEntregue       = 0
	CodPromptErro           = 1
	CodPromptNaoConfirmado  = 3
	CodPromptRecusado       = 4
	CodPromptSumiu          = 5
	CodPromptSemGarantiaSes = 6
)

// EstadoAgente resume a consulta `herdr agent get <agente>`.
type EstadoAgente struct {
	Sinal  string `json:"sinal"`
	Resumo string `json:"resumo"`
	Agente string `json:"agente"`
	Estado string `json:"estado"`
	Pane   string `json:"pane"`
	Sessao string `json:"sessao"`
	Codigo int    `json:"-"`
}

// ProcessoFilho identifica um shell em segundo plano descendente do agente.
type ProcessoFilho struct {
	PID  int    `json:"pid"`
	Nome string `json:"nome"`
}

// FilhosAgente resume a inspeção de processos em segundo plano no pane do agente.
type FilhosAgente struct {
	Sinal  string          `json:"sinal"`
	Resumo string          `json:"resumo"`
	Agente string          `json:"agente"`
	Pane   string          `json:"pane,omitempty"`
	Filhos []ProcessoFilho `json:"filhos,omitempty"`
	Codigo int             `json:"-"`
}

// ResultadoPrompt resume o envio de prompt via `herdr agent prompt`.
type ResultadoPrompt struct {
	Sinal  string `json:"sinal"`
	Resumo string `json:"resumo"`
	Agente string `json:"agente,omitempty"`
	Estado string `json:"estado,omitempty"`
	Sessao string `json:"sessao,omitempty"`
	Codigo string `json:"codigo,omitempty"`
	Saida  string `json:"saida,omitempty"`
	Exit   int    `json:"-"`
}

// Herdr abstrai as operações no Herdr usadas pela máquina de estados de retomada.
type Herdr interface {
	Estado(ctx context.Context, agente string) EstadoAgente
	Filhos(ctx context.Context, agente string) FilhosAgente
	SuportaSessao(ctx context.Context) bool
	Prompt(ctx context.Context, alvo, texto, sessao string, timeoutMS int) ResultadoPrompt
}

// ProcessoOS representa uma entrada de `ps -eo pid=,ppid=,comm=`.
type ProcessoOS struct {
	PID  int
	PPID int
	Nome string
}

// HerdrExec executa o binário `herdr` por caminho absoluto (via enriquecer.Ferramentas)
// e `ps` por caminho absoluto para inspeção de filhos, sem depender de scripts shell nem jq.
type HerdrExec struct {
	Ferramentas     enriquecer.Ferramentas
	ListarProcessos func(ctx context.Context) ([]ProcessoOS, error)
}

func (h HerdrExec) herdrBin() (string, error) {
	return h.Ferramentas.Caminho("herdr")
}

func (h HerdrExec) rodarHerdr(ctx context.Context, timeout time.Duration, args ...string) ([]byte, int, error) {
	bin, err := h.herdrBin()
	if err != nil {
		return nil, 1, err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	if runErr == nil {
		return out.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return out.Bytes(), exitErr.ExitCode(), runErr
	}
	return out.Bytes(), 1, runErr
}

func extrairCodigoErroHerdr(saida []byte) string {
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(bytes.TrimSpace(saida), &parsed) == nil {
		return strings.TrimSpace(parsed.Error.Code)
	}
	return ""
}

// Estado consulta `herdr agent get <agente>`.
func (h HerdrExec) Estado(ctx context.Context, agente string) EstadoAgente {
	out, rc, err := h.rodarHerdr(ctx, 15*time.Second, "agent", "get", agente)
	var st, pane, sessao string
	if err != nil || rc != 0 {
		if extrairCodigoErroHerdr(out) == "agent_not_found" {
			st = "sumiu"
		} else {
			st = "erro"
		}
	} else {
		var parsed struct {
			Result struct {
				Agent struct {
					AgentStatus  string `json:"agent_status"`
					PaneID       string `json:"pane_id"`
					SessionID    string `json:"session_id"`
					AgentSession struct {
						Value string `json:"value"`
					} `json:"agent_session"`
				} `json:"agent"`
			} `json:"result"`
		}
		if json.Unmarshal(bytes.TrimSpace(out), &parsed) != nil {
			st = "desconhecido"
		} else {
			st = strings.TrimSpace(parsed.Result.Agent.AgentStatus)
			pane = strings.TrimSpace(parsed.Result.Agent.PaneID)
			sessao = strings.TrimSpace(parsed.Result.Agent.AgentSession.Value)
			if sessao == "" {
				sessao = strings.TrimSpace(parsed.Result.Agent.SessionID)
			}
			if st == "" {
				st = "desconhecido"
			}
		}
	}
	switch st {
	case "working":
		return EstadoAgente{Sinal: "working", Resumo: agente + " está working", Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoWorking}
	case "idle":
		return EstadoAgente{Sinal: "idle", Resumo: agente + " está idle", Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoIdle}
	case "blocked":
		return EstadoAgente{Sinal: "blocked", Resumo: agente + " está blocked", Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoBlocked}
	case "done":
		return EstadoAgente{Sinal: "done", Resumo: agente + " está done", Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoDone}
	case "sumiu":
		return EstadoAgente{Sinal: "sumiu", Resumo: agente + " não existe (agent_not_found)", Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoSumiu}
	case "erro":
		return EstadoAgente{Sinal: "erro", Resumo: "herdr agent get falhou para " + agente, Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoErro}
	default:
		return EstadoAgente{Sinal: "desconhecido", Resumo: agente + " com status não classificado: " + st, Agente: agente, Estado: st, Pane: pane, Sessao: sessao, Codigo: CodEstadoDesconhecido}
	}
}

// Filhos inspeciona a árvore de processos do pane do agente em busca de shells em background.
func (h HerdrExec) Filhos(ctx context.Context, agente string) FilhosAgente {
	est := h.Estado(ctx, agente)
	if est.Codigo == CodEstadoSumiu {
		return FilhosAgente{Sinal: "sumiu", Resumo: agente + " não existe (agent_not_found)", Agente: agente, Codigo: CodFilhosSumiu}
	}
	if est.Codigo == CodEstadoErro {
		return FilhosAgente{Sinal: "erro", Resumo: "herdr agent get falhou para " + agente, Agente: agente, Codigo: CodFilhosErro}
	}
	if est.Pane == "" {
		return FilhosAgente{Sinal: "erro", Resumo: "herdr agent get de " + agente + " sem pane_id", Agente: agente, Codigo: CodFilhosErro}
	}

	out, rc, err := h.rodarHerdr(ctx, 15*time.Second, "pane", "process-info", "--pane", est.Pane)
	if err != nil || rc != 0 {
		return FilhosAgente{Sinal: "erro", Resumo: "herdr pane process-info falhou para " + est.Pane, Agente: agente, Pane: est.Pane, Codigo: CodFilhosErro}
	}
	var pinfo struct {
		Result struct {
			ProcessInfo struct {
				ForegroundProcesses []struct {
					PID int `json:"pid"`
				} `json:"foreground_processes"`
			} `json:"process_info"`
		} `json:"result"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &pinfo) != nil {
		return FilhosAgente{Sinal: "erro", Resumo: "process-info de " + est.Pane + " ilegível", Agente: agente, Pane: est.Pane, Codigo: CodFilhosErro}
	}
	raizes := make([]int, 0, len(pinfo.Result.ProcessInfo.ForegroundProcesses))
	for _, fp := range pinfo.Result.ProcessInfo.ForegroundProcesses {
		if fp.PID > 0 {
			raizes = append(raizes, fp.PID)
		}
	}

	listar := h.ListarProcessos
	if listar == nil {
		listar = listarProcessosPS
	}
	procs, err := listar(ctx)
	if err != nil {
		return FilhosAgente{Sinal: "erro", Resumo: "ps falhou", Agente: agente, Pane: est.Pane, Codigo: CodFilhosErro}
	}

	filhos := encontrarShellsDescendentes(raizes, procs)
	if len(filhos) > 0 {
		return FilhosAgente{
			Sinal:  "com_filhos",
			Resumo: fmt.Sprintf("%s tem %d shell(s) em background no pane %s", agente, len(filhos), est.Pane),
			Agente: agente,
			Pane:   est.Pane,
			Filhos: filhos,
			Codigo: CodFilhosCom,
		}
	}
	return FilhosAgente{
		Sinal:  "sem_filhos",
		Resumo: fmt.Sprintf("%s sem shell em background no pane %s", agente, est.Pane),
		Agente: agente,
		Pane:   est.Pane,
		Codigo: CodFilhosSem,
	}
}

func encontrarShellsDescendentes(raizes []int, procs []ProcessoOS) []ProcessoFilho {
	if len(raizes) == 0 || len(procs) == 0 {
		return nil
	}
	porPPID := make(map[int][]ProcessoOS, len(procs))
	for _, p := range procs {
		porPPID[p.PPID] = append(porPPID[p.PPID], p)
	}
	visitado := make(map[int]bool, len(raizes))
	fila := make([]int, 0, len(raizes))
	for _, r := range raizes {
		if !visitado[r] {
			visitado[r] = true
			fila = append(fila, r)
		}
	}
	var filhos []ProcessoFilho
	for len(fila) > 0 {
		atual := fila[0]
		fila = fila[1:]
		for _, ch := range porPPID[atual] {
			if visitado[ch.PID] {
				continue
			}
			visitado[ch.PID] = true
			fila = append(fila, ch.PID)
			switch ch.Nome {
			case "bash", "zsh", "sh", "dash", "fish":
				filhos = append(filhos, ProcessoFilho{PID: ch.PID, Nome: ch.Nome})
			}
		}
	}
	return filhos
}

func listarProcessosPS(ctx context.Context) ([]ProcessoOS, error) {
	psBin := ""
	for _, cand := range []string{"/usr/bin/ps", "/bin/ps"} {
		if filepath.IsAbs(cand) {
			if _, err := exec.LookPath(cand); err == nil {
				psBin = cand
				break
			}
		}
	}
	if psBin == "" {
		var err error
		psBin, err = exec.LookPath("ps")
		if err != nil {
			return nil, err
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, psBin, "-eo", "pid=,ppid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	var procs []ProcessoOS
	for _, ln := range strings.Split(string(out), "\n") {
		campos := strings.Fields(ln)
		if len(campos) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(campos[0])
		ppid, err2 := strconv.Atoi(campos[1])
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, ProcessoOS{PID: pid, PPID: ppid, Nome: campos[2]})
	}
	return procs, nil
}

// SuportaSessao verifica se `herdr agent prompt --help` anuncia `--session-id`.
func (h HerdrExec) SuportaSessao(ctx context.Context) bool {
	out, _, _ := h.rodarHerdr(ctx, 10*time.Second, "agent", "prompt", "--help")
	return strings.Contains(string(out), "--session-id")
}

// Prompt envia um prompt uma única vez via `herdr agent prompt --wait`.
func (h HerdrExec) Prompt(ctx context.Context, alvo, texto, sessao string, timeoutMS int) ResultadoPrompt {
	if timeoutMS <= 0 {
		timeoutMS = TimeoutPadraoMS
	}
	if timeoutMS > TimeoutMaxMS {
		timeoutMS = TimeoutMaxMS
	}
	args := []string{"agent", "prompt", alvo, texto, "--wait", "--timeout", strconv.Itoa(timeoutMS)}
	if sessao != "" {
		if !h.SuportaSessao(ctx) {
			return ResultadoPrompt{
				Sinal:  "transporte_sem_garantia_sessao",
				Resumo: "herdr agent prompt não suporta --session-id; nenhum prompt enviado",
				Agente: alvo,
				Sessao: sessao,
				Exit:   CodPromptSemGarantiaSes,
			}
		}
		args = append(args, "--session-id", sessao)
	}
	// Margem de 10s além do timeout do próprio herdr.
	out, rc, err := h.rodarHerdr(ctx, time.Duration(timeoutMS)*time.Millisecond+10*time.Second, args...)
	if err == nil && rc == 0 {
		st := h.Estado(ctx, alvo).Estado
		return ResultadoPrompt{
			Sinal:  "entregue",
			Resumo: fmt.Sprintf("prompt entregue a %s (agora %s)", alvo, st),
			Agente: alvo,
			Estado: st,
			Exit:   CodPromptEntregue,
		}
	}
	cod := extrairCodigoErroHerdr(out)
	switch cod {
	case "agent_not_found":
		return ResultadoPrompt{Sinal: "sumiu", Resumo: alvo + " não existe; nada foi enviado", Agente: alvo, Exit: CodPromptSumiu}
	case "agent_blocked":
		return ResultadoPrompt{Sinal: "recusado_bloqueado", Resumo: alvo + " está blocked; o Herdr recusou e nada foi enviado", Agente: alvo, Exit: CodPromptRecusado}
	case "session_mismatch":
		return ResultadoPrompt{
			Sinal:  "recusado_sessao_divergente",
			Resumo: fmt.Sprintf("sessão do destino %s divergiu de %s no ato do envio; nada foi enviado", alvo, sessao),
			Agente: alvo,
			Sessao: sessao,
			Exit:   CodPromptRecusado,
		}
	case "timeout", "agent_prompt_stalled":
		st := h.Estado(ctx, alvo).Estado
		if st == "working" {
			return ResultadoPrompt{
				Sinal:  "entregue_timeout",
				Resumo: fmt.Sprintf("%s com %s working: entrega confirmada, não reenvie", cod, alvo),
				Agente: alvo,
				Estado: st,
				Codigo: cod,
				Exit:   CodPromptEntregue,
			}
		}
		return ResultadoPrompt{
			Sinal:  "nao_confirmado",
			Resumo: fmt.Sprintf("%s e %s está %s, sem estar working: entrega não confirmada; nada foi reenviado, leia a saída antes de decidir", cod, alvo, st),
			Agente: alvo,
			Estado: st,
			Codigo: cod,
			Exit:   CodPromptNaoConfirmado,
		}
	default:
		codTxt := cod
		if codTxt == "" {
			codTxt = "sem código"
		}
		return ResultadoPrompt{
			Sinal:  "erro",
			Resumo: fmt.Sprintf("herdr agent prompt falhou (%s); nada foi reenviado", codTxt),
			Agente: alvo,
			Codigo: cod,
			Saida:  strings.TrimSpace(string(out)),
			Exit:   CodPromptErro,
		}
	}
}
