package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rodarPendAbrir(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		In:                 strings.NewReader(""),
		Out:                &out,
		Err:                &errOut,
		Env:                func(string) string { return "" },
		OutTTY:             true,
		intervaloPendAbrir: 25 * time.Millisecond,
	}
	code := app.Run(append([]string{"pend", "abrir"}, args...))
	return code, out.String(), errOut.String()
}

func TestPendAbrirParidadeScript(t *testing.T) {
	base := t.TempDir()
	novoDir := func(nome string) string {
		d := filepath.Join(base, nome, "TG-9", "pendencias")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// 1. Registrada: .tmp é movido para .md e JSON é lido.
	d1 := novoDir("registrada")
	if err := os.WriteFile(filepath.Join(d1, ".p1.md.tmp"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(d1, "p1.registrada.json"), []byte(`{"id":"TG-9#P1","chave":"TG-9","url":"http://x/p1"}`), 0o600)
	}()
	code, out, errOut := rodarPendAbrir(t, d1, "p1", "5")
	if code != 0 || strings.TrimSpace(out) != "pendência registrada: id=TG-9#P1 chave=TG-9 url=http://x/p1" {
		t.Fatalf("registrada: code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(d1, "p1.md")); err != nil {
		t.Fatalf("esperava p1.md após mv: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d1, ".p1.md.tmp")); !os.IsNotExist(err) {
		t.Fatalf("esperava .p1.md.tmp removido")
	}

	// 2. Campos ausentes não derrubam.
	d2 := novoDir("parcial")
	_ = os.WriteFile(filepath.Join(d2, "p2.md"), []byte("x\n"), 0o600)
	_ = os.WriteFile(filepath.Join(d2, "p2.registrada.json"), []byte(`{"id":7}`), 0o600)
	code, out, _ = rodarPendAbrir(t, d2, "p2", "2")
	if code != 0 || strings.TrimSpace(out) != "pendência registrada: id=7 chave=? url=?" {
		t.Fatalf("parcial: code=%d out=%q", code, out)
	}

	// 3. Erro novo: imprime conteúdo e sai 1.
	d3 := novoDir("erro")
	_ = os.WriteFile(filepath.Join(d3, ".p3.md.tmp"), []byte("x\n"), 0o600)
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(d3, "p3.erro.txt"), []byte("linha 4: falta Contexto\n"), 0o600)
	}()
	code, out, _ = rodarPendAbrir(t, d3, "p3", "5")
	if code != 1 || !strings.Contains(out, "linha 4: falta Contexto") || !strings.HasSuffix(strings.TrimSpace(out), "pendência recusada: "+filepath.Join(d3, "p3.md")) {
		t.Fatalf("erro novo: code=%d out=%q", code, out)
	}

	// 4. Erro velho seguido de sucesso: vale o sucesso.
	d4 := novoDir("reenvio")
	_ = os.WriteFile(filepath.Join(d4, "p4.erro.txt"), []byte("erro velho\n"), 0o600)
	_ = os.WriteFile(filepath.Join(d4, ".p4.md.tmp"), []byte("x\n"), 0o600)
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(d4, "p4.registrada.json"), []byte(`{"id":"P4","chave":"K","url":"u"}`), 0o600)
	}()
	code, out, _ = rodarPendAbrir(t, d4, "p4", "5")
	if code != 0 || strings.TrimSpace(out) != "pendência registrada: id=P4 chave=K url=u" {
		t.Fatalf("erro velho + sucesso: code=%d out=%q", code, out)
	}

	// 5. Mesmo erro no limite sai 1, não 3.
	d5 := novoDir("mesmoerro")
	_ = os.WriteFile(filepath.Join(d5, "p5.erro.txt"), []byte("portal/316 não está em nenhuma onda\n"), 0o600)
	_ = os.WriteFile(filepath.Join(d5, ".p5.md.tmp"), []byte("x\n"), 0o600)
	code, out, _ = rodarPendAbrir(t, d5, "p5", "0")
	if code != 1 || !strings.Contains(out, "portal/316 não está em nenhuma onda") || !strings.Contains(out, "pendência recusada:") {
		t.Fatalf("mesmo erro no limite: code=%d out=%q", code, out)
	}

	// 6. Erro velho muda para novo texto: sai 1 imediatamente com o texto novo.
	d6 := novoDir("erronovo")
	_ = os.WriteFile(filepath.Join(d6, "p6.erro.txt"), []byte("erro A\n"), 0o600)
	_ = os.WriteFile(filepath.Join(d6, ".p6.md.tmp"), []byte("x\n"), 0o600)
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(d6, "p6.erro.txt"), []byte("erro B\n"), 0o600)
	}()
	code, out, _ = rodarPendAbrir(t, d6, "p6", "5")
	if code != 1 || !strings.Contains(out, "erro B") {
		t.Fatalf("erro mudou: code=%d out=%q", code, out)
	}

	// 7. Limite esgotado sai 3.
	d7 := novoDir("limite")
	_ = os.WriteFile(filepath.Join(d7, ".p7.md.tmp"), []byte("x\n"), 0o600)
	code, out, _ = rodarPendAbrir(t, d7, "p7", "0")
	if code != 3 || strings.TrimSpace(out) != "pendência não registrada: "+filepath.Join(d7, "p7.md") {
		t.Fatalf("limite: code=%d out=%q", code, out)
	}

	// 8. Sem arquivo sai 2.
	d8 := novoDir("vazio")
	code, _, errOut = rodarPendAbrir(t, d8, "p8", "1")
	if code != 2 || !strings.Contains(errOut, "nem ") {
		t.Fatalf("sem arquivo: code=%d err=%q", code, errOut)
	}

	// 9. Validação de uso, limite, slug e forma do caminho.
	for _, args := range [][]string{
		{d8, "p8", "abc"},
		{d8, "p8", "7201"},
		{d8, "p8", "99999999999999999999"},
		{filepath.Join(base, "nao-existe", "TG-9", "pendencias"), "p8", "1"},
		{d8, "Decisao-YAML", "1"},
		{d8, "decisao.yaml", "1"},
		{d8, "-decisao", "1"},
		{d8, strings.Repeat("a", 65), "1"},
	} {
		if c, _, _ := rodarPendAbrir(t, args...); c != 2 {
			t.Fatalf("args %v deveriam sair 2, saiu %d", args, c)
		}
	}

	// 10. Forma de caminho ruim vs boa.
	for _, ruim := range []string{
		"proj/IAC-PROD/pendencias",
		"proj/TG-9/rodada/pendencias",
		"proj/TG-0/pendencias",
		"proj/TG-9/outra",
		"proj/TG-9/implementacao/r1/extra/pendencias",
		"proj/TG-9/implementacao/pendencias",
	} {
		dr := filepath.Join(base, "forma", ruim)
		_ = os.MkdirAll(dr, 0o755)
		_ = os.WriteFile(filepath.Join(dr, ".f.md.tmp"), []byte("x"), 0o600)
		if c, _, errOut := rodarPendAbrir(t, dr, "f", "0"); c != 2 || !strings.Contains(errOut, "pasta fora da forma") {
			t.Fatalf("forma ruim %q: code=%d err=%q", ruim, c, errOut)
		}
	}
	for _, boa := range []string{
		"proj/TG-9/pendencias",
		"proj/TG-9/implementacao/r1/pendencias",
		"proj/TG-9/revisao/r2/pendencias",
	} {
		db := filepath.Join(base, "boa", boa)
		_ = os.MkdirAll(db, 0o755)
		_ = os.WriteFile(filepath.Join(db, ".f.md.tmp"), []byte("x"), 0o600)
		if c, _, _ := rodarPendAbrir(t, db, "f", "0"); c != 3 {
			t.Fatalf("forma boa %q: esperava 3 (sem daemon), veio %d", boa, c)
		}
	}

	// 11. .registrada.json ilegível sai 2.
	for _, conteudo := range []string{"", "não é json", "[1,2]"} {
		di := novoDir("ilegivel-" + strings.ReplaceAll(conteudo, " ", "_"))
		_ = os.WriteFile(filepath.Join(di, "i.md"), []byte("x"), 0o600)
		_ = os.WriteFile(filepath.Join(di, "i.registrada.json"), []byte(conteudo), 0o600)
		code, out, _ = rodarPendAbrir(t, di, "i", "1")
		if code != 2 || !strings.Contains(out, "está ilegível") {
			t.Fatalf("registrada ilegível %q: code=%d out=%q", conteudo, code, out)
		}
	}

	// 12. Saída JSON estruturada.
	var outJ, errJ bytes.Buffer
	appJ := &App{In: strings.NewReader(""), Out: &outJ, Err: &errJ, Env: func(string) string { return "" }, OutTTY: false, intervaloPendAbrir: 10 * time.Millisecond}
	codeJ := appJ.Run([]string{"--output", "json", "pend", "abrir", d2, "p2", "--limite-s", "1"})
	var resJ ResultadoPendAbrir
	if codeJ != 0 || json.Unmarshal(outJ.Bytes(), &resJ) != nil || resJ.Estado != "registrada" || resJ.ID != "7" {
		t.Fatalf("json: code=%d out=%q err=%q", codeJ, outJ.String(), errJ.String())
	}
}
