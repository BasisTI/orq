package central

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// FiltroMetricas restringe ConsultarMetricas por projeto, período, modelo, família, onda ou US.
type FiltroMetricas struct {
	Projeto string   `json:"projeto,omitempty"`
	De      string   `json:"de,omitempty"`  // RFC 3339 ou YYYY-MM-DD (início inclusivo UTC)
	Ate     string   `json:"ate,omitempty"` // RFC 3339 ou YYYY-MM-DD (fim inclusivo UTC)
	Modelo  string   `json:"modelo,omitempty"`
	Familia string   `json:"familia,omitempty"`
	OndaID  int64    `json:"onda_id,omitempty"`
	US      *refs.US `json:"us,omitempty"`
}

// MetricaModelo agrega rodadas de revisão por modelo, família e esforço.
type MetricaModelo struct {
	Modelo               *string        `json:"modelo"`
	Familia              *string        `json:"familia"`
	Esforco              *string        `json:"esforco"`
	Rodadas              int            `json:"rodadas"`
	Aprovadas            int            `json:"aprovadas"`
	Devolvidas           int            `json:"devolvidas"`
	Bloqueadas           int            `json:"bloqueadas"`
	Falhas               int            `json:"falhas"`
	ComAchadosInformados int            `json:"com_achados_informados"`
	SemAchadosInformados int            `json:"sem_achados_informados"`
	AprovadasZeroAchados int            `json:"aprovadas_zero_achados"`
	Achados              AchadosRevisao `json:"achados"`
	CausasRetorno        map[string]int `json:"causas_retorno"`
}

// MetricaProjeto agrega rodadas de revisão por projeto.
type MetricaProjeto struct {
	Projeto              string         `json:"projeto"`
	USDistintas          int            `json:"us_distintas"`
	USAprovadas          int            `json:"us_aprovadas"`
	Rodadas              int            `json:"rodadas"`
	ComAchadosInformados int            `json:"com_achados_informados"`
	SemAchadosInformados int            `json:"sem_achados_informados"`
	Achados              AchadosRevisao `json:"achados"`
	CausasRetorno        map[string]int `json:"causas_retorno"`
}

// MetricaUSRodadas resume quantas rodadas uma US (por ciclo) levou até a aprovação.
type MetricaUSRodadas struct {
	US                  string         `json:"us"`
	Projeto             string         `json:"projeto"`
	Ref                 int            `json:"ref"`
	Ciclo               int            `json:"ciclo"`
	Rodadas             int            `json:"rodadas"`
	Aprovada            bool           `json:"aprovada"`
	RodadasAteAprovacao *int           `json:"rodadas_ate_aprovacao"`
	Modelos             []string       `json:"modelos"`
	CausasRetorno       map[string]int `json:"causas_retorno"`
}

// MetricaCiclo resume os tempos medidos de uma US num ciclo usando união de intervalos.
// Campos sem marcos completos ficam nulos (nunca inventados). CaminhoCriticoS pode refletir
// medição parcial em ciclos ainda abertos; CicloTotalS só é preenchido quando CicloCompleto é true.
type MetricaCiclo struct {
	TemposPorOnda          []TemposMarcos `json:"tempos_por_onda,omitempty"`
	US                     string         `json:"us"`
	Projeto                string         `json:"projeto"`
	Ref                    int            `json:"ref"`
	Ciclo                  int            `json:"ciclo"`
	Eventos                int            `json:"eventos"`
	FilaS                  *int64         `json:"fila_s"`
	ExecucaoS              *int64         `json:"execucao_s"`
	FimTestesAteEntregaS   *int64         `json:"fim_testes_ate_entrega_s"`
	EsperaCIS              *int64         `json:"espera_ci_s"`
	RevisaoS               *int64         `json:"revisao_s"`
	BloqueioS              *int64         `json:"bloqueio_s"`
	RespostaS              *int64         `json:"resposta_s"`
	PosRespostaAteRetomada *int64         `json:"pos_resposta_ate_retomada_s"`
	TempoAteDecisaoS       *int64         `json:"tempo_ate_decisao_s"`
	CaminhoCriticoS        *int64         `json:"caminho_critico_s"`
	CicloCompleto          bool           `json:"ciclo_completo"`
	CicloTotalS            *int64         `json:"ciclo_total_s"`
	RetomadasAutomaticas   int            `json:"retomadas_automaticas"`
	RetomadasManuais       int            `json:"retomadas_manuais"`
	DespachosEmAberto      int            `json:"despachos_em_aberto"`
	RevisoesEmAberto       int            `json:"revisoes_em_aberto"`
	BloqueiosEmAberto      int            `json:"bloqueios_em_aberto"`
}

// MetricaClasse agrega recorrência, regressões, falsos aceites e tempo até decisão por classe de causa (US #145).
type MetricaClasse struct {
	ClasseCausa      string `json:"classe_causa"`
	PRURL            string `json:"pr_url,omitempty"`
	Rodadas          int    `json:"rodadas"`
	Ocorrencias      int    `json:"ocorrencias"`
	Regressoes       int    `json:"regressoes"`
	FalsosAceites    int    `json:"falsos_aceites"`
	EscaladasClasse  int    `json:"escaladas_classe"`
	DecisoesDesenho  int    `json:"decisoes_desenho"`
	TempoAteDecisaoS *int64 `json:"tempo_ate_decisao_s"`
}

// ResumoRetomadas agrega contagens de retomadas automáticas e manuais (apenas envios comprovados),
// além de autorizadas sem envio, incertas, impedidas e evitadas por relatório (US #145).
type ResumoRetomadas struct {
	Automaticas          int `json:"automaticas"`
	Manuais              int `json:"manuais"`
	AutorizadasSemEnvio  int `json:"autorizadas_sem_envio"`
	Incertas             int `json:"incertas"`
	Impedidas            int `json:"impedidas"`
	EvitadasPorRelatorio int `json:"evitadas_por_relatorio"`
}

// IndicadoresQualidade mantém regressões e falsos aceites como indicadores de qualidade (US #145).
type IndicadoresQualidade struct {
	Regressoes         int `json:"regressoes"`
	FalsosAceites      int `json:"falsos_aceites"`
	ClassesRecorrentes int `json:"classes_recorrentes"`
	DecisoesDesenho    int `json:"decisoes_desenho"`
}

// PercentisSegundos agrega amostras em segundos com P50 e P90 (método nearest-rank).
// Sem amostras, P50S e P90S ficam nulos (nunca inventados).
type PercentisSegundos struct {
	Amostras int    `json:"amostras"`
	P50S     *int64 `json:"p50_s"`
	P90S     *int64 `json:"p90_s"`
}

// LacunasMetricas explicita ausências de dados no recorte consultado.
type LacunasMetricas struct {
	CiclosSemDespacho           int `json:"ciclos_sem_despacho"`
	CiclosSemFimTestes          int `json:"ciclos_sem_fim_testes"`
	CiclosSemEsperaCI           int `json:"ciclos_sem_espera_ci"`
	CiclosSemRevisao            int `json:"ciclos_sem_revisao"`
	CiclosSemCaminhoCritico     int `json:"ciclos_sem_caminho_critico"`
	CiclosIncompletos           int `json:"ciclos_incompletos"`
	ObservacoesCISemCicloOrigem int `json:"observacoes_ci_sem_ciclo_origem"`
	RevisoesSemAchados          int `json:"revisoes_sem_achados"`
	RevisoesSemCausaRetorno     int `json:"revisoes_sem_causa_retorno"`
	RevisoesSemClasseCausa      int `json:"revisoes_sem_classe_causa"`
}

// ResumoMetricas resume tempos (P50/P90), causas de retorno, retomadas, qualidade e lacunas do recorte.
// Ciclo considera apenas ciclos completos com limites inicial e final comprovados.
type ResumoMetricas struct {
	TotalCiclos         int                  `json:"total_ciclos"`
	TotalUS             int                  `json:"total_us"`
	TempoAteDespacho    PercentisSegundos    `json:"tempo_ate_despacho"`
	FimTestesAteEntrega PercentisSegundos    `json:"fim_testes_ate_entrega"`
	EsperaCI            PercentisSegundos    `json:"espera_ci"`
	Revisao             PercentisSegundos    `json:"revisao"`
	TempoAteDecisao     PercentisSegundos    `json:"tempo_ate_decisao"`
	Ciclo               PercentisSegundos    `json:"ciclo"`
	Retomadas           ResumoRetomadas      `json:"retomadas"`
	Qualidade           IndicadoresQualidade `json:"qualidade"`
	CausasRetorno       map[string]int       `json:"causas_retorno"`
	Lacunas             LacunasMetricas      `json:"lacunas"`
}

// DeltaPercentis compara percentis entre o recorte atual e a linha de base.
// Delta é atual - base (negativo indica redução); fica nulo quando qualquer lado não tem amostra
// ou quando os recortes não são comparáveis.
type DeltaPercentis struct {
	Atual    PercentisSegundos `json:"atual"`
	Base     PercentisSegundos `json:"base"`
	DeltaP50 *int64            `json:"delta_p50_s"`
	DeltaP90 *int64            `json:"delta_p90_s"`
}

// ComparacaoMetricas compara dois relatórios (ex.: onda atual vs linha de base de dezembro)
// pelo mesmo recorte e limite de onda, preservando lacunas sem atribuir economia a esperas sobrepostas.
type ComparacaoMetricas struct {
	OndaAtual               int64          `json:"onda_atual,omitempty"`
	OndaBase                int64          `json:"onda_base,omitempty"`
	LimiteOndaAtual         string         `json:"limite_onda_atual,omitempty"`
	LimiteOndaBase          string         `json:"limite_onda_base,omitempty"`
	RecorteCompativel       bool           `json:"recorte_compativel"`
	MotivoIncompatibilidade string         `json:"motivo_incompatibilidade,omitempty"`
	Atual                   ResumoMetricas `json:"atual"`
	Base                    ResumoMetricas `json:"base"`
	TempoAteDespacho        DeltaPercentis `json:"tempo_ate_despacho"`
	FimTestesAteEntrega     DeltaPercentis `json:"fim_testes_ate_entrega"`
	EsperaCI                DeltaPercentis `json:"espera_ci"`
	Revisao                 DeltaPercentis `json:"revisao"`
	TempoAteDecisao         DeltaPercentis `json:"tempo_ate_decisao"`
	Ciclo                   DeltaPercentis `json:"ciclo"`
}

// RelatorioMetricas é o retorno de ConsultarMetricas.
type RelatorioMetricas struct {
	Classificacoes []ClassificacaoCiclo `json:"classificacoes,omitzero"`
	Revisoes       []RevisaoRodada      `json:"revisoes"`
	PorModelo      []MetricaModelo      `json:"por_modelo"`
	PorProjeto     []MetricaProjeto     `json:"por_projeto"`
	PorClasse      []MetricaClasse      `json:"por_classe"`
	USRodadas      []MetricaUSRodadas   `json:"us_rodadas"`
	Ciclos         []MetricaCiclo       `json:"ciclos"`
	Resumo         ResumoMetricas       `json:"resumo"`
}

func parseLimitePeriodo(nome, s string, fimDoDia bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		if fimDoDia {
			t = t.Add(24*time.Hour - time.Second)
		}
		return t.UTC().Format(time.RFC3339), nil
	}
	return "", uso(fmt.Sprintf("%s %q inválido", nome, s), "use YYYY-MM-DD ou RFC 3339 UTC")
}

// ConsultarMetricas agrega revisões (por modelo, projeto e US/ciclo) e tempos por ciclo com
// união de intervalos, respeitando o recorte de visibilidade de papéis (US #57).
//
// Semântica de filtro por modelo/família (Desenho A — US #144):
//   - Revisões e agregados PorModelo/PorProjeto/USRodadas refletem as rodadas filtradas pelo modelo/família.
//   - Para Ciclos e Resumo (P50/P90), o filtro por modelo/família SELECIONA os ciclos em que esse
//     modelo/família atuou (em revisão ou telemetria) e mede TODOS os marcos desses ciclos, para que
//     uma fase isolada nunca vire "ciclo completo".
//   - Percentis P50/P90 de ciclo incluem apenas ciclos completos: com marco inicial, conclusão
//     comprovada no recorte, sem truncamento nas bordas (--de/--ate) e com todos os pares fechados
//     (sem despachos, revisões ou bloqueios em aberto).
func (s *Store) ConsultarMetricas(ctx context.Context, coord *Coordenador, f FiltroMetricas) (RelatorioMetricas, error) {
	de, err := parseLimitePeriodo("--de", f.De, false)
	if err != nil {
		return RelatorioMetricas{}, err
	}
	ate, err := parseLimitePeriodo("--ate", f.Ate, true)
	if err != nil {
		return RelatorioMetricas{}, err
	}
	out := RelatorioMetricas{
		Revisoes:   []RevisaoRodada{},
		PorModelo:  []MetricaModelo{},
		PorProjeto: []MetricaProjeto{},
		PorClasse:  []MetricaClasse{},
		USRodadas:  []MetricaUSRodadas{},
		Ciclos:     []MetricaCiclo{},
	}
	var classesCiclo classificacoesMetricas
	var telEventos []EventoTelemetria
	extras := map[int64]complementoMarco{}
	versao, negociada := VersaoAPIDoContexto(ctx)
	detalhar := !negociada || versao >= APIMarcos
	var retomadas []RetomadaTentativa
	var achados []AchadoRevisao
	var decisoesClasse []RevisaoClasseDecisao
	type obsIntervalo struct {
		projeto string
		ref     int
		ciclo   int
		inicio  time.Time
		fim     time.Time
	}
	var ciObs []obsIntervalo
	obsCISemCicloOrigem := 0
	ciclosConcluidos := map[chaveCicloMetrica]bool{}
	ciclosTruncados := map[chaveCicloMetrica]bool{}
	type chaveCiclo struct {
		projeto string
		ref     int
		ciclo   int
	}
	historicoCiclo := map[chaveCiclo][]RevisaoRodada{}
	err = s.ler(ctx, func(tx *tx) error {
		var alvoUS *usAlvo
		if f.US != nil {
			a, err := resolverUS(ctx, tx, *f.US, coord)
			if err != nil {
				return err
			}
			alvoUS = &a
		}
		filtroDono, argsDono := condicaoDono(ctx, "o.dono_id")

		if s.incluiClassificacao(ctx) {
			var err error
			classesCiclo, err = lerClassificacoesMetricas(ctx, tx, f, alvoUS, de, ate)
			if err != nil {
				return err
			}
		}
		// 1. Revisões (o recorte de dono segue a onda atual da US; r.onda_id é preservado para o filtro histórico).
		var wRev []string
		var aRev []any
		if f.Projeto != "" {
			wRev, aRev = append(wRev, "r.projeto = ?"), append(aRev, f.Projeto)
		}
		if de != "" {
			wRev, aRev = append(wRev, "r.registrada_em >= ?"), append(aRev, de)
		}
		if ate != "" {
			wRev, aRev = append(wRev, "r.registrada_em <= ?"), append(aRev, ate)
		}
		if f.Modelo != "" {
			wRev, aRev = append(wRev, "r.modelo = ?"), append(aRev, f.Modelo)
		}
		if f.Familia != "" {
			wRev, aRev = append(wRev, "r.familia = ?"), append(aRev, strings.ToLower(f.Familia))
		}
		if f.OndaID != 0 {
			wRev, aRev = append(wRev, "r.onda_id = ?"), append(aRev, f.OndaID)
		}
		if alvoUS != nil {
			wRev, aRev = append(wRev, "r.projeto = ? AND r.ref = ?"), append(aRev, alvoUS.Projeto, alvoUS.Ref)
		}
		qRev := `SELECT ` + s.colsRevisaoSQL("r.") + `
			FROM revisao_rodada r JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono
		argsRev := append(append([]any{}, argsDono...), aRev...)
		if len(wRev) > 0 {
			qRev += " AND " + strings.Join(wRev, " AND ")
		}
		qRev += " ORDER BY r.registrada_em, r.id"
		rows, err := tx.QueryContext(ctx, qRev, argsRev...)
		if err != nil {
			return err
		}
		for rows.Next() {
			r, err := scanRevisao(rows.Scan)
			if err != nil {
				rows.Close()
				return err
			}
			out.Revisoes = append(out.Revisoes, r)
			classesCiclo.fato(r.OndaID, r.Projeto, r.Ref, r.Ciclo)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// 1b. Histórico completo de cada (US, ciclo) retornado, para calcular rodadas_ate_aprovacao
		// sem distorção quando há filtro por modelo ou família.
		for _, r := range out.Revisoes {
			k := chaveCiclo{r.Projeto, r.Ref, r.Ciclo}
			if _, ok := historicoCiclo[k]; ok {
				continue
			}
			hrows, err := tx.QueryContext(ctx, `SELECT `+s.colsRevisaoSQL("r.")+`
				FROM revisao_rodada r WHERE r.projeto = ? AND r.ref = ? AND r.ciclo = ? ORDER BY r.rodada, r.id`, k.projeto, k.ref, k.ciclo)
			if err != nil {
				return err
			}
			var lista []RevisaoRodada
			for hrows.Next() {
				hr, err := scanRevisao(hrows.Scan)
				if err != nil {
					hrows.Close()
					return err
				}
				lista = append(lista, hr)
			}
			if err := hrows.Close(); err != nil {
				return err
			}
			if err := hrows.Err(); err != nil {
				return err
			}
			historicoCiclo[k] = lista
		}

		// 2. Telemetria (o recorte de dono segue a onda atual da US; t.onda_id é preservado para o filtro histórico).
		// Quando há filtro por modelo ou família, primeiro seleciona os ciclos onde esse modelo/família
		// atuou (em revisões ou telemetria) e então carrega TODOS os marcos desses ciclos.
		var ciclosFiltrados map[chaveCicloMetrica]bool
		if f.Modelo != "" || f.Familia != "" {
			ciclosFiltrados = map[chaveCicloMetrica]bool{}
			for _, r := range out.Revisoes {
				ciclosFiltrados[chaveCicloMetrica{r.Projeto, r.Ref, r.Ciclo}] = true
			}
			var wSel []string
			var aSel []any
			if f.Projeto != "" {
				wSel, aSel = append(wSel, "t.projeto = ?"), append(aSel, f.Projeto)
			}
			if de != "" {
				wSel, aSel = append(wSel, "COALESCE(t.origem_em, t.observado_em) >= ?"), append(aSel, de)
			}
			if ate != "" {
				wSel, aSel = append(wSel, "COALESCE(t.origem_em, t.observado_em) <= ?"), append(aSel, ate)
			}
			if f.Modelo != "" {
				wSel, aSel = append(wSel, "t.modelo = ?"), append(aSel, f.Modelo)
			}
			if f.Familia != "" {
				wSel, aSel = append(wSel, "t.familia = ?"), append(aSel, strings.ToLower(f.Familia))
			}
			if f.OndaID != 0 {
				wSel, aSel = append(wSel, "t.onda_id = ?"), append(aSel, f.OndaID)
			}
			if alvoUS != nil {
				wSel, aSel = append(wSel, "t.projeto = ? AND t.ref = ?"), append(aSel, alvoUS.Projeto, alvoUS.Ref)
			}
			qSel := `SELECT DISTINCT t.projeto, t.ref, t.ciclo, t.onda_id
				FROM telemetria_evento t JOIN onda o ON o.id = t.onda_id WHERE 1=1` + filtroDono
			argsSel := append(append([]any{}, argsDono...), aSel...)
			if len(wSel) > 0 {
				qSel += " AND " + strings.Join(wSel, " AND ")
			}
			srows, err := tx.QueryContext(ctx, qSel, argsSel...)
			if err != nil {
				return err
			}
			for srows.Next() {
				var k chaveCicloMetrica
				var ondaID int64
				if err := srows.Scan(&k.projeto, &k.ref, &k.ciclo, &ondaID); err != nil {
					srows.Close()
					return err
				}
				// Os tempos usam o ciclo inteiro. A classificação é do dono
				// em cujos fatos o modelo ou família foi encontrado.
				classesCiclo.fato(ondaID, k.projeto, k.ref, k.ciclo)
				ciclosFiltrados[k] = true
			}
			if err := srows.Close(); err != nil {
				return err
			}
			if err := srows.Err(); err != nil {
				return err
			}
		}

		var wTel []string
		var aTel []any
		if f.Projeto != "" {
			wTel, aTel = append(wTel, "t.projeto = ?"), append(aTel, f.Projeto)
		}
		if de != "" {
			wTel, aTel = append(wTel, "COALESCE(t.origem_em, t.observado_em) >= ?"), append(aTel, de)
		}
		if ate != "" {
			wTel, aTel = append(wTel, "COALESCE(t.origem_em, t.observado_em) <= ?"), append(aTel, ate)
		}
		if f.OndaID != 0 {
			wTel, aTel = append(wTel, "t.onda_id = ?"), append(aTel, f.OndaID)
		}
		if alvoUS != nil {
			wTel, aTel = append(wTel, "t.projeto = ? AND t.ref = ?"), append(aTel, alvoUS.Projeto, alvoUS.Ref)
		}
		camposTempo, vinculosTempo := "", ""
		if detalhar {
			camposTempo = `, COALESCE(rel.mtime, tr.mtime), tr.conclusao`
			vinculosTempo = `
 LEFT JOIN LATERAL (
    SELECT e.evidencia_json::jsonb->>'modificado_em' AS mtime
    FROM acompanhamento_evento e
    WHERE t.tipo IN ('relatorio_disponivel','revisao_fim')
      AND e.onda_id=t.onda_id AND e.projeto=t.projeto AND e.ref=t.ref
      AND e.ciclo=t.ciclo AND e.rodada=t.rodada AND e.tipo='relatorio_entregue'
      AND (e.evidencia_json::jsonb->>'referencia_marco'=t.referencia
        OR (t.referencia LIKE 'res:%:%' AND e.evidencia_json::jsonb->>'referencia_marco'=split_part(t.referencia,':',1)||':'||split_part(t.referencia,':',2)
            AND t.chave LIKE '%:'||(e.evidencia_json::jsonb->>'referencia_marco')))
      AND (t.sha IS NULL OR e.evidencia_json::jsonb->>'sha_alvo' IS NULL OR e.evidencia_json::jsonb->>'sha_alvo'=t.sha)
      AND e.evidencia_json::jsonb->>'relatorio_papel'=t.papel
    ORDER BY e.seq LIMIT 1
 ) rel ON TRUE
 LEFT JOIN LATERAL (
    SELECT x.relatorio_disponivel_em AS mtime, x.concluida_em AS conclusao
    FROM transicao_execucao x
    WHERE x.estado <> 'superada' AND t.tipo IN ('relatorio_disponivel','revisao_fim')
      AND x.onda_id=t.onda_id AND x.projeto=t.projeto AND x.ref=t.ref
      AND x.ciclo=t.ciclo AND x.rodada=t.rodada AND x.origem_etapa=t.papel
      AND t.referencia=CASE WHEN x.reserva_produtora_id IS NULL THEN 'tr:'||x.id
          ELSE 'res:'||x.reserva_produtora_id||':'||encode(sha256(convert_to(x.pr_url,'UTF8')),'hex') END
    ORDER BY x.id LIMIT 1
 ) tr ON TRUE`
		}
		qTel := `SELECT t.id, t.projeto, t.ref, t.onda_id, t.ciclo, t.rodada, t.tipo, t.chave, t.origem_em, t.observado_em,
			t.papel, t.modelo, t.esforco, t.familia, t.sha, t.referencia, t.causa, t.observacao` + camposTempo + `
			FROM telemetria_evento t JOIN onda o ON o.id = t.onda_id ` + vinculosTempo + ` WHERE 1=1` + filtroDono
		argsTel := append(append([]any{}, argsDono...), aTel...)
		if len(wTel) > 0 {
			qTel += " AND " + strings.Join(wTel, " AND ")
		}
		qTel += " ORDER BY t.projeto, t.ref, t.ciclo, COALESCE(t.origem_em, t.observado_em), t.id"
		trows, err := tx.QueryContext(ctx, qTel, argsTel...)
		if err != nil {
			return err
		}
		for trows.Next() {
			var x complementoMarco
			e, err := scanTelemetria(func(dest ...any) error {
				if detalhar {
					dest = append(dest, &x.mtime, &x.transicao)
				}
				return trows.Scan(dest...)
			})
			if err != nil {
				trows.Close()
				return err
			}
			if ciclosFiltrados != nil && !ciclosFiltrados[chaveCicloMetrica{e.Projeto, e.Ref, e.Ciclo}] {
				continue
			}
			telEventos = append(telEventos, e)
			if detalhar {
				extras[e.ID] = x
			}
			if ciclosFiltrados == nil {
				classesCiclo.fato(e.OndaID, e.Projeto, e.Ref, e.Ciclo)
			}
		}
		if err := trows.Close(); err != nil {
			return err
		}
		if err := trows.Err(); err != nil {
			return err
		}

		// 3. Observações de CI vinculadas às US do recorte, usando EXCLUSIVAMENTE a origem histórica
		// congelada (ci.us_ciclo). Linhas legadas cuja origem de ciclo é incerta (ci.us_ciclo IS NULL)
		// nunca são reatribuídas ao ciclo atual da US: são registradas em lacunas.observacoes_ci_sem_ciclo_origem.
		var wCI []string
		var aCI []any
		if f.Projeto != "" {
			wCI, aCI = append(wCI, "u.projeto = ?"), append(aCI, f.Projeto)
		}
		if de != "" {
			wCI, aCI = append(wCI, "COALESCE(ci.pipeline_criada_em, ci.primeira_observacao_em) >= ?"), append(aCI, de)
		}
		if ate != "" {
			wCI, aCI = append(wCI, "COALESCE(ci.pipeline_criada_em, ci.primeira_observacao_em) <= ?"), append(aCI, ate)
		}
		if f.OndaID != 0 {
			wCI, aCI = append(wCI, "COALESCE(ci.onda_id, a.onda_id, u.onda_id) = ?"), append(aCI, f.OndaID)
		}
		if alvoUS != nil {
			wCI, aCI = append(wCI, "u.projeto = ? AND u.ref = ?"), append(aCI, alvoUS.Projeto, alvoUS.Ref)
		}
		qCI := `SELECT DISTINCT ci.id, u.projeto, u.ref, ci.us_ciclo, ci.onda_id, ci.dono_id,
			COALESCE(ci.pipeline_criada_em, ci.primeira_observacao_em),
			COALESCE(ci.pipeline_finalizada_em, ci.termino_em, '')
			FROM ci_observacao ci
			LEFT JOIN ci_assinatura a ON a.dono_id = ci.dono_id AND a.maquina_id = ci.maquina_id
				AND a.forja = ci.forja AND a.instancia = ci.instancia
				AND a.projeto = ci.projeto AND a.mr_iid = ci.mr_iid
				AND a.us_projeto IS NOT NULL AND a.us_ref IS NOT NULL
			LEFT JOIN mr m ON m.url = ci.mr_url
			JOIN us u ON u.projeto = COALESCE(ci.us_projeto, a.us_projeto, m.projeto)
				AND u.ref = COALESCE(ci.us_ref, a.us_ref, m.ref)
			JOIN onda o ON o.id = u.onda_id
			WHERE 1=1` + filtroDono
		argsCI := append(append([]any{}, argsDono...), aCI...)
		if len(wCI) > 0 {
			qCI += " AND " + strings.Join(wCI, " AND ")
		}
		qCI += " ORDER BY u.projeto, u.ref, ci.id"
		ciRows, err := tx.QueryContext(ctx, qCI, argsCI...)
		if err != nil {
			return err
		}
		for ciRows.Next() {
			var id int64
			var proj, iniStr, fimStr, donoCI string
			var ref int
			var cicloNull, ondaCI sql.NullInt64
			if err := ciRows.Scan(&id, &proj, &ref, &cicloNull, &ondaCI, &donoCI, &iniStr, &fimStr); err != nil {
				ciRows.Close()
				return err
			}
			if fimStr == "" {
				continue
			}
			if !cicloNull.Valid || cicloNull.Int64 <= 0 {
				if ciclosFiltrados == nil {
					obsCISemCicloOrigem++
				}
				continue
			}
			if ciclosFiltrados != nil && !ciclosFiltrados[chaveCicloMetrica{proj, ref, int(cicloNull.Int64)}] {
				continue
			}
			tIni, err1 := time.Parse(time.RFC3339, iniStr)
			tFim, err2 := time.Parse(time.RFC3339, fimStr)
			if err1 != nil || err2 != nil || tFim.Before(tIni) {
				continue
			}
			// Preferir a onda congelada. Sem ela, usar apenas o dono
			// histórico da observação, sem inferir pela US atual.
			if ciclosFiltrados == nil && classesCiclo.selecionadas != nil {
				if ondaCI.Valid {
					classesCiclo.fato(ondaCI.Int64, proj, ref, int(cicloNull.Int64))
				} else if ve(ctx, donoCI) {
					classesCiclo.selecionadas[chaveClassificacao{chaveCicloMetrica{proj, ref, int(cicloNull.Int64)}, donoCI}] = true
				}
			}
			ciObs = append(ciObs, obsIntervalo{
				projeto: proj,
				ref:     ref,
				ciclo:   int(cicloNull.Int64),
				inicio:  tIni.UTC(),
				fim:     tFim.UTC(),
			})
		}
		if err := ciRows.Close(); err != nil {
			return err
		}
		if err := ciRows.Err(); err != nil {
			return err
		}

		// 4. Descobre ciclos concluídos DENTRO do recorte e detecta truncamento em qualquer borda (--de ou --ate).
		usParaChecar := map[chaveCicloMetrica]bool{}
		temMarcoFinalNoRecorte := map[chaveCicloMetrica]bool{}
		for _, r := range out.Revisoes {
			k := chaveCicloMetrica{r.Projeto, r.Ref, r.Ciclo}
			usParaChecar[k] = true
			if r.Resultado == "aprovada" {
				ciclosConcluidos[k] = true
				temMarcoFinalNoRecorte[k] = true
			}
		}
		for _, e := range telEventos {
			k := chaveCicloMetrica{e.Projeto, e.Ref, e.Ciclo}
			usParaChecar[k] = true
			if e.Tipo == "revisao_fim" || e.Tipo == "relatorio_disponivel" {
				temMarcoFinalNoRecorte[k] = true
			}
		}
		for _, o := range ciObs {
			usParaChecar[chaveCicloMetrica{o.projeto, o.ref, o.ciclo}] = true
		}

		for k := range usParaChecar {
			// Verifica se o filtro temporal (--de ou --ate) truncou qualquer borda do ciclo no banco.
			if de != "" || ate != "" {
				var minTel, maxTel, minRev, maxRev, minCI, maxCI sql.NullString
				_ = tx.QueryRowContext(ctx, `
					SELECT MIN(COALESCE(origem_em, observado_em)), MAX(COALESCE(origem_em, observado_em))
					FROM telemetria_evento t JOIN onda o ON o.id=t.onda_id WHERE t.projeto = ? AND t.ref = ? AND t.ciclo = ?`+filtroDono, append([]any{k.projeto, k.ref, k.ciclo}, argsDono...)...).Scan(&minTel, &maxTel)
				_ = tx.QueryRowContext(ctx, `
					SELECT MIN(registrada_em), MAX(registrada_em)
					FROM revisao_rodada WHERE projeto = ? AND ref = ? AND ciclo = ?`,
					k.projeto, k.ref, k.ciclo).Scan(&minRev, &maxRev)
				_ = tx.QueryRowContext(ctx, `
					SELECT MIN(COALESCE(pipeline_criada_em, primeira_observacao_em)),
					       MAX(COALESCE(pipeline_finalizada_em, termino_em, pipeline_criada_em, primeira_observacao_em))
					FROM ci_observacao WHERE us_projeto = ? AND us_ref = ? AND us_ciclo = ?`,
					k.projeto, k.ref, k.ciclo).Scan(&minCI, &maxCI)

				truncado := false
				if de != "" {
					for _, mn := range []sql.NullString{minTel, minRev, minCI} {
						if mn.Valid && mn.String != "" && mn.String < de {
							truncado = true
							break
						}
					}
				}
				if ate != "" && !truncado {
					for _, mx := range []sql.NullString{maxTel, maxRev, maxCI} {
						if mx.Valid && mx.String != "" && mx.String > ate {
							truncado = true
							break
						}
					}
				}
				if truncado {
					ciclosTruncados[k] = true
					delete(ciclosConcluidos, k)
					continue
				}
			}

			if ciclosConcluidos[k] {
				continue
			}
			// Quando o recorte foi filtrado por modelo/família, out.Revisoes contém apenas rodadas daquele
			// modelo/família (para exibição), mas a conclusão do ciclo selecionado considera qualquer
			// revisão aprovada daquele ciclo dentro dos mesmos limites de onda e período (Desenho A).
			if ciclosFiltrados != nil {
				wAprov := []string{"projeto = ?", "ref = ?", "ciclo = ?", "resultado = 'aprovada'"}
				aAprov := []any{k.projeto, k.ref, k.ciclo}
				if f.OndaID != 0 {
					wAprov, aAprov = append(wAprov, "onda_id = ?"), append(aAprov, f.OndaID)
				}
				if de != "" {
					wAprov, aAprov = append(wAprov, "registrada_em >= ?"), append(aAprov, de)
				}
				if ate != "" {
					wAprov, aAprov = append(wAprov, "registrada_em <= ?"), append(aAprov, ate)
				}
				var temAprov bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM revisao_rodada WHERE `+strings.Join(wAprov, " AND ")+`)`, aAprov...).Scan(&temAprov); err == nil && temAprov {
					ciclosConcluidos[k] = true
					continue
				}
			}
			// Sem revisão aprovada no recorte, status done/ciclo anterior só comprova conclusão quando
			// existe marco final fechado dentro do recorte (nunca apenas fila/despacho).
			if !temMarcoFinalNoRecorte[k] {
				continue
			}
			var stUS string
			var cicloAtualUS int
			if err := tx.QueryRowContext(ctx, `SELECT status, ciclo FROM us WHERE projeto = ? AND ref = ?`, k.projeto, k.ref).Scan(&stUS, &cicloAtualUS); err == nil {
				if (stUS == "done" && k.ciclo == cicloAtualUS) || k.ciclo < cicloAtualUS {
					ciclosConcluidos[k] = true
				}
			}
		}

		// 5. Retomadas, achados por classe e decisões de desenho (US #145, schema 25+).
		if s.ultima >= 25 {
			montarExtra := func(alias, colTempo string) (string, []any) {
				var w []string
				var a []any
				if f.Projeto != "" {
					w, a = append(w, alias+".projeto = ?"), append(a, f.Projeto)
				}
				if de != "" {
					w, a = append(w, alias+"."+colTempo+" >= ?"), append(a, de)
				}
				if ate != "" {
					w, a = append(w, alias+"."+colTempo+" <= ?"), append(a, ate)
				}
				if f.OndaID != 0 {
					w, a = append(w, alias+".onda_id = ?"), append(a, f.OndaID)
				}
				if alvoUS != nil {
					w, a = append(w, alias+".projeto = ? AND "+alias+".ref = ?"), append(a, alvoUS.Projeto, alvoUS.Ref)
				}
				cond := ""
				if len(w) > 0 {
					cond = " AND " + strings.Join(w, " AND ")
				}
				return cond, a
			}

			cRet, aRet := montarExtra("rt", "criada_em")
			qRet := `SELECT rt.id, rt.projeto, rt.ref, rt.onda_id, rt.ciclo, rt.rodada, rt.papel, rt.tentativa,
				rt.chave, rt.modo, rt.motivo, rt.reserva_id, rt.geracao, rt.pane_id, rt.sessao_id, rt.pr_url, rt.sha,
				rt.versao_entrega, rt.coordenador, rt.max_tentativas, rt.status, rt.impedimento, rt.fim_testes_em,
				rt.criada_em, rt.atualizada_em, rt.concluida_em
				FROM retomada_tentativa rt JOIN us u ON u.projeto = rt.projeto AND u.ref = rt.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono + cRet + ` ORDER BY rt.id`
			rrows, err := tx.QueryContext(ctx, qRet, append(append([]any{}, argsDono...), aRet...)...)
			if err != nil {
				return err
			}
			for rrows.Next() {
				item, err := scanRetomada(rrows.Scan)
				if err != nil {
					rrows.Close()
					return err
				}
				if ciclosFiltrados != nil && !ciclosFiltrados[chaveCicloMetrica{item.Projeto, item.Ref, item.Ciclo}] {
					continue
				}
				retomadas = append(retomadas, item)
				if ciclosFiltrados == nil {
					classesCiclo.fato(item.OndaID, item.Projeto, item.Ref, item.Ciclo)
				}
			}
			rrows.Close()
			if err := rrows.Err(); err != nil {
				return err
			}

			cAch, aAch := montarExtra("a", "registrado_em")
			qAch := `SELECT a.id, a.projeto, a.ref, a.onda_id, a.ciclo, a.rodada,
				a.pr_url, a.classe_causa, a.severidade, a.variante,
				a.sha, a.modelo, a.esforco, a.familia, a.regressao, a.falso_aceite, a.evidencia, a.registrado_em
				FROM revisao_achado a JOIN us u ON u.projeto = a.projeto AND u.ref = a.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono + cAch + ` ORDER BY a.id`
			arows, err := tx.QueryContext(ctx, qAch, append(append([]any{}, argsDono...), aAch...)...)
			if err != nil {
				return err
			}
			for arows.Next() {
				item, err := scanAchado(arows.Scan)
				if err != nil {
					arows.Close()
					return err
				}
				if ciclosFiltrados != nil && !ciclosFiltrados[chaveCicloMetrica{item.Projeto, item.Ref, item.Ciclo}] {
					continue
				}
				achados = append(achados, item)
			}
			arows.Close()
			if err := arows.Err(); err != nil {
				return err
			}

			cDec, aDec := montarExtra("d", "criada_em")
			qDec := `SELECT ` + colsDecisaoClasseAlias("d") + `
				FROM revisao_classe_decisao d JOIN us u ON u.projeto = d.projeto AND u.ref = d.ref JOIN onda o ON o.id = u.onda_id WHERE 1=1` + filtroDono + cDec + ` ORDER BY d.id`
			drows, err := tx.QueryContext(ctx, qDec, append(append([]any{}, argsDono...), aDec...)...)
			if err != nil {
				return err
			}
			for drows.Next() {
				item, err := scanDecisaoClasse(drows.Scan)
				if err != nil {
					drows.Close()
					return err
				}
				if ciclosFiltrados != nil && !ciclosFiltrados[chaveCicloMetrica{item.Projeto, item.Ref, item.Ciclo}] {
					continue
				}
				decisoesClasse = append(decisoesClasse, item)
				if ciclosFiltrados == nil {
					classesCiclo.fato(item.OndaID, item.Projeto, item.Ref, item.Ciclo)
				}
			}
			drows.Close()
			if err := drows.Err(); err != nil {
				return err
			}
		}
		return classesCiclo.incluirFatos(ctx, tx)
	})
	if err != nil {
		return RelatorioMetricas{}, err
	}

	ciPorCiclo := map[chaveCicloMetrica][]intervalo{}
	for _, o := range ciObs {
		k := chaveCicloMetrica{o.projeto, o.ref, o.ciclo}
		ciPorCiclo[k] = append(ciPorCiclo[k], intervalo{inicio: o.inicio, fim: o.fim})
	}

	out.PorModelo = agregarPorModelo(out.Revisoes)
	out.PorProjeto = agregarPorProjeto(out.Revisoes)
	out.PorClasse = agregarPorClasse(achados, decisoesClasse)
	out.USRodadas = agregarUSRodadas(out.Revisoes, func(projeto string, ref, ciclo int) []RevisaoRodada {
		return historicoCiclo[chaveCiclo{projeto, ref, ciclo}]
	})
	out.Ciclos = calcularMetricasCiclos(telEventos, ciPorCiclo, out.Revisoes, retomadas, decisoesClasse, ciclosConcluidos, ciclosTruncados)
	if detalhar {
		grupos := map[chaveCicloMetrica][]EventoTelemetria{}
		for _, e := range telEventos {
			k := chaveCicloMetrica{e.Projeto, e.Ref, e.Ciclo}
			grupos[k] = append(grupos[k], e)
		}
		for i := range out.Ciclos {
			c := &out.Ciclos[i]
			c.TemposPorOnda = temposMarcos(grupos[chaveCicloMetrica{c.Projeto, c.Ref, c.Ciclo}], extras)
		}
	}
	if s.incluiClassificacao(ctx) {
		out.Classificacoes = classesCiclo.listar(out.Ciclos)
	}
	out.Resumo = resumirMetricas(out.Revisoes, out.Ciclos, out.PorClasse, retomadas, achados, obsCISemCicloOrigem)
	return out, nil
}

type chaveCicloMetrica struct {
	projeto string
	ref     int
	ciclo   int
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func agregarPorModelo(revs []RevisaoRodada) []MetricaModelo {
	type chave struct{ modelo, familia, esforco string }
	m := map[chave]*MetricaModelo{}
	var ordem []chave
	for _, r := range revs {
		k := chave{strVal(r.Modelo), strVal(r.Familia), strVal(r.Esforco)}
		agg, ok := m[k]
		if !ok {
			agg = &MetricaModelo{
				Modelo:        r.Modelo,
				Familia:       r.Familia,
				Esforco:       r.Esforco,
				CausasRetorno: map[string]int{},
			}
			m[k] = agg
			ordem = append(ordem, k)
		}
		agg.Rodadas++
		switch r.Resultado {
		case "aprovada":
			agg.Aprovadas++
		case "devolvida":
			agg.Devolvidas++
		case "bloqueada":
			agg.Bloqueadas++
		case "falhou":
			agg.Falhas++
		}
		if r.Achados != nil {
			agg.ComAchadosInformados++
			agg.Achados.Bloqueante += r.Achados.Bloqueante
			agg.Achados.Serio += r.Achados.Serio
			agg.Achados.Menor += r.Achados.Menor
			if r.Resultado == "aprovada" && r.Achados.Total() == 0 {
				agg.AprovadasZeroAchados++
			}
		} else {
			agg.SemAchadosInformados++
		}
		if r.CausaRetorno != nil {
			agg.CausasRetorno[*r.CausaRetorno]++
		}
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].familia != ordem[j].familia {
			return ordem[i].familia < ordem[j].familia
		}
		if ordem[i].modelo != ordem[j].modelo {
			return ordem[i].modelo < ordem[j].modelo
		}
		return ordem[i].esforco < ordem[j].esforco
	})
	out := make([]MetricaModelo, 0, len(ordem))
	for _, k := range ordem {
		out = append(out, *m[k])
	}
	return out
}

func agregarPorProjeto(revs []RevisaoRodada) []MetricaProjeto {
	m := map[string]*MetricaProjeto{}
	usPorProj := map[string]map[string]bool{}
	aprovPorProj := map[string]map[string]bool{}
	var ordem []string
	for _, r := range revs {
		agg, ok := m[r.Projeto]
		if !ok {
			agg = &MetricaProjeto{Projeto: r.Projeto, CausasRetorno: map[string]int{}}
			m[r.Projeto] = agg
			usPorProj[r.Projeto] = map[string]bool{}
			aprovPorProj[r.Projeto] = map[string]bool{}
			ordem = append(ordem, r.Projeto)
		}
		agg.Rodadas++
		usPorProj[r.Projeto][r.US] = true
		if r.Resultado == "aprovada" {
			aprovPorProj[r.Projeto][r.US] = true
		}
		if r.Achados != nil {
			agg.ComAchadosInformados++
			agg.Achados.Bloqueante += r.Achados.Bloqueante
			agg.Achados.Serio += r.Achados.Serio
			agg.Achados.Menor += r.Achados.Menor
		} else {
			agg.SemAchadosInformados++
		}
		if r.CausaRetorno != nil {
			agg.CausasRetorno[*r.CausaRetorno]++
		}
	}
	sort.Strings(ordem)
	out := make([]MetricaProjeto, 0, len(ordem))
	for _, p := range ordem {
		agg := m[p]
		agg.USDistintas = len(usPorProj[p])
		agg.USAprovadas = len(aprovPorProj[p])
		out = append(out, *agg)
	}
	return out
}

func agregarUSRodadas(revs []RevisaoRodada, completo func(projeto string, ref, ciclo int) []RevisaoRodada) []MetricaUSRodadas {
	type chave struct {
		projeto string
		ref     int
		ciclo   int
	}
	grupos := map[chave][]RevisaoRodada{}
	var ordem []chave
	for _, r := range revs {
		k := chave{r.Projeto, r.Ref, r.Ciclo}
		if _, ok := grupos[k]; !ok {
			ordem = append(ordem, k)
		}
		grupos[k] = append(grupos[k], r)
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].projeto != ordem[j].projeto {
			return ordem[i].projeto < ordem[j].projeto
		}
		if ordem[i].ref != ordem[j].ref {
			return ordem[i].ref < ordem[j].ref
		}
		return ordem[i].ciclo < ordem[j].ciclo
	})
	out := make([]MetricaUSRodadas, 0, len(ordem))
	for _, k := range ordem {
		rs := grupos[k]
		sort.Slice(rs, func(i, j int) bool { return rs[i].Rodada < rs[j].Rodada })
		m := MetricaUSRodadas{
			US:            refs.US{Projeto: k.projeto, Ref: k.ref}.Chave(),
			Projeto:       k.projeto,
			Ref:           k.ref,
			Ciclo:         k.ciclo,
			Rodadas:       len(rs),
			Modelos:       []string{},
			CausasRetorno: map[string]int{},
		}
		vistos := map[string]bool{}
		for _, r := range rs {
			if r.Modelo != nil && !vistos[*r.Modelo] {
				vistos[*r.Modelo] = true
				m.Modelos = append(m.Modelos, *r.Modelo)
			}
			if r.CausaRetorno != nil {
				m.CausasRetorno[*r.CausaRetorno]++
			}
		}
		// Aprovação e contagem de rodadas até a aprovação são calculadas sobre o histórico
		// completo do ciclo da US, para não encurtar quando há filtro por modelo ou família.
		hist := rs
		if completo != nil {
			if h := completo(k.projeto, k.ref, k.ciclo); len(h) > 0 {
				hist = append([]RevisaoRodada(nil), h...)
				sort.Slice(hist, func(i, j int) bool { return hist[i].Rodada < hist[j].Rodada })
			}
		}
		for i, r := range hist {
			if r.Resultado == "aprovada" {
				m.Aprovada = true
				n := i + 1
				m.RodadasAteAprovacao = &n
				break
			}
		}
		out = append(out, m)
	}
	return out
}

type intervalo struct {
	inicio time.Time
	fim    time.Time
}

// uniaoIntervalos calcula a duração total (em segundos) da união de intervalos fechados.
// Intervalos sobrepostos ou adjacentes são fundidos sem dupla contagem.
func uniaoIntervalos(ivs []intervalo) *int64 {
	var validos []intervalo
	for _, iv := range ivs {
		if !iv.fim.Before(iv.inicio) {
			validos = append(validos, iv)
		}
	}
	if len(validos) == 0 {
		return nil
	}
	sort.Slice(validos, func(i, j int) bool {
		if !validos[i].inicio.Equal(validos[j].inicio) {
			return validos[i].inicio.Before(validos[j].inicio)
		}
		return validos[i].fim.Before(validos[j].fim)
	})
	cur := validos[0]
	var total int64
	for _, iv := range validos[1:] {
		if !iv.inicio.After(cur.fim) {
			if iv.fim.After(cur.fim) {
				cur.fim = iv.fim
			}
			continue
		}
		total += int64(cur.fim.Sub(cur.inicio) / time.Second)
		cur = iv
	}
	total += int64(cur.fim.Sub(cur.inicio) / time.Second)
	return &total
}

func instanteEvento(e EventoTelemetria) (time.Time, bool) {
	if strings.HasPrefix(e.Chave, "auto:") && e.OrigemEm == nil {
		return time.Time{}, false
	}
	s := e.ObservadoEm
	if e.OrigemEm != nil && *e.OrigemEm != "" {
		s = *e.OrigemEm
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func ehCausaCI(causa *string) bool {
	if causa == nil {
		return false
	}
	c := strings.ToLower(strings.TrimSpace(*causa))
	return c == "ci" || strings.HasPrefix(c, "ci:") || strings.HasPrefix(c, "ci_")
}

func agregarPorClasse(achados []AchadoRevisao, decisoes []RevisaoClasseDecisao) []MetricaClasse {
	type chave struct {
		pr     string
		classe string
	}
	type acum struct {
		m       MetricaClasse
		rodadas map[string]bool
		ivsDec  []intervalo
	}
	mapa := map[chave]*acum{}
	var ordem []chave
	obter := func(pr, cl string) *acum {
		k := chave{pr, cl}
		a, ok := mapa[k]
		if !ok {
			a = &acum{
				m:       MetricaClasse{ClasseCausa: cl, PRURL: pr},
				rodadas: map[string]bool{},
			}
			mapa[k] = a
			ordem = append(ordem, k)
		}
		return a
	}
	// Conta rodadas por (US, ciclo, PR, classe) para identificar 2ª ocorrência (escalada) e 3ª (decisão).
	type chaveUSClasse struct {
		projeto string
		ref     int
		ciclo   int
		pr      string
		classe  string
	}
	rodadasPorUSClasse := map[chaveUSClasse]map[int]bool{}
	for _, ach := range achados {
		a := obter(ach.PRURL, ach.ClasseCausa)
		a.m.Ocorrencias++
		if ach.Regressao {
			a.m.Regressoes++
		}
		if ach.FalsoAceite {
			a.m.FalsosAceites++
		}
		a.rodadas[fmt.Sprintf("%s/%d/%d/%d", ach.Projeto, ach.Ref, ach.Ciclo, ach.Rodada)] = true
		ku := chaveUSClasse{ach.Projeto, ach.Ref, ach.Ciclo, ach.PRURL, ach.ClasseCausa}
		if rodadasPorUSClasse[ku] == nil {
			rodadasPorUSClasse[ku] = map[int]bool{}
		}
		rodadasPorUSClasse[ku][ach.Rodada] = true
	}
	for ku, rset := range rodadasPorUSClasse {
		a := obter(ku.pr, ku.classe)
		if len(rset) >= 2 {
			a.m.EscaladasClasse++
		}
	}
	episodiosPorClasse := map[chave]int{}
	for _, d := range decisoes {
		a := obter(d.PRURL, d.ClasseCausa)
		episodiosPorClasse[chave{d.PRURL, d.ClasseCausa}]++
		// US #158: não contabilizar redesenho técnico nem encerramento administrativo como decisão humana.
		if d.Natureza == NaturezaRecorrenciaTecnica || d.Estagio == EstagioEncerradoAdmin {
			continue
		}
		if d.Status == StatusDecisaoClasseResolvida {
			a.m.DecisoesDesenho++
		}
		if d.DecisaoEm != nil {
			if tIni, err1 := time.Parse(time.RFC3339, d.PrimeiraEm); err1 == nil {
				if tFim, err2 := time.Parse(time.RFC3339, *d.DecisaoEm); err2 == nil && !tFim.Before(tIni) {
					a.ivsDec = append(a.ivsDec, intervalo{inicio: tIni.UTC(), fim: tFim.UTC()})
				}
			}
		}
	}
	for k, nEp := range episodiosPorClasse {
		if a := mapa[k]; a != nil && nEp > a.m.EscaladasClasse {
			a.m.EscaladasClasse = nEp
		}
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].classe != ordem[j].classe {
			return ordem[i].classe < ordem[j].classe
		}
		return ordem[i].pr < ordem[j].pr
	})
	out := make([]MetricaClasse, 0, len(ordem))
	for _, k := range ordem {
		a := mapa[k]
		a.m.Rodadas = len(a.rodadas)
		a.m.TempoAteDecisaoS = uniaoIntervalos(a.ivsDec)
		out = append(out, a.m)
	}
	return out
}

func calcularMetricasCiclos(evs []EventoTelemetria, ciPorCiclo map[chaveCicloMetrica][]intervalo, revs []RevisaoRodada, retomadas []RetomadaTentativa, decisoes []RevisaoClasseDecisao, concluidos, truncados map[chaveCicloMetrica]bool) []MetricaCiclo {
	grupos := map[chaveCicloMetrica][]EventoTelemetria{}
	retPorCiclo := map[chaveCicloMetrica][]RetomadaTentativa{}
	decPorCiclo := map[chaveCicloMetrica][]RevisaoClasseDecisao{}
	vistos := map[chaveCicloMetrica]bool{}
	var ordem []chaveCicloMetrica
	add := func(k chaveCicloMetrica) {
		if !vistos[k] {
			vistos[k] = true
			ordem = append(ordem, k)
		}
	}
	for _, e := range evs {
		k := chaveCicloMetrica{e.Projeto, e.Ref, e.Ciclo}
		add(k)
		grupos[k] = append(grupos[k], e)
	}
	for k := range ciPorCiclo {
		add(k)
	}
	for _, r := range revs {
		add(chaveCicloMetrica{r.Projeto, r.Ref, r.Ciclo})
	}
	for _, rt := range retomadas {
		k := chaveCicloMetrica{rt.Projeto, rt.Ref, rt.Ciclo}
		add(k)
		retPorCiclo[k] = append(retPorCiclo[k], rt)
	}
	for _, d := range decisoes {
		k := chaveCicloMetrica{d.Projeto, d.Ref, d.Ciclo}
		add(k)
		decPorCiclo[k] = append(decPorCiclo[k], d)
	}
	sort.Slice(ordem, func(i, j int) bool {
		if ordem[i].projeto != ordem[j].projeto {
			return ordem[i].projeto < ordem[j].projeto
		}
		if ordem[i].ref != ordem[j].ref {
			return ordem[i].ref < ordem[j].ref
		}
		return ordem[i].ciclo < ordem[j].ciclo
	})
	out := make([]MetricaCiclo, 0, len(ordem))
	for _, k := range ordem {
		out = append(out, calcularMetricaUmCiclo(k.projeto, k.ref, k.ciclo, grupos[k], ciPorCiclo[k], retPorCiclo[k], decPorCiclo[k], concluidos[k] && !truncados[k]))
	}
	return out
}

func calcularMetricaUmCiclo(projeto string, ref, ciclo int, evs []EventoTelemetria, ciObs []intervalo, retomadas []RetomadaTentativa, decisoes []RevisaoClasseDecisao, concluido bool) MetricaCiclo {
	type evTempo struct {
		e EventoTelemetria
		t time.Time
	}
	var lista []evTempo
	for _, e := range esperasSemDuplicatas(evs) {
		if t, ok := instanteEvento(e); ok {
			lista = append(lista, evTempo{e: e, t: t})
		}
	}
	sort.Slice(lista, func(i, j int) bool {
		if !lista[i].t.Equal(lista[j].t) {
			return lista[i].t.Before(lista[j].t)
		}
		if a, b := ordemMarco(lista[i].e.Tipo), ordemMarco(lista[j].e.Tipo); a != b {
			return a < b
		}
		return lista[i].e.ID < lista[j].e.ID
	})

	mc := MetricaCiclo{
		US:      refs.US{Projeto: projeto, Ref: ref}.Chave(),
		Projeto: projeto,
		Ref:     ref,
		Ciclo:   ciclo,
		Eventos: len(evs),
	}

	var ivFila, ivExec, ivFimTestes, ivCI, ivRev, ivBloq, ivResp, ivPosResp, ivDecisao, ivCrit []intervalo
	for _, iv := range ciObs {
		if !iv.fim.Before(iv.inicio) {
			ivCI = append(ivCI, iv)
			ivCrit = append(ivCrit, iv)
		}
	}
	for _, rt := range retomadas {
		// S4: conta apenas envios comprovados (enviada/concluida); autorizada sem envio e incerta
		// não contaminam a contagem de retomadas executadas.
		if rt.Status == StatusRetomadaEnviada || rt.Status == StatusRetomadaConcluida {
			if rt.Modo == ModoRetomadaManual {
				mc.RetomadasManuais++
			} else {
				mc.RetomadasAutomaticas++
			}
		}
	}
	for _, d := range decisoes {
		if d.DecisaoEm != nil {
			if tIni, err1 := time.Parse(time.RFC3339, d.PrimeiraEm); err1 == nil {
				if tFim, err2 := time.Parse(time.RFC3339, *d.DecisaoEm); err2 == nil && !tFim.Before(tIni) {
					ivDecisao = append(ivDecisao, intervalo{inicio: tIni.UTC(), fim: tFim.UTC()})
				}
			}
		}
	}

	var fila []evTempo
	for _, x := range lista {
		if x.e.Tipo == "elegivel" {
			fila = append(fila, x)
		}
		if x.e.Tipo != "despacho" {
			continue
		}
		for i, a := range fila {
			if compativelMarco(a.e, x.e) {
				iv := intervalo{a.t, x.t}
				ivFila = append(ivFila, iv)
				ivCrit = append(ivCrit, iv)
				fila = append(fila[:i], fila[i+1:]...)
				break
			}
		}
	}

	// Execução: pares (despacho -> relatorio_disponivel), casando por rodada quando presente.
	type aberto struct {
		evento EventoTelemetria
		rodada int
		ref    string
		causa  *string
		sha    *string
		t      time.Time
		respT  *time.Time
	}
	var despachosAbertos []aberto
	var fimTestesAbertos []aberto
	var revAbertas []aberto
	var bloqAbertos []aberto

	rodadaDe := func(e EventoTelemetria) int {
		if e.Rodada != nil {
			return *e.Rodada
		}
		return 0
	}
	refDe := func(e EventoTelemetria) string {
		if e.Referencia != nil {
			return *e.Referencia
		}
		return ""
	}

	for _, x := range lista {
		switch x.e.Tipo {
		case "despacho":
			// Só abre intervalo de execução quando não é explicitamente papel de revisão.
			if x.e.Papel == nil || *x.e.Papel != "revisao" {
				despachosAbertos = append(despachosAbertos, aberto{evento: x.e, rodada: rodadaDe(x.e), t: x.t})
			}
		case "fim_testes":
			fimTestesAbertos = append(fimTestesAbertos, aberto{evento: x.e, rodada: rodadaDe(x.e), sha: x.e.SHA, t: x.t})
		case "relatorio_disponivel":
			if x.e.Papel != nil && *x.e.Papel == "revisao" {
				continue
			}
			r := rodadaDe(x.e)
			idxFT := -1
			for i, a := range fimTestesAbertos {
				// Um cliente legado pode publicar a entrega sem referência.
				// Só fechamos se houver um único candidato compatível.
				fim := x.e
				if fim.Referencia == nil {
					fim.Referencia = a.evento.Referencia
				}
				if compativelMarco(a.evento, fim) && !x.t.Before(a.t) {
					// O5: exige compatibilidade de SHA quando ambos os marcos informam SHA.
					if a.sha != nil && x.e.SHA != nil && !shasIguais(*a.sha, *x.e.SHA) {
						continue
					}
					if idxFT >= 0 {
						idxFT = -1
						break
					}
					idxFT = i
				}
			}
			if idxFT >= 0 {
				ivFT := intervalo{inicio: fimTestesAbertos[idxFT].t, fim: x.t}
				ivFimTestes = append(ivFimTestes, ivFT)
				ivCrit = append(ivCrit, ivFT)
				fimTestesAbertos = append(fimTestesAbertos[:idxFT], fimTestesAbertos[idxFT+1:]...)
			}
			idx := -1
			for i, a := range despachosAbertos {
				if compativelMarco(a.evento, x.e) && (r == 0 || a.rodada == 0 || a.rodada == r) && !x.t.Before(a.t) {
					idx = i
					break
				}
			}
			if idx >= 0 {
				iv := intervalo{inicio: despachosAbertos[idx].t, fim: x.t}
				ivExec = append(ivExec, iv)
				ivCrit = append(ivCrit, iv)
				despachosAbertos = append(despachosAbertos[:idx], despachosAbertos[idx+1:]...)
			}
		case "revisao_inicio":
			revAbertas = append(revAbertas, aberto{evento: x.e, rodada: rodadaDe(x.e), t: x.t})
		case "revisao_fim":
			r := rodadaDe(x.e)
			idx := -1
			for i, a := range revAbertas {
				if compativelMarco(a.evento, x.e) && (r == 0 || a.rodada == 0 || a.rodada == r) && !x.t.Before(a.t) {
					idx = i
					break
				}
			}
			if idx >= 0 {
				iv := intervalo{inicio: revAbertas[idx].t, fim: x.t}
				ivRev = append(ivRev, iv)
				ivCrit = append(ivCrit, iv)
				revAbertas = append(revAbertas[:idx], revAbertas[idx+1:]...)
			}
		case "bloqueio":
			bloqAbertos = append(bloqAbertos, aberto{evento: x.e, ref: refDe(x.e), causa: x.e.Causa, t: x.t})
		case "resposta":
			// Resposta registra o tempo até responder, mas NÃO encerra o bloqueio (retomada é separada).
			rf := refDe(x.e)
			for i := range bloqAbertos {
				a := &bloqAbertos[i]
				if a.respT != nil {
					continue
				}
				if compativelMarco(a.evento, x.e) && rf == a.ref {
					if !x.t.Before(a.t) {
						t := x.t
						a.respT = &t
						ivResp = append(ivResp, intervalo{inicio: a.t, fim: x.t})
						break
					}
				}
			}
		case "retomada":
			rf := refDe(x.e)
			idx := -1
			for i, a := range bloqAbertos {
				if compativelMarco(a.evento, x.e) && rf == a.ref {
					if !x.t.Before(a.t) {
						idx = i
						break
					}
				}
			}
			if idx >= 0 {
				a := bloqAbertos[idx]
				iv := intervalo{inicio: a.t, fim: x.t}
				ivBloq = append(ivBloq, iv)
				ivCrit = append(ivCrit, iv)
				if ehCausaCI(a.causa) || ehCausaCI(x.e.Causa) {
					ivCI = append(ivCI, iv)
				}
				if a.respT != nil && !x.t.Before(*a.respT) {
					ivPosResp = append(ivPosResp, intervalo{inicio: *a.respT, fim: x.t})
				}
				bloqAbertos = append(bloqAbertos[:idx], bloqAbertos[idx+1:]...)
			}
		}
	}

	mc.FilaS = uniaoIntervalos(ivFila)
	mc.ExecucaoS = uniaoIntervalos(ivExec)
	mc.FimTestesAteEntregaS = uniaoIntervalos(ivFimTestes)
	mc.EsperaCIS = uniaoIntervalos(ivCI)
	mc.RevisaoS = uniaoIntervalos(ivRev)
	mc.BloqueioS = uniaoIntervalos(ivBloq)
	mc.RespostaS = uniaoIntervalos(ivResp)
	mc.PosRespostaAteRetomada = uniaoIntervalos(ivPosResp)
	mc.TempoAteDecisaoS = uniaoIntervalos(ivDecisao)
	mc.CaminhoCriticoS = uniaoIntervalos(ivCrit)
	mc.DespachosEmAberto = len(despachosAbertos)
	mc.RevisoesEmAberto = len(revAbertas)
	mc.BloqueiosEmAberto = len(bloqAbertos)

	// Um ciclo só é completo (elegível para percentis de ciclo) quando possui marco inicial
	// comprovado (elegivel ou despacho), conclusão comprovada no recorte sem truncamento de bordas,
	// caminho crítico mensurado e TODOS os pares fechados (sem despachos, revisões ou bloqueios em aberto).
	temInicio := false
	for _, x := range lista {
		if x.e.Tipo == "elegivel" || x.e.Tipo == "despacho" {
			temInicio = true
			break
		}
	}
	if temInicio && concluido && mc.CaminhoCriticoS != nil && mc.BloqueiosEmAberto == 0 && mc.DespachosEmAberto == 0 && mc.RevisoesEmAberto == 0 {
		v := *mc.CaminhoCriticoS
		mc.CicloCompleto = true
		mc.CicloTotalS = &v
	}
	return mc
}

// calcularPercentis calcula P50 e P90 pelo método nearest-rank (ceil(p*n)-1) sobre as amostras
// ordenadas. Sem amostras devolve P50S e P90S nulos.
func calcularPercentis(valores []int64) PercentisSegundos {
	n := len(valores)
	if n == 0 {
		return PercentisSegundos{}
	}
	ord := append([]int64(nil), valores...)
	sort.Slice(ord, func(i, j int) bool { return ord[i] < ord[j] })
	rank := func(p float64) int64 {
		idx := int(math.Ceil(p*float64(n))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return ord[idx]
	}
	p50 := rank(0.50)
	p90 := rank(0.90)
	return PercentisSegundos{
		Amostras: n,
		P50S:     &p50,
		P90S:     &p90,
	}
}

func resumirMetricas(revs []RevisaoRodada, ciclos []MetricaCiclo, classes []MetricaClasse, retomadas []RetomadaTentativa, achados []AchadoRevisao, obsCISemCicloOrigem int) ResumoMetricas {
	res := ResumoMetricas{
		TotalCiclos:   len(ciclos),
		CausasRetorno: map[string]int{},
		Lacunas: LacunasMetricas{
			ObservacoesCISemCicloOrigem: obsCISemCicloOrigem,
		},
	}
	usVistas := map[string]bool{}
	var vDespacho, vFimTestes, vCI, vRev, vDecisao, vCiclo []int64
	for _, c := range ciclos {
		usVistas[c.US] = true
		if c.FilaS != nil {
			vDespacho = append(vDespacho, *c.FilaS)
		} else {
			res.Lacunas.CiclosSemDespacho++
		}
		if c.FimTestesAteEntregaS != nil {
			vFimTestes = append(vFimTestes, *c.FimTestesAteEntregaS)
		} else {
			res.Lacunas.CiclosSemFimTestes++
		}
		if c.EsperaCIS != nil {
			vCI = append(vCI, *c.EsperaCIS)
		} else {
			res.Lacunas.CiclosSemEsperaCI++
		}
		if c.RevisaoS != nil {
			vRev = append(vRev, *c.RevisaoS)
		} else {
			res.Lacunas.CiclosSemRevisao++
		}
		if c.TempoAteDecisaoS != nil {
			vDecisao = append(vDecisao, *c.TempoAteDecisaoS)
		}
		if c.CaminhoCriticoS == nil {
			res.Lacunas.CiclosSemCaminhoCritico++
		}
		if c.CicloCompleto && c.CicloTotalS != nil {
			vCiclo = append(vCiclo, *c.CicloTotalS)
		} else {
			res.Lacunas.CiclosIncompletos++
		}
	}
	// Mapeia rodadas que possuem ao menos um achado com classe de causa registrada.
	rodadasComClasse := map[string]bool{}
	for _, a := range achados {
		rodadasComClasse[fmt.Sprintf("%s/%d/%d/%d", a.Projeto, a.Ref, a.Ciclo, a.Rodada)] = true
		if a.Regressao {
			res.Qualidade.Regressoes++
		}
		if a.FalsoAceite {
			res.Qualidade.FalsosAceites++
		}
	}
	for _, cl := range classes {
		if cl.EscaladasClasse > 0 {
			res.Qualidade.ClassesRecorrentes++
		}
		res.Qualidade.DecisoesDesenho += cl.DecisoesDesenho
	}
	for _, rt := range retomadas {
		switch rt.Status {
		case StatusRetomadaEnviada, StatusRetomadaConcluida:
			if rt.Modo == ModoRetomadaManual {
				res.Retomadas.Manuais++
			} else {
				res.Retomadas.Automaticas++
			}
		case StatusRetomadaAutorizada:
			res.Retomadas.AutorizadasSemEnvio++
		case StatusRetomadaEmEnvio, StatusRetomadaIncerta:
			res.Retomadas.Incertas++
		case StatusRetomadaImpedida:
			res.Retomadas.Impedidas++
		case StatusRetomadaEvitadaRelatorio:
			res.Retomadas.EvitadasPorRelatorio++
		}
	}
	for _, r := range revs {
		usVistas[r.US] = true
		if r.Achados == nil {
			res.Lacunas.RevisoesSemAchados++
		}
		if r.CausaRetorno != nil {
			res.CausasRetorno[*r.CausaRetorno]++
		} else if r.Resultado == "devolvida" || r.Resultado == "bloqueada" {
			res.Lacunas.RevisoesSemCausaRetorno++
		}
		if r.Resultado == "devolvida" || r.Resultado == "bloqueada" {
			if !rodadasComClasse[fmt.Sprintf("%s/%d/%d/%d", r.Projeto, r.Ref, r.Ciclo, r.Rodada)] {
				res.Lacunas.RevisoesSemClasseCausa++
			}
		}
	}
	res.TotalUS = len(usVistas)
	res.TempoAteDespacho = calcularPercentis(vDespacho)
	res.FimTestesAteEntrega = calcularPercentis(vFimTestes)
	res.EsperaCI = calcularPercentis(vCI)
	res.Revisao = calcularPercentis(vRev)
	res.TempoAteDecisao = calcularPercentis(vDecisao)
	res.Ciclo = calcularPercentis(vCiclo)
	return res
}

func compararPercentis(atual, base PercentisSegundos) DeltaPercentis {
	d := DeltaPercentis{Atual: atual, Base: base}
	if atual.P50S != nil && base.P50S != nil {
		v := *atual.P50S - *base.P50S
		d.DeltaP50 = &v
	}
	if atual.P90S != nil && base.P90S != nil {
		v := *atual.P90S - *base.P90S
		d.DeltaP90 = &v
	}
	return d
}

// CompararRelatorios compara dois relatórios (atual vs linha de base) pelo mesmo recorte e limite de onda.
// Quando as ondas não são comparáveis (limite diferente, mesma onda ou onda ausente), marca
// RecorteCompativel = false e mantém todos os deltas nulos para nunca publicar economia inválida.
func CompararRelatorios(ondaAtual, ondaBase int64, limiteAtual, limiteBase string, atual, base RelatorioMetricas) ComparacaoMetricas {
	limAtual := strings.TrimSpace(limiteAtual)
	limBase := strings.TrimSpace(limiteBase)
	comp := ComparacaoMetricas{
		OndaAtual:           ondaAtual,
		OndaBase:            ondaBase,
		LimiteOndaAtual:     limAtual,
		LimiteOndaBase:      limBase,
		Atual:               atual.Resumo,
		Base:                base.Resumo,
		TempoAteDespacho:    DeltaPercentis{Atual: atual.Resumo.TempoAteDespacho, Base: base.Resumo.TempoAteDespacho},
		FimTestesAteEntrega: DeltaPercentis{Atual: atual.Resumo.FimTestesAteEntrega, Base: base.Resumo.FimTestesAteEntrega},
		EsperaCI:            DeltaPercentis{Atual: atual.Resumo.EsperaCI, Base: base.Resumo.EsperaCI},
		Revisao:             DeltaPercentis{Atual: atual.Resumo.Revisao, Base: base.Resumo.Revisao},
		TempoAteDecisao:     DeltaPercentis{Atual: atual.Resumo.TempoAteDecisao, Base: base.Resumo.TempoAteDecisao},
		Ciclo:               DeltaPercentis{Atual: atual.Resumo.Ciclo, Base: base.Resumo.Ciclo},
	}
	switch {
	case ondaAtual <= 0 || ondaBase <= 0:
		comp.MotivoIncompatibilidade = "comparação exige --onda e --comparar-onda válidos"
		return comp
	case ondaAtual == ondaBase:
		comp.MotivoIncompatibilidade = fmt.Sprintf("onda atual (#%d) é igual à onda de linha de base (#%d)", ondaAtual, ondaBase)
		return comp
	case limAtual != "" && limBase != "" && limAtual != limBase:
		comp.MotivoIncompatibilidade = fmt.Sprintf("limites de onda distintos: onda #%d (%s) vs linha de base #%d (%s)", ondaAtual, limAtual, ondaBase, limBase)
		return comp
	}
	comp.RecorteCompativel = true
	comp.TempoAteDespacho = compararPercentis(atual.Resumo.TempoAteDespacho, base.Resumo.TempoAteDespacho)
	comp.FimTestesAteEntrega = compararPercentis(atual.Resumo.FimTestesAteEntrega, base.Resumo.FimTestesAteEntrega)
	comp.EsperaCI = compararPercentis(atual.Resumo.EsperaCI, base.Resumo.EsperaCI)
	comp.Revisao = compararPercentis(atual.Resumo.Revisao, base.Resumo.Revisao)
	comp.TempoAteDecisao = compararPercentis(atual.Resumo.TempoAteDecisao, base.Resumo.TempoAteDecisao)
	comp.Ciclo = compararPercentis(atual.Resumo.Ciclo, base.Resumo.Ciclo)
	return comp
}
