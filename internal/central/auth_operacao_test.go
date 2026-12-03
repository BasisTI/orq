package central

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
)

// O README ensina quem opera a cortar o acesso de quem saiu: o SQL de lá tem de funcionar.
func TestCorteDeAcessoDoREADME(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, resto, ok := strings.Cut(string(readme), "```sql\n-- cortar o acesso de uma pessoa\n")
	comando, _, fim := strings.Cut(resto, "```")
	if !ok || !fim {
		t.Fatal("o README não traz o SQL de corte de acesso")
	}
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	entrar := func(id string) (token, sessao string) {
		t.Helper()
		if _, err := st.EntrarUsuario(ctx, id, id); err != nil {
			t.Fatal(err)
		}
		g, err := st.GerarTokenMaquina(ctx, id, "m")
		if err != nil {
			t.Fatal(err)
		}
		s, err := st.CriarSessao(ctx, id, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return g.Token, s
	}
	tokenSaiu, sessaoSaiu := entrar("sub-saiu")
	tokenFica, sessaoFica := entrar("sub-fica")
	db, err := sql.Open("pgx", banco)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(strings.ReplaceAll(comando, "<sub>", "sub-saiu")); err != nil {
		t.Fatalf("%v\n%s", err, comando)
	}
	if _, err := st.AutenticarTokenMaquina(ctx, tokenSaiu); codigo(err) != "nao_autenticado" {
		t.Errorf("token de quem saiu: %v", err)
	}
	if _, err := st.SessaoPorSegredo(ctx, sessaoSaiu); codigo(err) != "nao_autenticado" {
		t.Errorf("sessão de quem saiu: %v", err)
	}
	if _, err := st.AutenticarTokenMaquina(ctx, tokenFica); err != nil {
		t.Errorf("token de quem fica: %v", err)
	}
	if _, err := st.SessaoPorSegredo(ctx, sessaoFica); err != nil {
		t.Errorf("sessão de quem fica: %v", err)
	}
}
