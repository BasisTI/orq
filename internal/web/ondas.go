package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

func filtroHistorico(q url.Values) central.FiltroHistorico {
	p, _ := strconv.Atoi(q.Get("pagina_lista"))
	projeto := q.Get("projeto")
	if normalizado, err := refs.ValidarProjeto(projeto); err == nil {
		projeto = normalizado
	}
	return central.FiltroHistorico{Projeto: projeto, Inicio: q.Get("inicio"), Fim: q.Get("fim"), Pagina: max(p, 1)}
}

func validarHistorico(f central.FiltroHistorico) string {
	if f.Projeto != "" {
		if _, err := refs.ValidarProjeto(f.Projeto); err != nil {
			return "Informe um projeto válido."
		}
	}
	for _, d := range []string{f.Inicio, f.Fim} {
		if d != "" {
			if t, err := time.Parse(time.DateOnly, d); err != nil || t.Year() == 0 {
				return "Informe uma data válida."
			}
		}
	}
	if f.Fim != "" && f.Inicio > f.Fim {
		return "O início deve ser anterior ou igual ao fim."
	}
	return ""
}

func queryHistorico(f central.FiltroHistorico) url.Values {
	q := url.Values{}
	if f.Projeto != "" {
		q.Set("projeto", f.Projeto)
	}
	if f.Inicio != "" {
		q.Set("inicio", f.Inicio)
	}
	if f.Fim != "" {
		q.Set("fim", f.Fim)
	}
	if f.Pagina > 1 {
		q.Set("pagina_lista", strconv.Itoa(f.Pagina))
	}
	return q
}

func urlHistorico(f central.FiltroHistorico) string {
	return (&url.URL{Path: "/ondas", RawQuery: queryHistorico(f).Encode()}).String()
}

type paginaOndas struct {
	base
	central.HistoricoOndas
	Filtro                  central.FiltroHistorico
	Erro, Anterior, Proxima string
}

func (d paginaOndas) Detalhe(id int64) string {
	q := queryHistorico(d.Filtro)
	q.Set("origem", "ondas")
	return fmt.Sprintf("/onda/%d?%s", id, q.Encode())
}

func (s *Servidor) ondas(w http.ResponseWriter, r *http.Request) {
	f := filtroHistorico(r.URL.Query())
	d := paginaOndas{base: s.comAbas(r, base{Titulo: "Histórico de ondas", Usuario: usuarioDe(r), Larga: true}, abaTabOndas), Filtro: f}
	d.Erro = validarHistorico(f)
	if d.Erro != "" {
		// Preservar as opções autorizadas e os valores digitados no erro.
		f = central.FiltroHistorico{}
	}
	h, err := s.fonte().ListarHistoricoOndas(r.Context(), f)
	if err != nil {
		s.falha(w, r, err, "/")
		return
	}
	if d.Erro != "" {
		d.Projetos = h.Projetos
		s.pagina(w, http.StatusBadRequest, "ondas", d)
		return
	}
	d.HistoricoOndas = h
	d.Filtro.Pagina = h.Pagina
	if h.Pagina > 1 {
		f.Pagina = h.Pagina - 1
		d.Anterior = urlHistorico(f)
	}
	if h.Pagina < h.Paginas {
		f.Pagina = h.Pagina + 1
		d.Proxima = urlHistorico(f)
	}
	s.pagina(w, 200, "ondas", d)
}

type tempoVista struct{ Nome, Valor string }

func medida(m central.MedidaUS) string {
	if m.Duracao == nil {
		if m.Lacunas > 0 {
			return "incompleto, sem intervalo medido"
		}
		return "sem dados"
	}
	d := *m.Duracao
	v := d.Truncate(time.Second).String()
	if d == 0 {
		v = "0 s"
	} else if d < time.Second {
		v = "< 1 s"
	}
	if m.Lacunas > 0 {
		v += fmt.Sprintf(" (parcial · lacunas nos marcos, %d)", m.Lacunas)
	}
	return v
}

func temposVista(t central.TemposUS) []tempoVista {
	total := medida(t.Decorrido)
	if t.Situacao != "" {
		total += " · " + t.Situacao
	}
	return []tempoVista{{"Total decorrido", total}, {"Espera total", medida(t.Espera)}, {"Execução", medida(t.Execucao)}, {"Planejamento", medida(t.Planejamento)}, {"Revisão", medida(t.Revisao)}}
}

// O cabeçalho e o Diário continuam recebendo ondaVista. Para uma onda
// encerrada, descartar o estado mutável antes de montar os cartões.
func acompanhamento(o central.Onda, h central.HistoricoUS, tons map[string]int, agora time.Time) OndaVista {
	if o.EncerradaEm != nil {
		o.US = h.US
	}
	v := vistaOnda(o, nil, 0, tons, agora)
	for i, u := range o.US {
		if o.EncerradaEm != nil {
			uv := &v.US[i]
			uv.Historica = true
			uv.Esperam = 0
			uv.Spec.Vencida = false
			uv.Agente = AgenteVista{Texto: "agente sem registro", Cls: "apagado"}
			uv.Espera = mascarar(uv.Espera).(string)
			for j := range uv.Pendencias {
				uv.Pendencias[j].Titulo = mascarar(uv.Pendencias[j].Titulo).(string)
			}
		}
		v.US[i].Tempos = temposVista(h.Tempos[u.Chave])
	}
	return v
}
