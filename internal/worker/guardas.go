package worker

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/central"
)

// NormalizarHarness reduz variações comuns de nome de harness para o formato canônico.
func NormalizarHarness(h string) string {
	s := strings.ToLower(strings.TrimSpace(h))
	switch s {
	case "claude-code", "claude":
		return "claude"
	case "antigravity", "agy":
		return "agy"
	case "codex":
		return "codex"
	default:
		return s
	}
}

// InferirFamilia deduz a família do modelo/harness quando não fornecida explicitamente.
func InferirFamilia(harness, modelo string) string {
	if f, ok := central.FamiliaDe(modelo); ok {
		return f.Chave
	}
	m := strings.ToLower(strings.TrimSpace(modelo))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case strings.Contains(m, "claude"):
		return "claude"
	case strings.Contains(m, "gemini"):
		return "gemini"
	case strings.Contains(m, "gpt"), strings.Contains(m, "codex"), strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"):
		return "gpt"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "chatglm"), strings.Contains(m, "glm"):
		return "glm"
	case strings.Contains(m, "kimi"):
		return "kimi"
	}
	switch NormalizarHarness(harness) {
	case "claude":
		return "claude"
	case "agy", "gemini":
		return "gemini"
	case "codex":
		return "gpt"
	default:
		return ""
	}
}

// ValidarGuardasHarness aplica as guardas embutidas obrigatórias da US #192:
//   - `agy`: rejeita `--settings` (ou `--settings=...`) e `--dangerously-skip-permissions`.
//   - `codex`: exige `--no-daemon`.
//
// Quando `harness` é omitido e o executável vem no argv direto (`-- codex ...` ou
// `-- agy --settings ...`), valida sobre o executável efetivo (`args[0]`) e seus
// argumentos (`args[1:]`).
func ValidarGuardasHarness(harness string, args []string) *ErroDetalhes {
	h := NormalizarHarness(harness)
	efetivos := args
	if h == "" && len(args) > 0 {
		h = NormalizarHarness(filepath.Base(strings.TrimSpace(args[0])))
		efetivos = args[1:]
	}
	switch h {
	case "agy":
		for _, a := range efetivos {
			arg := strings.TrimSpace(a)
			if arg == "--settings" || strings.HasPrefix(arg, "--settings=") {
				return &ErroDetalhes{
					Codigo:   "uso",
					Mensagem: "o harness agy não aceita a flag --settings",
					Dica:     "remova --settings dos argumentos passados após -- ao abrir um worker agy",
				}
			}
			if arg == "--dangerously-skip-permissions" || strings.HasPrefix(arg, "--dangerously-skip-permissions=") {
				return &ErroDetalhes{
					Codigo:   "uso",
					Mensagem: "o harness agy não aceita a flag --dangerously-skip-permissions",
					Dica:     "remova --dangerously-skip-permissions dos argumentos do agy",
				}
			}
		}
	case "codex":
		temNoDaemon := false
		for _, a := range efetivos {
			if strings.TrimSpace(a) == "--no-daemon" {
				temNoDaemon = true
				break
			}
		}
		if !temNoDaemon {
			return &ErroDetalhes{
				Codigo:   "uso",
				Mensagem: "o harness codex exige a flag --no-daemon",
				Dica:     "passe --no-daemon nos argumentos do codex (ex.: orq worker abrir <nome> --harness codex -- --no-daemon ...)",
			}
		}
	}
	return nil
}

// NormalizarTecla converte nomes de teclas lógicas para a forma canônica aceita pelos backends.
func NormalizarTecla(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return "", fmt.Errorf("tecla vazia")
	}
	switch t {
	case "enter", "return", "cr", "ret":
		return "enter", nil
	case "esc", "escape":
		return "esc", nil
	case "tab":
		return "tab", nil
	case "space", "spc":
		return "space", nil
	case "backspace", "bs", "bspace":
		return "backspace", nil
	case "delete", "del":
		return "delete", nil
	case "up", "down", "left", "right", "home", "end", "pageup", "pagedown":
		return t, nil
	case "c-c", "ctrl-c", "ctrl+c":
		return "ctrl+c", nil
	case "c-d", "ctrl-d", "ctrl+d":
		return "ctrl+d", nil
	case "c-z", "ctrl-z", "ctrl+z":
		return "ctrl+z", nil
	case "c-l", "ctrl-l", "ctrl+l":
		return "ctrl+l", nil
	}
	if strings.HasPrefix(t, "ctrl-") && len(t) > 5 {
		return "ctrl+" + t[5:], nil
	}
	if strings.HasPrefix(t, "c-") && len(t) == 3 {
		return "ctrl+" + t[2:], nil
	}
	if strings.HasPrefix(t, "alt-") && len(t) > 4 {
		return "alt+" + t[4:], nil
	}
	return t, nil
}
