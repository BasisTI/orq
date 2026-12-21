package central

import (
	"context"
	"fmt"
	"testing"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func prepararAmbienteRetomada(t *testing.T, ref int) (*Store, context.Context, Coordenador, Onda, refs.US) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	coord, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-158", Pane: "wA:p1", Workspace: "wA"})
	if err != nil {
		t.Fatal(err)
	}
	us := refs.US{Projeto: "orq", Ref: ref}
	onda, err := s.CriarOnda(ctx, coord, NovaOnda{Titulo: "Onda 457", Nome: "onda-457", Ate: "mr-pronta", US: []refs.US{us}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &coord, us, MudancaStatus{Status: "exec", Pane: strPtr("wA:p9"), Papel: strPtr("implementacao"), Rodada: intPtr(1)}); err != nil {
		t.Fatal(err)
	}
	return s, ctx, coord, onda, us
}

// TestC1C6Lotes146E147TecnicosSemPerguntaHumana reproduz com dados sintéticos os grupos da #146
// (9 e 5 classes técnicas na mesma US) e o grupo da #147 (6 classes técnicas em outra US/PR),
// com A/B/A/B/A, variantes, troca de modelo, zero perguntas humanas e 1 redesenho conjunto.
func TestC1C6Lotes146E147TecnicosSemPerguntaHumana(t *testing.T) {
	s, ctx, coord, onda, _ := prepararAmbienteRetomada(t, 146)
	us146 := refs.US{Projeto: "orq", Ref: 146}
	pr146 := "https://github.com/BasisTI/orq/pull/85"

	// Adiciona US 147 na mesma onda para reproduzir o grupo de 6 na PR orq#86.
	if _, err := s.AdicionarUS(ctx, &coord, onda.ID, NovaAdicao{US: []refs.US{{Projeto: "orq", Ref: 147}}}); err != nil {
		t.Fatal(err)
	}
	us147 := refs.US{Projeto: "orq", Ref: 147}
	pr147 := "https://github.com/BasisTI/orq/pull/86"

	// Grupo 1 da #146: 9 classes técnicas intercaladas (A/B/A/B/A) com troca de modelo.
	classes9 := make([]string, 9)
	for i := range 9 {
		classes9[i] = fmt.Sprintf("tec_146_g1_%d", i+1)
	}
	modelos := []string{"gemini-4-neon-medium", "gpt-6.3-astra", "claude-opus-5-5"}
	for r := 1; r <= 3; r++ {
		for _, cl := range classes9 {
			res, err := s.RegistrarAchadoRevisao(ctx, &coord, us146, NovoAchadoRevisao{
				Rodada:      r,
				PRURL:       pr146,
				ClasseCausa: cl,
				Severidade:  "bloqueante",
				Variante:    fmt.Sprintf("var-%s-r%d", cl, r),
				Modelo:      strPtr(modelos[r-1]),
				Natureza:    NaturezaRecorrenciaTecnica,
			})
			if err != nil {
				t.Fatalf("r=%d cl=%s: %v", r, cl, err)
			}
			switch r {
			case 1:
				if res.Avaliacao.Acao != AcaoClasseCorrigirCaso {
					t.Fatalf("r1 esperava corrigir_caso, veio %s", res.Avaliacao.Acao)
				}
			case 2:
				if res.Avaliacao.Acao != AcaoClasseCorrigirComMatriz || !res.Avaliacao.ExigeMatriz {
					t.Fatalf("r2 esperava matriz, veio %+v", res.Avaliacao)
				}
			case 3:
				if res.Avaliacao.Acao != AcaoClasseRedesenharTecnico || !res.Avaliacao.ExigeRedesenho || res.Avaliacao.ExigeDecisao {
					t.Fatalf("r3 técnica esperava redesenhar_tecnico sem decisao humana, veio %+v", res.Avaliacao)
				}
				if res.Avaliacao.DecisaoUnica == nil || res.Avaliacao.DecisaoUnica.Natureza != NaturezaRecorrenciaTecnica {
					t.Fatalf("episódio técnico não criado: %+v", res.Avaliacao.DecisaoUnica)
				}
			}
		}
	}

	// Grupo 2 da #146: mais 5 classes técnicas em rodadas posteriores (r4..r6), conservando as 9 anteriores.
	classes5 := make([]string, 5)
	for i := range 5 {
		classes5[i] = fmt.Sprintf("tec_146_g2_%d", i+1)
	}
	for r := 4; r <= 6; r++ {
		for _, cl := range classes5 {
			res, err := s.RegistrarAchadoRevisao(ctx, &coord, us146, NovoAchadoRevisao{
				Rodada:      r,
				PRURL:       pr146,
				ClasseCausa: cl,
				Severidade:  "serio",
				Variante:    fmt.Sprintf("var-%s-r%d", cl, r),
				Natureza:    NaturezaRecorrenciaTecnica,
			})
			if err != nil {
				t.Fatalf("g2 r=%d cl=%s: %v", r, cl, err)
			}
			if r == 6 && res.Avaliacao.Acao != AcaoClasseRedesenharTecnico {
				t.Fatalf("g2 r6 esperava redesenhar_tecnico, veio %s", res.Avaliacao.Acao)
			}
		}
	}

	// Grupo da #147: 6 classes técnicas na PR orq#86.
	classes6 := make([]string, 6)
	for i := range 6 {
		classes6[i] = fmt.Sprintf("tec_147_%d", i+1)
	}
	for r := 1; r <= 3; r++ {
		for _, cl := range classes6 {
			res, err := s.RegistrarAchadoRevisao(ctx, &coord, us147, NovoAchadoRevisao{
				Rodada:      r,
				PRURL:       pr147,
				ClasseCausa: cl,
				Severidade:  "bloqueante",
				Variante:    fmt.Sprintf("var-%s-r%d", cl, r),
				Natureza:    NaturezaRecorrenciaTecnica,
			})
			if err != nil {
				t.Fatalf("147 r=%d cl=%s: %v", r, cl, err)
			}
			if r == 3 && res.Avaliacao.Acao != AcaoClasseRedesenharTecnico {
				t.Fatalf("147 r3 esperava redesenhar_tecnico, veio %s", res.Avaliacao.Acao)
			}
		}
	}

	// ZERO pendências humanas abertas em toda a onda (antes: 9+5+6 = 20 pendências humanas!).
	pends, err := s.ListarPendencias(ctx, FiltroPendencias{Abertas: true, OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(pends) != 0 {
		t.Fatalf("esperava ZERO pendências humanas para grupos puramente técnicos, houve %d", len(pends))
	}

	// Histórico preservado: 14 classes na #146 e 6 classes na #147.
	rel146, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us146})
	if err != nil || len(rel146.Avaliacoes) != 14 {
		t.Fatalf("esperava 14 classes preservadas na #146, veio %d (%v)", len(rel146.Avaliacoes), err)
	}
	rel147, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us147})
	if err != nil || len(rel147.Avaliacoes) != 6 {
		t.Fatalf("esperava 6 classes preservadas na #147, veio %d (%v)", len(rel147.Avaliacoes), err)
	}

	// Redesenho técnico conjunto recusa campo obrigatório vazio e família conflitante.
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us147, RedesenhoTecnico{
		Rodada: 3, PRURL: pr147, Classes: classes6, Causa: "raiz",
	}); err == nil {
		t.Fatal("redesenho sem os 7 campos obrigatórios deveria falhar")
	}
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us147, RedesenhoTecnico{
		Rodada: 3, PRURL: pr147, Classes: classes6,
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gemini-4-pro", RevisorFamilia: "gemini",
	}); err == nil || output.AsError(err).Code != "familia_conflitante" {
		t.Fatalf("esperava familia_conflitante, veio %v", err)
	}

	// Registra 1 único redesenho conjunto válido para as 6 classes da #147 (e testa replay idempotente).
	redReq := RedesenhoTecnico{
		Rodada: 3, PRURL: pr147, Classes: classes6, LoteID: "red-147-r3",
		Causa: "regras divergentes por caminho", RegraComportamento: "fonte única na Store",
		MudancaProposta: "unificar transação", Evidencias: "r1..r3",
		ControlesValidos: "caso feliz + lote", ControlesInvalidos: "escopo alheio", Regressoes: "r1..r3",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}
	resRed1, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us147, redReq)
	if err != nil || resRed1.Replay || len(resRed1.Episodios) != 6 {
		t.Fatalf("redesenho válido falhou: %+v %v", resRed1, err)
	}
	resRed2, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us147, redReq)
	if err != nil || !resRed2.Replay {
		t.Fatalf("replay do redesenho deveria devolver Replay=true: %+v %v", resRed2, err)
	}

	// Métricas não contabilizam redesenho técnico como decisão humana.
	met, err := s.ConsultarMetricas(ctx, &coord, FiltroMetricas{OndaID: onda.ID})
	if err != nil {
		t.Fatal(err)
	}
	if met.Resumo.Qualidade.DecisoesDesenho != 0 {
		t.Fatalf("redesenho técnico não pode contar como DecisoesDesenho humana: %d", met.Resumo.Qualidade.DecisoesDesenho)
	}
}

// TestC2C6PersistenciaEscaladaImpedimentoEGuardasRetomada verifica:
// R3 redesenho -> mesma rodada/replay não avança -> R4 análise pendente (guardas de retomada bloqueiam) ->
// intervenção única com família distinta -> mesma R4 não gera impedimento -> R5 impedimento estável.
func TestC2C6PersistenciaEscaladaImpedimentoEGuardasRetomada(t *testing.T) {
	s, ctx, coord, _, us := prepararAmbienteRetomada(t, 158)
	pr := "https://github.com/BasisTI/orq/pull/99"

	// R1..R3 técnica -> redesenho_tecnico.
	for r := 1; r <= 3; r++ {
		_, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "corrida_lock", Severidade: "bloqueante",
			Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaTecnica,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Guarda de retomada bloqueia enquanto redesenho_tecnico não foi registrado.
	retBloq, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
		Chave: "ret-c2-r3", Rodada: 3, Motivo: "ocioso", PaneID: strPtr("wA:p9"),
	})
	if err != nil || retBloq.Autorizada || retBloq.Impedimento != "redesenho_ou_analise_pendente" {
		t.Fatalf("esperava bloqueio redesenho_ou_analise_pendente, veio %+v (%v)", retBloq, err)
	}

	// Registra redesenho em R3 (com identidade completa do par autorizado — B6).
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: pr, Classes: []string{"corrida_lock"}, LoteID: "red-c2-r3",
		Causa: "trava parcial", RegraComportamento: "trava única", MudancaProposta: "advisory lock",
		Evidencias: "r1..r3", ControlesValidos: "ok", ControlesInvalidos: "concorrência", Regressoes: "r1..r3",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); err != nil {
		t.Fatal(err)
	}

	// Nova variante na MESMA R3 não avança para analise_pendente!
	mesmaR3, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 3, PRURL: pr, ClasseCausa: "corrida_lock", Severidade: "serio",
		Variante: "v3-extra", Natureza: NaturezaRecorrenciaTecnica,
	})
	if err != nil {
		t.Fatal(err)
	}
	if mesmaR3.Avaliacao.Estagio != EstagioRedesenhoRegistrado {
		t.Fatalf("variante na mesma R3 não deveria avançar estágio, veio %s", mesmaR3.Avaliacao.Estagio)
	}

	// Persistência em R4 (rodada posterior ao redesenho) -> analise_pendente (escalar_tecnico).
	r4, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 4, PRURL: pr, ClasseCausa: "corrida_lock", Severidade: "bloqueante",
		Variante: "v4-persiste", Natureza: NaturezaRecorrenciaTecnica,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r4.Avaliacao.Acao != AcaoClasseEscalarTecnico || r4.Avaliacao.Estagio != EstagioAnalisePendente {
		t.Fatalf("R4 deveria exigir escalar_tecnico/analise_pendente, veio %+v", r4.Avaliacao)
	}

	// Recusa análise sem resultado comprovado e recusa conflito com família do delta.
	if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
		Rodada: 4, PRURL: pr, Classes: []string{"corrida_lock"}, Modo: EstagioAnaliseIndependente,
		Responsavel: "coordenador", ProximaAcao: "revisar",
	}); err == nil {
		t.Fatal("analise_independente sem resultado deveria falhar")
	}
	if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
		Rodada: 4, PRURL: pr, Classes: []string{"corrida_lock"}, Modo: EstagioTrocaExecutor,
		NovoExecutorModelo: "claude-opus-5-5", NovoExecutorFamilia: "claude",
		RevisorFamilia: "gemini", FamiliasDelta: []string{"gemini", "claude"},
		Responsavel: "coordenador", ProximaAcao: "trocar executor",
	}); err == nil || output.AsError(err).Code != "familia_conflitante" {
		t.Fatalf("conflito com família do delta deveria retornar familia_conflitante, veio %v", err)
	}

	// Registra 1 intervenção válida (análise independente comprovada com família distinta).
	escRes, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
		Rodada: 4, PRURL: pr, Classes: []string{"corrida_lock"}, Modo: EstagioAnaliseIndependente,
		ResultadoAnalise: "identificado race em leitura fora da transação",
		RevisorFamilia:   "gpt", FamiliasDelta: []string{"gemini"},
		Responsavel: "coordenador", ProximaAcao: "aplicar correção única em R4",
	})
	if err != nil || len(escRes) != 1 || escRes[0].TentativasPosRedesenho != 1 {
		t.Fatalf("escalada técnica falhou: %+v %v", escRes, err)
	}

	// Nova variante na MESMA R4 NÃO avança para impedimento!
	r4Extra, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 4, PRURL: pr, ClasseCausa: "corrida_lock", Severidade: "menor",
		Variante: "v4-extra", Natureza: NaturezaRecorrenciaTecnica,
	})
	if err != nil || r4Extra.Avaliacao.Estagio != EstagioAnaliseIndependente {
		t.Fatalf("variante na mesma R4 não deveria virar impedido, veio %+v (%v)", r4Extra.Avaliacao, err)
	}

	// Persistência em R5 -> impedimento estável/terminal.
	r5, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 5, PRURL: pr, ClasseCausa: "corrida_lock", Severidade: "bloqueante",
		Variante: "v5-persiste", Natureza: NaturezaRecorrenciaTecnica,
	})
	if err != nil || r5.Avaliacao.Acao != AcaoClasseBloquearImpedimento || r5.Avaliacao.Estagio != EstagioImpedido {
		t.Fatalf("R5 deveria virar bloquear_impedimento/impedido, veio %+v (%v)", r5.Avaliacao, err)
	}
	if r5.Avaliacao.DecisaoUnica.Impedimento == nil || r5.Avaliacao.DecisaoUnica.Responsavel == nil || r5.Avaliacao.DecisaoUnica.ProximaAcao == nil {
		t.Fatalf("impedimento deve registrar motivo, responsável e próxima ação: %+v", r5.Avaliacao.DecisaoUnica)
	}

	// Guarda de retomada bloqueia com impedimento_tecnico_recorrencia.
	retImp, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
		Chave: "ret-c2-r5", Rodada: 5, Motivo: "ocioso", PaneID: strPtr("wA:p9"),
	})
	if err != nil || retImp.Autorizada || retImp.Impedimento != "impedimento_tecnico_recorrencia" {
		t.Fatalf("esperava impedimento_tecnico_recorrencia, veio %+v (%v)", retImp, err)
	}
}

// TestC3C6RodadaMistaLoteConsolidadoRespostasPorItemEIsolamento reproduz 4 técnicas + 3 humanas,
// fechamento único, resposta parcial por item, proteção contra resposta cruzada, edição obsoleta,
// divergência pós-consumo e recusa de escrita parcial em lote inválido.
func TestC3C6RodadaMistaLoteConsolidadoRespostasPorItemEIsolamento(t *testing.T) {
	s, ctx, coord, _, us := prepararAmbienteRetomada(t, 159)
	pr := "https://github.com/BasisTI/orq/pull/159"

	// 4 técnicas (3 rodadas) -> 0 pendências humanas.
	for r := 1; r <= 3; r++ {
		for i := 1; i <= 4; i++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: fmt.Sprintf("tec_%d", i), Severidade: "bloqueante",
				Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 3 humanas (escolha real de escopo/risco/negócio já na rodada 3).
	escs := make([]string, 3)
	classesH := []string{"escopo_a", "risco_b", "negocio_c"}
	for i, cl := range classesH {
		res, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 3, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante",
			Variante: "escolha-humana", Natureza: NaturezaRecorrenciaHumana,
			Justificativa: strPtr("escolha real de produto"), AbrirDecisaoImediata: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Avaliacao.DecisaoUnica == nil {
			t.Fatalf("esperava episódio humano imediato para %s", cl)
		}
		escs[i] = res.Avaliacao.DecisaoUnica.EscaladaCodigo
	}

	// Lote inválido com escalada alheia no último item não grava nada (nenhuma escrita parcial).
	itensInv := []NovoItemPendencia{
		{Codigo: "item_a", Titulo: "Escopo A", ClasseCausa: &classesH[0], EscaladaCodigo: &escs[0], Efeito: "efeito A", Recomendacao: "rec A", Opcoes: opcoesEpisodio(classesH[0])},
		{Codigo: "item_bad", Titulo: "Alheio", Efeito: "efeito", Recomendacao: "rec", EscaladaCodigo: strPtr("esc-inexistente-e1"), Opcoes: opcoesEpisodio("outra")},
	}
	if _, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Lote inválido", Autor: "coordenador", Detalhe: "det",
		Slug: "lote-inv", Lote: &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 3}, Itens: itensInv,
	}); err == nil {
		t.Fatal("lote com item alheio deveria falhar")
	}
	if ps, _ := s.ListarPendencias(ctx, FiltroPendencias{Abertas: true}); len(ps) != 0 {
		t.Fatalf("lote inválido não pode deixar escrita parcial: %d pendências", len(ps))
	}

	// Fechamento único válido com os 3 itens humanos.
	itensVal := []NovoItemPendencia{
		{Codigo: "item_a", Titulo: "Escopo A", ClasseCausa: &classesH[0], EscaladaCodigo: &escs[0], Efeito: "efeito A", Recomendacao: "rec A", Opcoes: opcoesEpisodio(classesH[0])},
		{Codigo: "item_b", Titulo: "Risco B", ClasseCausa: &classesH[1], EscaladaCodigo: &escs[1], Efeito: "efeito B", Recomendacao: "rec B", Opcoes: opcoesReenvio()},
		{Codigo: "item_c", Titulo: "Negócio C", ClasseCausa: &classesH[2], EscaladaCodigo: &escs[2], Efeito: "efeito C", Recomendacao: "rec C", Opcoes: opcoesEpisodio(classesH[2])},
	}
	reg1, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Decisões consolidadas PR #159 R3", Autor: "coordenador", Detalhe: "det",
		Slug: "lote-pr159-r3", Lote: &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 3}, Itens: itensVal,
	})
	if err != nil || !reg1.Criada || !reg1.Pendencia.EhLote || len(reg1.Pendencia.Itens) != 3 {
		t.Fatalf("fechamento do lote falhou: %+v %v", reg1, err)
	}

	// Repetição idêntica com OUTRO slug devolve o mesmo lote (unicidade independente do slug!).
	regDup, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Decisões consolidadas PR #159 R3", Autor: "coordenador", Detalhe: "det",
		Slug: "lote-outro-slug", Lote: &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 3}, Itens: itensVal,
	})
	if err != nil || regDup.Criada || regDup.Pendencia.Numero != reg1.Pendencia.Numero {
		t.Fatalf("repetição idêntica deveria devolver mesmo lote: %+v %v", regDup, err)
	}

	// Recusa método legado global sobre lote (ResponderPendencia e ResolverPendencia incompleto).
	pRef := refs.Pend{US: us, Numero: reg1.Pendencia.Numero}
	if _, err := s.ResponderPendencia(ctx, &coord, pRef, Resposta{Opcao: intPtr(1), Por: PorChat}); err == nil || output.AsError(err).Code != "pendencia_em_lote" {
		t.Fatalf("esperava pendencia_em_lote no ResponderPendencia legado, veio %v", err)
	}
	if _, err := s.ResolverPendencia(ctx, &coord, pRef, "fechar"); err == nil || output.AsError(err).Code != "lote_incompleto" {
		t.Fatalf("esperava lote_incompleto no ResolverPendencia, veio %v", err)
	}

	// Resposta parcial: item_a = opção 1 (resolver_episodio), item_b = opção 2 (vetar), item_c sem resposta.
	pResp, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat,
		Itens: []RespostaItem{
			{Codigo: "item_a", Opcao: intPtr(1), VersaoEsperada: intPtr(0)},
			{Codigo: "item_b", Opcao: intPtr(2), VersaoEsperada: intPtr(0)},
		},
	})
	if err != nil || pResp.RespostaVersao != 1 || pResp.RespondidaEm != nil {
		t.Fatalf("resposta parcial falhou (pai não pode marcar completo com item_c pendente): %+v %v", pResp, err)
	}

	// Edição obsoleta em item_a (versão 0 quando já está na 1) falha!
	if _, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "item_a", Opcao: intPtr(2), VersaoEsperada: intPtr(0)}},
	}); err == nil || output.AsError(err).Code != "edicao_obsoleta" {
		t.Fatalf("esperava edicao_obsoleta, veio %v", err)
	}

	// Repetição idêntica de item_b preserva versão!
	pRep, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "item_b", Opcao: intPtr(2)}},
	})
	if err != nil || pRep.RespostaVersao != 1 {
		t.Fatalf("repetição idêntica deveria preservar resposta_versao=1, veio %d (%v)", pRep.RespostaVersao, err)
	}

	// item_a resolve apenas o episódio de escopo_a; item_c (sem resposta) e resposta cruzada falham!
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: pr, ClasseCausa: "escopo_a", PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr("item_a"), Resolver: true,
	}); err != nil {
		t.Fatalf("item_a deveria resolver escopo_a: %v", err)
	}
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: pr, ClasseCausa: "negocio_c", PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr("item_a"), Resolver: true,
	}); err == nil {
		t.Fatal("resposta de item_a jamais pode resolver negocio_c")
	}
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: pr, ClasseCausa: "negocio_c", PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr("item_c"), Resolver: true,
	}); err == nil || output.AsError(err).Code != CodigoDecisaoSemResposta {
		t.Fatalf("item_c sem resposta deveria falhar com %s, veio %v", CodigoDecisaoSemResposta, err)
	}

	// B4 (Momento 1 — ANTES do despacho): alterar item_a enquanto item_c ainda está pendente
	// NÃO marca divergencia_pos_consumo; invalida a resolução anterior e reabre o episódio para nova apreciação!
	pEditAntes, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "item_a", Opcao: intPtr(2), VersaoEsperada: intPtr(1)}},
	})
	if err != nil || pEditAntes.Itens[0].DivergenciaPosConsumo || pEditAntes.Itens[0].ConsumidaEm != nil {
		t.Fatalf("B4 antes do despacho: edição deveria invalidar conclusão sem divergencia_pos_consumo: %+v (%v)", pEditAntes.Itens[0], err)
	}
	relReab, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us, PRURL: pr})
	if err != nil {
		t.Fatal(err)
	}
	for _, dec := range relReab.Decisoes {
		if dec.ClasseCausa == "escopo_a" && dec.Status != StatusDecisaoClasseAberta {
			t.Fatalf("B4: edição antes do despacho deveria ter reaberto episódio escopo_a, status=%s", dec.Status)
		}
	}

	// Nova resolução de escopo_a com versão 2 e simulação de efeito consumado (despacho real -> B4 Momento 2).
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: pr, ClasseCausa: "escopo_a", PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr("item_a"), Resolver: true,
	}); err != nil {
		t.Fatalf("re-resolução de escopo_a após edição pré-despacho falhou: %v", err)
	}
	if err := s.escrever(ctx, func(tx *tx) error {
		return consumirItensLoteAbertos(ctx, tx, us.Projeto, us.Ref, s.agora())
	}); err != nil {
		t.Fatal(err)
	}
	// B4 (Momento 2 — DEPOIS do despacho real): alterar item_a preserva consumida_em e marca divergencia_pos_consumo!
	pDiv, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "item_a", Opcao: intPtr(1), VersaoEsperada: intPtr(2)}},
	})
	if err != nil || !pDiv.Itens[0].DivergenciaPosConsumo || pDiv.Itens[0].ConsumidaEm == nil {
		t.Fatalf("B4 pós-despacho: esperava divergencia_pos_consumo=true preservando consumida_em: %+v (%v)", pDiv.Itens[0], err)
	}
	// S3: HistoricoRespostas deve listar as respostas dos itens do lote!
	hist, err := s.HistoricoRespostas(ctx, pRef)
	if err != nil || len(hist) < 3 {
		t.Fatalf("S3: esperava >= 3 entradas no HistoricoRespostas do lote, veio %d (%v)", len(hist), err)
	}
}

// TestC5C6ReconciliacaoSeletivaLegadas147 testa a migração seletiva de 6 pendências legadas:
// preserva respondida/genuína, aborta em resposta concorrente, encerra administrativamente sem
// fabricar resposta humana e garante idempotência por OpID após commit com retorno perdido.
func TestC5C6ReconciliacaoSeletivaLegadas147(t *testing.T) {
	s, ctx, coord, _, us := prepararAmbienteRetomada(t, 147)
	pr := "https://github.com/BasisTI/orq/pull/86"

	// Cria 6 episódios legados (natureza omitida -> decisao_humana) e 6 pendências simples vinculadas.
	escs := make([]string, 6)
	pends := make([]Pendencia, 6)
	for i := range 6 {
		cl := fmt.Sprintf("legado_%d", i+1)
		var esc string
		for r := 1; r <= 3; r++ {
			res, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
			})
			if err != nil {
				t.Fatal(err)
			}
			if r == 3 {
				esc = res.Avaliacao.DecisaoUnica.EscaladaCodigo
			}
		}
		escs[i] = esc
		reg, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: fmt.Sprintf("Recorrência %s (%s)", cl, esc),
			Autor: "coordenador", Detalhe: fmt.Sprintf("PR %s escalada %s classe %s", pr, esc, cl),
			Opcoes: opcoesEpisodio(cl), Slug: fmt.Sprintf("leg-%d", i+1),
		})
		if err != nil {
			t.Fatal(err)
		}
		pends[i] = reg.Pendencia
		if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
			PRURL: pr, ClasseCausa: cl, EscaladaCodigo: &esc, PendenciaChave: &reg.Pendencia.Chave,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Pessoa responde P6 pela web/chat -> P6 JAMAIS pode ser reconciliada/encerrada!
	if _, err := s.ResponderPendencia(ctx, &coord, refs.Pend{US: us, Numero: pends[5].Numero}, Resposta{Opcao: intPtr(1), Por: "cedric"}); err != nil {
		t.Fatal(err)
	}

	// Tentativa incluindo as 6 (com P6 respondida) aborta a transação inteira sem efeitos!
	itens6 := make([]ItemReconciliacao, 6)
	for i := range 6 {
		itens6[i] = ItemReconciliacao{EscaladaCodigo: escs[i], PendenciaChave: pends[i].Chave, RespostaVersaoEsperada: 0}
	}
	if _, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-aborta", Rodada: 3, PRURL: pr, Motivo: "teste aborta", Itens: itens6,
	}); err == nil {
		t.Fatal("reconciliação incluindo pendência respondida deveria abortar")
	}
	// Nenhuma das 5 primeiras pode ter sido alterada após o abort!
	for i := range 5 {
		p, err := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: pends[i].Numero})
		if err != nil || !p.Aberta {
			t.Fatalf("abort deixou efeito parcial em P%d: %+v (%v)", pends[i].Numero, p, err)
		}
	}

	// Reconciliação seletiva somente das 5 técnicas sem resposta!
	itens5 := itens6[:5]
	res1, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-147-r3", Rodada: 3, PRURL: pr, Motivo: "US #158: consolidação técnica", Itens: itens5,
	})
	if err != nil || res1.Replay || len(res1.Reconciliados) != 5 || !res1.EncaminharRedesenho {
		t.Fatalf("reconciliação seletiva falhou: %+v (%v)", res1, err)
	}

	// Verifica que as 5 foram encerradas administrativamente SEM fabricar resposta humana e P6 segue preservada!
	for i := range 5 {
		p, err := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: pends[i].Numero})
		if err != nil || p.Aberta || p.Resposta != nil || p.RespondidaEm != nil || p.EncerramentoAdminMotivo == nil {
			t.Fatalf("P%d deveria estar encerrada administrativamente sem resposta fabricada: %+v (%v)", pends[i].Numero, p, err)
		}
	}
	p6, err := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: pends[5].Numero})
	if err != nil || !p6.Aberta || p6.RespondidaEm == nil || p6.RespostaOpcao == nil || *p6.RespostaOpcao != 1 {
		t.Fatalf("P6 respondida pela pessoa foi alterada indevidamente: %+v (%v)", p6, err)
	}

	// Replay idempotente por OpID (B8: replay NUNCA sinaliza novo encaminhamento!).
	resReplay, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-147-r3", Rodada: 3, PRURL: pr, Motivo: "US #158: consolidação técnica", Itens: itens5,
	})
	if err != nil || !resReplay.Replay || resReplay.EncaminharRedesenho || len(resReplay.Reconciliados) != 5 {
		t.Fatalf("replay por OpID falhou (esperava Replay=true e EncaminharRedesenho=false): %+v (%v)", resReplay, err)
	}
}

// TestR2RegressoesB1aB8eS3S4 cobre explicitamente cada achado bloqueante e sério da revisão R1 na Store.
func TestR2RegressoesB1aB8eS3S4(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ana, err := s.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	bia, err := s.GarantirUsuario(ctx, "bia", "Bia")
	if err != nil {
		t.Fatal(err)
	}
	gil, err := s.GarantirUsuario(ctx, "gil", "Gil")
	if err != nil {
		t.Fatal(err)
	}
	gil.Gerente = true
	ctxAna := ComUsuario(ctx, ana)
	ctxBia := ComUsuario(ctx, bia)
	ctxGil := ComUsuario(ctx, gil)

	cAna, err := s.RegistrarCoord(ctxAna, Registro{Nome: "coord-ana", Pane: "w1:p1", Workspace: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	cBia, err := s.RegistrarCoord(ctxBia, Registro{Nome: "coord-bia", Pane: "w2:p1", Workspace: "w2"})
	if err != nil {
		t.Fatal(err)
	}
	usA := refs.US{Projeto: "alfa", Ref: 1}
	usB := refs.US{Projeto: "beta", Ref: 2}
	ondaA, err := s.CriarOnda(ctxAna, cAna, NovaOnda{Titulo: "Onda Ana", Nome: "onda-ana", Ate: "mr-pronta", US: []refs.US{usA}})
	if err != nil {
		t.Fatal(err)
	}
	ondaB, err := s.CriarOnda(ctxBia, cBia, NovaOnda{Titulo: "Onda Bia", Nome: "onda-bia", Ate: "mr-pronta", US: []refs.US{usB}})
	if err != nil {
		t.Fatal(err)
	}

	// B1: item sem classe/escalada de outra PR (113) NÃO resolve episódio da PR 112; ciclo divergente falha no registro.
	pr112 := "https://github.com/BasisTI/orq/pull/112"
	pr113 := "https://github.com/BasisTI/orq/pull/113"
	if _, err := s.RegistrarAchadoRevisao(ctxAna, &cAna, usA, NovoAchadoRevisao{
		Rodada: 3, PRURL: pr112, ClasseCausa: "caso_c", Severidade: "bloqueante", Variante: "v1",
		Natureza: NaturezaRecorrenciaHumana, Justificativa: strPtr("escolha"), AbrirDecisaoImediata: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarPendencia(ctxAna, NovaPendencia{
		US: usA, Tipo: "decisao", Titulo: "Lote ciclo 2", Autor: "coord", Detalhe: "d", Slug: "lote-c2",
		Lote:  &LotePendencia{PRURL: pr113, Ciclo: 2, Rodada: 7},
		Itens: []NovoItemPendencia{{Codigo: "x", Titulo: "X", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("caso_c")}},
	}); err == nil || output.AsError(err).Code != "escopo_divergente" {
		t.Fatalf("B1: lote de ciclo divergente deveria falhar com escopo_divergente, veio %v", err)
	}
	reg113, err := s.RegistrarPendencia(ctxAna, NovaPendencia{
		US: usA, Tipo: "decisao", Titulo: "Lote PR 113", Autor: "coord", Detalhe: "d", Slug: "lote-113",
		Lote:  &LotePendencia{PRURL: pr113, Ciclo: 1, Rodada: 7},
		Itens: []NovoItemPendencia{{Codigo: "sem_vinc", Titulo: "Sem vínculo", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("caso_c")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderItensPendencia(ctxAna, &cAna, refs.Pend{US: usA, Numero: reg113.Pendencia.Numero}, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "sem_vinc", Opcao: intPtr(1)}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarDecisaoClasse(ctxAna, &cAna, usA, DecisaoClasse{
		PRURL: pr112, ClasseCausa: "caso_c", PendenciaChave: &reg113.Pendencia.Chave, ItemCodigo: strPtr("sem_vinc"), Resolver: true,
	}); err == nil || output.AsError(err).Code != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("B1: item de outra PR / sem vínculo não pode resolver caso_c, veio %v", err)
	}

	// B2 + S4: isolamento de entrega entre titulares Ana e Bia + ListarAvisosEntrega filtrado.
	chaveColisao := "aviso:colisao:titular:v1"
	resAna, err := s.ReservarAvisos(ctxAna, "emissor-ana", []ChaveAvisoEntrega{{
		Chave: chaveColisao, OndaID: ondaA.ID, Projeto: usA.Projeto, Ref: usA.Ref, Coordenador: cAna.Nome,
		TipoEfeito: TipoEfeitoPerguntaInicial, Referencia: "alfa/1#P1", Versao: 0,
	}})
	if err != nil || len(resAna) != 1 {
		t.Fatalf("B2: reserva Ana falhou: %+v %v", resAna, err)
	}
	if err := s.ConsumirAviso(ctxBia, ChaveAvisoEntrega{
		Chave: chaveColisao, OndaID: ondaB.ID, Projeto: usB.Projeto, Ref: usB.Ref, Coordenador: cBia.Nome,
		TipoEfeito: TipoEfeitoPerguntaInicial, Referencia: "beta/2#P1", Versao: 0,
	}, "bia"); err == nil {
		t.Fatal("B2: Bia não pode consumir chave reservada por Ana")
	}
	// S4: ListarAvisosEntrega com filtro US + status deve funcionar sem erro de bind!
	listaAna, err := s.ListarAvisosEntrega(ctxAna, &usA, StatusAvisoReservada)
	if err != nil || len(listaAna) != 1 || listaAna[0].Status != StatusAvisoReservada {
		t.Fatalf("B2/S4: entrega de Ana deveria permanecer reservada e listável, veio %+v (%v)", listaAna, err)
	}

	// B3 + B5 + S3: lote com 2 itens (Gil responde A pela web, Ana responde B por chat com veto) ->
	// aviso de A permanece na fila (B5), fechamento global com veto falha (B3), retry idêntico passa e edição sem versão falha (S3).
	regLote, err := s.RegistrarPendencia(ctxAna, NovaPendencia{
		US: usA, Tipo: "decisao", Titulo: "Lote B3/B5", Autor: "coord", Detalhe: "d", Slug: "lote-b3-b5",
		Lote: &LotePendencia{PRURL: pr113, Ciclo: 1, Rodada: 8},
		Itens: []NovoItemPendencia{
			{Codigo: "a", Titulo: "Item A", Efeito: "e", Recomendacao: "r", Opcoes: opcoesReenvio()},
			{Codigo: "b", Titulo: "Item B", Efeito: "e", Recomendacao: "r", Opcoes: opcoesReenvio()},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pLote := refs.Pend{US: usA, Numero: regLote.Pendencia.Numero}
	// Gil (gerente) responde A=1 -> aviso pendente para A!
	if _, err := s.ResponderItensPendencia(ctxGil, nil, pLote, PedidoRespostaItens{
		Por: gil.ID, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1), VersaoEsperada: intPtr(0)}},
	}); err != nil {
		t.Fatal(err)
	}
	// S3: retry idêntico A=1:0 após sucesso NÃO falha!
	if _, err := s.ResponderItensPendencia(ctxGil, nil, pLote, PedidoRespostaItens{
		Por: gil.ID, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1), VersaoEsperada: intPtr(0)}},
	}); err != nil {
		t.Fatalf("S3: retry idêntico A=1:0 deveria passar, veio %v", err)
	}
	// S3: alteração de A sem VersaoEsperada falha com versao_obrigatoria_na_edicao!
	if _, err := s.ResponderItensPendencia(ctxGil, nil, pLote, PedidoRespostaItens{
		Por: gil.ID, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(2)}},
	}); err == nil || output.AsError(err).Code != "versao_obrigatoria_na_edicao" {
		t.Fatalf("S3: edição sem versão deveria falhar com versao_obrigatoria_na_edicao, veio %v", err)
	}
	// B5: Ana responde B=2 (veto) via PorChat -> NÃO suprime aviso pendente de A!
	if _, err := s.ResponderItensPendencia(ctxAna, &cAna, pLote, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{{Codigo: "b", Opcao: intPtr(2), VersaoEsperada: intPtr(0)}},
	}); err != nil {
		t.Fatal(err)
	}
	avs, err := s.AvisosPendentes(ctxAna)
	if err != nil {
		t.Fatal(err)
	}
	achouAvisoA := false
	for _, av := range avs {
		if av.Pendencia.Numero == pLote.Numero && av.Tipo == AvisoResposta {
			achouAvisoA = true
		}
	}
	if !achouAvisoA {
		t.Fatalf("B5: PorChat em B suprimiu aviso pendente de A! avisos=%+v", avs)
	}
	// B3: tentar fechar globalmente o lote com item B vetado falha com lote_vetado_ou_adiado!
	if _, err := s.ResolverPendencia(ctxAna, &cAna, pLote, "fechar"); err == nil || output.AsError(err).Code != "lote_vetado_ou_adiado" {
		t.Fatalf("B3: ResolverPendencia deveria recusar lote com veto, veio %v", err)
	}

	// B6 + B7: duas classes técnicas atingem R3 juntas -> redesenho fracionado falha, rodada futura falha, sem famílias falha!
	prB7 := "https://github.com/BasisTI/orq/pull/177"
	for r := 1; r <= 3; r++ {
		for _, cl := range []string{"cls_a", "cls_b"} {
			if _, err := s.RegistrarAchadoRevisao(ctxBia, &cBia, usB, NovoAchadoRevisao{
				Rodada: r, PRURL: prB7, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.RegistrarRedesenhoTecnico(ctxBia, &cBia, usB, RedesenhoTecnico{
		Rodada: 3, PRURL: prB7, Classes: []string{"cls_a"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "m1", ExecutorFamilia: "gemini", RevisorModelo: "m2", RevisorFamilia: "gpt",
	}); err == nil || output.AsError(err).Code != "conjunto_redesenho_incompleto" {
		t.Fatalf("B7: redesenho fracionado deveria falhar com conjunto_redesenho_incompleto, veio %v", err)
	}
	if _, err := s.RegistrarRedesenhoTecnico(ctxBia, &cBia, usB, RedesenhoTecnico{
		Rodada: 4, PRURL: prB7, Classes: []string{"cls_a", "cls_b"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "m1", ExecutorFamilia: "gemini", RevisorModelo: "m2", RevisorFamilia: "gpt",
	}); err == nil || output.AsError(err).Code != "rodada_divergente" {
		t.Fatalf("B7: redesenho com rodada futura R4 deveria falhar com rodada_divergente, veio %v", err)
	}
	if _, err := s.RegistrarRedesenhoTecnico(ctxBia, &cBia, usB, RedesenhoTecnico{
		Rodada: 3, PRURL: prB7, Classes: []string{"cls_a", "cls_b"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
	}); err == nil {
		t.Fatal("B6: redesenho sem famílias/modelos deveria falhar")
	}

	// B8: reconciliação com rodada 99 sobre escalada R3 aborta sem efeitos!
	var escLeg string
	for r := 1; r <= 3; r++ {
		res, err := s.RegistrarAchadoRevisao(ctxBia, &cBia, usB, NovoAchadoRevisao{
			Rodada: r, PRURL: pr112, ClasseCausa: "leg_b8", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
		})
		if err != nil {
			t.Fatal(err)
		}
		if r == 3 {
			escLeg = res.Avaliacao.DecisaoUnica.EscaladaCodigo
		}
	}
	regLeg, err := s.RegistrarPendencia(ctxBia, NovaPendencia{
		US: usB, Tipo: "decisao", Titulo: "Legada (" + escLeg + ")", Autor: "coord", Detalhe: pr112 + " " + escLeg + " leg_b8",
		Opcoes: opcoesEpisodio("leg_b8"), Slug: "leg-b8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarDecisaoClasse(ctxBia, &cBia, usB, DecisaoClasse{
		PRURL: pr112, ClasseCausa: "leg_b8", EscaladaCodigo: &escLeg, PendenciaChave: &regLeg.Pendencia.Chave,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconciliarClassesTecnicas(ctxBia, &cBia, usB, PedidoReconciliacaoTecnica{
		OpID: "reconc-rod99", Rodada: 99, PRURL: pr112, Motivo: "rodada errada",
		Itens: []ItemReconciliacao{{EscaladaCodigo: escLeg, PendenciaChave: regLeg.Pendencia.Chave, RespostaVersaoEsperada: 0}},
	}); err == nil || output.AsError(err).Code != "rodada_divergente" {
		t.Fatalf("B8: reconciliação com rodada 99 deveria falhar com rodada_divergente, veio %v", err)
	}
}
