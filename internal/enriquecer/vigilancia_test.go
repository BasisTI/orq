package enriquecer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Exercita os dois ciclos de produção até o diagnóstico, sem semear o cache da Store.
func TestVigilanciaCabecaMR(t *testing.T) {
	for _, produtor := range []string{"daemon", "servidor"} {
		for _, forja := range []string{"gh", "glab"} {
			t.Run(produtor+"/"+forja, func(t *testing.T) {
				testarCabecaMR(t, produtor, forja)
			})
		}
	}
}

func testarCabecaMR(t *testing.T, produtor, forja string) {
	ctx := t.Context()
	c := novoCenario(t)
	co := c.coord("vig", "", "")
	c.onda(co, "orq/1")
	o, err := c.st.OndaAberta(ctx, co.Nome)
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 1}
	url, args := urlGH, argsGH
	if forja == "glab" {
		url, args = urlGL, argsGL
	}

	var resposta atomic.Value
	var srv *Servidor
	if produtor == "servidor" {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/graphql" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			body := resposta.Load().(string)
			if body == "" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.Write([]byte(body))
		}))
		t.Cleanup(api.Close)
		if forja == "glab" {
			url = api.URL + "/basis/app/-/merge_requests/41"
		}
		srv = &Servidor{St: c.st, Now: c.rel.agora, Config: ConfigServidor{GitHubAPIURL: api.URL, GitHubToken: "teste", GitLabURL: api.URL, GitLabToken: "teste"}}
	}
	c.mr(co, "orq/1", url)
	atualizar := func(sha string, falha, forcar bool) *ResultadoFonte {
		t.Helper()
		body := `{"state":"open","head":{"sha":"` + sha + `"}}`
		if forja == "glab" {
			body = `{"state":"opened","sha":"` + sha + `"}`
		}
		if falha {
			body = ""
		}
		if srv == nil {
			c.responder(forja, body, falha, args...)
			return c.atualizar(Opcoes{Fontes: []string{central.FonteMR}, Forcar: forcar}).Fontes[central.FonteMR]
		}
		// O servidor não tem --forcar. TTL zero exige consulta neste ciclo.
		if forcar {
			srv.TTL = map[string]time.Duration{central.FonteMR: 0}
		}
		resposta.Store(body)
		r, err := srv.Ciclo(ctx)
		srv.TTL = nil
		if err != nil {
			t.Fatal(err)
		}
		return r.Fontes[central.FonteMR]
	}
	conferir := func(sha string) {
		t.Helper()
		cache, err := c.st.LerCache(ctx, central.FonteMR)
		if err != nil {
			t.Fatal(err)
		}
		var v central.ValorMR
		if err := json.Unmarshal(cache[url].Valor, &v); err != nil || v.SHA != sha || cache[url].Erro != nil {
			t.Fatalf("cache de %s: %+v, erro %v, esperado %q", url, cache[url], err, sha)
		}
	}
	avaliar := func() central.DiagnosticoVigilancia {
		t.Helper()
		if err := c.st.AvaliarVigilancia(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
		ds, err := c.st.ConsultarVigilancia(ctx, o.ID, &u)
		if err != nil || len(ds) != 1 {
			t.Fatal(ds, err)
		}
		return ds[0]
	}
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	atualizar(a, false, false)
	conferir(a)
	r, err := c.st.ReservarCapacidade(ctx, &co, central.PedidoReserva{OndaID: o.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao", Dono: co.Nome, ChaveIdempotente: "vig", TTLMS: 900000})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	obs := central.ObservacaoLocalAcompanhamento{OndaID: o.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{PRURL: url, SHAAlvo: a, RelatorioHash: strings.Repeat("c", 64), RelatorioVeredito: "aprovada", AchadosBloqueantes: &zero, AchadosSerios: &zero}}
	divergente := obs
	divergente.Evidencia.SHAAlvo = b
	if _, _, err = c.st.RegistrarObservacaoAcompanhamento(ctx, divergente); err == nil || output.AsError(err).Code != "sha_divergente_da_mr" {
		t.Fatalf("entrega divergente: %v", err)
	}
	if _, _, err = c.st.RegistrarObservacaoAcompanhamento(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if d := avaliar(); d.Situacao != "observando" {
		t.Fatal(d)
	}
	c.rel.passar(30 * time.Second)
	if x := atualizar(b, false, false); x.EmDia != 1 || x.Consultadas != 0 {
		t.Fatal(x)
	}
	conferir(a)
	c.rel.passar(30 * time.Second)
	var aberta central.DiagnosticoVigilancia
	for minuto := 1; minuto <= 10; minuto++ {
		if minuto > 1 {
			c.rel.passar(time.Minute)
		}
		if x := atualizar(a, false, false); x.Consultadas != 1 {
			t.Fatal(x)
		}
		aberta = avaliar()
		if aberta.Duracao != int64(minuto*60) || len(aberta.Entregas) != 1 || (aberta.Ocorrencia != 0) != (minuto == 10) {
			t.Fatalf("minuto %d: %+v", minuto, aberta)
		}
	}
	c.rel.passar(time.Second)
	if x := atualizar("", true, true); len(x.Erros) != 1 {
		t.Fatal(x)
	}
	if d := avaliar(); d.Situacao != "nao_confirmado" || d.Ocorrencia != aberta.Ocorrencia {
		t.Fatal(d)
	}
	c.rel.passar(central.PrazoVencido[central.FonteMR] + time.Second)
	atualizar("", false, false)
	conferir("")
	if d := avaliar(); d.Motivo != "cache_mr_indisponivel" || d.Ocorrencia != aberta.Ocorrencia {
		t.Fatal(d)
	}
	c.rel.passar(time.Second)
	atualizar(a, false, true)
	conferir(a)
	if d := avaliar(); d.Situacao != "alerta" || d.Ocorrencia != aberta.Ocorrencia {
		t.Fatal(d)
	}
	c.rel.passar(time.Second)
	atualizar(b, false, true)
	conferir(b)
	if d := avaliar(); d.Motivo != "sha_superado" || d.Ocorrencia != 0 || len(d.Entregas) != 0 {
		t.Fatal(d)
	}
}
