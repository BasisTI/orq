package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Fontes dos enriquecedores, na ordem em que aparecem no snapshot.
const (
	FonteHerdr = "herdr"
	FonteMR    = "mr"
	FonteTaiga = "taiga"
)

// Fontes lista as fontes conhecidas.
var Fontes = []string{FonteHerdr, FonteMR, FonteTaiga}

// Erro é a última falha de uma consulta: código estável, mensagem da ferramenta e quando foi.
type Erro struct {
	Codigo   string `json:"codigo"`
	Mensagem string `json:"mensagem"`
	Em       string `json:"em"`
}

// Cache é uma linha do cache de uma fonte: o último valor bom (Valor nil se nunca houve) e,
// quando a última consulta falhou, o erro dela.
type Cache struct {
	Chave        string
	Valor        json.RawMessage
	ValorEm      *string
	ConsultadoEm string
	Erro         *Erro
}

// SessaoHerdr é o valor em cache do Herdr (legado ou herdr-core): os panes/terminais e
// workspaces que existiam na consulta. Nunca carrega argv, telas ou ambiente bruto (A4).
type SessaoHerdr struct {
	Runtime      string                    `json:"runtime,omitempty"`
	CanalRuntime string                    `json:"canal_runtime,omitempty"`
	CoreID       string                    `json:"core_id,omitempty"`
	Panes        map[string]PaneHerdr      `json:"panes"`
	Workspaces   map[string]WorkspaceHerdr `json:"workspaces"`
	Tabs         map[string]TabHerdr       `json:"tabs,omitempty"`
}

// PaneHerdr é o que o orq guarda de um pane ou terminal herdr-core. Status é o agent_status do
// Herdr (ou o status OSC 7501 normalizado no herdr-core; unknown num pane sem agente).
type PaneHerdr struct {
	Status string `json:"status"`
	Agente string `json:"agente,omitempty"`
	Nome   string `json:"nome,omitempty"`
	// Rotulo é o rótulo do pane no Herdr (`herdr pane rename`), distinto do nome do agente.
	Rotulo      string            `json:"rotulo,omitempty"`
	WorkspaceID string            `json:"workspace_id"`
	TabID       string            `json:"tab_id,omitempty"`
	Tokens      map[string]string `json:"tokens,omitempty"`
	// Campos de observação segura do herdr-core (sem argv, tela ou env bruto).
	PID        int64             `json:"pid,omitempty"`
	CreatedMs  int64             `json:"created_ms,omitempty"`
	State      string            `json:"state,omitempty"`  // live | finished
	Reason     string            `json:"reason,omitempty"` // spawn_pending | exited | killed | holder_lost ...
	Foreground string            `json:"foreground,omitempty"`
	Reported   bool              `json:"reported,omitempty"`
	Turn       int64             `json:"turn,omitempty"`
	Keep       bool              `json:"keep,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	// Cwd e CwdPrimeiroPlano são os diretórios do pane no Herdr. Só a limpeza lê (na consulta
	// ao vivo); ficam fora do JSON do cache e do snapshot.
	Cwd              string `json:"-"`
	CwdPrimeiroPlano string `json:"-"`
}

// WorkspaceHerdr é o que o orq guarda de um workspace.
type WorkspaceHerdr struct {
	Rotulo string            `json:"rotulo,omitempty"`
	Tokens map[string]string `json:"tokens,omitempty"`
}

// TabHerdr é o que o orq guarda de uma tab.
type TabHerdr struct {
	Rotulo string `json:"rotulo,omitempty"`
}

// Referencia diz onde achar o pane, do jeito que a pessoa lê: `<workspace>/<pane>`, ou
// `<workspace>/<tab>` quando o pane não tem nome, com o id entre parênteses, nunca sozinho. O
// nome do pane é o rótulo (herdr pane rename) ou, sem ele, o nome do agente. Falta de nome em
// algum nível não inventa nada: sai o que o Herdr sabe e, no fim, o id.
func (s SessaoHerdr) Referencia(id string) string {
	p, ok := s.Panes[id]
	if !ok {
		return id
	}
	ws := s.Workspaces[p.WorkspaceID].Rotulo
	nome := p.Rotulo
	if nome == "" {
		nome = p.Nome
	}
	if nome == "" {
		nome = s.Tabs[p.TabID].Rotulo
	}
	var partes []string
	if ws != "" {
		partes = append(partes, ws)
	}
	if nome != "" {
		partes = append(partes, nome)
	}
	if len(partes) == 0 {
		return id
	}
	return strings.Join(partes, "/") + " (" + id + ")"
}

// ValorMR é o valor em cache de uma MR.
type ValorMR struct {
	Estado string `json:"estado"`
	WebURL string `json:"web_url,omitempty"`
	// SHA é o commit de cabeça observado da MR/PR (opcional; permite detectar troca de SHA
	// inclusive em Draft sem pipeline).
	SHA string `json:"sha,omitempty"`
	// Pipeline (sucesso|falhou|rodando|pendente|sem) e Aprovacao (aprovada|pendente|nao_exigida)
	// ficam vazios quando a forja não os deu: o snapshot os traz como nulos (desconhecidos).
	Pipeline  string `json:"pipeline,omitempty"`
	Aprovacao string `json:"aprovacao,omitempty"`
	// SituacaoEm é quando Pipeline e Aprovacao foram lidos da forja pela última vez.
	// SituacaoErro é a falha da consulta extra (GitHub) que não conseguiu renová-los: o estado da
	// MR foi gravado, os dois campos são os de SituacaoEm. GravarMR preenche os dois.
	SituacaoEm   string `json:"situacao_em,omitempty"`
	SituacaoErro *Erro  `json:"situacao_erro,omitempty"`
}

// ValorTaiga é o valor em cache de uma US no Taiga.
type ValorTaiga struct {
	Titulo string `json:"titulo"`
	Status string `json:"status"`
	URL    string `json:"url"`
	// Fechada é o is_closed do status no board: a US concluída. A limpeza só fecha pane de US
	// fechada, e lê o valor ao vivo, não do cache.
	Fechada bool `json:"fechada,omitempty"`
	// Epicos são os épicos a que a US está ligada (vêm no mesmo `story get`, sem consulta extra).
	Epicos []EpicoTaiga `json:"epicos,omitempty"`
}

// EpicoTaiga é um épico do Taiga: o número, o título e o link.
type EpicoTaiga struct {
	Ref    int    `json:"ref"`
	Titulo string `json:"titulo"`
	URL    string `json:"url"`
}

// LerCache devolve as linhas de cache da fonte, por chave.
func (s *Store) LerCache(ctx context.Context, fonte string) (map[string]Cache, error) {
	out := map[string]Cache{}
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		if out, err = lerCache(ctx, tx, fonte); err != nil {
			return err
		}
		if _, quem := UsuarioDoContexto(ctx); fonte == FonteHerdr && quem {
			m, err := maquinaLida(ctx, tx)
			if err != nil {
				return err
			}
			filtrado := map[string]Cache{}
			if c, ok := out[chaveHerdr(m)]; ok {
				c.Chave = ""
				filtrado[""] = c
			}
			// B7: devolve também as sessões particionadas da própria máquina (isoladas por máquina).
			prefixo := "sessao:" + strconv.FormatInt(m, 10) + ":"
			for k, c := range out {
				if resto, ok := strings.CutPrefix(k, prefixo); ok {
					ch := "sessao:" + resto
					c.Chave = ch
					filtrado[ch] = c
				}
			}
			out = filtrado
		}
		if err := recortarCache(ctx, tx, fonte, out); err != nil {
			return err
		}
		if fonte == FonteMR {
			for k, c := range out {
				if len(c.Valor) == 0 {
					continue
				}
				if vm, ok := s.lerValorMRCache(c.Valor); ok {
					if b, err := json.Marshal(vm.ValorMR); err == nil {
						c.Valor = json.RawMessage(b)
						out[k] = c
					}
				}
			}
		}
		return nil
	})
	return out, err
}

func lerCache(ctx context.Context, q querier, fonte string) (map[string]Cache, error) {
	rows, err := q.QueryContext(ctx, `SELECT chave, valor, valor_em, consultado_em, erro_codigo, erro_mensagem, erro_em FROM cache WHERE fonte = ?`, fonte)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Cache{}
	for rows.Next() {
		var c Cache
		var valor, codigo, mensagem, em *string
		if err := rows.Scan(&c.Chave, &valor, &c.ValorEm, &c.ConsultadoEm, &codigo, &mensagem, &em); err != nil {
			return nil, err
		}
		if valor != nil {
			c.Valor = json.RawMessage(*valor)
		}
		c.Erro = erroDe(codigo, mensagem, em)
		out[c.Chave] = c
	}
	return out, rows.Err()
}

func erroDe(codigo, mensagem, em *string) *Erro {
	if codigo == nil {
		return nil
	}
	e := &Erro{Codigo: *codigo}
	if mensagem != nil {
		e.Mensagem = *mensagem
	}
	if em != nil {
		e.Em = *em
	}
	return e
}

// recortarCache tira do cache de MRs e do Taiga o que é de ondas que quem pede não vê. O do Herdr
// é o estado dos panes, não de uma onda.
func recortarCache(ctx context.Context, q querier, fonte string, c map[string]Cache) error {
	dono, restrito := recorte(ctx)
	if !restrito || (fonte != FonteMR && fonte != FonteTaiga) {
		return nil
	}
	consulta := `SELECT mr.url FROM mr JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref JOIN onda ON onda.id = us.onda_id WHERE onda.dono_id = ?`
	if fonte == FonteTaiga {
		consulta = `SELECT us.projeto || '/' || us.ref FROM us JOIN onda ON onda.id = us.onda_id WHERE onda.dono_id = ?`
	}
	rows, err := q.QueryContext(ctx, consulta, dono)
	if err != nil {
		return err
	}
	defer rows.Close()
	visiveis := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return err
		}
		visiveis[k] = true
	}
	for k := range c {
		if !visiveis[k] {
			delete(c, k)
		}
	}
	return rows.Err()
}

// autorizarCache recusa a gravação do que não é de quem pede: a MR ou, no Taiga, a US
// ("projeto/ref"). O Gerente, que vê a onda alheia, recebe somente_comunicacao; o Desenvolvedor,
// nao_encontrado, o mesmo da chave que não está em onda nenhuma, para não revelar a diferença. A
// chave ligada também a uma onda própria se grava. O cache do Herdr é o estado dos panes.
func autorizarCache(ctx context.Context, q querier, fonte, chave string) error {
	u, ok := UsuarioDoContexto(ctx)
	if !ok || (fonte != FonteMR && fonte != FonteTaiga) {
		return nil
	}
	consulta, alvo := `SELECT COUNT(*), COUNT(*) FILTER (WHERE onda.dono_id = ?) FROM mr JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref JOIN onda ON onda.id = us.onda_id WHERE mr.url = ?`, "a MR "+chave
	if fonte == FonteTaiga {
		consulta, alvo = `SELECT COUNT(*), COUNT(*) FILTER (WHERE onda.dono_id = ?) FROM us JOIN onda ON onda.id = us.onda_id WHERE us.projeto || '/' || us.ref = ?`, "a US "+chave
	}
	var total, minhas int
	if err := q.QueryRowContext(ctx, consulta, u.ID, chave).Scan(&total, &minhas); err != nil {
		return err
	}
	switch {
	case minhas > 0 || u.Gerente && total == 0:
		return nil
	case u.Gerente:
		return somenteComunicacao(alvo)
	}
	return naoEncontrado(alvo+" não está em nenhuma onda", "")
}

// GravarCache registra uma consulta. Com erro, o valor anterior fica (é o último valor bom);
// sem erro, valor substitui o anterior e o erro some. Cache não é estado da Central e não gera
// evento.
func (s *Store) GravarCache(ctx context.Context, fonte, chave string, valor any, erro *Erro) error {
	return s.escrever(ctx, func(tx *tx) error {
		if err := autorizarCache(ctx, tx, fonte, chave); err != nil {
			return err
		}
		// A sessão do Herdr (ou herdr-core) é particionada por (maquina_id, dominio_sessao):
		// quem a grava é a própria máquina.
		if fonte == FonteHerdr {
			if strings.HasPrefix(chave, "sessao:") {
				partes := strings.SplitN(strings.TrimPrefix(chave, "sessao:"), ":", 3)
				if len(partes) != 3 {
					return uso("chave de sessão de cache inválida", "use sessao:<runtime>:<canal>:<core_id>")
				}
				rt, err := NormalizarRuntime(partes[0])
				if err != nil || rt == "" {
					return uso("runtime inválido na chave de cache", "")
				}
				if rt == RuntimeHerdrCore {
					if err := exigirAPIDesktop(ctx, "GravarCache"); err != nil {
						return err
					}
				}
				m := int64(0)
				if _, quem := UsuarioDoContexto(ctx); quem {
					m, err = s.maquinaID(ctx, tx)
					if err != nil {
						return err
					}
				}
				chave = ChaveCacheSessao(m, rt, partes[1], partes[2])
			} else if _, quem := UsuarioDoContexto(ctx); quem {
				if chave != "" {
					return uso("a sessão do Herdr não tem chave", "")
				}
				m, err := s.maquinaID(ctx, tx)
				if err != nil {
					return err
				}
				chave = chaveHerdr(m)
			}
			if erro == nil && valor != nil {
				limpo, err := validarESanitizarSessaoCache(valor)
				if err != nil {
					return err
				}
				valor = limpo
			}
		}
		return s.gravarCache(ctx, tx, fonte, chave, valor, erro)
	})
}

// validarESanitizarSessaoCache garante que o cache da fonte herdr nunca armazene endereços
// remotos alheios (machine/t7) nem rótulos com segredos/argv/telas/env (A4).
func validarESanitizarSessaoCache(valor any) (any, error) {
	b, err := json.Marshal(valor)
	if err != nil {
		return nil, err
	}
	var s SessaoHerdr
	if err := json.Unmarshal(b, &s); err != nil {
		return valor, nil
	}
	for id, p := range s.Panes {
		if strings.Contains(id, "/") {
			return nil, uso("endereço remoto alheio não permitido no cache local: "+id, "filtre apenas terminais locais da máquina da onda")
		}
		if len(p.Labels) > 0 {
			filtrados := make(map[string]string, len(p.Labels))
			for k, v := range p.Labels {
				kl := strings.ToLower(k)
				if strings.Contains(kl, "token") || strings.Contains(kl, "secret") || strings.Contains(kl, "password") || strings.Contains(kl, "env") || strings.Contains(kl, "argv") {
					continue
				}
				filtrados[k] = v
			}
			p.Labels = filtrados
		}
		p.Cwd = ""
		p.CwdPrimeiroPlano = ""
		s.Panes[id] = p
	}
	return s, nil
}

func (s *Store) gravarCache(ctx context.Context, tx *tx, fonte, chave string, valor any, erro *Erro) error {
	agora := s.agora()
	if erro != nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO cache (fonte, chave, consultado_em, erro_codigo, erro_mensagem, erro_em) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (fonte, chave) DO UPDATE SET consultado_em = excluded.consultado_em,
			  erro_codigo = excluded.erro_codigo, erro_mensagem = excluded.erro_mensagem, erro_em = excluded.erro_em`,
			fonte, chave, agora, erro.Codigo, limitar(erro.Mensagem, 500), agora)
		return err
	}
	b, err := json.Marshal(valor)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cache (fonte, chave, valor, valor_em, consultado_em) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (fonte, chave) DO UPDATE SET valor = excluded.valor, valor_em = excluded.valor_em,
		  consultado_em = excluded.consultado_em, erro_codigo = NULL, erro_mensagem = NULL, erro_em = NULL`,
		fonte, chave, string(b), agora, agora)
	return err
}

// valorMRCache é a forma persistida de ValorMR na coluna cache.valor, registrando qual dono
// observou o valor sem alterar o contrato ValorMR que cruza a API.
type valorMRCache struct {
	ValorMR
	DonoID string `json:"dono_id,omitempty"`
	// SHAEm preserva a idade da cabeça quando só o estado foi atualizado.
	SHAEm string `json:"sha_em,omitempty"`
}

// lerValorMRCache não atribui a uma cabeça herdada a data mais recente do estado.
// GravarMR lê o histórico bruto para comparar a próxima cabeça observada.
func (s *Store) lerValorMRCache(raw []byte) (valorMRCache, bool) {
	var v valorMRCache
	if json.Unmarshal(raw, &v) != nil {
		return v, false
	}
	if v.SHAEm != "" && !recenteVigilancia(s.Now(), v.SHAEm, PrazoVencido[FonteMR]) {
		v.SHA = ""
	}
	return v, true
}

// GravarMR registra a consulta de uma MR e, sem erro, passa o estado para as linhas da MR. A
// mudança de estado é da Central: cada US com a MR ganha um evento mr.estado.
//
// Uma vez que o merge da MR foi confirmado (no cache ou em algum vínculo), uma consulta atrasada
// com estado não mesclado não regride o cache nem os vínculos; novos vínculos da mesma URL ainda
// são preenchidos com "mesclada". Uma MR "fechada" pode ser reaberta normalmente.
func (s *Store) GravarMR(ctx context.Context, url string, valor ValorMR, erro *Erro) error {
	return s.escrever(ctx, func(tx *tx) error {
		// O estado de uma MR é estado da onda: quem não a tem não o muda.
		if err := autorizarCache(ctx, tx, FonteMR, url); err != nil {
			return err
		}
		if erro != nil {
			return s.gravarCache(ctx, tx, FonteMR, url, nil, erro)
		}
		var ant, antEm *string
		err := tx.QueryRowContext(ctx, `SELECT valor, valor_em FROM cache WHERE fonte = ? AND chave = ?`, FonteMR, url).Scan(&ant, &antEm)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var vAnt valorMRCache
		temAnt := ant != nil && json.Unmarshal([]byte(*ant), &vAnt) == nil
		filtroDono, argsDono := condicaoDono(soProprias(ctx), "onda.dono_id")

		// Proteção atômica contra consulta atrasada: um merge confirmado não regride.
		cacheJaMesclada := temAnt && vAnt.Estado == "mesclada"
		jaMesclada := cacheJaMesclada
		if !jaMesclada && valor.Estado != "mesclada" {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mr
				JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref JOIN onda ON onda.id = us.onda_id
				WHERE mr.url = ? AND mr.estado = 'mesclada'`+filtroDono+`)`, append([]any{url}, argsDono...)...).Scan(&jaMesclada); err != nil {
				return err
			}
		}

		donoID := ""
		if u, ok := UsuarioDoContexto(ctx); ok {
			donoID = u.ID
		}

		if jaMesclada && valor.Estado != "mesclada" {
			valor = ValorMR{Estado: "mesclada", WebURL: valor.WebURL}
			if !cacheJaMesclada {
				if err := s.gravarCache(ctx, tx, FonteMR, url, valorMRCache{ValorMR: valor, DonoID: donoID}, nil); err != nil {
					return err
				}
			}
		} else {
			if valor.SituacaoErro != nil {
				// A consulta extra falhou: o estado é novo, pipeline e aprovação são os do último
				// valor bom (se houve), com a falha ao lado.
				valor.SituacaoErro.Em = s.agora()
				if temAnt {
					valor.Pipeline, valor.Aprovacao, valor.SituacaoEm = vAnt.Pipeline, vAnt.Aprovacao, vAnt.SituacaoEm
					// Cache de binário anterior não tem situacao_em: os valores são do valor_em da linha.
					if valor.SituacaoEm == "" && (valor.Pipeline != "" || valor.Aprovacao != "") && antEm != nil {
						valor.SituacaoEm = *antEm
					}
				}
			} else if valor.Pipeline != "" || valor.Aprovacao != "" {
				valor.SituacaoEm = s.agora()
			}
			// Somente o cache herda o último SHA. Os eventos desta consulta
			// devem usar o que a forja de fato informou.
			cache := valorMRCache{ValorMR: valor, DonoID: donoID}
			// Uma resposta parcial não confirma novamente o SHA. Não herdar a
			// cabeça através de fechamento, merge ou reabertura.
			if valor.SHA == "" && temAnt && antEm != nil && validarHexSHA(vAnt.SHA, true) &&
				valor.Estado != "mesclada" && valor.Estado != "fechada" && vAnt.Estado != "mesclada" && vAnt.Estado != "fechada" {
				cache.SHA = vAnt.SHA
				cache.SHAEm = vAnt.SHAEm
				if cache.SHAEm == "" {
					cache.SHAEm = *antEm
				}
			}
			if err := s.gravarCache(ctx, tx, FonteMR, url, cache, nil); err != nil {
				return err
			}
		}

		rows, err := tx.QueryContext(ctx, `SELECT mr.id, mr.projeto, mr.ref, mr.estado, mr.precondicao, onda.id, onda.coordenador FROM mr
			JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref JOIN onda ON onda.id = us.onda_id
			WHERE mr.url = ? AND (mr.estado IS NULL OR mr.estado <> ?)`+filtroDono, append([]any{url, valor.Estado}, argsDono...)...)
		if err != nil {
			return err
		}
		type mudanca struct {
			id      int64
			projeto string
			ref     int
			de      *string
			precond *string
			onda    int64
			coord   string
		}
		var ms []mudanca
		for rows.Next() {
			var m mudanca
			if err := rows.Scan(&m.id, &m.projeto, &m.ref, &m.de, &m.precond, &m.onda, &m.coord); err != nil {
				rows.Close()
				return err
			}
			ms = append(ms, m)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, m := range ms {
			if _, err := tx.ExecContext(ctx, `UPDATE mr SET estado = ? WHERE id = ?`, valor.Estado, m.id); err != nil {
				return err
			}
			if err := s.registrar(ctx, tx, evento{coordenador: m.coord, ondaID: m.onda, projeto: m.projeto, ref: m.ref, tipo: "mr.estado",
				detalhe: map[string]any{"url": url, "de": m.de, "para": valor.Estado}}); err != nil {
				return err
			}
			cicloM := cicloDaUSTx(ctx, tx, m.projeto, m.ref)
			if err := s.emitirMudancaEstadoMRTx(ctx, tx, m.onda, m.projeto, m.ref, cicloM, url, m.de, valor.Estado, valor.SHA); err != nil {
				return err
			}
			// A pré-condição vale para aquele Draft: ao sair dele, o texto sai junto, para não
			// reaparecer se a MR voltar a Draft por outro motivo. Só uma consulta boa chega aqui.
			if m.de != nil && *m.de == "draft" && valor.Estado != "draft" && m.precond != nil && *m.precond != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE mr SET precondicao = NULL WHERE id = ?`, m.id); err != nil {
					return err
				}
				if err := s.registrar(ctx, tx, evento{coordenador: m.coord, ondaID: m.onda, projeto: m.projeto, ref: m.ref, tipo: "mr.precondicao",
					detalhe: map[string]any{"url": url, "de": *m.precond, "para": ""}}); err != nil {
					return err
				}
			}
		}
		// Emite sha_alterado quando a cabeça da MR mudou (inclusive em Draft sem pipeline).
		if temAnt && valor.SHA != "" && vAnt.SHA != "" && !strings.EqualFold(vAnt.SHA, valor.SHA) {
			rowsSHA, err := tx.QueryContext(ctx, `SELECT mr.projeto, mr.ref, onda.id FROM mr
				JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref JOIN onda ON onda.id = us.onda_id
				WHERE mr.url = ?`+filtroDono, append([]any{url}, argsDono...)...)
			if err != nil {
				return err
			}
			type alvoSHA struct {
				proj string
				ref  int
				onda int64
			}
			var alvosSHA []alvoSHA
			for rowsSHA.Next() {
				var a alvoSHA
				if err := rowsSHA.Scan(&a.proj, &a.ref, &a.onda); err != nil {
					rowsSHA.Close()
					return err
				}
				alvosSHA = append(alvosSHA, a)
			}
			if err := rowsSHA.Close(); err != nil {
				return err
			}
			for _, a := range alvosSHA {
				cicloA := cicloDaUSTx(ctx, tx, a.proj, a.ref)
				if err := s.emitirSHAAlteradoMRTx(ctx, tx, a.onda, a.proj, a.ref, cicloA, url, vAnt.SHA, valor.SHA); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ReconciliarMRsOnda preenche atomicamente os vínculos ainda sem estado (mr.estado IS NULL) da
// onda para as URLs explicitamente confirmadas com êxito na execução atual, lendo o valor vigente
// mais recente do cache sem regravar a tabela cache (preservando erros, valor_em e consultado_em).
// É idempotente e respeita a posse da onda via operarOnda.
func (s *Store) ReconciliarMRsOnda(ctx context.Context, ondaID int64, urls []string) error {
	alvos := map[string]bool{}
	for _, u := range urls {
		if u != "" {
			alvos[u] = true
		}
	}
	if len(alvos) == 0 {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		var dono string
		if err := tx.QueryRowContext(ctx, `SELECT coordenador FROM onda WHERE id = ?`, ondaID).Scan(&dono); err != nil {
			return err
		}
		return s.preencherVinculosNulosDaOnda(ctx, tx, ondaID, dono, alvos, false)
	})
}

// reconciliarMescladasNulasDaOnda preenche, dentro da transação de encerramento da onda, apenas os
// vínculos da onda ainda sem estado cujo cache vigente já confirma merge ("mesclada", estado
// irreversível), sem regravar a tabela cache. Estados reversíveis nunca são promovidos por
// histórico ou por outro vínculo.
func (s *Store) reconciliarMescladasNulasDaOnda(ctx context.Context, tx *tx, ondaID int64, coord string) error {
	return s.preencherVinculosNulosDaOnda(ctx, tx, ondaID, coord, nil, true)
}

func (s *Store) preencherVinculosNulosDaOnda(ctx context.Context, tx *tx, ondaID int64, coord string, urlsPermitidas map[string]bool, soMescladas bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT mr.id, mr.projeto, mr.ref, mr.url, c.valor
		FROM mr
		JOIN us ON us.projeto = mr.projeto AND us.ref = mr.ref
		JOIN cache c ON c.fonte = ? AND c.chave = mr.url AND c.valor IS NOT NULL
		WHERE us.onda_id = ? AND mr.estado IS NULL
		ORDER BY mr.id`, FonteMR, ondaID)
	if err != nil {
		return err
	}
	type pend struct {
		id      int64
		projeto string
		ref     int
		url     string
		valor   string
	}
	var ps []pend
	for rows.Next() {
		var p pend
		if err := rows.Scan(&p.id, &p.projeto, &p.ref, &p.url, &p.valor); err != nil {
			rows.Close()
			return err
		}
		ps = append(ps, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	quem, temUsuario := UsuarioDoContexto(ctx)
	for _, p := range ps {
		if urlsPermitidas != nil && !urlsPermitidas[p.url] {
			continue
		}
		vc, ok := s.lerValorMRCache([]byte(p.valor))
		if !ok || vc.Estado == "" {
			continue
		}
		if soMescladas && vc.Estado != "mesclada" {
			continue
		}
		// Estado reversível no cache global só é aplicável quando comprovadamente observado pelo
		// mesmo dono; se outro dono sobrescreveu o cache, preserva o vínculo nulo e recuperável.
		if vc.Estado != "mesclada" && temUsuario && vc.DonoID != quem.ID {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mr SET estado = ? WHERE id = ? AND estado IS NULL`, vc.Estado, p.id); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{coordenador: coord, ondaID: ondaID, projeto: p.projeto, ref: p.ref, tipo: "mr.estado",
			detalhe: map[string]any{"url": p.url, "de": nil, "para": vc.Estado}}); err != nil {
			return err
		}
		cicloP := cicloDaUSTx(ctx, tx, p.projeto, p.ref)
		if err := s.emitirMudancaEstadoMRTx(ctx, tx, ondaID, p.projeto, p.ref, cicloP, p.url, nil, vc.Estado, vc.SHA); err != nil {
			return err
		}
	}
	return nil
}

// Suspender para as chamadas a uma ferramenta, na máquina que fala, depois de erro de
// autenticação: a credencial é a da máquina.
func (s *Store) Suspender(ctx context.Context, ferramenta string, e Erro) error {
	return s.escrever(ctx, func(tx *tx) error {
		m, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO suspensao (ferramenta, maquina_id, codigo, mensagem, desde) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (ferramenta, maquina_id) DO UPDATE SET codigo = excluded.codigo, mensagem = excluded.mensagem, desde = excluded.desde`,
			ferramenta, m, e.Codigo, limitar(e.Mensagem, 500), s.agora())
		return err
	})
}

// Retomar tira a suspensão da ferramenta na máquina que fala.
func (s *Store) Retomar(ctx context.Context, ferramenta string) error {
	return s.escrever(ctx, func(tx *tx) error {
		m, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM suspensao WHERE ferramenta = ? AND maquina_id = ?`, ferramenta, m)
		return err
	})
}

// Suspensoes devolve as ferramentas suspensas na máquina que fala (sem máquina, nas que quem pede
// vê); Erro.Em é o início da suspensão.
func (s *Store) Suspensoes(ctx context.Context) (map[string]Erro, error) {
	var out map[string]Erro
	err := s.ler(ctx, func(tx *tx) error {
		_, maquinas, err := s.maquinasDoResumo(ctx, tx)
		if err != nil {
			return err
		}
		out, err = suspensoes(ctx, tx, maquinas)
		return err
	})
	return out, err
}

func suspensoes(ctx context.Context, q querier, maquinas []int64) (map[string]Erro, error) {
	marcas := strings.TrimSuffix(strings.Repeat("?, ", len(maquinas)), ", ")
	args := make([]any, len(maquinas))
	for i, m := range maquinas {
		args[i] = m
	}
	rows, err := q.QueryContext(ctx, `SELECT ferramenta, codigo, mensagem, desde FROM suspensao WHERE maquina_id IN (`+marcas+`) ORDER BY ferramenta, maquina_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Erro{}
	for rows.Next() {
		var f string
		var e Erro
		if err := rows.Scan(&f, &e.Codigo, &e.Mensagem, &e.Em); err != nil {
			return nil, err
		}
		out[f] = e
	}
	return out, rows.Err()
}

// Token é um token de sidebar que o orq publicou num pane ou workspace do Herdr.
type Token struct {
	Alvo   string `json:"alvo"` // pane ou workspace
	AlvoID string `json:"alvo_id"`
	Nome   string `json:"nome"`
	Valor  string `json:"valor"`
}

// TokensPublicados devolve os tokens que o orq publicou e ainda não limpou.
func (s *Store) TokensPublicados(ctx context.Context) ([]Token, error) {
	ts := []Token{}
	err := s.ler(ctx, func(tx *tx) error {
		m, err := maquinaLida(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT alvo, alvo_id, nome, valor FROM token_publicado WHERE maquina_id = ? ORDER BY alvo, alvo_id, nome`, m)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Token
			if err := rows.Scan(&t.Alvo, &t.AlvoID, &t.Nome, &t.Valor); err != nil {
				return err
			}
			ts = append(ts, t)
		}
		return rows.Err()
	})
	return ts, err
}

// MarcarToken registra que o token foi publicado com esse valor.
func (s *Store) MarcarToken(ctx context.Context, t Token) error {
	return s.escrever(ctx, func(tx *tx) error {
		m, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO token_publicado (maquina_id, alvo, alvo_id, nome, valor, publicado_em) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (maquina_id, alvo, alvo_id, nome) DO UPDATE SET valor = excluded.valor, publicado_em = excluded.publicado_em`,
			m, t.Alvo, t.AlvoID, t.Nome, t.Valor, s.agora())
		return err
	})
}

// DesmarcarToken esquece um token limpo (ou cujo alvo sumiu).
func (s *Store) DesmarcarToken(ctx context.Context, t Token) error {
	return s.escrever(ctx, func(tx *tx) error {
		m, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM token_publicado WHERE maquina_id = ? AND alvo = ? AND alvo_id = ? AND nome = ?`, m, t.Alvo, t.AlvoID, t.Nome)
		return err
	})
}

// Herdr é o estado vivo de um pane no snapshot.
type Herdr struct {
	Status      *string `json:"status"`
	Agente      *string `json:"agente"`
	Nome        *string `json:"nome"`
	WorkspaceID *string `json:"workspace_id"`
	// Referencia é o pane como a pessoa o acha: `workspace/pane (id)`; nulo sem sessão do Herdr.
	Referencia   *string `json:"referencia"`
	AtualizadoEm *string `json:"atualizado_em"`
	Erro         *Erro   `json:"erro"`
}

// Taiga é o que o Taiga diz de uma US no snapshot.
type Taiga struct {
	Titulo *string `json:"titulo"`
	Status *string `json:"status"`
	URL    *string `json:"url"`
	// Epicos some quando a US não tem épico ou o Taiga ainda não respondeu.
	Epicos       []EpicoTaiga `json:"epicos,omitempty"`
	AtualizadoEm *string      `json:"atualizado_em"`
	Erro         *Erro        `json:"erro"`
}

// Fonte resume uma fonte no snapshot.
type Fonte struct {
	ConsultadoEm *string `json:"consultado_em"`
	AtualizadoEm *string `json:"atualizado_em"`
	Erro         *Erro   `json:"erro"`
}

// herdrCache é a sessão do Herdr em cache, lida uma vez por leitura.
type herdrCache struct {
	sessao *SessaoHerdr
	linha  *Cache
}

// lerHerdr é a sessão do Herdr da máquina que fala (sem máquina, a sessão sem máquina).
func lerHerdr(ctx context.Context, q querier) (herdrCache, error) {
	m, err := maquinaLida(ctx, q)
	if err != nil {
		return herdrCache{}, err
	}
	cs, err := lerCache(ctx, q, FonteHerdr)
	if err != nil {
		return herdrCache{}, err
	}
	return herdrDe(cs, m), nil
}

func herdrDeChave(cs map[string]Cache, chave string) herdrCache {
	c, ok := cs[chave]
	if !ok {
		return herdrCache{}
	}
	h := herdrCache{linha: &c}
	if c.Valor != nil {
		var s SessaoHerdr
		if json.Unmarshal(c.Valor, &s) == nil {
			h.sessao = &s
		}
	}
	return h
}

func herdrDe(cs map[string]Cache, maquina int64) herdrCache {
	return herdrDeChave(cs, chaveHerdr(maquina))
}

// herdrPorMaquina lê o cache do Herdr uma vez por leitura e entrega a sessão de cada máquina/domínio.
type herdrPorMaquina struct {
	q           querier
	linhas      map[string]Cache
	lidas       map[int64]herdrCache
	lidasSessao map[string]herdrCache
}

func novoHerdrPorMaquina(q querier) *herdrPorMaquina {
	return &herdrPorMaquina{q: q, lidas: map[int64]herdrCache{}, lidasSessao: map[string]herdrCache{}}
}

func (p *herdrPorMaquina) carregarLinhas(ctx context.Context) error {
	if p.linhas != nil {
		return nil
	}
	cs, err := lerCache(ctx, p.q, FonteHerdr)
	if err != nil {
		return err
	}
	p.linhas = cs
	return nil
}

func (p *herdrPorMaquina) de(ctx context.Context, maquina int64) (herdrCache, error) {
	if h, ok := p.lidas[maquina]; ok {
		return h, nil
	}
	if err := p.carregarLinhas(ctx); err != nil {
		return herdrCache{}, err
	}
	p.lidas[maquina] = herdrDe(p.linhas, maquina)
	return p.lidas[maquina], nil
}

func (p *herdrPorMaquina) deSessao(ctx context.Context, maquina int64, runtime, canal, coreID string) (herdrCache, error) {
	ch := ChaveCacheSessao(maquina, runtime, canal, coreID)
	if h, ok := p.lidasSessao[ch]; ok {
		return h, nil
	}
	if err := p.carregarLinhas(ctx); err != nil {
		return herdrCache{}, err
	}
	h := herdrDeChave(p.linhas, ch)
	// Delta de B7: no Herdr legado (runtime vazio ou "herdr"), o coletor grava sob a chave padrão
	// da máquina mesmo quando HERDR_SOCKET_PATH/HERDR_SESSION foi registrado em canal_runtime.
	// Em herdr-core nunca há fallback: o isolamento por sessão (canal + core_id) é estrito.
	if h.linha == nil && (runtime == "" || runtime == RuntimeHerdr) {
		h = herdrDe(p.linhas, maquina)
	}
	p.lidasSessao[ch] = h
	return h, nil
}

// maquinaDoCoord é a máquina do registro mais recente do coordenador (0 sem máquina).
func maquinaDoCoord(ctx context.Context, q querier, nome string) (int64, error) {
	var m int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(maquina_id, 0) FROM coordenador WHERE nome = ?`, nome).Scan(&m)
	return m, err
}

// maquinasDoResumo são as máquinas que entram no resumo das fontes: nas idades, e nos erros e
// suspensões. Quem fala de uma máquina vê só ela. Os demais veem as online que enxergam, mais a
// sessão sem máquina: o erro de uma máquina fora do ar não se resolve e ficaria ali para sempre.
// Com todas offline, as idades delas seguem no resumo, para aparecerem vencidas.
func (s *Store) maquinasDoResumo(ctx context.Context, q querier) (idades, erros []int64, err error) {
	m, err := maquinaLida(ctx, q)
	if err != nil || m != 0 {
		return []int64{m}, []int64{m}, err
	}
	ms, err := s.maquinasVisiveis(ctx, q)
	if err != nil {
		return nil, nil, err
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

// pane devolve o estado vivo de um pane: nulo sem pane, ausente quando o Herdr respondeu e o
// pane não estava lá.
func (h herdrCache) pane(id *string) *Herdr {
	if id == nil {
		return nil
	}
	out := &Herdr{}
	if h.linha == nil {
		return out
	}
	out.AtualizadoEm, out.Erro = h.linha.ValorEm, h.linha.Erro
	if h.sessao == nil {
		return out
	}
	p, ok := h.sessao.Panes[*id]
	if !ok {
		out.Status = ptr("ausente")
		return out
	}
	out.Status, out.WorkspaceID = ptr(p.Status), ptr(p.WorkspaceID)
	out.Referencia = ptr(h.sessao.Referencia(*id))
	if p.Agente != "" {
		out.Agente = ptr(p.Agente)
	}
	if p.Nome != "" {
		out.Nome = ptr(p.Nome)
	}
	return out
}

// paneCoordApresentacao projeta o rótulo real do pane do coordenador no Herdr (`PaneHerdr.Rotulo`)
// exclusivamente para apresentação na web. Nunca recorre a `Nome` (agente), rótulo de aba ou
// `Referencia`, e trata erro de coleta ou máquina offline como indisponível.
func (h herdrCache) paneCoordApresentacao(id *string, maquinaOffline bool) *PaneCoordApresentacao {
	if maquinaOffline {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "maquina_offline"}
	}
	if id == nil || *id == "" {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "sem_pane"}
	}
	if h.linha == nil {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "sem_sessao"}
	}
	if h.linha.Erro != nil {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "erro_herdr"}
	}
	if h.sessao == nil {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "sem_sessao"}
	}
	p, ok := h.sessao.Panes[*id]
	if !ok {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "pane_ausente"}
	}
	rotulo := strings.TrimSpace(p.Rotulo)
	if rotulo == "" {
		return &PaneCoordApresentacao{Indisponivel: true, Motivo: "sem_rotulo"}
	}
	return &PaneCoordApresentacao{Rotulo: rotulo}
}

func carregarTaiga(ctx context.Context, q querier, chave string) (Taiga, error) {
	var t Taiga
	var valor, codigo, mensagem, em *string
	err := q.QueryRowContext(ctx, `SELECT valor, valor_em, erro_codigo, erro_mensagem, erro_em FROM cache WHERE fonte = ? AND chave = ?`, FonteTaiga, chave).
		Scan(&valor, &t.AtualizadoEm, &codigo, &mensagem, &em)
	if semLinha(err) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	t.Erro = erroDe(codigo, mensagem, em)
	if valor != nil {
		var v ValorTaiga
		if json.Unmarshal([]byte(*valor), &v) == nil {
			t.Titulo, t.Status, t.URL = ptr(v.Titulo), ptr(v.Status), ptr(v.URL)
			t.Epicos = v.Epicos
		}
	}
	return t, nil
}

// carregarFontes resume cada fonte: a consulta mais recente, o valor bom mais recente e o erro
// que vale para a fonte inteira (o do Herdr, ou a suspensão de uma ferramenta).
func (s *Store) carregarFontes(ctx context.Context, q querier) (map[string]Fonte, error) {
	out := map[string]Fonte{}
	for _, f := range []string{FonteMR, FonteTaiga} {
		var consultado, atualizado *string
		if err := q.QueryRowContext(ctx, `SELECT max(consultado_em), max(valor_em) FROM cache WHERE fonte = ?`, f).Scan(&consultado, &atualizado); err != nil {
			return nil, err
		}
		out[f] = Fonte{ConsultadoEm: consultado, AtualizadoEm: atualizado}
	}
	idades, erros, err := s.maquinasDoResumo(ctx, q)
	if err != nil {
		return nil, err
	}
	cs, err := lerCache(ctx, q, FonteHerdr)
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
		prefixo := "sessao:" + strconv.FormatInt(m, 10) + ":"
		for k, c := range cs {
			if strings.HasPrefix(k, prefixo) {
				herdr.ConsultadoEm, herdr.AtualizadoEm = maisNovo(herdr.ConsultadoEm, &c.ConsultadoEm), maisNovo(herdr.AtualizadoEm, c.ValorEm)
			}
		}
	}
	for _, m := range erros {
		if c, ok := cs[chaveHerdr(m)]; ok && herdr.Erro == nil {
			herdr.Erro = c.Erro
		}
		prefixo := "sessao:" + strconv.FormatInt(m, 10) + ":"
		for k, c := range cs {
			if strings.HasPrefix(k, prefixo) && herdr.Erro == nil && c.Erro != nil {
				herdr.Erro = c.Erro
			}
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

// FonteDaFerramenta diz a que fonte uma ferramenta serve.
func FonteDaFerramenta(ferramenta string) string {
	switch ferramenta {
	case "glab", "gh":
		return FonteMR
	case "taiga":
		return FonteTaiga
	}
	return FonteHerdr
}

func ptr(s string) *string { return &s }

// textoGuardavel troca o que o Postgres não guarda num texto (NUL e UTF-8 inválido) pelo
// caractere de substituição: texto de ferramenta externa e da forja não pode derrubar a escrita.
func textoGuardavel(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// limitar corta s em n bytes sem partir runa.
func limitar(s string, n int) string {
	s = strings.TrimSpace(textoGuardavel(s))
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

// LerSessaoHerdr devolve a última sessão boa do Herdr (nil se nunca houve) e o erro da última
// consulta, quando ela falhou.
func (s *Store) LerSessaoHerdr(ctx context.Context) (*SessaoHerdr, *Erro, error) {
	var h herdrCache
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		h, err = lerHerdr(ctx, tx)
		return err
	})
	if err != nil || h.linha == nil {
		return nil, nil, err
	}
	return h.sessao, h.linha.Erro, nil
}

// ReferenciaPane é o pane como a pessoa o acha (SessaoHerdr.Referencia), lido do último valor
// do Herdr em cache. Sem sessão em cache, ou com o pane fora dela, sai o id, que é tudo o que o
// orq sabe; só leitura.
func (s *Store) ReferenciaPane(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	h, err := lerHerdr(ctx, conexao{s.db})
	if err != nil || h.sessao == nil {
		return id
	}
	return h.sessao.Referencia(id)
}
