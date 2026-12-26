package central

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

// VersaoContexto é a versão do esquema JSON de orq onda contexto / orq us contexto.
const VersaoContexto = 1

// PrazoVencidoCI é o critério próprio de validade das observações do observador de CI,
// independente do prazo de cache da MR (FonteMR = 3 min).
const PrazoVencidoCI = 5 * time.Minute

// Limites padrão e máximos do contexto compacto.
const (
	LimiteUSPadrao      = 20
	LimiteUSMax         = 100
	LimiteItensPadrao   = 3
	LimiteItensDetalhe  = 20
	LimiteItensMax      = 100
	LimiteDepsPadrao    = 10
	LimiteDepsMax       = 100
	LimiteLacunasPadrao = 20
	LimiteLacunasMax    = 200
	LimiteTextoPadrao   = 160
	LimiteTextoMax      = 500
	LimiteDetalheBlocos = 7
)

// BlocosDetalheContexto lista os blocos aceitos em --detalhe.
var BlocosDetalheContexto = []string{"mr", "ci", "pendencias", "reservas", "revisoes", "spec", "tudo"}

// FiltroContexto define os parâmetros da consulta compacta na Store.
type FiltroContexto struct {
	OndaID        int64    `json:"onda_id,omitempty"`
	US            *refs.US `json:"us,omitempty"`
	Detalhes      []string `json:"detalhes,omitempty"`
	LimiteUS      int      `json:"limite_us,omitempty"`
	LimiteItens   int      `json:"limite_itens,omitempty"`
	LimiteDeps    int      `json:"limite_deps,omitempty"`
	LimiteLacunas int      `json:"limite_lacunas,omitempty"`
	LimiteTexto   int      `json:"limite_texto,omitempty"`
}

// PermissoesContexto informa o papel efetivo de quem consultou e se pode operar a onda.
type PermissoesContexto struct {
	PapelUsuario       string `json:"papel_usuario"`
	PodeOperar         bool   `json:"pode_operar"`
	SomenteComunicacao bool   `json:"somente_comunicacao"`
}

// AcaoContexto representa uma próxima ação elegível ou o motivo de impedimento.
type AcaoContexto struct {
	Acao             string  `json:"acao"`
	US               *string `json:"us,omitempty"`
	Motivo           string  `json:"motivo"`
	RestritaPorPapel bool    `json:"restrita_por_papel,omitempty"`
}

// MaquinaResumo resume a máquina executora da onda.
type MaquinaResumo struct {
	ID     int64  `json:"id"`
	Nome   string `json:"nome"`
	Online bool   `json:"online"`
}

// OndaContexto resume o cabeçalho da onda.
type OndaContexto struct {
	ID              int64          `json:"id"`
	Nome            string         `json:"nome"`
	Titulo          string         `json:"titulo"`
	Coordenador     string         `json:"coordenador"`
	CoordenadorPane *string        `json:"coordenador_pane"`
	AutorizacaoAte  string         `json:"autorizacao_ate"`
	Limite          string         `json:"limite"`
	Ordem           string         `json:"ordem"`
	CriadaEm        string         `json:"criada_em"`
	EncerradaEm     *string        `json:"encerrada_em"`
	Maquina         *MaquinaResumo `json:"maquina"`
}

// FonteContexto descreve a origem, idade, validade e eventual erro de uma fonte de dados.
type FonteContexto struct {
	Origem            string  `json:"origem"`
	AtualizadoEm      *string `json:"atualizado_em"`
	UltimaTentativaEm *string `json:"ultima_tentativa_em,omitempty"`
	IdadeS            *int64  `json:"idade_s"`
	PrazoValidadeS    *int64  `json:"prazo_validade_s,omitempty"`
	Vencido           bool    `json:"vencido"`
	Erro              *Erro   `json:"erro"`
}

// LacunaContexto registra explicitamente um dado ausente, vencido, inválido ou não comprovado.
type LacunaContexto struct {
	Escopo string `json:"escopo"`
	Campo  string `json:"campo"`
	Codigo string `json:"codigo"`
	Motivo string `json:"motivo"`
}

// AgenteContexto separa identidade escolhida no despacho da identidade observada real.
type AgenteContexto struct {
	PaneID           *string `json:"pane_id"`
	Referencia       *string `json:"referencia"`
	Papel            *string `json:"papel"`
	ModeloEscolhido  *string `json:"modelo_escolhido"`
	EsforcoEscolhido *string `json:"esforco_escolhido"`
	ModeloObservado  *string `json:"modelo_observado"`
	EsforcoObservado *string `json:"esforco_observado"`
	Conferencia      string  `json:"conferencia"` // conferido | divergente | indeterminado
	DespachoID       *int64  `json:"despacho_id,omitempty"`
	Geracao          *int64  `json:"geracao,omitempty"`
}

// AtividadeContexto mostra a atividade do pane no Herdr com origem e validade.
type AtividadeContexto struct {
	Status       *string `json:"status"`
	Confirmada   bool    `json:"confirmada"`
	Origem       string  `json:"origem"`
	AtualizadoEm *string `json:"atualizado_em"`
	IdadeS       *int64  `json:"idade_s"`
	Vencido      bool    `json:"vencido"`
}

// ReservaResumo resume uma reserva ativa (inclusive vencida retida aguardando reconciliação).
type ReservaResumo struct {
	ID             int64   `json:"id"`
	Classe         string  `json:"classe"`
	Estado         string  `json:"estado"`
	Dono           string  `json:"dono"`
	Geracao        int64   `json:"geracao"`
	PaneID         *string `json:"pane_id"`
	Worktree       *string `json:"worktree,omitempty"`
	VenceEm        string  `json:"vence_em"`
	CriadaEm       string  `json:"criada_em,omitempty"`
	ExpiradaRetida bool    `json:"expirada_retida"`
}

// ReservasUSContexto separa reserva de agente (executor/revisor) de build pesado complementar.
type ReservasUSContexto struct {
	Agente *ReservaResumo  `json:"agente"`
	Build  *ReservaResumo  `json:"build"`
	Total  int             `json:"total"`
	Trunc  bool            `json:"truncado,omitempty"`
	Todas  []ReservaResumo `json:"todas,omitempty"`
}

// RelatorioContexto separa evento de telemetria, revisão registrada e validação local do arquivo.
type RelatorioContexto struct {
	Status             string          `json:"status"` // revisao_registrada | evento_registrado | nao_registrado
	EventoRegistradoEm *string         `json:"evento_registrado_em"`
	EventoChave        *string         `json:"evento_chave,omitempty"`
	RevisaoRodada      *int            `json:"revisao_rodada"`
	RevisaoResultado   *string         `json:"revisao_resultado"`
	RevisaoSHA         *string         `json:"revisao_sha"`
	RevisaoAchados     *AchadosRevisao `json:"revisao_achados,omitempty"`
	RevisaoEm          *string         `json:"revisao_em"`
	ValidacaoLocal     string          `json:"validacao_local"`
	Origem             string          `json:"origem"`
}

// SHAContextoMR separa os SHAs conhecidos para uma PR/MR com vínculo e instante próprios.
type SHAContextoMR struct {
	CabecaComprovada *string `json:"cabeca_comprovada"`
	Pipeline         *string `json:"pipeline"`
	PipelineID       *int64  `json:"pipeline_id,omitempty"`
	PipelineEm       *string `json:"pipeline_em,omitempty"`
	Despacho         *string `json:"despacho"`
	Revisao          *string `json:"revisao"`
	Status           string  `json:"status"` // alinhado | divergente | desconhecido
}

// CIContextoMR resume a observação de CI de uma PR/MR específica com critério próprio de validade.
type CIContextoMR struct {
	EstadoAceite   *string `json:"estado_aceite"`
	PipelineStatus *string `json:"pipeline_status"`
	PipelineID     *int64  `json:"pipeline_id,omitempty"`
	CheckQuality   *string `json:"check_quality,omitempty"`
	SinaisAtivos   int     `json:"sinais_ativos"`
	Origem         string  `json:"origem"`
	AtualizadoEm   *string `json:"atualizado_em"`
	IdadeS         *int64  `json:"idade_s"`
	PrazoValidadeS int64   `json:"prazo_validade_s"`
	Vencido        bool    `json:"vencido"`
	Erro           *Erro   `json:"erro,omitempty"`
}

// MRContexto resume uma PR/MR da US com estado, situação, SHA e CI próprios.
type MRContexto struct {
	Ref          string        `json:"ref"`
	URL          string        `json:"url"`
	Estado       *string       `json:"estado"`
	Precondicao  *string       `json:"precondicao"`
	Pipeline     *string       `json:"pipeline"`
	Aprovacao    *string       `json:"aprovacao"`
	AtualizadoEm *string       `json:"atualizado_em"`
	IdadeS       *int64        `json:"idade_s"`
	Vencido      bool          `json:"vencido"`
	Erro         *Erro         `json:"erro,omitempty"`
	SituacaoEm   *string       `json:"situacao_em,omitempty"`
	SituacaoErro *Erro         `json:"situacao_erro,omitempty"`
	SHA          SHAContextoMR `json:"sha"`
	CI           CIContextoMR  `json:"ci"`
}

// ListaMRsContexto agrupa as PRs/MRs da US com controle de volume.
type ListaMRsContexto struct {
	Total    int          `json:"total"`
	Truncado bool         `json:"truncado"`
	Itens    []MRContexto `json:"itens"`
}

// PendenciaResumo resume uma pendência no contexto compacto.
type PendenciaResumo struct {
	Chave         string  `json:"chave"`
	Tipo          string  `json:"tipo"`
	Estado        string  `json:"estado"`
	Texto         string  `json:"texto,omitempty"`
	RespondidaPor *string `json:"respondida_por,omitempty"`
	AbertaEm      string  `json:"aberta_em,omitempty"`
}

// PendenciasContexto resume contagens e lista limitada de pendências da US.
type PendenciasContexto struct {
	Abertas     int               `json:"abertas"`
	Respondidas int               `json:"respondidas"`
	Resolvidas  int               `json:"resolvidas"`
	Total       int               `json:"total"`
	Truncado    bool              `json:"truncado"`
	Itens       []PendenciaResumo `json:"itens"`
}

// ListaTextoLimitada representa uma lista de strings com corte explícito.
type ListaTextoLimitada struct {
	Total    int      `json:"total"`
	Truncado bool     `json:"truncado"`
	Itens    []string `json:"itens"`
}

// USContexto é a visão compacta (e extensível via --detalhe) de uma US na onda.
type USContexto struct {
	Classificacao   CampoClassificacao `json:"classificacao,omitzero"`
	EsperasTecnicas []EsperaTecnica    `json:"esperas_tecnicas,omitempty"`
	Chave           string             `json:"chave"`
	ID              string             `json:"id"`
	Posicao         int                `json:"posicao"`
	Status          string             `json:"status"`
	Ciclo           int                `json:"ciclo"`
	Rodada          *int               `json:"rodada"`
	EsperaMotivo    *string            `json:"espera_motivo"`
	DependeDe       ListaTextoLimitada `json:"depende_de"`
	BloqueadaPor    ListaTextoLimitada `json:"bloqueada_por"`
	ProximaAcao     AcaoContexto       `json:"proxima_acao"`
	Agente          AgenteContexto     `json:"agente"`
	Atividade       AtividadeContexto  `json:"atividade"`
	Reservas        ReservasUSContexto `json:"reservas"`
	Relatorio       RelatorioContexto  `json:"relatorio"`
	PRs             ListaMRsContexto   `json:"prs"`
	Pendencias      PendenciasContexto `json:"pendencias"`
	Revisoes        []RevisaoRodada    `json:"revisoes,omitempty"`
	Spec            *SpecUS            `json:"spec,omitempty"`
}

// ContextoOnda é a resposta versionada de ConsultarContexto (escopo "onda" ou "us").
type ContextoOnda struct {
	Versao          int                      `json:"versao"`
	GeradoEm        string                   `json:"gerado_em"`
	Escopo          string                   `json:"escopo"` // onda | us
	Detalhes        []string                 `json:"detalhes"`
	Permissoes      PermissoesContexto       `json:"permissoes"`
	Onda            OndaContexto             `json:"onda"`
	ProximaAcaoOnda AcaoContexto             `json:"proxima_acao_onda"`
	TotalUS         int                      `json:"total_us"`
	TruncadoUS      bool                     `json:"truncado_us"`
	US              []USContexto             `json:"us"`
	Fontes          map[string]FonteContexto `json:"fontes"`
	TotalLacunas    int                      `json:"total_lacunas"`
	TruncadoLacunas bool                     `json:"truncado_lacunas"`
	Lacunas         []LacunaContexto         `json:"lacunas"`
}

type opcoesContexto struct {
	detalhes      map[string]bool
	detalhesLista []string
	limiteUS      int
	limiteItens   int
	limiteDeps    int
	limiteLacunas int
	limiteTexto   int
}

func validarFiltroContexto(f FiltroContexto) (opcoesContexto, error) {
	if f.OndaID < 0 {
		return opcoesContexto{}, uso("id da onda inválido", "informe um número inteiro positivo")
	}
	if f.LimiteUS < 0 || f.LimiteUS > LimiteUSMax {
		return opcoesContexto{}, uso(fmt.Sprintf("--limite-us %d fora do intervalo (1 a %d)", f.LimiteUS, LimiteUSMax), "")
	}
	if f.LimiteItens < 0 || f.LimiteItens > LimiteItensMax {
		return opcoesContexto{}, uso(fmt.Sprintf("--limite-itens %d fora do intervalo (1 a %d)", f.LimiteItens, LimiteItensMax), "")
	}
	if f.LimiteDeps < 0 || f.LimiteDeps > LimiteDepsMax {
		return opcoesContexto{}, uso(fmt.Sprintf("--limite-deps %d fora do intervalo (1 a %d)", f.LimiteDeps, LimiteDepsMax), "")
	}
	if f.LimiteLacunas < 0 || f.LimiteLacunas > LimiteLacunasMax {
		return opcoesContexto{}, uso(fmt.Sprintf("--limite-lacunas %d fora do intervalo (1 a %d)", f.LimiteLacunas, LimiteLacunasMax), "")
	}
	if f.LimiteTexto < 0 || f.LimiteTexto > LimiteTextoMax {
		return opcoesContexto{}, uso(fmt.Sprintf("--limite-texto %d fora do intervalo (1 a %d)", f.LimiteTexto, LimiteTextoMax), "")
	}
	dets := map[string]bool{}
	var lista []string
	for _, raw := range f.Detalhes {
		for _, p := range strings.Split(raw, ",") {
			p = strings.ToLower(strings.TrimSpace(p))
			if p == "" {
				continue
			}
			if !contem(BlocosDetalheContexto, p) {
				return opcoesContexto{}, uso(fmt.Sprintf("--detalhe %q inválido", p), "use "+strings.Join(BlocosDetalheContexto, ", "))
			}
			if !dets[p] {
				dets[p] = true
				lista = append(lista, p)
			}
		}
	}
	if dets["tudo"] {
		for _, b := range BlocosDetalheContexto {
			if b != "tudo" {
				dets[b] = true
			}
		}
	}
	sort.Strings(lista)
	if len(lista) == 0 {
		lista = []string{}
	}
	op := opcoesContexto{
		detalhes:      dets,
		detalhesLista: lista,
		limiteUS:      f.LimiteUS,
		limiteItens:   f.LimiteItens,
		limiteDeps:    f.LimiteDeps,
		limiteLacunas: f.LimiteLacunas,
		limiteTexto:   f.LimiteTexto,
	}
	if op.limiteUS == 0 {
		op.limiteUS = LimiteUSPadrao
	}
	if op.limiteDeps == 0 {
		op.limiteDeps = LimiteDepsPadrao
	}
	if op.limiteLacunas == 0 {
		op.limiteLacunas = LimiteLacunasPadrao
	}
	if op.limiteTexto == 0 {
		op.limiteTexto = LimiteTextoPadrao
	}
	return op, nil
}

func (o opcoesContexto) limitePara(bloco string) int {
	if o.limiteItens > 0 {
		return o.limiteItens
	}
	if o.detalhes[bloco] {
		return LimiteItensDetalhe
	}
	return LimiteItensPadrao
}

func truncarRunas(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteRune('…')
	return b.String()
}

func truncarOpt(s *string, max int) *string {
	if s == nil {
		return nil
	}
	t := truncarRunas(*s, max)
	return &t
}

func limitarStrings(xs []string, max int) ListaTextoLimitada {
	total := len(xs)
	if total == 0 {
		return ListaTextoLimitada{Total: 0, Truncado: false, Itens: []string{}}
	}
	if total <= max {
		cp := make([]string, total)
		copy(cp, xs)
		return ListaTextoLimitada{Total: total, Truncado: false, Itens: cp}
	}
	cp := make([]string, max)
	copy(cp, xs[:max])
	return ListaTextoLimitada{Total: total, Truncado: true, Itens: cp}
}

func avaliarInstante(escopo, campo string, ts *string, agora time.Time, prazo time.Duration, lacunas *[]LacunaContexto) (idadeS *int64, vencido bool) {
	if ts == nil || strings.TrimSpace(*ts) == "" {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: escopo, Campo: campo, Codigo: "data_ausente",
			Motivo: "instante de atualização ausente",
		})
		return nil, false
	}
	t, ok := parseInstante(*ts)
	if !ok {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: escopo, Campo: campo, Codigo: "data_invalida",
			Motivo: "instante de atualização ilegível",
		})
		return nil, false
	}
	if t.After(agora) {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: escopo, Campo: campo, Codigo: "data_futura_incoerente",
			Motivo: "instante de atualização está no futuro em relação ao relógio do servidor",
		})
		return nil, false
	}
	d := agora.Sub(t)
	s := int64(d / time.Second)
	return &s, prazo > 0 && d > prazo
}

// ConsultarContexto devolve o contexto compacto de uma onda ou US numa única transação
// REPEATABLE READ somente leitura, aplicando papel.go, escopo de máquina e elegibilidade antes
// de qualquer corte de volume.
func (s *Store) ConsultarContexto(ctx context.Context, coord *Coordenador, f FiltroContexto) (ContextoOnda, error) {
	op, err := validarFiltroContexto(f)
	if err != nil {
		return ContextoOnda{}, err
	}
	agora := time.Now().UTC()
	if s.Now != nil {
		agora = s.Now().UTC()
	}
	var out ContextoOnda
	err = s.ler(ctx, func(tx *tx) error {
		escopo := "onda"
		var ondaID int64
		var usAlvoChave string
		if f.US != nil {
			escopo = "us"
			alvo, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			if f.OndaID > 0 && alvo.ondaID != f.OndaID {
				return ondaNaoEncontrada(f.OndaID)
			}
			ondaID = alvo.ondaID
			usAlvoChave = alvo.Chave()
		} else if f.OndaID > 0 {
			if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
				return err
			}
			ondaID = f.OndaID
		} else {
			if coord == nil {
				return uso("onda não informada e coordenador não resolvido", "informe o id da onda ou use --coord <nome>")
			}
			filtro, extra := condicaoDono(ctx, "dono_id")
			rows, err := tx.QueryContext(ctx, `SELECT id FROM onda WHERE coordenador = ? AND encerrada_em IS NULL`+filtro+` ORDER BY id`, append([]any{coord.Nome}, extra...)...)
			if err != nil {
				return err
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if err := rows.Err(); err != nil {
				return err
			}
			switch len(ids) {
			case 0:
				return naoEncontrado("nenhuma onda aberta para o coordenador "+coord.Nome, "crie uma onda ou informe o id explicitamente")
			case 1:
				ondaID = ids[0]
			default:
				return uso(fmt.Sprintf("o coordenador %s tem %d ondas abertas", coord.Nome, len(ids)), "informe o id da onda explicitamente")
			}
		}

		ondas, err := s.carregarOndas(ctx, tx, `WHERE id = ?`, ondaID)
		if err != nil {
			return err
		}
		if len(ondas) == 0 {
			return ondaNaoEncontrada(ondaID)
		}
		o := ondas[0]

		// Permissões efetivas derivadas exclusivamente de papel.go.
		donoID := ""
		if o.Dono != nil {
			donoID = o.Dono.ID
		}
		podeOperar := ehDono(ctx, donoID)
		papelUsuario := "interno"
		if u, ok := UsuarioDoContexto(ctx); ok {
			if u.Gerente {
				papelUsuario = "gerente"
			} else {
				papelUsuario = "desenvolvedor"
			}
		}
		perms := PermissoesContexto{
			PapelUsuario:       papelUsuario,
			PodeOperar:         podeOperar,
			SomenteComunicacao: !podeOperar,
		}

		var lacunas []LacunaContexto
		var maquinaID int64
		var maqResumo *MaquinaResumo
		maquinaOnline := true
		if o.Maquina != nil {
			maquinaID = o.Maquina.ID
			maquinaOnline = o.Maquina.Online
			maqResumo = &MaquinaResumo{ID: o.Maquina.ID, Nome: o.Maquina.Nome, Online: o.Maquina.Online}
			if !o.Maquina.Online {
				lacunas = append(lacunas, LacunaContexto{
					Escopo: "onda", Campo: "maquina", Codigo: "maquina_offline",
					Motivo: fmt.Sprintf("máquina %s está offline; atividade local do Herdr não é atual", o.Maquina.Nome),
				})
			}
		} else {
			lacunas = append(lacunas, LacunaContexto{
				Escopo: "onda", Campo: "maquina", Codigo: "maquina_ausente",
				Motivo: "onda sem máquina executora registrada",
			})
		}

		// Cache do Herdr da máquina executora da onda (nunca de outra máquina).
		herdrCache, err := carregarCacheUnico(ctx, tx, FonteHerdr, chaveHerdr(maquinaID))
		if err != nil {
			return err
		}
		var sessaoHerdr *SessaoHerdr
		if herdrCache != nil && len(herdrCache.Valor) > 0 {
			var sh SessaoHerdr
			if json.Unmarshal(herdrCache.Valor, &sh) == nil {
				sessaoHerdr = &sh
			}
		}
		var coordPaneRef *string
		if cp, err := paneDeAviso(ctx, tx, o.ID); err != nil {
			return err
		} else if cp != nil && *cp != "" {
			ref := *cp
			if sessaoHerdr != nil {
				ref = sessaoHerdr.Referencia(*cp)
			}
			coordPaneRef = &ref
		}

		// Reservas ativas (incluindo vencidas retidas) da onda.
		reservasPorUS, err := carregarReservasAtivasOnda(ctx, tx, o.ID, agora)
		if err != nil {
			return err
		}

		// Controles de despacho recentes da onda.
		despachosPorUS, err := carregarDespachosOnda(ctx, tx, o.ID)
		if err != nil {
			return err
		}

		// Observações de CI por MR URL no escopo da onda (dono e máquina).
		ciPorMR, sinaisPorObs, err := carregarCIOnda(ctx, tx, donoID, maquinaID, o.US)
		if err != nil {
			return err
		}

		// Avaliar fontes globais da onda com o mesmo relógio fixo.
		fontes := montarFontesContexto(agora, o, herdrCache, maquinaOnline, &lacunas)
		herdrFonte := fontes[FonteHerdr]

		// Elegibilidade sobre a onda inteira ANTES de qualquer corte de paginação (C2).
		prox := proxima(o)
		elegivelSet := map[string]bool{}
		for _, ch := range prox.Elegiveis {
			elegivelSet[ch] = true
		}
		bloqueioPorUS := map[string]string{}
		for _, b := range prox.Bloqueadas {
			bloqueioPorUS[b.US] = b.Motivo
		}
		var usEmAndamento []string
		for _, u := range o.US {
			if u.Status != "done" && u.Status != "wait" {
				usEmAndamento = append(usEmAndamento, u.Chave)
			}
		}
		encerramento := EncerramentoDe(o)
		ordemDiario, err := carregarOrdemDiarioOnda(ctx, tx, o.ID)
		if err != nil {
			return err
		}

		// Montar todas as US na ordem da onda antes de recortar.
		porUS := map[string][]EsperaTecnica{}
		if s.ultima >= 34 {
			esperas, err := s.esperasTx(ctx, tx, o.ID, `AND e.encerrada_em IS NULL AND EXISTS (
 SELECT 1 FROM us u WHERE (u.onda_id,u.projeto,u.ref,u.ciclo)=(e.onda_id,e.projeto,e.ref,e.ciclo)
 AND u.status<>'done') ORDER BY e.id`)
			if err != nil {
				return err
			}
			for _, e := range esperas {
				k := refs.US{Projeto: e.Projeto, Ref: e.Ref}.Chave()
				porUS[k] = append(porUS[k], e)
			}
		}
		todasUS := make([]USContexto, 0, len(o.US))
		for _, u := range o.US {
			uc := montarUSContexto(u, o, op, agora, perms, sessaoHerdr, herdrFonte, maquinaOnline,
				reservasPorUS[u.Chave], despachosPorUS[u.Chave], ciPorMR, sinaisPorObs,
				elegivelSet[u.Chave], bloqueioPorUS[u.ID], usEmAndamento, encerramento, ordemDiario, &lacunas)
			uc.EsperasTecnicas = porUS[u.Chave]

			todasUS = append(todasUS, uc)
		}

		// Derivar próxima ação da onda a partir das US completas (mesma decisão nos dois níveis).
		proxOnda := derivarProximaAcaoOnda(o, todasUS, prox, encerramento, perms)

		// Recortar US conforme escopo e limite.
		var usVisiveis []USContexto
		totalUS := len(todasUS)
		truncadoUS := false
		if escopo == "us" {
			for _, uc := range todasUS {
				if uc.Chave == usAlvoChave {
					usVisiveis = []USContexto{uc}
					break
				}
			}
			totalUS = len(usVisiveis)
		} else {
			if len(todasUS) > op.limiteUS {
				usVisiveis = todasUS[:op.limiteUS]
				truncadoUS = true
			} else {
				usVisiveis = todasUS
			}
		}

		if s.incluiClassificacao(ctx) {
			hist, err := lerClassificacoes(ctx, tx, " AND o.id=? AND c.ciclo=u.ciclo AND c.dono_id=COALESCE(o.dono_id,'')", o.ID)
			if err != nil {
				return err
			}
			porUS := map[string]*Classificacao{}
			for k, c := range hist {
				porUS[refs.US{Projeto: k.projeto, Ref: k.ref}.Chave()] = c
			}
			for i := range usVisiveis {
				usVisiveis[i].Classificacao = CampoClassificacao{true, porUS[usVisiveis[i].Chave]}
			}
		}
		// Limitar lacunas.
		if lacunas == nil {
			lacunas = []LacunaContexto{}
		}
		totalLacunas := len(lacunas)
		truncadoLacunas := false
		if len(lacunas) > op.limiteLacunas {
			lacunas = lacunas[:op.limiteLacunas]
			truncadoLacunas = true
		}

		out = ContextoOnda{
			Versao:     VersaoContexto,
			GeradoEm:   agora.Format(time.RFC3339),
			Escopo:     escopo,
			Detalhes:   op.detalhesLista,
			Permissoes: perms,
			Onda: OndaContexto{
				ID:              o.ID,
				Nome:            o.Nome,
				Titulo:          truncarRunas(o.Titulo, op.limiteTexto),
				Coordenador:     o.Coordenador,
				CoordenadorPane: coordPaneRef,
				AutorizacaoAte:  o.AutorizacaoAte,
				Limite:          Limites[o.AutorizacaoAte],
				Ordem:           o.Ordem,
				CriadaEm:        o.CriadaEm,
				EncerradaEm:     o.EncerradaEm,
				Maquina:         maqResumo,
			},
			ProximaAcaoOnda: proxOnda,
			TotalUS:         totalUS,
			TruncadoUS:      truncadoUS,
			US:              usVisiveis,
			Fontes:          fontes,
			TotalLacunas:    totalLacunas,
			TruncadoLacunas: truncadoLacunas,
			Lacunas:         lacunas,
		}
		return nil
	})
	return out, err
}

func carregarCacheUnico(ctx context.Context, q querier, fonte, chave string) (*Cache, error) {
	var c Cache
	var valor, codigo, mensagem, em *string
	err := q.QueryRowContext(ctx, `SELECT chave, valor, valor_em, consultado_em, erro_codigo, erro_mensagem, erro_em FROM cache WHERE fonte = ? AND chave = ?`, fonte, chave).
		Scan(&c.Chave, &valor, &c.ValorEm, &c.ConsultadoEm, &codigo, &mensagem, &em)
	if semLinha(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if valor != nil {
		c.Valor = json.RawMessage(*valor)
	}
	c.Erro = erroDe(codigo, mensagem, em)
	return &c, nil
}

func carregarReservasAtivasOnda(ctx context.Context, q querier, ondaID int64, agora time.Time) (map[string][]ReservaResumo, error) {
	out := map[string][]ReservaResumo{}
	rows, err := q.QueryContext(ctx, `SELECT id, projeto, ref, classe, estado, dono, geracao, pane_id, worktree, vence_em, criada_em
		FROM reserva WHERE onda_id = ? AND estado = ? ORDER BY geracao DESC, id DESC`, ondaID, ReservaAtiva)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r ReservaResumo
		var projeto string
		var ref int
		if err := rows.Scan(&r.ID, &projeto, &ref, &r.Classe, &r.Estado, &r.Dono, &r.Geracao, &r.PaneID, &r.Worktree, &r.VenceEm, &r.CriadaEm); err != nil {
			return nil, err
		}
		if t, ok := parseInstante(r.VenceEm); ok && !t.After(agora) {
			r.ExpiradaRetida = true
		}
		ch := refs.US{Projeto: projeto, Ref: ref}.Chave()
		out[ch] = append(out[ch], r)
	}
	return out, rows.Err()
}

type ordemDiarioOnda struct {
	reservas   map[int64]int64
	telemetria map[string]int64
}

func carregarOrdemDiarioOnda(ctx context.Context, q querier, ondaID int64) (ordemDiarioOnda, error) {
	out := ordemDiarioOnda{
		reservas:   map[int64]int64{},
		telemetria: map[string]int64{},
	}
	rows, err := q.QueryContext(ctx, `SELECT id, COALESCE(projeto, ''), COALESCE(ref, 0), tipo, COALESCE(detalhe, '')
		FROM evento WHERE onda_id = ? AND tipo IN ('reserva.criar', 'us.telemetria') ORDER BY id ASC`, ondaID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var projeto, tipo, detalhe string
		var ref int
		if err := rows.Scan(&id, &projeto, &ref, &tipo, &detalhe); err != nil {
			return out, err
		}
		if detalhe == "" {
			continue
		}
		switch tipo {
		case "reserva.criar":
			var d struct {
				ID int64 `json:"id"`
			}
			if json.Unmarshal([]byte(detalhe), &d) == nil && d.ID > 0 {
				out.reservas[d.ID] = id
			}
		case "us.telemetria":
			var d struct {
				Tipo  string `json:"tipo"`
				Chave string `json:"chave"`
			}
			if json.Unmarshal([]byte(detalhe), &d) == nil && d.Tipo == "relatorio_disponivel" && d.Chave != "" && projeto != "" && ref > 0 {
				usChave := refs.US{Projeto: projeto, Ref: ref}.Chave()
				out.telemetria[usChave+"\x00"+d.Chave] = id
			}
		}
	}
	return out, rows.Err()
}

func carregarDespachosOnda(ctx context.Context, q querier, ondaID int64) (map[string][]ControleDespacho, error) {
	out := map[string][]ControleDespacho{}
	rows, err := q.QueryContext(ctx, `SELECT id, reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada,
		COALESCE(sha, ''), politica, hash_politica, escopo, excecao_familia,
		esperado_harness, esperado_modelo, COALESCE(esperado_esforco, ''), esperado_familia,
		conferido, divergencia, pane_observado, modelo_observado, esforco_observado, motivo, resolvido_em, criado_em, atualizado_em
		FROM despacho_controle WHERE onda_id = ? ORDER BY id DESC`, ondaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d ControleDespacho
		if err := rows.Scan(&d.ID, &d.ReservaID, &d.Geracao, &d.OndaID, &d.Projeto, &d.Ref, &d.Ciclo, &d.Papel, &d.Rodada,
			&d.SHA, &d.Politica, &d.HashPolitica, &d.Escopo, &d.ExcecaoFamilia,
			&d.EsperadoHarness, &d.EsperadoModelo, &d.EsperadoEsforco, &d.EsperadoFamilia,
			&d.Conferido, &d.Divergencia, &d.PaneObservado, &d.ModeloObservado, &d.EsforcoObservado, &d.Motivo, &d.ResolvidoEm, &d.CriadoEm, &d.AtualizadoEm); err != nil {
			return nil, err
		}
		ch := refs.US{Projeto: d.Projeto, Ref: d.Ref}.Chave()
		out[ch] = append(out[ch], d)
	}
	return out, rows.Err()
}

func carregarCIOnda(ctx context.Context, q querier, donoID string, maquinaID int64, us []US) (map[string]ObservacaoCI, map[int64]int, error) {
	obsPorMR := map[string]ObservacaoCI{}
	sinaisPorObs := map[int64]int{}
	urls := map[string]bool{}
	for _, u := range us {
		for _, m := range u.MRs {
			urls[m.URL] = true
		}
	}
	if len(urls) == 0 {
		return obsPorMR, sinaisPorObs, nil
	}
	for rawURL := range urls {
		var obs ObservacaoCI
		var errCod, errMsg *string
		var checkQ *string
		// Escopo estrito por dono e máquina da onda; ordena por instante real da pipeline (não por ordem de chegada).
		err := q.QueryRowContext(ctx, `SELECT id, forja, instancia, projeto, mr_iid, mr_url, sha, pipeline_id, pipeline_status,
			estado_aceite, check_quality_status, pipeline_criada_em, primeira_observacao_em,
			ultimo_erro_codigo, ultimo_erro_mensagem, ultimo_erro_em, atualizada_em
			FROM ci_observacao
			WHERE mr_url = ? AND COALESCE(dono_id, '') = ? AND maquina_id = ?
			ORDER BY COALESCE(pipeline_criada_em, primeira_observacao_em) DESC, pipeline_id DESC, id DESC
			LIMIT 1`, rawURL, donoID, maquinaID).
			Scan(&obs.ID, &obs.Forja, &obs.Instancia, &obs.Projeto, &obs.MRIID, &obs.MRURL, &obs.SHA, &obs.PipelineID, &obs.PipelineStatus,
				&obs.EstadoAceite, &checkQ, &obs.PipelineCriadaEm, &obs.PrimeiraObservacaoEm,
				&errCod, &errMsg, &obs.UltimoErroEm, &obs.AtualizadaEm)
		if semLinha(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if checkQ != nil {
			obs.CheckQualityStatus = *checkQ
		}
		if errCod != nil {
			obs.UltimoErroCodigo = *errCod
		}
		if errMsg != nil {
			obs.UltimoErroMensagem = *errMsg
		}
		obsPorMR[rawURL] = obs
		var nSinais int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM ci_sinal WHERE observacao_id = ?`, obs.ID).Scan(&nSinais); err != nil {
			return nil, nil, err
		}
		sinaisPorObs[obs.ID] = nSinais
	}
	return obsPorMR, sinaisPorObs, nil
}

func montarFontesContexto(agora time.Time, o Onda, herdrCache *Cache, maquinaOnline bool, lacunas *[]LacunaContexto) map[string]FonteContexto {
	agoraStr := agora.Format(time.RFC3339)
	zero := int64(0)
	prazoHerdr := int64(PrazoVencido[FonteHerdr] / time.Second)
	prazoMR := int64(PrazoVencido[FonteMR] / time.Second)
	prazoTaiga := int64(PrazoVencido[FonteTaiga] / time.Second)

	fontes := map[string]FonteContexto{
		"central": {
			Origem:       "central",
			AtualizadoEm: &agoraStr,
			IdadeS:       &zero,
			Vencido:      false,
		},
	}

	// Herdr
	hf := FonteContexto{Origem: "cache_herdr", PrazoValidadeS: &prazoHerdr}
	if herdrCache == nil {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: "onda", Campo: "fonte.herdr", Codigo: "fonte_sem_cache",
			Motivo: "nenhuma leitura do Herdr registrada para a máquina desta onda",
		})
	} else {
		hf.AtualizadoEm = herdrCache.ValorEm
		if herdrCache.ConsultadoEm != "" {
			c := herdrCache.ConsultadoEm
			hf.UltimaTentativaEm = &c
		}
		hf.Erro = herdrCache.Erro
		hf.IdadeS, hf.Vencido = avaliarInstante("onda", "fonte.herdr", herdrCache.ValorEm, agora, PrazoVencido[FonteHerdr], lacunas)
		if !maquinaOnline {
			hf.Vencido = true
		}
		if hf.Vencido {
			*lacunas = append(*lacunas, LacunaContexto{
				Escopo: "onda", Campo: "fonte.herdr", Codigo: "cache_vencido",
				Motivo: "cache do Herdr passou do prazo de validade (15 s) ou máquina offline",
			})
		}
	}
	fontes[FonteHerdr] = hf

	// MR (mais antiga entre as MRs da onda para refletir frescor conservador)
	mf := FonteContexto{Origem: "cache_mr", PrazoValidadeS: &prazoMR}
	var mrMaisAntiga *string
	var mrErro *Erro
	temMR := false
	for _, u := range o.US {
		for _, m := range u.MRs {
			temMR = true
			if m.AtualizadoEm != nil && (mrMaisAntiga == nil || *m.AtualizadoEm < *mrMaisAntiga) {
				v := *m.AtualizadoEm
				mrMaisAntiga = &v
			}
			if m.Erro != nil && mrErro == nil {
				mrErro = m.Erro
			}
		}
	}
	if temMR {
		mf.AtualizadoEm = mrMaisAntiga
		mf.Erro = mrErro
		mf.IdadeS, mf.Vencido = avaliarInstante("onda", "fonte.mr", mrMaisAntiga, agora, PrazoVencido[FonteMR], lacunas)
	}
	fontes[FonteMR] = mf

	// Taiga
	tf := FonteContexto{Origem: "cache_taiga", PrazoValidadeS: &prazoTaiga}
	var taigaMaisAntiga *string
	var taigaErro *Erro
	for _, u := range o.US {
		if u.Taiga.AtualizadoEm != nil && (taigaMaisAntiga == nil || *u.Taiga.AtualizadoEm < *taigaMaisAntiga) {
			v := *u.Taiga.AtualizadoEm
			taigaMaisAntiga = &v
		}
		if u.Taiga.Erro != nil && taigaErro == nil {
			taigaErro = u.Taiga.Erro
		}
	}
	if taigaMaisAntiga != nil || taigaErro != nil {
		tf.AtualizadoEm = taigaMaisAntiga
		tf.Erro = taigaErro
		tf.IdadeS, tf.Vencido = avaliarInstante("onda", "fonte.taiga", taigaMaisAntiga, agora, PrazoVencido[FonteTaiga], lacunas)
	}
	fontes[FonteTaiga] = tf

	return fontes
}

func montarUSContexto(
	u US,
	o Onda,
	op opcoesContexto,
	agora time.Time,
	perms PermissoesContexto,
	sessaoHerdr *SessaoHerdr,
	herdrFonte FonteContexto,
	maquinaOnline bool,
	reservas []ReservaResumo,
	despachos []ControleDespacho,
	ciPorMR map[string]ObservacaoCI,
	sinaisPorObs map[int64]int,
	elegivel bool,
	motivoBloqueio string,
	usEmAndamento []string,
	encerramento *Encerramento,
	ordem ordemDiarioOnda,
	lacunas *[]LacunaContexto,
) USContexto {
	// Reservas: separar agente (executor/revisor) de build_pesado.
	var resAgente, resBuild *ReservaResumo
	for i := range reservas {
		r := reservas[i]
		if r.Classe == ClasseBuildPesado {
			if resBuild == nil {
				cp := r
				resBuild = &cp
			}
		} else {
			if resAgente == nil {
				cp := r
				resAgente = &cp
			}
		}
	}
	resCtx := ReservasUSContexto{
		Agente: resAgente,
		Build:  resBuild,
		Total:  len(reservas),
	}
	if op.detalhes["reservas"] && len(reservas) > 0 {
		lim := op.limitePara("reservas")
		if len(reservas) > lim {
			resCtx.Todas = reservas[:lim]
			resCtx.Trunc = true
		} else {
			resCtx.Todas = reservas
		}
	}

	// Despacho vigente vinculado estritamente a (onda, us, ciclo, papel, rodada, reserva/geracao) (S1).
	var despVigente *ControleDespacho
	for i := range despachos {
		d := despachos[i]
		if d.OndaID != o.ID || d.Ciclo != u.Ciclo {
			continue
		}
		if u.Rodada != nil && d.Rodada != *u.Rodada {
			continue
		}
		if u.Papel != nil && d.Papel != *u.Papel {
			continue
		}
		if resAgente != nil {
			if d.ReservaID == resAgente.ID && d.Geracao == resAgente.Geracao {
				cp := d
				despVigente = &cp
				break
			}
			continue
		}
		if u.Rodada != nil && u.Papel != nil && u.PaneID != nil && d.PaneObservado != nil && *d.PaneObservado == *u.PaneID {
			cp := d
			despVigente = &cp
			break
		}
	}

	// Agente: separa escolhido vs observado (C3).
	agente := AgenteContexto{
		PaneID:      u.PaneID,
		Papel:       u.Papel,
		Conferencia: "indeterminado",
	}
	if u.PaneID != nil && *u.PaneID != "" {
		ref := *u.PaneID
		if sessaoHerdr != nil {
			ref = sessaoHerdr.Referencia(*u.PaneID)
		}
		agente.Referencia = &ref
	}
	if despVigente != nil {
		id := despVigente.ID
		ger := despVigente.Geracao
		agente.DespachoID = &id
		agente.Geracao = &ger
		if despVigente.EsperadoModelo != "" {
			m := despVigente.EsperadoModelo
			agente.ModeloEscolhido = &m
		}
		if despVigente.EsperadoEsforco != "" {
			e := despVigente.EsperadoEsforco
			agente.EsforcoEscolhido = &e
		}
		if despVigente.Divergencia {
			agente.Conferencia = "divergente"
			agente.ModeloObservado = despVigente.ModeloObservado
			agente.EsforcoObservado = despVigente.EsforcoObservado
		} else if despVigente.Conferido {
			agente.Conferencia = "conferido"
			agente.ModeloObservado = despVigente.ModeloObservado
			agente.EsforcoObservado = despVigente.EsforcoObservado
		}
	} else if u.PaneID != nil && u.Status != "wait" && u.Status != "done" {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: u.Chave, Campo: "agente.modelo_observado", Codigo: "despacho_sem_controle",
			Motivo: "pane ativo sem controle de despacho vinculado ao ciclo/rodada atual; modelo real indeterminado",
		})
	}

	// Atividade do Herdr (C3/S7: máquina offline, cache vencido ou data sem idade válida invalida confirmação atual).
	idadeValida := herdrFonte.IdadeS != nil
	ativ := AtividadeContexto{
		Origem:       herdrFonte.Origem,
		AtualizadoEm: herdrFonte.AtualizadoEm,
		IdadeS:       herdrFonte.IdadeS,
		Vencido:      herdrFonte.Vencido || !maquinaOnline,
	}
	if u.PaneID != nil && *u.PaneID != "" {
		if sessaoHerdr != nil {
			if p, ok := sessaoHerdr.Panes[*u.PaneID]; ok {
				st := p.Status
				ativ.Status = &st
				ativ.Confirmada = maquinaOnline && !herdrFonte.Vencido && idadeValida && st != "" && st != "unknown"
			} else {
				st := "ausente"
				ativ.Status = &st
				ativ.Confirmada = maquinaOnline && !herdrFonte.Vencido && idadeValida
			}
		} else {
			*lacunas = append(*lacunas, LacunaContexto{
				Escopo: u.Chave, Campo: "atividade", Codigo: "herdr_indisponivel",
				Motivo: "pane registrado sem leitura do Herdr disponível",
			})
		}
	}

	// Relatório: vincula estritamente a (onda, ciclo, rodada, papel efetivo, reserva/geração e SHA) atual (S1).
	papelEfetivo := ""
	if u.Papel != nil && strings.TrimSpace(*u.Papel) != "" {
		papelEfetivo = strings.TrimSpace(*u.Papel)
	} else {
		switch u.Status {
		case "plan":
			papelEfetivo = "planejamento"
		case "exec":
			papelEfetivo = "implementacao"
		case "rev":
			papelEfetivo = "revisao"
		}
	}
	rel := RelatorioContexto{
		Status:         "nao_registrado",
		ValidacaoLocal: "nao_verificada_pelo_servidor",
		Origem:         "central",
	}
	var revCicloAtual *RevisaoRodada
	teveRevAnterior := false
	for i := len(u.Revisoes) - 1; i >= 0; i-- {
		r := u.Revisoes[i]
		if r.OndaID != o.ID || r.Ciclo != u.Ciclo {
			teveRevAnterior = true
			continue
		}
		if u.Rodada == nil || r.Rodada != *u.Rodada {
			teveRevAnterior = true
			continue
		}
		// S1: se há uma execução nova ativa (executor) ou revisor com outra reserva/geração,
		// revisão anterior não comprova a tentativa vigente.
		if resAgente != nil {
			if resAgente.Classe == ClasseExecutor {
				teveRevAnterior = true
				continue
			}
			if resAgente.Classe == ClasseRevisor {
				if r.ReservaID == nil || *r.ReservaID != resAgente.ID || r.Geracao == nil || *r.Geracao != resAgente.Geracao {
					teveRevAnterior = true
					continue
				}
			}
		}
		// S1: se há despacho vigente com SHA conhecido, a revisão exige SHA correspondente
		// (revisão sem SHA ou com SHA distinto não comprova a entrega vigente).
		if despVigente != nil && despVigente.SHA != "" {
			if r.SHA == nil || strings.TrimSpace(*r.SHA) == "" || !mesmosSHA(*r.SHA, despVigente.SHA) {
				teveRevAnterior = true
				continue
			}
		}
		cp := r
		revCicloAtual = &cp
		break
	}
	if revCicloAtual != nil {
		rel.Status = "revisao_registrada"
		rd := revCicloAtual.Rodada
		res := revCicloAtual.Resultado
		reg := revCicloAtual.RegistradaEm
		rel.RevisaoRodada = &rd
		rel.RevisaoResultado = &res
		rel.RevisaoSHA = revCicloAtual.SHA
		rel.RevisaoAchados = revCicloAtual.Achados
		rel.RevisaoEm = &reg
	}
	teveEvAnterior := false
	for i := len(u.Telemetria) - 1; i >= 0; i-- {
		ev := u.Telemetria[i]
		if ev.Tipo != "relatorio_disponivel" {
			continue
		}
		if ev.OndaID != o.ID || ev.Ciclo != u.Ciclo {
			teveEvAnterior = true
			continue
		}
		if u.Rodada == nil || ev.Rodada == nil || *ev.Rodada != *u.Rodada {
			teveEvAnterior = true
			continue
		}
		if strings.HasPrefix(ev.Chave, "auto:") || strings.HasPrefix(ev.Chave, "despacho:despacho:") {
			if strVal(ev.Causa) == "entrega_historica" || ev.Papel == nil || papelEfetivo == "" || (resAgente != nil && !mesmaReservaMarco(ev, resAgente.ID)) {
				teveEvAnterior = true
				continue
			}
		}
		// S1: exige correspondência de papel efetivo mesmo quando u.Papel está nulo (inferido de status).
		if papelEfetivo != "" && (ev.Papel == nil || *ev.Papel != papelEfetivo) {
			teveEvAnterior = true
			continue
		}
		// S1 (R5): se há despacho vigente com SHA conhecido e o evento traz SHA divergente, recusar.
		if despVigente != nil && despVigente.SHA != "" && ev.SHA != nil && strings.TrimSpace(*ev.SHA) != "" && !mesmosSHA(*ev.SHA, despVigente.SHA) {
			teveEvAnterior = true
			continue
		}
		ts := ev.ObservadoEm
		if ev.OrigemEm != nil {
			ts = *ev.OrigemEm
		}
		tEv, okEv := parseInstante(ts)
		// S1 (R5): origem ausente, inválida ou no futuro em relação ao relógio da Store não comprova a tentativa atual.
		if !okEv || tEv.After(agora) {
			teveEvAnterior = true
			continue
		}
		// S1 (R5): separa prova de tentativa de mera coincidência temporal (empate no segundo).
		// Usa a ordem causal monotônica do diário (reserva.criar vs us.telemetria) junto ao instante.
		if resAgente != nil && resAgente.CriadaEm != "" {
			tRes, okRes := parseInstante(resAgente.CriadaEm)
			evSeq, okEvSeq := ordem.telemetria[u.Chave+"\x00"+ev.Chave]
			resSeq, okResSeq := ordem.reservas[resAgente.ID]
			if okEvSeq && okResSeq && evSeq <= resSeq {
				// Evento gravado no diário antes (ou na mesma posição) da criação da reserva atual.
				teveEvAnterior = true
				continue
			}
			if okRes {
				if tEv.Before(tRes) {
					teveEvAnterior = true
					continue
				}
				if tEv.Equal(tRes) && !(okEvSeq && okResSeq && evSeq > resSeq) {
					// Empate no mesmo segundo sem prova causal de que o evento ocorreu após a reserva.
					teveEvAnterior = true
					continue
				}
			}
		}
		ch := ev.Chave
		rel.EventoRegistradoEm = &ts
		rel.EventoChave = &ch
		if rel.Status == "nao_registrado" {
			rel.Status = "evento_registrado"
		}
		break
	}
	if rel.Status == "nao_registrado" && (teveRevAnterior || teveEvAnterior) {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: u.Chave, Campo: "relatorio", Codigo: "evidencia_outra_tentativa",
			Motivo: "existe revisão ou evento de outra onda, papel ou rodada; não comprova a tentativa atual",
		})
	}

	// Revisão e despacho vinculados à onda e ciclo atuais (S1/S2).
	// Quando há múltiplas PRs na US, SHA de revisão/despacho da US não possui vínculo por PR (S2).
	var revSHACiclo *string
	if len(u.MRs) == 1 {
		for i := len(u.Revisoes) - 1; i >= 0; i-- {
			r := u.Revisoes[i]
			if r.OndaID == o.ID && r.Ciclo == u.Ciclo && r.SHA != nil && *r.SHA != "" {
				s := *r.SHA
				revSHACiclo = &s
				break
			}
		}
	}
	var despSHA *string
	if len(u.MRs) == 1 && despVigente != nil && despVigente.SHA != "" {
		s := despVigente.SHA
		despSHA = &s
	}
	if len(u.MRs) > 1 {
		*lacunas = append(*lacunas, LacunaContexto{
			Escopo: u.Chave, Campo: "sha", Codigo: "sha_sem_vinculo_por_pr",
			Motivo: "US possui múltiplas PRs; SHA de revisão/despacho da US não é atribuído sem vínculo explícito por PR",
		})
	}

	// PRs/MRs com SHA e CI independentes por MR (C3).
	var mrsOut []MRContexto
	algumSHADivergente := false
	for _, m := range u.MRs {
		idadeMR, vencMR := avaliarInstante(u.Chave, "pr."+m.RefCurta(), m.AtualizadoEm, agora, PrazoVencido[FonteMR], lacunas)
		ciCtx := CIContextoMR{
			Origem:         "observador_ci",
			PrazoValidadeS: int64(PrazoVencidoCI / time.Second),
		}
		shaMR := SHAContextoMR{
			CabecaComprovada: nil, // ValorMR não guarda head da forja
			Despacho:         despSHA,
			Revisao:          revSHACiclo,
			Status:           "desconhecido",
		}
		if obs, ok := ciPorMR[m.URL]; ok {
			est := obs.EstadoAceite
			pst := obs.PipelineStatus
			pid := obs.PipelineID
			ciCtx.EstadoAceite = &est
			ciCtx.PipelineStatus = &pst
			ciCtx.PipelineID = &pid
			if obs.CheckQualityStatus != "" {
				cq := obs.CheckQualityStatus
				ciCtx.CheckQuality = &cq
			}
			ciCtx.SinaisAtivos = sinaisPorObs[obs.ID]
			if obs.AtualizadaEm != "" {
				at := obs.AtualizadaEm
				ciCtx.AtualizadoEm = &at
			}
			ciCtx.IdadeS, ciCtx.Vencido = avaliarInstante(u.Chave, "ci."+m.RefCurta(), ciCtx.AtualizadoEm, agora, PrazoVencidoCI, lacunas)
			if obs.UltimoErroCodigo != "" {
				em := ""
				if obs.UltimoErroEm != nil {
					em = *obs.UltimoErroEm
				}
				ciCtx.Erro = &Erro{Codigo: obs.UltimoErroCodigo, Mensagem: truncarRunas(obs.UltimoErroMensagem, op.limiteTexto), Em: em}
			}
			if obs.SHA != "" {
				sh := obs.SHA
				shaMR.Pipeline = &sh
				shaMR.PipelineID = &pid
				if obs.PipelineCriadaEm != nil {
					shaMR.PipelineEm = obs.PipelineCriadaEm
				} else if obs.PrimeiraObservacaoEm != "" {
					pe := obs.PrimeiraObservacaoEm
					shaMR.PipelineEm = &pe
				}
			}
		} else {
			*lacunas = append(*lacunas, LacunaContexto{
				Escopo: u.Chave, Campo: "ci." + m.RefCurta(), Codigo: "ci_nao_observada",
				Motivo: "nenhuma observação do observador de CI registrada para esta PR/MR",
			})
		}

		// Status de SHA: desconhecido sem par comparável; divergente quando comprovada diferença.
		shaMR.Status = classificarSHA(shaMR)
		if shaMR.Status == "divergente" {
			algumSHADivergente = true
			*lacunas = append(*lacunas, LacunaContexto{
				Escopo: u.Chave, Campo: "sha." + m.RefCurta(), Codigo: "sha_divergente",
				Motivo: "SHA da pipeline diverge do SHA revisado ou despachado; exige nova conferência",
			})
		}
		if m.SituacaoErro != nil {
			*lacunas = append(*lacunas, LacunaContexto{
				Escopo: u.Chave, Campo: "pr." + m.RefCurta() + ".situacao", Codigo: "situacao_mr_desatualizada",
				Motivo: "última consulta de pipeline/aprovação falhou; preservado último valor bom",
			})
		}
		mrsOut = append(mrsOut, MRContexto{
			Ref:          m.RefCurta(),
			URL:          m.URL,
			Estado:       m.Estado,
			Precondicao:  truncarOpt(m.Precondicao, op.limiteTexto),
			Pipeline:     m.Pipeline,
			Aprovacao:    m.Aprovacao,
			AtualizadoEm: m.AtualizadoEm,
			IdadeS:       idadeMR,
			Vencido:      vencMR,
			Erro:         m.Erro,
			SituacaoEm:   m.SituacaoEm,
			SituacaoErro: m.SituacaoErro,
			SHA:          shaMR,
			CI:           ciCtx,
		})
	}
	// Expansão de PRs quando --detalhe mr OU --detalhe ci for pedido (S6).
	limMR := op.limitePara("mr")
	if op.detalhes["ci"] && op.limitePara("ci") > limMR {
		limMR = op.limitePara("ci")
	}
	prsCtx := ListaMRsContexto{Total: len(mrsOut), Itens: []MRContexto{}}
	if len(mrsOut) > limMR {
		prsCtx.Itens = mrsOut[:limMR]
		prsCtx.Truncado = true
	} else if len(mrsOut) > 0 {
		prsCtx.Itens = mrsOut
	}

	// Pendências: distingue aberta, respondida (aguarda ação/resolução) e resolvida (C2/C3).
	var pAbertas, pRespondidas, pResolvidas int
	var pAtivas []PendenciaResumo
	for _, p := range u.Pendencias {
		switch p.Estado {
		case EstadoAberta:
			pAbertas++
		case EstadoRespondida:
			pRespondidas++
		default:
			pResolvidas++
		}
		if p.Aberta || op.detalhes["pendencias"] {
			pr := PendenciaResumo{
				Chave:         p.Chave,
				Tipo:          p.Tipo,
				Estado:        p.Estado,
				RespondidaPor: p.RespondidaPor,
				AbertaEm:      p.AbertaEm,
			}
			if op.detalhes["pendencias"] {
				pr.Texto = truncarRunas(p.Texto, op.limiteTexto)
			}
			pAtivas = append(pAtivas, pr)
		}
	}
	limPend := op.limitePara("pendencias")
	pendCtx := PendenciasContexto{
		Abertas:     pAbertas,
		Respondidas: pRespondidas,
		Resolvidas:  pResolvidas,
		Total:       len(u.Pendencias),
		Itens:       []PendenciaResumo{},
	}
	if len(pAtivas) > limPend {
		pendCtx.Itens = pAtivas[:limPend]
		pendCtx.Truncado = true
	} else if len(pAtivas) > 0 {
		pendCtx.Itens = pAtivas
	}

	// Bloqueios da US.
	var bloqueios []string
	if motivoBloqueio != "" {
		bloqueios = append(bloqueios, truncarRunas(motivoBloqueio, op.limiteTexto))
	}
	if u.Status == "wait" && o.Ordem == "estrita" && len(usEmAndamento) > 0 {
		bloqueios = append(bloqueios, "ordem estrita: em andamento "+strings.Join(usEmAndamento, ", "))
	}

	// Próxima ação elegível da US (C2 + B3 + M2 + C1 restrição de papel).
	acaoUS := derivarProximaAcaoUS(u, o, perms, elegivel, motivoBloqueio, resAgente, ativ, pAbertas, pRespondidas, algumSHADivergente, encerramento)
	acaoUS.Motivo = truncarRunas(acaoUS.Motivo, op.limiteTexto)

	uc := USContexto{
		Chave:        u.Chave,
		ID:           u.ID,
		Posicao:      u.Posicao,
		Status:       u.Status,
		Ciclo:        u.Ciclo,
		Rodada:       u.Rodada,
		EsperaMotivo: truncarOpt(u.EsperaMotivo, op.limiteTexto),
		DependeDe:    limitarStrings(u.DependeDe, op.limiteDeps),
		BloqueadaPor: limitarStrings(bloqueios, op.limiteDeps),
		ProximaAcao:  acaoUS,
		Agente:       agente,
		Atividade:    ativ,
		Reservas:     resCtx,
		Relatorio:    rel,
		PRs:          prsCtx,
		Pendencias:   pendCtx,
	}
	if op.detalhes["revisoes"] && len(u.Revisoes) > 0 {
		limRev := op.limitePara("revisoes")
		if len(u.Revisoes) > limRev {
			uc.Revisoes = u.Revisoes[len(u.Revisoes)-limRev:]
		} else {
			uc.Revisoes = u.Revisoes
		}
	}
	if op.detalhes["spec"] {
		uc.Spec = u.Spec
	}
	return uc
}

func classificarSHA(s SHAContextoMR) string {
	// Compara TODOS os pares de fontes comprovadas disponíveis (S2): conflito entre dois SHAs
	// completos prevalece sobre qualquer prefixo comum, independente da ordem.
	var comparaveis []string
	add := func(v *string) {
		if v == nil || strings.TrimSpace(*v) == "" {
			return
		}
		comparaveis = append(comparaveis, strings.ToLower(strings.TrimSpace(*v)))
	}
	add(s.CabecaComprovada)
	add(s.Pipeline)
	add(s.Despacho)
	add(s.Revisao)
	if len(comparaveis) < 2 {
		return "desconhecido"
	}
	for i := 0; i < len(comparaveis); i++ {
		for j := i + 1; j < len(comparaveis); j++ {
			if !mesmosSHA(comparaveis[i], comparaveis[j]) {
				return "divergente"
			}
		}
	}
	return "alinhado"
}

func mesmosSHA(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	n := min(len(a), len(b))
	return n >= 7 && a[:n] == b[:n]
}

func derivarProximaAcaoUS(
	u US,
	o Onda,
	perms PermissoesContexto,
	elegivel bool,
	motivoBloqueio string,
	resAgente *ReservaResumo,
	ativ AtividadeContexto,
	pAbertas, pRespondidas int,
	shaDivergente bool,
	encerramento *Encerramento,
) AcaoContexto {
	restringir := func(a AcaoContexto, operacional bool) AcaoContexto {
		if operacional && perms.SomenteComunicacao {
			a.RestritaPorPapel = true
		}
		return a
	}

	if o.EncerradaEm != nil {
		return AcaoContexto{Acao: "onda_encerrada", Motivo: "onda encerrada em " + *o.EncerradaEm}
	}
	if pRespondidas > 0 {
		return restringir(AcaoContexto{
			Acao:   "resolver_pendencia",
			Motivo: fmt.Sprintf("%d pendência(s) respondida(s) aguardando ação e resolução", pRespondidas),
		}, true)
	}
	if pAbertas > 0 && u.Status != "done" {
		return AcaoContexto{
			Acao:   "responder_pendencia",
			Motivo: fmt.Sprintf("%d pendência(s) aberta(s) aguardando resposta humana", pAbertas),
		}
	}
	if resAgente != nil && resAgente.ExpiradaRetida {
		return restringir(AcaoContexto{
			Acao:   "reconciliar_reserva",
			Motivo: fmt.Sprintf("reserva #%d vencida retida; reconcilie o pane antes de reatribuir", resAgente.ID),
		}, true)
	}

	if u.vetoTecnico {
		ch := u.Chave
		return restringir(AcaoContexto{Acao: "reavaliar_impedimento", US: &ch, Motivo: "espera técnica ou veto da classe"}, true)
	}
	switch u.Status {
	case "done":
		if encerramento != nil && encerramento.Pronta {
			return restringir(AcaoContexto{Acao: "encerrar_onda", Motivo: encerramento.Passo}, true)
		}
		if o.AutorizacaoAte == "merge" {
			for _, m := range u.MRs {
				if m.Estado == nil || (*m.Estado != "mesclada" && *m.Estado != "fechada") {
					return restringir(AcaoContexto{Acao: "aguardar_merge", Motivo: "aguardando merge da MR " + m.RefCurta()}, true)
				}
			}
		}
		return AcaoContexto{Acao: "concluida", Motivo: "US concluída até " + o.AutorizacaoAte}

	case "wait":
		if u.EsperaMotivo != nil && strings.TrimSpace(*u.EsperaMotivo) != "" {
			return AcaoContexto{Acao: "bloqueada_externo", Motivo: "espera externa: " + *u.EsperaMotivo}
		}
		if resAgente != nil {
			return restringir(AcaoContexto{
				Acao:   "aguardar_reserva",
				Motivo: fmt.Sprintf("reserva #%d ativa (%s); não despachar em duplicidade", resAgente.ID, resAgente.Classe),
			}, true)
		}
		// B3: US em wait com pane registrado e atividade em curso (ou pane ainda vinculado sem reserva)
		// impede novo despacho até verificar/reconciliar a atividade.
		if u.PaneID != nil && strings.TrimSpace(*u.PaneID) != "" {
			if ativ.Confirmada && ativ.Status != nil && *ativ.Status == "working" {
				return restringir(AcaoContexto{
					Acao:   "reconciliar_atividade",
					Motivo: fmt.Sprintf("pane %s está working no Herdr sem reserva ativa; reconcilie antes de despachar", *u.PaneID),
				}, true)
			}
			if ativ.Status == nil || !ativ.Confirmada || (*ativ.Status != "ausente" && *ativ.Status != "done" && *ativ.Status != "idle") {
				return restringir(AcaoContexto{
					Acao:   "reconciliar_atividade",
					Motivo: fmt.Sprintf("pane %s vinculado em wait sem confirmação de ociosidade; verifique antes de despachar", *u.PaneID),
				}, true)
			}
		}
		if !elegivel {
			if motivoBloqueio != "" {
				return AcaoContexto{Acao: "bloqueada_dependencia", Motivo: motivoBloqueio}
			}
			return AcaoContexto{Acao: "aguardar_ordem_estrita", Motivo: "ordem estrita aguarda US anterior"}
		}
		if o.AutorizacaoAte == "plano" {
			return restringir(AcaoContexto{Acao: "despachar_planejamento", Motivo: "US elegível em wait (autorização até plano)"}, true)
		}
		return restringir(AcaoContexto{Acao: "despachar_implementacao", Motivo: "US elegível em wait (autorização até " + o.AutorizacaoAte + ")"}, true)

	default: // plan, exec, rev
		if shaDivergente && (o.AutorizacaoAte == "mr-pronta" || o.AutorizacaoAte == "merge") {
			return restringir(AcaoContexto{
				Acao:   "revisar_novo_sha",
				Motivo: "SHA da pipeline diverge do revisado/despachado; exige nova conferência",
			}, true)
		}
		if ativ.Confirmada && ativ.Status != nil {
			switch *ativ.Status {
			case "working":
				return AcaoContexto{Acao: "aguardar_worker", Motivo: "agente em atividade no pane"}
			case "blocked":
				return restringir(AcaoContexto{Acao: "verificar_bloqueio", Motivo: "agente em estado blocked no Herdr"}, true)
			case "done", "idle":
				return restringir(AcaoContexto{Acao: "verificar_entrega", Motivo: "agente ocioso/done; conferir relatório local antes de avançar"}, true)
			case "ausente":
				return restringir(AcaoContexto{Acao: "reconciliar_pane", Motivo: "pane registrado não encontrado no Herdr"}, true)
			}
		}
		return restringir(AcaoContexto{Acao: "verificar_estado_agente", Motivo: "atividade atual do agente não confirmada"}, true)
	}
}

func derivarProximaAcaoOnda(o Onda, todas []USContexto, prox Proxima, encerramento *Encerramento, perms PermissoesContexto) AcaoContexto {
	if o.EncerradaEm != nil {
		return AcaoContexto{Acao: "onda_encerrada", Motivo: "onda encerrada em " + *o.EncerradaEm}
	}
	// Prioridade 1: pendência respondida ou aberta (em somente_comunicacao, Gerente só responde pendência).
	if perms.SomenteComunicacao {
		for _, uc := range todas {
			if uc.Pendencias.Abertas > 0 {
				ch := uc.Chave
				return AcaoContexto{Acao: "responder_pendencia", US: &ch, Motivo: uc.ProximaAcao.Motivo}
			}
		}
		return AcaoContexto{
			Acao:             "somente_comunicacao",
			Motivo:           "onda de outra pessoa: como Gerente você vê e se comunica, sem operar",
			RestritaPorPapel: true,
		}
	}
	for _, uc := range todas {
		if uc.ProximaAcao.Acao == "resolver_pendencia" {
			ch := uc.Chave
			return AcaoContexto{Acao: uc.ProximaAcao.Acao, US: &ch, Motivo: uc.ProximaAcao.Motivo}
		}
	}
	for _, uc := range todas {
		if uc.ProximaAcao.Acao == "reconciliar_reserva" || uc.ProximaAcao.Acao == "reconciliar_atividade" || uc.ProximaAcao.Acao == "revisar_novo_sha" {
			ch := uc.Chave
			return AcaoContexto{Acao: uc.ProximaAcao.Acao, US: &ch, Motivo: uc.ProximaAcao.Motivo}
		}
	}
	// Prioridade 2: primeira US realmente pronta para despacho (mesma decisão da US, zero duplicação!).
	for _, uc := range todas {
		if uc.ProximaAcao.Acao == "despachar_planejamento" || uc.ProximaAcao.Acao == "despachar_implementacao" {
			ch := uc.Chave
			return AcaoContexto{Acao: uc.ProximaAcao.Acao, US: &ch, Motivo: uc.ProximaAcao.Motivo}
		}
	}
	// Prioridade 2.5 (M2): pendência aberta aguardando resposta humana quando nada mais está elegível.
	for _, uc := range todas {
		if uc.ProximaAcao.Acao == "responder_pendencia" {
			ch := uc.Chave
			return AcaoContexto{Acao: uc.ProximaAcao.Acao, US: &ch, Motivo: uc.ProximaAcao.Motivo}
		}
	}
	for _, uc := range todas {
		if uc.ProximaAcao.Acao == "reavaliar_impedimento" {
			return uc.ProximaAcao
		}
	}
	// Prioridade 3: encerramento pronto.
	if encerramento != nil && encerramento.Pronta {
		return AcaoContexto{Acao: "encerrar_onda", Motivo: encerramento.Passo}
	}
	// Prioridade 4: primeira US ativa ou aguardando ação.
	for _, uc := range todas {
		if uc.Status != "done" && uc.Status != "wait" {
			ch := uc.Chave
			return AcaoContexto{Acao: uc.ProximaAcao.Acao, US: &ch, Motivo: uc.ProximaAcao.Motivo}
		}
	}
	if prox.Motivo != "" {
		return AcaoContexto{Acao: "sem_candidata", Motivo: prox.Motivo}
	}
	return AcaoContexto{Acao: "sem_candidata", Motivo: "nenhuma US elegível para ação imediata"}
}
