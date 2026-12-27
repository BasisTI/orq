package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestVariantesCLI(t *testing.T) {
	banco := pgteste.Novo(t)
	srv := apiteste.Servidor(t, banco)
	for _, args := range [][]string{{"coord", "registrar", "coord-145", "--projeto", "orq", "--pane", "w1:p1", "--modelo", "gemini-4-neon-medium"}, {"onda", "criar", "Variantes", "--nome", "variantes", "--us", "172", "--ate", "mr-pronta"}} {
		if code, _, e := rodarCLI(t, srv, args...); code != 0 {
			t.Fatal(e)
		}
	}
	args := []string{"us", "variantes", "orq/172", "--pr", "https://github.com/BasisTI/orq/pull/88", "--sha", strings.Repeat("a", 40), "--rodada", "3", "--ciclo", "1"}
	if code, out, e := rodarCLI(t, srv, args...); code != 0 || !strings.Contains(out, "cobertura_completa") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	arq := filepath.Join(t.TempDir(), "matriz.json")
	for _, dados := range []string{`{"desconhecido":1}`, `{} {}`, `{}`} {
		if e := os.WriteFile(arq, []byte(dados), 0600); e != nil {
			t.Fatal(e)
		}
		if code, _, _ := rodarCLI(t, srv, "us", "validar-variantes", "orq/172", "--arquivo", arq); code == 0 {
			t.Fatal("lote inválido aceito")
		}
	}

	ctx := context.Background()
	st, e := central.Open(ctx, banco)
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	c := central.Coordenador{Nome: "coord-145"}
	u := refs.US{Projeto: "orq", Ref: 172}
	r, e := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{OndaID: 1, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao", Dono: c.Nome, ChaveIdempotente: "cli", TTLMS: 300000})
	if e != nil {
		t.Fatal(e)
	}
	ctr := contratoMedicao148(u, "implementacao", "gemini-4-neon-medium", "gemini", "", nil)
	ctr.Rodada = 3
	gravar := func(b []byte) {
		t.Helper()
		if e := os.WriteFile(arq, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	b, e := json.Marshal(ctr)
	if e != nil {
		t.Fatal(e)
	}
	gravar(b)
	if code, _, err := rodarCLI(t, srv, "despacho", "validar", "--reserva", strconv.FormatInt(r.ID, 10), "--contrato", arq, "--pr", prMedicao148, "--versao-entrega", "1"); code != 0 {
		t.Fatal(err)
	}
	_, e = st.RegistrarConferenciaDespacho(ctx, &c, r.ID, ctr, central.IdentidadeObservada{PaneID: "w1:p2", Harness: "agy", Modelo: ctr.Escolhido.Modelo, Familia: "gemini", Esforco: "medium"})
	if e != nil {
		t.Fatal(e)
	}
	for i, v := range []string{"A", "B"} {
		_, e = st.RegistrarAchadoRevisao(ctx, &c, u, central.NovoAchadoRevisao{PRURL: prMedicao148, Rodada: i + 1, ClasseCausa: "cache", Variante: v, Severidade: "menor"})
		if e != nil {
			t.Fatal(e)
		}
	}
	_, e = st.IniciarTransicao(ctx, &c, u, central.PedidoIniciarTransicao{Rodada: 3, OrigemEtapa: "implementacao", PRURL: prMedicao148, SHA: strings.Repeat("a", 40), VersaoEntrega: 1, ReservaProdutoraID: &r.ID, ReservaProdutoraGeracao: &r.Geracao, TitularExecucao: "produtor", RelatorioDisponivelEm: time.Now().UTC().Format(time.RFC3339), RelatorioHash: strings.Repeat("b", 64), Veredito: "entregue"})
	if e != nil {
		t.Fatal(e)
	}
	code, out, err := rodarCLI(t, srv, args...)
	var m central.MatrizVariantes
	if code != 0 || json.Unmarshal([]byte(out), &m) != nil || len(m.Variantes) != 2 || m.TransicaoID == 0 {
		t.Fatalf("%s %s", out, err)
	}
	l := central.LoteVariantes{AlvoVariantes: m.AlvoVariantes, Produtor: m.Produtor, Chave: "cli"}
	for _, v := range m.Variantes {
		l.Itens = append(l.Itens, central.ProvaVariante{Classe: v.Classe, Variante: v.Variante, Achados: v.Achados, Caso: "teste " + v.Variante, Resultado: "aprovado", Evidencia: "log " + v.Variante})
	}
	b, e = json.Marshal(l)
	if e != nil {
		t.Fatal(e)
	}
	b = append(b, strings.Repeat(" ", (2<<20)-len(b))...)
	enviar := func() (int, string, string) {
		return rodarCLI(t, srv, "us", "validar-variantes", "orq/172", "--arquivo", arq)
	}
	gravar(b)
	for range 2 {
		code, out, err = enviar()
		if code != 0 || json.Unmarshal([]byte(out), &m) != nil || !m.Completa {
			t.Fatalf("registro/replay: %s %s", out, err)
		}
	}
	for dados, motivo := range map[string]string{string(b) + " ": "2 MiB", `{"invalido":1}`: "invalido", "{} {}": "adicional"} {
		gravar([]byte(dados))
		if code, _, err = enviar(); code == 0 || !strings.Contains(err, motivo) {
			t.Fatalf("%s: %d %s", motivo, code, err)
		}
	}
	l.Itens[0].Resultado = "falhou"
	b, e = json.Marshal(l)
	if e != nil {
		t.Fatal(e)
	}
	gravar(b)
	if code, _, err = enviar(); code != 4 || !strings.Contains(err, central.CodigoChaveIdempotenteDiv) {
		t.Fatalf("conflito: %d %s", code, err)
	}
}
