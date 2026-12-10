package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/output"
)

// novoCenarioDoctorCompleto monta um cenário saudável (daemon vivo, servidor ok, plugin ok,
// config ok, herdr 0.9.5, go 1.27.0, git 2.47.0), com opções para remover opcionais ou
// simular versões antigas. Tudo em diretório temporário.
func novoCenarioDoctorCompleto(t *testing.T, incluirOpcionais bool) *cenarioDoctor {
	t.Helper()
	c := novoCenarioDoctor(t)
	bin := filepath.Join(c.home, ".local", "bin")
	// Remove todas as ferramentas criadas pelo helper genérico para controlar exatamente cada uma.
	for _, n := range ferramentasDoctor {
		_ = os.Remove(filepath.Join(bin, n))
	}

	// Herdr falso que responde --version 0.9.5 além de plugin list / config check.
	herdrOrig, err := os.ReadFile(filepath.Join(filepath.Dir(c.cfg), "herdr-falso-copia"))
	_ = herdrOrig
	_ = err
	// Recria wrapper do herdr que responde --version 0.9.5 e delega o resto ao herdr falso original.
	herdrReal := filepath.Join(c.home, "herdr-real")
	{
		dir, env2 := novoHerdrCentral(t)
		_ = dir
		b, rerr := os.ReadFile(env2["ORQ_HERDR_BIN"])
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err := os.WriteFile(herdrReal, b, 0o755); err != nil {
			t.Fatal(err)
		}
		// Garante plugins.json no diretório do herdrReal.
		escrever(t, filepath.Join(dir, "plugins.json"), `{"result":{"plugins":[{"plugin_id":"orq","enabled":true,"plugin_root":"/x/orq"}]}}`)
		c.shell["ORQ_SERVIDOR_URL"] = env2["ORQ_SERVIDOR_URL"]
	}
	scriptFalso(t, filepath.Join(bin, "herdr"), `if [ "$1" = "--version" ]; then echo "herdr 0.9.5"; exit 0; fi
exec '`+herdrReal+`' "$@"
`)
	scriptFalso(t, filepath.Join(bin, "go"), `if [ "$1" = "version" ]; then echo "go version go1.27.0 linux/amd64"; exit 0; fi
exit 0
`)
	scriptFalso(t, filepath.Join(bin, "git"), `if [ "$1" = "--version" ]; then echo "git version 2.47.1"; exit 0; fi
exit 0
`)
	if incluirOpcionais {
		scriptFalso(t, filepath.Join(bin, "gh"), `if [ "$1" = "--version" ]; then echo "gh version 2.65.0"; exit 0; fi
exit 0
`)
		scriptFalso(t, filepath.Join(bin, "glab"), `if [ "$1" = "--version" ]; then echo "glab version 1.52.0"; exit 0; fi
exit 0
`)
		scriptFalso(t, filepath.Join(bin, "taiga"), `if [ "$1" = "--version" ]; then echo "taiga 0.5.0"; exit 0; fi
exit 0
`)
		scriptFalso(t, filepath.Join(bin, "docker"), `if [ "$1" = "--version" ]; then echo "Docker version 27.3.1"; exit 0; fi
exit 0
`)
	} else {
		// Garante que não encontre opcionais do sistema: aponta ORQ_*_BIN para caminho inexistente
		// e limpa PATH para não achar node/npm/npx do host.
		c.shell["ORQ_GH_BIN"] = "/nao/existe/gh"
		c.shell["ORQ_GLAB_BIN"] = "/nao/existe/glab"
		c.shell["ORQ_TAIGA_BIN"] = "/nao/existe/taiga"
		c.shell["ORQ_DOCKER_BIN"] = "/nao/existe/docker"
		c.shell["PATH"] = bin
	}

	c.daemon(map[string]string{
		"HOME":             c.home,
		"USER":             "ana",
		"ORQ_STATE_DIR":    c.estado,
		"ORQ_SERVIDOR_URL": c.shell["ORQ_SERVIDOR_URL"],
	}, time.Now().Add(-10*time.Minute))
	return c
}

func (c *cenarioDoctor) rodarDoctorCompleto(githubAPI string, argsExtra ...string) (int, Doctor, string, string) {
	c.t.Helper()
	var out, errOut bytes.Buffer
	env := func(k string) string { return c.shell[k] }
	comArquivo, arq := ambientePlugin(env)
	a := &App{
		Out:             &out,
		Err:             &errOut,
		Env:             comArquivo,
		envProcesso:     env,
		arquivoEnv:      arq,
		procRaiz:        c.proc,
		confirmarDaemon: c.conf,
		githubAPIURL:    githubAPI,
	}
	args := append([]string{"plugin", "doctor", "--config", c.cfg}, argsExtra...)
	code := a.Run(args)
	var d Doctor
	_ = json.Unmarshal(out.Bytes(), &d)
	return code, d, out.String(), errOut.String()
}

// Critério: sem rede, mostra saúde e dependências; bloco de versões diz que não conseguiu consultar,
// sem falhar o comando.
// Critério: sem gh, taiga ou proxy público, lista como opcionais ausentes com efeito e termina com sucesso.
func TestDoctorSemRedeESemOpcionaisTerminaComSucesso(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, false)
	code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
	if code != 0 || !d.OK {
		t.Fatalf("queria sucesso (exit 0), veio exit %d OK=%v\nerr=%s\nproblemas=%+v", code, d.OK, errOut, d.Problemas)
	}
	if !d.Saude.OK || !d.Saude.Daemon.Ativo || d.Saude.Daemon.Uptime == "" {
		t.Errorf("saúde inesperada: %+v", d.Saude)
	}
	if d.Versoes.ConsultaOK || d.Versoes.ErroConsulta == "" {
		t.Errorf("bloco versões deveria avisar sem rede: %+v", d.Versoes)
	}
	if !d.Dependencias.OK {
		t.Errorf("dependências obrigatórias deveriam estar ok: %+v", d.Dependencias.Obrigatorias)
	}

	opc := map[string]Dependencia{}
	for _, dep := range d.Dependencias.Opcionais {
		opc[dep.Nome] = dep
	}
	for _, nome := range []string{"gh", "glab", "taiga", "proxy publico"} {
		dep, ok := opc[nome]
		if !ok {
			t.Errorf("opcional %q ausente da lista", nome)
			continue
		}
		if dep.Estado != "aviso" || dep.Efeito == "" || dep.ComoInstalar == "" {
			t.Errorf("opcional %q = %+v", nome, dep)
		}
	}
}

// Critério: sem Go ou com Herdr abaixo do mínimo, termina com erro (com código, causa e correção).
func TestDoctorDependenciasObrigatoriasFalham(t *testing.T) {
	t.Run("sem Go", func(t *testing.T) {
		c := novoCenarioDoctorCompleto(t, true)
		c.shell["ORQ_GO_BIN"] = "/nao/existe/go"
		code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
		if code != output.ExitConflict || d.OK || d.Dependencias.OK {
			t.Fatalf("queria erro sem Go: code=%d OK=%v depOK=%v", code, d.OK, d.Dependencias.OK)
		}
		if !strings.Contains(errOut, "dependencia_ausente") {
			t.Errorf("stderr sem código dependencia_ausente: %s", errOut)
		}
	})

	t.Run("Herdr abaixo do mínimo", func(t *testing.T) {
		c := novoCenarioDoctorCompleto(t, true)
		herdrAntigo := filepath.Join(c.home, ".local", "bin", "herdr")
		b, err := os.ReadFile(herdrAntigo)
		if err != nil {
			t.Fatal(err)
		}
		novo := strings.ReplaceAll(string(b), "herdr 0.9.5", "herdr 0.9.2")
		if err := os.WriteFile(herdrAntigo, []byte(novo), 0o755); err != nil {
			t.Fatal(err)
		}
		code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
		if code != output.ExitConflict || d.OK || d.Dependencias.OK {
			t.Fatalf("queria erro com herdr 0.9.2: code=%d OK=%v depOK=%v", code, d.OK, d.Dependencias.OK)
		}
		if !strings.Contains(errOut, "herdr_desatualizado") {
			t.Errorf("stderr sem código herdr_desatualizado: %s", errOut)
		}
	})

	t.Run("Go abaixo do mínimo", func(t *testing.T) {
		c := novoCenarioDoctorCompleto(t, true)
		scriptFalso(t, filepath.Join(c.home, ".local", "bin", "go"), `if [ "$1" = "version" ]; then echo "go version go1.26.9 linux/amd64"; exit 0; fi
exit 0
`)
		code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
		if code != output.ExitConflict || d.OK || d.Dependencias.OK {
			t.Fatalf("queria erro com go 1.26.9: code=%d OK=%v depOK=%v", code, d.OK, d.Dependencias.OK)
		}
		if !strings.Contains(errOut, "go_desatualizado") {
			t.Errorf("stderr sem código go_desatualizado: %s", errOut)
		}
	})
}

// Bloco Versões consulta main de BasisTI/orq, avisa commits atrás e diz o comando exato.
func TestDoctorVersaoRemotaComAtualizacaoDisponivel(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, true)
	// Coloca um `orq` falso no PATH reportando um commit antigo.
	scriptFalso(t, filepath.Join(c.home, ".local", "bin", "orq"), `echo '{"versao":"2026.12.01","commit":"1111111111111111111111111111111111111111","schema":20,"api":3}'`)
	c.shell["PATH"] = filepath.Join(c.home, ".local", "bin")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/BasisTI/orq/commits/main":
			_, _ = fmt.Fprint(w, `{"sha":"2222222222222222222222222222222222222222","commit":{"committer":{"date":"2026-12-10T12:00:00Z"}}}`)
		case strings.HasPrefix(r.URL.Path, "/repos/BasisTI/orq/compare/"):
			_, _ = fmt.Fprint(w, `{"ahead_by":3}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	code, d, _, _ := c.rodarDoctorCompleto(ts.URL)
	if code != 0 || !d.OK {
		t.Fatalf("queria sucesso (exit 0), veio %d OK=%v", code, d.OK)
	}
	if !d.Versoes.ConsultaOK || !d.Versoes.AtualizacaoDisponivel || d.Versoes.CommitsAtras != 3 || d.Versoes.ComandoAtualizar != "orq upgrade" {
		t.Fatalf("bloco versões = %+v", d.Versoes)
	}
	if d.Versoes.Remoto == nil || d.Versoes.Remoto.Versao != "2026.12.10" {
		t.Errorf("remoto = %+v", d.Versoes.Remoto)
	}
}

// Bloco Saúde: daemon.log (com sanitização de segredos), URLs web/pública e tokens válidos/inválidos.
func TestDoctorSaudeLogsURLsETokens(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, true)
	// Grava daemon.log com um erro recente contendo um token que não pode vazar.
	escreverMkdir(t, filepath.Join(c.estado, ArquivoLogDaemon),
		"2026-12-10T10:00:00Z ciclo ok\n2026-12-10T10:01:00Z erro ao consultar: Bearer segredo-super-confidencial\n")

	// URLs web e pública respondendo.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/s/") {
			w.WriteHeader(http.StatusNotFound) // 404 na rota pública significa proxy respondendo
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c.shell["ORQ_WEB_URL"] = srv.URL
	c.shell["ORQ_WEB_PUBLICO_URL"] = srv.URL

	// Simula gh não autenticado (falha em `gh auth status`).
	scriptFalso(t, filepath.Join(c.home, ".local", "bin", "gh"), `if [ "$1" = "--version" ]; then echo "gh version 2.65.0"; exit 0; fi
if [ "$1" = "auth" ]; then echo "token=nao-imprimir-isto" >&2; exit 1; fi
exit 0
`)

	code, d, rawOut, _ := c.rodarDoctorCompleto("http://127.0.0.1:1")
	if code != 0 || !d.OK {
		t.Fatalf("code=%d OK=%v", code, d.OK)
	}
	if strings.Contains(rawOut, "segredo-super-confidencial") || strings.Contains(rawOut, "nao-imprimir-isto") {
		t.Fatalf("doctor vazou segredo na saída: %s", rawOut)
	}
	if len(d.Saude.Daemon.ErrosRecentes) == 0 || !strings.Contains(d.Saude.Daemon.ErrosRecentes[0], "[redigido]") {
		t.Errorf("erros recentes não sanitizados: %+v", d.Saude.Daemon.ErrosRecentes)
	}

	itens := map[string]Item{}
	for _, it := range d.Saude.Itens {
		itens[it.Nome] = it
	}
	if itens["url web"].Estado != "ok" || itens["url publica"].Estado != "ok" {
		t.Errorf("urls: web=%+v pub=%+v", itens["url web"], itens["url publica"])
	}
	if itens["token gh"].Estado != "aviso" || itens["token gh"].Erro == nil || itens["token gh"].Erro.Code != "gh_nao_autenticado" {
		t.Errorf("token gh = %+v", itens["token gh"])
	}
	if itens["token glab"].Estado != "ok" || itens["token taiga"].Estado != "ok" {
		t.Errorf("tokens glab/taiga = %+v / %+v", itens["token glab"], itens["token taiga"])
	}

	// Confere também a formatação em texto com os três blocos.
	codeTxt, _, txtOut, _ := c.rodarDoctorCompleto("http://127.0.0.1:1", "--output", "text")
	if codeTxt != 0 {
		t.Fatalf("texto exit %d", codeTxt)
	}
	for _, secao := range []string{"=== Saúde ===", "=== Versões ===", "=== Dependências ===", "-- Obrigatórias --", "-- Opcionais --"} {
		if !strings.Contains(txtOut, secao) {
			t.Errorf("saída texto sem %q:\n%s", secao, txtOut)
		}
	}
}

// Regressão r1 (Bloqueante): credenciais em userinfo ou query de ORQ_WEB_URL e ORQ_WEB_PUBLICO_URL
// nunca podem aparecer na saída JSON nem na saída texto do doctor.
func TestDoctorSanitizaCredenciaisDeURLsEmTextoEJSON(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	c.shell["ORQ_WEB_URL"] = "http://userweb:segredo-web-123@" + host + "/painel?token=query-web-456"
	c.shell["ORQ_WEB_PUBLICO_URL"] = "http://userpub:segredo-pub-789@" + host + "/?chave=query-pub-000"

	for _, args := range [][]string{{}, {"--output", "text"}} {
		code, _, out, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1", args...)
		if code != 0 {
			t.Fatalf("args=%v exit %d: %s", args, code, errOut)
		}
		combinado := out + "\n" + errOut
		for _, segredo := range []string{"userweb", "segredo-web-123", "query-web-456", "userpub", "segredo-pub-789", "query-pub-000"} {
			if strings.Contains(combinado, segredo) {
				t.Errorf("args=%v vazou %q na saída:\n%s", args, segredo, combinado)
			}
		}
	}
}

// Regressão r1 (Sério): sem rede (Central remota e GitHub ambos inacessíveis), a instalação local
// saudável termina com exit 0 e reporta a indisponibilidade de rede como aviso.
func TestDoctorSemRedeComCentralRemotaInacessivelTerminaComSucesso(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, false)
	c.shell["ORQ_SERVIDOR_URL"] = "http://127.0.0.1:1"
	code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
	if code != 0 || !d.OK || !d.Saude.OK || !d.Dependencias.OK {
		t.Fatalf("queria sucesso sem rede: code=%d OK=%v saude=%v dep=%v\nerr=%s\nproblemas=%+v", code, d.OK, d.Saude.OK, d.Dependencias.OK, errOut, d.Problemas)
	}
	if d.Versoes.ConsultaOK {
		t.Errorf("versões deveria registrar consulta_ok=false sem rede")
	}
	itens := map[string]Item{}
	for _, it := range d.Saude.Itens {
		itens[it.Nome] = it
	}
	if srv := itens["servidor"]; srv.Estado != "aviso" || srv.Erro == nil || srv.Erro.Code != "servidor_indisponivel" {
		t.Errorf("item servidor = %+v", srv)
	}
}

// Regressão r1 (Menor): quando main é antecessor da versão local (status=behind, ahead_by=0),
// o doctor não anuncia atualização nem sugere `orq upgrade`.
func TestDoctorVersaoRemotaMainAntecessorNaoSugereUpgrade(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, true)
	scriptFalso(t, filepath.Join(c.home, ".local", "bin", "orq"), `echo '{"versao":"2026.12.11","commit":"3333333333333333333333333333333333333333","schema":20,"api":3}'`)
	c.shell["PATH"] = filepath.Join(c.home, ".local", "bin")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/BasisTI/orq/commits/main":
			_, _ = fmt.Fprint(w, `{"sha":"2222222222222222222222222222222222222222","commit":{"committer":{"date":"2026-12-10T12:00:00Z"}}}`)
		case strings.HasPrefix(r.URL.Path, "/repos/BasisTI/orq/compare/"):
			_, _ = fmt.Fprint(w, `{"status":"behind","ahead_by":0,"behind_by":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	code, d, _, _ := c.rodarDoctorCompleto(ts.URL)
	if code != 0 || !d.OK {
		t.Fatalf("code=%d OK=%v", code, d.OK)
	}
	if !d.Versoes.ConsultaOK || d.Versoes.AtualizacaoDisponivel || d.Versoes.ComandoAtualizar != "" {
		t.Fatalf("não deveria sugerir upgrade quando main é antecessor: %+v", d.Versoes)
	}
}

// Regressão r2 (Sério): respostas HTTP de erro (502 HTML / 401 HTML) de proxy reverso da Central
// não são "sem rede" e devem falhar o doctor com exit 4 e servidor.estado == "erro".
func TestDoctorRespostaHTTPDeProxyFalhaComExit4(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusUnauthorized} {
		t.Run(fmt.Sprintf("HTTP_%d_HTML", status), func(t *testing.T) {
			c := novoCenarioDoctorCompleto(t, false)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, "<html><body>erro %d do proxy</body></html>", status)
			}))
			defer proxy.Close()
			c.shell["ORQ_SERVIDOR_URL"] = proxy.URL

			code, d, _, _ := c.rodarDoctorCompleto("http://127.0.0.1:1")
			if code != output.ExitConflict || d.OK || d.Saude.OK {
				t.Fatalf("HTTP %d HTML deveria falhar com exit 4: code=%d OK=%v saude=%v", status, code, d.OK, d.Saude.OK)
			}
			itens := map[string]Item{}
			for _, it := range d.Saude.Itens {
				itens[it.Nome] = it
			}
			if srv := itens["servidor"]; srv.Estado != "erro" {
				t.Errorf("item servidor = %+v, queria estado erro", srv)
			}
		})
	}
}

// Regressão r3 (Sério): queda de transporte durante a leitura do corpo de uma resposta HTTP 200
// (ex.: unexpected EOF) é falha de rede e deve manter o doctor em exit 0 com servidor.estado == "aviso".
func TestDoctorQuedaDeTransporteNoCorpoHTTP200MantemAviso(t *testing.T) {
	truncar := func(w http.ResponseWriter) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("ResponseWriter não suporta Hijacker")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"versao\":\"2026")
		_ = buf.Flush()
		_ = conn.Close()
	}

	t.Run("queda em Info", func(t *testing.T) {
		c := novoCenarioDoctorCompleto(t, false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			truncar(w)
		}))
		defer srv.Close()
		c.shell["ORQ_SERVIDOR_URL"] = srv.URL

		code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
		if code != 0 || !d.OK || !d.Saude.OK {
			t.Fatalf("queda em Info deveria manter exit 0: code=%d OK=%v saude=%v err=%s", code, d.OK, d.Saude.OK, errOut)
		}
		itens := map[string]Item{}
		for _, it := range d.Saude.Itens {
			itens[it.Nome] = it
		}
		if srvIt := itens["servidor"]; srvIt.Estado != "aviso" {
			t.Errorf("item servidor = %+v, queria aviso", srvIt)
		}
	})

	t.Run("queda em RPC Snapshot", func(t *testing.T) {
		c := novoCenarioDoctorCompleto(t, false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/versao") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"versao":"2026.12.10","commit":"abc1234","api":1,"schema":1,"banco":{"banco":1}}`)
				return
			}
			truncar(w)
		}))
		defer srv.Close()
		c.shell["ORQ_SERVIDOR_URL"] = srv.URL

		code, d, _, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1")
		if code != 0 || !d.OK || !d.Saude.OK {
			t.Fatalf("queda em RPC Snapshot deveria manter exit 0: code=%d OK=%v saude=%v err=%s", code, d.OK, d.Saude.OK, errOut)
		}
		itens := map[string]Item{}
		for _, it := range d.Saude.Itens {
			itens[it.Nome] = it
		}
		if srvIt := itens["servidor"]; srvIt.Estado != "aviso" {
			t.Errorf("item servidor = %+v, queria aviso", srvIt)
		}
	})
}

// Regressão r2 (Menor): URL malformada sem `//` (ex.: `https:segredo@host`) com Opaque preenchido
// nunca repete a credencial em texto nem em JSON.
func TestDoctorSanitizaURLMalformadaSemBarras(t *testing.T) {
	c := novoCenarioDoctorCompleto(t, true)
	c.shell["ORQ_WEB_URL"] = "https:segredo-opaque-web@host.invalido"
	c.shell["ORQ_WEB_PUBLICO_URL"] = "https:segredo-opaque-pub@host.invalido"

	for _, args := range [][]string{{}, {"--output", "text"}} {
		_, _, out, errOut := c.rodarDoctorCompleto("http://127.0.0.1:1", args...)
		combinado := out + "\n" + errOut
		for _, segredo := range []string{"segredo-opaque-web", "segredo-opaque-pub"} {
			if strings.Contains(combinado, segredo) {
				t.Errorf("args=%v vazou %q na saída:\n%s", args, segredo, combinado)
			}
		}
	}
}
