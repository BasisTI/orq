package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/hcfalso"
)

func TestDoctorDesktopHelloSemPIDConsultaServerStatusEPrecedenciaEnv(t *testing.T) {
	dir := t.TempDir()
	xdgCfg := filepath.Join(dir, "xdg-cfg")
	xdgRun := filepath.Join(dir, "xdg-run")
	if err := os.MkdirAll(filepath.Join(xdgCfg, "orq"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(xdgCfg, "herdr", "plugins", "config", "orq"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(xdgRun, 0o700); err != nil {
		t.Fatal(err)
	}
	// Cria bus simulado para sessão systemd --user.
	if err := os.WriteFile(filepath.Join(xdgRun, "bus"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Precedência estrita de orq.env (A7): XDG define URL sem token -> não herda token do legado!
	if err := os.WriteFile(filepath.Join(xdgCfg, "orq", "orq.env"), []byte("ORQ_SERVIDOR_URL=http://127.0.0.1:8377\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdgCfg, "herdr", "plugins", "config", "orq", "orq.env"),
		[]byte("ORQ_SERVIDOR_URL=https://antigo.example\nORQ_TOKEN_MAQUINA=tok-legado\nORQ_TMP_DIR=/tmp/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	baseEnv := func(k string) string {
		switch k {
		case "HOME":
			return dir
		case "XDG_CONFIG_HOME":
			return xdgCfg
		case "XDG_RUNTIME_DIR":
			return xdgRun
		case "ORQ_RUNTIME":
			return "herdr-core"
		}
		return ""
	}
	envResolvido, _ := ambientePlugin(baseEnv)
	if envResolvido("ORQ_SERVIDOR_URL") != "http://127.0.0.1:8377" {
		t.Fatalf("ORQ_SERVIDOR_URL = %q", envResolvido("ORQ_SERVIDOR_URL"))
	}
	if envResolvido("ORQ_TOKEN_MAQUINA") != "" {
		t.Fatalf("misturou ORQ_TOKEN_MAQUINA do legado com URL do XDG: %q", envResolvido("ORQ_TOKEN_MAQUINA"))
	}
	if envResolvido("ORQ_TMP_DIR") != "/tmp/x" {
		t.Fatalf("chave não-perfil do legado deveria continuar disponível: %q", envResolvido("ORQ_TMP_DIR"))
	}

	// Doctor Desktop com hcfalso (hello sem pid/uptime_ms, server.status com pid/uptime_ms — R2 #3).
	srv := hcfalso.Novo("core-doc-1")
	srv.PID = 7777
	srv.UptimeMs = 9999
	ad := srv.Adaptador("sess-doc", t.TempDir())

	itens := DiagnosticarDesktopCom(context.Background(), envResolvido, ad)
	achouHC := false
	for _, it := range itens {
		if it.Nome == "herdr-core" {
			achouHC = true
			if it.Estado != "ok" || !strings.Contains(it.Detalhe, "pid=7777") || !strings.Contains(it.Detalhe, "uptime_ms=9999") || !strings.Contains(it.Detalhe, "core_id=core-doc-1") {
				t.Fatalf("item herdr-core inesperado: %+v", it)
			}
		}
	}
	if !achouHC {
		t.Fatalf("item herdr-core não retornado pelo doctor: %+v", itens)
	}
}
