package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

// FiltroEstatisticas filtra a consulta consolidada de estatísticas (CLI, API e Central Web).
type FiltroEstatisticas struct {
	Projeto string `json:"projeto,omitempty"`
	OndaID  int64  `json:"onda_id,omitempty"`
	De      string `json:"de,omitempty"`  // RFC 3339 ou YYYY-MM-DD (início inclusivo UTC)
	Ate     string `json:"ate,omitempty"` // RFC 3339 ou YYYY-MM-DD (fim inclusivo UTC)
}

// EstatisticaPapel resume durações de execução por papel.
type EstatisticaPapel struct {
	Papel   string            `json:"papel"`
	Duracao PercentisSegundos `json:"duracao"`
}

// EstatisticasTempos reúne o bloco 1 (tempos e latências).
type EstatisticasTempos struct {
	OndaDuracao      PercentisSegundos  `json:"onda_duracao"`
	USCicloDuracao   PercentisSegundos  `json:"us_ciclo_duracao"`
	ExecucaoPorPapel []EstatisticaPapel `json:"execucao_por_papel"`
	CIDuracao        PercentisSegundos  `json:"ci_duracao"`
}

// EstatisticasOciosidade reúne o bloco 2 (ociosidade e espera humana).
type EstatisticasOciosidade struct {
	PendenciasAbertas      int64             `json:"pendencias_abertas"`
	PendenciasRespondidas  int64             `json:"pendencias_respondidas"`
	MaiorIdadePendenciaS   *int64            `json:"maior_idade_pendencia_s"`
	PendenciaAteResposta   PercentisSegundos `json:"pendencia_ate_resposta"`
	PendenciaAteResolucao  PercentisSegundos `json:"pendencia_ate_resolucao"`
	WorkersOciosos         int64             `json:"workers_ociosos"`
	MaiorOciosidadeWorkerS *int64            `json:"maior_ociosidade_worker_s"`
	USEmEspera             int64             `json:"us_em_espera"`
	EsperasTecnicasAbertas int64             `json:"esperas_tecnicas_abertas"`
}

// EstatisticasQualidade reúne o bloco 3 (qualidade e rodadas).
type EstatisticasQualidade struct {
	RodadasRevisao            int64             `json:"rodadas_revisao"`
	Aprovadas                 int64             `json:"aprovadas"`
	Devolvidas                int64             `json:"devolvidas"`
	Bloqueadas                int64             `json:"bloqueadas"`
	Falhas                    int64             `json:"falhas"`
	Achados                   AchadosRevisao    `json:"achados"`
	RecorrenciasTecnicas      int64             `json:"recorrencias_tecnicas"`
	RecorrenciasDecisaoHumana int64             `json:"recorrencias_decisao_humana"`
	TrocasExecutor            int64             `json:"trocas_executor"`
	AprovacoesPrimeiraRodada  int64             `json:"aprovacoes_primeira_rodada"`
	AprovacoesMultiplas       int64             `json:"aprovacoes_multiplas"`
	TaxaPrimeiraRodadaPct     *float64          `json:"taxa_primeira_rodada_pct"`
	RodadasAteAprovacao       PercentisSegundos `json:"rodadas_ate_aprovacao"`
}

// IntegracaoResumo resume chamadas ok e erro por integração reportadas pelos daemons.
type IntegracaoResumo struct {
	Integracao string `json:"integracao"`
	OK         int64  `json:"ok"`
	Erro       int64  `json:"erro"`
}

// SaudeServidorResumo resume a saúde em processo do orq servidor (HTTP/RPC e enriquecedor HTTP).
// Exposto exclusivamente no recorte global do Gerente (omitido para Desenvolvedor).
type SaudeServidorResumo struct {
	UptimeSegundos      int64              `json:"uptime_segundos"`
	HTTPRequisicoes     int64              `json:"http_requisicoes"`
	HTTPErros5xx        int64              `json:"http_erros_5xx"`
	IntegracoesServidor []IntegracaoResumo `json:"integracoes_servidor,omitempty"`
}

// EstatisticasSaude reúne o bloco 4 (saúde operacional).
type EstatisticasSaude struct {
	OndasAtivas              int64                `json:"ondas_ativas"`
	USPorStatus              map[string]int64     `json:"us_por_status"`
	WorkersAtivos            int64                `json:"workers_ativos"`
	WorkerEnviosTotal        int64                `json:"worker_envios_total"`
	WorkerEnviosFalha        int64                `json:"worker_envios_falha"`
	WorkerEnviosPorSinal     map[string]int64     `json:"worker_envios_por_sinal"`
	MaquinasOnline           int64                `json:"maquinas_online"`
	MaquinasOffline          int64                `json:"maquinas_offline"`
	DaemonReinicios          int64                `json:"daemon_reinicios"`
	DaemonErrosPorSubsistema map[string]int64     `json:"daemon_erros_por_subsistema"`
	IntegracoesDaemon        []IntegracaoResumo   `json:"integracoes_daemon"`
	Servidor                 *SaudeServidorResumo `json:"servidor,omitempty"`
}

// RelatorioEstatisticas é o resultado consolidado de ConsultarEstatisticasConsolidadas.
type RelatorioEstatisticas struct {
	Global              bool                   `json:"global"`
	GeradoEm            string                 `json:"gerado_em"`
	Filtro              FiltroEstatisticas     `json:"filtro"`
	ProjetosDisponiveis []string               `json:"projetos_disponiveis"`
	Tempos              EstatisticasTempos     `json:"tempos"`
	Ociosidade          EstatisticasOciosidade `json:"ociosidade"`
	Qualidade           EstatisticasQualidade  `json:"qualidade"`
	Saude               EstatisticasSaude      `json:"saude"`
	Lacunas             []string               `json:"lacunas"`
}

func construirPercentisInt64(vals []int64) PercentisSegundos {
	if len(vals) == 0 {
		return PercentisSegundos{}
	}
	p50, p90, _ := percentisInt64(vals)
	return PercentisSegundos{
		Amostras: len(vals),
		P50S:     p50,
		P90S:     p90,
	}
}

// ConsultarEstatisticasConsolidadas devolve os 4 blocos consolidados respeitando estritamente
// o recorte de papéis (Desenvolvedor vê apenas o próprio recorte; Gerente vê toda a operação).
func (s *Store) ConsultarEstatisticasConsolidadas(ctx context.Context, f FiltroEstatisticas) (RelatorioEstatisticas, error) {
	agora := s.Now().UTC()
	f.Projeto = strings.TrimSpace(f.Projeto)

	var deISO, ateISO string
	var err error
	if strings.TrimSpace(f.De) != "" {
		deISO, err = parseLimitePeriodo("de", f.De, false)
		if err != nil {
			return RelatorioEstatisticas{}, err
		}
	}
	if strings.TrimSpace(f.Ate) != "" {
		ateISO, err = parseLimitePeriodo("ate", f.Ate, true)
		if err != nil {
			return RelatorioEstatisticas{}, err
		}
	}
	if deISO == "" && ateISO == "" && f.OndaID == 0 {
		deISO = agora.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
		ateISO = agora.Format(time.RFC3339)
	}
	if deISO != "" && ateISO != "" && deISO > ateISO {
		return RelatorioEstatisticas{}, uso("a data inicial (--de) não pode ser posterior à data final (--ate)", "informe --de anterior ou igual a --ate")
	}

	_, restrito := recorte(ctx)
	out := RelatorioEstatisticas{
		Global:   !restrito,
		GeradoEm: agora.Format(time.RFC3339),
		Filtro: FiltroEstatisticas{
			Projeto: f.Projeto,
			OndaID:  f.OndaID,
			De:      deISO,
			Ate:     ateISO,
		},
		ProjetosDisponiveis: []string{},
		Tempos: EstatisticasTempos{
			ExecucaoPorPapel: []EstatisticaPapel{},
		},
		Saude: EstatisticasSaude{
			USPorStatus:              map[string]int64{},
			WorkerEnviosPorSinal:     map[string]int64{},
			DaemonErrosPorSubsistema: map[string]int64{},
			IntegracoesDaemon:        []IntegracaoResumo{},
		},
		Lacunas: []string{},
	}

	err = s.ler(ctx, func(tx *tx) error {
		if f.OndaID > 0 {
			if _, err := verOndaID(ctx, tx, f.OndaID); err != nil {
				return err
			}
		}

		// Projetos disponíveis no recorte do usuário (para filtros na web/CLI).
		donoOnda, argsDono := condicaoDono(ctx, "o.dono_id")
		rows, err := tx.QueryContext(ctx, `
			SELECT DISTINCT u.projeto
			FROM us u
			JOIN onda o ON o.id = u.onda_id
			WHERE 1=1`+donoOnda+`
			ORDER BY u.projeto ASC`, argsDono...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return err
			}
			if p != "" {
				out.ProjetosDisponiveis = append(out.ProjetosDisponiveis, p)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Helper para montar filtros comuns sobre ondas/US.
		filtroOnda := func(aliasOnda, aliasUS, colTempo string) (string, []any) {
			var q strings.Builder
			var args []any
			dSQL, dArgs := condicaoDono(ctx, aliasOnda+".dono_id")
			q.WriteString(dSQL)
			args = append(args, dArgs...)
			if f.OndaID > 0 {
				q.WriteString(" AND " + aliasOnda + ".id = ?")
				args = append(args, f.OndaID)
			}
			if f.Projeto != "" && aliasUS != "" {
				q.WriteString(" AND " + aliasUS + ".projeto = ?")
				args = append(args, f.Projeto)
			}
			if deISO != "" && colTempo != "" {
				q.WriteString(" AND " + colTempo + " >= ?")
				args = append(args, deISO)
			}
			if ateISO != "" && colTempo != "" {
				q.WriteString(" AND " + colTempo + " <= ?")
				args = append(args, ateISO)
			}
			return q.String(), args
		}

		// 1. Ondas: ativas + duração de encerradas
		condO, argsO := filtroOnda("o", "", "")
		if f.Projeto != "" {
			condO += " AND EXISTS (SELECT 1 FROM us u2 WHERE u2.onda_id = o.id AND u2.projeto = ?)"
			argsO = append(argsO, f.Projeto)
		}
		rows, err = tx.QueryContext(ctx, `
			SELECT o.criada_em, o.encerrada_em
			FROM onda o
			WHERE 1=1`+condO, argsO...)
		if err != nil {
			return err
		}
		var durOndas []int64
		for rows.Next() {
			var criada string
			var encerrada sql.NullString
			if err := rows.Scan(&criada, &encerrada); err != nil {
				rows.Close()
				return err
			}
			if !encerrada.Valid || strings.TrimSpace(encerrada.String) == "" {
				out.Saude.OndasAtivas++
				continue
			}
			if deISO != "" && encerrada.String < deISO {
				continue
			}
			if ateISO != "" && encerrada.String > ateISO {
				continue
			}
			if d, ok := parseDuracaoRFC3339(criada, encerrada.String); ok {
				durOndas = append(durOndas, int64(math.Round(d)))
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		out.Tempos.OndaDuracao = construirPercentisInt64(durOndas)

		// 2. US em ondas abertas (status e em espera)
		condUS, argsUS := filtroOnda("o", "u", "")
		rows, err = tx.QueryContext(ctx, `
			SELECT u.status, COALESCE(u.espera_motivo, '')
			FROM us u
			JOIN onda o ON o.id = u.onda_id
			WHERE o.encerrada_em IS NULL`+condUS, argsUS...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var st, espera string
			if err := rows.Scan(&st, &espera); err != nil {
				rows.Close()
				return err
			}
			out.Saude.USPorStatus[st]++
			if strings.TrimSpace(espera) != "" {
				out.Ociosidade.USEmEspera++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 3. Tempos de ciclo de US e execução por papel (telemetria_evento).
		// Alinhado ao motor canônico de metricas.go (B1a + B1b).
		concluidos, err := carregarCiclosConcluidos(ctx, tx)
		if err != nil {
			return err
		}

		condTel, argsTel := filtroOnda("o", "t", "COALESCE(t.origem_em, t.observado_em)")
		rows, err = tx.QueryContext(ctx, `
			SELECT t.projeto, t.ref, t.ciclo, COALESCE(t.rodada, 0), t.tipo,
				COALESCE(t.origem_em, t.observado_em), COALESCE(t.papel, '')
			FROM telemetria_evento t
			JOIN onda o ON o.id = t.onda_id
			WHERE 1=1`+condTel+`
			ORDER BY t.id ASC`, argsTel...)
		if err != nil {
			return err
		}
		type cicloSpan struct {
			ini              time.Time
			fim              time.Time
			temIni           bool
			temFim           bool
			despachosAbertos int
			revisoesAbertas  int
			bloqueiosAbertos int
		}
		ciclos := map[chaveCicloObs]*cicloSpan{}
		type execKey struct {
			proj   string
			ref    int64
			ciclo  int64
			rodada int64
			papel  string
		}
		despachos := map[execKey]time.Time{}
		revisoesIni := map[execKey]time.Time{}
		execPorPapel := map[string][]int64{}

		for rows.Next() {
			var proj, tipo, tsStr, papel string
			var ref, ciclo, rodada int64
			if err := rows.Scan(&proj, &ref, &ciclo, &rodada, &tipo, &tsStr, &papel); err != nil {
				rows.Close()
				return err
			}
			ts, errT := time.Parse(time.RFC3339, strings.TrimSpace(tsStr))
			if errT != nil {
				continue
			}
			ck := chaveCicloObs{projeto: proj, ref: ref, ciclo: ciclo}
			cs := ciclos[ck]
			if cs == nil {
				cs = &cicloSpan{}
				ciclos[ck] = cs
			}
			if tipo == "elegivel" || tipo == "despacho" {
				if !cs.temIni || ts.Before(cs.ini) {
					cs.ini, cs.temIni = ts, true
				}
			}
			if tipo == "revisao_fim" || tipo == "relatorio_disponivel" {
				if !cs.temFim || ts.After(cs.fim) {
					cs.fim, cs.temFim = ts, true
				}
			}
			pNorm := normalizarLabelCurto(papel, "implementacao", 32)
			ek := execKey{proj: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: pNorm}
			switch tipo {
			case "despacho":
				// metricas.go:1360–1364: despacho de revisão fecha por revisao_fim, não por relatorio_disponivel.
				if pNorm != "revisao" {
					cs.despachosAbertos++
					despachos[ek] = ts
				}
			case "relatorio_disponivel":
				if pNorm != "revisao" {
					if cs.despachosAbertos > 0 {
						cs.despachosAbertos--
					}
					if ini, ok := despachos[ek]; ok && !ts.Before(ini) {
						execPorPapel[pNorm] = append(execPorPapel[pNorm], int64(math.Round(ts.Sub(ini).Seconds())))
						delete(despachos, ek)
					}
				}
			case "revisao_inicio":
				cs.revisoesAbertas++
				ekRev := execKey{proj: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: "revisao"}
				revisoesIni[ekRev] = ts
			case "revisao_fim":
				if cs.revisoesAbertas > 0 {
					cs.revisoesAbertas--
				}
				ekRev := execKey{proj: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: "revisao"}
				if ini, ok := revisoesIni[ekRev]; ok && !ts.Before(ini) {
					execPorPapel["revisao"] = append(execPorPapel["revisao"], int64(math.Round(ts.Sub(ini).Seconds())))
					delete(revisoesIni, ekRev)
				}
			case "bloqueio":
				cs.bloqueiosAbertos++
			case "resposta", "retomada":
				if cs.bloqueiosAbertos > 0 {
					cs.bloqueiosAbertos--
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var durCiclos []int64
		for ck, cs := range ciclos {
			if concluidos.concluido(ck.projeto, ck.ref, ck.ciclo) && cs.temIni && cs.temFim && !cs.fim.Before(cs.ini) &&
				cs.despachosAbertos == 0 && cs.revisoesAbertas == 0 && cs.bloqueiosAbertos == 0 {
				durCiclos = append(durCiclos, int64(math.Round(cs.fim.Sub(cs.ini).Seconds())))
			}
		}
		out.Tempos.USCicloDuracao = construirPercentisInt64(durCiclos)

		// 4. Workers (ativos, ociosos e durações de worker_sessao)
		var qW strings.Builder
		var argsW []any
		dW, aW := condicaoDono(ctx, "ws.dono_id")
		qW.WriteString(dW)
		argsW = append(argsW, aW...)
		if f.OndaID > 0 {
			qW.WriteString(" AND ws.onda_id = ?")
			argsW = append(argsW, f.OndaID)
		}
		if f.Projeto != "" {
			// B2: em onda mista, sessão com us_ref preenchido só casa com o próprio projeto;
			// sessão sem us_ref só casa se a onda for exclusiva daquele projeto (nunca duplica em onda mista).
			qW.WriteString(` AND (
				(ws.us_ref <> '' AND ws.us_ref LIKE ?)
				OR (
					ws.us_ref = '' AND ws.onda_id IS NOT NULL
					AND EXISTS (SELECT 1 FROM us u2 WHERE u2.onda_id = ws.onda_id AND u2.projeto = ?)
					AND NOT EXISTS (SELECT 1 FROM us u3 WHERE u3.onda_id = ws.onda_id AND u3.projeto <> ?)
				)
			)`)
			argsW = append(argsW, f.Projeto+"/%", f.Projeto, f.Projeto)
		}
		rows, err = tx.QueryContext(ctx, `
			SELECT ws.papel, ws.estado, ws.ativo, ws.iniciado_em, ws.encerrado_em, ws.ocioso_desde, ws.duracao_ms
			FROM worker_sessao ws
			WHERE 1=1`+qW.String(), argsW...)
		if err != nil {
			return err
		}
		var maxOcioso int64 = -1
		for rows.Next() {
			var papel, estado, ini, enc, ocioso string
			var ativo bool
			var durMs int64
			if err := rows.Scan(&papel, &estado, &ativo, &ini, &enc, &ocioso, &durMs); err != nil {
				rows.Close()
				return err
			}
			if ativo {
				out.Saude.WorkersAtivos++
				eNorm := normalizarEstadoWorker(estado)
				if (eNorm == "idle" || strings.EqualFold(estado, "parado")) && strings.TrimSpace(ocioso) != "" {
					out.Ociosidade.WorkersOciosos++
					if tOc, errT := time.Parse(time.RFC3339, strings.TrimSpace(ocioso)); errT == nil {
						idade := int64(math.Round(agora.Sub(tOc).Seconds()))
						if idade < 0 {
							idade = 0
						}
						if idade > maxOcioso {
							maxOcioso = idade
						}
					}
				}
			} else if papel != "" {
				if deISO != "" && enc != "" && enc < deISO {
					continue
				}
				if ateISO != "" && enc != "" && enc > ateISO {
					continue
				}
				var seg int64
				var okDur bool
				if durMs > 0 {
					seg, okDur = int64(math.Round(float64(durMs)/1000.0)), true
				} else if enc != "" {
					if d, ok := parseDuracaoRFC3339(ini, enc); ok {
						seg, okDur = int64(math.Round(d)), true
					}
				}
				if okDur {
					pNorm := normalizarLabelCurto(papel, "implementacao", 32)
					execPorPapel[pNorm] = append(execPorPapel[pNorm], seg)
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if maxOcioso >= 0 {
			v := maxOcioso
			out.Ociosidade.MaiorOciosidadeWorkerS = &v
		}

		papeis := make([]string, 0, len(execPorPapel))
		for p := range execPorPapel {
			papeis = append(papeis, p)
		}
		sort.Strings(papeis)
		for _, p := range papeis {
			out.Tempos.ExecucaoPorPapel = append(out.Tempos.ExecucaoPorPapel, EstatisticaPapel{
				Papel:   p,
				Duracao: construirPercentisInt64(execPorPapel[p]),
			})
		}

		// 5. CI durações (B2: resolve slug Taiga via mr+us, pois ci.projeto guarda caminho da forja como "BasisTI/orq")
		var qCI strings.Builder
		var argsCI []any
		dCI, aCI := condicaoDono(ctx, "ci.dono_id")
		qCI.WriteString(dCI)
		argsCI = append(argsCI, aCI...)
		switch {
		case f.OndaID > 0 && f.Projeto != "":
			qCI.WriteString(` AND EXISTS (
				SELECT 1 FROM mr m
				JOIN us u2 ON u2.projeto = m.projeto AND u2.ref = m.ref
				WHERE lower(m.url) = lower(ci.mr_url) AND u2.onda_id = ? AND u2.projeto = ?
			)`)
			argsCI = append(argsCI, f.OndaID, f.Projeto)
		case f.OndaID > 0:
			qCI.WriteString(` AND EXISTS (
				SELECT 1 FROM mr m
				JOIN us u2 ON u2.projeto = m.projeto AND u2.ref = m.ref
				WHERE lower(m.url) = lower(ci.mr_url) AND u2.onda_id = ?
			)`)
			argsCI = append(argsCI, f.OndaID)
		case f.Projeto != "":
			qCI.WriteString(` AND (
				EXISTS (
					SELECT 1 FROM mr m
					JOIN us u2 ON u2.projeto = m.projeto AND u2.ref = m.ref
					WHERE lower(m.url) = lower(ci.mr_url) AND u2.projeto = ?
				)
				OR (
					NOT EXISTS (SELECT 1 FROM mr m WHERE lower(m.url) = lower(ci.mr_url))
					AND ci.projeto = ?
				)
			)`)
			argsCI = append(argsCI, f.Projeto, f.Projeto)
		}
		if deISO != "" {
			qCI.WriteString(" AND ci.primeira_observacao_em >= ?")
			argsCI = append(argsCI, deISO)
		}
		if ateISO != "" {
			qCI.WriteString(" AND ci.primeira_observacao_em <= ?")
			argsCI = append(argsCI, ateISO)
		}
		rows, err = tx.QueryContext(ctx, `
			SELECT ci.duracao_total_s, ci.primeira_observacao_em, ci.termino_em
			FROM ci_observacao ci
			WHERE 1=1`+qCI.String(), argsCI...)
		if err != nil {
			return err
		}
		var durCI []int64
		for rows.Next() {
			var durS sql.NullInt64
			var prim string
			var term sql.NullString
			if err := rows.Scan(&durS, &prim, &term); err != nil {
				rows.Close()
				return err
			}
			if durS.Valid && durS.Int64 >= 0 {
				durCI = append(durCI, durS.Int64)
			} else if term.Valid {
				if d, ok := parseDuracaoRFC3339(prim, term.String); ok {
					durCI = append(durCI, int64(math.Round(d)))
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		out.Tempos.CIDuracao = construirPercentisInt64(durCI)

		// 6. Pendências (abertas + tempos de espera no período)
		condP, argsP := filtroOnda("o", "p", "")
		rows, err = tx.QueryContext(ctx, `
			SELECT p.aberta, p.aberta_em, p.respondida_em, p.resolvida_em
			FROM pendencia p
			JOIN us u ON u.projeto = p.projeto AND u.ref = p.ref
			JOIN onda o ON o.id = u.onda_id
			WHERE 1=1`+condP, argsP...)
		if err != nil {
			return err
		}
		var maxIdadePend int64 = -1
		var ateResp, ateRes []int64
		for rows.Next() {
			var aberta bool
			var abertaEm string
			var respEm, resEm sql.NullString
			if err := rows.Scan(&aberta, &abertaEm, &respEm, &resEm); err != nil {
				rows.Close()
				return err
			}
			if aberta {
				if respEm.Valid && strings.TrimSpace(respEm.String) != "" {
					out.Ociosidade.PendenciasRespondidas++
				} else {
					out.Ociosidade.PendenciasAbertas++
				}
				if tAb, errT := time.Parse(time.RFC3339, strings.TrimSpace(abertaEm)); errT == nil {
					idade := int64(math.Round(agora.Sub(tAb).Seconds()))
					if idade < 0 {
						idade = 0
					}
					if idade > maxIdadePend {
						maxIdadePend = idade
					}
				}
			}
			if deISO != "" && abertaEm < deISO {
				continue
			}
			if ateISO != "" && abertaEm > ateISO {
				continue
			}
			if respEm.Valid && strings.TrimSpace(respEm.String) != "" {
				if d, ok := parseDuracaoRFC3339(abertaEm, respEm.String); ok {
					ateResp = append(ateResp, int64(math.Round(d)))
				}
			}
			if resEm.Valid && strings.TrimSpace(resEm.String) != "" {
				if d, ok := parseDuracaoRFC3339(abertaEm, resEm.String); ok {
					ateRes = append(ateRes, int64(math.Round(d)))
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if maxIdadePend >= 0 {
			v := maxIdadePend
			out.Ociosidade.MaiorIdadePendenciaS = &v
		}
		out.Ociosidade.PendenciaAteResposta = construirPercentisInt64(ateResp)
		out.Ociosidade.PendenciaAteResolucao = construirPercentisInt64(ateRes)

		// 7. Esperas técnicas abertas
		condET, argsET := filtroOnda("o", "et", "")
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM espera_tecnica et
			JOIN onda o ON o.id = et.onda_id
			WHERE et.encerrada_em IS NULL`+condET, argsET...).Scan(&out.Ociosidade.EsperasTecnicasAbertas); err != nil {
			return err
		}

		// 8. Qualidade e rodadas
		condRR, argsRR := filtroOnda("o", "rr", "rr.registrada_em")
		rows, err = tx.QueryContext(ctx, `
			SELECT rr.projeto, rr.ref, rr.ciclo, rr.rodada, rr.resultado,
				rr.achados_informados, COALESCE(rr.achados_bloqueante, 0), COALESCE(rr.achados_serio, 0), COALESCE(rr.achados_menor, 0),
				EXISTS (
					SELECT 1 FROM revisao_achado ra
					WHERE ra.projeto = rr.projeto AND ra.ref = rr.ref AND ra.ciclo = rr.ciclo AND ra.rodada = rr.rodada
				)
			FROM revisao_rodada rr
			JOIN onda o ON o.id = rr.onda_id
			WHERE 1=1`+condRR, argsRR...)
		if err != nil {
			return err
		}
		minRodAprov := map[chaveCicloObs]int64{}
		for rows.Next() {
			var proj, res string
			var ref, ciclo, rodada, b, sr, m int64
			var inf, temRa bool
			if err := rows.Scan(&proj, &ref, &ciclo, &rodada, &res, &inf, &b, &sr, &m, &temRa); err != nil {
				rows.Close()
				return err
			}
			out.Qualidade.RodadasRevisao++
			switch res {
			case "aprovada":
				out.Qualidade.Aprovadas++
				ck := chaveCicloObs{projeto: proj, ref: ref, ciclo: ciclo}
				if cur, ok := minRodAprov[ck]; !ok || rodada < cur {
					minRodAprov[ck] = rodada
				}
			case "devolvida":
				out.Qualidade.Devolvidas++
			case "bloqueada":
				out.Qualidade.Bloqueadas++
			case "falhou":
				out.Qualidade.Falhas++
			}
			if inf && !temRa {
				out.Qualidade.Achados.Bloqueante += int(b)
				out.Qualidade.Achados.Serio += int(sr)
				out.Qualidade.Achados.Menor += int(m)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Achados em revisao_achado no recorte
		condRA, argsRA := filtroOnda("o", "ra", "ra.registrado_em")
		rows, err = tx.QueryContext(ctx, `
			SELECT ra.severidade, COUNT(*)
			FROM revisao_achado ra
			JOIN onda o ON o.id = ra.onda_id
			WHERE 1=1`+condRA+`
			GROUP BY ra.severidade`, argsRA...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sev string
			var n int
			if err := rows.Scan(&sev, &n); err != nil {
				rows.Close()
				return err
			}
			switch sev {
			case "bloqueante":
				out.Qualidade.Achados.Bloqueante += n
			case "serio":
				out.Qualidade.Achados.Serio += n
			case "menor":
				out.Qualidade.Achados.Menor += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		var rodadasAprov []int64
		for _, rMin := range minRodAprov {
			if rMin <= 1 {
				out.Qualidade.AprovacoesPrimeiraRodada++
			} else {
				out.Qualidade.AprovacoesMultiplas++
			}
			rodadasAprov = append(rodadasAprov, rMin)
		}
		if totAprov := out.Qualidade.AprovacoesPrimeiraRodada + out.Qualidade.AprovacoesMultiplas; totAprov > 0 {
			pct := math.Round(float64(out.Qualidade.AprovacoesPrimeiraRodada)*1000.0/float64(totAprov)) / 10.0
			out.Qualidade.TaxaPrimeiraRodadaPct = &pct
		}
		out.Qualidade.RodadasAteAprovacao = construirPercentisInt64(rodadasAprov)

		// Recorrências e trocas de executor
		condRec, argsRec := filtroOnda("o", "rc", "rc.criada_em")
		rows, err = tx.QueryContext(ctx, `
			SELECT rc.natureza, rc.estagio, COALESCE(rc.escalada_tecnica_json, '')
			FROM revisao_classe_decisao rc
			JOIN onda o ON o.id = rc.onda_id
			WHERE 1=1`+condRec, argsRec...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var nat, est, escJSON string
			if err := rows.Scan(&nat, &est, &escJSON); err != nil {
				rows.Close()
				return err
			}
			if nat == "tecnica" {
				out.Qualidade.RecorrenciasTecnicas++
			} else {
				out.Qualidade.RecorrenciasDecisaoHumana++
			}
			if est == "troca_executor" || strings.Contains(escJSON, "trocar_executor") {
				out.Qualidade.TrocasExecutor++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 9. Envios de worker (B2: restringe por onda; ao filtrar projeto, só atribui eventos de onda
		// exclusiva daquele projeto, nunca duplicando envios de onda mista nem vazando eventos sem vínculo)
		var qEnv strings.Builder
		var argsEnv []any
		dEnv, aEnv := condicaoDono(ctx, "we.dono_id")
		qEnv.WriteString(dEnv)
		argsEnv = append(argsEnv, aEnv...)
		if f.OndaID > 0 {
			qEnv.WriteString(" AND we.onda_id = ?")
			argsEnv = append(argsEnv, f.OndaID)
		}
		if f.Projeto != "" {
			qEnv.WriteString(` AND we.onda_id IS NOT NULL
				AND EXISTS (SELECT 1 FROM us u2 WHERE u2.onda_id = we.onda_id AND u2.projeto = ?)
				AND NOT EXISTS (SELECT 1 FROM us u3 WHERE u3.onda_id = we.onda_id AND u3.projeto <> ?)`)
			argsEnv = append(argsEnv, f.Projeto, f.Projeto)
		}
		if deISO != "" {
			qEnv.WriteString(" AND we.ocorrido_em >= ?")
			argsEnv = append(argsEnv, deISO)
		}
		if ateISO != "" {
			qEnv.WriteString(" AND we.ocorrido_em <= ?")
			argsEnv = append(argsEnv, ateISO)
		}
		rows, err = tx.QueryContext(ctx, `
			SELECT we.sinal, we.ok, COUNT(*)
			FROM worker_envio_evento we
			WHERE 1=1`+qEnv.String()+`
			GROUP BY we.sinal, we.ok`, argsEnv...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sinal string
			var ok bool
			var n int64
			if err := rows.Scan(&sinal, &ok, &n); err != nil {
				rows.Close()
				return err
			}
			out.Saude.WorkerEnviosTotal += n
			if !ok {
				out.Saude.WorkerEnviosFalha += n
			}
			out.Saude.WorkerEnviosPorSinal[sinal] += n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 10. Máquinas online/offline no recorte do usuário
		dMaq, aMaq := condicaoDono(ctx, "m.usuario_id")
		offlineApos := s.offlineApos()
		rows, err = tx.QueryContext(ctx, `SELECT m.ultimo_heartbeat FROM maquina m WHERE 1=1`+dMaq, aMaq...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var hb sql.NullString
			if err := rows.Scan(&hb); err != nil {
				rows.Close()
				return err
			}
			online := false
			if hb.Valid && strings.TrimSpace(hb.String) != "" {
				if tHB, errT := time.Parse(time.RFC3339, strings.TrimSpace(hb.String)); errT == nil {
					online = agora.Sub(tHB) < offlineApos
				}
			}
			if online {
				out.Saude.MaquinasOnline++
			} else {
				out.Saude.MaquinasOffline++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 11. Reinícios e telemetria do daemon no recorte
		var qDI strings.Builder
		var argsDI []any
		dDI, aDI := condicaoDono(ctx, "di.dono_id")
		qDI.WriteString(dDI)
		argsDI = append(argsDI, aDI...)
		if deISO != "" {
			qDI.WriteString(" AND di.iniciado_em >= ?")
			argsDI = append(argsDI, deISO)
		}
		if ateISO != "" {
			qDI.WriteString(" AND di.iniciado_em <= ?")
			argsDI = append(argsDI, ateISO)
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM daemon_instancia di WHERE 1=1`+qDI.String(), argsDI...).Scan(&out.Saude.DaemonReinicios); err != nil {
			return err
		}

		var qDT strings.Builder
		var argsDT []any
		dDT, aDT := condicaoDono(ctx, "dt.dono_id")
		qDT.WriteString(dDT)
		argsDT = append(argsDT, aDT...)
		if deISO != "" {
			qDT.WriteString(" AND dt.reportado_em >= ?")
			argsDT = append(argsDT, deISO)
		}
		if ateISO != "" {
			qDT.WriteString(" AND dt.reportado_em <= ?")
			argsDT = append(argsDT, ateISO)
		}
		rows, err = tx.QueryContext(ctx, `SELECT dt.erros_json, dt.integracoes_json FROM daemon_telemetria dt WHERE 1=1`+qDT.String(), argsDT...)
		if err != nil {
			return err
		}
		integMap := map[string]*IntegracaoResumo{}
		for rows.Next() {
			var errosRaw, integRaw string
			if err := rows.Scan(&errosRaw, &integRaw); err != nil {
				rows.Close()
				return err
			}
			if errosRaw != "" && errosRaw != "{}" {
				var m map[string]int64
				if json.Unmarshal([]byte(errosRaw), &m) == nil {
					for sub, n := range m {
						if subsistemasDaemonValidos[sub] && n > 0 {
							out.Saude.DaemonErrosPorSubsistema[sub] += n
						}
					}
				}
			}
			if integRaw != "" && integRaw != "[]" {
				var lista []DeltaIntegracaoDaemon
				if json.Unmarshal([]byte(integRaw), &lista) == nil {
					for _, it := range lista {
						if !integracoesValidas[it.Integracao] || !resultadosIntegracaoValidos[it.Resultado] || it.Chamadas <= 0 {
							continue
						}
						r := integMap[it.Integracao]
						if r == nil {
							r = &IntegracaoResumo{Integracao: it.Integracao}
							integMap[it.Integracao] = r
						}
						if it.Resultado == "ok" {
							r.OK += it.Chamadas
						} else {
							r.Erro += it.Chamadas
						}
					}
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		nomesInt := make([]string, 0, len(integMap))
		for k := range integMap {
			nomesInt = append(nomesInt, k)
		}
		sort.Strings(nomesInt)
		for _, k := range nomesInt {
			out.Saude.IntegracoesDaemon = append(out.Saude.IntegracoesDaemon, *integMap[k])
		}
		return nil
	})
	if err != nil {
		return RelatorioEstatisticas{}, err
	}

	// S2: saúde global do processo do servidor (HTTP/RPC e enriquecedor HTTP) só para Gerente.
	if out.Global && s.SaudeProcesso != nil {
		out.Saude.Servidor = s.SaudeProcesso()
	}

	// Lacunas explícitas (sem inventar zeros onde não há amostra).
	if out.Tempos.OndaDuracao.Amostras == 0 {
		out.Lacunas = append(out.Lacunas, "sem amostras de ondas encerradas no recorte")
	}
	if out.Tempos.USCicloDuracao.Amostras == 0 {
		out.Lacunas = append(out.Lacunas, "sem amostras de ciclos completos de US no recorte")
	}
	if len(out.Tempos.ExecucaoPorPapel) == 0 {
		out.Lacunas = append(out.Lacunas, "sem amostras de duração de execução por papel no recorte")
	}
	if out.Tempos.CIDuracao.Amostras == 0 {
		out.Lacunas = append(out.Lacunas, "sem amostras de duração de CI no recorte")
	}
	if out.Qualidade.RodadasRevisao == 0 {
		out.Lacunas = append(out.Lacunas, "sem rodadas de revisão registradas no recorte")
	}
	if out.Saude.WorkerEnviosTotal == 0 {
		out.Lacunas = append(out.Lacunas, "sem eventos de envio de worker registrados no recorte")
	}
	return out, nil
}
