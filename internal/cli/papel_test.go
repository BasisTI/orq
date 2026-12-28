package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
)

// pessoas sobe um servidor com o provedor falso e devolve o ambiente de uma máquina por pessoa:
// um token de acesso do Keycloak no lugar do token de máquina, que não tem papel.
func pessoas(t *testing.T) func(id string, gerente bool) map[string]string {
	t.Helper()
	banco := pgteste.Novo(t)
	url, kc := apiteste.Autenticado(t, banco)
	return func(id string, gerente bool) map[string]string {
		kc.Gerente(id, gerente)
		return map[string]string{"ORQ_SERVIDOR_URL": url, "ORQ_STATE_DIR": t.TempDir(), "ORQ_TRABALHO_DIR": t.TempDir(),
			"ORQ_TMP_DIR": t.TempDir(), "ORQ_MODELO": "gemini-4-neon-medium", "ORQ_TOKEN_MAQUINA": kc.Acesso(oidcfalso.Usuario{ID: id, Nome: id})}
	}
}

func snapshotDe(t *testing.T, env map[string]string) central.Snapshot {
	t.Helper()
	var s central.Snapshot
	if err := json.Unmarshal([]byte(ok(t, env, "snapshot")), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPapeisPelaCLI(t *testing.T) {
	maquina := pessoas(t)
	ana, bia, gil := maquina("sub-ana", false), maquina("sub-bia", false), maquina("sub-gil", true)
	ok(t, ana, "coord", "registrar", "ca", "--projeto", "orq")
	ok(t, ana, "onda", "criar", "da ana", "--nome", "daana", "--us", "1", "--coord", "ca")

	if s := snapshotDe(t, bia); len(s.Coordenadores) != 0 || len(s.PendenciasAbertas) != 0 {
		t.Fatalf("snapshot da bia = %+v", s)
	}
	s := snapshotDe(t, gil)
	if len(s.Coordenadores) != 1 || s.Coordenadores[0].Ondas[0].Dono == nil || s.Coordenadores[0].Ondas[0].Dono.ID != "sub-ana" {
		t.Fatalf("snapshot do gil = %+v", s)
	}

	recusa := func(env map[string]string, exit int, code string, args ...string) {
		t.Helper()
		r := rodar(t, env, args...)
		if r.code != exit || !strings.Contains(r.err, `"`+code+`"`) {
			t.Errorf("orq %v: exit %d, queria %d %s\n%s", args, r.code, exit, code, r.err)
		}
	}
	recusa(bia, 5, "onda_nao_encontrada", "onda", "ver", "1")
	recusa(bia, 5, "onda_nao_encontrada", "onda", "encerrar", "1")
	recusa(bia, 5, "onda_nao_encontrada", "limpar", "--onda", "1")
	ok(t, gil, "onda", "ver", "1")
	recusa(gil, 4, "somente_comunicacao", "onda", "encerrar", "1")
	recusa(gil, 4, "somente_comunicacao", "us", "status", "orq/1", "exec")
	recusa(gil, 4, "somente_comunicacao", "limpar", "orq/1")

	// A limpeza do Docker de uma onda alheia é recusada antes de olhar a máquina.
	ok(t, ana, "us", "status", "orq/1", "done", "--coord", "ca")
	recusa(gil, 4, "somente_comunicacao", "limpar", "--onda", "1", "--dry-run")

	// O arquivo de pendência de uma US alheia, na máquina do Gerente, vira .erro.txt.
	pasta := filepath.Join(gil["ORQ_TRABALHO_DIR"], "orq", "TG-1", "pendencias")
	if err := os.MkdirAll(pasta, 0o755); err != nil {
		t.Fatal(err)
	}
	arquivo := filepath.Join(pasta, "x.md")
	if err := os.WriteFile(arquivo, []byte("---\ntipo: duvida\ntitulo: t\nautor: w\n---\n## Contexto\nc\n## Pergunta\np\n## O que fica bloqueado\nb\n## Evidências\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rodar(t, gil, "pend", "importar", arquivo)
	erro, err := os.ReadFile(filepath.Join(pasta, "x.erro.txt"))
	if err != nil || !strings.Contains(string(erro), "Gerente") {
		t.Fatalf("erro.txt = %q, %v", erro, err)
	}
}
