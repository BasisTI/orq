package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func naMaquina(t *testing.T, url, chave, host, token string) *api.Cliente {
	t.Helper()
	o := api.Opcoes{Maquina: central.MaquinaLocal{Chave: chave, Hostname: host}}
	if token != "" {
		o.Credencial = api.CredencialFixa(token)
	}
	c, err := api.Novo(url, o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A máquina se apresenta nos cabeçalhos: o heartbeat a registra, a onda criada por ela fica nela
// e o snapshot a mostra.
func TestMaquinaPelaAPI(t *testing.T) {
	ctx := context.Background()
	_, _, url := novo(t)
	c := naMaquina(t, url, "k1", "estação do zé", "")
	p, err := c.PulsarMaquina(ctx)
	if err != nil || p.Maquina.Nome != "estação do zé" || !p.Maquina.Online || !p.Maquina.Esta {
		t.Fatalf("pulso = %+v, %v", p, err)
	}
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t", US: []refs.US{{Ref: 1}}})
	if err != nil || o.Maquina == nil || o.Maquina.ID != p.Maquina.ID {
		t.Fatalf("onda = %+v, %v", o.Maquina, err)
	}
	m, err := c.RenomearMaquina(ctx, 0, "mesa")
	if err != nil || m.Nome != "mesa" {
		t.Fatalf("renomear = %+v, %v", m, err)
	}
	ms, err := c.ListarMaquinas(ctx)
	if err != nil || len(ms) != 1 {
		t.Fatalf("listar = %+v, %v", ms, err)
	}
	snap, err := c.SnapshotProprio(ctx, false)
	if err != nil || len(snap.Maquinas) != 1 || snap.Coordenadores[0].Ondas[0].Maquina.Nome != "mesa" {
		t.Fatalf("snapshot = %+v, %v", snap.Maquinas, err)
	}
}

// Revogar o token encerra a espera aberta do daemon e deixa a máquina offline.
func TestRevogarEncerraOCanal(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	url, _ := apiteste.Autenticado(t, banco)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.GarantirUsuario(ctx, "bia", "Bia"); err != nil {
		t.Fatal(err)
	}
	g, err := st.GerarTokenMaquina(ctx, "bia", "srv")
	if err != nil {
		t.Fatal(err)
	}
	c := naMaquina(t, url, "k1", "srv", g.Token)
	if _, err := c.PulsarMaquina(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := c.EsperarAcoes(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	fim := make(chan error, 1)
	go func() {
		_, err := c.EsperarAcoes(ctx, a.Cursor, api.EsperaMaxima)
		fim <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := st.RevogarTokenMaquina(ctx, "bia", g.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-fim:
		if codigo(err) != "nao_autenticado" {
			t.Fatalf("a espera terminou com %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a espera seguiu aberta depois da revogação")
	}
	ms, err := st.ListarMaquinas(central.ComUsuario(ctx, central.Usuario{ID: "bia"}))
	if err != nil || len(ms) != 1 || ms[0].Online {
		t.Fatalf("máquina = %+v, %v", ms, err)
	}
}

func TestEsperaTecnicaOutraMaquina(t *testing.T) {
	ctx := context.Background()
	_, _, url := novo(t)
	c := naMaquina(t, url, "k1", "host1", "")
	if _, err := c.PulsarMaquina(ctx); err != nil {
		t.Fatal(err)
	}
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t", US: []refs.US{{Ref: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	outro := naMaquina(t, url, "k2", "host2", "")
	if _, err := outro.PulsarMaquina(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := outro.VerificarEsperasTecnicas(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	daemon, err := api.Novo(url, api.Opcoes{Maquina: central.MaquinaLocal{Chave: "k2", Hostname: "host2"}, Componente: central.ComponenteDaemon})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.VerificarEsperasTecnicas(ctx, o.ID); codigo(err) != "maquina_divergente" {
		t.Fatal("daemon de outra máquina aceito")
	}
}
