package api

import (
	"context"
	"net/http"
	"net/url"

	"github.com/BasisTI/orq/internal/central"
)

// Os cabeçalhos com que a máquina se apresenta: a chave dela e o hostname (escapado como trecho de
// URL, por poder trazer o que um cabeçalho não leva). Só valem junto do usuário autenticado.
const (
	CabecalhoMaquina = "X-Orq-Maquina"
	CabecalhoHost    = "X-Orq-Maquina-Host"
)

func apresentar(r *http.Request, m central.MaquinaLocal) {
	if m.Chave == "" {
		return
	}
	r.Header.Set(CabecalhoMaquina, m.Chave)
	r.Header.Set(CabecalhoHost, url.PathEscape(m.Hostname))
}

// ComMaquina põe no contexto a máquina que o pedido apresenta.
func ComMaquina(r *http.Request) context.Context {
	chave := r.Header.Get(CabecalhoMaquina)
	if chave == "" {
		return r.Context()
	}
	host, err := url.PathUnescape(r.Header.Get(CabecalhoHost))
	if err != nil {
		host = ""
	}
	return central.ComMaquina(r.Context(), central.MaquinaLocal{Chave: chave, Hostname: host})
}

func comMaquina(r *http.Request) context.Context { return ComMaquina(r) }
