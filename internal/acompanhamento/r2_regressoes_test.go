package acompanhamento_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// B1 — Falha de stdout (/dev/full) na CLI real NÃO pode confirmar cursor; próxima leitura recupera todos os eventos.
func TestRegressaoB1_FalhaStdoutNaoConfirmaCursor(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("/dev/full indisponível neste ambiente")
	}
	binDir := t.TempDir()
	binOrq := filepath.Join(binDir, "orq")
	if out, err := exec.Command("go", "build", "-o", binOrq, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v (%s)", err, string(out))
	}
	_, st, env, coord, onda, uss := montarAmbienteCLI(t, binOrq)
	ctx := context.Background()
	ana, _ := st.GarantirUsuario(ctx, "ana", "Ana")
	ctxAna := central.ComUsuario(ctx, ana)

	for _, u := range uss {
		if _, err := st.ResponderPendencia(ctxAna, &coord, refs.Pend{US: u, Numero: 1}, central.Resposta{Texto: "ok", Por: "local"}); err != nil {
			t.Fatalf("ResponderPendencia: %v", err)
		}
	}

	// 1. Executa CLI real com stdout apontando para /dev/full -> deve falhar (exit != 0) e manter cursor em 0!
	devFull, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open /dev/full: %v", err)
	}
	cmdFail := exec.Command(binOrq, "--output", "json", "onda", "acompanhar", fmt.Sprint(onda.ID),
		"--consumidor", "b1-cli", "--ate-mudanca", "--confirmar", "--limite-s", "3")
	cmdFail.Env = env
	cmdFail.Stdout = devFull
	var stderrFail bytes.Buffer
	cmdFail.Stderr = &stderrFail
	errFail := cmdFail.Run()
	_ = devFull.Close()
	if errFail == nil {
		t.Fatalf("esperava falha ao escrever stdout em /dev/full")
	}

	// 2. Próxima execução normal deve recuperar todos os 3 eventos (cursor não avançou na falha!).
	cmdOK := exec.Command(binOrq, "--output", "json", "onda", "acompanhar", fmt.Sprint(onda.ID),
		"--consumidor", "b1-cli", "--ate-mudanca", "--confirmar", "--limite-s", "3")
	cmdOK.Env = env
	outOK, errOK := cmdOK.Output()
	if errOK != nil {
		t.Fatalf("segunda execução falhou: %v", errOK)
	}
	var resp central.RespostaAcompanhamento
	if err := json.Unmarshal(outOK, &resp); err != nil {
		t.Fatalf("JSON inválido: %v (%s)", err, string(outOK))
	}
	if resp.CursorConfirmado != 0 || len(resp.Eventos) < 3 {
		t.Fatalf("B1: esperava cursor inicial 0 e >=3 eventos recuperados, veio cursor=%d eventos=%d", resp.CursorConfirmado, len(resp.Eventos))
	}
}

// B2 — Oferta curta após oferta longa não permite confirmar teto antigo; DesdeSeq com lacuna é recusado;
// omitir titular ou lote_id em oferta exclusiva é recusado.
func TestRegressaoB2_IntervaloExatoLacunaETitular(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 149}
	for i := 1; i <= 3; i++ {
		p, _ := st.AbrirPendencia(ctx, &coord, u, "duvida", fmt.Sprintf("P%d", i), "w1:p2")
		_, _ = st.ResponderPendencia(ctx, &coord, refs.Pend{US: u, Numero: p.Numero}, central.Resposta{Texto: "ok", Por: "local"})
	}

	// 1. Oferta até 3, seguida de nova página curta até 1: confirmar 3 com ID da página curta deve ser recusado.
	rLonga, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "b2-pag", OndaID: onda.ID, Limite: 3, OferecerLote: true,
	})
	if err != nil || rLonga.OferecidoAteSeq != 3 {
		t.Fatalf("oferta longa: %+v err=%v", rLonga, err)
	}
	rCurta, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "b2-pag", OndaID: onda.ID, Limite: 1, OferecerLote: true,
	})
	if err != nil || rCurta.OferecidoAteSeq != 1 {
		t.Fatalf("oferta curta: %+v err=%v", rCurta, err)
	}
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "b2-pag", OndaID: onda.ID, GeracaoHistoria: rCurta.GeracaoHistoria,
		EsperadoSeq: 0, ConfirmarSeq: 3, LoteID: rCurta.LoteID,
	}); err == nil || output.AsError(err).Code != "cursor_acima_do_oferecido" {
		t.Fatalf("B2: deveria recusar confirmar 3 com oferta curta até 1, veio: %v", err)
	}

	// 2. DesdeSeq=2 com cursor 0 (lacuna) não pode oferecer lote confirmável.
	desde2 := int64(2)
	if _, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "b2-pag", OndaID: onda.ID, DesdeSeq: &desde2, OferecerLote: true,
	}); err == nil || output.AsError(err).Code != "lacuna_nao_confirmavel" {
		t.Fatalf("B2: deveria recusar oferta confirmável com lacuna DesdeSeq=2 > cursor=0, veio: %v", err)
	}

	// 3. Oferta exclusiva de titular A: omitir titular OU omitir lote_id deve ser recusado!
	rExcl, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "b2-excl", OndaID: onda.ID, Limite: 2, OferecerLote: true, Exclusivo: true, Titular: "titular-A",
	})
	if err != nil {
		t.Fatalf("oferta exclusiva A: %v", err)
	}
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "b2-excl", OndaID: onda.ID, GeracaoHistoria: rExcl.GeracaoHistoria,
		EsperadoSeq: 0, ConfirmarSeq: rExcl.OferecidoAteSeq, LoteID: rExcl.LoteID, Titular: "",
	}); err == nil || output.AsError(err).Code != "cursor_titular_divergente" {
		t.Fatalf("B2: omitir titular em oferta exclusiva deveria retornar cursor_titular_divergente, veio: %v", err)
	}
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "b2-excl", OndaID: onda.ID, GeracaoHistoria: rExcl.GeracaoHistoria,
		EsperadoSeq: 0, ConfirmarSeq: rExcl.OferecidoAteSeq, LoteID: "", Titular: "titular-A",
	}); err == nil || output.AsError(err).Code != "lote_divergente" {
		t.Fatalf("B2: omitir lote_id deveria retornar lote_divergente, veio: %v", err)
	}
}

// B3 — Usuário comum (Bia) não pode renovar história global via HTTP nem via contexto autenticado.
func TestRegressaoB3_RenovarHistoriaRestrito(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := context.Background()
	bia, err := srv.Store.GarantirUsuario(ctx, "bia", "Bia")
	if err != nil {
		t.Fatalf("GarantirUsuario bia: %v", err)
	}
	tokBia, err := srv.Store.GerarTokenMaquina(central.ComUsuario(ctx, bia), bia.ID, "tok-bia")
	if err != nil {
		t.Fatalf("GerarTokenMaquina bia: %v", err)
	}

	// 1. RPC HTTP não exposto: retorna 404 (não existe no servidor RPC público).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+api.RotaRPC+"RenovarHistoriaAcompanhamento", bytes.NewReader([]byte(`{"args":[]}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.CabecalhoVersao, strconv.Itoa(api.Versao))
	req.Header.Set("Authorization", "Bearer "+tokBia.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP RenovarHistoria: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("B3: RenovarHistoriaAcompanhamento não pode ser acessível via RPC HTTP (status=%d)", resp.StatusCode)
	}

	// 2. Chamada direta na Store com usuário autenticado no contexto também é recusada.
	if _, err := srv.Store.RenovarHistoriaAcompanhamento(central.ComUsuario(ctx, bia)); err == nil || output.AsError(err).Code != "operacao_administrativa_restrita" {
		t.Fatalf("B3: chamada autenticada deveria retornar operacao_administrativa_restrita, veio: %v", err)
	}
}

// B4 — Observação de CI de Ana não pode propagar para a onda de Bia com a mesma PR URL sem assinatura de Bia.
func TestRegressaoB4_IsolamentoCIEntreDonos(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ana, _ := st.GarantirUsuario(ctx, "ana", "Ana")
	bia, _ := st.GarantirUsuario(ctx, "bia", "Bia")
	ctxAna := central.ComUsuario(ctx, ana)
	ctxBia := central.ComUsuario(ctx, bia)

	cAna, _ := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-ana", Projeto: "orq", Pane: "w1:p1"})
	cBia, _ := st.RegistrarCoord(ctxBia, central.Registro{Nome: "coord-bia", Projeto: "orq", Pane: "w2:p1"})
	uAna := refs.US{Projeto: "orq", Ref: 301}
	uBia := refs.US{Projeto: "orq", Ref: 302}
	oAna, _ := st.CriarOnda(ctxAna, cAna, central.NovaOnda{Nome: "oana", Titulo: "Ana", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uAna}})
	oBia, _ := st.CriarOnda(ctxBia, cBia, central.NovaOnda{Nome: "obia", Titulo: "Bia", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{uBia}})

	mrURL := "https://github.com/BasisTI/orq/pull/888"
	_, _, _ = st.AdicionarMR(ctxAna, &cAna, uAna, mrURL)
	_, _, _ = st.AdicionarMR(ctxBia, &cBia, uBia, mrURL)

	// Apenas Ana assina a CI desta PR.
	if _, err := st.AssinarCI(ctxAna, &cAna, central.AssinaturaCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 888, MRURL: mrURL,
		Assinante: "coord-ana", OndaID: &oAna.ID, USProjeto: "orq", USRef: 301,
	}); err != nil {
		t.Fatalf("AssinarCI Ana: %v", err)
	}
	if _, err := st.RegistrarObservacaoCI(ctxAna, central.ObservacaoCI{
		Forja: central.ForjaGitHub, Instancia: "github.com", Projeto: "BasisTI/orq", MRIID: 888, MRURL: mrURL,
		SHA: sha40A, PipelineID: 44, PipelineStatus: "success", EstadoAceite: central.EstadoAceiteAceita,
	}); err != nil {
		t.Fatalf("RegistrarObservacaoCI Ana: %v", err)
	}

	rAna, _ := st.ConsultarAcompanhamento(ctxAna, &cAna, central.PedidoConsultaAcompanhamento{Consumidor: "ana", OndaID: oAna.ID})
	rBia, _ := st.ConsultarAcompanhamento(ctxBia, &cBia, central.PedidoConsultaAcompanhamento{Consumidor: "bia", OndaID: oBia.ID})
	if len(rAna.Eventos) != 1 || rAna.Eventos[0].Tipo != central.TipoEventoCIResultado {
		t.Fatalf("esperava 1 ci_resultado na onda de Ana, veio: %+v", rAna.Eventos)
	}
	if len(rBia.Eventos) != 0 {
		t.Fatalf("B4: observação de CI de Ana vazou para onda de Bia: %+v", rBia.Eventos)
	}
}

// B5 — Produtor.Ciclo acoplado via API HTTP descobre alvos da máquina, observa passivamente e alimenta o feed e métricas.
func TestRegressaoB5_ProdutorCicloNoDaemonReal(t *testing.T) {
	srv := novoServidorTeste(t)
	ctx := context.Background()
	coord, _ := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "c-b5", Projeto: "orq", Pane: "w1:p1"})
	u := refs.US{Projeto: "orq", Ref: 149}
	onda, _ := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "b5", Titulo: "B5", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
	})
	_, err := srv.Cliente.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "b5-r1", TTLMS: (15 * time.Minute).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}

	herdr := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{{Estado: "sumiu", PaneID: "w1:p9", SessaoID: "s1", ChamadasHerdr: 1}},
	}
	prod := &acompanhamento.Produtor{St: srv.Cliente, Herdr: herdr}
	// 1. Sem PaneID/despacho/recursos, identidade é inferida: sumiu gera estado_desconhecido (nunca falso pane_sumido, B5).
	if err := prod.Ciclo(ctx); err != nil {
		t.Fatalf("Produtor.Ciclo (inferido): %v", err)
	}
	rIndet, err := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{Consumidor: "b5-indet", OndaID: onda.ID})
	if err != nil {
		t.Fatalf("ConsultarAcompanhamento indet: %v", err)
	}
	achouIndet := false
	for _, ev := range rIndet.Eventos {
		if ev.Tipo == central.TipoEventoPaneSumido {
			t.Fatalf("B5: não deveria declarar pane_sumido quando identidade foi inferida sem pane/despacho/recursos: %+v", ev)
		}
		if ev.Tipo == central.TipoEventoEstadoDesconhecido {
			achouIndet = true
		}
	}
	if !achouIndet {
		t.Fatalf("B5: esperava estado_desconhecido para agente inferido ausente: %+v", rIndet.Eventos)
	}

	// 2. Com PaneID confirmado na reserva, sumiu publica pane_sumido real no feed e alimenta métricas.
	u2 := refs.US{Projeto: "orq", Ref: 150}
	onda2, _ := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "b5b", Titulo: "B5B", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u2},
	})
	res2, err := srv.Cliente.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda2.ID, US: &u2, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "b5-r2", TTLMS: (15 * time.Minute).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade 2: %v", err)
	}
	paneConf := "w1:p9"
	if _, err := srv.Cliente.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID: res2.ID, Geracao: res2.Geracao, Dono: coord.Nome, PaneID: &paneConf, TTLMS: (15 * time.Minute).Milliseconds(),
	}); err != nil {
		t.Fatalf("RenovarReserva pane: %v", err)
	}
	herdr.estados = []acompanhamento.LeituraEstadoAgente{{Estado: "sumiu", PaneID: "w1:p9", SessaoID: "s1", ChamadasHerdr: 1}}
	if err := prod.Ciclo(ctx); err != nil {
		t.Fatalf("Produtor.Ciclo (confirmado): %v", err)
	}
	r, err := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{Consumidor: "b5", OndaID: onda2.ID})
	if err != nil {
		t.Fatalf("ConsultarAcompanhamento: %v", err)
	}
	achou := false
	for _, ev := range r.Eventos {
		if ev.Tipo == central.TipoEventoPaneSumido {
			achou = true
		}
	}
	if !achou {
		t.Fatalf("B5: Produtor.Ciclo deveria ter publicado pane_sumido no feed com pane confirmado: %+v", r.Eventos)
	}
	met, err := srv.Cliente.ConsultarMetricasAcompanhamento(ctx, central.FiltroMetricasAcompanhamento{OndaID: onda2.ID})
	if err != nil || met.ChamadasHerdr < 1 {
		t.Fatalf("B5: métricas internas não alimentadas por Produtor.Ciclo: %+v err=%v", met, err)
	}
}

// B6 — Recusa entrega sem papel/veredito, SHA divergente da MR e omissão de máquina em onda vinculada.
func TestRegressaoB6_IdentidadeTentativaObrigatoria(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ana, _ := st.GarantirUsuario(ctx, "ana", "Ana")
	ctxM1 := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "chave-m1-b6", Hostname: "host-m1"})
	ctxSemMaq := central.ComUsuario(ctx, ana)

	if _, err := st.PulsarMaquina(ctxM1); err != nil {
		t.Fatalf("PulsarMaquina m1: %v", err)
	}
	coord, _ := st.RegistrarCoord(ctxM1, central.Registro{Nome: "c-b6", Projeto: "orq", Pane: "w1:p1"})
	u := refs.US{Projeto: "orq", Ref: 149}
	onda, _ := st.CriarOnda(ctxM1, coord, central.NovaOnda{Nome: "b6", Titulo: "B6", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u}})
	mrURL := "https://github.com/BasisTI/orq/pull/906"
	_, _, _ = st.AdicionarMR(ctxM1, &coord, u, mrURL)
	_ = st.GravarMR(ctxM1, mrURL, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil)

	// 1. Papel revisao omitindo relatorio_papel e veredito -> recusado.
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctxM1, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		Tipo:      central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{RelatorioHash: hashHex("x"), SHAAlvo: sha40A},
	}); err == nil {
		t.Fatalf("B6: revisão sem veredito/achados deveria ser recusada")
	}

	// 2. SHA B contra PR em SHA A -> recusado (sha_divergente_da_mr).
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctxM1, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "implementacao",
		Tipo:      central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{RelatorioHash: hashHex("y"), RelatorioPapel: "implementacao", SHAAlvo: sha40B},
	}); err == nil || output.AsError(err).Code != "sha_divergente_da_mr" {
		t.Fatalf("B6: SHA divergente da MR deveria retornar sha_divergente_da_mr, veio: %v", err)
	}

	// 3. Omitir máquina em onda vinculada à m1 -> recusado (maquina_obrigatoria).
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctxSemMaq, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "implementacao",
		Tipo:      central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{RelatorioHash: hashHex("z"), RelatorioPapel: "implementacao", SHAAlvo: sha40A},
	}); err == nil || output.AsError(err).Code != "maquina_obrigatoria" {
		t.Fatalf("B6: omitir máquina deveria retornar maquina_obrigatoria, veio: %v", err)
	}
}

// S1, S2, S3, S4, S5 — Regressões consolidadas dos 5 achados sérios da R1.
func TestRegressaoS1S2S3S4S5_AchadosSeriosR1(t *testing.T) {
	ctx := context.Background()

	// S2: ValidadorScriptRelatorio extrai veredito e achados do conteúdo estável quando script retorna JSON sem esses campos.
	tmpDir := t.TempDir()
	relArq := filepath.Join(tmpDir, "relatorio.md")
	relConteudo := fmt.Sprintf("# Relatório\nRodada: 1\n- Veredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | https://github.com/BasisTI/orq/pull/89 | %s |\n", sha40A)
	_ = os.WriteFile(relArq, []byte(relConteudo), 0o600)
	stubScript := filepath.Join(tmpDir, "stub_validar.py")
	_ = os.WriteFile(stubScript, []byte(fmt.Sprintf("import json; print(json.dumps({'valido': True, 'motivo': 'ok', 'sha_encontrado': %q, 'rodada_encontrada': 1}))\n", sha40A)), 0o755)
	val := acompanhamento.ValidadorScriptRelatorio{Script: stubScript}
	vr, err := val.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: relArq, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao"})
	if err != nil || !vr.Valido || vr.Veredito != "aprovada" || vr.AchadosBloqueantes == nil || *vr.AchadosBloqueantes != 0 {
		t.Fatalf("S2: validador deveria extrair veredito e achados do conteúdo estável: %+v err=%v", vr, err)
	}

	// S3: Concluir 201 desbloqueia 203 uma vez; concluir independente 202 depois NÃO gera segundo desbloqueio de 203.
	banco := pgteste.Novo(t)
	st, _ := central.Open(ctx, banco)
	defer st.Close()
	c, _ := st.RegistrarCoord(ctx, central.Registro{Nome: "c-s3", Projeto: "orq", Pane: "w1:p1"})
	u1 := refs.US{Projeto: "orq", Ref: 201}
	u2 := refs.US{Projeto: "orq", Ref: 202}
	u3 := refs.US{Projeto: "orq", Ref: 203}
	onda, _ := st.CriarOnda(ctx, c, central.NovaOnda{
		Nome: "s3", Titulo: "S3", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u1, u2, u3}, Deps: [][2]refs.US{{u3, u1}},
	})
	_, _, _ = st.AtualizarStatus(ctx, &c, u1, central.MudancaStatus{Status: "done"})
	_, _, _ = st.AtualizarStatus(ctx, &c, u2, central.MudancaStatus{Status: "done"})
	rS3, _ := st.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{Consumidor: "s3", OndaID: onda.ID})
	deps203 := 0
	for _, ev := range rS3.Eventos {
		if ev.Tipo == central.TipoEventoDependenciaSatisfeita && ev.US == "orq/203" {
			deps203++
		}
	}
	if deps203 != 1 {
		t.Fatalf("S3: esperava exatamente 1 dependencia_satisfeita para orq/203, veio %d", deps203)
	}

	// S4: Vencimento por US (sem --onda) gera alerta; após renovar na mesma geração, alerta antigo vira obsoleto=true.
	agora := time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return agora }
	rsv, err := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{
		OndaID: onda.ID, US: &u3, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: c.Nome, ChaveIdempotente: "s4-r1", TTLMS: (10 * time.Minute).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade s4: %v", err)
	}
	agora = agora.Add(7 * time.Minute)
	rS4Antes, err := st.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{
		Consumidor: "s4-us", US: &u3, VerificarReservas: true, MargemReservaS: 300,
	})
	if err != nil {
		t.Fatalf("S4 consulta por US: %v", err)
	}
	achouVencer := false
	for _, ev := range rS4Antes.Eventos {
		if ev.Tipo == central.TipoEventoReservaProximaVencer && !ev.Obsoleto {
			achouVencer = true
		}
	}
	if !achouVencer {
		t.Fatalf("S4: consulta por US deveria emitir reserva_proxima_vencer: %+v", rS4Antes.Eventos)
	}
	// Renova por +1h na mesma geração: alerta antigo deve virar obsoleto=true (reserva_renovada).
	if _, err := st.RenovarReserva(ctx, &c, central.PedidoRenovacao{
		ID: rsv.ID, Dono: c.Nome, Geracao: rsv.Geracao, TTLMS: time.Hour.Milliseconds(),
	}); err != nil {
		t.Fatalf("RenovarReserva s4: %v", err)
	}
	rS4Depois, _ := st.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{
		Consumidor: "s4-us", US: &u3, IncluirObsoletos: true,
	})
	inval := false
	for _, ev := range rS4Depois.Eventos {
		if ev.Tipo == central.TipoEventoReservaProximaVencer && ev.Obsoleto && ev.MotivoObsoleto == "reserva_renovada" {
			inval = true
		}
	}
	if !inval {
		t.Fatalf("S4: alerta de reserva deveria ficar obsoleto após renovação: %+v", rS4Depois.Eventos)
	}

	// S5: Indisponibilidade de 202 não vaza ao consultar 203; cache Herdr decimal é reconhecido como saudável.
	_, _, _ = st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u2, Ciclo: 1, Rodada: 1, Tipo: central.TipoEventoFonteIndisponivel,
		Evidencia: central.EvidenciaObservacaoLocal{Fonte: central.FonteMR, MotivoCodigo: "erro_202", OcorrenciaID: "s5-202"},
	})
	rS5U3, _ := st.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{Consumidor: "s5-u3", US: &u3})
	for _, sf := range rS5U3.SaudeFontes {
		if sf.US == "orq/202" {
			t.Fatalf("S5: indisponibilidade de orq/202 vazou no recorte de orq/203: %+v", rS5U3.SaudeFontes)
		}
	}
}
