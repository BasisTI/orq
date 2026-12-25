package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestR3_S13_UpgradeReleaseResolveLatestValidaVersaoEReverte(t *testing.T) {
	ctx := context.Background()
	const tag = "v2026.12.25.1"
	asset := NomeArtefatoRelease(tag, runtime.GOOS, runtime.GOARCH)

	fazerBin := func(saida string) ([]byte, string) {
		body := []byte("#!/bin/sh\necho '" + saida + "'\n")
		h := sha256.Sum256(body)
		return body, hex.EncodeToString(h[:]) + "  " + asset + "\n"
	}

	binErrado, sumsErrado := fazerBin("novo")
	binCorreto, sumsCorreto := fazerBin("orq 2026.12.25.1 (abc1234)")

	var usarCorreto bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/BasisTI/orq/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q}`, tag)
		case "/dl/SHA256SUMS":
			if usarCorreto {
				_, _ = w.Write([]byte(sumsCorreto))
			} else {
				_, _ = w.Write([]byte(sumsErrado))
			}
		case "/dl/" + asset:
			if usarCorreto {
				_, _ = w.Write(binCorreto)
			} else {
				_, _ = w.Write(binErrado)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "orq")
	if err := os.WriteFile(dest, []byte("#!/bin/sh\necho 'orq 2026.12.24.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	amb := Ambiente{Env: func(k string) string {
		if k == "HOME" {
			return dir
		}
		return ""
	}}

	// 1. Sem --ref (RefPadrao="main") resolve latest=v2026.12.25.1; binário que imprime "novo" é rejeitado e revertido!
	res, err := Executar(ctx, amb, Opcoes{
		Canal:          CanalRelease,
		Ref:            RefPadrao,
		ReleaseAPIURL:  srv.URL,
		ReleaseBaseURL: srv.URL + "/dl",
		DestinoRelease: dest,
	})
	if err == nil || (res != nil && res.OK) {
		t.Fatalf("esperado erro por versão divergente ('novo'), veio res=%+v err=%v", res, err)
	}
	if res.Ref != tag {
		t.Fatalf("esperado tag resolvida %s (não main), veio %q", tag, res.Ref)
	}
	conteudo, _ := os.ReadFile(dest)
	if string(conteudo) != "#!/bin/sh\necho 'orq 2026.12.24.0'\n" {
		t.Fatalf("binário anterior não foi revertido após versão divergente: %q", string(conteudo))
	}

	// 2. Versão correta mas falha no reinício do daemon -> também reverte!
	usarCorreto = true
	res, err = Executar(ctx, amb, Opcoes{
		Canal:          CanalRelease,
		Ref:            "",
		ReleaseAPIURL:  srv.URL,
		ReleaseBaseURL: srv.URL + "/dl",
		DestinoRelease: dest,
		ReiniciarDaemonFn: func(context.Context, string) error {
			return errors.New("daemon não subiu")
		},
	})
	if err == nil || (res != nil && res.OK) {
		t.Fatalf("esperado erro quando reinício do daemon falha, veio res=%+v err=%v", res, err)
	}
	conteudo, _ = os.ReadFile(dest)
	if string(conteudo) != "#!/bin/sh\necho 'orq 2026.12.24.0'\n" {
		t.Fatalf("binário anterior não foi revertido após falha do daemon: %q", string(conteudo))
	}

	// 3. Versão correta + daemon saudável -> OK=true e binário atualizado!
	daemonOK := false
	res, err = Executar(ctx, amb, Opcoes{
		Canal:          CanalRelease,
		Ref:            "",
		ReleaseAPIURL:  srv.URL,
		ReleaseBaseURL: srv.URL + "/dl",
		DestinoRelease: dest,
		ReiniciarDaemonFn: func(context.Context, string) error {
			daemonOK = true
			return nil
		},
	})
	if err != nil || !res.OK || !daemonOK {
		t.Fatalf("esperado sucesso no canal release, veio ok=%v daemon=%v err=%v", res.OK, daemonOK, err)
	}
}
