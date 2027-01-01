package central

import (
	"context"
	"encoding/json"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

const lacunaVigilancia = 90 * time.Second

// DiagnosticoVigilancia expõe somente a projeção pública da evidência.
type DiagnosticoVigilancia struct {
	Onda        int64               `json:"onda_id"`
	Coordenador string              `json:"coordenador"`
	US          string              `json:"us"`
	Ciclo       int                 `json:"ciclo"`
	Rodada      int                 `json:"rodada"`
	Papel       string              `json:"papel"`
	Situacao    string              `json:"situacao"`
	Motivo      string              `json:"motivo"`
	Pane        string              `json:"estado_coordenador"`
	Cobertura   string              `json:"cobertura_em,omitempty"`
	Evidencia   string              `json:"evidencia"`
	Acao        string              `json:"proxima_acao"`
	Ocorrencia  int64               `json:"ocorrencia_id,omitempty"`
	Desde       string              `json:"desde,omitempty"`
	Ultima      string              `json:"ultima_amostra,omitempty"`
	Fato        string              `json:"fato_em,omitempty"`
	Idade       int64               `json:"idade_s"`
	Duracao     int64               `json:"duracao_s"`
	Entregas    []EntregaVigilancia `json:"entregas,omitempty"`
}

type EntregaVigilancia struct {
	PR      string `json:"pr_url,omitempty"`
	SHA     string `json:"sha"`
	Versao  int    `json:"versao"`
	Vencida bool   `json:"reserva_vencida"`
}

type ondaVigiada struct {
	id, maquina                        int64
	dono, coord, historia, pane, falha string
	agora                              time.Time
	encerrada, pausada                 bool
}

type alvoVigiado struct {
	DiagnosticoVigilancia
	us                                   refs.US
	geracao                              int64
	valida, historia, progresso, avancou string
	candidato, incerto, pausa, fim       bool
}

func (a *alvoVigiado) diagnostico(situacao, motivo, acao string) {
	a.Situacao, a.Motivo, a.Acao = situacao, motivo, acao
	a.incerto = situacao == "indeterminado" || situacao == "indisponivel"
	a.candidato = situacao == "observando"
}

func segundosVigilancia(agora time.Time, ts string) int64 {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return 0
	}
	return max(0, int64(agora.Sub(t).Seconds()))
}

func recenteVigilancia(agora time.Time, ts string, prazo time.Duration) bool {
	t, err := time.Parse(time.RFC3339, ts)
	return err == nil && !t.After(agora) && agora.Sub(t) <= prazo
}

func (s *Store) cobrirVigilancia(ctx context.Context, tx *tx, id int64, hist, proj string, ref, ciclo int, gravar bool) (bool, error) {
	m, err := maquinaLida(ctx, tx)
	if err != nil {
		return false, err
	}
	if _, ok := UsuarioDoContexto(ctx); ok && m <= 0 {
		return false, nil
	}
	if ref > 0 {
		atual := cicloDaUSTx(ctx, tx, proj, ref)
		if ciclo != 0 && ciclo != atual {
			return false, nil
		}
		ciclo = atual
	}
	agora := s.relogio()
	limite := agora.Add(-20 * time.Second).Format(time.RFC3339)
	if !gravar {
		// Sondagem sem trava de escrita. Revalidar máquina, ciclo e janela no UPSERT.
		var precisa bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM onda o WHERE o.id=? AND COALESCE(o.maquina_id,0)=? AND o.encerrada_em IS NULL
 AND NOT EXISTS (SELECT 1 FROM vigilancia_cobertura c
 WHERE c.onda_id=o.id AND c.maquina_id=? AND c.projeto=? AND c.ref=? AND c.ciclo=?
 AND c.historia=? AND c.visto_em>? AND c.visto_em<=?))`,
			id, m, m, proj, ref, ciclo, hist, limite, agora.Format(time.RFC3339)).Scan(&precisa)
		return precisa, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO vigilancia_cobertura(onda_id,maquina_id,historia,projeto,ref,ciclo,visto_em)
 SELECT id,?,?,?,?,?,? FROM onda WHERE id=? AND COALESCE(maquina_id,0)=? AND encerrada_em IS NULL
 ON CONFLICT(onda_id,maquina_id,projeto,ref,ciclo) DO UPDATE SET visto_em=excluded.visto_em,historia=excluded.historia
 WHERE vigilancia_cobertura.historia<>excluded.historia OR vigilancia_cobertura.visto_em<=? OR vigilancia_cobertura.visto_em>excluded.visto_em`,
		m, hist, proj, ref, ciclo, agora.Format(time.RFC3339), id, m, limite)
	return false, err
}

func maquinaVigilancia(ctx context.Context, tx *tx) (int64, error) {
	m, err := maquinaLida(ctx, tx)
	if err != nil {
		return 0, err
	}
	if _, ok := UsuarioDoContexto(ctx); ok && m <= 0 {
		return 0, conflito("maquina_obrigatoria", "a vigilância exige máquina registrada", "informe X-Orq-Maquina")
	}
	return m, nil
}

// AvaliarVigilancia usa zero para recolher alvos que saíram do snapshot.
func (s *Store) AvaliarVigilancia(ctx context.Context, id int64) error {
	if id < 0 {
		return usoAcomp("onda inválida")
	}
	if id == 0 {
		return s.recolherVigilancia(ctx)
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		m, err := maquinaVigilancia(ctx, tx)
		if err != nil {
			return err
		}
		o, err := s.ondaVigilancia(ctx, tx, id)
		if err != nil {
			return err
		}
		if m != o.maquina {
			return conflito("maquina_divergente", "a onda pertence a outra máquina", "use a máquina da onda")
		}
		_, err = s.projetarVigilancia(ctx, tx, o, nil, true)
		return err
	})
}

func (s *Store) ConsultarVigilancia(ctx context.Context, id int64, filtro *refs.US) ([]DiagnosticoVigilancia, error) {
	out := []DiagnosticoVigilancia{}
	err := s.ler(ctx, func(tx *tx) error {
		o, err := s.ondaVigilancia(ctx, tx, id)
		if err != nil {
			return err
		}
		out, err = s.projetarVigilancia(ctx, tx, o, filtro, false)
		return err
	})
	return out, err
}

func (s *Store) ondaVigilancia(ctx context.Context, tx *tx, id int64) (ondaVigiada, error) {
	o := ondaVigiada{id: id, agora: s.relogio().Truncate(time.Second)}
	dono, err := verOndaID(ctx, tx, id)
	if err != nil {
		return o, err
	}
	o.dono = dono
	var pulso string
	var versao int
	pausaCol := "o.pausada_em IS NOT NULL"
	if s.ultima < 39 {
		pausaCol = "FALSE"
	}
	err = tx.QueryRowContext(ctx, `SELECT o.coordenador,coalesce(o.maquina_id,0),o.encerrada_em IS NOT NULL,`+pausaCol+`,
 coalesce(m.ultimo_heartbeat,''),coalesce(m.api_pulso_versao,d.versao_cliente,0)
 FROM onda o LEFT JOIN maquina m ON o.maquina_id=m.id
 LEFT JOIN maquina_api_diagnostico d ON d.maquina_id=m.id AND d.componente='daemon' WHERE o.id=?`, id).Scan(&o.coord, &o.maquina, &o.encerrada, &o.pausada, &pulso, &versao)
	if err != nil {
		return o, err
	}
	o.historia, err = obterHistoriaLeituraTx(ctx, tx)
	if err != nil {
		return o, err
	}
	switch {
	case o.maquina > 0 && !recenteVigilancia(o.agora, pulso, s.offlineApos()):
		o.falha = "maquina_offline"
	case o.maquina > 0 && versao < 20:
		o.falha = "cobertura_ausente"
	}
	pane, err := paneDeAviso(ctx, tx, id)
	if err != nil {
		return o, err
	}
	if pane == nil || *pane == "" {
		o.pane = "sem_pane"
		return o, nil
	}
	var raw, em string
	var falhou bool
	err = tx.QueryRowContext(ctx, `SELECT coalesce(valor,''),coalesce(valor_em,''),erro_codigo IS NOT NULL FROM cache WHERE fonte='herdr' AND chave=?`, chaveHerdr(o.maquina)).Scan(&raw, &em, &falhou)
	if err != nil && !semLinha(err) {
		return o, err
	}
	var sess SessaoHerdr
	switch {
	case falhou || !recenteVigilancia(o.agora, em, PrazoVencido[FonteHerdr]) || json.Unmarshal([]byte(raw), &sess) != nil || sess.Panes == nil:
		o.pane = "herdr_indisponivel"
	default:
		p, ok := sess.Panes[*pane]
		if !ok {
			o.pane = "ausente"
		} else {
			switch p.Status {
			case "working", "idle", "done", "blocked":
				o.pane = p.Status
			default:
				o.pane = "desconhecido"
			}
		}
	}
	return o, nil
}

func (s *Store) projetarVigilancia(ctx context.Context, tx *tx, o ondaVigiada, filtro *refs.US, gravar bool) ([]DiagnosticoVigilancia, error) {
	alvos, err := s.carregarAlvos(ctx, tx, o, gravar)
	if err != nil {
		return nil, err
	}
	out := []DiagnosticoVigilancia{}
	for _, a := range alvos {
		if filtro != nil && *filtro != a.us {
			continue
		}
		if gravar {
			if err := s.persistirVigilancia(ctx, tx, o, &a); err != nil {
				return nil, err
			}
		} else {
			if a.fim {
				a.Ocorrencia = 0
				a.Desde = ""
			} else if !o.pausada && !recenteVigilancia(o.agora, a.Ultima, lacunaVigilancia) && o.falha == "" {
				a.diagnostico("indisponivel", "sem_amostra_recente", "Conferir o daemon da máquina")
			}
			if a.Ocorrencia != 0 {
				a.Situacao = "alerta"
				if a.incerto || !a.candidato || a.valida != a.Ultima {
					a.Situacao = "nao_confirmado"
				}
			}
		}
		a.Idade = segundosVigilancia(o.agora, a.Fato)
		a.Duracao = segundosVigilancia(o.agora, a.Desde)
		out = append(out, a.DiagnosticoVigilancia)
	}
	if filtro != nil && len(out) == 0 {
		return nil, naoEncontrado("US fora da onda", "confira projeto e referência")
	}
	return out, nil
}

// avançar distingue retry, regressão e falha curta. O tempo sem confirmação
// não integra a janela, e também não é evidência de retomada.
func (a *alvoVigiado) avancar(o ondaVigiada) bool {
	agora := o.agora.Format(time.RFC3339)
	if agora == a.Ultima && !a.fim {
		return false
	}
	// Depois de abrir, a origem da ocorrência é imutável. Uma falha
	// retira a confirmação, e só uma resolução encerra sua duração.
	if a.Ocorrencia != 0 && (a.candidato || a.incerto) {
		a.Ultima = agora
		if !a.incerto {
			a.valida = agora
		}
		return true
	}
	if !recenteVigilancia(o.agora, a.valida, lacunaVigilancia) || agora < a.Ultima || a.historia != o.historia || a.avancou > a.progresso {
		a.Desde = ""
	}
	if a.incerto {
		if !a.pausa {
			a.Desde = ""
			a.valida = ""
		}
	} else {
		if !a.candidato {
			a.Desde = ""
		} else if a.Desde == "" {
			a.Desde = agora
		} else if a.valida != a.Ultima {
			inicio, _ := time.Parse(time.RFC3339, a.Desde)
			a.Desde = inicio.Add(time.Duration(segundosVigilancia(o.agora, a.valida)) * time.Second).Format(time.RFC3339)
		}
		a.valida = agora
	}
	a.Ultima = agora
	return true
}

func (s *Store) persistirVigilancia(ctx context.Context, tx *tx, o ondaVigiada, a *alvoVigiado) error {
	// Não reescrever a cada tick US sem atividade nem ocorrência.
	if !a.candidato && !a.incerto && a.Ocorrencia == 0 && a.Desde == "" && recenteVigilancia(o.agora, a.Ultima, 60*time.Second) {
		return nil
	}
	if !a.avancar(o) {
		return nil
	}
	limite := int64(600)
	if o.pane == "working" {
		limite = 1200
	}
	if a.candidato && a.Ocorrencia == 0 && segundosVigilancia(o.agora, a.Desde) >= limite {
		if o.pane == "working" {
			a.Motivo = "sem_evidencia_no_alvo_em_working"
		}
		a.geracao++
		err := tx.QueryRowContext(ctx, `INSERT INTO vigilancia_ocorrencia(onda_id,projeto,ref,ciclo,geracao,aberta_em,motivo) VALUES(?,?,?,?,?,?,?) RETURNING id`, o.id, a.us.Projeto, a.us.Ref, a.Ciclo, a.geracao, a.Ultima, a.Motivo).Scan(&a.Ocorrencia)
		if err != nil {
			return err
		}
		if err = s.eventoVigilancia(ctx, tx, o, a, "vigilancia.alerta"); err != nil {
			return err
		}
	} else if a.Ocorrencia != 0 && !a.candidato && !a.incerto {
		if err := s.resolverVigilancia(ctx, tx, o, a); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO vigilancia_estado(onda_id,projeto,ref,ciclo,dono_id,maquina_id,coordenador,historia,amostra,valida,desde,progresso,geracao)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(onda_id,projeto,ref,ciclo) DO UPDATE SET
 dono_id=excluded.dono_id, maquina_id=excluded.maquina_id, coordenador=excluded.coordenador,historia=excluded.historia,
 amostra=excluded.amostra,valida=excluded.valida,desde=excluded.desde,progresso=excluded.progresso,geracao=excluded.geracao`,
		o.id, a.us.Projeto, a.us.Ref, a.Ciclo, o.dono, o.maquina, o.coord, o.historia, a.Ultima, a.valida, a.Desde, a.avancou, a.geracao)
	return err
}

func (s *Store) eventoVigilancia(ctx context.Context, tx *tx, o ondaVigiada, a *alvoVigiado, tipo string) error {
	return s.registrar(ctx, tx, evento{o.coord, o.id, a.us.Projeto, a.us.Ref, tipo, map[string]any{
		"ocorrencia": a.Ocorrencia, "ciclo": a.Ciclo, "motivo": a.Motivo, "rodada": a.Rodada, "papel": a.Papel, "idade_s": segundosVigilancia(o.agora, a.Fato), "acao": a.Acao, "evidencia": a.Evidencia, "estado_coordenador": a.Pane}})
}

func (s *Store) resolverVigilancia(ctx context.Context, tx *tx, o ondaVigiada, a *alvoVigiado) error {
	_, err := tx.ExecContext(ctx, `UPDATE vigilancia_ocorrencia SET resolvida_em=?,causa=? WHERE id=? AND resolvida_em IS NULL`, s.agora(), a.Motivo, a.Ocorrencia)
	if err != nil {
		return err
	}
	return s.eventoVigilancia(ctx, tx, o, a, "vigilancia.resolvida")
}

func (s *Store) recolherVigilancia(ctx context.Context) error {
	var precisa bool
	executar := func(tx *tx, escrever bool) error {
		m, err := maquinaVigilancia(ctx, tx)
		if err != nil {
			return err
		}
		filtro, args, err := condicaoDaqui(ctx, tx, "o")
		if err != nil {
			return err
		}
		pausaCase, pausaWhere := "", ""
		if s.ultima >= 39 {
			pausaCase = " WHEN o.pausada_em IS NOT NULL THEN 'onda_pausada'"
			pausaWhere = " OR o.pausada_em IS NOT NULL"
		}
		rows, err := tx.QueryContext(ctx, `SELECT v.id,v.onda_id,v.projeto,v.ref,v.ciclo,o.coordenador,
 CASE WHEN o.encerrada_em IS NOT NULL THEN 'onda_encerrada'`+pausaCase+` WHEN u.ciclo IS DISTINCT FROM v.ciclo THEN 'fim_alvo_ciclo' ELSE 'us_concluida' END
 FROM vigilancia_ocorrencia v JOIN onda o ON o.id=v.onda_id LEFT JOIN us u ON u.projeto=v.projeto AND u.ref=v.ref AND u.onda_id=v.onda_id
 WHERE v.resolvida_em IS NULL AND (o.encerrada_em IS NOT NULL`+pausaWhere+` OR u.ciclo IS DISTINCT FROM v.ciclo OR u.status='done')
 AND coalesce(o.maquina_id,0)=?`+filtro+` ORDER BY v.id LIMIT 64`, append([]any{m}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var alvos []alvoVigiado
		for rows.Next() {
			var a alvoVigiado
			if err = rows.Scan(&a.Ocorrencia, &a.Onda, &a.us.Projeto, &a.us.Ref, &a.Ciclo, &a.Coordenador, &a.Motivo); err != nil {
				return err
			}
			alvos = append(alvos, a)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		precisa = len(alvos) > 0
		if escrever {
			for i := range alvos {
				a := &alvos[i]
				if err := operarOnda(ctx, tx, a.Onda); err != nil {
					return err
				}
				if err := s.resolverVigilancia(ctx, tx, ondaVigiada{id: a.Onda, coord: a.Coordenador, agora: s.relogio()}, a); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := s.ler(ctx, func(tx *tx) error { return executar(tx, false) }); err != nil || !precisa {
		return err
	}
	return s.escrever(ctx, func(tx *tx) error { return executar(tx, true) })
}
