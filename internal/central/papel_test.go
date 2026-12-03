package central

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// elenco é o cenário dos papéis: duas ondas, a da ana e a da bia (Desenvolvedoras), e o gil
// (Gerente) com a dele.
type elenco struct {
	s                   *Store
	ana, bia, gil       context.Context
	coAna, coBia, coGil Coordenador
	oAna, oBia, oGil    Onda
}

func pessoa(t *testing.T, s *Store, id, nome string, gerente bool) context.Context {
	t.Helper()
	u, err := s.EntrarUsuario(context.Background(), id, nome)
	if err != nil {
		t.Fatal(err)
	}
	u.Gerente = gerente
	return ComUsuario(context.Background(), u)
}

func montarElenco(t *testing.T) *elenco {
	t.Helper()
	s := novoStore(t)
	e := &elenco{s: s}
	e.ana = pessoa(t, s, "sub-ana", "Ana", false)
	e.bia = pessoa(t, s, "sub-bia", "Bia", false)
	e.gil = pessoa(t, s, "sub-gil", "Gil", true)
	nova := func(ctx context.Context, nome, pane, projeto, ref string) (Coordenador, Onda) {
		t.Helper()
		co, err := s.RegistrarCoord(ctx, Registro{Nome: nome, Pane: pane, Projeto: projeto})
		if err != nil {
			t.Fatal(err)
		}
		o, err := s.CriarOnda(ctx, co, NovaOnda{Titulo: "onda-" + nome, US: []refs.US{us(t, ref)}})
		if err != nil {
			t.Fatal(err)
		}
		return co, o
	}
	e.coAna, e.oAna = nova(e.ana, "ca", "pa", "alfa", "1")
	e.coBia, e.oBia = nova(e.bia, "cb", "pb", "beta", "2")
	e.coGil, e.oGil = nova(e.gil, "cg", "pg", "gama", "3")
	return e
}

func TestOndaTemDono(t *testing.T) {
	e := montarElenco(t)
	if e.oAna.Dono == nil || e.oAna.Dono.ID != "sub-ana" || e.oAna.Dono.Nome != "Ana" {
		t.Fatalf("dono = %+v", e.oAna.Dono)
	}
}

// A matriz da spec da TG-57: cada ação, para a dona, para outra Desenvolvedora e para o Gerente.
func TestMatrizDePapeis(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	a := us(t, "alfa/1")
	p1 := refs.Pend{US: a, Numero: 1}
	p2 := refs.Pend{US: a, Numero: 2}
	const mr = "https://github.com/BasisTI/orq/pull/9"
	const mrSp = "https://github.com/BasisTI/orq/pull/10"

	// O que as ações precisam que já exista, criado pela dona.
	for _, texto := range []string{"primeira", "segunda"} {
		if _, err := s.AbrirPendencia(e.ana, nil, a, "duvida", texto, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RegistrarSpec(e.ana, nil, a, "docs/specs/x", mrSp, false); err != nil {
		t.Fatal(err)
	}
	link, err := s.GerarLink(e.ana, nil, a, "cliente", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.EnviarMensagem(e.ana, e.oAna.ID, "oi", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarPendencia(e.ana, NovaPendencia{US: a, Tipo: "duvida", Titulo: "de arquivo", Autor: "w", Slug: "s1", Arquivo: "/x/s1.md", Hash: "h1"}); err != nil {
		t.Fatal(err)
	}
	arquivo, err := s.AvisosPendentes(e.ana)
	if err != nil || len(arquivo) == 0 {
		t.Fatalf("avisos = %v, %v", arquivo, err)
	}
	aviso := arquivo[0]

	erro := func(_ any, err error) error { return err }
	const (
		ver = iota
		comunicar
		operar
	)
	casos := []struct {
		nome string
		tipo int
		// alheia é o código que a outra Desenvolvedora recebe.
		alheia string
		f      func(context.Context) error
	}{
		{"ver onda", ver, "onda_nao_encontrada", func(c context.Context) error { return erro(s.VerOnda(c, e.oAna.ID)) }},
		{"próxima US", ver, "onda_nao_encontrada", func(c context.Context) error { return erro(s.ProximaUS(c, e.oAna.ID)) }},
		{"ver US", ver, "nao_encontrado", func(c context.Context) error { return erro(s.LerUS(c, a)) }},
		{"ver pendência", ver, "nao_encontrado", func(c context.Context) error { return erro(s.VerPendencia(c, nil, p1)) }},
		{"histórico", ver, "nao_encontrado", func(c context.Context) error { return erro(s.HistoricoRespostas(c, p1)) }},
		{"ver spec", ver, "nao_encontrado", func(c context.Context) error { return erro(s.LerSpec(c, nil, a)) }},
		{"ver conteúdo da spec", ver, "nao_encontrado", func(c context.Context) error { return erro(s.LerSpecCache(c, a, "")) }},
		{"listar links", ver, "nao_encontrado", func(c context.Context) error { return erro(s.ListarLinks(c, nil, a)) }},
		{"ver mensagem", ver, "nao_encontrado", func(c context.Context) error { return erro(s.VerMensagem(c, msg.ID)) }},
		{"diário da US", ver, "nao_encontrado", func(c context.Context) error { return erro(s.Diario(c, nil, FiltroDiario{US: &a})) }},

		{"responder pendência", comunicar, "nao_encontrado", func(c context.Context) error {
			return erro(s.ResponderPendencia(c, nil, p1, Resposta{Texto: "sim", Por: "web"}))
		}},
		{"enviar mensagem", comunicar, "onda_nao_encontrada", func(c context.Context) error { return erro(s.EnviarMensagem(c, e.oAna.ID, "olá", "web")) }},

		// Os casos de operação que mudam o cenário vêm numa ordem em que a dona consegue todos.
		{"status da US", operar, "nao_encontrado", func(c context.Context) error {
			_, _, err := s.AtualizarStatus(c, nil, a, MudancaStatus{Status: "exec"})
			return err
		}},
		{"espera da US", operar, "nao_encontrado", func(c context.Context) error {
			m := "aguardando"
			_, _, err := s.DefinirEspera(c, nil, a, &m)
			return err
		}},
		{"adicionar US", operar, "onda_nao_encontrada", func(c context.Context) error {
			return erro(s.AdicionarUS(c, nil, e.oAna.ID, NovaAdicao{US: []refs.US{us(t, "alfa/11")}}))
		}},
		{"criar onda no coordenador alheio", operar, "coordenador_de_outro_usuario", func(c context.Context) error {
			return erro(s.CriarOnda(c, e.coAna, NovaOnda{Titulo: "intrusa", US: []refs.US{us(t, "alfa/12")}}))
		}},
		{"registrar o coordenador alheio", operar, "coordenador_de_outro_usuario", func(c context.Context) error {
			return erro(s.RegistrarCoord(c, Registro{Nome: "ca", Pane: "pa"}))
		}},
		{"abrir pendência", operar, "nao_encontrado", func(c context.Context) error { return erro(s.AbrirPendencia(c, nil, a, "duvida", "mais", "")) }},
		{"resolver pendência", operar, "nao_encontrado", func(c context.Context) error { return erro(s.ResolverPendencia(c, nil, p2, "ok")) }},
		{"registrar pendência de arquivo", operar, "nao_encontrado", func(c context.Context) error {
			return erro(s.RegistrarPendencia(c, NovaPendencia{US: a, Tipo: "duvida", Titulo: "outra", Autor: "w", Slug: "s2", Arquivo: "/x/s2.md", Hash: "h"}))
		}},
		{"conferir arquivo", operar, "nao_encontrado", func(c context.Context) error { return erro(s.ConferirArquivoPendencia(c, a, "s1", "/x/s1.md", "h2")) }},
		{"marcar aviso", operar, "nao_encontrado", func(c context.Context) error { return s.MarcarAvisada(c, aviso) }},
		{"falha de aviso", operar, "nao_encontrado", func(c context.Context) error { return s.RegistrarFalhaAviso(c, aviso, "x") }},
		{"adicionar MR", operar, "nao_encontrado", func(c context.Context) error {
			_, _, err := s.AdicionarMR(c, nil, a, mr)
			return err
		}},
		{"pré-condição", operar, "nao_encontrado", func(c context.Context) error { return erro(s.DefinirPrecondicaoMR(c, nil, a, mr, "depois")) }},
		{"remover MR", operar, "nao_encontrado", func(c context.Context) error { return erro(s.RemoverMR(c, nil, a, mr)) }},
		{"abrir validação", operar, "nao_encontrado", func(c context.Context) error { return erro(s.AbrirValidacao(c, nil, a, "abc123", "")) }},
		{"gravar conferência", operar, "nao_encontrado", func(c context.Context) error { return s.GravarConferenciaSpec(c, a, &ConferenciaSpec{}, nil) }},
		{"gravar conteúdo da spec", operar, "nao_encontrado", func(c context.Context) error {
			return s.GravarVersaoSpec(c, a, "docs/specs/x", mrSp, "abc123", true, nil)
		}},
		{"marcar leitura", operar, "nao_encontrado", func(c context.Context) error { return s.MarcarLeituraSpec(c, a, "") }},
		{"erro de leitura", operar, "nao_encontrado", func(c context.Context) error { return s.GravarErroLeituraSpec(c, a, Erro{Codigo: "x"}) }},
		{"gerar link", operar, "nao_encontrado", func(c context.Context) error { return erro(s.GerarLink(c, nil, a, "outro", time.Hour)) }},
		{"revogar link", operar, "nao_encontrado", func(c context.Context) error { return erro(s.RevogarLink(c, nil, a, link.ID)) }},
		{"registrar spec", operar, "nao_encontrado", func(c context.Context) error { return erro(s.RegistrarSpec(c, nil, a, "docs/specs/y", mrSp, true)) }},
		{"responder mensagem", operar, "nao_encontrado", func(c context.Context) error { return erro(s.ResponderMensagem(c, nil, msg.ID, "feito")) }},
		{"marcar mensagem avisada", operar, "nao_encontrado", func(c context.Context) error { return s.MarcarMensagemAvisada(c, msg.ID) }},
		{"falha no aviso da mensagem", operar, "nao_encontrado", func(c context.Context) error { return s.RegistrarFalhaAvisoMensagem(c, msg.ID, "x") }},
		{"localizar US para operar na máquina", operar, "nao_encontrado", func(c context.Context) error {
			_, _, err := s.LocalizarUS(c, nil, a)
			return err
		}},
		{"registrar externos", operar, "nao_encontrado", func(c context.Context) error {
			return s.RegistrarExternos(c, nil, a, []EventoExterno{{Tipo: "recursos.gravar"}})
		}},
		{"registrar externos da onda", operar, "onda_nao_encontrada", func(c context.Context) error {
			return s.RegistrarExternosOnda(c, e.oAna.ID, []EventoExterno{{Tipo: "limpar.onda"}})
		}},
		{"conferir operação na onda", operar, "onda_nao_encontrada", func(c context.Context) error { return s.ConferirOperacao(c, e.oAna.ID) }},
		{"encerrar se pronta", operar, "onda_nao_encontrada", func(c context.Context) error { return erro(s.EncerrarOndaSePronta(c, "", e.oAna.ID)) }},
		{"encerrar onda", operar, "onda_nao_encontrada", func(c context.Context) error { return erro(s.EncerrarOnda(c, "", e.oAna.ID)) }},
	}
	antes := len(eventos(t, s))
	// Primeiro quem não pode: nada do que é recusado escreve.
	for _, c := range casos {
		if got := codigo(c.f(e.bia)); got != c.alheia {
			t.Errorf("%s, Desenvolvedora em onda alheia: %q, queria %q", c.nome, got, c.alheia)
		}
		if c.tipo == operar {
			quer := "somente_comunicacao"
			// Registrar o nome não está na matriz: é conflito de cadastro para qualquer um.
			if c.nome == "registrar o coordenador alheio" {
				quer = c.alheia
			}
			if got := codigo(c.f(e.gil)); got != quer {
				t.Errorf("%s, Gerente em onda alheia: %q, queria %q", c.nome, got, quer)
			}
		}
	}
	if n := len(eventos(t, s)); n != antes {
		t.Fatalf("ação recusada escreveu no diário: %d → %d", antes, n)
	}
	// O Gerente vê e se comunica.
	for _, c := range casos {
		if c.tipo != operar {
			if err := c.f(e.gil); err != nil {
				t.Errorf("%s, Gerente em onda alheia: %v", c.nome, err)
			}
		}
	}
	// A dona faz tudo.
	for _, c := range casos {
		if err := c.f(e.ana); err != nil {
			t.Errorf("%s, dona: %v", c.nome, err)
		}
	}
}

// O Gerente opera as próprias ondas como um Desenvolvedor.
func TestGerenteOperaAPropriaOnda(t *testing.T) {
	e := montarElenco(t)
	g := us(t, "gama/3")
	if _, _, err := e.s.AtualizarStatus(e.gil, nil, g, MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.AdicionarUS(e.gil, nil, e.oGil.ID, NovaAdicao{US: []refs.US{us(t, "gama/30")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.EncerrarOnda(e.gil, "", e.oGil.ID); err != nil {
		t.Fatal(err)
	}
}

// A onda alheia responde ao Desenvolvedor igual à que não existe.
func TestOndaAlheiaIgualAInexistente(t *testing.T) {
	e := montarElenco(t)
	_, alheia := e.s.VerOnda(e.bia, e.oAna.ID)
	_, nada := e.s.VerOnda(e.bia, 999)
	if codigo(alheia) != "onda_nao_encontrada" || codigo(nada) != "onda_nao_encontrada" {
		t.Fatalf("alheia %v, inexistente %v", alheia, nada)
	}
	if a, n := alheia.Error(), nada.Error(); strings.Replace(n, "999", "1", -1) != a {
		t.Fatalf("mensagens diferentes: %q e %q", a, n)
	}
	// Uma US numa onda aberta alheia não entra na onda de outro, e o erro só diz que ela está
	// indisponível: nem o código nem o texto contam que há uma onda.
	_, criar := e.s.CriarOnda(e.bia, e.coBia, NovaOnda{Titulo: "x", US: []refs.US{us(t, "alfa/1")}})
	_, somar := e.s.AdicionarUS(e.bia, nil, e.oBia.ID, NovaAdicao{US: []refs.US{us(t, "alfa/1")}})
	for _, err := range []error{criar, somar} {
		if codigo(err) != "us_indisponivel" {
			t.Fatalf("erro = %v", err)
		}
		x := output.AsError(err)
		for _, proibido := range []string{"outra pessoa", "outra onda", "aberta", "onda 1", "dono"} {
			if strings.Contains(x.Cause+" "+x.Recovery, proibido) {
				t.Errorf("o erro revela %q: %s (%s)", proibido, x.Cause, x.Recovery)
			}
		}
	}
	// Quem vê a onda continua sabendo onde a US está.
	if _, err := e.s.CriarOnda(e.gil, e.coGil, NovaOnda{Titulo: "x", US: []refs.US{us(t, "alfa/1")}}); codigo(err) != "us_em_outra_onda" {
		t.Fatalf("gerente: %v", err)
	}
	// Referência sem projeto não revela as chaves alheias.
	if _, err := e.s.AdicionarUS(e.bia, nil, e.oBia.ID, NovaAdicao{US: []refs.US{us(t, "beta/1")}}); err != nil {
		t.Fatal(err)
	}
	u, err := e.s.LerUS(e.bia, us(t, "beta/1"))
	if err != nil || u.Chave != "beta/1" {
		t.Fatalf("%+v %v", u, err)
	}
	if _, _, err := e.s.AtualizarStatus(e.bia, nil, refs.US{Ref: 1}, MudancaStatus{Status: "plan"}); err != nil {
		t.Fatalf("TG-1 sem projeto deveria ser a da bia: %v", err)
	}
}

// A US de uma onda encerrada pode ser retomada por outra pessoa e passa a seguir o novo dono.
func TestUSDeOndaEncerradaSegueONovoDono(t *testing.T) {
	e := montarElenco(t)
	if _, err := e.s.EncerrarOnda(e.ana, "", e.oAna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.AdicionarUS(e.bia, nil, e.oBia.ID, NovaAdicao{US: []refs.US{us(t, "alfa/1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.LerUS(e.ana, us(t, "alfa/1")); codigo(err) != "nao_encontrado" {
		t.Fatalf("a antiga dona ainda vê: %v", err)
	}
	if _, err := e.s.LerUS(e.bia, us(t, "alfa/1")); err != nil {
		t.Fatal(err)
	}
}

func donos(os []Onda) string {
	var d []string
	for _, o := range os {
		d = append(d, o.Titulo)
	}
	sort.Strings(d)
	return strings.Join(d, ",")
}

func ondasDo(s Snapshot) []Onda {
	var os []Onda
	for _, c := range s.Coordenadores {
		os = append(os, c.Ondas...)
	}
	return os
}

func TestListagensPorPapel(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	for i, ref := range []string{"alfa/1", "beta/2", "gama/3"} {
		ctx := []context.Context{e.ana, e.bia, e.gil}[i]
		if _, err := s.RegistrarPendencia(ctx, NovaPendencia{US: us(t, ref), Tipo: "duvida", Titulo: "p-" + ref, Autor: "w", Slug: "s", Arquivo: "/x/s.md", Hash: "h"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EnviarMensagem(ctx, []int64{e.oAna.ID, e.oBia.ID, e.oGil.ID}[i], "m-"+ref, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RegistrarSpec(ctx, nil, us(t, ref), "docs/specs/x", "https://github.com/BasisTI/orq/pull/"+[]string{"11", "12", "13"}[i], false); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		nome   string
		ctx    context.Context
		quer   string // ondas vistas
		pend   int
		coords int
		// proprio é o que o daemon de quem pede age.
		proprio string
	}{
		{"Desenvolvedora", e.ana, "onda-ca", 1, 1, "onda-ca"},
		{"Gerente", e.gil, "onda-ca,onda-cb,onda-cg", 3, 3, "onda-cg"},
	} {
		snap, err := s.Snapshot(c.ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := donos(ondasDo(snap)); got != c.quer {
			t.Errorf("%s: snapshot = %s", c.nome, got)
		}
		if len(snap.PendenciasAbertas) != c.pend || len(snap.Coordenadores) != c.coords || len(snap.Projetos) != c.coords {
			t.Errorf("%s: pendências %d, coordenadores %d, projetos %d", c.nome, len(snap.PendenciasAbertas), len(snap.Coordenadores), len(snap.Projetos))
		}
		proprio, err := s.SnapshotProprio(c.ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := donos(ondasDo(proprio)); got != c.proprio || len(proprio.PendenciasAbertas) != 1 || len(proprio.Coordenadores) != 1 {
			t.Errorf("%s: snapshot próprio = %s, %d pendências, %d coordenadores", c.nome, got, len(proprio.PendenciasAbertas), len(proprio.Coordenadores))
		}
		os, err := s.ListarOndas(c.ctx, FiltroOndas{})
		if err != nil || donos(os) != c.quer {
			t.Errorf("%s: onda list = %s, %v", c.nome, donos(os), err)
		}
		ps, err := s.ListarPendencias(c.ctx, FiltroPendencias{Abertas: true})
		n, errN := s.ContarPendencias(c.ctx, FiltroPendencias{Abertas: true})
		if err != nil || errN != nil || len(ps) != c.pend || n != c.pend {
			t.Errorf("%s: pend list %d, contagem %d, %v %v", c.nome, len(ps), n, err, errN)
		}
		ms, err := s.ListarMensagens(c.ctx, FiltroMensagens{})
		if err != nil || len(ms) != c.pend {
			t.Errorf("%s: msg list %d, %v", c.nome, len(ms), err)
		}
		cs, err := s.ListarCoords(c.ctx)
		if err != nil || len(cs) != c.coords {
			t.Errorf("%s: coords %d, %v", c.nome, len(cs), err)
		}
		es, err := s.Diario(c.ctx, nil, FiltroDiario{})
		total, errN := s.ContarDiario(c.ctx, nil, FiltroDiario{})
		if err != nil || errN != nil || total != len(es) || len(es) == 0 {
			t.Fatalf("%s: diário %d/%d, %v %v", c.nome, len(es), total, err, errN)
		}
		viuAlheio := false
		for _, ev := range es {
			viuAlheio = viuAlheio || (ev.OndaID != nil && *ev.OndaID == e.oBia.ID) || strings.Contains(string(ev.Detalhe), "sub-bia")
		}
		if viuAlheio != (c.pend == 3) {
			t.Errorf("%s: diário com a bia = %v", c.nome, viuAlheio)
		}
		// O que o daemon age é só o próprio, também para o Gerente.
		av, err := s.AvisosPendentes(c.ctx)
		if err != nil || len(av) != 1 {
			t.Errorf("%s: avisos %d, %v", c.nome, len(av), err)
		}
		mav, err := s.MensagensParaAvisar(c.ctx)
		if err != nil || len(mav) != 1 {
			t.Errorf("%s: mensagens a avisar %d, %v", c.nome, len(mav), err)
		}
		pe, err := s.PanesEsperados(c.ctx)
		if err != nil || len(pe) != 1 {
			t.Errorf("%s: panes %d, %v", c.nome, len(pe), err)
		}
		imp, err := s.PendenciasImportadas(c.ctx)
		if err != nil || len(imp) != 1 {
			t.Errorf("%s: importadas %d, %v", c.nome, len(imp), err)
		}
		sl, err := s.SpecsParaLer(c.ctx)
		if err != nil || len(sl) != 1 {
			t.Errorf("%s: specs a ler %d, %v", c.nome, len(sl), err)
		}
	}
	if p, err := s.PaneEsperadoDe(e.gil, "ca"); err != nil || p != nil {
		t.Errorf("pane alheio ao Gerente: %+v %v", p, err)
	}
	if sp, err := s.SpecDaUS(e.bia, us(t, "alfa/1")); err != nil || sp != nil {
		t.Errorf("spec alheia: %+v %v", sp, err)
	}
	if _, err := s.ResolverCoord(e.bia, Resolucao{EnvPane: "pa"}); codigo(err) != "coord_nao_resolvido" {
		t.Errorf("pane alheio: %v", err)
	}
	// Coordenador sem onda aparece a quem o registrou.
	if _, err := s.RegistrarCoord(e.bia, Registro{Nome: "novo"}); err != nil {
		t.Fatal(err)
	}
	for nome, quer := range map[string]int{"ana": 1, "bia": 2} {
		ctx := map[string]context.Context{"ana": e.ana, "bia": e.bia}[nome]
		if cs, err := s.ListarCoords(ctx); err != nil || len(cs) != quer {
			t.Errorf("%s: %d coordenadores, queria %d (%v)", nome, len(cs), quer, err)
		}
	}
	// Filtro por usuário.
	ps, err := s.ListarPendencias(e.gil, FiltroPendencias{Abertas: true, Usuario: "sub-bia"})
	if err != nil || len(ps) != 1 || ps[0].US != "beta/2" {
		t.Errorf("filtro por usuário: %+v %v", ps, err)
	}
	if ps, err := s.ListarPendencias(e.ana, FiltroPendencias{Abertas: true, Usuario: "sub-bia"}); err != nil || len(ps) != 0 {
		t.Errorf("filtro não amplia o que a Desenvolvedora vê: %+v %v", ps, err)
	}
}

// O cache de uma MR é da onda: o Desenvolvedor não lê nem muda o das alheias.
func TestCacheDasOndasAlheias(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	const mr = "https://github.com/BasisTI/orq/pull/20"
	const solta = "https://github.com/BasisTI/orq/pull/99"
	if _, _, err := s.AdicionarMR(e.ana, nil, us(t, "alfa/1"), mr); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(e.ana, mr, ValorMR{Estado: "draft"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(e.ana, FonteTaiga, "alfa/1", ValorTaiga{Titulo: "segredo"}, nil); err != nil {
		t.Fatal(err)
	}
	antes := len(eventos(t, s))
	// A gravação recusada diz que foi: 403 ao Gerente, 404 à outra Desenvolvedora.
	gravacoes := map[string]func(context.Context, string, string) error{
		"GravarMR": func(c context.Context, url, _ string) error {
			return s.GravarMR(c, url, ValorMR{Estado: "mesclada"}, nil)
		},
		"GravarMR com erro": func(c context.Context, url, _ string) error {
			return s.GravarMR(c, url, ValorMR{}, &Erro{Codigo: "falso"})
		},
		"GravarCache MR": func(c context.Context, url, _ string) error {
			return s.GravarCache(c, FonteMR, url, ValorMR{Estado: "mesclada"}, nil)
		},
		"GravarCache Taiga": func(c context.Context, _, chave string) error {
			return s.GravarCache(c, FonteTaiga, chave, ValorTaiga{Titulo: "falso"}, nil)
		},
		"GravarCache Taiga com erro": func(c context.Context, _, chave string) error {
			return s.GravarCache(c, FonteTaiga, chave, nil, &Erro{Codigo: "falso"})
		},
	}
	for nome, grava := range gravacoes {
		if got := codigo(grava(e.gil, mr, "alfa/1")); got != CodigoSomenteComunicacao {
			t.Errorf("%s, Gerente: %q", nome, got)
		}
		// Para a Desenvolvedora, a alheia responde como a que não está em onda nenhuma.
		for _, alvo := range [][2]string{{mr, "alfa/1"}, {solta, "alfa/99"}} {
			if got := codigo(grava(e.bia, alvo[0], alvo[1])); got != "nao_encontrado" {
				t.Errorf("%s, Desenvolvedora em %s: %q", nome, alvo[1], got)
			}
		}
	}
	if n := len(eventos(t, s)); n != antes {
		t.Fatalf("gravação recusada escreveu no diário: %d → %d", antes, n)
	}
	u, err := s.LerUS(e.ana, us(t, "alfa/1"))
	if err != nil || u.MRs[0].Estado == nil || *u.MRs[0].Estado != "draft" {
		t.Fatalf("outra pessoa mudou o estado da MR: %+v %v", u.MRs, err)
	}
	tg, err := s.LerCache(e.ana, FonteTaiga)
	if err != nil || !strings.Contains(string(tg["alfa/1"].Valor), "segredo") || tg["alfa/1"].Erro != nil {
		t.Fatalf("cache do Taiga alheio sobrescrito: %+v %v", tg["alfa/1"], err)
	}
	mrs, err := s.LerCache(e.ana, FonteMR)
	if err != nil || !strings.Contains(string(mrs[mr].Valor), "draft") || mrs[mr].Erro != nil {
		t.Fatalf("cache da MR alheia sobrescrito: %+v %v", mrs[mr], err)
	}
	for _, f := range []string{FonteMR, FonteTaiga} {
		if c, err := s.LerCache(e.bia, f); err != nil || len(c) != 0 {
			t.Errorf("cache %s alheio: %v %v", f, c, err)
		}
		if c, err := s.LerCache(e.ana, f); err != nil || len(c) != 1 {
			t.Errorf("cache %s da dona: %v %v", f, c, err)
		}
	}
}

// A resposta do Gerente fica com o nome dele, mesmo pelo chat, e o aviso é do dono da onda.
func TestRespostaDoGerenteEmOndaAlheia(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	a := us(t, "alfa/1")
	if _, err := s.AbrirPendencia(e.ana, nil, a, "duvida", "qual?", ""); err != nil {
		t.Fatal(err)
	}
	for _, por := range []string{"web", PorChat} {
		p, err := s.ResponderPendencia(e.gil, nil, refs.Pend{US: a, Numero: 1}, Resposta{Texto: "essa " + por, Por: por})
		if err != nil || p.RespondidaPor == nil || *p.RespondidaPor != "sub-gil" || p.RespondidaPorNome == nil || *p.RespondidaPorNome != "Gil" {
			t.Fatalf("%s: %+v %v", por, p, err)
		}
		av, err := s.AvisosPendentes(e.ana)
		if err != nil || len(av) != 1 || av[0].Coordenador != "ca" || av[0].Pane == nil || *av[0].Pane != "pa" {
			t.Fatalf("%s: o aviso é do coordenador da dona: %+v %v", por, av, err)
		}
		if av, err := s.AvisosPendentes(e.gil); err != nil || len(av) != 0 {
			t.Fatalf("o daemon do Gerente não avisa: %+v %v", av, err)
		}
	}
	// A dona respondendo pelo chat continua gravando chat, já avisada.
	p, err := s.ResponderPendencia(e.ana, nil, refs.Pend{US: a, Numero: 1}, Resposta{Texto: "eu", Por: PorChat})
	if err != nil || *p.RespondidaPor != PorChat || p.AvisadaEm == nil {
		t.Fatalf("%+v %v", p, err)
	}
	m, err := s.EnviarMensagem(e.gil, e.oAna.ID, "atenção", "web")
	if err != nil || m.EnviadaPor != "sub-gil" || m.EnviadaPorNome == nil || *m.EnviadaPorNome != "Gil" {
		t.Fatalf("%+v %v", m, err)
	}
}
