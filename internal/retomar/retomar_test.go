package retomar

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

type fakeHerdr struct {
	estado            string
	pane              string
	sessao            string
	sessaoAusente     bool
	bgAtivo           bool
	procInfoFalha     bool
	semGarantiaSessao bool
	promptMismatch    bool
	promptDisconnect  bool
	promptTimeout     bool
	promptFalha       bool

	prompts []string
}

func (f *fakeHerdr) Estado(_ context.Context, agente string) EstadoAgente {
	st := f.estado
	if st == "" {
		st = "done"
	}
	pn := f.pane
	if pn == "" {
		pn = "w1:p31"
	}
	sid := f.sessao
	if sid == "" {
		sid = "sess-A"
	}
	if f.sessaoAusente {
		sid = ""
	}
	cod := CodEstadoDone
	switch st {
	case "working":
		cod = CodEstadoWorking
	case "idle":
		cod = CodEstadoIdle
	case "blocked":
		cod = CodEstadoBlocked
	case "done":
		cod = CodEstadoDone
	case "sumiu":
		return EstadoAgente{Sinal: "sumiu", Estado: "sumiu", Agente: agente, Codigo: CodEstadoSumiu}
	}
	return EstadoAgente{Sinal: st, Estado: st, Agente: agente, Pane: pn, Sessao: sid, Codigo: cod}
}

func (f *fakeHerdr) Filhos(_ context.Context, agente string) FilhosAgente {
	if f.procInfoFalha {
		return FilhosAgente{Sinal: "erro", Agente: agente, Codigo: CodFilhosErro}
	}
	if f.bgAtivo {
		return FilhosAgente{
			Sinal:  "com_filhos",
			Agente: agente,
			Pane:   f.pane,
			Filhos: []ProcessoFilho{{PID: 200, Nome: "bash"}},
			Codigo: CodFilhosCom,
		}
	}
	return FilhosAgente{Sinal: "sem_filhos", Agente: agente, Pane: f.pane, Codigo: CodFilhosSem}
}

func (f *fakeHerdr) SuportaSessao(_ context.Context) bool {
	return !f.semGarantiaSessao
}

func (f *fakeHerdr) Prompt(_ context.Context, alvo, _, sessao string, _ int) ResultadoPrompt {
	if f.promptMismatch {
		return ResultadoPrompt{Sinal: "recusado_sessao_divergente", Agente: alvo, Sessao: sessao, Exit: CodPromptRecusado}
	}
	f.prompts = append(f.prompts, alvo)
	if f.promptDisconnect {
		return ResultadoPrompt{Sinal: "erro", Agente: alvo, Exit: CodPromptErro}
	}
	if f.promptTimeout {
		return ResultadoPrompt{Sinal: "nao_confirmado", Agente: alvo, Estado: "done", Codigo: "timeout", Exit: CodPromptNaoConfirmado}
	}
	if f.promptFalha {
		return ResultadoPrompt{Sinal: "sumiu", Agente: alvo, Exit: CodPromptSumiu}
	}
	return ResultadoPrompt{Sinal: "entregue", Agente: alvo, Estado: "working", Exit: CodPromptEntregue}
}

type fakeCentral struct {
	api.Central
	h *fakeHerdr

	pendAberta                 bool
	relatorioNoInstante        string
	falhaRelatorioCentral      bool
	entregaIncompativelCentral bool
	falhaPreEnvio              bool
	moverPaneAposPre           bool
	trocarSessaoAposPre        bool
	relatorioNoPreEnvio        string
	reservaLiberadaNoMeio      bool
	moverPaneNoMeio            bool
	pendNoEnvio                bool
	orqDuplicada               bool
	orqImpedimento             bool
	semParIntervencao          bool
	falhaIntervencaoCentral    bool
	intervencaoVetada          bool
	statusCentralEnviadaChave  string
	statusCentralImpedidaChave string
	statusCentralEmEnvioChave  string
	recusaVersaoPreEnvio       bool
	falhaRecusaPreEnvio        bool
	falhaAtualizar             bool
	intervencoesChamadas       []central.NovaIntervencaoDespacho
	atualizacoesChamadas       []central.AtualizacaoRetomada
}

func (c *fakeCentral) ListarPendencias(_ context.Context, _ central.FiltroPendencias) ([]central.Pendencia, error) {
	if c.pendAberta {
		return []central.Pendencia{{Chave: "orq/143#P1", US: "orq/143", Estado: "aberta", Aberta: true}}, nil
	}
	return nil, nil
}

func (c *fakeCentral) SolicitarRetomada(_ context.Context, _ *central.Coordenador, _ refs.US, p central.PedidoRetomada) (central.ResultadoRetomada, error) {
	if c.relatorioNoInstante != "" {
		_ = os.WriteFile(c.relatorioNoInstante, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc48059b5d9948237395c59d04a0d2dab65871c\nEvidências: concluído no instante\n"), 0o600)
	}
	if p.RelatorioValido {
		if c.falhaRelatorioCentral {
			return central.ResultadoRetomada{}, errors.New("central_indisponivel")
		}
		if c.entregaIncompativelCentral {
			return central.ResultadoRetomada{Autorizada: false, Acao: "entrega_incompativel", Impedimento: "entrega_incompativel_com_tentativa", BloqueiaApenasUS: true}, nil
		}
		return central.ResultadoRetomada{Autorizada: false, Acao: "relatorio_ja_disponivel", BloqueiaApenasUS: true}, nil
	}
	if p.ConfirmarPreEnvio {
		if c.falhaPreEnvio {
			return central.ResultadoRetomada{}, errors.New("pre_indisponivel")
		}
		if c.moverPaneAposPre {
			c.h.pane = "w1:p99"
		}
		if c.trocarSessaoAposPre {
			c.h.sessao = "sess-B"
		}
		if c.relatorioNoPreEnvio != "" {
			_ = os.WriteFile(c.relatorioNoPreEnvio, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc4805\nEvidências: gravado durante pre-envio\n"), 0o600)
		}
		if c.reservaLiberadaNoMeio {
			return central.ResultadoRetomada{Autorizada: false, Acao: "impedimento", Impedimento: "reserva_encerrada", BloqueiaApenasUS: true}, nil
		}
		tok := "0123456789abcdef0123456789abcdef"
		return central.ResultadoRetomada{
			Autorizada:       true,
			Acao:             "confirmado_pre_envio",
			BloqueiaApenasUS: true,
			Retomada:         &central.RetomadaTentativa{Chave: p.Chave, TokenEnvio: &tok, Status: central.StatusRetomadaEmEnvio},
		}, nil
	}
	if c.moverPaneNoMeio {
		c.h.pane = "w1:p99"
	}
	if c.pendNoEnvio {
		c.pendAberta = true
	}
	if p.DryRun {
		return central.ResultadoRetomada{Autorizada: true, Acao: "dry_run", BloqueiaApenasUS: true}, nil
	}
	if c.orqDuplicada {
		return central.ResultadoRetomada{Autorizada: false, Acao: "ja_em_andamento", Duplicada: true, BloqueiaApenasUS: true}, nil
	}
	if c.orqImpedimento {
		return central.ResultadoRetomada{Autorizada: false, Acao: "impedimento", Impedimento: "limite_tentativas_atingido:2/2", BloqueiaApenasUS: true}, nil
	}
	return central.ResultadoRetomada{
		Autorizada:       true,
		Acao:             "retomar",
		BloqueiaApenasUS: true,
		Retomada:         &central.RetomadaTentativa{Chave: p.Chave, Tentativa: 1, MaxTentativas: 2, Status: central.StatusRetomadaAutorizada},
	}, nil
}

func (c *fakeCentral) RegistrarIntervencaoDespacho(_ context.Context, _ *central.Coordenador, p central.NovaIntervencaoDespacho) (central.ResultadoIntervencaoDespacho, error) {
	c.intervencoesChamadas = append(c.intervencoesChamadas, p)
	if p.SomenteExistente {
		if c.semParIntervencao {
			return central.ResultadoIntervencaoDespacho{
				DespachoID:     42,
				US:             "orq/143",
				Rodada:         6,
				PendenciaChave: "orq/143#P1",
				Estado:         "aberta",
				Vigente:        true,
				PaneID:         "w1:p31",
				SessaoAbertura: "sess-A",
			}, nil
		}
		sess := ""
		if p.SessaoObservada != nil {
			sess = *p.SessaoObservada
		}
		return central.ResultadoIntervencaoDespacho{
			DespachoID:       42,
			US:               "orq/143",
			Rodada:           6,
			PendenciaChave:   "orq/143#P1",
			Estado:           "aberta",
			JaExiste:         true,
			Vigente:          true,
			PaneID:           "w1:p31",
			SessaoObservada:  sess,
			SessaoAbertura:   "sess-A",
			SessaoAtualizada: true,
		}, nil
	}
	if c.falhaIntervencaoCentral {
		return central.ResultadoIntervencaoDespacho{}, &output.Error{Code: "despacho_nao_encontrado", Cause: "despacho inexistente", Exit: output.ExitConflict}
	}
	if c.intervencaoVetada {
		return central.ResultadoIntervencaoDespacho{
			DespachoID:      42,
			US:              "orq/143",
			Ciclo:           1,
			Rodada:          6,
			PendenciaNumero: 1,
			PendenciaChave:  "orq/143#P1",
			Estado:          "resolvida",
			JaExiste:        true,
			Vetada:          true,
			AcaoEscolhida:   "encerrar_rodada",
		}, nil
	}
	return central.ResultadoIntervencaoDespacho{
		DespachoID:      42,
		US:              "orq/143",
		Ciclo:           1,
		Rodada:          6,
		PendenciaNumero: 1,
		PendenciaChave:  "orq/143#P1",
		Estado:          "aberta",
		JaExiste:        false,
		Vetada:          false,
	}, nil
}

func (c *fakeCentral) ListarRetomadas(_ context.Context, _ *central.Coordenador, _ central.FiltroRetomadas) ([]central.RetomadaTentativa, error) {
	if c.statusCentralEnviadaChave != "" {
		return []central.RetomadaTentativa{{Chave: c.statusCentralEnviadaChave, Status: central.StatusRetomadaEnviada}}, nil
	}
	if c.statusCentralImpedidaChave != "" {
		return []central.RetomadaTentativa{{Chave: c.statusCentralImpedidaChave, Status: central.StatusRetomadaImpedida}}, nil
	}
	if c.statusCentralEmEnvioChave != "" {
		return []central.RetomadaTentativa{{Chave: c.statusCentralEmEnvioChave, Status: central.StatusRetomadaEmEnvio}}, nil
	}
	return nil, nil
}

func (c *fakeCentral) AtualizarRetomada(_ context.Context, _ *central.Coordenador, _ refs.US, u central.AtualizacaoRetomada) (central.RetomadaTentativa, error) {
	c.atualizacoesChamadas = append(c.atualizacoesChamadas, u)
	if u.EntregaAntesEnvio && c.recusaVersaoPreEnvio {
		return central.RetomadaTentativa{}, &output.Error{Code: "versao_entrega_incompativel", Cause: "v1 < v3", Exit: output.ExitConflict}
	}
	if u.RecusaPreEnvio && c.falhaRecusaPreEnvio {
		return central.RetomadaTentativa{}, errors.New("falha_rede_pre_envio")
	}
	if c.falhaAtualizar {
		return central.RetomadaTentativa{}, errors.New("atualizacao_perdida")
	}
	return central.RetomadaTentativa{Chave: u.Chave, Status: u.Status}, nil
}

func TestRetomarParidadeScript(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	sha := "0bc4805"

	novo := func() (*fakeHerdr, *fakeCentral) {
		h := &fakeHerdr{estado: "done", pane: "w1:p31", sessao: "sess-A"}
		c := &fakeCentral{h: h}
		return h, c
	}

	assertCase := func(nome string, h *fakeHerdr, c *fakeCentral, espRC int, espEstado, espAcao string, opts Opcoes) Resultado {
		t.Helper()
		res, rc := Executar(ctx, c, nil, h, opts)
		if rc != espRC || res.Estado != espEstado || res.Acao != espAcao {
			t.Fatalf("%s: rc=%d/%d estado=%q/%q acao=%q/%q resumo=%q", nome, rc, espRC, res.Estado, espEstado, res.Acao, espAcao, res.Resumo)
		}
		return res
	}

	baseOpts := func(chave string) Opcoes {
		return Opcoes{Agente: "exec1", Relatorio: rel, US: "orq/143", Rodada: 6, SHA: sha, Chave: chave}
	}

	// 1. Entrega válida
	h, c := novo()
	_ = os.WriteFile(rel, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc48059b5d9948237395c59d04a0d2dab65871c\nEvidências: ok\n"), 0o600)
	assertCase("1. entrega válida libera revisão", h, c, 0, "entrega_valida", "liberar_revisao", baseOpts("k-val"))

	// 2. SHA errado + working -> trabalhando
	h, c = novo()
	h.estado = "working"
	_ = os.WriteFile(rel, []byte("# Relatório R6\nRodada: 6\nSHA: 1111111111111111\nEvidências: antigo\n"), 0o600)
	assertCase("2. SHA errado + working", h, c, 10, "trabalhando", "aguardar", baseOpts("k-work"))

	// 3. Done + background ativo
	h, c = novo()
	h.bgAtivo = true
	assertCase("3. done + background ativo", h, c, 11, "background_ativo", "aguardar", baseOpts("k-bg"))

	// 4. Pendência humana aberta
	h, c = novo()
	c.pendAberta = true
	o4 := baseOpts("k-pend")
	o4.Onda = 435
	assertCase("4. pendência aberta", h, c, 12, "espera_decisao", "aguardar_decisao", o4)

	// 5. Relatório aparece no instante da retomada
	h, c = novo()
	_ = os.Remove(rel)
	c.relatorioNoInstante = rel
	assertCase("5. relatório no instante evita prompt", h, c, 0, "entrega_valida", "evitada_por_relatorio", baseOpts("k-inst"))
	if len(h.prompts) != 0 {
		t.Fatalf("esperava 0 prompts, houve %d", len(h.prompts))
	}

	// 6. Ocioso sem relatório -> retoma uma única vez e envia ao pane imutável (caso 25)
	h, c = novo()
	_ = os.Remove(rel)
	o6 := baseOpts("k-ret1")
	o6.FimTestes = "2026-12-14T00:25:00Z"
	assertCase("6. ocioso sem relatório retoma", h, c, 0, "ocioso_sem_relatorio", "retomado", o6)
	if len(h.prompts) != 1 || h.prompts[0] != "w1:p31" {
		t.Fatalf("esperava 1 prompt para w1:p31, veio %v", h.prompts)
	}

	// 7. Concorrência/reinício -> ja_em_andamento
	h, c = novo()
	c.orqDuplicada = true
	assertCase("7. duplicada", h, c, 13, "ocioso_sem_relatorio", "ja_em_andamento", baseOpts("k-dup"))
	if len(h.prompts) != 0 {
		t.Fatalf("duplicada não deveria enviar prompt")
	}

	// 8. Falha da sessão (sumiu) -> impedimento
	h, c = novo()
	h.promptFalha = true
	assertCase("8. falha da sessão", h, c, 14, "ocioso_sem_relatorio", "impedimento", baseOpts("k-fail"))

	// 9. S2.1 pane divergente no Herdr
	h, c = novo()
	h.pane = "w1:p99"
	o9 := baseOpts("k-pane-div")
	o9.Pane = "w1:p31"
	assertCase("9. pane divergente", h, c, 14, "ocioso_sem_relatorio", "impedimento", o9)
	if len(h.prompts) != 0 {
		t.Fatalf("pane divergente não deveria enviar prompt")
	}

	// 10. S2.2 falha de process-info
	h, c = novo()
	h.procInfoFalha = true
	o10 := baseOpts("k-proc-fail")
	o10.Pane = "w1:p31"
	assertCase("10. falha process-info", h, c, 14, "ocioso_sem_relatorio", "impedimento", o10)

	// 11. S2.3 pendência aberta entre autorização e envio
	h, c = novo()
	c.pendNoEnvio = true
	o11 := baseOpts("k-pend-meio")
	o11.Onda = 435
	o11.Pane = "w1:p31"
	assertCase("11. pendência entre autorização e envio", h, c, 12, "espera_decisao", "aguardar_decisao", o11)
	if len(h.prompts) != 0 {
		t.Fatalf("pendência no envio não deveria enviar prompt")
	}

	// 12. S3 timeout incerto -> incerta (15)
	h, c = novo()
	h.promptTimeout = true
	o12 := baseOpts("k-tout")
	o12.Pane = "w1:p31"
	assertCase("12. timeout incerto", h, c, 15, "ocioso_sem_relatorio", "envio_incerto", o12)
	if len(c.atualizacoesChamadas) == 0 || c.atualizacoesChamadas[len(c.atualizacoesChamadas)-1].Status != central.StatusRetomadaIncerta {
		t.Fatalf("esperava atualização com status incerta")
	}

	// 13. S4 dry-run
	h, c = novo()
	o13 := baseOpts("k-dry")
	o13.Pane = "w1:p31"
	o13.DryRun = true
	assertCase("13. dry-run", h, c, 0, "ocioso_sem_relatorio", "dry_run", o13)
	if len(h.prompts) != 0 {
		t.Fatalf("dry-run não deveria enviar prompt")
	}

	// 14. S2 R3 pane movido sem --pane
	h, c = novo()
	c.moverPaneNoMeio = true
	assertCase("14. pane movido sem --pane", h, c, 14, "ocioso_sem_relatorio", "impedimento", baseOpts("k-mov"))
	if len(h.prompts) != 0 {
		t.Fatalf("pane movido não deveria enviar prompt")
	}

	// 15. S2 R3 reserva liberada antes do envio
	h, c = novo()
	c.reservaLiberadaNoMeio = true
	o15 := baseOpts("k-resv-lib")
	o15.Pane = "w1:p31"
	o15.Reserva = 1
	o15.Geracao = 1
	assertCase("15. reserva liberada no meio", h, c, 14, "ocioso_sem_relatorio", "impedimento", o15)
	if len(h.prompts) != 0 {
		t.Fatalf("reserva liberada não deveria enviar prompt")
	}

	// 16. S3 R3 desconexão sem JSON -> incerta (15)
	h, c = novo()
	h.promptDisconnect = true
	o16 := baseOpts("k-disc")
	o16.Pane = "w1:p31"
	assertCase("16. desconexão sem JSON", h, c, 15, "ocioso_sem_relatorio", "envio_incerto", o16)
	if len(c.atualizacoesChamadas) == 0 || c.atualizacoesChamadas[len(c.atualizacoesChamadas)-1].Status != central.StatusRetomadaIncerta {
		t.Fatalf("esperava status incerta")
	}

	// 19. S2 R4 falha em --confirmar-pre-envio -> 14
	h, c = novo()
	c.falhaPreEnvio = true
	o19 := baseOpts("k-falhapre")
	o19.Pane = "w1:p31"
	assertCase("19. falha pre-envio", h, c, 14, "ocioso_sem_relatorio", "impedimento", o19)
	if len(h.prompts) != 0 {
		t.Fatalf("falha pre-envio não deveria enviar prompt")
	}

	// 20. S2 R4 relatório criado durante --confirmar-pre-envio -> 0 evitada_por_relatorio
	h, c = novo()
	_ = os.Remove(rel)
	c.relatorioNoPreEnvio = rel
	o20 := baseOpts("k-atrasado")
	o20.Pane = "w1:p31"
	assertCase("20. relatório durante pre-envio", h, c, 0, "entrega_valida", "evitada_por_relatorio", o20)
	if len(h.prompts) != 0 {
		t.Fatalf("relatório na fronteira não deveria enviar prompt")
	}
	_ = os.Remove(rel)

	// 21. S3 R4 falha ao gravar status enviada após prompt -> 15
	h, c = novo()
	c.falhaAtualizar = true
	o21 := baseOpts("k-falhapos")
	o21.Pane = "w1:p31"
	res21 := assertCase("21. falha pos-envio", h, c, 15, "ocioso_sem_relatorio", "envio_incerto", o21)
	if res21.StatusCentral != "desconhecido" {
		t.Fatalf("esperava status_central=desconhecido, veio %q", res21.StatusCentral)
	}

	// 22. S1 R5 falha ao confirmar entrega na Central -> 14 erro_central
	h, c = novo()
	_ = os.WriteFile(rel, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc4805\nEvidências: ok\n"), 0o600)
	c.falhaRelatorioCentral = true
	assertCase("22. falha confirmar entrega", h, c, 14, "entrega_valida", "erro_central", baseOpts("k-falharel"))
	_ = os.Remove(rel)

	// 23. S2 R5 pane movido após pre-envio -> 14
	h, c = novo()
	c.moverPaneAposPre = true
	o23 := baseOpts("k-mudou")
	o23.Pane = "w1:p31"
	o23.Reserva = 1
	o23.Geracao = 1
	assertCase("23. pane movido apos pre-envio", h, c, 14, "ocioso_sem_relatorio", "impedimento", o23)
	if len(h.prompts) != 0 {
		t.Fatalf("não deveria enviar prompt")
	}

	// 24. S3 R5 resposta de atualizar perdida mas Central confirmou 'enviada'
	h, c = novo()
	c.falhaAtualizar = true
	c.statusCentralEnviadaChave = "k-perda"
	o24 := baseOpts("k-perda")
	o24.Pane = "w1:p31"
	res24 := assertCase("24. perda confirmada enviada", h, c, 0, "ocioso_sem_relatorio", "retomado", o24)
	if res24.StatusCentral != "enviada" {
		t.Fatalf("esperava status_central=enviada, veio %q", res24.StatusCentral)
	}

	// 26. S2 R7 troca de sessão após pre-envio -> 14
	h, c = novo()
	c.trocarSessaoAposPre = true
	o26 := baseOpts("k-sess")
	o26.Pane = "w1:p31"
	o26.Reserva = 1
	o26.Geracao = 1
	assertCase("26. troca sessao apos pre", h, c, 14, "ocioso_sem_relatorio", "impedimento", o26)
	if len(h.prompts) != 0 {
		t.Fatalf("não deveria enviar prompt")
	}

	// 27. S1/O10 R7 entrega_incompativel -> 14
	h, c = novo()
	_ = os.WriteFile(rel, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc4805\nEvidências: ok\n"), 0o600)
	c.entregaIncompativelCentral = true
	assertCase("27. entrega incompativel", h, c, 14, "entrega_valida", "entrega_incompativel", baseOpts("k-velha"))
	_ = os.Remove(rel)

	// 28. S1/O10 R7 falha ao gravar entrega tardia na fronteira -> 14 erro_central
	h, c = novo()
	c.relatorioNoPreEnvio = rel
	c.falhaAtualizar = true
	o28 := baseOpts("k-falhaent")
	o28.Pane = "w1:p31"
	assertCase("28. falha entrega fronteira", h, c, 14, "entrega_valida", "erro_central", o28)
	_ = os.Remove(rel)

	// 29. S8 R11 P3 1A: sem garantia de sessão
	h, c = novo()
	h.semGarantiaSessao = true
	o29a := baseOpts("k-p2-semdesp")
	o29a.Pane = "w1:p31"
	assertCase("29a. sem --despacho -> erro_intervencao", h, c, 14, "espera_decisao", "erro_intervencao", o29a)

	o29b := baseOpts("k-p2")
	o29b.Pane = "w1:p31"
	o29b.Despacho = 42
	assertCase("29b. com --despacho -> intervencao_humana_sessao", h, c, 12, "espera_decisao", "intervencao_humana_sessao", o29b)
	if len(h.prompts) != 0 {
		t.Fatalf("não deveria enviar prompt")
	}

	c.falhaIntervencaoCentral = true
	o29c := baseOpts("k-p2-fail")
	o29c.Pane = "w1:p31"
	o29c.Despacho = 999
	assertCase("29c. falha intervencao central", h, c, 14, "espera_decisao", "erro_intervencao", o29c)
	c.falhaIntervencaoCentral = false

	c.intervencaoVetada = true
	o29d := baseOpts("k-p2-veto")
	o29d.Pane = "w1:p31"
	o29d.Despacho = 42
	assertCase("29d. intervencao vetada", h, c, 14, "ocioso_sem_relatorio", "impedimento", o29d)

	// 30. S2 R8 sessão ausente -> 12 com --despacho
	h, c = novo()
	h.sessaoAusente = true
	o30 := baseOpts("k-sem-sessao")
	o30.Pane = "w1:p31"
	o30.Despacho = 42
	assertCase("30. sessao ausente", h, c, 12, "espera_decisao", "intervencao_humana_sessao", o30)
	if len(h.prompts) != 0 {
		t.Fatalf("não deveria enviar prompt")
	}

	// 31. S2 R8 session_mismatch atômico -> 14 impedimento
	h, c = novo()
	h.promptMismatch = true
	o31 := baseOpts("k-atom-swap")
	o31.Pane = "w1:p31"
	assertCase("31. session_mismatch atomico", h, c, 14, "ocioso_sem_relatorio", "impedimento", o31)
	if len(h.prompts) != 0 {
		t.Fatalf("não deveria entregar prompt em session_mismatch")
	}

	// 32. S1 R8 falha ao persistir relatório intermediário -> 14 erro_central
	h, c = novo()
	c.relatorioNoInstante = rel
	c.falhaRelatorioCentral = true
	o32 := baseOpts("k-rel-interm-fail")
	o32.Pane = "w1:p31"
	assertCase("32. falha relatorio intermediario", h, c, 14, "entrega_valida", "erro_central", o32)
	_ = os.Remove(rel)

	// 33. S10 R11 recusa versão pré-envio com falha/sucesso na liberação
	h, c = novo()
	c.relatorioNoPreEnvio = rel
	c.recusaVersaoPreEnvio = true
	c.falhaRecusaPreEnvio = true
	c.statusCentralEmEnvioChave = "k-s10-rejeita"
	o33a := baseOpts("k-s10-rejeita")
	o33a.Pane = "w1:p31"
	res33a := assertCase("33a. falha liberacao pre-envio", h, c, 14, "entrega_valida", "falha_liberacao_pre_envio", o33a)
	if res33a.TravaLiberada == nil || *res33a.TravaLiberada {
		t.Fatalf("esperava trava_liberada=false")
	}
	_ = os.Remove(rel)

	c.statusCentralEmEnvioChave = ""
	c.statusCentralImpedidaChave = "k-s10-perda"
	o33b := baseOpts("k-s10-perda")
	o33b.Pane = "w1:p31"
	res33b := assertCase("33b. perda mas impedida confirmada", h, c, 14, "entrega_valida", "entrega_incompativel", o33b)
	if res33b.TravaLiberada == nil || !*res33b.TravaLiberada {
		t.Fatalf("esperava trava_liberada=true")
	}
	_ = os.Remove(rel)

	// 34. S10 R12 mudança de sessão na fronteira com falha vs sucesso
	h, c = novo()
	c.trocarSessaoAposPre = true
	c.falhaRecusaPreEnvio = true
	c.statusCentralEmEnvioChave = "k-s10-sessao"
	o34a := baseOpts("k-s10-sessao")
	o34a.Pane = "w1:p31"
	res34a := assertCase("34a. sessao fronteira falha liberacao", h, c, 14, "ocioso_sem_relatorio", "falha_liberacao_pre_envio", o34a)
	if res34a.EstadoCentral != "em_envio" || res34a.Impedimento != "sessao_mudou_no_envio" || res34a.TravaLiberada == nil || *res34a.TravaLiberada {
		t.Fatalf("34a inesperado: %+v", res34a)
	}

	h, c = novo()
	c.trocarSessaoAposPre = true
	o34b := baseOpts("k-s10-sessao-ok")
	o34b.Pane = "w1:p31"
	res34b := assertCase("34b. sessao fronteira controle", h, c, 14, "ocioso_sem_relatorio", "impedimento", o34b)
	if res34b.EstadoCentral != "impedida" || res34b.TravaLiberada == nil || !*res34b.TravaLiberada {
		t.Fatalf("34b inesperado: %+v", res34b)
	}

	// 35. S10 R12 cancelamento não gravado
	h, c = novo()
	c.pendNoEnvio = true
	c.falhaAtualizar = true
	o35 := baseOpts("k-s10-pend")
	o35.Pane = "w1:p31"
	res35 := assertCase("35. cancelamento nao gravado", h, c, 14, "espera_decisao", "falha_liberacao_pre_envio", o35)
	if res35.StatusPedido != "cancelada" || res35.TravaLiberada == nil || *res35.TravaLiberada {
		t.Fatalf("35 inesperado: %+v", res35)
	}

	// 36. S8 R12/R13 sessão vigente da intervenção aberta
	h, c = novo()
	c.pendAberta = true
	h.sessao = "sess-B"
	o36 := baseOpts("k-s8-vig")
	o36.Pane = "w1:p31"
	o36.Despacho = 42
	res36 := assertCase("36a. sessao vigente gravada", h, c, 12, "espera_decisao", "aguardar_decisao", o36)
	if res36.Intervencao == nil || res36.Intervencao.SessaoObservada != "sess-B" || !res36.Intervencao.SessaoAtualizada || res36.SessaoVigente == nil || *res36.SessaoVigente != "sess-B" {
		t.Fatalf("36a inesperado: %+v", res36)
	}
	if len(c.intervencoesChamadas) != 1 || !c.intervencoesChamadas[0].SomenteExistente {
		t.Fatalf("esperava 1 chamada somente-existente")
	}

	h, c = novo()
	c.pendAberta = true
	c.semParIntervencao = true
	h.pane = "w1:p32"
	o36m := baseOpts("k-s8-muda")
	o36m.Despacho = 42
	res36m := assertCase("36b. sessao outro pane nao vigente", h, c, 12, "espera_decisao", "aguardar_decisao", o36m)
	raw36m, _ := json.Marshal(res36m.PayloadJSON())
	var m36m map[string]any
	_ = json.Unmarshal(raw36m, &m36m)
	if v, existe := m36m["sessao_vigente"]; !existe || v != nil {
		t.Fatalf("esperava sessao_vigente=null explícito, veio %s", string(raw36m))
	}

	h, c = novo()
	c.pendAberta = true
	o36s := baseOpts("k-s8-semdesp")
	o36s.Pane = "w1:p31"
	assertCase("36c. sem despacho nao consulta intervencao", h, c, 12, "espera_decisao", "aguardar_decisao", o36s)
	if len(c.intervencoesChamadas) != 0 {
		t.Fatalf("sem --despacho não deveria chamar intervencao")
	}

	// 37. O10 R12 dry-run confere entrega na Central
	h, c = novo()
	_ = os.WriteFile(rel, []byte("# Relatório R6\nRodada: 6\nSHA: 0bc4805\nEvidências: ok\n"), 0o600)
	c.entregaIncompativelCentral = true
	o37a := baseOpts("k-dry-v1")
	o37a.DryRun = true
	assertCase("37a. dry-run entrega incompativel", h, c, 14, "entrega_valida", "entrega_incompativel", o37a)

	c.entregaIncompativelCentral = false
	o37b := baseOpts("k-dry-v3")
	o37b.DryRun = true
	assertCase("37b. dry-run entrega aceita", h, c, 0, "entrega_valida", "liberar_revisao", o37b)
}

func TestHerdrExecAdaptador(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "herdr")
	script := `#!/bin/sh
if [ "$1" = "agent" ] && [ "$2" = "get" ]; then
  if [ "$3" = "sumiu" ]; then
    echo '{"error":{"code":"agent_not_found","message":"not found"}}'
    exit 1
  fi
  echo '{"result":{"agent":{"agent_status":"done","pane_id":"w1:p31","agent_session":{"value":"sess-X"}}}}'
  exit 0
fi
if [ "$1" = "pane" ] && [ "$2" = "process-info" ]; then
  echo '{"result":{"process_info":{"foreground_processes":[{"pid":100}]}}}'
  exit 0
fi
if [ "$1" = "agent" ] && [ "$2" = "prompt" ] && [ "$3" = "--help" ]; then
  echo "Usage: herdr agent prompt <TARGET> <TEXT> [--wait] [--timeout <ms>] [--session-id <id>]"
  exit 0
fi
if [ "$1" = "agent" ] && [ "$2" = "prompt" ]; then
  echo '{"result":{"ok":true}}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	h := HerdrExec{
		Ferramentas: enriquecer.Ferramentas{
			Env: func(k string) string {
				if k == "ORQ_HERDR_BIN" {
					return fakeBin
				}
				return ""
			},
		},
		ListarProcessos: func(context.Context) ([]ProcessoOS, error) {
			return []ProcessoOS{
				{PID: 100, PPID: 1, Nome: "agy"},
				{PID: 200, PPID: 100, Nome: "bash"},
				{PID: 300, PPID: 100, Nome: "node"},
			}, nil
		},
	}

	ctx := context.Background()
	est := h.Estado(ctx, "exec1")
	if est.Codigo != CodEstadoDone || est.Pane != "w1:p31" || est.Sessao != "sess-X" {
		t.Fatalf("estado inesperado: %+v", est)
	}
	sumiu := h.Estado(ctx, "sumiu")
	if sumiu.Codigo != CodEstadoSumiu {
		t.Fatalf("esperava sumiu, veio %+v", sumiu)
	}
	if !h.SuportaSessao(ctx) {
		t.Fatalf("esperava SuportaSessao=true")
	}
	filhos := h.Filhos(ctx, "exec1")
	if filhos.Codigo != CodFilhosCom || len(filhos.Filhos) != 1 || filhos.Filhos[0].Nome != "bash" {
		t.Fatalf("filhos inesperado: %+v", filhos)
	}
	pr := h.Prompt(ctx, "w1:p31", "ola", "sess-X", 5000)
	if pr.Exit != CodPromptEntregue || pr.Sinal != "entregue" {
		t.Fatalf("prompt inesperado: %+v", pr)
	}
}

func TestRetomarRegressoesR2(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	_ = os.WriteFile(rel, []byte("# Relatório R1\nRodada: 1\nSHA: 8eb0a07\n- **Entrega:** [BasisTI/orq#116](https://github.com/BasisTI/orq/pull/116)\nTestes: ok\n"), 0o600)

	h := &fakeHerdr{estado: "working", pane: "w1:p31", sessao: "sess-A"}
	c := &fakeCentral{h: h}

	// Menor R1: referência curta em --pr falha cedo com ExitUso (2) sem chamar a Central.
	resCurta, rcCurta := Executar(ctx, c, nil, h, Opcoes{
		Agente: "exec1", Relatorio: rel, US: "orq/189", Rodada: 1, Chave: "k-r2-curta",
		PRURL: "BasisTI/orq#117",
	})
	if rcCurta != ExitUso || resCurta.Estado != "uso" {
		t.Fatalf("esperava ExitUso para --pr curta, veio rc=%d res=%+v", rcCurta, resCurta)
	}

	// Bloqueante R1: relatório de outra PR (#116) não libera revisão para #117 (cai em trabalhando/10).
	resDiv, rcDiv := Executar(ctx, c, nil, h, Opcoes{
		Agente: "exec1", Relatorio: rel, US: "orq/189", Rodada: 1, Chave: "k-r2-div",
		PRURL: "https://github.com/BasisTI/orq/pull/117", SHA: "8eb0a07",
	})
	if rcDiv != ExitTrabalhando || resDiv.Estado != "trabalhando" || resDiv.RelatorioMotivo != "pr_divergente" {
		t.Fatalf("esperava trabalhando com relatorio_motivo=pr_divergente, veio rc=%d res=%+v", rcDiv, resDiv)
	}
}
