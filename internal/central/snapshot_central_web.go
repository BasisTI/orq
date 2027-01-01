package central

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// SnapshotProjetoWeb é a leitura consolidada exclusiva da aba /projeto/{slug} (e do ramo de
// projeto de /vivo) no servidor web, numa única transação REPEATABLE READ: traz o resumo leve das
// abas globais (Todos, todos os projetos com onda aberta visível e Pendências) e carrega em lote
// apenas as ondas abertas visíveis que possuem ao menos uma US do slug solicitado (com todas as
// suas US, preservando ondas multi-projeto). Não cruza a API RPC nem altera o JSON do Snapshot.
type SnapshotProjetoWeb struct {
	SnapshotWeb
	ResumoAbas ResumoCabecalhoWeb
}

// SnapshotProjetoWeb lê, numa única transação REPEATABLE READ, o resumo leve das abas globais e,
// em lote, apenas as ondas abertas visíveis que contêm ao menos uma US do slug pedido. Quando o
// slug não tem onda aberta visível, evita consultar ondas, US, MRs, Taiga, specs, mensagens e
// pendências detalhadas.
func (s *Store) SnapshotProjetoWeb(ctx context.Context, slug string) (SnapshotProjetoWeb, error) {
	out := SnapshotProjetoWeb{
		SnapshotWeb: SnapshotWeb{
			Snapshot: Snapshot{
				Versao:            VersaoSnapshot,
				GeradoEm:          s.agora(),
				Coordenadores:     []CoordSnapshot{},
				Projetos:          []ProjetoTom{},
				PendenciasAbertas: []Pendencia{},
				Maquinas:          []Maquina{},
			},
			PanesCoord: map[int64]PaneCoordApresentacao{},
		},
	}
	err := s.ler(ctx, func(tx *tx) error {
		resumo, err := lerResumoAbasWeb(ctx, tx)
		if err != nil {
			return err
		}
		maquinasVis, err := s.maquinasVisiveis(ctx, tx)
		if err != nil {
			return err
		}
		resumo.Maquinas = maquinasVis
		out.ResumoAbas = resumo
		out.Maquinas = maquinasVis

		daqui, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		cs, err := s.listarCoords(ctx, tx)
		if err != nil {
			return err
		}
		herdrLinhas, err := lerCache(ctx, tx, FonteHerdr)
		if err != nil {
			return err
		}

		temSlug := false
		out.Projetos = make([]ProjetoTom, 0, len(resumo.Projetos))
		for _, p := range resumo.Projetos {
			out.Projetos = append(out.Projetos, ProjetoTom{Projeto: p.Projeto, Indice: p.Indice})
			if p.Projeto == slug {
				temSlug = true
			}
		}

		ondasPorCoord := map[string][]Onda{}
		if temSlug {
			maqPorID := make(map[int64]Maquina, len(maquinasVis))
			for _, m := range maquinasVis {
				maqPorID[m.ID] = m
			}
			ondas, panesOnda, ondaMaqID, ctxInat, err := s.carregarOndasAbertasLote(ctx, tx, maqPorID, slug)
			if err != nil {
				return err
			}
			herdr := &herdrPorMaquina{q: tx, linhas: herdrLinhas, lidas: map[int64]herdrCache{}, lidasSessao: map[string]herdrCache{}}
			for i := range ondas {
				p, err := herdr.paneDaOnda(ctx, ondas[i], panesOnda[ondas[i].ID])
				if err != nil {
					return err
				}
				if p != nil {
					out.PanesCoord[ondas[i].ID] = *p
				}
			}
			if len(ondas) > 0 {
				ondaIDs := make([]int64, len(ondas))
				for i := range ondas {
					ondaIDs[i] = ondas[i].ID
				}
				pendsDoProjeto, err := carregarPendenciasAbertasCentralWeb(ctx, tx, ondaIDs)
				if err != nil {
					return err
				}
				out.PendenciasAbertas = pendsDoProjeto
				if err := carregarConteudoOndasLote(ctx, tx, ondas, ondaIDs, ondaMaqID, herdr, pendsDoProjeto); err != nil {
					return err
				}
				s.projetarInatividadeComContexto(ondas, ctxInat, s.Now().UTC())
				ondasPorCoord = make(map[string][]Onda, len(ondas))
				for _, o := range ondas {
					ondasPorCoord[o.Coordenador] = append(ondasPorCoord[o.Coordenador], o)
				}
			}
		}

		for _, c := range cs {
			os := ondasPorCoord[c.Nome]
			if os == nil {
				os = []Onda{}
			}
			if agindo(ctx) && daqui != 0 && c.PaneID == nil && len(os) == 0 {
				continue
			}
			out.Coordenadores = append(out.Coordenadores, CoordSnapshot{Coordenador: c, Ondas: os})
		}

		out.Fontes, err = s.carregarFontesComDados(ctx, tx, daqui, maquinasVis, herdrLinhas)
		return err
	})
	return out, err
}

// SnapshotCentralWeb lê em lote, numa única transação de leitura, apenas os dados usados na
// listagem de ondas abertas da Central web (aba Todos e o ramo de ondas de /vivo). Mantém o
// número de consultas SQL constante em relação à quantidade de coordenadores, ondas, US, specs e
// pendências de lote, preservando visibilidade por dono, gerente e máquina. Não altera o contrato
// público do Snapshot nem cruza a API.
func (s *Store) SnapshotCentralWeb(ctx context.Context) (SnapshotWeb, error) {
	sw := SnapshotWeb{
		Snapshot: Snapshot{
			Versao:            VersaoSnapshot,
			GeradoEm:          s.agora(),
			Coordenadores:     []CoordSnapshot{},
			Projetos:          []ProjetoTom{},
			PendenciasAbertas: []Pendencia{},
			Maquinas:          []Maquina{},
		},
		PanesCoord: map[int64]PaneCoordApresentacao{},
	}
	err := s.ler(ctx, func(tx *tx) error {
		cs, err := s.listarCoords(ctx, tx)
		if err != nil {
			return err
		}
		daqui, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		maquinasVis, err := s.maquinasVisiveis(ctx, tx)
		if err != nil {
			return err
		}
		sw.Maquinas = maquinasVis
		maqPorID := make(map[int64]Maquina, len(maquinasVis))
		for _, m := range maquinasVis {
			maqPorID[m.ID] = m
		}

		ondas, panesOnda, ondaMaqID, ctxInat, err := s.carregarOndasAbertasLote(ctx, tx, maqPorID, "")
		if err != nil {
			return err
		}

		herdrLinhas, err := lerCache(ctx, tx, FonteHerdr)
		if err != nil {
			return err
		}
		herdr := &herdrPorMaquina{q: tx, linhas: herdrLinhas, lidas: map[int64]herdrCache{}, lidasSessao: map[string]herdrCache{}}

		for i := range ondas {
			p, err := herdr.paneDaOnda(ctx, ondas[i], panesOnda[ondas[i].ID])
			if err != nil {
				return err
			}
			if p != nil {
				sw.PanesCoord[ondas[i].ID] = *p
			}
		}

		pendsAbertas, err := carregarPendenciasAbertasCentralWeb(ctx, tx, nil)
		if err != nil {
			return err
		}
		sw.PendenciasAbertas = pendsAbertas

		if len(ondas) > 0 {
			ondaIDs := make([]int64, len(ondas))
			for i := range ondas {
				ondaIDs[i] = ondas[i].ID
			}
			if err := carregarConteudoOndasLote(ctx, tx, ondas, ondaIDs, ondaMaqID, herdr, pendsAbertas); err != nil {
				return err
			}
			s.projetarInatividadeComContexto(ondas, ctxInat, s.Now().UTC())
		}

		ondasPorCoord := make(map[string][]Onda, len(ondas))
		for _, o := range ondas {
			ondasPorCoord[o.Coordenador] = append(ondasPorCoord[o.Coordenador], o)
		}
		for _, c := range cs {
			os := ondasPorCoord[c.Nome]
			if os == nil {
				os = []Onda{}
			}
			if agindo(ctx) && daqui != 0 && c.PaneID == nil && len(os) == 0 {
				continue
			}
			sw.Coordenadores = append(sw.Coordenadores, CoordSnapshot{Coordenador: c, Ondas: os})
		}

		if sw.Projetos, err = carregarTons(ctx, tx); err != nil {
			return err
		}
		sw.Fontes, err = s.carregarFontesComDados(ctx, tx, daqui, maquinasVis, herdrLinhas)
		return err
	})
	return sw, err
}

func placeholdersInInt64(ids []int64) (string, []any) {
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	return strings.Join(ph, ","), args
}

func placeholdersInString(vals []string) (string, []any) {
	ph := make([]string, len(vals))
	args := make([]any, len(vals))
	for i, v := range vals {
		ph[i] = "?"
		args[i] = v
	}
	return strings.Join(ph, ","), args
}

func (s *Store) carregarOndasAbertasLote(ctx context.Context, q querier, maqPorID map[int64]Maquina, projeto string) ([]Onda, map[int64]*string, map[int64]int64, map[int64]contextoInatividadeOnda, error) {
	filtro, extra := condicaoDono(ctx, "o.dono_id")
	daqui, a, err := condicaoMaquina(ctx, q, "o.maquina_id")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	filtro, extra = filtro+daqui, append(extra, a...)
	if projeto != "" {
		filtro += ` AND EXISTS (SELECT 1 FROM us u WHERE u.onda_id = o.id AND u.projeto = ?)`
		extra = append(extra, projeto)
	}
	agora := s.Now().UTC()
	agoraStr := agora.Format(time.RFC3339)
	limiteObs := agora.Add(-lacunaVigilancia).Format(time.RFC3339)
	colsPausa := `o.pausada_em, o.pausa_motivo, COALESCE(up.nome, o.pausada_por), COALESCE(o.ultima_atividade_em, o.criada_em), ` + sqlCamposInatividadeLote
	joinPausa := ` LEFT JOIN usuario up ON up.id = o.pausada_por LEFT JOIN onda_inatividade oi ON oi.onda_id = o.id`
	var qArgs []any
	if s.ultima < 39 {
		colsPausa = `NULL::TEXT, NULL::TEXT, NULL::TEXT, o.criada_em, NULL::TEXT, NULL::TEXT, NULL::INT, NULL::TEXT, NULL::TEXT, NULL::TEXT, NULL::TEXT, NULL::TEXT, NULL::TEXT, NULL::TEXT, FALSE, ''`
		joinPausa = ``
		qArgs = extra
	} else {
		qArgs = make([]any, 0, len(extra)+5)
		qArgs = append(qArgs, limiteObs, agoraStr, limiteObs, agoraStr, agora)
		qArgs = append(qArgs, extra...)
	}
	rows, err := q.QueryContext(ctx, `SELECT o.id, o.coordenador, o.titulo, o.nome, o.autorizacao_ate, o.ordem,
		COALESCE(o.modelo, c.modelo), CASE WHEN o.modelo IS NOT NULL THEN o.esforco ELSE c.esforco END,
		o.criada_em, o.encerrada_em, u.id, u.nome, o.maquina_id,
		CASE
			WHEN c.registrado_por IS NOT NULL AND o.dono_id IS NOT NULL AND c.registrado_por <> o.dono_id THEN NULL
			WHEN o.maquina_id IS NOT NULL THEN CASE
				WHEN cm.maquina_id IS NOT NULL THEN cm.pane_id
				WHEN c.maquina_id IS NULL THEN c.pane_id
			END
			WHEN c.maquina_id IS NULL THEN c.pane_id
		END,
		o.runtime, o.canal_runtime, o.core_id, o.vinculo_instancia_id, `+colsPausa+`,
		vi.id, vi.coordenador, vi.dono_id, vi.maquina_id, vi.runtime, vi.canal_runtime, vi.core_id, vi.pane_id, vi.workspace_id, vi.instancia_receptor_id, vi.instancia_fingerprint, vi.criado_em
		FROM onda o
		LEFT JOIN coordenador c ON c.nome = o.coordenador
		LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = o.maquina_id
		LEFT JOIN usuario u ON u.id = o.dono_id`+joinPausa+`
		LEFT JOIN coordenador_vinculo_instancia vi ON vi.id = o.vinculo_instancia_id
		WHERE o.encerrada_em IS NULL`+filtro+` ORDER BY o.id`, qArgs...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	os := []Onda{}
	panes := map[int64]*string{}
	ondaMaqID := map[int64]int64{}
	ctxInat := map[int64]contextoInatividadeOnda{}
	var faltantes []int64
	faltanteVisto := map[int64]bool{}
	for rows.Next() {
		var o Onda
		var nome, donoID, donoNome, paneCoord *string
		var maquina, vinculoID *int64
		var passiva, inCiclo, inRotulo, inAlerta, inResolvida, inEstado, inAvisoEm, inAvisoErro, inChave *string
		var inIndice *int
		var sinalDB bool
		var bloqueadasCSV string
		var viID, viMaqID *int64
		var viCoord, viDono, viRT, viCanal, viCore, viPane, viWS, viRec, viFP, viCriado *string
		if err := rows.Scan(&o.ID, &o.Coordenador, &o.Titulo, &nome, &o.AutorizacaoAte, &o.Ordem, &o.Modelo, &o.Esforco, &o.CriadaEm, &o.EncerradaEm, &donoID, &donoNome, &maquina, &paneCoord, &o.Runtime, &o.CanalRuntime, &o.CoreID, &vinculoID,
			&o.PausadaEm, &o.PausaMotivo, &o.PausadaPor, &o.UltimaAtividadeEm,
			&passiva, &inCiclo, &inIndice, &inRotulo, &inAlerta, &inResolvida, &inEstado, &inAvisoEm, &inAvisoErro, &inChave, &sinalDB, &bloqueadasCSV,
			&viID, &viCoord, &viDono, &viMaqID, &viRT, &viCanal, &viCore, &viPane, &viWS, &viRec, &viFP, &viCriado); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		co := contextoInatividadeOnda{
			sinalPassivoAtivo: sinalDB,
			esperaHumanaUS:    map[string]bool{},
			atividadePassiva:  passiva,
		}
		if bloqueadasCSV != "" {
			for _, k := range strings.Split(bloqueadasCSV, ",") {
				if k != "" {
					co.esperaHumanaUS[k] = true
				}
			}
		}
		if inCiclo != nil && inIndice != nil {
			r := &registroInatividade{
				cicloAtividadeEm: *inCiclo,
				patamarIndice:    *inIndice,
				resolvidaEm:      inResolvida,
				avisoCoordEm:     inAvisoEm,
				avisoCoordErro:   inAvisoErro,
			}
			if inRotulo != nil {
				r.patamarRotulo = *inRotulo
			}
			if inAlerta != nil {
				r.alertaEm = *inAlerta
			}
			if inEstado != nil {
				r.avisoCoordEstado = *inEstado
			}
			if inChave != nil {
				r.avisoCoordChave = *inChave
			}
			co.registro = r
		}
		ctxInat[o.ID] = co
		o.Nome = nomeEfetivo(nome, o.Titulo)
		o.VinculoInstanciaID = vinculoID
		if viID != nil && *viID > 0 {
			v := &VinculoInstancia{
				ID:          *viID,
				WorkspaceID: viWS,
			}
			if viCoord != nil {
				v.Coordenador = *viCoord
			}
			if viDono != nil {
				v.DonoID = *viDono
			}
			if viMaqID != nil {
				v.MaquinaID = *viMaqID
			}
			if viRT != nil {
				v.Runtime = *viRT
			}
			if viCanal != nil {
				v.CanalRuntime = *viCanal
			}
			if viCore != nil {
				v.CoreID = *viCore
			}
			if viPane != nil {
				v.PaneID = *viPane
			}
			if viRec != nil {
				v.InstanciaReceptorID = *viRec
			}
			if viFP != nil {
				v.InstanciaFingerprint = *viFP
			}
			if viCriado != nil {
				v.CriadoEm = *viCriado
			}
			o.VinculoInstancia = v
		}
		panes[o.ID] = paneCoord
		if maquina != nil {
			ondaMaqID[o.ID] = *maquina
			if _, ok := maqPorID[*maquina]; !ok && !faltanteVisto[*maquina] {
				faltanteVisto[*maquina] = true
				faltantes = append(faltantes, *maquina)
			}
		}
		if donoID != nil {
			o.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
		}
		os = append(os, o)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	if len(faltantes) > 0 {
		ph, args := placeholdersInInt64(faltantes)
		extras, err := s.carregarMaquinas(ctx, q, `WHERE m.id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, m := range extras {
			maqPorID[m.ID] = m
		}
	}
	for i := range os {
		if mid, ok := ondaMaqID[os[i].ID]; ok {
			if m, existe := maqPorID[mid]; existe {
				copia := m
				os[i].Maquina = &copia
			}
		}
	}
	return os, panes, ondaMaqID, ctxInat, nil
}

// carregarPendenciasAbertasCentralWeb carrega as pendências abertas visíveis em uma única consulta,
// omitindo detalhe (até 64 KiB) e itens de lote, que não entram na listagem da Central web.
// Quando ondaIDs é não vazio, restringe a consulta às ondas especificadas.
func carregarPendenciasAbertasCentralWeb(ctx context.Context, q querier, ondaIDs []int64) ([]Pendencia, error) {
	filtro, args := condicaoDono(ctx, "onda.dono_id")
	f, a, err := condicaoMaquina(ctx, q, "onda.maquina_id")
	if err != nil {
		return nil, err
	}
	filtro, args = filtro+f, append(args, a...)
	if len(ondaIDs) > 0 {
		ph, ids := placeholdersInInt64(ondaIDs)
		filtro += ` AND us.onda_id IN (` + ph + `)`
		args = append(args, ids...)
	}
	rows, err := q.QueryContext(ctx, `SELECT p.projeto, p.ref, p.numero, p.tipo, p.texto, p.pane_origem, p.aberta, p.resposta, p.aberta_em, p.resolvida_em, us.onda_id, onda.coordenador,
		p.detalhe IS NOT NULL, p.opcoes, p.slug, p.arquivo, p.autor, p.resposta_opcao, p.respondida_em, p.respondida_por, p.avisada_em, p.resposta_versao, p.arquivo_alterado IS NOT NULL, p.aviso_falhou_em IS NOT NULL, p.sha_validacao, usuario.nome
		FROM pendencia p JOIN us ON us.projeto = p.projeto AND us.ref = p.ref JOIN onda ON onda.id = us.onda_id LEFT JOIN usuario ON usuario.id = p.respondida_por
		WHERE p.aberta`+filtro+` ORDER BY p.aberta_em, p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ps := []Pendencia{}
	for rows.Next() {
		var p Pendencia
		var u refs.US
		var opcoes *string
		var falhou bool
		if err := rows.Scan(&u.Projeto, &u.Ref, &p.Numero, &p.Tipo, &p.Texto, &p.PaneOrigem, &p.Aberta, &p.Resposta, &p.AbertaEm, &p.ResolvidaEm, &p.OndaID, &p.Coordenador,
			&p.TemDetalhe, &opcoes, &p.Slug, &p.Arquivo, &p.Autor, &p.RespostaOpcao, &p.RespondidaEm, &p.RespondidaPor, &p.AvisadaEm, &p.RespostaVersao, &p.ArquivoAlterado, &falhou, &p.SHAValidacao, &p.RespondidaPorNome); err != nil {
			return nil, err
		}
		p.ID, p.US = refs.PendID(u.Ref, p.Numero), u.Chave()
		p.Chave = p.US + "#P" + strconv.Itoa(p.Numero)
		p.Opcoes = decodificarOpcoes(opcoes)
		switch {
		case !p.Aberta:
			p.Estado = EstadoResolvida
		case p.RespondidaEm != nil:
			p.Estado = EstadoRespondida
			p.SemCoordenador = falhou && p.AvisadaEm == nil
		default:
			p.Estado = EstadoAberta
		}
		ps = append(ps, p)
	}
	return ps, rows.Err()
}

func carregarConteudoOndasLote(ctx context.Context, q querier, ondas []Onda, ondaIDs []int64, ondaMaqID map[int64]int64, herdr *herdrPorMaquina, pendsAbertas []Pendencia) error {
	phOndas, argsOndas := placeholdersInInt64(ondaIDs)

	rowsUS, err := q.QueryContext(ctx, `SELECT projeto, ref, onda_id, posicao, status, ciclo, pane_id, papel, rodada, modelo, esforco, modelo_executor, esforco_executor, modelo_revisor, esforco_revisor, espera_motivo, atualizado_em
		FROM us WHERE onda_id IN (`+phOndas+`) ORDER BY onda_id, posicao`, argsOndas...)
	if err != nil {
		return err
	}
	usTodas := []US{}
	for rowsUS.Next() {
		var u US
		if err := rowsUS.Scan(&u.Projeto, &u.Ref, &u.OndaID, &u.Posicao, &u.Status, &u.Ciclo, &u.PaneID, &u.Papel, &u.Rodada, &u.Modelo, &u.Esforco, &u.ModeloExecutor, &u.EsforcoExecutor, &u.ModeloRevisor, &u.EsforcoRevisor, &u.EsperaMotivo, &u.AtualizadoEm); err != nil {
			rowsUS.Close()
			return err
		}
		u.ID, u.Chave = refs.Exibir(u.Ref), refs.US{Projeto: u.Projeto, Ref: u.Ref}.Chave()
		usTodas = append(usTodas, u)
	}
	if err := rowsUS.Close(); err != nil {
		return err
	}
	if err := rowsUS.Err(); err != nil {
		return err
	}

	msgs, err := carregarMensagens(ctx, q, `WHERE m.onda_id IN (`+phOndas+`) ORDER BY m.onda_id, m.id DESC`, argsOndas...)
	if err != nil {
		return err
	}
	msgsPorOnda := make(map[int64][]Mensagem, len(ondas))
	for _, m := range msgs {
		msgsPorOnda[m.OndaID] = append(msgsPorOnda[m.OndaID], m)
	}

	usPorOnda := make(map[int64][]US, len(ondas))
	if len(usTodas) > 0 {
		chavesUS := make([]string, len(usTodas))
		for i := range usTodas {
			chavesUS[i] = usTodas[i].Chave
		}
		taigaPorChave, err := carregarTaigaLote(ctx, q, chavesUS)
		if err != nil {
			return err
		}
		depsPorChave, err := carregarDepsLote(ctx, q, phOndas, argsOndas)
		if err != nil {
			return err
		}
		mrsPorChave, err := carregarMRsLote(ctx, q, phOndas, argsOndas)
		if err != nil {
			return err
		}
		specsPorChave, err := carregarSpecsLote(ctx, q, phOndas, argsOndas)
		if err != nil {
			return err
		}
		pendsPorChave := make(map[string][]Pendencia, len(pendsAbertas))
		for _, p := range pendsAbertas {
			pendsPorChave[p.US] = append(pendsPorChave[p.US], p)
		}

		ondaPorID := make(map[int64]*Onda, len(ondas))
		for i := range ondas {
			ondaPorID[ondas[i].ID] = &ondas[i]
		}
		for i := range usTodas {
			u := &usTodas[i]
			var rt, canal, core string
			if o := ondaPorID[u.OndaID]; o != nil {
				rt, canal, core = o.Runtime, o.CanalRuntime, o.CoreID
			}
			h, err := herdr.deSessao(ctx, ondaMaqID[u.OndaID], rt, canal, core)
			if err != nil {
				return err
			}
			u.Herdr = h.pane(u.PaneID)
			u.Taiga = taigaPorChave[u.Chave]
			if ds := depsPorChave[u.Chave]; ds != nil {
				u.DependeDe = ds
			} else {
				u.DependeDe = []string{}
			}
			if ms := mrsPorChave[u.Chave]; ms != nil {
				u.MRs = ms
			} else {
				u.MRs = []MR{}
			}
			u.Spec = specsPorChave[u.Chave]
			if ps := pendsPorChave[u.Chave]; ps != nil {
				u.Pendencias = ps
			} else {
				u.Pendencias = []Pendencia{}
			}
			u.Revisoes = []RevisaoRodada{}
			u.Telemetria = []EventoTelemetria{}
			usPorOnda[u.OndaID] = append(usPorOnda[u.OndaID], *u)
		}
	}

	for i := range ondas {
		if us := usPorOnda[ondas[i].ID]; us != nil {
			ondas[i].US = us
		} else {
			ondas[i].US = []US{}
		}
		if ms := msgsPorOnda[ondas[i].ID]; ms != nil {
			ondas[i].Mensagens = ms
		} else {
			ondas[i].Mensagens = []Mensagem{}
		}
	}
	return nil
}

func carregarTaigaLote(ctx context.Context, q querier, chaves []string) (map[string]Taiga, error) {
	out := make(map[string]Taiga, len(chaves))
	if len(chaves) == 0 {
		return out, nil
	}
	ph, args := placeholdersInString(chaves)
	queryArgs := append([]any{FonteTaiga}, args...)
	rows, err := q.QueryContext(ctx, `SELECT chave, valor, valor_em, erro_codigo, erro_mensagem, erro_em
		FROM cache WHERE fonte = ? AND chave IN (`+ph+`)`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var chave string
		var t Taiga
		var valor, codigo, mensagem, em *string
		if err := rows.Scan(&chave, &valor, &t.AtualizadoEm, &codigo, &mensagem, &em); err != nil {
			return nil, err
		}
		t.Erro = erroDe(codigo, mensagem, em)
		if valor != nil {
			var v ValorTaiga
			if json.Unmarshal([]byte(*valor), &v) == nil {
				t.Titulo, t.Status, t.URL = ptr(v.Titulo), ptr(v.Status), ptr(v.URL)
				t.Epicos = v.Epicos
			}
		}
		out[chave] = t
	}
	return out, rows.Err()
}

func carregarDepsLote(ctx context.Context, q querier, phOndas string, argsOndas []any) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.projeto, d.ref, d.dep_projeto, d.dep_ref
		FROM dependencia d
		JOIN us u ON u.projeto = d.projeto AND u.ref = d.ref
		LEFT JOIN us dep ON dep.projeto = d.dep_projeto AND dep.ref = d.dep_ref
		WHERE u.onda_id IN (`+phOndas+`)
		ORDER BY d.projeto, d.ref, dep.posicao, d.dep_projeto, d.dep_ref`, argsOndas...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var alvo, dep refs.US
		if err := rows.Scan(&alvo.Projeto, &alvo.Ref, &dep.Projeto, &dep.Ref); err != nil {
			return nil, err
		}
		k := alvo.Chave()
		out[k] = append(out[k], dep.Chave())
	}
	return out, rows.Err()
}

func carregarMRsLote(ctx context.Context, q querier, phOndas string, argsOndas []any) (map[string][]MR, error) {
	rows, err := q.QueryContext(ctx, `SELECT mr.projeto, mr.ref, mr.url, mr.projeto_path, mr.iid, mr.iac, mr.estado, mr.adicionada_em, c.valor_em, c.valor, c.erro_codigo, c.erro_mensagem, c.erro_em, mr.precondicao
		FROM mr
		JOIN us u ON u.projeto = mr.projeto AND u.ref = mr.ref
		LEFT JOIN cache c ON c.fonte = 'mr' AND c.chave = mr.url
		WHERE u.onda_id IN (`+phOndas+`)
		ORDER BY mr.projeto, mr.ref, mr.id`, argsOndas...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]MR{}
	for rows.Next() {
		var alvo refs.US
		var m MR
		var codigo, mensagem, em, valor *string
		if err := rows.Scan(&alvo.Projeto, &alvo.Ref, &m.URL, &m.ProjetoPath, &m.IID, &m.IaC, &m.Estado, &m.AdicionadaEm, &m.AtualizadoEm, &valor, &codigo, &mensagem, &em, &m.Precondicao); err != nil {
			return nil, err
		}
		if valor != nil {
			var v ValorMR
			if json.Unmarshal([]byte(*valor), &v) == nil {
				if v.Pipeline != "" {
					m.Pipeline = &v.Pipeline
				}
				if v.Aprovacao != "" {
					m.Aprovacao = &v.Aprovacao
				}
				if v.SituacaoEm != "" {
					m.SituacaoEm = &v.SituacaoEm
				}
				m.SituacaoErro = v.SituacaoErro
			}
		}
		m.Erro = erroDe(codigo, mensagem, em)
		k := alvo.Chave()
		out[k] = append(out[k], m)
	}
	return out, rows.Err()
}

func carregarSpecsLote(ctx context.Context, q querier, phOndas string, argsOndas []any) (map[string]*SpecUS, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.projeto, s.ref, s.caminho, s.mr_url, s.registrada_em, s.atualizada_em, s.versao,
		pv.numero, pv.aberta, pv.respondida_em, pv.resposta_opcao, pv.sha_validacao,
		m.estado,
		sc.valor, sc.valor_em, sc.erro_codigo, sc.erro_mensagem, sc.erro_em
		FROM spec s
		JOIN us u ON u.projeto = s.projeto AND u.ref = s.ref
		LEFT JOIN LATERAL (
			SELECT p.numero, p.aberta, p.respondida_em, p.resposta_opcao, p.sha_validacao
			FROM pendencia p
			WHERE p.projeto = s.projeto AND p.ref = s.ref AND p.tipo = 'validacao' AND p.aberta_em >= s.atualizada_em
			ORDER BY p.numero DESC
			LIMIT 1
		) pv ON TRUE
		LEFT JOIN mr m ON m.projeto = s.projeto AND m.ref = s.ref AND m.url = s.mr_url
		LEFT JOIN spec_conferencia sc ON sc.projeto = s.projeto AND sc.ref = s.ref
		WHERE u.onda_id IN (`+phOndas+`)`, argsOndas...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*SpecUS{}
	for rows.Next() {
		var alvo refs.US
		sp := &SpecUS{Estado: SpecRegistrada}
		var numero *int
		var aberta *bool
		var respondida, sha, mrEstado *string
		var opcao *int
		var confValor, confEm, confCod, confMsg, confErroEm *string
		if err := rows.Scan(
			&alvo.Projeto, &alvo.Ref, &sp.Caminho, &sp.MRURL, &sp.RegistradaEm, &sp.AtualizadaEm, &sp.Versao,
			&numero, &aberta, &respondida, &opcao, &sha,
			&mrEstado,
			&confValor, &confEm, &confCod, &confMsg, &confErroEm,
		); err != nil {
			return nil, err
		}
		if numero != nil {
			id := refs.PendID(alvo.Ref, *numero)
			sp.Validacao, sp.SHAValidacao = &id, sha
			switch {
			case aberta != nil && *aberta && respondida == nil:
				sp.Estado = SpecEmValidacao
			case respondida != nil && opcao != nil && *opcao == OpcaoAprovar && sha != nil:
				sp.Estado, sp.SHAAprovado = SpecAprovada, sha
			}
		}
		sp.ConferidaEm, sp.ConferenciaErro = confEm, erroDe(confCod, confMsg, confErroEm)
		if confValor != nil {
			var c ConferenciaSpec
			if json.Unmarshal([]byte(*confValor), &c) == nil && sp.SHAAprovado != nil && c.SHAAprovado == *sp.SHAAprovado {
				sp.Conferencia = &c
				sp.SHACabeca = &c.SHACabeca
				if sp.Estado == SpecAprovada && !c.PodeMesclar {
					sp.Estado = SpecMudou
				}
			}
		}
		if mrEstado != nil && *mrEstado == "mesclada" {
			sp.Estado = SpecMesclada
		}
		out[alvo.Chave()] = sp
	}
	return out, rows.Err()
}

// carregarFontesComDados monta o mesmo resumo de carregarFontes reaproveitando máquinas visíveis e
// cache do Herdr já carregados na transação, sem consultas repetidas.
func (s *Store) carregarFontesComDados(ctx context.Context, q querier, daqui int64, maquinasVis []Maquina, herdrLinhas map[string]Cache) (map[string]Fonte, error) {
	out := map[string]Fonte{
		FonteMR:    {},
		FonteTaiga: {},
	}
	rows, err := q.QueryContext(ctx, `SELECT fonte, max(consultado_em), max(valor_em) FROM cache WHERE fonte IN (?, ?) GROUP BY fonte`, FonteMR, FonteTaiga)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f string
		var consultado, atualizado *string
		if err := rows.Scan(&f, &consultado, &atualizado); err != nil {
			rows.Close()
			return nil, err
		}
		out[f] = Fonte{ConsultadoEm: consultado, AtualizadoEm: atualizado}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var idades, erros []int64
	if daqui != 0 {
		idades, erros = []int64{daqui}, []int64{daqui}
	} else {
		todas, online := []int64{0}, []int64{0}
		for _, x := range maquinasVis {
			todas = append(todas, x.ID)
			if x.Online {
				online = append(online, x.ID)
			}
		}
		if len(online) == 1 {
			idades, erros = todas, online
		} else {
			idades, erros = online, online
		}
	}

	var herdr Fonte
	maisNovo := func(a, b *string) *string {
		if a == nil || b != nil && *b > *a {
			return b
		}
		return a
	}
	for _, m := range idades {
		if c, ok := herdrLinhas[chaveHerdr(m)]; ok {
			herdr.ConsultadoEm, herdr.AtualizadoEm = maisNovo(herdr.ConsultadoEm, &c.ConsultadoEm), maisNovo(herdr.AtualizadoEm, c.ValorEm)
		}
	}
	for _, m := range erros {
		if c, ok := herdrLinhas[chaveHerdr(m)]; ok && herdr.Erro == nil {
			herdr.Erro = c.Erro
		}
	}
	out[FonteHerdr] = herdr

	sus, err := suspensoes(ctx, q, erros)
	if err != nil {
		return nil, err
	}
	nomes := make([]string, 0, len(sus))
	for n := range sus {
		nomes = append(nomes, n)
	}
	sort.Strings(nomes)
	for _, ferramenta := range nomes {
		e := sus[ferramenta]
		fonte := FonteDaFerramenta(ferramenta)
		if f := out[fonte]; f.Erro == nil {
			e.Mensagem = ferramenta + " suspenso: " + e.Mensagem
			f.Erro = &e
			out[fonte] = f
		}
	}
	return out, nil
}
