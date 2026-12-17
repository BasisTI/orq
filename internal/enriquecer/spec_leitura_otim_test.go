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
	falhar atomic.Bool
}

func (s *storeErroGravacao) GravarVersaoSpec(ctx context.Context, u refs.US, caminho, mrURL, sha string, atual bool, arquivos []central.ArquivoSpec) error {
	if s.falhar.Load() {
		return errors.New("erro simulado de banco")
	}
	return s.Central.GravarVersaoSpec(ctx, u, caminho, mrURL, sha, atual, arquivos)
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
	if len(svc.falhasVal) != 0 {
		t.Fatalf("falhasVal devia estar vazio após recuperação: %+v", svc.falhasVal)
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
