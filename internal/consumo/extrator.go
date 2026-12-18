package consumo

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// JanelaManifesto define uma janela semiaberta [De, Ate) para atribuir metadados a uma sessão mista
// sem contaminar fases ou US distintas com flags globais.
type JanelaManifesto struct {
	De            string `json:"de"`           // RFC 3339 inclusivo
	Ate           string `json:"ate"`          // RFC 3339 exclusivo
	US            string `json:"us,omitempty"` // ex.: "orq/146"
	Ciclo         *int   `json:"ciclo,omitempty"`
	Rodada        *int   `json:"rodada,omitempty"`
	Fase          string `json:"fase,omitempty"`
	Papel         string `json:"papel,omitempty"`
	Modelo        string `json:"modelo,omitempty"`
	Esforco       string `json:"esforco,omitempty"`
	Familia       string `json:"familia,omitempty"`
	Compartilhada bool   `json:"compartilhada,omitempty"`

	deT  time.Time
	ateT time.Time
	ref  *refs.US
}

// Manifesto organiza janelas locais semiabertas [de, ate) e metadados padrão de uma sessão.
type Manifesto struct {
	SessaoID string            `json:"sessao_id,omitempty"`
	Harness  string            `json:"harness,omitempty"`
	Janelas  []JanelaManifesto `json:"janelas"`
}

// OpcoesExtracao configura a extração local sanitizada de uma sessão.
type OpcoesExtracao struct {
	Harness      string // "canonico", "claude" ou "auto"
	SessaoID     string // fallback caso o arquivo não traga session_id
	FasePadrao   string // opcional, padrão "nao_classificada"
	PapelPadrao  string // opcional, padrão "coordenador"
	ModeloPadrao string // opcional
	EsforcoPad   string // opcional
	USPadrao     *refs.US
	CicloPadrao  *int
	Manifesto    *Manifesto
	ScriptLog    io.Reader // opcional: JSONL de chamadas internas de scripts
}

// CarregarManifesto lê e valida um manifesto JSON de janelas semiabertas [de, ate).
func CarregarManifesto(caminho string) (*Manifesto, error) {
	dados, err := os.ReadFile(caminho)
	if err != nil {
		return nil, &output.Error{Code: "uso", Cause: "não foi possível ler o arquivo de manifesto", Recovery: "verifique o caminho informado em --manifesto", Exit: output.ExitUsage}
	}
	var m Manifesto
	dec := json.NewDecoder(strings.NewReader(string(dados)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, &output.Error{Code: "uso", Cause: "manifesto inválido ou com campo desconhecido", Recovery: "use apenas campos documentados no schema do manifesto", Exit: output.ExitUsage}
	}
	for i := range m.Janelas {
		j := &m.Janelas[i]
		t1, err1 := time.Parse(time.RFC3339Nano, strings.TrimSpace(j.De))
		t2, err2 := time.Parse(time.RFC3339Nano, strings.TrimSpace(j.Ate))
		if err1 != nil || err2 != nil || !t2.After(t1) {
			return nil, &output.Error{Code: "uso", Cause: fmt.Sprintf("janela #%d do manifesto exige [de, ate) em RFC 3339 com de < ate", i+1), Recovery: "corrija os limites da janela semiaberta", Exit: output.ExitUsage}
		}
		j.deT = t1.UTC()
		j.ateT = t2.UTC()
		if j.US != "" {
			u, err := refs.ParseUS(j.US)
			if err != nil {
				return nil, &output.Error{Code: "uso", Cause: fmt.Sprintf("US inválida na janela #%d do manifesto", i+1), Recovery: "use o formato projeto/ref", Exit: output.ExitUsage}
			}
			j.ref = &u
		}
	}
	return &m, nil
}

func (m *Manifesto) resolver(ts *string) *JanelaManifesto {
	if m == nil || ts == nil || *ts == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, *ts)
	if err != nil {
		return nil
	}
	tu := t.UTC()
	for i := range m.Janelas {
		j := &m.Janelas[i]
		if !tu.Before(j.deT) && tu.Before(j.ateT) {
			return j
		}
	}
	return nil
}

// ExtrairDeReader lê um transcript de sessão em streaming e produz um LoteConsumo estritamente sanitizado.
// Nunca ecoa conteúdo bruto em erros nem persiste prompts, comandos, caminhos ou saídas.
func ExtrairDeReader(r io.Reader, opts OpcoesExtracao) (central.LoteConsumo, error) {
	papelPadraoExplicito := opts.PapelPadrao != ""
	if opts.FasePadrao == "" {
		opts.FasePadrao = "nao_classificada"
	}
	if opts.PapelPadrao == "" {
		opts.PapelPadrao = "coordenador"
	}
	harness := strings.ToLower(strings.TrimSpace(opts.Harness))
	if harness == "" {
		harness = "auto"
	}
	if harness != "auto" && harness != "canonico" && harness != "claude" {
		return central.LoteConsumo{}, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    fmt.Sprintf("formato de harness %q não suportado pelo extrator", harness),
			Recovery: "use --harness canonico, claude ou auto",
			Exit:     output.ExitUsage,
		}
	}

	linhas, err := lerLinhasJSONL(r)
	if err != nil {
		return central.LoteConsumo{}, err
	}
	if len(linhas) == 0 {
		return central.LoteConsumo{}, &output.Error{
			Code:     "uso",
			Cause:    "arquivo de sessão vazio",
			Recovery: "forneça um arquivo JSONL com eventos válidos",
			Exit:     output.ExitUsage,
		}
	}

	if harness == "auto" {
		harness, err = detectarFormato(linhas)
		if err != nil {
			return central.LoteConsumo{}, err
		}
	}

	var lote central.LoteConsumo
	switch harness {
	case "canonico":
		lote, err = extrairCanonico(linhas, opts, papelPadraoExplicito)
	case "claude":
		lote, err = extrairClaude(linhas, opts, papelPadraoExplicito)
	default:
		return central.LoteConsumo{}, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    "formato de sessão não reconhecido",
			Recovery: "use formato canonico documentado ou claude",
			Exit:     output.ExitUsage,
		}
	}
	if err != nil {
		return central.LoteConsumo{}, err
	}

	if opts.ScriptLog != nil {
		if err := anexarScriptLog(&lote, opts.ScriptLog, opts); err != nil {
			return central.LoteConsumo{}, err
		}
	}
	return lote, nil
}

func lerLinhasJSONL(r io.Reader) ([][]byte, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var linhas [][]byte
	numLinha := 0
	for sc.Scan() {
		numLinha++
		b := strings.TrimSpace(sc.Text())
		if b == "" {
			continue
		}
		if !json.Valid([]byte(b)) {
			return nil, &output.Error{
				Code:     "formato_desconhecido",
				Cause:    fmt.Sprintf("linha %d não é JSON válido", numLinha),
				Recovery: "forneça um arquivo JSONL válido no formato canonico ou claude",
				Exit:     output.ExitUsage,
			}
		}
		cp := make([]byte, len(b))
		copy(cp, b)
		linhas = append(linhas, cp)
	}
	if err := sc.Err(); err != nil {
		return nil, &output.Error{Code: "uso", Cause: "falha ao ler arquivo de sessão", Recovery: "verifique se o arquivo é legível", Exit: output.ExitUsage}
	}
	return linhas, nil
}

func detectarFormato(linhas [][]byte) (string, error) {
	viuClaudeInvalido := false
	for li, b := range linhas {
		var probe map[string]any
		if err := json.Unmarshal(b, &probe); err != nil {
			continue
		}
		if ev, ok := probe["evento"].(string); ok && ev != "" {
			return "canonico", nil
		}
		if t, ok := probe["type"].(string); ok {
			if t == "assistant" || t == "user" || t == "system" || t == "summary" {
				_, _, valida, err := validarLinhaClaude(b, li+1)
				if err != nil {
					viuClaudeInvalido = true
					continue
				}
				if valida {
					return "claude", nil
				}
			}
		}
	}
	if viuClaudeInvalido {
		return "", &output.Error{
			Code:     "formato_desconhecido",
			Cause:    "estrutura de mensagem claude inválida ou sem conteúdo/usage reconhecível",
			Recovery: "forneça uma sessão Claude Code válida ou use o formato canonico documentado",
			Exit:     output.ExitUsage,
		}
	}
	return "", &output.Error{
		Code:     "formato_desconhecido",
		Cause:    "formato de sessão desconhecido ou não comprovado",
		Recovery: "converta para o formato canonico documentado ou informe --harness claude para sessões Claude Code",
		Exit:     output.ExitUsage,
	}
}

// normalizarInstanteUTC normaliza RFC3339/RFC3339Nano para string UTC de formato fixo (P6/B3),
// garantindo que 14:00:01Z e 11:00:01-03:00 sejam reconhecidos como o mesmo instante.
func normalizarInstanteUTC(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

// metaResultado representa os metadados observáveis de um resultado final ou fragmento para redução idempotente (P6/B3).
type metaResultado struct {
	chars     *int64
	fimEm     *string // já normalizado em UTC
	duracaoMS *int64
	exitCode  *int
	isError   *bool
	timeout   bool
	cancelada bool
	truncado  bool
}

func reduzirMetaResultado(atual, novo *metaResultado) (mudou bool, charsAdicionados int64, err error) {
	if atual.chars != nil && novo.chars != nil && *atual.chars != *novo.chars {
		return false, 0, &output.Error{
			Code:     central.CodigoConflitoConsumo,
			Cause:    "conflito ao reimportar resultado: chars_resposta diverge do já registrado na mesma identidade",
			Recovery: "verifique resultados ou fragmentos duplicados no arquivo de sessão",
			Exit:     output.ExitConflict,
		}
	}
	if atual.fimEm != nil && novo.fimEm != nil && *atual.fimEm != *novo.fimEm {
		return false, 0, &output.Error{
			Code:     central.CodigoConflitoConsumo,
			Cause:    "conflito ao reimportar resultado: fim_em diverge do já registrado na mesma identidade",
			Recovery: "verifique resultados ou fragmentos duplicados no arquivo de sessão",
			Exit:     output.ExitConflict,
		}
	}
	if atual.duracaoMS != nil && novo.duracaoMS != nil && *atual.duracaoMS != *novo.duracaoMS {
		return false, 0, &output.Error{
			Code:     central.CodigoConflitoConsumo,
			Cause:    "conflito ao reimportar resultado: duracao_ms diverge do já registrado na mesma identidade",
			Recovery: "verifique resultados ou fragmentos duplicados no arquivo de sessão",
			Exit:     output.ExitConflict,
		}
	}
	if atual.exitCode != nil && novo.exitCode != nil && *atual.exitCode != *novo.exitCode {
		return false, 0, &output.Error{
			Code:     central.CodigoConflitoConsumo,
			Cause:    "conflito ao reimportar resultado: exit_code diverge do já registrado na mesma identidade",
			Recovery: "verifique resultados ou fragmentos duplicados no arquivo de sessão",
			Exit:     output.ExitConflict,
		}
	}
	if atual.isError != nil && novo.isError != nil && *atual.isError != *novo.isError {
		return false, 0, &output.Error{
			Code:     central.CodigoConflitoConsumo,
			Cause:    "conflito ao reimportar resultado: is_error diverge do já registrado na mesma identidade",
			Recovery: "verifique resultados ou fragmentos duplicados no arquivo de sessão",
			Exit:     output.ExitConflict,
		}
	}
	if atual.chars == nil && novo.chars != nil {
		c := *novo.chars
		atual.chars = &c
		charsAdicionados = c
		mudou = true
	}
	if atual.fimEm == nil && novo.fimEm != nil {
		s := *novo.fimEm
		atual.fimEm = &s
		mudou = true
	}
	if atual.duracaoMS == nil && novo.duracaoMS != nil {
		d := *novo.duracaoMS
		atual.duracaoMS = &d
		mudou = true
	}
	if atual.exitCode == nil && novo.exitCode != nil {
		e := *novo.exitCode
		atual.exitCode = &e
		mudou = true
	}
	if atual.isError == nil && novo.isError != nil {
		b := *novo.isError
		atual.isError = &b
		mudou = true
	}
	if !atual.timeout && novo.timeout {
		atual.timeout = true
		mudou = true
	}
	if !atual.cancelada && novo.cancelada {
		atual.cancelada = true
		mudou = true
	}
	if !atual.truncado && novo.truncado {
		atual.truncado = true
		mudou = true
	}
	return mudou, charsAdicionados, nil
}

// --- Extrator formato canônico ---

type linhaCanonica struct {
	Evento        string  `json:"evento"` // "tool_call", "tool_result", "turn_usage", "script_call"
	SessaoID      string  `json:"sessao_id,omitempty"`
	Harness       string  `json:"harness,omitempty"`
	CallID        string  `json:"call_id,omitempty"`
	PaiCallID     string  `json:"pai_call_id,omitempty"`
	TurnID        string  `json:"turn_id,omitempty"`
	FragmentoID   string  `json:"fragmento_id,omitempty"`
	Timestamp     string  `json:"timestamp,omitempty"`
	InicioEm      string  `json:"inicio_em,omitempty"`
	FimEm         string  `json:"fim_em,omitempty"`
	DuracaoMS     *int64  `json:"duracao_ms,omitempty"`
	Ferramenta    string  `json:"ferramenta,omitempty"`
	Subferramenta string  `json:"subferramenta,omitempty"`
	Comando       string  `json:"comando,omitempty"` // analisado só em memória, nunca persistido
	Alvo          string  `json:"alvo,omitempty"`    // usado só para hash em memória, nunca persistido
	Saida         *string `json:"saida,omitempty"`   // B3: ponteiro distingue ausência (nil) de vazio explícito ("")
	CharsSaida    *int64  `json:"chars_saida,omitempty"`
	ExitCode      *int    `json:"exit_code,omitempty"`
	IsError       bool    `json:"is_error,omitempty"`
	Timeout       bool    `json:"timeout,omitempty"`
	Cancelada     bool    `json:"cancelada,omitempty"`
	Truncado      bool    `json:"truncado,omitempty"`
	Fase          string  `json:"fase,omitempty"`
	Papel         string  `json:"papel,omitempty"`
	Modelo        string  `json:"modelo,omitempty"`
	Esforco       string  `json:"esforco,omitempty"`
	US            string  `json:"us,omitempty"`
	Ciclo         *int    `json:"ciclo,omitempty"`
	Rodada        *int    `json:"rodada,omitempty"`
	// Campos de turno / tokens
	ModoTokens         string `json:"modo_tokens,omitempty"` // "delta" (padrão) ou "acumulado"
	CacheIncluido      *bool  `json:"cache_incluido,omitempty"`
	Compartilhado      bool   `json:"compartilhado,omitempty"`
	TemUsage           *bool  `json:"tem_usage,omitempty"`
	TokensEntrada      *int64 `json:"tokens_entrada,omitempty"`
	TokensSaida        *int64 `json:"tokens_saida,omitempty"`
	TokensCacheLeitura *int64 `json:"tokens_cache_leitura,omitempty"`
	TokensCacheEscrita *int64 `json:"tokens_cache_escrita,omitempty"`
}

func extrairCanonico(linhas [][]byte, opts OpcoesExtracao, papelPadraoExplicito bool) (central.LoteConsumo, error) {
	lote := central.LoteConsumo{Harness: "canonico"}
	det := NovoDetectorRepeticao()

	type estadoCall struct {
		idx           int
		ferramenta    string
		subferramenta string
		ehExecTeste   bool
		ehSomenteLeit bool
		alvoRaw       string
		frags         map[string]*metaResultado
		finalMeta     *metaResultado
		charsAcum     int64
		temChars      bool
		saidaAmostra  strings.Builder
	}
	porCall := map[string]*estadoCall{}
	isoladosPorCall := map[string]*estadoCall{}

	// B8: inventário de turnos por (sessao_hash, turn_id) independente da ordem das linhas no arquivo.
	type infoTurnoCalls struct {
		sessaoHash     string
		turnID         string
		harness        string
		fase           string
		papel          string
		papelImplicito bool
		modelo         *string
		esforco        *string
		familia        *string
		projeto        *string
		ref            *int
		ciclo          *int
		ocorridoEm     *string
		nCalls         int
		ferramentas    map[string]bool
		subferramenta  *string
		usDistintas    map[string]bool
	}
	callsPorTurno := map[string]*infoTurnoCalls{}
	ordemTurnosCalls := []string{}

	type acumSessao struct {
		in, out, cl, ce int64
		iniciado        bool
	}
	acumPorSessao := map[string]*acumSessao{}
	turnosIdx := map[string]int{}       // chave: sessaoHash + ":" + chaveTurno
	turnosPorTurnID := map[string]int{} // chave: sessaoHash + ":" + turnID

	sessaoFallback := opts.SessaoID
	if sessaoFallback == "" && opts.Manifesto != nil && opts.Manifesto.SessaoID != "" {
		sessaoFallback = opts.Manifesto.SessaoID
	}
	if sessaoFallback == "" {
		sessaoFallback = "sessao-canonica"
	}

	resolverMeta := func(ts *string, faseEv, papelEv, modeloEv, esforcoEv, usEv string, cicloEv, rodadaEv *int) (fase, papel string, modelo, esforco, familia, proj *string, ref, ciclo, rodada *int, comp bool) {
		j := opts.Manifesto.resolver(ts)
		fase = opts.FasePadrao
		papel = opts.PapelPadrao
		modStr := opts.ModeloPadrao
		esfStr := opts.EsforcoPad
		var uRef *refs.US = opts.USPadrao
		ciclo = opts.CicloPadrao

		if j != nil {
			if j.Fase != "" {
				fase = j.Fase
			}
			if j.Papel != "" {
				papel = j.Papel
			}
			if j.Modelo != "" {
				modStr = j.Modelo
			}
			if j.Esforco != "" {
				esfStr = j.Esforco
			}
			if j.ref != nil {
				uRef = j.ref
			}
			if j.Ciclo != nil {
				ciclo = j.Ciclo
			}
			if j.Rodada != nil {
				rodada = j.Rodada
			}
			comp = j.Compartilhada
		}
		if faseEv != "" {
			fase = faseEv
		}
		if papelEv != "" {
			papel = papelEv
		}
		if modeloEv != "" {
			modStr = modeloEv
		}
		if esforcoEv != "" {
			esfStr = esforcoEv
		}
		if usEv != "" {
			if parsed, err := refs.ParseUS(usEv); err == nil {
				uRef = &parsed
			}
		}
		if cicloEv != nil {
			ciclo = cicloEv
		}
		if rodadaEv != nil {
			rodada = rodadaEv
		}

		if modStr != "" {
			m, f := normalizarModeloEFamiliaSeguros(modStr)
			modelo = &m
			familia = &f
		}
		if esfStr != "" {
			esf := normalizarEsforcoSeguro(esfStr)
			esforco = &esf
		}
		if uRef != nil {
			p := uRef.Projeto
			r := uRef.Ref
			proj = &p
			ref = &r
		}
		return
	}

	seq := 0
	for li, b := range linhas {
		var lc linhaCanonica
		if err := json.Unmarshal(b, &lc); err != nil {
			return central.LoteConsumo{}, &output.Error{Code: "formato_desconhecido", Cause: fmt.Sprintf("linha %d inválida no formato canônico", li+1), Recovery: "verifique o schema canônico", Exit: output.ExitUsage}
		}
		if lc.Evento == "" {
			return central.LoteConsumo{}, &output.Error{Code: "formato_desconhecido", Cause: fmt.Sprintf("linha %d sem campo \"evento\"", li+1), Recovery: "use tool_call, tool_result, turn_usage ou script_call", Exit: output.ExitUsage}
		}
		seq++
		sessID := lc.SessaoID
		if sessID == "" {
			sessID = sessaoFallback
		}
		hEv := lc.Harness
		if hEv == "" {
			hEv = "canonico"
		}
		sessHash := HashTextoOpaco(hEv, sessID)

		switch lc.Evento {
		case "tool_call":
			ferr := normalizarFerramenta(lc.Ferramenta)
			var analise AnaliseShell
			var subf *string
			comandosEsc := 1
			agrupada := false
			curtoCirc := false
			esperaExp := false
			ajuda := false
			ehLeit := ferr == "read" || ferr == "grep" || ferr == "glob"
			alvoRaw := lc.Alvo

			if ferr == "shell" && lc.Comando != "" {
				analise = AnalisarComandoShell(lc.Comando)
				if analise.ComandosEscritos > 0 {
					comandosEsc = analise.ComandosEscritos
				}
				agrupada = analise.Agrupada
				curtoCirc = analise.CurtoCircuito
				esperaExp = analise.EsperaExplicita
				ajuda = analise.ConsultaAjuda
				s := analise.Subferramenta
				subf = &s
				ehLeit = analise.EhSomenteLeitura
				if analise.AlvoNormalizado != "" {
					alvoRaw = analise.AlvoNormalizado
				}
			} else if lc.Subferramenta != "" {
				s := normalizarSubferramentaSegura(lc.Subferramenta)
				subf = &s
				if s == "sleep" {
					esperaExp = true
				}
			}

			if !ehLeit && !esperaExp {
				det.RegistrarMutacao()
			}

			ambigua := lc.CallID == ""
			chaveEv := ""
			if lc.CallID != "" {
				chaveEv = HashTextoOpaco("coordenador", lc.CallID)
			} else {
				chaveEv = HashTextoOpaco("coordenador", "sem_id", fmt.Sprintf("%d", seq), ferr, lc.InicioEm, lc.Timestamp)
			}

			var iniPtr *string
			if lc.InicioEm != "" {
				s := lc.InicioEm
				iniPtr = &s
			} else if lc.Timestamp != "" {
				s := lc.Timestamp
				iniPtr = &s
			}
			var fimPtr *string
			if lc.FimEm != "" {
				s := lc.FimEm
				fimPtr = &s
			}
			fase, papel, modelo, esforco, familia, proj, ref, ciclo, rodada, _ := resolverMeta(iniPtr, lc.Fase, lc.Papel, lc.Modelo, lc.Esforco, lc.US, lc.Ciclo, lc.Rodada)

			jManCall := opts.Manifesto.resolver(iniPtr)
			papelExplicitoCall := lc.Papel != "" || (jManCall != nil && jManCall.Papel != "") || papelPadraoExplicito

			// P1/B8 + P3/B4: helper para inventariar vínculo (chamada -> turno) preservando papelImplicito e menor horário inferido.
			registrarVinculoTurno := func(turnID string, f string, sf *string, pr *string, rf *int, ci *int, fs, pp string, ppImp bool, mod, esf, fam, oc *string) {
				if turnID == "" {
					return
				}
				tk := sessHash + ":" + turnID
				it := callsPorTurno[tk]
				if it == nil {
					it = &infoTurnoCalls{
						sessaoHash:     sessHash,
						turnID:         turnID,
						harness:        hEv,
						fase:           fs,
						papel:          pp,
						papelImplicito: ppImp,
						modelo:         mod,
						esforco:        esf,
						familia:        fam,
						projeto:        pr,
						ref:            rf,
						ciclo:          ci,
						ocorridoEm:     oc,
						ferramentas:    map[string]bool{},
						subferramenta:  sf,
						usDistintas:    map[string]bool{},
					}
					callsPorTurno[tk] = it
					ordemTurnosCalls = append(ordemTurnosCalls, tk)
				} else {
					if it.papelImplicito && !ppImp {
						it.papel = pp
						it.papelImplicito = false
					}
					if oc != nil && (it.ocorridoEm == nil || *oc < *it.ocorridoEm) {
						s := *oc
						it.ocorridoEm = &s
					}
				}
				it.nCalls++
				it.ferramentas[f] = true
				if pr != nil && rf != nil {
					it.usDistintas[fmt.Sprintf("%s/%d", *pr, *rf)] = true
				}
			}

			// P1/B8: ao receber chamada repetida com mesmo call_id no mesmo arquivo, reconcilia vínculo
			// de turno e papel antes de deduplicar, recusando vínculos ou papéis explícitos incompatíveis.
			callKey := sessHash + ":" + lc.CallID
			if lc.CallID != "" {
				if stDup, dup := porCall[callKey]; dup {
					evDup := &lote.Eventos[stDup.idx]
					if ferr != evDup.Ferramenta {
						return central.LoteConsumo{}, &output.Error{
							Code:     central.CodigoConflitoConsumo,
							Cause:    "conflito ao reimportar chamada: ferramenta diverge na mesma identidade",
							Recovery: "verifique chamadas duplicadas com ferramentas distintas no arquivo",
							Exit:     output.ExitConflict,
						}
					}
					if papelExplicitoCall {
						if evDup.PapelImplicito {
							evDup.Papel = papel
							evDup.PapelImplicito = false
							if lc.TurnID != "" {
								if it := callsPorTurno[sessHash+":"+lc.TurnID]; it != nil && it.papelImplicito {
									it.papel = papel
									it.papelImplicito = false
								}
							}
						} else if evDup.Papel != papel {
							return central.LoteConsumo{}, &output.Error{
								Code:     central.CodigoConflitoConsumo,
								Cause:    "conflito ao reimportar chamada: papel diverge na mesma identidade",
								Recovery: "verifique chamadas duplicadas com papéis distintos no arquivo",
								Exit:     output.ExitConflict,
							}
						}
					}
					if lc.TurnID != "" {
						novoCT := HashTextoOpaco("turno", lc.TurnID)
						if evDup.ChaveTurno == nil {
							evDup.ChaveTurno = &novoCT
							registrarVinculoTurno(lc.TurnID, evDup.Ferramenta, evDup.Subferramenta, evDup.Projeto, evDup.Ref, evDup.Ciclo, evDup.Fase, evDup.Papel, evDup.PapelImplicito, evDup.Modelo, evDup.Esforco, evDup.Familia, evDup.InicioEm)
						} else if *evDup.ChaveTurno != novoCT {
							return central.LoteConsumo{}, &output.Error{
								Code:     central.CodigoConflitoConsumo,
								Cause:    "conflito ao reimportar chamada: turn_id diverge na mesma identidade",
								Recovery: "uma mesma chamada não pode ser vinculada a dois turnos distintos",
								Exit:     output.ExitConflict,
							}
						}
					}
					continue
				}
			}

			var chaveTurnoPtr *string
			if lc.TurnID != "" {
				ct := HashTextoOpaco("turno", lc.TurnID)
				chaveTurnoPtr = &ct
				registrarVinculoTurno(lc.TurnID, ferr, subf, proj, ref, ciclo, fase, papel, !papelExplicitoCall, modelo, esforco, familia, iniPtr)
			}
			ev := central.EventoConsumoFerramenta{
				Projeto:           proj,
				Ref:               ref,
				Ciclo:             ciclo,
				Rodada:            rodada,
				SessaoHash:        sessHash,
				ChaveEvento:       chaveEv,
				ChaveTurno:        chaveTurnoPtr,
				Harness:           hEv,
				Origem:            "coordenador",
				Fase:              fase,
				Papel:             papel,
				PapelImplicito:    !papelExplicitoCall,
				Modelo:            modelo,
				Esforco:           esforco,
				Familia:           familia,
				Ferramenta:        ferr,
				Subferramenta:     subf,
				InicioEm:          iniPtr,
				FimEm:             fimPtr,
				DuracaoMS:         lc.DuracaoMS,
				Resultado:         "desconhecido",
				ComandosEscritos:  comandosEsc,
				Agrupada:          agrupada,
				CurtoCircuito:     curtoCirc,
				EsperaExplicita:   esperaExp,
				EhExecucaoTeste:   analise.EhExecucaoTeste,
				ConsultaAjuda:     ajuda,
				IdentidadeAmbigua: ambigua,
			}
			idx := len(lote.Eventos)
			lote.Eventos = append(lote.Eventos, ev)
			if lc.CallID != "" {
				porCall[callKey] = &estadoCall{
					idx:           idx,
					ferramenta:    ferr,
					subferramenta: strOrEmpty(subf),
					ehExecTeste:   analise.EhExecucaoTeste,
					ehSomenteLeit: ehLeit,
					alvoRaw:       alvoRaw,
					frags:         map[string]*metaResultado{},
				}
			}

		case "tool_result":
			var novoChars *int64
			if lc.CharsSaida != nil {
				c := *lc.CharsSaida
				novoChars = &c
			} else if lc.Saida != nil {
				c := int64(utf8.RuneCountInString(*lc.Saida))
				novoChars = &c
			}
			var novoFim *string
			if lc.FimEm != "" {
				s := normalizarInstanteUTC(lc.FimEm)
				novoFim = &s
			} else if lc.Timestamp != "" {
				s := normalizarInstanteUTC(lc.Timestamp)
				novoFim = &s
			}
			var novoExit *int
			if lc.ExitCode != nil {
				v := *lc.ExitCode
				novoExit = &v
			}
			var novoDur *int64
			if lc.DuracaoMS != nil {
				v := *lc.DuracaoMS
				novoDur = &v
			}
			var novoIsErr *bool
			if lc.IsError || lc.ExitCode != nil {
				b := lc.IsError
				novoIsErr = &b
			}
			novoMeta := &metaResultado{
				chars:     novoChars,
				fimEm:     novoFim,
				duracaoMS: novoDur,
				exitCode:  novoExit,
				isError:   novoIsErr,
				timeout:   lc.Timeout,
				cancelada: lc.Cancelada,
				truncado:  lc.Truncado,
			}

			callKey := sessHash + ":" + lc.CallID
			st, ok := porCall[callKey]
			if !ok && lc.CallID != "" {
				st, ok = isoladosPorCall[callKey]
			}
			if !ok {
				// P3/B4: resultado isolado (sem tool_call no mesmo arquivo) — preserva origem do papel e sinais fechados!
				chaveEv := HashTextoOpaco("coordenador", lc.CallID)
				if lc.CallID == "" {
					chaveEv = HashTextoOpaco("coordenador", "result_sem_id", fmt.Sprintf("%d", seq), lc.Timestamp)
				}
				fase, papel, modelo, esforco, familia, proj, ref, ciclo, rodada, _ := resolverMeta(novoFim, lc.Fase, lc.Papel, lc.Modelo, lc.Esforco, lc.US, lc.Ciclo, lc.Rodada)
				ferrRes := "outro"
				if lc.Ferramenta != "" {
					ferrRes = normalizarFerramenta(lc.Ferramenta)
				}
				saidaStr := strOrEmpty(lc.Saida)
				sinal := ExtrairSinalErroUso(saidaStr)
				sinalPtr := &sinal
				erroUso := ClassificarErroUso(ferrRes, normalizarSubferramentaSegura(lc.Subferramenta), false, novoExit, lc.IsError, saidaStr)
				jMan := opts.Manifesto.resolver(novoFim)
				papelExplicito := lc.Papel != "" || (jMan != nil && jMan.Papel != "") || papelPadraoExplicito
				var fragsIso []central.FragmentoConsumoFerramenta
				var finalCharsIso *int64
				if lc.FragmentoID != "" {
					fragsIso = []central.FragmentoConsumoFerramenta{{
						ChaveFragmento: HashTextoOpaco("fragmento", lc.FragmentoID),
						CharsResposta:  novoChars,
						FimEm:          novoFim,
						DuracaoMS:      novoDur,
						CodigoSaida:    novoExit,
						IsError:        novoIsErr,
						Timeout:        lc.Timeout,
						Cancelada:      lc.Cancelada,
						Truncado:       lc.Truncado,
					}}
				} else {
					finalCharsIso = novoChars
				}
				ev := central.EventoConsumoFerramenta{
					Projeto:             proj,
					Ref:                 ref,
					Ciclo:               ciclo,
					Rodada:              rodada,
					SessaoHash:          sessHash,
					ChaveEvento:         chaveEv,
					Harness:             hEv,
					Origem:              "coordenador",
					Fase:                fase,
					Papel:               papel,
					PapelImplicito:      !papelExplicito,
					Modelo:              modelo,
					Esforco:             esforco,
					Familia:             familia,
					Ferramenta:          ferrRes,
					FimEm:               novoFim,
					DuracaoMS:           novoDur,
					Resultado:           classificarResultado(novoExit, lc.IsError, lc.Timeout, lc.Cancelada, erroUso),
					ComandosEscritos:    0,
					CodigoSaida:         novoExit,
					SinalErroUso:        sinalPtr,
					ErroUso:             erroUso,
					Truncamento:         lc.Truncado,
					IdentidadeAmbigua:   lc.CallID == "",
					ResultadoIsolado:    true,
					CharsResposta:       novoChars,
					Fragmentos:          fragsIso,
					ResultadoFinalChars: finalCharsIso,
				}
				idxIso := len(lote.Eventos)
				lote.Eventos = append(lote.Eventos, ev)
				if lc.CallID != "" {
					stIso := &estadoCall{
						idx:           idxIso,
						ferramenta:    ferrRes,
						subferramenta: normalizarSubferramentaSegura(lc.Subferramenta),
						frags:         map[string]*metaResultado{},
					}
					if lc.FragmentoID != "" {
						stIso.frags[lc.FragmentoID] = novoMeta
					} else {
						stIso.finalMeta = novoMeta
					}
					if novoChars != nil {
						stIso.charsAcum = *novoChars
						stIso.temChars = true
					}
					if lc.Saida != nil {
						stIso.saidaAmostra.WriteString(*lc.Saida)
					}
					isoladosPorCall[callKey] = stIso
				}
				continue
			}

			// P3/B4: reconcilia papel explícito da resposta contra o papel da chamada no mesmo arquivo
			// (equivalente ao comportamento entre lotes: ausência cede ao explícito; dois explícitos divergentes conflitam).
			ev := &lote.Eventos[st.idx]
			jManRes := opts.Manifesto.resolver(novoFim)
			papelResExplicito := lc.Papel != "" || (jManRes != nil && jManRes.Papel != "") || papelPadraoExplicito
			if papelResExplicito {
				_, papelRes, _, _, _, _, _, _, _, _ := resolverMeta(novoFim, lc.Fase, lc.Papel, lc.Modelo, lc.Esforco, lc.US, lc.Ciclo, lc.Rodada)
				if ev.PapelImplicito {
					ev.Papel = papelRes
					ev.PapelImplicito = false
				} else if ev.Papel != papelRes {
					return central.LoteConsumo{}, &output.Error{
						Code:     central.CodigoConflitoConsumo,
						Cause:    "conflito ao reimportar resultado: papel diverge da chamada já registrada",
						Recovery: "verifique se o papel da resposta é compatível com o papel da chamada",
						Exit:     output.ExitConflict,
					}
				}
			}

			// P6/B3: redutor comum para fragmentos (com fragmento_id) e resultados finais (sem fragmento_id).
			var metaAtiva *metaResultado
			if lc.FragmentoID != "" {
				if frag, existe := st.frags[lc.FragmentoID]; existe {
					mudou, charsAdic, err := reduzirMetaResultado(frag, novoMeta)
					if err != nil {
						return central.LoteConsumo{}, err
					}
					if !mudou {
						continue
					}
					if charsAdic > 0 || (novoMeta.chars != nil && *novoMeta.chars == 0 && !st.temChars) {
						st.charsAcum += charsAdic
						st.temChars = true
					}
					metaAtiva = frag
				} else {
					st.frags[lc.FragmentoID] = novoMeta
					if novoMeta.chars != nil {
						st.charsAcum += *novoMeta.chars
						st.temChars = true
					}
					metaAtiva = novoMeta
				}
				if lc.Saida != nil && st.saidaAmostra.Len() < 8192 {
					st.saidaAmostra.WriteString(*lc.Saida)
				}
				// P6/B3: atualiza ou adiciona o fragmento opaco em ev.Fragmentos para persistência deduplicada na Store.
				chFrag := HashTextoOpaco("fragmento", lc.FragmentoID)
				frObj := central.FragmentoConsumoFerramenta{
					ChaveFragmento: chFrag,
					CharsResposta:  metaAtiva.chars,
					FimEm:          metaAtiva.fimEm,
					DuracaoMS:      metaAtiva.duracaoMS,
					CodigoSaida:    metaAtiva.exitCode,
					IsError:        metaAtiva.isError,
					Timeout:        metaAtiva.timeout,
					Cancelada:      metaAtiva.cancelada,
					Truncado:       metaAtiva.truncado,
				}
				atualizouFrag := false
				for fi := range ev.Fragmentos {
					if ev.Fragmentos[fi].ChaveFragmento == chFrag {
						ev.Fragmentos[fi] = frObj
						atualizouFrag = true
						break
					}
				}
				if !atualizouFrag {
					ev.Fragmentos = append(ev.Fragmentos, frObj)
				}
			} else {
				if st.finalMeta != nil {
					mudou, _, err := reduzirMetaResultado(st.finalMeta, novoMeta)
					if err != nil {
						return central.LoteConsumo{}, err
					}
					if !mudou {
						continue
					}
				} else {
					st.finalMeta = novoMeta
				}
				metaAtiva = st.finalMeta
				if st.finalMeta.chars != nil {
					// P6/B3: um arquivo pode trazer apenas parte dos fragmentos locais + o total final global;
					// só há conflito local se os fragmentos já excederem o total final informado.
					if len(st.frags) > 0 && st.temChars && *st.finalMeta.chars < st.charsAcum {
						return central.LoteConsumo{}, &output.Error{
							Code:     central.CodigoConflitoConsumo,
							Cause:    "conflito ao reimportar resultado final: soma dos fragmentos excede chars_resposta final",
							Recovery: "verifique a consistência entre fragmentos e entrega final",
							Exit:     output.ExitConflict,
						}
					}
					st.charsAcum = *st.finalMeta.chars
					st.temChars = true
					fc := *st.finalMeta.chars
					ev.ResultadoFinalChars = &fc
				}
				if lc.Saida != nil && st.saidaAmostra.Len() < 8192 {
					st.saidaAmostra.WriteString(*lc.Saida)
				}
			}

			if metaAtiva.fimEm != nil {
				s := *metaAtiva.fimEm
				ev.FimEm = &s
			}
			if metaAtiva.duracaoMS != nil {
				d := *metaAtiva.duracaoMS
				ev.DuracaoMS = &d
			}
			if st.temChars {
				c := st.charsAcum
				ev.CharsResposta = &c
			}
			if metaAtiva.truncado {
				ev.Truncamento = true
			}
			if metaAtiva.exitCode != nil {
				ec := *metaAtiva.exitCode
				ev.CodigoSaida = &ec
			}
			sinal := ExtrairSinalErroUso(st.saidaAmostra.String())
			ev.SinalErroUso = &sinal
			isErr := lc.IsError
			if metaAtiva.isError != nil {
				isErr = *metaAtiva.isError
			}
			erroUso := ClassificarErroUso(st.ferramenta, st.subferramenta, st.ehExecTeste, ev.CodigoSaida, isErr, st.saidaAmostra.String())
			ev.ErroUso = erroUso
			ev.Resultado = classificarResultado(ev.CodigoSaida, isErr, metaAtiva.timeout, metaAtiva.cancelada, erroUso)
			if st.ehSomenteLeit && ev.Resultado == "ok" && st.alvoRaw != "" && st.saidaAmostra.Len() > 0 {
				if det.RegistrarLeitura(st.ferramenta, st.alvoRaw, st.saidaAmostra.String()) {
					ev.LeituraRepetidaSemMudanca = true
				}
			}

		case "script_call":
			var paiPtr *string
			if lc.PaiCallID != "" {
				ph := HashTextoOpaco("coordenador", lc.PaiCallID)
				paiPtr = &ph
			}
			chaveEv := HashTextoOpaco("script_interno", lc.CallID)
			if lc.CallID == "" {
				chaveEv = HashTextoOpaco("script_interno", fmt.Sprintf("%d", seq), lc.Ferramenta, lc.Subferramenta, lc.InicioEm, lc.Timestamp)
			}
			var iniPtr, fimPtr *string
			if lc.InicioEm != "" {
				s := lc.InicioEm
				iniPtr = &s
			} else if lc.Timestamp != "" {
				s := lc.Timestamp
				iniPtr = &s
			}
			if lc.FimEm != "" {
				s := lc.FimEm
				fimPtr = &s
			}
			fase, papel, modelo, esforco, familia, proj, ref, ciclo, rodada, _ := resolverMeta(iniPtr, lc.Fase, lc.Papel, lc.Modelo, lc.Esforco, lc.US, lc.Ciclo, lc.Rodada)
			var subf *string
			if lc.Subferramenta != "" {
				s := normalizarSubferramentaSegura(lc.Subferramenta)
				subf = &s
			}
			var charsPtr *int64
			if lc.CharsSaida != nil {
				c := *lc.CharsSaida
				charsPtr = &c
			} else if lc.Saida != nil {
				c := int64(utf8.RuneCountInString(*lc.Saida))
				charsPtr = &c
			}
			erroUso := ClassificarErroUso(normalizarFerramenta(lc.Ferramenta), strOrEmpty(subf), false, lc.ExitCode, lc.IsError, strOrEmpty(lc.Saida))
			ev := central.EventoConsumoFerramenta{
				Projeto:           proj,
				Ref:               ref,
				Ciclo:             ciclo,
				Rodada:            rodada,
				SessaoHash:        sessHash,
				ChaveEvento:       chaveEv,
				PaiChave:          paiPtr,
				Harness:           "script",
				Origem:            "script_interno",
				Fase:              fase,
				Papel:             papel,
				Modelo:            modelo,
				Esforco:           esforco,
				Familia:           familia,
				Ferramenta:        normalizarFerramenta(lc.Ferramenta),
				Subferramenta:     subf,
				InicioEm:          iniPtr,
				FimEm:             fimPtr,
				DuracaoMS:         lc.DuracaoMS,
				Resultado:         classificarResultado(lc.ExitCode, lc.IsError, lc.Timeout, lc.Cancelada, erroUso),
				ComandosEscritos:  1,
				ErroUso:           erroUso,
				Truncamento:       lc.Truncado,
				IdentidadeAmbigua: lc.CallID == "",
				FilhoOrfao:        paiPtr == nil, // recalculado na passagem final (S2)
				CharsResposta:     charsPtr,
			}
			lote.Eventos = append(lote.Eventos, ev)

		case "turn_usage":
			turnKeyRaw := lc.TurnID
			if turnKeyRaw == "" {
				turnKeyRaw = fmt.Sprintf("turn_%d_%s", seq, lc.Timestamp)
			}
			chaveTurno := HashTextoOpaco("turno", turnKeyRaw)
			tk := sessHash + ":" + chaveTurno
			var tsPtr *string
			if lc.Timestamp != "" {
				s := normalizarInstanteUTC(lc.Timestamp)
				tsPtr = &s
			}
			fase, papel, modelo, esforco, familia, proj, ref, ciclo, _, compMan := resolverMeta(tsPtr, lc.Fase, lc.Papel, lc.Modelo, lc.Esforco, lc.US, lc.Ciclo, nil)
			escopo := "unico"
			if lc.Compartilhado || compMan {
				escopo = "compartilhado"
				proj, ref, ciclo = nil, nil, nil
			}

			temUsage := lc.TokensEntrada != nil || lc.TokensSaida != nil || lc.TokensCacheLeitura != nil || lc.TokensCacheEscrita != nil
			if lc.TemUsage != nil {
				temUsage = *lc.TemUsage && temUsage
			}
			modoExplicito := strings.TrimSpace(lc.ModoTokens) != ""
			modoTok := "delta"
			inP, outP, clP, ceP := lc.TokensEntrada, lc.TokensSaida, lc.TokensCacheLeitura, lc.TokensCacheEscrita
			var acumIn, acumOut, acumCL, acumCE *int64
			if temUsage && strings.ToLower(strings.TrimSpace(lc.ModoTokens)) == "acumulado" {
				modoTok = "acumulado"
				// B9: guarda valores acumulados brutos para continuidade entre arquivos na Store.
				if inP != nil {
					v := *inP
					acumIn = &v
				}
				if outP != nil {
					v := *outP
					acumOut = &v
				}
				if clP != nil {
					v := *clP
					acumCL = &v
				}
				if ceP != nil {
					v := *ceP
					acumCE = &v
				}
			}

			jManTurn := opts.Manifesto.resolver(tsPtr)
			papelTurnExplicito := lc.Papel != "" || (jManTurn != nil && jManTurn.Papel != "") || papelPadraoExplicito
			cacheInc := false
			cacheIncImplicito := true
			if lc.CacheIncluido != nil {
				cacheInc = *lc.CacheIncluido
				cacheIncImplicito = false
			}
			novoTr := central.EventoConsumoTurno{
				Projeto:                proj,
				Ref:                    ref,
				Ciclo:                  ciclo,
				SessaoHash:             sessHash,
				ChaveTurno:             chaveTurno,
				Harness:                hEv,
				Fase:                   fase,
				Papel:                  papel,
				PapelImplicito:         !papelTurnExplicito,
				EscopoTurno:            escopo,
				Modelo:                 modelo,
				Esforco:                esforco,
				Familia:                familia,
				OcorridoEm:             tsPtr,
				OcorridoEmInferido:     tsPtr == nil,
				TemUsage:               temUsage,
				ModoTokens:             modoTok,
				ModoImplicito:          !modoExplicito,
				CacheIncluido:          cacheInc,
				CacheIncluidoImplicito: cacheIncImplicito,
				TokensEntrada:          inP,
				TokensSaida:            outP,
				TokensCacheLeitura:     clP,
				TokensCacheEscrita:     ceP,
				AcumEntrada:            acumIn,
				AcumSaida:              acumOut,
				AcumCacheLeitura:       acumCL,
				AcumCacheEscrita:       acumCE,
			}

			if idxDup, dup := turnosIdx[tk]; dup {
				// P2/B9: usa a mesma regra de conciliação da Store (MesclarTurnoConsumo) na entrada,
				// promovendo modo omitido compatível e rejeitando conflitos de modo ou contadores no mesmo arquivo.
				mesclado, _, err := central.MesclarTurnoConsumo(lote.Turnos[idxDup], novoTr)
				if err != nil {
					return central.LoteConsumo{}, err
				}
				lote.Turnos[idxDup] = mesclado
				continue
			}

			if modoTok == "acumulado" {
				ac := acumPorSessao[sessHash]
				if ac == nil {
					ac = &acumSessao{}
					acumPorSessao[sessHash] = ac
				}
				deltaOpt := func(cur *int64, prev *int64) *int64 {
					if cur == nil {
						return nil
					}
					v := *cur
					var d int64
					if !ac.iniciado || v < *prev {
						d = v
					} else {
						d = v - *prev
					}
					*prev = v
					return &d
				}
				novoTr.TokensEntrada = deltaOpt(inP, &ac.in)
				novoTr.TokensSaida = deltaOpt(outP, &ac.out)
				novoTr.TokensCacheLeitura = deltaOpt(clP, &ac.cl)
				novoTr.TokensCacheEscrita = deltaOpt(ceP, &ac.ce)
				ac.iniciado = true
			}

			idxT := len(lote.Turnos)
			turnosIdx[tk] = idxT
			if lc.TurnID != "" {
				turnosPorTurnID[sessHash+":"+lc.TurnID] = idxT
			}
			lote.Turnos = append(lote.Turnos, novoTr)

		default:
			return central.LoteConsumo{}, &output.Error{
				Code:     "formato_desconhecido",
				Cause:    fmt.Sprintf("tipo de evento %q não suportado no formato canônico", lc.Evento),
				Recovery: "use tool_call, tool_result, turn_usage ou script_call",
				Exit:     output.ExitUsage,
			}
		}
	}

	// Passagem final de fechamento do lote:
	// 1) S2: reconcilia filhos de script independentemente da ordem (filho antes do pai no mesmo arquivo).
	paisNoLote := map[string]bool{}
	for _, ev := range lote.Eventos {
		if ev.Origem == "coordenador" {
			paisNoLote[ev.SessaoHash+":"+ev.ChaveEvento] = true
		}
	}
	for i := range lote.Eventos {
		ev := &lote.Eventos[i]
		if ev.Origem == "script_interno" {
			ev.FilhoOrfao = ev.PaiChave == nil || !paisNoLote[ev.SessaoHash+":"+*ev.PaiChave]
		}
	}

	// 2) B8: vincula chamadas a turnos (mesmo se turn_usage veio antes das chamadas) e sintetiza
	// turnos sem usage para todo turn_id visto em tool_call sem linha turn_usage.
	for _, tk := range ordemTurnosCalls {
		it := callsPorTurno[tk]
		compartilhado := it.nCalls > 1 || len(it.ferramentas) > 1 || len(it.usDistintas) > 1
		var ferrUnica *string
		var subfUnica *string
		if !compartilhado && len(it.ferramentas) == 1 {
			for f := range it.ferramentas {
				ff := f
				ferrUnica = &ff
			}
			subfUnica = it.subferramenta
		}
		if idxT, ok := turnosPorTurnID[tk]; ok {
			tr := &lote.Turnos[idxT]
			if compartilhado {
				tr.EscopoTurno = "compartilhado"
				tr.Ferramenta = nil
				tr.Subferramenta = nil
				if len(it.usDistintas) > 1 {
					tr.Projeto, tr.Ref, tr.Ciclo = nil, nil, nil
				}
			} else if tr.EscopoTurno == "unico" {
				tr.Ferramenta = ferrUnica
				tr.Subferramenta = subfUnica
			}
		} else {
			escopo := "unico"
			proj, ref, ciclo := it.projeto, it.ref, it.ciclo
			if compartilhado {
				escopo = "compartilhado"
				if len(it.usDistintas) > 1 {
					proj, ref, ciclo = nil, nil, nil
				}
			}
			lote.Turnos = append(lote.Turnos, central.EventoConsumoTurno{
				Projeto:                proj,
				Ref:                    ref,
				Ciclo:                  ciclo,
				SessaoHash:             it.sessaoHash,
				ChaveTurno:             HashTextoOpaco("turno", it.turnID),
				Harness:                it.harness,
				Fase:                   it.fase,
				Papel:                  it.papel,
				PapelImplicito:         it.papelImplicito,
				EscopoTurno:            escopo,
				Ferramenta:             ferrUnica,
				Subferramenta:          subfUnica,
				Modelo:                 it.modelo,
				Esforco:                it.esforco,
				Familia:                it.familia,
				OcorridoEm:             it.ocorridoEm,
				OcorridoEmInferido:     true,
				TemUsage:               false,
				ModoTokens:             "delta",
				ModoImplicito:          true,
				CacheIncluidoImplicito: true,
			})
		}
	}

	return lote, nil
}

// --- Extrator formato comprovado Claude Code JSONL ---

type linhaClaude struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			InputTokens              *int64 `json:"input_tokens"`
			OutputTokens             *int64 `json:"output_tokens"`
			CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type blocoClaude struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Text      json.RawMessage `json:"text"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
	Truncated bool            `json:"truncated"`
}

// validarLinhaClaude valida estritamente a estrutura de uma linha JSONL no formato Claude Code (P9/S4).
// Reutilizada tanto na detecção automática quanto na extração explícita (prévia e importação).
// Retorna ehConversaValida=true para linhas assistant/user com estrutura mínima válida;
// retorna erro para linhas assistant/user com estrutura malformada (ex.: content numérico 42 ou message vazio).
func validarLinhaClaude(b []byte, numLinha int) (linhaClaude, []blocoClaude, bool, error) {
	var lc linhaClaude
	if err := json.Unmarshal(b, &lc); err != nil {
		return lc, nil, false, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    fmt.Sprintf("linha %d inválida no formato claude", numLinha),
			Recovery: "verifique o arquivo JSONL",
			Exit:     output.ExitUsage,
		}
	}
	if lc.Type == "system" || lc.Type == "summary" {
		return lc, nil, false, nil
	}
	if lc.Type != "assistant" && lc.Type != "user" {
		return lc, nil, false, nil
	}
	if lc.Message == nil {
		return lc, nil, false, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    fmt.Sprintf("linha %d do formato claude sem objeto message", numLinha),
			Recovery: "forneça uma sessão Claude Code válida ou use --harness canonico",
			Exit:     output.ExitUsage,
		}
	}
	if lc.Message.Role != "" && lc.Message.Role != "assistant" && lc.Message.Role != "user" {
		return lc, nil, false, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    fmt.Sprintf("linha %d do formato claude com role inválido", numLinha),
			Recovery: "forneça uma sessão Claude Code válida ou use --harness canonico",
			Exit:     output.ExitUsage,
		}
	}

	var blocos []blocoClaude
	temContentValido := false
	rawContent := strings.TrimSpace(string(lc.Message.Content))
	if rawContent != "" && rawContent != "null" {
		switch rawContent[0] {
		case '"':
			var s string
			if err := json.Unmarshal(lc.Message.Content, &s); err != nil {
				return lc, nil, false, &output.Error{
					Code:     "formato_desconhecido",
					Cause:    fmt.Sprintf("linha %d do formato claude com content textual malformado", numLinha),
					Recovery: "forneça uma sessão Claude Code válida",
					Exit:     output.ExitUsage,
				}
			}
			temContentValido = true
		case '[':
			if err := json.Unmarshal(lc.Message.Content, &blocos); err != nil {
				return lc, nil, false, &output.Error{
					Code:     "formato_desconhecido",
					Cause:    fmt.Sprintf("linha %d do formato claude com content de blocos malformado", numLinha),
					Recovery: "forneça uma sessão Claude Code válida",
					Exit:     output.ExitUsage,
				}
			}
			for _, bl := range blocos {
				if bl.Type == "" {
					return lc, nil, false, &output.Error{
						Code:     "formato_desconhecido",
						Cause:    fmt.Sprintf("linha %d do formato claude contém bloco sem type", numLinha),
						Recovery: "forneça uma sessão Claude Code válida",
						Exit:     output.ExitUsage,
					}
				}
				// P9/S4: valida campos obrigatórios por tipo de bloco antes de materializar fatos ou turnos.
				switch bl.Type {
				case "tool_use":
					if strings.TrimSpace(bl.ID) == "" || strings.TrimSpace(bl.Name) == "" {
						return lc, nil, false, &output.Error{
							Code:     "formato_desconhecido",
							Cause:    fmt.Sprintf("linha %d do formato claude contém bloco tool_use sem id ou name", numLinha),
							Recovery: "forneça uma sessão Claude Code válida",
							Exit:     output.ExitUsage,
						}
					}
					if rawInp := strings.TrimSpace(string(bl.Input)); rawInp != "" && rawInp != "null" && rawInp[0] != '{' {
						return lc, nil, false, &output.Error{
							Code:     "formato_desconhecido",
							Cause:    fmt.Sprintf("linha %d do formato claude contém tool_use com input inválido", numLinha),
							Recovery: "forneça uma sessão Claude Code válida",
							Exit:     output.ExitUsage,
						}
					}
				case "tool_result":
					if strings.TrimSpace(bl.ToolUseID) == "" {
						return lc, nil, false, &output.Error{
							Code:     "formato_desconhecido",
							Cause:    fmt.Sprintf("linha %d do formato claude contém bloco tool_result sem tool_use_id", numLinha),
							Recovery: "forneça uma sessão Claude Code válida",
							Exit:     output.ExitUsage,
						}
					}
				case "text":
					// P9/S4: exige estritamente tipo JSON string (recusa null, número, objeto, lista, booleano ou ausente; aceita "").
					rawTxt := strings.TrimSpace(string(bl.Text))
					var txt string
					if len(rawTxt) == 0 || rawTxt[0] != '"' || json.Unmarshal(bl.Text, &txt) != nil {
						return lc, nil, false, &output.Error{
							Code:     "formato_desconhecido",
							Cause:    fmt.Sprintf("linha %d do formato claude contém bloco text com campo text inválido", numLinha),
							Recovery: "forneça uma sessão Claude Code válida",
							Exit:     output.ExitUsage,
						}
					}
				}
			}
			temContentValido = true
		default:
			// P9/S4: recusa content numérico (ex.: 42), booleano ou objeto arbitrário sem materializar turno.
			return lc, nil, false, &output.Error{
				Code:     "formato_desconhecido",
				Cause:    fmt.Sprintf("linha %d do formato claude com tipo inválido em message.content", numLinha),
				Recovery: "message.content deve ser string ou lista de blocos válidos",
				Exit:     output.ExitUsage,
			}
		}
	}

	temUsageValido := lc.Message.Usage != nil &&
		(lc.Message.Usage.InputTokens != nil || lc.Message.Usage.OutputTokens != nil ||
			lc.Message.Usage.CacheReadInputTokens != nil || lc.Message.Usage.CacheCreationInputTokens != nil)

	if !temContentValido && !temUsageValido {
		return lc, nil, false, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    fmt.Sprintf("linha %d do formato claude sem content válido nem usage", numLinha),
			Recovery: "forneça uma sessão Claude Code válida ou use --harness canonico",
			Exit:     output.ExitUsage,
		}
	}
	return lc, blocos, true, nil
}

func extrairClaude(linhas [][]byte, opts OpcoesExtracao, papelPadraoExplicito bool) (central.LoteConsumo, error) {
	lote := central.LoteConsumo{Harness: "claude"}
	det := NovoDetectorRepeticao()

	type stCall struct {
		idx           int
		ferramenta    string
		subferramenta string
		ehExecTeste   bool
		ehSomenteLeit bool
		alvoRaw       string
	}
	porCall := map[string]*stCall{}
	turnosVistos := map[string]bool{}
	sessFallback := opts.SessaoID
	if sessFallback == "" && opts.Manifesto != nil && opts.Manifesto.SessaoID != "" {
		sessFallback = opts.Manifesto.SessaoID
	}
	if sessFallback == "" {
		sessFallback = "sessao-claude"
	}

	linhasReconhecidas := 0
	seq := 0
	for li, b := range linhas {
		lc, blocos, valida, err := validarLinhaClaude(b, li+1)
		if err != nil {
			return central.LoteConsumo{}, err
		}
		if !valida {
			continue
		}
		linhasReconhecidas++
		seq++
		sessID := lc.SessionID
		if sessID == "" {
			sessID = sessFallback
		}
		sessHash := HashTextoOpaco("claude", sessID)
		var tsPtr *string
		if lc.Timestamp != "" {
			s := normalizarInstanteUTC(lc.Timestamp)
			tsPtr = &s
		}

		j := opts.Manifesto.resolver(tsPtr)
		fase := opts.FasePadrao
		papel := opts.PapelPadrao
		papelExplicito := papelPadraoExplicito
		modStr := lc.Message.Model
		if modStr == "" {
			modStr = opts.ModeloPadrao
		}
		esfStr := opts.EsforcoPad
		uRef := opts.USPadrao
		ciclo := opts.CicloPadrao
		var rodada *int
		comp := false
		if j != nil {
			if j.Fase != "" {
				fase = j.Fase
			}
			if j.Papel != "" {
				papel = j.Papel
				papelExplicito = true
			}
			if j.Modelo != "" && modStr == "" {
				modStr = j.Modelo
			}
			if j.Esforco != "" {
				esfStr = j.Esforco
			}
			if j.ref != nil {
				uRef = j.ref
			}
			if j.Ciclo != nil {
				ciclo = j.Ciclo
			}
			if j.Rodada != nil {
				rodada = j.Rodada
			}
			comp = j.Compartilhada
		}
		var modelo, esforco, familia, proj *string
		var ref *int
		if modStr != "" {
			m, f := normalizarModeloEFamiliaSeguros(modStr)
			modelo = &m
			familia = &f
		}
		if esfStr != "" {
			e := normalizarEsforcoSeguro(esfStr)
			esforco = &e
		}
		if uRef != nil {
			p := uRef.Projeto
			r := uRef.Ref
			proj = &p
			ref = &r
		}

		if lc.Type == "assistant" || lc.Message.Role == "assistant" {
			msgID := lc.Message.ID
			if msgID == "" {
				msgID = fmt.Sprintf("msg_%d_%s", seq, lc.Timestamp)
			}
			chaveTurno := HashTextoOpaco("turno", msgID)
			ctPtr := &chaveTurno

			nToolUse := 0
			var unicaFerr, unicaSubf *string
			for _, bl := range blocos {
				if bl.Type != "tool_use" {
					continue
				}
				nToolUse++
				ferr := normalizarFerramenta(bl.Name)
				var subf *string
				comandosEsc := 1
				agrupada, curtoCirc, esperaExp, ajuda, ehExecTeste := false, false, false, false, false
				ehLeit := ferr == "read" || ferr == "grep" || ferr == "glob"
				alvoRaw := ""

				var inp map[string]any
				_ = json.Unmarshal(bl.Input, &inp)
				if ferr == "shell" {
					cmdStr, _ := inp["command"].(string)
					an := AnalisarComandoShell(cmdStr)
					if an.ComandosEscritos > 0 {
						comandosEsc = an.ComandosEscritos
					}
					agrupada = an.Agrupada
					curtoCirc = an.CurtoCircuito
					esperaExp = an.EsperaExplicita
					ajuda = an.ConsultaAjuda
					ehExecTeste = an.EhExecucaoTeste
					ehLeit = an.EhSomenteLeitura
					alvoRaw = an.AlvoNormalizado
					s := an.Subferramenta
					subf = &s
				} else if ehLeit {
					for _, k := range []string{"file_path", "path", "pattern"} {
						if v, ok := inp[k].(string); ok && v != "" {
							alvoRaw = v
							break
						}
					}
				} else if strings.HasPrefix(strings.ToLower(bl.Name), "mcp__") {
					ferr = "mcp"
					s := "mcp"
					subf = &s
				}

				if nToolUse == 1 {
					ff := ferr
					unicaFerr = &ff
					unicaSubf = subf
				} else {
					unicaFerr = nil
					unicaSubf = nil
				}

				if !ehLeit && !esperaExp {
					det.RegistrarMutacao()
				}
				chaveEv := HashTextoOpaco("coordenador", bl.ID)
				if bl.ID == "" {
					chaveEv = HashTextoOpaco("coordenador", "claude_sem_id", fmt.Sprintf("%d_%d", seq, nToolUse), ferr)
				}
				ck := sessHash + ":" + bl.ID
				if bl.ID != "" {
					if _, dup := porCall[ck]; dup {
						continue
					}
				}
				ev := central.EventoConsumoFerramenta{
					Projeto:           proj,
					Ref:               ref,
					Ciclo:             ciclo,
					Rodada:            rodada,
					SessaoHash:        sessHash,
					ChaveEvento:       chaveEv,
					ChaveTurno:        ctPtr,
					Harness:           "claude",
					Origem:            "coordenador",
					Fase:              fase,
					Papel:             papel,
					PapelImplicito:    !papelExplicito,
					Modelo:            modelo,
					Esforco:           esforco,
					Familia:           familia,
					Ferramenta:        ferr,
					Subferramenta:     subf,
					InicioEm:          tsPtr,
					Resultado:         "desconhecido",
					ComandosEscritos:  comandosEsc,
					Agrupada:          agrupada,
					CurtoCircuito:     curtoCirc,
					EsperaExplicita:   esperaExp,
					EhExecucaoTeste:   ehExecTeste,
					ConsultaAjuda:     ajuda,
					IdentidadeAmbigua: bl.ID == "",
				}
				idx := len(lote.Eventos)
				lote.Eventos = append(lote.Eventos, ev)
				if bl.ID != "" {
					porCall[ck] = &stCall{
						idx:           idx,
						ferramenta:    ferr,
						subferramenta: strOrEmpty(subf),
						ehExecTeste:   ehExecTeste,
						ehSomenteLeit: ehLeit,
						alvoRaw:       alvoRaw,
					}
				}
			}

			tk := sessHash + ":" + chaveTurno
			if !turnosVistos[tk] {
				turnosVistos[tk] = true
				escopo := "unico"
				tProj, tRef, tCiclo := proj, ref, ciclo
				if comp || nToolUse > 1 {
					escopo = "compartilhado"
					unicaFerr, unicaSubf = nil, nil
					if comp {
						tProj, tRef, tCiclo = nil, nil, nil
					}
				}
				tr := central.EventoConsumoTurno{
					Projeto:       tProj,
					Ref:           tRef,
					Ciclo:         tCiclo,
					SessaoHash:    sessHash,
					ChaveTurno:    chaveTurno,
					Harness:       "claude",
					Fase:          fase,
					Papel:         papel,
					EscopoTurno:   escopo,
					Ferramenta:    unicaFerr,
					Subferramenta: unicaSubf,
					Modelo:        modelo,
					Esforco:       esforco,
					Familia:       familia,
					OcorridoEm:    tsPtr,
					ModoTokens:    "delta",
				}
				if u := lc.Message.Usage; u != nil {
					if u.InputTokens != nil || u.OutputTokens != nil || u.CacheReadInputTokens != nil || u.CacheCreationInputTokens != nil {
						tr.TemUsage = true
						tr.TokensEntrada = u.InputTokens
						tr.TokensSaida = u.OutputTokens
						tr.TokensCacheLeitura = u.CacheReadInputTokens
						tr.TokensCacheEscrita = u.CacheCreationInputTokens
					}
				}
				lote.Turnos = append(lote.Turnos, tr)
			}
		}

		if lc.Type == "user" || lc.Message.Role == "user" {
			for _, bl := range blocos {
				if bl.Type != "tool_result" || bl.ToolUseID == "" {
					continue
				}
				st, ok := porCall[sessHash+":"+bl.ToolUseID]
				if !ok {
					continue
				}
				ev := &lote.Eventos[st.idx]
				if tsPtr != nil {
					ev.FimEm = tsPtr
				}
				texto, temTexto := extrairTextoConteudoClaude(bl.Content)
				if temTexto {
					chars := int64(utf8.RuneCountInString(texto))
					ev.CharsResposta = &chars
				}
				// S3: exige marcador estruturado do harness (bl.Truncated), nunca substring citada no conteúdo.
				if bl.Truncated {
					ev.Truncamento = true
				}
				erroUso := ClassificarErroUso(st.ferramenta, st.subferramenta, st.ehExecTeste, nil, bl.IsError, texto)
				ev.ErroUso = erroUso
				ev.Resultado = classificarResultado(nil, bl.IsError, false, false, erroUso)
				if st.ehSomenteLeit && ev.Resultado == "ok" && st.alvoRaw != "" && texto != "" {
					if det.RegistrarLeitura(st.ferramenta, st.alvoRaw, texto) {
						ev.LeituraRepetidaSemMudanca = true
					}
				}
			}
		}
	}
	// S4: formato forçado sem nenhuma linha reconhecida deve ser recusado como formato_desconhecido.
	if linhasReconhecidas == 0 {
		return central.LoteConsumo{}, &output.Error{
			Code:     "formato_desconhecido",
			Cause:    "nenhuma linha reconhecida no formato claude",
			Recovery: "forneça uma sessão Claude Code válida ou use --harness canonico",
			Exit:     output.ExitUsage,
		}
	}
	return lote, nil
}

func extrairTextoConteudoClaude(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, true
	}
	var partes []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &partes); err == nil {
		var b strings.Builder
		for _, p := range partes {
			if p.Text != "" {
				b.WriteString(p.Text)
			}
		}
		return b.String(), true
	}
	return "", false
}

func anexarScriptLog(lote *central.LoteConsumo, r io.Reader, opts OpcoesExtracao) error {
	linhas, err := lerLinhasJSONL(r)
	if err != nil {
		return err
	}
	if len(linhas) == 0 {
		return nil
	}
	pais := map[string]bool{}
	for _, ev := range lote.Eventos {
		if ev.Origem == "coordenador" {
			pais[ev.SessaoHash+":"+ev.ChaveEvento] = true
		}
	}
	sub, err := extrairCanonico(linhas, opts, false)
	if err != nil {
		return err
	}
	for _, ev := range sub.Eventos {
		ev.Origem = "script_interno"
		ev.Harness = "script"
		ev.FilhoOrfao = ev.PaiChave == nil || !pais[ev.SessaoHash+":"+*ev.PaiChave]
		lote.Eventos = append(lote.Eventos, ev)
	}
	return nil
}

// ParticionarLote divide um lote em fatias seguras dentro dos limites de central.RegistrarConsumo.
func ParticionarLote(lote central.LoteConsumo, maxEventos, maxTurnos int) []central.LoteConsumo {
	if maxEventos <= 0 || maxEventos > central.LimiteEventosPorLoteConsumo {
		maxEventos = central.LimiteEventosPorLoteConsumo
	}
	if maxTurnos <= 0 || maxTurnos > central.LimiteTurnosPorLoteConsumo {
		maxTurnos = central.LimiteTurnosPorLoteConsumo
	}
	if len(lote.Eventos) <= maxEventos && len(lote.Turnos) <= maxTurnos {
		return []central.LoteConsumo{lote}
	}
	var out []central.LoteConsumo
	for i := 0; i < len(lote.Eventos); i += maxEventos {
		fim := min(i+maxEventos, len(lote.Eventos))
		out = append(out, central.LoteConsumo{
			Harness: lote.Harness,
			Eventos: lote.Eventos[i:fim],
		})
	}
	for i := 0; i < len(lote.Turnos); i += maxTurnos {
		fim := min(i+maxTurnos, len(lote.Turnos))
		out = append(out, central.LoteConsumo{
			Harness: lote.Harness,
			Turnos:  lote.Turnos[i:fim],
		})
	}
	return out
}

// --- Normalizadores estritos (catálogos fechados B2) ---

func normalizarFerramenta(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch low {
	case "bash", "shell", "run_command", "exec", "exec_command", "terminal":
		return "shell"
	case "read", "read_file", "view_file", "cat":
		return "read"
	case "edit", "edit_file", "multi_edit", "apply_patch":
		return "edit"
	case "write", "write_file", "create_file":
		return "write"
	case "grep", "grep_search", "ripgrep", "rg":
		return "grep"
	case "glob", "find_by_name", "list_dir":
		return "glob"
	case "web", "webfetch", "websearch", "search_web", "read_url_content":
		return "web"
	case "script":
		return "script"
	case "agent", "task", "subagent", "invoke_subagent":
		return "agent"
	default:
		if strings.HasPrefix(low, "mcp") {
			return "mcp"
		}
		return "outro"
	}
}

func normalizarSubferramentaSegura(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if central.SubferramentasConsumoPermitidas[low] {
		return low
	}
	if strings.HasPrefix(low, "script:") {
		return "script"
	}
	if strings.HasPrefix(low, "mcp:") || strings.HasPrefix(low, "mcp__") {
		return "mcp"
	}
	return "outro"
}

func normalizarModeloEFamiliaSeguros(raw string) (modelo, familia string) {
	s := strings.TrimSpace(raw)
	if central.ModelosConsumoPermitidos[s] {
		modelo = s
		if f, ok := central.FamiliaDe(s); ok {
			familia = f.Chave
		} else {
			familia = "outro"
		}
		return
	}
	// B2: qualquer modelo desconhecido (ex.: gpt-marcador-sintetico) vira "outro".
	modelo = "outro"
	familia = "outro"
	return
}

func normalizarEsforcoSeguro(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	for _, v := range central.EsforcosConsumo {
		if low == v {
			return v
		}
	}
	return "outro"
}

func classificarResultado(exitCode *int, isError, timeout, cancelada, erroUso bool) string {
	switch {
	case timeout:
		return "timeout"
	case cancelada:
		return "cancelada"
	case erroUso:
		return "erro_uso"
	case isError || (exitCode != nil && *exitCode != 0):
		return "erro_execucao"
	default:
		return "ok"
	}
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
