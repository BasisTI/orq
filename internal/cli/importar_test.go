package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/importar/importarteste"
)

func pagina(t *testing.T, env map[string]string, caminho string) string {
	t.Helper()
	r, err := http.Get(env["ORQ_SERVIDOR_URL"] + caminho)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %v\n%s", caminho, r.StatusCode, err, b)
	}
	return string(b)
}

// orq servidor importar leva o central.db para o banco do servidor, e a CLI (pela API), a web e a
// página pública mostram o que veio; a máquina de destino é a deste diretório de estado.
func TestServidorImportar(t *testing.T) {
	env := ambiente(t)
	caminho, _ := importarteste.Criar(t)
	args := []string{"servidor", "importar", caminho, "--sub", "ana", "--maquina", "cedagente"}
	var rel central.RelatorioImportacao
	if err := json.Unmarshal([]byte(ok(t, env, args...)), &rel); err != nil {
		t.Fatal(err)
	}
	if rel.Usuario.ID != "ana" || !rel.Maquina.Criada || rel.Tabelas["onda"].Importadas != 2 || rel.Tabelas["pendencia"].Importadas != 3 {
		t.Fatalf("relatório = %+v", rel)
	}
	chave, err := credencial.ChaveDoArquivo(filepath.Join(env["ORQ_STATE_DIR"], credencial.ArquivoMaquina))
	if err != nil || chave == "" {
		t.Fatalf("maquina.id: %v", err)
	}
	texto := ok(t, env, append([]string{"--output", "text"}, args...)...)
	if !strings.Contains(texto, "nada novo a importar") {
		t.Errorf("segunda rodada = %q", texto)
	}
	if maquinas := ok(t, env, "--output", "text", "maquina", "listar"); !strings.Contains(maquinas, "cedagente") || !strings.Contains(maquinas, "(esta máquina)") {
		t.Errorf("máquinas = %q", maquinas)
	}
	snap := ok(t, env, "snapshot", "--incluir-encerradas")
	var s central.Snapshot
	if err := json.Unmarshal([]byte(snap), &s); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(s.Coordenadores) != 2 || len(s.PendenciasAbertas) != 1 {
		t.Errorf("snapshot = %s", snap)
	}
	for _, quer := range []string{"Central multiusuário", "Qual registry usar?", "Importar o central.db", "argocd-apps/-/merge_requests/2"} {
		if !strings.Contains(snap, quer) {
			t.Errorf("snapshot sem %q", quer)
		}
	}
	for pag, quer := range map[string]string{
		"/":                               "Central multiusuário",
		"/pendencias":                     "Qual registry usar?",
		"/p/orq/2/1":                      "GHCR",
		"/historico":                      "Pode apagar o legado?",
		"/p/orq/2/spec":                   "Texto da spec importada",
		"/onda/7":                         "Importar o central.db",
		"/onda/7?aba=diario":              "spec.registrar",
		"/s/" + importarteste.CodigoAtivo: "Texto da spec importada",
	} {
		if corpo := pagina(t, env, pag); !strings.Contains(corpo, quer) {
			t.Errorf("%s sem %q:\n%s", pag, quer, corpo)
		}
	}
	if r := ok(t, env, "spec", "link", "listar", "orq/2"); !strings.Contains(r, "cliente X") {
		t.Errorf("links = %s", r)
	}
}

func TestServidorImportarRecusa(t *testing.T) {
	env := ambiente(t)
	caminho, _ := importarteste.Criar(t)
	semChave := filepath.Join(t.TempDir(), "maquina.id")
	for _, c := range []struct {
		args   []string
		codigo string
	}{
		{[]string{caminho, "--sub", "ana"}, "uso"},
		{[]string{caminho, "--maquina", "m"}, "uso"},
		{[]string{caminho, "--maquina", "m", "--sub", "ana", "--usuario", "ana"}, "uso"},
		{[]string{caminho, "--maquina", "m", "--sub", "ana", "--maquina-id", semChave}, "estado_indisponivel"},
		{[]string{filepath.Join(t.TempDir(), "nada.db"), "--maquina", "m", "--sub", "ana"}, "nao_encontrado"},
	} {
		r := rodar(t, env, append([]string{"servidor", "importar"}, c.args...)...)
		if r.code == 0 || !strings.Contains(r.err, `"`+c.codigo+`"`) {
			t.Errorf("%v: exit %d %s", c.args, r.code, r.err)
		}
	}
	if _, err := os.Stat(semChave); err == nil {
		t.Error("--maquina-id ausente foi criado")
	}
	sem := map[string]string{"ORQ_STATE_DIR": t.TempDir()}
	if r := rodar(t, sem, "servidor", "importar", caminho, "--sub", "ana", "--maquina", "m"); !strings.Contains(r.err, "banco_nao_configurado") {
		t.Errorf("sem banco: %s", r.err)
	}
}
