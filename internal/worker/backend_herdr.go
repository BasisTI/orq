package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
)

// BackendHerdrAdapter implementa Backend usando a CLI `herdr` TUI por caminho absoluto.
type BackendHerdrAdapter struct {
	Ferramentas enriquecer.Ferramentas
	ProcRaiz    string
	Now         func() time.Time
}

var _ Backend = (*BackendHerdrAdapter)(nil)

func (b *BackendHerdrAdapter) Nome() string { return BackendHerdr }

func (b *BackendHerdrAdapter) agora() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *BackendHerdrAdapter) rodar(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return b.rodarNoCanal(ctx, "", timeout, args...)
}

func (b *BackendHerdrAdapter) rodarNoCanal(ctx context.Context, canal string, timeout time.Duration, args ...string) ([]byte, error) {
	f := b.Ferramentas
	if timeout > 0 {
		f.Timeout = timeout
	}
	canal = strings.TrimSpace(canal)
	if canal == CanalPadraoHerdr {
		canal = ""
	}
	if canal != "" && canal != b.canalAtual() {
		var envExtra []string
		if strings.Contains(canal, "/") {
			envExtra = []string{"HERDR_SOCKET_PATH=" + canal}
		} else {
			envExtra = []string{"HERDR_SESSION=" + canal}
		}
		return f.RodarComEnv(ctx, envExtra, "herdr", args...)
	}
	return f.Rodar(ctx, "herdr", args...)
}

func (b *BackendHerdrAdapter) Abrir(ctx context.Context, op OpcoesAbrir) (ResultadoAbrir, error) {
	tab := strings.TrimSpace(op.Tab)
	cwd := strings.TrimSpace(op.Cwd)

	var paneID string
	if tab != "" {
		ws, paneNaTab, errTab := b.localizarTabHerdr(ctx, tab, op.Timeout)
		if errTab != nil {
			return ResultadoAbrir{}, mapearErroHerdr(errTab, op.Nome, "consultar abas")
		}
		if paneNaTab == "" {
			createArgs := []string{"tab", "create"}
			if ws != "" {
				createArgs = append(createArgs, "--workspace", ws)
			}
			createArgs = append(createArgs, "--label", tab, "--no-focus")
			if cwd != "" {
				createArgs = append(createArgs, "--cwd", cwd)
			}
			createArgs = appendEnvHerdr(createArgs, op.Env)
			outCreate, err := b.rodar(ctx, op.Timeout, createArgs...)
			if err != nil {
				return ResultadoAbrir{}, mapearErroHerdr(err, op.Nome, "criar aba")
			}
			paneID = extrairPaneIDHerdr(outCreate)
			if paneID == "" {
				return ResultadoAbrir{}, &ErroBackend{
					Codigo:   "erro_backend",
					Mensagem: "herdr tab create não retornou pane_id",
					Nativo:   strings.TrimSpace(string(outCreate)),
					ExitCode: ExitErroBackend,
				}
			}
		} else {
			splitArgs := []string{"pane", "split", paneNaTab, "--direction", "right", "--no-focus"}
			if cwd != "" {
				splitArgs = append(splitArgs, "--cwd", cwd)
			}
			splitArgs = appendEnvHerdr(splitArgs, op.Env)
			outSplit, err := b.rodar(ctx, op.Timeout, splitArgs...)
			if err != nil {
				return ResultadoAbrir{}, mapearErroHerdr(err, op.Nome, "criar pane")
			}
			paneID = extrairPaneIDHerdr(outSplit)
			if paneID == "" {
				return ResultadoAbrir{}, &ErroBackend{
					Codigo:   "erro_backend",
					Mensagem: "herdr pane split não retornou pane_id",
					Nativo:   strings.TrimSpace(string(outSplit)),
					ExitCode: ExitErroBackend,
				}
			}
		}
	} else {
		splitArgs := []string{"pane", "split", "--direction", "right", "--no-focus"}
		if cwd != "" {
			splitArgs = append(splitArgs, "--cwd", cwd)
		}
		splitArgs = appendEnvHerdr(splitArgs, op.Env)
		outSplit, err := b.rodar(ctx, op.Timeout, splitArgs...)
		if err != nil {
			return ResultadoAbrir{}, mapearErroHerdr(err, op.Nome, "criar pane")
		}
		paneID = extrairPaneIDHerdr(outSplit)
		if paneID == "" {
			return ResultadoAbrir{}, &ErroBackend{
				Codigo:   "erro_backend",
				Mensagem: "herdr pane split não retornou pane_id",
				Nativo:   strings.TrimSpace(string(outSplit)),
				ExitCode: ExitErroBackend,
			}
		}
	}

	var avisos []string
	if strings.TrimSpace(op.Rotulo) != "" {
		if _, errRen := b.rodar(ctx, 5*time.Second, "pane", "rename", paneID, strings.TrimSpace(op.Rotulo)); errRen != nil {
			avisos = append(avisos, fmt.Sprintf("não foi possível aplicar rótulo ao pane %s: %v", paneID, errRen))
		}
	}

	if strings.TrimSpace(op.Harness) != "" {
		startArgs := []string{"agent", "start", op.Nome, "--kind", NormalizarHarness(op.Harness), "--pane", paneID}
		if op.Timeout > 0 {
			startArgs = append(startArgs, "--timeout", fmt.Sprintf("%d", op.Timeout.Milliseconds()))
		}
		if len(op.Args) > 0 {
			startArgs = append(startArgs, "--")
			startArgs = append(startArgs, op.Args...)
		}
		if _, errStart := b.rodar(ctx, op.Timeout+5*time.Second, startArgs...); errStart != nil {
			return ResultadoAbrir{}, mapearErroHerdr(errStart, op.Nome, "iniciar agente")
		}
	}

	iniciado := b.agora().Format(time.RFC3339)
	w := WorkerInfo{
		Nome:         op.Nome,
		ID:           paneID,
		Estado:       EstadoIdle,
		Harness:      NormalizarHarness(op.Harness),
		Modelo:       op.Modelo,
		Esforco:      op.Esforco,
		Papel:        op.Papel,
		Alias:        op.Alias,
		Familia:      firstNonEmpty(op.Familia, InferirFamilia(op.Harness, op.Modelo)),
		Onda:         op.Onda,
		US:           op.US,
		Rodada:       op.Rodada,
		IniciadoEm:   iniciado,
		AtualizadoEm: iniciado,
	}
	return ResultadoAbrir{
		Worker:         w,
		CanalRuntime:   b.canalAtual(),
		LayoutAplicado: true,
		Tab:            strings.TrimSpace(op.Tab),
		Avisos:         avisos,
	}, nil
}

func (b *BackendHerdrAdapter) Enviar(ctx context.Context, op OpcoesEnviar) (ResultadoEnviar, error) {
	if strings.TrimSpace(op.Sessao) != "" {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrNaoSuportado,
			Codigo:   "nao_suportado",
			Mensagem: "o backend herdr não suporta garantia atômica de --sessao em `herdr agent prompt`",
			Dica:     "remova --sessao ou consulte `orq worker capacidades`",
			ExitCode: ExitNaoSuportado,
		}
	}

	st, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoEnviar{}, err
	}
	if st.Estado == EstadoBlocked {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrRecusadoBloqueado,
			Codigo:   "recusado_bloqueado",
			Mensagem: fmt.Sprintf("envio recusado: worker %q está em estado blocked", op.Alvo),
			Dica:     "inspecione a tela com `orq worker ler` e resolva o bloqueio com `orq worker tecla` antes de enviar",
			ExitCode: ExitRecusado,
		}
	}

	inicio := b.agora()
	args := []string{"agent", "prompt", firstNonEmpty(st.ID, op.Alvo), op.Texto}
	if op.EsperarTurno {
		args = append(args, "--wait")
	} else {
		args = append(args, "--wait", "--until", "working", "--until", "blocked")
	}
	if op.Timeout > 0 {
		args = append(args, "--timeout", fmt.Sprintf("%d", op.Timeout.Milliseconds()))
	}
	cmdTimeout := op.Timeout
	if cmdTimeout > 0 {
		cmdTimeout += 2 * time.Second
	}

	out, errSend := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, cmdTimeout, args...)
	dur := b.agora().Sub(inicio).Milliseconds()
	if dur < 0 {
		dur = 0
	}

	if errSend == nil {
		if code, msg := extrairErroJSONHerdr(out); code != "" {
			return b.tratarErroEnvioHerdr(ctx, op, st, inicio, dur, code, msg, 0)
		}
		w := st
		w.Estado = EstadoWorking
		if op.EsperarTurno {
			if atual, errGet := b.consultarAgenteHerdrComVinculo(ctx, firstNonEmpty(st.ID, op.Alvo), op.Vinculo); errGet == nil {
				w = atual
			}
		} else if est := extrairEstadoPromptHerdr(out); est != "" {
			w.Estado = est
		}
		w.AtualizadoEm = b.agora().Format(time.RFC3339)
		return ResultadoEnviar{
			Worker:            w,
			Sinal:             "entregue",
			ConfirmadoWorking: w.Estado == EstadoWorking,
			CodigoNativo:      "ok",
			EnviadoEm:         inicio.Format(time.RFC3339),
			DuracaoMs:         dur,
		}, nil
	}

	code, msg, status := extrairDetalhesFalhaHerdr(errSend)
	return b.tratarErroEnvioHerdr(ctx, op, st, inicio, dur, code, msg, status)
}

func (b *BackendHerdrAdapter) tratarErroEnvioHerdr(ctx context.Context, op OpcoesEnviar, st WorkerInfo, inicio time.Time, dur int64, code, msg string, exitStatus int) (ResultadoEnviar, error) {
	lc := strings.ToLower(strings.TrimSpace(code))
	lm := strings.ToLower(strings.TrimSpace(msg))
	if ehErroUsoHerdr(exitStatus, lc, lm) {
		return ResultadoEnviar{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: fmt.Sprintf("falha ao enviar prompt para %q no herdr", op.Alvo),
			Nativo:   msg,
			ExitCode: ExitErroBackend,
		}
	}
	if strings.Contains(lc, "blocked") || strings.Contains(lm, "agent_blocked") {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrRecusadoBloqueado,
			Codigo:   "recusado_bloqueado",
			Mensagem: fmt.Sprintf("envio recusado pelo herdr: worker %q está blocked", op.Alvo),
			Nativo:   msg,
			ExitCode: ExitRecusado,
		}
	}
	if strings.Contains(lc, "not_found") || strings.Contains(lm, "not_found") {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("worker %q não encontrado no herdr", op.Alvo),
			Nativo:   msg,
			ExitCode: ExitSumiu,
		}
	}
	if ehErroTimeoutEnvioHerdr(lc, lm) {
		// Nunca reenvia em timeout; consulta o estado atual uma vez.
		obsCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if atual, errGet := b.consultarAgenteHerdrComVinculo(obsCtx, firstNonEmpty(st.ID, op.Alvo), op.Vinculo); errGet == nil && atual.Estado == EstadoWorking {
			atual.AtualizadoEm = b.agora().Format(time.RFC3339)
			return ResultadoEnviar{
				Worker:            atual,
				Sinal:             "entregue_timeout",
				ConfirmadoWorking: true,
				CodigoNativo:      firstNonEmpty(code, "timeout"),
				EnviadoEm:         inicio.Format(time.RFC3339),
				DuracaoMs:         dur,
				Avisos:            []string{"timeout aguardando resposta do herdr, mas o worker confirmou estado working; nenhum reenvio foi feito"},
			}, nil
		}
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrNaoConfirmado,
			Codigo:   "nao_confirmado",
			Mensagem: fmt.Sprintf("timeout ao enviar prompt para %q sem confirmação de estado working", op.Alvo),
			Dica:     "não reenvie cegamente; leia a tela com `orq worker ler` e confira o estado",
			Nativo:   msg,
			ExitCode: ExitNaoConfirmado,
		}
	}
	return ResultadoEnviar{}, &ErroBackend{
		Codigo:   "erro_backend",
		Mensagem: fmt.Sprintf("falha ao enviar prompt para %q no herdr", op.Alvo),
		Nativo:   msg,
		ExitCode: ExitErroBackend,
	}
}

func (b *BackendHerdrAdapter) Tecla(ctx context.Context, op OpcoesTecla) (WorkerInfo, []string, error) {
	st, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return WorkerInfo{}, nil, err
	}
	alvo := firstNonEmpty(st.ID, op.Alvo)
	args := append([]string{"agent", "send-keys", alvo}, op.Teclas...)
	if _, err := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, op.Timeout, args...); err != nil {
		// Fallback para pane send-keys caso o alvo seja um pane sem agente registrado.
		argsPane := append([]string{"pane", "send-keys", alvo}, op.Teclas...)
		if _, errP := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, op.Timeout, argsPane...); errP != nil {
			return WorkerInfo{}, nil, mapearErroHerdr(errP, op.Alvo, "enviar teclas")
		}
	}
	st.AtualizadoEm = b.agora().Format(time.RFC3339)
	return st, nil, nil
}

func (b *BackendHerdrAdapter) Estado(ctx context.Context, op OpcoesEstado) (ResultadoEstado, error) {
	w, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoEstado{}, err
	}
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	res := ResultadoEstado{
		Worker: w,
		Canal:  firstNonEmpty(op.Vinculo.CanalRuntime, b.canalAtual()),
	}
	if op.ComFilhos && w.ID != "" {
		pid := b.obterPIDPaneHerdr(ctx, op.Vinculo.CanalRuntime, w.ID)
		res.PID = pid
		filhos := listarFilhosProc(b.ProcRaiz, pid)
		res.Filhos = filhos
		res.TemFilhos = len(filhos) > 0
	}
	return res, nil
}

func (b *BackendHerdrAdapter) Ler(ctx context.Context, op OpcoesLer) (ResultadoLer, error) {
	w, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoLer{}, err
	}
	alvo := firstNonEmpty(w.ID, op.Alvo)
	args := []string{"agent", "read", alvo}
	if op.Fonte == "recente" {
		linhas := op.Linhas
		if linhas <= 0 {
			linhas = 120
		}
		args = append(args, "--source", "recent-unwrapped", "--lines", fmt.Sprintf("%d", linhas))
	} else {
		args = append(args, "--source", "visible")
	}
	out, err := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, 10*time.Second, args...)
	if err != nil {
		// Fallback para pane read.
		argsPane := []string{"pane", "read", alvo}
		if op.Fonte == "recente" {
			linhas := op.Linhas
			if linhas <= 0 {
				linhas = 120
			}
			argsPane = append(argsPane, "--lines", fmt.Sprintf("%d", linhas))
		}
		out, err = b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, 10*time.Second, argsPane...)
		if err != nil {
			return ResultadoLer{}, mapearErroHerdr(err, op.Alvo, "ler saída")
		}
	}
	texto := extrairTextoLeituraHerdr(out)
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	return ResultadoLer{
		Worker: w,
		Fonte:  op.Fonte,
		Texto:  texto,
	}, nil
}

func (b *BackendHerdrAdapter) Renomear(ctx context.Context, op OpcoesRenomear) (ResultadoRenomear, error) {
	w, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoRenomear{}, err
	}
	alvo := firstNonEmpty(w.ID, op.Alvo)
	var avisos []string
	solicitadas := 0
	aplicadas := 0
	// R2: --rotulo altera apenas o rótulo visual do pane (pane rename), preservando
	// o nome lógico do agente (agent get) intacto para a chave na Central e validação B1.
	if strings.TrimSpace(op.Rotulo) != "" {
		solicitadas++
		rot := strings.TrimSpace(op.Rotulo)
		if _, errP := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, 5*time.Second, "pane", "rename", alvo, rot); errP != nil {
			avisos = append(avisos, fmt.Sprintf("pane rename falhou: %v", errP))
		} else {
			aplicadas++
		}
	}
	// S4: herdr pane report-metadata exige --source orq --token NAME=VALUE <PANE_ID>.
	for k, v := range op.Labels {
		solicitadas++
		if _, errM := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, 5*time.Second, "pane", "report-metadata", "--source", "orq", "--token", k+"="+v, alvo); errM != nil {
			avisos = append(avisos, fmt.Sprintf("metadata %s falhou: %v", k, errM))
		} else {
			aplicadas++
		}
	}
	if solicitadas > 0 && aplicadas == 0 {
		return ResultadoRenomear{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: fmt.Sprintf("nenhuma alteração solicitada pôde ser aplicada ao worker %q no herdr", op.Alvo),
			Nativo:   strings.Join(avisos, "; "),
			ExitCode: ExitErroBackend,
		}
	}
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	return ResultadoRenomear{
		Worker:         w,
		LayoutAplicado: aplicadas > 0,
		Avisos:         avisos,
	}, nil
}

func (b *BackendHerdrAdapter) Fechar(ctx context.Context, op OpcoesFechar) (ResultadoFechar, error) {
	w, err := b.consultarAgenteHerdrComVinculo(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoFechar{}, err
	}
	if !op.Forcar && (w.Estado == EstadoWorking || w.Estado == EstadoBlocked) {
		return ResultadoFechar{}, &ErroBackend{
			Base:     ErrRecusadoAtivo,
			Codigo:   "recusado_ativo",
			Mensagem: fmt.Sprintf("fechamento recusado: worker %q está em estado %s", op.Alvo, w.Estado),
			Dica:     "aguarde concluir ou passe --forcar para encerrar imediatamente",
			ExitCode: ExitRecusado,
		}
	}
	alvo := firstNonEmpty(w.ID, op.Alvo)
	if _, err := b.rodarNoCanal(ctx, op.Vinculo.CanalRuntime, 10*time.Second, "pane", "close", alvo); err != nil {
		return ResultadoFechar{}, mapearErroHerdr(err, op.Alvo, "fechar")
	}
	fim := b.agora().Format(time.RFC3339)
	w.Estado = EstadoDone
	w.EncerradoEm = fim
	w.AtualizadoEm = fim
	return ResultadoFechar{
		Worker:      w,
		EncerradoEm: fim,
	}, nil
}

func (b *BackendHerdrAdapter) Listar(ctx context.Context) (ResultadoListar, error) {
	out, err := b.rodar(ctx, 10*time.Second, "agent", "list")
	if err != nil {
		return ResultadoListar{}, mapearErroHerdr(err, "", "listar")
	}
	var resp struct {
		Result struct {
			Agents []herdrAgentRaw `json:"agents"`
		} `json:"result"`
		Agents []herdrAgentRaw `json:"agents"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return ResultadoListar{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "resposta inválida de herdr agent list",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	lista := resp.Result.Agents
	if len(lista) == 0 {
		lista = resp.Agents
	}
	workers := make([]WorkerInfo, 0, len(lista))
	for _, a := range lista {
		workers = append(workers, a.paraWorker(""))
	}
	return ResultadoListar{
		Workers:      workers,
		CanalRuntime: b.canalAtual(),
	}, nil
}

func (b *BackendHerdrAdapter) Capacidades(ctx context.Context) (Capacidades, []string, error) {
	out, err := b.rodar(ctx, 5*time.Second, "--version")
	if err != nil {
		return Capacidades{}, nil, mapearErroHerdr(err, "", "consultar versão")
	}
	return Capacidades{
		GarantiaSessao: false,
		LayoutVisual:   true,
		Filhos:         true,
		Teclas:         true,
		VersaoBackend:  strings.TrimSpace(string(out)),
	}, nil, nil
}

type herdrAgentRaw struct {
	PaneID      string `json:"pane_id"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	Kind        string `json:"kind"`
	AgentStatus string `json:"agent_status"`
	Status      string `json:"status"`
	SessionID   string `json:"session_id"`
	Session     string `json:"session"`
}

func (a herdrAgentRaw) paraWorker(alvoFallback string) WorkerInfo {
	id := firstNonEmpty(a.PaneID, a.ID)
	nome := firstNonEmpty(a.Name, alvoFallback, id)
	est := firstNonEmpty(a.AgentStatus, a.Status)
	return WorkerInfo{
		Nome:    nome,
		ID:      id,
		Estado:  NormalizarEstado(est),
		Sessao:  firstNonEmpty(a.SessionID, a.Session),
		Harness: NormalizarHarness(firstNonEmpty(a.Agent, a.Kind)),
	}
}

func (b *BackendHerdrAdapter) consultarAgenteHerdrComVinculo(ctx context.Context, alvo string, vinculo VinculoAlvo) (WorkerInfo, error) {
	out, err := b.rodarNoCanal(ctx, vinculo.CanalRuntime, 5*time.Second, "agent", "get", alvo)
	if err != nil {
		code, msg := extrairErroFalhaHerdr(err)
		if ehHerdrNotFound(code, msg) {
			return WorkerInfo{}, &ErroBackend{
				Base:     ErrSumiu,
				Codigo:   "sumiu",
				Mensagem: fmt.Sprintf("worker %q não encontrado no herdr", alvo),
				Nativo:   msg,
				ExitCode: ExitSumiu,
			}
		}
		return WorkerInfo{}, mapearErroHerdr(err, alvo, "consultar")
	}
	if code, msg := extrairErroJSONHerdr(out); code != "" {
		if ehHerdrNotFound(code, msg) {
			return WorkerInfo{}, &ErroBackend{
				Base:     ErrSumiu,
				Codigo:   "sumiu",
				Mensagem: fmt.Sprintf("worker %q não encontrado no herdr", alvo),
				Nativo:   msg,
				ExitCode: ExitSumiu,
			}
		}
		return WorkerInfo{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: fmt.Sprintf("herdr agent get retornou erro para %q", alvo),
			Nativo:   code + ": " + msg,
			ExitCode: ExitErroBackend,
		}
	}
	var resp struct {
		Result struct {
			Agent herdrAgentRaw `json:"agent"`
		} `json:"result"`
		Agent *herdrAgentRaw `json:"agent"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return WorkerInfo{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "resposta inválida de herdr agent get",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	ag := resp.Result.Agent
	if ag.PaneID == "" && ag.ID == "" && ag.Name == "" && resp.Agent != nil {
		ag = *resp.Agent
	}
	w := ag.paraWorker(alvo)
	if idEsp := strings.TrimSpace(vinculo.IDNativo); idEsp != "" && w.ID != idEsp {
		return WorkerInfo{}, &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("pane %s diverge do id_nativo esperado %s", w.ID, idEsp),
			ExitCode: ExitSumiu,
		}
	}
	if nomeEsp := strings.TrimSpace(vinculo.NomeEsperado); nomeEsp != "" && strings.TrimSpace(vinculo.IDNativo) != "" && w.Nome != nomeEsp {
		return WorkerInfo{}, &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("pane %s no destino pertence ao worker %q, não a %q", w.ID, w.Nome, nomeEsp),
			ExitCode: ExitSumiu,
		}
	}
	return w, nil
}

func (b *BackendHerdrAdapter) obterPIDPaneHerdr(ctx context.Context, canal, paneID string) int {
	out, err := b.rodarNoCanal(ctx, canal, 5*time.Second, "pane", "process-info", "--pane", paneID)
	if err != nil {
		return 0
	}
	var resp struct {
		Result struct {
			PID      int `json:"pid"`
			ShellPID int `json:"shell_pid"`
		} `json:"result"`
		PID      int `json:"pid"`
		ShellPID int `json:"shell_pid"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return 0
	}
	for _, p := range []int{resp.Result.PID, resp.Result.ShellPID, resp.PID, resp.ShellPID} {
		if p > 0 {
			return p
		}
	}
	return 0
}

// CanalPadraoHerdr é a forma canônica da sessão padrão do Herdr (sem HERDR_SOCKET_PATH nem
// HERDR_SESSION) na comparação de canais. O registro guarda "" para ela (compatível com os
// registros anteriores); normalizarCanalHerdr trata "" e CanalPadraoHerdr como o mesmo canal.
const CanalPadraoHerdr = "(padrao)"

func normalizarCanalHerdr(canal string) string {
	c := strings.TrimSpace(canal)
	if c == "" {
		return CanalPadraoHerdr
	}
	return c
}

func (b *BackendHerdrAdapter) envVar(k string) string {
	if b.Ferramentas.Env == nil {
		return ""
	}
	return strings.TrimSpace(b.Ferramentas.Env(k))
}

func (b *BackendHerdrAdapter) canalAtual() string {
	return firstNonEmpty(b.envVar("HERDR_SOCKET_PATH"), b.envVar("HERDR_SESSION"))
}

func appendEnvHerdr(args []string, env map[string]string) []string {
	if len(env) == 0 {
		return args
	}
	chaves := make([]string, 0, len(env))
	for k := range env {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	for _, k := range chaves {
		args = append(args, "--env", k+"="+env[k])
	}
	return args
}

func (b *BackendHerdrAdapter) localizarTabHerdr(ctx context.Context, tabLabel string, timeout time.Duration) (string, string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	out, err := b.rodar(ctx, timeout, "api", "snapshot")
	if err != nil {
		return "", "", err
	}
	var env struct {
		Result struct {
			Snapshot struct {
				FocusedWorkspaceID string `json:"focused_workspace_id"`
				Workspaces         []struct {
					WorkspaceID string `json:"workspace_id"`
				} `json:"workspaces"`
				Tabs []struct {
					TabID       string `json:"tab_id"`
					WorkspaceID string `json:"workspace_id"`
					Label       string `json:"label"`
				} `json:"tabs"`
				Panes []struct {
					PaneID      string `json:"pane_id"`
					WorkspaceID string `json:"workspace_id"`
					TabID       string `json:"tab_id"`
				} `json:"panes"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return "", "", &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "resposta inválida de herdr api snapshot",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	snap := env.Result.Snapshot

	ws := b.envVar("HERDR_WORKSPACE_ID")
	if ws == "" {
		if paneAtual := b.envVar("HERDR_PANE_ID"); paneAtual != "" {
			for _, pn := range snap.Panes {
				if pn.PaneID == paneAtual && strings.TrimSpace(pn.WorkspaceID) != "" {
					ws = strings.TrimSpace(pn.WorkspaceID)
					break
				}
			}
			if ws == "" {
				if cand, _, ok := strings.Cut(paneAtual, ":"); ok && cand != "" {
					for _, w := range snap.Workspaces {
						if w.WorkspaceID == cand {
							ws = cand
							break
						}
					}
				}
			}
		}
	}
	if ws == "" {
		ws = strings.TrimSpace(snap.FocusedWorkspaceID)
	}

	wsPorTab := make(map[string]string, len(snap.Panes))
	for _, pn := range snap.Panes {
		if pn.TabID != "" && pn.WorkspaceID != "" {
			wsPorTab[pn.TabID] = pn.WorkspaceID
		}
	}

	if ws == "" {
		// Sem HERDR_WORKSPACE_ID, HERDR_PANE_ID nem focused_workspace_id:
		// só resolve automaticamente se houver exatamente 1 workspace no snapshot.
		vistos := make(map[string]struct{})
		for _, w := range snap.Workspaces {
			if id := strings.TrimSpace(w.WorkspaceID); id != "" {
				vistos[id] = struct{}{}
			}
		}
		for _, pn := range snap.Panes {
			if id := strings.TrimSpace(pn.WorkspaceID); id != "" {
				vistos[id] = struct{}{}
			}
		}
		for _, tb := range snap.Tabs {
			tabWS := firstNonEmpty(strings.TrimSpace(tb.WorkspaceID), wsPorTab[tb.TabID])
			if tabWS == "" {
				if pref, _, ok := strings.Cut(tb.TabID, ":"); ok {
					tabWS = pref
				}
			}
			if tabWS != "" {
				vistos[tabWS] = struct{}{}
			}
		}
		if len(vistos) == 1 {
			for id := range vistos {
				ws = id
			}
		}
	}

	// Se o workspace alvo segue indefinido (ex.: múltiplos workspaces sem foco nem contexto),
	// não escolhe aba homônima de um workspace arbitrário.
	if ws == "" {
		return "", "", nil
	}

	var tabID string
	for _, tb := range snap.Tabs {
		if strings.TrimSpace(tb.Label) != tabLabel {
			continue
		}
		tabWS := firstNonEmpty(strings.TrimSpace(tb.WorkspaceID), wsPorTab[tb.TabID])
		if tabWS == "" {
			if pref, _, ok := strings.Cut(tb.TabID, ":"); ok {
				tabWS = pref
			}
		}
		if tabWS != ws {
			continue
		}
		tabID = tb.TabID
		break
	}
	if tabID == "" {
		return ws, "", nil
	}
	for _, pn := range snap.Panes {
		if pn.TabID != tabID {
			continue
		}
		if pn.WorkspaceID != "" && pn.WorkspaceID != ws {
			continue
		}
		if strings.TrimSpace(pn.PaneID) != "" {
			return ws, strings.TrimSpace(pn.PaneID), nil
		}
	}
	return ws, "", nil
}

func extrairPaneIDHerdr(out []byte) string {
	var resp struct {
		Result struct {
			PaneID string `json:"pane_id"`
			Pane   struct {
				PaneID string `json:"pane_id"`
				ID     string `json:"id"`
			} `json:"pane"`
			RootPane struct {
				PaneID string `json:"pane_id"`
				ID     string `json:"id"`
			} `json:"root_pane"`
		} `json:"result"`
		PaneID string `json:"pane_id"`
		ID     string `json:"id"`
	}
	if json.Unmarshal(out, &resp) == nil {
		if id := firstNonEmpty(
			resp.Result.PaneID,
			resp.Result.Pane.PaneID,
			resp.Result.Pane.ID,
			resp.Result.RootPane.PaneID,
			resp.Result.RootPane.ID,
			resp.PaneID,
			resp.ID,
		); id != "" {
			return id
		}
	}
	// Caso saia apenas o id em texto puro.
	s := strings.TrimSpace(string(out))
	if s != "" && !strings.ContainsAny(s, " \n\t{}") {
		return s
	}
	return ""
}

func extrairEstadoPromptHerdr(out []byte) string {
	var resp struct {
		Result struct {
			Status string `json:"status"`
			State  string `json:"state"`
			Agent  struct {
				AgentStatus string `json:"agent_status"`
				Status      string `json:"status"`
			} `json:"agent"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &resp) != nil {
		return ""
	}
	raw := firstNonEmpty(resp.Result.Agent.AgentStatus, resp.Result.Agent.Status, resp.Result.Status, resp.Result.State)
	if raw == "" {
		return ""
	}
	return NormalizarEstado(raw)
}

func extrairTextoLeituraHerdr(out []byte) string {
	var resp struct {
		Result struct {
			Text    string `json:"text"`
			Content string `json:"content"`
			Output  string `json:"output"`
		} `json:"result"`
		Text    string `json:"text"`
		Content string `json:"content"`
	}
	if json.Unmarshal(out, &resp) == nil {
		if t := firstNonEmpty(resp.Result.Text, resp.Result.Content, resp.Result.Output, resp.Text, resp.Content); t != "" {
			return t
		}
	}
	return string(out)
}

func extrairErroJSONHerdr(out []byte) (string, string) {
	var resp struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(out, &resp) == nil && resp.Error != nil {
		return resp.Error.Code, resp.Error.Message
	}
	return "", ""
}

func extrairDetalhesFalhaHerdr(err error) (string, string, int) {
	var f *enriquecer.Falha
	if errors.As(err, &f) {
		if c, m := extrairErroJSONHerdr(f.Saida); c != "" {
			return c, firstNonEmpty(m, f.Mensagem), f.Status
		}
		if c, m := extrairErroJSONHerdr(f.Erro); c != "" {
			return c, firstNonEmpty(m, f.Mensagem), f.Status
		}
		return f.Codigo, f.Mensagem, f.Status
	}
	return "", err.Error(), 0
}

func extrairErroFalhaHerdr(err error) (string, string) {
	c, m, _ := extrairDetalhesFalhaHerdr(err)
	return c, m
}

func ehErroUsoHerdr(exitStatus int, lc, lm string) bool {
	if exitStatus == 2 {
		return true
	}
	if strings.Contains(lm, "saiu com 2:") ||
		strings.Contains(lm, "requires --") ||
		strings.Contains(lm, "unexpected argument") ||
		strings.Contains(lm, "invalid value") ||
		strings.Contains(lm, "usage:") {
		return true
	}
	return lc == "bad_args" || lc == "invalid_arguments"
}

func ehErroTimeoutEnvioHerdr(lc, lm string) bool {
	if lc == "timeout" ||
		lc == enriquecer.ErrTempoEsgotado ||
		lc == "agent_prompt_stalled" ||
		strings.Contains(lc, "timeout") ||
		strings.Contains(lc, "stalled") {
		return true
	}
	return strings.Contains(lm, "agent_prompt_stalled")
}

func ehHerdrNotFound(code, msg string) bool {
	s := strings.ToLower(code + " " + msg)
	return strings.Contains(s, "not_found") || strings.Contains(s, "not found") || strings.Contains(s, "no such") || strings.Contains(s, "unknown agent") || strings.Contains(s, "unknown pane")
}

func mapearErroHerdr(err error, alvo, acao string) error {
	if err == nil {
		return nil
	}
	var eb *ErroBackend
	if errors.As(err, &eb) {
		return eb
	}
	code, msg := extrairErroFalhaHerdr(err)
	if ehHerdrNotFound(code, msg) {
		return &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("worker %q não encontrado no herdr", alvo),
			Nativo:   msg,
			ExitCode: ExitSumiu,
		}
	}
	return &ErroBackend{
		Codigo:   "erro_backend",
		Mensagem: fmt.Sprintf("falha ao %s worker %q no herdr", acao, alvo),
		Nativo:   firstNonEmpty(msg, err.Error()),
		ExitCode: ExitErroBackend,
	}
}
