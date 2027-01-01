package pendencias_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type avisadorInatFalso struct {
	err    error
	envios []string
	dests  []pendencias.Destino
}

func (a *avisadorInatFalso) Avisar(_ context.Context, d pendencias.Destino, texto string) error {
	a.dests = append(a.dests, d)
	a.envios = append(a.envios, texto)
	return a.err
}

func TestServicoInatividadeEntregaEResiliencia(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda parada daemon",
		US:     []refs.US{{Projeto: "orq", Ref: 194}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Avança 1h05 para cruzar o 1º patamar.
	agora = agora.Add(65 * time.Minute)
	av := &avisadorInatFalso{err: pendencias.ErrOcupado}
	srv := &pendencias.ServicoInatividade{
		St:          st,
		Av:          av,
		DirEstado:   t.TempDir(),
		BackoffBase: time.Second,
		BackoffMax:  10 * time.Second,
		Now:         func() time.Time { return agora },
	}

	// 1. Coordenador ocupado (working): aplica backoff e mantém pendente.
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 1 {
		t.Fatalf("esperava 1 tentativa, got %d", len(av.envios))
	}
	// Dentro do backoff não tenta novamente.
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 1 {
		t.Fatalf("backoff deveria impedir segunda tentativa imediata, got %d", len(av.envios))
	}

	// 2. Após backoff, coordenador fica idle e recebe o prompt único.
	agora = agora.Add(5 * time.Second)
	av.err = nil
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 2 {
		t.Fatalf("esperava envio após backoff, got %d", len(av.envios))
	}
	if !strings.Contains(av.envios[1], "[orq] onda #") || !strings.Contains(av.envios[1], "orq onda pausar") {
		t.Fatalf("texto inesperado: %q", av.envios[1])
	}

	// 3. Novo ciclo no 2º patamar (2h) NÃO reenvia prompt ao coordenador.
	agora = agora.Add(time.Hour)
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 2 {
		t.Fatalf("patamar 2 não deve enviar novo prompt, got %d", len(av.envios))
	}
	v, _ := st.VerOnda(ctx, onda.ID)
	if v.Inatividade == nil || v.Inatividade.PatamarIndice != 2 || v.Inatividade.AvisoCoordEstado != central.AvisoCoordEnviado {
		t.Fatalf("estado esperado patamar 2 / enviado, got %+v", v.Inatividade)
	}

	// 4. Coordenador ausente (ErrSemCoordenador): marca falha definitiva sem loop infinito.
	coord2, err := st.RegistrarCoord(ctx, central.Registro{Nome: "c2", Pane: "p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda2, err := st.CriarOnda(ctx, coord2, central.NovaOnda{
		Titulo: "Onda sem coord",
		US:     []refs.US{{Projeto: "orq", Ref: 195}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(65 * time.Minute)
	av.err = pendencias.ErrSemCoordenador
	antes := len(av.envios)
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if err := srv.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != antes+1 {
		t.Fatalf("ErrSemCoordenador não deveria gerar loop infinito: envios=%d", len(av.envios)-antes)
	}
	v2, _ := st.VerOnda(ctx, onda2.ID)
	if v2.Inatividade == nil || v2.Inatividade.AvisoCoordEstado != central.AvisoCoordFalhou {
		t.Fatalf("esperava aviso_coord_estado=falhou, got %+v", v2.Inatividade)
	}
}

func TestRegressaoR2EntregaDuranteSupressao(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "maq-r2", Hostname: "host-r2"})
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c1", Pane: "p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda p1 pendente offline",
		US:     []refs.US{{Projeto: "orq", Ref: 401}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Aos 65 min, coordenador está ocupado (ErrOcupado) e p1 fica pendente.
	agora = agora.Add(65 * time.Minute)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	av := &avisadorInatFalso{err: pendencias.ErrOcupado}
	srv := &pendencias.ServicoInatividade{
		St:          st,
		Av:          av,
		DirEstado:   t.TempDir(),
		BackoffBase: time.Second,
		BackoffMax:  10 * time.Second,
		Now:         func() time.Time { return agora },
	}
	if err := srv.Ciclo(ctxAna); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 1 {
		t.Fatalf("esperava 1 tentativa em ErrOcupado, got %d", len(av.envios))
	}

	// 2. Heartbeat vence por 2 min (máquina offline -> suprimida/maquina_offline) e coordenador já está livre.
	agora = agora.Add(2 * time.Minute)
	av.err = nil
	pendsOff, err := st.AvisosInatividadePendentes(ctxAna)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendsOff) != 0 {
		t.Fatalf("durante supressão maquina_offline, AvisosInatividadePendentes deve retornar 0, got %+v", pendsOff)
	}
	if err := srv.Ciclo(ctxAna); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 1 {
		t.Fatalf("durante supressão maquina_offline, ServicoInatividade não deve enviar prompt (envios=%d)", len(av.envios))
	}
	vOff, _ := st.VerOnda(ctxAna, onda.ID)
	if vOff.Inatividade == nil || vOff.Inatividade.Estado != central.InatividadeSuprimida {
		t.Fatalf("esperava estado suprimida durante offline, got %+v", vOff.Inatividade)
	}

	// 3. Máquina volta online (PulsarMaquina) sem nova atividade -> p1 é entregue uma única vez e confirmado.
	agora = agora.Add(10 * time.Second)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := srv.Ciclo(ctxAna); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 2 {
		t.Fatalf("após retorno online, p1 pendente deveria ser entregue uma única vez (envios=%d)", len(av.envios))
	}
	vOn, _ := st.VerOnda(ctxAna, onda.ID)
	if vOn.Inatividade == nil || vOn.Inatividade.Estado != central.InatividadeParada || vOn.Inatividade.AvisoCoordEstado != central.AvisoCoordEnviado {
		t.Fatalf("após entrega, esperava parada/enviado, got %+v", vOn.Inatividade)
	}
	// Novo ciclo não duplica.
	if err := srv.Ciclo(ctxAna); err != nil {
		t.Fatal(err)
	}
	if len(av.envios) != 2 {
		t.Fatalf("ciclo seguinte não deve duplicar entrega (envios=%d)", len(av.envios))
	}

	// 4. Supressão por espera_humana: onda com p1 pendente e pipeline rodando fresco (ativa)
	// ou pendência/espera humana não entrega enquanto suprimida/ativa.
	coord2, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c2", Pane: "p2", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda2, err := st.CriarOnda(ctxAna, coord2, central.NovaOnda{
		Titulo: "Onda p1 pendente espera humana",
		US:     []refs.US{{Projeto: "orq", Ref: 402}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(65 * time.Minute)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.AvaliarInatividade(ctxAna, onda2.ID); err != nil {
		t.Fatal(err)
	}
	// Confirma que p1 está na fila antes da espera humana.
	if ps, err := st.AvisosInatividadePendentes(ctxAna); err != nil || len(ps) != 1 || ps[0].OndaID != onda2.ID {
		t.Fatalf("esperava p1 pendente para onda2, got %+v err=%v", ps, err)
	}
	// Abre pendência sem resposta (espera humana): resolve e oculta da fila.
	if _, err := st.AbrirPendencia(ctxAna, &coord2, refs.US{Projeto: "orq", Ref: 402}, "decisao", "qual?", "p2"); err != nil {
		t.Fatal(err)
	}
	if ps, err := st.AvisosInatividadePendentes(ctxAna); err != nil || len(ps) != 0 {
		t.Fatalf("em espera_humana, fila deve estar vazia, got %+v err=%v", ps, err)
	}
}
