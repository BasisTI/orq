package acompanhamento_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// ============================================================================
// Regressões permanentes R6 (S2, B6, B7)
// ============================================================================

// S2 — Na transição de revisão, o parecer canônico completo é obrigatório mesmo
// sem veredito canônico (ex.: "Resultado: aprovada parcialmente" com zeros) e
// mesmo quando uma flag --veredito explícita é informada. Controles positivos
// preservam aprovação válida, devolução válida e relatório de implementação.
func TestRegressaoR6_S2_RevisaoExigeParecerCanonicoMesmoSemVereditoEComFlag(t *testing.T) {
	ctx := context.Background()
	script := scriptValidadorR5(t, "")

	prepararConferida := func(t *testing.T) (*central.Store, central.Coordenador, central.Onda, refs.US, central.Reserva, string, string) {
		t.Helper()
		st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
		pane := "w1:p9"
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, contratoRevisaoR5(onda.ID, u), central.IdentidadeObservada{
			PaneID: pane, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium",
		}); err != nil {
			t.Fatalf("RegistrarConferenciaDespacho: %v", err)
		}
		res, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res.ID, Geracao: res.Geracao, PaneID: &pane})
		if err != nil {
			t.Fatalf("RenovarReserva: %v", err)
		}
		return st, coord, onda, u, res, pr, pane
	}

	casosNegativos := []struct {
		nome        string
		conteudo    func(pr string) string
		vereditoFlg string
	}{
		{
			nome: "aprovada_parcialmente_sem_flag",
			conteudo: func(pr string) string {
				return relatorioRevisaoR5(pr, "Resultado: aprovada parcialmente", "bloqueante=0, serio=0, menor=0")
			},
		},
		{
			nome: "aprovada_parcialmente_com_flag_explicita",
			conteudo: func(pr string) string {
				return relatorioRevisaoR5(pr, "Resultado: aprovada parcialmente", "bloqueante=0, serio=0, menor=0")
			},
			vereditoFlg: "aprovada",
		},
		{
			nome: "sem_veredito_com_flag_explicita",
			conteudo: func(pr string) string {
				return fmt.Sprintf("# Revisão orq/201\nRodada: 1\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", pr, sha40A)
			},
			vereditoFlg: "aprovada",
		},
		{
			nome: "veredito_com_truncado",
			conteudo: func(pr string) string {
				return relatorioRevisaoR5(pr, "Veredito: com\nResultado: aprovada", "bloqueante=0, serio=0, menor=0")
			},
		},
	}

	for _, tc := range casosNegativos {
		t.Run("negativo/"+tc.nome, func(t *testing.T) {
			st, coord, onda, u, res, pr, pane := prepararConferida(t)
			dir := t.TempDir()
			rel := filepath.Join(dir, "relatorio.md")
			if err := os.WriteFile(rel, []byte(tc.conteudo(pr)), 0o600); err != nil {
				t.Fatalf("escrever relatório: %v", err)
			}
			val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}
			prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
			if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
				OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
				RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
			}}); err != nil {
				t.Fatalf("ObservarAlvos: %v", err)
			}
			feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
			for _, ev := range feed.Eventos {
				if ev.Tipo == central.TipoEventoRelatorioEntregue {
					t.Fatalf("S2: parecer inválido não pode gerar relatorio_entregue: %+v", ev)
				}
			}

			ad := despacho.Adaptadores{
				Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
				Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
			}
			tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
				US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "revisao",
				PRURL: pr, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: rel,
				VereditoExplicito:  tc.vereditoFlg,
				ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
				AgenteProdutor: "tg-201_revisor", PaneProdutor: pane,
				ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
			})
			if err == nil {
				t.Fatalf("S2: transição de revisão deveria recusar %s, mas aplicou estado=%s veredito=%s", tc.nome, tr.EstadoFinal, tr.Transicao.Veredito)
			}
			_, us, errLoc := st.LocalizarUS(ctx, &coord, u)
			if errLoc != nil {
				t.Fatalf("LocalizarUS: %v", errLoc)
			}
			if len(us.Revisoes) != 0 {
				t.Fatalf("S2: parecer inválido %s gravou %d revisões: %+v", tc.nome, len(us.Revisoes), us.Revisoes)
			}
			rec, _ := st.ConsultarRecorrencia(ctx, &coord, central.FiltroRecorrencia{US: &u})
			if len(rec.PRsAprovadas) != 0 {
				t.Fatalf("S2: parecer inválido %s gravou %d aprovações de PR: %+v", tc.nome, len(rec.PRsAprovadas), rec.PRsAprovadas)
			}
		})
	}

	t.Run("positivo/aprovacao_valida", func(t *testing.T) {
		st, coord, onda, u, res, pr, pane := prepararConferida(t)
		rel := filepath.Join(t.TempDir(), "relatorio.md")
		if err := os.WriteFile(rel, []byte(relatorioRevisaoR5(pr, "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")), 0o600); err != nil {
			t.Fatalf("escrever relatório: %v", err)
		}
		ad := despacho.Adaptadores{
			Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
			Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
		}
		tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "revisao",
			PRURL: pr, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: rel,
			ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
			AgenteProdutor: "tg-201_revisor", PaneProdutor: pane,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		})
		if err != nil {
			t.Fatalf("S2 controle positivo aprovação falhou: %v", err)
		}
		if tr.EstadoFinal != central.TransicaoAguardandoMergeHumano || tr.Transicao.Veredito != "aprovada" {
			t.Fatalf("S2 controle positivo aprovação divergente: %+v", tr)
		}
		_, us, _ := st.LocalizarUS(ctx, &coord, u)
		rec, _ := st.ConsultarRecorrencia(ctx, &coord, central.FiltroRecorrencia{US: &u})
		if len(us.Revisoes) != 1 || len(rec.PRsAprovadas) != 1 {
			t.Fatalf("S2 controle positivo: esperava 1 revisão e 1 aprovação, veio rev=%d aprov=%d", len(us.Revisoes), len(rec.PRsAprovadas))
		}
	})

	t.Run("positivo/devolucao_valida", func(t *testing.T) {
		st, coord, onda, u, res, pr, pane := prepararConferida(t)
		rel := filepath.Join(t.TempDir(), "relatorio.md")
		if err := os.WriteFile(rel, []byte(relatorioRevisaoR5(pr, "- **Veredito:** com achados", "bloqueante=0, serio=1, menor=0")), 0o600); err != nil {
			t.Fatalf("escrever relatório: %v", err)
		}
		ad := despacho.Adaptadores{
			Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
			Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
		}
		tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "revisao",
			PRURL: pr, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: rel,
			ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
			AgenteProdutor: "tg-201_revisor", PaneProdutor: pane,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		})
		if err != nil {
			t.Fatalf("S2 controle positivo devolução falhou: %v", err)
		}
		if tr.EstadoFinal != central.TransicaoAguardandoSucessor || tr.Transicao.Veredito != "devolvida" {
			t.Fatalf("S2 controle positivo devolução divergente: %+v", tr)
		}
		_, us, _ := st.LocalizarUS(ctx, &coord, u)
		rec, _ := st.ConsultarRecorrencia(ctx, &coord, central.FiltroRecorrencia{US: &u})
		if len(us.Revisoes) != 1 || us.Revisoes[0].Resultado != "devolvida" || len(rec.PRsAprovadas) != 0 {
			t.Fatalf("S2 controle positivo devolução: rev=%+v aprov=%d", us.Revisoes, len(rec.PRsAprovadas))
		}
	})

	t.Run("positivo/implementacao_sem_veredito_revisao", func(t *testing.T) {
		st, coord, onda := novaStoreComOnda(t, "orq/201")
		u := refs.US{Projeto: "orq", Ref: 201}
		pr := "https://github.com/BasisTI/orq/pull/801"
		if _, _, err := st.AdicionarMR(ctx, &coord, u, pr); err != nil {
			t.Fatalf("AdicionarMR: %v", err)
		}
		if err := st.GravarMR(ctx, pr, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil); err != nil {
			t.Fatalf("GravarMR: %v", err)
		}
		resImpl, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
			Dono: coord.Nome, ChaveIdempotente: "r6-impl", TTLMS: 900000,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade impl: %v", err)
		}
		rel := filepath.Join(t.TempDir(), "relatorio-impl.md")
		body := fmt.Sprintf("# Impl orq/201\nRodada: 1\n- Resultado: entregue\n| orq | %s | %s |\n", pr, sha40A)
		if err := os.WriteFile(rel, []byte(body), 0o600); err != nil {
			t.Fatalf("escrever relatório impl: %v", err)
		}
		ad := despacho.Adaptadores{
			Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
			Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
		}
		tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "implementacao",
			PRURL: pr, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: rel,
			ReservaProdutoraID: &resImpl.ID, ReservaProdutoraGeracao: &resImpl.Geracao,
			AgenteProdutor: "tg-201_executor", PaneProdutor: "w1:p8",
			ModeloProdutor: "gemini-4-neon-medium", EsforcoProdutor: "medium", FamiliaProdutor: "gemini",
			ModoAutonomo: false,
		})
		if err != nil {
			t.Fatalf("S2 controle positivo implementação falhou: %v", err)
		}
		if tr.EstadoFinal != central.TransicaoAguardandoSucessor || tr.Transicao.Veredito != "entregue" {
			t.Fatalf("S2 controle positivo implementação divergente: %+v", tr)
		}
	})
}

// B6 — Sem despacho_execucao, versão omitida (0) e versão 1 na mesma reserva/geração
// devem ter a mesma identidade (ou recusa), impedindo segunda recomendação vigente
// executar_transicao e preservando replays idempotentes.
func TestRegressaoR6_B6_VersaoOmitidaEUmMesmaIdentidadeSemDespacho(t *testing.T) {
	ctx := context.Background()
	script := scriptValidadorR5(t, "")
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}

	for _, tc := range []struct {
		nome     string
		versao1  int
		versao2  int
		versaoRe int
	}{
		{nome: "v1_depois_omissa", versao1: 1, versao2: 0, versaoRe: 0},
		{nome: "omissa_depois_v1", versao1: 0, versao2: 1, versaoRe: 1},
	} {
		t.Run(tc.nome, func(t *testing.T) {
			st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
			dir := t.TempDir()
			rel := filepath.Join(dir, "relatorio.md")
			devTxt := relatorioRevisaoR5(pr, "- **Veredito:** com achados\n- Resultado: devolvida", "bloqueante=0, serio=1, menor=0")
			aprovTxt := relatorioRevisaoR5(pr, "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")

			prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
			observar := func(txt string, versao int) {
				t.Helper()
				if err := os.WriteFile(rel, []byte(txt), 0o600); err != nil {
					t.Fatalf("escrever relatório: %v", err)
				}
				_, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
					OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
					ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
					RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: versao,
				}})
				if err != nil {
					t.Fatalf("ObservarAlvos (v=%d): %v", versao, err)
				}
			}

			// 1. Primeira entrega: devolução.
			observar(devTxt, tc.versao1)
			// 2. Reapresentação divergente (aprovação) alternando versão 1 <-> omitida (0), duas vezes.
			observar(aprovTxt, tc.versao2)
			observar(aprovTxt, tc.versao2)

			feed, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
			if err != nil {
				t.Fatalf("ConsultarAcompanhamento: %v", err)
			}
			entregues, invalidos := 0, 0
			for _, ev := range feed.Eventos {
				switch ev.Tipo {
				case central.TipoEventoRelatorioEntregue:
					if !ev.Obsoleto {
						entregues++
					}
					if ev.Evidencia["relatorio_veredito"] != "devolvida" {
						t.Fatalf("B6: entrega vigente deveria permanecer devolvida, veio %+v", ev)
					}
				case central.TipoEventoRelatorioInvalido:
					if ev.Evidencia["motivo_codigo"] == central.MotivoResultadoDivergenteTentativa {
						invalidos++
						if ev.AcaoPossivel != central.AcaoInspecionarRelatorioInv {
							t.Fatalf("B6: ação do inválido deveria ser inspecionar, veio %+v", ev)
						}
					}
				}
			}
			if entregues != 1 {
				t.Fatalf("B6 (%s): esperava exatamente 1 relatorio_entregue vigente, veio %d (eventos=%+v)", tc.nome, entregues, feed.Eventos)
			}
			if invalidos != 1 {
				t.Fatalf("B6 (%s): esperava 1 relatorio_invalido por divergência na tentativa, veio %d (eventos=%+v)", tc.nome, invalidos, feed.Eventos)
			}

			// 3. Replay idêntico dos bytes originais na outra grafia de versão (0 <-> 1) não cria novo evento.
			antes := len(feed.Eventos)
			observar(devTxt, tc.versaoRe)
			feed2, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
			if len(feed2.Eventos) != antes {
				t.Fatalf("B6 (%s): replay idêntico entre versão 0 e 1 não pode criar evento novo: antes=%d depois=%d", tc.nome, antes, len(feed2.Eventos))
			}
		})
	}
}

// B7 — Auditor de diário deve recusar omissão de comandos específicos (ex.: `agent prompt`
// do Herdr para 201) mesmo quando há outras chamadas suficientes do mesmo serviço/US.
func TestRegressaoR6_B7_DiarioRecusaOmissaoDePromptMesmoComOutrasChamadasHerdr(t *testing.T) {
	dir := t.TempDir()
	var linhas []string
	for _, us := range []string{"201", "202", "203"} {
		// 10 chamadas de agent get/start por US, mas apenas 202 e 203 recebem agent prompt.
		for i := 0; i < 8; i++ {
			linhas = append(linhas, fmt.Sprintf(`{"servico":"herdr","cmd":"agent get tg-%s_executor","exit":0}`, us))
		}
		linhas = append(linhas, fmt.Sprintf(`{"servico":"herdr","cmd":"agent start tg-%s_executor --pane w1:p1","exit":0}`, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"herdr","cmd":"agent start tg-%s_revisor --pane w1:p2","exit":0}`, us))
		if us != "201" {
			linhas = append(linhas, fmt.Sprintf(`{"servico":"herdr","cmd":"agent prompt tg-%s_executor Implemente orq/%s","exit":0}`, us, us))
			linhas = append(linhas, fmt.Sprintf(`{"servico":"herdr","cmd":"agent prompt tg-%s_revisor Revise orq/%s","exit":0}`, us, us))
		}
		linhas = append(linhas, fmt.Sprintf(`{"servico":"forja","cmd":"pr view https://github.com/BasisTI/orq/pull/%s","exit":0}`, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"git","cmd":"worktree add -b TG-%s /tmp/wt-%s main","exit":0}`, us, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"seletor","cmd":"--papel implementacao --us orq/%s","exit":0}`, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"seletor","cmd":"--papel revisao --us orq/%s","exit":0}`, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"validador","cmd":"--arquivo /tmp/wt-%s/implementacao/r1/relatorio.md --pr https://github.com/BasisTI/orq/pull/%s","exit":0}`, us, us))
		linhas = append(linhas, fmt.Sprintf(`{"servico":"validador","cmd":"--arquivo /tmp/wt-%s/revisao/r1/relatorio.md --pr https://github.com/BasisTI/orq/pull/%s","exit":0}`, us, us))
	}
	caminho := filepath.Join(dir, "diario-omitir-prompt.jsonl")
	if err := os.WriteFile(caminho, []byte(strings.Join(linhas, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("escrever diário: %v", err)
	}
	minimos := map[string]int{"herdr": 4, "forja": 1, "git": 1, "seletor": 2, "validador": 2}
	if _, err := auditarDiarioT14(caminho, minimos, []string{"201", "202", "203"}, regrasOperacaoT14()...); err == nil {
		t.Fatalf("B7: auditor de diário deveria recusar omissão de 'agent prompt' para 201 mesmo com 10 chamadas herdr")
	}

	// Controle positivo: incluindo os dois prompts de 201, o auditor aceita.
	linhas = append(linhas,
		`{"servico":"herdr","cmd":"agent prompt tg-201_executor Implemente orq/201","exit":0}`,
		`{"servico":"herdr","cmd":"agent prompt tg-201_revisor Revise orq/201","exit":0}`,
	)
	caminhoOK := filepath.Join(dir, "diario-completo.jsonl")
	if err := os.WriteFile(caminhoOK, []byte(strings.Join(linhas, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("escrever diário completo: %v", err)
	}
	if _, err := auditarDiarioT14(caminhoOK, minimos, []string{"201", "202", "203"}, regrasOperacaoT14()...); err != nil {
		t.Fatalf("B7 controle positivo diário completo falhou: %v", err)
	}
}

// B7 — Auditor de eventos recebidos pela CLI recusa troca de EventoUID, perda e duplicação,
// e aceita apenas o conjunto exato produzido e confirmado.
func TestRegressaoR6_B7_EventosRecebidosRecusaTrocaUIDPerdaEDuplicacao(t *testing.T) {
	pr := func(n int) string { return fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", n) }
	esperados := []eventoEsperadoT14{
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/201"},
		{Tipo: central.TipoEventoRelatorioEntregue, US: "orq/201", Veredito: "aprovada", PR: pr(201), SHA: sha40A},
		{Tipo: central.TipoEventoDependenciaSatisfeita, US: "orq/203"},
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/202"},
		{Tipo: central.TipoEventoRelatorioEntregue, US: "orq/202", Veredito: "aprovada", PR: pr(202), SHA: sha40A},
		{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/203"},
		{Tipo: central.TipoEventoRelatorioEntregue, US: "orq/203", Veredito: "aprovada", PR: pr(203), SHA: sha40A},
	}
	produzidos := make([]central.EventoAcompanhamento, 0, len(esperados))
	for i, e := range esperados {
		ev := central.EventoAcompanhamento{
			Seq:       int64(i + 1),
			EventoUID: fmt.Sprintf("ev-real-%d", i+1),
			Tipo:      e.Tipo,
			US:        e.US,
			Evidencia: map[string]any{},
		}
		if e.Veredito != "" {
			ev.Evidencia["relatorio_veredito"] = e.Veredito
			ev.Evidencia["pr_url"] = e.PR
			ev.Evidencia["sha_alvo"] = e.SHA
		}
		produzidos = append(produzidos, ev)
	}

	// Controle positivo: 7/7 idênticos, cursor=7.
	recebidosOK := append([]central.EventoAcompanhamento(nil), produzidos...)
	if err := auditarEventosRecebidosT14(esperados, produzidos, recebidosOK, 7); err != nil {
		t.Fatalf("B7 controle positivo eventos recebidos falhou: %v", err)
	}

	// Controle negativo 1 (uid.log): substitui os 7 EventoUID por um único ID divergente.
	trocados := make([]central.EventoAcompanhamento, len(produzidos))
	copy(trocados, produzidos)
	for i := range trocados {
		trocados[i].EventoUID = "ev-divergente-unico"
	}
	if err := auditarEventosRecebidosT14(esperados, produzidos, trocados, 7); err == nil {
		t.Fatalf("B7: auditor deveria recusar substituição dos 7 EventoUID por ID divergente")
	}

	// Controle negativo 2: troca apenas 1 EventoUID por ID inexistente (sem duplicação).
	umTrocado := make([]central.EventoAcompanhamento, len(produzidos))
	copy(umTrocado, produzidos)
	umTrocado[3].EventoUID = "ev-inexistente-999"
	if err := auditarEventosRecebidosT14(esperados, produzidos, umTrocado, 7); err == nil {
		t.Fatalf("B7: auditor deveria recusar 1 EventoUID divergente")
	}

	// Controle negativo 3: perda (apenas 6 dos 7 eventos recebidos na CLI).
	perda := append([]central.EventoAcompanhamento(nil), produzidos[:6]...)
	if err := auditarEventosRecebidosT14(esperados, produzidos, perda, 7); err == nil {
		t.Fatalf("B7: auditor deveria recusar perda de evento na saída da CLI")
	}

	// Controle negativo 4: duplicação (8 eventos recebidos com 1 EventoUID repetido).
	duplicado := append(append([]central.EventoAcompanhamento(nil), produzidos...), produzidos[0])
	if err := auditarEventosRecebidosT14(esperados, produzidos, duplicado, 7); err == nil {
		t.Fatalf("B7: auditor deveria recusar duplicação de EventoUID na saída da CLI")
	}
}

// B7 — Fluxo de referência (v15 ou binário atual) deriva ações do parecer validado e da
// identidade conferida do contrato: `refdevolve` grava devolução sem aprovar PR nem concluir,
// `refcom` recusa sem gravar revisão nem aprovação, e o controle positivo aprova e conclui.
func TestRegressaoR6_B7_ReferenciaDerivaDoParecerRefDevolveERefCom(t *testing.T) {
	binRef := strings.TrimSpace(os.Getenv("ORQ_TEST_BIN_V15"))
	if binRef == "" {
		binRef = filepath.Join(t.TempDir(), "orq-bin")
		if out, err := exec.Command("go", "build", "-o", binRef, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
			t.Fatalf("go build ./cmd/orq: %v (%s)", err, string(out))
		}
	}

	rodarCaso := func(t *testing.T, nome, conteudoRel string, esperaErr, esperaAprovado bool, esperaStatus, esperaRevRes string, esperaQtdRev, esperaQtdAprov int) {
		t.Helper()
		t.Run(nome, func(t *testing.T) {
			banco := pgteste.Novo(t)
			prov := oidcfalso.Novo(t)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			addr := ln.Addr().String()
			_ = ln.Close()
			baseURL := "http://" + addr
			srvCmd := exec.Command(binRef, "servidor", "--escuta", addr)
			srvCmd.Env = envServidorIsolado(banco, prov.Emissor(), oidcfalso.ClientID, oidcfalso.Segredo, baseURL, t.TempDir(), t.TempDir())
			if err := srvCmd.Start(); err != nil {
				t.Fatalf("servidor: %v", err)
			}
			t.Cleanup(func() {
				_ = srvCmd.Process.Kill()
				_ = srvCmd.Wait()
			})
			esperarSaudeHTTP(t, baseURL+"/api/v1/saude", 20*time.Second)
			tok := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
			env := comEnv(envIsoladoMinimo(baseURL, tok, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()), "ORQ_COORD", "coord-r6")

			rodarDireto := func(args ...string) []byte {
				t.Helper()
				c := exec.Command(binRef, args...)
				c.Env = env
				out, err := c.CombinedOutput()
				if err != nil {
					t.Fatalf("cmd %v: %v (%s)", args, err, trechoLog(out))
				}
				return out
			}

			u := refs.US{Projeto: "orq", Ref: 201}
			pr := "https://github.com/BasisTI/orq/pull/201"
			rodarDireto("coord", "registrar", "coord-r6", "--projeto", "orq", "--pane", "w1:p1", "--modelo", "gemini-4-neon-medium")
			outO := rodarDireto("--output", "json", "onda", "criar", "r6ref", "--nome", "r6ref",
				"--us", u.Chave(), "--projeto", "orq", "--ate", "mr-pronta", "--ordem", "livre", "--coord", "coord-r6")
			var oParsed struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(outO, &oParsed); err != nil || oParsed.ID <= 0 {
				t.Fatalf("onda criar: %v (%s)", err, trechoLog(outO))
			}
			rodarDireto("mr", "add", u.Chave(), pr, "--coord", "coord-r6")

			ferr := criarFerramentasT14(t)
			cli := &executorCLIReal{bin: binRef, env: env, sessaoID: "sess-r6-" + nome}
			dir := t.TempDir()
			contractRev := filepath.Join(dir, "contrato-rev.json")
			ferr.gerarContrato(t, "revisao", u.Chave(), fmt.Sprint(oParsed.ID), sha40A, contractRev)
			outRes := cli.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "criar", fmt.Sprint(oParsed.ID),
				"--us", u.Chave(), "--classe", "revisor", "--papel", "revisao", "--ate", "mr-pronta",
				"--chave", "r6-rev-201", "--ttl", "30m")
			var res central.Reserva
			if err := json.Unmarshal(outRes, &res); err != nil || res.ID <= 0 {
				t.Fatalf("reserva criar: %v (%s)", err, trechoLog(outRes))
			}
			paneRev := "w1:p921"
			cli.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "validar", "--contrato", contractRev,
				"--reserva", fmt.Sprint(res.ID), "--onda", fmt.Sprint(oParsed.ID), "--projeto", "orq",
				"--us", u.Chave(), "--papel", "revisao", "--rodada", "1", "--sha", sha40A, "--ate", "mr-pronta")
			cli.rodarOK(t, "revisao", u.Chave(), "--output", "json", "reserva", "renovar", fmt.Sprint(res.ID),
				"--geracao", fmt.Sprint(res.Geracao), "--dono", "coord-r6", "--pane", paneRev, "--ttl", "30m")
			cli.rodarOK(t, "revisao", u.Chave(), "--output", "json", "despacho", "conferir", "--contrato", contractRev,
				"--reserva", fmt.Sprint(res.ID), "--pane", paneRev, "--harness", "codex",
				"--modelo", "gpt-6.3-astra", "--esforco", "medium", "--familia", "gpt")

			relRev := filepath.Join(dir, "relatorio.md")
			if err := os.WriteFile(relRev, []byte(conteudoRel), 0o600); err != nil {
				t.Fatalf("escrever relRev: %v", err)
			}
			_, aprovado, err := aplicarRevisaoRefT14(t, cli, ferr.envFerramenta(), ferr, u, pr, sha40A, relRev, contractRev, res, paneRev)
			if esperaErr && err == nil {
				t.Fatalf("B7 (%s): esperava erro sem crédito, mas retornou nil (aprovado=%v)", nome, aprovado)
			}
			if !esperaErr && err != nil {
				t.Fatalf("B7 (%s): erro inesperado: %v", nome, err)
			}
			if aprovado != esperaAprovado {
				t.Fatalf("B7 (%s): aprovado=%v, esperado=%v", nome, aprovado, esperaAprovado)
			}

			// Confere estado real gravado no servidor.
			var oFinal central.Onda
			if err := json.Unmarshal(rodarDireto("--output", "json", "onda", "ver", fmt.Sprint(oParsed.ID)), &oFinal); err != nil {
				t.Fatalf("onda ver: %v", err)
			}
			var recFinal central.RelatorioRecorrencia
			if err := json.Unmarshal(rodarDireto("--output", "json", "us", "recorrencia", "--onda", fmt.Sprint(oParsed.ID)), &recFinal); err != nil {
				t.Fatalf("us recorrencia: %v", err)
			}
			if len(oFinal.US) != 1 {
				t.Fatalf("esperava 1 US na onda, veio %d", len(oFinal.US))
			}
			usFinal := oFinal.US[0]
			if esperaStatus != "" && usFinal.Status != esperaStatus {
				t.Fatalf("B7 (%s): status=%q, esperado=%q", nome, usFinal.Status, esperaStatus)
			}
			if esperaStatus == "" && usFinal.Status == "done" {
				t.Fatalf("B7 (%s): US não podia chegar a done", nome)
			}
			if len(usFinal.Revisoes) != esperaQtdRev {
				t.Fatalf("B7 (%s): revisoes=%d, esperado=%d (%+v)", nome, len(usFinal.Revisoes), esperaQtdRev, usFinal.Revisoes)
			}
			if esperaQtdRev > 0 && usFinal.Revisoes[0].Resultado != esperaRevRes {
				t.Fatalf("B7 (%s): resultado revisão=%q, esperado=%q", nome, usFinal.Revisoes[0].Resultado, esperaRevRes)
			}
			if len(recFinal.PRsAprovadas) != esperaQtdAprov {
				t.Fatalf("B7 (%s): PRsAprovadas=%d, esperado=%d (%+v)", nome, len(recFinal.PRsAprovadas), esperaQtdAprov, recFinal.PRsAprovadas)
			}
		})
	}

	pr := "https://github.com/BasisTI/orq/pull/201"
	rodarCaso(t, "refdevolve",
		fmt.Sprintf("# Revisão orq/201\nRodada: 1\n- Veredito: com achados\n- Achados: bloqueante=0, serio=1, menor=0\n| orq | %s | %s |\n", pr, sha40A),
		false, false, "", "devolvida", 1, 0)
	rodarCaso(t, "refcom",
		fmt.Sprintf("# Revisão orq/201\nRodada: 1\n- Veredito: com\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", pr, sha40A),
		true, false, "", "", 0, 0)
	rodarCaso(t, "positivo_aprovada",
		fmt.Sprintf("# Revisão orq/201\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", pr, sha40A),
		false, true, "done", "aprovada", 1, 1)
}
