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

// VersaoAPIObservabilidade é a menor versão de API que suporta a telemetria de envios de worker,
// telemetria do daemon e estatísticas consolidadas (US #195).
const VersaoAPIObservabilidade = 31

// BucketsIntegracaoSegundos define os limites fixos de histograma compartilhados entre daemon,
// servidor e expositor /metrics para orq_integracao_duracao_segundos.
var BucketsIntegracaoSegundos = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// EnvioWorkerEvento registra uma tentativa de `orq worker enviar` (sucesso ou falha),
// sem texto de prompt, saída, pane ou workspace.
type EnvioWorkerEvento struct {
	OndaID     int64  `json:"onda_id,omitempty"`
	Backend    string `json:"backend"`
	Harness    string `json:"harness,omitempty"`
	Sinal      string `json:"sinal"`
	OK         bool   `json:"ok"`
	DuracaoMs  int64  `json:"duracao_ms,omitempty"`
	OcorridoEm string `json:"ocorrido_em,omitempty"`
}

// DeltaIntegracaoDaemon agrega chamadas e latências locais de uma integração no daemon
// desde o último reporte bem-sucedido.
type DeltaIntegracaoDaemon struct {
	Integracao   string  `json:"integracao"`
	Resultado    string  `json:"resultado"`
	Chamadas     int64   `json:"chamadas"`
	SomaSegundos float64 `json:"soma_segundos"`
	// Buckets guarda contagens não-cumulativas por faixa de BucketsIntegracaoSegundos + overflow (+Inf).
	Buckets []int64 `json:"buckets,omitempty"`
}

// ReporteTelemetriaDaemon envia o registro da instância do daemon e um delta idempotente
// de erros por subsistema e chamadas/latências de integrações locais.
type ReporteTelemetriaDaemon struct {
	InstanciaUID string                  `json:"instancia_uid"`
	Seq          int64                   `json:"seq"`
	Versao       string                  `json:"versao,omitempty"`
	IniciadoEm   string                  `json:"iniciado_em,omitempty"`
	ReportadoEm  string                  `json:"reportado_em,omitempty"`
	Erros        map[string]int64        `json:"erros,omitempty"`
	Integracoes  []DeltaIntegracaoDaemon `json:"integracoes,omitempty"`
}

// AmostraHistogramaOnda representa uma observação de duração de onda encerrada.
type AmostraHistogramaOnda struct {
	Projeto        string
	AutorizacaoAte string
	Segundos       float64
}

// AmostraHistogramaProjeto representa uma observação escalar por projeto.
type AmostraHistogramaProjeto struct {
	Projeto string
	Valor   float64
}

// AmostraHistogramaExecucao representa duração de execução por papel/harness/modelo/esforço (sem projeto, D4).
type AmostraHistogramaExecucao struct {
	Papel    string
	Harness  string
	Modelo   string
	Esforco  string
	Segundos float64
}

// AmostraHistogramaCI representa duração de pipeline observada em ci_observacao.
type AmostraHistogramaCI struct {
	Projeto   string
	Forja     string
	Resultado string
	Segundos  float64
}

// AmostraHistogramaPendencia representa tempo de espera humana em pendencia.
type AmostraHistogramaPendencia struct {
	Projeto  string
	Tipo     string
	Fase     string
	Segundos float64
}

// ChavePendenciaAberta identifica a série de orq_pendencias_abertas.
type ChavePendenciaAberta struct {
	Projeto string
	Tipo    string
	Estado  string
}

// ChaveProjetoTipo identifica a série de orq_pendencia_aberta_idade_max_segundos.
type ChaveProjetoTipo struct {
	Projeto string
	Tipo    string
}

// ChaveBackendHarness identifica a série de orq_workers_ocioso_max_segundos.
type ChaveBackendHarness struct {
	Backend string
	Harness string
}

// ChaveProjetoCategoria identifica a série de orq_us_em_espera.
type ChaveProjetoCategoria struct {
	Projeto   string
	Categoria string
}

// ChaveRevisaoRodada identifica a série de orq_revisoes_rodadas_total.
type ChaveRevisaoRodada struct {
	Projeto      string
	Resultado    string
	CausaRetorno string
}

// ChaveProjetoSeveridade identifica a série de orq_revisoes_achados_total.
type ChaveProjetoSeveridade struct {
	Projeto    string
	Severidade string
}

// ChaveRecorrencia identifica a série de orq_revisoes_recorrencias_total.
type ChaveRecorrencia struct {
	Projeto  string
	Natureza string
	Estagio  string
}

// ChaveProjetoFaixa identifica a série de orq_us_aprovacoes_total.
type ChaveProjetoFaixa struct {
	Projeto string
	Faixa   string
}

// ChaveProjetoStatus identifica a série de orq_us_total.
type ChaveProjetoStatus struct {
	Projeto string
	Status  string
}

// ChaveWorkerAtivo identifica a série de orq_workers_ativos.
type ChaveWorkerAtivo struct {
	Backend string
	Harness string
	Estado  string
}

// ChaveWorkerEnvio identifica a série de orq_worker_envios_total.
type ChaveWorkerEnvio struct {
	Backend string
	Sinal   string
}

// ChaveIntegracao identifica uma série de integração no daemon.
type ChaveIntegracao struct {
	Integracao string
	Resultado  string
}

// HistogramaAcumulado guarda um histograma já bucketizado vindo de deltas persistidos.
type HistogramaAcumulado struct {
	Count   int64
	Sum     float64
	Buckets []int64 // comprimento len(BucketsIntegracaoSegundos)+1 (inclui overflow)
}

// SnapshotMetricasPrometheus reúne o snapshot agregado de baixa cardinalidade lido do Postgres
// para o endpoint /metrics (sem labels proibidos de D4).
type SnapshotMetricasPrometheus struct {
	ColetadoEm time.Time

	// Grupo 1 — Tempos e latências
	OndasDuracao    []AmostraHistogramaOnda
	USCicloDuracao  []AmostraHistogramaProjeto
	ExecucaoDuracao []AmostraHistogramaExecucao
	CIDuracao       []AmostraHistogramaCI
	PendenciaEspera []AmostraHistogramaPendencia
	USRodadasAprov  []AmostraHistogramaProjeto

	// Grupo 2 — Ociosidade e esperas
	PendenciasAbertas      map[ChavePendenciaAberta]int64
	PendenciaIdadeMax      map[ChaveProjetoTipo]float64
	WorkersOciosoMax       map[ChaveBackendHarness]float64
	USEmEspera             map[ChaveProjetoCategoria]int64
	EsperasTecnicasAbertas map[string]int64

	// Grupo 3 — Qualidade e rodadas
	RevisoesRodadas     map[ChaveRevisaoRodada]int64
	RevisoesAchados     map[ChaveProjetoSeveridade]int64
	RevisoesRecorrencia map[ChaveRecorrencia]int64
	RevisoesTrocasExec  map[string]int64
	USAprovacoes        map[ChaveProjetoFaixa]int64

	// Grupo 4 — Saúde operacional
	OndasAtivas       map[string]int64
	USTotal           map[ChaveProjetoStatus]int64
	WorkersAtivos     map[ChaveWorkerAtivo]int64
	WorkerEnvios      map[ChaveWorkerEnvio]int64
	MaquinasOnline    int64
	MaquinasOffline   int64
	DaemonReinicios   int64
	DaemonErros       map[string]int64
	DaemonIntegracoes map[ChaveIntegracao]*HistogramaAcumulado
}

var (
	backendsEnvioValidos = map[string]bool{
		"herdr":        true,
		"hc":           true,
		"desconhecido": true,
	}
	sinaisEnvioValidos = map[string]bool{
		"entregue":           true,
		"entregue_timeout":   true,
		"nao_confirmado":     true,
		"recusado_bloqueado": true,
		"sumiu":              true,
		"erro_backend":       true,
		"uso":                true,
		"nao_suportado":      true,
	}
	subsistemasDaemonValidos = map[string]bool{
		"herdr":          true,
		"pendencias":     true,
		"ci":             true,
		"limpeza":        true,
		"specs":          true,
		"acompanhamento": true,
		"wakeup":         true,
		"canal":          true,
		"heartbeat":      true,
	}
	integracoesValidas = map[string]bool{
		"gitlab": true,
		"github": true,
		"taiga":  true,
		"herdr":  true,
		"hc":     true,
	}
	resultadosIntegracaoValidos = map[string]bool{
		"ok":   true,
		"erro": true,
	}
)

func normalizarBackendEnvio(raw string) string {
	b := strings.ToLower(strings.TrimSpace(raw))
	if b == RuntimeHerdrCore {
		b = "hc"
	}
	if backendsEnvioValidos[b] {
		return b
	}
	return "desconhecido"
}

func normalizarSinalEnvio(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if sinaisEnvioValidos[s] {
		return s
	}
	return "erro_backend"
}

func normalizarLabelCurto(raw string, fallback string, maxLen int) string {
	s := strings.TrimSpace(textoGuardavel(raw))
	if s == "" {
		return fallback
	}
	if maxLen > 0 && len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}

func normalizarEstadoWorker(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "working", "idle", "blocked", "done", "error":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "desconhecido"
	}
}

func categorizarEsperaUS(motivo string) string {
	m := strings.ToLower(strings.TrimSpace(motivo))
	switch {
	case strings.Contains(m, "pend") || strings.Contains(m, "decis") || strings.Contains(m, "duvid") || strings.Contains(m, "autoriz") || strings.Contains(m, "validac"):
		return "pendencia"
	case strings.Contains(m, "ci") || strings.Contains(m, "pipeline") || strings.Contains(m, "build") || strings.Contains(m, "check"):
		return "ci"
	case strings.Contains(m, "tecnic") || strings.Contains(m, "imped") || strings.Contains(m, "ambient") || strings.Contains(m, "infra"):
		return "tecnica"
	case strings.Contains(m, "revis") || strings.Contains(m, "review"):
		return "revisao"
	case strings.Contains(m, "merge") || strings.Contains(m, "mescl"):
		return "merge"
	default:
		return "outro"
	}
}

// RegistrarEnvioWorker grava uma tentativa de `orq worker enviar` fora do diário da onda.
// Nunca armazena texto de prompt, saída, pane nem workspace.
func (s *Store) RegistrarEnvioWorker(ctx context.Context, e EnvioWorkerEvento) error {
	backend := normalizarBackendEnvio(e.Backend)
	sinal := normalizarSinalEnvio(e.Sinal)
	harness := normalizarLabelCurto(e.Harness, "", 40)
	durMs := e.DuracaoMs
	if durMs < 0 {
		durMs = 0
	}
	agora := s.agora()
	ocorrido := strings.TrimSpace(e.OcorridoEm)
	if _, err := time.Parse(time.RFC3339, ocorrido); err != nil {
		ocorrido = agora
	}
	dono := ""
	if u, ok := UsuarioDoContexto(ctx); ok {
		dono = u.ID
	}

	return s.escrever(ctx, func(tx *tx) error {
		maqID, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		var ondaPtr *int64
		if e.OndaID > 0 {
			var existe int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM onda WHERE id = ?`, e.OndaID).Scan(&existe); err == nil && existe == 1 {
				id := e.OndaID
				ondaPtr = &id
			}
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO worker_envio_evento (
				dono_id, maquina_id, onda_id, backend, harness, sinal, ok, duracao_ms, ocorrido_em, registrado_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			dono, maqID, ondaPtr, backend, harness, sinal, e.OK, durMs, ocorrido, agora,
		)
		return err
	})
}

// ReportarTelemetriaDaemon registra a instância do daemon e persiste o delta idempotente
// por (instancia_uid, seq), fora do diário da onda.
func (s *Store) ReportarTelemetriaDaemon(ctx context.Context, r ReporteTelemetriaDaemon) error {
	uid := normalizarLabelCurto(r.InstanciaUID, "", 80)
	if uid == "" {
		return uso("instancia_uid é obrigatório", "informe um identificador de instância do daemon")
	}
	versao := normalizarLabelCurto(r.Versao, "", 64)
	agora := s.agora()
	iniciado := strings.TrimSpace(r.IniciadoEm)
	if _, err := time.Parse(time.RFC3339, iniciado); err != nil {
		iniciado = agora
	}
	reportado := strings.TrimSpace(r.ReportadoEm)
	if _, err := time.Parse(time.RFC3339, reportado); err != nil {
		reportado = agora
	}

	errosLimpos := map[string]int64{}
	for sub, n := range r.Erros {
		k := strings.ToLower(strings.TrimSpace(sub))
		if subsistemasDaemonValidos[k] && n > 0 {
			errosLimpos[k] += n
		}
	}

	numBuckets := len(BucketsIntegracaoSegundos) + 1
	integracoesLimpas := make([]DeltaIntegracaoDaemon, 0, len(r.Integracoes))
	for _, it := range r.Integracoes {
		nome := strings.ToLower(strings.TrimSpace(it.Integracao))
		res := strings.ToLower(strings.TrimSpace(it.Resultado))
		if !integracoesValidas[nome] || !resultadosIntegracaoValidos[res] || it.Chamadas <= 0 {
			continue
		}
		soma := it.SomaSegundos
		if math.IsNaN(soma) || math.IsInf(soma, 0) || soma < 0 {
			soma = 0
		}
		buckets := make([]int64, numBuckets)
		for i := 0; i < numBuckets && i < len(it.Buckets); i++ {
			if it.Buckets[i] > 0 {
				buckets[i] = it.Buckets[i]
			}
		}
		integracoesLimpas = append(integracoesLimpas, DeltaIntegracaoDaemon{
			Integracao:   nome,
			Resultado:    res,
			Chamadas:     it.Chamadas,
			SomaSegundos: soma,
			Buckets:      buckets,
		})
	}
	sort.Slice(integracoesLimpas, func(i, j int) bool {
		if integracoesLimpas[i].Integracao != integracoesLimpas[j].Integracao {
			return integracoesLimpas[i].Integracao < integracoesLimpas[j].Integracao
		}
		return integracoesLimpas[i].Resultado < integracoesLimpas[j].Resultado
	})

	errosJSON, err := json.Marshal(errosLimpos)
	if err != nil {
		return err
	}
	integJSON, err := json.Marshal(integracoesLimpas)
	if err != nil {
		return err
	}

	dono := ""
	if u, ok := UsuarioDoContexto(ctx); ok {
		dono = u.ID
	}

	return s.escrever(ctx, func(tx *tx) error {
		maqID, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO daemon_instancia (instancia_uid, dono_id, maquina_id, versao, iniciado_em, ultimo_reporte_em)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (instancia_uid) DO UPDATE SET
				ultimo_reporte_em = EXCLUDED.ultimo_reporte_em,
				versao = CASE WHEN EXCLUDED.versao <> '' THEN EXCLUDED.versao ELSE daemon_instancia.versao END`,
			uid, dono, maqID, versao, iniciado, reportado,
		)
		if err != nil {
			return err
		}
		if r.Seq >= 1 {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO daemon_telemetria (instancia_uid, seq, dono_id, maquina_id, erros_json, integracoes_json, reportado_em)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (instancia_uid, seq) DO NOTHING`,
				uid, r.Seq, dono, maqID, string(errosJSON), string(integJSON), reportado,
			)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func parseDuracaoRFC3339(de, ate string) (float64, bool) {
	t1, err1 := time.Parse(time.RFC3339, strings.TrimSpace(de))
	t2, err2 := time.Parse(time.RFC3339, strings.TrimSpace(ate))
	if err1 != nil || err2 != nil {
		return 0, false
	}
	d := t2.Sub(t1).Seconds()
	if d < 0 {
		return 0, false
	}
	return d, true
}

type chaveCicloObs struct {
	projeto string
	ref     int64
	ciclo   int64
}

type chaveUSObs struct {
	projeto string
	ref     int64
}

type estadoUSObs struct {
	status string
	ciclo  int64
}

// estadoCiclosConcluidos reproduz o critério canônico de conclusão de ciclo de metricas.go:706–715:
// um ciclo está concluído se possui revisão aprovada naquele ciclo, OU se a US está em status 'done'
// naquele ciclo, OU se o ciclo é anterior ao ciclo atual da US (ciclo < us.ciclo após reabertura).
type estadoCiclosConcluidos struct {
	aprovados map[chaveCicloObs]bool
	usAtual   map[chaveUSObs]estadoUSObs
}

func carregarCiclosConcluidos(ctx context.Context, tx *tx) (estadoCiclosConcluidos, error) {
	est := estadoCiclosConcluidos{
		aprovados: map[chaveCicloObs]bool{},
		usAtual:   map[chaveUSObs]estadoUSObs{},
	}
	rows, err := tx.QueryContext(ctx, `SELECT projeto, ref, ciclo FROM revisao_rodada WHERE resultado = 'aprovada'`)
	if err != nil {
		return est, err
	}
	for rows.Next() {
		var proj string
		var ref, ciclo int64
		if err := rows.Scan(&proj, &ref, &ciclo); err != nil {
			rows.Close()
			return est, err
		}
		est.aprovados[chaveCicloObs{projeto: proj, ref: ref, ciclo: ciclo}] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return est, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT projeto, ref, status, ciclo FROM us`)
	if err != nil {
		return est, err
	}
	for rows.Next() {
		var proj, st string
		var ref, ciclo int64
		if err := rows.Scan(&proj, &ref, &st, &ciclo); err != nil {
			rows.Close()
			return est, err
		}
		est.usAtual[chaveUSObs{projeto: proj, ref: ref}] = estadoUSObs{status: st, ciclo: ciclo}
	}
	rows.Close()
	return est, rows.Err()
}

func (e estadoCiclosConcluidos) concluido(projeto string, ref, ciclo int64) bool {
	if e.aprovados[chaveCicloObs{projeto: projeto, ref: ref, ciclo: ciclo}] {
		return true
	}
	if u, ok := e.usAtual[chaveUSObs{projeto: projeto, ref: ref}]; ok {
		return (u.status == "done" && ciclo == u.ciclo) || (u.ciclo > 0 && ciclo < u.ciclo)
	}
	return false
}

// ColetarMetricasPrometheus lê o estado agregado global da Central para o expositor /metrics.
// Respeita estritamente a política de cardinalidade de D4.
func (s *Store) ColetarMetricasPrometheus(ctx context.Context) (SnapshotMetricasPrometheus, error) {
	agora := s.Now().UTC()
	out := SnapshotMetricasPrometheus{
		ColetadoEm:             agora,
		PendenciasAbertas:      map[ChavePendenciaAberta]int64{},
		PendenciaIdadeMax:      map[ChaveProjetoTipo]float64{},
		WorkersOciosoMax:       map[ChaveBackendHarness]float64{},
		USEmEspera:             map[ChaveProjetoCategoria]int64{},
		EsperasTecnicasAbertas: map[string]int64{},
		RevisoesRodadas:        map[ChaveRevisaoRodada]int64{},
		RevisoesAchados:        map[ChaveProjetoSeveridade]int64{},
		RevisoesRecorrencia:    map[ChaveRecorrencia]int64{},
		RevisoesTrocasExec:     map[string]int64{},
		USAprovacoes:           map[ChaveProjetoFaixa]int64{},
		OndasAtivas:            map[string]int64{},
		USTotal:                map[ChaveProjetoStatus]int64{},
		WorkersAtivos:          map[ChaveWorkerAtivo]int64{},
		WorkerEnvios:           map[ChaveWorkerEnvio]int64{},
		DaemonErros:            map[string]int64{},
		DaemonIntegracoes:      map[ChaveIntegracao]*HistogramaAcumulado{},
	}

	err := s.ler(ctx, func(tx *tx) error {
		// 1. Ondas (ativas e duração de encerradas)
		rows, err := tx.QueryContext(ctx, `
			SELECT o.id, o.autorizacao_ate, o.criada_em, o.encerrada_em,
				COALESCE((SELECT u.projeto FROM us u WHERE u.onda_id = o.id ORDER BY u.posicao ASC, u.ref ASC LIMIT 1), 'sem_projeto')
			FROM onda o`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var aut, criada, proj string
			var encerrada sql.NullString
			if err := rows.Scan(&id, &aut, &criada, &encerrada, &proj); err != nil {
				rows.Close()
				return err
			}
			proj = normalizarLabelCurto(proj, "sem_projeto", 64)
			if !encerrada.Valid || strings.TrimSpace(encerrada.String) == "" {
				out.OndasAtivas[proj]++
			} else if d, ok := parseDuracaoRFC3339(criada, encerrada.String); ok {
				out.OndasDuracao = append(out.OndasDuracao, AmostraHistogramaOnda{
					Projeto:        proj,
					AutorizacaoAte: normalizarLabelCurto(aut, "desconhecido", 32),
					Segundos:       d,
				})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 2. US em ondas abertas (status e em espera)
		rows, err = tx.QueryContext(ctx, `
			SELECT u.projeto, u.status, COALESCE(u.espera_motivo, '')
			FROM us u
			JOIN onda o ON o.id = u.onda_id
			WHERE o.encerrada_em IS NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, st, espera string
			if err := rows.Scan(&proj, &st, &espera); err != nil {
				rows.Close()
				return err
			}
			proj = normalizarLabelCurto(proj, "sem_projeto", 64)
			out.USTotal[ChaveProjetoStatus{Projeto: proj, Status: st}]++
			if strings.TrimSpace(espera) != "" {
				out.USEmEspera[ChaveProjetoCategoria{Projeto: proj, Categoria: categorizarEsperaUS(espera)}]++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 3. Ciclos completos de US e execuções por papel a partir de telemetria_evento.
		// Alinhado ao motor canônico de metricas.go (B1a: despacho com papel=="revisao" não abre
		// despacho de implementação; B1b: ciclos concluídos incluem aprovação, done atual ou ciclo < us.ciclo).
		concluidos, err := carregarCiclosConcluidos(ctx, tx)
		if err != nil {
			return err
		}
		type cicloLimites struct {
			inicio           time.Time
			fim              time.Time
			temIni           bool
			temFim           bool
			despachosAbertos int
			revisoesAbertas  int
			bloqueiosAbertos int
		}
		ciclos := map[chaveCicloObs]*cicloLimites{}
		type execKey struct {
			projeto string
			ref     int64
			ciclo   int64
			rodada  int64
			papel   string
		}
		type execSpan struct {
			ini     time.Time
			modelo  string
			esforco string
		}
		despachos := map[execKey]execSpan{}
		revisoesIni := map[execKey]execSpan{}

		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, ref, ciclo, COALESCE(rodada, 0), tipo, COALESCE(origem_em, observado_em),
				COALESCE(papel, ''), COALESCE(modelo, ''), COALESCE(esforco, '')
			FROM telemetria_evento
			ORDER BY id ASC`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, tipo, tsStr, papel, modelo, esforco string
			var ref, ciclo, rodada int64
			if err := rows.Scan(&proj, &ref, &ciclo, &rodada, &tipo, &tsStr, &papel, &modelo, &esforco); err != nil {
				rows.Close()
				return err
			}
			ts, errT := time.Parse(time.RFC3339, strings.TrimSpace(tsStr))
			if errT != nil {
				continue
			}
			ck := chaveCicloObs{projeto: proj, ref: ref, ciclo: ciclo}
			cl := ciclos[ck]
			if cl == nil {
				cl = &cicloLimites{}
				ciclos[ck] = cl
			}
			if tipo == "elegivel" || tipo == "despacho" {
				if !cl.temIni || ts.Before(cl.inicio) {
					cl.inicio, cl.temIni = ts, true
				}
			}
			if tipo == "revisao_fim" || tipo == "relatorio_disponivel" {
				if !cl.temFim || ts.After(cl.fim) {
					cl.fim, cl.temFim = ts, true
				}
			}
			papelNorm := normalizarLabelCurto(papel, "implementacao", 32)
			ek := execKey{projeto: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: papelNorm}
			switch tipo {
			case "despacho":
				// metricas.go:1360–1364: só abre intervalo de execução quando não é papel de revisão.
				if papelNorm != "revisao" {
					cl.despachosAbertos++
					despachos[ek] = execSpan{
						ini:     ts,
						modelo:  normalizarLabelCurto(modelo, "desconhecido", 64),
						esforco: normalizarLabelCurto(esforco, "desconhecido", 32),
					}
				}
			case "relatorio_disponivel":
				if papelNorm != "revisao" {
					if cl.despachosAbertos > 0 {
						cl.despachosAbertos--
					}
					if sp, ok := despachos[ek]; ok && !ts.Before(sp.ini) {
						out.ExecucaoDuracao = append(out.ExecucaoDuracao, AmostraHistogramaExecucao{
							Papel:    papelNorm,
							Harness:  "desconhecido",
							Modelo:   sp.modelo,
							Esforco:  sp.esforco,
							Segundos: ts.Sub(sp.ini).Seconds(),
						})
						delete(despachos, ek)
					}
				}
			case "revisao_inicio":
				cl.revisoesAbertas++
				ekRev := execKey{projeto: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: "revisao"}
				revisoesIni[ekRev] = execSpan{
					ini:     ts,
					modelo:  normalizarLabelCurto(modelo, "desconhecido", 64),
					esforco: normalizarLabelCurto(esforco, "desconhecido", 32),
				}
			case "revisao_fim":
				if cl.revisoesAbertas > 0 {
					cl.revisoesAbertas--
				}
				ekRev := execKey{projeto: proj, ref: ref, ciclo: ciclo, rodada: rodada, papel: "revisao"}
				if sp, ok := revisoesIni[ekRev]; ok && !ts.Before(sp.ini) {
					out.ExecucaoDuracao = append(out.ExecucaoDuracao, AmostraHistogramaExecucao{
						Papel:    "revisao",
						Harness:  "desconhecido",
						Modelo:   sp.modelo,
						Esforco:  sp.esforco,
						Segundos: ts.Sub(sp.ini).Seconds(),
					})
					delete(revisoesIni, ekRev)
				}
			case "bloqueio":
				cl.bloqueiosAbertos++
			case "resposta", "retomada":
				if cl.bloqueiosAbertos > 0 {
					cl.bloqueiosAbertos--
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for ck, cl := range ciclos {
			if concluidos.concluido(ck.projeto, ck.ref, ck.ciclo) && cl.temIni && cl.temFim && !cl.fim.Before(cl.inicio) &&
				cl.despachosAbertos == 0 && cl.revisoesAbertas == 0 && cl.bloqueiosAbertos == 0 {
				out.USCicloDuracao = append(out.USCicloDuracao, AmostraHistogramaProjeto{
					Projeto: normalizarLabelCurto(ck.projeto, "sem_projeto", 64),
					Valor:   cl.fim.Sub(cl.inicio).Seconds(),
				})
			}
		}

		// 4. Workers (ativos, ociosidade máxima e execuções concluídas de worker_sessao)
		rows, err = tx.QueryContext(ctx, `
			SELECT backend, harness, modelo, esforco, papel, estado, ativo, iniciado_em, encerrado_em, ocioso_desde, duracao_ms
			FROM worker_sessao`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var backend, harness, modelo, esforco, papel, estado, ini, enc, ocioso string
			var ativo bool
			var durMs int64
			if err := rows.Scan(&backend, &harness, &modelo, &esforco, &papel, &estado, &ativo, &ini, &enc, &ocioso, &durMs); err != nil {
				rows.Close()
				return err
			}
			bNorm := normalizarBackendEnvio(backend)
			hNorm := normalizarLabelCurto(harness, "desconhecido", 40)
			eNorm := normalizarEstadoWorker(estado)
			if ativo {
				out.WorkersAtivos[ChaveWorkerAtivo{Backend: bNorm, Harness: hNorm, Estado: eNorm}]++
				if (eNorm == "idle" || strings.EqualFold(estado, "parado")) && strings.TrimSpace(ocioso) != "" {
					if tOcioso, errT := time.Parse(time.RFC3339, strings.TrimSpace(ocioso)); errT == nil {
						idade := agora.Sub(tOcioso).Seconds()
						if idade < 0 {
							idade = 0
						}
						ch := ChaveBackendHarness{Backend: bNorm, Harness: hNorm}
						if cur, ok := out.WorkersOciosoMax[ch]; !ok || idade > cur {
							out.WorkersOciosoMax[ch] = idade
						}
					}
				}
			} else if papel != "" {
				var seg float64
				var okDur bool
				if durMs > 0 {
					seg, okDur = float64(durMs)/1000.0, true
				} else if enc != "" {
					seg, okDur = parseDuracaoRFC3339(ini, enc)
				}
				if okDur {
					out.ExecucaoDuracao = append(out.ExecucaoDuracao, AmostraHistogramaExecucao{
						Papel:    normalizarLabelCurto(papel, "implementacao", 32),
						Harness:  hNorm,
						Modelo:   normalizarLabelCurto(modelo, "desconhecido", 64),
						Esforco:  normalizarLabelCurto(esforco, "desconhecido", 32),
						Segundos: seg,
					})
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Complementa ociosidade máxima a partir de acompanhamento_observacao_estado em ondas abertas.
		rows, err = tx.QueryContext(ctx, `
			SELECT a.parado_desde
			FROM acompanhamento_observacao_estado a
			JOIN onda o ON o.id = a.onda_id
			WHERE o.encerrada_em IS NULL
				AND a.estado_observado IN ('ocioso', 'parado')
				AND a.parado_desde IS NOT NULL AND a.parado_desde <> ''`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var paradoDesde string
			if err := rows.Scan(&paradoDesde); err != nil {
				rows.Close()
				return err
			}
			if tParado, errT := time.Parse(time.RFC3339, strings.TrimSpace(paradoDesde)); errT == nil {
				idade := agora.Sub(tParado).Seconds()
				if idade < 0 {
					idade = 0
				}
				ch := ChaveBackendHarness{Backend: "herdr", Harness: "desconhecido"}
				if cur, ok := out.WorkersOciosoMax[ch]; !ok || idade > cur {
					out.WorkersOciosoMax[ch] = idade
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 5. CI observações
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, forja, estado_aceite, duracao_total_s, primeira_observacao_em, termino_em
			FROM ci_observacao`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, forja, resultado, prim string
			var durS sql.NullInt64
			var term sql.NullString
			if err := rows.Scan(&proj, &forja, &resultado, &durS, &prim, &term); err != nil {
				rows.Close()
				return err
			}
			var seg float64
			var okDur bool
			if durS.Valid && durS.Int64 >= 0 {
				seg, okDur = float64(durS.Int64), true
			} else if term.Valid {
				seg, okDur = parseDuracaoRFC3339(prim, term.String)
			}
			if okDur {
				out.CIDuracao = append(out.CIDuracao, AmostraHistogramaCI{
					Projeto:   normalizarLabelCurto(proj, "sem_projeto", 64),
					Forja:     normalizarLabelCurto(forja, "desconhecido", 16),
					Resultado: normalizarLabelCurto(resultado, "pendente", 32),
					Segundos:  seg,
				})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 6. Pendências (abertas, idade máxima e tempos de espera humana)
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, tipo, aberta, aberta_em, respondida_em, resolvida_em
			FROM pendencia`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, tipo, abertaEm string
			var aberta bool
			var respEm, resEm sql.NullString
			if err := rows.Scan(&proj, &tipo, &aberta, &abertaEm, &respEm, &resEm); err != nil {
				rows.Close()
				return err
			}
			proj = normalizarLabelCurto(proj, "sem_projeto", 64)
			tipo = normalizarLabelCurto(tipo, "duvida", 32)
			if aberta {
				est := "aberta"
				if respEm.Valid && strings.TrimSpace(respEm.String) != "" {
					est = "respondida"
				}
				out.PendenciasAbertas[ChavePendenciaAberta{Projeto: proj, Tipo: tipo, Estado: est}]++
				if tAb, errT := time.Parse(time.RFC3339, strings.TrimSpace(abertaEm)); errT == nil {
					idade := agora.Sub(tAb).Seconds()
					if idade < 0 {
						idade = 0
					}
					ch := ChaveProjetoTipo{Projeto: proj, Tipo: tipo}
					if cur, ok := out.PendenciaIdadeMax[ch]; !ok || idade > cur {
						out.PendenciaIdadeMax[ch] = idade
					}
				}
			}
			if respEm.Valid && strings.TrimSpace(respEm.String) != "" {
				if d, ok := parseDuracaoRFC3339(abertaEm, respEm.String); ok {
					out.PendenciaEspera = append(out.PendenciaEspera, AmostraHistogramaPendencia{
						Projeto: proj, Tipo: tipo, Fase: "ate_resposta", Segundos: d,
					})
				}
			}
			if resEm.Valid && strings.TrimSpace(resEm.String) != "" {
				if d, ok := parseDuracaoRFC3339(abertaEm, resEm.String); ok {
					out.PendenciaEspera = append(out.PendenciaEspera, AmostraHistogramaPendencia{
						Projeto: proj, Tipo: tipo, Fase: "ate_resolucao", Segundos: d,
					})
				}
				if respEm.Valid && strings.TrimSpace(respEm.String) != "" {
					if d, ok := parseDuracaoRFC3339(respEm.String, resEm.String); ok {
						out.PendenciaEspera = append(out.PendenciaEspera, AmostraHistogramaPendencia{
							Projeto: proj, Tipo: tipo, Fase: "resposta_ate_resolucao", Segundos: d,
						})
					}
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 7. Esperas técnicas abertas
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, COUNT(*)
			FROM espera_tecnica
			WHERE encerrada_em IS NULL
			GROUP BY projeto`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj string
			var n int64
			if err := rows.Scan(&proj, &n); err != nil {
				rows.Close()
				return err
			}
			out.EsperasTecnicasAbertas[normalizarLabelCurto(proj, "sem_projeto", 64)] += n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 8. Rodadas de revisão, achados e aprovações (1ª rodada vs múltiplas)
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, resultado, COALESCE(causa_retorno, 'nenhuma'), COUNT(*)
			FROM revisao_rodada
			GROUP BY projeto, resultado, COALESCE(causa_retorno, 'nenhuma')`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, res, causa string
			var n int64
			if err := rows.Scan(&proj, &res, &causa, &n); err != nil {
				rows.Close()
				return err
			}
			if strings.TrimSpace(causa) == "" {
				causa = "nenhuma"
			}
			out.RevisoesRodadas[ChaveRevisaoRodada{
				Projeto:      normalizarLabelCurto(proj, "sem_projeto", 64),
				Resultado:    res,
				CausaRetorno: causa,
			}] += n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Achados registrados em revisao_achado
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, severidade, COUNT(*)
			FROM revisao_achado
			GROUP BY projeto, severidade`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, sev string
			var n int64
			if err := rows.Scan(&proj, &sev, &n); err != nil {
				rows.Close()
				return err
			}
			out.RevisoesAchados[ChaveProjetoSeveridade{
				Projeto:    normalizarLabelCurto(proj, "sem_projeto", 64),
				Severidade: sev,
			}] += n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Complementa com achados informados apenas em revisao_rodada (sem linhas em revisao_achado)
		rows, err = tx.QueryContext(ctx, `
			SELECT rr.projeto,
				COALESCE(SUM(COALESCE(rr.achados_bloqueante, 0)), 0),
				COALESCE(SUM(COALESCE(rr.achados_serio, 0)), 0),
				COALESCE(SUM(COALESCE(rr.achados_menor, 0)), 0)
			FROM revisao_rodada rr
			WHERE rr.achados_informados = TRUE
				AND NOT EXISTS (
					SELECT 1 FROM revisao_achado ra
					WHERE ra.projeto = rr.projeto AND ra.ref = rr.ref AND ra.ciclo = rr.ciclo AND ra.rodada = rr.rodada
				)
			GROUP BY rr.projeto`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj string
			var b, sr, m int64
			if err := rows.Scan(&proj, &b, &sr, &m); err != nil {
				rows.Close()
				return err
			}
			p := normalizarLabelCurto(proj, "sem_projeto", 64)
			if b > 0 {
				out.RevisoesAchados[ChaveProjetoSeveridade{Projeto: p, Severidade: "bloqueante"}] += b
			}
			if sr > 0 {
				out.RevisoesAchados[ChaveProjetoSeveridade{Projeto: p, Severidade: "serio"}] += sr
			}
			if m > 0 {
				out.RevisoesAchados[ChaveProjetoSeveridade{Projeto: p, Severidade: "menor"}] += m
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// Aprovações 1ª rodada vs múltiplas e rodadas até aprovação
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, MIN(rodada)
			FROM revisao_rodada
			WHERE resultado = 'aprovada'
			GROUP BY projeto, ref, ciclo`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj string
			var minRodada int64
			if err := rows.Scan(&proj, &minRodada); err != nil {
				rows.Close()
				return err
			}
			p := normalizarLabelCurto(proj, "sem_projeto", 64)
			faixa := "multiplas_rodadas"
			if minRodada <= 1 {
				faixa = "primeira_rodada"
			}
			out.USAprovacoes[ChaveProjetoFaixa{Projeto: p, Faixa: faixa}]++
			out.USRodadasAprov = append(out.USRodadasAprov, AmostraHistogramaProjeto{
				Projeto: p,
				Valor:   float64(minRodada),
			})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 9. Recorrências e trocas de executor
		rows, err = tx.QueryContext(ctx, `
			SELECT projeto, natureza, estagio,
				CASE WHEN estagio = 'troca_executor' OR (escalada_tecnica_json IS NOT NULL AND escalada_tecnica_json LIKE '%trocar_executor%') THEN 1 ELSE 0 END
			FROM revisao_classe_decisao`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var proj, nat, est string
			var troca int
			if err := rows.Scan(&proj, &nat, &est, &troca); err != nil {
				rows.Close()
				return err
			}
			p := normalizarLabelCurto(proj, "sem_projeto", 64)
			out.RevisoesRecorrencia[ChaveRecorrencia{Projeto: p, Natureza: nat, Estagio: est}]++
			if troca == 1 {
				out.RevisoesTrocasExec[p]++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 10. Envios de worker
		rows, err = tx.QueryContext(ctx, `
			SELECT backend, sinal, COUNT(*)
			FROM worker_envio_evento
			GROUP BY backend, sinal`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var backend, sinal string
			var n int64
			if err := rows.Scan(&backend, &sinal, &n); err != nil {
				rows.Close()
				return err
			}
			out.WorkerEnvios[ChaveWorkerEnvio{Backend: backend, Sinal: sinal}] += n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 11. Máquinas online/offline
		offlineApos := s.offlineApos()
		rows, err = tx.QueryContext(ctx, `SELECT ultimo_heartbeat FROM maquina`)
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
				out.MaquinasOnline++
			} else {
				out.MaquinasOffline++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		// 12. Reinícios de daemon
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM daemon_instancia`).Scan(&out.DaemonReinicios); err != nil {
			return err
		}

		// 13. Erros e integrações do daemon
		rows, err = tx.QueryContext(ctx, `SELECT erros_json, integracoes_json FROM daemon_telemetria`)
		if err != nil {
			return err
		}
		numBuckets := len(BucketsIntegracaoSegundos) + 1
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
							out.DaemonErros[sub] += n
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
						ch := ChaveIntegracao{Integracao: it.Integracao, Resultado: it.Resultado}
						h := out.DaemonIntegracoes[ch]
						if h == nil {
							h = &HistogramaAcumulado{Buckets: make([]int64, numBuckets)}
							out.DaemonIntegracoes[ch] = h
						}
						h.Count += it.Chamadas
						if it.SomaSegundos > 0 {
							h.Sum += it.SomaSegundos
						}
						for i := 0; i < numBuckets && i < len(it.Buckets); i++ {
							if it.Buckets[i] > 0 {
								h.Buckets[i] += it.Buckets[i]
							}
						}
					}
				}
			}
		}
		rows.Close()
		return rows.Err()
	})
	return out, err
}
