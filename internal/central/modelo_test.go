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
		{"kimi-k2", "kimi", "K", true},
		{"kimi-k3", "kimi", "K", true},
		{"kimi", "kimi", "K", true},
		{"opencode-go/kimi-k3.2-flash", "kimi", "K", true},
		{"moonshotai/kimi-k3.2-flash", "kimi", "K", true},
		{"openrouter/moonshotai/kimi-k2.5", "kimi", "K", true},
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

func TestNormalizarEFamiliasEquivalentes(t *testing.T) {
	for _, c := range []struct {
		in, quer string
	}{
		{"kimi-k3", "kimi"},
		{"KIMI-K3", "kimi"},
		{"  kimi  ", "kimi"},
		{"chatglm", "glm"},
		{"ChatGLM", "glm"},
		{"glm", "glm"},
		{"deepseek", "deepseek"},
		{"", ""},
	} {
		if got := NormalizarFamilia(c.in); got != c.quer {
			t.Errorf("NormalizarFamilia(%q) = %q, quer %q", c.in, got, c.quer)
		}
	}

	for _, c := range []struct {
		a, b string
		quer bool
	}{
		{"kimi", "kimi-k3", true},
		{"kimi-k3", "kimi", true},
		{"KIMI-K3", "kimi", true},
		{"glm", "chatglm", true},
		{"chatglm", "GLM", true},
		{"deepseek", "kimi-k3", false},
		{"kimi", "glm", false},
		{"", "", false},
		{"kimi", "", false},
	} {
		if got := FamiliasEquivalentes(c.a, c.b); got != c.quer {
			t.Errorf("FamiliasEquivalentes(%q, %q) = %v, quer %v", c.a, c.b, got, c.quer)
		}
	}
}

func TestValidarIdentidadeEfetivaControleKimiK3(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	for _, esperadoFam := range []string{"kimi", "kimi-k3"} {
		dc := ControleDespacho{
			EsperadoModelo:  "opencode-go/kimi-k3.2-flash",
			EsperadoEsforco: "low",
			EsperadoFamilia: esperadoFam,
		}
		for _, fam := range []*string{nil, strPtr(""), strPtr("kimi"), strPtr("kimi-k3")} {
			_, _, _, err := validarIdentidadeEfetivaControle(dc, strPtr("opencode-go/kimi-k3.2-flash"), strPtr("low"), fam, "na revisão (aprovada)", true)
			if err != nil {
				t.Errorf("esperado=%q fam=%v: esperava aceite, veio erro: %v", esperadoFam, fam, err)
			}
		}
		if _, _, _, err := validarIdentidadeEfetivaControle(dc, strPtr("opencode-go/kimi-k3.2-flash"), strPtr("low"), strPtr("deepseek"), "na revisão (aprovada)", true); err == nil {
			t.Errorf("esperado=%q fam=deepseek deveria falhar por divergência", esperadoFam)
		}
	}
}
