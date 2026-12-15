package cli

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// TestCLIR15ConferenciaSemPaneEEsforcoDaDecisao repete pela CLI e pelo RPC os roteiros da revisão
// R14 (onda 436, orq #144): B1 (conferência sem pane aceitava modelo incompatível) e S1 (a entrega
// combinada apagava o esforço já declarado pelo mesmo produtor).
func TestCLIR15ConferenciaSemPaneEEsforcoDaDecisao(t *testing.T) {
	const sha2 = "2222222222222222222222222222222222222222"
	contrato := func(ondaID, modelo, esforco string) central.ContratoDespacho {
		famExec := "gemini"
		return central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc123",
			Status: "selecionado", Onda: ondaID, Projeto: "orq", US: "orq/170", Papel: "revisao", Rodada: 2, SHA: sha2,
			ExecutorFamilia:   &famExec,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "revisor-padrao", Harness: "codex", Modelo: modelo, Esforco: esforco, Familia: "gpt"},
		}
	}
	preparar := func(t *testing.T) (map[string]string, string) {
		env := ambiente(t)
		ok(t, env, "coord", "registrar", "qa", "--projeto", "orq", "--pane", "w1:p0")
		var o central.Onda
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "onda", "criar", "r15", "--nome", "r15", "--ate", "mr-pronta", "--us", "170")), &o); err != nil {
			t.Fatalf("onda: %v", err)
		}
		return env, fmt.Sprint(o.ID)
	}
	reservar := func(t *testing.T, env map[string]string, onda, chave string) central.Reserva {
		var r central.Reserva
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "reserva", "criar", onda, "--us", "170", "--classe", "revisor", "--papel", "revisao", "--chave", chave)), &r); err != nil {
			t.Fatalf("reserva: %v", err)
		}
		return r
	}
	metricas := func(t *testing.T, env map[string]string, modelo string) central.RelatorioMetricas {
		var m central.RelatorioMetricas
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "metricas", "--us", "orq/170", "--modelo", modelo)), &m); err != nil {
			t.Fatalf("metricas: %v", err)
		}
		return m
	}
	usSnapshot := func(t *testing.T, env map[string]string) central.US {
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

	for _, pane := range []string{"", "w1:p32"} {
		for _, variante := range []string{"exec", "rev"} {
			t.Run(fmt.Sprintf("B1_%s_pane_%q", variante, pane), func(t *testing.T) {
				env, onda := preparar(t)
				r := reservar(t, env, onda, "qa1")
				c2 := escreverContratoTemp(t, t.TempDir(), "c2.json", contrato(onda, "gpt-6.3-astra-medium", "medium"))
				conf := []string{"--coord", "qa", "despacho", "conferir", "--reserva", fmt.Sprint(r.ID), "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-medium", "--esforco", "medium"}
				if pane != "" {
					conf = append(conf, "--pane", pane)
				}
				ok(t, env, conf...)
				args := []string{"--coord", "qa", "us", "status", "170", variante, "--rodada", "2", "--reserva", fmt.Sprint(r.ID), "--geracao", fmt.Sprint(r.Geracao), "--pane", "w1:p32", "--modelo", "claude-sonnet-5-5"}
				if variante == "exec" {
					args = append(args, "--achados", "menor=1", "--causa-retorno", "codigo", "--sha", sha2)
				}
				if code := erroCLI(t, rodar(t, env, args...)); code != "divergencia_modelo" {
					t.Fatalf("esperava divergencia_modelo, veio %q", code)
				}
				u := usSnapshot(t, env)
				if u.Status != "wait" || len(u.Revisoes) != 0 || u.ModeloRevisor != nil {
					t.Fatalf("US não deveria avançar: status=%s revisoes=%d revisor=%v", u.Status, len(u.Revisoes), u.ModeloRevisor)
				}
				if m := metricas(t, env, "claude-sonnet-5-5"); len(m.Revisoes) != 0 {
					t.Fatalf("métricas não deveriam atribuir revisão a Claude: %+v", m.Revisoes)
				}
			})
		}
	}

	for _, segundo := range []string{"direta_e_done", "done_repetido"} {
		t.Run("S1_"+segundo, func(t *testing.T) {
			env, onda := preparar(t)
			r := reservar(t, env, onda, "qa2")
			c2 := escreverContratoTemp(t, t.TempDir(), "c2.json", contrato(onda, "gpt-6.3-astra-high", ""))
			id, gen := fmt.Sprint(r.ID), fmt.Sprint(r.Geracao)
			ok(t, env, "--coord", "qa", "reserva", "renovar", id, "--geracao", gen, "--pane", "w1:p32", "--status", "rev", "--papel", "revisao", "--rodada", "2", "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-high")
			if segundo == "direta_e_done" {
				ok(t, env, "--coord", "qa", "us", "revisao", "170", "--resultado", "aprovada", "--rodada", "2", "--sha", sha2, "--achados", "0", "--reserva", id, "--geracao", gen, "--pane", "w1:p32", "--esforco", "high")
			} else {
				ok(t, env, "--coord", "qa", "us", "status", "170", "done", "--rodada", "2", "--sha", sha2, "--achados", "0", "--reserva", id, "--geracao", gen, "--pane", "w1:p32", "--esforco", "high")
			}
			ok(t, env, "--coord", "qa", "us", "status", "170", "done", "--rodada", "2", "--sha", sha2, "--achados", "0", "--reserva", id, "--geracao", gen, "--pane", "w1:p32")
			u := usSnapshot(t, env)
			if u.Status != "done" || u.EsforcoRevisor == nil || *u.EsforcoRevisor != "high" {
				t.Fatalf("snapshot deveria manter done/high, veio status=%s esforco=%v", u.Status, u.EsforcoRevisor)
			}
			m := metricas(t, env, "gpt-6.3-astra-high")
			if len(m.Revisoes) != 1 || m.Revisoes[0].Esforco == nil || *m.Revisoes[0].Esforco != "high" || len(m.PorModelo) != 1 || m.PorModelo[0].Esforco == nil || *m.PorModelo[0].Esforco != "high" {
				t.Fatalf("rodada e PorModelo deveriam manter high: %+v %+v", m.Revisoes, m.PorModelo)
			}
		})
	}
}
