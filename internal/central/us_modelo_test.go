package central

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestStatusGravaOModeloENoDiario(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1")}})
	pane, m1, e1, m2 := "w1:p2", "claude-sonnet-5-5", "medium", "claude-fable-5-2"

	u, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Pane: &pane, Modelo: &m1, Esforco: &e1})
	if err != nil || !alterada || u.Modelo == nil || *u.Modelo != m1 || u.Esforco == nil || *u.Esforco != e1 {
		t.Fatalf("grava = %+v, %v, %v", u, alterada, err)
	}
	// Mesmo modelo de novo: nada a mudar, sem evento.
	if _, alterada, err = s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Modelo: &m1, Esforco: &e1}); err != nil || alterada {
		t.Fatalf("repetir = %v, %v", alterada, err)
	}
	// Troca de modelo na mesma rodada: o diário guarda o de antes e o novo.
	if u, alterada, err = s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Modelo: &m2}); err != nil || !alterada || *u.Modelo != m2 || *u.Esforco != e1 {
		t.Fatalf("trocar = %+v, %v, %v", u, alterada, err)
	}
	// Sem --modelo, o valor gravado fica.
	if u, _, err = s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "rev"}); err != nil || *u.Modelo != m2 {
		t.Fatalf("manter = %+v, %v", u, err)
	}
	es, err := s.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	var ds []string
	for _, e := range es {
		if e.Tipo == "us.status" {
			ds = append(ds, string(e.Detalhe))
		}
	}
	juntos := strings.Join(ds, "\n")
	for _, quer := range []string{`"modelo":"claude-sonnet-5-5"`, `"esforco":"medium"`, `"modelo":"claude-fable-5-2"`, `"modelo_antes":"claude-sonnet-5-5"`} {
		if !strings.Contains(juntos, quer) {
			t.Errorf("diário sem %s:\n%s", quer, juntos)
		}
	}
	if strings.Count(juntos, `"modelo":`) != 2 {
		t.Errorf("a repetição e a mudança de status não deviam gravar modelo:\n%s", juntos)
	}
	// O snapshot traz os campos.
	snap, _ := s.Snapshot(ctx, false)
	got := snap.Coordenadores[0].Ondas[0].US[0]
	if got.Modelo == nil || *got.Modelo != m2 || got.Esforco == nil || *got.Esforco != e1 {
		t.Fatalf("snapshot = %v %v", got.Modelo, got.Esforco)
	}
}

func TestStatusRecusaModeloInvalido(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "proj")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1")}})
	for _, v := range []string{"", "  ", "com espaço", "tab\tx", "nbsp\u00a0x", "ideo\u3000x", "em\u2003x", "nl\nx", "ctl\x1b[31m", strings.Repeat("x", LimiteModelo+1)} {
		v := v
		for nome, m := range map[string]MudancaStatus{"modelo": {Status: "exec", Modelo: &v}, "esforco": {Status: "exec", Esforco: &v}} {
			if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "1"), m); codigo(err) != "uso" {
				t.Errorf("%s %q: err = %v", nome, v, err)
			}
		}
	}
	// Recusar não grava nada.
	snap, _ := s.Snapshot(ctx, false)
	u := snap.Coordenadores[0].Ondas[0].US[0]
	if u.Status != "wait" || u.Modelo != nil {
		t.Fatalf("US mudou: %+v", u)
	}
}
