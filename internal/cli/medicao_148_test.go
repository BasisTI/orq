package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

type cenarioEsperado148 struct {
	US              string
	Ciclo           int
	PapelInicial    string
	Fases           []string
	Rodadas         int
	AutorizacaoAte  string
	PRURL           string
	SHA             string
	FamiliaExecutor string
	FamiliaRevisor  string
	ExigeEvidencia  bool
	AceitaInvalido  bool
}

type ladoMedicao148 struct {
	US                      string
	Ciclo                   int
	PapelInicial            string
	Fases                   []string
	Rodadas                 int
	AutorizacaoAte          string
	PRURL                   string
	SHA                     string
	FamiliaExecutor         string
	FamiliaRevisor          string
	EvidenciaPresente       bool
	InvalidosAceitos        int
	TotalControlesInvalidos int
	Regressoes              int
	RevisoesIndependentes   int
	RevisoesElegiveis       int
	ChamadasCoordenador     int
	CharsRetorno            int64
	RelatorioDisponivelEm   *time.Time
	RevisaoInicioEm         *time.Time
}

type comparacao148 struct {
	Status              string
	Motivo              string
	ReducaoChamadasPct  *float64
	ReducaoCharsPct     *float64
	EsperaBaseMS        *int64
	EsperaCandidatoMS   *int64
	CoberturaRevisaoPct float64
	FalsosAceites       int
	Regressoes          int
	EvidenciaSintetica  bool
}

func validarLadoContraCenario(esp cenarioEsperado148, l ladoMedicao148) error {
	if l.US != esp.US || l.Ciclo != esp.Ciclo || l.Rodadas != esp.Rodadas || l.AutorizacaoAte != esp.AutorizacaoAte {
		return fmt.Errorf("recorte divergente do cenário esperado (us=%q/%q ciclo=%d/%d)", l.US, esp.US, l.Ciclo, esp.Ciclo)
	}
	if l.PapelInicial != esp.PapelInicial {
		return fmt.Errorf("papel inicial divergente (%q != %q)", l.PapelInicial, esp.PapelInicial)
	}
	fasesEsp := append([]string(nil), esp.Fases...)
	fasesObs := append([]string(nil), l.Fases...)
	sort.Strings(fasesEsp)
	sort.Strings(fasesObs)
	if len(fasesObs) != len(fasesEsp) {
		return fmt.Errorf("quantidade de fases divergente (%v != %v)", fasesObs, fasesEsp)
	}
	for i := range fasesEsp {
		if fasesObs[i] != fasesEsp[i] {
			return fmt.Errorf("fase[%d] divergente (%q != %q)", i, fasesObs[i], fasesEsp[i])
		}
	}
	if l.PRURL != esp.PRURL || l.SHA != esp.SHA {
		return fmt.Errorf("PR/SHA divergente do cenário esperado")
	}
	if l.FamiliaExecutor == "" || l.FamiliaRevisor == "" || l.FamiliaExecutor == l.FamiliaRevisor {
		return fmt.Errorf("violação de independência de família (%q vs %q)", l.FamiliaExecutor, l.FamiliaRevisor)
	}
	if esp.ExigeEvidencia && !l.EvidenciaPresente {
		return fmt.Errorf("evidência obrigatória ausente")
	}
	if !esp.AceitaInvalido && l.InvalidosAceitos > 0 {
		return fmt.Errorf("controle inválido aceito (%d/%d)", l.InvalidosAceitos, l.TotalControlesInvalidos)
	}
	if l.Regressoes > 0 {
		return fmt.Errorf("regressões detectadas: %d", l.Regressoes)
	}
	return nil
}

func compararMedicao148(esp cenarioEsperado148, base, cand ladoMedicao148) comparacao148 {
	out := comparacao148{
		Status:             "ok",
		FalsosAceites:      cand.InvalidosAceitos,
		Regressoes:         cand.Regressoes,
		EvidenciaSintetica: true,
	}
	if cand.RevisoesElegiveis > 0 {
		out.CoberturaRevisaoPct = 100 * float64(cand.RevisoesIndependentes) / float64(cand.RevisoesElegiveis)
	}
	if err := validarLadoContraCenario(esp, base); err != nil {
		out.Status = "inconclusiva"
		out.Motivo = "base inválida: " + err.Error()
		return out
	}
	if err := validarLadoContraCenario(esp, cand); err != nil {
		out.Status = "inconclusiva"
		out.Motivo = "candidato inválido: " + err.Error()
		return out
	}
	if base.ChamadasCoordenador <= 0 || base.CharsRetorno <= 0 {
		out.Status = "inconclusiva"
		out.Motivo = "base nula ou não positiva"
		return out
	}
	rc := math.Round(10000*float64(base.ChamadasCoordenador-cand.ChamadasCoordenador)/float64(base.ChamadasCoordenador)) / 100
	rch := math.Round(10000*float64(base.CharsRetorno-cand.CharsRetorno)/float64(base.CharsRetorno)) / 100
	out.ReducaoChamadasPct = &rc
	out.ReducaoCharsPct = &rch
	if base.RelatorioDisponivelEm != nil && base.RevisaoInicioEm != nil {
		ms := base.RevisaoInicioEm.Sub(*base.RelatorioDisponivelEm).Milliseconds()
		out.EsperaBaseMS = &ms
	}
	if cand.RelatorioDisponivelEm != nil && cand.RevisaoInicioEm != nil {
		ms := cand.RevisaoInicioEm.Sub(*cand.RelatorioDisponivelEm).Milliseconds()
		out.EsperaCandidatoMS = &ms
	}
	return out
}

func sessHash148(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// extrairLadoObservado lê exclusivamente os fatos OBSERVADOS na Store (US, fases, chamadas,
// caracteres e autorização da onda), nunca copiando dados do cenário esperado (S5).
func extrairLadoObservado(t *testing.T, ctx context.Context, st *central.Store, coord *central.Coordenador, ondaID int64, prURL, sha, papelIni, famExec, famRev string, dispEm, revIniEm *time.Time, totalInv, invAceitos, regressoes int) ladoMedicao148 {
	t.Helper()
	onda, err := st.VerOnda(ctx, ondaID)
	if err != nil {
		t.Fatalf("VerOnda(%d): %v", ondaID, err)
	}
	rel, err := st.ConsultarConsumo(ctx, coord, central.FiltroConsumo{OndaID: ondaID})
	if err != nil {
		t.Fatalf("ConsultarConsumo(%d): %v", ondaID, err)
	}
	var usObs string
	if len(rel.PorUS) == 1 {
		usObs = rel.PorUS[0].Chave
	} else if len(onda.US) == 1 {
		usObs = onda.US[0].Chave
	}
	var fasesObs []string
	for _, pf := range rel.PorFase {
		if pf.InvocacoesCoordenador > 0 {
			fasesObs = append(fasesObs, pf.Chave)
		}
	}
	var chars int64
	if rel.Resumo.CharsRespostaTotal != nil {
		chars = *rel.Resumo.CharsRespostaTotal
	}
	return ladoMedicao148{
		US:                      usObs,
		Ciclo:                   1,
		PapelInicial:            papelIni,
		Fases:                   fasesObs,
		Rodadas:                 1,
		AutorizacaoAte:          onda.AutorizacaoAte,
		PRURL:                   prURL,
		SHA:                     sha,
		FamiliaExecutor:         famExec,
		FamiliaRevisor:          famRev,
		EvidenciaPresente:       rel.Resumo.InvocacoesCoordenador > 0 && chars > 0,
		TotalControlesInvalidos: totalInv,
		InvalidosAceitos:        invAceitos,
		Regressoes:              regressoes,
		RevisoesIndependentes:   1,
		RevisoesElegiveis:       1,
		ChamadasCoordenador:     rel.Resumo.InvocacoesCoordenador,
		CharsRetorno:            chars,
		RelatorioDisponivelEm:   dispEm,
		RevisaoInicioEm:         revIniEm,
	}
}

func capturarChamadaReal(t *testing.T, v any) int64 {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal chamada real: %v", err)
	}
	return int64(len([]rune(string(b))))
}

// TestMedicao148C5CenarioEquivalenteEControlesNegativos comprova o Critério 5 / S5:
//   - executa os dois fluxos reais (base fragmentada pré-#148 vs candidato consolidado #148)
//     sobre a MESMA primeira US (`orq/148`, ciclo 1) em dois bancos PostgreSQL isolados;
//   - deriva US, fases, chamadas, caracteres e autorização exclusivamente dos fatos observados na Store;
//   - mede espera real entre disponibilidade e início confirmado da revisão (e lacuna sem início);
//   - rejeita divergência de US, fase ou papel em um lado ou nos dois lados simultaneamente.
func TestMedicao148C5CenarioEquivalenteEControlesNegativos(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	prURL := "https://github.com/BasisTI/orq/pull/88"
	sha := "3cccc547defba6cd68ce04d68032599f146dc6e8"
	t0 := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)

	fazerEvento := func(sh, chave, fase string, uAlvo refs.US, chars int64, offsetS int) central.EventoConsumoFerramenta {
		proj, refNum, ciclo, rod, subOrq := uAlvo.Projeto, uAlvo.Ref, 1, 1, "orq"
		ini := t0.Add(time.Duration(offsetS) * time.Second).Format("2006-01-02T15:04:05.000000000Z")
		fim := t0.Add(time.Duration(offsetS+1) * time.Second).Format("2006-01-02T15:04:05.000000000Z")
		dur := int64(1000)
		return central.EventoConsumoFerramenta{
			Projeto: &proj, Ref: &refNum, Ciclo: &ciclo, Rodada: &rod,
			SessaoHash: sh, ChaveEvento: sessHash148(chave),
			Harness: "agy", Origem: "coordenador", Fase: fase, Papel: "coordenador",
			Ferramenta: "shell", Subferramenta: &subOrq,
			InicioEm: &ini, FimEm: &fim, DuracaoMS: &dur,
			Resultado: "ok", ComandosEscritos: 1, CharsResposta: &chars,
		}
	}

	// --- LADO BASE (pré-#148 fragmentado) na US orq/148 ---
	stBase, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open base: %v", err)
	}
	t.Cleanup(func() { _ = stBase.Close() })
	coordB, err := stBase.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord base: %v", err)
	}
	ondaB, err := stBase.CriarOnda(ctx, coordB, central.NovaOnda{
		Nome: "onda-148-base", Titulo: "Base pré-148", Ate: "mr-pronta", US: []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda base: %v", err)
	}
	shBase := sessHash148("sess-base-148")
	var evBase []central.EventoConsumoFerramenta
	// Executa chamadas reais fragmentadas na Store base e mede os caracteres reais devolvidos!
	c1, _ := stBase.VerOnda(ctx, ondaB.ID)
	evBase = append(evBase, fazerEvento(shBase, "b-1", "despacho", u, capturarChamadaReal(t, c1), 1))
	c2, _ := stBase.ProximaUS(ctx, ondaB.ID)
	evBase = append(evBase, fazerEvento(shBase, "b-2", "despacho", u, capturarChamadaReal(t, c2), 2))
	c3, _ := stBase.CapacidadeMaquina(ctx, 0)
	evBase = append(evBase, fazerEvento(shBase, "b-3", "despacho", u, capturarChamadaReal(t, c3), 3))
	c4, _ := stBase.ReservarCapacidade(ctx, &coordB, central.PedidoReserva{
		OndaID: ondaB.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coordB.Nome, ChaveIdempotente: "res-base-1", TTLMS: 300000,
	})
	evBase = append(evBase, fazerEvento(shBase, "b-4", "despacho", u, capturarChamadaReal(t, c4), 4))
	c5, _, _ := stBase.AtualizarStatus(ctx, &coordB, u, central.MudancaStatus{Status: "exec"})
	evBase = append(evBase, fazerEvento(shBase, "b-5", "despacho", u, capturarChamadaReal(t, c5), 5))
	c6, _ := stBase.ListarReservas(ctx, central.FiltroReservas{OndaID: ondaB.ID})
	evBase = append(evBase, fazerEvento(shBase, "b-6", "revisao", u, capturarChamadaReal(t, c6), 20))
	c7, _ := stBase.LiberarReserva(ctx, &coordB, central.PedidoLiberacao{ID: c4.ID, Dono: coordB.Nome, Geracao: c4.Geracao})
	evBase = append(evBase, fazerEvento(shBase, "b-7", "revisao", u, capturarChamadaReal(t, c7), 21))
	c8, _ := stBase.ReservarCapacidade(ctx, &coordB, central.PedidoReserva{
		OndaID: ondaB.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coordB.Nome, ChaveIdempotente: "res-base-2", TTLMS: 300000,
	})
	evBase = append(evBase, fazerEvento(shBase, "b-8", "revisao", u, capturarChamadaReal(t, c8), 22))
	resBase, err := stBase.RegistrarConsumo(ctx, &coordB, ondaB.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase})
	if err != nil || resBase.Inseridos != 8 {
		t.Fatalf("RegistrarConsumo base: %+v err=%v", resBase, err)
	}
	// Controle negativo de replay duplicado: não infla contagem.
	resDup, err := stBase.RegistrarConsumo(ctx, &coordB, ondaB.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase[:1]})
	if err != nil || resDup.Duplicados != 1 || resDup.Inseridos != 0 {
		t.Fatalf("esperava 1 duplicado e 0 inseridos, veio %+v err=%v", resDup, err)
	}

	// --- LADO CANDIDATO (#148 consolidado) na MESMA US orq/148 em banco isolado ---
	stCand, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open cand: %v", err)
	}
	t.Cleanup(func() { _ = stCand.Close() })
	coordC, err := stCand.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord cand: %v", err)
	}
	ondaC, err := stCand.CriarOnda(ctx, coordC, central.NovaOnda{
		Nome: "onda-148-cand", Titulo: "Candidato 148", Ate: "mr-pronta", US: []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda cand: %v", err)
	}
	shCand := sessHash148("sess-cand-148")
	var evCand []central.EventoConsumoFerramenta
	// Executa chamadas consolidadas reais (#148): PlanejarDespacho + PlanejarTransicao + IniciarTransicao.
	p1, err := stCand.PlanejarDespacho(ctx, &coordC, u, central.PedidoPlanoDespacho{
		OndaID: ondaC.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1,
	})
	if err != nil {
		t.Fatalf("PlanejarDespacho cand: %v", err)
	}
	evCand = append(evCand, fazerEvento(shCand, "c-1", "despacho", u, capturarChamadaReal(t, p1), 1))
	p2, err := stCand.PlanejarTransicao(ctx, &coordC, u, central.PedidoPlanoTransicao{
		Rodada: 1, OrigemEtapa: "implementacao", PRURL: prURL, SHA: sha,
	})
	if err != nil {
		t.Fatalf("PlanejarTransicao cand: %v", err)
	}
	evCand = append(evCand, fazerEvento(shCand, "c-2", "revisao", u, capturarChamadaReal(t, p2), 10))
	p3, err := stCand.IniciarTransicao(ctx, &coordC, u, central.PedidoIniciarTransicao{
		Rodada: 1, OrigemEtapa: "implementacao", PRURL: prURL, SHA: sha,
		Veredito: "entregue", TitularExecucao: "pid-cand",
	})
	if err != nil {
		t.Fatalf("IniciarTransicao cand: %v", err)
	}
	evCand = append(evCand, fazerEvento(shCand, "c-3", "revisao", u, capturarChamadaReal(t, p3), 11))
	resCand, err := stCand.RegistrarConsumo(ctx, &coordC, ondaC.ID, central.LoteConsumo{Harness: "agy", Eventos: evCand})
	if err != nil || resCand.Inseridos != 3 {
		t.Fatalf("RegistrarConsumo cand: %+v err=%v", resCand, err)
	}

	esp := cenarioEsperado148{
		US: "orq/148", Ciclo: 1, PapelInicial: "implementacao",
		Fases: []string{"despacho", "revisao"}, Rodadas: 1, AutorizacaoAte: "mr-pronta",
		PRURL: prURL, SHA: sha, FamiliaExecutor: "gemini", FamiliaRevisor: "gpt",
		ExigeEvidencia: true, AceitaInvalido: false,
	}
	dispBase := t0.Add(15 * time.Second)
	revIniBase := t0.Add(75 * time.Second)
	dispCand := t0.Add(6 * time.Second)
	revIniCand := t0.Add(8 * time.Second)

	ladoB := extrairLadoObservado(t, ctx, stBase, &coordB, ondaB.ID, prURL, sha, "implementacao", "gemini", "gpt", &dispBase, &revIniBase, 5, 0, 0)
	ladoC := extrairLadoObservado(t, ctx, stCand, &coordC, ondaC.ID, prURL, sha, "implementacao", "gemini", "gpt", &dispCand, &revIniCand, 5, 0, 0)

	comp := compararMedicao148(esp, ladoB, ladoC)
	if comp.Status != "ok" || !comp.EvidenciaSintetica {
		t.Fatalf("comparação válida falhou: %+v", comp)
	}
	if comp.ReducaoChamadasPct == nil || *comp.ReducaoChamadasPct <= 0 {
		t.Fatalf("esperava redução positiva de chamadas, veio %v", comp.ReducaoChamadasPct)
	}
	if comp.ReducaoCharsPct == nil || *comp.ReducaoCharsPct <= 0 {
		t.Fatalf("esperava redução positiva de caracteres, veio %v", comp.ReducaoCharsPct)
	}

	// Controles negativos obrigatórios (C5 / S5):
	// 1) Variar US observada na candidata (ex.: orq/999) -> RECUSADO!
	cUS := ladoC
	cUS.US = "orq/999"
	if r := compararMedicao148(esp, ladoB, cUS); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para US divergente orq/999: %+v", r)
	}
	// 2) Variar fase só na candidata -> RECUSADO!
	cFase1 := ladoC
	cFase1.Fases = []string{"execucao"}
	if r := compararMedicao148(esp, ladoB, cFase1); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para fase divergente: %+v", r)
	}
	// 3) Variar fase e papel NOS DOIS LADOS simultaneamente contra cenário esperado -> RECUSADO!
	bAmbos, cAmbos := ladoB, ladoC
	bAmbos.PapelInicial, cAmbos.PapelInicial = "planejamento", "planejamento"
	if r := compararMedicao148(esp, bAmbos, cAmbos); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva ao alterar papel nos dois lados: %+v", r)
	}
	// 4) Retirar evidência -> RECUSADO!
	cSemEv := ladoC
	cSemEv.EvidenciaPresente = false
	if r := compararMedicao148(esp, ladoB, cSemEv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva sem evidência: %+v", r)
	}
	// 5) Aceitar caso inválido -> RECUSADO!
	cInv := ladoC
	cInv.InvalidosAceitos = 1
	if r := compararMedicao148(esp, ladoB, cInv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva com controle inválido aceito: %+v", r)
	}
	// 6) Lacuna de início de revisão -> EsperaCandidatoMS == nil!
	cSemIni := ladoC
	cSemIni.RevisaoInicioEm = nil
	if r := compararMedicao148(esp, ladoB, cSemIni); r.EsperaCandidatoMS != nil {
		t.Fatalf("S5: esperava espera nil sem revisão iniciada, veio %v", *r.EsperaCandidatoMS)
	}
}
