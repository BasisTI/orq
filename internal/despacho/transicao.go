package despacho

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/refs"
)

// AchadoEstruturado descreve um achado por PR para registro na Central (#145/#158).
type AchadoEstruturado struct {
	ClasseCausa   string `json:"classe_causa"`
	Severidade    string `json:"severidade"` // bloqueante | serio | menor
	Variante      string `json:"variante"`
	Natureza      string `json:"natureza,omitempty"` // tecnica | decisao_humana
	Justificativa string `json:"justificativa,omitempty"`
	Evidencia     string `json:"evidencia,omitempty"`
	Regressao     bool   `json:"regressao,omitempty"`
	FalsoAceite   bool   `json:"falso_aceite,omitempty"`
}

// OpcoesTransicao configura `orq despacho transicao`.
type OpcoesTransicao struct {
	US                      refs.US
	OndaID                  int64
	OndaNome                string
	Ciclo                   *int
	Rodada                  int
	OrigemEtapa             string // implementacao | revisao
	PRURL                   string
	SHA                     string
	VersaoEntrega           int
	RelatorioArquivo        string
	InicioEpoch             int64
	ReservaProdutoraID      *int64
	ReservaProdutoraGeracao *int64
	AgenteProdutor          string
	PaneProdutor            string
	ModeloProdutor          string
	EsforcoProdutor         string
	FamiliaProdutor         string
	VereditoExplicito       string // opcional: sobrepõe/confirma o veredito extraído do relatório
	AchadosContagem         *central.AchadosRevisao
	CausaRetorno            string
	AchadosLista            []AchadoEstruturado
	TitularExecucao         string
	// Opções para despacho do sucessor (revisão independente ou correção r+1)
	ConfigOrquestrador      string
	RepoDir                 string
	WorktreeDir             string
	Branch                  string
	BranchBase              string
	WorkspaceID             string
	RaizesLimpeza           limpeza.Raizes
	GlabConfigDirSucessor   string
	PacoteSucessorTexto     string
	PacoteSucessorCaminho   string
	PromptSucessorTexto     string
	PromptTimeoutMS         int
	ExecutoresDeltaModelos  []string
	ExecutoresDeltaFamilias []string
	CotasEsgotadas          []string
	Indisponiveis           []string
	ModoAutonomo            bool
	AutorizacaoTirarDraft   bool
	PrecondicaoPendente     bool
	TTLReserva              time.Duration
}

// ResultadoTransicaoLocal resume o desfecho verificável de `orq despacho transicao`.
type ResultadoTransicaoLocal struct {
	Transicao       central.TransicaoExecucao `json:"transicao"`
	Reaproveitada   bool                      `json:"reaproveitada"`
	EstadoFinal     string                    `json:"estado_final"`
	Relatorio       RelatorioValidado         `json:"relatorio"`
	ReservaLiberada bool                      `json:"reserva_liberada"`
	Sucessor        *ResultadoExecucao        `json:"sucessor,omitempty"`
	AprovacaoPR     *central.PRAprovada       `json:"aprovacao_pr,omitempty"`
	AcaoRecorrencia string                    `json:"acao_recorrencia,omitempty"`
	AguardandoMerge bool                      `json:"aguardando_merge_humano,omitempty"`
	Motivo          string                    `json:"motivo,omitempty"`
}

// ExecutarTransicao valida o relatório estável, persiste entrega/revisão (enquanto reserva vigente),
// libera a reserva ociosa e conduz a próxima etapa (revisão independente, correção, redesenho/escalada
// técnica, decisão humana ou aprovação com preservação estrita de merge humano em main).
func ExecutarTransicao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao) (ResultadoTransicaoLocal, error) {
	if opts.Rodada < 1 {
		return ResultadoTransicaoLocal{}, erroUso("--rodada precisa ser 1 ou mais", "")
	}
	origem := strings.ToLower(strings.TrimSpace(opts.OrigemEtapa))
	if origem != "implementacao" && origem != "revisao" {
		return ResultadoTransicaoLocal{}, erroUso(fmt.Sprintf("--origem %q inválida", opts.OrigemEtapa), "use implementacao ou revisao")
	}
	if strings.TrimSpace(opts.PRURL) == "" || len(strings.TrimSpace(opts.SHA)) < 7 {
		return ResultadoTransicaoLocal{}, erroUso("--pr e --sha são obrigatórios", "")
	}
	if ad.Validador == nil {
		return ResultadoTransicaoLocal{}, erroConflito("validador_indisponivel", "validador de relatório não configurado", "")
	}

	// 1. Valida a versão estável do relatório (arquivo não pode mudar durante a validação).
	rel, err := ad.Validador.Validar(ctx, opts.RelatorioArquivo, opts.US.Projeto, opts.PRURL, opts.SHA, opts.Rodada, opts.InicioEpoch)
	if err != nil {
		return ResultadoTransicaoLocal{Relatorio: rel}, err
	}
	if !strings.EqualFold(rel.SHA, strings.TrimSpace(opts.SHA)) {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("sha_divergente",
			fmt.Sprintf("SHA do relatório (%s) diverge do SHA alvo (%s)", rel.SHA, opts.SHA), "aguarde relatório do SHA atual")
	}
	if rel.Rodada != opts.Rodada {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("rodada_divergente",
			fmt.Sprintf("rodada do relatório (%d) diverge da rodada esperada (%d)", rel.Rodada, opts.Rodada), "")
	}

	// 2. Confere head atual na forja quando disponível (rejeita relatório obsoleto de outro SHA).
	var estadoPR *EstadoPRForja
	if ad.Forja != nil {
		pr, ferr := ad.Forja.ConsultarPR(ctx, opts.PRURL)
		if ferr != nil {
			if origem == "revisao" {
				// Na revisão aprovada, forja indisponível impede aprovar; em outros fluxos registra lacuna.
				estadoPR = &EstadoPRForja{PRURL: opts.PRURL, Erro: ferr.Error()}
			}
		} else {
			estadoPR = &pr
			if pr.HeadSHA != "" && !strings.EqualFold(pr.HeadSHA, opts.SHA) {
				return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("sha_alterado",
					fmt.Sprintf("head atual da PR é %s, diferente do SHA do relatório %s", pr.HeadSHA, opts.SHA),
					"revalide a entrega/revisão no SHA atual da PR")
			}
		}
	}

	veredito := strings.ToLower(strings.TrimSpace(opts.VereditoExplicito))
	if veredito == "" {
		veredito = rel.Veredito
	}
	if origem == "implementacao" && veredito == "" {
		veredito = "entregue"
	}
	if origem == "revisao" && veredito != "aprovada" && veredito != "devolvida" && veredito != "bloqueada" && veredito != "falhou" {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("veredito_ausente_ou_invalido",
			fmt.Sprintf("relatório de revisão sem veredito explícito válido (%q); relatório válido sozinho não aprova", veredito),
			"informe veredito explícito (aprovada, devolvida, bloqueada ou falhou)")
	}

	achCont := opts.AchadosContagem
	if achCont == nil {
		achCont = rel.Achados
	}
	if origem == "revisao" && achCont == nil {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("achados_ausentes",
			"relatório de revisão deve informar contagem explícita de achados (inclusive 0)",
			"informe --achados 0 ou bloqueante=N,serio=N,menor=N")
	}

	coordNome := ""
	if coord != nil {
		coordNome = coord.Nome
	}
	titular := strings.TrimSpace(opts.TitularExecucao)
	if titular == "" {
		titular = novoTitular(coordNome)
	}
	versao := max(1, opts.VersaoEntrega)
	if rel.VersaoEntrega > 0 && opts.VersaoEntrega == 0 {
		versao = rel.VersaoEntrega
	}

	// Monta NovaRevisao para persistência ATÔMICA em IniciarTransicao ENQUANTO a reserva está vigente!
	var novaRev *central.NovaRevisao
	if origem == "revisao" {
		shaCopy := strings.ToLower(strings.TrimSpace(opts.SHA))
		nr := central.NovaRevisao{
			Ciclo:     opts.Ciclo,
			Rodada:    opts.Rodada,
			Resultado: veredito,
			SHA:       &shaCopy,
			Achados:   achCont,
			ReservaID: opts.ReservaProdutoraID,
			Geracao:   opts.ReservaProdutoraGeracao,
		}
		if opts.ModeloProdutor != "" {
			m := opts.ModeloProdutor
			nr.Modelo = &m
		}
		if opts.EsforcoProdutor != "" {
			e := opts.EsforcoProdutor
			nr.Esforco = &e
		}
		if opts.FamiliaProdutor != "" {
			f := opts.FamiliaProdutor
			nr.Familia = &f
		}
		if opts.PaneProdutor != "" {
			p := opts.PaneProdutor
			nr.Pane = &p
		}
		causa := strings.TrimSpace(opts.CausaRetorno)
		if causa == "" {
			causa = rel.CausaRetorno
		}
		if causa != "" && veredito != "aprovada" {
			nr.CausaRetorno = &causa
		}
		novaRev = &nr
	}

	achJSON := ""
	if achCont != nil || len(opts.AchadosLista) > 0 {
		b, _ := json.Marshal(map[string]any{"contagem": achCont, "itens": opts.AchadosLista})
		achJSON = string(b)
	}

	// 3. Inicia a transição atomicamente na Central (persiste revisão com reserva vigente se origem=revisao!).
	initRes, err := st.IniciarTransicao(ctx, coord, opts.US, central.PedidoIniciarTransicao{
		Ciclo:                   opts.Ciclo,
		Rodada:                  opts.Rodada,
		OrigemEtapa:             origem,
		PRURL:                   opts.PRURL,
		SHA:                     opts.SHA,
		VersaoEntrega:           versao,
		PapelProdutor:           origem,
		ReservaProdutoraID:      opts.ReservaProdutoraID,
		ReservaProdutoraGeracao: opts.ReservaProdutoraGeracao,
		Veredito:                veredito,
		AchadosJSON:             achJSON,
		RelatorioCaminho:        opts.RelatorioArquivo,
		RelatorioHash:           rel.HashSHA256,
		RelatorioDisponivelEm:   rel.ObservadoEm,
		TitularExecucao:         titular,
		RegistrarRevisao:        novaRev,
	})
	if err != nil {
		return ResultadoTransicaoLocal{Relatorio: rel}, err
	}
	tr := initRes.Transicao
	out := ResultadoTransicaoLocal{
		Transicao:       tr,
		Reaproveitada:   initRes.Reaproveitada,
		EstadoFinal:     tr.Estado,
		Relatorio:       rel,
		ReservaLiberada: tr.ReservaLiberada,
	}

	// Se já concluída ou em espera de merge humano com projeção feita: retorno idempotente!
	if tr.Estado == central.TransicaoConcluida || (tr.Estado == central.TransicaoAguardandoMergeHumano && tr.AprovacaoProjetada) {
		out.AguardandoMerge = tr.Estado == central.TransicaoAguardandoMergeHumano
		return out, nil
	}

	// 4. Registra telemetria de disponibilidade/fim ANTES de tentar sucessor (C4.1 / C5: mede espera real da #436!).
	rod := opts.Rodada
	if origem == "implementacao" {
		pap := "implementacao"
		_, _ = st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "relatorio_disponivel",
			Chave:      "relatorio_disponivel:" + tr.ChaveIdempotente,
			OrigemEm:   strPtrLocal(rel.ObservadoEm),
			Rodada:     &rod,
			Papel:      &pap,
			Observacao: strPtrLocal("orq_despacho_transicao"),
		})
	} else {
		pap := "revisao"
		_, _ = st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "revisao_fim",
			Chave:      "revisao_fim:" + tr.ChaveIdempotente,
			OrigemEm:   strPtrLocal(rel.ObservadoEm),
			Rodada:     &rod,
			Papel:      &pap,
			Observacao: strPtrLocal("orq_despacho_transicao"),
		})
	}

	// 5. Libera a reserva produtora POR ÚLTIMO, somente após confirmar ociosidade (C3.2).
	if !tr.ReservaLiberada && opts.ReservaProdutoraID != nil && *opts.ReservaProdutoraID > 0 {
		ocioso := true
		var paneVerif *central.PaneVerificado
		if ad.Herdr != nil && opts.AgenteProdutor != "" {
			est, eerr := ad.Herdr.EstadoAgente(ctx, opts.AgenteProdutor)
			if eerr == nil {
				if est.Estado == "working" {
					ocioso = false
				}
				if est.Pane != "" {
					paneVerif = &central.PaneVerificado{
						PaneID:       est.Pane,
						Status:       est.Estado,
						VerificadoEm: ad.agora().Format(time.RFC3339Nano),
					}
				}
			}
			if ocioso {
				filhos, ferr := ad.Herdr.FilhosAgente(ctx, opts.AgenteProdutor)
				if ferr == nil && len(filhos.Filhos) > 0 {
					ocioso = false
				}
			}
		} else if opts.PaneProdutor != "" {
			paneVerif = &central.PaneVerificado{
				PaneID:       opts.PaneProdutor,
				Status:       "done",
				VerificadoEm: ad.agora().Format(time.RFC3339Nano),
			}
		}
		if ocioso {
			gen := int64(1)
			if opts.ReservaProdutoraGeracao != nil && *opts.ReservaProdutoraGeracao > 0 {
				gen = *opts.ReservaProdutoraGeracao
			}
			if _, lerr := st.LiberarReserva(ctx, coord, central.PedidoLiberacao{
				ID:             *opts.ReservaProdutoraID,
				Dono:           coordNome,
				Geracao:        gen,
				Motivo:         "transicao_" + origem,
				PaneVerificado: paneVerif,
			}); lerr == nil {
				lib := true
				tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
					ID: tr.ID, TitularExecucao: titular, ReservaLiberada: &lib,
				})
				out.Transicao = tr
				out.ReservaLiberada = true
			}
		}
	}

	// --- Caminho A: Entrega do Executor -> Revisão Independente (lacuna #436) ---
	if origem == "implementacao" {
		return conduzirEntregaParaRevisao(ctx, st, coord, ad, opts, tr, out, titular)
	}

	// --- Caminho B: Resultado da Revisão -> Aprovação / Correção / Recorrência / Decisão ---
	return conduzirPosRevisao(ctx, st, coord, ad, opts, tr, out, estadoPR, veredito, achCont, titular)
}

func conduzirEntregaParaRevisao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, titular string) (ResultadoTransicaoLocal, error) {
	// Se já existe despacho sucessor vinculado (ex.: reinício), retoma-o sem criar duplicata!
	if tr.DespachoSucessorID != nil && *tr.DespachoSucessorID > 0 {
		out.EstadoFinal = tr.Estado
		return out, nil
	}
	if ad.Seletor == nil {
		mot := "seletor_indisponivel"
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	}

	// Reúne TODOS os executores que tocaram o delta a partir da Central + opções.
	execModelos := append([]string(nil), opts.ExecutoresDeltaModelos...)
	execFamilias := append([]string(nil), opts.ExecutoresDeltaFamilias...)
	if opts.ModeloProdutor != "" {
		execModelos = append(execModelos, opts.ModeloProdutor)
	}
	if opts.FamiliaProdutor != "" {
		execFamilias = append(execFamilias, opts.FamiliaProdutor)
	}
	if hist, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{
		US: &opts.US, Ciclo: tr.Ciclo, Papel: "implementacao",
	}); err == nil {
		for _, h := range hist {
			if h.ModeloObservado != nil && *h.ModeloObservado != "" {
				execModelos = append(execModelos, *h.ModeloObservado)
			} else if h.ModeloEsperado != nil && *h.ModeloEsperado != "" {
				execModelos = append(execModelos, *h.ModeloEsperado)
			}
			if h.FamiliaObservada != nil && *h.FamiliaObservada != "" {
				execFamilias = append(execFamilias, *h.FamiliaObservada)
			} else if h.FamiliaEsperada != nil && *h.FamiliaEsperada != "" {
				execFamilias = append(execFamilias, *h.FamiliaEsperada)
			}
		}
	}

	contratoRev, _, serr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:       opts.ConfigOrquestrador,
		Papel:            "revisao",
		Onda:             fmt.Sprintf("%d", tr.OndaID),
		Projeto:          opts.US.Projeto,
		US:               opts.US.Chave(),
		Rodada:           opts.Rodada,
		Base:             opts.BranchBase,
		SHA:              opts.SHA,
		ExecutorModelos:  execModelos,
		ExecutorFamilias: execFamilias,
		CotasEsgotadas:   opts.CotasEsgotadas,
		Indisponiveis:    opts.Indisponiveis,
	})
	if serr != nil || contratoRev.Escolhido == nil || contratoRev.Status == "sem_candidato_elegivel" {
		mot := "revisao_pendente_sem_familia_distinta"
		if serr != nil {
			mot = fmt.Sprintf("revisao_pendente: %v", serr)
		}
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	}

	// Verifica dupla barreira de família: revisor não pode pertencer à família de NENHUM executor do delta!
	for _, fam := range execFamilias {
		if fam != "" && strings.EqualFold(fam, contratoRev.Escolhido.Familia) {
			mot := fmt.Sprintf("familia_conflitante:%s", contratoRev.Escolhido.Familia)
			tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
			})
			out.Transicao = tr
			out.EstadoFinal = tr.Estado
			out.Motivo = mot
			return out, erroConflito("familia_conflitante", "revisor selecionado pertence à mesma família de executor do delta", "")
		}
	}

	trID := tr.ID
	agenteRev := fmt.Sprintf("tg-%d_revisor", opts.US.Ref)
	rotuloRev := fmt.Sprintf("TG-%d_Revisor", opts.US.Ref)
	sucRes, derr := ExecutarDespacho(ctx, st, coord, ad, OpcoesExecutar{
		US:                opts.US,
		OndaID:            tr.OndaID,
		OndaNome:          opts.OndaNome,
		Ciclo:             &tr.Ciclo,
		Rodada:            opts.Rodada,
		Papel:             "revisao",
		Tentativa:         1,
		VersaoEntrega:     tr.VersaoEntrega,
		PRURL:             opts.PRURL,
		SHA:               opts.SHA,
		Contrato:          contratoRev,
		TransicaoOrigemID: &trID,
		TitularExecucao:   titular,
		TTLReserva:        opts.TTLReserva,
		RepoDir:           opts.RepoDir,
		WorktreeDir:       opts.WorktreeDir,
		Branch:            opts.Branch,
		BranchBase:        opts.BranchBase,
		WorkspaceID:       opts.WorkspaceID,
		AgenteNome:        agenteRev,
		PaneRotulo:        rotuloRev,
		PacoteConteudo:    opts.PacoteSucessorTexto,
		PacoteCaminho:     opts.PacoteSucessorCaminho,
		PromptTexto:       opts.PromptSucessorTexto,
		PromptTimeoutMS:   opts.PromptTimeoutMS,
		RaizesLimpeza:     opts.RaizesLimpeza,
		GlabConfigDir:     opts.GlabConfigDirSucessor,
	})
	if derr != nil {
		// Se faltou vaga ou capacidade, mantém aguardando_sucessor sem perder disponibilidade registrada!
		if eConflito(derr, central.CodigoCapacidadeEsgotada) || eConflito(derr, central.CodigoWorktreeOcupado) {
			mot := derr.Error()
			tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
			})
			out.Transicao = tr
			out.EstadoFinal = tr.Estado
			out.Motivo = mot
			return out, nil
		}
		return out, derr
	}
	out.Sucessor = &sucRes
	sucID := sucRes.Execucao.ID
	dest := "revisao"
	// Registra revisao_inicio SOMENTE após envio confirmado do revisor (C5)!
	if sucRes.PromptEnviado {
		rod := opts.Rodada
		pap := "revisao"
		_, _ = st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "revisao_inicio",
			Chave:      "revisao_inicio:" + tr.ChaveIdempotente,
			OrigemEm:   strPtrLocal(ad.agora().Format(time.RFC3339)),
			Rodada:     &rod,
			Papel:      &pap,
			Observacao: strPtrLocal("orq_despacho_transicao"),
		})
	}
	tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
		Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
	})
	out.Transicao = tr
	out.EstadoFinal = tr.Estado
	return out, nil
}

func conduzirPosRevisao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, estadoPR *EstadoPRForja, veredito string, achCont *central.AchadosRevisao, titular string) (ResultadoTransicaoLocal, error) {
	// 1. Registra cada achado estruturado na Central (sem contador paralelo!) e coleta ação recomendada.
	acaoMaisForte := ""
	prioridadeAcao := map[string]int{
		"corrigir":                   1,
		"corrigir_classe_com_matriz": 2,
		"redesenhar_tecnico":         3,
		"escalar_tecnico":            4,
		"decisao_humana":             5,
		"bloquear_impedimento":       6,
	}
	for _, ach := range opts.AchadosLista {
		sha := opts.SHA
		req := central.NovoAchadoRevisao{
			Ciclo:         &tr.Ciclo,
			Rodada:        opts.Rodada,
			PRURL:         opts.PRURL,
			ClasseCausa:   ach.ClasseCausa,
			Severidade:    ach.Severidade,
			Variante:      ach.Variante,
			SHA:           &sha,
			Natureza:      ach.Natureza,
			Justificativa: strPtrLocal(ach.Justificativa),
			Evidencia:     strPtrLocal(ach.Evidencia),
			Regressao:     ach.Regressao,
			FalsoAceite:   ach.FalsoAceite,
		}
		if opts.ModeloProdutor != "" {
			req.Modelo = &opts.ModeloProdutor
		}
		if opts.FamiliaProdutor != "" {
			req.Familia = &opts.FamiliaProdutor
		}
		if ach.Natureza == central.NaturezaRecorrenciaHumana {
			req.AbrirDecisaoImediata = true
		}
		rAch, err := st.RegistrarAchadoRevisao(ctx, coord, opts.US, req)
		if err != nil {
			return out, err
		}
		if prioridadeAcao[rAch.Avaliacao.Acao] > prioridadeAcao[acaoMaisForte] {
			acaoMaisForte = rAch.Avaliacao.Acao
		}
	}
	out.AcaoRecorrencia = acaoMaisForte

	// 2. Caso APROVADA: exige zero Bloqueante/Sério, parecer válido e CI verde no SHA atual!
	if veredito == "aprovada" {
		if achCont != nil && (achCont.Bloqueante > 0 || achCont.Serio > 0) {
			mot := "aprovacao_incompativel_com_achados_abertos"
			tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
			})
			out.Transicao = tr
			out.EstadoFinal = tr.Estado
			return out, erroConflito(mot, "revisão aprovada não pode ter achados Bloqueante ou Sério", "")
		}
		// Exige CI íntegra e verde no SHA integral atual!
		if estadoPR == nil || estadoPR.Erro != "" || !estadoPR.CIVerde || !strings.EqualFold(estadoPR.CISHA, opts.SHA) || (estadoPR.ExigeSonar && !estadoPR.SonarOK) {
			mot := "aguardando_ci_no_sha_atual"
			if estadoPR != nil && estadoPR.Erro != "" {
				mot = "forja_indisponivel_para_ci"
			} else if estadoPR != nil && estadoPR.CISHA != "" && !strings.EqualFold(estadoPR.CISHA, opts.SHA) {
				mot = "ci_de_outro_sha"
			}
			tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoCI, Motivo: &mot,
			})
			out.Transicao = tr
			out.EstadoFinal = tr.Estado
			out.Motivo = mot
			return out, nil
		}
		// Aprova PR na Central (verificando ReplayIgnorado!).
		verAp := tr.VersaoEntrega
		ap, err := st.AprovarPR(ctx, coord, opts.US, central.AprovacaoPR{
			Ciclo:  &tr.Ciclo,
			Rodada: opts.Rodada,
			Versao: &verAp,
			PRURL:  opts.PRURL,
			SHA:    opts.SHA,
			Modelo: strPtrLocal(opts.ModeloProdutor),
		})
		if err != nil {
			return out, err
		}
		out.AprovacaoPR = &ap
		// Projeta em recursos.json SOMENTE após confirmação da Central!
		proj := true
		if opts.RaizesLimpeza.Trabalho != "" && opts.RaizesLimpeza.Tmp != "" {
			if gerr := atualizarRecursosPreservando(opts.RaizesLimpeza, opts.US, nil, "", opts.PRURL, opts.SHA); gerr != nil {
				proj = false
			}
		}
		// Retira Draft apenas quando autorizado, sem pré-condição pendente e reconferindo head na forja!
		draftRemovido := !estadoPR.Draft
		if estadoPR.Draft && opts.AutorizacaoTirarDraft && !opts.PrecondicaoPendente && ad.Forja != nil {
			if terr := ad.Forja.TirarDraft(ctx, opts.PRURL, opts.SHA); terr == nil {
				if prPos, ferr := ad.Forja.ConsultarPR(ctx, opts.PRURL); ferr == nil && !prPos.Draft && strings.EqualFold(prPos.HeadSHA, opts.SHA) {
					draftRemovido = true
				}
			}
		}
		// INVARIANTE PERMANENTE: merge em main (ou branch não-develop) é SEMPRE humano!
		dest := "aguardando_merge_humano"
		estFinal := central.TransicaoAguardandoMergeHumano
		mot := "aprovada_com_ci_no_sha_merge_humano_obrigatorio"
		if !draftRemovido {
			mot = "aprovada_em_draft_aguardando_retirada"
		}
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
			Estado: estFinal, AprovacaoProjetada: &proj, DraftRemovido: &draftRemovido, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.AguardandoMerge = true
		out.Motivo = mot
		return out, nil
	}

	// 3. Caso DEVOLVIDA / BLOQUEADA / FALHOU: encaminha conforme decisão da Central.
	switch acaoMaisForte {
	case "redesenhar_tecnico":
		mot := "redesenho_tecnico_obrigatorio"
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoRedesenho, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	case "decisao_humana":
		mot := "aguardando_decisao_humana_por_item"
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoDecisao, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	case "bloquear_impedimento":
		mot := "impedimento_tecnico_pos_escalada"
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	case "escalar_tecnico":
		// Política de primeira troca técnica de executor: só prossegue se houver par válido
		// com revisor de família distinta de TODOS os executores (anteriores + proposto).
		mot := "escalada_tecnica_pendente_intervencao"
		tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		out.Transicao = tr
		out.EstadoFinal = tr.Estado
		out.Motivo = mot
		return out, nil
	}

	// Devolução normal (1ª ou 2ª ocorrência): dispara correção r+1 se autorizado e seletor configurado.
	if veredito == "devolvida" && opts.ModoAutonomo && ad.Seletor != nil && opts.ConfigOrquestrador != "" {
		contratoCorr, _, serr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
			ConfigPath:     opts.ConfigOrquestrador,
			Papel:          "implementacao",
			Onda:           fmt.Sprintf("%d", tr.OndaID),
			Projeto:        opts.US.Projeto,
			US:             opts.US.Chave(),
			Rodada:         opts.Rodada + 1,
			Base:           opts.BranchBase,
			CotasEsgotadas: opts.CotasEsgotadas,
			Indisponiveis:  opts.Indisponiveis,
		})
		if serr == nil && contratoCorr.Escolhido != nil {
			trID := tr.ID
			agenteExec := fmt.Sprintf("tg-%d_executor", opts.US.Ref)
			rotuloExec := fmt.Sprintf("TG-%d_Executor", opts.US.Ref)
			sucRes, derr := ExecutarDespacho(ctx, st, coord, ad, OpcoesExecutar{
				US:                opts.US,
				OndaID:            tr.OndaID,
				OndaNome:          opts.OndaNome,
				Ciclo:             &tr.Ciclo,
				Rodada:            opts.Rodada + 1,
				Papel:             "implementacao",
				Tentativa:         1,
				VersaoEntrega:     1,
				PRURL:             opts.PRURL,
				Contrato:          contratoCorr,
				TransicaoOrigemID: &trID,
				TitularExecucao:   titular,
				TTLReserva:        opts.TTLReserva,
				RepoDir:           opts.RepoDir,
				WorktreeDir:       opts.WorktreeDir,
				Branch:            opts.Branch,
				BranchBase:        opts.BranchBase,
				WorkspaceID:       opts.WorkspaceID,
				AgenteNome:        agenteExec,
				PaneRotulo:        rotuloExec,
				PacoteConteudo:    opts.PacoteSucessorTexto,
				PacoteCaminho:     opts.PacoteSucessorCaminho,
				PromptTexto:       opts.PromptSucessorTexto,
				PromptTimeoutMS:   opts.PromptTimeoutMS,
				RaizesLimpeza:     opts.RaizesLimpeza,
				GlabConfigDir:     opts.GlabConfigDirSucessor,
			})
			if derr == nil {
				out.Sucessor = &sucRes
				sucID := sucRes.Execucao.ID
				dest := "correcao"
				tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
					ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
					Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
				})
				out.Transicao = tr
				out.EstadoFinal = tr.Estado
				return out, nil
			}
		}
	}

	dest := "aguardando_correcao"
	tr, _ = st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest, Estado: central.TransicaoAguardandoSucessor,
	})
	out.Transicao = tr
	out.EstadoFinal = tr.Estado
	return out, nil
}
