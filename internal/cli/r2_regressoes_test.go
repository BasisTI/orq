package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/upgrade"
)

// TestR2_B8_S15_BarreiraPerfilProcessoEHCSessionNoOrqEnv comprova B8 e S15:
// - URL B no processo nunca herda ORQ_TOKEN_MAQUINA do orq.env que aponta para URL A;
// - HC_SESSION no orq.env é lido e preservado.
func TestR2_B8_S15_BarreiraPerfilProcessoEHCSessionNoOrqEnv(t *testing.T) {
	dir := t.TempDir()
	xdgCfg := filepath.Join(dir, "xdg")
	if err := os.MkdirAll(filepath.Join(xdgCfg, "orq"), 0o700); err != nil {
		t.Fatal(err)
	}
	conteudo := "ORQ_SERVIDOR_URL=https://srv-a.example\nORQ_TOKEN_MAQUINA=tok-a\nHC_SESSION=qa\n"
	if err := os.WriteFile(filepath.Join(xdgCfg, "orq", "orq.env"), []byte(conteudo), 0o600); err != nil {
		t.Fatal(err)
	}
	envProc := func(k string) string {
		switch k {
		case "HOME":
			return dir
		case "XDG_CONFIG_HOME":
			return xdgCfg
		case "ORQ_SERVIDOR_URL":
			return "https://srv-b.example"
		}
		return ""
	}
	resolvido, _ := ambientePlugin(envProc)
	if resolvido("ORQ_SERVIDOR_URL") != "https://srv-b.example" {
		t.Fatalf("URL do processo não venceu: %q", resolvido("ORQ_SERVIDOR_URL"))
	}
	if resolvido("ORQ_TOKEN_MAQUINA") != "" {
		t.Fatalf("B8 falhou: herdou credencial de srv-a com URL srv-b no processo: %q", resolvido("ORQ_TOKEN_MAQUINA"))
	}
	if resolvido("HC_SESSION") != "qa" {
		t.Fatalf("S15 falhou: HC_SESSION descartado do orq.env: %q", resolvido("HC_SESSION"))
	}
}

// TestR2_S15_ResolucaoCoordDesktopEAmbiguidade comprova S15: App.resolucao() resolve
// HC_TERMINAL_ID + HC_SESSION quando --coord e ORQ_COORD são omitidos, e recusa ambiguidade.
func TestR2_S15_ResolucaoCoordDesktopEAmbiguidade(t *testing.T) {
	aDesk := &App{Env: func(k string) string {
		switch k {
		case "HC_TERMINAL_ID":
			return "t7"
		case "HC_SESSION":
			return "qa"
		}
		return ""
	}}
	r, err := aDesk.resolucao()
	if err != nil || r.EnvPane != "t7" || r.EnvRuntime != central.RuntimeHerdrCore || r.EnvCanal != "qa" {
		t.Fatalf("S15 resolução Desktop falhou: %+v err=%v", r, err)
	}

	aAmb := &App{Env: func(k string) string {
		switch k {
		case "HC_TERMINAL_ID":
			return "t7"
		case "HERDR_PANE_ID":
			return "wA:p1"
		}
		return ""
	}}
	if _, err := aAmb.resolucao(); err == nil {
		t.Fatal("S15 esperava recusa em HC_TERMINAL_ID + HERDR_PANE_ID simultâneos")
	}
}

// TestR2_S14_SystemdDiagnosticoExigeUnidadeEDoctorPerfilDesktop comprova S14:
// - DiagnosticarSystemd não reporta unidade instalada quando só o bus D-Bus existe;
// - ehPerfilDesktop reconhece ambiente herdr-core.
func TestR2_S14_SystemdDiagnosticoExigeUnidadeEDoctorPerfilDesktop(t *testing.T) {
	dir := t.TempDir()
	xdgRun := filepath.Join(dir, "run")
	_ = os.MkdirAll(xdgRun, 0o700)
	_ = os.WriteFile(filepath.Join(xdgRun, "bus"), nil, 0o600)

	env := func(k string) string {
		switch k {
		case "HOME":
			return dir
		case "XDG_CONFIG_HOME":
			return filepath.Join(dir, "cfg")
		case "XDG_RUNTIME_DIR":
			return xdgRun
		case "ORQ_RUNTIME":
			return "herdr-core"
		}
		return ""
	}
	ds := upgrade.DiagnosticarSystemd(env)
	if ds.UnidadeExiste || ds.Causa == "" {
		t.Fatalf("S14 falhou: unit ausente deveria reportar causa acionável: %+v", ds)
	}
	if !ehPerfilDesktop(env) {
		t.Fatal("S14 falhou: ehPerfilDesktop deveria retornar true com ORQ_RUNTIME=herdr-core")
	}
}
