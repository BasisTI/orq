package acompanhamento_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// ============================================================================
// Regressões permanentes R5 (S2, B6, menor da captura)
// ============================================================================

type forjaT14Stub struct {
	estado string
	sha    string
	draft  bool
	err    error
}

func (f *forjaT14Stub) ConsultarPR(_ context.Context, prURL string) (despacho.EstadoPRForja, error) {
	if f.err != nil {
		return despacho.EstadoPRForja{}, f.err
	}
	est := f.estado
	if est == "" {
		est = "open"
	}
	sha := f.sha
	if sha == "" {
		sha = sha40A
	}
	return despacho.EstadoPRForja{
		PRURL: prURL, HeadSHA: sha, BaseBranch: "main", Draft: f.draft,
		Estado: est, CIVerde: true, CISHA: sha, ObservadoEm: time.Now().UTC().Format(time.RFC3339),
	}, nil
}
func (f *forjaT14Stub) TirarDraft(context.Context, string, string) error { return nil }

func contratoRevisaoR5(ondaID int64, u refs.US) central.ContratoDespacho {
	execFam := "gemini"
	return central.ContratoDespacho{
		VersaoContrato: "1.0",
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:" + strings.Repeat("a", 64),
		Status:         "selecionado",
		Acao:           "selecionar",
		Onda:           fmt.Sprint(ondaID),
		Projeto:        u.Projeto,
		US:             u.Chave(),
		Papel:          "revisao",
		Rodada:         1,
		Base:           "main",
		SHA:            sha40A,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo: "mr-pronta",
		},
		ExecutorFamilia:  &execFam,
		ExecutorFamilias: []string{"gemini"},
		Escolhido: &central.ModeloContrato{
			Alias: "revisao-padrao", Harness: "codex", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt",
		},
	}
}

func scriptValidadorR5(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "validar.py")
	body := `#!/usr/bin/env python3
import json, re, sys, pathlib, os
args = sys.argv[1:]
def arg(f):
    return args[args.index(f)+1] if f in args else ""
p = arg("--arquivo")
txt = pathlib.Path(p).read_text(encoding="utf-8") if p and pathlib.Path(p).exists() else ""
sha_esp = arg("--sha")
pr_esp = arg("--pr")
rod_esp = int(arg("--rodada") or "0")
m_rod = re.search(r"(?im)^\s*Rodada:\s*(\d+)", txt)
rod = int(m_rod.group(1)) if m_rod else 0
m_sha = re.search(r"\b([0-9a-fA-F]{40})\b", txt)
sha = m_sha.group(1).lower() if m_sha else ""
m_pr = re.search(r"https?://[^\s|)>]+/(?:pull|merge_requests)/\d+", txt)
pr = m_pr.group(0) if m_pr else ""
valido, motivo = True, "ok"
if rod_esp and rod != rod_esp:
    valido, motivo = False, "rodada_divergente"
elif sha_esp and sha.lower() != sha_esp.lower():
    valido, motivo = False, "sha_divergente"
elif pr_esp and pr.lower() != pr_esp.lower():
    valido, motivo = False, "pr_divergente"
` + extra + `
print(json.dumps({"valido": valido, "motivo": motivo, "sha_encontrado": sha, "rodada_encontrada": rod, "pr_encontrada": pr}))
sys.exit(0 if valido else 1)
`
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("escrever validador: %v", err)
	}
	return path
}

// prepararTentativaRevisaoR5 cria onda/US/MR, reserva ativa de revisão e contrato vinculado,
// suficientes para exercitar o caminho passivo (#149) e a transição de devolução (#148).
func prepararTentativaRevisaoR5(t *testing.T) (*central.Store, central.Coordenador, central.Onda, refs.US, central.Reserva, string) {
	t.Helper()
	ctx := context.Background()
	st, coord, onda := novaStoreComOnda(t, "orq/201")
	u := refs.US{Projeto: "orq", Ref: 201}
	pr := "https://github.com/BasisTI/orq/pull/801"
	if _, _, err := st.AdicionarMR(ctx, &coord, u, pr); err != nil {
		t.Fatalf("AdicionarMR: %v", err)
	}
	if err := st.GravarMR(ctx, pr, central.ValorMR{Estado: "aberta", SHA: sha40A}, nil); err != nil {
		t.Fatalf("GravarMR: %v", err)
	}
	res, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "r5-rev", TTLMS: 900000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade: %v", err)
	}
	c := contratoRevisaoR5(onda.ID, u)
	if _, err := st.RegistrarDespacho(ctx, &coord, res.ID, c, central.AlvoDespacho{
		Onda: fmt.Sprint(onda.ID), Projeto: "orq", US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha40A, AteOnda: "mr-pronta",
	}); err != nil {
		t.Fatalf("RegistrarDespacho: %v", err)
	}
	return st, coord, onda, u, res, pr
}

func relatorioRevisaoR5(pr, linhaVeredito, contagem string) string {
	return fmt.Sprintf("# Revisão orq/201\nRodada: 1\n%s\n- Achados: %s\n| orq | %s | %s |\n", linhaVeredito, contagem, pr, sha40A)
}

// S2 — Relatório real de devolução ("Veredito: com achados", serio=1) passa pelo extrator
// compartilhado, chega ao feed como devolvida com as contagens e é aplicado pela transição da
// #148 com o mesmo veredito/contagens (sem cortar para "com" e sem aprovação indevida).
func TestRegressaoR5_S2_DevolucaoChegaEAplicadaNaTransicao148(t *testing.T) {
	ctx := context.Background()
	st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
	script := scriptValidadorR5(t, "")

	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	if err := os.WriteFile(rel, []byte(relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")), 0o600); err != nil {
		t.Fatalf("escrever relatório: %v", err)
	}

	// 1. Extrator compartilhado e adaptador passivo entregam o mesmo parecer canônico.
	parecer := central.ExtrairParecerRevisao(relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0"))
	if parecer.Erro != "" || parecer.Veredito != "devolvida" || parecer.Achados == nil || parecer.Achados.Serio != 1 {
		t.Fatalf("S2: extrator compartilhado incorreto: %+v", parecer)
	}
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}
	prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
		RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
	}}); err != nil {
		t.Fatalf("S2: observação passiva: %v", err)
	}
	feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	var entregue *central.EventoAcompanhamento
	for i := range feed.Eventos {
		ev := feed.Eventos[i]
		if ev.Tipo == central.TipoEventoRelatorioEntregue {
			entregue = &ev
			if ev.Evidencia["relatorio_veredito"] != "devolvida" {
				t.Fatalf("S2: feed deveria trazer devolvida, veio %v", ev.Evidencia)
			}
			if ev.Evidencia["achados_serios"] != float64(1) || ev.Evidencia["achados_bloqueantes"] != float64(0) {
				t.Fatalf("S2: contagens do feed divergentes: %v", ev.Evidencia)
			}
		}
	}
	if entregue == nil {
		t.Fatalf("S2: relatorio_entregue ausente do feed: %+v", feed.Eventos)
	}

	// 2. Transição da #148 consome exatamente esse relatório e aplica devolvida com serio=1.
	ad := despacho.Adaptadores{
		Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
		Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
	}
	tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, OndaNome: onda.Nome, Rodada: 1, OrigemEtapa: "revisao",
		PRURL: pr, SHA: sha40A, VersaoEntrega: 1, RelatorioArquivo: rel,
		ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		AgenteProdutor: "tg-201_revisor", PaneProdutor: "w1:p9",
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		ModoAutonomo: false,
	})
	if err != nil {
		t.Fatalf("S2: transição de devolução falhou: %v", err)
	}
	if tr.Relatorio.Veredito != "devolvida" || tr.Relatorio.Achados == nil || tr.Relatorio.Achados.Serio != 1 {
		t.Fatalf("S2: transição não preservou veredito/contagens: %+v", tr.Relatorio)
	}
	if tr.Transicao.Veredito != "devolvida" {
		t.Fatalf("S2: veredito gravado na transição divergiu: %+v", tr.Transicao)
	}
	if tr.EstadoFinal != central.TransicaoAguardandoSucessor {
		t.Fatalf("S2: devolução deveria seguir para aguardando_correcao, veio %s motivo=%s", tr.EstadoFinal, tr.Motivo)
	}
	_, us, err := st.LocalizarUS(ctx, &coord, u)
	if err != nil {
		t.Fatalf("LocalizarUS: %v", err)
	}
	if len(us.Revisoes) != 1 || us.Revisoes[0].Resultado != "devolvida" || us.Revisoes[0].Achados == nil || us.Revisoes[0].Achados.Serio != 1 {
		t.Fatalf("S2: revisão aplicada diverge do parecer: %+v", us.Revisoes)
	}
	rec, _ := st.ConsultarRecorrencia(ctx, &coord, central.FiltroRecorrencia{US: &u})
	if len(rec.PRsAprovadas) != 0 {
		t.Fatalf("S2: devolução não pode aprovar PR: %+v", rec.PRsAprovadas)
	}
	// Controle negativo: parecer truncado/ambíguo é recusado pela transição sem crédito.
	for _, inv := range []string{"Veredito: com\nResultado: aprovada", "Veredito: aprovada\nVeredito: devolvida", "Veredito: aprovada\n- Achados: bloqueante=1, serio=0, menor=0"} {
		relInv := filepath.Join(dir, fmt.Sprintf("invalido-%d.md", time.Now().UnixNano()))
		if err := os.WriteFile(relInv, []byte(relatorioRevisaoR5(pr, inv, "bloqueante=0, serio=0, menor=0")), 0o600); err != nil {
			t.Fatalf("escrever inválido: %v", err)
		}
		_, errInv := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
			US: u, OndaID: onda.ID, Rodada: 2, OrigemEtapa: "revisao", PRURL: pr, SHA: sha40A,
			VersaoEntrega: 1, RelatorioArquivo: relInv,
			ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
			ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
		})
		if errInv == nil {
			t.Fatalf("S2: parecer inválido %q deveria ser recusado", inv)
		}
	}
	_ = json.Valid(nil)
}

// B6 — Um resultado vigente por tentativa: substituição do arquivo após a entrega vira
// relatorio_invalido (sem segunda recomendação), replay idêntico é idempotente, e a transição
// recusa aplicar um parecer diferente do vigente sem creditar revisão/aprovação.
func TestRegressaoR5_B6_ResultadoVigentePorTentativaSubstituicaoEReplay(t *testing.T) {
	ctx := context.Background()
	st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
	script := scriptValidadorR5(t, "")
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}

	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	devTxt := relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")
	aprovTxt := relatorioRevisaoR5(pr, "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")
	if err := os.WriteFile(rel, []byte(devTxt), 0o600); err != nil {
		t.Fatalf("escrever devolução: %v", err)
	}
	alvo := acompanhamento.AlvoObservacaoWorker{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
		RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
	}
	prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo}); err != nil {
		t.Fatalf("B6: observação inicial: %v", err)
	}
	// Replay idêntico de bytes não duplica evento.
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo}); err != nil {
		t.Fatalf("B6: replay idêntico: %v", err)
	}
	// Substitui o arquivo pela aprovação na mesma tentativa (mesma reserva/geração/versão/PR/SHA).
	if err := os.WriteFile(rel, []byte(aprovTxt), 0o600); err != nil {
		t.Fatalf("escrever aprovação: %v", err)
	}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo}); err != nil {
		t.Fatalf("B6: observação após substituição: %v", err)
	}
	feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	entregues, invalidos := 0, 0
	for _, ev := range feed.Eventos {
		switch ev.Tipo {
		case central.TipoEventoRelatorioEntregue:
			entregues++
			if ev.Evidencia["relatorio_veredito"] != "devolvida" || ev.Evidencia["achados_serios"] != float64(1) {
				t.Fatalf("B6: entrega vigente mudou após substituição: %+v", ev)
			}
		case central.TipoEventoRelatorioInvalido:
			if ev.Evidencia["motivo_codigo"] == central.MotivoResultadoDivergenteTentativa {
				invalidos++
				if ev.AcaoPossivel != central.AcaoInspecionarRelatorioInv {
					t.Fatalf("B6: substituição não pode sugerir transição: %+v", ev)
				}
			}
		}
	}
	if entregues != 1 || invalidos != 1 {
		t.Fatalf("B6: esperava 1 entrega vigente e 1 inválido por substituição, veio entregues=%d invalidos=%d eventos=%+v", entregues, invalidos, feed.Eventos)
	}
	// Replay dos bytes originais continua idempotente e não cria outro evento.
	if err := os.WriteFile(rel, []byte(devTxt), 0o600); err != nil {
		t.Fatalf("restaurar devolução: %v", err)
	}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{alvo}); err != nil {
		t.Fatalf("B6: replay dos bytes originais: %v", err)
	}
	feed2, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	if len(feed2.Eventos) != len(feed.Eventos) {
		t.Fatalf("B6: replay dos bytes originais não pode criar evento novo: antes=%d depois=%d", len(feed.Eventos), len(feed2.Eventos))
	}

	// Transição com o arquivo substituído (aprovação) é recusada pelo resultado vigente (devolução).
	ad := despacho.Adaptadores{
		Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
		Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
	}
	if err := os.WriteFile(rel, []byte(aprovTxt), 0o600); err != nil {
		t.Fatalf("substituir para transição: %v", err)
	}
	_, errTr := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: pr, SHA: sha40A,
		VersaoEntrega: 1, RelatorioArquivo: rel,
		ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
	})
	if errTr == nil || output.AsError(errTr).Code != central.CodigoRelatorioDivergeVigente {
		t.Fatalf("B6: transição com parecer substituído deveria falhar com %s, veio: %v", central.CodigoRelatorioDivergeVigente, errTr)
	}
	_, us, _ := st.LocalizarUS(ctx, &coord, u)
	if len(us.Revisoes) != 0 {
		t.Fatalf("B6: parecer substituído não pode creditar revisão: %+v", us.Revisoes)
	}
	rec, _ := st.ConsultarRecorrencia(ctx, &coord, central.FiltroRecorrencia{US: &u})
	if len(rec.PRsAprovadas) != 0 {
		t.Fatalf("B6: parecer substituído não pode aprovar PR: %+v", rec.PRsAprovadas)
	}

	// Transição com o resultado vigente restaurado aplica a devolução corretamente.
	if err := os.WriteFile(rel, []byte(devTxt), 0o600); err != nil {
		t.Fatalf("restaurar devolução para transição: %v", err)
	}
	tr, err := despacho.ExecutarTransicao(ctx, st, &coord, ad, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: pr, SHA: sha40A,
		VersaoEntrega: 1, RelatorioArquivo: rel,
		ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
	})
	if err != nil || tr.Transicao.Veredito != "devolvida" {
		t.Fatalf("B6: transição com resultado vigente deveria aplicar devolvida: %+v err=%v", tr, err)
	}
}

// B6 — Sem despacho e sem sessão/pane esperados: a releitura de identidade no Herdr após a
// leitura do relatório continua obrigatória (troca s1->s2 no intervalo bloqueia a entrega) e
// reserva liberada/expirada nunca aceita nova entrega.
func TestRegressaoR5_B6_IdentidadeSemEsperadoEReservaAtiva(t *testing.T) {
	ctx := context.Background()
	st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
	script := scriptValidadorR5(t, "")
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}
	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	devTxt := relatorioRevisaoR5(pr, "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")
	if err := os.WriteFile(rel, []byte(devTxt), 0o600); err != nil {
		t.Fatalf("escrever relatório: %v", err)
	}
	// Sem SessaoEsperada/PaneEsperado; Herdr troca de sessão entre a 1ª e a 2ª leitura.
	herdr := &fakeHerdrObs{estados: []acompanhamento.LeituraEstadoAgente{
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s1"},
		{Estado: "done", PaneID: "w1:p9", SessaoID: "s2"},
	}}
	prod := acompanhamento.Produtor{St: st, Validador: val, Herdr: herdr}
	if _, err := prod.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
		RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
	}}); err != nil {
		t.Fatalf("ObservarAlvos: %v", err)
	}
	if len(herdr.estados) != 1 || herdr.estados[0].SessaoID != "s2" {
		t.Fatalf("B6: releitura obrigatória de identidade não aconteceu; restaram %+v", herdr.estados)
	}
	feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
	for _, ev := range feed.Eventos {
		if ev.Tipo == central.TipoEventoRelatorioEntregue || ev.AcaoPossivel == central.AcaoExecutarTransicao {
			t.Fatalf("B6: troca de sessão entre leituras não pode sugerir transição: %+v", ev)
		}
	}

	// Reserva liberada: nem entrega nova nem replay podem gerar decisão.
	if _, err := st.LiberarReserva(ctx, &coord, central.PedidoLiberacao{ID: res.ID, Geracao: res.Geracao, Dono: coord.Nome}); err != nil {
		t.Fatalf("LiberarReserva: %v", err)
	}
	prod2 := acompanhamento.Produtor{St: st, Validador: val, Herdr: &fakeHerdrObs{}}
	novo := relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")
	if err := os.WriteFile(rel, []byte(novo), 0o600); err != nil {
		t.Fatalf("escrever novo relatório: %v", err)
	}
	_, err := prod2.ObservarAlvos(ctx, onda.ID, []acompanhamento.AlvoObservacaoWorker{{
		OndaID: onda.ID, US: u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res.ID, ReservaGeracao: res.Geracao, Agente: "tg-201_revisor",
		RelatorioPath: rel, SHAEsperado: sha40A, PREsperada: pr, VersaoEntrega: 1,
	}})
	if err == nil || output.AsError(err).Code != central.CodigoReservaNaoAtiva {
		t.Fatalf("B6: reserva liberada deveria retornar %s, veio %v", central.CodigoReservaNaoAtiva, err)
	}
	// Reserva expirada (mesmo ainda marcada ativa no banco) também não aceita entrega.
	res2, err := st.ReservarCapacidade(ctx, &coord, central.PedidoReserva{
		OndaID: onda.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coord.Nome, ChaveIdempotente: "r5-rev-exp", TTLMS: 5000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade 2: %v", err)
	}
	agora := time.Now().UTC()
	st.Now = func() time.Time { return agora.Add(2 * time.Hour) }
	_, _, err = st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
		OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
		ReservaID: res2.ID, ReservaGeracao: res2.Geracao, Tipo: central.TipoEventoRelatorioEntregue,
		Evidencia: central.EvidenciaObservacaoLocal{
			RelatorioHash: hashHex("expirada"), RelatorioPapel: "revisao", RelatorioVeredito: "devolvida",
			AchadosBloqueantes: intPtrR5(0), AchadosSerios: intPtrR5(1), SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 1,
		},
	})
	if err == nil || output.AsError(err).Code != central.CodigoReservaNaoAtiva {
		t.Fatalf("B6: reserva expirada deveria retornar %s, veio %v", central.CodigoReservaNaoAtiva, err)
	}
}

// B6 — chaves de tentativa com despacho e sem despacho também recusam segunda entrega
// divergente na mesma tentativa (inclusive quando o hash muda).
func TestRegressaoR5_B6_DuplicacaoDivergenteComEDespacho(t *testing.T) {
	ctx := context.Background()
	for _, comDespacho := range []bool{true, false} {
		nome := "sem_despacho"
		if comDespacho {
			nome = "com_despacho"
		}
		t.Run(nome, func(t *testing.T) {
			st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
			c := contratoRevisaoR5(onda.ID, u)
			ctrl, err := st.RegistrarDespacho(ctx, &coord, res.ID, c, central.AlvoDespacho{
				Onda: fmt.Sprint(onda.ID), Projeto: "orq", US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha40A, AteOnda: "mr-pronta",
			})
			if err != nil {
				t.Fatalf("RegistrarDespacho: %v", err)
			}
			despID := int64(0)
			if comDespacho {
				ctrlID := ctrl.ID
				ini, err := st.IniciarDespachoExecucao(ctx, &coord, u, central.PedidoIniciarDespacho{
					Ciclo: nil, Rodada: 1, Papel: "revisao", Tentativa: 1,
					TitularExecucao: "titular-r5", ReservaID: res.ID, ReservaGeracao: res.Geracao,
					DespachoControleID: &ctrlID, VersaoEntrega: 1, PRURL: pr, SHA: sha40A,
					PoliticaHash: c.HashPolitica, EscopoContrato: "mr-pronta",
				})
				if err != nil {
					t.Fatalf("IniciarDespachoExecucao: %v", err)
				}
				despID = ini.Execucao.ID
			}
			z, um := 0, 1
			ev1, novo1, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoID: despID,
				SessaoID: "sess-r5",
				Tipo:     central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("r5-h1-" + nome), RelatorioPapel: "revisao", RelatorioVeredito: "devolvida",
					AchadosBloqueantes: &z, AchadosSerios: &um, SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 1,
				},
			})
			if err != nil || !novo1 || ev1.Tipo != central.TipoEventoRelatorioEntregue {
				t.Fatalf("primeira entrega: %+v novo=%v err=%v", ev1, novo1, err)
			}
			ev2, novo2, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoID: despID,
				SessaoID: "sess-r5",
				Tipo:     central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("r5-h2-" + nome), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 1,
				},
			})
			if err != nil || !novo2 || ev2.Tipo != central.TipoEventoRelatorioInvalido || ev2.Evidencia["motivo_codigo"] != central.MotivoResultadoDivergenteTentativa {
				t.Fatalf("segunda entrega divergente deveria virar relatorio_invalido: ev=%+v novo=%v err=%v", ev2, novo2, err)
			}
			// Replay da entrega divergente não duplica o aviso de inspeção.
			ev2b, novo2b, err := st.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID: onda.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao",
				ReservaID: res.ID, ReservaGeracao: res.Geracao, DespachoID: despID,
				SessaoID: "sess-r5",
				Tipo:     central.TipoEventoRelatorioEntregue,
				Evidencia: central.EvidenciaObservacaoLocal{
					RelatorioHash: hashHex("r5-h2-" + nome), RelatorioPapel: "revisao", RelatorioVeredito: "aprovada",
					AchadosBloqueantes: &z, AchadosSerios: &z, SHAAlvo: sha40A, PRURL: pr, VersaoEntrega: 1,
				},
			})
			if err != nil || novo2b || ev2b.EventoUID != ev2.EventoUID {
				t.Fatalf("replay divergente deveria ser idempotente: ev=%+v novo=%v err=%v", ev2b, novo2b, err)
			}
			feed, _ := st.ConsultarAcompanhamento(ctx, &coord, central.PedidoConsultaAcompanhamento{OndaID: onda.ID})
			entregues := 0
			for _, ev := range feed.Eventos {
				if ev.Tipo == central.TipoEventoRelatorioEntregue {
					entregues++
					if ev.Evidencia["relatorio_veredito"] != "devolvida" {
						t.Fatalf("entrega vigente não pode ser substituída: %+v", ev)
					}
				}
			}
			if entregues != 1 {
				t.Fatalf("esperava uma única entrega vigente, veio %d: %+v", entregues, feed.Eventos)
			}
		})
	}
}

// Menor R4 — a captura do validador preserva a data do original: relatório antigo continua
// recusado pela antiguidade mesmo após a cópia imutável.
func TestRegressaoR5_MenorDataDaCapturaPreservada(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	script := scriptValidadorR5(t, `if arg("--inicio-epoch"):
    ini = float(arg("--inicio-epoch"))
    if os.path.getmtime(p) < ini:
        valido, motivo = False, "antigo"
`)
	rel := filepath.Join(dir, "relatorio.md")
	if err := os.WriteFile(rel, []byte(relatorioRevisaoR5("https://github.com/BasisTI/orq/pull/801", "Veredito: aprovada", "bloqueante=0, serio=0, menor=0")), 0o600); err != nil {
		t.Fatalf("escrever relatório: %v", err)
	}
	antigo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(rel, antigo, antigo); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	val := acompanhamento.ValidadorScriptRelatorio{PythonBin: "/usr/bin/python3", Script: script}
	vr, err := val.Validar(ctx, acompanhamento.PedidoValidacaoRelatorio{
		Arquivo: rel, SHAEsperado: sha40A, Rodada: 1, Papel: "revisao",
		PREsperada:  "https://github.com/BasisTI/orq/pull/801",
		InicioEpoch: time.Now().Unix() - 60,
	})
	if err != nil {
		t.Fatalf("Validar: %v", err)
	}
	if vr.Valido || vr.Motivo != "antigo" {
		t.Fatalf("menor R4: captura deveria preservar a data antiga e recusar, veio %+v", vr)
	}
}

func intPtrR5(v int) *int { return &v }

// B7 — Falhas de ferramentas, omissão de chamadas/eventos e parecer inválido não creditam
// revisão nem aprovação; os auditores independentes rejeitam diário com erro ou ocorrência
// omitida e multiconjunto de eventos divergente.
func TestRegressaoR5_B7_FalhasEOmissaoDeChamadasNaoCreditam(t *testing.T) {
	ctx := context.Background()

	// 1. Falha do validador: transição não avança, não grava revisão nem aprova PR.
	st, coord, onda, u, res, pr := prepararTentativaRevisaoR5(t)
	dir := t.TempDir()
	rel := filepath.Join(dir, "relatorio.md")
	if err := os.WriteFile(rel, []byte(relatorioRevisaoR5(pr, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")), 0o600); err != nil {
		t.Fatalf("escrever relatório: %v", err)
	}
	adFalhaVal := despacho.Adaptadores{
		Validador: despacho.ExecValidadorRelatorio{ScriptPath: "/usr/bin/python3"},
		Forja:     &forjaT14Stub{estado: "open", sha: sha40A, draft: true},
	}
	if _, err := despacho.ExecutarTransicao(ctx, st, &coord, adFalhaVal, despacho.OpcoesTransicao{
		US: u, OndaID: onda.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: pr, SHA: sha40A,
		VersaoEntrega: 1, RelatorioArquivo: rel,
		ReservaProdutoraID: &res.ID, ReservaProdutoraGeracao: &res.Geracao,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
	}); err == nil {
		t.Fatalf("B7 falha do validador deveria interromper a transição")
	}
	// 2. Falha da forja: validador real aprova o formato, mas erro da forja bloqueia sem crédito.
	st2, coord2, onda2, u2, res2, pr2 := prepararTentativaRevisaoR5(t)
	script := scriptValidadorR5(t, "")
	rel2 := filepath.Join(dir, "relatorio-forja.md")
	if err := os.WriteFile(rel2, []byte(relatorioRevisaoR5(pr2, "Veredito: com achados", "bloqueante=0, serio=1, menor=0")), 0o600); err != nil {
		t.Fatalf("escrever relatório 2: %v", err)
	}
	adFalhaForja := despacho.Adaptadores{
		Validador: despacho.ExecValidadorRelatorio{ScriptPath: script},
		Forja:     &forjaT14Stub{err: errors.New("forja indisponível (falha injetada)")},
	}
	if _, err := despacho.ExecutarTransicao(ctx, st2, &coord2, adFalhaForja, despacho.OpcoesTransicao{
		US: u2, OndaID: onda2.ID, Rodada: 1, OrigemEtapa: "revisao", PRURL: pr2, SHA: sha40A,
		VersaoEntrega: 1, RelatorioArquivo: rel2,
		ReservaProdutoraID: &res2.ID, ReservaProdutoraGeracao: &res2.Geracao,
		ModeloProdutor: "gpt-6.3-astra", EsforcoProdutor: "medium", FamiliaProdutor: "gpt",
	}); err == nil {
		t.Fatalf("B7 falha da forja deveria interromper a transição")
	}
	for _, par := range []struct {
		st    *central.Store
		coord central.Coordenador
		u     refs.US
	}{{st, coord, u}, {st2, coord2, u2}} {
		_, us, err := par.st.LocalizarUS(ctx, &par.coord, par.u)
		if err != nil {
			t.Fatalf("LocalizarUS: %v", err)
		}
		if len(us.Revisoes) != 0 {
			t.Fatalf("B7 falha não pode creditar revisão: %+v", us.Revisoes)
		}
		rec, _ := par.st.ConsultarRecorrencia(ctx, &par.coord, central.FiltroRecorrencia{US: &par.u})
		if len(rec.PRsAprovadas) != 0 {
			t.Fatalf("B7 falha não pode creditar aprovação: %+v", rec.PRsAprovadas)
		}
	}

	// 3. Auditor de eventos rejeita omissão, sobra e evento não confirmado.
	evRel := central.EventoAcompanhamento{
		EventoUID: "ev-1", Tipo: central.TipoEventoRelatorioEntregue, US: "orq/201",
		Evidencia: map[string]any{"relatorio_veredito": "aprovada", "pr_url": pr, "sha_alvo": sha40A},
	}
	esperado := []eventoEsperadoT14{{Tipo: central.TipoEventoRelatorioEntregue, US: "orq/201", Veredito: "aprovada", PR: pr, SHA: sha40A}}
	if err := auditarEventosT14(esperado, []central.EventoAcompanhamento{evRel}, map[string]bool{"ev-1": true}); err != nil {
		t.Fatalf("auditor válido: %v", err)
	}
	if err := auditarEventosT14(esperado, nil, map[string]bool{}); err == nil {
		t.Fatalf("B7 auditor de eventos deveria rejeitar omissão do evento esperado")
	}
	if err := auditarEventosT14(esperado, []central.EventoAcompanhamento{evRel}, map[string]bool{}); err == nil {
		t.Fatalf("B7 auditor de eventos deveria rejeitar evento produzido não confirmado")
	}
	extra := append([]eventoEsperadoT14(nil), esperado...)
	extra = append(extra, eventoEsperadoT14{Tipo: central.TipoEventoPendenciaRespondida, US: "orq/202"})
	if err := auditarEventosT14(extra, []central.EventoAcompanhamento{evRel}, map[string]bool{"ev-1": true}); err == nil {
		t.Fatalf("B7 auditor de eventos deveria rejeitar evento omitido/divergente")
	}

	// 4. Auditor do diário externo rejeita subprocesso com falha e ausência de serviço/US.
	dLinhas := []string{}
	for _, svc := range []string{"herdr", "forja", "git", "seletor", "validador"} {
		for _, us := range []string{"201", "202", "203"} {
			dLinhas = append(dLinhas, fmt.Sprintf(`{"servico":%q,"cmd":"%s chamada %s","exit":0}`, svc, svc, us))
		}
	}
	diarioPath := filepath.Join(dir, "diario.jsonl")
	if err := os.WriteFile(diarioPath, []byte(strings.Join(dLinhas, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("escrever diário: %v", err)
	}
	min := map[string]int{"herdr": 1, "forja": 1, "git": 1, "seletor": 1, "validador": 1}
	if _, err := auditarDiarioT14(diarioPath, min, []string{"201", "202", "203"}); err != nil {
		t.Fatalf("auditor de diário válido: %v", err)
	}
	// Omissão: remove a chamada do validador para 202.
	faltando := []string{}
	for _, ln := range dLinhas {
		if strings.Contains(ln, `"servico":"validador"`) && strings.Contains(ln, "202") {
			continue
		}
		faltando = append(faltando, ln)
	}
	diarioOmitido := filepath.Join(dir, "diario-omissao.jsonl")
	_ = os.WriteFile(diarioOmitido, []byte(strings.Join(faltando, "\n")+"\n"), 0o600)
	if _, err := auditarDiarioT14(diarioOmitido, min, []string{"201", "202", "203"}); err == nil {
		t.Fatalf("B7 auditor de diário deveria rejeitar omissão de chamada por serviço/US")
	}
	// Falha: um subprocesso com exit 7 invalida a medição.
	falhando := append(append([]string(nil), dLinhas[:len(dLinhas)-1]...), fmt.Sprintf(`{"servico":"herdr","cmd":"herdr 203","exit":7}`))
	diarioFalha := filepath.Join(dir, "diario-falha.jsonl")
	_ = os.WriteFile(diarioFalha, []byte(strings.Join(falhando, "\n")+"\n"), 0o600)
	if _, err := auditarDiarioT14(diarioFalha, min, []string{"201", "202", "203"}); err == nil {
		t.Fatalf("B7 auditor de diário deveria rejeitar subprocesso com falha")
	}
}
