package central

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestPosicional(t *testing.T) {
	for q, quer := range map[string]string{
		"SELECT 1":                              "SELECT 1",
		"a = ? AND b = ?":                       "a = $1 AND b = $2",
		"a = '?' AND b = ?":                     "a = '?' AND b = $1",
		"a = 'it''s ?' AND b = ?":               "a = 'it''s ?' AND b = $1",
		"a = ? -- por quê?\n AND b = ?":         "a = $1 -- por quê?\n AND b = $2",
		"x::jsonb ->> 'id' = ? AND y = ?::text": "x::jsonb ->> 'id' = $1 AND y = $2::text",
	} {
		if got := posicional(q); got != quer {
			t.Errorf("posicional(%q) = %q, queria %q", q, got, quer)
		}
	}
}

// Escritas concorrentes de processos diferentes (aqui, Stores diferentes) são serializadas: quem
// lê e grava na mesma transação (o próximo tom, o próximo número de pendência) não repete número.
func TestEscritasConcorrentesSaoSerializadas(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	var lojas []*Store
	for i := 0; i < 3; i++ {
		s, err := Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		lojas = append(lojas, s)
	}
	co := coord(t, lojas[0], "a", "p0", "proj")
	onda(t, lojas[0], co, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1")}})
	const n = 30
	var wg sync.WaitGroup
	erros := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		s := lojas[i%len(lojas)]
		go func() {
			defer wg.Done()
			_, err := s.RegistrarCoord(ctx, Registro{Nome: fmt.Sprintf("c%d", i), Projeto: fmt.Sprintf("projeto-%d", i)})
			erros <- err
		}()
		go func() {
			defer wg.Done()
			_, err := s.AbrirPendencia(ctx, &co, us(t, "1"), "duvida", "x", "")
			erros <- err
		}()
	}
	wg.Wait()
	close(erros)
	for err := range erros {
		if err != nil {
			t.Fatal(err)
		}
	}
	snap, err := lojas[0].Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Projetos) != n+1 || snap.Projetos[n].Indice != n {
		t.Fatalf("tons = %+v", snap.Projetos)
	}
	numeros := map[int]bool{}
	for _, p := range snap.PendenciasAbertas {
		numeros[p.Numero] = true
	}
	if len(numeros) != n || !numeros[1] || !numeros[n] {
		t.Fatalf("números = %v", numeros)
	}
}

// Quem não consegue a trava de escrita no prazo recebe banco_ocupado, e a leitura não espera.
func TestTravaDeEscritaPresaDaBancoOcupado(t *testing.T) {
	if testing.Short() {
		t.Skip("espera o lock_timeout inteiro")
	}
	ctx := context.Background()
	s := novoStore(t)
	outra, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outra.Rollback() }()
	if _, err := outra.ExecContext(ctx, TravaEscritaSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListarCoords(ctx); err != nil {
		t.Fatalf("ler com a trava presa: %v", err)
	}
	inicio := time.Now()
	_, err = s.RegistrarCoord(ctx, Registro{Nome: "a"})
	if e := output.AsError(err); e.Code != "banco_ocupado" || !strings.Contains(e.Recovery, "mais de 15 s") || time.Since(inicio) < esperaTrava-time.Second {
		t.Fatalf("escrever com a trava presa = %+v depois de %s", e, time.Since(inicio))
	}
}

// O Postgres recusa NUL e UTF-8 inválido num texto. O que vem de ferramenta externa e da forja é
// gravado com o caractere de substituição; o que vem de quem pede é erro de uso.
func TestTextoQueOPostgresNaoGuarda(t *testing.T) {
	ctx := context.Background()
	s, co, _ := ambienteLink(t)
	u := refs.US{Projeto: "proj", Ref: 59}
	if err := s.GravarCache(ctx, FonteTaiga, "proj/59", nil, &Erro{Codigo: "x", Mensagem: "saída \x00 \xff do taiga"}); err != nil {
		t.Fatalf("erro de ferramenta: %v", err)
	}
	arqs := arquivosCache("a\x00b\xff")
	if err := s.GravarVersaoSpec(ctx, u, "docs/specs/x/tg-59-y", mrSpec, "nul", true, arqs); err != nil {
		t.Fatalf("spec com NUL: %v", err)
	}
	if _, err := s.AbrirPendencia(ctx, &co, us(t, "59"), "duvida", "a\x00b", ""); codigo(err) != "uso" {
		t.Fatalf("pendência com NUL = %v", err)
	}
}

func TestURLInvalidaNaoRepeteASenha(t *testing.T) {
	for _, url := range []string{"", "postgres://u:segredo@host:porta/db", "postgres://u:segredo@127.0.0.1:1/db?sslmode=disable"} {
		_, err := Open(context.Background(), url)
		e := output.AsError(err)
		if err == nil || (e.Code != "banco_nao_configurado" && e.Code != "banco_indisponivel") {
			t.Fatalf("%q: %v", url, err)
		}
		if strings.Contains(e.Cause+e.Recovery, "segredo") {
			t.Fatalf("a senha vazou: %+v", e)
		}
	}
}
