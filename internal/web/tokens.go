package web

import (
	"net/http"
	"strconv"
	"strings"
)

type tokenVista struct {
	ID                             int64
	Maquina, CriadoEm, UltimoUso   string
	Estado, EstadoCls, RevogadoAcc string
	Ativo                          bool
}

type paginaTokens struct {
	base
	Tokens []tokenVista
	// Novo é o token recém-gerado: só existe nesta resposta.
	Novo, NovoMaquina string
}

func (s *Servidor) paginaDosTokens(w http.ResponseWriter, r *http.Request, novo, maquina string) {
	ts, err := s.St.ListarTokensMaquina(r.Context(), idDe(r))
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	d := paginaTokens{base: s.comAbas(r, base{Titulo: "Tokens de máquina", Usuario: usuarioDe(r), Ativa: "tokens"}, ""), Novo: novo, NovoMaquina: maquina}
	for _, t := range ts {
		v := tokenVista{ID: t.ID, Maquina: t.Maquina, CriadoEm: s.quando(t.CriadoEm), UltimoUso: "nunca usado", Estado: "ativo", EstadoCls: "ok", Ativo: true}
		if t.UltimoUso != nil {
			v.UltimoUso = "último uso " + s.quando(*t.UltimoUso)
		}
		if t.RevogadoEm != nil {
			v.Estado, v.EstadoCls, v.Ativo = "revogado em "+s.quando(*t.RevogadoEm), "apagado", false
		}
		d.Tokens = append(d.Tokens, v)
	}
	s.pagina(w, http.StatusOK, "tokens", d)
}

func (s *Servidor) tokens(w http.ResponseWriter, r *http.Request) { s.paginaDosTokens(w, r, "", "") }

// formulario confere e lê um POST de formulário pequeno.
func (s *Servidor) formulario(w http.ResponseWriter, r *http.Request, voltar string) bool {
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/x-www-form-urlencoded" {
		s.erro(w, r, http.StatusUnsupportedMediaType, "Formato não aceito", "Envie o formulário da página.", voltar)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, LimiteCorpo)
	if err := r.ParseForm(); err != nil {
		s.erro(w, r, http.StatusBadRequest, "Formulário inválido", "Não consegui ler o formulário.", voltar)
		return false
	}
	return true
}

// gerarToken responde a própria página, com o token: um redirecionamento obrigaria a guardá-lo em
// algum lugar.
func (s *Servidor) gerarToken(w http.ResponseWriter, r *http.Request) {
	if !s.formulario(w, r, "/tokens") {
		return
	}
	g, err := s.St.GerarTokenMaquina(r.Context(), idDe(r), r.PostForm.Get("nome"))
	if err != nil {
		s.falha(w, r, err, "/tokens")
		return
	}
	s.paginaDosTokens(w, r, g.Token, g.Maquina)
}

func (s *Servidor) revogarToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Esse token não existe.", "/tokens")
		return
	}
	if !s.formulario(w, r, "/tokens") {
		return
	}
	if err := s.St.RevogarTokenMaquina(r.Context(), idDe(r), id); err != nil {
		s.falha(w, r, err, "/tokens")
		return
	}
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}
