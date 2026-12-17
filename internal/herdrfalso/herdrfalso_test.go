package herdrfalso

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var (
	binTesteOnce sync.Once
	binTeste     string
	binTesteDir  string
	binTesteErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if binTesteDir != "" {
		_ = os.RemoveAll(binTesteDir)
	}
	os.Exit(code)
}

func compilarBinTeste(t *testing.T) string {
	t.Helper()
	binTesteOnce.Do(func() {
		d, err := os.MkdirTemp("", "herdrfalso-test")
		if err != nil {
			binTesteErr = err
			return
		}
		binTesteDir = d
		binTeste = filepath.Join(d, "herdrfalso")
		out, err := exec.Command("go", "build", "-o", binTeste, "github.com/BasisTI/orq/internal/herdrfalso/cmd/herdrfalso").CombinedOutput()
		if err != nil {
			binTesteErr = fmt.Errorf("%w: %s", err, out)
		}
	})
	if binTesteErr != nil {
		t.Fatalf("compilar herdrfalso: %v", binTesteErr)
	}
	return binTeste
}

func rodarBin(bin, dir string, args ...string) (code int, stdout, stderr string, err error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "ORQ_TEST_HERDR_DIR="+dir)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	if err == nil {
		return 0, outBuf.String(), errBuf.String(), nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), outBuf.String(), errBuf.String(), nil
	}
	return -1, outBuf.String(), errBuf.String(), err
}

func semTemporarios(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ler dir %s: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".estado.json.") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("temporário órfão em %s: %s", dir, entry.Name())
		}
	}
}

// R1.1: Salvar direto em paralelo com estados de tamanhos bem distintos e leitores ativos
// sem passar pela trava. Prova publicação atômica (integridade JSON e ausência de temporários).
func TestSalvarConcorrentePreservaIntegridadeJSON(t *testing.T) {
	dir := t.TempDir()

	curto := &Estado{
		Workspaces: map[string]string{"wA": "curto"},
		Abas:       map[string]*No{"wA:t1": {Pane: "wA:p1"}},
		AbaWS:      map[string]string{"wA:t1": "wA"},
		Panes: map[string]*Pane{
			"wA:p1": {Rotulo: "curto", Nome: "c", Status: "idle", Prompts: []string{"ok"}},
		},
		ProxPane: 1,
		ProxAba:  1,
	}
	longo := &Estado{
		Workspaces: map[string]string{"wA": "longo-" + strings.Repeat("x", 2048)},
		Abas:       map[string]*No{"wA:t1": {Pane: "wA:p1"}},
		AbaWS:      map[string]string{"wA:t1": "wA"},
		Panes: map[string]*Pane{
			"wA:p1": {
				Rotulo:  "longo",
				Nome:    "coord-longo",
				Status:  "idle",
				Fixo:    true,
				Prompts: []string{strings.Repeat("a", 1024), strings.Repeat("b", 1024), strings.Repeat("c", 1024)},
			},
		},
		ProxPane: 7,
		ProxAba:  3,
	}

	validarVersao := func(e *Estado) error {
		p := e.Panes["wA:p1"]
		if p == nil {
			return fmt.Errorf("pane wA:p1 ausente: %+v", e)
		}
		switch p.Rotulo {
		case "curto":
			if len(p.Prompts) != 1 || p.Prompts[0] != "ok" || e.ProxPane != 1 || e.Workspaces["wA"] != "curto" {
				return fmt.Errorf("estado curto inconsistente: %+v / %+v", e, p)
			}
		case "longo":
			if len(p.Prompts) != 3 || !p.Fixo || e.ProxPane != 7 || e.Workspaces["wA"] != longo.Workspaces["wA"] {
				return fmt.Errorf("estado longo inconsistente: %+v / %+v", e, p)
			}
		default:
			return fmt.Errorf("versão desconhecida: rotulo=%q", p.Rotulo)
		}
		return nil
	}

	// Inicializa estado.json antes da disputa para que Ler não interprete ausência como vazio.
	if err := curto.Salvar(dir); err != nil {
		t.Fatalf("salvar inicial: %v", err)
	}

	const escritores = 8
	const iteracoes = 40
	start := make(chan struct{})
	var pronto atomic.Bool
	var wgEscrita, wgLeitura sync.WaitGroup
	errCh := make(chan error, escritores*iteracoes+64)

	for w := 0; w < escritores; w++ {
		est := curto
		if w%2 == 1 {
			est = longo
		}
		wgEscrita.Add(1)
		go func(e *Estado) {
			defer wgEscrita.Done()
			<-start
			for i := 0; i < iteracoes; i++ {
				if err := e.Salvar(dir); err != nil {
					errCh <- fmt.Errorf("Salvar: %w", err)
					return
				}
			}
		}(est)
	}

	var leituras atomic.Int64
	for r := 0; r < 4; r++ {
		wgLeitura.Add(1)
		go func() {
			defer wgLeitura.Done()
			<-start
			for !pronto.Load() {
				e, err := Ler(dir)
				if err != nil {
					errCh <- fmt.Errorf("Ler concorrente: %w", err)
					return
				}
				if err := validarVersao(e); err != nil {
					errCh <- err
					return
				}
				leituras.Add(1)
			}
		}()
	}

	close(start)
	wgEscrita.Wait()
	pronto.Store(true)
	wgLeitura.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}
	if leituras.Load() == 0 {
		t.Fatal("nenhuma leitura concorrente executada")
	}

	final, err := Ler(dir)
	if err != nil {
		t.Fatalf("Ler final: %v", err)
	}
	if err := validarVersao(final); err != nil {
		t.Fatalf("estado final inválido: %v", err)
	}
	semTemporarios(t, dir)
}

// R1.2: Mutações concorrentes entre subprocessos e um escritor determinístico de rótulos
// via Atualizar, junto com consultas e leitores contínuos, sem perder nenhuma alteração.
func TestSubprocessosSemAtualizacaoPerdida(t *testing.T) {
	if !travaEntreProcessos {
		t.Skip("exclusão mútua entre subprocessos exige plataforma com flock")
	}
	bin := compilarBinTeste(t)
	dir := t.TempDir()

	err := Atualizar(dir, func(e *Estado) error {
		e.Workspaces["wA"] = "proj"
		e.Abas["wA:t1"] = &No{Pane: "wA:p1"}
		e.AbaWS["wA:t1"] = "wA"
		e.Panes["wA:p1"] = &Pane{Rotulo: "coord", Nome: "coord", Status: "idle", Fixo: true}
		e.Panes["wA:p2"] = &Pane{Rotulo: "inicial"}
		return nil
	})
	if err != nil {
		t.Fatalf("setup inicial: %v", err)
	}

	const totalPrompts = 20
	start := make(chan struct{})
	var pronto atomic.Bool
	var wgMut, wgAux sync.WaitGroup
	errCh := make(chan error, totalPrompts*2+32)

	// N subprocessos entregando prompts distintos em paralelo.
	for i := 0; i < totalPrompts; i++ {
		wgMut.Add(1)
		go func(idx int) {
			defer wgMut.Done()
			<-start
			msg := fmt.Sprintf("prompt-%02d", idx)
			code, stdout, stderr, err := rodarBin(bin, dir, "agent", "prompt", "wA:p1", msg)
			if err != nil || code != 0 {
				errCh <- fmt.Errorf("agent prompt %s: code=%d err=%v stdout=%q stderr=%q", msg, code, err, stdout, stderr)
			}
		}(i)
	}

	// Escritor sequencial determinístico de rótulo em wA:p2 via Atualizar (processo do teste).
	wgMut.Add(1)
	go func() {
		defer wgMut.Done()
		<-start
		for i := 0; i < 15; i++ {
			rotulo := fmt.Sprintf("passo-%02d", i)
			if i == 14 {
				rotulo = "rotulo-final"
			}
			err := Atualizar(dir, func(e *Estado) error {
				e.Panes["wA:p2"].Rotulo = rotulo
				return nil
			})
			if err != nil {
				errCh <- fmt.Errorf("Atualizar rotulo %s: %w", rotulo, err)
				return
			}
		}
	}()

	// Subprocessos de consulta concorrentes (não podem sobrescrever estado.json).
	for _, consulta := range [][]string{
		{"api", "snapshot"},
		{"agent", "get", "wA:p1"},
		{"pane", "report-metadata", "--pane", "wA:p1", "--key", "orq", "--value", "ok"},
	} {
		wgAux.Add(1)
		go func(args []string) {
			defer wgAux.Done()
			<-start
			for !pronto.Load() {
				code, stdout, stderr, err := rodarBin(bin, dir, args...)
				if err != nil || code != 0 {
					errCh <- fmt.Errorf("consulta %v: code=%d err=%v stdout=%q stderr=%q", args, code, err, stdout, stderr)
					return
				}
			}
		}(consulta)
	}

	// Leitores diretos concorrentes.
	wgAux.Add(1)
	go func() {
		defer wgAux.Done()
		<-start
		for !pronto.Load() {
			if _, err := Ler(dir); err != nil {
				errCh <- fmt.Errorf("Ler durante subprocessos: %w", err)
				return
			}
		}
	}()

	close(start)
	wgMut.Wait()
	pronto.Store(true)
	wgAux.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	final, err := Ler(dir)
	if err != nil {
		t.Fatalf("Ler final: %v", err)
	}
	p1 := final.Panes["wA:p1"]
	if p1 == nil {
		t.Fatal("wA:p1 ausente")
	}
	if p1.Status != "idle" || !p1.Fixo {
		t.Fatalf("agente fixo alterado: status=%q fixo=%v", p1.Status, p1.Fixo)
	}
	if len(p1.Prompts) != totalPrompts {
		t.Fatalf("prompts = %d (%v), queria %d", len(p1.Prompts), p1.Prompts, totalPrompts)
	}
	recebidos := append([]string(nil), p1.Prompts...)
	sort.Strings(recebidos)
	for i := 0; i < totalPrompts; i++ {
		want := fmt.Sprintf("prompt-%02d", i)
		if recebidos[i] != want {
			t.Fatalf("prompt[%d] = %q, queria %q (todos: %v)", i, recebidos[i], want, recebidos)
		}
	}
	p2 := final.Panes["wA:p2"]
	if p2 == nil || p2.Rotulo != "rotulo-final" {
		t.Fatalf("wA:p2 = %+v, queria rotulo-final", p2)
	}
	semTemporarios(t, dir)
}

// R1.2: Consultas e comandos desconhecidos não criam nem persistem estado.json.
func TestConsultasNaoPersistemEstado(t *testing.T) {
	bin := compilarBinTeste(t)
	dir := t.TempDir()

	for _, tc := range []struct {
		args     []string
		wantCode int
	}{
		{[]string{"api", "snapshot"}, 0},
		{[]string{"workspace", "list"}, 0},
		{[]string{"pane", "report-metadata", "--pane", "wA:p1"}, 0},
		{[]string{"agent", "get", "wA:p1"}, 1},
	} {
		code, stdout, stderr, err := rodarBin(bin, dir, tc.args...)
		if err != nil || code != tc.wantCode {
			t.Fatalf("%v: code=%d want=%d err=%v stdout=%q stderr=%q", tc.args, code, tc.wantCode, err, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join(dir, "estado.json")); !os.IsNotExist(err) {
			t.Fatalf("comando somente leitura %v criou estado.json (err=%v)", tc.args, err)
		}
	}
}

// R1.3: Erros parciais de domínio e falhas de persistência descartam a mutação,
// preservam canais/códigos e deixam a trava livre para operações válidas posteriores.
func TestErroParcialEFalhaDePersistencia(t *testing.T) {
	bin := compilarBinTeste(t)

	t.Run("pane_move_target_not_found_descarta_remocao", func(t *testing.T) {
		dir := t.TempDir()
		err := Atualizar(dir, func(e *Estado) error {
			e.Workspaces["wT"] = "central"
			e.Abas["wT:t1"] = &No{Pane: "wT:p1"}
			e.Abas["wT:t2"] = &No{Pane: "wT:p2"}
			e.AbaWS["wT:t1"] = "wT"
			e.AbaWS["wT:t2"] = "wT"
			e.Panes["wT:p1"] = &Pane{Rotulo: "um"}
			e.Panes["wT:p2"] = &Pane{Rotulo: "dois"}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr, err := rodarBin(bin, dir, "pane", "move", "wT:p1", "--tab", "wT:t2", "--target-pane", "wT:p999", "--split", "right")
		if err != nil || code != 1 {
			t.Fatalf("pane move inválido: code=%d err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		if stderr != "" {
			t.Fatalf("stderr inesperado: %q", stderr)
		}
		var resp struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil || resp.Error.Code != "target_not_found" {
			t.Fatalf("stdout = %q, err=%v", stdout, err)
		}

		e, err := Ler(dir)
		if err != nil {
			t.Fatal(err)
		}
		if e.Abas["wT:t1"] == nil || e.Abas["wT:t1"].Pane != "wT:p1" || e.AbaWS["wT:t1"] != "wT" {
			t.Fatalf("aba wT:t1 não foi preservada: abas=%+v abaWS=%+v", e.Abas, e.AbaWS)
		}
		if e.Abas["wT:t2"] == nil || e.Abas["wT:t2"].Pane != "wT:p2" {
			t.Fatalf("aba wT:t2 alterada indevidamente: %+v", e.Abas["wT:t2"])
		}

		// Trava deve estar livre para operação válida posterior.
		code, stdout, stderr, err = rodarBin(bin, dir, "pane", "rename", "wT:p1", "apos-erro")
		if err != nil || code != 0 {
			t.Fatalf("operação posterior falhou: code=%d err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		e, err = Ler(dir)
		if err != nil || e.Panes["wT:p1"].Rotulo != "apos-erro" {
			t.Fatalf("estado posterior = %+v, err=%v", e.Panes["wT:p1"], err)
		}
	})

	t.Run("agent_blocked_em_stderr_sem_gravar", func(t *testing.T) {
		dir := t.TempDir()
		err := Atualizar(dir, func(e *Estado) error {
			e.Panes["wA:p1"] = &Pane{Nome: "coord", Status: "blocked", Prompts: []string{"antes"}}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr, err := rodarBin(bin, dir, "agent", "prompt", "wA:p1", "nao-entregar")
		if err != nil || code != 1 {
			t.Fatalf("agent_blocked: code=%d err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("stdout inesperado em agent_blocked: %q", stdout)
		}
		var resp struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(stderr), &resp); err != nil || resp.Error.Code != "agent_blocked" {
			t.Fatalf("stderr = %q, err=%v", stderr, err)
		}

		e, err := Ler(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Panes["wA:p1"].Prompts) != 1 || e.Panes["wA:p1"].Prompts[0] != "antes" {
			t.Fatalf("prompts alterados após agent_blocked: %v", e.Panes["wA:p1"].Prompts)
		}

		// Trava livre para operação posterior.
		if err := Atualizar(dir, func(e *Estado) error {
			e.Panes["wA:p1"].Status = "idle"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr, err = rodarBin(bin, dir, "agent", "prompt", "wA:p1", "depois")
		if err != nil || code != 0 {
			t.Fatalf("prompt posterior falhou: code=%d err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		e, err = Ler(dir)
		if err != nil || len(e.Panes["wA:p1"].Prompts) != 2 {
			t.Fatalf("prompts posteriores = %v, err=%v", e.Panes["wA:p1"].Prompts, err)
		}
	})

	t.Run("pane_split_ratio_nan_falha_marshal_sem_sucesso_em_stdout", func(t *testing.T) {
		dir := t.TempDir()
		err := Atualizar(dir, func(e *Estado) error {
			e.Workspaces["wT"] = "central"
			e.Abas["wT:t1"] = &No{Pane: "wT:p1"}
			e.AbaWS["wT:t1"] = "wT"
			e.Panes["wT:p1"] = &Pane{Rotulo: "original"}
			e.ProxPane = 1
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr, err := rodarBin(bin, dir, "pane", "split", "wT:p1", "--direction", "right", "--ratio", "NaN")
		if err != nil || code != 90 {
			t.Fatalf("pane split NaN: code=%d want=90 err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("não deveria emitir sucesso em stdout quando Salvar falha: %q", stdout)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatal("esperava diagnóstico em stderr quando Salvar falha")
		}

		e, err := Ler(dir)
		if err != nil {
			t.Fatal(err)
		}
		if e.ProxPane != 1 || len(e.Panes) != 1 || e.Panes["wT:p1"].Rotulo != "original" {
			t.Fatalf("estado original não foi preservado: %+v", e)
		}
		semTemporarios(t, dir)

		// Trava deve estar livre após falha de persistência.
		code, stdout, stderr, err = rodarBin(bin, dir, "pane", "rename", "wT:p1", "apos-nan")
		if err != nil || code != 0 {
			t.Fatalf("operação posterior falhou: code=%d err=%v stdout=%q stderr=%q", code, err, stdout, stderr)
		}
		e, err = Ler(dir)
		if err != nil || e.Panes["wT:p1"].Rotulo != "apos-nan" {
			t.Fatalf("estado posterior = %+v, err=%v", e.Panes["wT:p1"], err)
		}
	})

	t.Run("salvar_rename_recusado_limpa_temporario", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "estado.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		e := &Estado{Workspaces: map[string]string{}, Abas: map[string]*No{}, AbaWS: map[string]string{}, Panes: map[string]*Pane{}}
		if err := e.Salvar(dir); err == nil {
			t.Fatal("esperava erro quando estado.json é um diretório")
		}
		semTemporarios(t, dir)
	})

	t.Run("salvar_dir_inexistente", func(t *testing.T) {
		e := &Estado{Workspaces: map[string]string{}, Abas: map[string]*No{}, AbaWS: map[string]string{}, Panes: map[string]*Pane{}}
		if err := e.Salvar(filepath.Join(t.TempDir(), "nao-existe")); err == nil {
			t.Fatal("esperava erro ao salvar em diretório inexistente")
		}
	})
}
