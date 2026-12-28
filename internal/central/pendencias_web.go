package central

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// OndaPendencia é a projeção leve de uma onda para a aba Pendências da web: traz apenas os
// metadados necessários para abas, cascata de filtros e contexto dos itens, sem carregar US
// completas, MRs, specs, Taiga, revisões, telemetria, mensagens nem Herdr.
type OndaPendencia struct {
	ID          int64
	Coordenador string
	Titulo      string
	Encerrada   bool
	Dono        *Usuario
	Maquina     *Maquina
	// Projetos são os slugs distintos das US desta onda (preenchido nas ondas abertas).
	Projetos []string
}

// PendenciasWeb é a leitura consolidada exclusiva da aba Pendências no servidor web, executada
// em uma única transação REPEATABLE READ com número constante de consultas SQL. Não cruza a API
// nem altera o contrato JSON do Snapshot.
type PendenciasWeb struct {
	Ondas             []OndaPendencia
	Projetos          []ProjetoTom
	PendenciasAbertas []Pendencia
	Fontes            map[string]Fonte
	Maquinas          []Maquina
}

const (
	AbaPendenciasAtuais    = "atuais"
	AbaPendenciasHistorico = "historico"
)

// FiltroPendenciasWeb descreve a aba, os filtros e a página pedidos pela tela /pendencias.
type FiltroPendenciasWeb struct {
	Aba     string
	Gerente bool
	Usuario string
	Projeto string
	Coord   string
	Onda    string
	Pagina  int
	Limite  int
}

// PaginaPendenciasWeb é o resultado consolidado e paginado de /pendencias (abas Atuais e
// Histórico), lido em uma única transação REPEATABLE READ com número constante de consultas SQL
// (COUNT(*) + LIMIT/OFFSET no Postgres e carga em lote do contexto apenas dos itens da página).
// É exclusivo do servidor web em processo e não cruza a API RPC.
type PaginaPendenciasWeb struct {
	Aba               string
	Usuario           string
	Projeto           string
	Coord             string
	Onda              string
	Normalizado       bool
	ResumoAbas        ResumoCabecalhoWeb
	OndasAbertas      []OndaPendencia
	ProjetosHistorico []string
	OndasContexto     []OndaPendencia
	ProjetosTom       []ProjetoTom
	Fontes            map[string]Fonte
	Itens             []Pendencia
	Total             int
	Pagina            int
	Paginas           int
}

// ParseOndaDigitos valida um número de onda composto exclusivamente por dígitos ASCII (> 0,
// cabendo em int64). Devolve o ID, sua forma canônica decimal, se precisou normalizar (ex.:
// zeros à esquerda) e se é válido.
func ParseOndaDigitos(s string) (id int64, canon string, normalizado bool, ok bool) {
	if s == "" {
		return 0, "", false, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, "", false, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 {
		return 0, "", false, false
	}
	canon = strconv.FormatInt(v, 10)
	return v, canon, canon != s, true
}

// PaginaPendenciasWeb carrega uma página da aba Atuais ou Histórico de /pendencias, com contagem
// total, filtros normalizados, opções de filtro, contexto de ondas dos itens em lote, resumo das
// abas superiores, máquinas e fontes, tudo numa única transação REPEATABLE READ.
func (s *Store) PaginaPendenciasWeb(ctx context.Context, f FiltroPendenciasWeb) (PaginaPendenciasWeb, error) {
	limite := f.Limite
	if limite < 1 {
		limite = 20
	}
	pagina := f.Pagina
	normalizado := false
	if pagina < 1 {
		pagina = 1
	}
	aba := f.Aba
	switch aba {
	case "", AbaPendenciasAtuais:
		aba = AbaPendenciasAtuais
	case AbaPendenciasHistorico:
	default:
		aba = AbaPendenciasAtuais
		normalizado = true
	}

	out := PaginaPendenciasWeb{
		Aba:               aba,
		Normalizado:       normalizado,
		OndasAbertas:      []OndaPendencia{},
		ProjetosHistorico: []string{},
		OndasContexto:     []OndaPendencia{},
		ProjetosTom:       []ProjetoTom{},
		Fontes:            map[string]Fonte{},
		Itens:             []Pendencia{},
		Pagina:            1,
		Paginas:           1,
	}

	err := s.ler(ctx, func(tx *tx) error {
		// 1. Máquinas visíveis (reaproveitadas no topo, nas ondas e no resumo de fontes).
		ms, err := s.maquinasVisiveis(ctx, tx)
		if err != nil {
			return err
		}
		maqPorID := make(map[int64]Maquina, len(ms))
		for _, m := range ms {
			maqPorID[m.ID] = m
		}

		filtroDonoPend, argsDonoPend := condicaoDono(ctx, "onda.dono_id")
		filtroMaqPend, argsMaqPend, err := condicaoMaquina(ctx, tx, "onda.maquina_id")
		if err != nil {
			return err
		}

		var whereBase strings.Builder
		argsBase := make([]any, 0, len(argsDonoPend)+len(argsMaqPend)+4)
		temFiltroAtuais := false

		if aba == AbaPendenciasAtuais {
			// 2a. Ondas abertas visíveis + seus projetos (servem à cascata e ao resumo de abas).
			ondasAb, err := s.carregarOndasPendencia(ctx, tx, maqPorID, true, nil)
			if err != nil {
				return err
			}
			out.OndasAbertas = ondasAb

			usuario, projeto, coord, onda, norm := normalizarCascataAtuais(ondasAb, f)
			out.Usuario, out.Projeto, out.Coord, out.Onda = usuario, projeto, coord, onda
			if norm {
				out.Normalizado = true
			}
			temFiltroAtuais = usuario != "" || projeto != "" || coord != "" || onda != ""

			whereBase.WriteString(`WHERE p.aberta AND p.respondida_em IS NULL`)
			whereBase.WriteString(filtroDonoPend)
			whereBase.WriteString(filtroMaqPend)
			argsBase = append(argsBase, argsDonoPend...)
			argsBase = append(argsBase, argsMaqPend...)
			if usuario != "" {
				whereBase.WriteString(` AND onda.dono_id = ?`)
				argsBase = append(argsBase, usuario)
			}
			if projeto != "" {
				whereBase.WriteString(` AND p.projeto = ?`)
				argsBase = append(argsBase, projeto)
			}
			if coord != "" {
				whereBase.WriteString(` AND onda.coordenador = ?`)
				argsBase = append(argsBase, coord)
			}
			if onda != "" {
				if ondaID, err := strconv.ParseInt(onda, 10, 64); err == nil && ondaID > 0 {
					whereBase.WriteString(` AND us.onda_id = ?`)
					argsBase = append(argsBase, ondaID)
				}
			}
		} else {
			// 2b. Aba Histórico: resumo de abas + projetos distintos com pendências visíveis.
			resumo, err := lerResumoAbasWeb(ctx, tx)
			if err != nil {
				return err
			}
			resumo.Maquinas = ms
			out.ResumoAbas = resumo

			if f.Usuario != "" || f.Coord != "" {
				out.Normalizado = true
			}
			argsProj := make([]any, 0, len(argsDonoPend)+len(argsMaqPend))
			argsProj = append(argsProj, argsDonoPend...)
			argsProj = append(argsProj, argsMaqPend...)
			pRows, err := tx.QueryContext(ctx,
				`SELECT DISTINCT p.projeto
				FROM pendencia p
				JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
				JOIN onda ON onda.id = us.onda_id
				WHERE 1=1`+filtroDonoPend+filtroMaqPend+`
				ORDER BY p.projeto`,
				argsProj...,
			)
			if err != nil {
				return err
			}
			projSet := map[string]bool{}
			for pRows.Next() {
				var proj string
				if err := pRows.Scan(&proj); err != nil {
					pRows.Close()
					return err
				}
				projSet[proj] = true
				out.ProjetosHistorico = append(out.ProjetosHistorico, proj)
			}
			if err := pRows.Close(); err != nil {
				return err
			}
			if err := pRows.Err(); err != nil {
				return err
			}

			projeto := f.Projeto
			if projeto != "" && !projSet[projeto] {
				projeto = ""
				out.Normalizado = true
			}
			out.Projeto = projeto

			var ondaID int64
			if f.Onda != "" {
				if id, canon, normOnda, ok := ParseOndaDigitos(f.Onda); ok {
					ondaID = id
					out.Onda = canon
					if normOnda {
						out.Normalizado = true
					}
				} else {
					out.Normalizado = true
				}
			}

			whereBase.WriteString(`WHERE 1=1`)
			whereBase.WriteString(filtroDonoPend)
			whereBase.WriteString(filtroMaqPend)
			argsBase = append(argsBase, argsDonoPend...)
			argsBase = append(argsBase, argsMaqPend...)
			if projeto != "" {
				whereBase.WriteString(` AND p.projeto = ?`)
				argsBase = append(argsBase, projeto)
			}
			if ondaID > 0 {
				whereBase.WriteString(` AND us.onda_id = ?`)
				argsBase = append(argsBase, ondaID)
			}
		}

		// 3. COUNT(*) filtrado e clamp da página dentro da mesma transação.
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*)
			FROM pendencia p
			JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
			JOIN onda ON onda.id = us.onda_id `+whereBase.String(),
			argsBase...,
		).Scan(&out.Total); err != nil {
			return err
		}
		out.Paginas = max((out.Total+limite-1)/limite, 1)
		if pagina > out.Paginas {
			pagina = out.Paginas
			out.Normalizado = true
		}
		out.Pagina = pagina

		// 4. Página de até `limite` itens (ORDER BY p.aberta_em DESC, p.id DESC LIMIT ? OFFSET ?).
		if out.Total > 0 {
			offset := (out.Pagina - 1) * limite
			argsItens := make([]any, 0, len(argsBase)+2)
			argsItens = append(argsItens, argsBase...)
			argsItens = append(argsItens, limite, offset)
			ps, err := carregarPendenciasEmLote(ctx, tx, whereBase.String()+` ORDER BY p.aberta_em DESC, p.id DESC LIMIT ? OFFSET ?`, argsItens...)
			if err != nil {
				return err
			}
			out.Itens = ps

			// 5. Contexto das ondas apenas dos itens da página (em lote, sem N+1).
			ondaIDs := idsUnicosOndasPend(ps)
			if aba == AbaPendenciasAtuais {
				jaCarregadas := make(map[int64]OndaPendencia, len(out.OndasAbertas))
				for _, o := range out.OndasAbertas {
					jaCarregadas[o.ID] = o
				}
				var faltantes []int64
				for _, id := range ondaIDs {
					if o, ok := jaCarregadas[id]; ok {
						out.OndasContexto = append(out.OndasContexto, o)
					} else {
						faltantes = append(faltantes, id)
					}
				}
				if len(faltantes) > 0 {
					extras, err := s.carregarOndasPendencia(ctx, tx, maqPorID, false, faltantes)
					if err != nil {
						return err
					}
					out.OndasContexto = append(out.OndasContexto, extras...)
				}
			} else if len(ondaIDs) > 0 {
				ondasCtx, err := s.carregarOndasPendencia(ctx, tx, maqPorID, false, ondaIDs)
				if err != nil {
					return err
				}
				out.OndasContexto = ondasCtx
			}
		}

		// 6. Tons de projeto, resumo de abas (em Atuais, derivado sem queries redundantes) e fontes.
		if out.ProjetosTom, err = carregarTons(ctx, tx); err != nil {
			return err
		}
		if aba == AbaPendenciasAtuais {
			totalPend := out.Total
			if temFiltroAtuais {
				argsGlob := make([]any, 0, len(argsDonoPend)+len(argsMaqPend))
				argsGlob = append(argsGlob, argsDonoPend...)
				argsGlob = append(argsGlob, argsMaqPend...)
				if err := tx.QueryRowContext(ctx,
					`SELECT COUNT(*) FROM pendencia p
					JOIN us ON us.projeto = p.projeto AND us.ref = p.ref
					JOIN onda ON onda.id = us.onda_id
					WHERE p.aberta AND p.respondida_em IS NULL`+filtroDonoPend+filtroMaqPend,
					argsGlob...,
				).Scan(&totalPend); err != nil {
					return err
				}
			}
			out.ResumoAbas = resumoAbasDeOndasAbertas(out.OndasAbertas, out.ProjetosTom, totalPend, ms)
		}
		out.Fontes, err = s.carregarFontesResumo(ctx, tx, ms)
		return err
	})
	return out, err
}

func resumoAbasDeOndasAbertas(ondas []OndaPendencia, tons []ProjetoTom, totalPend int, ms []Maquina) ResumoCabecalhoWeb {
	tomPorProj := make(map[string]int, len(tons))
	for _, t := range tons {
		tomPorProj[t.Projeto] = t.Indice
	}
	porProj := map[string]int{}
	totalOndas := 0
	for _, o := range ondas {
		if o.Encerrada {
			continue
		}
		totalOndas++
		vistos := map[string]bool{}
		for _, p := range o.Projetos {
			if !vistos[p] {
				vistos[p] = true
				porProj[p]++
			}
		}
	}
	projs := make([]ProjetoAbaWeb, 0, len(porProj))
	for p, n := range porProj {
		projs = append(projs, ProjetoAbaWeb{Projeto: p, Ondas: n, Indice: tomPorProj[p]})
	}
	sort.Slice(projs, func(i, j int) bool { return projs[i].Projeto < projs[j].Projeto })
	return ResumoCabecalhoWeb{
		TotalOndasAbertas: totalOndas,
		Projetos:          projs,
		PendenciasAbertas: totalPend,
		Maquinas:          ms,
	}
}

// carregarOndasPendencia carrega metadados leves de ondas (abertas visíveis e/ou um conjunto
// específico de IDs), preenchendo dono, máquina e (quando soAbertas) os projetos distintos de cada
// onda aberta.
func (s *Store) carregarOndasPendencia(ctx context.Context, tx *tx, maqPorID map[int64]Maquina, soAbertas bool, ids []int64) ([]OndaPendencia, error) {
	filtroDonoOnda, argsOnda := condicaoDono(ctx, "o.dono_id")
	filtroMaqOnda, argsMaqOnda, err := condicaoMaquina(ctx, tx, "o.maquina_id")
	if err != nil {
		return nil, err
	}
	var cond string
	argsQ := make([]any, 0, len(ids)+len(argsOnda)+len(argsMaqOnda))
	switch {
	case soAbertas && len(ids) > 0:
		cond = "(o.encerrada_em IS NULL OR o.id IN (" + placeholders(len(ids)) + "))"
		for _, id := range ids {
			argsQ = append(argsQ, id)
		}
	case soAbertas:
		cond = "o.encerrada_em IS NULL"
	case len(ids) > 0:
		cond = "o.id IN (" + placeholders(len(ids)) + ")"
		for _, id := range ids {
			argsQ = append(argsQ, id)
		}
	default:
		return []OndaPendencia{}, nil
	}
	argsQ = append(argsQ, argsOnda...)
	argsQ = append(argsQ, argsMaqOnda...)

	rows, err := tx.QueryContext(ctx, `SELECT o.id, o.coordenador, o.titulo, o.encerrada_em IS NOT NULL, u.id, u.nome, o.maquina_id
		FROM onda o
		LEFT JOIN usuario u ON u.id = o.dono_id
		WHERE `+cond+filtroDonoOnda+filtroMaqOnda+`
		ORDER BY o.id`, argsQ...)
	if err != nil {
		return nil, err
	}
	ondas := []OndaPendencia{}
	var faltantesIdx []int
	var faltantesMaqID []int64
	faltanteVisto := map[int64]bool{}
	var maqIDsFaltantes []int64
	temAberta := false
	for rows.Next() {
		var o OndaPendencia
		var donoID, donoNome *string
		var maqID *int64
		if err := rows.Scan(&o.ID, &o.Coordenador, &o.Titulo, &o.Encerrada, &donoID, &donoNome, &maqID); err != nil {
			rows.Close()
			return nil, err
		}
		if donoID != nil {
			o.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
		}
		if maqID != nil {
			if m, ok := maqPorID[*maqID]; ok {
				mc := m
				o.Maquina = &mc
			} else {
				faltantesIdx = append(faltantesIdx, len(ondas))
				faltantesMaqID = append(faltantesMaqID, *maqID)
				if !faltanteVisto[*maqID] {
					faltanteVisto[*maqID] = true
					maqIDsFaltantes = append(maqIDsFaltantes, *maqID)
				}
			}
		}
		if !o.Encerrada {
			temAberta = true
		}
		ondas = append(ondas, o)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(maqIDsFaltantes) > 0 {
		argsM := make([]any, len(maqIDsFaltantes))
		for i, id := range maqIDsFaltantes {
			argsM[i] = id
		}
		extras, err := s.carregarMaquinas(ctx, tx, `WHERE m.id IN (`+placeholders(len(maqIDsFaltantes))+`)`, argsM...)
		if err != nil {
			return nil, err
		}
		for _, m := range extras {
			maqPorID[m.ID] = m
		}
		for i, idx := range faltantesIdx {
			if m, ok := maqPorID[faltantesMaqID[i]]; ok {
				mc := m
				ondas[idx].Maquina = &mc
			}
		}
	}

	if soAbertas && temAberta {
		pRows, err := tx.QueryContext(ctx, `SELECT DISTINCT us.onda_id, us.projeto
			FROM us
			JOIN onda o ON o.id = us.onda_id
			WHERE o.encerrada_em IS NULL`+filtroDonoOnda+filtroMaqOnda+`
			ORDER BY us.onda_id, us.projeto`, append(argsOnda, argsMaqOnda...)...)
		if err != nil {
			return nil, err
		}
		projsPorOnda := map[int64][]string{}
		for pRows.Next() {
			var ondaID int64
			var proj string
			if err := pRows.Scan(&ondaID, &proj); err != nil {
				pRows.Close()
				return nil, err
			}
			projsPorOnda[ondaID] = append(projsPorOnda[ondaID], proj)
		}
		if err := pRows.Close(); err != nil {
			return nil, err
		}
		if err := pRows.Err(); err != nil {
			return nil, err
		}
		for i := range ondas {
			if !ondas[i].Encerrada {
				ondas[i].Projetos = projsPorOnda[ondas[i].ID]
			}
		}
	}
	return ondas, nil
}

// normalizarCascataAtuais aplica exatamente a mesma regra de cascata (usuário → projeto →
// coordenador → onda) sobre as ondas abertas visíveis antes de montar a cláusula SQL.
func normalizarCascataAtuais(ondas []OndaPendencia, f FiltroPendenciasWeb) (usuario, projeto, coord, onda string, normalizado bool) {
	usuario, projeto, coord, onda = f.Usuario, f.Projeto, f.Coord, f.Onda
	switch {
	case usuario == "":
	case !f.Gerente:
		usuario, normalizado = "", true
	default:
		achou := false
		for _, o := range ondas {
			if !o.Encerrada && o.Dono != nil && o.Dono.ID == usuario {
				achou = true
				break
			}
		}
		if !achou {
			return "", "", "", "", true
		}
	}

	var filtradas []OndaPendencia
	for _, o := range ondas {
		if o.Encerrada {
			continue
		}
		if usuario != "" && (o.Dono == nil || o.Dono.ID != usuario) {
			continue
		}
		filtradas = append(filtradas, o)
	}

	temProj := func(o OndaPendencia, p string) bool {
		for _, op := range o.Projetos {
			if op == p {
				return true
			}
		}
		return false
	}

	if projeto != "" {
		ok := false
		for _, o := range filtradas {
			if temProj(o, projeto) {
				ok = true
				break
			}
		}
		if !ok {
			projeto, coord, onda, normalizado = "", "", "", true
		}
	}

	if coord != "" {
		ok := false
		for _, o := range filtradas {
			if (projeto == "" || temProj(o, projeto)) && o.Coordenador == coord {
				ok = true
				break
			}
		}
		if !ok {
			coord, onda, normalizado = "", "", true
		}
	}

	if onda != "" {
		ok := false
		for _, o := range filtradas {
			if (projeto == "" || temProj(o, projeto)) && (coord == "" || o.Coordenador == coord) && strconv.FormatInt(o.ID, 10) == onda {
				ok = true
				break
			}
		}
		if !ok {
			onda, normalizado = "", true
		}
	}

	return usuario, projeto, coord, onda, normalizado
}

// PendenciasWeb lê os dados necessários para a aba Pendências (lista, filtros em cascata, abas,
// contexto de ondas abertas e encerradas referenciadas, máquinas e idade das fontes) numa única
// transação de leitura, sem consultas por US, por onda encerrada ou por lote.
func (s *Store) PendenciasWeb(ctx context.Context) (PendenciasWeb, error) {
	pw := PendenciasWeb{
		Ondas:             []OndaPendencia{},
		Projetos:          []ProjetoTom{},
		PendenciasAbertas: []Pendencia{},
		Fontes:            map[string]Fonte{},
		Maquinas:          []Maquina{},
	}
	err := s.ler(ctx, func(tx *tx) error {
		// 1. Pendências abertas visíveis (1 consulta + no máximo 1 consulta em lote para itens).
		filtroDonoPend, argsPend := condicaoDono(ctx, "onda.dono_id")
		filtroMaqPend, argsMaqPend, err := condicaoMaquina(ctx, tx, "onda.maquina_id")
		if err != nil {
			return err
		}
		ps, err := carregarPendenciasEmLote(ctx, tx, `WHERE p.aberta`+filtroDonoPend+filtroMaqPend+` ORDER BY p.aberta_em, p.id`, append(argsPend, argsMaqPend...)...)
		if err != nil {
			return err
		}
		pw.PendenciasAbertas = ps

		// 2. Máquinas visíveis (reaproveitadas no topo, nas ondas e no resumo de fontes).
		ms, err := s.maquinasVisiveis(ctx, tx)
		if err != nil {
			return err
		}
		pw.Maquinas = ms
		maqPorID := make(map[int64]Maquina, len(ms))
		for _, m := range ms {
			maqPorID[m.ID] = m
		}

		// 3. Cabeçalho das ondas abertas visíveis + ondas encerradas referenciadas pelas pendências abertas.
		filtroDonoOnda, argsOnda := condicaoDono(ctx, "o.dono_id")
		filtroMaqOnda, argsMaqOnda, err := condicaoMaquina(ctx, tx, "o.maquina_id")
		if err != nil {
			return err
		}
		ondaIDsPend := idsUnicosOndasPend(ps)
		condOnda := "o.encerrada_em IS NULL"
		argsQ := make([]any, 0, len(ondaIDsPend)+len(argsOnda)+len(argsMaqOnda))
		if len(ondaIDsPend) > 0 {
			condOnda = "(o.encerrada_em IS NULL OR o.id IN (" + placeholders(len(ondaIDsPend)) + "))"
			for _, id := range ondaIDsPend {
				argsQ = append(argsQ, id)
			}
		}
		argsQ = append(argsQ, argsOnda...)
		argsQ = append(argsQ, argsMaqOnda...)

		rows, err := tx.QueryContext(ctx, `SELECT o.id, o.coordenador, o.titulo, o.encerrada_em IS NOT NULL, u.id, u.nome, o.maquina_id
			FROM onda o
			LEFT JOIN usuario u ON u.id = o.dono_id
			WHERE `+condOnda+filtroDonoOnda+filtroMaqOnda+`
			ORDER BY o.id`, argsQ...)
		if err != nil {
			return err
		}
		ondas := []OndaPendencia{}
		var faltantesIdx []int
		var faltantesMaqID []int64
		faltanteVisto := map[int64]bool{}
		var maqIDsFaltantes []int64
		temAberta := false
		for rows.Next() {
			var o OndaPendencia
			var donoID, donoNome *string
			var maqID *int64
			if err := rows.Scan(&o.ID, &o.Coordenador, &o.Titulo, &o.Encerrada, &donoID, &donoNome, &maqID); err != nil {
				rows.Close()
				return err
			}
			if donoID != nil {
				o.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
			}
			if maqID != nil {
				if m, ok := maqPorID[*maqID]; ok {
					mc := m
					o.Maquina = &mc
				} else {
					faltantesIdx = append(faltantesIdx, len(ondas))
					faltantesMaqID = append(faltantesMaqID, *maqID)
					if !faltanteVisto[*maqID] {
						faltanteVisto[*maqID] = true
						maqIDsFaltantes = append(maqIDsFaltantes, *maqID)
					}
				}
			}
			if !o.Encerrada {
				temAberta = true
			}
			ondas = append(ondas, o)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// Caso raro/legado: onda visível cuja máquina não veio em maquinasVisiveis.
		if len(maqIDsFaltantes) > 0 {
			argsM := make([]any, len(maqIDsFaltantes))
			for i, id := range maqIDsFaltantes {
				argsM[i] = id
			}
			extras, err := s.carregarMaquinas(ctx, tx, `WHERE m.id IN (`+placeholders(len(maqIDsFaltantes))+`)`, argsM...)
			if err != nil {
				return err
			}
			for _, m := range extras {
				maqPorID[m.ID] = m
			}
			for i, idx := range faltantesIdx {
				if m, ok := maqPorID[faltantesMaqID[i]]; ok {
					mc := m
					ondas[idx].Maquina = &mc
				}
			}
		}

		// 4. Projetos distintos por onda aberta (usados nas abas e na cascata de filtros).
		if temAberta {
			pRows, err := tx.QueryContext(ctx, `SELECT DISTINCT us.onda_id, us.projeto
				FROM us
				JOIN onda o ON o.id = us.onda_id
				WHERE o.encerrada_em IS NULL`+filtroDonoOnda+filtroMaqOnda+`
				ORDER BY us.onda_id, us.projeto`, append(argsOnda, argsMaqOnda...)...)
			if err != nil {
				return err
			}
			projsPorOnda := map[int64][]string{}
			for pRows.Next() {
				var ondaID int64
				var proj string
				if err := pRows.Scan(&ondaID, &proj); err != nil {
					pRows.Close()
					return err
				}
				projsPorOnda[ondaID] = append(projsPorOnda[ondaID], proj)
			}
			if err := pRows.Close(); err != nil {
				return err
			}
			if err := pRows.Err(); err != nil {
				return err
			}
			for i := range ondas {
				if !ondas[i].Encerrada {
					ondas[i].Projetos = projsPorOnda[ondas[i].ID]
				}
			}
		}
		pw.Ondas = ondas

		// 5. Tons de projeto.
		if pw.Projetos, err = carregarTons(ctx, tx); err != nil {
			return err
		}

		// 6. Resumo das fontes reaproveitando ms e sem transferir o blob JSON do Herdr.
		pw.Fontes, err = s.carregarFontesResumo(ctx, tx, ms)
		return err
	})
	return pw, err
}

func idsUnicosOndasPend(ps []Pendencia) []int64 {
	if len(ps) == 0 {
		return nil
	}
	visto := make(map[int64]bool, len(ps))
	var ids []int64
	for _, p := range ps {
		if p.OndaID > 0 && !visto[p.OndaID] {
			visto[p.OndaID] = true
			ids = append(ids, p.OndaID)
		}
	}
	return ids
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	if n == 1 {
		return "?"
	}
	return strings.Repeat("?, ", n-1) + "?"
}

// carregarPendenciasEmLote lê pendências sem detalhe e, quando houver pendências de lote,
// carrega todos os itens em uma única consulta batch (sem N+1 por lote).
func carregarPendenciasEmLote(ctx context.Context, q querier, clause string, args ...any) ([]Pendencia, error) {
	colsLote := "FALSE, NULL, NULL, NULL, NULL"
	comLote := temColunaPendLote(ctx, q)
	if comLote {
		colsLote = "p.eh_lote, p.lote_pr_url, p.lote_ciclo, p.lote_rodada, p.encerramento_admin_motivo"
	}
	rows, err := q.QueryContext(ctx, `SELECT p.projeto, p.ref, p.numero, p.tipo, p.texto, p.pane_origem, p.aberta, p.resposta, p.aberta_em, p.resolvida_em, us.onda_id, onda.coordenador,
		p.detalhe IS NOT NULL, NULL, p.opcoes, p.slug, p.arquivo, p.autor, p.resposta_opcao, p.respondida_em, p.respondida_por, p.avisada_em, p.resposta_versao, p.arquivo_alterado IS NOT NULL, p.aviso_falhou_em IS NOT NULL, p.sha_validacao, usuario.nome,
		`+colsLote+`
		FROM pendencia p JOIN us ON us.projeto = p.projeto AND us.ref = p.ref JOIN onda ON onda.id = us.onda_id LEFT JOIN usuario ON usuario.id = p.respondida_por `+clause, args...)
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
		var lotePR *string
		var loteCiclo, loteRodada *int
		if err := rows.Scan(&u.Projeto, &u.Ref, &p.Numero, &p.Tipo, &p.Texto, &p.PaneOrigem, &p.Aberta, &p.Resposta, &p.AbertaEm, &p.ResolvidaEm, &p.OndaID, &p.Coordenador,
			&p.TemDetalhe, &p.Detalhe, &opcoes, &p.Slug, &p.Arquivo, &p.Autor, &p.RespostaOpcao, &p.RespondidaEm, &p.RespondidaPor, &p.AvisadaEm, &p.RespostaVersao, &p.ArquivoAlterado, &falhou, &p.SHAValidacao, &p.RespondidaPorNome,
			&p.EhLote, &lotePR, &loteCiclo, &loteRodada, &p.EncerramentoAdminMotivo); err != nil {
			return nil, err
		}
		if p.EhLote && lotePR != nil && loteCiclo != nil && loteRodada != nil {
			p.Lote = &LotePendencia{PRURL: *lotePR, Ciclo: *loteCiclo, Rodada: *loteRodada}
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if comLote {
		if err := carregarItensPendenciasBatch(ctx, q, ps); err != nil {
			return nil, err
		}
	}
	return ps, nil
}

type chavePendLote struct {
	projeto string
	ref     int
	numero  int
}

func carregarItensPendenciasBatch(ctx context.Context, q querier, ps []Pendencia) error {
	indices := map[chavePendLote]int{}
	var tuplas []string
	var args []any
	for i := range ps {
		if !ps[i].EhLote {
			continue
		}
		us := ps[i].RefUS()
		k := chavePendLote{projeto: us.Projeto, ref: us.Ref, numero: ps[i].Numero}
		indices[k] = i
		ps[i].Itens = []ItemPendencia{}
		tuplas = append(tuplas, "(?, ?, ?)")
		args = append(args, us.Projeto, us.Ref, ps[i].Numero)
	}
	if len(indices) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT projeto, ref, pendencia_numero, item_codigo, ordem, titulo, classe_causa, escalada_codigo, efeito, recomendacao, opcoes,
		resposta_opcao, resposta_texto, respondida_em, respondida_por, resposta_versao, avisada_versao, consumida_em, consumida_versao, divergencia_pos_consumo
		FROM pendencia_item
		WHERE (projeto, ref, pendencia_numero) IN (`+strings.Join(tuplas, ", ")+`)
		ORDER BY projeto, ref, pendencia_numero, ordem, id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k chavePendLote
		var it ItemPendencia
		var opJSON string
		if err := rows.Scan(&k.projeto, &k.ref, &k.numero, &it.Codigo, &it.Ordem, &it.Titulo, &it.ClasseCausa, &it.EscaladaCodigo, &it.Efeito, &it.Recomendacao, &opJSON,
			&it.RespostaOpcao, &it.RespostaTexto, &it.RespondidaEm, &it.RespondidaPor, &it.RespostaVersao, &it.AvisadaVersao, &it.ConsumidaEm, &it.ConsumidaVersao, &it.DivergenciaPosConsumo); err != nil {
			return err
		}
		it.Opcoes = decodificarOpcoes(&opJSON)
		if idx, ok := indices[k]; ok {
			ps[idx].Itens = append(ps[idx].Itens, it)
		}
	}
	return rows.Err()
}

// carregarFontesResumo equivale a carregarFontes, reaproveitando as máquinas visíveis já lidas e
// omitindo a coluna valor (blob JSON) do cache do Herdr.
func (s *Store) carregarFontesResumo(ctx context.Context, q querier, ms []Maquina) (map[string]Fonte, error) {
	out := map[string]Fonte{
		FonteMR:    {},
		FonteTaiga: {},
	}
	rows, err := q.QueryContext(ctx, `SELECT fonte, max(consultado_em), max(valor_em) FROM cache WHERE fonte IN (?, ?) GROUP BY fonte`, FonteMR, FonteTaiga)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var fonte string
		var consultado, atualizado *string
		if err := rows.Scan(&fonte, &consultado, &atualizado); err != nil {
			rows.Close()
			return nil, err
		}
		out[fonte] = Fonte{ConsultadoEm: consultado, AtualizadoEm: atualizado}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	idades, erros, err := maquinasDoResumoComLista(ctx, q, ms)
	if err != nil {
		return nil, err
	}
	cs, err := lerCacheMeta(ctx, q, FonteHerdr)
	if err != nil {
		return nil, err
	}
	var herdr Fonte
	maisNovo := func(a, b *string) *string {
		if a == nil || b != nil && *b > *a {
			return b
		}
		return a
	}
	for _, m := range idades {
		if c, ok := cs[chaveHerdr(m)]; ok {
			herdr.ConsultadoEm, herdr.AtualizadoEm = maisNovo(herdr.ConsultadoEm, &c.ConsultadoEm), maisNovo(herdr.AtualizadoEm, c.ValorEm)
		}
	}
	for _, m := range erros {
		if c, ok := cs[chaveHerdr(m)]; ok && herdr.Erro == nil {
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

func maquinasDoResumoComLista(ctx context.Context, q querier, ms []Maquina) (idades, erros []int64, err error) {
	m, err := maquinaLida(ctx, q)
	if err != nil || m != 0 {
		return []int64{m}, []int64{m}, err
	}
	todas, online := []int64{0}, []int64{0}
	for _, x := range ms {
		todas = append(todas, x.ID)
		if x.Online {
			online = append(online, x.ID)
		}
	}
	if len(online) == 1 {
		return todas, online, nil
	}
	return online, online, nil
}

func lerCacheMeta(ctx context.Context, q querier, fonte string) (map[string]Cache, error) {
	rows, err := q.QueryContext(ctx, `SELECT chave, valor_em, consultado_em, erro_codigo, erro_mensagem, erro_em FROM cache WHERE fonte = ?`, fonte)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Cache{}
	for rows.Next() {
		var c Cache
		var codigo, mensagem, em *string
		if err := rows.Scan(&c.Chave, &c.ValorEm, &c.ConsultadoEm, &codigo, &mensagem, &em); err != nil {
			return nil, err
		}
		c.Erro = erroDe(codigo, mensagem, em)
		out[c.Chave] = c
	}
	return out, rows.Err()
}
