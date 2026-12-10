package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
)

func TestVersionTrazCommitESchema(t *testing.T) {
	env := ambiente(t)
	var v struct {
		Versao string
		Commit string
		Schema int
		API    int
	}
	if err := json.Unmarshal([]byte(ok(t, env, "version")), &v); err != nil || v.Versao == "" || v.Schema != central.Schema() || v.API != api.Versao {
		t.Fatalf("version = %+v, %v", v, err)
	}
	if txt := ok(t, env, "--output", "text", "version"); !strings.HasPrefix(txt, "orq ") || !strings.Contains(txt, fmt.Sprintf("api v%d", api.Versao)) {
		t.Fatalf("texto = %q", txt)
	}
}

func TestUpgradeRefInvalido(t *testing.T) {
	env := ambiente(t)
	if r := rodar(t, env, "upgrade", "--ref", "--yes"); r.code != 2 || !strings.Contains(r.err, `"uso"`) {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
}

// Sem go install nem plugin, o upgrade não tem o que atualizar: diz isso e não abre o banco.
func TestUpgradeSemNadaNaoAbreOBanco(t *testing.T) {
	env := ambiente(t)
	// Um banco que ninguém abriu: o upgrade, com o servidor fora, não pode criá-lo.
	env["ORQ_DATABASE_URL"] = pgteste.Novo(t)
	env["ORQ_SERVIDOR_URL"] = "http://" + portaLivre(t)
	env["HOME"] = t.TempDir()
	env["ORQ_GO_BIN"] = "/nao/existe/go"
	env["ORQ_HERDR_BIN"] = "/nao/existe/herdr"
	r := rodar(t, env, "upgrade")
	if r.code != 4 || !strings.Contains(r.err, `"upgrade_incompleto"`) {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	var res struct {
		OK     bool
		Etapas []struct{ Nome, Estado string }
	}
	if err := json.Unmarshal([]byte(r.out), &res); err != nil || res.OK || len(res.Etapas) != 2 {
		t.Fatalf("saída = %q, %v", r.out, err)
	}
	if _, existe, err := central.LerEstado(context.Background(), env["ORQ_DATABASE_URL"]); err != nil || existe {
		t.Fatalf("o upgrade criou o banco: existe = %v, %v", existe, err)
	}
	if txt := rodar(t, env, "--output", "text", "upgrade"); !strings.Contains(txt.out, "pulado") {
		t.Fatalf("texto = %q", txt.out)
	}
}
