package central

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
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

func TestPaginaPendenciasWebAtuaisHistoricoVisibilidadeEConstante(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return baseT }

	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	uBia, err := st.GarantirUsuario(ctx, "bia", "Bia Lima")
	if err != nil {
		t.Fatal(err)
	}
	uGil := Usuario{ID: "gil", Nome: "Gil Gerente", Gerente: true}
	if _, err := st.GarantirUsuario(ctx, "gil", "Gil Gerente"); err != nil {
		t.Fatal(err)
	}

	ctxAna := ComMaquina(ComUsuario(ctx, uAna), MaquinaLocal{Chave: "ana-m1", Hostname: "desk-ana"})
	ctxBia := ComMaquina(ComUsuario(ctx, uBia), MaquinaLocal{Chave: "bia-m1", Hostname: "desk-bia"})
	ctxGil := ComUsuario(ctx, uGil)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PulsarMaquina(ctxBia); err != nil {
		t.Fatal(err)
	}

	// Onda aberta da Ana com projeto "ativo" (25 não respondidas + 2 respondidas + 2 resolvidas).
	coAna, err := st.RegistrarCoord(ctxAna, Registro{Nome: "ca", Projeto: "ativo"})
	if err != nil {
		t.Fatal(err)
	}
	oAnaAtiva, err := st.CriarOnda(ctxAna, coAna, NovaOnda{
		Titulo: "Onda Ativa Ana",
		US:     []refs.US{{Projeto: "ativo", Ref: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Onda aberta da Ana sem pendência (deve permanecer na cascata de Atuais).
	coVazia, err := st.RegistrarCoord(ctxAna, Registro{Nome: "cv", Projeto: "sempend"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxAna, coVazia, NovaOnda{
		Titulo: "Onda Sem Pendencia",
		US:     []refs.US{{Projeto: "sempend", Ref: 20}},
	}); err != nil {
		t.Fatal(err)
	}
	// Onda encerrada da Ana com projeto exclusivo "legado" (só pendência resolvida).
	coLeg, err := st.RegistrarCoord(ctxAna, Registro{Nome: "cleg", Projeto: "legado"})
	if err != nil {
		t.Fatal(err)
	}
	oAnaLeg, err := st.CriarOnda(ctxAna, coLeg, NovaOnda{
		Titulo: "Onda Legada Ana",
		US:     []refs.US{{Projeto: "legado", Ref: 30}},
	})
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(1 * time.Second) }
	pLeg, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "legado", Ref: 30}, "duvida", "Legada resolvida", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: "legado", Ref: 30}, Numero: pLeg.Numero}, "feito"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAna, "", oAnaLeg.ID); err != nil {
		t.Fatal(err)
	}

	// Onda da Bia (não pode vazar para Ana, mas aparece para Gerente).
	coBia, err := st.RegistrarCoord(ctxBia, Registro{Nome: "cb", Projeto: "privado-bia"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxBia, coBia, NovaOnda{
		Titulo: "Onda Bia",
		US:     []refs.US{{Projeto: "privado-bia", Ref: 40}},
	}); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(2 * time.Second) }
	if _, err := st.AbrirPendencia(ctxBia, nil, refs.US{Projeto: "privado-bia", Ref: 40}, "autorizacao", "Pendencia Bia", ""); err != nil {
		t.Fatal(err)
	}

	// 25 não respondidas + 2 respondidas + 2 resolvidas na onda ativa da Ana.
	for i := 1; i <= 25; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(10+i) * time.Second) }
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "ativo", Ref: 10}, "duvida", fmt.Sprintf("aberta-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(50+i) * time.Second) }
		p, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "ativo", Ref: 10}, "decisao", fmt.Sprintf("resp-%02d", i), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResponderPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: "ativo", Ref: 10}, Numero: p.Numero}, Resposta{Texto: "ok", Por: "ana"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(60+i) * time.Second) }
		p, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "ativo", Ref: 10}, "autorizacao", fmt.Sprintf("res-%02d", i), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResolverPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: "ativo", Ref: 10}, Numero: p.Numero}, "ok"); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Aba Atuais da Ana: 25 não respondidas (pág. 1 = 20, mais recentes primeiro: aberta-25 .. aberta-06).
	var qAtuais int
	st.ObservadorSQL = func(string) { qAtuais++ }
	at1, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasAtuais, Pagina: 1, Limite: 20})
	st.ObservadorSQL = nil
	if err != nil {
		t.Fatalf("Atuais p1: %v", err)
	}
	if at1.Total != 25 || at1.Paginas != 2 || at1.Pagina != 1 || len(at1.Itens) != 20 || at1.Normalizado {
		t.Fatalf("Atuais p1 = total:%d pag:%d/%d itens:%d norm:%v", at1.Total, at1.Pagina, at1.Paginas, len(at1.Itens), at1.Normalizado)
	}
	if at1.Itens[0].Texto != "aberta-25" || at1.Itens[19].Texto != "aberta-06" {
		t.Errorf("ordem Atuais p1: primeiro=%q ultimo=%q", at1.Itens[0].Texto, at1.Itens[19].Texto)
	}
	for _, it := range at1.Itens {
		if it.Estado != EstadoAberta {
			t.Errorf("Atuais retornou estado %q (%s)", it.Estado, it.Texto)
		}
	}
	if len(at1.OndasAbertas) != 2 {
		t.Errorf("OndasAbertas = %d, quer 2 (incluindo onda sem pendência)", len(at1.OndasAbertas))
	}
	if qAtuais > 16 {
		t.Errorf("Atuais executou %d queries, esperado <= 16", qAtuais)
	}

	// 2. Clamp de página fora do intervalo em Atuais.
	atClamp, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasAtuais, Pagina: 99, Limite: 20})
	if err != nil {
		t.Fatalf("Atuais clamp: %v", err)
	}
	if atClamp.Pagina != 2 || !atClamp.Normalizado || len(atClamp.Itens) != 5 || atClamp.Itens[0].Texto != "aberta-05" {
		t.Fatalf("Atuais clamp = pag:%d norm:%v itens:%d", atClamp.Pagina, atClamp.Normalizado, len(atClamp.Itens))
	}

	// 3. Aba Histórico da Ana: 30 pendências (1 legada + 25 abertas + 2 respondidas + 2 resolvidas),
	// ordenadas por aberta_em DESC, id DESC; ProjetosHistorico inclui "legado" e "ativo", sem "privado-bia".
	var qHist int
	st.ObservadorSQL = func(string) { qHist++ }
	hi1, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasHistorico, Pagina: 1, Limite: 20})
	st.ObservadorSQL = nil
	if err != nil {
		t.Fatalf("Histórico p1: %v", err)
	}
	if hi1.Total != 30 || hi1.Paginas != 2 || len(hi1.Itens) != 20 {
		t.Fatalf("Histórico p1 = total:%d pag:%d/%d itens:%d", hi1.Total, hi1.Pagina, hi1.Paginas, len(hi1.Itens))
	}
	if hi1.Itens[0].Texto != "res-02" || hi1.Itens[0].Estado != EstadoResolvida || hi1.Itens[2].Texto != "resp-02" || hi1.Itens[2].Estado != EstadoRespondida || hi1.Itens[4].Texto != "aberta-25" {
		t.Errorf("ordem/estados Histórico p1 inesperados: [0]=%s(%s) [2]=%s(%s) [4]=%s(%s)",
			hi1.Itens[0].Texto, hi1.Itens[0].Estado, hi1.Itens[2].Texto, hi1.Itens[2].Estado, hi1.Itens[4].Texto, hi1.Itens[4].Estado)
	}
	if fmt.Sprint(hi1.ProjetosHistorico) != "[ativo legado]" {
		t.Errorf("ProjetosHistorico Ana = %v, quer [ativo legado]", hi1.ProjetosHistorico)
	}
	if qHist > 16 {
		t.Errorf("Histórico executou %d queries, esperado <= 16", qHist)
	}

	// 4. Histórico filtrado por projeto de onda encerrada + filtro Onda dígitos e inválidos.
	hiLeg, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasHistorico, Projeto: "legado", Onda: strconv.FormatInt(oAnaLeg.ID, 10)})
	if err != nil {
		t.Fatalf("Histórico legado: %v", err)
	}
	if hiLeg.Total != 1 || hiLeg.Normalizado || hiLeg.Itens[0].Texto != "Legada resolvida" {
		t.Fatalf("Histórico legado = total:%d norm:%v itens:%v", hiLeg.Total, hiLeg.Normalizado, hiLeg.Itens)
	}
	for _, ondaInv := range []string{"abc", "1e3", "-5", "12.5", "0", "99999999999999999999999"} {
		hiInv, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasHistorico, Onda: ondaInv, Coord: "ca", Usuario: "ana"})
		if err != nil {
			t.Fatalf("Histórico onda=%q: %v", ondaInv, err)
		}
		if !hiInv.Normalizado || hiInv.Onda != "" || hiInv.Coord != "" || hiInv.Usuario != "" {
			t.Errorf("onda=%q não normalizou corretamente: norm=%v onda=%q coord=%q user=%q", ondaInv, hiInv.Normalizado, hiInv.Onda, hiInv.Coord, hiInv.Usuario)
		}
	}
	// Zeros à esquerda normalizam para forma canônica.
	hiZero, err := st.PaginaPendenciasWeb(ComUsuario(ctx, uAna), FiltroPendenciasWeb{Aba: AbaPendenciasHistorico, Onda: fmt.Sprintf("00%d", oAnaAtiva.ID)})
	if err != nil {
		t.Fatalf("Histórico zeros à esquerda: %v", err)
	}
	if !hiZero.Normalizado || hiZero.Onda != strconv.FormatInt(oAnaAtiva.ID, 10) || hiZero.Total != 29 {
		t.Errorf("Histórico zeros à esquerda = norm:%v onda:%q total:%d", hiZero.Normalizado, hiZero.Onda, hiZero.Total)
	}

	// 5. Gerente vê projetos de ambos e pendências de ambos.
	hiGil, err := st.PaginaPendenciasWeb(ctxGil, FiltroPendenciasWeb{Aba: AbaPendenciasHistorico, Gerente: true})
	if err != nil {
		t.Fatalf("Histórico gerente: %v", err)
	}
	if hiGil.Total != 31 || fmt.Sprint(hiGil.ProjetosHistorico) != "[ativo legado privado-bia]" {
		t.Errorf("Histórico gerente = total:%d projetos:%v", hiGil.Total, hiGil.ProjetosHistorico)
	}
}
