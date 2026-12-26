package central

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

const pendenciaVariantes = "decisão, redesenho ou análise pendente na PR"

// APIVariantes introduz a matriz e o alvo de revisão em AlvoDespacho.
const APIVariantes = 25

const CodigoVariantes = "validacao_variantes_incompleta"

type AlvoVariantes struct {
	Ciclo         int    `json:"ciclo"`
	Rodada        int    `json:"rodada"`
	PRURL         string `json:"pr_url"`
	SHA           string `json:"sha"`
	VersaoEntrega int    `json:"versao_entrega"`
}
type ProdutorVariantes struct {
	Rodada        int    `json:"rodada"`
	ReservaID     int64  `json:"reserva_id"`
	Geracao       int64  `json:"geracao"`
	RelatorioHash string `json:"relatorio_hash"`
}
type ProvaVariante struct {
	Classe    string  `json:"classe_causa"`
	Variante  string  `json:"variante"`
	Achados   []int64 `json:"achados"`
	Caso      string  `json:"caso"`
	Resultado string  `json:"resultado"`
	Evidencia string  `json:"evidencia"`
}
type LoteVariantes struct {
	AlvoVariantes
	Produtor ProdutorVariantes `json:"produtor"`
	Chave    string            `json:"chave"`
	Itens    []ProvaVariante   `json:"itens"`
}
type CoberturaVariante struct {
	Classe   string         `json:"classe_causa"`
	Variante string         `json:"variante"`
	Achados  []int64        `json:"achados"`
	Estado   string         `json:"estado"`
	Prova    *ProvaVariante `json:"prova,omitempty"`
	LoteID   int64          `json:"lote_id,omitempty"`
	Dispensa int            `json:"pendencia_dispensa,omitempty"`
}
type MatrizVariantes struct {
	AlvoVariantes
	Produtor    ProdutorVariantes   `json:"produtor"`
	TransicaoID int64               `json:"transicao_id,omitempty"`
	Historico   []AchadoRevisao     `json:"historico"`
	Rodadas     map[string][]int    `json:"rodadas_por_causa"`
	Variantes   []CoberturaVariante `json:"variantes"`
	Lacunas     []string            `json:"lacunas"`
	Completa    bool                `json:"cobertura_completa"`
	Aprovada    bool                `json:"pr_aprovada"`
}

func (m MatrizVariantes) Bloqueio() *BloqueioFluxo {
	if m.Aprovada {
		return &BloqueioFluxo{Codigo: "pr_ja_aprovada_mesmo_sha", Causa: "PR já aprovada no mesmo SHA"}
	}
	if len(m.Lacunas) == 0 {
		return nil
	}
	if slices.Contains(m.Lacunas, pendenciaVariantes) {
		return &BloqueioFluxo{Codigo: CodigoVariantes, Causa: m.PRURL + ": " + strings.Join(m.Lacunas, ", "), Recovery: "consulte orq us recorrencia e resolva a decisão, o impedimento ou a etapa técnica da PR"}
	}
	return &BloqueioFluxo{Codigo: CodigoVariantes, Causa: fmt.Sprintf("revisão %s %s r%d v%d: %s", m.PRURL, m.SHA, m.Rodada, m.VersaoEntrega, strings.Join(m.Lacunas, ", ")), Recovery: "registre a entrega com orq despacho transicao --origem implementacao, consulte orq us variantes e complete orq us validar-variantes --arquivo matriz.json"}
}
func (s *Store) ConsultarValidacaoVariantes(ctx context.Context, c *Coordenador, u refs.US, p AlvoVariantes) (out MatrizVariantes, err error) {
	err = s.ler(ctx, func(t *tx) error {
		a, e := resolverUS(ctx, t, u, c)
		if e != nil {
			return e
		}
		out, e = matrizTx(ctx, t, a, p)
		return e
	})
	return
}

// A guarda nunca recebe a lista de variantes do solicitante.
func matrizTx(ctx context.Context, t *tx, a usAlvo, p AlvoVariantes) (MatrizVariantes, error) {
	m := MatrizVariantes{AlvoVariantes: p, Rodadas: map[string][]int{}}
	var ciclo int
	if err := t.QueryRowContext(ctx, "SELECT ciclo FROM us WHERE projeto=? AND ref=?", a.Projeto, a.Ref).Scan(&ciclo); err != nil {
		return m, err
	}
	if p.Ciclo != 0 && p.Ciclo != ciclo {
		return m, conflito("ciclo_divergente", "ciclo da validação não é vigente", "")
	}
	m.Ciclo = ciclo
	m.SHA = strings.ToLower(strings.TrimSpace(p.SHA))
	if p.PRURL == "" {
		var recorrente bool
		if err := t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM revisao_achado WHERE projeto=? AND ref=? AND ciclo=? GROUP BY pr_url,classe_causa HAVING count(distinct rodada)>1)`, a.Projeto, a.Ref, ciclo).Scan(&recorrente); err != nil {
			return m, err
		}
		if recorrente {
			m.Lacunas = append(m.Lacunas, "informe PR, SHA e versão da entrega")
		} else {
			m.Completa = true
		}
		return m, nil
	}
	pr, err := normalizarPRURL(p.PRURL)
	if err != nil {
		return m, err
	}
	m.PRURL = pr
	var aprov string
	err = t.QueryRowContext(ctx, "SELECT sha FROM revisao_pr_aprovacao WHERE projeto=? AND ref=? AND ciclo=? AND pr_url=?", a.Projeto, a.Ref, ciclo, pr).Scan(&aprov)
	if err != nil && !semLinha(err) {
		return m, err
	}
	m.Aprovada = shasIguais(aprov, m.SHA)
	rows, err := t.QueryContext(ctx, `SELECT id,projeto,ref,onda_id,ciclo,rodada,pr_url,classe_causa,severidade,variante,sha,modelo,esforco,familia,regressao,falso_aceite,evidencia,registrado_em
 FROM revisao_achado WHERE projeto=? AND ref=? AND ciclo=? AND pr_url=? ORDER BY rodada,id`, a.Projeto, a.Ref, ciclo, pr)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		h, e := scanAchado(rows.Scan)
		if e != nil {
			return m, e
		}
		m.Historico = append(m.Historico, h)
		r := m.Rodadas[h.ClasseCausa]
		if len(r) == 0 || r[len(r)-1] != h.Rodada {
			m.Rodadas[h.ClasseCausa] = append(r, h.Rodada)
		}
	}
	if err = rows.Err(); err != nil {
		return m, err
	}
	pos := map[[2]string]int{}
	ultima := 0
	for _, h := range m.Historico {
		ultima = max(ultima, h.Rodada)
		if len(m.Rodadas[h.ClasseCausa]) < 2 {
			continue
		}
		k := [2]string{h.ClasseCausa, h.Variante}
		i, ok := pos[k]
		if !ok {
			i = len(m.Variantes)
			pos[k] = i
			m.Variantes = append(m.Variantes, CoberturaVariante{Classe: k[0], Variante: k[1], Estado: "ausente"})
		}
		m.Variantes[i].Achados = append(m.Variantes[i].Achados, h.ID)
	}
	if err = m.conferirHistorico(ctx, t, a, &ultima); err != nil {
		return m, err
	}
	if len(m.Variantes) == 0 {
		m.Completa = len(m.Lacunas) == 0
		return m, nil
	}
	slices.SortFunc(m.Variantes, func(x, y CoberturaVariante) int {
		if x.Classe != y.Classe {
			return strings.Compare(x.Classe, y.Classe)
		}
		return strings.Compare(x.Variante, y.Variante)
	})
	if err = m.entrega(ctx, t, a, ultima); err != nil {
		return m, err
	}
	if err = m.cobertura(ctx, t, a); err != nil {
		return m, err
	}
	for _, v := range m.Variantes {
		if v.Estado != "aprovado" && v.Estado != "dispensada" {
			m.Lacunas = append(m.Lacunas, v.Classe+"/"+v.Variante+" ("+v.Estado+")")
		}
	}
	var pendente bool
	if err = t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM revisao_classe_decisao
 WHERE projeto=? AND ref=? AND ciclo=? AND pr_url=? AND status='aberta' AND
 (natureza='decisao_humana' OR estagio IN (?,?,?)))`, a.Projeto, a.Ref, ciclo, pr, EstagioImpedido, EstagioRedesenhoTecnico, EstagioAnalisePendente).Scan(&pendente); err != nil {
		return m, err
	}
	if pendente {
		m.Lacunas = append(m.Lacunas, pendenciaVariantes)
	}
	m.Completa = len(m.Lacunas) == 0
	return m, nil
}

// As URLs históricas de transição podem conservar caixa, porta e esquema.
func (m *MatrizVariantes) entrega(ctx context.Context, t *tx, a usAlvo, ultima int) error {
	rows, err := t.QueryContext(ctx, `SELECT x.id,x.pr_url,x.rodada,x.sha,x.versao_entrega,coalesce(x.reserva_produtora_id,0),coalesce(x.reserva_produtora_geracao,0),coalesce(x.relatorio_hash,''),
 (d.id IS NOT NULL AND x.papel_produtor='implementacao' AND x.relatorio_disponivel_em IS NOT NULL)
 FROM transicao_execucao x LEFT JOIN despacho_controle d ON d.reserva_id=x.reserva_produtora_id AND d.geracao=x.reserva_produtora_geracao AND d.onda_id=x.onda_id AND d.projeto=x.projeto AND d.ref=x.ref AND d.ciclo=x.ciclo AND d.rodada=x.rodada AND d.papel='implementacao' AND d.conferido AND NOT d.divergencia AND coalesce(d.modelo_observado,'')<>''
 WHERE x.projeto=? AND x.ref=? AND x.ciclo=? AND x.onda_id=? AND x.origem_etapa='implementacao' AND x.estado NOT IN ('superada','impedida') AND x.veredito NOT IN ('falhou','bloqueada','devolvida') ORDER BY x.rodada DESC,x.versao_entrega DESC,x.id DESC`, a.Projeto, a.Ref, m.Ciclo, a.ondaID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var url, sha string
		var ver int
		var ok bool
		var prod ProdutorVariantes
		if err = rows.Scan(&id, &url, &prod.Rodada, &sha, &ver, &prod.ReservaID, &prod.Geracao, &prod.RelatorioHash, &ok); err != nil {
			return err
		}
		if pr, _ := refs.IdentidadePR(url); pr != m.PRURL {
			continue
		}
		prod.RelatorioHash = strings.ToLower(strings.TrimSpace(prod.RelatorioHash))
		digest, e := hex.DecodeString(prod.RelatorioHash)
		if ok && e == nil && len(digest) == sha256.Size && prod.Rodada > ultima && prod.Rodada <= m.Rodada && ver == m.VersaoEntrega && ehSHAIntegral(m.SHA) && strings.EqualFold(sha, m.SHA) {
			m.TransicaoID = id
			m.Produtor = prod
		}
		break
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if m.TransicaoID != 0 {
		entregas, e := t.QueryContext(ctx, `SELECT pr_url,sha,rodada,versao FROM entrega_rodada WHERE projeto=? AND ref=? AND ciclo=? AND onda_id=? AND rodada>=?`, a.Projeto, a.Ref, m.Ciclo, a.ondaID, m.Produtor.Rodada)
		if e != nil {
			return e
		}
		defer entregas.Close()
		existe := false
		for entregas.Next() {
			var url, sha string
			var r, v int
			if e = entregas.Scan(&url, &sha, &r, &v); e != nil {
				return e
			}
			if pr, _ := refs.IdentidadePR(url); pr != m.PRURL {
				continue
			}
			if r > m.Produtor.Rodada || v > m.VersaoEntrega || v == m.VersaoEntrega && !strings.EqualFold(sha, m.SHA) {
				existe = false
				break
			}
			if v == m.VersaoEntrega {
				existe = true
			}
		}
		if e = entregas.Err(); e != nil {
			return e
		}
		if !existe {
			m.TransicaoID = 0
		}
	}
	if m.TransicaoID == 0 {
		m.Lacunas = append(m.Lacunas, "entrega ausente, obsoleta ou sem relatório e executor conferido")
	}
	return nil
}

// A última prova da variante prevalece, mesmo se falhou. Um lote antigo
// reenviado não ganha um novo id. Não combinar subconjuntos de provas.
func (m *MatrizVariantes) cobertura(ctx context.Context, t *tx, a usAlvo) error {
	rows, err := t.QueryContext(ctx, `SELECT v.classe_causa,v.variante,l.id,v.caso,v.evidencia,v.resultado,l.transicao_id,l.rodada,json_agg(h.achado_id ORDER BY h.achado_id)
 FROM revisao_validacao_lote l JOIN transicao_execucao x ON x.id=l.transicao_id
 JOIN revisao_validacao_variante v ON v.lote_id=l.id
 JOIN revisao_validacao_achado h ON h.variante_id=v.id
 JOIN revisao_achado r ON r.id=h.achado_id
 WHERE x.projeto=? AND x.ref=? AND x.ciclo=? AND r.pr_url=?
 GROUP BY v.id,l.id ORDER BY l.id DESC`, a.Projeto, a.Ref, m.Ciclo, m.PRURL)
	if err != nil {
		return err
	}
	defer rows.Close()
	porChave := map[[2]string]*CoberturaVariante{}
	for i := range m.Variantes {
		v := &m.Variantes[i]
		slices.Sort(v.Achados)
		porChave[[2]string{v.Classe, v.Variante}] = v
	}
	for rows.Next() {
		var c, v, r, caso, evidencia string
		var id, tr int64
		var rodada int
		var ids []int64
		var raw []byte
		if err = rows.Scan(&c, &v, &id, &caso, &evidencia, &r, &tr, &rodada, &raw); err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &ids); err != nil {
			return err
		}
		item := porChave[[2]string{c, v}]
		if item == nil {
			continue
		}
		if item.Estado == "ausente" {
			item.Estado = "obsoleta"
		}
		if tr != m.TransicaoID || rodada != m.Rodada || item.LoteID != 0 {
			continue
		}
		item.LoteID = id
		item.Prova = &ProvaVariante{Classe: c, Variante: v, Achados: ids, Caso: caso, Resultado: r, Evidencia: evidencia}
		if slices.Equal(ids, item.Achados) {
			item.Estado = r
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// A resposta humana deve citar exatamente a variante e os ids superados.
	dec, err := t.QueryContext(ctx, `SELECT d.classe_causa,d.pendencia_numero,coalesce(CASE WHEN d.pendencia_item_codigo IS NULL THEN p.resposta ELSE i.resposta_texto END,'')
 FROM revisao_classe_decisao d JOIN pendencia p ON p.projeto=d.projeto AND p.ref=d.ref AND p.numero=d.pendencia_numero
 LEFT JOIN pendencia_item i ON i.projeto=d.projeto AND i.ref=d.ref AND i.pendencia_numero=d.pendencia_numero AND i.item_codigo=d.pendencia_item_codigo AND i.resposta_versao=d.pendencia_item_versao AND NOT i.divergencia_pos_consumo
 WHERE d.projeto=? AND d.ref=? AND d.ciclo=? AND d.pr_url=? AND d.natureza='decisao_humana' AND d.status='resolvida' ORDER BY d.id`, a.Projeto, a.Ref, m.Ciclo, m.PRURL)
	if err != nil {
		return err
	}
	defer dec.Close()
	for dec.Next() {
		var c, resp string
		var num int
		if err = dec.Scan(&c, &num, &resp); err != nil {
			return err
		}
		for _, v := range porChave {
			if v.Classe != c {
				continue
			}
			ids, _ := json.Marshal(v.Achados)
			if slices.Contains(strings.Split(resp, "\n"), fmt.Sprintf("Dispensar %s %s", ids, v.Variante)) {
				v.Estado = "dispensada"
				v.Dispensa = num
			}
		}
	}
	return dec.Err()
}

func validarLote(l *LoteVariantes) error {
	l.Chave = strings.TrimSpace(l.Chave)
	l.Produtor.RelatorioHash = strings.ToLower(strings.TrimSpace(l.Produtor.RelatorioHash))
	if l.Ciclo < 1 || l.Rodada < 1 || l.VersaoEntrega < 1 || l.PRURL == "" || !ehSHAIntegral(strings.ToLower(l.SHA)) || len(l.Itens) == 0 || len(l.Itens) > 256 || !textoProva(l.Chave, 128) {
		return uso("alvo, chave ou quantidade de provas inválida", "informe ciclo, rodada, PR, SHA integral, versão e 1 a 256 itens")
	}
	vistos := map[[2]string]bool{}
	for i := range l.Itens {
		p := &l.Itens[i]
		c, err := normalizarClasseCausa(p.Classe)
		if err != nil {
			return err
		}
		p.Classe = c
		p.Variante = strings.TrimSpace(p.Variante)
		p.Caso = strings.TrimSpace(p.Caso)
		p.Evidencia = strings.TrimSpace(p.Evidencia)
		k := [2]string{c, p.Variante}
		if vistos[k] || !textoProva(p.Variante, 4096) || !textoProva(p.Caso, 2048) || !textoProva(p.Evidencia, 4096) || len(p.Achados) == 0 || (p.Resultado != "aprovado" && p.Resultado != "falhou") {
			return uso(fmt.Sprintf("prova %d incompleta, inválida ou duplicada", i+1), "informe caso, resultado aprovado/falhou, evidência e todos os ids")
		}
		vistos[k] = true
		p.Achados = slices.Clone(p.Achados)
		slices.Sort(p.Achados)
	}
	return nil
}
func textoProva(s string, n int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= n && utf8.ValidString(s) && !temControle(s)
}

func (s *Store) RegistrarValidacaoVariantes(ctx context.Context, c *Coordenador, u refs.US, l LoteVariantes) (out MatrizVariantes, err error) {
	l.Itens = slices.Clone(l.Itens)
	if err = validarLote(&l); err != nil {
		return
	}
	err = s.escrever(ctx, func(t *tx) error {
		a, e := operarUS(ctx, t, u, c)
		if e != nil {
			return e
		}
		if _, e = validarMaquinaDaOnda(ctx, t, a.ondaID); e != nil {
			return e
		}
		m, e := matrizTx(ctx, t, a, l.AlvoVariantes)
		if e != nil {
			return e
		}
		if m.TransicaoID == 0 || l.Produtor != m.Produtor {
			return conflito(CodigoVariantes, "entrega ou produtor sem correspondência", "confira a transição de implementação e o hash do relatório finalizado")
		}
		l.AlvoVariantes = m.AlvoVariantes
		b, e := json.Marshal(l)
		if e != nil {
			return e
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(b))
		usr, _ := UsuarioDoContexto(ctx)
		if usr.ID == "" {
			usr.ID = autor(c, a)
		}
		var id int64
		e = t.QueryRowContext(ctx, `INSERT INTO revisao_validacao_lote(transicao_id,rodada,chave,autor,conteudo,criado_em) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING RETURNING id`, m.TransicaoID, m.Rodada, l.Chave, usr.ID, digest, s.agora()).Scan(&id)
		if semLinha(e) {
			var antes string
			if e = t.QueryRowContext(ctx, "SELECT conteudo FROM revisao_validacao_lote WHERE transicao_id=? AND rodada=? AND chave=?", m.TransicaoID, m.Rodada, l.Chave).Scan(&antes); e != nil {
				return e
			}
			if antes != digest {
				return conflito(CodigoChaveIdempotenteDiv, "lote de validação divergente", "use outra chave para um novo resultado")
			}
			out = m
			return nil
		}
		if e != nil {
			return e
		}
		for _, p := range l.Itens {
			if !slices.ContainsFunc(m.Variantes, func(v CoberturaVariante) bool {
				return v.Classe == p.Classe && v.Variante == p.Variante && slices.Equal(v.Achados, p.Achados)
			}) {
				return conflito(CodigoVariantes, "variante alheia ou conjunto de achados incompleto", "consulte orq us variantes")
			}
			// A mesma prova não pode ser reciclada para outra variante,
			// mesmo se o segundo item chegar em lote separado.
			var reutilizada bool
			if e = t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM revisao_validacao_variante v
 JOIN revisao_validacao_lote l ON l.id=v.lote_id
 WHERE l.transicao_id=? AND l.rodada=? AND lower(btrim(v.caso))=lower(?) AND lower(btrim(v.evidencia))=lower(?) AND (v.classe_causa<>? OR v.variante<>?))`, m.TransicaoID, m.Rodada, p.Caso, p.Evidencia, p.Classe, p.Variante).Scan(&reutilizada); e != nil {
				return e
			}
			if reutilizada {
				return conflito(CodigoVariantes, "mesmo caso e evidência usados para variantes distintas", "registre prova independente por variante")
			}
			var vid int64
			if e = t.QueryRowContext(ctx, `INSERT INTO revisao_validacao_variante(lote_id,classe_causa,variante,caso,resultado,evidencia) VALUES(?,?,?,?,?,?) RETURNING id`, id, p.Classe, p.Variante, p.Caso, p.Resultado, p.Evidencia).Scan(&vid); e != nil {
				return e
			}
			for _, h := range p.Achados {
				if _, e = t.ExecContext(ctx, "INSERT INTO revisao_validacao_achado(variante_id,achado_id) VALUES(?,?)", vid, h); e != nil {
					return e
				}
			}
		}
		if e = s.registrar(ctx, t, evento{coordenador: autor(c, a), ondaID: a.ondaID, projeto: a.Projeto, ref: a.Ref, tipo: "revisao.variantes_validadas", detalhe: map[string]any{"lote_id": id, "rodada": m.Rodada, "ciclo": m.Ciclo, "quantidade": len(l.Itens)}}); e != nil {
			return e
		}
		out, e = matrizTx(ctx, t, a, l.AlvoVariantes)
		return e
	})
	return
}

func exigirVariantes(ctx context.Context, t *tx, a usAlvo, p AlvoVariantes) error {
	m, e := matrizTx(ctx, t, a, p)
	if e != nil {
		return e
	}
	if b := m.Bloqueio(); b != nil {
		return conflito(b.Codigo, b.Causa, b.Recovery)
	}
	return nil
}

func conferirAlvoRevisao(ctx context.Context, t *tx, res int64, origem *int64, p AlvoVariantes) error {
	var pr, sha string
	var v int
	err := t.QueryRowContext(ctx, "SELECT coalesce(revisao_pr,''),sha,coalesce(revisao_versao,0) FROM despacho_controle WHERE reserva_id=?", res).Scan(&pr, &sha, &v)
	if err != nil && !semLinha(err) {
		return err
	}
	if pr != "" && (pr != p.PRURL || v != p.VersaoEntrega || !strings.EqualFold(sha, p.SHA)) {
		return conflito("controle_despacho_divergente", "alvo da revisão diverge do contrato", "")
	}
	if origem != nil {
		var rodada int
		if err = t.QueryRowContext(ctx, "SELECT pr_url,sha,versao_entrega,rodada FROM transicao_execucao WHERE id=? AND origem_etapa='implementacao'", *origem).Scan(&pr, &sha, &v, &rodada); err != nil {
			return err
		}
		canon, e := refs.IdentidadePR(pr)
		if e != nil || canon != p.PRURL || v != p.VersaoEntrega || !strings.EqualFold(sha, p.SHA) || rodada > p.Rodada {
			return conflito("transicao_origem_divergente", "alvo da revisão diverge da entrega", "")
		}
	}
	return nil
}

func validarRetomadaRevisao(ctx context.Context, t *tx, a usAlvo, ciclo, rodada int, res *int64, pr, sha *string, ver *int) error {
	p := AlvoVariantes{Ciclo: ciclo, Rodada: rodada}
	if pr != nil {
		var err error
		p.PRURL, err = normalizarPRURL(*pr)
		if err != nil {
			return err
		}
	}
	if sha != nil {
		p.SHA = *sha
	}
	if ver != nil {
		p.VersaoEntrega = *ver
	}
	if res != nil {
		var url, head string
		var v int
		err := t.QueryRowContext(ctx, `SELECT coalesce(nullif(d.pr_url,''),c.revisao_pr,''),coalesce(nullif(d.sha,''),c.sha),coalesce(CASE WHEN d.pr_url<>'' THEN d.versao_entrega END,c.revisao_versao,0)
 FROM despacho_controle c LEFT JOIN despacho_execucao d ON d.reserva_id=c.reserva_id AND d.papel=c.papel AND d.estado NOT IN ('superado','cancelado')
 WHERE c.reserva_id=? AND c.papel='revisao' AND c.ciclo=? AND c.rodada=? ORDER BY d.id DESC LIMIT 1`, *res, ciclo, rodada).Scan(&url, &head, &v)
		if err != nil && !semLinha(err) {
			return err
		}
		if url != "" {
			id, e := normalizarPRURL(url)
			if e != nil {
				return e
			}
			if pr != nil && id != p.PRURL || sha != nil && head != p.SHA && !shasIguais(head, p.SHA) || ver != nil && v != *ver {
				return conflito(CodigoVariantes, "retomada diverge do alvo autorizado", "confira o despacho de revisão")
			}
			p.PRURL = id
			p.SHA = head
			p.VersaoEntrega = v
		}
	}
	return exigirVariantes(ctx, t, a, p)
}

// Uma queda durante o registro individual não pode transformar uma lista
// parcialmente ingerida em cobertura completa. Totais legados sem lista não
// permitem deduzir a causa nem a identidade das variantes.
func (m *MatrizVariantes) conferirHistorico(ctx context.Context, t *tx, a usAlvo, ultima *int) error {
	rows, err := t.QueryContext(ctx, `SELECT rodada,pr_url,coalesce(achados_json,'') FROM transicao_execucao
 WHERE projeto=? AND ref=? AND ciclo=? AND origem_etapa='revisao' AND estado<>'superada' ORDER BY rodada,id`, a.Projeto, a.Ref, m.Ciclo)
	if err != nil {
		return err
	}
	defer rows.Close()
	type chave struct {
		rodada                       int
		classe, variante, severidade string
	}
	registrados := map[chave]bool{}
	for _, h := range m.Historico {
		registrados[chave{h.Rodada, h.ClasseCausa, h.Variante, h.Severidade}] = true
	}
	for rows.Next() {
		var rodada int
		var url, raw string
		if err = rows.Scan(&rodada, &url, &raw); err != nil {
			return err
		}
		if id, _ := refs.IdentidadePR(url); id != m.PRURL {
			continue
		}
		*ultima = max(*ultima, rodada)
		if raw == "" {
			continue
		}
		var dados struct {
			Contagem *AchadosRevisao `json:"contagem"`
			Itens    []struct {
				Classe     string `json:"classe_causa"`
				Variante   string `json:"variante"`
				Severidade string `json:"severidade"`
			} `json:"itens"`
		}
		if err = json.Unmarshal([]byte(raw), &dados); err != nil {
			return err
		}
		if len(dados.Itens) == 0 {
			continue
		}
		var cont AchadosRevisao
		vistos := map[chave]bool{}
		for _, v := range dados.Itens {
			sev := strings.ToLower(strings.TrimSpace(v.Severidade))
			switch sev {
			case "bloqueante":
				cont.Bloqueante++
			case "menor":
				cont.Menor++
			case "serio", "sério":
				sev = "serio"
				cont.Serio++
			}
			k := chave{rodada, strings.ToLower(strings.TrimSpace(v.Classe)), strings.TrimSpace(v.Variante), sev}
			if !registrados[k] || vistos[k] {
				m.Lacunas = append(m.Lacunas, fmt.Sprintf("R%d: confira o registro de %s/%s", rodada, k.classe, k.variante))
			}
			vistos[k] = true
		}
		if dados.Contagem != nil && *dados.Contagem != cont {
			m.Lacunas = append(m.Lacunas, fmt.Sprintf("R%d: lista de achados diverge da contagem", rodada))
		}
	}
	return rows.Err()
}
