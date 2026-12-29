package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/BasisTI/orq/internal/refs"
)

// NovaPendencia é uma pendência lida de um arquivo (veja o pacote pendencias).
type NovaPendencia struct {
	US      refs.US // projeto e ref saem do caminho do arquivo
	Tipo    string
	Titulo  string
	Autor   string
	Detalhe string // o markdown depois do frontmatter
	Opcoes  []Opcao
	Slug    string
	Arquivo string
	Hash    string // sha256 do arquivo, para notar que mudou depois do registro
	// SHA é a cabeça da MR da spec que o importador leu na forja; só a validação o usa (e o exige).
	SHA string
	// Lote e Itens definem uma pendência consolidada com respostas individuais por item (US #158).
	Lote  *LotePendencia      `json:"lote,omitempty"`
	Itens []NovoItemPendencia `json:"itens,omitempty"`
}

// ResultadoRegistro diz o que RegistrarPendencia fez.
type ResultadoRegistro struct {
	Pendencia Pendencia
	Criada    bool // falso: o slug já estava registrado
	// Alterada: o arquivo mudou depois do registro e este é o primeiro olhar sobre a mudança.
	Alterada bool
}

// RegistrarPendencia numera e grava a pendência de um arquivo. É idempotente por US + slug: o
// arquivo registrado de novo não cria nada; se o conteúdo mudou, a pendência não muda, e o
// diário ganha um pend.arquivo_alterado (uma vez por conteúdo novo). A US precisa estar numa
// onda aberta para uma pendência nova.
func (s *Store) RegistrarPendencia(ctx context.Context, n NovaPendencia) (ResultadoRegistro, error) {
	if !contem(TiposPendencia, n.Tipo) {
		return ResultadoRegistro{}, uso(fmt.Sprintf("tipo %q inválido", n.Tipo), "use "+strings.Join(TiposPendencia, ", "))
	}
	if n.Slug == "" {
		return ResultadoRegistro{}, uso("pendência de arquivo sem slug", "")
	}
	var res ResultadoRegistro
	var numero int
	var alvo usAlvo
	err := s.escrever(ctx, func(tx *tx) error {
		var hash, alterado, loteHashEx *string
		var exEhLote bool
		err := tx.QueryRowContext(ctx, `SELECT numero, arquivo_hash, arquivo_alterado, eh_lote, lote_fechamento_hash FROM pendencia WHERE projeto = ? AND ref = ? AND slug = ?`, n.US.Projeto, n.US.Ref, n.Slug).
			Scan(&numero, &hash, &alterado, &exEhLote, &loteHashEx)
		if err == nil {
			if alvo, err = operarUS(ctx, tx, n.US, nil); err != nil {
				return err
			}
			// P1 (R5): em reenvio pelo mesmo slug de um lote já registrado, conteúdo divergente falha com lote_divergente!
			if exEhLote && n.Lote != nil && len(n.Itens) > 0 {
				if errV := validarItensLote(n.Lote, n.Itens); errV != nil {
					return errV
				}
				novoHash := calcularHashFechamentoLote(*n.Lote, n.Itens)
				if loteHashEx != nil && *loteHashEx != novoHash {
					return conflito("lote_divergente", fmt.Sprintf("lote consolidado %s/%d#P%d já registrado possui conteúdo divergente do arquivo atual", alvo.Projeto, alvo.Ref, numero), "reconcilie o fechamento da rodada antes de republicar")
				}
			}
			res.Alterada, err = s.conferirArquivo(ctx, tx, alvo, numero, n.Slug, n.Arquivo, hash, alterado, n.Hash)
			return err
		}
		if !semLinha(err) {
			return err
		}
		res.Criada = true
		if alvo, err = operarUS(ctx, tx, n.US, nil); err != nil {
			return err
		}
		var aberta bool
		if err := tx.QueryRowContext(ctx, `SELECT encerrada_em IS NULL FROM onda WHERE id = ?`, alvo.ondaID).Scan(&aberta); err != nil {
			return err
		}
		if !aberta {
			return conflito("onda_encerrada", fmt.Sprintf("%s está numa onda encerrada", alvo.Chave()), "ponha a US numa onda aberta: orq onda adicionar <id> <ref> (ou orq onda criar)")
		}
		if n.Tipo == "validacao" {
			if err := exigirSpec(ctx, tx, alvo); err != nil {
				return err
			}
			if n.SHA == "" {
				return uso("validação sem o SHA da cabeça da MR da spec", "")
			}
			n.Titulo = TituloValidacao(alvo.Ref)
		}
		ehLote := n.Lote != nil || len(n.Itens) > 0
		var loteHash string
		if ehLote {
			if n.Tipo != "decisao" {
				return uso("pendência em lote precisa ter tipo decisao", "")
			}
			if err := validarItensLote(n.Lote, n.Itens); err != nil {
				return err
			}
			// B1: ciclo do lote precisa corresponder ao ciclo atual da US.
			var cicloAtual int
			if err := tx.QueryRowContext(ctx, `SELECT ciclo FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).Scan(&cicloAtual); err != nil {
				return err
			}
			if n.Lote.Ciclo != cicloAtual {
				return conflito("escopo_divergente", fmt.Sprintf("lote declara ciclo %d, mas a US %s está no ciclo %d", n.Lote.Ciclo, alvo.Chave(), cicloAtual), "corrija lote.ciclo para o ciclo atual da US")
			}
			loteHash = calcularHashFechamentoLote(*n.Lote, n.Itens)
			// Unicidade na Store por (projeto, ref, ciclo, pr_url, rodada), independente do slug.
			var numEx int
			var hashEx sql.NullString
			errLote := tx.QueryRowContext(ctx, `SELECT numero, lote_fechamento_hash FROM pendencia
				WHERE projeto = ? AND ref = ? AND eh_lote = TRUE AND lote_ciclo = ? AND lote_pr_url = ? AND lote_rodada = ?`,
				alvo.Projeto, alvo.Ref, n.Lote.Ciclo, n.Lote.PRURL, n.Lote.Rodada).Scan(&numEx, &hashEx)
			if errLote == nil {
				if hashEx.Valid && hashEx.String == loteHash {
					numero = numEx
					res.Criada = false
					return nil
				}
				return conflito("lote_divergente", fmt.Sprintf("já existe lote consolidado %s/%d#P%d para %s ciclo %d rodada %d com conjunto de itens diferente", alvo.Projeto, alvo.Ref, numEx, n.Lote.PRURL, n.Lote.Ciclo, n.Lote.Rodada), "reconcilie o fechamento da rodada antes de republicar")
			} else if !semLinha(errLote) {
				return errLote
			}
			// B1: valida TODOS os vínculos de escalada antes de qualquer escrita (sem duplicata no lote,
			// conferindo PR, ciclo, classe e rodada da escalada).
			escaladasVistas := map[string]bool{}
			for _, it := range n.Itens {
				if it.EscaladaCodigo == nil || *it.EscaladaCodigo == "" {
					continue
				}
				if escaladasVistas[*it.EscaladaCodigo] {
					return conflito("vinculo_duplicado", fmt.Sprintf("escalada %q referenciada mais de uma vez no mesmo lote", *it.EscaladaCodigo), "")
				}
				escaladasVistas[*it.EscaladaCodigo] = true
				var escNat, escSt, escPR, escClasse string
				var escCiclo int
				var escRodada *int
				var escPendNum *int
				errEsc := tx.QueryRowContext(ctx, `SELECT natureza, status, pr_url, ciclo, classe_causa, escalada_rodada, pendencia_numero
					FROM revisao_classe_decisao
					WHERE projeto = ? AND ref = ? AND LOWER(escalada_codigo) = ?`,
					alvo.Projeto, alvo.Ref, *it.EscaladaCodigo).Scan(&escNat, &escSt, &escPR, &escCiclo, &escClasse, &escRodada, &escPendNum)
				if semLinha(errEsc) {
					return conflito("escopo_divergente", fmt.Sprintf("item %q referencia escalada %q inexistente na US %s", it.Codigo, *it.EscaladaCodigo, alvo.Chave()), "")
				}
				if errEsc != nil {
					return errEsc
				}
				if escPR != n.Lote.PRURL || escCiclo != n.Lote.Ciclo {
					return conflito("escopo_divergente", fmt.Sprintf("item %q referencia escalada %q de outro escopo (%s ciclo %d != %s ciclo %d)", it.Codigo, *it.EscaladaCodigo, escPR, escCiclo, n.Lote.PRURL, n.Lote.Ciclo), "")
				}
				if it.ClasseCausa == nil || strings.TrimSpace(*it.ClasseCausa) == "" {
					return conflito("escopo_divergente", fmt.Sprintf("item %q referencia escalada %q sem declarar classe_causa (esperada: %q)", it.Codigo, *it.EscaladaCodigo, escClasse), "informe classe_causa igual à classe da escalada")
				}
				if !strings.EqualFold(strings.TrimSpace(*it.ClasseCausa), escClasse) {
					return conflito("escopo_divergente", fmt.Sprintf("item %q declara classe %q, mas escalada %q pertence à classe %q", it.Codigo, *it.ClasseCausa, *it.EscaladaCodigo, escClasse), "")
				}
				if escRodada != nil && *escRodada != n.Lote.Rodada {
					return conflito("escopo_divergente", fmt.Sprintf("item %q referencia escalada %q da rodada %d, divergente da rodada %d do lote", it.Codigo, *it.EscaladaCodigo, *escRodada, n.Lote.Rodada), "")
				}
				if escNat != NaturezaRecorrenciaHumana || escSt != StatusDecisaoClasseAberta {
					return conflito("episodio_nao_elegivel", fmt.Sprintf("item %q referencia escalada %q não elegível para decisão humana (natureza=%s, status=%s)", it.Codigo, *it.EscaladaCodigo, escNat, escSt), "")
				}
				if escPendNum != nil {
					return conflito("vinculo_duplicado", fmt.Sprintf("escalada %q já vinculada à pendência #P%d", *it.EscaladaCodigo, *escPendNum), "")
				}
			}
		}
		var opcoes []Opcao
		if !ehLote {
			opcoes, err = ValidarOpcoes(n.Tipo, n.Opcoes)
			if err != nil {
				return err
			}
		} else {
			opcoes = []Opcao{}
		}
		if err := linhaValida("titulo", n.Titulo, limiteTitulo, true); err != nil {
			return err
		}
		if err := linhaValida("autor", n.Autor, limiteAutor, true); err != nil {
			return err
		}
		if len(n.Detalhe) > LimiteDetalhe {
			return uso(fmt.Sprintf("detalhe com %d bytes; o máximo é %d", len(n.Detalhe), LimiteDetalhe), "")
		}
		if !ehLote {
			if exNum, ok, err := pendenciaAbertaIdenticaTx(ctx, tx, alvo.Projeto, alvo.Ref, n.Tipo, n.Titulo, n.Detalhe, n.SHA); err != nil {
				return err
			} else if ok {
				numero = exNum
				res.Criada = false
				return nil
			}
		}
		oj, err := json.Marshal(opcoes)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `UPDATE us SET proxima_pendencia = proxima_pendencia + 1 WHERE projeto = ? AND ref = ? RETURNING proxima_pendencia - 1`, alvo.Projeto, alvo.Ref).Scan(&numero); err != nil {
			return err
		}
		var lotePR, loteHashCol any
		var loteCicloCol, loteRodadaCol any
		if ehLote {
			lotePR = n.Lote.PRURL
			loteCicloCol = n.Lote.Ciclo
			loteRodadaCol = n.Lote.Rodada
			loteHashCol = loteHash
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pendencia (projeto, ref, numero, tipo, texto, aberta, aberta_em, detalhe, opcoes, slug, arquivo, arquivo_hash, autor, sha_validacao, eh_lote, lote_pr_url, lote_ciclo, lote_rodada, lote_fechamento_hash)
			VALUES (?, ?, ?, ?, ?, TRUE, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, numero, n.Tipo, n.Titulo, s.agora(), n.Detalhe, string(oj), n.Slug, n.Arquivo, n.Hash, n.Autor, nulo(n.SHA), ehLote, lotePR, loteCicloCol, loteRodadaCol, loteHashCol); err != nil {
			return err
		}
		if ehLote {
			pendChave := fmt.Sprintf("%s/%d#P%d", alvo.Projeto, alvo.Ref, numero)
			agora := s.agora()
			for idx, it := range n.Itens {
				itOp, err := json.Marshal(it.Opcoes)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO pendencia_item
					(projeto, ref, pendencia_numero, item_codigo, ordem, titulo, classe_causa, escalada_codigo, efeito, recomendacao, opcoes)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					alvo.Projeto, alvo.Ref, numero, it.Codigo, idx+1, it.Titulo, it.ClasseCausa, it.EscaladaCodigo, strings.TrimSpace(it.Efeito), strings.TrimSpace(it.Recomendacao), string(itOp)); err != nil {
					return err
				}
				if it.EscaladaCodigo != nil && *it.EscaladaCodigo != "" {
					if _, err := tx.ExecContext(ctx, `UPDATE revisao_classe_decisao
						SET pendencia_numero = ?, pendencia_chave = ?, pendencia_item_codigo = ?, atualizada_em = ?
						WHERE projeto = ? AND ref = ? AND LOWER(escalada_codigo) = ?`,
						numero, pendChave, it.Codigo, agora, alvo.Projeto, alvo.Ref, *it.EscaladaCodigo); err != nil {
						return err
					}
				}
			}
		}
		detalhe := map[string]any{"id": refs.PendID(alvo.Ref, numero), "tipo": n.Tipo, "texto": n.Titulo, "origem": "arquivo", "slug": n.Slug, "arquivo": n.Arquivo, "autor": n.Autor, "opcoes": len(opcoes)}
		if n.SHA != "" {
			detalhe["sha"] = n.SHA
		}
		return s.registrar(ctx, tx, evento{coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.add", detalhe: detalhe})
	})
	if err != nil {
		return ResultadoRegistro{}, err
	}
	res.Pendencia, err = s.verPendencia(ctx, alvo.US, numero)
	return res, err
}

// conferirArquivo compara o conteúdo atual do arquivo com o do registro e grava o evento da
// mudança, uma vez por conteúdo. Voltar ao conteúdo registrado apaga a marca.
func (s *Store) conferirArquivo(ctx context.Context, tx *tx, alvo usAlvo, numero int, slug, arquivo string, registrado, visto *string, atual string) (bool, error) {
	if atual == "" || registrado == nil {
		return false, nil
	}
	id := refs.PendID(alvo.Ref, numero)
	if atual == *registrado {
		if visto == nil {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET arquivo_alterado = NULL WHERE projeto = ? AND ref = ? AND numero = ?`, alvo.Projeto, alvo.Ref, numero); err != nil {
			return false, err
		}
		return false, s.registrar(ctx, tx, evento{coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.arquivo_restaurado",
			detalhe: map[string]any{"id": id, "slug": slug, "arquivo": arquivo}})
	}
	if visto != nil && *visto == atual {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET arquivo_alterado = ? WHERE projeto = ? AND ref = ? AND numero = ?`, atual, alvo.Projeto, alvo.Ref, numero); err != nil {
		return false, err
	}
	return true, s.registrar(ctx, tx, evento{coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.arquivo_alterado",
		detalhe: map[string]any{"id": id, "slug": slug, "arquivo": arquivo, "hash_registrado": *registrado, "hash_atual": atual}})
}

// Importada é o que a Central guarda de uma pendência que veio de arquivo.
type Importada struct {
	Numero   int
	Hash     string
	Alterado string // último conteúdo diferente já registrado no diário; vazio se nenhum
}

// ChaveSlug identifica um arquivo importado: a US e o slug.
type ChaveSlug struct {
	Projeto string
	Ref     int
	Slug    string
}

// MarshalText e UnmarshalText deixam a chave de um mapa atravessar a API em JSON: o projeto não
// tem barra, e o slug, que vem do nome do arquivo, fica no fim.
func (c ChaveSlug) MarshalText() ([]byte, error) {
	return []byte(c.Projeto + "/" + strconv.Itoa(c.Ref) + "/" + c.Slug), nil
}

func (c *ChaveSlug) UnmarshalText(b []byte) error {
	partes := strings.SplitN(string(b), "/", 3)
	if len(partes) != 3 {
		return fmt.Errorf("chave de pendência importada %q inválida", b)
	}
	ref, err := strconv.Atoi(partes[1])
	if err != nil {
		return fmt.Errorf("chave de pendência importada %q inválida", b)
	}
	c.Projeto, c.Ref, c.Slug = partes[0], ref, partes[2]
	return nil
}

// PendenciasImportadas lê, de uma vez, as pendências com slug. A varredura do daemon usa para
// não consultar o banco arquivo por arquivo a cada 5 s.
func (s *Store) PendenciasImportadas(ctx context.Context) (map[ChaveSlug]Importada, error) {
	m := map[ChaveSlug]Importada{}
	err := s.ler(ctx, func(tx *tx) error {
		filtro, args := condicaoDono(soProprias(ctx), "onda.dono_id")
		rows, err := tx.QueryContext(ctx, `SELECT p.projeto, p.ref, p.slug, p.numero, COALESCE(p.arquivo_hash, ''), COALESCE(p.arquivo_alterado, '') FROM pendencia p
			JOIN us ON us.projeto = p.projeto AND us.ref = p.ref JOIN onda ON onda.id = us.onda_id WHERE p.slug IS NOT NULL`+filtro, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k ChaveSlug
			var i Importada
			if err := rows.Scan(&k.Projeto, &k.Ref, &k.Slug, &i.Numero, &i.Hash, &i.Alterado); err != nil {
				return err
			}
			m[k] = i
		}
		return rows.Err()
	})
	return m, err
}

// Tipos de aviso ao coordenador.
const (
	AvisoAbertura = "abertura"
	AvisoResposta = "resposta"
)

// Aviso é uma notificação que o daemon ainda deve ao coordenador da US.
type Aviso struct {
	Tipo      string
	Pendencia Pendencia
	// Coordenador é o dono da onda; Pane é o pane dele no Herdr (nulo se não está registrado).
	Coordenador string
	Pane        *string
	// Vinculo é a versão imutável do vínculo de instância fixada na criação da onda (A1 / R2 #1).
	Vinculo *VinculoInstancia `json:"vinculo,omitempty"`
	// Opcao é a opção escolhida na resposta (nula se a resposta é só texto).
	Opcao *Opcao
}

// AvisosPendentes lista o que falta avisar, do mais antigo ao mais novo: pendência importada
// aberta e ainda sem resposta que o coordenador não recebeu, e resposta (nova ou trocada) que
// ele não recebeu.
func (s *Store) AvisosPendentes(ctx context.Context) ([]Aviso, error) {
	return s.avisosDuraveis(ctx, false)
}

// AvisosIncertosParaReconciliar lista exclusivamente avisos cujo registro durável em
// aviso_entrega está em estado 'incerta'. Essa listagem serve APENAS para reconciliação
// somente-leitura de recibo no receptor dedicado (nunca reenvio de texto) (S12).
func (s *Store) AvisosIncertosParaReconciliar(ctx context.Context) ([]Aviso, error) {
	return s.avisosDuraveis(ctx, true)
}

func (s *Store) avisosDuraveis(ctx context.Context, somenteIncerta bool) ([]Aviso, error) {
	var avisos []Aviso
	err := s.ler(ctx, func(tx *tx) error {
		filtro, args, err := condicaoDaqui(ctx, tx, "onda")
		if err != nil {
			return err
		}
		// US #158 (B5): para lotes, detecta qualquer item com resposta_versao > avisada_versao,
		// garantindo que PorChat em outro item nunca suprima aviso pendente de resposta externa.
		// Exclui lotes quando o consumidor na API é incapaz (< v16), mantendo-os devidos na fila.
		filtroLote := ""
		if vAPI, ok := VersaoAPIDoContexto(ctx); ok && vAPI < 16 {
			filtroLote = " AND NOT p.eh_lote"
		}
		condicaoPend := `(
			(NOT p.eh_lote AND p.respondida_em IS NOT NULL AND p.avisada_em IS NULL) OR
			(p.eh_lote AND EXISTS (SELECT 1 FROM pendencia_item i WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.resposta_versao > i.avisada_versao)) OR
			(p.respondida_em IS NULL AND (NOT p.eh_lote OR NOT EXISTS (SELECT 1 FROM pendencia_item i WHERE i.projeto = p.projeto AND i.ref = p.ref AND i.pendencia_numero = p.numero AND i.resposta_versao > i.avisada_versao)) AND p.slug IS NOT NULL AND p.abertura_avisada_em IS NULL))`
		if somenteIncerta {
			// C8 R15: na reconciliação somente-leitura de recibos, inclui também avisos cuja
			// pendência já recebeu avisada_em (ex.: reinício entre MarcarAvisada e confirmação),
			// mas cujo registro durável em aviso_entrega permaneceu em 'incerta' ou 'reservada'.
			condicaoPend = `EXISTS (
				SELECT 1 FROM aviso_entrega ae
				WHERE ae.projeto = p.projeto AND ae.ref = p.ref
				  AND ae.status IN ('incerta', 'reservada')
			)`
		}
		ps, err := carregarPendenciasSQL(ctx, tx, false, `WHERE p.aberta`+filtroLote+` AND `+condicaoPend+filtro+`
			ORDER BY COALESCE(p.respondida_em, p.aberta_em), p.id`, args...)
		if err != nil {
			return err
		}
		for _, p := range ps {
			if somenteIncerta {
				// C8 R16: na reconciliação somente-leitura, recupera diretamente as chaves unitárias
				// persistidas em aviso_entrega para esta pendência (inclusive lotes cujos itens já
				// tiveram avisada_versao == resposta_versao após MarcarAvisada).
				type linhaAE struct {
					chave      string
					coord      string
					tipoEfeito string
					versao     int
				}
				usP := p.RefUS()
				rowsAE, errAE := tx.QueryContext(ctx, `SELECT chave, coordenador, tipo_efeito, versao
					FROM aviso_entrega
					WHERE projeto = ? AND ref = ? AND referencia = ? AND status IN (?, ?)
					ORDER BY chave`, usP.Projeto, usP.Ref, p.Chave, StatusAvisoIncerta, StatusAvisoReservada)
				if errAE != nil {
					return errAE
				}
				var linhas []linhaAE
				for rowsAE.Next() {
					var l linhaAE
					if err := rowsAE.Scan(&l.chave, &l.coord, &l.tipoEfeito, &l.versao); err != nil {
						rowsAE.Close()
						return err
					}
					linhas = append(linhas, l)
				}
				if err := rowsAE.Err(); err != nil {
					rowsAE.Close()
					return err
				}
				rowsAE.Close()
				if len(linhas) == 0 {
					continue
				}
				pane, vinculo, errPV := paneEVinculoDeAviso(ctx, tx, p.OndaID)
				if errPV != nil {
					return errPV
				}
				itensPorCod := make(map[string]ItemPendencia, len(p.Itens))
				for _, it := range p.Itens {
					itensPorCod[it.Codigo] = it
				}
				// Agrupa chaves unitárias de resposta_item por coordenador (e separa eventuais
				// versões distintas do mesmo código em avisos distintos para não colidir no mapa).
				type itemPend struct {
					cod string
					ver int
				}
				lotesPorCoord := map[string][]itemPend{}
				var ordemCoords []string
				for _, l := range linhas {
					switch l.tipoEfeito {
					case TipoEfeitoPerguntaInicial:
						pCop := p
						pCop.RespostaVersao = l.versao
						avisos = append(avisos, Aviso{
							Tipo:        AvisoAbertura,
							Pendencia:   pCop,
							Coordenador: l.coord,
							Pane:        pane,
							Vinculo:     vinculo,
						})
					case TipoEfeitoRespostaPendencia:
						pCop := p
						pCop.RespostaVersao = l.versao
						a := Aviso{
							Tipo:        AvisoResposta,
							Pendencia:   pCop,
							Coordenador: l.coord,
							Pane:        pane,
							Vinculo:     vinculo,
						}
						if p.RespostaOpcao != nil {
							if o, ok := achar(p.Opcoes, *p.RespostaOpcao); ok {
								a.Opcao = &o
							}
						}
						avisos = append(avisos, a)
					case TipoEfeitoRespostaItem:
						pref := fmt.Sprintf("aviso:%s:%s:%s:", l.coord, TipoEfeitoRespostaItem, p.Chave)
						suf := fmt.Sprintf(":v%d", l.versao)
						if !strings.HasPrefix(l.chave, pref) || !strings.HasSuffix(l.chave, suf) || l.versao < 1 {
							continue
						}
						cod := strings.TrimSuffix(strings.TrimPrefix(l.chave, pref), suf)
						if strings.TrimSpace(cod) == "" {
							continue
						}
						if _, ok := lotesPorCoord[l.coord]; !ok {
							ordemCoords = append(ordemCoords, l.coord)
						}
						lotesPorCoord[l.coord] = append(lotesPorCoord[l.coord], itemPend{cod: cod, ver: l.versao})
					}
				}
				for _, coord := range ordemCoords {
					pendentes := lotesPorCoord[coord]
					// Particiona em grupos sem código repetido (normalmente 1 grupo com todos os itens).
					var grupos [][]itemPend
					for _, ip := range pendentes {
						colocado := false
						for gi := range grupos {
							dup := false
							for _, ex := range grupos[gi] {
								if ex.cod == ip.cod {
									dup = true
									break
								}
							}
							if !dup {
								grupos[gi] = append(grupos[gi], ip)
								colocado = true
								break
							}
						}
						if !colocado {
							grupos = append(grupos, []itemPend{ip})
						}
					}
					for _, gr := range grupos {
						pLote := p
						pLote.EhLote = true
						novosItens := make([]ItemPendencia, 0, len(gr))
						for _, ip := range gr {
							it, ok := itensPorCod[ip.cod]
							if !ok {
								it = ItemPendencia{Codigo: ip.cod}
							}
							it.RespostaVersao = ip.ver
							it.AvisadaVersao = ip.ver - 1
							novosItens = append(novosItens, it)
						}
						pLote.Itens = novosItens
						avisos = append(avisos, Aviso{
							Tipo:        AvisoResposta,
							Pendencia:   pLote,
							Coordenador: coord,
							Pane:        pane,
							Vinculo:     vinculo,
						})
					}
				}
				continue
			}

			// C8 R18: em lote, o estado durável é por item/versão (chaves unitárias). Exclui do
			// aviso somente os itens em 'incerta'/'consumida' e preserva os ainda elegíveis; se
			// nenhum item elegível restar, a pendência não aparece na fila (sem repetição infinita).
			if p.EhLote {
				usLote := p.RefUS()
				tinhaPendente := false
				temElegivel := false
				filtrados := make([]ItemPendencia, 0, len(p.Itens))
				for _, it := range p.Itens {
					if it.RespostaVersao > 0 {
						chItem := fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, TipoEfeitoRespostaItem, p.Chave, it.Codigo, it.RespostaVersao)
						var stItem string
						errItem := tx.QueryRowContext(ctx, `SELECT status FROM aviso_entrega
							WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
							chItem, usLote.Projeto, usLote.Ref, p.OndaID).Scan(&stItem)
						if errItem == nil && (stItem == StatusAvisoConsumida || stItem == StatusAvisoIncerta) {
							if it.RespostaVersao > it.AvisadaVersao {
								tinhaPendente = true
							}
							continue
						}
					}
					if it.RespostaVersao > it.AvisadaVersao {
						tinhaPendente = true
						temElegivel = true
					}
					filtrados = append(filtrados, it)
				}
				if tinhaPendente && !temElegivel {
					// Todos os itens pendentes já estão incertos/consumidos; nada a listar.
					continue
				}
				p.Itens = filtrados
			}
			a := Aviso{Tipo: AvisoAbertura, Pendencia: p, Coordenador: p.Coordenador}
			temItemNovo := false
			if p.EhLote {
				for _, it := range p.Itens {
					if it.RespostaVersao > it.AvisadaVersao {
						temItemNovo = true
						break
					}
				}
			}
			if (!p.EhLote && p.RespondidaEm != nil) || temItemNovo {
				a.Tipo = AvisoResposta
				if p.RespostaOpcao != nil {
					if o, ok := achar(p.Opcoes, *p.RespostaOpcao); ok {
						a.Opcao = &o
					}
				}
			}
			// Ignora avisos já consumidos ou em estado incerto na tabela durável aviso_entrega.
			var stDuravel string
			errSt := tx.QueryRowContext(ctx, `SELECT status FROM aviso_entrega WHERE chave = ?`, ChaveDuravelAviso(a)).Scan(&stDuravel)
			if errSt == nil && (stDuravel == StatusAvisoConsumida || stDuravel == StatusAvisoIncerta) {
				continue
			}
			if a.Pane, a.Vinculo, err = paneEVinculoDeAviso(ctx, tx, p.OndaID); err != nil {
				return err
			}
			avisos = append(avisos, a)
		}
		return nil
	})
	return avisos, err
}

// MarcarAvisada grava que o coordenador recebeu o aviso. Confirma a versão da resposta que foi
// avisada (resposta_versao), não um horário: resposta trocada depois da leitura do aviso, mesmo no
// mesmo segundo, não conta, e o aviso novo ainda é devido.
func (s *Store) MarcarAvisada(ctx context.Context, a Aviso) error {
	return s.escrever(ctx, func(tx *tx) error {
		var alvo usAlvo
		var err error
		if alvo, err = operarUS(ctx, tx, a.Pendencia.RefUS(), nil); err != nil {
			return err
		}
		var res sql.Result
		switch a.Tipo {
		case AvisoResposta:
			if a.Pendencia.EhLote {
				for _, it := range a.Pendencia.Itens {
					if it.RespostaVersao > it.AvisadaVersao {
						if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item SET avisada_versao = ?
							WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao = ?`,
							it.RespostaVersao, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, it.Codigo, it.RespostaVersao); err != nil {
							return err
						}
					}
				}
				var pendentesAviso int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
					alvo.Projeto, alvo.Ref, a.Pendencia.Numero).Scan(&pendentesAviso); err != nil {
					return err
				}
				if pendentesAviso == 0 {
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
						s.agora(), alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
				} else {
					return nil
				}
			} else {
				res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND respondida_em IS NOT NULL AND avisada_em IS NULL`,
					s.agora(), alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
			}
		default:
			res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
				s.agora(), alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.registrar(ctx, tx, evento{coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.avisada",
			detalhe: map[string]any{"id": a.Pendencia.ID, "aviso": a.Tipo, "coordenador": a.Coordenador}})
	})
}

// RegistrarFalhaAviso grava pend.aviso_falhou (o coordenador não existe) uma vez por aviso:
// o ciclo seguinte não repete o evento nem a marca. O aviso continua devido.
func (s *Store) RegistrarFalhaAviso(ctx context.Context, a Aviso, motivo string) error {
	return s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, a.Pendencia.RefUS(), nil)
		if err != nil {
			return err
		}
		// Só marca se a resposta ainda é a do aviso que falhou: trocada nesse meio-tempo, o aviso novo
		// ainda não foi tentado, e não pode herdar o "sem coordenador" do velho.
		res, err := tx.ExecContext(ctx, `UPDATE pendencia SET aviso_falhou_em = ? WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND aviso_falhou_em IS NULL`,
			s.agora(), alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return s.registrar(ctx, tx, evento{coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "pend.aviso_falhou",
			detalhe: map[string]any{"id": a.Pendencia.ID, "aviso": a.Tipo, "coordenador": a.Coordenador, "motivo": motivo}})
	})
}

// ConferirArquivoPendencia confere o conteúdo atual do arquivo de uma pendência já registrada
// (hash) e grava a mudança no diário, uma vez por conteúdo. Não toca na pendência em si.
func (s *Store) ConferirArquivoPendencia(ctx context.Context, u refs.US, slug, arquivo, hash string) (alterada bool, err error) {
	err = s.escrever(ctx, func(tx *tx) error {
		// Autoriza antes de procurar o slug: o erro não conta o que há numa onda alheia.
		alvo, err := operarUS(ctx, tx, u, nil)
		if err != nil {
			return err
		}
		var numero int
		var registrado, visto *string
		err = tx.QueryRowContext(ctx, `SELECT numero, arquivo_hash, arquivo_alterado FROM pendencia WHERE projeto = ? AND ref = ? AND slug = ?`, u.Projeto, u.Ref, slug).
			Scan(&numero, &registrado, &visto)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("%s não tem pendência com o slug %q", u.Chave(), slug), "")
		}
		if err != nil {
			return err
		}
		alterada, err = s.conferirArquivo(ctx, tx, alvo, numero, slug, arquivo, registrado, visto, hash)
		return err
	})
	return alterada, err
}
