package acompanhamento_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
)

func TestVigilanciaRelatorioTardio(t *testing.T) {
	ctx := context.Background()
	st, _, o, u, r, pr := prepararTentativaRevisaoR5(t)
	agora := st.Now().Add(16 * time.Minute)
	st.Now = func() time.Time { return agora }
	if err := st.GravarMR(ctx, pr, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil); err != nil {
		t.Fatal(err)
	}
	arquivo := filepath.Join(t.TempDir(), "relatorio.md")
	texto := relatorioRevisaoR5(pr, "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")
	if err := os.WriteFile(arquivo, []byte(texto), 0600); err != nil {
		t.Fatal(err)
	}
	prod := acompanhamento.Produtor{St: st, Validador: acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: scriptValidadorR5(t, "")}, Herdr: &fakeHerdrObs{}}
	for range 2 {
		_, err := prod.ObservarAlvos(ctx, o.ID, []acompanhamento.AlvoObservacaoWorker{{OndaID: o.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, Agente: "tg-201_revisor", RelatorioPath: arquivo, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AvaliarVigilancia(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	ds, err := st.ConsultarVigilancia(ctx, o.ID, &u)
	if err != nil || len(ds) != 1 || len(ds[0].Entregas) != 1 || !ds[0].Entregas[0].Vencida {
		t.Fatal(ds, err)
	}
}
