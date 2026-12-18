package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/refs"
)

// forjasFalsas cria scripts gh, glab e taiga falsos que respondem conforme arquivos em resp/<bin>/
// e registram cada chamada em log/<bin>.
type forjasFalsas struct {
	t   *testing.T
	dir string
}

func novasForjasFalsas(t *testing.T, env map[string]string) *forjasFalsas {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"d='" + dir + "'\n" +
		"n=$(basename \"$0\")\n" +
		"printf '%s ' \"$@\" >> \"$d/log/$n\"; echo >> \"$d/log/$n\"\n" +
		"k=$(printf '%s_' \"$@\" | LC_ALL=C tr -c 'A-Za-z0-9_.-' '_')\n" +
		"if [ -f \"$d/resp/$n/$k.hook\" ]; then sh \"$d/resp/$n/$k.hook\"; fi\n" +
		"if [ -f \"$d/resp/$n/$k.err\" ]; then cat \"$d/resp/$n/$k.err\" >&2; exit 1; fi\n" +
		"if [ -f \"$d/resp/$n/$k.out\" ]; then cat \"$d/resp/$n/$k.out\"; exit 0; fi\n" +
		"exit 0\n"
	for _, n := range []string{"gh", "glab", "taiga"} {
		for _, sub := range []string{"bin", "log", "resp/" + n} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		p := filepath.Join(dir, "bin", n)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		env[enriquecer.VariavelBin[n]] = p
	}
	return &forjasFalsas{t: t, dir: dir}
}

func chaveForja(args ...string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(a + "_")
	}
	s := b.String()
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' {
			out.WriteByte(c)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}

func (f *forjasFalsas) responder(bin, body string, erro bool, args ...string) {
	f.t.Helper()
	base := filepath.Join(f.dir, "resp", bin, chaveForja(args...))
	_ = os.Remove(base + ".out")
	_ = os.Remove(base + ".err")
	ext := ".out"
	if erro {
		ext = ".err"
	}
	if err := os.WriteFile(base+ext, []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *forjasFalsas) chamadas(bin string) []string {
	f.t.Helper()
	p := filepath.Join(f.dir, "log", bin)
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	_ = os.Remove(p)
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func getPublico(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", url, resp.StatusCode, string(b))
	}
	return string(b)
}

// R1.1: merge seguido de `orq onda encerrar` imediato (com cache fresco "pronta") grava
// mr.estado antes de onda.encerrar e faz a página pública da spec passar de "aprovada" para "entregue".
// Também valida que spec atual ou substituída mesclada isoladamente mantém "aprovada".
func TestOndaEncerrarAtualizaMRsEAtualizaSpecPublica(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	env["ORQ_WEB_PUBLICO_URL"] = env["ORQ_SERVIDOR_URL"]

	const (
		prSpecAnt = "https://github.com/BasisTI/orq/pull/60"
		prSpec    = "https://github.com/BasisTI/orq/pull/61"
		prCod     = "https://github.com/BasisTI/orq/pull/49"
	)

	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "teste", "--us", "61")
	ok(t, env, "spec", "registrar", "61", "--caminho", "docs/specs/x/tg-61-a", "--mr", prSpecAnt)
	ok(t, env, "spec", "registrar", "61", "--caminho", "docs/specs/x/tg-61-b", "--mr", prSpec, "--substituir")
	ok(t, env, "mr", "add", "61", prCod)

	var linkSaida LinkGeradoSaida
	if err := json.Unmarshal([]byte(ok(t, env, "spec", "link", "gerar", "61", "--para", "cliente")), &linkSaida); err != nil {
		t.Fatal(err)
	}

	// Grava conteúdo da spec no cache para a página pública ter conteúdo disponível.
	st, err := central.Open(context.Background(), env["ORQ_DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.GravarVersaoSpec(context.Background(), refs.US{Projeto: "orq", Ref: 61}, "docs/specs/x/tg-61-b", prSpec, "sha1234", true,
		[]central.ArquivoSpec{{Caminho: "docs/specs/x/tg-61-b/spec.md", Papel: central.PapelPasta, Conteudo: "# Spec 61\n", Tamanho: 10}}); err != nil {
		t.Fatal(err)
	}

	// Specs (atual e anterior substituída) mescladas; PR do código "pronta" no cache (fresco).
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/60")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/61")
	ff.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	ok(t, env, "atualizar", "--fonte", "mr")
	ff.chamadas("gh")

	// Antes do merge do código, mesmo com ambas as MRs de spec mescladas, a rota pública mostra "aprovada" (não "entregue").
	htmlAntes := getPublico(t, linkSaida.URL)
	if !strings.Contains(htmlAntes, central.PublicoAprovada) || strings.Contains(htmlAntes, central.PublicoEntregue) {
		t.Fatalf("rota pública antes do merge: esperava %q e não %q\n%s", central.PublicoAprovada, central.PublicoEntregue, htmlAntes)
	}

	// Merge ocorre na forja logo antes do encerramento (cache ainda dentro do TTL de 60s).
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")

	var encSaida struct {
		central.Onda
		MRsAtualizadas *enriquecer.ResultadoFonte `json:"mrs_atualizadas"`
	}
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "encerrar", "1")), &encSaida); err != nil {
		t.Fatal(err)
	}
	// Somente a MR não terminal (#49) foi consultada; #60 e #61 já eram mescladas.
	if encSaida.MRsAtualizadas == nil || encSaida.MRsAtualizadas.Consultadas != 1 || len(encSaida.MRsAtualizadas.Erros) != 0 {
		t.Fatalf("mrs_atualizadas = %+v", encSaida.MRsAtualizadas)
	}
	if got := ff.chamadas("gh"); len(got) != 1 || !strings.Contains(got[0], "pulls/49") {
		t.Fatalf("chamadas gh no encerrar = %v, queria apenas pulls/49", got)
	}

	// Onda retornada traz MR #49 já mesclada.
	var est49 string
	for _, m := range encSaida.US[0].MRs {
		if m.URL == prCod && m.Estado != nil {
			est49 = *m.Estado
		}
	}
	if est49 != "mesclada" {
		t.Fatalf("estado da MR #49 na saída do encerrar = %q, queria mesclada", est49)
	}

	// Diário tem um único mr.estado -> mesclada para #49, ANTES de onda.encerrar.
	var evs []central.Evento
	if err := json.Unmarshal([]byte(ok(t, env, "diario", "--onda", "1")), &evs); err != nil {
		t.Fatal(err)
	}
	mrMescladaIdx, encIdx, contMesclada := -1, -1, 0
	for i, ev := range evs {
		if ev.Tipo == "onda.encerrar" {
			encIdx = i
		}
		if ev.Tipo == "mr.estado" && strings.Contains(string(ev.Detalhe), prCod) {
			var d struct {
				Para string `json:"para"`
			}
			_ = json.Unmarshal(ev.Detalhe, &d)
			if d.Para == "mesclada" {
				contMesclada++
				mrMescladaIdx = i
			}
		}
	}
	if contMesclada != 1 || mrMescladaIdx < 0 || encIdx < 0 || mrMescladaIdx > encIdx {
		t.Fatalf("diário = contMesclada=%d mrIdx=%d encIdx=%d", contMesclada, mrMescladaIdx, encIdx)
	}

	// Rota pública HTTP e Store.SpecPorHash agora mostram "entregue".
	htmlDepois := getPublico(t, linkSaida.URL)
	if !strings.Contains(htmlDepois, central.PublicoEntregue) {
		t.Fatalf("rota pública após encerrar não mostra %q:\n%s", central.PublicoEntregue, htmlDepois)
	}
	codigo := strings.TrimPrefix(linkSaida.URL, env["ORQ_SERVIDOR_URL"]+"/s/")
	sp, err := st.SpecPorHash(context.Background(), central.HashCodigoLink(codigo))
	if err != nil || sp.Estado != central.PublicoEntregue {
		t.Fatalf("SpecPorHash = %+v, %v", sp, err)
	}

	// Encerrar onda já encerrada retorna onda_encerrada sem consultar forja.
	ff.chamadas("gh")
	if r := rodar(t, env, "onda", "encerrar", "1"); r.code != 4 || !strings.Contains(r.err, "onda_encerrada") {
		t.Fatalf("encerrar de novo = %+v", r)
	}
	if got := ff.chamadas("gh"); len(got) != 0 {
		t.Fatalf("chamou forja em onda já encerrada: %v", got)
	}
}

// R1.1 + R1.3: terminalidade no encerramento (sem chamadas à forja) e 401 misto sem bloquear encerramento.
func TestOndaEncerrarTerminalidadeE401Misto(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")

	// Onda 1: todas as MRs já terminais (mesclada e fechada) -> zero chamadas à forja.
	ok(t, env, "onda", "criar", "o1", "--nome", "o1", "--us", "1")
	ok(t, env, "mr", "add", "1", "https://github.com/BasisTI/orq/pull/1")
	ok(t, env, "mr", "add", "1", "https://github.com/BasisTI/orq/pull/2")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/1")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/2")
	ok(t, env, "atualizar", "--fonte", "mr")
	ff.chamadas("gh")
	out1 := ok(t, env, "onda", "encerrar", "1")
	if strings.Contains(out1, "mrs_atualizadas") {
		t.Fatalf("mrs_atualizadas devia ser omitido quando tudo já é terminal: %s", out1)
	}
	if got := ff.chamadas("gh"); len(got) != 0 {
		t.Fatalf("consultou forja para MRs terminais: %v", got)
	}

	// Onda 2: 2 GitHub (401 no 1º suspende o 2º) + 1 GitLab (mesclada) -> encerra com aviso e contagem suspensa.
	ok(t, env, "onda", "criar", "o2", "--nome", "o2", "--us", "2")
	const (
		gh1 = "https://github.com/BasisTI/orq/pull/20"
		gh2 = "https://github.com/BasisTI/orq/pull/21"
		gl1 = "https://gitlab.basis.com.br/basis/app/-/merge_requests/9"
	)
	ok(t, env, "mr", "add", "2", gh1)
	ok(t, env, "mr", "add", "2", gh2)
	ok(t, env, "mr", "add", "2", gl1)
	ff.responder("gh", "HTTP 401: Bad credentials", true, "api", "repos/BasisTI/orq/pulls/20")
	ff.responder("glab", `{"state":"merged","draft":false,"detailed_merge_status":"not_open","merged_at":"2026-12-17T10:00:00Z","web_url":"`+gl1+`"}`, false,
		"api", "--hostname", "gitlab.basis.com.br", "projects/basis%2Fapp/merge_requests/9")

	txt := ok(t, env, "--output", "text", "onda", "encerrar", "2")
	if !strings.Contains(txt, "aviso: MR "+gh1) || !strings.Contains(txt, "1 MR(s) suspensa(s) por autenticação") {
		t.Fatalf("saída texto sem aviso esperado:\n%s", txt)
	}
	var o2 central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "2")), &o2); err != nil {
		t.Fatal(err)
	}
	if o2.EncerradaEm == nil {
		t.Fatal("onda 2 não foi encerrada")
	}
	var estGL string
	for _, m := range o2.US[0].MRs {
		if m.URL == gl1 && m.Estado != nil {
			estGL = *m.Estado
		}
	}
	if estGL != "mesclada" {
		t.Fatalf("GL = %q, queria mesclada", estGL)
	}
}

// R1.3: vínculo tardio adicionado entre VerOnda e EncerrarOnda é reconciliado na saída do encerrar.
func TestOndaEncerrarReconciliaVinculoTardio(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "10")
	const (
		pr1 = "https://github.com/BasisTI/orq/pull/101"
		pr2 = "https://github.com/BasisTI/orq/pull/102"
	)
	ok(t, env, "mr", "add", "10", pr1)
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/101")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/102")

	// Quando o encerrar consulta pr1, um gancho sincronizado adiciona pr2 na mesma US antes de EncerrarOnda.
	entrou := filepath.Join(t.TempDir(), "entrou")
	liberar := filepath.Join(t.TempDir(), "liberar")
	defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
	hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/101")+".hook")
	hookScript := ": > '" + entrou + "'\nwhile [ ! -f '" + liberar + "' ]; do sleep 0.01; done\n"
	if err := os.WriteFile(hookPath, []byte(hookScript), 0o755); err != nil {
		t.Fatal(err)
	}

	done := make(chan resultado, 1)
	go func() {
		done <- rodar(t, env, "onda", "encerrar", "1")
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(entrou); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout esperando hook de pr1")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Adiciona pr2 depois de VerOnda e antes de EncerrarOnda.
	ok(t, env, "mr", "add", "10", pr2)
	if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	var res resultado
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("timeout aguardando onda encerrar")
	}
	if res.code != 0 {
		t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
	}
	var o central.Onda
	if err := json.Unmarshal([]byte(res.out), &o); err != nil {
		t.Fatal(err)
	}
	estados := map[string]string{}
	for _, m := range o.US[0].MRs {
		if m.Estado != nil {
			estados[m.URL] = *m.Estado
		}
	}
	if estados[pr1] != "mesclada" || estados[pr2] != "mesclada" {
		t.Fatalf("vínculo tardio não reconciliado: %+v", estados)
	}
}

// R1.3 (regressão Sério 1): vínculo tardio de URL já consultada em outra US e reinclusão da mesma
// URL durante o encerramento são reconciliados sem consulta redundante à forja e atualizam a
// faixa pública da segunda US para "entregue".
func TestOndaEncerrarReconciliaVinculoTardioMesmaURLEReinclusao(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	env["ORQ_WEB_PUBLICO_URL"] = env["ORQ_SERVIDOR_URL"]

	const (
		pr49     = "https://github.com/BasisTI/orq/pull/49"
		pr50     = "https://github.com/BasisTI/orq/pull/50"
		prSpec62 = "https://github.com/BasisTI/orq/pull/62"
	)

	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62")
	ok(t, env, "mr", "add", "61", pr49)
	ok(t, env, "mr", "add", "61", pr50)
	ok(t, env, "spec", "registrar", "62", "--caminho", "docs/specs/x/tg-62-y", "--mr", prSpec62)

	var link62 LinkGeradoSaida
	if err := json.Unmarshal([]byte(ok(t, env, "spec", "link", "gerar", "62", "--para", "cliente")), &link62); err != nil {
		t.Fatal(err)
	}

	// Spec da 62 já mesclada antes do encerramento.
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/62")
	ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/62")
	ff.chamadas("gh")

	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")

	// Barreira em pr50 (chamado depois de pr49 já ter confirmado merge).
	entrou := filepath.Join(t.TempDir(), "entrou")
	liberar := filepath.Join(t.TempDir(), "liberar")
	defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
	hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
	hookScript := ": > '" + entrou + "'\nwhile [ ! -f '" + liberar + "' ]; do sleep 0.01; done\n"
	if err := os.WriteFile(hookPath, []byte(hookScript), 0o755); err != nil {
		t.Fatal(err)
	}

	done := make(chan resultado, 1)
	go func() {
		done <- rodar(t, env, "onda", "encerrar", "1")
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(entrou); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout esperando hook de pr50")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Durante a consulta de pr50:
	// 1) liga pr49 (já confirmada) à US 62;
	// 2) remove e reinclui pr49 na US 61.
	ok(t, env, "mr", "add", "62", pr49)
	ok(t, env, "mr", "rm", "61", pr49)
	ok(t, env, "mr", "add", "61", pr49)
	if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	var res resultado
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("timeout aguardando onda encerrar")
	}
	if res.code != 0 {
		t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
	}

	// Leitura independente por `onda ver`: ambas as US têm pr49 com estado "mesclada".
	var oVer central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oVer); err != nil {
		t.Fatal(err)
	}
	estPorUS := map[string]map[string]string{}
	for _, u := range oVer.US {
		estPorUS[u.Chave] = map[string]string{}
		for _, m := range u.MRs {
			if m.Estado != nil {
				estPorUS[u.Chave][m.URL] = *m.Estado
			}
		}
	}
	if estPorUS["orq/61"][pr49] != "mesclada" || estPorUS["orq/61"][pr50] != "mesclada" {
		t.Fatalf("orq/61 após reinclusão = %+v", estPorUS["orq/61"])
	}
	if estPorUS["orq/62"][pr49] != "mesclada" {
		t.Fatalf("orq/62 após vínculo tardio de URL já consultada = %+v", estPorUS["orq/62"])
	}

	// Zero consulta redundante à forja para pr49.
	chamadas49 := 0
	for _, c := range ff.chamadas("gh") {
		if strings.Contains(c, "pulls/49") {
			chamadas49++
		}
	}
	if chamadas49 != 1 {
		t.Fatalf("chamadas gh para pulls/49 = %d, queria exatamente 1", chamadas49)
	}

	// Evento único mr.estado -> mesclada para orq/62 e rota pública já mostra "entregue".
	var evs62 []central.Evento
	if err := json.Unmarshal([]byte(ok(t, env, "diario", "--us", "orq/62")), &evs62); err != nil {
		t.Fatal(err)
	}
	cont62 := 0
	for _, ev := range evs62 {
		if ev.Tipo == "mr.estado" && strings.Contains(string(ev.Detalhe), pr49) && strings.Contains(string(ev.Detalhe), `"mesclada"`) {
			cont62++
		}
	}
	if cont62 != 1 {
		t.Fatalf("eventos mr.estado mesclada para orq/62 = %d, queria 1", cont62)
	}
	html62 := getPublico(t, link62.URL)
	if !strings.Contains(html62, central.PublicoEntregue) {
		t.Fatalf("rota pública da orq/62 não mostra %q:\n%s", central.PublicoEntregue, html62)
	}
}

// R1.4: `orq atualizar --fonte mr --forcar --us <ref>` em onda encerrada, filtro estrito,
// erro por chave com exit 0, URL compartilhada, referência ambígua, fechada reaberta,
// idempotência e autorização por papéis.
func TestAtualizarPorUSEncerrada(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o1", "--nome", "o1", "--us", "61,62")
	const (
		pr61 = "https://github.com/BasisTI/orq/pull/49"
		pr62 = "https://github.com/BasisTI/orq/pull/50"
	)
	ok(t, env, "mr", "add", "61", pr61)
	ok(t, env, "mr", "add", "62", pr62)

	// Ambas inicialmente "pronta" / "fechada", depois encerra a onda.
	ff.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")
	ok(t, env, "onda", "encerrar", "1")
	ff.chamadas("gh")
	ff.chamadas("taiga")

	// --us com --fonte herdr falha com exit 2 (uso).
	if r := rodar(t, env, "atualizar", "--fonte", "herdr", "--us", "orq/61"); r.code != 2 || !strings.Contains(r.err, `"uso"`) {
		t.Fatalf("--us + herdr = %+v", r)
	}
	// Regressão Sério 2: --us= vazio e --us com espaços falham com exit 2 sem consultar fontes.
	for _, args := range [][]string{
		{"atualizar", "--fonte", "mr", "--forcar", "--us="},
		{"atualizar", "--fonte", "mr", "--forcar", "--us", "   "},
		{"atualizar", "--us="},
	} {
		if r := rodar(t, env, args...); r.code != 2 || !strings.Contains(r.err, `"uso"`) {
			t.Fatalf("%v = %+v, queria exit 2 uso", args, r)
		}
		if got := ff.chamadas("gh"); len(got) != 0 {
			t.Fatalf("%v disparou gh: %v", args, got)
		}
		if got := ff.chamadas("taiga"); len(got) != 0 {
			t.Fatalf("%v disparou taiga: %v", args, got)
		}
	}

	// Envelhece encerrada_em da onda 1 para 48h atrás (fora da janela de 24h do daemon):
	// ausência legítima de --us não a consulta, mas --us orq/61 continua funcionando.
	db, err := sql.Open("pgx", env["ORQ_DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE onda SET encerrada_em = $1 WHERE id = 1`, time.Now().UTC().Add(-48*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	var rSemUS enriquecer.Resultado
	if err := json.Unmarshal([]byte(ok(t, env, "atualizar", "--fonte", "mr", "--forcar")), &rSemUS); err != nil {
		t.Fatal(err)
	}
	if rSemUS.Fontes["mr"].Consultadas != 0 || len(ff.chamadas("gh")) != 0 {
		t.Fatalf("sem --us consultou onda encerrada há 48h: %+v", rSemUS.Fontes["mr"])
	}

	// Forja falha para pr61: saída 0 mas erro reportado por chave.
	ff.responder("gh", "HTTP 502: Bad Gateway", true, "api", "repos/BasisTI/orq/pulls/49")
	var rErro enriquecer.Resultado
	if err := json.Unmarshal([]byte(ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61")), &rErro); err != nil {
		t.Fatal(err)
	}
	if len(rErro.Fontes["mr"].Erros) != 1 || rErro.Fontes["mr"].Erros[0].Chave != pr61 || rErro.Tokens != nil || rErro.Fontes["taiga"] != nil {
		t.Fatalf("erro por chave = %+v", rErro)
	}
	if got := ff.chamadas("taiga"); len(got) != 0 {
		t.Fatalf("chamou taiga com --fonte mr: %v", got)
	}
	if got := ff.chamadas("gh"); len(got) != 1 || !strings.Contains(got[0], "pulls/49") {
		t.Fatalf("tocou outra URL além de pr61: %v", got)
	}

	// Agora forja responde "mesclada" para pr61; atualiza apenas pr61.
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	var rOK enriquecer.Resultado
	if err := json.Unmarshal([]byte(ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61")), &rOK); err != nil {
		t.Fatal(err)
	}
	if rOK.Fontes["mr"].Consultadas != 1 || len(rOK.Fontes["mr"].Erros) != 0 {
		t.Fatalf("rOK = %+v", rOK.Fontes["mr"])
	}

	// Repetir a correção não duplica evento mr.estado.
	var evsAntes []central.Evento
	_ = json.Unmarshal([]byte(ok(t, env, "diario", "--us", "orq/61")), &evsAntes)
	ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61")
	var evsDepois []central.Evento
	_ = json.Unmarshal([]byte(ok(t, env, "diario", "--us", "orq/61")), &evsDepois)
	if len(evsDepois) != len(evsAntes) {
		t.Fatalf("repetição gerou evento extra: %d -> %d", len(evsAntes), len(evsDepois))
	}

	// Recuperação de MR fechada reaberta por referência qualificada em onda encerrada.
	ff.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/50")
	ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "50", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/62")
	var o1 central.Onda
	_ = json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &o1)
	if o1.US[1].MRs[0].Estado == nil || *o1.US[1].MRs[0].Estado != "pronta" {
		t.Fatalf("pr62 fechada reaberta = %+v", o1.US[1].MRs[0])
	}

	// URL compartilhada entre duas US próprias propaga para ambos os vínculos.
	ok(t, env, "onda", "criar", "o2", "--nome", "o2", "--projeto", "outro", "--us", "61")
	ok(t, env, "mr", "add", "outro/61", pr61)
	ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61")
	var o2 central.Onda
	_ = json.Unmarshal([]byte(ok(t, env, "onda", "ver", "2")), &o2)
	if o2.US[0].MRs[0].Estado == nil || *o2.US[0].MRs[0].Estado != "mesclada" {
		t.Fatalf("URL compartilhada não propagou: %+v", o2.US[0].MRs[0])
	}

	// Referência ambígua (61 existe em orq e em outro, sem coordenador para desempatar) -> exit 2 ref_ambigua.
	semCoord := map[string]string{
		"ORQ_SERVIDOR_URL": env["ORQ_SERVIDOR_URL"],
		"ORQ_STATE_DIR":    env["ORQ_STATE_DIR"],
		"ORQ_TRABALHO_DIR": env["ORQ_TRABALHO_DIR"],
		"HERDR_PANE_ID":    "wZ:p99",
	}
	if r := rodar(t, semCoord, "atualizar", "--fonte", "mr", "--forcar", "--us", "61"); r.code != 2 || !strings.Contains(r.err, "ref_ambigua") {
		t.Fatalf("ref ambígua = %+v", r)
	}
}

// R1.4 + papéis: Gerente em onda alheia recebe somente_comunicacao sem acionar a forja.
func TestPapeisEncerrarEAtualizarUSNaoChamamForja(t *testing.T) {
	maquina := pessoas(t)
	ana, gil := maquina("sub-ana", false), maquina("sub-gil", true)
	ff := novasForjasFalsas(t, gil)

	ok(t, ana, "coord", "registrar", "ca", "--projeto", "orq")
	ok(t, ana, "onda", "criar", "da ana", "--nome", "daana", "--us", "61", "--coord", "ca")
	ok(t, ana, "mr", "add", "orq/61", "https://github.com/BasisTI/orq/pull/49")

	if r := rodar(t, gil, "onda", "encerrar", "1"); r.code != 4 || !strings.Contains(r.err, "somente_comunicacao") {
		t.Fatalf("gerente encerrar = %+v", r)
	}
	if r := rodar(t, gil, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61"); r.code != 4 || !strings.Contains(r.err, "somente_comunicacao") {
		t.Fatalf("gerente atualizar --us = %+v", r)
	}
	if got := ff.chamadas("gh"); len(got) != 0 {
		t.Fatalf("gerente disparou forja em onda alheia: %v", got)
	}
}

// R3.2 (regressão Sério 1 R2): suspensão de C por 401 em B não impede aplicar o estado confirmado
// de A (fechada, pronta ou mesclada, inclusive em forjas distintas) a vínculo tardio em outra US,
// e C suspensa com cache antigo de outra onda não é preenchida com o cache antigo.
func TestOndaEncerrarSuspensaoNaoBloqueiaReconciliacaoDeOutraURL(t *testing.T) {
	casos := []struct {
		nome     string
		estadoA  string
		respA    string
		glabA    bool
		comC     bool
		cacheAnt bool
	}{
		{nome: "fechada_sem_C", estadoA: "fechada", respA: `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`},
		{nome: "fechada_com_C_suspensa", estadoA: "fechada", respA: `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, comC: true},
		{nome: "pronta_com_C_cache_antigo", estadoA: "pronta", respA: `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, comC: true, cacheAnt: true},
		{nome: "mesclada_forjas_distintas", estadoA: "mesclada", respA: `{"state":"merged","draft":false,"detailed_merge_status":"not_open","merged_at":"2026-12-17T10:00:00Z"}`, glabA: true, comC: true, cacheAnt: true},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			env := ambiente(t)
			ff := novasForjasFalsas(t, env)
			ok(t, env, "coord", "registrar", "a", "--projeto", "orq")

			const (
				prB = "https://github.com/BasisTI/orq/pull/50"
				prC = "https://github.com/BasisTI/orq/pull/51"
			)
			prA := "https://github.com/BasisTI/orq/pull/49"
			if tc.glabA {
				prA = "https://gitlab.basis.com.br/basis/app/-/merge_requests/49"
			}

			// Se cacheAnt, cria uma onda anterior com prC "pronta" no cache e a encerra.
			if tc.cacheAnt {
				ok(t, env, "onda", "criar", "ant", "--nome", "ant", "--us", "99")
				ok(t, env, "mr", "add", "99", prC)
				ff.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/51")
				ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "51", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
				ok(t, env, "onda", "encerrar", "1")
				ff.chamadas("gh")
			}

			ondaID := "1"
			if tc.cacheAnt {
				ondaID = "2"
			}
			ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62")
			ok(t, env, "mr", "add", "61", prA)
			ok(t, env, "mr", "add", "61", prB)
			if tc.comC {
				ok(t, env, "mr", "add", "61", prC)
			}

			if tc.glabA {
				ff.responder("glab", tc.respA, false, "api", "--hostname", "gitlab.basis.com.br", "projects/basis%2Fapp/merge_requests/49")
			} else {
				ff.responder("gh", tc.respA, false, "api", "repos/BasisTI/orq/pulls/49")
				if tc.estadoA == "pronta" {
					ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
				}
			}
			ff.responder("gh", "HTTP 401: Bad credentials", true, "api", "repos/BasisTI/orq/pulls/50")

			entrou := filepath.Join(t.TempDir(), "entrou")
			liberar := filepath.Join(t.TempDir(), "liberar")
			defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
			hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
			if err := os.WriteFile(hookPath, []byte(": > '"+entrou+"'\nwhile [ ! -f '"+liberar+"' ]; do sleep 0.01; done\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			done := make(chan resultado, 1)
			go func() {
				done <- rodar(t, env, "onda", "encerrar", ondaID)
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(entrou); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timeout esperando hook de prB")
				}
				time.Sleep(10 * time.Millisecond)
			}
			ok(t, env, "mr", "add", "62", prA)
			if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}

			var res resultado
			select {
			case res = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("timeout aguardando onda encerrar")
			}
			if res.code != 0 {
				t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
			}

			var oVer central.Onda
			if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", ondaID)), &oVer); err != nil {
				t.Fatal(err)
			}
			estPorUS := map[string]map[string]*string{}
			for _, u := range oVer.US {
				estPorUS[u.Chave] = map[string]*string{}
				for _, m := range u.MRs {
					estPorUS[u.Chave][m.URL] = m.Estado
				}
			}
			if estPorUS["orq/61"][prA] == nil || *estPorUS["orq/61"][prA] != tc.estadoA {
				t.Fatalf("orq/61 prA = %v, queria %s", estPorUS["orq/61"][prA], tc.estadoA)
			}
			if estPorUS["orq/62"][prA] == nil || *estPorUS["orq/62"][prA] != tc.estadoA {
				t.Fatalf("orq/62 prA = %v, queria %s", estPorUS["orq/62"][prA], tc.estadoA)
			}
			if tc.comC && estPorUS["orq/61"][prC] != nil {
				t.Fatalf("prC suspensa recebeu estado %q indevidamente (cache antigo)", *estPorUS["orq/61"][prC])
			}
			// prC suspensa nunca pode ter sido chamada na forja; prA foi chamada apenas 1 vez.
			for _, c := range ff.chamadas("gh") {
				if strings.Contains(c, "pulls/51") {
					t.Fatalf("prC suspensa foi chamada na forja: %s", c)
				}
			}
		})
	}
}

// R3.3 (regressão Sério 2 R2): reconciliar vínculo tardio preenche o estado com o último valor bom
// vigente SEM regravar o cache, preservando erro 502 concorrente e datas (valor_em, consultado_em,
// erro_em) nos dois ordenamentos.
func TestOndaEncerrarReconciliacaoPreservaErroEDatasDoCache(t *testing.T) {
	for _, ordem := range []string{"erro_antes_do_encerrar", "erro_depois_do_encerrar"} {
		t.Run(ordem, func(t *testing.T) {
			env := ambiente(t)
			ff := novasForjasFalsas(t, env)
			ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
			ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62")
			const (
				pr49 = "https://github.com/BasisTI/orq/pull/49"
				pr50 = "https://github.com/BasisTI/orq/pull/50"
			)
			ok(t, env, "mr", "add", "61", pr49)
			ok(t, env, "mr", "add", "61", pr50)

			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")

			entrou := filepath.Join(t.TempDir(), "entrou")
			liberar := filepath.Join(t.TempDir(), "liberar")
			defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
			hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
			if err := os.WriteFile(hookPath, []byte(": > '"+entrou+"'\nwhile [ ! -f '"+liberar+"' ]; do sleep 0.01; done\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			done := make(chan resultado, 1)
			go func() {
				done <- rodar(t, env, "onda", "encerrar", "1")
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(entrou); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timeout esperando hook de pr50")
				}
				time.Sleep(10 * time.Millisecond)
			}

			ok(t, env, "mr", "add", "62", pr49)
			ff.responder("gh", "HTTP 502: Bad Gateway", true, "api", "repos/BasisTI/orq/pulls/49")

			db, err := sql.Open("pgx", env["ORQ_DATABASE_URL"])
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			var valorEmAntes, consultadoEmAntes, erroEmAntes string
			if ordem == "erro_antes_do_encerrar" {
				ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/62")
				if err := db.QueryRow(`SELECT valor_em, consultado_em, erro_em FROM cache WHERE fonte = 'mr' AND chave = $1`, pr49).
					Scan(&valorEmAntes, &consultadoEmAntes, &erroEmAntes); err != nil {
					t.Fatalf("cache antes de liberar pr50: %v", err)
				}
			}

			if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
			var res resultado
			select {
			case res = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("timeout aguardando onda encerrar")
			}
			if res.code != 0 {
				t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
			}

			if ordem == "erro_depois_do_encerrar" {
				ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/62")
			}

			// Ambas as US têm estado "mesclada" E preservam o erro 502 da última consulta.
			var oVer central.Onda
			if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oVer); err != nil {
				t.Fatal(err)
			}
			for _, u := range oVer.US {
				for _, m := range u.MRs {
					if m.URL != pr49 {
						continue
					}
					if m.Estado == nil || *m.Estado != "mesclada" {
						t.Fatalf("%s pr49 estado = %v, queria mesclada", u.Chave, m.Estado)
					}
					if m.Erro == nil || m.Erro.Codigo != enriquecer.ErrFalhaComando {
						t.Fatalf("%s pr49 erro = %+v, queria falha_comando preservado", u.Chave, m.Erro)
					}
				}
			}
			if ordem == "erro_antes_do_encerrar" {
				var valorEmDepois, consultadoEmDepois, erroEmDepois string
				if err := db.QueryRow(`SELECT valor_em, consultado_em, erro_em FROM cache WHERE fonte = 'mr' AND chave = $1`, pr49).
					Scan(&valorEmDepois, &consultadoEmDepois, &erroEmDepois); err != nil {
					t.Fatalf("cache depois do encerrar: %v", err)
				}
				if valorEmDepois != valorEmAntes || consultadoEmDepois != consultadoEmAntes || erroEmDepois != erroEmAntes {
					t.Fatalf("reconciliação alterou datas do cache: antes=(%s,%s,%s) depois=(%s,%s,%s)",
						valorEmAntes, consultadoEmAntes, erroEmAntes, valorEmDepois, consultadoEmDepois, erroEmDepois)
				}
			}
		})
	}
}

// R4 (regressão TestR3Reinclusao + outro vínculo ativo + reabertura concorrente + remoção antes da
// consulta + confirmação da spec pública após recuperação global).
func TestR4ReinclusaoEOutroVinculoComFalhaERecuperacaoGlobal(t *testing.T) {
	for _, modo := range []string{"controle", "401", "502", "outro_vinculo_ativo_401", "outro_vinculo_ativo_502"} {
		t.Run(modo, func(t *testing.T) {
			env := ambiente(t)
			ff := novasForjasFalsas(t, env)
			env["ORQ_WEB_PUBLICO_URL"] = env["ORQ_SERVIDOR_URL"]

			const (
				pr50     = "https://github.com/BasisTI/orq/pull/50"
				pr51     = "https://github.com/BasisTI/orq/pull/51"
				prSpec61 = "https://github.com/BasisTI/orq/pull/61"
				prSpec62 = "https://github.com/BasisTI/orq/pull/62"
			)

			ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
			ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62")
			ok(t, env, "spec", "registrar", "61", "--caminho", "docs/specs/x/tg-61-y", "--mr", prSpec61)
			ok(t, env, "spec", "registrar", "62", "--caminho", "docs/specs/x/tg-62-y", "--mr", prSpec62)
			ok(t, env, "mr", "add", "61", pr51)

			var link61, link62 LinkGeradoSaida
			if err := json.Unmarshal([]byte(ok(t, env, "spec", "link", "gerar", "61", "--para", "c1")), &link61); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(ok(t, env, "spec", "link", "gerar", "62", "--para", "c2")), &link62); err != nil {
				t.Fatal(err)
			}

			// Specs mescladas; pr51 inicialmente fechada sem merge na onda aberta.
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/61")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/62")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/51")
			ok(t, env, "atualizar", "--fonte", "mr", "--forcar")
			ff.chamadas("gh")

			outroAtivo := strings.HasPrefix(modo, "outro_vinculo_ativo_")
			if outroAtivo {
				// Outro vínculo de pr51 permanece ativo em 61 (fechada); 62 recebe vínculo novo (nulo).
				ok(t, env, "mr", "add", "62", pr50)
				ok(t, env, "mr", "add", "62", pr51)
			} else {
				// Remove pr51 de 61, adiciona pr50 e reinclui pr51 (novo vínculo nulo).
				ok(t, env, "mr", "rm", "61", pr51)
				ok(t, env, "mr", "add", "61", pr50)
				ok(t, env, "mr", "add", "61", pr51)
			}

			// Forja passa a indicar merge de pr51; no encerramento simula sucesso, 401 ou 502.
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/51")
			switch modo {
			case "401", "outro_vinculo_ativo_401":
				ff.responder("gh", "HTTP 401: Bad credentials", true, "api", "repos/BasisTI/orq/pulls/50")
			case "502", "outro_vinculo_ativo_502":
				ff.responder("gh", "HTTP 502: Bad Gateway", true, "api", "repos/BasisTI/orq/pulls/51")
			}

			ok(t, env, "onda", "encerrar", "1")
			ff.chamadas("gh")

			var oEnc central.Onda
			if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oEnc); err != nil {
				t.Fatal(err)
			}
			alvoUS := "orq/61"
			alvoLink := link61.URL
			if outroAtivo {
				alvoUS = "orq/62"
				alvoLink = link62.URL
			}
			estadoAlvo := func(o central.Onda) *string {
				for _, u := range o.US {
					if u.Chave != alvoUS {
						continue
					}
					for _, m := range u.MRs {
						if m.URL == pr51 {
							return m.Estado
						}
					}
				}
				return nil
			}
			if modo == "controle" {
				if e := estadoAlvo(oEnc); e == nil || *e != "mesclada" {
					t.Fatalf("controle encerramento: %s pr51 = %v, queria mesclada", alvoUS, e)
				}
				if html := getPublico(t, alvoLink); !strings.Contains(html, central.PublicoEntregue) {
					t.Fatalf("controle: spec pública não mostra entregue")
				}
				return
			}

			// Sem confirmação atual para o vínculo novo, NÃO pode ter virado "fechada" pelo histórico!
			if e := estadoAlvo(oEnc); e != nil {
				t.Fatalf("%s após encerrar: %s pr51 = %q, queria <nil> (recuperável)", modo, alvoUS, *e)
			}

			// Restabelece a forja e executa atualização GLOBAL forçada dentro da janela de 24 h.
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/51")
			ok(t, env, "atualizar", "--fonte", "mr", "--forcar")

			var oRec central.Onda
			if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oRec); err != nil {
				t.Fatal(err)
			}
			if e := estadoAlvo(oRec); e == nil || *e != "mesclada" {
				t.Fatalf("%s após global forçada: %s pr51 = %v, queria mesclada", modo, alvoUS, e)
			}
			if html := getPublico(t, alvoLink); !strings.Contains(html, central.PublicoEntregue) {
				t.Fatalf("%s após global forçada: spec pública não mostra entregue", modo)
			}
		})
	}
}

// R4: reabertura concorrente antes da reconciliação (não regride o valor mais recente do cache)
// e remoção de MR antes da consulta (não reaparece nem dispara reconciliação).
func TestR4ReaberturaConcorrenteERemocaoAntesDaConsulta(t *testing.T) {
	env := ambiente(t)
	ff := novasForjasFalsas(t, env)
	ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
	ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62,63")
	const (
		pr49 = "https://github.com/BasisTI/orq/pull/49"
		pr50 = "https://github.com/BasisTI/orq/pull/50"
		pr52 = "https://github.com/BasisTI/orq/pull/52"
	)
	ok(t, env, "mr", "add", "61", pr49)
	ok(t, env, "mr", "add", "63", pr50)
	ok(t, env, "mr", "add", "61", pr52)
	// Remove pr52 antes do encerramento (remoção antes da consulta).
	ok(t, env, "mr", "rm", "61", pr52)

	// Passada 1 lê pr49 como fechada, depois trava em pr50.
	ff.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")

	entrou := filepath.Join(t.TempDir(), "entrou")
	liberar := filepath.Join(t.TempDir(), "liberar")
	defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
	hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
	if err := os.WriteFile(hookPath, []byte(": > '"+entrou+"'\nwhile [ ! -f '"+liberar+"' ]; do sleep 0.01; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	done := make(chan resultado, 1)
	go func() {
		done <- rodar(t, env, "onda", "encerrar", "1")
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(entrou); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout esperando hook de pr50")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Durante pr50: pr49 é reaberta na forja ("pronta") e consultada em orq/61; depois pr49 é ligada em orq/62 (nulo).
	ff.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/49")
	ff.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
	ok(t, env, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/61")
	ok(t, env, "mr", "add", "62", pr49)

	if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	var res resultado
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("timeout aguardando onda encerrar")
	}
	if res.code != 0 {
		t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
	}

	var oVer central.Onda
	if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oVer); err != nil {
		t.Fatal(err)
	}
	for _, u := range oVer.US {
		for _, m := range u.MRs {
			if m.URL == pr52 {
				t.Fatalf("pr52 removida antes da consulta reapareceu em %s", u.Chave)
			}
			if m.URL == pr49 && (m.Estado == nil || *m.Estado != "pronta") {
				t.Fatalf("%s pr49 = %v, queria pronta (sem regredir para fechada)", u.Chave, m.Estado)
			}
		}
	}
}

// R4 complemento: compatibilidade com servidor v13 antigo que responde 404 servidor_desatualizado
// para "ReconciliarMRsOnda" (mantém vínculo nulo recuperável sem ocultar outros erros genuínos).
func TestR4FallbackServidorV13AntigoEControleDeOutrosErros(t *testing.T) {
	casos := []struct {
		nome       string
		status     int
		corpo      string
		esperaErro string
	}{
		{
			nome:       "v13_sem_metodo_aditivo",
			status:     http.StatusNotFound,
			corpo:      `{"error":{"code":"servidor_desatualizado","cause":"este servidor não tem o método \"ReconciliarMRsOnda\"","recovery":"atualize o orq do servidor e reinicie o orq servidor","exit":4}}`,
			esperaErro: "",
		},
		{
			nome:       "erro_genuino_banco",
			status:     http.StatusInternalServerError,
			corpo:      `{"error":{"code":"erro_interno","cause":"falha ao gravar no banco","exit":1}}`,
			esperaErro: "erro_interno",
		},
	}
	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			env := ambiente(t)
			ff := novasForjasFalsas(t, env)

			alvo, err := url.Parse(env["ORQ_SERVIDOR_URL"])
			if err != nil {
				t.Fatal(err)
			}
			proxy := httputil.NewSingleHostReverseProxy(alvo)
			interceptado := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/api/v1/rpc/ReconciliarMRsOnda" {
					interceptado++
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.corpo))
					return
				}
				r.Host = alvo.Host
				proxy.ServeHTTP(w, r)
			}))
			defer srv.Close()
			env["ORQ_SERVIDOR_URL"] = srv.URL

			ok(t, env, "coord", "registrar", "a", "--projeto", "orq")
			ok(t, env, "onda", "criar", "o", "--nome", "o", "--us", "61,62")
			const (
				pr49 = "https://github.com/BasisTI/orq/pull/49"
				pr50 = "https://github.com/BasisTI/orq/pull/50"
			)
			ok(t, env, "mr", "add", "61", pr49)
			ok(t, env, "mr", "add", "61", pr50)

			// pr49 retorna fechada (reversível, exige ReconciliarMRsOnda para vínculo tardio); pr50 trava no hook.
			ff.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
			ff.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")

			entrou := filepath.Join(t.TempDir(), "entrou")
			liberar := filepath.Join(t.TempDir(), "liberar")
			defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
			hookPath := filepath.Join(ff.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
			if err := os.WriteFile(hookPath, []byte(": > '"+entrou+"'\nwhile [ ! -f '"+liberar+"' ]; do sleep 0.01; done\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			done := make(chan resultado, 1)
			go func() {
				done <- rodar(t, env, "onda", "encerrar", "1")
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(entrou); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timeout esperando hook de pr50")
				}
				time.Sleep(10 * time.Millisecond)
			}
			ok(t, env, "mr", "add", "62", pr49)
			if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}

			var res resultado
			select {
			case res = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("timeout aguardando onda encerrar")
			}
			if res.code != 0 {
				t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
			}
			if interceptado != 1 {
				t.Fatalf("ReconciliarMRsOnda interceptado %d vezes, queria 1", interceptado)
			}
			var encSaida struct {
				central.Onda
				MRsAtualizadas *enriquecer.ResultadoFonte `json:"mrs_atualizadas"`
			}
			if err := json.Unmarshal([]byte(res.out), &encSaida); err != nil {
				t.Fatal(err)
			}
			if tc.esperaErro == "" {
				if encSaida.MRsAtualizadas != nil && len(encSaida.MRsAtualizadas.Erros) != 0 {
					t.Fatalf("fallback v13 não devia registrar erro falso: %+v", encSaida.MRsAtualizadas.Erros)
				}
			} else {
				if encSaida.MRsAtualizadas == nil || len(encSaida.MRsAtualizadas.Erros) != 1 || encSaida.MRsAtualizadas.Erros[0].Erro.Codigo != tc.esperaErro {
					t.Fatalf("erro genuíno foi ocultado ou divergente: %+v", encSaida.MRsAtualizadas)
				}
			}
			// Em ambos os casos o vínculo tardio em orq/62 permanece nulo (recuperável pela atualização global).
			var oVer central.Onda
			if err := json.Unmarshal([]byte(ok(t, env, "onda", "ver", "1")), &oVer); err != nil {
				t.Fatal(err)
			}
			for _, u := range oVer.US {
				if u.Chave == "orq/62" && u.MRs[0].Estado != nil {
					t.Fatalf("orq/62 pr49 = %q, queria <nil>", *u.MRs[0].Estado)
				}
			}
		})
	}
}

// R5.1 + R5.2: origem por dono na reconciliação com dois donos distintos compartilhando a mesma URL
// (só Ana, Bia sobrescrevendo com estado reversível, ordem invertida Bia antes de Ana, e Bia
// confirmando merge irreversível).
func TestR5DoisDonosOrigemEOrdemInvertida(t *testing.T) {
	for _, modo := range []string{"so_ana", "bia_sobrescreve_fechada", "ordem_invertida_bia_antes", "bia_confirma_merge_irreversivel"} {
		t.Run(modo, func(t *testing.T) {
			maquina := pessoas(t)
			ana, bia := maquina("sub-ana", false), maquina("sub-bia", false)
			ffAna := novasForjasFalsas(t, ana)
			ffBia := novasForjasFalsas(t, bia)

			const (
				pr49 = "https://github.com/BasisTI/orq/pull/49"
				pr50 = "https://github.com/BasisTI/orq/pull/50"
			)

			ok(t, ana, "coord", "registrar", "ca", "--projeto", "orq")
			ok(t, ana, "onda", "criar", "onda-ana", "--nome", "onda-ana", "--us", "61,62", "--coord", "ca")
			ok(t, ana, "mr", "add", "orq/61", pr49, "--coord", "ca")
			ok(t, ana, "mr", "add", "orq/61", pr50, "--coord", "ca")

			ok(t, bia, "coord", "registrar", "cb", "--projeto", "orq")
			ok(t, bia, "onda", "criar", "onda-bia", "--nome", "onda-bia", "--us", "63", "--coord", "cb")
			ok(t, bia, "mr", "add", "orq/63", pr49, "--coord", "cb")

			ffAna.responder("gh", `{"state":"open","draft":false,"merged":false,"mergeable_state":"clean"}`, false, "api", "repos/BasisTI/orq/pulls/49")
			ffAna.responder("gh", `{"statusCheckRollup":[],"reviewDecision":"APPROVED"}`, false, "pr", "view", "49", "-R", "BasisTI/orq", "--json", "statusCheckRollup,reviewDecision")
			ffAna.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/50")

			if modo == "bia_confirma_merge_irreversivel" {
				ffBia.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
			} else {
				ffBia.responder("gh", `{"state":"closed","draft":false,"merged":false,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
			}

			if modo == "ordem_invertida_bia_antes" {
				ok(t, bia, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/63")
			}

			entrou := filepath.Join(t.TempDir(), "entrou")
			liberar := filepath.Join(t.TempDir(), "liberar")
			defer func() { _ = os.WriteFile(liberar, []byte("ok"), 0o644) }()
			hookPath := filepath.Join(ffAna.dir, "resp", "gh", chaveForja("api", "repos/BasisTI/orq/pulls/50")+".hook")
			if err := os.WriteFile(hookPath, []byte(": > '"+entrou+"'\nwhile [ ! -f '"+liberar+"' ]; do sleep 0.01; done\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			done := make(chan resultado, 1)
			go func() {
				done <- rodar(t, ana, "onda", "encerrar", "1", "--coord", "ca")
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(entrou); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timeout esperando hook de pr50")
				}
				time.Sleep(10 * time.Millisecond)
			}

			ok(t, ana, "mr", "add", "orq/62", pr49, "--coord", "ca")
			if modo == "bia_sobrescreve_fechada" || modo == "bia_confirma_merge_irreversivel" {
				ok(t, bia, "atualizar", "--fonte", "mr", "--forcar", "--us", "orq/63")
			}
			if err := os.WriteFile(liberar, []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}

			var res resultado
			select {
			case res = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("timeout aguardando onda encerrar")
			}
			if res.code != 0 {
				t.Fatalf("onda encerrar falhou: exit %d\n%s", res.code, res.err)
			}

			var oAna central.Onda
			if err := json.Unmarshal([]byte(ok(t, ana, "onda", "ver", "1")), &oAna); err != nil {
				t.Fatal(err)
			}
			estAna := map[string]*string{}
			for _, u := range oAna.US {
				for _, m := range u.MRs {
					if m.URL == pr49 {
						estAna[u.Chave] = m.Estado
					}
				}
			}
			var evs62 []central.Evento
			if err := json.Unmarshal([]byte(ok(t, ana, "diario", "--us", "orq/62")), &evs62); err != nil {
				t.Fatal(err)
			}

			switch modo {
			case "so_ana", "ordem_invertida_bia_antes":
				if estAna["orq/61"] == nil || *estAna["orq/61"] != "pronta" || estAna["orq/62"] == nil || *estAna["orq/62"] != "pronta" {
					t.Fatalf("%s: estados Ana = %+v, queria pronta em ambas", modo, estAna)
				}
			case "bia_sobrescreve_fechada":
				if estAna["orq/61"] == nil || *estAna["orq/61"] != "pronta" {
					t.Fatalf("orq/61 de Ana = %v, queria pronta", estAna["orq/61"])
				}
				if estAna["orq/62"] != nil {
					t.Fatalf("orq/62 de Ana recebeu estado de Bia: %q (queria <nil>)", *estAna["orq/62"])
				}
				for _, ev := range evs62 {
					if ev.Tipo == "mr.estado" {
						t.Fatalf("diário de orq/62 recebeu evento indevido de Bia: %s", string(ev.Detalhe))
					}
				}
				// Recuperação global posterior de Ana captura o merge quando a forja confirma.
				ffAna.responder("gh", `{"state":"closed","draft":false,"merged":true,"mergeable_state":"unknown"}`, false, "api", "repos/BasisTI/orq/pulls/49")
				ok(t, ana, "atualizar", "--fonte", "mr", "--forcar")
				var oRec central.Onda
				if err := json.Unmarshal([]byte(ok(t, ana, "onda", "ver", "1")), &oRec); err != nil {
					t.Fatal(err)
				}
				for _, u := range oRec.US {
					for _, m := range u.MRs {
						if m.URL == pr49 && (m.Estado == nil || *m.Estado != "mesclada") {
							t.Fatalf("após recuperação global de Ana: %s pr49 = %v, queria mesclada", u.Chave, m.Estado)
						}
					}
				}
			case "bia_confirma_merge_irreversivel":
				if estAna["orq/62"] == nil || *estAna["orq/62"] != "mesclada" {
					t.Fatalf("merge irreversível não aplicado em orq/62: %v", estAna["orq/62"])
				}
			}
		})
	}
}
