package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/cli"
)

// importarDecisaoCatalogo (R12, O2/O7) abre pela importação de arquivo — o fluxo real das demais
// pendências — uma decisão cuja opção 1 é uma ação tipada do catálogo controlado da Central, e a
// responde com --opcao 1. Texto livre ("Sim") não concede efeito positivo a partir da R12.
// A pasta de trabalho é temporária (nunca a pasta real do usuário).
func importarDecisaoCatalogo(t *testing.T, baseURL, us, titulo, pergunta, acao, tituloOpcao string) string {
	t.Helper()
	trabalho := t.TempDir()
	partes := strings.SplitN(us, "/", 2)
	if len(partes) != 2 {
		t.Fatalf("US inválida: %s", us)
	}
	dir := filepath.Join(trabalho, partes[0], "TG-"+partes[1], "pendencias")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	arq := filepath.Join(dir, "decisao-catalogo.md")
	conteudo := fmt.Sprintf(`---
tipo: decisao
titulo: %s
autor: coord-145
opcoes:
  - id: 1
    titulo: %s
    descricao: Unifica a fonte de verdade da classe.
    recomendada: true
    acao: %s
  - id: 2
    titulo: Recusar
    descricao: Recusar a proposta.
    acao: recusar
---
## Contexto
Teste de integração R12 com ação tipada do catálogo.

## Pergunta
%s

## Recomendação
Opção 1.

## O que fica bloqueado
Apenas esta US.

## Evidências
- Integração CLI com Central de teste.
`, titulo, tituloOpcao, acao, pergunta)
	if err := os.WriteFile(arq, []byte(conteudo), 0o644); err != nil {
		t.Fatal(err)
	}
	rodar := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		env := func(k string) string {
			switch k {
			case "ORQ_SERVIDOR_URL":
				return baseURL
			case "ORQ_COORD":
				return "coord-145"
			case "ORQ_TRABALHO_DIR":
				return trabalho
			case "ORQ_STATE_DIR":
				return filepath.Join(trabalho, ".estado")
			}
			return ""
		}
		if code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false); code != 0 {
			t.Fatalf("orq %v falhou (code=%d)\nout=%s\nerr=%s", args, code, out.String(), errOut.String())
		}
		return out.String()
	}
	impOut := rodar("pend", "importar", arq, "--output", "json")
	var imp struct {
		Chave string `json:"chave"`
	}
	if err := json.Unmarshal([]byte(impOut), &imp); err != nil || imp.Chave == "" {
		t.Fatalf("parse importação: %v (%s)", err, impOut)
	}
	rodar("pend", "responder", imp.Chave, "--opcao", "1")
	return imp.Chave
}
