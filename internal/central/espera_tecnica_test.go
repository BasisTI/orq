package central

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func pedidoTecnico(o Onda) PedidoEspera {
	return PedidoEspera{OndaID: o.ID, Ciclo: 1, Chave: "abertura", ConducaoTecnica: ConducaoTecnica{Motivo: "ambiente indisponível", Responsavel: "equipe CI", ProximaAcao: "repetir teste", Condicao: "ambiente disponível"}}
}

func TestEsperaTecnicaCiclo(t *testing.T) {
	for _, ordem := range []string{"livre", "estrita"} {
		t.Run(ordem, func(t *testing.T) {
			ctx := context.Background()
			s := novoStore(t)
			a := coord(t, s, "a", "w:p1", "proj")
			u := us(t, "proj/149")
			o := onda(t, s, a, NovaOnda{Titulo: "o", Ordem: ordem, US: []refs.US{u, us(t, "2")}})
			p := pedidoTecnico(o)
			for _, invalido := range []ConducaoTecnica{{}, {Motivo: "x", Responsavel: "a", ProximaAcao: "ver"}, {Motivo: "a\x00", Responsavel: "a", ProximaAcao: "ver", Condicao: "ok"}, {Motivo: "x", Responsavel: " ", ProximaAcao: "ver", Condicao: "ok"}} {
				q := p
				q.ConducaoTecnica = invalido
				if _, err := s.RegistrarEsperaTecnica(ctx, &a, u, q); err == nil {
					t.Fatal("entrada inválida aceita")
				}
			}
			motivo := "aguardar janela"
			if _, _, err := s.DefinirEspera(ctx, &a, u, &motivo); err != nil {
				t.Fatal(err)
			}
			e, err := s.RegistrarEsperaTecnica(ctx, &a, u, p)
			if err != nil {
				t.Fatal(err)
			}
			verificarVetoTecnico(t, s, ctx, a, o, u)
			cc, err := s.ConsultarContexto(ctx, &a, FiltroContexto{OndaID: o.ID})
			if err != nil || len(cc.US[0].EsperasTecnicas) != 1 || cc.US[0].ProximaAcao.Acao != "reavaliar_impedimento" {
				t.Fatal(cc.US, err)
			}
			if r, err := s.RegistrarEsperaTecnica(ctx, &a, u, p); err != nil || r.ID != e.ID {
				t.Fatal(r, err)
			}
			if lista, err := s.ConsultarEsperasTecnicas(ctx, o.ID, &u); err != nil || len(lista) != 2 || lista[1].Motivo != motivo {
				t.Fatal(lista, err)
			}
			if _, _, err := s.DefinirEspera(ctx, &a, u, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := s.PlanejarDespacho(ctx, &a, u, PedidoPlanoDespacho{Rodada: 1, Papel: "implementacao"}); codigo(err) != "impedimento_tecnico" {
				t.Fatal(err)
			}
			for _, st := range []string{"plan", "exec", "rev", "done"} {
				if _, _, err := s.AtualizarStatus(ctx, &a, u, MudancaStatus{Status: st}); err == nil {
					t.Fatal(st)
				}
			}
			prox, err := s.ProximaUS(ctx, o.ID)
			if err != nil || len(prox.Bloqueadas) != 1 || ordem == "livre" && len(prox.Elegiveis) != 1 || ordem == "estrita" && len(prox.Elegiveis) != 0 {
				t.Fatal(prox, err)
			}
			p.ID = e.ID
			p.Revisao = e.Revisao
			p.Chave = "troca"
			p.Responsavel = "Ana"
			r, err := s.AtualizarEsperaTecnica(ctx, &a, u, p)
			if err != nil || r.Geracao != 1 || r.Revisao != 2 || r.Responsavel != "Ana" {
				t.Fatal(r, err)
			}
			p.Chave = "antiga"
			if _, err := s.AtualizarEsperaTecnica(ctx, &a, u, p); err == nil {
				t.Fatal("aceitou revisão antiga")
			}
			p.Revisao = r.Revisao
			p.Chave = "resolver"
			p.Evidencia = "teste passou"
			if _, err := s.ResolverEsperaTecnica(ctx, &a, u, p); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.AtualizarStatus(ctx, &a, u, MudancaStatus{Status: "exec"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.AtualizarStatusComEsperaTecnica(ctx, &a, u, MudancaStatus{Status: "wait"}, PedidoEspera{}); err == nil {
				t.Fatal("espera incompleta")
			}
			if v, err := s.verUS(ctx, u); err != nil || v.Status != "exec" {
				t.Fatal(v, err)
			}
			p = pedidoTecnico(o)
			p.Chave = "nova"
			if _, _, err := s.AtualizarStatusComEsperaTecnica(ctx, &a, u, MudancaStatus{Status: "wait"}, p); err != nil {
				t.Fatal(err)
			}
			if _, err := s.EncerrarOnda(ctx, a.Nome, o.ID); err != nil {
				t.Fatal(err)
			}
			o2 := onda(t, s, a, NovaOnda{Titulo: "outra", US: []refs.US{u}})
			if prox, err := s.ProximaUS(ctx, o2.ID); err != nil || len(prox.Elegiveis) != 1 {
				t.Fatal(prox, err)
			}
			if _, err := s.RegistrarEsperaTecnica(ctx, &a, u, pedidoTecnico(o2)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEsperaTecnicaPrazoRollbackEConcorrencia(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := coord(t, s, "a", "w:p1", "proj")
	u := us(t, "proj/149")
	o := onda(t, s, a, NovaOnda{Titulo: "onda", US: []refs.US{u}})
	agora := time.Date(2026, 12, 26, 1, 0, 0, 0, time.FixedZone("BRT", -10800))
	s.Now = func() time.Time { return agora }
	p := pedidoTecnico(o)
	prazo := agora.Add(time.Hour)
	p.ReavaliarEm = &prazo
	e, err := s.RegistrarEsperaTecnica(ctx, &a, u, p)
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := s.VerificarEsperasTecnicas(ctx, o.ID); err != nil || len(ev) != 0 {
		t.Fatal(ev, err)
	}
	agora = prazo
	cru(t, s, "ALTER TABLE acompanhamento_evento ADD CONSTRAINT falha CHECK(tipo <> 'espera_tecnica_vencida')")
	if _, err := s.VerificarEsperasTecnicas(ctx, o.ID); err == nil {
		t.Fatal("não propagou erro")
	}
	if es, err := s.ConsultarEsperasTecnicas(ctx, o.ID, nil); err != nil || len(es) != 1 || !es[0].Vencida || es[0].EscaladaEm != "" {
		t.Fatal(es, err)
	}
	cru(t, s, "ALTER TABLE acompanhamento_evento DROP CONSTRAINT falha")
	sinal, cancelar := s.InscreverAcompanhamento()
	defer cancelar()
	s2, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	s2.Now = s.Now
	resultados := make(chan int, 2)
	for _, st := range []*Store{s, s2} {
		go func() {
			ev, err := st.VerificarEsperasTecnicas(ctx, o.ID)
			if err != nil {
				t.Error(err)
			}
			resultados <- len(ev)
		}()
	}
	if n := <-resultados + <-resultados; n != 1 {
		t.Fatalf("%d alertas", n)
	}
	p.ID = e.ID
	p.Revisao = 1
	p.Responsavel = "outra equipe"
	p.Chave = "troca"
	if _, err := s.AtualizarEsperaTecnica(ctx, &a, u, p); err != nil {
		t.Fatal(err)
	}
	if ev, err := s2.VerificarEsperasTecnicas(ctx, o.ID); err != nil || len(ev) != 0 {
		t.Fatal(ev, err)
	}
	agora = agora.Add(12*time.Hour + 18*time.Minute)
	p.Revisao = 2
	p.Chave = "adiar"
	novo := agora.Add(time.Hour)
	p.ReavaliarEm = &novo
	p.Evidencia = "novo agendamento"
	if _, err := s.AtualizarEsperaTecnica(ctx, &a, u, p); err != nil {
		t.Fatal(err)
	}
	agora = novo
	// O outro processo pode ter emitido o primeiro evento.
	select {
	case <-sinal:
	default:
	}
	resp, err := s.ConsultarAcompanhamento(ctx, &a, PedidoConsultaAcompanhamento{OndaID: o.ID, IncluirObsoletos: true})
	select {
	case <-sinal:
	case <-time.After(time.Second):
		t.Fatal("não acordou acompanhamento")
	}
	if err != nil || len(resp.Eventos) != 2 || !resp.Eventos[0].Obsoleto || resp.Eventos[1].Obsoleto {
		t.Fatal(resp.Eventos, err)
	}
}

func transicaoImpedimento(t *testing.T, s *Store, onda int64, rodada int, pr string) int64 {
	t.Helper()
	var id int64
	err := s.db.QueryRowContext(context.Background(), `INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,papel_produtor,coordenador,titular_execucao,estado,criado_em,atualizado_em)
 VALUES ($1,'hash',$2,'proj',149,1,$3,'revisao',$4,'sha','revisao','a','titular','em_andamento','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z') RETURNING id`, fmt.Sprint(rodada), onda, rodada, pr).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEsperaTecnicaTransicoes(t *testing.T) {
	ctx := context.Background()
	s := novoStore(t)
	a := coord(t, s, "a", "w:p1", "proj")
	u := us(t, "proj/149")
	o := onda(t, s, a, NovaOnda{Titulo: "onda", US: []refs.US{u}})
	for i, m := range []string{"impedimento_sem_substituto_autorizado", "impedimento_sem_revisor_independente_para_substituto", "aprovacao_incompativel_com_achados_abertos", "aprovacao_replay_ignorado_ou_sha_divergente", "impedimento_tecnico_pos_escalada"} {
		id := transicaoImpedimento(t, s, o.ID, i+1, "pr")
		p := AtualizacaoTransicao{ID: id, TitularExecucao: "titular", Estado: TransicaoImpedida, Motivo: &m}
		_, err := s.AtualizarTransicao(ctx, &a, u, p)
		if i == 4 {
			if codigo(err) != "classe_nao_impedida" {
				t.Fatal(err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AtualizarTransicao(ctx, &a, u, p); err != nil {
			t.Fatal(err)
		}
		lista, err := s.ConsultarEsperasTecnicas(ctx, o.ID, nil)
		if err != nil || len(lista) != i+1 {
			t.Fatal(lista, err)
		}
		e := lista[i]
		if e.Motivo != m || e.Condicao == "" || e.Responsavel != "a" || e.OrigemID != id {
			t.Fatal(e)
		}
		if _, err := s.ResolverEsperaTecnica(ctx, &a, u, PedidoEspera{OndaID: o.ID, Ciclo: 1, ID: e.ID, Revisao: 1, Chave: m, Evidencia: "corrigido"}); err != nil {
			t.Fatal(err)
		}
		if prox, err := s.ProximaUS(ctx, o.ID); err != nil || prox.US == nil {
			t.Fatal(prox, err)
		}
	}
}

func TestEsperaTecnicaMigracao(t *testing.T) {
	ctx := context.Background()
	url := pgteste.Novo(t)
	fs := migrationsMais(t, "").(fstest.MapFS)
	for nome := range fs {
		if nome >= "migrations/0033" {
			delete(fs, nome)
		}
	}
	antigo, err := OpenCom(ctx, url, Opcoes{Migracoes: fs})
	if err != nil {
		t.Fatal(err)
	}
	cru(t, antigo, `INSERT INTO coordenador(nome,registrado_em) VALUES ('a','ontem');
 INSERT INTO onda(coordenador,titulo,autorizacao_ate,ordem,criada_em) VALUES ('a','onda','mr-pronta','livre','ontem');
 INSERT INTO us(projeto,ref,onda_id,posicao,status,atualizado_em) VALUES ('proj',149,1,1,'wait','ontem');
 INSERT INTO acompanhamento_evento(evento_uid,chave_dedup,geracao_historia,onda_id,tipo,origem_tipo,ocorrido_em,registrado_em) VALUES ('old','old','old',1,'pr_mesclada','central','ontem','ontem')`)
	transicaoImpedimento(t, antigo, 1, 1, "pr")
	cru(t, antigo, "UPDATE transicao_execucao SET estado='impedida',motivo='legado'")
	antigo.Close()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ev, err := s.VerificarEsperasTecnicas(ctx, 1)
	if err != nil || len(ev) != 1 || ev[0].Tipo != esperaIncompleta {
		t.Fatal(ev, err)
	}
	es, err := s.ConsultarEsperasTecnicas(ctx, 1, nil)
	if err != nil || len(es) != 1 || !es[0].Legado || !strings.Contains(strings.Join(es[0].Ausentes, ","), "responsavel") {
		t.Fatal(es, err)
	}
	p := pedidoTecnico(Onda{ID: 1})
	p.ID = es[0].ID
	p.Revisao = 1
	if _, err := s.AtualizarEsperaTecnica(ctx, nil, us(t, "proj/149"), p); err != nil {
		t.Fatal(err)
	}
	resp, err := s.ConsultarAcompanhamento(ctx, nil, PedidoConsultaAcompanhamento{OndaID: 1, IncluirObsoletos: true})
	if err != nil || len(resp.Eventos) != 2 || !resp.Eventos[1].Obsoleto {
		t.Fatal(resp.Eventos, err)
	}
}

func verificarVetoTecnico(t *testing.T, s *Store, ctx context.Context, a Coordenador, o Onda, u refs.US) {
	t.Helper()
	if _, err := s.ReservarCapacidade(ctx, &a, PedidoReserva{OndaID: o.ID, US: &u, Classe: ClasseExecutor, Dono: a.Nome, ChaveIdempotente: "veto"}); codigo(err) != "impedimento_tecnico" {
		t.Fatalf("reserva: %v", err)
	}
	if _, err := s.PlanejarDespacho(ctx, &a, u, PedidoPlanoDespacho{Rodada: 1, Papel: "implementacao"}); codigo(err) != "impedimento_tecnico" {
		t.Fatalf("plano: %v", err)
	}
	if _, err := s.IniciarDespachoExecucao(ctx, &a, u, PedidoIniciarDespacho{Rodada: 1, Papel: "implementacao", ReservaID: 1, ReservaGeracao: 1, TitularExecucao: "a"}); codigo(err) != "impedimento_tecnico" {
		t.Fatalf("início: %v", err)
	}
	if _, err := s.ReivindicarEnvioDespacho(ctx, &a, u, PedidoEnvioDespacho{ID: 1, TitularExecucao: "a", PaneID: "w:p2", AgenteNome: "agente", SessaoID: "sessao"}); codigo(err) != "impedimento_tecnico" {
		t.Fatalf("envio: %v", err)
	}
}

func TestEsperaTecnicaVinculoClasses(t *testing.T) {
	ctx := context.Background()
	s := novoStore(t)
	a := coord(t, s, "a", "w:p1", "proj")
	u := us(t, "proj/149")
	o := onda(t, s, a, NovaOnda{Titulo: "onda", US: []refs.US{u}})
	pr := "https://github.com/BasisTI/orq/pull/99"
	for i := 1; i <= 2; i++ {
		classe := fmt.Sprintf("classe%d", i)
		for r := 1; r <= 3; r++ {
			_, err := s.RegistrarAchadoRevisao(ctx, &a, u, NovoAchadoRevisao{Rodada: r, PRURL: pr, ClasseCausa: classe, Severidade: "bloqueante", Variante: fmt.Sprint(r), Natureza: NaturezaRecorrenciaTecnica})
			if err != nil {
				t.Fatal(err)
			}
		}
		p := EscaladaTecnica{Rodada: 3, PRURL: pr, Classes: []string{classe}, Modo: EstagioImpedido, Impedimento: "sem ambiente", Responsavel: "Ana", ProximaAcao: "retestar"}
		if _, err := s.RegistrarEscaladaTecnica(ctx, &a, u, p); codigo(err) != "operacao_incompativel_versao" {
			t.Fatal(err)
		}
		if _, err := s.RegistrarEscaladaComReavaliacao(ctx, &a, u, p, "", nil); err == nil {
			t.Fatal("sem condição")
		}
		for range 2 {
			if _, err := s.RegistrarEscaladaComReavaliacao(ctx, &a, u, p, "ambiente disponível", nil); err != nil {
				t.Fatal(err)
			}
		}
		id := transicaoImpedimento(t, s, o.ID, i, pr)
		pTr := AtualizacaoTransicao{ID: id, TitularExecucao: "titular", Estado: TransicaoImpedida, Motivo: strPtr("impedimento_tecnico_pos_escalada")}
		if _, err := s.AtualizarTransicao(ctx, &a, u, pTr); err != nil {
			t.Fatal(err)
		}
		if es, err := s.ConsultarEsperasTecnicas(ctx, o.ID, &u); err != nil || len(es) != i {
			t.Fatal(es, err)
		}
	}
}
