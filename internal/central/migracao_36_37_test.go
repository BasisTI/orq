package central

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestMigracao36Para37PreservaDadosMainEAtivaHerdrCore comprova o upgrade real 36 -> 37
// (C5 R8 / parecer prévio): banco criado no schema 36 (main, com 0033_vigilancia .. 0036_validacao_variantes)
// com dados persistidos de coordenador, onda, US e classificação migra limpo para 37,
// preserva os dados e pisos 17/37, e impede escrita por binário anterior (schema 36).
func TestMigracao36Para37PreservaDadosMainEAtivaHerdrCore(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)

	// 1. Cria banco no schema 36 (estado exato da origin/main) e insere dados no formato da v36.
	st36, err := OpenCom(ctx, url, Opcoes{Migracoes: migracoesAte(t, 36)})
	if err != nil {
		t.Fatalf("abrir schema 36: %v", err)
	}
	v36, err := st36.Versoes(ctx)
	if err != nil || v36.Banco != 36 || v36.LeitorMinimo != 17 || v36.EscritorMinimo != 36 {
		t.Fatalf("versões schema 36 inesperadas: %+v err=%v", v36, err)
	}
	agora := "2026-12-27T19:00:00Z"
	cru(t, st36, `INSERT INTO coordenador (nome, pane_id, workspace_id, registrado_em) VALUES ('coord-main36', 'wA:p1', 'wA', '`+agora+`')`)
	cru(t, st36, `INSERT INTO onda (id, titulo, nome, coordenador, autorizacao_ate, ordem, criada_em) VALUES (1, 'Onda schema 36', 'onda-36', 'coord-main36', 'mr-pronta', 'estrita', '`+agora+`')`)
	cru(t, st36, `SELECT setval(pg_get_serial_sequence('onda', 'id'), 1, true)`)
	cru(t, st36, `INSERT INTO us (projeto, ref, onda_id, posicao, status, ciclo, atualizado_em) VALUES ('orq', 172, 1, 1, 'wait', 1, '`+agora+`')`)
	cru(t, st36, `INSERT INTO us_classificacao (projeto, ref, ciclo, dono_id, versao, onda_id, complexidade, fluxo, justificativa, origem, registrado_em) VALUES ('orq', 172, 1, '', 1, 1, 'alta', 'antecipado', 'validacao 36', 'orq-cli', '`+agora+`')`)
	_ = st36.Close()

	// 2. Migra para schema 37 (0037_runtime_herdr_core.sql).
	st37, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("migrar 36 -> 37: %v", err)
	}
	defer st37.Close()

	v37, err := st37.Versoes(ctx)
	if err != nil || v37.Banco != Schema() || v37.LeitorMinimo != 17 || v37.EscritorMinimo != 37 {
		t.Fatalf("versões schema atual inesperadas: %+v err=%v", v37, err)
	}

	// 3. Confirma preservação dos dados gravados na 36, tabelas de variantes da 36 e default runtime=herdr.
	oLida, err := st37.VerOnda(ctx, 1)
	if err != nil || oLida.Titulo != "Onda schema 36" || len(oLida.US) != 1 || oLida.US[0].Ref != 172 {
		t.Fatalf("onda da 36 não preservada na 37: %+v err=%v", oLida, err)
	}
	coords, err := st37.ListarCoords(ctx)
	if err != nil || len(coords) != 1 || coords[0].Runtime != RuntimeHerdr {
		t.Fatalf("coordenador legado inesperado pós-migração: %+v err=%v", coords, err)
	}
	u36 := refs.US{Projeto: "orq", Ref: 172}
	ctxUS, err := st37.ConsultarContexto(ctx, &coords[0], FiltroContexto{US: &u36})
	if err != nil || len(ctxUS.US) != 1 || !ctxUS.US[0].Classificacao.Presente {
		t.Fatalf("classificação da 36 não preservada na 37: %+v err=%v", ctxUS.US, err)
	}
	var cntVar int
	if err := st37.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_validacao_lote`).Scan(&cntVar); err != nil {
		t.Fatalf("tabela revisao_validacao_lote (0036) ausente após 36->37: %v", err)
	}

	// 4. Confirma que novo coordenador herdr-core cria vínculo imutável na 37.
	coHC, err := st37.RegistrarCoord(ctx, Registro{
		Nome:                "coord-hc37",
		Runtime:             RuntimeHerdrCore,
		CanalRuntime:        "sess-37",
		CoreID:              "core-37",
		Pane:                "t7",
		InstanciaReceptorID: "rcp-37",
	})
	if err != nil || coHC.VinculoInstanciaID == nil || *coHC.VinculoInstanciaID <= 0 {
		t.Fatalf("RegistrarCoord herdr-core na 37 falhou: %+v err=%v", coHC, err)
	}

	// 5. Binário anterior (schema 36) ainda lê (leitor-minimo 17), mas é impedido de escrever (escritor-minimo 37).
	legado36, err := OpenCom(ctx, url, Opcoes{Migracoes: migracoesAte(t, 36)})
	if err != nil {
		t.Fatalf("leitor schema 36 deveria abrir banco 37: %v", err)
	}
	defer legado36.Close()
	if _, err := legado36.VerOnda(ctx, 1); err != nil {
		t.Fatalf("leitor schema 36 deveria ler onda: %v", err)
	}
	if err := legado36.ConferirEscrita(ctx); codigo(err) != "banco_somente_leitura" {
		t.Fatalf("escritor schema 36 deveria ser recusado com banco_somente_leitura, veio: %v", err)
	}
}
