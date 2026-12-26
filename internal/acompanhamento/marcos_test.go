package acompanhamento_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

func TestMarcos171EstruturalSemScript(t *testing.T) {
	dir := t.TempDir()
	arq := filepath.Join(dir, "relatorio.md")
	req := acompanhamento.PedidoValidacaoRelatorio{Projeto: "orq", Ref: 171, Arquivo: arq, Papel: "planejamento", Rodada: 2}
	val := acompanhamento.ValidadorScriptRelatorio{}
	for _, tc := range []struct {
		texto string
		ok    bool
	}{
		{"Planejamento orq #171\nRodada: 2", true}, {"Planejamento orq #171\nRodada: 1", false}, {"Planejamento orq #1710\nRodada: 2", false}, {strings.Repeat("x", 2<<20+1), false},
	} {
		if err := os.WriteFile(arq, []byte(tc.texto), 0600); err != nil {
			t.Fatal(err)
		}
		v, err := val.Validar(context.Background(), req)
		if v.Valido != tc.ok || (tc.ok && (err != nil || v.ModificadoEm == "")) {
			t.Fatalf("validação %+v %v", v, err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arq, []byte("Planejamento orq #171\nRodada: 2"), 0600); err != nil {
		t.Fatal(err)
	}
	req.Arquivo = filepath.Join(link, "relatorio.md")
	if v, err := val.Validar(context.Background(), req); err != nil || v.Valido || !v.Existe {
		t.Fatal("seguiu link intermediário")
	}
	req.Raiz = link
	if v, err := val.Validar(context.Background(), req); err != nil || !v.Valido {
		t.Fatalf("raiz configurada: %+v %v", v, err)
	}
}

func TestMarcos171ReinicioProdutor(t *testing.T) {
	ctx := context.Background()
	st, coord, o, u, r, pr := prepararTentativaRevisaoR5(t)
	dir := t.TempDir()
	arq := filepath.Join(dir, "relatorio.md")
	texto := "SHA: " + sha40A + "\n" + relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")
	for _, corpo := range []string{texto, texto, texto + "\nversão alterada"} {
		if err := os.WriteFile(arq, []byte(corpo), 0600); err != nil {
			t.Fatal(err)
		}
		prod := acompanhamento.Produtor{St: st, Validador: acompanhamento.ValidadorScriptRelatorio{}}
		_, err := prod.ObservarAlvos(ctx, o.ID, []acompanhamento.AlvoObservacaoWorker{{OndaID: o.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, RelatorioPath: arq, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1}})
		if err != nil {
			t.Fatal(err)
		}
	}
	rel, err := st.ConsultarMetricas(ctx, &coord, central.FiltroMetricas{OndaID: o.ID})
	if err != nil || len(rel.Ciclos) != 1 {
		t.Fatalf("métricas %+v %v", rel, err)
	}
	ms := rel.Ciclos[0].TemposPorOnda[0].Marcos
	if len(ms) != 2 || ms[0].Tipo != "elegivel" || ms[1].Tipo != "revisao_fim" || ms[1].OrigemEm != nil || ms[1].ModificadoEm == nil {
		t.Fatalf("marcos %+v", ms)
	}
}

func TestMarcos171CicloPlanejamento(t *testing.T) {
	ctx := context.Background()
	st, c, o := novaStoreComOnda(t, "orq/171")
	u := refs.US{Projeto: "orq", Ref: 171}
	p, r := "planejamento", 2
	res, err := st.ReservarCapacidade(ctx, &c, central.PedidoReserva{OndaID: o.ID, US: &u, Classe: central.ClasseExecutor, Papel: p, Dono: c.Nome, ChaveIdempotente: "plan2", TTLMS: 900000})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AtualizarStatus(ctx, &c, u, central.MudancaStatus{Status: "plan", Papel: &p, Rodada: &r}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "orq", "TG-171", p, "r2")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "relatorio.md"), []byte("Planejamento orq #171\nRodada: 2\nResultado: concluído"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		prod := acompanhamento.Produtor{St: st, TrabalhoDir: dir, Validador: acompanhamento.ValidadorScriptRelatorio{}}
		if err := prod.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rel, err := st.ConsultarMetricas(ctx, &c, central.FiltroMetricas{OndaID: o.ID})
	if err != nil || len(rel.Ciclos) != 1 {
		t.Fatalf("métricas %+v %v", rel, err)
	}
	x := rel.Ciclos[0].TemposPorOnda[0]
	if x.Planejamento.EstimativaS == nil || x.Planejamento.Segundos != nil || len(x.Marcos) != 3 {
		t.Fatalf("reserva %d: %+v", res.ID, x)
	}
}

func TestR2Cabecalho171(t *testing.T) {
	dir := t.TempDir()
	nome := filepath.Join(dir, "relatorio.md")
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	texto := "# TG-171\nProjeto: orq\nPapel: implementacao\nRodada: 2\nBase: " + base + "\nSHA: " + head + "\n## Histórico\n- Rodada: 1\nSHA: " + base
	if err := os.WriteFile(nome, []byte(texto), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := (acompanhamento.ValidadorScriptRelatorio{}).Validar(context.Background(), acompanhamento.PedidoValidacaoRelatorio{Projeto: "orq", Ref: 171, Papel: "implementacao", Rodada: 2, Arquivo: nome})
	if err != nil || !v.Valido || v.SHAEncontrado != head {
		t.Fatalf("cabeçalho %+v %v", v, err)
	}
}

func TestR2Lote171(t *testing.T) {
	ctx := context.Background()
	st, c, o, u, r, pr := prepararTentativaRevisaoR5(t)
	dir := t.TempDir()
	arq := filepath.Join(dir, "valido.md")
	if err := os.WriteFile(arq, []byte("SHA: "+sha40A+"\n"+relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")), 0600); err != nil {
		t.Fatal(err)
	}
	a := acompanhamento.AlvoObservacaoWorker{OndaID: o.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, RelatorioPath: arq, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1}
	ruim := a
	ruim.RelatorioPath = filepath.Join(dir, "link")
	if err := os.Symlink(arq, ruim.RelatorioPath); err != nil {
		t.Fatal(err)
	}
	prod := acompanhamento.Produtor{St: st, TrabalhoDir: dir, Validador: acompanhamento.ValidadorScriptRelatorio{}}
	for _, hist := range []bool{true, false} {
		ruim.Historica = hist
		if _, err := prod.ObservarAlvos(ctx, o.ID, []acompanhamento.AlvoObservacaoWorker{ruim, a}); err != nil {
			t.Fatal(err)
		}
		feed, err := st.ConsultarAcompanhamento(ctx, &c, central.PedidoConsultaAcompanhamento{OndaID: o.ID})
		if err != nil {
			t.Fatal(err)
		}
		validas, invalidas := 0, 0
		for _, e := range feed.Eventos {
			switch e.Tipo {
			case central.TipoEventoRelatorioEntregue:
				validas++
			case central.TipoEventoRelatorioInvalido:
				invalidas++
			}
		}
		if validas != 1 || invalidas != map[bool]int{true: 0, false: 1}[hist] {
			t.Fatalf("histórica %v, válidas %d inválidas %d", hist, validas, invalidas)
		}
	}
}

type destinoVencida171 struct {
	*central.Store
	vencidas, historicas int
}

func (d *destinoVencida171) RegistrarObservacaoAcompanhamento(_ context.Context, o central.ObservacaoLocalAcompanhamento) (central.EventoAcompanhamento, bool, error) {
	if !o.Evidencia.SomenteMetrica {
		return central.EventoAcompanhamento{}, false, &output.Error{Code: central.CodigoReservaNaoAtiva}
	}
	if o.EstadoLocal != nil {
		panic("observação histórica com estado operacional")
	}
	d.historicas++
	return central.EventoAcompanhamento{}, true, nil
}

func (d *destinoVencida171) RegistrarEntregaVencida(_ context.Context, o central.ObservacaoLocalAcompanhamento) error {
	if o.Evidencia.SomenteMetrica || o.EstadoLocal == nil {
		panic("entrega operacional sem estado")
	}
	d.vencidas++
	return nil
}

func TestVencida171(t *testing.T) {
	st, _, o, u, r, _ := prepararTentativaRevisaoR5(t)
	for _, tc := range []struct {
		mtime    string
		metricas int
	}{{r.CriadaEm, 1}, {r.VenceEm, 1}, {"2099-01-01T00:00:00Z", 0}, {"", 0}} {
		dest := &destinoVencida171{Store: st}
		val := &fakeValidadorRel{res: acompanhamento.ResultadoValidacaoRelatorio{Existe: true, Valido: true, ModificadoEm: tc.mtime}}
		prod := acompanhamento.Produtor{St: dest, Validador: val}
		_, err := prod.ObservarAlvos(t.Context(), o.ID, []acompanhamento.AlvoObservacaoWorker{{OndaID: o.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, DespachoID: 1, VenceEm: r.VenceEm, RelatorioPath: "relatorio.md"}})
		if err != nil || dest.vencidas != 1 || dest.historicas != tc.metricas {
			t.Fatalf("mtime %q: vencidas=%d históricas=%d erro=%v", tc.mtime, dest.vencidas, dest.historicas, err)
		}
	}
}
