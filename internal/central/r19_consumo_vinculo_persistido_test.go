package central_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestR19_ConsumoRecusaVinculoPersistidoDivergenteEDiferenteDaOnda confere que o consumo
// compara o vínculo informado com o persistido e o vínculo ativo da onda, recusando
// divergências sem mutação e preservando a compatibilidade quando a linha antiga não tem
// vínculo próprio (usa o vínculo ativo da onda).
func TestR19_ConsumoRecusaVinculoPersistidoDivergenteEDiferenteDaOnda(t *testing.T) {
	ctx := context.Background()
	dsn := pgteste.Novo(t)
	st, err := central.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r19-v", Hostname: "m-r19-v"}),
		central.VersaoAPIDesktop,
	)
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r19-p", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r19-p", CoreID: "core-r19-p",
		InstanciaReceptorID: "rcp-r19-p", InstanciaFingerprint: `{"pid":19}`,
	})
	if err != nil || coord.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	coordOutro, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r19-outro", Modelo: "claude-opus-4-6", Pane: "t2",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r19-outro", CoreID: "core-r19-outro",
		InstanciaReceptorID: "rcp-r19-outro", InstanciaFingerprint: `{"pid":20}`,
	})
	if err != nil || coordOutro.VinculoInstanciaID == nil || *coordOutro.VinculoInstanciaID == *coord.VinculoInstanciaID {
		t.Fatalf("segundo vínculo: %+v err=%v", coordOutro, err)
	}
	usRef := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r19-p", Titulo: "Onda R19 P", US: []refs.US{usRef}})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 vínculo", "P1 vínculo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends, err := st.AvisosPendentes(ctx)
	if err != nil || len(pends) != 1 {
		t.Fatalf("esperava 1 pendente: len=%d err=%v", len(pends), err)
	}
	k := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends[0]), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
		TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: pends[0].Pendencia.Chave,
		Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: pends[0].Tipo, PendNumero: p1.Numero,
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-A", []central.ChaveAvisoEntrega{k}); err != nil {
		t.Fatal(err)
	}
	dbx, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer dbx.Close()
	// Persistido aponta para outro vínculo válido, divergindo do vínculo ativo da onda.
	if _, err := dbx.ExecContext(ctx, `UPDATE aviso_entrega SET vinculo_instancia_id = $1 WHERE chave = $2`, *coordOutro.VinculoInstanciaID, k.Chave); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumirAviso(ctx, k, "coordenador"); err == nil {
		t.Fatal("consumo com vínculo persistido divergente da onda deveria falhar")
	}
	ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	pv, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
	if len(ls) != 1 || ls[0].Status != central.StatusAvisoReservada || pv.AvisadaEm != nil {
		t.Fatalf("recusa de vínculo persistido mutou estado: ls=%+v avisada=%v", ls, pv.AvisadaEm)
	}
	// Linha legada sem vínculo próprio usa o vínculo ativo da onda; vínculo informado correto passa.
	if _, err := dbx.ExecContext(ctx, `UPDATE aviso_entrega SET vinculo_instancia_id = NULL, status = 'incerta' WHERE chave = $1`, k.Chave); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumirAviso(ctx, k, "coordenador"); err != nil {
		t.Fatalf("consumo com vínculo ativo da onda deveria passar: %v", err)
	}
	ls2, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	pv2, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: 1})
	if len(ls2) != 1 || ls2[0].Status != central.StatusAvisoConsumida || pv2.AvisadaEm == nil {
		t.Fatalf("consumo legado com vínculo da onda inesperado: ls=%+v avisada=%v", ls2, pv2.AvisadaEm)
	}
}
