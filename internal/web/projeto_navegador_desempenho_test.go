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

// TestNavegadorProjetoAntesDepois mede em navegador real (Chromium headless via Playwright) a
// abertura de cada slug da story #175 — /projeto/orq (2 ondas), /projeto/liven-painel (1 onda) e
// /projeto/plataforma-iac (1 onda) — antes (SnapshotWeb) e depois (SnapshotProjetoWeb), no mesmo
// banco isolado com 1ª abertura (fria) + 5 repetições por cenário.
//
// Rode localmente com:
//
//	ORQ_PLAYWRIGHT=<node_modules/playwright-core> ORQ_CHROMIUM=<chrome> \
//	  go test -tags=browser -v -run TestNavegadorProjetoAntesDepois ./internal/web
func TestNavegadorProjetoAntesDepois(t *testing.T) {
	pw, chrome := ferramentasDoNavegador(t)
	st, err := central.Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	agora := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cen := semearCenarioProjetosCentral(t, st, agora, 6, 0, 0, false)

	cenarios := []struct {
		slug  string
		ondas int
	}{
		{slug: "orq", ondas: 2},
		{slug: "liven-painel", ondas: 1},
		{slug: "plataforma-iac", ondas: 1},
	}

	medirNoNavegador := func(nome, slug string, modo modoLeituraProjeto) (relatorioNavegadorDesempenho, []int64) {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		fc := &fonteControleProjeto{Fonte: st, modo: modo}
		srv := &Servidor{
			St:      st,
			Leitura: fc,
			Porta:   l.Addr().(*net.TCPAddr).Port,
			Agora:   func() time.Time { return agora },
		}
		autenticar(t, srv)
		h := srv.Handler()

		rota := "/projeto/" + slug
		var mu sync.Mutex
		var reqQueries []int64
		httpSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") == "" {
				r.Header.Set("Cookie", cen.cookieGerente)
			}
			var q atomic.Int64
			ctx := central.ComObservadorSQL(r.Context(), func(_ string, _ time.Duration) {
				q.Add(1)
			})
			h.ServeHTTP(w, r.WithContext(ctx))
			if r.URL.Path == rota {
				mu.Lock()
				reqQueries = append(reqQueries, q.Load())
				mu.Unlock()
			}
		})}
		go func() { _ = httpSrv.Serve(l) }()
		t.Cleanup(func() { _ = httpSrv.Close() })

		alvo := fmt.Sprintf("http://127.0.0.1:%d%s", srv.Porta, rota)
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

	for _, c := range cenarios {
		t.Run(c.slug, func(t *testing.T) {
			antes, qAntes := medirNoNavegador("browser_antes_"+c.slug, c.slug, modoProjetoAntigo)
			depois, qDepois := medirNoNavegador("browser_depois_"+c.slug, c.slug, modoProjetoNovo)

			for i, a := range depois.Amostras {
				if a.Status != http.StatusOK {
					t.Fatalf("depois[%d]: status=%d", i, a.Status)
				}
				if a.OndasVisiveis != c.ondas {
					t.Fatalf("depois[%d]: ondasVisiveis=%d, queria %d", i, a.OndasVisiveis, c.ondas)
				}
				if a.LoadEventEndMS > 1000 || a.ConteudoVisivelMS > 1000 {
					t.Fatalf("depois[%d]: loadEventEnd=%.1fms conteudoVisivel=%.1fms (> 1000 ms)", i, a.LoadEventEndMS, a.ConteudoVisivelMS)
				}
				if i < len(qDepois) && qDepois[i] > 22 {
					t.Fatalf("depois[%d]: queries=%d (> 22)", i, qDepois[i])
				}
			}
			if len(qAntes) > 0 && len(qDepois) > 0 && qDepois[0] >= qAntes[0] {
				t.Fatalf("%s: esperava redução de queries no navegador: antes=%d depois=%d", c.slug, qAntes[0], qDepois[0])
			}
			if len(antes.Amostras) != len(depois.Amostras) {
				t.Fatalf("%s: quantidade de amostras divergente: antes=%d depois=%d", c.slug, len(antes.Amostras), len(depois.Amostras))
			}
		})
	}
}
