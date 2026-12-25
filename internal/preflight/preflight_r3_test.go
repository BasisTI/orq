package preflight

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/enriquecer"
)

func TestR3_B3_PreflightDesktopSemHerdrLegado(t *testing.T) {
	dir := t.TempDir()
	// Cria script hc falso que responde --version 0.1.23 e JSON-RPC hello + terminal.list.
	hcScript := filepath.Join(dir, "hc")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "hc 0.1.23"
  exit 0
fi
if [ "$1" = "connect" ]; then
  while IFS= read -r line; do
    id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
    [ -z "$id" ] && id=1
    case "$line" in
      *'"method":"hello"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"core_id":"core-pf","core_name":"qa","version":"0.1.23"}}\n' "$id"
        ;;
      *'"method":"server.status"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"pid":123,"uptime_ms":50}}\n' "$id"
        ;;
      *'"method":"terminal.list"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"terminals":[]}}\n' "$id"
        ;;
    esac
  done
  exit 0
fi
exit 1
`
	if err := os.WriteFile(hcScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	env := func(k string) string {
		switch k {
		case "ORQ_RUNTIME":
			return "herdr-core"
		case "ORQ_HC_BIN":
			return hcScript
		case "ORQ_HERDR_BIN":
			return filepath.Join(dir, "nao-existe-herdr")
		case "PATH":
			return dir + ":/usr/bin:/bin"
		case "HOME":
			return dir
		default:
			return ""
		}
	}

	rel, err := Executar(context.Background(), Opcoes{
		OperacaoAlvo: OpEnvioWorker,
		Env:          env,
		Ferramentas:  enriquecer.Ferramentas{Env: env},
	})
	if err != nil {
		t.Fatalf("Executar preflight: %v", err)
	}
	for _, it := range rel.Itens {
		if it.Codigo == "herdr_indisponivel" {
			t.Fatalf("preflight Desktop não deveria chamar `herdr api snapshot` nem retornar herdr_indisponivel: %+v", it)
		}
	}
}
