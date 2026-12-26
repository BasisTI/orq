package central

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/output"
)

func TestVariantesPorPREClasse(t *testing.T) {
	st, ctx, c, _, u := prepararAmbienteRetomada(t, 172)
	pr := "https://github.com/BasisTI/orq/pull/88"
	irma := "https://github.com/BasisTI/outro/pull/88"
	sha := strings.Repeat("a", 40)
	p := AlvoVariantes{1, 4, pr, sha, 1}
	n := NovoAchadoRevisao{Rodada: 1, PRURL: pr, ClasseCausa: "A", Severidade: "menor", Variante: "uma", Modelo: strPtr("gpt-6.3-astra"), SHA: &sha}
	gravar := func(x NovoAchadoRevisao) bool {
		t.Helper()
		v, e := st.RegistrarAchadoRevisao(ctx, &c, u, x)
		if e != nil {
			t.Fatal(e)
		}
		return v.Criado
	}
	gravar(n)
	n.PRURL = "http://github.com:80/basisti/orq/pull/88?x=1"
	n.SHA = strPtr("AAAAAAA")
	if gravar(n) {
		t.Fatal("replay duplicou achado")
	}
	alterado := n
	alterado.FalsoAceite = true
	if _, e := st.RegistrarAchadoRevisao(ctx, &c, u, alterado); e == nil || output.AsError(e).Code != CodigoChaveIdempotenteDiv {
		t.Fatalf("colisão ignorada: %v", e)
	}
	n.Variante = "duas"
	gravar(n)
	n.Rodada = 2
	n.ClasseCausa = "B"
	gravar(n)
	m, e := st.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || !m.Completa || len(m.Variantes) != 0 {
		t.Fatalf("duas variantes na primeira rodada: %+v %v", m, e)
	}
	n.Rodada = 3
	n.ClasseCausa = "A"
	gravar(n)
	m, e = st.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || m.Completa || len(m.Variantes) != 2 || len(m.Rodadas["a"]) != 2 || len(m.Historico) != 4 {
		t.Fatalf("A/B/A: %+v %v", m, e)
	}
	plano := PedidoPlanoDespacho{Rodada: 4, Papel: "revisao", PRURL: pr, SHA: sha}
	b, e := st.PlanejarDespacho(ctx, &c, u, plano)
	if e != nil || b.Elegivel || len(b.Bloqueios) == 0 || b.Bloqueios[0].Codigo != CodigoVariantes {
		t.Fatalf("plano %+v %v", b, e)
	}
	plano.PRURL = irma
	x, e := st.PlanejarDespacho(ctx, &c, u, plano)
	if e != nil || !x.Elegivel || x.ChaveIdempotente == b.ChaveIdempotente {
		t.Fatalf("irmã %+v %v", x, e)
	}
	if _, e = st.AprovarPR(ctx, &c, u, AprovacaoPR{PRURL: pr, Rodada: 4, SHA: sha}); e != nil {
		t.Fatal(e)
	}
	m, e = st.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || !m.Aprovada || m.Bloqueio().Codigo != CodigoPRJaAprovadaMesmoSHA {
		t.Fatalf("aprovação %+v %v", m, e)
	}
}

func TestVariantesR3FilaUltimaCIPorPR(t *testing.T) {
	s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
	// Um aceite antigo na grafia canônica não vale após o avanço da PR.
	evento := func(url, sha string) {
		t.Helper()
		err := s.escrever(ctx, func(q *tx) error {
			_, _, e := s.emitirEventoAcompanhamentoTx(ctx, q, novoEventoAcomp{
				chaveDedup: url + sha, ondaID: o.ID, projeto: u.Projeto, ref: u.Ref, ciclo: 1,
				tipo: TipoEventoCIResultado, origemTipo: OrigemAcompCI, acaoPossivel: AcaoVerificarPrecondicoes,
				evidencia: map[string]any{"mr_url": url, "sha": sha, "estado_aceite": EstadoAceiteAceita},
			})
			return e
		})
		exigirR2(t, err)
	}
	evento(prR2, shaR2)
	evento("http://github.com:80/BasisTI/orq/pull/88", strings.Repeat("b", 40))
	evento("https://github.com/basisti/outro/pull/88", shaR2)
	_, err := s.IniciarTransicao(ctx, &c, u, PedidoIniciarTransicao{Rodada: 1, OrigemEtapa: "implementacao", PRURL: prR2, SHA: shaR2, TitularExecucao: "teste", Veredito: "entregue"})
	exigirR2(t, err)
	if contarLinhas(t, s, "SELECT count(*) FROM telemetria_evento WHERE tipo='elegivel' AND papel='revisao'") != 0 {
		t.Fatal("aceite antigo ou de outra PR abriu a fila")
	}
}
