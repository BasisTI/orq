package central

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// O erro e a suspensão de uma máquina fora do ar não ficam para sempre no resumo das fontes.
func TestFontesIgnoramErroDeMaquinaOffline(t *testing.T) {
	s := novoStore(t)
	agora := relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	velha, nova := naMaquina(ana, "k1", "velha"), naMaquina(ana, "k2", "nova")
	pulsar(t, s, velha)
	sessao := SessaoHerdr{Panes: map[string]PaneHerdr{}}
	if err := s.GravarCache(velha, FonteHerdr, "", sessao, &Erro{Codigo: "falha_comando", Mensagem: "sem herdr"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Suspender(velha, "glab", Erro{Codigo: "autenticacao", Mensagem: "token expirado"}); err != nil {
		t.Fatal(err)
	}
	fontes := func() map[string]Fonte {
		snap, err := s.Snapshot(ana, false)
		if err != nil {
			t.Fatal(err)
		}
		return snap.Fontes
	}
	if f := fontes(); f[FonteHerdr].Erro == nil || f[FonteMR].Erro == nil {
		t.Fatalf("com a máquina online os erros aparecem: %+v", f)
	}
	*agora = agora.Add(30 * 24 * time.Hour)
	pulsar(t, s, nova)
	if err := s.GravarCache(nova, FonteHerdr, "", sessao, nil); err != nil {
		t.Fatal(err)
	}
	f := fontes()
	if f[FonteHerdr].Erro != nil || f[FonteMR].Erro != nil {
		t.Fatalf("erro de máquina offline no resumo: herdr %+v, mr %+v", f[FonteHerdr].Erro, f[FonteMR].Erro)
	}
	if sus, err := s.Suspensoes(ana); err != nil || len(sus) != 0 {
		t.Fatalf("suspensões = %+v, %v", sus, err)
	}
	// A própria máquina continua vendo a suspensão dela.
	if sus, err := s.Suspensoes(velha); err != nil || len(sus) != 1 {
		t.Fatalf("suspensões da máquina = %+v, %v", sus, err)
	}
	// Com todas offline, a idade do último dado segue lá, para aparecer vencida.
	*agora = agora.Add(time.Hour)
	if f := fontes(); f[FonteHerdr].AtualizadoEm == nil || f[FonteHerdr].Erro != nil {
		t.Fatalf("todas offline = %+v", f[FonteHerdr])
	}
}

// Só o daemon (o heartbeat) leva as ondas antigas: registrar um coordenador ou criar uma onda de
// outra máquina antes dele não as tira da máquina em que o daemon roda.
func TestEscritaDaCLINaoAdotaOndasAntigas(t *testing.T) {
	s := novoStore(t)
	relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	antigo, err := s.RegistrarCoord(ana, Registro{Nome: "ca", Pane: "w:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	velha, err := s.CriarOnda(ana, antigo, NovaOnda{Titulo: "antiga", Nome: "antiga", US: usLista(t, "1")})
	if err != nil {
		t.Fatal(err)
	}
	laptop, servidor := naMaquina(ana, "kl", "laptop"), naMaquina(ana, "ks", "servidor")
	co, err := s.RegistrarCoord(laptop, Registro{Nome: "cl", Pane: "w:p5", Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(laptop, co, NovaOnda{Titulo: "nova", Nome: "nova", US: usLista(t, "beta/2")}); err != nil {
		t.Fatal(err)
	}
	if v, err := s.VerOnda(ana, velha.ID); err != nil || v.Maquina != nil {
		t.Fatalf("a CLI adotou a onda antiga: %+v, %v", v.Maquina, err)
	}
	p := pulsar(t, s, servidor)
	if v, err := s.VerOnda(ana, velha.ID); err != nil || v.Maquina == nil || v.Maquina.ID != p.Maquina.ID {
		t.Fatalf("o daemon não adotou: %+v, %v", v.Maquina, err)
	}
	ps, err := s.PanesEsperados(servidor)
	if err != nil || len(ps) != 1 || ps[0].OndaID != velha.ID || ps[0].Pane != "w:p1" {
		t.Fatalf("panes do servidor = %+v, %v", ps, err)
	}
	// Um segundo daemon não leva nada.
	pulsar(t, s, laptop)
	if v, _ := s.VerOnda(ana, velha.ID); v.Maquina.ID != p.Maquina.ID {
		t.Fatalf("a segunda máquina tomou a onda: %+v", v.Maquina)
	}
}

// A US que passa a uma onda de outra máquina não leva o pane: o mesmo id lá é outro pane.
func TestUSMovidaDeMaquinaPerdeOPane(t *testing.T) {
	d := montarDuas(t)
	pane := "w:p4"
	mover := func(destino context.Context, nomeCoord string) *string {
		co, err := d.s.ResolverCoord(destino, Resolucao{Flag: nomeCoord})
		if err != nil {
			t.Fatal(err)
		}
		o, err := d.s.CriarOnda(destino, co, NovaOnda{Titulo: "segue", US: usLista(t, "alfa/1")})
		if err != nil {
			t.Fatal(err)
		}
		return o.US[0].PaneID
	}
	if _, _, err := d.s.AtualizarStatus(d.a, &d.coordA, d.usA, MudancaStatus{Status: "exec", Pane: &pane}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.EncerrarOnda(d.a, "ca", d.ondaA.ID); err != nil {
		t.Fatal(err)
	}
	if got := mover(d.a, "ca"); got == nil || *got != pane {
		t.Fatalf("na mesma máquina o pane fica: %v", got)
	}
	snap, err := d.s.SnapshotProprio(d.a, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			if _, err := d.s.EncerrarOnda(d.a, c.Nome, o.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := mover(d.b, "cb"); got != nil {
		t.Fatalf("o pane da outra máquina veio junto: %q", *got)
	}
}

func usLista(t *testing.T, s string) []refs.US { return []refs.US{us(t, s)} }

// A ação guardada para a máquina offline sai na volta, e uma vez só, mesmo que o daemon caia
// entre receber e confirmar.
func TestAvisoGuardadoSaiUmaVezNaVolta(t *testing.T) {
	d := montarDuas(t)
	d.s.Now = func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) }
	receber := func() []Aviso {
		av, err := d.s.AvisosPendentes(d.a)
		if err != nil {
			t.Fatal(err)
		}
		return av
	}
	if got := receber(); len(got) != 1 {
		t.Fatalf("na volta = %+v", got)
	}
	// Caiu antes de confirmar: reconecta e recebe o mesmo.
	pulsar(t, d.s, d.a)
	av := receber()
	if len(av) != 1 {
		t.Fatalf("depois da queda = %+v", av)
	}
	if err := d.s.MarcarAvisada(d.a, av[0]); err != nil {
		t.Fatal(err)
	}
	pulsar(t, d.s, d.a)
	if got := receber(); len(got) != 0 {
		t.Fatalf("entregue de novo: %+v", got)
	}
}
