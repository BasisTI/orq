package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type fonteEspiaDetalhe struct {
	Fonte
	snapChamadas       int
	snapWebChamadas    int
	verOndaChamadas    int
	lerUSChamadas      int
	verPendChamadas    int
	histRespChamadas   int
	lerSpecChamadas    int
	detalheWebChamadas int
	resumoChamadas     int
	falharResumo       bool
	falharDetalhe      bool
}

func (f *fonteEspiaDetalhe) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	f.snapChamadas++
	return f.Fonte.Snapshot(ctx, incluirEncerradas)
}

func (f *fonteEspiaDetalhe) SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error) {
	f.snapWebChamadas++
	return f.Fonte.SnapshotWeb(ctx, incluirEncerradas)
}

func (f *fonteEspiaDetalhe) VerOnda(ctx context.Context, id int64) (central.Onda, error) {
	f.verOndaChamadas++
	return f.Fonte.VerOnda(ctx, id)
}

func (f *fonteEspiaDetalhe) LerUS(ctx context.Context, u refs.US) (central.US, error) {
	f.lerUSChamadas++
	return f.Fonte.LerUS(ctx, u)
}

func (f *fonteEspiaDetalhe) VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error) {
	f.verPendChamadas++
	return f.Fonte.VerPendencia(ctx, coord, p)
}

func (f *fonteEspiaDetalhe) HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error) {
	f.histRespChamadas++
	return f.Fonte.HistoricoRespostas(ctx, p)
}

func (f *fonteEspiaDetalhe) LerSpecCache(ctx context.Context, u refs.US, sha string) (central.SpecCache, error) {
	f.lerSpecChamadas++
	return f.Fonte.LerSpecCache(ctx, u, sha)
}

func (f *fonteEspiaDetalhe) DetalhePendenciaWeb(ctx context.Context, p refs.Pend) (central.DetalhePendenciaWeb, error) {
	f.detalheWebChamadas++
	if f.falharDetalhe {
		return central.DetalhePendenciaWeb{}, errors.New("erro interno simulado detalhe")
	}
	return f.Fonte.DetalhePendenciaWeb(ctx, p)
}

func (f *fonteEspiaDetalhe) ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error) {
	f.resumoChamadas++
	if f.falharResumo {
		return central.ResumoCabecalhoWeb{}, errors.New("banco ocupado simulado")
	}
	return f.Fonte.ResumoCabecalhoWeb(ctx)
}

// mostrarLegado reproduz exatamente o fluxo anterior da US #178 (VerPendencia + HistoricoRespostas +
// comAbasSnap/Snapshot + completarOndas/VerOnda + specDaValidacao + LerUS) para comparação antes/depois.
func (s *Servidor) mostrarLegado(w http.ResponseWriter, r *http.Request) {
	ref, ok := pendDe(r)
	if !ok {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Endereço de pendência inválido.", "/")
		return
	}
	ctx := r.Context()
	p, err := s.fonte().VerPendencia(ctx, nil, ref)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	hist, err := s.fonte().HistoricoRespostas(ctx, ref)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	b, snap, snapOK := s.comAbasSnap(r, base{Titulo: p.ID + " " + p.Texto, Usuario: usuarioDe(r)}, abaTabPendencias)
	d := struct {
		base
		P                           central.Pendencia
		USID                        string
		Contexto                    *PendContexto
		Detalhe                     any
		Aberta, ResolvidaEm         string
		RespondidaEm, RespostaAtual string
		TaigaURL, TaigaTitulo       string
		MRs                         []linkMR
		Historico                   []respostaVista
		Spec                        SpecPainel
		TemSpec                     bool
		Acao                        string
		Registrada                  bool
		Erro                        string
		LimiteTexto                 int
		HX                          bool
		ComComp                     bool
		Trocar                      bool
		Href                        string
		AtualOpcao                  int
		TextoAtual                  string
	}{base: b, P: p, USID: refs.Exibir(ref.US.Ref), Aberta: s.quando(p.AbertaEm), Acao: refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero) + "/responder",
		Registrada: r.FormValue("registrada") == "1", LimiteTexto: LimiteTexto, Href: refs.RotaPendencia(ref.US.Projeto, ref.US.Ref, ref.Numero)}
	ondas := map[int64]infoOnda{}
	var tons map[string]int
	if snapOK {
		ondas, tons = infosOndasDe(snap), tonsDe(snap)
	}
	s.completarOndas(ctx, ondas, p)
	d.Contexto = contextoPendDe(p, ondas, tons)
	d.Contexto.semDonoProprio(idDe(r))
	if p.Estado == central.EstadoRespondida {
		d.Trocar, d.TextoAtual = true, derefStr(p.Resposta)
		if p.RespostaOpcao != nil {
			d.AtualOpcao = *p.RespostaOpcao
		}
	}
	if p.Detalhe != nil {
		d.Detalhe = RenderizarMarkdown(*p.Detalhe)
	}
	d.Spec, d.TemSpec = s.specDaValidacao(r, ref, p)
	d.Cheia = d.TemSpec
	if p.ResolvidaEm != nil {
		d.ResolvidaEm = s.quando(*p.ResolvidaEm)
	}
	if p.RespondidaEm != nil {
		d.RespondidaEm = s.quando(*p.RespondidaEm)
		d.RespostaAtual = textoDaResposta(p.RespostaOpcao, p.Opcoes, p.Resposta)
	}
	if u, err := s.fonte().LerUS(ctx, ref.US); err == nil {
		if u.Taiga.URL != nil {
			d.TaigaURL = *u.Taiga.URL
		}
		if u.Taiga.Titulo != nil {
			d.TaigaTitulo = *u.Taiga.Titulo
		}
		for _, m := range u.MRs {
			est := ""
			if m.Estado != nil {
				est = *m.Estado
			}
			l := linkMR{URL: m.URL, Rotulo: m.RefCurta(), Estado: est}
			if m.DraftComPrecondicao() {
				l.Precondicao = *m.Precondicao
			}
			d.MRs = append(d.MRs, l)
		}
	}
	for _, h := range hist {
		por := h.Por
		if h.PorNome != "" {
			por = h.PorNome
		}
		d.Historico = append(d.Historico, respostaVista{Quando: s.quando(h.Em), Por: por, Texto: textoDoHistorico(h)})
	}
	s.pagina(w, http.StatusOK, "detalhe", d)
}

func TestDetalhePendenciaNaoChamaSnapshotVerOndaOuLerUS(t *testing.T) {
	c := vazia(t, false)
	agora := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	c.st.Now = func() time.Time { return agora }

	uAna, err := c.st.GarantirUsuario(c.ctx, "ana", "Ana Silva")
	c.ok(err)
	uBia, err := c.st.GarantirUsuario(c.ctx, "bia", "Bia Lima")
	c.ok(err)
	ctxAna := central.ComUsuario(c.ctx, uAna)
	ctxBia := central.ComUsuario(c.ctx, uBia)

	ctxAnaM := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "maq-ana", Hostname: "desk-ana"})
	ctxBiaM := central.ComMaquina(ctxBia, central.MaquinaLocal{Chave: "maq-bia", Hostname: "desk-bia"})
	_, err = c.st.PulsarMaquina(ctxAnaM)
	c.ok(err)
	_, err = c.st.PulsarMaquina(ctxBiaM)
	c.ok(err)

	// 1) Onda encerrada da Ana (orq #148) com pendência resolvida, histórico, Taiga e MR.
	coAna, err := c.st.RegistrarCoord(ctxAnaM, central.Registro{Nome: "ca", Pane: "wA:ca", Projeto: "orq"})
	c.ok(err)
	u148 := refs.US{Projeto: "orq", Ref: 148}
	ondaEnc, err := c.st.CriarOnda(ctxAnaM, coAna, central.NovaOnda{Titulo: "Onda encerrada #148", US: []refs.US{u148}})
	c.ok(err)
	mr148 := "https://github.com/BasisTI/orq/pull/88"
	_, _, err = c.st.AdicionarMR(ctxAnaM, &coAna, u148, mr148)
	c.ok(err)
	c.ok(c.st.GravarCache(ctxAnaM, central.FonteTaiga, u148.Chave(), central.ValorTaiga{
		Titulo: "Despacho sincrono",
		Status: "Done",
		URL:    "https://agile.basis.com.br/project/orq/us/148",
	}, nil))
	c.ok(c.st.GravarMR(ctxAnaM, mr148, central.ValorMR{Estado: "merged"}, nil))
	pRes, err := c.st.RegistrarPendencia(ctxAnaM, central.NovaPendencia{
		US:      u148,
		Tipo:    "decisao",
		Titulo:  "Confirmar estratégia de despacho",
		Autor:   "worker-148",
		Detalhe: "## Contexto\nDetalhe com <script>alert(1)</script> e [link](https://exemplo.com/ok).",
		Slug:    "dec-148",
		Hash:    "h148",
		Opcoes: []central.Opcao{
			{ID: 1, Titulo: "Opção A", Descricao: "Primeira", Recomendada: true},
			{ID: 2, Titulo: "Opção B", Descricao: "Segunda"},
		},
	})
	c.ok(err)
	op1 := 1
	_, err = c.st.ResponderPendencia(ctxAnaM, nil, refs.Pend{US: u148, Numero: pRes.Pendencia.Numero}, central.Resposta{Opcao: &op1, Texto: "seguir com A", Por: "ana"})
	c.ok(err)
	_, err = c.st.ResolverPendencia(ctxAnaM, &coAna, refs.Pend{US: u148, Numero: pRes.Pendencia.Numero}, "confirmado")
	c.ok(err)
	_, err = c.st.EncerrarOnda(ctxAnaM, coAna.Nome, ondaEnc.ID)
	c.ok(err)

	// 2) Onda aberta da Ana (orq #149) com pendência aberta de validação + spec e pendência respondida.
	u149 := refs.US{Projeto: "orq", Ref: 149}
	ondaAb, err := c.st.CriarOnda(ctxAnaM, coAna, central.NovaOnda{Titulo: "Onda aberta #149", US: []refs.US{u149}})
	c.ok(err)
	specMR := "https://github.com/BasisTI/orq/pull/89"
	specPath := "docs/specs/ep/tg-149-val"
	_, err = c.st.RegistrarSpec(ctxAnaM, &coAna, u149, specPath, specMR, false)
	c.ok(err)
	sha149 := "1234567890abcdef1234567890abcdef12345678"
	c.ok(c.st.GravarVersaoSpec(ctxAnaM, u149, specPath, specMR, sha149, true, []central.ArquivoSpec{
		{Caminho: specPath + "/spec.md", Papel: central.PapelPasta, Ordem: 1, Conteudo: "# Spec 149\nTexto da spec."},
		{Caminho: specPath + "/plano.md", Papel: central.PapelPasta, Ordem: 2, Conteudo: "# Plano 149\nPassos do plano."},
	}))
	c.ok(c.st.MarcarLeituraSpec(ctxAnaM, u149, sha149))
	pVal, err := c.st.AbrirValidacao(ctxAnaM, &coAna, u149, sha149, "wA:p2")
	c.ok(err)

	pResp, err := c.st.AbrirPendencia(ctxAnaM, &coAna, u149, "duvida", "Dúvida respondida", "wA:p3")
	c.ok(err)
	_, err = c.st.ResponderPendencia(ctxAnaM, nil, refs.Pend{US: u149, Numero: pResp.Numero}, central.Resposta{Texto: "resposta inicial", Por: "ana"})
	c.ok(err)

	// 3) Onda aberta da Bia (projb #20) para testar isolamento de visibilidade.
	coBia, err := c.st.RegistrarCoord(ctxBiaM, central.Registro{Nome: "cb", Pane: "wB:cb", Projeto: "projb"})
	c.ok(err)
	uBiaUS := refs.US{Projeto: "projb", Ref: 20}
	_, err = c.st.CriarOnda(ctxBiaM, coBia, central.NovaOnda{Titulo: "Onda Bia", US: []refs.US{uBiaUS}})
	c.ok(err)
	pBia, err := c.st.AbrirPendencia(ctxBiaM, &coBia, uBiaUS, "duvida", "Pendência secreta da Bia", "wB:p2")
	c.ok(err)

	espia := &fonteEspiaDetalhe{Fonte: c.st}
	c.f.srv.Leitura = espia

	// A) Pendência resolvida em onda encerrada (Ana dev).
	rotaRes := refs.RotaPendencia("orq", 148, pRes.Pendencia.Numero)
	code, htmlRes := c.get(rotaRes)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", rotaRes, code)
	}
	contem(t, htmlRes,
		"Confirmar estratégia de despacho",
		fmt.Sprintf(`href="/onda/%d"`, ondaEnc.ID),
		"Onda encerrada #148",
		"desk-ana",
		"https://agile.basis.com.br/project/orq/us/148",
		"Despacho sincrono",
		mr148,
		"merged",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"Resolvida",
		"confirmado",
		"Histórico de respostas",
		"Ana Silva",
		"seguir com A",
		`id="aba-n-todos">1</span>`,
		`id="aba-n-p-orq">1</span>`,
		`id="aba-n-pendencias">1</span>`,
	)
	naoContem(t, htmlRes, "<script>alert(1)</script>", "<textarea", "selo-dono", "projb", "desk-bia")

	// B) Pendência de validação aberta com spec (Ana dev) + troca de aba da spec.
	rotaVal := refs.RotaPendencia("orq", 149, pVal.Numero)
	code, htmlVal := c.get(rotaVal)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", rotaVal, code)
	}
	contem(t, htmlVal,
		"valid-duas",
		"Texto da spec.",
		"Sua resposta",
		`<form`,
		fmt.Sprintf(`href="/onda/%d"`, ondaAb.ID),
		"Onda aberta #149",
	)
	code, htmlValPlano := c.get(rotaVal + "?aba=plano.md")
	if code != http.StatusOK {
		t.Fatalf("GET %s?aba=plano.md = %d", rotaVal, code)
	}
	contem(t, htmlValPlano, "Passos do plano.")

	// C) Pendência respondida (Ana dev): formulário de troca de resposta.
	rotaResp := refs.RotaPendencia("orq", 149, pResp.Numero)
	code, htmlResp := c.get(rotaResp)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", rotaResp, code)
	}
	contem(t, htmlResp, "Trocar a resposta", "resposta inicial", "<textarea")

	// D) Permissão: Ana não vê pendência da Bia (404).
	rotaBia := refs.RotaPendencia("projb", 20, pBia.Numero)
	code, _ = c.get(rotaBia)
	if code != http.StatusNotFound {
		t.Fatalf("Ana GET %s = %d, quer 404", rotaBia, code)
	}

	// E) Gerente vê pendência da Ana e da Bia, com selo de dono e abas globais.
	c.f.cookie = sessaoGerente(c, "gil")
	code, htmlGil := c.get(rotaBia)
	if code != http.StatusOK {
		t.Fatalf("Gerente GET %s = %d", rotaBia, code)
	}
	contem(t, htmlGil,
		"Pendência secreta da Bia",
		"Onda Bia",
		"selo-dono",
		"Bia Lima",
		"desk-bia",
		`id="aba-n-todos">2</span>`,
		`id="aba-n-p-orq">1</span>`,
		`id="aba-n-p-projb">1</span>`,
	)

	// F) Degradação graciosa: erro em ResumoCabecalhoWeb não derruba o detalhe.
	espia.falharResumo = true
	code, htmlDeg := c.get(rotaRes)
	if code != http.StatusOK {
		t.Fatalf("GET %s degradado = %d, quer 200", rotaRes, code)
	}
	contem(t, htmlDeg, "Confirmar estratégia de despacho", `<a href="/">Todos</a>`, `<a href="/pendencias" aria-current="page">Pendências</a>`)
	naoContem(t, htmlDeg, `id="aba-n-todos"`)
	espia.falharResumo = false

	// G) Erro em DetalhePendenciaWeb devolve 500 sem expor mensagem interna.
	espia.falharDetalhe = true
	code, htmlErro := c.get(rotaRes)
	if code != http.StatusInternalServerError {
		t.Fatalf("GET %s com falha = %d, quer 500", rotaRes, code)
	}
	naoContem(t, htmlErro, "erro interno simulado detalhe")
	espia.falharDetalhe = false

	// H) Regressão estrutural: ZERO chamadas aos métodos legados pesados.
	if espia.snapChamadas != 0 || espia.snapWebChamadas != 0 || espia.verOndaChamadas != 0 || espia.lerUSChamadas != 0 ||
		espia.verPendChamadas != 0 || espia.histRespChamadas != 0 || espia.lerSpecChamadas != 0 {
		t.Errorf("métodos legados foram chamados no detalhe: snap=%d snapWeb=%d verOnda=%d lerUS=%d verPend=%d histResp=%d lerSpec=%d",
			espia.snapChamadas, espia.snapWebChamadas, espia.verOndaChamadas, espia.lerUSChamadas,
			espia.verPendChamadas, espia.histRespChamadas, espia.lerSpecChamadas)
	}
	if espia.detalheWebChamadas == 0 || espia.resumoChamadas == 0 {
		t.Errorf("esperava chamadas aos métodos dedicados: detalheWeb=%d resumo=%d", espia.detalheWebChamadas, espia.resumoChamadas)
	}
}

type perfilMassaDetalhe struct {
	coords     int
	ondasPorCo int
	usPorOnda  int
	resolvidas int
}

type alvosMassaDetalhe struct {
	ctxAna       context.Context
	rota148      string
	rota147      string
	rotaVal149   string
	ondaEnc148ID int64
	ondaEnc147ID int64
}

func popularMassaDetalhe(tb testing.TB, st *central.Store, baseCtx context.Context, p perfilMassaDetalhe) alvosMassaDetalhe {
	tb.Helper()
	ok := func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatal(err)
		}
	}
	agora := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	uAna, err := st.GarantirUsuario(baseCtx, "ana", "Ana Silva")
	ok(err)
	uGil, err := st.GarantirUsuario(baseCtx, "gil", "Gil Gerente")
	ok(err)
	_ = uGil
	ctxAna := central.ComUsuario(baseCtx, uAna)
	ctxAnaM := central.ComMaquina(ctxAna, central.MaquinaLocal{Chave: "k-ana-perf", Hostname: "desk-ana"})
	_, err = st.PulsarMaquina(ctxAnaM)
	ok(err)

	// Massa de fundo: múltiplos coordenadores, ondas abertas, US, MRs e pendências resolvidas.
	var coBase central.Coordenador
	refSeq := 1000
	for cIdx := 0; cIdx < p.coords; cIdx++ {
		proj := fmt.Sprintf("proj%d", cIdx%4)
		co, err := st.RegistrarCoord(ctxAnaM, central.Registro{
			Nome:    fmt.Sprintf("co-%02d", cIdx),
			Pane:    fmt.Sprintf("wA:p%02d", cIdx),
			Projeto: proj,
		})
		ok(err)
		if cIdx == 0 {
			coBase = co
		}
		for oIdx := 0; oIdx < p.ondasPorCo; oIdx++ {
			var uss []refs.US
			for uIdx := 0; uIdx < p.usPorOnda; uIdx++ {
				refSeq++
				uss = append(uss, refs.US{Projeto: proj, Ref: refSeq})
			}
			_, err := st.CriarOnda(ctxAnaM, co, central.NovaOnda{
				Titulo: fmt.Sprintf("Onda fundo c%d-o%d", cIdx, oIdx),
				US:     uss,
			})
			ok(err)
			mrURL := fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", proj, refSeq)
			_, _, err = st.AdicionarMR(ctxAnaM, &co, uss[0], mrURL)
			ok(err)
			if oIdx == 0 {
				_, err = st.AbrirPendencia(ctxAnaM, &co, uss[0], "duvida", "Pendência aberta de fundo", fmt.Sprintf("wA:p%02d", cIdx))
				ok(err)
			}
		}
	}

	// Cenário 1: /p/orq/148/1 — pendência resolvida em onda encerrada (com várias US na mesma onda).
	coOrq, err := st.RegistrarCoord(ctxAnaM, central.Registro{Nome: "co-orq", Pane: "wA:porq", Projeto: "orq"})
	ok(err)
	u148 := refs.US{Projeto: "orq", Ref: 148}
	onda148, err := st.CriarOnda(ctxAnaM, coOrq, central.NovaOnda{
		Titulo: "Onda #148 encerrada",
		US:     []refs.US{u148, {Projeto: "orq", Ref: 1481}, {Projeto: "orq", Ref: 1482}, {Projeto: "orq", Ref: 1483}},
	})
	ok(err)
	mr148 := "https://github.com/BasisTI/orq/pull/1480"
	_, _, err = st.AdicionarMR(ctxAnaM, &coOrq, u148, mr148)
	ok(err)
	ok(st.GravarCache(ctxAnaM, central.FonteTaiga, u148.Chave(), central.ValorTaiga{
		Titulo: "Orquestração síncrona de despacho",
		Status: "Done",
		URL:    "https://agile.basis.com.br/project/orq/us/148",
	}, nil))
	ok(st.GravarMR(ctxAnaM, mr148, central.ValorMR{Estado: "merged"}, nil))
	p148, err := st.RegistrarPendencia(ctxAnaM, central.NovaPendencia{
		US:      u148,
		Tipo:    "decisao",
		Titulo:  "Decisão arquitetural da #148",
		Autor:   "worker-148",
		Detalhe: "## Contexto\nDescrição detalhada em Markdown.\n\n- Item 1\n- Item 2\n",
		Slug:    "dec-148",
		Hash:    "h148",
		Opcoes:  []central.Opcao{{ID: 1, Titulo: "Sim", Recomendada: true}, {ID: 2, Titulo: "Não"}},
	})
	ok(err)
	op1 := 1
	_, err = st.ResponderPendencia(ctxAnaM, nil, refs.Pend{US: u148, Numero: p148.Pendencia.Numero}, central.Resposta{Opcao: &op1, Texto: "aprovado", Por: "ana"})
	ok(err)
	_, err = st.ResolverPendencia(ctxAnaM, &coOrq, refs.Pend{US: u148, Numero: p148.Pendencia.Numero}, "aplicado")
	ok(err)
	_, err = st.EncerrarOnda(ctxAnaM, coOrq.Nome, onda148.ID)
	ok(err)

	// Cenário 2: /p/orq/147/7 — 7ª pendência resolvida em onda encerrada, com múltiplas respostas no histórico.
	u147 := refs.US{Projeto: "orq", Ref: 147}
	onda147, err := st.CriarOnda(ctxAnaM, coOrq, central.NovaOnda{
		Titulo: "Onda #147 encerrada",
		US:     []refs.US{u147, {Projeto: "orq", Ref: 1471}, {Projeto: "orq", Ref: 1472}},
	})
	ok(err)
	mr147 := "https://github.com/BasisTI/orq/pull/1470"
	_, _, err = st.AdicionarMR(ctxAnaM, &coOrq, u147, mr147)
	ok(err)
	ok(st.GravarCache(ctxAnaM, central.FonteTaiga, u147.Chave(), central.ValorTaiga{
		Titulo: "Integração de despacho",
		Status: "Done",
		URL:    "https://agile.basis.com.br/project/orq/us/147",
	}, nil))
	var num147 int
	for i := 1; i <= 7; i++ {
		st.Now = func() time.Time { return agora.Add(time.Duration(i) * time.Second) }
		pTmp, err := st.AbrirPendencia(ctxAnaM, &coOrq, u147, "autorizacao", fmt.Sprintf("Autorização #%d da 147", i), "wA:p147")
		ok(err)
		if i == 7 {
			for rIdx := 1; rIdx <= 5; rIdx++ {
				_, err = st.ResponderPendencia(ctxAnaM, nil, refs.Pend{US: u147, Numero: pTmp.Numero}, central.Resposta{Texto: fmt.Sprintf("revisão resposta %d", rIdx), Por: "ana"})
				ok(err)
			}
			num147 = pTmp.Numero
		}
		_, err = st.ResolverPendencia(ctxAnaM, &coOrq, refs.Pend{US: u147, Numero: pTmp.Numero}, "resolvida")
		ok(err)
	}
	_, err = st.EncerrarOnda(ctxAnaM, coOrq.Nome, onda147.ID)
	ok(err)

	// Cenário 3: /p/orq/149/1 — pendência aberta de validação em onda aberta com spec em cache.
	u149 := refs.US{Projeto: "orq", Ref: 149}
	_, err = st.CriarOnda(ctxAnaM, coOrq, central.NovaOnda{Titulo: "Onda #149 aberta", US: []refs.US{u149}})
	ok(err)
	specMR := "https://github.com/BasisTI/orq/pull/1490"
	specPath := "docs/specs/ep/tg-149"
	_, err = st.RegistrarSpec(ctxAnaM, &coOrq, u149, specPath, specMR, false)
	ok(err)
	sha149 := "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	ok(st.GravarVersaoSpec(ctxAnaM, u149, specPath, specMR, sha149, true, []central.ArquivoSpec{
		{Caminho: specPath + "/spec.md", Papel: central.PapelPasta, Ordem: 1, Conteudo: "# Spec 149\n\nConteúdo completo da spec para validação."},
		{Caminho: specPath + "/plano.md", Papel: central.PapelPasta, Ordem: 2, Conteudo: "# Plano 149\n\nEtapas da implementação."},
	}))
	ok(st.MarcarLeituraSpec(ctxAnaM, u149, sha149))
	pVal, err := st.AbrirValidacao(ctxAnaM, &coOrq, u149, sha149, "wA:p149")
	ok(err)

	// Pendências resolvidas adicionais para volume de histórico realista.
	uHist := refs.US{Projeto: "proj0", Ref: 1001}
	for i := 1; i <= p.resolvidas; i++ {
		st.Now = func() time.Time { return agora.Add(time.Duration(100+i) * time.Second) }
		pt, err := st.AbrirPendencia(ctxAnaM, &coBase, uHist, "duvida", fmt.Sprintf("Histórico volume %03d", i), "")
		ok(err)
		_, err = st.ResolverPendencia(ctxAnaM, &coBase, refs.Pend{US: uHist, Numero: pt.Numero}, "ok")
		ok(err)
	}
	st.Now = func() time.Time { return agora.Add(time.Duration(200+p.resolvidas) * time.Second) }
	_, err = st.PulsarMaquina(ctxAnaM)
	ok(err)

	return alvosMassaDetalhe{
		ctxAna:       ctxAna,
		rota148:      refs.RotaPendencia("orq", 148, p148.Pendencia.Numero),
		rota147:      refs.RotaPendencia("orq", 147, num147),
		rotaVal149:   refs.RotaPendencia("orq", 149, pVal.Numero),
		ondaEnc148ID: onda148.ID,
		ondaEnc147ID: onda147.ID,
	}
}

type fonteCronDetalhe struct {
	Fonte
	mu         sync.Mutex
	dConsultas time.Duration
}

func (f *fonteCronDetalhe) reset() {
	f.mu.Lock()
	f.dConsultas = 0
	f.mu.Unlock()
}

func (f *fonteCronDetalhe) ler() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dConsultas
}

func (f *fonteCronDetalhe) acumular(d time.Duration) {
	f.mu.Lock()
	f.dConsultas += d
	f.mu.Unlock()
}

func (f *fonteCronDetalhe) VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error) {
	t0 := time.Now()
	r, err := f.Fonte.VerPendencia(ctx, coord, p)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error) {
	t0 := time.Now()
	r, err := f.Fonte.HistoricoRespostas(ctx, p)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	t0 := time.Now()
	r, err := f.Fonte.Snapshot(ctx, incluirEncerradas)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) VerOnda(ctx context.Context, id int64) (central.Onda, error) {
	t0 := time.Now()
	r, err := f.Fonte.VerOnda(ctx, id)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) LerUS(ctx context.Context, u refs.US) (central.US, error) {
	t0 := time.Now()
	r, err := f.Fonte.LerUS(ctx, u)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) LerSpecCache(ctx context.Context, u refs.US, sha string) (central.SpecCache, error) {
	t0 := time.Now()
	r, err := f.Fonte.LerSpecCache(ctx, u, sha)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) DetalhePendenciaWeb(ctx context.Context, p refs.Pend) (central.DetalhePendenciaWeb, error) {
	t0 := time.Now()
	r, err := f.Fonte.DetalhePendenciaWeb(ctx, p)
	f.acumular(time.Since(t0))
	return r, err
}

func (f *fonteCronDetalhe) ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error) {
	t0 := time.Now()
	r, err := f.Fonte.ResumoCabecalhoWeb(ctx)
	f.acumular(time.Since(t0))
	return r, err
}

func TestDetalhePendenciaContagemSQLVolumesDistintos(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando contagem SQL em volumes distintos com -short")
	}
	rodar := func(nome string, perf perfilMassaDetalhe) (legSel, novoSel int64) {
		dbURL := pgteste.Novo(t)
		proxy, proxyURL := novoProxyContagemPG(t, dbURL)
		st, err := central.Open(context.Background(), proxyURL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		alvos := popularMassaDetalhe(t, st, context.Background(), perf)

		srv := &Servidor{St: st}
		_ = srv.Handler()

		muxLeg := http.NewServeMux()
		muxLeg.HandleFunc("GET /p/{projeto}/{ref}/{n}", srv.mostrarLegado)
		muxNovo := http.NewServeMux()
		muxNovo.HandleFunc("GET /p/{projeto}/{ref}/{n}", srv.detalhe)

		proxy.reset()
		wLeg := httptest.NewRecorder()
		muxLeg.ServeHTTP(wLeg, httptest.NewRequest("GET", alvos.rota147, nil).WithContext(alvos.ctxAna))
		if wLeg.Code != http.StatusOK {
			t.Fatalf("legado %s = %d", alvos.rota147, wLeg.Code)
		}
		legSel, legCtrl, _ := proxy.leitura()

		proxy.reset()
		wNovo := httptest.NewRecorder()
		muxNovo.ServeHTTP(wNovo, httptest.NewRequest("GET", alvos.rota147, nil).WithContext(alvos.ctxAna))
		if wNovo.Code != http.StatusOK {
			t.Fatalf("novo %s = %d", alvos.rota147, wNovo.Code)
		}
		novoSel, novoCtrl, _ := proxy.leitura()

		t.Logf("[%s] %s | legado: SELECT=%d ctrl=%d | novo: SELECT=%d ctrl=%d",
			nome, alvos.rota147, legSel, legCtrl, novoSel, novoCtrl)
		return legSel, novoSel
	}

	peqLeg, peqNovo := rodar("pequeno(2c/2o/3us/20res)", perfilMassaDetalhe{coords: 2, ondasPorCo: 2, usPorOnda: 3, resolvidas: 20})
	grdLeg, grdNovo := rodar("padrao(8c/3o/5us/200res)", perfilMassaDetalhe{coords: 8, ondasPorCo: 3, usPorOnda: 5, resolvidas: 200})

	if grdLeg <= peqLeg {
		t.Errorf("esperava crescimento de SELECTs no legado com o volume: pequeno=%d padrao=%d", peqLeg, grdLeg)
	}
	if grdNovo != peqNovo {
		t.Errorf("esperava contagem constante de SELECTs no fluxo novo entre volumes: pequeno=%d padrao=%d", peqNovo, grdNovo)
	}
	if grdNovo > 20 {
		t.Errorf("fluxo novo executou %d SELECTs (limite esperado <= 20)", grdNovo)
	}
}

func executarGetDetalheMedido(t *testing.T, client *http.Client, urlAlvo, cookie string, proxy *proxyContagemPG, cron *fonteCronDetalhe, ultSrv, ultRen *time.Duration) medicaoRequisicao {
	t.Helper()
	proxy.reset()
	cron.reset()
	*ultSrv, *ultRen = 0, 0

	var tIni, tPrimeiroByte time.Time
	trace := &httptrace.ClientTrace{
		GotFirstResponseByte: func() {
			tPrimeiroByte = time.Now()
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), "GET", urlAlvo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	tIni = time.Now()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	tFim := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", urlAlvo, resp.StatusCode)
	}
	if tPrimeiroByte.IsZero() {
		tPrimeiroByte = tFim
	}
	sel, ctrl, tot := proxy.leitura()
	return medicaoRequisicao{
		dConsultas: cron.ler(),
		dRender:    *ultRen,
		dServidor:  *ultSrv,
		dTTFB:      tPrimeiroByte.Sub(tIni),
		dTransfer:  tFim.Sub(tPrimeiroByte),
		dTotalHTTP: tFim.Sub(tIni),
		sqlSelect:  sel,
		sqlCtrl:    ctrl,
		sqlTotal:   tot,
		bytes:      len(body),
		html:       string(body),
	}
}

func TestDetalhePendenciaMedicaoAntesEDepois(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando medição de volume com -short")
	}
	dbURL := pgteste.Novo(t)
	stSetup, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	alvos := popularMassaDetalhe(t, stSetup, context.Background(), perfilMassaDetalhe{
		coords:     8,
		ondasPorCo: 3,
		usPorOnda:  5,
		resolvidas: 200,
	})
	_ = stSetup.Close()

	// Servidor ANTES (legado).
	proxyAntes, urlPGAntes := novoProxyContagemPG(t, dbURL)
	stAntes, err := central.Open(context.Background(), urlPGAntes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stAntes.Close() })
	cronAntes := &fonteCronDetalhe{Fonte: stAntes}
	srvAntes := &Servidor{St: stAntes, Leitura: cronAntes}
	cookieAntes := autenticar(t, srvAntes)
	_ = srvAntes.Handler()
	muxAntes := http.NewServeMux()
	muxAntes.HandleFunc("GET /p/{projeto}/{ref}/{n}", srvAntes.mostrarLegado)
	hAntes := srvAntes.comCabecalhos(srvAntes.comUsuario(muxAntes, muxAntes))

	var srvAntesDur, renAntesDur time.Duration
	tsAntes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		rw := &rwCronometrado{ResponseWriter: w}
		hAntes.ServeHTTP(rw, r)
		fim := time.Now()
		srvAntesDur = fim.Sub(t0)
		if !rw.inicioRender.IsZero() {
			renAntesDur = fim.Sub(rw.inicioRender)
		}
	}))
	t.Cleanup(tsAntes.Close)

	// Servidor DEPOIS (otimizado, Handler() real completo).
	proxyDepois, urlPGDepois := novoProxyContagemPG(t, dbURL)
	stDepois, err := central.Open(context.Background(), urlPGDepois)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stDepois.Close() })
	cronDepois := &fonteCronDetalhe{Fonte: stDepois}
	srvDepois := &Servidor{St: stDepois, Leitura: cronDepois}
	cookieDepois := autenticar(t, srvDepois)
	hDepois := srvDepois.Handler()

	var srvDepoisDur, renDepoisDur time.Duration
	tsDepois := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		rw := &rwCronometrado{ResponseWriter: w}
		hDepois.ServeHTTP(rw, r)
		fim := time.Now()
		srvDepoisDur = fim.Sub(t0)
		if !rw.inicioRender.IsZero() {
			renDepoisDur = fim.Sub(rw.inicioRender)
		}
	}))
	t.Cleanup(tsDepois.Close)

	client := &http.Client{Timeout: 30 * time.Second}

	cenarios := []struct {
		nome     string
		caminho  string
		esperado []string
	}{
		{
			nome:     "resolvida_onda_encerrada_148",
			caminho:  alvos.rota148,
			esperado: []string{"Decisão arquitetural da #148", "Onda #148 encerrada", "Resolvida", "Histórico de respostas", "aprovado"},
		},
		{
			nome:     "resolvida_onda_encerrada_147_7",
			caminho:  alvos.rota147,
			esperado: []string{"Autorização #7 da 147", "Onda #147 encerrada", "Resolvida", "revisão resposta 5"},
		},
		{
			nome:     "validacao_aberta_spec_149",
			caminho:  alvos.rotaVal149,
			esperado: []string{"valid-duas", "Conteúdo completo da spec para validação.", "Onda #149 aberta", "Sua resposta"},
		},
	}

	for _, c := range cenarios {
		t.Logf("=== Cenário %s (%s) ===", c.nome, c.caminho)
		for i := 0; i < 6; i++ {
			fase := "rep"
			if i == 0 {
				fase = "1a "
			}
			mA := executarGetDetalheMedido(t, client, tsAntes.URL+c.caminho, cookieAntes, proxyAntes, cronAntes, &srvAntesDur, &renAntesDur)
			t.Logf("[ANTES  %s #%d] consultas=%.2fms render=%.2fms srv=%.2fms ttfb=%.2fms transf=%.2fms total=%.2fms sql_sel=%d sql_ctrl=%d bytes=%d",
				fase, i+1, ms(mA.dConsultas), ms(mA.dRender), ms(mA.dServidor), ms(mA.dTTFB), ms(mA.dTransfer), ms(mA.dTotalHTTP), mA.sqlSelect, mA.sqlCtrl, mA.bytes)

			mD := executarGetDetalheMedido(t, client, tsDepois.URL+c.caminho, cookieDepois, proxyDepois, cronDepois, &srvDepoisDur, &renDepoisDur)
			t.Logf("[DEPOIS %s #%d] consultas=%.2fms render=%.2fms srv=%.2fms ttfb=%.2fms transf=%.2fms total=%.2fms sql_sel=%d sql_ctrl=%d bytes=%d",
				fase, i+1, ms(mD.dConsultas), ms(mD.dRender), ms(mD.dServidor), ms(mD.dTTFB), ms(mD.dTransfer), ms(mD.dTotalHTTP), mD.sqlSelect, mD.sqlCtrl, mD.bytes)

			for _, sub := range c.esperado {
				if !strings.Contains(mD.html, sub) {
					t.Errorf("%s DEPOIS #%d não contém %q", c.nome, i+1, sub)
				}
			}
			if mD.dTotalHTTP > time.Second {
				t.Errorf("%s DEPOIS #%d excedeu 1000 ms: %.2fms", c.nome, i+1, ms(mD.dTotalHTTP))
			}
			if mD.sqlSelect >= mA.sqlSelect {
				t.Errorf("%s #%d esperava menos SELECTs depois (%d) que antes (%d)", c.nome, i+1, mD.sqlSelect, mA.sqlSelect)
			}
		}
	}
}

func TestDetalhePendenciaSessaoIndependenteDaDataDaMaquina(t *testing.T) {
	dbURL := pgteste.Novo(t)
	stSetup, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	alvos := popularMassaDetalhe(t, stSetup, context.Background(), perfilMassaDetalhe{
		coords:     2,
		ondasPorCo: 1,
		usPorOnda:  2,
		resolvidas: 10,
	})
	_ = stSetup.Close()

	// Simula execução em data futura muito após o relógio fixo da massa (2026-12-26T15:06:40Z).
	relogio := time.Date(2027, 6, 15, 12, 0, 0, 0, time.UTC)
	st, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.Now = func() time.Time { return relogio }

	srv := &Servidor{St: st, Agora: func() time.Time { return relogio }}
	cookie := autenticar(t, srv)
	h := srv.Handler()

	pedir := func(caminho string) *httptest.ResponseRecorder {
		rq := httptest.NewRequest("GET", caminho, nil)
		rq.Host = "pend.exemplo"
		rq.Header.Set("Cookie", cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, rq)
		return w
	}

	// 1. Logo após autenticar em data futura: sessão válida (200 OK).
	for _, rota := range []string{alvos.rota148, alvos.rota147} {
		if w := pedir(rota); w.Code != http.StatusOK {
			t.Fatalf("GET %s em %s = %d, quer 200", rota, relogio.Format(time.RFC3339), w.Code)
		}
	}

	// 2. Um segundo antes do vencimento da sessão de autenticar (240h - 1s): ainda válida (200 OK).
	relogio = relogio.Add(240*time.Hour - time.Second)
	if w := pedir(alvos.rota147); w.Code != http.StatusOK {
		t.Fatalf("GET %s antes do vencimento (%s) = %d, quer 200", alvos.rota147, relogio.Format(time.RFC3339), w.Code)
	}

	// 3. No instante exato do vencimento (240h): sessão expirada redireciona para login (303).
	relogio = relogio.Add(time.Second)
	wExp := pedir(alvos.rota147)
	if wExp.Code != http.StatusSeeOther || !strings.HasPrefix(wExp.Header().Get("Location"), urlPublicaTeste+"/auth/entrar") {
		t.Fatalf("GET %s após expiração (%s) = %d Location=%q, quer 303 %s/auth/entrar", alvos.rota147, relogio.Format(time.RFC3339), wExp.Code, wExp.Header().Get("Location"), urlPublicaTeste)
	}
}

func BenchmarkDetalhePendenciaWeb(b *testing.B) {
	dbURL := pgteste.Novo(b)
	st, err := central.Open(context.Background(), dbURL)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	alvos := popularMassaDetalhe(b, st, context.Background(), perfilMassaDetalhe{
		coords:     6,
		ondasPorCo: 2,
		usPorOnda:  4,
		resolvidas: 100,
	})

	srv := &Servidor{St: st}
	_ = srv.Handler()
	muxLeg := http.NewServeMux()
	muxLeg.HandleFunc("GET /p/{projeto}/{ref}/{n}", srv.mostrarLegado)
	muxNovo := http.NewServeMux()
	muxNovo.HandleFunc("GET /p/{projeto}/{ref}/{n}", srv.detalhe)

	b.Run("antes_legado_147", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			muxLeg.ServeHTTP(w, httptest.NewRequest("GET", alvos.rota147, nil).WithContext(alvos.ctxAna))
			if w.Code != http.StatusOK {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
	b.Run("depois_otimizado_147", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			muxNovo.ServeHTTP(w, httptest.NewRequest("GET", alvos.rota147, nil).WithContext(alvos.ctxAna))
			if w.Code != http.StatusOK {
				b.Fatalf("status = %d", w.Code)
			}
		}
	})
}
