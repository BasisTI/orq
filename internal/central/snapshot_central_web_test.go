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

func contarSQL(ctx context.Context) (context.Context, *int, *time.Duration) {
	var n int
	var dur time.Duration
	obs := ComObservadorSQL(ctx, func(_ string, d time.Duration) {
		n++
		dur += d
	})
	return obs, &n, &dur
}

func gravarHerdrCentralWebTeste(t *testing.T, ctx context.Context, s *Store, panes map[string]PaneHerdr) {
	t.Helper()
	b, err := json.Marshal(SessaoHerdr{
		Panes:      panes,
		Workspaces: map[string]WorkspaceHerdr{"wA": {Rotulo: "Assistente"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(ctx, FonteHerdr, "", b, nil); err != nil {
		t.Fatal(err)
	}
}

func gravarTaigaCentralWebTeste(t *testing.T, ctx context.Context, s *Store, chave string, v ValorTaiga) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GravarCache(ctx, FonteTaiga, chave, b, nil); err != nil {
		t.Fatal(err)
	}
}

func filtrarPendenciasAbertas(ps []Pendencia) []Pendencia {
	out := []Pendencia{}
	for _, p := range ps {
		if p.Aberta {
			p.EhLote = false
			p.Lote = nil
			p.Itens = nil
			p.EncerramentoAdminMotivo = nil
			out = append(out, p)
		}
	}
	return out
}

func normalizarSnapshotParaCentralWeb(sw SnapshotWeb) SnapshotWeb {
	sw.GeradoEm = ""
	sw.PendenciasAbertas = filtrarPendenciasAbertas(sw.PendenciasAbertas)
	for i := range sw.Coordenadores {
		sw.Coordenadores[i].Herdr = nil
		for j := range sw.Coordenadores[i].Ondas {
			for k := range sw.Coordenadores[i].Ondas[j].US {
				u := &sw.Coordenadores[i].Ondas[j].US[k]
				u.Pendencias = filtrarPendenciasAbertas(u.Pendencias)
				u.Revisoes = []RevisaoRodada{}
				u.Telemetria = []EventoTelemetria{}
			}
		}
	}
	return sw
}

func TestSnapshotCentralWebEquivalenciaEVisibilidade(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }
	ctx := context.Background()

	ctxAna := pessoa(t, s, "ana", "Ana", false)
	ctxBruno := pessoa(t, s, "bruno", "Bruno", false)
	ctxGerente := pessoa(t, s, "ger", "Gerente", true)

	// Máquinas: ana tem uma online e uma offline; bruno tem uma online.
	ctxAnaOn := naMaquina(ctxAna, "ana-on", "host-ana-on")
	ctxAnaOff := naMaquina(ctxAna, "ana-off", "host-ana-off")
	ctxBrunoOn := naMaquina(ctxBruno, "bruno-on", "host-bruno-on")

	// Heartbeat antigo na máquina offline e recente nas online.
	s.Now = func() time.Time { return agora.Add(-2 * time.Hour) }
	pulsar(t, s, ctxAnaOff)
	s.Now = func() time.Time { return agora }
	pulsar(t, s, ctxAnaOn)
	pulsar(t, s, ctxBrunoOn)

	// Coordenadores: um com ondas em ana-on e ana-off, um sem ondas, um do bruno.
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
	coBruno, err := s.RegistrarCoord(ctxBrunoOn, Registro{Nome: "coord-bruno", Pane: "wA:p3", Workspace: "wA", Projeto: "sgo"})
	if err != nil {
		t.Fatal(err)
	}

	// Onda 1: ana-on (aberta, 2 US com dependência, MR, spec substituída + conferência, pendências e mensagens).
	u101 := refs.US{Projeto: "orq", Ref: 101}
	u102 := refs.US{Projeto: "orq", Ref: 102}
	o1, err := s.CriarOnda(ctxAnaOn, coAnaOn, NovaOnda{
		Titulo: "Onda Ana Online",
		Nome:   "onda-ana-on",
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
	motivoEspera := "aguardando #101"
	if _, _, err := s.DefinirEspera(ctxAnaOn, &coAnaOn, u102, &motivoEspera); err != nil {
		t.Fatal(err)
	}
	mr1URL := "https://github.com/BasisTI/orq/pull/501"
	if _, _, err := s.AdicionarMR(ctxAnaOn, &coAnaOn, u101, mr1URL); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DefinirPrecondicaoMR(ctxAnaOn, &coAnaOn, u101, mr1URL, "Mesclar depois de orq#100"); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarMR(ctxAnaOn, mr1URL, ValorMR{Estado: "draft", Pipeline: "falhou", Aprovacao: "pendente", SituacaoEm: agora.Format(time.RFC3339)}, nil); err != nil {
		t.Fatal(err)
	}

	// Spec com validação aprovada e conferência que detectou mudança (SpecMudou).
	specMR := "https://github.com/BasisTI/orq/pull/502"
	if _, err := s.RegistrarSpec(ctxAnaOn, &coAnaOn, u101, "docs/specs/ep1/tg-101-teste", specMR, false); err != nil {
		t.Fatal(err)
	}
	// Validação antes do --substituir (deve ser ignorada depois).
	if _, err := s.AbrirValidacao(ctxAnaOn, &coAnaOn, u101, "sha-velho-111", "wA:p11"); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return agora.Add(2 * time.Second) }
	if _, err := s.RegistrarSpec(ctxAnaOn, &coAnaOn, u101, "docs/specs/ep1/tg-101-v2", specMR, true); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return agora.Add(4 * time.Second) }
	pv, err := s.AbrirValidacao(ctxAnaOn, &coAnaOn, u101, "sha-aprov-222", "wA:p11")
	if err != nil {
		t.Fatal(err)
	}
	opAprovar := OpcaoAprovar
	if _, err := s.ResponderPendencia(ctxAna, nil, refs.Pend{US: u101, Numero: pv.Numero}, Resposta{Opcao: &opAprovar}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(ctxAnaOn, &coAnaOn, refs.Pend{US: u101, Numero: pv.Numero}, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.GravarConferenciaSpec(ctxAnaOn, u101, &ConferenciaSpec{
		SHAAprovado: "sha-aprov-222", SHACabeca: "sha-head-333", PodeMesclar: false, MudouNaPasta: []string{"spec.md"},
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Pendências: aberta, respondida e resolvida.
	if _, err := s.AbrirPendencia(ctxAnaOn, &coAnaOn, u101, "duvida", "Dúvida aberta", "wA:p11"); err != nil {
		t.Fatal(err)
	}
	p2, err := s.AbrirPendencia(ctxAnaOn, &coAnaOn, u101, "decisao", "Decisão respondida", "wA:p11")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(ctxAna, nil, refs.Pend{US: u101, Numero: p2.Numero}, Resposta{Texto: "seguir opção A"}); err != nil {
		t.Fatal(err)
	}

	// Revisão e telemetria gravadas no banco (SnapshotCentralWeb omite, mas não pode afetar vista).
	if _, err := s.RegistrarRevisao(ctxAnaOn, &coAnaOn, u101, NovaRevisao{
		Ciclo: ptrInt(1), Rodada: 1, SHA: ptr("abc1234"), Resultado: "aprovada", Modelo: ptr("gpt-6.3-astra"), Esforco: ptr("medium"), Familia: ptr("openai"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarTelemetria(ctxAnaOn, &coAnaOn, u101, NovoEventoTelemetria{
		Ciclo: ptrInt(1), Rodada: ptrInt(1), Tipo: "despacho", Chave: "ev-1", OrigemEm: ptr(agora.Format(time.RFC3339)), ObservadoEm: ptr(agora.Format(time.RFC3339)),
	}); err != nil {
		t.Fatal(err)
	}

	// Mensagens na onda 1.
	m1, err := s.EnviarMensagem(ctxAna, o1.ID, "Como está o progresso?", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderMensagem(ctxAnaOn, &coAnaOn, m1.ID, "Avançando bem."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnviarMensagem(ctxGerente, o1.ID, "Aviso do gerente", ""); err != nil {
		t.Fatal(err)
	}

	// Onda 2: ana-off (aberta em máquina offline).
	if _, err := s.CriarOnda(ctxAnaOff, coAnaOff, NovaOnda{
		Titulo: "Onda Ana Offline",
		Nome:   "onda-ana-off",
		US:     []refs.US{{Projeto: "orq", Ref: 103}},
	}); err != nil {
		t.Fatal(err)
	}

	// Onda 3: ana-on (encerrada — não pode aparecer em SnapshotCentralWeb).
	o3, err := s.CriarOnda(ctxAnaOn, coAnaOn, NovaOnda{
		Titulo: "Onda Encerrada",
		US:     []refs.US{{Projeto: "orq", Ref: 104}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(ctxAnaOn, coAnaOn.Nome, o3.ID); err != nil {
		t.Fatal(err)
	}

	// Onda 4: bruno-on (aberta, de outro usuário).
	if _, err := s.CriarOnda(ctxBrunoOn, coBruno, NovaOnda{
		Titulo: "Onda Bruno",
		Nome:   "onda-bruno",
		US:     []refs.US{{Projeto: "sgo", Ref: 201}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(ctxBrunoOn, &coBruno, refs.US{Projeto: "sgo", Ref: 201}, "autorizacao", "Pendência do Bruno", "wA:p21"); err != nil {
		t.Fatal(err)
	}

	// Caches Herdr por máquina e Taiga.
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
	gravarTaigaCentralWebTeste(t, ctxAnaOn, s, "orq/101", ValorTaiga{
		Titulo: "Story 101", Status: "In progress", URL: "https://taiga.local/101",
		Epicos: []EpicoTaiga{{Ref: 7, Titulo: "Épico 7", URL: "https://taiga.local/epic/7"}},
	})
	gravarTaigaCentralWebTeste(t, ctxBrunoOn, s, "sgo/201", ValorTaiga{
		Titulo: "Story 201", Status: "New", URL: "https://taiga.local/201",
	})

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

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			antigo, err := s.SnapshotWeb(tc.ctx, false)
			if err != nil {
				t.Fatalf("SnapshotWeb: %v", err)
			}
			novo, err := s.SnapshotCentralWeb(tc.ctx)
			if err != nil {
				t.Fatalf("SnapshotCentralWeb: %v", err)
			}
			antigoNorm := normalizarSnapshotParaCentralWeb(antigo)
			novoNorm := normalizarSnapshotParaCentralWeb(novo)
			if !reflect.DeepEqual(antigoNorm, novoNorm) {
				bAnt, _ := json.MarshalIndent(antigoNorm, "", "  ")
				bNov, _ := json.MarshalIndent(novoNorm, "", "  ")
				t.Fatalf("divergência entre SnapshotWeb(false) e SnapshotCentralWeb:\n--- ANTIGO ---\n%s\n--- NOVO ---\n%s", bAnt, bNov)
			}
		})
	}
}

func TestSnapshotCentralWebSemOndasESemUS(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	co := coord(t, s, "c1", "wA:p1", "orq")

	// 1. Sem ondas abertas.
	swVazio, err := s.SnapshotCentralWeb(ctx)
	if err != nil {
		t.Fatalf("sem ondas: %v", err)
	}
	if len(swVazio.Coordenadores) != 1 || len(swVazio.Coordenadores[0].Ondas) != 0 {
		t.Fatalf("coordenadores inesperados: %+v", swVazio.Coordenadores)
	}

	// 2. Onda aberta sem US (cenário defensivo de banco legado/importado sem linhas em us).
	var oID int64
	if err := s.db.QueryRowContext(ctx, `INSERT INTO onda (coordenador, titulo, autorizacao_ate, ordem, criada_em) VALUES ($1, 'Vazia', 'mr-pronta', 'livre', '2026-12-26T12:00:00Z') RETURNING id`, co.Nome).Scan(&oID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnviarMensagem(ctx, oID, "oi", "ana"); err != nil {
		t.Fatal(err)
	}
	antigo, err := s.SnapshotWeb(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	novo, err := s.SnapshotCentralWeb(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalizarSnapshotParaCentralWeb(antigo), normalizarSnapshotParaCentralWeb(novo)) {
		t.Fatalf("divergência com onda sem US:\nantigo=%+v\nnovo=%+v", antigo, novo)
	}
}

func TestSnapshotCentralWebConsultasConstantes(t *testing.T) {
	type escala struct {
		nome     string
		coords   int
		ondas    int
		usPorOnd int
	}
	escalas := []escala{
		{nome: "pequeno", coords: 2, ondas: 2, usPorOnd: 2},
		{nome: "medio", coords: 6, ondas: 4, usPorOnd: 6},
		{nome: "grande", coords: 16, ondas: 8, usPorOnd: 8},
	}

	var queriesAntes, queriesDepois []int
	for _, esc := range escalas {
		t.Run(esc.nome, func(t *testing.T) {
			s := novoStore(t)
			ctxAna := pessoa(t, s, "ana", "Ana", true)
			ctxMaq := naMaquina(ctxAna, "maq-1", "host-1")
			pulsar(t, s, ctxMaq)

			coords := make([]Coordenador, esc.coords)
			panes := map[string]PaneHerdr{}
			for i := 0; i < esc.coords; i++ {
				paneID := fmt.Sprintf("wA:p%d", i+1)
				c, err := s.RegistrarCoord(ctxMaq, Registro{
					Nome: fmt.Sprintf("coord-%02d", i+1), Pane: paneID, Workspace: "wA", Projeto: "orq",
				})
				if err != nil {
					t.Fatal(err)
				}
				coords[i] = c
				panes[paneID] = PaneHerdr{Status: "idle", Rotulo: fmt.Sprintf("rotulo-%02d", i+1), WorkspaceID: "wA"}
			}
			gravarHerdrCentralWebTeste(t, ctxMaq, s, panes)

			refSeq := 1
			for i := 0; i < esc.ondas; i++ {
				co := coords[i%len(coords)]
				var usRefs []refs.US
				for j := 0; j < esc.usPorOnd; j++ {
					usRefs = append(usRefs, refs.US{Projeto: "orq", Ref: refSeq})
					refSeq++
				}
				o, err := s.CriarOnda(ctxMaq, co, NovaOnda{
					Titulo: fmt.Sprintf("Onda %d", i+1),
					US:     usRefs,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.EnviarMensagem(ctxAna, o.ID, "status?", ""); err != nil {
					t.Fatal(err)
				}
				for j, u := range usRefs {
					gravarTaigaCentralWebTeste(t, ctxMaq, s, u.Chave(), ValorTaiga{Titulo: fmt.Sprintf("US %d", u.Ref), Status: "In progress"})
					mrURL := fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", u.Ref)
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

			ctxObsAntes, nAntes, dAntes := contarSQL(ctxAna)
			if _, err := s.SnapshotWeb(ctxObsAntes, false); err != nil {
				t.Fatalf("SnapshotWeb: %v", err)
			}
			ctxObsDepois, nDepois, dDepois := contarSQL(ctxAna)
			if _, err := s.SnapshotCentralWeb(ctxObsDepois); err != nil {
				t.Fatalf("SnapshotCentralWeb: %v", err)
			}
			t.Logf("escala=%s (coords=%d ondas=%d us=%d): antes=%d queries (%v), depois=%d queries (%v)",
				esc.nome, esc.coords, esc.ondas, esc.ondas*esc.usPorOnd, *nAntes, *dAntes, *nDepois, *dDepois)

			if *nDepois > 16 {
				t.Fatalf("SnapshotCentralWeb executou %d queries (limite constante <= 16)", *nDepois)
			}
			queriesAntes = append(queriesAntes, *nAntes)
			queriesDepois = append(queriesDepois, *nDepois)
		})
	}

	if !(queriesAntes[2] > queriesAntes[1] && queriesAntes[1] > queriesAntes[0]) {
		t.Fatalf("esperava crescimento de queries em SnapshotWeb: %v", queriesAntes)
	}
	if queriesDepois[0] != queriesDepois[1] || queriesDepois[1] != queriesDepois[2] {
		t.Fatalf("esperava contagem constante de queries em SnapshotCentralWeb, obteve %v", queriesDepois)
	}
}

func ptrInt(v int) *int { return &v }
