//go:build browser

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
)

type amostraDetalheNavegador struct {
	Abertura         int     `json:"abertura"`
	Primeira         bool    `json:"primeira"`
	TTFB             float64 `json:"ttfb"`
	TransferEnd      float64 `json:"transferEnd"`
	DomInteractive   float64 `json:"domInteractive"`
	DomContentLoaded float64 `json:"domContentLoaded"`
	LoadEventEnd     float64 `json:"loadEventEnd"`
	TransferSize     int     `json:"transferSize"`
	Titulo           string  `json:"titulo"`
	Onda             string  `json:"onda"`
	HistItens        int     `json:"histItens"`
	TemForm          bool    `json:"temForm"`
	TemSpec          bool    `json:"temSpec"`
	Abas             int     `json:"abas"`
	AbaAtiva         string  `json:"abaAtiva"`
}

type saidaDetalheNavegador struct {
	Resultados []struct {
		Fluxo    string                    `json:"fluxo"`
		Caminho  string                    `json:"caminho"`
		Amostras []amostraDetalheNavegador `json:"amostras"`
	} `json:"resultados"`
	Erros []string `json:"erros"`
}

func localizarChromiumDetalhe() string {
	if c := os.Getenv("ORQ_CHROMIUM"); c != "" {
		return c
	}
	for _, nome := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if p, err := exec.LookPath(nome); err == nil {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if matches, err := filepath.Glob(filepath.Join(home, ".cache", "ms-playwright", "chromium-*", "chrome-linux64", "chrome")); err == nil && len(matches) > 0 {
			sort.Strings(matches)
			return matches[len(matches)-1]
		}
	}
	return ""
}

// TestNavegadorDetalhePendenciaAntesEDepois mede em Chromium real local (isolado, sem acesso à
// produção) 6 aberturas (1ª fria + 5 repetições) por cenário de detalhe de pendência antes e
// depois, verificando conteúdo utilizável no DOM e orçamento <= 1000 ms.
func TestNavegadorDetalhePendenciaAntesEDepois(t *testing.T) {
	chrome := localizarChromiumDetalhe()
	if chrome == "" {
		t.Skip("Chromium não encontrado; defina ORQ_CHROMIUM com o caminho do executável")
	}

	dbURL := pgteste.Novo(t)
	stSetup, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	alvos := popularMassaDetalhe(t, stSetup, context.Background(), perfilMassaDetalhe{
		coords:     8,
		ondasPorCo: 3,
		usPorOnda:  5,
		resolvidas: 200,
	})
	segSessao, err := stSetup.CriarSessao(context.Background(), "ana", "x.e30.y", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cookieAna := "__Host-orq_sessao=" + segSessao
	_ = stSetup.Close()

	// Servidor ANTES (legado) em loopback com assets estáticos e auth reais.
	stAntes, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stAntes.Close() })
	lAntes, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvAntes := &Servidor{St: stAntes, Porta: lAntes.Addr().(*net.TCPAddr).Port}
	_ = autenticar(t, srvAntes)
	hBaseAntes := srvAntes.Handler()
	muxAntes := http.NewServeMux()
	muxAntes.HandleFunc("GET /p/{projeto}/{ref}/{n}", srvAntes.mostrarLegado)
	muxAntes.Handle("/", hBaseAntes)
	hAntes := srvAntes.comCabecalhos(srvAntes.comUsuario(muxAntes, muxAntes))
	webAntes := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			r.Header.Set("Cookie", cookieAna)
		}
		if strings.HasPrefix(r.URL.Path, "/estatico/") {
			hBaseAntes.ServeHTTP(w, r)
			return
		}
		hAntes.ServeHTTP(w, r)
	})}
	go func() { _ = webAntes.Serve(lAntes) }()
	t.Cleanup(func() { _ = webAntes.Close() })
	urlAntes := fmt.Sprintf("http://127.0.0.1:%d", srvAntes.Porta)

	// Servidor DEPOIS (otimizado) em loopback com Handler() real completo.
	stDepois, err := central.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stDepois.Close() })
	lDepois, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvDepois := &Servidor{St: stDepois, Porta: lDepois.Addr().(*net.TCPAddr).Port}
	_ = autenticar(t, srvDepois)
	hDepois := srvDepois.Handler()
	webDepois := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			r.Header.Set("Cookie", cookieAna)
		}
		hDepois.ServeHTTP(w, r)
	})}
	go func() { _ = webDepois.Serve(lDepois) }()
	t.Cleanup(func() { _ = webDepois.Close() })
	urlDepois := fmt.Sprintf("http://127.0.0.1:%d", srvDepois.Porta)

	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelar()
	cmd := exec.CommandContext(ctx, "node", "testdata/detalhe_pendencia_perf.mjs", chrome, urlAntes, urlDepois, alvos.rota148, alvos.rota147, alvos.rotaVal149)
	saida, err := cmd.CombinedOutput()
	linhas := strings.Split(strings.TrimSpace(string(saida)), "\n")
	var r saidaDetalheNavegador
	if jerr := json.Unmarshal([]byte(linhas[len(linhas)-1]), &r); jerr != nil {
		t.Fatalf("saída do navegador: %v\n%s", err, saida)
	}
	if err != nil || len(r.Erros) > 0 {
		t.Fatalf("erros no navegador (%v): %v\n%s", err, r.Erros, saida)
	}
	for _, res := range r.Resultados {
		t.Logf("=== Navegador Chromium (%s) %s ===", strings.ToUpper(res.Fluxo), res.Caminho)
		for _, a := range res.Amostras {
			fase := "rep"
			if a.Primeira {
				fase = "1a "
			}
			t.Logf("[%s %s #%d] ttfb=%.2fms transfer_end=%.2fms dom_interactive=%.2fms dcl=%.2fms load=%.2fms bytes=%d hist=%d form=%v spec=%v abas=%d",
				strings.ToUpper(res.Fluxo), fase, a.Abertura,
				a.TTFB, a.TransferEnd, a.DomInteractive, a.DomContentLoaded, a.LoadEventEnd,
				a.TransferSize, a.HistItens, a.TemForm, a.TemSpec, a.Abas)
			if res.Fluxo == "depois" && a.LoadEventEnd > 1000 {
				t.Errorf("navegador %s abertura #%d load=%.2fms (> 1000 ms)", res.Caminho, a.Abertura, a.LoadEventEnd)
			}
		}
	}
}
