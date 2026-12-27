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
	for ctx, quer := range map[context.Context]string{e.gil: CodigoSomenteComunicacao, e.bia: "nao_encontrado"} {
		if _, err := e.s.RegistrarClassificacao(ctx, nil, u, p); codigo(err) != quer {
			t.Fatalf("esperava %s, veio %v", quer, err)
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
	if err != nil || len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao.Versao != 2 || m.Resumo.TotalCiclos != 1 || len(m.Ciclos) != 1 || m.Ciclos[0].Eventos != 1 || m.Ciclos[0].TemposPorOnda[0].Marcos[0].Tipo != "elegivel" {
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
		} else if f.OndaID != 0 {
			if len(m.Classificacoes) != 0 || len(m.Ciclos) != 0 {
				t.Fatal("onda da Ana visível para a Bia", m)
			}
		} else if len(m.Classificacoes) != 2 || m.Classificacoes[0].Projeto != "alfa" || m.Classificacoes[1].Projeto != "beta" ||
			m.Classificacoes[0].Classificacao != nil || m.Classificacoes[1].Classificacao != nil {
			t.Fatal("as duas filas da Bia devem estar sem classificação", m.Classificacoes)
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
	if err != nil || len(m.Ciclos) != 1 || len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao.Versao != 1 || m.Ciclos[0].Eventos != 3 ||
		m.Ciclos[0].TemposPorOnda[0].Marcos[0].Tipo != "elegivel" {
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
	if err != nil || len(m.Classificacoes) != 2 || m.Classificacoes[0].Ciclo != 1 || m.Classificacoes[1].Ciclo != 2 ||
		m.Classificacoes[0].Classificacao != nil || m.Classificacoes[1].Classificacao != nil {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestClassificacaoHistoricoGerente(t *testing.T) {
	for _, novo := range []bool{false, true} {
		nome := "mesmo_ciclo"
		if novo {
			nome = "novo_ciclo"
		}
		t.Run(nome, func(t *testing.T) {
			e := montarElenco(t)
			u := us(t, "alfa/170")
			ate := "mr-pronta"
			if novo {
				ate = "plano"
			}
			a, err := e.s.CriarOnda(e.ana, e.coAna, NovaOnda{Titulo: "primeira", Ate: ate, US: []refs.US{u}})
			if err != nil {
				t.Fatal(err)
			}
			p := pedidoClasse(a.ID)
			if novo {
				p.Complexidade = "alta"
				p.Fluxo = "antecipado"
			}
			if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
				t.Fatal(err)
			}
			modelo := "modelo-ana"
			if _, err := e.s.RegistrarTelemetria(e.ana, nil, u, NovoEventoTelemetria{Tipo: "despacho", Chave: "ana", Modelo: &modelo}); err != nil {
				t.Fatal(err)
			}
			if novo {
				if _, _, err := e.s.AtualizarStatus(e.ana, nil, u, MudancaStatus{Status: "done"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.s.EncerrarOnda(e.ana, "", a.ID); err != nil {
				t.Fatal(err)
			}
			b, err := e.s.CriarOnda(e.bia, e.coBia, NovaOnda{Titulo: "segunda", US: []refs.US{u}})
			if err != nil {
				t.Fatal(err)
			}
			p.OndaID = b.ID
			if novo {
				p.Ciclo++
			}
			p.DadosClassificacao = DadosClassificacao{"simples", "direto", "outra dona", "bia"}
			if _, err := e.s.RegistrarClassificacao(e.bia, nil, u, p); err != nil {
				t.Fatal(err)
			}
			c, err := e.s.ConsultarContexto(e.gil, nil, FiltroContexto{US: &u})
			if err != nil || len(c.US) != 1 || c.US[0].Classificacao.Valor == nil || c.US[0].Classificacao.Valor.OndaID != b.ID || c.US[0].Classificacao.Valor.Inicial != nil {
				t.Fatalf("contexto do gerente: %+v %v", c.US, err)
			}
			if !novo {
				outro := "modelo-bia"
				if _, err := e.s.RegistrarTelemetria(e.bia, nil, u, NovoEventoTelemetria{Tipo: "despacho", Chave: "bia", Modelo: &outro}); err != nil {
					t.Fatal(err)
				}
				m, err := e.s.ConsultarMetricas(e.gil, nil, FiltroMetricas{Modelo: outro})
				if err != nil || len(m.Classificacoes) != 1 || m.Classificacoes[0].Classificacao == nil || m.Classificacoes[0].Classificacao.OndaID != b.ID {
					t.Fatalf("modelo da Bia: %+v %v", m.Classificacoes, err)
				}
			}
			for _, ctx := range []context.Context{e.gil, context.Background()} {
				for _, f := range []FiltroMetricas{{OndaID: a.ID}, {Modelo: modelo}, {US: &u}} {
					m, err := e.s.ConsultarMetricas(ctx, nil, f)
					if err != nil {
						t.Fatal(err)
					}
					// Cada onda entrou na fila antes dos despachos manuais.
					ciclos, eventos := 1, 2
					if !novo && f.OndaID == 0 {
						eventos = 4
					}
					if novo && f.US != nil {
						ciclos = 2
					}
					if len(m.Ciclos) != ciclos || m.Ciclos[0].Eventos != eventos ||
						(ciclos == 2 && (m.Ciclos[1].Eventos != 1 || m.Ciclos[1].TemposPorOnda[0].Marcos[0].Tipo != "elegivel")) {
						t.Fatal("fatos alterados", m.Ciclos)
					}
					quer := 1
					if f.US != nil {
						quer = 2
					}
					if len(m.Classificacoes) != quer {
						t.Errorf("filtro %+v: %d classificações, queria %d", f, len(m.Classificacoes), quer)
						continue
					}
					for i, r := range m.Classificacoes {
						id, ciclo := a.ID, 1
						if i == 1 {
							id, ciclo = b.ID, p.Ciclo
						}
						if r.Ciclo != ciclo || r.Classificacao == nil || r.Classificacao.OndaID != id || r.Classificacao.Inicial != nil {
							t.Errorf("filtro %+v: esperava onda %d ciclo %d, veio %+v", f, id, ciclo, r.Classificacao)
						}
					}
				}
			}
			m, err := e.s.ConsultarMetricas(e.bia, nil, FiltroMetricas{OndaID: a.ID})
			if err != nil {
				t.Fatal(err)
			}
			if len(m.Classificacoes) != 0 || len(m.Ciclos) != 0 {
				t.Fatal("a onda alheia não pode revelar classificação nem marcos históricos", m)
			}
		})
	}
}

func TestClassificacaoTelemetriaSemPapel(t *testing.T) {
	e := montarElenco(t)
	for i, tipo := range []string{"despacho", "fim_testes", "relatorio_disponivel"} {
		for j, acao := range []string{"inicial", "escalada", "planejamento", "revisao"} {
			t.Run(tipo+"/"+acao, func(t *testing.T) {
				u := refs.US{Projeto: "alfa", Ref: 100 + i*10 + j}
				if _, err := e.s.AdicionarUS(e.ana, nil, e.oAna.ID, NovaAdicao{US: []refs.US{u}}); err != nil {
					t.Fatal(err)
				}
				p := pedidoClasse(e.oAna.ID)
				if acao == "escalada" {
					if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
						t.Fatal(err)
					}
					p.Escalar = true
					p.VersaoEsperada = 1
					p.Complexidade = "alta"
					p.Fluxo = "antecipado"
					p.Justificativa = "risco"
				}
				n := NovoEventoTelemetria{Tipo: tipo, Chave: "teste"}
				if j >= 2 {
					n.Papel = &acao
				}
				if _, err := e.s.RegistrarTelemetria(e.ana, nil, u, n); err != nil {
					t.Fatal(err)
				}
				antes, err := e.s.ContarDiario(e.ana, nil, FiltroDiario{US: &u})
				if err != nil {
					t.Fatal(err)
				}
				_, err = e.s.RegistrarClassificacao(e.ana, nil, u, p)
				if j >= 2 {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if codigo(err) != "classificacao_tardia" {
					t.Errorf("guarda tardia: %v", err)
				}
				depois, err := e.s.ContarDiario(e.ana, nil, FiltroDiario{US: &u})
				if err != nil || antes != depois {
					t.Errorf("diário %d -> %d: %v", antes, depois, err)
				}
				c, err := e.s.ConsultarContexto(e.ana, nil, FiltroContexto{US: &u})
				if err != nil {
					t.Fatal(err)
				}
				v := c.US[0].Classificacao.Valor
				if j == 0 && v != nil || j == 1 && (v == nil || v.Versao != 1) {
					t.Errorf("mudou a classificação: %+v", v)
				}
			})
		}
	}
}

func TestClassificacaoFiltroInicial(t *testing.T) {
	e := montarElenco(t)
	u := us(t, "alfa/1")
	instante := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	e.s.Now = func() time.Time { return instante }
	p := pedidoClasse(e.oAna.ID)
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.EncerrarOnda(e.ana, "", p.OndaID); err != nil {
		t.Fatal(err)
	}
	instante = instante.Add(24 * time.Hour)
	b, err := e.s.CriarOnda(e.ana, e.coAna, NovaOnda{Titulo: "escalada", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	p.OndaID = b.ID
	p.Escalar = true
	p.VersaoEsperada = 1
	p.Complexidade = "alta"
	p.Fluxo = "antecipado"
	p.Justificativa = "risco"
	if _, err := e.s.RegistrarClassificacao(e.ana, nil, u, p); err != nil {
		t.Fatal(err)
	}
	for _, f := range []FiltroMetricas{{OndaID: e.oAna.ID}, {De: "2026-12-25", Ate: "2026-12-25"}, {OndaID: b.ID, De: "2026-12-26"}, {}} {
		m, err := e.s.ConsultarMetricas(e.ana, nil, f)
		// Só a criação de cada onda gera telemetria. A classificação de
		// 25/12, isolada das duas entradas na fila, não produz um ciclo.
		filas := 1
		if f.Ate != "" {
			filas = 0
		} else if f.OndaID == 0 {
			filas = 2
		}
		if err != nil || len(m.Classificacoes) != 1 || len(m.Ciclos) != min(1, filas) ||
			(filas > 0 && (m.Ciclos[0].Eventos != filas || len(m.Ciclos[0].TemposPorOnda) != filas)) {
			t.Errorf("filtro %+v: %+v %v", f, m.Classificacoes, err)
			continue
		}
		c := m.Classificacoes[0].Classificacao
		if c == nil || c.OndaID != b.ID || c.Versao != 2 || c.Inicial == nil || c.Inicial.OndaID != e.oAna.ID {
			t.Fatal(c)
		}
	}
	m, err := e.s.ConsultarMetricas(e.ana, nil, FiltroMetricas{OndaID: e.oAna.ID, De: "2026-12-26"})
	if err != nil || len(m.Classificacoes) != 0 {
		t.Fatal("misturou filtros das duas versões", err)
	}
}
