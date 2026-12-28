package central

import (
	"context"
	"fmt"
	"testing"
	"time"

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
	s, ctx, coord, onda, us := prepararAmbienteRetomada(t, 158)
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

	es, err := s.ConsultarEsperasTecnicas(ctx, onda.ID, &us)
	if err != nil || len(es) != 1 || es[0].Responsavel != coord.Nome || es[0].Condicao == "" {
		t.Fatal(es, err)
	}
	resolvida, err := s.ResolverEsperaTecnica(ctx, &coord, us, PedidoEspera{OndaID: onda.ID, Ciclo: 1, ID: es[0].ID, Revisao: 1, Chave: "resolucao", Evidencia: "análise concluída"})
	if err != nil || !resolvida.VetoClasse {
		t.Fatal(resolvida, err)
	}
	verificarVetoTecnico(t, s, ctx, coord, onda, us)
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
		{Codigo: "item_b", Titulo: "Risco B", ClasseCausa: &classesH[1], EscaladaCodigo: &escs[1], Efeito: "efeito B", Recomendacao: "rec B", Opcoes: opcoesEpisodio(classesH[1])},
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

	// Nova resolução de escopo_a com versão 2 e fluxo real de retomada confirmada (despacho/envio real -> B4 Momento 2).
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: pr, ClasseCausa: "escopo_a", PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr("item_a"), Resolver: true,
	}); err != nil {
		t.Fatalf("re-resolução de escopo_a após edição pré-despacho falhou: %v", err)
	}
	// Responde item_c (opção 1), libera veto de item_b (opção 1) e resolve risco_b/negocio_c para testar retomada real da PR (B4 Momento 2).
	if _, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por: PorChat, Itens: []RespostaItem{
			{Codigo: "item_b", Opcao: intPtr(1), VersaoEsperada: intPtr(1)},
			{Codigo: "item_c", Opcao: intPtr(1)},
		},
	}); err != nil {
		t.Fatalf("liberar lote antes da retomada B4 falhou: %v", err)
	}
	for _, par := range [][2]string{{"risco_b", "item_b"}, {"negocio_c", "item_c"}} {
		if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
			PRURL: pr, ClasseCausa: par[0], PendenciaChave: &reg1.Pendencia.Chave, ItemCodigo: strPtr(par[1]), Resolver: true,
		}); err != nil {
			t.Fatalf("resolver %s antes da retomada B4 falhou: %v", par[0], err)
		}
	}
	// Registra o redesenho conjunto das 4 classes técnicas (tec_1..tec_4) para liberar a retomada real da PR!
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: pr, Classes: []string{"tec_1", "tec_2", "tec_3", "tec_4"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); err != nil {
		t.Fatalf("redesenho técnico antes da retomada B4 falhou: %v", err)
	}
	resR, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-c3-b4", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
	if err != nil {
		t.Fatalf("reserva para retomada B4 falhou: %v", err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &coord, us, MudancaStatus{Status: "exec", Pane: strPtr("wA:p9"), Papel: strPtr("implementacao"), Rodada: intPtr(3)}); err != nil {
		t.Fatalf("atualizar rodada 3 antes da retomada B4 falhou: %v", err)
	}
	if _, err := s.RenovarReserva(ctx, &coord, PedidoRenovacao{ID: resR.ID, Geracao: resR.Geracao, PaneID: strPtr("wA:p9"), Rodada: intPtr(3)}); err != nil {
		t.Fatalf("vincular pane reserva B4 falhou: %v", err)
	}
	autR, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
		Chave: "ret-c3-b4", Rodada: 3, Papel: strPtr("implementacao"), Modo: ModoRetomadaAutomatica,
		Motivo: "aplicar decisao v2", ReservaID: &resR.ID, Geracao: &resR.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr,
	})
	if err != nil || !autR.Autorizada {
		t.Fatalf("SolicitarRetomada B4 falhou: %+v (%v)", autR, err)
	}
	preR, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
		Chave: "ret-c3-b4", Rodada: 3, Papel: strPtr("implementacao"), ConfirmarPreEnvio: true,
		ReservaID: &resR.ID, Geracao: &resR.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr,
	})
	if err != nil || !preR.Autorizada || preR.Retomada == nil || preR.Retomada.TokenEnvio == nil {
		t.Fatalf("ConfirmarPreEnvio B4 falhou: %+v (%v)", preR, err)
	}
	if _, err := s.AtualizarRetomada(ctx, &coord, us, AtualizacaoRetomada{
		Chave: "ret-c3-b4", Status: StatusRetomadaEnviada, TokenEnvio: preR.Retomada.TokenEnvio,
	}); err != nil {
		t.Fatalf("AtualizarRetomada enviada B4 falhou: %v", err)
	}
	// B4 (Momento 2 — DEPOIS do envio real confirmado): alterar item_a preserva consumida_em e marca divergencia_pos_consumo!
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
				Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaHumana,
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
	// Simula proveniência real pré-v16 (migrada pela 0030: origem_legada = TRUE, pendente_auditoria)
	// e audita explicitamente as 5 técnicas elegíveis (P2/B8 R5).
	if err := s.escrever(ctx, func(tx *tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao SET origem_legada = TRUE, elegibilidade_tecnica = 'pendente_auditoria' WHERE projeto = ? AND ref = ?`, us.Projeto, us.Ref)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if _, err := s.AuditarLegadaTecnica(ctx, &coord, us, AuditoriaLegada{
			PRURL: pr, EscaladaCodigo: escs[i], Classificacao: ElegibilidadeTecnicaConfirmada,
			Evidencia: fmt.Sprintf("auditoria técnica confirmada para legado_%d sem pendência de produto", i+1),
		}); err != nil {
			t.Fatalf("auditar legado_%d falhou: %v", i+1, err)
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

	// B8: replay idempotente por OpID ANTES do redesenho mantém EncaminharRedesenho=true (recuperação após perda de retorno).
	resReplayAntes, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-147-r3", Rodada: 3, PRURL: pr, Motivo: "US #158: consolidação técnica", Itens: itens5,
	})
	if err != nil || !resReplayAntes.Replay || !resReplayAntes.EncaminharRedesenho || len(resReplayAntes.Reconciliados) != 5 {
		t.Fatalf("replay antes do redesenho deveria devolver Replay=true e EncaminharRedesenho=true: %+v (%v)", resReplayAntes, err)
	}
	// Após registrar o único redesenho das 5 classes, um novo replay devolve EncaminharRedesenho=false!
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: pr, Classes: []string{"legado_1", "legado_2", "legado_3", "legado_4", "legado_5"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); err != nil {
		t.Fatalf("redesenho pós-reconciliação falhou: %v", err)
	}
	resReplayDepois, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-147-r3", Rodada: 3, PRURL: pr, Motivo: "US #158: consolidação técnica", Itens: itens5,
	})
	if err != nil || !resReplayDepois.Replay || resReplayDepois.EncaminharRedesenho || len(resReplayDepois.Reconciliados) != 5 {
		t.Fatalf("replay após redesenho deveria devolver Replay=true e EncaminharRedesenho=false: %+v (%v)", resReplayDepois, err)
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
			Rodada: r, PRURL: pr112, ClasseCausa: "leg_b8", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaHumana,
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

// TestR3MatrizCompletaNoveClasses cobre todas as variantes da matriz ampliada da R3:
// B1 (escalada sem classe recusada antes da escrita), B2 (emissor vazio rejeitado),
// B4 (dois lotes/PRs/rodadas, RegistrarDespacho, RecusaPreEnvio, Incerta, edição concorrente + Enviada),
// B6 (mesmo modelo/famílias divergentes + omissão de família executora histórica do delta na R4),
// B7 (chegada incremental de B após A na mesma rodada + conjunto esperado),
// B8 (escolha humana imediata v16 sem justificativa protegida contra reconciliação legada).
func TestR3MatrizCompletaNoveClasses(t *testing.T) {
	s, ctx, coord, _, us := prepararAmbienteRetomada(t, 158)

	// --- B1: item com escalada válida e sem classe_causa é recusado antes de qualquer escrita ---
	prB1 := "https://github.com/BasisTI/orq/pull/201"
	resB1, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 1, PRURL: prB1, ClasseCausa: "caso_b1", Severidade: "bloqueante", Variante: "v1",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil || resB1.Avaliacao.DecisaoUnica == nil {
		t.Fatalf("B1 setup: %v", err)
	}
	escB1 := resB1.Avaliacao.DecisaoUnica.EscaladaCodigo
	if _, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Lote B1 sem classe", Autor: "coord", Detalhe: "det", Slug: "lote-b1-sem-classe",
		Lote: &LotePendencia{PRURL: prB1, Ciclo: 1, Rodada: 1},
		Itens: []NovoItemPendencia{{
			Codigo: "a", Titulo: "A", EscaladaCodigo: &escB1, Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("caso_b1"),
		}},
	}); err == nil || output.AsError(err).Code != "escopo_divergente" {
		t.Fatalf("B1: esperava escopo_divergente para item com escalada sem classe_causa, veio %v", err)
	}
	if pendsB1, err := s.ListarPendencias(ctx, FiltroPendencias{Abertas: true}); err != nil || len(pendsB1) != 0 {
		t.Fatalf("B1: recusa não pode deixar escrita parcial (pendências=%d, err=%v)", len(pendsB1), err)
	}

	// --- B4: dois lotes (PR 101 R1 e PR 102 R2), RegistrarDespacho, RecusaPreEnvio, Incerta e edição concorrente + Enviada ---
	// Isolado em banco próprio para não sofrer bloqueio do episódio aberto em B1.
	t.Run("B4_consumo_efeito_real", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 159)
		pr101 := "https://github.com/BasisTI/orq/pull/101"
		pr102 := "https://github.com/BasisTI/orq/pull/102"
		l1, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote PR 101 R1", Autor: "coord", Detalhe: "det", Slug: "lote-101-r1",
			Lote:  &LotePendencia{PRURL: pr101, Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("a")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		l2, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote PR 102 R2", Autor: "coord", Detalhe: "det", Slug: "lote-102-r2",
			Lote:  &LotePendencia{PRURL: pr102, Ciclo: 1, Rodada: 2},
			Itens: []NovoItemPendencia{{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("b")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef1 := refs.Pend{US: us, Numero: l1.Pendencia.Numero}
		pRef2 := refs.Pend{US: us, Numero: l2.Pendencia.Numero}
		if _, err := s.ResponderItensPendencia(ctx, &coord, pRef1, PedidoRespostaItens{Por: PorChat, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1)}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResponderItensPendencia(ctx, &coord, pRef2, PedidoRespostaItens{Por: PorChat, Itens: []RespostaItem{{Codigo: "b", Opcao: intPtr(1)}}}); err != nil {
			t.Fatal(err)
		}
		resDesp, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-r3-b4", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatalf("reserva B4: %v", err)
		}
		// RegistrarDespacho R1 NÃO pode consumir nenhum lote (nem PR 101 R1 nem PR 102 R2)!
		if _, err := s.RegistrarDespacho(ctx, &coord, resDesp.ID, ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 1,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini"},
		}, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 1}); err != nil {
			t.Fatalf("RegistrarDespacho B4: %v", err)
		}
		v1AfterDesp, _ := s.VerPendencia(ctx, &coord, pRef1)
		v2AfterDesp, _ := s.VerPendencia(ctx, &coord, pRef2)
		if v1AfterDesp.Itens[0].ConsumidaEm != nil || v2AfterDesp.Itens[0].ConsumidaEm != nil {
			t.Fatalf("B4: RegistrarDespacho não pode consumir nenhum lote: p1=%+v p2=%+v", v1AfterDesp.Itens[0], v2AfterDesp.Itens[0])
		}
	})
	t.Run("B4_retomada_recusa_e_envio_concorrente", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 160)
		pr101 := "https://github.com/BasisTI/orq/pull/101"
		pr102 := "https://github.com/BasisTI/orq/pull/102"
		l1, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote PR 101 R1", Autor: "coord", Detalhe: "det", Slug: "lote-101-r1",
			Lote:  &LotePendencia{PRURL: pr101, Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("a")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		l2, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote PR 102 R2", Autor: "coord", Detalhe: "det", Slug: "lote-102-r2",
			Lote:  &LotePendencia{PRURL: pr102, Ciclo: 1, Rodada: 2},
			Itens: []NovoItemPendencia{{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("b")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef1 := refs.Pend{US: us, Numero: l1.Pendencia.Numero}
		pRef2 := refs.Pend{US: us, Numero: l2.Pendencia.Numero}
		if _, err := s.ResponderItensPendencia(ctx, &coord, pRef1, PedidoRespostaItens{Por: PorChat, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1)}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResponderItensPendencia(ctx, &coord, pRef2, PedidoRespostaItens{Por: PorChat, Itens: []RespostaItem{{Codigo: "b", Opcao: intPtr(1)}}}); err != nil {
			t.Fatal(err)
		}
		resDesp, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-r3-b4-ret", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatalf("reserva B4 ret: %v", err)
		}
		if _, err := s.RenovarReserva(ctx, &coord, PedidoRenovacao{ID: resDesp.ID, Geracao: resDesp.Geracao, PaneID: strPtr("wA:p9")}); err != nil {
			t.Fatalf("vincular pane reserva B4 ret: %v", err)
		}
		// Retomada PR 101 R1 -> ConfirmarPreEnvio -> RecusaPreEnvio (impedida): NÃO consome PR 101 nem PR 102!
		autRec, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
			Chave: "ret-b4-recusa", Rodada: 1, Papel: strPtr("implementacao"), Modo: ModoRetomadaAutomatica,
			Motivo: "teste recusa", ReservaID: &resDesp.ID, Geracao: &resDesp.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr101,
		})
		if err != nil || !autRec.Autorizada {
			t.Fatalf("autRec B4: %+v (%v)", autRec, err)
		}
		preRec, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
			Chave: "ret-b4-recusa", Rodada: 1, Papel: strPtr("implementacao"), ConfirmarPreEnvio: true,
			ReservaID: &resDesp.ID, Geracao: &resDesp.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr101,
		})
		if err != nil || !preRec.Autorizada || preRec.Retomada.TokenEnvio == nil {
			t.Fatalf("preRec B4: %+v (%v)", preRec, err)
		}
		if _, err := s.AtualizarRetomada(ctx, &coord, us, AtualizacaoRetomada{
			Chave: "ret-b4-recusa", Status: StatusRetomadaImpedida, RecusaPreEnvio: true,
			Impedimento: strPtr("recusa_antes_envio"), TokenEnvio: preRec.Retomada.TokenEnvio,
		}); err != nil {
			t.Fatalf("RecusaPreEnvio B4: %v", err)
		}
		v1AfterRec, err := s.VerPendencia(ctx, &coord, pRef1)
		v2AfterRec, err2 := s.VerPendencia(ctx, &coord, pRef2)
		if err != nil || err2 != nil || v1AfterRec.Itens[0].ConsumidaEm != nil || v2AfterRec.Itens[0].ConsumidaEm != nil {
			t.Fatalf("B4: RegistrarDespacho + RecusaPreEnvio não podiam consumir nenhum lote: p1=%+v p2=%+v", v1AfterRec.Itens[0], v2AfterRec.Itens[0])
		}
		// Retomada PR 101 R1 -> ConfirmarPreEnvio (fotografa v1) -> edição concorrente para v2 -> AtualizarRetomada(enviada):
		// consome SOMENTE PR 101 R1 na versão autorizada 1 (marcando divergencia_pos_consumo), preservando PR 102 R2 intacta!
		autEnv, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
			Chave: "ret-b4-envio", Rodada: 1, Papel: strPtr("implementacao"), Modo: ModoRetomadaAutomatica,
			Motivo: "envio real", ReservaID: &resDesp.ID, Geracao: &resDesp.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr101,
		})
		if err != nil || !autEnv.Autorizada {
			t.Fatalf("autEnv B4: %+v (%v)", autEnv, err)
		}
		preEnv, err := s.SolicitarRetomada(ctx, &coord, us, PedidoRetomada{
			Chave: "ret-b4-envio", Rodada: 1, Papel: strPtr("implementacao"), ConfirmarPreEnvio: true,
			ReservaID: &resDesp.ID, Geracao: &resDesp.Geracao, PaneID: strPtr("wA:p9"), PRURL: &pr101,
		})
		if err != nil || !preEnv.Autorizada || preEnv.Retomada.TokenEnvio == nil {
			t.Fatalf("preEnv B4: %+v (%v)", preEnv, err)
		}
		// Edição concorrente antes da confirmação do envio (a: v1 -> v2)
		if _, err := s.ResponderItensPendencia(ctx, &coord, pRef1, PedidoRespostaItens{
			Por: PorChat, Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(2), VersaoEsperada: intPtr(1)}},
		}); err != nil {
			t.Fatalf("edição concorrente B4: %v", err)
		}
		if _, err := s.AtualizarRetomada(ctx, &coord, us, AtualizacaoRetomada{
			Chave: "ret-b4-envio", Status: StatusRetomadaEnviada, TokenEnvio: preEnv.Retomada.TokenEnvio,
		}); err != nil {
			t.Fatalf("AtualizarRetomada enviada B4: %v", err)
		}
		v1AfterEnv, _ := s.VerPendencia(ctx, &coord, pRef1)
		v2AfterEnv, _ := s.VerPendencia(ctx, &coord, pRef2)
		if v1AfterEnv.Itens[0].ConsumidaVersao == nil || *v1AfterEnv.Itens[0].ConsumidaVersao != 1 || !v1AfterEnv.Itens[0].DivergenciaPosConsumo {
			t.Fatalf("B4: PR 101 R1 deveria ter consumida_versao=1 e divergencia_pos_consumo=true: %+v", v1AfterEnv.Itens[0])
		}
		if v2AfterEnv.Itens[0].ConsumidaEm != nil || v2AfterEnv.Itens[0].DivergenciaPosConsumo {
			t.Fatalf("B4: PR 102 R2 não pode ter sido consumida por envio da PR 101 R1: %+v", v2AfterEnv.Itens[0])
		}
	})

	// --- B2: confirmação de reserva com emissor vazio é rejeitada e reserva permanece intacta ---
	chB2 := ChaveAvisoEntrega{
		Chave: "aviso:coord:teste-b2:orq/158#P1:v1", OndaID: 1, Projeto: us.Projeto, Ref: us.Ref,
		Coordenador: coord.Nome, TipoEfeito: TipoEfeitoRespostaPendencia, Referencia: "orq/158#P1", Versao: 1,
	}
	if res, err := s.ReservarAvisos(ctx, "daemon-A", []ChaveAvisoEntrega{chB2}); err != nil || len(res) != 1 {
		t.Fatalf("B2 reserva: %v", err)
	}
	if err := s.ConfirmarEntregaAvisos(ctx, "", []ChaveAvisoEntrega{chB2}, StatusAvisoEntregue, ""); err == nil {
		t.Fatal("B2: confirmação com emissor vazio deveria falhar")
	}
	if err := s.ConfirmarEntregaAvisos(ctx, "daemon-B", []ChaveAvisoEntrega{chB2}, StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "emissor_divergente" {
		t.Fatalf("B2: confirmação por daemon-B deveria falhar com emissor_divergente, veio %v", err)
	}
	if err := s.ConfirmarEntregaAvisos(ctx, "daemon-A", []ChaveAvisoEntrega{chB2}, StatusAvisoEntregue, ""); err != nil {
		t.Fatalf("B2: confirmação pelo titular daemon-A deveria passar: %v", err)
	}

	// --- B6 + B7: coerência modelo/família, histórico real de executores do delta e chegada incremental A depois B ---
	prB67 := "https://github.com/BasisTI/orq/pull/206"
	for r := 1; r <= 3; r++ {
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: r, PRURL: prB67, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: fmt.Sprintf("a-r%d", r),
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// B6: mesmo modelo com famílias divergentes declaradas -> recusado!
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: prB67, Classes: []string{"caso_a"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gemini-4-neon-medium", RevisorFamilia: "gpt",
	}); err == nil {
		t.Fatal("B6: mesmo modelo com famílias divergentes deveria ser recusado")
	}
	// B7: ClassesEsperadas divergente -> recusado!
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: prB67, Classes: []string{"caso_a"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); err == nil || output.AsError(err).Code != "conjunto_triagem_divergente" {
		t.Fatalf("B7: ClassesEsperadas divergente deveria falhar, veio %v", err)
	}
	// Redesenho válido de caso_a na R3 (executor gemini, revisor gpt)
	redA, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: prB67, Classes: []string{"caso_a"},
		Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
		ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	})
	if err != nil || redA.Replay {
		t.Fatalf("redesenho válido caso_a falhou: %+v (%v)", redA, err)
	}
	// B7: chegada incremental de caso_b na MESMA R3 -> segundo redesenho na mesma rodada é BARRADO!
	for r := 1; r <= 3; r++ {
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: r, PRURL: prB67, ClasseCausa: "caso_b", Severidade: "bloqueante", Variante: fmt.Sprintf("b-r%d", r),
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
		Rodada: 3, PRURL: prB67, Classes: []string{"caso_b"},
		Causa: "c2", RegraComportamento: "r2", MudancaProposta: "m2", Evidencias: "e2",
		ControlesValidos: "v2", ControlesInvalidos: "i2", Regressoes: "reg2",
		ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
		RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); err == nil || output.AsError(err).Code != "transicao_tecnica_ja_registrada_na_rodada" {
		t.Fatalf("B7: segundo redesenho na mesma R3 (chegada incremental de B após A) deveria falhar com transicao_tecnica_ja_registrada_na_rodada, veio %v", err)
	}
	// B6: na R4, análise com revisor gemini omitindo gemini de FamiliasDelta (passando só gpt) -> RECUSADO pelo histórico real da Store!
	if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 4, PRURL: prB67, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: "a-r4",
		Natureza: NaturezaRecorrenciaTecnica,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
		Rodada: 4, PRURL: prB67, Classes: []string{"caso_a"}, Modo: EstagioAnaliseIndependente,
		ResultadoAnalise: "diag", RevisorFamilia: "gemini", FamiliasDelta: []string{"gpt"},
		Responsavel: "coord", ProximaAcao: "corrigir",
	}); err == nil || output.AsError(err).Code != "familia_conflitante" {
		t.Fatalf("B6: análise com revisor gemini omitindo executor gemini do delta deveria falhar com familia_conflitante, veio %v", err)
	}

	// --- B8: escolha humana imediata v16 sem justificativa NÃO é reconciliável como legada técnica ---
	prB8 := "https://github.com/BasisTI/orq/pull/208"
	resB8, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
		Rodada: 1, PRURL: prB8, ClasseCausa: "humana_imediata_sem_just", Severidade: "bloqueante", Variante: "v1",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil || resB8.Avaliacao.DecisaoUnica == nil {
		t.Fatalf("B8 setup: %v", err)
	}
	escB8 := resB8.Avaliacao.DecisaoUnica.EscaladaCodigo
	regB8, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Escolha humana imediata (" + escB8 + ")", Autor: "coord",
		Detalhe: prB8 + " " + escB8 + " humana_imediata_sem_just", Opcoes: opcoesEpisodio("humana_imediata_sem_just"), Slug: "b8-humana",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
		PRURL: prB8, ClasseCausa: "humana_imediata_sem_just", EscaladaCodigo: &escB8, PendenciaChave: &regB8.Pendencia.Chave,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
		OpID: "reconc-b8-humana", Rodada: 1, PRURL: prB8, Motivo: "tentativa indevida",
		Itens: []ItemReconciliacao{{EscaladaCodigo: escB8, PendenciaChave: regB8.Pendencia.Chave, RespostaVersaoEsperada: 0}},
	}); err == nil || output.AsError(err).Code != "decisao_humana_genuina" {
		t.Fatalf("B8: escolha humana imediata v16 sem justificativa deveria ser recusada com decisao_humana_genuina, veio %v", err)
	}
	pB8Depois, err := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: regB8.Pendencia.Numero})
	if err != nil || !pB8Depois.Aberta {
		t.Fatalf("B8: escolha humana v16 deve permanecer aberta após recusa: %+v (%v)", pB8Depois, err)
	}
}

// TestR4MatrizSeteClassesRedesenho cobre integralmente as 7 classes do redesenho conjunto R4:
// P2/B8 (natureza omitida na R3 após R1/R2 humanas NÃO vira legada),
// P3/B6 (vínculo ao contrato de despacho autorizado em despacho_controle),
// P6/B7 (chegada tardia na mesma rodada consolidada no mesmo lote via IncorporarTardia sem impasse),
// P4/B2 (confirmação sem reserva recusada sem avançar item),
// P7/B5 (consumo sem versão e chave futura recusados sem suprimir v2),
// P5/S4 (disputa exclusiva daemon vs espera na mesma reserva e após incerta).
func TestR4MatrizSeteClassesRedesenho(t *testing.T) {
	// --- P2/B8: episódio humano criado em v16 NÃO é reconciliável como legado ---
	t.Run("P2_B8_humana_v16_nao_reconciliavel", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 161)
		pr := "https://github.com/BasisTI/orq/pull/301"
		var esc string
		for r := 1; r <= 3; r++ {
			res, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "escopo_r4", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaHumana,
			})
			if err != nil {
				t.Fatal(err)
			}
			if r == 3 {
				esc = res.Avaliacao.DecisaoUnica.EscaladaCodigo
				if res.Avaliacao.DecisaoUnica.OrigemLegada {
					t.Fatal("B8/R4: episódio novo criado em v16 jamais pode receber origem_legada=true")
				}
			}
		}
		reg, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Humana (" + esc + ")", Autor: "coord",
			Detalhe: pr + " " + esc + " escopo_r4", Opcoes: opcoesEpisodio("escopo_r4"), Slug: "humana-r4",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{
			PRURL: pr, ClasseCausa: "escopo_r4", EscaladaCodigo: &esc, PendenciaChave: &reg.Pendencia.Chave,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
			OpID: "reconc-r4-humana", Rodada: 3, PRURL: pr, Motivo: "tentativa indevida",
			Itens: []ItemReconciliacao{{EscaladaCodigo: esc, PendenciaChave: reg.Pendencia.Chave, RespostaVersaoEsperada: 0}},
		}); err == nil || output.AsError(err).Code != "decisao_humana_genuina" {
			t.Fatalf("B8/R4: esperava decisao_humana_genuina, veio %v", err)
		}
		p, err := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: reg.Pendencia.Numero})
		if err != nil || !p.Aberta {
			t.Fatalf("B8/R4: pendência humana deve permanecer aberta: %+v (%v)", p, err)
		}
	})

	// --- P3/B6: despacho autorizado claude-sonnet-4 barra redesenho declarando gemini sem troca ---
	t.Run("P3_B6_vinculo_despacho_autorizado", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 162)
		pr := "https://github.com/BasisTI/orq/pull/302"
		resCap, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-b6-r4", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3Impl := ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 3,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "claude-impl", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude"},
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resCap.ID, cR3Impl, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resCap.ID, cR3Impl, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "cls_b6", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Declarar gemini sem troca comprovada quando despacho autorizou claude -> RECUSADO!
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_b6"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err == nil || output.AsError(err).Code != "executor_nao_autorizado_no_despacho" {
			t.Fatalf("B6/R4: esperava executor_nao_autorizado_no_despacho, veio %v", err)
		}
		// Declarar o par autorizado (claude-sonnet-4 + gpt-6.3-astra) -> ACEITO!
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_b6"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatalf("B6/R4: par autorizado deveria passar: %v", err)
		}
	})

	// --- P6/B7: chegada tardia de B após A na mesma R3 consolidada no MESMO lote sem impasse ---
	t.Run("P6_B7_entrega_tardia_sem_impasse", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 163)
		pr := "https://github.com/BasisTI/orq/pull/303"
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: fmt.Sprintf("a%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		red1, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a"}, ClassesEsperadas: []string{"caso_a"},
			Causa: "cA", RegraComportamento: "rA", MudancaProposta: "mA", Evidencias: "eA",
			ControlesValidos: "vA", ControlesInvalidos: "iA", Regressoes: "regA",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil {
			t.Fatal(err)
		}
		// B chega tardiamente na mesma R3!
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "caso_b", Severidade: "bloqueante", Variante: fmt.Sprintf("b%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Segundo redesenho isolado [caso_b] sem IncorporarTardia continua barrado!
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_b"},
			Causa: "cB", RegraComportamento: "rB", MudancaProposta: "mB", Evidencias: "eB",
			ControlesValidos: "vB", ControlesInvalidos: "iB", Regressoes: "regB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err == nil || output.AsError(err).Code != "transicao_tecnica_ja_registrada_na_rodada" {
			t.Fatalf("B7/R4: segundo lote isolado deveria falhar, veio %v", err)
		}
		// IncorporarTardia=true com conjunto completo [caso_a, caso_b] consolida no MESMO LoteID!
		redInc, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			IncorporarTardia: true,
			Causa:            "cAB", RegraComportamento: "rAB", MudancaProposta: "mAB", Evidencias: "eAB",
			ControlesValidos: "vAB", ControlesInvalidos: "iAB", Regressoes: "regAB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil || redInc.Replay || redInc.LoteID != red1.LoteID || len(redInc.Episodios) != 2 {
			t.Fatalf("B7/R4: incorporação tardia deveria consolidar no mesmo lote %s: %+v (%v)", red1.LoteID, redInc, err)
		}
		// Replay idêntico da incorporação devolve Replay=true!
		redRep, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			IncorporarTardia: true,
			Causa:            "cAB", RegraComportamento: "rAB", MudancaProposta: "mAB", Evidencias: "eAB",
			ControlesValidos: "vAB", ControlesInvalidos: "iAB", Regressoes: "regAB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil || !redRep.Replay || redRep.LoteID != red1.LoteID {
			t.Fatalf("B7/R4: replay da incorporação deveria retornar Replay=true no mesmo lote: %+v (%v)", redRep, err)
		}
	})

	// --- P4/B2 + P7/B5 + P5/S4: confirmação sem reserva, chave futura, disputa daemon vs espera ---
	t.Run("P4_P5_P7_avisos_reserva_versao_e_disputa", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 164)
		reg, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote R4", Autor: "coord", Detalhe: "det", Slug: "lote-r4-av",
			Lote:  &LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/304", Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("a")}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef := refs.Pend{US: us, Numero: reg.Pendencia.Numero}
		p1, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
			Por: "cedric", Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		chA1 := ChaveAvisoEntrega{
			Chave:       ChaveDuravelAviso(Aviso{Tipo: AvisoResposta, Pendencia: p1, Coordenador: p1.Coordenador}),
			OndaID:      p1.OndaID,
			Projeto:     us.Projeto,
			Ref:         us.Ref,
			Coordenador: p1.Coordenador,
			TipoEfeito:  TipoEfeitoRespostaItem,
			Referencia:  p1.Chave,
			Versao:      p1.RespostaVersao,
			TipoAviso:   AvisoResposta,
			PendNumero:  p1.Numero,
			ItensVersao: map[string]int{"a": 1},
		}
		// P4/B2: confirmar SEM reserva prévia falha com reserva_inexistente e NÃO avança avisada_versao!
		if err := s.ConfirmarEntregaAvisos(ctx, "daemon-B", []ChaveAvisoEntrega{chA1}, StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "reserva_inexistente" {
			t.Fatalf("B2/R4: confirmação sem reserva deveria falhar com reserva_inexistente, veio %v", err)
		}
		pCheck, _ := s.VerPendencia(ctx, &coord, pRef)
		if pCheck.Itens[0].AvisadaVersao != 0 {
			t.Fatalf("B2/R4: confirmação sem reserva avançou avisada_versao=%d", pCheck.Itens[0].AvisadaVersao)
		}
		// P7/B5: consumir versão futura a=2 estando em v1 falha com versao_inexistente!
		chFutura := chA1
		chFutura.Chave = "aviso:" + p1.Coordenador + ":resposta_item:" + p1.Chave + ":a:v2"
		chFutura.ItensVersao = map[string]int{"a": 2}
		if err := s.ConsumirAviso(ctx, chFutura, "espera"); err == nil || output.AsError(err).Code != "versao_inexistente" {
			t.Fatalf("B5/R4: chave futura a=2 em v1 deveria falhar com versao_inexistente, veio %v", err)
		}
		// P7/B5: consumir resposta de lote SEM ItensVersao falha com uso!
		chSemVer := chA1
		chSemVer.ItensVersao = nil
		if err := s.ConsumirAviso(ctx, chSemVer, "espera"); err == nil || output.AsError(err).Code != "uso" {
			t.Fatalf("B5/R4: consumo sem versão deveria falhar com uso, veio %v", err)
		}
		// P5/S4: daemon-1 reserva A:v1 -> espera tenta consumir A:v1 -> recusado com aviso_reservado_em_curso!
		if res, err := s.ReservarAvisos(ctx, "daemon-1", []ChaveAvisoEntrega{chA1}); err != nil || len(res) != 1 {
			t.Fatalf("S4/R4 reserva: %v", err)
		}
		if err := s.ConsumirAviso(ctx, chA1, "espera"); err == nil || output.AsError(err).Code != "aviso_reservado_em_curso" {
			t.Fatalf("S4/R4: espera não pode roubar reserva ativa do daemon (esperava aviso_reservado_em_curso, veio %v)", err)
		}
		// daemon-1 conclui entrega -> espera tenta novamente -> recusado com aviso_ja_reivindicado!
		if err := s.ConfirmarEntregaAvisos(ctx, "daemon-1", []ChaveAvisoEntrega{chA1}, StatusAvisoEntregue, ""); err != nil {
			t.Fatalf("S4/R4 confirmar entrega: %v", err)
		}
		if err := s.ConsumirAviso(ctx, chA1, "espera"); err == nil || output.AsError(err).Code != "aviso_ja_reivindicado" {
			t.Fatalf("S4/R4: espera não pode reivindicar aviso já entregue (esperava aviso_ja_reivindicado, veio %v)", err)
		}
	})
}

// TestR5MatrizSeteVariantes cobre integralmente as 7 variantes comprovadas na revisão R4:
// P1 (lote divergente pelo mesmo slug recusado na Store),
// P2 (legada migrada 29->30 sem auditoria técnica recusada; ambígua/humana recusada; auditada aceita),
// P3 (troca_executor sem contrato autorizado recusada sem gastar tentativa nem autorizar outra classe),
// P4 (confirmação da reserva A:v1 com mapa adulterado para A:v2 recusada com chave_aviso_divergente),
// P5 (sobreposição A reservada pelo daemon + A+B pela espera recusada; B isolada aceita),
// P6 (ordem invertida em ClassesEsperadas devolve replay=true; causa alterada sem classe nova recusada;
//
//	entrega tardia de B na análise independente consolidada na mesma rodada via IncorporarTardia),
//
// P7 (chave futura B:v2 com mapa B:v1 recusada com chave_aviso_divergente sem suprimir v2).
func TestR5MatrizSeteVariantes(t *testing.T) {
	// --- P1: lote divergente pelo mesmo slug é recusado com lote_divergente na Store ---
	t.Run("P1_lote_divergente_mesmo_slug", func(t *testing.T) {
		s, ctx, _, _, us := prepararAmbienteRetomada(t, 165)
		pr := "https://github.com/BasisTI/orq/pull/401"
		if _, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Escopo", Autor: "coord", Detalhe: "det", Slug: "lote-401-r1",
			Lote:  &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{{Codigo: "a", Titulo: "Escopo", Efeito: "e1", Recomendacao: "r1", Opcoes: opcoesEpisodio("a")}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Alterada", Autor: "coord", Detalhe: "det", Slug: "lote-401-r1",
			Lote:  &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{{Codigo: "a", Titulo: "Alterada", Efeito: "e2", Recomendacao: "r1", Opcoes: opcoesEpisodio("a")}},
		}); err == nil || output.AsError(err).Code != "lote_divergente" {
			t.Fatalf("P1/R5: esperava lote_divergente ao reenviar mesmo slug com conteúdo divergente, veio %v", err)
		}
	})

	// --- P2: legada migrada 29->30 sem auditoria técnica ou classificada humana_genuina/ambigua é recusada ---
	t.Run("P2_B8_auditoria_tecnica_legada", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 166)
		pr := "https://github.com/BasisTI/orq/pull/402"
		var esc1, esc2 string
		for idx, cl := range []string{"tec_leg", "escopo_produto"} {
			for r := 1; r <= 3; r++ {
				res, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
					Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaHumana,
				})
				if err != nil {
					t.Fatal(err)
				}
				if r == 3 {
					if idx == 0 {
						esc1 = res.Avaliacao.DecisaoUnica.EscaladaCodigo
					} else {
						esc2 = res.Avaliacao.DecisaoUnica.EscaladaCodigo
					}
				}
			}
		}
		reg1, _ := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Tec (" + esc1 + ")", Autor: "coord", Detalhe: pr + " " + esc1 + " tec_leg",
			Opcoes: opcoesEpisodio("tec_leg"), Slug: "p2-tec",
		})
		reg2, _ := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Escopo produto (" + esc2 + ")", Autor: "coord", Detalhe: pr + " " + esc2 + " escopo_produto",
			Opcoes: opcoesEpisodio("escopo_produto"), Slug: "p2-prod",
		})
		_, _ = s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{PRURL: pr, ClasseCausa: "tec_leg", EscaladaCodigo: &esc1, PendenciaChave: &reg1.Pendencia.Chave})
		_, _ = s.RegistrarDecisaoClasse(ctx, &coord, us, DecisaoClasse{PRURL: pr, ClasseCausa: "escopo_produto", EscaladaCodigo: &esc2, PendenciaChave: &reg2.Pendencia.Chave})
		// Simula estado migrado 29->30 (origem_legada=TRUE, elegibilidade_tecnica='pendente_auditoria').
		if err := s.escrever(ctx, func(tx *tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao SET origem_legada = TRUE, elegibilidade_tecnica = 'pendente_auditoria' WHERE projeto = ? AND ref = ?`, us.Projeto, us.Ref)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		// Sem auditoria técnica -> recusado com elegibilidade_tecnica_nao_auditada!
		if _, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
			OpID: "op-sem-aud", Rodada: 3, PRURL: pr, Motivo: "corrigir",
			Itens: []ItemReconciliacao{{EscaladaCodigo: esc2, PendenciaChave: reg2.Pendencia.Chave, RespostaVersaoEsperada: 0}},
		}); err == nil || output.AsError(err).Code != "elegibilidade_tecnica_nao_auditada" {
			t.Fatalf("P2/R5: legada sem auditoria deveria falhar com elegibilidade_tecnica_nao_auditada, veio %v", err)
		}
		// Classifica esc1 como tecnica_confirmada e esc2 como humana_genuina -> esc2 continua recusada, esc1 passa!
		if _, err := s.AuditarLegadaTecnica(ctx, &coord, us, AuditoriaLegada{
			PRURL: pr, EscaladaCodigo: esc1, Classificacao: ElegibilidadeTecnicaConfirmada, Evidencia: "defeito técnico puro de lock",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AuditarLegadaTecnica(ctx, &coord, us, AuditoriaLegada{
			PRURL: pr, EscaladaCodigo: esc2, Classificacao: ElegibilidadeHumanaGenuina, Evidencia: "autorização de produto pendente",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
			OpID: "op-mista-hum", Rodada: 3, PRURL: pr, Motivo: "corrigir",
			Itens: []ItemReconciliacao{
				{EscaladaCodigo: esc1, PendenciaChave: reg1.Pendencia.Chave, RespostaVersaoEsperada: 0},
				{EscaladaCodigo: esc2, PendenciaChave: reg2.Pendencia.Chave, RespostaVersaoEsperada: 0},
			},
		}); err == nil || output.AsError(err).Code != "elegibilidade_tecnica_nao_auditada" {
			t.Fatalf("P2/R5: seleção com humana_genuina deveria abortar inteira, veio %v", err)
		}
		resOk, err := s.ReconciliarClassesTecnicas(ctx, &coord, us, PedidoReconciliacaoTecnica{
			OpID: "op-so-tec", Rodada: 3, PRURL: pr, Motivo: "consolidação técnica auditada",
			Itens: []ItemReconciliacao{{EscaladaCodigo: esc1, PendenciaChave: reg1.Pendencia.Chave, RespostaVersaoEsperada: 0}},
		})
		if err != nil || len(resOk.Reconciliados) != 1 {
			t.Fatalf("P2/R5: reconciliação somente da técnica auditada deveria passar: %+v (%v)", resOk, err)
		}
		p2, _ := s.VerPendencia(ctx, &coord, refs.Pend{US: us, Numero: reg2.Pendencia.Numero})
		if !p2.Aberta {
			t.Fatal("P2/R5: pendência humana_genuina deveria permanecer aberta")
		}
	})

	// --- P3: troca_executor sem contrato autorizado em despacho_controle falha sem gastar tentativa ---
	t.Run("P3_B6_troca_sem_contrato_autorizado", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 167)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/403"
		resCap, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-p3-r5", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3Impl := ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 3,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "claude-impl", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude"},
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resCap.ID, cR3Impl, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resCap.ID, cR3Impl, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "cls_a", Severidade: "bloqueante", Variante: fmt.Sprintf("a%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_a"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "cls_a", Severidade: "bloqueante", Variante: "a4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		// Tentativa de troca autodeclarada para gemini SEM contrato em despacho_controle -> RECUSADA!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "troca_sem_contrato_autorizado" {
			t.Fatalf("P3/R5: troca sem contrato deveria falhar com troca_sem_contrato_autorizado, veio %v", err)
		}
		// Registra contrato autorizado de implementação R4 para gemini -> agora troca_executor passa!
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resCap.ID, Geracao: resCap.Geracao, Motivo: "troca autorizada", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resCap.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resCap2, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-p3-r5-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4P3 := ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 4,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini"},
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resCap2.ID, cR4P3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resCap2.ID, cR4P3, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err != nil {
			t.Fatalf("P3/R5: troca com contrato autorizado deveria passar: %v", err)
		}
	})

	// --- P6: ordem invertida em ClassesEsperadas -> replay=true; causa divergente sem classe nova -> erro;
	//         chegada tardia de B na análise independente consolidada na mesma R4 ---
	t.Run("P6_B7_normalizacao_e_tardia_na_analise", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 168)
		pr := "https://github.com/BasisTI/orq/pull/404"
		for _, cl := range []string{"caso_a", "caso_b"} {
			for r := 1; r <= 3; r++ {
				if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
					Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("%s%d", cl, r),
					Natureza: NaturezaRecorrenciaTecnica,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		red1, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			Causa: "cAB", RegraComportamento: "rAB", MudancaProposta: "mAB", Evidencias: "eAB",
			ControlesValidos: "vAB", ControlesInvalidos: "iAB", Regressoes: "regAB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil {
			t.Fatal(err)
		}
		// Ordem invertida em ClassesEsperadas + IncorporarTardia=true -> Replay=true!
		redInv, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_b", "caso_a"}, ClassesEsperadas: []string{"caso_b", "caso_a"},
			IncorporarTardia: true,
			Causa:            "cAB", RegraComportamento: "rAB", MudancaProposta: "mAB", Evidencias: "eAB",
			ControlesValidos: "vAB", ControlesInvalidos: "iAB", Regressoes: "regAB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil || !redInv.Replay || redInv.LoteID != red1.LoteID {
			t.Fatalf("P6/R5: ordem invertida deveria devolver Replay=true no mesmo lote: %+v (%v)", redInv, err)
		}
		// Causa diferente sem nenhuma classe nova -> recusado com redesenho_divergente_sem_classe_nova!
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			IncorporarTardia: true,
			Causa:            "CAUSA_ALTERADA", RegraComportamento: "rAB", MudancaProposta: "mAB", Evidencias: "eAB",
			ControlesValidos: "vAB", ControlesInvalidos: "iAB", Regressoes: "regAB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err == nil || output.AsError(err).Code != "redesenho_divergente_sem_classe_nova" {
			t.Fatalf("P6/R5: causa divergente sem classe nova deveria falhar com redesenho_divergente_sem_classe_nova, veio %v", err)
		}
		// R4: caso_a reaparece e registra análise independente; depois caso_b chega tardiamente na R4!
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: "a4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"caso_a"}, Modo: EstagioAnaliseIndependente,
			ResultadoAnalise: "diag A", RevisorFamilia: "gpt", FamiliasDelta: []string{"gemini"},
			Responsavel: "coord", ProximaAcao: "corrigir A",
		}); err != nil {
			t.Fatal(err)
		}
		// caso_b chega tardiamente na mesma R4!
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "caso_b", Severidade: "bloqueante", Variante: "b4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		// IncorporarTardia=true na análise consolida [caso_a, caso_b] na R4 sem duplicar tentativas de caso_a!
		escInc, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_b", "caso_a"},
			IncorporarTardia: true, Modo: EstagioAnaliseIndependente,
			ResultadoAnalise: "diag A+B", RevisorFamilia: "gpt", FamiliasDelta: []string{"gemini"},
			Responsavel: "coord", ProximaAcao: "corrigir A+B",
		})
		if err != nil || len(escInc) != 2 {
			t.Fatalf("P6/R5: incorporação tardia na análise deveria consolidar A+B na R4: %+v (%v)", escInc, err)
		}
		for _, ep := range escInc {
			if ep.TentativasPosRedesenho != 1 {
				t.Fatalf("P6/R5: cada classe deve ter exatamente 1 tentativa pós-redesenho, %s tem %d", ep.ClasseCausa, ep.TentativasPosRedesenho)
			}
		}
	})

	// --- P4 + P5 + P7: chave/mapa adulterados, sobreposição A vs A+B e B isolada ---
	t.Run("P4_P5_P7_chaves_por_item_e_coerencia", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 169)
		reg, err := s.RegistrarPendencia(ctx, NovaPendencia{
			US: us, Tipo: "decisao", Titulo: "Lote R5", Autor: "coord", Detalhe: "det", Slug: "lote-r5-av",
			Lote: &LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/405", Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{
				{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("a")},
				{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: opcoesEpisodio("b")},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef := refs.Pend{US: us, Numero: reg.Pendencia.Numero}
		pA1, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
			Por: "cedric", Itens: []RespostaItem{{Codigo: "a", Opcao: intPtr(1)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		chA1 := ChaveAvisoEntrega{
			Chave:       ChaveDuravelAviso(Aviso{Tipo: AvisoResposta, Pendencia: pA1, Coordenador: pA1.Coordenador}),
			OndaID:      pA1.OndaID,
			Projeto:     us.Projeto,
			Ref:         us.Ref,
			Coordenador: pA1.Coordenador,
			TipoEfeito:  TipoEfeitoRespostaItem,
			Referencia:  pA1.Chave,
			Versao:      pA1.RespostaVersao,
			TipoAviso:   AvisoResposta,
			PendNumero:  pA1.Numero,
			ItensVersao: map[string]int{"a": 1},
		}
		// Daemon reserva A:v1
		if res, err := s.ReservarAvisos(ctx, "daemon-1", []ChaveAvisoEntrega{chA1}); err != nil || len(res) != 1 {
			t.Fatalf("reserva A:v1: %v", err)
		}
		// P4/B2: confirmação de A:v1 com mapa adulterado para a=2 falha com chave_aviso_divergente!
		chAdulterado := chA1
		chAdulterado.ItensVersao = map[string]int{"a": 2}
		if err := s.ConfirmarEntregaAvisos(ctx, "daemon-1", []ChaveAvisoEntrega{chAdulterado}, StatusAvisoEntregue, ""); err == nil || output.AsError(err).Code != "chave_aviso_divergente" {
			t.Fatalf("P4/R5: mapa adulterado na confirmação deveria falhar com chave_aviso_divergente, veio %v", err)
		}
		// B:v1 chega enquanto A:v1 ainda está reservada pelo daemon-1!
		pAB, err := s.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
			Por: "cedric", Itens: []RespostaItem{{Codigo: "b", Opcao: intPtr(1)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		// P7/B5: chave futura B:v2 com mapa b=1 falha com chave_aviso_divergente!
		chB2Mapa1 := ChaveAvisoEntrega{
			Chave:       "aviso:" + pAB.Coordenador + ":resposta_item:" + pAB.Chave + ":b:v2",
			OndaID:      pAB.OndaID,
			Projeto:     us.Projeto,
			Ref:         us.Ref,
			Coordenador: pAB.Coordenador,
			TipoEfeito:  TipoEfeitoRespostaItem,
			Referencia:  pAB.Chave,
			Versao:      pAB.RespostaVersao,
			TipoAviso:   AvisoResposta,
			PendNumero:  pAB.Numero,
			ItensVersao: map[string]int{"b": 1},
		}
		if err := s.ConsumirAviso(ctx, chB2Mapa1, "espera"); err == nil || output.AsError(err).Code != "chave_aviso_divergente" {
			t.Fatalf("P7/R5: chave futura B:v2 com mapa b=1 deveria falhar com chave_aviso_divergente, veio %v", err)
		}
		// P5/S4: espera tenta consumir A:v1+B:v1 enquanto A:v1 está reservada pelo daemon-1 -> recusado com aviso_reservado_em_curso!
		chAB := ChaveAvisoEntrega{
			Chave:       "aviso:" + pAB.Coordenador + ":resposta_item:" + pAB.Chave + ":a:v1,b:v1",
			OndaID:      pAB.OndaID,
			Projeto:     us.Projeto,
			Ref:         us.Ref,
			Coordenador: pAB.Coordenador,
			TipoEfeito:  TipoEfeitoRespostaItem,
			Referencia:  pAB.Chave,
			Versao:      pAB.RespostaVersao,
			TipoAviso:   AvisoResposta,
			PendNumero:  pAB.Numero,
			ItensVersao: map[string]int{"a": 1, "b": 1},
		}
		if err := s.ConsumirAviso(ctx, chAB, "espera"); err == nil || output.AsError(err).Code != "aviso_reservado_em_curso" {
			t.Fatalf("P5/R5: espera não pode consumir A+B com A reservada pelo daemon (veio %v)", err)
		}
		// Mas consumir B:v1 isoladamente funciona sem tocar em A:v1!
		chB1 := ChaveAvisoEntrega{
			Chave:       "aviso:" + pAB.Coordenador + ":resposta_item:" + pAB.Chave + ":b:v1",
			OndaID:      pAB.OndaID,
			Projeto:     us.Projeto,
			Ref:         us.Ref,
			Coordenador: pAB.Coordenador,
			TipoEfeito:  TipoEfeitoRespostaItem,
			Referencia:  pAB.Chave,
			Versao:      pAB.RespostaVersao,
			TipoAviso:   AvisoResposta,
			PendNumero:  pAB.Numero,
			ItensVersao: map[string]int{"b": 1},
		}
		if err := s.ConsumirAviso(ctx, chB1, "espera"); err != nil {
			t.Fatalf("P5/R5: consumir B:v1 isolada deveria passar: %v", err)
		}
		// E daemon-1 confirma A:v1 com sucesso!
		if err := s.ConfirmarEntregaAvisos(ctx, "daemon-1", []ChaveAvisoEntrega{chA1}, StatusAvisoEntregue, ""); err != nil {
			t.Fatalf("P5/R5: daemon-1 confirmar A:v1 deveria passar: %v", err)
		}
	})
}

// TestR6MatrizQuatroClasses cobre integralmente as variantes R6 de P3 (contrato substituído vs vigente
// em ambas as ordens) e P6 (preservação da evidência original de A e resultado de análise original de A
// ao ampliar com --incorporar-tardia para B).
func TestR6MatrizQuatroClasses(t *testing.T) {
	// --- P3: contrato de origem/substituído (Claude R3) recusado mesmo com Gemini R4 vigente;
	//         sem gastar tentativa; depois Gemini R4 passa! ---
	t.Run("P3_B6_contrato_substituido_recusado_e_vigente_aceito", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 170)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/501"
		resR3, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-r6-p3-1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3R6 := ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 3,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "claude-impl", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude"},
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resR3.ID, cR3R6, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR3.ID, cR3R6, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "cls_p3", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_p3"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "cls_p3", Severidade: "bloqueante", Variante: "v4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		// Libera R3 e registra contrato VIGENTE R4 para Gemini!
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR3.ID, Geracao: resR3.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR3.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resR4, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "res-r6-p3-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4R6 := ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: 4,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini"},
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resR4.ID, cR4R6, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4.ID, cR4R6, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini",
		}); err != nil {
			t.Fatal(err)
		}
		// Solicitar troca para o próprio Claude da R3 (contrato substituído!) -> RECUSADO sem gastar tentativa!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_p3"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "claude-sonnet-4", NovoExecutorFamilia: "claude",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "troca_sem_contrato_autorizado" {
			t.Fatalf("P3/R6: contrato substituído Claude R3 deveria ser recusado com troca_sem_contrato_autorizado, veio %v", err)
		}
		// Em seguida, solicitar troca para Gemini R4 (vigente) -> ACEITO (tentativa não foi gasta)!
		if resTroca, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_p3"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err != nil || len(resTroca) != 1 || resTroca[0].TentativasPosRedesenho != 1 {
			t.Fatalf("P3/R6: troca para contrato vigente Gemini R4 deveria passar com 1 tentativa: %+v (%v)", resTroca, err)
		}
	})

	// --- P6: ampliar com IncorporarTardia PRESERVA evidência original de A no redesenho e
	//         resultado original de A na análise independente! ---
	t.Run("P6_B7_preserva_evidencia_e_resultado_anterior", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 171)
		pr := "https://github.com/BasisTI/orq/pull/502"
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: fmt.Sprintf("a%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		redA, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a"}, ClassesEsperadas: []string{"caso_a"},
			Causa: "cA", RegraComportamento: "rA", MudancaProposta: "mA", Evidencias: "originalA",
			ControlesValidos: "vA", ControlesInvalidos: "iA", Regressoes: "regA",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "caso_b", Severidade: "bloqueante", Variante: fmt.Sprintf("b%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		redAB, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			IncorporarTardia: true,
			Causa:            "cB", RegraComportamento: "rB", MudancaProposta: "mB", Evidencias: "apenasB",
			ControlesValidos: "vB", ControlesInvalidos: "iB", Regressoes: "regB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil || redAB.Replay || redAB.LoteID != redA.LoteID {
			t.Fatalf("P6/R6 incorporação redesenho falhou: %+v (%v)", redAB, err)
		}
		// Confere nos dados persistidos que A PRESERVOU "originalA" e B gravou "apenasB"!
		relR, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us, PRURL: pr})
		if err != nil {
			t.Fatal(err)
		}
		for _, dec := range relR.Decisoes {
			if dec.ClasseCausa == "caso_a" && (dec.RedesenhoJSON == nil || !contains(*dec.RedesenhoJSON, "originalA")) {
				t.Fatalf("P6/R6: caso_a perdeu evidência originalA após incorporação de B: %v", dec.RedesenhoJSON)
			}
			if dec.ClasseCausa == "caso_b" && (dec.RedesenhoJSON == nil || !contains(*dec.RedesenhoJSON, "apenasB")) {
				t.Fatalf("P6/R6: caso_b deveria ter gravado apenasB: %v", dec.RedesenhoJSON)
			}
		}
		// Replay com ordem invertida [caso_b, caso_a] devolve Replay=true!
		redRep, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"caso_b", "caso_a"}, ClassesEsperadas: []string{"caso_b", "caso_a"},
			IncorporarTardia: true,
			Causa:            "cB", RegraComportamento: "rB", MudancaProposta: "mB", Evidencias: "apenasB",
			ControlesValidos: "vB", ControlesInvalidos: "iB", Regressoes: "regB",
			ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		if err != nil || !redRep.Replay {
			t.Fatalf("P6/R6 replay após preservação deveria retornar Replay=true: %+v (%v)", redRep, err)
		}
		// Repete o mesmo controle na análise independente R4!
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "caso_a", Severidade: "bloqueante", Variante: "a4", Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"caso_a"}, Modo: EstagioAnaliseIndependente,
			ResultadoAnalise: "originalA", RevisorFamilia: "gpt", FamiliasDelta: []string{"gemini"},
			Responsavel: "coord", ProximaAcao: "corrigir",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "caso_b", Severidade: "bloqueante", Variante: "b4", Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"caso_a", "caso_b"}, ClassesEsperadas: []string{"caso_a", "caso_b"},
			IncorporarTardia: true, Modo: EstagioAnaliseIndependente,
			ResultadoAnalise: "apenasB", RevisorFamilia: "gpt", FamiliasDelta: []string{"gemini"},
			Responsavel: "coord", ProximaAcao: "corrigir",
		}); err != nil {
			t.Fatal(err)
		}
		relA, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us, PRURL: pr})
		if err != nil {
			t.Fatal(err)
		}
		for _, dec := range relA.Decisoes {
			if dec.ClasseCausa == "caso_a" && (dec.EscaladaTecnicaJSON == nil || !contains(*dec.EscaladaTecnicaJSON, "originalA")) {
				t.Fatalf("P6/R6: caso_a perdeu ResultadoAnalise originalA após incorporação de B: %v", dec.EscaladaTecnicaJSON)
			}
			if dec.ClasseCausa == "caso_b" && (dec.EscaladaTecnicaJSON == nil || !contains(*dec.EscaladaTecnicaJSON, "apenasB")) {
				t.Fatalf("P6/R6: caso_b deveria ter gravado apenasB: %v", dec.EscaladaTecnicaJSON)
			}
		}
	})
}

// TestR7P8TrocaComDivergenciaERecuperacao reproduz TestQADivergente e TestQAEsperadoBloqueado
// (inclusive em lote), comprova a preservação da tentativa na recusa, a recuperação legítima após
// reconciliação positiva (na mesma reserva ou em nova reserva da rodada), a preservação de
// TestQALiberado e dos controles de troca substituída/fictícia, e que a recorrência técnica
// não gera pendência humana.
func TestR7P8TrocaComDivergenciaERecuperacao(t *testing.T) {
	contratoImpl := func(us refs.US, rodada int, alias, harness, modelo, familia string) ContratoDespacho {
		return ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: rodada,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: alias, Harness: harness, Modelo: modelo, Familia: familia},
		}
	}

	t.Run("TestQADivergente_e_recuperacao_mesma_reserva", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 172)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/601"

		resR3, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-res-1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3 := contratoImpl(us, 3, "claude-impl", "claude", "claude-sonnet-4", "claude")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR3.ID, cR3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR3.ID, cR3, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "cls_a", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_a"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "cls_a", Severidade: "bloqueante", Variante: "v4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR3.ID, Geracao: resR3.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR3.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resR4, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-res-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4 := contratoImpl(us, 4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR4.ID, cR4, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		// Conferência negativa: observou gemini-3-pro em vez de gemini-4-neon-medium.
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4.ID, cR4, IdentidadeObservada{
			PaneID: "wA:p10", Harness: "agy", Modelo: "gemini-3-pro", Familia: "gemini",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7: esperava divergencia_modelo na conferência, veio %v", err)
		}
		// TestQADivergente: pedir troca_executor para o modelo observado divergente -> RECUSADO sem gastar tentativa!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-3-pro", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7/TestQADivergente: esperava divergencia_modelo, veio %v", err)
		}
		// TestQAEsperadoBloqueado: pedir troca_executor para o modelo esperado com divergência aberta -> RECUSADO sem gastar tentativa!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7/TestQAEsperadoBloqueado: esperava divergencia_modelo, veio %v", err)
		}
		// Estado e contagem persistidos preservados intactos!
		relAntes, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us, PRURL: pr})
		if err != nil {
			t.Fatal(err)
		}
		if len(relAntes.Decisoes) != 1 || relAntes.Decisoes[0].Estagio != EstagioAnalisePendente || relAntes.Decisoes[0].TentativasPosRedesenho != 0 {
			t.Fatalf("R7: recusa deveria preservar estagio=analise_pendente e tentativas=0, veio %+v", relAntes.Decisoes)
		}
		// Reconciliação positiva na mesma reserva -> agora troca_executor legítima passa UMA vez!
		if resConf, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4.ID, cR4, IdentidadeObservada{
			PaneID: "wA:p10", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini",
		}); err != nil || resConf.Divergencia || !resConf.Conferido {
			t.Fatalf("R7: reconciliação positiva deveria passar: %+v (%v)", resConf, err)
		}
		resTroca, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		})
		if err != nil || len(resTroca) != 1 || resTroca[0].Estagio != EstagioTrocaExecutor || resTroca[0].TentativasPosRedesenho != 1 {
			t.Fatalf("R7: troca legítima após reconciliação deveria passar com 1 tentativa: %+v (%v)", resTroca, err)
		}
		// Recorrência técnica e recuperação não abriram nenhuma pendência humana!
		pends, err := s.ListarPendencias(ctx, FiltroPendencias{Projeto: us.Projeto})
		if err != nil {
			t.Fatal(err)
		}
		if len(pends) != 0 {
			t.Fatalf("R7: recorrência técnica não deveria criar pendência humana, encontrou %d", len(pends))
		}
	})

	t.Run("TestQAEsperadoBloqueado_em_lote_e_nova_reserva", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 173)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/602"

		resR3, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-lote-1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3 := contratoImpl(us, 3, "claude-impl", "claude", "claude-sonnet-4", "claude")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR3.ID, cR3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR3.ID, cR3, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for _, cl := range []string{"cls_a", "cls_b"} {
			for r := 1; r <= 3; r++ {
				if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
					Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("%s%d", cl, r),
					Natureza: NaturezaRecorrenciaTecnica,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_a", "cls_b"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		for _, cl := range []string{"cls_a", "cls_b"} {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: 4, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: cl + "4",
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR3.ID, Geracao: resR3.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR3.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resR4a, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-lote-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4 := contratoImpl(us, 4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR4a.ID, cR4, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4a.ID, cR4, IdentidadeObservada{
			PaneID: "wA:p11", Harness: "agy", Modelo: "gemini-3-pro", Familia: "gemini",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7 lote: esperava divergencia_modelo, veio %v", err)
		}
		// Em lote [cls_a, cls_b], pedido do esperado bloqueia antes de qualquer efeito!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a", "cls_b"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar lote",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7 lote: esperava divergencia_modelo, veio %v", err)
		}
		// Liberar reserva divergente e abrir nova reserva SEM conferir NÃO libera a troca!
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR4a.ID, Geracao: resR4a.Geracao, Motivo: "encerrar pane divergente", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR4a.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resR4b, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-lote-3", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarDespacho(ctx, &coord, resR4b.ID, cR4, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a", "cls_b"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar lote",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R7 lote: nova reserva sem conferência positiva deveria continuar bloqueada por divergencia_modelo, veio %v", err)
		}
		// Conferência positiva na nova reserva reconcilia resolvido_em e libera o lote UMA vez!
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4b.ID, cR4, IdentidadeObservada{
			PaneID: "wA:p12", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini",
		}); err != nil {
			t.Fatalf("R7 lote: conferência positiva em nova reserva falhou: %v", err)
		}
		resLote, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_a", "cls_b"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar lote",
		})
		if err != nil || len(resLote) != 2 {
			t.Fatalf("R7 lote: troca após reconciliação positiva deveria passar: %+v (%v)", resLote, err)
		}
		for _, ep := range resLote {
			if ep.Estagio != EstagioTrocaExecutor || ep.TentativasPosRedesenho != 1 {
				t.Fatalf("R7 lote: cada classe deveria estar em troca_executor com 1 tentativa: %+v", ep)
			}
		}
	})

	t.Run("TestQALiberado_preservado_e_controles_substituida_ficticia", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 174)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/603"

		resR3, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-lib-1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3 := contratoImpl(us, 3, "claude-impl", "claude", "claude-sonnet-4", "claude")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR3.ID, cR3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR3.ID, cR3, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: r, PRURL: pr, ClasseCausa: "cls_lib", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"cls_lib"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
			Rodada: 4, PRURL: pr, ClasseCausa: "cls_lib", Severidade: "bloqueante", Variante: "v4",
			Natureza: NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatal(err)
		}
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR3.ID, Geracao: resR3.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR3.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resR4, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r7-lib-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4Lib := contratoImpl(us, 4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini")
		if _, err := s.RegistrarDespacho(ctx, &coord, resR4.ID, cR4Lib, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, resR4.ID, cR4Lib, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini",
		}); err != nil {
			t.Fatal(err)
		}
		// Controle de troca substituída (Claude R3) e fictícia (modelo sem contrato): recusados sem gastar tentativa!
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_lib"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "claude-sonnet-4", NovoExecutorFamilia: "claude",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "troca_sem_contrato_autorizado" {
			t.Fatalf("R7 controle substituída: esperava troca_sem_contrato_autorizado, veio %v", err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_lib"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-3-pro", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "troca_sem_contrato_autorizado" {
			t.Fatalf("R7 controle fictícia: esperava troca_sem_contrato_autorizado, veio %v", err)
		}
		// Liberação isolada da reserva R4 sem divergência continua preservada (TestQALiberado).
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: resR4.ID, Geracao: resR4.Geracao, Motivo: "concluido", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: resR4.Geracao}}); err != nil {
			t.Fatal(err)
		}
		resOk, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"cls_lib"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		})
		if err != nil || len(resOk) != 1 || resOk[0].TentativasPosRedesenho != 1 {
			t.Fatalf("R7 TestQALiberado: contrato R4 sem divergência deveria continuar aceito: %+v (%v)", resOk, err)
		}
	})
}

// TestR8P8ConferenciaPendenteERecuperacaoSubstituto reproduz na fronteira da Store o único
// bloqueante da R7 (troca antecipada durante conferência pendente da reserva ativa), comprovando:
//   - recusa com conferencia_pendente preservando estagio=analise_pendente e tentativas=0 (item e lote);
//   - após conferência negativa e substituição por outro modelo (claude-opus-5-5) confirmado em nova
//     reserva, tanto o caminho com pedido antecipado quanto o controle sem pedido antecipado chegam
//     à mesma troca legítima com 1 tentativa por classe;
//   - confirmação do mesmo modelo na reserva ativa libera a troca e replay idêntico preserva 1 tentativa;
//   - zero pendências humanas geradas pela recorrência técnica.
func TestR8P8ConferenciaPendenteERecuperacaoSubstituto(t *testing.T) {
	contratoImpl := func(us refs.US, rodada int, alias, harness, modelo, familia string) ContratoDespacho {
		return ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:abc",
			Status: "selecionado", Acao: "selecionar", Onda: "1", Projeto: us.Projeto, US: us.Chave(),
			Papel: "implementacao", Rodada: rodada,
			EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &ModeloContrato{Alias: alias, Harness: harness, Modelo: modelo, Familia: familia},
		}
	}

	rodarPar := func(t *testing.T, usNum int, comPedidoAntecipado bool) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, usNum)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 700+usNum)

		// R3: Sonnet confirmado + redesenho de [a, b].
		res1, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r8-res-1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR3 := contratoImpl(us, 3, "claude-impl", "claude", "claude-sonnet-5-0", "claude")
		if _, err := s.RegistrarDespacho(ctx, &coord, res1.ID, cR3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, res1.ID, cR3, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-5-0", Familia: "claude",
		}); err != nil {
			t.Fatal(err)
		}
		for _, cl := range []string{"a", "b"} {
			for r := 1; r <= 3; r++ {
				if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
					Rodada: r, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: fmt.Sprintf("%s%d", cl, r),
					Natureza: NaturezaRecorrenciaTecnica,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"a", "b"},
			Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-5-0", ExecutorFamilia: "claude",
			RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		for _, cl := range []string{"a", "b"} {
			if _, err := s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{
				Rodada: 4, PRURL: pr, ClasseCausa: cl, Severidade: "bloqueante", Variante: cl + "4",
				Natureza: NaturezaRecorrenciaTecnica,
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Libera reserva 1 e abre reserva 2 para Gemini R4 (apenas validar, SEM conferir ainda!).
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: res1.ID, Geracao: res1.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: res1.Geracao}}); err != nil {
			t.Fatal(err)
		}
		res2, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r8-res-2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4Gem := contratoImpl(us, 4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini")
		if _, err := s.RegistrarDespacho(ctx, &coord, res2.ID, cR4Gem, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if comPedidoAntecipado {
			if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
				Rodada: 4, PRURL: pr, Classes: []string{"a", "b"}, Modo: EstagioTrocaExecutor,
				NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
				RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
				Responsavel: "coord", ProximaAcao: "trocar",
			}); err == nil || output.AsError(err).Code != "conferencia_pendente" {
				t.Fatalf("R8: troca antecipada antes de conferir deveria falhar com conferencia_pendente, veio %v", err)
			}
		}
		// Estado preservado em analise_pendente com 0 tentativas em ambas as classes!
		relP, err := s.ConsultarRecorrencia(ctx, &coord, FiltroRecorrencia{US: &us, PRURL: pr})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range relP.Decisoes {
			if d.Estagio != EstagioAnalisePendente || d.TentativasPosRedesenho != 0 {
				t.Fatalf("R8: estado antes da conferência deveria ser analise_pendente/0, veio %+v", d)
			}
		}
		// Conferência negativa na reserva 2 (gemini-3-pro).
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, res2.ID, cR4Gem, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "agy", Modelo: "gemini-3-pro", Familia: "gemini",
		}); err == nil || output.AsError(err).Code != "divergencia_modelo" {
			t.Fatalf("R8: conferência negativa deveria falhar com divergencia_modelo, veio %v", err)
		}
		// Libera reserva 2 divergente e registra substituto DIFERENTE (claude-opus-5-5) na reserva 3.
		relogio = relogio.Add(2 * time.Second)
		if _, err := s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: res2.ID, Geracao: res2.Geracao, Motivo: "divergencia", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: res2.Geracao}}); err != nil {
			t.Fatal(err)
		}
		res3, err := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r8-res-3", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		if err != nil {
			t.Fatal(err)
		}
		cR4Opus := contratoImpl(us, 4, "claude-opus", "claude", "claude-opus-5-5", "claude")
		if _, err := s.RegistrarDespacho(ctx, &coord, res3.ID, cR4Opus, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, res3.ID, cR4Opus, IdentidadeObservada{
			PaneID: "wA:p9", Harness: "claude", Modelo: "claude-opus-5-5", Familia: "claude",
		}); err != nil {
			t.Fatalf("R8: conferência positiva do substituto falhou: %v", err)
		}
		// Troca legítima para o substituto claude-opus-5-5 passa UMA vez com 1 tentativa por classe!
		pedTroca := EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"a", "b"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "claude-opus-5-5", NovoExecutorFamilia: "claude",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude", "gemini"},
			Responsavel: "coord", ProximaAcao: "trocar opus",
		}
		resTroca, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, pedTroca)
		if err != nil || len(resTroca) != 2 {
			t.Fatalf("R8 (antecipado=%v): troca legítima para claude-opus-5-5 deveria passar: %+v (%v)", comPedidoAntecipado, resTroca, err)
		}
		for _, ep := range resTroca {
			if ep.Estagio != EstagioTrocaExecutor || ep.TentativasPosRedesenho != 1 {
				t.Fatalf("R8: esperava troca_executor/1, veio %+v", ep)
			}
		}
		// Replay idêntico preserva 1 tentativa; repetir Gemini anterior é recusado com troca_sem_contrato_autorizado.
		resReplay, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, pedTroca)
		if err != nil || len(resReplay) != 2 || resReplay[0].TentativasPosRedesenho != 1 || resReplay[1].TentativasPosRedesenho != 1 {
			t.Fatalf("R8: replay idêntico deveria manter 1 tentativa: %+v (%v)", resReplay, err)
		}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"a", "b"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"},
			Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "troca_sem_contrato_autorizado" {
			t.Fatalf("R8: repetir Gemini substituído deveria falhar com troca_sem_contrato_autorizado, veio %v", err)
		}
		pends, err := s.ListarPendencias(ctx, FiltroPendencias{Projeto: us.Projeto})
		if err != nil || len(pends) != 0 {
			t.Fatalf("R8: recorrência técnica não deveria criar pendência humana: len=%d err=%v", len(pends), err)
		}
	}

	t.Run("com_pedido_antecipado_recupera_substituto_diferente", func(t *testing.T) {
		rodarPar(t, 176, true)
	})
	t.Run("controle_sem_pedido_antecipado_mesmo_resultado", func(t *testing.T) {
		rodarPar(t, 177, false)
	})
	t.Run("item_unico_confirmacao_mesmo_modelo_apos_recusa_pendente", func(t *testing.T) {
		s, ctx, coord, _, us := prepararAmbienteRetomada(t, 178)
		relogio := time.Now().UTC().Add(5 * time.Second)
		s.Now = func() time.Time { return relogio }
		pr := "https://github.com/BasisTI/orq/pull/878"

		res1, _ := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r8-u1", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		cR3 := contratoImpl(us, 3, "claude-impl", "claude", "claude-sonnet-4", "claude")
		_, _ = s.RegistrarDespacho(ctx, &coord, res1.ID, cR3, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 3})
		_, _ = s.RegistrarConferenciaDespacho(ctx, &coord, res1.ID, cR3, IdentidadeObservada{PaneID: "wA:p9", Harness: "claude", Modelo: "claude-sonnet-4", Familia: "claude"})
		for r := 1; r <= 3; r++ {
			_, _ = s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{Rodada: r, PRURL: pr, ClasseCausa: "solo", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r), Natureza: NaturezaRecorrenciaTecnica})
		}
		_, _ = s.RegistrarRedesenhoTecnico(ctx, &coord, us, RedesenhoTecnico{
			Rodada: 3, PRURL: pr, Classes: []string{"solo"}, Causa: "c", RegraComportamento: "r", MudancaProposta: "m", Evidencias: "e",
			ControlesValidos: "v", ControlesInvalidos: "i", Regressoes: "reg",
			ExecutorModelo: "claude-sonnet-4", ExecutorFamilia: "claude", RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
		})
		_, _ = s.RegistrarAchadoRevisao(ctx, &coord, us, NovoAchadoRevisao{Rodada: 4, PRURL: pr, ClasseCausa: "solo", Severidade: "bloqueante", Variante: "v4", Natureza: NaturezaRecorrenciaTecnica})
		relogio = relogio.Add(2 * time.Second)
		_, _ = s.LiberarReserva(ctx, &coord, PedidoLiberacao{ID: res1.ID, Geracao: res1.Geracao, Motivo: "troca", PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "done", VerificadoEm: s.agora(), Geracao: res1.Geracao}})
		res2, _ := s.ReservarCapacidade(ctx, &coord, PedidoReserva{ChaveIdempotente: "r8-u2", OndaID: 1, US: &us, Classe: ClasseExecutor, Papel: "implementacao"})
		cR4 := contratoImpl(us, 4, "implementacao-padrao", "agy", "gemini-4-neon-medium", "gemini")
		_, _ = s.RegistrarDespacho(ctx, &coord, res2.ID, cR4, AlvoDespacho{Onda: "1", Projeto: us.Projeto, US: us.Chave(), Papel: "implementacao", Rodada: 4})
		// Antes da conferência -> conferencia_pendente sem gastar tentativa.
		if _, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"solo"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"}, Responsavel: "coord", ProximaAcao: "trocar",
		}); err == nil || output.AsError(err).Code != "conferencia_pendente" {
			t.Fatalf("R8 item único: esperava conferencia_pendente, veio %v", err)
		}
		// Confirma o MESMO modelo -> agora troca passa com 1 tentativa.
		if _, err := s.RegistrarConferenciaDespacho(ctx, &coord, res2.ID, cR4, IdentidadeObservada{PaneID: "wA:p9", Harness: "agy", Modelo: "gemini-4-neon-medium", Familia: "gemini"}); err != nil {
			t.Fatal(err)
		}
		resOk, err := s.RegistrarEscaladaTecnica(ctx, &coord, us, EscaladaTecnica{
			Rodada: 4, PRURL: pr, Classes: []string{"solo"}, Modo: EstagioTrocaExecutor,
			NovoExecutorModelo: "gemini-4-neon-medium", NovoExecutorFamilia: "gemini",
			RevisorFamilia: "gpt", FamiliasDelta: []string{"claude"}, Responsavel: "coord", ProximaAcao: "trocar",
		})
		if err != nil || len(resOk) != 1 || resOk[0].Estagio != EstagioTrocaExecutor || resOk[0].TentativasPosRedesenho != 1 {
			t.Fatalf("R8 item único: troca após confirmação do mesmo modelo deveria passar: %+v (%v)", resOk, err)
		}
	})
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
