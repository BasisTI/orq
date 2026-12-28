package despacho_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type herdrEstadoInterceptado struct {
	*fakeHerdr
	fn func(ctx context.Context, nome string, base despacho.EstadoAgenteHerdr, err error) (despacho.EstadoAgenteHerdr, error)
}

func (h herdrEstadoInterceptado) EstadoAgente(ctx context.Context, nome string) (despacho.EstadoAgenteHerdr, error) {
	est, err := h.fakeHerdr.EstadoAgente(ctx, nome)
	if h.fn != nil {
		return h.fn(ctx, nome, est, err)
	}
	return est, err
}

func consultarUnicoDespacho(t *testing.T, ctx context.Context, st api.Central, c *central.Coordenador, u refs.US) central.DespachoExecucao {
	t.Helper()
	ds, err := st.ConsultarDespachoExecucao(ctx, c, central.FiltroDespachoExecucao{US: &u})
	if err != nil || len(ds) != 1 {
		t.Fatalf("esperava 1 despacho para %s, veio len=%d err=%v", u.Chave(), len(ds), err)
	}
	return ds[0]
}

func derefTestStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// B3 (R8) — Cenário 1 adicional: estados inconsistentes persistidos (efeito vinculo_sessao
// concluído sem sessão, ou reserva e execução com painéis contraditórios) bloqueiam adoção
// automática de outra sessão e impedem qualquer envio indevido.
func TestR8B3EstadosInconsistentesBloqueiamAdocaoAutomatica(t *testing.T) {
	sha := strings.Repeat("a", 40)

	t.Run("efeito_vinculo_concluido_sem_sessao", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		// Cria agente em wA:p9 sem sessão para fixar apenas o painel esperado, depois conclui
		// artificialmente o efeito vinculo_sessao sem gravar sessao_id (estado inconsistente).
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: ""}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: ""}}
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "sessao_ausente") {
			t.Fatalf("preparação sem sessão: esperava sessao_ausente, veio %v", err)
		}
		d := consultarUnicoDespacho(t, ctx, st, &c, u)
		if derefTestStr(d.PaneID) != "wA:p9" || d.SessaoID != nil {
			t.Fatalf("esperava pane wA:p9 e sessão nil, veio pane=%q sess=%v", derefTestStr(d.PaneID), d.SessaoID)
		}
		chaveVinc := "despacho:1:vinculo_sessao"
		if _, err := st.ReivindicarEfeitoDespacho(ctx, &c, central.PedidoEfeitoDespacho{Chave: chaveVinc, Titular: "fixo", DespachoID: &d.ID}); err != nil {
			t.Fatalf("reivindicar vinculo_sessao: %v", err)
		}
		if _, err := st.ConcluirEfeitoDespacho(ctx, &c, central.PedidoEfeitoDespacho{Chave: chaveVinc, Titular: "fixo", DespachoID: &d.ID, Estado: central.EfeitoConcluido}); err != nil {
			t.Fatalf("concluir vinculo_sessao: %v", err)
		}

		// Agora surge sessão B: tanto ExecutarDespacho quanto VincularDestinoDespacho e ReivindicarEnvioDespacho devem bloquear!
		h.snapshot.Agents[0].SessionID = "B"
		h.estadoPorAg["tg-148_revisor"] = despacho.EstadoAgenteHerdr{Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "B"}
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "vinculo_sessao_inconsistente") {
			t.Fatalf("ExecutarDespacho deveria recusar vinculo_sessao_inconsistente, veio %v", err)
		}
		sessB := "B"
		if _, err := st.VincularDestinoDespacho(ctx, &c, u, central.PedidoVinculoDestinoDespacho{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao, SessaoID: &sessB,
		}); err == nil || !strings.Contains(err.Error(), "vinculo_sessao_inconsistente") {
			t.Fatalf("VincularDestinoDespacho deveria recusar vinculo_sessao_inconsistente, veio %v", err)
		}
		if _, err := st.AtualizarDespachoExecucao(ctx, &c, u, central.AtualizacaoDespachoExecucao{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
		}); err == nil || !strings.Contains(err.Error(), "vinculo_sessao_inconsistente") {
			t.Fatalf("AtualizarDespachoExecucao(pronto_para_envio) deveria recusar vinculo_sessao_inconsistente, veio %v", err)
		}
		if h.prompts.Load() != 0 {
			t.Fatalf("nenhum prompt pode ser enviado em estado inconsistente, teve %d", h.prompts.Load())
		}
		dFinal := consultarUnicoDespacho(t, ctx, st, &c, u)
		if dFinal.SessaoID != nil {
			t.Fatalf("sessão não pode ter sido adotada automaticamente, veio %q", *dFinal.SessaoID)
		}
	})

	t.Run("reserva_e_execucao_com_paineis_contraditorios", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"

		// Reserva sem pane ainda; vincula wA:p9 no despacho via VincularDestinoDespacho e depois
		// vincula wA:p10 na reserva (simulando contradição legada entre reserva e execução).
		res, err := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{
			OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
			AutorizacaoRequerida: "mr-pronta", Dono: c.Nome,
			ChaveIdempotente: "res:1:orq/148:r1:revisao:t1", Worktree: opts.WorktreeDir, TTLMS: 300000,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade: %v", err)
		}
		ctrl, err := st.RegistrarDespacho(ctx, &c, res.ID, opts.Contrato, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha})
		if err != nil {
			t.Fatalf("RegistrarDespacho: %v", err)
		}
		ini, err := st.IniciarDespachoExecucao(ctx, &c, u, central.PedidoIniciarDespacho{
			Rodada: 1, Papel: "revisao", Tentativa: 1, TitularExecucao: "fixo",
			ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoControleID: &ctrl.ID,
			SHA: sha, PoliticaHash: opts.Contrato.HashPolitica, EscopoContrato: "mr-pronta",
			ModeloEsperado: "gpt-6.3-astra", FamiliaEsperada: "gpt",
		})
		if err != nil {
			t.Fatalf("IniciarDespachoExecucao: %v", err)
		}
		p9, ws, ag := "wA:p9", "wA", "tg-148_revisor"
		if _, err := st.VincularDestinoDespacho(ctx, &c, u, central.PedidoVinculoDestinoDespacho{
			ID: ini.Execucao.ID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
			WorkspaceID: &ws, PaneID: &p9, AgenteNome: &ag,
		}); err != nil {
			t.Fatalf("VincularDestinoDespacho p9: %v", err)
		}
		p10 := "wA:p10"
		if _, err := st.RenovarReserva(ctx, &c, central.PedidoRenovacao{
			ID: res.ID, Dono: c.Nome, Geracao: res.Geracao, PaneID: &p10, TTLMS: 300000,
		}); err != nil {
			t.Fatalf("RenovarReserva p10: %v", err)
		}

		// Contradição reserva=wA:p10 vs despacho=wA:p9 deve bloquear VincularDestinoDespacho, pronto_para_envio e ExecutarDespacho.
		sessA := "A"
		if _, err := st.VincularDestinoDespacho(ctx, &c, u, central.PedidoVinculoDestinoDespacho{
			ID: ini.Execucao.ID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, SessaoID: &sessA,
		}); err == nil || !strings.Contains(err.Error(), "destino_inconsistente") {
			t.Fatalf("VincularDestinoDespacho deveria recusar destino_inconsistente, veio %v", err)
		}
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}, {ID: "wA:p10", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: "A"}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A"}}
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "destino_inconsistente") {
			t.Fatalf("ExecutarDespacho deveria recusar destino_inconsistente, veio %v", err)
		}
		if h.prompts.Load() != 0 {
			t.Fatalf("nenhum prompt pode ser enviado com painéis contraditórios, teve %d", h.prompts.Load())
		}
	})
}

// B3 (R8) — Cenário 2: início em p10, primeiro estado divergente em p9 (sessão B) e retorno em p10;
// além da reutilização em p9 sem sessão no snapshot com leitura divergente em p10 e retorno válido em p9.
// O painel divergente nunca se torna destino; há exatamente um envio no retorno válido ao painel esperado.
func TestR8B3PainelEsperadoSeparadoDaSessaoObservada(t *testing.T) {
	sha := strings.Repeat("a", 40)

	t.Run("inicio_p10_primeiro_estado_p9_retorno_p10", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		var enviadas []string
		h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
			enviadas = append(enviadas, s)
			return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
		}

		// Chamada 0: StartAgente cria em wA:p10, mas a primeira leitura de EstadoAgente responde wA:p9 / B.
		ad0 := despacho.Adaptadores{
			Herdr: herdrEstadoInterceptado{fakeHerdr: h, fn: func(_ context.Context, _ string, base despacho.EstadoAgenteHerdr, err error) (despacho.EstadoAgenteHerdr, error) {
				base.Pane = "wA:p9"
				base.Sessao = "B"
				return base, err
			}},
			Git: &fakeGit{headSHA: sha, branch: "TG-148"},
		}
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad0, opts); err == nil || !strings.Contains(err.Error(), "pane_divergente") {
			t.Fatalf("chamada 0: esperava pane_divergente, veio %v", err)
		}
		d0 := consultarUnicoDespacho(t, ctx, st, &c, u)
		if d0.Estado != central.DespachoFalhaParcial || derefTestStr(d0.PaneID) != "wA:p10" || d0.SessaoID != nil {
			t.Fatalf("chamada 0: esperava falha_parcial com pane wA:p10 e sessão nil; veio estado=%s pane=%q sess=%v", d0.Estado, derefTestStr(d0.PaneID), d0.SessaoID)
		}
		rs, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: o.ID})
		if err != nil || len(rs) != 1 || derefTestStr(rs[0].PaneID) != "wA:p10" {
			t.Fatalf("reserva deveria manter pane wA:p10, veio %+v err=%v", rs, err)
		}
		if h.prompts.Load() != 0 {
			t.Fatalf("zero envios esperados na divergência, teve %d", h.prompts.Load())
		}

		// Chamada 1: leitura com pane omitido ("") antes de fixar sessão também é recusada preservando wA:p10.
		h.snapshot.Agents[0].SessionID = ""
		adOmit := despacho.Adaptadores{
			Herdr: herdrEstadoInterceptado{fakeHerdr: h, fn: func(_ context.Context, _ string, base despacho.EstadoAgenteHerdr, err error) (despacho.EstadoAgenteHerdr, error) {
				base.Pane = ""
				base.Sessao = "B"
				return base, err
			}},
			Git: &fakeGit{headSHA: sha, branch: "TG-148"},
		}
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, adOmit, opts); err == nil || !strings.Contains(err.Error(), "pane_nao_confirmado") {
			t.Fatalf("chamada pane omitido: esperava pane_nao_confirmado, veio %v", err)
		}
		dOmit := consultarUnicoDespacho(t, ctx, st, &c, u)
		if derefTestStr(dOmit.PaneID) != "wA:p10" || dOmit.SessaoID != nil || h.prompts.Load() != 0 {
			t.Fatalf("pane omitido contaminou destino: pane=%q sess=%v prompts=%d", derefTestStr(dOmit.PaneID), dOmit.SessaoID, h.prompts.Load())
		}

		// Chamadas 2 e 3: retorno válido em wA:p10 envia uma única vez para a sessão de wA:p10 e replay não duplica.
		sessEsperada := h.estadoPorAg["tg-148_revisor"].Sessao
		h.snapshot.Agents[0].SessionID = sessEsperada
		adOK := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		for i := 0; i < 2; i++ {
			res, err := despacho.ExecutarDespacho(ctx, st, &c, adOK, opts)
			if err != nil || !res.PromptEnviado {
				t.Fatalf("retorno válido #%d: res=%+v err=%v", i, res, err)
			}
		}
		dFinal := consultarUnicoDespacho(t, ctx, st, &c, u)
		if dFinal.Estado != central.DespachoEnviado || derefTestStr(dFinal.PaneID) != "wA:p10" || derefTestStr(dFinal.SessaoID) != sessEsperada {
			t.Fatalf("estado final inválido: estado=%s pane=%q sess=%q (esperada %q)", dFinal.Estado, derefTestStr(dFinal.PaneID), derefTestStr(dFinal.SessaoID), sessEsperada)
		}
		if len(enviadas) != 1 || enviadas[0] != sessEsperada {
			t.Fatalf("esperava 1 único envio para %q, veio %v", sessEsperada, enviadas)
		}
	})

	t.Run("reuso_p9_sem_sessao_leitura_p10_retorno_p9", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		var enviadas []string
		h.promptResp = func(a, _, s string) (despacho.ResultadoPromptHerdr, error) {
			enviadas = append(enviadas, s)
			return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: s}, nil
		}
		h.snapshot.Panes = []despacho.HerdrPane{
			{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir},
			{ID: "wA:p10", WorkspaceID: "wA", CWD: opts.WorktreeDir},
		}
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: ""}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p10", Sessao: "B"}}

		// 0: EstadoAgente responde wA:p10/B -> recusado, wA:p9 mantido, sessão continua nil.
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "pane_divergente") {
			t.Fatalf("passo 0: esperava pane_divergente, veio %v", err)
		}
		d0 := consultarUnicoDespacho(t, ctx, st, &c, u)
		if derefTestStr(d0.PaneID) != "wA:p9" || d0.SessaoID != nil || h.prompts.Load() != 0 {
			t.Fatalf("passo 0: pane=%q sess=%v prompts=%d", derefTestStr(d0.PaneID), d0.SessaoID, h.prompts.Load())
		}
		// 1: Snapshot também migra para wA:p10/B -> recusado, wA:p9 mantido, sessão nil.
		h.snapshot.Agents[0].PaneID = "wA:p10"
		h.snapshot.Agents[0].SessionID = "B"
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "pane_divergente") {
			t.Fatalf("passo 1: esperava pane_divergente, veio %v", err)
		}
		d1 := consultarUnicoDespacho(t, ctx, st, &c, u)
		if derefTestStr(d1.PaneID) != "wA:p9" || d1.SessaoID != nil || h.prompts.Load() != 0 {
			t.Fatalf("passo 1: pane=%q sess=%v prompts=%d", derefTestStr(d1.PaneID), d1.SessaoID, h.prompts.Load())
		}
		// 2 e 3: Retorno em wA:p9/A -> 1 envio a A e replay idempotente.
		h.snapshot.Agents[0].PaneID = "wA:p9"
		h.snapshot.Agents[0].SessionID = "A"
		h.estadoPorAg["tg-148_revisor"] = despacho.EstadoAgenteHerdr{Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A"}
		for i := 0; i < 2; i++ {
			res, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts)
			if err != nil || !res.PromptEnviado {
				t.Fatalf("retorno A #%d: res=%+v err=%v", i, res, err)
			}
		}
		dFinal := consultarUnicoDespacho(t, ctx, st, &c, u)
		if dFinal.Estado != central.DespachoEnviado || derefTestStr(dFinal.PaneID) != "wA:p9" || derefTestStr(dFinal.SessaoID) != "A" {
			t.Fatalf("estado final inválido: %+v", dFinal)
		}
		if len(enviadas) != 1 || enviadas[0] != "A" {
			t.Fatalf("esperava 1 envio a A, veio %v", enviadas)
		}
	})
}

// B3 (R8) — Cenário 3: campo omitido, vazio explícito, espaços, troca direta e repetição exata
// preservam o vínculo em TODAS as rotas de escrita (VincularDestinoDespacho, AtualizarDespachoExecucao
// inclusive erro/falha_parcial, ReivindicarEnvioDespacho e ConfirmarEnvioDespacho), inclusive via API HTTP.
func TestR8B3RotasDeEscritaPreservamVinculoEValidamRepresentacao(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	srvURL := apiteste.Servidor(t, banco)
	cli, err := api.Novo(srvURL, api.Opcoes{})
	if err != nil {
		t.Fatalf("api.Novo: %v", err)
	}
	coord, err := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-r8", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 148}
	onda, err := cli.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda R8 B3", Nome: "onda-r8-b3", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	sha := strings.Repeat("a", 40)
	res, err := cli.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		AutorizacaoRequerida: "mr-pronta", Dono: coord.Nome,
		ChaveIdempotente: "res-r8-b3-rotas", TTLMS: 300000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	contrato := contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	ctrl, err := cli.RegistrarDespacho(ctx, &coord, res.ID, contrato, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha})
	if err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	if _, err := cli.RegistrarConferenciaDespacho(ctx, &coord, res.ID, contrato, central.IdentidadeObservada{
		PaneID: "wA:p9", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho: %v", err)
	}
	ini, err := cli.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
		Rodada: 1, Papel: "revisao", Tentativa: 1, TitularExecucao: "fixo",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoControleID: &ctrl.ID,
		SHA: sha, PoliticaHash: contrato.HashPolitica, EscopoContrato: "mr-pronta",
		ModeloEsperado: "gpt-6.3-astra", FamiliaEsperada: "gpt",
	})
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao: %v", err)
	}
	dID := ini.Execucao.ID
	ptr := func(s string) *string { return &s }

	// 1. Atualização genérica NÃO pode definir destino ainda não vinculado.
	if _, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		EtapaAtual: "prep", Estado: central.DespachoPreparando, PaneID: ptr("wA:p9"),
	}); err == nil || !strings.Contains(err.Error(), "destino_somente_via_vinculo") {
		t.Fatalf("AtualizarDespachoExecucao não pode definir pane inicial: %v", err)
	}

	// 2. VincularDestinoDespacho: recusa sessão sem painel esperado, vazio, só espaços e espaços nas bordas.
	if _, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, SessaoID: ptr("A"),
	}); err == nil || !strings.Contains(err.Error(), "pane_ausente") {
		t.Fatalf("esperava pane_ausente ao vincular sessão sem painel, veio %v", err)
	}
	for _, ruim := range []string{"", "   ", " wA:p9", "wA:p9 ", " wA:p9 "} {
		if _, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
			ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: ptr(ruim),
		}); err == nil || !strings.Contains(err.Error(), "destino_invalido") {
			t.Fatalf("pane inválido %q aceito em VincularDestinoDespacho: %v", ruim, err)
		}
	}

	// Fixa primeiro o painel esperado (sem sessão) e valida na reserva.
	if _, err := cli.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: res.ID, Dono: coord.Nome, Geracao: res.Geracao, PaneID: ptr("wA:p9"), TTLMS: 300000,
	}); err != nil {
		t.Fatalf("RenovarReserva: %v", err)
	}
	d, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		WorkspaceID: ptr("wA"), PaneID: ptr("wA:p9"), AgenteNome: ptr("tg-148_revisor"),
	})
	if err != nil || derefTestStr(d.PaneID) != "wA:p9" || d.SessaoID != nil {
		t.Fatalf("vínculo de painel esperado: d=%+v err=%v", d, err)
	}
	// Vincula sessão A (omissão de pane mantém wA:p9).
	d, err = cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, SessaoID: ptr("A"),
	})
	if err != nil || derefTestStr(d.PaneID) != "wA:p9" || derefTestStr(d.SessaoID) != "A" {
		t.Fatalf("vínculo de sessão A: d=%+v err=%v", d, err)
	}
	// Repetição exata e omissão em VincularDestinoDespacho são idempotentes.
	if dRep, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		WorkspaceID: ptr("wA"), PaneID: ptr("wA:p9"), AgenteNome: ptr("tg-148_revisor"), SessaoID: ptr("A"),
	}); err != nil || derefTestStr(dRep.SessaoID) != "A" {
		t.Fatalf("repetição exata em VincularDestinoDespacho: %+v err=%v", dRep, err)
	}
	if dOm, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
	}); err != nil || derefTestStr(dOm.PaneID) != "wA:p9" || derefTestStr(dOm.SessaoID) != "A" {
		t.Fatalf("omissão em VincularDestinoDespacho: %+v err=%v", dOm, err)
	}
	// Vazio, espaços e troca direta recusados em VincularDestinoDespacho.
	for _, ruim := range []string{"", "   ", " A", "A "} {
		if _, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
			ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, SessaoID: ptr(ruim),
		}); err == nil || !strings.Contains(err.Error(), "destino_invalido") {
			t.Fatalf("VincularDestinoDespacho aceitou sessão inválida %q: %v", ruim, err)
		}
	}
	if _, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, SessaoID: ptr("B"),
	}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
		t.Fatalf("VincularDestinoDespacho aceitou troca direta A->B: %v", err)
	}
	if _, err := cli.VincularDestinoDespacho(ctx, &coord, u, central.PedidoVinculoDestinoDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: ptr("wA:p10"),
	}); err == nil || !strings.Contains(err.Error(), "pane_divergente") {
		t.Fatalf("VincularDestinoDespacho aceitou troca direta de pane: %v", err)
	}

	// 3. AtualizarDespachoExecucao (inclusive falha_parcial/erro): omissão e repetição exata preservam;
	// vazio, espaços e troca direta são recusados preservando A e wA:p9.
	for _, ruim := range []string{"", "   ", " A ", "A "} {
		if _, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
			ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
			EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial,
			SessaoID: ptr(ruim), MotivoErro: ptr("erro teste"),
		}); err == nil || !strings.Contains(err.Error(), "destino_invalido") {
			t.Fatalf("AtualizarDespachoExecucao aceitou sessão %q: %v", ruim, err)
		}
	}
	if _, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial,
		SessaoID: ptr("B"),
	}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
		t.Fatalf("AtualizarDespachoExecucao aceitou troca direta A->B: %v", err)
	}
	// Compatibilidade: repetição exata em erro e omissão em pronto_para_envio preservam A/wA:p9.
	if dErr, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial,
		WorkspaceID: ptr("wA"), PaneID: ptr("wA:p9"), AgenteNome: ptr("tg-148_revisor"), SessaoID: ptr("A"),
		MotivoErro: ptr("diagnostico"),
	}); err != nil || derefTestStr(dErr.SessaoID) != "A" || derefTestStr(dErr.PaneID) != "wA:p9" {
		t.Fatalf("repetição exata em falha_parcial: %+v err=%v", dErr, err)
	}
	if dPronto, err := cli.AtualizarDespachoExecucao(ctx, &coord, u, central.AtualizacaoDespachoExecucao{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err != nil || derefTestStr(dPronto.SessaoID) != "A" || derefTestStr(dPronto.PaneID) != "wA:p9" {
		t.Fatalf("omissão em pronto_para_envio: %+v err=%v", dPronto, err)
	}

	// 4. ReivindicarEnvioDespacho: exige identidade completa e sessão preenchida sem espaços.
	for _, ped := range []central.PedidoEnvioDespacho{
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "", SHA: sha},
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "   ", SHA: sha},
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: " A ", SHA: sha},
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "B", SHA: sha},
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p10", AgenteNome: "tg-148_revisor", SessaoID: "A", SHA: sha},
		{ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao, PaneID: "wA:p9", AgenteNome: "outro_agente", SessaoID: "A", SHA: sha},
	} {
		if _, err := cli.ReivindicarEnvioDespacho(ctx, &coord, u, ped); err == nil {
			t.Fatalf("ReivindicarEnvioDespacho aceitou destino inválido/divergente %+v", ped)
		}
	}
	reiv, err := cli.ReivindicarEnvioDespacho(ctx, &coord, u, central.PedidoEnvioDespacho{
		ID: dID, TitularExecucao: "fixo", ReservaGeracao: res.Geracao,
		PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "A", SHA: sha,
	})
	if err != nil || reiv.TokenEnvio == "" || derefTestStr(reiv.Execucao.SessaoID) != "A" {
		t.Fatalf("ReivindicarEnvioDespacho válido: %+v err=%v", reiv, err)
	}

	// 5. ConfirmarEnvioDespacho: recusa pré-envio com SessaoObservada="B" preserva "A" e registra evidência separadamente.
	dRec, err := cli.ConfirmarEnvioDespacho(ctx, &coord, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: dID, TitularExecucao: "fixo", TokenEnvio: reiv.TokenEnvio,
		Resultado: "recusado_pre_envio", Motivo: "recusado_sessao_divergente", SessaoObservada: "B",
	})
	if err != nil || dRec.Estado != central.DespachoFalhaParcial || derefTestStr(dRec.SessaoID) != "A" {
		t.Fatalf("recusa pré-envio não preservou A: %+v err=%v", dRec, err)
	}
	if !strings.Contains(derefTestStr(dRec.EvidenciaEntrega), `sessao_observada="B"`) {
		t.Fatalf("evidência deveria registrar sessao_observada separadamente, veio %q", derefTestStr(dRec.EvidenciaEntrega))
	}
}

// B3 (R8) — Cenário 4: confirmação divergente após possível transmissão preserva o destino
// original, sinaliza entrega_incerta com evidência separada e bloqueia qualquer reenvio automático.
func TestR8B3ConfirmacaoDivergenteAposPossivelTransmissao(t *testing.T) {
	sha := strings.Repeat("a", 40)

	t.Run("transporte_entregue_com_sessao_divergente", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, textoVisivel: "model: gpt-6.3-astra medium", snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: "A"}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A"}}
		// Transporte reporta entregue, mas com evidência de outra sessão ("B")!
		h.promptResp = func(a, _, _ string) (despacho.ResultadoPromptHerdr, error) {
			return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: a, Estado: "working", Sessao: "B"}, nil
		}

		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "entrega_incerta") {
			t.Fatalf("esperava entrega_incerta para confirmação divergente, veio %v", err)
		}
		d := consultarUnicoDespacho(t, ctx, st, &c, u)
		if d.Estado != central.DespachoEntregaIncerta || derefTestStr(d.SessaoID) != "A" || derefTestStr(d.PaneID) != "wA:p9" || d.EnviadoEm != nil {
			t.Fatalf("esperava entrega_incerta preservando A/wA:p9 sem enviado_em; veio %+v", d)
		}
		if !strings.Contains(derefTestStr(d.EvidenciaEntrega), "B") {
			t.Fatalf("evidência deveria guardar divergência B separadamente, veio %q", derefTestStr(d.EvidenciaEntrega))
		}
		if h.prompts.Load() != 1 {
			t.Fatalf("esperava exatamente 1 chamada ao transporte, teve %d", h.prompts.Load())
		}

		// Retomadas subsequentes (com A ou B) jamais reenviam automaticamente.
		for i := 0; i < 2; i++ {
			if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "entrega_incerta") {
				t.Fatalf("retomada #%d deveria manter entrega_incerta, veio %v", i, err)
			}
		}
		if h.prompts.Load() != 1 {
			t.Fatalf("houve novo envio automático após entrega_incerta: prompts=%d", h.prompts.Load())
		}
	})

	t.Run("store_confirmar_entregue_e_reconciliar_com_sessao_divergente", func(t *testing.T) {
		ctx, st, c, o, u, r, _ := setupR5(t)
		h := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}}}
		ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}}
		opts := despacho.OpcoesExecutar{US: u, OndaID: o.ID, Rodada: 1, Papel: "revisao", SHA: sha,
			Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
			WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PromptTexto: "Revise", RaizesLimpeza: r, TitularExecucao: "fixo"}
		opts.RepoDir = t.TempDir()
		opts.WorktreeDir = filepath.Join(opts.RepoDir, "wt")
		opts.Branch = "TG-148"
		h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: opts.WorktreeDir}}
		h.snapshot.Agents = []despacho.HerdrAgent{{Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA", Kind: "codex", Status: "idle", SessionID: "A"}}
		h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A"}}
		// Para em modelo_nao_observado já com vínculo A/wA:p9 gravado e contrato registrado.
		if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || !strings.Contains(err.Error(), "modelo_nao_observado") {
			t.Fatalf("preparação: esperava modelo_nao_observado, veio %v", err)
		}
		d := consultarUnicoDespacho(t, ctx, st, &c, u)
		if _, err := st.RegistrarConferenciaDespacho(ctx, &c, *d.ReservaID, opts.Contrato, central.IdentidadeObservada{
			PaneID: "wA:p9", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt",
		}); err != nil {
			t.Fatalf("RegistrarConferenciaDespacho: %v", err)
		}
		if _, err := st.AtualizarDespachoExecucao(ctx, &c, u, central.AtualizacaoDespachoExecucao{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
		}); err != nil {
			t.Fatalf("pronto_para_envio: %v", err)
		}
		reiv, err := st.ReivindicarEnvioDespacho(ctx, &c, u, central.PedidoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "A", SHA: sha,
		})
		if err != nil {
			t.Fatalf("ReivindicarEnvioDespacho: %v", err)
		}

		// Chamada direta a ConfirmarEnvioDespacho("entregue") com SessaoObservada="B" NUNCA sobrescreve A nem promove a enviado!
		inc, err := st.ConfirmarEnvioDespacho(ctx, &c, u, central.PedidoConfirmacaoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", TokenEnvio: reiv.TokenEnvio,
			Resultado: "entregue", Evidencia: "entregue:working", SessaoObservada: "B",
		})
		if err != nil {
			t.Fatalf("ConfirmarEnvioDespacho divergente deveria persistir entrega_incerta, erro=%v", err)
		}
		if inc.Estado != central.DespachoEntregaIncerta || derefTestStr(inc.SessaoID) != "A" || inc.EnviadoEm != nil {
			t.Fatalf("esperava entrega_incerta mantendo A sem enviado_em, veio %+v", inc)
		}
		if !strings.Contains(derefTestStr(inc.EvidenciaEntrega), `sessao_observada="B"`) {
			t.Fatalf("evidência divergente ausente: %q", derefTestStr(inc.EvidenciaEntrega))
		}
		// Nova reivindicação de envio bloqueada enquanto entrega_incerta.
		if _, err := st.ReivindicarEnvioDespacho(ctx, &c, u, central.PedidoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", ReservaGeracao: *d.ReservaGeracao,
			PaneID: "wA:p9", AgenteNome: "tg-148_revisor", SessaoID: "A", SHA: sha,
		}); err == nil || !strings.Contains(err.Error(), "envio_ja_reivindicado") {
			t.Fatalf("esperava envio_ja_reivindicado em entrega_incerta, veio %v", err)
		}
		// Retrocesso de entrega_incerta para recusado_pre_envio também é bloqueado.
		if _, err := st.ConfirmarEnvioDespacho(ctx, &c, u, central.PedidoConfirmacaoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", TokenEnvio: reiv.TokenEnvio,
			Resultado: "recusado_pre_envio", Motivo: "tentativa_retrocesso",
		}); err == nil || !strings.Contains(err.Error(), "entrega_incerta_exige_reconciliacao") {
			t.Fatalf("esperava recusa de retrocesso de entrega_incerta para recusado_pre_envio, veio %v", err)
		}
		// Reconciliação com sessão divergente ("B" ou espaços) é recusada mantendo entrega_incerta e A.
		for _, ruim := range []string{"B", "   ", " A "} {
			if _, err := st.ConfirmarEnvioDespacho(ctx, &c, u, central.PedidoConfirmacaoEnvioDespacho{
				ID: d.ID, TitularExecucao: "fixo", Resultado: "reconciliado",
				Evidencia: "log_agente", SessaoObservada: ruim,
			}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
				t.Fatalf("reconciliação com sessão %q deveria falhar com sessao_alterada, veio %v", ruim, err)
			}
		}
		// Reconciliação válida com sessão original "A" conclui preservando A.
		rec, err := st.ConfirmarEnvioDespacho(ctx, &c, u, central.PedidoConfirmacaoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", Resultado: "reconciliado",
			Evidencia: "log_confirmado_A", SessaoObservada: "A",
		})
		if err != nil || rec.Estado != central.DespachoEnviado || derefTestStr(rec.SessaoID) != "A" {
			t.Fatalf("reconciliação válida com A falhou: %+v err=%v", rec, err)
		}
		// Replay de confirmação em enviado com sessão divergente "B" é recusado.
		if _, err := st.ConfirmarEnvioDespacho(ctx, &c, u, central.PedidoConfirmacaoEnvioDespacho{
			ID: d.ID, TitularExecucao: "fixo", TokenEnvio: reiv.TokenEnvio,
			Resultado: "entregue", SessaoObservada: "B",
		}); err == nil || !strings.Contains(err.Error(), "sessao_alterada") {
			t.Fatalf("replay em enviado com sessão B deveria recusar sessao_alterada, veio %v", err)
		}
	})
}
