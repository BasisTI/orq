package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBaixarEValidarReleaseETrocaAtomicaComReversao(t *testing.T) {
	conteudoNovo := []byte("#!/bin/sh\necho novo\n")
	sum := sha256.Sum256(conteudoNovo)
	sumHex := hex.EncodeToString(sum[:])

	assetAmd := NomeArtefatoRelease("v2026.12.25.1", "linux", "amd64")
	assetArm := NomeArtefatoRelease("v2026.12.25.1", "linux", "arm64")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok/SHA256SUMS":
			_, _ = w.Write([]byte(sumHex + "  " + assetAmd + "\n" + sumHex + "  " + assetArm + "\n"))
		case "/ok/" + assetAmd, "/ok/" + assetArm:
			_, _ = w.Write(conteudoNovo)
		case "/ruim/SHA256SUMS":
			_, _ = w.Write([]byte("0000000000000000000000000000000000000000000000000000000000000000  " + assetAmd + "\n"))
		case "/ruim/" + assetAmd:
			_, _ = w.Write(conteudoNovo)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Checksum válido em linux/amd64 e linux/arm64.
	for _, arch := range []string{"amd64", "arm64"} {
		bin, err := BaixarEValidarRelease(context.Background(), OpcoesRelease{
			BaseURL: srv.URL + "/ok",
			Versao:  "v2026.12.25.1",
			OS:      "linux",
			Arch:    arch,
			Cliente: srv.Client(),
		}, t.TempDir())
		if err != nil {
			t.Fatalf("release %s válida falhou: %v", arch, err)
		}
		if _, err := os.Stat(bin); err != nil {
			t.Fatalf("binário %s ausente: %v", bin, err)
		}
	}

	// Checksum incorreto recusado.
	if _, err := BaixarEValidarRelease(context.Background(), OpcoesRelease{
		BaseURL: srv.URL + "/ruim",
		Versao:  "v2026.12.25.1",
		OS:      "linux",
		Arch:    "amd64",
		Cliente: srv.Client(),
	}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "divergente") {
		t.Fatalf("esperava falha de checksum divergente, veio %v", err)
	}

	// Troca atômica com falha de saúde após troca -> reverte ao binário anterior!
	dir := t.TempDir()
	dest := filepath.Join(dir, "orq")
	novo := filepath.Join(dir, "orq.novo")
	if err := os.WriteFile(dest, []byte("binario-anterior"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(novo, []byte("binario-quebrado"), 0o755); err != nil {
		t.Fatal(err)
	}
	errTroca := TrocarBinarioAtomico(dest, novo, func(string) error {
		return errors.New("daemon não subiu após troca")
	})
	if errTroca == nil {
		t.Fatal("esperava erro quando prova de saúde falha")
	}
	atual, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(atual) != "binario-anterior" {
		t.Fatalf("binário anterior não foi restaurado! conteúdo=%q", string(atual))
	}

	// Troca atômica com saúde OK -> aplica novo binário.
	if err := TrocarBinarioAtomico(dest, novo, func(string) error { return nil }); err != nil {
		t.Fatalf("troca atômica saudável falhou: %v", err)
	}
	atual, _ = os.ReadFile(dest)
	if string(atual) != "binario-quebrado" {
		t.Fatalf("esperava novo binário aplicado, veio %q", string(atual))
	}
}

func TestSystemdUnitForegroundECanalExplicito(t *testing.T) {
	if err := ValidarCanal("release"); err != nil {
		t.Fatal(err)
	}
	if err := ValidarCanal("invalido"); err == nil {
		t.Fatal("esperava erro em canal inválido")
	}
	unit := RenderizarUnidadeSystemd("/home/u/.local/bin/orq", "/home/u/.config/orq/orq.env")
	if strings.Contains(unit, "--detach") {
		t.Fatalf("unit systemd --user nunca deve usar --detach:\n%s", unit)
	}
	if !strings.Contains(unit, "ExecStart=/home/u/.local/bin/orq daemon") || !strings.Contains(unit, "EnvironmentFile=-/home/u/.config/orq/orq.env") {
		t.Fatalf("unit systemd inesperada:\n%s", unit)
	}
}
