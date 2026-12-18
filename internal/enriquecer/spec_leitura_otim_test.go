package enriquecer

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// contarOperacoesGH classifica chamadas a `gh` por tipo de operação para auditar contagens.
func contarOperacoesGH(chamadas [][]string) map[string]int {
	out := map[string]int{}
	for _, ch := range chamadas {
		s := strings.Join(ch, " ")
		switch {
		case strings.Contains(s, "/pulls/"):
			out["mr"]++
		case strings.Contains(s, "pr view"):
			out["situacao"]++
		case strings.Contains(s, "/branches/"):
			out["branch"]++
		case strings.Contains(s, "/git/trees/"):
			out["tree"]++
		case strings.Contains(s, "/git/blobs/"):
			out["blob"]++
		default:
			out["outro"]++
		}
	}
	return out
}

func contarOperacoesGL(chamadas [][]string) map[string]int {
	out := map[string]int{}
	for _, ch := range chamadas {
		s := strings.Join(ch, " ")
		switch {
		case strings.Contains(s, "/merge_requests/"):
			out["mr"]++
		case strings.Contains(s, "/repository/branches/"):
			out["branch"]++
		case strings.Contains(s, "/repository/tree?"):
			out["tree"]++
		case strings.Contains(s, "/repository/blobs/"):
			out["blob"]++
		default:
			out["outro"]++
		}
	}
	return out
}

// arvoreGHComIDs permite fixar tree IDs e blob IDs idênticos entre commits diferentes (ex.: commit
// irmão na branch alvo sem alterar a pasta da spec nem os .md do épico).
func arvoreGHComIDs(f *falsos, sha, idEpico, idPasta, idIrma string, spec, epico []arq, prefixoBlob string) {
	id := func(segs ...string) string { return "t-" + sha + "-" + strings.Join(segs, "-") }
	arvore := func(ref string, es []map[string]any) {
		f.responder("gh", js(map[string]any{"tree": es, "truncated": false}), false, "api", "repos/BasisTI/orq/git/trees/"+ref)
	}
	arvore(sha, []map[string]any{{"path": "docs", "type": "tree", "sha": id("docs")}})
	arvore(id("docs"), []map[string]any{{"path": "specs", "type": "tree", "sha": id("docs", "specs")}})
	arvore(id("docs", "specs"), []map[string]any{{"path": "epico", "type": "tree", "sha": idEpico}})
	entradas := func(as []arq) []map[string]any {
		var es []map[string]any
		for _, a := range as {
			modo := a.Modo
			if modo == "" {
				modo = "100644"
			}
			tam := a.Tamanho
			if tam == 0 {
				tam = int64(len(a.Conteudo))
			}
			bid := "b-" + prefixoBlob + "-" + strings.ReplaceAll(a.Nome, "/", "-")
			es = append(es, map[string]any{"path": a.Nome, "type": "blob", "mode": modo, "sha": bid, "size": tam})
			f.responder("gh", js(map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(a.Conteudo)), "encoding": "base64"}), false,
				"api", "repos/BasisTI/orq/git/blobs/"+bid)
		}
		return es
	}
	es := entradas(epico)
	es = append(es,
		map[string]any{"path": "tg-59-x", "type": "tree", "sha": idPasta},
		map[string]any{"path": "tg-60-y", "type": "tree", "sha": idIrma},
	)
	arvore(idEpico, es)
	arvore(idPasta, entradas(spec))
}

// R1.1: Spec com MR fechada ou código mesclado gera 0 chamadas à forja (GitHub e GitLab),
// inclusive após reinício, após 5 min e com validação pendente.
func TestR11ZeroChamadasFechadaECodigoMesclado(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaAprov, ""); err != nil {
		t.Fatal(err)
	}
	// MR fechada sem merge conhecida na Store.
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "fechada"}, nil); err != nil {
		t.Fatal(err)
	}
	svc := &LeituraSpecs{E: c.e}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(6 * time.Minute)
	// Simula reinício com nova instância de LeituraSpecs.
	svc2 := &LeituraSpecs{E: c.e}
	if err := svc2.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("MR fechada gerou chamadas à forja: %v", ch)
	}

	// Segunda US no GitLab com MR da spec mesclada e MR de código mesclada -> 0 chamadas.
	u2 := refs.US{Projeto: "orq", Ref: 60}
	mrGLSpec := "https://gitlab.basis.com.br/basis/orq/-/merge_requests/10"
	mrGLCod := "https://gitlab.basis.com.br/basis/orq/-/merge_requests/11"
	if _, err := c.st.AdicionarUS(ctx, &co, 1, central.NovaAdicao{US: []refs.US{u2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.RegistrarSpec(ctx, &co, u2, pastaSpec, mrGLSpec, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.st.AdicionarMR(ctx, &co, u2, mrGLCod); err != nil {
		t.Fatal(err)
	}
	if err := c.st.GravarMR(ctx, mrGLSpec, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.st.GravarMR(ctx, mrGLCod, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc2.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(6 * time.Minute)
	if err := svc2.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("glab"); len(ch) != 0 {
		t.Fatalf("código mesclado no GitLab gerou chamadas à forja: %v", ch)
	}
}

// R1.1 + R1.2: Fechamento descoberto pelo fallback é memorizado (0 chamadas seguintes) e reabertura
// confirmada pelo enriquecedor volta a ler a spec.
func TestR11FechamentoFallbackEReabertura(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops := contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 1 || ops["tree"] != 0 || ops["blob"] != 0 {
		t.Fatalf("descoberta de fechada esperava 1 mr e 0 tree/blob, veio %v", ops)
	}
	// Sem erro gravado em spec_leitura.
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Leitura != nil {
		t.Fatalf("fechada não devia gravar erro em spec_leitura: %+v, %v", sc.Leitura, err)
	}
	// Ciclos seguintes (inclusive após 5 min): 0 chamadas porque o fechamento foi memorizado.
	for _, dt := range []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute} {
		c.rel.passar(dt)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("fechada memorizada gerou chamadas: %v", ch)
	}

	// Reabertura observada pelo enriquecedor de MR: volta a ler a spec.
	cabecaGH(c.falsos, shaCabeca)
	c.responder("gh", js(map[string]any{"statusCheckRollup": []any{}, "reviewDecision": ""}), false, "pr", "view", "59", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	sp, ep := arquivosSpec("reaberta")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	c.rel.passar(time.Minute)
	if _, err := c.e.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR}}); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 0 || ops["blob"] == 0 {
		t.Fatalf("após reabertura devia reutilizar detalhe do cache (0 mr) e ler blobs: %v", ops)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.Arquivos[0].Conteudo != "reaberta" {
		t.Fatalf("spec reaberta não lida: %+v, %v", sc, err)
	}
}

// R1.2: Compartilhamento de DetalheMR entre atualizarMRs e LeituraSpecs em 0/15/30/45/60 s
// e coordenação concorrente (singleflight) com barreiras sob -race.
func TestR12CompartilhamentoMRTTL60sEConcorrencia(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}
	cabecaGH(c.falsos, shaCabeca)
	c.responder("gh", js(map[string]any{"statusCheckRollup": []any{}, "reviewDecision": ""}), false, "pr", "view", "59", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	sp, ep := arquivosSpec("v1")
	arvoreGH(c.falsos, shaCabeca, sp, ep)

	// t = 0 s: atualizarMRs consulta MR (1 chamada api/pulls + 1 pr view); LeituraSpecs reutiliza (0 api/pulls).
	if _, err := c.e.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops := contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 1 || ops["situacao"] != 1 {
		t.Fatalf("t=0s esperava 1 mr e 1 situacao compartilhados, veio %v", ops)
	}

	// t = 15, 30, 45 s: ambos rodam e fazem 0 chamadas à forja.
	for _, passo := range []int{15, 30, 45} {
		c.rel.passar(15 * time.Second)
		if _, err := c.e.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR}}); err != nil {
			t.Fatal(err)
		}
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if ch := c.chamadas("gh"); len(ch) != 0 {
			t.Fatalf("t=%ds esperava 0 chamadas, veio %v", passo, ch)
		}
	}

	// t = 60 s: sobreposição real com barreira no ConsultarMRDetalhe (singleflight sob -race).
	c.rel.passar(15 * time.Second)
	entrou := make(chan struct{}, 2)
	liberar := make(chan struct{})
	var chamadasMR atomic.Int32
	c.e.cacheMR.hookConsultaDetalhe = func(ctx context.Context, rawURL string) (DetalheMR, error) {
		chamadasMR.Add(1)
		entrou <- struct{}{}
		<-liberar
		return c.e.F.ConsultarMRDetalhe(ctx, rawURL)
	}
	defer func() { c.e.cacheMR.hookConsultaDetalhe = nil }()
	var wg sync.WaitGroup
	wg.Add(2)
	var errMR, errSpec error
	go func() {
		defer wg.Done()
		_, errMR = c.e.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR}})
	}()
	go func() {
		defer wg.Done()
		errSpec = svc.Ciclo(ctx)
	}()
	<-entrou
	// Dá tempo curto para a segunda goroutine estacionar no singleflight antes de liberar.
	time.Sleep(25 * time.Millisecond)
	close(liberar)
	wg.Wait()
	if errMR != nil || errSpec != nil {
		t.Fatalf("concorrência t=60s: errMR=%v errSpec=%v", errMR, errSpec)
	}
	if n := chamadasMR.Load(); n != 1 {
		t.Fatalf("t=60s concorrente chamou api/pulls %d vezes, queria 1 (singleflight)", n)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != shaCabeca {
		t.Fatalf("cache após t=60s: %+v, %v", sc, err)
	}
}

// R1.3: Spec mesclada em 299/300 s, commit irmão no mesmo épico sem baixar blobs (GitHub e GitLab),
// detecção de alteração no README/modo, pasta na raiz, expulsão por limite e erro de escrita.
func TestR13Mesclada299_300sArvoreSemBlobsEErroEscrita(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	c.responder("gh", js(map[string]any{"state": "closed", "merged": true, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaAprov}}), false, "api", "repos/BasisTI/orq/branches/main")
	sp, ep := arquivosSpec("v1")
	arvoreGHComIDs(c.falsos, shaAprov, "epico-t1", "pasta-t1", "irma-t1", sp, ep, "v1")

	// 1º ciclo (aquecimento): 1 mr (descobrir Alvo), 1 branch, 5 trees (docs, specs, epico, lista epico, lista pasta), 4 blobs.
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops := contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 1 || ops["branch"] != 1 || ops["tree"] != 5 || ops["blob"] != 4 {
		t.Fatalf("aquecimento mesclada: %v", ops)
	}

	// Aos 299 s: 0 chamadas.
	c.rel.passar(299 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("aos 299 s esperava 0 chamadas, veio %v", ch)
	}

	// Aos 300 s: commit irmão na main (muda idEpico e idIrma, mas mantém pasta-t1 e blobs do épico).
	c.rel.passar(time.Second)
	c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaRebased}}), false, "api", "repos/BasisTI/orq/branches/main")
	arvoreGHComIDs(c.falsos, shaRebased, "epico-t2", "pasta-t1", "irma-t2", sp, ep, "v1")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 0 || ops["branch"] != 1 || ops["tree"] != 4 || ops["blob"] != 0 {
		t.Fatalf("commit irmão aos 300 s esperava mr=0 branch=1 tree=4 blob=0, veio %v", ops)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != shaRebased || sc.Versao.Arquivos[0].Conteudo != "v1" {
		t.Fatalf("promoção de SHA sem blobs falhou: %+v, %v", sc, err)
	}

	// Aos +300 s: README do épico mudou -> detecta mudança e baixa blobs.
	c.rel.passar(5 * time.Minute)
	sha3 := "3333333333333333"
	c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": sha3}}), false, "api", "repos/BasisTI/orq/branches/main")
	epNovo := []arq{{Nome: "README.md", Conteudo: "épico v2"}}
	arvoreGHComIDs(c.falsos, sha3, "epico-t3", "pasta-t1", "irma-t2", sp, epNovo, "v2")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 0 || ops["branch"] != 1 || ops["blob"] == 0 {
		t.Fatalf("mudança no README devia baixar blobs sem mr: %v", ops)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != sha3 || sc.Versao.Arquivos[3].Conteudo != "épico v2" {
		t.Fatalf("README atualizado não gravado: %+v, %v", sc, err)
	}

	// Expulsão por limite de memória: força releitura completa no próximo commit sem mudança.
	svc.LimiteCacheBytes = 10 // menor que o tamanho da entrada -> expulsa na próxima gravação
	svc.cache = nil
	svc.cacheBytes = 0
	c.rel.passar(5 * time.Minute)
	sha4 := "4444444444444444"
	c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": sha4}}), false, "api", "repos/BasisTI/orq/branches/main")
	arvoreGHComIDs(c.falsos, sha4, "epico-t4", "pasta-t1", "irma-t2", sp, epNovo, "v2")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["blob"] != 4 {
		t.Fatalf("após expulsão/frio esperava releitura completa (4 blobs), veio %v", ops)
	}
	if len(svc.cache) != 0 {
		t.Fatalf("entrada acima do limite não devia ficar no cache: %d", len(svc.cache))
	}
}

// R1.3 GitLab + pasta na raiz (epico == "."): 1 chamada repository/tree no épico e 0 blobs
// quando a árvore não muda.
func TestR13GitLabSemBlobsEPastaNaRaiz(t *testing.T) {
	ctx := context.Background()
	c := novoCenario(t)
	co := c.coord("alfa", "wA:p1", "")
	u := refs.US{Projeto: "orq", Ref: 70}
	mrGL := "https://gitlab.basis.com.br/basis/orq/-/merge_requests/70"
	proj := url.QueryEscape("basis/orq")
	if _, err := c.st.CriarOnda(ctx, co, central.NovaOnda{Titulo: "o", US: []refs.US{u}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.RegistrarSpec(ctx, &co, u, pastaSpec, mrGL, false); err != nil {
		t.Fatal(err)
	}
	if err := c.st.GravarMR(ctx, mrGL, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
		t.Fatal(err)
	}
	c.responder("glab", js(map[string]any{"state": "merged", "sha": shaCabeca, "source_branch": "tg-70", "target_branch": "main", "web_url": mrGL}), false,
		"api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/merge_requests/70")
	arvoreGL := func(ref, dir string, es []map[string]any) {
		c.responder("glab", js(es), false, "api", "--hostname", "gitlab.basis.com.br",
			"projects/"+proj+"/repository/tree?path="+url.QueryEscape(dir)+"&ref="+ref+"&per_page=100&page=1")
	}
	c.responder("glab", js(map[string]any{"commit": map[string]any{"id": shaAprov}}), false, "api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/branches/main")
	arvoreGL(shaAprov, epicoSpec, []map[string]any{
		{"id": "t-pasta-1", "path": pastaSpec, "type": "tree", "mode": "040000"},
		{"id": "b-readme", "path": epicoSpec + "/README.md", "type": "blob", "mode": "100644"},
	})
	arvoreGL(shaAprov, pastaSpec, []map[string]any{
		{"id": "b-spec", "path": pastaSpec + "/spec.md", "type": "blob", "mode": "100644"},
	})
	c.responder("glab", "spec gl", false, "api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/blobs/b-spec/raw")
	c.responder("glab", "readme gl", false, "api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/blobs/b-readme/raw")

	svc := &LeituraSpecs{E: c.e}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("glab")

	// Commit novo na main sem mudança na pasta nem no README: 1 branch + 1 tree do épico + 0 blobs.
	c.rel.passar(5 * time.Minute)
	c.responder("glab", js(map[string]any{"commit": map[string]any{"id": shaRebased}}), false, "api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/branches/main")
	arvoreGL(shaRebased, epicoSpec, []map[string]any{
		{"id": "t-pasta-1", "path": pastaSpec, "type": "tree", "mode": "040000"},
		{"id": "t-irma-nova", "path": epicoSpec + "/tg-99-outra", "type": "tree", "mode": "040000"},
		{"id": "b-readme", "path": epicoSpec + "/README.md", "type": "blob", "mode": "100644"},
	})
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops := contarOperacoesGL(c.chamadas("glab"))
	if ops["mr"] != 0 || ops["branch"] != 1 || ops["tree"] != 1 || ops["blob"] != 0 {
		t.Fatalf("GitLab sem mudança esperava mr=0 branch=1 tree=1 blob=0, veio %v", ops)
	}

	// Pasta na raiz no GitHub (epico == "."): não chama descerGitHub com ".".
	f := novosFalsos(t)
	f.responder("gh", js(map[string]any{"tree": []map[string]any{{"path": "specs", "type": "tree", "sha": "t-raiz-1"}}, "truncated": false}), false, "api", "repos/BasisTI/orq/git/trees/"+shaAprov)
	f.responder("gh", js(map[string]any{"tree": []map[string]any{{"path": "spec.md", "type": "blob", "mode": "100644", "sha": "b-raiz", "size": 4}}, "truncated": false}), false, "api", "repos/BasisTI/orq/git/trees/t-raiz-1")
	f.responder("gh", js(map[string]any{"content": base64.StdEncoding.EncodeToString([]byte("raiz")), "encoding": "base64"}), false, "api", "repos/BasisTI/orq/git/blobs/b-raiz")
	as, ass, mudou, err := f.ferramentas().lerSpecSeMudou(ctx, prSpec, "specs", shaAprov, assinaturaArvoreSpec{})
	if err != nil || !mudou || len(as) != 1 || as[0].Conteudo != "raiz" || !ass.valida() {
		t.Fatalf("raiz: as=%+v ass=%+v mudou=%v err=%v", as, ass, mudou, err)
	}
	f.chamadas("gh")
	f.responder("gh", js(map[string]any{"tree": []map[string]any{{"path": "specs", "type": "tree", "sha": "t-raiz-1"}}, "truncated": false}), false, "api", "repos/BasisTI/orq/git/trees/"+shaRebased)
	_, _, mudou, err = f.ferramentas().lerSpecSeMudou(ctx, prSpec, "specs", shaRebased, ass)
	if err != nil || mudou {
		t.Fatalf("raiz sem mudança: mudou=%v err=%v", mudou, err)
	}
	if opsRaiz := contarOperacoesGH(f.chamadas("gh")); opsRaiz["tree"] != 1 || opsRaiz["blob"] != 0 {
		t.Fatalf("raiz sem mudança esperava 1 tree e 0 blob, veio %v", opsRaiz)
	}
}

type storeErroGravacao struct {
	api.Central
	falhar         atomic.Bool
	falharSHA      string
	falharMarcar   atomic.Bool
	falharLerCache atomic.Bool
	mu             sync.Mutex
	gravacoes      int
	marcacoes      int
}

func (s *storeErroGravacao) LerCache(ctx context.Context, fonte string) (map[string]central.Cache, error) {
	if s.falharLerCache.Load() {
		return nil, errors.New("erro simulado em LerCache")
	}
	return s.Central.LerCache(ctx, fonte)
}

func (s *storeErroGravacao) GravarVersaoSpec(ctx context.Context, u refs.US, caminho, mrURL, sha string, atual bool, arquivos []central.ArquivoSpec) error {
	s.mu.Lock()
	s.gravacoes++
	alvo := s.falharSHA
	s.mu.Unlock()
	if s.falhar.Load() && (alvo == "" || alvo == sha) {
		return errors.New("erro simulado de banco")
	}
	return s.Central.GravarVersaoSpec(ctx, u, caminho, mrURL, sha, atual, arquivos)
}

func (s *storeErroGravacao) MarcarLeituraSpec(ctx context.Context, u refs.US, sha string) error {
	s.mu.Lock()
	s.marcacoes++
	s.mu.Unlock()
	if s.falharMarcar.Load() {
		return errors.New("erro simulado de marcação")
	}
	return s.Central.MarcarLeituraSpec(ctx, u, sha)
}

// R1.3 + R1.4: Erro de banco em GravarVersaoSpec não promove SHA no cache local e não grava erro
// falso de forja em spec_leitura.
func TestR13ErroDeBancoNaoPromoveCacheNemMarcaForja(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	wrap := &storeErroGravacao{Central: c.e.St}
	c.e.St = wrap
	svc := &LeituraSpecs{E: c.e}

	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("v1")
	arvoreGHComIDs(c.falsos, shaCabeca, "ep1", "p1", "i1", sp, ep, "v1")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}

	// Próximo commit com mesma árvore, mas GravarVersaoSpec falha por erro de banco.
	c.rel.passar(time.Minute)
	cabecaGH(c.falsos, shaRebased)
	arvoreGHComIDs(c.falsos, shaRebased, "ep2", "p1", "i2", sp, ep, "v1")
	wrap.falhar.Store(true)
	if err := svc.Ciclo(ctx); err == nil {
		t.Fatal("esperava erro de banco retornado por Ciclo")
	}
	// Cache local preservou o SHA anterior confirmado (shaCabeca) e spec_leitura segue sem erro de forja.
	reg := chaveRegistroSpec{us: u.Chave(), mrURL: prSpec, caminho: pastaSpec}
	if ent := svc.cache[reg]; ent == nil || ent.sha != shaCabeca {
		t.Fatalf("cache local não devia ter promovido SHA antes de confirmar escrita: %+v", ent)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Leitura.Erro != nil || *sc.Leitura.SHA != shaCabeca {
		t.Fatalf("erro de banco não devia gravar erro de forja em spec_leitura: %+v, %v", sc.Leitura, err)
	}
}

// R1.4: Falha em uma validação V não marca spec_leitura, não bloqueia validação W no mesmo ciclo,
// aplica backoff individual (0 chamadas < 60 s, recupera aos 60 s), deduplica log e limpa ao resolver.
func TestR14FalhaDeValidacaoIsoladaDaAtual(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	shaV := "1111111111111111"
	shaW := "2222222222222222"
	pV, err := c.st.AbrirValidacao(ctx, &co, u, shaV, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaW, ""); err != nil {
		t.Fatal(err)
	}
	// Também abre validação coincidente com a cabeça atual: não deve duplicar consulta.
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaCabeca, ""); err != nil {
		t.Fatal(err)
	}

	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("atual boa")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	c.responder("gh", "HTTP 404 Not Found", true, "api", "repos/BasisTI/orq/git/trees/"+shaV)
	spW, epW := arquivosSpec("validação W")
	arvoreGH(c.falsos, shaW, spW, epW)

	var logs []string
	svc := &LeituraSpecs{E: c.e, Log: func(f string, a ...any) { logs = append(logs, f) }}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}

	// Ref atual está saudável (sem erro em spec_leitura) e W foi gravada; V segue ausente.
	scAtual, err := c.st.LerSpecCache(ctx, u, "")
	if err != nil || scAtual.Versao == nil || scAtual.Versao.SHA != shaCabeca || scAtual.Leitura == nil || scAtual.Leitura.Erro != nil {
		t.Fatalf("ref atual foi contaminada por falha da validação: %+v, %v", scAtual, err)
	}
	if scW, err := c.st.LerSpecCache(ctx, u, shaW); err != nil || scW.Versao == nil || scW.Versao.Arquivos[0].Conteudo != "validação W" {
		t.Fatalf("validação W devia ter sido lida no mesmo ciclo: %+v, %v", scW, err)
	}
	if scV, err := c.st.LerSpecCache(ctx, u, shaV); err != nil || scV.Versao != nil {
		t.Fatalf("validação V devia estar ausente: %+v, %v", scV, err)
	}

	// Antes de 60 s: 0 chamadas para V (backoff individual).
	c.chamadas("gh")
	c.rel.passar(30 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("validação V em backoff (<60 s) gerou chamadas: %v", ch)
	}

	// Aos 60 s: tenta V de novo; ainda falha -> erro igual não duplica log.
	logsAntes := len(logs)
	c.rel.passar(30 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(logs) != logsAntes {
		t.Fatalf("erro repetido na validação V não devia duplicar log: %v", logs)
	}

	// Aos +60 s: V se recupera e é gravada; erro da memória some.
	c.rel.passar(time.Minute)
	spV, epV := arquivosSpec("validação V recuperada")
	arvoreGH(c.falsos, shaV, spV, epV)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if scV, err := c.st.LerSpecCache(ctx, u, shaV); err != nil || scV.Versao == nil || scV.Versao.Arquivos[0].Conteudo != "validação V recuperada" {
		t.Fatalf("validação V não recuperou: %+v, %v", scV, err)
	}
	if len(svc.prazoSHA) != 0 || len(svc.diagVal) != 0 {
		t.Fatalf("prazoSHA/diagVal deviam estar vazios após recuperação: prazo=%+v diag=%+v", svc.prazoSHA, svc.diagVal)
	}

	// Erro de autenticação em validação suspende a ferramenta imediatamente.
	shaAuth := "3333333333333333"
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaAuth, ""); err != nil {
		t.Fatal(err)
	}
	c.responder("gh", "HTTP 401 Unauthorized", true, "api", "repos/BasisTI/orq/git/trees/"+shaAuth)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if sus, err := c.st.Suspensoes(ctx); err != nil || sus["gh"].Codigo != ErrAutenticacao {
		t.Fatalf("401 na validação devia suspender gh: %+v, %v", sus, err)
	}
	_ = pV
}

// Regressão Sério 1: 401 na primeira de duas validações pendentes suspende gh uma vez,
// interrompe imediatamente as demais consultas de gh e mantém outra ferramenta (glab) ativa.
func TestR2RegressaoAuthSuspendeImediatamenteEOutraFerramentaSegue(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	shaV := "aaaaaaaa11111111"
	shaW := "cccccccc33333333"
	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("atual")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	svc := &LeituraSpecs{E: c.e}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaV, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaW, ""); err != nil {
		t.Fatal(err)
	}

	// Segunda US no GitLab (outra ferramenta) deve continuar sendo lida normalmente.
	u2 := refs.US{Projeto: "orq", Ref: 71}
	mrGL := "https://gitlab.basis.com.br/basis/orq/-/merge_requests/71"
	proj := url.QueryEscape("basis/orq")
	if _, err := c.st.AdicionarUS(ctx, &co, 1, central.NovaAdicao{US: []refs.US{u2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.RegistrarSpec(ctx, &co, u2, pastaSpec, mrGL, false); err != nil {
		t.Fatal(err)
	}
	c.responder("glab", js(map[string]any{"state": "opened", "sha": shaAprov, "source_branch": "tg-71", "target_branch": "main", "web_url": mrGL}), false,
		"api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/merge_requests/71")
	c.responder("glab", js([]map[string]any{{"id": "t-p", "path": pastaSpec, "type": "tree", "mode": "040000"}}), false,
		"api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/tree?path="+url.QueryEscape(epicoSpec)+"&ref="+shaAprov+"&per_page=100&page=1")
	c.responder("glab", js([]map[string]any{{"id": "b-s", "path": pastaSpec + "/spec.md", "type": "blob", "mode": "100644"}}), false,
		"api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/tree?path="+url.QueryEscape(pastaSpec)+"&ref="+shaAprov+"&per_page=100&page=1")
	c.responder("glab", "spec gl ok", false, "api", "--hostname", "gitlab.basis.com.br", "projects/"+proj+"/repository/blobs/b-s/raw")

	c.responder("gh", "HTTP 401 Unauthorized", true, "api", "repos/BasisTI/orq/git/trees/"+shaV)
	c.chamadas("gh")
	c.chamadas("glab")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	chGH := c.chamadas("gh")
	for _, ch := range chGH {
		if strings.Contains(strings.Join(ch, " "), shaW) {
			t.Fatalf("consultou validação W depois de 401 em V: %v", chGH)
		}
	}
	if len(chGH) != 1 {
		t.Fatalf("esperava exatamente 1 chamada gh (a de V que deu 401), veio %v", chGH)
	}
	if sus, err := c.st.Suspensoes(ctx); err != nil || sus["gh"].Codigo != ErrAutenticacao {
		t.Fatalf("gh devia estar suspenso: %+v, %v", sus, err)
	}
	if sc2, err := c.st.LerSpecCache(ctx, u2, ""); err != nil || sc2.Versao == nil || sc2.Versao.Arquivos[0].Conteudo != "spec gl ok" {
		t.Fatalf("glab devia continuar funcionando após suspensão de gh: %+v, %v", sc2, err)
	}
}

// Regressão Sério 2: MR descoberta como mesclada localmente (enquanto Store ainda indica
// Mesclada=false) respeita 300 s antes de consultar a branch alvo novamente, mantendo validações independentes.
func TestR2RegressaoMescladaDescobertaLocalmenteRespeita300s(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}
	// Store ainda com Mesclada=false, mas a forja já responde merged=true.
	c.responder("gh", js(map[string]any{"state": "closed", "merged": true, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaAprov}}), false, "api", "repos/BasisTI/orq/branches/main")
	sp, ep := arquivosSpec("mesclada local")
	arvoreGHComIDs(c.falsos, shaAprov, "ep1", "p1", "i1", sp, ep, "m1")

	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops := contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 1 || ops["branch"] != 1 {
		t.Fatalf("t=0 esperava mr=1 branch=1, veio %v", ops)
	}

	// Em t+15 s e t+299 s: 0 chamadas a branches/main.
	for _, dt := range []time.Duration{15 * time.Second, 284 * time.Second} {
		c.rel.passar(dt)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if ch := c.chamadas("gh"); len(ch) != 0 {
			t.Fatalf("antes de 300 s esperava 0 chamadas ao alvo, veio %v", ch)
		}
	}

	// Validação aberta ainda é lida independentemente antes de 300 s (sem consultar branches/main).
	shaVal := "9999999999999999"
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaVal, ""); err != nil {
		t.Fatal(err)
	}
	spVal, epVal := arquivosSpec("val independente")
	arvoreGH(c.falsos, shaVal, spVal, epVal)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["branch"] != 0 || ops["blob"] == 0 {
		t.Fatalf("validação devia ser lida sem consultar branch alvo: %v", ops)
	}

	// Aos 300 s: volta a consultar branches/main (sem chamar api/pulls).
	c.rel.passar(time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	ops = contarOperacoesGH(c.chamadas("gh"))
	if ops["mr"] != 0 || ops["branch"] != 1 {
		t.Fatalf("aos 300 s esperava mr=0 branch=1, veio %v", ops)
	}
}

// Regressão Sério 3: fechamento memorizado localmente é invalidado tanto quando a spec sai e volta
// à fila quanto quando outro processo grava reabertura em FonteMR entre dois ciclos.
func TestR2RegressaoFechamentoInvalidadoPorReaberturaExterna(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}

	// Subcaso A: fechamento local -> Store retira da fila -> reabertura externa volta à fila.
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")
	// Outro processo grava fechada na Central; fila fica vazia.
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "fechada"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("fora da fila esperava 0 chamadas, veio %v", ch)
	}
	// Outro processo grava reabertura na Central; spec volta à fila.
	c.rel.passar(10 * time.Second)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("reaberta via fila")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.Arquivos[0].Conteudo != "reaberta via fila" {
		t.Fatalf("retorno à fila após reabertura devia retomar leitura: %+v, %v", sc, err)
	}

	// Subcaso B: fechamento local e reabertura externa entre dois ciclos (sem sair da fila).
	c.rel.passar(time.Minute)
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")
	// Sem evidência posterior, mantém silêncio mesmo após 1 hora.
	c.rel.passar(time.Hour)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("sem evidência posterior esperava silêncio, veio %v", ch)
	}
	// Outro processo atualiza FonteMR para aberta com timestamp posterior.
	c.rel.passar(5 * time.Second)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	cabecaGH(c.falsos, shaRebased)
	sp2, ep2 := arquivosSpec("reaberta entre ciclos")
	arvoreGH(c.falsos, shaRebased, sp2, ep2)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != shaRebased || sc.Versao.Arquivos[0].Conteudo != "reaberta entre ciclos" {
		t.Fatalf("reabertura entre ciclos devia invalidar fechamento local: %+v, %v", sc, err)
	}
}

// Regressão Sério 4: quando a cabeça B coincide com uma validação aberta e falha (HTTP 502 ou erro
// de banco), B é tentado uma única vez no ciclo, compartilha backoff de 60 s e não bloqueia C.
func TestR2RegressaoSHACoincidenteFalhaSemDuplicar(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	shaA := shaCabeca
	shaB := "eeeeeeee55555555"
	shaC := "ffffffff66666666"
	svc := &LeituraSpecs{E: c.e}

	// Lê versão inicial A.
	cabecaGH(c.falsos, shaA)
	spA, epA := arquivosSpec("versao A")
	arvoreGH(c.falsos, shaA, spA, epA)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}

	// Abre validação coincidente em B e outra validação distinta em C.
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaB, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaC, ""); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(time.Minute)
	cabecaGH(c.falsos, shaB)
	c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/trees/"+shaB)
	spC, epC := arquivosSpec("validacao C")
	arvoreGH(c.falsos, shaC, spC, epC)

	c.chamadas("gh")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	chamadasB := 0
	for _, ch := range c.chamadas("gh") {
		if strings.Contains(strings.Join(ch, " "), shaB) {
			chamadasB++
		}
	}
	if chamadasB != 1 {
		t.Fatalf("esperava exatamente 1 tentativa de árvore para B, veio %d", chamadasB)
	}
	// A preservado em spec_leitura com erro da atual; C lida normalmente no mesmo ciclo.
	if scA, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scA.Versao == nil || scA.Versao.SHA != shaA || scA.Leitura.Erro == nil {
		t.Fatalf("A devia estar preservado com erro na atual: %+v, %v", scA, err)
	}
	if scC, err := c.st.LerSpecCache(ctx, u, shaC); err != nil || scC.Versao == nil || scC.Versao.Arquivos[0].Conteudo != "validacao C" {
		t.Fatalf("validação C devia ter sido lida no mesmo ciclo: %+v, %v", scC, err)
	}

	// Em t+15 s (< 60 s): backoff compartilhado -> 0 chamadas para B.
	c.rel.passar(15 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("em t+15 s esperava 0 chamadas para B em backoff, veio %v", ch)
	}

	// Em t+60 s: tenta B novamente e recupera.
	c.rel.passar(45 * time.Second)
	spB, epB := arquivosSpec("versao B recuperada")
	arvoreGH(c.falsos, shaB, spB, epB)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if scB, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scB.Versao == nil || scB.Versao.SHA != shaB || scB.Leitura.Erro != nil {
		t.Fatalf("B devia ter recuperado aos 60 s: %+v, %v", scB, err)
	}
}

// Regressão R3.1 (Sério 1 R2): erro de gravação ou marcação aplica espera de 60 s (0/15/60 s),
// tanto na ref atual (com validação coincidente) quanto em validação independente, sem gravar erro
// de forja nem promover cache, e sem bloquear outra validação distinta.
func TestR31ErroGravacaoEMarcacaoEspera60s(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	wrap := &storeErroGravacao{Central: c.e.St}
	c.e.St = wrap
	svc := &LeituraSpecs{E: c.e}

	shaA := shaCabeca
	shaB := "eeeeeeee55555555"
	shaC := "ffffffff66666666"
	cabecaGH(c.falsos, shaA)
	spA, epA := arquivosSpec("versao A")
	arvoreGH(c.falsos, shaA, spA, epA)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}

	// Abre validação coincidente em B e distinta em C; GravarVersaoSpec falha só para B.
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaB, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaC, ""); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(time.Minute)
	cabecaGH(c.falsos, shaB)
	spB, epB := arquivosSpec("versao B")
	arvoreGH(c.falsos, shaB, spB, epB)
	spC, epC := arquivosSpec("versao C")
	arvoreGH(c.falsos, shaC, spC, epC)
	wrap.falharSHA = shaB
	wrap.falhar.Store(true)
	c.chamadas("gh")

	if err := svc.Ciclo(ctx); err == nil {
		t.Fatal("esperava erro de gravação retornado por Ciclo")
	}
	// B foi lido 1 vez, C foi gravada normalmente, e spec_leitura segue sem erro de forja.
	if scA, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scA.Versao == nil || scA.Versao.SHA != shaA || scA.Leitura.Erro != nil {
		t.Fatalf("ref atual não devia ter erro de forja nem promover B: %+v, %v", scA, err)
	}
	if scC, err := c.st.LerSpecCache(ctx, u, shaC); err != nil || scC.Versao == nil || scC.Versao.Arquivos[0].Conteudo != "versao C" {
		t.Fatalf("validação C distinta devia ter sido gravada: %+v, %v", scC, err)
	}

	// Aos 15 s (< 60 s): 0 chamadas à forja para B (nem atual nem validação coincidente).
	c.chamadas("gh")
	c.rel.passar(15 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 15 s esperava nil (em espera), veio %v", err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("aos 15 s após erro de gravação esperava 0 chamadas, veio %v", ch)
	}

	// Aos 60 s: retoma B e grava com sucesso quando o banco volta.
	wrap.falhar.Store(false)
	c.rel.passar(45 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 60 s recuperação falhou: %v", err)
	}
	if scB, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scB.Versao == nil || scB.Versao.SHA != shaB {
		t.Fatalf("B devia ter sido gravado aos 60 s: %+v, %v", scB, err)
	}

	// Validação pura V com erro de gravação também respeita 60 s.
	shaV := "7777777777777777"
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaV, ""); err != nil {
		t.Fatal(err)
	}
	spV, epV := arquivosSpec("versao V")
	arvoreGH(c.falsos, shaV, spV, epV)
	wrap.falharSHA = shaV
	wrap.falhar.Store(true)
	if err := svc.Ciclo(ctx); err == nil {
		t.Fatal("esperava erro de gravação da validação V")
	}
	c.chamadas("gh")
	c.rel.passar(15 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 15 s validação V em backoff devia retornar nil: %v", err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("validação V em backoff após erro de gravação gerou chamadas: %v", ch)
	}
	wrap.falhar.Store(false)
	c.rel.passar(45 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 60 s validação V devia recuperar: %v", err)
	}
	if scV, err := c.st.LerSpecCache(ctx, u, shaV); err != nil || scV.Versao == nil || scV.Versao.Arquivos[0].Conteudo != "versao V" {
		t.Fatalf("validação V não recuperou: %+v, %v", scV, err)
	}

	// Erro de marcação (MarcarLeituraSpec ao promover versão já guardada shaC) também respeita 60 s.
	c.rel.passar(time.Minute)
	cabecaGH(c.falsos, shaC)
	wrap.falharMarcar.Store(true)
	if err := svc.Ciclo(ctx); err == nil {
		t.Fatal("esperava erro de MarcarLeituraSpec")
	}
	c.chamadas("gh")
	c.rel.passar(15 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 15 s após erro de marcação esperava nil: %v", err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("aos 15 s após erro de marcação esperava 0 chamadas, veio %v", ch)
	}
	wrap.falharMarcar.Store(false)
	c.rel.passar(45 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatalf("aos 60 s marcação devia recuperar: %v", err)
	}
	if scC, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scC.Versao == nil || scC.Versao.SHA != shaC {
		t.Fatalf("shaC devia ter sido promovido aos 60 s: %+v, %v", scC, err)
	}
}

// Regressão R3.2 (Menor 1 R2): 401 na validação emite o log deduplicado associado à US e ao SHA
// antes de suspender e abandonar o laço de validações, sem marcar spec_leitura.
func TestR32Log401NaValidacaoAntesDaSuspensao(t *testing.T) {
	ctx := context.Background()
	c, co, u := cenarioLeitura(t)
	shaV := "aaaaaaaa11111111"
	shaW := "cccccccc33333333"
	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("atual ok")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	var logs []string
	svc := &LeituraSpecs{E: c.e, Log: func(f string, a ...any) { logs = append(logs, f) }}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaV, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.st.AbrirValidacao(ctx, &co, u, shaW, ""); err != nil {
		t.Fatal(err)
	}
	c.responder("gh", "HTTP 401 Unauthorized", true, "api", "repos/BasisTI/orq/git/trees/"+shaV)
	logs = nil
	c.chamadas("gh")
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "leitura validação") {
		t.Fatalf("esperava 1 log de validação no 401, veio %v", logs)
	}
	if ch := c.chamadas("gh"); len(ch) != 1 {
		t.Fatalf("esperava exatamente 1 chamada (sem consultar W), veio %v", ch)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Leitura == nil || sc.Leitura.Erro != nil {
		t.Fatalf("ref atual não devia ter sido marcada por 401 na validação: %+v, %v", sc.Leitura, err)
	}
}

// Regressão R3.3 (Menor 2 R2): reabertura externa gravada no mesmo segundo (subsegundo) invalida
// o fechamento local, enquanto evidência antiga inalterada no mesmo segundo preserva o silêncio.
func TestR33ReaberturaNoMesmoSegundoEPreservacaoSilencio(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}

	// Fixa relógio em 21:00:00.200 (subsegundo).
	c.rel.t = time.Date(2026, 12, 17, 21, 0, 0, 200_000_000, time.UTC)
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")

	// Às 21:00:00.800 (mesmo segundo!), outro processo grava reabertura em FonteMR (ValorEm=21:00:00Z).
	c.rel.passar(600 * time.Millisecond)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("reaberta mesmo segundo")
	arvoreGH(c.falsos, shaCabeca, sp, ep)

	c.rel.passar(15 * time.Second)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.Arquivos[0].Conteudo != "reaberta mesmo segundo" {
		t.Fatalf("reabertura no mesmo segundo devia invalidar fechamento local: %+v, %v", sc, err)
	}

	// Controle: se FonteMR já tinha "aberta" no mesmo segundo ANTES do fechamento local e não mudou,
	// o silêncio é preservado por 1 hora.
	c.rel.t = time.Date(2026, 12, 17, 22, 0, 0, 100_000_000, time.UTC)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(100 * time.Millisecond) // 22:00:00.200
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")
	for _, dt := range []time.Duration{15 * time.Second, time.Hour} {
		c.rel.passar(dt)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if ch := c.chamadas("gh"); len(ch) != 0 {
			t.Fatalf("evidência pré-fechamento inalterada no mesmo segundo não devia invalidar silêncio: %v", ch)
		}
	}
}

// Regressão R4.1 (Sério 1 R3): prazo compartilhado por (registro, SHA) sobrevive à transição
// validação -> ref atual (com TTL parcialmente consumido em 45 s) e ao caminho inverso para falhas
// de árvore, blob e banco em 0/15/59/60 s, com recuperação aos 60 s e A preservado.
func TestR4TransicaoValidacaoViraAtualEInverso(t *testing.T) {
	ctx := context.Background()
	modos := []string{"arvore", "blob", "banco"}
	for _, modo := range modos {
		t.Run("validacaoViraAtual_"+modo, func(t *testing.T) {
			c, co, u := cenarioLeitura(t)
			wrap := &storeErroGravacao{Central: c.e.St}
			c.e.St = wrap
			svc := &LeituraSpecs{E: c.e}

			shaA := shaCabeca
			shaB := "eeeeeeee55555555"
			shaC := "ffffffff66666666"

			// t = -45 s: lê A (aquece detalhe MR de A com 45 s já consumidos quando chegar t = 0).
			cabecaGH(c.falsos, shaA)
			spA, epA := arquivosSpec("versao A")
			arvoreGH(c.falsos, shaA, spA, epA)
			if err := svc.Ciclo(ctx); err != nil {
				t.Fatal(err)
			}
			c.rel.passar(45 * time.Second)

			// t = 0 s: abre validação em B (e distinta C); MR local ainda aponta A (45 s < 60 s).
			if _, err := c.st.AbrirValidacao(ctx, &co, u, shaB, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := c.st.AbrirValidacao(ctx, &co, u, shaC, ""); err != nil {
				t.Fatal(err)
			}
			spB, epB := arquivosSpec("versao B")
			arvoreGH(c.falsos, shaB, spB, epB)
			spC, epC := arquivosSpec("versao C")
			arvoreGH(c.falsos, shaC, spC, epC)

			switch modo {
			case "arvore":
				c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/trees/"+shaB)
			case "blob":
				c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/blobs/b-"+shaB[:4]+"-spec.md")
			case "banco":
				wrap.falharSHA = shaB
				wrap.falhar.Store(true)
			}

			c.chamadas("gh")
			err0 := svc.Ciclo(ctx)
			if modo == "banco" && err0 == nil {
				t.Fatal("t=0 esperava erro de banco")
			}
			if modo != "banco" && err0 != nil {
				t.Fatalf("t=0 esperava nil, veio %v", err0)
			}
			// C distinta foi lida normalmente; A segue publicada sem erro na ref atual.
			if scC, err := c.st.LerSpecCache(ctx, u, shaC); err != nil || scC.Versao == nil || scC.Versao.Arquivos[0].Conteudo != "versao C" {
				t.Fatalf("C devia ter sido lida em t=0: %+v, %v", scC, err)
			}
			if scA, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scA.Versao == nil || scA.Versao.SHA != shaA || scA.Leitura.Erro != nil {
				t.Fatalf("A devia permanecer publicada sem erro na ref: %+v, %v", scA, err)
			}

			// t = 15 s: TTL da MR vence (45+15=60 s) e MR passa a apontar B!
			// Deve renovar a MR (mr=1), mas NÃO tentar árvore/blob/escrita de B nem estender prazo.
			c.rel.passar(15 * time.Second)
			cabecaGH(c.falsos, shaB)
			c.chamadas("gh")
			if err := svc.Ciclo(ctx); err != nil {
				t.Fatalf("t=15s esperava nil (B pulado por prazo), veio %v", err)
			}
			ops15 := contarOperacoesGH(c.chamadas("gh"))
			if ops15["mr"] != 1 || ops15["tree"] != 0 || ops15["blob"] != 0 {
				t.Fatalf("t=15s esperava só mr=1 e 0 tree/blob para B em prazo, veio %v", ops15)
			}

			// t = 59 s: ainda em prazo -> 0 chamadas.
			c.rel.passar(44 * time.Second)
			if err := svc.Ciclo(ctx); err != nil {
				t.Fatalf("t=59s esperava nil, veio %v", err)
			}
			if ch := c.chamadas("gh"); len(ch) != 0 {
				t.Fatalf("t=59s esperava 0 chamadas, veio %v", ch)
			}

			// t = 60 s: recupera B (sem ter estendido prazo em t=15s)!
			arvoreGH(c.falsos, shaB, spB, epB)
			wrap.falhar.Store(false)
			c.rel.passar(time.Second)
			if err := svc.Ciclo(ctx); err != nil {
				t.Fatalf("t=60s recuperação falhou: %v", err)
			}
			if scB, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scB.Versao == nil || scB.Versao.SHA != shaB || scB.Leitura.Erro != nil {
				t.Fatalf("t=60s B devia ter sido publicado: %+v, %v", scB, err)
			}
		})
	}

	// Caminho inverso (atualViraValidacao): falha em B na ref atual bloqueia B como validação até 60 s.
	t.Run("atualViraValidacao", func(t *testing.T) {
		c, co, u := cenarioLeitura(t)
		svc := &LeituraSpecs{E: c.e}
		shaA := shaCabeca
		shaB := "eeeeeeee55555555"

		cabecaGH(c.falsos, shaA)
		spA, epA := arquivosSpec("versao A")
		arvoreGH(c.falsos, shaA, spA, epA)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}

		// Ref atual muda para B e falha na árvore em t=0s.
		c.rel.passar(time.Minute)
		cabecaGH(c.falsos, shaB)
		c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/trees/"+shaB)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}

		// Validação aberta em B aos 15 s (mesmo com cabeça voltando ou parada): 0 chamadas para B.
		if _, err := c.st.AbrirValidacao(ctx, &co, u, shaB, ""); err != nil {
			t.Fatal(err)
		}
		c.chamadas("gh")
		c.rel.passar(15 * time.Second)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if ch := c.chamadas("gh"); len(ch) != 0 {
			t.Fatalf("t=15s validação de B devia respeitar prazo criado pela ref atual: %v", ch)
		}
		// Aos 59 s: 0 chamadas.
		c.rel.passar(44 * time.Second)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if ch := c.chamadas("gh"); len(ch) != 0 {
			t.Fatalf("t=59s esperava 0 chamadas: %v", ch)
		}
		// Aos 60 s: recupera B.
		spB, epB := arquivosSpec("versao B ok")
		arvoreGH(c.falsos, shaB, spB, epB)
		c.rel.passar(time.Second)
		if err := svc.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
		if scB, err := c.st.LerSpecCache(ctx, u, ""); err != nil || scB.Versao == nil || scB.Versao.SHA != shaB {
			t.Fatalf("t=60s B devia ter recuperado: %+v, %v", scB, err)
		}
	})
}

// Regressão R4.2 (Menor 1 R3): falha de atualização externa em FonteMR (atualiza ConsultadoEm e
// Erro preservando Valor e ValorEm antigos no mesmo segundo) não invalida o fechamento local.
func TestR4FechamentoConsultaFalhouNaoInvalida(t *testing.T) {
	ctx := context.Background()
	c, _, _ := cenarioLeitura(t)
	svc := &LeituraSpecs{E: c.e}

	// FonteMR tem "aberta" no mesmo segundo ANTES do fechamento local.
	c.rel.t = time.Date(2027, 1, 15, 8, 0, 0, 100_000_000, time.UTC)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(100 * time.Millisecond) // 08:00:00.200
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")

	// Consulta remota falha aos 15 s: atualiza ConsultadoEm e Erro, mantendo Valor/ValorEm antigos.
	c.rel.passar(15 * time.Second)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{}, &central.Erro{Codigo: "falha_comando", Mensagem: "HTTP 502"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("falha de atualização externa em FonteMR não devia invalidar fechamento local: %v", ch)
	}
}

// Regressão R5.1 + R5.2 (Sério 1 R4): descoberta bem-sucedida da branch alvo em mescladaFria e
// mescladaQuente vale 300 s mesmo quando o conteúdo de B falha (árvore, blob ou banco); aos 60 s
// retoma B sem consultar a branch (sem duplicar para validação coincidente) e aos 300 s consulta a
// branch novamente.
func TestR51R52MescladaFriaEQuenteCadencia300sERetomada60s(t *testing.T) {
	ctx := context.Background()
	for _, estado := range []string{"fria", "quente"} {
		for _, modo := range []string{"arvore", "blob", "banco"} {
			t.Run(estado+"_"+modo, func(t *testing.T) {
				c, co, u := cenarioLeitura(t)
				wrap := &storeErroGravacao{Central: c.e.St}
				c.e.St = wrap
				svc := &LeituraSpecs{E: c.e}

				shaA := shaCabeca
				shaB := "eeeeeeee55555555"
				shaC := "ffffffff66666666"
				if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "mesclada"}, nil); err != nil {
					t.Fatal(err)
				}
				c.responder("gh", js(map[string]any{"state": "closed", "merged": true, "head": map[string]any{"sha": shaA, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
				spA, epA := arquivosSpec("versao A")
				arvoreGH(c.falsos, shaA, spA, epA)

				if estado == "quente" {
					c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaA}}), false, "api", "repos/BasisTI/orq/branches/main")
					if err := svc.Ciclo(ctx); err != nil {
						t.Fatal(err)
					}
					c.rel.passar(5 * time.Minute)
				} else {
					// Fria: A já publicada no banco, mas daemon recém-iniciado (sem alvoDescoberto).
					if err := c.st.GravarVersaoSpec(ctx, u, pastaSpec, prSpec, shaA, true, []central.ArquivoSpec{{Caminho: pastaSpec + "/spec.md", Papel: central.PapelPasta, Conteudo: "versao A", Tamanho: 8}}); err != nil {
						t.Fatal(err)
					}
				}

				// Abre validação coincidente em B para provar que não duplica downloads.
				if _, err := c.st.AbrirValidacao(ctx, &co, u, shaB, ""); err != nil {
					t.Fatal(err)
				}
				c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaB}}), false, "api", "repos/BasisTI/orq/branches/main")
				spB, epB := arquivosSpec("versao B")
				arvoreGH(c.falsos, shaB, spB, epB)
				switch modo {
				case "arvore":
					c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/trees/"+shaB)
				case "blob":
					c.responder("gh", "HTTP 502 Bad Gateway", true, "api", "repos/BasisTI/orq/git/blobs/b-"+shaB[:4]+"-spec.md")
				case "banco":
					wrap.falharSHA = shaB
					wrap.falhar.Store(true)
				}

				c.chamadas("gh")
				err0 := svc.Ciclo(ctx)
				if modo == "banco" && err0 == nil {
					t.Fatal("t=0 esperava erro de banco")
				}
				if modo != "banco" && err0 != nil {
					t.Fatalf("t=0 esperava nil, veio %v", err0)
				}
				ops0 := contarOperacoesGH(c.chamadas("gh"))
				if ops0["branch"] != 1 {
					t.Fatalf("t=0 esperava 1 consulta à branch, veio %v", ops0)
				}

				// t = 15 s e t = 59 s: 0 chamadas (nem branch nem conteúdo).
				for _, dt := range []time.Duration{15 * time.Second, 44 * time.Second} {
					c.rel.passar(dt)
					if err := svc.Ciclo(ctx); err != nil {
						t.Fatalf("em espera esperava nil, veio %v", err)
					}
					if ch := c.chamadas("gh"); len(ch) != 0 {
						t.Fatalf("antes de 60 s esperava 0 chamadas, veio %v", ch)
					}
				}

				// t = 60 s: retoma conteúdo de B sem consultar a branch e publica B.
				arvoreGH(c.falsos, shaB, spB, epB)
				wrap.falhar.Store(false)
				c.rel.passar(time.Second)
				if err := svc.Ciclo(ctx); err != nil {
					t.Fatalf("t=60s recuperação falhou: %v", err)
				}
				ops60 := contarOperacoesGH(c.chamadas("gh"))
				if ops60["branch"] != 0 || ops60["blob"] == 0 {
					t.Fatalf("t=60s esperava branch=0 e leitura de blobs de B, veio %v", ops60)
				}
				if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != shaB {
					t.Fatalf("t=60s B devia estar publicado: %+v, %v", sc, err)
				}

				// t = 299 s (desde t=0): 0 chamadas.
				c.rel.passar(239 * time.Second)
				if err := svc.Ciclo(ctx); err != nil {
					t.Fatal(err)
				}
				if ch := c.chamadas("gh"); len(ch) != 0 {
					t.Fatalf("t=299s esperava 0 chamadas, veio %v", ch)
				}

				// t = 300 s (desde t=0): nova consulta à branch detecta avanço para C.
				c.responder("gh", js(map[string]any{"commit": map[string]any{"sha": shaC}}), false, "api", "repos/BasisTI/orq/branches/main")
				spC, epC := arquivosSpec("versao C")
				arvoreGH(c.falsos, shaC, spC, epC)
				c.rel.passar(time.Second)
				if err := svc.Ciclo(ctx); err != nil {
					t.Fatal(err)
				}
				ops300 := contarOperacoesGH(c.chamadas("gh"))
				if ops300["branch"] != 1 || ops300["blob"] == 0 {
					t.Fatalf("t=300s esperava branch=1 e leitura de C, veio %v", ops300)
				}
				if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.SHA != shaC {
					t.Fatalf("t=300s C devia estar publicado: %+v, %v", sc, err)
				}
			})
		}
	}
}

// Regressão R5.3 (Menor 1 R4): quando LerCache falha ao capturar o baseline no fechamento local,
// a recuperação posterior devolvendo o mesmo valor bom do mesmo segundo não reabre a MR; evidência
// posterior ou reentrada na fila seguem retomando a leitura.
func TestR53BaselineIndisponivelNoFechamento(t *testing.T) {
	ctx := context.Background()
	c, _, u := cenarioLeitura(t)
	wrap := &storeErroGravacao{Central: c.e.St}
	c.e.St = wrap
	svc := &LeituraSpecs{E: c.e}

	// FonteMR tem "aberta" no mesmo segundo antes do fechamento local.
	c.rel.t = time.Date(2027, 1, 15, 8, 0, 0, 100_000_000, time.UTC)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	c.rel.passar(100 * time.Millisecond) // 08:00:00.200
	c.responder("gh", js(map[string]any{"state": "closed", "merged": false, "head": map[string]any{"sha": shaCabeca, "ref": "tg-59"}, "base": map[string]any{"ref": "main"}}), false, "api", apiPR)
	// Falha transitória de LerCache no momento do fechamento local.
	wrap.falharLerCache.Store(true)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	c.chamadas("gh")

	// Aos 15 s: LerCache volta devolvendo o mesmo valor bom anterior com metadados de erro -> 0 chamadas.
	wrap.falharLerCache.Store(false)
	c.rel.passar(15 * time.Second)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{}, &central.Erro{Codigo: "falha_comando", Mensagem: "HTTP 502"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if ch := c.chamadas("gh"); len(ch) != 0 {
		t.Fatalf("baseline indisponível recuperado no mesmo segundo não devia reabrir: %v", ch)
	}

	// Controle positivo: reabertura posterior genuína (08:00:30Z) invalida e retoma leitura.
	c.rel.passar(15 * time.Second)
	if err := c.st.GravarMR(ctx, prSpec, central.ValorMR{Estado: "aberta"}, nil); err != nil {
		t.Fatal(err)
	}
	cabecaGH(c.falsos, shaCabeca)
	sp, ep := arquivosSpec("reaberta pos baseline")
	arvoreGH(c.falsos, shaCabeca, sp, ep)
	if err := svc.Ciclo(ctx); err != nil {
		t.Fatal(err)
	}
	if sc, err := c.st.LerSpecCache(ctx, u, ""); err != nil || sc.Versao == nil || sc.Versao.Arquivos[0].Conteudo != "reaberta pos baseline" {
		t.Fatalf("reabertura posterior devia retomar leitura: %+v, %v", sc, err)
	}
}
