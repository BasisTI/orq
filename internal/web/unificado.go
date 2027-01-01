package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// InfoAPI liga a API no Servidor e diz a versão do orq que a atende.
type InfoAPI struct {
	Versao string
	Commit string
}

// versaoServidor formata a identificação discreta do servidor exibida no rodapé da Central:
// traz sempre a versão da API (ex.: "API v6") e, quando s.API informa a versão do orq, inclui a
// versão e o commit curto sem repeti-lo.
func (s *Servidor) versaoServidor() string {
	vAPI := fmt.Sprintf("API v%d", api.Versao)
	if s.API == nil {
		return vAPI
	}
	v := strings.TrimSpace(s.API.Versao)
	if v == "" {
		return vAPI
	}
	commit := strings.TrimSpace(s.API.Commit)
	curto := commit
	if len(curto) > 7 {
		curto = curto[:7]
	}
	vNorm := strings.ToLower(strings.TrimSuffix(v, "-dirty"))
	cNorm := strings.ToLower(commit)
	if curto != "" && !(len(vNorm) >= 7 && strings.HasPrefix(cNorm, vNorm)) {
		return fmt.Sprintf("orq %s (%s) · %s", v, curto, vAPI)
	}
	return fmt.Sprintf("orq %s · %s", v, vAPI)
}

// Prefixo da API e a rota dela que responde sem usuário, como /saude.
const (
	prefixoAPI = "/api/"
	saudeAPI   = "/api/v1/saude"
)

// rotasAPI registra a API (orq servidor): a que a CLI, o daemon e o TUI usam (pacote api) e três
// leituras por GET. A autenticação (auth_api.go), a conferência do Host e a recusa de POST de outra
// origem são as da Central.
func (s *Servidor) rotasAPI(mux *http.ServeMux) {
	if s.St != nil && s.St.PoliticaAPI == nil {
		s.St.PoliticaAPI = api.PoliticaPadrao()
	}
	(&api.Servidor{St: s.St, Parando: s.Parando, Log: s.Log}).Rotas(mux)
	s.rotasLoginAPI(mux)
	mux.HandleFunc("GET "+saudeAPI, func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusOK
		if err := s.St.ConferirEscrita(r.Context()); err != nil {
			status = http.StatusServiceUnavailable
		}
		responderJSON(w, status, map[string]bool{"ok": status == http.StatusOK})
	})
	responderVersao := func(w http.ResponseWriter, r *http.Request) {
		banco, err := s.St.Versoes(r.Context())
		if err != nil {
			s.falhaAPI(w, err)
			return
		}
		responderJSON(w, http.StatusOK, api.InfoServidor{
			Versao:        s.API.Versao,
			Commit:        s.API.Commit,
			API:           api.Versao,
			APIMin:        api.VersaoMinima,
			APISuportadas: api.VersoesSuportadas(),
			APIPublicadas: api.VersoesPublicadas(),
			Schema:        central.Schema(),
			Banco:         banco,
		})
	}
	mux.HandleFunc("GET "+api.RotaVersao, responderVersao)
	mux.HandleFunc("GET "+api.RotaPreflightVersao, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(api.CabecalhoPreflightLeitura, "1")
		responderVersao(w, r)
	})
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.fonte().Snapshot(r.Context(), false)
		if err != nil {
			s.falhaAPI(w, err)
			return
		}
		responderJSON(w, http.StatusOK, snap)
	})
	mux.HandleFunc("GET /api/v1/estatisticas", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f := central.FiltroEstatisticas{
			Projeto: strings.TrimSpace(q.Get("projeto")),
			De:      strings.TrimSpace(q.Get("de")),
			Ate:     strings.TrimSpace(q.Get("ate")),
		}
		if rawOnda := strings.TrimSpace(q.Get("onda")); rawOnda != "" {
			id, err := strconv.ParseInt(rawOnda, 10, 64)
			if err != nil || id <= 0 {
				erroAPI(w, http.StatusBadRequest, &output.Error{Code: "uso", Cause: "onda inválida"})
				return
			}
			f.OndaID = id
		}
		rel, err := s.fonte().ConsultarEstatisticasConsolidadas(r.Context(), f)
		if err != nil {
			e := output.AsError(err)
			if e.Exit == output.ExitUsage {
				erroAPI(w, http.StatusBadRequest, e)
				return
			}
			if e.Exit == output.ExitNotFound {
				erroAPI(w, http.StatusNotFound, e)
				return
			}
			s.falhaAPI(w, err)
			return
		}
		responderJSON(w, http.StatusOK, rel)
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

// Unificado é o servidor central (orq servidor): num endereço só, a Central e a API, que exigem
// autenticação, e a página pública da spec, que não. O que é público passa pelo handler do Publico, que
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
	u.Central.Parando = ctx.Done()
	return servirHandler(ctx, u.Handler(), l)
}
