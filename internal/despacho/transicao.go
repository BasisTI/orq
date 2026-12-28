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
	ManterReservaProdutora  bool // true ao registrar 1ª PR de uma rodada multi-PR (S3)
	AgenteProdutor          string
	PaneProdutor            string
	ModeloProdutor          string
	EsforcoProdutor         string
	FamiliaProdutor         string
	VereditoExplicito       string // opcional: deve concordar com o relatório (nunca sobrescreve contradição)
	AchadosContagem         *central.AchadosRevisao
	CausaRetorno            string
	AchadosLista            []AchadoEstruturado
	AnaliseIndependente     string                     // S4: análise independente comprovada (causa, efeito e controles) para 1ª troca técnica
	ItensAplicados          []central.ItemAplicadoLote // S4: itens de lote (código e versão) que o envio ao sucessor aplica
	TitularExecucao         string
	// Opções para despacho do sucessor (revisão independente ou correção r+1)
	ConfigOrquestrador       string
	RepoDir                  string
	WorktreeDir              string
	Branch                   string
	BranchBase               string
	WorkspaceID              string
	RaizesLimpeza            limpeza.Raizes
	GlabConfigDirSucessor    string
	PacoteSucessorTexto      string
	PacoteSucessorCaminho    string
	PromptSucessorTexto      string
	PromptTimeoutMS          int
	ModeloObservadoSucessor  string
	EsforcoObservadoSucessor string
	CatalogoAgy              *CatalogoAgy
	VersaoAgy                string
	ExecutoresDeltaModelos   []string
	ExecutoresDeltaFamilias  []string
	CotasEsgotadas           []string
	Indisponiveis            []string
	ModoAutonomo             bool
	AutorizacaoTirarDraft    bool
	PrecondicaoPendente      bool
	TTLReserva               time.Duration
}

// ResultadoTransicaoLocal resume o desfecho verificável de `orq despacho transicao`.
type ResultadoTransicaoLocal struct {
	Transicao        central.TransicaoExecucao `json:"transicao"`
	Reaproveitada    bool                      `json:"reaproveitada"`
	EstadoFinal      string                    `json:"estado_final"`
	Relatorio        RelatorioValidado         `json:"relatorio"`
	ReservaLiberada  bool                      `json:"reserva_liberada"`
	Sucessor         *ResultadoExecucao        `json:"sucessor,omitempty"`
	AprovacaoPR      *central.PRAprovada       `json:"aprovacao_pr,omitempty"`
	AcaoRecorrencia  string                    `json:"acao_recorrencia,omitempty"`
	TemDecisaoHumana bool                      `json:"tem_decisao_humana,omitempty"`
	AguardandoMerge  bool                      `json:"aguardando_merge_humano,omitempty"`
	Motivo           string                    `json:"motivo,omitempty"`
}

func canonicalizarPRLocal(raw string) string {
	mr, err := refs.IdentidadePR(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return mr
}

func validarSHA40(sha string) bool {
	s := strings.ToLower(strings.TrimSpace(sha))
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ExecutarTransicao valida o relatório estável, confere a forja, persiste entrega/revisão
// (enquanto reserva vigente), libera a reserva somente com ociosidade comprovada e conduz a próxima etapa.
func ExecutarTransicao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao) (ResultadoTransicaoLocal, error) {
	if opts.Rodada < 1 {
		return ResultadoTransicaoLocal{}, erroUso("--rodada precisa ser 1 ou mais", "")
	}
	origem := strings.ToLower(strings.TrimSpace(opts.OrigemEtapa))
	if origem != "implementacao" && origem != "revisao" {
		return ResultadoTransicaoLocal{}, erroUso(fmt.Sprintf("--origem %q inválida", opts.OrigemEtapa), "use implementacao ou revisao")
	}
	prCanon := canonicalizarPRLocal(opts.PRURL)
	shaAlvo := strings.ToLower(strings.TrimSpace(opts.SHA))
	if prCanon == "" || !validarSHA40(shaAlvo) {
		return ResultadoTransicaoLocal{}, erroUso("--pr e --sha integral (40 hex) são obrigatórios", "")
	}
	if ad.Validador == nil {
		return ResultadoTransicaoLocal{}, erroConflito("validador_indisponivel", "validador de relatório não configurado", "")
	}
	// B7: a forja é obrigatória para comprovar PR aberta e head integral atual!
	if ad.Forja == nil {
		return ResultadoTransicaoLocal{}, erroConflito("forja_indisponivel",
			"adaptador de forja não configurado para confirmar PR e head atual",
			"configure gh/glab ou injete adaptador de forja")
	}

	// 1. Valida a versão estável do relatório (arquivo não pode mudar durante a validação).
	rel, err := ad.Validador.Validar(ctx, opts.RelatorioArquivo, opts.US.Projeto, strings.TrimSpace(opts.PRURL), shaAlvo, opts.Rodada, opts.InicioEpoch)
	if err != nil {
		return ResultadoTransicaoLocal{Relatorio: rel}, err
	}
	if !validarSHA40(rel.SHA) || !strings.EqualFold(rel.SHA, shaAlvo) {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("sha_divergente",
			fmt.Sprintf("SHA do relatório (%s) diverge do SHA integral alvo (%s)", rel.SHA, shaAlvo), "aguarde relatório do SHA atual")
	}
	if rel.PRURL != "" && canonicalizarPRLocal(rel.PRURL) != prCanon {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("pr_divergente_relatorio", "PR do relatório diverge da entrega", "")
	}
	if rel.Rodada != opts.Rodada {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("rodada_divergente",
			fmt.Sprintf("rodada do relatório (%d) diverge da rodada esperada (%d)", rel.Rodada, opts.Rodada), "")
	}

	// 2. Confere PR aberta e head atual na forja (B7: erro de forja bloqueia!).
	prForja, ferr := ad.Forja.ConsultarPR(ctx, prCanon)
	if ferr != nil {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("forja_indisponivel",
			fmt.Sprintf("não foi possível consultar PR %s na forja: %v", prCanon, ferr), "verifique acesso à forja")
	}
	if prForja.PRURL != "" && !strings.EqualFold(canonicalizarPRLocal(prForja.PRURL), prCanon) {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("pr_divergente_forja",
			fmt.Sprintf("forja retornou PR %s, esperado %s", prForja.PRURL, prCanon), "")
	}
	if prForja.Estado != "open" {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("pr_nao_aberta",
			fmt.Sprintf("PR %s está %q na forja (esperado open)", prCanon, prForja.Estado), "")
	}
	if !validarSHA40(prForja.HeadSHA) || !strings.EqualFold(prForja.HeadSHA, shaAlvo) {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("sha_alterado",
			fmt.Sprintf("head atual da PR é %q, diferente do SHA do relatório %s", prForja.HeadSHA, shaAlvo),
			"revalide a entrega/revisão no SHA atual da PR")
	}

	// 3. Valida coerência e completude do relatório (B5: parecer de revisão deve ser completo e vinculado ao produtor!).
	verRel := strings.ToLower(strings.TrimSpace(rel.Veredito))
	verFlag := strings.ToLower(strings.TrimSpace(opts.VereditoExplicito))
	if origem == "revisao" {
		// S2 (R5 da #149): parecer de revisão defeituoso (veredito truncado, ambíguo, contagens
		// divergentes) nunca é aplicado; flag e relatório são comparados na forma da transição
		// ("com_achados" e "devolvida" são o mesmo resultado).
		if rel.ParecerErro != "" {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("parecer_revisao_invalido",
				fmt.Sprintf("parecer de revisão inaplicável: %s", rel.ParecerErro),
				"corrija o relatório do revisor (veredito único e contagens coerentes) antes da transição")
		}
		if v, ok := central.VereditoTransicaoRevisao(verFlag); ok {
			verFlag = v
		}
	}
	if verRel != "" && verFlag != "" && verRel != verFlag {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("relatorio_contraditorio",
			fmt.Sprintf("flag --veredito=%q contradiz o veredito %q declarado no relatório", verFlag, verRel),
			"nunca substitua o parecer do relatório por flags")
	}
	veredito := verRel
	if origem == "implementacao" {
		if veredito == "" {
			veredito = verFlag
		}
		if veredito == "bloqueada" || veredito == "falhou" || veredito == "devolvida" {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("entrega_nao_elegivel_revisao",
				fmt.Sprintf("relatório de implementação declara veredito %q e não pode ser encaminhado à revisão", veredito),
				"corrija o bloqueio ou falha antes de iniciar revisão")
		}
		if veredito == "" {
			veredito = "entregue"
		}
	}
	if origem == "revisao" {
		// B5: flags NUNCA suprem veredito ou achados ausentes no parecer de revisão!
		if verRel == "" {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("veredito_ausente_no_relatorio",
				"relatório de revisão não declara veredito explícito; flags não podem suprir parecer incompleto",
				"grave o veredito explícito no relatório do revisor antes de registrar a revisão")
		}
		if veredito != "aprovada" && veredito != "devolvida" && veredito != "bloqueada" && veredito != "falhou" {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("veredito_ausente_ou_invalido",
				fmt.Sprintf("relatório de revisão sem veredito explícito válido (%q); relatório válido sozinho não aprova", veredito),
				"informe veredito explícito (aprovada, devolvida, bloqueada ou falhou)")
		}
		if rel.Achados == nil {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("achados_ausentes_no_relatorio",
				"relatório de revisão não declara contagem explícita de achados (inclusive 0); flags não podem suprir parecer incompleto",
				"grave os achados explícitos no relatório do revisor")
		}
		if opts.ReservaProdutoraID == nil || *opts.ReservaProdutoraID <= 0 {
			return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("reserva_produtora_ausente",
				"transição de revisão exige reserva produtora vinculada à tentativa",
				"informe --reserva e --geracao da tentativa que produziu o parecer")
		}
	}

	if rel.Achados != nil && opts.AchadosContagem != nil && *rel.Achados != *opts.AchadosContagem {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("relatorio_contraditorio",
			fmt.Sprintf("flag --achados (%+v) contradiz os achados declarados no relatório (%+v)", *opts.AchadosContagem, *rel.Achados),
			"preserve a contagem real do parecer")
	}
	achCont := rel.Achados
	if achCont == nil && origem != "revisao" {
		achCont = opts.AchadosContagem
	}

	coordNome := ""
	if coord != nil {
		coordNome = coord.Nome
	}
	titular := strings.TrimSpace(opts.TitularExecucao)
	if titular == "" {
		titular = novoTitular(coordNome)
	}
	// B5: preserva a versão real do relatório (ex.: v3) e recusa divergência com --versao explícita.
	if rel.VersaoEntrega > 0 && opts.VersaoEntrega > 0 && rel.VersaoEntrega != opts.VersaoEntrega {
		return ResultadoTransicaoLocal{Relatorio: rel}, erroConflito("versao_divergente",
			fmt.Sprintf("versão informada (%d) diverge da versão do relatório (%d)", opts.VersaoEntrega, rel.VersaoEntrega),
			"omita --versao ou alinhe com a versão do relatório")
	}
	versao := opts.VersaoEntrega
	if rel.VersaoEntrega > 0 {
		versao = rel.VersaoEntrega
	}
	if versao < 1 {
		versao = 1
	}

	// Monta NovaRevisao para persistência ATÔMICA em IniciarTransicao ENQUANTO a reserva está vigente!
	var novaRev *central.NovaRevisao
	if origem == "revisao" {
		shaCopy := shaAlvo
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

	// 4. Inicia a transição atomicamente na Central (valida reserva/geração e persiste revisão com reserva vigente!).
	initRes, err := st.IniciarTransicao(ctx, coord, opts.US, central.PedidoIniciarTransicao{
		Ciclo:                   opts.Ciclo,
		Rodada:                  opts.Rodada,
		OrigemEtapa:             origem,
		PRURL:                   prCanon,
		SHA:                     shaAlvo,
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
	// A recuperação reutiliza o titular persistido, mesmo quando a CLI gerou
	// outro identificador de processo para esta chamada.
	if initRes.Reaproveitada && strings.TrimSpace(opts.TitularExecucao) == "" {
		titular = tr.TitularExecucao
	}
	out := ResultadoTransicaoLocal{
		Transicao:       tr,
		Reaproveitada:   initRes.Reaproveitada,
		EstadoFinal:     tr.Estado,
		Relatorio:       rel,
		ReservaLiberada: tr.ReservaLiberada,
	}

	// 5. Registra telemetria de disponibilidade/fim ANTES de tentar sucessor (C4.1 / C5 / B8).
	// B8: usa SEMPRE a origem durável salva na transição (tr.RelatorioDisponivelEm) para que republicação
	// dos mesmos bytes com mtime posterior não desloque a espera real da #436!
	origemMarco := ""
	if tr.RelatorioDisponivelEm != nil {
		origemMarco = strings.TrimSpace(*tr.RelatorioDisponivelEm)
	}
	if origemMarco == "" {
		origemMarco = rel.ObservadoEm
	}
	rod := opts.Rodada
	if origem == "implementacao" {
		pap := "implementacao"
		if _, terr := st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "relatorio_disponivel",
			Chave:      "relatorio_disponivel:" + tr.ChaveIdempotente,
			OrigemEm:   strPtrLocal(origemMarco),
			Rodada:     &rod,
			Papel:      &pap,
			Observacao: strPtrLocal("orq_despacho_transicao"),
		}); terr != nil {
			return out, terr
		}
	} else {
		pap := "revisao"
		if _, terr := st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "revisao_fim",
			Chave:      "revisao_fim:" + tr.ChaveIdempotente,
			OrigemEm:   strPtrLocal(origemMarco),
			Rodada:     &rod,
			Papel:      &pap,
			Observacao: strPtrLocal("orq_despacho_transicao"),
		}); terr != nil {
			return out, terr
		}
	}

	// 6. B6: Libera a reserva produtora SOMENTE com prova fresca, bem-sucedida e do MESMO agente/pane via Herdr!
	if !opts.ManterReservaProdutora && !tr.ReservaLiberada && opts.ReservaProdutoraID != nil && *opts.ReservaProdutoraID > 0 {
		// B6 (R5): a ociosidade só vale para a sessão vinculada à tentativa produtora. Recupera o vínculo
		// (agente, pane e sessão) do despacho_execucao da reserva produtora e exige que a observação o repita.
		vinc, vincErr := vinculoProdutor(ctx, st, coord, opts.US, origem, opts.Rodada, *opts.ReservaProdutoraID)
		agenteProd := strings.TrimSpace(opts.AgenteProdutor)
		paneProd := strings.TrimSpace(opts.PaneProdutor)
		vinculoOK := vincErr == nil
		if vinculoOK && vinc.encontrado {
			if vinc.agente != "" {
				if agenteProd != "" && agenteProd != vinc.agente {
					vinculoOK = false
				}
				agenteProd = vinc.agente
			}
			if vinc.pane != "" {
				if paneProd != "" && paneProd != vinc.pane {
					vinculoOK = false
				}
				paneProd = vinc.pane
			}
		}
		if vinculoOK && ad.Herdr != nil && agenteProd != "" {
			adProd := adaptadoresIsoladosHC(ad)
			if hcProd, ok := adProd.Herdr.(*ExecHerdrCore); ok && hcProd != nil && strings.TrimSpace(vinc.sessao) != "" {
				if hcProd.LabelsBase == nil {
					hcProd.LabelsBase = map[string]string{}
				}
				hcProd.LabelsBase["orq.tentativa_id"] = strings.TrimSpace(vinc.sessao)
			}
			est, eerr := adProd.Herdr.EstadoAgente(ctx, agenteProd)
			filhos, ferr := adProd.Herdr.FilhosAgente(ctx, agenteProd)
			ocioso := false
			if eerr == nil && ferr == nil {
				ocioso, _ = validarOciosidadeProdutor(est, filhos, agenteProd, paneProd, vinc.sessao)
			}
			if ocioso {
				var paneVerif *central.PaneVerificado
				paneAlvo := est.Pane
				if paneAlvo == "" {
					paneAlvo = paneProd
				}
				if paneAlvo != "" {
					paneVerif = &central.PaneVerificado{
						PaneID:       paneAlvo,
						Status:       est.Estado,
						VerificadoEm: ad.agora().Format(time.RFC3339Nano),
					}
				}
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
					if trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
						ID: tr.ID, TitularExecucao: titular, ReservaLiberada: &lib,
					}); uerr == nil {
						tr = trUpd
					}
					out.Transicao = tr
					out.ReservaLiberada = true
				}
			}
		}
	}

	// B7/B6: Em TransicaoAguardandoMergeHumano, só retorna cedo se projeção E Draft (quando autorizado) já concluíram!
	if tr.Estado == central.TransicaoConcluida {
		return out, nil
	}
	if tr.Estado == central.TransicaoAguardandoMergeHumano {
		precisaDraft := prForja.Draft && opts.AutorizacaoTirarDraft && !opts.PrecondicaoPendente && !tr.DraftRemovido
		if tr.AprovacaoProjetada && !precisaDraft {
			out.AguardandoMerge = true
			return out, nil
		}
		// Retoma apenas a etapa pendente (projeção local ou retirada de Draft) sem repetir aprovação!
		return retomarPosAprovacao(ctx, st, coord, ad, opts, tr, out, prForja, prCanon, shaAlvo, titular)
	}

	// --- Caminho A: Entrega do Executor -> Revisão Independente (lacuna #436) ---
	if origem == "implementacao" {
		return conduzirEntregaParaRevisao(ctx, st, coord, ad, opts, tr, out, prCanon, shaAlvo, titular)
	}

	// --- Caminho B: Resultado da Revisão -> Aprovação / Correção / Recorrência / Decisão ---
	return conduzirPosRevisao(ctx, st, coord, ad, opts, tr, out, &prForja, prCanon, shaAlvo, veredito, achCont, titular)
}

type vinculoTentativaProdutora struct {
	encontrado bool
	agente     string
	pane       string
	sessao     string
}

// vinculoProdutor recupera o vínculo comprovado (agente, pane e sessão) da tentativa que produziu o
// relatório, pelo despacho_execucao ligado à reserva produtora (B6). Sem despacho registrado (fluxo
// legado), devolve encontrado=false e a liberação segue as observações informadas.
func vinculoProdutor(ctx context.Context, st api.Central, coord *central.Coordenador, u refs.US, papel string, rodada int, reservaID int64) (vinculoTentativaProdutora, error) {
	lista, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{US: &u, Rodada: rodada, Papel: papel})
	if err != nil {
		return vinculoTentativaProdutora{}, err
	}
	for _, d := range lista {
		if d.ReservaID == nil || *d.ReservaID != reservaID {
			continue
		}
		v := vinculoTentativaProdutora{encontrado: true}
		if d.AgenteNome != nil {
			v.agente = strings.TrimSpace(*d.AgenteNome)
		}
		if d.PaneID != nil {
			v.pane = strings.TrimSpace(*d.PaneID)
		}
		if d.SessaoID != nil {
			v.sessao = strings.TrimSpace(*d.SessaoID)
		}
		return v, nil
	}
	return vinculoTentativaProdutora{}, nil
}

// confirmarCIAtualNaForja reconsulta a forja imediatamente antes de um efeito (aprovação, projeção
// em recursos.json ou retirada de Draft), garantindo PR aberta, head SHA integral, CI fresca verde e Sonar OK (B7).
func confirmarCIAtualNaForja(ctx context.Context, ad Adaptadores, prCanon, shaAlvo string) (EstadoPRForja, bool, string) {
	if ad.Forja == nil {
		return EstadoPRForja{}, false, "forja_indisponivel_para_ci"
	}
	prAtual, ferr := ad.Forja.ConsultarPR(ctx, prCanon)
	if ferr != nil {
		return prAtual, false, "forja_indisponivel_para_ci"
	}
	if prAtual.Erro != "" {
		return prAtual, false, "forja_indisponivel_para_ci"
	}
	if prAtual.PRURL != "" && !strings.EqualFold(canonicalizarPRLocal(prAtual.PRURL), prCanon) {
		return prAtual, false, "pr_divergente_forja"
	}
	if prAtual.Estado != "open" {
		return prAtual, false, "pr_nao_aberta"
	}
	if !validarSHA40(prAtual.HeadSHA) || !strings.EqualFold(prAtual.HeadSHA, shaAlvo) {
		return prAtual, false, "sha_alterado"
	}
	if !observacaoCIFresca(prAtual.ObservadoEm, ad.agora()) {
		return prAtual, false, "ci_observacao_vencida_ou_ausente"
	}
	if !validarSHA40(prAtual.CISHA) || !strings.EqualFold(prAtual.CISHA, shaAlvo) {
		return prAtual, false, "ci_de_outro_sha"
	}
	if !prAtual.CIVerde || (prAtual.ExigeSonar && !prAtual.SonarOK) {
		return prAtual, false, "aguardando_ci_no_sha_atual"
	}
	return prAtual, true, ""
}

func retomarPosAprovacao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, prForja EstadoPRForja, prCanon, shaAlvo, titular string) (ResultadoTransicaoLocal, error) {
	proj := tr.AprovacaoProjetada
	ciOK := true
	motCI := ""
	// B7: revalida CI atual na forja imediatamente ANTES de projetar em recursos.json (inclusive em replay)!
	if !proj && opts.RaizesLimpeza.Trabalho != "" && opts.RaizesLimpeza.Tmp != "" {
		prAtual, okProj, motProj := confirmarCIAtualNaForja(ctx, ad, prCanon, shaAlvo)
		if okProj {
			prForja = prAtual
			if gerr := atualizarRecursosPreservando(opts.RaizesLimpeza, opts.US, nil, "", strings.TrimSpace(opts.PRURL), shaAlvo); gerr == nil {
				proj = true
			}
		} else {
			ciOK = false
			motCI = motProj
		}
	}
	draftRemovido := tr.DraftRemovido || !prForja.Draft
	// B7: revalida CI atual na forja imediatamente ANTES de retirar Draft (inclusive em replay)!
	if prForja.Draft && opts.AutorizacaoTirarDraft && !opts.PrecondicaoPendente && ad.Forja != nil {
		prAtual, okDraft, motDraft := confirmarCIAtualNaForja(ctx, ad, prCanon, shaAlvo)
		if okDraft {
			prForja = prAtual
			if !prForja.Draft {
				draftRemovido = true
			} else if terr := ad.Forja.TirarDraft(ctx, prCanon, shaAlvo); terr == nil {
				if prPos, ferr := ad.Forja.ConsultarPR(ctx, prCanon); ferr == nil && !prPos.Draft && strings.EqualFold(prPos.HeadSHA, shaAlvo) {
					draftRemovido = true
				}
			}
		} else {
			ciOK = false
			motCI = motDraft
		}
	}
	mot := "aprovada_com_ci_no_sha_merge_humano_obrigatorio"
	if !ciOK && motCI != "" {
		mot = motCI
	} else if !draftRemovido {
		mot = "aprovada_em_draft_aguardando_retirada"
	}
	trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoMergeHumano,
		AprovacaoProjetada: &proj, DraftRemovido: &draftRemovido, Motivo: &mot,
	})
	if uerr != nil {
		return out, uerr
	}
	out.Transicao = trUpd
	out.EstadoFinal = trUpd.Estado
	out.AguardandoMerge = true
	out.Motivo = mot
	return out, nil
}

func escopoDaOnda(ctx context.Context, st api.Central, ondaID int64) string {
	if o, err := st.VerOnda(ctx, ondaID); err == nil && strings.TrimSpace(o.AutorizacaoAte) != "" {
		return strings.TrimSpace(o.AutorizacaoAte)
	}
	return "mr-pronta"
}

func conduzirEntregaParaRevisao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, prCanon, shaAlvo, titular string) (ResultadoTransicaoLocal, error) {
	// B8: localiza sucessor já vinculado (por DespachoSucessorID ou por TransicaoOrigemID == tr.ID).
	// Se já foi enviado, retoma a gravação idempotente de revisao_inicio (com a hora original) e conclui a transição na Store!
	titularSucessor := titular
	if lista, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{
		US: &opts.US, Ciclo: tr.Ciclo, Rodada: opts.Rodada, Papel: "revisao",
	}); err == nil {
		for _, d := range lista {
			ehSucessor := (tr.DespachoSucessorID != nil && d.ID == *tr.DespachoSucessorID) ||
				(d.TransicaoOrigemID != nil && *d.TransicaoOrigemID == tr.ID)
			if !ehSucessor {
				continue
			}
			if d.Estado == central.DespachoEnviado || d.Estado == central.DespachoConcluido {
				origemEm := d.AtualizadoEm
				if d.EnviadoEm != nil && strings.TrimSpace(*d.EnviadoEm) != "" {
					origemEm = *d.EnviadoEm
				}
				dest := "revisao"
				rod := opts.Rodada
				pap := "revisao"
				if _, terr := st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
					Tipo:       "revisao_inicio",
					Chave:      "revisao_inicio:" + tr.ChaveIdempotente,
					OrigemEm:   strPtrLocal(origemEm),
					Rodada:     &rod,
					Papel:      &pap,
					Observacao: strPtrLocal("orq_despacho_transicao"),
				}); terr != nil {
					return out, terr
				}
				sucID := d.ID
				trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
					ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
					Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
				})
				if uerr != nil {
					return out, uerr
				}
				out.Transicao = trUpd
				out.EstadoFinal = trUpd.Estado
				return out, nil
			}
			titularSucessor = d.TitularExecucao
			break
		}
	}
	estacionar := func(mot string, causa error) (ResultadoTransicaoLocal, error) {
		atual, e := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot})
		if e != nil {
			return out, e
		}
		out.Transicao = atual
		out.EstadoFinal = atual.Estado
		out.Motivo = mot
		return out, causa
	}
	m, e := st.ConsultarValidacaoVariantes(ctx, coord, opts.US, central.AlvoVariantes{Ciclo: tr.Ciclo, Rodada: tr.Rodada, PRURL: tr.PRURL, SHA: tr.SHA, VersaoEntrega: tr.VersaoEntrega})
	if e != nil {
		return out, e
	}
	if b := m.Bloqueio(); b != nil {
		return estacionar(b.Codigo, erroConflito(b.Codigo, b.Causa, b.Recovery))
	}
	if ad.Seletor == nil {
		mot := "seletor_indisponivel"
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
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

	// B4: propaga --escopo-autorizacao real da onda para o seletor!
	escopoOnda := escopoDaOnda(ctx, st, tr.OndaID)
	contratoRev, _, serr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:        opts.ConfigOrquestrador,
		Papel:             "revisao",
		Onda:              fmt.Sprintf("%d", tr.OndaID),
		Projeto:           opts.US.Projeto,
		US:                opts.US.Chave(),
		Rodada:            opts.Rodada,
		Base:              opts.BranchBase,
		SHA:               shaAlvo,
		EscopoAutorizacao: escopoOnda,
		ExecutorModelos:   execModelos,
		ExecutorFamilias:  execFamilias,
		CotasEsgotadas:    opts.CotasEsgotadas,
		Indisponiveis:     opts.Indisponiveis,
	})
	if serr != nil || contratoRev.Escolhido == nil || contratoRev.Status == "sem_candidato_elegivel" {
		mot := "revisao_pendente_sem_familia_distinta"
		if serr != nil {
			mot = fmt.Sprintf("revisao_pendente: %v", serr)
		}
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}

	// Verifica dupla barreira de família: revisor não pode pertencer à família de NENHUM executor do delta!
	for _, fam := range execFamilias {
		if fam != "" && strings.EqualFold(fam, contratoRev.Escolhido.Familia) {
			mot := fmt.Sprintf("familia_conflitante:%s", contratoRev.Escolhido.Familia)
			trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
			})
			if erroTransicao != nil {
				return out, erroTransicao
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			out.Motivo = mot
			return out, erroConflito("familia_conflitante", "revisor selecionado pertence à mesma família de executor do delta", "")
		}
	}

	trID := tr.ID
	agenteRev := fmt.Sprintf("tg-%d_revisor", opts.US.Ref)
	rotuloRev := fmt.Sprintf("TG-%d_Revisor", opts.US.Ref)
	sucRes, derr := ExecutarDespacho(ctx, st, coord, adaptadoresIsoladosHC(ad), OpcoesExecutar{
		US:                opts.US,
		OndaID:            tr.OndaID,
		OndaNome:          opts.OndaNome,
		Ciclo:             &tr.Ciclo,
		Rodada:            opts.Rodada,
		Papel:             "revisao",
		Tentativa:         1,
		VersaoEntrega:     tr.VersaoEntrega,
		PRURL:             prCanon,
		SHA:               shaAlvo,
		Contrato:          contratoRev,
		TransicaoOrigemID: &trID,
		TitularExecucao:   titularSucessor,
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
		ModeloObservado:   opts.ModeloObservadoSucessor,
		EsforcoObservado:  opts.EsforcoObservadoSucessor,
		CatalogoAgy:       opts.CatalogoAgy,
		VersaoAgy:         opts.VersaoAgy,
		RaizesLimpeza:     opts.RaizesLimpeza,
		GlabConfigDir:     opts.GlabConfigDirSucessor,
		ItensAplicados:    opts.ItensAplicados,
	})
	if derr != nil {
		if mot := motivoRecusaRevisao(derr); mot != "" {
			return estacionar(mot, derr)
		}
		if eConflito(derr, central.CodigoCapacidadeEsgotada) || eConflito(derr, central.CodigoWorktreeOcupado) {
			mot := derr.Error()
			trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
			})
			if uerr != nil {
				return out, uerr
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			out.Motivo = mot
			return out, nil
		}
		return out, derr
	}
	// B8: só marca transição como concluída após envio efetivamente confirmado!
	if !sucRes.PromptEnviado {
		mot := "sucessor_sem_envio_confirmado"
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, erroConflito(mot, "despacho do revisor não confirmou entrega do prompt", "")
	}
	out.Sucessor = &sucRes
	sucID := sucRes.Execucao.ID
	dest := "revisao"
	// Vincula o sucessor na transição antes de gravar telemetria para facilitar retomada se a telemetria falhar (B8).
	if trVinc, verr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest, DespachoSucessorID: &sucID,
	}); verr == nil {
		tr = trVinc
		out.Transicao = trVinc
	}
	origemEm := ad.agora().Format(time.RFC3339)
	if sucRes.Execucao.EnviadoEm != nil && strings.TrimSpace(*sucRes.Execucao.EnviadoEm) != "" {
		origemEm = *sucRes.Execucao.EnviadoEm
	}
	rod := opts.Rodada
	pap := "revisao"
	if _, terr := st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
		Tipo:       "revisao_inicio",
		Chave:      "revisao_inicio:" + tr.ChaveIdempotente,
		OrigemEm:   strPtrLocal(origemEm),
		Rodada:     &rod,
		Papel:      &pap,
		Observacao: strPtrLocal("orq_despacho_transicao"),
	}); terr != nil {
		return out, terr
	}
	trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
		Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
	})
	if uerr != nil {
		return out, uerr
	}
	out.Transicao = trUpd
	out.EstadoFinal = trUpd.Estado
	return out, nil
}

func observacaoCIFresca(obsEm string, agora time.Time) bool {
	s := strings.TrimSpace(obsEm)
	if s == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		ts, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return false
		}
	}
	if ts.After(agora.Add(1 * time.Minute)) {
		return false
	}
	return agora.Sub(ts) <= central.PrazoVencidoCI
}

func conduzirPosRevisao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, estadoPR *EstadoPRForja, prCanon, shaAlvo, veredito string, achCont *central.AchadosRevisao, titular string) (ResultadoTransicaoLocal, error) {
	// 1. S4: Registra achados estruturados separando claramente natureza técnica de decisão humana!
	// Inclui "corrigir_caso" (retornado pela Store) na tabela de prioridade para não silenciar ação técnica em caso misto.
	acaoTecnica := ""
	temDecisaoHumana := false
	prioridadeTecnica := map[string]int{
		"corrigir":                   1,
		"corrigir_caso":              1,
		"corrigir_classe_com_matriz": 2,
		"redesenhar_tecnico":         3,
		"trocar_executor":            4,
		"escalar_tecnico":            4,
		"bloquear_impedimento":       5,
	}
	var classesEscaladas []string
	for _, ach := range opts.AchadosLista {
		sha := shaAlvo
		nat := ach.Natureza
		if nat == "" {
			nat = central.NaturezaRecorrenciaTecnica
		}
		req := central.NovoAchadoRevisao{
			Ciclo:         &tr.Ciclo,
			Rodada:        opts.Rodada,
			PRURL:         prCanon,
			ClasseCausa:   ach.ClasseCausa,
			Severidade:    ach.Severidade,
			Variante:      ach.Variante,
			SHA:           &sha,
			Natureza:      nat,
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
		if nat == central.NaturezaRecorrenciaHumana {
			req.AbrirDecisaoImediata = true
		}
		rAch, err := st.RegistrarAchadoRevisao(ctx, coord, opts.US, req)
		if err != nil {
			return out, err
		}
		if rAch.Avaliacao.Natureza == central.NaturezaRecorrenciaHumana || rAch.Avaliacao.Acao == "decisao_humana" {
			temDecisaoHumana = true
			continue
		}
		if rAch.Avaliacao.Acao == "escalar_tecnico" || rAch.Avaliacao.Acao == "trocar_executor" {
			classesEscaladas = append(classesEscaladas, ach.ClasseCausa)
		}
		if prioridadeTecnica[rAch.Avaliacao.Acao] > prioridadeTecnica[acaoTecnica] {
			acaoTecnica = rAch.Avaliacao.Acao
		}
	}
	// S4: reconsulta o conjunto atualizado de episódios e avaliações (inclusive classes tardias e impedimentos!)
	// antes de reutilizar uma intervenção técnica registrada na rodada.
	intervencaoRegistrada := false
	bloqueioTardio := ""
	if veredito != "aprovada" {
		if rec, rerr := st.ConsultarRecorrencia(ctx, coord, central.FiltroRecorrencia{
			US: &opts.US, Ciclo: tr.Ciclo, PRURL: prCanon,
		}); rerr == nil {
			classesInterv := map[string]bool{}
			for _, dec := range rec.Decisoes {
				if (dec.Estagio == central.EstagioAnaliseIndependente || dec.Estagio == central.EstagioTrocaExecutor) &&
					dec.RodadaEscaladaTecnica != nil && *dec.RodadaEscaladaTecnica == opts.Rodada {
					intervencaoRegistrada = true
					classesInterv[dec.ClasseCausa] = true
					classesEscaladas = append(classesEscaladas, dec.ClasseCausa)
				} else if dec.Estagio == central.EstagioImpedido {
					bloqueioTardio = "bloquear_impedimento"
				} else if dec.Estagio == central.EstagioRedesenhoTecnico && bloqueioTardio == "" {
					bloqueioTardio = "trocar_executor"
				}
			}
			for _, av := range rec.Avaliacoes {
				if av.Natureza == central.NaturezaRecorrenciaHumana {
					continue
				}
				if av.Acao == "bloquear_impedimento" {
					bloqueioTardio = "bloquear_impedimento"
				} else if (av.Acao == "redesenhar_tecnico" || av.Acao == "trocar_executor") && !classesInterv[av.ClasseCausa] && bloqueioTardio == "" {
					bloqueioTardio = av.Acao
				}
			}
		}
		if bloqueioTardio == "bloquear_impedimento" {
			acaoTecnica = "bloquear_impedimento"
		} else if bloqueioTardio == "trocar_executor" || bloqueioTardio == "redesenhar_tecnico" {
			acaoTecnica = bloqueioTardio
		} else if intervencaoRegistrada && acaoTecnica != "bloquear_impedimento" {
			acaoTecnica = "escalar_tecnico"
		}
	}
	out.AcaoRecorrencia = acaoTecnica
	out.TemDecisaoHumana = temDecisaoHumana

	// 2. Caso APROVADA: exige zero Bloqueante/Sério, parecer válido, PR aberta e CI fresca verde no SHA integral atual!
	if veredito == "aprovada" {
		if achCont != nil && (achCont.Bloqueante > 0 || achCont.Serio > 0) {
			mot := "aprovacao_incompativel_com_achados_abertos"
			trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
			})
			if erroTransicao != nil {
				return out, erroTransicao
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			return out, erroConflito(mot, "revisão aprovada não pode ter achados Bloqueante ou Sério", "")
		}
		// B7: reconsulta a forja IMEDIATAMENTE ANTES de AprovarPR (nunca confia na fotografia anterior à telemetria)!
		prAtual, ciOK, motCI := confirmarCIAtualNaForja(ctx, ad, prCanon, shaAlvo)
		if !ciOK {
			trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoCI, Motivo: &motCI,
			})
			if uerr != nil {
				return out, uerr
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			out.Motivo = motCI
			return out, nil
		}
		// Aprova PR na Central e verifica ReplayIgnorado ANTES de projetar em recursos.json ou tirar Draft (B7)!
		verAp := tr.VersaoEntrega
		ap, err := st.AprovarPR(ctx, coord, opts.US, central.AprovacaoPR{
			Ciclo:  &tr.Ciclo,
			Rodada: opts.Rodada,
			Versao: &verAp,
			PRURL:  prCanon,
			SHA:    shaAlvo,
			Modelo: strPtrLocal(opts.ModeloProdutor),
		})
		if err != nil {
			return out, err
		}
		if ap.ReplayIgnorado || !strings.EqualFold(ap.SHA, shaAlvo) {
			mot := "aprovacao_replay_ignorado_ou_sha_divergente"
			trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
			})
			if erroTransicao != nil {
				return out, erroTransicao
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			out.Motivo = mot
			return out, erroConflito(mot, "aprovação retornou replay ignorado ou SHA divergente; projeção e retirada de Draft bloqueadas", "")
		}
		out.AprovacaoPR = &ap
		return retomarPosAprovacao(ctx, st, coord, ad, opts, tr, out, prAtual, prCanon, shaAlvo, titular)
	}

	// 3. Caso DEVOLVIDA / BLOQUEADA / FALHOU: encaminha conforme decisão da Central.
	if temDecisaoHumana && acaoTecnica == "" {
		mot := "aguardando_decisao_humana_por_item"
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoDecisao, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}

	switch acaoTecnica {
	case "redesenhar_tecnico":
		mot := "redesenho_tecnico_obrigatorio"
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoRedesenho, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	case "bloquear_impedimento":
		mot := "impedimento_tecnico_pos_escalada"
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	case "escalar_tecnico", "trocar_executor":
		// S4: Primeira troca técnica automática de executor preservando famílias de TODOS os executores + revisor!
		return conduzirPrimeiraTrocaTecnica(ctx, st, coord, ad, opts, tr, out, prCanon, shaAlvo, classesEscaladas, intervencaoRegistrada, titular)
	}

	// Devolução normal (1ª ou 2ª ocorrência): dispara correção r+1 se autorizado e seletor configurado.
	if veredito == "devolvida" && opts.ModoAutonomo && ad.Seletor != nil && opts.ConfigOrquestrador != "" {
		escopoOnda := escopoDaOnda(ctx, st, tr.OndaID)
		contratoCorr, _, serr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
			ConfigPath:        opts.ConfigOrquestrador,
			Papel:             "implementacao",
			Onda:              fmt.Sprintf("%d", tr.OndaID),
			Projeto:           opts.US.Projeto,
			US:                opts.US.Chave(),
			Rodada:            opts.Rodada + 1,
			Base:              opts.BranchBase,
			EscopoAutorizacao: escopoOnda,
			CotasEsgotadas:    opts.CotasEsgotadas,
			Indisponiveis:     opts.Indisponiveis,
		})
		if serr == nil && contratoCorr.Escolhido != nil {
			trID := tr.ID
			agenteExec := fmt.Sprintf("tg-%d_executor", opts.US.Ref)
			rotuloExec := fmt.Sprintf("TG-%d_Executor", opts.US.Ref)
			sucRes, derr := ExecutarDespacho(ctx, st, coord, adaptadoresIsoladosHC(ad), OpcoesExecutar{
				US:                opts.US,
				OndaID:            tr.OndaID,
				OndaNome:          opts.OndaNome,
				Ciclo:             &tr.Ciclo,
				Rodada:            opts.Rodada + 1,
				Papel:             "implementacao",
				Tentativa:         1,
				VersaoEntrega:     1,
				PRURL:             prCanon,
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
				ModeloObservado:   opts.ModeloObservadoSucessor,
				EsforcoObservado:  opts.EsforcoObservadoSucessor,
				CatalogoAgy:       opts.CatalogoAgy,
				VersaoAgy:         opts.VersaoAgy,
				RaizesLimpeza:     opts.RaizesLimpeza,
				GlabConfigDir:     opts.GlabConfigDirSucessor,
				ItensAplicados:    opts.ItensAplicados,
			})
			if derr == nil && sucRes.PromptEnviado {
				out.Sucessor = &sucRes
				sucID := sucRes.Execucao.ID
				dest := "correcao"
				trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
					ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
					Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
				})
				if uerr != nil {
					return out, uerr
				}
				out.Transicao = trUpd
				out.EstadoFinal = trUpd.Estado
				return out, nil
			}
		}
	}

	dest := "aguardando_correcao"
	trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest, Estado: central.TransicaoAguardandoSucessor,
	})
	if uerr != nil {
		return out, uerr
	}
	out.Transicao = trUpd
	out.EstadoFinal = trUpd.Estado
	return out, nil
}

// conduzirPrimeiraTrocaTecnica executa a política de primeira troca técnica de executor (S4):
// exige análise independente comprovada (causa, efeito e controles; nunca fabricada), seleciona substituto
// com --risco recorrencia-tecnica excluindo famílias usadas, pré-valida existência de revisor de família
// distinta de TODOS os executores (anteriores + substituto), registra ou reutiliza a intervenção técnica
// na Central e despacha a tentativa única.
func conduzirPrimeiraTrocaTecnica(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesTransicao, tr central.TransicaoExecucao, out ResultadoTransicaoLocal, prCanon, shaAlvo string, classes []string, intervencaoRegistrada bool, titular string) (ResultadoTransicaoLocal, error) {
	if ad.Seletor == nil || opts.ConfigOrquestrador == "" {
		mot := "escalada_tecnica_sem_seletor"
		trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		if erroTransicao != nil {
			return out, erroTransicao
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}
	// S4: exige análise independente comprovada com causa, efeito e controles verificáveis (recusa textos genéricos como "ok")!
	analise := strings.TrimSpace(opts.AnaliseIndependente)
	if !intervencaoRegistrada {
		if errAn := validarAnaliseIndependente(analise); errAn != nil {
			mot := "analise_independente_ausente"
			if analise != "" {
				mot = "analise_independente_incompleta"
			}
			trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
				ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoRedesenho, Motivo: &mot,
			})
			if uerr != nil {
				return out, uerr
			}
			out.Transicao = trUpd
			out.EstadoFinal = trUpd.Estado
			out.Motivo = mot
			return out, erroConflito(mot, errAn.Error(),
				"forneça análise independente estruturada com causa, efeito e controles verificáveis via --analise-independente")
		}
	}
	execModelos := append([]string(nil), opts.ExecutoresDeltaModelos...)
	execFamilias := append([]string(nil), opts.ExecutoresDeltaFamilias...)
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
	escopoOnda := escopoDaOnda(ctx, st, tr.OndaID)
	contratoSub, _, serr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:        opts.ConfigOrquestrador,
		Papel:             "implementacao",
		Risco:             "recorrencia-tecnica",
		Onda:              fmt.Sprintf("%d", tr.OndaID),
		Projeto:           opts.US.Projeto,
		US:                opts.US.Chave(),
		Rodada:            opts.Rodada + 1,
		Base:              opts.BranchBase,
		EscopoAutorizacao: escopoOnda,
		ExecutorModelos:   execModelos,
		ExecutorFamilias:  execFamilias,
		CotasEsgotadas:    opts.CotasEsgotadas,
		Indisponiveis:     opts.Indisponiveis,
	})
	if serr != nil || contratoSub.Escolhido == nil {
		mot := "impedimento_sem_substituto_autorizado"
		trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
		})
		if erroTransicao != nil {
			return out, erroTransicao
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}
	// Pré-valida existência de revisor independente de TODOS os executores (anteriores + substituto)!
	todosModelos := append(append([]string(nil), execModelos...), contratoSub.Escolhido.Modelo)
	todasFamilias := append(append([]string(nil), execFamilias...), contratoSub.Escolhido.Familia)
	contratoRevCheck, _, rerr := ad.Seletor.Selecionar(ctx, PedidoSeletor{
		ConfigPath:        opts.ConfigOrquestrador,
		Papel:             "revisao",
		Onda:              fmt.Sprintf("%d", tr.OndaID),
		Projeto:           opts.US.Projeto,
		US:                opts.US.Chave(),
		Rodada:            opts.Rodada + 1,
		Base:              opts.BranchBase,
		SHA:               shaAlvo,
		EscopoAutorizacao: escopoOnda,
		ExecutorModelos:   todosModelos,
		ExecutorFamilias:  todasFamilias,
		CotasEsgotadas:    opts.CotasEsgotadas,
		Indisponiveis:     opts.Indisponiveis,
		SomenteLeitura:    true,
	})
	if rerr != nil || contratoRevCheck.Escolhido == nil {
		mot := "impedimento_sem_revisor_independente_para_substituto"
		trUpd, erroTransicao := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoImpedida, Motivo: &mot,
		})
		if erroTransicao != nil {
			return out, erroTransicao
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}

	// Registra intervenção na Central somente se ainda não foi registrada nesta rodada (evita repetir orçamento no replay).
	if !intervencaoRegistrada && len(classes) > 0 {
		coordNome := "coordenador"
		if coord != nil && coord.Nome != "" {
			coordNome = coord.Nome
		}
		_, escErr := st.RegistrarEscaladaTecnica(ctx, coord, opts.US, central.EscaladaTecnica{
			Ciclo:            &tr.Ciclo,
			Rodada:           opts.Rodada,
			PRURL:            prCanon,
			Classes:          classes,
			ClassesEsperadas: classes,
			Modo:             "analise_independente",
			Responsavel:      coordNome,
			ProximaAcao:      fmt.Sprintf("primeira troca tecnica para %s (%s) na rodada %d", contratoSub.Escolhido.Modelo, contratoSub.Escolhido.Familia, opts.Rodada+1),
			ResultadoAnalise: analise,
			RevisorFamilia:   contratoRevCheck.Escolhido.Familia,
			FamiliasDelta:    todasFamilias,
		})
		if escErr != nil {
			return out, escErr
		}
	}

	// Se não está em modo autônomo ou sem ambiente Herdr para despachar agora, marca aguardando_sucessor.
	if !opts.ModoAutonomo || ad.Herdr == nil || opts.WorkspaceID == "" {
		mot := fmt.Sprintf("troca_tecnica_registrada:%s", contratoSub.Escolhido.Modelo)
		trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
			ID: tr.ID, TitularExecucao: titular, Estado: central.TransicaoAguardandoSucessor, Motivo: &mot,
		})
		if uerr != nil {
			return out, uerr
		}
		out.Transicao = trUpd
		out.EstadoFinal = trUpd.Estado
		out.Motivo = mot
		return out, nil
	}

	trID := tr.ID
	agenteExec := fmt.Sprintf("tg-%d_executor", opts.US.Ref)
	rotuloExec := fmt.Sprintf("TG-%d_Executor", opts.US.Ref)
	sucRes, derr := ExecutarDespacho(ctx, st, coord, adaptadoresIsoladosHC(ad), OpcoesExecutar{
		US:                opts.US,
		OndaID:            tr.OndaID,
		OndaNome:          opts.OndaNome,
		Ciclo:             &tr.Ciclo,
		Rodada:            opts.Rodada + 1,
		Papel:             "implementacao",
		Tentativa:         1,
		VersaoEntrega:     1,
		PRURL:             prCanon,
		Contrato:          contratoSub,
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
		ModeloObservado:   opts.ModeloObservadoSucessor,
		EsforcoObservado:  opts.EsforcoObservadoSucessor,
		CatalogoAgy:       opts.CatalogoAgy,
		VersaoAgy:         opts.VersaoAgy,
		RaizesLimpeza:     opts.RaizesLimpeza,
		GlabConfigDir:     opts.GlabConfigDirSucessor,
		ItensAplicados:    opts.ItensAplicados,
	})
	if derr != nil {
		return out, derr
	}
	out.Sucessor = &sucRes
	sucID := sucRes.Execucao.ID
	dest := "troca_tecnica_executor"
	trUpd, uerr := st.AtualizarTransicao(ctx, coord, opts.US, central.AtualizacaoTransicao{
		ID: tr.ID, TitularExecucao: titular, DestinoEtapa: &dest,
		Estado: central.TransicaoConcluida, DespachoSucessorID: &sucID,
	})
	if uerr != nil {
		return out, uerr
	}
	out.Transicao = trUpd
	out.EstadoFinal = trUpd.Estado
	return out, nil
}

// adaptadoresIsoladosHC devolve uma cópia de ad com *ExecHerdrCore clonado sem estado
// residual de tentativa/vínculo, impedindo que a consulta do produtor contamine o sucessor
// em qualquer direção da transição (ida, volta ou troca técnica) (C6 R10).
func adaptadoresIsoladosHC(ad Adaptadores) Adaptadores {
	if hcAd, ok := ad.Herdr.(*ExecHerdrCore); ok && hcAd != nil {
		cp := ad
		cp.Herdr = hcAd.ClonarParaDespacho()
		return cp
	}
	return ad
}

// validarAnaliseIndependente exige análise independente estruturada contendo causa, efeito e controles
// verificáveis (conforme references/central.md:77-83), recusando entradas vazias ou genéricas como "ok" (S4).
func validarAnaliseIndependente(texto string) error {
	t := strings.ToLower(strings.TrimSpace(texto))
	if t == "" {
		return fmt.Errorf("primeira troca técnica exige análise independente comprovada (causa, efeito e controles) via --analise-independente")
	}
	temCausa := strings.Contains(t, "causa")
	temEfeito := strings.Contains(t, "efeito") || strings.Contains(t, "impacto")
	temControle := strings.Contains(t, "controle") || strings.Contains(t, "regress") || strings.Contains(t, "prova")
	if len([]rune(t)) < 24 || !temCausa || !temEfeito || !temControle {
		return fmt.Errorf("análise independente incompleta ou genérica: informe explicitamente causa, efeito e controles verificáveis")
	}
	return nil
}
