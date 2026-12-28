package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelatorioValidarCLI(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{}

	gravar := func(nome, conteudo string) string {
		t.Helper()
		p := filepath.Join(dir, nome)
		if err := os.WriteFile(p, []byte(conteudo), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Uso inválido: falta --arquivo -> exit 2 com JSON estruturado em uma linha
	rUso := rodar(t, env, "relatorio", "validar", "--rodada", "1")
	if rUso.code != 2 || !strings.Contains(rUso.out, `"motivo":"uso_invalido"`) || strings.Contains(strings.TrimSpace(rUso.out), "\n") {
		t.Fatalf("uso inválido: code=%d out=%q err=%s", rUso.code, rUso.out, rUso.err)
	}

	// Ausente -> exit 1 em uma linha
	rAus := rodar(t, env, "relatorio", "validar", "--arquivo", filepath.Join(dir, "nao-existe.md"), "--rodada", "1", "--sha", "0bc4805")
	if rAus.code != 1 || !strings.Contains(rAus.out, `"motivo":"ausente"`) || strings.Contains(strings.TrimSpace(rAus.out), "\n") {
		t.Fatalf("ausente: code=%d out=%q err=%s", rAus.code, rAus.out, rAus.err)
	}

	// PR inválida -> exit 2 em uma linha
	valido := gravar("valido.md", "# Relatório R2\nRodada: 2\n| PR | SHA Head | Versão |\n|---|---|---|\n| https://github.com/BasisTI/orq/pull/189 | 0bc48059b5d9948237395c59d04a0d2dab65871c | 3 |\n## Evidências\n- go test -race ./... verde\n")
	rPRInv := rodar(t, env, "relatorio", "validar", "--arquivo", valido, "--pr", "???")
	if rPRInv.code != 2 || !strings.Contains(rPRInv.out, `"motivo":"pr_esperada_invalida"`) || strings.Contains(strings.TrimSpace(rPRInv.out), "\n") {
		t.Fatalf("pr inválida: code=%d out=%q err=%s", rPRInv.code, rPRInv.out, rPRInv.err)
	}

	// Válido em JSON -> exit 0 em uma única linha (compatível com ultimaLinhaJSON)
	rOK := rodar(t, env, "relatorio", "validar", "--arquivo", valido, "--rodada", "2", "--pr", "https://github.com:443/BasisTI/orq/pull/189", "--sha", "0bc4805")
	if rOK.code != 0 || strings.Contains(strings.TrimSpace(rOK.out), "\n") {
		t.Fatalf("válido falhou ou veio multilinha: code=%d out=%q err=%s", rOK.code, rOK.out, rOK.err)
	}
	var parsed struct {
		Valido           bool   `json:"valido"`
		Motivo           string `json:"motivo"`
		SHAEncontrado    string `json:"sha_encontrado"`
		RodadaEncontrada int    `json:"rodada_encontrada"`
		VersaoEncontrada int    `json:"versao_encontrada"`
	}
	if err := json.Unmarshal([]byte(rOK.out), &parsed); err != nil {
		t.Fatalf("json inválido: %v (%s)", err, rOK.out)
	}
	if !parsed.Valido || parsed.Motivo != "ok" || parsed.RodadaEncontrada != 2 || parsed.VersaoEncontrada != 3 || !strings.HasPrefix(parsed.SHAEncontrado, "0bc4805") {
		t.Fatalf("resultado inesperado: %+v", parsed)
	}

	// Modo texto -> exit 0
	rTxt := rodar(t, env, "--output", "text", "relatorio", "validar", "--arquivo", valido, "--rodada", "2", "--sha", "0bc4805")
	if rTxt.code != 0 || !strings.Contains(rTxt.out, "valido=true motivo=ok") {
		t.Fatalf("texto inesperado: code=%d out=%s err=%s", rTxt.code, rTxt.out, rTxt.err)
	}
}
