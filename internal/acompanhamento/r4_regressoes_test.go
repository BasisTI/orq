package acompanhamento_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// ============================================================================
// Regressões permanentes R4 (S2, B6, B5, S1)
// ============================================================================

// S2 — Representação canônica compartilhada (`devolvida`) funciona ponta a ponta
// (extração -> ingestão na Store -> feed), rejeita `"Veredito: com"` mesmo com `"Resultado: aprovada"`,
// e protege contra troca/restauração do arquivo durante a execução do validador externo.
func TestRegressaoR4_S2_DevolvidaComAchadosECapturaImutavel(t *testing.T) {
	ctx := context.Background()
	st, coord, onda := novaStoreComOnda(t, "orq/201")
	u := refs.US{Projeto: "orq", Ref: 201}
	pr := "https://github.com/BasisTI/orq/pull/501"
	_, _, _ = st.AdicionarMR(ctx, &coord, u, pr)
	_ = st.GravarMR(ctx, pr, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil)
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "r4-s2", TTLMS: 900000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}

	tmpDir := t.TempDir()
	stubOK := filepath.Join(tmpDir, "validar.py")
	_ = os.WriteFile(stubOK, []byte(fmt.Sprintf(`import json, pathlib, re, sys
args = sys.argv[1:]
p = args[args.index("--arquivo")+1]
txt = pathlib.Path(p).read_text(encoding="utf-8")
m = re.search(r"(?im)^Rodada:\s*(\d+)", txt)
rod = int(m.group(1)) if m else 0
rod_esp = int(args[args.index("--rodada")+1]) if "--rodada" in args else 0
ok = (rod_esp == 0 or rod == rod_esp)
print(json.dumps({"valido": ok, "motivo": "ok" if ok else "rodada_divergente", "sha_encontrado": %q, "rodada_encontrada": rod}))
sys.exit(0 if ok else 1)
`, sha40A)), 0o755)
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: stubOK}

	// 1. Devolução com "Veredito: com achados" + serio=1 deve chegar ao feed como relatorio_entregue com "devolvida".
	relDev := filepath.Join(tmpDir, "devolvida.md")
	_ = os.WriteFile(relDev, []byte(fmt.Sprintf("# Rev\nRodada: 1\nVeredito: com achados\n- Achados: bloqueante=0, serio=1, menor=0\n| orq | %s | %s |\n", pr, sha40A)), 0o600)
	prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "ag",
		RelatorioPath: relDev, SHAEsperado: sha40A, PREsperada: pr,
	}}); err != nil {
		t.Fatalf("S2: ingestão de devolução 'com achados' falhou: %v", err)
	}
	feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	achouDev := false
	for _, ev := range feed.Eventos {
		if ev.Tipo == central.TipoEventoRelatorioEntregue && ev.Evidencia["relatorio_veredito"] == "devolvida" {
			achouDev = true
		}
	}
	if !achouDev {
		t.Fatalf("S2: devolução 'com achados' não chegou ao feed como devolvida: %+v", feed.Eventos)
	}

	// 2. "Veredito: com" seguido de "Resultado: aprovada" DEVE ser rejeitado (sem falso aceite).
	relTrunc := filepath.Join(tmpDir, "trunc.md")
	_ = os.WriteFile(relTrunc, []byte(fmt.Sprintf("# Rev\nRodada: 1\nVeredito: com\nResultado: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", pr, sha40A)), 0o600)
	vrTrunc, err := val.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: relTrunc, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao", PREsperada: pr})
	if err != nil || vrTrunc.Valido {
		t.Fatalf("S2: 'Veredito: com' + 'Resultado: aprovada' deveria ser recusado: %+v err=%v", vrTrunc, err)
	}

	// 3. Troca e restauração durante validação (TestExtraCaptura): arquivo com Rodada: 7 NÃO pode ser aceito
	//    mesmo que script tente trocar o arquivo original ou a cópia congelada.
	relRod7 := filepath.Join(tmpDir, "rod7.md")
	_ = os.WriteFile(relRod7, []byte(fmt.Sprintf("# Rev\nRodada: 7\nVeredito: aprovada\n- Achados: bloqueante=0, serio=0, menor=0\n| orq | %s | %s |\n", pr, sha40A)), 0o600)
	scriptTroca := filepath.Join(tmpDir, "troca.py")
	_ = os.WriteFile(scriptTroca, []byte(fmt.Sprintf(`import pathlib, subprocess, sys
p = pathlib.Path(sys.argv[sys.argv.index("--arquivo")+1])
orig = pathlib.Path(%q)
raw_orig = orig.read_bytes()
orig.write_bytes(raw_orig.replace(b"Rodada: 7", b"Rodada: 1"))
r = subprocess.run([sys.executable, %q] + sys.argv[1:])
orig.write_bytes(raw_orig)
sys.exit(r.returncode)
`, relRod7, stubOK)), 0o755)
	valTroca := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: scriptTroca}
	vrTroca, err := valTroca.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{Arquivo: relRod7, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao", PREsperada: pr})
	if err != nil || vrTroca.Valido {
		t.Fatalf("S2: captura imutável deveria rejeitar Rodada: 7 mesmo sob troca/restauração do original: %+v err=%v", vrTroca, err)
	}
}

// B6 — Divergência de sessão/pane no Herdr bloqueia recomendação de transição mesmo com relatório válido;
// omissão de PR/reserva/geração, rodada 77 ou versão 99 são recusadas pela Store.
func TestRegressaoR4_B6_DivergenciaSessaoBloqueiaEAutoridadeCompleta(t *testing.T) {
	ctx := context.Background()
	st, coord, onda := novaStoreComOnda(t, "orq/201")
	u := refs.US{Projeto: "orq", Ref: 201}
	pr := "https://github.com/BasisTI/orq/pull/801"
	_, _, _ = st.AdicionarMR(ctx, &coord, u, pr)
	_ = st.GravarMR(ctx, pr, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil)
	res, _ := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "r4-b6", TTLMS: 900000,
	})

	// 1. Produtor com sessão divergente no Herdr + relatório aprovado pronto -> NÃO emite relatorio_entregue!
	val := &fakeValidadorRel{res: acompanhamento.ResultadoValidacaoRelatorio{
		Existe: true, Valido: true, SHA256: hashHex("rel-ok"), SHAEncontrado: sha40A,
		RodadaEncontrada: 1, PRURL: pr, Veredito: "aprovada",
		AchadosBloqueantes: intPtrR4(0), AchadosSerios: intPtrR4(0),
	}}
	herdrDiv := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{{Estado: "done", PaneID: "w9:p99", SessaoID: "sess-outra", ChamadasHerdr: 1}},
	}
	prod := acompanhamento.Produtor{St: st, Herdr: herdrDiv, Validador: val}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
		PaneEsperado: "w1:p9", SessaoEsperada: "sess-esperada", RelatorioPath: "rel.md",
		SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
	}}); err != nil {
		t.Fatalf("ObservarAlvos divergente: %v", err)
	}
	feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	for _, ev := range feed.Eventos {
		if ev.Tipo == central.TipoEventoRelatorioEntregue || ev.AcaoPossivel == central.AcaoExecutarTransicao {
			t.Fatalf("B6: sessão/pane divergente não pode emitir relatorio_entregue nem executar_transicao: %+v", ev)
		}
	}

	// 2. Store recusa rodada 77 e versão 99 sem despacho correspondente.
	z := 0
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 77, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("rod77"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: pr,
		},
	}); err == nil || output.AsError(err).Code != "rodada_sem_despacho" {
		t.Fatalf("B6: rodada 77 sem despacho deveria retornar rodada_sem_despacho, veio: %v", err)
	}
	if _, _, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("ver99"), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
			AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 99,
		},
	}); err == nil || output.AsError(err).Code != "versao_entrega_sem_despacho" {
		t.Fatalf("B6: versao_entrega 99 sem despacho deveria retornar versao_entrega_sem_despacho, veio: %v", err)
	}
}

// B5 — Três consultas consecutivas `sumiu` em agente inferido sem existência anterior comprovada
// permanecem `estado_desconhecido` e NUNCA viram `pane_sumido` (TestExtraIncerto).
func TestRegressaoR4_B5_TresDesconhecidosPermanecemDesconhecidos(t *testing.T) {
	ctx := context.Background()
	srv := novoServidorTeste(t)
	coord, _ := srv.Cliente.RegistrarCoord(ctx, central.Registro{Nome: "r4-b5", Projeto: "orq", Pane: "w1:p1"})
	u := refs.US{Projeto: "orq", Ref: 149}
	onda, _ := srv.Cliente.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "r4b5", Titulo: "R4B5", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{u},
	})
	_, _ = srv.Cliente.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coord.Nome, ChaveIdempotente: "r4-b5-res", TTLMS: 900000,
	})
	herdr := &fakeHerdrObs{
		estados: []acompanhamento.LeituraEstadoAgente{
			{Estado: "sumiu", ChamadasHerdr: 1},
			{Estado: "sumiu", ChamadasHerdr: 1},
			{Estado: "sumiu", ChamadasHerdr: 1},
		},
	}
	prod := &acompanhamento.Produtor{St: srv.Cliente, Herdr: herdr}
	for i := 0; i < 3; i++ {
		if err := prod.Ciclo(ctx); err != nil {
			t.Fatalf("Ciclo %d: %v", i, err)
		}
	}
	r, _ := srv.Cliente.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID, Consumidor: "r4-b5"})
	if len(r.Eventos) == 0 {
		t.Fatalf("esperava evento estado_desconhecido")
	}
	for _, ev := range r.Eventos {
		if ev.Tipo == central.TipoEventoPaneSumido {
			t.Fatalf("B5: 3 consultas sumiu sem existência anterior nunca podem virar pane_sumido: %+v", r.Eventos)
		}
	}
}

// S1 — PID raiz ausente na amostra de `ps` retorna `raizes_ausentes` (-> estado_desconhecido, nunca worker_parado),
// e filho `node` direto conta como ativo (`com_filhos`, nunca descartado pelo nome).
func TestRegressaoR4_S1_RaizAusenteEFilhoNodeSemFalsoParado(t *testing.T) {
	ctx := context.Background()
	scriptWorkers := "/home/cedric/Projetos/Perso/Obsidian/assistente-ia/Assistente/.agents/skills/orquestrador/scripts/herdr-workers.sh"
	if _, err := os.Stat(scriptWorkers); err != nil {
		t.Skip("herdr-workers.sh não encontrado neste ambiente")
	}

	// 1. TestExtraRaiz: Herdr informa PID 100, mas `ps` só tem PID 130/131 -> raizes_ausentes -> estado_desconhecido.
	dRaiz := t.TempDir()
	_ = os.WriteFile(filepath.Join(dRaiz, "herdr"), []byte(`#!/bin/sh
case "$1 $2" in
"agent get") echo '{"result":{"agent":{"agent_status":"done","pane_id":"w1:p9","session_id":"s1"}}}';;
"pane process-info") if [ "$3" != "--pane" ]; then exit 2; fi; echo '{"result":{"process_info":{"foreground_processes":[{"pid":100}]}}}';;
*) exit 1;;
esac`), 0o700)
	_ = os.WriteFile(filepath.Join(dRaiz, "ps"), []byte("#!/bin/sh\nprintf '130 1 agy\\n131 130 go\\n'\n"), 0o700)
	t.Setenv("PATH", dRaiz+":/usr/bin:/bin")
	hRaiz := acompanhamento.AdaptadorHerdrScript{Script: scriptWorkers, HerdrBin: filepath.Join(dRaiz, "herdr")}
	filRaiz, err := hRaiz.Filhos(ctx, "ag")
	if err != nil || filRaiz.Status != "raizes_ausentes" {
		t.Fatalf("S1 TestExtraRaiz: esperava raizes_ausentes, veio %+v err=%v", filRaiz, err)
	}
	st1, c1, o1 := novaStoreComOnda(t, "orq/149")
	now := time.Now().UTC()
	u := refs.US{Projeto: "orq", Ref: 149}
	p1 := acompanhamento.Produtor{St: st1, Herdr: hRaiz, Config: acompanhamento.ConfigProdutor{ParadoS: time.Second}, Now: func() time.Time { return now }}
	for range 2 {
		_, _ = p1.ObservarAlvos(ctx, o1.ID, []acompanhamento.AlvoObservacaoWorker{{OndaID: o1.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "implementacao", Agente: "ag", PaneEsperado: "w1:p9", SessaoEsperada: "s1"}})
		now = now.Add(2 * time.Second)
	}
	r1, _ := st1.ConsultarAcompanhamento(ctx, &c1, central.PedidoConsultaAcompanhamento{OndaID: o1.ID})
	for _, ev := range r1.Eventos {
		if ev.Tipo == central.TipoEventoWorkerParado {
			t.Fatalf("S1 TestExtraRaiz: raiz ausente em ps nunca pode virar worker_parado: %+v", ev)
		}
	}

	// 2. TestExtraNo: filho direto `node` sob PID 100 -> com_filhos (nunca descartado pelo nome!).
	dNo := t.TempDir()
	_ = os.WriteFile(filepath.Join(dNo, "herdr"), []byte(`#!/bin/sh
case "$1 $2" in
"agent get") echo '{"result":{"agent":{"agent_status":"done","pane_id":"w1:p9","session_id":"s1"}}}';;
"pane process-info") if [ "$3" != "--pane" ]; then exit 2; fi; echo '{"result":{"process_info":{"foreground_processes":[{"pid":100}]}}}';;
*) exit 1;;
esac`), 0o700)
	_ = os.WriteFile(filepath.Join(dNo, "ps"), []byte("#!/bin/sh\nprintf '100 1 agy\\n101 100 node\\n'\n"), 0o700)
	t.Setenv("PATH", dNo+":/usr/bin:/bin")
	hNo := acompanhamento.AdaptadorHerdrScript{Script: scriptWorkers, HerdrBin: filepath.Join(dNo, "herdr")}
	filNo, err := hNo.Filhos(ctx, "ag")
	if err != nil || filNo.Status != "com_filhos" || filNo.QtdFilhos < 1 {
		t.Fatalf("S1 TestExtraNo: filho node deveria ser classificado como com_filhos, veio %+v err=%v", filNo, err)
	}
	st2, c2, o2 := novaStoreComOnda(t, "orq/149")
	p2 := acompanhamento.Produtor{St: st2, Herdr: hNo, Config: acompanhamento.ConfigProdutor{ParadoS: time.Second}, Now: func() time.Time { return now }}
	for range 2 {
		_, _ = p2.ObservarAlvos(ctx, o2.ID, []acompanhamento.AlvoObservacaoWorker{{OndaID: o2.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "implementacao", Agente: "ag", PaneEsperado: "w1:p9", SessaoEsperada: "s1"}})
		now = now.Add(2 * time.Second)
	}
	r2, _ := st2.ConsultarAcompanhamento(ctx, &c2, central.PedidoConsultaAcompanhamento{OndaID: o2.ID})
	if len(r2.Eventos) != 0 {
		t.Fatalf("S1 TestExtraNo: filho node ativo não pode gerar worker_parado: %+v", r2.Eventos)
	}
	_ = strings.TrimSpace("")
	_ = json.Valid(nil)
	_ = exec.ErrNotFound
}

func intPtrR4(v int) *int { return &v }
