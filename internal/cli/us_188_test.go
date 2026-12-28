package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestUS188CoordRegistrarExigeModelo(t *testing.T) {
	env := ambiente(t)
	delete(env, "ORQ_MODELO")

	// Sem --modelo e sem ORQ_MODELO: falha com erro de uso claro.
	r := rodar(t, env, "coord", "registrar", "coord-sem-modelo", "--projeto", "orq")
	if r.code != 2 || !strings.Contains(r.err, "falta --modelo") {
		t.Fatalf("sem --modelo deveria falhar com exit 2 e mensagem clara, veio code=%d err=%s", r.code, r.err)
	}

	// Com --modelo vazio explícito: falha com erro de uso.
	rVazio := rodar(t, env, "coord", "registrar", "coord-sem-modelo", "--projeto", "orq", "--modelo", "   ")
	if rVazio.code != 2 || !strings.Contains(rVazio.err, "--modelo inválido") {
		t.Fatalf("--modelo vazio deveria falhar com exit 2, veio code=%d err=%s", rVazio.code, rVazio.err)
	}

	// Com --modelo explícito: registra e propaga para a onda.
	out := ok(t, env, "coord", "registrar", "coord-ok", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	var c struct {
		Modelo *string `json:"modelo"`
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil || c.Modelo == nil || *c.Modelo != "gemini-4-neon-medium" {
		t.Fatalf("coord registrado = %s (%v)", out, err)
	}
	outOnda := ok(t, env, "onda", "criar", "Onda 188", "--nome", "onda-188", "--us", "188")
	var o struct {
		Modelo *string `json:"modelo"`
	}
	if err := json.Unmarshal([]byte(outOnda), &o); err != nil || o.Modelo == nil || *o.Modelo != "gemini-4-neon-medium" {
		t.Fatalf("onda não herdou modelo do coordenador: %s (%v)", outOnda, err)
	}

	// Com ORQ_MODELO no ambiente: aceita omissão de --modelo e grava o valor do ambiente.
	env["ORQ_MODELO"] = "claude-opus-4-6"
	outEnv := ok(t, env, "coord", "registrar", "coord-env", "--projeto", "orq")
	var cEnv struct {
		Modelo *string `json:"modelo"`
	}
	if err := json.Unmarshal([]byte(outEnv), &cEnv); err != nil || cEnv.Modelo == nil || *cEnv.Modelo != "claude-opus-4-6" {
		t.Fatalf("coord via ORQ_MODELO = %s (%v)", outEnv, err)
	}
}

func TestUS188UsAchadoCLIDefaultTecnica(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "coord-188", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	ok(t, env, "onda", "criar", "Onda achado", "--nome", "achado-188", "--us", "188")
	pr := "https://github.com/BasisTI/orq/pull/188"

	// 3 rodadas omitindo --natureza -> tecnica + redesenhar_tecnico (nunca interromper_e_decidir).
	for r := 1; r <= 3; r++ {
		out := ok(t, env, "us", "achado", "orq/188", "--rodada", fmt.Sprint(r), "--pr", pr,
			"--classe", "corrida_lock", "--severidade", "bloqueante", "--variante", fmt.Sprintf("v%d", r))
		if !strings.Contains(out, `"natureza": "tecnica"`) {
			t.Fatalf("rodada %d sem --natureza deveria retornar natureza=tecnica: %s", r, out)
		}
		if r == 3 && (!strings.Contains(out, `"acao": "redesenhar_tecnico"`) || strings.Contains(out, `"interromper_e_decidir"`)) {
			t.Fatalf("rodada 3 sem --natureza deveria acionar redesenhar_tecnico e nunca interromper_e_decidir: %s", out)
		}
	}

	// --natureza decisao_humana explícita continua acionando interromper_e_decidir na 3ª rodada.
	for r := 1; r <= 3; r++ {
		out := ok(t, env, "us", "achado", "orq/188", "--rodada", fmt.Sprint(r), "--pr", pr,
			"--classe", "escopo_produto", "--severidade", "serio", "--variante", fmt.Sprintf("h%d", r), "--natureza", "decisao_humana")
		if r == 3 && !strings.Contains(out, `"acao": "interromper_e_decidir"`) {
			t.Fatalf("rodada 3 com --natureza decisao_humana deveria acionar interromper_e_decidir: %s", out)
		}
	}
}

func TestUS188PendAddDeduplicacaoCLI(t *testing.T) {
	env := ambiente(t)
	ok(t, env, "coord", "registrar", "coord-188", "--projeto", "orq", "--modelo", "gemini-4-neon-medium")
	ok(t, env, "onda", "criar", "Onda pend", "--nome", "pend-188", "--us", "188")

	out1 := ok(t, env, "--output", "text", "pend", "add", "orq/188", "--tipo", "decisao", "Escolher estratégia de cache")
	out2 := ok(t, env, "--output", "text", "pend", "add", "orq/188", "--tipo", "decisao", "  escolher  estratégia de cache ")
	if strings.TrimSpace(out1) != "TG-188#P1" || strings.TrimSpace(out2) != "TG-188#P1" {
		t.Fatalf("esperava deduplicar TG-188#P1, veio %q e %q", out1, out2)
	}

	ok(t, env, "pend", "resolver", "orq/188#P1", "--resposta", "ok")
	out3 := ok(t, env, "--output", "text", "pend", "add", "orq/188", "--tipo", "decisao", "Escolher estratégia de cache")
	if strings.TrimSpace(out3) != "TG-188#P2" {
		t.Fatalf("após resolver P1, esperava abrir TG-188#P2, veio %q", out3)
	}
}
