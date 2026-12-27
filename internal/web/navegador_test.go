//go:build browser

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/BasisTI/orq/internal/pgteste"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Os testes de navegador abrem as telas no Chromium (playwright-core) e falham em qualquer
// violação de CSP e em qualquer erro de console fora da lista de permissões. Fora do go test
// padrão e do CI de PR (spec §8.1): rode com
//
//	ORQ_PLAYWRIGHT=<node_modules/playwright-core> ORQ_CHROMIUM=<chrome> [ORQ_CAPTURAS=<pasta>] \
//	  go test -tags=browser -run Navegador ./internal/web

func ferramentasDoNavegador(t *testing.T) (pw, chrome string) {
	t.Helper()
	pw, chrome = os.Getenv("ORQ_PLAYWRIGHT"), os.Getenv("ORQ_CHROMIUM")
	if pw == "" || chrome == "" {
		t.Skip("defina ORQ_PLAYWRIGHT (pasta do playwright-core) e ORQ_CHROMIUM (executável)")
	}
	return pw, chrome
}

// servirNoNavegador sobe um servidor em loopback sobre o store e devolve o endereço base.
func servirNoNavegador(t *testing.T, st *central.Store, agora func() time.Time) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &Servidor{St: st, Porta: l.Addr().(*net.TCPAddr).Port, Agora: agora}
	// O Chromium chega já logado: o login em si é testado no auth_test.go.
	sessao := autenticar(t, srv)
	h := srv.Handler()
	web := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			r.Header.Set("Cookie", sessao)
		}
		h.ServeHTTP(w, r)
	})}
	go func() { _ = web.Serve(l) }()
	t.Cleanup(func() { _ = web.Close() })
	return fmt.Sprintf("http://127.0.0.1:%d", srv.Porta)
}

func abrirStore(t *testing.T) *central.Store {
	t.Helper()
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type saidaNavegador struct {
	Resumo []struct {
		Aqui   string   `json:"aqui"`
		Aba    string   `json:"abaAtiva"`
		Falhas []string `json:"falhas"`
	} `json:"resumo"`
	Problemas []string `json:"problemas"`
}

// rodarNode executa um script de testdata e devolve o JSON da última linha da saída.
func rodarNode(t *testing.T, env []string, script string, args ...string) saidaNavegador {
	t.Helper()
	ctx, cancelar := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancelar()
	cmd := exec.CommandContext(ctx, "node", append([]string{"testdata/" + script}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	saida, err := cmd.CombinedOutput()
	linhas := strings.Split(strings.TrimSpace(string(saida)), "\n")
	var r saidaNavegador
	if jerr := json.Unmarshal([]byte(linhas[len(linhas)-1]), &r); jerr != nil {
		t.Fatalf("saída do navegador (%s): %v\n%s", script, err, saida)
	}
	return r
}

func TestNavegadorSobAPoliticaDeSeguranca(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	if c := os.Getenv("ORQ_CAPTURAS"); c != "" {
		env = append(env, "ORQ_CAPTURAS="+c)
	}
	// Um diário com duas páginas (ondas 1: 30 eventos sintéticos).
	var es []central.EventoExterno
	for i := 0; i < 30; i++ {
		es = append(es, central.EventoExterno{Tipo: "limpar.removido", Detalhe: map[string]any{"tipo": "worktree", "alvo": fmt.Sprintf("/tmp/exemplo/worktree-%d", i)}})
	}
	if err := st.RegistrarExternos(context.Background(), nil, refsUS("catalogo", 404), es); err != nil {
		t.Fatal(err)
	}
	// Motivo da espera em duas das US com pendência (404 e 78) e não nas outras duas (405 e 513): a
	// barra da US tem de caber no cartão com e sem a linha do motivo (US #100).
	for ref, motivo := range map[int][2]string{404: {"catalogo", "Espera o eSocial publicar o arquivo de validação do salário-paternidade, que o time de integração ainda não liberou"}, 78: {"nuvem", "Espera a carga corrigida"}} {
		if _, _, err := st.DefinirEspera(context.Background(), nil, refsUS(motivo[0], ref), &motivo[1]); err != nil {
			t.Fatal(err)
		}
	}
	// "=<status>" é a página de erro que o teste provoca de propósito.
	caminhos := []string{"/", "/p/catalogo/404/2", "/historico", "/ondas", "/onda/1", "/onda/999=404", "/onda/abc=404", "/central", "/pendencias", "/pendencias?aba=historico", "/pendencias?projeto=nuvem&coord=cais", "/pendencias?projeto=agenda&coord=bussola&onda=4", "/projeto/catalogo", "/projeto/nuvem", "/projeto/faturamento", "/projeto/agenda", "/projeto/nada=404"}

	t.Run("Central", func(t *testing.T) {
		r := rodarNode(t, env, "navegador.mjs", append([]string{servirNoNavegador(t, st, nil)}, caminhos...)...)
		for _, p := range r.Problemas {
			t.Error(p)
		}
		if want := 2*len(caminhos) + 3; len(r.Resumo) != want {
			t.Errorf("páginas abertas = %d, quer %d (%d caminhos × 2 larguras, mais a Central em 3 larguras de barra)", len(r.Resumo), want, len(caminhos))
		}
		for _, p := range r.Resumo {
			t.Logf("%s: aba ativa %q", p.Aqui, p.Aba)
		}
	})

	// Dados vencidos: o relógio do servidor uma hora à frente, sem o daemon renovar o cache.
	t.Run("DadosVencidos", func(t *testing.T) {
		base := servirNoNavegador(t, st, func() time.Time { return time.Now().Add(time.Hour) })
		r := rodarNode(t, append(env, "ORQ_CAPTURA_PREFIXO=vencida-"), "navegador.mjs", base, "/")
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})

	// O callback sem login em andamento: a página 401 com o banner.
	t.Run("LoginRecusado401", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := &Servidor{St: st}
		autenticar(t, srv)
		ctx, cancelar := context.WithCancel(context.Background())
		fim := make(chan error, 1)
		go func() { fim <- srv.Servir(ctx, l) }()
		defer func() { cancelar(); <-fim }()
		r := rodarNode(t, append(env, "ORQ_CAPTURA_PREFIXO=login-"), "navegador.mjs", fmt.Sprintf("http://127.0.0.1:%d", l.Addr().(*net.TCPAddr).Port), "/auth/callback=401")
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})

	t.Run("SemOndas", func(t *testing.T) {
		vz := abrirStore(t)
		if _, err := vz.RegistrarCoord(context.Background(), central.Registro{Nome: "alfa", Pane: "wA:p1", Projeto: "proj"}); err != nil {
			t.Fatal(err)
		}
		base := servirNoNavegador(t, vz, nil)
		r := rodarNode(t, append(env, "ORQ_CAPTURA_PREFIXO=vazia-"), "navegador.mjs", base, "/")
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})

	// S2 (orq #129): nome completo longo do Keycloak em 390 px não pode transbordar nem criar rolagem horizontal.
	t.Run("DonoLongo390", func(t *testing.T) {
		dl := abrirStore(t)
		ctx := context.Background()
		base := servirNoNavegador(t, dl, nil)
		// servirNoNavegador chama autenticar -> GarantirUsuario("ana", "ana"); atualizamos o nome depois.
		u, err := dl.GarantirUsuario(ctx, "ana", "Francisco José de Albuquerque Nascimento Filho")
		if err != nil {
			t.Fatal(err)
		}
		ctxU := central.ComMaquina(central.ComUsuario(ctx, u), central.MaquinaLocal{Chave: "chave-dl", Hostname: "estacao-desenvolvimento-basis-01"})
		if _, err := dl.PulsarMaquina(ctxU); err != nil {
			t.Fatal(err)
		}
		co, err := dl.RegistrarCoord(ctxU, central.Registro{Nome: "aurora", Pane: "wA:p1", Projeto: "catalogo"})
		if err != nil {
			t.Fatal(err)
		}
		us := refsUS("catalogo", 410)
		if _, err := dl.CriarOnda(ctxU, co, central.NovaOnda{Titulo: "Onda com nome de usuário completo longo no Keycloak", US: []refs.US{us}}); err != nil {
			t.Fatal(err)
		}
		if _, err := dl.RegistrarPendencia(ctxU, central.NovaPendencia{US: us, Tipo: "duvida", Titulo: "Verificar quebra de selo com nome longo em celular", Autor: "worker", Detalhe: "## Contexto\nDetalhe.", Slug: "dl", Hash: "hdl"}); err != nil {
			t.Fatal(err)
		}
		r := rodarNode(t, append(env, "ORQ_CAPTURA_PREFIXO=dono-longo-"), "navegador.mjs", base, "/pendencias", "/p/catalogo/410/1")
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})

	// US #133: com 8 projetos abertos + Pendências, a barra de abas não gera rolagem horizontal nem
	// corta Pendências nas larguras desktop (1100, 1280, 1440, 1600) e mantém scroll-margin-top >= altura da barra.
	t.Run("MuitosProjetos", func(t *testing.T) {
		mp := abrirStore(t)
		ctx := context.Background()
		base := servirNoNavegador(t, mp, nil)
		ctxU := daAna(t, ctx, mp)
		projetos := []string{"colabora-dados", "ecm", "identity-hub", "infra-2025", "liven-painel", "orq", "plataforma-iac", "trabalhe-conosco"}
		for i, proj := range projetos {
			co, err := mp.RegistrarCoord(ctxU, central.Registro{Nome: fmt.Sprintf("coord-%d", i+1), Pane: fmt.Sprintf("wA:p%d", i+1), Projeto: proj})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mp.CriarOnda(ctxU, co, central.NovaOnda{Titulo: "Onda de " + proj, US: []refs.US{refsUS(proj, 100+i)}}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := mp.RegistrarPendencia(ctxU, central.NovaPendencia{US: refsUS("trabalhe-conosco", 107), Tipo: "duvida", Titulo: "Pendência com muitas abas", Autor: "worker", Detalhe: "Detalhe.", Slug: "mp", Hash: "hmp"}); err != nil {
			t.Fatal(err)
		}
		r := rodarNode(t, append(env, "ORQ_CAPTURA_PREFIXO=muitos-projetos-"), "navegador.mjs", base, "/", "/projeto/trabalhe-conosco", "/pendencias")
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})
}

// US #136: a experiência no celular (390×844): cabeçalho em uma linha com o menu da conta, aba
// Pendências sempre à vista, alvos de 44 px, idade da pendência, barra da US e a spec; e o cabeçalho
// do desktop sem mudança. A máquina pulsa dez minutos atrás, para estar offline.
func TestNavegadorCelular(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	ctx := context.Background()
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	if c := os.Getenv("ORQ_CAPTURAS"); c != "" {
		env = append(env, "ORQ_CAPTURAS="+c)
	}
	base := servirNoNavegador(t, st, nil)
	u, err := st.GarantirUsuario(ctx, "ana", "Francisco José de Albuquerque Nascimento Filho")
	if err != nil {
		t.Fatal(err)
	}
	ctxU := central.ComMaquina(central.ComUsuario(ctx, u), central.MaquinaLocal{Chave: "chave-cel", Hostname: "estacao-desenvolvimento-basis-01"})
	agora := st.Now
	st.Now = func() time.Time { return agora().Add(-10 * time.Minute) }
	_, err = st.PulsarMaquina(ctxU)
	st.Now = agora
	if err != nil {
		t.Fatal(err)
	}
	projetos := []string{"colabora-dados", "ecm", "identity-hub", "infra-2025", "liven-painel", "orq", "plataforma-iac", "trabalhe-conosco"}
	var ultimo central.Coordenador
	for i, proj := range projetos {
		co, err := st.RegistrarCoord(ctxU, central.Registro{Nome: fmt.Sprintf("coord-%d", i+1), Pane: fmt.Sprintf("wA:p%d", i+1), Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		uss := []refs.US{refsUS(proj, 100+i)}
		if proj == "trabalhe-conosco" {
			uss = append(uss, refsUS(proj, 1234))
		}
		if _, err := st.CriarOnda(ctxU, co, central.NovaOnda{Titulo: "Onda de " + proj, US: uss}); err != nil {
			t.Fatal(err)
		}
		ultimo = co
	}
	us := refsUS("trabalhe-conosco", 107)
	if err := st.GravarCache(ctx, central.FonteTaiga, us.Chave(), central.ValorTaiga{Titulo: "Refinar a experiência no celular da Central web, do cabeçalho à spec, com título longo o bastante para quebrar em duas linhas", Status: "In Progress"}, nil); err != nil {
		t.Fatal(err)
	}
	for i, tipo := range []string{"duvida", "autorizacao"} {
		if _, err := st.RegistrarPendencia(ctxU, central.NovaPendencia{US: us, Tipo: tipo, Titulo: "Pendência do celular com título que ocupa mais de uma linha na tela estreita", Autor: "worker", Detalhe: "## Contexto\nDetalhe.", Slug: fmt.Sprintf("cel%d", i), Hash: fmt.Sprintf("hcel%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	// O caso apertado da primeira linha da pendência (revisão r1): chave longa (TG-1234#P12), tipo
	// "autorizacao" e idade "há 59 min", dentro da US aberta.
	st.Now = func() time.Time { return agora().Add(-59*time.Minute - 30*time.Second) }
	for i := 1; i <= 12; i++ {
		if _, err := st.RegistrarPendencia(ctxU, central.NovaPendencia{US: refsUS("trabalhe-conosco", 1234), Tipo: "autorizacao", Titulo: fmt.Sprintf("Autorização %d com chave longa", i), Autor: "worker", Detalhe: "## Contexto\nDetalhe.", Slug: fmt.Sprintf("longa%d", i), Hash: fmt.Sprintf("hlonga%d", i)}); err != nil {
			st.Now = agora
			t.Fatal(err)
		}
	}
	st.Now = agora
	const pasta = "docs/specs/e/tg-107-celular"
	if _, err := st.RegistrarSpec(ctxU, &ultimo, us, pasta, mrDaSpec, false); err != nil {
		t.Fatal(err)
	}
	largo := "# Spec\n\nTexto da spec.\n\n| Coluna | Descrição longa da coluna | Outra coluna com texto | Mais uma coluna larga | A última coluna da tabela |\n|---|---|---|---|---|\n| valor-um | internal/web/frontend/input.css | internal/web/tmpl/base.html | scripts/build-frontend.sh | internal/web/estatico/app.css |\n\n```\nfnm exec --using=24 sh scripts/build-frontend.sh && npm --prefix internal/web/frontend run contraste && go test -race ./...\n```\n"
	arq := func(caminho, conteudo string, papel string, ordem int) central.ArquivoSpec {
		return central.ArquivoSpec{Caminho: caminho, Papel: papel, Ordem: ordem, Conteudo: conteudo, Tamanho: int64(len(conteudo))}
	}
	if err := st.GravarVersaoSpec(ctxU, us, pasta, mrDaSpec, "cabcabcabcabcabc", true, []central.ArquivoSpec{
		arq(pasta+"/spec.md", largo, central.PapelPasta, 0),
		arq(pasta+"/plano.md", "# Plano\n\nPasso um.", central.PapelPasta, 1),
		arq(pasta+"/decisoes.md", "# Decisões\n\nD1.", central.PapelPasta, 2),
		arq("docs/specs/e/README.md", "# Épico\n\nVisão.", central.PapelEpico, 3),
		arq("docs/specs/e/ref.md", "referência", central.PapelEpico, 4),
	}); err != nil {
		t.Fatal(err)
	}
	r := rodarNode(t, env, "celular.mjs", base, "/p/trabalhe-conosco/107/spec")
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// controle é o canal de teste que muda o banco enquanto o navegador está aberto (o navegador
// não tem como criar onda; a página só responde pendência).
func controle(t *testing.T, st *central.Store) string {
	t.Helper()
	ctx := context.Background()
	mux := http.NewServeMux()
	falha := func(w http.ResponseWriter, err error) {
		if err != nil {
			http.Error(w, err.Error(), 500)
		}
	}
	mux.HandleFunc("/nova-onda", func(w http.ResponseWriter, r *http.Request) {
		co, err := st.RegistrarCoord(ctx, central.Registro{Nome: "aurora", Pane: "wA:p1", Projeto: "catalogo"})
		if err == nil {
			_, err = st.CriarOnda(daAna(t, ctx, st), co, central.NovaOnda{Titulo: "Onda nova do teste", US: []refs.US{{Projeto: "catalogo", Ref: 900}}})
		}
		falha(w, err)
	})
	mux.HandleFunc("/encerrar-onda", func(w http.ResponseWriter, r *http.Request) {
		_, err := st.EncerrarOnda(ctx, "", 8)
		falha(w, err)
	})
	// A pendência é de outra pessoa/coordenador: o teste precisa que ela mude embaixo da página aberta.
	pend := func(r *http.Request) refs.Pend {
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		return refs.Pend{US: refs.US{Projeto: r.URL.Query().Get("proj"), Ref: ref}, Numero: n}
	}
	mux.HandleFunc("/responder", func(w http.ResponseWriter, r *http.Request) {
		_, err := st.ResponderPendencia(ctx, nil, pend(r), central.Resposta{Texto: "respondida por outra pessoa", Por: "outra"})
		falha(w, err)
	})
	nPend := 0
	mux.HandleFunc("/nova-pend", func(w http.ResponseWriter, r *http.Request) {
		nPend++
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		_, err := st.RegistrarPendencia(ctx, central.NovaPendencia{US: refs.US{Projeto: r.URL.Query().Get("proj"), Ref: ref}, Tipo: "duvida", Titulo: "Chegou depois da carga", Autor: "w", Detalhe: "d", Slug: fmt.Sprintf("np%d", nPend), Hash: fmt.Sprintf("np%d", nPend)})
		falha(w, err)
	})
	// O status da US (do coordenador) e o status do Taiga (do cache do daemon) mudam embaixo da página.
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		_, _, err := st.AtualizarStatus(ctx, nil, pend(r).US, central.MudancaStatus{Status: r.URL.Query().Get("status")})
		falha(w, err)
	})
	mux.HandleFunc("/taiga", func(w http.ResponseWriter, r *http.Request) {
		u := pend(r).US
		falha(w, st.GravarCache(ctx, central.FonteTaiga, u.Chave(), central.ValorTaiga{Titulo: "Titulo", Status: r.URL.Query().Get("status"), URL: fmt.Sprintf("https://taiga.exemplo.invalid/project/%s/us/%d", u.Projeto, u.Ref)}, nil))
	})
	mux.HandleFunc("/resolver", func(w http.ResponseWriter, r *http.Request) {
		_, err := st.ResolverPendencia(ctx, nil, pend(r), "resolvida pelo coordenador")
		falha(w, err)
	})
	// Mensagem da pessoa ao coordenador e a resposta dele (avisos do navegador, orq #110).
	mux.HandleFunc("/msg", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.URL.Query().Get("onda"), 10, 64)
		m, err := st.EnviarMensagem(ctx, id, "pergunta da pessoa, texto livre", "ana")
		if err == nil {
			_, _ = fmt.Fprint(w, m.ID)
		}
		falha(w, err)
	})
	mux.HandleFunc("/resp-msg", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		_, err := st.ResponderMensagem(ctx, nil, id, "resposta do coordenador, texto livre")
		falha(w, err)
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + l.Addr().String()
}

// TestNavegadorVivo: o /vivo não apaga a página, não fecha o que está aberto, não apaga o que foi
// digitado e, com a lista diferente da da página (prioridade que muda, onda nova, onda
// encerrada), avisa e segue atualizando só o que a página tem.
func TestNavegadorVivo(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	if c := os.Getenv("ORQ_CAPTURAS"); c != "" {
		env = append(env, "ORQ_CAPTURAS="+c)
	}
	r := rodarNode(t, env, "vivo.mjs", servirNoNavegador(t, st, nil), controle(t, st))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorVivoUS (US #41): estado, status do Taiga e pendência nova aparecem sem recarregar,
// inclusive partindo de "Nenhuma pendência.", e a contagem do título concorda com a lista.
func TestNavegadorVivoUS(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "usvivo.mjs", servirNoNavegador(t, st, nil), controle(t, st))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorRetencao (US #41, r2): o /vivo não troca nem remove a pendência que a pessoa está
// editando; marca como desatualizada e aplica a mudança quando ela fecha o item (casos B, C e D).
func TestNavegadorRetencao(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "retencao.mjs", servirNoNavegador(t, st, nil), controle(t, st))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorPendencias: a pendência no lugar, os erros dentro do formulário sem perder o texto,
// o /vivo que não toca o corpo aberto, a cascata e o Voltar que mantém a página inteira (story 3).
func TestNavegadorPendencias(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	if c := os.Getenv("ORQ_CAPTURAS"); c != "" {
		env = append(env, "ORQ_CAPTURAS="+c)
	}
	r := rodarNode(t, env, "pendencias.mjs", servirNoNavegador(t, st, nil), controle(t, st))
	for _, p := range r.Problemas {
		t.Error(p)
	}
	// O celular: um banco novo, porque responder muda o estado.
	t.Run("Celular", func(t *testing.T) {
		st := abrirStore(t)
		semear(t, context.Background(), st)
		r := rodarNode(t, append(env, "ORQ_LARGURA=390"), "pendencias.mjs", servirNoNavegador(t, st, nil), controle(t, st))
		for _, p := range r.Problemas {
			t.Error(p)
		}
	})
}

// TestNavegadorComposicao: o POST publica só a composição que a página renderizou mais a mudança
// que ele aplicou; o que mudou fora dele (pendência nova, resolvida, onda/projeto que aparece ou
// some) continua sendo avisado pelo /vivo (S1), e a aba antiga move o item (M1).
func TestNavegadorComposicao(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	for _, caso := range []string{"pendência nova", "pendência resolvida por outro", "onda nova", "onda encerrada", "sem mudança alheia", "M1", "M2", "concorrente", "concorrente na Central", "cascata", "voltar", "vivo no meio da fila", "toque repetido", "envio abandonado", "campos fixados"} {
		t.Run(caso, func(t *testing.T) {
			st := abrirStore(t)
			semear(t, context.Background(), st)
			r := rodarNode(t, append(env, "ORQ_CASO="+caso), "composicao.mjs", servirNoNavegador(t, st, nil), controle(t, st))
			for _, p := range r.Problemas {
				t.Error(p)
			}
		})
	}
}

// TestNavegadorRede: o envio que não chega ao servidor (rede caída, resposta que nunca vem, timeout
// do formulário) escreve a mensagem no .erro do formulário, solta os campos e deixa a fila seguir;
// o 409 do servidor não ganha aviso duplicado (spec §5.3).
func TestNavegadorRede(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	for _, caso := range []string{"rede", "rede-primeiro", "pendurado", "pendurado com filtro", "409 sem aviso duplicado"} {
		t.Run(caso, func(t *testing.T) {
			st := abrirStore(t)
			semear(t, context.Background(), st)
			r := rodarNode(t, append(env, "ORQ_CASO="+caso), "rede.mjs", servirNoNavegador(t, st, nil))
			for _, p := range r.Problemas {
				t.Error(p)
			}
		})
	}
}

// TestNavegadorAvisos (orq #110): permissão só pelo clique, pendência e resposta novas notificam
// uma vez com duas abas, o clique leva ao destino. O Notification do navegador é simulado.
func TestNavegadorAvisos(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "avisos.mjs", servirNoNavegador(t, st, nil), controle(t, st))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorOperacao (US #138): o diário em português com os dados brutos sob demanda, a página
// /maquinas (ondas abertas, renomear recolhido, orq upgrade copiável) e o Copiar do token novo, sob a CSP.
func TestNavegadorOperacao(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	ctx := daAna(t, context.Background(), st)
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Uma máquina sem onda e outra com a onda do diário, que depois fala uma API antiga.
	_, err := st.PulsarMaquina(central.ComMaquina(ctx, central.MaquinaLocal{Chave: "chave-mesa", Hostname: "mesa"}))
	ok(err)
	naVelha := central.ComMaquina(ctx, central.MaquinaLocal{Chave: "chave-cedagente", Hostname: "cedagente"})
	_, err = st.PulsarMaquina(naVelha)
	ok(err)
	co, err := st.RegistrarCoord(naVelha, central.Registro{Nome: "aurora", Pane: "wSEGREDO:p1", Workspace: "wsSEGREDO", Projeto: "orq"})
	ok(err)
	us := refsUS("orq", 138)
	o, err := st.CriarOnda(naVelha, co, central.NovaOnda{Titulo: "Melhorias da interface", US: []refs.US{us, refsUS("orq", 137)}})
	ok(err)
	pane, modelo, esforco, papel := "wSEGREDO:p7", "claude-fable-5-2", "medium", "implementacao"
	_, _, err = st.AtualizarStatus(naVelha, &co, us, central.MudancaStatus{Status: "exec", Pane: &pane, Modelo: &modelo, Esforco: &esforco, Papel: &papel})
	ok(err)
	mr := "https://github.com/BasisTI/orq/pull/70"
	_, _, err = st.AdicionarMR(naVelha, &co, us, mr)
	ok(err)
	ok(st.GravarMR(naVelha, mr, central.ValorMR{Estado: "aberta"}, nil))
	motivo := "Espera a revisão do diário terminar, que depende da resposta à pendência sobre o formato dos eventos"
	_, _, err = st.DefinirEspera(naVelha, &co, refsUS("orq", 137), &motivo)
	ok(err)
	p, err := st.AbrirPendencia(naVelha, &co, us, "decisao", "O diário mostra o tipo técnico do evento ao lado do título ou só nos dados brutos?", pane)
	ok(err)
	_, err = st.ResponderPendencia(ctx, nil, refs.Pend{US: us, Numero: p.Numero}, central.Resposta{Texto: "Só nos dados brutos: o título em português basta para quem lê."})
	ok(err)
	_, err = st.EnviarMensagem(ctx, o.ID, "Pode seguir com a revisão quando os checks ficarem verdes.", "")
	ok(err)
	ok(st.RegistrarAPIDesatualizada(naVelha, 5, 6))

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	if c := os.Getenv("ORQ_CAPTURAS"); c != "" {
		env = append(env, "ORQ_CAPTURAS="+c)
	}
	r := rodarNode(t, env, "operacao.mjs", servirNoNavegador(t, st, nil), strconv.FormatInt(o.ID, 10))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

func TestNavegadorConsultas(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "consultas.mjs", servirNoNavegador(t, st, nil))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// O histórico de ondas tem seu próprio template na #165. Conferir o contrato
// dos links e do filtro sem exigir a rota ou a consulta dessa outra US.
func TestNavegadorListaDeOndas(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "consulta_ondas.mjs", servirNoNavegador(t, st, nil))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

func TestNavegadorRecuperacaoConsultas(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	semear(t, context.Background(), st)
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "recuperacao.mjs", servirNoNavegador(t, st, nil))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorPendenciasR2LoteEPaginacao valida no Chromium real os cenários da R2:
// lote parcial/completo em Atuais, 21->20 (pág. 1 e pág. 2 com HX-Replace-Url) e 1->0.
func TestNavegadorPendenciasR2LoteEPaginacao(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st := abrirStore(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return baseT }

	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)

	// Projeto "lote": 1 avulsa + 1 lote de 3 itens.
	coLote, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-lote", Projeto: "lote"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctxAna, coLote, central.NovaOnda{Titulo: "Onda Lote", US: []refs.US{{Projeto: "lote", Ref: 15}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "lote", Ref: 15}, Tipo: "duvida", Titulo: "Avulsa P1", Autor: "worker", Detalhe: "det", Slug: "avulsa-1", Hash: "h1",
	}); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(2 * time.Second) }
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "lote", Ref: 15}, Tipo: "decisao", Titulo: "Lote 3 itens", Autor: "coord", Detalhe: "det lote", Slug: "lote-3",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 3},
		Itens: []central.NovoItemPendencia{
			{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
			{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
			{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Projeto "vinte" (21 abertas) e "vinte2" (21 abertas) e "unico" (1 aberta).
	for idx, spec := range []struct {
		proj string
		ref  int
		qtd  int
	}{
		{"vinte", 10, 21},
		{"vinte2", 20, 21},
		{"unico", 30, 1},
	} {
		co, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + spec.proj, Projeto: spec.proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + spec.proj, US: []refs.US{{Projeto: spec.proj, Ref: spec.ref}}}); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= spec.qtd; i++ {
			st.Now = func() time.Time { return baseT.Add(time.Duration((idx+1)*100+i) * time.Second) }
			if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: spec.proj, Ref: spec.ref}, "duvida", fmt.Sprintf("%s-%02d", spec.proj, i), ""); err != nil {
				t.Fatal(err)
			}
		}
	}

	st.Now = time.Now
	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "r2_lote_paginacao.mjs", servirNoNavegador(t, st, nil))
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorR3MatrizVariantesELayout valida no Chromium real a matriz vinculante V1-V7 da R3,
// o par indivisivel Ondas+Pendencias em 7/8/0/1 projetos (desktop e mobile 360/390) e a preservacao
// de rolagem manual apos carregamento tardio de fontes .woff2.
func TestNavegadorR3MatrizVariantesELayout(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	// 1. Store da matriz V1-V7.
	stM := abrirStore(t)
	stM.Now = func() time.Time { return baseT }
	uAna, err := stM.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)
	for idx, spec := range []struct {
		proj string
		ref  int
		qtd  int
	}{
		{"v1", 10, 21},
		{"v2", 20, 21},
		{"v3", 30, 20},
		{"v4", 40, 1},
		{"v5", 50, 20},
		{"v6", 60, 22},
	} {
		co, err := stM.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + spec.proj, Projeto: spec.proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stM.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + spec.proj, US: []refs.US{{Projeto: spec.proj, Ref: spec.ref}}}); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= spec.qtd; i++ {
			stM.Now = func() time.Time { return baseT.Add(time.Duration((idx+1)*100+i) * time.Second) }
			if _, err := stM.AbrirPendencia(ctxAna, nil, refs.US{Projeto: spec.proj, Ref: spec.ref}, "duvida", fmt.Sprintf("%s-%02d", spec.proj, i), ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	// V7: 1 avulsa + 1 lote de 3 itens.
	coV7, err := stM.RegistrarCoord(ctxAna, central.Registro{Nome: "c-v7", Projeto: "v7"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stM.CriarOnda(ctxAna, coV7, central.NovaOnda{Titulo: "Onda v7", US: []refs.US{{Projeto: "v7", Ref: 70}}}); err != nil {
		t.Fatal(err)
	}
	stM.Now = func() time.Time { return baseT.Add(900 * time.Second) }
	if _, err := stM.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "v7", Ref: 70}, Tipo: "duvida", Titulo: "Avulsa v7", Autor: "worker", Detalhe: "det", Slug: "avulsa-v7", Hash: "hv7",
	}); err != nil {
		t.Fatal(err)
	}
	stM.Now = func() time.Time { return baseT.Add(902 * time.Second) }
	if _, err := stM.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "v7", Ref: 70}, Tipo: "decisao", Titulo: "Lote v7", Autor: "coord", Detalhe: "det lote", Slug: "lote-v7",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 3},
		Itens: []central.NovoItemPendencia{
			{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
			{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
			{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Restaura relogio real antes de criar sessao do servidor.
	stM.Now = time.Now
	baseM := servirNoNavegador(t, stM, nil)

	// Controle minimo para V5: abre pendencia #21 mais recente em v5/50.
	muxCtrl := http.NewServeMux()
	muxCtrl.HandleFunc("/nova-v5", func(w http.ResponseWriter, r *http.Request) {
		_, err := stM.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "v5", Ref: 50}, "duvida", "v5-21-nova", "")
		if err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	lCtrl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtrl := &http.Server{Handler: muxCtrl}
	go srvCtrl.Serve(lCtrl)
	t.Cleanup(func() { _ = srvCtrl.Close() })
	ctrlM := "http://" + lCtrl.Addr().String()

	// Helper para montar stores de layout (0, 1, 7, 8 projetos).
	montarLayout := func(projetos []string) string {
		st := abrirStore(t)
		base := servirNoNavegador(t, st, nil)
		ctxU := daAna(t, ctx, st)
		for i, proj := range projetos {
			co, err := st.RegistrarCoord(ctxU, central.Registro{Nome: fmt.Sprintf("cl-%d", i+1), Pane: fmt.Sprintf("wA:p%d", i+1), Projeto: proj})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CriarOnda(ctxU, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{refsUS(proj, 100+i)}}); err != nil {
				t.Fatal(err)
			}
		}
		if len(projetos) > 0 {
			ultimo := projetos[len(projetos)-1]
			if _, err := st.RegistrarPendencia(ctxU, central.NovaPendencia{
				US: refsUS(ultimo, 100+len(projetos)-1), Tipo: "duvida", Titulo: "Pend layout", Autor: "worker", Detalhe: "Det.", Slug: "lay", Hash: "hlay",
			}); err != nil {
				t.Fatal(err)
			}
		}
		return base
	}

	base7 := montarLayout([]string{"colabora-dados", "identity-hub", "infraestrutura-2025", "liven-painel", "plataforma-iac", "servico-faturamento", "trabalhe-conosco"})
	base8 := montarLayout([]string{"colabora-dados", "ecm", "identity-hub", "infra-2025", "liven-painel", "orq", "plataforma-iac", "trabalhe-conosco"})
	base0 := montarLayout(nil)
	base1 := montarLayout([]string{"orq"})

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "r3_matriz.mjs", baseM, ctrlM, base7, base8, base0, base1)
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorR4RedesenhoA1 valida no Chromium real as variantes V8, V9, V10, V11 e a paridade
// exata Go x JS de composicaoPendenciasDoDom() do redesenho A1.
func TestNavegadorR4RedesenhoA1(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	st := abrirStore(t)
	st.Now = func() time.Time { return baseT }
	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)

	criarOnda := func(proj string, ref int) {
		co, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + proj, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{{Projeto: proj, Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	itensLote := []central.NovoItemPendencia{
		{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
		{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
		{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
	}

	// V8a: saida/10 com 20 abertas (P1..P20).
	criarOnda("saida", 10)
	for i := 1; i <= 20; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(i) * time.Second) }
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "saida", Ref: 10}, "duvida", fmt.Sprintf("saida-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}

	// V8b: retida/10 com 3 abertas (P1..P3).
	criarOnda("retida", 10)
	for i := 1; i <= 3; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(100+i) * time.Second) }
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "retida", Ref: 10}, "duvida", fmt.Sprintf("retida-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}

	// V9: borda/15 com 20 abertas, sendo P2 um lote de 3 decisoes.
	criarOnda("borda", 15)
	for i := 1; i <= 20; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(200+i) * time.Second) }
		if i == 2 {
			if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
				US: refs.US{Projeto: "borda", Ref: 15}, Tipo: "decisao", Titulo: "Lote borda P2", Autor: "coord", Detalhe: "det lote", Slug: "borda-lote",
				Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 4},
				Itens: itensLote,
			}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "borda", Ref: 15}, "duvida", fmt.Sprintf("borda-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}

	// V10: externo/15 com 15 abertas, sendo P2 um lote de 3 decisoes.
	criarOnda("externo", 15)
	for i := 1; i <= 15; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(300+i) * time.Second) }
		if i == 2 {
			if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
				US: refs.US{Projeto: "externo", Ref: 15}, Tipo: "decisao", Titulo: "Lote externo P2", Autor: "coord", Detalhe: "det lote", Slug: "externo-lote",
				Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 4},
				Itens: itensLote,
			}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "externo", Ref: 15}, "duvida", fmt.Sprintf("externo-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	st.Now = time.Now
	base := servirNoNavegador(t, st, nil)

	// Controle para abrir novas pendencias em tempo real (V8a e V9).
	muxCtrl := http.NewServeMux()
	muxCtrl.HandleFunc("/nova", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		qtd, _ := strconv.Atoi(r.URL.Query().Get("qtd"))
		for i := 0; i < qtd; i++ {
			if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: proj, Ref: ref}, "duvida", fmt.Sprintf("%s-nova-%d", proj, i+1), ""); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
	})
	lCtrl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtrl := &http.Server{Handler: muxCtrl}
	go srvCtrl.Serve(lCtrl)
	t.Cleanup(func() { _ = srvCtrl.Close() })
	ctrl := "http://" + lCtrl.Addr().String()

	// V11: store com 8 projetos e 100 pendencias abertas em trabalhe-conosco (badge "100").
	stCem := abrirStore(t)
	baseCem := servirNoNavegador(t, stCem, nil)
	ctxCem := daAna(t, ctx, stCem)
	for i, proj := range []string{"colabora-dados", "ecm", "identity-hub", "infra-2025", "liven-painel", "orq", "plataforma-iac", "trabalhe-conosco"} {
		co, err := stCem.RegistrarCoord(ctxCem, central.Registro{Nome: fmt.Sprintf("cc-%d", i+1), Pane: fmt.Sprintf("wA:p%d", i+1), Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stCem.CriarOnda(ctxCem, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{refsUS(proj, 100+i)}}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 100; i++ {
		if _, err := stCem.AbrirPendencia(ctxCem, nil, refsUS("trabalhe-conosco", 107), "duvida", fmt.Sprintf("cem-%03d", i), ""); err != nil {
			t.Fatal(err)
		}
	}

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "r4_redesenho.mjs", base, ctrl, baseCem)
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorFilaR5 valida no Chromium real a matriz vinculante F1-F5 da R5:
// fila serial de envios em Atuais com snapshot imutavel e emissor estavel fora de #pend-atuais-sec.
func TestNavegadorFilaR5(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	st := abrirStore(t)
	st.Now = func() time.Time { return baseT }
	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)

	criarOnda := func(proj string, ref int) {
		co, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + proj, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{{Projeto: proj, Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	itensLote := []central.NovoItemPendencia{
		{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
		{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
		{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
	}

	// F1 e F2: 20 abertas cada (P1..P20).
	for idx, spec := range []struct {
		proj string
		ref  int
	}{{"f1", 10}, {"f2", 20}} {
		criarOnda(spec.proj, spec.ref)
		for i := 1; i <= 20; i++ {
			st.Now = func() time.Time { return baseT.Add(time.Duration(idx*100+i) * time.Second) }
			if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: spec.proj, Ref: spec.ref}, "duvida", fmt.Sprintf("%s-%02d", spec.proj, i), ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	// F3: P1 duvida + P2 lote de 3 decisoes.
	criarOnda("f3", 30)
	st.Now = func() time.Time { return baseT.Add(301 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "f3", Ref: 30}, "duvida", "f3-01", ""); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(302 * time.Second) }
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "f3", Ref: 30}, Tipo: "decisao", Titulo: "Lote f3 P2", Autor: "coord", Detalhe: "det lote", Slug: "f3-lote",
		Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 5},
		Itens: itensLote,
	}); err != nil {
		t.Fatal(err)
	}
	// F4 e F5: 3 abertas cada.
	for idx, spec := range []struct {
		proj string
		ref  int
	}{{"f4", 40}, {"f5", 50}} {
		criarOnda(spec.proj, spec.ref)
		for i := 1; i <= 3; i++ {
			st.Now = func() time.Time { return baseT.Add(time.Duration(400+idx*20+i) * time.Second) }
			if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: spec.proj, Ref: spec.ref}, "duvida", fmt.Sprintf("%s-%02d", spec.proj, i), ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	st.Now = time.Now
	base := servirNoNavegador(t, st, nil)

	muxCtrl := http.NewServeMux()
	muxCtrl.HandleFunc("/nova", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		qtd, _ := strconv.Atoi(r.URL.Query().Get("qtd"))
		for i := 0; i < qtd; i++ {
			if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: proj, Ref: ref}, "duvida", fmt.Sprintf("%s-nova-%d", proj, i+1), ""); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
	})
	muxCtrl.HandleFunc("/resolver", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if _, err := st.ResolverPendencia(ctx, nil, refs.Pend{US: refs.US{Projeto: proj, Ref: ref}, Numero: n}, "resolvida externamente"); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	muxCtrl.HandleFunc("/estado", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		p, err := st.VerPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: proj, Ref: ref}, Numero: n})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"estado": p.Estado, "versao": p.RespostaVersao})
	})
	lCtrl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtrl := &http.Server{Handler: muxCtrl}
	go srvCtrl.Serve(lCtrl)
	t.Cleanup(func() { _ = srvCtrl.Close() })
	ctrl := "http://" + lCtrl.Addr().String()

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "fila_r5.mjs", base, ctrl)
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorFilaR6 valida no Chromium real a matriz vinculante G1-G5 da R6.
func TestNavegadorFilaR6(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	st := abrirStore(t)
	st.Now = func() time.Time { return baseT }
	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)

	criarOnda := func(proj string, ref int) {
		co, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + proj, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{{Projeto: proj, Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	itensLote := []central.NovoItemPendencia{
		{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
		{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
		{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
	}

	// G1: 2 lotes em g1/10 (P1 para Historico, P2 para US).
	criarOnda("g1", 10)
	for i := 1; i <= 2; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(i) * time.Second) }
		if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
			US: refs.US{Projeto: "g1", Ref: 10}, Tipo: "decisao", Titulo: fmt.Sprintf("Lote g1 P%d", i), Autor: "coord", Detalhe: "det", Slug: fmt.Sprintf("g1-lote-%d", i),
			Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 5 + i},
			Itens: itensLote,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// G2: P1 duvida, P2 lote, P3 duvida.
	criarOnda("g2", 20)
	st.Now = func() time.Time { return baseT.Add(101 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "g2", Ref: 20}, "duvida", "g2-01", ""); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(102 * time.Second) }
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "g2", Ref: 20}, Tipo: "decisao", Titulo: "Lote g2 P2", Autor: "coord", Detalhe: "det", Slug: "g2-lote",
		Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 6},
		Itens: itensLote,
	}); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(103 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "g2", Ref: 20}, "duvida", "g2-03", ""); err != nil {
		t.Fatal(err)
	}

	// G3: P1 duvida.
	criarOnda("g3", 30)
	st.Now = func() time.Time { return baseT.Add(201 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "g3", Ref: 30}, "duvida", "g3-01", ""); err != nil {
		t.Fatal(err)
	}

	// G4: 20 abertas (P1..P20).
	criarOnda("g4", 40)
	for i := 1; i <= 20; i++ {
		st.Now = func() time.Time { return baseT.Add(time.Duration(300+i) * time.Second) }
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "g4", Ref: 40}, "duvida", fmt.Sprintf("g4-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}

	// G5 (F3b): P1 duvida + P2 lote.
	criarOnda("g5", 50)
	st.Now = func() time.Time { return baseT.Add(401 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "g5", Ref: 50}, "duvida", "g5-01", ""); err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return baseT.Add(402 * time.Second) }
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "g5", Ref: 50}, Tipo: "decisao", Titulo: "Lote g5 P2", Autor: "coord", Detalhe: "det", Slug: "g5-lote",
		Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 6},
		Itens: itensLote,
	}); err != nil {
		t.Fatal(err)
	}
	st.Now = time.Now
	base := servirNoNavegador(t, st, nil)

	muxCtrl := http.NewServeMux()
	muxCtrl.HandleFunc("/estado", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		p, err := st.VerPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: proj, Ref: ref}, Numero: n})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		itens := map[string]int{}
		for _, it := range p.Itens {
			if it.RespostaOpcao != nil {
				itens[it.Codigo] = *it.RespostaOpcao
			}
		}
		resp := ""
		if p.Resposta != nil {
			resp = *p.Resposta
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"estado": p.Estado, "versao": p.RespostaVersao, "resposta": resp, "itens": itens})
	})
	lCtrl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtrl := &http.Server{Handler: muxCtrl}
	go srvCtrl.Serve(lCtrl)
	t.Cleanup(func() { _ = srvCtrl.Close() })
	ctrl := "http://" + lCtrl.Addr().String()

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "fila_r6.mjs", base, ctrl)
	for _, p := range r.Problemas {
		t.Error(p)
	}
}

// TestNavegadorFilaR7 valida no Chromium real a matriz R7: H1 (lote na fila no Historico),
// H2 (lote na fila na US), H3 (reenvio apos 400 + Enter) e Menor 1 (limpeza de sessionStorage
// na pagina individual ja Resolvida).
func TestNavegadorFilaR7(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	ctx := context.Background()
	baseT := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	st := abrirStore(t)
	st.Now = func() time.Time { return baseT }
	uAna, err := st.GarantirUsuario(ctx, "ana", "Ana Silva")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, uAna)

	criarOnda := func(proj string, ref int) {
		co, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-" + proj, Projeto: proj})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CriarOnda(ctxAna, co, central.NovaOnda{Titulo: "Onda " + proj, US: []refs.US{{Projeto: proj, Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	itensLote := []central.NovoItemPendencia{
		{Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "A1"}, {ID: 2, Titulo: "A2"}}},
		{Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "B1"}, {ID: 2, Titulo: "B2"}}},
		{Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1", Opcoes: []central.Opcao{{ID: 1, Titulo: "C1"}, {ID: 2, Titulo: "C2"}}},
	}

	// H1 e H2: P1 duvida + P2 lote de 3 decisoes.
	for idx, spec := range []struct {
		proj string
		ref  int
	}{{"h1", 10}, {"h2", 20}} {
		criarOnda(spec.proj, spec.ref)
		st.Now = func() time.Time { return baseT.Add(time.Duration(idx*100+1) * time.Second) }
		if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: spec.proj, Ref: spec.ref}, "duvida", spec.proj+"-01", ""); err != nil {
			t.Fatal(err)
		}
		st.Now = func() time.Time { return baseT.Add(time.Duration(idx*100+2) * time.Second) }
		if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
			US: refs.US{Projeto: spec.proj, Ref: spec.ref}, Tipo: "decisao", Titulo: "Lote " + spec.proj + " P2", Autor: "coord", Detalhe: "det", Slug: spec.proj + "-lote",
			Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 7},
			Itens: itensLote,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// H3: 1 lote; H4: 1 duvida (para testar pagina individual Resolvida limpando sessionStorage).
	criarOnda("h3", 30)
	st.Now = func() time.Time { return baseT.Add(201 * time.Second) }
	if _, err := st.RegistrarPendencia(ctxAna, central.NovaPendencia{
		US: refs.US{Projeto: "h3", Ref: 30}, Tipo: "decisao", Titulo: "Lote h3 P1", Autor: "coord", Detalhe: "det", Slug: "h3-lote",
		Lote:  &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 7},
		Itens: itensLote,
	}); err != nil {
		t.Fatal(err)
	}
	criarOnda("h4", 40)
	st.Now = func() time.Time { return baseT.Add(211 * time.Second) }
	if _, err := st.AbrirPendencia(ctxAna, nil, refs.US{Projeto: "h4", Ref: 40}, "duvida", "h4-01", ""); err != nil {
		t.Fatal(err)
	}
	st.Now = time.Now
	base := servirNoNavegador(t, st, nil)

	muxCtrl := http.NewServeMux()
	muxCtrl.HandleFunc("/resolver", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if _, err := st.ResolverPendencia(ctx, nil, refs.Pend{US: refs.US{Projeto: proj, Ref: ref}, Numero: n}, "resolvida externamente"); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	muxCtrl.HandleFunc("/estado", func(w http.ResponseWriter, r *http.Request) {
		proj := r.URL.Query().Get("proj")
		ref, _ := strconv.Atoi(r.URL.Query().Get("ref"))
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		p, err := st.VerPendencia(ctxAna, nil, refs.Pend{US: refs.US{Projeto: proj, Ref: ref}, Numero: n})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		itens := map[string]int{}
		for _, it := range p.Itens {
			if it.RespostaOpcao != nil {
				itens[it.Codigo] = *it.RespostaOpcao
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"estado": p.Estado, "versao": p.RespostaVersao, "itens": itens})
	})
	lCtrl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtrl := &http.Server{Handler: muxCtrl}
	go srvCtrl.Serve(lCtrl)
	t.Cleanup(func() { _ = srvCtrl.Close() })
	ctrl := "http://" + lCtrl.Addr().String()

	env := []string{"ORQ_PLAYWRIGHT=" + pw, "ORQ_CHROMIUM=" + chrome}
	r := rodarNode(t, env, "fila_r7.mjs", base, ctrl)
	for _, p := range r.Problemas {
		t.Error(p)
	}
}
