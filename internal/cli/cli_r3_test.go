package cli

import (
	"context"
	"path/filepath"
	"testing"
)

func TestR3_S14_DoctorEPluginDoctorDesktopSemHerdrNemGo(t *testing.T) {
	dir := t.TempDir()
	env := func(k string) string {
		switch k {
		case "ORQ_RUNTIME":
			return "herdr-core"
		case "ORQ_HERDR_BIN":
			return filepath.Join(dir, "ausente-herdr")
		case "ORQ_GO_BIN":
			return filepath.Join(dir, "ausente-go")
		case "ORQ_HC_BIN":
			return filepath.Join(dir, "ausente-hc")
		case "PATH":
			return dir
		case "HOME":
			return dir
		case "ORQ_STATE_DIR":
			return filepath.Join(dir, "state")
		default:
			return ""
		}
	}
	a := &App{Env: env}
	d := a.doctor(context.Background(), "")
	achouHerdr, achouGo := false, false
	for _, it := range d.Itens {
		switch it.Nome {
		case "binario herdr":
			achouHerdr = true
			if it.Estado == "erro" {
				t.Fatalf("S14: no perfil Desktop, binario herdr não pode ser 'erro': %+v", it)
			}
		case "binario go":
			achouGo = true
			if it.Estado == "erro" {
				t.Fatalf("S14: no perfil Desktop, binario go não pode ser 'erro': %+v", it)
			}
		}
	}
	if !achouHerdr || !achouGo {
		t.Fatalf("esperado itens binario herdr (%v) e binario go (%v) no diagnóstico", achouHerdr, achouGo)
	}
}
