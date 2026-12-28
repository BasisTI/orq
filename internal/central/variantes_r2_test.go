package central

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

const prR2 = "https://github.com/basisti/orq/pull/88"

var shaR2 = strings.Repeat("a", 40)

func exigirR2(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func achadoR2(t *testing.T, s *Store, ctx context.Context, c *Coordenador, u refs.US, r int, classe, v string) {
	t.Helper()
	_, err := s.RegistrarAchadoRevisao(ctx, c, u, NovoAchadoRevisao{Rodada: r, PRURL: prR2, ClasseCausa: classe, Variante: v, Severidade: "menor"})
	exigirR2(t, err)
}

func TestVariantesR2Entrega(t *testing.T) {
	s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
	res := prepararDespachoVivo(t, s, &c, o.ID, u, "wA:p9", 3)
	registrarDespachoR12(t, s, &c, o.ID, u, res, "wA:p9", 3)
	achadoR2(t, s, ctx, &c, u, 1, "cache", "A")
	achadoR2(t, s, ctx, &c, u, 2, "cache", "B")
	p := AlvoVariantes{1, 3, prR2, shaR2, 1}
	trans := PedidoIniciarTransicao{Rodada: 3, OrigemEtapa: "implementacao", PRURL: prR2, SHA: shaR2, VersaoEntrega: 1, ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao, TitularExecucao: "produtor", RelatorioDisponivelEm: time.Now().UTC().Format(time.RFC3339), RelatorioHash: strings.Repeat("b", 64), Veredito: "entregue"}
	iniciar := func() { t.Helper(); _, err := s.IniciarTransicao(ctx, &c, u, trans); exigirR2(t, err) }
	consultar := func() MatrizVariantes {
		t.Helper()
		m, err := s.ConsultarValidacaoVariantes(ctx, &c, u, p)
		exigirR2(t, err)
		return m
	}
	iniciar()
	m := consultar()
	if m.TransicaoID == 0 {
		t.Fatalf("entrega ausente: %v", m.Lacunas)
	}
	lote := LoteVariantes{AlvoVariantes: p, Produtor: m.Produtor, Chave: "prova"}
	for _, v := range m.Variantes {
		lote.Itens = append(lote.Itens, ProvaVariante{Classe: v.Classe, Variante: v.Variante, Achados: v.Achados, Caso: "caso " + v.Variante, Evidencia: "log " + v.Variante, Resultado: "aprovado"})
	}
	// Duas gravações simultâneas da mesma prova devem observar o mesmo lote.
	inicio := make(chan struct{})
	fim := make(chan error, 2)
	for range 2 {
		go func() { <-inicio; _, e := s.RegistrarValidacaoVariantes(ctx, &c, u, lote); fim <- e }()
	}
	close(inicio)
	for range 2 {
		exigirR2(t, <-fim)
	}
	if !consultar().Completa || contarLinhas(t, s, "SELECT count(*) FROM revisao_validacao_lote") != 1 {
		t.Fatal("replay concorrente duplicou lote")
	}
	t.Run("normalizacao", func(t *testing.T) {
		l := lote
		l.Chave = " prova "
		l.Produtor.RelatorioHash = strings.ToUpper(l.Produtor.RelatorioHash)
		_, e := s.RegistrarValidacaoVariantes(ctx, &c, u, l)
		exigirR2(t, e)
		if contarLinhas(t, s, "SELECT count(*) FROM revisao_validacao_lote") != 1 {
			t.Fatal("chave duplicada")
		}
	})
	t.Run("prova_reutilizada", func(t *testing.T) {
		l := lote
		l.Chave = "outra"
		l.Itens = []ProvaVariante{lote.Itens[1]}
		l.Itens[0].Caso = "caso A "
		l.Itens[0].Evidencia = " log A"
		if _, e := s.RegistrarValidacaoVariantes(ctx, &c, u, l); codigoErro(e) != CodigoVariantes {
			t.Fatalf("prova duplicada: %v", e)
		}
	})
	for _, estado := range []string{"superada", "impedida", "falhou"} {
		t.Run(estado, func(t *testing.T) {
			// Simula tentativa sem entrega substituta, preservando a original em entrega_rodada.
			_, e := s.db.Exec(`INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,versao_entrega,papel_produtor,coordenador,titular_execucao,estado,veredito,criado_em,atualizado_em)
 SELECT $1,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,versao_entrega+10,papel_produtor,coordenador,titular_execucao,CASE WHEN $1='falhou' THEN 'em_andamento' ELSE $1 END,$1,criado_em,atualizado_em FROM transicao_execucao WHERE id=$2`, estado, m.TransicaoID)
			exigirR2(t, e)
			t.Cleanup(func() {
				_, err := s.db.Exec("DELETE FROM transicao_execucao WHERE chave_idempotente=$1", estado)
				exigirR2(t, err)
			})
			if !consultar().Completa {
				t.Fatal("tentativa sem entrega mascarou a vigente")
			}
		})
	}
	for _, sha := range []string{strings.Repeat("c", 40), shaR2} {
		trans.VersaoEntrega++
		trans.SHA = sha
		p.SHA = sha
		p.VersaoEntrega = trans.VersaoEntrega
		iniciar()
		atual := consultar()
		if atual.TransicaoID == 0 || atual.Completa || atual.Variantes[0].Estado != "obsoleta" {
			t.Fatalf("v%d: %v", p.VersaoEntrega, atual.Lacunas)
		}
	}
	achadoR2(t, s, ctx, &c, u, 3, "auth", "X")
	p.Rodada = 4
	if consultar().TransicaoID != 0 {
		t.Error("reuso após devolução por causa não recorrente")
	}
	trans.OrigemEtapa = "revisao"
	trans.Veredito = "devolvida"
	trans.ReservaProdutoraID = nil
	trans.ReservaProdutoraGeracao = nil
	trans.AchadosJSON = `{"contagem":{"menor":2},"itens":[{"classe_causa":"auth","variante":"Y","severidade":"menor"}]}`
	iniciar()
	x := consultar()
	if x.TransicaoID != 0 || !strings.Contains(fmt.Sprint(x.Lacunas), "auth/Y") || !strings.Contains(fmt.Sprint(x.Lacunas), "contagem") {
		t.Fatalf("revisão parcial: %v", x.Lacunas)
	}
}

func TestVariantesR2Retomada(t *testing.T) {
	for _, ponto := range []string{"solicitar", "confirmar", "atualizar", "executor"} {
		t.Run(ponto, func(t *testing.T) {
			s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
			pane := "wA:p9"
			var r Reserva
			ctr := contratoTesteR11(o.ID, u, 3, shaR2)
			obs := IdentidadeObservada{PaneID: pane, Harness: "claude", Modelo: "claude-sonnet-4", Esforco: "medium", Familia: "claude"}
			if ponto == "executor" {
				r = prepararDespachoVivo(t, s, &c, o.ID, u, pane, 3)
				registrarDespachoR12(t, s, &c, o.ID, u, r, pane, 3)
			} else {
				var e error
				r, e = s.ReservarCapacidade(ctx, &c, PedidoReserva{OndaID: o.ID, US: &u, Classe: ClasseRevisor, Papel: "revisao", Dono: c.Nome, ChaveIdempotente: "teste", TTLMS: 300000})
				exigirR2(t, e)
				r, e = s.RenovarReserva(ctx, &c, PedidoRenovacao{ID: r.ID, Geracao: r.Geracao, Dono: c.Nome, PaneID: &pane, StatusUS: ponteiro("rev"), Papel: ponteiro("revisao"), Rodada: ponteiro(3)})
				exigirR2(t, e)
				ctr.Papel = "revisao"
				ctr.ExecutorFamilias = []string{"gemini"}
				_, e = s.RegistrarDespacho(ctx, &c, r.ID, ctr, AlvoDespacho{PRURL: prR2, VersaoEntrega: 2})
				exigirR2(t, e)
				_, e = s.RegistrarConferenciaDespacho(ctx, &c, r.ID, ctr, obs)
				exigirR2(t, e)
				_, e = s.db.Exec(`INSERT INTO despacho_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,papel,tentativa,coordenador,titular_execucao,reserva_id,estado,criado_em,atualizado_em)
 VALUES ('legado','hash',$1,'orq',172,1,3,'revisao',1,$2,'teste',$3,'falha_parcial','agora','agora')`, o.ID, c.Nome, r.ID)
				exigirR2(t, e)
			}
			bloquear := func() { achadoR2(t, s, ctx, &c, u, 1, "cache", "A"); achadoR2(t, s, ctx, &c, u, 2, "cache", "B") }
			p := PedidoRetomada{Chave: "test", Rodada: 3, ReservaID: &r.ID, Geracao: &r.Geracao, PaneID: &pane, StatusPane: "done", SHA: ponteiro("aaaaaaa"), PRURL: ponteiro(prR2), VersaoEntrega: ponteiro(2)}
			if ponto == "executor" {
				bloquear()
				p.SHA = nil
				p.PRURL = nil
				p.VersaoEntrega = nil
			}
			if ponto == "atualizar" {
				// Sem PR no pedido, o controle preenche a execução legada.
				p.PRURL = nil
				errado := p
				errado.VersaoEntrega = ponteiro(1)
				if _, e := s.SolicitarRetomada(ctx, &c, u, errado); codigoErro(e) != CodigoVariantes {
					t.Fatalf("versão divergente: %v", e)
				}
			}
			if ponto == "solicitar" {
				bloquear()
			}
			res, e := s.SolicitarRetomada(ctx, &c, u, p)
			if ponto == "solicitar" {
				if codigoErro(e) != CodigoVariantes || res.Autorizada {
					t.Fatalf("solicitar: %+v %v", res, e)
				}
				obs.Modelo = "outro"
				_, e = s.RegistrarConferenciaDespacho(ctx, &c, r.ID, ctr, obs)
				if codigoErro(e) != "divergencia_modelo" || contarLinhas(t, s, "SELECT count(*) FROM despacho_controle WHERE divergencia") != 1 || contarLinhas(t, s, "SELECT count(*) FROM evento WHERE tipo='us.despacho_divergencia'") != 1 {
					t.Fatalf("divergência: %v", e)
				}
				return
			}
			if e != nil || !res.Autorizada {
				t.Fatalf("solicitar: %+v %v", res, e)
			}
			if ponto == "confirmar" {
				bloquear()
			}
			p.ConfirmarPreEnvio = true
			pre, e := s.SolicitarRetomada(ctx, &c, u, p)
			if ponto == "confirmar" {
				if codigoErro(e) != CodigoVariantes || pre.Autorizada {
					t.Fatalf("pré-envio: %+v %v", pre, e)
				}
				return
			}
			if e != nil || !pre.Autorizada {
				t.Fatalf("pré-envio: %+v %v", pre, e)
			}
			if ponto == "atualizar" {
				bloquear()
			}
			_, e = s.AtualizarRetomada(ctx, &c, u, AtualizacaoRetomada{Chave: p.Chave, Status: StatusRetomadaEnviada, TokenEnvio: pre.Retomada.TokenEnvio})
			exigirR2(t, e)
		})
	}
}

func TestVariantesR2Isolamento(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "ana", "Ana", false)
	ctx := naMaquina(ana, "k1", "host")
	outra := naMaquina(ana, "k2", "host2")
	bia := naMaquina(pessoa(t, s, "bia", "Bia", false), "k3", "host3")
	for _, x := range []context.Context{ctx, outra, bia} {
		pulsar(t, s, x)
	}
	c, e := s.RegistrarCoord(ctx, Registro{Nome: "coord", Pane: "wA:p1", Workspace: "wA"})
	exigirR2(t, e)
	u := refs.US{Projeto: "orq", Ref: 172}
	_, e = s.CriarOnda(ctx, c, NovaOnda{Titulo: "Onda", Nome: "onda", Ate: "mr-pronta", US: []refs.US{u}})
	exigirR2(t, e)
	achadoR2(t, s, ctx, &c, u, 1, "cache", "A")
	p := AlvoVariantes{1, 3, prR2, shaR2, 1}
	if _, e = s.ConsultarValidacaoVariantes(bia, nil, u, p); e == nil {
		t.Fatal("leitura cruzada")
	}
	if m, e := s.ConsultarValidacaoVariantes(outra, nil, u, p); e != nil || len(m.Historico) != 1 {
		t.Fatalf("leitura da dona: %v", e)
	}
	for x, codigo := range map[context.Context]string{bia: "nao_encontrado", outra: "maquina_divergente"} {
		_, e = s.RegistrarValidacaoVariantes(x, nil, u, LoteVariantes{AlvoVariantes: p, Chave: "chave", Itens: []ProvaVariante{{Classe: "cache", Variante: "A", Achados: []int64{1}, Caso: "teste", Resultado: "aprovado", Evidencia: "log"}}})
		if codigoErro(e) != codigo {
			t.Fatalf("acesso cruzado: %v", e)
		}
	}
}

func TestVariantesR2Dispensa(t *testing.T) {
	s, ctx, c, _, u := prepararAmbienteRetomada(t, 172)
	for r := 1; r <= 3; r++ {
		achadoR2(t, s, ctx, &c, u, r, "cache", "A")
	}
	p, e := s.AbrirPendencia(ctx, &c, u, "duvida", "Dispensar A?", "w1:p2")
	exigirR2(t, e)
	consultar := func() CoberturaVariante {
		m, e := s.ConsultarValidacaoVariantes(ctx, &c, u, AlvoVariantes{1, 4, prR2, shaR2, 1})
		exigirR2(t, e)
		return m.Variantes[0]
	}
	ids, e := json.Marshal(consultar().Achados)
	exigirR2(t, e)
	resp := fmt.Sprintf("Dispensar %s A", ids)
	executar := func(q string, args ...any) { t.Helper(); _, e := s.db.Exec(q, args...); exigirR2(t, e) }
	executar("UPDATE pendencia SET resposta=$1", resp)
	executar("UPDATE revisao_classe_decisao SET natureza='decisao_humana',status='resolvida',pendencia_numero=$1", p.Numero)
	if consultar().Estado != "dispensada" {
		t.Fatal("dispensa simples ignorada")
	}
	executar(`INSERT INTO pendencia_item(projeto,ref,pendencia_numero,item_codigo,ordem,titulo,efeito,recomendacao,opcoes,resposta_texto,resposta_versao)
VALUES ('orq',172,$1,'a',1,'item','efeito','sim','[]',$2,1)`, p.Numero, resp)
	executar("UPDATE revisao_classe_decisao SET pendencia_item_codigo='a',pendencia_item_versao=1")
	if consultar().Estado != "dispensada" {
		t.Fatal("dispensa em lote ignorada")
	}
	executar("UPDATE pendencia_item SET divergencia_pos_consumo=true")
	if consultar().Estado == "dispensada" {
		t.Fatal("divergência ignorada")
	}
}

func TestVariantesR2ChaveReserva(t *testing.T) {
	s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
	pedido := PedidoReserva{OndaID: o.ID, US: &u, Classe: ClasseRevisor, Papel: "revisao", Dono: c.Nome, ChaveIdempotente: "original", TTLMS: 300000}
	r, e := s.ReservarCapacidade(ctx, &c, pedido)
	exigirR2(t, e)
	ctr := contratoTesteR11(o.ID, u, 3, shaR2)
	ctr.Papel = "revisao"
	ctr.ExecutorFamilias = []string{"gemini"}
	_, e = s.RegistrarDespacho(ctx, &c, r.ID, ctr, AlvoDespacho{PRURL: prR2, VersaoEntrega: 1})
	exigirR2(t, e)
	agora := s.Now().Add(2 * time.Second)
	s.Now = func() time.Time { return agora }
	_, e = s.LiberarReserva(ctx, &c, PedidoLiberacao{ID: r.ID, Geracao: r.Geracao, Dono: c.Nome, Motivo: CodigoVariantes, PaneVerificado: &PaneVerificado{PaneID: "wA:p9", Status: "ausente", VerificadoEm: agora.UTC().Format(time.RFC3339Nano)}})
	exigirR2(t, e)
	if _, e = s.ReservarCapacidade(ctx, &c, pedido); codigoErro(e) != CodigoReservaEncerrada {
		t.Fatalf("reuso da chave: %v", e)
	}
}

func TestVariantesR3RelatorioSemObservacao(t *testing.T) {
	s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
	r := prepararDespachoVivo(t, s, &c, o.ID, u, "wA:p9", 3)
	registrarDespachoR12(t, s, &c, o.ID, u, r, "wA:p9", 3)
	achadoR2(t, s, ctx, &c, u, 1, "cache", "A")
	achadoR2(t, s, ctx, &c, u, 2, "cache", "B")
	tr, err := s.IniciarTransicao(ctx, &c, u, PedidoIniciarTransicao{
		Rodada: 3, OrigemEtapa: "implementacao", PRURL: prR2, SHA: shaR2, VersaoEntrega: 1,
		ReservaProdutoraID: &r.ID, ReservaProdutoraGeracao: &r.Geracao, TitularExecucao: "produtor",
		RelatorioHash: strings.Repeat("b", 64), Veredito: "entregue",
	})
	exigirR2(t, err)
	m, err := s.ConsultarValidacaoVariantes(ctx, &c, u, AlvoVariantes{1, 3, prR2, shaR2, 1})
	exigirR2(t, err)
	if tr.Transicao.RelatorioDisponivelEm != nil || m.TransicaoID != 0 || m.Completa {
		t.Fatal("o horário da transição substituiu a observação do relatório")
	}
}
