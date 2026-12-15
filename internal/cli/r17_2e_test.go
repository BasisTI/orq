package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// TestCLIR17RenovarEsforcoEMesmoPane repete pela CLI e pelo RPC os dois cenários da revisão R16
// (onda 436, orq #144): S1 (renovar com --status apagava esforço da decisão do mesmo produtor) e
// S2 (troca de produtor reutilizando o mesmo pane mantinha a identidade do produtor anterior).
func TestCLIR17RenovarEsforcoEMesmoPane(t *testing.T) {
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
	preparar := func(t *testing.T) (map[string]string, string, string) {
		env := ambiente(t)
		dir := t.TempDir()
		ok(t, env, "coord", "registrar", "qa", "--projeto", "orq", "--pane", "w1:p0")
		var o central.Onda
		if err := json.Unmarshal([]byte(ok(t, env, "--coord", "qa", "onda", "criar", "r17", "--nome", "r17", "--ate", "mr-pronta", "--us", "170")), &o); err != nil {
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
		return env, onda, c2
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
	linhaUS := func(t *testing.T, env map[string]string, onda string) string {
		txt := ok(t, env, "--coord", "qa", "--output", "text", "onda", "ver", onda)
		for _, l := range strings.Split(txt, "\n") {
			if strings.Contains(l, "orq/170") {
				return l
			}
		}
		t.Fatalf("US 170 ausente em onda ver: %s", txt)
		return ""
	}

	t.Run("S1_renovar_com_status_preserva_high_da_decisao", func(t *testing.T) {
		env, onda, c2 := preparar(t)
		ok(t, env, "--coord", "qa", "reserva", "renovar", "2", "--geracao", "2", "--pane", "w1:p32", "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-high")
		ok(t, env, "--coord", "qa", "us", "revisao", "170", "--rodada", "2", "--sha", sha2, "--resultado", "aprovada", "--achados", "0", "--reserva", "2", "--geracao", "2", "--pane", "w1:p32", "--esforco", "high")
		ok(t, env, "--coord", "qa", "reserva", "renovar", "2", "--geracao", "2", "--pane", "w1:p32", "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-high", "--status", "rev", "--papel", "revisao", "--rodada", "2")
		u := us170(t, env)
		if u.EsforcoRevisor == nil || *u.EsforcoRevisor != "high" || u.Esforco == nil || *u.Esforco != "high" {
			t.Fatalf("snapshot perdeu high após renovar com status: revisor=%v genérico=%v", u.EsforcoRevisor, u.Esforco)
		}
		if l := linhaUS(t, env, onda); !strings.Contains(l, "gpt-6.3-astra-high high") {
			t.Fatalf("onda ver deixou de exibir high: %q", l)
		}
	})

	t.Run("S2_troca_de_produtor_reutilizando_p31", func(t *testing.T) {
		env, onda, c2 := preparar(t)
		ok(t, env, "--coord", "qa", "reserva", "renovar", "2", "--geracao", "2", "--pane", "w1:p31", "--contrato", c2, "--harness", "codex", "--modelo", "gpt-6.3-astra-high", "--status", "rev", "--papel", "revisao", "--rodada", "2")
		u := us170(t, env)
		if u.ModeloRevisor == nil || *u.ModeloRevisor != "gpt-6.3-astra-high" || u.EsforcoRevisor != nil || u.Modelo == nil || *u.Modelo != "gpt-6.3-astra-high" || u.Esforco != nil {
			t.Fatalf("snapshot manteve produtor anterior em P31: rev=(%v,%v) gen=(%v,%v)", u.ModeloRevisor, u.EsforcoRevisor, u.Modelo, u.Esforco)
		}
		l := linhaUS(t, env, onda)
		if !strings.Contains(l, "rev:gpt-6.3-astra-high") || strings.Contains(l, "gpt-6.3-astra-medium") || strings.Contains(l, "medium") {
			t.Fatalf("onda ver exibiu modelo anterior em P31 reutilizado: %q", l)
		}
	})
}
