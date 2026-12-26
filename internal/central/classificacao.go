package central

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

const APIClassificacao = 23

func (s *Store) incluiClassificacao(ctx context.Context) bool {
	v, ok := VersaoAPIDoContexto(ctx)
	return s.ultima >= 35 && (!ok || v >= APIClassificacao)
}

type DadosClassificacao struct {
	Complexidade  string `json:"complexidade"`
	Fluxo         string `json:"fluxo"`
	Justificativa string `json:"justificativa"`
	Origem        string `json:"origem"`
}

type PedidoClassificacao struct {
	DadosClassificacao
	OndaID         int64 `json:"onda_id"`
	Ciclo          int   `json:"ciclo"`
	VersaoEsperada int   `json:"versao_esperada"`
	Escalar        bool  `json:"escalar"`
}

type RegistroClassificacao struct {
	DadosClassificacao
	OndaID       int64  `json:"onda_id"`
	Versao       int    `json:"versao"`
	RegistradoEm string `json:"registrado_em"`
}

// A vigente fica no primeiro nível. Só a escalada carrega também a inicial.
type Classificacao struct {
	RegistroClassificacao
	Inicial *RegistroClassificacao `json:"inicial,omitempty"`
}

type ClassificacaoCiclo struct {
	Projeto       string         `json:"projeto"`
	Ref           int            `json:"ref"`
	Ciclo         int            `json:"ciclo"`
	Classificacao *Classificacao `json:"classificacao"`
}

// O valor zero é omitido nas APIs antigas. O null explícito sobrevive à
// desserialização no cliente e à nova serialização pela CLI.
type CampoClassificacao struct {
	Presente bool
	Valor    *Classificacao
}

func (c CampoClassificacao) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(c.Valor); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func (c *CampoClassificacao) UnmarshalJSON(b []byte) error {
	c.Presente = true
	return json.Unmarshal(b, &c.Valor)
}

var origemClassificacao = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidarTexto também roda na CLI antes que o encoder substitua bytes inválidos.
func (p PedidoClassificacao) ValidarTexto() error {
	for _, v := range []string{p.Complexidade, p.Fluxo, p.Origem, p.Justificativa} {
		if !utf8.ValidString(v) || temControle(v) {
			return uso("texto de classificação inválido", "use UTF-8 em linha única sem caracteres de controle")
		}
	}
	return nil
}

func (p *PedidoClassificacao) normalizar() error {
	if err := p.ValidarTexto(); err != nil {
		return err
	}
	if p.OndaID <= 0 || p.Ciclo <= 0 || p.VersaoEsperada < 0 {
		return uso("onda, ciclo ou versão inválidos", "informe onda e ciclo positivos e versão não negativa")
	}
	p.Justificativa = strings.TrimSpace(p.Justificativa)
	p.Origem = strings.ToLower(strings.TrimSpace(p.Origem))
	p.Complexidade = strings.ToLower(strings.TrimSpace(p.Complexidade))
	p.Fluxo = strings.ToLower(strings.TrimSpace(p.Fluxo))
	if p.Justificativa == "" || utf8.RuneCountInString(p.Justificativa) > 1024 || !origemClassificacao.MatchString(p.Origem) {
		return uso("justificativa ou origem inválida", "use justificativa de 1 a 1024 caracteres e origem alfanumérica de até 64, permitindo . _ - após o primeiro caractere")
	}
	if p.Fluxo == "" || map[string]string{"simples": "direto", "media": "roteiro", "alta": "antecipado"}[p.Complexidade] != p.Fluxo {
		return uso("complexidade ou fluxo inválido", "use simples/direto, media/roteiro ou alta/antecipado")
	}
	return nil
}

func (s *Store) RegistrarClassificacao(ctx context.Context, coord *Coordenador, u refs.US, p PedidoClassificacao) (ClassificacaoCiclo, error) {
	var out ClassificacaoCiclo
	if err := p.normalizar(); err != nil {
		return out, err
	}
	err := s.escrever(ctx, func(tx *tx) error {
		a, err := operarUS(ctx, tx, u, coord)
		if err != nil {
			return err
		}
		var aberta bool
		var ciclo int
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT o.encerrada_em IS NULL,u.ciclo,u.status FROM us u JOIN onda o ON o.id=u.onda_id WHERE u.projeto=? AND u.ref=?`, a.Projeto, a.Ref).Scan(&aberta, &ciclo, &status); err != nil {
			return err
		}
		if !aberta || a.ondaID != p.OndaID || ciclo != p.Ciclo {
			return conflito("classificacao_obsoleta", "onda encerrada ou alvo desatualizado", "consulte o contexto atual")
		}
		hist, err := lerClassificacoes(ctx, tx, " AND c.projeto=? AND c.ref=? AND c.ciclo=? AND c.dono_id=?", a.Projeto, a.Ref, p.Ciclo, a.dono)
		if err != nil {
			return err
		}
		atual := hist[chaveClassificacao{chaveCicloMetrica{a.Projeto, a.Ref, ciclo}, a.dono}]
		out = ClassificacaoCiclo{a.Projeto, a.Ref, ciclo, atual}
		var versao int
		if atual != nil {
			versao = atual.Versao
			if atual.DadosClassificacao == p.DadosClassificacao && p.Escalar == (versao == 2) && p.VersaoEsperada == versao-1 {
				return nil
			}
		}
		if p.VersaoEsperada != versao || (atual == nil && p.Escalar) || (atual != nil && (!p.Escalar || atual.Complexidade != "media" || p.Complexidade != "alta")) {
			return conflito("classificacao_conflitante", "versão ou transição de classificação inválida", "consulte o contexto e escale apenas de media para alta")
		}
		// A prévia pode ter executor. Verificar também despachos da implementação
		// do mesmo dono em ondas anteriores, mesmo após retorno a wait.
		var iniciou bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM (
 SELECT onda_id,projeto,ref,ciclo FROM despacho_execucao WHERE papel='implementacao' AND estado <> 'cancelado'
 UNION ALL SELECT onda_id,projeto,ref,ciclo FROM despacho_controle WHERE papel='implementacao' AND conferido
 UNION ALL SELECT onda_id,projeto,ref,ciclo FROM telemetria_evento
 WHERE (papel IS NULL OR papel='implementacao') AND tipo IN ('despacho','fim_testes','relatorio_disponivel')
 UNION ALL SELECT onda_id,projeto,ref,ciclo FROM revisao_rodada
 ) d JOIN onda o ON o.id=d.onda_id WHERE d.projeto=? AND d.ref=? AND d.ciclo=? AND COALESCE(o.dono_id,'')=?
 )`, a.Projeto, a.Ref, ciclo, a.dono).Scan(&iniciou); err != nil {
			return err
		}
		if iniciou || status != "wait" && status != "plan" {
			return conflito("classificacao_tardia", "pré-voo encerrado", "registre a classificação antes de iniciar a implementação")
		}
		r := RegistroClassificacao{p.DadosClassificacao, a.ondaID, versao + 1, s.agora()}
		_, err = tx.ExecContext(ctx, `INSERT INTO us_classificacao (projeto,ref,ciclo,dono_id,versao,onda_id,complexidade,fluxo,justificativa,origem,registrado_em)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`, a.Projeto, a.Ref, ciclo, a.dono, r.Versao, r.OndaID, r.Complexidade, r.Fluxo, r.Justificativa, r.Origem, r.RegistradoEm)
		if err != nil {
			return err
		}
		out.Classificacao = &Classificacao{RegistroClassificacao: r}
		if atual != nil {
			out.Classificacao.Inicial = &atual.RegistroClassificacao
		}
		return s.registrar(ctx, tx, evento{coordenador: autor(coord, a), ondaID: a.ondaID, projeto: a.Projeto, ref: a.Ref, tipo: "us.classificacao", detalhe: map[string]any{
			"ciclo": ciclo, "versao": r.Versao, "onda_id": a.ondaID, "complexidade": r.Complexidade, "fluxo": r.Fluxo, "origem": r.Origem, "escalada": p.Escalar,
		}})
	})
	if err != nil {
		return ClassificacaoCiclo{}, err
	}
	return out, nil
}

// Uma US pode passar por donos distintos sem avançar de ciclo. A versão
// inicial e a vigente pertencem sempre ao mesmo histórico.
type chaveClassificacao struct {
	chaveCicloMetrica
	dono string
}

// Tanto a US atual quanto a origem precisam ser visíveis. Somente a consulta
// do contexto e a escrita restringem a classificação ao dono atual.
func lerClassificacoes(ctx context.Context, tx *tx, filtro string, args ...any) (map[chaveClassificacao]*Classificacao, error) {
	atual, aa := condicaoDono(ctx, "o.dono_id")
	origem, ao := condicaoDono(ctx, "orig.dono_id")
	rows, err := tx.QueryContext(ctx, `SELECT c.projeto,c.ref,c.ciclo,c.dono_id,c.onda_id,c.versao,c.complexidade,c.fluxo,c.justificativa,c.origem,c.registrado_em
 FROM us_classificacao c JOIN us u ON u.projeto=c.projeto AND u.ref=c.ref
 JOIN onda o ON o.id=u.onda_id JOIN onda orig ON orig.id=c.onda_id
 WHERE c.dono_id=COALESCE(orig.dono_id,'')`+filtro+atual+origem+` ORDER BY c.versao`, append(append(args, aa...), ao...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[chaveClassificacao]*Classificacao)
	for rows.Next() {
		var k chaveClassificacao
		var r RegistroClassificacao
		if err := rows.Scan(&k.projeto, &k.ref, &k.ciclo, &k.dono, &r.OndaID, &r.Versao, &r.Complexidade, &r.Fluxo, &r.Justificativa, &r.Origem, &r.RegistradoEm); err != nil {
			return nil, err
		}
		c := &Classificacao{RegistroClassificacao: r}
		if ant := m[k]; ant != nil {
			c.Inicial = &ant.RegistroClassificacao
		}
		m[k] = c
	}
	return m, rows.Err()
}

type classificacoesMetricas struct {
	registros    map[chaveClassificacao]*Classificacao
	selecionadas map[chaveClassificacao]bool
	fatos        map[int64]map[chaveCicloMetrica]bool
}

func lerClassificacoesMetricas(ctx context.Context, tx *tx, f FiltroMetricas, alvo *usAlvo, de, ate string) (classificacoesMetricas, error) {
	m := classificacoesMetricas{selecionadas: make(map[chaveClassificacao]bool), fatos: make(map[int64]map[chaveCicloMetrica]bool)}
	var filtro string
	var args []any
	if f.Projeto != "" {
		filtro += " AND u.projeto=?"
		args = append(args, f.Projeto)
	}
	if alvo != nil {
		filtro += " AND u.projeto=? AND u.ref=?"
		args = append(args, alvo.Projeto, alvo.Ref)
	}
	// Um fato selecionado pode referenciar uma classificação anterior ao período.
	registros, err := lerClassificacoes(ctx, tx, filtro, args...)
	if err != nil {
		return m, err
	}
	m.registros = registros
	if f.Modelo != "" || f.Familia != "" {
		return m, nil
	}
	// Onda e período precisam coincidir na mesma versão. O relatório
	// sempre exibe a vigente, mesmo se o filtro encontrou a inicial.
	casa := func(r RegistroClassificacao) bool {
		return (f.OndaID == 0 || r.OndaID == f.OndaID) && (de == "" || r.RegistradoEm >= de) && (ate == "" || r.RegistradoEm <= ate)
	}
	for k, c := range registros {
		if casa(c.RegistroClassificacao) || c.Inicial != nil && casa(*c.Inicial) {
			m.selecionadas[k] = true
		}
	}
	if de != "" || ate != "" || f.OndaID == 0 && alvo == nil {
		return m, nil
	}
	if f.OndaID != 0 {
		filtro += " AND o.id=?"
		args = append(args, f.OndaID)
	}
	dono, extra := condicaoDono(ctx, "o.dono_id")
	rows, err := tx.QueryContext(ctx, "SELECT u.projeto,u.ref,u.ciclo,COALESCE(o.dono_id,'') FROM us u JOIN onda o ON o.id=u.onda_id WHERE TRUE"+filtro+dono, append(args, extra...)...)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var k chaveClassificacao
		if err := rows.Scan(&k.projeto, &k.ref, &k.ciclo, &k.dono); err != nil {
			return m, err
		}
		m.selecionadas[k] = true
	}
	return m, rows.Err()
}

// Capturar a onda antes de agregar os tempos por ciclo. Um mesmo ciclo
// pode ter fatos de várias ondas, sem que isso multiplique os intervalos.
func (m classificacoesMetricas) fato(onda int64, projeto string, ref, ciclo int) {
	if m.fatos == nil { // API anterior à classificação
		return
	}
	if m.fatos[onda] == nil {
		m.fatos[onda] = make(map[chaveCicloMetrica]bool)
	}
	m.fatos[onda][chaveCicloMetrica{projeto, ref, ciclo}] = true
}

func (m classificacoesMetricas) incluirFatos(ctx context.Context, tx *tx) error {
	if len(m.fatos) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(m.fatos))
	for id := range m.fatos {
		ids = append(ids, id)
	}
	filtro, args := condicaoDono(ctx, "dono_id")
	rows, err := tx.QueryContext(ctx, "SELECT id, COALESCE(dono_id,'') FROM onda WHERE id=ANY(?::bigint[])"+filtro, append([]any{ids}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var dono string
		if err := rows.Scan(&id, &dono); err != nil {
			return err
		}
		for k := range m.fatos[id] {
			m.selecionadas[chaveClassificacao{k, dono}] = true
		}
	}
	return rows.Err()
}

func (m classificacoesMetricas) listar(ciclos []MetricaCiclo) []ClassificacaoCiclo {
	out := make([]ClassificacaoCiclo, 0, len(m.selecionadas))
	representados := make(map[chaveCicloMetrica]bool)
	for k := range m.selecionadas {
		representados[k.chaveCicloMetrica] = true
		out = append(out, ClassificacaoCiclo{k.projeto, k.ref, k.ciclo, m.registros[k]})
	}
	// O relatório legado pode trazer um ciclo sem origem visível. Manter
	// a ausência explícita, sem recorrer à classificação do dono atual.
	for _, c := range ciclos {
		if !representados[chaveCicloMetrica{c.Projeto, c.Ref, c.Ciclo}] {
			out = append(out, ClassificacaoCiclo{c.Projeto, c.Ref, c.Ciclo, nil})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Projeto != b.Projeto {
			return a.Projeto < b.Projeto
		}
		if a.Ref != b.Ref {
			return a.Ref < b.Ref
		}
		if a.Ciclo != b.Ciclo {
			return a.Ciclo < b.Ciclo
		}
		if a.Classificacao == nil {
			return b.Classificacao != nil
		}
		return b.Classificacao != nil && a.Classificacao.OndaID < b.Classificacao.OndaID
	})
	return out
}
