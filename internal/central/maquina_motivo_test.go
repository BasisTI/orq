package central

import (
	"context"
	"testing"
	"time"
)

func TestMotivoMaquinaOffline(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	base := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	agora := base
	st.Now = func() time.Time { return agora }

	u, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	mctx := ComMaquina(ComUsuario(ctx, u), MaquinaLocal{Chave: "maq-ana-1", Hostname: "laptop"})

	// Heartbeat recente: online, sem motivo.
	p, err := st.PulsarMaquina(mctx)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Maquina.Online || p.Maquina.MotivoOffline != nil || p.Maquina.APICliente != nil || p.Maquina.APIServidor != nil {
		t.Fatalf("online inesperado: %+v", p.Maquina)
	}

	// Erro de API incompatível: fica offline imediatamente com api_desatualizada e versões.
	agora = base.Add(10 * time.Second)
	if err := st.RegistrarAPIDesatualizada(mctx, 4, 6); err != nil {
		t.Fatal(err)
	}
	ms, err := st.ListarMaquinas(mctx)
	if err != nil || len(ms) != 1 {
		t.Fatalf("listar = %+v, %v", ms, err)
	}
	m := ms[0]
	if m.Online || m.MotivoOffline == nil || *m.MotivoOffline != MotivoOfflineAPIDesatualizada {
		t.Fatalf("motivo esperado api_desatualizada: %+v", m)
	}
	if m.APICliente == nil || *m.APICliente != 4 || m.APIServidor == nil || *m.APIServidor != 6 {
		t.Fatalf("versões esperadas 4/6: %+v", m)
	}

	// Novo heartbeat válido limpa o motivo de erro e volta a ficar online.
	agora = base.Add(20 * time.Second)
	p, err = st.PulsarMaquina(mctx)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Maquina.Online || p.Maquina.MotivoOffline != nil || p.Maquina.APICliente != nil || p.Maquina.APIServidor != nil {
		t.Fatalf("após heartbeat válido deveria limpar motivo: %+v", p.Maquina)
	}

	// Sem heartbeat por mais de OfflinePadrao: motivo vira timeout.
	agora = base.Add(5 * time.Minute)
	ms, err = st.ListarMaquinas(mctx)
	if err != nil || len(ms) != 1 {
		t.Fatalf("listar após timeout = %+v, %v", ms, err)
	}
	m = ms[0]
	if m.Online || m.MotivoOffline == nil || *m.MotivoOffline != MotivoOfflineTimeout || m.APICliente != nil || m.APIServidor != nil {
		t.Fatalf("motivo esperado timeout: %+v", m)
	}
}

// S4: RegistrarAPIDesatualizada não cria máquina fantasma nem grava evento no diário quando a
// chave ainda não está registrada.
func TestRegistrarAPIDesatualizadaNaoCriaMaquinaFantasma(t *testing.T) {
	ctx := context.Background()
	st := novoStore(t)
	u, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	inedita := ComMaquina(ComUsuario(ctx, u), MaquinaLocal{Chave: "chave-inedita", Hostname: "efemera"})
	if err := st.RegistrarAPIDesatualizada(inedita, 4, 6); err != nil {
		t.Fatalf("RegistrarAPIDesatualizada: %v", err)
	}
	ms, err := st.ListarMaquinas(inedita)
	if err != nil || len(ms) != 0 {
		t.Fatalf("não deveria criar máquina fantasma: %+v, %v", ms, err)
	}
	ev, err := st.Diario(ctx, nil, FiltroDiario{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ev {
		if e.Tipo == "maquina.registrar" {
			t.Fatalf("não deveria gravar evento maquina.registrar: %+v", e)
		}
	}
}
