package central

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func abrirStorePendWebTeste(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestPendenciasWebParidadeEVisibilidade(t *testing.T) {
	ctx := context.Background()
	st := abrirStorePendWebTeste(t)
	agora := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }

	// Dois desenvolvedores (ana, bruno) e um gerente (carla).
	ana, err := st.EntrarUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	bruno, err := st.EntrarUsuario(ctx, "bruno", "Bruno Lima")
	if err != nil {
		t.Fatal(err)
	}
	carla, err := st.EntrarUsuario(ctx, "carla", "Carla Gerente")
	if err != nil {
		t.Fatal(err)
	}
	carla.Gerente = true
	ctxAna := ComUsuario(ctx, ana)
	ctxBruno := ComUsuario(ctx, bruno)
	ctxCarla := ComUsuario(ctx, carla)

	ctxAnaMaq1 := ComMaquina(ctxAna, MaquinaLocal{Chave: "ana-m1", Hostname: "desk-ana-1"})
	ctxAnaMaq2 := ComMaquina(ctxAna, MaquinaLocal{Chave: "ana-m2", Hostname: "desk-ana-2"})
	ctxBrunoMaq := ComMaquina(ctxBruno, MaquinaLocal{Chave: "bruno-m1", Hostname: "desk-bruno"})

	if _, err := st.PulsarMaquina(ctxAnaMaq1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxAnaMaq2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxBrunoMaq); err != nil {
		t.Fatal(err)
	}

	// Ana: onda aberta com 2 US do mesmo projeto + 1 de outro, na máquina 1.
	cA1, err := st.RegistrarCoord(ctxAnaMaq1, Registro{Nome: "coord-a1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxAnaMaq1, cA1, NovaOnda{
		Titulo: "Onda aberta Ana",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US: []refs.US{
			{Projeto: "alfa", Ref: 10},
			{Projeto: "alfa", Ref: 11},
			{Projeto: "beta", Ref: 12},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Ana: onda aberta sem pendências na máquina 2.
	cA2, err := st.RegistrarCoord(ctxAnaMaq2, Registro{Nome: "coord-a2", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxAnaMaq2, cA2, NovaOnda{
		Titulo: "Onda sem pendencias Ana",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "alfa", Ref: 15}},
	}); err != nil {
		t.Fatal(err)
	}
	// Ana: onda encerrada com 2 pendências abertas (1 aberta, 1 respondida) na máquina 1.
	oAnaEnc, err := st.CriarOnda(ctxAnaMaq1, cA1, NovaOnda{
		Titulo: "Onda encerrada Ana",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "gama", Ref: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AbrirPendencia(ctxAnaMaq1, nil, refs.US{Projeto: "gama", Ref: 20}, "duvida", "Pergunta em onda encerrada", ""); err != nil {
		t.Fatal(err)
	}
	pEnc2, err := st.AbrirPendencia(ctxAnaMaq1, nil, refs.US{Projeto: "gama", Ref: 20}, "autorizacao", "Autorizacao em onda encerrada", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctxAnaMaq1, nil, refs.Pend{US: refs.US{Projeto: "gama", Ref: 20}, Numero: pEnc2.Numero}, Resposta{Por: ana.ID, Texto: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAnaMaq1, cA1.Nome, oAnaEnc.ID); err != nil {
		t.Fatal(err)
	}

	// Ana: pendência de lote na onda aberta.
	if _, err := st.RegistrarPendencia(ctxAnaMaq1, NovaPendencia{
		US:      refs.US{Projeto: "alfa", Ref: 10},
		Tipo:    "decisao",
		Titulo:  "Lote de decisoes",
		Autor:   "coord-a1",
		Detalhe: "## Lote",
		Slug:    "lote-1",
		Hash:    "hash-lote-1",
		Lote:    &LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/1", Ciclo: 1, Rodada: 1},
		Itens: []NovoItemPendencia{
			{
				Codigo:       "I1",
				Titulo:       "Item 1",
				ClasseCausa:  ptr("arquitetura"),
				Efeito:       "efeito 1",
				Recomendacao: "rec 1",
				Opcoes:       []Opcao{{ID: 1, Titulo: "Sim", Recomendada: true}, {ID: 2, Titulo: "Nao"}},
			},
			{
				Codigo:       "I2",
				Titulo:       "Item 2",
				ClasseCausa:  ptr("teste"),
				Efeito:       "efeito 2",
				Recomendacao: "rec 2",
				Opcoes:       []Opcao{{ID: 1, Titulo: "Prosseguir", Recomendada: true}, {ID: 2, Titulo: "Adiar"}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Bruno: onda aberta com pendência aberta na máquina de Bruno.
	cB1, err := st.RegistrarCoord(ctxBrunoMaq, Registro{Nome: "coord-b1", Projeto: "delta"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxBrunoMaq, cB1, NovaOnda{
		Titulo: "Onda Bruno",
		Ate:    "mr-pronta",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "delta", Ref: 30}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AbrirPendencia(ctxBrunoMaq, nil, refs.US{Projeto: "delta", Ref: 30}, "duvida", "Duvida do Bruno", ""); err != nil {
		t.Fatal(err)
	}

	// Cache de fontes (Herdr e Taiga).
	if err := st.GravarCache(ctxAnaMaq1, FonteHerdr, "", SessaoHerdr{Panes: map[string]PaneHerdr{}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.GravarCache(ctxAnaMaq1, FonteTaiga, "alfa/10", ValorTaiga{Titulo: "US 10", Status: "In Progress"}, nil); err != nil {
		t.Fatal(err)
	}

	casos := []struct {
		nome string
		ctx  context.Context
	}{
		{"desenvolvedor_ana", ctxAna},
		{"desenvolvedor_bruno", ctxBruno},
		{"gerente_carla", ctxCarla},
		{"sem_usuario", ctx},
		{"so_proprias_maquina_ana1", soProprias(ctxAnaMaq1)},
		{"so_proprias_maquina_ana2", soProprias(ctxAnaMaq2)},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			snap, err := st.Snapshot(tc.ctx, false)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			pw, err := st.PendenciasWeb(tc.ctx)
			if err != nil {
				t.Fatalf("PendenciasWeb: %v", err)
			}

			// 1. Pendências abertas idênticas.
			if !reflect.DeepEqual(pw.PendenciasAbertas, snap.PendenciasAbertas) {
				t.Errorf("PendenciasAbertas diferem:\ngot:  %+v\nwant: %+v", pw.PendenciasAbertas, snap.PendenciasAbertas)
			}
			// 2. Tons de projeto idênticos.
			if !reflect.DeepEqual(pw.Projetos, snap.Projetos) {
				t.Errorf("Projetos diferem:\ngot:  %+v\nwant: %+v", pw.Projetos, snap.Projetos)
			}
			// 3. Máquinas visíveis idênticas.
			if !reflect.DeepEqual(pw.Maquinas, snap.Maquinas) {
				t.Errorf("Maquinas diferem:\ngot:  %+v\nwant: %+v", pw.Maquinas, snap.Maquinas)
			}
			// 4. Fontes idênticas.
			if !reflect.DeepEqual(pw.Fontes, snap.Fontes) {
				t.Errorf("Fontes diferem:\ngot:  %+v\nwant: %+v", pw.Fontes, snap.Fontes)
			}

			// 5. Ondas esperadas: abertas do snapshot + encerradas das pendências abertas via VerOnda.
			esperadas := map[int64]OndaPendencia{}
			for _, co := range snap.Coordenadores {
				for _, o := range co.Ondas {
					if o.EncerradaEm != nil {
						continue
					}
					pm := map[string]bool{}
					for _, u := range o.US {
						pm[u.Projeto] = true
					}
					var projs []string
					for p := range pm {
						projs = append(projs, p)
					}
					sort.Strings(projs)
					esperadas[o.ID] = OndaPendencia{
						ID: o.ID, Coordenador: o.Coordenador, Titulo: o.Titulo,
						Encerrada: false, Dono: o.Dono, Maquina: o.Maquina, Projetos: projs,
					}
				}
			}
			for _, p := range snap.PendenciasAbertas {
				if _, ok := esperadas[p.OndaID]; ok {
					continue
				}
				o, err := st.VerOnda(tc.ctx, p.OndaID)
				if err != nil {
					t.Fatalf("VerOnda(%d): %v", p.OndaID, err)
				}
				esperadas[o.ID] = OndaPendencia{
					ID: o.ID, Coordenador: o.Coordenador, Titulo: o.Titulo,
					Encerrada: o.EncerradaEm != nil, Dono: o.Dono, Maquina: o.Maquina,
				}
			}
			wantOndas := make([]OndaPendencia, 0, len(esperadas))
			for _, o := range esperadas {
				wantOndas = append(wantOndas, o)
			}
			sort.Slice(wantOndas, func(i, j int) bool { return wantOndas[i].ID < wantOndas[j].ID })
			if !reflect.DeepEqual(pw.Ondas, wantOndas) {
				t.Errorf("Ondas diferem:\ngot:  %+v\nwant: %+v", pw.Ondas, wantOndas)
			}
		})
	}
}

func TestPendenciasWebConsultasConstantes(t *testing.T) {
	ctx := context.Background()
	st := abrirStorePendWebTeste(t)

	// Semeia 10 ondas abertas (com 5 US cada = 50 US), 4 ondas encerradas com pendências abertas
	// e 3 pendências de lote abertas.
	for i := 1; i <= 10; i++ {
		coord := fmt.Sprintf("coord-%02d", i)
		proj := fmt.Sprintf("proj-%d", (i%4)+1)
		c, err := st.RegistrarCoord(ctx, Registro{Nome: coord, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		var uss []refs.US
		for j := 1; j <= 5; j++ {
			uss = append(uss, refs.US{Projeto: proj, Ref: i*100 + j})
		}
		if _, err := st.CriarOnda(ctx, c, NovaOnda{
			Titulo: fmt.Sprintf("Onda aberta %d", i),
			Ate:    "mr-pronta",
			Ordem:  "livre",
			US:     uss,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 4 ondas encerradas com pendência aberta.
	for i := 1; i <= 4; i++ {
		coord := fmt.Sprintf("coord-enc-%d", i)
		proj := fmt.Sprintf("enc-%d", i)
		c, err := st.RegistrarCoord(ctx, Registro{Nome: coord, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		u := refs.US{Projeto: proj, Ref: 900 + i}
		o, err := st.CriarOnda(ctx, c, NovaOnda{
			Titulo: fmt.Sprintf("Onda encerrada %d", i),
			Ate:    "mr-pronta",
			Ordem:  "livre",
			US:     []refs.US{u},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AbrirPendencia(ctx, nil, u, "duvida", fmt.Sprintf("Pendencia encerrada %d", i), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.EncerrarOnda(ctx, coord, o.ID); err != nil {
			t.Fatal(err)
		}
	}

	// 3 pendências de lote abertas em US diferentes.
	for i := 1; i <= 3; i++ {
		u := refs.US{Projeto: fmt.Sprintf("proj-%d", (i%4)+1), Ref: i*100 + 1}
		if _, err := st.RegistrarPendencia(ctx, NovaPendencia{
			US:      u,
			Tipo:    "decisao",
			Titulo:  fmt.Sprintf("Lote %d", i),
			Autor:   "coord",
			Detalhe: "## Lote",
			Slug:    fmt.Sprintf("lote-%d", i),
			Hash:    fmt.Sprintf("hash-%d", i),
			Lote:    &LotePendencia{PRURL: fmt.Sprintf("https://github.com/BasisTI/orq/pull/%d", i), Ciclo: 1, Rodada: 1},
			Itens: []NovoItemPendencia{
				{Codigo: "A", Titulo: "Item A", ClasseCausa: ptr("c"), Efeito: "e", Recomendacao: "r", Opcoes: []Opcao{{ID: 1, Titulo: "Ok", Recomendada: true}, {ID: 2, Titulo: "Recusar"}}},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	var qSnap, qPend int
	st.ObservadorSQL = func(string) { qSnap++ }
	snap, err := st.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	visto := map[int64]bool{}
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			visto[o.ID] = true
		}
	}
	for _, p := range snap.PendenciasAbertas {
		if !visto[p.OndaID] {
			visto[p.OndaID] = true
			if _, err := st.VerOnda(ctx, p.OndaID); err != nil {
				t.Fatal(err)
			}
		}
	}

	st.ObservadorSQL = func(string) { qPend++ }
	pw, err := st.PendenciasWeb(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.ObservadorSQL = nil

	if len(pw.PendenciasAbertas) != 7 {
		t.Fatalf("PendenciasAbertas = %d, quer 7", len(pw.PendenciasAbertas))
	}
	if len(pw.Ondas) != 14 {
		t.Fatalf("Ondas = %d, quer 14 (10 abertas + 4 encerradas)", len(pw.Ondas))
	}
	// PendenciasWeb deve permanecer em O(1) (~11-13 consultas), enquanto Snapshot+VerOnda faz centenas.
	if qPend > 15 {
		t.Errorf("PendenciasWeb executou %d consultas SQL, esperado <= 15 (O(1))", qPend)
	}
	if qSnap <= qPend*10 {
		t.Errorf("esperava redução >10x nas consultas: Snapshot+VerOnda=%d, PendenciasWeb=%d", qSnap, qPend)
	}
	t.Logf("consultas SQL: Snapshot+VerOnda=%d vs PendenciasWeb=%d", qSnap, qPend)
}
