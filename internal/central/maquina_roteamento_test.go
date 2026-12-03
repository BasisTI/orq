package central

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

// duas é o cenário de uma pessoa com duas máquinas, cada uma com um coordenador no mesmo id de
// pane (os ids do Herdr se repetem entre máquinas) e uma onda.
type duas struct {
	s         *Store
	ana, a, b context.Context
	idA, idB  int64
	ondaA     Onda
	ondaB     Onda
	pendA     Pendencia
	pendB     Pendencia
	coordA    Coordenador
	coordB    Coordenador
	usA, usB  refs.US
}

func montarDuas(t *testing.T) *duas {
	t.Helper()
	d := &duas{s: novoStore(t)}
	relogio(d.s)
	d.ana = pessoa(t, d.s, "sub-ana", "Ana", false)
	d.a, d.b = naMaquina(d.ana, "ka", "laptop"), naMaquina(d.ana, "kb", "servidor")
	d.idA, d.idB = pulsar(t, d.s, d.a).Maquina.ID, pulsar(t, d.s, d.b).Maquina.ID
	d.usA, d.usB = us(t, "alfa/1"), us(t, "beta/2")
	nova := func(ctx context.Context, nome string, u refs.US) (Coordenador, Onda, Pendencia) {
		co, err := d.s.RegistrarCoord(ctx, Registro{Nome: nome, Pane: "w:p1", Projeto: u.Projeto})
		if err != nil {
			t.Fatal(err)
		}
		o, err := d.s.CriarOnda(ctx, co, NovaOnda{Titulo: nome, Nome: "onda-" + nome, US: []refs.US{u}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := d.s.AbrirPendencia(ctx, &co, u, "duvida", "e agora?", "w:p9")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.s.ResponderPendencia(d.ana, nil, refs.Pend{US: u, Numero: p.Numero}, Resposta{Texto: "siga", Por: "web"}); err != nil {
			t.Fatal(err)
		}
		return co, o, p
	}
	d.coordA, d.ondaA, d.pendA = nova(d.a, "ca", d.usA)
	d.coordB, d.ondaB, d.pendB = nova(d.b, "cb", d.usB)
	return d
}

func TestAvisosVaoAMaquinaDaOnda(t *testing.T) {
	d := montarDuas(t)
	for _, c := range []struct {
		ctx        context.Context
		coord      string
		onda       Onda
		nomeNoPane string
	}{{d.a, "ca", d.ondaA, "onda-ca"}, {d.b, "cb", d.ondaB, "onda-cb"}} {
		av, err := d.s.AvisosPendentes(c.ctx)
		if err != nil || len(av) != 1 || av[0].Coordenador != c.coord || av[0].Pane == nil || *av[0].Pane != "w:p1" {
			t.Fatalf("%s: avisos = %+v, %v", c.coord, av, err)
		}
		ps, err := d.s.PanesEsperados(c.ctx)
		if err != nil || len(ps) != 1 || ps[0].OndaID != c.onda.ID || ps[0].Nome != c.nomeNoPane {
			t.Fatalf("%s: panes = %+v, %v", c.coord, ps, err)
		}
		snap, err := d.s.SnapshotProprio(c.ctx, false)
		if err != nil || len(snap.Coordenadores) != 1 || snap.Coordenadores[0].Nome != c.coord || len(snap.PendenciasAbertas) != 1 {
			t.Fatalf("%s: snapshot = %+v, %v", c.coord, snap.Coordenadores, err)
		}
		r, err := d.s.ResolverCoord(c.ctx, Resolucao{EnvPane: "w:p1"})
		if err != nil || r.Nome != c.coord {
			t.Fatalf("%s: o pane resolveu para %+v, %v", c.coord, r, err)
		}
	}
	// A pessoa, fora do daemon, continua vendo as duas.
	snap, err := d.s.Snapshot(d.ana, false)
	if err != nil || len(snap.Coordenadores) != 2 || len(snap.PendenciasAbertas) != 2 {
		t.Fatalf("snapshot da pessoa = %+v, %v", snap.Coordenadores, err)
	}
}

func TestMensagensESpecsVaoAMaquinaDaOnda(t *testing.T) {
	d := montarDuas(t)
	if _, err := d.s.EnviarMensagem(d.ana, d.ondaA.ID, "olá", "web"); err != nil {
		t.Fatal(err)
	}
	if ms, err := d.s.MensagensParaAvisar(d.b); err != nil || len(ms) != 0 {
		t.Fatalf("a outra máquina recebeu a mensagem: %+v, %v", ms, err)
	}
	if ms, err := d.s.MensagensParaAvisar(d.a); err != nil || len(ms) != 1 || ms[0].Pane == nil {
		t.Fatalf("mensagem na máquina da onda = %+v, %v", ms, err)
	}
	if _, err := d.s.RegistrarSpec(d.a, &d.coordA, d.usA, "docs/specs/x/tg-1-x", "https://github.com/a/b/pull/1", false); err != nil {
		t.Fatal(err)
	}
	if sp, err := d.s.SpecsParaLer(d.b); err != nil || len(sp) != 0 {
		t.Fatalf("a outra máquina vai ler a spec: %+v, %v", sp, err)
	}
	if sp, err := d.s.SpecsParaLer(d.a); err != nil || len(sp) != 1 {
		t.Fatalf("spec na máquina da onda = %+v, %v", sp, err)
	}
}

func TestMesmoCoordenadorEmDuasMaquinas(t *testing.T) {
	d := montarDuas(t)
	// O coordenador da onda de A é registrado também em B, noutro pane: o aviso de A não muda.
	c, err := d.s.RegistrarCoord(d.b, Registro{Nome: "ca", Pane: "w:p7"})
	if err != nil || c.PaneID == nil || *c.PaneID != "w:p7" {
		t.Fatalf("registro = %+v, %v", c, err)
	}
	av, err := d.s.AvisosPendentes(d.a)
	if err != nil || len(av) != 1 || av[0].Pane == nil || *av[0].Pane != "w:p1" {
		t.Fatalf("aviso depois do registro em outra máquina = %+v, %v", av, err)
	}
	r, err := d.s.ResolverCoord(d.a, Resolucao{Flag: "ca"})
	if err != nil || r.PaneID == nil || *r.PaneID != "w:p1" {
		t.Fatalf("coordenador visto de A = %+v, %v", r, err)
	}
}

func TestOndaMovidaDeMaquinaSemPaneNaoAvisaPaneAlheio(t *testing.T) {
	d := montarDuas(t)
	// Onda criada em B por um coordenador que só tem pane em A.
	co, err := d.s.ResolverCoord(d.b, Resolucao{Flag: "ca"})
	if err != nil {
		t.Fatal(err)
	}
	if co.PaneID != nil {
		t.Fatalf("o pane de A apareceu em B: %q", *co.PaneID)
	}
	o, err := d.s.CriarOnda(d.b, co, NovaOnda{Titulo: "x", US: []refs.US{us(t, "alfa/3")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.EnviarMensagem(d.ana, o.ID, "olá", "web"); err != nil {
		t.Fatal(err)
	}
	ms, err := d.s.MensagensParaAvisar(d.b)
	if err != nil || len(ms) != 1 || ms[0].Pane != nil {
		t.Fatalf("aviso = %+v, %v", ms, err)
	}
}

func TestHerdrTokensESuspensaoPorMaquina(t *testing.T) {
	d := montarDuas(t)
	sessao := func(status string) SessaoHerdr {
		return SessaoHerdr{Panes: map[string]PaneHerdr{"w:p1": {Status: status, WorkspaceID: "w"}}}
	}
	if err := d.s.GravarCache(d.a, FonteHerdr, "", sessao("working"), nil); err != nil {
		t.Fatal(err)
	}
	if err := d.s.GravarCache(d.b, FonteHerdr, "", sessao("blocked"), nil); err != nil {
		t.Fatal(err)
	}
	for ctx, quer := range map[context.Context]string{d.a: "working", d.b: "blocked"} {
		h, _, err := d.s.LerSessaoHerdr(ctx)
		if err != nil || h == nil || h.Panes["w:p1"].Status != quer {
			t.Fatalf("sessão = %+v, %v; queria %s", h, err, quer)
		}
		c, err := d.s.LerCache(ctx, FonteHerdr)
		if err != nil || len(c) != 1 || c[""].Valor == nil {
			t.Fatalf("cache = %+v, %v", c, err)
		}
	}
	// A onda mostra o estado do Herdr da máquina dela.
	snap, err := d.s.Snapshot(d.ana, false)
	if err != nil {
		t.Fatal(err)
	}
	vistos := map[string]string{}
	for _, c := range snap.Coordenadores {
		vistos[c.Nome] = *c.Herdr.Status
	}
	if vistos["ca"] != "working" || vistos["cb"] != "blocked" {
		t.Fatalf("estado por máquina = %v", vistos)
	}
	for ctx, valor := range map[context.Context]string{d.a: "um", d.b: "outro"} {
		if err := d.s.MarcarToken(ctx, Token{Alvo: "pane", AlvoID: "w:p1", Nome: "orq", Valor: valor}); err != nil {
			t.Fatal(err)
		}
	}
	for ctx, valor := range map[context.Context]string{d.a: "um", d.b: "outro"} {
		ts, err := d.s.TokensPublicados(ctx)
		if err != nil || len(ts) != 1 || ts[0].Valor != valor {
			t.Fatalf("tokens = %+v, %v", ts, err)
		}
	}
	if err := d.s.DesmarcarToken(d.a, Token{Alvo: "pane", AlvoID: "w:p1", Nome: "orq"}); err != nil {
		t.Fatal(err)
	}
	if ts, err := d.s.TokensPublicados(d.b); err != nil || len(ts) != 1 {
		t.Fatalf("desmarcar em A mexeu em B: %+v, %v", ts, err)
	}
	if err := d.s.Suspender(d.a, "glab", Erro{Codigo: "auth", Mensagem: "x"}); err != nil {
		t.Fatal(err)
	}
	if sus, err := d.s.Suspensoes(d.b); err != nil || len(sus) != 0 {
		t.Fatalf("B ficou suspensa: %v, %v", sus, err)
	}
	if sus, err := d.s.Suspensoes(d.a); err != nil || len(sus) != 1 {
		t.Fatalf("A não ficou suspensa: %v, %v", sus, err)
	}
	if err := d.s.Retomar(d.a, "glab"); err != nil {
		t.Fatal(err)
	}
	if sus, _ := d.s.Suspensoes(d.a); len(sus) != 0 {
		t.Fatalf("A segue suspensa: %v", sus)
	}
}

func TestPrimeiraMaquinaAdotaOQueNaoTinha(t *testing.T) {
	s := novoStore(t)
	relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	co, err := s.RegistrarCoord(ana, Registro{Nome: "ca", Pane: "w:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.CriarOnda(ana, co, NovaOnda{Titulo: "t", US: []refs.US{us(t, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	a := naMaquina(ana, "ka", "laptop")
	p := pulsar(t, s, a)
	pulsar(t, s, naMaquina(ana, "kb", "servidor"))
	v, err := s.VerOnda(ana, o.ID)
	if err != nil || v.Maquina == nil || v.Maquina.ID != p.Maquina.ID {
		t.Fatalf("onda antiga = %+v, %v", v.Maquina, err)
	}
	r, err := s.ResolverCoord(a, Resolucao{EnvPane: "w:p1"})
	if err != nil || r.Nome != "ca" {
		t.Fatalf("coordenador antigo = %+v, %v", r, err)
	}
}
