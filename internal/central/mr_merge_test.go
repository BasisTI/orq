package central

import (
	"context"
	"encoding/json"
	"strings"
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

func TestReconciliarMRsOndaPreservaCacheEIdempotente(t *testing.T) {
	ctx := context.Background()
	s, co, u := ambienteLink(t)
	o := onda(t, s, co, NovaOnda{Titulo: "o2", US: []refs.US{us(t, "61"), us(t, "62")}})
	_ = u
	urlA := "https://github.com/BasisTI/orq/pull/49"
	urlB := "https://github.com/BasisTI/orq/pull/51"
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "61"), urlA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "61"), urlB); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, urlA, ValorMR{Estado: "fechada"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, urlB, ValorMR{Estado: "fechada"}, nil); err != nil {
		t.Fatal(err)
	}
	// Novo vínculo para urlA e urlB em 62; erro 502 posterior no cache de urlA.
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "62"), urlA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "62"), urlB); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, urlA, ValorMR{}, &Erro{Codigo: "falha_comando", Mensagem: "502"}); err != nil {
		t.Fatal(err)
	}
	cacheAntes, err := s.LerCache(ctx, FonteMR)
	if err != nil {
		t.Fatal(err)
	}

	// Reconcilia somente urlA (urlB não teve sucesso na execução atual).
	if err := s.ReconciliarMRsOnda(ctx, o.ID, []string{urlA}); err != nil {
		t.Fatal(err)
	}
	// Repetição é idempotente.
	if err := s.ReconciliarMRsOnda(ctx, o.ID, []string{urlA}); err != nil {
		t.Fatal(err)
	}

	_, u62, err := s.LocalizarUS(ctx, &co, us(t, "62"))
	if err != nil {
		t.Fatal(err)
	}
	ests := map[string]*string{}
	for _, m := range u62.MRs {
		ests[m.URL] = m.Estado
	}
	if ests[urlA] == nil || *ests[urlA] != "fechada" {
		t.Fatalf("urlA = %v, queria fechada", ests[urlA])
	}
	if ests[urlB] != nil {
		t.Fatalf("urlB não listada foi preenchida indevidamente: %q", *ests[urlB])
	}
	cacheDepois, err := s.LerCache(ctx, FonteMR)
	if err != nil {
		t.Fatal(err)
	}
	if cacheDepois[urlA].Erro == nil || cacheDepois[urlA].Erro.Codigo != "falha_comando" ||
		cacheDepois[urlA].ConsultadoEm != cacheAntes[urlA].ConsultadoEm {
		t.Fatalf("cache alterado: antes=%+v depois=%+v", cacheAntes[urlA], cacheDepois[urlA])
	}
	// Evento mr.estado único em 62 para urlA.
	u62Ref := us(t, "62")
	evs, err := s.Diario(ctx, &co, FiltroDiario{US: &u62Ref})
	if err != nil {
		t.Fatal(err)
	}
	cont := 0
	for _, ev := range evs {
		if ev.Tipo == "mr.estado" {
			cont++
		}
	}
	if cont != 1 {
		t.Fatalf("eventos mr.estado em 62 = %d, queria 1", cont)
	}
}

func TestLerCacheMRNaoExpoeDonoIDInterno(t *testing.T) {
	s, _, _ := ambienteLink(t)
	ctx := pessoa(t, s, "sub-ana", "ana", false)
	co, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-ana", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "o-ana", Nome: "o-ana", US: []refs.US{us(t, "70")}}); err != nil {
		t.Fatal(err)
	}
	mrURL := "https://github.com/BasisTI/orq/pull/70"
	if _, _, err := s.AdicionarMR(ctx, &co, us(t, "70"), mrURL); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctx, mrURL, ValorMR{Estado: "pronta", Pipeline: "sucesso", Aprovacao: "aprovada"}, nil); err != nil {
		t.Fatal(err)
	}

	// Na saída pública de LerCache, o JSON de ValorMR não contém o campo interno dono_id.
	cache, err := s.LerCache(ctx, FonteMR)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(cache[mrURL].Valor)
	if raw == "" || strings.Contains(raw, "dono_id") || strings.Contains(raw, "sub-ana") {
		t.Fatalf("LerCache expôs campo interno dono_id: %s", raw)
	}
	var m map[string]any
	if err := json.Unmarshal(cache[mrURL].Valor, &m); err != nil {
		t.Fatal(err)
	}
	if m["estado"] != "pronta" || m["pipeline"] != "sucesso" || m["aprovacao"] != "aprovada" {
		t.Fatalf("campos públicos de ValorMR divergentes: %+v", m)
	}

	// Na persistência (tabela cache), dono_id está preservado para a reconciliação.
	var persistido string
	if err := (conexao{s.db}).QueryRowContext(context.Background(), `SELECT valor FROM cache WHERE fonte = ? AND chave = ?`, FonteMR, mrURL).Scan(&persistido); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(persistido, `"dono_id":"sub-ana"`) {
		t.Fatalf("persistência sem dono_id: %s", persistido)
	}
}
