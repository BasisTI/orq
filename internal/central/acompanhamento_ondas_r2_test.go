package central

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestTodasR2VinculoRenovado(t *testing.T) {
	ctx := t.Context()
	s := novoStore(t)
	c := coord(t, s, "a", "w1:p1", "proj")
	u := us(t, "proj/1")
	o := onda(t, s, c, NovaOnda{Titulo: "teste", Ate: "mr-pronta", US: []refs.US{u}})
	r, err := s.ReservarCapacidade(ctx, &c, PedidoReserva{OndaID: o.ID, US: &u, Classe: ClasseExecutor, Papel: "implementacao", Dono: c.Nome, ChaveIdempotente: "d"})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var despacho int64
	err = s.db.QueryRow(`INSERT INTO despacho_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,papel,tentativa,coordenador,titular_execucao,estado,criado_em,atualizado_em,reserva_id,reserva_geracao)
 VALUES('d','h',$1,'proj',1,1,1,'implementacao',1,'a','t','enviado','x','x',$2,$3) RETURNING id`, o.ID, r.ID, r.Geracao).Scan(&despacho)
	if err != nil {
		t.Fatal(err)
	}
	quadro := func() EntregaOnda {
		t.Helper()
		q, err := s.ReconciliarEntregasOnda(ctx, PedidoEntregas{Coordenador: c.Nome, OndaID: o.ID})
		if err != nil || len(q.Entregas) != 1 {
			t.Fatalf("esperava uma só entrega, veio %+v, %v", q, err)
		}
		return q.Entregas[0]
	}
	if item := quadro(); item.Situacao != "em_andamento" || item.EstadoEnvio != "enviado" {
		t.Fatal(item)
	}
	renovada, err := s.RenovarReserva(ctx, &c, PedidoRenovacao{ID: r.ID, Geracao: r.Geracao, Dono: c.Nome})
	if err != nil || renovada.Geracao != r.Geracao {
		t.Fatal("renovação", err)
	}
	// RenovarReserva só estende a validade. Simular separadamente a geração
	// avançada que RegistrarObservacaoAcompanhamento também admite.
	renovada.Geracao++
	exec("UPDATE reserva SET geracao=$1 WHERE id=$2", renovada.Geracao, r.ID)
	sha, hash := strings.Repeat("a", 40), strings.Repeat("b", 64)
	_, novo, err := s.RegistrarObservacaoAcompanhamento(ctx, ObservacaoLocalAcompanhamento{OndaID: o.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "implementacao", ReservaID: r.ID, ReservaGeracao: renovada.Geracao, DespachoID: despacho, Tipo: TipoEventoRelatorioEntregue, Evidencia: EvidenciaObservacaoLocal{RelatorioPapel: "implementacao", RelatorioHash: hash, SHAAlvo: sha, VersaoEntrega: 1}})
	if err != nil || !novo {
		t.Fatal("observação", err)
	}
	if x := quadro(); x.Situacao != "pendente_avaliacao" || x.DespachoID != despacho {
		t.Fatal(x)
	}
	inserir := func(chave, pr string) {
		exec(`INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,papel_produtor,relatorio_hash,coordenador,titular_execucao,estado,criado_em,atualizado_em,reserva_produtora_id,reserva_produtora_geracao)
 VALUES($1,'h',$2,'proj',1,1,1,'implementacao',$3,$4,'implementacao',$5,'a','t','concluida','x','x',$6,$7)`, chave, o.ID, pr, strings.ToUpper(sha), hash, r.ID, renovada.Geracao)
	}
	inserir("t", "https://github.com/BasisTI/orq/pull/1")
	tratada := quadro()
	if tratada.Situacao != "ja_tratada" || tratada.DespachoID != despacho || tratada.TransicaoID == 0 {
		t.Fatal(tratada)
	}
	exec("UPDATE transicao_execucao SET estado='aguardando_ci'")
	if x := quadro(); x.Situacao != "transicao_em_andamento" || x.TransicaoID != tratada.TransicaoID {
		t.Fatal(x)
	}
	exec("UPDATE transicao_execucao SET estado='concluida'")
	inserir("t2", "https://github.com/BasisTI/orq/pull/2")
	if x := quadro(); x.Situacao != "incerta_conferencia" || x.TransicaoID != 0 {
		t.Fatal("ambiguidade", x)
	}
	exec(`UPDATE acompanhamento_evento SET evidencia_json=(evidencia_json::jsonb || '{"pr_url":"https://github.com/basisti/orq/pull/1"}'::jsonb)::text WHERE tipo='relatorio_entregue'`)
	exec("UPDATE despacho_execucao SET pr_url='https://github.com/BasisTI/orq/pull/1'")
	if x := quadro(); x.Situacao != "ja_tratada" || x.TransicaoID != tratada.TransicaoID || x.DespachoID != despacho {
		t.Fatal("caixa", x)
	}
	exec("UPDATE transicao_execucao SET relatorio_hash='outro'")
	if x := quadro(); x.Situacao != "incerta_conferencia" || x.TransicaoID != 0 {
		t.Fatal("hash divergente", x)
	}
	exec("UPDATE despacho_execucao SET reserva_geracao=reserva_geracao+5")
	if x := quadro(); x.DespachoID != 0 || x.Situacao != "incerta_conferencia" {
		t.Fatal("geração anterior ao despacho", x)
	}
}

func TestTodasR2Retomadas(t *testing.T) {
	e := montarElenco(t)
	for estado, situacao := range map[string]string{"autorizada": "em_andamento", "enviada": "em_andamento", "incerta": "incerta_conferencia", "em_envio": "incerta_conferencia"} {
		t.Run(estado, func(t *testing.T) {
			_, err := e.s.db.Exec(`INSERT INTO retomada_tentativa(onda_id,projeto,ref,ciclo,rodada,tentativa,chave,modo,motivo,status,criada_em,atualizada_em)
 VALUES($1,'alfa',1,1,1,1,'r','manual','x',$2,'x','x') ON CONFLICT(projeto,ref,chave) DO UPDATE SET status=excluded.status`, e.oAna.ID, estado)
			if err != nil {
				t.Fatal(err)
			}
			q, err := e.s.ReconciliarEntregasOnda(e.ana, PedidoEntregas{Coordenador: "ca", OndaID: e.oAna.ID})
			if err != nil || len(q.Entregas) != 1 || q.Entregas[0].Situacao != situacao {
				t.Fatal(q, err)
			}
		})
	}
}
