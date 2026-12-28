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
	"github.com/BasisTI/orq/internal/herdrfalso"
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

	// 1. Relatório gravado atomicamente com metadados e evidências -> exit 0, sinal=relatorio.
	rel := filepath.Join(dir, "executor.md")
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = os.WriteFile(rel, []byte("# Relatório\nRodada: 1\nSHA: abcdef1234567890abcdef1234567890abcdef12\n\n## Evidências\ngo test ./...\n"), 0o600)
	}()
	code, out, errOut := rodarOndaEsperar(t, env, nil, "wA:p2="+rel, "--sha", "abcdef12", "--rodada", "1", "--limite-s", "5")
	if code != 0 || !strings.Contains(out, "espera-onda: sinal=relatorio") {
		t.Fatalf("relatorio: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Relatório inválido (SHA divergente) não dispara; só dispara quando válido.
	rel2 := filepath.Join(dir, "executor2.md")
	_ = os.WriteFile(rel2, []byte("# Relatório\nRodada: 1\nSHA: 1111111\n\n## Evidências\ngo test\n"), 0o600)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.WriteFile(rel2, []byte("# Relatório\nRodada: 1\nSHA: deadbeef1234\n\n## Evidências\ngo test\n"), 0o600)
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

// Regressão Sério R1 (identidade_relatorio):
// Rejeita relatório sem metadado Rodada: e rejeita relatório de outra rodada/SHA mesmo
// quando o corpo histórico menciona r1 e o SHA buscado.
func TestOndaEsperarIdentidadeRelatorioR2(t *testing.T) {
	dir := t.TempDir()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p2", "tg-186_executor", "working")
	env := map[string]string{"ORQ_HERDR_BIN": h.Bin}

	// Caso A: formato sem linha Rodada: explícita (menção apenas em Identidade).
	relSemRodada := filepath.Join(dir, "sem-rodada.md")
	_ = os.WriteFile(relSemRodada, []byte("# Relatório da rodada\n- **Identidade:** orq, TG-186, rodada r1\n- **Entrega:** PR #118, SHA do head d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b\n- **Evidências:** go test ./...\n"), 0o600)
	code, out, _ := rodarOndaEsperar(t, env, nil, "wA:p2="+relSemRodada, "--rodada", "1", "--sha", "d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b", "--limite-s", "0")
	if code != 3 || !strings.Contains(out, "motivo=rodada_ausente") {
		t.Fatalf("esperava rejeitar por rodada_ausente (exit 3), veio code=%d out=%q", code, out)
	}

	// Caso B: Rodada: 2 com SHA novo, mas corpo histórico cita r1 e SHA antigo.
	relHistorico := filepath.Join(dir, "historico.md")
	_ = os.WriteFile(relHistorico, []byte("# Relatório\nRodada: 2\nSHA: 9999999999999999999999999999999999999999\n\n## Evidências\ngo test ./...\n\n## Histórico\nNa r1 o SHA era d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b.\n"), 0o600)
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p2="+relHistorico, "--rodada", "1", "--sha", "d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b", "--limite-s", "0")
	if code != 3 || !strings.Contains(out, "motivo=rodada_divergente") {
		t.Fatalf("esperava rejeitar histórico conflitante por rodada_divergente (exit 3), veio code=%d out=%q", code, out)
	}

	// Caso C: mesma rodada, mas SHA do metadado diverge do buscado (que só aparece no corpo).
	relSHADiv := filepath.Join(dir, "sha-div.md")
	_ = os.WriteFile(relSHADiv, []byte("# Relatório\nRodada: 1\nSHA: 1111111111111111111111111111111111111111\n\n## Evidências\ngo test ./...\n\n## Histórico\nBase anterior: d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b.\n"), 0o600)
	code, out, _ = rodarOndaEsperar(t, env, nil, "wA:p2="+relSHADiv, "--rodada", "1", "--sha", "d9e9ed1c8a8967e7a1ca6f7aa8bab6b78238973b", "--limite-s", "0")
	if code != 3 || !strings.Contains(out, "motivo=sha_divergente") {
		t.Fatalf("esperava rejeitar por sha_divergente (exit 3), veio code=%d out=%q", code, out)
	}
}

// Regressão Sério R1 (observacao_background):
// Consulta `herdr pane process-info --pane <ID>`, interpreta `process_info.foreground_processes`
// e emite sinais 10 (parado-background) e 11 (pos-background).
func TestOndaEsperarObservacaoBackgroundSinais10E11(t *testing.T) {
	dir := t.TempDir()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p5", "tg-186_bg", "idle")
	setArgv := func(argv []string) {
		t.Helper()
		if err := herdrfalso.Atualizar(h.Dir, func(e *herdrfalso.Estado) error {
			e.Panes["wA:p5"].Argv = argv
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"ORQ_HERDR_BIN": h.Bin}
	relAusente := filepath.Join(dir, "ausente.md")

	// 1. Com processo em background ativo e --parado-s 0 --background-s 0 -> sinal 10 (parado-background), NÃO 5 (parado)!
	setArgv([]string{"/usr/bin/go", "test", "./..."})
	code, out, errOut := rodarOndaEsperar(t, env, nil, "wA:p5="+relAusente, "--parado-s", "0", "--background-s", "0", "--limite-s", "5")
	if code != 10 || !strings.Contains(out, "espera-onda: sinal=parado-background") {
		t.Fatalf("esperava sinal 10 (parado-background), veio code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Com --sair-pos-background: processo ativo cessa sem relatório -> sinal 11 (pos-background) com fim_testes_em.
	setArgv([]string{"/usr/bin/go", "test", "./..."})
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = herdrfalso.Atualizar(h.Dir, func(e *herdrfalso.Estado) error {
			e.Panes["wA:p5"].Argv = nil
			return nil
		})
	}()
	code, out, errOut = rodarOndaEsperar(t, env, nil, "wA:p5="+relAusente, "--sair-pos-background", "--parado-s", "60", "--background-s", "60", "--limite-s", "5")
	if code != 11 || !strings.Contains(out, "espera-onda: sinal=pos-background") || !strings.Contains(out, "fim_testes_em=") {
		t.Fatalf("esperava sinal 11 (pos-background), veio code=%d out=%q err=%q", code, out, errOut)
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
