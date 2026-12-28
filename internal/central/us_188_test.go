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
	// Pergunta aberta (com '?') no título ou na descrição continua sendo recusada como inconclusiva.
	opPergunta := Opcao{ID: 1, Titulo: "Devemos manter somente leitura?", Acao: AcaoDecisaoNegocio}
	bp, _ := json.Marshal([]Opcao{opPergunta})
	if respostaHumanaResolveDecisao(sql.NullString{}, op1, sql.NullString{String: string(bp), Valid: true}, "qualquer_classe") {
		t.Fatal("título com interrogação não deveria ser aceito como decisão conclusiva")
	}
	opDescPergunta := Opcao{ID: 1, Titulo: "Definir escopo residual", Descricao: "Você quer manter o limite atual?", Acao: AcaoDecisaoNegocio}
	bdp, _ := json.Marshal([]Opcao{opDescPergunta})
	if respostaHumanaResolveDecisao(sql.NullString{}, op1, sql.NullString{String: string(bdp), Valid: true}, "qualquer_classe") {
		t.Fatal("descrição com interrogação não deveria ser aceita como decisão conclusiva")
	}

	// Bloqueante 1 (R1): decisao_negocio NUNCA desarma o veto conservador de intervenção nem libera recusa em lote.
	opRecusaNegocio := Opcao{ID: 1, Titulo: "Não retomar o worker nesta rodada", Descricao: "Manter suspenso.", Acao: AcaoDecisaoNegocio}
	brn, _ := json.Marshal([]Opcao{opRecusaNegocio})
	if veta, _ := efeitoVetoDaEscolha(sql.NullString{}, op1, sql.NullString{String: string(brn), Valid: true}); !veta {
		t.Fatal("efeitoVetoDaEscolha deve tratar decisao_negocio de forma conservadora (vetando)")
	}
	if cls, _ := classificarItemParaResolucao("a", string(brn), op1, sql.NullString{}, sql.NullString{String: "2026-12-27T10:00:00Z", Valid: true}, false, 1); cls != itemResolucaoInconclusivo {
		t.Fatalf("classificarItemParaResolucao com decisao_negocio deveria ser inconclusivo, veio %v", cls)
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

	// 3. Bloqueante 1 (R1) fim a fim: intervenção com decisao_negocio ("Não retomar...") VETA SolicitarRetomada!
	sV, ctxV, cV, oV, uV := prepararAmbienteRetomada(t, 191)
	resv := prepararDespachoVivo(t, sV, &cV, oV.ID, uV, "w1:p31", 1)
	regInt, err := sV.RegistrarPendencia(ctxV, NovaPendencia{
		US:      uV,
		Tipo:    "decisao",
		Titulo:  "Intervenção humana para retomada de " + uV.Chave() + " (R1, chave fixa)",
		Autor:   "coordenador",
		Detalhe: "despacho_intervencao: " + uV.Chave() + ":r1:w1:p31",
		Slug:    "intervencao-negocio",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Não retomar o worker nesta rodada", Descricao: "Manter suspenso.", Acao: AcaoDecisaoNegocio},
			{ID: 2, Titulo: "Retomar manualmente", Descricao: "Seguir.", Acao: AcaoDecisaoNegocio},
		},
	})
	if err != nil {
		t.Fatalf("RegistrarPendencia intervenção: %v", err)
	}
	intRef := refs.Pend{US: uV, Numero: regInt.Pendencia.Numero}
	if _, err := sV.ResponderPendencia(ctxV, &cV, intRef, Resposta{Opcao: intPtr(1), Por: PorChat}); err != nil {
		t.Fatalf("ResponderPendencia intervenção: %v", err)
	}
	if _, err := sV.ResolverPendencia(ctxV, &cV, intRef, ""); err != nil {
		t.Fatalf("ResolverPendencia intervenção: %v", err)
	}
	rVet, err := sV.SolicitarRetomada(ctxV, &cV, uV, PedidoRetomada{
		Chave:      "ret-vetada-negocio",
		Rodada:     1,
		ReservaID:  ponteiro(resv.ID),
		Geracao:    ponteiro(resv.Geracao),
		PaneID:     ponteiro("w1:p31"),
		StatusPane: "done",
	})
	if err != nil || rVet.Autorizada || rVet.Impedimento != "retomada_vetada_por_decisao_humana" {
		t.Fatalf("SolicitarRetomada deveria ser vetada com retomada_vetada_por_decisao_humana, veio res=%+v err=%v", rVet, err)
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

	// 3. Sério 1a (R1): pendência já respondida (aberta=true, respondida_em != nil) NÃO deduplica nova pergunta.
	if _, err := s.ResponderPendencia(ctx, &c, refs.Pend{US: u, Numero: reg1.Pendencia.Numero}, Resposta{Opcao: intPtr(1), Por: PorChat}); err != nil {
		t.Fatal(err)
	}
	regAposResp, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Escolher janela de manutenção",
		Autor:   "coordenador",
		Detalhe: "Nova pergunta após resposta anterior.",
		Slug:    "janela-v3",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Segunda 02h", Descricao: "Nova alternativa."},
			{ID: 2, Titulo: "Terça 02h", Descricao: "Outra alternativa."},
		},
	})
	if err != nil || !regAposResp.Criada || regAposResp.Pendencia.Numero == reg1.Pendencia.Numero {
		t.Fatalf("pendência já respondida não deveria deduplicar nova pergunta: reg=%+v err=%v", regAposResp, err)
	}

	// 4. Sério 1b (R1): duas escaladas distintas com mesmo título de negócio criam pendências distintas.
	pr := "https://github.com/BasisTI/orq/pull/190"
	rA, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 1, PRURL: pr, ClasseCausa: "cache_escopo", Severidade: "serio", Variante: "v1",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rB, err := s.RegistrarAchadoRevisao(ctx, &c, u, NovoAchadoRevisao{
		Rodada: 1, PRURL: pr, ClasseCausa: "auth_escopo", Severidade: "serio", Variante: "v1",
		Natureza: NaturezaRecorrenciaHumana, AbrirDecisaoImediata: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	escA := rA.Avaliacao.DecisaoUnica.EscaladaCodigo
	escB := rB.Avaliacao.DecisaoUnica.EscaladaCodigo
	pEscA, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Definir escopo da entrega",
		Autor:   "coordenador",
		Detalhe: "PR " + pr + " escalada " + escA + " classe cache_escopo",
		Slug:    "escopo-cache-a",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Manter somente leitura", Acao: AcaoDecisaoNegocio},
			{ID: 2, Titulo: "Incluir cache", Acao: AcaoDecisaoNegocio},
		},
	})
	if err != nil || !pEscA.Criada {
		t.Fatalf("pEscA: %+v err=%v", pEscA, err)
	}
	pEscB, err := s.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  "Definir escopo da entrega",
		Autor:   "coordenador",
		Detalhe: "PR " + pr + " escalada " + escB + " classe auth_escopo",
		Slug:    "escopo-auth-b",
		Opcoes: []Opcao{
			{ID: 1, Titulo: "Exigir MFA", Acao: AcaoDecisaoNegocio},
			{ID: 2, Titulo: "Manter login simples", Acao: AcaoDecisaoNegocio},
		},
	})
	if err != nil || !pEscB.Criada || pEscB.Pendencia.Numero == pEscA.Pendencia.Numero {
		t.Fatalf("escaladas distintas com mesmo título devem criar pendências distintas: pEscA=P%d pEscB=%+v err=%v", pEscA.Pendencia.Numero, pEscB, err)
	}
}
