package central

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func abrirAuth(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// semNoBanco falha se algum texto de alguma tabela do esquema contém o segredo.
func semNoBanco(t *testing.T, st *Store, segredo string, tabelas ...string) {
	t.Helper()
	for _, tab := range tabelas {
		var n int
		if err := st.db.QueryRow("SELECT count(*) FROM "+tab+" x WHERE strpos(row_to_json(x)::text, $1) > 0", segredo).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("o segredo aparece em %d linhas de %s", n, tab)
		}
	}
}

func eventosJSON(t *testing.T, st *Store) string {
	t.Helper()
	ev, err := st.Diario(context.Background(), nil, FiltroDiario{Limite: 1000})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ev)
	return string(b)
}

func TestTokenDeMaquina(t *testing.T) {
	ctx := context.Background()
	st := abrirAuth(t)
	if _, err := st.EntrarUsuario(ctx, "sub-ana", "Ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EntrarUsuario(ctx, "sub-bia", "Bia"); err != nil {
		t.Fatal(err)
	}
	g, err := st.GerarTokenMaquina(ctx, "sub-ana", "  cedagente  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.Token, PrefixoTokenMaquina) || len(g.Token) < len(PrefixoTokenMaquina)+40 || g.Maquina != "cedagente" {
		t.Fatalf("token gerado = %+v", g)
	}
	semNoBanco(t, st, g.Token, "token_maquina", "evento")
	semNoBanco(t, st, strings.TrimPrefix(g.Token, PrefixoTokenMaquina), "token_maquina", "evento")

	u, err := st.AutenticarTokenMaquina(ctx, g.Token)
	if err != nil || u.ID != "sub-ana" || u.Nome != "Ana" {
		t.Fatalf("autenticar = %+v, %v", u, err)
	}
	antes := eventosJSON(t, st)
	ts, err := st.ListarTokensMaquina(ctx, "sub-ana")
	if err != nil || len(ts) != 1 || ts[0].UltimoUso == nil || ts[0].RevogadoEm != nil {
		t.Fatalf("lista = %+v, %v", ts, err)
	}
	if outros, err := st.ListarTokensMaquina(ctx, "sub-bia"); err != nil || len(outros) != 0 {
		t.Fatalf("a lista de outro usuário = %+v, %v", outros, err)
	}
	// O último uso não é estado da Central: autenticar não grava evento.
	st.Now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := st.AutenticarTokenMaquina(ctx, g.Token); err != nil {
		t.Fatal(err)
	}
	if depois := eventosJSON(t, st); depois != antes {
		t.Errorf("autenticar gravou no diário:\n%s", depois)
	}

	if err := st.RevogarTokenMaquina(ctx, "sub-bia", g.ID); codigo(err) != "nao_encontrado" {
		t.Fatalf("revogar token de outro = %v", err)
	}
	if err := st.RevogarTokenMaquina(ctx, "sub-ana", g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AutenticarTokenMaquina(ctx, g.Token); codigo(err) != "nao_autenticado" {
		t.Fatalf("token revogado = %v", err)
	}
	if _, err := st.AutenticarTokenMaquina(ctx, PrefixoTokenMaquina+"inventado"); codigo(err) != "nao_autenticado" {
		t.Fatalf("token inventado = %v", err)
	}
	ev := eventosJSON(t, st)
	for _, tipo := range []string{"usuario.entrar", "token_maquina.gerar", "token_maquina.revogar"} {
		if !strings.Contains(ev, tipo) {
			t.Errorf("diário sem %s: %s", tipo, ev)
		}
	}
	for _, ruim := range []string{"", "a\nb", strings.Repeat("x", 61)} {
		if _, err := st.GerarTokenMaquina(ctx, "sub-ana", ruim); codigo(err) != "uso" {
			t.Errorf("nome %q = %v", ruim, err)
		}
	}
}

func TestSessaoWeb(t *testing.T) {
	ctx := context.Background()
	st := abrirAuth(t)
	if _, err := st.EntrarUsuario(ctx, "sub-ana", "Ana"); err != nil {
		t.Fatal(err)
	}
	seg, err := st.CriarSessao(ctx, "sub-ana", "o-id-token", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	semNoBanco(t, st, seg, "sessao_web", "evento")
	semNoBanco(t, st, "o-id-token", "evento")
	s, err := st.SessaoPorSegredo(ctx, seg)
	if err != nil || s.Usuario.ID != "sub-ana" || s.Usuario.Nome != "Ana" {
		t.Fatalf("sessão = %+v, %v", s, err)
	}
	if _, err := st.SessaoPorSegredo(ctx, "outro"); codigo(err) != "nao_autenticado" {
		t.Fatalf("segredo errado = %v", err)
	}
	st.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := st.SessaoPorSegredo(ctx, seg); codigo(err) != "nao_autenticado" {
		t.Fatalf("sessão vencida = %v", err)
	}
	st.Now = time.Now
	id, err := st.EncerrarSessao(ctx, seg)
	if err != nil || id != "o-id-token" {
		t.Fatalf("encerrar = %q, %v", id, err)
	}
	if _, err := st.SessaoPorSegredo(ctx, seg); codigo(err) != "nao_autenticado" {
		t.Fatalf("sessão encerrada = %v", err)
	}
	if id, err := st.EncerrarSessao(ctx, seg); err != nil || id != "" {
		t.Fatalf("encerrar de novo = %q, %v", id, err)
	}
}

func TestGarantirUsuarioNaoRepete(t *testing.T) {
	ctx := context.Background()
	st := abrirAuth(t)
	for range 3 {
		if _, err := st.GarantirUsuario(ctx, "sub-ana", "Ana"); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(eventosJSON(t, st), "usuario.registrar"); n != 1 {
		t.Fatalf("%d eventos usuario.registrar", n)
	}
	u, err := st.GarantirUsuario(ctx, "sub-ana", "Ana Maria")
	if err != nil || u.Nome != "Ana Maria" {
		t.Fatalf("troca de nome = %+v, %v", u, err)
	}
	for _, c := range [][2]string{{"", "x"}, {"chat", "x"}, {strings.Repeat("a", 101), "x"}, {"s\x00", "x"}} {
		if _, err := st.GarantirUsuario(ctx, c[0], c[1]); err == nil {
			t.Errorf("id %q aceito", c[0])
		}
	}
	// Nome vindo do provedor com controle ou longo demais não derruba o login: é saneado.
	u, err = st.GarantirUsuario(ctx, "sub-x", "Zé\x1b[31m\n"+strings.Repeat("z", 300))
	if err != nil || strings.ContainsAny(u.Nome, "\x1b\n") || len(u.Nome) > 100 {
		t.Fatalf("nome saneado = %q, %v", u.Nome, err)
	}
}

// Quem responde é o usuário autenticado no contexto, seja o que for que o cliente mandar; só o
// chat continua marcado como chat, com o usuário no diário.
func TestRespondidaPorEhOUsuarioDoContexto(t *testing.T) {
	ctx := context.Background()
	st := abrirAuth(t)
	u, err := st.EntrarUsuario(ctx, "sub-ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	co, err := st.RegistrarCoord(ctx, Registro{Nome: "c", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := st.CriarOnda(ComUsuario(ctx, u), co, NovaOnda{Titulo: "o", US: []refs.US{{Projeto: "orq", Ref: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.AbrirPendencia(ctx, &co, refs.US{Projeto: "orq", Ref: 1}, "duvida", "?", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := refs.Pend{US: p.RefUS(), Numero: p.Numero}
	cu := ComUsuario(ctx, u)
	r, err := st.ResponderPendencia(cu, nil, ref, Resposta{Texto: "sim", Por: "forjado"})
	if err != nil || r.RespondidaPor == nil || *r.RespondidaPor != "sub-ana" || r.RespondidaPorNome == nil || *r.RespondidaPorNome != "Ana" {
		t.Fatalf("resposta = %+v, %v", r.RespondidaPor, err)
	}
	r, err = st.ResponderPendencia(cu, &co, ref, Resposta{Texto: "não", Por: PorChat})
	if err != nil || *r.RespondidaPor != PorChat || r.RespondidaPorNome != nil {
		t.Fatalf("pelo chat = %+v, %v", r.RespondidaPor, err)
	}
	h, err := st.HistoricoRespostas(ctx, ref)
	if err != nil || len(h) != 2 || h[0].PorNome == "" && h[1].PorNome == "" {
		t.Fatalf("histórico = %+v, %v", h, err)
	}
	if ev := eventosJSON(t, st); !strings.Contains(ev, `"usuario":"sub-ana"`) {
		t.Errorf("o diário não diz quem repassou pelo chat: %s", ev)
	}
	m, err := st.EnviarMensagem(cu, o.ID, "oi", "forjado")
	if err != nil || m.EnviadaPor != "sub-ana" || m.EnviadaPorNome == nil || *m.EnviadaPorNome != "Ana" {
		t.Fatalf("mensagem = %+v, %v", m, err)
	}
}
