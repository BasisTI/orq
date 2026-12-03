package web

import (
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// InfoAPI liga a API no Servidor e diz a versão do orq que a atende. A web do daemon não a tem.
type InfoAPI struct {
	Versao string
	Commit string
}

// Prefixo da API e a rota dela que responde sem usuário, como /saude.
const (
	prefixoAPI = "/api/"
	saudeAPI   = "/api/v1/saude"
)

// rotasAPI registra a base da API (orq servidor): só leitura. A identificação do usuário e a
// conferência do Host são as da Central.
func (s *Servidor) rotasAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET "+saudeAPI, func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusOK
		if err := s.St.ConferirEscrita(r.Context()); err != nil {
			status = http.StatusServiceUnavailable
		}
		responderJSON(w, status, map[string]bool{"ok": status == http.StatusOK})
	})
	mux.HandleFunc("GET /api/v1/versao", func(w http.ResponseWriter, r *http.Request) {
		banco, err := s.St.Versoes(r.Context())
		if err != nil {
			s.falhaAPI(w, err)
			return
		}
		responderJSON(w, http.StatusOK, struct {
			Versao string               `json:"versao"`
			Commit string               `json:"commit,omitempty"`
			Schema int                  `json:"schema"`
			Banco  central.EstadoVersao `json:"banco"`
		}{s.API.Versao, s.API.Commit, central.Schema(), banco})
	})
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.fonte().Snapshot(r.Context(), false)
		if err != nil {
			s.falhaAPI(w, err)
			return
		}
		responderJSON(w, http.StatusOK, snap)
	})
	mux.HandleFunc("GET "+prefixoAPI+"{resto...}", func(w http.ResponseWriter, _ *http.Request) {
		erroAPI(w, http.StatusNotFound, &output.Error{Code: "nao_encontrado", Cause: "a API não tem essa rota"})
	})
}

// falhaAPI devolve o erro da Central sem a causa, que pode citar o servidor do banco.
func (s *Servidor) falhaAPI(w http.ResponseWriter, err error) {
	e := output.AsError(err)
	status := http.StatusInternalServerError
	switch e.Code {
	case "banco_somente_leitura", "versao_do_banco", "banco_ocupado", "banco_indisponivel":
		status = http.StatusServiceUnavailable
	}
	if s.Log != nil {
		s.Log("web: api: erro: %s", e.Code)
	}
	erroAPI(w, status, &output.Error{Code: e.Code, Cause: "a Central não conseguiu atender agora"})
}

func erroAPI(w http.ResponseWriter, status int, e *output.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = output.WriteError(w, output.JSON, e)
}

func responderJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = output.WriteJSON(w, v)
}

// Unificado é o servidor central (orq servidor): num endereço só, a Central e a API, que exigem o
// usuário, e a página pública da spec, que não. O que é público passa pelo handler do Publico, que
// só conhece a FontePublica.
type Unificado struct {
	Central *Servidor
	Publico *Publico
}

// Handler separa o público (/s/ e os estáticos da página dele) do resto.
func (u *Unificado) Handler() http.Handler {
	central, publico := u.Central.Handler(), u.Publico.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nome, estatico := strings.CutPrefix(r.URL.Path, "/estatico/")
		if r.URL.Path == "/s" || strings.HasPrefix(r.URL.Path, "/s/") || (estatico && estaticoPublico(nome)) {
			publico.ServeHTTP(w, r)
			return
		}
		central.ServeHTTP(w, r)
	})
}

// Servir atende l até ctx acabar e então encerra com prazo.
func (u *Unificado) Servir(ctx context.Context, l net.Listener) error {
	return servirHandler(ctx, u.Handler(), l)
}
