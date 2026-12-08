package enriquecer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestConfigServidorDoAmbiente(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cfg, err := ConfigServidorDoAmbiente(env(nil))
	if err != nil || cfg.Ativo() {
		t.Fatalf("sem env esperava inativo: %+v, %v", cfg, err)
	}
	if _, err := ConfigServidorDoAmbiente(env(map[string]string{"ORQ_TAIGA_TOKEN": "segredo-taiga"})); err == nil || strings.Contains(err.Error(), "segredo-taiga") {
		t.Fatalf("esperava erro sem vazar segredo: %v", err)
	}
	if _, err := ConfigServidorDoAmbiente(env(map[string]string{"ORQ_ENRIQUECER_INTERVALO": "2s"})); err == nil {
		t.Fatal("esperava erro para intervalo menor que 5s")
	}
	cfg, err = ConfigServidorDoAmbiente(env(map[string]string{
		"ORQ_GITLAB_TOKEN":         "gl-segredo",
		"ORQ_GITLAB_URL":           "https://gitlab.exemplo.com/",
		"ORQ_GITHUB_TOKEN":         "gh-segredo",
		"ORQ_TAIGA_URL":            "https://taiga.exemplo.com/",
		"ORQ_TAIGA_TOKEN":          "tg-segredo",
		"ORQ_ENRIQUECER_INTERVALO": "45s",
	}))
	if err != nil {
		t.Fatalf("config válida falhou: %v", err)
	}
	if !cfg.Ativo() || cfg.Intervalo != 45*time.Second || cfg.GitLabURL != "https://gitlab.exemplo.com" || cfg.TaigaURL != "https://taiga.exemplo.com" {
		t.Fatalf("config inesperada: %+v", cfg)
	}
	desc := cfg.DescricaoFontes()
	for _, seg := range []string{"gl-segredo", "gh-segredo", "tg-segredo"} {
		if strings.Contains(desc, seg) {
			t.Fatalf("DescricaoFontes vazou segredo: %s", desc)
		}
	}
}

func TestServidorEnriqueceMRGitLabGitHubETaiga(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	base := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	agora := base
	st.Now = func() time.Time { return agora }

	// Servidores HTTP falsos para GitLab, GitHub e Taiga.
	var chamadasGL, chamadasGH, chamadasTaiga int
	srvGL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadasGL++
		if r.Header.Get("PRIVATE-TOKEN") != "tok-gitlab-secreto" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.RawPath != "/api/v4/projects/basis%2Fapp/merge_requests/12" && r.URL.Path != "/api/v4/projects/basis/app/merge_requests/12" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state":                 "opened",
			"draft":                 false,
			"detailed_merge_status": "mergeable",
			"web_url":               "https://gitlab.exemplo/basis/app/-/merge_requests/12",
			"head_pipeline":         map[string]any{"status": "success"},
		})
	}))
	defer srvGL.Close()

	srvGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadasGH++
		if r.Header.Get("Authorization") != "Bearer tok-github-secreto" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/BasisTI/orq/pulls/99":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":           "open",
				"draft":           false,
				"merged":          false,
				"mergeable_state": "unstable",
				"html_url":        "https://github.com/BasisTI/orq/pull/99",
				"head":            map[string]any{"sha": "abc123"},
			})
		case "/repos/BasisTI/orq/commits/abc123/check-runs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"check_runs": []map[string]any{
					{"status": "completed", "conclusion": "failure"},
				},
			})
		case "/repos/BasisTI/orq/pulls/99/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"state": "CHANGES_REQUESTED", "user": map[string]any{"id": 7}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvGH.Close()

	srvTaiga := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadasTaiga++
		if r.Header.Get("Authorization") != "Bearer tok-taiga-secreto" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v1/userstories/by_ref" || r.URL.Query().Get("ref") != "130" || r.URL.Query().Get("project__slug") != "orq" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subject":           "Mostrar motivo de máquina offline",
			"status_extra_info": map[string]any{"name": "In progress", "is_closed": false},
			"epics": []map[string]any{
				{"ref": 127, "subject": "Melhorias visuais", "project": map[string]any{"slug": "orq"}},
			},
		})
	}))
	defer srvTaiga.Close()

	// Cria uma máquina offline com uma onda, uma US e duas MRs (GitLab e GitHub).
	u, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	mctx := central.ComMaquina(central.ComUsuario(ctx, u), central.MaquinaLocal{Chave: "k-ana", Hostname: "laptop"})
	agora = base.Add(-10 * time.Minute)
	if _, err := st.PulsarMaquina(mctx); err != nil {
		t.Fatal(err)
	}
	agora = base
	co, err := st.RegistrarCoord(mctx, central.Registro{Nome: "coord", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	us := refs.US{Projeto: "orq", Ref: 130}
	if _, err := st.CriarOnda(mctx, co, central.NovaOnda{Titulo: "Onda", US: []refs.US{us}}); err != nil {
		t.Fatal(err)
	}
	urlGL := srvGL.URL + "/basis/app/-/merge_requests/12"
	urlGH := "https://github.com/BasisTI/orq/pull/99"
	if _, _, err := st.AdicionarMR(mctx, &co, us, urlGL); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AdicionarMR(mctx, &co, us, urlGH); err != nil {
		t.Fatal(err)
	}

	srv := &Servidor{
		St: st,
		Config: ConfigServidor{
			GitLabToken:   "tok-gitlab-secreto",
			GitLabURL:     srvGL.URL,
			GitHubToken:   "tok-github-secreto",
			GitHubAPIURL:  srvGH.URL,
			TaigaURL:      srvTaiga.URL,
			TaigaToken:    "tok-taiga-secreto",
			TaigaAuthTipo: "Bearer",
		},
		Now: func() time.Time { return agora },
	}

	res, err := srv.Ciclo(ctx)
	if err != nil {
		t.Fatalf("Ciclo: %v", err)
	}
	if res.Fontes[central.FonteMR].Consultadas != 2 || len(res.Fontes[central.FonteMR].Erros) != 0 {
		t.Fatalf("resultado MR = %+v", res.Fontes[central.FonteMR])
	}
	if res.Fontes[central.FonteTaiga].Consultadas != 1 || len(res.Fontes[central.FonteTaiga].Erros) != 0 {
		t.Fatalf("resultado Taiga = %+v", res.Fontes[central.FonteTaiga])
	}
	if res.Fontes[central.FonteHerdr] != nil {
		t.Fatalf("servidor não deveria consultar Herdr: %+v", res.Fontes[central.FonteHerdr])
	}

	snap, err := st.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Fontes[central.FonteHerdr].AtualizadoEm != nil {
		t.Fatalf("herdr deveria continuar sem atualização do servidor: %+v", snap.Fontes[central.FonteHerdr])
	}
	if snap.Fontes[central.FonteMR].AtualizadoEm == nil || central.Vencido(central.FonteMR, snap.Fontes[central.FonteMR].AtualizadoEm, agora) {
		t.Fatalf("mr deveria estar em dia: %+v", snap.Fontes[central.FonteMR])
	}
	if snap.Fontes[central.FonteTaiga].AtualizadoEm == nil || central.Vencido(central.FonteTaiga, snap.Fontes[central.FonteTaiga].AtualizadoEm, agora) {
		t.Fatalf("taiga deveria estar em dia: %+v", snap.Fontes[central.FonteTaiga])
	}

	gotUS := snap.Coordenadores[0].Ondas[0].US[0]
	if gotUS.Taiga.Titulo == nil || *gotUS.Taiga.Titulo != "Mostrar motivo de máquina offline" || gotUS.Taiga.Status == nil || *gotUS.Taiga.Status != "In progress" {
		t.Fatalf("taiga inesperado: %+v", gotUS.Taiga)
	}
	if len(gotUS.Taiga.Epicos) != 1 || gotUS.Taiga.Epicos[0].Ref != 127 {
		t.Fatalf("épicos inesperados: %+v", gotUS.Taiga.Epicos)
	}
	if len(gotUS.MRs) != 2 {
		t.Fatalf("MRs = %d", len(gotUS.MRs))
	}
	mrGL, mrGH := gotUS.MRs[0], gotUS.MRs[1]
	if mrGL.Estado == nil || *mrGL.Estado != "pronta" || mrGL.Pipeline == nil || *mrGL.Pipeline != "sucesso" || mrGL.Aprovacao == nil || *mrGL.Aprovacao != "aprovada" {
		t.Fatalf("MR GitLab inesperada: %+v", mrGL)
	}
	if mrGH.Estado == nil || *mrGH.Estado != "aberta" || mrGH.Pipeline == nil || *mrGH.Pipeline != "falhou" || mrGH.Aprovacao == nil || *mrGH.Aprovacao != "pendente" {
		t.Fatalf("MR GitHub inesperada: %+v", mrGH)
	}

	// Segunda chamada dentro do TTL não consulta novamente.
	res2, err := srv.Ciclo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Fontes[central.FonteMR].Consultadas != 0 || res2.Fontes[central.FonteMR].EmDia != 2 {
		t.Fatalf("TTL MR não respeitado: %+v", res2.Fontes[central.FonteMR])
	}
	if res2.Fontes[central.FonteTaiga].Consultadas != 0 || res2.Fontes[central.FonteTaiga].EmDia != 1 {
		t.Fatalf("TTL Taiga não respeitado: %+v", res2.Fontes[central.FonteTaiga])
	}
	if chamadasGL != 1 || chamadasGH != 3 || chamadasTaiga != 1 {
		t.Fatalf("chamadas inesperadas: gl=%d gh=%d taiga=%d", chamadasGL, chamadasGH, chamadasTaiga)
	}
}

func TestServidorSuspendeEm401SemVazarToken(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvTaiga := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"_error_message":"Unauthorized"}`))
	}))
	defer srvTaiga.Close()

	co, err := st.RegistrarCoord(ctx, central.Registro{Nome: "coord", Pane: "wA:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CriarOnda(ctx, co, central.NovaOnda{Titulo: "Onda", US: []refs.US{{Projeto: "orq", Ref: 1}}}); err != nil {
		t.Fatal(err)
	}
	segredo := "tok-super-secreto-401"
	srv := &Servidor{
		St: st,
		Config: ConfigServidor{
			TaigaURL:      srvTaiga.URL,
			TaigaToken:    segredo,
			TaigaAuthTipo: "Bearer",
		},
	}
	res, err := srv.Ciclo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Fontes[central.FonteTaiga].Erros) != 1 || res.Fontes[central.FonteTaiga].Erros[0].Erro.Codigo != ErrAutenticacao {
		t.Fatalf("esperava erro de autenticação: %+v", res.Fontes[central.FonteTaiga])
	}
	if strings.Contains(res.Fontes[central.FonteTaiga].Erros[0].Erro.Mensagem, segredo) {
		t.Fatal("segredo vazou na mensagem de erro")
	}
	sus, err := st.Suspensoes(ctx)
	if err != nil || sus["taiga"].Codigo != ErrAutenticacao {
		t.Fatalf("esperava suspensão do taiga: %+v, %v", sus, err)
	}
}
