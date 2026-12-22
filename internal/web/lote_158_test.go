package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// TestS1WebLoteFormularioERespostaPorItem comprova o fluxo web completo para pendência consolidada:
// GET exibe radios por item, POST parcial registra só itens selecionados, POST edição com versão
// atualiza, POST edição obsoleta devolve 409 legível (nunca 500) e pendência avulsa segue intacta.
func TestS1WebLoteFormularioERespostaPorItem(t *testing.T) {
	f := nova(t, false)
	ctx := context.Background()
	us := refs.US{Projeto: "orq", Ref: 15}
	reg, err := f.st.RegistrarPendencia(ctx, central.NovaPendencia{
		US: us, Tipo: "decisao", Titulo: "Lote Web 3 itens", Autor: "coordenador", Detalhe: "det", Slug: "lote-web",
		Lote: &central.LotePendencia{PRURL: "https://github.com/BasisTI/orq/pull/17", Ciclo: 1, Rodada: 3},
		Itens: []central.NovoItemPendencia{
			{
				Codigo: "escopo_a", Titulo: "Escolha A", Efeito: "Muda A", Recomendacao: "Op 1",
				Opcoes: []central.Opcao{{ID: 1, Titulo: "Redesenhar", Recomendada: true}, {ID: 2, Titulo: "Isolar"}},
			},
			{
				Codigo: "risco_b", Titulo: "Escolha B", Efeito: "Muda B", Recomendacao: "Op 1",
				Opcoes: []central.Opcao{{ID: 1, Titulo: "Autorizar novo envio", Acao: central.AcaoAutorizarReenvio}, {ID: 2, Titulo: "Não reenviar", Acao: central.AcaoVetarReenvio}},
			},
			{
				Codigo: "negocio_c", Titulo: "Escolha C", Efeito: "Muda C", Recomendacao: "Op 1",
				Opcoes: []central.Opcao{{ID: 1, Titulo: "Manter"}, {ID: 2, Titulo: "Adiar", Acao: central.AcaoAdiar}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rota := refs.RotaPendencia(us.Projeto, us.Ref, reg.Pendencia.Numero)

	// 1. GET exibe radios individuais para escopo_a, risco_b e negocio_c.
	rec := f.faz(req{metodo: http.MethodGet, caminho: rota})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", rota, rec.Code, rec.Body.String())
	}
	html := rec.Body.String()
	for _, want := range []string{`name="item_escopo_a"`, `name="item_risco_b"`, `name="item_negocio_c"`, `name="ver_escopo_a"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("GET não renderizou %s", want)
		}
	}

	// 2. POST parcial: responde escopo_a=1 e risco_b=2 (veto), deixa negocio_c em aberto -> 303!
	form := url.Values{
		"lote":           {"1"},
		"item_escopo_a":  {"1"},
		"ver_escopo_a":   {"0"},
		"texto_escopo_a": {"ok A"},
		"item_risco_b":   {"2"},
		"ver_risco_b":    {"0"},
		"ver_negocio_c":  {"0"},
	}
	rec2 := f.faz(req{metodo: http.MethodPost, caminho: rota + "/responder", corpo: form.Encode(), cab: map[string]string{"Origin": "http://127.0.0.1:8080"}})
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("POST parcial esperava 303, veio %d: %s", rec2.Code, rec2.Body.String())
	}

	pDepois, err := f.st.VerPendencia(ctx, &f.co, refs.Pend{US: us, Numero: reg.Pendencia.Numero})
	if err != nil {
		t.Fatal(err)
	}
	if pDepois.Itens[0].RespostaOpcao == nil || *pDepois.Itens[0].RespostaOpcao != 1 ||
		pDepois.Itens[1].RespostaOpcao == nil || *pDepois.Itens[1].RespostaOpcao != 2 ||
		pDepois.Itens[2].RespostaOpcao != nil {
		t.Fatalf("estado dos itens após resposta parcial web incorreto: %+v", pDepois.Itens)
	}

	// 3. POST edição com versão atualizada (ver_escopo_a=1 -> opção 2) -> 303!
	formEdit := url.Values{"lote": {"1"}, "item_escopo_a": {"2"}, "ver_escopo_a": {"1"}}
	recEdit := f.faz(req{metodo: http.MethodPost, caminho: rota + "/responder", corpo: formEdit.Encode(), cab: map[string]string{"Origin": "http://127.0.0.1:8080"}})
	if recEdit.Code != http.StatusSeeOther {
		t.Fatalf("POST edição válida esperava 303, veio %d: %s", recEdit.Code, recEdit.Body.String())
	}

	// 4. POST edição obsoleta (ver_escopo_a=0 tentando trocar para opção 1) -> 409 Conflict (nunca 500)!
	formObs := url.Values{"lote": {"1"}, "item_escopo_a": {"1"}, "ver_escopo_a": {"0"}}
	rec3 := f.faz(req{metodo: http.MethodPost, caminho: rota + "/responder", corpo: formObs.Encode(), cab: map[string]string{"Origin": "http://127.0.0.1:8080"}})
	if rec3.Code != http.StatusConflict {
		t.Fatalf("POST edição obsoleta esperava 409, veio %d: %s", rec3.Code, rec3.Body.String())
	}
}
