package central

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Valores aceitos para o status de uma US e o papel do pane que a conduz.
var (
	Status = []string{"wait", "plan", "exec", "rev", "done"}
	Papeis = []string{"planejamento", "implementacao", "revisao"}
)

// US é uma User Story dentro de uma onda.
type US struct {
	ID              string             `json:"id"`    // TG-215
	Chave           string             `json:"chave"` // projeto/215
	Projeto         string             `json:"projeto"`
	Ref             int                `json:"ref"`
	OndaID          int64              `json:"onda_id"`
	Posicao         int                `json:"posicao"`
	DependeDe       []string           `json:"depende_de"`
	Status          string             `json:"status"`
	Ciclo           int                `json:"ciclo"`
	PaneID          *string            `json:"pane_id"`
	Papel           *string            `json:"papel"`
	Rodada          *int               `json:"rodada"`
	Modelo          *string            `json:"modelo"`           // id do modelo do pane, ex. "claude-fable-5-2"
	Esforco         *string            `json:"esforco"`          // nível de esforço do pane, ex. "medium"
	ModeloExecutor  *string            `json:"modelo_executor"`  // id do modelo do executor (implementacao)
	EsforcoExecutor *string            `json:"esforco_executor"` // nível de esforço do executor
	ModeloRevisor   *string            `json:"modelo_revisor"`   // id do modelo do revisor (revisao)
	EsforcoRevisor  *string            `json:"esforco_revisor"`  // nível de esforço do revisor
	EsperaMotivo    *string            `json:"espera_motivo"`    // por que a US espera (bloqueio externo); nulo sem motivo
	AtualizadoEm    string             `json:"atualizado_em"`
	MRs             []MR               `json:"mrs"`
	Pendencias      []Pendencia        `json:"pendencias"`
	Revisoes        []RevisaoRodada    `json:"revisoes"`
	Telemetria      []EventoTelemetria `json:"telemetria"`
	Herdr           *Herdr             `json:"herdr"` // nulo sem pane
	Taiga           Taiga              `json:"taiga"`
	// Spec é a spec registrada da US com o estado; nula sem registro.
	Spec *SpecUS `json:"spec"`
}

func (s *Store) carregarUS(ctx context.Context, q querier, clause string, args ...any) ([]US, error) {
	rows, err := q.QueryContext(ctx, `SELECT projeto, ref, onda_id, posicao, status, ciclo, pane_id, papel, rodada, modelo, esforco, modelo_executor, esforco_executor, modelo_revisor, esforco_revisor, espera_motivo, atualizado_em FROM us `+clause+` ORDER BY onda_id, posicao`, args...)
	if err != nil {
		return nil, err
	}
	us := []US{}
	for rows.Next() {
		var u US
		if err := rows.Scan(&u.Projeto, &u.Ref, &u.OndaID, &u.Posicao, &u.Status, &u.Ciclo, &u.PaneID, &u.Papel, &u.Rodada, &u.Modelo, &u.Esforco, &u.ModeloExecutor, &u.EsforcoExecutor, &u.ModeloRevisor, &u.EsforcoRevisor, &u.EsperaMotivo, &u.AtualizadoEm); err != nil {
			rows.Close()
			return nil, err
		}
		u.ID, u.Chave = refs.Exibir(u.Ref), refs.US{Projeto: u.Projeto, Ref: u.Ref}.Chave()
		us = append(us, u)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	herdr := novoHerdrPorMaquina(q)
	for i := range us {
		u := &us[i]
		// O pane é da máquina e do domínio de sessão em que a onda executa (B7).
		var maquina int64
		var rt, canal, coreID string
		if s.ultima < 33 {
			if err := q.QueryRowContext(ctx, `SELECT COALESCE(maquina_id, 0) FROM onda WHERE id = ?`, u.OndaID).Scan(&maquina); err != nil {
				return nil, err
			}
		} else {
			if err := q.QueryRowContext(ctx, `SELECT COALESCE(maquina_id, 0), runtime, canal_runtime, core_id FROM onda WHERE id = ?`, u.OndaID).Scan(&maquina, &rt, &canal, &coreID); err != nil {
				return nil, err
			}
		}
		h, err := herdr.deSessao(ctx, maquina, rt, canal, coreID)
		if err != nil {
			return nil, err
		}
		u.Herdr = h.pane(u.PaneID)
		if u.Taiga, err = carregarTaiga(ctx, q, u.Chave); err != nil {
			return nil, err
		}
		if u.DependeDe, err = carregarDeps(ctx, q, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
		if u.MRs, err = carregarMRs(ctx, q, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
		if u.Spec, err = carregarSpec(ctx, q, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
		if u.Pendencias, err = carregarPendencias(ctx, q, `WHERE p.projeto = ? AND p.ref = ?`, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
		if u.Revisoes, err = s.carregarRevisoesUS(ctx, q, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
		if u.Telemetria, err = carregarTelemetriaUS(ctx, q, u.Projeto, u.Ref); err != nil {
			return nil, err
		}
	}
	return us, nil
}

func carregarDeps(ctx context.Context, q querier, projeto string, ref int) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.dep_projeto, d.dep_ref FROM dependencia d LEFT JOIN us ON us.projeto = d.dep_projeto AND us.ref = d.dep_ref
		WHERE d.projeto = ? AND d.ref = ? ORDER BY us.posicao, d.dep_projeto, d.dep_ref`, projeto, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	deps := []string{}
	for rows.Next() {
		var d refs.US
		if err := rows.Scan(&d.Projeto, &d.Ref); err != nil {
			return nil, err
		}
		deps = append(deps, d.Chave())
	}
	return deps, rows.Err()
}

// usAlvo é a US resolvida, com o coordenador da onda para registrar o evento e o dono dela.
type usAlvo struct {
	refs.US
	ondaID      int64
	coordenador string
	dono        string
}

// resolverUS acha a US de uma referência. Com projeto, procura direto. Sem projeto (`TG-312`),
// procura a ref em todos os projetos; havendo mais de uma, fica com a que está numa onda aberta
// do coordenador corrente e, se ainda sobrar mais de uma, com a do projeto padrão dele. O que
// continuar ambíguo é o erro ref_ambigua. A US de onda que quem pede não vê é como a que não
// existe: não é candidata nem aparece nos erros.
func resolverUS(ctx context.Context, q querier, u refs.US, coord *Coordenador) (usAlvo, error) {
	where, args := `WHERE us.ref = ?`, []any{u.Ref}
	if u.Projeto != "" {
		where, args = where+` AND us.projeto = ?`, append(args, u.Projeto)
	}
	filtro, extra := condicaoDono(ctx, "onda.dono_id")
	where, args = where+filtro, append(args, extra...)
	rows, err := q.QueryContext(ctx, `SELECT us.projeto, us.onda_id, onda.coordenador, COALESCE(onda.dono_id, ''), onda.encerrada_em IS NULL FROM us JOIN onda ON onda.id = us.onda_id `+where+` ORDER BY us.projeto`, args...)
	if err != nil {
		return usAlvo{}, err
	}
	type cand struct {
		usAlvo
		aberta bool
	}
	var cs []cand
	for rows.Next() {
		c := cand{usAlvo: usAlvo{US: refs.US{Ref: u.Ref}}}
		if err := rows.Scan(&c.Projeto, &c.ondaID, &c.coordenador, &c.dono, &c.aberta); err != nil {
			rows.Close()
			return usAlvo{}, err
		}
		cs = append(cs, c)
	}
	if err := rows.Close(); err != nil {
		return usAlvo{}, err
	}
	if len(cs) == 0 {
		return usAlvo{}, naoEncontrado(u.Chave()+" não está em nenhuma onda", "inclua a US numa onda com orq onda criar … --us "+fmt.Sprint(u.Ref))
	}
	filtrar := func(ok func(cand) bool) {
		var f []cand
		for _, c := range cs {
			if ok(c) {
				f = append(f, c)
			}
		}
		if len(f) > 0 {
			cs = f
		}
	}
	if len(cs) > 1 && coord != nil {
		filtrar(func(c cand) bool { return c.aberta && c.coordenador == coord.Nome })
		if len(cs) > 1 && coord.ProjetoPadrao != nil {
			filtrar(func(c cand) bool { return c.Projeto == *coord.ProjetoPadrao })
		}
	}
	if len(cs) > 1 {
		chaves := make([]string, len(cs))
		for i, c := range cs {
			chaves[i] = c.US.Chave()
		}
		return usAlvo{}, &output.Error{Code: "ref_ambigua", Cause: fmt.Sprintf("%s existe em mais de um projeto: %s", refs.Exibir(u.Ref), strings.Join(chaves, ", ")), Recovery: "use projeto/ref, ex. " + chaves[0], Exit: output.ExitUsage}
	}
	return cs[0].usAlvo, nil
}

// operarUS é resolverUS para quem vai operar a US: só o dono da onda dela.
func operarUS(ctx context.Context, q querier, u refs.US, coord *Coordenador) (usAlvo, error) {
	alvo, err := resolverUS(ctx, q, u, coord)
	if err != nil {
		return usAlvo{}, err
	}
	if !ehDono(ctx, alvo.dono) {
		return usAlvo{}, somenteComunicacao(alvo.Chave())
	}
	return alvo, nil
}

// MudancaStatus são os dados de orq us status; ponteiro nulo mantém o valor gravado.
type MudancaStatus struct {
	Status string
	Pane   *string
	Papel  *string
	Rodada *int
	// Modelo e Esforco são os do pane atual da US (id do modelo e nível de esforço).
	Modelo  *string
	Esforco *string
	Forcar  bool
	// Achados, CausaRetorno, SHA, ReservaID e Geracao permitem registrar a rodada de revisão na transição (US #87 / #144).
	Achados      *AchadosRevisao `json:"achados,omitempty"`
	CausaRetorno *string         `json:"causa_retorno,omitempty"`
	SHA          *string         `json:"sha,omitempty"`
	ReservaID    *int64          `json:"reserva_id,omitempty"`
	Geracao      *int64          `json:"geracao,omitempty"`
}

// papelDoModelo decide a qual papel da US pertence o --modelo/--esforco informado:
// usa --papel quando explícito; senão, infere do status (exec → implementacao, rev → revisao,
// done → papel gravado).
func papelDoModelo(m MudancaStatus, atual US) string {
	if m.Papel != nil {
		return *m.Papel
	}
	switch m.Status {
	case "exec":
		return "implementacao"
	case "rev":
		return "revisao"
	case "done":
		if atual.Papel != nil {
			return *atual.Papel
		}
	}
	return ""
}

// AtualizarStatus muda o status da US e, se vierem, o pane, o papel e a rodada. Toda transição
// é livre, inclusive as idas e voltas entre exec e rev, menos sair de done, que exige Forcar.
// Sem nada a mudar, não grava nem gera evento (Alterada = false).
func (s *Store) AtualizarStatus(ctx context.Context, coord *Coordenador, ref refs.US, m MudancaStatus) (US, bool, error) {
	if !contem(Status, m.Status) {
		return US{}, false, uso(fmt.Sprintf("status %q inválido", m.Status), "use "+strings.Join(Status, ", "))
	}
	if m.Papel != nil && !contem(Papeis, *m.Papel) {
		return US{}, false, uso(fmt.Sprintf("papel %q inválido", *m.Papel), "use "+strings.Join(Papeis, ", "))
	}
	if m.Rodada != nil && *m.Rodada < 1 {
		return US{}, false, uso("--rodada precisa ser 1 ou mais", "")
	}
	if err := validarModelo("--modelo", m.Modelo); err != nil {
		return US{}, false, err
	}
	if err := validarModelo("--esforco", m.Esforco); err != nil {
		return US{}, false, err
	}
	if m.Pane != nil && temControle(*m.Pane) {
		return US{}, false, uso("pane com caractere de controle", "")
	}
	temRevisao := m.Achados != nil || m.CausaRetorno != nil
	if m.SHA != nil && !temRevisao {
		return US{}, false, uso("--sha em us status exige --achados ou --causa-retorno", "para registrar uma rodada de revisão, use orq us revisao")
	}
	var resultadoRev string
	if temRevisao {
		switch m.Status {
		case "done":
			resultadoRev = "aprovada"
		case "exec":
			resultadoRev = "devolvida"
		default:
			return US{}, false, uso(fmt.Sprintf("--achados/--causa-retorno em us status só valem para exec ou done (recebeu %s)", m.Status), "use orq us revisao para registrar outros resultados")
		}
		if err := validarAchados(m.Achados); err != nil {
			return US{}, false, err
		}
		var err error
		if m.SHA, err = normalizarSHAOpt(m.SHA); err != nil {
			return US{}, false, err
		}
		if m.CausaRetorno != nil {
			c := strings.ToLower(strings.TrimSpace(*m.CausaRetorno))
			if !contem(CausasRetorno, c) {
				return US{}, false, uso(fmt.Sprintf("--causa-retorno %q inválida", *m.CausaRetorno), "use "+strings.Join(CausasRetorno, ", "))
			}
			if resultadoRev == "aprovada" {
				return US{}, false, uso("--causa-retorno não se aplica a revisão aprovada", "remova --causa-retorno ou use status exec")
			}
			m.CausaRetorno = &c
		}
	}
	var alvo usAlvo
	var errDivergencia error
	alterada := false
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if alvo, err = operarUS(ctx, tx, ref, coord); err != nil {
			return err
		}
		var atual US
		err = tx.QueryRowContext(ctx, `SELECT status, ciclo, pane_id, papel, rodada, modelo, esforco, modelo_executor, esforco_executor, modelo_revisor, esforco_revisor, espera_motivo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&atual.Status, &atual.Ciclo, &atual.PaneID, &atual.Papel, &atual.Rodada, &atual.Modelo, &atual.Esforco, &atual.ModeloExecutor, &atual.EsforcoExecutor, &atual.ModeloRevisor, &atual.EsforcoRevisor, &atual.EsperaMotivo)
		if err != nil {
			return err
		}
		// Autoria (tentativa, papel) e rodada efetiva resolvidas UMA vez, antes de qualquer efeito —
		// inclusive gravar divergência — e usadas por todos os passos seguintes (R16).
		autoria, err := s.resolverAutoriaStatusTx(ctx, tx, alvo, atual, m, temRevisao)
		if err != nil {
			return err
		}
		if autoria.rodadaDaTentativa {
			// US sem rodada: a única rodada possível é a da tentativa identificada, que passa a valer
			// como informada (projeção, diário e rodada da revisão).
			m.Rodada = autoria.rodada
		}
		var rodadaRev int
		if temRevisao {
			if autoria.rodada == nil || *autoria.rodada < 1 {
				return uso("--achados/--causa-retorno exige --rodada", "informe --rodada N (1 ou mais)")
			}
			rodadaRev = *autoria.rodada
		}
		// Classificação e resolução transacional da tentativa produtora ANTES de qualquer efeito,
		// bloqueio de transição, herança ou escrita de divergência (Alternativa 1 / Desenho A).
		efPane := atual.PaneID
		if m.Pane != nil {
			efPane = m.Pane
		}
		efPapel := autoria.papel
		efRodada := autoria.rodada
		resResolvidaID, opStatus, efeito, modResolvido, esfResolvido, errNeg, persistiuDiv, errTx := s.classificarEResolverTentativaStatusTx(ctx, tx, coord, alvo, atual, m, temRevisao, rodadaRev, efPane, efPapel, efRodada, m.Modelo, m.Esforco)
		if errTx != nil {
			return errTx
		}
		if errNeg != nil {
			if persistiuDiv {
				errDivergencia = errNeg
				return nil
			}
			return errNeg
		}
		// US #180 R7: separa inequivocamente a projeção do despacho de operações explícitas do
		// coordenador (inclusive wait + motivo com ou sem ReservaID/Geracao). Só ativa quando
		// existe `despacho:<id>:projecao_us` para o despacho da reserva e o status pedido é o do papel.
		var chaveProjDespacho string
		if m.ReservaID != nil && *m.ReservaID > 0 && m.Geracao != nil && *m.Geracao > 0 && !temRevisao && !m.Forcar && m.Status != "wait" && m.Status != "done" {
			var pularProj bool
			var errProj error
			chaveProjDespacho, pularProj, errProj = s.avaliarProjecaoDespachoTx(ctx, tx, alvo, atual, m)
			if errProj != nil {
				return errProj
			}
			if pularProj {
				return nil
			}
		}
		if efeito == efeitoStatusNoOp {
			if chaveProjDespacho != "" {
				if err := s.concluirProjecaoDespachoTx(ctx, tx, chaveProjDespacho, `{"aplicada":false,"noop":true}`); err != nil {
					return err
				}
			}
			return nil
		}
		if atual.Status == "done" && m.Status != "done" && !m.Forcar {
			return conflito("transicao_invalida", fmt.Sprintf("%s está em done; voltar para %s exige --forcar", alvo.Chave(), m.Status), "repita com --forcar se a US precisa mesmo reabrir")
		}
		if err := s.validarAutorizacaoUSComReservaAtiva(ctx, tx, alvo, atual, m); err != nil {
			return err
		}
		// Entrega do produtor: resolve UMA vez o par (modelo, esforço) via resolverIdentidadeTentativaTx
		// e usa o mesmo resultado na projeção da US, no evento us.status e na rodada. Vale para a
		// entrega combinada (revisor) e para qualquer status identificado (exceto wait) cujo papel
		// coincide com o da tentativa — reconciliando a US pela autoria efetiva mesmo quando o
		// identificador do pane não mudou e sem flags de modelo/esforço (S1 e S2 R16).
		reabrindo := atual.Status == "done" && m.Status != "done"
		novoCiclo := proximoCiclo(atual.Ciclo, reabrindo)
		paneMudou := m.Pane != nil && !iguais(atual.PaneID, m.Pane)
		entregaProdutor := opStatus == opStatusEntregaCombinada
		papelEntrega := "revisao"
		rodadaProdutor := rodadaRev
		if !entregaProdutor && opStatus == opStatusComTentativa && resResolvidaID > 0 && autoria.tentativa != nil &&
			m.Status != "wait" && autoria.papelProdutor == autoria.tentativa.Papel {
			// A rodada efetiva já foi conferida igual à da tentativa na classificação; a decisão do mesmo
			// produtor é procurada nela (S1 R15, S2 R16).
			entregaProdutor = true
			papelEntrega = autoria.tentativa.Papel
			rodadaProdutor = autoria.tentativa.Rodada
		}
		modEfetivo, esfEfetivo := m.Modelo, m.Esforco
		if entregaProdutor {
			modEfetivo, esfEfetivo, err = s.resolverIdentidadeTentativaTx(ctx, tx, alvo.Projeto, alvo.Ref, novoCiclo, papelEntrega, rodadaProdutor, m.ReservaID, m.Geracao, m.Modelo, m.Esforco, modResolvido, esfResolvido, resResolvidaID)
			if err != nil {
				return err
			}
		}
		// Na entrega do produtor o par do papel dele é sempre substituído por inteiro, inclusive por
		// nulo quando desconhecido: troca de produtor nunca carrega o esforço do anterior.
		substituiParDoPapel := entregaProdutor && (m.Papel == nil || *m.Papel == papelEntrega)
		substituiParRevisor := substituiParDoPapel && papelEntrega == "revisao"
		substituiParExecutor := substituiParDoPapel && papelEntrega == "implementacao"
		// O par genérico (modelo, esforco) descreve o pane que conduz a US. Na entrega do produtor e,
		// sob controle 2E, sempre que o pane muda, ele é substituído por inteiro pelo par resolvido —
		// nulo quando desconhecido — para nunca atribuir ao pane novo o modelo do anterior (S2 R15).
		// O fluxo legado, sem controle, mantém a convenção histórica (COALESCE).
		substituiParGenerico := substituiParDoPapel || (opStatus != opStatusLegado && paneMudou)
		detalhe := map[string]any{}
		if atual.Status != m.Status {
			detalhe["de"], detalhe["para"] = atual.Status, m.Status
		}
		if m.Pane != nil && !iguais(atual.PaneID, m.Pane) {
			detalhe["pane_id"] = *m.Pane
		}
		if m.Papel != nil && !iguais(atual.Papel, m.Papel) {
			detalhe["papel"] = *m.Papel
		}
		if m.Rodada != nil && (atual.Rodada == nil || *atual.Rodada != *m.Rodada) {
			detalhe["rodada"] = *m.Rodada
		}
		if modEfetivo != nil && !iguais(atual.Modelo, modEfetivo) {
			detalhe["modelo"] = *modEfetivo
			if atual.Modelo != nil {
				detalhe["modelo_antes"] = *atual.Modelo
			}
		}
		if esfEfetivo != nil && !iguais(atual.Esforco, esfEfetivo) {
			detalhe["esforco"] = *esfEfetivo
		}
		if substituiParGenerico {
			if modEfetivo == nil && atual.Modelo != nil {
				detalhe["modelo"] = nil
				detalhe["modelo_antes"] = *atual.Modelo
			}
			if esfEfetivo == nil && atual.Esforco != nil {
				detalhe["esforco"] = nil
			}
		}
		novoModExec, novoEsfExec := atual.ModeloExecutor, atual.EsforcoExecutor
		novoModRev, novoEsfRev := atual.ModeloRevisor, atual.EsforcoRevisor
		// Só promove o par legado (modelo, esforco) para o papel anterior se o registro for
		// realmente legado (nenhuma coluna por papel preenchida ainda).
		somenteLegado := atual.ModeloExecutor == nil && atual.ModeloRevisor == nil && atual.Modelo != nil
		if modEfetivo != nil || esfEfetivo != nil || substituiParDoPapel {
			// Em entrega controlada (`opStatusEntregaCombinada`), modelo/esforço pertencem
			// ao produtor da revisão (não sobrescrevem o executor). No fluxo legado (`opStatusLegado`),
			// preserva-se a convenção histórica de `papelDoModelo` (ex.: `exec --achados --modelo <exec>`
			// atualiza o executor mantendo a autoria da revisão em `modelo_revisor`, S1 R11).
			papelGravacao := autoria.papelProdutor
			if opStatus == opStatusEntregaCombinada && m.Papel == nil {
				papelGravacao = "revisao"
			}
			switch papelGravacao {
			case "implementacao":
				if somenteLegado && ((atual.Papel != nil && *atual.Papel == "revisao") || (atual.Papel == nil && atual.Status == "rev")) {
					novoModRev, novoEsfRev = atual.Modelo, atual.Esforco
				}
				if substituiParExecutor {
					novoModExec, novoEsfExec = modEfetivo, esfEfetivo
				} else {
					if modEfetivo != nil {
						novoModExec = modEfetivo
					}
					if esfEfetivo != nil {
						novoEsfExec = esfEfetivo
					}
				}
			case "revisao":
				if somenteLegado && ((atual.Papel != nil && *atual.Papel == "implementacao") || (atual.Papel == nil && (atual.Status == "exec" || atual.Status == "done"))) {
					novoModExec, novoEsfExec = atual.Modelo, atual.Esforco
				}
				if substituiParRevisor {
					// Na entrega controlada, substitui o par completo do produtor atual para nunca
					// misturar o modelo da nova tentativa com esforço herdado de rodada anterior (S1 R13).
					novoModRev, novoEsfRev = modEfetivo, esfEfetivo
				} else {
					if modEfetivo != nil {
						novoModRev = modEfetivo
					}
					if esfEfetivo != nil {
						novoEsfRev = esfEfetivo
					}
				}
			}
		}
		if !iguais(atual.ModeloExecutor, novoModExec) {
			if novoModExec != nil {
				detalhe["modelo_executor"] = *novoModExec
			} else if substituiParExecutor {
				detalhe["modelo_executor"] = nil
			}
		}
		if !iguais(atual.EsforcoExecutor, novoEsfExec) {
			if novoEsfExec != nil {
				detalhe["esforco_executor"] = *novoEsfExec
			} else if substituiParExecutor {
				detalhe["esforco_executor"] = nil
			}
		}
		if !iguais(atual.ModeloRevisor, novoModRev) {
			if novoModRev != nil {
				detalhe["modelo_revisor"] = *novoModRev
			} else if substituiParRevisor {
				detalhe["modelo_revisor"] = nil
			}
		}
		if !iguais(atual.EsforcoRevisor, novoEsfRev) {
			if novoEsfRev != nil {
				detalhe["esforco_revisor"] = *novoEsfRev
			} else if substituiParRevisor {
				detalhe["esforco_revisor"] = nil
			}
		}
		// O motivo vale para a US que espera: sair de wait o limpa, com o evento us.espera na
		// mesma transação (um motivo esquecido mostraria o oposto do que acontece).
		limpaEspera := m.Status != "wait" && atual.EsperaMotivo != nil
		if reabrindo {
			detalhe["forcado"] = true
			detalhe["ciclo"] = novoCiclo
		}
		if len(detalhe) > 0 || limpaEspera {
			detalhe["status"] = m.Status
			alterada = true
			if limpaEspera {
				if _, err = tx.ExecContext(ctx, `UPDATE us SET espera_motivo = NULL WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref); err != nil {
					return err
				}
				if err = s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.espera", detalhe: map[string]any{"limpou": true, "motivo_antes": *atual.EsperaMotivo, "motivo_da_limpeza": "a US saiu de wait (" + m.Status + ")"}}); err != nil {
					return err
				}
			}
			// As colunas por papel recebem sempre o par resolvido; as genéricas (modelo, esforco) são
			// substituídas por inteiro quando descrevem outro produtor ou outro pane.
			if substituiParGenerico {
				_, err = tx.ExecContext(ctx, `UPDATE us SET status = ?, ciclo = ?, pane_id = COALESCE(?, pane_id), papel = COALESCE(?, papel), rodada = COALESCE(?, rodada), modelo = ?, esforco = ?, modelo_executor = ?, esforco_executor = ?, modelo_revisor = ?, esforco_revisor = ?, atualizado_em = ?
					WHERE projeto = ? AND ref = ?`, m.Status, novoCiclo, m.Pane, m.Papel, m.Rodada, modEfetivo, esfEfetivo, novoModExec, novoEsfExec, novoModRev, novoEsfRev, s.agora(), alvo.Projeto, alvo.Ref)
			} else {
				_, err = tx.ExecContext(ctx, `UPDATE us SET status = ?, ciclo = ?, pane_id = COALESCE(?, pane_id), papel = COALESCE(?, papel), rodada = COALESCE(?, rodada), modelo = COALESCE(?, modelo), esforco = COALESCE(?, esforco), modelo_executor = ?, esforco_executor = ?, modelo_revisor = ?, esforco_revisor = ?, atualizado_em = ?
					WHERE projeto = ? AND ref = ?`, m.Status, novoCiclo, m.Pane, m.Papel, m.Rodada, modEfetivo, esfEfetivo, novoModExec, novoEsfExec, novoModRev, novoEsfRev, s.agora(), alvo.Projeto, alvo.Ref)
			}
			if err != nil {
				return err
			}
			if err := s.marcarInicioReservaAtiva(ctx, tx, alvo, atual, m, resResolvidaID, s.Now().UTC()); err != nil {
				return err
			}
			if err = s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.status", detalhe: detalhe}); err != nil {
				return err
			}
		}
		if temRevisao {
			// A revisão pertence ao ciclo em que foi feita (se estiver reabrindo, novoCiclo; senão atual.Ciclo).
			var revModelo, revEsforco *string
			if opStatus == opStatusEntregaCombinada {
				revModelo, revEsforco = modEfetivo, esfEfetivo
			}
			resRev, err := s.registrarRevisaoTx(ctx, tx, coord, alvo, novoCiclo, novoModRev, novoEsfRev, NovaRevisao{
				Rodada:       rodadaRev,
				ReservaID:    m.ReservaID,
				Geracao:      m.Geracao,
				Pane:         m.Pane,
				SHA:          m.SHA,
				Resultado:    resultadoRev,
				Modelo:       revModelo,
				Esforco:      revEsforco,
				Achados:      m.Achados,
				CausaRetorno: m.CausaRetorno,
			})
			if err != nil {
				return err
			}
			if resRev.Criada || resRev.Atualizada {
				alterada = true
			}
		}
		if alterada && m.Status == "done" {
			if err := s.emitirDependenciasSatisfeitasTx(ctx, tx, alvo.ondaID, alvo.US); err != nil {
				return err
			}
		}
		if chaveProjDespacho != "" {
			if err := s.concluirProjecaoDespachoTx(ctx, tx, chaveProjDespacho, `{"aplicada":true}`); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return US{}, false, err
	}
	if errDivergencia != nil {
		return US{}, false, errDivergencia
	}
	u, err := s.verUS(ctx, alvo.US)
	return u, alterada, err
}

func (s *Store) verUS(ctx context.Context, u refs.US) (US, error) {
	var x US
	err := s.ler(ctx, func(tx *tx) error {
		us, err := s.carregarUS(ctx, tx, `WHERE projeto = ? AND ref = ?`, u.Projeto, u.Ref)
		if err != nil {
			return err
		}
		if len(us) == 0 {
			return naoEncontrado(u.Chave()+" não existe", "")
		}
		x = us[0]
		return nil
	})
	return x, err
}

// autor é quem assina o evento: o coordenador corrente ou, sem ele, o dono da onda da US.
func autor(coord *Coordenador, alvo usAlvo) string {
	if coord != nil {
		return coord.Nome
	}
	return alvo.coordenador
}

func iguais(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// LimiteEspera é o tamanho máximo, em runas, do motivo da espera: um texto curto de lista.
const LimiteEspera = 200

// NormalizarEspera apara o motivo e recusa o vazio, o de caractere de controle e o longo demais.
func NormalizarEspera(motivo string) (string, error) {
	m := strings.TrimSpace(motivo)
	switch {
	case m == "":
		return "", uso("motivo da espera vazio", "escreva o motivo ou use --limpar")
	case temControle(m):
		return "", uso("motivo da espera com caractere de controle", "use texto simples, numa linha")
	case utf8.RuneCountInString(m) > LimiteEspera:
		return "", uso(fmt.Sprintf("motivo da espera com mais de %d caracteres", LimiteEspera), "resuma: é um texto curto para a lista de US")
	}
	return m, nil
}

// DefinirEspera registra, troca (motivo != nil) ou limpa (nil) o motivo da espera da US e grava
// o evento us.espera na mesma transação. Motivo igual ao gravado, ou limpar sem motivo, não
// grava nem gera evento (alterada = false). O status da US não muda.
func (s *Store) DefinirEspera(ctx context.Context, coord *Coordenador, ref refs.US, motivo *string) (US, bool, error) {
	if motivo != nil {
		m, err := NormalizarEspera(*motivo)
		if err != nil {
			return US{}, false, err
		}
		motivo = &m
	}
	var alvo usAlvo
	alterada := false
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if alvo, err = operarUS(ctx, tx, ref, coord); err != nil {
			return err
		}
		var atual *string
		if err = tx.QueryRowContext(ctx, `SELECT espera_motivo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&atual); err != nil {
			return err
		}
		if iguais(atual, motivo) {
			return nil
		}
		detalhe := map[string]any{}
		if motivo != nil {
			detalhe["motivo"] = *motivo
		} else {
			detalhe["limpou"] = true
		}
		if atual != nil {
			detalhe["motivo_antes"] = *atual
		}
		alterada = true
		if _, err = tx.ExecContext(ctx, `UPDATE us SET espera_motivo = ?, atualizado_em = ? WHERE projeto = ? AND ref = ?`, motivo, s.agora(), alvo.Projeto, alvo.Ref); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.espera", detalhe: detalhe})
	})
	if err != nil {
		return US{}, false, err
	}
	u, err := s.verUS(ctx, alvo.US)
	return u, alterada, err
}

func rankStatusUS(st string) int {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "wait":
		return 0
	case "plan":
		return 1
	case "exec":
		return 2
	case "rev":
		return 3
	case "done":
		return 4
	default:
		return -1
	}
}

// USJaAvancouParaDespacho indica se o estado atual da US já está além da etapa representada
// pelo despacho, em espera administrativa explícita com motivo, ou sob outro pane/tentativa
// na mesma etapa, impedindo regressão (US #180 R6/R7).
func USJaAvancouParaDespacho(atual US, despCiclo, despRodada int, statusAlvo, paneAlvo string) (bool, string) {
	if atual.Status == "done" {
		return true, "us_done"
	}
	if atual.Status == "wait" && atual.EsperaMotivo != nil && strings.TrimSpace(*atual.EsperaMotivo) != "" {
		return true, "us_em_espera_com_motivo"
	}
	if despCiclo > 0 && atual.Ciclo != despCiclo {
		return true, "ciclo_divergente"
	}
	if atual.Rodada != nil {
		if *atual.Rodada > despRodada {
			return true, "rodada_posterior"
		}
		if *atual.Rodada == despRodada {
			rAtual := rankStatusUS(atual.Status)
			rAlvo := rankStatusUS(statusAlvo)
			if rAtual > rAlvo {
				return true, "status_posterior"
			}
			if rAtual == rAlvo && atual.PaneID != nil && strings.TrimSpace(*atual.PaneID) != "" &&
				strings.TrimSpace(paneAlvo) != "" && strings.TrimSpace(*atual.PaneID) != strings.TrimSpace(paneAlvo) {
				return true, "outro_pane_ativo"
			}
		}
	}
	return false, ""
}

func statusUSDoPapelCentral(papel string) string {
	switch strings.ToLower(strings.TrimSpace(papel)) {
	case "planejamento":
		return "plan"
	case "revisao":
		return "rev"
	default:
		return "exec"
	}
}

func (s *Store) concluirProjecaoDespachoTx(ctx context.Context, tx *tx, chave, resultadoJSON string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE despacho_efeito_lock
		SET estado = ?, resultado_json = ?, atualizado_em = ?
		WHERE chave = ? AND estado <> ?`,
		EfeitoConcluido, nullSeVazio(resultadoJSON), s.agora(), chave, EfeitoConcluido)
	return err
}

// avaliarProjecaoDespachoTx identifica inequivocamente se a chamada de AtualizarStatus é a
// projeção automática de um despacho (via efeito `despacho:<id>:projecao_us` em andamento para
// o status do papel do despacho). Operações explícitas do coordenador (ex.: `wait` com ou sem
// ReservaID/Geracao) retornam ("", false, nil) sem qualquer interferência (US #180 R7).
func (s *Store) avaliarProjecaoDespachoTx(ctx context.Context, tx *tx, alvo usAlvo, atual US, m MudancaStatus) (chaveProj string, pular bool, err error) {
	var despID int64
	var despCiclo, despRodada int
	var despPapel, despEstado string
	var superadoPorID *int64
	var despPane *string
	err = tx.QueryRowContext(ctx, `
		SELECT id, ciclo, rodada, papel, estado, superado_por_id, pane_id
		FROM despacho_execucao
		WHERE projeto = ? AND ref = ? AND reserva_id = ? AND reserva_geracao = ?
		ORDER BY id DESC LIMIT 1`,
		alvo.Projeto, alvo.Ref, *m.ReservaID, *m.Geracao).
		Scan(&despID, &despCiclo, &despRodada, &despPapel, &despEstado, &superadoPorID, &despPane)
	if err != nil {
		if semLinha(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if statusUSDoPapelCentral(despPapel) != m.Status {
		return "", false, nil
	}
	chave := fmt.Sprintf("despacho:%d:projecao_us", despID)
	var projEstado string
	err = tx.QueryRowContext(ctx, `SELECT estado FROM despacho_efeito_lock WHERE chave = ?`, chave).Scan(&projEstado)
	if err != nil {
		if semLinha(err) {
			// Sem efeito projecao_us ativo: operação explícita do coordenador, não projeção do despacho.
			return "", false, nil
		}
		return "", false, err
	}
	if projEstado != EfeitoEmAndamento {
		// Sem efeito projecao_us em andamento (ausente, incerto ou já concluído):
		// trata-se de operação explícita do coordenador (inclusive volta legítima wait -> exec
		// com a reserva vigente), não da projeção automática do despacho.
		return "", false, nil
	}

	if despEstado != DespachoEnviado || superadoPorID != nil {
		if cerr := s.concluirProjecaoDespachoTx(ctx, tx, chave, `{"aplicada":false,"motivo":"despacho_nao_vigente"}`); cerr != nil {
			return "", false, cerr
		}
		return "", true, nil
	}
	var resEstado, resVenceEm string
	var resGeracao int64
	if err := tx.QueryRowContext(ctx, `SELECT estado, geracao, vence_em FROM reserva WHERE id = ?`, *m.ReservaID).
		Scan(&resEstado, &resGeracao, &resVenceEm); err != nil {
		if semLinha(err) {
			if cerr := s.concluirProjecaoDespachoTx(ctx, tx, chave, `{"aplicada":false,"motivo":"reserva_ausente"}`); cerr != nil {
				return "", false, cerr
			}
			return "", true, nil
		}
		return "", false, err
	}
	if resEstado != ReservaAtiva || resGeracao != *m.Geracao || resVenceEm <= s.agora() {
		if cerr := s.concluirProjecaoDespachoTx(ctx, tx, chave, `{"aplicada":false,"motivo":"reserva_inativa"}`); cerr != nil {
			return "", false, cerr
		}
		return "", true, nil
	}
	paneAlvo := ""
	if despPane != nil && strings.TrimSpace(*despPane) != "" {
		paneAlvo = strings.TrimSpace(*despPane)
	} else if m.Pane != nil {
		paneAlvo = strings.TrimSpace(*m.Pane)
	}
	if avancou, mot := USJaAvancouParaDespacho(atual, despCiclo, despRodada, m.Status, paneAlvo); avancou {
		if cerr := s.concluirProjecaoDespachoTx(ctx, tx, chave, fmt.Sprintf(`{"aplicada":false,"motivo":%q}`, mot)); cerr != nil {
			return "", false, cerr
		}
		return "", true, nil
	}
	return chave, false, nil
}
