package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/cli"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/preflight"
	"github.com/BasisTI/orq/internal/refs"
)

var (
	orqMedicaoBinBase   = os.Getenv("ORQ_TEST_BIN_V15")
	orqMedicaoExigirBin = os.Getenv("ORQ_TEST_EXIGIR_BINARIOS")
	orqMedicaoSaidaDir  = os.Getenv("ORQ_MEDICAO_SAIDA_DIR")
)

type capturaMedicao struct {
	Comando  string `json:"comando"`
	Stdout   string `json:"stdout"`
	Chars    int    `json:"chars"`
	Bytes    int    `json:"bytes"`
	ExitCode int    `json:"exit_code"`
}

// validarVersaoBaseC9 garante que o binário da base C9 histórica (#146, 3e3c44b6) fala
// exatamente API v15 (rejeitando substituição acidental por binário v16/v17 candidato)
// e, quando o commit está embutido no binário, exige correspondência com 3e3c44b6.
func validarVersaoBaseC9(apiVersao int, commit string) error {
	if apiVersao != 15 {
		return fmt.Errorf("binário base C9 inválido: reportou API v%d, esperava API v15 (base histórica 3e3c44b6)", apiVersao)
	}
	if c := strings.TrimSpace(commit); c != "" && !strings.HasPrefix(c, "3e3c44b6") {
		return fmt.Errorf("binário base C9 inválido: commit %q diverge da base histórica 3e3c44b6", c)
	}
	return nil
}

// entradaHerdrC9 é uma entrada de `panes` ou de `agents` do snapshot Herdr efetivamente servido.
type entradaHerdrC9 struct {
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	TabID       string `json:"tab_id,omitempty"`
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Agent       string `json:"agent"`
	AgentStatus string `json:"agent_status"`
}

// rotuloHerdrC9 é uma entrada de `workspaces` ou de `tabs` do snapshot Herdr.
type rotuloHerdrC9 struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	TabID       string `json:"tab_id,omitempty"`
	Label       string `json:"label"`
}

// alvoC9 é a identidade observável completa de um alvo (coordenador ou executor) num lado da
// medição: ID inteiro do pane, workspace, nome, harness, estado e a referência legível derivada
// dos rótulos do próprio snapshot (a mesma regra de central.SessaoHerdr.Referencia).
type alvoC9 struct {
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	Nome        string `json:"nome"`
	Harness     string `json:"harness"`
	Status      string `json:"status"`
	Referencia  string `json:"referencia"`
}

var camposAlvoC9 = []string{"pane_id", "workspace_id", "nome", "harness", "status", "referencia"}

func (a alvoC9) campo(nome string) string {
	switch nome {
	case "pane_id":
		return a.PaneID
	case "workspace_id":
		return a.WorkspaceID
	case "nome":
		return a.Nome
	case "harness":
		return a.Harness
	case "status":
		return a.Status
	case "referencia":
		return a.Referencia
	}
	panic("campo de alvo C9 desconhecido: " + nome)
}

// ladoC9 são os fatos operacionais de um lado da medição, já conferidos entre a saída da CLI e o
// snapshot Herdr efetivamente servido àquele lado.
type ladoC9 struct {
	Coordenador string `json:"coordenador"`
	Coord       alvoC9 `json:"coord"`
	Executor    alvoC9 `json:"executor"`
	PanesHerdr  int    `json:"panes_herdr"`
}

// equivalenciaC9 é a representação estruturada comparada entre base e candidato.
type equivalenciaC9 struct {
	Base      ladoC9              `json:"base"`
	Candidato ladoC9              `json:"candidato"`
	FatosUS   fatosOperacionaisC9 `json:"fatos_us"`
}

func statusVivoC9(st string) bool {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "idle", "done", "working", "running", "waiting":
		return true
	default:
		return false
	}
}

// herdrC9 é o snapshot Herdr servido, indexado pelo ID inteiro do pane (sem busca por substring).
type herdrC9 struct {
	origem     string
	panes      map[string]entradaHerdrC9
	agents     map[string]entradaHerdrC9
	workspaces map[string]string
	tabs       map[string]string
}

// lerHerdrC9 lê o envelope result.snapshot e indexa panes e agents pelo pane_id, independente da
// ordem das listas. Entrada sem pane_id ou pane_id repetido é evidência ambígua e recusa o lado.
func lerHerdrC9(origem, raw string) (*herdrC9, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("snapshot Herdr efetivamente servido (%s) ausente ou vazio", origem)
	}
	var env struct {
		Error  any `json:"error"`
		Result *struct {
			Snapshot *struct {
				Panes      []entradaHerdrC9 `json:"panes"`
				Agents     []entradaHerdrC9 `json:"agents"`
				Workspaces []rotuloHerdrC9  `json:"workspaces"`
				Tabs       []rotuloHerdrC9  `json:"tabs"`
			} `json:"snapshot"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return nil, fmt.Errorf("snapshot Herdr (%s) não é JSON válido: %w", origem, err)
	}
	if env.Error != nil || env.Result == nil || env.Result.Snapshot == nil {
		return nil, fmt.Errorf("snapshot Herdr (%s) sem envelope result.snapshot válido", origem)
	}
	s := env.Result.Snapshot
	indexar := func(lista string, xs []entradaHerdrC9) (map[string]entradaHerdrC9, error) {
		m := make(map[string]entradaHerdrC9, len(xs))
		for _, e := range xs {
			if strings.TrimSpace(e.PaneID) == "" {
				return nil, fmt.Errorf("snapshot Herdr (%s) com entrada sem pane_id em %s: evidência ambígua", origem, lista)
			}
			if _, dup := m[e.PaneID]; dup {
				return nil, fmt.Errorf("snapshot Herdr (%s) com pane_id %s repetido em %s: evidência ambígua", origem, e.PaneID, lista)
			}
			m[e.PaneID] = e
		}
		return m, nil
	}
	rotulos := func(lista string, xs []rotuloHerdrC9, chave func(rotuloHerdrC9) string) (map[string]string, error) {
		m := make(map[string]string, len(xs))
		for _, r := range xs {
			k := chave(r)
			if k == "" {
				return nil, fmt.Errorf("snapshot Herdr (%s) com entrada sem id em %s: evidência ambígua", origem, lista)
			}
			if _, dup := m[k]; dup {
				return nil, fmt.Errorf("snapshot Herdr (%s) com %s repetido em %s: evidência ambígua", origem, k, lista)
			}
			m[k] = r.Label
		}
		return m, nil
	}
	h := &herdrC9{origem: origem}
	var err error
	if h.panes, err = indexar("panes", s.Panes); err != nil {
		return nil, err
	}
	if h.agents, err = indexar("agents", s.Agents); err != nil {
		return nil, err
	}
	if h.workspaces, err = rotulos("workspaces", s.Workspaces, func(r rotuloHerdrC9) string { return r.WorkspaceID }); err != nil {
		return nil, err
	}
	if h.tabs, err = rotulos("tabs", s.Tabs, func(r rotuloHerdrC9) string { return r.TabID }); err != nil {
		return nil, err
	}
	return h, nil
}

// referencia deriva a forma legível do pane com a regra de central.SessaoHerdr.Referencia:
// `<workspace>/<rótulo ou nome ou aba> (<id>)`, ou só o id quando o Herdr não traz rótulo algum.
func (h *herdrC9) referencia(p entradaHerdrC9) string {
	nome := p.Label
	if nome == "" {
		nome = p.Name
	}
	if nome == "" {
		nome = h.tabs[p.TabID]
	}
	var partes []string
	if ws := h.workspaces[p.WorkspaceID]; ws != "" {
		partes = append(partes, ws)
	}
	if nome != "" {
		partes = append(partes, nome)
	}
	if len(partes) == 0 {
		return p.PaneID
	}
	return strings.Join(partes, "/") + " (" + p.PaneID + ")"
}

// alvo devolve a identidade completa do pane pelo ID inteiro e exige o vínculo coerente em agents.
func (h *herdrC9) alvo(papel, paneID string) (alvoC9, error) {
	p, ok := h.panes[paneID]
	if !ok {
		return alvoC9{}, fmt.Errorf("snapshot Herdr (%s) perdeu alvo obrigatório %s %s em panes", h.origem, papel, paneID)
	}
	if p.WorkspaceID == "" || p.Name == "" || p.Agent == "" || p.AgentStatus == "" {
		return alvoC9{}, fmt.Errorf("snapshot Herdr (%s) alvo %s %s sem workspace_id, name, agent ou agent_status em panes: evidência insuficiente", h.origem, papel, paneID)
	}
	if !statusVivoC9(p.AgentStatus) {
		return alvoC9{}, fmt.Errorf("snapshot Herdr (%s) alvo %s %s sem status vivo verificável (status=%q)", h.origem, papel, paneID, p.AgentStatus)
	}
	a, ok := h.agents[paneID]
	if !ok {
		return alvoC9{}, fmt.Errorf("snapshot Herdr (%s) alvo %s %s sem vínculo em agents: evidência insuficiente", h.origem, papel, paneID)
	}
	for _, c := range []struct{ nome, pane, agent string }{
		{"workspace_id", p.WorkspaceID, a.WorkspaceID},
		{"tab_id", p.TabID, a.TabID},
		{"name", p.Name, a.Name},
		{"agent", p.Agent, a.Agent},
		{"agent_status", p.AgentStatus, a.AgentStatus},
	} {
		if c.pane != c.agent {
			return alvoC9{}, fmt.Errorf("snapshot Herdr (%s) alvo %s %s com %s=%q em panes e %q em agents: evidência conflitante", h.origem, papel, paneID, c.nome, c.pane, c.agent)
		}
	}
	return alvoC9{PaneID: paneID, WorkspaceID: p.WorkspaceID, Nome: p.Name, Harness: p.Agent, Status: p.AgentStatus, Referencia: h.referencia(p)}, nil
}

// paneDaReferenciaC9 interpreta os dois formatos legítimos da referência de pane do orq: o ID
// simples (`wA:p1`) e a forma legível `<rótulo> (<id>)`. Devolve o ID inteiro e o rótulo ("" no
// ID simples). Qualquer outra forma é ambígua.
func paneDaReferenciaC9(ref string) (id, rotulo string, err error) {
	if ref == "" || ref != strings.TrimSpace(ref) {
		return "", "", fmt.Errorf("vazia ou com espaço nas pontas")
	}
	if !strings.ContainsAny(ref, " ()") {
		return ref, "", nil
	}
	i := strings.LastIndex(ref, " (")
	if !strings.HasSuffix(ref, ")") || i <= 0 {
		return "", "", fmt.Errorf("fora dos formatos `<id>` e `<rótulo> (<id>)`")
	}
	id, rotulo = ref[i+2:len(ref)-1], ref[:i]
	if id == "" || strings.ContainsAny(id, " ()") || strings.TrimSpace(rotulo) == "" {
		return "", "", fmt.Errorf("fora dos formatos `<id>` e `<rótulo> (<id>)`")
	}
	return id, rotulo, nil
}

// conferirReferenciaC9 exige que a referência declarada pela CLI aponte para o ID inteiro do alvo
// e, na forma legível, coincida com a derivada dos rótulos do Herdr servido.
func conferirReferenciaC9(origem, papel, ref string, alvo alvoC9) error {
	id, rotulo, err := paneDaReferenciaC9(ref)
	if err != nil {
		return fmt.Errorf("%s: referência do %s %q inválida (%v): evidência ambígua", origem, papel, ref, err)
	}
	if id != alvo.PaneID {
		return fmt.Errorf("%s: referência do %s %q aponta para %s, mas o alvo é %s: evidência conflitante", origem, papel, ref, id, alvo.PaneID)
	}
	if rotulo != "" && ref != alvo.Referencia {
		return fmt.Errorf("%s: referência do %s %q diverge da derivada do Herdr servido %q: evidência conflitante", origem, papel, ref, alvo.Referencia)
	}
	return nil
}

// compararAlvosC9 exige os mesmos valores, todos presentes, nos campos indicados.
func compararAlvosC9(onde, papel string, a, b alvoC9, nomeA, nomeB string, campos []string) error {
	for _, c := range campos {
		va, vb := a.campo(c), b.campo(c)
		if va == "" || vb == "" {
			return fmt.Errorf("%s: %s sem %s em %s (%q) ou em %s (%q): evidência insuficiente", onde, papel, c, nomeA, va, nomeB, vb)
		}
		if va != vb {
			return fmt.Errorf("%s: %s com %s=%q em %s e %q em %s: fatos divergentes", onde, papel, c, va, nomeA, vb, nomeB)
		}
	}
	return nil
}

// herdrCLIC9 é o bloco `herdr` que o `orq snapshot` v15 anexa ao coordenador e a cada US.
type herdrCLIC9 struct {
	Status      string `json:"status"`
	Agente      string `json:"agente"`
	Nome        string `json:"nome"`
	WorkspaceID string `json:"workspace_id"`
	Referencia  string `json:"referencia"`
	Erro        any    `json:"erro"`
}

// ladoBaseC9 extrai coordenador e executor de `orq onda ver` e `orq snapshot` da base v15 e os
// confere, pelo ID inteiro, com o snapshot Herdr servido à base.
func ladoBaseC9(ondaVerRaw, snapshotRaw, herdrRaw string) (ladoC9, error) {
	var ov struct {
		ID          int64  `json:"id"`
		Coordenador string `json:"coordenador"`
		US          []struct {
			Chave  string  `json:"chave"`
			PaneID *string `json:"pane_id"`
		} `json:"us"`
	}
	if err := json.Unmarshal([]byte(ondaVerRaw), &ov); err != nil || ov.ID <= 0 || strings.TrimSpace(ov.Coordenador) == "" {
		return ladoC9{}, fmt.Errorf("base: 'orq onda ver' sem id ou coordenador da onda: evidência insuficiente")
	}
	var paneOndaVer string
	achou := 0
	for _, u := range ov.US {
		if u.Chave == "orq/901" {
			achou++
			if u.PaneID != nil {
				paneOndaVer = *u.PaneID
			}
		}
	}
	if achou != 1 || paneOndaVer == "" {
		return ladoC9{}, fmt.Errorf("base: 'orq onda ver' sem exatamente um pane do executor de orq/901 (%d entradas): evidência insuficiente", achou)
	}
	type usSnap struct {
		Chave  string      `json:"chave"`
		PaneID *string     `json:"pane_id"`
		Herdr  *herdrCLIC9 `json:"herdr"`
	}
	var sn struct {
		Coordenadores []struct {
			Nome        string      `json:"nome"`
			PaneID      string      `json:"pane_id"`
			WorkspaceID string      `json:"workspace_id"`
			Herdr       *herdrCLIC9 `json:"herdr"`
			Ondas       []struct {
				ID int64    `json:"id"`
				US []usSnap `json:"us"`
			} `json:"ondas"`
		} `json:"coordenadores"`
	}
	if err := json.Unmarshal([]byte(snapshotRaw), &sn); err != nil {
		return ladoC9{}, fmt.Errorf("base: 'orq snapshot' inválido: %w", err)
	}
	ic := -1
	for i, c := range sn.Coordenadores {
		if c.Nome == ov.Coordenador {
			if ic >= 0 {
				return ladoC9{}, fmt.Errorf("base: coordenador %q repetido em 'orq snapshot': evidência ambígua", ov.Coordenador)
			}
			ic = i
		}
	}
	if ic < 0 {
		return ladoC9{}, fmt.Errorf("base: coordenador %q da onda ausente em 'orq snapshot': evidência insuficiente", ov.Coordenador)
	}
	c := sn.Coordenadores[ic]
	if c.PaneID == "" || c.WorkspaceID == "" || c.Herdr == nil || c.Herdr.Erro != nil {
		return ladoC9{}, fmt.Errorf("base: coordenador %q sem pane, workspace ou leitura do Herdr em 'orq snapshot': evidência insuficiente", ov.Coordenador)
	}
	var exec *usSnap
	for _, o := range c.Ondas {
		if o.ID != ov.ID {
			continue
		}
		for i := range o.US {
			if o.US[i].Chave == "orq/901" {
				if exec != nil {
					return ladoC9{}, fmt.Errorf("base: orq/901 repetida na onda %d de 'orq snapshot': evidência ambígua", ov.ID)
				}
				exec = &o.US[i]
			}
		}
	}
	if exec == nil || exec.PaneID == nil || exec.Herdr == nil || exec.Herdr.Erro != nil {
		return ladoC9{}, fmt.Errorf("base: orq/901 da onda %d sem pane ou leitura do Herdr em 'orq snapshot': evidência insuficiente", ov.ID)
	}
	if *exec.PaneID != paneOndaVer {
		return ladoC9{}, fmt.Errorf("base: executor de orq/901 com pane %s em 'orq onda ver' e %s em 'orq snapshot': evidência conflitante", paneOndaVer, *exec.PaneID)
	}
	if c.PaneID == *exec.PaneID {
		return ladoC9{}, fmt.Errorf("base: coordenador e executor no mesmo pane %s: evidência ambígua", c.PaneID)
	}
	h, err := lerHerdrC9("base", herdrRaw)
	if err != nil {
		return ladoC9{}, err
	}
	lado := ladoC9{Coordenador: ov.Coordenador, PanesHerdr: len(h.panes)}
	for _, x := range []struct {
		papel, pane, ws string
		cli             *herdrCLIC9
		destino         *alvoC9
	}{
		{"coordenador", c.PaneID, c.WorkspaceID, c.Herdr, &lado.Coord},
		{"executor", *exec.PaneID, exec.Herdr.WorkspaceID, exec.Herdr, &lado.Executor},
	} {
		if x.cli.WorkspaceID != x.ws {
			return ladoC9{}, fmt.Errorf("base: %s %s com workspace %q no registro e %q no Herdr em 'orq snapshot': evidência conflitante", x.papel, x.pane, x.ws, x.cli.WorkspaceID)
		}
		alvo, err := h.alvo(x.papel, x.pane)
		if err != nil {
			return ladoC9{}, err
		}
		declarado := alvoC9{PaneID: x.pane, WorkspaceID: x.ws, Nome: x.cli.Nome, Harness: x.cli.Agente, Status: x.cli.Status}
		if err := compararAlvosC9("base", x.papel, declarado, alvo, "'orq snapshot'", "Herdr servido", []string{"pane_id", "workspace_id", "nome", "harness", "status"}); err != nil {
			return ladoC9{}, err
		}
		if err := conferirReferenciaC9("base", x.papel, x.cli.Referencia, alvo); err != nil {
			return ladoC9{}, err
		}
		*x.destino = alvo
	}
	return lado, nil
}

// ladoCandidatoC9 extrai coordenador e executor de `orq onda contexto` do candidato e os confere,
// pelo ID inteiro, com o snapshot Herdr servido ao candidato, inclusive a atividade confirmada.
func ladoCandidatoC9(ctx central.ContextoOnda, herdrRaw string) (ladoC9, error) {
	if strings.TrimSpace(ctx.Onda.Coordenador) == "" || ctx.Onda.CoordenadorPane == nil {
		return ladoC9{}, fmt.Errorf("candidato: contexto sem coordenador ou coordenador_pane: evidência insuficiente")
	}
	coordRef := *ctx.Onda.CoordenadorPane
	coordID, _, err := paneDaReferenciaC9(coordRef)
	if err != nil {
		return ladoC9{}, fmt.Errorf("candidato: coordenador_pane %q inválido (%v): evidência ambígua", coordRef, err)
	}
	var us *central.USContexto
	for i := range ctx.US {
		if ctx.US[i].Chave == "orq/901" {
			if us != nil {
				return ladoC9{}, fmt.Errorf("candidato: orq/901 repetida no contexto: evidência ambígua")
			}
			us = &ctx.US[i]
		}
	}
	if us == nil || us.Agente.PaneID == nil || strings.TrimSpace(*us.Agente.PaneID) == "" {
		return ladoC9{}, fmt.Errorf("pane do worker ausente no contexto de orq/901")
	}
	execID := *us.Agente.PaneID
	if us.Agente.Referencia == nil {
		return ladoC9{}, fmt.Errorf("candidato: executor %s sem referência no contexto: evidência insuficiente", execID)
	}
	if us.Atividade.Status == nil || !us.Atividade.Confirmada || us.Atividade.Vencido {
		return ladoC9{}, fmt.Errorf("candidato: atividade do executor %s sem estado confirmado e vigente no contexto: evidência insuficiente", execID)
	}
	if coordID == execID {
		return ladoC9{}, fmt.Errorf("candidato: coordenador e executor no mesmo pane %s: evidência ambígua", coordID)
	}
	h, err := lerHerdrC9("candidato", herdrRaw)
	if err != nil {
		return ladoC9{}, err
	}
	lado := ladoC9{Coordenador: ctx.Onda.Coordenador, PanesHerdr: len(h.panes)}
	if lado.Coord, err = h.alvo("coordenador", coordID); err != nil {
		return ladoC9{}, err
	}
	if err := conferirReferenciaC9("candidato", "coordenador", coordRef, lado.Coord); err != nil {
		return ladoC9{}, err
	}
	if lado.Executor, err = h.alvo("executor", execID); err != nil {
		return ladoC9{}, err
	}
	if err := conferirReferenciaC9("candidato", "executor", *us.Agente.Referencia, lado.Executor); err != nil {
		return ladoC9{}, err
	}
	if *us.Atividade.Status != lado.Executor.Status {
		return ladoC9{}, fmt.Errorf("candidato: executor %s com atividade %q confirmada no contexto (origem %s) e status %q no Herdr servido: fatos divergentes", execID, *us.Atividade.Status, us.Atividade.Origem, lado.Executor.Status)
	}
	return lado, nil
}

// validarEquivalenciaMedicaoC9 garante que base e candidato capturaram exatamente os mesmos
// fatos operacionais antes de qualquer percentual (S5).
func validarEquivalenciaMedicaoC9(baseOrigem string, baseAPI int, baseCommit string, antes, depois []capturaMedicao, herdrCandidatoRaw string) error {
	_, err := equivalenciaMedicaoC9(baseOrigem, baseAPI, baseCommit, antes, depois, herdrCandidatoRaw)
	return err
}

// equivalenciaMedicaoC9 monta, numa única etapa, a representação estruturada de cada lado
// (coordenador e executor com ID inteiro, workspace, nome, harness, estado e referência), confere
// cada lado contra o snapshot Herdr que lhe foi servido e exige os mesmos fatos nos dois lados.
// Evidência ausente, ambígua ou conflitante recusa a comparação.
func equivalenciaMedicaoC9(baseOrigem string, baseAPI int, baseCommit string, antes, depois []capturaMedicao, herdrCandidatoRaw string) (equivalenciaC9, error) {
	var eq equivalenciaC9
	if strings.TrimSpace(baseOrigem) == "" {
		return eq, fmt.Errorf("base real ausente: não é permitido substituir base pelo candidato")
	}
	if err := validarVersaoBaseC9(baseAPI, baseCommit); err != nil {
		return eq, err
	}
	porCmd := func(xs []capturaMedicao) map[string]capturaMedicao {
		m := map[string]capturaMedicao{}
		for _, c := range xs {
			m[c.Comando] = c
		}
		return m
	}
	mA := porCmd(antes)
	for _, req := range []string{"orq onda ver", "orq onda proxima", "orq pend list", "orq reserva listar", "orq snapshot", "herdr api snapshot"} {
		c, ok := mA[req]
		if !ok || strings.TrimSpace(c.Stdout) == "" || c.ExitCode != 0 {
			return eq, fmt.Errorf("chamada obrigatória ausente ou vazia no 'antes': %s", req)
		}
	}
	// Fatos obrigatórios no 'antes': nunca aceitar `{}` nem `{"us":null}` sem motivo+bloqueadas,
	// nem `{"coordenadores":null}` ou vazio em `orq snapshot`.
	var proxDec map[string]any
	if err := json.Unmarshal([]byte(mA["orq onda proxima"].Stdout), &proxDec); err != nil || len(proxDec) == 0 {
		return eq, fmt.Errorf("saída de 'orq onda proxima' vazia ou inválida")
	}
	usVal, temUS := proxDec["us"]
	usPreenchida := false
	switch v := usVal.(type) {
	case string:
		usPreenchida = strings.TrimSpace(v) != ""
	case map[string]any:
		usPreenchida = len(v) > 0
	}
	if !temUS || !usPreenchida {
		motivoStr, _ := proxDec["motivo"].(string)
		bloqArr, _ := proxDec["bloqueadas"].([]any)
		if strings.TrimSpace(motivoStr) == "" || len(bloqArr) == 0 {
			return eq, fmt.Errorf("saída de 'orq onda proxima' sem US elegível nem par motivo+bloqueadas válido")
		}
	}
	var snapDec struct {
		Versao        int   `json:"versao"`
		Coordenadores []any `json:"coordenadores"`
	}
	if err := json.Unmarshal([]byte(mA["orq snapshot"].Stdout), &snapDec); err != nil || snapDec.Versao <= 0 || len(snapDec.Coordenadores) == 0 {
		return eq, fmt.Errorf("saída de 'orq snapshot' sem versao válida ou com coordenadores ausentes/nulos")
	}
	if !strings.Contains(mA["orq onda ver"].Stdout, `"autorizacao_ate": "mr-pronta"`) ||
		!strings.Contains(mA["orq onda ver"].Stdout, `"orq/901"`) ||
		!strings.Contains(mA["orq onda ver"].Stdout, `"orq/902"`) {
		return eq, fmt.Errorf("fatos de onda/US ausentes em 'orq onda ver'")
	}
	if !strings.Contains(mA["orq pend list"].Stdout, "orq/901#P1") {
		return eq, fmt.Errorf("pendência orq/901#P1 ausente em 'orq pend list'")
	}
	if !strings.Contains(mA["orq reserva listar"].Stdout, `"estado": "ativa"`) {
		return eq, fmt.Errorf("reserva ativa ausente em 'orq reserva listar'")
	}
	var err error
	if eq.Base, err = ladoBaseC9(mA["orq onda ver"].Stdout, mA["orq snapshot"].Stdout, mA["herdr api snapshot"].Stdout); err != nil {
		return eq, err
	}

	mD := porCmd(depois)
	for _, req := range []string{"orq onda contexto", "orq despacho preflight"} {
		c, ok := mD[req]
		if !ok || strings.TrimSpace(c.Stdout) == "" || c.ExitCode != 0 {
			return eq, fmt.Errorf("chamada obrigatória ausente ou vazia no 'depois': %s", req)
		}
	}
	var ctxDec central.ContextoOnda
	if err := json.Unmarshal([]byte(mD["orq onda contexto"].Stdout), &ctxDec); err != nil {
		return eq, fmt.Errorf("JSON de 'orq onda contexto' inválido: %w", err)
	}
	if ctxDec.Versao != central.VersaoContexto || ctxDec.Onda.AutorizacaoAte != "mr-pronta" || len(ctxDec.US) != 2 ||
		ctxDec.US[0].Chave != "orq/901" || ctxDec.US[1].Chave != "orq/902" ||
		ctxDec.US[0].Pendencias.Abertas != 1 || ctxDec.US[0].Reservas.Agente == nil ||
		!ctxDec.US[0].Atividade.Confirmada || ctxDec.Onda.CoordenadorPane == nil {
		return eq, fmt.Errorf("fatos essenciais divergentes ou incompletos em 'orq onda contexto'")
	}
	if eq.Candidato, err = ladoCandidatoC9(ctxDec, herdrCandidatoRaw); err != nil {
		return eq, err
	}
	// Mesmos fatos nos dois lados: registro do coordenador e identidade completa dos dois alvos.
	if eq.Base.Coordenador != eq.Candidato.Coordenador {
		return eq, fmt.Errorf("base x candidato: coordenador da onda %q na base e %q no candidato: fatos divergentes", eq.Base.Coordenador, eq.Candidato.Coordenador)
	}
	if err := compararAlvosC9("base x candidato", "coordenador", eq.Base.Coord, eq.Candidato.Coord, "base", "candidato", camposAlvoC9); err != nil {
		return eq, err
	}
	if err := compararAlvosC9("base x candidato", "executor", eq.Base.Executor, eq.Candidato.Executor, "base", "candidato", camposAlvoC9); err != nil {
		return eq, err
	}
	// Fatos operacionais das US (fase, papel, rodada, despacho previsto, reserva, autorização e
	// cardinalidade) conferidos contra o cenário esperado e entre as fontes comparáveis (S5 R7).
	if eq.FatosUS, err = conferirFatosOperacionaisC9(cenarioEsperadoC9, eq, mA["orq onda ver"].Stdout, mA["orq snapshot"].Stdout, mA["orq reserva listar"].Stdout, ctxDec); err != nil {
		return eq, err
	}
	panesServidosDepois := eq.Candidato.PanesHerdr

	var preDec preflight.Relatorio
	if err := json.Unmarshal([]byte(mD["orq despacho preflight"].Stdout), &preDec); err != nil {
		return eq, fmt.Errorf("JSON de 'orq despacho preflight' inválido: %w", err)
	}
	if preDec.Operacoes[preflight.OpReserva].Estado != preflight.EstadoLiberada {
		return eq, fmt.Errorf("preflight no 'depois' não liberou reserva_capacidade: %+v", preDec.Operacoes[preflight.OpReserva])
	}
	// S5 (R5/R6): exigir leitura efetiva do snapshot Herdr sem erro e com contagem coerente com
	// o snapshot efetivamente servido ao pré-voo.
	temSnapshotHerdrValido := false
	for _, it := range preDec.Itens {
		if it.Codigo == "herdr_indisponivel" || it.Codigo == "herdr_snapshot_invalido" || it.Codigo == "herdr_incompativel" {
			return eq, fmt.Errorf("preflight no 'depois' reportou falha de Herdr (%s): condição desigual frente à base", it.Codigo)
		}
		if it.Origem == "herdr_leitura" && it.Estado == "erro" {
			return eq, fmt.Errorf("preflight no 'depois' falhou leitura do Herdr (%s): condição desigual frente à base", it.Codigo)
		}
		if it.Nome == "alvo_envio" && it.Observado != nil {
			if n, ok := it.Observado["panes_no_snapshot"].(float64); ok && int(n) == panesServidosDepois && int(n) >= 2 {
				temSnapshotHerdrValido = true
			}
		}
		if it.Nome == "identidade_alvo" && it.Estado == "ok" && it.Observado != nil {
			if ws, _ := it.Observado["workspace_real"].(string); ws != "" {
				temSnapshotHerdrValido = true
			}
		}
	}
	if !temSnapshotHerdrValido {
		return eq, fmt.Errorf("preflight no 'depois' sem evidência efetiva de snapshot Herdr coerente com os %d panes servidos", panesServidosDepois)
	}
	return eq, nil
}

// usCenarioC9 descreve uma US do cenário esperado da medição C9. Vazio significa "sem valor"
// (US em espera sem agente, sem papel, sem rodada e sem despacho previsto).
type usCenarioC9 struct {
	Chave             string
	Status            string // fase operacional na Central
	Papel             string
	Rodada            string
	CicloBase         string // ciclo próprio da onda de ensaio da base
	CicloCandidato    string // ciclo próprio da onda de ensaio do candidato (Forcar novo ciclo)
	Pane              string
	DependeDe         string // chaves ordenadas, separadas por vírgula
	PendenciasAbertas string
	Modelo            string // despacho previsto: modelo e esforço escolhidos
	Esforco           string
	ReservaClasse     string // reserva ativa do despacho previsto
}

// cenarioC9 é a descrição única do cenário esperado, declarada independentemente das saídas.
// Cada fonte (base: `orq onda ver`, `orq snapshot`, `orq reserva listar`; candidato: `orq onda
// contexto`) é conferida contra ela, e as fontes comparáveis precisam concordar entre si.
// Diferenças legítimas, explícitas: IDs gerados (onda, reserva, despacho, geração), o ciclo próprio
// de cada onda de ensaio, a US em espera sem agente e as fontes exclusivas de cada versão (a base
// v15 expõe modelo_executor e papel_atual da reserva; o candidato expõe a conferência do despacho).
// O status do Herdr (working) não comprova fase nem papel na Central.
type cenarioC9 struct {
	Autorizacao string
	Ordem       string
	Coordenador string
	Coord       alvoC9
	Executor    alvoC9
	US          []usCenarioC9
}

var cenarioEsperadoC9 = cenarioC9{
	Autorizacao: "mr-pronta",
	Ordem:       "livre",
	Coordenador: "coord-medicao",
	Coord:       alvoC9{PaneID: "wA:p1", WorkspaceID: "wA", Nome: "coord-medicao", Harness: "codex", Status: "idle", Referencia: "Assistente/coord-medicao (wA:p1)"},
	Executor:    alvoC9{PaneID: "wA:p9C", WorkspaceID: "wA", Nome: "tg-901_executor", Harness: "agy", Status: "working", Referencia: "Assistente/TG-901_Executor (wA:p9C)"},
	US: []usCenarioC9{
		{Chave: "orq/901", Status: "exec", Papel: "implementacao", Rodada: "1", CicloBase: "1", CicloCandidato: "2", Pane: "wA:p9C",
			PendenciasAbertas: "1", Modelo: "gemini-4-neon-medium", Esforco: "medium", ReservaClasse: "executor"},
		{Chave: "orq/902", Status: "wait", CicloBase: "1", CicloCandidato: "1", DependeDe: "orq/901", PendenciasAbertas: "0"},
	},
}

// fatosUSC9 são os fatos operacionais de uma US numa fonte. "" é ausência ou null.
type fatosUSC9 struct {
	Chave             string `json:"chave"`
	Status            string `json:"status"`
	Papel             string `json:"papel"`
	Rodada            string `json:"rodada"`
	Ciclo             string `json:"ciclo"`
	Pane              string `json:"pane"`
	DependeDe         string `json:"depende_de"`
	PendenciasAbertas string `json:"pendencias_abertas"`
	Modelo            string `json:"modelo"`
	Esforco           string `json:"esforco"`
	ReservaClasse     string `json:"reserva_classe"`
}

// camposUSComparaveisC9 são os campos que todas as fontes expõem e que precisam concordar entre
// elas. O ciclo fica fora (próprio de cada onda de ensaio) e é conferido só contra o cenário.
var camposUSComparaveisC9 = []string{"status", "papel", "rodada", "pane", "depende_de", "pendencias_abertas", "modelo", "esforco"}

func (f fatosUSC9) campo(nome string) string {
	switch nome {
	case "status":
		return f.Status
	case "papel":
		return f.Papel
	case "rodada":
		return f.Rodada
	case "ciclo":
		return f.Ciclo
	case "pane":
		return f.Pane
	case "depende_de":
		return f.DependeDe
	case "pendencias_abertas":
		return f.PendenciasAbertas
	case "modelo":
		return f.Modelo
	case "esforco":
		return f.Esforco
	case "reserva_classe":
		return f.ReservaClasse
	}
	panic("campo de US C9 desconhecido: " + nome)
}

func (u usCenarioC9) campo(nome string, candidato bool) string {
	switch nome {
	case "status":
		return u.Status
	case "papel":
		return u.Papel
	case "rodada":
		return u.Rodada
	case "ciclo":
		if candidato {
			return u.CicloCandidato
		}
		return u.CicloBase
	case "pane":
		return u.Pane
	case "depende_de":
		return u.DependeDe
	case "pendencias_abertas":
		return u.PendenciasAbertas
	case "modelo":
		return u.Modelo
	case "esforco":
		return u.Esforco
	case "reserva_classe":
		return u.ReservaClasse
	}
	panic("campo de cenário C9 desconhecido: " + nome)
}

// fonteUSC9 é o recorte de uma fonte: autorização e ordem da onda e as US por chave.
type fonteUSC9 struct {
	Nome        string      `json:"fonte"`
	Candidato   bool        `json:"candidato"`
	Autorizacao string      `json:"autorizacao"`
	Ordem       string      `json:"ordem"`
	US          []fatosUSC9 `json:"us"`
	campos      []string
}

// fatosOperacionaisC9 é o registro estruturado dos fatos de US de todas as fontes.
type fatosOperacionaisC9 struct {
	OndaVer    fonteUSC9 `json:"onda_ver"`
	Snapshot   fonteUSC9 `json:"snapshot"`
	Reservas   fonteUSC9 `json:"reserva_listar"`
	Contexto   fonteUSC9 `json:"onda_contexto"`
	Despacho   string    `json:"despacho_candidato"`
	OndaBase   int64     `json:"onda_base"`
	OndaCandid int64     `json:"onda_candidato"`
}

func txtC9(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func intC9(n *int) string {
	if n == nil {
		return ""
	}
	return fmt.Sprint(*n)
}

func listaC9(xs []string) string {
	ys := append([]string(nil), xs...)
	sort.Strings(ys)
	return strings.Join(ys, ",")
}

// usFonteBaseC9 é o formato de US comum a `orq onda ver` e às ondas de `orq snapshot` v15.
type usFonteBaseC9 struct {
	Chave           string   `json:"chave"`
	Status          string   `json:"status"`
	Ciclo           *int     `json:"ciclo"`
	PaneID          *string  `json:"pane_id"`
	Papel           *string  `json:"papel"`
	Rodada          *int     `json:"rodada"`
	Modelo          *string  `json:"modelo"`
	Esforco         *string  `json:"esforco"`
	ModeloExecutor  *string  `json:"modelo_executor"`
	EsforcoExecutor *string  `json:"esforco_executor"`
	DependeDe       []string `json:"depende_de"`
	Pendencias      []struct {
		Aberta bool `json:"aberta"`
	} `json:"pendencias"`
}

// fatosDeUSBaseC9 converte a US da base. O modelo e o esforço do despacho previsto aparecem em
// dois campos da v15 (escolhido e do executor): divergência entre eles é evidência conflitante.
func fatosDeUSBaseC9(fonte string, u usFonteBaseC9) (fatosUSC9, error) {
	abertas := 0
	for _, p := range u.Pendencias {
		if p.Aberta {
			abertas++
		}
	}
	if txtC9(u.Modelo) != txtC9(u.ModeloExecutor) || txtC9(u.Esforco) != txtC9(u.EsforcoExecutor) {
		return fatosUSC9{}, fmt.Errorf("base: %s em %s com modelo/esforço %q/%q e do executor %q/%q: evidência conflitante", u.Chave, fonte, txtC9(u.Modelo), txtC9(u.Esforco), txtC9(u.ModeloExecutor), txtC9(u.EsforcoExecutor))
	}
	return fatosUSC9{
		Chave: u.Chave, Status: u.Status, Papel: txtC9(u.Papel), Rodada: intC9(u.Rodada), Ciclo: intC9(u.Ciclo),
		Pane: txtC9(u.PaneID), DependeDe: listaC9(u.DependeDe), PendenciasAbertas: fmt.Sprint(abertas),
		Modelo: txtC9(u.Modelo), Esforco: txtC9(u.Esforco),
	}, nil
}

// fatosOperacionaisBaseC9 extrai os fatos de US de `orq onda ver`, `orq snapshot` (a onda de mesmo
// id do coordenador da onda) e `orq reserva listar` da base.
func fatosOperacionaisBaseC9(ondaVerRaw, snapshotRaw, reservasRaw string) (ov, sn, rs fonteUSC9, ondaID int64, err error) {
	var ver struct {
		ID          int64           `json:"id"`
		Coordenador string          `json:"coordenador"`
		Autorizacao string          `json:"autorizacao_ate"`
		Ordem       string          `json:"ordem"`
		US          []usFonteBaseC9 `json:"us"`
	}
	if err = json.Unmarshal([]byte(ondaVerRaw), &ver); err != nil || ver.US == nil {
		return ov, sn, rs, 0, fmt.Errorf("base: 'orq onda ver' sem lista de US: evidência insuficiente")
	}
	ov = fonteUSC9{Nome: "'orq onda ver'", Autorizacao: ver.Autorizacao, Ordem: ver.Ordem, campos: append([]string{"ciclo"}, camposUSComparaveisC9...)}
	for _, u := range ver.US {
		f, e := fatosDeUSBaseC9(ov.Nome, u)
		if e != nil {
			return ov, sn, rs, 0, e
		}
		ov.US = append(ov.US, f)
	}
	var snap struct {
		Coordenadores []struct {
			Nome  string `json:"nome"`
			Ondas []struct {
				ID          int64           `json:"id"`
				Autorizacao string          `json:"autorizacao_ate"`
				Ordem       string          `json:"ordem"`
				US          []usFonteBaseC9 `json:"us"`
			} `json:"ondas"`
		} `json:"coordenadores"`
	}
	if err = json.Unmarshal([]byte(snapshotRaw), &snap); err != nil {
		return ov, sn, rs, 0, fmt.Errorf("base: 'orq snapshot' inválido: %w", err)
	}
	sn = fonteUSC9{Nome: "'orq snapshot'", campos: ov.campos}
	achou := 0
	for _, c := range snap.Coordenadores {
		if c.Nome != ver.Coordenador {
			continue
		}
		for _, o := range c.Ondas {
			if o.ID != ver.ID {
				continue
			}
			achou++
			sn.Autorizacao, sn.Ordem = o.Autorizacao, o.Ordem
			for _, u := range o.US {
				f, e := fatosDeUSBaseC9(sn.Nome, u)
				if e != nil {
					return ov, sn, rs, 0, e
				}
				sn.US = append(sn.US, f)
			}
		}
	}
	if achou != 1 {
		return ov, sn, rs, 0, fmt.Errorf("base: onda %d do coordenador %q aparece %d vezes em 'orq snapshot': evidência insuficiente ou ambígua", ver.ID, ver.Coordenador, achou)
	}
	var reservas []struct {
		OndaID     int64   `json:"onda_id"`
		ChaveUS    *string `json:"chave_us"`
		Classe     string  `json:"classe"`
		Papel      *string `json:"papel"`
		PapelAtual *string `json:"papel_atual"`
		Estado     string  `json:"estado"`
	}
	if err = json.Unmarshal([]byte(reservasRaw), &reservas); err != nil {
		return ov, sn, rs, 0, fmt.Errorf("base: 'orq reserva listar' inválido: %w", err)
	}
	// A reserva ativa mostra o papel previsto do despacho (papel) e o papel atual da US (papel_atual).
	rs = fonteUSC9{Nome: "'orq reserva listar'", Autorizacao: ver.Autorizacao, Ordem: ver.Ordem, campos: []string{"papel", "reserva_classe"}}
	for _, r := range reservas {
		if r.Estado != "ativa" {
			continue
		}
		if r.OndaID != ver.ID || r.ChaveUS == nil {
			return ov, sn, rs, 0, fmt.Errorf("base: reserva ativa fora da onda %d ou sem US em 'orq reserva listar': evidência ambígua", ver.ID)
		}
		if txtC9(r.Papel) != txtC9(r.PapelAtual) {
			return ov, sn, rs, 0, fmt.Errorf("base: reserva de %s com papel previsto %q e papel atual %q em 'orq reserva listar': evidência conflitante", *r.ChaveUS, txtC9(r.Papel), txtC9(r.PapelAtual))
		}
		rs.US = append(rs.US, fatosUSC9{Chave: *r.ChaveUS, Papel: txtC9(r.Papel), ReservaClasse: r.Classe})
	}
	return ov, sn, rs, ver.ID, nil
}

// fatosOperacionaisCandidatoC9 extrai os fatos de US de `orq onda contexto` e a evidência do
// despacho previsto, exclusiva do candidato (despacho vigente conferido com modelo observado).
func fatosOperacionaisCandidatoC9(ctx central.ContextoOnda) (fonteUSC9, map[string]central.AgenteContexto) {
	fc := fonteUSC9{Nome: "'orq onda contexto'", Candidato: true, Autorizacao: ctx.Onda.AutorizacaoAte, Ordem: ctx.Onda.Ordem,
		campos: append([]string{"ciclo", "reserva_classe"}, camposUSComparaveisC9...)}
	agentes := map[string]central.AgenteContexto{}
	for _, u := range ctx.US {
		reserva := ""
		if u.Reservas.Agente != nil && u.Reservas.Agente.Estado == "ativa" {
			reserva = u.Reservas.Agente.Classe
		}
		fc.US = append(fc.US, fatosUSC9{
			Chave: u.Chave, Status: u.Status, Papel: txtC9(u.Agente.Papel), Rodada: intC9(u.Rodada), Ciclo: fmt.Sprint(u.Ciclo),
			Pane: txtC9(u.Agente.PaneID), DependeDe: listaC9(u.DependeDe.Itens), PendenciasAbertas: fmt.Sprint(u.Pendencias.Abertas),
			Modelo: txtC9(u.Agente.ModeloEscolhido), Esforco: txtC9(u.Agente.EsforcoEscolhido), ReservaClasse: reserva,
		})
		agentes[u.Chave] = u.Agente
	}
	return fc, agentes
}

// indexarUSC9 exige chaves únicas e não vazias na fonte.
func indexarUSC9(f fonteUSC9) (map[string]fatosUSC9, error) {
	m := map[string]fatosUSC9{}
	for _, u := range f.US {
		if u.Chave == "" {
			return nil, fmt.Errorf("US sem chave em %s: evidência ambígua", f.Nome)
		}
		if _, dup := m[u.Chave]; dup {
			return nil, fmt.Errorf("US %s repetida em %s: evidência ambígua", u.Chave, f.Nome)
		}
		m[u.Chave] = u
	}
	return m, nil
}

// compararFontesUSC9 exige acordo entre duas fontes nos campos comparáveis às duas. Para a fonte
// de reservas, só as US com reserva ativa entram (a US em espera sem agente não tem reserva).
func compararFontesUSC9(onde string, a, b fonteUSC9) error {
	ia, err := indexarUSC9(a)
	if err != nil {
		return fmt.Errorf("%s: %w", onde, err)
	}
	ib, err := indexarUSC9(b)
	if err != nil {
		return fmt.Errorf("%s: %w", onde, err)
	}
	if a.Autorizacao != b.Autorizacao || a.Ordem != b.Ordem {
		return fmt.Errorf("%s: autorização/ordem %q/%q em %s e %q/%q em %s: fatos divergentes", onde, a.Autorizacao, a.Ordem, a.Nome, b.Autorizacao, b.Ordem, b.Nome)
	}
	campos := []string{}
	for _, c := range a.campos {
		if c == "ciclo" {
			continue
		}
		for _, d := range b.campos {
			if c == d {
				campos = append(campos, c)
			}
		}
	}
	chaves := []string{}
	for k := range ia {
		chaves = append(chaves, k)
	}
	soReservas := a.Nome == "'orq reserva listar'" || b.Nome == "'orq reserva listar'"
	for k := range ib {
		if _, ok := ia[k]; !ok {
			chaves = append(chaves, k)
		}
	}
	sort.Strings(chaves)
	for _, k := range chaves {
		ua, okA := ia[k]
		ub, okB := ib[k]
		if !okA || !okB {
			if soReservas {
				continue // ausência na lista de reservas é conferida contra o cenário
			}
			return fmt.Errorf("%s: US %s presente só em %s: cardinalidade divergente", onde, k, map[bool]string{true: a.Nome, false: b.Nome}[okA])
		}
		for _, c := range campos {
			if va, vb := ua.campo(c), ub.campo(c); va != vb {
				return fmt.Errorf("%s: %s com %s=%q em %s e %q em %s: fatos divergentes", onde, k, c, va, a.Nome, vb, b.Nome)
			}
		}
	}
	return nil
}

// conferirCenarioUSC9 confere uma fonte contra o cenário esperado: mesmas chaves, sem ausência,
// duplicação ou US extra, e cada campo que a fonte expõe igual ao esperado.
func conferirCenarioUSC9(f fonteUSC9, cen cenarioC9) error {
	idx, err := indexarUSC9(f)
	if err != nil {
		return fmt.Errorf("cenário: %w", err)
	}
	if f.Autorizacao != cen.Autorizacao || f.Ordem != cen.Ordem {
		return fmt.Errorf("cenário: autorização/ordem %q/%q em %s, esperado %q/%q: desvio do cenário esperado", f.Autorizacao, f.Ordem, f.Nome, cen.Autorizacao, cen.Ordem)
	}
	esperadas := map[string]bool{}
	for _, u := range cen.US {
		reservas := f.Nome == "'orq reserva listar'"
		if reservas && u.ReservaClasse == "" {
			if _, ok := idx[u.Chave]; ok {
				return fmt.Errorf("cenário: %s com reserva ativa em %s, esperado sem reserva: desvio do cenário esperado", u.Chave, f.Nome)
			}
			continue
		}
		esperadas[u.Chave] = true
		got, ok := idx[u.Chave]
		if !ok {
			return fmt.Errorf("cenário: %s ausente em %s: evidência insuficiente", u.Chave, f.Nome)
		}
		for _, c := range f.campos {
			want, v := u.campo(c, f.Candidato), got.campo(c)
			if v == want {
				continue
			}
			if v == "" {
				return fmt.Errorf("cenário: %s sem %s em %s, esperado %q: evidência insuficiente", u.Chave, c, f.Nome, want)
			}
			return fmt.Errorf("cenário: %s com %s=%q em %s, esperado %q: desvio do cenário esperado", u.Chave, c, v, f.Nome, want)
		}
	}
	for k := range idx {
		if !esperadas[k] {
			return fmt.Errorf("cenário: US %s inesperada em %s: cardinalidade divergente", k, f.Nome)
		}
	}
	return nil
}

// conferirDespachoCandidatoC9 confere a evidência exclusiva do candidato: a US com despacho
// previsto tem despacho vigente conferido e modelo/esforço observados iguais aos previstos; a US
// sem despacho previsto não tem agente.
func conferirDespachoCandidatoC9(agentes map[string]central.AgenteContexto, cen cenarioC9) error {
	for _, u := range cen.US {
		a := agentes[u.Chave]
		if u.Modelo == "" {
			if a.PaneID != nil || a.Papel != nil || a.DespachoID != nil {
				return fmt.Errorf("candidato: %s sem despacho previsto mas com agente no contexto: desvio do cenário esperado", u.Chave)
			}
			continue
		}
		if a.Conferencia != "conferido" || a.DespachoID == nil || txtC9(a.ModeloObservado) != u.Modelo || txtC9(a.EsforcoObservado) != u.Esforco {
			return fmt.Errorf("candidato: %s sem evidência do despacho previsto (conferencia=%q, despacho=%v, observado=%q/%q, esperado %q/%q): evidência insuficiente", u.Chave, a.Conferencia, a.DespachoID != nil, txtC9(a.ModeloObservado), txtC9(a.EsforcoObservado), u.Modelo, u.Esforco)
		}
	}
	return nil
}

// conferirFatosOperacionaisC9 extrai os fatos de US das quatro fontes, exige acordo entre as
// comparáveis (base interna e base x candidato) e confere cada fonte e os alvos contra o cenário.
func conferirFatosOperacionaisC9(cen cenarioC9, eq equivalenciaC9, ondaVerRaw, snapshotRaw, reservasRaw string, ctx central.ContextoOnda) (fatosOperacionaisC9, error) {
	var fo fatosOperacionaisC9
	var err error
	if fo.OndaVer, fo.Snapshot, fo.Reservas, fo.OndaBase, err = fatosOperacionaisBaseC9(ondaVerRaw, snapshotRaw, reservasRaw); err != nil {
		return fo, err
	}
	var agentes map[string]central.AgenteContexto
	fo.Contexto, agentes = fatosOperacionaisCandidatoC9(ctx)
	fo.OndaCandid = ctx.Onda.ID
	if fo.OndaBase == fo.OndaCandid {
		return fo, fmt.Errorf("base x candidato: mesma onda %d nos dois lados: ondas de ensaio não isoladas", fo.OndaBase)
	}
	for _, par := range []struct {
		onde string
		a, b fonteUSC9
	}{
		{"base", fo.OndaVer, fo.Snapshot},
		{"base", fo.OndaVer, fo.Reservas},
		{"base x candidato", fo.OndaVer, fo.Contexto},
		{"base x candidato", fo.Snapshot, fo.Contexto},
		{"base x candidato", fo.Reservas, fo.Contexto},
	} {
		if err := compararFontesUSC9(par.onde, par.a, par.b); err != nil {
			return fo, err
		}
	}
	for _, f := range []fonteUSC9{fo.OndaVer, fo.Snapshot, fo.Reservas, fo.Contexto} {
		if err := conferirCenarioUSC9(f, cen); err != nil {
			return fo, err
		}
	}
	if err := conferirDespachoCandidatoC9(agentes, cen); err != nil {
		return fo, err
	}
	fo.Despacho = "conferido"
	if eq.Base.Coordenador != cen.Coordenador {
		return fo, fmt.Errorf("cenário: coordenador da onda %q nos dois lados, esperado %q: desvio do cenário esperado", eq.Base.Coordenador, cen.Coordenador)
	}
	if err := compararAlvosC9("cenário", "coordenador", cen.Coord, eq.Base.Coord, "cenário", "base e candidato", camposAlvoC9); err != nil {
		return fo, err
	}
	if err := compararAlvosC9("cenário", "executor", cen.Executor, eq.Base.Executor, "cenário", "base e candidato", camposAlvoC9); err != nil {
		return fo, err
	}
	return fo, nil
}

// fixtureC9 monta capturas sintéticas coerentes entre a base (`orq onda ver`, `orq snapshot`,
// `orq reserva listar` e `herdr api snapshot`) e o candidato (`orq onda contexto` e o Herdr
// servido), com coordenador, executor e os fatos de US do cenário esperado. Cada caso negativo
// muda um único fato (ou o mesmo fato em todas as fontes, para o desvio comum aos dois lados).
type fixtureC9 struct {
	CoordNome        string
	BaseCoordPane    string
	BaseCoordStatus  string
	BaseCoordRef     string
	BaseExecPane     string
	BaseOndaVerPane  string
	BaseExecStatus   string
	BaseExecRef      string
	BaseCoordRepetir bool
	CtxCoordNome     string
	CtxCoordPane     *string
	CtxExecPane      *string
	CtxExecRef       *string
	CtxExecStatus    *string
	CtxConfirmada    bool
	CtxVencido       bool
	// Ganchos R8: alteram a lista de US (ou de reservas) de uma fonte antes de serializar.
	MudarOndaVer  func(us []map[string]any) []map[string]any
	MudarSnapshot func(us []map[string]any) []map[string]any
	MudarReservas func(rs []map[string]any) []map[string]any
	MudarContexto func(c *central.ContextoOnda)
}

var (
	coordHerdrC9 = entradaHerdrC9{PaneID: "wA:p1", WorkspaceID: "wA", TabID: "wA:t1", Name: "coord-medicao", Label: "coord-medicao", Agent: "codex", AgentStatus: "idle"}
	execHerdrC9  = entradaHerdrC9{PaneID: "wA:p9C", WorkspaceID: "wA", TabID: "wA:t2", Name: "tg-901_executor", Label: "TG-901_Executor", Agent: "agy", AgentStatus: "working"}
	outroHerdrC9 = entradaHerdrC9{PaneID: "w2:p1", WorkspaceID: "w2", Name: "worker-1", Agent: "claude", AgentStatus: "idle"}
)

func fixtureC9Valida() fixtureC9 {
	return fixtureC9{
		CoordNome: "coord-medicao", BaseCoordPane: "wA:p1", BaseCoordStatus: "idle", BaseCoordRef: "Assistente/coord-medicao (wA:p1)",
		BaseExecPane: "wA:p9C", BaseOndaVerPane: "wA:p9C", BaseExecStatus: "working", BaseExecRef: "Assistente/TG-901_Executor (wA:p9C)",
		CtxCoordNome: "coord-medicao", CtxCoordPane: ptrStr("Assistente/coord-medicao (wA:p1)"),
		CtxExecPane: ptrStr("wA:p9C"), CtxExecRef: ptrStr("Assistente/TG-901_Executor (wA:p9C)"), CtxExecStatus: ptrStr("working"), CtxConfirmada: true,
	}
}

// agentsC9 deriva as entradas de `agents` das de `panes` (o Herdr não põe label em agents).
func agentsC9(panes ...entradaHerdrC9) []entradaHerdrC9 {
	out := make([]entradaHerdrC9, 0, len(panes))
	for _, p := range panes {
		p.Label = ""
		out = append(out, p)
	}
	return out
}

// herdrSnapC9 serializa o envelope oficial result.snapshot; inverter permuta todas as listas.
func herdrSnapC9(panes, agents []entradaHerdrC9, inverter bool) string {
	wss := []rotuloHerdrC9{{WorkspaceID: "wA", Label: "Assistente"}, {WorkspaceID: "w2", Label: "Outro"}}
	tabs := []rotuloHerdrC9{{TabID: "wA:t1", Label: "coord"}, {TabID: "wA:t2", Label: "workers"}}
	panes = append([]entradaHerdrC9(nil), panes...)
	agents = append([]entradaHerdrC9(nil), agents...)
	if inverter {
		for _, l := range [][]entradaHerdrC9{panes, agents} {
			for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
				l[i], l[j] = l[j], l[i]
			}
		}
		wss[0], wss[1] = wss[1], wss[0]
		tabs[0], tabs[1] = tabs[1], tabs[0]
	}
	b, _ := json.Marshal(map[string]any{"id": "cli:api:snapshot", "result": map[string]any{"snapshot": map[string]any{
		"panes": panes, "agents": agents, "workspaces": wss, "tabs": tabs,
	}}})
	return string(b)
}

// usBaseC9 é a lista de US da base v15 no formato de `orq onda ver` (e das ondas de `orq snapshot`).
func usBaseC9(pane901 string) []map[string]any {
	return []map[string]any{
		{"chave": "orq/901", "status": "exec", "ciclo": 1, "pane_id": pane901, "papel": "implementacao", "rodada": 1,
			"modelo": "gemini-4-neon-medium", "esforco": "medium", "modelo_executor": "gemini-4-neon-medium", "esforco_executor": "medium",
			"modelo_revisor": "gpt-6.3-astra", "depende_de": []string{}, "pendencias": []any{map[string]any{"chave": "orq/901#P1", "aberta": true}}},
		{"chave": "orq/902", "status": "wait", "ciclo": 1, "pane_id": nil, "papel": nil, "rodada": nil,
			"modelo": nil, "esforco": nil, "modelo_executor": nil, "esforco_executor": nil, "depende_de": []string{"orq/901"}, "pendencias": []any{}},
	}
}

func (f fixtureC9) antes(herdrBase string) []capturaMedicao {
	herdrCLI := func(st, ag, nome, ref string) map[string]any {
		return map[string]any{"status": st, "agente": ag, "nome": nome, "workspace_id": "wA", "referencia": ref, "erro": nil}
	}
	usSnap := usBaseC9(f.BaseExecPane)
	for _, u := range usSnap {
		u["herdr"] = nil
		if u["chave"] == "orq/901" {
			u["herdr"] = herdrCLI(f.BaseExecStatus, "agy", "tg-901_executor", f.BaseExecRef)
		}
	}
	if f.MudarSnapshot != nil {
		usSnap = f.MudarSnapshot(usSnap)
	}
	coord := map[string]any{
		"nome": f.CoordNome, "pane_id": f.BaseCoordPane, "workspace_id": "wA",
		"herdr": herdrCLI(f.BaseCoordStatus, "codex", "coord-medicao", f.BaseCoordRef),
		"ondas": []any{map[string]any{"id": 1, "autorizacao_ate": "mr-pronta", "ordem": "livre", "us": usSnap}},
	}
	coords := []any{coord}
	if f.BaseCoordRepetir {
		coords = append(coords, coord)
	}
	snap, _ := json.MarshalIndent(map[string]any{"versao": 1, "coordenadores": coords}, "", "  ")
	usVer := usBaseC9(f.BaseOndaVerPane)
	if f.MudarOndaVer != nil {
		usVer = f.MudarOndaVer(usVer)
	}
	ondaVer, _ := json.MarshalIndent(map[string]any{
		"id": 1, "coordenador": f.CoordNome, "autorizacao_ate": "mr-pronta", "ordem": "livre", "us": usVer,
	}, "", "  ")
	rs := []map[string]any{
		{"id": 2, "onda_id": 1, "chave_us": "orq/901", "classe": "executor", "papel": "implementacao", "papel_atual": "implementacao", "estado": "ativa"},
		{"id": 1, "onda_id": 1, "chave_us": "orq/901", "classe": "revisor", "papel": "revisao", "papel_atual": "implementacao", "estado": "liberada"},
	}
	if f.MudarReservas != nil {
		rs = f.MudarReservas(rs)
	}
	reservas, _ := json.MarshalIndent(rs, "", "  ")
	return []capturaMedicao{
		{Comando: "orq onda ver", Stdout: string(ondaVer), ExitCode: 0},
		{Comando: "orq onda proxima", Stdout: `{"us": null, "motivo": "aguardando", "bloqueadas": [{"us":"orq/902"}]}`, ExitCode: 0},
		{Comando: "orq pend list", Stdout: `[{"chave":"orq/901#P1"}]`, ExitCode: 0},
		{Comando: "orq reserva listar", Stdout: string(reservas), ExitCode: 0},
		{Comando: "orq snapshot", Stdout: string(snap), ExitCode: 0},
		{Comando: "herdr api snapshot", Stdout: herdrBase, ExitCode: 0},
	}
}

func (f fixtureC9) contexto() central.ContextoOnda {
	um, desp := 1, int64(7)
	papel, modelo, esforco := "implementacao", "gemini-4-neon-medium", "medium"
	c := central.ContextoOnda{
		Versao: central.VersaoContexto,
		Onda:   central.OndaContexto{ID: 2, AutorizacaoAte: "mr-pronta", Ordem: "livre", Coordenador: f.CtxCoordNome, CoordenadorPane: f.CtxCoordPane},
		US: []central.USContexto{
			{
				Chave: "orq/901", Status: "exec", Ciclo: 2, Rodada: &um,
				Agente: central.AgenteContexto{PaneID: f.CtxExecPane, Referencia: f.CtxExecRef, Papel: &papel,
					ModeloEscolhido: &modelo, EsforcoEscolhido: &esforco, ModeloObservado: &modelo, EsforcoObservado: &esforco,
					Conferencia: "conferido", DespachoID: &desp},
				Pendencias: central.PendenciasContexto{Abertas: 1},
				Reservas:   central.ReservasUSContexto{Agente: &central.ReservaResumo{ID: 4, Classe: "executor", Estado: "ativa"}},
				Atividade:  central.AtividadeContexto{Status: f.CtxExecStatus, Confirmada: f.CtxConfirmada, Vencido: f.CtxVencido, Origem: "cache_herdr"},
			},
			{Chave: "orq/902", Status: "wait", Ciclo: 1, DependeDe: central.ListaTextoLimitada{Itens: []string{"orq/901"}}, Agente: central.AgenteContexto{Conferencia: "indeterminado"}},
		},
	}
	if f.MudarContexto != nil {
		f.MudarContexto(&c)
	}
	return c
}

func (f fixtureC9) depois(panesNoSnapshot int) []capturaMedicao {
	ctx, _ := json.Marshal(f.contexto())
	pre, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens: []preflight.Item{
			{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"},
			{Categoria: "identidade", Nome: "alvo_envio", Estado: "nao_verificado", Observado: map[string]any{"panes_no_snapshot": panesNoSnapshot}},
		},
	})
	return []capturaMedicao{
		{Comando: "orq onda contexto", Stdout: string(ctx), ExitCode: 0},
		{Comando: "orq despacho preflight", Stdout: string(pre), ExitCode: 0},
	}
}

// TestQANegativoC9 comprova que retirar qualquer chamada, fato, alvo (coordenador ou worker),
// substituir IDs conservando a quantidade, cache desatualizado, snapshot Herdr ausente/inválido,
// versão/commit da base ou saídas nulas invalida a equivalência antes de computar qualquer percentual (S5).
func TestQANegativoC9(t *testing.T) {
	const baseBin, baseCommit = "/tmp/orq-v15", "3e3c44b64a1025f3879fb9ee3db88e8bed235761"
	panesValidos := []entradaHerdrC9{coordHerdrC9, execHerdrC9, outroHerdrC9}
	snapValido := herdrSnapC9(panesValidos, agentsC9(coordHerdrC9, execHerdrC9), false)
	// Ordem permutada de panes, agents, workspaces e tabs (controle positivo de independência de ordem).
	snapPermutado := herdrSnapC9(panesValidos, agentsC9(coordHerdrC9, execHerdrC9), true)
	fx := fixtureC9Valida()
	antesBase := fx.antes(snapValido)
	depoisBase := fx.depois(3)
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, baseCommit, antesBase, depoisBase, snapValido); err != nil {
		t.Fatalf("controle positivo de equivalência falhou: %v", err)
	}
	// Controle positivo com ordem permutada nos arrays panes e agents.
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, baseCommit, antesBase, depoisBase, snapPermutado); err != nil {
		t.Fatalf("controle positivo com ordem permutada falhou: %v", err)
	}
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, baseCommit, fx.antes(snapPermutado), depoisBase, snapValido); err != nil {
		t.Fatalf("controle positivo com ordem permutada na base falhou: %v", err)
	}
	// 1. Sem base real, API != 15 ou commit divergente de 3e3c44b6.
	if err := validarEquivalenciaMedicaoC9("", 15, "", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar base ausente")
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v17", api.Versao, "", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar binário base com API %d != 15", api.Versao)
	}
	if err := validarEquivalenciaMedicaoC9("/tmp/orq-v15-outro", 15, "deadbeef", antesBase, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar commit divergente de 3e3c44b6")
	}
	// 2. Retirar onda proxima e snapshot + esvaziar Herdr.
	antesTrunc := []capturaMedicao{antesBase[0], antesBase[2], antesBase[3], {Comando: "herdr api snapshot", Stdout: ""}}
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesTrunc, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar remoção de onda proxima/snapshot e Herdr vazio")
	}
	// 3. Substituir onda proxima por `{"us":null}` e snapshot por `{"coordenadores":null}`.
	antesNull := append([]capturaMedicao(nil), antesBase...)
	antesNull[1].Stdout = `{"us":null}`
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesNull, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar onda proxima com {\"us\":null} sem motivo+bloqueadas")
	}
	antesSnapNull := append([]capturaMedicao(nil), antesBase...)
	antesSnapNull[4].Stdout = `{"versao":1,"coordenadores":null}`
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesSnapNull, depoisBase, snapValido); err == nil {
		t.Fatalf("deveria rejeitar snapshot com coordenadores:null")
	}
	// 4. Perda do worker wA:p9C na base ou no candidato (sonda one.go R5: cache ainda confirma, fonte perde wA:p9C!).
	snapSemWorker := herdrSnapC9([]entradaHerdrC9{coordHerdrC9, outroHerdrC9}, agentsC9(coordHerdrC9), false)
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", fx.antes(snapSemWorker), depoisBase, snapValido); err == nil || !strings.Contains(err.Error(), "wA:p9C") {
		t.Fatalf("deveria rejeitar ausência de wA:p9C na base mencionando wA:p9C, veio: %v", err)
	}
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, depoisBase, snapSemWorker); err == nil || !strings.Contains(err.Error(), "wA:p9C") {
		t.Fatalf("S5 R6 (one.go): deveria rejeitar perda de wA:p9C no candidato mencionando wA:p9C, veio: %v", err)
	}
	// 5. Substituição dos dois IDs conservando a mesma quantidade de panes (sonda missing.go R5!).
	snapIDsTrocados := strings.NewReplacer("wA:p9C", "wA:p99", `"wA:p1"`, `"wA:p7"`).Replace(snapValido)
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, depoisBase, snapIDsTrocados); err == nil || !strings.Contains(err.Error(), "wA:p1") {
		t.Fatalf("S5 R6 (missing.go): deveria rejeitar troca de IDs mantendo total, veio: %v", err)
	}
	// 6. Cache desatualizado: mesmo pane_id wA:p9C, mas agente trocado ou status offline ou workspace divergente.
	snapWorkerOffline := strings.ReplaceAll(snapValido, `"agent_status":"working"`, `"agent_status":"offline"`)
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, depoisBase, snapWorkerOffline); err == nil || !strings.Contains(err.Error(), "status vivo") {
		t.Fatalf("S5 R6: deveria rejeitar worker offline no snapshot servido ao candidato, veio: %v", err)
	}
	snapWorkerOutroAgente := strings.ReplaceAll(snapValido, `"tg-901_executor"`, `"tg-999_outro"`)
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, depoisBase, snapWorkerOutroAgente); err == nil || !strings.Contains(err.Error(), "tg-901_executor") {
		t.Fatalf("S5 R6: deveria rejeitar troca de nome do agente no mesmo pane_id, veio: %v", err)
	}
	// 7. Fonte Herdr do candidato ausente (chamada faltou — nunca suprir com captura anterior).
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, depoisBase, ""); err == nil || !strings.Contains(err.Error(), "ausente") {
		t.Fatalf("S5 R6: deveria rejeitar ausência de captura Herdr do candidato, veio: %v", err)
	}
	// 8. Preflight com herdr ok na ferramenta MAS herdr_snapshot_invalido (contraprova hf.log R4).
	preSnapInv, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens: []preflight.Item{
			{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"},
			{Categoria: "identidade", Nome: "herdr_snapshot", Estado: "erro", Codigo: "herdr_snapshot_invalido", Origem: "herdr_leitura"},
		},
	})
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, []capturaMedicao{depoisBase[0], {Comando: "orq despacho preflight", Stdout: string(preSnapInv), ExitCode: 0}}, snapValido); err == nil {
		t.Fatalf("deveria rejeitar preflight com herdr_snapshot_invalido mesmo com ferramenta herdr ok")
	}
	// 9. Preflight sem evidência de snapshot Herdr.
	preSemSnap, _ := json.Marshal(preflight.Relatorio{
		Versao:    preflight.VersaoPreflight,
		Operacoes: map[string]preflight.EstadoOperacaoResumo{preflight.OpReserva: {Estado: preflight.EstadoLiberada}},
		Itens:     []preflight.Item{{Categoria: "ferramentas", Nome: "herdr", Estado: "ok"}},
	})
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, []capturaMedicao{depoisBase[0], {Comando: "orq despacho preflight", Stdout: string(preSemSnap), ExitCode: 0}}, snapValido); err == nil {
		t.Fatalf("deveria rejeitar preflight sem evidência de leitura de snapshot Herdr")
	}
	if err := validarEquivalenciaMedicaoC9(baseBin, 15, "", antesBase, fx.depois(2), snapValido); err == nil || !strings.Contains(err.Error(), "3 panes servidos") {
		t.Fatalf("deveria rejeitar contagem de panes do pré-voo divergente do Herdr servido, veio: %v", err)
	}
}

// TestEquivalenciaC9AlvosR7 registra as regressões do S5 da R6 (coordenador wA:p10 aceito por
// prefixo de wA:p1; worker working no cache e done ao vivo) e aplica o mesmo critério estruturado
// a coordenador e executor, com ID simples e referência formatada, nos dois lados.
func TestEquivalenciaC9AlvosR7(t *testing.T) {
	const baseBin, baseCommit = "/tmp/orq-v15", "3e3c44b64a1025f3879fb9ee3db88e8bed235761"
	com := func(base entradaHerdrC9, mudar func(*entradaHerdrC9)) entradaHerdrC9 {
		mudar(&base)
		return base
	}
	snap := func(panes ...entradaHerdrC9) string { return herdrSnapC9(panes, agentsC9(panes[:2]...), false) }
	snapValido := snap(coordHerdrC9, execHerdrC9, outroHerdrC9)
	coordP10 := com(coordHerdrC9, func(e *entradaHerdrC9) { e.PaneID = "wA:p10" })
	coordWorking := com(coordHerdrC9, func(e *entradaHerdrC9) { e.AgentStatus = "working" })
	execDone := com(execHerdrC9, func(e *entradaHerdrC9) { e.AgentStatus = "done" })
	execSemRotulos := com(execHerdrC9, func(e *entradaHerdrC9) { e.Label, e.Name, e.TabID = "", "tg-901_executor", "" })

	casos := []struct {
		nome         string
		mudar        func(*fixtureC9)
		herdrBase    string
		herdrCand    string
		recusaContem []string // vazio: controle positivo
	}{
		// Controles positivos: mesmos fatos, com ID simples ou referência formatada para ambos os alvos.
		{nome: "positivo formatado", mudar: func(*fixtureC9) {}},
		{nome: "positivo coordenador ID simples", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("wA:p1") }},
		{nome: "positivo executor ID simples na base", mudar: func(f *fixtureC9) { f.BaseExecRef = "wA:p9C" }},
		{nome: "positivo coordenador ID simples na base", mudar: func(f *fixtureC9) { f.BaseCoordRef = "wA:p1" }},
		{nome: "positivo executor ID simples no contexto", mudar: func(f *fixtureC9) { f.CtxExecRef = ptrStr("wA:p9C") }},
		// Coordenador (estímulo coord da R6): wA:p10 na Central, Herdr só com wA:p1.
		{nome: "coord wA:p10 ID simples", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("wA:p10") }, recusaContem: []string{"perdeu alvo obrigatório coordenador wA:p10"}},
		{nome: "coord wA:p10 formatado", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("Assistente/coord-medicao (wA:p10)") }, recusaContem: []string{"perdeu alvo obrigatório coordenador wA:p10"}},
		{nome: "coord wA:p7 ID simples", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("wA:p7") }, recusaContem: []string{"coordenador wA:p7"}},
		{nome: "coord wA:p1 no contexto e só wA:p10 no Herdr", mudar: func(*fixtureC9) {}, herdrCand: snap(coordP10, execHerdrC9, outroHerdrC9), recusaContem: []string{"perdeu alvo obrigatório coordenador wA:p1 "}},
		{nome: "coord trocado para wA:p10 coerente só no candidato", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("Assistente/coord-medicao (wA:p10)") }, herdrCand: snap(coordP10, execHerdrC9, outroHerdrC9), recusaContem: []string{"base x candidato: coordenador com pane_id=\"wA:p1\" em base e \"wA:p10\""}},
		{nome: "coord wA:p10 na base com Herdr wA:p1", mudar: func(f *fixtureC9) { f.BaseCoordPane, f.BaseCoordRef = "wA:p10", "wA:p10" }, recusaContem: []string{"snapshot Herdr (base) perdeu alvo obrigatório coordenador wA:p10"}},
		{nome: "coord referência formatada com ID de outro pane", mudar: func(f *fixtureC9) { f.BaseCoordRef = "Assistente/coord-medicao (wA:p10)" }, recusaContem: []string{"aponta para wA:p10, mas o alvo é wA:p1"}},
		{nome: "coord rótulo divergente", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("Outro/coord-medicao (wA:p1)") }, recusaContem: []string{"diverge da derivada do Herdr servido \"Assistente/coord-medicao (wA:p1)\""}},
		{nome: "coord referência malformada", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("Assistente/coord-medicao (wA:p1") }, recusaContem: []string{"coordenador_pane", "evidência ambígua"}},
		{nome: "coord referência com sufixo", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("wA:p1 extra") }, recusaContem: []string{"evidência ambígua"}},
		{nome: "coord referência dupla", mudar: func(f *fixtureC9) { f.CtxCoordPane = ptrStr("Assistente/coord-medicao (wA:p1) (wA:p10)") }, recusaContem: []string{"wA:p10"}},
		{nome: "coord transição idle→working no candidato", mudar: func(*fixtureC9) {}, herdrCand: snap(coordWorking, execHerdrC9, outroHerdrC9), recusaContem: []string{"coordenador com status=\"idle\" em base e \"working\" em candidato"}},
		{nome: "coord status do cache da base divergente do Herdr da base", mudar: func(f *fixtureC9) { f.BaseCoordStatus = "working" }, recusaContem: []string{"base: coordenador com status=\"working\" em 'orq snapshot' e \"idle\" em Herdr servido"}},
		{nome: "coord nome do registro divergente", mudar: func(f *fixtureC9) { f.CtxCoordNome = "outro-coord" }, recusaContem: []string{"coordenador da onda \"coord-medicao\" na base e \"outro-coord\""}},
		{nome: "coord repetido no snapshot da base", mudar: func(f *fixtureC9) { f.BaseCoordRepetir = true }, recusaContem: []string{"repetido em 'orq snapshot'"}},
		// Executor (estímulo status da R6): working confirmado no cache e done ao vivo.
		{nome: "exec cache working e Herdr done", mudar: func(*fixtureC9) {}, herdrCand: snap(coordHerdrC9, execDone, outroHerdrC9), recusaContem: []string{"atividade \"working\" confirmada no contexto", "\"done\" no Herdr servido"}},
		{nome: "exec done coerente só no candidato", mudar: func(f *fixtureC9) { f.CtxExecStatus = ptrStr("done") }, herdrCand: snap(coordHerdrC9, execDone, outroHerdrC9), recusaContem: []string{"executor com status=\"working\" em base e \"done\" em candidato"}},
		{nome: "exec done em panes e working em agents", mudar: func(*fixtureC9) {}, herdrCand: herdrSnapC9([]entradaHerdrC9{coordHerdrC9, execDone, outroHerdrC9}, agentsC9(coordHerdrC9, execHerdrC9), false), recusaContem: []string{"agent_status=\"done\" em panes e \"working\" em agents"}},
		{nome: "exec cache da base working e Herdr da base done", mudar: func(*fixtureC9) {}, herdrBase: snap(coordHerdrC9, execDone, outroHerdrC9), recusaContem: []string{"base: executor com status=\"working\" em 'orq snapshot' e \"done\" em Herdr servido"}},
		{nome: "exec sem atividade confirmada", mudar: func(f *fixtureC9) { f.CtxConfirmada = false }, recusaContem: []string{"fatos essenciais"}},
		{nome: "exec atividade vencida", mudar: func(f *fixtureC9) { f.CtxVencido = true }, recusaContem: []string{"sem estado confirmado e vigente"}},
		{nome: "exec sem status no contexto", mudar: func(f *fixtureC9) { f.CtxExecStatus = nil }, recusaContem: []string{"sem estado confirmado e vigente"}},
		{nome: "exec referência com ID de outro pane", mudar: func(f *fixtureC9) { f.CtxExecRef = ptrStr("Assistente/TG-901_Executor (wA:p9)") }, recusaContem: []string{"aponta para wA:p9, mas o alvo é wA:p9C"}},
		{nome: "exec ID por prefixo", mudar: func(f *fixtureC9) { f.CtxExecPane, f.CtxExecRef = ptrStr("wA:p9"), ptrStr("wA:p9") }, recusaContem: []string{"perdeu alvo obrigatório executor wA:p9 "}},
		{nome: "exec sem referência", mudar: func(f *fixtureC9) { f.CtxExecRef = nil }, recusaContem: []string{"sem referência no contexto"}},
		{nome: "exec pane divergente entre onda ver e snapshot da base", mudar: func(f *fixtureC9) { f.BaseOndaVerPane = "wA:p9" }, recusaContem: []string{"pane wA:p9 em 'orq onda ver' e wA:p9C em 'orq snapshot'"}},
		{nome: "exec rótulos ausentes no candidato", mudar: func(*fixtureC9) {}, herdrCand: snap(coordHerdrC9, execSemRotulos, outroHerdrC9), recusaContem: []string{"diverge da derivada do Herdr servido \"Assistente/tg-901_executor (wA:p9C)\""}},
		{nome: "exec sem vínculo em agents", mudar: func(*fixtureC9) {}, herdrCand: herdrSnapC9([]entradaHerdrC9{coordHerdrC9, execHerdrC9, outroHerdrC9}, agentsC9(coordHerdrC9), false), recusaContem: []string{"executor wA:p9C sem vínculo em agents"}},
		{nome: "exec workspace divergente em agents", mudar: func(*fixtureC9) {}, herdrCand: herdrSnapC9([]entradaHerdrC9{coordHerdrC9, execHerdrC9, outroHerdrC9}, agentsC9(coordHerdrC9, com(execHerdrC9, func(e *entradaHerdrC9) { e.WorkspaceID = "w2" })), false), recusaContem: []string{"workspace_id=\"wA\" em panes e \"w2\" em agents"}},
		{nome: "exec harness trocado nos dois lados do candidato", mudar: func(*fixtureC9) {}, herdrCand: snap(coordHerdrC9, com(execHerdrC9, func(e *entradaHerdrC9) { e.Agent = "claude" }), outroHerdrC9), recusaContem: []string{"executor com harness=\"agy\" em base e \"claude\" em candidato"}},
		{nome: "exec pane duplicado", mudar: func(*fixtureC9) {}, herdrCand: snap(coordHerdrC9, execHerdrC9, execDone), recusaContem: []string{"pane_id wA:p9C repetido em panes"}},
		{nome: "exec sem name", mudar: func(*fixtureC9) {}, herdrCand: snap(coordHerdrC9, com(execHerdrC9, func(e *entradaHerdrC9) { e.Name = "" }), outroHerdrC9), recusaContem: []string{"evidência insuficiente"}},
		{nome: "coord e exec no mesmo pane", mudar: func(f *fixtureC9) { f.CtxExecPane, f.CtxExecRef = ptrStr("wA:p1"), ptrStr("wA:p1") }, recusaContem: []string{"mesmo pane wA:p1"}},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			f := fixtureC9Valida()
			c.mudar(&f)
			hb, hc := c.herdrBase, c.herdrCand
			if hb == "" {
				hb = snapValido
			}
			if hc == "" {
				hc = snapValido
			}
			eq, err := equivalenciaMedicaoC9(baseBin, 15, baseCommit, f.antes(hb), f.depois(3), hc)
			if len(c.recusaContem) == 0 {
				if err != nil {
					t.Fatalf("controle positivo recusado: %v", err)
				}
				if eq.Base.Coord != eq.Candidato.Coord || eq.Base.Executor != eq.Candidato.Executor || eq.Base.Coord.PaneID != "wA:p1" || eq.Base.Executor.PaneID != "wA:p9C" {
					t.Fatalf("controle positivo com fatos inesperados: %+v", eq)
				}
				return
			}
			if err == nil {
				t.Fatalf("deveria recusar a equivalência; fatos aceitos: %+v", eq)
			}
			for _, s := range c.recusaContem {
				if !strings.Contains(err.Error(), s) {
					t.Fatalf("recusa pelo motivo errado: queria %q em %q", s, err.Error())
				}
			}
		})
	}
}

// TestEquivalenciaC9FatosR8 registra as regressões do S5 da R7 (fase e papel do candidato
// divergentes aceitos porque só os alvos do Herdr eram comparados) e confere cada fonte de US
// contra o cenário esperado: fase, papel, rodada, ciclo, pane, dependências, pendências, despacho
// previsto, reserva, autorização e cardinalidade, alterados numa fonte só ou em todas.
func TestEquivalenciaC9FatosR8(t *testing.T) {
	const baseBin, baseCommit = "/tmp/orq-v15", "3e3c44b64a1025f3879fb9ee3db88e8bed235761"
	type ausente struct{}
	em := func(chave, campo string, v any) func([]map[string]any) []map[string]any {
		return func(us []map[string]any) []map[string]any {
			for _, u := range us {
				if u["chave"] == chave || u["chave_us"] == chave && u["estado"] == "ativa" {
					if _, apagar := v.(ausente); apagar {
						delete(u, campo)
					} else {
						u[campo] = v
					}
				}
			}
			return us
		}
	}
	varios := func(fs ...func([]map[string]any) []map[string]any) func([]map[string]any) []map[string]any {
		return func(us []map[string]any) []map[string]any {
			for _, f := range fs {
				us = f(us)
			}
			return us
		}
	}
	inverter := func(us []map[string]any) []map[string]any {
		for i, j := 0, len(us)-1; i < j; i, j = i+1, j-1 {
			us[i], us[j] = us[j], us[i]
		}
		return us
	}
	duplicar901 := func(us []map[string]any) []map[string]any { return append(us, us[0]) }
	tirar902 := func(us []map[string]any) []map[string]any { return us[:1] }
	extra903 := func(us []map[string]any) []map[string]any {
		return append(us, map[string]any{"chave": "orq/903", "status": "wait", "ciclo": 1, "depende_de": []string{}, "pendencias": []any{}})
	}
	ctxUS := func(mudar func(u *central.USContexto)) func(*central.ContextoOnda) {
		return func(c *central.ContextoOnda) { mudar(&c.US[0]) }
	}
	papelRev := ptrStr("revisao")
	dois := 2
	// estímulos phase e initrole da R7, como o candidato os devolveu (conferência indeterminada).
	phase := ctxUS(func(u *central.USContexto) {
		u.Status, u.Agente.Papel, u.Agente.Conferencia, u.Agente.ModeloObservado, u.Agente.EsforcoObservado = "rev", papelRev, "indeterminado", nil, nil
	})
	initrole := ctxUS(func(u *central.USContexto) {
		u.Agente.Papel, u.Agente.Conferencia, u.Agente.ModeloObservado, u.Agente.EsforcoObservado = papelRev, "indeterminado", nil, nil
	})
	todosBase := func(f *fixtureC9, campo string, v any) {
		f.MudarOndaVer, f.MudarSnapshot = em("orq/901", campo, v), em("orq/901", campo, v)
	}
	snapValido := herdrSnapC9([]entradaHerdrC9{coordHerdrC9, execHerdrC9, outroHerdrC9}, agentsC9(coordHerdrC9, execHerdrC9), false)
	casos := []struct {
		nome         string
		mudar        func(*fixtureC9)
		herdrBase    string
		herdrCand    string
		recusaContem []string
	}{
		{nome: "positivo nominal", mudar: func(*fixtureC9) {}},
		{nome: "positivo listas de US e reservas invertidas", mudar: func(f *fixtureC9) {
			f.MudarOndaVer, f.MudarSnapshot, f.MudarReservas = inverter, inverter, inverter
			f.MudarContexto = func(c *central.ContextoOnda) {} // ordem do contexto é conferida pelo controle essencial
		}},
		// Estímulos da R7.
		{nome: "phase candidato rev e revisao", mudar: func(f *fixtureC9) { f.MudarContexto = phase }, recusaContem: []string{"base x candidato: orq/901 com status=\"exec\" em 'orq onda ver' e \"rev\" em 'orq onda contexto'"}},
		{nome: "initrole candidato exec e revisao", mudar: func(f *fixtureC9) { f.MudarContexto = initrole }, recusaContem: []string{"base x candidato: orq/901 com papel=\"implementacao\" em 'orq onda ver' e \"revisao\" em 'orq onda contexto'"}},
		// Fase alterada numa fonte só.
		{nome: "fase só em onda ver", mudar: func(f *fixtureC9) { f.MudarOndaVer = em("orq/901", "status", "rev") }, recusaContem: []string{"base: orq/901 com status=\"rev\" em 'orq onda ver' e \"exec\" em 'orq snapshot'"}},
		{nome: "fase só em snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = em("orq/901", "status", "rev") }, recusaContem: []string{"base: orq/901 com status=\"exec\" em 'orq onda ver' e \"rev\" em 'orq snapshot'"}},
		{nome: "fase só no contexto", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Status = "rev" }) }, recusaContem: []string{"status=\"exec\" em 'orq onda ver' e \"rev\" em 'orq onda contexto'"}},
		// Papel alterado numa fonte só.
		{nome: "papel só em onda ver", mudar: func(f *fixtureC9) { f.MudarOndaVer = em("orq/901", "papel", "revisao") }, recusaContem: []string{"base: orq/901 com papel=\"revisao\" em 'orq onda ver' e \"implementacao\" em 'orq snapshot'"}},
		{nome: "papel só em snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = em("orq/901", "papel", "revisao") }, recusaContem: []string{"base: orq/901 com papel=\"implementacao\" em 'orq onda ver' e \"revisao\" em 'orq snapshot'"}},
		{nome: "papel só no contexto", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.Papel = papelRev }) }, recusaContem: []string{"papel=\"implementacao\" em 'orq onda ver' e \"revisao\" em 'orq onda contexto'"}},
		{nome: "papel só na reserva da base", mudar: func(f *fixtureC9) {
			f.MudarReservas = varios(em("orq/901", "papel", "revisao"), em("orq/901", "papel_atual", "revisao"))
		}, recusaContem: []string{"base: orq/901 com papel=\"implementacao\" em 'orq onda ver' e \"revisao\" em 'orq reserva listar'"}},
		{nome: "papel previsto e atual divergentes na reserva", mudar: func(f *fixtureC9) { f.MudarReservas = em("orq/901", "papel_atual", "revisao") }, recusaContem: []string{"papel previsto \"implementacao\" e papel atual \"revisao\""}},
		// Rodada, ciclo e demais fatos numa fonte só.
		{nome: "rodada só no contexto", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Rodada = &dois }) }, recusaContem: []string{"rodada=\"1\" em 'orq onda ver' e \"2\" em 'orq onda contexto'"}},
		{nome: "rodada só em snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = em("orq/901", "rodada", 2) }, recusaContem: []string{"rodada=\"1\" em 'orq onda ver' e \"2\" em 'orq snapshot'"}},
		{nome: "ciclo da base fora do cenário", mudar: func(f *fixtureC9) { todosBase(f, "ciclo", 2) }, recusaContem: []string{"cenário: orq/901 com ciclo=\"2\" em 'orq onda ver', esperado \"1\""}},
		{nome: "ciclo do candidato fora do cenário", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Ciclo = 1 }) }, recusaContem: []string{"cenário: orq/901 com ciclo=\"1\" em 'orq onda contexto', esperado \"2\""}},
		{nome: "dependência perdida no snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = em("orq/902", "depende_de", []string{}) }, recusaContem: []string{"orq/902 com depende_de=\"orq/901\" em 'orq onda ver' e \"\" em 'orq snapshot'"}},
		{nome: "pendência fechada em onda ver", mudar: func(f *fixtureC9) {
			f.MudarOndaVer = em("orq/901", "pendencias", []any{map[string]any{"aberta": false}})
		}, recusaContem: []string{"pendencias_abertas=\"0\" em 'orq onda ver'"}},
		{nome: "US em espera com agente no contexto", mudar: func(f *fixtureC9) {
			f.MudarContexto = func(c *central.ContextoOnda) { c.US[1].Agente.PaneID = ptrStr("w2:p1") }
		}, recusaContem: []string{"orq/902 com pane=\"\" em 'orq onda ver' e \"w2:p1\" em 'orq onda contexto'"}},
		{nome: "modelo escolhido e do executor divergentes na base", mudar: func(f *fixtureC9) { f.MudarSnapshot = em("orq/901", "modelo_executor", "outro") }, recusaContem: []string{"evidência conflitante"}},
		{nome: "modelo escolhido divergente no contexto", mudar: func(f *fixtureC9) {
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.ModeloEscolhido = ptrStr("claude-opus") })
		}, recusaContem: []string{"modelo=\"gemini-4-neon-medium\" em 'orq onda ver' e \"claude-opus\" em 'orq onda contexto'"}},
		{nome: "autorização só no contexto", mudar: func(f *fixtureC9) { f.MudarContexto = func(c *central.ContextoOnda) { c.Onda.Ordem = "estrita" } }, recusaContem: []string{"autorização/ordem \"mr-pronta\"/\"livre\" em 'orq onda ver' e \"mr-pronta\"/\"estrita\" em 'orq onda contexto'"}},
		// Despacho previsto: evidência exclusiva do candidato.
		{nome: "despacho indeterminado no candidato", mudar: func(f *fixtureC9) {
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.Conferencia = "indeterminado" })
		}, recusaContem: []string{"sem evidência do despacho previsto"}},
		{nome: "despacho sem modelo observado", mudar: func(f *fixtureC9) {
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.ModeloObservado = nil })
		}, recusaContem: []string{"sem evidência do despacho previsto"}},
		{nome: "despacho sem id", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.DespachoID = nil }) }, recusaContem: []string{"sem evidência do despacho previsto"}},
		{nome: "reserva ausente no candidato", mudar: func(f *fixtureC9) {
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Reservas.Agente.Estado = "liberada" })
		}, recusaContem: []string{"reserva_classe=\"executor\" em 'orq reserva listar' e \"\" em 'orq onda contexto'"}},
		{nome: "reserva ausente na base", mudar: func(f *fixtureC9) { f.MudarReservas = em("orq/901", "estado", "liberada") }, recusaContem: []string{"ausente em 'orq reserva listar'"}},
		{nome: "reserva ativa indevida na US em espera", mudar: func(f *fixtureC9) {
			f.MudarReservas = func(rs []map[string]any) []map[string]any {
				return append(rs, map[string]any{"id": 3, "onda_id": 1, "chave_us": "orq/902", "classe": "executor", "papel": nil, "papel_atual": nil, "estado": "ativa"})
			}
		}, recusaContem: []string{"orq/902 com reserva_classe=\"executor\" em 'orq reserva listar' e \"\" em 'orq onda contexto'"}},
		// Ausência e cardinalidade.
		{nome: "papel ausente em onda ver", mudar: func(f *fixtureC9) { f.MudarOndaVer = em("orq/901", "papel", ausente{}) }, recusaContem: []string{"papel=\"\" em 'orq onda ver' e \"implementacao\" em 'orq snapshot'"}},
		{nome: "papel ausente no contexto", mudar: func(f *fixtureC9) { f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.Papel = nil }) }, recusaContem: []string{"papel=\"implementacao\" em 'orq onda ver' e \"\" em 'orq onda contexto'"}},
		{nome: "US em espera ausente no snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = tirar902 }, recusaContem: []string{"US orq/902 presente só em 'orq onda ver'"}},
		{nome: "US repetida no snapshot", mudar: func(f *fixtureC9) { f.MudarSnapshot = duplicar901 }, recusaContem: []string{"orq/901 repetida"}},
		{nome: "mesma onda nos dois lados", mudar: func(f *fixtureC9) { f.MudarContexto = func(c *central.ContextoOnda) { c.Onda.ID = 1 } }, recusaContem: []string{"ondas de ensaio não isoladas"}},
		// Desvios comuns aos dois lados: as fontes concordam entre si, mas não com o cenário.
		{nome: "fase rev em todas as fontes", mudar: func(f *fixtureC9) {
			todosBase(f, "status", "rev")
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Status = "rev" })
		}, recusaContem: []string{"cenário: orq/901 com status=\"rev\" em 'orq onda ver', esperado \"exec\": desvio do cenário esperado"}},
		{nome: "papel revisao em todas as fontes", mudar: func(f *fixtureC9) {
			todosBase(f, "papel", "revisao")
			f.MudarReservas = varios(em("orq/901", "papel", "revisao"), em("orq/901", "papel_atual", "revisao"))
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.Papel = papelRev })
		}, recusaContem: []string{"cenário: orq/901 com papel=\"revisao\" em 'orq onda ver', esperado \"implementacao\""}},
		{nome: "rodada 2 em todas as fontes", mudar: func(f *fixtureC9) {
			todosBase(f, "rodada", 2)
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Rodada = &dois })
		}, recusaContem: []string{"cenário: orq/901 com rodada=\"2\" em 'orq onda ver', esperado \"1\""}},
		{nome: "papel ausente em todas as fontes", mudar: func(f *fixtureC9) {
			todosBase(f, "papel", ausente{})
			f.MudarReservas = varios(em("orq/901", "papel", ausente{}), em("orq/901", "papel_atual", ausente{}))
			f.MudarContexto = ctxUS(func(u *central.USContexto) { u.Agente.Papel = nil })
		}, recusaContem: []string{"cenário: orq/901 sem papel em 'orq onda ver', esperado \"implementacao\": evidência insuficiente"}},
		{nome: "US extra em todas as fontes da base", mudar: func(f *fixtureC9) { f.MudarOndaVer, f.MudarSnapshot = extra903, extra903 }, recusaContem: []string{"US orq/903 presente só em 'orq onda ver'"}},
		{nome: "modelo previsto trocado em todas as fontes", mudar: func(f *fixtureC9) {
			todosBase(f, "modelo", "claude-opus")
			f.MudarOndaVer = varios(em("orq/901", "modelo", "claude-opus"), em("orq/901", "modelo_executor", "claude-opus"))
			f.MudarSnapshot = f.MudarOndaVer
			f.MudarContexto = ctxUS(func(u *central.USContexto) {
				u.Agente.ModeloEscolhido, u.Agente.ModeloObservado = ptrStr("claude-opus"), ptrStr("claude-opus")
			})
		}, recusaContem: []string{"cenário: orq/901 com modelo=\"claude-opus\" em 'orq onda ver', esperado \"gemini-4-neon-medium\""}},
		{nome: "coordenador wA:p10 coerente nos dois lados", mudar: func(f *fixtureC9) {
			f.BaseCoordPane, f.BaseCoordRef = "wA:p10", "Assistente/coord-medicao (wA:p10)"
			f.CtxCoordPane = ptrStr("Assistente/coord-medicao (wA:p10)")
		}, herdrBase: "p10", herdrCand: "p10", recusaContem: []string{"cenário: coordenador com pane_id=\"wA:p1\" em cenário e \"wA:p10\" em base e candidato"}},
		{nome: "executor done coerente nos dois lados", mudar: func(f *fixtureC9) {
			f.BaseExecStatus, f.CtxExecStatus = "done", ptrStr("done")
		}, herdrBase: "done", herdrCand: "done", recusaContem: []string{"cenário: executor com status=\"working\" em cenário e \"done\" em base e candidato"}},
	}
	coordP10 := coordHerdrC9
	coordP10.PaneID = "wA:p10"
	execDone := execHerdrC9
	execDone.AgentStatus = "done"
	variantes := map[string]string{
		"":     snapValido,
		"p10":  herdrSnapC9([]entradaHerdrC9{coordP10, execHerdrC9, outroHerdrC9}, agentsC9(coordP10, execHerdrC9), false),
		"done": herdrSnapC9([]entradaHerdrC9{coordHerdrC9, execDone, outroHerdrC9}, agentsC9(coordHerdrC9, execDone), false),
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			f := fixtureC9Valida()
			c.mudar(&f)
			eq, err := equivalenciaMedicaoC9(baseBin, 15, baseCommit, f.antes(variantes[c.herdrBase]), f.depois(3), variantes[c.herdrCand])
			if len(c.recusaContem) == 0 {
				if err != nil {
					t.Fatalf("controle positivo recusado: %v", err)
				}
				if eq.FatosUS.Despacho != "conferido" || len(eq.FatosUS.Contexto.US) != 2 || eq.FatosUS.OndaBase == eq.FatosUS.OndaCandid {
					t.Fatalf("controle positivo sem fatos de US registrados: %+v", eq.FatosUS)
				}
				return
			}
			if err == nil {
				t.Fatalf("deveria recusar a equivalência; fatos aceitos: %+v", eq.FatosUS)
			}
			for _, s := range c.recusaContem {
				if !strings.Contains(err.Error(), s) {
					t.Fatalf("recusa pelo motivo errado: queria %q em %q", s, err.Error())
				}
			}
		})
	}
}

func TestPaneDaReferenciaC9(t *testing.T) {
	for _, c := range []struct{ ref, id, rotulo string }{
		{"wA:p1", "wA:p1", ""},
		{"wA:p10", "wA:p10", ""},
		{"Assistente/coord-medicao (wA:p1)", "wA:p1", "Assistente/coord-medicao"},
		{"Assistente/coord (x) (wA:p10)", "wA:p10", "Assistente/coord (x)"},
		{"coord-medicao (wA:p1)", "wA:p1", "coord-medicao"},
	} {
		id, rot, err := paneDaReferenciaC9(c.ref)
		if err != nil || id != c.id || rot != c.rotulo {
			t.Errorf("%q: id=%q rotulo=%q err=%v; queria %q %q", c.ref, id, rot, err, c.id, c.rotulo)
		}
	}
	for _, ref := range []string{"", " wA:p1", "wA:p1 ", "wA:p1 extra", "(wA:p1)", "Assistente (wA:p1", "Assistente ()", "Assistente (wA p1)", " (wA:p1)"} {
		if id, _, err := paneDaReferenciaC9(ref); err == nil {
			t.Errorf("%q deveria ser recusada, veio id=%q", ref, id)
		}
	}
}

func ptrStr(s string) *string { return &s }

// TestMedicaoComparavelAntesDepois147C9 executa a medição comparável S5 entre o binário real
// da base 3e3c44b6 (ORQ_TEST_BIN_V15) e o candidato atual, usando o mesmo canal (stdout),
// a mesma fonte Herdr real (subprocesso) e validação estrita de equivalência.
func TestMedicaoComparavelAntesDepois147C9(t *testing.T) {
	binBase := strings.TrimSpace(orqMedicaoBinBase)
	if binBase == "" {
		if orqMedicaoExigirBin == "1" {
			t.Fatalf("ORQ_TEST_BIN_V15 obrigatória não definida (nunca substituir base pelo candidato)")
		}
		t.Skip("defina ORQ_TEST_BIN_V15 com o binário real da base 3e3c44b6 para executar a medição C9")
	}
	// S5: provar a versão/API real do binário base antes de medir (nunca aceitar candidato API 16/17 como base v15!).
	verOut, errVer := exec.Command(binBase, "--output", "json", "version").CombinedOutput()
	if errVer != nil {
		t.Fatalf("S5: não foi possível consultar versão do binário base %s: %v (%s)", binBase, errVer, string(verOut))
	}
	var baseInfo struct {
		API    int    `json:"api"`
		Commit string `json:"commit"`
		Schema int    `json:"schema"`
	}
	if err := json.Unmarshal(verOut, &baseInfo); err != nil {
		t.Fatalf("S5: saída version do binário base inválida: %v (%s)", err, string(verOut))
	}
	if err := validarVersaoBaseC9(baseInfo.API, baseInfo.Commit); err != nil {
		t.Fatalf("S5: %v (saída=%s)", err, string(verOut))
	}
	baseBytes, errReadBin := os.ReadFile(binBase)
	if errReadBin != nil {
		t.Fatalf("S5: ler binário base para hash: %v", errReadBin)
	}
	baseSum := sha256.Sum256(baseBytes)
	baseSHA256 := hex.EncodeToString(baseSum[:])

	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, _ := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-medicao-147-r3")
	if err != nil {
		t.Fatal(err)
	}
	maq := central.MaquinaLocal{Chave: "55555555555555555555555555555555", Hostname: "maq-medicao-r3"}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), maq)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-medicao", Pane: "wA:p1", Workspace: "wA", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot oficial result.snapshot (arrays) servido por um binário `herdr` falso real para AMBOS os lados.
	panesCache := map[string]central.PaneHerdr{
		"wA:p1":  {Status: "idle", Agente: "codex", Nome: "coord-medicao", Rotulo: "coord-medicao", WorkspaceID: "wA", TabID: "wA:t1"},
		"wA:p9C": {Status: "working", Agente: "agy", Nome: "tg-901_executor", Rotulo: "TG-901_Executor", WorkspaceID: "wA", TabID: "wA:t2"},
	}
	wssCache := map[string]central.WorkspaceHerdr{"wA": {Rotulo: "Assistente"}}
	panesArr := []map[string]any{
		{"pane_id": "wA:p1", "workspace_id": "wA", "tab_id": "wA:t1", "agent": "codex", "agent_status": "idle", "name": "coord-medicao", "label": "coord-medicao"},
		{"pane_id": "wA:p9C", "workspace_id": "wA", "tab_id": "wA:t2", "agent": "agy", "agent_status": "working", "name": "tg-901_executor", "label": "TG-901_Executor"},
	}
	agentsArr := append([]map[string]any(nil), panesArr...)
	for i := 1; i <= 18; i++ {
		ws := fmt.Sprintf("w%d", i%4+1)
		wssCache[ws] = central.WorkspaceHerdr{Rotulo: fmt.Sprintf("Projeto-%d", i%4+1)}
		pid := fmt.Sprintf("%s:p%d", ws, i)
		panesCache[pid] = central.PaneHerdr{Status: "idle", Agente: "claude", Nome: fmt.Sprintf("worker-%d", i), Rotulo: fmt.Sprintf("TG-%d", 100+i), WorkspaceID: ws}
		panesArr = append(panesArr, map[string]any{"pane_id": pid, "workspace_id": ws, "agent": "claude", "agent_status": "idle", "name": fmt.Sprintf("worker-%d", i), "label": fmt.Sprintf("TG-%d", 100+i)})
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panesCache, Workspaces: wssCache}, nil); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	herdrSnapBytes, _ := json.Marshal(map[string]any{
		"id": "cli:api:snapshot",
		"result": map[string]any{
			"snapshot": map[string]any{
				"panes":      panesArr,
				"agents":     agentsArr,
				"workspaces": []map[string]any{{"workspace_id": "wA", "label": "Assistente"}},
				"tabs":       []map[string]any{{"tab_id": "wA:t1", "label": "coord"}, {"tab_id": "wA:t2", "label": "workers"}},
			},
		},
	})
	snapFile := filepath.Join(tmp, "herdr_snapshot.json")
	herdrCaptureFile := filepath.Join(tmp, "herdr_last_served.json")
	_ = os.WriteFile(snapFile, herdrSnapBytes, 0o600)
	herdrBin := filepath.Join(tmp, "herdr")
	// O Herdr falso grava em herdrCaptureFile uma cópia byte-a-byte exata do snapshot efetivamente
	// servido naquela invocação (via tee), sem acrescentar chamadas do coordenador nem alterar stdout.
	_ = os.WriteFile(herdrBin, []byte("#!/bin/sh\ncase \"$1 $2\" in\n  \"--version \"*) echo \"herdr 0.9.3\" ;;\n  \"api snapshot\") cat \""+snapFile+"\" | tee \""+herdrCaptureFile+"\" ;;\n  *) exit 99 ;;\nesac\n"), 0o755)

	criarOndaEquivalente := func(nome string, chaveRes string, abrirPend bool, forcarCiclo bool, ciclo int) (central.Onda, central.Reserva) {
		t.Helper()
		o, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
			Titulo: "Onda medição " + nome, Nome: nome, Ate: "mr-pronta", Ordem: "livre",
			US:   []refs.US{{Projeto: "orq", Ref: 901}, {Projeto: "orq", Ref: 902}},
			Deps: [][2]refs.US{{{Projeto: "orq", Ref: 902}, {Projeto: "orq", Ref: 901}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		u1 := refs.US{Projeto: "orq", Ref: 901}
		pane := "wA:p9C"
		papel := "implementacao"
		modExec, modRev := "gemini-4-neon-medium", "gpt-6.3-astra"
		famExec, famRev := "gemini", "gpt"
		esf := "medium"
		rod := 1
		if _, _, err := st.AtualizarStatus(ctxAna, &coord, u1, central.MudancaStatus{
			Status: "exec", Pane: &pane, Papel: &papel, Rodada: &rod, Modelo: &modExec, Esforco: &esf, Forcar: forcarCiclo,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.AdicionarMR(ctxAna, &coord, u1, "https://github.com/BasisTI/orq/pull/901"); err != nil {
			t.Fatal(err)
		}
		if abrirPend {
			if _, err := st.AbrirPendencia(ctxAna, &coord, u1, "decisao", "Confirmar escopo", pane); err != nil {
				t.Fatal(err)
			}
		}
		// Qualidade controlada por fixture sintética (diferenciada de revisão humana real no relatório).
		rsvRev, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseRevisor, Papel: "revisao", Dono: coord.Nome, ChaveIdempotente: chaveRes + "-rev", TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		sha1 := "1111111111111111111111111111111111111111"
		contratoRev := central.ContratoDespacho{
			VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
			HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-901",
			Papel: "revisao", Rodada: 1, SHA: sha1, ExecutorFamilia: &famExec, ExecutorFamilias: []string{famExec},
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"revisao-padrao"}, ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "revisao-padrao", Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev},
		}
		if _, err := st.RenovarReserva(ctxAna, &coord, central.PedidoRenovacao{ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, PaneID: &pane}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.AlvoDespacho{}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coord, rsvRev.ID, contratoRev, central.IdentidadeObservada{
			PaneID: pane, Harness: "codex", Modelo: modRev, Esforco: esf, Familia: famRev,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarRevisao(ctxAna, &coord, u1, central.NovaRevisao{
			Ciclo: &ciclo, Rodada: 1, ReservaID: &rsvRev.ID, Geracao: &rsvRev.Geracao,
			SHA: &sha1, Resultado: "aprovada", Modelo: &modRev, Esforco: &esf, Familia: &famRev, Achados: &central.AchadosRevisao{},
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond)
		if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
			ID: rsvRev.ID, Dono: coord.Nome, Geracao: rsvRev.Geracao, Motivo: "fim-rev-setup",
			PaneVerificado: &central.PaneVerificado{PaneID: pane, Status: "done", Geracao: rsvRev.Geracao, VerificadoEm: time.Now().UTC().Format(time.RFC3339)},
		}); err != nil {
			t.Fatal(err)
		}
		rsv, err := st.ReservarCapacidade(ctxAna, &coord, central.PedidoReserva{
			OndaID: o.ID, US: &u1, Classe: central.ClasseExecutor, Papel: "implementacao", Dono: coord.Nome, ChaveIdempotente: chaveRes, TTLMS: 300_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		contratoExec := central.ContratoDespacho{
			VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
			HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Status:       "selecionado", Onda: fmt.Sprint(o.ID), Projeto: "orq", US: "TG-901",
			Papel: "implementacao", Rodada: 1, SHA: sha1,
			EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true},
			Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: modExec, Esforco: esf, Familia: famExec},
		}
		if _, err := st.RegistrarDespacho(ctxAna, &coord, rsv.ID, contratoExec, central.AlvoDespacho{}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RegistrarConferenciaDespacho(ctxAna, &coord, rsv.ID, contratoExec, central.IdentidadeObservada{
			PaneID: pane, Harness: "agy", Modelo: modExec, Esforco: esf, Familia: famExec,
		}); err != nil {
			t.Fatal(err)
		}
		return o, rsv
	}

	stateDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(stateDir, credencial.ArquivoMaquina), []byte(maq.Chave+"\n"), 0o600)
	envMap := map[string]string{
		api.VarServidor:            srvURL,
		credencial.VarTokenMaquina: tok.Token,
		"ORQ_STATE_DIR":            stateDir,
		"ORQ_HERDR_BIN":            herdrBin,
	}
	env := func(k string) string { return envMap[k] }

	// Mesmo canal (apenas stdout) tanto na base v15 quanto no candidato!
	rodarSubproc := func(label, bin string, args ...string) capturaMedicao {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			api.VarServidor + "=" + srvURL,
			credencial.VarTokenMaquina + "=" + tok.Token,
			"ORQ_STATE_DIR=" + stateDir,
			"ORQ_HERDR_BIN=" + herdrBin,
		}
		var out, errOut bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errOut
		err := cmd.Run()
		if err != nil {
			t.Fatalf("%s (%s %v) falhou: %v\nstderr=%s", label, bin, args, err, errOut.String())
		}
		s := out.String()
		return capturaMedicao{Comando: label, Stdout: s, Chars: utf8.RuneCountInString(s), Bytes: len(s), ExitCode: 0}
	}
	rodarCandidato := func(label string, args ...string) capturaMedicao {
		t.Helper()
		var out, errOut bytes.Buffer
		code := cli.Main(args, strings.NewReader(""), &out, &errOut, env, false)
		if code != output.ExitOK {
			t.Fatalf("candidato %s (%v) falhou (exit %d): stderr=%s", label, args, code, errOut.String())
		}
		s := out.String()
		return capturaMedicao{Comando: label, Stdout: s, Chars: utf8.RuneCountInString(s), Bytes: len(s), ExitCode: code}
	}

	// --- ONDA ANTES (base real v15 + subprocesso real herdr api snapshot) ---
	ondaAntes, rsvAntes := criarOndaEquivalente("med-r3-antes", "res-r3-antes", true, false, 1)
	saidasAntes := []capturaMedicao{
		rodarSubproc("orq onda ver", binBase, "onda", "ver", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq onda proxima", binBase, "onda", "proxima", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq pend list", binBase, "pend", "list", "--abertas", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq reserva listar", binBase, "reserva", "listar", "--onda", fmt.Sprint(ondaAntes.ID), "--output", "json"),
		rodarSubproc("orq snapshot", binBase, "snapshot", "--output", "json"),
		rodarSubproc("herdr api snapshot", herdrBin, "api", "snapshot"),
	}

	saidaDir := tmp
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		saidaDir = strings.TrimSpace(orqMedicaoSaidaDir)
		_ = os.MkdirAll(saidaDir, 0o755)
	}
	gerarLote := func(prefixo string, ciclo int, chamadas []capturaMedicao) (string, string) {
		t.Helper()
		t0 := time.Date(2026, 12, 18, 22, 10, 0, 0, time.UTC)
		var linhas []string
		for i, ch := range chamadas {
			ini := t0.Add(time.Duration(i*2) * time.Second).Format(time.RFC3339)
			fim := t0.Add(time.Duration(i*2+1) * time.Second).Format(time.RFC3339)
			id := fmt.Sprintf("%s-call-%d", prefixo, i+1)
			c1, _ := json.Marshal(map[string]any{
				"evento": "tool_call", "sessao_id": "sess-" + prefixo, "call_id": id, "turn_id": prefixo + "-t1",
				"inicio_em": ini, "ferramenta": "shell", "comando": ch.Comando,
				"fase": "despacho", "papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
				"us": "orq/901", "ciclo": ciclo, "rodada": 1,
			})
			c2, _ := json.Marshal(map[string]any{
				"evento": "tool_result", "sessao_id": "sess-" + prefixo, "call_id": id,
				"fim_em": fim, "exit_code": ch.ExitCode, "chars_saida": ch.Chars,
			})
			linhas = append(linhas, string(c1), string(c2))
		}
		jp := filepath.Join(saidaDir, prefixo+".jsonl")
		_ = os.WriteFile(jp, []byte(strings.Join(linhas, "\n")+"\n"), 0o600)
		man, _ := json.MarshalIndent(map[string]any{
			"janelas": []map[string]any{{
				"de":  t0.Add(-1 * time.Second).Format(time.RFC3339),
				"ate": t0.Add(time.Duration(len(chamadas)*2+10) * time.Second).Format(time.RFC3339),
				"us":  "orq/901", "ciclo": ciclo, "rodada": 1, "fase": "despacho",
				"papel": "coordenador", "modelo": "gpt-6.3-astra", "esforco": "medium",
			}},
		}, "", "  ")
		mp := filepath.Join(saidaDir, prefixo+".manifesto.json")
		_ = os.WriteFile(mp, man, 0o600)
		return jp, mp
	}

	jAntes, mAntes := gerarLote("antes", 1, saidasAntes)
	rodarCandidato("consumo importar antes", "consumo", "importar", "--onda", fmt.Sprint(ondaAntes.ID), "--arquivo", jAntes, "--harness", "canonico", "--manifesto", mAntes, "--output", "json")

	time.Sleep(1100 * time.Millisecond)
	if _, err := st.LiberarReserva(ctxAna, &coord, central.PedidoLiberacao{
		ID: rsvAntes.ID, Dono: coord.Nome, Geracao: rsvAntes.Geracao, Motivo: "fim-med-antes",
		PaneVerificado: &central.PaneVerificado{PaneID: "wA:p9C", Status: "done", Geracao: rsvAntes.Geracao, VerificadoEm: time.Now().UTC().Format(time.RFC3339)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctxAna, &coord, refs.US{Projeto: "orq", Ref: 901}, central.MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EncerrarOnda(ctxAna, coord.Nome, ondaAntes.ID); err != nil {
		t.Fatal(err)
	}

	// --- ONDA DEPOIS (candidato #147 com a MESMA fonte Herdr válida) ---
	ondaDepois, _ := criarOndaEquivalente("med-r3-depois", "res-r3-depois", false, true, 2)
	if _, err := st.PulsarMaquina(ctxAna); err != nil {
		t.Fatal(err)
	}
	if err := st.GravarCache(ctxAna, central.FonteHerdr, "", central.SessaoHerdr{Panes: panesCache, Workspaces: wssCache}, nil); err != nil {
		t.Fatal(err)
	}
	// Remove qualquer captura auxiliar anterior antes do candidato para impedir reuso caso a consulta falte!
	_ = os.Remove(herdrCaptureFile)
	saidasDepois := []capturaMedicao{
		rodarCandidato("orq onda contexto", "onda", "contexto", fmt.Sprint(ondaDepois.ID), "--output", "json"),
		rodarCandidato("orq despacho preflight", "despacho", "preflight", "--operacao", "reserva_capacidade", "--onda", fmt.Sprint(ondaDepois.ID), "--ttl", "5m", "--output", "json"),
	}
	herdrServidoDepoisBytes, _ := os.ReadFile(herdrCaptureFile)
	herdrServidoDepois := string(herdrServidoDepoisBytes)

	// Valida equivalência estrita dos fatos, dos dois alvos reais no Herdr servido a cada lado e da base v15 ANTES de importar/calcular (S5)!
	eqC9, errEq := equivalenciaMedicaoC9(binBase, baseInfo.API, baseInfo.Commit, saidasAntes, saidasDepois, herdrServidoDepois)
	if errEq != nil {
		t.Fatalf("S5 equivalência falhou: %v", errEq)
	}
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		salvarCapturas := func(sub string, xs []capturaMedicao) {
			dirCap := filepath.Join(saidaDir, sub)
			_ = os.MkdirAll(dirCap, 0o755)
			for i, c := range xs {
				slug := strings.NewReplacer(" ", "_", "/", "_").Replace(c.Comando)
				_ = os.WriteFile(filepath.Join(dirCap, fmt.Sprintf("%02d_%s.json", i+1, slug)), []byte(c.Stdout), 0o600)
			}
		}
		salvarCapturas("capturas-antes", saidasAntes)
		salvarCapturas("capturas-depois", saidasDepois)
		_ = os.WriteFile(filepath.Join(saidaDir, "capturas-depois", "herdr_snapshot_servido_aux.json"), []byte(herdrServidoDepois), 0o600)
		eqBytes, _ := json.MarshalIndent(eqC9, "", "  ")
		_ = os.WriteFile(filepath.Join(saidaDir, "equivalencia.json"), eqBytes, 0o600)
		provBytes, _ := json.MarshalIndent(map[string]any{
			"base_bin":                   binBase,
			"base_sha256":                baseSHA256,
			"base_api":                   baseInfo.API,
			"base_commit":                baseInfo.Commit,
			"candidato_api":              api.Versao,
			"operacoes_antes":            []string{"onda ver", "onda proxima", "pend list", "reserva listar", "snapshot", "herdr api snapshot"},
			"operacoes_depois":           []string{"onda contexto", "despacho preflight --operacao reserva_capacidade"},
			"us_fixture":                 []string{"orq/901", "orq/902"},
			"panes_alvo":                 []string{eqC9.Base.Coord.PaneID, eqC9.Base.Executor.PaneID},
			"fatos_equivalencia":         eqC9,
			"captura_auxiliar_contada":   false,
			"panes_total_herdr":          len(panesArr),
			"qualidade_simulada_fixture": true,
		}, "", "  ")
		_ = os.WriteFile(filepath.Join(saidaDir, "proveniencia.json"), provBytes, 0o600)
	}

	jDepois, mDepois := gerarLote("depois", 2, saidasDepois)
	rodarCandidato("consumo importar depois", "consumo", "importar", "--onda", fmt.Sprint(ondaDepois.ID), "--arquivo", jDepois, "--harness", "canonico", "--manifesto", mDepois, "--output", "json")

	capCmp := rodarCandidato("metricas consumo", "metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-onda", fmt.Sprint(ondaAntes.ID), "--fase", "despacho", "--output", "json")
	if strings.TrimSpace(orqMedicaoSaidaDir) != "" {
		_ = os.WriteFile(filepath.Join(saidaDir, "comparacao.json"), []byte(capCmp.Stdout), 0o600)
	}
	var envCmp struct {
		Atual      central.RelatorioConsumo  `json:"atual"`
		Base       central.RelatorioConsumo  `json:"base"`
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(capCmp.Stdout), &envCmp); err != nil {
		t.Fatalf("JSON metricas consumo inválido: %v", err)
	}
	if !envCmp.Comparacao.RecorteEquivalente || !envCmp.Comparacao.QualidadeAtual.QualidadeCompletaVerificav || !envCmp.Comparacao.QualidadeBase.QualidadeCompletaVerificav {
		t.Fatalf("S5: recorte e qualidade simulada deveriam ser equivalentes e verificáveis: %+v", envCmp.Comparacao)
	}
	var charsStatus, chamadasStatus, tokStatus string
	var charsVar, chamadasVar *float64
	for _, ind := range envCmp.Comparacao.Indicadores {
		switch ind.Indicador {
		case "chars_resposta_total":
			charsStatus, charsVar = ind.Status, ind.VariacaoPct
		case "invocacoes_coordenador":
			chamadasStatus, chamadasVar = ind.Status, ind.VariacaoPct
		case "tokens_entrada":
			tokStatus = ind.Status
		}
	}
	if charsStatus != "conclusiva" || charsVar == nil || chamadasStatus != "conclusiva" || chamadasVar == nil {
		t.Fatalf("S5: indicadores chars e chamadas devem ser conclusivos na Store: chars=%s chamadas=%s", charsStatus, chamadasStatus)
	}
	if tokStatus != "inconclusiva" {
		t.Fatalf("S5: tokens_entrada deve permanecer inconclusiva sem usage real: %s", tokStatus)
	}
	var bytesAntes, charsAntes, bytesDepois, charsDepois int
	for _, s := range saidasAntes {
		bytesAntes += s.Bytes
		charsAntes += s.Chars
	}
	for _, s := range saidasDepois {
		bytesDepois += s.Bytes
		charsDepois += s.Chars
	}
	t.Logf("MEDIÇÃO C9 R8 [base_real=%s(api=%d,commit=%s,sha256=%s), candidato_api=%d, us=2(orq/901,orq/902), panes_alvo=2/%d, canal=stdout, herdr=real, qualidade=simulada_fixture] recorte_equivalente=true | chars antes=%d (bytes=%d) depois=%d (bytes=%d) variacao_store=%.2f%% reducao=%.2f%% | chamadas antes=%d depois=%d variacao_store=%.2f%% reducao=%.2f%% | tokens=indisponiveis(status=%s,cobertura=%.0f%%)",
		binBase, baseInfo.API, baseInfo.Commit, baseSHA256[:12], api.Versao, len(panesArr), charsAntes, bytesAntes, charsDepois, bytesDepois, *charsVar, -*charsVar,
		len(saidasAntes), len(saidasDepois), *chamadasVar, -*chamadasVar, tokStatus, envCmp.Atual.Resumo.Tokens.CoberturaTokensPct)

	// Controle negativo na Store contra base histórica pendente.
	capNeg := rodarCandidato("metricas consumo negativo", "metricas", "consumo", "--onda", fmt.Sprint(ondaDepois.ID), "--comparar-base", "../../docs/eficiencia/linha-de-base-v1.json", "--base-id", "onda-436-despacho-inicial", "--fase", "despacho", "--output", "json")
	var envNeg struct {
		Comparacao central.ComparacaoConsumo `json:"comparacao"`
	}
	if err := json.Unmarshal([]byte(capNeg.Stdout), &envNeg); err != nil || envNeg.Comparacao.Status != "inconclusiva" {
		t.Fatalf("S5 controle negativo histórico deveria ser inconclusiva: %+v", envNeg.Comparacao)
	}
}
