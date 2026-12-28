package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

var (
	reItemCodigo              = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)
	reTituloAutorizacaoRodada = regexp.MustCompile(`^Autorizar somente a R([1-9][0-9]*)$`)
)

// LotePendencia identifica o escopo fechado de uma pendência consolidada (PR, ciclo, rodada).
type LotePendencia struct {
	PRURL  string `json:"pr_url"`
	Ciclo  int    `json:"ciclo"`
	Rodada int    `json:"rodada"`
}

// ItemPendencia é um ponto individual dentro de uma pendência consolidada, com opções,
// resposta, versão e estado de consumo próprios.
type ItemPendencia struct {
	Codigo                string  `json:"codigo"`
	Ordem                 int     `json:"ordem"`
	Titulo                string  `json:"titulo"`
	ClasseCausa           *string `json:"classe_causa,omitempty"`
	EscaladaCodigo        *string `json:"escalada_codigo,omitempty"`
	Efeito                string  `json:"efeito"`
	Recomendacao          string  `json:"recomendacao"`
	Opcoes                []Opcao `json:"opcoes"`
	RespostaOpcao         *int    `json:"resposta_opcao,omitempty"`
	RespostaTexto         *string `json:"resposta_texto,omitempty"`
	RespondidaEm          *string `json:"respondida_em,omitempty"`
	RespondidaPor         *string `json:"respondida_por,omitempty"`
	RespostaVersao        int     `json:"resposta_versao"`
	AvisadaVersao         int     `json:"avisada_versao,omitempty"`
	ConsumidaEm           *string `json:"consumida_em,omitempty"`
	ConsumidaVersao       *int    `json:"consumida_versao,omitempty"`
	DivergenciaPosConsumo bool    `json:"divergencia_pos_consumo,omitempty"`
}

// NovoItemPendencia é a entrada para criar um item de pendência consolidada.
type NovoItemPendencia struct {
	Codigo         string  `json:"codigo"`
	Titulo         string  `json:"titulo"`
	ClasseCausa    *string `json:"classe_causa,omitempty"`
	EscaladaCodigo *string `json:"escalada_codigo,omitempty"`
	Efeito         string  `json:"efeito"`
	Recomendacao   string  `json:"recomendacao"`
	Opcoes         []Opcao `json:"opcoes"`
}

// RespostaItem é a escolha para um item específico de uma pendência consolidada.
type RespostaItem struct {
	Codigo         string `json:"codigo"`
	Opcao          *int   `json:"opcao,omitempty"`
	Texto          string `json:"texto,omitempty"`
	VersaoEsperada *int   `json:"versao_esperada,omitempty"`
}

// PedidoRespostaItens agrupa respostas parciais ou completas por item.
type PedidoRespostaItens struct {
	Por   string         `json:"por"`
	Itens []RespostaItem `json:"itens"`
}

func calcularHashFechamentoLote(lote LotePendencia, itens []NovoItemPendencia) string {
	ord := make([]NovoItemPendencia, len(itens))
	copy(ord, itens)
	sort.Slice(ord, func(i, j int) bool { return ord[i].Codigo < ord[j].Codigo })
	b, _ := json.Marshal(struct {
		Lote  LotePendencia
		Itens []NovoItemPendencia
	}{lote, ord})
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func validarItensLote(lote *LotePendencia, itens []NovoItemPendencia) error {
	if lote == nil {
		return uso("pendência em lote exige pr_url, ciclo e rodada", "")
	}
	var err error
	if lote.PRURL, err = normalizarPRURL(lote.PRURL); err != nil {
		return err
	}
	if lote.Ciclo < 1 {
		return uso("lote.ciclo precisa ser 1 ou mais", "")
	}
	if lote.Rodada < 1 {
		return uso("lote.rodada precisa ser 1 ou mais", "")
	}
	if len(itens) == 0 {
		return uso("pendência consolidada precisa de ao menos 1 item", "")
	}
	vistos := map[string]bool{}
	for i := range itens {
		it := &itens[i]
		it.Codigo = strings.ToLower(strings.TrimSpace(it.Codigo))
		if !reItemCodigo.MatchString(it.Codigo) {
			return uso(fmt.Sprintf("item %d: codigo %q inválido", i+1, it.Codigo), "")
		}
		if vistos[it.Codigo] {
			return uso(fmt.Sprintf("item %q duplicado no lote", it.Codigo), "")
		}
		vistos[it.Codigo] = true
		if err := linhaValida("item "+it.Codigo+": titulo", it.Titulo, limiteTitulo, true); err != nil {
			return err
		}
		if err := TextoLivreValido("item "+it.Codigo+": efeito", strings.TrimSpace(it.Efeito), limiteDescOp); err != nil || strings.TrimSpace(it.Efeito) == "" {
			return uso("item "+it.Codigo+": efeito obrigatório", "")
		}
		if err := TextoLivreValido("item "+it.Codigo+": recomendacao", strings.TrimSpace(it.Recomendacao), limiteDescOp); err != nil || strings.TrimSpace(it.Recomendacao) == "" {
			return uso("item "+it.Codigo+": recomendacao obrigatória", "")
		}
		if it.ClasseCausa != nil && strings.TrimSpace(*it.ClasseCausa) != "" {
			c, err := normalizarClasseCausa(*it.ClasseCausa)
			if err != nil {
				return err
			}
			it.ClasseCausa = &c
		}
		if it.EscaladaCodigo != nil {
			e := strings.ToLower(strings.TrimSpace(*it.EscaladaCodigo))
			if e == "" {
				it.EscaladaCodigo = nil
			} else {
				it.EscaladaCodigo = &e
			}
		}
		if _, err := ValidarOpcoes("decisao", it.Opcoes); err != nil {
			return uso(fmt.Sprintf("item %s: %v", it.Codigo, output.AsError(err).Cause), "")
		}
	}
	return nil
}

// carregarItensPendencias preenche p.Itens para todas as pendências marcadas como lote.
func carregarItensPendencias(ctx context.Context, q querier, ps []Pendencia) error {
	for i := range ps {
		if !ps[i].EhLote {
			continue
		}
		us := ps[i].RefUS()
		rows, err := q.QueryContext(ctx, `SELECT item_codigo, ordem, titulo, classe_causa, escalada_codigo, efeito, recomendacao, opcoes,
			resposta_opcao, resposta_texto, respondida_em, respondida_por, resposta_versao, avisada_versao, consumida_em, consumida_versao, divergencia_pos_consumo
			FROM pendencia_item
			WHERE projeto = ? AND ref = ? AND pendencia_numero = ?
			ORDER BY ordem, id`, us.Projeto, us.Ref, ps[i].Numero)
		if err != nil {
			return err
		}
		itens := []ItemPendencia{}
		for rows.Next() {
			var it ItemPendencia
			var opJSON string
			if err := rows.Scan(&it.Codigo, &it.Ordem, &it.Titulo, &it.ClasseCausa, &it.EscaladaCodigo, &it.Efeito, &it.Recomendacao, &opJSON,
				&it.RespostaOpcao, &it.RespostaTexto, &it.RespondidaEm, &it.RespondidaPor, &it.RespostaVersao, &it.AvisadaVersao, &it.ConsumidaEm, &it.ConsumidaVersao, &it.DivergenciaPosConsumo); err != nil {
				rows.Close()
				return err
			}
			it.Opcoes = decodificarOpcoes(&opJSON)
			itens = append(itens, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ps[i].Itens = itens
	}
	return nil
}

// ResponderItensPendencia grava respostas individuais (parciais ou completas) para itens de uma
// pendência consolidada, preservando respostas anteriores, negando edições obsoletas, mantendo
// bloqueados itens sem resposta e protegendo fatos já consumados (US #158 C3).
func (s *Store) ResponderItensPendencia(ctx context.Context, coord *Coordenador, p refs.Pend, req PedidoRespostaItens) (Pendencia, error) {
	if len(req.Itens) == 0 {
		return Pendencia{}, uso("informe ao menos um item para responder", "")
	}
	quem, autenticado := UsuarioDoContexto(ctx)
	por := strings.TrimSpace(req.Por)
	if por == "" {
		if autenticado {
			por = quem.ID
		} else {
			por = PorChat
		}
	}
	if autenticado && por != PorChat {
		por = quem.ID
	}
	if err := linhaValida("respondida_por", por, limiteAutor, true); err != nil {
		return Pendencia{}, err
	}

	var alvo usAlvo
	err := s.escrever(ctx, func(tx *tx) error {
		var err error
		if alvo, err = resolverUS(ctx, tx, p.US, coord); err != nil {
			return err
		}
		porEfetivo := por
		if porEfetivo == PorChat && !ehDono(ctx, alvo.dono) {
			porEfetivo = quem.ID
		}
		id := refs.PendID(alvo.Ref, p.Numero)
		var aberta, ehLote bool
		err = tx.QueryRowContext(ctx, `SELECT aberta, eh_lote FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`,
			alvo.Projeto, alvo.Ref, p.Numero).Scan(&aberta, &ehLote)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("%s não existe em %s", id, alvo.Chave()), "")
		}
		if err != nil {
			return err
		}
		if !aberta {
			return conflito("pendencia_resolvida", id+" já foi resolvida; a resposta não muda mais", "")
		}
		if !ehLote {
			return uso(id+" não é uma pendência consolidada em lote", "use ResponderPendencia / orq pend responder sem --item")
		}

		agora := s.agora()
		mudouAlgum := false
		alteradosLog := []map[string]any{}

		for _, ri := range req.Itens {
			cod := strings.ToLower(strings.TrimSpace(ri.Codigo))
			texto := strings.ReplaceAll(strings.TrimSpace(ri.Texto), "\r\n", "\n")
			if err := TextoLivreValido("resposta", texto, LimiteResposta); err != nil {
				return err
			}
			var opJSON string
			var opAntes *int
			var txtAntes, respEmAntes, respPorAntes, consEm *string
			var verAntes int
			var consVer *int
			errIt := tx.QueryRowContext(ctx, `SELECT opcoes, resposta_opcao, resposta_texto, respondida_em, respondida_por, resposta_versao, consumida_em, consumida_versao
				FROM pendencia_item WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ?`,
				alvo.Projeto, alvo.Ref, p.Numero, cod).Scan(&opJSON, &opAntes, &txtAntes, &respEmAntes, &respPorAntes, &verAntes, &consEm, &consVer)
			if semLinha(errIt) {
				return naoEncontrado(fmt.Sprintf("item %q não existe em %s", cod, id), "")
			}
			if errIt != nil {
				return errIt
			}
			opcoes := decodificarOpcoes(&opJSON)
			var escolhida Opcao
			if len(opcoes) > 0 {
				if ri.Opcao == nil {
					return uso(fmt.Sprintf("%s item %q exige --opcao", id, cod), "ids válidos: "+idsDasOpcoes(opcoes))
				}
				var ok bool
				if escolhida, ok = achar(opcoes, *ri.Opcao); !ok {
					return uso(fmt.Sprintf("%s item %q não tem a opção %d", id, cod, *ri.Opcao), "ids válidos: "+idsDasOpcoes(opcoes))
				}
			} else if ri.Opcao != nil || texto == "" {
				return uso(fmt.Sprintf("%s item %q exige texto de resposta", id, cod), "")
			}

			// S3: checa igualdade idêntica ANTES de rejeitar versão — retry idêntico (inclusive
			// com VersaoEsperada = verAntes-1 após sucesso) preserva versão sem falhar!
			mesmaOp := (opAntes == nil && ri.Opcao == nil) || (opAntes != nil && ri.Opcao != nil && *opAntes == *ri.Opcao)
			txtAntesStr := ""
			if txtAntes != nil {
				txtAntesStr = *txtAntes
			}
			if respEmAntes != nil && mesmaOp && txtAntesStr == texto {
				if ri.VersaoEsperada == nil || *ri.VersaoEsperada == verAntes || *ri.VersaoEsperada == verAntes-1 {
					continue
				}
			}
			// S3: exige versão esperada explícita ao editar item já respondido (protege contra sobrescrita cega).
			if verAntes > 0 && ri.VersaoEsperada == nil {
				return conflito("versao_obrigatoria_na_edicao", fmt.Sprintf("item %q de %s já está na versão %d; informe a versão esperada ao alterar", cod, id, verAntes), "releia a pendência e passe --item "+cod+"=<opcao>:"+fmt.Sprint(verAntes))
			}
			if ri.VersaoEsperada != nil && verAntes != *ri.VersaoEsperada {
				return conflito("edicao_obsoleta", fmt.Sprintf("item %q de %s está na versão %d (esperada %d)", cod, id, verAntes, *ri.VersaoEsperada), "releia a pendência antes de editar")
			}

			mudouAlgum = true
			novaVer := verAntes + 1
			divPosConsumo := consEm != nil
			avisadaVer := 0
			if porEfetivo == PorChat {
				// B5: PorChat marca como avisado SOMENTE este item, nunca os demais itens pendentes!
				avisadaVer = novaVer
			}
			if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item
				SET resposta_opcao = ?, resposta_texto = ?, respondida_em = ?, respondida_por = ?, resposta_versao = ?,
				    avisada_versao = CASE WHEN ? > 0 THEN ? ELSE avisada_versao END,
				    divergencia_pos_consumo = CASE WHEN consumida_em IS NOT NULL THEN TRUE ELSE divergencia_pos_consumo END
				WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ?`,
				ri.Opcao, nulo(texto), agora, porEfetivo, novaVer, avisadaVer, avisadaVer, alvo.Projeto, alvo.Ref, p.Numero, cod); err != nil {
				return err
			}
			// B4: mudança real ANTES do despacho/consumo invalida eventual conclusão anterior do episódio vinculado.
			if !divPosConsumo {
				if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
					SET status = ?, estagio = ?, decisao_em = NULL, rodada_decisao = NULL, pendencia_item_versao = NULL, atualizada_em = ?
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND pendencia_item_codigo = ? AND status = ?`,
					StatusDecisaoClasseAberta, EstagioAguardandoDecisao, agora, alvo.Projeto, alvo.Ref, p.Numero, cod, StatusDecisaoClasseResolvida); err != nil {
					return err
				}
			}
			entry := map[string]any{
				"item":                    cod,
				"opcao":                   ri.Opcao,
				"titulo_opcao":            escolhida.Titulo,
				"texto":                   nulo(texto),
				"versao":                  novaVer,
				"divergencia_pos_consumo": divPosConsumo,
			}
			if respEmAntes != nil {
				entry["anterior"] = map[string]any{
					"opcao":  opAntes,
					"texto":  txtAntes,
					"por":    respPorAntes,
					"em":     respEmAntes,
					"versao": verAntes,
				}
			}
			alteradosLog = append(alteradosLog, entry)
		}

		if !mudouAlgum {
			return nil
		}

		// Verifica se TODOS os itens agora têm resposta e se ainda há algum item pendente de aviso.
		var faltantes, pendentesAviso int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
			WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND respondida_em IS NULL`,
			alvo.Projeto, alvo.Ref, p.Numero).Scan(&faltantes); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
			WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
			alvo.Projeto, alvo.Ref, p.Numero).Scan(&pendentesAviso); err != nil {
			return err
		}
		var respondidaEmPai any
		if faltantes == 0 {
			respondidaEmPai = agora
		}
		var avisada any
		if pendentesAviso == 0 {
			avisada = agora
		}
		var novaVersaoPai int
		if err := tx.QueryRowContext(ctx, `UPDATE pendencia
			SET respondida_em = COALESCE(?, respondida_em), respondida_por = ?, avisada_em = ?, aviso_falhou_em = NULL, resposta_versao = resposta_versao + 1
			WHERE projeto = ? AND ref = ? AND numero = ? RETURNING resposta_versao`,
			respondidaEmPai, porEfetivo, avisada, alvo.Projeto, alvo.Ref, p.Numero).Scan(&novaVersaoPai); err != nil {
			return err
		}
		if err := s.registrar(ctx, tx, evento{
			coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
			tipo: "pend.itens_responder",
			detalhe: map[string]any{
				"id":        id,
				"por":       porEfetivo,
				"itens":     alteradosLog,
				"faltantes": faltantes,
			},
		}); err != nil {
			return err
		}
		itensVer := map[string]int{}
		for _, ent := range alteradosLog {
			cod, _ := ent["item"].(string)
			ver, _ := ent["versao"].(int)
			if cod != "" && ver > 0 {
				itensVer[cod] = ver
			}
		}
		return s.emitirPendenciaRespondidaTx(ctx, tx, alvo.ondaID, alvo.Projeto, alvo.Ref, cicloDaUSTx(ctx, tx, alvo.Projeto, alvo.Ref), p.Numero, true, novaVersaoPai, itensVer, porEfetivo)
	})
	if err != nil {
		return Pendencia{}, err
	}
	return s.verPendencia(ctx, alvo.US, p.Numero)
}

type itemAutorizadoLote struct {
	PendenciaNumero int    `json:"pendencia_numero"`
	ItemCodigo      string `json:"item_codigo"`
	Versao          int    `json:"versao"`
}

// capturarItensAutorizadosLote fotografa as versões exatas dos itens respondidos de lotes abertos
// pertencentes ao escopo (projeto, ref, ciclo, pr_url, rodada) na fronteira de confirmação pré-envio
// (US #158 B4), sem consumi-los ainda. Se o envio for recusado ou incerto, nada é consumido; se for
// confirmado, somente essas versões exatas são consumidas e eventual edição concorrente vira divergência.
func capturarItensAutorizadosLote(ctx context.Context, tx *tx, projeto string, ref, ciclo int, prURL *string, rodada int) (*string, error) {
	if !temColunaPendLote(ctx, tx) || prURL == nil || strings.TrimSpace(*prURL) == "" || ciclo < 1 || rodada < 1 {
		return nil, nil
	}
	prNorm, err := normalizarPRURL(*prURL)
	if err != nil {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.pendencia_numero, i.item_codigo, i.resposta_versao
		FROM pendencia_item i
		JOIN pendencia p ON p.projeto = i.projeto AND p.ref = i.ref AND p.numero = i.pendencia_numero
		WHERE i.projeto = ? AND i.ref = ? AND p.aberta = TRUE AND p.eh_lote = TRUE
		  AND p.lote_ciclo = ? AND p.lote_pr_url = ? AND p.lote_rodada = ?
		  AND i.respondida_em IS NOT NULL AND i.consumida_em IS NULL
		ORDER BY i.pendencia_numero, i.ordem`,
		projeto, ref, ciclo, prNorm, rodada)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var itens []itemAutorizadoLote
	for rows.Next() {
		var it itemAutorizadoLote
		if err := rows.Scan(&it.PendenciaNumero, &it.ItemCodigo, &it.Versao); err != nil {
			return nil, err
		}
		itens = append(itens, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(itens) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(itens)
	if err != nil {
		return nil, err
	}
	s := string(b)
	return &s, nil
}

// consumirItensAutorizadosLote marca como consumidas EXCLUSIVAMENTE as versões autorizadas
// no escopo comprovado quando a transmissão externa é confirmada (StatusRetomadaEnviada — B4).
// Se algum item mudou de versão entre a autorização pré-envio e a confirmação do envio (edição
// concorrente), grava consumida_versao = versão autorizada e marca divergencia_pos_consumo = TRUE.
func consumirItensAutorizadosLote(ctx context.Context, tx *tx, projeto string, ref int, itensJSON *string, agora string) error {
	if !temColunaPendLote(ctx, tx) || itensJSON == nil || strings.TrimSpace(*itensJSON) == "" {
		return nil
	}
	var itens []itemAutorizadoLote
	if err := json.Unmarshal([]byte(*itensJSON), &itens); err != nil {
		return err
	}
	for _, it := range itens {
		if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item
			SET consumida_em = COALESCE(consumida_em, ?),
			    consumida_versao = COALESCE(consumida_versao, ?),
			    divergencia_pos_consumo = CASE WHEN resposta_versao > COALESCE(consumida_versao, ?) THEN TRUE ELSE divergencia_pos_consumo END
			WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND respondida_em IS NOT NULL`,
			agora, it.Versao, it.Versao, projeto, ref, it.PendenciaNumero, it.ItemCodigo); err != nil {
			return err
		}
	}
	return nil
}

// selecionarItensAplicados reduz o conjunto de itens respondidos e pendentes do escopo (candidatos)
// ao subconjunto explicitamente selecionado pelo efeito (S4). Cada item selecionado precisa existir
// entre os candidatos com a mesma versão de resposta; caso contrário o efeito é recusado antes da
// transmissão. Sem seleção devolve a lista vazia: nada será consumido na confirmação.
func selecionarItensAplicados(candidatosJSON *string, selecao []ItemAplicadoLote) (*string, error) {
	vazio := "[]"
	if len(selecao) == 0 {
		if candidatosJSON == nil {
			return nil, nil
		}
		return &vazio, nil
	}
	var candidatos []itemAutorizadoLote
	if candidatosJSON != nil && strings.TrimSpace(*candidatosJSON) != "" {
		if err := json.Unmarshal([]byte(*candidatosJSON), &candidatos); err != nil {
			return nil, err
		}
	}
	vistos := map[string]bool{}
	escolhidos := make([]itemAutorizadoLote, 0, len(selecao))
	for _, sel := range selecao {
		cod := strings.TrimSpace(sel.Codigo)
		if cod == "" || sel.Versao < 1 {
			return nil, uso(fmt.Sprintf("item aplicado inválido (codigo=%q versao=%d)", sel.Codigo, sel.Versao), "informe codigo:versao com versão 1 ou mais")
		}
		chave := fmt.Sprintf("%d/%s", sel.PendenciaNumero, cod)
		if vistos[chave] {
			return nil, uso(fmt.Sprintf("item aplicado %q repetido na seleção", cod), "")
		}
		vistos[chave] = true
		achou := -1
		for i, c := range candidatos {
			if c.ItemCodigo != cod || (sel.PendenciaNumero > 0 && c.PendenciaNumero != sel.PendenciaNumero) {
				continue
			}
			if achou >= 0 {
				return nil, conflito("item_aplicado_ambiguo",
					fmt.Sprintf("item %q aparece em mais de um lote do escopo", cod), "informe também o número da pendência")
			}
			achou = i
		}
		if achou < 0 {
			return nil, conflito("item_aplicado_fora_do_escopo",
				fmt.Sprintf("item %q não está respondido e pendente no lote da rodada", cod),
				"aplique apenas itens respondidos e ainda não consumidos")
		}
		if candidatos[achou].Versao != sel.Versao {
			return nil, conflito("item_aplicado_versao_divergente",
				fmt.Sprintf("item %q está na versão %d, seleção declara a versão %d", cod, candidatos[achou].Versao, sel.Versao),
				"refaça a seleção com a versão atual da resposta")
		}
		escolhidos = append(escolhidos, candidatos[achou])
	}
	b, err := json.Marshal(escolhidos)
	if err != nil {
		return nil, err
	}
	out := string(b)
	return &out, nil
}

type classificacaoItemResolucao int

const (
	itemResolucaoLiberado classificacaoItemResolucao = iota
	itemResolucaoPendente
	itemResolucaoVetadoOuAdiado
	itemResolucaoInconclusivo
	itemResolucaoAutorizacaoHistorica
)

type evidenciaRodadaCumprida struct {
	ItemCodigo       string
	Rodada           int
	ResultadoRevisao string
	RodadaAprovacao  int
}

func parseInstanteLote(ts string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(ts))
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// autorizacaoHistoricaRodada reconhece exclusivamente a opção histórica sem ação canônica
// "Autorizar somente a R<N>" com código "r<N>", sem texto livre complementar e com N == loteRodada+1.
func autorizacaoHistoricaRodada(itemCodigo string, o Opcao, txtResp sql.NullString, loteRodada int) (int, bool) {
	if strings.TrimSpace(o.Acao) != "" || strings.TrimSpace(txtResp.String) != "" || loteRodada < 1 {
		return 0, false
	}
	m := reTituloAutorizacaoRodada.FindStringSubmatch(strings.TrimSpace(o.Titulo))
	if len(m) != 2 {
		return 0, false
	}
	rodadaAlvo, err := strconv.Atoi(m[1])
	if err != nil || rodadaAlvo != loteRodada+1 {
		return 0, false
	}
	if itemCodigo != fmt.Sprintf("r%d", rodadaAlvo) {
		return 0, false
	}
	return rodadaAlvo, true
}

// classificarItemParaResolucao classifica um item de pendência em lote exclusivamente para o
// encerramento administrativo (ResolverPendencia), distinguindo veto/adiamento real de escolha
// inconclusiva e isolando a exceção histórica sem alterar o catálogo de ações nem o despacho.
func classificarItemParaResolucao(itemCodigo string, opJSON string, opResp sql.NullInt64, txtResp, respEm sql.NullString, divergente bool, loteRodada int) (classificacaoItemResolucao, int) {
	if !respEm.Valid || divergente {
		return itemResolucaoPendente, 0
	}
	o, ehOp, existe, _ := escolhaHumana(txtResp, opResp, sql.NullString{String: opJSON, Valid: true})
	if !ehOp || !existe {
		return itemResolucaoInconclusivo, 0
	}
	a := classificarOpcao(o, "")
	if a.Coerente && a.Acao != AcaoDecisaoNegocio {
		if a.Efeito == EfeitoVeto || a.Efeito == EfeitoNenhum {
			return itemResolucaoVetadoOuAdiado, 0
		}
		return itemResolucaoLiberado, 0
	}
	if rodadaAlvo, ok := autorizacaoHistoricaRodada(itemCodigo, o, txtResp, loteRodada); ok {
		return itemResolucaoAutorizacaoHistorica, rodadaAlvo
	}
	return itemResolucaoInconclusivo, 0
}

// verificarEvidenciaRodadaCumprida valida cumulativamente, no contexto fechado da onda/US/ciclo
// atual/PR única do lote, que a rodada N autorizada historicamente foi efetivamente cumprida após
// a resposta do item. Nunca altera estado nem concede autorização.
func (s *Store) verificarEvidenciaRodadaCumprida(ctx context.Context, tx *tx, alvo usAlvo, lotePRURL sql.NullString, loteCiclo sql.NullInt64, rodadaAlvo int, respondidaEm string) (evidenciaRodadaCumprida, bool, error) {
	if !lotePRURL.Valid || !loteCiclo.Valid || loteCiclo.Int64 < 1 || rodadaAlvo < 1 || strings.TrimSpace(respondidaEm) == "" {
		return evidenciaRodadaCumprida{}, false, nil
	}
	prNorm, err := normalizarPRURL(lotePRURL.String)
	if err != nil {
		return evidenciaRodadaCumprida{}, false, nil
	}
	ciclo := int(loteCiclo.Int64)

	var usOndaID int64
	var usCiclo int
	var usStatus string
	if err := tx.QueryRowContext(ctx, `SELECT onda_id, ciclo, status FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).
		Scan(&usOndaID, &usCiclo, &usStatus); err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	if usOndaID != alvo.ondaID || usCiclo != ciclo || usStatus != "done" {
		return evidenciaRodadaCumprida{}, false, nil
	}

	// PR do lote vinculada à US sem ambiguidade (exatamente 1 PR vinculada e igual após normalização).
	rowsMR, err := tx.QueryContext(ctx, `SELECT url FROM mr WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref)
	if err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	var mrURLs []string
	for rowsMR.Next() {
		var u string
		if err := rowsMR.Scan(&u); err != nil {
			rowsMR.Close()
			return evidenciaRodadaCumprida{}, false, err
		}
		mrURLs = append(mrURLs, u)
	}
	rowsMR.Close()
	if err := rowsMR.Err(); err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	if len(mrURLs) != 1 {
		return evidenciaRodadaCumprida{}, false, nil
	}
	mrNorm, err := normalizarPRURL(mrURLs[0])
	if err != nil || mrNorm != prNorm {
		return evidenciaRodadaCumprida{}, false, nil
	}

	// Não pode haver retomada ou despacho ainda ativo/incerto na rodada alvo.
	var retAtivas int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM retomada_tentativa
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
		  AND concluida_em IS NULL AND status IN ('autorizada', 'em_envio', 'enviada', 'incerta')`,
		alvo.Projeto, alvo.Ref, ciclo, rodadaAlvo).Scan(&retAtivas); err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	if retAtivas > 0 {
		return evidenciaRodadaCumprida{}, false, nil
	}
	if s.ultima >= 31 {
		var despAtivos int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM despacho_execucao
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?
			  AND estado IN ('reservado', 'preparando', 'pronto_para_envio', 'em_envio', 'entrega_incerta', 'enviado')`,
			alvo.Projeto, alvo.Ref, ciclo, rodadaAlvo).Scan(&despAtivos); err != nil {
			return evidenciaRodadaCumprida{}, false, err
		}
		if despAtivos > 0 {
			return evidenciaRodadaCumprida{}, false, nil
		}
	}

	respT, okResp := parseInstanteLote(respondidaEm)
	if !okResp {
		return evidenciaRodadaCumprida{}, false, nil
	}
	agoraT := s.Now().UTC().Truncate(time.Second)
	if respT.After(agoraT) {
		return evidenciaRodadaCumprida{}, false, nil
	}

	// Revisão concluída (aprovada ou devolvida) exatamente na rodada N, após a resposta e não no futuro.
	var revResultado, revRegistradaEm string
	errRev := tx.QueryRowContext(ctx, `SELECT resultado, registrada_em
		FROM revisao_rodada
		WHERE projeto = ? AND ref = ? AND onda_id = ? AND ciclo = ? AND rodada = ?
		  AND resultado IN ('aprovada', 'devolvida')`,
		alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, rodadaAlvo).Scan(&revResultado, &revRegistradaEm)
	if semLinha(errRev) {
		return evidenciaRodadaCumprida{}, false, nil
	}
	if errRev != nil {
		return evidenciaRodadaCumprida{}, false, errRev
	}
	revT, okRev := parseInstanteLote(revRegistradaEm)
	if !okRev || !revT.After(respT) || revT.After(agoraT) {
		return evidenciaRodadaCumprida{}, false, nil
	}

	// Despacho de implementação exatamente na rodada N com cronologia coerente:
	// resposta < despacho <= revisão <= agora, e (quando houver origem_em) resposta < origem <= observação <= agora.
	rowsDesp, err := tx.QueryContext(ctx, `SELECT origem_em, observado_em
		FROM telemetria_evento
		WHERE projeto = ? AND ref = ? AND onda_id = ? AND ciclo = ? AND rodada = ?
		  AND tipo = 'despacho' AND papel = 'implementacao'`,
		alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, rodadaAlvo)
	if err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	temDespacho := false
	for rowsDesp.Next() {
		var origemEm sql.NullString
		var obsEm string
		if err := rowsDesp.Scan(&origemEm, &obsEm); err != nil {
			rowsDesp.Close()
			return evidenciaRodadaCumprida{}, false, err
		}
		obsT, okObs := parseInstanteLote(obsEm)
		if !okObs || !obsT.After(respT) || obsT.After(agoraT) {
			continue
		}
		despT := obsT
		if origemEm.Valid && strings.TrimSpace(origemEm.String) != "" {
			origT, okOrig := parseInstanteLote(origemEm.String)
			if !okOrig || !origT.After(respT) || origT.After(obsT) || origT.After(agoraT) {
				continue
			}
			despT = origT
		}
		if !despT.After(revT) {
			temDespacho = true
			break
		}
	}
	rowsDesp.Close()
	if err := rowsDesp.Err(); err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	if !temDespacho {
		return evidenciaRodadaCumprida{}, false, nil
	}

	// Aprovação vigente dessa PR em rodada >= N, coerente com a resposta, a revisão de N e não no futuro.
	rowsAp, err := tx.QueryContext(ctx, `SELECT pr_url, rodada, aprovada_em
		FROM revisao_pr_aprovacao
		WHERE projeto = ? AND ref = ? AND onda_id = ? AND ciclo = ?`,
		alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo)
	if err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	aprovada := false
	rodadaAprov := 0
	for rowsAp.Next() {
		var prRow, apEm string
		var rod int
		if err := rowsAp.Scan(&prRow, &rod, &apEm); err != nil {
			rowsAp.Close()
			return evidenciaRodadaCumprida{}, false, err
		}
		rowNorm, errNorm := normalizarPRURL(prRow)
		apT, okAp := parseInstanteLote(apEm)
		if errNorm == nil && rowNorm == prNorm && rod >= rodadaAlvo && okAp && apT.After(respT) && !apT.Before(revT) && !apT.After(agoraT) {
			aprovada = true
			rodadaAprov = rod
		}
	}
	rowsAp.Close()
	if err := rowsAp.Err(); err != nil {
		return evidenciaRodadaCumprida{}, false, err
	}
	if !aprovada {
		return evidenciaRodadaCumprida{}, false, nil
	}

	return evidenciaRodadaCumprida{
		ItemCodigo:       fmt.Sprintf("r%d", rodadaAlvo),
		Rodada:           rodadaAlvo,
		ResultadoRevisao: revResultado,
		RodadaAprovacao:  rodadaAprov,
	}, true, nil
}

func formatarMotivoBaixaHistorica(evs []evidenciaRodadaCumprida) string {
	partes := make([]string, 0, len(evs))
	for _, ev := range evs {
		partes = append(partes, fmt.Sprintf("%s: R%d %s, aprovação vigente R%d", ev.ItemCodigo, ev.Rodada, ev.ResultadoRevisao, ev.RodadaAprovacao))
	}
	return "baixa administrativa: autorização histórica cumprida (" + strings.Join(partes, "; ") + ")"
}
