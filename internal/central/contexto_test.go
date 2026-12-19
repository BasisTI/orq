package central

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestContextoVisibilidadeEPapeisC1(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }

	ana := Usuario{ID: "u-ana", Nome: "Ana"}
	bruno := Usuario{ID: "u-bruno", Nome: "Bruno"}
	gerente := Usuario{ID: "u-ger", Nome: "Carla", Gerente: true}

	ctxAna := ComUsuario(ComMaquina(context.Background(), MaquinaLocal{Chave: "11111111111111111111111111111111", Hostname: "maq-a"}), ana)
	ctxBruno := ComUsuario(ComMaquina(context.Background(), MaquinaLocal{Chave: "22222222222222222222222222222222", Hostname: "maq-b"}), bruno)
	ctxGer := ComUsuario(context.Background(), gerente)

	_, _ = s.GarantirUsuario(context.Background(), ana.ID, ana.Nome)
	_, _ = s.GarantirUsuario(context.Background(), bruno.ID, bruno.Nome)
	_, _ = s.GarantirUsuario(context.Background(), gerente.ID, gerente.Nome)

	cAna, err := s.RegistrarCoord(ctxAna, Registro{Nome: "coord-ana", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	cBruno, err := s.RegistrarCoord(ctxBruno, Registro{Nome: "coord-bruno", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	ondaAna, err := s.CriarOnda(ctxAna, cAna, NovaOnda{
		Titulo: "Onda Ana", Nome: "onda-ana", Ate: "mr-pronta", Ordem: "livre",
		US: []refs.US{{Projeto: "orq", Ref: 101}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ondaBruno, err := s.CriarOnda(ctxBruno, cBruno, NovaOnda{
		Titulo: "Onda Bruno", Nome: "onda-bruno", Ate: "mr-pronta", Ordem: "livre",
		US: []refs.US{{Projeto: "orq", Ref: 202}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Desenvolvedor não distingue onda alheia de onda inexistente.
	_, errAlheia := s.ConsultarContexto(ctxAna, &cAna, FiltroContexto{OndaID: ondaBruno.ID})
	_, errInex := s.ConsultarContexto(ctxAna, &cAna, FiltroContexto{OndaID: 999999})
	if output.AsError(errAlheia).Code != CodigoOndaNaoEncontrada || output.AsError(errInex).Code != CodigoOndaNaoEncontrada {
		t.Fatalf("desenvolvedor deve receber o mesmo erro para onda alheia (%v) e inexistente (%v)", errAlheia, errInex)
	}

	// US alheia também retorna nao_encontrado.
	usBruno := refs.US{Projeto: "orq", Ref: 202}
	if _, err := s.ConsultarContexto(ctxAna, &cAna, FiltroContexto{US: &usBruno}); output.AsError(err).Code != "nao_encontrado" {
		t.Fatalf("US alheia deveria dar nao_encontrado, deu %v", err)
	}

	// Gerente vê onda alheia em modo somente_comunicacao, sem pode_operar.
	ctxResGer, err := s.ConsultarContexto(ctxGer, nil, FiltroContexto{OndaID: ondaAna.ID})
	if err != nil {
		t.Fatalf("gerente deveria ler onda alheia: %v", err)
	}
	if ctxResGer.Permissoes.PodeOperar || !ctxResGer.Permissoes.SomenteComunicacao || ctxResGer.Permissoes.PapelUsuario != "gerente" {
		t.Fatalf("permissões inesperadas para gerente em onda alheia: %+v", ctxResGer.Permissoes)
	}
	if !ctxResGer.ProximaAcaoOnda.RestritaPorPapel {
		t.Fatalf("próxima ação da onda alheia sem pendência aberta deve marcar restrita_por_papel: %+v", ctxResGer.ProximaAcaoOnda)
	}

	// Mesmo pane ID (w1:p1) em duas máquinas distintas não mistura cache Herdr.
	if err := s.GravarCache(ctxAna, FonteHerdr, "", SessaoHerdr{
		Panes:      map[string]PaneHerdr{"w1:p1": {Status: "working", Nome: "ana-exec", WorkspaceID: "w1"}},
		Workspaces: map[string]WorkspaceHerdr{"w1": {Rotulo: "WS-Ana"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(ctxBruno, FonteHerdr, "", SessaoHerdr{
		Panes:      map[string]PaneHerdr{"w1:p1": {Status: "blocked", Nome: "bruno-exec", WorkspaceID: "w1"}},
		Workspaces: map[string]WorkspaceHerdr{"w1": {Rotulo: "WS-Bruno"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	resAna, err := s.ConsultarContexto(ctxAna, &cAna, FiltroContexto{OndaID: ondaAna.ID})
	if err != nil {
		t.Fatal(err)
	}
	resBruno, err := s.ConsultarContexto(ctxBruno, &cBruno, FiltroContexto{OndaID: ondaBruno.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resAna.Onda.CoordenadorPane == nil || !strings.Contains(*resAna.Onda.CoordenadorPane, "WS-Ana") {
		t.Fatalf("esperava WS-Ana no pane da Ana, veio %v", resAna.Onda.CoordenadorPane)
	}
	if resBruno.Onda.CoordenadorPane == nil || !strings.Contains(*resBruno.Onda.CoordenadorPane, "WS-Bruno") {
		t.Fatalf("esperava WS-Bruno no pane do Bruno, veio %v", resBruno.Onda.CoordenadorPane)
	}
}

func TestContextoProximaAcaoAntesDoCorteEPendenciasC2(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }

	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "33333333333333333333333333333333", Hostname: "maq-c2"})
	c, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-c2", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	// Onda estrita com 21 US; US na posição 21 está em exec (fora da página padrão de 20).
	var lista []refs.US
	for i := 1; i <= 21; i++ {
		lista = append(lista, refs.US{Projeto: "orq", Ref: 300 + i})
	}
	o, err := s.CriarOnda(ctx, c, NovaOnda{
		Titulo: "Onda Estrita 21", Nome: "estrita21", Ate: "mr-pronta", Ordem: "estrita", US: lista,
	})
	if err != nil {
		t.Fatal(err)
	}
	pane21 := "w1:p21"
	papel := "implementacao"
	rod := 1
	if _, _, err := s.AtualizarStatus(ctx, &c, lista[20], MudancaStatus{Status: "exec", Pane: &pane21, Papel: &papel, Rodada: &rod}); err != nil {
		t.Fatal(err)
	}

	// Consulta com limite padrão 20: posição 21 é cortada da lista, MAS a elegibilidade da onda
	// inteira impede que a US 1 seja marcada como despachável!
	res, err := s.ConsultarContexto(ctx, &c, FiltroContexto{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TruncadoUS || res.TotalUS != 21 || len(res.US) != 20 {
		t.Fatalf("esperava truncamento 20/21, veio trunc=%v total=%d len=%d", res.TruncadoUS, res.TotalUS, len(res.US))
	}
	if res.US[0].ProximaAcao.Acao == "despachar_implementacao" {
		t.Fatalf("US 1 não pode ser elegível em ordem estrita com US 21 em exec: %+v", res.US[0].ProximaAcao)
	}
	if res.ProximaAcaoOnda.Acao == "despachar_implementacao" {
		t.Fatalf("resumo da onda não pode mandar despachar com US 21 em exec: %+v", res.ProximaAcaoOnda)
	}

	// Escopo US recupera diretamente o item 21.
	us21 := lista[20]
	res21, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &us21})
	if err != nil {
		t.Fatal(err)
	}
	if len(res21.US) != 1 || res21.US[0].Posicao != 21 {
		t.Fatalf("esperava recuperar posição 21, veio %+v", res21.US)
	}

	// Reserva expirada retida impede novo despacho; build_pesado aparece separado.
	resAg, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &us21, Classe: ClasseExecutor, Dono: c.Nome, ChaveIdempotente: "k-ag-21", TTLMS: 60_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &us21, Classe: ClasseBuildPesado, Dono: c.Nome, ChaveIdempotente: "k-build-21", TTLMS: 120_000,
	}); err != nil {
		t.Fatal(err)
	}
	// Avança relógio 90s: reserva de agente expirou mas segue retida (ativa).
	agora = agora.Add(90 * time.Second)
	res21Exp, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &us21})
	if err != nil {
		t.Fatal(err)
	}
	u21 := res21Exp.US[0]
	if u21.Reservas.Agente == nil || u21.Reservas.Agente.ID != resAg.ID || !u21.Reservas.Agente.ExpiradaRetida {
		t.Fatalf("esperava reserva de agente expirada retida, veio %+v", u21.Reservas.Agente)
	}
	if u21.Reservas.Build == nil || u21.Reservas.Build.Classe != ClasseBuildPesado {
		t.Fatalf("esperava reserva de build separada, veio %+v", u21.Reservas.Build)
	}
	if u21.ProximaAcao.Acao != "reconciliar_reserva" {
		t.Fatalf("reserva vencida retida deve exigir reconciliar_reserva, veio %+v", u21.ProximaAcao)
	}

	// Limite inválido é recusado e truncamento Unicode preserva UTF-8 válido.
	if _, err := s.ConsultarContexto(ctx, &c, FiltroContexto{OndaID: o.ID, LimiteUS: -1}); output.AsError(err).Code != "uso" {
		t.Fatalf("esperava erro de uso para limite negativo, veio %v", err)
	}
	if _, err := s.ConsultarContexto(ctx, &c, FiltroContexto{OndaID: o.ID, Detalhes: []string{"invalido"}}); output.AsError(err).Code != "uso" {
		t.Fatalf("esperava erro de uso para detalhe inválido, veio %v", err)
	}
	trunc := truncarRunas("ação eficiência revisão 🎉", 8)
	if !strings.HasSuffix(trunc, "…") || len([]rune(trunc)) != 8 {
		t.Fatalf("truncamento Unicode inválido: %q", trunc)
	}
}

func TestContextoConfiancaRelogioSHACIC3(t *testing.T) {
	s := novoStore(t)
	base := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	agora := base
	s.Now = func() time.Time { return agora }

	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "44444444444444444444444444444444", Hostname: "maq-c3"})
	c, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-c3", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRef := refs.US{Projeto: "orq", Ref: 401}
	o, err := s.CriarOnda(ctx, c, NovaOnda{
		Titulo: "Onda C3", Nome: "onda-c3", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}
	pane := "w1:p9"
	rod := 1
	if _, _, err := s.AtualizarStatus(ctx, &c, uRef, MudancaStatus{Status: "rev", Pane: &pane, Rodada: &rod}); err != nil {
		t.Fatal(err)
	}

	// Gravar cache Herdr exatamente em base.
	if err := s.GravarCache(ctx, FonteHerdr, "", SessaoHerdr{
		Panes: map[string]PaneHerdr{"w1:p9": {Status: "working", Nome: "tg-401_revisor", WorkspaceID: "w1"}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Exatamente no limite de 15s: ainda não vencido.
	agora = base.Add(15 * time.Second)
	resLim, err := s.ConsultarContexto(ctx, &c, FiltroContexto{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resLim.Fontes[FonteHerdr].Vencido {
		t.Fatalf("em exatamente 15s o cache Herdr não deve estar vencido")
	}
	// Logo acima de 15s (16s): vencido!
	agora = base.Add(16 * time.Second)
	resApos, err := s.ConsultarContexto(ctx, &c, FiltroContexto{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !resApos.Fontes[FonteHerdr].Vencido {
		t.Fatalf("acima de 15s o cache Herdr deve estar vencido")
	}

	// Duas MRs com mudança de SHA em apenas uma + pipelines fora de ordem.
	agora = base
	mr1 := "https://github.com/BasisTI/orq/pull/801"
	mr2 := "https://github.com/BasisTI/orq/pull/802"
	if _, _, err := s.AdicionarMR(ctx, &c, uRef, mr1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AdicionarMR(ctx, &c, uRef, mr2); err != nil {
		t.Fatal(err)
	}
	shaA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := s.RegistrarRevisao(ctx, &c, uRef, NovaRevisao{Rodada: 1, SHA: &shaA, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	tAnt := base.Add(-2 * time.Minute).Format(time.RFC3339)
	tNov := base.Add(-1 * time.Minute).Format(time.RFC3339)
	// Pipeline nova (SHA B) registrada ANTES da pipeline antiga (SHA A) — ordenação por instante real deve escolher SHA B!
	if _, err := s.RegistrarObservacaoCI(ctx, ObservacaoCI{
		Forja: ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 801, MRURL: mr1,
		SHA: shaB, PipelineID: 200, PipelineStatus: "running", EstadoAceite: EstadoAceitePendente, PipelineCriadaEm: &tNov,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarObservacaoCI(ctx, ObservacaoCI{
		Forja: ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 801, MRURL: mr1,
		SHA: shaA, PipelineID: 100, PipelineStatus: "success", EstadoAceite: EstadoAceiteAceita, PipelineCriadaEm: &tAnt,
	}); err != nil {
		t.Fatal(err)
	}

	resSHA, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	uOut := resSHA.US[0]
	if len(uOut.PRs.Itens) != 2 {
		t.Fatalf("esperava 2 PRs, veio %d", len(uOut.PRs.Itens))
	}
	var p1, p2 MRContexto
	for _, m := range uOut.PRs.Itens {
		if m.URL == mr1 {
			p1 = m
		} else {
			p2 = m
		}
	}
	if p1.SHA.Status != "divergente" || p1.SHA.Pipeline == nil || *p1.SHA.Pipeline != shaB {
		t.Fatalf("PR 1 deveria apontar divergente no SHA B (pipeline mais recente), veio %+v", p1.SHA)
	}
	if p2.SHA.Status != "desconhecido" {
		t.Fatalf("PR 2 sem CI deveria apontar SHA desconhecido, veio %+v", p2.SHA)
	}
	if uOut.Relatorio.ValidacaoLocal != "nao_verificada_pelo_servidor" {
		t.Fatalf("validação local do relatório deve ser explícita: %+v", uOut.Relatorio)
	}
	if uOut.Agente.Conferencia != "indeterminado" {
		t.Fatalf("sem controle de despacho vinculado, modelo observado deve ser indeterminado: %+v", uOut.Agente)
	}
	_ = fmt.Sprint(resSHA.Versao)
}
