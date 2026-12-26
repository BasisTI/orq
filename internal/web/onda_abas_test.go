package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type fonteEspiaoDiario struct {
	Fonte
	contar, listar     int
	falhaContar        error
	falhaListar        error
	retornarVazio      bool
	ultimoFiltroContar central.FiltroDiario
	ultimoFiltroListar central.FiltroDiario
}

func (f *fonteEspiaoDiario) ContarDiario(ctx context.Context, co *central.Coordenador, fl central.FiltroDiario) (int, error) {
	f.contar++
	f.ultimoFiltroContar = fl
	if f.falhaContar != nil {
		return 0, f.falhaContar
	}
	if f.retornarVazio {
		return 0, nil
	}
	return f.Fonte.ContarDiario(ctx, co, fl)
}

func (f *fonteEspiaoDiario) Diario(ctx context.Context, co *central.Coordenador, fl central.FiltroDiario) ([]central.Evento, error) {
	f.listar++
	f.ultimoFiltroListar = fl
	if f.falhaListar != nil {
		return nil, f.falhaListar
	}
	if f.retornarVazio {
		return nil, nil
	}
	return f.Fonte.Diario(ctx, co, fl)
}

func TestOndaAbasResumoIdenticoEZeroConsultasDiarioEmAtivaEEncerrada(t *testing.T) {
	c := ondaComMarcos(t)
	// Onda 1 está encerrada; Onda 2 está ativa.
	for _, caso := range []struct {
		id        int64
		encerrada bool
		resumo    string
	}{
		{1, true, "<span>0/1 prontas</span>"},
		{2, false, "<span>0/1 prontas</span>"},
	} {
		esp := &fonteEspiaoDiario{Fonte: c.st}
		c.f.srv.Leitura = esp

		href := fmt.Sprintf("/onda/%d", caso.id)
		// Abertura padrão e renovação repetida: zero ContarDiario e zero Diario.
		for range 2 {
			code, htmlUS := c.get(href)
			if code != http.StatusOK {
				t.Fatalf("onda %d US: status=%d", caso.id, code)
			}
			contem(t, htmlUS,
				caso.resumo,
				`<nav class="onda-abas" aria-label="Seções da onda">`,
				fmt.Sprintf(`href="%s" aria-current="page">US da Onda</a>`, href),
				fmt.Sprintf(`href="%s?aba=diario">Diário</a>`, href),
				`id="t-onda-us"`,
				`id="calculo-tempos"`,
				`<div class="us-lista">`,
			)
			naoContem(t, htmlUS, `id="t-onda-diario"`, `<ol class="diario">`, `<nav class="pager"`)
		}
		if esp.contar != 0 || esp.listar != 0 {
			t.Fatalf("onda %d (encerrada=%t): abertura padrão consultou diário (contar=%d listar=%d)", caso.id, caso.encerrada, esp.contar, esp.listar)
		}

		// Aba Diário explícita: preserva resumo idêntico, sem lista de US.
		code, htmlDiario := c.get(href + "?aba=diario")
		if code != http.StatusOK {
			t.Fatalf("onda %d Diário: status=%d", caso.id, code)
		}
		if esp.contar != 1 || esp.listar != 1 {
			t.Fatalf("onda %d Diário: contar=%d listar=%d, quer 1/1", caso.id, esp.contar, esp.listar)
		}
		if esp.ultimoFiltroContar.OndaID != caso.id || esp.ultimoFiltroListar.OndaID != caso.id {
			t.Fatalf("onda %d: filtro fora da onda (%+v / %+v)", caso.id, esp.ultimoFiltroContar, esp.ultimoFiltroListar)
		}
		contem(t, htmlDiario,
			caso.resumo,
			fmt.Sprintf(`href="%s">US da Onda</a>`, href),
			fmt.Sprintf(`href="%s?aba=diario" aria-current="page">Diário</a>`, href),
			`id="t-onda-diario"`,
			`<ol class="diario">`,
		)
		naoContem(t, htmlDiario, `id="t-onda-us"`, `id="calculo-tempos"`, `<div class="us-lista">`)
		if strings.Count(doMain(htmlDiario), `aria-current="page"`) != 1 {
			t.Fatalf("onda %d Diário: aria-current inesperado", caso.id)
		}
	}
}

func TestOndaAbasDiarioVazioEFalhaRecuperavel(t *testing.T) {
	c := vazia(t, false)
	_, o := c.coord("alfa", "wA:p1", "proj", 7, "")
	href := fmt.Sprintf("/onda/%d", o.ID)

	// Estado vazio no Diário.
	esp := &fonteEspiaoDiario{Fonte: c.st, retornarVazio: true}
	c.f.srv.Leitura = esp
	code, html := c.get(href + "?aba=diario")
	if code != http.StatusOK {
		t.Fatalf("diário vazio: status=%d", code)
	}
	contem(t, html, `<p class="vazio">Nenhum evento.</p>`, "página 1 de 1")

	// Falha 503 em ContarDiario: preserva cabeçalho, abas, retorno, Tentar novamente e Voltar para US.
	esp = &fonteEspiaoDiario{
		Fonte:       c.st,
		falhaContar: &output.Error{Code: "banco_indisponivel", Cause: "banco fora"},
	}
	c.f.srv.Leitura = esp
	query := "?aba=diario&origem=ondas&projeto=proj&pagina=2"
	code, html = c.get(href + query)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("falha 503 ContarDiario: status=%d", code)
	}
	contem(t, html,
		"Onda de alfa",
		"0/1 prontas",
		`role="alert"`,
		"A Central está indisponível agora",
		"Tentar novamente",
		"Voltar para US da Onda",
		fmt.Sprintf(`href="%s?origem=ondas&amp;projeto=proj"`, href),
		fmt.Sprintf(`href="%s?aba=diario&amp;origem=ondas&amp;pagina=2&amp;projeto=proj"`, href),
		`href="/ondas?projeto=proj"`,
	)
	naoContem(t, html, `<ol class="diario">`, `<div class="us-lista">`)

	// Falha 500 em Diario + retry bem-sucedido.
	esp = &fonteEspiaoDiario{Fonte: c.st, falhaListar: errors.New("erro interno")}
	c.f.srv.Leitura = esp
	code, html = c.get(href + "?aba=diario")
	if code != http.StatusInternalServerError {
		t.Fatalf("falha 500 Diario: status=%d", code)
	}
	contem(t, html, `role="alert"`, "Não foi possível carregar o diário desta onda agora.", "Tentar novamente", "Voltar para US da Onda")

	esp.falhaListar = nil
	code, html = c.get(href + "?aba=diario")
	if code != http.StatusOK {
		t.Fatalf("retry Diario: status=%d", code)
	}
	contem(t, html, `<ol class="diario">`, "Onda criada")
}

func TestOndaAbasPermissoesNegadasNaoConsultamDiario(t *testing.T) {
	c, _, alheia := duasPessoas(t)
	esp := &fonteEspiaoDiario{Fonte: c.st}
	c.f.srv.Leitura = esp
	for _, q := range []string{"", "?aba=diario", "?pagina=2", "?aba=diario&origem=ondas"} {
		if code, _ := c.get("/onda/" + alheia + q); code != http.StatusNotFound {
			t.Fatalf("GET /onda/%s%s = %d, quer 404", alheia, q, code)
		}
	}
	if esp.contar != 0 || esp.listar != 0 {
		t.Fatalf("onda alheia consultou diário: contar=%d listar=%d", esp.contar, esp.listar)
	}
}
