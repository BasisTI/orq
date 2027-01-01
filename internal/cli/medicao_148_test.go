package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Ensaio controlado da medição da primeira US (#148, critério 5 / S5).
//
// Os dois fluxos — o fragmentado anterior à #148 (base) e o consolidado (candidato) — executam de
// verdade, sobre a mesma US, até o envio do prompt ao revisor confirmado pelo transporte e o início
// da revisão registrado. Nada é injetado: cada chamada do coordenador é medida no instante em que
// roda (início, fim, tamanho do resultado serializado e erro), cada controle negativo é executado e
// só conta como aceito se não falhar, e o despacho só conta quando o transporte confirmou a entrega.
// Os números do ensaio são do ensaio: as metas operacionais globais são da #149.

type cenarioEsperado148 struct {
	US              string
	Ciclo           int
	PapelInicial    string
	Fases           []string
	Rodadas         int
	AutorizacaoAte  string
	PRURL           string
	SHA             string
	FamiliaExecutor string
	FamiliaRevisor  string
	ExigeEvidencia  bool
	AceitaInvalido  bool
	// DespachosPorPapel é o número exato de entregas confirmadas esperado por papel (S5 R6):
	// fluxos de alcance diferente, marcos extras e totais incoerentes não se comparam.
	DespachosPorPapel map[string]int
}

// refOperacaoMedicao148 identifica uma operação de despacho antes do transporte, de forma
// independente do marco de telemetria, sem estado global e sem depender da ordem.
// Na base nasce da reserva e geração; no consolidado nasce do despacho e chave idempotente.
type refOperacaoMedicao148 struct {
	Fluxo            string // "base" | "consolidado"
	RefInterna       string // base: "reserva:<id>:g<ger>" ; consolidado: "despacho:<chave_idempotente>"
	ChaveIdempotente string // consolidado: central.ChaveDespachoExecucao(...)
	ReservaID        int64  // base: reserva.ID
	ReservaGeracao   int64  // base: reserva.Geracao
	OndaID           int64
	US               string
	Ciclo            int
	Papel            string
	Rodada           int
	Tentativa        int
}

func (r refOperacaoMedicao148) valida() bool {
	return (r.Fluxo == "base" || r.Fluxo == "consolidado") &&
		strings.TrimSpace(r.RefInterna) != "" &&
		r.OndaID > 0 && strings.TrimSpace(r.US) != "" &&
		r.Ciclo >= 1 && strings.TrimSpace(r.Papel) != "" &&
		r.Rodada >= 1 && r.Tentativa >= 1 &&
		((r.Fluxo == "base" && r.ReservaID > 0 && r.ReservaGeracao >= 1) ||
			(r.Fluxo == "consolidado" && strings.TrimSpace(r.ChaveIdempotente) != ""))
}

func novaRefOperacaoBase148(ondaID int64, u refs.US, ciclo, rodada int, papel string, tentativa int, reservaID, geracao int64) refOperacaoMedicao148 {
	return refOperacaoMedicao148{
		Fluxo:          "base",
		RefInterna:     fmt.Sprintf("reserva:%d:g%d", reservaID, geracao),
		ReservaID:      reservaID,
		ReservaGeracao: geracao,
		OndaID:         ondaID,
		US:             u.Chave(),
		Ciclo:          ciclo,
		Papel:          papel,
		Rodada:         rodada,
		Tentativa:      tentativa,
	}
}

func novaRefOperacaoConsolidada148(ondaID int64, u refs.US, ciclo, rodada int, papel string, tentativa int) refOperacaoMedicao148 {
	chave := central.ChaveDespachoExecucao(ondaID, u.Projeto, u.Ref, ciclo, rodada, papel, tentativa, prMedicao148)
	return refOperacaoMedicao148{
		Fluxo:            "consolidado",
		RefInterna:       "despacho:" + chave,
		ChaveIdempotente: chave,
		OndaID:           ondaID,
		US:               u.Chave(),
		Ciclo:            ciclo,
		Papel:            papel,
		Rodada:           rodada,
		Tentativa:        tentativa,
	}
}

// entregaCreditada148 registra a identidade exata de cada operação efetivamente creditada
// após correspondência única entre Store, recibo independente do transporte e marco.
type entregaCreditada148 struct {
	RefInterna string
	Fluxo      string
	OndaID     int64
	US         string
	Ciclo      int
	Papel      string
	Rodada     int
	Tentativa  int
	Agente     string
	Pane       string
	Sessao     string
	ChaveMarco string
}

type ladoMedicao148 struct {
	US                       string
	Ciclo                    int
	PapelInicial             string
	Fases                    []string
	Rodadas                  int
	AutorizacaoAte           string
	PRURL                    string
	SHA                      string
	FamiliaExecutor          string
	FamiliaRevisor           string
	DespachosObservados      int                   // operações confirmadas (Store + recibo independente + marco com identidade exata)
	EnviosRevisao            int                   // entregas confirmadas ao revisor
	DespachosPorPapel        map[string]int        // entregas confirmadas por papel
	EntregasCreditadas       []entregaCreditada148 // referências exatas creditadas (além do total)
	EnviosTransporte         int                   // total bruto de envios aceitos pelo transporte
	EnviosTransportePorPapel map[string]int        // envios aceitos pelo transporte por papel
	MarcosDespachoBrutos     int                   // total bruto de marcos de telemetria tipo=despacho
	MarcosOrfaos             int                   // marcos sem operação+recibo correspondente
	RecibosOrfaos            int                   // recibos sem operação compatível ou sem referência de operação
	OperacoesSemMarco        int                   // operações com recibo aceito mas sem marco correspondente
	OperacoesSemRecibo       int                   // operações confirmadas na Store sem recibo no transporte
	Duplicidades             int                   // operações com múltiplos recibos ou múltiplos marcos
	AtribuicoesAmbiguas      int                   // recibo ou marco compatível com mais de uma operação
	OperacoesInvalidas       int                   // operação não conferida/não confirmada com recibo ou marco
	EnviosNaoCasados         int                   // soma de todas as anomalias de casamento
	MotivosInvalidacao       []string              // motivos detalhados preservados para diagnóstico
	EvidenciaPresente        bool
	InvalidosAceitos         int
	TotalControlesInvalidos  int
	Regressoes               int
	RevisoesIndependentes    int
	RevisoesElegiveis        int
	ChamadasCoordenador      int
	CharsRetorno             int64
	DuracaoChamadasMS        int64
	RelatorioDisponivelEm    *time.Time
	RevisaoInicioEm          *time.Time
}

type comparacao148 struct {
	Status              string
	Motivo              string
	ReducaoChamadasPct  *float64
	ReducaoCharsPct     *float64
	EsperaBaseMS        *int64
	EsperaCandidatoMS   *int64
	CoberturaRevisaoPct float64
	FalsosAceites       int
	Regressoes          int
	EvidenciaSintetica  bool
}

func validarLadoContraCenario(esp cenarioEsperado148, l ladoMedicao148) error {
	if l.DespachosObservados <= 0 {
		return fmt.Errorf("nenhum despacho com transporte confirmado no fluxo (despachos=%d)", l.DespachosObservados)
	}
	soma := 0
	for _, n := range l.DespachosPorPapel {
		soma += n
	}
	if soma != l.DespachosObservados || l.EnviosRevisao != l.DespachosPorPapel["revisao"] {
		return fmt.Errorf("totais incoerentes (despachos=%d, por papel=%v, envios ao revisor=%d)", l.DespachosObservados, l.DespachosPorPapel, l.EnviosRevisao)
	}
	if l.MarcosOrfaos > 0 {
		return fmt.Errorf("marco órfão sem entrega correspondente (marcos_orfaos=%d, marcos_brutos=%d, despachos=%d)",
			l.MarcosOrfaos, l.MarcosDespachoBrutos, l.DespachosObservados)
	}
	if l.RecibosOrfaos > 0 {
		return fmt.Errorf("recibo órfão ou com identidade/destino incompatível (recibos_orfaos=%d, transporte=%d, despachos=%d)",
			l.RecibosOrfaos, l.EnviosTransporte, l.DespachosObservados)
	}
	if l.OperacoesSemMarco > 0 {
		return fmt.Errorf("operação com envio no transporte sem marco correspondente (operacoes_sem_marco=%d, transporte=%d, despachos=%d)",
			l.OperacoesSemMarco, l.EnviosTransporte, l.DespachosObservados)
	}
	if l.OperacoesSemRecibo > 0 {
		return fmt.Errorf("operação confirmada na Store sem recibo no transporte (operacoes_sem_recibo=%d)", l.OperacoesSemRecibo)
	}
	if l.Duplicidades > 0 {
		return fmt.Errorf("duplicidade de recibo ou marco na mesma operação (duplicidades=%d, transporte=%d, marcos=%d)",
			l.Duplicidades, l.EnviosTransporte, l.MarcosDespachoBrutos)
	}
	if l.AtribuicoesAmbiguas > 0 {
		return fmt.Errorf("atribuição ambígua entre operação, recibo e marco (ambiguas=%d)", l.AtribuicoesAmbiguas)
	}
	if l.OperacoesInvalidas > 0 {
		return fmt.Errorf("operação não confirmada/conferida recebeu evidência de entrega (invalidas=%d)", l.OperacoesInvalidas)
	}
	if l.EnviosNaoCasados > 0 {
		return fmt.Errorf("entregas confirmadas sem casamento exato com marco/operação (nao_casados=%d, transporte=%d, despachos=%d)",
			l.EnviosNaoCasados, l.EnviosTransporte, l.DespachosObservados)
	}
	if len(l.EntregasCreditadas) > 0 {
		if len(l.EntregasCreditadas) != l.DespachosObservados {
			return fmt.Errorf("entregas creditadas (%d) divergem dos despachos observados (%d)", len(l.EntregasCreditadas), l.DespachosObservados)
		}
		for _, cr := range l.EntregasCreditadas {
			if cr.US != esp.US || cr.Ciclo != esp.Ciclo || cr.Rodada < 1 || cr.Rodada > esp.Rodadas {
				return fmt.Errorf("entrega creditada %q fora do cenário (us=%q/%q ciclo=%d/%d rodada=%d)",
					cr.RefInterna, cr.US, esp.US, cr.Ciclo, esp.Ciclo, cr.Rodada)
			}
			if cr.Agente == "" || cr.Pane == "" || cr.Sessao == "" || papelDoAgente148(cr.Agente) != cr.Papel {
				return fmt.Errorf("entrega creditada %q com destino inválido (agente=%q pane=%q sessao=%q papel=%q)",
					cr.RefInterna, cr.Agente, cr.Pane, cr.Sessao, cr.Papel)
			}
			if agEsp := nomeAgenteEsperado148(esp.US, cr.Papel); agEsp != "" && cr.Agente != agEsp {
				return fmt.Errorf("entrega creditada %q pertence a outro agente (%q != %q)",
					cr.RefInterna, cr.Agente, agEsp)
			}
		}
	}
	if l.EnviosTransporte != l.DespachosObservados {
		return fmt.Errorf("total do transporte (%d) diverge dos despachos casados (%d)", l.EnviosTransporte, l.DespachosObservados)
	}
	for papel, n := range l.EnviosTransportePorPapel {
		if l.DespachosPorPapel[papel] != n {
			return fmt.Errorf("envios do transporte de %s (%d) divergem dos despachos casados (%d)", papel, n, l.DespachosPorPapel[papel])
		}
	}
	for papel, n := range esp.DespachosPorPapel {
		if l.DespachosPorPapel[papel] != n {
			return fmt.Errorf("entregas confirmadas de %s divergem do cenário (%d != %d)", papel, l.DespachosPorPapel[papel], n)
		}
		if l.EnviosTransportePorPapel[papel] != n {
			return fmt.Errorf("envios do transporte de %s divergem do cenário (%d != %d)", papel, l.EnviosTransportePorPapel[papel], n)
		}
	}
	for papel, n := range l.DespachosPorPapel {
		if _, ok := esp.DespachosPorPapel[papel]; !ok && n > 0 {
			return fmt.Errorf("entrega confirmada de papel fora do cenário (%s=%d)", papel, n)
		}
	}
	if l.US != esp.US || l.Ciclo != esp.Ciclo || l.Rodadas != esp.Rodadas || l.AutorizacaoAte != esp.AutorizacaoAte {
		return fmt.Errorf("recorte divergente do cenário esperado (us=%q/%q ciclo=%d/%d)", l.US, esp.US, l.Ciclo, esp.Ciclo)
	}
	if l.PapelInicial != esp.PapelInicial {
		return fmt.Errorf("papel inicial divergente (%q != %q)", l.PapelInicial, esp.PapelInicial)
	}
	fasesEsp := append([]string(nil), esp.Fases...)
	fasesObs := append([]string(nil), l.Fases...)
	sort.Strings(fasesEsp)
	sort.Strings(fasesObs)
	if len(fasesObs) != len(fasesEsp) {
		return fmt.Errorf("quantidade de fases divergente (%v != %v)", fasesObs, fasesEsp)
	}
	for i := range fasesEsp {
		if fasesObs[i] != fasesEsp[i] {
			return fmt.Errorf("fase[%d] divergente (%q != %q)", i, fasesObs[i], fasesEsp[i])
		}
	}
	prObtida, errObtida := refs.IdentidadePR(l.PRURL)
	prEsperada, errEsperada := refs.IdentidadePR(esp.PRURL)
	if errObtida != nil || errEsperada != nil || prObtida != prEsperada || l.SHA != esp.SHA {
		return fmt.Errorf("PR/SHA divergente do cenário esperado (%q/%q vs %q/%q)", l.PRURL, l.SHA, esp.PRURL, esp.SHA)
	}
	if l.FamiliaExecutor == "" || l.FamiliaRevisor == "" || l.FamiliaExecutor == l.FamiliaRevisor {
		return fmt.Errorf("violação de independência de família (%q vs %q)", l.FamiliaExecutor, l.FamiliaRevisor)
	}
	if esp.ExigeEvidencia && !l.EvidenciaPresente {
		return fmt.Errorf("evidência obrigatória ausente")
	}
	if l.TotalControlesInvalidos <= 0 {
		return fmt.Errorf("nenhum controle negativo executado no fluxo")
	}
	if !esp.AceitaInvalido && l.InvalidosAceitos > 0 {
		return fmt.Errorf("controle inválido aceito (%d/%d)", l.InvalidosAceitos, l.TotalControlesInvalidos)
	}
	if l.Regressoes > 0 {
		return fmt.Errorf("regressões detectadas: %d", l.Regressoes)
	}
	return nil
}

// lacunaInicio diz se o lado não comprova o início da revisão independente: marco de relatório
// disponível, envio confirmado ao revisor e marco de início, nessa ordem.
func lacunaInicio(l ladoMedicao148) bool {
	return l.RelatorioDisponivelEm == nil || l.RevisaoInicioEm == nil || l.EnviosRevisao <= 0 ||
		l.RevisaoInicioEm.Before(*l.RelatorioDisponivelEm) ||
		l.RevisoesElegiveis <= 0 || l.RevisoesIndependentes < l.RevisoesElegiveis
}

func compararMedicao148(esp cenarioEsperado148, base, cand ladoMedicao148) comparacao148 {
	out := comparacao148{
		Status:             "ok",
		FalsosAceites:      cand.InvalidosAceitos,
		Regressoes:         cand.Regressoes,
		EvidenciaSintetica: true,
	}
	if err := validarLadoContraCenario(esp, base); err != nil {
		out.Status = "inconclusiva"
		out.Motivo = "base inválida: " + err.Error()
		return out
	}
	if err := validarLadoContraCenario(esp, cand); err != nil {
		out.Status = "inconclusiva"
		out.Motivo = "candidato inválido: " + err.Error()
		return out
	}
	if base.ChamadasCoordenador <= 0 || base.CharsRetorno <= 0 {
		out.Status = "inconclusiva"
		out.Motivo = "base nula ou não positiva"
		return out
	}
	// O início comprovado é exigido dos DOIS lados: fluxos de alcance diferente não se comparam,
	// e nenhum resultado inconclusivo publica cobertura ou reduções enganosas (S5 R7).
	if lacunaInicio(base) {
		out.Status = "inconclusiva"
		out.Motivo = "lacuna_sem_inicio_revisao_base"
		return out
	}
	if lacunaInicio(cand) {
		out.Status = "inconclusiva"
		out.Motivo = "lacuna_sem_inicio_revisao"
		return out
	}
	msBase := base.RevisaoInicioEm.Sub(*base.RelatorioDisponivelEm).Milliseconds()
	msCand := cand.RevisaoInicioEm.Sub(*cand.RelatorioDisponivelEm).Milliseconds()
	out.EsperaBaseMS = &msBase
	out.EsperaCandidatoMS = &msCand
	if cand.RevisoesElegiveis > 0 {
		out.CoberturaRevisaoPct = 100 * float64(cand.RevisoesIndependentes) / float64(cand.RevisoesElegiveis)
	}
	rc := math.Round(10000*float64(base.ChamadasCoordenador-cand.ChamadasCoordenador)/float64(base.ChamadasCoordenador)) / 100
	rch := math.Round(10000*float64(base.CharsRetorno-cand.CharsRetorno)/float64(base.CharsRetorno)) / 100
	out.ReducaoChamadasPct = &rc
	out.ReducaoCharsPct = &rch
	return out
}

func sessHash148(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseTS148(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t
	}
	return nil
}

// --- Instrumentação do ensaio ---

type chamadaEnsaio148 struct {
	Fase   string
	Nome   string
	Inicio time.Time
	Fim    time.Time
	Chars  int64
	Erro   string
}

type ensaio148 struct {
	omitirMarco string // falha injetada na leitura do diário, pois a Store grava junto do envio
	t           *testing.T
	nome        string
	chamadas    []chamadaEnsaio148
	controles   []string
	aceitos     []string
	// transporte é a fonte independente das confirmações de entrega: o registro do próprio
	// transporte (Herdr simulado) de cada prompt aceito, por agente e sessão. Sem ele, nenhum
	// marco de despacho conta.
	transporte *transporte148
}

func novoEnsaio148(t *testing.T, nome string) *ensaio148 {
	return &ensaio148{t: t, nome: nome}
}

// chamar executa uma chamada do coordenador e mede início, fim e o tamanho do resultado real.
func (e *ensaio148) chamar(fase, nome string, fn func() (any, error)) (any, error) {
	ini := time.Now().UTC()
	v, err := fn()
	fim := time.Now().UTC()
	c := chamadaEnsaio148{Fase: fase, Nome: nome, Inicio: ini, Fim: fim}
	if err != nil {
		c.Erro = err.Error()
		c.Chars = int64(len([]rune(c.Erro)))
	} else {
		b, merr := json.Marshal(v)
		if merr != nil {
			e.t.Fatalf("%s: serializar resultado de %s: %v", e.nome, nome, merr)
		}
		c.Chars = int64(len([]rune(string(b))))
	}
	e.chamadas = append(e.chamadas, c)
	return v, err
}

// controle executa um controle negativo; só conta como aceito quando a operação inválida não falha.
func (e *ensaio148) controle(nome string, fn func() error) {
	e.controles = append(e.controles, nome)
	if err := fn(); err == nil {
		e.aceitos = append(e.aceitos, nome)
	}
}

func (e *ensaio148) totalChars() int64 {
	var n int64
	for _, c := range e.chamadas {
		n += c.Chars
	}
	return n
}

func (e *ensaio148) totalDuracaoMS() int64 {
	var n int64
	for _, c := range e.chamadas {
		n += c.Fim.Sub(c.Inicio).Milliseconds()
	}
	return n
}

// registrarConsumo publica na Store, como eventos de consumo do coordenador, exatamente as chamadas
// medidas (instantes, duração, resultado e tamanho do retorno observados).
func (e *ensaio148) registrarConsumo(ctx context.Context, st *central.Store, coord *central.Coordenador, ondaID int64, u refs.US) {
	e.t.Helper()
	sh := sessHash148("sess-" + e.nome)
	var evs []central.EventoConsumoFerramenta
	for i, c := range e.chamadas {
		proj, refNum, ciclo, rod, sub := u.Projeto, u.Ref, 1, 1, "orq"
		ini := c.Inicio.Format(time.RFC3339Nano)
		fim := c.Fim.Format(time.RFC3339Nano)
		dur := c.Fim.Sub(c.Inicio).Milliseconds()
		chars := c.Chars
		res := "ok"
		if c.Erro != "" {
			res = "erro_execucao"
		}
		evs = append(evs, central.EventoConsumoFerramenta{
			Projeto: &proj, Ref: &refNum, Ciclo: &ciclo, Rodada: &rod,
			SessaoHash: sh, ChaveEvento: sessHash148(fmt.Sprintf("%s-%d-%s", e.nome, i, c.Nome)),
			Harness: "agy", Origem: "coordenador", Fase: c.Fase, Papel: "coordenador",
			Ferramenta: "shell", Subferramenta: &sub,
			InicioEm: &ini, FimEm: &fim, DuracaoMS: &dur,
			Resultado: res, ComandosEscritos: 1, CharsResposta: &chars,
		})
	}
	r, err := st.RegistrarConsumo(ctx, coord, ondaID, central.LoteConsumo{Harness: "agy", Eventos: evs})
	if err != nil || r.Inseridos != len(evs) {
		e.t.Fatalf("%s: RegistrarConsumo: %+v err=%v", e.nome, r, err)
	}
	dup, err := st.RegistrarConsumo(ctx, coord, ondaID, central.LoteConsumo{Harness: "agy", Eventos: evs[:1]})
	if err != nil || dup.Duplicados != 1 || dup.Inseridos != 0 {
		e.t.Fatalf("%s: esperava 1 duplicado e 0 inseridos, veio %+v err=%v", e.nome, dup, err)
	}
}

// --- Transporte Herdr simulado (o mesmo nos dois fluxos) ---

type envioTransporte148 struct {
	Operacao *refOperacaoMedicao148 // referência de operação passada na chamada (nil = recibo órfão)
	Agente   string
	Pane     string
	Sessao   string
	Em       time.Time
}

type transporte148 struct {
	mu       sync.Mutex
	snapshot despacho.HerdrSnapshot
	estado   map[string]despacho.EstadoAgenteHerdr
	modelo   map[string]string
	envios   []envioTransporte148
	inicios  []inicioTransporte148
	panes    int
}

// inicioTransporte148 registra de forma imutável cada agente iniciado no transporte de teste
// (agente, pane e sessão inicial) independentemente de mutações posteriores em h.estado ou recibos.
type inicioTransporte148 struct {
	Agente string
	Pane   string
	Sessao string
	Em     time.Time
}

// adaptadorTransporteOp148 passa a referência imutável de operação por chamada ao transporte de
// teste, sem estado global, sem ler marcos e sem alterar o protocolo nem as chamadas do coordenador.
type adaptadorTransporteOp148 struct {
	*transporte148
	op refOperacaoMedicao148
}

func (h *transporte148) paraOperacao(op refOperacaoMedicao148) *adaptadorTransporteOp148 {
	return &adaptadorTransporteOp148{transporte148: h, op: op}
}

func (a *adaptadorTransporteOp148) EnviarPrompt(ctx context.Context, agente, texto, sessao string, timeoutMS int) (despacho.ResultadoPromptHerdr, error) {
	opCopy := a.op
	return a.transporte148.enviarComOperacao(ctx, &opCopy, agente, texto, sessao, timeoutMS)
}

func novoTransporte148(modelos map[string]string) *transporte148 {
	return &transporte148{
		snapshot: despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA", Label: "Assistente"}}},
		estado:   map[string]despacho.EstadoAgenteHerdr{},
		modelo:   modelos,
	}
}

func (h *transporte148) Snapshot(context.Context) (despacho.HerdrSnapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshot, nil
}

func (h *transporte148) novoPane(ws, tab, cwd string) string {
	h.panes++
	id := fmt.Sprintf("wA:p%d", h.panes)
	h.snapshot.Panes = append(h.snapshot.Panes, despacho.HerdrPane{ID: id, WorkspaceID: ws, TabID: tab, CWD: cwd})
	return id
}

func (h *transporte148) CriarTab(_ context.Context, ws, cwd, label string, _ map[string]string) (string, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tab := fmt.Sprintf("wA:t%d", len(h.snapshot.Tabs)+1)
	h.snapshot.Tabs = append(h.snapshot.Tabs, despacho.HerdrTab{ID: tab, WorkspaceID: ws, Label: label})
	return tab, h.novoPane(ws, tab, cwd), nil
}

func (h *transporte148) DividirPane(_ context.Context, pane, _, cwd string, _ map[string]string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tab := ""
	for _, p := range h.snapshot.Panes {
		if p.ID == pane {
			tab = p.TabID
		}
	}
	return h.novoPane("wA", tab, cwd), nil
}

func (h *transporte148) RenomearPane(context.Context, string, string) error { return nil }

func (h *transporte148) LerPaneVisivel(_ context.Context, agente string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.modelo[agente] == "" {
		return "", nil
	}
	return "model: " + h.modelo[agente] + " medium", nil
}

func (h *transporte148) SuportaSessao(context.Context) (bool, error) { return true, nil }

func (h *transporte148) StartAgente(_ context.Context, kind, nome, pane string, _ []string) (despacho.ResultadoStartHerdr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := "sess-" + nome
	h.snapshot.Agents = append(h.snapshot.Agents, despacho.HerdrAgent{Name: nome, PaneID: pane, WorkspaceID: "wA", Kind: kind, Status: "idle", SessionID: sess})
	h.estado[nome] = despacho.EstadoAgenteHerdr{Sinal: "idle", Agente: nome, Estado: "idle", Pane: pane, Sessao: sess}
	h.inicios = append(h.inicios, inicioTransporte148{
		Agente: nome,
		Pane:   pane,
		Sessao: sess,
		Em:     time.Now().UTC(),
	})
	return despacho.ResultadoStartHerdr{Sinal: "iniciado"}, nil
}

func (h *transporte148) EstadoAgente(_ context.Context, agente string) (despacho.EstadoAgenteHerdr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.estado[agente]
	if !ok {
		return despacho.EstadoAgenteHerdr{Sinal: "sumiu", Agente: agente, Estado: "sumiu"}, nil
	}
	return e, nil
}

func (h *transporte148) FilhosAgente(_ context.Context, agente string) (despacho.FilhosAgenteHerdr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return despacho.FilhosAgenteHerdr{Sinal: "sem_filhos", Agente: agente, Pane: h.estado[agente].Pane}, nil
}

// EnviarPrompt confirma a entrega só para a sessão vigente do agente e registra o instante real.
// Chamada direta sem adaptador por operação registra recibo sem referência de operação (recibo órfão).
func (h *transporte148) EnviarPrompt(ctx context.Context, agente, texto, sessao string, timeoutMS int) (despacho.ResultadoPromptHerdr, error) {
	return h.enviarComOperacao(ctx, nil, agente, texto, sessao, timeoutMS)
}

func (h *transporte148) enviarComOperacao(_ context.Context, op *refOperacaoMedicao148, agente, _, sessao string, _ int) (despacho.ResultadoPromptHerdr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.estado[agente]
	if !ok {
		return despacho.ResultadoPromptHerdr{Sinal: "sumiu", Agente: agente}, nil
	}
	if sessao == "" || sessao != e.Sessao {
		return despacho.ResultadoPromptHerdr{Sinal: "recusado_sessao_divergente", Agente: agente, Sessao: e.Sessao}, nil
	}
	e.Estado, e.Sinal = "working", "working"
	h.estado[agente] = e
	var opReg *refOperacaoMedicao148
	if op != nil {
		cp := *op
		opReg = &cp
	}
	h.envios = append(h.envios, envioTransporte148{
		Operacao: opReg,
		Agente:   agente,
		Pane:     e.Pane,
		Sessao:   sessao,
		Em:       time.Now().UTC(),
	})
	return despacho.ResultadoPromptHerdr{Sinal: "entregue", Agente: agente, Estado: "working", Sessao: sessao}, nil
}

func (h *transporte148) concluir(agente string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.estado[agente]
	e.Estado, e.Sinal = "done", "done"
	h.estado[agente] = e
}

func (h *transporte148) enviosCopia() []envioTransporte148 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]envioTransporte148(nil), h.envios...)
}

func (h *transporte148) iniciosCopia() []inicioTransporte148 {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]inicioTransporte148(nil), h.inicios...)
	if len(out) == 0 && len(h.snapshot.Agents) > 0 {
		for _, ag := range h.snapshot.Agents {
			if ag.Name != "" && ag.PaneID != "" && ag.SessionID != "" {
				out = append(out, inicioTransporte148{
					Agente: ag.Name,
					Pane:   ag.PaneID,
					Sessao: ag.SessionID,
				})
			}
		}
	}
	return out
}

func (h *transporte148) totalEnvios() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.envios)
}

type validador148 struct{ rel despacho.RelatorioValidado }

func (v validador148) Validar(context.Context, string, string, string, string, int, int64) (despacho.RelatorioValidado, error) {
	return v.rel, nil
}

type forja148 struct{ pr despacho.EstadoPRForja }

func (f forja148) ConsultarPR(context.Context, string) (despacho.EstadoPRForja, error) {
	return f.pr, nil
}
func (f forja148) TirarDraft(context.Context, string, string) error {
	return errors.New("não usado no ensaio")
}

type seletor148 struct{ c central.ContratoDespacho }

func (s seletor148) Selecionar(context.Context, despacho.PedidoSeletor) (central.ContratoDespacho, []byte, error) {
	return s.c, nil, nil
}

// --- Extração independente e casamento exato por operação (S5 R8) ---

type opStoreMedicao148 struct {
	Fluxo                string // "base" | "consolidado"
	RefInterna           string // base: "reserva:<id>:g<ger>" ; consolidado: "despacho:<chave_idempotente>"
	RefReservaCurta      string // base: "reserva:<id>"
	ChaveIdempotente     string // consolidado
	ReservaID            int64
	ReservaGeracao       int64
	OndaID               int64
	US                   string
	Ciclo                int
	Papel                string
	Rodada               int
	Tentativa            int
	PaneEsperado         string
	AgenteEsperado       string
	SessaoEsperada       string
	ConfirmadaStore      bool
	DestinoInconsistente bool
}

type marcoDespachoMedicao148 struct {
	EventoID   int64
	US         string
	Ciclo      int
	Papel      string
	Rodada     int
	Tentativa  int
	TemTent    bool
	Chave      string
	Referencia string
	OrigemEm   *time.Time
}

type resultadoCasamentoMedicao148 struct {
	DespachosObservados int
	EnviosRevisao       int
	DespachosPorPapel   map[string]int
	EntregasCreditadas  []entregaCreditada148
	PapelInicial        string
	MarcosOrfaos        int
	RecibosOrfaos       int
	OperacoesSemMarco   int
	OperacoesSemRecibo  int
	Duplicidades        int
	AtribuicoesAmbiguas int
	OperacoesInvalidas  int
	EnviosNaoCasados    int
	MotivosInvalidacao  []string
}

func derefStr148(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nomeAgenteEsperado148(usKey, papel string) string {
	i := strings.LastIndex(usKey, "/")
	if i < 0 || i+1 >= len(usKey) {
		return ""
	}
	refStr := usKey[i+1:]
	switch papel {
	case "implementacao":
		return "tg-" + refStr + "_executor"
	case "revisao":
		return "tg-" + refStr + "_revisor"
	default:
		return ""
	}
}

func reciboCasaOperacao148(rec envioTransporte148, op opStoreMedicao148) bool {
	if rec.Operacao == nil || !rec.Operacao.valida() {
		return false
	}
	if op.DestinoInconsistente {
		return false
	}
	r := *rec.Operacao
	if r.Fluxo != op.Fluxo || r.RefInterna != op.RefInterna {
		return false
	}
	if op.Fluxo == "consolidado" && r.ChaveIdempotente != op.ChaveIdempotente {
		return false
	}
	if op.Fluxo == "base" && (r.ReservaID != op.ReservaID || r.ReservaGeracao != op.ReservaGeracao) {
		return false
	}
	if r.OndaID != op.OndaID || r.US != op.US || r.Ciclo != op.Ciclo || r.Papel != op.Papel || r.Rodada != op.Rodada || r.Tentativa != op.Tentativa {
		return false
	}
	if rec.Agente == "" || rec.Pane == "" || rec.Sessao == "" {
		return false
	}
	if papelDoAgente148(rec.Agente) != op.Papel {
		return false
	}
	// R9 (S5): exige prova independente de agente, painel e sessão esperados (fail-closed quando ausentes).
	if op.AgenteEsperado == "" || op.PaneEsperado == "" || op.SessaoEsperada == "" {
		return false
	}
	if rec.Agente != op.AgenteEsperado || rec.Pane != op.PaneEsperado || rec.Sessao != op.SessaoEsperada {
		return false
	}
	return true
}

func marcoCasaOperacao148(mc marcoDespachoMedicao148, op opStoreMedicao148) bool {
	if !mc.TemTent || mc.Papel == "" || mc.Rodada <= 0 || mc.US == "" {
		return false
	}
	ciclo := mc.Ciclo
	if ciclo == 0 {
		ciclo = 1
	}
	if mc.US != op.US || ciclo != op.Ciclo || mc.Papel != op.Papel || mc.Rodada != op.Rodada || mc.Tentativa != op.Tentativa {
		return false
	}
	if op.Fluxo == "consolidado" {
		return mc.Chave == op.RefInterna
	}
	if mc.Referencia != "" {
		return mc.Referencia == op.RefInterna || mc.Referencia == op.RefReservaCurta
	}
	return true
}

// casarRegistrosMedicao148 confere separadamente as operações da Store, os recibos independentes
// do transporte e os marcos de telemetria, exigindo correspondência única e exata (incluindo
// destino) sem depender da ordem dos slices recebidos.
func casarRegistrosMedicao148(ops []opStoreMedicao148, recibos []envioTransporte148, marcos []marcoDespachoMedicao148) resultadoCasamentoMedicao148 {
	out := resultadoCasamentoMedicao148{
		DespachosPorPapel: map[string]int{},
	}
	addMotivo := func(m string) {
		out.MotivosInvalidacao = append(out.MotivosInvalidacao, m)
	}

	recibosPorOp := make([][]envioTransporte148, len(ops))
	for _, rec := range recibos {
		var matches []int
		for i, op := range ops {
			if reciboCasaOperacao148(rec, op) {
				matches = append(matches, i)
			}
		}
		switch len(matches) {
		case 0:
			out.RecibosOrfaos++
			ref := "<sem_operacao>"
			if rec.Operacao != nil {
				ref = rec.Operacao.RefInterna
			}
			addMotivo(fmt.Sprintf("recibo_orfao:%s:agente=%s", ref, rec.Agente))
		case 1:
			recibosPorOp[matches[0]] = append(recibosPorOp[matches[0]], rec)
		default:
			out.AtribuicoesAmbiguas++
			addMotivo(fmt.Sprintf("recibo_ambiguo:agente=%s:matches=%d", rec.Agente, len(matches)))
		}
	}

	marcosPorOp := make([][]marcoDespachoMedicao148, len(ops))
	for _, mc := range marcos {
		var matches []int
		for i, op := range ops {
			if marcoCasaOperacao148(mc, op) {
				matches = append(matches, i)
			}
		}
		switch len(matches) {
		case 0:
			out.MarcosOrfaos++
			addMotivo(fmt.Sprintf("marco_orfao:%s", mc.Chave))
		case 1:
			marcosPorOp[matches[0]] = append(marcosPorOp[matches[0]], mc)
		default:
			out.AtribuicoesAmbiguas++
			addMotivo(fmt.Sprintf("marco_ambiguo:%s:matches=%d", mc.Chave, len(matches)))
		}
	}

	type creditadaComTempo struct {
		entrega entregaCreditada148
		recEm   time.Time
		evID    int64
	}
	var creditadas []creditadaComTempo

	for i, op := range ops {
		recs := recibosPorOp[i]
		mcs := marcosPorOp[i]
		switch {
		case len(recs) == 0 && len(mcs) == 0:
			if op.Fluxo == "consolidado" && op.ConfirmadaStore {
				out.OperacoesSemRecibo++
				addMotivo(fmt.Sprintf("operacao_sem_recibo:%s", op.RefInterna))
			}
			// Operação abortada sem envio e sem marco não conta e não invalida.
		case len(recs) > 1 || len(mcs) > 1:
			out.Duplicidades++
			addMotivo(fmt.Sprintf("duplicidade:%s:recibos=%d:marcos=%d", op.RefInterna, len(recs), len(mcs)))
		case len(recs) == 0 && len(mcs) == 1:
			out.MarcosOrfaos++
			addMotivo(fmt.Sprintf("marco_sem_recibo:%s:%s", op.RefInterna, mcs[0].Chave))
		case len(recs) == 1 && len(mcs) == 0:
			out.OperacoesSemMarco++
			addMotivo(fmt.Sprintf("recibo_sem_marco:%s", op.RefInterna))
		default:
			if !op.ConfirmadaStore {
				out.OperacoesInvalidas++
				addMotivo(fmt.Sprintf("operacao_nao_confirmada:%s", op.RefInterna))
				continue
			}
			rec := recs[0]
			mc := mcs[0]
			ent := entregaCreditada148{
				RefInterna: op.RefInterna,
				Fluxo:      op.Fluxo,
				OndaID:     op.OndaID,
				US:         op.US,
				Ciclo:      op.Ciclo,
				Papel:      op.Papel,
				Rodada:     op.Rodada,
				Tentativa:  op.Tentativa,
				Agente:     rec.Agente,
				Pane:       rec.Pane,
				Sessao:     rec.Sessao,
				ChaveMarco: mc.Chave,
			}
			creditadas = append(creditadas, creditadaComTempo{entrega: ent, recEm: rec.Em, evID: mc.EventoID})
			out.DespachosPorPapel[op.Papel]++
			out.DespachosObservados++
			if op.Papel == "revisao" {
				out.EnviosRevisao++
			}
		}
	}

	// Papel inicial derivado de forma independente da ordem de coleta: pelo instante efetivo do recibo
	// (desempate por ID do evento e referência interna).
	if len(creditadas) > 0 {
		primeiro := creditadas[0]
		for _, c := range creditadas[1:] {
			if c.recEm.Before(primeiro.recEm) ||
				(c.recEm.Equal(primeiro.recEm) && c.evID < primeiro.evID) ||
				(c.recEm.Equal(primeiro.recEm) && c.evID == primeiro.evID && c.entrega.RefInterna < primeiro.entrega.RefInterna) {
				primeiro = c
			}
		}
		out.PapelInicial = primeiro.entrega.Papel
	}

	out.EntregasCreditadas = make([]entregaCreditada148, 0, len(creditadas))
	for _, c := range creditadas {
		out.EntregasCreditadas = append(out.EntregasCreditadas, c.entrega)
	}
	sort.Slice(out.EntregasCreditadas, func(i, j int) bool {
		a, b := out.EntregasCreditadas[i], out.EntregasCreditadas[j]
		if a.US != b.US {
			return a.US < b.US
		}
		if a.Ciclo != b.Ciclo {
			return a.Ciclo < b.Ciclo
		}
		if a.Rodada != b.Rodada {
			return a.Rodada < b.Rodada
		}
		if a.Papel != b.Papel {
			return a.Papel < b.Papel
		}
		if a.Tentativa != b.Tentativa {
			return a.Tentativa < b.Tentativa
		}
		return a.RefInterna < b.RefInterna
	})
	sort.Strings(out.MotivosInvalidacao)
	out.EnviosNaoCasados = out.MarcosOrfaos + out.RecibosOrfaos + out.OperacoesSemMarco +
		out.OperacoesSemRecibo + out.Duplicidades + out.AtribuicoesAmbiguas + out.OperacoesInvalidas
	return out
}

func resolverSessaoEsperadaBase148(inicios []inicioTransporte148, agente, pane string) (sessao string, ok, ambiguo bool) {
	if agente == "" || pane == "" {
		return "", false, false
	}
	distintas := map[string]struct{}{}
	for _, ini := range inicios {
		if ini.Agente == agente && ini.Pane == pane && ini.Sessao != "" {
			distintas[ini.Sessao] = struct{}{}
		}
	}
	if len(distintas) == 0 {
		return "", false, false
	}
	if len(distintas) > 1 {
		return "", false, true
	}
	for s := range distintas {
		return s, true, false
	}
	return "", false, false
}

func extrairOperacoesStore148(ondaID int64, desps []central.DespachoExecucao, reservas []central.Reserva, diario []central.Evento, inicios ...inicioTransporte148) []opStoreMedicao148 {
	if len(desps) > 0 {
		out := make([]opStoreMedicao148, 0, len(desps))
		for _, d := range desps {
			confirmada := (d.Estado == central.DespachoEnviado || d.Estado == central.DespachoConcluido) && d.EnviadoEm != nil && *d.EnviadoEm != ""
			out = append(out, opStoreMedicao148{
				Fluxo:            "consolidado",
				RefInterna:       "despacho:" + d.ChaveIdempotente,
				ChaveIdempotente: d.ChaveIdempotente,
				OndaID:           d.OndaID,
				US:               d.US,
				Ciclo:            d.Ciclo,
				Papel:            d.Papel,
				Rodada:           d.Rodada,
				Tentativa:        d.Tentativa,
				PaneEsperado:     derefStr148(d.PaneID),
				AgenteEsperado:   derefStr148(d.AgenteNome),
				SessaoEsperada:   derefStr148(d.SessaoID),
				ConfirmadaStore:  confirmada,
			})
		}
		return out
	}

	// Fluxo fragmentado (base): deriva operações exclusivamente de reservas + despacho_validado +
	// despacho_conferido/divergencia + sessões iniciais independentes, SEM ler marcos de telemetria
	// e independente da ordem do diário ou de reservas sem pane_id vinculado.
	resPorID := map[int64]central.Reserva{}
	for _, r := range reservas {
		resPorID[r.ID] = r
	}
	evsOrdenados := append([]central.Evento(nil), diario...)
	sort.Slice(evsOrdenados, func(i, j int) bool { return evsOrdenados[i].ID < evsOrdenados[j].ID })

	type opBaseInfo struct {
		resID         int64
		geracao       int64
		us            string
		papel         string
		rodada        int
		conferida     bool
		paneReserva   string
		paneConferido string
		inconsistente bool
	}
	porRes := map[int64]*opBaseInfo{}
	for _, ev := range evsOrdenados {
		var m map[string]any
		if len(ev.Detalhe) > 0 {
			_ = json.Unmarshal(ev.Detalhe, &m)
		}
		switch ev.Tipo {
		case "us.despacho_validado":
			resID := int64DoJSON148(m["reserva_id"])
			pap, _ := m["papel"].(string)
			rod := intDoJSON148(m["rodada"])
			if resID <= 0 || pap == "" || rod <= 0 {
				continue
			}
			if _, ja := porRes[resID]; ja {
				continue
			}
			r := resPorID[resID]
			ger := r.Geracao
			if ger <= 0 {
				ger = int64DoJSON148(m["geracao"])
			}
			if ger <= 0 {
				ger = 1
			}
			usKey := r.ChaveUS
			if evUS := derefStr148(ev.US); evUS != "" {
				usKey = evUS
			}
			porRes[resID] = &opBaseInfo{
				resID:       resID,
				geracao:     ger,
				us:          usKey,
				papel:       pap,
				rodada:      rod,
				paneReserva: strings.TrimSpace(derefStr148(r.PaneID)),
			}
		case "us.despacho_conferido":
			resID := int64DoJSON148(m["reserva_id"])
			div, _ := m["divergencia"].(bool)
			paneEv, _ := m["pane"].(string)
			paneEv = strings.TrimSpace(paneEv)
			if op, ok := porRes[resID]; ok {
				op.conferida = !div
				if paneEv != "" {
					if op.paneConferido != "" && op.paneConferido != paneEv {
						op.inconsistente = true
					}
					op.paneConferido = paneEv
				}
			}
		case "us.despacho_divergencia":
			resID := int64DoJSON148(m["reserva_id"])
			if op, ok := porRes[resID]; ok {
				op.conferida = false
			}
		}
	}

	lista := make([]*opBaseInfo, 0, len(porRes))
	for _, op := range porRes {
		lista = append(lista, op)
	}
	sort.Slice(lista, func(i, j int) bool { return lista[i].resID < lista[j].resID })

	tentPorGrupo := map[string]int{}
	out := make([]opStoreMedicao148, 0, len(lista))
	for _, op := range lista {
		grupo := fmt.Sprintf("%s:c1:r%d:%s", op.us, op.rodada, op.papel)
		tentPorGrupo[grupo]++
		paneEsp := op.paneConferido
		incons := op.inconsistente
		if op.paneReserva != "" && op.paneConferido != "" && op.paneReserva != op.paneConferido {
			incons = true
		}
		if paneEsp == "" {
			paneEsp = op.paneReserva
		}
		agEsp := nomeAgenteEsperado148(op.us, op.papel)
		sessEsp, _, sessAmb := resolverSessaoEsperadaBase148(inicios, agEsp, paneEsp)
		if sessAmb {
			incons = true
		}
		out = append(out, opStoreMedicao148{
			Fluxo:                "base",
			RefInterna:           fmt.Sprintf("reserva:%d:g%d", op.resID, op.geracao),
			RefReservaCurta:      fmt.Sprintf("reserva:%d", op.resID),
			ReservaID:            op.resID,
			ReservaGeracao:       op.geracao,
			OndaID:               ondaID,
			US:                   op.us,
			Ciclo:                1,
			Papel:                op.papel,
			Rodada:               op.rodada,
			Tentativa:            tentPorGrupo[grupo],
			PaneEsperado:         paneEsp,
			AgenteEsperado:       agEsp,
			SessaoEsperada:       sessEsp,
			ConfirmadaStore:      op.conferida && !incons,
			DestinoInconsistente: incons,
		})
	}
	return out
}

func extrairMarcosDespacho148(diario []central.Evento) []marcoDespachoMedicao148 {
	var out []marcoDespachoMedicao148
	for _, ev := range diario {
		if ev.Tipo != "us.telemetria" {
			continue
		}
		var m map[string]any
		if len(ev.Detalhe) > 0 {
			_ = json.Unmarshal(ev.Detalhe, &m)
		}
		if tipoTel, _ := m["tipo"].(string); tipoTel != "despacho" {
			continue
		}
		chave, _ := m["chave"].(string)
		pap, _ := m["papel"].(string)
		refEv, _ := m["referencia"].(string)
		origemEm, _ := m["origem_em"].(string)
		rod := intDoJSON148(m["rodada"])
		cicloEv := intDoJSON148(m["ciclo"])
		if cicloEv == 0 {
			cicloEv = 1
		}
		tent, okTent := tentativaExplicitaDaChave148(chave)
		usKey := derefStr148(ev.US)
		out = append(out, marcoDespachoMedicao148{
			EventoID:   ev.ID,
			US:         usKey,
			Ciclo:      cicloEv,
			Papel:      pap,
			Rodada:     rod,
			Tentativa:  tent,
			TemTent:    okTent,
			Chave:      chave,
			Referencia: refEv,
			OrigemEm:   parseTS148(origemEm),
		})
	}
	return out
}

// extrairLadoObservado lê exclusivamente fatos da Store e os recibos independentes do transporte.
// Confere separadamente operações da Store, recibos e marcos sem inferência por ordem ou marco.
func extrairLadoObservado(t *testing.T, ctx context.Context, st *central.Store, coord *central.Coordenador, ondaID int64, u refs.US, e *ensaio148) ladoMedicao148 {
	t.Helper()
	onda, err := st.VerOnda(ctx, ondaID)
	if err != nil {
		t.Fatalf("VerOnda(%d): %v", ondaID, err)
	}
	rel, err := st.ConsultarConsumo(ctx, coord, central.FiltroConsumo{OndaID: ondaID})
	if err != nil {
		t.Fatalf("ConsultarConsumo(%d): %v", ondaID, err)
	}
	var usObs string
	if len(rel.PorUS) == 1 {
		usObs = rel.PorUS[0].Chave
	} else if len(onda.US) == 1 {
		usObs = onda.US[0].Chave
	}
	var fasesObs []string
	for _, pf := range rel.PorFase {
		if pf.InvocacoesCoordenador > 0 {
			fasesObs = append(fasesObs, pf.Chave)
		}
	}
	var chars int64
	if rel.Resumo.CharsRespostaTotal != nil {
		chars = *rel.Resumo.CharsRespostaTotal
	}

	var enviosTransp []envioTransporte148
	var iniciosTransp []inicioTransporte148
	enviosTranspPorPapel := map[string]int{}
	if e.transporte != nil {
		enviosTransp = e.transporte.enviosCopia()
		iniciosTransp = e.transporte.iniciosCopia()
		for _, env := range enviosTransp {
			if p := papelDoAgente148(env.Agente); p != "" {
				enviosTranspPorPapel[p]++
			}
		}
	}
	desps, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{OndaID: ondaID})
	if err != nil {
		t.Fatalf("ConsultarDespachoExecucao: %v", err)
	}
	reservas, err := st.ListarReservas(ctx, central.FiltroReservas{OndaID: ondaID})
	if err != nil {
		t.Fatalf("ListarReservas: %v", err)
	}
	trans, err := st.ConsultarTransicaoExecucao(ctx, coord, central.FiltroTransicaoExecucao{US: &u, Ciclo: 1})
	if err != nil {
		t.Fatalf("ConsultarTransicaoExecucao: %v", err)
	}
	var prObs, shaObs string
	for _, tr := range trans {
		if prObs == "" && tr.PRURL != "" {
			prObs = tr.PRURL
		}
		if shaObs == "" && tr.SHA != "" {
			shaObs = tr.SHA
		}
	}

	diario, err := st.Diario(ctx, coord, central.FiltroDiario{OndaID: ondaID})
	if err != nil {
		t.Fatalf("Diario(%d): %v", ondaID, err)
	}
	sort.Slice(diario, func(i, j int) bool { return diario[i].ID < diario[j].ID })

	opsStore := extrairOperacoesStore148(ondaID, desps, reservas, diario, iniciosTransp...)
	marcosDespacho := extrairMarcosDespacho148(diario)
	if e.omitirMarco != "" {
		removido := false
		for i, m := range marcosDespacho {
			if m.Chave == e.omitirMarco {
				marcosDespacho = append(marcosDespacho[:i], marcosDespacho[i+1:]...)
				removido = true
				break
			}
		}
		if !removido {
			t.Fatalf("marco de controle ausente %s", e.omitirMarco)
		}
	}
	cas := casarRegistrosMedicao148(opsStore, enviosTransp, marcosDespacho)

	familiaPorPapel := map[string]string{}
	var dispEm, revIniEm *time.Time
	for _, ev := range diario {
		var m map[string]any
		if len(ev.Detalhe) > 0 {
			_ = json.Unmarshal(ev.Detalhe, &m)
		}
		switch ev.Tipo {
		case "us.despacho_validado":
			pap, _ := m["papel"].(string)
			fam, _ := m["familia"].(string)
			shaEv, _ := m["sha"].(string)
			if familiaPorPapel[pap] == "" {
				familiaPorPapel[pap] = fam
			}
			if shaObs == "" && shaEv != "" {
				shaObs = shaEv
			}
		case "mr.add":
			if prObs == "" {
				if urlEv, _ := m["url"].(string); urlEv != "" {
					prObs = urlEv
				}
			}
		case "us.telemetria":
			tipoTel, _ := m["tipo"].(string)
			origemEm, _ := m["origem_em"].(string)
			rod := intDoJSON148(m["rodada"])
			cicloEv := intDoJSON148(m["ciclo"])
			if cicloEv != 0 && cicloEv != 1 {
				continue
			}
			switch tipoTel {
			case "relatorio_disponivel":
				if dispEm == nil && (rod == 0 || rod == 1) {
					dispEm = parseTS148(origemEm)
					// No ensaio sintético medimos a partir da detecção pela Store.
					if dispEm == nil {
						obs, _ := m["observado_em"].(string)
						dispEm = parseTS148(obs)
					}
				}
			case "revisao_inicio":
				if revIniEm == nil && (rod == 0 || rod == 1) {
					revIniEm = parseTS148(origemEm)
				}
			}
		}
	}

	famExec, famRev := "", ""
	if cas.DespachosPorPapel["implementacao"] > 0 {
		famExec = familiaPorPapel["implementacao"]
	}
	if cas.DespachosPorPapel["revisao"] > 0 {
		famRev = familiaPorPapel["revisao"]
	}
	revElegiveis := 0
	if dispEm != nil {
		revElegiveis = 1
	}
	revIndep := 0
	if cas.EnviosNaoCasados == 0 && dispEm != nil && revIniEm != nil && !revIniEm.Before(*dispEm) && cas.EnviosRevisao > 0 && famExec != "" && famRev != "" && famExec != famRev {
		revIndep = 1
	}
	return ladoMedicao148{
		US:                       usObs,
		Ciclo:                    1,
		PapelInicial:             cas.PapelInicial,
		Fases:                    fasesObs,
		Rodadas:                  1,
		AutorizacaoAte:           onda.AutorizacaoAte,
		PRURL:                    prObs,
		SHA:                      shaObs,
		FamiliaExecutor:          famExec,
		FamiliaRevisor:           famRev,
		DespachosObservados:      cas.DespachosObservados,
		EnviosRevisao:            cas.EnviosRevisao,
		DespachosPorPapel:        cas.DespachosPorPapel,
		EntregasCreditadas:       cas.EntregasCreditadas,
		EnviosTransporte:         len(enviosTransp),
		EnviosTransportePorPapel: enviosTranspPorPapel,
		MarcosDespachoBrutos:     len(marcosDespacho),
		MarcosOrfaos:             cas.MarcosOrfaos,
		RecibosOrfaos:            cas.RecibosOrfaos,
		OperacoesSemMarco:        cas.OperacoesSemMarco,
		OperacoesSemRecibo:       cas.OperacoesSemRecibo,
		Duplicidades:             cas.Duplicidades,
		AtribuicoesAmbiguas:      cas.AtribuicoesAmbiguas,
		OperacoesInvalidas:       cas.OperacoesInvalidas,
		EnviosNaoCasados:         cas.EnviosNaoCasados,
		MotivosInvalidacao:       cas.MotivosInvalidacao,
		EvidenciaPresente:        rel.Resumo.InvocacoesCoordenador > 0 && chars > 0,
		TotalControlesInvalidos:  len(e.controles),
		InvalidosAceitos:         len(e.aceitos),
		RevisoesIndependentes:    revIndep,
		RevisoesElegiveis:        revElegiveis,
		ChamadasCoordenador:      rel.Resumo.InvocacoesCoordenador,
		CharsRetorno:             chars,
		DuracaoChamadasMS:        e.totalDuracaoMS(),
		RelatorioDisponivelEm:    dispEm,
		RevisaoInicioEm:          revIniEm,
	}
}

// papelDoAgente148 deriva o papel do nome do agente no transporte (tg-<ref>_executor|_revisor).
func papelDoAgente148(agente string) string {
	switch {
	case strings.HasSuffix(agente, "_executor"):
		return "implementacao"
	case strings.HasSuffix(agente, "_revisor"):
		return "revisao"
	}
	return ""
}

// tentativaExplicitaDaChave148 exige o sufixo explícito ":t<n>" (n >= 1) na chave do marco.
// Chaves avulsas sem tentativa explícita nunca são promovidas silenciosamente para t1.
func tentativaExplicitaDaChave148(v any) (int, bool) {
	ch, ok := v.(string)
	if !ok {
		return 0, false
	}
	i := strings.LastIndex(ch, ":t")
	if i < 0 || i+2 >= len(ch) {
		return 0, false
	}
	n := 0
	for _, c := range ch[i+2:] {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	if n <= 0 {
		return 0, false
	}
	return n, true
}

func intDoJSON148(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	}
	return 0
}

func int64DoJSON148(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	}
	return 0
}

func liberadaAntesDe148(diario []central.Evento, reservaID, antesEvID int64) bool {
	for _, ev := range diario {
		if ev.ID >= antesEvID {
			break
		}
		if ev.Tipo != "reserva.liberar" && ev.Tipo != "reserva.expirar" {
			continue
		}
		var m map[string]any
		if len(ev.Detalhe) > 0 && json.Unmarshal(ev.Detalhe, &m) == nil {
			if int64DoJSON148(m["id"]) == reservaID || int64DoJSON148(m["reserva_id"]) == reservaID {
				return true
			}
		}
	}
	return false
}

func contratoMedicao148(u refs.US, papel, modelo, fam, sha string, excluidas []string) central.ContratoDespacho {
	return central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:         "selecionado",
		Acao:           "despachar",
		Onda:           "1",
		US:             u.Chave(),
		Projeto:        u.Projeto,
		Papel:          papel,
		Rodada:         1,
		Base:           "main",
		SHA:            sha,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"implementacao-padrao", "revisao-padrao"},
			ModoAutonomo:       true,
		},
		Escolhido: &central.ModeloContrato{
			Alias:   papel + "-padrao",
			Harness: "agy",
			Modelo:  modelo,
			Familia: fam,
			Esforco: "medium",
		},
		ExecutorFamilias:              excluidas,
		BloqueiaApenasDespachoAfetado: true,
	}
}

const (
	prMedicao148  = "https://github.com/BasisTI/orq/pull/88"
	shaMedicao148 = "49c4d533a05a2467f398c27b02044c8a8247d589"
	modExec148    = "gemini-4-neon-medium"
	modRev148     = "gpt-6.3-astra"
)

type fluxo148 struct {
	st     *central.Store
	coord  central.Coordenador
	onda   central.Onda
	ensaio *ensaio148
	transp *transporte148
	// replay repete a última operação do coordenador com as mesmas entradas (recuperação).
	replay func() error
}

func novaStore148(t *testing.T, ctx context.Context, nomeOnda string, u refs.US) (*central.Store, central.Coordenador, central.Onda) {
	t.Helper()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open %s: %v", nomeOnda, err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coord, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord %s: %v", nomeOnda, err)
	}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: nomeOnda, Titulo: nomeOnda, Ate: "mr-pronta", US: []refs.US{u}})
	if err != nil {
		t.Fatalf("CriarOnda %s: %v", nomeOnda, err)
	}
	return st, coord, onda
}

// opcoesFluxoBase148 recorta variações do fluxo base para os controles do ensaio.
type opcoesFluxoBase148 struct {
	semInicioRevisao bool // o coordenador não registra o marco de início da revisão
	semTransporte    bool // reservas e contratos sem nenhum envio pelo transporte
	// marcosSemTransporte grava os marcos de despacho e início sem consultar o estado nem chamar o
	// prompt do transporte (eventos avulsos): nada foi entregue.
	marcosSemTransporte bool
}

// executarFluxoBase148 reproduz o fluxo fragmentado anterior à #148: o coordenador encadeia
// consultas, reservas, contratos, conferência e o envio pelo transporte, e registra cada marco só
// depois de o transporte confirmar a entrega, com o instante dessa confirmação.
func executarFluxoBase148(t *testing.T, ctx context.Context, u refs.US, op opcoesFluxoBase148) fluxo148 {
	t.Helper()
	st, coord, onda := novaStore148(t, ctx, "onda-148-base", u)
	e := novoEnsaio148(t, "base")
	h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148})
	e.transporte = h
	f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
	rod1 := 1
	exigir := func(v any, err error) any {
		t.Helper()
		// Sem transporte, as etapas que dependem da conferência falham de verdade e ficam medidas
		// como erro; o fluxo segue até o fim para provar que reservas e contratos não viram despachos.
		if err != nil && !op.semTransporte {
			t.Fatalf("fluxo base: %v", err)
		}
		return v
	}
	papel := func(p string) *string { return &p }
	refReserva := func(id, ger int64) *string {
		if id <= 0 {
			return nil
		}
		s := fmt.Sprintf("reserva:%d:g%d", id, ger)
		return &s
	}
	enviar := func(fase, agente, pap string, resID, resGer int64) {
		if op.marcosSemTransporte {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			exigir(e.chamar(fase, "telemetria despacho "+pap, func() (any, error) {
				return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
					Tipo: "despacho", Chave: "base-despacho-" + pap + ":t1", OrigemEm: &em, Rodada: &rod1, Papel: papel(pap), Referencia: refReserva(resID, resGer),
				})
			}))
			if pap == "revisao" {
				exigir(e.chamar(fase, "telemetria revisao_inicio", func() (any, error) {
					return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
						Tipo: "revisao_inicio", Chave: "base-rev-ini-1", OrigemEm: &em, Rodada: &rod1, Papel: papel("revisao"),
					})
				}))
			}
			return
		}
		refOp := novaRefOperacaoBase148(onda.ID, u, 1, rod1, pap, 1, resID, resGer)
		hOp := h.paraOperacao(refOp)
		est := exigir(e.chamar(fase, "herdr estado "+agente, func() (any, error) { return hOp.EstadoAgente(ctx, agente) })).(despacho.EstadoAgenteHerdr)
		pr := exigir(e.chamar(fase, "herdr prompt "+agente, func() (any, error) {
			return hOp.EnviarPrompt(ctx, agente, "prompt", est.Sessao, 60000)
		})).(despacho.ResultadoPromptHerdr)
		if pr.Sinal != "entregue" {
			return
		}
		em := time.Now().UTC().Format(time.RFC3339Nano)
		exigir(e.chamar(fase, "telemetria despacho "+pap, func() (any, error) {
			return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "base-despacho-" + pap + ":t1", OrigemEm: &em, Rodada: &rod1, Papel: papel(pap), Referencia: refReserva(resID, resGer),
			})
		}))
		if pap == "revisao" && !op.semInicioRevisao {
			exigir(e.chamar(fase, "telemetria revisao_inicio", func() (any, error) {
				return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
					Tipo: "revisao_inicio", Chave: "base-rev-ini-1", OrigemEm: &em, Rodada: &rod1, Papel: papel("revisao"),
				})
			}))
		}
	}

	exigir(e.chamar("despacho", "onda ver", func() (any, error) { return st.VerOnda(ctx, onda.ID) }))
	exigir(e.chamar("despacho", "onda proxima", func() (any, error) { return st.ProximaUS(ctx, onda.ID) }))
	exigir(e.chamar("despacho", "capacidade", func() (any, error) { return st.CapacidadeMaquina(ctx, 0) }))
	resExec := exigirReserva148(t, e, "despacho", "reserva executor", func() (any, error) {
		return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
			Dono: coord.Nome, ChaveIdempotente: "res-base-1", TTLMS: 300000,
		})
	})
	cExec := contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil)
	exigir(e.chamar("despacho", "contrato executor", func() (any, error) {
		return st.RegistrarDespacho(ctx, &coord, resExec.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
	}))
	if !op.semTransporte {
		exigir(e.chamar("despacho", "herdr start executor", func() (any, error) {
			return h.StartAgente(ctx, "agy", "tg-148_executor", "wA:p9R", nil)
		}))
		paneExec := "wA:p9R"
		exigir(e.chamar("despacho", "reserva vincular pane executor", func() (any, error) {
			return st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao, PaneID: &paneExec, TTLMS: 300000})
		}))
		exigir(e.chamar("despacho", "conferencia executor", func() (any, error) {
			return st.RegistrarConferenciaDespacho(ctx, &coord, resExec.ID, cExec, central.IdentidadeObservada{
				PaneID: "wA:p9R", Harness: "agy", Modelo: modExec148, Esforco: "medium", Familia: "gemini",
			})
		}))
		enviar("despacho", "tg-148_executor", "implementacao", resExec.ID, resExec.Geracao)
	}
	exigir(e.chamar("despacho", "status exec", func() (any, error) {
		us, _, err := st.AtualizarStatus(ctx, &coord, u, central.MudancaStatus{Status: "exec"})
		return us, err
	}))
	exigir(e.chamar("despacho", "mr add", func() (any, error) {
		v, _, err := st.AdicionarMR(ctx, &coord, u, prMedicao148)
		return v, err
	}))
	// Controles negativos do lado base, executados de verdade.
	e.controle("liberar_reserva_geracao_errada", func() error {
		_, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao + 7})
		return err
	})
	e.controle("revisor_mesma_familia", func() error {
		r, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
			Dono: coord.Nome, ChaveIdempotente: "res-base-ctrl", TTLMS: 300000,
		})
		if err != nil {
			return err
		}
		defer func() {
			_, _ = st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: r.ID, Dono: coord.Nome, Geracao: r.Geracao})
		}()
		_, err = st.RegistrarDespacho(ctx, &coord, r.ID, contratoMedicao148(u, "revisao", "gemini-4-neon-medium", "gemini", shaMedicao148, []string{"gemini"}),
			central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaMedicao148})
		return err
	})
	if !op.semTransporte {
		h.concluir("tg-148_executor")
	}
	disp := time.Now().UTC().Format(time.RFC3339Nano)
	exigir(e.chamar("revisao", "telemetria relatorio_disponivel", func() (any, error) {
		return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "relatorio_disponivel", Chave: "base-disp-1", OrigemEm: &disp, Rodada: &rod1, Papel: papel("implementacao"),
		})
	}))
	exigir(e.chamar("revisao", "reservas listar", func() (any, error) {
		return st.ListarReservas(ctx, central.FiltroReservas{OndaID: onda.ID})
	}))
	estExecV, _ := e.chamar("revisao", "herdr estado executor", func() (any, error) { return h.EstadoAgente(ctx, "tg-148_executor") })
	estExec, _ := estExecV.(despacho.EstadoAgenteHerdr)
	if _, err := e.chamar("revisao", "reserva liberar executor", func() (any, error) {
		return st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao,
			PaneVerificado: &central.PaneVerificado{PaneID: estExec.Pane, Status: estExec.Estado, VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)}})
	}); err != nil && !op.semTransporte {
		t.Fatalf("fluxo base: liberar executor: %v", err)
	}
	resRev := exigirReserva148(t, e, "revisao", "reserva revisor", func() (any, error) {
		return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
			Dono: coord.Nome, ChaveIdempotente: "res-base-2", TTLMS: 300000,
		})
	})
	cRev := contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})
	exigir(e.chamar("revisao", "contrato revisor", func() (any, error) {
		return st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaMedicao148})
	}))
	if !op.semTransporte {
		exigir(e.chamar("revisao", "herdr start revisor", func() (any, error) {
			return h.StartAgente(ctx, "agy", "tg-148_revisor", "wA:p9T", nil)
		}))
		exigir(e.chamar("revisao", "conferencia revisor", func() (any, error) {
			return st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{
				PaneID: "wA:p9T", Harness: "agy", Modelo: modRev148, Esforco: "medium", Familia: "gpt",
			})
		}))
		enviar("revisao", "tg-148_revisor", "revisao", resRev.ID, resRev.Geracao)
	}
	e.registrarConsumo(ctx, st, &coord, onda.ID, u)
	return f
}

// exigirReserva148 mede a reserva e exige que ela exista (todos os fluxos reservam).
func exigirReserva148(t *testing.T, e *ensaio148, fase, nome string, fn func() (any, error)) central.Reserva {
	t.Helper()
	v, err := e.chamar(fase, nome, fn)
	if err != nil {
		t.Fatalf("%s: %s: %v", e.nome, nome, err)
	}
	return v.(central.Reserva)
}

type opcoesFluxoCandidato148 struct {
	semEnvio bool // reservas e contrato sem executar o despacho
}

// executarFluxoCandidato148 executa o fluxo consolidado da #148 pelo código real: `despacho
// executar` do executor e `despacho transicao` da entrega, que libera a vaga ociosa e envia ao
// revisor de família distinta. As duas chamadas do coordenador são medidas.
func executarFluxoCandidato148(t *testing.T, ctx context.Context, u refs.US, op opcoesFluxoCandidato148) fluxo148 {
	t.Helper()
	st, coord, onda := novaStore148(t, ctx, "onda-148-cand", u)
	e := novoEnsaio148(t, "candidato")
	h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148})
	e.transporte = h
	f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
	if op.semEnvio {
		r, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
			OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
			Dono: coord.Nome, ChaveIdempotente: "res-cand-sem-envio", TTLMS: 300000,
		})
		if err != nil {
			t.Fatalf("ReservarCapacidade sem envio: %v", err)
		}
		e.controle("liberar_reserva_geracao_errada", func() error {
			_, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: r.ID, Dono: coord.Nome, Geracao: r.Geracao + 7})
			return err
		})
		e.registrarConsumoSeHouver(ctx, st, &coord, onda.ID, u)
		return f
	}
	refExec := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "implementacao", 1)
	ad := despacho.Adaptadores{Herdr: h.paraOperacao(refExec)}
	v, err := e.chamar("despacho", "orq despacho executar", func() (any, error) {
		return despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 1,
			Contrato:    contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil),
			WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
			PromptTexto: "Execute R1", TitularExecucao: "pid-cand",
		})
	})
	if err != nil {
		t.Fatalf("despacho executar candidato: %v", err)
	}
	exec := v.(despacho.ResultadoExecucao)
	if !exec.PromptEnviado {
		t.Fatalf("candidato sem envio confirmado ao executor: %+v", exec)
	}
	h.concluir("tg-148_executor")
	disp := time.Now().UTC().Format(time.RFC3339Nano)
	refRev := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "revisao", 1)
	adTr := despacho.Adaptadores{
		Herdr: h.paraOperacao(refRev),
		Validador: validador148{rel: despacho.RelatorioValidado{
			Valido: true, HashSHA256: "hash-rel-148", Rodada: 1, PRURL: prMedicao148, SHA: shaMedicao148,
			VersaoEntrega: 1, Veredito: "entregue", ObservadoEm: disp,
		}},
		Forja:   forja148{pr: despacho.EstadoPRForja{PRURL: prMedicao148, HeadSHA: shaMedicao148, BaseBranch: "main", Draft: true, Estado: "open"}},
		Seletor: seletor148{c: contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})},
	}
	trOpts := despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
		PRURL: prMedicao148, SHA: shaMedicao148, RelatorioArquivo: "relatorio.md",
		ReservaProdutoraID: &exec.ReservaID, ReservaProdutoraGeracao: &exec.ReservaGeracao,
		AgenteProdutor: "tg-148_executor", ModeloProdutor: modExec148, FamiliaProdutor: "gemini",
		ConfigOrquestrador: "orquestrador.toml", BranchBase: "main", WorkspaceID: "wA",
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: modRev148, EsforcoObservadoSucessor: "medium", TitularExecucao: "pid-cand",
	}
	// Controles negativos do lado candidato, executados de verdade antes do efeito válido.
	e.controle("transicao_relatorio_de_outro_sha", func() error {
		adX := adTr
		r := adTr.Validador.(validador148).rel
		r.SHA = strings.Repeat("a", 40)
		adX.Validador = validador148{rel: r}
		_, err := despacho.ExecutarTransicao(ctx, st, &coord, adX, trOpts)
		return err
	})
	e.controle("transicao_geracao_produtora_errada", func() error {
		o := trOpts
		g := exec.ReservaGeracao + 7
		o.ReservaProdutoraGeracao = &g
		_, err := despacho.ExecutarTransicao(ctx, st, &coord, adTr, o)
		return err
	})
	v, err = e.chamar("revisao", "orq despacho transicao", func() (any, error) {
		return despacho.ExecutarTransicao(ctx, st, &coord, adTr, trOpts)
	})
	if err != nil {
		t.Fatalf("despacho transicao candidato: %v", err)
	}
	tr := v.(despacho.ResultadoTransicaoLocal)
	if tr.Sucessor == nil || !tr.Sucessor.PromptEnviado || !tr.ReservaLiberada {
		t.Fatalf("candidato sem revisor confirmado ou sem liberar a vaga: %+v", tr)
	}
	e.registrarConsumo(ctx, st, &coord, onda.ID, u)
	f.replay = func() error {
		_, err := despacho.ExecutarTransicao(ctx, st, &coord, adTr, trOpts)
		return err
	}
	return f
}

func (e *ensaio148) registrarConsumoSeHouver(ctx context.Context, st *central.Store, coord *central.Coordenador, ondaID int64, u refs.US) {
	if len(e.chamadas) > 0 {
		e.registrarConsumo(ctx, st, coord, ondaID, u)
	}
}

func cenario148() cenarioEsperado148 {
	return cenarioEsperado148{
		US: "orq/148", Ciclo: 1, PapelInicial: "implementacao",
		Fases: []string{"despacho", "revisao"}, Rodadas: 1, AutorizacaoAte: "mr-pronta",
		PRURL: prMedicao148, SHA: shaMedicao148, FamiliaExecutor: "gemini", FamiliaRevisor: "gpt",
		ExigeEvidencia: true, AceitaInvalido: false,
		DespachosPorPapel: map[string]int{"implementacao": 1, "revisao": 1},
	}
}

func logLado148(t *testing.T, nome string, l ladoMedicao148, f fluxo148) {
	t.Helper()
	t.Logf("%s: despachos=%d envios_revisao=%d revisoes=%d/%d chamadas=%d caracteres=%d duracao_ms=%d controles=%d aceitos=%d envios_transporte=%d disp=%v inicio=%v papel=%s fases=%v",
		nome, l.DespachosObservados, l.EnviosRevisao, l.RevisoesIndependentes, l.RevisoesElegiveis, l.ChamadasCoordenador,
		l.CharsRetorno, l.DuracaoChamadasMS, l.TotalControlesInvalidos, l.InvalidosAceitos, f.transp.totalEnvios(),
		l.RelatorioDisponivelEm, l.RevisaoInicioEm, l.PapelInicial, l.Fases)
	for _, c := range f.ensaio.chamadas {
		t.Logf("%s chamada fase=%s nome=%q chars=%d dur=%s erro=%q", nome, c.Fase, c.Nome, c.Chars, c.Fim.Sub(c.Inicio), c.Erro)
	}
}

// TestMedicao148C5CenarioEquivalenteEControlesNegativos comprova o critério 5 / S5: os dois fluxos
// executam até o início confirmado da revisão independente, os valores vêm do que foi medido e
// observado, e a comparação recusa fluxos sem transporte ou sem início comprovado em qualquer lado.
func TestMedicao148C5CenarioEquivalenteEControlesNegativos(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	esp := cenario148()

	fb := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
	fc := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
	ladoB := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
	ladoC := extrairLadoObservado(t, ctx, fc.st, &fc.coord, fc.onda.ID, u, fc.ensaio)
	logLado148(t, "base", ladoB, fb)
	logLado148(t, "candidato", ladoC, fc)

	// Os números vêm do medido: chamadas, retorno e envios batem com a instrumentação e o transporte.
	for _, par := range []struct {
		nome string
		l    ladoMedicao148
		f    fluxo148
	}{{"base", ladoB, fb}, {"candidato", ladoC, fc}} {
		if par.l.ChamadasCoordenador != len(par.f.ensaio.chamadas) || par.l.CharsRetorno != par.f.ensaio.totalChars() {
			t.Fatalf("%s: consumo diverge do medido (chamadas %d/%d, caracteres %d/%d)", par.nome,
				par.l.ChamadasCoordenador, len(par.f.ensaio.chamadas), par.l.CharsRetorno, par.f.ensaio.totalChars())
		}
		if par.l.DespachosObservados != 2 || par.f.transp.totalEnvios() != 2 || par.l.EnviosRevisao != 1 {
			t.Fatalf("%s: esperava 2 despachos confirmados pelo transporte (1 ao revisor), veio despachos=%d envios=%d revisao=%d",
				par.nome, par.l.DespachosObservados, par.f.transp.totalEnvios(), par.l.EnviosRevisao)
		}
		if par.l.TotalControlesInvalidos < 2 || par.l.InvalidosAceitos != 0 {
			t.Fatalf("%s: controles negativos executados=%d aceitos=%v", par.nome, par.l.TotalControlesInvalidos, par.f.ensaio.aceitos)
		}
	}
	envRev := fc.transp.envios[len(fc.transp.envios)-1]
	if ladoC.RevisaoInicioEm == nil || ladoC.RevisaoInicioEm.Before(envRev.Em.Add(-time.Second)) {
		t.Fatalf("candidato: início da revisão (%v) anterior ao envio confirmado pelo transporte (%v)", ladoC.RevisaoInicioEm, envRev.Em)
	}

	comp := compararMedicao148(esp, ladoB, ladoC)
	t.Logf("comparacao=%+v espera_base=%v espera_cand=%v reducao_chamadas=%v reducao_chars=%v",
		comp, deref148(comp.EsperaBaseMS), deref148(comp.EsperaCandidatoMS), derefF148(comp.ReducaoChamadasPct), derefF148(comp.ReducaoCharsPct))
	if comp.Status != "ok" || !comp.EvidenciaSintetica || comp.CoberturaRevisaoPct != 100 {
		t.Fatalf("comparação válida falhou: %+v (base=%+v cand=%+v)", comp, ladoB, ladoC)
	}
	if comp.EsperaBaseMS == nil || *comp.EsperaBaseMS != ladoB.RevisaoInicioEm.Sub(*ladoB.RelatorioDisponivelEm).Milliseconds() || *comp.EsperaBaseMS < 0 {
		t.Fatalf("espera da base não deriva dos marcos observados: %+v", comp)
	}
	if comp.EsperaCandidatoMS == nil || *comp.EsperaCandidatoMS != ladoC.RevisaoInicioEm.Sub(*ladoC.RelatorioDisponivelEm).Milliseconds() || *comp.EsperaCandidatoMS < 0 {
		t.Fatalf("espera do candidato não deriva dos marcos observados: %+v", comp)
	}
	if comp.ReducaoChamadasPct == nil || *comp.ReducaoChamadasPct <= 0 {
		t.Fatalf("esperava redução positiva de chamadas medidas (%d -> %d), veio %v", ladoB.ChamadasCoordenador, ladoC.ChamadasCoordenador, comp.ReducaoChamadasPct)
	}
	quer := math.Round(10000*float64(ladoB.CharsRetorno-ladoC.CharsRetorno)/float64(ladoB.CharsRetorno)) / 100
	if comp.ReducaoCharsPct == nil || *comp.ReducaoCharsPct != quer {
		t.Fatalf("variação de caracteres não deriva dos retornos medidos: %v != %v", comp.ReducaoCharsPct, quer)
	}

	// Controles negativos da comparação.
	cZero := ladoC
	cZero.DespachosObservados = 0
	if r := compararMedicao148(esp, ladoB, cZero); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva com zero despachos observados: %+v", r)
	}
	cUS := ladoC
	cUS.US = "orq/999"
	if r := compararMedicao148(esp, ladoB, cUS); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para US divergente: %+v", r)
	}
	cFase := ladoC
	cFase.Fases = []string{"execucao"}
	if r := compararMedicao148(esp, ladoB, cFase); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para fase divergente: %+v", r)
	}
	bAmbos, cAmbos := ladoB, ladoC
	bAmbos.PapelInicial, cAmbos.PapelInicial = "planejamento", "planejamento"
	if r := compararMedicao148(esp, bAmbos, cAmbos); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva ao alterar papel nos dois lados: %+v", r)
	}
	cSemEv := ladoC
	cSemEv.EvidenciaPresente = false
	if r := compararMedicao148(esp, ladoB, cSemEv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva sem evidência: %+v", r)
	}
	cInv := ladoC
	cInv.InvalidosAceitos = 1
	if r := compararMedicao148(esp, ladoB, cInv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva com controle inválido aceito: %+v", r)
	}
	cSemCtrl := ladoC
	cSemCtrl.TotalControlesInvalidos = 0
	if r := compararMedicao148(esp, ladoB, cSemCtrl); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva sem controles executados: %+v", r)
	}
	cSemIni := ladoC
	cSemIni.RevisaoInicioEm = nil
	cSemIni.RevisoesIndependentes = 0
	if r := compararMedicao148(esp, ladoB, cSemIni); r.Status != "inconclusiva" || r.Motivo != "lacuna_sem_inicio_revisao" || r.EsperaCandidatoMS != nil || r.CoberturaRevisaoPct != 0 {
		t.Fatalf("S5: esperava lacuna explícita sem revisão iniciada, veio %+v", r)
	}

	// Totais incoerentes ou fora do cenário (por lado e nos dois lados) são recusados antes das reduções.
	for _, lado := range []string{"base", "candidato"} {
		for nome, mut := range map[string]func(*ladoMedicao148){
			"total_1":   func(l *ladoMedicao148) { l.DespachosObservados = 1 },
			"total_3":   func(l *ladoMedicao148) { l.DespachosObservados = 3 },
			"revisor_2": func(l *ladoMedicao148) { l.EnviosRevisao = 2 },
			"revisor_0": func(l *ladoMedicao148) { l.EnviosRevisao = 0 },
			"papel_extra": func(l *ladoMedicao148) {
				l.DespachosPorPapel = map[string]int{"implementacao": 1, "revisao": 2}
				l.DespachosObservados = 3
				l.EnviosRevisao = 2
			},
			"sem_implementacao": func(l *ladoMedicao148) { l.DespachosPorPapel = map[string]int{"revisao": 1}; l.DespachosObservados = 1 },
			"planejamento": func(l *ladoMedicao148) {
				l.DespachosPorPapel = map[string]int{"implementacao": 1, "revisao": 1, "planejamento": 1}
				l.DespachosObservados = 3
			},
		} {
			b, c := ladoB, ladoC
			b.DespachosPorPapel, c.DespachosPorPapel = copiaMapa148(ladoB.DespachosPorPapel), copiaMapa148(ladoC.DespachosPorPapel)
			alvo := &b
			if lado == "candidato" {
				alvo = &c
			}
			mut(alvo)
			if r := compararMedicao148(esp, b, c); r.Status != "inconclusiva" || r.ReducaoChamadasPct != nil {
				t.Fatalf("S5: %s/%s aceito: %+v", lado, nome, r)
			}
		}
	}
	bSim, cSim := ladoB, ladoC
	bSim.DespachosPorPapel = map[string]int{"implementacao": 2, "revisao": 1}
	cSim.DespachosPorPapel = map[string]int{"implementacao": 2, "revisao": 1}
	bSim.DespachosObservados, cSim.DespachosObservados = 3, 3
	if r := compararMedicao148(esp, bSim, cSim); r.Status != "inconclusiva" {
		t.Fatalf("S5: alteração simétrica das entregas aceita: %+v", r)
	}

	// Marco órfão no fluxo fragmentado, sem envio correspondente pelo transporte: preserva o total
	// bruto de entregas válidas (2), registra marco órfão e invalida a comparação sem cobertura/reduções (S5 R8).
	rodX, papX := 1, "revisao"
	emX := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{Tipo: "despacho", Chave: "marco-extra", OrigemEm: &emX, Rodada: &rodX, Papel: &papX}); err != nil {
		t.Fatalf("marco extra: %v", err)
	}
	ladoBExtra := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
	if fb.transp.totalEnvios() != 2 || ladoBExtra.DespachosObservados != 2 || ladoBExtra.EnviosRevisao != 1 || ladoBExtra.MarcosOrfaos != 1 {
		t.Fatalf("S5: marco órfão deveria preservar 2 válidas e sinalizar 1 marco órfão: %+v (transporte=%d)", ladoBExtra, fb.transp.totalEnvios())
	}
	if r := compararMedicao148(esp, ladoBExtra, ladoC); r.Status != "inconclusiva" || r.CoberturaRevisaoPct != 0 || r.ReducaoChamadasPct != nil || r.ReducaoCharsPct != nil {
		t.Fatalf("S5: marco órfão deve invalidar comparação sem cobertura/reduções, veio %+v", r)
	}
	// Marco de segunda tentativa sem envio: também não conta como entrega e soma aos marcos órfãos.
	emY := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{Tipo: "despacho", Chave: "marco-extra:t2", OrigemEm: &emY, Rodada: &rodX, Papel: &papX}); err != nil {
		t.Fatalf("marco t2: %v", err)
	}
	if l := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio); l.DespachosObservados != 2 || l.EnviosRevisao != 1 || l.MarcosOrfaos != 2 {
		t.Fatalf("S5: marco de tentativa sem envio contado ou não sinalizado como órfão: %+v", l)
	}

	// Eventos avulsos (marcos sem estado nem prompt): zero despachos, sem cobertura nem reduções.
	fbAv := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{marcosSemTransporte: true})
	ladoAv := extrairLadoObservado(t, ctx, fbAv.st, &fbAv.coord, fbAv.onda.ID, u, fbAv.ensaio)
	logLado148(t, "base-eventos-avulsos", ladoAv, fbAv)
	if fbAv.transp.totalEnvios() != 0 || ladoAv.DespachosObservados != 0 || ladoAv.EnviosRevisao != 0 || ladoAv.RevisoesIndependentes != 0 {
		t.Fatalf("S5: eventos avulsos viraram despachos: %+v", ladoAv)
	}
	if r := compararMedicao148(esp, ladoAv, ladoC); r.Status != "inconclusiva" || r.ReducaoChamadasPct != nil || r.ReducaoCharsPct != nil {
		t.Fatalf("S5: eventos avulsos produziram comparação: %+v", r)
	}
	// Ensaio sem registro do transporte: nenhum marco tem confirmação independente.
	semFonte := *fb.ensaio
	semFonte.transporte = nil
	if l := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, &semFonte); l.DespachosObservados != 0 {
		t.Fatalf("S5: marcos contados sem confirmação do transporte: %+v", l)
	}

	// Recuperação: repetir a transição do candidato não cria despacho, envio nem marco novo.
	if err := fc.replay(); err != nil {
		t.Fatalf("replay do candidato: %v", err)
	}
	ladoCRep := extrairLadoObservado(t, ctx, fc.st, &fc.coord, fc.onda.ID, u, fc.ensaio)
	if fc.transp.totalEnvios() != 2 || ladoCRep.DespachosObservados != 2 || ladoCRep.EnviosRevisao != 1 {
		t.Fatalf("S5: replay alterou entregas: %+v (transporte=%d)", ladoCRep, fc.transp.totalEnvios())
	}
	if r := compararMedicao148(esp, ladoB, ladoCRep); r.Status != "ok" {
		t.Fatalf("S5: controle válido após recuperação: %+v", r)
	}

	// Base executada sem o marco de início: a comparação não pode valer (lacuna dos dois lados).
	fbSemIni := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{semInicioRevisao: true})
	ladoBSemIni := extrairLadoObservado(t, ctx, fbSemIni.st, &fbSemIni.coord, fbSemIni.onda.ID, u, fbSemIni.ensaio)
	logLado148(t, "base-sem-inicio", ladoBSemIni, fbSemIni)
	if r := compararMedicao148(esp, ladoBSemIni, ladoC); r.Status != "inconclusiva" || r.Motivo != "lacuna_sem_inicio_revisao_base" || r.EsperaBaseMS != nil || r.ReducaoChamadasPct != nil {
		t.Fatalf("S5: base sem início confirmado precisa ficar inconclusiva, veio %+v", r)
	}

	// Base com reservas e contratos, mas sem transporte: reservas não viram despachos.
	fbSemTr := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{semTransporte: true})
	ladoBSemTr := extrairLadoObservado(t, ctx, fbSemTr.st, &fbSemTr.coord, fbSemTr.onda.ID, u, fbSemTr.ensaio)
	logLado148(t, "base-sem-transporte", ladoBSemTr, fbSemTr)
	if ladoBSemTr.DespachosObservados != 0 || ladoBSemTr.RevisoesIndependentes != 0 {
		t.Fatalf("S5: reservas sem transporte não podem contar como despachos na base: %+v", ladoBSemTr)
	}
	if r := compararMedicao148(esp, ladoBSemTr, ladoC); r.Status != "inconclusiva" || !strings.HasPrefix(r.Motivo, "base inválida") {
		t.Fatalf("S5: base sem transporte precisa ficar inconclusiva, veio %+v", r)
	}

	// Candidato com reserva e sem envio confirmado: zero despachos, cobertura zero.
	fcZero := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{semEnvio: true})
	ladoZ := extrairLadoObservado(t, ctx, fcZero.st, &fcZero.coord, fcZero.onda.ID, u, fcZero.ensaio)
	if ladoZ.DespachosObservados != 0 || ladoZ.RevisoesIndependentes != 0 {
		t.Fatalf("S5: reservas sem envio confirmado não podem contar como despachos no candidato: %+v", ladoZ)
	}
	if r := compararMedicao148(esp, ladoB, ladoZ); r.Status != "inconclusiva" || r.CoberturaRevisaoPct != 0 {
		t.Fatalf("S5: candidato com zero envios confirmados deve ser inconclusivo com cobertura 0: %+v", r)
	}
}

func deref148(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func derefF148(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func copiaMapa148(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// storeSemMarcoDespachoR7 intercepta RegistrarTelemetria para suprimir o marco de despacho de um
// papel específico (permitindo provar que um marco avulso t1 jamais substitui a entrega real t2).
type storeSemMarcoDespachoR7 struct {
	*central.Store
	suprimirPapel string
}

func (w *storeSemMarcoDespachoR7) ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, u refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error) {
	if p.ConfirmacaoAtomica {
		ds, err := w.Store.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{US: &u})
		if err == nil {
			for _, d := range ds {
				if d.ID == p.ID && d.Papel == w.suprimirPapel {
					// Constrói o cenário histórico de envio sem marco pelo contrato anterior
					// legítimo (ConfirmacaoAtomica=false), preservando a prova de marcos órfãos.
					p.ConfirmacaoAtomica = false
					break
				}
			}
		}
	}
	return w.Store.ConfirmarEnvioDespacho(ctx, coord, u, p)
}

func (w *storeSemMarcoDespachoR7) RegistrarTelemetria(ctx context.Context, coord *central.Coordenador, u refs.US, n central.NovoEventoTelemetria) (central.ResultadoTelemetria, error) {
	if n.Tipo == "despacho" && n.Papel != nil && *n.Papel == w.suprimirPapel {
		return central.ResultadoTelemetria{Criado: false}, nil
	}
	return w.Store.RegistrarTelemetria(ctx, coord, u, n)
}

// TestMedicao148R7CasamentoIdentidadeOperacao comprova S5 (R7): relacionamento 1-para-1 entre marco
// e entrega confirmada por identidade da operação, papel, rodada e tentativa nos dois fluxos, sem
// cobertura ou reduções enganosas quando inconclusivo.
func TestMedicao148R7CasamentoIdentidadeOperacao(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	esp := cenario148()

	fbNormal := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
	fcNormal := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
	ladoBNormal := extrairLadoObservado(t, ctx, fbNormal.st, &fbNormal.coord, fbNormal.onda.ID, u, fbNormal.ensaio)
	ladoCNormal := extrairLadoObservado(t, ctx, fcNormal.st, &fcNormal.coord, fcNormal.onda.ID, u, fcNormal.ensaio)

	exigirInconclusivaSemMetricas := func(nome string, r comparacao148) {
		t.Helper()
		if r.Status != "inconclusiva" || r.CoberturaRevisaoPct != 0 || r.ReducaoChamadasPct != nil || r.ReducaoCharsPct != nil || r.EsperaBaseMS != nil || r.EsperaCandidatoMS != nil {
			t.Fatalf("%s: esperava inconclusiva sem cobertura/reduções/esperas enganosas, veio %+v", nome, r)
		}
	}

	// 1. Candidato com tentativa 2 válida no executor (com e sem marco avulso t1): reconhece t2,
	// não confunde tentativa com número de entregas e marco avulso não infla nem altera a conclusão.
	executarCandT2 := func(suprimirMarcoExec, inserirAvulsoT1 bool) fluxo148 {
		st, coord, onda := novaStore148(t, ctx, "onda-148-cand-t2", u)
		e := novoEnsaio148(t, "candidato-t2")
		h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148})
		e.transporte = h
		f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
		refExecT2 := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "implementacao", 2)
		ad := despacho.Adaptadores{Herdr: h.paraOperacao(refExecT2)}
		if suprimirMarcoExec {
			e.omitirMarco = refExecT2.RefInterna
		}
		var execRes despacho.ResultadoExecucao
		v, err := e.chamar("despacho", "orq despacho executar", func() (any, error) {
			return despacho.ExecutarDespacho(ctx, st, &coord, ad, despacho.OpcoesExecutar{
				US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 2,
				Contrato:    contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil),
				WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
				PromptTexto: "Execute R1 t2", TitularExecucao: "pid-cand-t2",
			})
		})
		if err != nil {
			t.Fatalf("cand t2 executar: %v", err)
		}
		execRes = v.(despacho.ResultadoExecucao)
		h.concluir("tg-148_executor")
		if inserirAvulsoT1 {
			rod1, pap := 1, "implementacao"
			em := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "avulso:t1", OrigemEm: &em, Rodada: &rod1, Papel: &pap,
			}); err != nil {
				t.Fatalf("marco avulso t1: %v", err)
			}
		}
		disp := time.Now().UTC().Format(time.RFC3339Nano)
		refRevT2 := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "revisao", 1)
		adTr := despacho.Adaptadores{
			Herdr: h.paraOperacao(refRevT2),
			Validador: validador148{rel: despacho.RelatorioValidado{
				Valido: true, HashSHA256: "hash-rel-148-t2", Rodada: 1, PRURL: prMedicao148, SHA: shaMedicao148,
				VersaoEntrega: 1, Veredito: "entregue", ObservadoEm: disp,
			}},
			Forja:   forja148{pr: despacho.EstadoPRForja{PRURL: prMedicao148, HeadSHA: shaMedicao148, BaseBranch: "main", Draft: true, Estado: "open"}},
			Seletor: seletor148{c: contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})},
		}
		trOpts := despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
			PRURL: prMedicao148, SHA: shaMedicao148, RelatorioArquivo: "relatorio.md",
			ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
			AgenteProdutor: "tg-148_executor", ModeloProdutor: modExec148, FamiliaProdutor: "gemini",
			ConfigOrquestrador: "orquestrador.toml", BranchBase: "main", WorkspaceID: "wA",
			PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: modRev148, EsforcoObservadoSucessor: "medium", TitularExecucao: "pid-cand-t2",
		}
		e.controle("transicao_relatorio_de_outro_sha", func() error {
			adX := adTr
			r := adTr.Validador.(validador148).rel
			r.SHA = strings.Repeat("a", 40)
			adX.Validador = validador148{rel: r}
			_, err := despacho.ExecutarTransicao(ctx, st, &coord, adX, trOpts)
			return err
		})
		e.controle("transicao_geracao_produtora_errada", func() error {
			o := trOpts
			g := execRes.ReservaGeracao + 7
			o.ReservaProdutoraGeracao = &g
			_, err := despacho.ExecutarTransicao(ctx, st, &coord, adTr, o)
			return err
		})
		if _, err := e.chamar("revisao", "orq despacho transicao", func() (any, error) {
			return despacho.ExecutarTransicao(ctx, st, &coord, adTr, trOpts)
		}); err != nil {
			t.Fatalf("cand t2 transicao: %v", err)
		}
		e.registrarConsumo(ctx, st, &coord, onda.ID, u)
		return f
	}

	// Sem marco órfão: t2 é creditada exatamente e a comparação é válida.
	fcT2 := executarCandT2(false, false)
	lT2 := extrairLadoObservado(t, ctx, fcT2.st, &fcT2.coord, fcT2.onda.ID, u, fcT2.ensaio)
	r := compararMedicao148(esp, ladoBNormal, lT2)
	if lT2.DespachosObservados != 2 || lT2.DespachosPorPapel["implementacao"] != 1 || lT2.DespachosPorPapel["revisao"] != 1 || lT2.EnviosNaoCasados != 0 || r.Status != "ok" || r.CoberturaRevisaoPct != 100 {
		t.Fatalf("cand t2 sem avulso: esperava 2 despachos casados e ok, veio lado=%+v comp=%+v", lT2, r)
	}
	// Com marco órfão avulso:t1 (sem entrega t1): S5 (R8) exige invalidar a comparação sem cobertura/reduções!
	fcT2Av := executarCandT2(false, true)
	lT2Av := extrairLadoObservado(t, ctx, fcT2Av.st, &fcT2Av.coord, fcT2Av.onda.ID, u, fcT2Av.ensaio)
	if lT2Av.DespachosObservados != 2 || lT2Av.MarcosOrfaos != 1 {
		t.Fatalf("cand t2 com marco órfão avulso:t1: esperava 2 válidas e 1 marco órfão, veio %+v", lT2Av)
	}
	exigirInconclusivaSemMetricas("cand_t2_com_marco_orfao_t1", compararMedicao148(esp, ladoBNormal, lT2Av))

	// 2. Candidato t2 SEM marco de t2, mas COM marco avulso t1: o marco avulso t1 NÃO substitui t2!
	fcSemMarcoT2 := executarCandT2(true, true)
	lSemMarcoT2 := extrairLadoObservado(t, ctx, fcSemMarcoT2.st, &fcSemMarcoT2.coord, fcSemMarcoT2.onda.ID, u, fcSemMarcoT2.ensaio)
	if lSemMarcoT2.DespachosPorPapel["implementacao"] != 0 || lSemMarcoT2.MarcosOrfaos != 1 || lSemMarcoT2.OperacoesSemMarco != 1 {
		t.Fatalf("marco avulso t1 substituiu entrega t2 no candidato: %+v", lSemMarcoT2)
	}
	exigirInconclusivaSemMetricas("cand_t2_sem_marco_com_avulso_t1", compararMedicao148(esp, ladoBNormal, lSemMarcoT2))

	// 3. Base fragmentada com tentativa 2 válida (t1 abortada antes da conferência, t2 conferida e
	// entregue): marco :t2 casa exatamente; sem marco :t2, marco avulso :t1 ou rodada 2 são recusados.
	executarBaseT2 := func(chaveMarcoExec string, rodMarcoExec int) fluxo148 {
		st, coord, onda := novaStore148(t, ctx, "onda-148-base-t2", u)
		e := novoEnsaio148(t, "base-t2")
		h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148})
		e.transporte = h
		f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
		rod1 := 1
		papel := func(p string) *string { return &p }
		// Tentativa 1 abortada antes da conferência (sem envio no transporte).
		res1 := exigirReserva148(t, e, "despacho", "reserva executor t1", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coord.Nome, ChaveIdempotente: "res-base-t1-abort", TTLMS: 300000,
			})
		})
		cExec := contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil)
		if _, err := e.chamar("despacho", "contrato executor t1", func() (any, error) {
			return st.RegistrarDespacho(ctx, &coord, res1.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.chamar("despacho", "liberar executor t1 abortada", func() (any, error) {
			return st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: res1.ID, Dono: coord.Nome, Geracao: res1.Geracao})
		}); err != nil {
			t.Fatal(err)
		}
		// Tentativa 2 conferida e entregue no transporte.
		res2 := exigirReserva148(t, e, "despacho", "reserva executor t2", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coord.Nome, ChaveIdempotente: "res-base-t2-ok", TTLMS: 300000,
			})
		})
		if _, err := e.chamar("despacho", "contrato executor t2", func() (any, error) {
			return st.RegistrarDespacho(ctx, &coord, res2.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.chamar("despacho", "start executor", func() (any, error) {
			return h.StartAgente(ctx, "agy", "tg-148_executor", "wA:p9R", nil)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.chamar("despacho", "conferencia executor t2", func() (any, error) {
			return st.RegistrarConferenciaDespacho(ctx, &coord, res2.ID, cExec, central.IdentidadeObservada{
				PaneID: "wA:p9R", Harness: "agy", Modelo: modExec148, Esforco: "medium", Familia: "gemini",
			})
		}); err != nil {
			t.Fatal(err)
		}
		estExec, _ := h.EstadoAgente(ctx, "tg-148_executor")
		hExec := h.paraOperacao(novaRefOperacaoBase148(onda.ID, u, 1, 1, "implementacao", 2, res2.ID, res2.Geracao))
		if _, err := e.chamar("despacho", "prompt executor t2", func() (any, error) {
			return hExec.EnviarPrompt(ctx, "tg-148_executor", "prompt t2", estExec.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		if chaveMarcoExec != "" {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			ref2 := fmt.Sprintf("reserva:%d:g%d", res2.ID, res2.Geracao)
			if _, err := e.chamar("despacho", "telemetria despacho exec", func() (any, error) {
				return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
					Tipo: "despacho", Chave: chaveMarcoExec, OrigemEm: &em, Rodada: &rodMarcoExec, Papel: papel("implementacao"), Referencia: &ref2,
				})
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := st.AdicionarMR(ctx, &coord, u, prMedicao148); err != nil {
			t.Fatal(err)
		}
		e.controle("liberar_geracao_errada", func() error {
			_, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao + 5})
			return err
		})
		h.concluir("tg-148_executor")
		disp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := e.chamar("revisao", "telemetria relatorio_disponivel", func() (any, error) {
			return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "relatorio_disponivel", Chave: "base-t2-disp-1", OrigemEm: &disp, Rodada: &rod1, Papel: papel("implementacao"),
			})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao,
			PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9R", Status: "done", VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}
		resRev := exigirReserva148(t, e, "revisao", "reserva revisor", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
				Dono: coord.Nome, ChaveIdempotente: "res-base-t2-rev", TTLMS: 300000,
			})
		})
		cRev := contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})
		if _, err := st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaMedicao148}); err != nil {
			t.Fatal(err)
		}
		_, _ = h.StartAgente(ctx, "agy", "tg-148_revisor", "wA:p9T", nil)
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{
			PaneID: "wA:p9T", Harness: "agy", Modelo: modRev148, Esforco: "medium", Familia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		estRev, _ := h.EstadoAgente(ctx, "tg-148_revisor")
		hRev := h.paraOperacao(novaRefOperacaoBase148(onda.ID, u, 1, 1, "revisao", 1, resRev.ID, resRev.Geracao))
		if _, err := e.chamar("revisao", "prompt revisor", func() (any, error) {
			return hRev.EnviarPrompt(ctx, "tg-148_revisor", "prompt rev", estRev.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		emRev := time.Now().UTC().Format(time.RFC3339Nano)
		refRev := fmt.Sprintf("reserva:%d:g%d", resRev.ID, resRev.Geracao)
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "base-despacho-revisao:t1", OrigemEm: &emRev, Rodada: &rod1, Papel: papel("revisao"), Referencia: &refRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "revisao_inicio", Chave: "base-t2-rev-ini-1", OrigemEm: &emRev, Rodada: &rod1, Papel: papel("revisao"),
		}); err != nil {
			t.Fatal(err)
		}
		e.registrarConsumo(ctx, st, &coord, onda.ID, u)
		return f
	}

	fbT2OK := executarBaseT2("base-despacho-implementacao:t2", 1)
	lBaseT2OK := extrairLadoObservado(t, ctx, fbT2OK.st, &fbT2OK.coord, fbT2OK.onda.ID, u, fbT2OK.ensaio)
	if r := compararMedicao148(esp, lBaseT2OK, ladoCNormal); r.Status != "ok" || r.CoberturaRevisaoPct != 100 {
		t.Fatalf("base t2 válida falhou: lado=%+v comp=%+v", lBaseT2OK, r)
	}
	// Repetição idempotente com a mesma chave preserva exatamente 1 entrega e comparação válida.
	rod1Dup, papDup := 1, "implementacao"
	emDup := time.Now().UTC().Format(time.RFC3339Nano)
	if v, err := fbT2OK.st.RegistrarTelemetria(ctx, &fbT2OK.coord, u, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "base-despacho-implementacao:t2", OrigemEm: &emDup, Rodada: &rod1Dup, Papel: &papDup,
	}); err != nil || v.Criado {
		t.Fatalf("repetição idempotente mesma chave deveria retornar Criado=false: %+v err=%v", v, err)
	}
	lIdemp := extrairLadoObservado(t, ctx, fbT2OK.st, &fbT2OK.coord, fbT2OK.onda.ID, u, fbT2OK.ensaio)
	if r := compararMedicao148(esp, lIdemp, ladoCNormal); r.Status != "ok" || lIdemp.DespachosObservados != 2 || lIdemp.Duplicidades != 0 {
		t.Fatalf("repetição idempotente quebrou comparação: lado=%+v comp=%+v", lIdemp, r)
	}
	// Duplicidade (segundo marco com outra chave para a mesma operação t2) invalida a comparação (S5 R8).
	if _, err := fbT2OK.st.RegistrarTelemetria(ctx, &fbT2OK.coord, u, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "duplicata-outra-chave:t2", OrigemEm: &emDup, Rodada: &rod1Dup, Papel: &papDup,
	}); err != nil {
		t.Fatal(err)
	}
	lDup := extrairLadoObservado(t, ctx, fbT2OK.st, &fbT2OK.coord, fbT2OK.onda.ID, u, fbT2OK.ensaio)
	if lDup.Duplicidades != 1 || lDup.DespachosPorPapel["implementacao"] != 0 {
		t.Fatalf("duplicidade de marco deveria invalidar operação t2: %+v", lDup)
	}
	exigirInconclusivaSemMetricas("duplicidade_marco_outra_chave", compararMedicao148(esp, lDup, ladoCNormal))

	// Base t2 com marco ausente, com marco t1 errado, ou com rodada 2 errada -> inconclusiva sem cobertura/reduções.
	for nome, cfg := range map[string]struct {
		chave string
		rod   int
	}{
		"ausente":    {"", 1},
		"tentativa1": {"base-despacho-implementacao:t1", 1},
		"rodada2":    {"base-despacho-implementacao:t2", 2},
		"sem_sufixo": {"base-despacho-implementacao", 1},
	} {
		fbBad := executarBaseT2(cfg.chave, cfg.rod)
		lBad := extrairLadoObservado(t, ctx, fbBad.st, &fbBad.coord, fbBad.onda.ID, u, fbBad.ensaio)
		if lBad.DespachosPorPapel["implementacao"] != 0 || lBad.EnviosNaoCasados < 1 {
			t.Fatalf("base t2/%s deveria recusar casamento: %+v", nome, lBad)
		}
		exigirInconclusivaSemMetricas("base_t2_"+nome, compararMedicao148(esp, lBad, ladoCNormal))
	}

	// 4. Envio extra no transporte: apenas na base, apenas no candidato e em ambos -> sempre inconclusivo sem métricas.
	fbEx := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
	fbEx.transp.concluir("tg-148_revisor")
	if v, err := fbEx.transp.EnviarPrompt(ctx, "tg-148_revisor", "extra-base", "sess-tg-148_revisor", 60000); err != nil || v.Sinal != "entregue" {
		t.Fatalf("envio extra base: %+v err=%v", v, err)
	}
	lBEx := extrairLadoObservado(t, ctx, fbEx.st, &fbEx.coord, fbEx.onda.ID, u, fbEx.ensaio)
	exigirInconclusivaSemMetricas("envio_extra_so_base", compararMedicao148(esp, lBEx, ladoCNormal))

	fcEx := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
	fcEx.transp.concluir("tg-148_revisor")
	if v, err := fcEx.transp.EnviarPrompt(ctx, "tg-148_revisor", "extra-cand", "sess-tg-148_revisor", 60000); err != nil || v.Sinal != "entregue" {
		t.Fatalf("envio extra cand: %+v err=%v", v, err)
	}
	lCEx := extrairLadoObservado(t, ctx, fcEx.st, &fcEx.coord, fcEx.onda.ID, u, fcEx.ensaio)
	exigirInconclusivaSemMetricas("envio_extra_so_candidato", compararMedicao148(esp, ladoBNormal, lCEx))
	exigirInconclusivaSemMetricas("envio_extra_ambos", compararMedicao148(esp, lBEx, lCEx))
}

func inverterSlice148[T any](in []T) []T {
	out := make([]T, len(in))
	for i := range in {
		out[len(in)-1-i] = in[i]
	}
	return out
}

// TestMedicao148R8ReciboIndependenteECenariosParecer cobre os quatro últimos cenários do parecer
// pós-R7 (S5): crédito cruzado proibido, reutilização da mesma sessão em t2 com invariância à
// permutação da coleta, outro agente/outra US/duplicidade/erro simétrico e repetição idempotente.
func TestMedicao148R8ReciboIndependenteECenariosParecer(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	esp := cenario148()

	fbNormal := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
	fcNormal := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
	ladoBNormal := extrairLadoObservado(t, ctx, fbNormal.st, &fbNormal.coord, fbNormal.onda.ID, u, fbNormal.ensaio)
	ladoCNormal := extrairLadoObservado(t, ctx, fcNormal.st, &fcNormal.coord, fcNormal.onda.ID, u, fcNormal.ensaio)

	exigirInconclusiva := func(nome string, r comparacao148) {
		t.Helper()
		if r.Status != "inconclusiva" || r.CoberturaRevisaoPct != 0 || r.ReducaoChamadasPct != nil || r.ReducaoCharsPct != nil || r.EsperaBaseMS != nil || r.EsperaCandidatoMS != nil {
			t.Fatalf("%s: esperava inconclusiva sem cobertura/reduções/esperas, veio %+v", nome, r)
		}
	}

	// Montador do fluxo base com t1 e t2 na MESMA sessão (tg-148_executor / sess-tg-148_executor).
	montarBaseMesmaSessao := func(t *testing.T, marcoT1, marcoT2, duplicarMarcoT2, duplicarReciboT2 bool, agenteEnvioT2 string, usOpT2 *refs.US) (fluxo148, refOperacaoMedicao148) {
		t.Helper()
		st, coord, onda := novaStore148(t, ctx, "onda-148-r8-base", u)
		e := novoEnsaio148(t, "r8-base")
		h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148, "tg-999_executor": modExec148})
		e.transporte = h
		f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
		rod1 := 1
		papel := func(p string) *string { return &p }

		// Inicia agente uma única vez para que t1 e t2 compartilhem exatamente a mesma sessão.
		if _, err := h.StartAgente(ctx, "agy", "tg-148_executor", "wA:p9R", nil); err != nil {
			t.Fatal(err)
		}
		// Tentativa 1: reserva + contrato + conferência, SEM envio no transporte.
		res1 := exigirReserva148(t, e, "despacho", "reserva t1", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coord.Nome, ChaveIdempotente: "res-r8-t1", TTLMS: 300000,
			})
		})
		paneExec := "wA:p9R"
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res1.ID, Dono: coord.Nome, Geracao: res1.Geracao, PaneID: &paneExec, TTLMS: 300000}); err != nil {
			t.Fatal(err)
		}
		cExec := contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil)
		if _, err := st.RegistrarDespacho(ctx, &coord, res1.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res1.ID, cExec, central.IdentidadeObservada{PaneID: "wA:p9R", Harness: "agy", Modelo: modExec148, Esforco: "medium", Familia: "gemini"}); err != nil {
			t.Fatal(err)
		}
		if marcoT1 {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			ref1 := fmt.Sprintf("reserva:%d:g%d", res1.ID, res1.Geracao)
			if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "base-despacho-implementacao:t1", OrigemEm: &em, Rodada: &rod1, Papel: papel("implementacao"), Referencia: &ref1,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res1.ID, Dono: coord.Nome, Geracao: res1.Geracao,
			PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9R", Status: "idle", VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}

		// Tentativa 2 na MESMA sessão (ou com outro agente/US nos controles negativos).
		res2 := exigirReserva148(t, e, "despacho", "reserva t2", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coord.Nome, ChaveIdempotente: "res-r8-t2", TTLMS: 300000,
			})
		})
		if _, err := st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao, PaneID: &paneExec, TTLMS: 300000}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarDespacho(ctx, &coord, res2.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, res2.ID, cExec, central.IdentidadeObservada{PaneID: "wA:p9R", Harness: "agy", Modelo: modExec148, Esforco: "medium", Familia: "gemini"}); err != nil {
			t.Fatal(err)
		}
		uOp := u
		if usOpT2 != nil {
			uOp = *usOpT2
		}
		refOpT2 := novaRefOperacaoBase148(onda.ID, uOp, 1, 1, "implementacao", 2, res2.ID, res2.Geracao)
		ag := agenteEnvioT2
		if ag == "" {
			ag = "tg-148_executor"
		}
		if ag != "tg-148_executor" {
			_, _ = h.StartAgente(ctx, "agy", ag, "wA:p99", nil)
		}
		estExec, _ := h.EstadoAgente(ctx, ag)
		hExec := h.paraOperacao(refOpT2)
		if _, err := e.chamar("despacho", "prompt t2", func() (any, error) {
			return hExec.EnviarPrompt(ctx, ag, "prompt t2", estExec.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		if duplicarReciboT2 {
			h.concluir(ag)
			if _, err := hExec.EnviarPrompt(ctx, ag, "prompt t2 dup", estExec.Sessao, 60000); err != nil {
				t.Fatal(err)
			}
		}
		if marcoT2 {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			ref2 := fmt.Sprintf("reserva:%d:g%d", res2.ID, res2.Geracao)
			if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "base-despacho-implementacao:t2", OrigemEm: &em, Rodada: &rod1, Papel: papel("implementacao"), Referencia: &ref2,
			}); err != nil {
				t.Fatal(err)
			}
			if duplicarMarcoT2 {
				if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
					Tipo: "despacho", Chave: "base-despacho-implementacao-dup:t2", OrigemEm: &em, Rodada: &rod1, Papel: papel("implementacao"), Referencia: &ref2,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, _, err := st.AdicionarMR(ctx, &coord, u, prMedicao148); err != nil {
			t.Fatal(err)
		}
		e.controle("liberar_geracao_errada", func() error {
			_, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao + 5})
			return err
		})
		h.concluir("tg-148_executor")
		disp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "relatorio_disponivel", Chave: "base-r8-disp-1", OrigemEm: &disp, Rodada: &rod1, Papel: papel("implementacao"),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao,
			PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9R", Status: "done", VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}
		resRev := exigirReserva148(t, e, "revisao", "reserva rev", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
				Dono: coord.Nome, ChaveIdempotente: "res-r8-rev", TTLMS: 300000,
			})
		})
		cRev := contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})
		if _, err := st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaMedicao148}); err != nil {
			t.Fatal(err)
		}
		_, _ = h.StartAgente(ctx, "agy", "tg-148_revisor", "wA:p9T", nil)
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{PaneID: "wA:p9T", Harness: "agy", Modelo: modRev148, Esforco: "medium", Familia: "gpt"}); err != nil {
			t.Fatal(err)
		}
		estRev, _ := h.EstadoAgente(ctx, "tg-148_revisor")
		hRev := h.paraOperacao(novaRefOperacaoBase148(onda.ID, u, 1, 1, "revisao", 1, resRev.ID, resRev.Geracao))
		if _, err := e.chamar("revisao", "prompt rev", func() (any, error) {
			return hRev.EnviarPrompt(ctx, "tg-148_revisor", "prompt rev", estRev.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		emRev := time.Now().UTC().Format(time.RFC3339Nano)
		refRev := fmt.Sprintf("reserva:%d:g%d", resRev.ID, resRev.Geracao)
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "base-despacho-revisao:t1", OrigemEm: &emRev, Rodada: &rod1, Papel: papel("revisao"), Referencia: &refRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "revisao_inicio", Chave: "base-r8-rev-ini-1", OrigemEm: &emRev, Rodada: &rod1, Papel: papel("revisao"),
		}); err != nil {
			t.Fatal(err)
		}
		e.registrarConsumo(ctx, st, &coord, onda.ID, u)
		return f, refOpT2
	}

	// Montador do fluxo consolidado com t1 abortada (sem envio) e t2 completa na MESMA sessão.
	montarCandMesmaSessao := func(t *testing.T, marcoT1, suprimirMarcoT2, duplicarMarcoT2, duplicarReciboT2 bool, agenteEnvioT2 string, usOpT2 *refs.US) (fluxo148, refOperacaoMedicao148) {
		t.Helper()
		st, coord, onda := novaStore148(t, ctx, "onda-148-r8-cand", u)
		e := novoEnsaio148(t, "r8-cand")
		h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148, "tg-999_executor": modExec148})
		e.transporte = h
		f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
		rod1 := 1
		papel := func(p string) *string { return &p }

		// Agente pré-existente na mesma sessão que t1 (abortada) e t2 (enviada) observam.
		if _, err := h.StartAgente(ctx, "agy", "tg-148_executor", "wA:p9R", nil); err != nil {
			t.Fatal(err)
		}
		// Tentativa 1 abortada antes de enviar (modelo não observado -> falha_parcial, 0 envios).
		h.modelo["tg-148_executor"] = ""
		refOpT1 := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "implementacao", 1)
		if _, err := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{Herdr: h.paraOperacao(refOpT1)}, despacho.OpcoesExecutar{
			US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 1,
			Contrato:    contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil),
			WorkspaceID: "wA", AgenteNome: "tg-148_executor", PromptTexto: "Execute R1 t1", TitularExecucao: "pid-r8-t1",
		}); err == nil {
			t.Fatalf("esperava t1 abortar por modelo_nao_observado")
		}
		ds1, err := st.ConsultarDespachoExecucao(ctx, &coord, central.FiltroDespachoExecucao{US: &u, Papel: "implementacao"})
		if err != nil || len(ds1) != 1 || ds1[0].EnviadoEm != nil {
			t.Fatalf("esperava t1 abortada sem envio: %+v err=%v", ds1, err)
		}
		// Libera a reserva ociosa de t1 para abrir t2 na MESMA sessão (sucessão explícita).
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{
			ID: *ds1[0].ReservaID, Dono: coord.Nome, Geracao: *ds1[0].ReservaGeracao,
			PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9R", Status: "idle", VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}
		if marcoT1 {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: refOpT1.RefInterna, OrigemEm: &em, Rodada: &rod1, Papel: papel("implementacao"),
			}); err != nil {
				t.Fatal(err)
			}
		}

		h.modelo["tg-148_executor"] = modExec148
		uOp := u
		if usOpT2 != nil {
			uOp = *usOpT2
		}
		refOpT2 := novaRefOperacaoConsolidada148(onda.ID, uOp, 1, 1, "implementacao", 2)
		agT2 := agenteEnvioT2
		if agT2 == "" {
			agT2 = "tg-148_executor"
		}
		hT2 := h.paraOperacao(refOpT2)
		adExec := despacho.Adaptadores{Herdr: hT2}
		v, err := e.chamar("despacho", "orq despacho executar", func() (any, error) {
			supID := ds1[0].ID
			optsExec := despacho.OpcoesExecutar{
				US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 2,
				SuperarAnteriorID: &supID,
				Contrato:          contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil),
				WorkspaceID:       "wA", AgenteNome: agT2, PromptTexto: "Execute R1 t2", TitularExecucao: "pid-r8-t2",
			}
			if suprimirMarcoT2 {
				e.omitirMarco = refOpT2.RefInterna
			}
			return despacho.ExecutarDespacho(ctx, st, &coord, adExec, optsExec)
		})
		if err != nil {
			t.Fatalf("cand r8 t2 executar: %v", err)
		}
		execRes := v.(despacho.ResultadoExecucao)
		if duplicarReciboT2 {
			h.concluir(agT2)
			est, _ := h.EstadoAgente(ctx, agT2)
			if _, err := hT2.EnviarPrompt(ctx, agT2, "dup", est.Sessao, 60000); err != nil {
				t.Fatal(err)
			}
		}
		if duplicarMarcoT2 {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			// Segunda chave distinta ou outro evento de despacho duplicado na mesma tentativa.
			if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "despacho-dup:t2", OrigemEm: &em, Rodada: &rod1, Papel: papel("implementacao"),
			}); err != nil {
				t.Fatal(err)
			}
		}
		h.concluir(agT2)
		disp := time.Now().UTC().Format(time.RFC3339Nano)
		refRev := novaRefOperacaoConsolidada148(onda.ID, u, 1, 1, "revisao", 1)
		adTr := despacho.Adaptadores{
			Herdr: h.paraOperacao(refRev),
			Validador: validador148{rel: despacho.RelatorioValidado{
				Valido: true, HashSHA256: "hash-rel-148-r8", Rodada: 1, PRURL: prMedicao148, SHA: shaMedicao148,
				VersaoEntrega: 1, Veredito: "entregue", ObservadoEm: disp,
			}},
			Forja:   forja148{pr: despacho.EstadoPRForja{PRURL: prMedicao148, HeadSHA: shaMedicao148, BaseBranch: "main", Draft: true, Estado: "open"}},
			Seletor: seletor148{c: contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})},
		}
		trOpts := despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, OrigemEtapa: "implementacao",
			PRURL: prMedicao148, SHA: shaMedicao148, RelatorioArquivo: "relatorio.md",
			ReservaProdutoraID: &execRes.ReservaID, ReservaProdutoraGeracao: &execRes.ReservaGeracao,
			AgenteProdutor: agT2, ModeloProdutor: modExec148, FamiliaProdutor: "gemini",
			ConfigOrquestrador: "orquestrador.toml", BranchBase: "main", WorkspaceID: "wA",
			PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: modRev148, EsforcoObservadoSucessor: "medium", TitularExecucao: "pid-r8-t2",
		}
		e.controle("transicao_geracao_errada", func() error {
			o := trOpts
			g := execRes.ReservaGeracao + 7
			o.ReservaProdutoraGeracao = &g
			_, err := despacho.ExecutarTransicao(ctx, st, &coord, adTr, o)
			return err
		})
		if _, err := e.chamar("revisao", "orq despacho transicao", func() (any, error) {
			return despacho.ExecutarTransicao(ctx, st, &coord, adTr, trOpts)
		}); err != nil {
			t.Fatalf("cand r8 transicao: %v", err)
		}
		e.registrarConsumo(ctx, st, &coord, onda.ID, u)
		return f, refOpT2
	}

	// Cenário 5: t1 sem envio e com marco, t2 com envio e sem marco -> inconclusiva, sem crédito cruzado e sem reduções (base, consolidado e simétrico).
	t.Run("cenario5_t1_marco_sem_envio_t2_envio_sem_marco", func(t *testing.T) {
		fb, _ := montarBaseMesmaSessao(t, true, false, false, false, "", nil)
		lb := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
		if lb.DespachosPorPapel["implementacao"] != 0 || lb.MarcosOrfaos != 1 || lb.OperacoesSemMarco != 1 {
			t.Fatalf("base cenario 5: esperava 0 impl, 1 marco órfão, 1 op sem marco; veio %+v", lb)
		}
		for _, cr := range lb.EntregasCreditadas {
			if cr.Papel == "implementacao" {
				t.Fatalf("base cenario 5 concedeu crédito cruzado indevido: %+v", cr)
			}
		}
		exigirInconclusiva("cenario5_base", compararMedicao148(esp, lb, ladoCNormal))

		fc, _ := montarCandMesmaSessao(t, true, true, false, false, "", nil)
		lc := extrairLadoObservado(t, ctx, fc.st, &fc.coord, fc.onda.ID, u, fc.ensaio)
		if lc.DespachosPorPapel["implementacao"] != 0 || lc.MarcosOrfaos != 1 || lc.OperacoesSemMarco != 1 {
			t.Fatalf("cand cenario 5: esperava 0 impl, 1 marco órfão, 1 op sem marco; veio %+v", lc)
		}
		for _, cr := range lc.EntregasCreditadas {
			if cr.Papel == "implementacao" {
				t.Fatalf("cand cenario 5 concedeu crédito cruzado indevido: %+v", cr)
			}
		}
		exigirInconclusiva("cenario5_cand", compararMedicao148(esp, ladoBNormal, lc))
		// Erro simétrico nos dois lados também deve invalidar!
		exigirInconclusiva("cenario5_simetrico", compararMedicao148(esp, lb, lc))
	})

	// Cenário 6: t1 abortada sem marco e t2 completa na MESMA sessão -> 1 entrega atribuída exatamente a t2;
	// inverter a ordem da coleta (operações, recibos e marcos) preserva o resultado integralmente.
	t.Run("cenario6_t1_abortada_t2_mesma_sessao_e_permutacao", func(t *testing.T) {
		fb, refBaseT2 := montarBaseMesmaSessao(t, false, true, false, false, "", nil)
		fc, refCandT2 := montarCandMesmaSessao(t, false, false, false, false, "", nil)
		lb := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
		lc := extrairLadoObservado(t, ctx, fc.st, &fc.coord, fc.onda.ID, u, fc.ensaio)

		verificarT2Creditada := func(nome string, l ladoMedicao148, refEsperada refOperacaoMedicao148) {
			t.Helper()
			if l.DespachosObservados != 2 || l.DespachosPorPapel["implementacao"] != 1 || l.DespachosPorPapel["revisao"] != 1 || l.EnviosNaoCasados != 0 {
				t.Fatalf("%s: totais inesperados %+v", nome, l)
			}
			achouT2 := false
			for _, cr := range l.EntregasCreditadas {
				if cr.Papel == "implementacao" {
					if cr.Tentativa != 2 || cr.RefInterna != refEsperada.RefInterna || cr.Agente != "tg-148_executor" || cr.Sessao != "sess-tg-148_executor" {
						t.Fatalf("%s: entrega de implementação creditada errada: %+v (esperado ref=%q t=2)", nome, cr, refEsperada.RefInterna)
					}
					achouT2 = true
				}
			}
			if !achouT2 {
				t.Fatalf("%s: t2 não encontrada nas entregas creditadas %+v", nome, l.EntregasCreditadas)
			}
		}
		verificarT2Creditada("base_mesma_sessao", lb, refBaseT2)
		verificarT2Creditada("cand_mesma_sessao", lc, refCandT2)
		// Equivalência semântica mesmo com identificadores internos diferentes (reserva:... vs despacho:...).
		if refBaseT2.RefInterna == refCandT2.RefInterna {
			t.Fatalf("esperava identificadores internos distintos entre base e consolidado")
		}
		if comp := compararMedicao148(esp, lb, lc); comp.Status != "ok" || comp.CoberturaRevisaoPct != 100 {
			t.Fatalf("cenario 6 comparação válida falhou: %+v", comp)
		}

		// Permutação: inverter a ordem de operações da Store, recibos e marcos preserva exatamente o resultado!
		for _, lado := range []struct {
			nome string
			f    fluxo148
		}{{"base", fb}, {"consolidado", fc}} {
			desps, err := lado.f.st.ConsultarDespachoExecucao(ctx, &lado.f.coord, central.FiltroDespachoExecucao{OndaID: lado.f.onda.ID})
			if err != nil {
				t.Fatal(err)
			}
			res, err := lado.f.st.ListarReservas(ctx, central.FiltroReservas{OndaID: lado.f.onda.ID})
			if err != nil {
				t.Fatal(err)
			}
			diario, err := lado.f.st.Diario(ctx, &lado.f.coord, central.FiltroDiario{OndaID: lado.f.onda.ID})
			if err != nil {
				t.Fatal(err)
			}
			inicios := lado.f.transp.iniciosCopia()
			ops := extrairOperacoesStore148(lado.f.onda.ID, desps, res, diario, inicios...)
			recs := lado.f.transp.enviosCopia()
			mcs := extrairMarcosDespacho148(diario)

			orig := casarRegistrosMedicao148(ops, recs, mcs)
			invOps := extrairOperacoesStore148(lado.f.onda.ID, inverterSlice148(desps), inverterSlice148(res), inverterSlice148(diario), inverterSlice148(inicios)...)
			invMcs := extrairMarcosDespacho148(inverterSlice148(diario))
			invRecs := inverterSlice148(recs)
			perm := casarRegistrosMedicao148(inverterSlice148(invOps), invRecs, inverterSlice148(invMcs))

			origJSON, _ := json.Marshal(orig)
			permJSON, _ := json.Marshal(perm)
			if string(origJSON) != string(permJSON) {
				t.Fatalf("%s permutação alterou resultado:\norig=%s\nperm=%s", lado.nome, origJSON, permJSON)
			}
		}
	})

	// Cenário 7: outro agente com mesmo papel, outra US, duplicidade, recibo órfão e erro simétrico -> inconclusiva em ambos os fluxos.
	t.Run("cenario7_outro_agente_outra_us_duplicidade_e_erro_simetrico", func(t *testing.T) {
		// 7a. Outro agente com mesmo papel (tg-999_executor) na base, no consolidado e simetricamente.
		fbOutro, _ := montarBaseMesmaSessao(t, false, true, false, false, "tg-999_executor", nil)
		lbOutro := extrairLadoObservado(t, ctx, fbOutro.st, &fbOutro.coord, fbOutro.onda.ID, u, fbOutro.ensaio)
		if lbOutro.RecibosOrfaos == 0 || lbOutro.DespachosPorPapel["implementacao"] != 0 {
			t.Fatalf("base outro agente deveria recusar recibo: %+v", lbOutro)
		}
		exigirInconclusiva("outro_agente_base", compararMedicao148(esp, lbOutro, ladoCNormal))

		// No consolidado, tanto um despacho direcionado a tg-999_executor quanto um recibo do
		// transporte com agente divergente tg-999_executor invalidam a comparação em orq/148.
		fcOutro, _ := montarCandMesmaSessao(t, false, false, false, false, "tg-999_executor", nil)
		lcOutroAg := extrairLadoObservado(t, ctx, fcOutro.st, &fcOutro.coord, fcOutro.onda.ID, u, fcOutro.ensaio)
		exigirInconclusiva("outro_agente_cand_despacho", compararMedicao148(esp, ladoBNormal, lcOutroAg))
		exigirInconclusiva("outro_agente_simetrico_despacho", compararMedicao148(esp, lbOutro, lcOutroAg))

		fcOutroRec := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
		fcOutroRec.transp.mu.Lock()
		fcOutroRec.transp.envios[0].Agente = "tg-999_executor"
		fcOutroRec.transp.mu.Unlock()
		lcOutro := extrairLadoObservado(t, ctx, fcOutroRec.st, &fcOutroRec.coord, fcOutroRec.onda.ID, u, fcOutroRec.ensaio)
		if lcOutro.RecibosOrfaos == 0 || lcOutro.DespachosPorPapel["implementacao"] != 0 {
			t.Fatalf("cand outro agente deveria recusar recibo: %+v", lcOutro)
		}
		exigirInconclusiva("outro_agente_cand", compararMedicao148(esp, ladoBNormal, lcOutro))
		exigirInconclusiva("outro_agente_simetrico", compararMedicao148(esp, lbOutro, lcOutro))

		// 7b. Outra US na referência de operação do recibo (orq/999) em ambos os fluxos e simetricamente.
		u999 := refs.US{Projeto: "orq", Ref: 999}
		fbUS, _ := montarBaseMesmaSessao(t, false, true, false, false, "", &u999)
		lbUS := extrairLadoObservado(t, ctx, fbUS.st, &fbUS.coord, fbUS.onda.ID, u, fbUS.ensaio)
		exigirInconclusiva("outra_us_base", compararMedicao148(esp, lbUS, ladoCNormal))

		fcUS, _ := montarCandMesmaSessao(t, false, false, false, false, "", &u999)
		lcUS := extrairLadoObservado(t, ctx, fcUS.st, &fcUS.coord, fcUS.onda.ID, u, fcUS.ensaio)
		exigirInconclusiva("outra_us_cand", compararMedicao148(esp, ladoBNormal, lcUS))
		exigirInconclusiva("outra_us_simetrico", compararMedicao148(esp, lbUS, lcUS))

		// 7c. Duplicidade de recibo e de marco em ambos os fluxos e simetricamente.
		fbDupRec, _ := montarBaseMesmaSessao(t, false, true, false, true, "", nil)
		lbDupRec := extrairLadoObservado(t, ctx, fbDupRec.st, &fbDupRec.coord, fbDupRec.onda.ID, u, fbDupRec.ensaio)
		if lbDupRec.Duplicidades != 1 {
			t.Fatalf("base duplicidade recibo: esperava 1, veio %+v", lbDupRec)
		}
		exigirInconclusiva("dup_recibo_base", compararMedicao148(esp, lbDupRec, ladoCNormal))

		fcDupRec, _ := montarCandMesmaSessao(t, false, false, false, true, "", nil)
		lcDupRec := extrairLadoObservado(t, ctx, fcDupRec.st, &fcDupRec.coord, fcDupRec.onda.ID, u, fcDupRec.ensaio)
		if lcDupRec.Duplicidades != 1 {
			t.Fatalf("cand duplicidade recibo: esperava 1, veio %+v", lcDupRec)
		}
		exigirInconclusiva("dup_recibo_cand", compararMedicao148(esp, ladoBNormal, lcDupRec))
		exigirInconclusiva("dup_recibo_simetrico", compararMedicao148(esp, lbDupRec, lcDupRec))

		fbDupMc, _ := montarBaseMesmaSessao(t, false, true, true, false, "", nil)
		lbDupMc := extrairLadoObservado(t, ctx, fbDupMc.st, &fbDupMc.coord, fbDupMc.onda.ID, u, fbDupMc.ensaio)
		if lbDupMc.Duplicidades != 1 {
			t.Fatalf("base duplicidade marco: esperava 1, veio %+v", lbDupMc)
		}
		exigirInconclusiva("dup_marco_base", compararMedicao148(esp, lbDupMc, ladoCNormal))

		fcDupMc, _ := montarCandMesmaSessao(t, false, false, true, false, "", nil)
		lcDupMc := extrairLadoObservado(t, ctx, fcDupMc.st, &fcDupMc.coord, fcDupMc.onda.ID, u, fcDupMc.ensaio)
		if lcDupMc.MarcosOrfaos != 1 {
			t.Fatalf("cand marco extra/duplicado: esperava 1 marco órfão, veio %+v", lcDupMc)
		}
		exigirInconclusiva("dup_marco_cand", compararMedicao148(esp, ladoBNormal, lcDupMc))
		exigirInconclusiva("dup_marco_simetrico", compararMedicao148(esp, lbDupMc, lcDupMc))
	})

	// Cenário 8: mesma entrada idempotente repetida e cenário válido completo -> uma entrega por
	// operação, comparação válida e contagens preservadas.
	t.Run("cenario8_idempotencia_repetida_e_cenario_valido", func(t *testing.T) {
		fb := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
		fc := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
		// Repete a mesma entrada idempotente nos dois fluxos:
		rod1, papExec, papRev := 1, "implementacao", "revisao"
		em := time.Now().UTC().Format(time.RFC3339Nano)
		if v, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "base-despacho-implementacao:t1", OrigemEm: &em, Rodada: &rod1, Papel: &papExec,
		}); err != nil || v.Criado {
			t.Fatalf("replay idempotente marco base exec: %+v err=%v", v, err)
		}
		if v, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "base-despacho-revisao:t1", OrigemEm: &em, Rodada: &rod1, Papel: &papRev,
		}); err != nil || v.Criado {
			t.Fatalf("replay idempotente marco base rev: %+v err=%v", v, err)
		}
		if err := fc.replay(); err != nil {
			t.Fatalf("replay idempotente candidato: %v", err)
		}
		lb := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
		lc := extrairLadoObservado(t, ctx, fc.st, &fc.coord, fc.onda.ID, u, fc.ensaio)
		comp := compararMedicao148(esp, lb, lc)
		if comp.Status != "ok" || comp.CoberturaRevisaoPct != 100 || lb.DespachosObservados != 2 || lc.DespachosObservados != 2 || lb.EnviosNaoCasados != 0 || lc.EnviosNaoCasados != 0 {
			t.Fatalf("cenario 8 falhou: base=%+v cand=%+v comp=%+v", lb, lc, comp)
		}
		if len(lb.EntregasCreditadas) != 2 || len(lc.EntregasCreditadas) != 2 {
			t.Fatalf("esperava 2 entregas creditadas em cada fluxo: base=%+v cand=%+v", lb.EntregasCreditadas, lc.EntregasCreditadas)
		}
	})
}

// TestMedicao148R9DestinoIndependenteReservaIncompletaESessao cobre os achados S5 da revisão R8:
// painel e sessão esperados precisam ser comprovados independentemente do recibo e mesmo quando a
// reserva na base fragmentada não tem pane_id vinculado; divergências em qualquer um dos dois fluxos
// invalidam o ensaio com cobertura 0 e reduções nulas, enquanto os controles válidos permanecem ok.
func TestMedicao148R9DestinoIndependenteReservaIncompletaESessao(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	esp := cenario148()

	exigirInconclusiva := func(t *testing.T, nome string, comp comparacao148) {
		t.Helper()
		if comp.Status != "inconclusiva" || comp.CoberturaRevisaoPct != 0 || comp.ReducaoChamadasPct != nil || comp.ReducaoCharsPct != nil {
			t.Fatalf("%s: esperava inconclusiva com cobertura=0 e reduções nulas, veio %+v", nome, comp)
		}
	}

	fcNom := executarFluxoCandidato148(t, ctx, u, opcoesFluxoCandidato148{})
	ladoCNom := extrairLadoObservado(t, ctx, fcNom.st, &fcNom.coord, fcNom.onda.ID, u, fcNom.ensaio)
	fbNom := executarFluxoBase148(t, ctx, u, opcoesFluxoBase148{})
	ladoBNom := extrairLadoObservado(t, ctx, fbNom.st, &fbNom.coord, fbNom.onda.ID, u, fbNom.ensaio)

	// Fluxo base completo (reserva do revisor sem PaneID vinculado) com injeção entre conferência e envio.
	executarBaseComInjecao := func(t *testing.T, alvoPapel, novoPane, novaSessao string, vincularPaneExecReserva bool) fluxo148 {
		t.Helper()
		st, coord, onda := novaStore148(t, ctx, "onda-148-r9-base", u)
		e := novoEnsaio148(t, "base-r9")
		h := novoTransporte148(map[string]string{"tg-148_executor": modExec148, "tg-148_revisor": modRev148})
		e.transporte = h
		f := fluxo148{st: st, coord: coord, onda: onda, ensaio: e, transp: h}
		rod1 := 1
		papelPtr := func(p string) *string { return &p }
		refRes := func(id, ger int64) *string {
			s := fmt.Sprintf("reserva:%d:g%d", id, ger)
			return &s
		}

		resExec := exigirReserva148(t, e, "despacho", "reserva executor", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
				Dono: coord.Nome, ChaveIdempotente: "res-r9-exec", TTLMS: 300000,
			})
		})
		cExec := contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil)
		if _, err := e.chamar("despacho", "contrato executor", func() (any, error) {
			return st.RegistrarDespacho(ctx, &coord, resExec.ID, cExec, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.chamar("despacho", "herdr start executor", func() (any, error) {
			return h.StartAgente(ctx, "agy", "tg-148_executor", "wA:p9R", nil)
		}); err != nil {
			t.Fatal(err)
		}
		if vincularPaneExecReserva {
			paneExec := "wA:p9R"
			if _, err := e.chamar("despacho", "reserva vincular pane executor", func() (any, error) {
				return st.RenovarReserva(ctx, &coord, central.PedidoRenovacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao, PaneID: &paneExec, TTLMS: 300000})
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.chamar("despacho", "conferencia executor", func() (any, error) {
			return st.RegistrarConferenciaDespacho(ctx, &coord, resExec.ID, cExec, central.IdentidadeObservada{
				PaneID: "wA:p9R", Harness: "agy", Modelo: modExec148, Esforco: "medium", Familia: "gemini",
			})
		}); err != nil {
			t.Fatal(err)
		}
		if alvoPapel == "implementacao" {
			h.mu.Lock()
			z := h.estado["tg-148_executor"]
			if novoPane != "" {
				z.Pane = novoPane
			}
			if novaSessao != "" {
				z.Sessao = novaSessao
			}
			h.estado["tg-148_executor"] = z
			h.mu.Unlock()
		}
		hExec := h.paraOperacao(novaRefOperacaoBase148(onda.ID, u, 1, rod1, "implementacao", 1, resExec.ID, resExec.Geracao))
		estExec, _ := hExec.EstadoAgente(ctx, "tg-148_executor")
		if _, err := e.chamar("despacho", "prompt executor", func() (any, error) {
			return hExec.EnviarPrompt(ctx, "tg-148_executor", "prompt exec", estExec.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		emExec := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := e.chamar("despacho", "telemetria despacho implementacao", func() (any, error) {
			return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "base-despacho-implementacao:t1", OrigemEm: &emExec, Rodada: &rod1, Papel: papelPtr("implementacao"), Referencia: refRes(resExec.ID, resExec.Geracao),
			})
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AdicionarMR(ctx, &coord, u, prMedicao148); err != nil {
			t.Fatal(err)
		}
		e.controle("liberar_geracao_errada", func() error {
			_, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao + 5})
			return err
		})
		h.concluir("tg-148_executor")
		disp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := e.chamar("revisao", "telemetria relatorio_disponivel", func() (any, error) {
			return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "relatorio_disponivel", Chave: "base-r9-disp-1", OrigemEm: &disp, Rodada: &rod1, Papel: papelPtr("implementacao"),
			})
		}); err != nil {
			t.Fatal(err)
		}
		libPed := central.PedidoLiberacao{ID: resExec.ID, Dono: coord.Nome, Geracao: resExec.Geracao}
		if vincularPaneExecReserva {
			estExecPos, _ := h.EstadoAgente(ctx, "tg-148_executor")
			libPed.PaneVerificado = &central.PaneVerificado{PaneID: estExecPos.Pane, Status: estExecPos.Estado, VerificadoEm: time.Now().UTC().Format(time.RFC3339Nano)}
		}
		if _, err := st.LiberarReserva(ctx, &coord, libPed); err != nil {
			t.Fatal(err)
		}

		resRev := exigirReserva148(t, e, "revisao", "reserva revisor", func() (any, error) {
			return st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
				OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
				Dono: coord.Nome, ChaveIdempotente: "res-r9-rev", TTLMS: 300000,
			})
		})
		cRev := contratoMedicao148(u, "revisao", modRev148, "gpt", shaMedicao148, []string{"gemini"})
		if _, err := st.RegistrarDespacho(ctx, &coord, resRev.ID, cRev, central.AlvoDespacho{Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: shaMedicao148}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.StartAgente(ctx, "agy", "tg-148_revisor", "wA:p9T", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctx, &coord, resRev.ID, cRev, central.IdentidadeObservada{
			PaneID: "wA:p9T", Harness: "agy", Modelo: modRev148, Esforco: "medium", Familia: "gpt",
		}); err != nil {
			t.Fatal(err)
		}
		if alvoPapel == "revisao" {
			h.mu.Lock()
			z := h.estado["tg-148_revisor"]
			if novoPane != "" {
				z.Pane = novoPane
			}
			if novaSessao != "" {
				z.Sessao = novaSessao
			}
			h.estado["tg-148_revisor"] = z
			h.mu.Unlock()
		}
		hRev := h.paraOperacao(novaRefOperacaoBase148(onda.ID, u, 1, rod1, "revisao", 1, resRev.ID, resRev.Geracao))
		estRev, _ := hRev.EstadoAgente(ctx, "tg-148_revisor")
		if _, err := e.chamar("revisao", "prompt revisor", func() (any, error) {
			return hRev.EnviarPrompt(ctx, "tg-148_revisor", "prompt rev", estRev.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		emRev := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "despacho", Chave: "base-despacho-revisao:t1", OrigemEm: &emRev, Rodada: &rod1, Papel: papelPtr("revisao"), Referencia: refRes(resRev.ID, resRev.Geracao),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
			Tipo: "revisao_inicio", Chave: "base-r9-rev-ini-1", OrigemEm: &emRev, Rodada: &rod1, Papel: papelPtr("revisao"),
		}); err != nil {
			t.Fatal(err)
		}
		e.registrarConsumo(ctx, st, &coord, onda.ID, u)
		return f
	}

	casosBase := []struct {
		nome         string
		papel        string
		novoPane     string
		novaSessao   string
		vincularExec bool
		esperadoOK   bool
	}{
		{"base_revisor_controle_valido", "", "", "", true, true},
		{"base_revisor_painel_divergente", "revisao", "wA:p99", "", true, false},
		{"base_revisor_sessao_divergente", "revisao", "", "nova", true, false},
		{"base_revisor_painel_e_sessao_divergentes", "revisao", "wA:p99", "nova", true, false},
		{"base_executor_sem_pane_reserva_controle_valido", "", "", "", false, true},
		{"base_executor_sem_pane_reserva_painel_divergente", "implementacao", "wA:p99", "", false, false},
		{"base_executor_sem_pane_reserva_sessao_divergente", "implementacao", "", "substituta", false, false},
	}
	for _, tc := range casosBase {
		t.Run(tc.nome, func(t *testing.T) {
			f := executarBaseComInjecao(t, tc.papel, tc.novoPane, tc.novaSessao, tc.vincularExec)
			l := extrairLadoObservado(t, ctx, f.st, &f.coord, f.onda.ID, u, f.ensaio)
			comp := compararMedicao148(esp, l, ladoCNom)
			if tc.esperadoOK {
				if comp.Status != "ok" || comp.CoberturaRevisaoPct != 100 || l.DespachosObservados != 2 || len(l.EntregasCreditadas) != 2 {
					t.Fatalf("%s esperava ok: lado=%+v comp=%+v", tc.nome, l, comp)
				}
				if l.EntregasCreditadas[0].Pane != "wA:p9R" || l.EntregasCreditadas[1].Pane != "wA:p9T" {
					t.Fatalf("%s panes creditados inesperados: %+v", tc.nome, l.EntregasCreditadas)
				}
			} else {
				exigirInconclusiva(t, tc.nome, comp)
				if l.RecibosOrfaos < 1 {
					t.Fatalf("%s esperava recibo órfão/incompatível, veio %+v", tc.nome, l)
				}
			}
		})
	}

	// Fluxo consolidado: controle válido e divergências independentes de painel, sessão e destino ausente.
	t.Run("consolidado_destino_independente", func(t *testing.T) {
		desps, err := fcNom.st.ConsultarDespachoExecucao(ctx, &fcNom.coord, central.FiltroDespachoExecucao{OndaID: fcNom.onda.ID, US: &u})
		if err != nil {
			t.Fatal(err)
		}
		res, err := fcNom.st.ListarReservas(ctx, central.FiltroReservas{OndaID: fcNom.onda.ID})
		if err != nil {
			t.Fatal(err)
		}
		diario, err := fcNom.st.Diario(ctx, &fcNom.coord, central.FiltroDiario{OndaID: fcNom.onda.ID})
		if err != nil {
			t.Fatal(err)
		}
		opsBase := extrairOperacoesStore148(fcNom.onda.ID, desps, res, diario)
		recsBase := fcNom.transp.enviosCopia()
		mcsBase := extrairMarcosDespacho148(diario)

		// Controle válido.
		casOK := casarRegistrosMedicao148(opsBase, recsBase, mcsBase)
		if casOK.DespachosObservados != 2 || casOK.EnviosNaoCasados != 0 {
			t.Fatalf("consolidado controle válido falhou: %+v", casOK)
		}
		if comp := compararMedicao148(esp, ladoBNom, ladoCNom); comp.Status != "ok" || comp.CoberturaRevisaoPct != 100 {
			t.Fatalf("comparação consolidada controle válido falhou: %+v", comp)
		}

		// Recibo com painel divergente no consolidado.
		recsPane := append([]envioTransporte148(nil), recsBase...)
		recsPane[1].Pane = "wA:p99"
		casPane := casarRegistrosMedicao148(opsBase, recsPane, mcsBase)
		if casPane.RecibosOrfaos != 1 || casPane.DespachosObservados != 1 {
			t.Fatalf("consolidado painel divergente deveria recusar recibo: %+v", casPane)
		}

		// Recibo com sessão divergente no consolidado.
		recsSess := append([]envioTransporte148(nil), recsBase...)
		recsSess[1].Sessao = "sess-substituta"
		casSess := casarRegistrosMedicao148(opsBase, recsSess, mcsBase)
		if casSess.RecibosOrfaos != 1 || casSess.DespachosObservados != 1 {
			t.Fatalf("consolidado sessão divergente deveria recusar recibo: %+v", casSess)
		}

		// Fail-closed quando a operação na Store omite painel ou sessão esperados.
		opsSemPane := append([]opStoreMedicao148(nil), opsBase...)
		opsSemPane[1].PaneEsperado = ""
		casSemPane := casarRegistrosMedicao148(opsSemPane, recsBase, mcsBase)
		if casSemPane.RecibosOrfaos != 1 || casSemPane.DespachosObservados != 1 {
			t.Fatalf("consolidado sem pane esperado deveria falhar fechado: %+v", casSemPane)
		}
		opsSemSess := append([]opStoreMedicao148(nil), opsBase...)
		opsSemSess[1].SessaoEsperada = ""
		casSemSess := casarRegistrosMedicao148(opsSemSess, recsBase, mcsBase)
		if casSemSess.RecibosOrfaos != 1 || casSemSess.DespachosObservados != 1 {
			t.Fatalf("consolidado sem sessão esperada deveria falhar fechado: %+v", casSemSess)
		}
	})
}
