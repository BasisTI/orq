package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/herdrfalso/falsotest"
	"github.com/BasisTI/orq/internal/refs"
)

func rodarOndaEsperar(t *testing.T, env map[string]string, mrFn func(context.Context, string) (string, error), args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		In:                   strings.NewReader(""),
		Out:                  &out,
		Err:                  &errOut,
		Env:                  func(k string) string { return env[k] },
		OutTTY:               true,
		intervaloOndaEsperar: 25 * time.Millisecond,
		consultarMREsperar:   mrFn,
	}
	code := app.Run(append([]string{"onda", "esperar"}, args...))
	return code, out.String(), errOut.String()
}

func TestOndaEsperarSinaisPrincipais(t *testing.T) {
	dir := t.TempDir()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p2", "tg-186_executor", "working")
	env := map[string]string{"ORQ_HERDR_BIN": h.Bin}

	// 1. Relatório gravado atomicamente -> exit 0, sinal=relatorio.
	rel := filepath.Join(dir, "executor.md")
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(rel, []byte("# Relatório r1\nSHA: abcdef1234567890abcdef1234567890abcdef12\n"), 0o600)
	}()
	code, out, errOut := rodarOndaEsperar(t, env, nil, "wA:p2="+rel, "--sha", "abcdef12", "--rodada", "1", "--limite-s", "5")
	if code != 0 || !strings.Contains(out, "espera-onda: sinal=relatorio") {
		t.Fatalf("relatorio: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Relatório inválido (SHA divergente) não dispara; só dispara quando válido.
	rel2 := filepath.Join(dir, "executor2.md")
	_ = os.WriteFile(rel2, []byte("# Relatório r1\nSHA: 1111111\n"), 0o600)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.WriteFile(rel2, []byte("# Relatório r1\nSHA: deadbeef1234\n"), 0o600)
	}()
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p2="+rel2, "--sha", "deadbeef", "--rodada", "1", "--limite-s", "5")
	if code != 0 || !strings.Contains(out, "aviso=relatorio_invalido") || !strings.Contains(out, "sinal=relatorio") {
		t.Fatalf("relatorio invalido->valido: code=%d out=%q", code, out)
	}

	// 3. Agente blocked -> exit 1.
	h.AgenteFixo("wA:p3", "tg-186_blocked", "blocked")
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p3="+filepath.Join(dir, "ausente.md"), "--limite-s", "5")
	if code != 1 || !strings.Contains(out, "espera-onda: sinal=blocked") {
		t.Fatalf("blocked: code=%d out=%q", code, out)
	}

	// 4. Agente inexistente -> exit 4 (pane-sumido).
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p99="+filepath.Join(dir, "ausente.md"), "--limite-s", "5")
	if code != 4 || !strings.Contains(out, "espera-onda: sinal=pane-sumido") {
		t.Fatalf("pane-sumido: code=%d out=%q", code, out)
	}

	// 5. Agente idle por --parado-s 0 -> exit 5 (parado).
	h.AgenteFixo("wA:p4", "tg-186_idle", "idle")
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p4="+filepath.Join(dir, "ausente.md"), "--parado-s", "0", "--limite-s", "5")
	if code != 5 || !strings.Contains(out, "espera-onda: sinal=parado") {
		t.Fatalf("parado: code=%d out=%q", code, out)
	}

	// 6. MR mesclada -> exit 7.
	code, out, _ = rodarOndaEsperar(t, env, func(context.Context, string) (string, error) {
		return "MERGED", nil
	}, "--mr", "https://github.com/BasisTI/orq/pull/186", "--limite-s", "5")
	if code != 7 || !strings.Contains(out, "espera-onda: sinal=mr") {
		t.Fatalf("mr: code=%d out=%q", code, out)
	}

	// 7. Limite esgotado -> exit 3.
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p2="+filepath.Join(dir, "ausente.md"), "--limite-s", "0")
	if code != 3 || !strings.Contains(out, "espera-onda: sinal=limite") {
		t.Fatalf("limite: code=%d out=%q", code, out)
	}

	// 8. Uso inválido -> exit 2.
	for _, args := range [][]string{
		{},
		{"sem-igual"},
		{"=sem-agente"},
		{"sem-rel="},
		{"--ignorar", "orq/186#P1", "wA:p2=" + rel},
	} {
		if c, _, _ := rodarOndaEsperar(t, env, nil, args...); c != 2 {
			t.Fatalf("args %v deveriam sair 2, saiu %d", args, c)
		}
	}
}

func TestOndaEsperarPendenciaRespondidaConsumoExclusivo(t *testing.T) {
	env := ambiente(t)
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p2", "tg-186_executor", "working")
	env["ORQ_HERDR_BIN"] = h.Bin

	ok(t, env, "coord", "registrar", "coord-186", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	outOnda := ok(t, env, "onda", "criar", "Onda 186", "--nome", "onda-186", "--us", "186")
	var o struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(outOnda), &o); err != nil {
		t.Fatal(err)
	}
	ok(t, env, "pend", "add", "orq/186", "--tipo", "decisao", "Confirmar estrategia")

	st, err := (&App{Env: func(k string) string { return env[k] }}).store(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	go func() {
		time.Sleep(80 * time.Millisecond)
		coord := central.Coordenador{Nome: "coord-186"}
		_, _ = st.ResponderPendencia(context.Background(), &coord, refs.Pend{US: refs.US{Projeto: "orq", Ref: 186}, Numero: 1}, central.Resposta{Texto: "seguir com opcao A", Por: "ana"})
	}()

	relAusente := filepath.Join(t.TempDir(), "ausente.md")
	code, out, errOut := rodarOndaEsperar(t, env, nil, "wA:p2="+relAusente, "--onda", fmt.Sprint(o.ID), "--limite-s", "5")
	if code != 6 || !strings.Contains(out, "espera-onda: sinal=pendencia") || !strings.Contains(out, "orq/186#P1") {
		t.Fatalf("pendencia respondida: code=%d out=%q err=%q", code, out, errOut)
	}

	// Segunda chamada não deve disparar novamente para o mesmo aviso já consumido.
	code2, out2, _ := rodarOndaEsperar(t, env, nil, "wA:p2="+relAusente, "--onda", fmt.Sprint(o.ID), "--limite-s", "0")
	if code2 != 3 {
		t.Fatalf("esperava limite (3) após aviso já consumido, veio code=%d out=%q", code2, out2)
	}
}
