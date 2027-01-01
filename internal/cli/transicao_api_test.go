package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/web"
)

// Captura as variáveis de binários reais antes de TestMain/semdaemon.Main limpar ORQ_* do ambiente.
var (
	orqTestBinV9          = os.Getenv("ORQ_TEST_BIN_V9")
	orqTestBinV10         = os.Getenv("ORQ_TEST_BIN_V10")
	orqTestBinV13         = os.Getenv("ORQ_TEST_BIN_V13")
	orqTestBinV14         = os.Getenv("ORQ_TEST_BIN_V14")
	orqTestBinV15         = os.Getenv("ORQ_TEST_BIN_V15")
	orqTestBinV16         = os.Getenv("ORQ_TEST_BIN_V16")
	orqTestBinV17         = os.Getenv("ORQ_TEST_BIN_V17")
	orqTestBinV18         = os.Getenv("ORQ_TEST_BIN_V18")
	orqTestBinV19         = os.Getenv("ORQ_TEST_BIN_V19")
	orqTestBinV20         = os.Getenv("ORQ_TEST_BIN_V20")
	orqTestBinV21         = os.Getenv("ORQ_TEST_BIN_V21")
	orqTestBinV22         = os.Getenv("ORQ_TEST_BIN_V22")
	orqTestBinV23         = os.Getenv("ORQ_TEST_BIN_V23")
	orqTestBinV24         = os.Getenv("ORQ_TEST_BIN_V24")
	orqTestBinV25         = os.Getenv("ORQ_TEST_BIN_V25")
	orqTestBinV26         = os.Getenv("ORQ_TEST_BIN_V26")
	orqTestBinV27         = os.Getenv("ORQ_TEST_BIN_V27")
	orqTestBinV28         = os.Getenv("ORQ_TEST_BIN_V28")
	orqTestBinV29         = os.Getenv("ORQ_TEST_BIN_V29")
	orqTestBinV30         = os.Getenv("ORQ_TEST_BIN_V30")
	orqTestExigirBinarios = os.Getenv("ORQ_TEST_EXIGIR_BINARIOS")
)

func TestAvisoAPIComLimitacaoDeFrequenciaSemPoluirJSON(t *testing.T) {
	banco := pgteste.Novo(t)
	srvURL := apiteste.Servidor(t, banco)

	// Proxy que simula um servidor futuro (v15) devolvendo cabeçalhos de aviso antecipado ao cliente v14.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, srvURL+r.URL.RequestURI(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		if resp.StatusCode == http.StatusOK {
			w.Header().Set(api.CabecalhoAPIServidor, "15")
			w.Header().Set(api.CabecalhoAPIMin, "13")
			w.Header().Set(api.CabecalhoAPIAviso, api.ValorAvisoAtualizacao)
			w.Header().Set(api.CabecalhoAPIEncerraEm, "16")
		}
		w.WriteHeader(resp.StatusCode)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		_, _ = w.Write(buf.Bytes())
	}))
	t.Cleanup(proxy.Close)

	stateDir := t.TempDir()
	base := time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC)
	agora := base
	rodar := func(dir string) (int, string, string) {
		var out, errOut bytes.Buffer
		env := map[string]string{
			api.VarServidor: proxy.URL,
			"ORQ_STATE_DIR": dir,
		}
		app := &App{
			In:          strings.NewReader(""),
			Out:         &out,
			Err:         &errOut,
			Env:         func(k string) string { return env[k] },
			nowAvisoAPI: func() time.Time { return agora },
		}
		code := app.Run([]string{"--output", "json", "coord", "list"})
		return code, out.String(), errOut.String()
	}

	// 1ª execução: stdout JSON puro, exit 0, stderr com aviso.
	code, out1, err1 := rodar(stateDir)
	if code != output.ExitOK {
		t.Fatalf("1ª execução: code=%d err=%s", code, err1)
	}
	var coords []central.Coordenador
	if err := json.Unmarshal([]byte(out1), &coords); err != nil {
		t.Fatalf("stdout deixou de ser JSON válido: %v (%q)", err, out1)
	}
	if !strings.Contains(err1, fmt.Sprintf("API v%d", api.Versao)) || !strings.Contains(err1, "v16 encerrará o suporte") || !strings.Contains(err1, "orq upgrade") {
		t.Fatalf("stderr sem aviso esperado: %q", err1)
	}

	// 2ª execução (mesma janela de 6h, novo processo): stderr suprimido, stdout JSON intacto.
	agora = base.Add(10 * time.Minute)
	code, out2, err2 := rodar(stateDir)
	if code != output.ExitOK || err2 != "" {
		t.Fatalf("2ª execução deveria suprimir aviso: code=%d err=%q", code, err2)
	}
	if err := json.Unmarshal([]byte(out2), &coords); err != nil {
		t.Fatalf("2ª stdout JSON inválido: %v", err)
	}

	// 3ª execução (após expirar 6h): emite novamente.
	agora = base.Add(7 * time.Hour)
	code, _, err3 := rodar(stateDir)
	if code != output.ExitOK || !strings.Contains(err3, "orq upgrade") {
		t.Fatalf("3ª execução pós-expiração deveria avisar: code=%d err=%q", code, err3)
	}

	// 4ª execução com arquivo aviso-api.json bloqueado (diretório no lugar do arquivo): não falha e ainda avisa.
	stateBloq := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stateBloq, arquivoAvisoAPI), 0o700); err != nil {
		t.Fatal(err)
	}
	code, out4, err4 := rodar(stateBloq)
	if code != output.ExitOK {
		t.Fatalf("estado indisponível não pode falhar comando: code=%d err=%q", code, err4)
	}
	if err := json.Unmarshal([]byte(out4), &coords); err != nil {
		t.Fatalf("4ª stdout JSON inválido: %v", err)
	}
	if !strings.Contains(err4, "orq upgrade") {
		t.Fatalf("4ª execução deveria avisar mesmo sem disco: %q", err4)
	}
}

// TestRegressaoM1M2LimitadorConcorrenteENull comprova M1 e M2:
// - 64 instâncias independentes concorrentes no mesmo diretório e mesma chave emitem exatamente 1 aviso;
// - 16 instâncias concorrentes com chaves distintas preservam todas as 16 entradas no disco;
// - arquivo aviso-api.json contendo "null" ou JSON corrompido nunca gera panic nem quebra stdout/exit.
func TestRegressaoM1M2LimitadorConcorrenteENull(t *testing.T) {
	// M1a: 64 instâncias independentes concorrentes, mesma chave -> exatamente 1 aviso.
	dir := t.TempDir()
	env := func(k string) string {
		if k == "ORQ_STATE_DIR" {
			return dir
		}
		return ""
	}
	fixo := func() time.Time { return time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC) }
	av := api.AvisoAPI{Servidor: "http://127.0.0.1:8377", ClienteAPI: 14, ServidorAPI: 15, MinimaAPI: 13, EncerraEm: 16}

	var emitidos atomic.Int32
	var wg sync.WaitGroup
	inicio := make(chan struct{})
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			lim := novoLimitadorAvisoAPI(env, central.ComponenteCLI, &buf, fixo)
			<-inicio
			lim.Avisar(av)
			if buf.Len() > 0 {
				emitidos.Add(1)
			}
		}()
	}
	close(inicio)
	wg.Wait()
	if got := emitidos.Load(); got != 1 {
		t.Fatalf("M1a: esperava exatamente 1 aviso entre 64 instâncias concorrentes, vieram %d", got)
	}

	// M1b: 16 instâncias concorrentes com chaves distintas -> nenhuma chave perdida no arquivo.
	dirChaves := t.TempDir()
	envChaves := func(k string) string {
		if k == "ORQ_STATE_DIR" {
			return dirChaves
		}
		return ""
	}
	inicio2 := make(chan struct{})
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var buf bytes.Buffer
			lim := novoLimitadorAvisoAPI(envChaves, central.ComponenteCLI, &buf, fixo)
			<-inicio2
			lim.Avisar(api.AvisoAPI{
				Servidor:    fmt.Sprintf("http://127.0.0.1:%d", 9000+idx),
				ClienteAPI:  14,
				ServidorAPI: 15,
				MinimaAPI:   13,
				EncerraEm:   16,
			})
		}(i)
	}
	close(inicio2)
	wg.Wait()
	raw, err := os.ReadFile(filepath.Join(dirChaves, arquivoAvisoAPI))
	if err != nil {
		t.Fatalf("M1b: ler arquivo: %v", err)
	}
	var salvo map[string]string
	if err := json.Unmarshal(raw, &salvo); err != nil || len(salvo) != 16 {
		t.Fatalf("M1b: esperava 16 chaves preservadas sem perda, veio %d (err=%v)", len(salvo), err)
	}

	// M2: aviso-api.json contendo "null" e JSON corrompido -> sem panic, emite aviso e regrava válido.
	for _, conteudo := range []string{"null", "{invalido"} {
		dirNull := t.TempDir()
		if err := os.WriteFile(filepath.Join(dirNull, arquivoAvisoAPI), []byte(conteudo), 0o600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		lim := novoLimitadorAvisoAPI(func(k string) string {
			if k == "ORQ_STATE_DIR" {
				return dirNull
			}
			return ""
		}, central.ComponenteCLI, &buf, fixo)
		lim.Avisar(av)
		if !strings.Contains(buf.String(), "orq upgrade") {
			t.Fatalf("M2 (%q): esperava aviso emitido, veio %q", conteudo, buf.String())
		}
	}
}

// transporteVersaoForcada substitui X-Orq-Api para simular um cliente/daemon de versão anterior (ex.: v13)
// falando com o servidor v14.
type transporteVersaoForcada struct {
	base   http.RoundTripper
	versao int
}

func (tv transporteVersaoForcada) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if clone.Header.Get(api.CabecalhoVersao) != "" {
		clone.Header.Set(api.CabecalhoVersao, strconv.Itoa(tv.versao))
	}
	return tv.base.RoundTrip(clone)
}

// storeComFalhaPrimeiraMarcacao envolve api.Central para simular perda da resposta de MarcarAvisada
// uma única vez após o prompt já ter sido aceito pelo Herdr falso.
type storeComFalhaPrimeiraMarcacao struct {
	api.Central
	falharProxima atomic.Bool
	marcacoes     atomic.Int32
}

func (s *storeComFalhaPrimeiraMarcacao) MarcarAvisada(ctx context.Context, a central.Aviso) error {
	s.marcacoes.Add(1)
	if s.falharProxima.Swap(false) {
		return &output.Error{Code: "servidor_sem_resposta", Cause: "perda simulada da confirmação de marcação", Exit: output.ExitUnexpected}
	}
	return s.Central.MarcarAvisada(ctx, a)
}

func (s *storeComFalhaPrimeiraMarcacao) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error {
	if status == central.StatusAvisoEntregue {
		s.marcacoes.Add(1)
		if s.falharProxima.Swap(false) {
			return &output.Error{Code: "servidor_sem_resposta", Cause: "perda simulada da confirmação de marcação", Exit: output.ExitUnexpected}
		}
	}
	return s.Central.ConfirmarEntregaAvisos(ctx, emissor, itens, status, motivo)
}

func portaLivreLoopback(t *testing.T) (string, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_, pStr, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(pStr)
	_ = l.Close()
	return addr, p
}

// subirServidorEmEndereco sobe uma instância real de web.Unificado na porta fixa addr sobre banco.
// Quando exigirV13 é true, simula o servidor de origem v13 exigindo X-Orq-Api == 13.
func subirServidorEmEndereco(t *testing.T, banco, addr string, porta int, tokAuto string, exigirV13 bool) (parar func()) {
	t.Helper()
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	p := oidcfalso.Novo(t)
	auth, err := web.NovaAutenticacao(oidc.Config{Emissor: p.Emissor(), ClientID: oidcfalso.ClientID, Segredo: oidcfalso.Segredo}, apiteste.URLPublica)
	if err != nil {
		t.Fatalf("NovaAutenticacao: %v", err)
	}
	parando := make(chan struct{})
	u := &web.Unificado{
		Central: &web.Servidor{St: st, Auth: auth, Porta: porta, Parando: parando, API: &web.InfoAPI{Versao: "teste"}},
		Publico: &web.Publico{Fonte: st},
	}
	baseHandler := u.Handler()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if exigirV13 && (strings.HasPrefix(r.URL.Path, api.RotaRPC) || r.URL.Path == api.RotaAcoes) {
			if r.Header.Get(api.CabecalhoVersao) != strconv.Itoa(api.VersaoMinima) {
				api.EscreverErro(w, http.StatusConflict, &output.Error{Code: "servidor_desatualizado", Cause: fmt.Sprintf("servidor origem v%d", api.VersaoMinima), Exit: output.ExitConflict})
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Authorization") == "" && tokAuto != "" {
			r.Header.Set("Authorization", "Bearer "+tokAuto)
		}
		baseHandler.ServeHTTP(w, r)
	})
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("listen %s: %v", addr, err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(parando)
			_ = srv.Close()
			_ = l.Close()
			_ = st.Close()
		})
	}
}

// TestTransicaoServidorComOndaAtivaERetomadaUnica comprova S3 / R1.4 ponta a ponta:
// 1) Dois servidores HTTP reais distintos sobre o mesmo Postgres e mesma porta (v13 -> v14);
// 2) Daemon vivo com espera longa aberta interrompida pelo desligamento real do servidor v13;
// 3) Resposta registrada na Central v14 antes da reconexão do daemon;
// 4) Entrega ao Herdr falso real (ocupado -> idle), conferindo referência TG-151#P1 e texto da resposta;
// 5) Perda simulada da confirmação de MarcarAvisada sem segundo prompt no Herdr falso;
// 6) Competição concorrente pela confirmação pré-envio de retomada com exatamente 1 envio real ao executor no Herdr falso.
func TestTransicaoServidorComOndaAtivaERetomadaUnica(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)

	// Prepara usuário e token de máquina no banco compartilhado.
	stInit, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	ana, err := stInit.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := stInit.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-transicao")
	if err != nil {
		t.Fatal(err)
	}
	_ = stInit.Close()

	addr, porta := portaLivreLoopback(t)
	baseURL := "http://" + addr

	// Sobe Servidor 1 (origem v13 real).
	pararV13 := subirServidorEmEndereco(t, banco, addr, porta, tok.Token, true)
	t.Cleanup(pararV13)

	// Herdr falso real com coordenador w1:p1 (inicialmente working) e executor w1:p2 (idle).
	hg := novoHerdrGrade(t)
	est := hg.estado()
	est.Panes["w1:p1"] = &paneFalso{Rotulo: "coord-transicao", Nome: "coord-transicao", Status: "working", Fixo: true}
	est.Panes["w1:p2"] = &paneFalso{Rotulo: "TG-151_Executor", Nome: "tg-151_executor", Status: "idle", Fixo: true}
	hg.salvar(est)
	ferr := enriquecer.Ferramentas{Env: func(k string) string { return hg.env[k] }}

	// Cliente no piso da janela suportada (daemon + coordenador).
	cliV13, err := api.Novo(baseURL, api.Opcoes{
		Maquina:    central.MaquinaLocal{Chave: "maq-transicao", Hostname: "transicao"},
		Transporte: transporteVersaoForcada{base: http.DefaultTransport, versao: api.VersaoMinima},
		Prazo:      5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliV13.Close() })

	// Fase 1 (Servidor v13): pulso, coordenador, onda, reserva + renovação e pendência.
	if _, err := cliV13.PulsarMaquina(ctx); err != nil {
		t.Fatalf("pulso v13: %v", err)
	}
	coord, err := cliV13.RegistrarCoord(ctx, central.Registro{Nome: "coord-transicao", Pane: "w1:p1", Workspace: "w1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	usRef := refs.US{Projeto: "orq", Ref: 151}
	onda, err := cliV13.CriarOnda(ctx, coord, central.NovaOnda{
		Titulo: "Onda transição",
		Nome:   "onda-transicao",
		US:     []refs.US{usRef},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	papel := "implementacao"
	paneAlvo := "w1:p2"
	statusExec := "exec"
	rodada1 := 1
	rsv, err := cliV13.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID:           onda.ID,
		US:               &usRef,
		Classe:           central.ClasseExecutor,
		Papel:            papel,
		Dono:             "coord-transicao",
		ChaveIdempotente: "rsv-transicao",
		TTLMS:            60_000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	rsv, err = cliV13.RenovarReserva(ctx, &coord, central.PedidoRenovacao{
		ID:       rsv.ID,
		Dono:     "coord-transicao",
		Geracao:  rsv.Geracao,
		PaneID:   &paneAlvo,
		StatusUS: &statusExec,
		Papel:    &papel,
		Rodada:   &rodada1,
	})
	if err != nil {
		t.Fatalf("RenovarReserva: %v", err)
	}
	pend, err := cliV13.AbrirPendencia(ctx, &coord, usRef, "decisao", "Confirmar retomada?", "w1:p1")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}

	// Estabelece cursor inicial e abre espera longa REAL contra o Servidor 1 (v13).
	ac0, err := cliV13.EsperarAcoes(ctx, 0, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("EsperarAcoes inicial: %v", err)
	}
	type resEspera struct {
		a   central.Acoes
		err error
	}
	esperaCh := make(chan resEspera, 1)
	inicioEspera := time.Now()
	go func() {
		a, err := cliV13.EsperarAcoes(ctx, ac0.Cursor, 15*time.Second)
		esperaCh <- resEspera{a: a, err: err}
	}()
	// Aguarda um instante mínimo para a requisição entrar na espera longa do Servidor 1 e derruba o Servidor 1!
	time.Sleep(150 * time.Millisecond)
	pararV13()
	select {
	case rEsp := <-esperaCh:
		// O desligamento pode derrubar o socket (err != nil) ou soltar a espera graciosamente via s.Parando
		// devolvendo Acoes vazias muito antes do prazo de 15s.
		if rEsp.err == nil && (rEsp.a.Alguma() || time.Since(inicioEspera) >= 5*time.Second) {
			t.Fatalf("espera longa não foi interrompida pela queda do Servidor 1: acoes=%+v dur=%s", rEsp.a, time.Since(inicioEspera))
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout aguardando interrupção da espera longa do Servidor 1")
	}

	// Sobe Servidor 2 (v14 real) na MESMA porta e MESMO Postgres, e responde à pendência na Central v14
	// ANTES de o daemon reconectar.
	pararV14 := subirServidorEmEndereco(t, banco, addr, porta, tok.Token, false)
	t.Cleanup(pararV14)

	cliV14, err := api.Novo(baseURL, api.Opcoes{Prazo: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliV14.Close() })
	if _, err := cliV14.ResponderPendencia(ctx, nil, refs.Pend{US: usRef, Numero: pend.Numero}, central.Resposta{Texto: "Prosseguir com retomada"}); err != nil {
		t.Fatalf("ResponderPendencia na v14: %v", err)
	}

	// Daemon v13 reconecta no canal de ações do Servidor 2 (v14) com o cursor anterior e recebe Avisos=true.
	acDepois, err := cliV13.EsperarAcoes(ctx, ac0.Cursor, 2*time.Second)
	if err != nil || !acDepois.Avisos {
		t.Fatalf("EsperarAcoes pós-troca: acoes=%+v err=%v", acDepois, err)
	}

	// Serviço de pendências com Herdr falso real + falha simulada na 1ª MarcarAvisada (perda de confirmação).
	envStore := &storeComFalhaPrimeiraMarcacao{Central: cliV13}
	envStore.falharProxima.Store(true)
	svc := &pendencias.Servico{
		St:        envStore,
		Av:        pendencias.Herdr{F: ferr},
		DirEstado: t.TempDir(),
	}

	// Coordenador ocupado (working): 0 prompts no Herdr falso.
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo ocupado: %v", err)
	}
	if ps := hg.estado().Panes["w1:p1"].Prompts; len(ps) != 0 {
		t.Fatalf("não deveria enviar prompt com coordenador working: %+v", ps)
	}

	// Coordenador fica idle: 1º ciclo entrega 1 prompt ao Herdr falso, grava recibo local em DirEstado,
	// e falha na confirmação de MarcarAvisada (perda simulada).
	est = hg.estado()
	est.Panes["w1:p1"].Status = "idle"
	hg.salvar(est)
	_ = svc.Ciclo(ctx)
	psCoord := hg.estado().Panes["w1:p1"].Prompts
	if len(psCoord) != 1 {
		t.Fatalf("esperava exatamente 1 prompt em w1:p1 após entrega, veio %d: %+v", len(psCoord), psCoord)
	}
	if !strings.Contains(psCoord[0], "TG-151 pendência P1 respondida") || !strings.Contains(psCoord[0], "orq/151#P1") {
		t.Fatalf("prompt entregue ao coordenador não contém referência/estado esperado: %q", psCoord[0])
	}

	// 2º ciclo (repetição após perda da confirmação de marcação): NÃO pode reenviar prompt ao Herdr falso,
	// apenas conclui MarcarAvisada usando o recibo salvo!
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo de recuperação da marcação: %v", err)
	}
	// 3º ciclo após marcação concluída: segue sem reenvio.
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo pós-marcação: %v", err)
	}
	if ps := hg.estado().Panes["w1:p1"].Prompts; len(ps) != 1 {
		t.Fatalf("perda de marcação ou repetição duplicou prompt ao coordenador: %d (%+v)", len(ps), ps)
	}
	if envStore.marcacoes.Load() < 2 {
		t.Fatalf("esperava ao menos 2 chamadas a MarcarAvisada (1 falha + 1 confirmação), houve %d", envStore.marcacoes.Load())
	}

	// Competição concorrente pela confirmação pré-envio e envio real ao executor no Herdr falso!
	pedidoRet := central.PedidoRetomada{
		Chave:      "ret-transicao-p1",
		Rodada:     1,
		Papel:      &papel,
		Modo:       central.ModoRetomadaAutomatica,
		Motivo:     "ocioso_sem_relatorio",
		ReservaID:  &rsv.ID,
		Geracao:    &rsv.Geracao,
		PaneID:     &paneAlvo,
		StatusPane: "idle",
	}
	res1, err := cliV13.SolicitarRetomada(ctx, &coord, usRef, pedidoRet)
	if err != nil || !res1.Autorizada || res1.Retomada == nil {
		t.Fatalf("SolicitarRetomada 1: res=%+v err=%v", res1, err)
	}

	var vencedores atomic.Int32
	var tokenVencedor string
	var muTok sync.Mutex
	var wg sync.WaitGroup
	largada := make(chan struct{})
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pConf := pedidoRet
			pConf.ConfirmarPreEnvio = true
			<-largada
			c, err := cliV13.SolicitarRetomada(ctx, &coord, usRef, pConf)
			if err == nil && c.Autorizada && c.Retomada != nil && c.Retomada.TokenEnvio != nil {
				vencedores.Add(1)
				muTok.Lock()
				tokenVencedor = *c.Retomada.TokenEnvio
				muTok.Unlock()
				// Envio real ao pane do executor no Herdr falso!
				if _, err := ferr.Rodar(ctx, "herdr", "agent", "prompt", paneAlvo, "Retomar TG-151 após resposta TG-151#P1"); err != nil {
					t.Errorf("herdr agent prompt executor: %v", err)
				}
			}
		}()
	}
	close(largada)
	wg.Wait()

	if vencedores.Load() != 1 || tokenVencedor == "" {
		t.Fatalf("competição pré-envio deveria autorizar exatamente 1 envio, houve %d", vencedores.Load())
	}
	if _, err := cliV13.AtualizarRetomada(ctx, &coord, usRef, central.AtualizacaoRetomada{
		Chave:      pedidoRet.Chave,
		Status:     central.StatusRetomadaEnviada,
		TokenEnvio: &tokenVencedor,
	}); err != nil {
		t.Fatalf("AtualizarRetomada enviada: %v", err)
	}
	final, err := cliV13.AtualizarRetomada(ctx, &coord, usRef, central.AtualizacaoRetomada{
		Chave:  pedidoRet.Chave,
		Status: central.StatusRetomadaConcluida,
	})
	if err != nil || final.Status != central.StatusRetomadaConcluida {
		t.Fatalf("AtualizarRetomada concluida: %+v err=%v", final, err)
	}
	// Contagem final real no Herdr falso: exatamente 1 prompt para w1:p1 e 1 prompt para w1:p2!
	if psExec := hg.estado().Panes["w1:p2"].Prompts; len(psExec) != 1 {
		t.Fatalf("esperava exatamente 1 prompt de retomada no executor w1:p2, veio %d (%+v)", len(psExec), psExec)
	}
	lista, err := cliV13.ListarRetomadas(ctx, &coord, central.FiltroRetomadas{US: &usRef})
	if err != nil || len(lista) != 1 {
		t.Fatalf("esperava exatamente 1 tentativa de retomada, veio %d (err=%v)", len(lista), err)
	}
}

func esperarHTTP(t *testing.T, url string, prazo time.Duration) {
	t.Helper()
	fim := time.Now().Add(prazo)
	for time.Now().Before(fim) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("servidor não respondeu 200 em %s dentro de %s", url, prazo)
}

func pararProcesso(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func TestMatrizBinariosReaisPublicados(t *testing.T) {
	exigir := orqTestExigirBinarios == "1"
	bins := []struct {
		env    string
		valor  string
		apiEsp int
		aceito bool
	}{
		{"ORQ_TEST_BIN_V9", orqTestBinV9, 9, false},
		{"ORQ_TEST_BIN_V10", orqTestBinV10, 10, false},
		{"ORQ_TEST_BIN_V13", orqTestBinV13, 13, false},
		{"ORQ_TEST_BIN_V14", orqTestBinV14, 14, false},
		{"ORQ_TEST_BIN_V15", orqTestBinV15, 15, false},
		{"ORQ_TEST_BIN_V16", orqTestBinV16, 16, false},
		{"ORQ_TEST_BIN_V17", orqTestBinV17, 17, false},
		{"ORQ_TEST_BIN_V18", orqTestBinV18, 18, true},
		{"ORQ_TEST_BIN_V19", orqTestBinV19, 19, true},
		{"ORQ_TEST_BIN_V20", orqTestBinV20, 20, true},
		{"ORQ_TEST_BIN_V21", orqTestBinV21, 21, true},
		{"ORQ_TEST_BIN_V22", orqTestBinV22, 22, true},
		{"ORQ_TEST_BIN_V23", orqTestBinV23, 23, true},
		{"ORQ_TEST_BIN_V24", orqTestBinV24, 24, true},
		{"ORQ_TEST_BIN_V25", orqTestBinV25, 25, true},
		{"ORQ_TEST_BIN_V26", orqTestBinV26, 26, true},
		{"ORQ_TEST_BIN_V27", orqTestBinV27, 27, true},
		{"ORQ_TEST_BIN_V28", orqTestBinV28, 28, true},
		{"ORQ_TEST_BIN_V29", orqTestBinV29, 29, true},
		{"ORQ_TEST_BIN_V30", orqTestBinV30, 30, true},
	}
	var ativos []struct {
		caminho string
		apiEsp  int
		aceito  bool
	}
	for _, b := range bins {
		p := strings.TrimSpace(b.valor)
		if p == "" {
			if exigir {
				t.Fatalf("variável obrigatória %s não definida", b.env)
			}
			t.Skip("defina ORQ_TEST_BIN_V9, ORQ_TEST_BIN_V10, ORQ_TEST_BIN_V13 e ORQ_TEST_BIN_V14 para executar matriz de binários reais")
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("binário %s (%s) indisponível: %v", b.env, p, err)
		}
		out, err := exec.Command(p, "--output", "json", "version").CombinedOutput()
		if err != nil {
			t.Fatalf("%s version falhou: %v (%s)", p, err, string(out))
		}
		var info struct {
			API int `json:"api"`
		}
		if err := json.Unmarshal(out, &info); err != nil || info.API != b.apiEsp {
			t.Fatalf("%s reportou API %d, esperava %d (saída: %s)", p, info.API, b.apiEsp, string(out))
		}
		ativos = append(ativos, struct {
			caminho string
			apiEsp  int
			aceito  bool
		}{caminho: p, apiEsp: b.apiEsp, aceito: b.aceito})
	}

	// Compila o binário atual (v14) para os testes de troca real de servidor.
	binV14 := filepath.Join(t.TempDir(), "orq-v14")
	if out, err := exec.Command("go", "build", "-o", binV14, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("compilar orq-v14: %v (%s)", err, string(out))
	}

	for _, b := range ativos {
		b := b
		t.Run(fmt.Sprintf("bin_v%d", b.apiEsp), func(t *testing.T) {
			ctx := context.Background()
			banco := pgteste.Novo(t)
			prov := oidcfalso.Novo(t)
			addr, _ := portaLivreLoopback(t)
			baseURL := "http://" + addr

			// Cria usuário e token de máquina no Postgres (usando o servidor v14 primeiro apenas se v9,
			// ou abrindo com o servidor histórico para v10/v13!).
			iniciarServidor := func(bin string) *exec.Cmd {
				cmd := exec.Command(bin, "servidor", "--escuta", addr)
				cmd.Env = append(os.Environ(),
					central.VarBanco+"="+banco,
					"ORQ_OIDC_EMISSOR="+prov.Emissor(),
					"ORQ_OIDC_CLIENT_ID="+oidcfalso.ClientID,
					"ORQ_OIDC_CLIENT_SEGREDO="+oidcfalso.Segredo,
					"ORQ_URL_PUBLICA="+baseURL,
					"ORQ_HEARTBEAT=1s",
					"ORQ_OFFLINE_APOS=10s",
				)
				if err := cmd.Start(); err != nil {
					t.Fatalf("start %s servidor: %v", bin, err)
				}
				esperarHTTP(t, baseURL+"/api/v1/saude", 15*time.Second)
				return cmd
			}

			if !b.aceito {
				// Binário v9 contra servidor v14 real: CLI e partida do daemon recusados com cliente_desatualizado.
				srvV14 := iniciarServidor(binV14)
				t.Cleanup(func() { pararProcesso(srvV14) })

				st, err := central.Open(ctx, banco)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = st.Close() })
				ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
				if err != nil {
					t.Fatal(err)
				}
				tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-v9")
				if err != nil {
					t.Fatal(err)
				}

				stateDir := t.TempDir()
				// Registra máquina com pulso v14 ativo antes de executar o binário v9 real em `central abrir --sem-foco`
				// (Caso A da R2): a consulta v9 recusada não pode derrubar a máquina online nem alterar o daemon v14!
				chaveV9 := "0123456789abcdef0123456789abcdef"
				cliV14Pulso, err := api.Novo(baseURL, api.Opcoes{
					Credencial: credencialFixa(tok.Token),
					Maquina:    central.MaquinaLocal{Chave: chaveV9, Hostname: "host-bin-v9"},
					Componente: central.ComponenteDaemon,
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cliV14Pulso.Close() })
				if _, err := cliV14Pulso.PulsarMaquina(ctx); err != nil {
					t.Fatalf("pulso v14 pré-v9: %v", err)
				}
				if err := os.WriteFile(filepath.Join(stateDir, "maquina.id"), []byte(chaveV9+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}

				cmdCentralV9 := exec.Command(b.caminho, "--output", "json", "central", "abrir", "--sem-foco")
				cmdCentralV9.Env = append(os.Environ(), api.VarServidor+"="+baseURL, "ORQ_TOKEN_MAQUINA="+tok.Token, "ORQ_STATE_DIR="+stateDir)
				outCentralV9, errCentralV9 := cmdCentralV9.CombinedOutput()
				if errCentralV9 == nil || !strings.Contains(string(outCentralV9), "cliente_desatualizado") {
					t.Fatalf("bin v9 central abrir esperava cliente_desatualizado, err=%v out=%s", errCentralV9, string(outCentralV9))
				}
				msPosCentral, err := cliV14Pulso.ListarMaquinas(ctx)
				if err != nil || len(msPosCentral) != 1 || !msPosCentral[0].Online || msPosCentral[0].Compatibilidade == nil || msPosCentral[0].Compatibilidade.Daemon == nil || msPosCentral[0].Compatibilidade.Daemon.Versao != api.Versao {
					t.Fatalf("Caso A (bin v9 central abrir): derrubou ou alterou daemon v14 online: %+v err=%v", msPosCentral, err)
				}

				cmdCLI := exec.Command(b.caminho, "--output", "json", "coord", "list")
				cmdCLI.Env = append(os.Environ(), api.VarServidor+"="+baseURL, "ORQ_TOKEN_MAQUINA="+tok.Token, "ORQ_STATE_DIR="+stateDir)
				outCLI, errCLI := cmdCLI.CombinedOutput()
				if errCLI == nil || !strings.Contains(string(outCLI), "cliente_desatualizado") {
					t.Fatalf("bin v9 CLI esperava cliente_desatualizado, err=%v out=%s", errCLI, string(outCLI))
				}

				// Partida do daemon v9 falha com cliente_desatualizado sem ficar viva.
				cmdDaemon := exec.Command(b.caminho, "daemon", "--tick", "200ms")
				cmdDaemon.Env = append(os.Environ(), api.VarServidor+"="+baseURL, "ORQ_TOKEN_MAQUINA="+tok.Token, "ORQ_STATE_DIR="+stateDir)
				outD, errD := cmdDaemon.CombinedOutput()
				if errD == nil || !strings.Contains(string(outD), "cliente_desatualizado") {
					t.Fatalf("bin v9 daemon esperava cliente_desatualizado, err=%v out=%s", errD, string(outD))
				}
				return
			}

			// v10 e v13: troca REAL de processo servidor (histórico -> v14) sobre o mesmo Postgres,
			// mantendo o processo real do daemon histórico vivo e entregando aviso de pendência ao Herdr falso!
			srvOrig := iniciarServidor(b.caminho)
			pararOrig := func() { pararProcesso(srvOrig) }
			t.Cleanup(pararOrig)

			// Gera usuário e token diretamente no banco já migrado pelo servidor histórico (usando schema da store).
			// Como a store v14 migraria o banco ao abrir, usamos um SQL direto ou subimos após criar o token via SQL!
			// Ainda mais limpo: o servidor histórico já criou as tabelas usuario e token_maquina (migration 0015).
			// Para evitar migrar antes da hora, abrimos uma conexão simples ou geramos token via CLI?
			// Não precisamos: podemos abrir com central.Opcoes? Mais simples: criamos o token com st.GerarTokenMaquina
			// só depois? Não, precisamos do token antes! Podemos usar o próprio `st` com `api`? Não, o `apiteste`
			// usa `st` v14. Vamos verificar: migration 0028 tem `leitor-minimo 17` e `escritor-minimo 19`, então
			// se o banco já tiver schema 28 o servidor histórico (schema 24 ou 27) lê e escreve nele!
			// Porém, para testar a migração real schema 24/27 -> 28, inserimos o token via binário v14 só depois?
			// Melhor: usar `oidcfalso` com token OIDC válido de `prov.Acesso(...)`? O daemon usa ORQ_TOKEN_MAQUINA,
			// e o servidor aceita Bearer OIDC! Vamos usar `ORQ_TOKEN_MAQUINA`? Não, `credencial` só envia o valor
			// de `ORQ_TOKEN_MAQUINA` como `Authorization: Bearer <valor>`, que o servidor valida como OIDC se não
			// começar com `orq_m_`! Testemos: `prov.Acesso` funciona direto em v10, v13 e v14 sem tocar no banco!
			tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})

			hg := novoHerdrGrade(t)
			est := hg.estado()
			est.Panes["w1:p1"] = &paneFalso{Rotulo: "coord-bin", Nome: "coord-bin", Status: "idle", Fixo: true}
			hg.salvar(est)

			stateDir := t.TempDir()
			rodar := func(bin string, args ...string) (string, error) {
				cmd := exec.Command(bin, append([]string{"--output", "json"}, args...)...)
				cmd.Env = append(os.Environ(),
					api.VarServidor+"="+baseURL,
					"ORQ_TOKEN_MAQUINA="+tokOIDC,
					"ORQ_STATE_DIR="+stateDir,
					"ORQ_HERDR_BIN="+hg.env["ORQ_HERDR_BIN"],
					"HERDR_BIN_PATH="+hg.env["ORQ_HERDR_BIN"],
					"HOME="+hg.env["HOME"],
				)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}

			// Sobe o processo REAL do daemon histórico!
			logPath := filepath.Join(t.TempDir(), "daemon.log")
			logFile, err := os.Create(logPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = logFile.Close() })
			cmdDaemon := exec.Command(b.caminho, "daemon", "--tick", "200ms", "--intervalo-remoto", "10s")
			cmdDaemon.Stdout = logFile
			cmdDaemon.Stderr = logFile
			cmdDaemon.Env = append(os.Environ(),
				api.VarServidor+"="+baseURL,
				"ORQ_TOKEN_MAQUINA="+tokOIDC,
				"ORQ_STATE_DIR="+stateDir,
				"ORQ_HERDR_BIN="+hg.env["ORQ_HERDR_BIN"],
				"HERDR_BIN_PATH="+hg.env["ORQ_HERDR_BIN"],
				"HOME="+hg.env["HOME"],
			)
			if err := cmdDaemon.Start(); err != nil {
				t.Fatalf("start daemon v%d: %v", b.apiEsp, err)
			}
			t.Cleanup(func() { pararProcesso(cmdDaemon) })

			// Aguarda a máquina aparecer registrada via heartbeat do daemon histórico.
			prazoMaq := time.Now().Add(10 * time.Second)
			for time.Now().Before(prazoMaq) {
				outM, errM := rodar(b.caminho, "maquina", "listar")
				if errM == nil && strings.Contains(outM, `"online": true`) {
					break
				}
				time.Sleep(150 * time.Millisecond)
			}

			// Cria coordenador, onda, reserva e pendência usando a CLI histórica contra o servidor histórico!
			nomeCoord := fmt.Sprintf("coord-v%d", b.apiEsp)
			argsCoord := []string{"coord", "registrar", nomeCoord, "--projeto", "orq", "--pane", "w1:p1"}
			if b.apiEsp >= 26 {
				argsCoord = append(argsCoord, "--modelo", "claude-opus-4-6")
			}
			if out, err := rodar(b.caminho, argsCoord...); err != nil {
				t.Fatalf("v%d coord registrar: %v (%s)", b.apiEsp, err, out)
			}
			ondaOut, err := rodar(b.caminho, "--coord", nomeCoord, "onda", "criar", fmt.Sprintf("Onda v%d", b.apiEsp), "--nome", fmt.Sprintf("onda-v%d", b.apiEsp), "--us", "151")
			if err != nil {
				t.Fatalf("v%d onda criar: %v (%s)", b.apiEsp, err, ondaOut)
			}
			var ondaResp struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal([]byte(ondaOut), &ondaResp); err != nil || ondaResp.ID == 0 {
				t.Fatalf("v%d parse onda: %v (%s)", b.apiEsp, err, ondaOut)
			}
			if out, err := rodar(b.caminho, "--coord", nomeCoord, "reserva", "criar", strconv.FormatInt(ondaResp.ID, 10), "--us", "orq/151", "--classe", "executor", "--dono", nomeCoord, "--chave", fmt.Sprintf("rsv-v%d", b.apiEsp)); err != nil {
				t.Fatalf("v%d reserva criar: %v (%s)", b.apiEsp, err, out)
			}
			if out, err := rodar(b.caminho, "--coord", nomeCoord, "pend", "add", "orq/151", "--tipo", "decisao", "Confirmar na virada?"); err != nil {
				t.Fatalf("v%d pend add: %v (%s)", b.apiEsp, err, out)
			}

			// TROCA REAL DO SERVIDOR: para o servidor histórico (enquanto daemon histórico segue vivo!)
			// e sobe o servidor v14 real na mesma porta e mesmo Postgres (aplicando migration 0028).
			pararOrig()
			srvV14 := iniciarServidor(binV14)
			t.Cleanup(func() { pararProcesso(srvV14) })

			// Responde à pendência como a Central Web (PorWeb) contra o processo real orq-v14 servidor!
			cliV14Resp, err := api.Novo(baseURL, api.Opcoes{Credencial: credencialFixa(tokOIDC), Prazo: 5 * time.Second})
			if err != nil {
				t.Fatalf("api.Novo v14: %v", err)
			}
			t.Cleanup(func() { _ = cliV14Resp.Close() })
			if _, err := cliV14Resp.ResponderPendencia(ctx, nil, refs.Pend{US: refs.US{Projeto: "orq", Ref: 151}, Numero: 1}, central.Resposta{Texto: "Aprovado na virada"}); err != nil {
				t.Fatalf("v14 ResponderPendencia: %v", err)
			}

			// Aguarda o daemon histórico VIVO reconectar ao servidor v14 e entregar a resposta ao Herdr falso!
			prazoPrompt := time.Now().Add(15 * time.Second)
			var entregue bool
			for time.Now().Before(prazoPrompt) {
				ps := hg.estado().Panes["w1:p1"].Prompts
				for _, txt := range ps {
					if strings.Contains(txt, "TG-151 pendência P1 respondida") && strings.Contains(txt, "orq/151#P1") {
						entregue = true
						break
					}
				}
				if entregue {
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
			if !entregue {
				logBytes, _ := os.ReadFile(logPath)
				t.Fatalf("daemon v%d vivo não entregou resposta após troca de servidor para v14\nprompts=%+v\ndaemon.log:\n%s",
					b.apiEsp, hg.estado().Panes["w1:p1"].Prompts, string(logBytes))
			}

			// Aguarda mais 2 ticks para comprovar ausência de duplicação da resposta!
			time.Sleep(500 * time.Millisecond)
			var nResp int
			for _, txt := range hg.estado().Panes["w1:p1"].Prompts {
				if strings.Contains(txt, "TG-151 pendência P1 respondida") {
					nResp++
				}
			}
			if nResp != 1 {
				t.Fatalf("daemon v%d duplicou aviso da resposta: %d ocorrências (%+v)", b.apiEsp, nResp, hg.estado().Panes["w1:p1"].Prompts)
			}

			// Aguarda o primeiro pulso real (PulsarMaquina) do daemon histórico chegar ao servidor v14
			// pós-migração 0028 (o aviso acima chega antes pelo canal /daemon/acoes, enquanto o
			// heartbeat segue a cadência ORQ_HEARTBEAT=1s). Valida todos os campos estruturados sem
			// enfraquecer a asserção nem recorrer a sleep fixo.
			prazoPulsoV14 := time.Now().Add(10 * time.Second)
			var ultimaSaidaMaq string
			var ultimoErrMaq error
			var pulsoConfirmado bool
			for time.Now().Before(prazoPulsoV14) {
				outMaq, errMaq := rodar(binV14, "maquina", "listar")
				ultimaSaidaMaq, ultimoErrMaq = outMaq, errMaq
				if errMaq == nil {
					var ms []central.Maquina
					if json.Unmarshal([]byte(outMaq), &ms) == nil && len(ms) == 1 {
						m := ms[0]
						if m.Online &&
							m.APICliente == nil &&
							m.APIServidor == nil &&
							m.Compatibilidade != nil &&
							m.Compatibilidade.FaixaMin == api.VersaoMinima &&
							m.Compatibilidade.FaixaMax == api.Versao &&
							m.Compatibilidade.Daemon != nil &&
							m.Compatibilidade.Daemon.Versao == b.apiEsp &&
							m.Compatibilidade.Daemon.Situacao == central.SituacaoAPIAtualizacaoRecomendada &&
							m.Compatibilidade.Daemon.EncerraEm == api.EncerraEm(b.apiEsp) {
							pulsoConfirmado = true
							break
						}
					}
				}
				time.Sleep(150 * time.Millisecond)
			}
			if !pulsoConfirmado {
				logBytes, _ := os.ReadFile(logPath)
				t.Fatalf("primeiro pulso do daemon v%d não foi confirmado na v14 dentro do prazo: err=%v out=%s\ndaemon.log:\n%s",
					b.apiEsp, ultimoErrMaq, ultimaSaidaMaq, string(logBytes))
			}

			// R4 (Origens): executa `orq atualizar --fonte herdr --forcar` da CLI histórica v10/v13
			// passando por um proxy observador contra o servidor v14 e comprova que NENHUMA requisição
			// emitida pela CLI histórica é classificada como "daemon" (incluindo PublicarTokens:
			// LerSessaoHerdr, TokensPublicados, MarcarToken, DesmarcarToken).
			var errOrigens []string
			var muOrig sync.Mutex
			obsProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, api.RotaRPC) || r.URL.Path == api.RotaAcoes {
					orig := api.ClassificarOrigem(r)
					if orig.Componente == central.ComponenteDaemon {
						muOrig.Lock()
						errOrigens = append(errOrigens, fmt.Sprintf("%s -> %+v", r.URL.Path, orig))
						muOrig.Unlock()
					}
				}
				req, err := http.NewRequestWithContext(r.Context(), r.Method, baseURL+r.URL.RequestURI(), r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				req.Header = r.Header.Clone()
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
				defer resp.Body.Close()
				for k, vs := range resp.Header {
					for _, v := range vs {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(resp.StatusCode)
				var buf bytes.Buffer
				_, _ = buf.ReadFrom(resp.Body)
				_, _ = w.Write(buf.Bytes())
			}))
			t.Cleanup(obsProxy.Close)

			cmdAtu := exec.Command(b.caminho, "--output", "json", "atualizar", "--fonte", "herdr", "--forcar")
			cmdAtu.Env = append(os.Environ(),
				api.VarServidor+"="+obsProxy.URL,
				"ORQ_TOKEN_MAQUINA="+tokOIDC,
				"ORQ_STATE_DIR="+stateDir,
				"ORQ_HERDR_BIN="+hg.env["ORQ_HERDR_BIN"],
				"HERDR_BIN_PATH="+hg.env["ORQ_HERDR_BIN"],
				"HOME="+hg.env["HOME"],
			)
			if outAtu, errAtu := cmdAtu.CombinedOutput(); errAtu != nil {
				t.Fatalf("R4 atualizar v%d falhou: %v (%s)", b.apiEsp, errAtu, string(outAtu))
			}
			if len(errOrigens) > 0 {
				t.Fatalf("R4: CLI histórica v%d (`atualizar`) teve RPC classificado como daemon: %v", b.apiEsp, errOrigens)
			}
		})
	}
}

// TestRegressaoR4ViradaNoAtualizarComBinarioV9 reproduz fielmente o cenário R4/R3:
// `orq-v9 atualizar --fonte herdr --forcar` rodando contra `orq-v9 servidor` tem o pedido
// `LerSessaoHerdr` retido enquanto o servidor troca para `orq-v14 servidor` (mesmo Postgres e porta),
// daemon v14 pulsa e CLI v14 consulta. Ao liberar `LerSessaoHerdr` v9 contra o servidor v14,
// a CLI v9 recebe 409 cliente_desatualizado e a máquina permanece online com daemon e CLI v14 intactos.
func TestRegressaoR4ViradaNoAtualizarComBinarioV9(t *testing.T) {
	pV9 := strings.TrimSpace(orqTestBinV9)
	if pV9 == "" {
		if orqTestExigirBinarios == "1" {
			t.Fatalf("ORQ_TEST_BIN_V9 obrigatória não definida")
		}
		t.Skip("defina ORQ_TEST_BIN_V9 para reproduzir virada no atualizar com binário v9 real")
	}
	binV14 := filepath.Join(t.TempDir(), "orq-v14")
	if out, err := exec.Command("go", "build", "-o", binV14, "github.com/BasisTI/orq/cmd/orq").CombinedOutput(); err != nil {
		t.Fatalf("compilar orq-v14: %v (%s)", err, string(out))
	}

	ctx := context.Background()
	banco := pgteste.Novo(t)
	prov := oidcfalso.Novo(t)
	addr, _ := portaLivreLoopback(t)
	baseURL := "http://" + addr

	iniciarServidor := func(bin string) *exec.Cmd {
		cmd := exec.Command(bin, "servidor", "--escuta", addr)
		cmd.Env = append(os.Environ(),
			central.VarBanco+"="+banco,
			"ORQ_OIDC_EMISSOR="+prov.Emissor(),
			"ORQ_OIDC_CLIENT_ID="+oidcfalso.ClientID,
			"ORQ_OIDC_CLIENT_SEGREDO="+oidcfalso.Segredo,
			"ORQ_URL_PUBLICA="+baseURL,
			"ORQ_HEARTBEAT=1s",
			"ORQ_OFFLINE_APOS=10s",
		)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s servidor: %v", bin, err)
		}
		esperarHTTP(t, baseURL+"/api/v1/saude", 15*time.Second)
		return cmd
	}

	srvV9 := iniciarServidor(pV9)
	pararV9 := func() { pararProcesso(srvV9) }
	t.Cleanup(pararV9)

	tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
	hg := novoHerdrGrade(t)
	stateDir := t.TempDir()
	chaveMaq := "fedcba9876543210fedcba9876543210"
	if err := os.WriteFile(filepath.Join(stateDir, "maquina.id"), []byte(chaveMaq+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Proxy que retém a chamada LerSessaoHerdr da CLI v9 até a virada para o servidor v14 concluir.
	chegouLerSessao := make(chan struct{})
	liberarLerSessao := make(chan struct{})
	var onceChegou sync.Once
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api.RotaRPC+"LerSessaoHerdr" {
			onceChegou.Do(func() { close(chegouLerSessao) })
			<-liberarLerSessao
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, baseURL+r.URL.RequestURI(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		_, _ = w.Write(buf.Bytes())
	}))
	t.Cleanup(proxy.Close)

	// Dispara `orq-v9 atualizar --fonte herdr --forcar` contra o proxy.
	resAtuCh := make(chan struct {
		out string
		err error
	}, 1)
	go func() {
		cmd := exec.Command(pV9, "--output", "json", "atualizar", "--fonte", "herdr", "--forcar")
		cmd.Env = append(os.Environ(),
			api.VarServidor+"="+proxy.URL,
			"ORQ_TOKEN_MAQUINA="+tokOIDC,
			"ORQ_STATE_DIR="+stateDir,
			"ORQ_HERDR_BIN="+hg.env["ORQ_HERDR_BIN"],
			"HERDR_BIN_PATH="+hg.env["ORQ_HERDR_BIN"],
			"HOME="+hg.env["HOME"],
		)
		out, err := cmd.CombinedOutput()
		resAtuCh <- struct {
			out string
			err error
		}{out: string(out), err: err}
	}()

	select {
	case <-chegouLerSessao:
	case r := <-resAtuCh:
		t.Fatalf("orq-v9 atualizar terminou antes de LerSessaoHerdr: err=%v out=%s", r.err, r.out)
	case <-time.After(15 * time.Second):
		t.Fatalf("timeout aguardando LerSessaoHerdr de orq-v9 atualizar")
	}

	// Troca o servidor real v9 -> v14 na mesma porta e mesmo Postgres!
	pararV9()
	srvV14 := iniciarServidor(binV14)
	t.Cleanup(func() { pararProcesso(srvV14) })

	// Pulso de daemon v14 + consulta de CLI v14 na mesma máquina.
	cliD14, err := api.Novo(baseURL, api.Opcoes{
		Credencial: credencialFixa(tokOIDC),
		Maquina:    central.MaquinaLocal{Chave: chaveMaq, Hostname: "host-virada"},
		Componente: central.ComponenteDaemon,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliD14.Close() })
	if _, err := cliD14.PulsarMaquina(ctx); err != nil {
		t.Fatalf("pulso daemon v14: %v", err)
	}
	cliC14, err := api.Novo(baseURL, api.Opcoes{
		Credencial: credencialFixa(tokOIDC),
		Maquina:    central.MaquinaLocal{Chave: chaveMaq, Hostname: "host-virada"},
		Componente: central.ComponenteCLI,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliC14.Close() })
	if _, err := cliC14.ListarMaquinas(ctx); err != nil {
		t.Fatalf("CLI v14 ListarMaquinas: %v", err)
	}

	// Libera o pedido LerSessaoHerdr retido da CLI v9 contra o servidor v14!
	close(liberarLerSessao)
	resAtu := <-resAtuCh
	if resAtu.err == nil || !strings.Contains(resAtu.out, "cliente_desatualizado") {
		t.Fatalf("orq-v9 atualizar esperava cliente_desatualizado pós-virada, err=%v out=%s", resAtu.err, resAtu.out)
	}

	// Confere que a máquina permanece online com daemon v14 e CLI v14 intactos!
	ms, err := cliC14.ListarMaquinas(ctx)
	if err != nil || len(ms) != 1 {
		t.Fatalf("ListarMaquinas pós-virada: %+v err=%v", ms, err)
	}
	m := ms[0]
	if !m.Online || m.MotivoOffline != nil || m.APICliente != nil {
		t.Fatalf("R4 ViradaNoAtualizar: recusa de LerSessaoHerdr v9 derrubou máquina online: %+v", m)
	}
	if m.Compatibilidade == nil || m.Compatibilidade.Daemon == nil || m.Compatibilidade.Daemon.Versao != api.Versao || m.Compatibilidade.Daemon.Situacao != central.SituacaoAPIAtual {
		t.Fatalf("R4 ViradaNoAtualizar: recusa alterou daemon v14: %+v", m.Compatibilidade)
	}
	if m.Compatibilidade.CLI == nil || m.Compatibilidade.CLI.Versao != api.Versao || m.Compatibilidade.CLI.Situacao != central.SituacaoAPIAtual {
		t.Fatalf("R4 ViradaNoAtualizar: recusa alterou CLI v14: %+v", m.Compatibilidade)
	}
}

// TestCLIV18AvisoAPISemCorromperJSONStdout comprova com binários reais que cada cliente
// anterior da janela emite o aviso antecipado de API em stderr
// sem corromper o JSON válido emitido em stdout.
func TestCLIV18AvisoAPISemCorromperJSONStdout(t *testing.T) {
	exigir := orqTestExigirBinarios == "1"
	binV17 := strings.TrimSpace(orqTestBinV17)
	binV18 := strings.TrimSpace(orqTestBinV18)
	binV19 := strings.TrimSpace(orqTestBinV19)
	binV20 := strings.TrimSpace(orqTestBinV20)
	binV21 := strings.TrimSpace(orqTestBinV21)
	binV22 := strings.TrimSpace(orqTestBinV22)
	binV23 := strings.TrimSpace(orqTestBinV23)
	binV24 := strings.TrimSpace(orqTestBinV24)
	binV25 := strings.TrimSpace(orqTestBinV25)
	binV26 := strings.TrimSpace(orqTestBinV26)
	binV27 := strings.TrimSpace(orqTestBinV27)
	binV28 := strings.TrimSpace(orqTestBinV28)
	binV29 := strings.TrimSpace(orqTestBinV29)
	binV30 := strings.TrimSpace(orqTestBinV30)
	if binV17 == "" || binV18 == "" || binV19 == "" || binV20 == "" || binV21 == "" || binV22 == "" || binV23 == "" || binV24 == "" || binV25 == "" || binV26 == "" || binV27 == "" || binV28 == "" || binV29 == "" || binV30 == "" {
		if exigir {
			t.Fatalf("ORQ_TEST_BIN_V17 até ORQ_TEST_BIN_V30 são obrigatórios com ORQ_TEST_EXIGIR_BINARIOS=1")
		}
		t.Skip("defina ORQ_TEST_BIN_V17 até ORQ_TEST_BIN_V30 para executar o teste real da CLI v18")
	}

	ctx := context.Background()
	for _, caso := range []struct {
		nome     string
		binCLI   string
		binSrv   string // vazio = servidor in-process atual (v31)
		espAviso string
	}{
		{binCLI: binV17, nome: "cli_v17_contra_srv_v18", binSrv: binV18, espAviso: "fala a v18"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v19", binSrv: binV19, espAviso: "fala a v19"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v20", binSrv: binV20, espAviso: "fala a v20"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v21", binSrv: binV21, espAviso: "fala a v21"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v21", binSrv: binV21, espAviso: "fala a v21"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v21", binSrv: binV21, espAviso: "fala a v21"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v22", binSrv: binV22, espAviso: "fala a v22"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v22", binSrv: binV22, espAviso: "fala a v22"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v22", binSrv: binV22, espAviso: "fala a v22"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v22", binSrv: binV22, espAviso: "fala a v22"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v23", binSrv: binV23, espAviso: "fala a v23"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v23", binSrv: binV23, espAviso: "fala a v23"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v23", binSrv: binV23, espAviso: "fala a v23"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v23", binSrv: binV23, espAviso: "fala a v23"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v23", binSrv: binV23, espAviso: "fala a v23"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v24", binSrv: binV24, espAviso: "fala a v24"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v25", binSrv: binV25, espAviso: "fala a v25"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v26", binSrv: binV26, espAviso: "fala a v26"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV26, nome: "cli_v26_contra_srv_v27", binSrv: binV27, espAviso: "fala a v27"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV26, nome: "cli_v26_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV27, nome: "cli_v27_contra_srv_v28", binSrv: binV28, espAviso: "fala a v28"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV26, nome: "cli_v26_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV27, nome: "cli_v27_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV28, nome: "cli_v28_contra_srv_v29", binSrv: binV29, espAviso: "fala a v29"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV26, nome: "cli_v26_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV27, nome: "cli_v27_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV28, nome: "cli_v28_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV29, nome: "cli_v29_contra_srv_v30", binSrv: binV30, espAviso: "fala a v30"},
		{binCLI: binV18, nome: "cli_v18_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV19, nome: "cli_v19_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV20, nome: "cli_v20_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV21, nome: "cli_v21_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV22, nome: "cli_v22_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV23, nome: "cli_v23_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV24, nome: "cli_v24_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV25, nome: "cli_v25_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV26, nome: "cli_v26_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV27, nome: "cli_v27_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV28, nome: "cli_v28_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV29, nome: "cli_v29_contra_srv_v31", espAviso: "fala a v31"},
		{binCLI: binV30, nome: "cli_v30_contra_srv_v31", espAviso: "fala a v31"},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			banco := pgteste.Novo(t)
			var baseURL, token string
			if caso.binSrv == "" {
				srvURL, _ := apiteste.Autenticado(t, banco)
				baseURL = srvURL
				st, err := central.Open(ctx, banco)
				if err != nil {
					t.Fatalf("central.Open: %v", err)
				}
				defer st.Close()
				ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
				if err != nil {
					t.Fatalf("GarantirUsuario: %v", err)
				}
				tok, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-v18")
				if err != nil {
					t.Fatalf("GerarTokenMaquina: %v", err)
				}
				token = tok.Token
			} else {
				prov := oidcfalso.Novo(t)
				addr, _ := portaLivreLoopback(t)
				baseURL = "http://" + addr
				srvCmd := exec.Command(caso.binSrv, "servidor", "--escuta", addr)
				srvCmd.Env = append(os.Environ(),
					central.VarBanco+"="+banco,
					"ORQ_OIDC_EMISSOR="+prov.Emissor(),
					"ORQ_OIDC_CLIENT_ID="+oidcfalso.ClientID,
					"ORQ_OIDC_CLIENT_SEGREDO="+oidcfalso.Segredo,
					"ORQ_URL_PUBLICA="+baseURL,
				)
				if err := srvCmd.Start(); err != nil {
					t.Fatalf("iniciar servidor histórico: %v", err)
				}
				t.Cleanup(func() { pararProcesso(srvCmd) })
				esperarHTTP(t, baseURL+"/api/v1/saude", 15*time.Second)
				token = prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana"})
			}

			stateDir := t.TempDir()
			cmd := exec.Command(caso.binCLI, "--output", "json", "onda", "list")
			cmd.Env = append(os.Environ(),
				api.VarServidor+"="+baseURL,
				"ORQ_TOKEN_MAQUINA="+token,
				"ORQ_STATE_DIR="+stateDir,
			)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("onda list falhou: %v (stderr=%s stdout=%s)", err, stderr.String(), stdout.String())
			}
			// 1. stdout deve ser JSON 100% válido (zero aviso misturado no stdout).
			var parsed any
			if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &parsed); err != nil {
				t.Fatalf("stdout da CLI corrompido (não é JSON válido): %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String(), "aviso:") {
				t.Fatalf("aviso de API vazou para stdout: %s", stdout.String())
			}
			// 2. stderr deve trazer o aviso antecipado da API mais nova.
			if !strings.Contains(stderr.String(), "aviso:") || !strings.Contains(stderr.String(), caso.espAviso) {
				t.Fatalf("esperava aviso de %s em stderr, veio: %q", caso.espAviso, stderr.String())
			}
		})
	}
}

type credencialFixa string

func (c credencialFixa) Token(context.Context, string) (string, error) { return string(c), nil }

var _ = errors.New
