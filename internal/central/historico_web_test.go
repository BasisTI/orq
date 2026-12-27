package central

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func resumoEsperadoDoSnapshot(snap Snapshot) ResumoCabecalhoWeb {
	tons := make(map[string]int, len(snap.Projetos))
	for _, p := range snap.Projetos {
		tons[p.Projeto] = p.Indice
	}
	porProjeto := map[string]int{}
	total := 0
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			total++
			vistos := map[string]bool{}
			for _, u := range o.US {
				if !vistos[u.Projeto] {
					vistos[u.Projeto] = true
					porProjeto[u.Projeto]++
				}
			}
		}
	}
	slugs := make([]string, 0, len(porProjeto))
	for s := range porProjeto {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	projetos := make([]ProjetoAbaWeb, 0, len(slugs))
	for _, s := range slugs {
		projetos = append(projetos, ProjetoAbaWeb{
			Projeto: s,
			Ondas:   porProjeto[s],
			Indice:  tons[s],
		})
	}
	pend := 0
	for _, p := range snap.PendenciasAbertas {
		if p.Estado == EstadoAberta {
			pend++
		}
	}
	return ResumoCabecalhoWeb{
		TotalOndasAbertas: total,
		Projetos:          projetos,
		PendenciasAbertas: pend,
		Maquinas:          snap.Maquinas,
	}
}

func TestResumoCabecalhoWebEquivalenteAoSnapshot(t *testing.T) {
	s := novoStore(t)
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return agora }

	ana := pessoa(t, s, "sub-ana", "Ana", false)
	bia := pessoa(t, s, "sub-bia", "Bia", false)
	gil := pessoa(t, s, "sub-gil", "Gil", true)

	// Máquinas: Ana tem 1 online e 1 offline; Bia tem 1 online.
	anaM1 := ComMaquina(ana, MaquinaLocal{Chave: "k-ana-1", Hostname: "desk-ana"})
	anaM2 := ComMaquina(ana, MaquinaLocal{Chave: "k-ana-2", Hostname: "note-ana"})
	biaM1 := ComMaquina(bia, MaquinaLocal{Chave: "k-bia-1", Hostname: "desk-bia"})

	s.Now = func() time.Time { return agora.Add(-10 * time.Minute) }
	if _, err := s.PulsarMaquina(anaM2); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return agora }
	if _, err := s.PulsarMaquina(anaM1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PulsarMaquina(biaM1); err != nil {
		t.Fatal(err)
	}

	// Coordenadores e ondas da Ana:
	// 1. Onda aberta com 2 US de alfa e 1 US de beta (deve contar 1 em alfa e 1 em beta).
	coAna1, err := s.RegistrarCoord(anaM1, Registro{Nome: "ca1", Pane: "wA:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(anaM1, coAna1, NovaOnda{
		Titulo: "Onda mista Ana",
		US:     []refs.US{{Projeto: "alfa", Ref: 10}, {Projeto: "alfa", Ref: 11}, {Projeto: "beta", Ref: 20}},
	}); err != nil {
		t.Fatal(err)
	}
	// 2. Segunda onda aberta da Ana em outra máquina (projeto alfa), validando filtro por máquina e soma entre ondas.
	coAna2, err := s.RegistrarCoord(anaM2, Registro{Nome: "ca2", Pane: "wA:p2", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(anaM2, coAna2, NovaOnda{Titulo: "Onda M2 Ana", US: []refs.US{{Projeto: "alfa", Ref: 12}}}); err != nil {
		t.Fatal(err)
	}
	// 3. Onda encerrada com 1 pendência aberta sem resposta e 1 respondida.
	coAna3, err := s.RegistrarCoord(anaM1, Registro{Nome: "ca3", Pane: "wA:p3", Projeto: "delta"})
	if err != nil {
		t.Fatal(err)
	}
	oEnc, err := s.CriarOnda(anaM1, coAna3, NovaOnda{
		Titulo: "Onda encerrada Ana",
		US:     []refs.US{{Projeto: "delta", Ref: 30}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(anaM1, nil, refs.US{Projeto: "delta", Ref: 30}, "duvida", "aberta em encerrada", ""); err != nil {
		t.Fatal(err)
	}
	pEncResp, err := s.AbrirPendencia(anaM1, nil, refs.US{Projeto: "delta", Ref: 30}, "duvida", "respondida em encerrada", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(anaM1, nil, refs.Pend{US: refs.US{Projeto: "delta", Ref: 30}, Numero: pEncResp.Numero}, Resposta{Texto: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(anaM1, coAna3.Nome, oEnc.ID); err != nil {
		t.Fatal(err)
	}

	// Pendências na onda aberta da Ana: 1 aberta, 1 respondida, 1 resolvida.
	if _, err := s.AbrirPendencia(anaM1, nil, refs.US{Projeto: "alfa", Ref: 10}, "duvida", "aberta ana", ""); err != nil {
		t.Fatal(err)
	}
	pAnaResp, err := s.AbrirPendencia(anaM1, nil, refs.US{Projeto: "alfa", Ref: 10}, "duvida", "respondida ana", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResponderPendencia(anaM1, nil, refs.Pend{US: refs.US{Projeto: "alfa", Ref: 10}, Numero: pAnaResp.Numero}, Resposta{Texto: "ok"}); err != nil {
		t.Fatal(err)
	}
	pAnaRes, err := s.AbrirPendencia(anaM1, nil, refs.US{Projeto: "beta", Ref: 20}, "duvida", "resolvida ana", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(anaM1, nil, refs.Pend{US: refs.US{Projeto: "beta", Ref: 20}, Numero: pAnaRes.Numero}, "feito"); err != nil {
		t.Fatal(err)
	}

	// Bia: 1 onda aberta em gama com 1 pendência aberta.
	coBia, err := s.RegistrarCoord(biaM1, Registro{Nome: "cb1", Pane: "wB:p1", Projeto: "gama"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(biaM1, coBia, NovaOnda{
		Titulo: "Onda Bia",
		US:     []refs.US{{Projeto: "gama", Ref: 40}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbrirPendencia(biaM1, nil, refs.US{Projeto: "gama", Ref: 40}, "autorizacao", "aberta bia", ""); err != nil {
		t.Fatal(err)
	}

	// Gil (gerente): 1 onda aberta em alfa.
	coGil, err := s.RegistrarCoord(gil, Registro{Nome: "cg1", Pane: "wG:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(gil, coGil, NovaOnda{
		Titulo: "Onda Gil",
		US:     []refs.US{{Projeto: "alfa", Ref: 50}},
	}); err != nil {
		t.Fatal(err)
	}

	casos := []struct {
		nome string
		ctx  context.Context
	}{
		{"ana_dev", ana},
		{"ana_maquina_so_proprias", soProprias(anaM1)},
		{"bia_dev", bia},
		{"gil_gerente", gil},
		{"gil_so_proprias", soProprias(gil)},
		{"sem_usuario", context.Background()},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			snap, err := s.Snapshot(tc.ctx, false)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			got, err := s.ResumoCabecalhoWeb(tc.ctx)
			if err != nil {
				t.Fatalf("ResumoCabecalhoWeb: %v", err)
			}
			want := resumoEsperadoDoSnapshot(snap)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ResumoCabecalhoWeb divergiu do Snapshot:\ngot:  %+v\nwant: %+v", got, want)
			}
		})
	}
}

func TestPaginaHistoricoWebPaginacaoBordasEVisibilidade(t *testing.T) {
	s := novoStore(t)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return base }

	ana := pessoa(t, s, "sub-ana", "Ana", false)
	bia := pessoa(t, s, "sub-bia", "Bia", false)
	gil := pessoa(t, s, "sub-gil", "Gil", true)

	// Vazio antes de criar dados.
	vazio, err := s.PaginaHistoricoWeb(ana, 1, 20)
	if err != nil {
		t.Fatalf("PaginaHistoricoWeb vazio: %v", err)
	}
	if vazio.Total != 0 || vazio.Pagina != 1 || vazio.Paginas != 1 || len(vazio.Itens) != 0 {
		t.Fatalf("vazio = %+v, quer Total=0 Pagina=1 Paginas=1 Itens=[]", vazio)
	}

	coAna, err := s.RegistrarCoord(ana, Registro{Nome: "ca", Pane: "wA:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(ana, coAna, NovaOnda{Titulo: "Onda Ana", US: []refs.US{{Projeto: "alfa", Ref: 1}}}); err != nil {
		t.Fatal(err)
	}
	coBia, err := s.RegistrarCoord(bia, Registro{Nome: "cb", Pane: "wB:p1", Projeto: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(bia, coBia, NovaOnda{Titulo: "Onda Bia", US: []refs.US{{Projeto: "beta", Ref: 2}}}); err != nil {
		t.Fatal(err)
	}

	// 25 pendências resolvidas da Ana (com empates de resolvida_em e variação de TemDetalhe).
	for i := 0; i < 25; i++ {
		// Empata timestamp a cada par para validar desempate por p.id DESC.
		s.Now = func() time.Time { return base.Add(time.Duration(i/2) * time.Minute) }
		if i%3 == 0 {
			p, err := s.AbrirPendencia(ana, nil, refs.US{Projeto: "alfa", Ref: 1}, "duvida", fmt.Sprintf("ana sem detalhe %d", i), "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolverPendencia(ana, nil, refs.Pend{US: refs.US{Projeto: "alfa", Ref: 1}, Numero: p.Numero}, "ok"); err != nil {
				t.Fatal(err)
			}
		} else {
			res, err := s.RegistrarPendencia(ana, NovaPendencia{
				US:      refs.US{Projeto: "alfa", Ref: 1},
				Tipo:    "decisao",
				Titulo:  fmt.Sprintf("ana com detalhe %d", i),
				Autor:   "w",
				Detalhe: "contexto detalhado",
				Opcoes:  []Opcao{{ID: 1, Titulo: "Sim"}, {ID: 2, Titulo: "Não"}},
				Slug:    fmt.Sprintf("ana-%d", i),
				Hash:    fmt.Sprintf("h-%d", i),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolverPendencia(ana, nil, refs.Pend{US: refs.US{Projeto: "alfa", Ref: 1}, Numero: res.Pendencia.Numero}, "ok"); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 10 pendências resolvidas da Bia.
	for i := 0; i < 10; i++ {
		s.Now = func() time.Time { return base.Add(time.Duration(20+i) * time.Minute) }
		p, err := s.AbrirPendencia(bia, nil, refs.US{Projeto: "beta", Ref: 2}, "autorizacao", fmt.Sprintf("bia %d", i), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResolverPendencia(bia, nil, refs.Pend{US: refs.US{Projeto: "beta", Ref: 2}, Numero: p.Numero}, "ok"); err != nil {
			t.Fatal(err)
		}
	}

	// Ana vê apenas suas 25 pendências, em 2 páginas (20 e 5), na mesma ordem de ListarPendencias.
	esperadoAna, err := s.ListarPendencias(ana, FiltroPendencias{Resolvidas: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(esperadoAna) != 25 {
		t.Fatalf("esperadoAna = %d, quer 25", len(esperadoAna))
	}

	p1, err := s.PaginaHistoricoWeb(ana, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.PaginaHistoricoWeb(ana, 2, 20)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Total != 25 || p1.Pagina != 1 || p1.Paginas != 2 || len(p1.Itens) != 20 {
		t.Fatalf("ana p1 = Total:%d Pag:%d/%d Itens:%d", p1.Total, p1.Pagina, p1.Paginas, len(p1.Itens))
	}
	if p2.Total != 25 || p2.Pagina != 2 || p2.Paginas != 2 || len(p2.Itens) != 5 {
		t.Fatalf("ana p2 = Total:%d Pag:%d/%d Itens:%d", p2.Total, p2.Pagina, p2.Paginas, len(p2.Itens))
	}
	juntas := append(append([]Pendencia{}, p1.Itens...), p2.Itens...)
	for i, got := range juntas {
		want := esperadoAna[i]
		if got.ID != want.ID || got.US != want.US || got.Tipo != want.Tipo || got.Texto != want.Texto || got.TemDetalhe != want.TemDetalhe || got.Estado != EstadoResolvida {
			t.Errorf("ana item[%d] = %+v, quer %+v", i, got, want)
		}
		if (got.ResolvidaEm == nil) != (want.ResolvidaEm == nil) || (got.ResolvidaEm != nil && *got.ResolvidaEm != *want.ResolvidaEm) {
			t.Errorf("ana item[%d] ResolvidaEm = %v, quer %v", i, got.ResolvidaEm, want.ResolvidaEm)
		}
	}

	// Clamping de limites: <1 vira 1, >Paginas vira Paginas.
	pZero, err := s.PaginaHistoricoWeb(ana, 0, 20)
	if err != nil || pZero.Pagina != 1 || len(pZero.Itens) != 20 {
		t.Errorf("pagina=0: %+v, err=%v", pZero, err)
	}
	pAlta, err := s.PaginaHistoricoWeb(ana, 99, 20)
	if err != nil || pAlta.Pagina != 2 || len(pAlta.Itens) != 5 {
		t.Errorf("pagina=99: %+v, err=%v", pAlta, err)
	}

	// Gerente vê todas as 35 pendências (20 na p1, 15 na p2), na mesma ordem de ListarPendencias.
	esperadoGil, err := s.ListarPendencias(gil, FiltroPendencias{Resolvidas: true})
	if err != nil {
		t.Fatal(err)
	}
	g1, err := s.PaginaHistoricoWeb(gil, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	g2, err := s.PaginaHistoricoWeb(gil, 2, 20)
	if err != nil {
		t.Fatal(err)
	}
	if g1.Total != 35 || g1.Paginas != 2 || len(g1.Itens) != 20 || len(g2.Itens) != 15 {
		t.Fatalf("gil = p1(%d/%d, %d) p2(%d/%d, %d)", g1.Pagina, g1.Paginas, len(g1.Itens), g2.Pagina, g2.Paginas, len(g2.Itens))
	}
	juntasGil := append(append([]Pendencia{}, g1.Itens...), g2.Itens...)
	for i, got := range juntasGil {
		if got.Chave != esperadoGil[i].Chave {
			t.Errorf("gil item[%d] = %s, quer %s", i, got.Chave, esperadoGil[i].Chave)
		}
	}
}
