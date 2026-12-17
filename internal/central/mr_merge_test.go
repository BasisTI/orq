package central

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestGravarMRNaoRegrideMescladaEPreencheNovosVinculos(t *testing.T) {
	ctx := context.Background()
	s, co, u := ambienteLink(t)
	link := gerar(t, s, co, "cliente", 0)

	// Spec mesclada: faixa pública vai para "aprovada" (não "entregue").
	if err := s.GravarMR(ctx, mrSpec, ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AdicionarMR(ctx, &co, u, mrCodigo); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "pronta", Pipeline: "sucesso", Aprovacao: "aprovada"}, nil); err != nil {
		t.Fatal(err)
	}
	if sp, err := s.SpecPorHash(ctx, HashCodigoLink(link.Codigo)); err != nil || sp.Estado != PublicoAprovada {
		t.Fatalf("antes do merge: %+v, %v", sp, err)
	}

	// Merge confirmado.
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	if sp, err := s.SpecPorHash(ctx, HashCodigoLink(link.Codigo)); err != nil || sp.Estado != PublicoEntregue {
		t.Fatalf("após merge: %+v, %v", sp, err)
	}

	// Consultas atrasadas com estados não mesclados NÃO podem regredir cache nem vínculo.
	for _, atrasado := range []string{"pronta", "aberta", "draft", "fechada"} {
		if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: atrasado, Pipeline: "sucesso"}, nil); err != nil {
			t.Fatalf("atrasado %s: %v", atrasado, err)
		}
	}
	// Erro atrasado também preserva valor bom "mesclada".
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{}, &Erro{Codigo: "falha_comando", Mensagem: "502"}); err != nil {
		t.Fatal(err)
	}

	// Cache segue "mesclada".
	cache, err := s.LerCache(ctx, FonteMR)
	if err != nil {
		t.Fatal(err)
	}
	var v ValorMR
	if err := json.Unmarshal(cache[mrCodigo].Valor, &v); err != nil || v.Estado != "mesclada" {
		t.Fatalf("cache regrediu: %s (%v)", string(cache[mrCodigo].Valor), err)
	}
	// Faixa pública segue "entregue".
	if sp, err := s.SpecPorHash(ctx, HashCodigoLink(link.Codigo)); err != nil || sp.Estado != PublicoEntregue {
		t.Fatalf("após consultas atrasadas: %+v, %v", sp, err)
	}
	// Diário da US tem exatamente dois eventos para mrCodigo: nil->pronta e pronta->mesclada.
	evs, err := s.Diario(ctx, &co, FiltroDiario{US: &u})
	if err != nil {
		t.Fatal(err)
	}
	var transicoes []string
	for _, ev := range evs {
		if ev.Tipo != "mr.estado" {
			continue
		}
		var d struct {
			URL  string  `json:"url"`
			De   *string `json:"de"`
			Para string  `json:"para"`
		}
		if err := json.Unmarshal(ev.Detalhe, &d); err != nil {
			t.Fatal(err)
		}
		if d.URL == mrCodigo {
			de := "<nil>"
			if d.De != nil {
				de = *d.De
			}
			transicoes = append(transicoes, de+"->"+d.Para)
		}
	}
	if len(transicoes) != 2 || transicoes[0] != "<nil>->pronta" || transicoes[1] != "pronta->mesclada" {
		t.Fatalf("transições de mrCodigo = %v, queria [<nil>->pronta pronta->mesclada]", transicoes)
	}

	// Novo vínculo da mesma URL em outra US recebe "mesclada" mesmo se chegar consulta atrasada "pronta".
	onda(t, s, co, NovaOnda{Titulo: "o2", US: []refs.US{us(t, "60")}})
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "60"), mrCodigo); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "pronta"}, nil); err != nil {
		t.Fatal(err)
	}
	_, u60, err := s.LocalizarUS(ctx, &co, us(t, "60"))
	if err != nil || len(u60.MRs) != 1 || u60.MRs[0].Estado == nil || *u60.MRs[0].Estado != "mesclada" {
		t.Fatalf("novo vínculo = %+v, %v", u60.MRs, err)
	}
}

func TestGravarMRPermiteReaberturaDeFechada(t *testing.T) {
	ctx := context.Background()
	s, co, u := ambienteLink(t)
	if _, _, err := s.AdicionarMR(ctx, &co, u, mrCodigo); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "fechada"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrCodigo, ValorMR{Estado: "pronta"}, nil); err != nil {
		t.Fatal(err)
	}
	_, uAtual, err := s.LocalizarUS(ctx, &co, u)
	if err != nil {
		t.Fatal(err)
	}
	var estado string
	for _, m := range uAtual.MRs {
		if m.URL == mrCodigo && m.Estado != nil {
			estado = *m.Estado
		}
	}
	if estado != "pronta" {
		t.Fatalf("reabertura de fechada: estado = %q, queria pronta", estado)
	}
}
