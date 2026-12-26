package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/pgteste"
)

func TestVariantesCLI(t *testing.T) {
	srv := apiteste.Servidor(t, pgteste.Novo(t))
	for _, args := range [][]string{{"coord", "registrar", "coord-145", "--projeto", "orq", "--pane", "w1:p1"}, {"onda", "criar", "Variantes", "--nome", "variantes", "--us", "172", "--ate", "mr-pronta"}} {
		if code, _, e := rodarCLI(t, srv, args...); code != 0 {
			t.Fatal(e)
		}
	}
	args := []string{"us", "variantes", "orq/172", "--pr", "https://github.com/BasisTI/orq/pull/88", "--sha", strings.Repeat("a", 40), "--rodada", "3", "--ciclo", "1"}
	if code, out, e := rodarCLI(t, srv, args...); code != 0 || !strings.Contains(out, "cobertura_completa") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	arq := filepath.Join(t.TempDir(), "matriz.json")
	for _, dados := range []string{`{"desconhecido":1}`, `{} {}`, `{}`} {
		if e := os.WriteFile(arq, []byte(dados), 0600); e != nil {
			t.Fatal(e)
		}
		if code, _, _ := rodarCLI(t, srv, "us", "validar-variantes", "orq/172", "--arquivo", arq); code == 0 {
			t.Fatal("lote inválido aceito")
		}
	}
}
