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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
)

type amostraNavegadorCentralTodos struct {
	Abertura           int     `json:"abertura"`
	Status             int     `json:"status"`
	ResponseStartMS    float64 `json:"responseStart"`
	ResponseEndMS      float64 `json:"responseEnd"`
	DOMContentLoadedMS float64 `json:"domContentLoaded"`
	LoadEventEndMS     float64 `json:"loadEventEnd"`
	ConteudoVisivelMS  float64 `json:"conteudoVisivel"`
	OndasVisiveis      int     `json:"ondasVisiveis"`
	TransferBytes      int     `json:"transferBytes"`
}

type relatorioNavegadorDesempenho struct {
	Amostras []amostraNavegadorCentralTodos `json:"amostras"`
	Erros    []string                       `json:"erros"`
}

// TestNavegadorCentralTodosAntesDepois mede em navegador real (Chromium headless via Playwright)
// a abertura da aba Todos (/) antes (SnapshotWeb) e depois (SnapshotCentralWeb), no mesmo banco
// isolado e com a mesma massa equivalente (8 coordenadores, 4 ondas abertas, 24 US).
//
// Rode localmente com:
//
//	ORQ_PLAYWRIGHT=<node_modules/playwright-core> ORQ_CHROMIUM=<chrome> \
//	  go test -tags=browser -v -run TestNavegadorCentralTodosAntesDepois ./internal/web
func TestNavegadorCentralTodosAntesDepois(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	_, _, cookieGerente := semearCenarioCentralCompleto(t, st, agora, 8, 4, 6)

	medirNoNavegador := func(nome string, usarAntigo bool) (relatorioNavegadorDesempenho, []int64) {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		fc := &fonteControleCentral{Fonte: st, usarAntigo: usarAntigo}
		srv := &Servidor{
			St:      st,
			Leitura: fc,
			Porta:   l.Addr().(*net.TCPAddr).Port,
			Agora:   func() time.Time { return agora },
		}
		autenticar(t, srv)
		h := srv.Handler()

		// Coleta a contagem SQL apenas de GET / (ignora assets estáticos).
		var mu sync.Mutex
		var reqQueries []int64
		httpSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") == "" {
				r.Header.Set("Cookie", cookieGerente)
			}
			var q atomic.Int64
			ctx := central.ComObservadorSQL(r.Context(), func(_ string, _ time.Duration) {
				q.Add(1)
			})
			h.ServeHTTP(w, r.WithContext(ctx))
			if r.URL.Path == "/" {
				mu.Lock()
				reqQueries = append(reqQueries, q.Load())
				mu.Unlock()
			}
		})}
		go func() { _ = httpSrv.Serve(l) }()
		t.Cleanup(func() { _ = httpSrv.Close() })

		alvo := fmt.Sprintf("http://127.0.0.1:%d/", srv.Porta)
		ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancelar()
		cmd := exec.CommandContext(ctx, "node", "testdata/central_desempenho.mjs", alvo, "6")
		cmd.Env = append(os.Environ(), "ORQ_PLAYWRIGHT="+pw, "ORQ_CHROMIUM="+chrome)
		saida, err := cmd.CombinedOutput()
		linhas := strings.Split(strings.TrimSpace(string(saida)), "\n")
		if err != nil || len(linhas) == 0 {
			t.Fatalf("navegador (%s): %v\n%s", nome, err, saida)
		}
		var rel relatorioNavegadorDesempenho
		if jerr := json.Unmarshal([]byte(linhas[len(linhas)-1]), &rel); jerr != nil {
			t.Fatalf("JSON do navegador (%s): %v\n%s", nome, jerr, saida)
		}
		mu.Lock()
		queriesPorReq := append([]int64(nil), reqQueries...)
		mu.Unlock()
		if len(rel.Erros) > 0 {
			t.Fatalf("erros no navegador (%s): %v", nome, rel.Erros)
		}
		if len(rel.Amostras) != 6 {
			t.Fatalf("esperava 6 amostras (%s), obteve %d", nome, len(rel.Amostras))
		}
		for i, a := range rel.Amostras {
			rotulo := "fria"
			if i > 0 {
				rotulo = fmt.Sprintf("rep%d", i)
			}
			var qs int64
			if i < len(queriesPorReq) {
				qs = queriesPorReq[i]
			}
			t.Logf("[%s] %s: status=%d queries=%d responseStart=%.1fms responseEnd=%.1fms domContentLoaded=%.1fms loadEventEnd=%.1fms conteudoVisivel=%.1fms ondas=%d bytes=%d",
				nome, rotulo, a.Status, qs, a.ResponseStartMS, a.ResponseEndMS, a.DOMContentLoadedMS, a.LoadEventEndMS, a.ConteudoVisivelMS, a.OndasVisiveis, a.TransferBytes)
		}
		return rel, queriesPorReq
	}

	antes, qAntes := medirNoNavegador("browser_antes_todos", true)
	depois, qDepois := medirNoNavegador("browser_depois_todos", false)

	for i, a := range depois.Amostras {
		if a.Status != http.StatusOK {
			t.Fatalf("depois[%d]: status=%d", i, a.Status)
		}
		if a.OndasVisiveis != 4 {
			t.Fatalf("depois[%d]: ondasVisiveis=%d, queria 4", i, a.OndasVisiveis)
		}
		if a.LoadEventEndMS > 1000 || a.ConteudoVisivelMS > 1000 {
			t.Fatalf("depois[%d]: loadEventEnd=%.1fms conteudoVisivel=%.1fms (> 1000 ms)", i, a.LoadEventEndMS, a.ConteudoVisivelMS)
		}
		if i < len(qDepois) && qDepois[i] > 20 {
			t.Fatalf("depois[%d]: queries=%d (> 20)", i, qDepois[i])
		}
	}
	if len(qAntes) > 0 && len(qDepois) > 0 && qDepois[0] >= qAntes[0] {
		t.Fatalf("esperava redução de queries no navegador: antes=%d depois=%d", qAntes[0], qDepois[0])
	}
	if len(antes.Amostras) != len(depois.Amostras) {
		t.Fatalf("quantidade de amostras divergente: antes=%d depois=%d", len(antes.Amostras), len(depois.Amostras))
	}
}
