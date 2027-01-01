package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/output"
)

func servidorReleaseR4(t *testing.T, tag string, corpo []byte) *httptest.Server {
	t.Helper()
	asset := NomeArtefatoRelease(tag, runtime.GOOS, runtime.GOARCH)
	sum := sha256.Sum256(corpo)
	sums := hex.EncodeToString(sum[:]) + "  " + asset + "\n"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/SHA256SUMS":
			_, _ = w.Write([]byte(sums))
		case "/dl/" + asset:
			_, _ = w.Write(corpo)
		default:
			http.NotFound(w, r)
		}
	}))
}

// Fluxo real de release OMITINDO ReiniciarDaemonFn (como no CLI): daemon que não sobe ->
// upgrade_incompleto e binário no destino volta exatamente à versão anterior; daemon saudável ->
// sobe o candidato completo (Caminho + Rotulo + Commit) e conclui OK (S13 R4).
func TestR4_S13_ReleaseSemReiniciarDaemonFnReverteOuSobeCandidatoCompleto(t *testing.T) {
	ctx := context.Background()
	const tag = "v2026.12.25.1"
	antigo := "#!/bin/sh\necho 'orq 2026.12.24.0 (aaaaaaa)'\n"

	t.Run("daemon_falha_reverte_prev", func(t *testing.T) {
		dir := t.TempDir()
		dest := filepath.Join(dir, "orq")
		if err := os.WriteFile(dest, []byte(antigo), 0o755); err != nil {
			t.Fatal(err)
		}
		novo := "#!/bin/sh\ncase \"$1\" in\nversion) echo 'orq 2026.12.25.1 (bbbbbbb)' ;;\ndaemon) echo 'falhou ao subir' >&2; exit 1 ;;\nesac\n"
		srv := servidorReleaseR4(t, tag, []byte(novo))
		defer srv.Close()
		amb := Ambiente{Env: func(k string) string {
			if k == "HOME" {
				return dir
			}
			return ""
		}, Dir: filepath.Join(dir, "estado")}
		res, err := Executar(ctx, amb, Opcoes{
			Canal: CanalRelease, Ref: tag, ReleaseBaseURL: srv.URL + "/dl", DestinoRelease: dest,
		})
		if err == nil || output.AsError(err).Code != "upgrade_incompleto" {
			t.Fatalf("esperava upgrade_incompleto, veio res=%+v err=%v", res, err)
		}
		if res == nil || res.OK {
			t.Fatalf("resultado deveria ser falho: %+v", res)
		}
		atual, rerr := os.ReadFile(dest)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(atual) != antigo {
			t.Fatalf("binário anterior não restaurado após falha do daemon:\n%s", string(atual))
		}
	})

	t.Run("daemon_sobe_candidato_completo", func(t *testing.T) {
		dir := t.TempDir()
		dest := filepath.Join(dir, "orq")
		if err := os.WriteFile(dest, []byte(antigo), 0o755); err != nil {
			t.Fatal(err)
		}
		chamado := filepath.Join(dir, "daemon-chamado.log")
		novo := "#!/bin/sh\ncase \"$1\" in\n" +
			"version) echo '{\"versao\":\"2026.12.25.1\",\"commit\":\"bbbbbbbbbbbb2222222222222222222222222222\",\"schema\":33,\"api\":20}' ;;\n" +
			"daemon) echo \"$0 $*\" > '" + chamado + "'; echo '{\"estado\":\"rodando\",\"pid\":\"424242\"}' ;;\n" +
			"esac\n"
		srv := servidorReleaseR4(t, tag, []byte(novo))
		defer srv.Close()
		amb := Ambiente{Env: func(k string) string {
			if k == "HOME" {
				return dir
			}
			return ""
		}, Dir: filepath.Join(dir, "estado")}
		res, err := Executar(ctx, amb, Opcoes{
			Canal: CanalRelease, Ref: tag, ReleaseBaseURL: srv.URL + "/dl", DestinoRelease: dest,
		})
		if err != nil || res == nil || !res.OK {
			t.Fatalf("release saudável deveria concluir OK: res=%+v err=%v", res, err)
		}
		if res.Referencia != "bbbbbbbbbbbb2222222222222222222222222222" {
			t.Fatalf("referência deveria ser o commit do binário novo, veio %q", res.Referencia)
		}
		atual, _ := os.ReadFile(dest)
		if string(atual) != novo {
			t.Fatalf("destino deveria conter o binário novo")
		}
		log, lerr := os.ReadFile(chamado)
		if lerr != nil {
			t.Fatalf("o candidato completo não foi iniciado como daemon: %v", lerr)
		}
		if !strings.Contains(string(log), dest) || !strings.Contains(string(log), "daemon --detach") {
			t.Fatalf("chamada do daemon inesperada: %q", string(log))
		}
		temRelease, temDaemon := false, false
		for _, e := range res.Etapas {
			if e.Nome == "release" && e.Estado == estadoOK {
				temRelease = true
			}
			if e.Nome == "daemon" && e.Estado == estadoOK {
				temDaemon = true
			}
		}
		if !temRelease || !temDaemon {
			t.Fatalf("etapas esperadas release+daemon OK ausentes: %+v", res.Etapas)
		}
	})
}

// Versão parcial na saída de `version` (2026.12.25.10 quando esperado 2026.12.25.1) é rejeitada
// por comparação exata e .prev é restaurado (S13 R4).
func TestR4_S13_VersaoParcialRejeitadaERestaurada(t *testing.T) {
	ctx := context.Background()
	const tag = "v2026.12.25.1"
	antigo := "#!/bin/sh\necho 'orq 2026.12.24.0 (aaaaaaa)'\n"
	dir := t.TempDir()
	dest := filepath.Join(dir, "orq")
	if err := os.WriteFile(dest, []byte(antigo), 0o755); err != nil {
		t.Fatal(err)
	}
	chamado := filepath.Join(dir, "daemon-chamado.log")
	novo := "#!/bin/sh\ncase \"$1\" in\n" +
		"version) echo 'orq 2026.12.25.10 (bbbbbbb)' ;;\n" +
		"daemon) echo chamou > '" + chamado + "'; echo '{\"estado\":\"rodando\",\"pid\":\"1\"}' ;;\n" +
		"esac\n"
	srv := servidorReleaseR4(t, tag, []byte(novo))
	defer srv.Close()
	amb := Ambiente{Env: func(k string) string {
		if k == "HOME" {
			return dir
		}
		return ""
	}, Dir: filepath.Join(dir, "estado")}
	res, err := Executar(ctx, amb, Opcoes{
		Canal: CanalRelease, Ref: tag, ReleaseBaseURL: srv.URL + "/dl", DestinoRelease: dest,
	})
	if err == nil || output.AsError(err).Code != "upgrade_incompleto" {
		t.Fatalf("versão parcial deveria falhar com upgrade_incompleto, veio res=%+v err=%v", res, err)
	}
	atual, _ := os.ReadFile(dest)
	if string(atual) != antigo {
		t.Fatalf("binário anterior não foi restaurado após versão parcial:\n%s", string(atual))
	}
	if _, err := os.Stat(chamado); err == nil {
		t.Fatal("daemon não pode ser iniciado quando a versão diverge")
	}
}

func (r *Resultado) String() string {
	return fmt.Sprintf("ok=%v etapas=%v", r.OK, r.Etapas)
}
