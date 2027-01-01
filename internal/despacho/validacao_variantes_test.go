package despacho_test

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestVariantesEntregaReenvio(t *testing.T) {
	ctx, st, c, u, _, h, ad, o := prepararEntrega(t, 4)
	for i, v := range []string{"A", "B", "A"} {
		modelo := []string{"gpt-6.3-astra", "gemini-4-neon-medium", "gpt-6.3-astra"}[i]
		_, e := st.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{PRURL: "http://github.com:80/BasisTI/orq/pull/88?alias=1", Rodada: i + 1, ClasseCausa: "cache", Variante: v, Severidade: []string{"menor", "serio", "bloqueante"}[i], Modelo: &modelo, Natureza: "tecnica"})
		if e != nil {
			t.Fatal(e)
		}
	}
	tr, e := despacho.ExecutarTransicao(ctx, st, &c, ad, o)
	if e == nil || output.AsError(e).Code != central.CodigoVariantes || tr.EstadoFinal != central.TransicaoAguardandoSucessor || !tr.ReservaLiberada || h.prompts.Load() != 1 {
		t.Fatalf("esperava entrega sem prompt: %+v %v", tr, e)
	}
	p := central.AlvoVariantes{Ciclo: 1, Rodada: 4, PRURL: o.PRURL, SHA: o.SHA, VersaoEntrega: 1}
	m, e := st.ConsultarValidacaoVariantes(ctx, &c, u, p)
	if e != nil || m.TransicaoID == 0 || len(m.Variantes) != 2 || len(m.Variantes[0].Achados) != 2 || len(m.Rodadas["cache"]) != 3 {
		t.Fatalf("matriz %+v %v", m, e)
	}
	lote := central.LoteVariantes{AlvoVariantes: p, Produtor: m.Produtor}
	gravar := func(k string, i int, r string, ids []int64) (central.MatrizVariantes, error) {
		lote.Chave = k
		lote.Itens = []central.ProvaVariante{{Classe: "cache", Variante: m.Variantes[i].Variante, Achados: ids, Caso: "teste " + m.Variantes[i].Variante, Resultado: r, Evidencia: "artefato " + m.Variantes[i].Variante}}
		return st.RegistrarValidacaoVariantes(ctx, &c, u, lote)
	}
	a, b := m.Variantes[0].Achados, m.Variantes[1].Achados
	if _, e = gravar("1", 0, "aprovado", a[:1]); e == nil {
		t.Fatal("subconjunto aceito")
	}
	for _, tc := range []struct {
		k        string
		i        int
		r        string
		ids      []int64
		completa bool
	}{
		{"1", 0, "aprovado", a, false}, {"2", 1, "aprovado", b, true}, {"3", 1, "falhou", b, false}, {"2", 1, "aprovado", b, false}, {"4", 1, "aprovado", b, true},
	} {
		atual, e := gravar(tc.k, tc.i, tc.r, tc.ids)
		if e != nil || atual.Completa || len(atual.Lacunas) == 0 || strings.Contains(atual.Bloqueio().Recovery, "validar-variantes") || (len(atual.Lacunas) == 1) != tc.completa {
			t.Fatalf("%s: %+v %v", tc.k, atual, e)
		}
	}
	outro := p
	outro.SHA = strings.Repeat("b", 40)
	if x, e := st.ConsultarValidacaoVariantes(ctx, &c, u, outro); e != nil || x.Completa || x.Variantes[0].Estado != "obsoleta" {
		t.Fatalf("outro SHA %+v %v", x, e)
	}
	if _, e = st.RegistrarRedesenhoTecnico(ctx, &c, u, central.RedesenhoTecnico{
		Rodada: 3, PRURL: o.PRURL, Classes: []string{"cache"}, LoteID: "cache-r3", Causa: "cache", RegraComportamento: "invalidar", MudancaProposta: "reler", Evidencias: "teste", ControlesValidos: "hit", ControlesInvalidos: "miss", Regressoes: "A/B/A", ExecutorModelo: "gemini-4-neon-medium", ExecutorFamilia: "gemini", RevisorModelo: "gpt-6.3-astra", RevisorFamilia: "gpt",
	}); e != nil {
		t.Fatal(e)
	}
	// Falha injetada entre diagnóstico e registro, depois entre preparo e envio.
	for _, ponto := range []string{"reserva", "envio"} {
		corrida := &intercalarProva{Central: st, ponto: ponto, falhar: func() {
			// O envio está parado na barreira. As duas escritas disputam
			// a trava da Store e precisam ficar visíveis antes da reivindicação.
			if ponto == "envio" {
				inicio := make(chan struct{})
				fim := make(chan error, 2)
				go func() {
					<-inicio
					_, e := st.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{PRURL: o.PRURL, Rodada: 2, ClasseCausa: "auth", Variante: "X", Severidade: "menor"})
					fim <- e
				}()
				go func() { <-inicio; _, e := gravar("falhou-"+ponto, 1, "falhou", b); fim <- e }()
				close(inicio)
				for range 2 {
					if err := <-fim; err != nil {
						t.Error(err)
					}
				}
				return
			}
			if _, e := gravar("falhou-"+ponto, 1, "falhou", b); e != nil {
				t.Fatal(e)
			}
		}}
		tr, e = despacho.ExecutarTransicao(ctx, corrida, &c, ad, o)
		if e == nil || output.AsError(e).Code != central.CodigoVariantes || h.prompts.Load() != 1 || tr.EstadoFinal != central.TransicaoAguardandoSucessor {
			t.Fatalf("corrida %s: %+v %v", ponto, tr, e)
		}
		if ponto == "reserva" {
			t.Logf("recusa: %v", e)
			ativas, e := st.ListarReservas(ctx, central.FiltroReservas{US: &u, ApenasAtivas: true})
			if e != nil || len(ativas) > 0 {
				t.Fatalf("reserva órfã %+v %v", ativas, e)
			}
		}
		if _, e = gravar("corrigido-"+ponto, 1, "aprovado", b); e != nil {
			t.Fatal(e)
		}
	}
	for range 2 {
		tr, e = despacho.ExecutarTransicao(ctx, st, &c, ad, o)
		if e != nil || tr.EstadoFinal != central.TransicaoConcluida || h.prompts.Load() != 2 {
			t.Fatalf("reenvio: %+v %v", tr, e)
		}
	}
}

type intercalarProva struct {
	api.Central
	ponto  string
	falhar func()
}

func (i *intercalarProva) RegistrarDespacho(ctx context.Context, c *central.Coordenador, id int64, d central.ContratoDespacho, a central.AlvoDespacho) (central.ControleDespacho, error) {
	if i.ponto == "reserva" {
		i.falhar()
	}
	return i.Central.RegistrarDespacho(ctx, c, id, d, a)
}
func (i *intercalarProva) ReivindicarEnvioDespacho(ctx context.Context, c *central.Coordenador, u refs.US, p central.PedidoEnvioDespacho) (central.ResultadoEnvioDespacho, error) {
	if i.ponto == "envio" {
		i.falhar()
	}
	return i.Central.ReivindicarEnvioDespacho(ctx, c, u, p)
}

func TestVariantesR2Aprovacao(t *testing.T) {
	for _, ponto := range []string{"inicio", "reserva"} {
		t.Run(ponto, func(t *testing.T) {
			ctx, st, c, u, _, h, ad, o := prepararEntrega(t, 1)
			aprovar := func() {
				_, e := st.AprovarPR(ctx, &c, u, central.AprovacaoPR{Rodada: 1, PRURL: o.PRURL, SHA: o.SHA})
				if e != nil {
					t.Fatal(e)
				}
				h.mu.Lock()
				h.snapshot.Panes = nil
				h.snapshot.Agents = nil
				h.mu.Unlock()
			}
			if ponto == "inicio" {
				_, e := st.AprovarPR(ctx, &c, u, central.AprovacaoPR{Rodada: 1, PRURL: o.PRURL, SHA: o.SHA})
				if e != nil {
					t.Fatal(e)
				}
			}
			tr, e := despacho.ExecutarTransicao(ctx, &intercalarProva{Central: st, ponto: ponto, falhar: aprovar}, &c, ad, o)
			if e == nil || output.AsError(e).Code != central.CodigoPRJaAprovadaMesmoSHA || tr.Motivo != central.CodigoPRJaAprovadaMesmoSHA || tr.Transicao.Motivo == nil || *tr.Transicao.Motivo != tr.Motivo || tr.EstadoFinal != central.TransicaoAguardandoSucessor || h.prompts.Load() != 1 {
				t.Fatalf("%+v %v", tr, e)
			}
			rs, e := st.ListarReservas(ctx, central.FiltroReservas{US: &u, Classe: central.ClasseRevisor})
			if e != nil || ponto == "reserva" && len(rs) != 1 {
				t.Fatalf("%v %+v", e, rs)
			}
			for _, r := range rs {
				if r.Estado != central.ReservaLiberada || !strings.HasPrefix(r.ChaveIdempotente, "res:") || r.MotivoFim == nil || *r.MotivoFim != tr.Motivo {
					t.Fatalf("%+v", r)
				}
			}
		})
	}
}

func TestVariantesR2Forja(t *testing.T) {
	ctx, st, c, onda, u, raizes := setupTesteFluxo(t)
	sha := strings.Repeat("a", 40)
	pr := "https://github.com/basisti/orq/pull/88"
	h := &fakeHerdr{suportaSessao: true, snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}}}}
	ad := despacho.Adaptadores{Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-148"}, Forja: &fakeForja{pr: despacho.EstadoPRForja{PRURL: pr, HeadSHA: strings.Repeat("b", 40), Estado: "open"}}}
	_, e := despacho.ExecutarDespacho(ctx, st, &c, ad, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "revisao", Tentativa: 1, PRURL: pr, SHA: sha, VersaoEntrega: 1,
		Contrato: contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		RepoDir:  t.TempDir(), WorktreeDir: t.TempDir(), Branch: "TG-148", BranchBase: "main", WorkspaceID: "wA", AgenteNome: "tg-148_revisor", PaneRotulo: "TG-148_Revisor",
		PacoteConteudo: "pacote", PromptTexto: "Revisar", ModeloObservado: "gpt-6.3-astra", EsforcoObservado: "medium", RaizesLimpeza: raizes})
	if e == nil || output.AsError(e).Code != "sha_remoto_divergente" || h.prompts.Load() != 0 {
		t.Fatalf("forja: %v", e)
	}
	d := consultarUnicoDespacho(t, ctx, st, &c, u)
	if d.Estado != central.DespachoFalhaParcial || d.MotivoErro == nil || !strings.Contains(*d.MotivoErro, "sha_remoto_divergente") {
		t.Fatalf("%+v", d)
	}
}
