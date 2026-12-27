package central

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestUS188AchadoDefaultTecnica(t *testing.T) {
	s, ctx, c, _, u := prepararAmbienteRetomada(t, 188)
	pr := "https://github.com/BasisTI/orq/pull/188"

	// Omitir Natureza em 3 rodadas deve assumir tecnica e nunca interromper_e_decidir.
	for r := 1; r <= 3; r++ {
		res, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
			Rodada: r, PRURL: pr, ClasseCausa: "bug_silencioso", Severidade: "bloqueante", Variante: fmt.Sprintf("v%d", r),
		})
		if err != nil {
			t.Fatalf("rodada %d: %v", r, err)
		}
		if res.Avaliacao.Natureza != NaturezaRecorrenciaTecnica {
			t.Fatalf("rodada %d: natureza = %q, quer %q", r, res.Avaliacao.Natureza, NaturezaRecorrenciaTecnica)
		}
		if r == 3 {
			if res.Avaliacao.Acao != AcaoClasseRedesenharTecnico || !res.Avaliacao.ExigeRedesenho || res.Avaliacao.ExigeDecisao {
				t.Fatalf("rodada 3 sem --natureza deveria ir para redesenhar_tecnico, veio %+v", res.Avaliacao)
			}
			if res.Avaliacao.DecisaoUnica == nil || res.Avaliacao.DecisaoUnica.Natureza != NaturezaRecorrenciaTecnica {
				t.Fatalf("episódio gravado sem natureza tecnica: %+v", res.Avaliacao.DecisaoUnica)
			}
		}
	}

	// Natureza decisao_humana explícita continua abrindo interromper_e_decidir.
	resH, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 1, PRURL: pr, ClasseCausa: "regra_produto", Severidade: "serio", Variante: "escopo",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil {
		t.Fatalf("decisao_humana imediata: %v", err)
	}
	if resH.Avaliacao.Natureza != NaturezaRecorrenciaHumana || resH.Avaliacao.Acao != AcaoClasseInterromperEDecidir || !resH.Avaliacao.ExigeDecisao {
		t.Fatalf("decisao_humana explícita não abriu interromper_e_decidir: %+v", resH.Avaliacao)
	}

	// Episódio humano já aberto não muda para tecnica se outro achado omitir Natureza.
	resH2, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 2, PRURL: pr, ClasseCausa: "regra_produto", Severidade: "serio", Variante: "escopo-2",
	})
	if err != nil {
		t.Fatalf("rodada 2 em episódio humano aberto: %v", err)
	}
	if resH2.Avaliacao.Natureza != NaturezaRecorrenciaHumana || resH2.Avaliacao.Acao != AcaoClasseInterromperEDecidir {
		t.Fatalf("episódio humano aberto mudou por omissão: %+v", resH2.Avaliacao)
	}
}

func TestUS188PendenciaFlexivelDecisaoNegocio(t *testing.T) {
	s, ctx, c, _, u := prepararAmbienteRetomada(t, 189)
	pr := "https://github.com/BasisTI/orq/pull/189"

	// 1. Classificação direta da ação decisao_negocio.
	opNegocio := Opcao{
		ID:        1,
		Titulo:    "Manter listagem somente leitura e tratar cache em US separada",
		Descricao: "Preserva escopo da entrega atual sem ampliar risco.",
		Acao:      AcaoDecisaoNegocio,
	}
	b, _ := json.Marshal([]Opcao{opNegocio})
	op1 := sql.NullInt64{Int64: 1, Valid: true}
	if !respostaHumanaResolveDecisao(sql.NullString{}, op1, sql.NullString{String: string(b), Valid: true}, "qualquer_classe") {
		t.Fatal("decisao_negocio com título legível deveria resolver decisão de episódio")
	}
	if respostaHumanaAutorizaReenvio(sql.NullString{}, op1, sql.NullString{String: string(b), Valid: true}) {
		t.Fatal("decisao_negocio nunca deve autorizar reenvio de tentativa de despacho")
	}
	// Pergunta aberta (com '?') continua sendo recusada como inconclusiva.
	opPergunta := Opcao{ID: 1, Titulo: "Devemos manter somente leitura?", Acao: AcaoDecisaoNegocio}
	bp, _ := json.Marshal([]Opcao{opPergunta})
	if respostaHumanaResolveDecisao(sql.NullString{}, op1, sql.NullString{String: string(bp), Valid: true}, "qualquer_classe") {
		t.Fatal("título com interrogação não deveria ser aceito como decisão conclusiva")
	}

	// 2. Fluxo completo: episódio humano resolvido com pendência em linguagem de negócio (sem enum rígido).
	resH, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 1, PRURL: pr, ClasseCausa: "escopo_cache", Severidade: "serio", Variante: "limite",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	esc := resH.Avaliacao.DecisaoUnica.EscaladaCodigo
	reg, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Definir escopo do cache na listagem (" + esc + ")",
		Autor:   "coordenador",
		Detalhe: "PR " + pr + " escalada " + esc + " classe escopo_cache",
		Slug:    "escopo-cache-negocio",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Manter listagem somente leitura e abrir US de follow-up", Descricao: "Fecha a entrega atual com segurança.", Recomendada: true, Acao: AcaoDecisaoNegocio},
			{ID: 2, Titulo: "Incluir invalidação de cache nesta entrega", Descricao: "Amplia escopo da PR atual.", Acao: AcaoDecisaoNegocio},
		},
	})
	if err != nil {
		t.Fatalf("RegistrarPendencia negócio: %v", err)
	}
	pRef := refs.Pend{US: u, Numero: reg.Pendencia.Numero}
	if _, err := s.ResponderPendencia(ctx, &c, pRef, Resposta{Opcao: intPtr(1), Por: PorChat}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}
	dec, err := s.RegistrarDecisaoClasse(ctx, &c, u, DecisaoClasse{
		PRURL: pr, ClasseCausa: "escopo_cache", EscaladaCodigo: &esc, PendenciaChave: &reg.Pendencia.Chave, Resolver: true,
	})
	if err != nil || dec.Status != StatusDecisaoClasseResolvida {
		t.Fatalf("RegistrarDecisaoClasse com decisao_negocio falhou: dec=%+v err=%v", dec, err)
	}

	// 3. Pendência consolidada em lote com opções em linguagem de negócio pode ser resolvida sem travar.
	regLote, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Decisões de negócio da entrega",
		Autor:   "coordenador",
		Detalhe: "Decisões pendentes em linguagem de negócio.",
		Slug:    "lote-negocio",
		Lote:    &LotePendencia{PRURL: pr, Ciclo: 1, Rodada: 1},
		Itens: []NovoItemPendencia{{
			Codigo:       "cache_escopo",
			Titulo:       "Tratar cache agora ou em follow-up?",
			Efeito:       "Define escopo da PR",
			Recomendacao: "Tratar em follow-up",
			Opcoes: []Opcao{
				{ID: 1, Titulo: "Tratar cache em US separada", Descricao: "Mantém a PR enxuta.", Recomendada: true, Acao: AcaoDecisaoNegocio},
				{ID: 2, Titulo: "Adiar a decisão", Descricao: "Aguardar próxima sprint.", Acao: AcaoAdiar},
			},
		}},
	})
	if err != nil {
		t.Fatalf("RegistrarPendencia lote negócio: %v", err)
	}
	loteRef := refs.Pend{US: u, Numero: regLote.Pendencia.Numero}
	if _, err := s.ResponderItensPendencia(ctx, &c, loteRef, PedidoRespostaItens{
		Por:   PorChat,
		Itens: []RespostaItem{{Codigo: "cache_escopo", Opcao: intPtr(1), VersaoEsperada: intPtr(0)}},
	}); err != nil {
		t.Fatalf("ResponderItensPendencia: %v", err)
	}
	if resLote, err := s.ResolverPendencia(ctx, &c, loteRef, ""); err != nil || resLote.Aberta {
		t.Fatalf("ResolverPendencia lote negócio falhou: res=%+v err=%v", resLote, err)
	}
}

func TestUS188PendenciaDeduplicacaoAberta(t *testing.T) {
	s, ctx, c, _, u := prepararAmbienteRetomada(t, 190)

	// 1. AbrirPendencia idempotente para a mesma US, tipo e motivo (ignorando caixa/espaços extras).
	p1, err := s.AbrirPendencia(ctx, &c, u, "decisao", "Confirmar política de retenção", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	pDup, err := s.AbrirPendencia(ctx, &c, u, "decisao", "  confirmar   política de retenção ", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	if pDup.Numero != p1.Numero || pDup.ID != p1.ID {
		t.Fatalf("esperava reutilizar pendência aberta %s, abriu %s", p1.ID, pDup.ID)
	}

	// Tipo diferente na mesma US cria pendência nova.
	pDuv, err := s.AbrirPendencia(ctx, &c, u, "duvida", "Confirmar política de retenção", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	if pDuv.Numero == p1.Numero {
		t.Fatalf("tipo diferente deveria abrir nova pendência, veio %s", pDuv.ID)
	}

	// Depois de resolver P1, abrir novamente com o mesmo motivo cria nova pendência.
	if _, err := s.ResolverPendencia(ctx, &c, refs.Pend{US: u, Numero: p1.Numero}, "ok"); err != nil {
		t.Fatal(err)
	}
	pNova, err := s.AbrirPendencia(ctx, &c, u, "decisao", "Confirmar política de retenção", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	if pNova.Numero <= pDuv.Numero {
		t.Fatalf("após resolver P1, deveria criar nova pendência (> %d), veio %d", pDuv.Numero, pNova.Numero)
	}

	// 2. RegistrarPendencia com slugs distintos mas mesmo título/motivo aberto retorna a existente (Criada=false).
	reg1, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Escolher janela de manutenção",
		Autor:   "coordenador",
		Detalhe: "Detalhes iniciais.",
		Slug:    "janela-v1",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Sábado 02h", Descricao: "Menor tráfego."},
			{ID: 2, Titulo: "Domingo 02h", Descricao: "Alternativa."},
		},
	})
	if err != nil || !reg1.Criada {
		t.Fatalf("reg1: %+v err=%v", reg1, err)
	}
	reg2, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "  escolher  janela de manutenção",
		Autor:   "coordenador",
		Detalhe: "Reenvio com outro slug.",
		Slug:    "janela-v2",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Sábado 02h", Descricao: "Menor tráfego."},
			{ID: 2, Titulo: "Domingo 02h", Descricao: "Alternativa."},
		},
	})
	if err != nil {
		t.Fatalf("reg2: %v", err)
	}
	if reg2.Criada || reg2.Pendencia.Numero != reg1.Pendencia.Numero {
		t.Fatalf("esperava deduplicar P%d com Criada=false, veio Criada=%v P%d", reg1.Pendencia.Numero, reg2.Criada, reg2.Pendencia.Numero)
	}
}
