package despacho

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/runtime"
)

// ExecHerdrCore implementa HerdrAdapter para ondas com runtime=herdr-core (D4 + D5 + A1–A5):
//   - Não manipula abas/splits no herdr-app (D4);
//   - Lança workers via RPC terminal.run com env (#162), labels orq.*, outlive_parent=true,
//     no_notify=true, keep=false, rm=false (A3 + A5);
//   - Reconcilia resposta perdida por label orq.tentativa_id, retendo reserva em lista vazia,
//     múltiplos candidatos ou spawn_pending sem conclusão (A5);
//   - Trata status OSC 7501 ausente (reported=false) como inconclusivo (A5);
//   - Entrega prompts apenas via receptor dedicado com canal exclusivo (A1 + A2).
//
// IdentidadeMissaoHC reúne os atributos autoritativos da missão esperados para um worker
// no herdr-core (US #180 R3 / classe identidade_destino). Toda adoção, retomada, reconciliação
// de start perdido, consulta de estado e envio de prompt passam por ela.
type IdentidadeMissaoHC struct {
	TentativaID string // orq.tentativa_id
	CoreID      string // orq.core_id / workspace esperado
	OndaID      string // orq.onda
	US          string // orq.us
	Papel       string // orq.papel
	Rodada      string // orq.rodada
	Agente      string // orq.agente (nunca confiar em t.Name de exibição)
	Harness     string // orq.harness (normalizado via kindDoHarness)
	WorktreeDir string // cwd esperado quando informado
	PaneID      string // pane já vinculado, quando houver vínculo prévio
}

// ErroIdentidadeMissao classifica violações da identidade autoritativa da missão para que
// o despacho devolva o código de conflito/recusa adequado antes de persistir ou enviar.
type ErroIdentidadeMissao struct {
	Codigo string // candidatos_multiplos | sessao_alterada | harness_divergente | cwd_divergente | pane_divergente | agente_ocupado | destino_invalido
	Causa  string
}

func (e *ErroIdentidadeMissao) Error() string { return e.Codigo + ": " + e.Causa }

type ExecHerdrCore struct {
	Core         *runtime.HerdrCore
	EnvWorker    map[string]string // AI_MEMORY_SESSION_ORIGIN, AI_MEMORY_AUTO_HANDOFF, TMPDIR, GLAB_CONFIG_DIR
	LabelsBase   map[string]string // orq.tentativa_id, orq.onda, orq.us, orq.papel, orq.rodada
	Cwd          string
	Parent       string
	Vinculo      *central.VinculoInstancia // receptor da instância do worker, quando ativo
	ChaveEnvio   string
	OrqBin       string // caminho do binário orq para encapsular worker com `orq runtime receptor` (B3/B4)
	UsarReceptor bool   // quando true (e OrqBin+DirEstado presentes), lança worker sob `orq runtime receptor`
	PrefixoAck   string // prefixo de ACK atribuível passado a `orq runtime receptor --prefixo-ack`

	// Missao guarda a identidade autoritativa da missão firmada antes do Snapshot (US #180 R3).
	Missao *IdentidadeMissaoHC

	// ultimoTerminal guarda o último terminal resolvido para este worker, permitindo reconstituir
	// o vínculo do receptor na retomada por uma nova instância de ExecHerdrCore (B3 R4).
	ultimoTerminal *runtime.TerminalInfo
}

var _ HerdrAdapter = (*ExecHerdrCore)(nil)

func (e *ExecHerdrCore) Snapshot(ctx context.Context) (HerdrSnapshot, error) {
	info, err := e.Core.CoreInfo(ctx)
	if err != nil {
		return HerdrSnapshot{}, err
	}
	terms, err := e.Core.ListarTerminais(ctx, false)
	if err != nil {
		return HerdrSnapshot{}, err
	}
	snap := HerdrSnapshot{
		Workspaces: []HerdrWorkspace{{ID: info.CoreID, Label: info.CoreName}},
	}
	for _, t := range terms {
		nome := t.Labels["orq.agente"]
		if nome == "" {
			nome = t.Name
		}
		if nome == "" {
			nome = t.Address
		}
		st := t.Status
		if !t.OciosoComprovado() {
			// Status OSC 7501 ausente ou atividade desconhecida => inconclusivo (retém vaga, A5).
			st = "working"
		}
		snap.Panes = append(snap.Panes, HerdrPane{
			ID:          t.Address,
			WorkspaceID: info.CoreID,
			Label:       nome,
			CWD:         t.Cwd,
		})
		snap.Agents = append(snap.Agents, HerdrAgent{
			Name:        nome,
			PaneID:      t.Address,
			WorkspaceID: info.CoreID,
			Kind:        strings.TrimSpace(t.Labels["orq.harness"]),
			Status:      st,
			SessionID:   t.Labels["orq.tentativa_id"],
			Keep:        t.Keep,
		})
	}
	return snap, nil
}

// CriarTab não cria aba no herdr-app (D4: workers headless no core_id do coordenador).
func (e *ExecHerdrCore) CriarTab(_ context.Context, workspaceID, cwd, _ string, env map[string]string) (string, string, error) {
	if cwd != "" && e.Cwd == "" {
		e.Cwd = cwd
	}
	if len(env) > 0 {
		if e.EnvWorker == nil {
			e.EnvWorker = map[string]string{}
		}
		maps.Copy(e.EnvWorker, env)
	}
	return "", "headless:" + workspaceID, nil
}

// DividirPane não cria split no herdr-app (D4).
func (e *ExecHerdrCore) DividirPane(_ context.Context, _, _, cwd string, env map[string]string) (string, error) {
	if cwd != "" && e.Cwd == "" {
		e.Cwd = cwd
	}
	if len(env) > 0 {
		if e.EnvWorker == nil {
			e.EnvWorker = map[string]string{}
		}
		maps.Copy(e.EnvWorker, env)
	}
	return "headless", nil
}

func (e *ExecHerdrCore) RenomearPane(ctx context.Context, paneID, rotulo string) error {
	if strings.HasPrefix(paneID, "headless") || paneID == "" {
		return nil
	}
	return e.Core.Renomear(ctx, paneID, rotulo)
}

func (e *ExecHerdrCore) LerPaneVisivel(ctx context.Context, agente string) (string, error) {
	addr, err := e.resolverAddress(ctx, agente)
	if err != nil {
		return "", err
	}
	return e.Core.LerSaida(ctx, addr, 100)
}

func (e *ExecHerdrCore) SuportaSessao(ctx context.Context) (bool, error) {
	// Só tem garantia de sessão quando há receptor dedicado VIVO (A1): a sonda real no socket
	// exclusivo é sempre executada, mesmo com e.Vinculo já preenchido (B3 R4/R5).
	if e.Vinculo == nil || strings.TrimSpace(e.Vinculo.InstanciaReceptorID) == "" {
		if e.ultimoTerminal != nil {
			e.tentarRecuperarVinculo(ctx, *e.ultimoTerminal)
		} else if tent := strings.TrimSpace(e.LabelsBase["orq.tentativa_id"]); tent != "" && e.Core != nil {
			if t, err := e.resolverTerminal(ctx, tent); err == nil {
				e.tentarRecuperarVinculo(ctx, t)
			}
		}
	}
	if e.Vinculo == nil || strings.TrimSpace(e.Vinculo.InstanciaReceptorID) == "" {
		return false, nil
	}
	if e.Core == nil || strings.TrimSpace(e.Core.DirEstado) == "" {
		e.Vinculo = nil
		return false, nil
	}
	if e.ultimoTerminal != nil && strings.TrimSpace(e.Vinculo.PaneID) != "" &&
		strings.TrimSpace(e.ultimoTerminal.Address) != "" && e.ultimoTerminal.Address != e.Vinculo.PaneID {
		e.Vinculo = nil
		return false, nil
	}
	tentativaEsperada := ""
	if e.LabelsBase != nil {
		tentativaEsperada = strings.TrimSpace(e.LabelsBase["orq.tentativa_id"])
	}
	tentativa := tentativaEsperada
	if e.ultimoTerminal != nil {
		tentTerm := strings.TrimSpace(e.ultimoTerminal.Labels["orq.tentativa_id"])
		if tentativaEsperada != "" && tentTerm != tentativaEsperada {
			e.Vinculo = nil
			return false, nil
		}
		if tentativa == "" {
			tentativa = tentTerm
		}
	}
	if err := runtime.SondarReceptorTentativa(ctx, e.Core.DirEstado, e.Vinculo.InstanciaReceptorID, tentativa); err != nil {
		e.Vinculo = nil
		return false, nil
	}
	return true, nil
}

// tentarRecuperarVinculo valida o label orq.receptor_id do terminal com uma sonda viva no socket
// exclusivo no DirEstado (consulta real, nunca apenas stat) e contra core_id/pane_id/instância/
// tentativa esperada, reconstituindo e.Vinculo. Em ausência de resposta ou divergência, limpa
// e.Vinculo (B3 R4/R5 / US #180).
func (e *ExecHerdrCore) tentarRecuperarVinculo(ctx context.Context, t runtime.TerminalInfo) bool {
	if e.Core == nil {
		e.Vinculo = nil
		return false
	}
	inst := strings.TrimSpace(t.Labels["orq.receptor_id"])
	if inst == "" || strings.ContainsAny(inst, `/\`) || inst == "." || inst == ".." || strings.TrimSpace(e.Core.DirEstado) == "" {
		e.Vinculo = nil
		return false
	}
	tentTerm := strings.TrimSpace(t.Labels["orq.tentativa_id"])
	if e.LabelsBase != nil {
		if esperada := strings.TrimSpace(e.LabelsBase["orq.tentativa_id"]); esperada != "" && tentTerm != esperada {
			e.Vinculo = nil
			return false
		}
	}
	if err := runtime.SondarReceptorTentativa(ctx, e.Core.DirEstado, inst, tentTerm); err != nil {
		e.Vinculo = nil
		return false
	}
	info, err := e.Core.CoreInfo(ctx)
	if err != nil || strings.TrimSpace(info.CoreID) == "" {
		e.Vinculo = nil
		return false
	}
	if coreLabel := strings.TrimSpace(t.Labels["orq.core_id"]); coreLabel != "" && coreLabel != info.CoreID {
		e.Vinculo = nil
		return false
	}
	v := e.Vinculo
	if v != nil {
		if cur := strings.TrimSpace(v.CoreID); cur != "" && cur != info.CoreID {
			e.Vinculo = nil
			return false
		}
		if cur := strings.TrimSpace(v.PaneID); cur != "" && cur != t.Address {
			e.Vinculo = nil
			return false
		}
		if cur := strings.TrimSpace(v.InstanciaReceptorID); cur != "" && cur != inst {
			e.Vinculo = nil
			return false
		}
	} else {
		v = &central.VinculoInstancia{Runtime: central.RuntimeHerdrCore, CanalRuntime: e.Core.Sessao}
	}
	if v.Runtime == "" {
		v.Runtime = central.RuntimeHerdrCore
	}
	if v.CanalRuntime == "" {
		v.CanalRuntime = e.Core.Sessao
	}
	v.CoreID = info.CoreID
	v.PaneID = t.Address
	v.InstanciaReceptorID = inst
	v.InstanciaFingerprint = t.FingerprintJSON()
	e.Vinculo = v
	return true
}

// registrarTerminalResolvido guarda o terminal observado e recupera o vínculo do receptor
// apenas quando ainda não há vínculo ativo (retomada), validando socket e core_id/pane (B3 R4).
func (e *ExecHerdrCore) registrarTerminalResolvido(ctx context.Context, t runtime.TerminalInfo) {
	cp := t
	e.ultimoTerminal = &cp
	if e.Vinculo == nil || strings.TrimSpace(e.Vinculo.InstanciaReceptorID) == "" {
		e.tentarRecuperarVinculo(ctx, t)
	}
}

// StartAgente lança o worker headless via RPC terminal.run com env (#162) e flags A3.
// Em perda de resposta de terminal.run, reconcilia por label orq.tentativa_id; lista vazia,
// múltiplos candidatos ou spawn_pending sem conclusão retêm a reserva sem novo lançamento (A5).
func (e *ExecHerdrCore) StartAgente(ctx context.Context, kind, nome, _ string, args []string) (ResultadoStartHerdr, error) {
	argv := append([]string{kind}, args...)
	env := map[string]string{
		"AI_MEMORY_SESSION_ORIGIN": "automation",
		"AI_MEMORY_AUTO_HANDOFF":   "off",
	}
	maps.Copy(env, e.EnvWorker)

	coreID := ""
	if e.Core != nil {
		if info, errI := e.Core.CoreInfo(ctx); errI == nil {
			coreID = strings.TrimSpace(info.CoreID)
		}
	}
	instReceptor := ""
	if e.UsarReceptor && strings.TrimSpace(e.OrqBin) != "" && e.Core != nil && strings.TrimSpace(e.Core.DirEstado) != "" {
		if e.Vinculo != nil && strings.TrimSpace(e.Vinculo.InstanciaReceptorID) != "" {
			instReceptor = strings.TrimSpace(e.Vinculo.InstanciaReceptorID)
		} else {
			instReceptor = runtime.GerarInstanciaID()
		}
	}

	labels := map[string]string{}
	maps.Copy(labels, e.LabelsBase)
	if nome != "" {
		labels["orq.agente"] = nome
	}
	if strings.TrimSpace(kind) != "" {
		labels["orq.harness"] = strings.TrimSpace(kind)
	}
	tentativaID := strings.TrimSpace(labels["orq.tentativa_id"])
	if tentativaID == "" {
		tentativaID = strings.TrimSpace(e.ChaveEnvio)
		if tentativaID == "" {
			tentativaID = "tent-" + runtime.GerarInstanciaID()
		}
		labels["orq.tentativa_id"] = tentativaID
		if e.LabelsBase == nil {
			e.LabelsBase = map[string]string{}
		}
		e.LabelsBase["orq.tentativa_id"] = tentativaID
	}
	// B3 (R4): labels atribuíveis do worker/receptor (sem segredo nem token_envio).
	if instReceptor != "" {
		labels["orq.receptor_id"] = instReceptor
	}
	if coreID != "" {
		labels["orq.core_id"] = coreID
	}

	if instReceptor != "" {
		wrapper := []string{
			e.OrqBin, "runtime", "receptor",
			"--instancia", instReceptor,
			"--dir-estado", e.Core.DirEstado,
		}
		if tent := strings.TrimSpace(tentativaID); tent != "" {
			wrapper = append(wrapper, "--tentativa-id", tent)
		}
		if e.Vinculo != nil && e.Vinculo.ID > 0 {
			wrapper = append(wrapper, "--vinculo", fmt.Sprintf("%d", e.Vinculo.ID))
		}
		if strings.TrimSpace(e.PrefixoAck) != "" {
			wrapper = append(wrapper, "--prefixo-ack", e.PrefixoAck)
		}
		wrapper = append(wrapper, "--")
		argv = append(wrapper, argv...)
	}

	term, err := e.Core.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          argv,
		Cwd:           e.Cwd,
		Env:           env,
		Labels:        labels,
		Parent:        e.Parent,
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		// Resposta perdida de terminal.run: reconcilia por tentativa_id sem lançar novamente (A5).
		if tentativaID != "" {
			cands, rerr := e.Core.ReconciliarPorTentativa(ctx, tentativaID)
			if rerr != nil {
				return ResultadoStartHerdr{}, fmt.Errorf("resposta perdida de terminal.run e falha na reconciliação (reserva retida): %w", rerr)
			}
			switch len(cands) {
			case 0:
				return ResultadoStartHerdr{}, fmt.Errorf("resposta perdida de terminal.run com lista vazia para tentativa %s (reserva retida, sem novo lançamento)", tentativaID)
			case 1:
				if cands[0].Reason == "spawn_pending" {
					return ResultadoStartHerdr{}, fmt.Errorf("terminal %s ainda em spawn_pending para tentativa %s (reserva retida, sem novo lançamento)", cands[0].Address, tentativaID)
				}
				if errVal := e.ValidarTerminalMissao(ctx, cands[0], false); errVal != nil {
					return ResultadoStartHerdr{}, fmt.Errorf("candidato %s reconciliado após resposta perdida diverge da missão (reserva retida, sem novo lançamento): %w", cands[0].Address, errVal)
				}
				term = cands[0]
			default:
				return ResultadoStartHerdr{}, fmt.Errorf("múltiplos candidatos (%d) para tentativa %s após resposta perdida (reserva retida, sem novo lançamento)", len(cands), tentativaID)
			}
		} else {
			return ResultadoStartHerdr{}, err
		}
	}
	if term.Reason == "spawn_pending" {
		return ResultadoStartHerdr{}, fmt.Errorf("terminal %s em spawn_pending sem conclusão (reserva retida)", term.Address)
	}

	// B3 (R5): o vínculo com o receptor só é preenchido quando a sonda viva confirma que o
	// socket exclusivo responde pela instância (e tentativa quando conhecida). Se o prazo vencer
	// sem resposta viva, e.Vinculo permanece nil e o start retorna erro claro.
	vinculoPre := e.Vinculo
	if instReceptor != "" {
		vivo := false
		limite := time.Now().Add(3 * time.Second)
		for {
			if errSonda := runtime.SondarReceptorTentativa(ctx, e.Core.DirEstado, instReceptor, tentativaID); errSonda == nil {
				vivo = true
				break
			}
			if ctx.Err() != nil || time.Now().After(limite) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !vivo {
			e.Vinculo = nil
			return ResultadoStartHerdr{}, fmt.Errorf("receptor dedicado da instância %s indisponível após start headless (socket não respondeu à sonda viva)", instReceptor)
		}
	}
	if instReceptor != "" || vinculoPre != nil {
		v := vinculoPre
		if v == nil {
			v = &central.VinculoInstancia{
				Runtime:      central.RuntimeHerdrCore,
				CanalRuntime: e.Core.Sessao,
			}
		}
		if v.Runtime == "" {
			v.Runtime = central.RuntimeHerdrCore
		}
		if v.CanalRuntime == "" {
			v.CanalRuntime = e.Core.Sessao
		}
		if v.CoreID == "" {
			if coreID != "" {
				v.CoreID = coreID
			} else if info, errI := e.Core.CoreInfo(ctx); errI == nil {
				v.CoreID = info.CoreID
			}
		}
		if term.Address != "" {
			v.PaneID = term.Address
		}
		if instReceptor != "" {
			v.InstanciaReceptorID = instReceptor
		}
		if fp := term.FingerprintJSON(); fp != "" {
			v.InstanciaFingerprint = fp
		}
		e.Vinculo = v
	}
	cpTerm := term
	e.ultimoTerminal = &cpTerm

	out := ResultadoStartHerdr{
		Sinal:  "iniciado",
		Resumo: fmt.Sprintf("worker %s iniciado headless em %s", nome, term.Address),
	}
	out.Resultados = append(out.Resultados, struct {
		Nome     string `json:"nome"`
		Pane     string `json:"pane"`
		OK       bool   `json:"ok"`
		Codigo   string `json:"codigo"`
		Mensagem string `json:"mensagem"`
	}{Nome: nome, Pane: term.Address, OK: true})
	return out, nil
}

func (e *ExecHerdrCore) EstadoAgente(ctx context.Context, agente string) (EstadoAgenteHerdr, error) {
	addr, err := e.resolverAddress(ctx, agente)
	if err != nil {
		return EstadoAgenteHerdr{}, err
	}
	t, err := e.Core.ObterTerminal(ctx, addr)
	if err != nil {
		return EstadoAgenteHerdr{}, err
	}
	e.registrarTerminalResolvido(ctx, t)
	estado := "working"
	if t.OciosoComprovado() {
		if t.State == "finished" {
			estado = "done"
		} else {
			estado = t.Status
		}
	}
	return EstadoAgenteHerdr{
		Sinal:  "ok",
		Agente: agente,
		Estado: estado,
		Pane:   t.Address,
		Sessao: t.Labels["orq.tentativa_id"],
	}, nil
}

func (e *ExecHerdrCore) FilhosAgente(ctx context.Context, agente string) (FilhosAgenteHerdr, error) {
	addr, err := e.resolverAddress(ctx, agente)
	if err != nil {
		return FilhosAgenteHerdr{}, err
	}
	t, err := e.Core.ObterTerminal(ctx, addr)
	if err != nil {
		return FilhosAgenteHerdr{}, err
	}
	out := FilhosAgenteHerdr{Sinal: "sem_filhos", Agente: agente, Pane: t.Address}
	// No hc, filhos de terminal não cobrem necessariamente tarefas internas do agente:
	// se não estiver comprovadamente ocioso/finalizado, sinaliza atividade inconclusiva (A5).
	if !t.OciosoComprovado() {
		out.Sinal = "com_filhos"
		out.Filhos = []ProcessoFilho{{PID: int(t.PID), Nome: "atividade_inconclusiva"}}
	}
	return out, nil
}

// EnviarPrompt entrega exclusivamente pelo canal exclusivo do receptor dedicado (A1 + A2).
// Sem receptor, recusa pré-envio com "transporte_sem_garantia_sessao" sem nunca chamar terminal.send.
// Quando Missao está firmada, revalida ao vivo a identidade completa da missão antes de liberar
// o envio, bloqueando alterações ocorridas entre Snapshot/EstadoAgente e o envio (US #180 R3).
func (e *ExecHerdrCore) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, _ int) (ResultadoPromptHerdr, error) {
	if e.Missao != nil && e.Core != nil {
		addr := ""
		if e.ultimoTerminal != nil && strings.TrimSpace(e.ultimoTerminal.Address) != "" {
			addr = strings.TrimSpace(e.ultimoTerminal.Address)
		} else if e.Vinculo != nil && strings.TrimSpace(e.Vinculo.PaneID) != "" {
			addr = strings.TrimSpace(e.Vinculo.PaneID)
		} else if strings.TrimSpace(e.Missao.PaneID) != "" {
			addr = strings.TrimSpace(e.Missao.PaneID)
		}
		if addr != "" {
			atual, errObs := e.Core.ObterTerminal(ctx, addr)
			if errObs != nil {
				return ResultadoPromptHerdr{
					Sinal:  "recusado_sessao_divergente",
					Agente: agente,
					Resumo: fmt.Sprintf("terminal %s indisponível na revalidação pré-envio: %v", addr, errObs),
				}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errObs)
			}
			if errVal := e.ValidarTerminalMissao(ctx, atual, true); errVal != nil {
				return ResultadoPromptHerdr{
					Sinal:  "recusado_sessao_divergente",
					Agente: agente,
					Resumo: errVal.Error(),
				}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errVal)
			}
		}
	}
	if ok, _ := e.SuportaSessao(ctx); !ok {
		return ResultadoPromptHerdr{
			Sinal:  "transporte_sem_garantia_sessao",
			Agente: agente,
			Resumo: "envio bloqueado no herdr-core: instância sem receptor dedicado (A1)",
		}, runtime.ErrSemReceptor
	}
	chave := strings.TrimSpace(e.ChaveEnvio)
	if chave == "" {
		chave = fmt.Sprintf("despacho:%s:%s", agente, sessaoID)
	}
	res, err := e.Core.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: chave,
		TipoOperacao:  "despacho",
		Vinculo:       e.Vinculo,
		Texto:         texto,
	})
	switch res.Estado {
	case runtime.EntregaEntregue:
		return ResultadoPromptHerdr{
			Sinal:  "entregue",
			Agente: agente,
			Estado: "entregue",
			Sessao: sessaoID,
			Resumo: res.Evidencia,
		}, nil
	case runtime.EntregaIndisponivel:
		return ResultadoPromptHerdr{
			Sinal:  "transporte_sem_garantia_sessao",
			Agente: agente,
			Resumo: res.Motivo,
		}, err
	case runtime.EntregaFalhaPre:
		return ResultadoPromptHerdr{
			Sinal:  "recusado_sessao_divergente",
			Agente: agente,
			Resumo: res.Motivo,
		}, err
	default:
		if errors.Is(err, runtime.ErrSemReceptor) {
			return ResultadoPromptHerdr{
				Sinal:  "transporte_sem_garantia_sessao",
				Agente: agente,
				Resumo: res.Motivo,
			}, err
		}
		return ResultadoPromptHerdr{
			Sinal:  "incerto",
			Agente: agente,
			Resumo: res.Motivo,
		}, err
	}
}

// ehAddressHC verifica se s é estritamente um endereço de terminal do hc (^t[0-9]+$),
// evitando confundir nomes de agentes como "tg-159_revisor" com endereços de terminal (B3).
func ehAddressHC(s string) bool {
	if len(s) < 2 || s[0] != 't' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ValidarTerminalMissao centraliza a conferência completa de identidade do terminal contra os
// dados autoritativos da missão (e.Missao) antes de qualquer adoção, persistência, envio ou
// reconciliação de start perdido (US #180 R3 / classe identidade_destino).
func (e *ExecHerdrCore) ValidarTerminalMissao(ctx context.Context, t runtime.TerminalInfo, exigirReceptor bool) error {
	if e.Core == nil {
		return &ErroIdentidadeMissao{Codigo: "destino_invalido", Causa: "runtime herdr-core ausente"}
	}
	if t.Keep {
		return &ErroIdentidadeMissao{
			Codigo: "destino_invalido",
			Causa:  fmt.Sprintf("terminal %s possui keep=true (inseguro para adoção/retomada)", t.Address),
		}
	}
	info, err := e.Core.CoreInfo(ctx)
	if err != nil || strings.TrimSpace(info.CoreID) == "" {
		return &ErroIdentidadeMissao{Codigo: "destino_invalido", Causa: "não foi possível confirmar core_id no herdr-core"}
	}
	m := e.Missao
	coreLabel := strings.TrimSpace(t.Labels["orq.core_id"])
	if m != nil {
		if coreLabel == "" || coreLabel != info.CoreID {
			return &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("orq.core_id do terminal %s (%q) ausente ou diverge do core ativo (%q)", t.Address, coreLabel, info.CoreID),
			}
		}
		if m.CoreID != "" && info.CoreID != m.CoreID {
			return &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("core_id ativo (%q) diverge do esperado pela missão (%q)", info.CoreID, m.CoreID),
			}
		}
		if m.PaneID != "" && t.Address != m.PaneID {
			return &ErroIdentidadeMissao{
				Codigo: "pane_divergente",
				Causa:  fmt.Sprintf("pane do terminal (%q) diverge do vínculo prévio (%q)", t.Address, m.PaneID),
			}
		}
		// Nunca confiar em t.Name (nome de exibição): exige orq.agente autoritativo.
		if m.Agente != "" {
			agLabel := strings.TrimSpace(t.Labels["orq.agente"])
			if agLabel != m.Agente {
				return &ErroIdentidadeMissao{
					Codigo: "destino_invalido",
					Causa:  fmt.Sprintf("orq.agente do terminal %s (%q) diverge do agente esperado (%q)", t.Address, agLabel, m.Agente),
				}
			}
		}
		if m.TentativaID != "" {
			tent := strings.TrimSpace(t.Labels["orq.tentativa_id"])
			if tent != m.TentativaID {
				return &ErroIdentidadeMissao{
					Codigo: "sessao_alterada",
					Causa:  fmt.Sprintf("orq.tentativa_id do terminal %s (%q) diverge da esperada (%q)", t.Address, tent, m.TentativaID),
				}
			}
		}
		if m.OndaID != "" {
			onda := strings.TrimSpace(t.Labels["orq.onda"])
			if onda != m.OndaID {
				return &ErroIdentidadeMissao{
					Codigo: "destino_invalido",
					Causa:  fmt.Sprintf("orq.onda do terminal %s (%q) diverge da missão (%q)", t.Address, onda, m.OndaID),
				}
			}
		}
		if m.US != "" {
			us := strings.TrimSpace(t.Labels["orq.us"])
			if us != m.US {
				return &ErroIdentidadeMissao{
					Codigo: "destino_invalido",
					Causa:  fmt.Sprintf("orq.us do terminal %s (%q) diverge da missão (%q)", t.Address, us, m.US),
				}
			}
		}
		if m.Papel != "" {
			papel := strings.TrimSpace(t.Labels["orq.papel"])
			if papel != m.Papel {
				return &ErroIdentidadeMissao{
					Codigo: "destino_invalido",
					Causa:  fmt.Sprintf("orq.papel do terminal %s (%q) diverge da missão (%q)", t.Address, papel, m.Papel),
				}
			}
		}
		if m.Rodada != "" {
			rodada := strings.TrimSpace(t.Labels["orq.rodada"])
			if rodada != m.Rodada {
				return &ErroIdentidadeMissao{
					Codigo: "destino_invalido",
					Causa:  fmt.Sprintf("orq.rodada do terminal %s (%q) diverge da missão (%q)", t.Address, rodada, m.Rodada),
				}
			}
		}
		harnessLabel := strings.TrimSpace(t.Labels["orq.harness"])
		if harnessLabel == "" || (m.Harness != "" && kindDoHarness(harnessLabel) != kindDoHarness(m.Harness)) {
			return &ErroIdentidadeMissao{
				Codigo: "harness_divergente",
				Causa:  fmt.Sprintf("orq.harness do terminal %s (%q) ausente ou diverge do esperado (%q)", t.Address, harnessLabel, m.Harness),
			}
		}
		if m.WorktreeDir != "" && t.Cwd != "" && filepath.Clean(t.Cwd) != filepath.Clean(m.WorktreeDir) {
			return &ErroIdentidadeMissao{
				Codigo: "cwd_divergente",
				Causa:  fmt.Sprintf("cwd do terminal %s diverge da worktree esperada da missão", t.Address),
			}
		}
	}
	if exigirReceptor {
		if !e.tentarRecuperarVinculo(ctx, t) {
			return &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("receptor dedicado do terminal %s ausente, inativo ou divergente", t.Address),
			}
		}
		cp := t
		e.ultimoTerminal = &cp
	}
	return nil
}

// AvaliarRetomadaMissao inspeciona TODOS os terminais vivos do core buscando qualquer
// correspondência parcial (orq.agente, nome de exibição t.Name, orq.tentativa_id ou pane
// previamente vinculado) para detectar conflitos e exigir candidato único com identidade
// completa da missão comprovada ANTES de qualquer persistência ou lançamento (US #180 R3).
func (e *ExecHerdrCore) AvaliarRetomadaMissao(ctx context.Context) (*runtime.TerminalInfo, error) {
	if e.Core == nil || e.Missao == nil {
		return nil, nil
	}
	terms, err := e.Core.ListarTerminais(ctx, false)
	if err != nil {
		return nil, err
	}
	m := e.Missao
	var cands []runtime.TerminalInfo
	for _, t := range terms {
		matchAgente := m.Agente != "" && strings.TrimSpace(t.Labels["orq.agente"]) == m.Agente
		matchNome := m.Agente != "" && strings.TrimSpace(t.Name) == m.Agente
		matchTent := m.TentativaID != "" && strings.TrimSpace(t.Labels["orq.tentativa_id"]) == m.TentativaID
		matchPane := m.PaneID != "" && t.Address == m.PaneID
		if matchAgente || matchNome || matchTent || matchPane {
			cands = append(cands, t)
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	if len(cands) > 1 {
		return nil, &ErroIdentidadeMissao{
			Codigo: "candidatos_multiplos",
			Causa:  fmt.Sprintf("encontrados %d terminais candidatos para %q na tentativa %q (retido sem escolher)", len(cands), m.Agente, m.TentativaID),
		}
	}
	// Reconsulta ao vivo via terminal.get antes de validar e adotar.
	cand, err := e.Core.ObterTerminal(ctx, cands[0].Address)
	if err != nil {
		return nil, err
	}
	if err := e.ValidarTerminalMissao(ctx, cand, false); err != nil {
		return nil, err
	}
	if !cand.OciosoComprovado() {
		return nil, &ErroIdentidadeMissao{
			Codigo: "agente_ocupado",
			Causa:  fmt.Sprintf("agente %q já está ocupado/inconclusivo no pane %s", m.Agente, cand.Address),
		}
	}
	if err := e.ValidarTerminalMissao(ctx, cand, true); err != nil {
		return nil, err
	}
	cp := cand
	return &cp, nil
}

func (e *ExecHerdrCore) resolverTerminal(ctx context.Context, agente string) (runtime.TerminalInfo, error) {
	if ehAddressHC(agente) {
		t, err := e.Core.ObterTerminal(ctx, agente)
		if err != nil {
			return runtime.TerminalInfo{}, err
		}
		if e.Missao != nil {
			if errVal := e.ValidarTerminalMissao(ctx, t, false); errVal != nil {
				return runtime.TerminalInfo{}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errVal)
			}
		}
		return t, nil
	}
	terms, err := e.Core.ListarTerminais(ctx, true)
	if err != nil {
		return runtime.TerminalInfo{}, err
	}
	// Quando Missao está firmada, NUNCA aceita t.Name (nome de exibição) nem fallback por homônimo:
	// exige correspondência exclusiva de orq.agente + orq.tentativa_id e valida a missão inteira.
	if e.Missao != nil {
		m := e.Missao
		var cands []runtime.TerminalInfo
		for _, t := range terms {
			matchAgente := m.Agente != "" && strings.TrimSpace(t.Labels["orq.agente"]) == m.Agente
			matchTent := m.TentativaID != "" && strings.TrimSpace(t.Labels["orq.tentativa_id"]) == m.TentativaID
			matchPane := m.PaneID != "" && t.Address == m.PaneID
			if matchAgente || matchTent || matchPane {
				cands = append(cands, t)
			}
		}
		if len(cands) == 0 {
			return runtime.TerminalInfo{}, fmt.Errorf("%w: agente %s na tentativa %s", runtime.ErrNaoEncontrado, agente, m.TentativaID)
		}
		if len(cands) > 1 {
			return runtime.TerminalInfo{}, fmt.Errorf("%w: múltiplos terminais (%d) candidatos para agente %s na tentativa %s", runtime.ErrInstanciaDiverge, len(cands), agente, m.TentativaID)
		}
		if errVal := e.ValidarTerminalMissao(ctx, cands[0], false); errVal != nil {
			return runtime.TerminalInfo{}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errVal)
		}
		return cands[0], nil
	}

	tentEsperada := ""
	if e.LabelsBase != nil {
		tentEsperada = strings.TrimSpace(e.LabelsBase["orq.tentativa_id"])
	}
	casaAgente := func(t runtime.TerminalInfo) bool {
		return t.Labels["orq.agente"] == agente || t.Labels["orq.tentativa_id"] == agente || t.Address == agente
	}
	if tentEsperada != "" {
		var cands []runtime.TerminalInfo
		for _, t := range terms {
			if strings.TrimSpace(t.Labels["orq.tentativa_id"]) == tentEsperada && casaAgente(t) {
				cands = append(cands, t)
			}
		}
		if len(cands) == 1 {
			return cands[0], nil
		}
		if len(cands) > 1 {
			return runtime.TerminalInfo{}, fmt.Errorf("%w: múltiplos terminais (%d) para agente %s na tentativa %s", runtime.ErrInstanciaDiverge, len(cands), agente, tentEsperada)
		}
		return runtime.TerminalInfo{}, fmt.Errorf("%w: agente %s na tentativa %s", runtime.ErrNaoEncontrado, agente, tentEsperada)
	}
	var cands []runtime.TerminalInfo
	for _, t := range terms {
		if casaAgente(t) {
			cands = append(cands, t)
		}
	}
	if len(cands) == 1 {
		return cands[0], nil
	}
	if len(cands) > 1 {
		return runtime.TerminalInfo{}, fmt.Errorf("%w: múltiplos terminais (%d) candidatos para agente %s", runtime.ErrInstanciaDiverge, len(cands), agente)
	}
	return runtime.TerminalInfo{}, fmt.Errorf("%w: agente %s", runtime.ErrNaoEncontrado, agente)
}

func (e *ExecHerdrCore) resolverAddress(ctx context.Context, agente string) (string, error) {
	t, err := e.resolverTerminal(ctx, agente)
	if err != nil {
		return "", err
	}
	return t.Address, nil
}
