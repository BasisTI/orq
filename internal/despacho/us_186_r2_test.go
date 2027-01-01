package despacho_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
)

// Regressão Bloqueante R1 (transicao_recorrencia_tecnica):
// 3 devoluções técnicas da mesma classe/PR (R1, R2, R3). Na R3, com seletor e análise
// independente válida, ExecutarTransicao registra a intervenção diretamente sem estagio_incompativel,
// despacha o sucessor de outra família e preserva idempotência no replay.
func TestUS186R2TransicaoTerceiraOcorrenciaTrocaExecutorEReplay(t *testing.T) {
	ctx, st, c, o, u, raizes, _ := setupR5(t)
	pr := "https://github.com/BasisTI/orq/pull/186"
	sha := strings.Repeat("c", 40)

	// Reserva produtora e despacho de revisão da R3.
	resvRev, err := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{
		OndaID:           o.ID,
		US:               &u,
		Classe:           central.ClasseRevisor,
		Papel:            "revisao",
		Dono:             c.Nome,
		ChaveIdempotente: "resv-rev-r3",
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade revisão: %v", err)
	}
	cRev := contratoPadrao(u, "revisao", 3, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	if _, err := st.RegistrarDespacho(ctx, &c, resvRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 3, SHA: sha, PRURL: pr, VersaoEntrega: 1}); err != nil {
		t.Fatalf("RegistrarDespacho revisão: %v", err)
	}
	if _, err := st.RegistrarConferenciaDespacho(ctx, &c, resvRev.ID, cRev, central.IdentidadeObservada{PaneID: "wA:p19", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt"}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho revisão: %v", err)
	}

	// R1 e R2 técnicas já registradas na PR.
	for r := 1; r <= 2; r++ {
		if _, err := st.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{
			Rodada:      r,
			PRURL:       pr,
			ClasseCausa: "corrida_lock",
			Severidade:  "bloqueante",
			Variante:    "var-r" + string(rune('0'+r)),
			SHA:         &sha,
			Natureza:    central.NaturezaRecorrenciaTecnica,
		}); err != nil {
			t.Fatalf("registrar achado r%d: %v", r, err)
		}
	}
	relPath := filepath.Join(t.TempDir(), "revisao-r3.md")
	if err := os.WriteFile(relPath, []byte("# Revisão R3\nRodada: 3\nSHA: "+sha+"\nVeredito: devolvida\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  "model: claude-opus-4-6 medium",
		snapshot: despacho.HerdrSnapshot{
			Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}},
			Agents: []despacho.HerdrAgent{
				{Name: "tg-148_revisor", PaneID: "wA:p19", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: "sess-rev-3"},
				{Name: "tg-148_executor", PaneID: "wA:p20", WorkspaceID: "wA", Kind: "claude", Status: "idle", SessionID: "sess-esc-1"},
			},
		},
		estadoPorAg: map[string]despacho.EstadoAgenteHerdr{
			"tg-148_revisor":  {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p19", Sessao: "sess-rev-3"},
			"tg-148_executor": {Sinal: "idle", Agente: "tg-148_executor", Estado: "idle", Pane: "wA:p20", Sessao: "sess-esc-1"},
		},
	}
	envios := 0
	h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
		envios++
		return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
	}

	seletor := &fakeSeletor{
		fn: func(req despacho.PedidoSeletor) (central.ContratoDespacho, error) {
			if req.Papel == "revisao" {
				return contratoPadrao(u, "revisao", req.Rodada, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini", "claude"}), nil
			}
			return contratoPadrao(u, "implementacao", req.Rodada, sha, "claude", "claude-opus-4-6", "claude", "medium", []string{"gemini"}), nil
		},
	}
	ad := despacho.Adaptadores{
		Herdr: h,
		Git:   &fakeGit{headSHA: sha, branch: "TG-148"},
		Forja: &fakeForja{pr: despacho.EstadoPRForja{PRURL: pr, Estado: "open", HeadSHA: sha}},
		Validador: &fakeValidador{res: despacho.RelatorioValidado{
			Valido:   true,
			Arquivo:  relPath,
			SHA:      sha,
			Rodada:   3,
			Veredito: "devolvida",
			Achados:  &central.AchadosRevisao{Bloqueante: 1},
			PRURL:    pr,
		}},
		Seletor: seletor,
	}

	opts := despacho.OpcoesTransicao{
		US:                      u,
		OndaID:                  o.ID,
		Rodada:                  3,
		OrigemEtapa:             "revisao",
		PRURL:                   pr,
		SHA:                     sha,
		RelatorioArquivo:        relPath,
		ReservaProdutoraID:      &resvRev.ID,
		ReservaProdutoraGeracao: &resvRev.Geracao,
		AgenteProdutor:          "tg-148_revisor",
		PaneProdutor:            "wA:p19",
		WorkspaceID:             "wA",
		PromptSucessorTexto:     "Corrija corrida_lock na R3 com novo executor",
		RaizesLimpeza:           raizes,
		RepoDir:                 t.TempDir(),
		WorktreeDir:             filepath.Join(t.TempDir(), "wt"),
		Branch:                  "TG-148",
		TitularExecucao:         "coord-r3",
		ModoAutonomo:            true,
		ConfigOrquestrador:      "/tmp/orq-config-teste.toml",
		ModeloProdutor:          "gpt-6.3-astra",
		FamiliaProdutor:         "gpt",
		ExecutoresDeltaModelos:  []string{"gemini-4-neon-medium"},
		ExecutoresDeltaFamilias: []string{"gemini"},
		AnaliseIndependente:     "Causa: contenção na trava de escrita; Efeito: falha de confirmação em concorrência; Controles: teste isolado com -race e verificação de estado durável.",
		AchadosLista: []despacho.AchadoEstruturado{
			{
				ClasseCausa: "corrida_lock",
				Severidade:  "bloqueante",
				Variante:    "var-r3",
				Natureza:    central.NaturezaRecorrenciaTecnica,
			},
		},
	}

	res1, err := despacho.ExecutarTransicao(ctx, st, &c, ad, opts)
	if err != nil {
		t.Fatalf("ExecutarTransicao R3 falhou: %v", err)
	}
	if res1.AcaoRecorrencia != central.AcaoClasseTrocarExecutor {
		t.Fatalf("AcaoRecorrencia = %q, queria %q", res1.AcaoRecorrencia, central.AcaoClasseTrocarExecutor)
	}
	if res1.EstadoFinal != central.TransicaoConcluida || res1.Sucessor == nil {
		t.Fatalf("esperava transição concluída com sucessor despachado, veio estado=%q motivo=%q sucessor=%v", res1.EstadoFinal, res1.Motivo, res1.Sucessor)
	}
	if envios != 1 {
		t.Fatalf("esperava 1 envio ao sucessor, houve %d", envios)
	}

	// Confere que o episódio na Central avançou para analise_independente/troca_executor na rodada 3.
	rec, err := st.ConsultarRecorrencia(ctx, &c, central.FiltroRecorrencia{US: &u, PRURL: pr})
	if err != nil || len(rec.Decisoes) != 1 {
		t.Fatalf("ConsultarRecorrencia: %v (decisões=%d)", err, len(rec.Decisoes))
	}
	if rec.Decisoes[0].Estagio != central.EstagioAnaliseIndependente && rec.Decisoes[0].Estagio != central.EstagioTrocaExecutor {
		t.Fatalf("estágio inesperado após escalada R3: %q", rec.Decisoes[0].Estagio)
	}

	// Replay idempotente da mesma transição na R3 não duplica envio nem falha.
	res2, err := despacho.ExecutarTransicao(ctx, st, &c, ad, opts)
	if err != nil {
		t.Fatalf("replay ExecutarTransicao R3 falhou: %v", err)
	}
	if res2.EstadoFinal != central.TransicaoConcluida {
		t.Fatalf("replay estado = %q, queria concluida", res2.EstadoFinal)
	}
	if envios != 1 {
		t.Fatalf("replay duplicou envio ao sucessor: envios=%d", envios)
	}
}
