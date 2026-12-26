package central

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func ondaTemProjetoTeste(o Onda, slug string) bool {
	for _, u := range o.US {
		if u.Projeto == slug {
			return true
		}
	}
	return false
}

func normalizarSnapshotParaProjetoWeb(sw SnapshotWeb, slug string) SnapshotProjetoWeb {
	norm := normalizarSnapshotParaCentralWeb(sw)
	resumo := resumoEsperadoDoSnapshot(sw.Snapshot)
	resumo.Maquinas = norm.Maquinas

	filtrados := make([]CoordSnapshot, 0, len(norm.Coordenadores))
	panes := map[int64]PaneCoordApresentacao{}
	ondasMantidas := map[int64]bool{}
	for _, co := range norm.Coordenadores {
		ondas := []Onda{}
		for _, o := range co.Ondas {
			if ondaTemProjetoTeste(o, slug) {
				ondas = append(ondas, o)
				ondasMantidas[o.ID] = true
				if p, ok := norm.PanesCoord[o.ID]; ok {
					panes[o.ID] = p
				}
			}
		}
		co.Ondas = ondas
		filtrados = append(filtrados, co)
	}
	pends := []Pendencia{}
	for _, p := range norm.PendenciasAbertas {
		if ondasMantidas[p.OndaID] {
			pends = append(pends, p)
		}
	}
	tons := make([]ProjetoTom, 0, len(resumo.Projetos))
	for _, p := range resumo.Projetos {
		tons = append(tons, ProjetoTom{Projeto: p.Projeto, Indice: p.Indice})
	}
	norm.Coordenadores = filtrados
	norm.PanesCoord = panes
	norm.PendenciasAbertas = pends
	norm.Projetos = tons
	return SnapshotProjetoWeb{
		SnapshotWeb: norm,
		ResumoAbas:  resumo,
	}
}

func TestSnapshotProjetoWebEquivalenciaEVisibilidade(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }
	ctx := context.Background()

	ctxAna := pessoa(t, s, "ana", "Ana", false)
	ctxBruno := pessoa(t, s, "bruno", "Bruno", false)
	ctxGerente := pessoa(t, s, "ger", "Gerente", true)

	ctxAnaOn := naMaquina(ctxAna, "ana-on", "host-ana-on")
	ctxAnaOff := naMaquina(ctxAna, "ana-off", "host-ana-off")
	ctxBrunoOn := naMaquina(ctxBruno, "bruno-on", "host-bruno-on")

	s.Now = func() time.Time { return agora.Add(-2 * time.Hour) }
	pulsar(t, s, ctxAnaOff)
	s.Now = func() time.Time { return agora }
	pulsar(t, s, ctxAnaOn)
	pulsar(t, s, ctxBrunoOn)

	coAnaOn, err := s.RegistrarCoord(ctxAnaOn, Registro{Nome: "coord-ana", Pane: "wA:p1", Workspace: "wA", Projeto: "orq", Modelo: "claude-fable-5-2", Esforco: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	coAnaOff, err := s.RegistrarCoord(ctxAnaOff, Registro{Nome: "coord-ana", Pane: "wA:p2", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarCoord(ctxAnaOn, Registro{Nome: "coord-ocioso", Pane: "wA:p9", Workspace: "wA"}); err != nil {
		t.Fatal(err)
	}
	coBruno, err := s.RegistrarCoord(ctxBrunoOn, Registro{Nome: "coord-bruno", Pane: "wA:p3", Workspace: "wA", Projeto: "plataforma-iac"})
	if err != nil {
		t.Fatal(err)
	}

	// Onda 1 (Ana online): somente orq, com dependência, MR, spec e pendências.
	u101 := refs.US{Projeto: "orq", Ref: 101}
	u102 := refs.US{Projeto: "orq", Ref: 102}
	o1, err := s.CriarOnda(ctxAnaOn, coAnaOn, NovaOnda{
		Titulo: "Onda Orq Pura",
		Nome:   "onda-orq-1",
		Ate:    "merge",
		Ordem:  "estrita",
		US:     []refs.US{u101, u102},
		Deps:   [][2]refs.US{{u102, u101}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctxAnaOn, &coAnaOn, u101, MudancaStatus{
		Status: "exec", Pane: ptr("wA:p11"), Papel: ptr("implementacao"), Rodada: ptrInt(1), Modelo: ptr("gemini-4-neon-medium"), Esforco: ptr("medium"),
	}); err != nil {
		t.Fatal(err)
	}
	mr1 := "https://github.com/BasisTI/orq/pull/501"
	if _, _, err := s.AdicionarMR(ctxAnaOn, &coAnaOn, u101, mr1); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctxAnaOn, mr1, ValorMR{Estado: "aberta", Pipeline: "falhou", Aprovacao: "pendente", SituacaoEm: agora.Format(time.RFC3339)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarSpec(ctxAnaOn, &coAnaOn, u101, "docs/specs/ep1/tg-101", mr1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(ctxAnaOn, &coAnaOn, u101, "duvida", "Dúvida em orq/101", "wA:p11"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnviarMensagem(ctxAna, o1.ID, "Como está a onda 1?", ""); err != nil {
		t.Fatal(err)
	}

	// Onda 2 (Ana offline): multi-projeto (orq + liven-painel), preservando ordem e dependência entre projetos.
	u103 := refs.US{Projeto: "orq", Ref: 103}
	u201 := refs.US{Projeto: "liven-painel", Ref: 201}
	u104 := refs.US{Projeto: "orq", Ref: 104}
	if _, err := s.CriarOnda(ctxAnaOff, coAnaOff, NovaOnda{
		Titulo: "Onda Multi-Projeto",
		Nome:   "onda-multi",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{u103, u201, u104},
		Deps:   [][2]refs.US{{u201, u103}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(ctxAnaOff, &coAnaOff, u201, "decisao", "Decisão em liven-painel/201", "wA:p12"); err != nil {
		t.Fatal(err)
	}

	// Onda 3 (Bruno online): plataforma-iac (invisível para Ana).
	u301 := refs.US{Projeto: "plataforma-iac", Ref: 301}
	if _, err := s.CriarOnda(ctxBrunoOn, coBruno, NovaOnda{
		Titulo: "Onda Plataforma IaC",
		Nome:   "onda-iac",
		US:     []refs.US{u301},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(ctxBrunoOn, &coBruno, u301, "autorizacao", "Autorização em plataforma-iac", "wA:p21"); err != nil {
		t.Fatal(err)
	}

	// Onda 4 (Ana online, encerrada): projeto exclusivo que não pode aparecer como aberto.
	oEnc, err := s.CriarOnda(ctxAnaOn, coAnaOn, NovaOnda{
		Titulo: "Onda Encerrada Exclusiva",
		US:     []refs.US{{Projeto: "legado-encerrado", Ref: 901}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(ctxAnaOn, coAnaOn.Nome, oEnc.ID); err != nil {
		t.Fatal(err)
	}

	gravarHerdrCentralWebTeste(t, ctxAnaOn, s, map[string]PaneHerdr{
		"wA:p1":  {Status: "idle", Rotulo: "rotulo-ana-on", WorkspaceID: "wA"},
		"wA:p11": {Status: "working", Rotulo: "TG-101_Exec", WorkspaceID: "wA"},
	})
	gravarHerdrCentralWebTeste(t, ctxAnaOff, s, map[string]PaneHerdr{
		"wA:p2": {Status: "idle", Rotulo: "rotulo-ana-off", WorkspaceID: "wA"},
	})
	gravarHerdrCentralWebTeste(t, ctxBrunoOn, s, map[string]PaneHerdr{
		"wA:p3": {Status: "working", Rotulo: "rotulo-bruno", WorkspaceID: "wA"},
	})
	gravarTaigaCentralWebTeste(t, ctxAnaOn, s, "orq/101", ValorTaiga{Titulo: "Story 101", Status: "In progress"})
	gravarTaigaCentralWebTeste(t, ctxAnaOff, s, "liven-painel/201", ValorTaiga{Titulo: "Story 201", Status: "In progress"})
	gravarTaigaCentralWebTeste(t, ctxBrunoOn, s, "plataforma-iac/301", ValorTaiga{Titulo: "Story 301", Status: "New"})

	casos := []struct {
		nome string
		ctx  context.Context
	}{
		{nome: "global", ctx: ctx},
		{nome: "gerente", ctx: ctxGerente},
		{nome: "dev_ana", ctx: ctxAna},
		{nome: "dev_bruno", ctx: ctxBruno},
		{nome: "dev_ana_maquina_on", ctx: ctxAnaOn},
	}
	slugs := []string{"orq", "liven-painel", "plataforma-iac", "legado-encerrado", "nao-existe"}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			antigo, err := s.SnapshotWeb(tc.ctx, false)
			if err != nil {
				t.Fatalf("SnapshotWeb: %v", err)
			}
			for _, slug := range slugs {
				t.Run(slug, func(t *testing.T) {
					got, err := s.SnapshotProjetoWeb(tc.ctx, slug)
					if err != nil {
						t.Fatalf("SnapshotProjetoWeb(%s): %v", slug, err)
					}
					got.GeradoEm = ""
					want := normalizarSnapshotParaProjetoWeb(antigo, slug)
					if !reflect.DeepEqual(want, got) {
						bWant, _ := json.MarshalIndent(want, "", "  ")
						bGot, _ := json.MarshalIndent(got, "", "  ")
						t.Fatalf("divergência para %s/%s:\n--- WANT ---\n%s\n--- GOT ---\n%s", tc.nome, slug, bWant, bGot)
					}
				})
			}
		})
	}

	// Confere explicitamente que a onda multi-projeto preserva todas as 3 US na ordem original
	// quando consultada pelo slug liven-painel.
	spLiven, err := s.SnapshotProjetoWeb(ctxGerente, "liven-painel")
	if err != nil {
		t.Fatal(err)
	}
	var ondasLiven []Onda
	for _, co := range spLiven.Coordenadores {
		ondasLiven = append(ondasLiven, co.Ondas...)
	}
	if len(ondasLiven) != 1 {
		t.Fatalf("esperava 1 onda para liven-painel, obteve %d", len(ondasLiven))
	}
	if len(ondasLiven[0].US) != 3 ||
		ondasLiven[0].US[0].Chave != "orq/103" ||
		ondasLiven[0].US[1].Chave != "liven-painel/201" ||
		ondasLiven[0].US[2].Chave != "orq/104" {
		t.Fatalf("ordem/conteúdo da onda multi-projeto alterado: %+v", ondasLiven[0].US)
	}
}

func TestSnapshotProjetoWebConsultasConstantesEProjetosAlheios(t *testing.T) {
	type escala struct {
		nome            string
		projetosAlheios int
		ondasPorAlheio  int
		usPorOnda       int
	}
	escalas := []escala{
		{nome: "poucos_alheios", projetosAlheios: 2, ondasPorAlheio: 1, usPorOnda: 4},
		{nome: "medios_alheios", projetosAlheios: 4, ondasPorAlheio: 2, usPorOnda: 5},
		{nome: "muitos_alheios", projetosAlheios: 6, ondasPorAlheio: 2, usPorOnda: 6},
	}

	var queriesAntes, queriesDepois, queries404 []int
	for _, esc := range escalas {
		t.Run(esc.nome, func(t *testing.T) {
			s := novoStore(t)
			ctxGer := pessoa(t, s, "ger", "Gerente", true)
			ctxMaq := naMaquina(ctxGer, "maq-1", "host-1")
			pulsar(t, s, ctxMaq)

			co, err := s.RegistrarCoord(ctxMaq, Registro{Nome: "coord-01", Pane: "wA:p1", Workspace: "wA", Projeto: "liven-painel"})
			if err != nil {
				t.Fatal(err)
			}
			gravarHerdrCentralWebTeste(t, ctxMaq, s, map[string]PaneHerdr{
				"wA:p1": {Status: "idle", Rotulo: "coord-01", WorkspaceID: "wA"},
			})

			refSeq := 1
			criarOndaProjeto := func(proj string, nUS int) {
				usRefs := make([]refs.US, 0, nUS)
				for j := 0; j < nUS; j++ {
					usRefs = append(usRefs, refs.US{Projeto: proj, Ref: refSeq})
					refSeq++
				}
				o, err := s.CriarOnda(ctxMaq, co, NovaOnda{
					Titulo: fmt.Sprintf("Onda %s %d", proj, refSeq),
					US:     usRefs,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.EnviarMensagem(ctxGer, o.ID, "status?", ""); err != nil {
					t.Fatal(err)
				}
				for j, u := range usRefs {
					gravarTaigaCentralWebTeste(t, ctxMaq, s, u.Chave(), ValorTaiga{Titulo: fmt.Sprintf("US %d", u.Ref), Status: "In progress"})
					mrURL := fmt.Sprintf("https://github.com/BasisTI/%s/pull/%d", proj, u.Ref)
					if _, _, err := s.AdicionarMR(ctxMaq, &co, u, mrURL); err != nil {
						t.Fatal(err)
					}
					if j%2 == 0 {
						if _, err := s.RegistrarSpec(ctxMaq, &co, u, fmt.Sprintf("docs/specs/e/tg-%d", u.Ref), mrURL, false); err != nil {
							t.Fatal(err)
						}
					}
					if j == 0 {
						if _, err := s.AbrirPendencia(ctxMaq, &co, u, "duvida", "Pergunta", "wA:p99"); err != nil {
							t.Fatal(err)
						}
					}
				}
			}

			// Projeto alvo fixo: 1 onda com 4 US.
			criarOndaProjeto("liven-painel", 4)
			// Projetos alheios variando conforme escala.
			for p := 0; p < esc.projetosAlheios; p++ {
				proj := fmt.Sprintf("alheio-%02d", p+1)
				for k := 0; k < esc.ondasPorAlheio; k++ {
					criarOndaProjeto(proj, esc.usPorOnda)
				}
			}

			ctxAnt, nAnt, dAnt := contarSQL(ctxGer)
			if _, err := s.SnapshotWeb(ctxAnt, false); err != nil {
				t.Fatal(err)
			}
			ctxNov, nNov, dNov := contarSQL(ctxGer)
			spw, err := s.SnapshotProjetoWeb(ctxNov, "liven-painel")
			if err != nil {
				t.Fatal(err)
			}
			ctx404, n404, d404 := contarSQL(ctxGer)
			sp404, err := s.SnapshotProjetoWeb(ctx404, "inexistente")
			if err != nil {
				t.Fatal(err)
			}

			// Confirma que somente a 1 onda de liven-painel foi carregada, mas todas as abas estão no resumo.
			totalOndasCarregadas := 0
			for _, c := range spw.Coordenadores {
				totalOndasCarregadas += len(c.Ondas)
			}
			if totalOndasCarregadas != 1 {
				t.Fatalf("esperava 1 onda carregada, obteve %d", totalOndasCarregadas)
			}
			if len(spw.ResumoAbas.Projetos) != 1+esc.projetosAlheios {
				t.Fatalf("esperava %d projetos nas abas, obteve %d", 1+esc.projetosAlheios, len(spw.ResumoAbas.Projetos))
			}
			for _, c := range sp404.Coordenadores {
				if len(c.Ondas) != 0 {
					t.Fatalf("404 não deve carregar ondas: %d", len(c.Ondas))
				}
			}

			t.Logf("escala=%s (alheios=%d ondas_alheias=%d): antes=%d (%v), projeto=%d (%v), 404=%d (%v)",
				esc.nome, esc.projetosAlheios, esc.projetosAlheios*esc.ondasPorAlheio, *nAnt, *dAnt, *nNov, *dNov, *n404, *d404)

			if *nNov > 18 {
				t.Fatalf("SnapshotProjetoWeb executou %d queries (> 18)", *nNov)
			}
			if *n404 > 10 {
				t.Fatalf("SnapshotProjetoWeb (404) executou %d queries (> 10)", *n404)
			}
			queriesAntes = append(queriesAntes, *nAnt)
			queriesDepois = append(queriesDepois, *nNov)
			queries404 = append(queries404, *n404)
		})
	}

	if len(queriesAntes) != len(escalas) || len(queriesDepois) != len(escalas) || len(queries404) != len(escalas) {
		return
	}

	if !(queriesAntes[2] > queriesAntes[1] && queriesAntes[1] > queriesAntes[0]) {
		t.Fatalf("esperava crescimento de queries em SnapshotWeb: %v", queriesAntes)
	}
	if queriesDepois[0] != queriesDepois[1] || queriesDepois[1] != queriesDepois[2] {
		t.Fatalf("esperava contagem constante de queries em SnapshotProjetoWeb, obteve %v", queriesDepois)
	}
	if queries404[0] != queries404[1] || queries404[1] != queries404[2] {
		t.Fatalf("esperava contagem constante de queries no short-circuit 404, obteve %v", queries404)
	}
}
