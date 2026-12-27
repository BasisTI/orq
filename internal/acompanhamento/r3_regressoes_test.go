package acompanhamento_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// ============================================================================
// Regressões permanentes R3 (B8, B2, B6, B5, S1, S2)
// ============================================================================

// B8 — Segundo servidor de controle descartável autenticado não sofre nenhuma escrita
// quando o fluxo T14 executa em ambiente mínimo explícito.
func TestRegressaoR3_B8_SegundoServidorControleInvariante(t *testing.T) {
	ctx := context.Background()
	srvControle := novoServidorTeste(t)
	// Aponta o ambiente do processo pai para o servidor de controle para provar que
	// nenhum subprocesso construído com envIsoladoMinimo herda esse ambiente.
	t.Setenv("ORQ_SERVIDOR_URL", srvControle.URL)
	t.Setenv("ORQ_TOKEN_MAQUINA", srvControle.Token)
	t.Setenv("ORQ_STATE_DIR", t.TempDir())

	binDir := t.TempDir()
	binOrq := filepath.Join(binDir, "orq")
	if out, err := exec.Command("go", "build", "-o", binOrq, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v (%s)", err, string(out))
	}

	// Cria um segundo servidor alvo isolado e executa CLI contra ele usando envIsoladoMinimo.
	_, _, envAlvo, _, _, _ := montarAmbienteCLI(t, binOrq)
	cmd := exec.Command(binOrq, "coord", "registrar", "coord-isolado-b8", "--projeto", "orq", "--pane", "w1:p5", "--modelo", "gemini-4-neon-medium")
	cmd.Env = envAlvo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("coord registrar no alvo isolado: %v (%s)", err, string(out))
	}

	// Confere invariância total do servidor de controle.
	coordsControle, err := srvControle.Cliente.ListarCoords(ctx)
	if err != nil {
		t.Fatalf("ListarCoords controle: %v", err)
	}
	if len(coordsControle) != 0 {
		t.Fatalf("B8 violado: servidor de controle recebeu mutação indevida: %+v", coordsControle)
	}
}

// B2 — Oferta comum (sem Exclusivo e sem Titular) NÃO substitui lote exclusivo ativo,
// não esvazia o titular nem permite confirmação indevida durante a vigência de A.
func TestRegressaoR3_B2_OfertaComumNaoSubstituiTitularExclusivo(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 149}
	for i := 1; i <= 3; i++ {
		p, _ := st.AbrirPendencia(ctx, &coord, u, "duvida", fmt.Sprintf("P%d", i), "w1:p2")
		_, _ = st.ResponderPendencia(ctx, &coord, refs.Pend{US: u, Numero: p.Numero}, central.Resposta{Texto: "ok", Por: "local"})
	}

	// A adquire titularidade exclusiva sobre os 3 eventos.
	rA, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "lease-r3", OndaID: onda.ID, OferecerLote: true, Exclusivo: true, Titular: "A",
	})
	if err != nil || rA.OferecidoAteSeq != 3 || rA.LoteID == "" {
		t.Fatalf("oferta exclusiva A: %+v err=%v", rA, err)
	}

	// Oferta comum concorrente (OferecerLote=true, Exclusivo=false, Titular="") DEVE ser recusada com cursor_em_uso.
	if _, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "lease-r3", OndaID: onda.ID, OferecerLote: true,
	}); err == nil || output.AsError(err).Code != "cursor_em_uso" {
		t.Fatalf("B2: oferta comum durante lease de A deveria retornar cursor_em_uso, veio: %v", err)
	}

	// Leitura somente-leitura pura continua permitida sem mutar o cursor.
	rPure, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "lease-r3", OndaID: onda.ID, SomenteLeituraPura: true,
	})
	if err != nil || rPure.CursorConfirmado != 0 || len(rPure.Eventos) != 3 {
		t.Fatalf("leitura pura: %+v err=%v", rPure, err)
	}

	// Confirmação sem titular ou com outro titular continua recusada.
	if _, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "lease-r3", OndaID: onda.ID, GeracaoHistoria: rA.GeracaoHistoria,
		EsperadoSeq: 0, ConfirmarSeq: 3, LoteID: rA.LoteID,
	}); err == nil || output.AsError(err).Code != "cursor_titular_divergente" {
		t.Fatalf("B2: confirmação sem titular deveria ser recusada, veio: %v", err)
	}

	// Próprio titular A consegue reler e confirmar normalmente.
	rA2, err := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{
		Consumidor: "lease-r3", OndaID: onda.ID, OferecerLote: true, Titular: "A",
	})
	if err != nil {
		t.Fatalf("releitura do titular A falhou: %v", err)
	}
	resAck, err := st.ConfirmarCursorAcompanhamento(ctx, central.PedidoConfirmacaoCursor{
		Consumidor: "lease-r3", OndaID: onda.ID, GeracaoHistoria: rA2.GeracaoHistoria,
		EsperadoSeq: 0, ConfirmarSeq: 3, LoteID: rA2.LoteID, Titular: "A",
	})
	if err != nil || resAck.UltimoSeq != 3 {
		t.Fatalf("confirmação do titular A falhou: %+v err=%v", resAck, err)
	}
}

// B6 — Relatório de revisão de PR alheia com mesmo SHA, sem tentativa vinculada, ou sem geração/sessão
// nunca pode ser aceito como recomendação de transição.
func TestRegressaoR3_B6_PRAlheiaESemTentativaRecusados(t *testing.T) {
	st, coord, onda := novaStoreComOnda(t, "orq/201")
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 201}
	prCanon := "https://github.com/BasisTI/orq/pull/801"
	_, _, _ = st.AdicionarMR(ctx, &coord, u, prCanon)
	_ = st.GravarMR(ctx, prCanon, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil)
	z := 0

	// 1. Revisão aprovada sem reserva nem despacho -> recusada (tentativa_obrigatoria).
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("sem-tent"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prCanon,
		},
	}); err == nil || output.AsError(err).Code != "tentativa_obrigatoria" {
		t.Fatalf("B6: revisão sem tentativa deveria retornar tentativa_obrigatoria, veio: %v", err)
	}

	// 2. Com reserva de revisão, mas PR alheia (pull/999) com mesmo SHA -> recusada (pr_divergente_da_mr).
	resRev, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "b6-rev-1", TTLMS: (15 * time.Minute).Milliseconds(),
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: resRev.ID, ReservaGeracao: resRev.Geracao,
		Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("pr-999"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: "https://github.com/BasisTI/orq/pull/999",
		},
	}); err == nil || output.AsError(err).Code != "pr_divergente_da_mr" {
		t.Fatalf("B6: PR alheia com mesmo SHA deveria retornar pr_divergente_da_mr, veio: %v", err)
	}

	// 3. Com reserva sem informar geração -> recusada (geracao_reserva_obrigatoria).
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: resRev.ID, ReservaGeracao: 0,
		Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("sem-ger"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prCanon,
		},
	}); err == nil || output.AsError(err).Code != "geracao_reserva_obrigatoria" {
		t.Fatalf("B6: revisão com reserva sem geração deveria retornar geracao_reserva_obrigatoria, veio: %v", err)
	}

	// 4. Entrega válida com reserva, geração, papel, PR canônica e SHA -> aceita e recomenda executar_transicao.
	ev, novo, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: resRev.ID, ReservaGeracao: resRev.Geracao,
		Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("rev-valida"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: prCanon,
		},
	})
	if err != nil || !novo || ev.AcaoPossivel != central.AcaoExecutarTransicao {
		t.Fatalf("B6: entrega válida deveria recomendar executar_transicao: novo=%v acao=%q err=%v", novo, ev.AcaoPossivel, err)
	}
}

// B5 — Binário real `orq daemon` em primeiro plano resolve `tg-149_executor` (nunca `tg-149_implementacao`)
// e também resolve nome personalizado via recursos.json sem gerar falso pane_sumido.
func TestRegressaoR3_B5_DaemonRealExecutorERecursosPersonalizados(t *testing.T) {
	ctx := context.Background()
	srv := novoServidorTeste(t)
	coord, err := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "qa-b5", Projeto: "orq", Pane: "w1:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 149}
	u2 := refs.US{Projeto: "orq", Ref: 150}
	onda, err := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "b5real", Titulo: "B5 Real", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u1, u2},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	if _, err := srv.Cliente.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u1, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "b5-real-1", TTLMS: (15 * time.Minute).Milliseconds(),
	}); err != nil {
		t.Fatalf("ReservarCapacidade u1: %v", err)
	}
	if _, err := srv.Cliente.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u2, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "b5-real-2", TTLMS: (15 * time.Minute).Milliseconds(),
	}); err != nil {
		t.Fatalf("ReservarCapacidade u2: %v", err)
	}

	// Para u2, grava recursos.json com nome personalizado de agente revisor.
	trabDir := t.TempDir()
	rz := limpeza.Raizes{Trabalho: trabDir, Tmp: t.TempDir()}
	recPath := rz.Arquivo(u2)
	_ = os.MkdirAll(filepath.Dir(recPath), 0o755)
	recJSON, _ := json.Marshal(limpeza.Recursos{
		Versao: limpeza.VersaoRecursos, Projeto: u2.Projeto, Ref: u2.Ref,
		Panes: []string{"revisor-custom-150"}, Trabalho: rz.PastaTrabalho(u2), Tmp: rz.PastaTmp(u2),
	})
	if err := os.WriteFile(recPath, recJSON, 0o600); err != nil {
		t.Fatalf("gravar recursos.json: %v", err)
	}

	binDir := t.TempDir()
	binOrq := filepath.Join(binDir, "orq")
	if out, err := exec.Command("go", "build", "-o", binOrq, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v (%s)", err, string(out))
	}

	dir := t.TempDir()
	callsLog := filepath.Join(dir, "calls.log")
	script := filepath.Join(dir, "workers.sh")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
echo "$1 $2" >> "`+callsLog+`"
if [ "$2" = "tg-149_executor" ] || [ "$2" = "revisor-custom-150" ]; then
  echo '{"estado":"working","sessao":"s1","pane":"w1:p9"}'
  exit 0
fi
echo '{"estado":"sumiu","sinal":"sumiu"}'
exit 13
`), 0o700); err != nil {
		t.Fatalf("gravar workers.sh: %v", err)
	}

	env := append(envIsoladoMinimo(srv.URL, srv.Token, dir, trabDir, t.TempDir(), dir),
		"ORQ_HERDR_WORKERS_SCRIPT="+script,
	)
	cmdDaemon := exec.Command(binOrq, "daemon", "--tick", "200ms", "--intervalo-remoto", "1s")
	cmdDaemon.Env = env
	if err := cmdDaemon.Start(); err != nil {
		t.Fatalf("iniciar daemon: %v", err)
	}
	t.Cleanup(func() {
		_ = cmdDaemon.Process.Signal(os.Interrupt)
		_ = cmdDaemon.Wait()
	})

	var observed string
	for prazo := time.Now().Add(8 * time.Second); time.Now().Before(prazo); {
		if b, _ := os.ReadFile(callsLog); strings.Contains(string(b), "tg-149_executor") && strings.Contains(string(b), "revisor-custom-150") {
			observed = string(b)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(observed, "tg-149_executor") || !strings.Contains(observed, "revisor-custom-150") {
		t.Fatalf("B5: daemon não consultou os agentes esperados (log=%q)", observed)
	}
	if strings.Contains(observed, "tg-149_implementacao") || strings.Contains(observed, "tg-150_revisao") {
		t.Fatalf("B5: daemon derivou nome literal do papel: %q", observed)
	}

	r, err := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID, Consumidor: "b5-check"})
	if err != nil {
		t.Fatalf("ConsultarAcompanhamento: %v", err)
	}
	if len(r.Eventos) != 0 {
		t.Fatalf("B5: workers ativos não deveriam gerar pane_sumido/eventos falsos: %+v", r.Eventos)
	}
}

// S1 — Contrato real do Herdr (`--pane` e `result.process_info.foreground_processes`),
// árvore `agy -> go -> compile` detectada como `com_filhos`, entrega tardia preservada,
// e falha da consulta complementar preservando `estado_desconhecido` (nunca `worker_parado`).
func TestRegressaoR3_S1_HerdrProcessInfoFlagPaneEFalhaDesconhecida(t *testing.T) {
	ctx := context.Background()
	scriptWorkers := "/home/cedric/Projetos/Perso/Obsidian/assistente-ia/Assistente/.agents/skills/orquestrador/scripts/herdr-workers.sh"
	if _, err := os.Stat(scriptWorkers); err != nil {
		t.Skip("herdr-workers.sh não encontrado neste ambiente")
	}

	// Caso 1: simulador exige `--pane` e devolve `result.process_info.foreground_processes` com `agy -> go -> compile`.
	dOK := t.TempDir()
	_ = os.WriteFile(filepath.Join(dOK, "herdr"), []byte(`#!/bin/sh
case "$1 $2" in
"agent get") echo '{"result":{"agent":{"agent_status":"done","pane_id":"w1:p9","session_id":"s1"}}}';;
"pane process-info") if [ "$3" != "--pane" ]; then exit 2; fi; echo '{"result":{"process_info":{"foreground_processes":[{"pid":100}]}}}';;
*) exit 1;;
esac`), 0o700)
	_ = os.WriteFile(filepath.Join(dOK, "ps"), []byte("#!/bin/sh\nprintf '100 1 agy\\n101 100 go\\n102 101 compile\\n'\n"), 0o700)
	t.Setenv("PATH", dOK+":/usr/bin:/bin")

	hOK := acompanhamento.AdaptadorHerdrScript{Script: scriptWorkers, HerdrBin: filepath.Join(dOK, "herdr")}
	filOK, err := hOK.Filhos(ctx, "ag")
	if err != nil || filOK.Status != "com_filhos" || !filOK.IncluiNaoShel || filOK.QtdFilhos < 2 {
		t.Fatalf("S1: esperava com_filhos com não-shell, veio %+v err=%v", filOK, err)
	}

	// Produtor com árvore ativa: não emite worker_parado; relatório posterior preserva entrega_tardia=true.
	st, coord, onda := novaStoreComOnda(t, "orq/149")
	u := refs.US{Projeto: "orq", Ref: 149}
	now := time.Now().UTC()
	val := &fakeValidadorRel{}
	p := acompanhamento.Produtor{St: st, Herdr: hOK, Validador: val, Config: acompanhamento.ConfigProdutor{ParadoS: time.Second}, Now: func() time.Time { return now }}
	alvos := []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "implementacao",
		Agente: "ag", PaneEsperado: "w1:p9", SessaoEsperada: "s1", RelatorioPath: "qa", SHAEsperado: sha40A,
	}}
	for i := 0; i < 3; i++ {
		if i == 2 {
			val.res = acompanhamento.ResultadoValidacaoRelatorio{Existe: true, Valido: true, SHA256: hashHex("tardia-s1"), SHAEncontrado: sha40A, RodadaEncontrada: 1}
		}
		if _, err := p.ObservarAlvos(ctx, onda.ID, alvos); err != nil {
			t.Fatalf("ObservarAlvos %d: %v", i, err)
		}
		now = now.Add(3 * time.Second)
	}
	rOK, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	achouTardia := false
	for _, ev := range rOK.Eventos {
		if ev.Tipo == central.TipoEventoWorkerParado {
			t.Fatalf("S1: processo ativo não pode gerar worker_parado: %+v", ev)
		}
		if ev.Tipo == central.TipoEventoRelatorioEntregue && ev.Evidencia["entrega_tardia"] == true {
			achouTardia = true
		}
	}
	if !achouTardia {
		t.Fatalf("S1: entrega tardia após background ativo não preservou entrega_tardia=true: %+v", rOK.Eventos)
	}

	// Caso 2: falha na consulta complementar `herdr pane process-info` -> preserva estado_desconhecido (NUNCA worker_parado).
	dFail := t.TempDir()
	_ = os.WriteFile(filepath.Join(dFail, "herdr-fail"), []byte(`#!/bin/sh
case "$1 $2" in
"pane process-info") exit 2;;
*) exit 1;;
esac`), 0o700)
	hFail := acompanhamento.AdaptadorHerdrScript{Script: scriptWorkers, HerdrBin: filepath.Join(dFail, "herdr-fail")}
	filFail, errFail := hFail.Filhos(ctx, "ag")
	if errFail == nil || filFail.Status != "erro" {
		t.Fatalf("S1: falha na consulta complementar deveria retornar erro, veio %+v err=%v", filFail, errFail)
	}
	st2, coord2, onda2 := novaStoreComOnda(t, "orq/149")
	p2 := acompanhamento.Produtor{St: st2, Herdr: hFail, Config: acompanhamento.ConfigProdutor{ParadoS: time.Second}, Now: func() time.Time { return now }}
	for range 2 {
		_, _ = p2.ObservarAlvos(ctx, onda2.ID, []acompanhamento.AlvoObservacaoWorker{{
			OndaID: onda2.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "implementacao", Agente: "ag", PaneEsperado: "w1:p9", SessaoEsperada: "s1",
		}})
		now = now.Add(2 * time.Second)
	}
	rFail, _ := st2.ConsultarAcompanhamento(ctx, &coord2, central.PedidoConsultaAcompanhamento{OndaID: onda2.ID})
	achouDesc := false
	for _, ev := range rFail.Eventos {
		if ev.Tipo == central.TipoEventoWorkerParado {
			t.Fatalf("S1: erro na consulta complementar nunca pode gerar worker_parado: %+v", ev)
		}
		if ev.Tipo == central.TipoEventoEstadoDesconhecido {
			achouDesc = true
		}
	}
	if !achouDesc {
		t.Fatalf("S1: erro na consulta complementar deveria emitir estado_desconhecido: %+v", rFail.Eventos)
	}
}

// S2 — Extração do veredito completo a partir da captura imutável validada:
// aceita texto simples, Markdown e "com achados" por inteiro; rejeita valores fora do contrato ou truncados.
func TestRegressaoR3_S2_VereditoCompletoMarkdownEImutavel(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	stubScript := filepath.Join(tmpDir, "stub_validar.py")
	_ = os.WriteFile(stubScript, []byte(fmt.Sprintf("import json; print(json.dumps({'valido': True, 'motivo': 'ok', 'sha_encontrado': %q, 'rodada_encontrada': 1}))\n", sha40A)), 0o755)
	val := acompanhamento.ValidadorScriptRelatorio{Script: stubScript}

	casos := []struct {
		linha    string
		valido   bool
		veredito string
	}{
		{"Veredito: aprovada", true, "aprovada"},
		{"Veredito: com achados", true, "devolvida"},
		{"- **Veredito:** aprovada", true, "aprovada"},
		{"- **Veredito**: com achados", true, "devolvida"},
		{"Resultado: em andamento", false, ""},
		{"", false, ""},
	}
	for i, c := range casos {
		arq := filepath.Join(tmpDir, fmt.Sprintf("rel-%d.md", i))
		conteudo := fmt.Sprintf("# Relatório\nRodada: 1\n%s\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | https://github.com/BasisTI/orq/pull/89 | %s |\n", c.linha, sha40A)
		_ = os.WriteFile(arq, []byte(conteudo), 0o600)
		vr, err := val.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{
			Arquivo: arq, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao",
		})
		if err != nil {
			t.Fatalf("S2 caso %q: err=%v", c.linha, err)
		}
		if vr.Valido != c.valido || (c.valido && vr.Veredito != c.veredito) {
			t.Fatalf("S2 caso %q: esperava valido=%v veredito=%q, veio valido=%v veredito=%q motivo=%q",
				c.linha, c.valido, c.veredito, vr.Valido, vr.Veredito, vr.Motivo)
		}
	}
}
