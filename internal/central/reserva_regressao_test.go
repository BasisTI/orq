package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Regressão Bloqueante 1 (R1): queda do coordenador depois de atualizar a US com pane_id e antes
// de vincular o pane na reserva não pode expirar a reserva enquanto o pane da US estiver ativo ou
// sem evidência fresca posterior ao lançamento. Inclui também transição atômica via RenovarReserva.
func TestRegressaoQuedaAntesDoVinculoETransicaoAtomica(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC))
	s.Now = now
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctx := ComMaquina(ana, MaquinaLocal{Chave: "m1", Hostname: "host-1"})
	pulsar(t, s, ctx)

	co, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "queda", Nome: "queda", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})
	if err != nil {
		t.Fatal(err)
	}
	u1, u2 := us(t, "1"), us(t, "2")

	// Reserva A com TTL curto de 5s.
	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil || rA.Geracao != 1 {
		t.Fatalf("reserva A = %+v, %v", rA, err)
	}

	// Coordenador atualiza a US para exec com pane w1:p2, mas cai ANTES de renovar a reserva com o pane.
	pane := "w1:p2"
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Pane: &pane}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)

	// Sem cache do Herdr -> deve reter (reconciliacao_pendente).
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-sem-cache", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("sem cache após queda intermediária = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Cache da máquina mostra w1:p2 em working -> deve reter (pane_ativo), sem admitir dois escritores!
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p2": {Status: "working", WorkspaceID: "w1"},
	}, nil)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("pane working após queda intermediária = %v, queria %s", err, CodigoPaneAtivo)
	}

	// Somente quando cache fresco posterior mostra w1:p2 ausente/done é que reatribui na geração 2.
	avancar(2 * time.Second)
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{}, nil)
	rB, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-reconciliado", Worktree: "/tmp/proj",
	})
	if err != nil || rB.Geracao != 2 || rB.Dono != "b" {
		t.Fatalf("reatribuição após reconciliação = %+v, %v", rB, err)
	}

	// Caso adicional: US marcada ativa (exec) sem pane_id registrado (início incerto) -> retém!
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "A2", Worktree: "/tmp/proj2", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B2", Worktree: "/tmp/proj2",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("início incerto sem pane = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Transição atômica: vincular pane + transitar US para exec na mesma transação de RenovarReserva.
	stExec, papImp, rod := "exec", "implementacao", 2
	paneB := "w1:p3"
	rB, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rB.ID, Dono: "b", Geracao: rB.Geracao, PaneID: &paneB, StatusUS: &stExec, Papel: &papImp, Rodada: &rod,
	})
	if err != nil || rB.PaneID == nil || *rB.PaneID != paneB {
		t.Fatalf("transição atômica em RenovarReserva = %+v, %v", rB, err)
	}
	uVer, err := s.verUS(ctx, refs.US{Projeto: rB.Projeto, Ref: rB.Ref})
	if err != nil || uVer.Status != "exec" || uVer.PaneID == nil || *uVer.PaneID != paneB || uVer.Rodada == nil || *uVer.Rodada != 2 {
		t.Fatalf("US após transição atômica = %+v, %v", uVer, err)
	}
	_ = r2
}

// Regressão Bloqueante 2 (R1): evidência anterior ao lançamento/vínculo (tanto cache quanto
// PaneVerificado com data antiga, sem data ou contraditório com cache atual) nunca autoriza
// reatribuição nem liberação.
func TestRegressaoEvidenciaAnteriorAoLancamento(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 18, 10, 0, 0, time.UTC))
	s.Now = now
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctx := ComMaquina(ana, MaquinaLocal{Chave: "m1", Hostname: "host-1"})
	pulsar(t, s, ctx)

	co, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "evid", Nome: "evid", Ordem: "livre", US: []refs.US{us(t, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	u1 := us(t, "1")

	// Caso `cache`: grava sessão sem panes 1s ANTES da reserva A.
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{}, nil)
	avancar(1 * time.Second)

	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pane := "w1:p2"
	stExec := "exec"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rA.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}

	// Avança 6s (cache tem apenas 7s de idade, < 1min, mas é ANTERIOR ao vínculo!) -> DEVE RETER!
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-cache-anterior", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("cache anterior ao vínculo = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Caso `antiga`: grava working após o vencimento e envia PaneVerificado de 2025-01-01 -> DEVE RETER!
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p2": {Status: "working", WorkspaceID: "w1"},
	}, nil)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-antiga", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: "w1:p2", Status: "idle", VerificadoEm: "2025-01-01T00:00:00Z"}},
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("evidência de 2025 vs cache working = %v, queria %s", err, CodigoPaneAtivo)
	}

	// PaneVerificado sem VerificadoEm também não sobrepõe cache working nem comprova ociosidade.
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-sem-data", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: "w1:p2", Status: "idle"}},
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("evidência sem data vs cache working = %v, queria %s", err, CodigoPaneAtivo)
	}

	// PaneVerificado com geração errada é ignorado.
	avancar(2 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-gen-errada", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: "w1:p2", Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: 99}},
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("evidência com geração errada = %v, queria %s", err, CodigoPaneAtivo)
	}

	// Observação posterior ao cache working, fresca e da geração correta -> autoriza reatribuição!
	rB, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "B-ok", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: "w1:p2", Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: 1}},
	})
	if err != nil || rB.Geracao != 2 {
		t.Fatalf("reatribuição com observação válida = %+v, %v", rB, err)
	}
}

// Regressão Bloqueante 3 (R1): AutorizacaoRequerida inferior não pode reduzir o mínimo exigido
// pelo Papel (implementacao e revisao exigem pelo menos mr-pronta).
func TestRegressaoMinimoAutorizacaoPorPapel(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	oPlano := onda(t, s, co, NovaOnda{
		Titulo: "so-plano",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1")},
	})
	u1 := us(t, "1")

	for _, tc := range []struct {
		nome, classe, papel, ate string
	}{
		{"implementacao com ate plano", ClasseExecutor, "implementacao", "plano"},
		{"revisao com ate plano", ClasseRevisor, "revisao", "plano"},
	} {
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: oPlano.ID, US: &u1, Classe: tc.classe, Papel: tc.papel, AutorizacaoRequerida: tc.ate,
			Dono: "a", ChaveIdempotente: "reg-" + tc.papel,
		}); codigo(err) != CodigoAutorizacaoInsuf {
			t.Errorf("%s = %v, queria %s", tc.nome, err, CodigoAutorizacaoInsuf)
		}
	}
}

// Regressão Sério 1 (R1): repetição da mesma chave idempotente e ConferirReserva não podem
// confirmar novo despacho quando a US já foi concluída (done).
func TestRegressaoRepeticaoIdempotenteEmUSConcluida(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "done", Ordem: "livre", US: []refs.US{us(t, "1")}})
	u1 := us(t, "1")

	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}

	// Repetir A antes do vencimento -> recusado com us_concluida!
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoUSConcluida {
		t.Fatalf("repetição idempotente em US done = %v, queria %s", err, CodigoUSConcluida)
	}
	// ConferirReserva também recusa US concluída!
	if _, err := s.ConferirReserva(ctx, rA.ID, "a", rA.Geracao); codigo(err) != CodigoUSConcluida {
		t.Fatalf("ConferirReserva em US done = %v, queria %s", err, CodigoUSConcluida)
	}
}

// Regressão Sério 2 (R1): caminhos equivalentes de worktree (barra final, barras duplicadas,
// segmentos . e ..) são canonicalizados antes da comparação, persistência e idempotência.
func TestRegressaoWorktreeCanonico(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "alias", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})
	u1, u2 := us(t, "1"), us(t, "2")

	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rA.Worktree == nil || *rA.Worktree != "/tmp/proj" {
		t.Fatalf("worktree persistido = %v, queria /tmp/proj", rA.Worktree)
	}

	// Retry idempotente com forma equivalente (/tmp/proj vs /tmp/proj/) bate na mesma reserva.
	rDup, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj",
	})
	if err != nil || !rDup.Idempotente || rDup.ID != rA.ID {
		t.Fatalf("idempotência canônica = %+v, %v", rDup, err)
	}

	// Outra US tentando variantes equivalentes do mesmo diretório -> worktree_ocupado!
	for i, variante := range []string{"/tmp/proj", "/tmp/proj/", "/tmp/proj///", "/tmp/./proj", "/tmp/x/../proj/"} {
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "b", ChaveIdempotente: "B-" + variante + string(rune('0'+i)), Worktree: variante,
		}); codigo(err) != CodigoWorktreeOcupado {
			t.Errorf("variante %q = %v, queria %s", variante, err, CodigoWorktreeOcupado)
		}
	}
}

// Regressão R2 Bloqueante 1: renovação/vínculo nunca pode iniciar execução ou mudar papel acima
// da autorização da onda (com ou sem --papel), nem alterar a US quando recusada.
func TestRegressaoR2RenovacaoAcimaDaAutorizacao(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{
		Titulo: "so-plano-ren",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1")},
	})
	u1 := us(t, "1")
	r, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "planejamento",
		Dono: "a", ChaveIdempotente: "r2-plano-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	pane := "w1:p2"
	stExec, stRev, stPlan := "exec", "rev", "plan"
	papImp, papRev, papPlan := "implementacao", "revisao", "planejamento"

	for _, tc := range []struct {
		nome string
		ped  PedidoRenovacao
	}{
		{"exec + implementacao", PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, Papel: &papImp}},
		{"exec sem papel", PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec}},
		{"rev sem papel", PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stRev}},
		{"só papel implementacao", PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: 1, Papel: &papImp}},
		{"só papel revisao", PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: 1, Papel: &papRev}},
	} {
		if _, err := s.RenovarReserva(ctx, &co, tc.ped); codigo(err) != CodigoAutorizacaoInsuf {
			t.Errorf("%s = %v, queria %s", tc.nome, err, CodigoAutorizacaoInsuf)
		}
	}

	// US não foi alterada por nenhuma tentativa recusada.
	uVer, err := s.verUS(ctx, refs.US{Projeto: "proj", Ref: 1})
	if err != nil || uVer.Status != "wait" || uVer.PaneID != nil {
		t.Fatalf("US alterada após recusa: %+v, %v", uVer, err)
	}

	// Transição para plan com planejamento dentro do limite da onda é permitida.
	rOK, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stPlan, Papel: &papPlan,
	})
	if err != nil || rOK.PaneID == nil || *rOK.PaneID != pane {
		t.Fatalf("transição plan em onda plano falhou: %+v, %v", rOK, err)
	}
}

// Regressão R2 Bloqueante 2: reconciliação verifica TODOS os panes relevantes (reserva + US,
// inclusive quando o pane da US divergiu do pane da reserva ou quando a US voltou para wait).
func TestRegressaoR2ReconciliacaoPaneTrocadoEWait(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC))
	s.Now = now
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctx := ComMaquina(ana, MaquinaLocal{Chave: "m1", Hostname: "host-1"})
	pulsar(t, s, ctx)

	co, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ctx, co, NovaOnda{
		Titulo: "r2-rec", Nome: "r2-rec", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")},
	})
	if err != nil {
		t.Fatal(err)
	}
	u1, u2 := us(t, "1"), us(t, "2")

	// Subcaso `troca`: reserva vincula w1:p2, depois AtualizarStatus muda US para w1:p3.
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "r2-troca-a", Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, p3, stExec := "w1:p2", "w1:p3", "exec"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r1.ID, Dono: "a", Geracao: 1, PaneID: &p2, StatusUS: &stExec, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Pane: &p3}); err != nil {
		t.Fatal(err)
	}
	avancar(1 * time.Second)
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p2": {Status: "done", WorkspaceID: "w1"},
		"w1:p3": {Status: "working", WorkspaceID: "w1"},
	}, nil)

	// Reatribuição e liberação devem bloquear por causa de w1:p3 working!
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "r2-troca-b", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("troca (reatribuir) = %v, queria %s", err, CodigoPaneAtivo)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r1.ID, Dono: "a", Geracao: 1}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("troca (liberar) = %v, queria %s", err, CodigoPaneAtivo)
	}

	// Quando ambos p2 e p3 ficam ociosos, reatribuição passa.
	avancar(1 * time.Second)
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p2": {Status: "done", WorkspaceID: "w1"},
		"w1:p3": {Status: "done", WorkspaceID: "w1"},
	}, nil)
	if rB, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "r2-troca-b-ok", Worktree: "/tmp/proj",
	}); err != nil || rB.Geracao != 2 {
		t.Fatalf("troca após ambos done = %+v, %v", rB, err)
	}

	// Subcaso `wait`: sem vínculo na reserva, US passa exec -> wait mantendo p4 working.
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "r2-wait-a", Worktree: "/tmp/proj2", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	p4 := "w1:p4"
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec", Pane: &p4}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "wait"}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p4": {Status: "working", WorkspaceID: "w1"},
	}, nil)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "r2-wait-b", Worktree: "/tmp/proj2",
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("wait com pane working (reatribuir) = %v, queria %s", err, CodigoPaneAtivo)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r2.ID, Dono: "a", Geracao: 1}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("wait com pane working (liberar) = %v, queria %s", err, CodigoPaneAtivo)
	}
}

// Regressão R2 Sério 1: renovação periódica sem --pane não apaga a proteção de início incerto.
func TestRegressaoR2RenovacaoSemPaneMantemIncerto(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 19, 10, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()

	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "inc", Ordem: "livre", US: []refs.US{us(t, "1")}})
	u1 := us(t, "1")

	r, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "inc-a",
		Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	// Renova 1s depois SEM pane -> renovada_em avança além de us.atualizado_em, mas início segue incerto!
	avancar(1 * time.Second)
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r.ID, Dono: "a", Geracao: 1, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "b", ChaveIdempotente: "inc-b", Worktree: "/tmp/proj",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("após renovação sem pane (reatribuir) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r.ID, Dono: "a", Geracao: 1}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("após renovação sem pane (liberar) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
}

// Regressão R2 Sério 2 e Menor: evidência anterior ao vínculo no mesmo segundo (sub-segundo) e
// evidência com data no futuro são sempre rejeitadas.
func TestRegressaoR2EvidenciaMesmoSegundoEFutura(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	s.Now = now
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctx := ComMaquina(ana, MaquinaLocal{Chave: "m1", Hostname: "host-1"})
	pulsar(t, s, ctx)

	co, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "subseg", Nome: "subseg", Ordem: "livre", US: []refs.US{us(t, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	u1 := us(t, "1")

	// Reserva às 12:00:00.000Z.
	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "a", ChaveIdempotente: "sub-a", Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Observação idle às 12:00:01.100Z, ANTES do vínculo às 12:00:01.900Z.
	obsAnterior := "2026-12-13T12:00:01.100Z"
	avancar(1900 * time.Millisecond) // 12:00:01.900Z
	pane, stExec := "w1:p2", "exec"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rA.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}

	// Após 6s: observação de 12:00:01.100Z (mesmo segundo, 800ms anterior) DEVE ser rejeitada!
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "sub-b-ant", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: pane, Status: "idle", VerificadoEm: obsAnterior, Geracao: 1}},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("evidência anterior no mesmo segundo (reatribuir) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: rA.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane, Status: "idle", VerificadoEm: obsAnterior, Geracao: 1},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("evidência anterior no mesmo segundo (liberar) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Cache atual working + observação idle datada 2s no futuro -> rejeitada (pane_ativo)!
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		pane: {Status: "working", WorkspaceID: "w1"},
	}, nil)
	obsFutura := now().UTC().Add(2 * time.Second).Format(time.RFC3339Nano)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao",
		Dono: "b", ChaveIdempotente: "sub-b-fut", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: pane, Status: "idle", VerificadoEm: obsFutura, Geracao: 1}},
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("evidência futura vs cache working (reatribuir) = %v, queria %s", err, CodigoPaneAtivo)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: rA.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane, Status: "idle", VerificadoEm: obsFutura, Geracao: 1},
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("evidência futura vs cache working (liberar) = %v, queria %s", err, CodigoPaneAtivo)
	}
}

// Regressão R3 Bloqueante 1: ociosidade observada depois do vínculo do pane mas ANTES da
// transição para exec no mesmo segundo (12:00:01.100 vínculo -> 12:00:01.400 idle -> 12:00:01.900 exec)
// não pode autorizar reatribuição nem liberação. Cobre também preservação do vínculo em renovação
// só de TTL e atualização separada via AtualizarStatus.
func TestRegressaoR3OciosidadeAnteriorAoInicioNoMesmoSegundo(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	s.Now = now
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctx := ComMaquina(ana, MaquinaLocal{Chave: "m1", Hostname: "host-1"})
	pulsar(t, s, ctx)

	co, err := s.RegistrarCoord(ctx, Registro{Nome: "a", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "r3-seg", Nome: "r3-seg", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})
	if err != nil {
		t.Fatal(err)
	}
	u1, u2 := us(t, "1"), us(t, "2")

	// Caso A: transição via RenovarReserva no mesmo segundo do vínculo.
	rA, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r3-seg-a",
		Worktree: "/tmp/proj", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	avancar(1100 * time.Millisecond) // 12:00:01.100Z
	pane := "w1:p2"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rA.ID, Dono: "a", Geracao: 1, PaneID: &pane, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}
	obsEntre := "2026-12-13T12:00:01.400Z"
	avancar(800 * time.Millisecond) // 12:00:01.900Z
	stExec, papImp := "exec", "implementacao"
	rA, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rA.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, Papel: &papImp, TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Renovação só de TTL posterior não apaga pane_id nem ultimo_inicio_em.
	avancar(1 * time.Second)
	rA, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rA.ID, Dono: "a", Geracao: 1, TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil || rA.PaneID == nil || *rA.PaneID != pane {
		t.Fatalf("renovação só de TTL apagou vínculo: %+v, %v", rA, err)
	}
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "b", ChaveIdempotente: "r3-seg-b", Worktree: "/tmp/proj",
		PanesVerificados: []PaneVerificado{{PaneID: pane, Status: "idle", VerificadoEm: obsEntre, Geracao: 1}},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("evidência entre vínculo e exec (reatribuir) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: rA.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane, Status: "idle", VerificadoEm: obsEntre, Geracao: 1},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("evidência entre vínculo e exec (liberar) = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Caso B: início via AtualizarStatus separado no mesmo segundo do vínculo.
	rB, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r3-seg-u2-a",
		Worktree: "/tmp/proj2", TTLMS: (5 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pane2 := "w1:p9"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rB.ID, Dono: "a", Geracao: 1, PaneID: &pane2, TTLMS: (5 * time.Second).Milliseconds(),
	}); err != nil {
		t.Fatal(err)
	}
	avancar(200 * time.Millisecond)
	obsAntesStatus := now().UTC().Format(time.RFC3339Nano)
	avancar(300 * time.Millisecond)
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec", Pane: &pane2, Papel: &papImp}); err != nil {
		t.Fatal(err)
	}
	avancar(6 * time.Second)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "b", ChaveIdempotente: "r3-seg-u2-b", Worktree: "/tmp/proj2",
		PanesVerificados: []PaneVerificado{{PaneID: pane2, Status: "idle", VerificadoEm: obsAntesStatus, Geracao: 1}},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("evidência antes de AtualizarStatus no mesmo segundo = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
}

// Regressão R3 Bloqueante 2: validação centralizada entre reserva e US bloqueia implementação
// acima do limite da onda em AtualizarStatus (com reserva ativa), RenovarReserva (com campos
// omitidos), ConferirReserva e repetição idempotente — preservando clientes sem reserva e
// liberação segura.
func TestRegressaoR3AutorizacaoEfetivaCentralizada(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{
		Titulo: "r3-efetivo",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1"), us(t, "2")},
	})
	u1, u2 := us(t, "1"), us(t, "2")
	papImp, pane := "implementacao", "w1:p2"

	// 1) Cliente SEM reserva continua funcionando normalmente em AtualizarStatus (compatibilidade).
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec", Papel: &papImp, Pane: &pane}); err != nil {
		t.Fatalf("AtualizarStatus sem reserva foi quebrado: %v", err)
	}
	// Se alguém tentar reservar u2 (já em exec/implementacao) na onda plano -> bloqueado!
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r3-u2-bloq",
	}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("reservar US já em exec numa onda plano = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}

	// 2) Com reserva ativa em u1 numa onda plano: AtualizarStatus tentando elevar para exec/implementacao é recusado!
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r3-u1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Papel: &papImp, Pane: &pane}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("AtualizarStatus exec em onda plano com reserva ativa = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}

	// 3) Mesmo que a US chegue a exec/implementacao por fora (ex.: estado legado pré-existente),
	// RenovarReserva (só com pane), ConferirReserva e repetição idempotente TODOS recusam,
	// mas LiberarReserva segura continua permitida!
	if _, err := s.db.ExecContext(ctx, `UPDATE us SET status = 'exec', papel = 'implementacao', pane_id = $1 WHERE projeto = 'proj' AND ref = 1`, pane); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r1.ID, Dono: "a", Geracao: 1, PaneID: &pane}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("RenovarReserva com US já em exec/implementacao = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	if _, err := s.ConferirReserva(ctx, r1.ID, "a", 1); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("ConferirReserva com US já em exec/implementacao = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r3-u1",
	}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("repetição idempotente com US já em exec/implementacao = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	// Liberação segura segue permitida quando o pane é comprovadamente ocioso!
	avancar(2 * time.Second)
	if lib, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r1.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane, Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: 1},
	}); err != nil || lib.Estado != ReservaLiberada {
		t.Fatalf("liberação segura bloqueada indevidamente: %+v, %v", lib, err)
	}
}

// Regressão R3 Sério 1: preencher papel na renovação atualiza papel_atual sem alterar a
// identidade imutável do pedido original, mantendo a repetição idempotente íntegra.
func TestRegressaoR3IdentidadeImutavelNaRepeticao(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "r3-retry", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{us(t, "1")}})
	u1 := us(t, "1")

	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	pane, stExec, papImp := "w1:p2", "exec", "implementacao"
	rRen, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r1.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, Papel: &papImp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rRen.Papel != nil || rRen.PapelAtual == nil || *rRen.PapelAtual != "implementacao" {
		t.Fatalf("identidade vs estado mutável = papel:%v papel_atual:%v", rRen.Papel, rRen.PapelAtual)
	}

	// Repetir integralmente o pedido original (sem papel) recupera a mesma reserva com Idempotente=true!
	rDup, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "A", Worktree: "/tmp/proj",
	})
	if err != nil || !rDup.Idempotente || rDup.ID != r1.ID {
		t.Fatalf("repetição do pedido original após renovação com papel = %+v, %v", rDup, err)
	}
}

// Regressão R4 Sério: quando a US em wait conserva papel anterior (ex.: implementacao) em onda
// plano e o pedido solicita planejamento sem substituir o papel na US, criação, repetição,
// renovação sem StatusUS e conferência devem concordar (recusar sem alocar vaga inutilizável).
// Quando a US tem o papel efetivamente atualizado para planejamento (por etapas ou via renovação
// com StatusUS=plan), todas passam e concordam.
func TestRegressaoR4DivergenciaPapelPersistidoESolicitado(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{
		Titulo: "r4-papel",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1"), us(t, "2")},
	})
	u1, u2 := us(t, "1"), us(t, "2")
	papImp, papPlan := "implementacao", "planejamento"

	// Cliente existente (sem reserva) vai a exec/implementacao e volta a wait mantendo papel implementacao.
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Papel: &papImp}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "wait"}); err != nil {
		t.Fatal(err)
	}

	// Criação com papel planejamento recusa imediatamente (sem alocar vaga inutilizável) e repetição concorda.
	for i := 0; i < 2; i++ {
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "planejamento",
			Dono: "a", ChaveIdempotente: "r4-a",
		}); codigo(err) != CodigoAutorizacaoInsuf {
			t.Fatalf("tentativa %d = %v, queria %s", i+1, err, CodigoAutorizacaoInsuf)
		}
	}
	cap, err := s.CapacidadeMaquina(ctx, 0)
	if err != nil || cap.EmUso.Executor != 0 {
		t.Fatalf("vaga alocada indevidamente: %+v, %v", cap, err)
	}

	// Recuperação por etapas: atualizar US para plan com planejamento -> criação, repetição,
	// conferência e renovação todas concordam!
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "plan", Papel: &papPlan}); err != nil {
		t.Fatal(err)
	}
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "planejamento",
		Dono: "a", ChaveIdempotente: "r4-a",
	})
	if err != nil {
		t.Fatalf("criação após atualizar papel da US: %v", err)
	}
	if rDup, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "planejamento",
		Dono: "a", ChaveIdempotente: "r4-a",
	}); err != nil || !rDup.Idempotente || rDup.ID != r1.ID {
		t.Fatalf("repetição idempotente = %+v, %v", rDup, err)
	}
	if _, err := s.ConferirReserva(ctx, r1.ID, "a", 1); err != nil {
		t.Fatalf("ConferirReserva = %v", err)
	}
	pane := "w1:p2"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r1.ID, Dono: "a", Geracao: 1, PaneID: &pane, Papel: &papPlan}); err != nil {
		t.Fatalf("RenovarReserva = %v", err)
	}
	if _, err := s.ConferirReserva(ctx, r1.ID, "a", 1); err != nil {
		t.Fatalf("ConferirReserva após renovar = %v", err)
	}

	// Variante de renovação com estado legado na US (us.papel=implementacao):
	// sem StatusUS (não grava na US) -> recusa; com StatusUS=plan + Papel=planejamento (grava na US) -> aceita e ConferirReserva concorda!
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Papel: "planejamento",
		Dono: "a", ChaveIdempotente: "r4-u2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE us SET papel = 'implementacao' WHERE projeto = 'proj' AND ref = 2`); err != nil {
		t.Fatal(err)
	}
	pane2, stPlan := "w1:p3", "plan"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r2.ID, Dono: "a", Geracao: 1, PaneID: &pane2, Papel: &papPlan}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("renovar sem StatusUS mantendo papel implementacao na US = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r2.ID, Dono: "a", Geracao: 1, PaneID: &pane2, StatusUS: &stPlan, Papel: &papPlan}); err != nil {
		t.Fatalf("renovar substituindo efetivamente papel na US = %v", err)
	}
	if _, err := s.ConferirReserva(ctx, r2.ID, "a", 1); err != nil {
		t.Fatalf("ConferirReserva após substituição efetiva = %v", err)
	}
}

// Regressão R4 Menor: repetir AtualizarStatus sem mudança real (alterada=false) não avança
// ultimo_inicio_em nem invalida evidência de ociosidade posterior ao início real.
func TestRegressaoR4RepetirStatusSemMudancaPreservaMarco(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "r4-rep", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})
	u1, u2 := us(t, "1"), us(t, "2")

	// Caso A: repetir o mesmo AtualizarStatus (no-op) preserva o marco de 12:00:01.100Z.
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r4-rep-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	avancar(1100 * time.Millisecond) // 12:00:01.100Z
	pane, stExec, papImp := "w1:p2", "exec", "implementacao"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r1.ID, Dono: "a", Geracao: 1, PaneID: &pane, StatusUS: &stExec, Papel: &papImp,
	}); err != nil {
		t.Fatal(err)
	}
	obsIdle := "2026-12-13T12:00:01.400Z"
	avancar(800 * time.Millisecond) // 12:00:01.900Z
	_, mudou, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Pane: &pane, Papel: &papImp})
	if err != nil || mudou {
		t.Fatalf("repetição no-op: mudou=%v, err=%v", mudou, err)
	}
	// Evidência de 12:00:01.400Z continua válida e libera a vaga!
	if lib, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r1.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane, Status: "idle", VerificadoEm: obsIdle, Geracao: 1},
	}); err != nil || lib.Estado != ReservaLiberada {
		t.Fatalf("liberação após no-op falhou: %+v, %v", lib, err)
	}

	// Caso B (controle): transição real (rodada 1 -> 2) atualiza ultimo_inicio_em e invalida evidência anterior.
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "r4-rep-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	pane2, rod1, rod2 := "w1:p3", 1, 2
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r2.ID, Dono: "a", Geracao: 1, PaneID: &pane2, StatusUS: &stExec, Papel: &papImp, Rodada: &rod1,
	}); err != nil {
		t.Fatal(err)
	}
	avancar(300 * time.Millisecond)
	obsAntes := now().UTC().Format(time.RFC3339Nano)
	avancar(300 * time.Millisecond)
	_, mudou, err = s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec", Rodada: &rod2})
	if err != nil || !mudou {
		t.Fatalf("mudança real de rodada: mudou=%v, err=%v", mudou, err)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r2.ID, Dono: "a", Geracao: 1,
		PaneVerificado: &PaneVerificado{PaneID: pane2, Status: "idle", VerificadoEm: obsAntes, Geracao: 1},
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("liberação com evidência anterior à mudança real = %v, queria %s", err, CodigoReconciliacaoPendente)
	}
}
