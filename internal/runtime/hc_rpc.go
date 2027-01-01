package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
)

// ConexaoRPC fala JSON-RPC 2.0 NDJSON sobre um transporte (stdin/stdout de `hc connect`
// ou pipes em teste com hcfalso).
type ConexaoRPC struct {
	w      io.WriteCloser
	r      io.ReadCloser
	fechar func() error

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  atomic.Int64
	espera  map[int64]chan rpcResposta
	notifs  chan rpcNotificacao
	fechado chan struct{}
	errFim  error
}

type rpcPedido struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcErro struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcErro) Error() string {
	return fmt.Sprintf("hc rpc erro %d: %s", e.Code, e.Message)
}

// EhErroNomeTerminalHC informa se err é uma recusa JSON-RPC determinística pré-criação
// relacionada ao campo `name` de terminal.run (`name_taken` ou `invalid_params`),
// nunca confundindo com queda de conexão, timeout ou resposta perdida.
func EhErroNomeTerminalHC(err error) bool {
	var re *rpcErro
	if !errors.As(err, &re) {
		return false
	}
	if re.Code == -32602 {
		return true
	}
	var data struct {
		Kind string `json:"kind"`
	}
	if len(re.Data) > 0 && json.Unmarshal(re.Data, &data) == nil {
		if data.Kind == "name_taken" || data.Kind == "invalid_params" {
			return true
		}
	}
	msg := strings.ToLower(strings.TrimSpace(re.Message))
	return msg == "name_taken" || msg == "invalid_params"
}

type rpcResposta struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcErro        `json:"error,omitempty"`
}

type rpcNotificacao struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// NovaConexaoRPC cria um cliente JSON-RPC 2.0 sobre pares de stream (usado por hc connect e testes).
func NovaConexaoRPC(w io.WriteCloser, r io.ReadCloser, fechar func() error) *ConexaoRPC {
	c := &ConexaoRPC{
		w:       w,
		r:       r,
		fechar:  fechar,
		espera:  map[int64]chan rpcResposta{},
		notifs:  make(chan rpcNotificacao, 128),
		fechado: make(chan struct{}),
	}
	go c.lerLoop()
	return c
}

// AbrirConexaoHC inicia `<hc_bin> connect [--session <sessao>]` e devolve uma ConexaoRPC.
// Quando envExtra inclui uma chave já presente em os.Environ(), substitui-a; para HC_SOCKET=""
// remove a variável herdada para impedir conexão acidental com outro socket.
func AbrirConexaoHC(ctx context.Context, binHC, sessao string, envExtra []string) (*ConexaoRPC, error) {
	return abrirConexaoHC(ctx, binHC, sessao, mesclarEnvHC(os.Environ(), envExtra))
}

// AbrirConexaoHCSessaoExplicita conecta exatamente à sessão pedida, sem herdar a seleção
// de sessão do chamador: remove HC_SESSION e HC_SOCKET de os.Environ() antes de aplicar
// envExtra. sessao vazia é a sessão padrão do hc (sem --session e sem HC_SESSION no filho);
// sessao nomeada vai em --session. Só um HC_SOCKET não vazio em envExtra chega ao filho.
func AbrirConexaoHCSessaoExplicita(ctx context.Context, binHC, sessao string, envExtra []string) (*ConexaoRPC, error) {
	return abrirConexaoHC(ctx, binHC, sessao, EnvHCSessaoExplicita(os.Environ(), envExtra))
}

// EnvHCSessaoExplicita devolve o ambiente do `hc connect` de uma sessão explícita: base sem
// HC_SESSION nem HC_SOCKET herdados, com envExtra aplicado por cima (HC_SOCKET="" é omitido).
func EnvHCSessaoExplicita(base, envExtra []string) []string {
	limpo := make([]string, 0, len(base))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && (k == "HC_SESSION" || k == "HC_SOCKET") {
			continue
		}
		limpo = append(limpo, kv)
	}
	return mesclarEnvHC(limpo, envExtra)
}

func abrirConexaoHC(ctx context.Context, binHC, sessao string, env []string) (*ConexaoRPC, error) {
	args := []string{"connect"}
	if strings.TrimSpace(sessao) != "" {
		args = append(args, "--session", strings.TrimSpace(sessao))
	}
	cmd := exec.CommandContext(ctx, binHC, args...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return NovaConexaoRPC(stdin, stdout, func() error {
		_ = stdin.Close()
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		return nil
	}), nil
}

func mesclarEnvHC(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	overrides := make(map[string]string, len(extra))
	for _, kv := range extra {
		if k, v, ok := strings.Cut(kv, "="); ok {
			overrides[k] = v
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, sub := overrides[k]; sub {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, kv := range extra {
		if k, v, ok := strings.Cut(kv, "="); ok {
			if k == "HC_SOCKET" && v == "" {
				continue
			}
			out = append(out, kv)
		}
	}
	return out
}

func (c *ConexaoRPC) lerLoop() {
	defer close(c.fechado)
	sc := bufio.NewScanner(c.r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		linha := strings.TrimSpace(sc.Text())
		if linha == "" {
			continue
		}
		var env struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *rpcErro        `json:"error"`
		}
		if err := json.Unmarshal([]byte(linha), &env); err != nil {
			continue
		}
		if env.ID != nil {
			c.mu.Lock()
			ch, ok := c.espera[*env.ID]
			if ok {
				delete(c.espera, *env.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- rpcResposta{ID: *env.ID, Result: env.Result, Error: env.Error}
			}
			continue
		}
		if env.Method != "" {
			select {
			case c.notifs <- rpcNotificacao{Method: env.Method, Params: env.Params}:
			default:
			}
		}
	}
	c.mu.Lock()
	c.errFim = sc.Err()
	if c.errFim == nil {
		c.errFim = io.EOF
	}
	for id, ch := range c.espera {
		ch <- rpcResposta{ID: id, Error: &rpcErro{Code: -32000, Message: "conexão encerrada: " + c.errFim.Error()}}
		delete(c.espera, id)
	}
	c.mu.Unlock()
}

// Chamar executa um método JSON-RPC 2.0 e decodifica o campo result em out (se out != nil).
func (c *ConexaoRPC) Chamar(ctx context.Context, metodo string, params any, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcResposta, 1)
	c.mu.Lock()
	select {
	case <-c.fechado:
		c.mu.Unlock()
		return errors.New("conexão hc RPC encerrada")
	default:
		c.espera[id] = ch
	}
	c.mu.Unlock()

	req := rpcPedido{JSONRPC: "2.0", ID: id, Method: metodo, Params: params}
	b, err := json.Marshal(req)
	if err != nil {
		c.cancelarEspera(id)
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	_, err = c.w.Write(b)
	c.writeMu.Unlock()
	if err != nil {
		c.cancelarEspera(id)
		return err
	}

	select {
	case <-ctx.Done():
		c.cancelarEspera(id)
		return ctx.Err()
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	}
}

func (c *ConexaoRPC) cancelarEspera(id int64) {
	c.mu.Lock()
	delete(c.espera, id)
	c.mu.Unlock()
}

// Fechar encerra a conexão RPC.
func (c *ConexaoRPC) Fechar() error {
	if c.fechar != nil {
		return c.fechar()
	}
	return nil
}

// Notificacoes devolve o canal de notificações recebidas (ex.: events.subscribe).
func (c *ConexaoRPC) Notificacoes() <-chan rpcNotificacao { return c.notifs }

// Fechado fecha quando a conexão termina.
func (c *ConexaoRPC) Fechado() <-chan struct{} { return c.fechado }

// Estruturas reais de resposta do protocolo hc 0.1.23 (verificadas contra OpenRPC e hc connect).
type hcCoreInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type hcHelloResult struct {
	Core                    hcCoreInfo `json:"core"`
	Version                 string     `json:"version"`
	KeepsRunningAfterLogout *bool      `json:"keeps_running_after_logout"`
	LogoutLingerUser        *string    `json:"logout_linger_user"`
}

type hcStatusResult struct {
	Core                    hcCoreInfo `json:"core"`
	Version                 string     `json:"version"`
	PID                     int64      `json:"pid"`
	UptimeMs                int64      `json:"uptime_ms"`
	Live                    int        `json:"live"`
	Finished                int        `json:"finished"`
	KeepsRunningAfterLogout *bool      `json:"keeps_running_after_logout"`
	LogoutLingerUser        *string    `json:"logout_linger_user"`
}

type hcStatusOSC struct {
	State string `json:"state"`
	Text  string `json:"text,omitempty"`
}

// hcForeground decodifica o campo foreground do protocolo hc 0.1.23, que pode vir como
// objeto {"name","pid","argv","cwd"}, string legada, null ou ausente. Extrai apenas o
// nome sanitizado e descarta argv, cwd e quaisquer campos extras; tipos inesperados em
// JSON válido degradam para vazio sem falhar a leitura, enquanto JSON inválido/truncado
// retorna erro sem ecoar o payload bruto (US #180 / CA1).
type hcForeground string

func sanitizarNomeForeground(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 0 || r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func (f *hcForeground) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return errors.New("campo foreground vazio ou truncado")
	}
	if !json.Valid(b) {
		return errors.New("campo foreground com JSON inválido")
	}
	if trimmed == "null" {
		*f = ""
		return nil
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return errors.New("campo foreground inválido")
		}
		*f = hcForeground(sanitizarNomeForeground(s))
		return nil
	case '{':
		// Decodifica exclusivamente o campo name, descartando argv, cwd e demais campos.
		var obj struct {
			Name json.RawMessage `json:"name"`
		}
		if err := json.Unmarshal(b, &obj); err != nil {
			return errors.New("campo foreground inválido")
		}
		if len(obj.Name) == 0 {
			*f = ""
			return nil
		}
		var nome string
		if err := json.Unmarshal(obj.Name, &nome); err != nil {
			// Campo name ausente, null ou de tipo inesperado em JSON válido -> degrada para vazio.
			*f = ""
			return nil
		}
		*f = hcForeground(sanitizarNomeForeground(nome))
		return nil
	default:
		// Outros tipos JSON válidos (número, booleano, array) -> degrada com segurança para vazio.
		*f = ""
		return nil
	}
}

type hcTerminalRaw struct {
	Address       string            `json:"address"`
	Name          string            `json:"name,omitempty"`
	PID           int64             `json:"pid,omitempty"`
	CreatedMs     int64             `json:"created_ms,omitempty"`
	State         string            `json:"state"`
	Reason        string            `json:"reason,omitempty"`
	Foreground    hcForeground      `json:"foreground,omitempty"`
	Identity      string            `json:"identity,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Status        *hcStatusOSC      `json:"status,omitempty"`
	Reported      bool              `json:"reported"`
	Turn          int64             `json:"turn,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	DieWithParent bool              `json:"die_with_parent,omitempty"`
	Notify        bool              `json:"notify,omitempty"`
	Keep          bool              `json:"keep,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
}

func (t hcTerminalRaw) paraInfo() TerminalInfo {
	st := ""
	if t.Status != nil {
		st = t.Status.State
	}
	// B2: preserva fielmente t.Reported do protocolo hc 0.1.23 (nunca sobrescrever false para true).
	return TerminalInfo{
		Address:       t.Address,
		Name:          t.Name,
		PID:           t.PID,
		CreatedMs:     t.CreatedMs,
		State:         t.State,
		Reason:        t.Reason,
		Foreground:    string(t.Foreground),
		Identity:      t.Identity,
		Labels:        t.Labels,
		Status:        st,
		Reported:      t.Reported,
		Turn:          t.Turn,
		Parent:        t.Parent,
		DieWithParent: t.DieWithParent,
		Notify:        t.Notify,
		Keep:          t.Keep,
		Cwd:           t.Cwd,
	}
}

// HerdrCore implementa o runtime do Herdr Desktop falando JSON-RPC com `hc connect`.
type HerdrCore struct {
	Ferramentas enriquecer.Ferramentas
	Sessao      string // HC_SESSION normalizada ("" = sessão padrão)
	DirEstado   string // para localizar sockets de receptores locais
	EnvExtra    []string
	// Conectar permite injetar uma conexão fake (hcfalso) em testes.
	Conectar func(ctx context.Context) (*ConexaoRPC, error)
}

var (
	_ Identificador    = (*HerdrCore)(nil)
	_ Leitor           = (*HerdrCore)(nil)
	_ AssinanteEventos = (*HerdrCore)(nil)
	_ LancadorHeadless = (*HerdrCore)(nil)
	_ EntregadorSeguro = (*HerdrCore)(nil)
	_ LimpadorTerminal = (*HerdrCore)(nil)
	_ Renomeador       = (*HerdrCore)(nil)
)

func (h *HerdrCore) Nome() string { return RuntimeHerdrCore }

func (h *HerdrCore) abrir(ctx context.Context) (*ConexaoRPC, error) {
	if h.Conectar != nil {
		return h.Conectar(ctx)
	}
	bin, err := h.Ferramentas.Caminho("hc")
	if err != nil {
		return nil, err
	}
	return AbrirConexaoHC(ctx, bin, h.Sessao, h.EnvExtra)
}

// CoreInfo consulta hello (aceitando ausência de pid/uptime_ms) e server.status (onde pid e
// uptime_ms residem no hc 0.1.23 — achado R2 #3).
func (h *HerdrCore) CoreInfo(ctx context.Context) (InfoCore, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return InfoCore{}, err
	}
	defer conn.Fechar()

	var hello hcHelloResult
	if err := conn.Chamar(ctx, "hello", map[string]any{}, &hello); err != nil {
		return InfoCore{}, err
	}
	info := InfoCore{
		CoreID:                  hello.Core.ID,
		CoreName:                hello.Core.Name,
		Version:                 hello.Version,
		KeepsRunningAfterLogout: hello.KeepsRunningAfterLogout,
		LogoutLingerUser:        hello.LogoutLingerUser,
	}
	var st hcStatusResult
	if err := conn.Chamar(ctx, "server.status", map[string]any{}, &st); err == nil {
		if st.Core.ID != "" {
			info.CoreID = st.Core.ID
		}
		if st.Core.Name != "" {
			info.CoreName = st.Core.Name
		}
		if st.Version != "" {
			info.Version = st.Version
		}
		info.PID = st.PID
		info.UptimeMs = st.UptimeMs
		if st.KeepsRunningAfterLogout != nil {
			info.KeepsRunningAfterLogout = st.KeepsRunningAfterLogout
		}
		if st.LogoutLingerUser != nil {
			info.LogoutLingerUser = st.LogoutLingerUser
		}
	}
	return info, nil
}

// ListarTerminais consulta terminal.list filtrando endereços remotos alheios (machine/t7 — A4).
func (h *HerdrCore) ListarTerminais(ctx context.Context, all bool) ([]TerminalInfo, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Fechar()
	return listarTerminaisConn(ctx, conn, all)
}

func listarTerminaisConn(ctx context.Context, conn *ConexaoRPC, all bool) ([]TerminalInfo, error) {
	var res struct {
		Terminals []hcTerminalRaw `json:"terminals"`
	}
	if err := conn.Chamar(ctx, "terminal.list", map[string]any{"all": all}, &res); err != nil {
		return nil, err
	}
	out := make([]TerminalInfo, 0, len(res.Terminals))
	for _, raw := range res.Terminals {
		// Rejeita endereços remotos alheios (machine/t7) — A4.
		if strings.Contains(raw.Address, "/") {
			continue
		}
		out = append(out, raw.paraInfo())
	}
	return out, nil
}

// ObterTerminal consulta terminal.get para um endereço local (rejeitando endereços remotos).
func (h *HerdrCore) ObterTerminal(ctx context.Context, addr string) (TerminalInfo, error) {
	if strings.Contains(addr, "/") {
		return TerminalInfo{}, fmt.Errorf("%w: endereço remoto alheio %q", ErrPreEnvio, addr)
	}
	conn, err := h.abrir(ctx)
	if err != nil {
		return TerminalInfo{}, err
	}
	defer conn.Fechar()
	return obterTerminalConn(ctx, conn, addr)
}

func obterTerminalConn(ctx context.Context, conn *ConexaoRPC, addr string) (TerminalInfo, error) {
	var raw hcTerminalRaw
	if err := conn.Chamar(ctx, "terminal.get", map[string]any{"terminal": addr}, &raw); err != nil {
		return TerminalInfo{}, err
	}
	return raw.paraInfo(), nil
}

// LerSaida lê o conteúdo do terminal via terminal.read.
func (h *HerdrCore) LerSaida(ctx context.Context, addr string, linhas int) (string, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Fechar()
	var res struct {
		Text   string `json:"text"`
		Screen string `json:"screen"`
	}
	if err := conn.Chamar(ctx, "terminal.read", map[string]any{"terminal": addr, "lines": linhas}, &res); err != nil {
		return "", err
	}
	if res.Text != "" {
		return res.Text, nil
	}
	return res.Screen, nil
}

// Snapshot converte o estado local do herdr-core em central.SessaoHerdr sanitizado
// (sem argv, telas nem ambiente bruto — A4).
func (h *HerdrCore) Snapshot(ctx context.Context) (central.SessaoHerdr, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return central.SessaoHerdr{}, err
	}
	defer conn.Fechar()
	var hello hcHelloResult
	if err := conn.Chamar(ctx, "hello", map[string]any{}, &hello); err != nil {
		return central.SessaoHerdr{}, err
	}
	terms, err := listarTerminaisConn(ctx, conn, false)
	if err != nil {
		return central.SessaoHerdr{}, err
	}
	s := central.SessaoHerdr{
		Runtime:      RuntimeHerdrCore,
		CanalRuntime: h.Sessao,
		CoreID:       hello.Core.ID,
		Panes:        make(map[string]central.PaneHerdr, len(terms)),
		Workspaces:   map[string]central.WorkspaceHerdr{},
	}
	for _, t := range terms {
		status := t.Status
		if status == "" {
			status = "unknown"
		}
		s.Panes[t.Address] = central.PaneHerdr{
			Status:     status,
			Agente:     t.Identity,
			Nome:       t.Name,
			PID:        t.PID,
			CreatedMs:  t.CreatedMs,
			State:      t.State,
			Reason:     t.Reason,
			Foreground: t.Foreground,
			Reported:   t.Reported,
			Turn:       t.Turn,
			Keep:       t.Keep,
			Labels:     sanitizarLabels(t.Labels),
			Cwd:        t.Cwd,
		}
	}
	return s, nil
}

func sanitizarLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		kl := strings.ToLower(k)
		if strings.Contains(kl, "token") || strings.Contains(kl, "secret") || strings.Contains(kl, "password") || strings.Contains(kl, "env") || strings.Contains(kl, "argv") {
			continue
		}
		out[k] = v
	}
	return out
}

// ExecutarHeadless lança um worker via RPC terminal.run com env, labels, outlive_parent=true,
// no_notify=true, keep=false, rm=false e parent explícito quando aplicável (A3 + A5).
func (h *HerdrCore) ExecutarHeadless(ctx context.Context, op OpcoesRun) (TerminalInfo, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return TerminalInfo{}, err
	}
	defer conn.Fechar()
	params := map[string]any{
		"argv":           op.Argv,
		"outlive_parent": op.OutliveParent,
		"no_notify":      op.NoNotify,
		"keep":           op.Keep,
		"rm":             op.Rm,
	}
	if name := strings.TrimSpace(op.Name); name != "" {
		params["name"] = name
	}
	if op.Cwd != "" {
		params["cwd"] = op.Cwd
	}
	if len(op.Env) > 0 {
		params["env"] = op.Env
	}
	if len(op.Labels) > 0 {
		params["labels"] = sanitizarLabels(op.Labels)
	}
	if op.Parent != "" {
		params["parent"] = op.Parent
	}
	var raw hcTerminalRaw
	if err := conn.Chamar(ctx, "terminal.run", params, &raw); err != nil {
		return TerminalInfo{}, err
	}
	return raw.paraInfo(), nil
}

// ReconciliarPorTentativa busca em terminal.list(all=true) os terminais locais com a label
// orq.tentativa_id == tentativaID (nunca adota por nome — A5).
func (h *HerdrCore) ReconciliarPorTentativa(ctx context.Context, tentativaID string) ([]TerminalInfo, error) {
	terms, err := h.ListarTerminais(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []TerminalInfo
	for _, t := range terms {
		if t.Labels["orq.tentativa_id"] == tentativaID {
			out = append(out, t)
		}
	}
	return out, nil
}

// Entregar executa a entrega segura no herdr-core (A1 + A2 + R2 #1/#2):
//   - NUNCA usa terminal.get + terminal.send cego, NUNCA usa --force, NUNCA equipara done a idle.
//   - Exige vínculo imutável com InstanciaReceptorID e canal exclusivo Unix socket vivo.
//   - Sem receptor ou garantia equivalente, bloqueia automaticamente (EntregaIndisponivel)
//     MESMO que labels, PID, created_ms e foreground coincidam no terminal.get.
func (h *HerdrCore) Entregar(ctx context.Context, ped PedidoEntrega) (ResultadoEntrega, error) {
	if ped.Vinculo == nil || strings.TrimSpace(ped.Vinculo.InstanciaReceptorID) == "" {
		motivo := "envio bloqueado: instância sem receptor dedicado registrado (A1); prepare o coordenador sob `orq runtime receptor --instancia <id> -- <cmd>` e registre com `orq coord registrar <nome> --runtime herdr-core --receptor <id>` antes de criar a onda"
		return ResultadoEntrega{
			Estado: EntregaIndisponivel,
			Motivo: motivo,
		}, fmt.Errorf("%w: %s", ErrSemReceptor, motivo)
	}
	if strings.TrimSpace(h.DirEstado) == "" {
		motivo := "envio bloqueado: diretório de estado do receptor não configurado; defina ORQ_STATE_DIR consistente entre o receptor e o daemon"
		return ResultadoEntrega{
			Estado: EntregaIndisponivel,
			Motivo: motivo,
		}, fmt.Errorf("%w: %s", ErrSemReceptor, motivo)
	}
	// Sinais auxiliares no core (core_id/terminal) servem apenas para detectar divergência
	// quando o core está acessível; nunca substituem o canal exclusivo do receptor.
	if ped.Vinculo.CoreID != "" && ped.Vinculo.PaneID != "" {
		if info, err := h.CoreInfo(ctx); err == nil && info.CoreID != "" && info.CoreID != ped.Vinculo.CoreID {
			return ResultadoEntrega{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("core_id divergente: esperado %s, observado %s", ped.Vinculo.CoreID, info.CoreID),
			}, ErrInstanciaDiverge
		}
	}

	sock := CaminhoSocketReceptor(h.DirEstado, ped.Vinculo.InstanciaReceptorID)
	coreReq := strings.TrimSpace(ped.CoreID)
	if coreReq == "" {
		coreReq = strings.TrimSpace(ped.Vinculo.CoreID)
	}
	paneReq := strings.TrimSpace(ped.PaneID)
	if paneReq == "" {
		paneReq = strings.TrimSpace(ped.Vinculo.PaneID)
	}
	resp, err := EnviarParaReceptor(ctx, sock, RequisicaoReceptor{
		Acao:                "entregar",
		InstanciaReceptorID: ped.Vinculo.InstanciaReceptorID,
		VinculoInstanciaID:  ped.Vinculo.ID,
		ChaveOperacao:       ped.ChaveOperacao,
		ChavesItens:         ped.ChavesItens,
		Itens:               ped.Itens,
		TipoOperacao:        ped.TipoOperacao,
		Texto:               ped.Texto,
		TentativaID:         strings.TrimSpace(ped.TentativaID),
		IdInicializacao:     strings.TrimSpace(ped.IdInicializacao),
		CoreID:              coreReq,
		PaneID:              paneReq,
		TerminalPID:         ped.TerminalPID,
		TerminalCreatedMs:   ped.TerminalCreatedMs,
	})
	if err != nil {
		return ResultadoEntrega{
			Estado: resp.Estado,
			Motivo: resp.Motivo,
		}, err
	}
	if ped.TipoOperacao == "despacho" && resp.Estado == EntregaEntregue {
		if resp.VersaoProva < VersaoProvaReceptor || resp.Papel != PapelReceptorWorker {
			return ResultadoEntrega{
				Estado: EntregaIncerta,
				Motivo: fmt.Sprintf("receptor sem prova versionada válida na entrega (versao=%d papel=%q)", resp.VersaoProva, resp.Papel),
			}, ErrInstanciaDiverge
		}
		if tent := strings.TrimSpace(ped.TentativaID); tent != "" && strings.TrimSpace(resp.TentativaID) != tent {
			return ResultadoEntrega{
				Estado: EntregaIncerta,
				Motivo: fmt.Sprintf("tentativa confirmada pelo receptor (%q) diverge da esperada (%q)", resp.TentativaID, tent),
			}, ErrInstanciaDiverge
		}
	}
	return ResultadoEntrega{
		Estado:    resp.Estado,
		ReciboID:  resp.ReciboID,
		Evidencia: resp.Evidencia,
		Motivo:    resp.Motivo,
	}, nil
}

// RemoverTerminalSeguro executa kill -> aguarda finished -> rm na MESMA conexão com core_id
// confirmado, exigindo keep=false e correspondência exata de address, pid, created_ms e labels
// (A5). Em qualquer dúvida, preserva o terminal e devolve erro.
func (h *HerdrCore) RemoverTerminalSeguro(ctx context.Context, expected TerminalInfo, coreID string) error {
	if strings.Contains(expected.Address, "/") || expected.Address == "" {
		return fmt.Errorf("%w: endereço inválido para remoção %q", ErrPreEnvio, expected.Address)
	}
	conn, err := h.abrir(ctx)
	if err != nil {
		return err
	}
	defer conn.Fechar()

	var hello hcHelloResult
	if err := conn.Chamar(ctx, "hello", map[string]any{}, &hello); err != nil {
		return err
	}
	if coreID != "" && hello.Core.ID != coreID {
		return fmt.Errorf("%w: core_id divergiu na mesma conexão (esperado %s, atual %s)", ErrInstanciaDiverge, coreID, hello.Core.ID)
	}

	atual, err := obterTerminalConn(ctx, conn, expected.Address)
	if err != nil {
		return err
	}
	// Conferência estrita de identidade e keep=false (A5).
	if atual.Keep {
		return fmt.Errorf("%w: terminal %s possui keep=true (risco de substituição); preservado", ErrInstanciaDiverge, expected.Address)
	}
	if expected.PID > 0 && atual.PID != expected.PID {
		return fmt.Errorf("%w: PID de %s divergiu (esperado %d, atual %d); preservado", ErrInstanciaDiverge, expected.Address, expected.PID, atual.PID)
	}
	if expected.CreatedMs > 0 && atual.CreatedMs != expected.CreatedMs {
		return fmt.Errorf("%w: created_ms de %s divergiu; preservado", ErrInstanciaDiverge, expected.Address)
	}
	for k, v := range expected.Labels {
		if atual.Labels[k] != v {
			return fmt.Errorf("%w: label %s de %s divergiu; preservado", ErrInstanciaDiverge, k, expected.Address)
		}
	}

	// B2: revalida ociosidade/ausência de atividade imediatamente antes de terminal.kill
	// na mesma conexão, preservando caso o terminal tenha voltado a working após o plano.
	if !atual.OciosoComprovado() {
		return fmt.Errorf("%w: terminal %s está ativo ou inconclusivo (state=%s status=%q reported=%v); preservado",
			ErrAtividadeInconclus, expected.Address, atual.State, atual.Status, atual.Reported)
	}

	// Se ainda vivo, mata e aguarda state == "finished" antes de chamar terminal.rm (A5).
	if atual.State != "finished" {
		if err := conn.Chamar(ctx, "terminal.kill", map[string]any{"terminal": expected.Address}, nil); err != nil {
			return err
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			t, err := obterTerminalConn(ctx, conn, expected.Address)
			if err != nil {
				return err
			}
			if t.State == "finished" {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("terminal %s não chegou a finished após kill; rm adiado", expected.Address)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	return conn.Chamar(ctx, "terminal.rm", map[string]any{"terminal": expected.Address}, nil)
}

// Renomear atualiza a label orq.onda_nome no terminal (renomeio opcional no herdr-core).
func (h *HerdrCore) Renomear(ctx context.Context, addr, nome string) error {
	conn, err := h.abrir(ctx)
	if err != nil {
		return err
	}
	defer conn.Fechar()
	return conn.Chamar(ctx, "terminal.label", map[string]any{
		"terminal": addr,
		"labels":   map[string]string{"orq.onda_nome": nome},
	}, nil)
}

// AssinarEventos abre uma assinatura única via events.subscribe, emite o snapshot inicial
// (seq = snapshot_seq), descarta eventos duplicados/fora de ordem com seq <= lastSeq e
// sinaliza missed para reconciliação (A6).
func (h *HerdrCore) AssinarEventos(ctx context.Context) (<-chan Evento, error) {
	conn, err := h.abrir(ctx)
	if err != nil {
		return nil, err
	}
	var sub struct {
		Channel   *string         `json:"channel"`
		Seq       int64           `json:"seq"`
		Terminals []hcTerminalRaw `json:"terminals"`
	}
	if err := conn.Chamar(ctx, "events.subscribe", map[string]any{}, &sub); err != nil {
		_ = conn.Fechar()
		return nil, err
	}
	snap := make([]TerminalInfo, 0, len(sub.Terminals))
	for _, raw := range sub.Terminals {
		if strings.Contains(raw.Address, "/") {
			continue
		}
		snap = append(snap, raw.paraInfo())
	}

	out := make(chan Evento, 64)
	out <- Evento{Seq: sub.Seq, Kind: "snapshot", Snapshot: snap}

	go func() {
		defer close(out)
		defer func() {
			if conn != nil {
				_ = conn.Fechar()
			}
		}()
		lastSeq := sub.Seq
		for {
			select {
			case <-ctx.Done():
				return
			case <-conn.Fechado():
				return
			case n := <-conn.Notificacoes():
				// Protocolo real do hc 0.1.23: heartbeat não é mudança de terminal e não aciona o daemon.
				if n.Method == "heartbeat" || n.Method == "events.heartbeat" {
					continue
				}
				var ev struct {
					Seq       int64           `json:"seq"`
					Missed    bool            `json:"missed"`
					Kind      string          `json:"kind"`
					Type      string          `json:"type"`
					Terminal  json.RawMessage `json:"terminal"`
					Terminals []hcTerminalRaw `json:"terminals"`
					Snapshot  *struct {
						Seq       int64           `json:"seq"`
						Terminals []hcTerminalRaw `json:"terminals"`
					} `json:"snapshot"`
				}
				if err := json.Unmarshal(n.Params, &ev); err != nil {
					continue
				}
				if ev.Kind == "heartbeat" || ev.Type == "heartbeat" {
					continue
				}
				if ev.Missed || n.Method == "missed" || n.Method == "events.missed" || ev.Kind == "missed" {
					// Protocolo real hc 0.1.23: missed pode trazer snapshot inline (snapshot.terminals ou terminals);
					// quando ausente, reconcilia abrindo uma nova conexão e re-assinando events.subscribe (A6 / US #180).
					var termsInline []hcTerminalRaw
					seqInline := ev.Seq
					if ev.Snapshot != nil && len(ev.Snapshot.Terminals) > 0 {
						termsInline = ev.Snapshot.Terminals
						if ev.Snapshot.Seq > seqInline {
							seqInline = ev.Snapshot.Seq
						}
					} else if len(ev.Terminals) > 0 {
						termsInline = ev.Terminals
					}
					if len(termsInline) > 0 {
						if seqInline > lastSeq {
							lastSeq = seqInline
						}
						terms := make([]TerminalInfo, 0, len(termsInline))
						for _, raw := range termsInline {
							if !strings.Contains(raw.Address, "/") {
								terms = append(terms, raw.paraInfo())
							}
						}
						out <- Evento{Seq: lastSeq, Kind: "missed", Missed: true, Snapshot: terms}
						continue
					}
					novaConn, errAbrir := h.abrir(ctx)
					if errAbrir == nil {
						var novo struct {
							Seq       int64           `json:"seq"`
							Terminals []hcTerminalRaw `json:"terminals"`
						}
						if errSub := novaConn.Chamar(ctx, "events.subscribe", map[string]any{}, &novo); errSub == nil {
							_ = conn.Fechar()
							conn = novaConn
							if novo.Seq > lastSeq {
								lastSeq = novo.Seq
							}
							terms := make([]TerminalInfo, 0, len(novo.Terminals))
							for _, raw := range novo.Terminals {
								if !strings.Contains(raw.Address, "/") {
									terms = append(terms, raw.paraInfo())
								}
							}
							out <- Evento{Seq: lastSeq, Kind: "missed", Missed: true, Snapshot: terms}
							continue
						}
						_ = novaConn.Fechar()
					}
					out <- Evento{Seq: ev.Seq, Kind: "missed", Missed: true}
					continue
				}
				// Descarta eventos duplicados ou fora de ordem com seq <= snapshot/lastSeq (A6).
				if ev.Seq > 0 && ev.Seq <= lastSeq {
					continue
				}
				if ev.Seq > lastSeq {
					lastSeq = ev.Seq
				}
				// Protocolo real hc 0.1.23 envia `method: "event"` com `terminal: "t1"` (string);
				// preserva também compatibilidade com objeto hcTerminalRaw (hcfalso).
				var ti *TerminalInfo
				rawTerm := strings.TrimSpace(string(ev.Terminal))
				if len(rawTerm) > 0 && rawTerm != "null" {
					switch rawTerm[0] {
					case '"':
						var addr string
						if json.Unmarshal(ev.Terminal, &addr) == nil && addr != "" && !strings.Contains(addr, "/") {
							ti = &TerminalInfo{Address: addr}
						}
					case '{':
						var rawObj hcTerminalRaw
						if json.Unmarshal(ev.Terminal, &rawObj) == nil && rawObj.Address != "" && !strings.Contains(rawObj.Address, "/") {
							t := rawObj.paraInfo()
							ti = &t
						}
					}
				}
				// Se o evento referenciava exclusivamente um terminal remoto (machine/t7), ignora.
				if ti == nil && len(rawTerm) > 0 && rawTerm != "null" {
					continue
				}
				out <- Evento{Seq: lastSeq, Kind: "terminal", Terminal: ti}
			}
		}
	}()
	return out, nil
}
