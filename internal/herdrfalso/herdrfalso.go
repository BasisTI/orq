// Package herdrfalso é um herdr falso para os testes de orq central abrir: guarda a árvore de
// divisões de cada aba num JSON e responde aos comandos que o orq usa, com as regras do Herdr
// 0.9.3 que importam (pane split e pane move dividem o pane alvo, e sem alvo o primeiro da aba;
// pane move --new-tab tira o pane da árvore; a aba que fica vazia some; pane move dentro da
// mesma aba responde same_tab). Não entra no binário orq.
package herdrfalso

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	AreaLargura = 200
	AreaAltura  = 120
)

type No struct {
	Pane    string  `json:"pane,omitempty"`
	Direcao string  `json:"direcao,omitempty"` // right ou down
	Ratio   float64 `json:"ratio,omitempty"`
	A       *No     `json:"a,omitempty"`
	B       *No     `json:"b,omitempty"`
}

type Pane struct {
	Rotulo string   `json:"rotulo"`
	Argv   []string `json:"argv,omitempty"` // processo em primeiro plano; vazio é o shell
	// Status é o agent_status do agente do pane (idle, done, working, blocked); vazio, sem agente.
	// Nome é o nome do agente. Prompts são os textos que herdr agent prompt entregou.
	Status  string   `json:"status,omitempty"`
	Nome    string   `json:"nome,omitempty"`
	Prompts []string `json:"prompts,omitempty"`
	// Fixo: o prompt não muda o status (o agente fica parado), para os testes que não podem
	// mexer no estado enquanto um daemon de verdade o lê.
	Fixo bool `json:"fixo,omitempty"`
}

type Estado struct {
	Workspaces map[string]string `json:"workspaces"` // id → rótulo
	Abas       map[string]*No    `json:"abas"`       // aba → árvore
	AbaWS      map[string]string `json:"aba_ws"`
	// AbaRotulo é o rótulo de cada tab (sem entrada, a tab não tem nome), lido por api snapshot.
	AbaRotulo  map[string]string `json:"aba_rotulo,omitempty"`
	Panes      map[string]*Pane  `json:"panes"`
	ProxPane   int               `json:"prox_pane"`
	ProxAba    int               `json:"prox_aba"`
	TUINaoSobe bool              `json:"tui_nao_sobe"`
}

func (e *Estado) Salvar(dir string) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	// Atômico: arquivo temporário único no mesmo diretório evita corrida de escrita e garante
	// que leitores concorrentes sempre vejam um JSON completo.
	f, err := os.CreateTemp(dir, ".estado.json.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "estado.json")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Atualizar executa um ciclo ler-modificar-gravar sob trava exclusiva em dir.
// Se fn devolver erro, a mutação é descartada sem alterar estado.json e a trava é liberada.
func Atualizar(dir string, fn func(*Estado) error) error {
	destravar, err := travarEstado(dir)
	if err != nil {
		return err
	}
	defer destravar()
	e, err := Ler(dir)
	if err != nil {
		return err
	}
	if err := fn(e); err != nil {
		return err
	}
	return e.Salvar(dir)
}

func Ler(dir string) (*Estado, error) {
	e := &Estado{Workspaces: map[string]string{}, Abas: map[string]*No{}, AbaWS: map[string]string{}, Panes: map[string]*Pane{}, ProxPane: 1, ProxAba: 1}
	b, err := os.ReadFile(filepath.Join(dir, "estado.json"))
	if os.IsNotExist(err) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	return e, json.Unmarshal(b, e)
}

func (n *No) Folhas(out *[]string) {
	if n == nil {
		return
	}
	if n.Pane != "" {
		*out = append(*out, n.Pane)
		return
	}
	n.A.Folhas(out)
	n.B.Folhas(out)
}

// retirar tira a folha da árvore: o irmão ocupa o lugar do pai. Devolve a nova raiz.
func Retirar(n *No, pane string) *No {
	if n == nil {
		return nil
	}
	if n.Pane != "" {
		if n.Pane == pane {
			return nil
		}
		return n
	}
	a, b := Retirar(n.A, pane), Retirar(n.B, pane)
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	n.A, n.B = a, b
	return n
}

// dividir troca a folha alvo por uma divisão com o alvo em A e o novo em B.
func Dividir(n *No, alvo, novo, dir string, ratio float64) bool {
	if n.Pane != "" {
		if n.Pane != alvo {
			return false
		}
		a := &No{Pane: n.Pane}
		*n = No{Direcao: dir, Ratio: ratio, A: a, B: &No{Pane: novo}}
		return true
	}
	return Dividir(n.A, alvo, novo, dir, ratio) || Dividir(n.B, alvo, novo, dir, ratio)
}

func (e *Estado) AbaDe(pane string) string {
	for aba, raiz := range e.Abas {
		var fs []string
		raiz.Folhas(&fs)
		for _, f := range fs {
			if f == pane {
				return aba
			}
		}
	}
	return ""
}

type Ret struct{ X, Y, W, H int }

func (e *Estado) Rects(n *No, r Ret, panes map[string]Ret, splits *[]map[string]any) {
	if n.Pane != "" {
		panes[n.Pane] = r
		return
	}
	var ra, rb Ret
	if n.Direcao == "right" {
		w := int(float64(r.W)*n.Ratio + 0.5)
		ra, rb = Ret{r.X, r.Y, w, r.H}, Ret{r.X + w, r.Y, r.W - w, r.H}
	} else {
		h := int(float64(r.H)*n.Ratio + 0.5)
		ra, rb = Ret{r.X, r.Y, r.W, h}, Ret{r.X, r.Y + h, r.W, r.H - h}
	}
	*splits = append(*splits, map[string]any{"id": fmt.Sprintf("split_%d", len(*splits)), "direction": n.Direcao, "ratio": n.Ratio, "rect": rj(r)})
	e.Rects(n.A, ra, panes, splits)
	e.Rects(n.B, rb, panes, splits)
}

func rj(r Ret) map[string]int {
	return map[string]int{"x": r.X, "y": r.Y, "width": r.W, "height": r.H}
}

func (e *Estado) layout(aba string) map[string]any {
	panes := map[string]Ret{}
	splits := []map[string]any{}
	e.Rects(e.Abas[aba], Ret{0, 0, AreaLargura, AreaAltura}, panes, &splits)
	var ids []string
	e.Abas[aba].Folhas(&ids)
	lp := []map[string]any{}
	for _, id := range ids {
		lp = append(lp, map[string]any{"pane_id": id, "rect": rj(panes[id])})
	}
	return map[string]any{"tab_id": aba, "workspace_id": e.AbaWS[aba], "area": rj(Ret{0, 0, AreaLargura, AreaAltura}), "panes": lp, "splits": splits}
}

func (e *Estado) novoPane(ws string) string {
	e.ProxPane++
	return fmt.Sprintf("%s:p%d", ws, e.ProxPane)
}

func opcao(args []string, nome string) string {
	for i, a := range args {
		if a == nome && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// desaspar desfaz comandoShell: palavras entre aspas simples.
func desaspar(s string) []string {
	var ps []string
	var cur strings.Builder
	dentro := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\'' && !dentro:
			dentro = true
		case s[i] == '\'' && dentro:
			dentro = false
		case s[i] == '\\' && !dentro && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case s[i] == ' ' && !dentro:
			if cur.Len() > 0 {
				ps = append(ps, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(s[i])
		}
	}
	if cur.Len() > 0 {
		ps = append(ps, cur.String())
	}
	return ps
}

func ratioDe(args []string) float64 {
	if v := opcao(args, "--ratio"); v != "" {
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0.5
}

var errSemSalvar = errors.New("descartar mutacao sem salvar")

func acharAgente(e *Estado, alvo string) string {
	var id string
	for pid, p := range e.Panes {
		if p.Status != "" && (pid == alvo || p.Nome == alvo) {
			id = pid
		}
	}
	return id
}

// Main executa uma chamada do herdr falso, com o estado e o log em dir; devolve o código de saída.
func Main(args []string, dir string) int {
	if f, err := os.OpenFile(filepath.Join(dir, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(strings.Join(args, "|") + "|\n")
		_ = f.Close()
	}
	erro := func(code, msg string) int {
		b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": msg}})
		fmt.Println(string(b))
		return 1
	}
	erroStderr := func(code, msg string) int {
		b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": msg}})
		fmt.Fprintln(os.Stderr, string(b))
		return 1
	}
	responder := func(v any) int {
		b, _ := json.Marshal(map[string]any{"result": v})
		fmt.Println(string(b))
		return 0
	}
	if len(args) < 2 {
		return responder(map[string]any{})
	}
	cmd := args[0] + " " + args[1]
	rest := args[2:]

	// Comandos somente leitura não adquirem trava nem gravam estado.json: Salvar atômico garante
	// leitura consistente sem risco de sobrescrever mutações concorrentes.
	switch cmd {
	case "workspace list", "workspace focus", "pane list", "pane layout", "api snapshot", "agent get", "pane process-info":
		e, err := Ler(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 90
		}
		switch cmd {
		case "workspace list":
			var ws []map[string]string
			ids := make([]string, 0, len(e.Workspaces))
			for id := range e.Workspaces {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				ws = append(ws, map[string]string{"workspace_id": id, "label": e.Workspaces[id]})
			}
			return responder(map[string]any{"workspaces": ws})
		case "workspace focus":
			return responder(map[string]any{})
		case "pane list":
			ws := opcao(rest, "--workspace")
			var abas []string
			for aba := range e.Abas {
				if e.AbaWS[aba] == ws {
					abas = append(abas, aba)
				}
			}
			sort.Strings(abas)
			lp := []map[string]string{}
			for _, aba := range abas {
				var ids []string
				e.Abas[aba].Folhas(&ids)
				for _, id := range ids {
					lp = append(lp, map[string]string{"pane_id": id, "label": e.Panes[id].Rotulo, "tab_id": aba})
				}
			}
			return responder(map[string]any{"panes": lp})
		case "pane layout":
			aba := e.AbaDe(opcao(rest, "--pane"))
			if aba == "" {
				return erro("pane_not_found", "pane")
			}
			return responder(map[string]any{"layout": e.layout(aba), "type": "pane_layout"})
		case "api snapshot":
			// Os panes (com o rótulo) e os agentes (os panes com Status), no formato de session.snapshot.
			ids := make([]string, 0, len(e.Panes))
			for id := range e.Panes {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			panes, agentes := []map[string]any{}, []map[string]any{}
			for _, id := range ids {
				p := e.Panes[id]
				ws := ""
				if aba := e.AbaDe(id); aba != "" {
					ws = e.AbaWS[aba]
				}
				panes = append(panes, map[string]any{"pane_id": id, "workspace_id": ws, "tab_id": e.AbaDe(id), "label": p.Rotulo, "agent_status": "unknown"})
				if p.Status != "" {
					agentes = append(agentes, map[string]any{"pane_id": id, "workspace_id": ws, "agent": "claude", "name": p.Nome, "agent_status": p.Status})
				}
			}
			wss := []map[string]any{}
			for id := range e.Workspaces {
				wss = append(wss, map[string]any{"workspace_id": id, "label": e.Workspaces[id]})
			}
			tabs := []map[string]any{}
			for aba, ws := range e.AbaWS {
				tabs = append(tabs, map[string]any{"tab_id": aba, "workspace_id": ws, "label": e.AbaRotulo[aba]})
			}
			return responder(map[string]any{"snapshot": map[string]any{"panes": panes, "agents": agentes, "workspaces": wss, "tabs": tabs}})
		case "agent get":
			alvo := rest[0]
			id := acharAgente(e, alvo)
			if id == "" {
				// Como o herdr de verdade: o erro em JSON vai para o stderr, com saída 1.
				return erroStderr("agent_not_found", "agent target "+alvo+" not found")
			}
			p := e.Panes[id]
			return responder(map[string]any{"type": "agent_info", "agent": map[string]any{"pane_id": id, "name": p.Nome, "agent_status": p.Status}})
		case "pane process-info":
			pane := opcao(rest, "--pane")
			p := e.Panes[pane]
			if p == nil {
				return erro("pane_not_found", pane)
			}
			grupo, pid, argv := 10, 10, p.Argv
			if len(argv) == 0 {
				argv = []string{"/usr/bin/zsh"}
			} else {
				grupo, pid = 20, 20
			}
			return responder(map[string]any{"process_info": map[string]any{"shell_pid": 10, "foreground_process_group_id": grupo, "foreground_processes": []map[string]any{{"pid": pid, "argv": argv}}}})
		}
	case "workspace create", "pane split", "pane move", "pane resize", "pane close", "pane rename", "agent rename", "pane run", "agent prompt":
		var saida any
		var errCode, errMsg string
		var errEmStderr bool
		err := Atualizar(dir, func(e *Estado) error {
			falhar := func(code, msg string, emStderr bool) error {
				errCode, errMsg, errEmStderr = code, msg, emStderr
				return errSemSalvar
			}
			switch cmd {
			case "workspace create":
				e.Workspaces["wT"] = opcao(rest, "--label")
				e.ProxPane = 1
				aba := "wT:t1"
				e.Abas[aba] = &No{Pane: "wT:p1"}
				e.AbaWS[aba] = "wT"
				e.ProxAba = 2
				e.Panes["wT:p1"] = &Pane{}
				saida = map[string]any{"workspace": map[string]string{"workspace_id": "wT"}, "tab": map[string]string{"tab_id": aba}, "root_pane": map[string]string{"pane_id": "wT:p1"}}
			case "pane split":
				alvo := rest[0]
				aba := e.AbaDe(alvo)
				if aba == "" {
					return falhar("pane_not_found", alvo, false)
				}
				novo := e.novoPane(e.AbaWS[aba])
				Dividir(e.Abas[aba], alvo, novo, opcao(rest, "--direction"), ratioDe(rest))
				e.Panes[novo] = &Pane{}
				saida = map[string]any{"pane": map[string]string{"pane_id": novo}}
			case "pane move":
				pane := rest[0]
				de := e.AbaDe(pane)
				if de == "" {
					return falhar("pane_not_found", pane, false)
				}
				ws := e.AbaWS[de]
				var destino string
				if contem(rest, "--new-tab") {
					e.ProxAba++
					destino = fmt.Sprintf("%s:t%d", ws, e.ProxAba)
				} else {
					destino = opcao(rest, "--tab")
					if destino == de {
						return falhar("same_tab", "o pane já está nessa aba", false)
					}
					if e.Abas[destino] == nil {
						return falhar("tab_not_found", destino, false)
					}
				}
				e.Abas[de] = Retirar(e.Abas[de], pane)
				if e.Abas[de] == nil {
					delete(e.Abas, de)
					delete(e.AbaWS, de)
				}
				if contem(rest, "--new-tab") {
					e.Abas[destino] = &No{Pane: pane}
					e.AbaWS[destino] = ws
				} else {
					alvo := opcao(rest, "--target-pane")
					if alvo == "" {
						var fs []string
						e.Abas[destino].Folhas(&fs)
						alvo = fs[0] // o pane focado: o primeiro
					}
					if !Dividir(e.Abas[destino], alvo, pane, opcao(rest, "--split"), ratioDe(rest)) {
						return falhar("target_not_found", alvo, false)
					}
				}
				saida = map[string]any{"move_result": map[string]any{"changed": true, "pane": map[string]string{"pane_id": pane, "tab_id": destino}, "previous_pane_id": pane}}
			case "pane resize":
				pane := opcao(rest, "--pane")
				aba := e.AbaDe(pane)
				if aba == "" {
					return falhar("pane_not_found", pane, false)
				}
				quantia, _ := strconv.ParseFloat(opcao(rest, "--amount"), 64)
				dirResize := opcao(rest, "--direction")
				eixo := "right"
				if dirResize == "up" || dirResize == "down" {
					eixo = "down"
				}
				// O ancestral mais próximo no eixo: a recursão volta das folhas para a raiz, e o primeiro que casa é o mais próximo.
				var no *No
				var acha func(n *No) bool
				acha = func(n *No) bool {
					if n.Pane != "" {
						return n.Pane == pane
					}
					if acha(n.A) || acha(n.B) {
						if no == nil && n.Direcao == eixo {
							no = n
						}
						return true
					}
					return false
				}
				acha(e.Abas[aba])
				if no == nil {
					return falhar("cannot_resize", "sem divisão", false)
				}
				if dirResize == "up" || dirResize == "left" {
					quantia = -quantia
				}
				no.Ratio = max(0.1, min(0.9, no.Ratio+quantia))
				saida = map[string]any{}
			case "pane close":
				pane := rest[0]
				aba := e.AbaDe(pane)
				if aba == "" {
					return falhar("pane_not_found", pane, false)
				}
				ws := e.AbaWS[aba]
				e.Abas[aba] = Retirar(e.Abas[aba], pane)
				if e.Abas[aba] == nil {
					delete(e.Abas, aba)
					delete(e.AbaWS, aba)
				}
				delete(e.Panes, pane)
				// Fechar o último pane do workspace remove o workspace (Herdr 0.9.3).
				restam := false
				for _, w := range e.AbaWS {
					restam = restam || w == ws
				}
				if !restam {
					delete(e.Workspaces, ws)
				}
				saida = map[string]any{}
			case "pane rename":
				e.Panes[rest[0]].Rotulo = rest[1]
				saida = map[string]any{}
			case "agent rename":
				// Como o herdr: o alvo é o pane (ou o nome) de um agente; sem agente, agent_not_found.
				for pid, p := range e.Panes {
					if p.Status != "" && (pid == rest[0] || p.Nome == rest[0]) {
						p.Nome = rest[1]
						saida = map[string]any{}
						return nil
					}
				}
				return falhar("agent_not_found", "agent target "+rest[0]+" not found", true)
			case "pane run":
				if !e.TUINaoSobe {
					e.Panes[rest[0]].Argv = desaspar(rest[1])
				}
				saida = map[string]any{}
			case "agent prompt":
				alvo := rest[0]
				id := acharAgente(e, alvo)
				if id == "" {
					return falhar("agent_not_found", "agent target "+alvo+" not found", true)
				}
				p := e.Panes[id]
				if p.Status == "blocked" {
					return falhar("agent_blocked", "agent is blocked", true)
				}
				p.Prompts = append(p.Prompts, rest[1])
				if !p.Fixo {
					p.Status = "working"
				}
				saida = map[string]any{}
			}
			return nil
		})
		if errors.Is(err, errSemSalvar) {
			if errEmStderr {
				return erroStderr(errCode, errMsg)
			}
			return erro(errCode, errMsg)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 90
		}
		return responder(saida)
	}
	return responder(map[string]any{})
}

func contem(args []string, nome string) bool {
	for _, a := range args {
		if a == nome {
			return true
		}
	}
	return false
}
