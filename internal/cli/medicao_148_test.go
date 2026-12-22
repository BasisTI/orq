package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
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
		return fmt.Errorf("recorte divergente do cenário esperado")
	}
	if l.PapelInicial != esp.PapelInicial {
		return fmt.Errorf("papel inicial divergente (%q != %q)", l.PapelInicial, esp.PapelInicial)
	}
	if len(l.Fases) != len(esp.Fases) {
		return fmt.Errorf("quantidade de fases divergente")
	}
	for i := range esp.Fases {
		if l.Fases[i] != esp.Fases[i] {
			return fmt.Errorf("fase[%d] divergente (%q != %q)", i, l.Fases[i], esp.Fases[i])
		}
	}
	if l.PRURL != esp.PRURL || l.SHA != esp.SHA {
		return fmt.Errorf("PR/SHA divergente do cenário esperado")
	}
	if l.FamiliaExecutor == l.FamiliaRevisor {
		return fmt.Errorf("violação de independência de família (%s == %s)", l.FamiliaExecutor, l.FamiliaRevisor)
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

// TestMedicao148C5CenarioEquivalenteEControlesNegativos comprova o Critério 5 / C5:
//   - captura chamadas e caracteres reais pela Store (#146) nas fases suportadas (`despacho`, `revisao`)
//   - mede espera entre `relatorio_disponivel` e `revisao_inicio` confirmado (e lacuna sem início)
//   - valida controles negativos (variar fase/papel num lado e nos dois lados, duplicar evento,
//     retirar evidência e aceitar controle inválido -> todos recusados mesmo com totais melhores)
//   - separa evidência sintética de coleta operacional (sem certificar metas conjuntas 50%/30%).
func TestMedicao148C5CenarioEquivalenteEControlesNegativos(t *testing.T) {
	banco := pgteste.Novo(t)
	ctx := context.Background()
	cli, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatalf("central.Open: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	coord, err := cli.RegistrarCoord(ctx, central.Registro{Nome: "coord-med-148", Pane: "wA:p1"})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 148}
	ondaBase, err := cli.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "med-base-148", Titulo: "Base pré-148", Ate: "mr-pronta", US: []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda base: %v", err)
	}

	// Registra eventos reais na Store usando fases suportadas (despacho, revisao) para base e candidato.
	shBase := sessHash148("sess-base-148")
	shCand := sessHash148("sess-cand-148")
	t0 := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	proj := u.Projeto
	refNum := u.Ref
	ciclo := 1
	rod := 1
	subOrq := "orq"

	fazerEvento := func(sh, chave, fase string, chars int64, offsetS int) central.EventoConsumoFerramenta {
		ini := t0.Add(time.Duration(offsetS) * time.Second).Format("2006-01-02T15:04:05.000000000Z")
		fim := t0.Add(time.Duration(offsetS+1) * time.Second).Format("2006-01-02T15:04:05.000000000Z")
		dur := int64(1000)
		return central.EventoConsumoFerramenta{
			Projeto:          &proj,
			Ref:              &refNum,
			Ciclo:            &ciclo,
			Rodada:           &rod,
			SessaoHash:       sh,
			ChaveEvento:      sessHash148(chave),
			Harness:          "agy",
			Origem:           "coordenador",
			Fase:             fase,
			Papel:            "coordenador",
			Ferramenta:       "shell",
			Subferramenta:    &subOrq,
			InicioEm:         &ini,
			FimEm:            &fim,
			DuracaoMS:        &dur,
			Resultado:        "ok",
			ComandosEscritos: 1,
			CharsResposta:    &chars,
		}
	}

	// Base pré-#148: 10 chamadas fragmentadas (despacho + revisão), 18.000 chars.
	var evBase []central.EventoConsumoFerramenta
	for i := 1; i <= 6; i++ {
		evBase = append(evBase, fazerEvento(shBase, fmt.Sprintf("b-d-%d", i), "despacho", 2000, i*2))
	}
	for i := 1; i <= 4; i++ {
		evBase = append(evBase, fazerEvento(shBase, fmt.Sprintf("b-r-%d", i), "revisao", 1500, 20+i*2))
	}
	resBase, err := cli.RegistrarConsumo(ctx, &coord, ondaBase.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase})
	if err != nil || resBase.Inseridos != 10 {
		t.Fatalf("RegistrarConsumo base: %+v err=%v", resBase, err)
	}
	// Duplicação do mesmo evento (controle negativo de replay) não pode inflar contagem!
	resDup, err := cli.RegistrarConsumo(ctx, &coord, ondaBase.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase[:1]})
	if err != nil || resDup.Duplicados != 1 || resDup.Inseridos != 0 {
		t.Fatalf("esperava 1 duplicado e 0 inseridos no replay, veio %+v err=%v", resDup, err)
	}

	// Candidato #148 em outra US/onda equivalente: 3 chamadas consolidadas (plano + executar + transicao), 4.500 chars.
	u2 := refs.US{Projeto: "orq", Ref: 149}
	ondaCand, err := cli.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "med-cand-148", Titulo: "Candidato 148", Ate: "mr-pronta", US: []refs.US{u2},
	})
	if err != nil {
		t.Fatalf("CriarOnda cand: %v", err)
	}
	ref2 := u2.Ref
	evCand := []central.EventoConsumoFerramenta{
		fazerEvento(shCand, "c-d-1", "despacho", 1500, 2),
		fazerEvento(shCand, "c-d-2", "despacho", 1500, 4),
		fazerEvento(shCand, "c-r-1", "revisao", 1500, 10),
	}
	for i := range evCand {
		evCand[i].Ref = &ref2
	}
	resCand, err := cli.RegistrarConsumo(ctx, &coord, ondaCand.ID, central.LoteConsumo{Harness: "agy", Eventos: evCand})
	if err != nil || resCand.Inseridos != 3 {
		t.Fatalf("RegistrarConsumo cand: %+v err=%v", resCand, err)
	}

	relBase, err := cli.ConsultarConsumo(ctx, &coord, central.FiltroConsumo{OndaID: ondaBase.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo base: %v", err)
	}
	relCand, err := cli.ConsultarConsumo(ctx, &coord, central.FiltroConsumo{OndaID: ondaCand.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo cand: %v", err)
	}

	esp := cenarioEsperado148{
		US: "orq/148", Ciclo: 1, PapelInicial: "implementacao",
		Fases: []string{"despacho", "revisao"}, Rodadas: 1, AutorizacaoAte: "mr-pronta",
		PRURL: "https://github.com/BasisTI/orq/pull/88", SHA: "1111111111111111111111111111111111111111",
		FamiliaExecutor: "gemini", FamiliaRevisor: "gpt", ExigeEvidencia: true, AceitaInvalido: false,
	}
	dispBase := t0.Add(15 * time.Second)
	revIniBase := t0.Add(75 * time.Second) // 60s de espera na base
	dispCand := t0.Add(6 * time.Second)
	revIniCand := t0.Add(8 * time.Second) // 2s na transição consolidada

	ladoB := ladoMedicao148{
		US: esp.US, Ciclo: 1, PapelInicial: "implementacao", Fases: []string{"despacho", "revisao"},
		Rodadas: 1, AutorizacaoAte: "mr-pronta", PRURL: esp.PRURL, SHA: esp.SHA,
		FamiliaExecutor: "gemini", FamiliaRevisor: "gpt", EvidenciaPresente: true,
		RevisoesIndependentes: 1, RevisoesElegiveis: 1,
		ChamadasCoordenador:   relBase.Resumo.InvocacoesCoordenador,
		CharsRetorno:          *relBase.Resumo.CharsRespostaTotal,
		RelatorioDisponivelEm: &dispBase,
		RevisaoInicioEm:       &revIniBase,
	}
	ladoC := ladoMedicao148{
		US: esp.US, Ciclo: 1, PapelInicial: "implementacao", Fases: []string{"despacho", "revisao"},
		Rodadas: 1, AutorizacaoAte: "mr-pronta", PRURL: esp.PRURL, SHA: esp.SHA,
		FamiliaExecutor: "gemini", FamiliaRevisor: "gpt", EvidenciaPresente: true,
		TotalControlesInvalidos: 5, InvalidosAceitos: 0, Regressoes: 0,
		RevisoesIndependentes: 1, RevisoesElegiveis: 1,
		ChamadasCoordenador:   relCand.Resumo.InvocacoesCoordenador,
		CharsRetorno:          *relCand.Resumo.CharsRespostaTotal,
		RelatorioDisponivelEm: &dispCand,
		RevisaoInicioEm:       &revIniCand,
	}

	comp := compararMedicao148(esp, ladoB, ladoC)
	if comp.Status != "ok" || !comp.EvidenciaSintetica {
		t.Fatalf("comparação válida falhou: %+v", comp)
	}
	if comp.ReducaoChamadasPct == nil || *comp.ReducaoChamadasPct != 70 {
		t.Fatalf("redução chamadas esperada 70%%, veio %v", comp.ReducaoChamadasPct)
	}
	if comp.ReducaoCharsPct == nil || *comp.ReducaoCharsPct != 75 {
		t.Fatalf("redução chars esperada 75%%, veio %v", comp.ReducaoCharsPct)
	}
	if comp.EsperaBaseMS == nil || *comp.EsperaBaseMS != 60000 || comp.EsperaCandidatoMS == nil || *comp.EsperaCandidatoMS != 2000 {
		t.Fatalf("tempos entre etapas inesperados: base=%v cand=%v", comp.EsperaBaseMS, comp.EsperaCandidatoMS)
	}

	// Controles negativos obrigatórios (C5): todos devem ser recusados mesmo com totais melhores!
	// 1) Variar fase só no candidato.
	cFase1 := ladoC
	cFase1.Fases = []string{"despacho"}
	if r := compararMedicao148(esp, ladoB, cFase1); r.Status != "inconclusiva" {
		t.Fatalf("esperava inconclusiva ao variar fase no candidato: %+v", r)
	}
	// 2) Variar fase e papel NOS DOIS LADOS simultaneamente (contra cenário esperado independente!).
	bAmbos, cAmbos := ladoB, ladoC
	bAmbos.PapelInicial, cAmbos.PapelInicial = "planejamento", "planejamento"
	if r := compararMedicao148(esp, bAmbos, cAmbos); r.Status != "inconclusiva" {
		t.Fatalf("esperava inconclusiva ao alterar papel nos dois lados contra cenário esperado: %+v", r)
	}
	// 3) Retirar evidência.
	cSemEv := ladoC
	cSemEv.EvidenciaPresente = false
	if r := compararMedicao148(esp, ladoB, cSemEv); r.Status != "inconclusiva" {
		t.Fatalf("esperava inconclusiva sem evidência: %+v", r)
	}
	// 4) Aceitar caso inválido do conjunto de controle.
	cInv := ladoC
	cInv.InvalidosAceitos = 1
	if r := compararMedicao148(esp, ladoB, cInv); r.Status != "inconclusiva" {
		t.Fatalf("esperava inconclusiva com controle inválido aceito: %+v", r)
	}
	// 5) Lacuna de início de revisão (sem inicio confirmado) deve reportar EsperaCandidatoMS == nil.
	cSemIni := ladoC
	cSemIni.RevisaoInicioEm = nil
	if r := compararMedicao148(esp, ladoB, cSemIni); r.EsperaCandidatoMS != nil {
		t.Fatalf("esperava espera nil (lacuna aberta) sem revisão iniciada, veio %v", *r.EsperaCandidatoMS)
	}
}
