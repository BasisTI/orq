// Package hcfalso simula o protocolo JSON-RPC 2.0 real do hc 0.1.23 (`hc connect`) em memória
// sobre io.Pipe, permitindo testar todas as condições de A1–A7 e R2 #1–#3 sem tocar o hc real.
package hcfalso

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BasisTI/orq/internal/runtime"
)

// Terminal representa um terminal simulado no core falso.
type Terminal struct {
	Address        string            `json:"address"`
	Name           string            `json:"name,omitempty"`
	PID            int64             `json:"pid"`
	CreatedMs      int64             `json:"created_ms"`
	State          string            `json:"state"`            // live | finished
	Reason         string            `json:"reason,omitempty"` // spawn_pending | exited | killed | holder_lost
	Foreground     string            `json:"foreground,omitempty"`
	ForegroundObj  bool              `json:"-"` // quando true, serializa foreground como objeto {name,pid,argv,cwd} (hc 0.1.23)
	ForegroundArgv []string          `json:"-"`
	ForegroundCwd  string            `json:"-"`
	ForegroundPID  int64             `json:"-"`
	ForegroundRaw  any               `json:"-"` // quando != nil, sobrescreve exatamente o valor de foreground no wire (ex.: testes de formato inválido)
	ForegroundNull bool              `json:"-"` // quando true, emite `"foreground": null` literal
	ForegroundOmit bool              `json:"-"` // quando true, omite completamente a chave `"foreground"`
	Identity       string            `json:"identity,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	StatusState    string            `json:"-"` // vazio => status: null (OSC 7501 ausente)
	Reported       bool              `json:"reported"`
	Turn           int64             `json:"turn"`
	Parent         string            `json:"parent,omitempty"`
	OutliveParent  bool              `json:"-"`
	NoNotify       bool              `json:"-"`
	Keep           bool              `json:"keep"`
	Rm             bool              `json:"-"`
	Cwd            string            `json:"cwd,omitempty"`
	Argv           []string          `json:"-"`
	Env            map[string]string `json:"-"`
	Tela           string            `json:"-"`
}

func (t Terminal) wire() map[string]any {
	var st any
	if t.StatusState != "" {
		st = map[string]any{"state": t.StatusState}
	}
	m := map[string]any{
		"address":         t.Address,
		"name":            t.Name,
		"pid":             t.PID,
		"created_ms":      t.CreatedMs,
		"state":           t.State,
		"reason":          t.Reason,
		"identity":        t.Identity,
		"labels":          t.Labels,
		"status":          st,
		"reported":        t.Reported,
		"turn":            t.Turn,
		"parent":          t.Parent,
		"die_with_parent": !t.OutliveParent,
		"notify":          !t.NoNotify,
		"keep":            t.Keep,
		"cwd":             t.Cwd,
	}
	if !t.ForegroundOmit {
		if t.ForegroundNull {
			m["foreground"] = nil
		} else {
			var fg any = t.Foreground
			if t.ForegroundRaw != nil {
				fg = t.ForegroundRaw
			} else if t.ForegroundObj {
				pid := t.ForegroundPID
				if pid == 0 {
					pid = t.PID
				}
				argv := t.ForegroundArgv
				if argv == nil {
					argv = []string{t.Foreground}
				}
				fg = map[string]any{
					"name": t.Foreground,
					"pid":  pid,
					"argv": argv,
					"cwd":  t.ForegroundCwd,
				}
			}
			m["foreground"] = fg
		}
	}
	return m
}

// Servidor simula um core do herdr-core (hc 0.1.23) com estado manipulável por testes.
type Servidor struct {
	mu                      sync.Mutex
	CoreID                  string
	CoreName                string
	Version                 string
	PID                     int64
	UptimeMs                int64
	KeepsRunningAfterLogout *bool
	LogoutLingerUser        *string

	nextTerm   atomic.Int64
	nextPID    atomic.Int64
	seq        int64
	terminais  map[string]*Terminal
	assinantes []chan []byte

	// Hooks para cenários adversos (A1–A7).
	PerderRespostaRun     bool // cria (ou não, se SpawnPending) mas fecha a conexão antes de responder
	SpawnPendingNoRun     bool // marca reason="spawn_pending" no terminal criado
	ErroAntesDeCriarRun   bool // fecha a conexão sem criar nada (lista vazia após resposta perdida)
	ForcarNameTakenUmaVez bool // simula corrida TOCTOU retornando name_taken uma única vez quando name != ""
	ErroListarTerminais   bool // simula falha transitória em terminal.list
	DraftWaitMs           int  // atraso simulado em terminal.send
	SendCalls             int
	KillCalls             int
	RmCalls               int
	// RunStatus/RunReported/RunTela configuram os terminais criados por terminal.run
	// (ex.: simular OSC 7501 idle reportado logo após o start em testes do despacho).
	RunStatus   string
	RunReported bool
	RunTela     string
	// OnRun (opcional, testes): chamado após criar o terminal em terminal.run, permitindo
	// sincronizar um Receptor em memória com a tentativa/identidade física gerada.
	OnRun func(t *Terminal)
}

// Novo cria um servidor hc falso com valores compatíveis com hc 0.1.23.
func Novo(coreID string) *Servidor {
	if coreID == "" {
		coreID = "core-falso-001"
	}
	s := &Servidor{
		CoreID:    coreID,
		CoreName:  "teste-headless",
		Version:   "0.1.23",
		PID:       424242,
		UptimeMs:  12345,
		terminais: map[string]*Terminal{},
	}
	s.nextPID.Store(10000)
	return s
}

// AdicionarTerminal insere ou substitui um terminal no core falso.
func (s *Servidor) AdicionarTerminal(t Terminal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.State == "" {
		t.State = "live"
	}
	if t.PID == 0 {
		t.PID = s.nextPID.Add(1)
	}
	if t.CreatedMs == 0 {
		t.CreatedMs = time.Now().UnixMilli()
	}
	cp := t
	cp.Labels = maps.Clone(t.Labels)
	cp.Env = maps.Clone(t.Env)
	s.terminais[t.Address] = &cp
}

// SimularKeepSubstituicao substitui o ocupante do mesmo address (novo PID/foreground/identity)
// preservando o address (cenário A1: keep recupera novo processo ou shell no mesmo t7).
func (s *Servidor) SimularKeepSubstituicao(addr, novoForeground, novaIdentity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.terminais[addr]; ok {
		t.PID = s.nextPID.Add(1)
		t.CreatedMs = time.Now().UnixMilli()
		t.Foreground = novoForeground
		t.Identity = novaIdentity
		t.Keep = true
		t.State = "live"
		t.Reason = ""
	}
}

// TrocarCoreID simula perda de estado / novo core_id (CA4).
func (s *Servidor) TrocarCoreID(novoID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.CoreID = novoID
}

// EmitirEvento envia uma notificação de evento aos assinantes conectados.
func (s *Servidor) EmitirEvento(seq int64, kind string, t *Terminal, missed bool) {
	s.mu.Lock()
	if seq == 0 {
		s.seq++
		seq = s.seq
	} else if seq > s.seq {
		s.seq = seq
	}
	params := map[string]any{"seq": seq, "kind": kind, "missed": missed}
	if t != nil {
		params["terminal"] = t.wire()
	}
	notif, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "events.event",
		"params":  params,
	})
	subs := append([]chan []byte(nil), s.assinantes...)
	s.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- notif:
		default:
		}
	}
}

// TerminalSnapshot devolve uma cópia do terminal para asserções em testes.
func (s *Servidor) TerminalSnapshot(addr string) (Terminal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.terminais[addr]
	if !ok {
		return Terminal{}, false
	}
	cp := *t
	cp.Labels = maps.Clone(t.Labels)
	cp.Env = maps.Clone(t.Env)
	return cp, true
}

// Adaptador devolve um *runtime.HerdrCore conectado diretamente a este servidor falso.
func (s *Servidor) Adaptador(sessao, dirEstado string) *runtime.HerdrCore {
	return &runtime.HerdrCore{
		Sessao:    sessao,
		DirEstado: dirEstado,
		Conectar: func(ctx context.Context) (*runtime.ConexaoRPC, error) {
			return s.Conectar(ctx), nil
		},
	}
}

// Conectar cria um par de pipes em memória e inicia o loop JSON-RPC 2.0 do hc falso.
func (s *Servidor) Conectar(ctx context.Context) *runtime.ConexaoRPC {
	cliToSrvR, cliToSrvW := io.Pipe()
	srvToCliR, srvToCliW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer srvToCliW.Close()
		s.servir(ctx, cliToSrvR, srvToCliW)
	}()
	return runtime.NovaConexaoRPC(cliToSrvW, srvToCliR, func() error {
		_ = cliToSrvW.Close()
		_ = cliToSrvR.Close()
		_ = srvToCliR.Close()
		<-done
		return nil
	})
}

func (s *Servidor) servir(ctx context.Context, r io.Reader, w io.Writer) {
	var writeMu sync.Mutex
	enviar := func(b []byte) bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err := w.Write(append(b, '\n'))
		return err == nil
	}
	subCh := make(chan []byte, 64)
	stopSub := make(chan struct{})
	var subAtivo bool
	defer func() {
		close(stopSub)
		if subAtivo {
			s.removerAssinante(subCh)
		}
	}()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		if req.Method == "events.subscribe" && !subAtivo {
			subAtivo = true
			s.adicionarAssinante(subCh)
			go func() {
				for {
					select {
					case <-ctx.Done():
						return
					case <-stopSub:
						return
					case b := <-subCh:
						if !enviar(b) {
							return
						}
					}
				}
			}()
		}
		res, rpcErr, encerrar := s.tratar(req.Method, req.Params)
		if encerrar {
			return
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = res
		}
		b, _ := json.Marshal(resp)
		if !enviar(b) {
			return
		}
	}
}

func (s *Servidor) adicionarAssinante(ch chan []byte) {
	s.mu.Lock()
	s.assinantes = append(s.assinantes, ch)
	s.mu.Unlock()
}

func (s *Servidor) removerAssinante(ch chan []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.assinantes {
		if c == ch {
			s.assinantes = append(s.assinantes[:i], s.assinantes[i+1:]...)
			return
		}
	}
}

func (s *Servidor) tratar(metodo string, raw json.RawMessage) (any, map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch metodo {
	case "hello":
		// Fiel ao hc 0.1.23 (achado R2 #3): hello NÃO inclui pid nem uptime_ms!
		return map[string]any{
			"core":                       map[string]any{"id": s.CoreID, "name": s.CoreName},
			"version":                    s.Version,
			"generation":                 1,
			"framed":                     false,
			"keeps_running_after_logout": s.KeepsRunningAfterLogout,
			"logout_linger_user":         s.LogoutLingerUser,
		}, nil, false

	case "server.status":
		live, finished := 0, 0
		for _, t := range s.terminais {
			if t.State == "finished" {
				finished++
			} else {
				live++
			}
		}
		return map[string]any{
			"core":                       map[string]any{"id": s.CoreID, "name": s.CoreName},
			"version":                    s.Version,
			"pid":                        s.PID,
			"uptime_ms":                  s.UptimeMs,
			"live":                       live,
			"finished":                   finished,
			"keeps_running_after_logout": s.KeepsRunningAfterLogout,
			"logout_linger_user":         s.LogoutLingerUser,
		}, nil, false

	case "terminal.list":
		if s.ErroListarTerminais {
			return nil, map[string]any{"code": -32000, "message": "unavailable", "data": map[string]any{"kind": "unavailable"}}, false
		}
		var p struct {
			All bool `json:"all"`
		}
		_ = json.Unmarshal(raw, &p)
		list := make([]map[string]any, 0, len(s.terminais))
		for _, t := range s.terminais {
			if !p.All && t.State == "finished" {
				continue
			}
			list = append(list, t.wire())
		}
		return map[string]any{"terminals": list, "machines": []any{}, "hidden_finished": 0}, nil, false

	case "terminal.get":
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(raw, &p)
		t, ok := s.terminais[p.Terminal]
		if !ok {
			return nil, map[string]any{"code": -32004, "message": "terminal not found: " + p.Terminal}, false
		}
		return t.wire(), nil, false

	case "terminal.run":
		if s.ErroAntesDeCriarRun {
			return nil, nil, true
		}
		var p struct {
			Name          string            `json:"name"`
			Argv          []string          `json:"argv"`
			Cwd           string            `json:"cwd"`
			Env           map[string]string `json:"env"`
			Labels        map[string]string `json:"labels"`
			Parent        string            `json:"parent"`
			OutliveParent bool              `json:"outlive_parent"`
			NoNotify      bool              `json:"no_notify"`
			Keep          bool              `json:"keep"`
			Rm            bool              `json:"rm"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.Name != "" {
			if !nomeTerminalHCValido(p.Name) {
				return nil, map[string]any{"code": -32602, "message": "invalid_params", "data": map[string]any{"kind": "invalid_params"}}, false
			}
			if s.ForcarNameTakenUmaVez {
				s.ForcarNameTakenUmaVez = false
				return nil, map[string]any{"code": -32000, "message": "name_taken", "data": map[string]any{"kind": "name_taken"}}, false
			}
			for _, existente := range s.terminais {
				if existente.State == "live" && existente.Name == p.Name {
					return nil, map[string]any{"code": -32000, "message": "name_taken", "data": map[string]any{"kind": "name_taken"}}, false
				}
			}
		}
		n := s.nextTerm.Add(1)
		addr := fmt.Sprintf("t%d", n)
		reason := ""
		if s.SpawnPendingNoRun {
			reason = "spawn_pending"
		}
		t := &Terminal{
			Address:       addr,
			Name:          p.Name,
			PID:           s.nextPID.Add(1),
			CreatedMs:     time.Now().UnixMilli(),
			State:         "live",
			Reason:        reason,
			Labels:        maps.Clone(p.Labels),
			Parent:        p.Parent,
			OutliveParent: p.OutliveParent,
			NoNotify:      p.NoNotify,
			Keep:          p.Keep,
			Rm:            p.Rm,
			Cwd:           p.Cwd,
			Argv:          append([]string(nil), p.Argv...),
			Env:           maps.Clone(p.Env),
			StatusState:   s.RunStatus,
			Reported:      s.RunReported,
			Tela:          s.RunTela,
		}
		s.terminais[addr] = t
		if s.OnRun != nil {
			s.OnRun(t)
		}
		if s.PerderRespostaRun {
			return nil, nil, true
		}
		return t.wire(), nil, false

	case "terminal.kill":
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(raw, &p)
		t, ok := s.terminais[p.Terminal]
		if !ok {
			return nil, map[string]any{"code": -32004, "message": "terminal not found"}, false
		}
		s.KillCalls++
		t.State = "finished"
		t.Reason = "killed"
		return t.wire(), nil, false

	case "terminal.rm":
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(raw, &p)
		t, ok := s.terminais[p.Terminal]
		if !ok {
			return nil, map[string]any{"code": -32004, "message": "terminal not found"}, false
		}
		if t.State != "finished" {
			return nil, map[string]any{"code": -32002, "message": "cannot rm live terminal"}, false
		}
		s.RmCalls++
		delete(s.terminais, p.Terminal)
		return map[string]any{"removed": true}, nil, false

	case "terminal.label":
		var p struct {
			Terminal string            `json:"terminal"`
			Labels   map[string]string `json:"labels"`
		}
		_ = json.Unmarshal(raw, &p)
		t, ok := s.terminais[p.Terminal]
		if !ok {
			return nil, map[string]any{"code": -32004, "message": "terminal not found"}, false
		}
		if t.Labels == nil {
			t.Labels = map[string]string{}
		}
		for k, v := range p.Labels {
			if v == "" {
				delete(t.Labels, k)
			} else {
				t.Labels[k] = v
			}
		}
		return t.wire(), nil, false

	case "terminal.read":
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(raw, &p)
		t, ok := s.terminais[p.Terminal]
		if !ok {
			return nil, map[string]any{"code": -32004, "message": "terminal not found"}, false
		}
		return map[string]any{"text": t.Tela, "screen": t.Tela}, nil, false

	case "terminal.send":
		s.SendCalls++
		return map[string]any{"turn": 1, "started": nil, "wait": false}, nil, false

	case "events.subscribe":
		list := make([]map[string]any, 0, len(s.terminais))
		for _, t := range s.terminais {
			list = append(list, t.wire())
		}
		return map[string]any{
			"channel":   "ch-1",
			"seq":       s.seq,
			"terminals": list,
		}, nil, false
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + metodo}, false
}

func nomeTerminalHCValido(nome string) bool {
	if len(nome) == 0 || len(nome) > 32 {
		return false
	}
	c0 := nome[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
		return false
	}
	for i := 0; i < len(nome); i++ {
		c := nome[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	// Rejeita formato de endereço de terminal do hc (ex.: t7, t1b).
	if nome[0] == 't' && len(nome) >= 2 && nome[1] >= '0' && nome[1] <= '9' {
		soHex := true
		for i := 1; i < len(nome); i++ {
			c := nome[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				soHex = false
				break
			}
		}
		if soHex {
			return false
		}
	}
	return true
}
