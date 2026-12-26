package acompanhamento_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

type simulador struct {
	lista       func(int) []central.OndaAcompanhada
	espera      func(context.Context, central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error)
	confirma    func(context.Context, int64) error
	consultas   atomic.Int32
	falharLista int
}

func (f *simulador) ListarOndasAcompanhamento(ctx context.Context, p central.DescobertaOndas) (central.ConjuntoOndas, error) {
	n := int(f.consultas.Add(1))
	if n == f.falharLista {
		return central.ConjuntoOndas{}, errors.New("descoberta indisponível")
	}
	conjunto := central.ConjuntoOndas{Ondas: f.lista(n)}
	for _, o := range conjunto.Ondas {
		conjunto.Marco = max(conjunto.Marco, o.ID)
	}
	return conjunto, nil
}
func (f *simulador) EsperarAcompanhamento(ctx context.Context, c *central.Coordenador, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
	l, err := f.espera(ctx, p)
	l.OndaID = p.OndaID
	l.Permissoes.PodeOperar = true
	if l.EstadoEspera == "" {
		l.EstadoEspera = central.EsperaNormal
	}
	return l, err
}
func (f *simulador) ReconciliarEntregasOnda(ctx context.Context, p central.PedidoEntregas) (central.QuadroEntregas, error) {
	return central.QuadroEntregas{}, nil
}
func (f *simulador) ConfirmarCursorAcompanhamento(ctx context.Context, p central.PedidoConfirmacaoCursor) (central.ResultadoConfirmacaoCursor, error) {
	return central.ResultadoConfirmacaoCursor{}, f.confirma(ctx, p.OndaID)
}
func opTodas() acompanhamento.OpcoesOndas {
	return acompanhamento.OpcoesOndas{OpcoesConsumidor: acompanhamento.OpcoesConsumidor{Coord: &central.Coordenador{Nome: "c"}, ConfirmarAuto: true, AteMudanca: true, LimiteTotal: 5 * time.Second}, IntervaloDescoberta: time.Second}
}
func ondasTeste(ids ...int64) []central.OndaAcompanhada {
	var os []central.OndaAcompanhada
	for _, id := range ids {
		os = append(os, central.OndaAcompanhada{ID: id, PodeOperar: true})
	}
	return os
}
func evento() central.RespostaAcompanhamento {
	return central.RespostaAcompanhamento{Eventos: []central.EventoAcompanhamento{{Seq: 1, EventoUID: "uid"}}, OferecidoAteSeq: 1}
}

func TestTodasMudancas(t *testing.T) {
	for _, tipo := range []string{"abertura", "encerramento", "alteracao", "revogacao", "limite"} {
		t.Run(tipo, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opt := opTodas()
				opt.Continuo = tipo == "alteracao"
				f := &simulador{lista: func(n int) []central.OndaAcompanhada {
					if tipo == "limite" || tipo == "abertura" && n == 1 {
						return nil
					}
					os := ondasTeste(1)
					if tipo == "revogacao" {
						if n == 1 {
							return ondasTeste(1, 2)
						}
						return ondasTeste(2)
					}
					if n > 1 {
						switch tipo {
						case "encerramento":
							os[0].Encerrada = true
						case "alteracao":
							os[0].Ciclos = map[string]int{"p/2": 1}
						}
					}
					return os
				}}
				var vezes [3]atomic.Int32
				f.espera = func(ctx context.Context, p central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error) {
					n := vezes[p.OndaID].Add(1)
					if n == 2 {
						select {
						case <-ctx.Done():
							return central.RespostaAcompanhamento{}, ctx.Err()
						case <-time.After(2 * time.Second):
							return central.RespostaAcompanhamento{EstadoEspera: central.EsperaFonteIndisponivel}, nil
						}
					}
					return central.RespostaAcompanhamento{}, nil
				}
				var fim acompanhamento.ResultadoOndas
				err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error { fim = r; return nil })
				if err != nil {
					t.Fatal(err)
				}
				if tipo == "limite" {
					if fim.Motivo != "limite" || len(fim.Registros) != 0 {
						t.Fatal(fim)
					}
					return
				}
				if len(fim.Registros) != 1 {
					t.Fatal(fim)
				}
				v := fim.Registros[0]
				if tipo == "revogacao" {
					if v.Onda.ID != 2 || v.Tipo == "encerramento" {
						t.Fatal(v)
					}
				} else if v.Tipo != tipo {
					t.Fatal(v)
				}
			})
		})
	}
}

func TestTodasConfirmacaoParcialEFalhaSaida(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gravou atomic.Bool
		var chamadas atomic.Int32
		f := &simulador{lista: func(int) []central.OndaAcompanhada { return ondasTeste(1, 2, 3) }, espera: func(ctx context.Context, p central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error) {
			if p.OndaID == 3 {
				return central.RespostaAcompanhamento{}, &output.Error{Code: "cursor_em_uso"}
			}
			return evento(), nil
		}, confirma: func(ctx context.Context, id int64) error {
			if !gravou.Load() {
				t.Error("confirmação antes da saída")
			}
			time.Sleep(200 * time.Millisecond)
			if ctx.Err() != nil {
				t.Error("sem folga para confirmação")
			}
			chamadas.Add(1)
			if id == 2 {
				return &output.Error{Code: "cursor_conflito"}
			}
			return nil
		}}
		opt := opTodas()
		opt.LimiteTotal = 100 * time.Millisecond
		falha := errors.New("saída")
		if err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error { return falha }); err != falha || chamadas.Load() != 0 {
			t.Fatal(err)
		}
		err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error {
			if gravou.Swap(true) || len(r.Registros) != 3 || len(r.Pendentes) != 1 || r.Pendentes[0] != 3 {
				t.Fatal(r)
			}
			return nil
		})
		if output.AsError(err).Code != "confirmacao_parcial" || chamadas.Load() != 2 {
			t.Fatal(err)
		}
	})
}

func TestTodasSemLacoQuente(t *testing.T) {
	for _, modo := range []string{"fonte", "desconhecido", "leitura", "historia", "sem_confirmar"} {
		t.Run(modo, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opt := opTodas()
				opt.Continuo = true
				opt.AteMudanca = false
				opt.SomenteLeitura = modo == "leitura" || modo == "historia"
				opt.ConfirmarAuto = modo != "sem_confirmar"
				var chamadas atomic.Int32
				f := &simulador{lista: func(int) []central.OndaAcompanhada { return ondasTeste(1) }, espera: func(ctx context.Context, p central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error) {
					n := chamadas.Add(1)
					if n > 30 {
						t.Error("laço quente")
						return central.RespostaAcompanhamento{}, &output.Error{Code: "uso"}
					}
					var l central.RespostaAcompanhamento
					switch modo {
					case "fonte":
						l.EstadoEspera = central.EsperaFonteIndisponivel
					case "desconhecido":
						l.EstadoEspera = central.EsperaEstadoDesconhecido
					default:
						if n == 1 {
							if modo == "sem_confirmar" {
								return evento(), nil
							}
							l.ReconciliacaoNecessaria = true
							l.LacunaHistorico = modo == "historia"
						} else if p.DesdeSeq == nil || !p.SomenteLeituraPura || p.OferecerLote || modo == "sem_confirmar" && *p.DesdeSeq != 1 {
							t.Error("paginação local inválida")
						}
					}
					return l, nil
				}}
				linhas := 0
				err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error { linhas++; return nil })
				if err != nil || linhas != 1 || chamadas.Load() < 2 {
					t.Fatal(err, linhas, chamadas.Load())
				}
			})
		})
	}
}

func TestTodasHTTPConcorrenciaRetomada(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := t.Context()
	c, err := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "c", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatal(err)
	}
	us := func(n int) refs.US { return refs.US{Projeto: "orq", Ref: n} }
	criar := func(n int) int64 {
		o, err := srv.Cliente.CriarOnda(ctx, c, central.NovaOnda{Titulo: fmt.Sprintf("onda%d", n), US: []refs.US{us(n)}})
		if err != nil {
			t.Fatal(err)
		}
		return o.ID
	}
	primeira := criar(1)
	for n := 2; n <= 9; n++ {
		criar(n)
	}
	opt := opTodas()
	opt.Coord = &c
	opt.Continuo = true
	opt.AteMudanca = false
	opt.LimitePorLote = 1
	opt.IntervaloDescoberta = 200 * time.Millisecond
	opt.LimiteTotal = 25 * time.Second
	exec, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make(chan acompanhamento.RegistroOnda, 128)
	fim := make(chan error, 1)
	go func() {
		fim <- acompanhamento.AcompanharTodas(exec, srv.Cliente, opt, func(r acompanhamento.ResultadoOndas) error { out <- r.Registros[0]; return nil })
	}()
	receber := func() acompanhamento.RegistroOnda {
		select {
		case r := <-out:
			if r.Codigo != "" {
				t.Fatal(r.Codigo)
			}
			return r
		case err := <-fim:
			t.Fatalf("fim prematuro %v", err)
		case <-time.After(15 * time.Second):
			t.Fatal("espera esgotada")
		}
		return acompanhamento.RegistroOnda{}
	}
	lotes := map[int64]string{}
	for len(lotes) < 9 {
		r := receber()
		lotes[r.Onda.ID] = r.Lote.LoteID
	}
	time.Sleep(1100 * time.Millisecond)
	for id, lote := range lotes {
		r, err := srv.Cliente.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{OndaID: id, Consumidor: "coordenador", SomenteLeituraPura: true})
		if err != nil || r.LoteID != lote {
			t.Fatal("escrita ociosa", id, err)
		}
	}
	nova := criar(10)
	if _, err := srv.Cliente.AdicionarUS(ctx, &c, nova, central.NovaAdicao{US: []refs.US{us(11)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Cliente.EncerrarOnda(ctx, c.Nome, nova); err != nil {
		t.Fatal(err)
	}
	alvo := us(1)
	rel, novoEvento, err := srv.Store.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{OndaID: primeira, US: &alvo, Ciclo: 1, Rodada: 1, Papel: "implementacao", Tipo: central.TipoEventoRelatorioEntregue, Evidencia: central.EvidenciaObservacaoLocal{RelatorioHash: hashHex("entrega"), RelatorioPapel: "implementacao", SHAAlvo: sha40A}})
	if err != nil || !novoEvento {
		t.Fatal(err)
	}
	for _, n := range []int{2, 1} {
		p, err := srv.Cliente.AbrirPendencia(ctx, &c, us(n), "duvida", "teste", "w1:p2")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.Cliente.ResponderPendencia(ctx, &c, refs.Pend{US: us(n), Numero: p.Numero}, central.Resposta{Texto: "ok", Por: "local"}); err != nil {
			t.Fatal(err)
		}
	}
	encerrada := false
	seq := map[int64]int64{}
	for n := 0; n < 3 || !encerrada; {
		r := receber()
		if r.Tipo == "encerramento" && r.Onda.ID == nova {
			encerrada = true
		}
		for _, ev := range r.Lote.Eventos {
			if ev.Seq <= seq[r.Onda.ID] {
				t.Fatal("repetição", ev.Seq)
			}
			seq[r.Onda.ID] = ev.Seq
			n++
		}
	}
	if len(seq) != 2 {
		t.Fatal(seq)
	}
	for id, ultimo := range seq {
		for i := 0; i < 100; i++ {
			l, err := srv.Cliente.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{OndaID: id, Consumidor: "coordenador", SomenteLeituraPura: true})
			if err != nil {
				t.Fatal(err)
			}
			if l.CursorConfirmado == ultimo {
				break
			}
			if i == 99 {
				t.Fatal("cursor não confirmado", id)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	cancel()
	if err := <-fim; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// Outra sessão do mesmo usuário retoma os dois prefixos sem reapresentação.
	novo, err := api.Novo(srv.URL, api.Opcoes{Credencial: credFixa(srv.Token)})
	if err != nil {
		t.Fatal(err)
	}
	opt.Continuo = false
	opt.AteMudanca = true
	opt.LimiteTotal = 3 * time.Second
	err = acompanhamento.AcompanharTodas(ctx, novo, opt, func(r acompanhamento.ResultadoOndas) error {
		if len(r.Registros) != 9 {
			t.Fatalf("retomada de %d ondas", len(r.Registros))
		}
		for _, v := range r.Registros {
			if v.Onda.ID == primeira && (v.Quadro == nil || len(v.Quadro.Entregas) != 1 || v.Quadro.Entregas[0].UID != rel.EventoUID || v.Quadro.Entregas[0].Situacao != "pendente_avaliacao") {
				t.Fatal("entrega confirmada sem transição não recuperada")
			}
			if v.Lote == nil || len(v.Lote.Eventos) != 0 || v.Lote.CursorConfirmado != seq[v.Onda.ID] {
				t.Fatalf("retomada da onda %d, erro %s", v.Onda.ID, v.Codigo)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("9 ondas, nenhuma troca de lote ociosa, cursores %v", seq)
}
