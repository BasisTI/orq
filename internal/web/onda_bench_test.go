package web

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/jackc/pgx/v5"
)

// massaOndas mantém os alvos e a lista de abertas fixos e varia só o histórico
// visível. As ondas 1 e 3 têm 50 US e 5.000 eventos, a 2 tem 2 US e 30 eventos.
// Só a 3 está aberta. A carga em lote só toca o esquema descartável do teste.
func massaOndas(t testing.TB, extras int) (*Servidor, string) {
	t.Helper()
	ctx := context.Background()
	url := pgteste.Novo(t)
	st, err := central.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := &Servidor{St: st, Porta: 8080}
	cookie := autenticar(t, srv)
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	_, err = db.Exec(ctx, fmt.Sprintf(`
		INSERT INTO coordenador(nome, registrado_em, registrado_por) VALUES ('coord','2026-01-01T00:00:00Z','ana');

		INSERT INTO onda(id,coordenador,titulo,autorizacao_ate,ordem,criada_em,encerrada_em,dono_id)
		SELECT i,'coord','Onda '||i,'merge','livre','2026-01-01T00:00:00Z',
		       CASE WHEN i<>3 THEN '2026-01-03T00:00:00Z' END,'ana' FROM generate_series(1,%d) i;

		INSERT INTO us(projeto,ref,onda_id,posicao,status,atualizado_em)
		SELECT CASE WHEN n=2 THEN 'outro' ELSE 'orq' END,id*100+n,id,n,
		       CASE WHEN id=3 THEN 'exec' ELSE 'done' END,'2026-01-02T00:00:00Z'
		FROM onda CROSS JOIN LATERAL generate_series(1,CASE WHEN id=2 THEN 2 WHEN id<=3 THEN 50 ELSE 5 END) n;

		INSERT INTO telemetria_evento(projeto,ref,onda_id,tipo,chave,observado_em)
		SELECT projeto,ref,onda_id,'elegivel','inicio',atualizado_em FROM us;

		INSERT INTO evento(ts,coordenador,onda_id,tipo,detalhe)
		SELECT '2026-01-02T00:00:00Z','coord',id,'onda.adicionar',json_build_object('us',array['orq/'||n])::text
		FROM onda CROSS JOIN LATERAL generate_series(1,CASE WHEN id=2 THEN 30 WHEN id<=3 THEN 5000 ELSE 5 END) n
		ORDER BY n,id;

		ANALYZE onda; ANALYZE us; ANALYZE evento; ANALYZE telemetria_evento;
	`, extras+3))
	if err != nil {
		t.Fatal(err)
	}
	return srv, cookie
}

func benchmarkPagina(b *testing.B, caminho string) {
	for _, extras := range []int{0, 50, 250} {
		b.Run(fmt.Sprintf("encerradas_extras_%d", extras), func(b *testing.B) {
			srv, cookie := massaOndas(b, extras)
			h := srv.Handler()
			b.ReportAllocs()
			for b.Loop() {
				r := httptest.NewRequest("GET", "http://127.0.0.1:8080"+caminho, nil)
				r.Header.Set("Cookie", cookie)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != 200 {
					b.Fatalf("GET %s = %d", caminho, w.Code)
				}
			}
		})
	}
}

func BenchmarkAbrirOnda(b *testing.B)            { benchmarkPagina(b, "/onda/1") }
func BenchmarkAbrirOndaDiario(b *testing.B)      { benchmarkPagina(b, "/onda/1?aba=diario") }
func BenchmarkAbrirOndaAtiva(b *testing.B)       { benchmarkPagina(b, "/onda/3") }
func BenchmarkAbrirOndaAtivaDiario(b *testing.B) { benchmarkPagina(b, "/onda/3?aba=diario") }
func BenchmarkListarProjeto(b *testing.B)        { benchmarkPagina(b, "/projeto/orq") }
