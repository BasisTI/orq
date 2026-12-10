package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// MaqVista é uma máquina na tela: o nome, se está online e o motivo quando offline. Nada do Herdr dela.
type MaqVista struct {
	ID            int64
	Nome          string
	Online        bool
	Motivo        string // texto curto no selo: "API v5 ≠ v6" ou "timeout"
	MotivoDetalhe string // tooltip detalhado
	MotivoNota    string // complemento na página /maquinas
	// Minha: quem pede é o dono e pode renomear. Visto é o último heartbeat.
	Minha bool
	Visto string
	// Ondas são as ondas abertas que executam nesta máquina (as que quem pede enxerga), só na
	// página /maquinas: é o que para enquanto ela está offline.
	Ondas []MaqOnda
	// Upgrade: o daemon dela fala outra versão da API e só volta com orq upgrade. UpgradeTexto diz
	// as versões quando a Central as conhece.
	Upgrade      bool
	UpgradeTexto string
}

// MaqOnda é uma onda aberta na lista de uma máquina.
type MaqOnda struct {
	ID           int64
	Titulo, Href string
}

// OndasRotulo é a contagem escrita das ondas abertas da máquina.
func (v MaqVista) OndasRotulo() string {
	return strconv.Itoa(len(v.Ondas)) + " " + plural(len(v.Ondas), "onda aberta", "ondas abertas")
}

// ondasPorMaquina junta as ondas abertas do snapshot pela máquina em que executam, por id.
func ondasPorMaquina(snap central.Snapshot) map[int64][]MaqOnda {
	out := map[int64][]MaqOnda{}
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			if o.Maquina == nil || o.EncerradaEm != nil {
				continue
			}
			out[o.Maquina.ID] = append(out[o.Maquina.ID], MaqOnda{ID: o.ID, Titulo: o.Titulo, Href: "/onda/" + strconv.FormatInt(o.ID, 10)})
		}
	}
	for _, l := range out {
		sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
	}
	return out
}

// MaqGrupo são as máquinas de uma pessoa; sem Dono quando só há as de quem pede.
type MaqGrupo struct {
	Dono  string
	Itens []MaqVista
}

// MaqTopo é a lista compacta de máquinas do cabeçalho.
type MaqTopo struct {
	Online, Total int
	Grupos        []MaqGrupo
	Oob           bool
	// Atual: a página é /maquinas (o link do painel leva aria-current).
	Atual bool
}

func maqVista(m central.Maquina) MaqVista {
	v := MaqVista{ID: m.ID, Nome: m.Nome, Online: m.Online}
	if m.Online {
		return v
	}
	if m.MotivoOffline != nil && *m.MotivoOffline == central.MotivoOfflineAPIDesatualizada {
		if m.APICliente != nil && m.APIServidor != nil {
			v.Motivo = fmt.Sprintf("API v%d ≠ v%d", *m.APICliente, *m.APIServidor)
			v.MotivoDetalhe = fmt.Sprintf("API v%d ≠ v%d · rode orq upgrade", *m.APICliente, *m.APIServidor)
			v.UpgradeTexto = fmt.Sprintf("O orq desta máquina fala a API v%d e a Central espera a v%d: o daemon dela fica recusado até a atualização.", *m.APICliente, *m.APIServidor)
		} else {
			v.Motivo = "API desatualizada"
			v.MotivoDetalhe = "versão da API incompatível · rode orq upgrade"
			v.UpgradeTexto = "O orq desta máquina fala uma versão da API que a Central não aceita: o daemon dela fica recusado até a atualização."
		}
		v.MotivoNota = "precisa orq upgrade"
		v.Upgrade = true
		return v
	}
	v.Motivo = "timeout"
	v.MotivoDetalhe = "sem heartbeat recente"
	return v
}

// maqDaOnda é o selo da máquina em que a onda executa; nulo na onda sem máquina.
func maqDaOnda(o central.Onda) *MaqVista {
	if o.Maquina == nil {
		return nil
	}
	v := maqVista(*o.Maquina)
	return &v
}

// maquinaOffline diz se o que a onda mostra veio de uma máquina fora do ar.
func maquinaOffline(o central.Onda) bool { return o.Maquina != nil && !o.Maquina.Online }

// topoMaquinas monta a lista do cabeçalho; ao Gerente, agrupada por usuário. As máquinas do
// snapshot vêm ordenadas por dono e nome.
func topoMaquinas(ms []central.Maquina, gerente bool) *MaqTopo {
	t := &MaqTopo{Total: len(ms)}
	dono := ""
	for _, m := range ms {
		if len(t.Grupos) == 0 || gerente && m.Dono.ID != dono {
			g := MaqGrupo{}
			if gerente {
				g.Dono = nomeDono(&m.Dono)
			}
			t.Grupos, dono = append(t.Grupos, g), m.Dono.ID
		}
		if m.Online {
			t.Online++
		}
		g := &t.Grupos[len(t.Grupos)-1]
		g.Itens = append(g.Itens, maqVista(m))
	}
	return t
}

// maquinaDaUS é a máquina da onda em que a US está, para as páginas que não partem da onda.
func maquinaDaUS(snap central.Snapshot, u refs.US) *MaqVista {
	for _, c := range snap.Coordenadores {
		for _, o := range c.Ondas {
			for _, x := range o.US {
				if x.Projeto == u.Projeto && x.Ref == u.Ref {
					return maqDaOnda(o)
				}
			}
		}
	}
	return nil
}

type paginaMaquinas struct {
	base
	Lista []MaqGrupo
}

func (s *Servidor) maquinas(w http.ResponseWriter, r *http.Request) {
	snap, err := s.fonte().Snapshot(r.Context(), false)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	eu := idDe(r)
	topo := topoMaquinas(snap.Maquinas, ehGerente(r))
	topo.Atual = true
	d := paginaMaquinas{base: base{Titulo: "Máquinas", Usuario: usuarioDe(r), Abas: abasDe(snap, ""), Maquinas: topo}}
	ondas := ondasPorMaquina(snap)
	i := 0
	for _, g := range topo.Grupos {
		novo := MaqGrupo{Dono: g.Dono}
		for _, v := range g.Itens {
			m := snap.Maquinas[i]
			i++
			v.Minha, v.Visto, v.Ondas = m.Dono.ID == eu, "nunca deu sinal", ondas[m.ID]
			if m.UltimoHeartbeat != nil {
				v.Visto = "último sinal " + s.quando(*m.UltimoHeartbeat)
				if !m.Online && v.Motivo == "timeout" {
					idade := central.Idade(*m.UltimoHeartbeat, s.agora())
					v.MotivoDetalhe = "sem heartbeat (" + idade + ")"
					v.MotivoNota = "sem heartbeat " + idade
				}
			}
			novo.Itens = append(novo.Itens, v)
		}
		d.Lista = append(d.Lista, novo)
	}
	s.pagina(w, http.StatusOK, "maquinas", d)
}

func (s *Servidor) renomearMaquina(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.erro(w, r, http.StatusNotFound, "Página não encontrada", "Essa máquina não existe.", "/maquinas")
		return
	}
	if !s.formulario(w, r, "/maquinas") {
		return
	}
	if _, err := s.St.RenomearMaquina(r.Context(), id, r.PostForm.Get("nome")); err != nil {
		switch e := output.AsError(err); {
		case e.Code == "maquina_nome_em_uso":
			s.erro(w, r, http.StatusConflict, "Nome em uso", e.Cause, "/maquinas")
		case e.Code == central.CodigoSomenteComunicacao:
			s.erro(w, r, http.StatusForbidden, "Sem permissão", e.Cause, "/maquinas")
		case e.Exit == output.ExitUsage:
			s.erro(w, r, http.StatusBadRequest, "Nome recusado", e.Cause, "/maquinas")
		default:
			s.falha(w, r, err, "/maquinas")
		}
		return
	}
	http.Redirect(w, r, "/maquinas", http.StatusSeeOther)
}
