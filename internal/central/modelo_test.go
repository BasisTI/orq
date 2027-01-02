package central

import "testing"

func TestFamiliaDe(t *testing.T) {
	casos := []struct {
		id, chave, letra string
		ok               bool
	}{
		{"claude-fable-5-2", "claude", "C", true},
		{"Claude-Opus-5-5", "claude", "C", true},
		{"anthropic/claude-opus-4-6", "claude", "C", true},
		{"openrouter/anthropic/claude-sonnet-4-6", "claude", "C", true},
		{"gpt-5.5-codex", "gpt", "O", true},
		{"openrouter/openai/gpt-5.5", "gpt", "O", true},
		{"deepseek-v4-pro", "deepseek", "D", true},
		{"deepseek", "deepseek", "D", true},
		{"opencode-go/deepseek-v4.1-flash", "deepseek", "D", true},
		{"openrouter/deepseek/deepseek-r1", "deepseek", "D", true},
		{"glm-5", "glm", "Z", true},
		{"glm", "glm", "Z", true},
		{"chatglm-4", "glm", "Z", true},
		{"chatglm", "glm", "Z", true},
		{"opencode-go/glm-5.3-flash", "glm", "Z", true},
		{"openrouter/z-ai/glm-5", "glm", "Z", true},
		{"openrouter/zhipu/chatglm-6b", "glm", "Z", true},
		{"kimi-k3", "kimi", "K", true},
		{"kimi", "kimi", "K", true},
		{"opencode-go/kimi-k3.2-flash", "kimi", "K", true},
		{"moonshotai/kimi-k3.2-flash", "kimi", "K", true},
		{"gemini-3-pro", "gemini", "G", true},
		{"google/gemini-4-neon-medium", "gemini", "G", true},
		{"llama-4", "", "", false},
		{"openrouter/meta-llama/llama-4", "", "", false},
		{"opencode-go/", "", "", false},
		{"claude", "", "", false},
		{"", "", "", false},
	}
	for _, c := range casos {
		f, ok := FamiliaDe(c.id)
		if ok != c.ok || f.Chave != c.chave || f.Letra != c.letra {
			t.Errorf("FamiliaDe(%q) = %+v, %v", c.id, f, ok)
		}
	}
}

func TestRotuloModelo(t *testing.T) {
	med := "medium"
	vazio := ""
	for _, c := range []struct {
		id      string
		esforco *string
		quer    string
	}{
		{"claude-fable-5-2", &med, "fable-5-2 medium"},
		{"claude-fable-5-2", nil, "fable-5-2"},
		{"claude-fable-5-2", &vazio, "fable-5-2"},
		{"anthropic/claude-opus-4-6", &med, "opus-4-6 medium"},
		{"gpt-5.5", &med, "gpt-5.5 medium"},
		{"opencode-go/deepseek-v4.1-flash", &med, "deepseek-v4.1-flash medium"},
		{"opencode-go/kimi-k3.2-flash", nil, "kimi-k3.2-flash"},
		{"openrouter/z-ai/glm-5", nil, "glm-5"},
		{"openrouter/meta-llama/llama-4", nil, "llama-4"},
		{"opencode-go/", nil, "opencode-go/"},
		{"llama-4", nil, "llama-4"},
		{"claude-", nil, "claude-"},
	} {
		if got := RotuloModelo(c.id, c.esforco); got != c.quer {
			t.Errorf("RotuloModelo(%q) = %q, quer %q", c.id, got, c.quer)
		}
	}
}
