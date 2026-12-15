package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// TestCLIR16RodadaEfetivaEsforcoEPaneNovo repete pela CLI e pelo RPC os roteiros da revisão R15
// (onda 436, orq #144): B1 (pedido sem rodada gravava divergência e bloqueava a tentativa válida),
// S1 (status identificado sem rodada apagava o esforço da decisão do mesmo produtor) e S2
// (`onda ver` exibia o modelo do pane anterior no pane novo).
func TestCLIR16RodadaEfetivaEsforcoEPaneNovo(t *testing.T) {
	const (
		sha1 = "1111111111111111111111111111111111111111"
		sha2 = "2222222222222222222222222222222222222222"
	)
	contrato := func(ondaID string, rodada int, sha, modelo, esforco string) central.ContratoDespacho {
		famExec := "gemini"
		return central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc123",
			Status: "selecionado", Onda: ondaID, Projeto: "orq", US: "orq/170", Papel: "revisao", Rodada: rodada, SHA: sha,
			ExecutorFamilia:   &famExec,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "revisor-padrao", Harness: "codex", Modelo: modelo, Esforco: esforco, Familia: "gpt"},
		}
	}
	// Preparo comum da revisão R15.
	preparar := func(t *testing.T, esfConferencia string) (map[string]string, string) {
		env := ambiente(t)
		dir := t.TempDir()
		ok(t, env, "coord", "registrar", "qa", "--projeto", "orq", "--pane", "w1:p0")
		var o central.Onda
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "onda", "criar", "r16", "--nome", "r16", "--ate", "mr-pronta", "--us", "170")), &o); err != nil {
			t.Fatalf("onda: %v", err)
		}
		onda := fmt.Sprint(o.ID)
		c1 := escreverContratoTemp(t, dir, "c1.json", contrato(onda, 1, sha1, "gpt-6.3-astra-medium", "medium"))
		c2 := escreverContratoTemp(t, dir, "c2.json", contrato(onda, 2, sha2, "gpt-6.3-astra-high", ""))
		ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "170", "--classe", "revisor", "--papel", "revisao", "--chave", "qa1")
		ok(t, env, "--coord", "qa", "reserva", "renovar", "1", "--geracao", "1", "--pane", "w1:p31", "--status", "rev", "--papel", "revisao", "--rodada", "1", "--contrato", c1, "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium")
		ok(t, env, "--coord", "qa", "us", "status", "170", "exec", "--rodada", "1", "--sha", sha1, "--causa-retorno", "ci", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium", "--reserva", "1", "--geracao", "1")
		ok(t, env, "--coord", "qa", "reserva", "liberar", "1", "--geracao", "1", "--motivo", "devolvida", "--pane", "w1:p31", "--pane-status", "done")
		ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "170", "--classe", "revisor", "--papel", "revisao", "--chave", "qa2")
		conf := []string{"--coord", "qa", "despacho", "conferir", "--reserva", "2", "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-high"}
		if esfConferencia != "" {
			conf = append(conf, "--esforco", esfConferencia)
		}
		ok(t, env, conf...)
		return env, onda
	}
	us170 := func(t *testing.T, env map[string]string) central.US {
		var s central.Snapshot
		if err := json.Unmarshal([]byte(ok(t, env, "snapshot")), &s); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		for _, c := range s.Coordenadores {
			for _, o := range c.Ondas {
				for _, u := range o.US {
					if u.Ref == 170 {
						return u
					}
				}
			}
		}
		t.Fatalf("US 170 ausente do snapshot")
		return central.US{}
	}

	t.Run("B1_pedido_sem_rodada_recusado_e_valida_passa", func(t *testing.T) {
		env, _ := preparar(t, "")
		entrega := []string{"--coord", "qa", "us", "status", "170", "exec", "--sha", sha2, "--achados", "menor=1", "--causa-retorno", "codigo", "--reserva", "2", "--geracao", "2", "--pane", "w1:p32"}
		if code := erroCLI(t, rodar(t, env, append(entrega, "--modelo", "claude-sonnet-5-5")...)); code != "contrato_divergente" {
			t.Fatalf("pedido sem rodada com a US em r1: esperava contrato_divergente, veio %q", code)
		}
		ok(t, env, append(entrega, "--modelo", "gpt-6.3-astra-high", "--rodada", "2")...)
		u := us170(t, env)
		if u.Status != "exec" || u.Rodada == nil || *u.Rodada != 2 {
			t.Fatalf("US deveria estar em exec r2: %s r%v", u.Status, u.Rodada)
		}
		var r2 *central.RevisaoRodada
		for i := range u.Revisoes {
			if u.Revisoes[i].Rodada == 2 {
				r2 = &u.Revisoes[i]
			}
		}
		if r2 == nil || r2.Modelo == nil || *r2.Modelo != "gpt-6.3-astra-high" {
			t.Fatalf("rodada 2 deveria ser de GPT high: %+v", r2)
		}
	})

	t.Run("S1_status_identificado_preserva_esforco", func(t *testing.T) {
		env, _ := preparar(t, "")
		ok(t, env, "--coord", "qa", "us", "revisao", "170", "--rodada", "2", "--sha", sha2, "--resultado", "devolvida", "--achados", "menor=1", "--causa-retorno", "codigo", "--reserva", "2", "--geracao", "2", "--modelo", "gpt-6.3-astra-high", "--esforco", "high")
		if code := erroCLI(t, rodar(t, env, "--coord", "qa", "us", "status", "170", "rev", "--reserva", "2", "--geracao", "2", "--modelo", "gpt-6.3-astra-high")); code != "contrato_divergente" {
			t.Fatalf("status sem rodada com a US em r1: esperava contrato_divergente, veio %q", code)
		}
		if u := us170(t, env); u.EsforcoRevisor == nil || *u.EsforcoRevisor != "high" {
			t.Fatalf("recusa não pode apagar o esforço: %v", u.EsforcoRevisor)
		}
		ok(t, env, "--coord", "qa", "us", "status", "170", "rev", "--reserva", "2", "--geracao", "2", "--modelo", "gpt-6.3-astra-high", "--rodada", "2")
		u := us170(t, env)
		if u.EsforcoRevisor == nil || *u.EsforcoRevisor != "high" || u.Rodada == nil || *u.Rodada != 2 {
			t.Fatalf("status explícito deveria manter high em r2: esforco=%v rodada=%v", u.EsforcoRevisor, u.Rodada)
		}
	})

	t.Run("S2_onda_ver_nao_mostra_modelo_antigo_no_pane_novo", func(t *testing.T) {
		env, onda := preparar(t, "high")
		ok(t, env, "--coord", "qa", "us", "status", "170", "exec", "--rodada", "2", "--sha", sha2, "--causa-retorno", "ci", "--reserva", "2", "--geracao", "2", "--pane", "w1:p32")
		txt := ok(t, env, "--coord", "qa", "--output", "text", "onda", "ver", onda)
		var linha string
		for _, l := range strings.Split(txt, "\n") {
			if strings.Contains(l, "orq/170") {
				linha = l
			}
		}
		if !strings.Contains(linha, "pane w1:p32") {
			t.Fatalf("linha da US sem o pane novo: %q", linha)
		}
		if strings.Contains(linha, "gpt-6.3-astra-medium") || strings.Contains(linha, "medium") {
			t.Fatalf("onda ver atribuiu ao pane novo o par do pane anterior: %q", linha)
		}
		if u := us170(t, env); u.Modelo != nil || u.Esforco != nil {
			t.Fatalf("snapshot com par genérico antigo: (%v,%v)", u.Modelo, u.Esforco)
		}
	})
}
