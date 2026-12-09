package cli

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/upgrade"
)

func TestMontarVersaoInfoEFormatoTexto(t *testing.T) {
	apiTag := fmt.Sprintf("api v%d", api.Versao)

	casos := []struct {
		nome       string
		versaoLD   string
		commitLD   string
		buildInfo  *debug.BuildInfo
		querVersao string
		querCommit string
		querTexto  string
	}{
		{
			nome:       "calver com commit via ldflags",
			versaoLD:   "2026.12.09.10",
			commitLD:   "86ebfdc1234567890abcdef1234567890abcdef1",
			querVersao: "2026.12.09.10",
			querCommit: "86ebfdc1234567890abcdef1234567890abcdef1",
			querTexto:  "orq 2026.12.09.10 (86ebfdc) · " + apiTag,
		},
		{
			nome:       "normaliza prefixo production da tag da imagem",
			versaoLD:   "production-2026.12.09.10",
			commitLD:   "86ebfdc1234567890",
			querVersao: "2026.12.09.10",
			querCommit: "86ebfdc1234567890",
			querTexto:  "orq 2026.12.09.10 (86ebfdc) · " + apiTag,
		},
		{
			nome:       "normaliza prefixo v de tag",
			versaoLD:   "v2026.12.09",
			commitLD:   "86ebfdc1234567890",
			querVersao: "2026.12.09",
			querCommit: "86ebfdc1234567890",
			querTexto:  "orq 2026.12.09 (86ebfdc) · " + apiTag,
		},
		{
			nome:     "pseudo-versao do go install converte data para Sao_Paulo e preserva commit",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.0.0-20261210013000-86ebfdc12345"},
			},
			querVersao: "2026.12.09",
			querCommit: "86ebfdc12345",
			querTexto:  "orq 2026.12.09 (86ebfdc) · " + apiTag,
		},
		{
			nome:     "pseudo-versao apos tag do go install",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.4.1-0.20261209150000-abcdef123456"},
			},
			querVersao: "2026.12.09",
			querCommit: "abcdef123456",
			querTexto:  "orq 2026.12.09 (abcdef1) · " + apiTag,
		},
		{
			nome:     "pseudo-versao com +dirty do go build local",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.0.0-20261209225344-bd01e12fb35e+dirty"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "bd01e12fb35ed0bc86994f6eff4a9f7aac05323e"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			querVersao: "2026.12.09-dirty",
			querCommit: "bd01e12fb35ed0bc86994f6eff4a9f7aac05323e",
			querTexto:  "orq 2026.12.09-dirty (bd01e12) · " + apiTag,
		},
		{
			nome:     "tag de modulo sem commit",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.4.0"},
			},
			querVersao: "0.4.0",
			querCommit: "",
			querTexto:  "orq 0.4.0 · " + apiTag,
		},
		{
			nome:     "build local sem ldflags usa vcs.time e vcs.revision",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "(devel)"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "86ebfdc1234567890"},
					{Key: "vcs.time", Value: "2026-12-10T01:30:00Z"},
					{Key: "vcs.modified", Value: "false"},
				},
			},
			querVersao: "2026.12.09",
			querCommit: "86ebfdc1234567890",
			querTexto:  "orq 2026.12.09 (86ebfdc) · " + apiTag,
		},
		{
			nome:     "build local sujo acrescenta dirty",
			versaoLD: "dev",
			buildInfo: &debug.BuildInfo{
				Main: debug.Module{Version: "(devel)"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "86ebfdc1234567890"},
					{Key: "vcs.time", Value: "2026-12-09T18:00:00Z"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			querVersao: "2026.12.09-dirty",
			querCommit: "86ebfdc1234567890",
			querTexto:  "orq 2026.12.09-dirty (86ebfdc) · " + apiTag,
		},
		{
			nome:       "fallback limpo sem ldflags e sem vcs",
			versaoLD:   "dev",
			querVersao: "dev",
			querCommit: "",
			querTexto:  "orq dev · " + apiTag,
		},
		{
			nome:       "nao repete commit quando a versao ja eh o proprio hash",
			versaoLD:   "86ebfdc",
			commitLD:   "86ebfdc1234567890",
			querVersao: "86ebfdc",
			querCommit: "86ebfdc1234567890",
			querTexto:  "orq 86ebfdc · " + apiTag,
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			got := montarVersaoInfo(tc.versaoLD, tc.commitLD, tc.buildInfo)
			if got.Versao != tc.querVersao || got.Commit != tc.querCommit || got.Schema != central.Schema() || got.API != api.Versao {
				t.Fatalf("montarVersaoInfo = %+v, quer versao=%q commit=%q schema=%d api=%d",
					got, tc.querVersao, tc.querCommit, central.Schema(), api.Versao)
			}
			if txt := formatarVersaoTexto(got); txt != tc.querTexto {
				t.Fatalf("texto = %q, quer %q", txt, tc.querTexto)
			}
		})
	}
}

func TestVersionCLITextoEJSON(t *testing.T) {
	versaoOrig, commitOrig := Version, Commit
	t.Cleanup(func() {
		Version, Commit = versaoOrig, commitOrig
	})
	Version = "2026.12.09.10"
	Commit = "86ebfdc1234567890abcdef1234567890abcdef1"

	env := ambiente(t)

	txt := strings.TrimSpace(ok(t, env, "--output", "text", "version"))
	querTxt := fmt.Sprintf("orq 2026.12.09.10 (86ebfdc) · api v%d", api.Versao)
	if txt != querTxt {
		t.Fatalf("texto = %q, quer %q", txt, querTxt)
	}

	raw := ok(t, env, "--output", "json", "version")
	var info upgrade.Info
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatalf("json inválido %q: %v", raw, err)
	}
	if info.Versao != "2026.12.09.10" || info.Commit != Commit || info.Schema != central.Schema() || info.API != api.Versao {
		t.Fatalf("upgrade.Info = %+v", info)
	}
}
