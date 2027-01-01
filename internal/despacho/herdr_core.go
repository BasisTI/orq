package despacho

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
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
	TentativaID         string // orq.tentativa_id (identificador aleatório imutável fixado na Central)
	InstanciaReceptorID string // rcp-... exclusivo fixado na Central e na âncora durável local
	CoreID              string // orq.core_id / workspace esperado
	OndaID              string // orq.onda
	US                  string // orq.us
	Papel               string // orq.papel
	Rodada              string // orq.rodada
	Agente              string // orq.agente (nunca confiar em t.Name de exibição)
	Harness             string // orq.harness (normalizado via kindDoHarness)
	WorktreeDir         string // cwd esperado quando informado
	PaneID              string // pane já vinculado, quando houver vínculo prévio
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

	// Missao guarda a identidade autoritativa da missão firmada antes do Snapshot (US #180 R3/P2).
	Missao *IdentidadeMissaoHC

	// idInicializacaoReceptor vincula a entrega à inicialização específica do processo receptor
	// validado na sonda, impedindo troca de processo receptor entre sonda e entrega (US #180 P2).
	idInicializacaoReceptor string

	// ultimoTerminal guarda o último terminal resolvido para este worker, permitindo reconstituir
	// o vínculo do receptor na retomada por uma nova instância de ExecHerdrCore (B3 R4).
	ultimoTerminal *runtime.TerminalInfo
}

var _ HerdrAdapter = (*ExecHerdrCore)(nil)

// ClonarParaDespacho cria um adaptador isolado para uma nova consulta ou despacho,
// copiando apenas a infraestrutura imutável (Core, Cwd, Parent, OrqBin, UsarReceptor,
// PrefixoAck, EnvWorker e LabelsBase sem metadados de tentativa) e zerando todo estado
// transitório por tentativa (Vinculo, ChaveEnvio, Missao, idInicializacaoReceptor e
// ultimoTerminal), impedindo contaminação entre produtor e sucessor (C6 R10).
func (e *ExecHerdrCore) ClonarParaDespacho() *ExecHerdrCore {
	if e == nil {
		return nil
	}
	cp := &ExecHerdrCore{
		Core:         e.Core,
		Cwd:          e.Cwd,
		Parent:       e.Parent,
		OrqBin:       e.OrqBin,
		UsarReceptor: e.UsarReceptor,
		PrefixoAck:   e.PrefixoAck,
	}
	if len(e.EnvWorker) > 0 {
		cp.EnvWorker = maps.Clone(e.EnvWorker)
	}
	if len(e.LabelsBase) > 0 {
		cp.LabelsBase = make(map[string]string, len(e.LabelsBase))
		for k, v := range e.LabelsBase {
			switch k {
			case "orq.tentativa_id", "orq.papel", "orq.rodada", "orq.agente", "orq.receptor_id", "orq.core_id":
				continue
			default:
				cp.LabelsBase[k] = v
			}
		}
	}
	return cp
}

// ehAntecessorComprovado verifica se um terminal vivo encontrado por nome padrão (ex.:
// tg-159_executor ou tg-159_revisor) pertence comprovadamente a uma rodada anterior da mesma
// onda/US/papel com âncora durável física íntegra e já concluído (OciosoComprovado), permitindo
// que a nova rodada lance seu próprio worker sem colidir nem matar o antecessor vivo (C6 R10).
func ehAntecessorComprovado(t runtime.TerminalInfo, m *IdentidadeMissaoHC, dirEstado string) bool {
	if m == nil || strings.TrimSpace(dirEstado) == "" {
		return false
	}
	tTent := strings.TrimSpace(t.Labels["orq.tentativa_id"])
	if tTent == "" || tTent == strings.TrimSpace(m.TentativaID) {
		return false
	}
	if m.PaneID != "" && t.Address == m.PaneID {
		return false
	}
	if strings.TrimSpace(t.Labels["orq.onda"]) != strings.TrimSpace(m.OndaID) ||
		strings.TrimSpace(t.Labels["orq.us"]) != strings.TrimSpace(m.US) ||
		strings.TrimSpace(t.Labels["orq.papel"]) != strings.TrimSpace(m.Papel) {
		return false
	}
	rodT, errT := strconv.Atoi(strings.TrimSpace(t.Labels["orq.rodada"]))
	rodM, errM := strconv.Atoi(strings.TrimSpace(m.Rodada))
	if errT != nil || errM != nil || rodT <= 0 || rodT >= rodM {
		return false
	}
	if !t.OciosoComprovado() {
		return false
	}
	regAnt, err := runtime.LerRegistroTentativa(dirEstado, tTent)
	if err != nil {
		return false
	}
	lblRec := strings.TrimSpace(t.Labels["orq.receptor_id"])
	if regAnt.TentativaID != tTent || regAnt.PaneID == "" || regAnt.PaneID != t.Address ||
		regAnt.PID != t.PID || regAnt.CreatedMs != t.CreatedMs ||
		regAnt.InstanciaReceptorID == "" || regAnt.InstanciaReceptorID != lblRec ||
		regAnt.InstanciaReceptorID == strings.TrimSpace(m.InstanciaReceptorID) {
		return false
	}
	return true
}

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
	if e.Missao != nil && strings.TrimSpace(e.Missao.TentativaID) != "" {
		tentativaEsperada = strings.TrimSpace(e.Missao.TentativaID)
	} else if e.LabelsBase != nil {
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
	prova, err := runtime.SondarReceptorProva(ctx, e.Core.DirEstado, e.Vinculo.InstanciaReceptorID, tentativa)
	if err != nil {
		e.Vinculo = nil
		return false, nil
	}
	if e.idInicializacaoReceptor != "" && prova.IdInicializacao != "" && prova.IdInicializacao != e.idInicializacaoReceptor {
		e.Vinculo = nil
		return false, nil
	}
	if e.idInicializacaoReceptor == "" && prova.IdInicializacao != "" {
		e.idInicializacaoReceptor = prova.IdInicializacao
	}
	return true, nil
}

// tentarRecuperarVinculo valida o receptor do terminal com prova versionada viva no socket
// exclusivo no DirEstado e contra âncora durável (quando Missao está ativa), core_id, pane_id,
// PID e created_ms. Em ausência de resposta ou divergência, limpa e.Vinculo (B3 / US #180 P2).
func (e *ExecHerdrCore) tentarRecuperarVinculo(ctx context.Context, t runtime.TerminalInfo) bool {
	if e.Core == nil || strings.TrimSpace(e.Core.DirEstado) == "" {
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

	var inst, tentEsperada string
	if e.Missao != nil {
		tentEsperada = strings.TrimSpace(e.Missao.TentativaID)
		reg, rerr := runtime.LerRegistroTentativa(e.Core.DirEstado, tentEsperada)
		if rerr != nil {
			// Opção A (contrato P2): sem registro durável confiável, nunca reconstruir por labels!
			e.Vinculo = nil
			return false
		}
		if reg.CoreID != info.CoreID {
			e.Vinculo = nil
			return false
		}
		if reg.PaneID != "" && (reg.PaneID != t.Address || reg.PID != t.PID || reg.CreatedMs != t.CreatedMs) {
			e.Vinculo = nil
			return false
		}
		if e.Missao.InstanciaReceptorID != "" && reg.InstanciaReceptorID != e.Missao.InstanciaReceptorID {
			e.Vinculo = nil
			return false
		}
		if lblInst := strings.TrimSpace(t.Labels["orq.receptor_id"]); lblInst != reg.InstanciaReceptorID {
			// Label adulterada ou divergente da âncora durável -> recusa imediata.
			e.Vinculo = nil
			return false
		}
		inst = reg.InstanciaReceptorID
	} else {
		inst = strings.TrimSpace(t.Labels["orq.receptor_id"])
		tentEsperada = strings.TrimSpace(t.Labels["orq.tentativa_id"])
		if e.LabelsBase != nil {
			if esp := strings.TrimSpace(e.LabelsBase["orq.tentativa_id"]); esp != "" {
				if tentEsperada != esp {
					e.Vinculo = nil
					return false
				}
				tentEsperada = esp
			}
		}
	}
	if inst == "" || strings.ContainsAny(inst, `/\`) || inst == "." || inst == ".." {
		e.Vinculo = nil
		return false
	}
	prova, err := runtime.SondarReceptorProva(ctx, e.Core.DirEstado, inst, tentEsperada)
	if err != nil {
		e.Vinculo = nil
		return false
	}
	if !validarProvaFisica(prova, info.CoreID, t) {
		e.Vinculo = nil
		return false
	}
	if e.idInicializacaoReceptor != "" && prova.IdInicializacao != "" && prova.IdInicializacao != e.idInicializacaoReceptor {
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
	if prova.IdInicializacao != "" {
		e.idInicializacaoReceptor = prova.IdInicializacao
	}
	return true
}

// validarProvaFisica exige prova física completa e independente dos 4 campos (core_id,
// address/pane_id, pid e created_ms) presentes e exatamente iguais entre o terminal observado
// no hc e a prova devolvida pelo próprio processo receptor (US #180 R5 / P2).
func validarProvaFisica(prova runtime.ProvaReceptor, coreID string, t runtime.TerminalInfo) bool {
	if strings.TrimSpace(coreID) == "" || strings.TrimSpace(t.Address) == "" || t.PID <= 0 || t.CreatedMs <= 0 {
		return false
	}
	if strings.TrimSpace(prova.CoreID) == "" || strings.TrimSpace(prova.EnderecoHC) == "" ||
		prova.TerminalPID <= 0 || prova.TerminalCreatedMs <= 0 {
		return false
	}
	return prova.CoreID == strings.TrimSpace(coreID) &&
		prova.EnderecoHC == strings.TrimSpace(t.Address) &&
		prova.TerminalPID == t.PID &&
		prova.TerminalCreatedMs == t.CreatedMs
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
		if e.Missao != nil && strings.TrimSpace(e.Missao.InstanciaReceptorID) != "" {
			instReceptor = strings.TrimSpace(e.Missao.InstanciaReceptorID)
		} else if e.Vinculo != nil && strings.TrimSpace(e.Vinculo.InstanciaReceptorID) != "" {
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
	tentativaID := ""
	if e.Missao != nil && strings.TrimSpace(e.Missao.TentativaID) != "" {
		tentativaID = strings.TrimSpace(e.Missao.TentativaID)
		labels["orq.tentativa_id"] = tentativaID
	} else {
		tentativaID = strings.TrimSpace(labels["orq.tentativa_id"])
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
	}
	// B3 (R4): labels atribuíveis do worker/receptor (sem segredo nem token_envio).
	if instReceptor != "" {
		labels["orq.receptor_id"] = instReceptor
	}
	if coreID != "" {
		labels["orq.core_id"] = coreID
	}

	// US #180 P2: um único lançador sob trava durável por tentativa ANTES de chamar terminal.run.
	gravouAncora := false
	if instReceptor != "" && e.Core != nil && strings.TrimSpace(e.Core.DirEstado) != "" && coreID != "" {
		regNovo := runtime.RegistroTentativaReceptor{
			TentativaID:         tentativaID,
			InstanciaReceptorID: instReceptor,
			CoreID:              coreID,
			OndaID:              labels["orq.onda"],
			US:                  labels["orq.us"],
			Papel:               labels["orq.papel"],
			Rodada:              labels["orq.rodada"],
			Agente:              nome,
			Harness:             strings.TrimSpace(kind),
			WorktreeDir:         e.Cwd,
		}
		_, criadoPorMim, errReg := runtime.ReservarLancamentoTentativa(e.Core.DirEstado, regNovo)
		if errReg != nil {
			return ResultadoStartHerdr{}, fmt.Errorf("falha ao reservar lançamento durável da tentativa %s: %w", tentativaID, errReg)
		}
		if !criadoPorMim {
			return ResultadoStartHerdr{}, fmt.Errorf("lançamento da tentativa %s já foi iniciado anteriormente (reserva retida sem relançar)", tentativaID)
		}
		gravouAncora = true
	}

	if instReceptor != "" {
		// Propaga o binário hc, a sessão e o diretório de estado ao `orq runtime receptor`
		// quando não foram sobrescritos explicitamente em EnvWorker, para que o receptor
		// capture a prova física completa (core_id, address, pid, created_ms) no mesmo core.
		if e.Core != nil {
			if _, ok := env["ORQ_HC_BIN"]; !ok {
				if binHC, errHC := e.Core.Ferramentas.Caminho("hc"); errHC == nil && strings.TrimSpace(binHC) != "" {
					env["ORQ_HC_BIN"] = strings.TrimSpace(binHC)
				}
			}
			if _, ok := env["HC_SESSION"]; !ok && strings.TrimSpace(e.Core.Sessao) != "" {
				env["HC_SESSION"] = strings.TrimSpace(e.Core.Sessao)
			}
			if _, ok := env["ORQ_STATE_DIR"]; !ok && strings.TrimSpace(e.Core.DirEstado) != "" {
				env["ORQ_STATE_DIR"] = strings.TrimSpace(e.Core.DirEstado)
			}
		}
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

	termName := resolverNomeTerminalHC(ctx, e.Core, nome, labels["orq.rodada"])
	opRun := runtime.OpcoesRun{
		Name:          termName,
		Argv:          argv,
		Cwd:           e.Cwd,
		Env:           env,
		Labels:        labels,
		Parent:        e.Parent,
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	}
	term, err := e.Core.ExecutarHeadless(ctx, opRun)
	if err != nil && termName != "" && runtime.EhErroNomeTerminalHC(err) {
		// Fallback único pré-criação: se `hc` recusou deterministicamente `name`
		// (ex.: corrida TOCTOU `name_taken` ou `invalid_params`), relança sem `name`,
		// preservando a proteção A5 contra spawn duplo para todos os demais erros.
		opRun.Name = ""
		term, err = e.Core.ExecutarHeadless(ctx, opRun)
	}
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

	// B3 (R5) / US #180 P2: exige prova versionada viva do receptor cruzada com a identidade
	// física do terminal e completa a âncora durável write-once sob trava antes de confirmar o start.
	vinculoPre := e.Vinculo
	if instReceptor != "" {
		var provaOK runtime.ProvaReceptor
		vivo := false
		limite := time.Now().Add(3 * time.Second)
		for {
			if p, errSonda := runtime.SondarReceptorProva(ctx, e.Core.DirEstado, instReceptor, tentativaID); errSonda == nil {
				if validarProvaFisica(p, coreID, term) {
					provaOK = p
					vivo = true
					break
				}
			}
			if ctx.Err() != nil || time.Now().After(limite) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !vivo {
			e.Vinculo = nil
			return ResultadoStartHerdr{}, fmt.Errorf("receptor dedicado da instância %s indisponível ou sem prova física compatível após start headless", instReceptor)
		}
		e.idInicializacaoReceptor = provaOK.IdInicializacao
		if gravouAncora && term.Address != "" && term.PID > 0 && term.CreatedMs > 0 {
			if _, errComp := runtime.CompletarTerminalTentativa(e.Core.DirEstado, tentativaID, instReceptor, coreID, term.Address, term.PID, term.CreatedMs); errComp != nil {
				e.Vinculo = nil
				return ResultadoStartHerdr{}, fmt.Errorf("falha ao completar identidade física na âncora durável da tentativa %s: %w", tentativaID, errComp)
			}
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
// Revalida ao vivo a identidade completa da missão (quando Missao está firmada) e a ociosidade
// comprovada do terminal antes de liberar o envio, bloqueando alterações ocorridas entre
// Snapshot/EstadoAgente/ReivindicarEnvioDespacho e o envio (US #180 R3 / C5 R9).
func (e *ExecHerdrCore) EnviarPrompt(ctx context.Context, agente, texto, sessaoID string, _ int) (ResultadoPromptHerdr, error) {
	if e.Core != nil {
		addr := ""
		if e.ultimoTerminal != nil && strings.TrimSpace(e.ultimoTerminal.Address) != "" {
			addr = strings.TrimSpace(e.ultimoTerminal.Address)
		} else if e.Vinculo != nil && strings.TrimSpace(e.Vinculo.PaneID) != "" {
			addr = strings.TrimSpace(e.Vinculo.PaneID)
		} else if e.Missao != nil && strings.TrimSpace(e.Missao.PaneID) != "" {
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
			if atual.State == "finished" {
				return ResultadoPromptHerdr{
					Sinal:  "recusado_sessao_divergente",
					Agente: agente,
					Resumo: fmt.Sprintf("terminal %s já está finalizado (finished); entrega recusada", addr),
				}, fmt.Errorf("%w: terminal finalizado", runtime.ErrInstanciaDiverge)
			}
			if e.Missao != nil {
				if errVal := e.ValidarTerminalMissao(ctx, atual, true); errVal != nil {
					return ResultadoPromptHerdr{
						Sinal:  "recusado_sessao_divergente",
						Agente: agente,
						Resumo: errVal.Error(),
					}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errVal)
				}
			}
			if atual.State != "live" || !atual.OciosoComprovado() {
				return ResultadoPromptHerdr{
					Sinal:  "recusado_bloqueado",
					Agente: agente,
					Estado: atual.Status,
					Resumo: fmt.Sprintf("terminal %s não está vivo e comprovadamente ocioso na revalidação pré-envio (state=%s status=%q reported=%v)", addr, atual.State, atual.Status, atual.Reported),
				}, fmt.Errorf("%w: terminal %s ocupado ou inconclusivo", runtime.ErrOcupado, addr)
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
	tentEntrega := strings.TrimSpace(sessaoID)
	if e.Missao != nil && strings.TrimSpace(e.Missao.TentativaID) != "" {
		tentEntrega = strings.TrimSpace(e.Missao.TentativaID)
	}
	ped := runtime.PedidoEntrega{
		ChaveOperacao:   chave,
		TipoOperacao:    "despacho",
		Vinculo:         e.Vinculo,
		Texto:           texto,
		TentativaID:     tentEntrega,
		IdInicializacao: e.idInicializacaoReceptor,
	}
	if e.ultimoTerminal != nil {
		ped.PaneID = e.ultimoTerminal.Address
		ped.TerminalPID = e.ultimoTerminal.PID
		ped.TerminalCreatedMs = e.ultimoTerminal.CreatedMs
	}
	if e.Vinculo != nil {
		ped.CoreID = e.Vinculo.CoreID
		if ped.PaneID == "" {
			ped.PaneID = e.Vinculo.PaneID
		}
	}
	res, err := e.Core.Entregar(ctx, ped)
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

// AvaliarRetomadaMissao inspeciona TODOS os terminais VIVOS do core buscando qualquer
// correspondência parcial (orq.agente, nome de exibição t.Name, orq.tentativa_id ou pane
// vinculado) e exige âncora durável local (Opção A — sem exceção por ausência de registro)
// + candidato único + identidade completa da missão + prova versionada do receptor ANTES
// de qualquer persistência ou lançamento (US #180 P2).
func (e *ExecHerdrCore) AvaliarRetomadaMissao(ctx context.Context) (*runtime.TerminalInfo, error) {
	if e.Core == nil || e.Missao == nil {
		return nil, nil
	}
	terms, err := e.Core.ListarTerminais(ctx, false)
	if err != nil {
		return nil, err
	}
	m := e.Missao
	var reg runtime.RegistroTentativaReceptor
	temReg := false
	if strings.TrimSpace(e.Core.DirEstado) != "" && strings.TrimSpace(m.TentativaID) != "" {
		r, rerr := runtime.LerRegistroTentativa(e.Core.DirEstado, m.TentativaID)
		if rerr == nil {
			reg = r
			temReg = true
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return nil, &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("registro durável da tentativa %s corrompido ou ilegível: %v", m.TentativaID, rerr),
			}
		}
	}

	var cands []runtime.TerminalInfo
	for _, t := range terms {
		if t.State == "finished" {
			continue
		}
		matchAgente := m.Agente != "" && strings.TrimSpace(t.Labels["orq.agente"]) == m.Agente
		matchNome := m.Agente != "" && strings.TrimSpace(t.Name) == m.Agente
		matchTent := m.TentativaID != "" && strings.TrimSpace(t.Labels["orq.tentativa_id"]) == m.TentativaID
		matchPane := m.PaneID != "" && t.Address == m.PaneID
		matchRegPane := temReg && reg.PaneID != "" && t.Address == reg.PaneID
		if !matchTent && !matchPane && !matchRegPane && (matchAgente || matchNome) {
			if ehAntecessorComprovado(t, m, e.Core.DirEstado) {
				continue
			}
		}
		if matchAgente || matchNome || matchTent || matchPane || matchRegPane {
			cands = append(cands, t)
		}
	}
	if len(cands) == 0 {
		if temReg && reg.LancamentoIniciado {
			return nil, &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("lançamento da tentativa %q já foi iniciado anteriormente, mas nenhum terminal vivo correspondente foi encontrado (retido sem relançar)", m.TentativaID),
			}
		}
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
	if cand.State == "finished" {
		return nil, &ErroIdentidadeMissao{
			Codigo: "destino_invalido",
			Causa:  fmt.Sprintf("terminal %s já está finalizado e não pode ser adotado para entrega", cand.Address),
		}
	}
	if err := e.ValidarTerminalMissao(ctx, cand, false); err != nil {
		return nil, err
	}
	// Opção A (contrato P2): sem registro durável confiável para esta tentativa, recusa sem exceção!
	if !temReg {
		return nil, &ErroIdentidadeMissao{
			Codigo: "destino_invalido",
			Causa:  fmt.Sprintf("terminal %s encontrado sem registro durável confiável da tentativa %q (labels nunca estabelecem associação)", cand.Address, m.TentativaID),
		}
	}
	if reg.PaneID != "" && (cand.Address != reg.PaneID || cand.PID != reg.PID || cand.CreatedMs != reg.CreatedMs) {
		return nil, &ErroIdentidadeMissao{
			Codigo: "destino_invalido",
			Causa:  fmt.Sprintf("identidade física do terminal %s diverge da âncora durável da tentativa %q", cand.Address, m.TentativaID),
		}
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
	// Se a âncora ainda não tinha pane/PID/created_ms (queda pós-run), completa uma única vez sob trava após prova.
	if reg.PaneID == "" && cand.Address != "" && cand.PID > 0 && cand.CreatedMs > 0 {
		if _, cerr := runtime.CompletarTerminalTentativa(e.Core.DirEstado, m.TentativaID, reg.InstanciaReceptorID, reg.CoreID, cand.Address, cand.PID, cand.CreatedMs); cerr != nil {
			return nil, &ErroIdentidadeMissao{
				Codigo: "destino_invalido",
				Causa:  fmt.Sprintf("falha ao completar âncora durável na reconciliação: %v", cerr),
			}
		}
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
	// US #180 P2 (retomada_historico): separa estritamente terminais vivos de histórico finished.
	// Terminais finished de OUTRA tentativa são sempre ignorados; finished da própria tentativa
	// só serve para diagnóstico quando não há nenhum vivo (nunca para entrega).
	if e.Missao != nil {
		m := e.Missao
		var vivos, finPropria []runtime.TerminalInfo
		for _, t := range terms {
			tentTerm := strings.TrimSpace(t.Labels["orq.tentativa_id"])
			if t.State == "finished" {
				if m.TentativaID != "" && tentTerm == m.TentativaID {
					finPropria = append(finPropria, t)
				}
				continue
			}
			matchAgente := m.Agente != "" && strings.TrimSpace(t.Labels["orq.agente"]) == m.Agente
			matchTent := m.TentativaID != "" && tentTerm == m.TentativaID
			matchPane := m.PaneID != "" && t.Address == m.PaneID
			if !matchTent && !matchPane && matchAgente && ehAntecessorComprovado(t, m, e.Core.DirEstado) {
				continue
			}
			if matchAgente || matchTent || matchPane {
				vivos = append(vivos, t)
			}
		}
		if len(vivos) > 1 {
			return runtime.TerminalInfo{}, fmt.Errorf("%w: múltiplos terminais vivos (%d) candidatos para agente %s na tentativa %s", runtime.ErrInstanciaDiverge, len(vivos), agente, m.TentativaID)
		}
		if len(vivos) == 1 {
			if errVal := e.ValidarTerminalMissao(ctx, vivos[0], false); errVal != nil {
				return runtime.TerminalInfo{}, fmt.Errorf("%w: %v", runtime.ErrInstanciaDiverge, errVal)
			}
			return vivos[0], nil
		}
		if len(finPropria) == 1 {
			return finPropria[0], nil
		}
		return runtime.TerminalInfo{}, fmt.Errorf("%w: agente %s na tentativa %s", runtime.ErrNaoEncontrado, agente, m.TentativaID)
	}

	tentEsperada := ""
	if e.LabelsBase != nil {
		tentEsperada = strings.TrimSpace(e.LabelsBase["orq.tentativa_id"])
	}
	casaAgente := func(t runtime.TerminalInfo) bool {
		return t.Labels["orq.agente"] == agente || t.Labels["orq.tentativa_id"] == agente || t.Address == agente
	}
	var vivos, fin []runtime.TerminalInfo
	for _, t := range terms {
		if !casaAgente(t) {
			continue
		}
		if tentEsperada != "" && strings.TrimSpace(t.Labels["orq.tentativa_id"]) != tentEsperada {
			continue
		}
		if t.State == "finished" {
			fin = append(fin, t)
		} else {
			vivos = append(vivos, t)
		}
	}
	if len(vivos) == 1 {
		return vivos[0], nil
	}
	if len(vivos) > 1 {
		return runtime.TerminalInfo{}, fmt.Errorf("%w: múltiplos terminais vivos (%d) candidatos para agente %s", runtime.ErrInstanciaDiverge, len(vivos), agente)
	}
	if len(fin) == 1 {
		return fin[0], nil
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

const limiteNomeTerminalHC = 32

func ehNomePareceIDHC(nome string) bool {
	if len(nome) < 2 || nome[0] != 't' || nome[1] < '0' || nome[1] > '9' {
		return false
	}
	for i := 1; i < len(nome); i++ {
		c := nome[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// normalizarNomeTerminalHC converte o nome do agente para o formato aceito por `hc`
// em terminal.run (`1..32` chars `[a-z0-9-_]`, iniciado por letra/dígito e não parecido com ID `t7`).
func normalizarNomeTerminalHC(nome string) string {
	s := strings.ToLower(strings.TrimSpace(nome))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.TrimLeft(b.String(), "-_")
	out = strings.TrimRight(out, "-")
	if len(out) > limiteNomeTerminalHC {
		out = strings.TrimRight(out[:limiteNomeTerminalHC], "-_")
	}
	if out == "" || ehNomePareceIDHC(out) {
		return ""
	}
	return out
}

func combinarNomeTerminalHC(base, sufixo string) string {
	if sufixo == "" {
		return base
	}
	if len(sufixo) >= limiteNomeTerminalHC {
		out := strings.TrimLeft(sufixo, "-_")
		if len(out) > limiteNomeTerminalHC {
			out = strings.TrimRight(out[:limiteNomeTerminalHC], "-_")
		}
		if out == "" || ehNomePareceIDHC(out) {
			return ""
		}
		return out
	}
	maxBase := limiteNomeTerminalHC - len(sufixo)
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-_")
	}
	if base == "" {
		out := strings.TrimLeft(sufixo, "-_")
		if out == "" || ehNomePareceIDHC(out) {
			return ""
		}
		return out
	}
	out := base + sufixo
	if ehNomePareceIDHC(out) {
		return ""
	}
	return out
}

// resolverNomeTerminalHC deriva o `name` visual enviado em terminal.run a partir do nome
// do agente, evitando colisão `name_taken` quando um antecessor vivo já usa o mesmo nome.
// Em falha ao listar terminais vivos, omite `name` (`""`) para nunca bloquear o despacho.
func resolverNomeTerminalHC(ctx context.Context, core *runtime.HerdrCore, nome, rodada string) string {
	base := normalizarNomeTerminalHC(nome)
	if base == "" {
		return ""
	}
	usados := map[string]bool{}
	if core != nil {
		terms, err := core.ListarTerminais(ctx, false)
		if err != nil {
			return ""
		}
		for _, t := range terms {
			if t.State == "live" && strings.TrimSpace(t.Name) != "" {
				usados[strings.ToLower(strings.TrimSpace(t.Name))] = true
			}
		}
	}
	if !usados[base] {
		return base
	}
	if r := normalizarNomeTerminalHC(rodada); r != "" {
		if cand := combinarNomeTerminalHC(base, "-r"+r); cand != "" && !usados[cand] {
			return cand
		}
	}
	for i := 2; i <= 99; i++ {
		if cand := combinarNomeTerminalHC(base, fmt.Sprintf("-%d", i)); cand != "" && !usados[cand] {
			return cand
		}
	}
	return ""
}
