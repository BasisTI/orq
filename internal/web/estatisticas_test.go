package web_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/web"
)

func TestPaginaEstatisticasEAPIRestPapeisCSPPrivacidade(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	bruno, err := st.GarantirUsuario(ctx, "bruno", "Bruno")
	if err != nil {
		t.Fatal(err)
	}
	gerente, err := st.GarantirUsuario(ctx, "gerente", "Gerente")
	if err != nil {
		t.Fatal(err)
	}
	gerente.Gerente = true

	// Cria ondas com nomes de pane sensíveis para garantir que nunca vazem em /estatisticas nem /api/v1/estatisticas.
	paneSegredo := "pane-super-secreto-w9:p99"
	cAna, err := st.RegistrarCoord(central.ComUsuario(ctx, ana), central.Registro{Nome: "coord-ana", Pane: paneSegredo, Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(central.ComUsuario(ctx, ana), cAna, central.NovaOnda{
		Titulo: "Onda Ana",
		Ate:    "merge",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "orq", Ref: 195}},
	}); err != nil {
		t.Fatal(err)
	}
	cBruno, err := st.RegistrarCoord(central.ComUsuario(ctx, bruno), central.Registro{Nome: "coord-bruno", Pane: "%77", Projeto: "outro"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(central.ComUsuario(ctx, bruno), cBruno, central.NovaOnda{
		Titulo: "Onda Bruno",
		Ate:    "plano",
		Ordem:  "livre",
		US:     []refs.US{{Projeto: "outro", Ref: 10}},
	}); err != nil {
		t.Fatal(err)
	}

	st.SaudeProcesso = func() *central.SaudeServidorResumo {
		return &central.SaudeServidorResumo{
			UptimeSegundos:  321,
			HTTPRequisicoes: 42,
			HTTPErros5xx:    1,
			IntegracoesServidor: []central.IntegracaoResumo{
				{Integracao: "gitlab", OK: 7, Erro: 1},
			},
		}
	}

	auth, err := web.NovaAutenticacao(oidc.Config{Emissor: "https://kc.exemplo/realms/teste", ClientID: "orq", Segredo: "s"}, "http://127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	srv := &web.Servidor{
		St:   st,
		Auth: auth,
		API:  &web.InfoAPI{Versao: "test", Commit: "abc1234"},
	}
	h := srv.Handler()

	tokAna, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-ana")
	if err != nil {
		t.Fatal(err)
	}

	// 1. GET /api/v1/estatisticas como Desenvolvedor (Ana vê apenas 1 onda ativa)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/estatisticas", nil)
	req.Header.Set("Authorization", "Bearer "+tokAna.Token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/estatisticas (ana) = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), paneSegredo) {
		t.Fatalf("API /api/v1/estatisticas vazou nome de pane")
	}
	var relAna central.RelatorioEstatisticas
	if err := json.Unmarshal(rec.Body.Bytes(), &relAna); err != nil {
		t.Fatal(err)
	}
	if relAna.Global || relAna.Saude.OndasAtivas != 1 || relAna.Saude.Servidor != nil {
		t.Fatalf("Desenvolvedor viu dados globais ou saúde do servidor: %+v", relAna)
	}

	// 2. GET /estatisticas na Central Web como Gerente (sessão com role orq-gerente no id_token)
	idTokenGer := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"resource_access":{"orq":{"roles":["orq-gerente"]}}}`)) + ".y"
	sessGer, err := st.CriarSessao(ctx, gerente.ID, idTokenGer, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reqGer := httptest.NewRequest(http.MethodGet, "/estatisticas?periodo=7d", nil)
	reqGer.AddCookie(&http.Cookie{Name: "orq_sessao", Value: sessGer})
	recGer := httptest.NewRecorder()
	h.ServeHTTP(recGer, reqGer)
	if recGer.Code != http.StatusOK {
		t.Fatalf("GET /estatisticas (gerente) = %d: %s", recGer.Code, recGer.Body.String())
	}
	htmlGer := recGer.Body.String()
	if !strings.Contains(htmlGer, "perfil Gerente") || !strings.Contains(htmlGer, "<strong>2</strong>") {
		t.Fatalf("Gerente não viu visão global com 2 ondas ativas na página /estatisticas")
	}
	// S2: Gerente vê a saúde do processo do servidor e integrações do servidor
	if !strings.Contains(htmlGer, "Servidor HTTP") || !strings.Contains(htmlGer, "42 req") || !strings.Contains(htmlGer, "Integração (servidor)") {
		t.Fatalf("Gerente não recebeu saúde do processo do servidor em /estatisticas")
	}
	// M1: formulário preserva periodo=7d ao filtrar projeto
	if !strings.Contains(htmlGer, `<input type="hidden" name="periodo" value="7d">`) {
		t.Fatalf("formulário não preservou periodo=7d em campo oculto")
	}
	reqGerFiltro := httptest.NewRequest(http.MethodGet, "/estatisticas?periodo=7d&projeto=orq", nil)
	reqGerFiltro.AddCookie(&http.Cookie{Name: "orq_sessao", Value: sessGer})
	recGerFiltro := httptest.NewRecorder()
	h.ServeHTTP(recGerFiltro, reqGerFiltro)
	if recGerFiltro.Code != http.StatusOK || !strings.Contains(recGerFiltro.Body.String(), `<input type="hidden" name="periodo" value="7d">`) {
		t.Fatalf("filtro projeto=orq perdeu periodo=7d: status=%d", recGerFiltro.Code)
	}

	// 3. GET /estatisticas na Central Web (sessão web da Ana — Desenvolvedor)
	sessID, err := st.CriarSessao(ctx, ana.ID, "x.e30.y", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reqWeb := httptest.NewRequest(http.MethodGet, "/estatisticas?periodo=30d", nil)
	reqWeb.AddCookie(&http.Cookie{Name: "orq_sessao", Value: sessID})
	recWeb := httptest.NewRecorder()
	h.ServeHTTP(recWeb, reqWeb)
	if recWeb.Code != http.StatusOK {
		t.Fatalf("GET /estatisticas = %d: %s", recWeb.Code, recWeb.Body.String())
	}
	html := recWeb.Body.String()
	if strings.Contains(html, "Servidor HTTP") || strings.Contains(html, "Integração (servidor)") {
		t.Fatalf("Desenvolvedor não deve ver saúde global do processo do servidor")
	}
	if !strings.Contains(html, `href="/estatisticas" aria-current="page"`) {
		t.Fatalf("link Estatísticas no cabeçalho sem aria-current=page")
	}
	if strings.Contains(html, paneSegredo) {
		t.Fatalf("HTML de /estatisticas vazou nome de pane")
	}
	if strings.Contains(html, "style=") {
		t.Fatalf("HTML de /estatisticas contém style= inline (viola CSP)")
	}
	// Verifica que não há <script> inline (apenas os src="/estatico/..." do base.html)
	if strings.Contains(html, "<script>") {
		t.Fatalf("HTML de /estatisticas contém <script> inline (viola CSP)")
	}
}
