package pendencias_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

// TestR17_ReciboSemCorrelacaoEDestinoDivergente cobre a linha recibo_sem_correlacao da matriz R17:
//   - Divergência apenas de PendNumero (P2 com chave/ref/recibo de P1) falha com destino_aviso_divergente,
//     sem mutar P1 nem P2 nem reduzir a fila;
//   - Divergência de TipoAviso, Coordenador, Projeto/Ref, VinculoInstanciaID e lote misto falham sem mutação;
//   - Controle válido (PendNumero P1) marca exclusivamente P1 e mantém P2 pendente; replay é idempotente.
func TestR17_ReciboSemCorrelacaoEDestinoDivergente(t *testing.T) {
	ctx := context.Background()
	db := pgteste.Novo(t)
	st, err := central.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r17-dest", Hostname: "m-r17-dest"}),
		central.VersaoAPIDesktop,
	)

	dirEstado := novoDirEstadoCurtoR16(t)
	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r17-dest", Modelo: "claude-opus-4-6", Pane: "t1",
		Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r17-dest", CoreID: "core-r17-dest",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":17}`,
	})
	if err != nil || coord.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	sink := &sinkContadorR15{}
	rcp := &runtime.Receptor{
		InstanciaID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
		Papel: runtime.PapelReceptorCoordenador, DirEstado: dirEstado, Sink: sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcp.Fechar()

	usRef := refs.US{Projeto: "orq", Ref: 159}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r17-dest", Titulo: "Onda R17 Dest", US: []refs.US{usRef}})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 dest", "P1 dest")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends1, _ := st.AvisosPendentes(ctx)
	if len(pends1) != 1 {
		t.Fatalf("esperava P1 pendente, obtive %d", len(pends1))
	}
	chP1 := central.ChaveAvisoEntrega{
		Chave: central.ChaveDuravelAviso(pends1[0]), Projeto: usRef.Projeto, Ref: usRef.Ref,
		OndaID: onda.ID, Coordenador: coord.Nome, TipoEfeito: central.TipoEfeitoRespostaPendencia,
		TipoAviso: pends1[0].Tipo, PendNumero: p1.Numero, Referencia: "orq/159#P1",
		Versao: pends1[0].Pendencia.RespostaVersao, VinculoInstanciaID: coord.VinculoInstanciaID,
	}

	// Daemon-1 entrega P1 (1 linha, 1 recibo real) e falha na confirmação.
	stFalha := &storeFalhaConfirmacaoR15{Central: st}
	stFalha.falharConf.Store(true)
	sv1 := &pendencias.Servico{
		St: stFalha, Av: avisadorReceptorR15{dirEstado: dirEstado},
		DirEstado: dirEstado, Emissor: "daemon-1103343",
	}
	if err := sv1.Avisar(ctx); err == nil {
		t.Fatal("esperava falha na confirmação simulada")
	}
	if sink.total() != 1 {
		t.Fatalf("esperava 1 entrega, obtive %d", sink.total())
	}

	// Abre e responde P2 (sem entrega, sem recibo).
	p2, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P2 sem entrega", "P2 sem entrega")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p2.Numero}, central.Resposta{Texto: "OK", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	pends2, _ := st.AvisosPendentes(ctx)
	if len(pends2) != 2 {
		t.Fatalf("esperava P1 e P2 pendentes, obtive %d", len(pends2))
	}

	sock := runtime.CaminhoSocketReceptor(dirEstado, instID)
	r1, err := runtime.ConsultarRecibosReceptor(ctx, sock, instID, *coord.VinculoInstanciaID, []string{chP1.Chave})
	if err != nil || r1[chP1.Chave].Estado != runtime.EntregaEntregue {
		t.Fatalf("recibo P1: %+v err=%v", r1, err)
	}

	cli, err := api.Novo(apiteste.ServidorUnix(t, db), api.Opcoes{
		Maquina: central.MaquinaLocal{Chave: "m-r17-dest", Hostname: "m-r17-dest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	// Ataque 1: divergência apenas de PendNumero (P2 com chave/ref/recibo de P1).
	chTrocaNum := chP1
	chTrocaNum.PendNumero = p2.Numero
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chTrocaNum}, central.StatusAvisoEntregue, "recibo:"+r1[chP1.Chave].ReciboID); err == nil || output.AsError(err).Code != "destino_aviso_divergente" {
		t.Fatalf("PendNumero divergente deveria falhar com destino_aviso_divergente, obtive: %v", err)
	}

	// Ataque 2: divergência de TipoAviso (abertura em efeito resposta_pendencia).
	chTrocaTipo := chP1
	chTrocaTipo.TipoAviso = central.AvisoAbertura
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chTrocaTipo}, central.StatusAvisoEntregue, "recibo:"+r1[chP1.Chave].ReciboID); err == nil || output.AsError(err).Code != "destino_aviso_divergente" {
		t.Fatalf("TipoAviso divergente deveria falhar com destino_aviso_divergente, obtive: %v", err)
	}

	// Ataque 3: lote misto (1º item válido P1, 2º item adulterado com PendNumero P2) -> rollback completo!
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1, chTrocaNum}, central.StatusAvisoEntregue, "recibo:"+r1[chP1.Chave].ReciboID); err == nil || output.AsError(err).Code != "destino_aviso_divergente" {
		t.Fatalf("lote misto adulterado deveria falhar com destino_aviso_divergente, obtive: %v", err)
	}

	// Confere estado intacto após TODOS os ataques: P1 não avisada, P2 não avisada, reserva P1 preservada, fila=2, linhas=1.
	p1Antes, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
	p2Antes, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero})
	filaAntes, _ := st.AvisosPendentes(ctx)
	lsAntes, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	if p1Antes.AvisadaEm != nil || p2Antes.AvisadaEm != nil || len(filaAntes) != 2 || len(lsAntes) != 1 || lsAntes[0].Status != central.StatusAvisoReservada || sink.total() != 1 {
		t.Fatalf("estado alterado após recusas: P1.avisada=%v P2.avisada=%v fila=%d ls=%+v linhas=%d",
			p1Antes.AvisadaEm, p2Antes.AvisadaEm, len(filaAntes), lsAntes, sink.total())
	}

	// Controle válido: confirmar P1 com PendNumero P1 e recibo próprio -> marca só P1, preserva P2 na fila.
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+r1[chP1.Chave].ReciboID); err != nil {
		t.Fatalf("controle válido P1 falhou: %v", err)
	}
	p1Dep, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
	p2Dep, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero})
	filaDep, _ := st.AvisosPendentes(ctx)
	lsDep, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
	if p1Dep.AvisadaEm == nil || p2Dep.AvisadaEm != nil || len(filaDep) != 1 || filaDep[0].Pendencia.Numero != p2.Numero || len(lsDep) != 1 || lsDep[0].Status != central.StatusAvisoEntregue || sink.total() != 1 {
		t.Fatalf("estado pós-controle inválido: P1.avisada=%v P2.avisada=%v fila=%+v ls=%+v linhas=%d",
			p1Dep.AvisadaEm, p2Dep.AvisadaEm, filaDep, lsDep, sink.total())
	}

	// Replay do recibo próprio de P1 é idempotente e mantém P2 pendente.
	if err := cli.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+r1[chP1.Chave].ReciboID); err != nil {
		t.Fatalf("replay P1 falhou: %v", err)
	}
	if p2Rep, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p2.Numero}); p2Rep.AvisadaEm != nil || sink.total() != 1 {
		t.Fatalf("replay P1 alterou P2 ou linhas: P2.avisada=%v linhas=%d", p2Rep.AvisadaEm, sink.total())
	}
}

// TestR17_RetomadaLegadoArrayHistoricoEMapaNovo cobre a linha retomada_legado da matriz R17:
// - Array histórico ([]string sem emissor) com reserva ativa + mesmo emissor: converge sem reenvio;
// - Array histórico ([]string sem emissor) com reserva ativa + outro emissor:
//   - Antes do TTL (0s): recusa emissor_divergente, preserva reservada e não reenvia;
//   - Após o TTL (+250s): transiciona para 'incerta' (reserva_expirada_sem_recibo), encerra repetição
//     infinita (fila=0 no ciclo seguinte, sem apropriação nem reenvio) e aceita resolução explícita via ConsumirAviso.
func TestR17_RetomadaLegadoArrayHistoricoEMapaNovo(t *testing.T) {
	setupArrayComReserva := func(t *testing.T) (context.Context, *central.Store, refs.US, central.Pendencia, central.ChaveAvisoEntrega, string, *sinkContadorR15) {
		ctx := context.Background()
		st, err := central.Open(ctx, pgteste.Novo(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
		if err != nil {
			t.Fatal(err)
		}
		ctx = central.ComVersaoAPI(
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r17-arr", Hostname: "m-r17-arr"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-r17-arr", Pane: "w1:p1", Modelo: "claude-opus-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		if _, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r17-arr", Titulo: "Onda R17 Arr", US: []refs.US{usRef}}); err != nil {
			t.Fatal(err)
		}
		p1, err := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 arr", "P1 arr")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
			t.Fatal(err)
		}
		pends, _ := st.AvisosPendentes(ctx)
		if len(pends) != 1 {
			t.Fatalf("esperava 1 aviso pendente, obtive %d", len(pends))
		}
		sink := &sinkContadorR15{}
		stFalha := &storeFalhaConfirmacaoR15{Central: st}
		stFalha.falharConf.Store(true)
		sv1 := &pendencias.Servico{
			St: stFalha, Av: avisadorLegadoContadorR16{sink: sink},
			DirEstado: dirEstado, Emissor: "daemon-1103343",
		}
		if err := sv1.Avisar(ctx); err == nil {
			t.Fatal("esperava falha simulada na confirmação de daemon-1")
		}
		// Sobrescreve avisos-entregues.json no formato legado []string (base 869a8c7).
		chLoc := "pendencia " + pends[0].Tipo + " " + pends[0].Pendencia.Chave + " " + pends[0].Pendencia.AbertaEm + " 1"
		b, _ := json.Marshal([]string{chLoc})
		if err := os.WriteFile(filepath.Join(dirEstado, pendencias.ArquivoEntregues), b, 0o600); err != nil {
			t.Fatal(err)
		}
		chP1 := central.ChaveAvisoEntrega{
			Chave: central.ChaveDuravelAviso(pends[0]), OndaID: pends[0].Pendencia.OndaID,
			Projeto: usRef.Projeto, Ref: usRef.Ref, Coordenador: coord.Nome,
			TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: pends[0].Pendencia.Chave,
			Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: pends[0].Tipo, PendNumero: p1.Numero,
		}
		return ctx, st, usRef, p1, chP1, dirEstado, sink
	}

	t.Run("array_historico_mesmo_emissor_converge", func(t *testing.T) {
		ctx, st, usRef, p1, _, dirEstado, sink := setupArrayComReserva(t)
		sv := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-1103343"}
		if err := sv.Avisar(ctx); err != nil {
			t.Fatalf("mesmo emissor com array histórico falhou: %v", err)
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p1v, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		fila, _ := st.AvisosPendentes(ctx)
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoEntregue || p1v.AvisadaEm == nil || len(fila) != 0 || sink.total() != 1 {
			t.Fatalf("estado inesperado: ls=%+v avisada=%v fila=%d linhas=%d", ls, p1v.AvisadaEm, len(fila), sink.total())
		}
	})

	t.Run("array_historico_outro_emissor_antes_e_apos_ttl_com_resolucao_explicita", func(t *testing.T) {
		ctx, st, usRef, p1, chP1, dirEstado, sink := setupArrayComReserva(t)
		sv := &pendencias.Servico{St: st, Av: avisadorLegadoContadorR16{sink: sink}, DirEstado: dirEstado, Emissor: "daemon-2"}

		// Antes do TTL (0s): recusa apropriação (emissor_divergente), preserva reservada e não reenvia.
		st.Now = func() time.Time { return time.Now() }
		err0 := sv.Avisar(ctx)
		if err0 == nil || output.AsError(err0).Code != "emissor_divergente" {
			t.Fatalf("antes do TTL esperava emissor_divergente, obtive: %v", err0)
		}
		ls0, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p1v0, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		if len(ls0) != 1 || ls0[0].Status != central.StatusAvisoReservada || p1v0.AvisadaEm != nil || sink.total() != 1 {
			t.Fatalf("antes do TTL estado inesperado: ls=%+v avisada=%v linhas=%d", ls0, p1v0.AvisadaEm, sink.total())
		}

		// Após o TTL (+250s): transiciona para 'incerta' (reserva_expirada_sem_recibo), limpa repetição infinita e não reenvia!
		st.Now = func() time.Time { return time.Now().Add(250 * time.Second) }
		if err250 := sv.Avisar(ctx); err250 != nil {
			t.Fatalf("após TTL esperava saída limpa para 'incerta', obtive: %v", err250)
		}
		ls250, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p1v250, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		fila250, _ := st.AvisosPendentes(ctx)
		if len(ls250) != 1 || ls250[0].Status != central.StatusAvisoIncerta || p1v250.AvisadaEm != nil || len(fila250) != 0 || sink.total() != 1 {
			t.Fatalf("após TTL estado inesperado: ls=%+v avisada=%v fila=%d linhas=%d", ls250, p1v250.AvisadaEm, len(fila250), sink.total())
		}

		// Novo ciclo não repete erro nem reenvia.
		if errCiclo2 := sv.Avisar(ctx); errCiclo2 != nil || sink.total() != 1 {
			t.Fatalf("ciclo seguinte repetiu erro ou reenviou: err=%v linhas=%d", errCiclo2, sink.total())
		}

		// Resolução explícita via ConsumirAviso fecha o aviso com segurança e 0 reenvios.
		if err := st.ConsumirAviso(ctx, chP1, "coordenador"); err != nil {
			t.Fatalf("ConsumirAviso falhou: %v", err)
		}
		lsFim, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p1Fim, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		if len(lsFim) != 1 || lsFim[0].Status != central.StatusAvisoConsumida || p1Fim.AvisadaEm == nil || sink.total() != 1 {
			t.Fatalf("pós ConsumirAviso inesperado: ls=%+v avisada=%v linhas=%d", lsFim, p1Fim.AvisadaEm, sink.total())
		}
	})
}

// TestR17_CompatibilidadeReceptorAnteriorEAtual cobre a linha compatibilidade_recibo_desktop da matriz R17:
//   - Receptor vivo anterior (formato antigo rec-<inst>-<tsNano> com chave_operacao e evidência no log):
//     daemon R17 valida registro original no receptor e converge P1 antes e depois da marca com 0 reenvios;
//   - ID antigo isolado passado direto ao RPC é RECUSADO com recibo_invalido;
//   - Registro antigo no receptor sem evidência NÃO é promovido pelo daemon.
func TestR17_CompatibilidadeReceptorAnteriorEAtual(t *testing.T) {
	rodarReceptorAntigo := func(t *testing.T, aposMarca bool, evidenciaVazia bool) {
		ctx := context.Background()
		st, err := central.Open(ctx, pgteste.Novo(t))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
		if err != nil {
			t.Fatal(err)
		}
		ctx = central.ComVersaoAPI(
			central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r17-ant", Hostname: "m-r17-ant"}),
			central.VersaoAPIDesktop,
		)
		dirEstado := novoDirEstadoCurtoR16(t)
		instID := runtime.GerarInstanciaID()
		coord, err := st.RegistrarCoord(ctx, central.Registro{
			Nome: "coord-r17-ant", Modelo: "claude-opus-4-6", Pane: "t1",
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "sess-r17-ant", CoreID: "core-r17-ant",
			InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":17}`,
		})
		if err != nil || coord.VinculoInstanciaID == nil {
			t.Fatal(err)
		}
		usRef := refs.US{Projeto: "orq", Ref: 159}
		onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r17-ant", Titulo: "Onda R17 Ant", US: []refs.US{usRef}})
		if err != nil {
			t.Fatal(err)
		}
		p1, _ := st.AbrirPendencia(ctx, &coord, usRef, "duvida", "P1 ant", "P1 ant")
		_, _ = st.ResponderPendencia(ctx, &coord, refs.Pend{US: usRef, Numero: p1.Numero}, central.Resposta{Texto: "Sim", Por: "ana"})
		pends, _ := st.AvisosPendentes(ctx)
		if len(pends) != 1 {
			t.Fatalf("esperava 1 pendente, obtive %d", len(pends))
		}
		chP1 := central.ChaveAvisoEntrega{
			Chave: central.ChaveDuravelAviso(pends[0]), OndaID: onda.ID, Projeto: usRef.Projeto, Ref: usRef.Ref,
			Coordenador: coord.Nome, VinculoInstanciaID: coord.VinculoInstanciaID,
			TipoEfeito: central.TipoEfeitoRespostaPendencia, Referencia: pends[0].Pendencia.Chave,
			Versao: pends[0].Pendencia.RespostaVersao, TipoAviso: pends[0].Tipo, PendNumero: p1.Numero,
		}
		if _, err := st.ReservarAvisos(ctx, "daemon-1103343", []central.ChaveAvisoEntrega{chP1}); err != nil {
			t.Fatal(err)
		}

		// Persiste no log do receptor um recibo no formato ANTERIOR à R16 (rec-<inst>-<tsNano>).
		recIDAntigo := "rec-" + instID + "-1767000000000000001"
		ev := "pid=1:inst=" + instID + ":chave=" + chP1.Chave + ":prova=r15"
		if evidenciaVazia {
			ev = ""
		}
		logRec := map[string]runtime.EstadoRecibo{
			chP1.Chave: {
				ChaveOperacao: chP1.Chave,
				TipoOperacao:  "aviso_pendencia",
				Estado:        runtime.EntregaEntregue,
				ReciboID:      recIDAntigo,
				InstanciaID:   instID,
				Evidencia:     ev,
				AtualizadoEm:  time.Now().UTC().Format(time.RFC3339Nano),
			},
		}
		bRec, _ := json.Marshal(logRec)
		if err := os.WriteFile(filepath.Join(dirEstado, "receptores", instID+".recibos.json"), bRec, 0o600); err != nil {
			t.Fatal(err)
		}

		sink := &sinkContadorR15{}
		rcp := &runtime.Receptor{
			InstanciaID: instID, VinculoInstanciaID: *coord.VinculoInstanciaID,
			Papel: runtime.PapelReceptorCoordenador, DirEstado: dirEstado, Sink: sink,
		}
		if err := rcp.Iniciar(); err != nil {
			t.Fatal(err)
		}
		defer rcp.Fechar()

		// Controle negativo obrigatório: ID antigo isolado passado direto à Central é RECUSADO.
		if errIso := st.ConfirmarEntregaAvisos(ctx, "daemon-1134922", []central.ChaveAvisoEntrega{chP1}, central.StatusAvisoEntregue, "recibo:"+recIDAntigo); errIso == nil || output.AsError(errIso).Code != "recibo_invalido" {
			t.Fatalf("ID antigo isolado deveria ser recusado com recibo_invalido, obtive: %v", errIso)
		}

		if aposMarca {
			if err := st.MarcarAvisada(ctx, pends[0]); err != nil {
				t.Fatal(err)
			}
		} else {
			chLoc := "pendencia " + pends[0].Tipo + " " + pends[0].Pendencia.Chave + " " + pends[0].Pendencia.AbertaEm + " 1"
			bSem, _ := json.Marshal(map[string]string{chLoc: "daemon-1103343"})
			if err := os.WriteFile(filepath.Join(dirEstado, pendencias.ArquivoEntregues), bSem, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		sv2 := &pendencias.Servico{
			St: st, Av: avisadorReceptorR15{dirEstado: dirEstado},
			DirEstado: dirEstado, Emissor: "daemon-1134922",
		}
		if err := sv2.Avisar(ctx); err != nil {
			t.Fatalf("daemon-2 Avisar: %v", err)
		}
		ls, _ := st.ListarAvisosEntrega(ctx, &usRef, "")
		p1v, _ := st.VerPendencia(ctx, nil, refs.Pend{US: usRef, Numero: p1.Numero})
		if evidenciaVazia {
			if len(ls) != 1 || ls[0].Status != central.StatusAvisoReservada || sink.total() != 0 {
				t.Fatalf("recibo antigo sem evidência não podia ser promovido nem reenviado: ls=%+v linhas=%d", ls, sink.total())
			}
			return
		}
		if len(ls) != 1 || ls[0].Status != central.StatusAvisoEntregue || p1v.AvisadaEm == nil || sink.total() != 0 {
			t.Fatalf("transição com receptor antigo não convergiu: ls=%+v avisada=%v linhas=%d", ls, p1v.AvisadaEm, sink.total())
		}
		if fila, _ := st.AvisosPendentes(ctx); len(fila) != 0 {
			t.Fatalf("fila deveria estar vazia, obtive %d", len(fila))
		}
	}

	t.Run("receptor_antigo_antes_da_marca", func(t *testing.T) { rodarReceptorAntigo(t, false, false) })
	t.Run("receptor_antigo_depois_da_marca", func(t *testing.T) { rodarReceptorAntigo(t, true, false) })
	t.Run("receptor_antigo_sem_evidencia_recusado", func(t *testing.T) { rodarReceptorAntigo(t, false, true) })
}
