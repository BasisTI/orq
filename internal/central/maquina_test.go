package central

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// relogio troca o relógio da store por um parado, que o teste adianta.
func relogio(s *Store) *time.Time {
	t := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return t }
	return &t
}

func naMaquina(ctx context.Context, chave, host string) context.Context {
	return ComMaquina(ctx, MaquinaLocal{Chave: chave, Hostname: host})
}

func pulsar(t *testing.T, s *Store, ctx context.Context) Pulso {
	t.Helper()
	p, err := s.PulsarMaquina(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMaquinaRegistraComHostnameERenomeia(t *testing.T) {
	s := novoStore(t)
	relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	bia := pessoa(t, s, "sub-bia", "Bia", false)
	a := naMaquina(ana, "k1", "laptop")
	p := pulsar(t, s, a)
	if p.Maquina.Nome != "laptop" || !p.Maquina.Online || !p.Maquina.Esta || p.Maquina.Dono.ID != "sub-ana" {
		t.Fatalf("máquina = %+v", p.Maquina)
	}
	if p.IntervaloMS != HeartbeatPadrao.Milliseconds() {
		t.Fatalf("intervalo = %d", p.IntervaloMS)
	}
	// O segundo heartbeat da mesma máquina não cria outra.
	if q := pulsar(t, s, a); q.Maquina.ID != p.Maquina.ID {
		t.Fatalf("criou outra máquina: %d e %d", p.Maquina.ID, q.Maquina.ID)
	}
	// Outra máquina da mesma pessoa com o mesmo hostname ganha sufixo.
	p2 := pulsar(t, s, naMaquina(ana, "k2", "laptop"))
	if p2.Maquina.Nome != "laptop-2" {
		t.Fatalf("nome repetido = %q", p2.Maquina.Nome)
	}
	// Outra pessoa pode ter o mesmo nome.
	if p3 := pulsar(t, s, naMaquina(bia, "k3", "laptop")); p3.Maquina.Nome != "laptop" {
		t.Fatalf("máquina da bia = %q", p3.Maquina.Nome)
	}
	if _, err := s.RenomearMaquina(a, 0, "laptop-2"); codigo(err) != "maquina_nome_em_uso" {
		t.Fatalf("renomear para nome em uso: %v", err)
	}
	m, err := s.RenomearMaquina(a, 0, "  estação ")
	if err != nil || m.Nome != "estação" || m.ID != p.Maquina.ID {
		t.Fatalf("renomear = %+v, %v", m, err)
	}
	// Renomear pelo id, como a web faz.
	if m, err = s.RenomearMaquina(ana, p2.Maquina.ID, "servidor"); err != nil || m.Nome != "servidor" {
		t.Fatalf("renomear por id = %+v, %v", m, err)
	}
	for _, ruim := range []string{"", "a\nb", strings.Repeat("x", limiteMaquina+1)} {
		if _, err := s.RenomearMaquina(a, 0, ruim); codigo(err) != "uso" {
			t.Errorf("renomear %q: %v", ruim, err)
		}
	}
	if _, err := s.RenomearMaquina(bia, p.Maquina.ID, "x"); codigo(err) != "nao_encontrado" {
		t.Fatalf("renomear máquina alheia: %v", err)
	}
	gil := pessoa(t, s, "sub-gil", "Gil", true)
	if _, err := s.RenomearMaquina(gil, p.Maquina.ID, "x"); codigo(err) != CodigoSomenteComunicacao {
		t.Fatalf("Gerente renomeando máquina alheia: %v", err)
	}
	// O registro e a troca de nome vão ao diário.
	tipos := map[string]int{}
	for _, e := range eventos(t, s) {
		tipos[e.Tipo]++
	}
	if tipos["maquina.registrar"] != 3 || tipos["maquina.renomear"] != 2 {
		t.Fatalf("eventos = %v", tipos)
	}
}

func TestMaquinaOnlinePeloHeartbeat(t *testing.T) {
	s := novoStore(t)
	agora := relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	a := naMaquina(ana, "k1", "laptop")
	pulsar(t, s, a)
	ver := func() Maquina {
		t.Helper()
		ms, err := s.ListarMaquinas(ana)
		if err != nil || len(ms) != 1 {
			t.Fatalf("máquinas = %v, %v", ms, err)
		}
		return ms[0]
	}
	*agora = agora.Add(59 * time.Second)
	if !ver().Online {
		t.Fatal("offline antes de 1 min")
	}
	*agora = agora.Add(time.Second)
	if ver().Online {
		t.Fatal("online com 1 min sem heartbeat")
	}
	// Os tempos são do servidor.
	s.OfflineApos, s.Heartbeat = 5*time.Minute, time.Minute
	if !ver().Online {
		t.Fatal("o tempo configurado não valeu")
	}
	if p := pulsar(t, s, a); p.IntervaloMS != time.Minute.Milliseconds() {
		t.Fatalf("intervalo configurado = %d", p.IntervaloMS)
	}
}

func TestPulsoSemMaquina(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	if _, err := s.PulsarMaquina(ana); codigo(err) != "uso" {
		t.Fatalf("pulso sem máquina: %v", err)
	}
}

func TestGerenteVeAsMaquinasDeTodos(t *testing.T) {
	s := novoStore(t)
	relogio(s)
	ana := pessoa(t, s, "sub-ana", "Ana", false)
	gil := pessoa(t, s, "sub-gil", "Gil", true)
	pulsar(t, s, naMaquina(ana, "k1", "laptop"))
	pulsar(t, s, naMaquina(gil, "k2", "mesa"))
	if ms, err := s.ListarMaquinas(ana); err != nil || len(ms) != 1 || ms[0].Nome != "laptop" {
		t.Fatalf("a ana vê %v, %v", ms, err)
	}
	ms, err := s.ListarMaquinas(gil)
	if err != nil || len(ms) != 2 || ms[0].Dono.Nome != "Ana" || ms[1].Dono.Nome != "Gil" {
		t.Fatalf("o gil vê %+v, %v", ms, err)
	}
}

func TestRevogarTokenDerrubaAMaquina(t *testing.T) {
	s := novoStore(t)
	relogio(s)
	pessoa(t, s, "sub-ana", "Ana", false)
	g, err := s.GerarTokenMaquina(context.Background(), "sub-ana", "srv")
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.AutenticarTokenMaquina(context.Background(), g.Token)
	if err != nil || u.TokenID != g.ID {
		t.Fatalf("autenticar = %+v, %v", u, err)
	}
	a := naMaquina(ComUsuario(context.Background(), u), "k1", "srv")
	pulsar(t, s, a)
	ac, err := s.AcoesDesde(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevogarTokenMaquina(context.Background(), "sub-ana", g.ID); err != nil {
		t.Fatal(err)
	}
	ms, err := s.ListarMaquinas(ComUsuario(context.Background(), Usuario{ID: "sub-ana"}))
	if err != nil || len(ms) != 1 || ms[0].Online {
		t.Fatalf("máquina depois de revogar = %+v, %v", ms, err)
	}
	if _, err := s.AcoesDesde(a, ac.Cursor); codigo(err) != "nao_autenticado" {
		t.Fatalf("o canal segue aberto com o token revogado: %v", err)
	}
	if _, err := s.PulsarMaquina(a); codigo(err) != "nao_autenticado" {
		t.Fatalf("heartbeat com o token revogado: %v", err)
	}
}

func TestTemposDoAmbiente(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	h, o, err := TemposDoAmbiente(env(nil))
	if err != nil || h != HeartbeatPadrao || o != OfflinePadrao {
		t.Fatalf("padrões = %s %s %v", h, o, err)
	}
	h, o, err = TemposDoAmbiente(env(map[string]string{"ORQ_HEARTBEAT": "5s", "ORQ_OFFLINE_APOS": "20s"}))
	if err != nil || h != 5*time.Second || o != 20*time.Second {
		t.Fatalf("configurados = %s %s %v", h, o, err)
	}
	for _, m := range []map[string]string{
		{"ORQ_HEARTBEAT": "abc"}, {"ORQ_HEARTBEAT": "0s"}, {"ORQ_HEARTBEAT": "500ms"}, {"ORQ_OFFLINE_APOS": "-1m"},
		{"ORQ_HEARTBEAT": "30s", "ORQ_OFFLINE_APOS": "30s"},
	} {
		if _, _, err := TemposDoAmbiente(env(m)); codigo(err) != "uso" {
			t.Errorf("%v: %v", m, err)
		}
	}
}

var _ = refs.US{}
