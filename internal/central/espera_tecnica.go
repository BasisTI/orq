package central

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

const (
	origemClasse     = "revisao_classe_decisao"
	origemTransicao  = "transicao_execucao"
	esperaVencida    = "espera_tecnica_vencida"
	esperaIncompleta = "espera_tecnica_incompleta"
)

type ConducaoTecnica struct {
	Motivo      string     `json:"motivo"`
	Responsavel string     `json:"responsavel"`
	ProximaAcao string     `json:"proxima_acao"`
	Condicao    string     `json:"condicao"`
	ReavaliarEm *time.Time `json:"reavaliar_em,omitempty"`
}

// PedidoEspera identifica uma operação repetível na onda e ciclo observados.
// Atualização e resolução exigem também o ID e a última revisão lida.
type PedidoEspera struct {
	ConducaoTecnica
	OndaID    int64  `json:"onda_id"`
	Ciclo     int    `json:"ciclo"`
	ID        int64  `json:"id"`
	Revisao   int64  `json:"revisao"`
	Chave     string `json:"chave"`
	Evidencia string `json:"evidencia"`
}

type EsperaTecnica struct {
	ConducaoTecnica
	ID           int64    `json:"id"`
	OndaID       int64    `json:"onda_id"`
	Projeto      string   `json:"projeto"`
	Ref          int      `json:"ref"`
	Ciclo        int      `json:"ciclo"`
	Origem       string   `json:"origem"`
	OrigemID     int64    `json:"origem_id"`
	Rodada       int      `json:"rodada"`
	PRURL        string   `json:"pr_url"`
	Classe       string   `json:"classe"`
	Revisao      int64    `json:"revisao"`
	Geracao      int64    `json:"geracao"`
	Autor        string   `json:"autor"`
	AbertaEm     string   `json:"aberta_em"`
	AtualizadaEm string   `json:"atualizada_em"`
	EncerradaEm  string   `json:"encerrada_em,omitempty"`
	EscaladaEm   string   `json:"escalada_em,omitempty"`
	Evidencia    string   `json:"evidencia,omitempty"`
	Legado       bool     `json:"legado"`
	Ausentes     []string `json:"ausentes,omitempty"`
	Vencida      bool     `json:"vencida"`
	VetoClasse   bool     `json:"veto_classe"`
}

func textoEspera(campo string, v *string, n int) error {
	if !utf8.ValidString(*v) || temControle(*v) || strings.TrimSpace(*v) == "" || utf8.RuneCountInString(*v) > n {
		return uso(fmt.Sprintf("%s exige 1 a %d caracteres sem controles", campo, n), "")
	}
	*v = strings.TrimSpace(*v)
	return nil
}

func (c *ConducaoTecnica) validar() error {
	if err := textoEspera("motivo", &c.Motivo, 200); err != nil {
		return err
	}
	if err := textoEspera("responsável", &c.Responsavel, 100); err != nil {
		return err
	}
	if err := textoEspera("próxima ação", &c.ProximaAcao, 300); err != nil {
		return err
	}
	if c.ReavaliarEm != nil {
		t := c.ReavaliarEm.UTC().Truncate(time.Microsecond)
		c.ReavaliarEm = &t
	}
	if c.Condicao != "" || c.ReavaliarEm == nil {
		return textoEspera("condição ou prazo de reavaliação", &c.Condicao, 300)
	}
	return nil
}

func (e *EsperaTecnica) avaliar(agora time.Time) {
	if e.ReavaliarEm != nil {
		t := e.ReavaliarEm.UTC()
		e.ReavaliarEm = &t
		e.Vencida = e.EncerradaEm == "" && !agora.Before(t)
	}
	if e.Legado {
		if strings.TrimSpace(e.Motivo) == "" {
			e.Ausentes = append(e.Ausentes, "motivo")
		}
		if strings.TrimSpace(e.Responsavel) == "" || e.Responsavel == "coordenador" {
			e.Ausentes = append(e.Ausentes, "responsavel")
		}
		if strings.TrimSpace(e.ProximaAcao) == "" {
			e.Ausentes = append(e.Ausentes, "proxima_acao")
		}
		e.Ausentes = append(e.Ausentes, "condicao_ou_prazo")
	}
}

const vetoClasseSQL = `EXISTS (SELECT 1 FROM revisao_classe_decisao d WHERE
 (d.onda_id,d.projeto,d.ref,d.ciclo)=(e.onda_id,e.projeto,e.ref,e.ciclo)
 AND d.natureza='tecnica' AND d.status='aberta' AND d.estagio='impedido')`

func (s *Store) esperasTx(ctx context.Context, tx *tx, onda int64, filtro string, args ...any) ([]EsperaTecnica, error) {
	rows, err := tx.QueryContext(ctx, `SELECT row_to_json(e),`+vetoClasseSQL+` FROM espera_tecnica e WHERE e.onda_id=? `+filtro, append([]any{onda}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EsperaTecnica{}
	agora := s.Now()
	for rows.Next() {
		var b []byte
		var e EsperaTecnica
		if err := rows.Scan(&b, &e.VetoClasse); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, err
		}
		e.avaliar(agora)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ConsultarEsperasTecnicas(ctx context.Context, onda int64, ref *refs.US) ([]EsperaTecnica, error) {
	var out []EsperaTecnica
	err := s.ler(ctx, func(tx *tx) error {
		if _, err := verOndaID(ctx, tx, onda); err != nil {
			return err
		}
		filtro := ""
		var args []any
		if ref != nil {
			filtro = " AND e.ref=?"
			args = []any{ref.Ref}
			if ref.Projeto != "" {
				filtro += " AND e.projeto=?"
				args = append(args, ref.Projeto)
			}
		}
		var err error
		out, err = s.esperasTx(ctx, tx, onda, filtro+" ORDER BY e.projeto,e.ref,e.ciclo,e.pr_url,e.rodada,e.id", args...)
		if err != nil {
			return err
		}
		// Anotações comuns não recebem ID técnico nem participam da verificação.
		rows, err := tx.QueryContext(ctx, `SELECT projeto,ref,ciclo,espera_motivo FROM us e WHERE onda_id=? AND espera_motivo IS NOT NULL`+filtro, append([]any{onda}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e := EsperaTecnica{OndaID: onda, Origem: "natureza_nao_informada"}
			if err := rows.Scan(&e.Projeto, &e.Ref, &e.Ciclo, &e.Motivo); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func autorEspera(ctx context.Context, coord string) string {
	if u, ok := UsuarioDoContexto(ctx); ok {
		return u.ID
	}
	return coord
}

func (s *Store) diarioEspera(ctx context.Context, tx *tx, coord, acao string, e EsperaTecnica, antes *ConducaoTecnica) error {
	detalhe := map[string]any{
		"espera_id": e.ID, "origem": e.Origem, "origem_id": e.OrigemID,
		"ciclo": e.Ciclo, "revisao": e.Revisao, "geracao": e.Geracao,
		"acao": acao, "autor": autorEspera(ctx, coord),
		"responsavel": e.Responsavel,
		"motivo":      e.Motivo, "proxima_acao": e.ProximaAcao,
		"condicao": e.Condicao, "reavaliar_em": e.ReavaliarEm,
		"evidencia": e.Evidencia,
	}
	if antes != nil {
		if antes.Motivo != e.Motivo {
			detalhe["motivo_antes"] = antes.Motivo
		}
		if antes.Responsavel != e.Responsavel {
			detalhe["responsavel_antes"] = antes.Responsavel
		}
		if antes.ProximaAcao != e.ProximaAcao {
			detalhe["proxima_acao_antes"] = antes.ProximaAcao
		}
		if antes.Condicao != e.Condicao {
			detalhe["condicao_antes"] = antes.Condicao
		}
		if !mesmoPrazo(antes.ReavaliarEm, e.ReavaliarEm) {
			detalhe["reavaliar_em_antes"] = antes.ReavaliarEm
		}
	}
	return s.registrar(ctx, tx, evento{coordenador: coord, ondaID: e.OndaID, projeto: e.Projeto, ref: e.Ref, tipo: "us.espera_tecnica", detalhe: detalhe})
}

func (s *Store) abrirEsperaTx(ctx context.Context, tx *tx, a usAlvo, e EsperaTecnica) (EsperaTecnica, error) {
	if err := e.validar(); err != nil {
		return e, err
	}
	if e.ReavaliarEm != nil && !e.ReavaliarEm.After(s.Now()) {
		return e, uso("prazo de reavaliação deve estar no futuro", "")
	}
	agora := s.agora()
	e.OndaID, e.Projeto, e.Ref = a.ondaID, a.Projeto, a.Ref
	e.Revisao, e.Geracao = 1, 1
	e.Autor, e.AbertaEm, e.AtualizadaEm = autorEspera(ctx, a.coordenador), agora, agora
	err := tx.QueryRowContext(ctx, `INSERT INTO espera_tecnica(onda_id,projeto,ref,ciclo,origem,origem_id,rodada,pr_url,classe,motivo,responsavel,proxima_acao,condicao,reavaliar_em,autor,aberta_em,atualizada_em)
 SELECT u.onda_id,u.projeto,u.ref,u.ciclo,?,?,?,?,?,?,?,?,?,?,?,?,? FROM us u JOIN onda o ON o.id=u.onda_id
 WHERE u.onda_id=? AND u.projeto=? AND u.ref=? AND u.ciclo=? AND o.encerrada_em IS NULL AND u.status<>'done'
 ON CONFLICT DO NOTHING RETURNING id`, e.Origem, e.OrigemID, e.Rodada, e.PRURL, e.Classe, e.Motivo, e.Responsavel, e.ProximaAcao, e.Condicao, e.ReavaliarEm, e.Autor, agora, agora, a.ondaID, a.Projeto, a.Ref, e.Ciclo).Scan(&e.ID)
	if semLinha(err) {
		return e, conflito("espera_divergente", "espera já aberta ou alvo não vigente", "consulte os impedimentos da onda")
	}
	if err != nil {
		return e, err
	}
	return e, s.diarioEspera(ctx, tx, a.coordenador, "aberta", e, nil)
}

func (s *Store) RegistrarEsperaTecnica(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoEspera) (EsperaTecnica, error) {
	return s.mutarEspera(ctx, coord, ref, p, "abrir")
}

func (s *Store) AtualizarEsperaTecnica(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoEspera) (EsperaTecnica, error) {
	return s.mutarEspera(ctx, coord, ref, p, "atualizada")
}

func (s *Store) ResolverEsperaTecnica(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoEspera) (EsperaTecnica, error) {
	return s.mutarEspera(ctx, coord, ref, p, "resolvida")
}

func (s *Store) mutarEspera(ctx context.Context, coord *Coordenador, ref refs.US, p PedidoEspera, acao string) (EsperaTecnica, error) {
	var out EsperaTecnica
	err := s.escrever(ctx, func(tx *tx) error {
		a, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		_, err = s.pedidoEsperaTx(ctx, tx, a, p, acao, &out)
		return err
	})
	return out, err
}

func (s *Store) pedidoEsperaTx(ctx context.Context, tx *tx, a usAlvo, p PedidoEspera, acao string, out *EsperaTecnica) (bool, error) {
	if err := textoEspera("chave", &p.Chave, 160); err != nil {
		return false, err
	}
	var vigente bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM us u JOIN onda o ON o.id=u.onda_id
 WHERE u.projeto=? AND u.ref=? AND u.onda_id=? AND u.ciclo=? AND o.encerrada_em IS NULL)`, a.Projeto, a.Ref, p.OndaID, p.Ciclo).Scan(&vigente); err != nil {
		return false, err
	}
	if !vigente || p.OndaID != a.ondaID || p.Ciclo <= 0 {
		return false, conflito("espera_divergente", "onda ou ciclo divergente", "")
	}
	if acao != "resolvida" {
		if err := p.validar(); err != nil {
			return false, err
		}
	}
	if p.Evidencia != "" || acao == "resolvida" {
		if err := textoEspera("evidência", &p.Evidencia, 500); err != nil {
			return false, err
		}
	}
	pedido, err := json.Marshal(p)
	if err != nil {
		return false, err
	}
	conteudo := acao + string(pedido)
	var gravado, resultado string
	err = tx.QueryRowContext(ctx, `SELECT pedido,resultado FROM operacao_espera WHERE onda_id=? AND projeto=? AND ref=? AND ciclo=? AND chave=?`, a.ondaID, a.Projeto, a.Ref, p.Ciclo, p.Chave).Scan(&gravado, &resultado)
	if err == nil {
		if gravado != conteudo {
			return false, conflito("chave_reutilizada", "chave já utilizada com outro conteúdo", "")
		}
		return false, json.Unmarshal([]byte(resultado), out)
	}
	if !semLinha(err) {
		return false, err
	}
	if acao == "abrir" || acao == "wait" {
		if p.ID != 0 || p.Revisao != 0 {
			return false, uso("abertura não aceita id ou revisão", "")
		}
		*out, err = s.abrirEsperaTx(ctx, tx, a, EsperaTecnica{ConducaoTecnica: p.ConducaoTecnica, Ciclo: p.Ciclo, Origem: "manual"})
	} else {
		lista, erro := s.esperasTx(ctx, tx, a.ondaID, `AND e.id=? AND e.projeto=? AND e.ref=? AND e.ciclo=? AND e.revisao=? AND e.encerrada_em IS NULL`, p.ID, a.Projeto, a.Ref, p.Ciclo, p.Revisao)
		if erro != nil {
			return false, erro
		}
		if len(lista) != 1 {
			return false, conflito("espera_divergente", "espera ou revisão não vigente", "consulte novamente")
		}
		*out, err = s.alterarEsperaTx(ctx, tx, a.coordenador, lista[0], p, acao)
	}
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO operacao_espera VALUES (?,?,?,?,?,?,?)`, a.ondaID, a.Projeto, a.Ref, p.Ciclo, p.Chave, conteudo, string(b))
	return true, err
}

func (s *Store) alterarEsperaTx(ctx context.Context, tx *tx, coord string, e EsperaTecnica, p PedidoEspera, acao string) (EsperaTecnica, error) {
	antes := e.ConducaoTecnica
	agora := s.agora()
	if acao == "atualizada" {
		if e.Legado && strings.EqualFold(p.Responsavel, "coordenador") {
			return e, uso("identifique o coordenador responsável", "")
		}
		mudou := e.Legado || e.Condicao != p.Condicao || !mesmoPrazo(e.ReavaliarEm, p.ReavaliarEm)
		if !mudou && e.Motivo == p.Motivo && e.Responsavel == p.Responsavel && e.ProximaAcao == p.ProximaAcao {
			// pedidoEsperaTx ainda memoriza o resultado pela chave recebida.
			return e, nil
		}
		if mudou {
			if !e.Legado && p.Evidencia == "" {
				return e, uso("justifique a reprogramação em --evidencia", "")
			}
			if p.ReavaliarEm != nil && !p.ReavaliarEm.After(s.Now()) {
				return e, uso("novo prazo deve estar no futuro", "")
			}
			e.Geracao++
			e.EscaladaEm = ""
			e.Legado = false
			e.Ausentes = nil
			e.Vencida = false
		}
		e.ConducaoTecnica = p.ConducaoTecnica
		if e.Origem == origemClasse {
			r, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao SET impedimento=?,responsavel=?,proxima_acao=?,atualizada_em=? WHERE id=? AND status='aberta' AND estagio='impedido' AND natureza='tecnica'`, e.Motivo, e.Responsavel, e.ProximaAcao, agora, e.OrigemID)
			if err != nil {
				return e, err
			}
			if n, _ := r.RowsAffected(); n != 1 {
				return e, conflito("origem_divergente", "classe não vigente", "")
			}
		}
	} else {
		e.EncerradaEm = agora
		e.Vencida = false
	}
	e.Evidencia = p.Evidencia
	e.Revisao++
	e.AtualizadaEm = agora
	_, err := tx.ExecContext(ctx, `UPDATE espera_tecnica SET revisao=?,geracao=?,atualizada_em=?,motivo=?,responsavel=?,proxima_acao=?,condicao=?,reavaliar_em=?,legado=?,escalada_em=NULLIF(?,''),encerrada_em=NULLIF(?,''),evidencia=? WHERE id=?`, e.Revisao, e.Geracao, agora, e.Motivo, e.Responsavel, e.ProximaAcao, e.Condicao, e.ReavaliarEm, e.Legado, e.EscaladaEm, e.EncerradaEm, e.Evidencia, e.ID)
	if err != nil {
		return e, err
	}
	return e, s.diarioEspera(ctx, tx, coord, acao, e, &antes)
}

func mesmoPrazo(a, b *time.Time) bool { return a == b || a != nil && b != nil && a.Equal(*b) }

func (s *Store) encerrarEsperasTx(ctx context.Context, tx *tx, onda int64, coord, motivo, filtro string, args ...any) error {
	if s.ultima < 33 {
		return nil
	}
	lista, err := s.esperasTx(ctx, tx, onda, "AND e.encerrada_em IS NULL "+filtro, args...)
	if err != nil {
		return err
	}
	for _, e := range lista {
		if _, err := s.alterarEsperaTx(ctx, tx, coord, e, PedidoEspera{Evidencia: motivo}, "encerrada"); err != nil {
			return err
		}
	}
	return nil
}

const pendenteEsperaSQL = `AND e.encerrada_em IS NULL AND e.escalada_em IS NULL AND (e.legado OR e.reavaliar_em<=?)
 AND EXISTS (SELECT 1 FROM us u JOIN onda o ON o.id=u.onda_id WHERE (u.onda_id,u.projeto,u.ref,u.ciclo)=(e.onda_id,e.projeto,e.ref,e.ciclo) AND o.encerrada_em IS NULL AND u.status<>'done')
 `

type chaveVerificacaoDaemon struct{}

// ComVerificacaoDaemon mantém a checagem da máquina nos RPCs de verificação
// do daemon. A recuperação manual do dono pode partir de outra máquina.
func ComVerificacaoDaemon(ctx context.Context) context.Context {
	return context.WithValue(ctx, chaveVerificacaoDaemon{}, true)
}

func validarVerificacao(ctx context.Context, tx *tx, onda int64) error {
	if err := operarOnda(ctx, tx, onda); err != nil {
		return err
	}
	if daemon, _ := ctx.Value(chaveVerificacaoDaemon{}).(bool); daemon {
		_, err := validarMaquinaDaOnda(ctx, tx, onda)
		return err
	}
	return nil
}

// VerificarEsperasTecnicas processa no máximo um lote por onda. A marca,
// o diário e o evento pertencem à mesma transação. A troca de responsável
// conserva a geração e a marca até uma reprogramação justificada.
func (s *Store) VerificarEsperasTecnicas(ctx context.Context, onda int64) ([]EventoAcompanhamento, error) {
	out := []EventoAcompanhamento{}
	// Evita tomar a trava global a cada consulta sem trabalho. A seleção
	// e a autorização são repetidas sob a trava antes do primeiro efeito.
	var pendente bool
	err := s.ler(ctx, func(tx *tx) error {
		if err := validarVerificacao(ctx, tx, onda); err != nil {
			return err
		}
		if s.ultima < 33 {
			return nil
		}
		return tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM espera_tecnica e WHERE e.onda_id=? `+pendenteEsperaSQL+`)`, onda, s.Now().UTC()).Scan(&pendente)
	})
	if err != nil || !pendente {
		return out, err
	}
	err = s.escrever(ctx, func(tx *tx) error {
		if err := validarVerificacao(ctx, tx, onda); err != nil {
			return err
		}
		var coord string
		if err := tx.QueryRowContext(ctx, `SELECT coordenador FROM onda WHERE id=?`, onda).Scan(&coord); err != nil {
			return err
		}
		lista, err := s.esperasTx(ctx, tx, onda, pendenteEsperaSQL+` ORDER BY e.id LIMIT 100`, s.Now().UTC())
		if err != nil {
			return err
		}
		for _, e := range lista {
			tipo := esperaVencida
			if e.Legado {
				tipo = esperaIncompleta
			}
			if _, err := tx.ExecContext(ctx, `UPDATE espera_tecnica SET escalada_em=? WHERE id=?`, s.agora(), e.ID); err != nil {
				return err
			}
			if err := s.diarioEspera(ctx, tx, coord, tipo, e, nil); err != nil {
				return err
			}
			ev, novo, err := s.emitirEventoAcompanhamentoTx(ctx, tx, novoEventoAcomp{
				chaveDedup: fmt.Sprintf("espera:%d:%d:%s", e.ID, e.Geracao, tipo),
				ondaID:     onda, projeto: e.Projeto, ref: e.Ref, ciclo: e.Ciclo, rodada: e.Rodada,
				tipo: tipo, origemTipo: OrigemAcompCentral,
				acaoPossivel: "reavaliar_impedimento",
				evidencia: map[string]any{"espera_id": e.ID, "geracao": e.Geracao, "coordenador": coord, "responsavel": e.Responsavel,
					"motivo": e.Motivo, "proxima_acao": e.ProximaAcao, "ausentes": e.Ausentes, "reavaliar_em": e.ReavaliarEm},
			})
			if err != nil {
				return err
			}
			if novo {
				out = append(out, ev)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func erroVetoTecnico() error {
	return conflito("impedimento_tecnico", "espera técnica ou classe bloqueada", "consulte orq us impedimento listar e resolva a origem antes de retomar")
}

const vetoUS = `EXISTS (SELECT 1 FROM veto_tecnico v WHERE (v.onda_id,v.projeto,v.ref,v.ciclo)=(us.onda_id,us.projeto,us.ref,us.ciclo))`

func validarSemEspera(ctx context.Context, tx *tx, projeto string, ref int) error {
	var bloqueada bool
	if err := tx.QueryRowContext(ctx, `SELECT `+vetoUS+` FROM us WHERE projeto=? AND ref=?`, projeto, ref).Scan(&bloqueada); err != nil {
		return err
	}
	if bloqueada {
		return erroVetoTecnico()
	}
	return nil
}

func (s *Store) esperaTransicaoTx(ctx context.Context, tx *tx, a usAlvo, tr TransicaoExecucao, p AtualizacaoTransicao) (bool, error) {
	if tr.TitularExecucao != p.TitularExecucao || tr.OndaID != a.ondaID {
		return false, conflito("transicao_divergente", "titular ou onda divergente", "")
	}
	if p.Motivo == nil {
		return false, uso("transição impedida exige motivo", "")
	}
	motivo := strings.TrimSpace(*p.Motivo)
	replay := tr.Estado == TransicaoImpedida && iguais(tr.Motivo, p.Motivo)
	c := ConducaoTecnica{Responsavel: a.coordenador, Motivo: motivo}
	switch motivo {
	case "impedimento_tecnico_pos_escalada":
		pr, errPR := normalizarPRURL(tr.PRURL)
		if errPR != nil {
			return false, conflito("classe_nao_impedida", "PR ausente ou inválida para a classe", "")
		}
		var n int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM revisao_classe_decisao d
 JOIN us u USING(onda_id,projeto,ref,ciclo) JOIN onda o ON o.id=d.onda_id
 WHERE d.onda_id=? AND d.projeto=? AND d.ref=? AND d.ciclo=? AND d.pr_url=?
 AND u.status<>'done' AND o.encerrada_em IS NULL AND d.status='aberta' AND d.estagio='impedido' AND d.natureza='tecnica'`, tr.OndaID, tr.Projeto, tr.Ref, tr.Ciclo, pr).Scan(&n)
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, conflito("classe_nao_impedida", "nenhuma classe impedida vigente para esta transição", "")
		}
		return replay, nil
	case "impedimento_sem_substituto_autorizado":
		c.ProximaAcao = "Revalidar o contrato de substituição"
		c.Condicao = "Seletor identifica executor substituto autorizado"
	case "impedimento_sem_revisor_independente_para_substituto":
		c.ProximaAcao = "Conferir independência do par"
		c.Condicao = "Seletor identifica revisor autorizado de família distinta"
	case "aprovacao_incompativel_com_achados_abertos":
		c.ProximaAcao = "Reconciliar parecer e achados"
		c.Condicao = "Parecer atualizado sem achados sérios ou bloqueantes abertos"
	case "aprovacao_replay_ignorado_ou_sha_divergente":
		c.ProximaAcao = "Conferir aprovação do head"
		c.Condicao = "SHA integral do parecer corresponde ao head vigente"
	default:
		return false, uso("motivo de transição impedida desconhecido", "")
	}
	if replay {
		var aberta bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM espera_tecnica e
 JOIN us u USING(onda_id,projeto,ref,ciclo) JOIN onda o ON o.id=e.onda_id
 WHERE e.onda_id=? AND e.projeto=? AND e.ref=? AND e.ciclo=? AND e.origem=? AND e.origem_id=?
 AND e.encerrada_em IS NULL AND o.encerrada_em IS NULL AND u.status<>'done')`,
			tr.OndaID, tr.Projeto, tr.Ref, tr.Ciclo, origemTransicao, tr.ID).Scan(&aberta)
		if err != nil || aberta {
			return aberta, err
		}
	}
	_, err := s.abrirEsperaTx(ctx, tx, a, EsperaTecnica{ConducaoTecnica: c, Ciclo: tr.Ciclo, Origem: origemTransicao, OrigemID: tr.ID, Rodada: tr.Rodada, PRURL: tr.PRURL})
	return false, err
}
