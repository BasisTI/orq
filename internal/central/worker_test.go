package central_test

import (
	"context"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func TestWorkerSessaoCicloDeVidaEObservabilidade(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, err := st.GarantirUsuario(ctx, "u-ana", "Ana")
	if err != nil {
		t.Fatalf("GarantirUsuario ana: %v", err)
	}
	bia, err := st.GarantirUsuario(ctx, "u-bia", "Bia")
	if err != nil {
		t.Fatalf("GarantirUsuario bia: %v", err)
	}
	ctxAna := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "maq-ana", Hostname: "host-ana"})
	ctxBia := central.ComMaquina(central.ComUsuario(ctx, bia), central.MaquinaLocal{Chave: "maq-bia", Hostname: "host-bia"})

	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-w"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda worker",
		US:     []refs.US{{Projeto: "orq", Ref: 192}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}

	t0 := time.Date(2026, 12, 31, 22, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return t0 }

	reg, err := st.RegistrarWorker(ctxAna, central.WorkerRegistro{
		OndaID:   onda.ID,
		Nome:     "tg-192_exec",
		Backend:  central.BackendWorkerHC,
		IDNativo: "t7",
		CoreID:   "core-1",
		Estado:   "idle",
		Harness:  "codex",
		Modelo:   "gpt-6.1-sol",
		Esforco:  "medium",
		Papel:    "implementacao",
		Alias:    "impl-sol",
		Familia:  "gpt",
		US:       "TG-192",
		Rodada:   1,
		Rotulo:   "Executor TG-192",
		Tab:      "workers",
		Cwd:      "/tmp/wt",
	})
	if err != nil {
		t.Fatalf("RegistrarWorker: %v", err)
	}
	if !reg.Ativo || reg.IDNativo != "t7" || reg.Modelo != "gpt-6.1-sol" || reg.IniciadoEm == "" {
		t.Fatalf("registro inesperado: %+v", reg)
	}

	// Isolamento por dono: Bia não enxerga worker de Ana.
	wBia, err := st.ConsultarWorkerAtivo(ctxBia, central.FiltroWorkerAtivo{Nome: "tg-192_exec"})
	if err != nil {
		t.Fatalf("ConsultarWorkerAtivo (bia): %v", err)
	}
	if wBia != nil {
		t.Fatalf("Bia não deveria ver worker de Ana: %+v", wBia)
	}

	// B1/S3: máquina nova (sem registro no banco) da própria Ana não pode enxergar nem listar worker de outra máquina.
	ctxAnaNovaMaq := central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "maq-ana-nova", Hostname: "host-ana-2"})
	wNova, err := st.ConsultarWorkerAtivo(ctxAnaNovaMaq, central.FiltroWorkerAtivo{Nome: "tg-192_exec"})
	if err != nil || wNova != nil {
		t.Fatalf("máquina sem registro não deveria ler worker de outra máquina: w=%+v err=%v", wNova, err)
	}
	listaNova, err := st.ListarWorkersAtivos(ctxAnaNovaMaq, central.FiltroWorkers{})
	if err != nil || len(listaNova) != 0 {
		t.Fatalf("máquina sem registro não deveria listar workers de outra máquina: len=%d err=%v", len(listaNova), err)
	}

	// M1: múltiplas atualizações de estado idle preservam o primeiro ocioso_desde.
	tIdle1 := t0.Add(10 * time.Second).Format(time.RFC3339)
	tIdle2 := t0.Add(30 * time.Second).Format(time.RFC3339)
	if w1, err := st.AtualizarWorker(ctxAna, central.WorkerAtualizacao{
		OndaID: onda.ID, Nome: "tg-192_exec", Estado: "idle", Evento: "estado", OciosoDesde: tIdle1,
	}); err != nil || w1.OciosoDesde != tIdle1 {
		t.Fatalf("primeiro ocioso_desde inesperado: %+v err=%v", w1, err)
	}
	if w2, err := st.AtualizarWorker(ctxAna, central.WorkerAtualizacao{
		OndaID: onda.ID, Nome: "tg-192_exec", Estado: "idle", Evento: "estado", OciosoDesde: tIdle2,
	}); err != nil || w2.OciosoDesde != tIdle1 {
		t.Fatalf("segundo idle deveria preservar %s, veio %q err=%v", tIdle1, w2.OciosoDesde, err)
	}

	// Consulta ativa por Ana.
	wAna, err := st.ConsultarWorkerAtivo(ctxAna, central.FiltroWorkerAtivo{Nome: "tg-192_exec", OndaID: onda.ID})
	if err != nil || wAna == nil || wAna.IDNativo != "t7" || wAna.Backend != central.BackendWorkerHC {
		t.Fatalf("ConsultarWorkerAtivo (ana): w=%+v err=%v", wAna, err)
	}

	// Atualização de envio e encerramento com cálculo de duração.
	t1 := t0.Add(45 * time.Second)
	st.Now = func() time.Time { return t1 }
	if _, err := st.AtualizarWorker(ctxAna, central.WorkerAtualizacao{
		OndaID:        onda.ID,
		Nome:          "tg-192_exec",
		Estado:        "working",
		Evento:        "enviar",
		UltimoEnvioEm: t1.Format(time.RFC3339),
		DuracaoMs:     120,
		Sinal:         "entregue",
	}); err != nil {
		t.Fatalf("AtualizarWorker enviar: %v", err)
	}

	t2 := t0.Add(2 * time.Minute)
	st.Now = func() time.Time { return t2 }
	inativo := false
	fechado, err := st.AtualizarWorker(ctxAna, central.WorkerAtualizacao{
		OndaID:      onda.ID,
		Nome:        "tg-192_exec",
		Estado:      "done",
		Ativo:       &inativo,
		Evento:      "fechar",
		EncerradoEm: t2.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("AtualizarWorker fechar: %v", err)
	}
	if fechado.Ativo || fechado.EncerradoEm == "" || fechado.DuracaoMs != 120000 {
		t.Fatalf("fechamento inesperado: %+v", fechado)
	}

	// Após fechar, não aparece mais em ConsultarWorkerAtivo nem ListarWorkersAtivos.
	apos, err := st.ConsultarWorkerAtivo(ctxAna, central.FiltroWorkerAtivo{Nome: "tg-192_exec"})
	if err != nil || apos != nil {
		t.Fatalf("worker fechado ainda retornado como ativo: %+v err=%v", apos, err)
	}
	lista, err := st.ListarWorkersAtivos(ctxAna, central.FiltroWorkers{OndaID: onda.ID})
	if err != nil || len(lista) != 0 {
		t.Fatalf("esperava 0 workers ativos, veio %d err=%v", len(lista), err)
	}
}
