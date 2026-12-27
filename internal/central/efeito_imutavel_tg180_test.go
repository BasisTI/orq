package central_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Testa a imutabilidade estrita de efeitos de identidade (`:identidade_hc`) e permissão de
// lançamento (`:lancamento_hc`), inclusive contra Liberar, preservando repetição idêntica
// e mantendo inalterada a semântica preexistente dos locks transitórios (US #180 R5).
func TestTG180_R5_EfeitoImutavelIdentidadeELancamentoPreservaLocksTransitorios(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-tg180-imut", Hostname: "m-tg180-imut"}),
		central.VersaoAPIDesktop,
	)

	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-imut", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-imut",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 180}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-imut", Titulo: "Onda Imut", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	titular := "titular-imut-1"

	for _, sufixo := range []string{"identidade_hc", "lancamento_hc"} {
		chave := "despacho:1:" + sufixo
		resOrig := `{"tentativa_id":"desp-1-r1-t1-abc","instancia_receptor_id":"rcp-1","core_id":"core-imut"}`
		resAlt := `{"tentativa_id":"desp-1-r1-t1-xyz","instancia_receptor_id":"rcp-2","core_id":"core-imut"}`

		// 1. Reivindica e conclui pela 1a vez.
		lk1, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID,
		})
		if err != nil || lk1.JaConcluido {
			t.Fatalf("%s 1a reivindicação: lk=%+v err=%v", sufixo, lk1, err)
		}
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resOrig,
		}); err != nil {
			t.Fatalf("%s 1a conclusão: %v", sufixo, err)
		}

		// 2. Repetição idêntica preserva o primeiro resultado sem erro.
		lkRep, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resOrig,
		})
		if err != nil || !lkRep.JaConcluido || lkRep.ResultadoJSON == nil || *lkRep.ResultadoJSON != resOrig {
			t.Fatalf("%s repetição idêntica deveria preservar resultado original: lk=%+v err=%v", sufixo, lkRep, err)
		}

		// 3. Sobrescrita com resultado diferente é recusada.
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resAlt,
		}); output.AsError(err).Code != "efeito_ja_concluido" {
			t.Fatalf("%s sobrescrita deveria falhar com efeito_ja_concluido, veio: %v", sufixo, err)
		}

		// 4. Remoção via Liberar=true é RECUSADA (efeito_imutavel) e preserva o resultado original!
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Liberar: true,
		}); output.AsError(err).Code != "efeito_imutavel" {
			t.Fatalf("%s Liberar=true deveria falhar com efeito_imutavel, veio: %v", sufixo, err)
		}

		// 5. Nova reivindicação ainda devolve JaConcluido=true com o MESMO resultado original.
		lkFim, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID,
		})
		if err != nil || !lkFim.JaConcluido || lkFim.ResultadoJSON == nil || *lkFim.ResultadoJSON != resOrig {
			t.Fatalf("%s deveria continuar concluído com o primeiro resultado: lk=%+v err=%v", sufixo, lkFim, err)
		}
	}

	// 6. Lock transitório comum (`:execucao`) preserva semântica preexistente, inclusive Liberar=true.
	chaveTrans := "despacho:1:execucao"
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID,
	}); err != nil {
		t.Fatalf("reivindicar lock transitório: %v", err)
	}
	if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID, Liberar: true,
	}); err != nil {
		t.Fatalf("Liberar=true em lock transitório deveria funcionar: %v", err)
	}
	// Após liberar, pode ser reivindicado novamente como não concluído.
	lkRe, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID,
	})
	if err != nil || lkRe.JaConcluido {
		t.Fatalf("reivindicar lock transitório após Liberar: lk=%+v err=%v", lkRe, err)
	}
}

// Valida a proteção R11 da marca interna `despacho:<id>:espera_explicita` (US #180 #510):
//   - ReivindicarEfeitoDespacho e ConcluirEfeitoDespacho (concluir, incerto, reconciliar, liberar)
//     recusam qualquer chave `:espera_explicita` após normalização (`efeito_reservado_interno`);
//   - dado inválido preexistente na tabela (estado != concluido, despacho_id nulo/divergente ou
//     resultado_json inválido) NÃO dispara espera sozinho e NÃO impede wait legítimo (saneado via
//     ON CONFLICT DO UPDATE);
//   - isolamento entre tentativas: marca do despacho 1 não afeta despacho 2.
func TestTG180_R11_MarcaEsperaExplicitaInternaImutavelESaneamento(t *testing.T) {
	ctx := context.Background()
	dsn := pgteste.Novo(t)
	st, err := central.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	agora := time.Now().UTC()
	st.Now = func() time.Time { return agora }
	dbRaw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer dbRaw.Close()

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-tg180-r11", Hostname: "m-tg180-r11"}),
		central.VersaoAPIDesktop,
	)

	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r11", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-r11",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 180}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-r11", Titulo: "Onda R11", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}

	abrirEnvio := func(chaveIdemp, titular string, rodada int) (central.DespachoExecucao, string) {
		t.Helper()
		res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao", ChaveIdempotente: "res-" + chaveIdemp,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade %s: %v", chaveIdemp, err)
		}
		pane := "t2"
		ag := "tg-180_executor"
		sess := "sess-" + chaveIdemp
		ctr := central.ContratoDespacho{
			VersaoContrato: "1.0", Politica: "separacao-familias-v1", HashPolitica: "sha256:r11",
			Status: "selecionado", Onda: fmt.Sprint(onda.ID), Projeto: "orq", US: "TG-180",
			Papel: "implementacao", Rodada: rodada, SHA: "1111111111111111111111111111111111111111",
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta"},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"},
		}
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res.ID, ctr, central.IdentidadeObservada{
			PaneID: pane, Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium",
		}); err != nil {
			t.Fatalf("RegistrarConferenciaDespacho %s: %v", chaveIdemp, err)
		}
		var dcID int64
		if err := dbRaw.QueryRowContext(ctx, `SELECT id FROM despacho_controle WHERE reserva_id = $1 ORDER BY id DESC LIMIT 1`, res.ID).Scan(&dcID); err != nil {
			t.Fatalf("consultar despacho_controle %s: %v", chaveIdemp, err)
		}
		ini, err := st.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
			ChaveIdempotente: chaveIdemp,
			Rodada:           rodada, Papel: "implementacao", Tentativa: 1,
			TitularExecucao: titular, ReservaID: res.ID, ReservaGeracao: res.Geracao,
			DespachoControleID: &dcID,
			ModeloEsperado:     "gpt-6.3-astra", FamiliaEsperada: "gpt",
		})
		if err != nil {
			t.Fatalf("IniciarDespachoExecucao %s: %v", chaveIdemp, err)
		}
		if _, err := st.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
			ID: ini.Execucao.ID, TitularExecucao: titular, ReservaGeracao: res.Geracao,
			PaneID: &pane, AgenteNome: &ag, SessaoID: &sess,
		}); err != nil {
			t.Fatalf("VincularDestinoDespacho %s: %v", chaveIdemp, err)
		}
		if _, err := st.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
			ID: ini.Execucao.ID, TitularExecucao: titular, ReservaGeracao: res.Geracao,
			Estado: central.DespachoProntoParaEnvio,
		}); err != nil {
			t.Fatalf("AtualizarDespachoExecucao(pronto_para_envio) %s: %v", chaveIdemp, err)
		}
		env, err := st.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
			ID: ini.Execucao.ID, TitularExecucao: titular, ReservaGeracao: res.Geracao,
			PaneID: pane, AgenteNome: ag, SessaoID: sess,
		})
		if err != nil {
			t.Fatalf("ReivindicarEnvioDespacho %s: %v", chaveIdemp, err)
		}
		return env.Execucao, env.TokenEnvio
	}

	// 1. Recusa todos os caminhos genéricos após normalização (espaços, maiúsculas, Reconciliar, Concluir, Liberar).
	d1, tok1 := abrirEnvio("r11-d1", "tit-r11-1", 1)
	chaveD1 := fmt.Sprintf("despacho:%d:espera_explicita", d1.ID)
	for _, ch := range []string{chaveD1, "  " + chaveD1 + "  ", fmt.Sprintf("DESPACHO:%d:ESPERA_EXPLICITA", d1.ID)} {
		for _, rec := range []bool{false, true} {
			if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
				Chave: ch, Titular: "tit-r11-1", DespachoID: &d1.ID, Reconciliar: rec,
			}); output.AsError(err).Code != "efeito_reservado_interno" {
				t.Fatalf("ReivindicarEfeitoDespacho(%q, rec=%t) deveria falhar com efeito_reservado_interno, veio: %v", ch, rec, err)
			}
		}
		for _, lib := range []bool{false, true} {
			for _, est := range []string{central.EfeitoConcluido, central.EfeitoIncerto} {
				if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
					Chave: ch, Titular: "tit-r11-1", DespachoID: &d1.ID, Estado: est, Liberar: lib,
				}); output.AsError(err).Code != "efeito_reservado_interno" {
					t.Fatalf("ConcluirEfeitoDespacho(%q, est=%s, lib=%t) deveria falhar com efeito_reservado_interno, veio: %v", ch, est, lib, err)
				}
			}
		}
	}

	// 2. Dado inválido preexistente NÃO dispara espera sozinho (ConfirmarEnvioDespacho projeta para exec).
	if _, err := dbRaw.ExecContext(ctx, `
		INSERT INTO despacho_efeito_lock (chave, titular, despacho_id, estado, resultado_json, vence_em, atualizado_em)
		VALUES ($1, 'invasor', $2, 'em_andamento', '{"origem":"forjada"}', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		chaveD1, d1.ID); err != nil {
		t.Fatalf("injetar dado inválido preexistente: %v", err)
	}
	if _, err := st.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: d1.ID, TitularExecucao: "tit-r11-1", TokenEnvio: tok1, Resultado: "entregue", ConfirmacaoAtomica: true,
	}); err != nil {
		t.Fatalf("ConfirmarEnvioDespacho d1: %v", err)
	}
	_, uPos1, err := st.LocalizarUS(ctx, &coord, u)
	if err != nil {
		t.Fatal(err)
	}
	if uPos1.Status != "exec" {
		t.Fatalf("dado inválido preexistente não podia disparar espera sozinho: esperado exec, veio %s", uPos1.Status)
	}

	// Volta para wait e libera reserva de d1 para abrir segunda tentativa d2.
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "wait"}); err != nil {
		t.Fatal(err)
	}
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: *d1.ReservaID, Geracao: *d1.ReservaGeracao, Motivo: "troca_r11",
		PaneVerificado: &central.PaneVerificado{
			PaneID: "t2", Status: "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      *d1.ReservaGeracao,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Dado inválido preexistente NÃO impede wait legítimo (saneado via ON CONFLICT DO UPDATE).
	d2, tok2 := abrirEnvio("r11-d2", "tit-r11-2", 2)
	chaveD2 := fmt.Sprintf("despacho:%d:espera_explicita", d2.ID)
	if _, err := dbRaw.ExecContext(ctx, `
		INSERT INTO despacho_efeito_lock (chave, titular, despacho_id, estado, resultado_json, vence_em, atualizado_em)
		VALUES ($1, 'invasor', NULL, 'em_andamento', '{"origem":"invalida"}', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		chaveD2); err != nil {
		t.Fatalf("injetar dado inválido preexistente d2: %v", err)
	}
	if _, alt, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{
		Status: "wait", ReservaID: d2.ReservaID, Geracao: d2.ReservaGeracao,
	}); err != nil || alt {
		t.Fatalf("wait legítimo sobre dado inválido preexistente: alt=%t err=%v", alt, err)
	}
	// Tentativa de liberar a marca saneada via ConcluirEfeitoDespacho é recusada.
	if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveD2, Titular: "tit-r11-2", DespachoID: &d2.ID, Liberar: true,
	}); output.AsError(err).Code != "efeito_reservado_interno" {
		t.Fatalf("Liberar=true após wait legítimo deveria falhar com efeito_reservado_interno, veio: %v", err)
	}
	if _, err := st.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: d2.ID, TitularExecucao: "tit-r11-2", TokenEnvio: tok2, Resultado: "entregue", ConfirmacaoAtomica: true,
	}); err != nil {
		t.Fatalf("ConfirmarEnvioDespacho d2: %v", err)
	}
	_, uPos2, err := st.LocalizarUS(ctx, &coord, u)
	if err != nil {
		t.Fatal(err)
	}
	if uPos2.Status != "wait" {
		t.Fatalf("wait legítimo deveria ter saneado dado inválido e preservado wait, veio %s", uPos2.Status)
	}

	// 4. Isolamento entre tentativas: d3 (novo despacho) não herda espera_explicita de d2!
	agora = agora.Add(2 * time.Second)
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
		ID: *d2.ReservaID, Geracao: *d2.ReservaGeracao, Motivo: "troca_r11_d3",
		PaneVerificado: &central.PaneVerificado{
			PaneID: "t2", Status: "done",
			VerificadoEm: agora.Format(time.RFC3339Nano),
			Geracao:      *d2.ReservaGeracao,
		},
	}); err != nil {
		t.Fatal(err)
	}
	d3, tok3 := abrirEnvio("r11-d3", "tit-r11-3", 3)
	if _, err := st.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: d3.ID, TitularExecucao: "tit-r11-3", TokenEnvio: tok3, Resultado: "entregue", ConfirmacaoAtomica: true,
	}); err != nil {
		t.Fatalf("ConfirmarEnvioDespacho d3: %v", err)
	}
	_, uPos3, err := st.LocalizarUS(ctx, &coord, u)
	if err != nil {
		t.Fatal(err)
	}
	if uPos3.Status != "exec" {
		t.Fatalf("nova tentativa d3 não podia herdar espera_explicita de d2: esperado exec, veio %s", uPos3.Status)
	}
}
