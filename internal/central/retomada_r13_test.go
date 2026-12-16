package central

import (
	"context"
	"database/sql"
	"github.com/BasisTI/orq/internal/pgteste"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/BasisTI/orq/internal/refs"
)

func TestR13CatalogoRecusaDescricaoLivre(t *testing.T) {
	op := sql.NullInt64{Valid: true, Int64: 1}
	for _, o := range []Opcao{
		{ID: 1, Titulo: "Autorizar novo envio", Acao: AcaoAutorizarReenvio, Descricao: "A autorização fica para sexta-feira. Somente consulta agora."},
		{ID: 1, Titulo: "Redesenhar agora", Acao: AcaoResolverEpisodio, Descricao: "A decisão fica para sexta-feira. Esta opção serve exclusivamente para consulta."},
	} {
		ops := opcoesJSON(t, o)
		if respostaHumanaAutorizaReenvio(sql.NullString{}, op, ops) || respostaHumanaResolveDecisao(sql.NullString{}, op, ops, "alfa") {
			t.Errorf("descrição livre produziu efeito: %v", o)
		}
	}
}

func TestR13EscopoDoVeto(t *testing.T) {
	detalhe := "chave despacho:orq/145:r1:w1:p31, despacho_intervencao: orq/145:r10:w1:p31)\n- Despacho: orq/145:r10:w1:p31\n- chave: despacho:orq/145:r1:w1:p31"
	if escopoLegadoAlcanca("", detalhe, "orq/145", 1, "w1:p31") || !escopoLegadoAlcanca("", detalhe, "orq/145", 10, "w1:p31") {
		t.Fatal("chave livre mudou o veto")
	}
}

func TestR13SessaoSomenteComPaneConfirmado(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	c := coord(t, st, "coord-145", "wA:p1", "orq")
	u := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c, NovaOnda{Nome: "r13", Titulo: "R13", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"})
	if err != nil {
		t.Fatal(err)
	}
	res := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)
	d := registrarDespachoR12(t, st, &c, o.ID, u, res, "w1:p31", 1)
	for _, tc := range []struct{ pane, sessao, quer string }{{"w1:p31", "A", "A"}, {"w1:p32", "B", ""}, {"w1:p31", "B", "B"}, {"w1:p31", "", ""}, {"w1:p31", "C", "C"}, {"", "D", ""}} {
		p := NovaIntervencaoDespacho{DespachoID: d.ID}
		if tc.pane != "" {
			p.PaneObservado = &tc.pane
		}
		if tc.sessao != "" {
			p.SessaoObservada = &tc.sessao
		}
		r, err := st.RegistrarIntervencaoDespacho(ctx, &c, p)
		if err != nil {
			t.Fatal(err)
		}
		if r.SessaoAbertura != "A" || r.PaneID != "w1:p31" || r.SessaoObservada != tc.quer {
			t.Errorf("observação %+v, resposta %+v", tc, r)
		}
		ref, _ := refs.ParsePend(r.PendenciaChave)
		pv, err := st.VerPendencia(ctx, &c, ref)
		if err != nil || pv.Detalhe == nil {
			t.Fatalf("pendência ausente: %v", err)
		}
		if tc.quer == "" && !strings.Contains(*pv.Detalhe, "sessão observada vigente ausente") {
			t.Errorf("sessão sem confirmação ainda exibida: %s", *pv.Detalhe)
		}
	}
}

func TestR13MigrarVersoesEquivalentes(t *testing.T) {
	ctx := context.Background()
	db := pgteste.Novo(t)
	anteriores := migrationsMais(t, "").(fstest.MapFS)
	for nome := range anteriores {
		if nome >= "migrations/0027_" {
			delete(anteriores, nome)
		}
	}
	st, err := OpenCom(ctx, db, Opcoes{Migracoes: anteriores})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c := coord(t, st, "coord-145", "wA:p1", "orq")
	u := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c, NovaOnda{Nome: "r13", Titulo: "R13", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"})
	if err != nil {
		t.Fatal(err)
	}
	for i, pr := range []string{"https://github.com:443/BasisTI/orq/pull/76", "http://github.com./basisti/orq/pull/76", "https://github.com/basisti/orq/pull/76", "https://github.com:8443/basisti/orq/pull/76"} {
		_, err := st.db.ExecContext(ctx, `INSERT INTO entrega_rodada(projeto,ref,onda_id,rodada,pr_url,sha,versao,registrada_em)
 VALUES('orq',145,$1,1,$2,'f85b180',$3,'2026-12-16T14:00:00Z')`, o.ID, pr, []int{3, 3, 1, 5}[i])
		if err != nil {
			t.Fatal(err)
		}
	}
	nova, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer nova.Close()
	pr := "https://github.com/basisti/orq/pull/76"
	if n := contarLinhas(t, nova, "SELECT count(*) FROM entrega_rodada WHERE pr_url=$1", pr); n != 2 {
		t.Fatalf("esperava v1 e v3, achei %d", n)
	}
	for _, v := range []int{1, 3} {
		r, err := nova.SolicitarRetomada(ctx, &c, u, PedidoRetomada{Chave: "replay", Rodada: 1, PRURL: &pr, SHA: ponteiro("f85b180"), VersaoEntrega: &v, RelatorioValido: true})
		if err != nil || v == 1 && r.Acao != "entrega_incompativel" || v == 3 && r.Acao != "relatorio_ja_disponivel" {
			t.Fatalf("v%d: %+v %v", v, r, err)
		}
	}
}

func TestR13DecisaoPorTentativa(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	c := coord(t, st, "coord-145", "wA:p1", "orq")
	u := refs.US{Projeto: "orq", Ref: 145}
	o, err := st.CriarOnda(ctx, c, NovaOnda{Nome: "r13", Titulo: "R13", US: []refs.US{u}, Ate: "mr-pronta", Ordem: "livre"})
	if err != nil {
		t.Fatal(err)
	}
	res := prepararDespachoVivo(t, st, &c, o.ID, u, "w1:p31", 1)
	p := PedidoRetomada{Chave: "primeiro", Rodada: 1, ReservaID: &res.ID, Geracao: &res.Geracao, PaneID: ponteiro("w1:p31"), StatusPane: "done", MaxTentativas: 2}
	if r, err := st.SolicitarRetomada(ctx, &c, u, p); err != nil || !r.Autorizada {
		t.Fatalf("primeira: %+v %v", r, err)
	}
	p.ConfirmarPreEnvio = true
	r, err := st.SolicitarRetomada(ctx, &c, u, p)
	if err != nil || !r.Autorizada {
		t.Fatalf("confirmação: %+v %v", r, err)
	}
	id := r.Retomada.ID
	if _, err := st.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: p.Chave, TokenEnvio: r.Retomada.TokenEnvio, Status: StatusRetomadaIncerta}); err != nil {
		t.Fatal(err)
	}
	p.Chave, p.ConfirmarPreEnvio, p.ReconciliarAnterior = "segundo", false, true
	falsa, err := st.RegistrarPendencia(ctx, NovaPendencia{US: u, Tipo: "decisao", Titulo: "Reenviar tentativa terceira?", Autor: c.Nome, Detalhe: "A tentativa primeiro ficou fora do escopo.", Slug: "outra", Opcoes: opcoesReenvio()})
	if err != nil {
		t.Fatal(err)
	}
	responder := func(chave string, op int) {
		ref, err := refs.ParsePend(chave)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.ResponderPendencia(ctx, &c, ref, Resposta{Opcao: &op, Por: "chat"}); err != nil {
			t.Fatal(err)
		}
		if _, err = st.ResolverPendencia(ctx, &c, ref, ""); err != nil {
			t.Fatal(err)
		}
		p.DecisaoHumana = &chave
	}
	responder(falsa.Pendencia.Chave, 1)
	if _, err := st.SolicitarRetomada(ctx, &c, u, p); codigoErro(err) != CodigoPendenciaNaoCorrespondente {
		t.Fatalf("menção lateral: %v", err)
	}
	if _, err := st.AbrirDecisaoReenvio(ctx, &c, u, id+1); codigoErro(err) != "tentativa_nao_vigente" {
		t.Fatalf("outra tentativa: %v", err)
	}
	abrir := func() string {
		d, err := st.AbrirDecisaoReenvio(ctx, &c, u, id)
		if err != nil {
			t.Fatal(err)
		}
		return d.Chave
	}
	adiada := abrir()
	if abrir() != adiada {
		t.Fatal("duplicou decisão")
	}
	responder(adiada, 3)
	if _, err := st.SolicitarRetomada(ctx, &c, u, p); codigoErro(err) != "decisao_humana_negativa" {
		t.Fatalf("adiamento: %v", err)
	}
	veto := abrir()
	if veto == adiada {
		t.Fatal("adiamento não permitiu nova consulta")
	}
	responder(veto, 2)
	if abrir() != veto {
		t.Fatal("perdeu veto")
	}
	if _, err := st.SolicitarRetomada(ctx, &c, u, p); codigoErro(err) != "decisao_humana_negativa" {
		t.Fatalf("veto: %v", err)
	}
	if n := contarLinhas(t, st, "SELECT count(*) FROM retomada_tentativa WHERE status='incerta' AND concluida_em IS NULL"); n != 1 {
		t.Fatal("reconciliou sem autorização")
	}
}
