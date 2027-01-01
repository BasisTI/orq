package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// RedesenhoTecnico registra o redesenho conjunto conduzido pelo coordenador e par autorizado
// para uma ou mais classes técnicas recorrentes da mesma (PR, ciclo).
type RedesenhoTecnico struct {
	Ciclo              *int     `json:"ciclo,omitempty"`
	Rodada             int      `json:"rodada"`
	PRURL              string   `json:"pr_url"`
	Classes            []string `json:"classes"`
	ClassesEsperadas   []string `json:"classes_esperadas,omitempty"`
	IncorporarTardia   bool     `json:"incorporar_tardia,omitempty"`
	LoteID             string   `json:"lote_id"`
	Causa              string   `json:"causa"`
	RegraComportamento string   `json:"regra_comportamento"`
	MudancaProposta    string   `json:"mudanca_proposta"`
	Evidencias         string   `json:"evidencias"`
	ControlesValidos   string   `json:"controles_validos"`
	ControlesInvalidos string   `json:"controles_invalidos"`
	Regressoes         string   `json:"regressoes"`
	ExecutorModelo     string   `json:"executor_modelo,omitempty"`
	ExecutorFamilia    string   `json:"executor_familia,omitempty"`
	RevisorModelo      string   `json:"revisor_modelo,omitempty"`
	RevisorFamilia     string   `json:"revisor_familia,omitempty"`
	FamiliasDelta      []string `json:"familias_delta,omitempty"`
}

// ResultadoRedesenhoTecnico devolve os episódios atualizados e se foi replay idempotente.
type ResultadoRedesenhoTecnico struct {
	LoteID    string                 `json:"lote_id"`
	Replay    bool                   `json:"replay,omitempty"`
	Episodios []RevisaoClasseDecisao `json:"episodios"`
}

// EscaladaTecnica registra a intervenção pós-redesenho (análise independente com resultado,
// troca de executor autorizada preservando famílias distintas) ou o impedimento terminal.
type EscaladaTecnica struct {
	Ciclo               *int     `json:"ciclo,omitempty"`
	Rodada              int      `json:"rodada"`
	PRURL               string   `json:"pr_url"`
	Classes             []string `json:"classes"`
	ClassesEsperadas    []string `json:"classes_esperadas,omitempty"`
	IncorporarTardia    bool     `json:"incorporar_tardia,omitempty"`
	Modo                string   `json:"modo"` // analise_independente | troca_executor | impedido
	ResultadoAnalise    string   `json:"resultado_analise,omitempty"`
	NovoExecutorModelo  string   `json:"novo_executor_modelo,omitempty"`
	NovoExecutorFamilia string   `json:"novo_executor_familia,omitempty"`
	RevisorFamilia      string   `json:"revisor_familia,omitempty"`
	FamiliasDelta       []string `json:"familias_delta,omitempty"`
	Impedimento         string   `json:"impedimento,omitempty"`
	Responsavel         string   `json:"responsavel"`
	ProximaAcao         string   `json:"proxima_acao"`
}

// ItemReconciliacao identifica explicitamente um episódio legado e sua pendência vinculada
// para reconciliação seletiva e atômica (US #158).
type ItemReconciliacao struct {
	EscaladaCodigo         string `json:"escalada_codigo"`
	PendenciaChave         string `json:"pendencia_chave"`
	RespostaVersaoEsperada int    `json:"resposta_versao_esperada"`
}

// PedidoReconciliacaoTecnica descreve a reconciliação seletiva de episódios técnicos legados
// sem resposta humana, em uma única transação idempotente.
type PedidoReconciliacaoTecnica struct {
	OpID   string              `json:"op_id"`
	Ciclo  *int                `json:"ciclo,omitempty"`
	Rodada int                 `json:"rodada"`
	PRURL  string              `json:"pr_url"`
	Motivo string              `json:"motivo"`
	Itens  []ItemReconciliacao `json:"itens"`
}

// Estados auditáveis de elegibilidade técnica de episódios legados migrados 29→30 (P2/B8 R5).
const (
	ElegibilidadeNaoAplicavel      = "nao_aplicavel"
	ElegibilidadePendenteAuditoria = "pendente_auditoria"
	ElegibilidadeTecnicaConfirmada = "tecnica_confirmada"
	ElegibilidadeHumanaGenuina     = "humana_genuina"
	ElegibilidadeAmbigua           = "ambigua"
)

// AuditoriaLegada registra a classificação técnica auditada de um episódio legado migrado
// antes de qualquer tentativa de reconciliação seletiva (P2/B8 R5).
type AuditoriaLegada struct {
	Ciclo          *int   `json:"ciclo,omitempty"`
	PRURL          string `json:"pr_url"`
	EscaladaCodigo string `json:"escalada_codigo"`
	Classificacao  string `json:"classificacao"` // tecnica_confirmada | humana_genuina | ambigua
	Evidencia      string `json:"evidencia"`
}

// ResultadoReconciliacaoTecnica devolve o resultado persistido (e replayable por OpID).
type ResultadoReconciliacaoTecnica struct {
	OpID                 string                 `json:"op_id"`
	Replay               bool                   `json:"replay,omitempty"`
	US                   string                 `json:"us"`
	Ciclo                int                    `json:"ciclo"`
	PRURL                string                 `json:"pr_url"`
	Reconciliados        []RevisaoClasseDecisao `json:"reconciliados"`
	PendenciasEncerradas []string               `json:"pendencias_encerradas"`
	EncaminharRedesenho  bool                   `json:"encaminhar_redesenho"`
}

func inferirFamiliaModelo(modelo string) string {
	m := strings.ToLower(strings.TrimSpace(modelo))
	switch {
	case strings.HasPrefix(m, "gemini"):
		return "gemini"
	case strings.HasPrefix(m, "gpt"), strings.HasPrefix(m, "codex"), strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"):
		return "gpt"
	case strings.HasPrefix(m, "claude"):
		return "claude"
	default:
		return ""
	}
}

func validarCoerenciaModeloFamilia(papel, modelo, familia string) error {
	inf := inferirFamiliaModelo(modelo)
	fam := strings.ToLower(strings.TrimSpace(familia))
	if inf != "" && fam != "" && inf != fam {
		return conflito("identidade_modelo_familia_incompativel",
			fmt.Sprintf("%s declarou modelo %q com família %q (família esperada para o modelo: %q)", papel, modelo, fam, inf),
			"alinhe modelo e família ao contrato selecionado via orq alias selecionar")
	}
	return nil
}

func coletarFamiliasExecutorasDeltaTx(ctx context.Context, tx *tx, projeto string, ref, ciclo int, prURL string) ([]string, error) {
	vistas := map[string]bool{}
	add := func(f string) {
		f = strings.ToLower(strings.TrimSpace(f))
		if f != "" {
			vistas[f] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT redesenho_json, escalada_tecnica_json
		FROM revisao_classe_decisao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ?`,
		projeto, ref, ciclo, prURL)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var redJSON, escJSON sql.NullString
		if errS := rows.Scan(&redJSON, &escJSON); errS != nil {
			rows.Close()
			return nil, errS
		}
		if redJSON.Valid && strings.TrimSpace(redJSON.String) != "" {
			var r RedesenhoTecnico
			if json.Unmarshal([]byte(redJSON.String), &r) == nil {
				add(r.ExecutorFamilia)
				for _, fd := range r.FamiliasDelta {
					add(fd)
				}
			}
		}
		if escJSON.Valid && strings.TrimSpace(escJSON.String) != "" {
			var e EscaladaTecnica
			if json.Unmarshal([]byte(escJSON.String), &e) == nil {
				add(e.NovoExecutorFamilia)
				for _, fd := range e.FamiliasDelta {
					add(fd)
				}
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Também coleta famílias executoras de despachos de implementação registrados no ciclo da US.
	rowsD, errD := tx.QueryContext(ctx, `SELECT esperado_familia, familia_observada
		FROM despacho_controle
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND papel = 'implementacao'`,
		projeto, ref, ciclo)
	if errD == nil {
		for rowsD.Next() {
			var ef string
			var fo sql.NullString
			if rowsD.Scan(&ef, &fo) == nil {
				add(ef)
				if fo.Valid {
					add(fo.String)
				}
			}
		}
		rowsD.Close()
	}
	out := make([]string, 0, len(vistas))
	for f := range vistas {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// validarParContraDespachoAutorizadoTx (B6/R4/R5/R7) confronta o executor e o revisor declarados no
// redesenho técnico EXCLUSIVAMENTE contra o despacho efetivamente autorizado em despacho_controle
// da mesma US/ciclo, via regra unificada despachoEfetivamenteAutorizadoTx.
func (s *Store) validarParContraDespachoAutorizadoTx(ctx context.Context, tx *tx, projeto string, ref, ciclo, rodada int, prURL, execModelo, execFamilia, revModelo, revFamilia string) error {
	dcExec, achouExec, errExec := s.despachoEfetivamenteAutorizadoTx(ctx, tx, projeto, ref, ciclo, "implementacao", rodada, false)
	if errExec != nil {
		return errExec
	}
	if achouExec {
		casaContrato := strings.EqualFold(strings.TrimSpace(execModelo), strings.TrimSpace(dcExec.EsperadoModelo)) &&
			strings.EqualFold(strings.TrimSpace(execFamilia), strings.TrimSpace(dcExec.EsperadoFamilia))
		if !casaContrato {
			return conflito("executor_nao_autorizado_no_despacho",
				fmt.Sprintf("executor declarado %q (%s) diverge do contrato de despacho autorizado %q (%s) para %s/%d ciclo %d", execModelo, execFamilia, dcExec.EsperadoModelo, dcExec.EsperadoFamilia, projeto, ref, ciclo),
				"use o par do contrato de despacho autorizado ou registre novo contrato de despacho via orq alias selecionar")
		}
	}

	dcRev, achouRev, errRev := s.despachoEfetivamenteAutorizadoTx(ctx, tx, projeto, ref, ciclo, "revisao", rodada, true)
	if errRev != nil {
		return errRev
	}
	if achouRev {
		casaRev := strings.EqualFold(strings.TrimSpace(revModelo), strings.TrimSpace(dcRev.EsperadoModelo)) &&
			strings.EqualFold(strings.TrimSpace(revFamilia), strings.TrimSpace(dcRev.EsperadoFamilia))
		if !casaRev {
			return conflito("revisor_nao_autorizado_no_despacho",
				fmt.Sprintf("revisor declarado %q (%s) diverge do contrato de revisão autorizado %q (%s) para %s/%d ciclo %d rodada %d", revModelo, revFamilia, dcRev.EsperadoModelo, dcRev.EsperadoFamilia, projeto, ref, ciclo, rodada),
				"use o revisor do contrato autorizado da rodada")
		}
	}
	return nil
}

func validarFamiliasDistintas(executorFamilia, revisorFamilia string, familiasDelta []string) error {
	rev := strings.ToLower(strings.TrimSpace(revisorFamilia))
	if rev == "" {
		return nil
	}
	exec := strings.ToLower(strings.TrimSpace(executorFamilia))
	if exec != "" && exec == rev {
		return &output.Error{
			Code:     "familia_conflitante",
			Cause:    fmt.Sprintf("revisor da família %q não pode revisar delta implementado pela mesma família %q", rev, exec),
			Recovery: "selecione alternativa autorizada de família distinta via orq alias selecionar ou registre impedimento",
			Exit:     output.ExitConflict,
		}
	}
	for _, fd := range familiasDelta {
		f := strings.ToLower(strings.TrimSpace(fd))
		if f != "" && f == rev {
			return &output.Error{
				Code:     "familia_conflitante",
				Cause:    fmt.Sprintf("revisor da família %q conflita com família executora do delta (%q)", rev, f),
				Recovery: "selecione revisor de família distinta de todas as famílias executoras do delta ou registre impedimento",
				Exit:     output.ExitConflict,
			}
		}
	}
	return nil
}

func normalizarListaFamilias(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	vistas := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		f := strings.ToLower(strings.TrimSpace(raw))
		if f != "" && !vistas[f] {
			vistas[f] = true
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func normalizarListaClasses(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, uso("--classe obrigatória (informe ao menos uma classe)", "")
	}
	vistas := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		c, err := normalizarClasseCausa(raw)
		if err != nil {
			return nil, err
		}
		if !vistas[c] {
			vistas[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out, nil
}

// RegistrarRedesenhoTecnico grava o redesenho técnico conjunto para todas as classes técnicas
// informadas da mesma (US, ciclo, PR), exigindo os sete campos obrigatórios.
func (s *Store) RegistrarRedesenhoTecnico(ctx context.Context, coord *Coordenador, ref refs.US, p RedesenhoTecnico) (ResultadoRedesenhoTecnico, error) {
	if p.Ciclo != nil && *p.Ciclo < 1 {
		return ResultadoRedesenhoTecnico{}, uso("--ciclo precisa ser 1 ou mais", "")
	}
	if p.Rodada < 1 {
		return ResultadoRedesenhoTecnico{}, uso("--rodada precisa ser 1 ou mais", "")
	}
	var err error
	if p.PRURL, err = normalizarPRURL(p.PRURL); err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	if p.Classes, err = normalizarListaClasses(p.Classes); err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	p.LoteID = strings.TrimSpace(p.LoteID)
	if p.LoteID == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s", p.PRURL, p.Rodada, strings.Join(p.Classes, ","))))
		p.LoteID = "red-" + hex.EncodeToString(sum[:])[:12]
	}
	for nome, val := range map[string]string{
		"causa":               p.Causa,
		"regra_comportamento": p.RegraComportamento,
		"mudanca_proposta":    p.MudancaProposta,
		"evidencias":          p.Evidencias,
		"controles_validos":   p.ControlesValidos,
		"controles_invalidos": p.ControlesInvalidos,
		"regressoes":          p.Regressoes,
	} {
		if strings.TrimSpace(val) == "" {
			return ResultadoRedesenhoTecnico{}, uso(fmt.Sprintf("campo obrigatório %q vazio no redesenho técnico", nome), "preencha causa, regra_comportamento, mudanca_proposta, evidencias, controles_validos, controles_invalidos e regressoes")
		}
	}
	// B6: exige identidade verificável do par autorizado (modelos e famílias coerentes e distintos).
	if strings.TrimSpace(p.ExecutorModelo) == "" || strings.TrimSpace(p.ExecutorFamilia) == "" ||
		strings.TrimSpace(p.RevisorModelo) == "" || strings.TrimSpace(p.RevisorFamilia) == "" {
		return ResultadoRedesenhoTecnico{}, uso("redesenho técnico exige executor_modelo, executor_familia, revisor_modelo e revisor_familia do par autorizado", "")
	}
	if err := validarCoerenciaModeloFamilia("executor", p.ExecutorModelo, p.ExecutorFamilia); err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	if err := validarCoerenciaModeloFamilia("revisor", p.RevisorModelo, p.RevisorFamilia); err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	if strings.EqualFold(strings.TrimSpace(p.ExecutorModelo), strings.TrimSpace(p.RevisorModelo)) {
		return ResultadoRedesenhoTecnico{}, conflito("identidade_modelo_duplicado",
			fmt.Sprintf("executor e revisor não podem usar o mesmo modelo %q", p.ExecutorModelo),
			"selecione executor e revisor de modelos e famílias distintos")
	}
	if err := validarFamiliasDistintas(p.ExecutorFamilia, p.RevisorFamilia, p.FamiliasDelta); err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	if len(p.ClassesEsperadas) > 0 {
		espNorm, errE := normalizarListaClasses(p.ClassesEsperadas)
		if errE != nil {
			return ResultadoRedesenhoTecnico{}, errE
		}
		// P6 (R5): persiste a forma normalizada/ordenada para garantir replay independente da ordem!
		p.ClassesEsperadas = espNorm
		if strings.Join(espNorm, ",") != strings.Join(p.Classes, ",") {
			return ResultadoRedesenhoTecnico{}, conflito("conjunto_triagem_divergente",
				fmt.Sprintf("classes do redesenho (%s) divergem do conjunto esperado da triagem (%s)", strings.Join(p.Classes, ", "), strings.Join(espNorm, ", ")),
				"feche a triagem com todas as classes esperadas antes de registrar o redesenho")
		}
	}
	p.FamiliasDelta = normalizarListaFamilias(p.FamiliasDelta)
	pCanon := p
	pCanon.IncorporarTardia = false
	payloadBytes, err := json.Marshal(pCanon)
	if err != nil {
		return ResultadoRedesenhoTecnico{}, err
	}
	payloadStr := string(payloadBytes)

	var out ResultadoRedesenhoTecnico
	out.LoteID = p.LoteID
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if p.Ciclo != nil {
			ciclo = *p.Ciclo
		}

		// B7: exige fechamento conjunto de TODAS as classes técnicas abertas em redesenho_tecnico
		// da mesma (US, ciclo, PR) e valida que p.Rodada não é futura nem divergente da observada!
		rowsConj, errConj := tx.QueryContext(ctx, `SELECT classe_causa FROM revisao_classe_decisao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND status = 'aberta' AND natureza = 'tecnica' AND estagio = ?
			ORDER BY classe_causa`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, EstagioRedesenhoTecnico)
		if errConj != nil {
			return errConj
		}
		var esperadas []string
		for rowsConj.Next() {
			var cl string
			if errS := rowsConj.Scan(&cl); errS != nil {
				rowsConj.Close()
				return errS
			}
			esperadas = append(esperadas, cl)
		}
		rowsConj.Close()
		if errConj := rowsConj.Err(); errConj != nil {
			return errConj
		}
		if len(esperadas) > 0 {
			setPed := map[string]bool{}
			for _, cl := range p.Classes {
				setPed[cl] = true
			}
			var faltando []string
			for _, cl := range esperadas {
				if !setPed[cl] {
					faltando = append(faltando, cl)
				}
			}
			if len(faltando) > 0 {
				return conflito("conjunto_redesenho_incompleto", fmt.Sprintf("redesenho técnico precisa cobrir todas as classes técnicas em aberto na PR %s (faltando: %s)", p.PRURL, strings.Join(faltando, ", ")), "inclua todas as classes técnicas pendentes no mesmo redesenho conjunto")
			}
		}

		// B6 (R4): confronta o par declarado contra os contratos de despacho autorizados na Store!
		if errPar := s.validarParContraDespachoAutorizadoTx(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, p.Rodada, p.PRURL, p.ExecutorModelo, p.ExecutorFamilia, p.RevisorModelo, p.RevisorFamilia); errPar != nil {
			return errPar
		}

		// B6: confere famílias executoras reais do delta (histórico persistido em redesenhos/escaladas/despachos).
		famsHist, errFam := coletarFamiliasExecutorasDeltaTx(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, p.PRURL)
		if errFam != nil {
			return errFam
		}
		if errF := validarFamiliasDistintas(p.ExecutorFamilia, p.RevisorFamilia, append(append([]string{}, p.FamiliasDelta...), famsHist...)); errF != nil {
			return errF
		}

		// B7 (R4): saída documentada para chegada tardia na mesma rodada (IncorporarTardia=true).
		// Reutiliza o MESMO lote_redesenho_id existente da rodada sem criar segundo lote nem rodada fictícia,
		// exigindo cobertura de TODAS as classes já no lote + todas as classes abertas em redesenho_tecnico.
		var loteIncorporacao string
		if p.IncorporarTardia {
			var loteEx sql.NullString
			errExLote := tx.QueryRowContext(ctx, `SELECT lote_redesenho_id FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND rodada_redesenho = ?
				LIMIT 1`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, p.Rodada).Scan(&loteEx)
			if semLinha(errExLote) || !loteEx.Valid || strings.TrimSpace(loteEx.String) == "" {
				return conflito("lote_redesenho_inexistente_na_rodada",
					fmt.Sprintf("não existe redesenho técnico prévio na rodada %d da PR %s para incorporar classe tardia", p.Rodada, p.PRURL),
					"registre o redesenho técnico normal sem --incorporar-tardia")
			}
			if errExLote != nil {
				return errExLote
			}
			loteIncorporacao = loteEx.String
			rowsExCl, errExCl := tx.QueryContext(ctx, `SELECT classe_causa FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND lote_redesenho_id = ?
				ORDER BY classe_causa`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, loteIncorporacao)
			if errExCl != nil {
				return errExCl
			}
			setPed := map[string]bool{}
			for _, cl := range p.Classes {
				setPed[cl] = true
			}
			var faltEx []string
			for rowsExCl.Next() {
				var cl string
				if errS := rowsExCl.Scan(&cl); errS != nil {
					rowsExCl.Close()
					return errS
				}
				if !setPed[cl] {
					faltEx = append(faltEx, cl)
				}
			}
			rowsExCl.Close()
			if errExCl := rowsExCl.Err(); errExCl != nil {
				return errExCl
			}
			if len(faltEx) > 0 {
				return conflito("conjunto_redesenho_incompleto",
					fmt.Sprintf("incorporação tardia no lote %s precisa manter todas as classes já incluídas (faltando: %s)", loteIncorporacao, strings.Join(faltEx, ", ")),
					"informe todas as classes do lote existente junto com as classes tardias")
			}
			p.LoteID = loteIncorporacao
			out.LoteID = loteIncorporacao
			pCanon2 := p
			pCanon2.IncorporarTardia = false
			pb, errM := json.Marshal(pCanon2)
			if errM != nil {
				return errM
			}
			payloadStr = string(pb)
		}

		// Valida todos os episódios e confere a rodada observada antes de gravar qualquer alteração (tudo ou nada).
		episodios := make([]RevisaoClasseDecisao, 0, len(p.Classes))
		rodadasObs := make(map[int64]int, len(p.Classes))
		todosReplay := true
		algumMatchPayload := false
		novasNoLote := 0
		for _, cl := range p.Classes {
			row := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?
				ORDER BY sequencia DESC LIMIT 1`,
				alvo.Projeto, alvo.Ref, ciclo, p.PRURL, cl)
			d, errD := scanDecisaoClasse(row.Scan)
			if errD == sql.ErrNoRows {
				return naoEncontrado(fmt.Sprintf("nenhum episódio técnico aberto para classe %q em %s (%s)", cl, alvo.Chave(), p.PRURL), "")
			}
			if errD != nil {
				return errD
			}
			if d.Natureza != NaturezaRecorrenciaTecnica {
				return &output.Error{
					Code:     "natureza_incompativel",
					Cause:    fmt.Sprintf("episódio %s (classe %q) é de natureza %q e exige decisão humana, não redesenho técnico", d.EscaladaCodigo, cl, d.Natureza),
					Recovery: "resolva via decisão humana consolidada ou reconcilie explicitamente se for técnico sem resposta",
					Exit:     output.ExitConflict,
				}
			}
			if d.Status != StatusDecisaoClasseAberta {
				return conflito("episodio_nao_aberto", fmt.Sprintf("episódio %s (classe %q) não está aberto (%s)", d.EscaladaCodigo, cl, d.Status), "")
			}
			if d.Estagio == EstagioRedesenhoRegistrado && d.LoteRedesenhoID != nil && *d.LoteRedesenhoID == p.LoteID && d.RedesenhoJSON != nil && *d.RedesenhoJSON == payloadStr {
				algumMatchPayload = true
				episodios = append(episodios, d)
				continue
			}
			todosReplay = false
			jaNoMesmoLote := p.IncorporarTardia && d.Estagio == EstagioRedesenhoRegistrado && d.LoteRedesenhoID != nil && *d.LoteRedesenhoID == loteIncorporacao
			if d.Estagio == EstagioRedesenhoTecnico {
				novasNoLote++
			} else if !jaNoMesmoLote {
				return conflito("estagio_incompativel", fmt.Sprintf("episódio %s (classe %q) está em estágio %q e não aceita registro de redesenho técnico", d.EscaladaCodigo, cl, d.Estagio), "")
			}
			var maxRod int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rodada), 0) FROM revisao_achado
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?`,
				alvo.Projeto, alvo.Ref, ciclo, p.PRURL, d.ClasseCausa).Scan(&maxRod); err != nil {
				return err
			}
			if maxRod == 0 || p.Rodada != maxRod {
				return conflito("rodada_divergente", fmt.Sprintf("redesenho da classe %q declarou rodada %d, mas a rodada observada nos achados é %d", cl, p.Rodada, maxRod), "informe exatamente a rodada observada na Central")
			}
			rodadasObs[d.ID] = maxRod
			episodios = append(episodios, d)
		}
		if (todosReplay || (p.IncorporarTardia && novasNoLote == 0 && algumMatchPayload)) && len(episodios) > 0 {
			out.Replay = true
			out.Episodios = episodios
			return nil
		}
		// P6 (R5/R6): incorporação tardia sem nenhuma classe nova e com conteúdo divergente é RECUSADA (preserva evidência anterior!).
		if p.IncorporarTardia && novasNoLote == 0 {
			return conflito("redesenho_divergente_sem_classe_nova",
				fmt.Sprintf("lote %s já cobre todas as classes informadas (%s); não é permitido sobrescrever causa/evidências sem classe tardia nova", loteIncorporacao, strings.Join(p.Classes, ", ")),
				"repita o payload idêntico para replay ou inclua uma nova classe técnica tardia")
		}

		// B7: no máximo UMA transição efetiva de redesenho técnico por (projeto, ref, ciclo, pr_url, rodada).
		// Chegada incremental sem IncorporarTardia é barrada; com IncorporarTardia consolida no MESMO lote!
		if !p.IncorporarTardia {
			var loteExistente sql.NullString
			errJa := tx.QueryRowContext(ctx, `SELECT lote_redesenho_id FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND rodada_redesenho = ?
				LIMIT 1`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, p.Rodada).Scan(&loteExistente)
			if errJa == nil {
				return conflito("transicao_tecnica_ja_registrada_na_rodada",
					fmt.Sprintf("já existe redesenho técnico registrado na rodada %d da PR %s (lote %s); apenas uma transição técnica efetiva é permitida por rodada", p.Rodada, p.PRURL, loteExistente.String),
					"feche a triagem completa antes do redesenho único ou use --incorporar-tardia com todas as classes para consolidar no mesmo lote")
			} else if !semLinha(errJa) {
				return errJa
			}
		}

		agora := s.agora()
		atualizados := make([]RevisaoClasseDecisao, 0, len(episodios))
		for _, d := range episodios {
			// P6 (R6): ao ampliar com IncorporarTardia, PRESERVA o redesenho_json original das classes
			// já registradas no lote (jamais sobrescreve evidência anterior de A com complemento de B)!
			if p.IncorporarTardia && d.Estagio == EstagioRedesenhoRegistrado && d.LoteRedesenhoID != nil && *d.LoteRedesenhoID == loteIncorporacao {
				atualizados = append(atualizados, d)
				continue
			}
			rodRef := rodadasObs[d.ID]
			if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
				SET estagio = ?, lote_redesenho_id = ?, redesenho_json = ?, rodada_redesenho = ?, atualizada_em = ?
				WHERE id = ?`,
				EstagioRedesenhoRegistrado, p.LoteID, payloadStr, rodRef, agora, d.ID); err != nil {
				return err
			}
			row2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+` FROM revisao_classe_decisao WHERE id = ?`, d.ID)
			d2, errD2 := scanDecisaoClasse(row2.Scan)
			if errD2 != nil {
				return errD2
			}
			atualizados = append(atualizados, d2)
		}
		out.Episodios = atualizados
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.classe_redesenho",
			detalhe: map[string]any{
				"ciclo":   ciclo,
				"rodada":  p.Rodada,
				"pr_url":  p.PRURL,
				"lote_id": p.LoteID,
				"classes": p.Classes,
			},
		})
	})
	return out, err
}

// RegistrarEscaladaTecnica registra análise técnica independente (com resultado), troca autorizada
// de executor (preservando famílias distintas) ou impedimento terminal após persistência.
func (s *Store) RegistrarEscaladaTecnica(ctx context.Context, coord *Coordenador, ref refs.US, p EscaladaTecnica) ([]RevisaoClasseDecisao, error) {
	if p.Modo == EstagioImpedido {
		return nil, conflito("operacao_incompativel_versao", "impedimento exige condição ou prazo", "atualize o orq")
	}
	return s.RegistrarEscaladaComReavaliacao(ctx, coord, ref, p, "", nil)
}

func (s *Store) RegistrarEscaladaComReavaliacao(ctx context.Context, coord *Coordenador, ref refs.US, p EscaladaTecnica, condicao string, prazo *time.Time) ([]RevisaoClasseDecisao, error) {
	conducao := ConducaoTecnica{Motivo: p.Impedimento, Responsavel: p.Responsavel, ProximaAcao: p.ProximaAcao, Condicao: condicao, ReavaliarEm: prazo}
	if p.Modo == EstagioImpedido {
		if err := conducao.validar(); err != nil {
			return nil, err
		}
		p.Impedimento, p.Responsavel, p.ProximaAcao = conducao.Motivo, conducao.Responsavel, conducao.ProximaAcao
	} else if condicao != "" || prazo != nil {
		return nil, uso("reavaliação exige modo impedido", "")
	}
	if p.Ciclo != nil && *p.Ciclo < 1 {
		return nil, uso("--ciclo precisa ser 1 ou mais", "")
	}
	if p.Rodada < 1 {
		return nil, uso("--rodada precisa ser 1 ou mais", "")
	}
	var err error
	if p.PRURL, err = normalizarPRURL(p.PRURL); err != nil {
		return nil, err
	}
	if p.Classes, err = normalizarListaClasses(p.Classes); err != nil {
		return nil, err
	}
	p.Modo = strings.ToLower(strings.TrimSpace(p.Modo))
	if p.Modo != EstagioAnaliseIndependente && p.Modo != EstagioTrocaExecutor && p.Modo != EstagioImpedido {
		return nil, uso(fmt.Sprintf("--modo %q inválido", p.Modo), "use analise_independente, troca_executor ou impedido")
	}
	if strings.TrimSpace(p.Responsavel) == "" || strings.TrimSpace(p.ProximaAcao) == "" {
		return nil, uso("--responsavel e --proxima-acao são obrigatórios", "")
	}
	switch p.Modo {
	case EstagioAnaliseIndependente:
		if strings.TrimSpace(p.ResultadoAnalise) == "" {
			return nil, uso("analise_independente exige --resultado-analise comprovado", "")
		}
		// B6: exige identidade verificável do analista independente e do revisor (famílias distintas).
		if strings.TrimSpace(p.RevisorFamilia) == "" || len(p.FamiliasDelta) == 0 {
			return nil, uso("analise_independente exige --revisor-familia e --familia-delta para comprovar independência de família", "")
		}
		if err := validarFamiliasDistintas(p.NovoExecutorFamilia, p.RevisorFamilia, p.FamiliasDelta); err != nil {
			return nil, err
		}
	case EstagioTrocaExecutor:
		if strings.TrimSpace(p.NovoExecutorModelo) == "" || strings.TrimSpace(p.NovoExecutorFamilia) == "" || strings.TrimSpace(p.RevisorFamilia) == "" {
			return nil, uso("troca_executor exige --novo-executor-modelo, --novo-executor-familia e --revisor-familia", "")
		}
		if err := validarCoerenciaModeloFamilia("novo_executor", p.NovoExecutorModelo, p.NovoExecutorFamilia); err != nil {
			return nil, err
		}
		if err := validarFamiliasDistintas(p.NovoExecutorFamilia, p.RevisorFamilia, p.FamiliasDelta); err != nil {
			return nil, err
		}
	case EstagioImpedido:
		if strings.TrimSpace(p.Impedimento) == "" {
			return nil, uso("modo impedido exige --impedimento", "")
		}
	}
	if len(p.ClassesEsperadas) > 0 {
		espNorm, errE := normalizarListaClasses(p.ClassesEsperadas)
		if errE != nil {
			return nil, errE
		}
		p.ClassesEsperadas = espNorm
		if strings.Join(espNorm, ",") != strings.Join(p.Classes, ",") {
			return nil, conflito("conjunto_triagem_divergente",
				fmt.Sprintf("classes da escalada (%s) divergem do conjunto esperado (%s)", strings.Join(p.Classes, ", "), strings.Join(espNorm, ", ")),
				"inclua todas as classes esperadas na transição técnica única")
		}
	}
	p.FamiliasDelta = normalizarListaFamilias(p.FamiliasDelta)
	pCanon := p
	pCanon.IncorporarTardia = false
	var dados any = pCanon
	if p.Modo == EstagioImpedido {
		dados = struct {
			EscaladaTecnica
			Condicao string     `json:"condicao"`
			Prazo    *time.Time `json:"reavaliar_em"`
		}{pCanon, conducao.Condicao, conducao.ReavaliarEm}
	}
	payloadBytes, err := json.Marshal(dados)
	if err != nil {
		return nil, err
	}
	payloadStr := string(payloadBytes)

	var out []RevisaoClasseDecisao
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if p.Ciclo != nil {
			ciclo = *p.Ciclo
		}

		// P3/P8 (B6/R6/R7): troca_executor usa a regra unificada de despacho efetivamente autorizado
		// na rodada da intervenção: bloqueia qualquer divergência de identidade aberta na US (tanto
		// para o modelo observado quanto para o esperado) antes de qualquer escrita, e confronta
		// exclusivamente contra (esperado_modelo, esperado_familia) de despacho não divergente.
		if p.Modo == EstagioTrocaExecutor {
			dc, achou, errVig := s.despachoEfetivamenteAutorizadoTx(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, "implementacao", p.Rodada, true)
			if errVig != nil {
				return errVig
			}
			if !achou {
				return conflito("troca_sem_contrato_autorizado",
					fmt.Sprintf("troca_executor na rodada %d exige contrato de despacho vigente na rodada %d para %s ciclo %d", p.Rodada, p.Rodada, alvo.Chave(), ciclo),
					"gere e registre o contrato de despacho vigente da nova rodada via orq alias selecionar antes de registrar troca_executor")
			}
			casaVigente := strings.EqualFold(strings.TrimSpace(p.NovoExecutorModelo), strings.TrimSpace(dc.EsperadoModelo)) &&
				strings.EqualFold(strings.TrimSpace(p.NovoExecutorFamilia), strings.TrimSpace(dc.EsperadoFamilia))
			if !casaVigente {
				return conflito("troca_sem_contrato_autorizado",
					fmt.Sprintf("troca_executor declarou %q (%s), divergente do contrato vigente %q (%s) da rodada %d para %s ciclo %d", p.NovoExecutorModelo, p.NovoExecutorFamilia, dc.EsperadoModelo, dc.EsperadoFamilia, p.Rodada, alvo.Chave(), ciclo),
					"informe o executor do contrato de despacho vigente na rodada da intervenção")
			}
		}

		// B6: confronta famílias declaradas com o histórico real de TODOS os executores do delta na Store!
		if p.Modo == EstagioAnaliseIndependente || p.Modo == EstagioTrocaExecutor {
			famsHist, errFam := coletarFamiliasExecutorasDeltaTx(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, p.PRURL)
			if errFam != nil {
				return errFam
			}
			if errF := validarFamiliasDistintas(p.NovoExecutorFamilia, p.RevisorFamilia, append(append([]string{}, p.FamiliasDelta...), famsHist...)); errF != nil {
				return errF
			}
		}

		// B7 (R5): em análise/troca, exige conjunto completo das classes abertas em analise_pendente da mesma PR/ciclo
		// e suporta IncorporarTardia para consolidar classe tardia na mesma rodada sem impasse!
		if p.Modo != EstagioImpedido {
			if p.IncorporarTardia {
				rowsEx, errEx := tx.QueryContext(ctx, `SELECT classe_causa, estagio FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND rodada_escalada_tecnica = ?
					ORDER BY classe_causa`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, p.Rodada)
				if errEx != nil {
					return errEx
				}
				var existentes []string
				setPed := map[string]bool{}
				for _, cl := range p.Classes {
					setPed[cl] = true
				}
				var faltEx []string
				for rowsEx.Next() {
					var cl, est string
					if errS := rowsEx.Scan(&cl, &est); errS != nil {
						rowsEx.Close()
						return errS
					}
					if est != p.Modo {
						rowsEx.Close()
						return conflito("estagio_incompativel", fmt.Sprintf("escalada existente na rodada %d está em %q, incompatível com %q", p.Rodada, est, p.Modo), "")
					}
					existentes = append(existentes, cl)
					if !setPed[cl] {
						faltEx = append(faltEx, cl)
					}
				}
				rowsEx.Close()
				if errEx := rowsEx.Err(); errEx != nil {
					return errEx
				}
				if len(existentes) == 0 {
					return conflito("escalada_inexistente_na_rodada", fmt.Sprintf("não existe escalada técnica prévia na rodada %d da PR %s para incorporar classe tardia", p.Rodada, p.PRURL), "registre a escalada normal sem --incorporar-tardia")
				}
				if len(faltEx) > 0 {
					return conflito("conjunto_escalada_incompleto", fmt.Sprintf("incorporação tardia na escalada da rodada %d precisa manter todas as classes já incluídas (faltando: %s)", p.Rodada, strings.Join(faltEx, ", ")), "")
				}
			}
			var rowsP *sql.Rows
			var errP error
			if usaTrocarExecutor(ctx) {
				rowsP, errP = tx.QueryContext(ctx, `SELECT classe_causa FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND status = 'aberta' AND natureza = 'tecnica' AND estagio IN (?, ?)
					ORDER BY classe_causa`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, EstagioAnalisePendente, EstagioRedesenhoTecnico)
			} else {
				rowsP, errP = tx.QueryContext(ctx, `SELECT classe_causa FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND status = 'aberta' AND natureza = 'tecnica' AND estagio = ?
					ORDER BY classe_causa`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, EstagioAnalisePendente)
			}
			if errP != nil {
				return errP
			}
			var espP []string
			for rowsP.Next() {
				var cl string
				if errS := rowsP.Scan(&cl); errS != nil {
					rowsP.Close()
					return errS
				}
				espP = append(espP, cl)
			}
			rowsP.Close()
			if errP := rowsP.Err(); errP != nil {
				return errP
			}
			if len(espP) > 0 {
				setPed := map[string]bool{}
				for _, cl := range p.Classes {
					setPed[cl] = true
				}
				var falt []string
				for _, cl := range espP {
					if !setPed[cl] {
						falt = append(falt, cl)
					}
				}
				if len(falt) > 0 {
					return conflito("conjunto_escalada_incompleto",
						fmt.Sprintf("escalada técnica precisa cobrir todas as classes em análise pendente na PR %s (faltando: %s)", p.PRURL, strings.Join(falt, ", ")),
						"inclua todas as classes técnicas pendentes na mesma intervenção")
				}
			}
		}

		episodios := make([]RevisaoClasseDecisao, 0, len(p.Classes))
		todosReplay := true
		algumMatchPayload := false
		novasNaEscalada := 0
		for _, cl := range p.Classes {
			row := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?
				ORDER BY sequencia DESC LIMIT 1`,
				alvo.Projeto, alvo.Ref, ciclo, p.PRURL, cl)
			d, errD := scanDecisaoClasse(row.Scan)
			if errD == sql.ErrNoRows {
				return naoEncontrado(fmt.Sprintf("nenhum episódio técnico aberto para classe %q em %s", cl, alvo.Chave()), "")
			}
			if errD != nil {
				return errD
			}
			if d.Natureza != NaturezaRecorrenciaTecnica || d.Status != StatusDecisaoClasseAberta {
				return conflito("episodio_incompativel", fmt.Sprintf("episódio %s não é técnico aberto", d.EscaladaCodigo), "")
			}
			// P3 (B6/R6): troca_executor JAMAIS pode apontar para o próprio executor de origem do redesenho!
			if p.Modo == EstagioTrocaExecutor && d.RedesenhoJSON != nil && strings.TrimSpace(*d.RedesenhoJSON) != "" {
				var rOrig RedesenhoTecnico
				if json.Unmarshal([]byte(*d.RedesenhoJSON), &rOrig) == nil {
					if strings.EqualFold(strings.TrimSpace(rOrig.ExecutorModelo), strings.TrimSpace(p.NovoExecutorModelo)) &&
						strings.EqualFold(strings.TrimSpace(rOrig.ExecutorFamilia), strings.TrimSpace(p.NovoExecutorFamilia)) {
						return conflito("troca_para_mesmo_executor",
							fmt.Sprintf("troca_executor declarou o mesmo executor de origem %q (%s) do redesenho da classe %q", rOrig.ExecutorModelo, rOrig.ExecutorFamilia, d.ClasseCausa),
							"selecione e registre contrato vigente de novo executor distinto antes de registrar troca_executor")
					}
				}
			}
			if d.Estagio == p.Modo && d.EscaladaTecnicaJSON != nil && *d.EscaladaTecnicaJSON == payloadStr {
				algumMatchPayload = true
				episodios = append(episodios, d)
				continue
			}
			todosReplay = false
			if p.Modo == EstagioImpedido {
				if d.Estagio != EstagioAnalisePendente && d.Estagio != EstagioRedesenhoTecnico && d.Estagio != EstagioAnaliseIndependente && d.Estagio != EstagioTrocaExecutor {
					return conflito("estagio_incompativel", fmt.Sprintf("episódio %s em estágio %q não pode transicionar para impedido", d.EscaladaCodigo, d.Estagio), "")
				}
			} else {
				jaNaMesmaRodada := p.IncorporarTardia && d.Estagio == p.Modo && d.RodadaEscaladaTecnica != nil && *d.RodadaEscaladaTecnica == p.Rodada
				elegivelEscalada := d.Estagio == EstagioAnalisePendente || (usaTrocarExecutor(ctx) && d.Estagio == EstagioRedesenhoTecnico)
				if elegivelEscalada {
					if d.TentativasPosRedesenho >= 1 {
						return conflito("limite_tentativas_pos_redesenho", fmt.Sprintf("episódio %s já consumiu a tentativa única após redesenho; registre impedimento", d.EscaladaCodigo), "")
					}
					novasNaEscalada++
				} else if !jaNaMesmaRodada {
					return conflito("estagio_incompativel", fmt.Sprintf("episódio %s está em %q (esperado analise_pendente)", d.EscaladaCodigo, d.Estagio), "")
				}
			}
			episodios = append(episodios, d)
		}
		if (todosReplay || (p.Modo != EstagioImpedido && p.IncorporarTardia && novasNaEscalada == 0 && algumMatchPayload)) && len(episodios) > 0 {
			out = episodios
			return nil
		}
		if p.Modo != EstagioImpedido && p.IncorporarTardia && novasNaEscalada == 0 {
			return conflito("escalada_divergente_sem_classe_nova",
				fmt.Sprintf("escalada da rodada %d já cobre todas as classes informadas (%s); não é permitido sobrescrever evidência sem classe tardia nova", p.Rodada, strings.Join(p.Classes, ", ")),
				"repita o payload idêntico para replay ou inclua uma nova classe técnica tardia")
		}

		// B7: no máximo UMA transição efetiva de escalada técnica por (projeto, ref, ciclo, pr_url, rodada).
		if p.Modo != EstagioImpedido && !p.IncorporarTardia {
			var exEscID int64
			errJa := tx.QueryRowContext(ctx, `SELECT id FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND rodada_escalada_tecnica = ?
				LIMIT 1`, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, p.Rodada).Scan(&exEscID)
			if errJa == nil {
				return conflito("transicao_tecnica_ja_registrada_na_rodada",
					fmt.Sprintf("já existe escalada técnica registrada na rodada %d da PR %s; apenas uma transição efetiva é permitida por rodada", p.Rodada, p.PRURL),
					"feche a triagem completa antes da escalada única ou use --incorporar-tardia para consolidar classe tardia")
			} else if !semLinha(errJa) {
				return errJa
			}
		}

		// B7: valida rodada observada e evita rodada futura artificial na escalada técnica.
		rodadasObs := make(map[int64]int, len(episodios))
		for _, d := range episodios {
			var maxRod int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rodada), 0) FROM revisao_achado
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND classe_causa = ?`,
				alvo.Projeto, alvo.Ref, ciclo, p.PRURL, d.ClasseCausa).Scan(&maxRod); err != nil {
				return err
			}
			if maxRod == 0 || p.Rodada != maxRod {
				return conflito("rodada_divergente", fmt.Sprintf("escalada da classe %q declarou rodada %d, mas a rodada observada nos achados é %d", d.ClasseCausa, p.Rodada, maxRod), "informe exatamente a rodada observada na Central")
			}
			rodadasObs[d.ID] = maxRod
		}
		agora := s.agora()
		for _, d := range episodios {
			rodRef := rodadasObs[d.ID]
			if p.Modo == EstagioImpedido {
				if d.OndaID != alvo.ondaID {
					return conflito("onda_divergente", "classe pertence a outra onda", "")
				}
				if _, err := s.abrirEsperaTx(ctx, tx, alvo, EsperaTecnica{Origem: origemClasse, OrigemID: d.ID, Ciclo: ciclo, Rodada: rodRef, PRURL: p.PRURL, Classe: d.ClasseCausa, ConducaoTecnica: conducao}); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
					SET estagio = ?, escalada_tecnica_json = ?, impedimento = ?, responsavel = ?, proxima_acao = ?, atualizada_em = ?
					WHERE id = ?`,
					EstagioImpedido, payloadStr, p.Impedimento, p.Responsavel, p.ProximaAcao, agora, d.ID); err != nil {
					return err
				}
			} else {
				// P6 (R6): ao ampliar com IncorporarTardia, PRESERVA o resultado da análise anterior das
				// classes já escaladas na rodada (jamais sobrescreve resultado anterior de A com complemento de B)!
				if p.IncorporarTardia && d.Estagio == p.Modo && d.RodadaEscaladaTecnica != nil && *d.RodadaEscaladaTecnica == p.Rodada {
					out = append(out, d)
					continue
				}
				if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
					SET estagio = ?, escalada_tecnica_json = ?, rodada_escalada_tecnica = ?, tentativas_pos_redesenho = tentativas_pos_redesenho + 1,
					    responsavel = ?, proxima_acao = ?, atualizada_em = ?
					WHERE id = ?`,
					p.Modo, payloadStr, rodRef, p.Responsavel, p.ProximaAcao, agora, d.ID); err != nil {
					return err
				}
			}
			row2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+` FROM revisao_classe_decisao WHERE id = ?`, d.ID)
			d2, errD2 := scanDecisaoClasse(row2.Scan)
			if errD2 != nil {
				return errD2
			}
			out = append(out, d2)
		}
		tipoEv := "us.classe_escalada_tecnica"
		if p.Modo == EstagioImpedido {
			tipoEv = "us.classe_impedimento"
		}
		det := map[string]any{
			"ciclo":        ciclo,
			"rodada":       p.Rodada,
			"pr_url":       p.PRURL,
			"modo":         p.Modo,
			"classes":      p.Classes,
			"responsavel":  p.Responsavel,
			"proxima_acao": p.ProximaAcao,
		}
		if p.Impedimento != "" {
			det["impedimento"] = p.Impedimento
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: tipoEv, detalhe: det,
		})
	})
	return out, err
}

// ReconciliarClassesTecnicas executa a migração seletiva e atômica de episódios legados
// puramente técnicos sem resposta humana, preservando 100% do histórico, vínculos e qualquer
// pendência respondida ou genuinamente humana (US #158 C5).
func (s *Store) ReconciliarClassesTecnicas(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoReconciliacaoTecnica) (ResultadoReconciliacaoTecnica, error) {
	p.OpID = strings.TrimSpace(p.OpID)
	if p.OpID == "" || len(p.OpID) > 120 {
		return ResultadoReconciliacaoTecnica{}, uso("--op-id obrigatório (1 a 120 caracteres)", "")
	}
	if p.Ciclo != nil && *p.Ciclo < 1 {
		return ResultadoReconciliacaoTecnica{}, uso("--ciclo precisa ser 1 ou mais", "")
	}
	if p.Rodada < 1 {
		return ResultadoReconciliacaoTecnica{}, uso("--rodada precisa ser 1 ou mais", "")
	}
	var err error
	if p.PRURL, err = normalizarPRURL(p.PRURL); err != nil {
		return ResultadoReconciliacaoTecnica{}, err
	}
	p.Motivo = strings.TrimSpace(p.Motivo)
	if p.Motivo == "" {
		return ResultadoReconciliacaoTecnica{}, uso("--motivo obrigatório", "")
	}
	if len(p.Itens) == 0 {
		return ResultadoReconciliacaoTecnica{}, uso("lista explícita de itens obrigatória para reconciliação seletiva", "")
	}
	itensOrd := make([]ItemReconciliacao, len(p.Itens))
	copy(itensOrd, p.Itens)
	sort.Slice(itensOrd, func(i, j int) bool { return itensOrd[i].EscaladaCodigo < itensOrd[j].EscaladaCodigo })

	var out ResultadoReconciliacaoTecnica
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if p.Ciclo != nil {
			ciclo = *p.Ciclo
		}

		// B8: hash inclui projeto, ref e ciclo além de PR, rodada, motivo e itens.
		hashBytes, _ := json.Marshal(struct {
			Projeto string
			Ref     int
			Ciclo   int
			PR      string
			Rodada  int
			Motivo  string
			Itens   []ItemReconciliacao
		}{alvo.Projeto, alvo.Ref, ciclo, p.PRURL, p.Rodada, p.Motivo, itensOrd})
		sum := sha256.Sum256(hashBytes)
		payloadHash := hex.EncodeToString(sum[:])

		// Idempotência por OpID para retry após commit incerto (B8: replay NUNCA sinaliza novo encaminhamento!).
		var hashEx, resEx string
		errOp := tx.QueryRowContext(ctx, `SELECT payload_hash, resultado_json FROM reconciliacao_lote WHERE op_id = ?`, p.OpID).Scan(&hashEx, &resEx)
		if errOp == nil {
			if hashEx != payloadHash {
				return conflito("reconciliacao_op_divergente", fmt.Sprintf("op_id %q já foi usada com outro conjunto de itens/parâmetros", p.OpID), "use um novo --op-id após releitura")
			}
			if errU := json.Unmarshal([]byte(resEx), &out); errU != nil {
				return errU
			}
			out.Replay = true
			// B8: no replay após perda do retorno, consulta o estado real atual dos episódios reconciliados:
			// se ainda aguardam redesenho técnico (nenhum redesenho foi encaminhado ainda), mantém EncaminharRedesenho=true
			// para permitir o único encaminhamento; após o redesenho ser registrado, devolve false.
			var pendentesRed int
			if errC := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND reconciliacao_op_id = ? AND estagio = ?`,
				alvo.Projeto, alvo.Ref, p.OpID, EstagioRedesenhoTecnico).Scan(&pendentesRed); errC != nil {
				return errC
			}
			out.EncaminharRedesenho = pendentesRed > 0
			return nil
		} else if errOp != sql.ErrNoRows {
			return errOp
		}

		type parValidado struct {
			dec       RevisaoClasseDecisao
			pendNum   int
			pendChave string
		}
		vistosEsc := map[string]bool{}
		vistosPend := map[int]bool{}
		validados := make([]parValidado, 0, len(itensOrd))

		// Fase 1: revalida TODOS os itens antes de qualquer escrita. Qualquer divergência aborta tudo.
		for _, it := range itensOrd {
			escCod := strings.ToLower(strings.TrimSpace(it.EscaladaCodigo))
			if escCod == "" {
				return uso("escalada_codigo vazio na lista de reconciliação", "")
			}
			if vistosEsc[escCod] {
				return uso("escalada_codigo duplicado na lista de reconciliação: "+escCod, "")
			}
			vistosEsc[escCod] = true

			pRef, errP := refs.ParsePend(strings.TrimSpace(it.PendenciaChave))
			if errP != nil {
				return uso(fmt.Sprintf("pendência %q inválida: %v", it.PendenciaChave, errP), "")
			}
			if (pRef.US.Projeto != "" && pRef.US.Projeto != alvo.Projeto) || pRef.US.Ref != alvo.Ref {
				return conflito("escopo_divergente", fmt.Sprintf("pendência %q não pertence à US %s", it.PendenciaChave, alvo.Chave()), "")
			}
			if vistosPend[pRef.Numero] {
				return conflito("vinculo_ambiguo", fmt.Sprintf("pendência #P%d aparece mais de uma vez na reconciliação", pRef.Numero), "")
			}
			vistosPend[pRef.Numero] = true

			row := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
				FROM revisao_classe_decisao
				WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND LOWER(escalada_codigo) = ?`,
				alvo.Projeto, alvo.Ref, ciclo, p.PRURL, escCod)
			d, errD := scanDecisaoClasse(row.Scan)
			if errD == sql.ErrNoRows {
				return conflito("episodio_nao_encontrado", fmt.Sprintf("episódio %q não encontrado em %s ciclo %d (%s)", it.EscaladaCodigo, alvo.Chave(), ciclo, p.PRURL), "releia orq us recorrencia antes de reconciliar")
			}
			if errD != nil {
				return errD
			}
			if d.Status != StatusDecisaoClasseAberta || d.Natureza != NaturezaRecorrenciaHumana {
				return conflito("episodio_nao_elegivel", fmt.Sprintf("episódio %s não é legado aberto de decisão humana (status=%s, natureza=%s)", d.EscaladaCodigo, d.Status, d.Natureza), "")
			}
			// B8: confere rodada da escalada e recusa episódios classificados explicitamente como decisão humana genuína (justificativa != nil).
			if d.EscaladaRodada == nil || *d.EscaladaRodada != p.Rodada {
				rodEsc := 0
				if d.EscaladaRodada != nil {
					rodEsc = *d.EscaladaRodada
				}
				return conflito("rodada_divergente", fmt.Sprintf("episódio %s foi escalado na rodada %d, divergente da rodada auditada %d", d.EscaladaCodigo, rodEsc, p.Rodada), "informe a rodada exata da escalada auditada")
			}
			// B8 (R4/R5): exige proveniência legada comprovada (origem_legada = TRUE),
			// classificação técnica auditada por episódio (elegibilidade_tecnica = 'tecnica_confirmada'
			// com evidência persistida) e ausência de justificativa humana genuína.
			if !d.OrigemLegada {
				return conflito("decisao_humana_genuina", fmt.Sprintf("episódio %s foi criado explicitamente na v16 (não é legado pré-v16) e não pode ser reconciliado como técnico", d.EscaladaCodigo), "preserve a decisão humana da pessoa")
			}
			if d.ElegibilidadeTecnica != ElegibilidadeTecnicaConfirmada || d.AuditoriaTecnicaEvidencia == nil || strings.TrimSpace(*d.AuditoriaTecnicaEvidencia) == "" {
				return conflito("elegibilidade_tecnica_nao_auditada",
					fmt.Sprintf("episódio legado %s está em %q e exige auditoria técnica confirmada com evidência antes da reconciliação", d.EscaladaCodigo, d.ElegibilidadeTecnica),
					"audite e classifique explicitamente o episódio com orq us classe-auditar-legada antes de reconciliar")
			}
			if d.Justificativa != nil && strings.TrimSpace(*d.Justificativa) != "" {
				return conflito("decisao_humana_genuina", fmt.Sprintf("episódio %s possui justificativa explícita de decisão humana genuína e não pode ser reconciliado como técnico", d.EscaladaCodigo), "preserve a decisão humana da pessoa")
			}
			if d.PendenciaNumero == nil || *d.PendenciaNumero != pRef.Numero || d.PendenciaItemCodigo != nil {
				return conflito("vinculo_ambiguo", fmt.Sprintf("episódio %s não está vinculado exclusivamente à pendência simples #P%d", d.EscaladaCodigo, pRef.Numero), "")
			}

			var pTipo string
			var pAberta, pEhLote bool
			var pResp, pRespEm, pRespPor sql.NullString
			var pRespOp sql.NullInt64
			var pRespVer int
			errP2 := tx.QueryRowContext(ctx, `SELECT tipo, aberta, eh_lote, resposta, resposta_opcao, respondida_em, respondida_por, resposta_versao
				FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`,
				alvo.Projeto, alvo.Ref, pRef.Numero).Scan(&pTipo, &pAberta, &pEhLote, &pResp, &pRespOp, &pRespEm, &pRespPor, &pRespVer)
			if errP2 != nil {
				return errP2
			}
			if !pAberta || pEhLote || pTipo != "decisao" {
				return conflito("pendencia_nao_elegivel", fmt.Sprintf("pendência %s/%d#P%d não é decisão simples aberta", alvo.Projeto, alvo.Ref, pRef.Numero), "")
			}
			if pRespVer != it.RespostaVersaoEsperada {
				return conflito("resposta_concorrente", fmt.Sprintf("pendência %s/%d#P%d mudou de versão (%d != %d); abortando reconciliação sem efeitos", alvo.Projeto, alvo.Ref, pRef.Numero, pRespVer, it.RespostaVersaoEsperada), "releia a pendência antes de tentar novamente")
			}
			if pRespEm.Valid || pRespPor.Valid || pRespOp.Valid || (pResp.Valid && strings.TrimSpace(pResp.String) != "") {
				return conflito("resposta_humana_existente", fmt.Sprintf("pendência %s/%d#P%d já possui resposta humana; abortando reconciliação sem efeitos", alvo.Projeto, alvo.Ref, pRef.Numero), "preserve a resposta humana da pessoa")
			}
			var nRespEv int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM evento WHERE projeto = ? AND ref = ? AND tipo = 'pend.responder' AND detalhe::jsonb ->> 'id' = ?`,
				alvo.Projeto, alvo.Ref, refs.PendID(alvo.Ref, pRef.Numero)).Scan(&nRespEv); err != nil {
				return err
			}
			if nRespEv > 0 {
				return conflito("resposta_humana_existente", fmt.Sprintf("pendência %s/%d#P%d possui histórico de resposta humana; abortando reconciliação", alvo.Projeto, alvo.Ref, pRef.Numero), "")
			}
			validados = append(validados, parValidado{
				dec:       d,
				pendNum:   pRef.Numero,
				pendChave: fmt.Sprintf("%s/%d#P%d", alvo.Projeto, alvo.Ref, pRef.Numero),
			})
		}

		// Fase 2: aplica atomicamente a reclassificação técnica + encerramento administrativo sem tocar em campos de resposta.
		agora := s.agora()
		out = ResultadoReconciliacaoTecnica{
			OpID:                 p.OpID,
			US:                   alvo.Chave(),
			Ciclo:                ciclo,
			PRURL:                p.PRURL,
			Reconciliados:        make([]RevisaoClasseDecisao, 0, len(validados)),
			PendenciasEncerradas: make([]string, 0, len(validados)),
			EncaminharRedesenho:  true,
		}
		for _, v := range validados {
			if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
				SET natureza = ?, estagio = ?, reconciliacao_op_id = ?, reconciliacao_motivo = ?, atualizada_em = ?
				WHERE id = ?`,
				NaturezaRecorrenciaTecnica, EstagioRedesenhoTecnico, p.OpID, p.Motivo, agora, v.dec.ID); err != nil {
				return err
			}
			// Encerramento administrativo: NÃO altera resposta, resposta_opcao, respondida_em nem respondida_por!
			if _, err := tx.ExecContext(ctx, `UPDATE pendencia
				SET aberta = FALSE, resolvida_em = ?, encerramento_admin_motivo = ?, encerramento_admin_op_id = ?
				WHERE projeto = ? AND ref = ? AND numero = ? AND aberta = TRUE AND respondida_em IS NULL AND resposta_versao = 0`,
				agora, p.Motivo, p.OpID, alvo.Projeto, alvo.Ref, v.pendNum); err != nil {
				return err
			}
			row2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+` FROM revisao_classe_decisao WHERE id = ?`, v.dec.ID)
			d2, errD2 := scanDecisaoClasse(row2.Scan)
			if errD2 != nil {
				return errD2
			}
			out.Reconciliados = append(out.Reconciliados, d2)
			out.PendenciasEncerradas = append(out.PendenciasEncerradas, v.pendChave)
		}

		resBytes, err := json.Marshal(out)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reconciliacao_lote
			(op_id, projeto, ref, ciclo, pr_url, payload_hash, resultado_json, criada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			p.OpID, alvo.Projeto, alvo.Ref, ciclo, p.PRURL, payloadHash, string(resBytes), agora); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.classe_reconciliada",
			detalhe: map[string]any{
				"op_id":                 p.OpID,
				"ciclo":                 ciclo,
				"rodada":                p.Rodada,
				"pr_url":                p.PRURL,
				"motivo":                p.Motivo,
				"pendencias_encerradas": out.PendenciasEncerradas,
			},
		})
	})
	return out, err
}

// bloqueioPendenciaERecorrencia centraliza a guarda usada nos dois caminhos de retomada
// (criação de tentativa e confirmação pré-envio) para pendências simples, itens de lote sem
// resposta ou divergentes, decisões humanas abertas e estágios técnicos que exigem redesenho,
// análise independente ou impedimento (US #158 C1–C3).
func bloqueioPendenciaERecorrencia(ctx context.Context, tx *tx, onda int64, projeto string, ref, cicloAtual int) (ResultadoRetomada, bool, error) {
	var pendAberta int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia
		WHERE projeto = ? AND ref = ? AND aberta = TRUE AND eh_lote = FALSE AND respondida_em IS NULL`,
		projeto, ref).Scan(&pendAberta); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if pendAberta > 0 {
		return ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "pendencia_aberta"}, true, nil
	}
	var itemPendente int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item i
		JOIN pendencia p ON p.projeto = i.projeto AND p.ref = i.ref AND p.numero = i.pendencia_numero
		WHERE i.projeto = ? AND i.ref = ? AND p.aberta = TRUE AND p.eh_lote = TRUE
		  AND (i.respondida_em IS NULL OR i.divergencia_pos_consumo = TRUE)`,
		projeto, ref).Scan(&itemPendente); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if itemPendente > 0 {
		return ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "pendencia_aberta"}, true, nil
	}
	// B3: item de lote respondido com veto ou adiamento também mantém a retomada bloqueada!
	rowsVet, errVet := tx.QueryContext(ctx, `SELECT i.opcoes, i.resposta_opcao, i.resposta_texto FROM pendencia_item i
		JOIN pendencia p ON p.projeto = i.projeto AND p.ref = i.ref AND p.numero = i.pendencia_numero
		WHERE i.projeto = ? AND i.ref = ? AND p.aberta = TRUE AND p.eh_lote = TRUE AND i.respondida_em IS NOT NULL`,
		projeto, ref)
	if errVet != nil {
		return ResultadoRetomada{}, false, errVet
	}
	vetadoOuAdiado := false
	for rowsVet.Next() {
		var opJSON string
		var opResp sql.NullInt64
		var txtResp sql.NullString
		if errS := rowsVet.Scan(&opJSON, &opResp, &txtResp); errS != nil {
			rowsVet.Close()
			return ResultadoRetomada{}, false, errS
		}
		veta, _ := efeitoVetoDaEscolha(txtResp, opResp, sql.NullString{String: opJSON, Valid: true})
		o, ehOp, existe, _ := escolhaHumana(txtResp, opResp, sql.NullString{String: opJSON, Valid: true})
		adiado := ehOp && existe && classificarOpcao(o, "").Efeito == EfeitoNenhum
		if veta || adiado {
			vetadoOuAdiado = true
			break
		}
	}
	rowsVet.Close()
	if errVet := rowsVet.Err(); errVet != nil {
		return ResultadoRetomada{}, false, errVet
	}
	if vetadoOuAdiado {
		return ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "decisao_vetada_ou_adiada"}, true, nil
	}
	var decHumanaAberta int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta' AND natureza = 'decisao_humana'`,
		projeto, ref, cicloAtual).Scan(&decHumanaAberta); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if decHumanaAberta > 0 {
		return ResultadoRetomada{Autorizada: false, Acao: "aguardar_decisao", BloqueiaApenasUS: true, Impedimento: "decisao_classe_aberta"}, true, nil
	}
	var tecImpedido int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta' AND onda_id=? AND natureza = 'tecnica' AND estagio = ?`,
		projeto, ref, cicloAtual, onda, EstagioImpedido).Scan(&tecImpedido); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if tecImpedido > 0 {
		return ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "impedimento_tecnico_recorrencia"}, true, nil
	}
	var tecPendente int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisao_classe_decisao
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND status = 'aberta' AND onda_id=? AND natureza = 'tecnica' AND estagio IN (?, ?)`,
		projeto, ref, cicloAtual, onda, EstagioRedesenhoTecnico, EstagioAnalisePendente).Scan(&tecPendente); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if tecPendente > 0 {
		return ResultadoRetomada{Autorizada: false, Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "redesenho_ou_analise_pendente"}, true, nil
	}
	var espera bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM espera_tecnica WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND encerrada_em IS NULL)`, onda, projeto, ref, cicloAtual).Scan(&espera); err != nil {
		return ResultadoRetomada{}, false, err
	}
	if espera {
		return ResultadoRetomada{Acao: "impedimento", BloqueiaApenasUS: true, Impedimento: "espera_tecnica"}, true, nil
	}
	return ResultadoRetomada{}, false, nil
}

// AuditarLegadaTecnica registra a classificação técnica auditada de um episódio legado migrado
// (origem_legada = TRUE) antes de qualquer reconciliação seletiva (P2/B8 R5).
func (s *Store) AuditarLegadaTecnica(ctx context.Context, coord *Coordenador, ref refs.US, p AuditoriaLegada) (RevisaoClasseDecisao, error) {
	if p.Ciclo != nil && *p.Ciclo < 1 {
		return RevisaoClasseDecisao{}, uso("--ciclo precisa ser 1 ou mais", "")
	}
	var err error
	if p.PRURL, err = normalizarPRURL(p.PRURL); err != nil {
		return RevisaoClasseDecisao{}, err
	}
	escCod := strings.ToLower(strings.TrimSpace(p.EscaladaCodigo))
	if escCod == "" {
		return RevisaoClasseDecisao{}, uso("--escalada obrigatória", "")
	}
	cls := strings.ToLower(strings.TrimSpace(p.Classificacao))
	if cls != ElegibilidadeTecnicaConfirmada && cls != ElegibilidadeHumanaGenuina && cls != ElegibilidadeAmbigua {
		return RevisaoClasseDecisao{}, uso(fmt.Sprintf("--classificacao %q inválida", p.Classificacao), "use tecnica_confirmada, humana_genuina ou ambigua")
	}
	ev := strings.TrimSpace(p.Evidencia)
	if ev == "" {
		return RevisaoClasseDecisao{}, uso("--evidencia obrigatória para auditoria de elegibilidade legada", "")
	}
	var out RevisaoClasseDecisao
	err = s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
			return err
		}
		ciclo := cicloAtual
		if p.Ciclo != nil {
			ciclo = *p.Ciclo
		}
		row := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+`
			FROM revisao_classe_decisao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND pr_url = ? AND LOWER(escalada_codigo) = ?`,
			alvo.Projeto, alvo.Ref, ciclo, p.PRURL, escCod)
		d, errD := scanDecisaoClasse(row.Scan)
		if errD == sql.ErrNoRows {
			return naoEncontrado(fmt.Sprintf("episódio %q não encontrado em %s ciclo %d (%s)", p.EscaladaCodigo, alvo.Chave(), ciclo, p.PRURL), "")
		}
		if errD != nil {
			return errD
		}
		if !d.OrigemLegada {
			return conflito("episodio_nao_legado", fmt.Sprintf("episódio %s não é legado pré-v16 e não aceita auditoria legada", d.EscaladaCodigo), "")
		}
		if d.Status != StatusDecisaoClasseAberta {
			return conflito("episodio_nao_aberto", fmt.Sprintf("episódio %s não está aberto (%s)", d.EscaladaCodigo, d.Status), "")
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
			SET elegibilidade_tecnica = ?, auditoria_tecnica_evidencia = ?, atualizada_em = ?
			WHERE id = ?`, cls, ev, agora, d.ID); err != nil {
			return err
		}
		row2 := tx.QueryRowContext(ctx, `SELECT `+colsDecisaoClasse+` FROM revisao_classe_decisao WHERE id = ?`, d.ID)
		out, err = scanDecisaoClasse(row2.Scan)
		if err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "us.classe_legada_auditada",
			detalhe: map[string]any{
				"ciclo":           ciclo,
				"pr_url":          p.PRURL,
				"escalada_codigo": d.EscaladaCodigo,
				"classificacao":   cls,
				"evidencia":       ev,
			},
		})
	})
	return out, err
}
