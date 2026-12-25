package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

type cenarioLoteHistorico struct {
	st         *Store
	ctx        context.Context
	coord      Coordenador
	ondaID     int64
	us         refs.US
	pend       refs.Pend
	prURL      string
	loteRodada int
	rodadaAlvo int
	tResp      time.Time
}

func prepararLoteHistorico(t *testing.T, refNum int, prURL string, loteRodada, rodadaAlvo int, resultadoRev string, rodadaAprov int) cenarioLoteHistorico {
	t.Helper()
	st := novoStore(t)
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	agora := base
	st.Now = func() time.Time { return agora }
	ctx := context.Background()

	coord, err := st.RegistrarCoord(ctx, Registro{Nome: "roadmap-orq", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: refNum}
	onda, err := st.CriarOnda(ctx, coord, NovaOnda{
		Titulo: "Onda histórica", Ate: "merge", Ordem: "livre", US: []refs.US{u},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AdicionarMR(ctx, &coord, u, prURL); err != nil {
		t.Fatal(err)
	}

	itemCod := fmt.Sprintf("r%d", rodadaAlvo)
	itemTitulo := fmt.Sprintf("Autorizar somente a R%d", rodadaAlvo)
	reg, err := st.RegistrarPendencia(ctx, NovaPendencia{
		US:      u,
		Tipo:    "decisao",
		Titulo:  fmt.Sprintf("Autorização de rodada R%d", rodadaAlvo),
		Autor:   "coord",
		Detalhe: "Lote histórico sem ação canônica.",
		Slug:    fmt.Sprintf("hist-%d-r%d", refNum, rodadaAlvo),
		Arquivo: fmt.Sprintf("hist-%d-r%d.md", refNum, rodadaAlvo),
		Hash:    fmt.Sprintf("hash-%d-%d", refNum, rodadaAlvo),
		Lote:    &LotePendencia{PRURL: prURL, Ciclo: 1, Rodada: loteRodada},
		Itens: []NovoItemPendencia{{
			Codigo:       itemCod,
			Titulo:       fmt.Sprintf("Rodada R%d", rodadaAlvo),
			Efeito:       "Autoriza rodada limitada",
			Recomendacao: "Executar rodada",
			Opcoes: []Opcao{
				{ID: 1, Titulo: itemTitulo, Descricao: "Somente esta rodada."},
				{ID: 2, Titulo: "Não autorizar", Descricao: "Parar aqui."},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pRef := refs.Pend{US: u, Numero: reg.Pendencia.Numero}

	// Pessoa responde a opção 1 (sem acao nem texto livre).
	agora = base.Add(10 * time.Minute)
	tResp := agora
	if _, err := st.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
		Por:   "cedric",
		Itens: []RespostaItem{{Codigo: itemCod, Opcao: intPtr(1), VersaoEsperada: intPtr(0)}},
	}); err != nil {
		t.Fatal(err)
	}

	// Despacho de implementação exatamente em N, após a resposta.
	agora = tResp.Add(5 * time.Minute)
	papelImpl := "implementacao"
	rodN := rodadaAlvo
	if _, err := st.RegistrarTelemetria(ctx, &coord, u, NovoEventoTelemetria{
		Rodada: &rodN,
		Tipo:   "despacho",
		Chave:  fmt.Sprintf("desp-%d-r%d", refNum, rodadaAlvo),
		Papel:  &papelImpl,
	}); err != nil {
		t.Fatal(err)
	}

	// Revisão concluída (aprovada ou devolvida) exatamente em N, após a resposta.
	agora = tResp.Add(15 * time.Minute)
	if _, err := st.RegistrarRevisao(ctx, &coord, u, NovaRevisao{
		Rodada:    rodadaAlvo,
		Resultado: resultadoRev,
	}); err != nil {
		t.Fatal(err)
	}

	// Aprovação vigente dessa PR em rodada >= N, após a resposta.
	agora = tResp.Add(30 * time.Minute)
	if _, err := st.AprovarPR(ctx, &coord, u, AprovacaoPR{
		Rodada: rodadaAprov,
		PRURL:  prURL,
		SHA:    "1234567890abcdef1234567890abcdef12345678",
	}); err != nil {
		t.Fatal(err)
	}

	// US concluída (done).
	agora = tResp.Add(40 * time.Minute)
	if _, _, err := st.AtualizarStatus(ctx, &coord, u, MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}

	return cenarioLoteHistorico{
		st:         st,
		ctx:        ctx,
		coord:      coord,
		ondaID:     onda.ID,
		us:         u,
		pend:       pRef,
		prURL:      prURL,
		loteRodada: loteRodada,
		rodadaAlvo: rodadaAlvo,
		tResp:      tResp,
	}
}

func TestLoteHistoricoResolucaoFormatosReais(t *testing.T) {
	// Formato real 1: estilo TG-147#P7 (lote R7, r8, "Autorizar somente a R8", R8 aprovada, PR #86 BasisTI -> basisti).
	c147 := prepararLoteHistorico(t, 147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
	// Grava resposta do pai previamente para confirmar preservação integral.
	if _, err := c147.st.db.ExecContext(c147.ctx, `UPDATE pendencia SET resposta = 'nota-pai-original' WHERE projeto = 'orq' AND ref = 147 AND numero = $1`, c147.pend.Numero); err != nil {
		t.Fatal(err)
	}

	// Regressão: antes de resolver, o controle de retomada continua bloqueando o lote histórico!
	retBloq, err := c147.st.SolicitarRetomada(c147.ctx, &c147.coord, c147.us, PedidoRetomada{
		Chave: "ret-147-r8", Rodada: 8, Papel: strPtr("implementacao"), Motivo: "ociosa", PRURL: &c147.prURL,
	})
	if err != nil {
		t.Fatalf("SolicitarRetomada: %v", err)
	}
	if retBloq.Autorizada || retBloq.Impedimento != "decisao_vetada_ou_adiada" {
		t.Fatalf("esperava bloqueio conservador na retomada antes da resolução, veio %+v", retBloq)
	}

	res147, err := c147.st.ResolverPendencia(c147.ctx, &c147.coord, c147.pend, "texto-ignorado-na-baixa")
	if err != nil {
		t.Fatalf("TG-147 P7 deveria resolver via baixa administrativa, veio %v", err)
	}
	if res147.Aberta || res147.EncerramentoAdminMotivo == nil || !strings.Contains(*res147.EncerramentoAdminMotivo, "r8: R8 aprovada, aprovação vigente R8") {
		t.Fatalf("resultado inesperado TG-147: aberta=%v motivo=%v", res147.Aberta, res147.EncerramentoAdminMotivo)
	}
	// Preserva resposta do pai e item intactos.
	if res147.Resposta == nil || *res147.Resposta != "nota-pai-original" {
		t.Fatalf("resposta do pai deveria ser preservada, veio %v", res147.Resposta)
	}
	if len(res147.Itens) != 1 || res147.Itens[0].RespostaOpcao == nil || *res147.Itens[0].RespostaOpcao != 1 || res147.Itens[0].RespostaVersao != 1 || res147.Itens[0].ConsumidaEm != nil {
		t.Fatalf("item deveria ser preservado intacto: %+v", res147.Itens)
	}
	// Nenhum despacho ou retomada nova foi criada pela resolução.
	var nDesp, nRet, nTrans int
	_ = c147.st.db.QueryRowContext(c147.ctx, `SELECT COUNT(*) FROM despacho_execucao WHERE projeto='orq' AND ref=147`).Scan(&nDesp)
	_ = c147.st.db.QueryRowContext(c147.ctx, `SELECT COUNT(*) FROM retomada_tentativa WHERE projeto='orq' AND ref=147`).Scan(&nRet)
	_ = c147.st.db.QueryRowContext(c147.ctx, `SELECT COUNT(*) FROM transicao_execucao WHERE projeto='orq' AND ref=147`).Scan(&nTrans)
	if nDesp != 0 || nRet != 0 || nTrans != 0 {
		t.Fatalf("resolver não pode criar despacho/retomada/transição: desp=%d ret=%d trans=%d", nDesp, nRet, nTrans)
	}
	// Evento pend.resolver gravado apenas com identificador e motivo controlado (sem duplicar resposta do pai nem texto livre).
	var detJSON string
	if err := c147.st.db.QueryRowContext(c147.ctx, `SELECT detalhe FROM evento WHERE projeto='orq' AND ref=147 AND tipo='pend.resolver' ORDER BY id DESC LIMIT 1`).Scan(&detJSON); err != nil {
		t.Fatalf("evento pend.resolver ausente: %v", err)
	}
	var det map[string]any
	if err := json.Unmarshal([]byte(detJSON), &det); err != nil {
		t.Fatal(err)
	}
	if det["encerramento_admin_motivo"] == nil || !strings.Contains(fmt.Sprint(det["encerramento_admin_motivo"]), "r8: R8 aprovada") {
		t.Fatalf("evento pend.resolver sem motivo administrativo esperado: %s", detJSON)
	}
	if _, temResp := det["resposta"]; temResp || strings.Contains(detJSON, "nota-pai-original") || strings.Contains(detJSON, "texto-ignorado-na-baixa") {
		t.Fatalf("evento administrativo não pode copiar texto livre do pai nem --resposta: %s", detJSON)
	}

	// Formato real 2: estilo TG-148#P1 (lote R5, r6, "Autorizar somente a R6", R6 devolvida, aprovação vigente R9, PR #88).
	c148 := prepararLoteHistorico(t, 148, "https://github.com/BasisTI/orq/pull/88", 5, 6, "devolvida", 9)
	res148, err := c148.st.ResolverPendencia(c148.ctx, &c148.coord, c148.pend, "")
	if err != nil {
		t.Fatalf("TG-148 P1 deveria resolver via baixa administrativa, veio %v", err)
	}
	if res148.Aberta || res148.EncerramentoAdminMotivo == nil || !strings.Contains(*res148.EncerramentoAdminMotivo, "r6: R6 devolvida, aprovação vigente R9") {
		t.Fatalf("resultado inesperado TG-148: aberta=%v motivo=%v", res148.Aberta, res148.EncerramentoAdminMotivo)
	}
	if res148.Resposta != nil {
		t.Fatalf("resposta do pai nula deveria permanecer nula, veio %q", *res148.Resposta)
	}

	// Precisão em segundos: despacho, revisão, aprovação e baixa no mesmo segundo (estritamente após a resposta).
	cMesmoSeg := prepararLoteHistorico(t, 149, "https://github.com/BasisTI/orq/pull/89", 7, 8, "aprovada", 8)
	mesmoSeg := cMesmoSeg.tResp.Add(1 * time.Second).UTC().Format(time.RFC3339)
	cMesmoSeg.st.Now = func() time.Time { return cMesmoSeg.tResp.Add(1 * time.Second) }
	if _, err := cMesmoSeg.st.db.ExecContext(cMesmoSeg.ctx, `UPDATE telemetria_evento SET origem_em = $1, observado_em = $1 WHERE projeto='orq' AND ref=149`, mesmoSeg); err != nil {
		t.Fatal(err)
	}
	if _, err := cMesmoSeg.st.db.ExecContext(cMesmoSeg.ctx, `UPDATE revisao_rodada SET registrada_em = $1 WHERE projeto='orq' AND ref=149`, mesmoSeg); err != nil {
		t.Fatal(err)
	}
	if _, err := cMesmoSeg.st.db.ExecContext(cMesmoSeg.ctx, `UPDATE revisao_pr_aprovacao SET aprovada_em = $1 WHERE projeto='orq' AND ref=149`, mesmoSeg); err != nil {
		t.Fatal(err)
	}
	if res, err := cMesmoSeg.st.ResolverPendencia(cMesmoSeg.ctx, &cMesmoSeg.coord, cMesmoSeg.pend, ""); err != nil || res.Aberta {
		t.Fatalf("mesmo segundo coerente após resposta deveria passar, veio err=%v aberta=%v", err, res.Aberta)
	}

	// Telemetria observada com atraso coerente (resp < origem <= revisão < observação <= baixa).
	cAtraso := prepararLoteHistorico(t, 150, "https://github.com/BasisTI/orq/pull/90", 7, 8, "aprovada", 8)
	origAntesRev := cAtraso.tResp.Add(5 * time.Minute).UTC().Format(time.RFC3339)
	obsDepoisRev := cAtraso.tResp.Add(25 * time.Minute).UTC().Format(time.RFC3339)
	if _, err := cAtraso.st.db.ExecContext(cAtraso.ctx, `UPDATE telemetria_evento SET origem_em = $1, observado_em = $2 WHERE projeto='orq' AND ref=150`, origAntesRev, obsDepoisRev); err != nil {
		t.Fatal(err)
	}
	if res, err := cAtraso.st.ResolverPendencia(cAtraso.ctx, &cAtraso.coord, cAtraso.pend, ""); err != nil || res.Aberta {
		t.Fatalf("telemetria observada com atraso e origem coerente deveria passar, veio err=%v aberta=%v", err, res.Aberta)
	}
}

func TestLoteHistoricoClassificacaoEControlesNegativos(t *testing.T) {
	// Regressão direta no catálogo: a frase histórica NUNCA é classificada como coerente ou positiva.
	oHist := Opcao{ID: 1, Titulo: "Autorizar somente a R8"}
	if a := classificarOpcao(oHist, ""); a.Coerente || a.Efeito != EfeitoInconclusivo {
		t.Fatalf("catálogo não deve reconhecer opção histórica: %+v", a)
	}
	opsJSON, _ := json.Marshal([]Opcao{oHist})
	if efeitoPositivoDaEscolha(sql.NullString{}, sql.NullInt64{Int64: 1, Valid: true}, sql.NullString{String: string(opsJSON), Valid: true}, "", EfeitoAutorizaReenvio) {
		t.Fatalf("opção histórica não pode conceder efeito positivo de autorização")
	}
	if veta, _ := efeitoVetoDaEscolha(sql.NullString{}, sql.NullInt64{Int64: 1, Valid: true}, sql.NullString{String: string(opsJSON), Valid: true}); !veta {
		t.Fatalf("efeitoVetoDaEscolha deve continuar conservador para opção histórica")
	}

	casos := []struct {
		nome       string
		itemCod    string
		opcoes     []Opcao
		opResp     sql.NullInt64
		txtResp    sql.NullString
		respEm     sql.NullString
		div        bool
		loteRodada int
		want       classificacaoItemResolucao
	}{
		{
			nome:       "historico valido N=lote+1",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoAutorizacaoHistorica,
		},
		{
			nome:       "N igual a rodada do lote rejeitado",
			itemCod:    "r7",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R7"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "codigo divergente do titulo",
			itemCod:    "r6",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "titulo ambiguo com interrogacao",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8?"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "texto livre complementar ambiguo",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			txtResp:    sql.NullString{String: "somente se o CI passar", Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "texto livre puro sem opcao",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			txtResp:    sql.NullString{String: "Autorizar somente a R8", Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "acao desconhecida na opcao",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Acao: "acao_desconhecida", Titulo: "Autorizar somente a R8"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoInconclusivo,
		},
		{
			nome:       "veto canonico",
			itemCod:    "a",
			opcoes:     opcoesReenvio(),
			opResp:     sql.NullInt64{Int64: 2, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoVetadoOuAdiado,
		},
		{
			nome:       "adiamento canonico",
			itemCod:    "a",
			opcoes:     opcoesReenvio(),
			opResp:     sql.NullInt64{Int64: 3, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoVetadoOuAdiado,
		},
		{
			nome:       "autorizacao canonica liberada",
			itemCod:    "a",
			opcoes:     opcoesReenvio(),
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			loteRodada: 7,
			want:       itemResolucaoLiberado,
		},
		{
			nome:       "sem resposta",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			loteRodada: 7,
			want:       itemResolucaoPendente,
		},
		{
			nome:       "divergencia pos consumo",
			itemCod:    "r8",
			opcoes:     []Opcao{{ID: 1, Titulo: "Autorizar somente a R8"}},
			opResp:     sql.NullInt64{Int64: 1, Valid: true},
			respEm:     sql.NullString{String: "2026-12-20T10:10:00Z", Valid: true},
			div:        true,
			loteRodada: 7,
			want:       itemResolucaoPendente,
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			b, _ := json.Marshal(tc.opcoes)
			got, _ := classificarItemParaResolucao(tc.itemCod, string(b), tc.opResp, tc.txtResp, tc.respEm, tc.div, tc.loteRodada)
			if got != tc.want {
				t.Fatalf("classificarItemParaResolucao(%s) = %v, quer %v", tc.nome, got, tc.want)
			}
		})
	}
}

func TestLoteHistoricoEvidenciaCumulativaControlesNegativos(t *testing.T) {
	testes := []struct {
		nome     string
		mutar    func(t *testing.T, c cenarioLoteHistorico)
		wantCode string
	}{
		{
			nome: "sem despacho em N",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `DELETE FROM telemetria_evento WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "despacho previo a resposta",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				antes := c.tResp.Add(-1 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE telemetria_evento SET origem_em = $1, observado_em = $1 WHERE projeto='orq' AND ref=$2`, antes, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "despacho com papel revisao em vez de implementacao",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE telemetria_evento SET papel = 'revisao' WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "sem revisao em N",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `DELETE FROM revisao_rodada WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "revisao falhou em N",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_rodada SET resultado = 'falhou' WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "revisao previa a resposta",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				antes := c.tResp.Add(-1 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_rodada SET registrada_em = $1 WHERE projeto='orq' AND ref=$2`, antes, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "sem aprovacao vigente da PR",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `DELETE FROM revisao_pr_aprovacao WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "aprovacao vigente anterior a rodada N",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_pr_aprovacao SET rodada = 7 WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "aprovacao vigente previa a resposta",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				antes := c.tResp.Add(-1 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_pr_aprovacao SET aprovada_em = $1 WHERE projeto='orq' AND ref=$2`, antes, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "US nao esta done",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE us SET status = 'rev' WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "ciclo atual diferente do ciclo do lote",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE us SET ciclo = 2 WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "ambiguidade entre PRs na mesma US",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, _, err := c.st.AdicionarMR(c.ctx, &c.coord, c.us, "https://github.com/BasisTI/orq/pull/999"); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "PR vinculada diferente da PR do lote",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE mr SET url = 'https://github.com/BasisTI/orq/pull/999' WHERE projeto='orq' AND ref=$1`, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "despacho com origem no futuro",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				futuro := c.tResp.Add(24 * time.Hour).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE telemetria_evento SET origem_em = $1 WHERE projeto='orq' AND ref=$2`, futuro, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "despacho invertido posterior a revisao",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				depoisRev := c.tResp.Add(20 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE telemetria_evento SET origem_em = $1, observado_em = $1 WHERE projeto='orq' AND ref=$2`, depoisRev, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "despacho com origem posterior a observacao",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				orig := c.tResp.Add(10 * time.Minute).UTC().Format(time.RFC3339)
				obs := c.tResp.Add(5 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE telemetria_evento SET origem_em = $1, observado_em = $2 WHERE projeto='orq' AND ref=$3`, orig, obs, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "revisao no futuro na hora da baixa",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				futuro := c.tResp.Add(2 * time.Hour).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_rodada SET registrada_em = $1 WHERE projeto='orq' AND ref=$2`, futuro, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "aprovacao anterior a revisao de N",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				antesRev := c.tResp.Add(10 * time.Minute).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_pr_aprovacao SET aprovada_em = $1 WHERE projeto='orq' AND ref=$2`, antesRev, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "aprovacao no futuro na hora da baixa",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				futuro := c.tResp.Add(2 * time.Hour).UTC().Format(time.RFC3339)
				if _, err := c.st.db.ExecContext(c.ctx, `UPDATE revisao_pr_aprovacao SET aprovada_em = $1 WHERE projeto='orq' AND ref=$2`, futuro, c.us.Ref); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "lote_autorizacao_sem_evidencia",
		},
		{
			nome: "episodio aberto vinculado ao lote",
			mutar: func(t *testing.T, c cenarioLoteHistorico) {
				if _, err := c.st.db.ExecContext(c.ctx, `INSERT INTO revisao_classe_decisao
					(projeto, ref, onda_id, ciclo, pr_url, classe_causa, sequencia, escalada_codigo, primeira_rodada, primeira_em, pendencia_numero, pendencia_item_codigo, status, criada_em, atualizada_em)
					VALUES ('orq', $1, $2, 1, 'https://github.com/basisti/orq/pull/86', 'cls_x', 1, 'esc-147', 7, '2026-12-20T10:00:00Z', $3, 'r8', 'aberta', '2026-12-20T10:00:00Z', '2026-12-20T10:00:00Z')`,
					c.us.Ref, c.ondaID, c.pend.Numero); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "episodios_lote_abertos",
		},
	}

	for _, tc := range testes {
		t.Run(tc.nome, func(t *testing.T) {
			c := prepararLoteHistorico(t, 147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
			tc.mutar(t, c)
			_, err := c.st.ResolverPendencia(c.ctx, &c.coord, c.pend, "")
			if err == nil {
				t.Fatalf("esperava erro %q, mas resolveu", tc.wantCode)
			}
			if got := output.AsError(err).Code; got != tc.wantCode {
				t.Fatalf("código de erro = %q, quer %q (err=%v)", got, tc.wantCode, err)
			}
		})
	}
}

func TestLoteHistoricoMistoEPermissoes(t *testing.T) {
	// Lote misto: item 1 elegível (r8 cumprida) + item 2 bloqueador -> avalia TODOS os itens.
	casosMistos := []struct {
		nome     string
		opItem2  []Opcao
		respOp2  *int
		respTxt2 string
		wantCode string
	}{
		{
			nome:     "segundo item sem resposta",
			opItem2:  opcoesReenvio(),
			respOp2:  nil,
			wantCode: "lote_incompleto",
		},
		{
			nome:     "segundo item vetado",
			opItem2:  opcoesReenvio(),
			respOp2:  intPtr(2),
			wantCode: "lote_vetado_ou_adiado",
		},
		{
			nome:     "segundo item adiado",
			opItem2:  opcoesReenvio(),
			respOp2:  intPtr(3),
			wantCode: "lote_vetado_ou_adiado",
		},
		{
			nome:     "segundo item inconclusivo",
			opItem2:  []Opcao{{ID: 1, Titulo: "Talvez seguir depois"}, {ID: 2, Titulo: "Não seguir"}},
			respOp2:  intPtr(1),
			wantCode: "lote_escolha_inconclusiva",
		},
	}

	for _, tc := range casosMistos {
		t.Run(tc.nome, func(t *testing.T) {
			c := prepararLoteHistorico(t, 147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
			b, _ := json.Marshal(tc.opItem2)
			var respEm any
			var respVer int
			if tc.respOp2 != nil || tc.respTxt2 != "" {
				respEm = c.tResp.UTC().Format(time.RFC3339)
				respVer = 1
			}
			if _, err := c.st.db.ExecContext(c.ctx, `INSERT INTO pendencia_item
				(projeto, ref, pendencia_numero, item_codigo, ordem, titulo, efeito, recomendacao, opcoes, resposta_opcao, resposta_texto, respondida_em, respondida_por, resposta_versao)
				VALUES ('orq', 147, $1, 'extra', 2, 'Item extra', 'ef', 'rec', $2, $3, $4, $5, 'cedric', $6)`,
				c.pend.Numero, string(b), tc.respOp2, nulo(tc.respTxt2), respEm, respVer); err != nil {
				t.Fatal(err)
			}
			_, err := c.st.ResolverPendencia(c.ctx, &c.coord, c.pend, "")
			if err == nil || output.AsError(err).Code != tc.wantCode {
				t.Fatalf("esperava %q, veio %v", tc.wantCode, err)
			}
		})
	}

	// Permissão: Gerente em onda alheia recebe somente_comunicacao; Desenvolvedor em onda alheia recebe nao_encontrado.
	c := prepararLoteHistorico(t, 147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
	ana, err := c.st.EntrarUsuario(c.ctx, "sub-ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctxGil := pessoa(t, c.st, "sub-gil", "Gil", true)
	ctxBia := pessoa(t, c.st, "sub-bia", "Bia", false)
	if _, err := c.st.db.ExecContext(c.ctx, `UPDATE onda SET dono_id = $1 WHERE id = $2`, ana.ID, c.ondaID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.ResolverPendencia(ctxGil, nil, c.pend, ""); err == nil || output.AsError(err).Code != CodigoSomenteComunicacao {
		t.Fatalf("gerente em onda alheia deveria receber somente_comunicacao, veio %v", err)
	}
	if _, err := c.st.ResolverPendencia(ctxBia, nil, c.pend, ""); err == nil || output.AsError(err).Code != "nao_encontrado" {
		t.Fatalf("desenvolvedor em onda alheia deveria receber nao_encontrado, veio %v", err)
	}
}

func TestLoteHistoricoEncerramentoOndaProxima(t *testing.T) {
	st := novoStore(t)
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	agora := base
	st.Now = func() time.Time { return agora }
	ctx := context.Background()

	coord, err := st.RegistrarCoord(ctx, Registro{Nome: "roadmap-orq", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	u147 := refs.US{Projeto: "orq", Ref: 147}
	u148 := refs.US{Projeto: "orq", Ref: 148}
	onda, err := st.CriarOnda(ctx, coord, NovaOnda{
		Titulo: "Onda 457", Ate: "merge", Ordem: "livre", US: []refs.US{u147, u148},
	})
	if err != nil {
		t.Fatal(err)
	}

	montar := func(u refs.US, prURL string, loteRod, rodAlvo int, resRev string, rodAprov int) refs.Pend {
		if _, _, err := st.AdicionarMR(ctx, &coord, u, prURL); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.ExecContext(ctx, `UPDATE mr SET estado = 'mesclada' WHERE projeto = $1 AND ref = $2`, u.Projeto, u.Ref); err != nil {
			t.Fatal(err)
		}
		itemCod := fmt.Sprintf("r%d", rodAlvo)
		reg, err := st.RegistrarPendencia(ctx, NovaPendencia{
			US: u, Tipo: "decisao", Titulo: fmt.Sprintf("Autorizar R%d", rodAlvo), Autor: "coord",
			Detalhe: "lote", Slug: fmt.Sprintf("s-%d", u.Ref), Arquivo: fmt.Sprintf("s-%d.md", u.Ref), Hash: fmt.Sprintf("h-%d", u.Ref),
			Lote: &LotePendencia{PRURL: prURL, Ciclo: 1, Rodada: loteRod},
			Itens: []NovoItemPendencia{{
				Codigo: itemCod, Titulo: fmt.Sprintf("R%d", rodAlvo), Efeito: "ef", Recomendacao: "rec",
				Opcoes: []Opcao{{ID: 1, Titulo: fmt.Sprintf("Autorizar somente a R%d", rodAlvo)}, {ID: 2, Titulo: "Não autorizar"}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pRef := refs.Pend{US: u, Numero: reg.Pendencia.Numero}
		agora = base.Add(10 * time.Minute)
		if _, err := st.ResponderItensPendencia(ctx, &coord, pRef, PedidoRespostaItens{
			Por: "cedric", Itens: []RespostaItem{{Codigo: itemCod, Opcao: intPtr(1), VersaoEsperada: intPtr(0)}},
		}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(15 * time.Minute)
		papelImpl := "implementacao"
		rN := rodAlvo
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, NovoEventoTelemetria{
			Rodada: &rN, Tipo: "despacho", Chave: fmt.Sprintf("d-%d-r%d", u.Ref, rodAlvo), Papel: &papelImpl,
		}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(20 * time.Minute)
		if _, err := st.RegistrarRevisao(ctx, &coord, u, NovaRevisao{Rodada: rodAlvo, Resultado: resRev}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(30 * time.Minute)
		if _, err := st.AprovarPR(ctx, &coord, u, AprovacaoPR{Rodada: rodAprov, PRURL: prURL, SHA: "1234567890abcdef1234567890abcdef12345678"}); err != nil {
			t.Fatal(err)
		}
		agora = base.Add(40 * time.Minute)
		if _, _, err := st.AtualizarStatus(ctx, &coord, u, MudancaStatus{Status: "done"}); err != nil {
			t.Fatal(err)
		}
		return pRef
	}

	p147 := montar(u147, "https://github.com/BasisTI/orq/pull/86", 7, 8, "aprovada", 8)
	p148 := montar(u148, "https://github.com/BasisTI/orq/pull/88", 5, 6, "devolvida", 9)

	// 1. Antes de resolver: ambos impedem encerramento.
	prox, err := st.ProximaUS(ctx, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || prox.Encerramento.Pronta || len(prox.Encerramento.Faltam) != 2 {
		t.Fatalf("esperava 2 impedimentos antes de resolver, veio %+v", prox.Encerramento)
	}

	// 2. Resolve somente o primeiro: onda ainda não está pronta.
	if _, err := st.ResolverPendencia(ctx, &coord, p147, ""); err != nil {
		t.Fatal(err)
	}
	prox, err = st.ProximaUS(ctx, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || prox.Encerramento.Pronta || len(prox.Encerramento.Faltam) != 1 {
		t.Fatalf("esperava 1 impedimento após resolver só o 1º lote, veio %+v", prox.Encerramento)
	}

	// 3. Abre uma 3ª pendência simples e resolve o 2º lote: onda ainda bloqueada pelo outro impedimento.
	pExtra, err := st.AbrirPendencia(ctx, &coord, u148, "duvida", "Outro impedimento", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolverPendencia(ctx, &coord, p148, ""); err != nil {
		t.Fatal(err)
	}
	prox, err = st.ProximaUS(ctx, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || prox.Encerramento.Pronta || len(prox.Encerramento.Faltam) != 1 {
		t.Fatalf("esperava onda ainda bloqueada pela pendência extra, veio %+v", prox.Encerramento)
	}

	// 4. Resolve o último impedimento: onda fica pronta!
	if _, err := st.ResolverPendencia(ctx, &coord, refs.Pend{US: u148, Numero: pExtra.Numero}, "ok"); err != nil {
		t.Fatal(err)
	}
	prox, err = st.ProximaUS(ctx, onda.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prox.Encerramento == nil || !prox.Encerramento.Pronta || prox.Encerramento.Comando == nil {
		t.Fatalf("esperava onda pronta para encerrar, veio %+v", prox.Encerramento)
	}
}
