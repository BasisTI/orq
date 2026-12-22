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

	// 1 MR: vínculo unívoco com revisão do ciclo + pipelines fora de ordem escolhe SHA B mais recente.
	agora = base
	mr1 := "https://github.com/BasisTI/orq/pull/801"
	if _, _, err := s.AdicionarMR(ctx, &c, uRef, mr1); err != nil {
		t.Fatal(err)
	}
	shaA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := s.RegistrarRevisao(ctx, &c, uRef, NovaRevisao{Rodada: 1, SHA: &shaA, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	tAnt := base.Add(-2 * time.Minute).Format(time.RFC3339)
	tNov := base.Add(-1 * time.Minute).Format(time.RFC3339)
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
	if len(uOut.PRs.Itens) != 1 || uOut.PRs.Itens[0].SHA.Status != "divergente" || uOut.PRs.Itens[0].SHA.Pipeline == nil || *uOut.PRs.Itens[0].SHA.Pipeline != shaB {
		t.Fatalf("PR 1 deveria apontar divergente no SHA B, veio %+v", uOut.PRs.Itens)
	}
	if uOut.Relatorio.ValidacaoLocal != "nao_verificada_pelo_servidor" {
		t.Fatalf("validação local do relatório deve ser explícita: %+v", uOut.Relatorio)
	}
	if uOut.Agente.Conferencia != "indeterminado" {
		t.Fatalf("sem controle de despacho vinculado, modelo observado deve ser indeterminado: %+v", uOut.Agente)
	}

	// S2: com 2 PRs na US, revisão da US não é copiada para PR2 sem vínculo explícito por PR.
	mr2 := "https://github.com/BasisTI/orq/pull/802"
	if _, _, err := s.AdicionarMR(ctx, &c, uRef, mr2); err != nil {
		t.Fatal(err)
	}
	res2PR, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res2PR.US[0].PRs.Itens {
		if m.SHA.Revisao != nil || m.SHA.Status != "desconhecido" {
			t.Fatalf("S2: com 2 PRs sem vínculo por PR, revisão não pode ser copiada: %+v", m.SHA)
		}
	}
	// S2: classificarSHA com pipeline=A, revisao=A, despacho=B deve dar divergente!
	if st := classificarSHA(SHAContextoMR{Pipeline: &shaA, Revisao: &shaA, Despacho: &shaB}); st != "divergente" {
		t.Fatalf("S2: pipeline=A revisao=A despacho=B deveria dar divergente, deu %q", st)
	}
	_ = fmt.Sprint(resSHA.Versao)
}

func TestContextoRegressoesR2_B3_S1_S6_S7_M2(t *testing.T) {
	s := novoStore(t)
	base := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	agora := base
	s.Now = func() time.Time { return agora }

	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "66666666666666666666666666666666", Hostname: "maq-r2"})
	_, _ = s.PulsarMaquina(ctx)
	c1, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-r2-a", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-r2-b", Pane: "w1:p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRef := refs.US{Projeto: "orq", Ref: 501}
	o1, err := s.CriarOnda(ctx, c1, NovaOnda{
		Titulo: "Onda R2-1", Nome: "onda-r2-1", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}

	// B3: US em wait com pane registrado, working fresco e sem reserva -> NÃO despachar!
	pane := "w1:p9"
	if _, _, err := s.AtualizarStatus(ctx, &c1, uRef, MudancaStatus{Status: "wait", Pane: &pane}); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(ctx, FonteHerdr, "", SessaoHerdr{
		Panes: map[string]PaneHerdr{"w1:p9": {Status: "working", Nome: "tg-501_exec", WorkspaceID: "w1"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	resB3, err := s.ConsultarContexto(ctx, &c2, FiltroContexto{OndaID: o1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resB3.US[0].ProximaAcao.Acao == "despachar_implementacao" || resB3.ProximaAcaoOnda.Acao == "despachar_implementacao" {
		t.Fatalf("B3: wait com pane working não pode recomendar despacho: us=%+v onda=%+v", resB3.US[0].ProximaAcao, resB3.ProximaAcaoOnda)
	}

	// S7: data futura no Herdr (60s à frente do relógio) -> Confirmada=false!
	agora = base.Add(-60 * time.Second)
	resS7, err := s.ConsultarContexto(ctx, &c1, FiltroContexto{OndaID: o1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resS7.US[0].Atividade.Confirmada || resS7.US[0].Atividade.IdadeS != nil {
		t.Fatalf("S7: data futura não pode confirmar atividade: %+v", resS7.US[0].Atividade)
	}
	agora = base

	// S1: evidência de outra onda / outro papel não comprova tentativa atual.
	papelRev := "revisao"
	papelImpl := "implementacao"
	rod1 := 1
	if _, _, err := s.AtualizarStatus(ctx, &c1, uRef, MudancaStatus{Status: "rev", Pane: &pane, Papel: &papelRev, Rodada: &rod1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarTelemetria(ctx, &c1, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-impl-r1", Rodada: &rod1, Papel: &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}
	resPapel, err := s.ConsultarContexto(ctx, &c1, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resPapel.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1: evento de implementacao não pode comprovar revisao: %+v", resPapel.US[0].Relatorio)
	}
	sha1 := "1111111111111111111111111111111111111111"
	if _, err := s.RegistrarRevisao(ctx, &c1, uRef, NovaRevisao{Rodada: 1, SHA: &sha1, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(ctx, c1.Nome, o1.ID); err != nil {
		t.Fatal(err)
	}
	o2, err := s.CriarOnda(ctx, c1, NovaOnda{
		Titulo: "Onda R2-2", Nome: "onda-r2-2", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}
	resO2, err := s.ConsultarContexto(ctx, &c1, FiltroContexto{OndaID: o2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resO2.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1: revisão da onda 1 não pode comprovar tentativa da onda 2: %+v", resO2.US[0].Relatorio)
	}

	// S6: --detalhe ci expande mais de 3 PRs.
	for i := 1; i <= 4; i++ {
		if _, _, err := s.AdicionarMR(ctx, &c1, uRef, fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", 700+i)); err != nil {
			t.Fatal(err)
		}
	}
	resCI, err := s.ConsultarContexto(ctx, &c1, FiltroContexto{US: &uRef, Detalhes: []string{"ci"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resCI.US[0].PRs.Itens) != 4 {
		t.Fatalf("S6: --detalhe ci deveria expandir 4 PRs, veio %d", len(resCI.US[0].PRs.Itens))
	}

	// M2: motivo composto de espera respeita LimiteTexto em runas Unicode.
	motivoLongo := strings.Repeat("ação", 30)
	if _, _, err := s.AtualizarStatus(ctx, &c1, uRef, MudancaStatus{Status: "wait"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DefinirEspera(ctx, &c1, uRef, &motivoLongo); err != nil {
		t.Fatal(err)
	}
	resM2, err := s.ConsultarContexto(ctx, &c1, FiltroContexto{OndaID: o2.ID, LimiteTexto: 12})
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(resM2.US[0].ProximaAcao.Motivo)) > 12 {
		t.Fatalf("M2: motivo composto excedeu LimiteTexto=12: %q", resM2.US[0].ProximaAcao.Motivo)
	}
}

func TestContextoMatrizR3_S1_S2(t *testing.T) {
	// S2: conflito entre SHAs completos prevalece sobre prefixo comum em qualquer ordem.
	curto := "1234567"
	compA := "1234567aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	compB := "1234567bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if st := classificarSHA(SHAContextoMR{Pipeline: &curto, Despacho: &compA, Revisao: &compB}); st != "divergente" {
		t.Fatalf("S2: prefixo curto não pode mascarar conflito entre despacho e revisão completos, deu %q", st)
	}
	if st := classificarSHA(SHAContextoMR{CabecaComprovada: &curto, Pipeline: &compB, Revisao: &compA}); st != "divergente" {
		t.Fatalf("S2: ordem inversa com prefixo curto deveria dar divergente, deu %q", st)
	}
	if st := classificarSHA(SHAContextoMR{Pipeline: &curto, Despacho: &compA, Revisao: &compA}); st != "alinhado" {
		t.Fatalf("S2 controle positivo deveria dar alinhado, deu %q", st)
	}

	// S1: evento de implementacao não comprova rev mesmo com u.Papel == nil;
	// revisão anterior não comprova novo executor ativo na mesma rodada/ciclo.
	s := novoStore(t)
	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "77777777777777777777777777777777", Hostname: "maq-s1"})
	c, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-s1", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRef := refs.US{Projeto: "orq", Ref: 601}
	o, err := s.CriarOnda(ctx, c, NovaOnda{
		Titulo: "Onda S1", Nome: "onda-s1", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}
	rod1 := 1
	// US em rev SEM Papel explícito (u.Papel == nil) -> papel efetivo inferido = revisao.
	if _, _, err := s.AtualizarStatus(ctx, &c, uRef, MudancaStatus{Status: "rev", Rodada: &rod1}); err != nil {
		t.Fatal(err)
	}
	papelImpl := "implementacao"
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-impl-sem-papel-us", Rodada: &rod1, Papel: &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}
	resRev, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resRev.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1: evento de implementacao não pode comprovar rev com u.Papel==nil: %+v", resRev.US[0].Relatorio)
	}

	// Revisão aprovada em SHA A + nova reserva de executor ativa na mesma rodada/ciclo -> relatório não é aprovada!
	if _, err := s.RegistrarRevisao(ctx, &c, uRef, NovaRevisao{Rodada: 1, SHA: &compA, Resultado: "aprovada"}); err != nil {
		t.Fatal(err)
	}
	// Controle positivo: sem executor novo ativo, revisão do ciclo/rodada aparece.
	resPos, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resPos.US[0].Relatorio.Status != "revisao_registrada" {
		t.Fatalf("S1 controle positivo deveria mostrar revisao_registrada: %+v", resPos.US[0].Relatorio)
	}
	// Novo executor assume a US na mesma rodada -> revisão anterior vira histórica!
	if _, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &uRef, Classe: ClasseExecutor, Papel: "implementacao", Dono: c.Nome, ChaveIdempotente: "k-exec-novo", TTLMS: 300_000,
	}); err != nil {
		t.Fatal(err)
	}
	resNovoExec, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resNovoExec.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1: revisão anterior não pode comprovar novo executor ativo: %+v", resNovoExec.US[0].Relatorio)
	}
}

// TestContextoMatrizR4_S1 cobre as duas variantes adicionadas na revisão R3:
//  1. relatorio_disponivel anterior à criação da nova reserva do executor (mesma rodada/ciclo/papel)
//     não pode validar `evento_registrado` (deve retornar `nao_registrado` com lacuna);
//  2. revisão sem SHA quando há despacho vigente com SHA conhecido não pode validar `revisao_registrada`.
func TestContextoMatrizR4_S1(t *testing.T) {
	s := novoStore(t)
	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "88888888888888888888888888888888", Hostname: "maq-s1-r4"})
	c, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-s1-r4", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRef := refs.US{Projeto: "orq", Ref: 602}
	o, err := s.CriarOnda(ctx, c, NovaOnda{
		Titulo: "Onda S1 R4", Nome: "onda-s1-r4", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}
	rod1 := 1
	papelImpl := "implementacao"
	if _, _, err := s.AtualizarStatus(ctx, &c, uRef, MudancaStatus{Status: "exec", Papel: &papelImpl, Rodada: &rod1}); err != nil {
		t.Fatal(err)
	}
	// 1. Registra relatorio_disponivel ANTES da criação da nova reserva de executor (relógio da Store).
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-antigo-mesma-rodada", Rodada: &rod1, Papel: &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}
	rsvExec, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &uRef, Classe: ClasseExecutor, Papel: papelImpl, Dono: c.Nome, ChaveIdempotente: "k-r4-exec", TTLMS: 300_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	resAntes, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resAntes.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1 R4: evento anterior à reserva vigente não pode dar evento_registrado: %+v", resAntes.US[0].Relatorio)
	}
	// Controle positivo: evento posterior à reserva vigente comprova a tentativa atual!
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-atual-mesma-rodada", Rodada: &rod1, Papel: &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}
	resPos, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resPos.US[0].Relatorio.Status != "evento_registrado" {
		t.Fatalf("S1 R4 controle positivo deveria dar evento_registrado: %+v", resPos.US[0].Relatorio)
	}

	// 2. Despacho vigente com SHA conhecido + revisão SEM SHA -> não pode dar revisao_registrada!
	shaVigente := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	famExec := "gemini"
	contrato := ContratoDespacho{
		VersaoContrato: VersaoContratoAtual, Politica: "separacao-familias-v1",
		HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-602",
		Papel: "revisao", Rodada: 1, SHA: shaVigente, ExecutorFamilia: &famExec, ExecutorFamilias: []string{famExec},
		EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"revisao-padrao"}, ModoAutonomo: true},
		Escolhido:         &ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
	}
	if _, err := s.LiberarReserva(ctx, &c, PedidoLiberacao{ID: rsvExec.ID, Dono: c.Nome, Geracao: rsvExec.Geracao, Motivo: "troca-rev"}); err != nil {
		t.Fatal(err)
	}
	papelRev := "revisao"
	if _, _, err := s.AtualizarStatus(ctx, &c, uRef, MudancaStatus{Status: "rev", Papel: &papelRev, Rodada: &rod1}); err != nil {
		t.Fatal(err)
	}
	rsvRev, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &uRef, Classe: ClasseRevisor, Papel: papelRev, Dono: c.Nome, ChaveIdempotente: "k-r4-rev", TTLMS: 300_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	paneRev := "w1:p2"
	if _, err := s.RenovarReserva(ctx, &c, PedidoRenovacao{ID: rsvRev.ID, Dono: c.Nome, Geracao: rsvRev.Geracao, PaneID: &paneRev}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarDespacho(ctx, &c, rsvRev.ID, contrato, AlvoDespacho{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarConferenciaDespacho(ctx, &c, rsvRev.ID, contrato, IdentidadeObservada{
		PaneID: "w1:p2", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt",
	}); err != nil {
		t.Fatal(err)
	}
	// Registra revisão devolvida com mesma reserva/geração mas SEM SHA (SHA == nil)!
	if _, err := s.RegistrarRevisao(ctx, &c, uRef, NovaRevisao{
		Rodada: 1, ReservaID: &rsvRev.ID, Geracao: &rsvRev.Geracao, Resultado: "devolvida",
	}); err != nil {
		t.Fatal(err)
	}
	resRevSemSHA, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resRevSemSHA.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1 R4: revisão sem SHA com despacho vigente de SHA conhecido não pode dar revisao_registrada: %+v", resRevSemSHA.US[0].Relatorio)
	}
}

// TestContextoMatrizR5_S1 cobre as três variantes R5 sem usar sleep:
// 1) empate exato no mesmo segundo entre relatorio_disponivel anterior e ReservarCapacidade -> nao_registrado;
// 2) relatorio_disponivel com SHA divergente do despacho vigente -> nao_registrado;
// 3) relatorio_disponivel com origem futura (além do relógio da Store) -> nao_registrado;
// 4) controle positivo: relatorio_disponivel gravado APÓS ReservarCapacidade (mesmo no mesmo segundo!) com SHA compatível -> evento_registrado.
func TestContextoMatrizR5_S1(t *testing.T) {
	s := novoStore(t)
	// Congela o relógio da Store num único segundo exato para forçar empate intra-segundo sem sleep!
	fixo := time.Date(2026, 12, 22, 3, 14, 30, 0, time.UTC)
	s.Now = func() time.Time { return fixo }

	ctx := ComMaquina(context.Background(), MaquinaLocal{Chave: "99999999999999999999999999999999", Hostname: "maq-s1-r5"})
	c, err := s.RegistrarCoord(ctx, Registro{Nome: "coord-s1-r5", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	uRef := refs.US{Projeto: "orq", Ref: 603}
	o, err := s.CriarOnda(ctx, c, NovaOnda{
		Titulo: "Onda S1 R5", Nome: "onda-s1-r5", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uRef},
	})
	if err != nil {
		t.Fatal(err)
	}
	rod1 := 1
	papelImpl := "implementacao"
	if _, _, err := s.AtualizarStatus(ctx, &c, uRef, MudancaStatus{Status: "exec", Papel: &papelImpl, Rodada: &rod1}); err != nil {
		t.Fatal(err)
	}
	// 1. Evento gravado imediatamente ANTES da reserva no MESMO segundo (2026-12-22T03:14:30Z).
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-empate-antes", Rodada: &rod1, Papel: &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}
	rsv, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{
		OndaID: o.ID, US: &uRef, Classe: ClasseExecutor, Papel: papelImpl, Dono: c.Nome, ChaveIdempotente: "k-r5-exec", TTLMS: 300_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	shaDesp := "1111111111111111111111111111111111111111"
	contrato := ContratoDespacho{
		VersaoContrato: VersaoContratoAtual, Politica: "separacao-familias-v1",
		HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-603",
		Papel: papelImpl, Rodada: 1, SHA: shaDesp,
		EscopoAutorizacao: &EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true},
		Escolhido:         &ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
	}
	if _, err := s.RegistrarDespacho(ctx, &c, rsv.ID, contrato, AlvoDespacho{}); err != nil {
		t.Fatal(err)
	}
	resEmpateAntes, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resEmpateAntes.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1 R5 empate no mesmo segundo (evento antes da reserva) deveria dar nao_registrado: %+v", resEmpateAntes.US[0].Relatorio)
	}

	// 2. Evento gravado depois da reserva, mas com SHA divergente (222... vs 111...) -> nao_registrado!
	shaOutro := "2222222222222222222222222222222222222222"
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-sha-divergente", Rodada: &rod1, Papel: &papelImpl, SHA: &shaOutro,
	}); err != nil {
		t.Fatal(err)
	}
	resSHADiv, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resSHADiv.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1 R5 SHA divergente deveria dar nao_registrado: %+v", resSHADiv.US[0].Relatorio)
	}

	// 3. Evento gravado depois da reserva, mas com origem futura (+1h) -> nao_registrado!
	origemFutura := fixo.Add(1 * time.Hour).Format(time.RFC3339)
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-origem-futura", Rodada: &rod1, Papel: &papelImpl, OrigemEm: &origemFutura,
	}); err != nil {
		t.Fatal(err)
	}
	resFuturo, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resFuturo.US[0].Relatorio.Status != "nao_registrado" {
		t.Fatalf("S1 R5 origem futura deveria dar nao_registrado: %+v", resFuturo.US[0].Relatorio)
	}

	// 4. Controle positivo: evento gravado DEPOIS da reserva no mesmo segundo, com SHA compatível -> evento_registrado!
	if _, err := s.RegistrarTelemetria(ctx, &c, uRef, NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "ev-valido-mesmo-segundo", Rodada: &rod1, Papel: &papelImpl, SHA: &shaDesp,
	}); err != nil {
		t.Fatal(err)
	}
	resPos, err := s.ConsultarContexto(ctx, &c, FiltroContexto{US: &uRef})
	if err != nil {
		t.Fatal(err)
	}
	if resPos.US[0].Relatorio.Status != "evento_registrado" {
		t.Fatalf("S1 R5 controle positivo (mesmo segundo após reserva, SHA compatível) deveria dar evento_registrado: %+v", resPos.US[0].Relatorio)
	}
}
