package enriquecer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// R1.2: barreiras na forja falsa para os dois ordenamentos do parecer:
// (1) consulta atrasada do daemon termina depois do encerramento;
// (2) consulta atrasada termina entre a confirmação do merge e o encerramento.
func TestConsultaAtrasadaNaoDesfazMergeNosDoisOrdenamentos(t *testing.T) {
	for _, nome := range []string{"depois_do_encerramento", "entre_merge_e_encerramento"} {
		t.Run(nome, func(t *testing.T) {
			c := novoCenario(t)
			ctx := context.Background()
			co := c.coord("a", "w1:p1", "")
			c.onda(co, "61")
			o, err := c.st.OndaAberta(ctx, co.Nome)
			if err != nil {
				t.Fatal(err)
			}
			mrSpec := "https://github.com/BasisTI/orq/pull/61"
			mrCod := "https://github.com/BasisTI/orq/pull/49"
			if _, err := c.st.RegistrarSpec(ctx, &co, refs.US{Projeto: "orq", Ref: 61}, "docs/specs/x/tg-61-y", mrSpec, false); err != nil {
				t.Fatal(err)
			}
			link, err := c.st.GerarLink(ctx, &co, refs.US{Projeto: "orq", Ref: 61}, "cliente", 0)
			if err != nil {
				t.Fatal(err)
			}
			c.mr(co, "61", mrCod)

			// Spec mesclada.
			if err := c.st.GravarMR(ctx, mrSpec, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
				t.Fatal(err)
			}

			// Prepara script gh com resposta por URL e barreira exclusiva para o PR #49 em `pr view`.
			barreiraDir := t.TempDir()
			entrou := filepath.Join(barreiraDir, "entrou")
			liberar := filepath.Join(barreiraDir, "liberar")
			defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
			apiResp := filepath.Join(barreiraDir, "api49.json")
			if err := os.WriteFile(apiResp, []byte(`{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			ghScript := "#!/bin/sh\n" +
				"if [ \"$1\" = \"api\" ] && [ \"$2\" = \"repos/BasisTI/orq/pulls/61\" ]; then\n" +
				"  printf '%s' '{\"state\":\"closed\",\"draft\":false,\"merged\":true,\"mergeable_state\":\"unknown\"}'\n" +
				"  exit 0\n" +
				"fi\n" +
				"if [ \"$1\" = \"api\" ] && [ \"$2\" = \"repos/BasisTI/orq/pulls/49\" ]; then\n" +
				"  cat '" + apiResp + "'\n" +
				"  exit 0\n" +
				"fi\n" +
				"if [ \"$1\" = \"pr\" ] && [ \"$2\" = \"view\" ]; then\n" +
				"  printf '%s' \"$3\" > '" + entrou + "'\n" +
				"  while [ ! -f '" + liberar + "' ]; do sleep 0.01; done\n" +
				"  printf '%s' '{\"statusCheckRollup\":[],\"reviewDecision\":\"APPROVED\"}'\n" +
				"  exit 0\n" +
				"fi\n" +
				"exit 0\n"
			ghBin := filepath.Join(barreiraDir, "gh")
			if err := os.WriteFile(ghBin, []byte(ghScript), 0o755); err != nil {
				t.Fatal(err)
			}
			c.env[VariavelBin["gh"]] = ghBin
			c.e.F = c.ferramentas()

			// Inicia consulta do daemon em goroutine: ela lê "pronta" do #49 no `gh api` e trava no `gh pr view 49`.
			doneDaemon := make(chan error, 1)
			go func() {
				_, err := c.e.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR}, Forcar: true})
				doneDaemon <- err
			}()

			// Aguarda daemon entrar no `gh pr view` e exige explicitamente que o PR retido seja #49.
			deadline := time.Now().Add(5 * time.Second)
			for {
				if b, err := os.ReadFile(entrou); err == nil && len(b) > 0 {
					if got := strings.TrimSpace(string(b)); got != "49" {
						t.Fatalf("PR retido na barreira = %q, queria 49", got)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timeout esperando daemon entrar na barreira do gh pr view 49")
				}
				time.Sleep(10 * time.Millisecond)
			}

			// Merge ocorre na forja.
			if err := os.WriteFile(apiResp, []byte(`{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`), 0o644); err != nil {
				t.Fatal(err)
			}

			// Encerramento forçado lê "mesclada" (PR fechado/mesclado não chama `gh pr view`).
			oAtual, err := c.st.VerOnda(ctx, o.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.e.AtualizarMRsOnda(ctx, oAtual); err != nil {
				t.Fatal(err)
			}

			if nome == "entre_merge_e_encerramento" {
				// Libera daemon ANTES de encerrar a onda.
				if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := <-doneDaemon; err != nil {
					t.Fatalf("daemon: %v", err)
				}
				if _, err := c.st.EncerrarOnda(ctx, co.Nome, o.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				// Encerra a onda ANTES de liberar o daemon.
				if _, err := c.st.EncerrarOnda(ctx, co.Nome, o.ID); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := <-doneDaemon; err != nil {
					t.Fatalf("daemon: %v", err)
				}
			}

			// ANTES de qualquer outro ciclo, verifica cache, MR, diário e SpecPorHash.
			cache, err := c.st.LerCache(ctx, central.FonteMR)
			if err != nil {
				t.Fatal(err)
			}
			var vm central.ValorMR
			if err := json.Unmarshal(cache[mrCod].Valor, &vm); err != nil || vm.Estado != "mesclada" {
				t.Fatalf("cache = %s (%v), queria mesclada", string(cache[mrCod].Valor), err)
			}
			oFim, err := c.st.VerOnda(ctx, o.ID)
			if err != nil {
				t.Fatal(err)
			}
			var estadoCod string
			for _, m := range oFim.US[0].MRs {
				if m.URL == mrCod && m.Estado != nil {
					estadoCod = *m.Estado
				}
			}
			if estadoCod != "mesclada" {
				t.Fatalf("mr.estado = %q, queria mesclada", estadoCod)
			}
			sp, err := c.st.SpecPorHash(ctx, central.HashCodigoLink(link.Codigo))
			if err != nil || sp.Estado != central.PublicoEntregue {
				t.Fatalf("SpecPorHash = %+v, %v; queria entregue", sp, err)
			}
			evs, err := c.st.Diario(ctx, &co, FiltroDiarioOnda(o.ID))
			if err != nil {
				t.Fatal(err)
			}
			mescladas, encIdx, mrIdx := 0, -1, -1
			for i, ev := range evs {
				if ev.Tipo == "onda.encerrar" {
					encIdx = i
				}
				if ev.Tipo == "mr.estado" && strings.Contains(string(ev.Detalhe), mrCod) {
					var d struct {
						Para string `json:"para"`
					}
					_ = json.Unmarshal(ev.Detalhe, &d)
					if d.Para != "mesclada" {
						t.Fatalf("evento regressivo no diário: %s", string(ev.Detalhe))
					}
					mescladas++
					mrIdx = i
				}
			}
			if mescladas != 1 || mrIdx < 0 || encIdx < 0 || mrIdx > encIdx {
				t.Fatalf("diário inválido: mescladas=%d mrIdx=%d encIdx=%d", mescladas, mrIdx, encIdx)
			}

			// Controle: segunda gravação idêntica ("mesclada") não duplica evento.
			if err := c.st.GravarMR(ctx, mrCod, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
				t.Fatal(err)
			}
			evs2, err := c.st.Diario(ctx, &co, FiltroDiarioOnda(o.ID))
			if err != nil {
				t.Fatal(err)
			}
			if len(evs2) != len(evs) {
				t.Fatalf("gravação idêntica gerou evento extra: %d -> %d", len(evs), len(evs2))
			}
		})
	}
}

func FiltroDiarioOnda(id int64) central.FiltroDiario {
	return central.FiltroDiario{OndaID: id}
}

// R1.3: janela de 24h, TTL longo de 15m (limites exatos 15m-1s, 15m, 24h, 24h+1s),
// terminalidade, URL compartilhada entre onda aberta e encerrada, e Taiga restrito a ondas abertas.
func TestDaemonOndasEncerradasJanelaETTL(t *testing.T) {
	c := novoCenario(t)
	ctx := context.Background()
	co := c.coord("a", "w1:p1", "")
	c.onda(co, "1")
	o1, err := c.st.OndaAberta(ctx, co.Nome)
	if err != nil {
		t.Fatal(err)
	}
	c.mr(co, "1", urlGH)

	// Antes do encerramento: consulta inicial grava "pronta".
	c.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, argsGH...)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}}); r.Fontes[central.FonteMR].Consultadas != 1 {
		t.Fatalf("inicial = %+v", r.Fontes[central.FonteMR])
	}
	// Encerra a onda e simula falha transitória no encerramento (grava erro no cache com consultado_em=t0).
	c.st.Now = c.rel.agora
	if _, err := c.st.EncerrarOnda(ctx, co.Nome, o1.ID); err != nil {
		t.Fatal(err)
	}
	c.responder("gh", "HTTP 502: Bad Gateway", true, argsGH...)
	if _, err := c.e.AtualizarMRsURLs(ctx, []string{urlGH}, true); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")

	// Forja volta respondendo "mesclada", mas ainda faltam 1s para completar 15 min.
	c.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, argsGH...)
	c.rel.passar(15*time.Minute - time.Second)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}}); r.Fontes[central.FonteMR].EmDia != 1 || r.Fontes[central.FonteMR].Consultadas != 0 {
		t.Fatalf("15m-1s = %+v", r.Fontes[central.FonteMR])
	}

	// Em exatamente 15 min, consulta novamente e recupera para "mesclada".
	c.rel.passar(time.Second)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}}); r.Fontes[central.FonteMR].Consultadas != 1 || len(r.Fontes[central.FonteMR].Erros) != 0 {
		t.Fatalf("15m = %+v", r.Fontes[central.FonteMR])
	}
	oFim, err := c.st.VerOnda(ctx, o1.ID)
	if err != nil || oFim.US[0].MRs[0].Estado == nil || *oFim.US[0].MRs[0].Estado != "mesclada" {
		t.Fatalf("após 15m = %+v, %v", oFim.US[0].MRs, err)
	}

	// Já terminal: mesmo após mais 20 min, não entra mais na consulta do daemon.
	c.rel.passar(20 * time.Minute)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}}); r.Fontes[central.FonteMR].Consultadas != 0 || r.Fontes[central.FonteMR].EmDia != 0 {
		t.Fatalf("após terminal = %+v", r.Fontes[central.FonteMR])
	}

	// Onda encerrada há exatamente 24h vs 24h+1s (com MR não terminal).
	c.onda(co, "2")
	o2, err := c.st.OndaAberta(ctx, co.Nome)
	if err != nil {
		t.Fatal(err)
	}
	c.mr(co, "2", urlGL)
	c.responder("glab", `{"state":"opened","draft":false,"detailed_merge_status":"mergeable","merged_at":null,"web_url":"`+urlGL+`"}`, false, argsGL...)
	if _, err := c.st.EncerrarOnda(ctx, co.Nome, o2.ID); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(24 * time.Hour)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR, central.FonteTaiga}}); r.Fontes[central.FonteMR].Consultadas != 1 || r.Fontes[central.FonteTaiga].Consultadas != 0 {
		t.Fatalf("exatamente 24h (e Taiga fora de encerrada): mr=%+v taiga=%+v", r.Fontes[central.FonteMR], r.Fontes[central.FonteTaiga])
	}
	// 24h + 1s (com forcar para garantir que é a janela de 24h que exclui, não o TTL).
	c.rel.passar(time.Second)
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}, Forcar: true}); r.Fontes[central.FonteMR].Consultadas != 0 {
		t.Fatalf("24h+1s = %+v", r.Fontes[central.FonteMR])
	}

	// URL compartilhada entre onda aberta e onda encerrada usa TTL normal (60s) e consulta uma única vez.
	c.onda(co, "3")
	c.mr(co, "3", urlGL)
	c.rel.passar(61 * time.Second)
	c.chamadas("glab")
	if r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}}); r.Fontes[central.FonteMR].Consultadas != 1 {
		t.Fatalf("compartilhada aberta+encerrada = %+v", r.Fontes[central.FonteMR])
	}
	if len(c.chamadas("glab")) != 1 {
		t.Fatalf("esperava 1 chamada ao glab para URL compartilhada")
	}
}

// R1.3: 401 misto com 2 URLs GitHub e 1 URL GitLab.
func TestAtualizarMRsOnda401Misto(t *testing.T) {
	c := novoCenario(t)
	ctx := context.Background()
	co := c.coord("a", "w1:p1", "")
	c.onda(co, "10")
	o, err := c.st.OndaAberta(ctx, co.Nome)
	if err != nil {
		t.Fatal(err)
	}
	gh1 := "https://github.com/BasisTI/orq/pull/10"
	gh2 := "https://github.com/BasisTI/orq/pull/11"
	c.mr(co, "10", gh1)
	c.mr(co, "10", gh2)
	c.mr(co, "10", urlGL)

	// Estado prévio bom "pronta" nas duas GitHub.
	if err := c.st.GravarMR(ctx, gh1, central.ValorMR{Estado: "pronta"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.st.GravarMR(ctx, gh2, central.ValorMR{Estado: "pronta"}, nil); err != nil {
		t.Fatal(err)
	}

	c.responder("gh", "HTTP 401: Bad credentials", true, "api", "repos/BasisTI/orq/pulls/10")
	c.responder("glab", `{"state":"merged","draft":false,"detailed_merge_status":"not_open","merged_at":"2026-12-17T10:00:00Z","web_url":"`+urlGL+`"}`, false, argsGL...)

	oAtual, err := c.st.VerOnda(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.e.AtualizarMRsOnda(ctx, oAtual)
	if err != nil {
		t.Fatalf("AtualizarMRsOnda: %v", err)
	}
	if r.Consultadas != 2 || r.Suspensas != 1 || len(r.Erros) != 1 || r.Erros[0].Chave != gh1 || r.Erros[0].Erro.Codigo != ErrAutenticacao {
		t.Fatalf("401 misto = %+v", r)
	}
	// Verifica último valor bom preservado nas GH e "mesclada" gravada na GL.
	oFim, err := c.st.VerOnda(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	estados := map[string]string{}
	for _, m := range oFim.US[0].MRs {
		if m.Estado != nil {
			estados[m.URL] = *m.Estado
		}
	}
	if estados[gh1] != "pronta" || estados[gh2] != "pronta" || estados[urlGL] != "mesclada" {
		t.Fatalf("estados = %+v", estados)
	}
}

// R6.2: integração entre o cache em memória compartilhado da #116 (cacheMR) e a consulta forçada
// no encerramento / por US da #118: leitura normal compartilha o detalhe sem duplicar chamada à
// forja; consulta forçada após leitura quente fura o cache em memória e captura o merge.
func TestR6CacheMRCompartilhadoComLeituraSpecEForcar(t *testing.T) {
	c := novoCenario(t)
	ctx := context.Background()
	co := c.coord("a", "w1:p1", "")
	c.onda(co, "61")
	o, err := c.st.OndaAberta(ctx, co.Nome)
	if err != nil {
		t.Fatal(err)
	}
	mrSpec := "https://github.com/BasisTI/orq/pull/61"
	if _, err := c.st.RegistrarSpec(ctx, &co, refs.US{Projeto: "orq", Ref: 61}, "docs/specs/x/tg-61-y", mrSpec, false); err != nil {
		t.Fatal(err)
	}

	c.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean","head":{"sha":"abc123","ref":"feat"},"base":{"ref":"main"}}`, false, "api", "repos/BasisTI/orq/pulls/61")
	c.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "61", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")

	contarAPI := func(chamadas [][]string, pr string) int {
		n := 0
		for _, a := range chamadas {
			if len(a) >= 2 && a[0] == "api" && strings.Contains(a[1], pr) {
				n++
			}
		}
		return n
	}

	// 1) Leitura de spec aquece cacheMR com forcar=false (1 chamada `gh api`).
	d, err := c.e.obterDetalheMR(ctx, mrSpec, false, true)
	if err != nil || d.Estado != "pronta" {
		t.Fatalf("obterDetalheMR inicial = %+v, %v", d, err)
	}
	if n := contarAPI(c.chamadas("gh"), "pulls/61"); n != 1 {
		t.Fatalf("chamadas api após aquecer cacheMR = %d, queria 1", n)
	}

	// 2) Enriquecedor de MR (forcar=false) compartilha cacheMR quente: zero nova chamada `gh api`.
	r := c.atualizar(Opcoes{Fontes: []string{central.FonteMR}})
	if r.Fontes[central.FonteMR].Consultadas != 1 || len(r.Fontes[central.FonteMR].Erros) != 0 {
		t.Fatalf("atualizar normal = %+v", r.Fontes[central.FonteMR])
	}
	cache, err := c.st.LerCache(ctx, central.FonteMR)
	if err != nil {
		t.Fatal(err)
	}
	var vm central.ValorMR
	if err := json.Unmarshal(cache[mrSpec].Valor, &vm); err != nil || vm.SHA != "abc123" {
		t.Fatalf("cabeça do detalhe compartilhado = %q, erro %v", vm.SHA, err)
	}
	if n := contarAPI(c.chamadas("gh"), "pulls/61"); n != 0 {
		t.Fatalf("enriquecedor furou cacheMR em leitura normal: %d chamadas api", n)
	}

	// 3) Forja muda para mesclada com cacheMR ainda quente; AtualizarMRsOnda (forcar=true) consulta ao vivo.
	c.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown","head":{"sha":"abc123","ref":"feat"},"base":{"ref":"main"}}`, false, "api", "repos/BasisTI/orq/pulls/61")
	oAtual, err := c.st.VerOnda(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	rEnc, err := c.e.AtualizarMRsOnda(ctx, oAtual)
	if err != nil || rEnc.Consultadas != 1 || len(rEnc.Erros) != 0 {
		t.Fatalf("AtualizarMRsOnda = %+v, %v", rEnc, err)
	}
	if n := contarAPI(c.chamadas("gh"), "pulls/61"); n != 1 {
		t.Fatalf("AtualizarMRsOnda não furou cacheMR quente: %d chamadas api, queria 1", n)
	}
	oFim, err := c.st.VerOnda(ctx, o.ID)
	if err != nil || oFim.US[0].MRs[0].Estado == nil || *oFim.US[0].MRs[0].Estado != "mesclada" {
		t.Fatalf("estado após AtualizarMRsOnda = %+v, %v", oFim.US[0].MRs, err)
	}

	// 4) AtualizarUS com forcar=true também propaga forcar para o cacheMR quente.
	mrCod := "https://github.com/BasisTI/orq/pull/49"
	c.mr(co, "61", mrCod)
	c.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	c.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	if _, err := c.e.obterDetalheMR(ctx, mrCod, false, false); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")
	c.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	_, u61, err := c.st.LocalizarUS(ctx, &co, refs.US{Projeto: "orq", Ref: 61})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.e.AtualizarUS(ctx, u61, Opcoes{Fontes: []string{central.FonteMR}, Forcar: true}); err != nil {
		t.Fatal(err)
	}
	if n := contarAPI(c.chamadas("gh"), "pulls/49"); n != 1 {
		t.Fatalf("AtualizarUS(forcar=true) não furou cacheMR quente: %d chamadas api, queria 1", n)
	}
	_, u61Fim, err := c.st.LocalizarUS(ctx, &co, refs.US{Projeto: "orq", Ref: 61})
	if err != nil {
		t.Fatal(err)
	}
	var est49 string
	for _, m := range u61Fim.MRs {
		if m.URL == mrCod && m.Estado != nil {
			est49 = *m.Estado
		}
	}
	if est49 != "mesclada" {
		t.Fatalf("mrCod após AtualizarUS(forcar=true) = %q, queria mesclada", est49)
	}
}
