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
	DespachosObservados     int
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
	if l.DespachosObservados <= 0 {
		return fmt.Errorf("nenhum despacho observado no fluxo (despachos=%d)", l.DespachosObservados)
	}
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
		return fmt.Errorf("PR/SHA divergente do cenário esperado (%q/%q vs %q/%q)", l.PRURL, l.SHA, esp.PRURL, esp.SHA)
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
	if base.RelatorioDisponivelEm != nil && base.RevisaoInicioEm != nil {
		ms := base.RevisaoInicioEm.Sub(*base.RelatorioDisponivelEm).Milliseconds()
		out.EsperaBaseMS = &ms
	}
	if cand.RelatorioDisponivelEm != nil && cand.RevisaoInicioEm != nil {
		ms := cand.RevisaoInicioEm.Sub(*cand.RelatorioDisponivelEm).Milliseconds()
		out.EsperaCandidatoMS = &ms
	}
	if cand.RelatorioDisponivelEm == nil || cand.RevisaoInicioEm == nil || cand.RevisoesIndependentes < cand.RevisoesElegiveis {
		out.Status = "inconclusiva"
		out.Motivo = "lacuna_sem_inicio_revisao"
		return out
	}
	rc := math.Round(10000*float64(base.ChamadasCoordenador-cand.ChamadasCoordenador)/float64(base.ChamadasCoordenador)) / 100
	rch := math.Round(10000*float64(base.CharsRetorno-cand.CharsRetorno)/float64(base.CharsRetorno)) / 100
	out.ReducaoChamadasPct = &rc
	out.ReducaoCharsPct = &rch
	return out
}

func sessHash148(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseTS148(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t
	}
	return nil
}

// extrairLadoObservado lê EXCLUSIVAMENTE fatos observados na Store (ondas, consumo,
// despachos confirmados, transições e diário de telemetria), sem receber papel, famílias,
// PR, SHA ou instantes como argumentos pré-fabricados (S5).
// No lado candidato (modoCandidato=true), conta APENAS despachos com envio confirmado
// (Estado enviado/concluido e EnviadoEm != nil), NUNCA inferindo despacho a partir de reservas!
func extrairLadoObservado(t *testing.T, ctx context.Context, st *central.Store, coord *central.Coordenador, ondaID int64, u refs.US, modoCandidato bool, totalInv, invAceitos, regressoes int) ladoMedicao148 {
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

	// Deriva despachos confirmados, papel inicial e famílias exclusivamente dos registros da Store!
	var papelIni, famExec, famRev, prObs, shaObs string
	despachosObs := 0
	revConfirmadaNoEnvio := false
	desps, err := st.ConsultarDespachoExecucao(ctx, coord, central.FiltroDespachoExecucao{US: &u, Ciclo: 1})
	if err != nil {
		t.Fatalf("ConsultarDespachoExecucao: %v", err)
	}
	for _, d := range desps {
		if modoCandidato {
			if (d.Estado != central.DespachoEnviado && d.Estado != central.DespachoConcluido) || d.EnviadoEm == nil || *d.EnviadoEm == "" {
				continue
			}
		}
		despachosObs++
		if papelIni == "" {
			papelIni = d.Papel
		}
		if d.Papel == "implementacao" {
			if d.FamiliaObservada != nil && *d.FamiliaObservada != "" {
				famExec = *d.FamiliaObservada
			} else if d.FamiliaEsperada != nil {
				famExec = *d.FamiliaEsperada
			}
		}
		if d.Papel == "revisao" {
			revConfirmadaNoEnvio = true
			if d.FamiliaObservada != nil && *d.FamiliaObservada != "" {
				famRev = *d.FamiliaObservada
			} else if d.FamiliaEsperada != nil {
				famRev = *d.FamiliaEsperada
			}
		}
	}
	// Somente no lado base pré-#148 (que não possui despacho_execucao) lê reservas + despacho_validado.
	if !modoCandidato && despachosObs == 0 {
		reservas, rerr := st.ListarReservas(ctx, central.FiltroReservas{OndaID: ondaID})
		if rerr != nil {
			t.Fatalf("ListarReservas: %v", rerr)
		}
		for _, r := range reservas {
			despachosObs++
			if papelIni == "" && r.Papel != nil && *r.Papel != "" {
				papelIni = *r.Papel
			}
		}
		revConfirmadaNoEnvio = true
	}

	trans, err := st.ConsultarTransicaoExecucao(ctx, coord, central.FiltroTransicaoExecucao{US: &u, Ciclo: 1})
	if err != nil {
		t.Fatalf("ConsultarTransicaoExecucao: %v", err)
	}
	for _, tr := range trans {
		if prObs == "" && tr.PRURL != "" {
			prObs = tr.PRURL
		}
		if shaObs == "" && tr.SHA != "" {
			shaObs = tr.SHA
		}
	}

	// Lê diário da onda para extrair famílias de despacho_controle (lado base), PR/SHA e instantes de telemetria!
	diario, err := st.Diario(ctx, coord, central.FiltroDiario{OndaID: ondaID, Limite: 200})
	if err != nil {
		t.Fatalf("Diario(%d): %v", ondaID, err)
	}
	var dispEm, revIniEm *time.Time
	for _, ev := range diario {
		var m map[string]any
		if len(ev.Detalhe) > 0 {
			_ = json.Unmarshal(ev.Detalhe, &m)
		}
		switch ev.Tipo {
		case "us.despacho_validado":
			pap, _ := m["papel"].(string)
			fam, _ := m["familia"].(string)
			shaEv, _ := m["sha"].(string)
			if pap == "implementacao" && famExec == "" {
				famExec = fam
			}
			if pap == "revisao" && famRev == "" {
				famRev = fam
			}
			if shaObs == "" && shaEv != "" {
				shaObs = shaEv
			}
		case "mr.add":
			if prObs == "" {
				if urlEv, _ := m["url"].(string); urlEv != "" {
					prObs = urlEv
				}
			}
		case "us.telemetria":
			tipoTel, _ := m["tipo"].(string)
			origemEm, _ := m["origem_em"].(string)
			if tipoTel == "relatorio_disponivel" && dispEm == nil {
				dispEm = parseTS148(origemEm)
			}
			if tipoTel == "revisao_inicio" && revIniEm == nil {
				revIniEm = parseTS148(origemEm)
			}
		}
	}

	revElegiveis := 0
	if dispEm != nil {
		revElegiveis = 1
	}
	revIndep := 0
	if dispEm != nil && revIniEm != nil && revConfirmadaNoEnvio && famExec != "" && famRev != "" && famExec != famRev {
		revIndep = 1
	}

	return ladoMedicao148{
		US:                      usObs,
		Ciclo:                   1,
		PapelInicial:            papelIni,
		Fases:                   fasesObs,
		Rodadas:                 1,
		AutorizacaoAte:          onda.AutorizacaoAte,
		PRURL:                   prObs,
		SHA:                     shaObs,
		FamiliaExecutor:         famExec,
		FamiliaRevisor:          famRev,
		DespachosObservados:     despachosObs,
		EvidenciaPresente:       rel.Resumo.InvocacoesCoordenador > 0 && chars > 0,
		TotalControlesInvalidos: totalInv,
		InvalidosAceitos:        invAceitos,
		Regressoes:              regressoes,
		RevisoesIndependentes:   revIndep,
		RevisoesElegiveis:       revElegiveis,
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

func contratoMedicao148(u refs.US, papel, modelo, fam, sha string, excluidas []string) central.ContratoDespacho {
	return central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual,
		Politica:       "separacao-familias-v1",
		HashPolitica:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:         "selecionado",
		Acao:           "despachar",
		Onda:           "1",
		US:             u.Chave(),
		Projeto:        u.Projeto,
		Papel:          papel,
		Rodada:         1,
		Base:           "main",
		SHA:            sha,
		EscopoAutorizacao: &central.EscopoAutorizacao{
			Escopo:             "mr-pronta",
			AliasesAutorizados: []string{"implementacao-padrao", "revisao-padrao"},
			ModoAutonomo:       true,
		},
		Escolhido: &central.ModeloContrato{
			Alias:   papel + "-padrao",
			Harness: "agy",
			Modelo:  modelo,
			Familia: fam,
			Esforco: "medium",
		},
		ExecutorFamilias:              excluidas,
		BloqueiaApenasDespachoAfetado: true,
	}
}

// TestMedicao148C5CenarioEquivalenteEControlesNegativos comprova o Critério 5 / S5:
//   - executa ambos os fluxos completos (base fragmentada pré-#148 e candidato consolidado #148)
//     sobre a MESMA primeira US (`orq/148`, ciclo 1) até revisão independente confirmada;
//   - extrai todos os fatos (US, fases, papel, famílias, PR, SHA, chamadas, caracteres, instantes
//     e cobertura) exclusivamente dos registros/eventos reais da Store;
//   - rejeita divergência de US, fase, papel, zero despachos e lacuna sem início de revisão.
func TestMedicao148C5CenarioEquivalenteEControlesNegativos(t *testing.T) {
	ctx := context.Background()
	u := refs.US{Projeto: "orq", Ref: 148}
	prURL := "https://github.com/BasisTI/orq/pull/88"
	sha := "49c4d533a05a2467f398c27b02044c8a8247d589"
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

	// --- LADO BASE (pré-#148 fragmentado) na US orq/148 até revisão independente confirmada ---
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
	_, _ = stBase.RegistrarDespacho(ctx, &coordB, c4.ID, contratoMedicao148(u, "implementacao", "gemini-4-neon-medium", "gemini", "", nil), central.AlvoDespacho{
		Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1,
	})
	c5, _, _ := stBase.AtualizarStatus(ctx, &coordB, u, central.MudancaStatus{Status: "exec"})
	evBase = append(evBase, fazerEvento(shBase, "b-5", "despacho", u, capturarChamadaReal(t, c5), 5))
	_, _, _ = stBase.AdicionarMR(ctx, &coordB, u, prURL)
	dispBaseStr := t0.Add(15 * time.Second).Format(time.RFC3339)
	rod1, papImpl, papRev := 1, "implementacao", "revisao"
	_, _ = stBase.RegistrarTelemetria(ctx, &coordB, u, central.NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "base-disp-1", OrigemEm: &dispBaseStr, Rodada: &rod1, Papel: &papImpl,
	})
	c6, _ := stBase.ListarReservas(ctx, central.FiltroReservas{OndaID: ondaB.ID})
	evBase = append(evBase, fazerEvento(shBase, "b-6", "revisao", u, capturarChamadaReal(t, c6), 20))
	c7, _ := stBase.LiberarReserva(ctx, &coordB, central.PedidoLiberacao{ID: c4.ID, Dono: coordB.Nome, Geracao: c4.Geracao})
	evBase = append(evBase, fazerEvento(shBase, "b-7", "revisao", u, capturarChamadaReal(t, c7), 21))
	c8, _ := stBase.ReservarCapacidade(ctx, &coordB, central.PedidoReserva{
		OndaID: ondaB.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coordB.Nome, ChaveIdempotente: "res-base-2", TTLMS: 300000,
	})
	evBase = append(evBase, fazerEvento(shBase, "b-8", "revisao", u, capturarChamadaReal(t, c8), 22))
	_, _ = stBase.RegistrarDespacho(ctx, &coordB, c8.ID, contratoMedicao148(u, "revisao", "gpt-6.3-astra", "gpt", sha, []string{"gemini"}), central.AlvoDespacho{
		Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha,
	})
	revIniBaseStr := t0.Add(75 * time.Second).Format(time.RFC3339)
	_, _ = stBase.RegistrarTelemetria(ctx, &coordB, u, central.NovoEventoTelemetria{
		Tipo: "revisao_inicio", Chave: "base-rev-ini-1", OrigemEm: &revIniBaseStr, Rodada: &rod1, Papel: &papRev,
	})
	resBase, err := stBase.RegistrarConsumo(ctx, &coordB, ondaB.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase})
	if err != nil || resBase.Inseridos != 8 {
		t.Fatalf("RegistrarConsumo base: %+v err=%v", resBase, err)
	}
	resDup, err := stBase.RegistrarConsumo(ctx, &coordB, ondaB.ID, central.LoteConsumo{Harness: "agy", Eventos: evBase[:1]})
	if err != nil || resDup.Duplicados != 1 || resDup.Inseridos != 0 {
		t.Fatalf("esperava 1 duplicado e 0 inseridos, veio %+v err=%v", resDup, err)
	}

	// --- LADO CANDIDATO (#148 consolidado) na MESMA US orq/148 até revisão independente confirmada ---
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
	// 1) Despacho consolidado de implementação
	resCExec, err := stCand.ReservarCapacidade(ctx, &coordC, central.PedidoReserva{
		OndaID: ondaC.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coordC.Nome, ChaveIdempotente: "res-cand-exec", TTLMS: 300000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade cand exec: %v", err)
	}
	cExecContrato := contratoMedicao148(u, "implementacao", "gemini-4-neon-medium", "gemini", "", nil)
	ctrlCExec, err := stCand.RegistrarDespacho(ctx, &coordC, resCExec.ID, cExecContrato, central.AlvoDespacho{
		Projeto: u.Projeto, US: u.Chave(), Papel: "implementacao", Rodada: 1,
	})
	if err != nil {
		t.Fatalf("RegistrarDespacho cand exec: %v", err)
	}
	if _, err := stCand.RegistrarConferenciaDespacho(ctx, &coordC, resCExec.ID, cExecContrato, central.IdentidadeObservada{
		PaneID: "wA:p9R", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho cand exec: %v", err)
	}
	dExec, err := stCand.IniciarDespachoExecucao(ctx, &coordC, u, central.PedidoIniciarDespacho{
		Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "pid-cand",
		ReservaID: resCExec.ID, ReservaGeracao: resCExec.Geracao, DespachoControleID: &ctrlCExec.ID,
		EscopoContrato: "mr-pronta", PoliticaHash: "sha256:1111", PacoteHash: "pkg1",
		ModeloEsperado: "gemini-4-neon-medium", FamiliaEsperada: "gemini",
	})
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao cand exec: %v", err)
	}
	if _, err := stCand.AtualizarDespachoExecucao(ctx, &coordC, u, central.AtualizacaoDespachoExecucao{
		ID: dExec.Execucao.ID, TitularExecucao: "pid-cand", ReservaGeracao: resCExec.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err != nil {
		t.Fatalf("AtualizarDespachoExecucao cand exec: %v", err)
	}
	envExec, err := stCand.ReivindicarEnvioDespacho(ctx, &coordC, u, central.PedidoEnvioDespacho{
		ID: dExec.Execucao.ID, TitularExecucao: "pid-cand", ReservaGeracao: resCExec.Geracao,
		PaneID: "wA:p9R", AgenteNome: "tg-148_executor", SessaoID: "sess-exec-1",
	})
	if err != nil {
		t.Fatalf("ReivindicarEnvioDespacho cand exec: %v", err)
	}
	dExecConf, err := stCand.ConfirmarEnvioDespacho(ctx, &coordC, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: dExec.Execucao.ID, TitularExecucao: "pid-cand", TokenEnvio: envExec.TokenEnvio, Resultado: "entregue",
	})
	if err != nil {
		t.Fatalf("ConfirmarEnvioDespacho cand exec: %v", err)
	}
	evCand = append(evCand, fazerEvento(shCand, "c-1", "despacho", u, capturarChamadaReal(t, dExecConf), 1))

	// 2) Transição consolidada entrega -> revisão independente confirmada
	dispCandStr := t0.Add(6 * time.Second).Format(time.RFC3339)
	trCand, err := stCand.IniciarTransicao(ctx, &coordC, u, central.PedidoIniciarTransicao{
		Rodada: 1, OrigemEtapa: "implementacao", PRURL: prURL, SHA: sha,
		ReservaProdutoraID: &resCExec.ID, ReservaProdutoraGeracao: &resCExec.Geracao,
		Veredito: "entregue", TitularExecucao: "pid-cand", RelatorioDisponivelEm: dispCandStr,
	})
	if err != nil {
		t.Fatalf("IniciarTransicao cand: %v", err)
	}
	_, _ = stCand.RegistrarTelemetria(ctx, &coordC, u, central.NovoEventoTelemetria{
		Tipo: "relatorio_disponivel", Chave: "cand-disp-1", OrigemEm: &dispCandStr, Rodada: &rod1, Papel: &papImpl,
	})
	evCand = append(evCand, fazerEvento(shCand, "c-2", "revisao", u, capturarChamadaReal(t, trCand), 6))

	if _, err := stCand.LiberarReserva(ctx, &coordC, central.PedidoLiberacao{ID: resCExec.ID, Dono: coordC.Nome, Geracao: resCExec.Geracao}); err != nil {
		t.Fatalf("LiberarReserva cand exec: %v", err)
	}
	resCRev, err := stCand.ReservarCapacidade(ctx, &coordC, central.PedidoReserva{
		OndaID: ondaC.ID, US: &u, Classe: central.ClasseRevisor, Papel: "revisao",
		Dono: coordC.Nome, ChaveIdempotente: "res-cand-rev", TTLMS: 300000,
	})
	if err != nil {
		t.Fatalf("ReservarCapacidade cand rev: %v", err)
	}
	cRevContrato := contratoMedicao148(u, "revisao", "gpt-6.3-astra", "gpt", sha, []string{"gemini"})
	ctrlCRev, err := stCand.RegistrarDespacho(ctx, &coordC, resCRev.ID, cRevContrato, central.AlvoDespacho{
		Projeto: u.Projeto, US: u.Chave(), Papel: "revisao", Rodada: 1, SHA: sha,
	})
	if err != nil {
		t.Fatalf("RegistrarDespacho cand rev: %v", err)
	}
	if _, err := stCand.RegistrarConferenciaDespacho(ctx, &coordC, resCRev.ID, cRevContrato, central.IdentidadeObservada{
		PaneID: "wA:p9T", Harness: "agy", Modelo: "gpt-6.3-astra", Esforco: "medium", Familia: "gpt",
	}); err != nil {
		t.Fatalf("RegistrarConferenciaDespacho cand rev: %v", err)
	}
	trID := trCand.Transicao.ID
	dRev, err := stCand.IniciarDespachoExecucao(ctx, &coordC, u, central.PedidoIniciarDespacho{
		Rodada: 1, Papel: "revisao", Tentativa: 1, TitularExecucao: "pid-cand",
		ReservaID: resCRev.ID, ReservaGeracao: resCRev.Geracao, DespachoControleID: &ctrlCRev.ID,
		TransicaoOrigemID: &trID, PRURL: prURL, SHA: sha,
		EscopoContrato: "mr-pronta", PoliticaHash: "sha256:1111", PacoteHash: "pkg2",
		ModeloEsperado: "gpt-6.3-astra", FamiliaEsperada: "gpt",
	})
	if err != nil {
		t.Fatalf("IniciarDespachoExecucao cand rev: %v", err)
	}
	if _, err := stCand.AtualizarDespachoExecucao(ctx, &coordC, u, central.AtualizacaoDespachoExecucao{
		ID: dRev.Execucao.ID, TitularExecucao: "pid-cand", ReservaGeracao: resCRev.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
	}); err != nil {
		t.Fatalf("AtualizarDespachoExecucao cand rev: %v", err)
	}
	envRev, err := stCand.ReivindicarEnvioDespacho(ctx, &coordC, u, central.PedidoEnvioDespacho{
		ID: dRev.Execucao.ID, TitularExecucao: "pid-cand", ReservaGeracao: resCRev.Geracao,
		PaneID: "wA:p9T", AgenteNome: "tg-148_revisor", SessaoID: "sess-rev-1",
	})
	if err != nil {
		t.Fatalf("ReivindicarEnvioDespacho cand rev: %v", err)
	}
	dRevConf, err := stCand.ConfirmarEnvioDespacho(ctx, &coordC, u, central.PedidoConfirmacaoEnvioDespacho{
		ID: dRev.Execucao.ID, TitularExecucao: "pid-cand", TokenEnvio: envRev.TokenEnvio, Resultado: "entregue",
	})
	if err != nil {
		t.Fatalf("ConfirmarEnvioDespacho cand rev: %v", err)
	}
	revIniCandStr := t0.Add(8 * time.Second).Format(time.RFC3339)
	_, _ = stCand.RegistrarTelemetria(ctx, &coordC, u, central.NovoEventoTelemetria{
		Tipo: "revisao_inicio", Chave: "cand-rev-ini-1", OrigemEm: &revIniCandStr, Rodada: &rod1, Papel: &papRev,
	})
	evCand = append(evCand, fazerEvento(shCand, "c-3", "revisao", u, capturarChamadaReal(t, dRevConf), 8))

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

	ladoB := extrairLadoObservado(t, ctx, stBase, &coordB, ondaB.ID, u, false, 5, 0, 0)
	ladoC := extrairLadoObservado(t, ctx, stCand, &coordC, ondaC.ID, u, true, 5, 0, 0)

	comp := compararMedicao148(esp, ladoB, ladoC)
	if comp.Status != "ok" || !comp.EvidenciaSintetica {
		t.Fatalf("comparação válida falhou: %+v (base=%+v cand=%+v)", comp, ladoB, ladoC)
	}
	if comp.CoberturaRevisaoPct != 100 || comp.EsperaBaseMS == nil || *comp.EsperaBaseMS != 60000 || comp.EsperaCandidatoMS == nil || *comp.EsperaCandidatoMS != 2000 {
		t.Fatalf("espera/cobertura derivados de eventos incorretos: %+v", comp)
	}
	if comp.ReducaoChamadasPct == nil || *comp.ReducaoChamadasPct <= 0 {
		t.Fatalf("esperava redução positiva de chamadas, veio %v", comp.ReducaoChamadasPct)
	}
	if comp.ReducaoCharsPct == nil || *comp.ReducaoCharsPct <= 0 {
		t.Fatalf("esperava redução positiva de caracteres, veio %v", comp.ReducaoCharsPct)
	}

	// Controles negativos obrigatórios (C5 / S5):
	// 1) Zero despachos observados -> RECUSADO!
	cZero := ladoC
	cZero.DespachosObservados = 0
	if r := compararMedicao148(esp, ladoB, cZero); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva com zero despachos observados: %+v", r)
	}
	// 2) Variar US observada na candidata -> RECUSADO!
	cUS := ladoC
	cUS.US = "orq/999"
	if r := compararMedicao148(esp, ladoB, cUS); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para US divergente: %+v", r)
	}
	// 3) Variar fase só na candidata -> RECUSADO!
	cFase1 := ladoC
	cFase1.Fases = []string{"execucao"}
	if r := compararMedicao148(esp, ladoB, cFase1); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva para fase divergente: %+v", r)
	}
	// 4) Variar papel só na candidata ou nos dois lados contra cenário esperado -> RECUSADO!
	bAmbos, cAmbos := ladoB, ladoC
	bAmbos.PapelInicial, cAmbos.PapelInicial = "planejamento", "planejamento"
	if r := compararMedicao148(esp, bAmbos, cAmbos); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva ao alterar papel nos dois lados: %+v", r)
	}
	// 5) Retirar evidência -> RECUSADO!
	cSemEv := ladoC
	cSemEv.EvidenciaPresente = false
	if r := compararMedicao148(esp, ladoB, cSemEv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva sem evidência: %+v", r)
	}
	// 6) Aceitar caso inválido -> RECUSADO!
	cInv := ladoC
	cInv.InvalidosAceitos = 1
	if r := compararMedicao148(esp, ladoB, cInv); r.Status != "inconclusiva" {
		t.Fatalf("S5: esperava inconclusiva com controle inválido aceito: %+v", r)
	}
	// 7) Ausência de revisão iniciada -> lacuna explícita (inconclusiva, cobertura 0 e espera nil)!
	cSemIni := ladoC
	cSemIni.RevisaoInicioEm = nil
	cSemIni.RevisoesIndependentes = 0
	if r := compararMedicao148(esp, ladoB, cSemIni); r.Status != "inconclusiva" || r.Motivo != "lacuna_sem_inicio_revisao" || r.EsperaCandidatoMS != nil || r.CoberturaRevisaoPct != 0 {
		t.Fatalf("S5: esperava lacuna explícita sem revisão iniciada, veio %+v", r)
	}

	// 8) Candidato com reservas mas ZERO despachos com envio confirmado -> RECUSADO (sem fallback para reservas)!
	stZero, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatalf("Open zero: %v", err)
	}
	t.Cleanup(func() { _ = stZero.Close() })
	coordZ, _ := stZero.RegistrarCoord(ctx, central.Registro{Nome: "coord-148", Pane: "wA:p1"})
	ondaZ, _ := stZero.CriarOnda(ctx, coordZ, central.NovaOnda{Nome: "onda-zero", Titulo: "Zero", Ate: "mr-pronta", US: []refs.US{u}})
	_, _ = stZero.ReservarCapacidade(ctx, &coordZ, central.PedidoReserva{
		OndaID: ondaZ.ID, US: &u, Classe: central.ClasseExecutor, Papel: "implementacao",
		Dono: coordZ.Nome, ChaveIdempotente: "res-zero-1", TTLMS: 300000,
	})
	ladoZ := extrairLadoObservado(t, ctx, stZero, &coordZ, ondaZ.ID, u, true, 5, 0, 0)
	if ladoZ.DespachosObservados != 0 || ladoZ.RevisoesIndependentes != 0 {
		t.Fatalf("S5: reservas sem envio confirmado não podem contar como despachos no candidato: %+v", ladoZ)
	}
	if r := compararMedicao148(esp, ladoB, ladoZ); r.Status != "inconclusiva" || r.CoberturaRevisaoPct != 0 {
		t.Fatalf("S5: candidato com zero envios confirmados deve ser inconclusivo com cobertura 0: %+v", r)
	}
}
