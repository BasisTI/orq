package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Captura as variáveis de binários reais antes de TestMain/semdaemon.Main limpar ORQ_* do ambiente.
var (
	orqTestBinV9          = os.Getenv("ORQ_TEST_BIN_V9")
	orqTestBinV10         = os.Getenv("ORQ_TEST_BIN_V10")
	orqTestBinV13         = os.Getenv("ORQ_TEST_BIN_V13")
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
	if !strings.Contains(err1, "API v14") || !strings.Contains(err1, "v16 encerrará o suporte") || !strings.Contains(err1, "orq upgrade") {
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

type avisadorControlavel struct {
	mu      sync.Mutex
	ocupado bool
	prompts []pendencias.Destino
}

func (a *avisadorControlavel) Avisar(_ context.Context, d pendencias.Destino, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ocupado {
		return pendencias.ErrOcupado
	}
	a.prompts = append(a.prompts, d)
	return nil
}

func (a *avisadorControlavel) total() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

func TestTransicaoServidorComOndaAtivaERetomadaUnica(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	srvV14URL := apiteste.Servidor(t, banco)

	// Servidor controlado por um handler trocável: começa simulando v13 (aceita só v13) e depois
	// vira para v14 (aceita v10..v14) sobre o mesmo banco Postgres, com onda e pendência ativas.
	var mu sync.RWMutex
	emV14 := false
	switchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		v14 := emV14
		mu.RUnlock()
		if !v14 && (strings.HasPrefix(r.URL.Path, api.RotaRPC) || r.URL.Path == api.RotaAcoes) {
			if r.Header.Get(api.CabecalhoVersao) != "13" {
				api.EscreverErro(w, http.StatusConflict, &output.Error{Code: "servidor_desatualizado", Cause: "simulação v13", Exit: output.ExitConflict})
				return
			}
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, srvV14URL+r.URL.RequestURI(), r.Body)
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
	t.Cleanup(switchSrv.Close)

	// Cliente simulando daemon/coordenador v13 falando com switchSrv.
	cliV13, err := api.Novo(switchSrv.URL, api.Opcoes{
		Maquina:    central.MaquinaLocal{Chave: "maq-transicao", Hostname: "transicao"},
		Transporte: transporteVersaoForcada{base: http.DefaultTransport, versao: 13},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliV13.Close() })

	// Cliente v14 representando a Central respondendo à pendência na nova versão.
	cliV14, err := api.Novo(srvV14URL, api.Opcoes{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cliV14.Close() })

	// Fase 1 (servidor v13): daemon pulsa, registra coordenador, cria onda, reserva capacidade e abre pendência.
	if _, err := cliV13.PulsarMaquina(ctx); err != nil {
		t.Fatalf("pulso fase 1: %v", err)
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
	acoesAntes, err := cliV13.EsperarAcoes(ctx, 0, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("EsperarAcoes inicial: %v", err)
	}

	// Fase 2: servidor vira para v14 com a onda ativa e a pessoa responde à pendência na Central (v14).
	mu.Lock()
	emV14 = true
	mu.Unlock()

	if _, err := cliV14.ResponderPendencia(ctx, nil, refs.Pend{US: usRef, Numero: pend.Numero}, central.Resposta{Texto: "Prosseguir com retomada"}); err != nil {
		t.Fatalf("ResponderPendencia na v14: %v", err)
	}

	// Daemon v13 reconecta no canal de ações e recebe o aviso de pendência respondida.
	acoesDepois, err := cliV13.EsperarAcoes(ctx, acoesAntes.Cursor, 200*time.Millisecond)
	if err != nil || !acoesDepois.Avisos {
		t.Fatalf("EsperarAcoes v13 pós-virada: acoes=%+v err=%v", acoesDepois, err)
	}

	av := &avisadorControlavel{ocupado: true}
	svc := &pendencias.Servico{
		St:        cliV13,
		Av:        av,
		DirEstado: t.TempDir(),
	}
	// Enquanto coordenador está ocupado, não envia prompt nem marca como avisada.
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo ocupado: %v", err)
	}
	if av.total() != 0 {
		t.Fatalf("não deveria enviar prompt com coordenador ocupado: %d", av.total())
	}

	// Coordenador fica idle: entrega exatamente 1 prompt ao pane certo e marca avisada.
	av.mu.Lock()
	av.ocupado = false
	av.mu.Unlock()
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo idle: %v", err)
	}
	if av.total() != 1 || av.prompts[0].Pane != "w1:p1" {
		t.Fatalf("esperava exatamente 1 prompt em w1:p1, veio %+v", av.prompts)
	}
	// Repetição do ciclo após marcação não pode reenviar.
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("ciclo repetido: %v", err)
	}
	if av.total() != 1 {
		t.Fatalf("repetição reenviou prompt: %+v", av.prompts)
	}

	// Coordenador v13 consome a resposta e solicita retomada idempotente; segundo pedido com mesma
	// chave retorna a mesma tentativa sem criar duplicata.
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
	res2, err := cliV13.SolicitarRetomada(ctx, &coord, usRef, pedidoRet)
	if err != nil {
		t.Fatalf("SolicitarRetomada 2 (repetição): %v", err)
	}
	if res2.Retomada == nil || res1.Retomada.ID != res2.Retomada.ID || !res2.JaExiste {
		t.Fatalf("retomada duplicada: res1=%+v res2=%+v", res1, res2)
	}
	// Confirmação pré-envio exclusiva e conclusão.
	pedidoConf := pedidoRet
	pedidoConf.ConfirmarPreEnvio = true
	conf, err := cliV13.SolicitarRetomada(ctx, &coord, usRef, pedidoConf)
	if err != nil || !conf.Autorizada || conf.Retomada == nil || conf.Retomada.TokenEnvio == nil {
		t.Fatalf("confirmação pré-envio: conf=%+v err=%v", conf, err)
	}
	if _, err := cliV13.AtualizarRetomada(ctx, &coord, usRef, central.AtualizacaoRetomada{
		Chave:      pedidoRet.Chave,
		Status:     central.StatusRetomadaEnviada,
		TokenEnvio: conf.Retomada.TokenEnvio,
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
	lista, err := cliV13.ListarRetomadas(ctx, &coord, central.FiltroRetomadas{US: &usRef})
	if err != nil || len(lista) != 1 {
		t.Fatalf("esperava exatamente 1 tentativa de retomada, veio %d (err=%v)", len(lista), err)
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
		{"ORQ_TEST_BIN_V10", orqTestBinV10, 10, true},
		{"ORQ_TEST_BIN_V13", orqTestBinV13, 13, true},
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
			t.Skip("defina ORQ_TEST_BIN_V9, ORQ_TEST_BIN_V10 e ORQ_TEST_BIN_V13 para executar matriz de binários reais")
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("binário %s (%s) indisponível: %v", b.env, p, err)
		}
		// Confere a versão de API reportada pelo próprio binário.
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

	banco := pgteste.Novo(t)
	srvURL := apiteste.Servidor(t, banco)

	for _, b := range ativos {
		stateDir := t.TempDir()
		rodarBin := func(args ...string) (string, error) {
			cmd := exec.Command(b.caminho, append([]string{"--output", "json"}, args...)...)
			cmd.Env = append(os.Environ(),
				api.VarServidor+"="+srvURL,
				"ORQ_STATE_DIR="+stateDir,
			)
			out, err := cmd.CombinedOutput()
			return string(out), err
		}

		// Consulta de versão do binário sempre funciona.
		if out, err := rodarBin("version"); err != nil {
			t.Fatalf("bin v%d version falhou: %v (%s)", b.apiEsp, err, out)
		}
		out, err := rodarBin("coord", "list")
		if b.aceito {
			if err != nil {
				t.Fatalf("bin v%d deveria ser aceito pelo servidor v%d: %v (%s)", b.apiEsp, api.Versao, err, out)
			}
			// Escrita real: registrar coordenador, criar onda, reservar/liberar e abrir/responder pendência.
			nome := "coord-bin-v" + strconv.Itoa(b.apiEsp)
			if out, err := rodarBin("coord", "registrar", nome, "--projeto", "orq", "--pane", "w9:p"+strconv.Itoa(b.apiEsp)); err != nil {
				t.Fatalf("bin v%d coord registrar falhou: %v (%s)", b.apiEsp, err, out)
			}
			ref := strconv.Itoa(500 + b.apiEsp)
			if out, err := rodarBin("--coord", nome, "onda", "criar", "Onda bin v"+strconv.Itoa(b.apiEsp), "--nome", "onda-v"+strconv.Itoa(b.apiEsp), "--us", ref); err != nil {
				t.Fatalf("bin v%d onda criar falhou: %v (%s)", b.apiEsp, err, out)
			}
			if out, err := rodarBin("--coord", nome, "pend", "add", "orq/"+ref, "--tipo", "duvida", "Teste compat v"+strconv.Itoa(b.apiEsp)); err != nil {
				t.Fatalf("bin v%d pend add falhou: %v (%s)", b.apiEsp, err, out)
			}
			if out, err := rodarBin("maquina", "listar"); err != nil {
				t.Fatalf("bin v%d maquina listar falhou: %v (%s)", b.apiEsp, err, out)
			}
		} else {
			if err == nil || !strings.Contains(out, "cliente_desatualizado") {
				t.Fatalf("bin v%d deveria falhar com cliente_desatualizado, err=%v out=%s", b.apiEsp, err, out)
			}
		}
	}
}
