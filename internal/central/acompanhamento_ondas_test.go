package central

import (
	"encoding/json"
	"github.com/BasisTI/orq/internal/output"
	"strings"
	"testing"
)

func TestTodasVisibilidadeECursor(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	id := e.oAna.ID
	p := DescobertaOndas{Coordenador: "ca"}
	if _, err := s.ListarOndasAcompanhamento(e.ana, DescobertaOndas{}); err == nil {
		t.Fatal("aceitou coordenador vazio")
	}
	v, err := s.ListarOndasAcompanhamento(e.gil, p)
	if err != nil || len(v.Ondas) != 1 || v.Ondas[0].PodeOperar || v.Ondas[0].Ciclos["alfa/1"] != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	p.Conhecidas = []int64{id}
	if b, err := s.ListarOndasAcompanhamento(e.bia, p); err != nil || len(b.Ondas) != 0 {
		t.Fatal(b, err)
	}
	if _, err := s.ReconciliarEntregasOnda(e.gil, PedidoEntregas{OndaID: id, Coordenador: "cb"}); output.AsError(err).Code != CodigoOndaNaoEncontrada {
		t.Fatal(err)
	}
	req := PedidoConsultaAcompanhamento{OndaID: id, OferecerLote: true, VerificarReservas: true}
	if _, err := s.ConsultarAcompanhamento(e.gil, nil, req); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow("SELECT (SELECT count(*) FROM acompanhamento_historia)+(SELECT count(*) FROM acompanhamento_cursor)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := s.ConsultarAcompanhamento(e.ana, nil, req); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE acompanhamento_cursor SET ultimo_seq=999,oferecido_ate_seq=999"); err != nil {
		t.Fatal(err)
	}
	l, err := s.ConsultarAcompanhamento(e.ana, nil, req)
	if err != nil || !l.LacunaHistorico || l.OferecidoAteSeq != 0 || l.CursorConfirmado != 0 {
		t.Fatal(l, err)
	}
	for range 3 {
		r, err := s.ConsultarAcompanhamento(e.ana, nil, req)
		if err != nil || r.LoteID != l.LoteID {
			t.Fatal("sondagem alterou oferta", err)
		}
	}
}

func TestTodasCiclosEnviosETransicoes(t *testing.T) {
	e := montarElenco(t)
	s := e.s
	executar := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := e.oAna.ID
	executar("UPDATE us SET ciclo=2 WHERE onda_id=$1", id)
	executar(`INSERT INTO revisao_rodada(projeto,ref,onda_id,ciclo,rodada,resultado,registrada_em,atualizada_em) VALUES ('alfa',1,$1,1,3,'aprovada','x','x')`, id)
	executar(`INSERT INTO despacho_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,papel,tentativa,coordenador,titular_execucao,estado,criado_em,atualizado_em,token_envio,pacote_caminho,worktree)
 VALUES('d','h',$1,'alfa',1,2,1,'implementacao',1,'ca','t','em_envio','x','x','privado','privado','privado')`, id)
	executar(`INSERT INTO retomada_tentativa(onda_id,projeto,ref,ciclo,rodada,tentativa,chave,modo,motivo,status,criada_em,atualizada_em,token_envio)
 VALUES($1,'alfa',1,2,1,1,'r','manual','x','incerta','x','x','privado')`, id)
	p := PedidoEntregas{Coordenador: "ca", OndaID: id, Limite: 1}
	q, err := s.ReconciliarEntregasOnda(e.ana, p)
	if err != nil || len(q.Entregas) != 2 {
		t.Fatal(q, err)
	}
	for _, x := range q.Entregas {
		if x.Situacao != "incerta_conferencia" {
			t.Fatal(x)
		}
	}
	executar("UPDATE despacho_execucao SET estado='entrega_incerta'")
	executar("UPDATE retomada_tentativa SET status='em_envio'")
	executar(`INSERT INTO acompanhamento_evento(evento_uid,chave_dedup,geracao_historia,onda_id,projeto,ref,ciclo,rodada,tipo,origem_tipo,evidencia_json,ocorrido_em,registrado_em)
 SELECT i::text,i::text,'h',$1,'alfa',1,i,1,'relatorio_entregue','observacao_local','{"relatorio_papel":"revisao","pr_url":"pr","sha_alvo":"abc","relatorio_hash":"h","versao_entrega":1}','x','x' FROM generate_series(1,2) i`, id)
	l, err := s.ConsultarAcompanhamento(e.ana, nil, PedidoConsultaAcompanhamento{OndaID: id, SomenteLeituraPura: true})
	if err != nil || len(l.Eventos) != 2 || !l.Eventos[0].Obsoleto || l.Eventos[1].Obsoleto {
		t.Fatal(l, err)
	}
	executar(`INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,papel_produtor,relatorio_hash,relatorio_caminho,coordenador,titular_execucao,estado,criado_em,atualizado_em)
 VALUES('t','h',$1,'alfa',1,2,1,'revisao','pr','abc','revisao','h','privado','ca','t','em_andamento','x','x')`, id)
	q, err = s.ReconciliarEntregasOnda(e.ana, p)
	if err != nil || q.Proxima == 0 || len(q.Entregas) != 3 || q.Entregas[2].Situacao != "obsoleta" {
		t.Fatal(q, err)
	}
	p.Desde, p.Marco, p.Historia = q.Proxima, q.Marco, q.Historia
	for _, estado := range []string{"em_andamento", "aguardando_sucessor", "aguardando_ci", "aguardando_decisao", "concluida"} {
		executar("UPDATE transicao_execucao SET estado=$1", estado)
		pagina, err := s.ReconciliarEntregasOnda(e.ana, p)
		if err != nil || len(pagina.Entregas) != 1 || pagina.Resumo != nil {
			t.Fatal(pagina, err)
		}
		x := pagina.Entregas[0]
		if x.TransicaoEstado != estado || (estado == "concluida") != (x.Situacao == "ja_tratada") {
			t.Fatal(x)
		}
		b, _ := json.Marshal([]QuadroEntregas{q, pagina})
		if strings.Contains(string(b), "privado") {
			t.Fatal("vazou campo privado")
		}
	}
	executar("DELETE FROM transicao_execucao")
	executar(`INSERT INTO revisao_rodada(projeto,ref,onda_id,ciclo,rodada,sha,resultado,registrada_em,atualizada_em) VALUES ('alfa',1,$1,2,1,'ABC','aprovada','x','x')`, id)
	direta, err := s.ReconciliarEntregasOnda(e.ana, p)
	if err != nil || len(direta.Entregas) != 1 || direta.Entregas[0].Situacao != "ja_tratada" {
		t.Fatal(direta, err)
	}
	executar(`UPDATE acompanhamento_evento SET evidencia_json='{"relatorio_papel":"planejamento","pr_url":"pr"}' WHERE ciclo=2`)
	executar("UPDATE us SET status='exec' WHERE onda_id=$1", id)
	executar(`INSERT INTO spec(projeto,ref,caminho,mr_url,registrada_em,atualizada_em) VALUES('alfa',1,'privado','pr','x','x')`)
	pagina, err := s.ReconciliarEntregasOnda(e.ana, p)
	if err != nil || len(pagina.Entregas) != 1 || pagina.Entregas[0].Situacao != "ja_tratada" {
		t.Fatal(pagina, err)
	}
	p.Historia = "outra"
	if _, err := s.ReconciliarEntregasOnda(e.ana, p); output.AsError(err).Code != "historia_alterada" {
		t.Fatal(err)
	}
}
