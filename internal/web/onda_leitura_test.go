package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

type fonteDetalhe struct {
	Fonte
	t                                  *testing.T
	id                                 int64
	total                              int
	chamadas, abas, contagens, paginas int
	filtro                             central.FiltroDiario
	falha, falhaAbas                   bool
}

func (f *fonteDetalhe) SnapshotWeb(context.Context, bool) (central.SnapshotWeb, error) {
	f.t.Fatal("detalhe pediu snapshot web global")
	return central.SnapshotWeb{}, nil
}

func (f *fonteDetalhe) Snapshot(ctx context.Context, encerradas bool) (central.Snapshot, error) {
	if encerradas {
		f.t.Fatal("abas pediram ondas encerradas")
	}
	f.abas++
	if f.falhaAbas {
		return central.Snapshot{}, errors.New("falha simulada")
	}
	return f.Fonte.Snapshot(ctx, false)
}

func (f *fonteDetalhe) OndaWeb(ctx context.Context, id int64) (*central.Onda, *central.PaneCoordApresentacao, error) {
	f.chamadas++
	if id != f.id {
		f.t.Fatalf("id recebido %d, queria %d", id, f.id)
	}
	if f.falha {
		return nil, nil, errors.New("falha simulada")
	}
	return f.Fonte.OndaWeb(ctx, id)
}

func (f *fonteDetalhe) ContarDiario(_ context.Context, co *central.Coordenador, filtro central.FiltroDiario) (int, error) {
	f.contagens++
	if co != nil || filtro != (central.FiltroDiario{OndaID: f.id}) {
		f.t.Fatalf("contagem fora da onda: %+v", filtro)
	}
	return f.total, nil
}

func (f *fonteDetalhe) Diario(_ context.Context, co *central.Coordenador, filtro central.FiltroDiario) ([]central.Evento, error) {
	f.paginas++
	if co != nil || filtro != f.filtro {
		f.t.Fatalf("filtro %+v, queria %+v", filtro, f.filtro)
	}
	return nil, nil
}

func TestDetalheLeApenasOndaEAbasAbertas(t *testing.T) {
	c := vazia(t, false)
	alvo := naMaquina(c, "ana", "mesa", "orq", 1, false)
	id := alvo.onda.ID
	_, err := c.st.EncerrarOnda(alvo.ctx, "", id)
	c.ok(err)
	c.coord("outra", "wA:p2", "outro", 2, "")
	for _, caso := range []struct {
		query  string
		total  int
		offset int
		diario bool
	}{
		{"", 10, 0, false},
		{"?aba=us", 10, 0, false},
		{"?aba=", 10, 0, false},
		{"?aba=&pagina=2", 26, 0, false},
		{"?aba=invalida", 10, 0, false},
		{"?aba=invalida&pagina=2", 26, 0, false},
		{"?pagina=-1", 0, 0, false},
		{"?pagina=0", 0, 0, false},
		{"?pagina=abc", 0, 0, false},
		{"?aba=us&pagina=2", 26, 0, false},
		{"?aba=diario&pagina=-1", 0, 0, true},
		{"?aba=diario&pagina=2", 1, 0, true},
		{"?pagina=2", 25, 0, true},
		{"?pagina=2", 26, 25, true},
		{"?pagina=99", 51, 50, true},
	} {
		f := &fonteDetalhe{
			Fonte: c.st, t: t, id: id, total: caso.total,
			filtro:    central.FiltroDiario{OndaID: id, Limite: 25, Deslocamento: caso.offset},
			falhaAbas: caso.total == 1,
		}
		c.f.srv.Leitura = f
		code, html := c.get(fmt.Sprintf("/onda/%d%s", id, caso.query))
		esperadoDiario := 0
		if caso.diario {
			esperadoDiario = 1
		}
		if code != 200 || f.chamadas != 1 || f.abas != 1 || f.contagens != esperadoDiario || f.paginas != esperadoDiario {
			t.Fatalf("query=%q status=%d leituras=%d abas=%d contagens=%d páginas=%d", caso.query, code, f.chamadas, f.abas, f.contagens, f.paginas)
		}
		contem(t, html, "Onda em mesa", "encerrada", "Pendências", "Todos", "US da Onda", "Diário")
		naoContem(t, html, "wSEGREDO", "wsSEGREDO", "paneSEGREDO")
		if strings.Contains(html, "/projeto/outro") == f.falhaAbas {
			t.Fatal("aba do projeto aberto não acompanhou a disponibilidade do snapshot")
		}
		if caso.diario {
			contem(t, html, `id="t-onda-diario"`)
			naoContem(t, html, `id="t-onda-us"`, `<div class="us-lista">`)
		} else {
			contem(t, html, `id="t-onda-us"`, `<div class="us-lista">`)
			naoContem(t, html, `id="t-onda-diario"`, `<ol class="diario">`, `<nav class="pager"`)
		}
	}
	f := &fonteDetalhe{Fonte: c.st, t: t, id: id, falha: true}
	c.f.srv.Leitura = f
	if code, _ := c.get(fmt.Sprintf("/onda/%d", id)); code != 500 || f.abas != 0 || f.contagens != 0 || f.paginas != 0 {
		t.Fatalf("erro de leitura: status=%d abas=%d", code, f.abas)
	}
}

func TestVistaOndaMantemUSNaOrdem(t *testing.T) {
	titulo, estado, agente := "Título", "aberta", "working"
	o := central.Onda{ID: 7, Coordenador: "coord", AutorizacaoAte: "merge", US: []central.US{
		{ID: "TG-8", Status: "done"},
		{ID: "TG-2", Status: "exec", DependeDe: []string{"orq/8"},
			Taiga: central.Taiga{Titulo: &titulo}, Herdr: &central.Herdr{Status: &agente},
			MRs: []central.MR{{URL: "https://exemplo/orq/pull/1", IID: 1, Estado: &estado}},
			Pendencias: []central.Pendencia{
				{US: "orq/2", Numero: 1, Estado: central.EstadoResolvida},
				{US: "orq/2", Numero: 2, Estado: central.EstadoRespondida},
				{US: "orq/2", Numero: 3, Estado: central.EstadoAberta},
			}},
	}}
	v := new(Servidor).vistaOnda(o, nil)
	if v.Feitas != 1 || len(v.US) != 2 || v.US[0].ID != "TG-8" || v.US[1].ID != "TG-2" {
		t.Fatalf("ordem ou contagem incorreta: %+v", v)
	}
	u := v.US[1]
	if u.Status != "exec" || u.Titulo != titulo || u.Agente != agente ||
		len(u.Dependencias) != 1 || u.Dependencias[0] != "orq/8" ||
		len(u.MRs) != 1 || u.MRs[0].Estado != estado ||
		len(u.Pendencias) != 2 || u.Pendencias[0].Href != "/p/orq/2/2" || u.Pendencias[1].Href != "/p/orq/2/3" {
		t.Fatalf("US incompleta: %+v", u)
	}
}
