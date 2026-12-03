package web

import (
	"net/http"
	"net/url"
	"sort"

	"github.com/BasisTI/orq/internal/central"
)

// ehGerente diz se quem fez o pedido é Gerente: só ele tem o filtro por usuário.
func ehGerente(r *http.Request) bool {
	u, _ := central.UsuarioDoContexto(r.Context())
	return u.Gerente
}

// nomeDono é o nome legível do dono da onda; vazio na onda sem dono.
func nomeDono(u *central.Usuario) string {
	if u == nil {
		return ""
	}
	if u.Nome != "" {
		return u.Nome
	}
	return u.ID
}

// donosDe são os donos das ondas abertas, pelo nome: os valores possíveis do filtro por usuário.
func donosDe(snap central.Snapshot) []central.Usuario {
	vistos := map[string]central.Usuario{}
	for _, co := range snap.Coordenadores {
		for _, o := range co.Ondas {
			if o.EncerradaEm == nil && o.Dono != nil {
				vistos[o.Dono.ID] = *o.Dono
			}
		}
	}
	out := make([]central.Usuario, 0, len(vistos))
	for _, u := range vistos {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := nomeDono(&out[i]), nomeDono(&out[j])
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func temDono(donos []central.Usuario, id string) bool {
	for _, u := range donos {
		if u.ID == id {
			return true
		}
	}
	return false
}

func doDono(o central.Onda, id string) bool { return o.Dono != nil && o.Dono.ID == id }

// LinkDono é uma opção do filtro por usuário da aba Todos: um endereço.
type LinkDono struct {
	Rotulo, Href string
	Atual        bool
}

func urlDoDono(caminho, id string) string {
	if id == "" {
		return caminho
	}
	return caminho + "?" + url.Values{"usuario": {id}}.Encode()
}

func linksDeDono(donos []central.Usuario, atual string) []LinkDono {
	if len(donos) == 0 {
		return nil
	}
	out := []LinkDono{{Rotulo: "todos", Href: "/", Atual: atual == ""}}
	for _, u := range donos {
		out = append(out, LinkDono{Rotulo: nomeDono(&u), Href: urlDoDono("/", u.ID), Atual: u.ID == atual})
	}
	return out
}
