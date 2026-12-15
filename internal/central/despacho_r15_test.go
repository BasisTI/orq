package central_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// R15: a conferência sem pane identifica a tentativa e limita o que ela declara, mas não prova
// execução para preencher campos omitidos; e o esforço já declarado numa decisão continua com
// ela enquanto o mesmo produtor (reserva, geração) repete ou completa a entrega, sem ser herdado
// de um produtor anterior.

type r15Ambiente struct {
	st      *central.Store
	db      *sql.DB
	coord   central.Coordenador
	ondaID  int64
	u       refs.US
	avancar func(time.Duration)
}

const (
	r15SHA1     = "1111111111111111111111111111111111111111"
	r15SHA2     = "2222222222222222222222222222222222222222"
	r15PaneP1   = "w1:p1"
	r15PaneP31  = "w1:p31"
	r15PaneP32  = "w1:p32"
	r15ModGem   = "gemini-4-neon-medium"
	r15ModGPTM  = "gpt-6.3-astra-medium"
	r15ModGPTH  = "gpt-6.3-astra-high"
	r15ModClaud = "claude-sonnet-5-5"
)

func r15Ptr[T any](v T) *T { return &v }

func r15Str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func r15NovoAmbiente(t *testing.T) r15Ambiente {
	t.Helper()
	ctx := context.Background()
	dsn := pgteste.Novo(t)
	st, err := central.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	agora := time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "qa", Pane: "w1:p0", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 170}
	o, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r15", Titulo: "R15", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u}})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	return r15Ambiente{st: st, db: db, coord: coord, ondaID: o.ID, u: u, avancar: func(d time.Duration) { agora = agora.Add(d) }}
}

func r15Contrato(ondaID int64, u refs.US, rod int, sha, mod, esf string) central.ContratoDespacho {
	famExec := "gemini"
	c := contratoImplementacaoValido()
	c.Onda = fmt.Sprint(ondaID)
	c.US = u.Chave()
	c.Papel = "revisao"
	c.Rodada = rod
	c.SHA = sha
	c.ExecutorFamilia = &famExec
	c.Escolhido = &central.ModeloContrato{Alias: "revisor-padrao", Harness: "codex", Modelo: mod, Esforco: esf, Familia: "gpt"}
	return c
}

// r15Estado devolve o conteúdo ordenado de cada tabela que a decisão pode tocar.
func r15Estado(t *testing.T, a r15Ambiente) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tab := range []string{"us", "reserva", "despacho_controle", "revisao_rodada", "evento"} {
		var s sql.NullString
		q := fmt.Sprintf(`SELECT string_agg(row_to_json(t)::text, E'\n' ORDER BY row_to_json(t)::text) FROM %s t`, tab)
		if err := a.db.QueryRowContext(context.Background(), q).Scan(&s); err != nil {
			t.Fatalf("estado %s: %v", tab, err)
		}
		out[tab] = s.String
	}
	return out
}

func r15Iguais(t *testing.T, contexto string, antes, depois map[string]string, tabelas ...string) {
	t.Helper()
	for _, tab := range tabelas {
		if antes[tab] != depois[tab] {
			t.Fatalf("%s: tabela %s mudou\nantes:  %s\ndepois: %s", contexto, tab, antes[tab], depois[tab])
		}
	}
}

func r15NovosEventos(t *testing.T, a r15Ambiente, desdeID int64) []struct {
	tipo    string
	detalhe map[string]any
} {
	t.Helper()
	rows, err := a.db.QueryContext(context.Background(), `SELECT tipo, detalhe FROM evento WHERE id > $1 ORDER BY id`, desdeID)
	if err != nil {
		t.Fatalf("eventos: %v", err)
	}
	defer rows.Close()
	var out []struct {
		tipo    string
		detalhe map[string]any
	}
	for rows.Next() {
		var tipo, det string
		if err := rows.Scan(&tipo, &det); err != nil {
			t.Fatalf("scan evento: %v", err)
		}
		m := map[string]any{}
		_ = json.Unmarshal([]byte(det), &m)
		out = append(out, struct {
			tipo    string
			detalhe map[string]any
		}{tipo, m})
	}
	return out
}

func r15UltimoEvento(t *testing.T, a r15Ambiente) int64 {
	t.Helper()
	var id sql.NullInt64
	if err := a.db.QueryRowContext(context.Background(), `SELECT MAX(id) FROM evento`).Scan(&id); err != nil {
		t.Fatalf("max evento: %v", err)
	}
	return id.Int64
}

// TestAchadosR15ConferenciaSemPaneNaoAceitaModeloIncompativel reproduz o B1 da revisão R14: com
// conferência positiva sem pane, a tentativa identificada declarava outro modelo e a Store aceitava.
func TestAchadosR15ConferenciaSemPaneNaoAceitaModeloIncompativel(t *testing.T) {
	ctx := context.Background()
	type operacao struct {
		nome    string
		direta  bool
		status  central.MudancaStatus
		revisao central.NovaRevisao
	}
	// Prepara a tentativa 1/1 conferida com GPT medium, com ou sem pane observado.
	preparar := func(t *testing.T, comPane bool) (r15Ambiente, central.Reserva) {
		a := r15NovoAmbiente(t)
		res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa1"})
		if err != nil {
			t.Fatalf("reservar: %v", err)
		}
		obs := central.IdentidadeObservada{Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}
		if comPane {
			obs.PaneID = r15PaneP32
		}
		if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res.ID, r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTM, "medium"), obs); err != nil {
			t.Fatalf("conferir: %v", err)
		}
		return a, res
	}
	ops := func(res central.Reserva) []operacao {
		id, gen := r15Ptr(res.ID), r15Ptr(res.Geracao)
		return []operacao{
			{nome: "exec_combinado_modelo", status: central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), ReservaID: id, Geracao: gen, Pane: r15Ptr(r15PaneP32), Modelo: r15Ptr(r15ModClaud), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo"), SHA: r15Ptr(r15SHA2)}},
			{nome: "rev_identificado_modelo", status: central.MudancaStatus{Status: "rev", Rodada: r15Ptr(2), ReservaID: id, Geracao: gen, Pane: r15Ptr(r15PaneP32), Modelo: r15Ptr(r15ModClaud)}},
			{nome: "exec_combinado_esforco", status: central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), ReservaID: id, Geracao: gen, Esforco: r15Ptr("low"), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo"), SHA: r15Ptr(r15SHA2)}},
			{nome: "rev_identificado_esforco", status: central.MudancaStatus{Status: "rev", Rodada: r15Ptr(2), ReservaID: id, Geracao: gen, Esforco: r15Ptr("low")}},
			{nome: "rev_administrativo_modelo", status: central.MudancaStatus{Status: "rev", Rodada: r15Ptr(2), Modelo: r15Ptr(r15ModClaud)}},
			{nome: "direta_devolvida_modelo", direta: true, revisao: central.NovaRevisao{Rodada: 2, ReservaID: id, Geracao: gen, SHA: r15Ptr(r15SHA2), Resultado: "devolvida", Modelo: r15Ptr(r15ModClaud), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo")}},
			{nome: "direta_falhou_modelo", direta: true, revisao: central.NovaRevisao{Rodada: 2, ReservaID: id, Geracao: gen, SHA: r15Ptr(r15SHA2), Resultado: "falhou", Modelo: r15Ptr(r15ModClaud)}},
			{nome: "direta_bloqueada_esforco", direta: true, revisao: central.NovaRevisao{Rodada: 2, ReservaID: id, Geracao: gen, SHA: r15Ptr(r15SHA2), Resultado: "bloqueada", Esforco: r15Ptr("low")}},
		}
	}
	for _, comPane := range []bool{false, true} {
		rotulo := "sem_pane"
		if comPane {
			rotulo = "pane_p32"
		}
		for i := range ops(central.Reserva{}) {
			a, res := preparar(t, comPane)
			op := ops(res)[i]
			t.Run(rotulo+"/"+op.nome, func(t *testing.T) {
				antes := r15Estado(t, a)
				ultimo := r15UltimoEvento(t, a)
				var err error
				if op.direta {
					_, err = a.st.RegistrarRevisao(ctx, &a.coord, a.u, op.revisao)
				} else {
					_, _, err = a.st.AtualizarStatus(ctx, &a.coord, a.u, op.status)
				}
				if err == nil || output.AsError(err).Code != "divergencia_modelo" {
					t.Fatalf("esperava divergencia_modelo, veio %v", err)
				}
				depois := r15Estado(t, a)
				// Nada da execução avança: US, início da reserva e rodada intactos.
				r15Iguais(t, op.nome, antes, depois, "us", "reserva", "revisao_rodada")
				evs := r15NovosEventos(t, a, ultimo)
				if op.direta {
					// A revisão direta só declara: recusa sem invalidar a conferência.
					r15Iguais(t, op.nome, antes, depois, "despacho_controle", "evento")
				} else {
					// O status é observação da execução: invalida a conferência e registra só isso.
					if len(evs) != 1 || evs[0].tipo != "us.despacho_divergencia" {
						t.Fatalf("esperava só us.despacho_divergencia, veio %+v", evs)
					}
					var div bool
					if err := a.db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, res.ID).Scan(&div); err != nil || !div {
						t.Fatalf("conferência deveria ficar divergente: div=%v err=%v", div, err)
					}
				}
				met, err := a.st.ConsultarMetricas(ctx, &a.coord, central.FiltroMetricas{US: &a.u, Modelo: r15ModClaud})
				if err != nil || len(met.Revisoes) != 0 {
					t.Fatalf("métricas por Claude deveriam estar vazias: %+v err=%v", met.Revisoes, err)
				}
			})
		}
	}

	// Controles positivos: a mesma conferência aceita o modelo conferido e só preenche omitidos com pane.
	casosPositivos := []struct {
		nome    string
		comPane bool
		direta  bool
		modelo  *string
		esforco *string
		modEsp  string // "" = nil
		esfEsp  string
	}{
		{"sem_pane_exec_modelo_conferido", false, false, r15Ptr(r15ModGPTM), nil, r15ModGPTM, ""},
		{"sem_pane_exec_sem_identidade", false, false, nil, nil, "", ""},
		{"sem_pane_exec_esforco_conferido", false, false, nil, r15Ptr("medium"), "", "medium"},
		{"sem_pane_falhou_sem_identidade", false, true, nil, nil, "", ""},
		{"pane_exec_sem_identidade", true, false, nil, nil, r15ModGPTM, "medium"},
		{"pane_falhou_sem_identidade", true, true, nil, nil, r15ModGPTM, "medium"},
		{"pane_exec_modelo_conferido", true, false, r15Ptr(r15ModGPTM), nil, r15ModGPTM, "medium"},
	}
	for _, tc := range casosPositivos {
		t.Run("positivo/"+tc.nome, func(t *testing.T) {
			a, res := preparar(t, tc.comPane)
			var err error
			if tc.direta {
				_, err = a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: r15Ptr(r15SHA2), Resultado: "falhou", Modelo: tc.modelo, Esforco: tc.esforco})
			} else {
				_, _, err = a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), ReservaID: &res.ID, Geracao: &res.Geracao, Modelo: tc.modelo, Esforco: tc.esforco, Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo"), SHA: r15Ptr(r15SHA2)})
			}
			if err != nil {
				t.Fatalf("entrega compatível recusada: %v", err)
			}
			got, err := a.st.LerUS(ctx, a.u)
			if err != nil {
				t.Fatalf("LerUS: %v", err)
			}
			if len(got.Revisoes) != 1 {
				t.Fatalf("esperava 1 rodada, veio %+v", got.Revisoes)
			}
			r := got.Revisoes[0]
			if r15Str(r.Modelo) != r15Str(nilSeVazio(tc.modEsp)) || r15Str(r.Esforco) != r15Str(nilSeVazio(tc.esfEsp)) {
				t.Fatalf("rodada esperava (%s,%s), veio (%s,%s)", r15Str(nilSeVazio(tc.modEsp)), r15Str(nilSeVazio(tc.esfEsp)), r15Str(r.Modelo), r15Str(r.Esforco))
			}
			if !tc.direta && (r15Str(got.ModeloRevisor) != r15Str(r.Modelo) || r15Str(got.EsforcoRevisor) != r15Str(r.Esforco)) {
				t.Fatalf("US (%s,%s) diverge da rodada (%s,%s)", r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15Str(r.Modelo), r15Str(r.Esforco))
			}
		})
	}

	// Conferência pendente (contrato vinculado, sem observação): a falha continua registrável com a
	// declaração do produtor e sem atribuição ao modelo apenas previsto (comportamento da R13).
	t.Run("pendente_falhou_declarada_sem_atribuir_previsto", func(t *testing.T) {
		a := r15NovoAmbiente(t)
		res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa-pend"})
		if err != nil {
			t.Fatalf("reservar: %v", err)
		}
		if _, err := a.st.RegistrarDespacho(ctx, &a.coord, res.ID, r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTM, "medium"), central.AlvoDespacho{}); err != nil {
			t.Fatalf("validar: %v", err)
		}
		r, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: r15Ptr(r15SHA2), Resultado: "falhou"})
		if err != nil || r.Revisao.Modelo != nil || r.Revisao.Esforco != nil {
			t.Fatalf("falha sem identidade deveria passar sem atribuição: %+v err=%v", r.Revisao, err)
		}
	})
}

func nilSeVazio(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// TestAchadosR15EsforcoDaDecisaoMesmoProdutor reproduz o S1 da revisão R14 e cobre a tabela de
// casos: pane presente ou ausente, esforço no contrato, na observação e na declaração (primeira e
// segunda entrega), entrega direta e combinada, repetição e troca de produtor.
func TestAchadosR15EsforcoDaDecisaoMesmoProdutor(t *testing.T) {
	ctx := context.Background()
	type passo struct {
		direta    bool
		alvo      string // direta: resultado; combinada: status
		esforco   *string
		erroCode  string
		inerte    bool // a chamada não pode escrever nada
		semEvento bool
	}
	high, low := r15Ptr("high"), r15Ptr("low")
	casos := []struct {
		nome        string
		comPane     bool
		esfContrato string
		esfObs      string
		passos      []passo
		esfFinal    string // "" = nil
	}{
		// Pane presente (conferência positiva completa).
		{"pane/direta_high_combinada_omitida", true, "", "", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done"}}, "high"},
		{"pane/direta_high_combinada_high", true, "", "", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done", esforco: high}}, "high"},
		{"pane/combinada_high_repetida_omitida", true, "", "", []passo{{alvo: "done", esforco: high}, {alvo: "done", inerte: true}}, "high"},
		{"pane/combinada_high_repetida_high", true, "", "", []passo{{alvo: "done", esforco: high}, {alvo: "done", esforco: high, inerte: true}}, "high"},
		{"pane/exec_high_done_omitido", true, "", "", []passo{{alvo: "exec", esforco: high}, {alvo: "done"}}, "high"},
		{"pane/exec_high_done_high", true, "", "", []passo{{alvo: "exec", esforco: high}, {alvo: "done", esforco: high}}, "high"},
		{"pane/exec_high_exec_omitido", true, "", "", []passo{{alvo: "exec", esforco: high}, {alvo: "exec", inerte: true}}, "high"},
		{"pane/observado_high_sem_declaracao", true, "", "high", []passo{{alvo: "exec"}, {alvo: "done"}}, "high"},
		{"pane/contrato_high_direta_omitida", true, "high", "high", []passo{{direta: true, alvo: "aprovada"}, {alvo: "done"}}, "high"},
		{"pane/sem_origem_nao_herda_r1", true, "", "", []passo{{alvo: "done"}, {alvo: "done", inerte: true}}, ""},
		{"pane/direta_sem_origem_combinada_omitida", true, "", "", []passo{{direta: true, alvo: "aprovada"}, {alvo: "done"}}, ""},
		{"pane/declaracao_explicita_corrige", true, "", "", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done", esforco: low}}, "low"},
		{"pane/divergente_do_observado", true, "", "high", []passo{{direta: true, alvo: "aprovada", esforco: high}, {alvo: "done", esforco: low, erroCode: "divergencia_modelo", semEvento: true}}, "high"},
		// Pane ausente (conferência positiva sem prova de execução): só devolução e falha.
		{"sem_pane/direta_high_combinada_omitida", false, "", "", []passo{{direta: true, alvo: "devolvida", esforco: high}, {alvo: "exec"}}, "high"},
		{"sem_pane/combinada_high_repetida_omitida", false, "", "", []passo{{alvo: "exec", esforco: high}, {alvo: "exec", inerte: true}}, "high"},
		{"sem_pane/observado_high_nao_preenche", false, "", "high", []passo{{alvo: "exec"}, {alvo: "exec", inerte: true}}, ""},
		{"sem_pane/sem_origem_nao_herda_r1", false, "", "", []passo{{direta: true, alvo: "devolvida"}, {alvo: "exec"}}, ""},
		{"sem_pane/direta_falhou_high_combinada", false, "", "", []passo{{direta: true, alvo: "falhou", esforco: high}, {alvo: "exec"}}, "high"},
		{"sem_pane/aprovacao_recusada", false, "", "", []passo{{alvo: "exec", esforco: high}, {alvo: "done", erroCode: "conferencia_pendente", inerte: true}}, "high"},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			a, res2 := r15PrepararR2(t, tc.comPane, tc.esfContrato, tc.esfObs)
			for i, p := range tc.passos {
				antes := r15Estado(t, a)
				ultimo := r15UltimoEvento(t, a)
				var err error
				var alterada bool
				if p.direta {
					nr := central.NovaRevisao{Rodada: 2, ReservaID: &res2.ID, Geracao: &res2.Geracao, SHA: r15Ptr(r15SHA2), Resultado: p.alvo, Esforco: p.esforco}
					if tc.comPane {
						nr.Pane = r15Ptr(r15PaneP32)
					}
					switch p.alvo {
					case "aprovada":
						nr.Achados = &central.AchadosRevisao{}
					case "devolvida":
						nr.Achados, nr.CausaRetorno = &central.AchadosRevisao{Menor: 1}, r15Ptr("codigo")
					}
					var r central.ResultadoRegistroRevisao
					r, err = a.st.RegistrarRevisao(ctx, &a.coord, a.u, nr)
					alterada = r.Criada || r.Atualizada
				} else {
					m := central.MudancaStatus{Status: p.alvo, Rodada: r15Ptr(2), SHA: r15Ptr(r15SHA2), ReservaID: &res2.ID, Geracao: &res2.Geracao, Esforco: p.esforco}
					if tc.comPane {
						m.Pane = r15Ptr(r15PaneP32)
					}
					if p.alvo == "done" {
						m.Achados = &central.AchadosRevisao{}
					} else {
						m.Achados, m.CausaRetorno = &central.AchadosRevisao{Menor: 1}, r15Ptr("codigo")
					}
					_, alterada, err = a.st.AtualizarStatus(ctx, &a.coord, a.u, m)
				}
				if p.erroCode != "" {
					if err == nil || output.AsError(err).Code != p.erroCode {
						t.Fatalf("passo %d: esperava %s, veio %v", i, p.erroCode, err)
					}
				} else if err != nil {
					t.Fatalf("passo %d: %v", i, err)
				}
				depois := r15Estado(t, a)
				if p.inerte {
					if alterada {
						t.Fatalf("passo %d: repetição deveria ser inerte (alterada=true)", i)
					}
					r15Iguais(t, fmt.Sprintf("passo %d", i), antes, depois, "us", "reserva", "despacho_controle", "revisao_rodada", "evento")
				}
				if p.semEvento {
					r15Iguais(t, fmt.Sprintf("passo %d", i), antes, depois, "us", "reserva", "revisao_rodada")
				}
				// Depois de cada entrega aceita, a US mostra o par da decisão da rodada 2.
				if err == nil {
					got, errL := a.st.LerUS(ctx, a.u)
					if errL != nil {
						t.Fatalf("LerUS: %v", errL)
					}
					for _, r := range got.Revisoes {
						if r.Rodada == 2 && (r15Str(r.Modelo) != r15Str(got.ModeloRevisor) || r15Str(r.Esforco) != r15Str(got.EsforcoRevisor)) {
							t.Fatalf("passo %d: US (%s,%s) diverge da rodada 2 (%s,%s)", i, r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15Str(r.Modelo), r15Str(r.Esforco))
						}
					}
				}
				// O diário nunca apaga um esforço que continua valendo.
				for _, ev := range r15NovosEventos(t, a, ultimo) {
					if ev.tipo != "us.status" {
						continue
					}
					if v, ok := ev.detalhe["esforco_revisor"]; ok && v == nil && tc.esfFinal != "" {
						t.Fatalf("passo %d: us.status apagou esforco_revisor: %v", i, ev.detalhe)
					}
				}
			}
			// US/snapshot, rodada e PorModelo contam a mesma história.
			snap, err := a.st.Snapshot(ctx, false)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			uSnap := snap.Coordenadores[0].Ondas[0].US[0]
			esperado := nilSeVazio(tc.esfFinal)
			var modEsperado *string
			if tc.comPane {
				modEsperado = r15Ptr(r15ModGPTH)
			}
			if r15Str(uSnap.EsforcoRevisor) != r15Str(esperado) || r15Str(uSnap.ModeloRevisor) != r15Str(modEsperado) {
				t.Fatalf("snapshot revisor (%s,%s), esperava (%s,%s)", r15Str(uSnap.ModeloRevisor), r15Str(uSnap.EsforcoRevisor), r15Str(modEsperado), r15Str(esperado))
			}
			if r15Str(uSnap.ModeloExecutor) != r15ModGem {
				t.Fatalf("executor deveria seguir %s, veio %s", r15ModGem, r15Str(uSnap.ModeloExecutor))
			}
			var r2 *central.RevisaoRodada
			for i := range uSnap.Revisoes {
				if uSnap.Revisoes[i].Rodada == 2 {
					r2 = &uSnap.Revisoes[i]
				}
			}
			if r2 == nil || r15Str(r2.Esforco) != r15Str(esperado) || r15Str(r2.Modelo) != r15Str(modEsperado) {
				t.Fatalf("rodada 2 esperava (%s,%s), veio %+v", r15Str(modEsperado), r15Str(esperado), r2)
			}
			met, err := a.st.ConsultarMetricas(ctx, &a.coord, central.FiltroMetricas{US: &a.u})
			if err != nil {
				t.Fatalf("métricas: %v", err)
			}
			achou := false
			for _, pm := range met.PorModelo {
				if r15Str(pm.Modelo) == r15Str(modEsperado) && !strings.EqualFold(r15Str(pm.Modelo), r15ModGPTM) {
					achou = true
					if r15Str(pm.Esforco) != r15Str(esperado) {
						t.Fatalf("PorModelo esforço %s, esperava %s", r15Str(pm.Esforco), r15Str(esperado))
					}
				}
			}
			if !achou {
				t.Fatalf("PorModelo sem a rodada 2: %+v", met.PorModelo)
			}
		})
	}
}

// r15PrepararR2 deixa a R1 devolvida por GPT medium (produtor 1/1) e liberada — única origem de
// "medium" — e a tentativa R2 (GPT high) conferida com ou sem pane, com a US em rev.
func r15PrepararR2(t *testing.T, comPane bool, esfContrato, esfObs string) (r15Ambiente, central.Reserva) {
	t.Helper()
	ctx := context.Background()
	a := r15NovoAmbiente(t)
	// R1 devolvida por GPT medium (produtor 1/1) e liberada: é a única origem de "medium".
	if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Pane: r15Ptr(r15PaneP1), Modelo: r15Ptr(r15ModGem), Esforco: r15Ptr("medium")}); err != nil {
		t.Fatalf("exec inicial: %v", err)
	}
	res1, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r1"})
	if err != nil {
		t.Fatalf("reservar R1: %v", err)
	}
	c1 := r15Contrato(a.ondaID, a.u, 1, r15SHA1, r15ModGPTM, "medium")
	if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res1.ID, Geracao: res1.Geracao, PaneID: r15Ptr(r15PaneP31), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(1), Contrato: &c1, Observado: &central.IdentidadeObservada{PaneID: r15PaneP31, Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}}); err != nil {
		t.Fatalf("renovar R1: %v", err)
	}
	if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Rodada: r15Ptr(1), SHA: r15Ptr(r15SHA1), CausaRetorno: r15Ptr("ci"), ReservaID: &res1.ID, Geracao: &res1.Geracao}); err != nil {
		t.Fatalf("devolver R1: %v", err)
	}
	a.avancar(2 * time.Second)
	if _, err := a.st.LiberarReserva(ctx, &a.coord, central.PedidoLiberacao{ID: res1.ID, Geracao: res1.Geracao, Motivo: "devolvida", PaneVerificado: &central.PaneVerificado{PaneID: r15PaneP31, Status: "done", VerificadoEm: a.st.Now().Format(time.RFC3339Nano), Geracao: res1.Geracao}}); err != nil {
		t.Fatalf("liberar R1: %v", err)
	}
	res2, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "r2"})
	if err != nil {
		t.Fatalf("reservar R2: %v", err)
	}
	c2 := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTH, esfContrato)
	obs := central.IdentidadeObservada{Harness: "codex", Modelo: r15ModGPTH, Esforco: esfObs}
	if comPane {
		obs.PaneID = r15PaneP32
		if _, err := a.st.RenovarReserva(ctx, &a.coord, central.PedidoRenovacao{ID: res2.ID, Geracao: res2.Geracao, PaneID: r15Ptr(r15PaneP32), StatusUS: r15Ptr("rev"), Papel: r15Ptr("revisao"), Rodada: r15Ptr(2), Contrato: &c2, Observado: &obs}); err != nil {
			t.Fatalf("renovar R2: %v", err)
		}
	} else {
		if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res2.ID, c2, obs); err != nil {
			t.Fatalf("conferir R2 sem pane: %v", err)
		}
		if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "rev"}); err != nil {
			t.Fatalf("rev administrativo: %v", err)
		}
	}
	return a, res2
}

// TestAchadosR15QAAdversarial cobre os achados do QA adversarial sobre o delta R15:
//   - decisão declarada com a conferência pendente e contradita pela conferência posterior não
//     volta para a US, a rodada nem o diário por herança numa entrega com campos omitidos;
//   - status administrativo com conferência sem pane não confronta papel/rodada guardados na US
//     nem modelo de outro papel (preserva o comportamento anterior);
//   - status identificado do revisor que declara o modelo substitui o par inteiro, sem misturar o
//     esforço de um produtor anterior.
func TestAchadosR15QAAdversarial(t *testing.T) {
	ctx := context.Background()

	for _, comPane := range []bool{false, true} {
		t.Run(fmt.Sprintf("decisao_pendente_contradita_pela_conferencia_pane_%v", comPane), func(t *testing.T) {
			a := r15NovoAmbiente(t)
			res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa-dec"})
			if err != nil {
				t.Fatalf("reservar: %v", err)
			}
			c := r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTM, "medium")
			if _, err := a.st.RegistrarDespacho(ctx, &a.coord, res.ID, c, central.AlvoDespacho{}); err != nil {
				t.Fatalf("validar: %v", err)
			}
			if _, err := a.st.RegistrarRevisao(ctx, &a.coord, a.u, central.NovaRevisao{Rodada: 2, ReservaID: &res.ID, Geracao: &res.Geracao, SHA: r15Ptr(r15SHA2), Resultado: "devolvida", Modelo: r15Ptr(r15ModClaud), Esforco: r15Ptr("low"), Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo")}); err != nil {
				t.Fatalf("devolvida com conferência pendente: %v", err)
			}
			obs := central.IdentidadeObservada{Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}
			if comPane {
				obs.PaneID = r15PaneP32
			}
			if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res.ID, c, obs); err != nil {
				t.Fatalf("conferir: %v", err)
			}
			antes := r15Estado(t, a)
			m := central.MudancaStatus{Status: "exec", Rodada: r15Ptr(2), SHA: r15Ptr(r15SHA2), ReservaID: &res.ID, Geracao: &res.Geracao, Achados: &central.AchadosRevisao{Menor: 1}, CausaRetorno: r15Ptr("codigo")}
			if comPane {
				m.Pane = r15Ptr(r15PaneP32)
			}
			if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m); err == nil || output.AsError(err).Code != "divergencia_modelo" {
				t.Fatalf("decisão contradita pela conferência deveria ser recusada com divergencia_modelo, veio %v", err)
			}
			r15Iguais(t, "decisão contradita", antes, r15Estado(t, a), "us", "reserva", "despacho_controle", "revisao_rodada", "evento")
		})
	}

	t.Run("administrativo_sem_pane_preserva_comportamento_anterior", func(t *testing.T) {
		casos := []struct {
			nome      string
			papelUS   string
			mudanca   central.MudancaStatus
			deveFalha string
		}{
			{"A1_rev_sem_flags_papel_implementacao", "implementacao", central.MudancaStatus{Status: "rev"}, ""},
			{"A5_exec_esforco_papel_implementacao", "implementacao", central.MudancaStatus{Status: "exec", Esforco: r15Ptr("high")}, ""},
			{"A3_exec_papel_e_modelo_do_executor", "implementacao", central.MudancaStatus{Status: "exec", Papel: r15Ptr("implementacao"), Modelo: r15Ptr(r15ModGem)}, ""},
			{"A4_rev_rodada_explicita_sem_identidade", "implementacao", central.MudancaStatus{Status: "rev", Rodada: r15Ptr(3)}, ""},
			{"A2_exec_modelo_do_executor_papel_revisao", "revisao", central.MudancaStatus{Status: "exec", Modelo: r15Ptr(r15ModGem)}, ""},
			{"A6_rev_modelo_revisor_incompativel", "implementacao", central.MudancaStatus{Status: "rev", Modelo: r15Ptr(r15ModClaud)}, "divergencia_modelo"},
		}
		for _, tc := range casos {
			t.Run(tc.nome, func(t *testing.T) {
				a := r15NovoAmbiente(t)
				if _, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, central.MudancaStatus{Status: "exec", Papel: r15Ptr(tc.papelUS), Pane: r15Ptr(r15PaneP1), Modelo: r15Ptr(r15ModGem)}); err != nil {
					t.Fatalf("preparo: %v", err)
				}
				res, err := a.st.ReservarCapacidade(ctx, &a.coord, central.PedidoReserva{OndaID: a.ondaID, US: &a.u, Classe: central.ClasseRevisor, Papel: "revisao", ChaveIdempotente: "qa-adm"})
				if err != nil {
					t.Fatalf("reservar: %v", err)
				}
				if _, err := a.st.RegistrarConferenciaDespacho(ctx, &a.coord, res.ID, r15Contrato(a.ondaID, a.u, 2, r15SHA2, r15ModGPTM, "medium"), central.IdentidadeObservada{Harness: "codex", Modelo: r15ModGPTM, Esforco: "medium"}); err != nil {
					t.Fatalf("conferir sem pane: %v", err)
				}
				_, _, err = a.st.AtualizarStatus(ctx, &a.coord, a.u, tc.mudanca)
				var div bool
				if errQ := a.db.QueryRowContext(ctx, `SELECT divergencia FROM despacho_controle WHERE reserva_id = $1`, res.ID).Scan(&div); errQ != nil {
					t.Fatalf("controle: %v", errQ)
				}
				if tc.deveFalha == "" {
					if err != nil || div {
						t.Fatalf("status administrativo deveria passar sem invalidar a conferência: err=%v divergencia=%v", err, div)
					}
					return
				}
				if err == nil || output.AsError(err).Code != tc.deveFalha || !div {
					t.Fatalf("esperava %s com divergência gravada, veio err=%v divergencia=%v", tc.deveFalha, err, div)
				}
			})
		}
	})

	for _, comPane := range []bool{false, true} {
		t.Run(fmt.Sprintf("status_identificado_revisor_substitui_par_pane_%v", comPane), func(t *testing.T) {
			a, res2 := r15PrepararR2(t, comPane, "", "high")
			m := central.MudancaStatus{Status: "rev", Rodada: r15Ptr(2), Papel: r15Ptr("revisao"), ReservaID: &res2.ID, Geracao: &res2.Geracao, Modelo: r15Ptr(r15ModGPTH)}
			if comPane {
				m.Pane = r15Ptr(r15PaneP32)
			}
			got, _, err := a.st.AtualizarStatus(ctx, &a.coord, a.u, m)
			if err != nil {
				t.Fatalf("status identificado: %v", err)
			}
			var esfEsp *string
			if comPane {
				esfEsp = r15Ptr("high")
			}
			if r15Str(got.ModeloRevisor) != r15ModGPTH || r15Str(got.EsforcoRevisor) != r15Str(esfEsp) {
				t.Fatalf("US revisor (%s,%s), esperava (%s,%s): nunca o medium da R1", r15Str(got.ModeloRevisor), r15Str(got.EsforcoRevisor), r15ModGPTH, r15Str(esfEsp))
			}
			if r15Str(got.ModeloExecutor) != r15ModGem {
				t.Fatalf("executor deveria seguir %s, veio %s", r15ModGem, r15Str(got.ModeloExecutor))
			}
		})
	}
}
