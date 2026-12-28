package retomar

import (
	"context"
	"fmt"
	"strings"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/relatorio"
)

// Códigos de saída da máquina de estados de retomada (paridade com retomar-worker.sh).
const (
	ExitOK              = 0
	ExitUso             = 2
	ExitTrabalhando     = 10
	ExitBackgroundAtivo = 11
	ExitEsperaDecisao   = 12
	ExitJaEmAndamento   = 13
	ExitImpedimento     = 14
	ExitEnvioIncerto    = 15
)

// Opcoes reúne todos os parâmetros da máquina de estados de retomada exclusiva.
type Opcoes struct {
	Agente              string
	Relatorio           string
	US                  string
	Rodada              int
	Papel               string
	Chave               string
	SHA                 string
	PRURL               string
	InicioEpoch         int64
	Onda                int64
	Despacho            int64
	Reserva             int64
	Geracao             int64
	Pane                string
	Modo                string
	Motivo              string
	FimTestes           string
	MaxTentativas       int
	ReconciliarAnterior bool
	ProvaNaoEnvio       string
	DecisaoHumana       string
	Prompt              string
	TimeoutMS           int
	DryRun              bool
}

// IntervencaoObservada resume a conferência da intervenção existente durante a espera.
type IntervencaoObservada struct {
	PendenciaChave   string `json:"pendencia_chave,omitempty"`
	PaneID           string `json:"pane_id,omitempty"`
	Estado           string `json:"estado,omitempty"`
	SessaoObservada  string `json:"sessao_observada,omitempty"`
	SessaoAbertura   string `json:"sessao_abertura,omitempty"`
	SessaoAtualizada bool   `json:"sessao_atualizada,omitempty"`
	Vigente          bool   `json:"vigente,omitempty"`
	Erro             string `json:"erro,omitempty"`
}

// Resultado é o objeto JSON emitido por `orq us retomar` (paridade com retomar-worker.sh).
type Resultado struct {
	Estado                   string                `json:"estado"`
	Acao                     string                `json:"acao"`
	Resumo                   string                `json:"resumo"`
	Agente                   string                `json:"agente,omitempty"`
	US                       string                `json:"us,omitempty"`
	Chave                    string                `json:"chave,omitempty"`
	DespachoID               int64                 `json:"despacho_id,omitempty"`
	Pane                     string                `json:"pane,omitempty"`
	PaneEsperado             string                `json:"pane_esperado,omitempty"`
	PaneObservado            string                `json:"pane_observado,omitempty"`
	Sessao                   string                `json:"sessao,omitempty"`
	SessaoEsperada           string                `json:"sessao_esperada,omitempty"`
	SessaoObservada          string                `json:"sessao_observada,omitempty"`
	SessaoVigente            *string               `json:"sessao_vigente,omitempty"`
	TemSessaoVigente         bool                  `json:"-"`
	PendenciaChave           string                `json:"pendencia_chave,omitempty"`
	PendenciasAbertas        *int                  `json:"pendencias_abertas,omitempty"`
	Relatorio                *relatorio.Resultado  `json:"relatorio,omitempty"`
	RelatorioMotivo          string                `json:"relatorio_motivo,omitempty"`
	Central                  any                   `json:"central,omitempty"`
	Envio                    *ResultadoPrompt      `json:"envio,omitempty"`
	Filhos                   []ProcessoFilho       `json:"filhos,omitempty"`
	Impedimento              string                `json:"impedimento,omitempty"`
	EstadoCentral            string                `json:"estado_central,omitempty"`
	StatusCentral            string                `json:"status_central,omitempty"`
	StatusPedido             string                `json:"status_pedido,omitempty"`
	ErroCentral              string                `json:"erro_central,omitempty"`
	Erro                     string                `json:"erro,omitempty"`
	TravaLiberada            *bool                 `json:"trava_liberada,omitempty"`
	BloqueiaApenasUS         *bool                 `json:"bloqueia_apenas_us,omitempty"`
	DryRun                   *bool                 `json:"dry_run,omitempty"`
	GarantiaSessaoTransporte *bool                 `json:"garantia_sessao_transporte,omitempty"`
	JaExiste                 *bool                 `json:"ja_existe,omitempty"`
	Intervencao              *IntervencaoObservada `json:"intervencao,omitempty"`
}

// MarshalJSON garante que `sessao_vigente: null` apareça explicitamente quando TemSessaoVigente é true.
func (r Resultado) toMap() map[string]any {
	m := map[string]any{
		"estado": r.Estado,
		"acao":   r.Acao,
		"resumo": r.Resumo,
	}
	if r.Agente != "" {
		m["agente"] = r.Agente
	}
	if r.US != "" {
		m["us"] = r.US
	}
	if r.Chave != "" {
		m["chave"] = r.Chave
	}
	if r.DespachoID > 0 {
		m["despacho_id"] = fmt.Sprintf("%d", r.DespachoID)
	}
	if r.Pane != "" {
		m["pane"] = r.Pane
	}
	if r.PaneEsperado != "" {
		m["pane_esperado"] = r.PaneEsperado
	}
	if r.PaneObservado != "" {
		m["pane_observado"] = r.PaneObservado
	}
	if r.Sessao != "" {
		m["sessao"] = r.Sessao
	}
	if r.SessaoEsperada != "" {
		m["sessao_esperada"] = r.SessaoEsperada
	}
	if r.SessaoObservada != "" {
		m["sessao_observada"] = r.SessaoObservada
	}
	if r.TemSessaoVigente {
		if r.SessaoVigente != nil {
			m["sessao_vigente"] = *r.SessaoVigente
		} else {
			m["sessao_vigente"] = nil
		}
	}
	if r.PendenciaChave != "" {
		m["pendencia_chave"] = r.PendenciaChave
	}
	if r.PendenciasAbertas != nil {
		m["pendencias_abertas"] = *r.PendenciasAbertas
	}
	if r.Relatorio != nil {
		m["relatorio"] = r.Relatorio
	}
	if r.RelatorioMotivo != "" {
		m["relatorio_motivo"] = r.RelatorioMotivo
	}
	if r.Central != nil {
		m["central"] = r.Central
	}
	if r.Envio != nil {
		m["envio"] = r.Envio
	}
	if r.Filhos != nil {
		m["filhos"] = r.Filhos
	}
	if r.Impedimento != "" {
		m["impedimento"] = r.Impedimento
	}
	if r.EstadoCentral != "" {
		m["estado_central"] = r.EstadoCentral
	}
	if r.StatusCentral != "" {
		m["status_central"] = r.StatusCentral
	}
	if r.StatusPedido != "" {
		m["status_pedido"] = r.StatusPedido
	}
	if r.ErroCentral != "" {
		m["erro_central"] = r.ErroCentral
	}
	if r.Erro != "" {
		m["erro"] = r.Erro
	}
	if r.TravaLiberada != nil {
		m["trava_liberada"] = *r.TravaLiberada
	}
	if r.BloqueiaApenasUS != nil {
		m["bloqueia_apenas_us"] = *r.BloqueiaApenasUS
	}
	if r.DryRun != nil {
		m["dry_run"] = *r.DryRun
	}
	if r.GarantiaSessaoTransporte != nil {
		m["garantia_sessao_transporte"] = *r.GarantiaSessaoTransporte
	}
	if r.JaExiste != nil {
		m["ja_existe"] = *r.JaExiste
	}
	if r.Intervencao != nil {
		m["intervencao"] = r.Intervencao
	}
	return m
}

// PayloadJSON devolve o mapa serializável preservando `sessao_vigente: null` quando aplicável.
func (r Resultado) PayloadJSON() map[string]any {
	return r.toMap()
}

func ptrBool(v bool) *bool    { return &v }
func ptrInt(v int) *int       { return &v }
func ptrInt64(v int64) *int64 { return &v }
func ptrStr(v string) *string { return &v }

func validarRelatorioLocal(opts Opcoes) (relatorio.Resultado, int) {
	vOpts := relatorio.Opcoes{
		Arquivo:     opts.Relatorio,
		Rodada:      opts.Rodada,
		SHA:         opts.SHA,
		InicioEpoch: opts.InicioEpoch,
	}
	if opts.PRURL != "" {
		vOpts.PR = opts.PRURL
		vOpts.PRInformada = true
	} else if idx := strings.Index(opts.US, "/"); idx > 0 {
		vOpts.Repo = opts.US[:idx]
	}
	return relatorio.Validar(vOpts)
}

// Executar roda a máquina de estados completa de retomada exclusiva contra a Central e o Herdr.
func Executar(ctx context.Context, st api.Central, coord *central.Coordenador, h Herdr, opts Opcoes) (Resultado, int) {
	if strings.TrimSpace(opts.Agente) == "" {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: "falta --agente"}, ExitUso
	}
	if strings.TrimSpace(opts.Relatorio) == "" {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: "falta --relatorio"}, ExitUso
	}
	if strings.TrimSpace(opts.US) == "" {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: "falta --us"}, ExitUso
	}
	if opts.Rodada < 1 {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: "--rodada deve ser inteiro >= 1"}, ExitUso
	}
	if strings.TrimSpace(opts.Chave) == "" {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: "falta --chave"}, ExitUso
	}
	usRef, err := refs.ParseUS(opts.US)
	if err != nil {
		return Resultado{Estado: "uso", Acao: "uso", Resumo: err.Error()}, ExitUso
	}
	if strings.TrimSpace(opts.PRURL) != "" {
		if _, err := refs.ParseMR(strings.TrimSpace(opts.PRURL)); err != nil {
			return Resultado{Estado: "uso", Acao: "uso", Resumo: fmt.Sprintf("--pr deve ser URL completa de PR/MR (%v)", err)}, ExitUso
		}
	}
	if opts.Modo == "" {
		opts.Modo = central.ModoRetomadaAutomatica
	}
	if opts.Motivo == "" {
		opts.Motivo = "ocioso_apos_background"
	}
	if opts.MaxTentativas <= 0 {
		opts.MaxTentativas = central.MaxTentativasRetomadaPadrao
	}
	if opts.TimeoutMS <= 0 {
		opts.TimeoutMS = TimeoutPadraoMS
	}

	usChave := usRef.Chave()
	if usRef.Projeto == "" {
		usChave = opts.US
	}

	temPendenciaAberta := func() int {
		pends, err := st.ListarPendencias(ctx, central.FiltroPendencias{
			OndaID:  opts.Onda,
			Abertas: true,
		})
		if err != nil {
			return 0
		}
		n := 0
		for _, p := range pends {
			if p.US != usChave && p.US != opts.US {
				continue
			}
			if p.Estado == "aberta" || (p.Aberta && p.Resposta == nil) {
				n++
			}
		}
		return n
	}

	consultarStatusCentral := func() string {
		lista, err := st.ListarRetomadas(ctx, coord, central.FiltroRetomadas{
			US:     &usRef,
			Rodada: opts.Rodada,
		})
		if err != nil {
			return "desconhecido"
		}
		for _, r := range lista {
			if r.Chave == opts.Chave && r.Status != "" {
				return r.Status
			}
		}
		return "desconhecido"
	}

	// S10 R12: toda recusa anterior ao envio só é anunciada depois de confirmar o estado gravado na Central.
	registrarRecusa := func(statusAlvo string, upd central.AtualizacaoRetomada) (bool, string, string) {
		upd.Chave = opts.Chave
		upd.Status = statusAlvo
		var recEstado, recErro string
		res, err := st.AtualizarRetomada(ctx, coord, usRef, upd)
		if err == nil {
			recEstado = res.Status
		} else {
			recErro = err.Error()
		}
		if recEstado != statusAlvo {
			recEstado = consultarStatusCentral()
		}
		return recEstado == statusAlvo, recEstado, recErro
	}

	recusarEEmitir := func(rcSaida int, statusAlvo, estado, acao, resumo string, upd central.AtualizacaoRetomada, extra Resultado) (Resultado, int) {
		ok, recEstado, recErro := registrarRecusa(statusAlvo, upd)
		extra.Estado = estado
		extra.Agente = opts.Agente
		extra.US = opts.US
		if ok {
			extra.Acao = acao
			extra.Resumo = resumo
			extra.EstadoCentral = recEstado
			extra.TravaLiberada = ptrBool(true)
			return extra, rcSaida
		}
		if recEstado == "" {
			recEstado = "desconhecido"
		}
		extra.Acao = "falha_liberacao_pre_envio"
		extra.Resumo = fmt.Sprintf("%s; a Central não confirmou o registro como %s (estado=%s) e a tentativa pode continuar travada até reconciliação", resumo, statusAlvo, recEstado)
		extra.EstadoCentral = recEstado
		extra.StatusPedido = statusAlvo
		extra.ErroCentral = recErro
		extra.TravaLiberada = ptrBool(false)
		return extra, ExitImpedimento
	}

	confirmarRelatorioCentral := func(rel relatorio.Resultado, dryRun bool) (central.ResultadoRetomada, error) {
		shaEfetivo := opts.SHA
		if shaEfetivo == "" && rel.SHAEncontrado != nil {
			shaEfetivo = *rel.SHAEncontrado
		}
		p := central.PedidoRetomada{
			Chave:           opts.Chave + "-rel",
			Rodada:          opts.Rodada,
			RelatorioValido: true,
			DryRun:          dryRun,
		}
		if opts.PRURL != "" {
			p.PRURL = ptrStr(opts.PRURL)
		}
		if shaEfetivo != "" {
			p.SHA = ptrStr(shaEfetivo)
		}
		if rel.VersaoEncontrada != nil && *rel.VersaoEncontrada >= 1 {
			v := *rel.VersaoEncontrada
			p.VersaoEntrega = &v
		}
		return st.SolicitarRetomada(ctx, coord, usRef, p)
	}

	// 1. Conferência inicial do relatório (SHA, rodada, PR, completude, data)
	relOut, relRC := validarRelatorioLocal(opts)
	if relRC == 0 {
		relSol, err := confirmarRelatorioCentral(relOut, opts.DryRun)
		if err != nil {
			res := Resultado{
				Estado:           "entrega_valida",
				Acao:             "erro_central",
				Agente:           opts.Agente,
				US:               opts.US,
				ErroCentral:      err.Error(),
				Relatorio:        &relOut,
				BloqueiaApenasUS: ptrBool(true),
			}
			if opts.DryRun {
				res.Resumo = fmt.Sprintf("relatório válido localmente mas a simulação não conseguiu conferir a entrega na Central (%v); revisão não liberada", err)
				res.DryRun = ptrBool(true)
			} else {
				res.Resumo = fmt.Sprintf("relatório válido localmente mas falha ao confirmar entrega na Central (%v); revisão suspensa", err)
			}
			return res, ExitImpedimento
		}
		if relSol.Acao == "entrega_incompativel" {
			imp := relSol.Impedimento
			if imp == "" {
				imp = "entrega_incompativel_com_tentativa"
			}
			res := Resultado{
				Estado:           "entrega_valida",
				Acao:             "entrega_incompativel",
				Agente:           opts.Agente,
				US:               opts.US,
				Impedimento:      imp,
				Relatorio:        &relOut,
				Central:          relSol,
				BloqueiaApenasUS: ptrBool(true),
			}
			if opts.DryRun {
				res.Resumo = fmt.Sprintf("simulação: relatório local incompatível com a entrega vigente na Central (%s); revisão não seria liberada", imp)
				res.DryRun = ptrBool(true)
			} else {
				res.Resumo = fmt.Sprintf("relatório local incompatível com a entrega esperada pela Central (%s); revisão não liberada", imp)
			}
			return res, ExitImpedimento
		}
		return Resultado{
			Estado:    "entrega_valida",
			Acao:      "liberar_revisao",
			Resumo:    fmt.Sprintf("relatório válido para rodada %d", opts.Rodada),
			Agente:    opts.Agente,
			US:        opts.US,
			Relatorio: &relOut,
		}, ExitOK
	}
	relMotivo := relOut.Motivo
	if relMotivo == "" {
		relMotivo = "invalido"
	}

	// 2. Estado, pane e sessão reais do agente no Herdr
	est := h.Estado(ctx, opts.Agente)
	paneObs := est.Pane
	sessaoObs := est.Sessao
	sessaoAlvo := sessaoObs
	stPane := "falhou"
	switch est.Codigo {
	case CodEstadoWorking:
		stPane = "working"
	case CodEstadoIdle:
		stPane = "idle"
	case CodEstadoBlocked:
		stPane = "blocked"
	case CodEstadoDone:
		stPane = "done"
	case CodEstadoSumiu:
		stPane = "sumiu"
	}

	atualizarObservacao := func() *IntervencaoObservada {
		if opts.DryRun || opts.Despacho <= 0 {
			return nil
		}
		req := central.NovaIntervencaoDespacho{
			DespachoID:       opts.Despacho,
			SomenteExistente: true,
			USEsperada:       ptrStr(opts.US),
			RodadaEsperada:   ptrInt(opts.Rodada),
		}
		if opts.Reserva > 0 {
			req.ReservaEsperada = ptrInt64(opts.Reserva)
		}
		if paneObs != "" {
			req.PaneObservado = ptrStr(paneObs)
		}
		if sessaoObs != "" {
			req.SessaoObservada = ptrStr(sessaoObs)
		}
		if opts.Relatorio != "" {
			req.Relatorio = ptrStr(opts.Relatorio)
		}
		if opts.SHA != "" {
			req.SHA = ptrStr(opts.SHA)
		}
		vig, err := st.RegistrarIntervencaoDespacho(ctx, coord, req)
		if err != nil {
			return &IntervencaoObservada{Erro: err.Error()}
		}
		return &IntervencaoObservada{
			PendenciaChave:   vig.PendenciaChave,
			PaneID:           vig.PaneID,
			Estado:           vig.Estado,
			SessaoObservada:  vig.SessaoObservada,
			SessaoAbertura:   vig.SessaoAbertura,
			SessaoAtualizada: vig.SessaoAtualizada,
			Vigente:          vig.Vigente,
		}
	}

	if stPane == "working" {
		_ = atualizarObservacao()
		return Resultado{
			Estado:          "trabalhando",
			Acao:            "aguardar",
			Resumo:          fmt.Sprintf("agente %s está working; acompanhar sem reenviar prompt", opts.Agente),
			Agente:          opts.Agente,
			US:              opts.US,
			Pane:            paneObs,
			RelatorioMotivo: relMotivo,
		}, ExitTrabalhando
	}

	// S2 variante 1: pane diverge do autorizado
	if opts.Pane != "" && stPane != "sumiu" && stPane != "falhou" {
		if paneObs == "" || paneObs != opts.Pane {
			_ = atualizarObservacao()
			if !opts.DryRun {
				paneReg := paneObs
				if paneReg == "" {
					paneReg = opts.Pane
				}
				p := central.PedidoRetomada{
					Chave:         opts.Chave,
					Rodada:        opts.Rodada,
					Modo:          opts.Modo,
					Motivo:        "pane_divergente_herdr",
					StatusPane:    "falhou",
					PaneID:        ptrStr(paneReg),
					MaxTentativas: opts.MaxTentativas,
				}
				if opts.Reserva > 0 {
					p.ReservaID = ptrInt64(opts.Reserva)
				}
				if opts.Geracao > 0 {
					p.Geracao = ptrInt64(opts.Geracao)
				}
				_, _ = st.SolicitarRetomada(ctx, coord, usRef, p)
			}
			obsTxt := paneObs
			if obsTxt == "" {
				obsTxt = "vazio"
			}
			return Resultado{
				Estado:           "ocioso_sem_relatorio",
				Acao:             "impedimento",
				Resumo:           fmt.Sprintf("pane observado no Herdr (%s) diverge do pane autorizado (%s); nenhum prompt enviado", obsTxt, opts.Pane),
				Agente:           opts.Agente,
				US:               opts.US,
				PaneEsperado:     opts.Pane,
				PaneObservado:    paneObs,
				Impedimento:      "pane_divergente_herdr",
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
	}

	paneAlvo := opts.Pane
	if paneAlvo == "" {
		paneAlvo = paneObs
	}

	// 3. Processos em segundo plano
	if stPane == "idle" || stPane == "done" {
		filhos := h.Filhos(ctx, opts.Agente)
		if filhos.Codigo == CodFilhosCom {
			_ = atualizarObservacao()
			listaFilhos := filhos.Filhos
			if listaFilhos == nil {
				listaFilhos = []ProcessoFilho{}
			}
			return Resultado{
				Estado:          "background_ativo",
				Acao:            "aguardar",
				Resumo:          fmt.Sprintf("agente %s (%s) tem processo em segundo plano; acompanhar sem reenviar prompt", opts.Agente, stPane),
				Agente:          opts.Agente,
				US:              opts.US,
				RelatorioMotivo: relMotivo,
				Filhos:          listaFilhos,
			}, ExitBackgroundAtivo
		}
		if filhos.Codigo != CodFilhosSem {
			_ = atualizarObservacao()
			if !opts.DryRun {
				p := central.PedidoRetomada{
					Chave:         opts.Chave,
					Rodada:        opts.Rodada,
					Modo:          opts.Modo,
					Motivo:        "observacao_filhos_incerta",
					StatusPane:    "falhou",
					MaxTentativas: opts.MaxTentativas,
				}
				if opts.Reserva > 0 {
					p.ReservaID = ptrInt64(opts.Reserva)
				}
				if opts.Geracao > 0 {
					p.Geracao = ptrInt64(opts.Geracao)
				}
				if paneAlvo != "" {
					p.PaneID = ptrStr(paneAlvo)
				}
				_, _ = st.SolicitarRetomada(ctx, coord, usRef, p)
			}
			return Resultado{
				Estado:           "ocioso_sem_relatorio",
				Acao:             "impedimento",
				Resumo:           fmt.Sprintf("observação de processos em segundo plano falhou (código %d); retomada bloqueada por incerteza", filhos.Codigo),
				Agente:           opts.Agente,
				US:               opts.US,
				Impedimento:      "observacao_filhos_incerta",
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
	}

	// 4. Espera por decisão humana (pendência aberta na Central)
	if temPend := temPendenciaAberta(); temPend > 0 {
		intVig := atualizarObservacao()
		var sessaoVigente *string
		if intVig != nil && intVig.Vigente && intVig.Estado == "aberta" &&
			paneObs != "" && intVig.PaneID == paneObs &&
			sessaoObs != "" && intVig.SessaoObservada == sessaoObs {
			s := sessaoObs
			sessaoVigente = &s
		}
		return Resultado{
			Estado:            "espera_decisao",
			Acao:              "aguardar_decisao",
			Resumo:            fmt.Sprintf("US %s possui %d pendência(s) humana(s) aberta(s)", opts.US, temPend),
			Agente:            opts.Agente,
			US:                opts.US,
			PendenciasAbertas: ptrInt(temPend),
			SessaoVigente:     sessaoVigente,
			TemSessaoVigente:  true,
			Intervencao:       intVig,
		}, ExitEsperaDecisao
	}

	montarPedidoSolicitar := func(paneEnvio string, dryRun, somenteReconciliar, reconciliarAnt bool) central.PedidoRetomada {
		p := central.PedidoRetomada{
			Chave:               opts.Chave,
			Rodada:              opts.Rodada,
			Modo:                opts.Modo,
			Motivo:              opts.Motivo,
			StatusPane:          stPane,
			MaxTentativas:       opts.MaxTentativas,
			DryRun:              dryRun,
			SomenteReconciliar:  somenteReconciliar,
			ReconciliarAnterior: reconciliarAnt,
		}
		if opts.Papel != "" {
			p.Papel = ptrStr(opts.Papel)
		}
		if opts.Despacho > 0 {
			p.DespachoID = ptrInt64(opts.Despacho)
		}
		if opts.Reserva > 0 {
			p.ReservaID = ptrInt64(opts.Reserva)
		}
		if opts.Geracao > 0 {
			p.Geracao = ptrInt64(opts.Geracao)
		}
		if paneEnvio != "" {
			p.PaneID = ptrStr(paneEnvio)
		}
		if sessaoAlvo != "" {
			p.SessaoID = ptrStr(sessaoAlvo)
		}
		if opts.PRURL != "" {
			p.PRURL = ptrStr(opts.PRURL)
		}
		if opts.SHA != "" {
			p.SHA = ptrStr(opts.SHA)
		}
		if opts.FimTestes != "" {
			p.FimTestesEm = ptrStr(opts.FimTestes)
		}
		if opts.ProvaNaoEnvio != "" {
			p.ProvaNaoEnvio = ptrStr(opts.ProvaNaoEnvio)
		}
		if opts.DecisaoHumana != "" {
			p.DecisaoHumana = ptrStr(opts.DecisaoHumana)
		}
		return p
	}

	tratarAcaoCentral := func(res central.ResultadoRetomada) (Resultado, int, bool) {
		switch res.Acao {
		case "dry_run":
			return Resultado{
				Estado:  "ocioso_sem_relatorio",
				Acao:    "dry_run",
				Resumo:  "retomada validada em dry-run sem gravar tentativa",
				Agente:  opts.Agente,
				US:      opts.US,
				Central: res,
			}, ExitOK, true
		case "relatorio_ja_disponivel":
			return Resultado{
				Estado:  "entrega_valida",
				Acao:    "liberar_revisao",
				Resumo:  "Central indicou relatório já disponível",
				Agente:  opts.Agente,
				US:      opts.US,
				Central: res,
			}, ExitOK, true
		case "aguardar_trabalho":
			return Resultado{
				Estado:  "trabalhando",
				Acao:    "aguardar",
				Resumo:  "Central indicou trabalho ativo",
				Agente:  opts.Agente,
				US:      opts.US,
				Central: res,
			}, ExitTrabalhando, true
		case "aguardar_decisao":
			return Resultado{
				Estado:  "espera_decisao",
				Acao:    "aguardar_decisao",
				Resumo:  fmt.Sprintf("Central indicou pendência ou decisão aberta para %s", opts.US),
				Agente:  opts.Agente,
				US:      opts.US,
				Central: res,
			}, ExitEsperaDecisao, true
		case "ja_registrada", "ja_em_andamento", "reconciliacao_pendente":
			return Resultado{
				Estado:  "ocioso_sem_relatorio",
				Acao:    res.Acao,
				Resumo:  "retomada já registrada/em andamento ou pendente de reconciliação; nenhuma duplicata enviada",
				Agente:  opts.Agente,
				US:      opts.US,
				Central: res,
			}, ExitJaEmAndamento, true
		case "impedimento", "entrega_incompativel":
			imp := res.Impedimento
			if imp == "" {
				imp = "impedimento"
			}
			return Resultado{
				Estado:           "ocioso_sem_relatorio",
				Acao:             res.Acao,
				Resumo:           fmt.Sprintf("retomada impedida (%s); demais US seguem em execução", imp),
				Agente:           opts.Agente,
				US:               opts.US,
				Impedimento:      imp,
				BloqueiaApenasUS: ptrBool(true),
				Central:          res,
			}, ExitImpedimento, true
		}
		return Resultado{}, 0, false
	}

	paneEnvio := paneObs
	if paneEnvio == "" {
		paneEnvio = opts.Pane
	}

	// 4.5. P2 Opção 1: garantia atômica de sessão no transporte ANTES de autorizar/transmitir
	if !opts.DryRun {
		transporteOK := h.SuportaSessao(ctx)
		if sessaoAlvo == "" || !transporteOK {
			motivoP2 := "transporte_sem_garantia_sessao"
			if sessaoAlvo == "" {
				motivoP2 = "sessao_ausente"
			}
			var dryPed central.PedidoRetomada
			if opts.ReconciliarAnterior {
				dryPed = montarPedidoSolicitar(paneEnvio, false, true, true)
			} else {
				dryPed = montarPedidoSolicitar(paneEnvio, true, false, false)
			}
			dryRes, err := st.SolicitarRetomada(ctx, coord, usRef, dryPed)
			if err != nil {
				return Resultado{
					Estado:           "ocioso_sem_relatorio",
					Acao:             "impedimento",
					Resumo:           "falha ao validar/reconciliar retomada na Central",
					Agente:           opts.Agente,
					US:               opts.US,
					Erro:             err.Error(),
					BloqueiaApenasUS: ptrBool(true),
				}, ExitImpedimento
			}
			if dryRes.Acao != "dry_run" {
				if out, rc, ok := tratarAcaoCentral(dryRes); ok {
					return out, rc
				}
			}
			if opts.Despacho <= 0 {
				return Resultado{
					Estado:                   "espera_decisao",
					Acao:                     "erro_intervencao",
					Resumo:                   fmt.Sprintf("envio automático suspenso por P2 Opção 1 (%s), porém --despacho (ID de despacho_controle) ausente ou inválido; nenhum envio realizado", motivoP2),
					Agente:                   opts.Agente,
					US:                       opts.US,
					Chave:                    opts.Chave,
					Pane:                     paneAlvo,
					Sessao:                   sessaoAlvo,
					Impedimento:              "despacho_ausente_para_intervencao",
					GarantiaSessaoTransporte: ptrBool(false),
					BloqueiaApenasUS:         ptrBool(true),
				}, ExitImpedimento
			}
			intReq := central.NovaIntervencaoDespacho{
				DespachoID:     opts.Despacho,
				Motivo:         motivoP2,
				USEsperada:     ptrStr(opts.US),
				RodadaEsperada: ptrInt(opts.Rodada),
				Chave:          ptrStr(opts.Chave),
			}
			if opts.Reserva > 0 {
				intReq.ReservaEsperada = ptrInt64(opts.Reserva)
			}
			if paneObs != "" {
				intReq.PaneObservado = ptrStr(paneObs)
			}
			if sessaoAlvo != "" {
				intReq.SessaoObservada = ptrStr(sessaoAlvo)
			}
			if opts.Relatorio != "" {
				intReq.Relatorio = ptrStr(opts.Relatorio)
			}
			if opts.SHA != "" {
				intReq.SHA = ptrStr(opts.SHA)
			}
			intRes, err := st.RegistrarIntervencaoDespacho(ctx, coord, intReq)
			if err != nil {
				errCod := output.AsError(err).Code
				if errCod == "" {
					errCod = "falha_intervencao_central"
				}
				return Resultado{
					Estado:                   "espera_decisao",
					Acao:                     "erro_intervencao",
					Resumo:                   fmt.Sprintf("falha ao registrar intervenção humana na Central para despacho %d (%s); nenhum envio automático realizado", opts.Despacho, errCod),
					Agente:                   opts.Agente,
					US:                       opts.US,
					Chave:                    opts.Chave,
					DespachoID:               opts.Despacho,
					Impedimento:              errCod,
					ErroCentral:              err.Error(),
					GarantiaSessaoTransporte: ptrBool(false),
					BloqueiaApenasUS:         ptrBool(true),
				}, ExitImpedimento
			}
			if intRes.PendenciaChave == "" || intRes.Estado == "" {
				return Resultado{
					Estado:                   "espera_decisao",
					Acao:                     "erro_intervencao",
					Resumo:                   fmt.Sprintf("resposta da Central sem confirmação de pendência para despacho %d; nenhum envio realizado", opts.Despacho),
					Agente:                   opts.Agente,
					US:                       opts.US,
					Chave:                    opts.Chave,
					DespachoID:               opts.Despacho,
					Impedimento:              "falha_intervencao_central",
					GarantiaSessaoTransporte: ptrBool(false),
					BloqueiaApenasUS:         ptrBool(true),
				}, ExitImpedimento
			}
			if intRes.Estado != "aberta" {
				if intRes.Vetada {
					return Resultado{
						Estado:           "ocioso_sem_relatorio",
						Acao:             "impedimento",
						Resumo:           fmt.Sprintf("retomada impedida (retomada_vetada_por_decisao_humana); intervenção %s vetou o despacho %d", intRes.PendenciaChave, opts.Despacho),
						Agente:           opts.Agente,
						US:               intRes.US,
						Chave:            opts.Chave,
						DespachoID:       opts.Despacho,
						PendenciaChave:   intRes.PendenciaChave,
						Impedimento:      "retomada_vetada_por_decisao_humana",
						Central:          intRes,
						BloqueiaApenasUS: ptrBool(true),
					}, ExitImpedimento
				}
				return Resultado{
					Estado:           "ocioso_sem_relatorio",
					Acao:             "impedimento",
					Resumo:           fmt.Sprintf("intervenção humana %s para despacho %d já está encerrada (%s) na Central; não reaberta automaticamente", intRes.PendenciaChave, opts.Despacho, intRes.Estado),
					Agente:           opts.Agente,
					US:               intRes.US,
					Chave:            opts.Chave,
					DespachoID:       opts.Despacho,
					PendenciaChave:   intRes.PendenciaChave,
					Impedimento:      "decisao_intervencao_ja_encerrada",
					Central:          intRes,
					BloqueiaApenasUS: ptrBool(true),
				}, ExitImpedimento
			}
			return Resultado{
				Estado:                   "espera_decisao",
				Acao:                     "intervencao_humana_sessao",
				Resumo:                   fmt.Sprintf("envio automático suspenso por P2 Opção 1 (%s); intervenção humana registrada diretamente na Central (%s, despacho %d) sem gastar orçamento nem enviar prompt", motivoP2, intRes.PendenciaChave, opts.Despacho),
				Agente:                   opts.Agente,
				US:                       intRes.US,
				Chave:                    opts.Chave,
				DespachoID:               opts.Despacho,
				Pane:                     paneAlvo,
				Sessao:                   sessaoAlvo,
				Impedimento:              motivoP2,
				PendenciaChave:           intRes.PendenciaChave,
				JaExiste:                 ptrBool(intRes.JaExiste),
				GarantiaSessaoTransporte: ptrBool(false),
				BloqueiaApenasUS:         ptrBool(true),
				Central:                  intRes,
			}, ExitEsperaDecisao
		}
	}

	// 5. Revalidação transacional e reivindicação idempotente na Central
	solPed := montarPedidoSolicitar(paneEnvio, opts.DryRun, false, opts.ReconciliarAnterior)
	solRes, err := st.SolicitarRetomada(ctx, coord, usRef, solPed)
	if err != nil {
		return Resultado{
			Estado:           "ocioso_sem_relatorio",
			Acao:             "impedimento",
			Resumo:           "falha ao solicitar retomada na Central",
			Agente:           opts.Agente,
			US:               opts.US,
			Erro:             err.Error(),
			BloqueiaApenasUS: ptrBool(true),
		}, ExitImpedimento
	}
	if out, rc, ok := tratarAcaoCentral(solRes); ok {
		return out, rc
	}
	if !solRes.Autorizada {
		return Resultado{
			Estado:           "ocioso_sem_relatorio",
			Acao:             "impedimento",
			Resumo:           fmt.Sprintf("retomada não autorizada (%s)", solRes.Acao),
			Agente:           opts.Agente,
			US:               opts.US,
			BloqueiaApenasUS: ptrBool(true),
			Central:          solRes,
		}, ExitImpedimento
	}

	// 6. Última revalidação no instante do envio
	if relOut2, rc2 := validarRelatorioLocal(opts); rc2 == 0 {
		rel2Res, err := confirmarRelatorioCentral(relOut2, false)
		if err != nil {
			return Resultado{
				Estado:           "entrega_valida",
				Acao:             "erro_central",
				Resumo:           fmt.Sprintf("relatório apareceu após autorização mas falhou ao persistir entrega na Central (%v); revisão suspensa", err),
				Agente:           opts.Agente,
				US:               opts.US,
				ErroCentral:      err.Error(),
				Relatorio:        &relOut2,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
		if rel2Res.Acao == "entrega_incompativel" {
			imp := rel2Res.Impedimento
			if imp == "" {
				imp = "entrega_incompativel_com_tentativa"
			}
			return Resultado{
				Estado:           "entrega_valida",
				Acao:             "entrega_incompativel",
				Resumo:           fmt.Sprintf("relatório após autorização incompatível com a entrega vigente (%s); revisão suspensa", imp),
				Agente:           opts.Agente,
				US:               opts.US,
				Impedimento:      imp,
				Relatorio:        &relOut2,
				Central:          rel2Res,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
		return Resultado{
			Estado:    "entrega_valida",
			Acao:      "evitada_por_relatorio",
			Resumo:    "relatório válido apareceu no instante da retomada; prompt não enviado",
			Agente:    opts.Agente,
			US:        opts.US,
			Relatorio: &relOut2,
		}, ExitOK
	}

	if temPend2 := temPendenciaAberta(); temPend2 > 0 {
		return recusarEEmitir(
			ExitEsperaDecisao, central.StatusRetomadaCancelada,
			"espera_decisao", "aguardar_decisao",
			"pendência humana aberta detectada antes do envio; retomada cancelada sem enviar prompt",
			central.AtualizacaoRetomada{Impedimento: ptrStr("pendencia_aberta_no_envio")},
			Resultado{PendenciasAbertas: ptrInt(temPend2)},
		)
	}

	est2 := h.Estado(ctx, opts.Agente)
	if paneAlvo != "" && est2.Pane != paneAlvo {
		obsTxt := est2.Pane
		if obsTxt == "" {
			obsTxt = "vazio"
		}
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("pane mudou antes do envio (%s != %s); prompt não enviado", obsTxt, paneAlvo),
			central.AtualizacaoRetomada{Impedimento: ptrStr("pane_mudou_no_envio")},
			Resultado{PaneEsperado: paneAlvo, PaneObservado: est2.Pane, Impedimento: "pane_mudou_no_envio", BloqueiaApenasUS: ptrBool(true)},
		)
	}
	if sessaoAlvo != "" && est2.Sessao != sessaoAlvo {
		obsTxt := est2.Sessao
		if obsTxt == "" {
			obsTxt = "vazio"
		}
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("sessão mudou antes do envio (%s != %s); prompt não enviado", obsTxt, sessaoAlvo),
			central.AtualizacaoRetomada{Impedimento: ptrStr("sessao_mudou_no_envio")},
			Resultado{SessaoEsperada: sessaoAlvo, SessaoObservada: est2.Sessao, Impedimento: "sessao_mudou_no_envio", BloqueiaApenasUS: ptrBool(true)},
		)
	}
	if est2.Codigo == CodEstadoWorking {
		return recusarEEmitir(
			ExitTrabalhando, central.StatusRetomadaCancelada,
			"trabalhando", "aguardar",
			"agente voltou a working antes do envio; prompt não enviado",
			central.AtualizacaoRetomada{Impedimento: ptrStr("agente_voltou_working")},
			Resultado{},
		)
	}
	if est2.Codigo != CodEstadoIdle && est2.Codigo != CodEstadoDone {
		imp := fmt.Sprintf("estado_inseguro_no_envio:%d", est2.Codigo)
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("estado inseguro antes do envio (código %d); prompt não enviado", est2.Codigo),
			central.AtualizacaoRetomada{Impedimento: ptrStr(imp)},
			Resultado{Impedimento: imp, BloqueiaApenasUS: ptrBool(true)},
		)
	}
	filhos2 := h.Filhos(ctx, opts.Agente)
	if filhos2.Codigo == CodFilhosCom {
		return recusarEEmitir(
			ExitBackgroundAtivo, central.StatusRetomadaCancelada,
			"background_ativo", "aguardar",
			"processo em segundo plano detectado antes do envio; prompt não enviado",
			central.AtualizacaoRetomada{Impedimento: ptrStr("background_retomou_no_envio")},
			Resultado{},
		)
	}
	if filhos2.Codigo != CodFilhosSem {
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			"falha ao revalidar filhos antes do envio; prompt não enviado",
			central.AtualizacaoRetomada{Impedimento: ptrStr("observacao_filhos_incerta_no_envio")},
			Resultado{Impedimento: "observacao_filhos_incerta_no_envio", BloqueiaApenasUS: ptrBool(true)},
		)
	}

	if relOutPre, rcPre := validarRelatorioLocal(opts); rcPre == 0 {
		relpRes, err := confirmarRelatorioCentral(relOutPre, false)
		if err != nil {
			return Resultado{
				Estado:           "entrega_valida",
				Acao:             "erro_central",
				Resumo:           fmt.Sprintf("relatório apareceu antes do pré-envio mas falhou ao persistir entrega na Central (%v); revisão suspensa", err),
				Agente:           opts.Agente,
				US:               opts.US,
				ErroCentral:      err.Error(),
				Relatorio:        &relOutPre,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
		if relpRes.Acao == "entrega_incompativel" {
			imp := relpRes.Impedimento
			if imp == "" {
				imp = "entrega_incompativel_com_tentativa"
			}
			return Resultado{
				Estado:           "entrega_valida",
				Acao:             "entrega_incompativel",
				Resumo:           fmt.Sprintf("relatório antes do pré-envio incompatível com a entrega vigente (%s); revisão suspensa", imp),
				Agente:           opts.Agente,
				US:               opts.US,
				Impedimento:      imp,
				Relatorio:        &relOutPre,
				Central:          relpRes,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
		return Resultado{
			Estado:    "entrega_valida",
			Acao:      "evitada_por_relatorio",
			Resumo:    "relatório válido apareceu antes da confirmação pré-envio; prompt não enviado",
			Agente:    opts.Agente,
			US:        opts.US,
			Relatorio: &relOutPre,
		}, ExitOK
	}

	// S2 + O7: transição exclusiva autorizada -> em_envio na Central
	prePed := central.PedidoRetomada{
		Chave:             opts.Chave,
		Rodada:            opts.Rodada,
		ConfirmarPreEnvio: true,
	}
	if opts.Papel != "" {
		prePed.Papel = ptrStr(opts.Papel)
	}
	if opts.Despacho > 0 {
		prePed.DespachoID = ptrInt64(opts.Despacho)
	}
	if opts.Reserva > 0 {
		prePed.ReservaID = ptrInt64(opts.Reserva)
	}
	if opts.Geracao > 0 {
		prePed.Geracao = ptrInt64(opts.Geracao)
	}
	if est2.Pane != "" {
		prePed.PaneID = ptrStr(est2.Pane)
	}
	if est2.Sessao != "" {
		prePed.SessaoID = ptrStr(est2.Sessao)
	}
	if opts.PRURL != "" {
		prePed.PRURL = ptrStr(opts.PRURL)
	}
	if opts.SHA != "" {
		prePed.SHA = ptrStr(opts.SHA)
	}
	preRes, err := st.SolicitarRetomada(ctx, coord, usRef, prePed)
	if err != nil {
		imp := "falha_pre_envio:rc_1"
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("confirmação pré-envio falhou na Central (%v); prompt não enviado", err),
			central.AtualizacaoRetomada{Impedimento: ptrStr(imp)},
			Resultado{Impedimento: imp, Erro: err.Error(), BloqueiaApenasUS: ptrBool(true)},
		)
	}
	if !preRes.Autorizada || preRes.Acao != "confirmado_pre_envio" {
		preImp := preRes.Impedimento
		if preImp == "" {
			preImp = "autorizacao_perdida_no_envio"
		}
		if preRes.Acao == "aguardar_decisao" {
			return recusarEEmitir(
				ExitEsperaDecisao, central.StatusRetomadaCancelada,
				"espera_decisao", "aguardar_decisao",
				fmt.Sprintf("decisão/pendência aberta antes do envio (%s); retomada cancelada sem enviar prompt", preImp),
				central.AtualizacaoRetomada{Impedimento: ptrStr(preImp)},
				Resultado{Impedimento: preImp},
			)
		}
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("autorização ou reserva deixou de ser válida antes do envio (%s); prompt não enviado", preImp),
			central.AtualizacaoRetomada{Impedimento: ptrStr(preImp)},
			Resultado{Impedimento: preImp, BloqueiaApenasUS: ptrBool(true)},
		)
	}

	var tokenEnvio *string
	if preRes.Retomada != nil && preRes.Retomada.TokenEnvio != nil && *preRes.Retomada.TokenEnvio != "" {
		tok := *preRes.Retomada.TokenEnvio
		tokenEnvio = &tok
	}

	// Conferência final na fronteira exata após --confirmar-pre-envio
	if relOutFinal, rcFinal := validarRelatorioLocal(opts); rcFinal == 0 {
		updEnt := central.AtualizacaoRetomada{
			Chave:             opts.Chave,
			Status:            central.StatusRetomadaEvitadaRelatorio,
			EntregaAntesEnvio: true,
			TokenEnvio:        tokenEnvio,
		}
		if relOutFinal.VersaoEncontrada != nil && *relOutFinal.VersaoEncontrada >= 1 {
			v := *relOutFinal.VersaoEncontrada
			updEnt.VersaoEntrega = &v
		}
		if _, err := st.AtualizarRetomada(ctx, coord, usRef, updEnt); err != nil {
			if output.AsError(err).Code == "versao_entrega_incompativel" {
				libUpd := central.AtualizacaoRetomada{
					Chave:          opts.Chave,
					Status:         central.StatusRetomadaImpedida,
					RecusaPreEnvio: true,
					Impedimento:    ptrStr("entrega_incompativel_antes_envio"),
					TokenEnvio:     tokenEnvio,
				}
				libRes, libErr := st.AtualizarRetomada(ctx, coord, usRef, libUpd)
				stLib := ""
				if libErr == nil {
					stLib = libRes.Status
				}
				if stLib != central.StatusRetomadaImpedida {
					stLib = consultarStatusCentral()
				}
				if stLib == central.StatusRetomadaImpedida {
					return Resultado{
						Estado:           "entrega_valida",
						Acao:             "entrega_incompativel",
						Resumo:           "relatório na fronteira do envio recusado pela Central (versao_entrega_incompativel); trava liberada sem envio",
						Agente:           opts.Agente,
						US:               opts.US,
						Impedimento:      "versao_entrega_incompativel",
						EstadoCentral:    central.StatusRetomadaImpedida,
						ErroCentral:      err.Error(),
						TravaLiberada:    ptrBool(true),
						Relatorio:        &relOutFinal,
						BloqueiaApenasUS: ptrBool(true),
					}, ExitImpedimento
				}
				if stLib == "" {
					stLib = "desconhecido"
				}
				errTxt := ""
				if libErr != nil {
					errTxt = libErr.Error()
				}
				return Resultado{
					Estado:           "entrega_valida",
					Acao:             "falha_liberacao_pre_envio",
					Resumo:           fmt.Sprintf("relatório na fronteira do envio recusado (versao_entrega_incompativel), mas falha ao confirmar liberação da trava na Central (estado=%s); nenhum prompt enviado", stLib),
					Agente:           opts.Agente,
					US:               opts.US,
					Impedimento:      "falha_liberacao_trava_pre_envio",
					EstadoCentral:    stLib,
					ErroCentral:      errTxt,
					TravaLiberada:    ptrBool(false),
					Relatorio:        &relOutFinal,
					BloqueiaApenasUS: ptrBool(true),
				}, ExitImpedimento
			}
			return Resultado{
				Estado:           "entrega_valida",
				Acao:             "erro_central",
				Resumo:           fmt.Sprintf("relatório apareceu na fronteira do envio mas a Central rejeitou a atualização da entrega (%v); prompt não enviado", err),
				Agente:           opts.Agente,
				US:               opts.US,
				ErroCentral:      err.Error(),
				Relatorio:        &relOutFinal,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitImpedimento
		}
		return Resultado{
			Estado:    "entrega_valida",
			Acao:      "evitada_por_relatorio",
			Resumo:    "relatório válido apareceu na fronteira do envio; prompt não enviado",
			Agente:    opts.Agente,
			US:        opts.US,
			Relatorio: &relOutFinal,
		}, ExitOK
	}

	if temPend3 := temPendenciaAberta(); temPend3 > 0 {
		return recusarEEmitir(
			ExitEsperaDecisao, central.StatusRetomadaImpedida,
			"espera_decisao", "aguardar_decisao",
			"pendência humana aberta detectada na fronteira do envio; prompt não enviado",
			central.AtualizacaoRetomada{RecusaPreEnvio: true, Impedimento: ptrStr("pendencia_aberta_no_envio"), TokenEnvio: tokenEnvio},
			Resultado{PendenciasAbertas: ptrInt(temPend3)},
		)
	}

	est3 := h.Estado(ctx, opts.Agente)
	if paneAlvo == "" || est3.Pane != paneAlvo {
		obsTxt := est3.Pane
		if obsTxt == "" {
			obsTxt = "vazio"
		}
		espTxt := paneAlvo
		if espTxt == "" {
			espTxt = "vazio"
		}
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("pane mudou ou ficou indeterminado na fronteira do envio (%s != %s); prompt não enviado", obsTxt, espTxt),
			central.AtualizacaoRetomada{RecusaPreEnvio: true, Impedimento: ptrStr("pane_mudou_no_envio"), TokenEnvio: tokenEnvio},
			Resultado{PaneEsperado: paneAlvo, PaneObservado: est3.Pane, Impedimento: "pane_mudou_no_envio", BloqueiaApenasUS: ptrBool(true)},
		)
	}
	if sessaoAlvo != "" && est3.Sessao != sessaoAlvo {
		obsTxt := est3.Sessao
		if obsTxt == "" {
			obsTxt = "vazio"
		}
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("sessão mudou na fronteira do envio (%s != %s); prompt não enviado", obsTxt, sessaoAlvo),
			central.AtualizacaoRetomada{RecusaPreEnvio: true, Impedimento: ptrStr("sessao_mudou_no_envio"), TokenEnvio: tokenEnvio},
			Resultado{SessaoEsperada: sessaoAlvo, SessaoObservada: est3.Sessao, Impedimento: "sessao_mudou_no_envio", BloqueiaApenasUS: ptrBool(true)},
		)
	}
	if est3.Codigo != CodEstadoIdle && est3.Codigo != CodEstadoDone {
		imp := fmt.Sprintf("estado_inseguro_%d", est3.Codigo)
		return recusarEEmitir(
			ExitImpedimento, central.StatusRetomadaImpedida,
			"ocioso_sem_relatorio", "impedimento",
			fmt.Sprintf("estado inseguro na fronteira do envio (código %d); prompt não enviado", est3.Codigo),
			central.AtualizacaoRetomada{RecusaPreEnvio: true, Impedimento: ptrStr(imp), TokenEnvio: tokenEnvio},
			Resultado{Impedimento: imp, BloqueiaApenasUS: ptrBool(true)},
		)
	}

	// 7. Envio único direcionado ao destino imutável (paneAlvo)
	promptTxt := opts.Prompt
	if promptTxt == "" {
		shaTxt := opts.SHA
		if shaTxt == "" {
			shaTxt = "atual"
		}
		promptTxt = fmt.Sprintf("As tarefas em segundo plano encerraram e o relatório válido da rodada R%d ainda não foi gravado em %s. Colete o resultado final, valide o SHA %s e conclua a entrega gravando o relatório completo.", opts.Rodada, opts.Relatorio, shaTxt)
	}

	pRes := h.Prompt(ctx, paneAlvo, promptTxt, sessaoAlvo, opts.TimeoutMS)
	if pRes.Exit == CodPromptEntregue {
		if _, err := st.AtualizarRetomada(ctx, coord, usRef, central.AtualizacaoRetomada{
			Chave:      opts.Chave,
			Status:     central.StatusRetomadaEnviada,
			TokenEnvio: tokenEnvio,
		}); err != nil {
			stReal := consultarStatusCentral()
			if stReal == central.StatusRetomadaEnviada {
				return Resultado{
					Estado:        "ocioso_sem_relatorio",
					Acao:          "retomado",
					Resumo:        fmt.Sprintf("sessão %s retomada (chave %s); resposta de atualização perdida mas Central confirmou status enviada", opts.Agente, opts.Chave),
					Agente:        opts.Agente,
					US:            opts.US,
					Chave:         opts.Chave,
					Pane:          paneAlvo,
					StatusCentral: stReal,
					Envio:         &pRes,
				}, ExitOK
			}
			return Resultado{
				Estado:           "ocioso_sem_relatorio",
				Acao:             "envio_incerto",
				Resumo:           fmt.Sprintf("prompt entregue a %s (%s) mas falha ao confirmar gravação na Central (%v; status observado na Central: %s)", opts.Agente, paneAlvo, err, stReal),
				Agente:           opts.Agente,
				US:               opts.US,
				Chave:            opts.Chave,
				Pane:             paneAlvo,
				StatusCentral:    stReal,
				ErroCentral:      err.Error(),
				Envio:            &pRes,
				BloqueiaApenasUS: ptrBool(true),
			}, ExitEnvioIncerto
		}
		return Resultado{
			Estado:        "ocioso_sem_relatorio",
			Acao:          "retomado",
			Resumo:        fmt.Sprintf("sessão %s retomada com sucesso (chave %s)", opts.Agente, opts.Chave),
			Agente:        opts.Agente,
			US:            opts.US,
			Chave:         opts.Chave,
			Pane:          paneAlvo,
			StatusCentral: central.StatusRetomadaEnviada,
			Envio:         &pRes,
		}, ExitOK
	}

	impEnvio := pRes.Sinal
	if impEnvio == "" {
		impEnvio = "falha_envio"
	}
	if pRes.Exit == CodPromptRecusado || pRes.Exit == CodPromptSumiu || pRes.Exit == CodPromptSemGarantiaSes {
		imp := "recusa_pre_envio:" + impEnvio
		if _, err := st.AtualizarRetomada(ctx, coord, usRef, central.AtualizacaoRetomada{
			Chave:          opts.Chave,
			Status:         central.StatusRetomadaImpedida,
			RecusaPreEnvio: true,
			Impedimento:    ptrStr(imp),
			TokenEnvio:     tokenEnvio,
		}); err != nil {
			stReal := consultarStatusCentral()
			return Resultado{
				Estado:           "ocioso_sem_relatorio",
				Acao:             "envio_incerto",
				Resumo:           fmt.Sprintf("recusa anterior à transmissão em %s (%s), mas falha ao atualizar Central (%v; status observado na Central: %s)", opts.Agente, impEnvio, err, stReal),
				Agente:           opts.Agente,
				US:               opts.US,
				Chave:            opts.Chave,
				StatusCentral:    stReal,
				ErroCentral:      err.Error(),
				BloqueiaApenasUS: ptrBool(true),
			}, ExitEnvioIncerto
		}
		return Resultado{
			Estado:           "ocioso_sem_relatorio",
			Acao:             "impedimento",
			Resumo:           fmt.Sprintf("recusa anterior à transmissão em %s (%s); impedimento registrado e demais US seguem", opts.Agente, impEnvio),
			Agente:           opts.Agente,
			US:               opts.US,
			Impedimento:      imp,
			BloqueiaApenasUS: ptrBool(true),
		}, ExitImpedimento
	}

	impIncerto := "envio_incerto:" + impEnvio
	if _, err := st.AtualizarRetomada(ctx, coord, usRef, central.AtualizacaoRetomada{
		Chave:       opts.Chave,
		Status:      central.StatusRetomadaIncerta,
		Impedimento: ptrStr(impIncerto),
		TokenEnvio:  tokenEnvio,
	}); err != nil {
		stReal := consultarStatusCentral()
		return Resultado{
			Estado:           "ocioso_sem_relatorio",
			Acao:             "envio_incerto",
			Resumo:           fmt.Sprintf("perda de confirmação ao retomar %s (%s, código %d) e falha ao gravar status incerta na Central (%v; status observado na Central: %s)", opts.Agente, impEnvio, pRes.Exit, err, stReal),
			Agente:           opts.Agente,
			US:               opts.US,
			Chave:            opts.Chave,
			StatusCentral:    stReal,
			Impedimento:      impIncerto,
			ErroCentral:      err.Error(),
			BloqueiaApenasUS: ptrBool(true),
		}, ExitEnvioIncerto
	}
	return Resultado{
		Estado:           "ocioso_sem_relatorio",
		Acao:             "envio_incerto",
		Resumo:           fmt.Sprintf("perda de confirmação ao retomar %s (%s, código %d); tentativa mantida como incerta para impedir reenvio duplicado", opts.Agente, impEnvio, pRes.Exit),
		Agente:           opts.Agente,
		US:               opts.US,
		Chave:            opts.Chave,
		StatusCentral:    central.StatusRetomadaIncerta,
		Impedimento:      impIncerto,
		BloqueiaApenasUS: ptrBool(true),
	}, ExitEnvioIncerto
}
