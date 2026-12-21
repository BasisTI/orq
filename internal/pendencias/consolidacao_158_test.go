package pendencias

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/herdrfalso/falsotest"
	"github.com/BasisTI/orq/internal/refs"
)

type avisadorIncerto struct {
	chamadas int
	erro     error
}

func (a *avisadorIncerto) Avisar(context.Context, Destino, string) error {
	a.chamadas++
	return a.erro
}

// TestC4C6ConsolidacaoAvisosConcorrenciaFalhaReinicioERespostaParcial cobre:
// - 6 avulsas juntas -> 1 único prompt consolidado (antes: 6 prompts);
// - dois emissores concorrentes -> reserva exclusiva impede duplicação;
// - falha incerta -> status incerta sem reenvio cego;
// - resposta parcial em lote -> notifica v1, nova resposta notifica v2, consumo compartilhado suprime duplicata.
func TestC4C6ConsolidacaoAvisosConcorrenciaFalhaReinicioERespostaParcial(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord", "idle")

	// 1. Seis pendências avulsas importadas juntas -> 1 único prompt consolidado!
	for i := 1; i <= 6; i++ {
		slug := fmt.Sprintf("avulsa-%d.md", i)
		conteudo := fmt.Sprintf("---\ntipo: duvida\ntitulo: Pergunta avulsa %d?\nautor: worker\n---\n## Contexto\nc\n## Pergunta\np\n## O que fica bloqueado\nb\n## Evidências\ne\n", i)
		a.grava(worker+slug, conteudo)
	}
	s1 := servicoCom(t, a, herdrAvisador(h))
	s1.Emissor = "daemon-A"
	if err := s1.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ps := h.Prompts("wA:p1")
	if len(ps) != 1 || !strings.Contains(ps[0], "6 avisos de pendência") {
		t.Fatalf("6 pendências juntas deveriam gerar 1 único prompt consolidado, gerou %d: %q", len(ps), ps)
	}
	t.Logf("medição C4: 6 pendências avulsas -> antes=6 prompts, depois=%d prompt consolidado", len(ps))

	// Segundo emissor concorrente no ciclo seguinte não reenvia nada!
	s2 := servicoCom(t, a, herdrAvisador(h))
	s2.Emissor = "daemon-B"
	if err := s2.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 1 {
		t.Fatalf("segundo emissor não deveria duplicar prompt: %q", h.Prompts("wA:p1"))
	}

	// 2. Erro incerto no envio marca StatusAvisoIncerta e NÃO reenvia cegamente no ciclo seguinte.
	a.grava(worker+"incerta.md", duvida)
	avInc := &avisadorIncerto{erro: errors.New("timeout após escrita no socket")}
	sInc := servicoCom(t, a, avInc)
	sInc.Emissor = "daemon-inc"
	_ = sInc.Ciclo(ctx)
	_ = sInc.Ciclo(ctx)
	if avInc.chamadas != 1 {
		t.Fatalf("envio incerto não pode fazer reenvio cego: chamadas=%d", avInc.chamadas)
	}
	us := refs.US{Projeto: "orq", Ref: 15}
	incertas, err := a.st.ListarAvisosEntrega(ctx, &us, central.StatusAvisoIncerta)
	if err != nil || len(incertas) != 1 {
		t.Fatalf("esperava 1 entrega incerta rastreável, veio %+v (%v)", incertas, err)
	}

	// 3. Lote consolidado com resposta parcial (v1) e segunda resposta (v2) + consumo compartilhado.
	loteMD := `---
tipo: decisao
titulo: Lote consolidado teste
autor: coordenador
lote:
  pr_url: https://github.com/BasisTI/orq/pull/15
  ciclo: 1
  rodada: 3
itens:
  - codigo: item_a
    titulo: Escolha A
    efeito: Muda A
    recomendacao: Opção 1
    opcoes:
      - id: 1
        titulo: Opção A1
        descricao: Desc A1
        recomendada: true
      - id: 2
        titulo: Opção A2
        descricao: Desc A2
  - codigo: item_b
    titulo: Escolha B
    efeito: Muda B
    recomendacao: Opção 1
    opcoes:
      - id: 1
        titulo: Opção B1
        descricao: Desc B1
        recomendada: true
      - id: 2
        titulo: Opção B2
        descricao: Desc B2
---
## Contexto
c
## Pergunta
p
## Recomendação
r
## O que fica bloqueado
b
## Evidências
e
`
	a.grava(worker+"lote-r3.md", loteMD)
	if err := s1.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 2 {
		t.Fatalf("esperava 2º prompt para abertura do lote, veio %d", len(h.Prompts("wA:p1")))
	}

	// Resposta parcial (só item_a, pela web "cedric") -> deve gerar aviso da v1!
	pends, _ := a.st.ListarPendencias(ctx, FiltroPendenciasAbertas())
	var loteNum int
	for _, p := range pends {
		if p.EhLote {
			loteNum = p.Numero
		}
	}
	if loteNum == 0 {
		t.Fatal("lote não encontrado")
	}
	op1 := 1
	pV1, err := a.st.ResponderItensPendencia(ctx, nil, refs.Pend{US: us, Numero: loteNum}, central.PedidoRespostaItens{
		Por:   "cedric",
		Itens: []central.RespostaItem{{Codigo: "item_a", Opcao: &op1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 3 {
		t.Fatalf("resposta parcial v1 deveria gerar aviso, prompts=%d", len(h.Prompts("wA:p1")))
	}

	// Resposta do item_b (v2), mas consumida antes pela espera (`ConsumirAviso`) -> daemon NÃO reenvia!
	pV2, err := a.st.ResponderItensPendencia(ctx, nil, refs.Pend{US: us, Numero: loteNum}, central.PedidoRespostaItens{
		Por:   "cedric",
		Itens: []central.RespostaItem{{Codigo: "item_b", Opcao: &op1}},
	})
	if err != nil || pV2.RespostaVersao <= pV1.RespostaVersao {
		t.Fatalf("esperava versão maior em v2: %+v %v", pV2, err)
	}
	chaveV2 := central.ChaveAvisoEntrega{
		Chave:       central.ChaveDuravelAviso(central.Aviso{Tipo: central.AvisoResposta, Pendencia: pV2, Coordenador: pV2.Coordenador}),
		OndaID:      pV2.OndaID,
		Projeto:     us.Projeto,
		Ref:         us.Ref,
		Coordenador: pV2.Coordenador,
		TipoEfeito:  central.TipoEfeitoRespostaItem,
		Referencia:  pV2.Chave,
		Versao:      pV2.RespostaVersao,
		TipoAviso:   central.AvisoResposta,
		PendNumero:  pV2.Numero,
		ItensVersao: map[string]int{"item_b": 1},
	}
	if err := a.st.ConsumirAviso(ctx, chaveV2, "espera"); err != nil {
		t.Fatal(err)
	}
	if err := s1.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 3 {
		t.Fatalf("aviso já consumido pela espera não deveria gerar novo prompt no daemon: prompts=%d", len(h.Prompts("wA:p1")))
	}
}

func FiltroPendenciasAbertas() central.FiltroPendencias {
	return central.FiltroPendencias{Abertas: true}
}

// TestR3MatrizB2B5S4AvisosVersaoTTLRelogio cobre as variantes da R3 para B5 e S4:
//  1. Corrida A:v1 -> A:v2 antes do consumo: consumir A:v1 preserva A:v2 visível e devida;
//  2. Inclusão de B:v1 após consumo de A:v1 gera chave contendo apenas b:v1 (nunca a:v1,b:v1);
//  3. Queda após aceite do Herdr e antes do recibo + expiração de TTL (> 2 min) + novo Servico:
//     reserva expirada vira incerta (reserva_expirada_sem_recibo) e NÃO envia prompt duplicado!
func TestR3MatrizB2B5S4AvisosVersaoTTLRelogio(t *testing.T) {
	ctx := context.Background()
	a := novoAmbiente(t)
	relogio := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	a.st.Now = func() time.Time { return relogio }

	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord", "idle")
	us := refs.US{Projeto: "orq", Ref: 15}
	if _, err := a.st.RegistrarPendencia(ctx, central.NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Lote B5/S4", Autor: "coord", Detalhe: "det", Slug: "lote-b5-s4",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/87", Ciclo: 1, Rodada: 3},
		Itens: []central.NovoItemPendencia{
			{Codigo: "a", Titulo: "A", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
			{Codigo: "b", Titulo: "B", Efeito: "e", Recomendacao: "r", Opcoes: []central.Opcao{{ID: 1, Titulo: "Op1"}, {ID: 2, Titulo: "Op2"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	s1 := servicoCom(t, a, herdrAvisador(h))
	s1.Emissor = "daemon-1"
	if err := s1.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 1 {
		t.Fatalf("abertura deveria gerar 1 prompt, veio %d", len(h.Prompts("wA:p1")))
	}

	op1, op2 := 1, 2
	pRef := refs.Pend{US: us, Numero: 1}
	// 1) A:v1 é respondida e observada pelo leitor.
	pAv1, err := a.st.ResponderItensPendencia(ctx, nil, pRef, central.PedidoRespostaItens{
		Por: "cedric", Itens: []central.RespostaItem{{Codigo: "a", Opcao: &op1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Antes do consumo de A:v1, chega edição legítima A:v2!
	v1 := 1
	if _, err := a.st.ResponderItensPendencia(ctx, nil, pRef, central.PedidoRespostaItens{
		Por: "cedric", Itens: []central.RespostaItem{{Codigo: "a", Opcao: &op2, VersaoEsperada: &v1}},
	}); err != nil {
		t.Fatal(err)
	}
	// Leitor consome EXCLUSIVAMENTE A:v1 (que foi a versão que leu).
	if err := a.st.ConsumirAviso(ctx, central.ChaveAvisoEntrega{
		Chave:       central.ChaveDuravelAviso(central.Aviso{Tipo: central.AvisoResposta, Pendencia: pAv1, Coordenador: pAv1.Coordenador}),
		OndaID:      pAv1.OndaID,
		Projeto:     us.Projeto,
		Ref:         us.Ref,
		Coordenador: pAv1.Coordenador,
		TipoEfeito:  central.TipoEfeitoRespostaItem,
		Referencia:  pAv1.Chave,
		Versao:      pAv1.RespostaVersao,
		TipoAviso:   central.AvisoResposta,
		PendNumero:  pAv1.Numero,
		ItensVersao: map[string]int{"a": 1},
	}, "espera"); err != nil {
		t.Fatal(err)
	}
	// B5: A:v2 NÃO pode ter sido consumida! Deve continuar na fila de avisos como a:v2.
	filaA2, err := a.st.AvisosPendentes(ctx)
	if err != nil || len(filaA2) != 1 {
		t.Fatalf("B5: A:v2 deveria continuar devida após consumo de A:v1, fila=%+v err=%v", filaA2, err)
	}
	if ch := central.ChaveDuravelAviso(filaA2[0]); !strings.HasSuffix(ch, ":a:v2") {
		t.Fatalf("B5: esperava chave terminando em :a:v2, veio %q", ch)
	}

	// 2) S4: simula reserva de A:v2 + aceite do Herdr + queda ANTES do recibo + expiração do TTL (3 min) + novo Servico!
	chA2 := chaveDuravelDeAviso(filaA2[0])
	if res, err := a.st.ReservarAvisos(ctx, "daemon-1", []central.ChaveAvisoEntrega{chA2}); err != nil || len(res) != 1 {
		t.Fatalf("S4 reserva A:v2: %+v (%v)", res, err)
	}
	// Herdr aceita o prompt (total passa para 2), mas daemon-1 cai antes de ConfirmarEntregaAvisos!
	if err := s1.Av.Avisar(ctx, Destino{Coordenador: "coord", Pane: "wA:p1"}, "prompt A:v2 aceito sem recibo"); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 2 {
		t.Fatalf("esperava 2 prompts após aceite sem recibo, veio %d", len(h.Prompts("wA:p1")))
	}
	// Avança relógio em 3 minutos (> TTL 2 min) e inicia novo emissor daemon-2!
	relogio = relogio.Add(3 * time.Minute)
	s2 := servicoCom(t, a, herdrAvisador(h))
	s2.Emissor = "daemon-2"
	if err := s2.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.Prompts("wA:p1")) != 2 {
		t.Fatalf("S4: expiração de reserva após aceite sem recibo JAMAIS pode duplicar prompt (prompts=%d)", len(h.Prompts("wA:p1")))
	}
	incertos, err := a.st.ListarAvisosEntrega(ctx, &us, central.StatusAvisoIncerta)
	if err != nil || len(incertos) != 1 || incertos[0].Chave != chA2.Chave {
		t.Fatalf("S4: reserva expirada deveria ter virado StatusAvisoIncerta: %+v (%v)", incertos, err)
	}

	// 3) B5: consome A:v2 explicitamente e depois responde B:v1 -> a nova chave contém SOMENTE b:v1 (nunca a:v2,b:v1)!
	if err := a.st.ConsumirAviso(ctx, chA2, "coordenador"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.ResponderItensPendencia(ctx, nil, pRef, central.PedidoRespostaItens{
		Por: "cedric", Itens: []central.RespostaItem{{Codigo: "b", Opcao: &op1}},
	}); err != nil {
		t.Fatal(err)
	}
	filaB1, err := a.st.AvisosPendentes(ctx)
	if err != nil || len(filaB1) != 1 {
		t.Fatalf("B5: esperava 1 aviso pendente para b:v1, veio %+v (%v)", filaB1, err)
	}
	if ch := central.ChaveDuravelAviso(filaB1[0]); !strings.HasSuffix(ch, ":b:v1") || strings.Contains(ch, "a:v") {
		t.Fatalf("B5: item A já consumido não pode reaparecer agrupado com B (chave=%q)", ch)
	}
}

// TestR6P1RepeticaoDivergenteAposDeduplicacao garante que Importar mantém ConteudoDivergente=true
// em TODA repetição divergente de um slug já registrado, mesmo após o evento de alteração já ter
// sido deduplicado (reg.Alterado == hash).
func TestR6P1RepeticaoDivergenteAposDeduplicacao(t *testing.T) {
	ctx := context.Background()
	a := novoAmbiente(t)
	arq := a.grava(worker+"lote-p1-r6.md", "---\ntipo: decisao\ntitulo: Escopo\nautor: coord\nlote:\n  pr_url: https://github.com/BasisTI/orq/pull/87\n  ciclo: 1\n  rodada: 6\nitens:\n  - codigo: a\n    titulo: Escopo\n    efeito: e1\n    recomendacao: r1\n    opcoes:\n      - id: 1\n        titulo: Op1\n        descricao: d1\n        recomendada: true\n      - id: 2\n        titulo: Op2\n        descricao: d2\n---\n## Contexto\nc\n## Pergunta\np\n## Recomendação\nr\n## O que fica bloqueado\nb\n## Evidências\ne\n")
	r1, err := a.imp.Importar(ctx, arq)
	if err != nil || r1.Estado != EstadoRegistrada || r1.ConteudoDivergente {
		t.Fatalf("1ª importação falhou: %+v (%v)", r1, err)
	}
	// Sobrescreve com conteúdo divergente "Alterada" e importa DUAS vezes!
	a.grava(worker+"lote-p1-r6.md", "---\ntipo: decisao\ntitulo: Alterada\nautor: coord\nlote:\n  pr_url: https://github.com/BasisTI/orq/pull/87\n  ciclo: 1\n  rodada: 6\nitens:\n  - codigo: a\n    titulo: Alterada\n    efeito: e2\n    recomendacao: r1\n    opcoes:\n      - id: 1\n        titulo: Op1\n        descricao: d1\n        recomendada: true\n      - id: 2\n        titulo: Op2\n        descricao: d2\n---\n## Contexto\nc\n## Pergunta\np\n## Recomendação\nr\n## O que fica bloqueado\nb\n## Evidências\ne\n")
	rDiv1, err := a.imp.Importar(ctx, arq)
	if err != nil || !rDiv1.Alterado || !rDiv1.ConteudoDivergente {
		t.Fatalf("1ª divergência deveria marcar Alterado=true e ConteudoDivergente=true: %+v (%v)", rDiv1, err)
	}
	rDiv2, err := a.imp.Importar(ctx, arq)
	if err != nil || rDiv2.Alterado || !rDiv2.ConteudoDivergente {
		t.Fatalf("2ª divergência deveria deduplicar Alterado=false mas MANTER ConteudoDivergente=true: %+v (%v)", rDiv2, err)
	}
}
