package central

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func relogioFixo(t time.Time) (func() time.Time, func(time.Duration)) {
	var mu sync.Mutex
	cur := t
	return func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		}, func(d time.Duration) {
			mu.Lock()
			cur = cur.Add(d)
			mu.Unlock()
		}
}

func gravarHerdrTeste(t *testing.T, s *Store, ctx context.Context, panes map[string]PaneHerdr, erro *Erro) {
	t.Helper()
	var val any
	if panes != nil {
		val = SessaoHerdr{Panes: panes, Workspaces: map[string]WorkspaceHerdr{"w1": {Rotulo: "ws"}}}
	}
	if err := s.GravarCache(ctx, FonteHerdr, "", val, erro); err != nil {
		t.Fatalf("gravar cache herdr: %v", err)
	}
}

func TestProximaUSSemEfeitosColaterais(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{
		Titulo: "livre",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1"), us(t, "2")},
	})

	eventosAntes, err := s.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.ProximaUS(ctx, o.ID)
	if err != nil || p.US == nil || p.US.Chave != "proj/1" {
		t.Fatalf("ProximaUS = %+v, %v", p, err)
	}
	eventosDepois, err := s.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(eventosDepois) != len(eventosAntes) {
		t.Fatalf("ProximaUS gerou evento no diário: antes=%d depois=%d", len(eventosAntes), len(eventosDepois))
	}
	rs, err := s.ListarReservas(ctx, FiltroReservas{OndaID: o.ID})
	if err != nil || len(rs) != 0 {
		t.Fatalf("ProximaUS criou reservas: %+v, %v", rs, err)
	}
	cap, err := s.CapacidadeMaquina(ctx, 0)
	if err != nil || cap.EmUso != (LimitesCapacidade{}) || cap.Limites != LimitesPadrao() {
		t.Fatalf("capacidade após ProximaUS = %+v, %v", cap, err)
	}
}

func TestReservaCapacidadePadraoEClasses(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	var lista []refs.US
	for i := 1; i <= 15; i++ {
		lista = append(lista, us(t, fmt.Sprint(i)))
	}
	o := onda(t, s, co, NovaOnda{Titulo: "cap", Ordem: "livre", US: lista})

	// Configuração padrão: 4 executores, 4 revisores, 3 builds pesados.
	cap, err := s.CapacidadeMaquina(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cap.Limites.Executor != 4 || cap.Limites.Revisor != 4 || cap.Limites.BuildPesado != 3 {
		t.Fatalf("limites padrão = %+v, queria 4/4/3", cap.Limites)
	}

	// Reserva 4 executores (US 1..4) -> 5º (US 5) falha.
	for i := 1; i <= 4; i++ {
		u := us(t, fmt.Sprint(i))
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: o.ID, US: &u, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: fmt.Sprintf("exec-%d", i),
		}); err != nil {
			t.Fatalf("executor %d: %v", i, err)
		}
	}
	u5 := us(t, "5")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u5, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "exec-5",
	}); codigo(err) != CodigoCapacidadeEsgotada {
		t.Fatalf("5º executor = %v, queria %s", err, CodigoCapacidadeEsgotada)
	}

	// Reserva 4 revisores (US 5..8) -> cota independente de executor; 5º (US 9) falha.
	for i := 5; i <= 8; i++ {
		u := us(t, fmt.Sprint(i))
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: o.ID, US: &u, Classe: ClasseRevisor, Dono: "a", ChaveIdempotente: fmt.Sprintf("rev-%d", i),
		}); err != nil {
			t.Fatalf("revisor %d: %v", i, err)
		}
	}
	u9 := us(t, "9")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u9, Classe: ClasseRevisor, Dono: "a", ChaveIdempotente: "rev-9",
	}); codigo(err) != CodigoCapacidadeEsgotada {
		t.Fatalf("5º revisor = %v, queria %s", err, CodigoCapacidadeEsgotada)
	}

	// Reserva 3 builds pesados (US 9..11) -> 4º (US 12) falha.
	for i := 9; i <= 11; i++ {
		u := us(t, fmt.Sprint(i))
		if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
			OndaID: o.ID, US: &u, Classe: ClasseBuildPesado, Dono: "a", ChaveIdempotente: fmt.Sprintf("build-%d", i),
		}); err != nil {
			t.Fatalf("build %d: %v", i, err)
		}
	}
	u12 := us(t, "12")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u12, Classe: ClasseBuildPesado, Dono: "a", ChaveIdempotente: "build-12",
	}); codigo(err) != CodigoCapacidadeEsgotada {
		t.Fatalf("4º build = %v, queria %s", err, CodigoCapacidadeEsgotada)
	}

	cap, err = s.CapacidadeMaquina(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cap.EmUso != (LimitesCapacidade{Executor: 4, Revisor: 4, BuildPesado: 3}) || cap.Livres != (LimitesCapacidade{}) {
		t.Fatalf("capacidade lotada = %+v", cap)
	}
}

func TestReservaConcorrenteUmaVaga(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	var lista []refs.US
	for i := 1; i <= 12; i++ {
		lista = append(lista, us(t, fmt.Sprint(i)))
	}
	o := onda(t, s, co, NovaOnda{Titulo: "conc", Ordem: "livre", US: lista})
	if _, err := s.DefinirCapacidadeMaquina(ctx, 0, LimitesCapacidade{Executor: 1, Revisor: 4, BuildPesado: 3}); err != nil {
		t.Fatal(err)
	}

	const N = 12
	largada := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var ganhas []Reserva
	var codigos []string
	for i := 1; i <= N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-largada
			u := us(t, fmt.Sprint(idx))
			r, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
				OndaID:           o.ID,
				US:               &u,
				Classe:           ClasseExecutor,
				Dono:             fmt.Sprintf("coord-%d", idx),
				ChaveIdempotente: fmt.Sprintf("conc-1vaga-%d", idx),
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ganhas = append(ganhas, r)
			} else {
				codigos = append(codigos, codigo(err))
			}
		}(i)
	}
	close(largada)
	wg.Wait()

	if len(ganhas) != 1 {
		t.Fatalf("ganhas = %d (%+v), queria exatamente 1", len(ganhas), ganhas)
	}
	if len(codigos) != N-1 {
		t.Fatalf("erros = %d, queria %d", len(codigos), N-1)
	}
	for _, c := range codigos {
		if c != CodigoCapacidadeEsgotada {
			t.Errorf("código de erro inesperado: %q (queria %s)", c, CodigoCapacidadeEsgotada)
		}
	}
	ativas, err := s.ListarReservas(ctx, FiltroReservas{OndaID: o.ID, ApenasAtivas: true})
	if err != nil || len(ativas) != 1 {
		t.Fatalf("reservas ativas no banco = %d, %v", len(ativas), err)
	}
}

func TestReservaConcorrenteWorktreeExclusivo(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{
		Titulo: "wt",
		Ordem:  "livre",
		US:     []refs.US{us(t, "1"), us(t, "2"), us(t, "3")},
	})

	const N = 6
	largada := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var ganhas []Reserva
	var erros []string
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-largada
			u := us(t, fmt.Sprint((idx%2)+1))
			r, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
				OndaID:           o.ID,
				US:               &u,
				Classe:           ClasseExecutor,
				Dono:             fmt.Sprintf("coord-%d", idx),
				ChaveIdempotente: fmt.Sprintf("wt-conc-%d", idx),
				Worktree:         "/wt/compartilhado",
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ganhas = append(ganhas, r)
			} else {
				erros = append(erros, codigo(err))
			}
		}(i)
	}
	close(largada)
	wg.Wait()

	if len(ganhas) != 1 {
		t.Fatalf("ganhas no mesmo worktree = %d, queria 1", len(ganhas))
	}
	vencedor := ganhas[0]

	// Mesmo dono na mesma US pode reservar build_pesado no próprio worktree.
	uVenc := refs.US{Projeto: vencedor.Projeto, Ref: vencedor.Ref}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID:           o.ID,
		US:               &uVenc,
		Classe:           ClasseBuildPesado,
		Dono:             vencedor.Dono,
		ChaveIdempotente: "build-mesmo-dono",
		Worktree:         "/wt/compartilhado",
	}); err != nil {
		t.Fatalf("build_pesado do mesmo dono/US falhou: %v", err)
	}

	// Outro dono ou outra US tentando build_pesado ou revisor no mesmo worktree é recusado.
	u3 := us(t, "3")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID:           o.ID,
		US:               &u3,
		Classe:           ClasseBuildPesado,
		Dono:             "intruso",
		ChaveIdempotente: "build-intruso",
		Worktree:         "/wt/compartilhado",
	}); codigo(err) != CodigoWorktreeOcupado {
		t.Fatalf("build de outra US no mesmo worktree = %v, queria %s", err, CodigoWorktreeOcupado)
	}
}

func TestReservaIdempotenteEDivergente(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "idem", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})

	u1, u2 := us(t, "1"), us(t, "2")
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "k1", Worktree: "/wt/1",
	})
	if err != nil || r1.Idempotente || r1.Geracao != 1 {
		t.Fatalf("primeira reserva = %+v, %v", r1, err)
	}

	// Retry idêntico devolve a mesma reserva com Idempotente=true e sem gastar segunda vaga.
	r1Dup, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "k1", Worktree: "/wt/1",
	})
	if err != nil || !r1Dup.Idempotente || r1Dup.ID != r1.ID || r1Dup.Geracao != r1.Geracao {
		t.Fatalf("retry idempotente = %+v, %v", r1Dup, err)
	}

	// Outro dono com a mesma chave -> rejeitado.
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "b", ChaveIdempotente: "k1", Worktree: "/wt/1",
	}); codigo(err) != CodigoChaveIdempotenteUso {
		t.Fatalf("outro dono = %v, queria %s", err, CodigoChaveIdempotenteUso)
	}

	// Mesmo dono, mas US diferente -> divergente.
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "k1", Worktree: "/wt/1",
	}); codigo(err) != CodigoChaveIdempotenteDiv {
		t.Fatalf("US divergente = %v, queria %s", err, CodigoChaveIdempotenteDiv)
	}

	// Depois de liberada, a mesma chave não ressuscita a reserva.
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r1.ID, Dono: "a", Geracao: r1.Geracao}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "k1", Worktree: "/wt/1",
	}); codigo(err) != CodigoReservaEncerrada {
		t.Fatalf("chave após liberação = %v, queria %s", err, CodigoReservaEncerrada)
	}
}

func TestReservaAutorizacaoDependenciasEOrdem(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")

	// Onda autorizada só até plano recusa implementação/merge.
	oPlano := onda(t, s, co, NovaOnda{
		Titulo: "so-plano",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{us(t, "10")},
	})
	u10 := us(t, "10")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oPlano.ID, US: &u10, Classe: ClasseExecutor, Papel: "implementacao", Dono: "a", ChaveIdempotente: "p1",
	}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("implementacao em onda plano = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oPlano.ID, US: &u10, Classe: ClasseExecutor, Papel: "planejamento", Dono: "a", ChaveIdempotente: "p2",
	}); err != nil {
		t.Fatalf("planejamento em onda plano falhou: %v", err)
	}

	// Onda estrita com dependências.
	oEst := onda(t, s, co, NovaOnda{
		Titulo: "estrita",
		Ate:    "mr-pronta",
		Ordem:  "estrita",
		US:     []refs.US{us(t, "1"), us(t, "2")},
		Deps:   [][2]refs.US{{us(t, "2"), us(t, "1")}},
	})
	u1, u2 := us(t, "1"), us(t, "2")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "e-dep",
	}); codigo(err) != CodigoDependenciaPendente {
		t.Fatalf("US com dependência pendente = %v, queria %s", err, CodigoDependenciaPendente)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, US: &u1, Classe: ClasseExecutor, AutorizacaoRequerida: "merge", Dono: "a", ChaveIdempotente: "e-merge",
	}); codigo(err) != CodigoAutorizacaoInsuf {
		t.Fatalf("merge em onda mr-pronta = %v, queria %s", err, CodigoAutorizacaoInsuf)
	}
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "e-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// US 1 ainda está em wait, mas já tem reserva ativa: ordem estrita bloqueia seleção automática.
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "e-auto",
	}); codigo(err) != CodigoOrdemEstrita {
		t.Fatalf("seleção automática com reserva ativa em estrita = %v, queria %s", err, CodigoOrdemEstrita)
	}
	// Conclui US 1 e libera reserva -> US 1 em done não pode mais ser reservada; US 2 libera.
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r1.ID, Dono: "a", Geracao: r1.Geracao}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "e-1-done",
	}); codigo(err) != CodigoUSConcluida {
		t.Fatalf("US done = %v, queria %s", err, CodigoUSConcluida)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oEst.ID, US: &u2, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "e-2",
	}); err != nil {
		t.Fatalf("US 2 após US 1 done falhou: %v", err)
	}
}

func TestReservaInsercaoAntesDaAtiva(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "a", "w1:p1", "proj")

	// Onda estrita: [1, 2, 3] -> 1 done, 2 exec -> insere 4 após 1 -> [1, 4, 2, 3].
	o := onda(t, s, co, NovaOnda{
		Titulo: "estrita-ins",
		Ordem:  "estrita",
		US:     []refs.US{us(t, "1"), us(t, "2"), us(t, "3")},
	})
	u1, u2, u3, u4 := us(t, "1"), us(t, "2"), us(t, "3"), us(t, "4")
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdicionarUS(ctx, &co, o.ID, NovaAdicao{US: []refs.US{u4}, Apos: &u1}); err != nil {
		t.Fatal(err)
	}

	// Enquanto US 2 está ativa, US 4 (inserida antes) e US 3 (depois) são bloqueadas.
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u4, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "ins-4-bloq",
	}); codigo(err) != CodigoOrdemEstrita {
		t.Fatalf("US 4 antes da ativa em estrita = %v, queria %s", err, CodigoOrdemEstrita)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u3, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "ins-3-bloq",
	}); codigo(err) != CodigoOrdemEstrita {
		t.Fatalf("US 3 com ativa em estrita = %v, queria %s", err, CodigoOrdemEstrita)
	}

	// A própria US 2 ativa pode ser reservada (ex.: revisor ou retomada).
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseRevisor, Dono: "a", ChaveIdempotente: "ins-2-rev",
	})
	if err != nil {
		t.Fatalf("reservar própria US 2 ativa falhou: %v", err)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r2.ID, Dono: "a", Geracao: r2.Geracao}); err != nil {
		t.Fatal(err)
	}

	// Ao concluir US 2, US 4 passa a ser a primeira não-done; US 3 continua bloqueada.
	if _, _, err := s.AtualizarStatus(ctx, &co, u2, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u3, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "ins-3-antes-4",
	}); codigo(err) != CodigoOrdemEstrita {
		t.Fatalf("US 3 antes de US 4 = %v, queria %s", err, CodigoOrdemEstrita)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u4, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "ins-4-ok",
	}); err != nil {
		t.Fatalf("US 4 após US 2 done falhou: %v", err)
	}

	// Onda livre: inserção antes da ativa permite reservar imediatamente em paralelo.
	oLivre := onda(t, s, co, NovaOnda{
		Titulo: "livre-ins",
		Ordem:  "livre",
		US:     []refs.US{us(t, "11"), us(t, "12")},
	})
	u11, u12, u13 := us(t, "11"), us(t, "12"), us(t, "13")
	if _, _, err := s.AtualizarStatus(ctx, &co, u11, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u12, MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdicionarUS(ctx, &co, oLivre.ID, NovaAdicao{US: []refs.US{u13}, Apos: &u11}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: oLivre.ID, US: &u13, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "livre-13",
	}); err != nil {
		t.Fatalf("US 13 em onda livre falhou: %v", err)
	}
}

func TestReservaQuedaCoordenadorEReconciliacaoPane(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()

	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "queda", Ordem: "livre", US: []refs.US{us(t, "1"), us(t, "2")}})
	if _, err := s.DefinirCapacidadeMaquina(ctx, 0, LimitesCapacidade{Executor: 1, Revisor: 4, BuildPesado: 3}); err != nil {
		t.Fatal(err)
	}

	// 1) Queda antes de lançar pane (pane_id nulo): expira automaticamente após TTL.
	u1 := us(t, "1")
	rSemPane, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-a", ChaveIdempotente: "sem-pane-1",
		Worktree: "/wt/1", TTLMS: (30 * time.Second).Milliseconds(),
	})
	if err != nil || rSemPane.Geracao != 1 {
		t.Fatalf("rSemPane = %+v, %v", rSemPane, err)
	}
	avancar(31 * time.Second)
	rAssumiu, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-b", ChaveIdempotente: "assumiu-1",
		Worktree: "/wt/1", TTLMS: (30 * time.Second).Milliseconds(),
	})
	if err != nil || rAssumiu.Geracao != 2 || rAssumiu.Dono != "coord-b" {
		t.Fatalf("reatribuição sem pane = %+v, %v", rAssumiu, err)
	}

	// 2) Agora coord-b vincula pane real w1:p2 e cai (vence TTL).
	pane := "w1:p2"
	rAssumiu, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: rAssumiu.ID, Dono: "coord-b", Geracao: rAssumiu.Geracao, PaneID: &pane, TTLMS: (30 * time.Second).Milliseconds(),
	})
	if err != nil || rAssumiu.PaneID == nil || *rAssumiu.PaneID != pane {
		t.Fatalf("vincular pane = %+v, %v", rAssumiu, err)
	}
	avancar(31 * time.Second)

	// 2a) Sem cache do Herdr e sem PaneVerificado -> fail-closed (reconciliacao_pendente).
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-c", ChaveIdempotente: "c-sem-cache", Worktree: "/wt/1",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("sem evidência do pane = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// 2b) Cache fresco do Herdr diz que w1:p2 ainda está working -> pane_ativo (não admite dois escritores!).
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{
		"w1:p2": {Status: "working", WorkspaceID: "w1"},
	}, nil)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-c", ChaveIdempotente: "c-working", Worktree: "/wt/1",
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("pane working = %v, queria %s", err, CodigoPaneAtivo)
	}
	// Também bloqueia outra US porque a única vaga de executor continua ocupada pelo pane ativo!
	u2 := us(t, "2")
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u2, Classe: ClasseExecutor, Dono: "coord-c", ChaveIdempotente: "c-u2-working", Worktree: "/wt/2",
	}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("outra US com vaga retida por pane working = %v, queria %s", err, CodigoPaneAtivo)
	}

	// 2c) Cache vence (offlineApos) -> volta a recusar com reconciliacao_pendente.
	avancar(2 * time.Minute)
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-c", ChaveIdempotente: "c-cache-velho", Worktree: "/wt/1",
	}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("cache vencido = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// 2d) Reconciliação comprova que w1:p2 encerrou (ausente no cache fresco) -> expira reserva de coord-b e entrega geração 3 a coord-c!
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{}, nil)
	rC, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "coord-c", ChaveIdempotente: "c-reconciliado", Worktree: "/wt/1",
	})
	if err != nil || rC.Geracao != 3 || rC.Dono != "coord-c" {
		t.Fatalf("reatribuição após reconciliação = %+v, %v", rC, err)
	}
}

func TestReservaRenovacaoTardiaEFencingDonoAntigo(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()

	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "fence", Ordem: "livre", US: []refs.US{us(t, "1")}})
	u1 := us(t, "1")

	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "dono-antigo", ChaveIdempotente: "f-1",
		TTLMS: (20 * time.Second).Milliseconds(),
	})
	if err != nil || r1.Geracao != 1 {
		t.Fatalf("r1 = %+v, %v", r1, err)
	}

	// Renovação no prazo funciona.
	avancar(10 * time.Second)
	r1, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r1.ID, Dono: "dono-antigo", Geracao: 1, TTLMS: (20 * time.Second).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("renovação válida falhou: %v", err)
	}

	// Renovação tardia (após vencimento) é SEMPRE rejeitada.
	avancar(21 * time.Second)
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{
		ID: r1.ID, Dono: "dono-antigo", Geracao: 1, TTLMS: (20 * time.Second).Milliseconds(),
	}); codigo(err) != CodigoReservaExpirada {
		t.Fatalf("renovação tardia = %v, queria %s", err, CodigoReservaExpirada)
	}

	// Dono novo assume com geração 2.
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "dono-novo", ChaveIdempotente: "f-2",
		TTLMS: (60 * time.Second).Milliseconds(),
	})
	if err != nil || r2.Geracao != 2 {
		t.Fatalf("r2 = %+v, %v", r2, err)
	}

	// Dono antigo tentando qualquer ação com geração 1 é rejeitado.
	if _, err := s.ConferirReserva(ctx, r1.ID, "dono-antigo", 1); codigo(err) != CodigoReservaEncerrada {
		t.Fatalf("ConferirReserva antiga = %v, queria %s", err, CodigoReservaEncerrada)
	}
	if _, err := s.ConferirReserva(ctx, r2.ID, "dono-antigo", 1); codigo(err) != CodigoReservaFencing {
		t.Fatalf("ConferirReserva dono antigo na nova = %v, queria %s", err, CodigoReservaFencing)
	}
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r2.ID, Dono: "dono-antigo", Geracao: 1}); codigo(err) != CodigoReservaFencing {
		t.Fatalf("LiberarReserva dono antigo na nova = %v, queria %s", err, CodigoReservaFencing)
	}
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r2.ID, Dono: "dono-novo", Geracao: 1}); codigo(err) != CodigoReservaFencing {
		t.Fatalf("RenovarReserva geração errada = %v, queria %s", err, CodigoReservaFencing)
	}
	// Dono novo confirma fencing com sucesso.
	if _, err := s.ConferirReserva(ctx, r2.ID, "dono-novo", 2); err != nil {
		t.Fatalf("ConferirReserva dono novo falhou: %v", err)
	}
	// Após dono novo liberar, retomada exigindo geração antiga (1) é rejeitada.
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r2.ID, Dono: "dono-novo", Geracao: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "dono-antigo", ChaveIdempotente: "f-retomada-velha",
		GeracaoEsperada: 1,
	}); codigo(err) != CodigoReservaFencing {
		t.Fatalf("retomada com geração antiga = %v, queria %s", err, CodigoReservaFencing)
	}
}

func TestReservaSoLiberarCapacidadeOciosa(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()

	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "ociosa", Ordem: "livre", US: []refs.US{us(t, "1")}})
	u1 := us(t, "1")

	r, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "oc-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	pane := "w1:p9"
	r, err = s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r.ID, Dono: "a", Geracao: r.Geracao, PaneID: &pane})
	if err != nil {
		t.Fatal(err)
	}
	avancar(2 * time.Second)

	// Sem evidência do pane -> recusa liberar.
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r.ID, Dono: "a", Geracao: r.Geracao}); codigo(err) != CodigoReconciliacaoPendente {
		t.Fatalf("liberar sem evidência = %v, queria %s", err, CodigoReconciliacaoPendente)
	}

	// Pane ainda working -> recusa liberar.
	gravarHerdrTeste(t, s, ctx, map[string]PaneHerdr{"w1:p9": {Status: "working", WorkspaceID: "w1"}}, nil)
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r.ID, Dono: "a", Geracao: r.Geracao}); codigo(err) != CodigoPaneAtivo {
		t.Fatalf("liberar pane working = %v, queria %s", err, CodigoPaneAtivo)
	}

	// Pane fica done com observação posterior ao cache -> libera!
	avancar(2 * time.Second)
	lib, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r.ID, Dono: "a", Geracao: r.Geracao, Motivo: "execucao concluida",
		PaneVerificado: &PaneVerificado{PaneID: "w1:p9", Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: r.Geracao},
	})
	if err != nil || lib.Estado != ReservaLiberada {
		t.Fatalf("liberar pane done = %+v, %v", lib, err)
	}
	// Liberação repetida pelo mesmo dono+geração é idempotente.
	lib2, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{ID: r.ID, Dono: "a", Geracao: r.Geracao})
	if err != nil || lib2.Estado != ReservaLiberada {
		t.Fatalf("liberar idempotente = %+v, %v", lib2, err)
	}
}

func TestReservaIsolamentoPorMaquina(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	ctxM1 := ComMaquina(ana, MaquinaLocal{Chave: "maq-1", Hostname: "host-1"})
	ctxM2 := ComMaquina(ana, MaquinaLocal{Chave: "maq-2", Hostname: "host-2"})

	p1, err := s.PulsarMaquina(ctxM1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.PulsarMaquina(ctxM2)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Maquina.ID == p2.Maquina.ID {
		t.Fatalf("máquinas com mesmo id: %d", p1.Maquina.ID)
	}

	// Limita máquina 1 a 1 executor; máquina 2 fica no padrão (4).
	if _, err := s.DefinirCapacidadeMaquina(ctxM1, p1.Maquina.ID, LimitesCapacidade{Executor: 1, Revisor: 4, BuildPesado: 3}); err != nil {
		t.Fatal(err)
	}

	c1, err := s.RegistrarCoord(ctxM1, Registro{Nome: "c1", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.RegistrarCoord(ctxM2, Registro{Nome: "c2", Pane: "w1:p1", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	oM1A, err := s.CriarOnda(ctxM1, c1, NovaOnda{Titulo: "m1a", Nome: "m1a", Ordem: "livre", US: []refs.US{us(t, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	oM1B, err := s.CriarOnda(ctxM1, c1, NovaOnda{Titulo: "m1b", Nome: "m1b", Ordem: "livre", US: []refs.US{us(t, "2")}})
	if err != nil {
		t.Fatal(err)
	}
	oM2, err := s.CriarOnda(ctxM2, c2, NovaOnda{Titulo: "m2", Nome: "m2", Ordem: "livre", US: []refs.US{us(t, "3")}})
	if err != nil {
		t.Fatal(err)
	}

	u1, u2, u3 := us(t, "1"), us(t, "2"), us(t, "3")
	// Ocupa a única vaga da máquina 1 com worktree /wt/comum.
	if _, err := s.ReservarCapacidade(ctxM1, &c1, PedidoReserva{
		OndaID: oM1A.ID, US: &u1, Classe: ClasseExecutor, Dono: "c1", ChaveIdempotente: "iso-m1-a", Worktree: "/wt/comum",
	}); err != nil {
		t.Fatal(err)
	}
	// Outra onda na MESMA máquina 1 esbarra na capacidade da máquina 1.
	if _, err := s.ReservarCapacidade(ctxM1, &c1, PedidoReserva{
		OndaID: oM1B.ID, US: &u2, Classe: ClasseExecutor, Dono: "c1", ChaveIdempotente: "iso-m1-b", Worktree: "/wt/outro",
	}); codigo(err) != CodigoCapacidadeEsgotada {
		t.Fatalf("segunda onda na máquina 1 = %v, queria %s", err, CodigoCapacidadeEsgotada)
	}
	// Máquina 2 está isolada: consegue reservar mesmo com o mesmo caminho de worktree!
	rM2, err := s.ReservarCapacidade(ctxM2, &c2, PedidoReserva{
		OndaID: oM2.ID, US: &u3, Classe: ClasseExecutor, Dono: "c2", ChaveIdempotente: "iso-m2", Worktree: "/wt/comum",
	})
	if err != nil || rM2.MaquinaID != p2.Maquina.ID {
		t.Fatalf("reserva na máquina 2 = %+v, %v", rM2, err)
	}
}

func TestReservaRetomadaDepoisDeCI(t *testing.T) {
	s := novoStore(t)
	now, avancar := relogioFixo(time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC))
	s.Now = now
	ctx := context.Background()

	co := coord(t, s, "a", "w1:p1", "proj")
	o := onda(t, s, co, NovaOnda{Titulo: "ci", Ate: "mr-pronta", Ordem: "estrita", US: []refs.US{us(t, "1"), us(t, "2")}})
	u1 := us(t, "1")

	// Rodada 1: executor implementa, abre MR, pane termina, libera reserva; US segue em exec aguardando CI.
	r1, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao", Dono: "coord-r1", ChaveIdempotente: "ci-r1", Worktree: "/wt/tg1",
	})
	if err != nil || r1.Geracao != 1 {
		t.Fatalf("r1 = %+v, %v", r1, err)
	}
	p1 := "w1:p10"
	if _, err := s.RenovarReserva(ctx, &co, PedidoRenovacao{ID: r1.ID, Dono: "coord-r1", Geracao: 1, PaneID: &p1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &co, u1, MudancaStatus{Status: "exec", Pane: &p1}); err != nil {
		t.Fatal(err)
	}
	avancar(2 * time.Second)
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r1.ID, Dono: "coord-r1", Geracao: 1, Motivo: "aguardando CI",
		PaneVerificado: &PaneVerificado{PaneID: p1, Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: 1},
	}); err != nil {
		t.Fatal(err)
	}

	// CI falha 10 minutos depois; coord retoma a US 1 (ainda em exec) na geração 2.
	avancar(10 * time.Minute)
	r2, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Papel: "implementacao", Dono: "coord-r2",
		ChaveIdempotente: "ci-r2", Worktree: "/wt/tg1", GeracaoEsperada: 1,
	})
	if err != nil || r2.Geracao != 2 {
		t.Fatalf("retomada depois de CI = %+v, %v", r2, err)
	}
	// Dono antigo (r1, geração 1) é rejeitado.
	if _, err := s.ConferirReserva(ctx, r1.ID, "coord-r1", 1); codigo(err) != CodigoReservaEncerrada {
		t.Fatalf("dono antigo r1 = %v, queria %s", err, CodigoReservaEncerrada)
	}
	avancar(2 * time.Second)
	if _, err := s.LiberarReserva(ctx, &co, PedidoLiberacao{
		ID: r2.ID, Dono: "coord-r2", Geracao: 2, Motivo: "CI verde",
		PaneVerificado: &PaneVerificado{PaneID: p1, Status: "done", VerificadoEm: now().UTC().Format(time.RFC3339), Geracao: 2},
	}); err != nil {
		t.Fatal(err)
	}
	// Entra revisor na geração 3.
	r3, err := s.ReservarCapacidade(ctx, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseRevisor, Papel: "revisao", Dono: "coord-r2",
		ChaveIdempotente: "ci-rev", Worktree: "/wt/tg1", GeracaoEsperada: 2,
	})
	if err != nil || r3.Geracao != 3 || r3.Classe != ClasseRevisor {
		t.Fatalf("revisor após CI = %+v, %v", r3, err)
	}
}

func TestReservaPapeisAutorizacao(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	bob := pessoa(t, s, "sub-bob", "Bob", false)
	ger := pessoa(t, s, "sub-ger", "Gerente", true)

	co, err := s.RegistrarCoord(ana, Registro{Nome: "a", Projeto: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ana, co, NovaOnda{Titulo: "ana", Nome: "ana", Ordem: "livre", US: []refs.US{us(t, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	u1 := us(t, "1")

	// Gerente vê a onda mas não opera -> somente_comunicacao.
	if _, err := s.ReservarCapacidade(ger, nil, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "ger", ChaveIdempotente: "ger-1",
	}); codigo(err) != CodigoSomenteComunicacao {
		t.Fatalf("gerente reservar = %v, queria %s", err, CodigoSomenteComunicacao)
	}
	// Outro dev não vê a onda -> onda_nao_encontrada.
	if _, err := s.ReservarCapacidade(bob, nil, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "bob", ChaveIdempotente: "bob-1",
	}); codigo(err) != CodigoOndaNaoEncontrada {
		t.Fatalf("bob reservar = %v, queria %s", err, CodigoOndaNaoEncontrada)
	}
	// Ana consegue reservar; gerente consegue listar mas não liberar.
	r, err := s.ReservarCapacidade(ana, &co, PedidoReserva{
		OndaID: o.ID, US: &u1, Classe: ClasseExecutor, Dono: "a", ChaveIdempotente: "ana-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rs, err := s.ListarReservas(ger, FiltroReservas{OndaID: o.ID}); err != nil || len(rs) != 1 {
		t.Fatalf("gerente listar = %+v, %v", rs, err)
	}
	if rs, err := s.ListarReservas(bob, FiltroReservas{OndaID: o.ID}); err != nil || len(rs) != 0 {
		t.Fatalf("bob listar = %+v, %v", rs, err)
	}
	if _, err := s.LiberarReserva(ger, nil, PedidoLiberacao{ID: r.ID, Dono: "a", Geracao: r.Geracao}); codigo(err) != CodigoSomenteComunicacao {
		t.Fatalf("gerente liberar = %v, queria %s", err, CodigoSomenteComunicacao)
	}
}
