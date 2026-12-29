package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/despacho"
)

func TestDespachoSemScriptsDeSelecaoEValidacao(t *testing.T) {
	dir := t.TempDir()
	app := &App{Env: func(k string) string {
		if k == "ORQ_SKILL_DIR" {
			return dir
		}
		return ""
	}}
	ad := app.resolverAdaptadoresDespacho("", "", "", "")
	ctx := t.Context()
	sha := strings.Repeat("a", 40)
	const pr = "https://github.com/BasisTI/orq/pull/94"
	arq := filepath.Join(dir, "relatorio.md")
	texto := "Rodada: 1\nSHA: " + sha + "\nPR: " + pr + "\nResultado: entregue\n## Testes\ngo test passou\n## Evidências\nTeste local do despacho\n"
	if err := os.WriteFile(arq, []byte(texto), 0600); err != nil {
		t.Fatal(err)
	}
	rel, err := ad.Validador.Validar(ctx, arq, "orq", pr, sha, 1, 0)
	if err != nil || !rel.Valido || rel.SHA != sha || rel.Rodada != 1 || rel.Veredito != "entregue" || len(rel.HashSHA256) != 64 {
		t.Fatalf("relatório: %+v, %v", rel, err)
	}
	if _, err := ad.Validador.Validar(ctx, arq, "orq", pr, sha, 2, 0); err == nil {
		t.Fatal("aceitou rodada divergente")
	}
	req := despacho.PedidoSeletor{ConfigPath: filepath.Join("..", "alias", "testdata", "orquestrador-14-aliases.toml"),
		Papel: "revisao", Onda: "1", Projeto: "orq", US: "orq/159", Rodada: 1, Base: "main", SHA: sha,
		ExecutorFamilias: []string{"gemini"}, SomenteLeitura: true,
		SaidaPath: filepath.Join(dir, "contrato.json"),
	}
	c, raw, err := ad.Seletor.Selecionar(ctx, req)
	if err != nil || c.Escolhido == nil || c.Escolhido.Familia != "gpt" || c.SHA != sha || len(raw) == 0 {
		t.Fatalf("contrato: %s, %v", raw, err)
	}
	if _, err := os.Stat(req.SaidaPath); !os.IsNotExist(err) {
		t.Fatal("plano escreveu contrato")
	}
	req.SomenteLeitura = false
	req.ExecutorFamilias = []string{"gpt"}
	c, _, err = ad.Seletor.Selecionar(ctx, req)
	if err != nil || c.Escolhido == nil || c.Escolhido.Familia == "gpt" {
		t.Fatalf("separação de famílias: %+v, %v", c, err)
	}
	if _, err := os.Stat(req.SaidaPath); err != nil {
		t.Fatal(err)
	}
}

func TestTransicaoRecusaOverrideAntesDaCentral(t *testing.T) {
	for _, flag := range []string{"--seletor", "--validador-relatorio"} {
		caminho := filepath.Join(t.TempDir(), "ausente")
		rc, out, stderr := rodarAliasCLI(t, false, "despacho", "transicao", "orq/159", flag, caminho)
		if rc == 0 || !strings.Contains(out+stderr, "script_indisponivel") {
			t.Errorf("%s: rc=%d %s%s", flag, rc, out, stderr)
		}
	}
}

func TestDespachoScriptsExplicitos(t *testing.T) {
	dir := t.TempDir()
	script := func(nome, saida string) string {
		path := filepath.Join(dir, nome)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+saida+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	seletor := script("seletor", `{"status":"sem_candidato_elegivel"}`)
	validador := script("validador", `{"valido":true,"rodada":3,"sha":"abcdef1","versao_entrega":2}`)
	app := &App{Env: func(string) string { return "" }}
	ad := app.resolverAdaptadoresDespacho("", seletor, validador, "")
	c, _, err := ad.Seletor.Selecionar(t.Context(), despacho.PedidoSeletor{})
	if err != nil || c.Status != "sem_candidato_elegivel" {
		t.Fatalf("seletor externo: %+v, %v", c, err)
	}
	arquivo := filepath.Join(dir, "relatorio.md")
	if err := os.WriteFile(arquivo, []byte("Resultado: entregue\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rel, err := ad.Validador.Validar(t.Context(), arquivo, "", "", "", 0, 0)
	if err != nil || !rel.Valido || rel.Rodada != 3 || rel.SHA != "abcdef1" || rel.VersaoEntrega != 2 {
		t.Fatalf("validador externo: %+v, %v", rel, err)
	}
}
