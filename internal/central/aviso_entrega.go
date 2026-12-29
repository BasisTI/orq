package central

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/refs"
)

// Status duráveis de entrega/consumo de um aviso (US #158 C4).
const (
	StatusAvisoPendente      = "pendente"
	StatusAvisoReservada     = "reservada"
	StatusAvisoEntregue      = "entregue"
	StatusAvisoIncerta       = "incerta"
	StatusAvisoConsumida     = "consumida"
	StatusAvisoFalhaPreEnvio = "falha_pre_envio"
)

// Tipos de efeito distintos (nunca colidem entre pergunta inicial, resposta e resumo).
const (
	TipoEfeitoPerguntaInicial   = "pergunta_inicial"
	TipoEfeitoRespostaPendencia = "resposta_pendencia"
	TipoEfeitoRespostaItem      = "resposta_item"
	TipoEfeitoResumoMudanca     = "resumo_mudanca"
)

// TTLReservaAvisoPadrao é o prazo após o qual uma reserva abandonada (queda antes do envio)
// pode ser recuperada por outro emissor (S4).
const TTLReservaAvisoPadrao = 2 * time.Minute

// ChaveAvisoEntrega descreve a identidade durável de um efeito a entregar/consumir.
type ChaveAvisoEntrega struct {
	Chave              string         `json:"chave"`
	OndaID             int64          `json:"onda_id"`
	Projeto            string         `json:"projeto"`
	Ref                int            `json:"ref"`
	Coordenador        string         `json:"coordenador"`
	VinculoInstanciaID *int64         `json:"vinculo_instancia_id,omitempty"`
	TipoEfeito         string         `json:"tipo_efeito"`
	Referencia         string         `json:"referencia"`
	Versao             int            `json:"versao"`
	TipoAviso          string         `json:"tipo_aviso,omitempty"` // abertura | resposta
	PendNumero         int            `json:"pend_numero,omitempty"`
	ItensVersao        map[string]int `json:"itens_versao,omitempty"` // B5: item_codigo -> resposta_versao entregue
}

// AvisoEntrega é o registro persistido na tabela aviso_entrega.
type AvisoEntrega struct {
	Chave              string  `json:"chave"`
	OndaID             int64   `json:"onda_id"`
	Projeto            string  `json:"projeto"`
	Ref                int     `json:"ref"`
	Coordenador        string  `json:"coordenador"`
	MaquinaID          *int64  `json:"maquina_id,omitempty"`
	VinculoInstanciaID *int64  `json:"vinculo_instancia_id,omitempty"`
	TipoEfeito         string  `json:"tipo_efeito"`
	Referencia         string  `json:"referencia"`
	Versao             int     `json:"versao"`
	Status             string  `json:"status"`
	Emissor            *string `json:"emissor,omitempty"`
	ReservadaEm        *string `json:"reservada_em,omitempty"`
	EntregueEm         *string `json:"entregue_em,omitempty"`
	ConsumidaEm        *string `json:"consumida_em,omitempty"`
	ConsumidaPor       *string `json:"consumida_por,omitempty"`
	MotivoErro         *string `json:"motivo_erro,omitempty"`
	AtualizadaEm       string  `json:"atualizada_em"`
}

// TagCorrelacaoRecibo calcula a assinatura determinística que vincula um recibo de entrega
// à instância do receptor, ao vínculo imutável e à chave exata do efeito (incluindo versão).
func TagCorrelacaoRecibo(instanciaID string, vinculoID int64, chave string) string {
	inst := strings.TrimSpace(instanciaID)
	ch := strings.TrimSpace(chave)
	if inst == "" || vinculoID <= 0 || ch == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("orq-recibo-v1\x00%s\x00%d\x00%s", inst, vinculoID, ch)))
	return hex.EncodeToString(sum[:12])
}

// motivoPromocaoReciboValido valida a prova de recibo usada para promover 'incerta'/'reservada' -> 'entregue'
// ("recibo:<ReciboID>" ou "recibo:<ReciboID>:<InstanciaID>", aceitando lista separada por vírgula para lotes),
// recusando vazio, só espaços, segmentos vazios e caracteres de controle/espaço (B5).
func motivoPromocaoReciboValido(motivo string) bool {
	m := strings.TrimSpace(motivo)
	if !strings.HasPrefix(m, "recibo:") {
		return false
	}
	lista := strings.TrimPrefix(m, "recibo:")
	if lista == "" || strings.TrimSpace(lista) != lista || strings.ContainsAny(lista, " \t\r\n") {
		return false
	}
	itens := strings.Split(lista, ",")
	if len(itens) == 0 {
		return false
	}
	for _, id := range itens {
		if id == "" || strings.TrimSpace(id) != id {
			return false
		}
		for _, parte := range strings.Split(id, ":") {
			if strings.TrimSpace(parte) == "" {
				return false
			}
			for _, r := range parte {
				if r < 0x20 || r == 0x7f {
					return false
				}
			}
		}
	}
	return true
}

// reciboCorrelacionadoParaChave comprova que o motivo contém um ReciboID emitido pelo receptor
// da instância/vínculo exatamente para aquela chave unitária (impedindo confirmação cruzada
// com recibo de outra pendência, outro item ou outra versão — C8 R16).
func reciboCorrelacionadoParaChave(motivo, instanciaID string, vinculoID int64, chave string) bool {
	if !motivoPromocaoReciboValido(motivo) {
		return false
	}
	inst := strings.TrimSpace(instanciaID)
	tag := TagCorrelacaoRecibo(inst, vinculoID, chave)
	if inst == "" || tag == "" {
		return false
	}
	prefixo := "rec-" + inst + "-" + tag + "-"
	lista := strings.TrimPrefix(strings.TrimSpace(motivo), "recibo:")
	for _, token := range strings.Split(lista, ",") {
		partes := strings.Split(token, ":")
		if len(partes) > 2 {
			continue
		}
		if len(partes) == 2 && partes[1] != inst {
			continue
		}
		recID := partes[0]
		if !strings.HasPrefix(recID, prefixo) {
			continue
		}
		sufixo := strings.TrimPrefix(recID, prefixo)
		if sufixo == "" {
			continue
		}
		soDigitos := true
		for _, r := range sufixo {
			if r < '0' || r > '9' {
				soDigitos = false
				break
			}
		}
		if soDigitos {
			return true
		}
	}
	return false
}

// ChaveDuravelAviso constrói a chave estável por destinatário, tipo de efeito, referência e versão
// (incluindo versão por item em lotes — B5).
func ChaveDuravelAviso(a Aviso) string {
	efeito := TipoEfeitoPerguntaInicial
	if a.Tipo == AvisoResposta {
		if a.Pendencia.EhLote {
			efeito = TipoEfeitoRespostaItem
			var partes []string
			for _, it := range a.Pendencia.Itens {
				if it.RespostaVersao > it.AvisadaVersao {
					partes = append(partes, fmt.Sprintf("%s:v%d", it.Codigo, it.RespostaVersao))
				}
			}
			if len(partes) > 0 {
				return fmt.Sprintf("aviso:%s:%s:%s:%s", a.Coordenador, efeito, a.Pendencia.Chave, strings.Join(partes, ","))
			}
		} else {
			efeito = TipoEfeitoRespostaPendencia
		}
	}
	return fmt.Sprintf("aviso:%s:%s:%s:v%d", a.Coordenador, efeito, a.Pendencia.Chave, a.Pendencia.RespostaVersao)
}

func reservaExpirada(reservadaEm sql.NullString, agora string, ttl time.Duration) bool {
	if !reservadaEm.Valid || strings.TrimSpace(reservadaEm.String) == "" {
		return true
	}
	tRes, err1 := time.Parse(time.RFC3339, reservadaEm.String)
	tAgo, err2 := time.Parse(time.RFC3339, agora)
	if err1 != nil || err2 != nil {
		return false
	}
	return tAgo.Sub(tRes) >= ttl
}

type chaveUnitaria struct {
	chave  string
	codigo string
	versao int
}

func tipoEfeitoConhecido(t string) bool {
	switch t {
	case TipoEfeitoPerguntaInicial, TipoEfeitoRespostaPendencia, TipoEfeitoRespostaItem, TipoEfeitoResumoMudanca:
		return true
	}
	return false
}

// chaveDeclaraIdentidadeCanonica indica que a chave usa a gramática canônica de aviso
// (contém um tipo de efeito conhecido como segmento separado por ':'). Chaves legadas
// opacas (sem esses segmentos) continuam aceitas, mas passam a ser conferidas por coerência
// de campos e escopo; qualquer chave que declare a gramática canônica é confrontada inteira
// com o destino canônico derivado dos campos.
func chaveDeclaraIdentidadeCanonica(chave string) bool {
	for _, p := range strings.Split(strings.TrimSpace(chave), ":") {
		if tipoEfeitoConhecido(p) {
			return true
		}
	}
	return false
}

func chaveCanonicaNaoItem(coordenador, tipoEfeito, referencia string, versao int) string {
	if tipoEfeito == TipoEfeitoResumoMudanca {
		return fmt.Sprintf("aviso:%s:%s:%s:s%d", coordenador, tipoEfeito, referencia, versao)
	}
	return fmt.Sprintf("aviso:%s:%s:%s:v%d", coordenador, tipoEfeito, referencia, versao)
}

func chaveCanonicaAgregadoItem(coordenador, tipoEfeito, referencia string, itens map[string]int) string {
	cods := make([]string, 0, len(itens))
	for cod := range itens {
		cods = append(cods, cod)
	}
	sort.Strings(cods)
	partes := make([]string, 0, len(cods))
	for _, cod := range cods {
		partes = append(partes, fmt.Sprintf("%s:v%d", cod, itens[cod]))
	}
	return fmt.Sprintf("aviso:%s:%s:%s:%s", coordenador, tipoEfeito, referencia, strings.Join(partes, ","))
}

func conflitoIdentidadeAviso(chave, motivo string) error {
	return conflito("destino_aviso_divergente",
		fmt.Sprintf("identidade persistida do aviso %q diverge: %s", chave, motivo),
		"reserve e confirme o aviso com a identidade canônica completa")
}

// validarIdentidadePersistidaAviso aplica a mesma regra canônica aos dados já persistidos
// em aviso_entrega (chave, coordenador, tipo, referência, versão e escopo), recusando
// reservas antigas corrompidas antes de qualquer nova gravação.
func validarIdentidadePersistidaAviso(projeto string, ref int, chave, coordenador, tipoEfeito, referencia string, versao int) error {
	if p, err := refs.ParsePend(referencia); err == nil {
		if p.US.Projeto != "" && p.US.Projeto != projeto {
			return conflitoIdentidadeAviso(chave, fmt.Sprintf("referência %q diverge do projeto persistido %q", referencia, projeto))
		}
		if p.US.Ref != ref {
			return conflitoIdentidadeAviso(chave, fmt.Sprintf("referência %q diverge da US persistida %d", referencia, ref))
		}
	}
	if !chaveDeclaraIdentidadeCanonica(chave) && !strings.HasPrefix(strings.TrimSpace(chave), "aviso:"+strings.TrimSpace(coordenador)+":") {
		return nil
	}
	if !tipoEfeitoConhecido(tipoEfeito) {
		return conflitoIdentidadeAviso(chave, fmt.Sprintf("tipo_efeito persistido %q desconhecido", tipoEfeito))
	}
	if tipoEfeito == TipoEfeitoRespostaItem {
		pref := fmt.Sprintf("aviso:%s:%s:%s:", coordenador, TipoEfeitoRespostaItem, referencia)
		if !strings.HasPrefix(chave, pref) {
			return conflitoIdentidadeAviso(chave, "prefixo/coordenador/tipo/referência divergem do item persistido")
		}
		resto := strings.TrimPrefix(chave, pref)
		suf := fmt.Sprintf(":v%d", versao)
		if !strings.HasSuffix(resto, suf) {
			return conflitoIdentidadeAviso(chave, fmt.Sprintf("versão persistida %d não corresponde à chave", versao))
		}
		cod := strings.TrimSuffix(resto, suf)
		if cod == "" || strings.TrimSpace(cod) != cod || strings.ContainsAny(cod, ":,") || versao < 1 {
			return conflitoIdentidadeAviso(chave, "código de item ausente, inválido ou ambíguo")
		}
		return nil
	}
	canon := chaveCanonicaNaoItem(coordenador, tipoEfeito, referencia, versao)
	if chave != canon {
		return conflitoIdentidadeAviso(chave, fmt.Sprintf("chave divergente da identidade canônica esperada %q", canon))
	}
	return nil
}

// validarCoerenciaChaveAviso (P4/B2, P7/B5 R5, C8 R17/R18) garante que Chave, Referencia,
// PendNumero, Projeto/Ref, TipoAviso/TipoEfeito e ItensVersao/Versao sejam 100% coerentes antes
// de qualquer leitura ou escrita em aviso_entrega, impedindo tanto adulteração de destino quanto
// gravação de chave futura com mapa antigo ou item sem versão coerente.
func validarCoerenciaChaveAviso(it ChaveAvisoEntrega) (string, []chaveUnitaria, error) {
	if strings.TrimSpace(it.Referencia) != "" {
		if pRef, errP := refs.ParsePend(it.Referencia); errP == nil {
			if pRef.US.Projeto != "" && strings.TrimSpace(it.Projeto) != "" && pRef.US.Projeto != strings.TrimSpace(it.Projeto) {
				return "", nil, conflito("destino_aviso_divergente",
					fmt.Sprintf("referência %q diverge do projeto informado %q", it.Referencia, it.Projeto),
					"derive projeto, US e número da mesma pendência")
			}
			if it.Ref > 0 && pRef.US.Ref != it.Ref {
				return "", nil, conflito("destino_aviso_divergente",
					fmt.Sprintf("referência %q diverge da US informada %d", it.Referencia, it.Ref),
					"derive projeto, US e número da mesma pendência")
			}
			if it.PendNumero > 0 && pRef.Numero != it.PendNumero {
				return "", nil, conflito("destino_aviso_divergente",
					fmt.Sprintf("pend_numero %d diverge da referência %q (esperado P%d)", it.PendNumero, it.Referencia, pRef.Numero),
					"informe o mesmo número de pendência da reserva/referência")
			}
		}
	}
	if ta := strings.TrimSpace(it.TipoAviso); ta != "" && strings.TrimSpace(it.TipoEfeito) != "" {
		switch it.TipoEfeito {
		case TipoEfeitoPerguntaInicial:
			if ta != AvisoAbertura {
				return "", nil, conflito("destino_aviso_divergente",
					fmt.Sprintf("tipo_aviso %q diverge do tipo_efeito %q", ta, it.TipoEfeito),
					"use tipo_aviso=abertura para pergunta_inicial")
			}
		case TipoEfeitoRespostaPendencia, TipoEfeitoRespostaItem:
			if ta != AvisoResposta {
				return "", nil, conflito("destino_aviso_divergente",
					fmt.Sprintf("tipo_aviso %q diverge do tipo_efeito %q", ta, it.TipoEfeito),
					"use tipo_aviso=resposta para efeitos de resposta")
			}
		}
	}
	if len(it.ItensVersao) > 0 {
		if it.TipoEfeito != "" && it.TipoEfeito != TipoEfeitoRespostaItem {
			return "", nil, conflito("destino_aviso_divergente",
				fmt.Sprintf("tipo_efeito %q diverge de itens_versao (esperado %q)", it.TipoEfeito, TipoEfeitoRespostaItem),
				"use tipo_efeito=resposta_item para itens_versao")
		}
		cods := make([]string, 0, len(it.ItensVersao))
		for cod, ver := range it.ItensVersao {
			if strings.TrimSpace(cod) == "" || ver < 1 || strings.ContainsAny(cod, ":,") {
				return "", nil, uso(fmt.Sprintf("item/versão inválido em itens_versao (%q=%d)", cod, ver), "")
			}
			cods = append(cods, cod)
		}
		sort.Strings(cods)
		units := make([]chaveUnitaria, 0, len(cods))
		for _, cod := range cods {
			ver := it.ItensVersao[cod]
			units = append(units, chaveUnitaria{
				chave:  fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", it.Coordenador, TipoEfeitoRespostaItem, it.Referencia, cod, ver),
				codigo: cod,
				versao: ver,
			})
		}
		canon := chaveCanonicaAgregadoItem(it.Coordenador, TipoEfeitoRespostaItem, it.Referencia, it.ItensVersao)
		if strings.TrimSpace(it.Chave) != "" && it.Chave != canon {
			return "", nil, conflito("chave_aviso_divergente",
				fmt.Sprintf("chave %q diverge do mapa itens_versao informado (esperada %q)", it.Chave, canon),
				"derive a chave exatamente a partir das versões efetivamente observadas")
		}
		return canon, units, nil
	}
	if it.TipoEfeito == TipoEfeitoRespostaItem {
		return "", nil, uso("resposta_item exige itens_versao com o código e a versão do item",
			"informe itens_versao com o item e a versão efetivamente entregues")
	}
	if strings.TrimSpace(it.Chave) != "" &&
		(chaveDeclaraIdentidadeCanonica(it.Chave) || strings.HasPrefix(strings.TrimSpace(it.Chave), "aviso:"+strings.TrimSpace(it.Coordenador)+":")) {
		if !tipoEfeitoConhecido(it.TipoEfeito) {
			return "", nil, conflito("chave_aviso_divergente",
				fmt.Sprintf("tipo_efeito %q diverge do tipo declarado na chave %q", it.TipoEfeito, it.Chave),
				"derive a chave exatamente da identidade canônica do aviso")
		}
		canon := chaveCanonicaNaoItem(it.Coordenador, it.TipoEfeito, it.Referencia, it.Versao)
		if it.Chave != canon {
			return "", nil, conflito("chave_aviso_divergente",
				fmt.Sprintf("chave %q diverge do destino canônico informado (esperada %q)", it.Chave, canon),
				"derive a chave exatamente do coordenador, tipo, referência e versão")
		}
	}
	return it.Chave, []chaveUnitaria{{chave: it.Chave, versao: it.Versao}}, nil
}

// ReservarAvisos reivindica exclusivamente no Postgres um lote de avisos antes do envio ao Herdr.
// B2: isola estritamente por titular/US (nunca altera chave pertencente a outra US/onda).
// S4 (R5): para lotes, reserva cada (item, versão) individualmente para impedir colisão entre A e A+B.
func (s *Store) ReservarAvisos(ctx context.Context, emissor string, itens []ChaveAvisoEntrega) ([]ChaveAvisoEntrega, error) {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return nil, uso("emissor obrigatório para reservar avisos", "")
	}
	if len(itens) == 0 {
		return nil, nil
	}
	var reservadas []ChaveAvisoEntrega
	err := s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		var maqID *int64
		if ml, _, ok := maquinaDoContexto(ctx); ok && ml.Chave != "" {
			var mid int64
			if errM := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE chave = ? LIMIT 1`, ml.Chave).Scan(&mid); errM == nil && mid > 0 {
				maqID = &mid
			}
		}
		reservarChave := func(alvo usAlvo, it ChaveAvisoEntrega, ch string, ver int, vinculoOnda *int64) (bool, error) {
			var stAtual, exProj, exCoord, exTipoEfeito, exReferencia string
			var exRef, exVersao int
			var exOnda int64
			var exVinculo sql.NullInt64
			var emAtual, resEm sql.NullString
			errQ := tx.QueryRowContext(ctx, `SELECT status, emissor, reservada_em, projeto, ref, onda_id,
				coordenador, tipo_efeito, referencia, versao, vinculo_instancia_id FROM aviso_entrega WHERE chave = ?`, ch).
				Scan(&stAtual, &emAtual, &resEm, &exProj, &exRef, &exOnda, &exCoord, &exTipoEfeito, &exReferencia, &exVersao, &exVinculo)
			switch {
			case errQ == sql.ErrNoRows:
				if _, err := tx.ExecContext(ctx, `INSERT INTO aviso_entrega
					(chave, onda_id, projeto, ref, coordenador, maquina_id, vinculo_instancia_id, tipo_efeito, referencia, versao, status, emissor, reservada_em, atualizada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ch, alvo.ondaID, alvo.Projeto, alvo.Ref, it.Coordenador, maqID, vinculoOnda, it.TipoEfeito, it.Referencia, ver, StatusAvisoReservada, emissor, agora, agora); err != nil {
					return false, err
				}
				return true, nil
			case errQ != nil:
				return false, errQ
			case exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID:
				return false, naoEncontrado("chave de aviso pertence a outro escopo", "")
			}
			if err := validarIdentidadePersistidaAviso(exProj, exRef, ch, exCoord, exTipoEfeito, exReferencia, exVersao); err != nil {
				return false, err
			}
			if exCoord != it.Coordenador || exTipoEfeito != it.TipoEfeito || exReferencia != it.Referencia || exVersao != ver {
				return false, conflito("destino_aviso_divergente",
					fmt.Sprintf("destino persistido do aviso %q diverge da reserva (%q/%q/%q/v%d != %q/%q/%q/v%d)",
						ch, exCoord, exTipoEfeito, exReferencia, exVersao, it.Coordenador, it.TipoEfeito, it.Referencia, ver),
					"reserve usando exatamente o destino já persistido")
			}
			if exVinculo.Valid && (vinculoOnda == nil || exVinculo.Int64 != *vinculoOnda) {
				return false, conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo persistido do aviso %q diverge do vínculo da onda", ch),
					"derive a reserva do vínculo imutável fixado na criação da onda")
			}
			switch {
			case stAtual == StatusAvisoPendente || stAtual == StatusAvisoFalhaPreEnvio:
				if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, emissor = ?, reservada_em = ?, vinculo_instancia_id = COALESCE(vinculo_instancia_id, ?), motivo_erro = NULL, atualizada_em = ?
					WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
					StatusAvisoReservada, emissor, agora, vinculoOnda, agora, ch, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
					return false, err
				}
				return true, nil
			case stAtual == StatusAvisoReservada && reservaExpirada(resEm, agora, TTLReservaAvisoPadrao):
				// S4: expirar reserva NÃO comprova ausência de envio (pode ter caído entre aceite e recibo).
				if _, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, motivo_erro = ?, atualizada_em = ?
					WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
					StatusAvisoIncerta, "reserva_expirada_sem_recibo", agora, ch, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
					return false, err
				}
				return false, nil
			default:
				return false, nil
			}
		}
		for _, it := range itens {
			_, units, errVal := validarCoerenciaChaveAviso(it)
			if errVal != nil {
				return errVal
			}
			alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
			if err != nil {
				return err
			}
			// Deriva estritamente o vínculo imutável e o runtime fixados na criação da onda (A1 / R2 #1).
			var rtOnda string
			var vinculoOnda *int64
			if err := tx.QueryRowContext(ctx, `SELECT runtime, vinculo_instancia_id FROM onda WHERE id = ?`, alvo.ondaID).Scan(&rtOnda, &vinculoOnda); err != nil {
				return err
			}
			if rtOnda == RuntimeHerdrCore {
				if err := exigirAPIDesktop(ctx, "ReservarAvisos"); err != nil {
					return err
				}
			}
			if it.VinculoInstanciaID != nil && (vinculoOnda == nil || *it.VinculoInstanciaID != *vinculoOnda) {
				esperado := "nenhum"
				if vinculoOnda != nil {
					esperado = fmt.Sprintf("%d", *vinculoOnda)
				}
				return conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo de instância %d diverge do vínculo fixado na onda %d (%s)", *it.VinculoInstanciaID, alvo.ondaID, esperado),
					"derive a reserva do vínculo imutável fixado na criação da onda")
			}
			it.VinculoInstanciaID = vinculoOnda
			if len(it.ItensVersao) > 0 {
				ganhos := map[string]int{}
				var partes []string
				for _, u := range units {
					ok, errR := reservarChave(alvo, it, u.chave, u.versao, vinculoOnda)
					if errR != nil {
						return errR
					}
					if ok {
						ganhos[u.codigo] = u.versao
						partes = append(partes, fmt.Sprintf("%s:v%d", u.codigo, u.versao))
					}
				}
				if len(ganhos) > 0 {
					itGanho := it
					itGanho.ItensVersao = ganhos
					itGanho.Chave = fmt.Sprintf("aviso:%s:%s:%s:%s", it.Coordenador, TipoEfeitoRespostaItem, it.Referencia, strings.Join(partes, ","))
					reservadas = append(reservadas, itGanho)
				}
			} else {
				ok, errR := reservarChave(alvo, it, it.Chave, it.Versao, vinculoOnda)
				if errR != nil {
					return errR
				}
				if ok {
					reservadas = append(reservadas, it)
				}
			}
		}
		return nil
	})
	return reservadas, err
}

// ConfirmarEntregaAvisos conclui uma reserva após a chamada de envio (exigindo mesmo escopo, emissor e coerência chave/itens — B2/R5).
func (s *Store) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []ChaveAvisoEntrega, status, motivo string) error {
	emissor = strings.TrimSpace(emissor)
	if emissor == "" {
		return uso("emissor obrigatório para confirmar entrega de avisos", "")
	}
	if status != StatusAvisoEntregue && status != StatusAvisoFalhaPreEnvio && status != StatusAvisoIncerta {
		return uso(fmt.Sprintf("status de confirmação %q inválido", status), "")
	}
	return s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		type destinoPersistido struct {
			coordenador string
			tipoEfeito  string
			referencia  string
			versao      int
			pendNumero  int
			tipoAviso   string
		}
		confirmarChave := func(alvo usAlvo, it ChaveAvisoEntrega, u chaveUnitaria) (bool, destinoPersistido, error) {
			ch := u.chave
			var exProj string
			var exRef int
			var exOnda int64
			var exCoord string
			var exTipoEfeito string
			var exReferencia string
			var exEmissor sql.NullString
			var exStatus string
			var exVersao int
			var aeVinculo, ondaVinculo sql.NullInt64
			var exInstanciaID string
			var exRuntime string
			errQ := tx.QueryRowContext(ctx, `SELECT ae.projeto, ae.ref, ae.onda_id, ae.coordenador, ae.tipo_efeito, ae.referencia, ae.emissor, ae.status, ae.versao,
				ae.vinculo_instancia_id,
				o.vinculo_instancia_id,
				COALESCE(v.instancia_receptor_id, ''),
				o.runtime
				FROM aviso_entrega ae
				JOIN onda o ON o.id = ae.onda_id
				LEFT JOIN coordenador_vinculo_instancia v ON v.id = COALESCE(ae.vinculo_instancia_id, o.vinculo_instancia_id)
				WHERE ae.chave = ?`, ch).
				Scan(&exProj, &exRef, &exOnda, &exCoord, &exTipoEfeito, &exReferencia, &exEmissor, &exStatus, &exVersao, &aeVinculo, &ondaVinculo, &exInstanciaID, &exRuntime)
			if errQ == sql.ErrNoRows {
				return false, destinoPersistido{}, conflito("reserva_inexistente", fmt.Sprintf("aviso %q não possui reserva ativa para confirmação", ch), "reserve o aviso antes de confirmar entrega")
			}
			if errQ != nil {
				return false, destinoPersistido{}, errQ
			}
			if exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID {
				return false, destinoPersistido{}, naoEncontrado("chave de aviso pertence a outro escopo", "")
			}
			if aeVinculo.Valid && ondaVinculo.Valid && aeVinculo.Int64 != ondaVinculo.Int64 {
				return false, destinoPersistido{}, conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo persistido %d diverge do vínculo da onda %d para o aviso %q", aeVinculo.Int64, ondaVinculo.Int64, ch),
					"confirme usando o vínculo imutável fixado na onda")
			}
			exVinculoID := aeVinculo
			if !exVinculoID.Valid {
				exVinculoID = ondaVinculo
			}
			if err := validarIdentidadePersistidaAviso(exProj, exRef, ch, exCoord, exTipoEfeito, exReferencia, exVersao); err != nil {
				return false, destinoPersistido{}, err
			}
			if strings.TrimSpace(it.Coordenador) != "" && strings.TrimSpace(it.Coordenador) != exCoord {
				return false, destinoPersistido{}, conflito("destino_aviso_divergente",
					fmt.Sprintf("coordenador %q diverge do coordenador persistido %q para o aviso %q", it.Coordenador, exCoord, ch),
					"confirme usando o destinatário persistido na reserva")
			}
			if strings.TrimSpace(it.TipoEfeito) != "" && strings.TrimSpace(it.TipoEfeito) != exTipoEfeito {
				return false, destinoPersistido{}, conflito("destino_aviso_divergente",
					fmt.Sprintf("tipo_efeito %q diverge do tipo persistido %q para o aviso %q", it.TipoEfeito, exTipoEfeito, ch),
					"confirme usando o tipo de efeito persistido na reserva")
			}
			if strings.TrimSpace(it.Referencia) != "" && strings.TrimSpace(it.Referencia) != exReferencia {
				return false, destinoPersistido{}, conflito("destino_aviso_divergente",
					fmt.Sprintf("referência %q diverge da referência persistida %q para o aviso %q", it.Referencia, exReferencia, ch),
					"confirme usando a referência persistida na reserva")
			}
			dest := destinoPersistido{
				coordenador: exCoord,
				tipoEfeito:  exTipoEfeito,
				referencia:  exReferencia,
				versao:      exVersao,
			}
			switch exTipoEfeito {
			case TipoEfeitoPerguntaInicial:
				dest.tipoAviso = AvisoAbertura
			case TipoEfeitoRespostaPendencia, TipoEfeitoRespostaItem:
				dest.tipoAviso = AvisoResposta
			}
			if ta := strings.TrimSpace(it.TipoAviso); ta != "" && dest.tipoAviso != "" && ta != dest.tipoAviso {
				return false, destinoPersistido{}, conflito("destino_aviso_divergente",
					fmt.Sprintf("tipo_aviso %q diverge do tipo persistido %q (%s) para o aviso %q", ta, dest.tipoAviso, exTipoEfeito, ch),
					"confirme usando o tipo de aviso coerente com a reserva")
			}
			if pRef, errP := refs.ParsePend(exReferencia); errP == nil {
				if (pRef.US.Projeto != "" && pRef.US.Projeto != exProj) || pRef.US.Ref != exRef {
					return false, destinoPersistido{}, conflito("destino_aviso_divergente",
						fmt.Sprintf("referência persistida %q diverge da US %s/%d", exReferencia, exProj, exRef),
						"corrija o destino da reserva")
				}
				dest.pendNumero = pRef.Numero
				if it.PendNumero > 0 && it.PendNumero != pRef.Numero {
					return false, destinoPersistido{}, conflito("destino_aviso_divergente",
						fmt.Sprintf("pend_numero %d diverge da pendência persistida P%d (%q)", it.PendNumero, pRef.Numero, exReferencia),
						"confirme exatamente a pendência vinculada à reserva")
				}
			} else if it.PendNumero > 0 {
				return false, destinoPersistido{}, conflito("destino_aviso_divergente",
					fmt.Sprintf("pend_numero %d informado para aviso sem referência de pendência (%q)", it.PendNumero, exReferencia),
					"não associe pendência a um efeito de outro tipo")
			}
			if u.versao != exVersao {
				return false, destinoPersistido{}, conflito("versao_aviso_divergente",
					fmt.Sprintf("aviso %q está na versão %d e não %d", ch, exVersao, u.versao),
					"confirme exatamente a versão persistida na reserva")
			}
			if it.VinculoInstanciaID != nil && (!exVinculoID.Valid || *it.VinculoInstanciaID != exVinculoID.Int64) {
				persistido := "nenhum"
				if exVinculoID.Valid {
					persistido = fmt.Sprintf("%d", exVinculoID.Int64)
				}
				return false, destinoPersistido{}, conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo de instância %d diverge do vínculo persistido %s para o aviso %q", *it.VinculoInstanciaID, persistido, ch),
					"confirme usando o vínculo imutável fixado na onda")
			}
			// S12 / C8 R15 / R16 / R17: promoção explícita de 'incerta' ou 'reservada' (após queda/reinício
			// do daemon antes da confirmação central) para 'entregue' mediante prova de recibo
			// válido E correlacionado à chave, versão e vínculo exatos do efeito (sem aceitar prova alheia).
			if status == StatusAvisoEntregue && strings.HasPrefix(strings.TrimSpace(motivo), "recibo:") {
				if !motivoPromocaoReciboValido(motivo) {
					return false, destinoPersistido{}, conflito("recibo_invalido",
						fmt.Sprintf("recibo vazio ou malformado no motivo %q para o aviso %q", motivo, ch),
						"informe o identificador do recibo após recibo:")
				}
				if exRuntime != RuntimeHerdrCore || !exVinculoID.Valid || exVinculoID.Int64 <= 0 || strings.TrimSpace(exInstanciaID) == "" ||
					!reciboCorrelacionadoParaChave(motivo, exInstanciaID, exVinculoID.Int64, ch) {
					return false, destinoPersistido{}, conflito("recibo_invalido",
						fmt.Sprintf("recibo não correlacionado à chave %q (versão %d, vínculo %d)", ch, exVersao, exVinculoID.Int64),
						"consulte no receptor dedicado o recibo específico deste efeito antes de confirmar")
				}
				if exStatus == StatusAvisoEntregue {
					return false, dest, nil // replay idempotente com recibo próprio correlacionado
				}
				if exStatus == StatusAvisoIncerta || exStatus == StatusAvisoReservada {
					resUpd, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
						SET status = ?,
						    emissor = ?,
						    entregue_em = COALESCE(?, entregue_em),
						    motivo_erro = NULL,
						    atualizada_em = ?
						WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ? AND status IN (?, ?)`,
						StatusAvisoEntregue, emissor, agora, agora, ch, alvo.Projeto, alvo.Ref, alvo.ondaID, StatusAvisoIncerta, StatusAvisoReservada)
					if err != nil {
						return false, destinoPersistido{}, err
					}
					aff, _ := resUpd.RowsAffected()
					return aff == 1, dest, nil
				}
			}
			if exStatus == status && exEmissor.Valid && exEmissor.String == emissor {
				return false, dest, nil // replay idempotente
			}
			if !exEmissor.Valid || exEmissor.String == "" || exEmissor.String != emissor {
				return false, destinoPersistido{}, conflito("emissor_divergente", fmt.Sprintf("aviso %q reservado por %q e não por %q", ch, exEmissor.String, emissor), "")
			}
			if exStatus != StatusAvisoReservada {
				return false, destinoPersistido{}, conflito("reserva_nao_ativa", fmt.Sprintf("aviso %q está em status %q (esperado %q)", ch, exStatus, StatusAvisoReservada), "")
			}
			var entregueEm any
			if status == StatusAvisoEntregue {
				entregueEm = agora
			}
			resUpd, err := tx.ExecContext(ctx, `UPDATE aviso_entrega
				SET status = ?,
				    entregue_em = COALESCE(?, entregue_em),
				    motivo_erro = ?,
				    atualizada_em = ?
				WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ? AND status = ? AND emissor = ?`,
				status, entregueEm, nulo(motivo), agora, ch, alvo.Projeto, alvo.Ref, alvo.ondaID, StatusAvisoReservada, emissor)
			if err != nil {
				return false, destinoPersistido{}, err
			}
			aff, _ := resUpd.RowsAffected()
			if aff != 1 {
				return false, destinoPersistido{}, conflito("reserva_nao_ativa", fmt.Sprintf("transição condicional da reserva %q falhou", ch), "")
			}
			return true, dest, nil
		}
		for _, it := range itens {
			_, units, errVal := validarCoerenciaChaveAviso(it)
			if errVal != nil {
				return errVal
			}
			alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
			if err != nil {
				return err
			}
			var destItem destinoPersistido
			for _, u := range units {
				_, d, errC := confirmarChave(alvo, it, u)
				if errC != nil {
					return errC
				}
				destItem = d
			}
			if status == StatusAvisoEntregue && destItem.pendNumero > 0 {
				var res sql.Result
				switch destItem.tipoAviso {
				case AvisoResposta:
					if len(it.ItensVersao) > 0 || destItem.tipoEfeito == TipoEfeitoRespostaItem {
						if len(it.ItensVersao) == 0 {
							return uso("resposta_item exige itens_versao com o código e a versão do item",
								"informe itens_versao com o item e a versão efetivamente entregues")
						}
						for _, u := range units {
							if u.codigo == "" {
								return uso("resposta_item exige código de item em itens_versao", "")
							}
							resItem, errItem := tx.ExecContext(ctx, `UPDATE pendencia_item SET avisada_versao = GREATEST(avisada_versao, ?)
								WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao >= ?`,
								u.versao, alvo.Projeto, alvo.Ref, destItem.pendNumero, u.codigo, u.versao)
							if errItem != nil {
								return errItem
							}
							if n, _ := resItem.RowsAffected(); n != 1 {
								return conflito("destino_aviso_divergente",
									fmt.Sprintf("item %q v%d da pendência %s/%d#P%d não existe ou está em versão divergente",
										u.codigo, u.versao, alvo.Projeto, alvo.Ref, destItem.pendNumero),
									"confirme exatamente o item e a versão persistidos na pendência")
							}
						}
						var pendRest int
						if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
							WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
							alvo.Projeto, alvo.Ref, destItem.pendNumero).Scan(&pendRest); err != nil {
							return err
						}
						if pendRest == 0 {
							res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
								WHERE projeto = ? AND ref = ? AND numero = ? AND avisada_em IS NULL`,
								agora, alvo.Projeto, alvo.Ref, destItem.pendNumero)
						}
					} else {
						res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
							WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
							agora, alvo.Projeto, alvo.Ref, destItem.pendNumero, destItem.versao)
					}
				default:
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, destItem.pendNumero, destItem.versao)
				}
				if err != nil {
					return err
				}
				if res != nil {
					if n, _ := res.RowsAffected(); n > 0 {
						if err := s.registrar(ctx, tx, evento{
							coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
							tipo:    "pend.avisada",
							detalhe: map[string]any{"id": refs.PendID(alvo.Ref, destItem.pendNumero), "aviso": destItem.tipoAviso, "coordenador": destItem.coordenador},
						}); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}

// ConsumirAviso marca uma chave como consumida (compartilhada entre daemon, espera, chat e coordenador),
// valida existência real das versões lidas (B5/R4), respeita posse de reserva ativa/entregue/incerta (S4/R4)
// e avança avisada_versao / avisada_em EXCLUSIVAMENTE até a versão efetivamente lida.
// B2: jamais permite consumir ou sobrescrever chave pertencente a outra US/titular!
func (s *Store) ConsumirAviso(ctx context.Context, it ChaveAvisoEntrega, por string) error {
	por = strings.TrimSpace(por)
	if por == "" {
		por = "coordenador"
	}
	return s.escrever(ctx, func(tx *tx) error {
		_, units, errVal := validarCoerenciaChaveAviso(it)
		if errVal != nil {
			return errVal
		}
		alvo, err := operarUS(ctx, tx, refs.US{Projeto: it.Projeto, Ref: it.Ref}, nil)
		if err != nil {
			return err
		}
		agora := s.agora()

		// C8 R20: valida o vínculo da onda ANTES de percorrer as unidades, inclusive no
		// primeiro consumo (sem registro prévio em aviso_entrega). Vínculo omitido continua
		// legítimo; vínculo informado precisa ser exatamente o vínculo ativo da onda.
		var ondaVinculo sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT vinculo_instancia_id FROM onda WHERE id = ?`, alvo.ondaID).Scan(&ondaVinculo); err != nil {
			return err
		}
		if it.VinculoInstanciaID != nil {
			ativo := "nenhum"
			if ondaVinculo.Valid {
				ativo = fmt.Sprintf("%d", ondaVinculo.Int64)
			}
			if !ondaVinculo.Valid || ondaVinculo.Int64 != *it.VinculoInstanciaID {
				return conflito("vinculo_instancia_divergente",
					fmt.Sprintf("vínculo de instância %d diverge do vínculo da onda %s para o aviso %q", *it.VinculoInstanciaID, ativo, it.Chave),
					"consuma usando o vínculo imutável fixado na onda")
			}
		}

		// C8 R19: deriva o número da pendência da referência canônica antes de validar
		// existência e versão (o número redundante pode vir omitido; nunca pode permitir
		// consumir item/versão futura nem pular a marcação do efeito). A gravação e a
		// marcação usam sempre o mesmo destino efetivo.
		pendNumero := it.PendNumero
		if pRef, errP := refs.ParsePend(it.Referencia); errP == nil && pRef.Numero > 0 {
			if pendNumero > 0 && pendNumero != pRef.Numero {
				return conflito("destino_aviso_divergente",
					fmt.Sprintf("pend_numero %d diverge da referência %q (esperado P%d)", pendNumero, it.Referencia, pRef.Numero),
					"informe o mesmo número de pendência da referência")
			}
			pendNumero = pRef.Numero
		}
		// B5 (R4/R5): antes de gravar qualquer chave de resposta em aviso_entrega, valida que a
		// pendência e a versão lida EXISTEM de fato no banco (recusa ausência de versão e chave futura!).
		ehResposta := it.TipoAviso == AvisoResposta || it.TipoEfeito == TipoEfeitoRespostaItem || it.TipoEfeito == TipoEfeitoRespostaPendencia
		if ehResposta && pendNumero == 0 {
			return uso("consumo de resposta exige pendência derivável da referência ou pend_numero",
				"informe pend_numero ou uma referência de pendência canônica (projeto/US#P<n>)")
		}
		if ehResposta && pendNumero > 0 {
			var pEhLote bool
			var pRespVer int
			errP := tx.QueryRowContext(ctx, `SELECT eh_lote, resposta_versao FROM pendencia WHERE projeto = ? AND ref = ? AND numero = ?`,
				alvo.Projeto, alvo.Ref, pendNumero).Scan(&pEhLote, &pRespVer)
			if errP == sql.ErrNoRows {
				return naoEncontrado(fmt.Sprintf("pendência %s/%d#P%d não encontrada", alvo.Projeto, alvo.Ref, pendNumero), "")
			}
			if errP != nil {
				return errP
			}
			if pEhLote {
				if len(it.ItensVersao) == 0 {
					return uso("consumo de resposta em lote exige itens_versao com a versão efetivamente lida", "informe --item <codigo>=<versao>")
				}
				for _, u := range units {
					var itRespVer int
					errI := tx.QueryRowContext(ctx, `SELECT resposta_versao FROM pendencia_item
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ?`,
						alvo.Projeto, alvo.Ref, pendNumero, u.codigo).Scan(&itRespVer)
					if errI == sql.ErrNoRows {
						return naoEncontrado(fmt.Sprintf("item %q não encontrado em %s/%d#P%d", u.codigo, alvo.Projeto, alvo.Ref, pendNumero), "")
					}
					if errI != nil {
						return errI
					}
					if u.versao > itRespVer {
						return conflito("versao_inexistente",
							fmt.Sprintf("item %q de %s/%d#P%d está na versão %d; não é possível consumir versão futura %d", u.codigo, alvo.Projeto, alvo.Ref, pendNumero, itRespVer, u.versao),
							"releia a pendência e consuma apenas versões já existentes")
					}
				}
			} else {
				if it.Versao < 1 {
					return uso("consumo de resposta exige versão efetivamente lida (>= 1)", "informe --versao <n>")
				}
				if it.Versao > pRespVer {
					return conflito("versao_inexistente",
						fmt.Sprintf("pendência %s/%d#P%d está na versão %d; não é possível consumir versão futura %d", alvo.Projeto, alvo.Ref, pendNumero, pRespVer, it.Versao),
						"releia a pendência e consuma apenas versões já existentes")
				}
			}
		}

		// S4 (R5): verifica TODAS as chaves unitárias ANTES de gravar qualquer consumo (tudo ou nada).
		// Se A estiver reservada pelo daemon, consumir A+B ou A falha sem gravar nada!
		type estadoExistente struct {
			u      chaveUnitaria
			existe bool
		}
		verificados := make([]estadoExistente, 0, len(units))
		for _, u := range units {
			var exProj, exStatus, exCoord, exTipoEfeito, exReferencia string
			var exRef, exVersao int
			var exOnda int64
			var exEmissor, exResEm sql.NullString
			var aeVinculo, ondaVinculo sql.NullInt64
			errEx := tx.QueryRowContext(ctx, `SELECT ae.projeto, ae.ref, ae.onda_id, ae.status, ae.emissor, ae.reservada_em,
				ae.coordenador, ae.tipo_efeito, ae.referencia, ae.versao,
				ae.vinculo_instancia_id, o.vinculo_instancia_id
				FROM aviso_entrega ae JOIN onda o ON o.id = ae.onda_id
				WHERE ae.chave = ?`, u.chave).
				Scan(&exProj, &exRef, &exOnda, &exStatus, &exEmissor, &exResEm, &exCoord, &exTipoEfeito, &exReferencia, &exVersao, &aeVinculo, &ondaVinculo)
			if errEx == nil {
				if exProj != alvo.Projeto || exRef != alvo.Ref || exOnda != alvo.ondaID {
					return naoEncontrado("chave de aviso pertence a outro titular/escopo", "")
				}
				if err := validarIdentidadePersistidaAviso(exProj, exRef, u.chave, exCoord, exTipoEfeito, exReferencia, exVersao); err != nil {
					return err
				}
				if exVersao != u.versao {
					return conflito("versao_aviso_divergente",
						fmt.Sprintf("aviso %q está na versão %d e não %d", u.chave, exVersao, u.versao),
						"consuma exatamente a versão persistida na reserva")
				}
				if aeVinculo.Valid && !ondaVinculo.Valid {
					return conflito("vinculo_instancia_divergente",
						fmt.Sprintf("vínculo persistido %d diverge do vínculo da onda ausente para o aviso %q", aeVinculo.Int64, u.chave),
						"consuma usando o vínculo imutável fixado na onda")
				}
				if aeVinculo.Valid && ondaVinculo.Valid && aeVinculo.Int64 != ondaVinculo.Int64 {
					return conflito("vinculo_instancia_divergente",
						fmt.Sprintf("vínculo persistido %d diverge do vínculo da onda %d para o aviso %q", aeVinculo.Int64, ondaVinculo.Int64, u.chave),
						"consuma usando o vínculo imutável fixado na onda")
				}
				vinculoEfetivo := aeVinculo
				if !vinculoEfetivo.Valid {
					vinculoEfetivo = ondaVinculo
				}
				if it.VinculoInstanciaID != nil {
					persistido := "nenhum"
					if vinculoEfetivo.Valid {
						persistido = fmt.Sprintf("%d", vinculoEfetivo.Int64)
					}
					if !vinculoEfetivo.Valid || vinculoEfetivo.Int64 != *it.VinculoInstanciaID {
						return conflito("vinculo_instancia_divergente",
							fmt.Sprintf("vínculo de instância %d diverge do vínculo persistido %s para o aviso %q", *it.VinculoInstanciaID, persistido, u.chave),
							"consuma usando o vínculo imutável fixado na onda")
					}
				}
				if strings.TrimSpace(it.Coordenador) != "" && strings.TrimSpace(it.Coordenador) != exCoord {
					return conflito("destino_aviso_divergente",
						fmt.Sprintf("coordenador %q diverge do coordenador persistido %q para o aviso %q", it.Coordenador, exCoord, u.chave),
						"consuma usando o destinatário persistido")
				}
				if strings.TrimSpace(it.TipoEfeito) != "" && strings.TrimSpace(it.TipoEfeito) != exTipoEfeito {
					return conflito("destino_aviso_divergente",
						fmt.Sprintf("tipo_efeito %q diverge do tipo persistido %q para o aviso %q", it.TipoEfeito, exTipoEfeito, u.chave),
						"consuma usando o tipo de efeito persistido")
				}
				if strings.TrimSpace(it.Referencia) != "" && strings.TrimSpace(it.Referencia) != exReferencia {
					return conflito("destino_aviso_divergente",
						fmt.Sprintf("referência %q diverge da referência persistida %q para o aviso %q", it.Referencia, exReferencia, u.chave),
						"consuma usando a referência persistida")
				}
				if exStatus == StatusAvisoReservada && !reservaExpirada(exResEm, agora, TTLReservaAvisoPadrao) {
					if !exEmissor.Valid || exEmissor.String != por {
						return conflito("aviso_reservado_em_curso",
							fmt.Sprintf("aviso %q já está reservado em curso por %q", u.chave, exEmissor.String),
							"aguarde a conclusão do emissor titular")
					}
				}
				if por == "espera" {
					if exStatus == StatusAvisoReservada || exStatus == StatusAvisoEntregue || exStatus == StatusAvisoIncerta || exStatus == StatusAvisoConsumida {
						return conflito("aviso_ja_reivindicado",
							fmt.Sprintf("aviso %q já possui estado %q e não pode ser reivindicado novamente pela espera", u.chave, exStatus),
							"nenhuma ação necessária; o aviso já foi tratado ou está em curso/incerto")
					}
				}
				verificados = append(verificados, estadoExistente{u: u, existe: true})
			} else if errEx == sql.ErrNoRows {
				verificados = append(verificados, estadoExistente{u: u, existe: false})
			} else {
				return errEx
			}
		}

		var maqID *int64
		if ml, _, ok := maquinaDoContexto(ctx); ok && ml.Chave != "" {
			var mid int64
			if errM := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE chave = ? LIMIT 1`, ml.Chave).Scan(&mid); errM == nil && mid > 0 {
				maqID = &mid
			}
		}
		for _, v := range verificados {
			if v.existe {
				if _, err = tx.ExecContext(ctx, `UPDATE aviso_entrega
					SET status = ?, consumida_em = COALESCE(consumida_em, ?), consumida_por = COALESCE(consumida_por, ?), atualizada_em = ?
					WHERE chave = ? AND projeto = ? AND ref = ? AND onda_id = ?`,
					StatusAvisoConsumida, agora, por, agora, v.u.chave, alvo.Projeto, alvo.Ref, alvo.ondaID); err != nil {
					return err
				}
			} else {
				if _, err = tx.ExecContext(ctx, `INSERT INTO aviso_entrega
					(chave, onda_id, projeto, ref, coordenador, maquina_id, tipo_efeito, referencia, versao, status, consumida_em, consumida_por, atualizada_em)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					v.u.chave, alvo.ondaID, alvo.Projeto, alvo.Ref, it.Coordenador, maqID, it.TipoEfeito, it.Referencia, v.u.versao, StatusAvisoConsumida, agora, por, agora); err != nil {
					return err
				}
			}
		}

		// B5/S4: avança avisada_versao / avisada_em apenas até as versões explicitamente lidas,
		// impedindo que item já consumido reapareça agrupado com outro item (B) e mantendo visível
		// qualquer edição mais recente (ex.: A:v2 após leitura de A:v1). Usa o mesmo número
		// efetivo derivado da referência na validação inicial.
		if pendNumero > 0 {
			switch {
			case it.TipoAviso == AvisoAbertura || it.TipoEfeito == TipoEfeitoPerguntaInicial:
				if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = COALESCE(abertura_avisada_em, ?), aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ?`,
					agora, alvo.Projeto, alvo.Ref, pendNumero); err != nil {
					return err
				}
			case len(it.ItensVersao) > 0:
				for cod, ver := range it.ItensVersao {
					if ver <= 0 {
						continue
					}
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia_item
						SET avisada_versao = GREATEST(avisada_versao, ?)
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND item_codigo = ? AND resposta_versao >= ?`,
						ver, alvo.Projeto, alvo.Ref, pendNumero, cod, ver); err != nil {
						return err
					}
				}
				var pendRest int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
					WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
					alvo.Projeto, alvo.Ref, pendNumero).Scan(&pendRest); err != nil {
					return err
				}
				if pendRest == 0 {
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = COALESCE(avisada_em, ?), aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ?`,
						agora, alvo.Projeto, alvo.Ref, pendNumero); err != nil {
						return err
					}
				}
			case it.TipoAviso == AvisoResposta || it.TipoEfeito == TipoEfeitoRespostaPendencia:
				if it.Versao > 0 {
					if _, err := tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = COALESCE(avisada_em, ?), aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ?`,
						agora, alvo.Projeto, alvo.Ref, pendNumero, it.Versao); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// MarcarAvisadas marca um lote de avisos entregues em uma única transação (compatível com resposta_versao).
func (s *Store) MarcarAvisadas(ctx context.Context, avisos []Aviso) error {
	if len(avisos) == 0 {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		for _, a := range avisos {
			alvo, err := operarUS(ctx, tx, a.Pendencia.RefUS(), nil)
			if err != nil {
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
					var pendRest int
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pendencia_item
						WHERE projeto = ? AND ref = ? AND pendencia_numero = ? AND resposta_versao > avisada_versao`,
						alvo.Projeto, alvo.Ref, a.Pendencia.Numero).Scan(&pendRest); err != nil {
						return err
					}
					if pendRest == 0 {
						res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
							WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
							agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
					}
				} else {
					res, err = tx.ExecContext(ctx, `UPDATE pendencia SET avisada_em = ?, aviso_falhou_em = NULL
						WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND avisada_em IS NULL`,
						agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
				}
			default:
				res, err = tx.ExecContext(ctx, `UPDATE pendencia SET abertura_avisada_em = ?, aviso_falhou_em = NULL
					WHERE projeto = ? AND ref = ? AND numero = ? AND resposta_versao = ? AND abertura_avisada_em IS NULL`,
					agora, alvo.Projeto, alvo.Ref, a.Pendencia.Numero, a.Pendencia.RespostaVersao)
			}
			if err != nil {
				return err
			}
			if res != nil {
				if n, _ := res.RowsAffected(); n > 0 {
					if err := s.registrar(ctx, tx, evento{
						coordenador: alvo.coordenador, ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref,
						tipo:    "pend.avisada",
						detalhe: map[string]any{"id": a.Pendencia.ID, "aviso": a.Tipo, "coordenador": a.Coordenador},
					}); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// ListarAvisosEntrega devolve os registros de entrega/consumo da US (ou da onda) para auditoria e reconciliação.
// S4: ordem dos parâmetros alinhada exatamente aos placeholders do SQL.
func (s *Store) ListarAvisosEntrega(ctx context.Context, ref *refs.US, status string) ([]AvisoEntrega, error) {
	out := []AvisoEntrega{}
	err := s.ler(ctx, func(tx *tx) error {
		filtro, argsDono := condicaoDono(ctx, "o.dono_id")
		where := []string{"1=1"}
		var argsWhere []any
		if ref != nil {
			alvo, err := resolverUS(ctx, tx, *ref, nil)
			if err != nil {
				return err
			}
			where = append(where, "a.projeto = ?", "a.ref = ?")
			argsWhere = append(argsWhere, alvo.Projeto, alvo.Ref)
		}
		if strings.TrimSpace(status) != "" {
			where = append(where, "a.status = ?")
			argsWhere = append(argsWhere, strings.TrimSpace(status))
		}
		args := append(argsWhere, argsDono...)
		rows, err := tx.QueryContext(ctx, `SELECT a.chave, a.onda_id, a.projeto, a.ref, a.coordenador, a.maquina_id,
			a.tipo_efeito, a.referencia, a.versao, a.status, a.emissor, a.reservada_em, a.entregue_em,
			a.consumida_em, a.consumida_por, a.motivo_erro, a.atualizada_em
			FROM aviso_entrega a JOIN onda o ON o.id = a.onda_id
			WHERE `+strings.Join(where, " AND ")+filtro+` ORDER BY a.atualizada_em, a.chave`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it AvisoEntrega
			if err := rows.Scan(&it.Chave, &it.OndaID, &it.Projeto, &it.Ref, &it.Coordenador, &it.MaquinaID,
				&it.TipoEfeito, &it.Referencia, &it.Versao, &it.Status, &it.Emissor, &it.ReservadaEm, &it.EntregueEm,
				&it.ConsumidaEm, &it.ConsumidaPor, &it.MotivoErro, &it.AtualizadaEm); err != nil {
				return err
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}
