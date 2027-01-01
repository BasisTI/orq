package central_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestR18_ReservaPersistidaDivergenteRecusadaSemMutacao garante que a regra canônica também
// vale ao ler reservas antigas gravadas com identidade divergente: reservar, confirmar ou
// consumir recusa a transação inteira sem alterar a linha persistida.
func TestR18_ReservaPersistidaDivergenteRecusadaSemMutacao(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r18-pers", Hostname: "m-r18-pers"}),
		central.VersaoAPIDesktop,
	)
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r18-pers", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
	if err != nil {
		t.Fatal(err)
	}
	usRef := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r18-pers", Titulo: "Onda R18 Pers", US: []refs.US{usRef}})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 pers", "P1 pers")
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
	chP1 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends[0]), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
		Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoRespostaPendencia,
		Referencia: pends[0].Pendencia.Chave, Versao: pends[0].Pendencia.RespostaVersao,
		TipoAviso: pends[0].Tipo, PendNumero: p1.Numero,
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-A", []central.ChaveAvisoEntrega{chP1}); err != nil {
		t.Fatal(err)
	}
	dbx, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer dbx.Close()
	// Simula linha gravada pela versão anterior com identidade divergente da chave.
	if _, err := dbx.ExecContext(ctx, `UPDATE aviso_entrega SET coordenador = 'coord-outro', referencia = 'orq/159#P2' WHERE chave = $1`, chP1.Chave); err != nil {
		t.Fatal(err)
	}
	conferirIntacta := func(etapa string) {
		t.Helper()
		ls, err := st.ListarAvisosEntrega(ctx, &usRef, "")
		if err != nil || len(ls) != 1 {
			t.Fatalf("%s: lista inesperada: %+v err=%v", etapa, ls, err)
		}
		r := ls[0]
		if r.Status != central.StatusAvisoReservada || r.Coordenador != "coord-outro" || r.Referencia != "orq/159#P2" ||
			r.Emissor == nil || *r.Emissor != "daemon-A" {
			t.Fatalf("%s: linha persistida mutada após recusa: %+v", etapa, r)
		}
	}
	if _, err := st.ReservarAvisos(ctx, "daemon-B", []central.ChaveAvisoEntrega{chP1}); err == nil {
		t.Fatal("reservar sobre linha persistida divergente deveria falhar")
	}
	conferirIntacta("reservar")
	if err := st.ConfirmarEntregaAvisos(ctx, "daemon-A", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoIncerta, "queda"); err == nil {
		t.Fatal("confirmar sobre linha persistida divergente deveria falhar")
	}
	conferirIntacta("confirmar")
	if err := st.ConsumirAviso(ctx, chP1, "coordenador"); err == nil {
		t.Fatal("consumir sobre linha persistida divergente deveria falhar")
	}
	conferirIntacta("consumir")
	pv, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
	if pv.AvisadaEm != nil {
		t.Fatal("pendência não pode ter sido marcada avisada")
	}
}
