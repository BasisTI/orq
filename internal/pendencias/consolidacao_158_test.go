package pendencias

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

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
