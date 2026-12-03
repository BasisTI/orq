package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/spf13/cobra"
)

// RotuloPaneCentral prefixa o rótulo dos panes que orq central abrir cria: é por ele que a
// segunda chamada reconhece os panes que já existem.
const RotuloPaneCentral = "orq · "

// PaneCentral é o que orq central abrir fez com o pane de um coordenador.
type PaneCentral struct {
	Coordenador string  `json:"coordenador"`
	PaneID      string  `json:"pane_id"`
	Acao        string  `json:"acao"`    // criado, mantido, relancado, fechado, ocupado
	Detalhe     *string `json:"detalhe"` // o que impediu ou o que ficou estranho; nulo quando tudo certo
}

// ResultadoCentral é a saída de orq central abrir.
type ResultadoCentral struct {
	Workspace   string        `json:"workspace"`
	WorkspaceID *string       `json:"workspace_id"` // nulo quando não há coordenador com onda aberta nem workspace
	Criado      bool          `json:"criado"`
	Focado      bool          `json:"focado"`
	Panes       []PaneCentral `json:"panes"`
	Avisos      []string      `json:"avisos,omitempty"`
}

// envDoBanco decide como o pane da Central recebe o banco: uma URL sem senha vai por --env; com
// senha, não vai para a linha de comando (outros usuários da máquina a veriam), e o pane só a
// acha se ela estiver no orq.env, que o orq de lá também lê.
func envDoBanco(url string, doArquivo bool) (env, aviso string) {
	switch {
	case url == "" || doArquivo:
		return "", ""
	case central.TemSenha(url):
		return "", central.VarBanco + " tem senha e não foi passada aos panes pela linha de comando: ponha-a no orq.env do plugin, ou tire a senha da URL e use o ~/.pgpass"
	}
	return central.VarBanco + "=" + url, ""
}

func (a *App) centralCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "central", Short: "Workspace Central do Herdr: um pane orq tui por coordenador"}
	var nome string
	var semFoco bool
	abrir := &cobra.Command{
		Use:   "abrir [--nome Central] [--sem-foco]",
		Short: "Cria ou reaproveita o workspace Central com um pane orq tui --coord X por coordenador com onda aberta",
		Long: `Cria o workspace (pelo rótulo, --nome) se ele não existe e deixa nele um pane rodando
orq tui --coord X para cada coordenador com onda aberta. Idempotente: os panes são reconhecidos
pelo rótulo "orq · <coordenador>" e conferidos com herdr pane process-info. Com o TUI rodando,
o pane fica (mantido); de volta ao shell (o TUI saiu com q, caiu ou não subiu), o TUI é
lançado de novo no mesmo pane (relancado); com outro processo em primeiro plano, nada é
mandado para ele (ocupado). O que falta é criado numa grade de duas colunas, preenchida por
linha (o par à direita do anterior, o ímpar numa linha de largura total embaixo, linhas de
mesma altura), e o pane de um coordenador que não tem mais
onda aberta é fechado, se estiver no TUI ou no shell (ele não teria o que mostrar; a próxima
chamada o recria quando houver onda). Panes sem esse rótulo no workspace não são tocados.
Depois de lançar, espera até 5 s o TUI aparecer; se não aparece, o detalhe da ação diz.
Sem --sem-foco, foca o workspace no fim. Sem --nome, vale $ORQ_CENTRAL_NOME (que o orq.env do
plugin pode definir) e, sem ela, Central.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !cmd.Flags().Changed("nome") {
				if v := a.Env("ORQ_CENTRAL_NOME"); v != "" {
					nome = v
				}
			}
			if strings.TrimSpace(nome) == "" || strings.ContainsFunc(nome, output.UnsafeRune) {
				return usoErr("--nome vazio ou com caractere de controle")
			}
			r, err := a.abrirCentral(cmd.Context(), nome, !semFoco)
			if err != nil {
				return err
			}
			return a.emit(r, func(w io.Writer) error { return textoCentral(w, r) })
		},
	}
	abrir.Flags().StringVar(&nome, "nome", "Central", "rótulo do workspace (padrão: $ORQ_CENTRAL_NOME ou Central)")
	abrir.Flags().BoolVar(&semFoco, "sem-foco", false, "não foca o workspace no fim")
	cmd.AddCommand(abrir)
	return cmd
}

func textoCentral(w io.Writer, r ResultadoCentral) error {
	ws := "-"
	if r.WorkspaceID != nil {
		ws = *r.WorkspaceID
	}
	estado := "reaproveitado"
	if r.Criado {
		estado = "criado"
	}
	if _, err := fmt.Fprintf(w, "workspace %s (%s) %s\n", q(r.Workspace), ws, estado); err != nil {
		return err
	}
	for _, av := range r.Avisos {
		if _, err := fmt.Fprintf(w, "aviso: %s\n", q(av)); err != nil {
			return err
		}
	}
	if len(r.Panes) == 0 {
		_, err := fmt.Fprintln(w, "nenhum coordenador com onda aberta")
		return err
	}
	for _, p := range r.Panes {
		if _, err := fmt.Fprintf(w, "  %-9s %s  %s\n", p.Acao, q(refCentral(r.Workspace, p)), q(p.Coordenador)); err != nil {
			return err
		}
		if p.Detalhe != nil {
			if _, err := fmt.Fprintf(w, "            %s\n", q(*p.Detalhe)); err != nil {
				return err
			}
		}
	}
	return nil
}

// herdrJSON roda o herdr e decodifica o result da resposta.
func herdrJSON(ctx context.Context, f enriquecer.Ferramentas, v any, args ...string) error {
	out, err := f.Rodar(ctx, "herdr", args...)
	if err != nil {
		return herdrErro(args, err)
	}
	// Alguns comandos (pane run) não imprimem nada quando dão certo.
	if v == nil && len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return herdrErro(args, fmt.Errorf("resposta inválida: %v", err))
	}
	if r.Error != nil {
		return herdrErro(args, fmt.Errorf("%s: %s", r.Error.Code, r.Error.Message))
	}
	if v == nil {
		return nil
	}
	if err := json.Unmarshal(r.Result, v); err != nil {
		return herdrErro(args, fmt.Errorf("resposta inválida: %v", err))
	}
	return nil
}

func herdrErro(args []string, err error) error {
	return &output.Error{Code: "herdr_falhou", Cause: "herdr " + strings.Join(args, " ") + ": " + err.Error(),
		Recovery: "confira se o servidor do Herdr está no ar (herdr status) e rode de novo; o que já foi feito fica e a próxima chamada continua dali", Exit: output.ExitUnexpected}
}

// comandoShell monta a linha que o shell do pane roda: argumentos entre aspas simples.
func comandoShell(args ...string) string {
	var ps []string
	for _, a := range args {
		ps = append(ps, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	return strings.Join(ps, " ")
}

func (a *App) abrirCentral(ctx context.Context, nome string, focar bool) (ResultadoCentral, error) {
	r := ResultadoCentral{Workspace: nome, Panes: []PaneCentral{}}
	st, err := a.store(ctx)
	if err != nil {
		return r, err
	}
	snap, err := st.Snapshot(ctx, false)
	if err != nil {
		return r, err
	}
	var coords []string
	for _, c := range snap.Coordenadores {
		if len(c.Ondas) > 0 {
			coords = append(coords, c.Nome)
		}
	}
	dir, err := central.DirPadrao(a.Env)
	if err != nil {
		return r, err
	}
	exe, err := os.Executable()
	if err != nil {
		return r, err
	}
	f := enriquecer.Ferramentas{Env: a.Env, Timeout: 15 * time.Second}
	herdr, err := f.Caminho("herdr")
	if err != nil {
		return r, herdrErro([]string{}, err)
	}
	// O pane herda o estado e as ferramentas desta execução: o TUI tem de ler o mesmo banco.
	envs := []string{"ORQ_STATE_DIR=" + dir, "ORQ_HERDR_BIN=" + herdr}
	for _, k := range []string{"ORQ_GLAB_BIN", "ORQ_GH_BIN", "ORQ_TAIGA_BIN"} {
		if v := a.Env(k); v != "" {
			envs = append(envs, k+"="+v)
		}
	}
	banco, aviso := envDoBanco(a.Env(central.VarBanco), a.origemVar(central.VarBanco) != "")
	if banco != "" {
		envs = append(envs, banco)
	}
	if aviso != "" {
		r.Avisos = append(r.Avisos, aviso)
	}
	var flagsEnv []string
	for _, e := range envs {
		flagsEnv = append(flagsEnv, "--env", e)
	}

	var wl struct {
		Workspaces []struct {
			ID    string `json:"workspace_id"`
			Label string `json:"label"`
		} `json:"workspaces"`
	}
	if err := herdrJSON(ctx, f, &wl, "workspace", "list"); err != nil {
		return r, err
	}
	var ws string
	for _, w := range wl.Workspaces {
		if w.Label == nome {
			ws = w.ID
			break
		}
	}
	livre := "" // pane de shell recém-criado com o workspace, ainda sem coordenador
	g := &grade{f: f, flagsEnv: flagsEnv}
	if ws == "" {
		if len(coords) == 0 {
			return r, nil
		}
		var wc struct {
			Workspace struct {
				ID string `json:"workspace_id"`
			} `json:"workspace"`
			Tab struct {
				ID string `json:"tab_id"`
			} `json:"tab"`
			RootPane struct {
				ID string `json:"pane_id"`
			} `json:"root_pane"`
		}
		args := append([]string{"workspace", "create", "--label", nome, "--no-focus"}, flagsEnv...)
		if home := a.Env("HOME"); home != "" {
			args = append(args, "--cwd", home)
		}
		if err := herdrJSON(ctx, f, &wc, args...); err != nil {
			return r, err
		}
		ws, livre, r.Criado = wc.Workspace.ID, wc.RootPane.ID, true
		g.tab = wc.Tab.ID
	}
	r.WorkspaceID = &ws
	g.ws = ws

	var pl struct {
		Panes []struct {
			ID    string `json:"pane_id"`
			Label string `json:"label"`
			Tab   string `json:"tab_id"`
		} `json:"panes"`
	}
	if err := herdrJSON(ctx, f, &pl, "pane", "list", "--workspace", ws); err != nil {
		return r, err
	}
	existentes := map[string]string{} // coordenador → pane
	porAba := map[string][]string{}   // aba → panes da Central, na ordem da lista
	baseID, baseAba := "", ""         // primeiro pane de fora da Central, onde a grade começa se não há pane dela
	for _, p := range pl.Panes {
		if c, ok := strings.CutPrefix(p.Label, RotuloPaneCentral); ok {
			if _, dup := existentes[c]; !dup {
				existentes[c] = p.ID
			}
			porAba[p.Tab] = append(porAba[p.Tab], p.ID)
		} else if baseID == "" && p.ID != livre {
			baseID, baseAba = p.ID, p.Tab
		}
	}
	// A grade é a aba com mais panes da Central; panes dela em outras abas ficam como estão.
	for aba, ps := range porAba {
		if g.tab == "" || len(ps) > len(porAba[g.tab]) || (len(ps) == len(porAba[g.tab]) && aba < g.tab) {
			g.tab = aba
		}
	}
	g.panes = porAba[g.tab]

	// O que sobra (coordenador sem onda aberta) fecha primeiro, para a grade se refazer sem buraco
	// antes de ganhar pane novo; o resultado vai no fim da lista.
	quer := map[string]bool{}
	for _, c := range coords {
		quer[c] = true
	}
	var sobras []string
	for c := range existentes {
		if !quer[c] {
			sobras = append(sobras, c)
		}
	}
	sort.Strings(sobras)
	var fechados []PaneCentral
	var aFechar []string
	for _, c := range sobras {
		p := existentes[c]
		st, detalhe, err := estadoPane(ctx, f, p, c)
		if err != nil {
			return r, err
		}
		if st == paneOutro {
			fechados = append(fechados, PaneCentral{c, p, "ocupado", &detalhe})
			continue
		}
		aFechar = append(aFechar, p)
	}
	// Fechar o último pane do workspace remove o workspace. Se é isso que vai acontecer e há
	// coordenador para abrir, o pane de partida da grade nasce antes, ao lado do primeiro a fechar.
	if livre == "" && len(coords) > 0 && len(aFechar) > 0 && len(aFechar) == len(pl.Panes) {
		var sp paneMovido
		args := append([]string{"pane", "split", aFechar[0], "--direction", "right", "--no-focus"}, flagsEnv...)
		if err := herdrJSON(ctx, f, &sp, args...); err != nil {
			return r, err
		}
		livre = sp.id()
		for _, p := range pl.Panes {
			if p.ID == aFechar[0] {
				g.tab = p.Tab
			}
		}
	}
	for _, p := range aFechar {
		if err := herdrJSON(ctx, f, nil, "pane", "close", p); err != nil {
			return r, err
		}
		g.remover(p)
		for c, id := range existentes {
			if id == p {
				fechados = append(fechados, PaneCentral{c, p, "fechado", nil})
			}
		}
	}
	if err := g.conferir(ctx, temFechado(fechados)); err != nil {
		return r, err
	}

	criou := false
	for _, c := range coords {
		if p, ok := existentes[c]; ok {
			// O rótulo não basta: o TUI pode ter saído (q), caído ou nunca subido, e o pane
			// ficou no shell. Só o shell recebe o comando de novo; outro processo no pane é
			// do usuário e fica.
			st, detalhe, err := estadoPane(ctx, f, p, c)
			if err != nil {
				return r, err
			}
			switch st {
			case paneTUI:
				r.Panes = append(r.Panes, PaneCentral{c, p, "mantido", nil})
			case paneShell:
				if err := herdrJSON(ctx, f, nil, "pane", "run", p, comandoShell(exe, "tui", "--coord", c)); err != nil {
					return r, err
				}
				r.Panes = append(r.Panes, PaneCentral{c, p, "relancado", esperarTUI(ctx, f, p, c)})
			default:
				r.Panes = append(r.Panes, PaneCentral{c, p, "ocupado", &detalhe})
			}
			continue
		}
		var pane string
		switch {
		case livre != "":
			pane, livre = livre, ""
			g.panes = append(g.panes, pane)
		case len(g.panes) == 0:
			// Workspace sem pane da Central: a grade começa ao lado do primeiro pane que há.
			if baseID == "" {
				return r, herdrErro([]string{"pane", "list", "--workspace", ws}, fmt.Errorf("workspace sem pane"))
			}
			var sp paneMovido
			args := append([]string{"pane", "split", baseID, "--direction", "right", "--no-focus"}, flagsEnv...)
			if err := herdrJSON(ctx, f, &sp, args...); err != nil {
				return r, err
			}
			pane, g.tab = sp.id(), baseAba
			g.panes = append(g.panes, pane)
		default:
			var err error
			if pane, err = g.acrescentar(ctx, ""); err != nil {
				return r, err
			}
		}
		criou = true
		if err := herdrJSON(ctx, f, nil, "pane", "rename", pane, RotuloPaneCentral+c); err != nil {
			return r, err
		}
		if err := herdrJSON(ctx, f, nil, "pane", "run", pane, comandoShell(exe, "tui", "--coord", c)); err != nil {
			return r, err
		}
		r.Panes = append(r.Panes, PaneCentral{c, pane, "criado", esperarTUI(ctx, f, pane, c)})
	}
	if criou {
		if err := g.igualar(ctx); err != nil {
			return r, err
		}
	}
	r.Panes = append(r.Panes, fechados...)
	if focar && len(coords) > 0 {
		if err := herdrJSON(ctx, f, nil, "workspace", "focus", ws); err != nil {
			return r, err
		}
		r.Focado = true
	}
	return r, nil
}

func temFechado(ps []PaneCentral) bool {
	for _, p := range ps {
		if p.Acao == "fechado" {
			return true
		}
	}
	return false
}

// Estado do processo em primeiro plano num pane da Central.
const (
	paneTUI   = "tui"   // orq tui --coord <coord> rodando
	paneShell = "shell" // o shell do pane, ocioso
	paneOutro = "outro" // qualquer outra coisa: não é do orq mexer
)

// esperaTUI é quanto orq central abrir espera o TUI aparecer no pane depois de lançá-lo.
var esperaTUI = 5 * time.Second

// estadoPane lê `herdr pane process-info` e diz o que roda em primeiro plano no pane.
func estadoPane(ctx context.Context, f enriquecer.Ferramentas, pane, coord string) (string, string, error) {
	var pi struct {
		ProcessInfo struct {
			Grupo     int `json:"foreground_process_group_id"`
			Shell     int `json:"shell_pid"`
			Processos []struct {
				PID  int      `json:"pid"`
				Argv []string `json:"argv"`
			} `json:"foreground_processes"`
		} `json:"process_info"`
	}
	if err := herdrJSON(ctx, f, &pi, "pane", "process-info", "--pane", pane); err != nil {
		return "", "", err
	}
	info := pi.ProcessInfo
	var cmds []string
	for _, p := range info.Processos {
		if ehTUI(p.Argv, coord) {
			return paneTUI, "", nil
		}
		cmds = append(cmds, strings.Join(p.Argv, " "))
	}
	if info.Shell != 0 && info.Grupo == info.Shell {
		return paneShell, "", nil
	}
	return paneOutro, "o pane roda " + strings.Join(cmds, "; ") + ", não o orq tui nem o shell; o orq não mexe nele", nil
}

// ehTUI reconhece `<orq> tui --coord <coord>` (ou --coord=<coord>) num argv.
func ehTUI(argv []string, coord string) bool {
	tui := false
	for i, a := range argv {
		switch {
		case a == "tui":
			tui = true
		case tui && a == "--coord" && i+1 < len(argv) && argv[i+1] == coord:
			return true
		case tui && a == "--coord="+coord:
			return true
		}
	}
	return false
}

// esperarTUI confere que o TUI subiu no pane; devolve o detalhe quando ele não aparece.
func esperarTUI(ctx context.Context, f enriquecer.Ferramentas, pane, coord string) *string {
	limite := time.Now().Add(esperaTUI)
	for {
		st, _, err := estadoPane(ctx, f, pane, coord)
		if err == nil && st == paneTUI {
			return nil
		}
		if time.Now().After(limite) || ctx.Err() != nil {
			d := fmt.Sprintf("o orq tui não apareceu no pane em %s; veja o pane (herdr pane read %s). A próxima chamada relança se o pane voltar ao shell", esperaTUI, pane)
			if err != nil {
				d += ": " + err.Error()
			}
			return &d
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// refCentral cita o pane do TUI de um coordenador pelo workspace e pelo rótulo que o orq lhe dá,
// com o id entre parênteses.
func refCentral(workspace string, p PaneCentral) string {
	if p.PaneID == "" {
		return "-"
	}
	return workspace + "/" + RotuloPaneCentral + p.Coordenador + " (" + p.PaneID + ")"
}
