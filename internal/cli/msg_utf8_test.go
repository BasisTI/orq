package cli

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// Regressão da revisão r1: o JSON do pedido trocaria o byte inválido por U+FFFD antes de a store
// ver, e a resposta única seria gasta com o texto adulterado. A CLI recusa.
func TestMsgResponderRecusaUTF8Invalido(t *testing.T) {
	env, _ := pendEnv(t)
	st, err := central.Open(context.Background(), env["ORQ_DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ondas, err := st.ListarOndas(context.Background(), central.FiltroOndas{Abertas: true})
	if err != nil || len(ondas) != 1 {
		t.Fatal(ondas, err)
	}
	m, err := st.EnviarMensagem(context.Background(), ondas[0].ID, "pergunta", "cedric")
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(m.ID, 10)
	latin1 := "caf\xe9"
	arq := filepath.Join(t.TempDir(), "resposta.txt")
	if err := os.WriteFile(arq, []byte(latin1), 0o600); err != nil {
		t.Fatal(err)
	}
	for nome, r := range map[string]func() (int, string, string){
		"arquivo": func() (int, string, string) {
			return rodarApp(env, "", false, "msg", "responder", id, "--arquivo", arq)
		},
		"stdin": func() (int, string, string) {
			return rodarApp(env, latin1, false, "msg", "responder", id, "--arquivo", "-")
		},
		"texto": func() (int, string, string) { return rodarApp(env, "", false, "msg", "responder", id, latin1) },
	} {
		if code, out, errOut := r(); code != 2 || !strings.Contains(errOut, `"uso"`) || !strings.Contains(errOut, "UTF-8") {
			t.Errorf("%s: exit %d %s %s", nome, code, out, errOut)
		}
	}
	// A resposta única segue livre para o texto certo.
	if code, _, errOut := rodarApp(env, "", false, "msg", "responder", id, "café"); code != 0 {
		t.Fatalf("resposta válida: %d %s", code, errOut)
	}
}
