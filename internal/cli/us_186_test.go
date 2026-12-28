package cli

import (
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

func TestUS186AchadoTerceiraRecorrenciaTrocarExecutor(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "coord-186", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	ok(t, env, "onda", "criar", "Onda 186", "--nome", "onda-186", "--us", "186")
	pr := "https://github.com/BasisTI/orq/pull/186"

	for r := 1; r <= 3; r++ {
		out := ok(t, env, "--output", "text", "us", "achado", "orq/186", "--rodada", fmt.Sprint(r), "--pr", pr,
			"--classe", "corrida_wakeup", "--severidade", "bloqueante", "--variante", fmt.Sprintf("var-%d", r))
		switch r {
		case 1:
			if !strings.Contains(out, "acao=corrigir_caso") {
				t.Fatalf("r1 esperava corrigir_caso, veio %q", out)
			}
		case 2:
			if !strings.Contains(out, "acao=corrigir_classe_com_matriz") {
				t.Fatalf("r2 esperava corrigir_classe_com_matriz, veio %q", out)
			}
		case 3:
			if !strings.Contains(out, "natureza=tecnica") || !strings.Contains(out, "acao=trocar_executor") {
				t.Fatalf("r3 esperava natureza=tecnica e acao=trocar_executor, veio %q", out)
			}
		}
	}
}

func TestUS186DaemonPontaAPontaEntregaPendenciaWorkingEReinicio(t *testing.T) {
	env := ambiente(t)
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord-e2e", "working")
	env["ORQ_HERDR_BIN"] = h.Bin
	env["HERDR_PANE_ID"] = "wA:p1"
	env["ORQ_STATE_DIR"] = t.TempDir()
	env["ORQ_TRABALHO_DIR"] = t.TempDir()
	env["ORQ_TMP_DIR"] = t.TempDir()
	env["ORQ_LIMPEZA_AUTO"] = "0"

	ok(t, env, "coord", "registrar", "coord-e2e", "--pane", "wA:p1", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	outOnda := ok(t, env, "onda", "criar", "Onda E2E 186", "--nome", "onda-e2e-186", "--us", "186")
	var o struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(outOnda), &o); err != nil {
		t.Fatal(err)
	}

	// Sobe daemon real com tick curto em goroutine e encerra no t.Cleanup.
	subirDaemon := func() (context.CancelFunc, <-chan int) {
		ctxD, cancelD := context.WithCancel(context.Background())
		done := make(chan int, 1)
		go func() {
			var out, errOut strings.Builder
			app := &App{
				In:  strings.NewReader(""),
				Out: &out,
				Err: &errOut,
				Env: func(k string) string { return env[k] },
			}
			root := app.root()
			root.SetArgs([]string{"daemon", "--tick", "100ms", "--intervalo-remoto", "1h"})
			root.SetIn(app.In)
			root.SetOut(app.Out)
			root.SetErr(app.Err)
			err := root.ExecuteContext(ctxD)
			if app.st != nil {
				_ = app.st.Close()
			}
			if err != nil {
				done <- 1
				return
			}
			done <- 0
		}()
		t.Cleanup(func() {
			cancelD()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		})
		return cancelD, done
	}

	cancel1, done1 := subirDaemon()

	// 1. Abre pendência pelo arquivo usando `orq pend abrir` e verifica registro pelo daemon real.
	pendDir := filepath.Join(env["ORQ_TRABALHO_DIR"], "orq", "TG-186", "pendencias")
	if err := os.MkdirAll(pendDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conteudoPend := "---\ntipo: decisao\ntitulo: Confirmar estratégia de wakeup\nautor: coordenador\nopcoes:\n  - id: 1\n    titulo: Manter backoff padrão\n    recomendada: true\n  - id: 2\n    titulo: Ajustar janela\n---\n\n## Contexto\nTeste ponta a ponta do daemon.\n\n## Pergunta\nQual estratégia usar?\n\n## Recomendação\nOpção 1.\n\n## O que fica bloqueado\nProsseguir com o teste.\n\n## Evidências\nExecução local isolada.\n"
	if err := os.WriteFile(filepath.Join(pendDir, ".wakeup-dec.md.tmp"), []byte(conteudoPend), 0o600); err != nil {
		t.Fatal(err)
	}
	codeAbrir, outAbrir, errAbrir := rodarPendAbrir(t, pendDir, "wakeup-dec", "10")
	if codeAbrir != 0 || !strings.Contains(outAbrir, "pendência registrada:") || !strings.Contains(outAbrir, "TG-186#P1") {
		t.Fatalf("orq pend abrir falhou: code=%d out=%q err=%q", codeAbrir, outAbrir, errAbrir)
	}

	// Responde a pendência (como pela web, por "ana") enquanto coordenador ainda está working -> não pode disparar prompt.
	st, err := (&App{Env: func(k string) string { return env[k] }}).store(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coordE2E := central.Coordenador{Nome: "coord-e2e"}
	opcao1 := 1
	if _, err := st.ResponderPendencia(context.Background(), &coordE2E, refs.Pend{US: refs.US{Projeto: "orq", Ref: 186}, Numero: 1}, central.Resposta{Opcao: &opcao1, Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if ps := h.Prompts("wA:p1"); len(ps) != 0 {
		t.Fatalf("não deveria acordar coordenador working: %q", ps)
	}

	// Registra uma entrega pendente na onda.
	resvOut := ok(t, env, "reserva", "criar", fmt.Sprint(o.ID), "--us", "orq/186", "--classe", "executor", "--chave", "resv-e2e-186", "--papel", "implementacao")
	var resv struct {
		ID      int64 `json:"id"`
		Geracao int64 `json:"geracao"`
	}
	if err := json.Unmarshal([]byte(resvOut), &resv); err != nil {
		t.Fatal(err)
	}
	us186 := refs.US{Projeto: "orq", Ref: 186}
	if _, _, err := st.RegistrarObservacaoAcompanhamento(context.Background(), central.ObservacaoLocalAcompanhamento{
		OndaID:         o.ID,
		US:             &us186,
		Ciclo:          1,
		Rodada:         1,
		Papel:          "implementacao",
		ReservaID:      resv.ID,
		ReservaGeracao: resv.Geracao,
		Tipo:           central.TipoEventoRelatorioEntregue,
		OcorridoEm:     time.Now().UTC().Format(time.RFC3339),
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash:  strings.Repeat("c", 64),
			RelatorioPapel: "implementacao",
			SHAAlvo:        strings.Repeat("d", 40),
			VersaoEntrega:  1,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Coordenador fica idle -> daemon acorda com resposta de pendência E entrega!
	h.AgenteFixo("wA:p1", "coord-e2e", "idle")
	deadline := time.Now().Add(8 * time.Second)
	var temPend, temEntrega bool
	for time.Now().Before(deadline) {
		ps := h.Prompts("wA:p1")
		temPend, temEntrega = false, false
		for _, p := range ps {
			if strings.Contains(p, "pendência P1") {
				temPend = true
			}
			if strings.Contains(p, "entrega pendente") && strings.Contains(p, "orq/186") {
				temEntrega = true
			}
		}
		if temPend && temEntrega {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !temPend || !temEntrega {
		t.Fatalf("daemon não acordou coordenador com pendência (%v) e entrega (%v): prompts=%q", temPend, temEntrega, h.Prompts("wA:p1"))
	}
	qtdAntesReinicio := len(h.Prompts("wA:p1"))

	// 3. Encerra e reinicia o daemon no mesmo DirEstado -> zero duplicatas!
	cancel1()
	select {
	case <-done1:
	case <-time.After(5 * time.Second):
		t.Fatal("daemon 1 não encerrou")
	}
	cancel2, done2 := subirDaemon()
	time.Sleep(600 * time.Millisecond)
	cancel2()
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("daemon 2 não encerrou")
	}

	if qtdDepois := len(h.Prompts("wA:p1")); qtdDepois != qtdAntesReinicio {
		t.Fatalf("reinício do daemon duplicou prompts: antes=%d depois=%d (%q)", qtdAntesReinicio, qtdDepois, h.Prompts("wA:p1"))
	}
}
