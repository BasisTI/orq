package runtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
)

// HerdrLegado encapsula o runtime `herdr` CLI/TUI em maintenance mode (D1 + D2).
type HerdrLegado struct {
	Ferramentas enriquecer.Ferramentas
	Canal       string // HERDR_SOCKET_PATH ou HERDR_SESSION
}

var (
	_ Identificador = (*HerdrLegado)(nil)
	_ Leitor        = (*HerdrLegado)(nil)
	_ Renomeador    = (*HerdrLegado)(nil)
)

func (h *HerdrLegado) Nome() string { return RuntimeHerdr }

func (h *HerdrLegado) CoreInfo(ctx context.Context) (InfoCore, error) {
	out, err := h.Ferramentas.Rodar(ctx, "herdr", "--version")
	if err != nil {
		return InfoCore{}, err
	}
	return InfoCore{
		CoreID:  h.Canal,
		Version: string(out),
	}, nil
}

func (h *HerdrLegado) Snapshot(ctx context.Context) (central.SessaoHerdr, error) {
	s, err := h.Ferramentas.ConsultarHerdr(ctx)
	if err != nil {
		return central.SessaoHerdr{}, err
	}
	s.Runtime = RuntimeHerdr
	s.CanalRuntime = h.Canal
	return s, nil
}

func (h *HerdrLegado) ListarTerminais(ctx context.Context, _ bool) ([]TerminalInfo, error) {
	s, err := h.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TerminalInfo, 0, len(s.Panes))
	for id, p := range s.Panes {
		out = append(out, TerminalInfo{
			Address:  id,
			Name:     p.Nome,
			State:    "live",
			Identity: p.Agente,
			Status:   p.Status,
			Reported: p.Status != "" && p.Status != "unknown",
			Cwd:      p.Cwd,
		})
	}
	return out, nil
}

func (h *HerdrLegado) ObterTerminal(ctx context.Context, addr string) (TerminalInfo, error) {
	out, err := h.Ferramentas.Rodar(ctx, "herdr", "agent", "get", addr)
	if err != nil {
		return TerminalInfo{}, err
	}
	var r struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
				Name   string `json:"name"`
				Agent  string `json:"agent"`
			} `json:"agent"`
		} `json:"result"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return TerminalInfo{}, err
	}
	if r.Error != nil {
		return TerminalInfo{}, fmt.Errorf("herdr agent get: %s", r.Error.Code)
	}
	return TerminalInfo{
		Address:  addr,
		Name:     r.Result.Agent.Name,
		Identity: r.Result.Agent.Agent,
		State:    "live",
		Status:   r.Result.Agent.Status,
		Reported: r.Result.Agent.Status != "" && r.Result.Agent.Status != "unknown",
	}, nil
}

func (h *HerdrLegado) LerSaida(ctx context.Context, addr string, linhas int) (string, error) {
	args := []string{"pane", "read", addr}
	if linhas > 0 {
		args = append(args, "--lines", fmt.Sprintf("%d", linhas))
	}
	out, err := h.Ferramentas.Rodar(ctx, "herdr", args...)
	return string(out), err
}

func (h *HerdrLegado) Renomear(ctx context.Context, addr, nome string) error {
	r := h.Ferramentas.RenomearPane(ctx, addr, nome, true, true)
	if len(r.Erros) > 0 {
		return fmt.Errorf("%s", r.Erros[0])
	}
	return nil
}
