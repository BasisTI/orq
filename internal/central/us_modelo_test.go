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

func TestReservaRenovarPersisteModeloEEsforcoPorPapel(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "1"), us(t, "2")}})

	u1 := us(t, "proj/1")
	res1, err := s.ReservarCapacidade(ctx, &a, PedidoReserva{
		OndaID:           o.ID,
		US:               &u1,
		Classe:           ClasseExecutor,
		ChaveIdempotente: "k-plan-exec",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade u1: %v", err)
	}

	// 1. Planejamento: grava modelo e esforco, sem preencher executor nem revisor.
	panePlan := "w7:pPL"
	stPlan, papPlan, rod1 := "plan", "planejamento", 1
	mPlan, ePlan := "gemini-4-neon-medium", "medium"
	if _, err := s.RenovarReserva(ctx, &a, PedidoRenovacao{
		ID:       res1.ID,
		Dono:     res1.Dono,
		Geracao:  res1.Geracao,
		PaneID:   &panePlan,
		StatusUS: &stPlan,
		Papel:    &papPlan,
		Rodada:   &rod1,
		Modelo:   &mPlan,
		Esforco:  &ePlan,
	}); err != nil {
		t.Fatalf("RenovarReserva plan: %v", err)
	}
	got, err := s.verUS(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "plan" || got.Modelo == nil || *got.Modelo != mPlan || got.Esforco == nil || *got.Esforco != ePlan {
		t.Fatalf("plan modelo/esforco = %+v", got)
	}
	if got.ModeloExecutor != nil || got.EsforcoExecutor != nil || got.ModeloRevisor != nil || got.EsforcoRevisor != nil {
		t.Fatalf("plan não devia preencher executor/revisor: %+v", got)
	}

	// 2. Implementação: grava modelo, esforco, modelo_executor e esforco_executor.
	stExec, papExec := "exec", "implementacao"
	mExec, eExec := "claude-sonnet-5-5", "high"
	if _, err := s.RenovarReserva(ctx, &a, PedidoRenovacao{
		ID:       res1.ID,
		Dono:     res1.Dono,
		Geracao:  res1.Geracao,
		StatusUS: &stExec,
		Papel:    &papExec,
		Rodada:   &rod1,
		Modelo:   &mExec,
		Esforco:  &eExec,
	}); err != nil {
		t.Fatalf("RenovarReserva exec: %v", err)
	}
	got, err = s.verUS(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "exec" || got.Modelo == nil || *got.Modelo != mExec || got.Esforco == nil || *got.Esforco != eExec {
		t.Fatalf("exec modelo/esforco = %+v", got)
	}
	if got.ModeloExecutor == nil || *got.ModeloExecutor != mExec || got.EsforcoExecutor == nil || *got.EsforcoExecutor != eExec {
		t.Fatalf("exec modelo_executor/esforco_executor = %+v", got)
	}
	if got.ModeloRevisor != nil || got.EsforcoRevisor != nil {
		t.Fatalf("exec não devia preencher revisor: %+v", got)
	}

	// 3. Renovação sem modelo/esforco preserva valores já gravados.
	rod2 := 2
	if _, err := s.RenovarReserva(ctx, &a, PedidoRenovacao{
		ID:       res1.ID,
		Dono:     res1.Dono,
		Geracao:  res1.Geracao,
		StatusUS: &stExec,
		Papel:    &papExec,
		Rodada:   &rod2,
	}); err != nil {
		t.Fatalf("RenovarReserva preservar: %v", err)
	}
	got, err = s.verUS(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Modelo == nil || *got.Modelo != mExec || got.Esforco == nil || *got.Esforco != eExec ||
		got.ModeloExecutor == nil || *got.ModeloExecutor != mExec || got.EsforcoExecutor == nil || *got.EsforcoExecutor != eExec {
		t.Fatalf("preservação falhou: %+v", got)
	}

	// 4. Revisão (nova reserva): grava modelo e modelo_revisor sem apagar executor nem herdar esforco_executor.
	if _, err := s.LiberarReserva(ctx, &a, PedidoLiberacao{
		ID:             res1.ID,
		Dono:           res1.Dono,
		Geracao:        res1.Geracao,
		PaneVerificado: &PaneVerificado{PaneID: panePlan, Status: "done", VerificadoEm: s.agora(), Geracao: res1.Geracao},
	}); err != nil {
		t.Fatalf("LiberarReserva res1: %v", err)
	}
	resRev, err := s.ReservarCapacidade(ctx, &a, PedidoReserva{
		OndaID:           o.ID,
		US:               &u1,
		Classe:           ClasseRevisor,
		ChaveIdempotente: "k-rev",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade rev: %v", err)
	}
	paneRev := "w7:pRV"
	stRev, papRev := "rev", "revisao"
	mRev := "gpt-5.5"
	if _, err := s.RenovarReserva(ctx, &a, PedidoRenovacao{
		ID:       resRev.ID,
		Dono:     resRev.Dono,
		Geracao:  resRev.Geracao,
		PaneID:   &paneRev,
		StatusUS: &stRev,
		Papel:    &papRev,
		Rodada:   &rod1,
		Modelo:   &mRev,
	}); err != nil {
		t.Fatalf("RenovarReserva rev: %v", err)
	}
	got, err = s.verUS(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "rev" || got.Modelo == nil || *got.Modelo != mRev {
		t.Fatalf("rev modelo = %+v", got)
	}
	if got.ModeloRevisor == nil || *got.ModeloRevisor != mRev || got.EsforcoRevisor != nil {
		t.Fatalf("rev modelo_revisor/esforco_revisor = %+v", got)
	}
	if got.ModeloExecutor == nil || *got.ModeloExecutor != mExec || got.EsforcoExecutor == nil || *got.EsforcoExecutor != eExec {
		t.Fatalf("rev apagou executor: %+v", got)
	}

	// Diário registra trocas de modelo, executor e revisor.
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
	for _, quer := range []string{
		`"modelo":"gemini-4-neon-medium"`,
		`"modelo":"claude-sonnet-5-5"`,
		`"modelo_antes":"gemini-4-neon-medium"`,
		`"modelo_executor":"claude-sonnet-5-5"`,
		`"esforco_executor":"high"`,
		`"modelo_revisor":"gpt-5.5"`,
	} {
		if !strings.Contains(juntos, quer) {
			t.Errorf("diário sem %s:\n%s", quer, juntos)
		}
	}

	// 5. Validação: modelo ou esforço inválido é rejeitado com erro de uso sem alterar a US.
	u2 := us(t, "proj/2")
	res2, err := s.ReservarCapacidade(ctx, &a, PedidoReserva{
		OndaID:           o.ID,
		US:               &u2,
		Classe:           ClasseExecutor,
		ChaveIdempotente: "k-inv",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade u2: %v", err)
	}
	pane2 := "w7:p2"
	inv := "com espaço"
	if _, err := s.RenovarReserva(ctx, &a, PedidoRenovacao{
		ID:       res2.ID,
		Dono:     res2.Dono,
		Geracao:  res2.Geracao,
		PaneID:   &pane2,
		StatusUS: &stExec,
		Modelo:   &inv,
	}); codigo(err) != "uso" {
		t.Fatalf("modelo inválido = %v, queria uso", err)
	}
	got2, err := s.verUS(ctx, u2)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != "wait" || got2.Modelo != nil {
		t.Fatalf("US 2 mudou após erro de validação: %+v", got2)
	}
}
