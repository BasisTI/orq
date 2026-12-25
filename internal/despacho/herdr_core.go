package despacho

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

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
			Kind:        t.Identity,
			Status:      st,
			SessionID:   t.Labels["orq.tentativa_id"],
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

func (e *ExecHerdrCore) SuportaSessao(_ context.Context) (bool, error) {
	// Só tem garantia de sessão quando há receptor dedicado configurado (A1).
	return e.Vinculo != nil && strings.TrimSpace(e.Vinculo.InstanciaReceptorID) != "", nil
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

	labels := map[string]string{}
	maps.Copy(labels, e.LabelsBase)
	if nome != "" {
		labels["orq.agente"] = nome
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

	instReceptor := ""
	if e.UsarReceptor && strings.TrimSpace(e.OrqBin) != "" && e.Core != nil && strings.TrimSpace(e.Core.DirEstado) != "" {
		if e.Vinculo != nil && strings.TrimSpace(e.Vinculo.InstanciaReceptorID) != "" {
			instReceptor = strings.TrimSpace(e.Vinculo.InstanciaReceptorID)
		} else {
			instReceptor = runtime.GerarInstanciaID()
		}
		wrapper := []string{
			e.OrqBin, "runtime", "receptor",
			"--instancia", instReceptor,
			"--dir-estado", e.Core.DirEstado,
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

	// B3: vincula o endereço real do terminal headless (ex.: t1) e o receptor da tentativa.
	if instReceptor != "" || e.Vinculo != nil {
		if e.Vinculo == nil {
			e.Vinculo = &central.VinculoInstancia{
				Runtime:      central.RuntimeHerdrCore,
				CanalRuntime: e.Core.Sessao,
			}
		}
		if e.Vinculo.CoreID == "" {
			if info, errI := e.Core.CoreInfo(ctx); errI == nil {
				e.Vinculo.CoreID = info.CoreID
			}
		}
		if term.Address != "" {
			e.Vinculo.PaneID = term.Address
		}
		if instReceptor != "" {
			e.Vinculo.InstanciaReceptorID = instReceptor
		}
		if fp := term.FingerprintJSON(); fp != "" {
			e.Vinculo.InstanciaFingerprint = fp
		}
	}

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
	out := FilhosAgenteHerdr{Sinal: "ok", Agente: agente, Pane: t.Address}
	// No hc, filhos de terminal não cobrem necessariamente tarefas internas do agente:
	// se não estiver comprovadamente ocioso/finalizado, sinaliza atividade inconclusiva (A5).
	if !t.OciosoComprovado() {
		out.Filhos = []ProcessoFilho{{PID: int(t.PID), Nome: "atividade_inconclusiva"}}
	}
	return out, nil
}

// EnviarPrompt entrega exclusivamente pelo canal exclusivo do receptor dedicado (A1 + A2).
// Sem receptor, recusa pré-envio com "transporte_sem_garantia_sessao" sem nunca chamar terminal.send.
func (e *ExecHerdrCore) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, _ int) (ResultadoPromptHerdr, error) {
	if e.Vinculo == nil || strings.TrimSpace(e.Vinculo.InstanciaReceptorID) == "" {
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

func (e *ExecHerdrCore) resolverAddress(ctx context.Context, agente string) (string, error) {
	if ehAddressHC(agente) {
		return agente, nil
	}
	terms, err := e.Core.ListarTerminais(ctx, true)
	if err != nil {
		return "", err
	}
	for _, t := range terms {
		if t.Labels["orq.agente"] == agente || t.Name == agente || t.Address == agente {
			return t.Address, nil
		}
	}
	return "", fmt.Errorf("%w: agente %s", runtime.ErrNaoEncontrado, agente)
}
