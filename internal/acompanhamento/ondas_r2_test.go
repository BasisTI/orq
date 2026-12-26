package acompanhamento_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
)

type fonteR2 struct {
	simulador
	consultar func(context.Context, central.PedidoConsultaAcompanhamento, time.Duration) (central.RespostaAcompanhamento, error)
	pagina    func(context.Context, central.PedidoEntregas) (central.QuadroEntregas, error)
}

func (f *fonteR2) EsperarAcompanhamento(ctx context.Context, _ *central.Coordenador, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
	l, err := f.consultar(ctx, p, d)
	l.OndaID = p.OndaID
	l.Permissoes.PodeOperar = !p.SomenteLeituraPura
	if l.EstadoEspera == "" {
		l.EstadoEspera = central.EsperaNormal
	}
	return l, err
}
func (f *fonteR2) ReconciliarEntregasOnda(ctx context.Context, p central.PedidoEntregas) (central.QuadroEntregas, error) {
	if f.pagina == nil {
		return central.QuadroEntregas{}, nil
	}
	return f.pagina(ctx, p)
}
func umaOnda(int) []central.OndaAcompanhada { return ondasTeste(1) }

func TestTodasR2Relevancia(t *testing.T) {
	for _, situacao := range []string{"ja_tratada", "obsoleta", "em_andamento", "pendente_avaliacao", "transicao_em_andamento", "incerta_conferencia"} {
		t.Run(situacao, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fonteR2{}
				f.lista = umaOnda
				var longa atomic.Bool
				f.consultar = func(ctx context.Context, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
					if d == api.EsperaMaxima {
						longa.Store(true)
						<-ctx.Done()
					}
					return central.RespostaAcompanhamento{}, ctx.Err()
				}
				f.pagina = func(context.Context, central.PedidoEntregas) (central.QuadroEntregas, error) {
					return central.QuadroEntregas{Entregas: []central.EntregaOnda{{Situacao: situacao}}}, nil
				}
				espera := situacao == "ja_tratada" || situacao == "obsoleta" || situacao == "em_andamento"
				var motivo string
				err := acompanhamento.AcompanharTodas(t.Context(), f, opTodas(), func(r acompanhamento.ResultadoOndas) error { motivo = r.Motivo; return nil })
				if err != nil || longa.Load() != espera || (motivo == "limite") != espera {
					t.Fatal(motivo, longa.Load(), err)
				}
			})
		})
	}
}

func TestTodasR2Pendentes(t *testing.T) {
	for _, modo := range []string{"leitura", "gerente", "sem_confirmar", "normal"} {
		t.Run(modo, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opt := opTodas()
				opt.SomenteLeitura = modo == "leitura"
				opt.ConfirmarAuto = modo != "sem_confirmar"
				f := &fonteR2{}
				f.lista = func(int) []central.OndaAcompanhada {
					os := ondasTeste(1, 2)
					os[0].PodeOperar = modo != "gerente"
					return os
				}
				f.consultar = func(ctx context.Context, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
					if p.OndaID == 2 {
						return central.RespostaAcompanhamento{}, nil
					}
					if modo == "gerente" && (!p.SomenteLeituraPura || p.OferecerLote) {
						t.Error("gerente recebeu oferta")
					}
					l := evento()
					l.TemMais = true
					return l, nil
				}
				var confirmou atomic.Bool
				f.confirma = func(context.Context, int64) error { confirmou.Store(true); return nil }
				var pendentes []int64
				err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error { pendentes = r.Pendentes; return nil })
				if err != nil || !slices.Equal(pendentes, []int64{1}) || confirmou.Load() != (modo == "normal") {
					t.Fatal(err, pendentes, confirmou.Load())
				}
			})
		})
	}
}

func TestTodasR2DescobertaDuranteConfirmacao(t *testing.T) {
	for _, caso := range []string{"inclusao", "encerramento", "falha", "revogacao", "reconexao"} {
		t.Run(caso, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opt := opTodas()
				opt.Continuo = true
				opt.AteMudanca = false
				var terminou atomic.Bool
				var consultas atomic.Int32
				f := &simulador{}
				if caso == "reconexao" {
					opt.IntervaloDescoberta = 500 * time.Millisecond
					f.falharLista = 2
				}
				f.lista = func(n int) []central.OndaAcompanhada {
					os := ondasTeste(1)
					if n > 1 && caso != "reconexao" {
						if caso == "revogacao" {
							return nil
						}
						os[0].Ciclos = map[string]int{"p/1": 1}
						os[0].Encerrada = caso == "encerramento"
					}
					return os
				}
				f.espera = func(ctx context.Context, p central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error) {
					if consultas.Add(1) == 1 {
						return evento(), nil
					}
					if !terminou.Load() {
						t.Error("nova oferta antes da confirmação")
					}
					return central.RespostaAcompanhamento{}, nil
				}
				f.confirma = func(ctx context.Context, id int64) error {
					select {
					case <-ctx.Done():
						t.Error("descoberta cancelou confirmação")
						return ctx.Err()
					case <-time.After(1500 * time.Millisecond):
						terminou.Store(true)
						if caso == "falha" {
							return errors.New("resposta perdida")
						}
						return nil
					}
				}
				var tipos []string
				err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error { tipos = append(tipos, r.Registros[0].Tipo); return nil })
				esperado := map[string][]string{"inclusao": {"entrada", "alteracao"}, "encerramento": {"entrada", "encerramento"}, "falha": {"entrada", "falha", "recuperacao"}, "revogacao": {"entrada"}, "reconexao": {"entrada", "falha_descoberta", "recuperacao_descoberta", "alteracao"}}
				if err != nil || !terminou.Load() || !slices.Equal(tipos, esperado[caso]) {
					t.Fatal(tipos, err)
				}
			})
		})
	}
}

func TestTodasR2CancelarAntesDeEmitir(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opt := opTodas()
		opt.Exclusivo = true
		opt.Titular = "t"
		f := &fonteR2{}
		f.lista = func(int) []central.OndaAcompanhada { return ondasTeste(1, 2) }
		iniciou := make(chan context.Context, 1)
		var outra context.Context
		f.consultar = func(ctx context.Context, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
			if d != api.EsperaMaxima {
				return central.RespostaAcompanhamento{}, nil
			}
			if p.OndaID == 2 {
				iniciou <- ctx
				<-ctx.Done()
				return central.RespostaAcompanhamento{}, ctx.Err()
			}
			outra = <-iniciou
			return evento(), nil
		}
		var confirmou atomic.Bool
		f.confirma = func(ctx context.Context, id int64) error { confirmou.Store(true); return ctx.Err() }
		err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error {
			if outra == nil || outra.Err() == nil {
				t.Error("espera ativa durante stdout")
			}
			return nil
		})
		if err != nil || !confirmou.Load() {
			t.Fatal(err)
		}
	})
}

func TestTodasR2FilaEPaginacao(t *testing.T) {
	for _, n := range []int{8, 9} {
		t.Run(string(rune('0'+n)), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opt := opTodas()
				opt.LimiteTotal = 8 * time.Second
				f := &fonteR2{}
				f.lista = func(int) []central.OndaAcompanhada { return ondasTeste(1, 2, 3, 4, 5, 6, 7, 8, 9)[:n] }
				var longas atomic.Int32
				f.consultar = func(ctx context.Context, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
					if d > 50*time.Millisecond {
						if (n == 8 && d != api.EsperaMaxima) || (n == 9 && d != time.Second) {
							t.Errorf("espera %s", d)
						}
						longas.Add(1)
						select {
						case <-ctx.Done():
						case <-time.After(d):
						}
					}
					return central.RespostaAcompanhamento{}, ctx.Err()
				}
				f.pagina = func(ctx context.Context, p central.PedidoEntregas) (central.QuadroEntregas, error) {
					q := central.QuadroEntregas{Marco: 2}
					if p.OndaID == 1 {
						select {
						case <-ctx.Done():
							t.Error("prazo compartilhado")
							return q, ctx.Err()
						case <-time.After(2 * time.Second):
						}
						if p.Desde == 0 {
							q.Proxima = 1
						}
					}
					return q, nil
				}
				err := acompanhamento.AcompanharTodas(t.Context(), f, opt, func(r acompanhamento.ResultadoOndas) error {
					if len(r.Pendentes) > 0 || len(r.Registros) != n {
						t.Error(r.Pendentes)
					}
					return nil
				})
				if err != nil || longas.Load() < int32(n) {
					t.Fatal(err, longas.Load())
				}
			})
		})
	}
}

func TestTodasR2NonaOnda(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fonteR2{}
		f.lista = func(n int) []central.OndaAcompanhada {
			if n == 1 {
				return ondasTeste(1, 2, 3, 4, 5, 6, 7, 8)
			}
			return ondasTeste(1, 2, 3, 4, 5, 6, 7, 8, 9)
		}
		f.consultar = func(ctx context.Context, p central.PedidoConsultaAcompanhamento, d time.Duration) (central.RespostaAcompanhamento, error) {
			if d == api.EsperaMaxima {
				<-ctx.Done()
			}
			return central.RespostaAcompanhamento{}, ctx.Err()
		}
		err := acompanhamento.AcompanharTodas(t.Context(), f, opTodas(), func(r acompanhamento.ResultadoOndas) error {
			if len(r.Registros) != 9 || r.Registros[8].Tipo != "abertura" || r.Motivo != "mudanca" || len(r.Pendentes) > 0 {
				t.Fatal(r)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
