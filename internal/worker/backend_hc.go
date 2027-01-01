package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	orqrt "github.com/BasisTI/orq/internal/runtime"
)

// BackendHCAdapter implementa Backend usando `hc` (`herdr-core`) via JSON-RPC
// (`internal/runtime.HerdrCore`), com degradação graciosa headless sem `herdr-app`.
type BackendHCAdapter struct {
	Core        *orqrt.HerdrCore
	Ferramentas enriquecer.Ferramentas
	ProcRaiz    string
	Now         func() time.Time
	// AplicarLayoutApp permite sobrescrever a integração visual com o herdr-app em testes.
	// Quando nil, usa detectarEChamarHerdrApp.
	AplicarLayoutApp func(ctx context.Context, acao string, terminalID, tab, rotulo string) error
	// HerdrAppDisponivel permite sobrescrever a detecção da GUI herdr-app em testes.
	HerdrAppDisponivel func(ctx context.Context) bool
	// ConectarSessao permite injetar conexões RPC por canal/sessão (HC_SESSION) em testes.
	ConectarSessao func(ctx context.Context, canal string) (*orqrt.ConexaoRPC, error)
}

var _ Backend = (*BackendHCAdapter)(nil)

func (b *BackendHCAdapter) Nome() string { return BackendHC }

func (b *BackendHCAdapter) agora() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

// CanalPadraoHC identifica explicitamente a sessão padrão do hc (sem HC_SESSION),
// distinguindo-a de um canal vazio/desconhecido gravado por falha (B1).
const CanalPadraoHC = "(padrao)"

func normalizarCanalHC(sessao string) string {
	s := strings.TrimSpace(sessao)
	if s == "" {
		return CanalPadraoHC
	}
	return s
}

func sessaoHCParaConexao(canal string) string {
	c := strings.TrimSpace(canal)
	if c == CanalPadraoHC {
		return ""
	}
	return c
}

func (b *BackendHCAdapter) abrirConn(ctx context.Context) (*orqrt.ConexaoRPC, error) {
	sess := ""
	if b.Core != nil {
		sess = b.Core.Sessao
	}
	return b.abrirConnParaSessao(ctx, sess, false)
}

func (b *BackendHCAdapter) abrirConnParaVinculo(ctx context.Context, v VinculoAlvo) (*orqrt.ConexaoRPC, error) {
	if v.DaCentral {
		// B1: registro da Central para HC exige comprovação completa de core_id, canal, id_nativo e nome.
		if strings.TrimSpace(v.CoreID) == "" || strings.TrimSpace(v.CanalRuntime) == "" || strings.TrimSpace(v.IDNativo) == "" || strings.TrimSpace(v.NomeEsperado) == "" {
			return nil, &ErroBackend{
				Base:     ErrSumiu,
				Codigo:   "sumiu",
				Mensagem: fmt.Sprintf("registro na Central incompleto para worker %q (core_id/canal ausentes); operação recusada", firstNonEmpty(v.NomeEsperado, v.IDNativo)),
				Dica:     "reabra o worker ou informe --backend diretamente no ambiente correto",
				ExitCode: ExitSumiu,
			}
		}
		return b.abrirConnParaSessao(ctx, sessaoHCParaConexao(v.CanalRuntime), true)
	}
	if strings.TrimSpace(v.CanalRuntime) != "" {
		return b.abrirConnParaSessao(ctx, sessaoHCParaConexao(v.CanalRuntime), true)
	}
	return b.abrirConn(ctx)
}

// abrirConnParaSessao conecta ao hc. Com explicita=true (canal vindo do vínculo, inclusive
// CanalPadraoHC convertido em ""), o `hc connect` não herda HC_SESSION nem HC_SOCKET do
// chamador: "" é de fato a sessão padrão e um nome vai só em --session (R3 Sério 1).
// Com explicita=false, segue o ambiente do chamador (Core.Sessao vem de HC_SESSION).
func (b *BackendHCAdapter) abrirConnParaSessao(ctx context.Context, sessao string, explicita bool) (*orqrt.ConexaoRPC, error) {
	if b.Core == nil {
		return nil, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "adaptador hc sem cliente HerdrCore configurado",
			ExitCode: ExitErroBackend,
		}
	}
	sessao = strings.TrimSpace(sessao)
	if b.ConectarSessao != nil {
		return b.ConectarSessao(ctx, sessao)
	}
	if b.Core.Conectar != nil {
		return b.Core.Conectar(ctx)
	}
	bin, err := b.Core.Ferramentas.Caminho("hc")
	if err != nil {
		return nil, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "binário hc não encontrado",
			Dica:     "instale o herdr-core (hc) ou defina ORQ_HC_BIN",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	abrir := orqrt.AbrirConexaoHC
	if explicita {
		abrir = orqrt.AbrirConexaoHCSessaoExplicita
	}
	conn, err := abrir(ctx, bin, sessao, b.Core.EnvExtra)
	if err != nil {
		return nil, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "não foi possível conectar ao herdr-core via hc connect",
			Dica:     "verifique se o herdr-core está em execução ou acessível",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	return conn, nil
}

func (b *BackendHCAdapter) temHerdrApp(ctx context.Context) bool {
	if b.HerdrAppDisponivel != nil {
		return b.HerdrAppDisponivel(ctx)
	}
	_, err := b.Ferramentas.Caminho("herdr-app")
	return err == nil
}

func (b *BackendHCAdapter) aplicarLayout(ctx context.Context, acao, terminalID, tab, rotulo string) (bool, string) {
	if b.AplicarLayoutApp != nil {
		if err := b.AplicarLayoutApp(ctx, acao, terminalID, tab, rotulo); err != nil {
			return false, fmt.Sprintf("herdr-app indisponível para %s: %v", acao, err)
		}
		return true, ""
	}
	if !b.temHerdrApp(ctx) {
		return false, "herdr-app não encontrado; executando em modo headless no herdr-core"
	}
	// Tenta acionar herdr-app se instalado; qualquer falha degrada em modo headless.
	args := []string{"focus", terminalID}
	if acao == "abrir" && strings.TrimSpace(tab) != "" {
		args = []string{"tab", "move", terminalID, "--tab", strings.TrimSpace(tab)}
	} else if acao == "renomear" && strings.TrimSpace(rotulo) != "" {
		args = []string{"rename", terminalID, strings.TrimSpace(rotulo)}
	}
	if _, err := b.Ferramentas.Rodar(ctx, "herdr-app", args...); err != nil {
		return false, fmt.Sprintf("herdr-app não respondeu (%s); operação mantida em modo headless", err.Error())
	}
	return true, ""
}

func (b *BackendHCAdapter) Abrir(ctx context.Context, op OpcoesAbrir) (ResultadoAbrir, error) {
	argv := montarArgvHC(op.Harness, op.Args)
	labels := map[string]string{
		"orq.worker": op.Nome,
	}
	if op.Harness != "" {
		labels["orq.harness"] = op.Harness
	}
	if op.Modelo != "" {
		labels["orq.modelo"] = op.Modelo
	}
	if op.Esforco != "" {
		labels["orq.esforco"] = op.Esforco
	}
	if op.Papel != "" {
		labels["orq.papel"] = op.Papel
	}
	if op.Alias != "" {
		labels["orq.alias"] = op.Alias
	}
	if op.US != "" {
		labels["orq.us"] = op.US
	}
	if op.Rodada > 0 {
		labels["orq.rodada"] = fmt.Sprintf("%d", op.Rodada)
	}
	if op.Onda > 0 {
		labels["orq.onda"] = fmt.Sprintf("%d", op.Onda)
	}
	if op.Rotulo != "" {
		labels["orq.rotulo"] = op.Rotulo
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if op.Timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, op.Timeout)
		defer cancel()
	}

	// S2: com --exigir-layout, verifica disponibilidade do herdr-app ANTES de iniciar o harness.
	if op.ExigirLayout && b.AplicarLayoutApp == nil && !b.temHerdrApp(callCtx) {
		return ResultadoAbrir{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "layout visual exigido (--exigir-layout), mas o herdr-app não está disponível",
			Dica:     "abra o herdr-app ou remova --exigir-layout para operar em modo headless no hc",
			ExitCode: ExitErroBackend,
		}
	}

	// B1: abre UMA única conexão para obter hello (CoreID) e executar terminal.run juntos,
	// garantindo identidade completa sem depender de uma segunda conexão após a criação.
	conn, err := b.abrirConn(callCtx)
	if err != nil {
		return ResultadoAbrir{}, err
	}
	defer conn.Fechar()

	var hello struct {
		Core struct {
			ID string `json:"id"`
		} `json:"core"`
	}
	if err := conn.Chamar(callCtx, "hello", map[string]any{}, &hello); err != nil {
		return ResultadoAbrir{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: fmt.Sprintf("falha ao identificar herdr-core antes de abrir worker %q", op.Nome),
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	coreID := strings.TrimSpace(hello.Core.ID)

	params := map[string]any{
		"argv":           argv,
		"outlive_parent": true,
		"no_notify":      true,
		"keep":           false,
		"rm":             false,
		"name":           op.Nome,
		"labels":         labels,
	}
	if strings.TrimSpace(op.Cwd) != "" {
		params["cwd"] = strings.TrimSpace(op.Cwd)
	}
	if len(op.Env) > 0 {
		params["env"] = op.Env
	}

	var rawRun struct {
		Address   string            `json:"address"`
		Name      string            `json:"name,omitempty"`
		PID       int64             `json:"pid,omitempty"`
		CreatedMs int64             `json:"created_ms,omitempty"`
		State     string            `json:"state"`
		Reason    string            `json:"reason,omitempty"`
		Identity  string            `json:"identity,omitempty"`
		Labels    map[string]string `json:"labels,omitempty"`
		Status    *struct {
			State string `json:"state"`
		} `json:"status,omitempty"`
		Reported bool `json:"reported"`
	}
	if err := conn.Chamar(callCtx, "terminal.run", params, &rawRun); err != nil {
		if orqrt.EhErroNomeTerminalHC(err) {
			return ResultadoAbrir{}, &ErroBackend{
				Codigo:   "uso",
				Mensagem: fmt.Sprintf("não foi possível abrir o worker %q: nome já em uso ou parâmetros inválidos", op.Nome),
				Dica:     "escolha outro nome ou feche o worker anterior com `orq worker fechar`",
				Nativo:   err.Error(),
				ExitCode: ExitUso,
			}
		}
		return ResultadoAbrir{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: fmt.Sprintf("falha ao iniciar worker %q no hc", op.Nome),
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	stRun := ""
	if rawRun.Status != nil {
		stRun = rawRun.Status.State
	}
	ti := orqrt.TerminalInfo{
		Address:   rawRun.Address,
		Name:      rawRun.Name,
		PID:       rawRun.PID,
		CreatedMs: rawRun.CreatedMs,
		State:     rawRun.State,
		Reason:    rawRun.Reason,
		Identity:  rawRun.Identity,
		Labels:    rawRun.Labels,
		Status:    stRun,
		Reported:  rawRun.Reported,
	}

	var avisos []string
	layoutAplicado := false
	precisaLayout := strings.TrimSpace(op.Tab) != "" || op.ExigirLayout
	if precisaLayout {
		okLayout, aviso := b.aplicarLayout(callCtx, "abrir", ti.Address, op.Tab, op.Rotulo)
		layoutAplicado = okLayout
		if aviso != "" {
			avisos = append(avisos, aviso)
		}
		if !okLayout && op.ExigirLayout {
			// S2: se a falha de layout ocorreu após a criação, encerra/remove o terminal recém-criado.
			b.limparTerminalOrfao(ctx, ti, coreID)
			return ResultadoAbrir{}, &ErroBackend{
				Codigo:   "erro_backend",
				Mensagem: "layout visual exigido (--exigir-layout), mas o herdr-app não está disponível",
				Dica:     "abra o herdr-app ou remova --exigir-layout para operar em modo headless no hc",
				Nativo:   aviso,
				ExitCode: ExitErroBackend,
			}
		}
	}

	iniciado := b.agora().Format(time.RFC3339)
	w := terminalParaWorker(ti, op.Nome)
	w.Harness = firstNonEmpty(op.Harness, w.Harness)
	w.Modelo = firstNonEmpty(op.Modelo, w.Modelo)
	w.Esforco = firstNonEmpty(op.Esforco, w.Esforco)
	w.Papel = firstNonEmpty(op.Papel, w.Papel)
	w.Alias = firstNonEmpty(op.Alias, w.Alias)
	w.Familia = firstNonEmpty(op.Familia, InferirFamilia(w.Harness, w.Modelo))
	w.Onda = op.Onda
	w.US = firstNonEmpty(op.US, w.US)
	w.Rodada = op.Rodada
	w.IniciadoEm = iniciado
	w.AtualizadoEm = iniciado

	return ResultadoAbrir{
		Worker:         w,
		CoreID:         coreID,
		CanalRuntime:   normalizarCanalHC(b.Core.Sessao),
		LayoutAplicado: layoutAplicado,
		Tab:            strings.TrimSpace(op.Tab),
		Avisos:         avisos,
	}, nil
}

func (b *BackendHCAdapter) Enviar(ctx context.Context, op OpcoesEnviar) (ResultadoEnviar, error) {
	// Com --sessao: hc não garante atomicidade de sessão em terminal.send -> falha fechada (exit 6).
	if strings.TrimSpace(op.Sessao) != "" {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrNaoSuportado,
			Codigo:   "nao_suportado",
			Mensagem: "o backend hc não suporta garantia atômica de --sessao no envio",
			Dica:     "remova --sessao ou consulte `orq worker capacidades` antes de exigir garantia_sessao",
			ExitCode: ExitNaoSuportado,
		}
	}

	conn, err := b.abrirConnParaVinculo(ctx, op.Vinculo)
	if err != nil {
		return ResultadoEnviar{}, err
	}
	defer conn.Fechar()

	ti, err := b.obterTerminalValidadoConn(ctx, conn, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoEnviar{}, err
	}
	estadoAtual := estadoDeTerminalHC(ti)
	if estadoAtual == EstadoBlocked {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrRecusadoBloqueado,
			Codigo:   "recusado_bloqueado",
			Mensagem: fmt.Sprintf("envio recusado: worker %q está em estado blocked", op.Alvo),
			Dica:     "inspecione a tela com `orq worker ler` e resolva o bloqueio com `orq worker tecla` antes de enviar",
			ExitCode: ExitRecusado,
		}
	}

	inicio := b.agora()
	callCtx := ctx
	var cancel context.CancelFunc
	if op.Timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, op.Timeout)
		defer cancel()
	}

	params := map[string]any{
		"terminal": ti.Address,
		"text":     op.Texto,
	}
	if op.EsperarTurno {
		params["wait"] = true
		if op.Timeout > 0 {
			secs := int(op.Timeout.Seconds())
			if secs <= 0 {
				secs = 1
			}
			params["timeout"] = secs
		}
	}

	var resp map[string]any
	errSend := conn.Chamar(callCtx, "terminal.send", params, &resp)
	dur := b.agora().Sub(inicio).Milliseconds()
	if dur < 0 {
		dur = 0
	}

	if errSend == nil {
		w := terminalParaWorker(ti, op.Alvo)
		w.Estado = EstadoWorking
		if op.EsperarTurno {
			if atual, errGet := b.obterTerminalValidadoConn(ctx, conn, ti.Address, op.Vinculo); errGet == nil {
				w = terminalParaWorker(atual, op.Alvo)
			}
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

	if ehErroHCBlocked(errSend) {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrRecusadoBloqueado,
			Codigo:   "recusado_bloqueado",
			Mensagem: fmt.Sprintf("envio recusado pelo hc: worker %q está blocked", op.Alvo),
			Nativo:   errSend.Error(),
			ExitCode: ExitRecusado,
		}
	}
	if ehErroHCNotFound(errSend) {
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("worker %q não encontrado no hc", op.Alvo),
			Nativo:   errSend.Error(),
			ExitCode: ExitSumiu,
		}
	}

	// Em timeout: NUNCA reenvia. Inspeciona o estado atual uma vez para distinguir
	// `entregue_timeout` (confirmado working) de `nao_confirmado` (exit 5).
	if ehTimeout(callCtx, errSend) {
		obsCtx, cancelObs := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelObs()
		if atual, errGet := b.obterTerminalValidado(obsCtx, ti.Address, op.Vinculo); errGet == nil {
			est := estadoDeTerminalHC(atual)
			w := terminalParaWorker(atual, op.Alvo)
			w.AtualizadoEm = b.agora().Format(time.RFC3339)
			if est == EstadoWorking {
				return ResultadoEnviar{
					Worker:            w,
					Sinal:             "entregue_timeout",
					ConfirmadoWorking: true,
					CodigoNativo:      "timeout",
					EnviadoEm:         inicio.Format(time.RFC3339),
					DuracaoMs:         dur,
					Avisos:            []string{"timeout aguardando resposta do hc, mas o worker confirmou estado working; nenhum reenvio foi feito"},
				}, nil
			}
		}
		return ResultadoEnviar{}, &ErroBackend{
			Base:     ErrNaoConfirmado,
			Codigo:   "nao_confirmado",
			Mensagem: fmt.Sprintf("timeout ao enviar prompt para %q sem confirmação de estado working", op.Alvo),
			Dica:     "não reenvie cegamente; leia a tela com `orq worker ler` e confira o estado antes de decidir",
			Nativo:   errSend.Error(),
			ExitCode: ExitNaoConfirmado,
		}
	}

	return ResultadoEnviar{}, &ErroBackend{
		Codigo:   "erro_backend",
		Mensagem: fmt.Sprintf("falha ao enviar prompt para %q no hc", op.Alvo),
		Nativo:   errSend.Error(),
		ExitCode: ExitErroBackend,
	}
}

func (b *BackendHCAdapter) Tecla(ctx context.Context, op OpcoesTecla) (WorkerInfo, []string, error) {
	conn, err := b.abrirConnParaVinculo(ctx, op.Vinculo)
	if err != nil {
		return WorkerInfo{}, nil, err
	}
	defer conn.Fechar()

	ti, err := b.obterTerminalValidadoConn(ctx, conn, op.Alvo, op.Vinculo)
	if err != nil {
		return WorkerInfo{}, nil, err
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if op.Timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, op.Timeout)
		defer cancel()
	}

	if len(op.Teclas) == 1 && op.Teclas[0] == "ctrl+c" {
		if err := conn.Chamar(callCtx, "terminal.interrupt", map[string]any{"terminal": ti.Address}, nil); err != nil {
			// Fallback para terminal.keys caso o servidor fake/versão só implemente terminal.keys.
			if errK := conn.Chamar(callCtx, "terminal.keys", map[string]any{"terminal": ti.Address, "keys": op.Teclas}, nil); errK != nil {
				return WorkerInfo{}, nil, mapearErroHC(errK, op.Alvo, "enviar tecla")
			}
		}
	} else {
		if err := conn.Chamar(callCtx, "terminal.keys", map[string]any{"terminal": ti.Address, "keys": op.Teclas}, nil); err != nil {
			return WorkerInfo{}, nil, mapearErroHC(err, op.Alvo, "enviar teclas")
		}
	}

	w := terminalParaWorker(ti, op.Alvo)
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	return w, nil, nil
}

func (b *BackendHCAdapter) Estado(ctx context.Context, op OpcoesEstado) (ResultadoEstado, error) {
	ti, err := b.obterTerminalValidado(ctx, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoEstado{}, err
	}
	w := terminalParaWorker(ti, op.Alvo)
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	res := ResultadoEstado{
		Worker: w,
		Canal:  firstNonEmpty(op.Vinculo.CanalRuntime, b.Core.Sessao),
		PID:    int(ti.PID),
	}
	if op.ComFilhos {
		filhos := listarFilhosProc(b.ProcRaiz, int(ti.PID))
		res.Filhos = filhos
		res.TemFilhos = len(filhos) > 0
	}
	return res, nil
}

func (b *BackendHCAdapter) Ler(ctx context.Context, op OpcoesLer) (ResultadoLer, error) {
	conn, err := b.abrirConnParaVinculo(ctx, op.Vinculo)
	if err != nil {
		return ResultadoLer{}, err
	}
	defer conn.Fechar()

	ti, err := b.obterTerminalValidadoConn(ctx, conn, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoLer{}, err
	}

	linhas := 0
	if op.Fonte == "recente" {
		linhas = op.Linhas
		if linhas <= 0 {
			linhas = 120
		}
	}
	var resp struct {
		Text       string `json:"text"`
		Screen     string `json:"screen"`
		Incomplete bool   `json:"incomplete"`
		Why        string `json:"why"`
	}
	if err := conn.Chamar(ctx, "terminal.read", map[string]any{"terminal": ti.Address, "lines": linhas}, &resp); err != nil {
		return ResultadoLer{}, mapearErroHC(err, op.Alvo, "ler saída")
	}
	texto := resp.Text
	if texto == "" {
		texto = resp.Screen
	}
	incompleto := resp.Incomplete
	motivo := strings.TrimSpace(resp.Why)
	// No protocolo real do hc 0.1.23, histórico em estado working/blocked/error retorna só a tela
	// marcado como incomplete; se o servidor não preencheu explicitamente, propaga o motivo.
	est := estadoDeTerminalHC(ti)
	if op.Fonte == "recente" && !incompleto && (est == EstadoWorking || est == EstadoBlocked || est == EstadoError) {
		incompleto = true
		if motivo == "" {
			motivo = est
		}
	}
	w := terminalParaWorker(ti, op.Alvo)
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	return ResultadoLer{
		Worker:           w,
		Fonte:            op.Fonte,
		Texto:            texto,
		Incompleto:       incompleto,
		MotivoIncompleto: motivo,
	}, nil
}

func (b *BackendHCAdapter) Renomear(ctx context.Context, op OpcoesRenomear) (ResultadoRenomear, error) {
	conn, err := b.abrirConnParaVinculo(ctx, op.Vinculo)
	if err != nil {
		return ResultadoRenomear{}, err
	}
	defer conn.Fechar()

	ti, err := b.obterTerminalValidadoConn(ctx, conn, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoRenomear{}, err
	}
	labels := map[string]string{}
	for k, v := range op.Labels {
		labels[k] = v
	}
	if strings.TrimSpace(op.Rotulo) != "" {
		labels["orq.rotulo"] = strings.TrimSpace(op.Rotulo)
	}
	if len(labels) > 0 {
		if err := conn.Chamar(ctx, "terminal.label", map[string]any{
			"terminal": ti.Address,
			"labels":   labels,
		}, nil); err != nil {
			return ResultadoRenomear{}, mapearErroHC(err, op.Alvo, "renomear")
		}
	}
	var avisos []string
	layoutAplicado := false
	if strings.TrimSpace(op.Rotulo) != "" {
		okLayout, aviso := b.aplicarLayout(ctx, "renomear", ti.Address, "", op.Rotulo)
		layoutAplicado = okLayout
		if aviso != "" {
			avisos = append(avisos, aviso)
		}
	}
	w := terminalParaWorker(ti, op.Alvo)
	w.AtualizadoEm = b.agora().Format(time.RFC3339)
	return ResultadoRenomear{
		Worker:         w,
		LayoutAplicado: layoutAplicado,
		Avisos:         avisos,
	}, nil
}

func (b *BackendHCAdapter) Fechar(ctx context.Context, op OpcoesFechar) (ResultadoFechar, error) {
	conn, err := b.abrirConnParaVinculo(ctx, op.Vinculo)
	if err != nil {
		return ResultadoFechar{}, err
	}
	defer conn.Fechar()

	ti, err := b.obterTerminalValidadoConn(ctx, conn, op.Alvo, op.Vinculo)
	if err != nil {
		return ResultadoFechar{}, err
	}
	est := estadoDeTerminalHC(ti)
	if !op.Forcar && (est == EstadoWorking || est == EstadoBlocked) {
		return ResultadoFechar{}, &ErroBackend{
			Base:     ErrRecusadoAtivo,
			Codigo:   "recusado_ativo",
			Mensagem: fmt.Sprintf("fechamento recusado: worker %q está em estado %s", op.Alvo, est),
			Dica:     "aguarde concluir ou passe --forcar para encerrar imediatamente",
			ExitCode: ExitRecusado,
		}
	}

	if ti.State != "finished" {
		if err := conn.Chamar(ctx, "terminal.kill", map[string]any{"terminal": ti.Address}, nil); err != nil {
			return ResultadoFechar{}, mapearErroHC(err, op.Alvo, "encerrar")
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			atual, errGet := b.obterTerminalConn(ctx, conn, ti.Address)
			if errGet != nil {
				// Se já sumiu após kill, consideramos encerrado.
				if errors.Is(errGet, ErrSumiu) {
					w := terminalParaWorker(ti, op.Alvo)
					w.Estado = EstadoDone
					fim := b.agora().Format(time.RFC3339)
					w.EncerradoEm = fim
					w.AtualizadoEm = fim
					return ResultadoFechar{Worker: w, EncerradoEm: fim}, nil
				}
				break
			}
			if atual.State == "finished" {
				break
			}
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-ctx.Done():
				return ResultadoFechar{}, ctx.Err()
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	if err := conn.Chamar(ctx, "terminal.rm", map[string]any{"terminal": ti.Address}, nil); err != nil {
		if !ehErroHCNotFound(err) {
			return ResultadoFechar{}, mapearErroHC(err, op.Alvo, "remover")
		}
	}

	fim := b.agora().Format(time.RFC3339)
	w := terminalParaWorker(ti, op.Alvo)
	w.Estado = EstadoDone
	w.EncerradoEm = fim
	w.AtualizadoEm = fim
	return ResultadoFechar{
		Worker:      w,
		EncerradoEm: fim,
	}, nil
}

func (b *BackendHCAdapter) Listar(ctx context.Context) (ResultadoListar, error) {
	conn, err := b.abrirConn(ctx)
	if err != nil {
		return ResultadoListar{}, err
	}
	defer conn.Fechar()

	var hello struct {
		Core struct {
			ID string `json:"id"`
		} `json:"core"`
	}
	if err := conn.Chamar(ctx, "hello", map[string]any{}, &hello); err != nil {
		return ResultadoListar{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "falha ao identificar herdr-core na listagem",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	var res struct {
		Terminals []struct {
			Address   string            `json:"address"`
			Name      string            `json:"name,omitempty"`
			PID       int64             `json:"pid,omitempty"`
			CreatedMs int64             `json:"created_ms,omitempty"`
			State     string            `json:"state"`
			Reason    string            `json:"reason,omitempty"`
			Identity  string            `json:"identity,omitempty"`
			Labels    map[string]string `json:"labels,omitempty"`
			Status    *struct {
				State string `json:"state"`
			} `json:"status,omitempty"`
			Reported bool `json:"reported"`
		} `json:"terminals"`
	}
	if err := conn.Chamar(ctx, "terminal.list", map[string]any{"all": false}, &res); err != nil {
		return ResultadoListar{}, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "falha ao listar terminais no hc",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	out := make([]WorkerInfo, 0, len(res.Terminals))
	for _, raw := range res.Terminals {
		if strings.Contains(raw.Address, "/") {
			continue
		}
		st := ""
		if raw.Status != nil {
			st = raw.Status.State
		}
		ti := orqrt.TerminalInfo{
			Address:   raw.Address,
			Name:      raw.Name,
			PID:       raw.PID,
			CreatedMs: raw.CreatedMs,
			State:     raw.State,
			Reason:    raw.Reason,
			Identity:  raw.Identity,
			Labels:    raw.Labels,
			Status:    st,
			Reported:  raw.Reported,
		}
		out = append(out, terminalParaWorker(ti, ti.Name))
	}
	return ResultadoListar{
		Workers:      out,
		CoreID:       strings.TrimSpace(hello.Core.ID),
		CanalRuntime: normalizarCanalHC(b.Core.Sessao),
	}, nil
}

func (b *BackendHCAdapter) Capacidades(ctx context.Context) (Capacidades, []string, error) {
	info, err := b.Core.CoreInfo(ctx)
	if err != nil {
		return Capacidades{}, nil, &ErroBackend{
			Codigo:   "erro_backend",
			Mensagem: "falha ao consultar capacidades do hc",
			Nativo:   err.Error(),
			ExitCode: ExitErroBackend,
		}
	}
	layoutVisual := b.temHerdrApp(ctx)
	var avisos []string
	if !layoutVisual {
		avisos = append(avisos, "herdr-app não detectado; operações visuais degradam para modo headless")
	}
	return Capacidades{
		GarantiaSessao: false,
		LayoutVisual:   layoutVisual,
		Filhos:         true,
		Teclas:         true,
		VersaoBackend:  strings.TrimSpace(info.Version),
	}, avisos, nil
}

func (b *BackendHCAdapter) obterTerminalValidado(ctx context.Context, alvo string, vinculo VinculoAlvo) (orqrt.TerminalInfo, error) {
	conn, err := b.abrirConnParaVinculo(ctx, vinculo)
	if err != nil {
		return orqrt.TerminalInfo{}, err
	}
	defer conn.Fechar()
	return b.obterTerminalValidadoConn(ctx, conn, alvo, vinculo)
}

// obterTerminalValidadoConn valida core_id (quando vinculado), obtém o terminal na mesma conexão
// e exige correspondência exata de (nome, id_nativo) antes de qualquer consulta ou mutação (B1).
func (b *BackendHCAdapter) obterTerminalValidadoConn(ctx context.Context, conn *orqrt.ConexaoRPC, alvo string, vinculo VinculoAlvo) (orqrt.TerminalInfo, error) {
	if strings.TrimSpace(vinculo.CoreID) != "" {
		var hello struct {
			Core struct {
				ID string `json:"id"`
			} `json:"core"`
		}
		if err := conn.Chamar(ctx, "hello", map[string]any{}, &hello); err != nil {
			return orqrt.TerminalInfo{}, mapearErroHC(err, alvo, "validar core")
		}
		if strings.TrimSpace(hello.Core.ID) != strings.TrimSpace(vinculo.CoreID) {
			return orqrt.TerminalInfo{}, &ErroBackend{
				Base:     ErrSumiu,
				Codigo:   "sumiu",
				Mensagem: fmt.Sprintf("worker %q vinculado ao core %s, mas o destino respondeu core %s", firstNonEmpty(vinculo.NomeEsperado, alvo), vinculo.CoreID, hello.Core.ID),
				Dica:     "verifique HC_SESSION ou o vínculo do worker antes de operar",
				ExitCode: ExitSumiu,
			}
		}
	}
	ti, err := b.obterTerminalConn(ctx, conn, alvo)
	if err != nil {
		return orqrt.TerminalInfo{}, err
	}
	if idEsp := strings.TrimSpace(vinculo.IDNativo); idEsp != "" && ti.Address != idEsp {
		return orqrt.TerminalInfo{}, &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("terminal %s diverge do id_nativo esperado %s", ti.Address, idEsp),
			ExitCode: ExitSumiu,
		}
	}
	if nomeEsp := strings.TrimSpace(vinculo.NomeEsperado); nomeEsp != "" {
		nomeObs := firstNonEmpty(ti.Name, ti.Labels["orq.worker"])
		// Quando há vínculo explícito (IDNativo/CoreID) ou quando o terminal possui nome observável,
		// exige correspondência exata com NomeEsperado para nunca atuar em terminal homônimo (B1).
		if strings.TrimSpace(vinculo.IDNativo) != "" || strings.TrimSpace(vinculo.CoreID) != "" {
			if nomeObs != nomeEsp {
				return orqrt.TerminalInfo{}, &ErroBackend{
					Base:     ErrSumiu,
					Codigo:   "sumiu",
					Mensagem: fmt.Sprintf("terminal %s no destino pertence ao worker %q, não a %q", ti.Address, nomeObs, nomeEsp),
					ExitCode: ExitSumiu,
				}
			}
		} else if nomeObs != "" && nomeObs != nomeEsp && alvo != ti.Address {
			return orqrt.TerminalInfo{}, &ErroBackend{
				Base:     ErrSumiu,
				Codigo:   "sumiu",
				Mensagem: fmt.Sprintf("terminal %s pertence a %q, não a %q", ti.Address, nomeObs, nomeEsp),
				ExitCode: ExitSumiu,
			}
		}
	}
	return ti, nil
}

// limparTerminalOrfao encerra e remove um terminal recém-criado quando --exigir-layout falha (S2).
func (b *BackendHCAdapter) limparTerminalOrfao(ctx context.Context, ti orqrt.TerminalInfo, coreID string) {
	if ti.Address == "" {
		return
	}
	cleanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := b.abrirConn(cleanCtx)
	if err != nil {
		return
	}
	defer conn.Fechar()
	if coreID != "" {
		var hello struct {
			Core struct {
				ID string `json:"id"`
			} `json:"core"`
		}
		if err := conn.Chamar(cleanCtx, "hello", map[string]any{}, &hello); err != nil || hello.Core.ID != coreID {
			return
		}
	}
	atual, err := b.obterTerminalConn(cleanCtx, conn, ti.Address)
	if err != nil {
		return
	}
	if ti.PID > 0 && atual.PID > 0 && atual.PID != ti.PID {
		return
	}
	if atual.State != "finished" {
		_ = conn.Chamar(cleanCtx, "terminal.kill", map[string]any{"terminal": ti.Address}, nil)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			tNow, errGet := b.obterTerminalConn(cleanCtx, conn, ti.Address)
			if errGet != nil || tNow.State == "finished" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	_ = conn.Chamar(cleanCtx, "terminal.rm", map[string]any{"terminal": ti.Address}, nil)
}

func (b *BackendHCAdapter) obterTerminalConn(ctx context.Context, conn *orqrt.ConexaoRPC, addr string) (orqrt.TerminalInfo, error) {
	var raw struct {
		Address   string            `json:"address"`
		Name      string            `json:"name,omitempty"`
		PID       int64             `json:"pid,omitempty"`
		CreatedMs int64             `json:"created_ms,omitempty"`
		State     string            `json:"state"`
		Reason    string            `json:"reason,omitempty"`
		Identity  string            `json:"identity,omitempty"`
		Labels    map[string]string `json:"labels,omitempty"`
		Status    *struct {
			State string `json:"state"`
		} `json:"status,omitempty"`
		Reported bool `json:"reported"`
	}
	if err := conn.Chamar(ctx, "terminal.get", map[string]any{"terminal": addr}, &raw); err != nil {
		return orqrt.TerminalInfo{}, mapearErroHC(err, addr, "consultar")
	}
	st := ""
	if raw.Status != nil {
		st = raw.Status.State
	}
	return orqrt.TerminalInfo{
		Address:   raw.Address,
		Name:      raw.Name,
		PID:       raw.PID,
		CreatedMs: raw.CreatedMs,
		State:     raw.State,
		Reason:    raw.Reason,
		Identity:  raw.Identity,
		Labels:    raw.Labels,
		Status:    st,
		Reported:  raw.Reported,
	}, nil
}

func estadoDeTerminalHC(t orqrt.TerminalInfo) string {
	if strings.EqualFold(t.State, "finished") {
		switch strings.ToLower(strings.TrimSpace(t.Reason)) {
		case "killed", "holder_lost", "error", "failed":
			return EstadoError
		default:
			return EstadoDone
		}
	}
	if t.Status != "" {
		return NormalizarEstado(t.Status)
	}
	if strings.EqualFold(t.Reason, "spawn_pending") {
		return EstadoWorking
	}
	return EstadoDesconhecido
}

func terminalParaWorker(t orqrt.TerminalInfo, nomeFallback string) WorkerInfo {
	nome := strings.TrimSpace(t.Name)
	if nome == "" {
		nome = strings.TrimSpace(t.Labels["orq.worker"])
	}
	if nome == "" {
		nome = strings.TrimSpace(nomeFallback)
	}
	if nome == "" {
		nome = t.Address
	}
	w := WorkerInfo{
		Nome:    nome,
		ID:      t.Address,
		Estado:  estadoDeTerminalHC(t),
		Harness: firstNonEmpty(t.Labels["orq.harness"], t.Identity),
		Modelo:  t.Labels["orq.modelo"],
		Esforco: t.Labels["orq.esforco"],
		Papel:   t.Labels["orq.papel"],
		Alias:   t.Labels["orq.alias"],
		US:      t.Labels["orq.us"],
	}
	if r := t.Labels["orq.rodada"]; r != "" {
		var n int
		if _, err := fmt.Sscanf(r, "%d", &n); err == nil {
			w.Rodada = n
		}
	}
	if o := t.Labels["orq.onda"]; o != "" {
		var n int64
		if _, err := fmt.Sscanf(o, "%d", &n); err == nil {
			w.Onda = n
		}
	}
	if t.CreatedMs > 0 {
		w.IniciadoEm = time.UnixMilli(t.CreatedMs).UTC().Format(time.RFC3339)
	}
	return w
}

func montarArgvHC(harness string, args []string) []string {
	h := strings.TrimSpace(harness)
	if h == "" {
		if len(args) > 0 {
			return append([]string(nil), args...)
		}
		return []string{"sh"}
	}
	out := make([]string, 0, 1+len(args))
	out = append(out, NormalizarHarness(h))
	out = append(out, args...)
	return out
}

func ehErroHCNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not_found") || strings.Contains(msg, "not found") || strings.Contains(msg, "no such terminal") || strings.Contains(msg, "unknown terminal")
}

func ehErroHCBlocked(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "blocked")
}

func ehTimeout(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded")
}

func mapearErroHC(err error, alvo, acao string) error {
	if err == nil {
		return nil
	}
	var eb *ErroBackend
	if errors.As(err, &eb) {
		return eb
	}
	if ehErroHCNotFound(err) {
		return &ErroBackend{
			Base:     ErrSumiu,
			Codigo:   "sumiu",
			Mensagem: fmt.Sprintf("worker %q não encontrado no hc", alvo),
			Nativo:   err.Error(),
			ExitCode: ExitSumiu,
		}
	}
	return &ErroBackend{
		Codigo:   "erro_backend",
		Mensagem: fmt.Sprintf("falha ao %s worker %q no hc", acao, alvo),
		Nativo:   err.Error(),
		ExitCode: ExitErroBackend,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// _ evita import não utilizado caso json seja necessário em extensões futuras.
var _ = json.Valid
