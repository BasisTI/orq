package cli

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/upgrade"
)

// Version é definida no build com -ldflags "-X github.com/BasisTI/orq/internal/cli.Version=...".
// Usa CalVer (ex.: 2026.12.09.10 ou 2026.12.09); sem ldflags, deriva a data do commit gravada pelo
// Go (pseudo-versão ou vcs.time) e cai para "dev".
var Version = "dev"

// Commit é o commit completo do build, definido com -ldflags "-X github.com/BasisTI/orq/internal/cli.Commit=...".
// Sem ele, vale o vcs.revision do go build ou o commit que a versão carrega (go install @ref).
var Commit = ""

// versaoInfo é a saída de orq version. O orq upgrade lê o commit para conferir se os binários
// estão na mesma versão e a API para saber se cada um fala com o orq servidor; o schema é o do
// banco que o orq servidor deste binário atende.
type versaoInfo struct {
	Versao string `json:"versao"`
	Commit string `json:"commit,omitempty"`
	Schema int    `json:"schema"`
	API    int    `json:"api"`
	APIMin int    `json:"api_min,omitempty"`
}

// moduleVersion casa a versão de módulo que `go install …@versão` grava.
var moduleVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// pseudoVersion casa as pseudo-versões geradas pelo Go (`v0.0.0-YYYYMMDDHHMMSS-abcdefabcdef`,
// variantes após tag e o sufixo `+dirty` do Go 1.24+), capturando o timestamp UTC, o commit e
// o metadado de build opcional.
var pseudoVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]*\.|-)(\d{14})-([0-9a-f]{12})(?:\+([0-9A-Za-z.-]+))?$`)

// versaoAtual monta as informações de versão do binário corrente.
func versaoAtual() versaoInfo {
	info, _ := debug.ReadBuildInfo()
	return montarVersaoInfo(Version, Commit, info)
}

func montarVersaoInfo(versaoLD, commitLD string, info *debug.BuildInfo) versaoInfo {
	v := normalizarVersao(versaoLD)

	var mainVer, vcsRev, vcsTime string
	var vcsModified bool
	if info != nil {
		mainVer = strings.TrimSpace(info.Main.Version)
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				vcsRev = strings.TrimSpace(s.Value)
			case "vcs.time":
				vcsTime = strings.TrimSpace(s.Value)
			case "vcs.modified":
				vcsModified = s.Value == "true"
			}
		}
	}

	if v == "dev" {
		if calver, ok := calverDePseudoVersao(mainVer, vcsModified); ok {
			v = calver
		} else if moduleVersion.MatchString(mainVer) {
			v = normalizarVersao(mainVer)
		} else if calver, ok := calverDeRFC3339(vcsTime); ok {
			v = calver
			if vcsModified {
				v += "-dirty"
			}
		}
	}

	commit := strings.TrimSpace(commitLD)
	if commit == "" {
		commit = vcsRev
	}
	if commit == "" && mainVer != "" {
		commit = upgrade.CommitDe(mainVer)
	}
	if commit == "" {
		commit = upgrade.CommitDe(v)
	}

	return versaoInfo{
		Versao: v,
		Commit: commit,
		Schema: central.Schema(),
		API:    api.Versao,
		APIMin: api.VersaoMinima,
	}
}

func normalizarVersao(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "production-")
	if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		v = v[1:]
	}
	if v == "" {
		return "dev"
	}
	return v
}

func calverDePseudoVersao(mainVer string, vcsModified bool) (string, bool) {
	m := pseudoVersion.FindStringSubmatch(mainVer)
	if m == nil {
		return "", false
	}
	t, err := time.Parse("20060102150405", m[1])
	if err != nil {
		return "", false
	}
	v := t.In(hora.Fuso).Format("2006.01.02")
	if vcsModified || strings.Contains(m[3], "dirty") {
		v += "-dirty"
	}
	return v, true
}

func calverDeRFC3339(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", false
	}
	return t.In(hora.Fuso).Format("2006.01.02"), true
}

func commitCurto(commit string) string {
	commit = strings.TrimSpace(commit)
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func formatarVersaoTexto(info versaoInfo) string {
	var b strings.Builder
	b.WriteString("orq ")
	b.WriteString(info.Versao)
	if c := commitCurto(info.Commit); c != "" && !versaoEhCommit(info.Versao, info.Commit) {
		b.WriteString(" (")
		b.WriteString(c)
		b.WriteByte(')')
	}
	fmt.Fprintf(&b, " · api v%d", info.API)
	return b.String()
}

// versaoEhCommit evita repetir o hash quando a versão injetada já é o próprio commit (ex.: "86ebfdc").
func versaoEhCommit(versao, commit string) bool {
	v := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(versao), "-dirty"))
	c := strings.ToLower(strings.TrimSpace(commit))
	return len(v) >= 7 && strings.HasPrefix(c, v)
}
