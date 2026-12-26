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

func TestVigilanciaEntregaPorPR(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	agora := relogio(s)
	c := coord(t, s, "vig", "w1:p2", "orq")
	u := us(t, "orq/148")
	o := onda(t, s, c, NovaOnda{Titulo: "457", US: []refs.US{u}})
	executar := func(sql string, args ...any) { t.Helper(); _, err := s.db.Exec(sql, args...); exigirV(t, err) }
	executar("UPDATE us SET ciclo=2,espera_motivo='antiga'")
	executar(`INSERT INTO revisao_rodada(projeto,ref,onda_id,ciclo,rodada,resultado,registrada_em,atualizada_em)
 VALUES('orq',148,1,1,3,'devolvida',$1,$1),('orq',148,1,2,1,'aprovada',$1,$1)`, s.agora())
	*agora = agora.Add(time.Minute)
	sha := strings.Repeat("a", 40)
	prs := []string{"https://github.com/BasisTI/orq/pull/1", "https://github.com/BasisTI/orq/pull/2"}
	for i, pr := range prs {
		_, _, err := s.AdicionarMR(ctx, &c, u, pr)
		exigirV(t, err)
		exigirV(t, s.GravarMR(ctx, pr, ValorMR{Estado: "aberta", SHA: sha}, nil))
		executar(`INSERT INTO reserva(onda_id,projeto,ref,classe,papel,dono,chave_idempotente,geracao,estado,criada_em,renovada_em,vence_em)
 VALUES(1,'orq',148,'revisor','revisao','vig',$1,1,'ativa',$2,$2,$3)`, pr, s.agora(), agora.Add(time.Minute).Format(time.RFC3339))
		zero := 0
		obs := ObservacaoLocalAcompanhamento{OndaID: o.ID, US: &u, Ciclo: 2, Rodada: 1, Papel: "revisao", ReservaID: int64(i + 1), ReservaGeracao: 1, Tipo: TipoEventoRelatorioEntregue, Evidencia: EvidenciaObservacaoLocal{RelatorioHash: strings.Repeat("b", 64), SHAAlvo: sha, PRURL: strings.ToLower(pr), RelatorioVeredito: "aprovada", AchadosBloqueantes: &zero, AchadosSerios: &zero}}
		_, _, err = s.RegistrarObservacaoAcompanhamento(ctx, obs)
		exigirV(t, err)
		executar("UPDATE reserva SET estado='liberada',liberada_em=$1", s.agora())
	}
	executar(`INSERT INTO revisao_pr_aprovacao(projeto,ref,onda_id,ciclo,rodada,pr_url,sha,aprovada_em) VALUES('orq',148,1,2,1,$1,$2,$3)`, strings.ToLower(prs[0]), strings.ToUpper(sha), s.agora())
	executar(`INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,papel_produtor,reserva_produtora_id,reserva_produtora_geracao,coordenador,titular_execucao,estado,criado_em,atualizado_em)
 VALUES('k','h',1,'orq',148,2,1,'revisao',$1,$2,'revisao',2,1,'vig','vig','em_andamento',$3,$3)`, strings.ToLower(prs[1]), strings.ToUpper(sha), s.agora())
	ler := func() DiagnosticoVigilancia {
		t.Helper()
		ds, err := s.ConsultarVigilancia(ctx, o.ID, &u)
		exigirV(t, err)
		return ds[0]
	}
	avaliar := func() {
		exigirV(t, s.GravarCache(ctx, FonteHerdr, "", SessaoHerdr{Panes: map[string]PaneHerdr{"w1:p2": {Status: "working"}}}, nil))
		for _, pr := range prs {
			exigirV(t, s.GravarMR(ctx, pr, ValorMR{Estado: "aberta", SHA: sha}, nil))
		}
		exigirV(t, s.AvaliarVigilancia(ctx, o.ID))
	}
	avaliar()
	if d := ler(); len(d.Entregas) != 1 || d.Entregas[0].PR != prs[1] || d.Motivo != "progresso_no_alvo" || d.Situacao != "em_curso" {
		t.Fatal(d)
	}
	for range 19 {
		*agora = agora.Add(time.Minute)
		avaliar()
	}
	if d := ler(); d.Ocorrencia != 0 || d.Duracao != 1140 || d.Motivo != "transicao_sem_progresso" {
		t.Fatal(d)
	}
	*agora = agora.Add(20 * time.Second)
	exigirV(t, s.AvaliarVigilancia(ctx, o.ID))
	if d := ler(); d.Motivo != "herdr_indisponivel" {
		t.Fatal(d)
	}
	*agora = agora.Add(time.Second)
	avaliar()
	*agora = agora.Add(time.Minute)
	avaliar()
	if d := ler(); d.Ocorrencia == 0 || d.Duracao != 1200 || d.Motivo != "sem_evidencia_no_alvo_em_working" {
		t.Fatal(d)
	}
	aberta := ler()
	*agora = agora.Add(time.Second)
	executar("UPDATE transicao_execucao SET atualizado_em=$1", s.agora())
	avaliar()
	if d := ler(); d.Desde != aberta.Desde || d.Ocorrencia != aberta.Ocorrencia || d.Duracao != 1201 || d.Situacao != "alerta" || d.Motivo != aberta.Motivo {
		t.Fatal(d)
	}
	executar("UPDATE transicao_execucao SET estado='aguardando_ci'")
	*agora = agora.Add(time.Second)
	avaliar()
	if d := ler(); d.Ocorrencia != 0 || d.Situacao != "processada" {
		t.Fatal(d)
	}
	executar("UPDATE transicao_execucao SET estado='superada'")
	executar(`INSERT INTO pendencia(projeto,ref,numero,tipo,texto,aberta,aberta_em,eh_lote) VALUES('orq',148,1,'decisao','teste',true,$1,true)`, s.agora())
	executar(`INSERT INTO pendencia_item(projeto,ref,pendencia_numero,item_codigo,ordem,titulo,efeito,recomendacao,opcoes) VALUES('orq',148,1,'a',1,'A','x','y','[]')`)
	if d := ler(); d.Motivo != "pendencia" {
		t.Fatal(d)
	}
	executar("UPDATE pendencia_item SET respondida_em=$1", s.agora())
	if d := ler(); d.Situacao != "observando" {
		t.Fatal(d)
	}
	executar(`INSERT INTO revisao_classe_decisao(projeto,ref,onda_id,ciclo,pr_url,classe_causa,escalada_codigo,primeira_rodada,primeira_em,status,criada_em,atualizada_em)
 VALUES('orq',148,1,2,$1,'x','a',1,$2,'aberta',$2,$2)`, prs[1], s.agora())
	if d := ler(); d.Motivo != "decisao" {
		t.Fatal(d)
	}
	executar("UPDATE revisao_classe_decisao SET estagio='impedido'")
	if d := ler(); d.Motivo != "decisao" {
		t.Fatal(d)
	}
	executar("UPDATE revisao_classe_decisao SET status='resolvida'")
	exigirV(t, s.GravarMR(ctx, prs[1], ValorMR{Estado: "aberta", SHA: strings.Repeat("c", 40)}, nil))
	if d := ler(); len(d.Entregas) != 0 {
		t.Fatal(d)
	}
}

func TestVigilanciaPulsoLegado(t *testing.T) {
	e := montarElenco(t)
	relogio(e.s)
	ctx := naMaquina(e.ana, "maq", "host")
	pulsar(t, e.s, ComVersaoAPI(ctx, 19))
	ds, err := e.s.ConsultarVigilancia(ctx, e.oAna.ID, nil)
	exigirV(t, err)
	if ds[0].Motivo != "cobertura_ausente" {
		t.Fatal(ds)
	}
	pulsar(t, e.s, ComVersaoAPI(ctx, 20))
	exigirV(t, e.s.AvaliarVigilancia(ctx, e.oAna.ID))
	ds, err = e.s.ConsultarVigilancia(ctx, e.oAna.ID, nil)
	exigirV(t, err)
	if ds[0].Motivo == "cobertura_ausente" {
		t.Fatal(ds)
	}
}

func migracoesAte(t *testing.T, schema int) fstest.MapFS {
	t.Helper()
	arquivos := migrationsMais(t, "").(fstest.MapFS)
	limite := fmt.Sprintf("migrations/%04d", schema+1)
	for nome := range arquivos {
		if nome >= limite {
			delete(arquivos, nome)
		}
	}
	return arquivos
}

func TestVigilanciaRollback32(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	// A 0033 aceita escrita do 32. Exercite esse contrato antes de aplicar a 0034.
	antigo := migracoesAte(t, 32)
	s, err := OpenCom(ctx, banco, Opcoes{Migracoes: migracoesAte(t, 33)})
	exigirV(t, err)
	defer s.Close()
	o := onda(t, s, coord(t, s, "vig", "", "orq"), NovaOnda{Titulo: "457", US: []refs.US{us(t, "orq/148")}})
	rollback, err := OpenCom(ctx, banco, Opcoes{Migracoes: antigo})
	exigirV(t, err)
	defer rollback.Close()
	exigirV(t, rollback.ConferirEscrita(ctx))
	for range 2 {
		_, err = rollback.ConsultarAcompanhamento(ctx, nil, PedidoConsultaAcompanhamento{OndaID: o.ID, Consumidor: "coordenador", OferecerLote: true})
		exigirV(t, err)
	}
	var n int
	exigirV(t, s.db.QueryRow("SELECT count(*) FROM vigilancia_cobertura").Scan(&n))
	if n != 0 {
		t.Fatal("processo antigo gravou cobertura")
	}
	exigirV(t, s.AvaliarVigilancia(ctx, o.ID))

	// A 0034 deve proteger também contra processos que já estavam abertos.
	atual, err := Open(ctx, banco)
	exigirV(t, err)
	defer atual.Close()
	for _, anterior := range []*Store{rollback, s} {
		if _, err := anterior.VerOnda(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		if err := anterior.ConferirEscrita(ctx); codigo(err) != "banco_somente_leitura" {
			t.Fatalf("schema %d sobre 34: %v", anterior.ultima, err)
		}
		if _, err := anterior.RegistrarCoord(ctx, Registro{Nome: "antigo", Pane: "wA:p1"}); codigo(err) != "banco_somente_leitura" {
			t.Fatalf("escrita schema %d sobre 34: %v", anterior.ultima, err)
		}
	}
	exigirV(t, atual.AvaliarVigilancia(ctx, o.ID))
}
