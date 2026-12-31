// Package runtime define a interface segregada por capacidades para runtimes de terminal
// (herdr legado, herdr-core/hc e futuros runtimes como Rex), a detecção sem ambiguidade,
// o cliente JSON-RPC do hc 0.1.23 e o receptor dedicado por instância com admissão durável
// e confirmação final separada (US #159, A1–A6).
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

const (
	RuntimeHerdr     = central.RuntimeHerdr
	RuntimeHerdrCore = central.RuntimeHerdrCore
	MinHCVersion     = "0.1.23"
)

// Erros padronizados do pacote runtime.
var (
	ErrSessaoAmbigua      = errors.New("sessão de runtime ambígua")
	ErrSemReceptor        = errors.New("receptor dedicado da instância ausente ou indisponível")
	ErrInstanciaDiverge   = errors.New("instância no destino diverge do vínculo autorizado")
	ErrEntregaIncerta     = errors.New("entrega incerta sem prova atribuível")
	ErrPreEnvio           = errors.New("falha comprovadamente anterior ao envio")
	ErrOcupado            = errors.New("destinatário ocupado")
	ErrNaoEncontrado      = errors.New("terminal não encontrado")
	ErrAtividadeInconclus = errors.New("atividade do terminal inconclusiva")
)

// IdentidadeSessao descreve a identidade canônica resolvida de uma sessão/terminal.
type IdentidadeSessao struct {
	Runtime             string `json:"runtime"`
	Canal               string `json:"canal"`
	CoreID              string `json:"core_id,omitempty"`
	Address             string `json:"address,omitempty"`
	WorkspaceID         string `json:"workspace_id,omitempty"`
	InstanciaReceptorID string `json:"instancia_receptor_id,omitempty"`
	Fingerprint         string `json:"fingerprint,omitempty"`
}

// InfoCore descreve o servidor do runtime consultado via hello + server.status.
type InfoCore struct {
	CoreID                  string  `json:"core_id"`
	CoreName                string  `json:"core_name,omitempty"`
	Version                 string  `json:"version"`
	PID                     int64   `json:"pid,omitempty"`
	UptimeMs                int64   `json:"uptime_ms,omitempty"`
	KeepsRunningAfterLogout *bool   `json:"keeps_running_after_logout,omitempty"`
	LogoutLingerUser        *string `json:"logout_linger_user,omitempty"`
}

// TerminalInfo representa o estado observado de um terminal no herdr-core (campos reais do hc 0.1.23).
type TerminalInfo struct {
	Address       string            `json:"address"`
	PID           int64             `json:"pid,omitempty"`
	CreatedMs     int64             `json:"created_ms,omitempty"`
	State         string            `json:"state"`            // live | finished
	Reason        string            `json:"reason,omitempty"` // spawn_pending | exited | killed | holder_lost ...
	Foreground    string            `json:"foreground,omitempty"`
	Identity      string            `json:"identity,omitempty"` // TERM_PROGRAM
	Labels        map[string]string `json:"labels,omitempty"`
	Status        string            `json:"status,omitempty"` // idle | working | blocked | done | "" (ausente)
	Reported      bool              `json:"reported"`         // se reportou OSC 7501
	Turn          int64             `json:"turn,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	DieWithParent bool              `json:"die_with_parent,omitempty"`
	Notify        bool              `json:"notify,omitempty"`
	Keep          bool              `json:"keep,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	Name          string            `json:"name,omitempty"`
}

// FingerprintJSON gera o JSON canônico de sinais auxiliares da instância (separado de labels de rodada).
func (t TerminalInfo) FingerprintJSON() string {
	fp := struct {
		PID        int64  `json:"pid"`
		CreatedMs  int64  `json:"created_ms"`
		Identity   string `json:"identity,omitempty"`
		Foreground string `json:"foreground,omitempty"`
	}{
		PID:        t.PID,
		CreatedMs:  t.CreatedMs,
		Identity:   t.Identity,
		Foreground: t.Foreground,
	}
	b, _ := json.Marshal(fp)
	return string(b)
}

// OciosoComprovado diz se o terminal está comprovadamente ocioso (A5):
//   - terminado (state == "finished") é conclusivo;
//   - em execução, exige OSC 7501 reportado (Reported == true) com status "idle" ou "done"
//     e sem reason "spawn_pending"; caso contrário é inconclusivo (retém vaga).
func (t TerminalInfo) OciosoComprovado() bool {
	if t.State == "finished" {
		return true
	}
	if t.Reason == "spawn_pending" {
		return false
	}
	if !t.Reported {
		return false
	}
	return t.Status == "idle" || t.Status == "done"
}

// OpcoesRun são os parâmetros de lançamento headless via RPC terminal.run (A3 + A5).
type OpcoesRun struct {
	Name          string            `json:"name,omitempty"`
	Argv          []string          `json:"argv"`
	Cwd           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	OutliveParent bool              `json:"outlive_parent"`
	NoNotify      bool              `json:"no_notify"`
	Keep          bool              `json:"keep"`
	Rm            bool              `json:"rm"`
}

// Evento representa um evento recebido do canal de eventos do runtime.
type Evento struct {
	Seq      int64          `json:"seq"`
	Kind     string         `json:"kind"` // snapshot | terminal | missed
	Terminal *TerminalInfo  `json:"terminal,omitempty"`
	Snapshot []TerminalInfo `json:"snapshot,omitempty"`
	Missed   bool           `json:"missed,omitempty"`
}

// Estados de resultado de uma tentativa de entrega segura.
const (
	EntregaEntregue     = "entregue"
	EntregaFalhaPre     = "falha_pre_envio"
	EntregaIncerta      = "incerta"
	EntregaIndisponivel = "indisponivel"
)

// ItemEntrega associa a chave durável de um item/versão ao seu texto individual, permitindo
// deduplicar lotes reagrupados (A+B -> A+C) encaminhando ao agente final somente os itens inéditos (S12).
type ItemEntrega struct {
	Chave string `json:"chave"`
	Texto string `json:"texto"`
}

// PedidoEntrega é uma entrega vinculada a uma instância autorizada e chave idempotente durável.
type PedidoEntrega struct {
	ChaveOperacao     string                    `json:"chave_operacao"`
	ChavesItens       []string                  `json:"chaves_itens,omitempty"` // S12: deduplicação unitária por item/versão
	Itens             []ItemEntrega             `json:"itens,omitempty"`        // S12: texto por item para lotes reagrupados
	TipoOperacao      string                    `json:"tipo_operacao"`          // despacho | aviso_pendencia | aviso_ci | mensagem
	Vinculo           *central.VinculoInstancia `json:"vinculo"`
	Texto             string                    `json:"texto"`
	TentativaID       string                    `json:"tentativa_id,omitempty"`     // US #180 P2: obrigatório em despacho
	IdInicializacao   string                    `json:"id_inicializacao,omitempty"` // US #180 P2: vincula entrega à inicialização sondada
	CoreID            string                    `json:"core_id,omitempty"`          // US #180 P2: identidade física esperada
	PaneID            string                    `json:"pane_id,omitempty"`          // US #180 P2: identidade física esperada
	TerminalPID       int64                     `json:"terminal_pid,omitempty"`     // US #180 P2: identidade física esperada
	TerminalCreatedMs int64                     `json:"terminal_created_ms,omitempty"`
}

// ResultadoEntrega descreve o desfecho verificável de uma entrega segura.
type ResultadoEntrega struct {
	Estado    string `json:"estado"` // entregue | falha_pre_envio | incerta | indisponivel
	ReciboID  string `json:"recibo_id,omitempty"`
	Evidencia string `json:"evidencia,omitempty"`
	Motivo    string `json:"motivo,omitempty"`
}

// Interfaces segregadas por capacidade (D2).
type Identificador interface {
	Nome() string
	CoreInfo(ctx context.Context) (InfoCore, error)
}

type Leitor interface {
	Snapshot(ctx context.Context) (central.SessaoHerdr, error)
	ListarTerminais(ctx context.Context, all bool) ([]TerminalInfo, error)
	ObterTerminal(ctx context.Context, addr string) (TerminalInfo, error)
	LerSaida(ctx context.Context, addr string, linhas int) (string, error)
}

type AssinanteEventos interface {
	AssinarEventos(ctx context.Context) (<-chan Evento, error)
}

type LancadorHeadless interface {
	ExecutarHeadless(ctx context.Context, op OpcoesRun) (TerminalInfo, error)
	ReconciliarPorTentativa(ctx context.Context, tentativaID string) ([]TerminalInfo, error)
}

type EntregadorSeguro interface {
	Entregar(ctx context.Context, ped PedidoEntrega) (ResultadoEntrega, error)
}

type LimpadorTerminal interface {
	RemoverTerminalSeguro(ctx context.Context, expected TerminalInfo, coreID string) error
}

type Renomeador interface {
	Renomear(ctx context.Context, addr, nome string) error
}

// DetectarAmbiente resolve o runtime e o canal de sessão a partir do ambiente e dos binários
// disponíveis, recusando com zero efeitos qualquer ambiguidade (A1 / A7).
func DetectarAmbiente(env func(string) string, temHerdr, temHC bool) (IdentidadeSessao, error) {
	if env == nil {
		env = func(string) string { return "" }
	}
	hcTerm := strings.TrimSpace(env("HC_TERMINAL_ID"))
	hcSess := strings.TrimSpace(env("HC_SESSION"))
	herdrPane := strings.TrimSpace(env("HERDR_PANE_ID"))
	herdrWS := strings.TrimSpace(env("HERDR_WORKSPACE_ID"))
	herdrSock := strings.TrimSpace(env("HERDR_SOCKET_PATH"))
	herdrSess := strings.TrimSpace(env("HERDR_SESSION"))
	explicito := strings.TrimSpace(env("ORQ_RUNTIME"))

	// Conflito direto de variáveis de painel herdadas (A1).
	if hcTerm != "" && herdrPane != "" {
		return IdentidadeSessao{}, &output.Error{
			Code:     "sessao_ambigua",
			Cause:    fmt.Sprintf("variáveis conflitantes no ambiente: HC_TERMINAL_ID=%q e HERDR_PANE_ID=%q simultâneos", hcTerm, herdrPane),
			Recovery: "limpe a variável herdada do outro runtime ou passe --runtime explicitamente",
			Exit:     output.ExitUsage,
		}
	}
	if hcTerm != "" {
		return IdentidadeSessao{
			Runtime: RuntimeHerdrCore,
			Canal:   hcSess,
			Address: hcTerm,
		}, nil
	}
	if herdrPane != "" {
		canal := herdrSock
		if canal == "" {
			canal = herdrSess
		}
		return IdentidadeSessao{
			Runtime:     RuntimeHerdr,
			Canal:       canal,
			Address:     herdrPane,
			WorkspaceID: herdrWS,
		}, nil
	}

	// Sem variável de painel (ex.: daemon ou terminal externo).
	if explicito != "" {
		rt, err := central.NormalizarRuntime(explicito)
		if err != nil {
			return IdentidadeSessao{}, err
		}
		canal := hcSess
		if rt == RuntimeHerdr {
			canal = herdrSock
			if canal == "" {
				canal = herdrSess
			}
		}
		return IdentidadeSessao{Runtime: rt, Canal: canal}, nil
	}

	if hcSess != "" && herdrSock == "" && herdrSess == "" {
		return IdentidadeSessao{Runtime: RuntimeHerdrCore, Canal: hcSess}, nil
	}
	if (herdrSock != "" || herdrSess != "") && hcSess == "" {
		canal := herdrSock
		if canal == "" {
			canal = herdrSess
		}
		return IdentidadeSessao{Runtime: RuntimeHerdr, Canal: canal}, nil
	}
	if hcSess != "" && (herdrSock != "" || herdrSess != "") {
		return IdentidadeSessao{}, &output.Error{
			Code:     "sessao_ambigua",
			Cause:    "HC_SESSION e HERDR_SOCKET_PATH/HERDR_SESSION definidos simultaneamente sem ORQ_RUNTIME",
			Recovery: "defina ORQ_RUNTIME=herdr-core ou ORQ_RUNTIME=herdr (ou remova a variável do outro runtime)",
			Exit:     output.ExitUsage,
		}
	}

	if temHC && temHerdr {
		return IdentidadeSessao{}, &output.Error{
			Code:     "sessao_ambigua",
			Cause:    "ambos os runtimes (hc e herdr) estão disponíveis e nenhuma sessão ou ORQ_RUNTIME foi informada",
			Recovery: "defina ORQ_RUNTIME=herdr-core ou ORQ_RUNTIME=herdr no ambiente ou em ~/.config/orq/orq.env",
			Exit:     output.ExitUsage,
		}
	}
	if temHC {
		return IdentidadeSessao{Runtime: RuntimeHerdrCore}, nil
	}
	if temHerdr {
		return IdentidadeSessao{Runtime: RuntimeHerdr}, nil
	}
	return IdentidadeSessao{}, &output.Error{
		Code:     "runtime_indisponivel",
		Cause:    "nem hc (herdr-core) nem herdr legado foram encontrados",
		Recovery: "instale o herdr-core (hc >= 0.1.23) ou defina ORQ_HC_BIN / ORQ_HERDR_BIN",
		Exit:     output.ExitUsage,
	}
}
