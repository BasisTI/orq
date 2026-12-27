package central

import (
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

type casoVigilancia struct {
	t     *testing.T
	s     *Store
	agora *time.Time
	obs   ObservacaoLocalAcompanhamento
}

func prepararVigilancia(t *testing.T) *casoVigilancia {
	s := novoStore(t)
	agora := relogio(s)
	u := us(t, "orq/148")
	c := coord(t, s, "vig", "", "orq")
	o := onda(t, s, c, NovaOnda{Titulo: "457", US: []refs.US{u}})
	pr := "https://github.com/BasisTI/orq/pull/99"
	_, _, err := s.AdicionarMR(t.Context(), &c, u, pr)
	exigirV(t, err)
	sha := strings.Repeat("a", 40)
	exigirV(t, s.GravarMR(t.Context(), pr, ValorMR{Estado: "aberta", SHA: sha}, nil))
	zero := 0
	v := &casoVigilancia{t, s, agora, ObservacaoLocalAcompanhamento{OndaID: o.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: 1, ReservaGeracao: 1, Tipo: TipoEventoRelatorioEntregue, Evidencia: EvidenciaObservacaoLocal{RelatorioHash: strings.Repeat("b", 64), SHAAlvo: sha, PRURL: pr, RelatorioVeredito: "aprovada", AchadosBloqueantes: &zero, AchadosSerios: &zero}}}
	v.sql(`INSERT INTO reserva(onda_id,projeto,ref,classe,papel,dono,chave_idempotente,geracao,pane_id,estado,criada_em,renovada_em,vence_em) VALUES(1,'orq',148,'revisor','revisao','vig','r1',1,'w1:p1','ativa',$1,$1,$2)`, s.agora(), agora.Add(time.Hour).Format(time.RFC3339))
	return v
}

func (v *casoVigilancia) sql(q string, args ...any) {
	v.t.Helper()
	_, err := v.s.db.Exec(q, args...)
	exigirV(v.t, err)
}
func (v *casoVigilancia) registrar(obs ObservacaoLocalAcompanhamento) {
	v.t.Helper()
	_, _, err := v.s.RegistrarObservacaoAcompanhamento(v.t.Context(), obs)
	exigirV(v.t, err)
}
func (v *casoVigilancia) avaliar() DiagnosticoVigilancia {
	v.t.Helper()
	exigirV(v.t, v.s.AvaliarVigilancia(v.t.Context(), 1))
	ds, err := v.s.ConsultarVigilancia(v.t.Context(), 1, nil)
	exigirV(v.t, err)
	return ds[0]
}
func (v *casoVigilancia) passar(segundos int) {
	*v.agora = v.agora.Add(time.Duration(segundos) * time.Second)
}

func TestVigilanciaFonteHerdr(t *testing.T) {
	v := prepararVigilancia(t)
	v.sql("UPDATE coordenador SET pane_id='w1:p9'")
	exigirV(t, v.s.Suspender(t.Context(), "herdr", Erro{Codigo: "antiga"}))
	v.passar(1900)
	exigirV(t, v.s.GravarMR(t.Context(), v.obs.Evidencia.PRURL, ValorMR{Estado: "aberta", SHA: v.obs.Evidencia.SHAAlvo}, nil))
	v.registrar(v.obs)
	exigirV(t, v.s.GravarCache(t.Context(), FonteHerdr, "", SessaoHerdr{Panes: map[string]PaneHerdr{"w1:p9": {Status: "idle"}}}, nil))
	if d := v.avaliar(); d.Situacao != "observando" {
		t.Fatal(d)
	}
	v.passar(1)
	exigirV(t, v.s.GravarCache(t.Context(), FonteHerdr, "", nil, &Erro{Codigo: "falha"}))
	if d := v.avaliar(); d.Motivo != "herdr_indisponivel" {
		t.Fatal(d)
	}
}

func TestVigilanciaCacheParcial(t *testing.T) {
	v := prepararVigilancia(t)
	v.registrar(v.obs)
	pr := v.obs.Evidencia.PRURL
	gravar := func(sha string) { exigirV(t, v.s.GravarMR(t.Context(), pr, ValorMR{Estado: "aberta", SHA: sha}, nil)) }
	for i := 0; i <= 20; i++ {
		if i%2 == 0 {
			gravar(strings.ToUpper(v.obs.Evidencia.SHAAlvo))
		} else {
			gravar("")
		}
		d := v.avaliar()
		if len(d.Entregas) != 1 || (d.Ocorrencia != 0) != (i == 20) {
			t.Fatalf("tick %d: %+v", i, d)
		}
		v.passar(30)
	}
	for range 7 {
		gravar("")
		v.passar(30)
	}
	if d := v.avaliar(); d.Motivo != "cache_mr_indisponivel" || d.Situacao != "nao_confirmado" {
		t.Fatal(d)
	}
	v.passar(1)
	gravar(strings.Repeat("c", 40))
	if d := v.avaliar(); d.Ocorrencia != 0 || d.Motivo != "sha_superado" {
		t.Fatal(d)
	}
}

func TestVigilanciaFalhaCurta(t *testing.T) {
	for _, estado := range []string{"working", "background_ativo"} {
		t.Run(estado, func(t *testing.T) {
			v := prepararVigilancia(t)
			st := EstadoObservacaoLocal{OndaID: 1, Projeto: "orq", Ref: 148, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: 1, ReservaGeracao: 1, EstadoObservado: estado, PaneObservado: "w1:p1", ComFilhos: estado == "background_ativo"}
			salvar := func() { exigirV(t, v.s.SalvarEstadoObservacaoAcompanhamento(t.Context(), st)) }
			for range 10 {
				salvar()
				v.avaliar()
				v.passar(59)
			}
			salvar()
			d := v.avaliar()
			v.passar(1)
			if p := v.avaliar(); p.Desde != d.Desde || p.Ocorrencia != 0 {
				t.Errorf("retry: %+v", p)
			}
			v.passar(14)
			st.EstadoObservado = "estado_desconhecido"
			st.FalhasEstado = 1
			salvar()
			if p := v.avaliar(); p.Desde != d.Desde || p.Ocorrencia != 0 {
				t.Errorf("falha: %+v", p)
			}
			v.passar(1)
			st.EstadoObservado = estado
			st.FalhasEstado = 0
			salvar()
			if p := v.avaliar(); p.Duracao != 590 || p.Ocorrencia != 0 {
				t.Errorf("retorno: %+v", p)
			}
			v.passar(10)
			salvar()
			if p := v.avaliar(); p.Duracao != 600 || p.Ocorrencia == 0 {
				t.Fatal(p)
			}
		})
	}
}

func TestVigilanciaEsperaRegistrada(t *testing.T) {
	v := prepararVigilancia(t)
	espera := func(m string) { _, _, err := v.s.DefinirEspera(t.Context(), nil, *v.obs.US, &m); exigirV(t, err) }
	espera("antiga")
	v.passar(2)
	v.registrar(v.obs)
	v.passar(2)
	v.sql("UPDATE us SET status='wait', atualizado_em=$1", v.s.agora())
	if d := v.avaliar(); len(d.Entregas) != 1 || d.Situacao != "observando" {
		t.Errorf("espera superada: %+v", d)
	}
	for _, status := range []string{"plan", "exec", "rev", "wait"} {
		v.passar(1)
		v.sql("UPDATE us SET status=$1", status)
		espera("aguardar " + status)
		if d := v.avaliar(); d.Motivo != "espera_registrada" {
			t.Errorf("%s: %+v", status, d)
		}
	}
	_, _, err := v.s.DefinirEspera(t.Context(), nil, *v.obs.US, nil)
	exigirV(t, err)
	if d := v.avaliar(); d.Situacao != "observando" {
		t.Fatal(d)
	}
}

func TestVigilanciaOrdemInvalidacao(t *testing.T) {
	v := prepararVigilancia(t)
	invalido := v.obs
	invalido.Tipo = TipoEventoRelatorioInvalido
	invalido.Evidencia = EvidenciaObservacaoLocal{PRURL: strings.ToLower(v.obs.Evidencia.PRURL), VersaoEntrega: 1, RelatorioHash: strings.Repeat("e", 64), MotivoCodigo: "relatorio_invalido"}
	v.registrar(invalido)
	v.registrar(v.obs)
	if d := v.avaliar(); len(d.Entregas) != 1 {
		t.Errorf("inválido anterior no mesmo segundo: %+v", d)
	}
	invalido.Evidencia.PRURL = "https://github.com/BasisTI/orq/pull/100"
	invalido.Evidencia.RelatorioHash = strings.Repeat("d", 64)
	v.registrar(invalido)
	if d := v.avaliar(); len(d.Entregas) != 1 {
		t.Errorf("outra PR: %+v", d)
	}
	invalido.Evidencia.PRURL = strings.ToLower(v.obs.Evidencia.PRURL)
	invalido.Evidencia.VersaoEntrega = 2
	v.registrar(invalido)
	if d := v.avaliar(); len(d.Entregas) != 1 {
		t.Errorf("outra versão: %+v", d)
	}
	invalido.Evidencia.VersaoEntrega = 1
	v.registrar(invalido)
	if d := v.avaliar(); d.Motivo != "entrega_ambigua" {
		t.Fatal(d)
	}
}

func TestVigilanciaRevisaoManual(t *testing.T) {
	v := prepararVigilancia(t)
	v.sql(`INSERT INTO revisao_rodada(projeto,ref,onda_id,ciclo,rodada,resultado,registrada_em,atualizada_em) VALUES('orq',148,1,1,1,'aprovada',$1,$1)`, v.s.agora())
	v.passar(1)
	v.registrar(v.obs)
	if d := v.avaliar(); len(d.Entregas) != 1 {
		t.Errorf("registro anterior: %+v", d)
	}
	v.passar(1)
	v.sql("UPDATE revisao_rodada SET atualizada_em=$1", v.s.agora())
	if d := v.avaliar(); d.Motivo != "registro_manual" {
		t.Fatal(d)
	}
}

func TestVigilanciaProgresso(t *testing.T) {
	v := prepararVigilancia(t)
	v.sql("UPDATE coordenador SET pane_id='w1:p9'")
	st := EstadoObservacaoLocal{OndaID: 1, Projeto: "orq", Ref: 148, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: 1, ReservaGeracao: 1, EstadoObservado: "working", PaneObservado: "w1:p1"}
	tick := func() DiagnosticoVigilancia {
		exigirV(t, v.s.SalvarEstadoObservacaoAcompanhamento(t.Context(), st))
		exigirV(t, v.s.GravarCache(t.Context(), FonteHerdr, "", SessaoHerdr{Panes: map[string]PaneHerdr{"w1:p9": {Status: "working"}}}, nil))
		return v.avaliar()
	}
	for _, tipo := range []string{"reserva.criar", "reserva.renovar", "transicao.iniciada", "transicao.concluida", "transicao.bloqueada", "pend.add"} {
		v.passar(100)
		v.sql(`INSERT INTO evento(ts,onda_id,projeto,ref,tipo,detalhe) VALUES($1,1,'orq',148,$2,'{"id":1,"geracao":1}')`, v.s.agora(), tipo)
		if d := tick(); d.Situacao != "em_curso" {
			t.Errorf("%s: %+v", tipo, d)
		}
	}
	v.passar(100)
	v.sql(`INSERT INTO evento(ts,onda_id,projeto,ref,tipo,detalhe) VALUES($1,1,'orq',148,'pend.add','{"origem":"arquivo"}')`, v.s.agora())
	if d := tick(); d.Situacao != "observando" {
		t.Fatal(d)
	}
	v.passar(1)
	exigirV(t, v.s.GravarMR(t.Context(), v.obs.Evidencia.PRURL, ValorMR{Estado: "aberta", SHA: v.obs.Evidencia.SHAAlvo}, nil))
	v.registrar(v.obs)
	v.sql(`INSERT INTO evento(ts,onda_id,projeto,ref,tipo,detalhe) VALUES($1,1,'orq',148,'reserva.renovar','{"id":1,"geracao":1}')`, v.s.agora())
	if d := tick(); d.Situacao != "observando" || len(d.Entregas) != 1 {
		t.Fatal(d)
	}
}
