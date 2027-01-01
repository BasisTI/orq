package despacho_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
)

type storeErroRenovarR9 struct {
	*central.Store
	modo     string // "controle" | "antes" | "depois"
	disparou bool
}

func (w *storeErroRenovarR9) RenovarReserva(ctx context.Context, c *central.Coordenador, p central.PedidoRenovacao) (central.Reserva, error) {
	if p.PaneID == nil || w.modo == "controle" || w.disparou {
		return w.Store.RenovarReserva(ctx, c, p)
	}
	w.disparou = true
	if w.modo == "antes" {
		return central.Reserva{}, fmt.Errorf("store indisponível antes de renovar reserva %d", p.ID)
	}
	r, err := w.Store.RenovarReserva(ctx, c, p)
	if err != nil {
		return r, err
	}
	return central.Reserva{}, fmt.Errorf("resposta perdida após commit da renovação da reserva %d (pane %s)", r.ID, *r.PaneID)
}

// TestR9B3RenovarReservaErroPreservaSessaoOriginal garante que uma falha em RenovarReserva
// (antes da escrita ou após o commit com resposta perdida) entre a observação válida da sessão
// no snapshot e o envio nunca apaga nem libera o vínculo da sessão A nem permite adoção de B na
// retomada, preservando envio único a A no retorno e zero duplicação no replay.
func TestR9B3RenovarReservaErroPreservaSessaoOriginal(t *testing.T) {
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	for _, modo := range []string{"controle", "antes", "depois"} {
		t.Run("snapshot_A_erro_renovar_"+modo, func(t *testing.T) {
			ctx, st, c, o, u, r := setupTesteFluxo(t)
			h := &fakeHerdr{
				suportaSessao: true,
				textoVisivel:  "model: gpt-6.3-astra medium",
				snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
			}
			ad := despacho.Adaptadores{
				Herdr: h,
				Git:   &fakeGit{headSHA: sha, branch: "TG-148"},
			}
			repoDir := t.TempDir()
			wtDir := filepath.Join(repoDir, "wt")
			opts := despacho.OpcoesExecutar{
				US:              u,
				OndaID:          o.ID,
				Rodada:          1,
				Papel:           "revisao",
				SHA:             sha,
				Contrato:        contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
				WorkspaceID:     "wA",
				AgenteNome:      "tg-148_revisor",
				PromptTexto:     "Revise R9",
				RaizesLimpeza:   r,
				TitularExecucao: "fixo-r9",
				RepoDir:         repoDir,
				WorktreeDir:     wtDir,
				Branch:          "TG-148",
			}
			h.snapshot.Panes = []despacho.HerdrPane{{ID: "wA:p9", WorkspaceID: "wA", CWD: wtDir}}
			h.snapshot.Agents = []despacho.HerdrAgent{{
				Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA",
				Kind: "codex", Status: "idle", SessionID: "A",
			}}
			h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{
				"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "B"},
			}
			var sessoesEnviadas []string
			h.promptResp = func(_, _, sess string) (despacho.ResultadoPromptHerdr, error) {
				sessoesEnviadas = append(sessoesEnviadas, sess)
				return despacho.ResultadoPromptHerdr{Sinal: "entregue", Estado: "working", Sessao: sess}, nil
			}

			w := &storeErroRenovarR9{Store: st, modo: modo}
			for i := 0; i < 4; i++ {
				if i == 1 {
					h.snapshot.Agents[0].SessionID = "B"
				}
				if i == 2 {
					h.snapshot.Agents[0].SessionID = "A"
					h.estadoPorAg["tg-148_revisor"] = despacho.EstadoAgenteHerdr{
						Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A",
					}
				}
				var storeExec api.Central = w
				if i > 0 {
					storeExec = st
				}
				_, errExec := despacho.ExecutarDespacho(ctx, storeExec, &c, ad, opts)
				ds, errCons := st.ConsultarDespachoExecucao(ctx, &c, central.FiltroDespachoExecucao{US: &u})
				if errCons != nil || len(ds) != 1 {
					t.Fatalf("i=%d consultar despacho: len=%d err=%v", i, len(ds), errCons)
				}
				d := ds[0]
				sessGravada := "-"
				if d.SessaoID != nil {
					sessGravada = *d.SessaoID
				}
				paneGravado := "-"
				if d.PaneID != nil {
					paneGravado = *d.PaneID
				}
				t.Logf("modo=%s i=%d estado=%s sessao=%s pane=%s prompts=%d err=%v", modo, i, d.Estado, sessGravada, paneGravado, h.prompts.Load(), errExec)
				if sessGravada != "A" {
					t.Fatalf("modo=%s i=%d sessão A não preservada: gravada=%q (err=%v)", modo, i, sessGravada, errExec)
				}
				if paneGravado != "wA:p9" {
					t.Fatalf("modo=%s i=%d pane esperado wA:p9 não preservado: gravado=%q", modo, i, paneGravado)
				}
				if i < 2 {
					if errExec == nil || h.prompts.Load() != 0 {
						t.Fatalf("modo=%s i=%d deveria recusar sem enviar: prompts=%d err=%v", modo, i, h.prompts.Load(), errExec)
					}
				} else {
					if errExec != nil || h.prompts.Load() != 1 || d.Estado != central.DespachoEnviado {
						t.Fatalf("modo=%s i=%d deveria enviar uma única vez a A: estado=%s prompts=%d err=%v", modo, i, d.Estado, h.prompts.Load(), errExec)
					}
				}
			}
			if len(sessoesEnviadas) != 1 || sessoesEnviadas[0] != "A" {
				t.Fatalf("modo=%s sessões enviadas inesperadas: %v", modo, sessoesEnviadas)
			}
		})
	}

	for _, modo := range []string{"antes", "depois"} {
		t.Run("sem_sessao_snapshot_erro_renovar_"+modo, func(t *testing.T) {
			ctx, st, c, o, u, r := setupTesteFluxo(t)
			h := &fakeHerdr{
				suportaSessao: true,
				textoVisivel:  "model: gpt-6.3-astra medium",
				snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
			}
			ad := despacho.Adaptadores{
				Herdr: h,
				Git:   &fakeGit{headSHA: sha, branch: "TG-148"},
			}
			repoDir := t.TempDir()
			wtDir := filepath.Join(repoDir, "wt")
			opts := despacho.OpcoesExecutar{
				US:              u,
				OndaID:          o.ID,
				Rodada:          1,
				Papel:           "revisao",
				SHA:             sha,
				Contrato:        contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
				WorkspaceID:     "wA",
				AgenteNome:      "tg-148_revisor",
				PromptTexto:     "Revise R9 pane",
				RaizesLimpeza:   r,
				TitularExecucao: "fixo-r9-pane",
				RepoDir:         repoDir,
				WorktreeDir:     wtDir,
				Branch:          "TG-148",
			}
			h.snapshot.Panes = []despacho.HerdrPane{
				{ID: "wA:p9", WorkspaceID: "wA", CWD: wtDir},
				{ID: "wA:p10", WorkspaceID: "wA", CWD: wtDir},
			}
			h.snapshot.Agents = []despacho.HerdrAgent{{
				Name: "tg-148_revisor", PaneID: "wA:p9", WorkspaceID: "wA",
				Kind: "codex", Status: "idle", SessionID: "",
			}}
			h.estadoPorAg = map[string]despacho.EstadoAgenteHerdr{
				"tg-148_revisor": {Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p10", Sessao: "B"},
			}
			var sessoesEnviadas []string
			h.promptResp = func(_, _, sess string) (despacho.ResultadoPromptHerdr, error) {
				sessoesEnviadas = append(sessoesEnviadas, sess)
				return despacho.ResultadoPromptHerdr{Sinal: "entregue", Estado: "working", Sessao: sess}, nil
			}

			w := &storeErroRenovarR9{Store: st, modo: modo}
			// i=0: falha em RenovarReserva; pane wA:p9 já deve ficar gravado na execução sem sessão.
			if _, err := despacho.ExecutarDespacho(ctx, w, &c, ad, opts); err == nil {
				t.Fatalf("i=0 deveria falhar na renovação")
			}
			ds, err := st.ConsultarDespachoExecucao(ctx, &c, central.FiltroDespachoExecucao{US: &u})
			if err != nil || len(ds) != 1 || ds[0].PaneID == nil || *ds[0].PaneID != "wA:p9" || ds[0].SessaoID != nil {
				t.Fatalf("i=0 deveria preservar pane wA:p9 sem sessão: %+v err=%v", ds, err)
			}
			// i=1: snapshot e estado em wA:p10/B devem ser recusados sem adotar B nem trocar o pane.
			h.snapshot.Agents[0].PaneID = "wA:p10"
			h.snapshot.Agents[0].SessionID = "B"
			if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err == nil || h.prompts.Load() != 0 {
				t.Fatalf("i=1 pane divergente deveria ser recusado: prompts=%d err=%v", h.prompts.Load(), err)
			}
			ds, _ = st.ConsultarDespachoExecucao(ctx, &c, central.FiltroDespachoExecucao{US: &u})
			if ds[0].PaneID == nil || *ds[0].PaneID != "wA:p9" || ds[0].SessaoID != nil {
				t.Fatalf("i=1 não deveria alterar pane nem adotar B: %+v", ds[0])
			}
			// i=2 e i=3: retorno a wA:p9/A envia uma única vez a A e replay não duplica.
			h.snapshot.Agents[0].PaneID = "wA:p9"
			h.snapshot.Agents[0].SessionID = "A"
			h.estadoPorAg["tg-148_revisor"] = despacho.EstadoAgenteHerdr{
				Sinal: "idle", Agente: "tg-148_revisor", Estado: "idle", Pane: "wA:p9", Sessao: "A",
			}
			for i := 2; i < 4; i++ {
				if _, err := despacho.ExecutarDespacho(ctx, st, &c, ad, opts); err != nil || h.prompts.Load() != 1 {
					t.Fatalf("i=%d deveria enviar uma vez a A: prompts=%d err=%v", i, h.prompts.Load(), err)
				}
			}
			if len(sessoesEnviadas) != 1 || sessoesEnviadas[0] != "A" {
				t.Fatalf("sessões enviadas inesperadas: %v", sessoesEnviadas)
			}
		})
	}
}
