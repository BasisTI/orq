package central

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// VarInatividadePatamares é a variável de ambiente que configura os patamares progressivos
// de detecção de onda parada no `orq servidor`.
const VarInatividadePatamares = "ORQ_INATIVIDADE_PATAMARES"

// Estados e motivos do monitoramento de inatividade de uma onda aberta (US #194).
const (
	InatividadeAtiva     = "ativa"
	InatividadeParada    = "parada"
	InatividadePausada   = "pausada"
	InatividadeSuprimida = "suprimida"

	MotivoInatividadeSemAtualizacoes = "sem_atualizacoes"
	MotivoInatividadeOndaPausada     = "onda_pausada"
	MotivoInatividadeEsperaHumana    = "espera_humana"
	MotivoInatividadeOndaPronta      = "onda_pronta"
	MotivoInatividadeMaquinaOffline  = "maquina_offline"

	AvisoCoordNaoAplicavel = "nao_aplicavel"
	AvisoCoordPendente     = "pendente"
	AvisoCoordEnviado      = "enviado"
	AvisoCoordFalhou       = "falhou"
)

// PatamarInatividade representa um patamar configurado (ex.: 1h, 2h).
type PatamarInatividade struct {
	Rotulo  string
	Duracao time.Duration
}

// PatamaresInatividadePadrao são os patamares usados quando ORQ_INATIVIDADE_PATAMARES não é definida.
var PatamaresInatividadePadrao = []PatamarInatividade{
	{Rotulo: "1h", Duracao: time.Hour},
	{Rotulo: "2h", Duracao: 2 * time.Hour},
}

// InatividadeOnda é a projeção de inatividade exposta em Onda no snapshot e na CLI/web.
type InatividadeOnda struct {
	Estado           string  `json:"estado"`
	Motivo           *string `json:"motivo"`
	ParadaDesde      *string `json:"parada_desde"`
	PatamarAtual     *string `json:"patamar_atual"`
	PatamarIndice    int     `json:"patamar_indice"`
	AvisoCoordEstado string  `json:"aviso_coord_estado"`
	AvisoCoordEm     *string `json:"aviso_coord_em"`
	AvisoCoordErro   *string `json:"aviso_coord_erro"`
}

// AvisoInatividade é o aviso pendente de destravamento do coordenador consumido pelo daemon.
type AvisoInatividade struct {
	OndaID           int64             `json:"onda_id"`
	Coordenador      string            `json:"coordenador"`
	Pane             string            `json:"pane"`
	Runtime          string            `json:"runtime,omitempty"`
	CanalRuntime     string            `json:"canal_runtime,omitempty"`
	CoreID           string            `json:"core_id,omitempty"`
	VinculoInstancia *VinculoInstancia `json:"vinculo_instancia,omitempty"`
	CicloAtividadeEm string            `json:"ciclo_atividade_em"`
	PatamarRotulo    string            `json:"patamar_rotulo"`
	PatamarIndice    int               `json:"patamar_indice"`
	Chave            string            `json:"chave"`
}

// PatamaresInatividadeDoAmbiente interpreta ORQ_INATIVIDADE_PATAMARES.
// Sem valor: padrão 1h,2h. Com "off", "0" ou "desligado": desliga alertas (desligado=true).
// Qualquer duração <= 0, fora de ordem estritamente crescente ou malformada retorna erro de uso.
func PatamaresInatividadeDoAmbiente(env func(string) string) ([]PatamarInatividade, bool, error) {
	raw := strings.TrimSpace(env(VarInatividadePatamares))
	if raw == "" {
		out := make([]PatamarInatividade, len(PatamaresInatividadePadrao))
		copy(out, PatamaresInatividadePadrao)
		return out, false, nil
	}
	switch strings.ToLower(raw) {
	case "off", "0", "desligado":
		return nil, true, nil
	}
	partes := strings.Split(raw, ",")
	out := make([]PatamarInatividade, 0, len(partes))
	var anterior time.Duration
	for _, p := range partes {
		item := strings.TrimSpace(p)
		if item == "" {
			return nil, false, uso(VarInatividadePatamares+" contém item vazio", "use durações crescentes separadas por vírgula (ex.: 1h,2h) ou off")
		}
		d, err := time.ParseDuration(item)
		if err != nil || d <= 0 {
			return nil, false, uso(fmt.Sprintf("%s: duração inválida %q", VarInatividadePatamares, item), "use durações positivas em Go (ex.: 30m,1h,2h) ou off")
		}
		if d <= anterior {
			return nil, false, uso(fmt.Sprintf("%s: os patamares precisam ser estritamente crescentes e sem duplicatas (%q)", VarInatividadePatamares, raw), "ordene os patamares sem repetir valores (ex.: 1h,2h)")
		}
		anterior = d
		out = append(out, PatamarInatividade{Rotulo: item, Duracao: d})
	}
	return out, false, nil
}

func (s *Store) patamaresInatividade() []PatamarInatividade {
	if s.InatividadeDesligada {
		return nil
	}
	if len(s.InatividadePatamares) > 0 {
		return s.InatividadePatamares
	}
	return PatamaresInatividadePadrao
}

type registroInatividade struct {
	cicloAtividadeEm string
	patamarIndice    int
	patamarRotulo    string
	alertaEm         string
	resolvidaEm      *string
	avisoCoordEstado string
	avisoCoordEm     *string
	avisoCoordErro   *string
	avisoCoordChave  string
}

type contextoInatividadeOnda struct {
	sinalPassivoAtivo bool
	esperaHumanaUS    map[string]bool // chave projeto/ref -> tem bloqueio humano direto (pendência/decisão/espera técnica)
	atividadePassiva  *string
	registro          *registroInatividade
}

// AvaliarInatividade avalia ondas abertas (uma onda específica quando ondaID > 0, ou todas as
// ondas abertas elegíveis no escopo do contexto quando ondaID == 0), atualizando
// atividade_passiva_ate, gravando/avançando alertas em onda_inatividade e enfileirando o aviso ao
// coordenador no primeiro alerta do ciclo.
func (s *Store) AvaliarInatividade(ctx context.Context, ondaID int64) error {
	if s.ultima < 39 {
		return nil
	}
	if ondaID < 0 {
		return uso("id de onda inválido", "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		clause := `WHERE encerrada_em IS NULL`
		var args []any
		ctxEval := ctx
		if ondaID > 0 {
			if err := operarOnda(ctx, tx, ondaID); err != nil {
				return err
			}
			clause = `WHERE id = ? AND encerrada_em IS NULL`
			args = append(args, ondaID)
		} else if _, temUsuario := UsuarioDoContexto(ctx); temUsuario {
			// Chamada autenticada em lote (daemon/RPC): restringe estritamente às ondas próprias
			// da máquina (nunca grava alerta nem fila em ondas de outro dono, mesmo para Gerente).
			ctxEval = soProprias(ctx)
		}
		ondas, err := s.carregarOndas(ctxEval, tx, clause, args...)
		if err != nil {
			return err
		}
		if len(ondas) == 0 {
			return nil
		}
		agora := s.Now().UTC()
		agoraStr := agora.Format(time.RFC3339)
		patamares := s.patamaresInatividade()
		ctxOndas, err := s.carregarContextosInatividade(ctxEval, tx, ondas, agora)
		if err != nil {
			return err
		}
		for _, o := range ondas {
			co := ctxOndas[o.ID]
			if o.PausadaEm != nil {
				if err := s.resolverInatividadeAbertaTx(ctxEval, tx, o.ID, o.Coordenador, MotivoInatividadeOndaPausada, ""); err != nil {
					return err
				}
				continue
			}
			if co.sinalPassivoAtivo {
				if _, err := tx.ExecContext(ctxEval, `UPDATE onda SET atividade_passiva_ate = ? WHERE id = ?`, agoraStr, o.ID); err != nil {
					return err
				}
				if err := s.resolverInatividadeAbertaTx(ctxEval, tx, o.ID, o.Coordenador, "sinal_passivo", ""); err != nil {
					return err
				}
				continue
			}
			sup, _ := suprimirInatividade(o, co)
			if sup {
				// Supressão temporária (maquina_offline, espera_humana, onda_pronta) preserva o
				// patamar atingido e o recibo de aviso_coord_estado do ciclo para não duplicar
				// prompt nem alerta ao encerrar a supressão sem nova atividade real (D4/D6).
				continue
			}
			if len(patamares) == 0 {
				continue
			}
			refStr := referenciaInatividade(o, co.atividadePassiva)
			refTime, err := time.Parse(time.RFC3339, refStr)
			if err != nil {
				continue
			}
			decorrido := agora.Sub(refTime)
			indice, rotulo := patamarAtingido(decorrido, patamares)
			if indice == 0 {
				continue
			}
			mesmoCiclo := co.registro != nil && co.registro.resolvidaEm == nil && co.registro.cicloAtividadeEm == refStr
			if mesmoCiclo && indice <= co.registro.patamarIndice {
				continue
			}
			if !mesmoCiclo {
				// Primeiro alerta deste ciclo de inatividade: agenda aviso único ao coordenador
				// somente quando o primeiro patamar observado é 1 (D6).
				avisoEstado := AvisoCoordNaoAplicavel
				chaveAviso := ""
				if indice == 1 {
					avisoEstado = AvisoCoordPendente
					chaveAviso = fmt.Sprintf("inatividade:%d:%s:p1", o.ID, refStr)
				}
				if _, err := tx.ExecContext(ctxEval, `INSERT INTO onda_inatividade
					(onda_id, ciclo_atividade_em, patamar_indice, patamar_rotulo, alerta_em, resolvida_em,
					 aviso_coord_estado, aviso_coord_em, aviso_coord_erro, aviso_coord_chave, atualizada_em)
					VALUES (?, ?, ?, ?, ?, NULL, ?, NULL, NULL, ?, ?)
					ON CONFLICT (onda_id) DO UPDATE SET
						ciclo_atividade_em = EXCLUDED.ciclo_atividade_em,
						patamar_indice = EXCLUDED.patamar_indice,
						patamar_rotulo = EXCLUDED.patamar_rotulo,
						alerta_em = EXCLUDED.alerta_em,
						resolvida_em = NULL,
						aviso_coord_estado = EXCLUDED.aviso_coord_estado,
						aviso_coord_em = NULL,
						aviso_coord_erro = NULL,
						aviso_coord_chave = EXCLUDED.aviso_coord_chave,
						atualizada_em = EXCLUDED.atualizada_em`,
					o.ID, refStr, indice, rotulo, agoraStr, avisoEstado, chaveAviso, agoraStr); err != nil {
					return err
				}
			} else {
				// Avança para patamar superior no mesmo ciclo preservando aviso_coord_estado
				// (inclusive eventuais retentativas de um p1 já pendente).
				if _, err := tx.ExecContext(ctxEval, `UPDATE onda_inatividade
					SET patamar_indice = ?, patamar_rotulo = ?, alerta_em = ?, atualizada_em = ?
					WHERE onda_id = ?`,
					indice, rotulo, agoraStr, agoraStr, o.ID); err != nil {
					return err
				}
			}
			if err := s.registrar(ctxEval, tx, evento{
				coordenador: o.Coordenador,
				ondaID:      o.ID,
				tipo:        "inatividade.alerta",
				detalhe: map[string]any{
					"patamar":        rotulo,
					"patamar_indice": indice,
					"parada_desde":   refStr,
					"motivo":         MotivoInatividadeSemAtualizacoes,
				},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// AvisosInatividadePendentes devolve os avisos de destravamento pendentes das ondas abertas
// próprias da máquina atual. Com ORQ_INATIVIDADE_PATAMARES=off, devolve vazio.
func (s *Store) AvisosInatividadePendentes(ctx context.Context) ([]AvisoInatividade, error) {
	out := []AvisoInatividade{}
	if s.ultima < 39 || len(s.patamaresInatividade()) == 0 {
		return out, nil
	}
	err := s.ler(ctx, func(tx *tx) error {
		ctxP := soProprias(ctx)
		filtro, extra := condicaoDono(ctxP, "o.dono_id")
		daqui, a, err := condicaoMaquina(ctxP, tx, "o.maquina_id")
		if err != nil {
			return err
		}
		filtro, extra = filtro+daqui, append(extra, a...)
		rows, err := tx.QueryContext(ctx, `SELECT o.id, o.coordenador, o.runtime, o.canal_runtime, o.core_id, o.vinculo_instancia_id,
			oi.ciclo_atividade_em, oi.patamar_rotulo, oi.patamar_indice, oi.aviso_coord_chave
			FROM onda_inatividade oi
			JOIN onda o ON o.id = oi.onda_id
			WHERE o.encerrada_em IS NULL
			  AND o.pausada_em IS NULL
			  AND oi.resolvida_em IS NULL
			  AND oi.aviso_coord_estado = ?`+filtro+`
			ORDER BY o.id`, append([]any{AvisoCoordPendente}, extra...)...)
		if err != nil {
			return err
		}
		type linha struct {
			av        AvisoInatividade
			vinculoID *int64
		}
		var linhas []linha
		for rows.Next() {
			var l linha
			if err := rows.Scan(&l.av.OndaID, &l.av.Coordenador, &l.av.Runtime, &l.av.CanalRuntime, &l.av.CoreID, &l.vinculoID,
				&l.av.CicloAtividadeEm, &l.av.PatamarRotulo, &l.av.PatamarIndice, &l.av.Chave); err != nil {
				rows.Close()
				return err
			}
			linhas = append(linhas, l)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(linhas) == 0 {
			return nil
		}
		// Filtra cada pendente pela elegibilidade atual da onda usando a mesma derivação de
		// estado (derivarInatividadeOnda), ocultando avisos enquanto a onda estiver suprimida
		// (maquina_offline, espera_humana, onda_pronta, onda_pausada) ou ativa, sem apagar nem
		// resolver o registro de onda_inatividade (preserva patamar e recibo do ciclo).
		ondaIDs := make([]int64, len(linhas))
		for i, l := range linhas {
			ondaIDs[i] = l.av.OndaID
		}
		ph, idArgs := placeholdersInInt64(ondaIDs)
		ondas, err := s.carregarOndas(ctxP, tx, `WHERE id IN (`+ph+`)`, idArgs...)
		if err != nil {
			return err
		}
		elegivel := make(map[int64]bool, len(ondas))
		for _, o := range ondas {
			if o.Inatividade != nil && o.Inatividade.Estado == InatividadeParada {
				elegivel[o.ID] = true
			}
		}
		for _, l := range linhas {
			if !elegivel[l.av.OndaID] {
				continue
			}
			pane, err := paneDeAviso(ctxP, tx, l.av.OndaID)
			if err != nil {
				return err
			}
			if pane != nil {
				l.av.Pane = *pane
			}
			if l.vinculoID != nil && *l.vinculoID > 0 {
				v, errV := carregarVinculoInstancia(ctxP, tx, *l.vinculoID)
				if errV != nil {
					return errV
				}
				l.av.VinculoInstancia = v
				if v != nil && v.PaneID != "" {
					l.av.Pane = v.PaneID
				}
			}
			out = append(out, l.av)
		}
		return nil
	})
	return out, err
}

// ConfirmarAvisoInatividade marca o aviso de destravamento do coordenador como enviado e grava
// inatividade.aviso_coord no diário, sem alterar ultima_atividade_em.
func (s *Store) ConfirmarAvisoInatividade(ctx context.Context, ondaID int64, chave string) error {
	if s.ultima < 39 {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		var coord, estado, chaveAtual, rotulo string
		var indice int
		err := tx.QueryRowContext(ctx, `SELECT o.coordenador, oi.aviso_coord_estado, oi.aviso_coord_chave, oi.patamar_rotulo, oi.patamar_indice
			FROM onda_inatividade oi JOIN onda o ON o.id = oi.onda_id
			WHERE oi.onda_id = ? AND oi.resolvida_em IS NULL`, ondaID).Scan(&coord, &estado, &chaveAtual, &rotulo, &indice)
		if semLinha(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if chave != "" && chaveAtual != chave {
			return nil
		}
		if estado == AvisoCoordEnviado {
			return nil
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `UPDATE onda_inatividade
			SET aviso_coord_estado = ?, aviso_coord_em = ?, aviso_coord_erro = NULL, atualizada_em = ?
			WHERE onda_id = ?`, AvisoCoordEnviado, agora, agora, ondaID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: coord,
			ondaID:      ondaID,
			tipo:        "inatividade.aviso_coord",
			detalhe: map[string]any{
				"patamar":        rotulo,
				"patamar_indice": indice,
				"chave":          chaveAtual,
			},
		})
	})
}

// RegistrarFalhaAvisoInatividade marca falha definitiva no envio do aviso ao coordenador neste
// ciclo e grava inatividade.aviso_coord_falhou no diário, sem alterar ultima_atividade_em.
func (s *Store) RegistrarFalhaAvisoInatividade(ctx context.Context, ondaID int64, chave, motivo string) error {
	if s.ultima < 39 {
		return nil
	}
	motivo = textoGuardavel(strings.TrimSpace(motivo))
	if motivo == "" {
		motivo = "falha ao avisar coordenador"
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		var coord, estado, chaveAtual, rotulo string
		var indice int
		err := tx.QueryRowContext(ctx, `SELECT o.coordenador, oi.aviso_coord_estado, oi.aviso_coord_chave, oi.patamar_rotulo, oi.patamar_indice
			FROM onda_inatividade oi JOIN onda o ON o.id = oi.onda_id
			WHERE oi.onda_id = ? AND oi.resolvida_em IS NULL`, ondaID).Scan(&coord, &estado, &chaveAtual, &rotulo, &indice)
		if semLinha(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if chave != "" && chaveAtual != chave {
			return nil
		}
		if estado == AvisoCoordEnviado || estado == AvisoCoordFalhou {
			return nil
		}
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `UPDATE onda_inatividade
			SET aviso_coord_estado = ?, aviso_coord_em = ?, aviso_coord_erro = ?, atualizada_em = ?
			WHERE onda_id = ?`, AvisoCoordFalhou, agora, motivo, agora, ondaID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{
			coordenador: coord,
			ondaID:      ondaID,
			tipo:        "inatividade.aviso_coord_falhou",
			detalhe: map[string]any{
				"patamar":        rotulo,
				"patamar_indice": indice,
				"chave":          chaveAtual,
				"motivo":         motivo,
			},
		})
	})
}

func patamarAtingido(decorrido time.Duration, patamares []PatamarInatividade) (int, string) {
	idx := 0
	rotulo := ""
	for i, p := range patamares {
		if decorrido >= p.Duracao {
			idx = i + 1
			rotulo = p.Rotulo
		}
	}
	return idx, rotulo
}

func referenciaInatividade(o Onda, passivaAte *string) string {
	ref := o.CriadaEm
	if o.UltimaAtividadeEm != nil && *o.UltimaAtividadeEm > ref {
		ref = *o.UltimaAtividadeEm
	}
	if passivaAte != nil && *passivaAte > ref {
		ref = *passivaAte
	}
	return ref
}

func suprimirInatividade(o Onda, co contextoInatividadeOnda) (bool, string) {
	if o.Maquina != nil && !o.Maquina.Online {
		return true, MotivoInatividadeMaquinaOffline
	}
	enc := EncerramentoDe(o)
	if enc != nil && enc.Pronta {
		return true, MotivoInatividadeOndaPronta
	}
	if esperaHumanaOnda(o, co, enc) {
		return true, MotivoInatividadeEsperaHumana
	}
	return false, ""
}

// esperaHumanaOnda implementa D10:
// suprime quando nenhuma US aberta está acionável pelo coordenador (todas as US != done estão
// bloqueadas por pendência sem resposta, decisão de classe, espera técnica vigente não vencida,
// espera_motivo ou dependência/ordem estrita de outra US em espera legítima) OU quando a onda
// --ate mr-pronta já tem todas as US em done e o único motivo de não estar pronta são MRs
// aguardando revisão/merge humano.
func esperaHumanaOnda(o Onda, co contextoInatividadeOnda, enc *Encerramento) bool {
	if len(o.US) == 0 {
		return false
	}
	abertas := make([]US, 0, len(o.US))
	for _, u := range o.US {
		if u.Status != "done" {
			abertas = append(abertas, u)
		}
	}
	if len(abertas) == 0 {
		// Todas as US estão em done.
		if o.AutorizacaoAte == "mr-pronta" && enc != nil && !enc.Pronta {
			// Só classifica como espera humana quando não há veto técnico nem pendência aberta
			// e todas as MRs não terminais têm estado conhecido aguardando revisão/merge humano
			// (nunca estado nil / "sem estado conhecido (falta conferir)").
			mrAguardandoHumano := false
			for _, u := range o.US {
				if u.vetoTecnico {
					return false
				}
				for _, p := range u.Pendencias {
					if p.Aberta {
						return false
					}
				}
				for _, m := range u.MRs {
					if m.Estado == nil {
						return false
					}
					switch *m.Estado {
					case "mesclada", "fechada":
						continue
					case "aberta", "pronta", "draft":
						mrAguardandoHumano = true
					default:
						return false
					}
				}
			}
			return mrAguardandoHumano
		}
		return false
	}

	// Mapa de bloqueio direto por espera humana para cada US != done.
	esperaDireta := map[string]bool{}
	for _, u := range abertas {
		if u.EsperaMotivo != nil && strings.TrimSpace(*u.EsperaMotivo) != "" {
			esperaDireta[u.Chave] = true
			continue
		}
		if co.esperaHumanaUS[u.Chave] {
			esperaDireta[u.Chave] = true
			continue
		}
	}

	// Propagação transitiva por dependências explícitas e por ordem estrita.
	bloqueada := make(map[string]bool, len(abertas))
	for k, v := range esperaDireta {
		bloqueada[k] = v
	}
	mudou := true
	for mudou {
		mudou = false
		for i, u := range abertas {
			if bloqueada[u.Chave] {
				continue
			}
			// Dependência explícita de uma US bloqueada por espera humana.
			depBloq := false
			for _, d := range u.DependeDe {
				if bloqueada[d] {
					depBloq = true
					break
				}
			}
			// Em ordem estrita, qualquer US anterior ainda não done que esteja em espera humana
			// bloqueia as seguintes.
			if !depBloq && o.Ordem == "estrita" {
				for j := 0; j < i; j++ {
					if bloqueada[abertas[j].Chave] {
						depBloq = true
						break
					}
				}
			}
			if depBloq {
				bloqueada[u.Chave] = true
				mudou = true
			}
		}
	}

	for _, u := range abertas {
		if !bloqueada[u.Chave] {
			return false
		}
	}
	return true
}

func (s *Store) projetarInatividadeOndas(ctx context.Context, q querier, ondas []Onda) error {
	if s.ultima < 39 || len(ondas) == 0 {
		return nil
	}
	var abertas []Onda
	for _, o := range ondas {
		if o.EncerradaEm == nil {
			abertas = append(abertas, o)
		}
	}
	if len(abertas) == 0 {
		return nil
	}
	agora := s.Now().UTC()
	ctxOndas, err := s.carregarContextosInatividade(ctx, q, abertas, agora)
	if err != nil {
		return err
	}
	patamares := s.patamaresInatividade()
	for i := range ondas {
		if ondas[i].EncerradaEm != nil {
			ondas[i].Inatividade = nil
			continue
		}
		co := ctxOndas[ondas[i].ID]
		ondas[i].Inatividade = derivarInatividadeOnda(ondas[i], co, patamares, agora)
	}
	return nil
}

func derivarInatividadeOnda(o Onda, co contextoInatividadeOnda, patamares []PatamarInatividade, agora time.Time) *InatividadeOnda {
	if o.EncerradaEm != nil {
		return nil
	}
	strPtr := func(v string) *string { return &v }
	if o.PausadaEm != nil {
		return &InatividadeOnda{
			Estado:           InatividadePausada,
			Motivo:           strPtr(MotivoInatividadeOndaPausada),
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	if co.sinalPassivoAtivo {
		return &InatividadeOnda{
			Estado:           InatividadeAtiva,
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	if sup, motivo := suprimirInatividade(o, co); sup {
		return &InatividadeOnda{
			Estado:           InatividadeSuprimida,
			Motivo:           strPtr(motivo),
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	if len(patamares) == 0 {
		return &InatividadeOnda{
			Estado:           InatividadeAtiva,
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	refStr := referenciaInatividade(o, co.atividadePassiva)
	refTime, err := time.Parse(time.RFC3339, refStr)
	if err != nil {
		return &InatividadeOnda{
			Estado:           InatividadeAtiva,
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	indice, rotulo := patamarAtingido(agora.Sub(refTime), patamares)
	if indice == 0 {
		return &InatividadeOnda{
			Estado:           InatividadeAtiva,
			AvisoCoordEstado: AvisoCoordNaoAplicavel,
		}
	}
	avisoEstado := AvisoCoordNaoAplicavel
	if indice == 1 {
		avisoEstado = AvisoCoordPendente
	}
	in := &InatividadeOnda{
		Estado:           InatividadeParada,
		Motivo:           strPtr(MotivoInatividadeSemAtualizacoes),
		ParadaDesde:      strPtr(refStr),
		PatamarAtual:     strPtr(rotulo),
		PatamarIndice:    indice,
		AvisoCoordEstado: avisoEstado,
	}
	if co.registro != nil && co.registro.resolvidaEm == nil && co.registro.cicloAtividadeEm == refStr {
		if co.registro.avisoCoordEstado != "" {
			in.AvisoCoordEstado = co.registro.avisoCoordEstado
		}
		in.AvisoCoordEm = co.registro.avisoCoordEm
		in.AvisoCoordErro = co.registro.avisoCoordErro
	}
	return in
}

// carregarContextosInatividade carrega em uma única consulta SQL em lote todos os sinais
// passivos, bloqueios humanos e registros de onda_inatividade para as ondas abertas dadas.
func (s *Store) carregarContextosInatividade(ctx context.Context, q querier, ondas []Onda, agora time.Time) (map[int64]contextoInatividadeOnda, error) {
	out := make(map[int64]contextoInatividadeOnda, len(ondas))
	ondaIDs := make([]int64, 0, len(ondas))
	for _, o := range ondas {
		out[o.ID] = contextoInatividadeOnda{
			esperaHumanaUS: map[string]bool{},
		}
		ondaIDs = append(ondaIDs, o.ID)
	}
	if len(ondaIDs) == 0 {
		return out, nil
	}
	ph, idArgs := placeholdersInInt64(ondaIDs)
	agoraStr := agora.Format(time.RFC3339)
	limiteObs := agora.Add(-lacunaVigilancia).Format(time.RFC3339)

	args := make([]any, 0, len(idArgs)+5)
	args = append(args, limiteObs, agoraStr, limiteObs, agoraStr, agora)
	args = append(args, idArgs...)

	rows, err := q.QueryContext(ctx, `SELECT o.id, o.atividade_passiva_ate,
		oi.ciclo_atividade_em, oi.patamar_indice, oi.patamar_rotulo, oi.alerta_em, oi.resolvida_em,
		oi.aviso_coord_estado, oi.aviso_coord_em, oi.aviso_coord_erro, oi.aviso_coord_chave,
		(
			EXISTS (
				SELECT 1
				FROM acompanhamento_observacao_estado x
				JOIN us u ON u.onda_id = x.onda_id AND u.projeto = x.projeto AND u.ref = x.ref AND u.ciclo = x.ciclo
				JOIN reserva r ON r.id = x.reserva_id AND r.geracao = x.reserva_geracao AND r.maquina_id = x.maquina_id
				WHERE x.onda_id = o.id
				  AND u.status <> 'done'
				  AND r.estado = 'ativa' AND r.liberada_em IS NULL
				  AND x.vinculo_verificado = TRUE AND x.falhas_estado = 0 AND x.falhas_filhos = 0
				  AND x.estado_observado IN ('working', 'background_ativo')
				  AND x.atualizado_em >= ? AND x.atualizado_em <= ?
			)
			OR EXISTS (
				SELECT 1
				FROM worker_sessao w
				WHERE w.onda_id = o.id
				  AND w.ativo = TRUE
				  AND w.estado IN ('working', 'background_ativo')
				  AND w.atualizado_em >= ? AND w.atualizado_em <= ?
			)
		),
		COALESCE((
			SELECT string_agg(DISTINCT u.projeto || '/' || u.ref::text, ',')
			FROM us u
			WHERE u.onda_id = o.id AND u.status <> 'done' AND (
				EXISTS (
					SELECT 1 FROM pendencia p
					WHERE p.projeto = u.projeto AND p.ref = u.ref AND p.aberta
					  AND (p.lote_ciclo IS NULL OR p.lote_ciclo = u.ciclo)
					  AND ((NOT p.eh_lote AND p.respondida_em IS NULL)
					    OR (p.eh_lote AND EXISTS (
					      SELECT 1 FROM pendencia_item i
					      WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.respondida_em IS NULL
					    )))
				)
				OR EXISTS (
					SELECT 1 FROM revisao_classe_decisao d
					WHERE d.onda_id = u.onda_id AND d.projeto = u.projeto AND d.ref = u.ref AND d.ciclo = u.ciclo
					  AND d.status = 'aberta' AND d.estagio IN ('aguardando_decisao', 'impedido')
					  AND (d.pendencia_numero IS NULL OR NOT EXISTS (
					    SELECT 1 FROM pendencia p
					    WHERE p.projeto = d.projeto AND p.ref = d.ref AND p.numero = d.pendencia_numero
					      AND (NOT p.aberta OR p.respondida_em IS NOT NULL OR (p.eh_lote AND NOT EXISTS (
					        SELECT 1 FROM pendencia_item i
					        WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.respondida_em IS NULL
					      )))
					  ))
				)
				OR EXISTS (
					SELECT 1 FROM espera_tecnica et
					WHERE et.onda_id = u.onda_id AND et.projeto = u.projeto AND et.ref = u.ref AND et.ciclo = u.ciclo
					  AND et.encerrada_em IS NULL AND NOT et.legado
					  AND (et.reavaliar_em IS NULL OR et.reavaliar_em > ?)
				)
			)
		), '')
		FROM onda o
		LEFT JOIN onda_inatividade oi ON oi.onda_id = o.id
		WHERE o.id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var oid int64
		var passiva *string
		var ciclo, rotulo, alerta, estado, chave *string
		var indice *int
		var resolvida, avisoEm, avisoErro *string
		var sinalDB bool
		var bloqueadasCSV string
		if err := rows.Scan(&oid, &passiva, &ciclo, &indice, &rotulo, &alerta, &resolvida, &estado, &avisoEm, &avisoErro, &chave, &sinalDB, &bloqueadasCSV); err != nil {
			rows.Close()
			return nil, err
		}
		co := out[oid]
		co.atividadePassiva = passiva
		if sinalDB {
			co.sinalPassivoAtivo = true
		}
		if bloqueadasCSV != "" {
			for _, k := range strings.Split(bloqueadasCSV, ",") {
				if k != "" {
					co.esperaHumanaUS[k] = true
				}
			}
		}
		if ciclo != nil && indice != nil {
			r := &registroInatividade{
				cicloAtividadeEm: *ciclo,
				patamarIndice:    *indice,
				resolvidaEm:      resolvida,
				avisoCoordEm:     avisoEm,
				avisoCoordErro:   avisoErro,
			}
			if rotulo != nil {
				r.patamarRotulo = *rotulo
			}
			if alerta != nil {
				r.alertaEm = *alerta
			}
			if estado != nil {
				r.avisoCoordEstado = *estado
			}
			if chave != nil {
				r.avisoCoordChave = *chave
			}
			co.registro = r
		}
		out[oid] = co
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Sinais passivos já carregados na onda: pipeline rodando fresco em MR aberta OU pane Herdr
	// fresco em working/background_ativo nas US abertas.
	aplicarSinaisPassivosEmMemoria(ondas, out, agora)
	return out, nil
}

func aplicarSinaisPassivosEmMemoria(ondas []Onda, ctxOndas map[int64]contextoInatividadeOnda, agora time.Time) {
	for _, o := range ondas {
		co := ctxOndas[o.ID]
		if co.sinalPassivoAtivo {
			continue
		}
		for _, u := range o.US {
			if u.Status != "done" && u.Herdr != nil && u.Herdr.Status != nil && u.Herdr.AtualizadoEm != nil &&
				!Vencido(FonteHerdr, u.Herdr.AtualizadoEm, agora) &&
				(*u.Herdr.Status == "working" || *u.Herdr.Status == "background_ativo") {
				co.sinalPassivoAtivo = true
				break
			}
			for _, m := range u.MRs {
				if m.Estado != nil && (*m.Estado == "mesclada" || *m.Estado == "fechada") {
					continue
				}
				tsMR := m.SituacaoEm
				if tsMR == nil {
					tsMR = m.AtualizadoEm
				}
				if m.Pipeline != nil && *m.Pipeline == "rodando" && tsMR != nil && !Vencido(FonteMR, tsMR, agora) {
					co.sinalPassivoAtivo = true
					break
				}
			}
			if co.sinalPassivoAtivo {
				break
			}
		}
		ctxOndas[o.ID] = co
	}
}

func (s *Store) projetarInatividadeComContexto(ondas []Onda, ctxOndas map[int64]contextoInatividadeOnda, agora time.Time) {
	if s.ultima < 39 || len(ondas) == 0 {
		return
	}
	aplicarSinaisPassivosEmMemoria(ondas, ctxOndas, agora)
	patamares := s.patamaresInatividade()
	for i := range ondas {
		if ondas[i].EncerradaEm != nil {
			ondas[i].Inatividade = nil
			continue
		}
		ondas[i].Inatividade = derivarInatividadeOnda(ondas[i], ctxOndas[ondas[i].ID], patamares, agora)
	}
}

const sqlCamposInatividadeLote = `o.atividade_passiva_ate,
		oi.ciclo_atividade_em, oi.patamar_indice, oi.patamar_rotulo, oi.alerta_em, oi.resolvida_em,
		oi.aviso_coord_estado, oi.aviso_coord_em, oi.aviso_coord_erro, oi.aviso_coord_chave,
		(
			EXISTS (
				SELECT 1
				FROM acompanhamento_observacao_estado x
				JOIN us u ON u.onda_id = x.onda_id AND u.projeto = x.projeto AND u.ref = x.ref AND u.ciclo = x.ciclo
				JOIN reserva r ON r.id = x.reserva_id AND r.geracao = x.reserva_geracao AND r.maquina_id = x.maquina_id
				WHERE x.onda_id = o.id
				  AND u.status <> 'done'
				  AND r.estado = 'ativa' AND r.liberada_em IS NULL
				  AND x.vinculo_verificado = TRUE AND x.falhas_estado = 0 AND x.falhas_filhos = 0
				  AND x.estado_observado IN ('working', 'background_ativo')
				  AND x.atualizado_em >= ? AND x.atualizado_em <= ?
			)
			OR EXISTS (
				SELECT 1
				FROM worker_sessao w
				WHERE w.onda_id = o.id
				  AND w.ativo = TRUE
				  AND w.estado IN ('working', 'background_ativo')
				  AND w.atualizado_em >= ? AND w.atualizado_em <= ?
			)
		),
		COALESCE((
			SELECT string_agg(DISTINCT u.projeto || '/' || u.ref::text, ',')
			FROM us u
			WHERE u.onda_id = o.id AND u.status <> 'done' AND (
				EXISTS (
					SELECT 1 FROM pendencia p
					WHERE p.projeto = u.projeto AND p.ref = u.ref AND p.aberta
					  AND (p.lote_ciclo IS NULL OR p.lote_ciclo = u.ciclo)
					  AND ((NOT p.eh_lote AND p.respondida_em IS NULL)
					    OR (p.eh_lote AND EXISTS (
					      SELECT 1 FROM pendencia_item i
					      WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.respondida_em IS NULL
					    )))
				)
				OR EXISTS (
					SELECT 1 FROM revisao_classe_decisao d
					WHERE d.onda_id = u.onda_id AND d.projeto = u.projeto AND d.ref = u.ref AND d.ciclo = u.ciclo
					  AND d.status = 'aberta' AND d.estagio IN ('aguardando_decisao', 'impedido')
					  AND (d.pendencia_numero IS NULL OR NOT EXISTS (
					    SELECT 1 FROM pendencia p
					    WHERE p.projeto = d.projeto AND p.ref = d.ref AND p.numero = d.pendencia_numero
					      AND (NOT p.aberta OR p.respondida_em IS NOT NULL OR (p.eh_lote AND NOT EXISTS (
					        SELECT 1 FROM pendencia_item i
					        WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.respondida_em IS NULL
					      )))
					  ))
				)
				OR EXISTS (
					SELECT 1 FROM espera_tecnica et
					WHERE et.onda_id = u.onda_id AND et.projeto = u.projeto AND et.ref = u.ref AND et.ciclo = u.ciclo
					  AND et.encerrada_em IS NULL AND NOT et.legado
					  AND (et.reavaliar_em IS NULL OR et.reavaliar_em > ?)
				)
			)
		), '')`
