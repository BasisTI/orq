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
	DespachosObservados      int            // operações confirmadas (Store + transporte + marco com identidade exata)
	EnviosRevisao            int            // entregas confirmadas ao revisor
	DespachosPorPapel        map[string]int // entregas confirmadas por papel (marco casado com a operação/transporte)
	EnviosTransporte         int            // total bruto de envios aceitos pelo transporte
	EnviosTransportePorPapel map[string]int // envios aceitos pelo transporte por papel
	EnviosNaoCasados         int            // entregas excedentes no transporte, operações sem marco ou sem transporte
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
	if l.EnviosNaoCasados > 0 {
		return fmt.Errorf("entregas confirmadas sem casamento exato com marco/operação (nao_casados=%d, transporte=%d, despachos=%d)",
			l.EnviosNaoCasados, l.EnviosTransporte, l.DespachosObservados)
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
	if l.PRURL != esp.PRURL || l.SHA != esp.SHA {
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
	t         *testing.T
	nome      string
	chamadas  []chamadaEnsaio148
	controles []string
	aceitos   []string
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
	Agente string
	Sessao string
	Em     time.Time
}

type transporte148 struct {
	mu       sync.Mutex
	snapshot despacho.HerdrSnapshot
	estado   map[string]despacho.EstadoAgenteHerdr
	modelo   map[string]string
	envios   []envioTransporte148
	panes    int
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
	return "model: " + h.modelo[agente], nil
}

func (h *transporte148) SuportaSessao(context.Context) (bool, error) { return true, nil }

func (h *transporte148) StartAgente(_ context.Context, kind, nome, pane string, _ []string) (despacho.ResultadoStartHerdr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := "sess-" + nome
	h.snapshot.Agents = append(h.snapshot.Agents, despacho.HerdrAgent{Name: nome, PaneID: pane, WorkspaceID: "wA", Kind: kind, Status: "idle", SessionID: sess})
	h.estado[nome] = despacho.EstadoAgenteHerdr{Sinal: "idle", Agente: nome, Estado: "idle", Pane: pane, Sessao: sess}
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
func (h *transporte148) EnviarPrompt(_ context.Context, agente, _, sessao string, _ int) (despacho.ResultadoPromptHerdr, error) {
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
	h.envios = append(h.envios, envioTransporte148{Agente: agente, Sessao: sessao, Em: time.Now().UTC()})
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

// --- Extração idêntica para os dois lados ---

// extrairLadoObservado lê exclusivamente fatos da Store: consumo registrado (chamadas, retorno e
// duração medidos), marcos de telemetria do diário, contratos validados e despachos. Um despacho só
// conta com o marco "despacho" (gravado após a confirmação do transporte) e, quando a Store tem
// despacho_execucao daquele papel, com envio confirmado nele. Reservas nunca contam.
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

	// Confirmações independentes do transporte (bruto, sem ocultar envios excedentes).
	var enviosTransp []envioTransporte148
	enviosTranspPorPapel := map[string]int{}
	if e.transporte != nil {
		enviosTransp = e.transporte.enviosCopia()
		for _, env := range enviosTransp {
			if p := papelDoAgente148(env.Agente); p != "" {
				enviosTranspPorPapel[p]++
			}
		}
	}
	desps, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{US: &u, Ciclo: 1})
	if err != nil {
		t.Fatalf("ConsultarDespachoExecucao: %v", err)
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

	// S5 (R7): relaciona cada entrega confirmada do transporte à identidade da operação na Store
	// (chave/referência, papel, rodada e tentativa) nos dois fluxos, revelando excedentes e ausências.
	type operacaoConfirmada148 struct {
		ChaveOperacao string // candidato: "despacho:" + d.ChaveIdempotente; base: ""
		Referencia    string // base: "reserva:<id>"
		Papel         string
		Rodada        int
		Tentativa     int
		Casada        bool
	}
	var opsConfirmadas []operacaoConfirmada148
	usadoTransp := make([]bool, len(enviosTransp))
	entregasSemTransporte := 0

	if len(desps) > 0 {
		// Fluxo consolidado: cada despacho_execucao enviado precisa de envio correspondente no
		// transporte (mesmo agente e mesma sessão) e casa pelo identificador exato da operação.
		sort.Slice(desps, func(i, j int) bool { return desps[i].ID < desps[j].ID })
		for _, d := range desps {
			if (d.Estado != central.DespachoEnviado && d.Estado != central.DespachoConcluido) || d.EnviadoEm == nil || *d.EnviadoEm == "" {
				continue
			}
			achou := -1
			for i, env := range enviosTransp {
				if usadoTransp[i] {
					continue
				}
				if papelDoAgente148(env.Agente) != d.Papel {
					continue
				}
				if d.AgenteNome != nil && *d.AgenteNome != "" && env.Agente != *d.AgenteNome {
					continue
				}
				if d.SessaoID != nil && *d.SessaoID != "" && env.Sessao != *d.SessaoID {
					continue
				}
				achou = i
				break
			}
			if achou < 0 {
				entregasSemTransporte++
				continue
			}
			usadoTransp[achou] = true
			opsConfirmadas = append(opsConfirmadas, operacaoConfirmada148{
				ChaveOperacao: "despacho:" + d.ChaveIdempotente,
				Papel:         d.Papel,
				Rodada:        d.Rodada,
				Tentativa:     d.Tentativa,
			})
		}
	} else {
		// Fluxo fragmentado (base): deriva as operações validadas e conferidas do diário da Store
		// por (reserva_id, papel, rodada, tentativa) e casa cada uma 1-para-1 com o transporte.
		type opBase148 struct {
			ReservaID int64
			EvID      int64
			Papel     string
			Rodada    int
			Tentativa int
			Conferida bool
			Abortada  bool
		}
		var opsBase []*opBase148
		opPorReserva := map[int64]*opBase148{}
		tentPorPapelRod := map[string]int{}
		marcosDespachoVistos := map[string]int{}
		for _, ev := range diario {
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
				if _, ja := opPorReserva[resID]; ja {
					continue
				}
				k := fmt.Sprintf("%s:r%d", pap, rod)
				// Se houve operação anterior para o mesmo (papel, rodada) já liberada sem marco
				// de despacho antes de abrir esta nova reserva, ela foi abortada sem envio.
				for _, ant := range opsBase {
					if ant.Papel == pap && ant.Rodada == rod && !ant.Abortada {
						if marcosDespachoVistos[fmt.Sprintf("%s:r%d:t%d", pap, rod, ant.Tentativa)] == 0 && ant.Conferida {
							// Só marca abortada se já foi liberada antes desta nova operação.
							if liberadaAntesDe148(diario, ant.ReservaID, ev.ID) {
								ant.Abortada = true
							}
						}
					}
				}
				tentPorPapelRod[k]++
				op := &opBase148{
					ReservaID: resID,
					EvID:      ev.ID,
					Papel:     pap,
					Rodada:    rod,
					Tentativa: tentPorPapelRod[k],
				}
				opsBase = append(opsBase, op)
				opPorReserva[resID] = op
			case "us.despacho_conferido":
				resID := int64DoJSON148(m["reserva_id"])
				div, _ := m["divergencia"].(bool)
				if op, ok := opPorReserva[resID]; ok {
					op.Conferida = !div
				}
			case "us.despacho_divergencia":
				resID := int64DoJSON148(m["reserva_id"])
				if op, ok := opPorReserva[resID]; ok {
					op.Conferida = false
				}
			case "us.telemetria":
				if tipoTel, _ := m["tipo"].(string); tipoTel == "despacho" {
					pap, _ := m["papel"].(string)
					rod := intDoJSON148(m["rodada"])
					if tent, okT := tentativaExplicitaDaChave148(m["chave"]); okT && pap != "" && rod > 0 {
						marcosDespachoVistos[fmt.Sprintf("%s:r%d:t%d", pap, rod, tent)]++
					}
				}
			}
		}
		for _, op := range opsBase {
			if !op.Conferida || op.Abortada {
				continue
			}
			achou := -1
			for i, env := range enviosTransp {
				if usadoTransp[i] {
					continue
				}
				if papelDoAgente148(env.Agente) != op.Papel {
					continue
				}
				achou = i
				break
			}
			if achou < 0 {
				continue
			}
			usadoTransp[achou] = true
			opsConfirmadas = append(opsConfirmadas, operacaoConfirmada148{
				Referencia: fmt.Sprintf("reserva:%d", op.ReservaID),
				Papel:      op.Papel,
				Rodada:     op.Rodada,
				Tentativa:  op.Tentativa,
			})
		}
	}

	enviosExcedentes := 0
	for _, usado := range usadoTransp {
		if !usado {
			enviosExcedentes++
		}
	}

	familiaPorPapel := map[string]string{}
	var papelIni string
	despachosObs, enviosRev := 0, 0
	contadosPorPapel := map[string]int{}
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
			pap, _ := m["papel"].(string)
			chave, _ := m["chave"].(string)
			rod := intDoJSON148(m["rodada"])
			cicloEv := intDoJSON148(m["ciclo"])
			refEv, _ := m["referencia"].(string)
			if cicloEv != 0 && cicloEv != 1 {
				continue
			}
			switch tipoTel {
			case "despacho":
				tent, okTent := tentativaExplicitaDaChave148(chave)
				if pap == "" || rod <= 0 || !okTent {
					continue
				}
				// S5 (R7): casa 1-para-1 pela identidade da operação (chave no consolidado;
				// papel + rodada + tentativa + referência quando presente na base).
				casou := -1
				for i := range opsConfirmadas {
					op := &opsConfirmadas[i]
					if op.Casada {
						continue
					}
					if op.Papel != pap || op.Rodada != rod || op.Tentativa != tent {
						continue
					}
					if op.ChaveOperacao != "" && op.ChaveOperacao != chave {
						continue
					}
					if op.ChaveOperacao == "" && refEv != "" && op.Referencia != "" && refEv != op.Referencia {
						continue
					}
					casou = i
					break
				}
				if casou < 0 {
					continue
				}
				opsConfirmadas[casou].Casada = true
				contadosPorPapel[pap]++
				despachosObs++
				if papelIni == "" {
					papelIni = pap
				}
				if pap == "revisao" {
					enviosRev++
				}
			case "relatorio_disponivel":
				if dispEm == nil && (rod == 0 || rod == 1) {
					dispEm = parseTS148(origemEm)
				}
			case "revisao_inicio":
				if revIniEm == nil && (rod == 0 || rod == 1) {
					revIniEm = parseTS148(origemEm)
				}
			}
		}
	}
	opsSemMarco := 0
	for _, op := range opsConfirmadas {
		if !op.Casada {
			opsSemMarco++
		}
	}
	enviosNaoCasados := enviosExcedentes + opsSemMarco + entregasSemTransporte

	famExec, famRev := "", ""
	if contadosPorPapel["implementacao"] > 0 {
		famExec = familiaPorPapel["implementacao"]
	}
	if contadosPorPapel["revisao"] > 0 {
		famRev = familiaPorPapel["revisao"]
	}
	revElegiveis := 0
	if dispEm != nil {
		revElegiveis = 1
	}
	revIndep := 0
	if dispEm != nil && revIniEm != nil && !revIniEm.Before(*dispEm) && enviosRev > 0 && famExec != "" && famRev != "" && famExec != famRev {
		revIndep = 1
	}
	return ladoMedicao148{
		US:                       usObs,
		Ciclo:                    1,
		PapelInicial:             papelIni,
		Fases:                    fasesObs,
		Rodadas:                  1,
		AutorizacaoAte:           onda.AutorizacaoAte,
		PRURL:                    prObs,
		SHA:                      shaObs,
		FamiliaExecutor:          famExec,
		FamiliaRevisor:           famRev,
		DespachosObservados:      despachosObs,
		EnviosRevisao:            enviosRev,
		DespachosPorPapel:        contadosPorPapel,
		EnviosTransporte:         len(enviosTransp),
		EnviosTransportePorPapel: enviosTranspPorPapel,
		EnviosNaoCasados:         enviosNaoCasados,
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
	refReserva := func(id int64) *string {
		if id <= 0 {
			return nil
		}
		s := fmt.Sprintf("reserva:%d", id)
		return &s
	}
	enviar := func(fase, agente, pap string, resID int64) {
		if op.marcosSemTransporte {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			exigir(e.chamar(fase, "telemetria despacho "+pap, func() (any, error) {
				return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
					Tipo: "despacho", Chave: "base-despacho-" + pap + ":t1", OrigemEm: &em, Rodada: &rod1, Papel: papel(pap), Referencia: refReserva(resID),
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
		est := exigir(e.chamar(fase, "herdr estado "+agente, func() (any, error) { return h.EstadoAgente(ctx, agente) })).(despacho.EstadoAgenteHerdr)
		pr := exigir(e.chamar(fase, "herdr prompt "+agente, func() (any, error) {
			return h.EnviarPrompt(ctx, agente, "prompt", est.Sessao, 60000)
		})).(despacho.ResultadoPromptHerdr)
		if pr.Sinal != "entregue" {
			return
		}
		em := time.Now().UTC().Format(time.RFC3339Nano)
		exigir(e.chamar(fase, "telemetria despacho "+pap, func() (any, error) {
			return st.RegistrarTelemetria(ctx, &coord, u, central.NovoEventoTelemetria{
				Tipo: "despacho", Chave: "base-despacho-" + pap + ":t1", OrigemEm: &em, Rodada: &rod1, Papel: papel(pap), Referencia: refReserva(resID),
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
		enviar("despacho", "tg-148_executor", "implementacao", resExec.ID)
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
		enviar("revisao", "tg-148_revisor", "revisao", resRev.ID)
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
	ad := despacho.Adaptadores{Herdr: h}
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
	adTr := despacho.Adaptadores{
		Herdr: h,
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
		PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: modRev148, TitularExecucao: "pid-cand",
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

	// Marco extra no fluxo fragmentado, sem novo envio pelo transporte: continua 2 despachos.
	rodX, papX := 1, "revisao"
	emX := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{Tipo: "despacho", Chave: "marco-extra", OrigemEm: &emX, Rodada: &rodX, Papel: &papX}); err != nil {
		t.Fatalf("marco extra: %v", err)
	}
	ladoBExtra := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio)
	if fb.transp.totalEnvios() != 2 || ladoBExtra.DespachosObservados != 2 || ladoBExtra.EnviosRevisao != 1 {
		t.Fatalf("S5: marco extra sem transporte contado: %+v (transporte=%d)", ladoBExtra, fb.transp.totalEnvios())
	}
	// Marco de segunda tentativa sem envio: também não conta.
	emY := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := fb.st.RegistrarTelemetria(ctx, &fb.coord, u, central.NovoEventoTelemetria{Tipo: "despacho", Chave: "marco-extra:t2", OrigemEm: &emY, Rodada: &rodX, Papel: &papX}); err != nil {
		t.Fatalf("marco t2: %v", err)
	}
	if l := extrairLadoObservado(t, ctx, fb.st, &fb.coord, fb.onda.ID, u, fb.ensaio); l.DespachosObservados != 2 || l.EnviosRevisao != 1 {
		t.Fatalf("S5: marco de tentativa sem envio contado: %+v", l)
	}
	if r := compararMedicao148(esp, ladoBExtra, ladoC); r.Status != "ok" {
		t.Fatalf("S5: controle válido após marco extra deveria seguir ok: %+v", r)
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
		ad := despacho.Adaptadores{Herdr: h}
		var stAlvo any = st
		if suprimirMarcoExec {
			stAlvo = &storeSemMarcoDespachoR7{Store: st, suprimirPapel: "implementacao"}
		}
		var execRes despacho.ResultadoExecucao
		v, err := e.chamar("despacho", "orq despacho executar", func() (any, error) {
			if w, ok := stAlvo.(*storeSemMarcoDespachoR7); ok {
				return despacho.ExecutarDespacho(ctx, w, &coord, ad, despacho.OpcoesExecutar{
					US: u, OndaID: onda.ID, OndaNome: "eficiencia-148", Rodada: 1, Papel: "implementacao", Tentativa: 2,
					Contrato:    contratoMedicao148(u, "implementacao", modExec148, "gemini", "", nil),
					WorkspaceID: "wA", AgenteNome: "tg-148_executor", PaneRotulo: "TG-148_Executor",
					PromptTexto: "Execute R1 t2", TitularExecucao: "pid-cand-t2",
				})
			}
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
		adTr := despacho.Adaptadores{
			Herdr: h,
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
			PromptSucessorTexto: "Revise R1", ModeloObservadoSucessor: modRev148, TitularExecucao: "pid-cand-t2",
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

	for _, avulso := range []bool{false, true} {
		fcT2 := executarCandT2(false, avulso)
		lT2 := extrairLadoObservado(t, ctx, fcT2.st, &fcT2.coord, fcT2.onda.ID, u, fcT2.ensaio)
		r := compararMedicao148(esp, ladoBNormal, lT2)
		if lT2.DespachosObservados != 2 || lT2.DespachosPorPapel["implementacao"] != 1 || lT2.DespachosPorPapel["revisao"] != 1 || lT2.EnviosNaoCasados != 0 || r.Status != "ok" || r.CoberturaRevisaoPct != 100 {
			t.Fatalf("cand t2 (avulso=%v): esperava 2 despachos casados e ok, veio lado=%+v comp=%+v", avulso, lT2, r)
		}
	}

	// 2. Candidato t2 SEM marco de t2, mas COM marco avulso t1: o marco avulso t1 NÃO substitui t2!
	fcSemMarcoT2 := executarCandT2(true, true)
	lSemMarcoT2 := extrairLadoObservado(t, ctx, fcSemMarcoT2.st, &fcSemMarcoT2.coord, fcSemMarcoT2.onda.ID, u, fcSemMarcoT2.ensaio)
	if lSemMarcoT2.DespachosPorPapel["implementacao"] != 0 || lSemMarcoT2.EnviosNaoCasados != 1 {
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
		if _, err := e.chamar("despacho", "prompt executor t2", func() (any, error) {
			return h.EnviarPrompt(ctx, "tg-148_executor", "prompt t2", estExec.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		if chaveMarcoExec != "" {
			em := time.Now().UTC().Format(time.RFC3339Nano)
			ref2 := fmt.Sprintf("reserva:%d", res2.ID)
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
		if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: res2.ID, Dono: coord.Nome, Geracao: res2.Geracao}); err != nil {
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
		if _, err := e.chamar("revisao", "prompt revisor", func() (any, error) {
			return h.EnviarPrompt(ctx, "tg-148_revisor", "prompt rev", estRev.Sessao, 60000)
		}); err != nil {
			t.Fatal(err)
		}
		emRev := time.Now().UTC().Format(time.RFC3339Nano)
		refRev := fmt.Sprintf("reserva:%d", resRev.ID)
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
	// Duplicação de marco com mesma chave e com chave distinta para a mesma operação t2 não infla contagem.
	rod1Dup, papDup := 1, "implementacao"
	emDup := time.Now().UTC().Format(time.RFC3339Nano)
	if v, err := fbT2OK.st.RegistrarTelemetria(ctx, &fbT2OK.coord, u, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "base-despacho-implementacao:t2", OrigemEm: &emDup, Rodada: &rod1Dup, Papel: &papDup,
	}); err != nil || v.Criado {
		t.Fatalf("duplicação mesma chave deveria ser idempotente (Criado=false): %+v err=%v", v, err)
	}
	if _, err := fbT2OK.st.RegistrarTelemetria(ctx, &fbT2OK.coord, u, central.NovoEventoTelemetria{
		Tipo: "despacho", Chave: "duplicata-outra-chave:t2", OrigemEm: &emDup, Rodada: &rod1Dup, Papel: &papDup,
	}); err != nil {
		t.Fatal(err)
	}
	if lDup := extrairLadoObservado(t, ctx, fbT2OK.st, &fbT2OK.coord, fbT2OK.onda.ID, u, fbT2OK.ensaio); lDup.DespachosObservados != 2 || lDup.DespachosPorPapel["implementacao"] != 1 {
		t.Fatalf("duplicação de marco inflou contagem: %+v", lDup)
	}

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
		if lBad.DespachosPorPapel["implementacao"] != 0 || lBad.EnviosNaoCasados != 1 {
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
