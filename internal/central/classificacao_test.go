package central

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

func pedidoClasse(id int64) PedidoClassificacao {
	return PedidoClassificacao{OndaID: id, Ciclo: 1, DadosClassificacao: DadosClassificacao{"MEDIA", "Roteiro", "  decisão inicial  ", "Coordenador"}}
}

func TestClassificacaoValidacao(t *testing.T) {
	for i, c := range []string{"simples", "media", "alta"} {
		for j, f := range []string{"direto", "roteiro", "antecipado"} {
			p := pedidoClasse(1)
			p.Complexidade = c
			p.Fluxo = f
			if (p.normalizar() == nil) != (i == j) {
				t.Errorf("%s/%s", c, f)
			}
		}
	}
	p := pedidoClasse(1)
	p.Justificativa = strings.Repeat("ç", 1024)
	p.Origem = strings.Repeat("A", 64)
	if err := p.normalizar(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", " ", p.Justificativa + "ç", "\xff", "a\n", "a\r", "a\t", "a\u202e", "a\x00"} {
		q := p
		q.Justificativa = v
		if codigo(q.normalizar()) != "uso" {
			t.Errorf("aceitou justificativa de %d bytes", len(v))
		}
	}
	for _, v := range []string{"", p.Origem + "b", "-a", "a b", "á", "a\n"} {
		q := p
		q.Origem = v
		if codigo(q.normalizar()) != "uso" {
			t.Errorf("aceitou origem %q", v)
		}
	}
}

func TestClassificacaoConcorrenciaEscalada(t *testing.T) {
	e := montarElenco(t)
	e.s.Now = time.Now
	u := us(t, "alfa/1")
	p := pedidoClasse(e.oAna.ID)
	for _, ctx := range []context.Context{e.gil, e.bia} {
		if _, err := e.s.RegistrarClassificacao(ctx, nil, u, p); err == nil {
			t.Fatal("escrita alheia")
		}
	}
	ch := make(chan error, 8)
	correr := func(p PedidoClassificacao) { _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); ch <- err }
	for range 8 {
		go correr(p)
	}
	for range 8 {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}
	p.Escalar = true
	p.Complexidade = "alta"
	p.Fluxo = "antecipado"
	p.Justificativa = "risco novo"
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); codigo(err) != "classificacao_conflitante" {
		t.Fatal(err)
	}
	p.VersaoEsperada = 1
	q := p
	q.Justificativa = "outro risco"
	go correr(p)
	go correr(q)
	first, second := <-ch, <-ch
	if first != nil || codigo(second) != "classificacao_conflitante" {
		if second != nil || codigo(first) != "classificacao_conflitante" {
			t.Fatalf("%v %v", first, second)
		}
	}
	vigente, err := e.s.ConsultarContexto(e.ana, nil, FiltroContexto{US: &u})
	if err != nil {
		t.Fatal(err)
	}
	p.Justificativa = vigente.US[0].Classificacao.Valor.Justificativa
	r, err := e.s.RegistrarClassificacao(e.ana, nil, u, p)
	if err != nil || r.Classificacao.Versao != 2 || r.Classificacao.Inicial.Justificativa != "decisão inicial" {
		t.Fatalf("%+v %v", r, err)
	}
	d, err := e.s.Diario(e.ana, nil, FiltroDiario{US: &u})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range d {
		if ev.Tipo == "us.classificacao" {
			n++
			b, _ := json.Marshal(ev)
			if strings.Contains(string(b), "risco") || strings.Contains(string(b), "justificativa") {
				t.Fatal("vazamento")
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d eventos", n)
	}
	m, err := e.s.ConsultarMetricas(e.ana, nil, FiltroMetricas{})
	if err != nil || len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao.Versao != 2 || m.Resumo.TotalCiclos != 0 {
		t.Fatalf("%+v %v", m, err)
	}
	for _, f := range []FiltroMetricas{{Modelo: "x"}, {Familia: "gpt"}, {Projeto: "beta"}, {US: &u, Ate: "2000-01-01"}} {
		m, err := e.s.ConsultarMetricas(e.ana, nil, f)
		if err != nil || len(m.Classificacoes) != 0 {
			t.Fatalf("%+v %v", m, err)
		}
	}
}

func TestClassificacaoMudancaDeOndaEDono(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	p := pedidoClasse(e.oAna.ID)
	r, err := e.s.RegistrarClassificacao(e.ana, nil, u, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.EncerrarOnda(e.ana, "", p.OndaID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); codigo(err) != "classificacao_obsoleta" {
		t.Fatal(err)
	}
	o, err := e.s.CriarOnda(e.ana, e.coAna, NovaOnda{Titulo: "retomada", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	p.OndaID = o.ID
	rr, err := e.s.RegistrarClassificacao(e.ana, nil, u, p)
	if err != nil || rr.Classificacao.RegistroClassificacao != r.Classificacao.RegistroClassificacao {
		t.Fatalf("%+v %v", rr, err)
	}
	if _, err := e.s.EncerrarOnda(e.ana, "", o.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.AdicionarUS(e.bia, nil, e.oBia.ID, NovaAdicao{US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	c, err := e.s.ConsultarContexto(e.bia, nil, FiltroContexto{US: &u})
	if err != nil || c.US[0].Ciclo != 1 || c.US[0].Classificacao.Valor != nil {
		t.Fatalf("%+v %v", c, err)
	}
	for _, f := range []FiltroMetricas{{US: &u}, {OndaID: e.oAna.ID}, {}} {
		m, err := e.s.ConsultarMetricas(e.bia, nil, f)
		if err != nil {
			t.Fatal(err)
		}
		if f.US != nil {
			if len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao != nil {
				t.Fatal(m.Classificacoes)
			}
		} else if len(m.Classificacoes) != 0 {
			t.Fatal(m.Classificacoes)
		}
	}
	p.OndaID = e.oBia.ID
	p.Justificativa = "da Bia"
	b, err := e.s.RegistrarClassificacao(e.bia, nil, u, p)
	if err != nil || b.Classificacao.Versao != 1 || b.Classificacao.Inicial != nil {
		t.Fatalf("%+v %v", b, err)
	}
	d, err := e.s.Diario(e.bia, nil, FiltroDiario{US: &u})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range d {
		if ev.Tipo == "us.classificacao" && *ev.OndaID != p.OndaID {
			t.Fatal(ev)
		}
	}
}

func TestClassificacaoRollbackECiclo(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	p := pedidoClasse(e.oAna.ID)
	if _, err := e.s.db.Exec("ALTER TABLE evento ADD CONSTRAINT falha CHECK (tipo <> 'us.classificacao')"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err == nil {
		t.Fatal("esperava falha do diário")
	}
	if _, err := e.s.db.Exec("ALTER TABLE evento DROP CONSTRAINT falha"); err != nil {
		t.Fatal(err)
	}
	p.Justificativa = "após falha"
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"done", "wait"} {
		if _, _, err := e.s.AtualizarStatus(e.ana, nil, u, MudancaStatus{Status: st, Forcar: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); codigo(err) != "classificacao_obsoleta" {
		t.Fatal(err)
	}
	m, err := e.s.ConsultarMetricas(e.ana, nil, FiltroMetricas{US: &u})
	if err != nil || len(m.Classificacoes) != 2 || m.Classificacoes[0].Classificacao == nil || m.Classificacoes[1].Classificacao != nil {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestClassificacaoComFatos(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	p := pedidoClasse(e.oAna.ID)
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
		t.Fatal(err)
	}
	papel, modelo := "implementacao", "modelo"
	for _, tipo := range []string{"despacho", "fim_testes"} {
		if _, err := e.s.RegistrarTelemetria(e.ana, nil, u, NovoEventoTelemetria{Tipo: tipo, Chave: tipo, Papel: &papel, Modelo: &modelo}); err != nil {
			t.Fatal(err)
		}
	}
	p.Escalar = true
	p.VersaoEsperada = 1
	p.Complexidade = "alta"
	p.Fluxo = "antecipado"
	p.Justificativa = "tardia"
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); codigo(err) != "classificacao_tardia" {
		t.Fatal(err)
	}
	m, err := e.s.ConsultarMetricas(e.ana, nil, FiltroMetricas{Modelo: modelo})
	if err != nil || len(m.Ciclos) != 1 || len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao.Versao != 1 || m.Ciclos[0].Eventos != 2 {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestClassificacaoCorridaComReabertura(t *testing.T) {
	e := montarElenco(t)
	e.s.Now = time.Now
	u := us(t, "alfa/1")
	if _, _, err := e.s.AtualizarStatus(e.ana, nil, u, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 1)
	go func() {
		_, _, err := e.s.AtualizarStatus(e.ana, nil, u, MudancaStatus{Status: "wait", Forcar: true})
		ch <- err
	}()
	_, err := e.s.RegistrarClassificacao(e.ana, nil, u, pedidoClasse(e.oAna.ID))
	if reabriu := <-ch; reabriu != nil {
		t.Fatal(reabriu)
	}
	if codigo(err) != "classificacao_tardia" && codigo(err) != "classificacao_obsoleta" {
		t.Fatal(err)
	}
	m, err := e.s.ConsultarMetricas(e.ana, nil, FiltroMetricas{US: &u})
	if err != nil || len(m.Classificacoes) != 1 || m.Classificacoes[0].Ciclo != 2 || m.Classificacoes[0].Classificacao != nil {
		t.Fatalf("%+v %v", m, err)
	}
}
