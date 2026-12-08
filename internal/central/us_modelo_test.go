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

func TestModelosSeparadosCoordenadorExecutorERevisor(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()

	// Coordenador registrado com modelo e esforço.
	a, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj", Modelo: "claude-opus-4-6", Esforco: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Modelo == nil || *a.Modelo != "claude-opus-4-6" || a.Esforco == nil || *a.Esforco != "high" {
		t.Fatalf("coord = %+v", a)
	}
	// Onda sem --modelo herda o modelo do coordenador.
	o1 := onda(t, s, a, NovaOnda{Titulo: "onda herdada", US: []refs.US{us(t, "1")}})
	if o1.Modelo == nil || *o1.Modelo != "claude-opus-4-6" || o1.Esforco == nil || *o1.Esforco != "high" {
		t.Fatalf("onda herdada = %+v", o1)
	}
	// Onda com --modelo próprio sobrescreve o do coordenador.
	mOnda, eOnda := "gemini-4-neon-medium", "medium"
	o2 := onda(t, s, a, NovaOnda{Titulo: "onda própria", Modelo: &mOnda, Esforco: &eOnda, US: []refs.US{us(t, "2")}})
	if o2.Modelo == nil || *o2.Modelo != mOnda || o2.Esforco == nil || *o2.Esforco != eOnda {
		t.Fatalf("onda própria = %+v", o2)
	}

	// Executor em exec grava modelo_executor e esforco_executor.
	mExec, eExec := "claude-sonnet-5-5", "medium"
	u, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Modelo: &mExec, Esforco: &eExec})
	if err != nil || !alterada {
		t.Fatalf("exec = %v, %v", alterada, err)
	}
	if u.ModeloExecutor == nil || *u.ModeloExecutor != mExec || u.EsforcoExecutor == nil || *u.EsforcoExecutor != eExec || u.ModeloRevisor != nil {
		t.Fatalf("após exec = %+v", u)
	}

	// Revisor em rev grava modelo_revisor sem apagar modelo_executor nem herdar esforco_executor.
	mRev := "gpt-5.5"
	u, alterada, err = s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "rev", Modelo: &mRev})
	if err != nil || !alterada {
		t.Fatalf("rev = %v, %v", alterada, err)
	}
	if u.ModeloExecutor == nil || *u.ModeloExecutor != mExec || u.EsforcoExecutor == nil || *u.EsforcoExecutor != eExec {
		t.Fatalf("executor foi sobrescrito: %+v", u)
	}
	if u.ModeloRevisor == nil || *u.ModeloRevisor != mRev || u.EsforcoRevisor != nil {
		t.Fatalf("revisor incorreto: %+v", u)
	}

	// Revisor com o mesmo modelo do executor ainda grava modelo_revisor.
	_, _, err = s.AtualizarStatus(ctx, &a, us(t, "2"), MudancaStatus{Status: "exec", Modelo: &mRev})
	if err != nil {
		t.Fatal(err)
	}
	u2, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "2"), MudancaStatus{Status: "rev", Modelo: &mRev})
	if err != nil || !alterada || u2.ModeloExecutor == nil || *u2.ModeloExecutor != mRev || u2.ModeloRevisor == nil || *u2.ModeloRevisor != mRev {
		t.Fatalf("mesmo modelo exec/rev = %+v, %v, %v", u2, alterada, err)
	}

	// Snapshot traz tudo.
	snap, err := s.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	gotCoord := snap.Coordenadores[0]
	if gotCoord.Modelo == nil || *gotCoord.Modelo != "claude-opus-4-6" {
		t.Fatalf("snapshot coord = %+v", gotCoord)
	}
	gotUS := gotCoord.Ondas[0].US[0]
	if gotUS.ModeloExecutor == nil || *gotUS.ModeloExecutor != mExec || gotUS.ModeloRevisor == nil || *gotUS.ModeloRevisor != mRev {
		t.Fatalf("snapshot us = %+v", gotUS)
	}
}

func TestTransicaoPreservaExecutorLegadoSemColunaPapel(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "proj")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1")}})
	// Simula US legada em exec apenas com modelo/esforco (sem modelo_executor preenchido).
	cru(t, s, `UPDATE us SET status = 'exec', papel = 'implementacao', modelo = 'claude-sonnet-5-5', esforco = 'medium', modelo_executor = NULL, esforco_executor = NULL WHERE projeto = 'proj' AND ref = 1`)

	mRev := "gpt-5.5"
	u, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "rev", Modelo: &mRev})
	if err != nil || !alterada {
		t.Fatalf("rev = %v, %v", alterada, err)
	}
	if u.ModeloExecutor == nil || *u.ModeloExecutor != "claude-sonnet-5-5" || u.EsforcoExecutor == nil || *u.EsforcoExecutor != "medium" {
		t.Fatalf("executor legado não preservado: %+v", u)
	}
	if u.ModeloRevisor == nil || *u.ModeloRevisor != mRev || u.EsforcoRevisor != nil {
		t.Fatalf("revisor incorreto: %+v", u)
	}
}

// Alternar status sem informar modelo na etapa intermediária não pode atribuir o modelo do
// papel anterior ao papel oposto em nenhum dos dois sentidos (achado da revisão r2).
func TestEtapaIntermediariaSemModeloNaoAtribuiOutroPapel(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "proj")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1"), us(t, "2")}})

	m1, e1, m2 := "claude-sonnet-5-5", "medium", "gpt-5.5"

	// Sentido 1: exec --modelo A --esforco E -> rev -> exec --modelo B (revisor continua nulo).
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Modelo: &m1, Esforco: &e1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "rev"}); err != nil {
		t.Fatal(err)
	}
	u1, _, err := s.AtualizarStatus(ctx, &a, us(t, "1"), MudancaStatus{Status: "exec", Modelo: &m2})
	if err != nil {
		t.Fatal(err)
	}
	if u1.ModeloExecutor == nil || *u1.ModeloExecutor != m2 {
		t.Fatalf("u1 executor = %v, queria %s", u1.ModeloExecutor, m2)
	}
	if u1.ModeloRevisor != nil || u1.EsforcoRevisor != nil {
		t.Fatalf("u1 revisor devia ficar nulo: modelo=%v esforco=%v", u1.ModeloRevisor, u1.EsforcoRevisor)
	}

	// Sentido 2: rev --modelo A --esforco E -> exec -> rev --modelo B (executor continua nulo).
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "2"), MudancaStatus{Status: "rev", Modelo: &m1, Esforco: &e1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "2"), MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	u2, _, err := s.AtualizarStatus(ctx, &a, us(t, "2"), MudancaStatus{Status: "rev", Modelo: &m2})
	if err != nil {
		t.Fatal(err)
	}
	if u2.ModeloRevisor == nil || *u2.ModeloRevisor != m2 {
		t.Fatalf("u2 revisor = %v, queria %s", u2.ModeloRevisor, m2)
	}
	if u2.ModeloExecutor != nil || u2.EsforcoExecutor != nil {
		t.Fatalf("u2 executor devia ficar nulo: modelo=%v esforco=%v", u2.ModeloExecutor, u2.EsforcoExecutor)
	}
}
