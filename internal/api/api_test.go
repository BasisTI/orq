package api_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestMain(m *testing.M) { os.Exit(pgteste.Main(m.Run)) }

func novo(t *testing.T) (*central.Store, *api.Cliente, string) {
	t.Helper()
	banco := pgteste.Novo(t)
	url := apiteste.Servidor(t, banco)
	st, err := central.Open(context.Background(), banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, cliente(t, url), url
}

func cliente(t *testing.T, url string) *api.Cliente {
	t.Helper()
	c, err := api.Novo(url, api.Opcoes{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func codigo(err error) string {
	if err == nil {
		return ""
	}
	return output.AsError(err).Code
}

func igualJSON(t *testing.T, nome string, a, b any) {
	t.Helper()
	x, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(x) != string(y) {
		t.Errorf("%s: pela API\n%s\nno banco\n%s", nome, y, x)
	}
}

// O que a API devolve é o mesmo que o banco devolveria: a CLI mostra a mesma saída.
func TestIdaEVolta(t *testing.T) {
	ctx := context.Background()
	st, c, _ := novo(t)
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Pane: "w:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t <&>", Nome: "onda-a", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Ref: 1}, {Ref: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.AtualizarStatus(ctx, &coord, refs.US{Ref: 1}, central.MudancaStatus{Status: "exec"}); err != nil {
		t.Fatal(err)
	}
	p, err := c.AbrirPendencia(ctx, &coord, refs.US{Ref: 1}, "duvida", "e agora?", "w:p2")
	if err != nil {
		t.Fatal(err)
	}
	fixo := func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) }
	st.Now = fixo
	// O que o banco devolve à mesma pessoa: o servidor de teste entra como a "ana".
	eu := central.ComUsuario(ctx, central.Usuario{ID: "ana", Nome: "Ana"})
	direto, err := st.ListarPendencias(eu, central.FiltroPendencias{})
	if err != nil {
		t.Fatal(err)
	}
	remoto, err := c.ListarPendencias(ctx, central.FiltroPendencias{})
	if err != nil {
		t.Fatal(err)
	}
	igualJSON(t, "pendências", direto, remoto)
	od, err := st.VerOnda(eu, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	or, err := c.VerOnda(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	igualJSON(t, "onda", od, or)
	ed, err := st.Diario(eu, nil, central.FiltroDiario{})
	if err != nil {
		t.Fatal(err)
	}
	er, err := c.Diario(ctx, nil, central.FiltroDiario{})
	if err != nil {
		t.Fatal(err)
	}
	igualJSON(t, "diário", ed, er)
	sd, err := st.Snapshot(eu, false)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := c.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	sr.GeradoEm = sd.GeradoEm
	igualJSON(t, "snapshot", sd, sr)
	if p.Chave != "orq/1#P1" {
		t.Fatalf("pendência = %+v", p)
	}
}

// Cache: o valor guardado é o mesmo byte a byte, "sem valor" continua nulo e o mapa com chave
// composta atravessa a API.
func TestCacheEImportadas(t *testing.T) {
	ctx := context.Background()
	st, c, _ := novo(t)
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t", Nome: "onda-a", Ate: "plano", Ordem: "livre", US: []refs.US{{Ref: 1}, {Ref: 2}}}); err != nil {
		t.Fatal(err)
	}
	v := central.ValorTaiga{Titulo: "z", Status: "In progress", URL: "https://x", Fechada: true}
	if err := c.GravarCache(ctx, central.FonteTaiga, "orq/1", v, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.GravarCache(ctx, central.FonteTaiga, "orq/2", nil, &central.Erro{Codigo: "x", Mensagem: "m"}); err != nil {
		t.Fatal(err)
	}
	direto, err := st.LerCache(central.ComUsuario(ctx, central.Usuario{ID: "ana", Nome: "Ana"}), central.FonteTaiga)
	if err != nil {
		t.Fatal(err)
	}
	remoto, err := c.LerCache(ctx, central.FonteTaiga)
	if err != nil {
		t.Fatal(err)
	}
	if string(direto["orq/1"].Valor) != `{"titulo":"z","status":"In progress","url":"https://x","fechada":true}` {
		t.Fatalf("valor gravado = %s", direto["orq/1"].Valor)
	}
	if !reflect.DeepEqual(direto, remoto) {
		t.Fatalf("cache\nbanco %+v\nAPI   %+v", direto, remoto)
	}
	if remoto["orq/2"].Valor != nil {
		t.Fatalf("sem valor tem de ficar nulo: %q", remoto["orq/2"].Valor)
	}
	if _, err := c.RegistrarPendencia(ctx, central.NovaPendencia{US: refs.US{Projeto: "orq", Ref: 1}, Tipo: "duvida", Titulo: "t", Detalhe: "d", Slug: "um", Arquivo: "/a/um.md", Hash: "h", Autor: "x"}); err != nil {
		t.Fatal(err)
	}
	m, err := c.PendenciasImportadas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m[central.ChaveSlug{Projeto: "orq", Ref: 1, Slug: "um"}].Hash != "h" {
		t.Fatalf("importadas = %+v", m)
	}
}

// O erro de regra chega ao cliente com o mesmo código, causa, recuperação e saída.
func TestErroDeRegra(t *testing.T) {
	ctx := context.Background()
	st, c, _ := novo(t)
	_, direto := st.VerOnda(ctx, 99)
	_, remoto := c.VerOnda(ctx, 99)
	if remoto == nil || *output.AsError(remoto) != *output.AsError(direto) {
		t.Fatalf("API %+v, banco %+v", remoto, direto)
	}
	if output.AsError(remoto).Exit != output.ExitNotFound {
		t.Fatalf("exit = %d", output.AsError(remoto).Exit)
	}
}

func TestSemServidor(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	l.Close()
	c := cliente(t, url)
	for nome, err := range map[string]error{
		"escrita": func() error {
			_, err := c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"})
			return err
		}(),
		"leitura": func() error { _, err := c.ListarCoords(context.Background()); return err }(),
	} {
		e := output.AsError(err)
		if e.Code != "servidor_indisponivel" || e.Exit != output.ExitUnexpected || !strings.Contains(e.Recovery, "ORQ_SERVIDOR_URL") {
			t.Errorf("%s = %+v", nome, e)
		}
	}
	_, err = c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"})
	if !strings.Contains(output.AsError(err).Recovery, "esta escrita não foi gravada") {
		t.Errorf("a conexão recusada tem de dizer que a escrita não foi gravada: %+v", output.AsError(err))
	}
}

// A conexão que cai depois de o pedido sair não prova que nada foi gravado.
func TestRespostaPerdida(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
	}))
	defer ts.Close()
	c := cliente(t, ts.URL)
	_, err := c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"})
	if codigo(err) != "servidor_sem_resposta" || !strings.Contains(output.AsError(err).Recovery, "orq diario") {
		t.Fatalf("escrita = %+v", err)
	}
	_, err = c.ListarCoords(context.Background())
	if codigo(err) != "servidor_indisponivel" {
		t.Fatalf("leitura = %+v", err)
	}
}

// Um proxy ou outro serviço no endereço não vira "inesperado".
func TestRespostaQueNaoEDoOrq(t *testing.T) {
	status := http.StatusBadGateway
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html>"))
	}))
	defer ts.Close()
	c := cliente(t, ts.URL)
	_, err := c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"})
	if codigo(err) != "servidor_sem_resposta" {
		t.Fatalf("502 na escrita = %+v", err)
	}
	status = http.StatusMethodNotAllowed
	_, err = c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"})
	if codigo(err) != "servidor_desatualizado" {
		t.Fatalf("servidor sem a API = %+v", err)
	}
}

func TestVersaoDaAPI(t *testing.T) {
	_, _, url := novo(t)
	atual := strconv.Itoa(api.Versao)
	pedir := func(versao, metodo, corpo string, extra ...string) (int, string) {
		t.Helper()
		r, err := http.NewRequest("POST", url+api.RotaRPC+metodo, strings.NewReader(corpo))
		if err != nil {
			t.Fatal(err)
		}
		if versao != "" {
			r.Header.Set(api.CabecalhoVersao, versao)
		}
		for i := 0; i+1 < len(extra); i += 2 {
			r.Header.Set(extra[i], extra[i+1])
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v struct{ Error struct{ Code string } }
		_ = json.NewDecoder(res.Body).Decode(&v)
		return res.StatusCode, v.Error.Code
	}
	for _, c := range []struct {
		versao, metodo, corpo, quer string
	}{
		{"99", "ListarCoords", `{"args":[]}`, "servidor_desatualizado"},
		{"1", "ListarCoords", `{"args":[]}`, "cliente_desatualizado"},
		{"", "ListarCoords", `{"args":[]}`, "uso"},
		{atual, "MetodoDoFuturo", `{"args":[]}`, "servidor_desatualizado"},
		{atual, "Close", `{"args":[]}`, "servidor_desatualizado"},
		{atual, "RegistrarCoord", `{"args":[{"Nome":"a","CampoNovo":1}]}`, "servidor_desatualizado"},
		{atual, "RegistrarCoord", `{"args":[]}`, "servidor_desatualizado"},
	} {
		if _, got := pedir(c.versao, c.metodo, c.corpo); got != c.quer {
			t.Errorf("versão %q %s %s: código %q, queria %q", c.versao, c.metodo, c.corpo, got, c.quer)
		}
	}
	// Sem credencial, a versão é conferida antes: o orq antigo precisa saber que é antigo.
	semCredencial, _ := apiteste.Autenticado(t, pgteste.Novo(t))
	for versao, quer := range map[string]string{"1": "cliente_desatualizado", strconv.Itoa(api.Versao): "nao_autenticado"} {
		r, _ := http.NewRequest("POST", semCredencial+api.RotaAcoes, strings.NewReader(`{"desde":0}`))
		r.Header.Set(api.CabecalhoVersao, versao)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var v struct{ Error struct{ Code string } }
		_ = json.NewDecoder(res.Body).Decode(&v)
		_ = res.Body.Close()
		if v.Error.Code != quer {
			t.Errorf("versão %s sem credencial: %d %q, queria %q", versao, res.StatusCode, v.Error.Code, quer)
		}
	}
	// Página de outro site no navegador da máquina não escreve na Central em loopback.
	if status, _ := pedir(atual, "RegistrarCoord", `{"args":[{"Nome":"x"}]}`, "Sec-Fetch-Site", "cross-site"); status != http.StatusForbidden {
		t.Errorf("POST de outro site: status %d", status)
	}
}

func TestURL(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8377", "http://localhost:8377/", "http://[::1]:8377", "https://orq.basis.com.br", "unix:/run/user/1/orq/web.sock"} {
		if _, err := api.Novo(u, api.Opcoes{}); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for u, quer := range map[string]string{
		"":                               "servidor_nao_configurado",
		"127.0.0.1:8377":                 "servidor_nao_configurado",
		"http://orq.basis.com.br":        "servidor_nao_configurado",
		"http://u:senha@127.0.0.1:8377":  "servidor_nao_configurado",
		"http://127.0.0.1:8377/x?y=1":    "servidor_nao_configurado",
		"postgres://u:senha@127.0.0.1/b": "servidor_nao_configurado",
		"unix:relativo":                  "servidor_nao_configurado",
	} {
		_, err := api.Novo(u, api.Opcoes{})
		if codigo(err) != quer {
			t.Errorf("%q: %v", u, err)
		}
		if err != nil && strings.Contains(err.Error(), "senha") {
			t.Errorf("%q: o erro repete a senha: %v", u, err)
		}
	}
}

func TestSocketUnix(t *testing.T) {
	banco := pgteste.Novo(t)
	c := cliente(t, apiteste.ServidorUnix(t, banco))
	if _, err := c.RegistrarCoord(context.Background(), central.Registro{Nome: "a"}); err != nil {
		t.Fatal(err)
	}
}

// Todo método da interface é atendido, e todo tipo que atravessa a API sobrevive ao JSON.
func TestContratoDaInterface(t *testing.T) {
	i := reflect.TypeOf((*api.Central)(nil)).Elem()
	vistos := map[reflect.Type]bool{}
	var conferir func(ty reflect.Type, onde string)
	conferir = func(ty reflect.Type, onde string) {
		if vistos[ty] {
			return
		}
		vistos[ty] = true
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			conferir(ty.Elem(), onde)
		case reflect.Map:
			if k := ty.Key(); k.Kind() != reflect.String {
				if !reflect.PointerTo(k).Implements(reflect.TypeOf((*interface{ UnmarshalText([]byte) error })(nil)).Elem()) {
					t.Errorf("%s: mapa com chave %s sem UnmarshalText", onde, k)
				}
			}
			conferir(ty.Elem(), onde)
		case reflect.Struct:
			// time.Time implementa o contrato de JSON por valor, inclusive o fuso.
			if ty == reflect.TypeOf(time.Time{}) {
				original := time.Date(2026, 12, 26, 0, 0, 0, 123000, time.FixedZone("BRT", -10800))
				b, err := json.Marshal(original)
				var volta time.Time
				if err != nil || json.Unmarshal(b, &volta) != nil || !volta.Equal(original) {
					t.Fatal("prazo não sobrevive ao JSON")
				}
				return
			}
			for n := range ty.NumField() {
				f := ty.Field(n)
				nome := ty.String() + "." + f.Name
				// Os cwd do pane só existem na consulta ao Herdr, na máquina do daemon.
				// O papel e o token de máquina são lidos da credencial no servidor e não cruzam a API.
				// O veto é uma projeção local da Store. O snapshot mantém o contrato
				// e a consulta explícita de impedimentos fornece os dados à CLI.
				if nome == "central.US.vetoTecnico" {
					continue
				}
				if nome == "central.PaneHerdr.Cwd" || nome == "central.PaneHerdr.CwdPrimeiroPlano" || nome == "central.Usuario.Gerente" || nome == "central.Usuario.TokenID" {
					continue
				}
				if !f.IsExported() || f.Tag.Get("json") == "-" {
					t.Errorf("%s: %s se perde no JSON", onde, nome)
					continue
				}
				conferir(f.Type, onde)
			}
		}
	}
	for n := range i.NumMethod() {
		m := i.Method(n)
		if !api.Atende(m.Name) {
			t.Errorf("%s não está na tabela do servidor", m.Name)
		}
		for p := range m.Type.NumIn() {
			if p == 0 {
				continue
			}
			conferir(m.Type.In(p), m.Name)
		}
		for r := range m.Type.NumOut() {
			if m.Type.Out(r).Kind() != reflect.Interface {
				conferir(m.Type.Out(r), m.Name)
			}
		}
	}
}

func TestAcoes(t *testing.T) {
	ctx := context.Background()
	_, c, _ := novo(t)
	// Na primeira conexão o daemon confere tudo o que ficou guardado.
	a, err := c.EsperarAcoes(ctx, 0, 0)
	if err != nil || !a.Avisos || !a.Nomes || !a.Limpeza {
		t.Fatalf("primeira = %+v %v", a, err)
	}
	coord, err := c.RegistrarCoord(ctx, central.Registro{Nome: "a", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	a, err = c.EsperarAcoes(ctx, a.Cursor, time.Second)
	if err != nil || !a.Avisos || !a.Nomes {
		t.Fatalf("depois do coordenador = %+v %v", a, err)
	}
	if _, err := c.CriarOnda(ctx, coord, central.NovaOnda{Titulo: "t", Nome: "onda-a", Ate: "plano", Ordem: "livre", US: []refs.US{{Ref: 1}}}); err != nil {
		t.Fatal(err)
	}
	a, err = c.EsperarAcoes(ctx, a.Cursor, time.Second)
	if err != nil || !a.Nomes {
		t.Fatalf("depois da onda = %+v %v", a, err)
	}
	// Sem nada novo, a espera dura o prazo e volta vazia.
	inicio := time.Now()
	v, err := c.EsperarAcoes(ctx, a.Cursor, time.Second)
	if err != nil || v.Avisos || v.Nomes || v.Limpeza || v.Cursor != a.Cursor || time.Since(inicio) < 900*time.Millisecond {
		t.Fatalf("sem novidade = %+v %v em %s", v, err, time.Since(inicio))
	}
	// Uma ação nova acorda a espera aberta.
	chegou := make(chan central.Acoes, 1)
	go func() {
		a, err := c.EsperarAcoes(ctx, v.Cursor, 20*time.Second)
		if err != nil {
			t.Error(err)
		}
		chegou <- a
	}()
	time.Sleep(200 * time.Millisecond)
	if _, err := c.AbrirPendencia(ctx, &coord, refs.US{Ref: 1}, "duvida", "?", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case a := <-chegou:
		if !a.Avisos || a.Nomes {
			t.Fatalf("pendência = %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a pendência nova não acordou a espera")
	}
	// Cursor à frente do banco (banco trocado): recomeça do zero.
	a, err = c.EsperarAcoes(ctx, 1<<40, 0)
	if err != nil || !a.Avisos || !a.Nomes || !a.Limpeza {
		t.Fatalf("cursor à frente = %+v %v", a, err)
	}
}
