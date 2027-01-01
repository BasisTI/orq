package cli_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/cli"
	"github.com/BasisTI/orq/internal/pgteste"
)

func TestCLIMetricasResumoJSONETexto(t *testing.T) {
	banco := pgteste.Novo(t)
	srvURL := apiteste.Servidor(t, banco)

	rodar := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		app := &cli.App{
			Out: &out,
			Err: &errBuf,
			Env: func(k string) string {
				if k == "ORQ_SERVIDOR_URL" {
					return srvURL
				}
				return ""
			},
		}
		code := app.Run(args)
		return out.String(), errBuf.String(), code
	}

	// JSON fora de terminal
	stdout, stderr, code := rodar("metricas", "resumo", "--output", "json")
	if code != 0 {
		t.Fatalf("orq metricas resumo --output json falhou (%d): %s", code, stderr)
	}
	var rel central.RelatorioEstatisticas
	if err := json.Unmarshal([]byte(stdout), &rel); err != nil {
		t.Fatalf("JSON inválido: %v\n%s", err, stdout)
	}
	if rel.GeradoEm == "" || len(rel.Lacunas) == 0 {
		t.Fatalf("esperava gerado_em e lacunas explícitas, veio %+v", rel)
	}

	// Texto legível
	stdoutTxt, stderrTxt, codeTxt := rodar("metricas", "resumo", "--output", "text")
	if codeTxt != 0 {
		t.Fatalf("orq metricas resumo --output text falhou (%d): %s", codeTxt, stderrTxt)
	}
	for _, trecho := range []string{"1. Tempos e latências", "2. Ociosidade e espera humana", "3. Qualidade e rodadas", "4. Saúde operacional", "Lacunas no recorte:"} {
		if !strings.Contains(stdoutTxt, trecho) {
			t.Errorf("saída texto sem seção %q:\n%s", trecho, stdoutTxt)
		}
	}
}
