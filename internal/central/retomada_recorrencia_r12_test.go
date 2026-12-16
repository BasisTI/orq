package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Contrato R12 da US #145 (P1 A, P2 1, P3 A): uma regra comum de despacho vigente e titular na
// criação, na confirmação e na intervenção (O1, O12); ações só por catálogo controlado (O2, O7);
// veto legado escopado pelo campo estruturado (O7); identidade canônica da PR (O10); sessão vigente
// na intervenção aberta (S8).

func registrarDespachoR12(t *testing.T, st *Store, c *Coordenador, ondaID int64, u refs.US, resv Reserva, pane string, rodada int) ControleDespacho {
	t.Helper()
	ctx := context.Background()
	sha := "f85b180111111111111111111111111111111111"
	d, err := st.RegistrarDespacho(ctx, c, resv.ID, contratoTesteR11(ondaID, u, rodada, sha), AlvoDespacho{})
	if err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, c, resv.ID, contratoTesteR11(ondaID, u, rodada, sha), IdentidadeObservada{
		PaneID: pane, Harness: "claude", Modelo: "claude-sonnet-4", Esforco: "medium",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}
	return d
}

func contarLinhas(t *testing.T, st *Store, consulta string, args ...any) int {
	t.Helper()
	var n int
	if err := st.db.QueryRowContext(context.Background(), consulta, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", consulta, err)
	}
	return n
}

func TestR12DespachoVigenteETitularNasTresOperacoes(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-145", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.RegistrarCoord(ctx, Registro{Nome: "outro", Pane: "wA:p9", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{Nome: "r12", Titulo: "R12", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"})
	if err != nil {
		t.Fatal(err)
	}
	resv1 := prepararDespachoVivo(t, st, &c1, o.ID, u, "w1:p31", 1)
	desp1 := registrarDespachoR12(t, st, &c1, o.ID, u, resv1, "w1:p31", 1)
	pedido := func(chave string, desp *int64) PedidoRetomada {
		return PedidoRetomada{
			Chave: chave, Rodada: 1, DespachoID: desp, ReservaID: ponteiro(resv1.ID), Geracao: ponteiro(resv1.Geracao),
			PaneID: ponteiro("w1:p31"), SessaoID: ponteiro("A"), StatusPane: "done", MaxTentativas: 1,
		}
	}

	// O1: outro coordenador, mesmo com reserva, geração e despacho explícitos, não cria tentativa.
	if _, err := st.SolicitarRetomada(ctx, &c2, u, pedido("outro-cria", ponteiro(desp1.ID))); codigoErro(err) != "coordenador_divergente" {
		t.Fatalf("O1: criação por outro coordenador deveria falhar com coordenador_divergente, veio %v", err)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM retomada_tentativa WHERE coordenador = $1`, "outro"); n != 0 {
		t.Fatalf("O1: outro coordenador gravou %d tentativa(s)", n)
	}
	// O1: ID de despacho inexistente ou de outra reserva não autoriza nada.
	r999, err := st.SolicitarRetomada(ctx, &c1, u, pedido("desp-999", ponteiro(int64(999))))
	if err != nil || r999.Autorizada || !strings.HasPrefix(r999.Impedimento, "despacho_divergente:999!=") {
		t.Fatalf("O1: despacho 999 deveria ser recusado, veio %+v err=%v", r999, err)
	}
	// Controle positivo: titular com o despacho vigente é autorizado.
	rOk, err := st.SolicitarRetomada(ctx, &c1, u, pedido("titular", ponteiro(desp1.ID)))
	if err != nil || !rOk.Autorizada || rOk.Acao != "retomar" {
		t.Fatalf("controle positivo: titular deveria ser autorizado, veio %+v err=%v", rOk, err)
	}
	// O1: confirmação pré-envio por outro coordenador e com despacho errado é recusada sem transição.
	conf := pedido("titular", ponteiro(desp1.ID))
	conf.ConfirmarPreEnvio, conf.StatusPane, conf.MaxTentativas = true, "", 0
	if rOutro, err := st.SolicitarRetomada(ctx, &c2, u, conf); rOutro.Autorizada || (err == nil && !strings.HasPrefix(rOutro.Impedimento, "coordenador_divergente")) {
		t.Fatalf("O1: confirmação por outro coordenador deveria ser recusada, veio %+v err=%v", rOutro, err)
	}
	confErrado := conf
	confErrado.DespachoID = ponteiro(int64(999))
	rCE, err := st.SolicitarRetomada(ctx, &c1, u, confErrado)
	if err != nil || rCE.Autorizada || !strings.HasPrefix(rCE.Impedimento, "despacho_divergente:999!=") {
		t.Fatalf("O1: confirmação com despacho 999 deveria ser recusada, veio %+v err=%v", rCE, err)
	}
	rC, err := st.SolicitarRetomada(ctx, &c1, u, conf)
	if err != nil || !rC.Autorizada || rC.Acao != "confirmado_pre_envio" {
		t.Fatalf("controle positivo: confirmação do titular deveria passar, veio %+v err=%v", rC, err)
	}
	if _, err := st.AtualizarRetomada(ctx, &c1, u, AtualizacaoRetomada{Chave: "titular", Status: StatusRetomadaImpedida, RecusaPreEnvio: true, TokenEnvio: rC.Retomada.TokenEnvio}); err != nil {
		t.Fatal(err)
	}

	// Intervenção P3 enquanto vigente: titular cria, outro coordenador não.
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c2, NovaIntervencaoDespacho{DespachoID: desp1.ID}); codigoErro(err) != "coordenador_divergente" {
		t.Fatalf("O1: intervenção por outro coordenador deveria falhar, veio %v", err)
	}
	int1, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, PaneObservado: ponteiro("w1:p31"), SessaoObservada: ponteiro("A")})
	if err != nil || int1.JaExiste || !int1.Vigente || int1.Estado != "aberta" || int1.SessaoObservada != "A" {
		t.Fatalf("intervenção vigente deveria ser criada, veio %+v err=%v", int1, err)
	}
	pRef, err := refs.ParsePend(int1.PendenciaChave)
	if err != nil {
		t.Fatal(err)
	}

	// S8: sessão muda de A para B com a intervenção aberta: vínculo, texto e diário passam a mostrar B.
	intB, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, PaneObservado: ponteiro("w1:p31"), SessaoObservada: ponteiro("B"), SomenteExistente: true})
	if err != nil || !intB.JaExiste || !intB.SessaoAtualizada || intB.SessaoObservada != "B" || intB.SessaoAbertura != "A" || intB.PendenciaChave != int1.PendenciaChave {
		t.Fatalf("S8: esperava sessão vigente B com a mesma pendência, veio %+v err=%v", intB, err)
	}
	pv, err := st.VerPendencia(ctx, &c1, pRef)
	if err != nil {
		t.Fatal(err)
	}
	det := ""
	if pv.Detalhe != nil {
		det = *pv.Detalhe
	}
	if !strings.Contains(det, "sessão observada vigente B") || !strings.Contains(det, "na abertura da intervenção: A") || strings.Contains(det, "sessão observada vigente A") {
		t.Fatalf("S8: texto da pendência deveria mostrar a sessão vigente B, veio %q", det)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM evento WHERE tipo = 'us.intervencao_sessao'`); n != 1 {
		t.Fatalf("S8: esperava 1 evento us.intervencao_sessao, veio %d", n)
	}
	// Repetir com a mesma sessão não grava de novo (idempotente).
	if intB2, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, PaneObservado: ponteiro("w1:p31"), SessaoObservada: ponteiro("B")}); err != nil || intB2.SessaoAtualizada {
		t.Fatalf("S8: repetição com a mesma sessão não deveria regravar, veio %+v err=%v", intB2, err)
	}

	// O12: depois de liberar a reserva, o despacho deixa de ser vigente. A consulta da intervenção já
	// criada continua possível, mas não grava sessão; criar intervenção nova para despacho antigo falha.
	agora = agora.Add(time.Minute)
	if _, err := st.LiberarReserva(ctx, &c1, PedidoLiberacao{ID: resv1.ID, Dono: "coord-145", Geracao: resv1.Geracao, Motivo: "devolvida", PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: resv1.Geracao}}); err != nil {
		t.Fatalf("LiberarReserva: %v", err)
	}
	intC, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, SessaoObservada: ponteiro("C")})
	if err != nil || !intC.JaExiste || intC.Vigente || intC.SessaoAtualizada || intC.SessaoObservada != "B" {
		t.Fatalf("O12: consulta após liberação deveria devolver o vínculo sem gravar C, veio %+v err=%v", intC, err)
	}
	op2 := 2
	if _, err := st.ResponderPendencia(ctx, &c1, pRef, Resposta{Opcao: &op2, Por: "humano"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &c1, pRef, ""); err != nil {
		t.Fatal(err)
	}

	// Capacidade volta: reserva 2 e despacho 2 na mesma rodada e pane.
	resv2 := prepararDespachoVivo(t, st, &c1, o.ID, u, "w1:p32", 1)
	desp2 := registrarDespachoR12(t, st, &c1, o.ID, u, resv2, "w1:p32", 1)
	if desp2.ID == desp1.ID {
		t.Fatal("esperava despacho novo")
	}
	// Despacho inexistente não cria pendência.
	antes := contarLinhas(t, st, `SELECT COUNT(*) FROM pendencia WHERE projeto = 'orq' AND ref = 145`)
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp2.ID + 1000}); codigoErro(err) != "despacho_nao_encontrado" {
		t.Fatalf("despacho inexistente deveria dar despacho_nao_encontrado, veio %v", err)
	}
	if depois := contarLinhas(t, st, `SELECT COUNT(*) FROM pendencia WHERE projeto = 'orq' AND ref = 145`); depois != antes {
		t.Fatalf("O12: nenhuma pendência deveria ser criada (antes %d, depois %d)", antes, depois)
	}
	// O1: --despacho antigo com a reserva nova é recusado (o ID informado precisa ser o vigente).
	rAntigo, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "antigo", Rodada: 1, DespachoID: ponteiro(desp1.ID), ReservaID: ponteiro(resv2.ID), Geracao: ponteiro(resv2.Geracao),
		PaneID: ponteiro("w1:p32"), SessaoID: ponteiro("A"), StatusPane: "done", MaxTentativas: 3,
	})
	if err != nil || rAntigo.Autorizada || !strings.HasPrefix(rAntigo.Impedimento, "despacho_divergente:") {
		t.Fatalf("O1: despacho antigo com reserva nova deveria ser recusado, veio %+v err=%v", rAntigo, err)
	}
}

func TestR12IntervencaoNaoCriadaParaDespachoNaoVigente(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	agora := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }
	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-145", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c1, NovaOnda{Nome: "r12b", Titulo: "R12b", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"})
	if err != nil {
		t.Fatal(err)
	}
	resv1 := prepararDespachoVivo(t, st, &c1, o.ID, u, "w1:p31", 1)
	desp1 := registrarDespachoR12(t, st, &c1, o.ID, u, resv1, "w1:p31", 1)
	// Só consulta: sem vínculo, devolve inexistente e não cria nada.
	cons, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, SessaoObservada: ponteiro("A"), SomenteExistente: true})
	if err != nil || cons.Estado != "inexistente" || cons.JaExiste || !cons.Vigente {
		t.Fatalf("SomenteExistente sem vínculo deveria devolver inexistente, veio %+v err=%v", cons, err)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM pendencia`); n != 0 {
		t.Fatalf("SomenteExistente não deveria criar pendência (veio %d)", n)
	}
	agora = agora.Add(time.Minute)
	if _, err := st.LiberarReserva(ctx, &c1, PedidoLiberacao{ID: resv1.ID, Dono: "coord-145", Geracao: resv1.Geracao, Motivo: "devolvida", PaneVerificado: &PaneVerificado{PaneID: "w1:p31", Status: "done", VerificadoEm: st.Now().Format(time.RFC3339Nano), Geracao: resv1.Geracao}}); err != nil {
		t.Fatalf("LiberarReserva: %v", err)
	}
	// O12: pedido tardio para o despacho liberado não cria intervenção.
	if _, err := st.RegistrarIntervencaoDespacho(ctx, &c1, NovaIntervencaoDespacho{DespachoID: desp1.ID, SessaoObservada: ponteiro("A")}); codigoErro(err) != "despacho_nao_vigente" {
		t.Fatalf("O12: despacho liberado deveria dar despacho_nao_vigente, veio %v", err)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM pendencia`); n != 0 {
		t.Fatalf("O12: nenhuma pendência deveria existir, veio %d", n)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM intervencao_despacho`); n != 0 {
		t.Fatalf("O12: nenhum vínculo deveria existir, veio %d", n)
	}
	// A retomada do despacho liberado também não é autorizada (mesma regra comum).
	r, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{
		Chave: "tardia", Rodada: 1, DespachoID: ponteiro(desp1.ID), ReservaID: ponteiro(resv1.ID), Geracao: ponteiro(resv1.Geracao),
		PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 1,
	})
	if err != nil || r.Autorizada {
		t.Fatalf("retomada de despacho liberado não deveria ser autorizada, veio %+v err=%v", r, err)
	}
}

func opcoesJSON(t *testing.T, ops ...Opcao) sql.NullString {
	t.Helper()
	b, err := json.Marshal(ops)
	if err != nil {
		t.Fatal(err)
	}
	return sql.NullString{String: string(b), Valid: true}
}

func TestR12CatalogoAcoesSemLinguagemLivre(t *testing.T) {
	op1 := sql.NullInt64{Int64: 1, Valid: true}
	sem := sql.NullInt64{}
	livre := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	vazio := sql.NullString{}

	// O7: autorização de reenvio só por opção tipada com título do catálogo.
	casosReenvio := []struct {
		nome string
		o    Opcao
		quer bool
	}{
		{"catálogo", Opcao{ID: 1, Titulo: "Autorizar novo envio", Descricao: "Reenviar agora.", Acao: AcaoAutorizarReenvio}, true},
		{"catálogo caixa e ponto", Opcao{ID: 1, Titulo: "autorizar  NOVO envio.", Acao: AcaoAutorizarReenvio}, true},
		{"escopo reduzido", Opcao{ID: 1, Titulo: "Autorizar somente o estudo da proposta", Descricao: "Limitar a escolha ao estudo da proposta.", Acao: AcaoAutorizarReenvio}, false},
		{"adiamento", Opcao{ID: 1, Titulo: "Decidir na próxima semana", Acao: AcaoAutorizarReenvio}, false},
		{"sem ação tipada", Opcao{ID: 1, Titulo: "Autorizar novo envio"}, false},
		{"ação de outro efeito", Opcao{ID: 1, Titulo: "Autorizar novo envio", Acao: AcaoRetomarManual}, false},
		{"descrição negativa", Opcao{ID: 1, Titulo: "Autorizar novo envio", Descricao: "Não reenviar.", Acao: AcaoAutorizarReenvio}, false},
		{"pergunta", Opcao{ID: 1, Titulo: "Autorizar novo envio?", Acao: AcaoAutorizarReenvio}, false},
	}
	for _, c := range casosReenvio {
		if got := respostaHumanaAutorizaReenvio(vazio, op1, opcoesJSON(t, c.o)); got != c.quer {
			t.Errorf("reenvio %s: quer %v, veio %v", c.nome, c.quer, got)
		}
	}
	for _, txt := range []string{"Sim", "sim, autorizo o reenvio", "Autorizado reenviar", "Opção 1"} {
		if respostaHumanaAutorizaReenvio(livre(txt), sem, opcoesJSON(t, Opcao{ID: 1, Titulo: "Autorizar novo envio", Acao: AcaoAutorizarReenvio})) {
			t.Errorf("texto livre %q não deveria autorizar reenvio", txt)
		}
	}

	// O2: resolução do episódio só por opção tipada com título do catálogo (classe exata quando citada).
	casosDecisao := []struct {
		nome string
		o    Opcao
		quer bool
	}{
		{"modelo com classe", Opcao{ID: 1, Titulo: "Redesenhar a invariante da classe alfa antes de nova rodada", Descricao: "Unifica a fonte de verdade da classe.", Acao: AcaoResolverEpisodio}, true},
		{"aceitar limite", Opcao{ID: 1, Titulo: "Aceitar limite documentado e isolar a variante residual", Acao: AcaoResolverEpisodio}, true},
		{"redesenhar agora", Opcao{ID: 1, Titulo: "Redesenhar agora", Descricao: "Redesenhar agora.", Acao: AcaoResolverEpisodio}, true},
		{"outra classe", Opcao{ID: 1, Titulo: "Redesenhar a invariante da classe beta antes de nova rodada", Acao: AcaoResolverEpisodio}, false},
		{"estudo", Opcao{ID: 1, Titulo: "Autorizar somente o estudo da proposta", Acao: AcaoResolverEpisodio}, false},
		{"votar futuramente", Opcao{ID: 1, Titulo: "Votar futuramente se devemos prosseguir", Acao: AcaoResolverEpisodio}, false},
		{"analisar", Opcao{ID: 1, Titulo: "Analisar alternativas", Acao: AcaoResolverEpisodio}, false},
		{"sem ação", Opcao{ID: 1, Titulo: "Redesenhar agora"}, false},
		{"descrição condicional", Opcao{ID: 1, Titulo: "Redesenhar agora", Descricao: "Somente se a diretoria aprovar.", Acao: AcaoResolverEpisodio}, false},
	}
	for _, c := range casosDecisao {
		if got := respostaHumanaResolveDecisao(vazio, op1, opcoesJSON(t, c.o), "alfa"); got != c.quer {
			t.Errorf("decisão %s: quer %v, veio %v", c.nome, c.quer, got)
		}
	}
	if respostaHumanaResolveDecisao(livre("Sim, autorizo redesenhar"), sem, vazio, "alfa") {
		t.Errorf("texto livre não deveria resolver episódio")
	}

	// Efeitos distintos: vetar veta; adiar e retomar manualmente não vetam; inconclusivo bloqueia.
	casosVeto := []struct {
		nome string
		resp sql.NullString
		op   sql.NullInt64
		ops  sql.NullString
		quer bool
		acao string
	}{
		{"encerrar rodada", vazio, op1, opcoesJSON(t, Opcao{ID: 1, Titulo: "Não retomar e encerrar a rodada", Acao: AcaoEncerrarRodada}), true, AcaoEncerrarRodada},
		{"legado sem ação", vazio, op1, opcoesJSON(t, Opcao{ID: 1, Titulo: "Não retomar e encerrar a rodada"}), true, AcaoEncerrarRodada},
		{"retomar manual", vazio, op1, opcoesJSON(t, Opcao{ID: 1, Titulo: "Confirmar sessão e retomar manualmente", Acao: AcaoRetomarManual}), false, AcaoRetomarManual},
		{"adiar", vazio, op1, opcoesJSON(t, Opcao{ID: 1, Titulo: "Adiar a decisão", Acao: AcaoAdiar}), false, AcaoAdiar},
		{"ação forjada", vazio, op1, opcoesJSON(t, Opcao{ID: 1, Titulo: "Não retomar e encerrar a rodada", Acao: AcaoRetomarManual}), true, ""},
		{"texto livre", livre("pode seguir"), sem, vazio, true, ""},
		{"opção fora do catálogo da pendência", vazio, sql.NullInt64{Int64: 7, Valid: true}, opcoesJSON(t, Opcao{ID: 1, Titulo: "Adiar a decisão", Acao: AcaoAdiar}), true, ""},
	}
	for _, c := range casosVeto {
		veta, acao := efeitoVetoDaEscolha(c.resp, c.op, c.ops)
		if veta != c.quer || acao != c.acao {
			t.Errorf("veto %s: quer (%v, %q), veio (%v, %q)", c.nome, c.quer, c.acao, veta, acao)
		}
	}
}

func TestR12VetoLegadoEscopadoPeloCampoEstruturado(t *testing.T) {
	leg := func(n, chave, pane string) (string, string) {
		titulo := "Intervenção humana para retomada de orq/145 (R" + n + ", chave " + chave + ")"
		detalhe := "A US orq/145 (rodada R" + n + ", pane " + pane + ", chave " + chave + ", despacho_intervencao: orq/145:r" + n + ":" + pane + ")\n- Despacho: orq/145:r" + n + ":" + pane
		return titulo, detalhe
	}
	casos := []struct {
		nome          string
		n, chave, pnl string
		rodada        int
		pane          string
		quer          bool
	}{
		{"R10 com chave origem-r1 não alcança R1", "10", "origem-r1", "w1:p31", 1, "w1:p31", false},
		{"R10 alcança R10", "10", "origem-r1", "w1:p31", 10, "w1:p31", true},
		{"R1 com chave de outro pane alcança R1 no pane do despacho", "1", "origem-w1:p99", "w1:p31", 1, "w1:p31", true},
		{"R1 de outro pane não alcança", "1", "k", "w1:p32", 1, "w1:p31", false},
		{"R1 não alcança R10", "1", "origem-r10", "w1:p31", 10, "w1:p31", false},
	}
	for _, c := range casos {
		titulo, detalhe := leg(c.n, c.chave, c.pnl)
		if got := escopoLegadoAlcanca(titulo, detalhe, "orq/145", c.rodada, c.pane); got != c.quer {
			t.Errorf("%s: quer %v, veio %v", c.nome, c.quer, got)
		}
	}
	// Outra US no campo estruturado não alcança.
	if escopoLegadoAlcanca("x", "Despacho: orq/143:r1:w1:p31", "orq/145", 1, "w1:p31") {
		t.Errorf("campo estruturado de outra US não deveria alcançar")
	}
	// Só o título fixo: escopo por US e rodada do título (a chave no título não conta).
	if !escopoLegadoAlcanca("Intervenção humana para retomada de orq/145 (R1, chave origem-r10)", "sem campo", "orq/145", 1, "w1:p31") ||
		escopoLegadoAlcanca("Intervenção humana para retomada de orq/145 (R10, chave origem-r1)", "sem campo", "orq/145", 1, "w1:p31") {
		t.Errorf("rodada pelo prefixo fixo do título deveria ignorar a chave")
	}
	// Sem nenhum campo reconhecível: leitura conservadora (o veto existente não se perde).
	if !escopoLegadoAlcanca("Decisão de intervenção", "texto livre", "orq/145", 7, "w1:p31") {
		t.Errorf("veto legado sem escopo reconhecível deveria valer para a US")
	}
}

func TestR12IdentidadeCanonicaDaPR(t *testing.T) {
	base, err := normalizarPRURL("https://github.com/BasisTI/orq/pull/76")
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://github.com/basisti/orq/pull/76" {
		t.Fatalf("forma canônica inesperada: %s", base)
	}
	for _, v := range []string{
		"https://github.com:443/BasisTI/orq/pull/76",
		"https://github.com.:443/BasisTI/orq/pull/76",
		"http://github.com/BasisTI/orq/pull/76",
		"http://github.com:80/basisti/orq/pull/76",
		"https://GITHUB.com/basisti/ORQ/pull/76/",
		"https://github.com/BasisTI/orq/pull/76/files?x=1#y",
	} {
		got, err := normalizarPRURL(v)
		if err != nil || got != base {
			t.Errorf("%s: quer %s, veio %s (%v)", v, base, got, err)
		}
	}
	// Porta não padrão e outra forja continuam sendo identidades diferentes.
	for _, v := range []string{"https://github.com:8443/BasisTI/orq/pull/76", "https://gitlab.com/BasisTI/orq/-/merge_requests/76", "https://github.com/BasisTI/skills/pull/76"} {
		if got, _ := normalizarPRURL(v); got == base {
			t.Errorf("%s não deveria virar a mesma identidade", v)
		}
	}
}

func TestR12VersaoVigenteUneGrafiasDaPR(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	st.Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	c1, err := st.RegistrarCoord(ctx, Registro{Nome: "coord-145", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 145}
	if _, err := st.CriarOnda(ctx, c1, NovaOnda{Nome: "r12c", Titulo: "R12c", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"}); err != nil {
		t.Fatal(err)
	}
	sha := "f85b180"
	if r, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{Chave: "v3", Rodada: 1, PRURL: ponteiro("https://github.com/BasisTI/orq/pull/76"), SHA: ponteiro(sha), VersaoEntrega: ponteiro(3), RelatorioValido: true}); err != nil || r.Acao != "relatorio_ja_disponivel" {
		t.Fatalf("v3: %+v %v", r, err)
	}
	for _, grafia := range []string{"https://github.com:443/BasisTI/orq/pull/76", "http://github.com/BasisTI/orq/pull/76"} {
		for _, dry := range []bool{false, true} {
			r, err := st.SolicitarRetomada(ctx, &c1, u, PedidoRetomada{Chave: "v1-" + grafia[:5], Rodada: 1, PRURL: ponteiro(grafia), SHA: ponteiro(sha), VersaoEntrega: ponteiro(1), RelatorioValido: true, DryRun: dry})
			if err != nil || r.Acao != "entrega_incompativel" || r.Impedimento != "versao_entrega_inferior_a_vigente" {
				t.Fatalf("O10 %s dry=%v: v1 após v3 deveria ser recusada, veio %+v err=%v", grafia, dry, r, err)
			}
		}
	}
	if n := contarLinhas(t, st, `SELECT COUNT(DISTINCT pr_url) FROM entrega_rodada`); n != 1 {
		t.Fatalf("O10: esperava uma única identidade de PR persistida, veio %d", n)
	}
	if n := contarLinhas(t, st, `SELECT COUNT(*) FROM entrega_rodada WHERE versao = 1`); n != 0 {
		t.Fatalf("O10: v1 não deveria ser persistida, veio %d", n)
	}
}
