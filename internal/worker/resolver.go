package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	toml "github.com/pelletier/go-toml/v2"
)

// ConsultaCentral é a sub-interface mínima da Central usada por `internal/worker`.
type ConsultaCentral interface {
	RegistrarWorker(ctx context.Context, r central.WorkerRegistro) (central.WorkerSessao, error)
	AtualizarWorker(ctx context.Context, u central.WorkerAtualizacao) (central.WorkerSessao, error)
	ConsultarWorkerAtivo(ctx context.Context, f central.FiltroWorkerAtivo) (*central.WorkerSessao, error)
	ListarWorkersAtivos(ctx context.Context, f central.FiltroWorkers) ([]central.WorkerSessao, error)
}

// RegistradorEnvioWorker é a extensão opcional (API v31+) para registrar tentativas de
// `orq worker enviar` em modo estritamente best-effort, sem quebrar implementações anteriores.
type RegistradorEnvioWorker interface {
	RegistrarEnvioWorker(ctx context.Context, e central.EnvioWorkerEvento) error
}

// PedidoResolucao reúne as entradas da resolução de backend (Opção C).
type PedidoResolucao struct {
	FlagBackend string
	NomeAlvo    string
	OndaID      int64
	Env         func(string) string
	Store       ConsultaCentral
	ConfigPath  string
	WorkDir     string
}

// ResolucaoBackend descreve o backend escolhido e sua origem.
type ResolucaoBackend struct {
	Backend        string
	Origem         string
	RegistroAtivo  *central.WorkerSessao
	Avisos         []string
	DoAmbienteTerm bool // true quando resolvido no passo 3 (HC_TERMINAL_ID / HERDR_ENV)
}

// NormalizarBackend aceita "herdr", "hc" e "herdr-core" (normalizado para "hc").
func NormalizarBackend(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case BackendHerdr:
		return BackendHerdr, nil
	case BackendHC, central.RuntimeHerdrCore:
		return BackendHC, nil
	default:
		return "", fmt.Errorf("backend %q inválido (use herdr ou hc)", raw)
	}
}

// ResolverBackend aplica estritamente a precedência da Opção C (US #192):
//  1. --backend <herdr|hc>
//  2. ORQ_BACKEND=<herdr|hc>
//  3. HC_TERMINAL_ID (não vazio) -> hc; senão HERDR_ENV=1 -> herdr
//  4. Central (PostgreSQL), quando sem env var de terminal e há registro ativo exato
//  5. config/orquestrador.toml ([ambientes.<nome>].runtime)
//  6. Falha fechada: backend_indefinido (exit 2) — nunca infere pelo PATH.
func ResolverBackend(ctx context.Context, p PedidoResolucao) (ResolucaoBackend, *ErroDetalhes) {
	env := p.Env
	if env == nil {
		env = func(string) string { return "" }
	}

	// 1. Flag --backend
	if f := strings.TrimSpace(p.FlagBackend); f != "" {
		b, err := NormalizarBackend(f)
		if err != nil {
			return ResolucaoBackend{}, &ErroDetalhes{
				Codigo:   "uso",
				Mensagem: err.Error(),
				Dica:     "passe --backend herdr ou --backend hc",
			}
		}
		return ResolucaoBackend{Backend: b, Origem: OrigemFlag}, nil
	}

	// 2. Env ORQ_BACKEND
	if e := strings.TrimSpace(env("ORQ_BACKEND")); e != "" {
		b, err := NormalizarBackend(e)
		if err != nil {
			return ResolucaoBackend{}, &ErroDetalhes{
				Codigo:   "uso",
				Mensagem: "ORQ_BACKEND inválido: " + err.Error(),
				Dica:     "defina ORQ_BACKEND=herdr ou ORQ_BACKEND=hc",
			}
		}
		return ResolucaoBackend{Backend: b, Origem: OrigemEnvOrqBackend}, nil
	}

	// 3. Ambiente do chamador: HC_TERMINAL_ID -> hc; senão HERDR_ENV=1 -> herdr
	if strings.TrimSpace(env("HC_TERMINAL_ID")) != "" {
		return ResolucaoBackend{
			Backend:        BackendHC,
			Origem:         OrigemEnvHCTerminalID,
			DoAmbienteTerm: true,
		}, nil
	}
	if strings.TrimSpace(env("HERDR_ENV")) == "1" {
		return ResolucaoBackend{
			Backend:        BackendHerdr,
			Origem:         OrigemEnvHerdrEnv,
			DoAmbienteTerm: true,
		}, nil
	}

	// 4. Central (PostgreSQL) quando não há env var de terminal.
	if p.Store != nil && strings.TrimSpace(p.NomeAlvo) != "" {
		w, err := p.Store.ConsultarWorkerAtivo(ctx, central.FiltroWorkerAtivo{
			Nome:   strings.TrimSpace(p.NomeAlvo),
			OndaID: p.OndaID,
		})
		if err == nil && w != nil && w.Ativo && w.Nome == strings.TrimSpace(p.NomeAlvo) && strings.TrimSpace(w.IDNativo) != "" {
			if nb, errB := NormalizarBackend(w.Backend); errB == nil {
				return ResolucaoBackend{
					Backend:       nb,
					Origem:        OrigemCentral,
					RegistroAtivo: w,
				}, nil
			}
		}
	}

	// 5. config/orquestrador.toml ([ambientes.<nome>].runtime)
	if b, ok := lerBackendDeConfig(p.ConfigPath, p.WorkDir, env); ok {
		return ResolucaoBackend{
			Backend: b,
			Origem:  OrigemConfig,
		}, nil
	}

	// 6. Falha fechada (nunca infere pelo PATH).
	return ResolucaoBackend{}, &ErroDetalhes{
		Codigo:   "backend_indefinido",
		Mensagem: "não foi possível determinar o backend (nem --backend, nem ORQ_BACKEND, nem HC_TERMINAL_ID/HERDR_ENV=1, nem registro ativo na Central, nem config/orquestrador.toml)",
		Dica:     "passe --backend hc|herdr, defina ORQ_BACKEND=hc|herdr ou configure [ambientes.<nome>].runtime em config/orquestrador.toml",
	}
}

func lerBackendDeConfig(configPath, workDir string, env func(string) string) (string, bool) {
	caminhos := candidatosConfig(configPath, workDir, env)
	for _, c := range caminhos {
		if c == "" {
			continue
		}
		data, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		var doc struct {
			Ambientes map[string]struct {
				Runtime string `toml:"runtime"`
			} `toml:"ambientes"`
		}
		if err := toml.Unmarshal(data, &doc); err != nil {
			continue
		}
		if len(doc.Ambientes) == 0 {
			continue
		}
		// Prioriza ambiente "local" quando presente; caso contrário ordena alfabeticamente.
		if amb, ok := doc.Ambientes["local"]; ok && strings.TrimSpace(amb.Runtime) != "" {
			if nb, err := NormalizarBackend(amb.Runtime); err == nil {
				return nb, true
			}
		}
		nomes := make([]string, 0, len(doc.Ambientes))
		for k := range doc.Ambientes {
			nomes = append(nomes, k)
		}
		sort.Strings(nomes)
		for _, k := range nomes {
			if rt := strings.TrimSpace(doc.Ambientes[k].Runtime); rt != "" {
				if nb, err := NormalizarBackend(rt); err == nil {
					return nb, true
				}
			}
		}
	}
	return "", false
}

func candidatosConfig(configPath, workDir string, env func(string) string) []string {
	var out []string
	if p := strings.TrimSpace(configPath); p != "" {
		out = append(out, p)
	}
	if p := strings.TrimSpace(env("ORQ_CONFIG_ORQUESTRADOR")); p != "" {
		out = append(out, p)
	}
	wd := strings.TrimSpace(workDir)
	if wd == "" {
		wd, _ = os.Getwd()
	}
	if wd != "" {
		out = append(out, filepath.Join(wd, "config", "orquestrador.toml"))
	}
	if xdg := strings.TrimSpace(env("XDG_CONFIG_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		out = append(out, filepath.Join(xdg, "orq", "orquestrador.toml"))
	}
	if home := strings.TrimSpace(env("HOME")); home != "" {
		out = append(out, filepath.Join(home, ".config", "orq", "orquestrador.toml"))
	}
	return out
}
